package usageevent

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestResponseMetadataBackfillCandidateNoOpDoesNotBlockReadiness(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	repo := New(db)

	// Insert a row that matches SQL candidate predicate (raw_json contains 'X-Ratelimit-Limit-Requests'
	// while $.rate_limit.requests.limit is null in metadata_json), but already has response_metadata_json = '{}'
	// and raw_json doesn't actually contain valid response header structures.
	rawJSON := `{"prompt":"User asked about X-Ratelimit-Limit-Requests"}`
	_, err = db.ExecContext(ctx, `insert into usage_events (
		event_hash, timestamp_ms, timestamp, model, raw_json, response_metadata_json, created_at_ms
	) values ('hash-1', 1700000000000, '2023-11-14T22:13:20Z', 'gpt-4o', ?, '{}', 1700000000000)`, rawJSON)
	if err != nil {
		t.Fatalf("insert usage_event: %v", err)
	}

	// Verify the SQL candidate query actually matches this row
	rows, err := db.QueryContext(ctx, responseMetadataBackfillSelect, int64(0), 10)
	if err != nil {
		t.Fatalf("query candidates: %v", err)
	}
	defer rows.Close()
	candidateCount := 0
	for rows.Next() {
		candidateCount++
	}
	if candidateCount != 1 {
		t.Fatalf("expected 1 SQL candidate, got %d", candidateCount)
	}

	// Verify BackfillResponseMetadata does not update the no-op row
	updated, err := repo.BackfillResponseMetadata(ctx, 100)
	if err != nil {
		t.Fatalf("BackfillResponseMetadata: %v", err)
	}
	if updated != 0 {
		t.Fatalf("expected 0 updates for no-op candidate, got %d", updated)
	}

	// Verify ResponseMetadataBackfillPending returns false
	pending, err := repo.ResponseMetadataBackfillPending(ctx)
	if err != nil {
		t.Fatalf("ResponseMetadataBackfillPending: %v", err)
	}
	if pending {
		t.Fatalf("expected pending = false for no-op candidate, got true")
	}
}

func TestBackfillClassificationAndRoundTrip(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "classification.sqlite"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	repo := New(db)

	// Seed legacy rows with empty client_category and fail_code.
	if _, err := db.ExecContext(ctx, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, user_agent, failed, raw_json, created_at_ms
	) values
		(1, 'legacy-1', 1000, '1970-01-01T00:00:01Z', 'gpt-4o', 'claude-cli/1.0.23', 1, '{"fail":{"code":"Rate_Limit"}}', 1000),
		(2, 'legacy-2', 2000, '1970-01-01T00:00:02Z', 'gpt-4o', '', 0, '{}', 2000)`); err != nil {
		t.Fatalf("seed legacy rows: %v", err)
	}
	// Pre-populate projection row 1 to confirm in-place sync.
	if _, err := db.ExecContext(ctx, `insert into usage_monitoring_event_projection_v1 (
		event_id, timestamp_ms, search_text, account_key, provider, executor_type, model,
		requested_model, analytics_model, resolved_model, auth_index, source, source_hash,
		api_key_hash, account_snapshot, auth_label_snapshot, auth_file_snapshot,
		auth_provider_snapshot, auth_account_id_snapshot, auth_project_id_snapshot,
		reasoning_effort, service_tier, failed, input_tokens, output_tokens, reasoning_tokens,
		cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
		normalized_total_input_tokens, total_tokens, header_quota_plan_type,
		header_error_kind, header_error_code, header_trace_id, updated_at_ms
	) values (
		1, 1000, '', '', '', '', 'gpt-4o', 'gpt-4o', 'gpt-4o', '', '', '', '',
		'', '', '', '', '', '', '', '', '', 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, '', '', '', '', 1000
	)`); err != nil {
		t.Fatalf("seed projection row: %v", err)
	}

	res, err := repo.BackfillClassification(ctx, 10)
	if err != nil {
		t.Fatalf("BackfillClassification: %v", err)
	}
	if res.Scanned != 2 || res.Updated != 2 || res.LastEventID != 2 || res.Pending {
		t.Fatalf("backfill result = %#v", res)
	}
	var cat1, code1, cat2 string
	if err := db.QueryRowContext(ctx, `select client_category, coalesce(fail_code, '') from usage_events where id = 1`).Scan(&cat1, &code1); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `select client_category from usage_events where id = 2`).Scan(&cat2); err != nil {
		t.Fatal(err)
	}
	if cat1 != "claude-code" || code1 != "rate_limit" || cat2 != "unknown" {
		t.Fatalf("backfilled events = (%q, %q, %q)", cat1, code1, cat2)
	}
	var pCat, pCode string
	if err := db.QueryRowContext(ctx, `select client_category, fail_code from usage_monitoring_event_projection_v1 where event_id = 1`).Scan(&pCat, &pCode); err != nil {
		t.Fatal(err)
	}
	if pCat != "claude-code" || pCode != "rate_limit" {
		t.Fatalf("backfilled projection = (%q, %q)", pCat, pCode)
	}

	// Second run must be a no-op.
	res2, err := repo.BackfillClassification(ctx, 10)
	if err != nil || res2.Scanned != 0 || res2.Updated != 0 || res2.Pending {
		t.Fatalf("second backfill = %#v, %v", res2, err)
	}

	// Fresh InsertBatch + ListRecent roundtrip.
	ev, err := usage.NormalizeRaw([]byte(`{
		"timestamp":"2026-12-20T00:00:03Z",
		"model":"gpt-4o",
		"user_agent":"OpenCode/0.9.1",
		"failed":true,
		"fail":{"status_code":502,"code":"upstream_bad_gateway","body":"bad gateway"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.InsertBatch(ctx, []model.UsageEvent{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	recent, err := repo.ListRecent(ctx, 1)
	if err != nil || len(recent) != 1 {
		t.Fatalf("ListRecent = %#v, %v", recent, err)
	}
	if recent[0].FailCode != "upstream_bad_gateway" || recent[0].ClientCategory != "opencode" {
		t.Fatalf("ListRecent roundtrip = (%q, %q)", recent[0].FailCode, recent[0].ClientCategory)
	}
}

func TestBackfillClassificationSyncsProjectionResponseModelAndRespectsSnapshotBounds(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "classification-sync.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	// Row 1: already classified, empty projection response_model -> must sync response_model.
	// Row 2: already has non-empty projection response_model -> must NOT be overwritten.
	if _, err := db.ExecContext(ctx, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, response_model, user_agent, client_category, failed, created_at_ms
	) values
		(1, 'ev-resp-1', 1000, '2026-12-20T00:00:01Z', 'gpt-4o', 'gpt-4o-2024-08-06', 'claude-cli/1.0', 'claude-code', 0, 1000),
		(2, 'ev-resp-2', 2000, '2026-12-20T00:00:02Z', 'gpt-4o', 'gpt-4o-newer', 'claude-cli/1.0', 'claude-code', 0, 2000)`); err != nil {
		t.Fatalf("insert usage_events: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_monitoring_event_projection_v1 (
		event_id, timestamp_ms, search_text, account_key, provider, executor_type, model,
		requested_model, analytics_model, resolved_model, response_model, auth_index, source, source_hash,
		api_key_hash, account_snapshot, auth_label_snapshot, auth_file_snapshot,
		auth_provider_snapshot, auth_account_id_snapshot, auth_project_id_snapshot,
		reasoning_effort, service_tier, failed, input_tokens, output_tokens, reasoning_tokens,
		cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
		normalized_total_input_tokens, total_tokens, header_quota_plan_type,
		header_error_kind, header_error_code, header_trace_id, client_category, fail_code, updated_at_ms
	) values
		(1, 1000, '', '', '', '', 'gpt-4o', 'gpt-4o', 'gpt-4o', '', '', '', '', '', '', '', '', '', '', '', '', '', '', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '', '', '', '', 'claude-code', '', 1000),
		(2, 2000, '', '', '', '', 'gpt-4o', 'gpt-4o', 'gpt-4o', '', 'gpt-4o-existing', '', '', '', '', '', '', '', '', '', '', '', '', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '', '', '', '', 'claude-code', '', 2000)`); err != nil {
		t.Fatalf("insert projection: %v", err)
	}

	repo := New(db)
	res, err := repo.BackfillClassification(ctx, 10)
	if err != nil {
		t.Fatalf("BackfillClassification: %v", err)
	}
	if res.Updated != 1 || res.LastEventID != 2 || res.Pending {
		t.Fatalf("BackfillClassification result = %#v, want Updated=1 LastEventID=2 Pending=false", res)
	}

	var pResp1, pResp2 string
	if err := db.QueryRowContext(ctx, `select response_model from usage_monitoring_event_projection_v1 where event_id = 1`).Scan(&pResp1); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `select response_model from usage_monitoring_event_projection_v1 where event_id = 2`).Scan(&pResp2); err != nil {
		t.Fatal(err)
	}
	if pResp1 != "gpt-4o-2024-08-06" {
		t.Fatalf("projection 1 response_model = %q, want gpt-4o-2024-08-06", pResp1)
	}
	if pResp2 != "gpt-4o-existing" {
		t.Fatalf("projection 2 response_model = %q, want gpt-4o-existing (must not erase)", pResp2)
	}

	// Insert row 3 after checkpoint advanced to 2; next backfill must pick up row 3.
	if _, err := db.ExecContext(ctx, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, user_agent, failed, created_at_ms
	) values (3, 'ev-resp-3', 3000, '2026-12-20T00:00:03Z', 'gpt-4o', 'codex_cli_rs/0.30.0', 0, 3000)`); err != nil {
		t.Fatalf("insert row 3: %v", err)
	}
	res2, err := repo.BackfillClassification(ctx, 10)
	if err != nil {
		t.Fatalf("second BackfillClassification: %v", err)
	}
	if res2.Updated != 1 || res2.LastEventID != 3 || res2.Pending {
		t.Fatalf("second BackfillClassification = %#v, want Updated=1 LastEventID=3 Pending=false", res2)
	}
	var cat3 string
	if err := db.QueryRowContext(ctx, `select client_category from usage_events where id = 3`).Scan(&cat3); err != nil {
		t.Fatal(err)
	}
	if cat3 != "codex-cli" {
		t.Fatalf("row 3 client_category = %q, want codex-cli", cat3)
	}
}

func TestBackfillClassificationBoundedIDWindowScan(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "classification-bounded.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	// Seed 19 already-classified rows followed by 1 unclassified row at id=20.
	for id := 1; id <= 20; id++ {
		category := "codex-cli"
		ua := "codex_cli_rs/1.0"
		if id == 20 {
			category = ""
			ua = "claude-cli/1.0.23"
		}
		if _, err := db.ExecContext(ctx, `insert into usage_events (
			id, event_hash, timestamp_ms, timestamp, model, provider,
			input_tokens, output_tokens, total_tokens, failed, user_agent, client_category, created_at_ms
		) values (?, ?, ?, '2026-12-20T00:00:00Z', 'gpt-5', 'openai', 10, 5, 15, 0, ?, ?, ?)`,
			id, fmt.Sprintf("%064x", id), 1_766_000_000_000+int64(id)*1000, ua, category, 1_766_000_000_000+int64(id)*1000); err != nil {
			t.Fatalf("seed row %d: %v", id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `insert into settings (key, value, updated_at_ms) values (?, ?, 1000)`,
		ClassificationVersionSettingKey, strconv.Itoa(usage.ClientClassifierVersion)); err != nil {
		t.Fatalf("seed current classification version: %v", err)
	}

	repo := New(db)
	// batchLimit=2 -> window span = 2*4 = 8 IDs per call.
	r1, err := repo.BackfillClassification(ctx, 2)
	if err != nil {
		t.Fatalf("BackfillClassification tick 1: %v", err)
	}
	if r1.Scanned != 0 || r1.Updated != 0 || r1.LastEventID != 8 || !r1.Pending {
		t.Fatalf("tick 1 = %#v, want Scanned=0 Updated=0 LastEventID=8 Pending=true", r1)
	}

	r2, err := repo.BackfillClassification(ctx, 2)
	if err != nil {
		t.Fatalf("BackfillClassification tick 2: %v", err)
	}
	if r2.Scanned != 0 || r2.Updated != 0 || r2.LastEventID != 16 || !r2.Pending {
		t.Fatalf("tick 2 = %#v, want Scanned=0 Updated=0 LastEventID=16 Pending=true", r2)
	}

	r3, err := repo.BackfillClassification(ctx, 2)
	if err != nil {
		t.Fatalf("BackfillClassification tick 3: %v", err)
	}
	if r3.Scanned != 1 || r3.Updated != 1 || r3.LastEventID != 20 || r3.Pending {
		t.Fatalf("tick 3 = %#v, want Scanned=1 Updated=1 LastEventID=20 Pending=false", r3)
	}

	var cat20 string
	if err := db.QueryRowContext(ctx, `select client_category from usage_events where id = 20`).Scan(&cat20); err != nil {
		t.Fatalf("query row 20: %v", err)
	}
	if cat20 != "claude-code" {
		t.Fatalf("row 20 client_category = %q, want claude-code", cat20)
	}

	r4, err := repo.BackfillClassification(ctx, 2)
	if err != nil {
		t.Fatalf("BackfillClassification tick 4: %v", err)
	}
	if r4.Scanned != 0 || r4.Updated != 0 || r4.LastEventID != 20 || r4.Pending {
		t.Fatalf("tick 4 = %#v, want no-op LastEventID=20 Pending=false", r4)
	}
}

func TestBackfillClassificationEmptyDBPreservesPristineState(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "pristine.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	repo := New(db)
	res, err := repo.BackfillClassification(ctx, 10)
	if err != nil {
		t.Fatalf("BackfillClassification on empty db: %v", err)
	}
	if res.Scanned != 0 || res.Updated != 0 || res.LastEventID != 0 || res.Pending {
		t.Fatalf("empty db backfill result = %#v, want zero", res)
	}
	if err := freshstore.ValidatePristine(ctx, db); err != nil {
		t.Fatalf("freshstore.ValidatePristine after empty backfill failed: %v", err)
	}
}

func TestBackfillClassificationVersionUpgradeAndFallbackFailCode(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "classification-v2.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	// Simulate a v1 DB whose checkpoint already reached id=8 without a v2 version setting.
	rows := []struct {
		id      int64
		ua      string
		cat     string
		failed  int
		status  int
		summary string
		body    string
	}{
		{1, "omp/19.4.10", "other", 0, 0, "", ""},
		{2, "WorkBuddy/1.2.0 Chrome/130.0", "browser", 0, 0, "", ""},
		{3, "codex-tui/0.166.0", "other", 0, 0, "", ""},
		{4, "go-resty/2.16.5", "other", 0, 0, "", ""},
		{5, "CustomApp/1.0", "other", 0, 0, "", ""},
		{6, "claude-cli/1.0", "claude-code", 1, 500, "upstream 429: Credits exhausted", ""},
		{7, "claude-cli/1.0", "claude-code", 1, 503, "", `{"error":{"type":"overloaded_error","message":"try later"}}`},
		{8, "claude-cli/1.0", "claude-code", 1, 500, "unexpected text Bearer sk-1234567890abcdef1234567890abcdef", "plain unrecognized error"},
		{9, "Bun/1.1.38 omp/19.4.10", "sdk-js", 0, 0, "", ""},
	}
	for _, row := range rows {
		ts := 1_766_000_000_000 + row.id*1000
		if _, err := db.ExecContext(ctx, `insert into usage_events (
			id, event_hash, timestamp_ms, timestamp, model, provider,
			input_tokens, output_tokens, total_tokens, failed, fail_status_code,
			fail_summary, fail_body, user_agent, client_category, created_at_ms
		) values (?, ?, ?, '2026-12-23T00:00:00Z', 'gpt-5', 'openai', 10, 5, 15, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, fmt.Sprintf("%064x", row.id), ts, row.failed, row.status, row.summary, row.body, row.ua, row.cat, ts); err != nil {
			t.Fatalf("seed row %d: %v", row.id, err)
		}
		if _, err := db.ExecContext(ctx, `insert into usage_monitoring_event_projection_v1 (
			event_id, timestamp_ms, search_text, account_key, provider, executor_type, model,
			requested_model, analytics_model, resolved_model, response_model, auth_index, source, source_hash,
			api_key_hash, account_snapshot, auth_label_snapshot, auth_file_snapshot,
			auth_provider_snapshot, auth_account_id_snapshot, auth_project_id_snapshot,
			reasoning_effort, service_tier, failed, input_tokens, output_tokens, reasoning_tokens,
			cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
			normalized_total_input_tokens, total_tokens, header_quota_plan_type,
			header_error_kind, header_error_code, header_trace_id, client_category, fail_code, updated_at_ms
		) values (
			?, ?, '', '', 'openai', '', 'gpt-5', 'gpt-5', 'gpt-5', '', '', '', '', '', '', '', '', '',
			'openai', '', '', '', '', ?, 10, 5, 0, 0, 0, 0, 0, 10, 15, '', '', '', '', ?, '', ?
		)`, row.id, ts, row.failed, row.cat, ts); err != nil {
			t.Fatalf("seed projection %d: %v", row.id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `insert into usage_rollup_checkpoints (
		name, last_event_id, updated_at_ms, last_run_finished_at_ms
	) values (?, 9, 1000, 1000)`, ClassificationBackfillCheckpointName); err != nil {
		t.Fatalf("seed v1 checkpoint: %v", err)
	}

	repo := New(db)
	// Use batchLimit=1 (windowSpan=4) to verify cursor reset once + multi-tick bounded upgrade scan.
	ticks := 0
	for {
		ticks++
		if ticks > 20 {
			t.Fatal("backfill upgrade did not terminate within bounded ticks")
		}
		res, err := repo.BackfillClassification(ctx, 1)
		if err != nil {
			t.Fatalf("BackfillClassification tick %d: %v", ticks, err)
		}
		if res.Pending {
			var ver string
			if err := db.QueryRowContext(ctx, `select value from settings where key = ?`, ClassificationVersionSettingKey).Scan(&ver); err != nil {
				t.Fatalf("read in-progress version setting on tick %d: %v", ticks, err)
			}
			if ver == "2" {
				t.Fatalf("version setting persisted as completed %q while backfill still pending (lastID=%d)", ver, res.LastEventID)
			}
			continue
		}
		if res.LastEventID != 9 {
			t.Fatalf("final LastEventID = %d, want 9", res.LastEventID)
		}
		break
	}
	if ticks < 2 {
		t.Fatalf("expected multi-tick bounded upgrade scan, got %d ticks", ticks)
	}

	var persistedVer string
	if err := db.QueryRowContext(ctx, `select value from settings where key = ?`, ClassificationVersionSettingKey).Scan(&persistedVer); err != nil {
		t.Fatalf("read final version setting: %v", err)
	}
	if persistedVer != "2" {
		t.Fatalf("persisted version = %q, want 2", persistedVer)
	}

	wantEvents := map[int64][2]string{
		1: {"omp", ""},
		2: {"workbuddy", ""},
		3: {"codex-cli", ""},
		4: {"sdk-go", ""},
		5: {"other", ""},
		6: {"claude-code", "credits_exhausted"},
		7: {"claude-code", "overloaded_error"},
		8: {"claude-code", ""},
		9: {"omp", ""},
	}
	for id, want := range wantEvents {
		var gotCat, gotCode string
		if err := db.QueryRowContext(ctx, `select coalesce(client_category, ''), coalesce(fail_code, '') from usage_events where id = ?`, id).Scan(&gotCat, &gotCode); err != nil {
			t.Fatalf("read event %d: %v", id, err)
		}
		if gotCat != want[0] || gotCode != want[1] {
			t.Fatalf("event %d = (%q, %q), want (%q, %q)", id, gotCat, gotCode, want[0], want[1])
		}
		var pCat, pCode string
		if err := db.QueryRowContext(ctx, `select coalesce(client_category, ''), coalesce(fail_code, '') from usage_monitoring_event_projection_v1 where event_id = ?`, id).Scan(&pCat, &pCode); err != nil {
			t.Fatalf("read projection %d: %v", id, err)
		}
		if pCat != want[0] || pCode != want[1] {
			t.Fatalf("projection %d = (%q, %q), want (%q, %q)", id, pCat, pCode, want[0], want[1])
		}
	}

	// Subsequent run at version 2 must be an immediate no-op.
	noop, err := repo.BackfillClassification(ctx, 1)
	if err != nil {
		t.Fatalf("post-upgrade noop: %v", err)
	}
	if noop.Scanned != 0 || noop.Updated != 0 || noop.LastEventID != 9 || noop.Pending {
		t.Fatalf("post-upgrade noop = %#v, want no-op at LastEventID=9", noop)
	}
}
