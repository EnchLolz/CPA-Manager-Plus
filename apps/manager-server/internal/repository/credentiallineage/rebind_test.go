package credentiallineage_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

const rebindAudit = "upgrade_credential_runtime_rebinds"
const rebindRuns = "upgrade_credential_runtime_rebind_runs"

func execRebind(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func runtimeRows(t *testing.T, db *sql.DB, query string, args ...any) [][]any {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for rows.Next() {
		values, dest := make([]any, len(cols)), make([]any, len(cols))
		for i := range dest {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		out = append(out, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func expectRuntimeRows(t *testing.T, db *sql.DB, query string, want ...[]any) {
	t.Helper()
	if got := runtimeRows(t, db, query); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", query, got, want)
	}
}

func rebindLink(old, next string) domain.LineageLink {
	return domain.LineageLink{
		Provider: "codex", CredentialKind: domain.CredentialKindOAuthFile,
		OldFileName: old + ".json", OldAuthIndex: old, NewFileName: next + ".json", NewAuthIndex: next,
		AccountSnapshot: "member@example.test", AccountIDSnapshot: "ws",
		ProvenanceKind: domain.ProvenanceUpgradeVerified, UpgradeOperationID: 17,
		UpgradeAttempt: "attempt-A", DestinationRuntimeGeneration: "42", Status: domain.LinkStatusActive,
		ValidFromMS: 10, ValidUntilMS: 30, CreatedAtMS: 31, UpdatedAtMS: 31,
	}.Normalize()
}

func completedVersions(links ...domain.LineageLink) map[string]string {
	versions := make(map[string]string, len(links))
	for _, link := range links {
		versions[link.ComputeLineageKey()] = domain.RuntimeRebindLinkSemanticDigest(link)
	}
	return versions
}

func TestRuntimeRebindLinkSemanticDigest(t *testing.T) {
	link := rebindLink("old", "head")
	link.OldSourceAuthID, link.NewSourceAuthID, link.ProjectIDSnapshot = "source-old", "source-new", "project"
	digest := domain.RuntimeRebindLinkSemanticDigest(link)
	if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != 32 {
		t.Fatalf("digest = %q, want an opaque 64-hex value", digest)
	}
	for _, tc := range []struct {
		field  string
		change func(*domain.LineageLink)
	}{
		{"old source", func(l *domain.LineageLink) { l.OldSourceAuthID += "-revised" }},
		{"new source", func(l *domain.LineageLink) { l.NewSourceAuthID += "-revised" }},
		{"account snapshot", func(l *domain.LineageLink) { l.AccountSnapshot = "another@example.test" }},
		{"account ID", func(l *domain.LineageLink) { l.AccountIDSnapshot += "-revised" }},
		{"project ID", func(l *domain.LineageLink) { l.ProjectIDSnapshot += "-revised" }},
		{"provenance", func(l *domain.LineageLink) { l.ProvenanceKind = domain.ProvenanceOperatorConfirmed }},
		{"operation ID", func(l *domain.LineageLink) { l.UpgradeOperationID++ }},
		{"attempt", func(l *domain.LineageLink) { l.UpgradeAttempt += "-revised" }},
		{"generation", func(l *domain.LineageLink) { l.DestinationRuntimeGeneration = "43" }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			revised := link
			tc.change(&revised)
			if domain.RuntimeRebindLinkSemanticDigest(revised) == digest {
				t.Fatal("semantic field change did not change the digest")
			}
		})
	}
	metadata := link
	metadata.SourceCaptureID, metadata.SourceDigest, metadata.EvidenceSummary = "updated-capture", "updated-digest", "updated-evidence"
	metadata.ID, metadata.LineageKey, metadata.Provider, metadata.CredentialKind = 99, "other-key", "other-provider", "other-kind"
	metadata.OldAuthIndex, metadata.OldFileName, metadata.NewAuthIndex, metadata.NewFileName = "other-old", "other-old.json", "other-new", "other-new.json"
	metadata.MemberDiscriminator = "other-member"
	metadata.ValidFromMS, metadata.ValidUntilMS, metadata.CreatedAtMS, metadata.UpdatedAtMS = 12, 32, 33, 34
	revokedAt := int64(35)
	metadata.Status, metadata.RevokedAtMS, metadata.RevokeReason = domain.LinkStatusRevoked, &revokedAt, "updated-reason"
	if domain.RuntimeRebindLinkSemanticDigest(metadata) != digest {
		t.Fatal("metadata and graph locator changes affected the semantic digest")
	}
	a, b := link, link
	a.OldSourceAuthID, a.NewSourceAuthID = "a", "bc"
	b.OldSourceAuthID, b.NewSourceAuthID = "ab", "c"
	if domain.RuntimeRebindLinkSemanticDigest(a) == domain.RuntimeRebindLinkSemanticDigest(b) {
		t.Fatal("changing a field boundary did not change the digest")
	}
}

func insertRuntimeLink(t *testing.T, db *sql.DB, link domain.LineageLink) {
	t.Helper()
	link = link.Normalize()
	// Direct inserts let the tests model ambiguous data that normal upserts refuse.
	execRebind(t, db, `insert into upgrade_credential_lineage_links (
		lineage_key, provider, credential_kind, old_auth_index, old_file_name, new_auth_index, new_file_name,
		member_discriminator, account_snapshot, account_id_snapshot, provenance_kind, upgrade_operation_id,
		upgrade_attempt, destination_runtime_generation, valid_from_ms, valid_until_ms, status, created_at_ms, updated_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		link.LineageKey, link.Provider, link.CredentialKind, link.OldAuthIndex, link.OldFileName, link.NewAuthIndex, link.NewFileName,
		link.MemberDiscriminator, link.AccountSnapshot, link.AccountIDSnapshot, link.ProvenanceKind, link.UpgradeOperationID,
		link.UpgradeAttempt, link.DestinationRuntimeGeneration, link.ValidFromMS, link.ValidUntilMS, link.Status, link.CreatedAtMS, link.UpdatedAtMS)
}

func insertRuntimeState(t *testing.T, db *sql.DB, file, index string, updated, disabled, recover, eligibility, hits int64, autoDisabled any) {
	t.Helper()
	execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, account_snapshot,
		evidence_json, status, recover_at_ms, disabled_at_ms, pre_disabled_state, created_at_ms, updated_at_ms)
		values (?, ?, 'rate', 'codex', 'member@example.test', '{"workspace":"ws","member":"member@example.test"}', 'active', ?, ?, ?, 1, ?)`,
		file, index, recover, disabled, eligibility, updated)
	execRebind(t, db, `insert into account_action_candidates (auth_file_name, auth_index, action_type, reason_code, provider,
		account_snapshot, account_id_snapshot, status, auto_disable_eligible, hit_count, auto_disabled_at_ms, first_seen_at_ms,
		last_seen_at_ms, created_at_ms, updated_at_ms) values (?, ?, 'disable', ' exhausted ', 'codex', 'member@example.test', 'ws',
		'pending', ?, ?, ?, ?, ?, 1, ?)`, file, index, eligibility, hits, autoDisabled, disabled, recover, updated)
	execRebind(t, db, `insert into codex_inspection_disable_ownership (file_name, auth_index, provider, account_id, account_snapshot, disabled_at_ms, updated_at_ms)
		values (?, ?, 'codex', 'ws', 'member@example.test', ?, ?)`, file, index, disabled, updated)
}

func rebindOptions() domain.RebindRuntimeStateOptions {
	return domain.RebindRuntimeStateOptions{
		ProvenanceFilter: domain.ProvenanceUpgradeVerified, UpgradeOperationID: 17,
		UpgradeAttempt: "attempt-A", DestinationRuntimeGeneration: "42", NowMS: 100,
	}
}

func runRebind(t *testing.T, db *sql.DB, opts domain.RebindRuntimeStateOptions) domain.RebindRuntimeStateReport {
	t.Helper()
	report, err := credentiallineage.New(db).RebindRuntimeState(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func snapshotRuntime(t *testing.T, db *sql.DB) [][][]any {
	t.Helper()
	return [][][]any{
		runtimeRows(t, db, "select * from quota_cooldowns order by id"),
		runtimeRows(t, db, "select * from account_action_candidates order by id"),
		runtimeRows(t, db, "select * from codex_inspection_disable_ownership order by file_name, provider, auth_index, account_id, account_snapshot"),
	}
}

func assertStateUnchanged(t *testing.T, db *sql.DB, before [][][]any) {
	t.Helper()
	if got := snapshotRuntime(t, db); !reflect.DeepEqual(got, before) {
		t.Fatalf("runtime rows changed: got %v, want %v", got, before)
	}
}

func TestRuntimeRebindMovesOnlyLiveIndexedStateAndReplaysAudit(t *testing.T) {
	db := openTestDB(t)
	insertRuntimeLink(t, db, rebindLink("old", "head"))
	insertRuntimeState(t, db, "old.json", " OLD ", 150, 8, 80, 1, 3, nil)
	insertRuntimeState(t, db, "old.json", "", 11, 8, 80, 1, 3, nil)
	for _, status := range []string{"recovered", "skipped"} {
		execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
			values ('old.json', 'old', 'rate', ?, 80, 8, 1, 11)`, status)
	}
	for _, status := range []string{"ignored", "resolved", "deleted"} {
		execRebind(t, db, `insert into account_action_candidates (auth_file_name, auth_index, action_type, status, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms)
			values ('old.json', 'old', 'disable', ?, 8, 80, 1, 11)`, status)
	}
	execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
		values ('old.json', 'old', 'different-provider', 'gemini', 'active', 80, 8, 1, 11)`)

	assertHistoryUnchanged := guardHistoryIsolation(t, db)
	opts := rebindOptions()
	report := runRebind(t, db, opts)
	if !report.SchemaInitialized || report.Status() != "rebound" || report.ReboundCount != 3 || report.EvaluatedLinks != 1 || len(report.Items) != 3 {
		t.Fatalf("unexpected rebind report: %+v", report)
	}
	for _, item := range report.Items {
		if item.AffectedRows != 1 || item.CreatedAtMS != opts.NowMS || item.NewAuthIndex == item.OldAuthIndex {
			t.Fatalf("unexpected item: %+v", item)
		}
	}
	expectRuntimeRows(t, db, "select auth_file_name, auth_index, status, updated_at_ms from quota_cooldowns order by id",
		[]any{"head.json", "head", "active", int64(151)}, []any{"old.json", "", "active", int64(11)},
		[]any{"old.json", "old", "recovered", int64(11)}, []any{"old.json", "old", "skipped", int64(11)}, []any{"old.json", "old", "active", int64(11)})
	expectRuntimeRows(t, db, "select auth_file_name, auth_index, status, updated_at_ms, auto_disable_eligible from account_action_candidates order by id",
		[]any{"head.json", "head", "pending", int64(151), int64(0)}, []any{"old.json", "", "pending", int64(11), int64(1)},
		[]any{"old.json", "old", "ignored", int64(11), int64(0)}, []any{"old.json", "old", "resolved", int64(11), int64(0)}, []any{"old.json", "old", "deleted", int64(11), int64(0)})
	expectRuntimeRows(t, db, "select file_name, auth_index, updated_at_ms from codex_inspection_disable_ownership order by file_name",
		[]any{"head.json", "head", int64(151)}, []any{"old.json", "", int64(11)})
	assertHistoryUnchanged()
	repo := credentiallineage.New(db)
	replayed, err := repo.SummarizeRuntimeRebindsForOperation(context.Background(), 17, "attempt-A", "42")
	if err != nil || !replayed.Recorded || !reflect.DeepEqual(replayed, report) {
		t.Fatalf("replay = %+v, %v; want %+v", replayed, err, report)
	}
	if second := runRebind(t, db, opts); !second.Recorded || second.Status() != "no_op" || len(second.Items) != 0 {
		t.Fatalf("rerun = %+v", second)
	}
	replayed, err = repo.SummarizeRuntimeRebindsForOperation(context.Background(), 17, "attempt-A", "42")
	if err != nil || !replayed.Recorded || replayed.Status() != "no_op" || replayed.ReboundCount != 0 || len(replayed.Items) != 3 {
		t.Fatalf("no-op replay = %+v, %v; want exact last-run totals and historical audit", replayed, err)
	}
	expectRuntimeRows(t, db, "select upgrade_operation_id, upgrade_attempt, destination_runtime_generation, count(*) from "+rebindAudit+" group by 1,2,3",
		[]any{int64(17), "attempt-A", "42", int64(3)})
	for _, key := range []struct {
		op                  int64
		attempt, generation string
	}{{18, "attempt-A", "42"}, {17, "attempt-B", "42"}, {17, "attempt-A", "43"}} {
		filtered, err := repo.SummarizeRuntimeRebindsForOperation(context.Background(), key.op, key.attempt, key.generation)
		if err != nil || !filtered.SchemaInitialized || filtered.Recorded || filtered.RecordedStatus != "" || len(filtered.Items) != 0 {
			t.Fatalf("unrelated audit = %+v, %v", filtered, err)
		}
	}
}

func guardHistoryIsolation(t *testing.T, db *sql.DB) func() {
	t.Helper()
	execRebind(t, db, `insert into gateway_credential_identities values ('credential', 1, 'active', 77, 78)`)
	execRebind(t, db, `insert into gateway_credential_source_bindings (credential_id, runtime_identity, source_auth_id, auth_index,
		physical_name, provider, first_seen_at_ms, last_seen_at_ms) values ('credential','runtime','source','old','old.json','codex',77,78)`)
	execRebind(t, db, `insert into usage_events (event_hash, timestamp_ms, timestamp, model, auth_index, auth_file_snapshot, created_at_ms)
		values ('event', 70, '2000-01-01T00:00:00Z', 'model', 'old', 'old.json', 75)`)
	execRebind(t, db, `insert into account_quota_observations (observation_hash, account_key, provider, source, inventory_scope_key,
		inventory_mode, observed_at_ms, created_at_ms) values ('observation', 'account', 'codex', 'inspection', 'scope', 'full', 70, 75)`)
	tables := []string{"gateway_credential_source_bindings", "usage_events", "account_quota_observations", "account_quota_windows",
		"account_quota_window_activations", "account_quota_cycles", "account_quota_snapshots", "codex_inspection_results"}
	before := make(map[string][][]any, len(tables))
	for _, table := range tables {
		before[table] = runtimeRows(t, db, "select * from "+table)
		for _, op := range []string{"insert", "update", "delete"} {
			execRebind(t, db, fmt.Sprintf("create trigger isolate_%s_%s before %s on %s begin select raise(abort, 'history was mutated'); end", table, op, op, table))
		}
	}
	return func() {
		t.Helper()
		for _, table := range tables {
			expectRuntimeRows(t, db, "select * from "+table, before[table]...)
		}
	}
}

func TestRuntimeRebindMultiHopMergeAndDryRunParity(t *testing.T) {
	for _, headHasState := range []bool{false, true} {
		t.Run(fmt.Sprintf("head_has_state_%v", headHasState), func(t *testing.T) {
			db := openTestDB(t)
			insertRuntimeLink(t, db, rebindLink("a", "b"))
			insertRuntimeLink(t, db, rebindLink("b", "c"))
			insertRuntimeState(t, db, "a.json", "a", 120, 7, 93, 1, 5, int64(33))
			insertRuntimeState(t, db, "b.json", "b", 90, 11, 71, 1, 3, nil)
			if headHasState {
				insertRuntimeState(t, db, "c.json", "c", 25, 15, 81, 0, 2, int64(39))
			}
			ctx := context.Background()
			observer, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close()
			dataVersion := func() int64 {
				var v int64
				if err := observer.QueryRowContext(ctx, "pragma data_version").Scan(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			before, version := snapshotRuntime(t, db), dataVersion()
			opts := rebindOptions()
			opts.DryRun = true
			preview := runRebind(t, db, opts)
			if preview.Status() != "dry_run" || len(preview.Items) != 6 || preview.SkippedCount != 0 || len(preview.CompletedLineageVersions) != 0 {
				t.Fatalf("preview = %+v", preview)
			}
			assertStateUnchanged(t, db, before)
			expectRuntimeRows(t, db, "select * from "+rebindAudit)
			expectRuntimeRows(t, db, "select * from "+rebindRuns)
			if got := dataVersion(); got != version {
				t.Fatalf("dry run changed data_version: %d -> %d", version, got)
			}
			opts.DryRun, preview.DryRun = false, false
			preview.RecordedStatus, preview.Recorded = preview.Status(), true
			// Only apply commits the checkpoint; its runtime outcomes must match the preview.
			preview.CompletedLineageVersions = completedVersions(rebindLink("a", "b"), rebindLink("b", "c"))
			report := runRebind(t, db, opts)
			if !reflect.DeepEqual(report, preview) || dataVersion() == version {
				t.Fatalf("applied = %+v, want %+v and a changed data_version", report, preview)
			}
			wantMerged, wantHits := 3, int64(8)
			if headHasState {
				wantMerged, wantHits = 6, 10
			}
			if report.MergedCount != wantMerged || report.ReboundCount != 6-wantMerged {
				t.Fatalf("unexpected move/merge counts: %+v", report)
			}
			for i, item := range report.Items {
				wantKey := rebindLink("a", "b").LineageKey
				if i < 3 {
					wantKey = rebindLink("b", "c").LineageKey
				}
				if item.LineageKey != wantKey || item.NewAuthIndex != report.Items[0].NewAuthIndex || item.AffectedRows < 1 ||
					(item.Outcome == domain.RuntimeRebindOutcomeMerged && item.AffectedRows != 2) {
					t.Fatalf("item %d: %+v", i, item)
				}
			}
			expectRuntimeRows(t, db, "select auth_file_name, auth_index, recover_at_ms, disabled_at_ms, pre_disabled_state, updated_at_ms from quota_cooldowns where status='active'",
				[]any{"c.json", "c", int64(93), int64(7), int64(1), int64(121)})
			expectRuntimeRows(t, db, "select auth_file_name, auth_index, hit_count, first_seen_at_ms, last_seen_at_ms, auto_disable_eligible, auto_disabled_at_ms, updated_at_ms from account_action_candidates where status='pending'",
				[]any{"c.json", "c", wantHits, int64(7), int64(93), int64(0), int64(33), int64(121)})
			expectRuntimeRows(t, db, "select file_name, auth_index, disabled_at_ms, updated_at_ms from codex_inspection_disable_ownership",
				[]any{"c.json", "c", int64(7), int64(121)})
			for _, query := range []string{
				"select status, last_error, updated_at_ms from quota_cooldowns where auth_file_name = 'a.json'",
				"select status, last_error, updated_at_ms from account_action_candidates where auth_file_name = 'a.json'",
			} {
				status := "skipped"
				if strings.Contains(query, "account_action_candidates") {
					status = "ignored"
				}
				expectRuntimeRows(t, db, query, []any{status, "merged during credential lineage cutover", int64(121)})
			}
			if second := runRebind(t, db, opts); second.Status() != "no_op" {
				t.Fatalf("rerun = %+v", second)
			}
			expectRuntimeRows(t, db, "select count(*) from "+rebindAudit, []any{int64(6)})
		})
	}
}

func TestRuntimeRebindSameFileAndPreservesDestinationEligibility(t *testing.T) {
	db := openTestDB(t)
	link := rebindLink("old", "head")
	link.NewFileName = link.OldFileName
	insertRuntimeLink(t, db, link)
	insertRuntimeState(t, db, "old.json", "old", 21, 9, 40, 0, 5, nil)
	insertRuntimeState(t, db, "old.json", "head", 26, 7, 50, 1, 2, int64(35))
	r := runRebind(t, db, rebindOptions())
	if r.MergedCount != 3 {
		t.Fatalf("same-file report = %+v", r)
	}
	expectRuntimeRows(t, db, "select auto_disable_eligible, auto_disabled_at_ms, hit_count, updated_at_ms from account_action_candidates where status='pending'",
		[]any{int64(1), int64(35), int64(7), int64(101)})
	expectRuntimeRows(t, db, "select recover_at_ms, disabled_at_ms, pre_disabled_state, updated_at_ms from quota_cooldowns where status='active'",
		[]any{int64(50), int64(7), int64(1), int64(101)})
}

func TestRuntimeRebindFencesDeleteIntents(t *testing.T) {
	for _, tc := range []struct{ name, file, revoked string }{
		{"physical_source", "OLD.JSON", "[]"},
		{"physical_destination", "HEAD.JSON", "[]"},
		{"revoked_source", "different.json", `[{"file_name":"  OLD.JSON  ","provider":"codex","auth_index":" OLD "}]`},
		{"revoked_destination", "different.json", `[{"file_name":" HEAD.JSON ","auth_index":"HEAD"}]`},
		{"stored_model_shape", "different.json", `[{"FileName":"HEAD.JSON","Provider":"codex","AuthIndex":"HEAD","AccountID":"ws"}]`},
		{"corrupt_ownership", "uncertain.json", `[{"file_name":`},
		{"blank_ownership", "uncertain.json", ""},
		{"whitespace_ownership", "uncertain.json", " \t\n "},
		{"revoked_file_wide", "different.json", `[{"file_name":" HEAD.JSON ","auth_index":""}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			insertRuntimeLink(t, db, rebindLink("old", "head"))
			insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
			execRebind(t, db, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation,
				physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('intent', 'runtime', '42', ?, 'owner', 9, ?)`, tc.file, tc.revoked)
			const intents = "select * from gateway_credential_delete_intents"
			before, beforeIntents := snapshotRuntime(t, db), runtimeRows(t, db, intents)
			r := runRebind(t, db, rebindOptions())
			if r.Status() != "skipped" || len(r.Items) != 3 || r.SkippedPendingDeleteCount != 3 {
				t.Fatalf("report = %+v", r)
			}
			assertStateUnchanged(t, db, before)
			expectRuntimeRows(t, db, intents, beforeIntents...)
			expectRuntimeRows(t, db, "select affected_rows, outcome from "+rebindAudit+" group by 1,2",
				[]any{int64(0), string(domain.RuntimeRebindOutcomeSkippedPendingDeleteIntent)})
		})
	}
}

func TestRuntimeRebindFencesLegacyUniqueIndexes(t *testing.T) {
	db := openTestDB(t)
	insertRuntimeLink(t, db, rebindLink("old", "head"))
	insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
	insertRuntimeState(t, db, "head.json", "other", 35, 9, 70, 0, 1, nil)
	execRebind(t, db, "create unique index idx_quota_cooldowns_active_owner on quota_cooldowns(auth_file_name, owner) where status='active'")
	execRebind(t, db, "create unique index idx_account_action_candidates_pending_file_action on account_action_candidates(auth_file_name, action_type) where status='pending'")
	before := snapshotRuntime(t, db)
	r := runRebind(t, db, rebindOptions())
	if r.Status() != "rebound_with_skips" || r.SkippedLegacyIndexCount != 2 || r.ReboundCount != 1 {
		t.Fatalf("report = %+v", r)
	}
	after := snapshotRuntime(t, db)
	if !reflect.DeepEqual(before[:2], after[:2]) {
		t.Fatalf("cooldowns or candidates changed: before=%v after=%v", before[:2], after[:2])
	}
	expectRuntimeRows(t, db, "select count(*) from codex_inspection_disable_ownership where file_name='head.json' and auth_index='head'", []any{int64(1)})
}

func TestRuntimeRebindChecksCodexWorkspaceAndMemberEvidence(t *testing.T) {
	for _, mismatch := range []string{"workspace", "member", "malformed_explicit", "malformed_project_marker"} {
		t.Run(mismatch, func(t *testing.T) {
			db := openTestDB(t)
			link := rebindLink("old", "head")
			link.MemberDiscriminator = "id:virtual|acct:ws|member:member@example.test"
			link.CredentialKind = domain.CredentialKindPluginVirtual
			link.AccountSnapshot, link.AccountIDSnapshot = "", "" // Discriminator is sufficient evidence.
			insertRuntimeLink(t, db, link)
			insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
			switch mismatch {
			case "workspace":
				execRebind(t, db, `update quota_cooldowns set evidence_json='{"workspace":"WS","member":"member@example.test"}'`)
				execRebind(t, db, "update account_action_candidates set account_id_snapshot='WS'")
				execRebind(t, db, "update codex_inspection_disable_ownership set account_id='WS'")
			case "member":
				execRebind(t, db, `update quota_cooldowns set evidence_json='{"workspace":"ws","member":"other@example.test"}', account_snapshot='other@example.test'`)
				execRebind(t, db, "update account_action_candidates set account_snapshot='other@example.test'")
				execRebind(t, db, "update codex_inspection_disable_ownership set account_snapshot='other@example.test'")
			case "malformed_explicit":
				execRebind(t, db, `update quota_cooldowns set evidence_json='{"workspace":42,"member":"member@example.test"}'`)
				execRebind(t, db, "update account_action_candidates set account_id_snapshot='wrong'")
				execRebind(t, db, "update codex_inspection_disable_ownership set account_id='wrong'")
			case "malformed_project_marker":
				execRebind(t, db, "update upgrade_credential_lineage_links set project_id_snapshot='codex-account-id:v1:'")
			}
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, rebindOptions())
			if r.SkippedIdentityMismatchCount != 3 || r.SkippedCount != 3 {
				t.Fatalf("report = %+v", r)
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindChecksIdentityAcrossEveryEdge(t *testing.T) {
	for _, tc := range []struct {
		name, accountID, snapshot, project string
		wantMove                           bool
	}{
		{name: "different_account", accountID: "other"},
		{name: "different_account_snapshot", snapshot: "other@example.test"},
		{name: "different_plain_account_snapshot", snapshot: "account-label"},
		{name: "different_project", project: "project-b"},
		{name: "different_marked_account", project: "codex-account-id:v1:other"},
		{name: "malformed_marker", project: "codex-account-id:v1:"},
		{name: "malformed_marker_rejected_by_history_graph", project: "codex-account-id:v1:   "},
		{name: "blank_optional_evidence", wantMove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, merge := range []bool{false, true} {
				t.Run(fmt.Sprintf("merge_%v", merge), func(t *testing.T) {
					db := openTestDB(t)
					for _, link := range []domain.LineageLink{rebindLink("a", "b"), rebindLink("b", "c"), rebindLink("c", "d")} {
						insertRuntimeLink(t, db, link)
					}
					// Write stored snapshots directly so normalization cannot strip marker provenance.
					execRebind(t, db, `update upgrade_credential_lineage_links set project_id_snapshot='project-a' where old_auth_index in ('a','c')`)
					execRebind(t, db, `update upgrade_credential_lineage_links set account_id_snapshot=?, account_snapshot=?, project_id_snapshot=? where old_auth_index='b'`,
						tc.accountID, tc.snapshot, tc.project)
					insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
					if merge {
						insertRuntimeState(t, db, "d.json", "d", 35, 9, 70, 0, 1, nil)
					}
					before := snapshotRuntime(t, db)
					r := runRebind(t, db, rebindOptions())
					if !tc.wantMove {
						if r.SkippedIdentityMismatchCount != 3 || r.SkippedCount != 3 || r.ReboundCount+r.MergedCount != 0 {
							t.Fatalf("incompatible intermediate identity did not fence cutover: %+v", r)
						}
						assertStateUnchanged(t, db, before)
						return
					}
					if r.SkippedCount != 0 || (!merge && r.ReboundCount != 3) || (merge && r.MergedCount != 3) {
						t.Fatalf("blank intermediate identity blocked cutover: %+v", r)
					}
					expectRuntimeRows(t, db, "select auth_file_name, auth_index from quota_cooldowns where status='active'", []any{"d.json", "d"})
					expectRuntimeRows(t, db, "select auth_file_name, auth_index from account_action_candidates where status='pending'", []any{"d.json", "d"})
					expectRuntimeRows(t, db, "select file_name, auth_index from codex_inspection_disable_ownership", []any{"d.json", "d"})
				})
			}
		})
	}
}

func TestRuntimeRebindConflictsWithIncompatibleTargetRows(t *testing.T) {
	db := openTestDB(t)
	link := rebindLink("old", "head")
	link.AccountSnapshot, link.AccountIDSnapshot = "", ""
	insertRuntimeLink(t, db, link)
	insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
	insertRuntimeState(t, db, "head.json", "head", 35, 9, 70, 0, 1, nil)
	execRebind(t, db, `update quota_cooldowns set evidence_json='{"workspace":"other","member":"member@example.test"}' where auth_index='head'`)
	execRebind(t, db, "update account_action_candidates set provider='gemini' where auth_index='head'")
	before := snapshotRuntime(t, db)
	r := runRebind(t, db, rebindOptions())
	if r.SkippedConflictCount != 2 || r.MergedCount != 1 {
		t.Fatalf("report = %+v", r)
	}
	after := snapshotRuntime(t, db)
	if !reflect.DeepEqual(before[:2], after[:2]) {
		t.Fatalf("incompatible target was modified")
	}
}

func TestRuntimeRebindMergeChecksIntermediateIdentityAgainstTarget(t *testing.T) {
	db := openTestDB(t)
	for i, link := range []domain.LineageLink{rebindLink("a", "b"), rebindLink("b", "c"), rebindLink("c", "d")} {
		if i != 1 {
			link.AccountIDSnapshot, link.AccountSnapshot = "", ""
		}
		insertRuntimeLink(t, db, link)
	}
	insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
	insertRuntimeState(t, db, "d.json", "d", 35, 9, 70, 0, 1, nil)
	execRebind(t, db, `delete from codex_inspection_disable_ownership;
		update quota_cooldowns set account_snapshot='', evidence_json='' where auth_index='a';
		update quota_cooldowns set evidence_json='{"workspace":"other"}' where auth_index='d';
		update account_action_candidates set account_snapshot='', account_id_snapshot='' where auth_index='a';
		update account_action_candidates set account_id_snapshot='other' where auth_index='d'`)
	before := snapshotRuntime(t, db)
	if r := runRebind(t, db, rebindOptions()); r.SkippedConflictCount != 2 || r.SkippedCount != 2 || r.ReboundCount+r.MergedCount != 0 {
		t.Fatalf("destination disagreed with intermediate evidence: %+v", r)
	}
	assertStateUnchanged(t, db, before)
}

func TestRuntimeRebindRejectsAmbiguousGraph(t *testing.T) {
	for _, scenario := range []string{"fork", "cycle", "independent_convergence", "inconsistent_eras", "member_lane", "revoked", "generation"} {
		t.Run(scenario, func(t *testing.T) {
			db := openTestDB(t)
			ab := rebindLink("a", "b")
			opts := rebindOptions()
			wantConflict := 3
			switch scenario {
			case "fork":
				execRebind(t, db, "drop index idx_upgrade_cred_lineage_active_old")
				insertRuntimeLink(t, db, rebindLink("a", "c"))
				wantConflict = 6
			case "cycle":
				insertRuntimeLink(t, db, rebindLink("b", "a"))
			case "independent_convergence":
				insertRuntimeLink(t, db, rebindLink("c", "b"))
				insertRuntimeState(t, db, "c.json", "c", 22, 9, 90, 1, 2, nil)
				wantConflict = 6
			case "inconsistent_eras":
				bc := rebindLink("b", "c")
				bc.ValidFromMS, bc.ValidUntilMS = 1, 5
				insertRuntimeLink(t, db, bc)
			case "member_lane":
				other := rebindLink("a", "c")
				other.MemberDiscriminator = "id:virtual"
				other.ProvenanceKind = domain.ProvenanceOperatorConfirmed
				insertRuntimeLink(t, db, other) // Filter must not hide the fork.
			case "revoked":
				ab.Status = domain.LinkStatusRevoked
				wantConflict = 0
			case "generation":
				bc := rebindLink("b", "c")
				bc.DestinationRuntimeGeneration = "43"
				insertRuntimeLink(t, db, bc)
			}
			insertRuntimeLink(t, db, ab)
			insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, opts)
			if len(r.Items) != wantConflict || r.SkippedConflictCount != wantConflict || r.SkippedCount != wantConflict {
				t.Fatalf("report = %+v, want %d conflicts", r, wantConflict)
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindFiltersCandidateProvenanceOperationAndGeneration(t *testing.T) {
	db := openTestDB(t)
	for _, name := range []string{"matching", "manual", "other-op", "other-gen"} {
		link := rebindLink(name, name+"-head")
		switch name {
		case "manual":
			link.ProvenanceKind = domain.ProvenanceOperatorConfirmed
		case "other-op":
			link.UpgradeOperationID++
		case "other-gen":
			link.DestinationRuntimeGeneration = "43"
		}
		insertRuntimeLink(t, db, link)
		insertRuntimeState(t, db, name+".json", name, 20, 8, 51, 1, 1, nil)
	}
	opts := rebindOptions()
	if r := runRebind(t, db, opts); r.EvaluatedLinks != 1 || r.ReboundCount != 3 || r.Items[0].LineageKey != rebindLink("matching", "matching-head").LineageKey {
		t.Fatalf("upgrade filter report = %+v", r)
	}
	opts.ProvenanceFilter = domain.ProvenanceOperatorConfirmed
	opts.UpgradeOperationID = 999
	if r := runRebind(t, db, opts); r.EvaluatedLinks != 0 || r.ReboundCount != 0 {
		t.Fatalf("operation filter with manual provenance = %+v", r)
	}
	opts.UpgradeOperationID = 0
	if r := runRebind(t, db, opts); r.EvaluatedLinks != 1 || r.ReboundCount != 3 || r.Items[0].LineageKey != rebindLink("manual", "manual-head").LineageKey {
		t.Fatalf("manual filter report = %+v", r)
	}
	opts.ProvenanceFilter, opts.DestinationRuntimeGeneration = "", ""
	if r := runRebind(t, db, opts); r.EvaluatedLinks != 4 || r.ReboundCount != 6 {
		t.Fatalf("unfiltered report = %+v", r)
	}
}

func TestRuntimeRebindRollsBackStateAndEarlierAuditRows(t *testing.T) {
	for _, point := range []string{"runtime", "audit", "run"} {
		t.Run(point, func(t *testing.T) {
			db := openTestDB(t)
			insertRuntimeLink(t, db, rebindLink("old", "head"))
			insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
			if point == "runtime" {
				execRebind(t, db, `create trigger refuse_runtime before update on codex_inspection_disable_ownership
					begin select raise(abort, 'fixture refusal'); end`)
			} else if point == "audit" {
				execRebind(t, db, `create trigger refuse_audit before insert on upgrade_credential_runtime_rebinds
					when new.target_table = 'codex_inspection_disable_ownership' begin select raise(abort, 'fixture refusal'); end`)
			} else {
				execRebind(t, db, `create trigger refuse_run before insert on upgrade_credential_runtime_rebind_runs
					begin select raise(abort, 'fixture refusal'); end`)
			}
			before := snapshotRuntime(t, db)
			r, err := credentiallineage.New(db).RebindRuntimeState(context.Background(), rebindOptions())
			if err == nil || !strings.Contains(err.Error(), "fixture refusal") || len(r.Items) != 0 {
				t.Fatalf("unexpected report or error: %+v, %v", r, err)
			}
			assertStateUnchanged(t, db, before)
			expectRuntimeRows(t, db, "select * from "+rebindAudit)
			expectRuntimeRows(t, db, "select * from "+rebindRuns)
		})
	}
}

func TestRuntimeRebindOlderSchemas(t *testing.T) {
	t.Run("upgrade_operations_only", func(t *testing.T) {
		db, err := sqlite.OpenUpgradeOperations(filepath.Join(t.TempDir(), "operations.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		insertRuntimeLink(t, db, rebindLink("old", "head"))
		for _, dry := range []bool{true, false} {
			opts := rebindOptions()
			opts.DryRun = dry
			if r := runRebind(t, db, opts); !r.SchemaInitialized || r.EvaluatedLinks != 1 || r.Status() != "no_op" {
				t.Fatalf("operations-only report = %+v", r)
			}
		}
		expectRuntimeRows(t, db, `select name from sqlite_master where name in ('quota_cooldowns','account_action_candidates','codex_inspection_disable_ownership')`)
		expectRuntimeRows(t, db, "select * from "+rebindAudit)
	})
	for _, missing := range []string{"upgrade_credential_lineage_links", rebindAudit, rebindRuns} {
		t.Run(missing, func(t *testing.T) {
			db := openTestDB(t)
			insertRuntimeLink(t, db, rebindLink("old", "head"))
			insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
			execRebind(t, db, "drop table "+missing)
			before := snapshotRuntime(t, db)
			opts := rebindOptions()
			opts.DryRun = true
			preview := runRebind(t, db, opts)
			if preview.SchemaInitialized {
				t.Fatalf("missing-table preview = %+v", preview)
			}
			assertStateUnchanged(t, db, before)
			opts.DryRun = false
			r, err := credentiallineage.New(db).RebindRuntimeState(context.Background(), opts)
			if missing == "upgrade_credential_lineage_links" {
				if err != nil || !r.Recorded || r.Status() != "no_op" {
					t.Fatalf("missing links report = %+v, %v", r, err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "requires both audit tables") || preview.ReboundCount != 3 {
					t.Fatalf("missing audit: apply = %+v, %v; preview = %+v", r, err, preview)
				}
				replay, err := credentiallineage.New(db).SummarizeRuntimeRebindsForOperation(context.Background(), 17, "attempt-A", "42")
				if err != nil || replay.SchemaInitialized || replay.Recorded {
					t.Fatalf("missing audit replay = %+v, %v", replay, err)
				}
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindAuditIsOpaque(t *testing.T) {
	db := openTestDB(t)
	const email = "alice@example.com"
	const file = "oauth-alice@example.com.json"
	const accountID = "12345678-1234-1234-1234-123456789abc"
	oauth := rebindLink("old", "head")
	oauth.OldFileName, oauth.OldAuthIndex = file, email // A nonstandard index must not leak either.
	plugin := rebindLink("plug", "new")
	plugin.CredentialKind = domain.CredentialKindPluginVirtual
	plugin.MemberDiscriminator = "member:" + email + "|acct:" + accountID
	plugin.AccountSnapshot, plugin.AccountIDSnapshot = "", ""
	insertRuntimeLink(t, db, oauth)
	insertRuntimeLink(t, db, plugin)
	insertRuntimeState(t, db, file, email, 20, 8, 51, 1, 1, nil)
	insertRuntimeState(t, db, plugin.OldFileName, plugin.OldAuthIndex, 20, 8, 51, 1, 1, nil)
	report := runRebind(t, db, rebindOptions())
	if report.ReboundCount != 3 || report.SkippedIdentityMismatchCount != 3 {
		t.Fatalf("missing OAuth moves or plugin skips: %+v", report)
	}
	for _, item := range report.Items {
		for _, opaque := range []string{item.LineageKey, item.OldAuthIndex, item.NewAuthIndex} {
			if decoded, err := hex.DecodeString(opaque); err != nil || len(decoded) == 0 {
				t.Fatalf("expected opaque hex, got %q", opaque)
			}
		}
	}
	replayed, err := credentiallineage.New(db).SummarizeRuntimeRebindsForOperation(context.Background(), 17, "attempt-A", "42")
	if err != nil || !reflect.DeepEqual(report.Items, replayed.Items) {
		t.Fatalf("replay = %+v, %v", replayed, err)
	}
	for _, value := range []any{report, replayed, runtimeRows(t, db, "select * from "+rebindAudit), runtimeRows(t, db, "select * from "+rebindRuns)} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, sensitive := range []string{email, file, accountID, "member:" + email, "acct:" + accountID, plugin.MemberDiscriminator} {
			if strings.Contains(string(raw), sensitive) {
				t.Fatalf("audit exposed identity value %q: %s", sensitive, raw)
			}
		}
	}
}

func TestRuntimeRebindSkipSupersessionAndFailureReplay(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	repo := credentiallineage.New(db)
	opts := rebindOptions()
	insertRuntimeLink(t, db, rebindLink("old", "head"))
	insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
	// Two distinct cooldown rows can emit skips for the same lineage/table key.
	execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, account_snapshot,
		evidence_json, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
		select auth_file_name, auth_index, 'other-owner', provider, account_snapshot,
		evidence_json, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms from quota_cooldowns`)
	execRebind(t, db, `update quota_cooldowns set account_snapshot='other@example.test', evidence_json=''`)
	for i, wantStatus := range []string{"rebound_with_skips", "skipped", "rebound"} {
		opts.NowMS++
		if i == 2 {
			execRebind(t, db, `update quota_cooldowns set account_snapshot='member@example.test'`)
		}
		r := runRebind(t, db, opts)
		wantSkipped := 2
		if i == 2 {
			wantSkipped = 0
		}
		replay, err := repo.SummarizeRuntimeRebindsForOperation(ctx, 17, "attempt-A", "42")
		if err != nil || !replay.Recorded || r.Status() != wantStatus || replay.Status() != wantStatus ||
			replay.SkippedCount != wantSkipped || replay.SkippedIdentityMismatchCount != wantSkipped || replay.ReboundCount != r.ReboundCount || len(replay.Items) != 4 {
			t.Fatalf("run %d: report %+v; replay %+v, %v", i, r, replay, err)
		}
		expectRuntimeRows(t, db, "select count(*), count(case when outcome glob 'skipped_*' then 1 end) from "+rebindAudit,
			[]any{int64(4), int64(wantSkipped)})
	}
	wantFailed, err := repo.SummarizeRuntimeRebindsForOperation(ctx, 17, "attempt-A", "42")
	if err != nil || wantFailed.ReboundCount != 2 || !reflect.DeepEqual(wantFailed.CompletedLineageVersions, completedVersions(rebindLink("old", "head"))) {
		t.Fatalf("completed run before failure = %+v, %v", wantFailed, err)
	}
	wantFailed.RecordedStatus = "failed_nonblocking"
	// Trigger a real rollback, then record the failure without relying on the item table.
	insertRuntimeLink(t, db, rebindLink("again", "new"))
	insertRuntimeState(t, db, "again.json", "again", 20, 8, 51, 1, 1, nil)
	execRebind(t, db, `create trigger refuse_audit before insert on upgrade_credential_runtime_rebinds begin select raise(abort, 'fixture refusal'); end`)
	before := snapshotRuntime(t, db)
	if _, err := repo.RebindRuntimeState(ctx, opts); err == nil {
		t.Fatal("apply unexpectedly succeeded")
	}
	assertStateUnchanged(t, db, before)
	if err := repo.RecordRuntimeRebindRunFailure(ctx, 17, "attempt-A", "42", opts.NowMS+10); err != nil {
		t.Fatal(err)
	}
	for _, gen := range []string{"42", ""} {
		replay, err := repo.SummarizeRuntimeRebindsForOperation(ctx, 17, "attempt-A", gen)
		if err != nil || replay.Status() != "failed_nonblocking" || !reflect.DeepEqual(replay, wantFailed) {
			t.Fatalf("failed replay %q = %+v, %v", gen, replay, err)
		}
	}
}

func TestRuntimeRebindSupersedesSkipsWithoutReplacementItems(t *testing.T) {
	db := openTestDB(t)
	opts := rebindOptions()
	for _, link := range []domain.LineageLink{rebindLink("old", "head"), rebindLink("move", "moved"), rebindLink("merge", "merged")} {
		insertRuntimeLink(t, db, link)
	}
	for _, loc := range []string{"old", "move", "merge", "merged"} {
		insertRuntimeState(t, db, loc+".json", loc, 20, 8, 51, 1, 1, nil)
	}
	execRebind(t, db, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation,
		physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('intent', 'runtime', '42', 'old.json', 'owner', 9, '[]')`)
	if r := runRebind(t, db, opts); r.Status() != "rebound_with_skips" || r.SkippedPendingDeleteCount != 3 || r.ReboundCount != 3 || r.MergedCount != 3 {
		t.Fatalf("first run = %+v", r)
	}
	const successes = "select * from " + rebindAudit + " where outcome in ('rebound', 'merged') order by rowid"
	successfulAudit := runtimeRows(t, db, successes)
	execRebind(t, db, `update quota_cooldowns set status='skipped' where auth_index='old';
		update account_action_candidates set status='ignored' where auth_index='old';
		delete from codex_inspection_disable_ownership where auth_index='old'`)
	before := snapshotRuntime(t, db)
	opts.NowMS++
	if r := runRebind(t, db, opts); r.Status() != "no_op" || r.EvaluatedLinks != 3 || len(r.Items) != 0 {
		t.Fatalf("second run = %+v", r)
	}
	assertStateUnchanged(t, db, before)
	expectRuntimeRows(t, db, "select status, skipped_count from "+rebindRuns, []any{"no_op", int64(0)})
	expectRuntimeRows(t, db, "select * from "+rebindAudit+" where outcome glob 'skipped_*'")
	expectRuntimeRows(t, db, successes, successfulAudit...)
}

func TestRuntimeRebindIndependentPhysicalClaims(t *testing.T) {
	for _, scenario := range []string{"swap", "filtered_terminal", "filtered_intermediate", "wildcard_overlap", "explicit_overlap"} {
		t.Run(scenario, func(t *testing.T) {
			db := openTestDB(t)
			ab, other := rebindLink("a", "b"), rebindLink("x", "b")
			wantCount := 6
			switch scenario {
			case "swap":
				other = rebindLink("b", "a")
				ab.MemberDiscriminator, other.MemberDiscriminator = "member:alice@example.test", "member:bob@example.test"
			case "filtered_terminal", "filtered_intermediate":
				ab.MemberDiscriminator, other.MemberDiscriminator = "member:alice@example.test", "member:alice@example.test"
				bc := rebindLink("b", "c")
				bc.MemberDiscriminator = ab.MemberDiscriminator
				insertRuntimeLink(t, db, bc)
				other.ProvenanceKind = domain.ProvenanceOperatorConfirmed
				if scenario == "filtered_terminal" {
					other.NewFileName, other.NewAuthIndex = "c.json", "c"
				} else {
					other.MemberDiscriminator = "member:bob@example.test"
				}
				wantCount = 3 // Only A has a matching in-scope source row.
			case "wildcard_overlap":
				other.MemberDiscriminator = "member:bob@example.test"
			case "explicit_overlap":
				ab.MemberDiscriminator, other.MemberDiscriminator = "member:alice@example.test", "member:bob@example.test"
			}
			insertRuntimeLink(t, db, ab)
			insertRuntimeLink(t, db, other)
			insertRuntimeState(t, db, ab.OldFileName, ab.OldAuthIndex, 20, 8, 51, 1, 1, nil)
			insertRuntimeState(t, db, other.OldFileName, other.OldAuthIndex, 20, 8, 51, 1, 1, nil)
			// Use weak evidence, so a missing physical fence would permit a move.
			execRebind(t, db, `update quota_cooldowns set account_snapshot='', evidence_json='';
				update account_action_candidates set account_snapshot='', account_id_snapshot='';
				update codex_inspection_disable_ownership set account_snapshot='', account_id='';
				update upgrade_credential_lineage_links set account_snapshot='', account_id_snapshot=''`)
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, rebindOptions())
			if r.SkippedConflictCount != wantCount || r.ReboundCount+r.MergedCount != 0 || r.SkippedCount != wantCount {
				t.Fatalf("report = %+v, want %d physical conflicts", r, wantCount)
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindRestrictsWritesToAllowedLineagePaths(t *testing.T) {
	for _, scenario := range []string{"empty", "only_l2", "convergence", "partial_path", "entire_path", "unrestricted"} {
		t.Run(scenario, func(t *testing.T) {
			db := openTestDB(t)
			l1, l2 := rebindLink("a", "b"), rebindLink("x", "y")
			switch scenario {
			case "convergence":
				l1 = rebindLink("a", "y")
			case "partial_path", "entire_path":
				l2 = rebindLink("b", "c")
			}
			insertRuntimeLink(t, db, l1)
			insertRuntimeLink(t, db, l2)
			insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
			if scenario != "partial_path" && scenario != "entire_path" {
				insertRuntimeState(t, db, "x.json", "x", 20, 8, 51, 1, 1, nil)
			}
			opts := rebindOptions()
			opts.RestrictToLineageKeys = scenario != "unrestricted"
			switch scenario {
			case "partial_path", "unrestricted":
				opts.AllowedLineageKeys = []string{l1.LineageKey}
			case "entire_path":
				opts.AllowedLineageKeys = []string{l1.LineageKey, l2.LineageKey}
			case "only_l2", "convergence":
				opts.AllowedLineageKeys = []string{l2.LineageKey}
			}
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, opts)
			const owners = "select file_name, auth_index from codex_inspection_disable_ownership order by file_name"
			switch scenario {
			case "empty", "partial_path":
				if r.Status() != "no_op" || r.EvaluatedLinks != 0 || len(r.Items) != 0 {
					t.Fatalf("ineligible plans were evaluated: %+v", r)
				}
				assertStateUnchanged(t, db, before)
				expectRuntimeRows(t, db, "select * from "+rebindAudit)
			case "only_l2", "convergence":
				if r.EvaluatedLinks != 1 || len(r.Items) != 3 {
					t.Fatalf("expected only L2 items: %+v", r)
				}
				for _, item := range r.Items {
					if item.LineageKey != l2.LineageKey {
						t.Fatalf("evaluated an unallowed link: %+v", item)
					}
				}
				if scenario == "convergence" {
					if r.SkippedConflictCount != 3 || r.ReboundCount+r.MergedCount != 0 {
						t.Fatalf("unallowed active link did not fence L2: %+v", r)
					}
					assertStateUnchanged(t, db, before)
				} else {
					if r.ReboundCount != 3 || r.SkippedCount != 0 {
						t.Fatalf("L2 did not move: %+v", r)
					}
					expectRuntimeRows(t, db, owners, []any{"a.json", "a"}, []any{"y.json", "y"})
					for i, rows := range snapshotRuntime(t, db) {
						if !reflect.DeepEqual(rows[0], before[i][0]) {
							t.Fatalf("unallowed L1 row changed: %v", rows[0])
						}
					}
				}
			case "entire_path":
				if r.EvaluatedLinks != 2 || r.ReboundCount != 3 || r.SkippedCount != 0 {
					t.Fatalf("allowed multi-hop path did not move: %+v", r)
				}
				expectRuntimeRows(t, db, owners, []any{"c.json", "c"})
			case "unrestricted":
				if r.EvaluatedLinks != 2 || r.ReboundCount != 6 || r.SkippedCount != 0 {
					t.Fatalf("allowlist changed unrestricted behavior: %+v", r)
				}
			}
		})
	}
}

func TestRuntimeRebindRestrictedReplayPersistsScopedCumulativeOutcomes(t *testing.T) {
	for _, prior := range []string{"successful", "failed_after_completion", "failed_before_completion", "absent"} {
		t.Run(prior, func(t *testing.T) {
			ctx := context.Background()
			db := openTestDB(t)
			repo := credentiallineage.New(db)
			l1, l2 := rebindLink("a", "b"), rebindLink("x", "y")
			insertRuntimeLink(t, db, l1)
			insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
			insertRuntimeState(t, db, "b.json", "b", 35, 9, 70, 0, 1, nil)
			execRebind(t, db, `delete from quota_cooldowns where auth_index='b';
				update account_action_candidates set account_id_snapshot='other' where auth_index='b'`)
			opts := rebindOptions()
			opts.RestrictToLineageKeys, opts.AllowedLineageKeys = true, []string{l1.LineageKey}
			summary := func() domain.RebindRuntimeStateReport {
				t.Helper()
				r, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
				if err != nil || !r.Recorded {
					t.Fatalf("read run = %+v, %v", r, err)
				}
				return r
			}
			if r := runRebind(t, db, opts); r.Status() != "rebound_with_skips" || r.ReboundCount != 1 || r.MergedCount != 1 || r.SkippedConflictCount != 1 {
				t.Fatalf("first run = %+v", r)
			}
			first := summary()
			if !reflect.DeepEqual(first.CompletedLineageVersions, completedVersions(l1)) {
				t.Fatalf("first checkpoint = %v", first.CompletedLineageVersions)
			}
			hasPriorCompleted := prior == "successful" || prior == "failed_after_completion"
			if !hasPriorCompleted {
				// Keep item history with no run checkpoint, to detect accidental
				// cumulative counting even when the initial run failed or is absent.
				execRebind(t, db, "delete from "+rebindRuns)
			}
			if prior == "failed_after_completion" || prior == "failed_before_completion" {
				if err := repo.RecordRuntimeRebindRunFailure(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, opts.NowMS+1); err != nil {
					t.Fatal(err)
				}
				failed := summary()
				if failed.Status() != "failed_nonblocking" {
					t.Fatalf("failed checkpoint status = %+v", failed)
				}
				if hasPriorCompleted {
					first.RecordedStatus = "failed_nonblocking"
					if !reflect.DeepEqual(failed, first) {
						t.Fatalf("failure changed the completed checkpoint: got %+v, want %+v", failed, first)
					}
				} else {
					expectRuntimeRows(t, db, `select completed_lineage_versions_json, rebound_count, merged_count, skipped_count,
						skipped_pending_delete_count, skipped_conflict_count, skipped_legacy_index_count, skipped_identity_mismatch_count from `+rebindRuns,
						[]any{"{}", int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)})
					if len(failed.CompletedLineageVersions) != 0 || failed.LegacyCheckpoint {
						t.Fatalf("initial failure did not report an empty versioned checkpoint: %+v", failed)
					}
				}
			}
			insertRuntimeLink(t, db, l2)
			insertRuntimeState(t, db, "x.json", "x", 20, 8, 51, 1, 1, nil)
			opts.AllowedLineageKeys, opts.NowMS = []string{l2.LineageKey}, opts.NowMS+2
			if r := runRebind(t, db, opts); r.EvaluatedLinks != 1 || len(r.Items) != 3 || r.ReboundCount != 3 || r.SkippedCount+r.MergedCount != 0 {
				t.Fatalf("second run should evaluate only L2: %+v", r)
			}
			replay := summary()
			wantVersions := completedVersions(l2)
			if hasPriorCompleted {
				wantVersions[l1.LineageKey] = domain.RuntimeRebindLinkSemanticDigest(l1)
			}
			if len(replay.Items) != 6 || !reflect.DeepEqual(replay.CompletedLineageVersions, wantVersions) {
				t.Fatalf("replay = %+v; want checkpoint %v", replay, wantVersions)
			}
			if !hasPriorCompleted {
				if replay.Status() != "rebound" || replay.ReboundCount != 3 || replay.MergedCount+replay.SkippedCount != 0 {
					t.Fatalf("summary without a completed checkpoint should use current counts: %+v", replay)
				}
				return
			}
			if replay.Status() != "rebound_with_skips" || replay.ReboundCount != 4 || replay.MergedCount != 1 || replay.SkippedCount != 1 || replay.SkippedConflictCount != 1 {
				t.Fatalf("scoped replay lost L1 outcomes: %+v", replay)
			}
			execRebind(t, db, `update account_action_candidates set status='ignored' where auth_index='a'`)
			opts.AllowedLineageKeys, opts.NowMS = []string{l1.LineageKey}, opts.NowMS+1
			if r := runRebind(t, db, opts); r.Status() != "no_op" || r.EvaluatedLinks != 1 || len(r.Items) != 0 {
				t.Fatalf("third run should evaluate L1 with no live source: %+v", r)
			}
			replay = summary()
			if replay.Status() != "rebound" || replay.ReboundCount != 4 || replay.MergedCount != 1 || replay.SkippedCount != 0 || len(replay.Items) != 5 ||
				!reflect.DeepEqual(replay.CompletedLineageVersions, wantVersions) {
				t.Fatalf("scoped replay did not supersede the stale skip and retain its checkpoint: %+v", replay)
			}
		})
	}
}

func TestRuntimeRebindRestrictedCheckpointRecordsOnlyEvaluatedPlans(t *testing.T) {
	db := openTestDB(t)
	first, tail := rebindLink("old", "mid"), rebindLink("mid", "head")
	single, unrelated := rebindLink("single", "done"), rebindLink("unrelated", "other")
	outOfScope, revoked := rebindLink("outside", "elsewhere"), rebindLink("inactive", "retired")
	outOfScope.UpgradeOperationID++
	revoked.Status = domain.LinkStatusRevoked
	for _, link := range []domain.LineageLink{first, tail, single, unrelated, outOfScope, revoked} {
		insertRuntimeLink(t, db, link)
	}
	opts := rebindOptions()
	opts.RestrictToLineageKeys = true
	opts.AllowedLineageKeys = []string{first.LineageKey, single.LineageKey, outOfScope.LineageKey, revoked.LineageKey}
	// The allowed first edge has an unlisted tail. Only the single-hop in-scope
	// edge is evaluated, despite having no matching runtime rows or audit items.
	want := completedVersions(single)
	if r := runRebind(t, db, opts); r.Status() != "no_op" || r.EvaluatedLinks != 1 || len(r.Items) != 0 || !reflect.DeepEqual(r.CompletedLineageVersions, want) {
		t.Fatalf("run = %+v, want only the evaluated link checkpointed", r)
	}
	ctx := context.Background()
	repo := credentiallineage.New(db)
	replay, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
	if err != nil || !replay.Recorded || replay.LegacyCheckpoint || !reflect.DeepEqual(replay.CompletedLineageVersions, want) {
		t.Fatalf("empty-runtime checkpoint = %+v, %v; want %v", replay, err, want)
	}
	expectRuntimeRows(t, db, "select completed_lineage_versions_json from "+rebindRuns,
		[]any{fmt.Sprintf(`{%q:%q}`, single.LineageKey, want[single.LineageKey])})
}

func TestRuntimeRebindCheckpointRetainsAppliedEvidenceAfterFailure(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	repo := credentiallineage.New(db)
	opts := rebindOptions()
	a, b := rebindLink("a", "a-head"), rebindLink("b", "b-head")
	for _, link := range []domain.LineageLink{a, b} {
		insertRuntimeLink(t, db, link)
		insertRuntimeState(t, db, link.OldFileName, link.OldAuthIndex, 20, 8, 51, 1, 1, nil)
	}
	initial := runRebind(t, db, opts)
	if initial.ReboundCount != 6 || !reflect.DeepEqual(initial.CompletedLineageVersions, completedVersions(a, b)) {
		t.Fatalf("initial run = %+v", initial)
	}

	revised := b
	revised.AccountIDSnapshot = "new-workspace"
	newDigest := domain.RuntimeRebindLinkSemanticDigest(revised)
	if revised.ComputeLineageKey() != b.LineageKey || newDigest == initial.CompletedLineageVersions[b.LineageKey] {
		t.Fatal("identity evidence change should change only the semantic digest")
	}
	execRebind(t, db, `update upgrade_credential_lineage_links set account_id_snapshot = ? where lineage_key = ?`, revised.AccountIDSnapshot, b.LineageKey)
	execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, account_snapshot,
		evidence_json, status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
		values (?, ?, 'another-owner', 'codex', ?, '{"workspace":"new-workspace","member":"member@example.test"}', 'active', 51, 8, 1, 20)`,
		b.OldFileName, b.OldAuthIndex, b.AccountSnapshot)
	opts.RestrictToLineageKeys, opts.AllowedLineageKeys = true, []string{b.LineageKey}
	opts.NowMS++
	execRebind(t, db, `create trigger refuse_run_update before update on upgrade_credential_runtime_rebind_runs
		begin select raise(abort, 'fixture refusal'); end`)
	before := snapshotRuntime(t, db)
	if _, err := repo.RebindRuntimeState(ctx, opts); err == nil || !strings.Contains(err.Error(), "write runtime rebind run") {
		t.Fatalf("checkpoint write should fail: %v", err)
	}
	assertStateUnchanged(t, db, before)
	execRebind(t, db, `drop trigger refuse_run_update`)
	if err := repo.RecordRuntimeRebindRunFailure(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, opts.NowMS); err != nil {
		t.Fatal(err)
	}
	failed, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
	if err != nil || !failed.Recorded || failed.Status() != "failed_nonblocking" || failed.ReboundCount != 6 || len(failed.Items) != 6 ||
		!reflect.DeepEqual(failed.CompletedLineageVersions, initial.CompletedLineageVersions) {
		t.Fatalf("failure must retain applied digest, counts and audit: %+v, %v", failed, err)
	}

	opts.NowMS++
	want := completedVersions(a, revised)
	if applied := runRebind(t, db, opts); applied.ReboundCount != 1 || !reflect.DeepEqual(applied.CompletedLineageVersions, want) {
		t.Fatalf("retry did not apply the new evidence version: %+v", applied)
	}
	expectRuntimeRows(t, db, `select auth_file_name, auth_index from quota_cooldowns where owner = 'another-owner'`, []any{b.NewFileName, b.NewAuthIndex})
	replayed, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration)
	if err != nil || !replayed.Recorded || replayed.Status() != "rebound" || replayed.ReboundCount != 7 || len(replayed.Items) != 7 ||
		!reflect.DeepEqual(replayed.CompletedLineageVersions, want) {
		t.Fatalf("retry did not commit the new digest with cumulative counts: %+v, %v", replayed, err)
	}
}

func TestRuntimeRebindDistinguishesLegacyAndEmptyCheckpoints(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	repo := credentiallineage.New(db)
	opts := rebindOptions()
	execRebind(t, db, `alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json;
		insert into upgrade_credential_runtime_rebind_runs (upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, updated_at_ms)
		values (17, 'attempt-A', 'legacy-completed', 'skipped', 50), (17, 'attempt-A', 'legacy-failed', 'failed_nonblocking', 51)`)
	if err := sqlite.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if r := runRebind(t, db, opts); r.Status() != "no_op" || !r.Recorded || r.LegacyCheckpoint {
		t.Fatalf("fresh empty run = %+v", r)
	}
	for _, tc := range []struct {
		generation, status, raw string
		legacy                  bool
	}{
		{"legacy-completed", "skipped", "", true},
		{"legacy-failed", "failed_nonblocking", "", false},
		{opts.DestinationRuntimeGeneration, "no_op", "{}", false},
	} {
		t.Run(tc.generation, func(t *testing.T) {
			var raw string
			if err := db.QueryRow(`select completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs
				where destination_runtime_generation = ?`, tc.generation).Scan(&raw); err != nil || raw != tc.raw {
				t.Fatalf("checkpoint raw = %q, %v; want %q", raw, err, tc.raw)
			}
			r, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, tc.generation)
			if err != nil || !r.Recorded || r.Status() != tc.status || r.LegacyCheckpoint != tc.legacy || len(r.CompletedLineageVersions) != 0 {
				t.Fatalf("checkpoint = %+v, %v; want status %q and legacy=%v", r, err, tc.status, tc.legacy)
			}
		})
	}
}

const rebindCheckpointState = `select completed_lineage_versions_json, status, updated_at_ms,
	rebound_count, merged_count, skipped_count, skipped_pending_delete_count, skipped_conflict_count,
	skipped_legacy_index_count, skipped_identity_mismatch_count from ` + rebindRuns

func TestMaterializeLegacyRuntimeRebindCheckpoint(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	repo := credentiallineage.New(db)
	execRebind(t, db, `alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json;
		insert into upgrade_credential_runtime_rebind_runs (
			upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, updated_at_ms,
			rebound_count, merged_count, skipped_count, skipped_pending_delete_count, skipped_conflict_count,
			skipped_legacy_index_count, skipped_identity_mismatch_count)
		values (17, 'attempt-A', '42', 'rebound_with_skips', 50, 1, 2, 18, 3, 4, 5, 6);
		insert into upgrade_credential_runtime_rebind_runs (
			upgrade_operation_id, upgrade_attempt, destination_runtime_generation, status, updated_at_ms)
		values (18, 'attempt-A', '42', 'no_op', 51), (17, 'attempt-B', '42', 'no_op', 52),
			(17, 'attempt-A', '43', 'no_op', 53), (17, 'attempt-A', '44', 'failed_nonblocking', 54)`)
	if err := sqlite.Migrate(db); err != nil {
		t.Fatal(err)
	}
	keyA, keyB, digestA, digestB := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	const target = rebindCheckpointState + " where upgrade_operation_id = 17 and upgrade_attempt = 'attempt-A' and destination_runtime_generation = '42'"
	want := []any{"", "rebound_with_skips", int64(50), int64(1), int64(2), int64(18), int64(3), int64(4), int64(5), int64(6)}
	for _, tc := range []struct {
		name     string
		opID     int64
		versions map[string]string
		wantErr  string
	}{
		{"zero operation", 0, nil, "positive upgrade operation ID"},
		{"negative operation", -1, nil, "positive upgrade operation ID"},
		{"short key", 17, map[string]string{keyA: digestA, "abc": digestB}, "invalid lineage key or digest"},
		{"non-hex digest", 17, map[string]string{keyA: digestA, keyB: strings.Repeat("z", 64)}, "invalid lineage key or digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, tc.opID, "attempt-A", "42", tc.versions); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("materialize checkpoint error = %v, want %q", err, tc.wantErr)
			}
			expectRuntimeRows(t, db, target, want)
		})
	}
	if err := repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, 17, "attempt-A", "42", map[string]string{keyB: digestB, keyA: digestA}); err != nil {
		t.Fatal(err)
	}
	want[0] = fmt.Sprintf(`{%q:%q,%q:%q}`, keyA, digestA, keyB, digestB)
	expectRuntimeRows(t, db, target, want)
	const otherRows = `select updated_at_ms, completed_lineage_versions_json from upgrade_credential_runtime_rebind_runs where updated_at_ms != 50 order by updated_at_ms`
	other := [][]any{{int64(51), ""}, {int64(52), ""}, {int64(53), ""}, {int64(54), ""}}
	expectRuntimeRows(t, db, otherRows, other...)
	// Already-materialized, failed, and absent rows are all no-ops.
	for _, destGen := range []string{"42", "44", "45"} {
		if err := repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, 17, "attempt-A", destGen, map[string]string{keyA: digestB}); err != nil {
			t.Fatal(err)
		}
	}
	expectRuntimeRows(t, db, target, want)
	if err := repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, 17, "attempt-A", "43", nil); err != nil {
		t.Fatal(err)
	}
	other[2][1] = "{}"
	expectRuntimeRows(t, db, otherRows, other...)
}

func TestRuntimeRebindRequiresMaterializedLegacyCheckpoint(t *testing.T) {
	for _, scenario := range []string{"restricted replay succeeds", "restricted replay fails"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			db := openTestDB(t)
			repo := credentiallineage.New(db)
			opts := rebindOptions()
			a, b := rebindLink("a", "a-head"), rebindLink("b", "b-head")
			insertRuntimeLink(t, db, a)
			insertRuntimeState(t, db, a.OldFileName, a.OldAuthIndex, 20, 8, 51, 1, 1, nil)
			insertRuntimeState(t, db, a.NewFileName, a.NewAuthIndex, 35, 9, 70, 0, 1, nil)
			execRebind(t, db, `delete from quota_cooldowns where auth_index = 'a-head';
				update account_action_candidates set account_id_snapshot = 'other' where auth_index = 'a-head'`)
			if r := runRebind(t, db, opts); r.Status() != "rebound_with_skips" || r.ReboundCount != 1 || r.MergedCount != 1 || r.SkippedConflictCount != 1 {
				t.Fatalf("initial A run = %+v", r)
			}
			execRebind(t, db, `alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json`)
			if err := sqlite.Migrate(db); err != nil {
				t.Fatal(err)
			}
			insertRuntimeLink(t, db, b)
			insertRuntimeState(t, db, b.OldFileName, b.OldAuthIndex, 20, 8, 51, 1, 1, nil)
			initialTime := opts.NowMS
			opts.RestrictToLineageKeys, opts.AllowedLineageKeys, opts.NowMS = true, []string{b.LineageKey}, opts.NowMS+1
			before := snapshotRuntime(t, db)
			const auditQuery = "select * from " + rebindAudit + " order by rowid"
			auditBefore := runtimeRows(t, db, auditQuery)
			want := []any{"", "rebound_with_skips", initialTime, int64(1), int64(1), int64(1), int64(0), int64(1), int64(0), int64(0)}
			recordFailure := func() error {
				return repo.RecordRuntimeRebindRunFailure(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, opts.NowMS)
			}
			assertUnchanged := func() {
				t.Helper()
				assertStateUnchanged(t, db, before)
				expectRuntimeRows(t, db, auditQuery, auditBefore...)
				expectRuntimeRows(t, db, rebindCheckpointState, want)
			}
			if _, err := repo.RebindRuntimeState(ctx, opts); err == nil || !strings.Contains(err.Error(), "materializing the legacy checkpoint first") {
				t.Fatalf("restricted replay should reject an unmaterialized checkpoint: %v", err)
			}
			assertUnchanged()
			if err := recordFailure(); err == nil || !strings.Contains(err.Error(), "materializing the legacy checkpoint first") {
				t.Fatalf("failure recording should reject an unmaterialized checkpoint: %v", err)
			}
			assertUnchanged()

			baseline := completedVersions(a)
			if err := repo.MaterializeLegacyRuntimeRebindCheckpoint(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration, baseline); err != nil {
				t.Fatal(err)
			}
			if scenario == "restricted replay fails" {
				execRebind(t, db, `create trigger refuse_run_update before update on upgrade_credential_runtime_rebind_runs
					begin select raise(abort, 'fixture refusal'); end`)
				if _, err := repo.RebindRuntimeState(ctx, opts); err == nil || !strings.Contains(err.Error(), "write runtime rebind run") {
					t.Fatalf("B checkpoint write should fail: %v", err)
				}
				execRebind(t, db, `drop trigger refuse_run_update`)
				if err := recordFailure(); err != nil {
					t.Fatal(err)
				}
				want[0], want[1], want[2] = fmt.Sprintf(`{%q:%q}`, a.LineageKey, baseline[a.LineageKey]), "failed_nonblocking", opts.NowMS
				assertUnchanged()
				return
			}
			versions := completedVersions(a, b)
			if r := runRebind(t, db, opts); r.EvaluatedLinks != 1 || r.ReboundCount != 3 || !reflect.DeepEqual(r.CompletedLineageVersions, versions) {
				t.Fatalf("expected a B-only replay carrying both evidence versions: %+v", r)
			}
			encoded, err := json.Marshal(versions)
			if err != nil {
				t.Fatal(err)
			}
			want[0], want[2], want[3] = string(encoded), opts.NowMS, int64(4)
			expectRuntimeRows(t, db, rebindCheckpointState, want)
		})
	}
}

func TestRuntimeRebindRejectsInvalidCheckpoint(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	repo := credentiallineage.New(db)
	opts := rebindOptions()
	runRebind(t, db, opts)
	valid := strings.Repeat("a", 64)
	for _, tc := range []struct{ name, raw string }{
		{"array", `[]`},
		{"null_object", `null`},
		{"malformed", `{`},
		{"invalid_key", fmt.Sprintf(`{"invalid":%q}`, valid)},
		{"invalid_digest", fmt.Sprintf(`{%q:%q}`, valid, strings.Repeat("x", 64))},
		{"null_digest", fmt.Sprintf(`{%q:null}`, valid)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execRebind(t, db, `update upgrade_credential_runtime_rebind_runs set completed_lineage_versions_json = ?`, tc.raw)
			if _, err := repo.SummarizeRuntimeRebindsForOperation(ctx, opts.UpgradeOperationID, opts.UpgradeAttempt, opts.DestinationRuntimeGeneration); err == nil {
				t.Fatal("summary accepted an invalid checkpoint")
			}
			if _, err := repo.RebindRuntimeState(ctx, opts); err == nil {
				t.Fatal("apply accepted an invalid checkpoint")
			}
		})
	}
}

func TestRuntimeRebindFencesEveryEdgeInScopedPath(t *testing.T) {
	for _, depth := range []int{2, 3} {
		for hop := 1; hop < depth; hop++ {
			for _, field := range []string{"provenance", "operation", "generation"} {
				t.Run(fmt.Sprintf("depth%d/hop%d/%s", depth, hop+1, field), func(t *testing.T) {
					db := openTestDB(t)
					for i := range depth {
						link := rebindLink(string('a'+rune(i)), string('a'+rune(i+1)))
						if i == hop {
							switch field {
							case "provenance":
								link.ProvenanceKind = domain.ProvenanceOperatorConfirmed
							case "operation":
								link.UpgradeOperationID++
							case "generation":
								link.DestinationRuntimeGeneration = "43"
							}
						}
						insertRuntimeLink(t, db, link)
					}
					insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
					before := snapshotRuntime(t, db)
					r := runRebind(t, db, rebindOptions())
					if r.SkippedConflictCount != 3 || r.ReboundCount+r.MergedCount != 0 {
						t.Fatalf("out-of-scope path did not fence A: %+v", r)
					}
					assertStateUnchanged(t, db, before)
				})
			}
		}
	}
}

func TestRuntimeRebindFencesIntermediateDeleteIntent(t *testing.T) {
	for _, scenario := range []string{"current", "pre_rc_matching", "pre_rc_unrelated"} {
		t.Run(scenario, func(t *testing.T) {
			db := openTestDB(t)
			insertRuntimeLink(t, db, rebindLink("a", "b"))
			insertRuntimeLink(t, db, rebindLink("b", "c"))
			insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
			if scenario == "current" {
				execRebind(t, db, `insert into gateway_credential_delete_intents (id, runtime_identity, observed_runtime_generation,
					physical_name, owner_instance, created_at_ms, revoked_ownership_json) values ('intent', 'runtime', '42', 'B.JSON', 'owner', 9, '[]')`)
			} else {
				execRebind(t, db, `drop table gateway_credential_delete_intents; create table gateway_credential_delete_intents (physical_name text not null)`)
				name := "B.JSON"
				if scenario == "pre_rc_unrelated" {
					name = "unrelated.json"
				}
				execRebind(t, db, "insert into gateway_credential_delete_intents values (?)", name)
			}
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, rebindOptions())
			if scenario == "pre_rc_unrelated" {
				if r.ReboundCount != 3 || r.SkippedCount != 0 {
					t.Fatalf("unrelated pre-RC intent blocked rebind: %+v", r)
				}
				return
			}
			if r.SkippedPendingDeleteCount != 3 || r.ReboundCount != 0 {
				t.Fatalf("intermediate intent did not fence A: %+v", r)
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindSiblingMembersAreOrderIndependent(t *testing.T) {
	for _, aliceFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("alice_first_", aliceFirst), func(t *testing.T) {
			db := openTestDB(t)
			alice, bob := rebindLink("shared", "alice-head"), rebindLink("shared", "bob-head")
			alice.MemberDiscriminator, bob.MemberDiscriminator = "member:alice@example.test", "member:bob@example.test"
			alice.AccountSnapshot, bob.AccountSnapshot = "alice@example.test", "bob@example.test"
			// Sort order is determined by lineage key, not insertion order. Make
			// each member run first in one test case, independent of hash values.
			for i := 0; (alice.ComputeLineageKey() < bob.ComputeLineageKey()) != aliceFirst; i++ {
				bob.NewFileName = fmt.Sprintf("bob-%d.json", i)
			}
			insertRuntimeLink(t, db, alice)
			insertRuntimeLink(t, db, bob)
			insertRuntimeState(t, db, "shared.json", "shared", 20, 8, 51, 1, 1, nil)
			execRebind(t, db, `update quota_cooldowns set account_snapshot='alice@example.test', evidence_json='{"workspace":"ws","member":"alice@example.test"}';
				update account_action_candidates set account_snapshot='alice@example.test';
				update codex_inspection_disable_ownership set account_snapshot='alice@example.test'`)
			opts := rebindOptions()
			opts.DryRun = true
			for _, dry := range []bool{true, false} {
				opts.DryRun = dry
				r := runRebind(t, db, opts)
				if r.EvaluatedLinks != 2 || r.ReboundCount != 3 || r.SkippedCount != 0 || r.Items[0].LineageKey != alice.ComputeLineageKey() {
					t.Fatalf("sibling stole or misidentified the source: %+v", r)
				}
			}
		})
	}
}

func TestRuntimeRebindMalformedSiblingClaimRequiresDisagreeingEvidence(t *testing.T) {
	for _, attributed := range []bool{false, true} {
		t.Run(fmt.Sprint("attributed_", attributed), func(t *testing.T) {
			db := openTestDB(t)
			valid, malformed := rebindLink("shared", "valid-head"), rebindLink("shared", "malformed-head")
			valid.MemberDiscriminator = "member:valid@example.test"
			valid.AccountSnapshot = "valid@example.test"
			malformed.MemberDiscriminator = "member:other@example.test"
			malformed.AccountSnapshot = "other@example.test"
			insertRuntimeLink(t, db, valid)
			insertRuntimeLink(t, db, malformed)
			execRebind(t, db, `update upgrade_credential_lineage_links set project_id_snapshot='codex-account-id:v1:' where lineage_key=?`, malformed.ComputeLineageKey())
			var snapshot string
			if attributed {
				snapshot = valid.AccountSnapshot
			}
			execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider, account_snapshot,
				status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
				values ('shared.json', 'shared', 'rate', 'codex', ?, 'active', 51, 8, 1, 20)`, snapshot)
			before := snapshotRuntime(t, db)
			r := runRebind(t, db, rebindOptions())
			if attributed {
				if r.ReboundCount != 1 || r.SkippedConflictCount != 0 {
					t.Fatalf("disagreeing member evidence did not rule out the malformed sibling: %+v", r)
				}
				expectRuntimeRows(t, db, `select auth_file_name from quota_cooldowns`, []any{valid.NewFileName})
				return
			}
			if r.ReboundCount+r.MergedCount != 0 || r.SkippedConflictCount != 1 || len(r.Items) != 1 ||
				r.Items[0].LineageKey != valid.ComputeLineageKey() || r.Items[0].Outcome != domain.RuntimeRebindOutcomeSkippedConflict {
				t.Fatalf("unattributed row was not fenced by the malformed sibling: %+v", r)
			}
			assertStateUnchanged(t, db, before)
		})
	}
}

func TestRuntimeRebindFencesSimpleFoldSourceClaims(t *testing.T) {
	db := openTestDB(t)
	first, second := rebindLink("s", "first-head"), rebindLink("\u017f", "second-head")
	first.OldFileName, second.OldFileName = "shared.json", "shared.json"
	first.MemberDiscriminator, second.MemberDiscriminator = "member:first@example.test", "member:second@example.test"
	first.AccountSnapshot, second.AccountSnapshot = "first@example.test", "second@example.test"
	insertRuntimeLink(t, db, first)
	insertRuntimeLink(t, db, second)
	execRebind(t, db, `insert into quota_cooldowns (auth_file_name, auth_index, owner, provider,
		status, recover_at_ms, disabled_at_ms, created_at_ms, updated_at_ms)
		values ('shared.json', 's', 'rate', 'codex', 'active', 51, 8, 1, 20)`)
	before := snapshotRuntime(t, db)
	r := runRebind(t, db, rebindOptions())
	if r.EvaluatedLinks != 2 || r.SkippedConflictCount != 2 || r.SkippedCount != 2 || r.ReboundCount+r.MergedCount != 0 || len(r.Items) != 2 {
		t.Fatalf("unattributed source was not fenced by both SimpleFold claims: %+v", r)
	}
	for _, item := range r.Items {
		if item.Outcome != domain.RuntimeRebindOutcomeSkippedConflict || item.AffectedRows != 0 {
			t.Fatalf("unexpected conflict item: %+v", item)
		}
	}
	assertStateUnchanged(t, db, before)
}

func TestRuntimeRebindFencesCaseFoldedPhysicalOverlapOnRerun(t *testing.T) {
	for _, scenario := range []string{"source_destination", "shared_head", "physical_swap", "file_and_index_case", "index_simple_fold"} {
		t.Run(scenario, func(t *testing.T) {
			db := openTestDB(t)
			first, second := rebindLink("a", "b"), rebindLink("b", "c")
			wantConflicts := 3
			destinationIndex := "B"
			switch scenario {
			case "shared_head":
				second = rebindLink("x", "b")
			case "physical_swap":
				second = rebindLink("b", "a")
			case "file_and_index_case":
				first.NewFileName = "B.JSON"
			case "index_simple_fold":
				destinationIndex, second.OldAuthIndex = "s", "\u017f"
			}
			first.MemberDiscriminator, second.MemberDiscriminator = "id:first", "id:second"
			insertRuntimeLink(t, db, first)
			insertRuntimeLink(t, db, second)
			// Store the exact destination index without normalizing it on insertion.
			execRebind(t, db, `update upgrade_credential_lineage_links set new_auth_index=? where old_auth_index='a'`, destinationIndex)
			insertRuntimeState(t, db, "a.json", "a", 20, 8, 51, 1, 1, nil)
			if scenario == "shared_head" || scenario == "physical_swap" || scenario == "index_simple_fold" {
				insertRuntimeState(t, db, second.OldFileName, second.OldAuthIndex, 20, 8, 51, 1, 1, nil)
				wantConflicts = 6
			}
			before := snapshotRuntime(t, db)
			for i := range 2 {
				r := runRebind(t, db, rebindOptions())
				if r.SkippedConflictCount != wantConflicts || r.SkippedCount != wantConflicts || r.ReboundCount+r.MergedCount != 0 {
					t.Fatalf("run %d failed to fence cross-lane overlap: %+v", i+1, r)
				}
				assertStateUnchanged(t, db, before)
				expectRuntimeRows(t, db, "select count(*) from "+rebindAudit+" where outcome='skipped_conflict'", []any{int64(wantConflicts)})
			}
		})
	}
}

func TestRuntimeRebindDestinationKeyIsTrimmedAndCaseSensitive(t *testing.T) {
	db := openTestDB(t)
	insertRuntimeLink(t, db, rebindLink("old", "head"))
	insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
	insertRuntimeState(t, db, "head.json", " HEAD ", 35, 9, 70, 0, 1, nil)
	if r := runRebind(t, db, rebindOptions()); r.ReboundCount != 3 || r.MergedCount+r.SkippedCount != 0 {
		t.Fatalf("different case was treated as a collision: %+v", r)
	}
	expectRuntimeRows(t, db, "select auth_file_name, auth_index, status from quota_cooldowns order by id",
		[]any{"head.json", "head", "active"}, []any{"head.json", " HEAD ", "active"})
	expectRuntimeRows(t, db, "select auth_file_name, auth_index, status from account_action_candidates order by id",
		[]any{"head.json", "head", "pending"}, []any{"head.json", " HEAD ", "pending"})
	expectRuntimeRows(t, db, "select file_name, auth_index from codex_inspection_disable_ownership order by auth_index",
		[]any{"head.json", " HEAD "}, []any{"head.json", "head"})
}

func TestRuntimeRebindProviderRules(t *testing.T) {
	for _, tc := range []struct {
		name, linkProvider, sourceProvider, targetProvider string
		wantMoved, wantMerged, wantConflict                int
	}{
		{"vertex_source_not_alias", "vertex", "vertex-compat", "", 0, 0, 0},
		{"vertex_destination_not_alias", "vertex-compat", "vertex-compat", "vertex", 1, 0, 2},
		{"xai_runtime_aliases", "xai", " X-AI ", "grok", 1, 2, 0},
		{"xai_underscore_source", "xai", "x_ai", "", 3, 0, 0},
		{"xai_underscore_destination", "xai", "xai", "x_ai", 1, 2, 0},
		{"gemini_cli_underscore_source", "gemini-cli", "gemini_cli", "", 3, 0, 0},
		{"gemini_cli_underscore_destination", "gemini-cli", "gemini-cli", "gemini_cli", 1, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			link := rebindLink("old", "head")
			link.Provider = tc.linkProvider
			insertRuntimeLink(t, db, link)
			insertRuntimeState(t, db, "old.json", "old", 20, 8, 51, 1, 1, nil)
			if tc.targetProvider != "" {
				insertRuntimeState(t, db, "head.json", "head", 35, 9, 70, 0, 1, nil)
			}
			for _, table := range []string{"quota_cooldowns", "account_action_candidates", "codex_inspection_disable_ownership"} {
				execRebind(t, db, "update "+table+" set provider = case auth_index when 'old' then ? else ? end", tc.sourceProvider, tc.targetProvider)
			}
			if r := runRebind(t, db, rebindOptions()); r.ReboundCount != tc.wantMoved || r.MergedCount != tc.wantMerged || r.SkippedConflictCount != tc.wantConflict {
				t.Fatalf("runtime provider mismatch: %+v", r)
			}
		})
	}
}

func TestRuntimeRebindMergePropagatesIdentityToNextHop(t *testing.T) {
	for _, mismatch := range []string{"workspace", "member"} {
		t.Run(mismatch, func(t *testing.T) {
			db := openTestDB(t)
			for _, link := range []domain.LineageLink{rebindLink("a", "b"), rebindLink("b", "c")} {
				link.AccountSnapshot, link.AccountIDSnapshot = "", ""
				insertRuntimeLink(t, db, link)
			}
			for _, loc := range []string{"a", "b", "c"} {
				insertRuntimeState(t, db, loc+".json", loc, 20, 8, 51, 1, 1, nil)
			}
			execRebind(t, db, `delete from codex_inspection_disable_ownership;
				update quota_cooldowns set account_snapshot='', evidence_json='{"legacy":7}' where auth_index='c';
				update account_action_candidates set account_snapshot='', account_id_snapshot='' where auth_index='c'`)
			if mismatch == "workspace" {
				execRebind(t, db, `update quota_cooldowns set evidence_json='{"workspace":"other","member":"member@example.test"}' where auth_index='a';
					update account_action_candidates set account_id_snapshot='other' where auth_index='a'`)
			} else {
				execRebind(t, db, `update quota_cooldowns set account_snapshot='other@example.test', evidence_json='' where auth_index='a';
					update account_action_candidates set account_snapshot='other@example.test' where auth_index='a'`)
			}
			for _, dry := range []bool{true, false} {
				opts := rebindOptions()
				opts.DryRun = dry
				if r := runRebind(t, db, opts); r.MergedCount != 2 || r.SkippedConflictCount != 2 || r.ReboundCount != 0 {
					t.Fatalf("next hop merged incompatible identity after B strengthened C: %+v", r)
				}
			}
			expectRuntimeRows(t, db, `select account_snapshot, json_extract(evidence_json, '$.workspace'),
				json_extract(evidence_json, '$.member'), json_extract(evidence_json, '$.legacy') from quota_cooldowns where auth_index='c'`,
				[]any{"member@example.test", "ws", "member@example.test", int64(7)})
			expectRuntimeRows(t, db, `select account_snapshot, account_id_snapshot from account_action_candidates where auth_index='c'`,
				[]any{"member@example.test", "ws"})
		})
	}
}
