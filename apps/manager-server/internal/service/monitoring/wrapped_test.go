package monitoring

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestAnalyticsWrappedSummaryAndHighlightsEndToEnd(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	// Seed price book for one model while leaving a second model unpriced to test pricing truth.
	if err := db.ModelPrices.ReplaceAll(ctx, map[string]model.ModelPrice{
		"claude-sonnet-4-6": {
			Prompt:                  3.0,
			Completion:              15.0,
			CacheRead:               0.3,
			CacheReadConfigured:     true,
			CacheCreation:           3.75,
			CacheCreationConfigured: true,
		},
	}); err != nil {
		t.Fatalf("SaveAll prices: %v", err)
	}

	// Seed API key alias so api_key scope returns safe alias rather than hash.
	keyHashA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	keyHashB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := db.APIKeyAliases.UpsertMany(ctx, []model.APIKeyAlias{
		{APIKeyHash: keyHashA, Alias: "Primary Workstation", MaskedPreview: "sk-****aaaa", UpdatedAtMS: time.Now().UnixMilli()},
	}, []string{keyHashA}, false); err != nil {
		t.Fatalf("UpsertMany alias: %v", err)
	}

	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	day1 := time.Date(2026, time.March, 10, 22, 0, 0, 0, loc)
	day2 := time.Date(2026, time.March, 11, 1, 30, 0, 0, loc)
	day3 := time.Date(2026, time.March, 12, 15, 0, 0, 0, loc)

	latLong := int64(180_000) // 180s
	latShort := int64(20_000) // 20s
	ttft1 := int64(500)
	streamTrue := true

	makeEv := func(id string, at time.Time, modelName, reqModel, resModel, provider, keyHash, cred, client, effort string, inTok, outTok, cacheRead, cacheCreate int64, lat int64, failed bool) usage.Event {
		ev := monitoringEvent(id, at.UnixMilli(), modelName, "auth-1", "src-1", failed, inTok, outTok, 0, 0, inTok+outTok, &lat)
		ev.RequestedModel = reqModel
		ev.ResolvedModel = resModel
		ev.ResponseModel = resModel
		ev.Provider = provider
		ev.AuthProviderSnapshot = provider
		ev.APIKeyHash = keyHash
		ev.AuthFileSnapshot = cred
		ev.ClientCategory = client
		ev.UserAgent = client + "/1.0"
		ev.ReasoningEffort = effort
		ev.CacheReadTokens = cacheRead
		ev.CacheCreationTokens = cacheCreate
		ev.NormalizedTotalInputTokens = inTok
		ev.NormalizedCacheReadTokens = cacheRead
		ev.NormalizedCacheCreationTokens = cacheCreate
		ev.NormalizedUncachedInputTokens = max(inTok-cacheRead-cacheCreate, 0)
		ev.TTFTMS = &ttft1
		ev.Stream = &streamTrue
		return ev
	}

	// Create 3 overlapping requests on day1 to verify exact streaming min-heap peak concurrency = 3.
	events := []usage.Event{
		makeEv("w-1", day1, "claude-sonnet-4-6", "claude-sonnet-4-6", "claude-sonnet-4-6", "anthropic", keyHashA, "cred-a.json", "claude-code", "high", 1_000_000, 100_000, 600_000, 200_000, latLong, false),
		makeEv("w-2", day1.Add(5*time.Second), "claude-sonnet-4-6", "claude-sonnet-4-6", "claude-sonnet-4-6", "anthropic", keyHashA, "cred-a.json", "claude-code", "xhigh", 500_000, 50_000, 300_000, 0, latShort, false),
		makeEv("w-3", day1.Add(10*time.Second), "unpriced-lab-model", "alias-fast", "unpriced-lab-model", "openai", keyHashB, "cred-b.json", "codex", "medium", 200_000, 40_000, 0, 0, latShort, false),
		makeEv("w-4", day2, "claude-sonnet-4-6", "claude-sonnet-4-6", "claude-sonnet-4-6", "anthropic", keyHashA, "cred-a.json", "claude-code", "max", 400_000, 40_000, 200_000, 0, latShort, false),
		makeEv("w-5", day3, "claude-sonnet-4-6", "claude-sonnet-4-6", "claude-sonnet-4-6", "anthropic", keyHashA, "cred-a.json", "claude-code", "", 300_000, 30_000, 150_000, 0, latShort, true),
	}

	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("UsageCube.CatchUp: %v", err)
	}

	svc := New(db, false)
	fromMS := time.Date(2026, time.January, 1, 0, 0, 0, 0, loc).UnixMilli()
	toMS := time.Date(2027, time.January, 1, 0, 0, 0, 0, loc).UnixMilli()

	// 1. Instance-wide Summary via Cube.
	summary, err := svc.AnalyticsWrappedSummary(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("AnalyticsWrappedSummary: %v", err)
	}
	if summary.Coverage.Source != cubeSourceCube || !summary.Coverage.CubeReady {
		t.Fatalf("expected cube source, got source=%q ready=%v", summary.Coverage.Source, summary.Coverage.CubeReady)
	}
	if summary.Snapshot.ScopeKind != WrappedScopeInstance || summary.Snapshot.ScopeLabel != "instance" {
		t.Fatalf("unexpected scope: %+v", summary.Snapshot)
	}
	if summary.Totals.Requests != 5 || summary.Totals.FailedRequests != 1 || summary.Totals.SuccessRequests != 4 {
		t.Fatalf("unexpected totals counts: %+v", summary.Totals)
	}
	if summary.Totals.ActiveDays != 3 || summary.Totals.LongestStreakDays != 3 {
		t.Fatalf("expected 3 active days & 3-day streak, got active=%d streak=%d", summary.Totals.ActiveDays, summary.Totals.LongestStreakDays)
	}
	for _, pt := range summary.DailySeries {
		var sumByModel int64
		for _, v := range pt.ByModel {
			sumByModel += v
		}
		if sumByModel != pt.Tokens {
			t.Fatalf("daily_series[%s] by_model sum = %d, want %d (%v)", pt.Date, sumByModel, pt.Tokens, pt.ByModel)
		}
	}
	if summary.GatewayShield.DistinctProviders != 2 || summary.GatewayShield.DistinctCredentials != 2 || summary.GatewayShield.DistinctAPIKeys != 2 {
		t.Fatalf("unexpected gateway shield counts: %+v", summary.GatewayShield)
	}
	if summary.PricingTruth.Basis != "public_list_estimate" || summary.PricingTruth.PricedRequests != 4 || summary.PricingTruth.UnpricedRequests != 1 {
		t.Fatalf("unexpected pricing truth: %+v", summary.PricingTruth)
	}
	if summary.Totals.EstimatedCostUSD == nil || *summary.Totals.EstimatedCostUSD <= 0 {
		t.Fatalf("expected positive estimated_cost_usd, got %v", summary.Totals.EstimatedCostUSD)
	}
	if summary.Totals.EstimatedCacheNetSavingUSD == nil || *summary.Totals.EstimatedCacheNetSavingUSD <= 0 {
		t.Fatalf("expected positive estimated_cache_net_saving_usd, got %v", summary.Totals.EstimatedCacheNetSavingUSD)
	}
	// Verify unpriced model has nil cost rather than misleading 0.
	foundUnpriced := false
	for _, m := range summary.Models {
		if m.Name == "alias-fast" {
			foundUnpriced = true
			if m.EstimatedCostUSD != nil || m.UnpricedRequests != 1 {
				t.Fatalf("unpriced model should have nil cost and unpriced_requests=1, got %+v", m)
			}
		}
	}
	if !foundUnpriced {
		t.Fatalf("alias-fast missing from models list: %+v", summary.Models)
	}

	// 2. API-Key scoped Summary resolves safe alias and excludes keyHashB.
	scopedSummary, err := svc.AnalyticsWrappedSummary(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Shanghai",
		Scope: WrappedScopeRequest{
			Kind:       WrappedScopeAPIKey,
			APIKeyHash: keyHashA,
		},
	})
	if err != nil {
		t.Fatalf("scoped AnalyticsWrappedSummary: %v", err)
	}
	if scopedSummary.Snapshot.ScopeLabel != "Primary Workstation" {
		t.Fatalf("scope_label = %q, want Primary Workstation", scopedSummary.Snapshot.ScopeLabel)
	}
	if strings.Contains(scopedSummary.Snapshot.ScopeLabel, keyHashA) {
		t.Fatalf("raw key hash leaked into scope_label")
	}
	if scopedSummary.Totals.Requests != 4 || scopedSummary.GatewayShield.DistinctProviders != 1 {
		t.Fatalf("scoped counts mismatch: reqs=%d providers=%d", scopedSummary.Totals.Requests, scopedSummary.GatewayShield.DistinctProviders)
	}

	// 3. Highlights: streaming min-heap concurrency = 3, longest = 180s, substitutions = 1, effort observed = 4.
	hl, err := svc.AnalyticsWrappedHighlights(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("AnalyticsWrappedHighlights: %v", err)
	}
	if hl.Concurrency == nil || hl.Concurrency.Peak != 3 {
		t.Fatalf("concurrency = %+v, want peak=3", hl.Concurrency)
	}
	if hl.LongestRequest == nil || hl.LongestRequest.LatencyMS != latLong {
		t.Fatalf("longest = %+v, want latency=%d", hl.LongestRequest, latLong)
	}
	if hl.FirstRequest == nil || hl.FirstRequest.AtMS != day1.UnixMilli() || hl.FirstRequest.Model != "claude-sonnet-4-6" {
		t.Fatalf("first_request = %+v, want at=%d model=claude-sonnet-4-6", hl.FirstRequest, day1.UnixMilli())
	}
	if hl.LatestNightRequest == nil || hl.LatestNightRequest.AtMS != day2.UnixMilli() || hl.LatestNightRequest.Model != "claude-sonnet-4-6" {
		t.Fatalf("latest_night_request = %+v, want at=%d model=claude-sonnet-4-6", hl.LatestNightRequest, day2.UnixMilli())
	}
	if hl.BiggestRequest == nil || hl.BiggestRequest.TotalTokens != 1_100_000 {
		t.Fatalf("biggest_request = %+v, want total_tokens=1100000", hl.BiggestRequest)
	}
	if hl.Substitutions.TotalSubstitutedCalls != 1 || len(hl.Substitutions.TopPairs) != 1 {
		t.Fatalf("substitutions = %+v, want 1 pair", hl.Substitutions)
	}
	if hl.Effort == nil || hl.Effort.ObservedRequests != 4 || hl.Effort.TopEffortRequests != 3 {
		t.Fatalf("effort = %+v, want observed=4 top=3", hl.Effort)
	}
	if math.Abs(hl.Effort.TopEffortSharePct-75.0) > 1e-6 {
		t.Fatalf("top_effort_share_pct = %.2f, want 75.0", hl.Effort.TopEffortSharePct)
	}
	if len(hl.Clients) != 2 {
		t.Fatalf("clients len = %d, want 2", len(hl.Clients))
	}
	if hl.Clients[0].Calls != 4 || hl.Clients[0].FailedCalls != 1 {
		t.Fatalf("expected all retained client calls, got %+v", hl.Clients)
	}

	// 4. Subhour timezone disclosure (Asia/Kolkata = UTC+5:30).
	kolkataSummary, err := svc.AnalyticsWrappedSummary(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Kolkata",
	})
	if err != nil {
		t.Fatalf("kolkata summary: %v", err)
	}
	if kolkataSummary.Snapshot.TimezoneSubhourApproximated || kolkataSummary.Totals.Requests != 5 {
		t.Fatalf("expected exact raw data in Asia/Kolkata, got %+v", kolkataSummary)
	}

	// 5. Simulate raw retention deletion on an interior UTC day via deleted coverage daily:
	// Highlights flags truncation while Summary stays backed by persistent hourly cube.
	d1MS := day1.UnixMilli()
	utcDay := d1MS / int64(24*time.Hour/time.Millisecond)
	if _, err := db.SQLDB().ExecContext(ctx, `
		insert into usage_archive_deleted_coverage_daily (utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms)
		values (?, 12, ?, ?)
	`, utcDay, d1MS+500, d1MS+600); err != nil {
		t.Fatalf("insert deleted daily coverage: %v", err)
	}
	hlAfterDelete, err := svc.AnalyticsWrappedHighlights(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("highlights after delete: %v", err)
	}
	if !hlAfterDelete.Coverage.IsTruncatedByRetention || hlAfterDelete.Coverage.FactRequests == nil || *hlAfterDelete.Coverage.FactRequests != hlAfterDelete.Coverage.RetainedRequests+12 {
		t.Fatalf("expected retention truncation flag, got %+v", hlAfterDelete.Coverage)
	}
	scopedHighlights, err := svc.AnalyticsWrappedHighlights(ctx, WrappedRequest{
		Mode: WrappedModeCustom, FromMS: fromMS, ToMS: toMS, Timezone: "Asia/Shanghai",
		Scope: WrappedScopeRequest{Kind: WrappedScopeAPIKey, APIKeyHash: strings.ToUpper(keyHashA)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scopedHighlights.Coverage.RetainedRequests != 4 || scopedHighlights.Coverage.FactRequests != nil {
		t.Fatalf("expected scoped retained count and no unscoped denominator, got %+v", scopedHighlights.Coverage)
	}

	// 6. Cache invalidation when model prices change.
	if err := db.ModelPrices.ReplaceAll(ctx, map[string]model.ModelPrice{
		"claude-sonnet-4-6": {
			Prompt:                  6.0,
			Completion:              30.0,
			CacheRead:               0.6,
			CacheReadConfigured:     true,
			CacheCreation:           7.5,
			CacheCreationConfigured: true,
		},
	}); err != nil {
		t.Fatalf("update prices: %v", err)
	}
	repricedSummary, err := svc.AnalyticsWrappedSummary(ctx, WrappedRequest{
		Mode:     WrappedModeCustom,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: "Asia/Shanghai",
	})
	if err != nil {
		t.Fatalf("repriced summary: %v", err)
	}
	if repricedSummary.Totals.EstimatedCostUSD == nil || *repricedSummary.Totals.EstimatedCostUSD <= *summary.Totals.EstimatedCostUSD*1.9 {
		t.Fatalf("expected cache invalidation and ~2x cost after price double: before=%.2f after=%v",
			*summary.Totals.EstimatedCostUSD, repricedSummary.Totals.EstimatedCostUSD)
	}
}

func TestAnalyticsWrappedWindowBoundariesAndCubeLag(t *testing.T) {
	ctx := t.Context()
	db := newMonitoringTestStore(t)
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(1, 0, 0)
	makeEvent := func(id string, at time.Time, failed bool) usage.Event {
		return monitoringEvent(id, at.UnixMilli(), "fixture-model", "auth", "source", failed, 10, 10, 0, 0, 20, nil)
	}
	inside := makeEvent("inside-archived", start.AddDate(0, 1, 0).Add(time.Hour), false)
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{
		makeEvent("outside-before", start.Add(-time.Minute), false),
		makeEvent("inside-first", start.Add(time.Minute), true),
		inside,
		makeEvent("inside-last", end.Add(-time.Minute), false),
		makeEvent("outside-after", end.Add(time.Minute), false),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	svc := New(db, false)
	req := WrappedRequest{Mode: WrappedModeCalendarYear, Year: 2025, Timezone: "Asia/Kolkata"}
	read := func() *WrappedSummaryResponse {
		t.Helper()
		summary, err := svc.AnalyticsWrappedSummary(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Totals.Requests != 3 || summary.Totals.FailedRequests != 1 || summary.Totals.ActiveDays != 3 {
			t.Fatalf("expected both in-window edges and archived day only; totals: %+v", summary.Totals)
		}
		return summary
	}
	if got := read(); got.Coverage.Source != cubeSourceRaw || got.Snapshot.TimezoneSubhourApproximated {
		t.Fatalf("expected exact sub-hour raw projection: %+v", got.Coverage)
	}
	if _, err := db.SQLDB().ExecContext(ctx, `insert into usage_archive_deleted_coverage_daily
		(utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms) values (?, 1, ?, ?)`,
		inside.TimestampMS/int64(24*time.Hour/time.Millisecond), inside.TimestampMS, inside.TimestampMS); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQLDB().ExecContext(ctx, `delete from usage_events where event_hash = ?`, inside.EventHash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{makeEvent("new-after-window", end.Add(time.Hour), false)}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Coverage.Source != cubeSourceCube || got.Coverage.CubeReady || got.Coverage.RawDeletedEventCount != 1 {
		t.Fatalf("expected persisted history plus retained boundary events while cube catches up, got %+v", got.Coverage)
	}
}

func TestWrappedCacheReleasesKeyAfterPanickingCalculation(t *testing.T) {
	cache := newWrappedCache()
	func() {
		defer func() { _ = recover() }()
		_, _ = cache.Do(t.Context(), "a", func(context.Context) (any, error) { panic("fixture") })
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	value, err := cache.Do(ctx, "a", func(context.Context) (any, error) { return 42, nil })
	if err != nil || value != 42 {
		t.Fatalf("key stuck after interrupted calculation: value=%v err=%v", value, err)
	}
}

func TestAnalyticsWrappedByModelOverflowSlot(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	loc, err := time.LoadLocation("UTC")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	day := time.Date(2026, time.June, 15, 12, 0, 0, 0, loc)
	lat := int64(1000)

	// Seed 8 distinct models on the same day so top 6 populate by_model[0..5]
	// and models #7 + #8 fold cleanly into overflow bucket by_model[6].
	tokenWeights := []int64{8000, 7000, 6000, 5000, 4000, 3000, 2000, 1000}
	events := make([]usage.Event, 0, len(tokenWeights))
	for i, tok := range tokenWeights {
		name := "model-" + string(rune('a'+i))
		ev := monitoringEvent("overflow-"+name, day.Add(time.Duration(i)*time.Minute).UnixMilli(), name, "auth-1", "src-1", false, tok, 0, 0, 0, tok, &lat)
		ev.RequestedModel = name
		ev.ResolvedModel = name
		ev.ResponseModel = name
		ev.Provider = "openai"
		ev.AuthProviderSnapshot = "openai"
		ev.NormalizedTotalInputTokens = tok
		ev.NormalizedUncachedInputTokens = tok
		events = append(events, ev)
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("UsageCube.CatchUp: %v", err)
	}

	svc := New(db, false)
	summary, err := svc.AnalyticsWrappedSummary(ctx, WrappedRequest{
		Mode:     WrappedModeCalendarYear,
		Year:     2026,
		Timezone: "UTC",
	})
	if err != nil {
		t.Fatalf("AnalyticsWrappedSummary: %v", err)
	}
	if len(summary.DailySeries) != 1 {
		t.Fatalf("expected 1 daily point, got %d", len(summary.DailySeries))
	}
	pt := summary.DailySeries[0]
	want := [7]int64{8000, 7000, 6000, 5000, 4000, 3000, 3000}
	if pt.ByModel != want {
		t.Fatalf("by_model = %v, want %v", pt.ByModel, want)
	}
	var total int64
	for _, v := range pt.ByModel {
		total += v
	}
	if total != pt.Tokens || pt.Tokens != 36000 {
		t.Fatalf("by_model sum = %d, pt.Tokens = %d, want 36000", total, pt.Tokens)
	}
}

func TestAnalyticsWrappedPeakMinuteBurst(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	base := time.Date(2026, time.December, 15, 9, 10, 0, 0, time.UTC)

	lat1, ttft1 := int64(4200), int64(650)
	lat2, ttft2 := int64(3100), int64(9999) // exceeds latency -> normalized to 0
	lat3 := int64(2400)

	ev1 := monitoringEvent("burst-1", base.UnixMilli(), "gemini-4-neon-xhigh", "auth-1", "src-1", false, 500, 320, 0, 0, 820, &lat1)
	ev1.TTFTMS = &ttft1
	ev2 := monitoringEvent("burst-2", base.Add(800*time.Millisecond).UnixMilli(), "deepseek-v4.1-flash", "auth-1", "src-1", false, 400, 210, 0, 0, 610, &lat2)
	ev2.TTFTMS = &ttft2
	ev3 := monitoringEvent("burst-3", base.Add(1500*time.Millisecond).UnixMilli(), "gemini-4-neon-xhigh", "auth-1", "src-1", true, 100, 0, 0, 0, 100, &lat3)
	ev3.FailBody = "secret upstream error body must never leak"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev1, ev2, ev3}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("UsageCube.CatchUp: %v", err)
	}

	svc := New(db, false)
	hi, err := svc.AnalyticsWrappedHighlights(ctx, WrappedRequest{
		Mode:     WrappedModeCalendarYear,
		Year:     2026,
		Timezone: "UTC",
	})
	if err != nil {
		t.Fatalf("AnalyticsWrappedHighlights: %v", err)
	}
	if hi.PeakMinuteBurst == nil {
		t.Fatalf("expected PeakMinuteBurst to be populated")
	}
	if hi.PeakMinuteBurst.PeakCount != 3 || hi.PeakMinuteBurst.TotalInWindow != 3 || len(hi.PeakMinuteBurst.Traces) != 3 {
		t.Fatalf("unexpected burst summary: %+v", hi.PeakMinuteBurst)
	}
	if hi.PeakMinuteBurst.Traces[0].TTFTMS != 650 {
		t.Fatalf("trace[0].TTFTMS = %d, want 650", hi.PeakMinuteBurst.Traces[0].TTFTMS)
	}
	if hi.PeakMinuteBurst.Traces[1].TTFTMS != 0 {
		t.Fatalf("trace[1].TTFTMS = %d, want 0 (clamped when > duration)", hi.PeakMinuteBurst.Traces[1].TTFTMS)
	}
	if !hi.PeakMinuteBurst.Traces[2].Failed {
		t.Fatalf("trace[2].Failed = false, want true")
	}
}

func TestAnalyticsWrappedStoryCrossWindowBurst(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	base := time.Date(2026, time.November, 11, 7, 20, 0, 0, time.UTC)

	// Starts 25 seconds BEFORE peak (so 10s before winStart = peak - 15s) and stays
	// in-flight past the peak moment.
	longLat := int64(40_000)
	longTTFT := int64(500)
	evCarry := monitoringEvent("carry-in", base.Add(-25*time.Second).UnixMilli(), "gemini-4-neon-xhigh", "auth-1", "src-1", false, 800, 500, 0, 0, 1300, &longLat)
	evCarry.TTFTMS = &longTTFT
	evCarry.UserAgent = "codex-cli/0.45.0"

	shortLat := int64(5000)
	ev1 := monitoringEvent("peak-1", base.UnixMilli(), "deepseek-v4.1-flash", "auth-1", "src-1", false, 300, 100, 0, 0, 400, &shortLat)
	ev2 := monitoringEvent("peak-2", base.Add(400*time.Millisecond).UnixMilli(), "gemini-4-hydrogen-xhigh", "auth-1", "src-1", false, 350, 120, 0, 0, 470, &shortLat)

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evCarry, ev1, ev2}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("UsageCube.CatchUp: %v", err)
	}

	svc := New(db, false)
	story, err := svc.AnalyticsWrappedStory(ctx, WrappedRequest{
		Mode:     WrappedModeCalendarYear,
		Year:     2026,
		Timezone: "UTC",
	})
	if err != nil {
		t.Fatalf("AnalyticsWrappedStory: %v", err)
	}
	if story.SnapshotID == "" || story.Summary == nil || story.Highlights == nil || story.Highlights.PeakMinuteBurst == nil {
		t.Fatalf("expected full atomic story snapshot, got %+v", story)
	}
	burst := story.Highlights.PeakMinuteBurst
	if burst.PeakCount != 3 {
		t.Fatalf("PeakCount = %d, want 3", burst.PeakCount)
	}
	if burst.WindowStartedCount != 2 || burst.WindowOverlappingCount != 3 {
		t.Fatalf("started=%d overlapping=%d, want started=2 overlapping=3", burst.WindowStartedCount, burst.WindowOverlappingCount)
	}
	var sawCarry bool
	for _, tr := range burst.Traces {
		if tr.ContinuesBefore {
			sawCarry = true
			if !tr.ActiveAtPeak {
				t.Fatalf("carry-in trace expected ActiveAtPeak=true: %+v", tr)
			}
			if tr.TTFTMS != 0 {
				t.Fatalf("carry-in trace TTFTMS = %d, want 0 (never fabricate TTFT when started before window)", tr.TTFTMS)
			}
		}
	}
	if !sawCarry {
		t.Fatalf("expected carry-in overlapping trace with ContinuesBefore=true, got %+v", burst.Traces)
	}
	clues := story.Highlights.PeakDayClues
	if clues == nil {
		t.Fatalf("expected PeakDayClues for peak day, got nil")
	}
	if clues.Date != "2026-11-11" || clues.Calls != 3 {
		t.Fatalf("PeakDayClues = %+v, want Date=2026-11-11 Calls=3", clues)
	}
	if clues.TopClient == "" || len(clues.TopModels) < 2 || clues.TopModels[0] != "gemini-4-neon-xhigh" {
		t.Fatalf("PeakDayClues models/client unexpected: %+v", clues)
	}
	if clues.PeakWindowStart > 7 || clues.PeakWindowEnd < 8 {
		t.Fatalf("PeakDayClues window = %d..%d, expected covering hour 7", clues.PeakWindowStart, clues.PeakWindowEnd)
	}
}

func TestWrappedAPIKeyIndexCacheStabilityAndScanBudget(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db.SQLDB()); err != nil {
		t.Fatalf("RunDerivedStartupMaintenance: %v", err)
	}

	// 1. Verify (api_key_hash, timestamp_ms) index exists and is selected by SQLite planner.
	var planDetail string
	rows, err := db.SQLDB().QueryContext(ctx, `
		explain query plan
		select timestamp_ms, failed from usage_events
		where timestamp_ms >= 1000 and timestamp_ms < 2000 and api_key_hash = 'abc'
		order by timestamp_ms asc, id asc
	`)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		planDetail += detail + "\n"
	}
	if !strings.Contains(planDetail, "idx_usage_events_api_key_ts") {
		t.Fatalf("expected query plan to use idx_usage_events_api_key_ts, got:\n%s", planDetail)
	}

	// 2. Verify active-year cache does NOT bust when a new event arrives (TTL-bounded stability).
	// Anchor to Jan 1 00:00:00 UTC of the current year so seeded events remain inside the
	// elapsed-year window ([Jan 1, tomorrow)) on every calendar day including Jan 1-15.
	nowYear := time.Now().UTC().Year()
	base := time.Date(nowYear, time.January, 1, 0, 0, 0, 0, time.UTC)
	lat := int64(2500)
	keyHash := strings.Repeat("a", 64)
	seedEvents := make([]usage.Event, 0, 6)
	for i := 0; i < 6; i++ {
		ev := monitoringEvent(
			"cache-ev-"+string(rune('a'+i)),
			base.Add(time.Duration(i)*time.Millisecond).UnixMilli(),
			"gemini-4-neon-xhigh",
			"auth-1",
			"src-1",
			false,
			100,
			50,
			0,
			0,
			150,
			&lat,
		)
		ev.APIKeyHash = keyHash
		seedEvents = append(seedEvents, ev)
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, seedEvents); err != nil {
		t.Fatalf("InsertBatch seed: %v", err)
	}
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}

	svc := New(db, false)
	req := WrappedRequest{Mode: WrappedModeCalendarYear, Year: nowYear, Timezone: "UTC"}
	story1, err := svc.AnalyticsWrappedStory(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsWrappedStory #1: %v", err)
	}
	if story1.Summary.Totals.Requests != 6 || story1.Highlights.Coverage.RetainedRequests != 6 {
		t.Fatalf("story #1 counts = summary:%d highlights:%d, want 6/6",
			story1.Summary.Totals.Requests, story1.Highlights.Coverage.RetainedRequests)
	}

	// Insert 1 fresh event WITHOUT running CatchUp yet (simulating live write ahead
	// of background cube tick): live TTL cache must hold steady without falling back to raw scan.
	extra := monitoringEvent("cache-ev-live", base.Add(30*time.Millisecond).UnixMilli(), "gemini-4-neon-xhigh", "auth-1", "src-1", false, 100, 50, 0, 0, 150, &lat)
	extra.APIKeyHash = keyHash
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{extra}); err != nil {
		t.Fatalf("InsertBatch extra: %v", err)
	}
	story2, err := svc.AnalyticsWrappedStory(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsWrappedStory #2 (pre-catchup): %v", err)
	}
	if story2.Summary != story1.Summary || story2.Highlights != story1.Highlights {
		t.Fatalf("expected active-year live TTL cache hit even before cube CatchUp ticks")
	}
	// After CatchUp catches up, active-year TTL cache should still stay warm.
	if _, err := db.UsageCube.CatchUp(ctx, 1000, time.Now().UnixMilli()); err != nil {
		t.Fatalf("CatchUp extra: %v", err)
	}
	story3, err := svc.AnalyticsWrappedStory(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsWrappedStory #3 (post-catchup): %v", err)
	}
	if story3.Summary != story1.Summary || story3.Highlights != story1.Highlights {
		t.Fatalf("expected active-year live TTL cache hit without per-request cache busting")
	}

	// 3. Verify graceful truncation when scan row budget is reached (never errors out).
	tx, err := db.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()
	fromMS := time.Date(nowYear, time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	toMS := time.Date(nowYear+1, time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	bundle, err := usageeventrepo.QueryWrappedHighlightsBundleWithOptionsTx(
		ctx,
		tx,
		fromMS,
		toMS,
		"",
		time.UTC,
		usageeventrepo.WrappedHighlightsScanOptions{
			MaxConcurrencySamples:      1000,
			ClientPrefixCandidateLimit: 4,
			MaxScanRows:                3,
		},
	)
	if err != nil {
		t.Fatalf("QueryWrappedHighlightsBundleWithOptionsTx: %v", err)
	}
	if !bundle.TruncatedByWorkLimit || bundle.RetainedRequests != 3 {
		t.Fatalf("expected graceful truncation at 3 rows, got truncated=%v retained=%d",
			bundle.TruncatedByWorkLimit, bundle.RetainedRequests)
	}
}
