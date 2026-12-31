package worker

import (
	"context"
	"path/filepath"
	"testing"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestUsageAnalyticsCubeWorkerBackfillsClassificationAndAdvancesCube(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cube-worker.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	// Complete cache accounting migration so cube catch-up is enabled.
	if _, err := st.SQLDB().ExecContext(ctx, `update usage_data_migrations set status = 'completed' where name = 'usage_cache_accounting_v2'`); err != nil {
		t.Fatalf("mark cache migration completed: %v", err)
	}
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourWindowMS
	if _, err := st.SQLDB().ExecContext(ctx, `insert into usage_events (
		event_hash, timestamp_ms, timestamp, model, user_agent, failed, raw_json, output_tokens, latency_ms, ttft_ms, stream, created_at_ms
	) values (
		'legacy-ev-1', ?, '2027-01-15T08:00:01Z', 'gpt-4o', 'codex_cli_rs/0.30.0', 1,
		'{"fail":{"code":"rate_limit_exceeded"}}', 20, 800, 200, 1, ?
	)`, bucketMS+1000, bucketMS+1000); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	w := NewUsageAnalyticsCubeWorker(st)
	w.batchLimit = 10
	w.maxBatches = 10
	if pending := w.catchUp(ctx); pending {
		t.Fatal("expected worker catchUp to finish")
	}

	var clientCat, failCode string
	if err := st.SQLDB().QueryRowContext(ctx, `select coalesce(client_category, ''), coalesce(fail_code, '') from usage_events where event_hash = 'legacy-ev-1'`).Scan(&clientCat, &failCode); err != nil {
		t.Fatalf("read backfilled row: %v", err)
	}
	if clientCat != "codex-cli" || failCode != "rate_limit_exceeded" {
		t.Fatalf("backfilled = (%q, %q), want (codex-cli, rate_limit_exceeded)", clientCat, failCode)
	}

	res, err := st.QueryUsageAnalyticsCubeRange(ctx, store.UsageAnalyticsCubeFilter{
		FromMS:        bucketMS,
		ToMS:          bucketMS + hourWindowMS,
		IncludeFailed: true,
	})
	if err != nil {
		t.Fatalf("query cube range: %v", err)
	}
	if !res.Coverage.Ready || len(res.Rows) != 1 || res.Rows[0].Calls != 1 || res.Rows[0].StreamDecodeMSSum != 600 || res.Rows[0].StreamOutputTokens != 20 {
		t.Fatalf("cube result = %#v", res)
	}
	if _, err := sqliterepo.CleanupDerivedOffline(ctx, st.SQLDB()); err != nil {
		t.Fatalf("CleanupDerivedOffline: %v", err)
	}
}

func TestUsageAnalyticsCubeWorkerCatchUpNoBusyLoopWhenMigrationNotReady(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cube-worker-not-ready.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	// Keep usage_cache_accounting_v2 incomplete so UsageCacheAccountingMigrationReady is false.
	if _, err := st.SQLDB().ExecContext(ctx, `update usage_data_migrations set status = 'pending' where name = 'usage_cache_accounting_v2'`); err != nil {
		t.Fatalf("mark cache migration pending: %v", err)
	}
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourWindowMS
	if _, err := st.SQLDB().ExecContext(ctx, `insert into usage_events (
		event_hash, timestamp_ms, timestamp, model, user_agent, failed, created_at_ms
	) values (
		'pending-mig-ev-1', ?, '2027-01-15T08:00:01Z', 'gpt-4o', 'claude-cli/1.0.23', 0, ?
	)`, bucketMS+1000, bucketMS+1000); err != nil {
		t.Fatalf("insert row: %v", err)
	}

	w := NewUsageAnalyticsCubeWorker(st)
	w.batchLimit = 10
	w.maxBatches = 10
	if pending := w.catchUp(ctx); pending {
		t.Fatal("expected catchUp to return pending=false while cache accounting migration is not ready")
	}
	// Second pass with classification already done must also return pending=false.
	if pending := w.catchUp(ctx); pending {
		t.Fatal("expected subsequent catchUp to return pending=false while cache accounting migration is not ready")
	}
}
