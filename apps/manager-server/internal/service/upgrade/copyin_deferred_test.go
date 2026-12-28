package upgrade

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/datamigration"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// TestDeferredTableClassificationsExhaustive guarantees every table in
// knownV114SourceTables is explicitly classified for deferred copy-in, so new
// source tables cannot be silently dropped or overlooked.
func TestDeferredTableClassificationsExhaustive(t *testing.T) {
	validClasses := map[deferredTableClass]bool{
		deferredTableCopyFull:             true,
		deferredTableHotThenBackfill:      true,
		deferredTableRebuildAsync:         true,
		deferredTableArchiveEmptyRequired: true,
		deferredTableSkipEphemeral:        true,
	}
	for table := range knownV114SourceTables {
		class, ok := classifyDeferredSourceTable(table)
		if !ok {
			t.Errorf("knownV114SourceTables entry %q is unclassified for deferred copy-in", table)
			continue
		}
		if !validClasses[class] {
			t.Errorf("knownV114SourceTables entry %q has invalid deferred class %q", table, class)
		}
	}

	// Every copy_full table must appear in deferredCopyFullOrder exactly once.
	orderSet := make(map[string]int, len(deferredCopyFullOrder))
	for _, table := range deferredCopyFullOrder {
		orderSet[table]++
		if orderSet[table] > 1 {
			t.Errorf("duplicate copy_full table %q in deferredCopyFullOrder", table)
		}
		if class, ok := classifyDeferredSourceTable(table); !ok || class != deferredTableCopyFull {
			t.Errorf("deferredCopyFullOrder entry %q classified as (%q, %t), want copy_full", table, class, ok)
		}
	}
	for table, class := range deferredTableClassifications {
		if class == deferredTableCopyFull && orderSet[table] == 0 {
			t.Errorf("copy_full table %q missing from deferredCopyFullOrder", table)
		}
	}

	// Dynamic FTS shadow tables, legacy projection tables, and sqlite_sequence must classify cleanly.
	dynamicCases := map[string]deferredTableClass{
		"sqlite_sequence":                                 deferredTableSkipEphemeral,
		"usage_monitoring_event_search_v1":                deferredTableRebuildAsync,
		"usage_monitoring_event_search_v1_data":           deferredTableRebuildAsync,
		"usage_monitoring_event_search_v1_legacy_g1_idx":  deferredTableSkipEphemeral,
		"usage_monitoring_event_projection_v1_legacy_g12": deferredTableSkipEphemeral,
	}
	for name, want := range dynamicCases {
		got, ok := classifyDeferredSourceTable(name)
		if !ok || got != want {
			t.Errorf("classifyDeferredSourceTable(%q) = (%q, %t), want (%q, true)", name, got, ok, want)
		}
	}
	if _, ok := classifyDeferredSourceTable("unexpected_unknown_table_v99"); ok {
		t.Fatal("unexpected_unknown_table_v99 must not classify cleanly")
	}
}

func TestDeferredTableClassificationsExhaustiveRejectsRuntimeRebindAudit(t *testing.T) {
	for _, table := range []string{"upgrade_credential_runtime_rebinds", "upgrade_credential_runtime_rebind_runs"} {
		t.Run(table, func(t *testing.T) {
			if class, ok := classifyDeferredSourceTable(table); !ok || class != deferredTableV2Only {
				t.Fatalf("classifyDeferredSourceTable(%q) = (%q, %t), want v2-only", table, class, ok)
			}
			err := verifyDeferredSourceClassification(sourceSchema{tables: map[string]bool{"settings": true, table: true}})
			if code, ok := UpgradeErrorCodeOf(err); !ok || code != UpgradeErrorCode(CodeSourceVersionUnsupported) || !strings.Contains(err.Error(), table) {
				t.Fatalf("verifyDeferredSourceClassification(%q) = %v, want source version refusal", table, err)
			}
		})
	}
}

func TestComputeDeferredHotCutoffTimestampMS(t *testing.T) {
	day := func(y int, m time.Month, d, h, min int) int64 {
		return time.Date(y, m, d, h, min, 0, 0, time.UTC).UnixMilli()
	}
	const sevenDaysMS = int64(7) * utcDayMilliseconds

	// Non-midnight sourceMaxTS snaps down to UTC midnight 7 days before.
	maxTS := day(2026, time.March, 20, 15, 37)
	got := computeDeferredHotCutoffTimestampMS(maxTS, true, sevenDaysMS, day(2026, time.March, 20, 16, 0))
	want := day(2026, time.March, 13, 0, 0)
	if got != want || got%utcDayMilliseconds != 0 {
		t.Fatalf("7d non-midnight cutoff = %d, want %d (UTC midnight)", got, want)
	}

	// Exact UTC midnight sourceMaxTS snaps cleanly to 7 days prior UTC midnight.
	exactMidnight := day(2026, time.March, 20, 0, 0)
	got = computeDeferredHotCutoffTimestampMS(exactMidnight, true, sevenDaysMS, exactMidnight)
	want = day(2026, time.March, 13, 0, 0)
	if got != want || got%utcDayMilliseconds != 0 {
		t.Fatalf("7d exact-midnight cutoff = %d, want %d", got, want)
	}

	// Zero hot window (0d) puts cutoff at the UTC midnight strictly after sourceMaxTS so ALL rows are cold.
	got = computeDeferredHotCutoffTimestampMS(maxTS, true, 0, maxTS)
	want = day(2026, time.March, 21, 0, 0)
	if got != want || got <= maxTS || got%utcDayMilliseconds != 0 {
		t.Fatalf("0d cutoff = %d, want %d (> maxTS %d and UTC midnight)", got, want, maxTS)
	}
	gotExactZero := computeDeferredHotCutoffTimestampMS(exactMidnight, true, 0, exactMidnight)
	wantExactZero := day(2026, time.March, 21, 0, 0)
	if gotExactZero != wantExactZero || gotExactZero <= exactMidnight {
		t.Fatalf("0d exact-midnight cutoff = %d, want %d (> %d)", gotExactZero, wantExactZero, exactMidnight)
	}

	// Empty source uses positive UTC-midnight cutoff derived from nowMS.
	nowMS := day(2026, time.March, 20, 9, 15)
	gotEmpty := computeDeferredHotCutoffTimestampMS(0, false, sevenDaysMS, nowMS)
	if gotEmpty <= 0 || gotEmpty%utcDayMilliseconds != 0 {
		t.Fatalf("empty source cutoff = %d, want positive UTC midnight", gotEmpty)
	}

	// Synthetic epoch-day timestamp clamps to positive UTC midnight (>= 86400000).
	gotEpoch := computeDeferredHotCutoffTimestampMS(2000, true, sevenDaysMS, nowMS)
	if gotEpoch != utcDayMilliseconds || gotEpoch%utcDayMilliseconds != 0 {
		t.Fatalf("epoch source cutoff = %d, want %d", gotEpoch, utcDayMilliseconds)
	}
}

// newDeferredLegacyVolume creates a stopped 1.14.10 fixture database with
// realistic UTC timestamps spanning cold and hot days, custom copy_full tables
// (including self-referential account_quota_cycles), and an optional raw_json
// body to exercise inline rev-3 cache normalization and response metadata.
func newDeferredLegacyVolume(t *testing.T, withCold bool, withHot bool) (legacyVolume, int64, int64) {
	t.Helper()
	root := canonicalTempDir(t)
	volume := legacyVolume{root: root}
	dbPath := volume.databasePath()

	db, err := managersqlite.Open(dbPath)
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}

	coldDay1 := time.Date(2026, time.March, 1, 10, 15, 0, 0, time.UTC)
	coldDay2 := time.Date(2026, time.March, 5, 14, 30, 0, 0, time.UTC)
	hotDay1 := time.Date(2026, time.March, 18, 9, 0, 0, 0, time.UTC)
	hotDay2 := time.Date(2026, time.March, 20, 15, 45, 0, 0, time.UTC)

	rawAnthropic := `{"usage":{"input_tokens":100,"output_tokens":50,"cache_read_input_tokens":40,"cache_creation_input_tokens":10},"response_headers":{"x-request-id":"trace-hot-2","anthropic-ratelimit-tokens-remaining":"9000"}}`

	var coldCount, hotCount int64
	if withCold {
		for _, stmt := range []struct {
			hash string
			ts   time.Time
			toks int64
		}{
			{"cold-hash-1", coldDay1, 120},
			{"cold-hash-2", coldDay2, 240},
		} {
			if _, err := db.Exec(`insert into usage_events (
				event_hash, timestamp_ms, timestamp, provider, executor_type, model, requested_model, resolved_model,
				api_key_hash, input_tokens, output_tokens, total_tokens, created_at_ms
			) values (?, ?, ?, 'openai', 'openai', 'gpt-5', 'gpt-5', 'gpt-5', 'key-a', 80, 40, ?, ?)`,
				stmt.hash, stmt.ts.UnixMilli(), stmt.ts.Format(time.RFC3339), stmt.toks, stmt.ts.UnixMilli(),
			); err != nil {
				_ = db.Close()
				t.Fatalf("seed cold event %s: %v", stmt.hash, err)
			}
			coldCount++
		}
	}
	if withHot {
		if _, err := db.Exec(`insert into usage_events (
			event_hash, timestamp_ms, timestamp, provider, executor_type, model, requested_model, resolved_model,
			api_key_hash, input_tokens, output_tokens, total_tokens, created_at_ms
		) values ('hot-hash-1', ?, ?, 'openai', 'openai', 'gpt-5', 'gpt-5', 'gpt-5', 'key-a', 200, 100, 300, ?)`,
			hotDay1.UnixMilli(), hotDay1.Format(time.RFC3339), hotDay1.UnixMilli(),
		); err != nil {
			_ = db.Close()
			t.Fatalf("seed hot event 1: %v", err)
		}
		if _, err := db.Exec(`insert into usage_events (
			event_hash, timestamp_ms, timestamp, provider, executor_type, model, requested_model, resolved_model,
			api_key_hash, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, total_tokens,
			raw_json, created_at_ms
		) values ('hot-hash-2', ?, ?, 'anthropic', 'claude', 'claude-sonnet-4', 'claude-sonnet-4', 'claude-sonnet-4',
			'key-b', 100, 50, 40, 10, 200, ?, ?)`,
			hotDay2.UnixMilli(), hotDay2.Format(time.RFC3339), rawAnthropic, hotDay2.UnixMilli(),
		); err != nil {
			_ = db.Close()
			t.Fatalf("seed hot event 2: %v", err)
		}
		hotCount = 2
	}

	// Seed copy_full tables including self-referential account_quota_cycles and custom settings.
	for _, stmt := range []string{
		`insert or replace into settings (key, value, updated_at_ms) values ('deferred_fixture_setting', 'preserved', 100)`,
		`insert or replace into settings (key, value, updated_at_ms) values ('usage_dashboard_hourly_format_version', '1', 100)`,
		`insert or replace into settings (key, value, updated_at_ms) values ('usage_cache_accounting_semantics_revision', '1', 100)`,
		`insert into api_key_aliases (api_key_hash, alias, updated_at_ms) values ('key-a', 'Primary Key', 100)`,
		`insert into model_prices (model, prompt_per_1m, completion_per_1m, cache_per_1m, updated_at_ms) values ('gpt-5', 2.5, 10.0, 0.25, 100)`,
		`insert into account_quota_windows (
			id, account_key, provider, provider_window_id, window_kind, window_mode, model_scope_kind,
			scope_fingerprint, inventory_scope_key, availability, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms
		) values (1, 'acct-1', 'codex', 'five_hour', 'rolling', 'credits', 'global', 'fp-1', 'inv-1', 'available', 1000, 2000, 1000, 2000)`,
		`insert into account_quota_window_activations (
			id, window_id, generation, status, activated_at_ms, activation_accuracy, created_at_ms, updated_at_ms
		) values (1, 1, 1, 'active', 1000, 'exact', 1000, 2000)`,
		`insert into account_quota_cycles (
			id, activation_id, provider_cycle_key, state, actual_start_ms, boundary_accuracy, parent_cycle_id, created_at_ms, updated_at_ms
		) values (10, 1, 'cycle-10', 'closed', 1000, 'exact', null, 1000, 2000)`,
		`insert into account_quota_cycles (
			id, activation_id, provider_cycle_key, state, actual_start_ms, boundary_accuracy, parent_cycle_id, created_at_ms, updated_at_ms
		) values (11, 1, 'cycle-11', 'active', 2000, 'exact', 10, 2000, 3000)`,
		`insert or replace into usage_data_migrations (
			name, status, last_event_id, target_event_id, processed_rows, changed_rows, applied_rows, updated_at_ms
		) values ('usage_cache_accounting_v2', 'pending', 0, 0, 0, 0, 0, 100)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("seed copy_full stmt %q: %v", stmt, err)
		}
	}

	// Drop v2-only tables so source is strictly classified as 1.14.x.
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		t.Fatalf("open fixture conn: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), `pragma foreign_keys = off`); err != nil {
		_ = conn.Close()
		_ = db.Close()
		t.Fatalf("disable fk: %v", err)
	}
	if err := stripV2SchemaForLegacyFixture(context.Background(), conn); err != nil {
		_ = conn.Close()
		_ = db.Close()
		t.Fatalf("strip v2-only fixture schema: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), `pragma wal_checkpoint(truncate)`); err != nil {
		_ = conn.Close()
		_ = db.Close()
		t.Fatalf("checkpoint fixture db: %v", err)
	}
	if err := conn.Close(); err != nil {
		_ = db.Close()
		t.Fatalf("close fixture conn: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture db: %v", err)
	}

	// Create data.key and the 1.x manager lock file without archive files (clean empty archive state).
	if err := os.WriteFile(filepath.Join(root, dataKeyFileName), []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("write data.key: %v", err)
	}
	if err := os.WriteFile(dbPath+".manager.lock", nil, 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	return volume, coldCount, hotCount
}

func TestDeferredPreflightGuardsAndFullModeSuggestion(t *testing.T) {
	ctx := context.Background()

	// 1. Full mode >= 512 MiB emits non-blocking suggestion check.
	check, codes, include, err := evaluateHistoryModePreflight(
		ctx,
		model.UpgradeHistoryModeFull,
		DefaultDeferredHotWindow,
		"",
		"",
		true,
		false,
		true,
		true,
		DeferredModeSuggestionBytes,
		nil,
		sourceSchema{},
	)
	if err != nil || !include || len(codes) != 0 || check.Status != StatusPass || check.Name != CheckHistoryMode {
		t.Fatalf("512 MiB full-mode check = (%+v, codes=%v, include=%t, err=%v)", check, codes, include, err)
	}
	if !strings.Contains(check.Detail, "--history-mode=deferred") {
		t.Fatalf("expected --history-mode=deferred suggestion, got %q", check.Detail)
	}

	// Full mode < 512 MiB with no bundle conflict omits CheckHistoryMode to keep 6-check report unchanged.
	_, codes, include, err = evaluateHistoryModePreflight(
		ctx,
		model.UpgradeHistoryModeFull,
		DefaultDeferredHotWindow,
		"",
		"",
		true,
		false,
		true,
		true,
		DeferredModeSuggestionBytes-1,
		nil,
		sourceSchema{},
	)
	if err != nil || include || len(codes) != 0 {
		t.Fatalf("< 512 MiB full-mode check = (codes=%v, include=%t, err=%v), want omitted", codes, include, err)
	}

	// 2. Non-empty WAL and rollback journal are rejected in deferred mode; 0-byte WAL is allowed.
	t.Run("non-empty-wal-and-journal-refused", func(t *testing.T) {
		volume, _, _ := newDeferredLegacyVolume(t, true, true)
		targetDir := canonicalTempDir(t)

		walPath := volume.databasePath() + "-wal"
		if err := os.WriteFile(walPath, []byte("non-empty-wal"), 0o600); err != nil {
			t.Fatalf("write wal: %v", err)
		}
		report, err := Preflight(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetDir:       targetDir,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
		})
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if report.Ready || !slices.Contains(report.Blocked, CodeDeferredSourceWALNonEmpty) {
			t.Fatalf("expected blocked %s, got ready=%t blocked=%v", CodeDeferredSourceWALNonEmpty, report.Ready, report.Blocked)
		}

		// CopyIn must also enforce the same fail-closed WAL guard directly.
		lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
		if err != nil {
			t.Fatalf("acquire lock: %v", err)
		}
		_, copyErr := CopyIn(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetRoot:      targetDir,
			BundleDir:       canonicalTempDir(t),
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			Lock:            lock,
		})
		_ = lock.Close()
		if code, ok := UpgradeErrorCodeOf(copyErr); !ok || code != UpgradeErrorCode(CodeDeferredSourceWALNonEmpty) {
			t.Fatalf("CopyIn with non-empty WAL error = %v (code=%q), want %s", copyErr, code, CodeDeferredSourceWALNonEmpty)
		}

		// 0-byte WAL is accepted; non-empty -journal is rejected.
		if err := os.WriteFile(walPath, nil, 0o600); err != nil {
			t.Fatalf("truncate wal: %v", err)
		}
		report, err = Preflight(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetDir:       targetDir,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
		})
		if err != nil || !report.Ready {
			t.Fatalf("0-byte WAL preflight = (ready=%t blocked=%v err=%v), want ready", report.Ready, report.Blocked, err)
		}

		journalPath := volume.databasePath() + "-journal"
		if err := os.WriteFile(journalPath, []byte("journal"), 0o600); err != nil {
			t.Fatalf("write journal: %v", err)
		}
		report, err = Preflight(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetDir:       targetDir,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
		})
		if err != nil {
			t.Fatalf("preflight with journal: %v", err)
		}
		if report.Ready || !slices.Contains(report.Blocked, CodeDeferredSourceWALNonEmpty) {
			t.Fatalf("expected blocked %s for journal, got ready=%t blocked=%v", CodeDeferredSourceWALNonEmpty, report.Ready, report.Blocked)
		}
	})

	// 3. Non-empty usage archive tables are rejected in deferred mode.
	for _, tc := range []struct {
		name  string
		stmts []string
	}{
		{
			name: "usage_archive_runs",
			stmts: []string{
				`insert into usage_archive_runs (id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms)
				 values ('run-1', 'manual', 1, 'jsonl.gz', 'completed', 1000, 1, 1, 1000, 1000)`,
			},
		},
		{
			name: "usage_archive_event_refs",
			stmts: []string{
				`pragma foreign_keys = off`,
				`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms)
				 values ('h1', 'run-1', 1, 1, 1000, 1000)`,
			},
		},
		{
			name: "usage_archive_deleted_coverage_daily",
			stmts: []string{
				`insert into usage_archive_deleted_coverage_daily (utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms)
				 values (20000, 1, 1728000000000, 1728000001000)`,
			},
		},
	} {
		t.Run("archive-non-empty-"+tc.name, func(t *testing.T) {
			volume, _, _ := newDeferredLegacyVolume(t, true, true)
			execRawSQL(t, volume.databasePath(), strings.Join(tc.stmts, "; "))
			report, err := Preflight(ctx, Options{
				LegacyRoot:      volume.root,
				DeclaredVersion: pinnedSourceVersion(),
				TargetDir:       canonicalTempDir(t),
				HistoryMode:     model.UpgradeHistoryModeDeferred,
				AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
			})
			if err != nil {
				t.Fatalf("preflight: %v", err)
			}
			if report.Ready || !slices.Contains(report.Blocked, CodeDeferredArchivePresent) {
				t.Fatalf("expected blocked %s for %s, got ready=%t blocked=%v", CodeDeferredArchivePresent, tc.name, report.Ready, report.Blocked)
			}
		})
	}

	// 4. usage_cache_accounting_v2 in applying or clearing state is rejected in deferred mode.
	for _, state := range []string{"applying", "clearing"} {
		t.Run("migration-"+state, func(t *testing.T) {
			volume, _, _ := newDeferredLegacyVolume(t, true, true)
			execRawSQL(t, volume.databasePath(),
				`update usage_data_migrations set status = '`+state+`' where name = 'usage_cache_accounting_v2'`)

			report, err := Preflight(ctx, Options{
				LegacyRoot:      volume.root,
				DeclaredVersion: pinnedSourceVersion(),
				TargetDir:       canonicalTempDir(t),
				HistoryMode:     model.UpgradeHistoryModeDeferred,
				AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
			})
			if err != nil {
				t.Fatalf("preflight: %v", err)
			}
			if report.Ready || !slices.Contains(report.Blocked, CodeDeferredMigrationInProgress) {
				t.Fatalf("expected blocked %s for state %q, got ready=%t blocked=%v", CodeDeferredMigrationInProgress, state, report.Ready, report.Blocked)
			}
		})
	}

	// 5. Anti-mixing: full manifest.json blocked under deferred; thin-reference-manifest.json blocked under full.
	t.Run("anti-mixing-bundle-dir", func(t *testing.T) {
		volume, _, _ := newDeferredLegacyVolume(t, true, true)
		fullBundle := canonicalTempDir(t)
		if err := os.WriteFile(filepath.Join(fullBundle, fullBundleManifestFilename), []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write manifest.json: %v", err)
		}
		report, err := Preflight(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetDir:       canonicalTempDir(t),
			BundleDir:       fullBundle,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
		})
		if err != nil {
			t.Fatalf("preflight deferred with full bundle: %v", err)
		}
		if report.Ready || !slices.Contains(report.Blocked, CodeHistoryModeBackupConflict) {
			t.Fatalf("expected %s, got ready=%t blocked=%v", CodeHistoryModeBackupConflict, report.Ready, report.Blocked)
		}

		thinBundle := canonicalTempDir(t)
		if err := os.WriteFile(filepath.Join(thinBundle, ThinReferenceManifestFilename), []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write thin manifest: %v", err)
		}
		report, err = Preflight(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetDir:       canonicalTempDir(t),
			BundleDir:       thinBundle,
			HistoryMode:     model.UpgradeHistoryModeFull,
			AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
		})
		if err != nil {
			t.Fatalf("preflight full with thin bundle: %v", err)
		}
		if report.Ready || !slices.Contains(report.Blocked, CodeHistoryModeBackupConflict) {
			t.Fatalf("expected %s, got ready=%t blocked=%v", CodeHistoryModeBackupConflict, report.Ready, report.Blocked)
		}
	})
}

func execRawSQL(t *testing.T, dbPath, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	if _, err := db.Exec(query); err != nil {
		_ = db.Close()
		t.Fatalf("exec %q: %v", query, err)
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		_ = db.Close()
		t.Fatalf("checkpoint %s: %v", dbPath, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite %s: %v", dbPath, err)
	}
}

func TestDeferredCopyInReconcileVerifyAndRollbackEndToEnd(t *testing.T) {
	ctx := context.Background()
	volume, coldCount, hotCount := newDeferredLegacyVolume(t, true, true)
	targetRoot := canonicalTempDir(t)
	bundleDir := canonicalTempDir(t)

	// 1. Preflight deferred passes.
	preReport, err := Preflight(ctx, Options{
		LegacyRoot:      volume.root,
		DeclaredVersion: pinnedSourceVersion(),
		TargetDir:       targetRoot,
		BundleDir:       bundleDir,
		HistoryMode:     model.UpgradeHistoryModeDeferred,
		AvailableBytes:  func(string) (int64, error) { return 10 << 30, nil },
	})
	if err != nil || !preReport.Ready {
		t.Fatalf("deferred preflight = (ready=%t blocked=%v err=%v), want ready", preReport.Ready, preReport.Blocked, err)
	}

	// 2. CopyIn deferred (default 7d hot window).
	lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("acquire source lock: %v", err)
	}
	copyRes, err := CopyIn(ctx, Options{
		LegacyRoot:      volume.root,
		DeclaredVersion: pinnedSourceVersion(),
		TargetRoot:      targetRoot,
		BundleDir:       bundleDir,
		HistoryMode:     model.UpgradeHistoryModeDeferred,
		Lock:            lock,
	})
	_ = lock.Close()
	if err != nil {
		t.Fatalf("deferred CopyIn failed: %v", err)
	}
	if copyRes.AlreadyComplete || copyRes.Stage != model.UpgradeStageCopyIn {
		t.Fatalf("copyRes = %+v, want stage=copy_in alreadyComplete=false", copyRes)
	}
	if !IsThinReferenceBundle(bundleDir) {
		t.Fatalf("expected thin reference backup at %s", bundleDir)
	}
	if _, err := os.Lstat(filepath.Join(bundleDir, "database")); !os.IsNotExist(err) {
		t.Fatalf("thin backup must not duplicate full usage.sqlite, stat err = %v", err)
	}

	// 3. Inspect target DB contents directly.
	targetDBPath := TargetDatabasePath(targetRoot)
	targetDB, err := managersqlite.Open(targetDBPath)
	if err != nil {
		t.Fatalf("open target db: %v", err)
	}

	// Verify copy_full tables + self-referential account_quota_cycles + settings preservation.
	var customSetting, modelFmtVer, semRev, migStatus string
	if err := targetDB.QueryRow(`select value from settings where key = 'deferred_fixture_setting'`).Scan(&customSetting); err != nil || customSetting != "preserved" {
		t.Fatalf("custom setting = (%q, %v), want preserved", customSetting, err)
	}
	if err := targetDB.QueryRow(`select value from settings where key = 'usage_dashboard_hourly_format_version'`).Scan(&modelFmtVer); err != nil || modelFmtVer != "3" {
		t.Fatalf("v2 format version setting = (%q, %v), want '3'", modelFmtVer, err)
	}
	if err := targetDB.QueryRow(`select value from settings where key = ?`, datamigration.UsageCacheAccountingSemanticsRevisionKey).Scan(&semRev); err != nil || semRev != "3" {
		t.Fatalf("semantics revision = (%q, %v), want '3'", semRev, err)
	}
	if err := targetDB.QueryRow(`select status from usage_data_migrations where name = ?`, datamigration.UsageCacheAccountingMigrationName).Scan(&migStatus); err != nil || migStatus != datamigration.StatusCompleted {
		t.Fatalf("usage_cache_accounting_v2 status = (%q, %v), want completed", migStatus, err)
	}
	var cycleCount int
	if err := targetDB.QueryRow(`select count(*) from account_quota_cycles where parent_cycle_id = 10`).Scan(&cycleCount); err != nil || cycleCount != 1 {
		t.Fatalf("self-referential account_quota_cycles count = (%d, %v), want 1", cycleCount, err)
	}

	// Verify only hot rows exist in usage_events and usage_event_identity_ledger with inline rev-3 normalization + response headers.
	var targetEventCount, ledgerAttachedCount int64
	if err := targetDB.QueryRow(`select count(*) from usage_events`).Scan(&targetEventCount); err != nil || targetEventCount != hotCount {
		t.Fatalf("target usage_events count = (%d, %v), want %d", targetEventCount, err, hotCount)
	}
	if err := targetDB.QueryRow(`select count(*) from usage_event_identity_ledger where raw_event_id is not null`).Scan(&ledgerAttachedCount); err != nil || ledgerAttachedCount != hotCount {
		t.Fatalf("attached ledger count = (%d, %v), want %d", ledgerAttachedCount, err, hotCount)
	}
	var cacheMode string
	var normTotalIn, normCacheRead, normCacheCreate int64
	var traceID sql.NullString
	if err := targetDB.QueryRow(`select coalesce(cache_input_mode, ''), normalized_total_input_tokens, normalized_cache_read_tokens, normalized_cache_creation_tokens, header_trace_id
		from usage_events where event_hash = 'hot-hash-2'`).Scan(&cacheMode, &normTotalIn, &normCacheRead, &normCacheCreate, &traceID); err != nil {
		t.Fatalf("read normalized hot-hash-2: %v", err)
	}
	if cacheMode != usage.CacheInputModeSeparate || normTotalIn != 150 || normCacheRead != 40 || normCacheCreate != 10 {
		t.Fatalf("hot-hash-2 cache accounting = (mode=%q totalIn=%d read=%d create=%d), want (separate, 150, 40, 10)",
			cacheMode, normTotalIn, normCacheRead, normCacheCreate)
	}
	if !traceID.Valid || traceID.String != "trace-hot-2" {
		t.Fatalf("hot-hash-2 header_trace_id = %+v, want trace-hot-2", traceID)
	}

	// Verify sqlite_sequence for usage_events and copied AUTOINCREMENT tables.
	var usageSeq, cycleSeq int64
	if err := targetDB.QueryRow(`select seq from sqlite_sequence where name = 'usage_events'`).Scan(&usageSeq); err != nil || usageSeq < coldCount+hotCount {
		t.Fatalf("usage_events sqlite_sequence = (%d, %v), want >= %d", usageSeq, err, coldCount+hotCount)
	}
	if err := targetDB.QueryRow(`select seq from sqlite_sequence where name = 'account_quota_cycles'`).Scan(&cycleSeq); err != nil || cycleSeq < 11 {
		t.Fatalf("account_quota_cycles sqlite_sequence = (%d, %v), want >= 11", cycleSeq, err)
	}

	// Verify rollup state tables marked pending with target_event_id == hotMaxID.
	var hotMaxID int64
	if err := targetDB.QueryRow(`select max(id) from usage_events`).Scan(&hotMaxID); err != nil || hotMaxID <= 0 {
		t.Fatalf("read hotMaxID: %d, %v", hotMaxID, err)
	}
	for _, stateTable := range []string{
		"usage_hourly_aggregate_state",
		"usage_pricing_rollup_state",
		"usage_monitoring_rollup_state",
	} {
		var status string
		var targetID int64
		if err := targetDB.QueryRow(`select status, target_event_id from `+stateTable+` limit 1`).Scan(&status, &targetID); err != nil {
			t.Fatalf("read %s: %v", stateTable, err)
		}
		if status != "pending" || targetID != hotMaxID {
			t.Fatalf("%s = (status=%q target=%d), want (pending, %d)", stateTable, status, targetID, hotMaxID)
		}
	}

	// Verify upgrade_historical_backfill matches Shared Backfill Contract.
	bf, found, err := upgradebackfill.New(targetDB).Get(ctx)
	if err != nil || !found {
		t.Fatalf("read backfill row = (%+v, %t, %v), want found", bf, found, err)
	}
	if bf.Status != model.UpgradeBackfillStatusPending ||
		bf.CursorSourceEventID != 0 ||
		bf.SourceMinEventID != 1 ||
		bf.SourceMaxEventID != coldCount+hotCount ||
		bf.TotalSourceEvents != coldCount+hotCount ||
		bf.HotCopiedEvents != hotCount ||
		bf.BackfilledEvents != 0 ||
		bf.HotCutoffTimestampMS <= 0 ||
		bf.HotCutoffTimestampMS%utcDayMilliseconds != 0 {
		t.Fatalf("unexpected backfill row: %+v", bf)
	}
	_ = targetDB.Close()

	// 4. Repeat CopyIn in deferred mode is idempotent (verifies thin backup seamlessly).
	lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("re-acquire lock: %v", err)
	}
	repeatRes, err := CopyIn(ctx, Options{
		LegacyRoot:      volume.root,
		DeclaredVersion: pinnedSourceVersion(),
		TargetRoot:      targetRoot,
		BundleDir:       bundleDir,
		HistoryMode:     model.UpgradeHistoryModeDeferred,
		Lock:            lock,
	})
	_ = lock.Close()
	if err != nil || !repeatRes.AlreadyComplete {
		t.Fatalf("repeat deferred CopyIn = (%+v, %v), want AlreadyComplete=true", repeatRes, err)
	}

	// 5. Reconcile deferred target against source: hot retained matches, pricing/history deferred_backfill, zero incomplete days.
	lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("acquire lock for reconcile: %v", err)
	}
	targetLock, err := processlock.Acquire(TargetDatabasePath(targetRoot))
	if err != nil {
		_ = lock.Close()
		t.Fatalf("acquire target lock for reconcile: %v", err)
	}
	recReport, err := Reconcile(ctx, Options{
		LegacyRoot: volume.root,
		TargetRoot: targetRoot,
		BundleDir:  bundleDir,
		Lock:       lock,
		TargetLock: targetLock,
	})
	_ = targetLock.Close()
	_ = lock.Close()
	if err != nil {
		t.Fatalf("deferred Reconcile failed: %v", err)
	}
	if recReport.HistoryMode != string(model.UpgradeHistoryModeDeferred) || recReport.DeferredHistoryBeforeMS != bf.HotCutoffTimestampMS {
		t.Fatalf("reconcile deferred header = (mode=%q cutoff=%d), want (deferred, %d)",
			recReport.HistoryMode, recReport.DeferredHistoryBeforeMS, bf.HotCutoffTimestampMS)
	}
	if len(recReport.IncompleteDays) != 0 || len(recReport.MismatchDays) != 0 || len(recReport.UnacknowledgedDays) != 0 {
		t.Fatalf("unexpected incomplete/mismatch days in deferred reconcile: %+v", recReport)
	}
	domainMap := map[string]ReconcileDomainReport{}
	for _, d := range recReport.Domains {
		domainMap[d.Domain] = d
	}
	if !domainMap[ReconcileDomainRetained].Applicable || domainMap[ReconcileDomainRetained].ComparedDays != 2 {
		t.Fatalf("retained domain = %+v, want applicable with 2 hot days", domainMap[ReconcileDomainRetained])
	}
	for _, deferredDomain := range []string{ReconcileDomainPricing, ReconcileDomainHistory} {
		d := domainMap[deferredDomain]
		if d.Applicable || d.Reason != ReasonDeferredBackfill {
			t.Fatalf("%s domain = %+v, want Applicable=false Reason=%s", deferredDomain, d, ReasonDeferredBackfill)
		}
	}

	// 6. ExternalConnect + Verify complete deferred upgrade with DeferredBackfillPending=true.
	_, err = ExternalConnect(ctx, ExternalConnectOptions{
		TargetRoot:    targetRoot,
		BaseURL:       verifyExternalAddress,
		ManagementKey: externalTestKey,
		observeExternalVersion: func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
			return cpa.ClassifyExternalVersion("v8.0.55"), nil
		},
		readExternalKeys: func(context.Context, string, string) (cpa.ExternalKeySnapshot, error) {
			return cpa.ExternalKeySnapshot{Keys: []string{"client-key-1"}, SourceSHA256: strings.Repeat("a", 64)}, nil
		},
		readV8Config: func(context.Context, string, string) (cpa.V8ConfigObservation, error) {
			return cpa.V8ConfigObservation{BaseURL: verifyExternalAddress, ClientKeyCount: 1}, nil
		},
		proveModelSurface: func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("ExternalConnect failed: %v", err)
	}
	key, _, err := security.LoadOrCreateDataKey("", filepath.Join(targetRoot, dataKeyFileName))
	if err != nil {
		t.Fatalf("load data key: %v", err)
	}
	protector, err := security.NewProtector(key)
	if err != nil {
		t.Fatalf("new protector: %v", err)
	}
	v2DB, err := managersqlite.Open(targetDBPath)
	if err != nil {
		t.Fatalf("open v2 db for connection settings: %v", err)
	}
	if err := store.New(v2DB, protector).SaveManagerConfig(ctx, model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    verifyExternalAddress,
			ManagementKey: externalTestKey,
		},
	}); err != nil {
		_ = v2DB.Close()
		t.Fatalf("save CPA connection: %v", err)
	}
	_ = v2DB.Close()

	verifyRes, err := Verify(ctx, VerifyOptions{
		LegacyRoot:      volume.root,
		TargetRoot:      targetRoot,
		ControlBasePath: "/cpamp-deferred",
		BundleDir:       bundleDir,
		observeExternalVersion: func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
			return cpa.ClassifyExternalVersion("v8.0.55"), nil
		},
		readExternalKeys: func(context.Context, string, string) (cpa.ExternalKeySnapshot, error) {
			return cpa.ExternalKeySnapshot{Keys: []string{"client-key-1"}, SourceSHA256: strings.Repeat("a", 64)}, nil
		},
		readV8Config: func(context.Context, string, string) (cpa.V8ConfigObservation, error) {
			return cpa.V8ConfigObservation{BaseURL: verifyExternalAddress, ClientKeyCount: 1}, nil
		},
		proveModelSurface: func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("deferred Verify failed: %v", err)
	}
	if verifyRes.Stage != model.UpgradeStageComplete {
		t.Fatalf("verify stage = %q, want complete", verifyRes.Stage)
	}
	if !verifyRes.DeferredBackfillPending || verifyRes.DeferredBackfillTotal != coldCount+hotCount {
		t.Fatalf("verify backfill status = (pending=%t total=%d), want (true, %d)",
			verifyRes.DeferredBackfillPending, verifyRes.DeferredBackfillTotal, coldCount+hotCount)
	}

	// Repeat Verify (replay path) must preserve DeferredBackfillPending & DeferredBackfillTotal too.
	replayRes, err := Verify(ctx, VerifyOptions{
		LegacyRoot: volume.root,
		TargetRoot: targetRoot,
		BundleDir:  bundleDir,
	})
	if err != nil {
		t.Fatalf("replay Verify failed: %v", err)
	}
	if !replayRes.AlreadyVerified || !replayRes.DeferredBackfillPending || replayRes.DeferredBackfillTotal != coldCount+hotCount {
		t.Fatalf("replay verify = %+v, want AlreadyVerified=true Pending=true Total=%d", replayRes, coldCount+hotCount)
	}

	// Routing-repair replay on a completed deferred upgrade must also populate DeferredBackfillPending & DeferredBackfillTotal.
	repairDB, err := managersqlite.Open(TargetDatabasePath(targetRoot))
	if err != nil {
		t.Fatalf("open target db for routing repair test: %v", err)
	}
	if _, err := repairDB.ExecContext(ctx, `update upgrade_operations set routing_committed = 0, control_base_path = '' where id = 1`); err != nil {
		_ = repairDB.Close()
		t.Fatalf("clear routing_committed: %v", err)
	}
	if err := repairDB.Close(); err != nil {
		t.Fatalf("close target db: %v", err)
	}
	repairedRes, err := Verify(ctx, VerifyOptions{
		LegacyRoot:      volume.root,
		TargetRoot:      targetRoot,
		BundleDir:       bundleDir,
		ControlBasePath: "/repaired-admin",
	})
	if err != nil {
		t.Fatalf("routing-repair replay Verify failed: %v", err)
	}
	if !repairedRes.DeferredBackfillPending || repairedRes.DeferredBackfillTotal != coldCount+hotCount {
		t.Fatalf("routing-repair replay verify = %+v, want Pending=true Total=%d", repairedRes, coldCount+hotCount)
	}

	// 7. Verify thin backup rollback verifies cleanly against the untouched 1.x source.
	verified, err := verifyUpgradeBackup(ctx, bundleDir)
	if err != nil || !verified.IsThin {
		t.Fatalf("verifyUpgradeBackup = (%+v, %v), want IsThin=true", verified, err)
	}
	if err := requireRecordedThinMembers(ctx, volume.root, verified.ThinManifest); err != nil {
		t.Fatalf("requireRecordedThinMembers failed: %v", err)
	}
}

func TestDeferredCopyInZeroHotWindowPureCold(t *testing.T) {
	ctx := context.Background()
	volume, coldCount, hotCount := newDeferredLegacyVolume(t, true, true)
	totalEvents := coldCount + hotCount
	targetRoot := canonicalTempDir(t)
	bundleDir := canonicalTempDir(t)

	lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	_, err = CopyIn(ctx, Options{
		LegacyRoot:      volume.root,
		DeclaredVersion: pinnedSourceVersion(),
		TargetRoot:      targetRoot,
		BundleDir:       bundleDir,
		HistoryMode:     model.UpgradeHistoryModeDeferred,
		HotWindow:       0,
		HotWindowSet:    true,
		Lock:            lock,
	})
	_ = lock.Close()
	if err != nil {
		t.Fatalf("0d deferred CopyIn failed: %v", err)
	}

	targetDB, err := managersqlite.Open(TargetDatabasePath(targetRoot))
	if err != nil {
		t.Fatalf("open target db: %v", err)
	}
	var count, usageSeq int64
	if err := targetDB.QueryRow(`select count(*) from usage_events`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("0d hot window usage_events count = (%d, %v), want 0", count, err)
	}
	if err := targetDB.QueryRow(`select seq from sqlite_sequence where name = 'usage_events'`).Scan(&usageSeq); err != nil || usageSeq != totalEvents {
		t.Fatalf("0d hot window usage_events sqlite_sequence = (%d, %v), want %d", usageSeq, err, totalEvents)
	}
	bf, found, err := upgradebackfill.New(targetDB).Get(ctx)
	if err != nil || !found {
		t.Fatalf("read backfill row = (%+v, %t, %v)", bf, found, err)
	}
	if bf.Status != model.UpgradeBackfillStatusPending || bf.HotCopiedEvents != 0 || bf.TotalSourceEvents != totalEvents || bf.HotWindowMS != 0 {
		t.Fatalf("0d backfill row = %+v, want pending hot=0 total=%d", bf, totalEvents)
	}
	_ = targetDB.Close()

	// Reconcile must succeed cleanly with 0 hot days compared.
	lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("acquire lock for reconcile: %v", err)
	}
	targetLock, err := processlock.Acquire(TargetDatabasePath(targetRoot))
	if err != nil {
		_ = lock.Close()
		t.Fatalf("acquire target lock for 0d reconcile: %v", err)
	}
	rec, err := Reconcile(ctx, Options{
		LegacyRoot: volume.root,
		TargetRoot: targetRoot,
		BundleDir:  bundleDir,
		Lock:       lock,
		TargetLock: targetLock,
	})
	_ = targetLock.Close()
	_ = lock.Close()
	if err != nil {
		t.Fatalf("0d deferred Reconcile failed: %v", err)
	}
	if rec.HistoryMode != string(model.UpgradeHistoryModeDeferred) || rec.DeferredHistoryBeforeMS <= 0 {
		t.Fatalf("0d reconcile header = (mode=%q cutoff=%d)", rec.HistoryMode, rec.DeferredHistoryBeforeMS)
	}
}

func TestDeferredCopyInAllHotImmediatelyCompleted(t *testing.T) {
	ctx := context.Background()
	volume, _, hotCount := newDeferredLegacyVolume(t, false, true)
	targetRoot := canonicalTempDir(t)
	bundleDir := canonicalTempDir(t)

	lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	_, err = CopyIn(ctx, Options{
		LegacyRoot:      volume.root,
		DeclaredVersion: pinnedSourceVersion(),
		TargetRoot:      targetRoot,
		BundleDir:       bundleDir,
		HistoryMode:     model.UpgradeHistoryModeDeferred,
		Lock:            lock,
	})
	_ = lock.Close()
	if err != nil {
		t.Fatalf("all-hot deferred CopyIn failed: %v", err)
	}

	targetDB, err := managersqlite.Open(TargetDatabasePath(targetRoot))
	if err != nil {
		t.Fatalf("open target db: %v", err)
	}
	defer func() { _ = targetDB.Close() }()

	bf, found, err := upgradebackfill.New(targetDB).Get(ctx)
	if err != nil || !found {
		t.Fatalf("read backfill row = (%+v, %t, %v)", bf, found, err)
	}
	if bf.Status != model.UpgradeBackfillStatusCompleted ||
		bf.TotalSourceEvents != hotCount ||
		bf.HotCopiedEvents != hotCount ||
		bf.CompletedAtMS == nil || *bf.CompletedAtMS <= 0 ||
		bf.VerifiedAtMS == nil || *bf.VerifiedAtMS <= 0 {
		t.Fatalf("all-hot backfill row = %+v, want completed with positive CompletedAtMS & VerifiedAtMS", bf)
	}
}

func TestStageGatesValidateDeferredReconciliationRules(t *testing.T) {
	ctx := context.Background()
	db, err := managersqlite.Open(filepath.Join(t.TempDir(), "gate.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	const fp = "fp-source-after"
	const validCutoff int64 = 1773360000000 // 2026-03-13T00:00:00Z

	baseOperation := func(ev ReconcileEvidence) model.UpgradeOperation {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshal evidence: %v", err)
		}
		return model.UpgradeOperation{
			Stage:                  model.UpgradeStageReconcile,
			SourceFingerprintAfter: fp,
			Reconciliation:         json.RawMessage(raw),
		}
	}

	validDeferred := ReconcileEvidence{
		SourceFingerprint:       fp,
		HistoryMode:             string(model.UpgradeHistoryModeDeferred),
		DeferredHistoryBeforeMS: validCutoff,
		Domains: []ReconcileDomainReport{
			{Domain: ReconcileDomainRetained, Applicable: true, SourceDays: 2, ComparedDays: 2, Mismatches: []ReconcileMismatch{}},
			{Domain: ReconcileDomainPricing, Applicable: false, Reason: ReasonDeferredBackfill, Mismatches: []ReconcileMismatch{}},
			{Domain: ReconcileDomainCoverage, Applicable: true, SourceDays: 0, ComparedDays: 0, Mismatches: []ReconcileMismatch{}},
			{Domain: ReconcileDomainHistory, Applicable: false, Reason: ReasonDeferredBackfill, Mismatches: []ReconcileMismatch{}},
		},
		ParityGapDays:      []string{},
		MismatchDays:       []string{},
		AcknowledgedDays:   []string{},
		UnacknowledgedDays: []string{},
		IncompleteDays:     []ReconcileMarkedDay{},
	}
	gateCodes := durableReconcileCodes{
		invalid:     UpgradeErrorCPAStageConflict,
		fingerprint: UpgradeErrorCPAStageConflict,
		unacked:     UpgradeErrorReconcileMismatch,
	}

	// Forged deferred reconciliation without a persisted backfill row must be rejected.
	if _, _, err := validateDurableReconciliationFrom(ctx, db, baseOperation(validDeferred), fp, gateCodes); err == nil {
		t.Fatal("deferred reconciliation without upgrade_historical_backfill row was accepted")
	} else if code, ok := UpgradeErrorCodeOf(err); !ok || code != UpgradeErrorCPAStageConflict {
		t.Fatalf("missing backfill error = %v (code=%q), want %s", err, code, UpgradeErrorCPAStageConflict)
	}

	// Deferred reconciliation with nil queryer must fail closed.
	if _, _, err := validateDurableReconciliationFrom(ctx, nil, baseOperation(validDeferred), fp, gateCodes); err == nil {
		t.Fatal("deferred reconciliation with nil queryer was accepted")
	}

	// Seed a matching backfill row; validDeferred now passes, while full/empty reconciliation fails.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin backfill init tx: %v", err)
	}
	if err := upgradebackfill.New(db).InitTx(ctx, tx, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           "/legacy/usage.sqlite",
		SourceDBSHA256:       strings.Repeat("a", 64),
		SourceFingerprint:    strings.Repeat("b", 64),
		HotWindowMS:          7 * utcDayMilliseconds,
		HotCutoffTimestampMS: validCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     10,
		TotalSourceEvents:    10,
		HotCopiedEvents:      5,
		UpdatedAtMS:          1_000,
	}); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx backfill: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit backfill init tx: %v", err)
	}

	if _, established, err := validateDurableReconciliationFrom(ctx, db, baseOperation(validDeferred), fp, gateCodes); err != nil {
		t.Fatalf("valid deferred evidence rejected: %v", err)
	} else if !slices.Contains(established, model.UpgradeDomainRetainedProjection) || slices.Contains(established, model.UpgradeDomainPricing) {
		t.Fatalf("unexpected established domains: %v", established)
	}

	// Full reconciliation on a store holding a backfill row must fail closed.
	fullOnBackfillStore := ReconcileEvidence{
		SourceFingerprint: fp,
		HistoryMode:       string(model.UpgradeHistoryModeFull),
		Domains: []ReconcileDomainReport{
			{Domain: ReconcileDomainRetained, Applicable: true, SourceDays: 2, ComparedDays: 2, Mismatches: []ReconcileMismatch{}},
			{Domain: ReconcileDomainCoverage, Applicable: true, SourceDays: 0, ComparedDays: 0, Mismatches: []ReconcileMismatch{}},
		},
		ParityGapDays:      []string{},
		MismatchDays:       []string{},
		AcknowledgedDays:   []string{},
		UnacknowledgedDays: []string{},
		IncompleteDays:     []ReconcileMarkedDay{},
	}
	if _, _, err := validateDurableReconciliationFrom(ctx, db, baseOperation(fullOnBackfillStore), fp, gateCodes); err == nil {
		t.Fatal("full reconciliation on store holding backfill row was accepted")
	}
	implicitFullOnBackfillStore := fullOnBackfillStore
	implicitFullOnBackfillStore.HistoryMode = ""
	if _, _, err := validateDurableReconciliationFrom(ctx, db, baseOperation(implicitFullOnBackfillStore), fp, gateCodes); err == nil {
		t.Fatal("implicit-full reconciliation on store holding backfill row was accepted")
	}

	// Deferred reconciliation with cutoff mismatching persisted backfill row must fail closed.
	mismatchedCutoff := validDeferred
	mismatchedCutoff.DeferredHistoryBeforeMS = validCutoff - utcDayMilliseconds
	if _, _, err := validateDurableReconciliationFrom(ctx, db, baseOperation(mismatchedCutoff), fp, gateCodes); err == nil {
		t.Fatal("deferred reconciliation with mismatched backfill cutoff was accepted")
	}

	invalidCases := []struct {
		name   string
		mutate func(*ReconcileEvidence)
	}{
		{
			name: "deferred-reason-in-full-mode",
			mutate: func(ev *ReconcileEvidence) {
				ev.HistoryMode = string(model.UpgradeHistoryModeFull)
				ev.DeferredHistoryBeforeMS = 0
			},
		},
		{
			name: "deferred-reason-with-empty-history-mode",
			mutate: func(ev *ReconcileEvidence) {
				ev.HistoryMode = ""
				ev.DeferredHistoryBeforeMS = 0
			},
		},
		{
			name: "deferred-mode-zero-cutoff",
			mutate: func(ev *ReconcileEvidence) {
				ev.DeferredHistoryBeforeMS = 0
			},
		},
		{
			name: "deferred-mode-non-midnight-cutoff",
			mutate: func(ev *ReconcileEvidence) {
				ev.DeferredHistoryBeforeMS = validCutoff + 3600_000
			},
		},
		{
			name: "deferred-reason-on-retained-domain",
			mutate: func(ev *ReconcileEvidence) {
				ev.Domains[0] = ReconcileDomainReport{
					Domain: ReconcileDomainRetained, Applicable: false, Reason: ReasonDeferredBackfill, Mismatches: []ReconcileMismatch{},
				}
			},
		},
		{
			name: "full-mode-with-nonzero-cutoff",
			mutate: func(ev *ReconcileEvidence) {
				ev.HistoryMode = string(model.UpgradeHistoryModeFull)
				ev.DeferredHistoryBeforeMS = validCutoff
				ev.Domains[1].Reason = "no source table"
				ev.Domains[3].Reason = "no source table"
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			ev := validDeferred
			ev.Domains = slices.Clone(validDeferred.Domains)
			tc.mutate(&ev)
			_, _, err := validateDurableReconciliationFrom(ctx, db, baseOperation(ev), fp, gateCodes)
			if err == nil {
				t.Fatalf("expected %s to fail closed, but got nil error", tc.name)
			}
			if code, ok := UpgradeErrorCodeOf(err); !ok || code != UpgradeErrorCPAStageConflict {
				t.Fatalf("error = %v (code=%q), want %s", err, code, UpgradeErrorCPAStageConflict)
			}
		})
	}
}

func TestDeferredCopyInCrashRecoveryResume(t *testing.T) {
	ctx := context.Background()
	errInterrupt := os.ErrDeadlineExceeded

	for _, tc := range []struct {
		name                string
		stopAt              string
		wantAlreadyComplete bool
	}{
		{name: "resume-after-target-restored", stopAt: "target-restored", wantAlreadyComplete: false},
		{name: "resume-after-recorded-before-cleanup", stopAt: "recorded", wantAlreadyComplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volume, _, _ := newDeferredLegacyVolume(t, true, true)
			targetRoot := canonicalTempDir(t)
			bundleDir := canonicalTempDir(t)

			lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
			if err != nil {
				t.Fatalf("acquire lock: %v", err)
			}
			_, err = CopyIn(ctx, Options{
				LegacyRoot:      volume.root,
				DeclaredVersion: pinnedSourceVersion(),
				TargetRoot:      targetRoot,
				BundleDir:       bundleDir,
				HistoryMode:     model.UpgradeHistoryModeDeferred,
				Lock:            lock,
				checkpoint: func(stage string) error {
					if stage == tc.stopAt {
						return errInterrupt
					}
					return nil
				},
			})
			_ = lock.Close()
			if err == nil {
				t.Fatalf("expected interruption at %q, got nil", tc.stopAt)
			}

			// Retry without interruption must recover cleanly via thin backup revalidation/verification.
			lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
			if err != nil {
				t.Fatalf("re-acquire lock: %v", err)
			}
			res, err := CopyIn(ctx, Options{
				LegacyRoot:      volume.root,
				DeclaredVersion: pinnedSourceVersion(),
				TargetRoot:      targetRoot,
				BundleDir:       bundleDir,
				HistoryMode:     model.UpgradeHistoryModeDeferred,
				Lock:            lock,
			})
			_ = lock.Close()
			if err != nil {
				t.Fatalf("resume CopyIn after %q failed: %v", tc.stopAt, err)
			}
			if res.AlreadyComplete != tc.wantAlreadyComplete || res.Stage != model.UpgradeStageCopyIn {
				t.Fatalf("resumed result = %+v, want AlreadyComplete=%t Stage=copy_in", res, tc.wantAlreadyComplete)
			}
		})
	}
}

func TestDeferredCacheAccountingChangesTableClassifiedSkipEphemeral(t *testing.T) {
	class, ok := classifyDeferredSourceTable("usage_cache_accounting_v2_changes")
	if !ok || class != deferredTableSkipEphemeral {
		t.Fatalf("usage_cache_accounting_v2_changes class = (%q, %t), want (%q, true)", class, ok, deferredTableSkipEphemeral)
	}
	if slices.Contains(deferredCopyFullOrder, "usage_cache_accounting_v2_changes") {
		t.Fatal("usage_cache_accounting_v2_changes must not be in deferredCopyFullOrder")
	}
}

func TestThinArchivesMatchRejectsIntermediateSymlink(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	ref := thinDatabaseRefForVolume(t, volume)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	manifest, _, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}
	targetRoot := canonicalTempDir(t)
	paths := newTargetPaths(targetRoot)
	archiveMembers := sortedThinArchiveMembers(manifest)
	if len(archiveMembers) == 0 {
		t.Fatal("expected at least one archive member in legacy volume")
	}

	// Missing usage-archives directory returns (false, nil) so copy-in can stage it.
	matched, err := thinArchivesMatch(ctx, paths, manifest, archiveMembers)
	if err != nil || matched {
		t.Fatalf("thinArchivesMatch on absent target archives = (%t, %v), want (false, nil)", matched, err)
	}

	// Intermediate symlink under target usage-archives must be rejected with error.
	relocated := filepath.Join(canonicalTempDir(t), "relocated-archives")
	if err := os.MkdirAll(filepath.Join(relocated, "2026-03"), 0o755); err != nil {
		t.Fatalf("mkdir relocated: %v", err)
	}
	if err := os.Symlink(relocated, paths.Archives); err != nil {
		t.Fatalf("symlink target usage-archives: %v", err)
	}
	if _, err := thinArchivesMatch(ctx, paths, manifest, archiveMembers); err == nil {
		t.Fatal("thinArchivesMatch accepted symlinked target usage-archives")
	}
}

func TestDeferredPreflightSkipsParityAndReconcileSerializesEmptyParityGapDays(t *testing.T) {
	ctx := context.Background()
	volume, _, _ := newDeferredLegacyVolume(t, true, true)
	targetRoot := canonicalTempDir(t)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")

	preReport, err := Preflight(ctx, Options{
		LegacyRoot:  volume.root,
		TargetDir:   targetRoot,
		BundleDir:   bundleDir,
		HistoryMode: model.UpgradeHistoryModeDeferred,
	})
	if err != nil {
		t.Fatalf("deferred Preflight: %v", err)
	}
	if !preReport.Ready {
		t.Fatalf("deferred Preflight blocked: %+v", preReport.Blocked)
	}
	if preReport.ParityGaps.Applicable || preReport.ParityGaps.AffectedDates == nil || len(preReport.ParityGaps.AffectedDates) != 0 {
		t.Fatalf("deferred Preflight ParityGaps = %+v, want Applicable=false non-nil empty AffectedDates", preReport.ParityGaps)
	}
	var parityCheck Check
	for _, chk := range preReport.Checks {
		if chk.Name == CheckParity {
			parityCheck = chk
		}
	}
	if parityCheck.Status != StatusNotApplicable {
		t.Fatalf("deferred Preflight CheckParity = %+v, want %s", parityCheck, StatusNotApplicable)
	}

	lock := volume.lock(t)
	if _, err := CopyIn(ctx, Options{
		LegacyRoot:  volume.root,
		TargetRoot:  targetRoot,
		BundleDir:   bundleDir,
		HistoryMode: model.UpgradeHistoryModeDeferred,
		Lock:        lock,
	}); err != nil {
		_ = lock.Close()
		t.Fatalf("deferred CopyIn: %v", err)
	}
	targetLock, err := processlock.Acquire(TargetDatabasePath(targetRoot))
	if err != nil {
		_ = lock.Close()
		t.Fatalf("acquire target lock: %v", err)
	}
	recReport, err := Reconcile(ctx, Options{
		LegacyRoot: volume.root,
		TargetRoot: targetRoot,
		BundleDir:  bundleDir,
		Lock:       lock,
		TargetLock: targetLock,
	})
	_ = targetLock.Close()
	_ = lock.Close()
	if err != nil {
		t.Fatalf("deferred Reconcile: %v", err)
	}
	if recReport.ParityGapDays == nil || len(recReport.ParityGapDays) != 0 {
		t.Fatalf("deferred Reconcile ParityGapDays = %#v, want non-nil empty slice", recReport.ParityGapDays)
	}
	rawJSON, err := json.Marshal(recReport.ReconcileEvidence)
	if err != nil {
		t.Fatalf("marshal ReconcileEvidence: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"parityGapDays":[]`) {
		t.Fatalf("expected non-null empty parityGapDays in JSON, got %s", string(rawJSON))
	}
}

func TestNormalizeDeferredUsageEventRowDelegatesToCanonicalNormalizer(t *testing.T) {
	row := deferredUsageEventRow{
		timestampMS:         time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC).UnixMilli(),
		provider:            sql.NullString{String: "codex", Valid: true},
		executorType:        sql.NullString{String: "codex", Valid: true},
		model:               "gpt-5-codex",
		serviceTier:         sql.NullString{String: "default", Valid: true},
		requestServiceTier:  sql.NullString{String: "priority", Valid: true},
		responseServiceTier: sql.NullString{String: "default", Valid: true},
		inputTokens:         100,
		outputTokens:        40,
		cachedTokens:        25,
		totalTokens:         165,
		rawJSON:             sql.NullString{String: `{"usage":{"cache_input_mode":"separate_from_input"},"response_headers":{"x-request-id":"req-deferred-1"}}`, Valid: true},
		generate:            sql.NullInt64{Int64: 1, Valid: true},
		stream:              sql.NullInt64{Int64: 1, Valid: true},
	}

	normalizeDeferredUsageEventRow(&row)

	if !row.cacheInputMode.Valid || row.cacheInputMode.String != usage.CacheInputModeSeparate {
		t.Fatalf("cacheInputMode = %+v, want %q", row.cacheInputMode, usage.CacheInputModeSeparate)
	}
	if !row.normalizedUncachedInputTokens.Valid || row.normalizedUncachedInputTokens.Int64 != 100 ||
		!row.normalizedTotalInputTokens.Valid || row.normalizedTotalInputTokens.Int64 != 125 ||
		!row.normalizedCacheReadTokens.Valid || row.normalizedCacheReadTokens.Int64 != 25 {
		t.Fatalf("normalized tokens = (uncached=%+v total=%+v read=%+v), want valid (100, 125, 25)",
			row.normalizedUncachedInputTokens, row.normalizedTotalInputTokens, row.normalizedCacheReadTokens)
	}
	if !row.serviceTier.Valid || row.serviceTier.String != "priority" {
		t.Fatalf("serviceTier = %+v, want priority", row.serviceTier)
	}
	if !row.headerTraceID.Valid || row.headerTraceID.String != "req-deferred-1" {
		t.Fatalf("headerTraceID = %+v, want req-deferred-1", row.headerTraceID)
	}
	if !row.generate.Valid || row.generate.Int64 != 1 || !row.stream.Valid || row.stream.Int64 != 1 {
		t.Fatalf("generate/stream = (%+v, %+v), want valid 1/1", row.generate, row.stream)
	}
}

func TestNormalizeDeferredUsageEventRowCorrectsDerivedTotalParity(t *testing.T) {
	baseTS := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC).UnixMilli()

	claudeRow := deferredUsageEventRow{
		timestampMS:     baseTS,
		provider:        sql.NullString{String: "anthropic", Valid: true},
		model:           "claude-sonnet-4-5",
		inputTokens:     80,
		outputTokens:    40,
		reasoningTokens: 10,
		cacheReadTokens: 20,
		totalTokens:     130,
		rawJSON:         sql.NullString{String: `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}`, Valid: true},
	}
	normalizeDeferredUsageEventRow(&claudeRow)
	if !claudeRow.normalizedTotalInputTokens.Valid || claudeRow.normalizedTotalInputTokens.Int64 != 100 || claudeRow.totalTokens != 140 {
		t.Fatalf("claude deferred row = (I=%+v T=%d), want (100, 140)", claudeRow.normalizedTotalInputTokens, claudeRow.totalTokens)
	}

	geminiAliasRow := deferredUsageEventRow{
		timestampMS:     baseTS,
		authType:        sql.NullString{String: "aistudio", Valid: true},
		model:           "custom-alias",
		inputTokens:     100,
		outputTokens:    30,
		reasoningTokens: 10,
		cachedTokens:    20,
		totalTokens:     0,
		rawJSON:         sql.NullString{String: `{"model":"custom-alias","auth_type":"aistudio","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}}`, Valid: true},
	}
	normalizeDeferredUsageEventRow(&geminiAliasRow)
	if !geminiAliasRow.normalizedTotalInputTokens.Valid || geminiAliasRow.normalizedTotalInputTokens.Int64 != 100 || geminiAliasRow.totalTokens != 140 {
		t.Fatalf("gemini alias deferred row = (I=%+v T=%d), want (100, 140)", geminiAliasRow.normalizedTotalInputTokens, geminiAliasRow.totalTokens)
	}
}

func TestDeferredCopyInReconcileVerifyWithCorrectedHotDerivedTotal(t *testing.T) {
	ctx := context.Background()
	hotTS := time.Date(2026, time.March, 20, 16, 15, 0, 0, time.UTC)
	seedHotClaudeSQL := fmt.Sprintf(`insert into usage_events (
		event_hash, timestamp_ms, timestamp, provider, executor_type, model, requested_model, resolved_model,
		api_key_hash, input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, total_tokens,
		raw_json, created_at_ms
	) values (
		'hot-ta2-claude-130', %d, '%s', 'anthropic', 'claude', 'claude-sonnet-4-5', 'claude-sonnet-4-5', 'claude-sonnet-4-5',
		'key-ta2', 80, 40, 10, 20, 130,
		'{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}', %d
	)`, hotTS.UnixMilli(), hotTS.Format(time.RFC3339), hotTS.UnixMilli())

	t.Run("corrected hot derived total passes CopyIn, Reconcile, and Verify", func(t *testing.T) {
		volume, _, _ := newDeferredLegacyVolume(t, true, true)
		execRawSQL(t, volume.databasePath(), seedHotClaudeSQL)
		targetRoot := canonicalTempDir(t)
		bundleDir := canonicalTempDir(t)

		lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
		if err != nil {
			t.Fatalf("acquire source lock: %v", err)
		}
		_, err = CopyIn(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetRoot:      targetRoot,
			BundleDir:       bundleDir,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			Lock:            lock,
		})
		_ = lock.Close()
		if err != nil {
			t.Fatalf("deferred CopyIn: %v", err)
		}

		targetDBPath := TargetDatabasePath(targetRoot)
		targetDB, err := managersqlite.Open(targetDBPath)
		if err != nil {
			t.Fatalf("open target db: %v", err)
		}
		var gotInput, gotTotal int64
		if err := targetDB.QueryRow(`select normalized_total_input_tokens, total_tokens from usage_events where event_hash = 'hot-ta2-claude-130'`).
			Scan(&gotInput, &gotTotal); err != nil {
			_ = targetDB.Close()
			t.Fatalf("query copied hot Claude event: %v", err)
		}
		_ = targetDB.Close()
		if gotInput != 100 || gotTotal != 140 {
			t.Fatalf("copied hot Claude event = (I=%d T=%d), want (100, 140)", gotInput, gotTotal)
		}

		lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
		if err != nil {
			t.Fatalf("acquire source lock for reconcile: %v", err)
		}
		targetLock, err := processlock.Acquire(targetDBPath)
		if err != nil {
			_ = lock.Close()
			t.Fatalf("acquire target lock for reconcile: %v", err)
		}
		recReport, err := Reconcile(ctx, Options{
			LegacyRoot: volume.root,
			TargetRoot: targetRoot,
			BundleDir:  bundleDir,
			Lock:       lock,
			TargetLock: targetLock,
		})
		_ = targetLock.Close()
		_ = lock.Close()
		if err != nil {
			t.Fatalf("deferred Reconcile with corrected hot total: %v", err)
		}
		if len(recReport.MismatchDays) != 0 || len(recReport.IncompleteDays) != 0 {
			t.Fatalf("unexpected mismatch/incomplete days: %+v", recReport)
		}

		_, err = ExternalConnect(ctx, ExternalConnectOptions{
			TargetRoot:    targetRoot,
			BaseURL:       verifyExternalAddress,
			ManagementKey: externalTestKey,
			observeExternalVersion: func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
				return cpa.ClassifyExternalVersion("v8.0.55"), nil
			},
			readExternalKeys: func(context.Context, string, string) (cpa.ExternalKeySnapshot, error) {
				return cpa.ExternalKeySnapshot{Keys: []string{"client-key-1"}, SourceSHA256: strings.Repeat("a", 64)}, nil
			},
			readV8Config: func(context.Context, string, string) (cpa.V8ConfigObservation, error) {
				return cpa.V8ConfigObservation{BaseURL: verifyExternalAddress, ClientKeyCount: 1}, nil
			},
			proveModelSurface: func(context.Context, string, string) error { return nil },
		})
		if err != nil {
			t.Fatalf("ExternalConnect: %v", err)
		}
		key, _, err := security.LoadOrCreateDataKey("", filepath.Join(targetRoot, dataKeyFileName))
		if err != nil {
			t.Fatalf("load data key: %v", err)
		}
		protector, err := security.NewProtector(key)
		if err != nil {
			t.Fatalf("new protector: %v", err)
		}
		v2DB, err := managersqlite.Open(targetDBPath)
		if err != nil {
			t.Fatalf("open v2 db: %v", err)
		}
		if err := store.New(v2DB, protector).SaveManagerConfig(ctx, model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    verifyExternalAddress,
				ManagementKey: externalTestKey,
			},
		}); err != nil {
			_ = v2DB.Close()
			t.Fatalf("save CPA connection: %v", err)
		}
		_ = v2DB.Close()

		verifyRes, err := Verify(ctx, VerifyOptions{
			LegacyRoot:      volume.root,
			TargetRoot:      targetRoot,
			ControlBasePath: "/cpamp-deferred-ta2",
			BundleDir:       bundleDir,
			observeExternalVersion: func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
				return cpa.ClassifyExternalVersion("v8.0.55"), nil
			},
			readExternalKeys: func(context.Context, string, string) (cpa.ExternalKeySnapshot, error) {
				return cpa.ExternalKeySnapshot{Keys: []string{"client-key-1"}, SourceSHA256: strings.Repeat("a", 64)}, nil
			},
			readV8Config: func(context.Context, string, string) (cpa.V8ConfigObservation, error) {
				return cpa.V8ConfigObservation{BaseURL: verifyExternalAddress, ClientKeyCount: 1}, nil
			},
			proveModelSurface: func(context.Context, string, string) error { return nil },
		})
		if err != nil || !verifyRes.Complete || verifyRes.Stage != model.UpgradeStageComplete {
			t.Fatalf("deferred Verify with corrected hot total = (complete=%t stage=%s err=%v), want complete", verifyRes.Complete, verifyRes.Stage, err)
		}
	})

	t.Run("tampering target hot total to normalizable 150 still fails pre-completion Reconcile", func(t *testing.T) {
		volume, _, _ := newDeferredLegacyVolume(t, true, true)
		execRawSQL(t, volume.databasePath(), seedHotClaudeSQL)
		targetRoot := canonicalTempDir(t)
		bundleDir := canonicalTempDir(t)

		lock, err := processlock.AcquireExistingReadOnly(volume.databasePath())
		if err != nil {
			t.Fatalf("acquire source lock: %v", err)
		}
		_, err = CopyIn(ctx, Options{
			LegacyRoot:      volume.root,
			DeclaredVersion: pinnedSourceVersion(),
			TargetRoot:      targetRoot,
			BundleDir:       bundleDir,
			HistoryMode:     model.UpgradeHistoryModeDeferred,
			Lock:            lock,
		})
		_ = lock.Close()
		if err != nil {
			t.Fatalf("deferred CopyIn: %v", err)
		}

		// Tamper target total_tokens to 150 (a value that normalization would rewrite back to 140),
		// proving target observation stays raw and catches target corruption.
		targetDBPath := TargetDatabasePath(targetRoot)
		tamperDB, err := managersqlite.Open(targetDBPath)
		if err != nil {
			t.Fatalf("open target db for tamper check: %v", err)
		}
		if _, err := tamperDB.Exec(`update usage_events set total_tokens = 150 where event_hash = 'hot-ta2-claude-130'`); err != nil {
			_ = tamperDB.Close()
			t.Fatalf("tamper target hot event: %v", err)
		}
		_ = tamperDB.Close()

		lock, err = processlock.AcquireExistingReadOnly(volume.databasePath())
		if err != nil {
			t.Fatalf("acquire source lock for tamper reconcile: %v", err)
		}
		targetLock, err := processlock.Acquire(targetDBPath)
		if err != nil {
			_ = lock.Close()
			t.Fatalf("acquire target lock for tamper reconcile: %v", err)
		}
		tamperReport, tamperErr := Reconcile(ctx, Options{
			LegacyRoot: volume.root,
			TargetRoot: targetRoot,
			BundleDir:  bundleDir,
			Lock:       lock,
			TargetLock: targetLock,
		})
		_ = targetLock.Close()
		_ = lock.Close()
		if tamperErr == nil || len(tamperReport.MismatchDays) == 0 {
			t.Fatalf("expected tamper reconcile mismatch, got report=%+v err=%v", tamperReport, tamperErr)
		}
	})
}

func TestMaterializeThinTargetVerifiesDigestAndRejectsSymlink(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)
	ref := thinDatabaseRefForVolume(t, volume)
	bundleDir := filepath.Join(canonicalTempDir(t), "bundle")
	manifest, manifestSHA, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}

	t.Run("digest mismatch in thin backup data-key rejected before publish", func(t *testing.T) {
		badBundle := filepath.Join(canonicalTempDir(t), "bad-digest-bundle")
		m, sha, err := CreateThinReferenceBackup(ctx, volume.root, badBundle, ref)
		if err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		if err := os.WriteFile(filepath.Join(badBundle, thinDataKeyMemberName), []byte(strings.Repeat("z", 32)), 0o600); err != nil {
			t.Fatalf("tamper bundle data-key: %v", err)
		}
		targetRoot := canonicalTempDir(t)
		paths := newTargetPaths(targetRoot)
		if _, _, _, err := materializeThinTarget(ctx, paths, badBundle, m, sha, Result{SourceFingerprintBefore: "fp-before", SourceFingerprintAfter: "fp-before"}); err == nil {
			t.Fatal("materializeThinTarget published tampered data-key despite manifest digest mismatch")
		}
		if _, statErr := os.Lstat(paths.DataKey); !os.IsNotExist(statErr) {
			t.Fatalf("tampered data.key leaked into target root: err=%v", statErr)
		}
	})

	t.Run("symlinked data-key in thin backup rejected", func(t *testing.T) {
		symBundle := filepath.Join(canonicalTempDir(t), "sym-bundle")
		m, sha, err := CreateThinReferenceBackup(ctx, volume.root, symBundle, ref)
		if err != nil {
			t.Fatalf("CreateThinReferenceBackup: %v", err)
		}
		externalKey := filepath.Join(canonicalTempDir(t), "external.key")
		origKey, err := os.ReadFile(filepath.Join(symBundle, thinDataKeyMemberName))
		if err != nil {
			t.Fatalf("read key: %v", err)
		}
		if err := os.WriteFile(externalKey, origKey, 0o600); err != nil {
			t.Fatalf("write external key: %v", err)
		}
		keyPath := filepath.Join(symBundle, thinDataKeyMemberName)
		if err := os.Remove(keyPath); err != nil {
			t.Fatalf("remove bundle key: %v", err)
		}
		if err := os.Symlink(externalKey, keyPath); err != nil {
			t.Fatalf("symlink bundle key: %v", err)
		}
		targetRoot := canonicalTempDir(t)
		paths := newTargetPaths(targetRoot)
		if _, _, _, err := materializeThinTarget(ctx, paths, symBundle, m, sha, Result{SourceFingerprintBefore: "fp-before", SourceFingerprintAfter: "fp-before"}); err == nil {
			t.Fatal("materializeThinTarget accepted symlinked bundle data-key")
		}
	})

	_ = manifest
	_ = manifestSHA
}

func TestMaterializeThinTargetSetsOwnerOnlyArchivePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission mode bits do not apply on Windows")
	}

	ctx := context.Background()
	volume := newLegacyVolume(t)
	ref := thinDatabaseRefForVolume(t, volume)
	bundleDir := filepath.Join(canonicalTempDir(t), "perm-bundle")
	manifest, manifestSHA, err := CreateThinReferenceBackup(ctx, volume.root, bundleDir, ref)
	if err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}
	archiveMembers := sortedThinArchiveMembers(manifest)
	if len(archiveMembers) == 0 {
		t.Fatal("expected at least one archive member in legacy volume")
	}

	targetRoot := canonicalTempDir(t)
	paths := newTargetPaths(targetRoot)
	if _, _, _, err := materializeThinTarget(ctx, paths, bundleDir, manifest, manifestSHA, Result{
		SourceKind:              SourceKindUpgradedLegacy,
		SourceFingerprintBefore: "fp-before",
		SourceFingerprintAfter:  "fp-before",
	}); err != nil {
		t.Fatalf("materializeThinTarget: %v", err)
	}

	rootInfo, err := os.Stat(paths.Archives)
	if err != nil {
		t.Fatalf("stat usage-archives: %v", err)
	}
	if perm := rootInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("usage-archives dir mode = %04o, want 0700", perm)
	}

	for _, member := range archiveMembers {
		rel := strings.TrimPrefix(member, archivesDirName+"/")
		dstPath := filepath.Join(paths.Archives, filepath.FromSlash(rel))
		dirInfo, err := os.Stat(filepath.Dir(dstPath))
		if err != nil {
			t.Fatalf("stat archive subdir for %s: %v", member, err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("archive subdir %s mode = %04o, want 0700", filepath.Dir(dstPath), perm)
		}
		fileInfo, err := os.Stat(dstPath)
		if err != nil {
			t.Fatalf("stat archive file %s: %v", dstPath, err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("archive file %s mode = %04o, want 0600", dstPath, perm)
		}
	}
}
