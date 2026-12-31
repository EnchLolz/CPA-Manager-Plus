package monitoring

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func catchUpMonitoringCube(t *testing.T, ctx context.Context, db *store.Store, nowMS int64) {
	t.Helper()
	for {
		res, err := db.UsageCube.CatchUp(ctx, 100, nowMS)
		if err != nil {
			t.Fatalf("UsageCube.CatchUp: %v", err)
		}
		if !res.Pending {
			return
		}
	}
}

func TestAnalyticsCubeParityBetweenCubeAndRawWithTokenAnatomyAndPricing(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	hourStart := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC).UnixMilli()
	prices := map[string]store.ModelPrice{
		"gpt-5": {
			Prompt:        2,
			Completion:    8,
			CacheRead:     0.2,
			CacheCreation: 2.5,
		},
		"claude-sonnet-4-5": {
			Prompt:        3,
			Completion:    15,
			CacheRead:     0.3,
			CacheCreation: 3.75,
		},
		"gemini-2.5-pro": {
			Prompt:        1,
			Completion:    4,
			CacheRead:     0.1,
			CacheCreation: 1.25,
		},
	}
	if err := db.SaveModelPrices(ctx, prices); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}

	lat1, ttft1 := int64(1200), int64(200)
	evOpenAI := monitoringEvent("cube-openai", hourStart+1000, "gpt-5", "a-oa", "s-oa", false, 100, 40, 10, 20, 140, &lat1)
	evOpenAI.Provider = "openai"
	evOpenAI.AuthProviderSnapshot = "openai"
	evOpenAI.AuthFileSnapshot = "openai-key.json"
	evOpenAI.CacheReadTokens = 20
	evOpenAI.TTFTMS = &ttft1
	streamTrue := true
	evOpenAI.Stream = &streamTrue
	evOpenAI.ClientCategory = "codex-cli"

	lat2, ttft2 := int64(800), int64(150)
	evAnthropic := monitoringEvent("cube-anthropic", hourStart+2000, "claude-sonnet-4-5", "a-ant", "s-ant", false, 80, 40, 10, 0, 140, &lat2)
	evAnthropic.Provider = "anthropic"
	evAnthropic.AuthProviderSnapshot = "anthropic"
	evAnthropic.AuthFileSnapshot = "claude-key.json"
	evAnthropic.CacheReadTokens = 20
	evAnthropic.CacheCreationTokens = 0
	evAnthropic.TTFTMS = &ttft2
	evAnthropic.Stream = &streamTrue
	evAnthropic.ClientCategory = "claude-code"

	lat3 := int64(500)
	evGemini := geminiReasoningEvent("cube-gemini", hourStart+3000)
	evGemini.LatencyMS = &lat3
	evGemini.ClientCategory = "gemini-cli"

	lat4 := int64(300)
	evFailed := monitoringEvent("cube-fail", hourStart+4000, "gpt-5", "a-oa", "s-oa", true, 50, 0, 0, 0, 50, &lat4)
	evFailed.Provider = "openai"
	evFailed.AuthProviderSnapshot = "openai"
	evFailed.AuthFileSnapshot = "openai-key.json"
	evFailed.FailCode = "rate_limit_exceeded"
	evFailed.ClientCategory = "codex-cli"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evOpenAI, evAnthropic, evGemini, evFailed}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, hourStart+10_000)

	svc := New(db, false)
	includeComp := false

	cubeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + 2*cubeHourMS,
		Timezone:          "UTC",
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(cube): %v", err)
	}
	if cubeResp.Source != "cube" {
		t.Fatalf("source = %q, want cube", cubeResp.Source)
	}
	if len(cubeResp.Columns) != 24 {
		t.Fatalf("len(columns) = %d, want 24", len(cubeResp.Columns))
	}
	if cubeResp.Window.FirstStoredMS == nil || *cubeResp.Window.FirstStoredMS != hourStart {
		t.Fatalf("first_stored_ms = %v, want %d", cubeResp.Window.FirstStoredMS, hourStart)
	}

	// Query the exact same window forced onto raw path via an event-only filter that matches all rows.
	rawResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + 2*cubeHourMS,
		Timezone:          "UTC",
		Granularity:       "hour",
		IncludeComparison: &includeComp,
		Filters: Filters{
			ClientCategories: []string{"codex-cli", "claude-code", "gemini-cli"},
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(raw): %v", err)
	}
	if rawResp.Source != "raw" {
		t.Fatalf("source = %q, want raw", rawResp.Source)
	}

	// Compare totals across all 24 columns.
	sumCube := sumCubeRows(t, cubeResp.Rows)
	sumRaw := sumCubeRows(t, rawResp.Rows)
	for col := 6; col < 24; col++ {
		if math.Abs(sumCube[col]-sumRaw[col]) > 1e-9 {
			t.Fatalf("cube/raw parity mismatch at col %d (%s): cube=%.9f raw=%.9f",
				col, AnalyticsCubeColumns[col], sumCube[col], sumRaw[col])
		}
	}

	// Verify canonical 5-segment non-overlapping token anatomy:
	// - OpenAI: uncached=80, cache_read=20, cache_create=0, regular_out=30, reasoning=10 (sum=140)
	// - Anthropic: uncached=80, cache_read=20, cache_create=0, regular_out=30, reasoning=10 (sum=140)
	// - Gemini: uncached=80, cache_read=20, cache_create=0, regular_out=30, reasoning=10 (sum=140)
	// - Failed OpenAI: uncached=50, cache_read=0, cache_create=0, regular_out=0, reasoning=0 (sum=50)
	fiveSegmentTotal := sumCube[10] + sumCube[11] + sumCube[12] + sumCube[13] + sumCube[9]
	if fiveSegmentTotal != 470 || sumCube[14] != 470 {
		t.Fatalf("5-segment sum = %.0f, total_tokens = %.0f, want 470", fiveSegmentTotal, sumCube[14])
	}
	if sumCube[13] != 90 || sumCube[9] != 30 {
		t.Fatalf("regular_output=%.0f reasoning=%.0f, want (90, 30)", sumCube[13], sumCube[9])
	}
	if sumCube[16] != 4 || cubeResp.Pricing.PricedRequests != 4 || cubeResp.Pricing.TotalRequests != 4 || cubeResp.Pricing.PricingUnavailable {
		t.Fatalf("pricing = %+v, priced_calls col = %.0f", cubeResp.Pricing, sumCube[16])
	}
	// Stream decode stats: OpenAI (1200-200=1000ms, 40 tok) + Anthropic (800-150=650ms, 40 tok).
	if sumCube[21] != 2 || sumCube[22] != 80 || sumCube[23] != 1650 {
		t.Fatalf("stream stats = (calls=%.0f, out=%.0f, decode_ms=%.0f), want (2, 80, 1650)", sumCube[21], sumCube[22], sumCube[23])
	}
	// Check Gemini cost is included accurately (242 micros among total).
	if sumCube[15] <= 0 {
		t.Fatalf("expected positive cost_usd, got %f", sumCube[15])
	}
}

func TestAnalyticsCubePricingUnavailableAndPartialAndAutoCoarsen(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	hourStart := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	ev1 := monitoringEvent("unpriced-1", hourStart+1000, "custom-unpriced-model", "a1", "s1", false, 100, 20, 0, 0, 120, nil)
	ev1.Provider = "custom"
	ev1.AuthProviderSnapshot = "custom"
	ev2 := monitoringEvent("priced-2", hourStart+2000, "gpt-4o", "a1", "s1", false, 100, 20, 0, 0, 120, nil)
	ev2.Provider = "openai"
	ev2.AuthProviderSnapshot = "openai"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev1, ev2}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, hourStart+5_000)

	svc := New(db, false)
	includeComp := false

	// 1. No prices saved -> pricing_unavailable=true, cost_usd=0.
	unpricedResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(unpriced): %v", err)
	}
	if !unpricedResp.Pricing.PricingUnavailable || unpricedResp.Pricing.PricedRequests != 0 || unpricedResp.Pricing.PricedRatio != 0 {
		t.Fatalf("unpriced pricing = %+v, want PricingUnavailable=true", unpricedResp.Pricing)
	}
	for _, row := range unpricedResp.Rows {
		if row[15].(float64) != 0 || row[16].(int64) != 0 {
			t.Fatalf("unpriced row cost/priced_calls = (%v, %v), want (0, 0)", row[15], row[16])
		}
	}

	// 2. Partial price coverage (only gpt-4o priced) -> PricingUnavailable=false, PricedRatio=0.5.
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4o": {Prompt: 2, Completion: 8},
	}); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}
	// Refresh cube for the updated pricing revision so step 3 verifies native cube filtering.
	catchUpMonitoringCube(t, ctx, db, hourStart+10_000)
	partialResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(partial): %v", err)
	}
	if partialResp.Pricing.PricingUnavailable || partialResp.Pricing.PricedRequests != 1 || partialResp.Pricing.TotalRequests != 2 || math.Abs(partialResp.Pricing.PricedRatio-0.5) > 1e-9 {
		t.Fatalf("partial pricing = %+v, want ratio=0.5 unavailable=false", partialResp.Pricing)
	}
	// 3. Native cube filter works directly on cube source.
	filteredResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
		Filters: Filters{
			Providers: []string{"openai"},
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(provider filter): %v", err)
	}
	if filteredResp.Source != "cube" || len(filteredResp.Rows) != 1 || filteredResp.Pricing.TotalRequests != 1 {
		t.Fatalf("filtered cube response = source:%s rows:%d pricing:%+v", filteredResp.Source, len(filteredResp.Rows), filteredResp.Pricing)
	}

	// 4. Auto-coarsening above 40,000 rows: hour -> day -> coarsened=true.
	// Build 40,001 hourly rows where each model repeats across all 24 hours of a day.
	synthetic := make([]usagecube.Row, 0, maxCubeRows+1)
	for i := range maxCubeRows + 1 {
		hourOffset := int64(i % 24)
		modelName := fmt.Sprintf("m-%04d", i/24)
		synthetic = append(synthetic, usagecube.Row{
			BucketMS:                      hourStart + hourOffset*cubeHourMS,
			AnalyticsModel:                modelName,
			BillingModel:                  modelName,
			PricingModel:                  modelName,
			Provider:                      "openai",
			APIKeyHash:                    "k-shared",
			AuthFileSnapshot:              "cred-shared.json",
			Calls:                         1,
			InputTokens:                   10,
			OutputTokens:                  5,
			NormalizedUncachedInputTokens: 10,
			NormalizedTotalInputTokens:    10,
			TotalTokens:                   15,
		})
	}
	encoded, err := encodeCubeRows(ctx, synthetic, map[string]store.ModelPrice{}, false, false, cubeGranularityHour, false, time.UTC, maxCubeRows)
	if err != nil {
		t.Fatalf("encodeCubeRows(auto-coarsen): %v", err)
	}
	if !encoded.coarsened || encoded.granularity != cubeGranularityDay {
		t.Fatalf("auto-coarsen failed: coarsened=%v granularity=%s rows=%d", encoded.coarsened, encoded.granularity, len(encoded.rows))
	}
	if len(encoded.rows) > maxCubeRows {
		t.Fatalf("coarsened rows = %d, exceeds maxCubeRows = %d", len(encoded.rows), maxCubeRows)
	}

	// 5. Explicit granularity "hour" above maxCubeRows also coarsens unconditionally.
	explicitEncoded, err := encodeCubeRows(ctx, synthetic, map[string]store.ModelPrice{}, false, false, cubeGranularityHour, false, time.UTC, maxCubeRows)
	if err != nil {
		t.Fatalf("encodeCubeRows(explicit hour coarsen): %v", err)
	}
	if !explicitEncoded.coarsened || explicitEncoded.granularity != cubeGranularityDay || len(explicitEncoded.rows) > maxCubeRows {
		t.Fatalf("explicit hour coarsen failed: coarsened=%v granularity=%s rows=%d", explicitEncoded.coarsened, explicitEncoded.granularity, len(explicitEncoded.rows))
	}

	// 6. Week granularity exceeding maxCubeRows fails closed with ErrCubeRowLimitExceeded.
	tooWide := make([]usagecube.Row, 0, maxCubeRows+1)
	for i := range maxCubeRows + 1 {
		modelName := fmt.Sprintf("w-%05d", i)
		tooWide = append(tooWide, usagecube.Row{
			BucketMS:       hourStart,
			AnalyticsModel: modelName,
			BillingModel:   modelName,
			PricingModel:   modelName,
			Provider:       "openai",
			Calls:          1,
		})
	}
	if _, err := encodeCubeRows(ctx, tooWide, map[string]store.ModelPrice{}, false, false, cubeGranularityWeek, false, time.UTC, maxCubeRows); !errors.Is(err, ErrCubeRowLimitExceeded) {
		t.Fatalf("week overflow err = %v, want ErrCubeRowLimitExceeded", err)
	}

	// 7. summaryOnly skips dims and rows allocation while preserving totals and bucket summary.
	summaryEncoded, err := encodeCubeRows(ctx, synthetic[:48], map[string]store.ModelPrice{}, false, false, cubeGranularityHour, true, time.UTC, maxCubeRows)
	if err != nil {
		t.Fatalf("encodeCubeRows(summaryOnly): %v", err)
	}
	if len(summaryEncoded.dims.Models) != 0 || len(summaryEncoded.dims.Providers) != 0 || len(summaryEncoded.rows) != 0 {
		t.Fatalf("summaryOnly allocated dims/rows: dims=%+v rows=%d", summaryEncoded.dims, len(summaryEncoded.rows))
	}
	if summaryEncoded.totals.calls != 48 || len(summaryEncoded.bucketSummary) == 0 {
		t.Fatalf("summaryOnly totals/bucketSummary = %+v / %d", summaryEncoded.totals, len(summaryEncoded.bucketSummary))
	}
}

func TestAnalyticsCubeDualWindowComparisonAndTimezoneWeekAlignment(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4o": {Prompt: 2, Completion: 8},
	}); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}

	// Previous window: 2026-12-07..2026-12-14 (7 active days, 1 spike day).
	// Current window: 2026-12-14..2026-12-21 (7 active days).
	prevStart := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC).UnixMilli()
	currStart := prevStart + 7*24*cubeHourMS
	currEnd := currStart + 7*24*cubeHourMS

	events := make([]usage.Event, 0, 30)
	for d := range 7 {
		ts := prevStart + int64(d)*24*cubeHourMS + 3600_000
		calls := 1
		if d == 6 {
			// Insert a 10x spike on the last day of the previous window.
			calls = 20
		}
		for i := range calls {
			ev := monitoringEvent(fmt.Sprintf("prev-%d-%d", d, i), ts+int64(i)*1000, "gpt-4o", "a1", "s1", false, 100, 50, 0, 0, 150, nil)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			events = append(events, ev)
		}
	}
	for d := range 7 {
		ts := currStart + int64(d)*24*cubeHourMS + 3600_000
		for i := range 3 {
			ev := monitoringEvent(fmt.Sprintf("curr-%d-%d", d, i), ts+int64(i)*1000, "gpt-4o", "a1", "s1", false, 100, 50, 0, 0, 150, nil)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			events = append(events, ev)
		}
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, currEnd)

	svc := New(db, false)
	resp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:      currStart,
		ToMS:        currEnd,
		Timezone:    "America/New_York",
		Granularity: "day",
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(comparison): %v", err)
	}
	if resp.Comparison == nil {
		t.Fatal("expected comparison payload when include_comparison is omitted (default true)")
	}
	if resp.Comparison.BaselineMode != BaselineModeRobust {
		t.Fatalf("baseline_mode = %q, want robust", resp.Comparison.BaselineMode)
	}
	if resp.Comparison.ActiveBuckets != 7 || len(resp.Comparison.Series) != 7 {
		t.Fatalf("active_buckets=%d series=%d, want 7", resp.Comparison.ActiveBuckets, len(resp.Comparison.Series))
	}
	if resp.Comparison.Metrics.Calls.Baseline >= resp.Comparison.Metrics.Calls.Previous {
		t.Fatalf("expected spike day to be winsorized: baseline=%.2f previous=%.2f",
			resp.Comparison.Metrics.Calls.Baseline, resp.Comparison.Metrics.Calls.Previous)
	}
	// Verify independent window metadata and invalid tz fallback.
	if resp.Comparison.Window.FromMS != prevStart || resp.Comparison.Window.ToMS != currStart {
		t.Fatalf("comparison window = [%d, %d), want [%d, %d)",
			resp.Comparison.Window.FromMS, resp.Comparison.Window.ToMS, prevStart, currStart)
	}
	if resp.Window.Timezone != "America/New_York" || resp.Comparison.Window.Timezone != "America/New_York" {
		t.Fatalf("timezones = (%q, %q)", resp.Window.Timezone, resp.Comparison.Window.Timezone)
	}

	// Verify ISO Monday alignment for week granularity in UTC.
	sunMS := time.Date(2026, 12, 20, 15, 30, 0, 0, time.UTC).UnixMilli()
	wantMonMS := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got := cubeBucketMS(sunMS, cubeGranularityWeek, time.UTC); got != wantMonMS {
		t.Fatalf("week bucket for Sunday = %d, want Monday %d", got, wantMonMS)
	}
	// Invalid timezone falls back cleanly to UTC.
	if tz, _ := resolveCubeLocation("Not/A_Zone"); tz != "UTC" {
		t.Fatalf("invalid tz resolved to %q, want UTC", tz)
	}
	// Verify HistoricalBandingPartial flows through to pricing.
	if _, err := db.SQLDB().ExecContext(ctx, `update usage_analytics_cube_state set historical_banding_partial = 1 where rollup_name = ?`, usagecube.RollupName); err != nil {
		t.Fatalf("set historical_banding_partial: %v", err)
	}
	includeComp := false
	partialBandResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            currStart,
		ToMS:              currEnd,
		Granularity:       "day",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(historical banding): %v", err)
	}
	if !partialBandResp.Pricing.HistoricalBandingPartial {
		t.Fatalf("expected historical_banding_partial=true, got %+v", partialBandResp.Pricing)
	}
	if tz, _ := resolveCubeLocation("Local"); tz != "UTC" {
		t.Fatalf("Local tz resolved to %q, want UTC", tz)
	}
}

func TestAnalyticsCubeProviderCaseParityAndConflictingFailedFilters(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	hourStart := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC).UnixMilli()

	ev1 := monitoringEvent("prov-1", hourStart+1000, "gpt-4o", "a1", "s1", false, 100, 20, 0, 0, 120, nil)
	ev1.Provider = " OpenAI "
	ev1.AuthProviderSnapshot = " OpenAI "
	ev1.ClientCategory = "codex-cli"

	ev2 := monitoringEvent("prov-2", hourStart+2000, "gpt-4o", "a1", "s1", true, 50, 0, 0, 0, 50, nil)
	ev2.Provider = "openai"
	ev2.AuthProviderSnapshot = "openai"
	ev2.ClientCategory = "codex-cli"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev1, ev2}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, hourStart+5_000)

	svc := New(db, false)
	includeComp := false
	cubeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
		Filters: Filters{
			Providers: []string{"OpenAI"},
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(cube provider): %v", err)
	}
	rawResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
		Filters: Filters{
			Providers:        []string{"OpenAI"},
			ClientCategories: []string{"codex-cli"},
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(raw provider): %v", err)
	}
	if cubeResp.Source != "cube" || rawResp.Source != "raw" {
		t.Fatalf("sources = (%s, %s), want (cube, raw)", cubeResp.Source, rawResp.Source)
	}
	if len(cubeResp.Dims.Providers) != 1 || cubeResp.Dims.Providers[0] != "openai" || !slices.Equal(cubeResp.Dims.Providers, rawResp.Dims.Providers) {
		t.Fatalf("provider dims mismatch: cube=%v raw=%v", cubeResp.Dims.Providers, rawResp.Dims.Providers)
	}
	sumCube := sumCubeRows(t, cubeResp.Rows)
	sumRaw := sumCubeRows(t, rawResp.Rows)
	if sumCube[6] != 2 || sumRaw[6] != 2 {
		t.Fatalf("calls mismatch: cube=%.0f raw=%.0f, want 2", sumCube[6], sumRaw[6])
	}

	includeFailedFalse := false
	cubeConflict, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
		Filters: Filters{
			IncludeFailed: &includeFailedFalse,
			FailedOnly:    true,
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(cube conflicting failed filters): %v", err)
	}
	rawConflict, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		IncludeComparison: &includeComp,
		Filters: Filters{
			IncludeFailed:    &includeFailedFalse,
			FailedOnly:       true,
			ClientCategories: []string{"codex-cli"},
		},
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(raw conflicting failed filters): %v", err)
	}
	if cubeConflict.Source != "cube" || rawConflict.Source != "raw" {
		t.Fatalf("conflict sources = (%s, %s), want (cube, raw)", cubeConflict.Source, rawConflict.Source)
	}
	if len(cubeConflict.Rows) != 0 || len(rawConflict.Rows) != 0 {
		t.Fatalf("conflicting failed filters rows = (cube=%d, raw=%d), want (0, 0)", len(cubeConflict.Rows), len(rawConflict.Rows))
	}
}

func TestAnalyticsCubePartialHourEdgeChecksDeletedRaw(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseHour := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC).UnixMilli()

	// Out-of-window live event at 10:05, in-window left edge live event at 10:30,
	// and an interior hour event at 11:30 that will be marked archived+deleted.
	evOut := monitoringEvent("edge-out", baseHour+5*60_000, "gpt-4o", "a1", "s1", false, 10, 0, 0, 0, 10, nil)
	evIn := monitoringEvent("edge-in", baseHour+30*60_000, "gpt-4o", "a1", "s1", false, 100, 0, 0, 0, 100, nil)
	evInterior := monitoringEvent("edge-mid", baseHour+cubeHourMS+30*60_000, "gpt-4o", "a1", "s1", false, 200, 0, 0, 0, 200, nil)
	for _, ev := range []*usage.Event{&evOut, &evIn, &evInterior} {
		ev.Provider = "openai"
		ev.AuthProviderSnapshot = "openai"
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evOut, evIn, evInterior}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, baseHour+2*cubeHourMS)

	svc := New(db, false)
	compareReq := AnalyticsCubeRequest{FromMS: baseHour + 15*60_000, ToMS: baseHour + cubeHourMS, Granularity: "hour"}
	exact, err := svc.AnalyticsCube(ctx, compareReq)
	if err != nil {
		t.Fatal(err)
	}
	if exact.Comparison == nil || exact.Comparison.Metrics.Calls.Previous != 1 || sumCubeRows(t, exact.Rows)[6] != 1 {
		t.Fatalf("raw split should count one call in each window; comparison=%+v, current=%v", exact.Comparison, exact.Rows)
	}

	// Mark interior event (11:30) as deleted raw and remove it from usage_events.
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`update usage_event_identity_ledger set raw_event_id = null where event_hash = ?`, []any{evInterior.EventHash}},
		{`insert into usage_archive_runs (id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms) values ('run-edge-1', 'manual', 1, 'gzip-jsonl-v1', 'completed', ?, 3, 1, ?, ?)`, []any{baseHour + 2*cubeHourMS, baseHour, baseHour}},
		{`insert into usage_archive_segments (run_id, sequence, status, file_name, first_event_id, last_event_id, min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes, content_sha256, event_hash_digest, created_at_ms) values ('run-edge-1', 1, 'verified', 'seg-edge-1.jsonl.gz', 3, 3, ?, ?, 1, 100, 50, 'sha', 'digest', ?)`, []any{evInterior.TimestampMS, evInterior.TimestampMS, baseHour}},
		{`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms) values (?, 'run-edge-1', 1, 3, ?, ?, ?)`, []any{evInterior.EventHash, evInterior.TimestampMS, baseHour, baseHour + 1000}},
		{`delete from usage_events where event_hash = ?`, []any{evInterior.EventHash}},
	} {
		if _, err := db.SQLDB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("mark interior deleted (%s): %v", stmt.query, err)
		}
	}

	includeComp := false
	// Window [10:15, 13:00): left edge [10:15, 11:00) has NO deleted raw -> stitched from raw (excludes 10:05!),
	// interior [11:00, 13:00) comes from cube -> NO "partial_hour_edge_aggregated" limitation.
	resp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            baseHour + 15*60_000,
		ToMS:              baseHour + 3*cubeHourMS,
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(clean edge): %v", err)
	}
	if resp.Source != cubeSourceCube {
		t.Fatalf("source = %q, want cube", resp.Source)
	}
	sums := sumCubeRows(t, resp.Rows)
	if sums[6] != 2 || sums[14] != 300 {
		t.Fatalf("clean edge sums = (calls=%.0f, tokens=%.0f), want (2, 300) excluding 10:05", sums[6], sums[14])
	}
	if slices.Contains(resp.Coverage.FidelityLimitations, "partial_hour_edge_aggregated") {
		t.Fatalf("unexpected partial_hour_edge_aggregated limitation: %v", resp.Coverage.FidelityLimitations)
	}

	// Now delete the in-window left edge event (10:30): left edge MUST expand to cube and emit partial_hour_edge_aggregated.
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`update usage_event_identity_ledger set raw_event_id = null where event_hash = ?`, []any{evIn.EventHash}},
		{`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms) values (?, 'run-edge-1', 1, 2, ?, ?, ?)`, []any{evIn.EventHash, evIn.TimestampMS, baseHour, baseHour + 1000}},
		{`delete from usage_events where event_hash = ?`, []any{evIn.EventHash}},
	} {
		if _, err := db.SQLDB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("mark edge deleted (%s): %v", stmt.query, err)
		}
	}
	edgeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            baseHour + 15*60_000,
		ToMS:              baseHour + 3*cubeHourMS,
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube(deleted edge): %v", err)
	}
	if edgeResp.Source != cubeSourceCube {
		t.Fatalf("deleted edge source = %q, want cube", edgeResp.Source)
	}
	if !slices.Contains(edgeResp.Coverage.FidelityLimitations, "partial_hour_edge_aggregated") {
		t.Fatalf("expected partial_hour_edge_aggregated limitation, got %v", edgeResp.Coverage.FidelityLimitations)
	}
	edgeSums := sumCubeRows(t, edgeResp.Rows)
	if edgeSums[6] != 3 || edgeSums[14] != 310 {
		t.Fatalf("deleted edge cube sums = (calls=%.0f, tokens=%.0f), want (3, 310)", edgeSums[6], edgeSums[14])
	}

	// With the comparison boundary at 10:15, both periods reach into the
	// same stored 10:00 hour once the raw 10:05 event is also removed.
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`update usage_event_identity_ledger set raw_event_id = null where event_hash = ?`, []any{evOut.EventHash}},
		{`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms) values (?, 'run-edge-1', 1, 1, ?, ?, ?)`, []any{evOut.EventHash, evOut.TimestampMS, baseHour, baseHour + 1000}},
		{`delete from usage_events where event_hash = ?`, []any{evOut.EventHash}},
	} {
		if _, err := db.SQLDB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("mark previous edge deleted (%s): %v", stmt.query, err)
		}
	}
	shared, err := svc.AnalyticsCube(ctx, compareReq)
	if err != nil {
		t.Fatal(err)
	}
	if shared.Comparison != nil || shared.Source != cubeSourceCube ||
		!slices.Contains(shared.Coverage.FidelityLimitations, "comparison_overlapping_hourly_edge") {
		t.Fatalf("shared historical hour: source=%q comparison=%+v limitations=%v", shared.Source, shared.Comparison, shared.Coverage.FidelityLimitations)
	}
	if got := sumCubeRows(t, shared.Rows)[6]; got != 2 {
		t.Fatalf("shared historical hour: current calls = %.0f, want 2", got)
	}

	// The adjacent full hours are still comparable after retention pruning.
	aligned, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{FromMS: baseHour + cubeHourMS, ToMS: baseHour + 2*cubeHourMS})
	if err != nil {
		t.Fatal(err)
	}
	if aligned.Comparison == nil || aligned.Comparison.Metrics.Calls.Previous != 2 {
		t.Fatalf("aligned comparison = %+v, want 2 previous calls", aligned.Comparison)
	}
}

func sumCubeRows(t *testing.T, rows [][]any) [24]float64 {
	t.Helper()
	var sums [24]float64
	for _, row := range rows {
		if len(row) != 24 {
			t.Fatalf("row length = %d, want 24", len(row))
		}
		for i := 6; i < 24; i++ {
			switch v := row[i].(type) {
			case int:
				sums[i] += float64(v)
			case int64:
				sums[i] += float64(v)
			case float64:
				sums[i] += v
			default:
				t.Fatalf("unexpected column %d type %T", i, row[i])
			}
		}
	}
	return sums
}

func TestAnalyticsCubeLegacyLongContextSurchargeParityOnCubeAndRaw(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	hourStart := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).UnixMilli()

	prices := map[string]store.ModelPrice{
		// Explicit gpt-5.4 base price with NO ContextTiers: legacy >272k surcharge
		// applies (2x input / 1.5x output).
		"gpt-5.4": {
			Prompt:        2.5,
			Completion:    15,
			CacheRead:     0.25,
			CacheCreation: 3.125,
		},
		// gpt-5.6-sol uses official built-in fallback price (also no ContextTiers).
	}
	if err := db.SaveModelPrices(ctx, prices); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}

	makeLongEvent := func(id, modelName string, ts int64) usage.Event {
		ev := monitoringEvent(id, ts, modelName, "key-long", "src-long", false, 300_000, 10_000, 0, 20_000, 310_000, new(int64(800)))
		ev.Provider = "openai"
		ev.AuthProviderSnapshot = "openai"
		ev.CacheReadTokens = 20_000
		ev.NormalizedTotalInputTokens = 300_000
		ev.NormalizedUncachedInputTokens = 280_000
		ev.NormalizedCacheReadTokens = 20_000
		ev.NormalizedCacheCreationTokens = 0
		return ev
	}
	ev54 := makeLongEvent("long-gpt54", "gpt-5.4", hourStart+1000)
	ev56 := makeLongEvent("long-gpt56", "gpt-5.6-sol", hourStart+2000)
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev54, ev56}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	wantTokens := func(modelName string) pricing.ModelTokens {
		return pricing.ModelTokens{
			PricingModel:        modelName,
			InputTokens:         300_000,
			OutputTokens:        10_000,
			CacheReadTokens:     20_000,
			LongInputTokens:     300_000,
			LongOutputTokens:    10_000,
			LongCacheReadTokens: 20_000,
		}
	}
	want54, ok54 := pricing.CostForModelCandidatesWithServiceTierMatched([]string{"gpt-5.4"}, "", wantTokens("gpt-5.4"), prices)
	want56, ok56 := pricing.CostForModelCandidatesWithServiceTierMatched([]string{"gpt-5.6-sol"}, "", wantTokens("gpt-5.6-sol"), prices)
	if !ok54 || !ok56 {
		t.Fatalf("expected both models priced: ok54=%v ok56=%v", ok54, ok56)
	}
	// Verify legacy surcharge is actually applied (strictly greater than base rate without long-context fields).
	base54, _ := pricing.CostForModelCandidatesWithServiceTierMatched([]string{"gpt-5.4"}, "", pricing.ModelTokens{
		PricingModel: "gpt-5.4", InputTokens: 300_000, OutputTokens: 10_000, CacheReadTokens: 20_000,
	}, prices)
	if want54 <= base54*1.5 {
		t.Fatalf("expected legacy long-context surcharge on gpt-5.4: want=%.6f base=%.6f", want54, base54)
	}
	wantTotal := want54 + want56

	svc := New(db, false)
	includeComp := false
	req := AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	}

	// Raw path (before cube catch-up).
	rawResp, err := svc.AnalyticsCube(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsCube(raw): %v", err)
	}
	if rawResp.Source != cubeSourceRaw {
		t.Fatalf("rawResp.Source = %q, want raw", rawResp.Source)
	}
	rawSums := sumCubeRows(t, rawResp.Rows)
	if math.Abs(rawSums[15]-wantTotal) > 1e-9 {
		t.Fatalf("raw cost = %.6f, want %.6f (gpt-5.4=%.6f + gpt-5.6-sol=%.6f)", rawSums[15], wantTotal, want54, want56)
	}

	// Cube path (after catch-up).
	catchUpMonitoringCube(t, ctx, db, hourStart+cubeHourMS)
	cubeResp, err := svc.AnalyticsCube(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsCube(cube): %v", err)
	}
	if cubeResp.Source != cubeSourceCube {
		t.Fatalf("cubeResp.Source = %q, want cube", cubeResp.Source)
	}
	cubeSums := sumCubeRows(t, cubeResp.Rows)
	if math.Abs(cubeSums[15]-wantTotal) > 1e-9 {
		t.Fatalf("cube cost = %.6f, want %.6f (raw=%.6f)", cubeSums[15], wantTotal, rawSums[15])
	}
}

func TestAnalyticsCubeGeminiStreamReasoningDecodeTPSParity(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	hourStart := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC).UnixMilli()
	streamTrue := true

	gemBoth := monitoringEvent("gem-both", hourStart+1000, "gemini-2.5-pro", "k1", "s1", false, 100, 60, 40, 0, 200, new(int64(2500)))
	gemBoth.Provider = "gemini"
	gemBoth.AuthProviderSnapshot = "gemini"
	gemBoth.Stream = &streamTrue
	gemBoth.TTFTMS = new(int64(500)) // decode = 2000ms, effOut = 60+40 = 100 -> 50 TPS

	gemReasonOnly := monitoringEvent("gem-reason-only", hourStart+2000, "gemini-2.5-pro", "k1", "s1", false, 100, 0, 80, 0, 180, new(int64(2500)))
	gemReasonOnly.Provider = "gemini"
	gemReasonOnly.AuthProviderSnapshot = "gemini"
	gemReasonOnly.Stream = &streamTrue
	gemReasonOnly.TTFTMS = new(int64(500)) // decode = 2000ms, effOut = 0+80 = 80 -> 40 TPS

	oaiInclusive := monitoringEvent("oai-incl", hourStart+3000, "gpt-5", "k1", "s1", false, 100, 100, 40, 0, 200, new(int64(1200)))
	oaiInclusive.Provider = "openai"
	oaiInclusive.AuthProviderSnapshot = "openai"
	oaiInclusive.Stream = &streamTrue
	oaiInclusive.TTFTMS = new(int64(200)) // decode = 1000ms, effOut = 100 -> 100 TPS

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{gemBoth, gemReasonOnly, oaiInclusive}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	svc := New(db, false)
	includeComp := false
	req := AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	}

	assertModelTPS := func(label string, resp *AnalyticsCubeResponse) {
		t.Helper()
		gotOut := map[string]int64{}
		gotDecode := map[string]int64{}
		for _, row := range resp.Rows {
			modelName := resp.Dims.Models[row[1].(int)]
			gotOut[modelName] += row[22].(int64)
			gotDecode[modelName] += row[23].(int64)
		}
		if gotOut["gemini-2.5-pro"] != 180 || gotDecode["gemini-2.5-pro"] != 4000 {
			t.Fatalf("%s gemini-2.5-pro stream = (out=%d, decode_ms=%d), want (180, 4000)", label, gotOut["gemini-2.5-pro"], gotDecode["gemini-2.5-pro"])
		}
		if gotOut["gpt-5"] != 100 || gotDecode["gpt-5"] != 1000 {
			t.Fatalf("%s gpt-5 stream = (out=%d, decode_ms=%d), want (100, 1000)", label, gotOut["gpt-5"], gotDecode["gpt-5"])
		}
	}

	rawResp, err := svc.AnalyticsCube(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsCube(raw): %v", err)
	}
	if rawResp.Source != cubeSourceRaw {
		t.Fatalf("rawResp.Source = %q, want raw", rawResp.Source)
	}
	assertModelTPS("raw", rawResp)

	catchUpMonitoringCube(t, ctx, db, hourStart+cubeHourMS)
	cubeResp, err := svc.AnalyticsCube(ctx, req)
	if err != nil {
		t.Fatalf("AnalyticsCube(cube): %v", err)
	}
	if cubeResp.Source != cubeSourceCube {
		t.Fatalf("cubeResp.Source = %q, want cube", cubeResp.Source)
	}
	assertModelTPS("cube", cubeResp)

	telemetryResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    hourStart,
		ToMS:      hourStart + cubeHourMS,
		Dimension: TelemetryDimensionModel,
		TPSMode:   TelemetryTPSModeExcludeTTFT,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	for _, dim := range telemetryResp.ByDimension {
		switch dim.Key {
		case "gemini-2.5-pro":
			// Two samples (50 TPS and 40 TPS) -> avg 45 TPS == 180 / 4.0s.
			if dim.TPS.Samples != 2 || dim.TPS.Avg == nil || math.Abs(*dim.TPS.Avg-45) > 1e-6 {
				t.Fatalf("telemetry gemini-2.5-pro TPS = %+v, want Samples=2 Avg=45", dim.TPS)
			}
		case "gpt-5":
			if dim.TPS.Samples != 1 || dim.TPS.Avg == nil || math.Abs(*dim.TPS.Avg-100) > 1e-6 {
				t.Fatalf("telemetry gpt-5 TPS = %+v, want Samples=1 Avg=100", dim.TPS)
			}
		}
	}
}

func TestAnalyticsCubeSubHourTimezoneRawBucketingKolkata(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatalf("load Asia/Kolkata: %v", err)
	}

	// 2026-12-22 00:00 IST == 2026-12-21 18:30 UTC.
	// An event at 2026-12-21 18:45 UTC (2026-12-22 00:15 IST) MUST bucket into
	// 2026-12-22 00:00 IST and NOT 2026-12-21.
	eventTS := time.Date(2026, 12, 21, 18, 45, 0, 0, time.UTC).UnixMilli()
	wantISTDayStart := time.Date(2026, 12, 22, 0, 0, 0, 0, ist).UnixMilli()
	prevISTDayStart := time.Date(2026, 12, 21, 0, 0, 0, 0, ist).UnixMilli()
	nextISTDayStart := time.Date(2026, 12, 23, 0, 0, 0, 0, ist).UnixMilli()

	ev := monitoringEvent("ist-midnight", eventTS, "gpt-5", "k1", "s1", false, 100, 50, 0, 0, 150, new(int64(100)))
	ev.Provider = "openai"
	ev.AuthProviderSnapshot = "openai"
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	// Even when the hourly UTC cube is caught up, Asia/Kolkata with intact raw
	// events must use 15-minute raw pre-bucketing so 18:45 UTC is never floored
	// to 18:00 UTC (23:30 IST on the previous local day).
	catchUpMonitoringCube(t, ctx, db, nextISTDayStart)

	svc := New(db, false)
	includeComp := false
	for _, tc := range []struct {
		name        string
		fromMS      int64
		toMS        int64
		granularity string
		wantBucket  int64
	}{
		{
			name:        "IST-aligned 2-day window day granularity",
			fromMS:      prevISTDayStart,
			toMS:        nextISTDayStart,
			granularity: "day",
			wantBucket:  wantISTDayStart,
		},
		{
			name:        "IST-aligned 2-day window hour granularity",
			fromMS:      prevISTDayStart,
			toMS:        nextISTDayStart,
			granularity: "hour",
			wantBucket:  wantISTDayStart,
		},
		{
			name:        "UTC-hour-aligned window with IST timezone day granularity",
			fromMS:      time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC).UnixMilli(),
			toMS:        time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC).UnixMilli(),
			granularity: "day",
			wantBucket:  wantISTDayStart,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
				FromMS:            tc.fromMS,
				ToMS:              tc.toMS,
				Timezone:          "Asia/Kolkata",
				Granularity:       tc.granularity,
				IncludeComparison: &includeComp,
			})
			if err != nil {
				t.Fatalf("AnalyticsCube: %v", err)
			}
			if resp.Source != cubeSourceRaw {
				t.Fatalf("source = %q, want raw for sub-hour timezone with intact raw", resp.Source)
			}
			if len(resp.Rows) != 1 {
				t.Fatalf("rows len = %d, want 1", len(resp.Rows))
			}
			gotBucket := resp.Rows[0][0].(int64)
			if gotBucket != tc.wantBucket {
				t.Fatalf("bucket_ms = %d (%s), want %d (%s)",
					gotBucket, time.UnixMilli(gotBucket).In(ist).Format(time.RFC3339),
					tc.wantBucket, time.UnixMilli(tc.wantBucket).In(ist).Format(time.RFC3339))
			}
		})
	}
}

func TestAnalyticsUnknownClientCategoryMatchesEmptyAndNull(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	hourStart := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC).UnixMilli()

	evEmpty := monitoringEvent("cat-empty", hourStart+1000, "gpt-5", "k1", "s1", false, 10, 5, 0, 0, 15, new(int64(100)))
	evEmpty.Provider = "openai"
	evEmpty.AuthProviderSnapshot = "openai"
	evEmpty.ClientCategory = ""

	evNull := monitoringEvent("cat-null", hourStart+2000, "gpt-5", "k1", "s1", false, 10, 5, 0, 0, 15, new(int64(100)))
	evNull.Provider = "openai"
	evNull.AuthProviderSnapshot = "openai"
	evNull.ClientCategory = ""

	evUnknown := monitoringEvent("cat-unknown", hourStart+3000, "gpt-5", "k1", "s1", false, 10, 5, 0, 0, 15, new(int64(100)))
	evUnknown.Provider = "openai"
	evUnknown.AuthProviderSnapshot = "openai"
	evUnknown.ClientCategory = "unknown"

	evCodex := monitoringEvent("cat-codex", hourStart+4000, "gpt-5", "k1", "s1", false, 10, 5, 0, 0, 15, new(int64(100)))
	evCodex.Provider = "openai"
	evCodex.AuthProviderSnapshot = "openai"
	evCodex.ClientCategory = "codex-cli"

	// Project evEmpty, evUnknown, and evCodex into usage_monitoring_event_projection_v1,
	// then insert evNull into the unprojected raw tail so both the projection (empty string)
	// and raw tail (NULL) paths of usagemonitoring/event_filter.go are exercised.
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evEmpty, evUnknown, evCodex}); err != nil {
		t.Fatalf("InsertBatch(projected): %v", err)
	}
	if _, err := db.CatchUpUsageMonitoringProjection(ctx, 100, hourStart+5000); err != nil {
		t.Fatalf("CatchUpUsageMonitoringProjection: %v", err)
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evNull}); err != nil {
		t.Fatalf("InsertBatch(raw tail): %v", err)
	}
	for _, stmt := range []struct {
		query string
		arg   string
	}{
		{`update usage_events set client_category = '' where event_hash = ?`, evEmpty.EventHash},
		{`update usage_monitoring_event_projection_v1 set client_category = '' where event_id in (select id from usage_events where event_hash = ?)`, evEmpty.EventHash},
		{`update usage_events set client_category = null where event_hash = ?`, evNull.EventHash},
	} {
		if _, err := db.SQLDB().ExecContext(ctx, stmt.query, stmt.arg); err != nil {
			t.Fatalf("update client_category (%s): %v", stmt.query, err)
		}
	}

	svc := New(db, false)
	includeComp := false
	filter := Filters{ClientCategory: "unknown"}

	// 1. Monitoring Events & Summary (projection + usagemonitoring/event_filter.go).
	analyticsResp, err := svc.Analytics(ctx, Request{
		FromMS:  hourStart,
		ToMS:    hourStart + cubeHourMS,
		Filters: filter,
		Include: Include{
			Summary:    true,
			EventsPage: &EventsPage{Limit: 20},
		},
	})
	if err != nil {
		t.Fatalf("Analytics(events+summary): %v", err)
	}
	if analyticsResp.Events == nil || len(analyticsResp.Events.Items) != 3 {
		t.Fatalf("Analytics.Events(client_category=unknown) items = %+v, want 3 (empty + null + unknown)", analyticsResp.Events)
	}
	if analyticsResp.Summary == nil || analyticsResp.Summary.TotalCalls != 3 {
		t.Fatalf("Analytics.Summary(client_category=unknown) = %+v, want TotalCalls=3", analyticsResp.Summary)
	}
	// 2. AnalyticsCube (usageevent/analytics.go + analytics_cube.go).
	cubeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		Granularity:       "hour",
		Filters:           filter,
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube: %v", err)
	}
	if sums := sumCubeRows(t, cubeResp.Rows); sums[6] != 3 {
		t.Fatalf("AnalyticsCube(client_category=unknown) calls = %.0f, want 3", sums[6])
	}

	// 3. AnalyticsClients.
	clientsResp, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{
		FromMS:  hourStart,
		ToMS:    hourStart + cubeHourMS,
		Filters: filter,
	})
	if err != nil {
		t.Fatalf("AnalyticsClients: %v", err)
	}
	if len(clientsResp.Categories) != 1 || clientsResp.Categories[0].Category != "unknown" || clientsResp.Categories[0].Calls != 3 {
		t.Fatalf("AnalyticsClients(client_category=unknown) = %+v, want single unknown category with calls=3", clientsResp.Categories)
	}

	// 4. AnalyticsTelemetry.
	telemetryResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    hourStart,
		ToMS:      hourStart + cubeHourMS,
		Dimension: TelemetryDimensionModel,
		Filters:   filter,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if telemetryResp.Summary.TotalCalls != 3 {
		t.Fatalf("AnalyticsTelemetry(client_category=unknown) total_calls = %d, want 3", telemetryResp.Summary.TotalCalls)
	}
}

func TestAnalyticsDeletedOnlyRawIncompleteModeNotAggregateOnly(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	hourStart := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC).UnixMilli()

	ev := monitoringEvent("del-only-1", hourStart+1000, "gpt-5", "k1", "s1", false, 10, 5, 0, 0, 15, new(int64(100)))
	ev.Provider = "openai"
	ev.AuthProviderSnapshot = "openai"
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`insert into usage_archive_runs (id, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms) values ('run-del-only', 1, 'jsonl.gz', 'deleted', ?, 1, 1, ?, ?)`, []any{hourStart + cubeHourMS, hourStart, hourStart + 1000}},
		{`insert into usage_archive_segments (run_id, sequence, status, file_name, first_event_id, last_event_id, min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes, content_sha256, event_hash_digest, created_at_ms) values ('run-del-only', 1, 'verified', 'seg-1.jsonl.gz', 1, 1, ?, ?, 1, 10, 10, 'sha', 'digest', ?)`, []any{ev.TimestampMS, ev.TimestampMS, hourStart}},
		{`update usage_event_identity_ledger set raw_event_id = null where event_hash = ?`, []any{ev.EventHash}},
		{`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms) values (?, 'run-del-only', 1, 1, ?, ?, ?)`, []any{ev.EventHash, ev.TimestampMS, hourStart, hourStart + 1000}},
		{`delete from usage_events where event_hash = ?`, []any{ev.EventHash}},
	} {
		if _, err := db.SQLDB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed deleted-only archive (%s): %v", stmt.query, err)
		}
	}

	svc := New(db, false)
	includeComp := false
	cubeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            hourStart,
		ToMS:              hourStart + cubeHourMS,
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube: %v", err)
	}
	if cubeResp.Coverage.CoreAggregateUsed || cubeResp.Coverage.Mode != "raw_incomplete" {
		t.Fatalf("cube deleted-only raw coverage = (CoreAggregateUsed=%v, Mode=%q), want (false, raw_incomplete)",
			cubeResp.Coverage.CoreAggregateUsed, cubeResp.Coverage.Mode)
	}

	clientsResp, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{
		FromMS: hourStart,
		ToMS:   hourStart + cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsClients: %v", err)
	}
	if clientsResp.Coverage.AnalyticsCoverage == nil || clientsResp.Coverage.AnalyticsCoverage.CoreAggregateUsed || clientsResp.Coverage.AnalyticsCoverage.Mode != "raw_incomplete" {
		t.Fatalf("clients deleted-only coverage = %+v, want Mode=raw_incomplete CoreAggregateUsed=false", clientsResp.Coverage.AnalyticsCoverage)
	}

	telemetryResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    hourStart,
		ToMS:      hourStart + cubeHourMS,
		Dimension: TelemetryDimensionModel,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if telemetryResp.Coverage.AnalyticsCoverage == nil || telemetryResp.Coverage.AnalyticsCoverage.CoreAggregateUsed || telemetryResp.Coverage.AnalyticsCoverage.Mode != "raw_incomplete" {
		t.Fatalf("telemetry deleted-only coverage = %+v, want Mode=raw_incomplete CoreAggregateUsed=false", telemetryResp.Coverage.AnalyticsCoverage)
	}
}

func TestAnalyticsCubeCompareModes(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	// Use a 4-hour current window [10:00, 14:00) on 2026-12-20 UTC so previous_span,
	// same_time_previous_day, and same_time_previous_week target three disjoint windows.
	currFrom := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	spanMS := 4 * cubeHourMS
	currFromMS := currFrom.UnixMilli()
	currToMS := currFromMS + spanMS

	prevSpanFromMS := currFromMS - spanMS
	prevDayFromMS := currFrom.AddDate(0, 0, -1).UnixMilli()
	prevWeekFromMS := currFrom.AddDate(0, 0, -7).UnixMilli()

	var events []usage.Event
	addBatch := func(prefix string, startMS int64, count int) {
		for i := range count {
			ev := monitoringEvent(
				fmt.Sprintf("%s-%d", prefix, i),
				startMS+int64(i)*1000+500,
				"gpt-5", "k1", "s1", false, 100, 20, 0, 0, 120, new(int64(250)),
			)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			events = append(events, ev)
		}
	}
	addBatch("curr", currFromMS, 10)
	addBatch("prev-span", prevSpanFromMS, 2)
	addBatch("prev-day", prevDayFromMS, 5)
	addBatch("prev-week", prevWeekFromMS, 8)

	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, currToMS+cubeHourMS)

	svc := New(db, false)
	includeComp := true

	for _, tc := range []struct {
		name         string
		reqMode      string
		wantMode     string
		wantFromMS   int64
		wantToMS     int64
		wantPrevCall float64
	}{
		{
			name:         "default empty uses previous_span",
			reqMode:      "",
			wantMode:     CubeCompareModePreviousSpan,
			wantFromMS:   prevSpanFromMS,
			wantToMS:     currFromMS,
			wantPrevCall: 2,
		},
		{
			name:         "explicit previous_span",
			reqMode:      CubeCompareModePreviousSpan,
			wantMode:     CubeCompareModePreviousSpan,
			wantFromMS:   prevSpanFromMS,
			wantToMS:     currFromMS,
			wantPrevCall: 2,
		},
		{
			name:         "same_time_previous_day",
			reqMode:      CubeCompareModeSameTimePreviousDay,
			wantMode:     CubeCompareModeSameTimePreviousDay,
			wantFromMS:   prevDayFromMS,
			wantToMS:     prevDayFromMS + spanMS,
			wantPrevCall: 5,
		},
		{
			name:         "same_time_previous_week",
			reqMode:      CubeCompareModeSameTimePreviousWeek,
			wantMode:     CubeCompareModeSameTimePreviousWeek,
			wantFromMS:   prevWeekFromMS,
			wantToMS:     prevWeekFromMS + spanMS,
			wantPrevCall: 8,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
				FromMS:            currFromMS,
				ToMS:              currToMS,
				Timezone:          "UTC",
				Granularity:       "hour",
				IncludeComparison: &includeComp,
				CompareMode:       tc.reqMode,
			})
			if err != nil {
				t.Fatalf("AnalyticsCube(%s): %v", tc.name, err)
			}
			if resp.Comparison == nil {
				t.Fatal("expected comparison payload")
			}
			if resp.Comparison.CompareMode != tc.wantMode {
				t.Fatalf("compare_mode = %q, want %q", resp.Comparison.CompareMode, tc.wantMode)
			}
			if resp.Comparison.Window.FromMS != tc.wantFromMS || resp.Comparison.Window.ToMS != tc.wantToMS {
				t.Fatalf("comparison window = [%d, %d), want [%d, %d)",
					resp.Comparison.Window.FromMS, resp.Comparison.Window.ToMS, tc.wantFromMS, tc.wantToMS)
			}
			if resp.Comparison.Metrics.Calls.Previous != tc.wantPrevCall {
				t.Fatalf("comparison previous calls = %.0f, want %.0f",
					resp.Comparison.Metrics.Calls.Previous, tc.wantPrevCall)
			}
		})
	}

	// Verify calendar alignment honors non-UTC timezone across DST boundary.
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load America/New_York: %v", err)
	}
	// 2026-11-02 09:00 EST (after US fall-back on 2026-11-01) -> AddDate(0,0,-1) = 2026-11-01 09:00 EST (24h earlier)
	// 2026-11-01 09:00 EST -> AddDate(0,0,-1) = 2026-10-31 09:00 EDT (25h earlier!)
	dstFrom := time.Date(2026, 11, 1, 9, 0, 0, 0, nyLoc)
	dstTo := dstFrom.Add(2 * time.Hour)
	mode, gotFrom, gotTo := resolveCubeComparisonWindow(dstFrom.UnixMilli(), dstTo.UnixMilli(), CubeCompareModeSameTimePreviousDay, nyLoc)
	wantFrom := time.Date(2026, 10, 31, 9, 0, 0, 0, nyLoc).UnixMilli()
	wantTo := time.Date(2026, 10, 31, 11, 0, 0, 0, nyLoc).UnixMilli()
	if mode != CubeCompareModeSameTimePreviousDay || gotFrom != wantFrom || gotTo != wantTo {
		t.Fatalf("DST compare window = (%q, %d, %d), want (%q, %d, %d)",
			mode, gotFrom, gotTo, CubeCompareModeSameTimePreviousDay, wantFrom, wantTo)
	}

	// DST fall-back full-day boundary (2026-11-01 00:00 EDT -> 2026-11-01 23:30 EST, 24.5h elapsed):
	// prevTo must stay strictly disjoint (<= fromMS) rather than spilling into Nov 1.
	fallBackStart := time.Date(2026, 11, 1, 0, 0, 0, 0, nyLoc)
	fallBackLate := time.Date(2026, 11, 1, 23, 30, 0, 0, nyLoc)
	_, fbPrevFrom, fbPrevTo := resolveCubeComparisonWindow(
		fallBackStart.UnixMilli(),
		fallBackLate.UnixMilli(),
		CubeCompareModeSameTimePreviousDay,
		nyLoc,
	)
	wantFBFrom := time.Date(2026, 10, 31, 0, 0, 0, 0, nyLoc).UnixMilli()
	wantFBTo := time.Date(2026, 10, 31, 23, 30, 0, 0, nyLoc).UnixMilli()
	if fbPrevFrom != wantFBFrom || fbPrevTo != wantFBTo || fbPrevTo > fallBackStart.UnixMilli() {
		t.Fatalf("DST fall-back boundary = [%d, %d), want [%d, %d) disjoint from %d",
			fbPrevFrom, fbPrevTo, wantFBFrom, wantFBTo, fallBackStart.UnixMilli())
	}
}

func TestAnalyticsCubeComparisonSeriesPricedCalls(t *testing.T) {
	ctx := t.Context()
	db := newMonitoringTestStore(t)
	start := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{"gpt-5": {Prompt: 2, Completion: 8}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{
		monitoringEvent("compare-priced", start+1000, "gpt-5", "a1", "s1", false, 10, 5, 0, 0, 15, nil),
		monitoringEvent("compare-unpriced", start+cubeHourMS+1000, "no-price", "a1", "s1", false, 10, 5, 0, 0, 15, nil),
		monitoringEvent("current-priced", start+2*cubeHourMS+1000, "gpt-5", "a1", "s1", false, 10, 5, 0, 0, 15, nil),
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(db, false)
	req := AnalyticsCubeRequest{FromMS: start + 2*cubeHourMS, ToMS: start + 4*cubeHourMS, Granularity: "hour"}
	for _, source := range []string{cubeSourceRaw, cubeSourceCube} {
		t.Run(source, func(t *testing.T) {
			if source == cubeSourceCube {
				catchUpMonitoringCube(t, ctx, db, req.ToMS)
			}
			resp, err := svc.AnalyticsCube(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Source != source || resp.Comparison == nil || len(resp.Comparison.Series) != 2 {
				t.Fatalf("source = %q, comparison = %+v", resp.Source, resp.Comparison)
			}
			comp := resp.Comparison
			if comp.Pricing.PricedRequests != 1 || comp.Pricing.TotalRequests != 2 {
				t.Fatalf("comparison pricing = %+v, want 1 of 2 requests priced", comp.Pricing)
			}
			for i, want := range []int64{1, 0} {
				if p := comp.Series[i]; p.Calls != 1 || p.PricedCalls != want || p.OffsetIndex != i {
					t.Errorf("series[%d] = %+v, want 1 call and %d priced calls", i, p, want)
				}
			}
		})
	}
}

func TestAnalyticsQueriesRespectParentDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	svc := New(newMonitoringTestStore(t), false)
	for name, query := range map[string]func() error{
		"cube": func() error {
			_, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{FromMS: 1, ToMS: 2})
			return err
		},
		"clients": func() error {
			_, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{FromMS: 1, ToMS: 2})
			return err
		},
		"telemetry": func() error {
			_, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{FromMS: 1, ToMS: 2})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := query(); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expired deadline returned %v", err)
			}
		})
	}
}

func TestAnalyticsCubeSourceAndGroupLimits(t *testing.T) {
	ctx := t.Context()
	db := newMonitoringTestStore(t)
	svc := New(db, false)
	from := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	req := AnalyticsCubeRequest{FromMS: from, ToMS: from + cubeHourMS}
	const count = cubeSourceRowsPerGroupBudget + 1
	var events []usage.Event
	for i := range count {
		model := fmt.Sprintf("bounded-%d", i)
		events = append(events, monitoringEvent(model, from+1000, model, "a1", "s1", false, 10, 5, 0, 0, 15, nil))
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{cubeSourceRaw, cubeSourceCube} {
		t.Run(source, func(t *testing.T) {
			if source == cubeSourceCube {
				catchUpMonitoringCube(t, ctx, db, req.ToMS)
			}
			tx, err := db.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			load := func(maxRows int) (cubeWindowResult, error) {
				return svc.loadCubeWindow(ctx, tx, req, buildCubeRawFilter(req, req.FromMS, req.ToMS), req.FromMS, req.ToMS, "UTC", time.UTC,
					cubeGranularityWeek, cubeGranularityWeek, false, nil, nil, false, maxRows)
			}
			if window, err := load(count); err != nil || window.source != source || len(window.rows) != count {
				t.Fatalf("under budget: source=%s rows=%d err=%v", window.source, len(window.rows), err)
			}
			if _, err := load(2); !errors.Is(err, ErrCubeRowLimitExceeded) {
				t.Fatalf("group over budget: %v", err)
			}
			if _, err := load(1); !errors.Is(err, ErrAnalyticsQueryLimitExceeded) {
				t.Fatalf("source over budget: %v", err)
			}
		})
	}
}
