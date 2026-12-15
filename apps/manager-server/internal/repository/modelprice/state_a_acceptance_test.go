package modelprice_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagemonitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func stateAAcceptanceEvent(i int) usage.Event {
	return usage.Event{
		EventHash: testEventHash(fmt.Sprintf("state-a-acceptance-%d", i)),
		TimestampMS: 3_600_001, Timestamp: "2026-01-01T01:00:00Z",
		Provider: "codex", AuthFileSnapshot: "auth-a.json", AuthIndex: "idx-a",
		Model: "model-a", RequestedModel: "model-a",
		InputTokens: 100, OutputTokens: 50, TotalTokens: 150, CreatedAtMS: 3_600_001,
	}
}

func finishStateARebuild(t *testing.T, ctx context.Context, st *store.Store, limit, attempts int) {
	t.Helper()
	for i := 0; i < attempts; i++ {
		now := int64(100_000 + i)
		p, err := st.CatchUpUsagePricing(ctx, limit, now)
		if err != nil {
			t.Fatal(err)
		}
		s, err := st.CatchUpUsageMonitoringStats(ctx, limit, now)
		if err != nil {
			t.Fatal(err)
		}
		if !p.Pending && !s.Pending {
			return
		}
	}
	t.Fatal("pricing/stats did not converge within fixture batch count")
}

func TestStateAAggregateBudgetFallbackOnMigratedSchema(t *testing.T) {
	ctx, st, db := openStoreTestFixture(t)
	oldPrices := map[string]model.ModelPrice{"model-a": {Prompt: 1, Completion: 2}}
	newPrices := map[string]model.ModelPrice{"model-a": oldPrices["model-a"], "unused": {Prompt: 3, Completion: 4}}
	oldRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(oldPrices))
	newRev := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(newPrices))
	if err := st.ModelPrices.ReplaceAll(ctx, oldPrices); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UsageEvents.InsertBatch(ctx, []usage.Event{stateAAcceptanceEvent(1)}); err != nil {
		t.Fatal(err)
	}
	catchUpCorePricingAndStats(t, ctx, st)

	// Force budget exhaustion in the LAST table although history is only one
	// row. Existing stale target rows must not be deleted by partial restamp.
	if _, err := db.Exec(`with recursive seq(n) as (
		select 1 union all select n+1 from seq where n<4097
	) insert into usage_monitoring_api_key_daily_rollups_v1(
		structure_revision, bucket_ms, api_key_hash, account_snapshot, auth_label_snapshot,
		provider, auth_provider_snapshot, auth_account_id_snapshot, auth_index, source,
		source_hash, auth_file_snapshot, executor_type, model, billing_model, pricing_model,
		service_tier, context_threshold_tokens, failed, calls, last_seen_ms, updated_at_ms
	) select ?, n*86400000, '', '', '', '', '', '', '', '', '', '', '',
		'model-a', 'model-a', 'model-a', '', 0, 0, 99, 1, 1 from seq`, newRev); err != nil {
		t.Fatal(err)
	}
	tables := []string{"usage_pricing_hourly_rollups_v1", "usage_pricing_account_rollups_v1",
		"usage_monitoring_account_daily_rollups_v1", "usage_monitoring_api_key_daily_rollups_v1"}
	type rowSummary struct{ count, calls int64 }
	read := func(table, rev string) rowSummary {
		t.Helper()
		var v rowSummary
		if err := db.QueryRow("select count(*), coalesce(sum(calls),0) from "+table+" where structure_revision=?", rev).Scan(&v.count, &v.calls); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := make(map[string][2]rowSummary)
	for _, table := range tables {
		before[table] = [2]rowSummary{read(table, oldRev), read(table, newRev)}
	}
	if err := st.ModelPrices.ReplaceAll(ctx, newPrices); err != nil {
		t.Fatal(err)
	}
	prices, err := st.ModelPrices.LoadAll(ctx)
	if err != nil || model.ModelPriceStructureRevision(prices) != model.ModelPriceStructureRevision(newPrices) {
		t.Fatalf("price commit: %v, %v", prices, err)
	}
	p, err := st.UsagePricingState(ctx)
	if err != nil || p.StructureRevision != oldRev {
		t.Fatalf("partial pricing restamp: %+v %v", p, err)
	}
	s, err := st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
	if err != nil || s.StructureRevision != oldRev {
		t.Fatalf("partial stats restamp: %+v %v", s, err)
	}
	for _, table := range tables {
		if got := [2]rowSummary{read(table, oldRev), read(table, newRev)}; got != before[table] {
			t.Fatalf("%s partial mutation: %+v want %+v", table, got, before[table])
		}
	}
	// Start clearing the target and then revisit the revisions. No stale
	// target rows or duplicate calls may leak into the final active revision.
	if _, err := st.CatchUpUsagePricing(ctx, 128, 20_000); err != nil {
		t.Fatal(err)
	}
	if res, err := st.CatchUpUsageMonitoringStats(ctx, 128, 20_000); err != nil || !res.Pending {
		t.Fatalf("expected unfinished stats clear: %+v %v", res, err)
	}
	for _, prices := range []map[string]model.ModelPrice{oldPrices, newPrices} {
		if err := st.ModelPrices.ReplaceAll(ctx, prices); err != nil {
			t.Fatal(err)
		}
	}
	finishStateARebuild(t, ctx, st, 512, 32)
	for _, table := range tables {
		if got := read(table, newRev); got != before[table][0] {
			t.Fatalf("%s final rollup: %+v want %+v", table, got, before[table][0])
		}
	}
}

func TestStateAConcurrentUsageWritesAndSuccessivePriceMutations(t *testing.T) {
	_, st, db := openStoreTestFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	prices := map[string]model.ModelPrice{"model-a": {Prompt: 1, Completion: 2}}
	if err := st.ModelPrices.ReplaceAll(ctx, prices); err != nil {
		t.Fatal(err)
	}
	const initial = 1025
	const extra = 64
	batch := make([]usage.Event, 0, initial)
	for i := 1; i <= initial; i++ {
		batch = append(batch, stateAAcceptanceEvent(i))
	}
	if _, err := st.UsageEvents.InsertBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	finishStateARebuild(t, ctx, st, 256, 16)
	start := make(chan struct{})
	result := make(chan error, 2)
	go func() {
		<-start
		for i := initial + 1; i <= initial+extra; i += 8 {
			events := make([]usage.Event, 0, 8)
			for j := i; j < i+8; j++ {
				events = append(events, stateAAcceptanceEvent(j))
			}
			if _, err := st.UsageEvents.InsertBatch(ctx, events); err != nil {
				result <- fmt.Errorf("usage insert: %w", err)
				return
			}
		}
		result <- nil
	}()
	go func() {
		<-start
		for i := 0; i < 4; i++ {
			key := fmt.Sprintf("unused-%d", i)
			if _, err := st.ModelPrices.UpsertSynced(ctx, map[string]model.ModelPrice{key: {Prompt: 3, Completion: 4, Source: "sync"}}); err != nil {
				result <- fmt.Errorf("price sync: %w", err)
				return
			}
			if _, err := st.CatchUpUsagePricing(ctx, 128, int64(30_000+i)); err != nil {
				result <- fmt.Errorf("pricing: %w", err)
				return
			}
			if _, err := st.CatchUpUsageMonitoringStats(ctx, 128, int64(30_000+i)); err != nil {
				result <- fmt.Errorf("stats: %w", err)
				return
			}
		}
		result <- nil
	}()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-result; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	finishStateARebuild(t, ctx, st, 256, 32)
	finalPrices, err := st.ModelPrices.LoadAll(ctx)
	if err != nil || len(finalPrices) != 5 {
		t.Fatalf("final prices=%v err=%v", finalPrices, err)
	}
	revision := usageidentity.PricingStructureRevision(model.ModelPriceStructureRevision(finalPrices))
	p, err := st.UsagePricingState(ctx)
	if err != nil || p.StructureRevision != revision || p.Status != "ready" || p.CoverageEventID != initial+extra {
		t.Fatalf("pricing state=%+v err=%v", p, err)
	}
	s, err := st.UsageMonitoringState(ctx, usagemonitoring.StatsRollupName)
	if err != nil || s.StructureRevision != revision || s.Status != "ready" || s.CoverageEventID != initial+extra {
		t.Fatalf("stats state=%+v err=%v", s, err)
	}
	var raw, unique, tokens int
	if err := db.QueryRow("select count(*), count(distinct event_hash), sum(total_tokens) from usage_events").Scan(&raw, &unique, &tokens); err != nil {
		t.Fatal(err)
	}
	if raw != initial+extra || unique != raw || tokens != raw*150 {
		t.Fatalf("raw count=%d unique=%d tokens=%d", raw, unique, tokens)
	}
	for _, table := range []string{"usage_pricing_hourly_rollups_v1", "usage_monitoring_api_key_daily_rollups_v1"} {
		var calls, total int
		if err := db.QueryRow("select coalesce(sum(calls),0), coalesce(sum(total_tokens),0) from "+table+" where structure_revision=?", revision).Scan(&calls, &total); err != nil {
			t.Fatal(err)
		}
		if calls != raw || total != tokens {
			t.Fatalf("%s calls=%d tokens=%d; raw=%d tokens=%d", table, calls, total, raw, tokens)
		}
	}
}
