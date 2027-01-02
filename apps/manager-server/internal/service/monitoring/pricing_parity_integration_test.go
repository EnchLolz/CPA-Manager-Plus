package monitoring_test

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	sqliteidentityusage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	domainidentity "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	portidentityusage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/dashboard"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func openParityStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "pricing-parity.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func catchUpCube(t *testing.T, ctx context.Context, st *store.Store, nowMS int64) {
	t.Helper()
	for {
		res, err := st.UsageCube.CatchUp(ctx, 100, nowMS)
		if err != nil {
			t.Fatalf("UsageCube.CatchUp: %v", err)
		}
		if !res.Pending {
			break
		}
	}
	for {
		res, err := st.UsageAggregates.CatchUp(ctx, 100, nowMS)
		if err != nil {
			t.Fatalf("UsageAggregates.CatchUp: %v", err)
		}
		if !res.Pending {
			break
		}
	}
	for {
		res, err := st.UsagePricing.CatchUp(ctx, 100, nowMS)
		if err != nil {
			t.Fatalf("UsagePricing.CatchUp: %v", err)
		}
		if !res.Pending {
			break
		}
	}
}

func sumCubeCostAndPricedCalls(t *testing.T, resp *monitoring.AnalyticsCubeResponse) (float64, int64) {
	t.Helper()
	costIdx := -1
	pricedIdx := -1
	for i, col := range resp.Columns {
		switch col {
		case "cost_usd":
			costIdx = i
		case "priced_calls":
			pricedIdx = i
		}
	}
	if costIdx < 0 || pricedIdx < 0 {
		t.Fatalf("missing cost_usd/priced_calls columns in %v", resp.Columns)
	}
	var totalCost float64
	var totalPriced int64
	for _, row := range resp.Rows {
		if v, ok := row[costIdx].(float64); ok {
			totalCost += v
		}
		switch v := row[pricedIdx].(type) {
		case int64:
			totalPriced += v
		case int:
			totalPriced += int64(v)
		case float64:
			totalPriced += int64(v)
		}
	}
	return totalCost, totalPriced
}

func TestPricingParityAcrossMonitoringCubeAndDashboard(t *testing.T) {
	ctx := context.Background()
	st := openParityStore(t)

	dayStart := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	baseMS := dayStart + 10*time.Hour.Milliseconds()
	nowMS := baseMS + time.Hour.Milliseconds()

	prices := map[string]store.ModelPrice{
		// A & E: prompt=10 configured, bare cache=0, cacheRead unconfigured -> 10% prompt fallback ($1/1M)
		"custom-fallback": {
			Prompt:                  10,
			Completion:              0,
			Cache:                   0,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    false,
			CacheReadConfigured:     false,
			CacheCreationConfigured: false,
		},
		// B: explicit zero cacheRead -> $0, no fallback
		"custom-explicit-zero": {
			Prompt:                  10,
			Completion:              0,
			Cache:                   0,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    false,
			CacheReadConfigured:     true,
			CacheCreationConfigured: false,
		},
		// C: dedicated cacheRead missing, legacy cache=0.4 -> $0.40/1M
		"custom-legacy-cache": {
			Prompt:                  10,
			Completion:              0,
			Cache:                   0.4,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    false,
			CacheReadConfigured:     false,
			CacheCreationConfigured: false,
		},
		// D: dedicated cacheRead=2 overrides legacy cache=0.4 -> $2.00/1M
		"custom-dedicated": {
			Prompt:                  10,
			Completion:              0,
			Cache:                   0.4,
			CacheRead:               2,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    false,
			CacheReadConfigured:     true,
			CacheCreationConfigured: false,
		},
		// G: missing cacheCreation rate with 0 cacheCreation tokens -> complete ($10.00)
		"custom-unused-create": {
			Prompt:                  10,
			Completion:              20,
			Cache:                   0,
			CacheRead:               0,
			CacheCreation:           0,
			PromptConfigured:        true,
			CompletionConfigured:    true,
			CacheReadConfigured:     false,
			CacheCreationConfigured: false,
		},
	}
	if err := st.SaveModelPrices(ctx, prices); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}

	rawEvents := []string{
		// A: 1M cache_read -> $1.00
		`{"timestamp":"2026-12-20T10:01:00Z","api_key":"sk-parity-key","model":"custom-fallback","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		// B: 1M cache_read with explicit zero cacheRead -> $0.00
		`{"timestamp":"2026-12-20T10:02:00Z","api_key":"sk-parity-key","model":"custom-explicit-zero","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		// C: 1M cache_read using legacy cache=0.4 -> $0.40
		`{"timestamp":"2026-12-20T10:03:00Z","api_key":"sk-parity-key","model":"custom-legacy-cache","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		// D: 1M cache_read using dedicated cacheRead=2 -> $2.00
		`{"timestamp":"2026-12-20T10:04:00Z","api_key":"sk-parity-key","model":"custom-dedicated","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		// E: 500k uncached prompt + 500k cache_read -> $5.50
		`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-parity-key","model":"custom-fallback","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":500000,"total_tokens":1000000}}`,
		// G: 500k input + 250k output, 0 cache_creation -> $10.00
		`{"timestamp":"2026-12-20T10:06:00Z","api_key":"sk-parity-key","model":"custom-unused-create","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":500000,"output_tokens":250000,"total_tokens":750000}}`,
	}
	events := make([]usage.Event, 0, len(rawEvents))
	for i, raw := range rawEvents {
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw[%d]: %v", i, err)
		}
		events = append(events, ev)
	}
	if _, err := st.InsertEvents(ctx, events); err != nil {
		t.Fatalf("InsertEvents: %v", err)
	}
	catchUpCube(t, ctx, st, nowMS)

	const wantTotalCost = 18.9 // 1.0 + 0.0 + 0.4 + 2.0 + 5.5 + 10.0

	monSvc := monitoring.New(st, true)
	analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
		FromMS: dayStart,
		ToMS:   nowMS,
		NowMS:  nowMS,
		Include: monitoring.Include{
			Summary:      true,
			ModelStats:   true,
			AccountStats: true,
			APIKeyStats:  true,
		},
	})
	if err != nil {
		t.Fatalf("monitoring.Analytics: %v", err)
	}
	if math.Abs(analyticsResp.Summary.TotalCost-wantTotalCost) > 1e-9 {
		t.Fatalf("monitoring.Summary.TotalCost = %.6f, want %.6f", analyticsResp.Summary.TotalCost, wantTotalCost)
	}
	if len(analyticsResp.AccountStats) != 1 || math.Abs(analyticsResp.AccountStats[0].Cost-wantTotalCost) > 1e-9 {
		t.Fatalf("monitoring.AccountStats = %+v, want single account cost %.6f", analyticsResp.AccountStats, wantTotalCost)
	}
	if len(analyticsResp.APIKeyStats) != 1 || math.Abs(analyticsResp.APIKeyStats[0].Cost-wantTotalCost) > 1e-9 {
		t.Fatalf("monitoring.APIKeyStats = %+v, want single api key cost %.6f", analyticsResp.APIKeyStats, wantTotalCost)
	}

	// Verify sum of per-event pricing evaluations matches Monitoring Summary exactly.
	reloadedPrices, err := st.LoadModelPrices(ctx)
	if err != nil {
		t.Fatalf("LoadModelPrices: %v", err)
	}
	var perEventSum float64
	for _, ev := range events {
		eval := pricing.EvaluateCostForModelCandidatesWithServiceTier(
			[]string{ev.ResolvedModel, ev.Model},
			ev.ServiceTier,
			pricing.ModelTokens{
				InputTokens:         ev.NormalizedTotalInputTokens,
				OutputTokens:        ev.OutputTokens,
				ReasoningTokens:     ev.ReasoningTokens,
				CachedTokens:        ev.CachedTokens,
				CacheReadTokens:     ev.NormalizedCacheReadTokens,
				CacheCreationTokens: ev.NormalizedCacheCreationTokens,
			},
			reloadedPrices,
		)
		if !eval.Complete {
			t.Fatalf("event model=%s unexpectedly incomplete: %+v", ev.Model, eval)
		}
		perEventSum += eval.Cost
	}
	if math.Abs(perEventSum-wantTotalCost) > 1e-9 {
		t.Fatalf("perEventSum = %.6f, want %.6f", perEventSum, wantTotalCost)
	}

	// Usage Analytics Cube must match Monitoring Summary and report full pricing coverage.
	cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
		FromMS:      dayStart,
		ToMS:        nowMS,
		Granularity: "day",
	})
	if err != nil {
		t.Fatalf("monitoring.AnalyticsCube: %v", err)
	}
	if cubeResp.Pricing.PricingUnavailable {
		t.Fatalf("cube pricing unexpectedly unavailable: %+v", cubeResp.Pricing)
	}
	if cubeResp.Pricing.PricedRequests != int64(len(events)) {
		t.Fatalf("cube PricedRequests = %d, want %d", cubeResp.Pricing.PricedRequests, len(events))
	}
	cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)
	if cubePriced != int64(len(events)) || math.Abs(cubeCost-wantTotalCost) > 1e-9 {
		t.Fatalf("cube cost=%.6f priced=%d, want %.6f / %d", cubeCost, cubePriced, wantTotalCost, len(events))
	}

	// Dashboard Summary must match Monitoring Summary for the same day window.
	dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
		TodayStartMS: dayStart,
		NowMS:        nowMS,
	})
	if err != nil {
		t.Fatalf("dashboard.Summary: %v", err)
	}
	if math.Abs(dashResp.Today.TotalCost-wantTotalCost) > 1e-9 {
		t.Fatalf("dashboard.Today.TotalCost = %.6f, want %.6f", dashResp.Today.TotalCost, wantTotalCost)
	}
}

func TestCubePreservesPartialSubtotalAndDistinguishesUnpricedVsPartialCoverage(t *testing.T) {
	ctx := context.Background()
	dayStart := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	nowMS := dayStart + 12*time.Hour.Milliseconds()

	t.Run("pure bare-zero card is unpriced with no_matching_model_prices", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"bare-zero-card": {Prompt: 0, Completion: 0, Cache: 0},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		ev, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-12-20T10:01:00Z","api_key":"sk-unpriced","model":"bare-zero-card","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`))
		if err != nil {
			t.Fatalf("NormalizeRaw: %v", err)
		}
		if _, err := st.InsertEvents(ctx, []usage.Event{ev}); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, nowMS)

		cubeResp, err := monitoring.New(st, true).AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, _ := sumCubeCostAndPricedCalls(t, cubeResp)
		if !cubeResp.Pricing.PricingUnavailable || cubeResp.Pricing.PricedRequests != 0 || cubeResp.Pricing.DegradedReason != "no_matching_model_prices" || cubeCost != 0 {
			t.Fatalf("bare-zero cube pricing=%+v cost=%.6f, want unavailable/0/no_matching_model_prices/0", cubeResp.Pricing, cubeCost)
		}
	})

	t.Run("partial card is excluded from complete aggregate totals consistently across Monitoring, Dashboard, Cube, and Wrapped without inflating cost per priced call", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"partial-card": {
				Prompt:               0,
				Completion:           20,
				Cache:                0,
				PromptConfigured:     false,
				CompletionConfigured: true,
			},
			"complete-fallback": {
				Prompt:              10,
				PromptConfigured:    true,
				CacheReadConfigured: false,
			},
			"cache-only-no-prompt": {
				Prompt:              0,
				PromptConfigured:    false,
				CacheRead:           1,
				CacheReadConfigured: true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			// Partial card: 1M unpriced input + 500k output @ $20/M (incomplete -> excluded from complete aggregate totals)
			`{"timestamp":"2026-12-20T10:02:00Z","api_key":"sk-partial","model":"partial-card","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":500000,"total_tokens":1500000}}`,
			// Complete fallback card: 1M cache_read @ 10% of $10 = $1
			`{"timestamp":"2026-12-20T10:03:00Z","api_key":"sk-partial","model":"complete-fallback","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, nowMS)

		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePricedCalls := sumCubeCostAndPricedCalls(t, cubeResp)

		const wantCompleteTotal = 1.0 // only the completely priced call ($1); partial call must not inflate unit cost ($1/1 = $1/call, not $11/1)
		if math.Abs(analyticsResp.Summary.TotalCost-wantCompleteTotal) > 1e-9 ||
			math.Abs(dashResp.Today.TotalCost-wantCompleteTotal) > 1e-9 ||
			math.Abs(cubeCost-wantCompleteTotal) > 1e-9 {
			t.Fatalf("complete aggregate mismatch: monitoring=%.6f dashboard=%.6f cube=%.6f, want %.6f",
				analyticsResp.Summary.TotalCost, dashResp.Today.TotalCost, cubeCost, wantCompleteTotal)
		}
		if cubePricedCalls != 1 || cubeResp.Pricing.PricedRequests != 1 || cubeResp.Pricing.TotalRequests != 2 || cubeResp.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("cube pricing = %+v (row pricedCalls=%d), want 1/2 partial_model_prices", cubeResp.Pricing, cubePricedCalls)
		}
		if math.Abs(cubeCost/float64(cubePricedCalls)-1.0) > 1e-9 {
			t.Fatalf("cube cost per priced call = %.6f, want 1.0", cubeCost/float64(cubePricedCalls))
		}

		// All-partial filtered slice: cost=0, unavailable=true, DegradedReason=partial_model_prices.
		partialOnlyCube, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
			Filters:     monitoring.Filters{Models: []string{"partial-card"}},
		})
		if err != nil {
			t.Fatalf("partial-only AnalyticsCube: %v", err)
		}
		partialCost, partialPriced := sumCubeCostAndPricedCalls(t, partialOnlyCube)
		if partialCost != 0 || partialPriced != 0 || !partialOnlyCube.Pricing.PricingUnavailable || partialOnlyCube.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("partial-only cube cost=%.6f priced=%d pricing=%+v, want 0 / 0 / unavailable / partial_model_prices", partialCost, partialPriced, partialOnlyCube.Pricing)
		}

		// Wrapped: cache-only card ($1 complete actual, missing prompt counterfactual) must leave EstimatedCacheSavingUSD nil rather than fake $0.
		stWrapped := openParityStore(t)
		if err := stWrapped.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"cache-only-no-prompt": {
				Prompt:              0,
				PromptConfigured:    false,
				CacheRead:           1,
				CacheReadConfigured: true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices wrapped: %v", err)
		}
		evCacheOnly, err := usage.NormalizeRaw([]byte(`{"timestamp":"2026-12-20T10:04:00Z","api_key":"sk-cache-only","model":"cache-only-no-prompt","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`))
		if err != nil {
			t.Fatalf("NormalizeRaw wrapped: %v", err)
		}
		if _, err := stWrapped.InsertEvents(ctx, []usage.Event{evCacheOnly}); err != nil {
			t.Fatalf("InsertEvents wrapped: %v", err)
		}
		catchUpCube(t, ctx, stWrapped, nowMS)
		wrappedResp, err := monitoring.New(stWrapped, true).AnalyticsWrappedSummary(ctx, monitoring.WrappedRequest{
			Year: 2026,
		})
		if err != nil {
			t.Fatalf("AnalyticsWrappedSummary: %v", err)
		}
		if wrappedResp.Totals.EstimatedCostUSD == nil || math.Abs(*wrappedResp.Totals.EstimatedCostUSD-1.0) > 1e-9 {
			t.Fatalf("wrapped EstimatedCostUSD = %v, want 1.0", wrappedResp.Totals.EstimatedCostUSD)
		}
		if wrappedResp.Totals.EstimatedCacheNetSavingUSD != nil {
			t.Fatalf("wrapped EstimatedCacheNetSavingUSD = %v, want nil when uncached counterfactual prompt rate is missing", *wrappedResp.Totals.EstimatedCacheNetSavingUSD)
		}

		// AccountWindowUsage on the mixed two-model window must agree with Monitoring/Dashboard/Cube ($1 complete, partial=true, NOT $11).
		winResp, err := monSvc.AccountWindowUsage(ctx, monitoring.AccountWindowUsageRequest{
			Windows: []monitoring.AccountWindowUsageTarget{
				{
					RequestKey:       "win-1",
					RowKey:           "row-1",
					ProviderWindowID: "pw-1",
					Period:           "current",
					FromMS:           dayStart,
					ToMS:             nowMS,
					AuthProviderSnapshot: "openai",
					AuthIndex:            "auth-1",
					Source:               "acct-1",
				},
			},
		})
		if err != nil {
			t.Fatalf("AccountWindowUsage: %v", err)
		}
		if len(winResp.Items) != 1 || !winResp.Items[0].Matched {
			t.Fatalf("AccountWindowUsage items = %+v, want 1 matched item", winResp.Items)
		}
		if math.Abs(winResp.Items[0].TotalCost-wantCompleteTotal) > 1e-9 || !winResp.Items[0].PricingPartial || winResp.Items[0].PricingUnavailable {
			t.Fatalf("AccountWindowUsage item = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", winResp.Items[0])
		}
	})

	t.Run("same-model cross-hour complete+partial reconciles across Cube, Monitoring, and Dashboard (raw and rolled-up)", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"split-hour-model": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           20,
				CompletionConfigured: true,
				CacheRead:            1,
				CacheReadConfigured:  true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			// 10:00: fully cached 1M -> $1 complete
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-cross","model":"split-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
			// 11:00: 1M uncached input + 500k output -> partial ($10 known output, prompt missing)
			`{"timestamp":"2026-12-20T11:05:00Z","api_key":"sk-cross","model":"split-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":500000,"total_tokens":1500000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}

		// Verify raw fallback (before rollup catch-up) preserves the 10:00 $1 complete call.
		monRaw := monitoring.New(st, false)
		rawAnalytics, err := monRaw.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true, ModelStats: true},
		})
		if err != nil {
			t.Fatalf("raw monitoring.Analytics: %v", err)
		}
		rawDash, err := dashboard.New(st, false).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("raw dashboard.Summary: %v", err)
		}
		if math.Abs(rawAnalytics.Summary.TotalCost-1.0) > 1e-9 ||
			math.Abs(rawAnalytics.Summary.AverageCostPerCall-1.0) > 1e-9 ||
			!rawAnalytics.Summary.PricingPartial || rawAnalytics.Summary.PricingUnavailable {
			t.Fatalf("raw monitoring summary = %+v, want TotalCost=1.0 AverageCostPerCall=1.0 PricingPartial=true PricingUnavailable=false", rawAnalytics.Summary)
		}
		if math.Abs(rawDash.Today.TotalCost-1.0) > 1e-9 ||
			!rawDash.Today.PricingPartial || rawDash.Today.PricingUnavailable {
			t.Fatalf("raw dashboard today = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", rawDash.Today)
		}

		// Verify rolled-up path reconciles Cube, Monitoring, and Dashboard identically to $1.00 (1/2 priced).
		catchUpCube(t, ctx, st, nowMS)
		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true, ModelStats: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)

		if math.Abs(cubeCost-1.0) > 1e-9 || cubePriced != 1 || cubeResp.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("cube cross-hour = cost=%.6f priced=%d pricing=%+v, want 1.0 / 1 / partial_model_prices", cubeCost, cubePriced, cubeResp.Pricing)
		}
		if math.Abs(analyticsResp.Summary.TotalCost-1.0) > 1e-9 ||
			math.Abs(analyticsResp.Summary.AverageCostPerCall-1.0) > 1e-9 ||
			!analyticsResp.Summary.PricingPartial || analyticsResp.Summary.PricingUnavailable {
			t.Fatalf("rolled-up monitoring summary = %+v, want TotalCost=1.0 AverageCostPerCall=1.0 PricingPartial=true PricingUnavailable=false", analyticsResp.Summary)
		}
		if math.Abs(dashResp.Today.TotalCost-1.0) > 1e-9 ||
			!dashResp.Today.PricingPartial || dashResp.Today.PricingUnavailable {
			t.Fatalf("rolled-up dashboard today = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", dashResp.Today)
		}
	})

	t.Run("same-model genuinely merged same-hour rollup bucket conservatively reports partial unavailable across Cube, Monitoring, and Dashboard", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"same-hour-model": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           20,
				CompletionConfigured: true,
				CacheRead:            1,
				CacheReadConfigured:  true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			// Both events fall in the exact same 10:00Z hourly rollup bucket.
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-same","model":"same-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
			`{"timestamp":"2026-12-20T10:15:00Z","api_key":"sk-same","model":"same-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":500000,"total_tokens":1500000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, nowMS)

		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)

		// Inside one persisted hourly bucket, component totals cannot separate which call consumed the unpriced component.
		// All three projections conservatively withhold the partial bucket cost while preserving 100% of calls and tokens.
		if cubeCost != 0 || cubePriced != 0 || cubeResp.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("cube same-hour = cost=%.6f priced=%d pricing=%+v, want 0 / 0 / partial_model_prices", cubeCost, cubePriced, cubeResp.Pricing)
		}
		if analyticsResp.Summary.TotalCalls != 2 || analyticsResp.Summary.TotalTokens != 2_500_000 ||
			analyticsResp.Summary.TotalCost != 0 || !analyticsResp.Summary.PricingUnavailable || !analyticsResp.Summary.PricingPartial {
			t.Fatalf("monitoring same-hour = %+v, want 2 calls / 2.5M tokens / TotalCost=0 PricingUnavailable=true PricingPartial=true", analyticsResp.Summary)
		}
		if dashResp.Today.TotalCalls != 2 || dashResp.Today.TotalTokens != 2_500_000 ||
			dashResp.Today.TotalCost != 0 || !dashResp.Today.PricingUnavailable || !dashResp.Today.PricingPartial {
			t.Fatalf("dashboard same-hour = %+v, want 2 calls / 2.5M tokens / TotalCost=0 PricingUnavailable=true PricingPartial=true", dashResp.Today)
		}
	})

	t.Run("same-model raw same-hour complete+partial reconciles across raw Cube, Monitoring (Summary/Accounts/APIKeys), and Dashboard before rollup catch-up", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"raw-same-hour-model": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           20,
				CompletionConfigured: true,
				CacheRead:            1,
				CacheReadConfigured:  true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-raw","model":"raw-same-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
			`{"timestamp":"2026-12-20T10:15:00Z","api_key":"sk-raw","model":"raw-same-hour-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":500000,"total_tokens":1500000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}

		monRaw := monitoring.New(st, false)
		rawAnalytics, err := monRaw.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true, ModelStats: true, AccountStats: true, APIKeyStats: true},
		})
		if err != nil {
			t.Fatalf("raw monitoring.Analytics: %v", err)
		}
		rawDash, err := dashboard.New(st, false).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("raw dashboard.Summary: %v", err)
		}
		rawCube, err := monRaw.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("raw AnalyticsCube: %v", err)
		}
		rawCubeCost, rawCubePriced := sumCubeCostAndPricedCalls(t, rawCube)

		if math.Abs(rawCubeCost-1.0) > 1e-9 || rawCubePriced != 1 || rawCube.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("raw cube same-hour = cost=%.6f priced=%d pricing=%+v, want 1.0 / 1 / partial_model_prices", rawCubeCost, rawCubePriced, rawCube.Pricing)
		}
		if math.Abs(rawAnalytics.Summary.TotalCost-1.0) > 1e-9 ||
			math.Abs(rawAnalytics.Summary.AverageCostPerCall-1.0) > 1e-9 ||
			!rawAnalytics.Summary.PricingPartial || rawAnalytics.Summary.PricingUnavailable {
			t.Fatalf("raw monitoring summary = %+v, want TotalCost=1.0 AverageCostPerCall=1.0 PricingPartial=true PricingUnavailable=false", rawAnalytics.Summary)
		}
		if len(rawAnalytics.AccountStats) != 1 || math.Abs(rawAnalytics.AccountStats[0].Cost-1.0) > 1e-9 ||
			!rawAnalytics.AccountStats[0].PricingPartial || rawAnalytics.AccountStats[0].PricingUnavailable {
			t.Fatalf("raw monitoring account stats = %+v, want Cost=1.0 PricingPartial=true PricingUnavailable=false", rawAnalytics.AccountStats)
		}
		if len(rawAnalytics.APIKeyStats) != 1 || math.Abs(rawAnalytics.APIKeyStats[0].Cost-1.0) > 1e-9 ||
			!rawAnalytics.APIKeyStats[0].PricingPartial || rawAnalytics.APIKeyStats[0].PricingUnavailable {
			t.Fatalf("raw monitoring api key stats = %+v, want Cost=1.0 PricingPartial=true PricingUnavailable=false", rawAnalytics.APIKeyStats)
		}
		if math.Abs(rawDash.Today.TotalCost-1.0) > 1e-9 || !rawDash.Today.PricingPartial || rawDash.Today.PricingUnavailable {
			t.Fatalf("raw dashboard today = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", rawDash.Today)
		}
	})

	t.Run("cross-hour legacy cached vs dedicated cache_read preserves distinct component rates across Cube, Monitoring, and Dashboard", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"cache-split-model": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           0,
				CompletionConfigured: false,
				Cache:                0,
				CacheRead:            1,
				CacheReadConfigured:  true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			// 10:00: legacy cached_tokens=1M (no legacy cache rate configured -> unpriced/partial)
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-cache","model":"cache-split-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cached_tokens":1000000,"total_tokens":1000000}}`,
			// 11:00: fine-grained cache_read_tokens=1M (CacheRead=$1 configured -> $1.00 complete)
			`{"timestamp":"2026-12-20T11:05:00Z","api_key":"sk-cache","model":"cache-split-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, nowMS)

		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true, AccountStats: true, APIKeyStats: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)

		if math.Abs(cubeCost-1.0) > 1e-9 || cubePriced != 1 {
			t.Fatalf("cube legacy-vs-read = cost=%.6f priced=%d, want 1.0 / 1", cubeCost, cubePriced)
		}
		if math.Abs(analyticsResp.Summary.TotalCost-1.0) > 1e-9 || !analyticsResp.Summary.PricingPartial || analyticsResp.Summary.PricingUnavailable {
			t.Fatalf("monitoring legacy-vs-read summary = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", analyticsResp.Summary)
		}
		if len(analyticsResp.AccountStats) != 1 || math.Abs(analyticsResp.AccountStats[0].Cost-1.0) > 1e-9 || !analyticsResp.AccountStats[0].PricingPartial {
			t.Fatalf("monitoring legacy-vs-read account = %+v, want Cost=1.0 PricingPartial=true", analyticsResp.AccountStats)
		}
		if len(analyticsResp.APIKeyStats) != 1 || math.Abs(analyticsResp.APIKeyStats[0].Cost-1.0) > 1e-9 || !analyticsResp.APIKeyStats[0].PricingPartial {
			t.Fatalf("monitoring legacy-vs-read apikey = %+v, want Cost=1.0 PricingPartial=true", analyticsResp.APIKeyStats)
		}
		if math.Abs(dashResp.Today.TotalCost-1.0) > 1e-9 || !dashResp.Today.PricingPartial || dashResp.Today.PricingUnavailable {
			t.Fatalf("dashboard legacy-vs-read today = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", dashResp.Today)
		}
	})

	t.Run("cross-hour short priority vs long legacy-context preserves short-context complete call across Cube, Monitoring, and Dashboard", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"gpt-5.6-custom": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           20,
				CompletionConfigured: true,
				ServiceTiers: []store.ModelPriceServiceTier{
					{
						Mode:             "override",
						ServiceTier:      "priority",
						Prompt:           10,
						PromptConfigured: true,
					},
				},
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		rawEvents := []string{
			// 10:00: short-context priority call (100k <= 272k) uses priority Prompt=$10 -> $1.00 complete
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-ctx","model":"gpt-5.6-custom","provider":"openai","service_tier":"priority","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":100000,"output_tokens":0,"total_tokens":100000}}`,
			// 11:00: long-context priority call (300k > 272k) overrides priority to base card (Prompt missing) -> partial/unpriced
			`{"timestamp":"2026-12-20T11:05:00Z","api_key":"sk-ctx","model":"gpt-5.6-custom","provider":"openai","service_tier":"priority","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":300000,"output_tokens":100000,"total_tokens":400000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, nowMS)

		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    nowMS,
			NowMS:   nowMS,
			Include: monitoring.Include{Summary: true, AccountStats: true, APIKeyStats: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        nowMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        nowMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)

		if math.Abs(cubeCost-1.0) > 1e-9 || cubePriced != 1 {
			t.Fatalf("cube short-vs-long = cost=%.6f priced=%d, want 1.0 / 1", cubeCost, cubePriced)
		}
		if math.Abs(analyticsResp.Summary.TotalCost-1.0) > 1e-9 || !analyticsResp.Summary.PricingPartial || analyticsResp.Summary.PricingUnavailable {
			t.Fatalf("monitoring short-vs-long summary = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", analyticsResp.Summary)
		}
		if len(analyticsResp.AccountStats) != 1 || math.Abs(analyticsResp.AccountStats[0].Cost-1.0) > 1e-9 || !analyticsResp.AccountStats[0].PricingPartial {
			t.Fatalf("monitoring short-vs-long account = %+v, want Cost=1.0 PricingPartial=true", analyticsResp.AccountStats)
		}
		if len(analyticsResp.APIKeyStats) != 1 || math.Abs(analyticsResp.APIKeyStats[0].Cost-1.0) > 1e-9 || !analyticsResp.APIKeyStats[0].PricingPartial {
			t.Fatalf("monitoring short-vs-long apikey = %+v, want Cost=1.0 PricingPartial=true", analyticsResp.APIKeyStats)
		}
		if math.Abs(dashResp.Today.TotalCost-1.0) > 1e-9 || !dashResp.Today.PricingPartial || dashResp.Today.PricingUnavailable {
			t.Fatalf("dashboard short-vs-long today = %+v, want TotalCost=1.0 PricingPartial=true PricingUnavailable=false", dashResp.Today)
		}
	})

	t.Run("rollup-backed partial-hour right edge preserves complete call across Dashboard, Monitoring (Summary+Timeline), and Cube", func(t *testing.T) {
		st := openParityStore(t)
		if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
			"edge-model": {
				Prompt:               0,
				PromptConfigured:     false,
				Completion:           20,
				CompletionConfigured: true,
				CacheRead:            1,
				CacheReadConfigured:  true,
			},
			"interior-model": {
				Prompt:               1,
				PromptConfigured:     true,
				Completion:           2,
				CompletionConfigured: true,
			},
		}); err != nil {
			t.Fatalf("SaveModelPrices: %v", err)
		}
		edgeEndMS := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC).UnixMilli()
		rawEvents := []string{
			// Complete interior hour 09:00Z -> $1.00 complete (ensures rollup interior + partial right-edge query)
			`{"timestamp":"2026-12-20T09:15:00Z","api_key":"sk-edge","model":"interior-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"total_tokens":1000000}}`,
			// Partial right-edge hour 10:00Z..10:30Z: 10:05 fully cached ($1.00 complete) + 10:15 uncached+output (partial)
			`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-edge","model":"edge-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
			`{"timestamp":"2026-12-20T10:15:00Z","api_key":"sk-edge","model":"edge-model","provider":"openai","source":"acct-1","auth_index":"auth-1","tokens":{"input_tokens":1000000,"output_tokens":500000,"total_tokens":1500000}}`,
		}
		events := make([]usage.Event, 0, len(rawEvents))
		for i, raw := range rawEvents {
			ev, err := usage.NormalizeRaw([]byte(raw))
			if err != nil {
				t.Fatalf("NormalizeRaw[%d]: %v", i, err)
			}
			events = append(events, ev)
		}
		if _, err := st.InsertEvents(ctx, events); err != nil {
			t.Fatalf("InsertEvents: %v", err)
		}
		catchUpCube(t, ctx, st, edgeEndMS)

		// Query [00:00, 10:30): interior 09:00 comes from persisted hourly rollups ($1.00),
		// while incomplete final hour [10:00, 10:30) is read from raw edge events ($1.00 complete + partial).
		// Total complete cost across Dashboard, Monitoring (Summary+Timeline), and Cube must reconcile to $2.00 (2/3 priced).
		monSvc := monitoring.New(st, true)
		analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
			FromMS:  dayStart,
			ToMS:    edgeEndMS,
			NowMS:   edgeEndMS,
			Include: monitoring.Include{Summary: true, Timeline: true, ModelStats: true},
		})
		if err != nil {
			t.Fatalf("monitoring.Analytics: %v", err)
		}
		dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
			TodayStartMS: dayStart,
			NowMS:        edgeEndMS,
		})
		if err != nil {
			t.Fatalf("dashboard.Summary: %v", err)
		}
		cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
			FromMS:      dayStart,
			ToMS:        edgeEndMS,
			Granularity: "day",
		})
		if err != nil {
			t.Fatalf("AnalyticsCube: %v", err)
		}
		cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)

		if math.Abs(cubeCost-2.0) > 1e-9 || cubePriced != 2 || cubeResp.Pricing.DegradedReason != "partial_model_prices" {
			t.Fatalf("cube partial-hour edge = cost=%.6f priced=%d pricing=%+v, want 2.0 / 2 / partial_model_prices", cubeCost, cubePriced, cubeResp.Pricing)
		}
		if math.Abs(analyticsResp.Summary.TotalCost-2.0) > 1e-9 ||
			math.Abs(analyticsResp.Summary.AverageCostPerCall-1.0) > 1e-9 ||
			!analyticsResp.Summary.PricingPartial || analyticsResp.Summary.PricingUnavailable {
			t.Fatalf("monitoring partial-hour edge summary = %+v, want TotalCost=2.0 AverageCostPerCall=1.0 PricingPartial=true PricingUnavailable=false", analyticsResp.Summary)
		}
		if math.Abs(dashResp.Today.TotalCost-2.0) > 1e-9 ||
			!dashResp.Today.PricingPartial || dashResp.Today.PricingUnavailable {
			t.Fatalf("dashboard partial-hour edge today = %+v, want TotalCost=2.0 PricingPartial=true PricingUnavailable=false", dashResp.Today)
		}
	})
}

func TestFiveEventMixedReconciliationAcrossAllProjections(t *testing.T) {
	ctx := context.Background()
	st := openParityStore(t)

	prices := map[string]store.ModelPrice{
		"model-complete": {
			Prompt:           10,
			PromptConfigured: true,
		},
		"model-fallback": {
			Prompt:              5,
			PromptConfigured:    true,
			Cache:               0,
			CacheReadConfigured: false,
		},
		"model-partial": {
			Prompt:               0,
			PromptConfigured:     false,
			Completion:           30,
			CompletionConfigured: true,
		},
		"model-free": {
			Prompt:              0,
			PromptConfigured:    true,
			CacheRead:           0,
			CacheReadConfigured: true,
		},
	}
	if err := st.SaveModelPrices(ctx, prices); err != nil {
		t.Fatalf("SaveModelPrices: %v", err)
	}

	// 5 mixed events:
	// A: model-complete  (100k input @ $10/M)              -> $1.00 (complete)
	// B: model-fallback  (1M cache_read @ 10% of $5/M)     -> $0.50 (estimated_fallback)
	// C: model-partial   (100k unpriced in + 10k out @$30) -> $0.30 known subtotal (partial)
	// D: model-unpriced  (100k input, no card)             -> $0.00 (unpriced)
	// E: model-free      (100k cache_read @ explicit $0)   -> $0.00 (configured_zero)
	// Totals: 5 requests, 1,410,000 tokens; complete+fallback = $1.50; all-known = $1.80.
	rawEvents := []string{
		`{"timestamp":"2026-12-20T10:01:00Z","api_key":"sk-mix-5","model":"model-complete","provider":"openai","source":"acct-mix","auth_index":"auth-mix","tokens":{"input_tokens":100000,"output_tokens":0,"total_tokens":100000}}`,
		`{"timestamp":"2026-12-20T10:02:00Z","api_key":"sk-mix-5","model":"model-fallback","provider":"openai","source":"acct-mix","auth_index":"auth-mix","tokens":{"input_tokens":1000000,"output_tokens":0,"cache_read_tokens":1000000,"total_tokens":1000000}}`,
		`{"timestamp":"2026-12-20T10:03:00Z","api_key":"sk-mix-5","model":"model-partial","provider":"openai","source":"acct-mix","auth_index":"auth-mix","tokens":{"input_tokens":100000,"output_tokens":10000,"total_tokens":110000}}`,
		`{"timestamp":"2026-12-20T10:04:00Z","api_key":"sk-mix-5","model":"model-unpriced","provider":"openai","source":"acct-mix","auth_index":"auth-mix","tokens":{"input_tokens":100000,"output_tokens":0,"total_tokens":100000}}`,
		`{"timestamp":"2026-12-20T10:05:00Z","api_key":"sk-mix-5","model":"model-free","provider":"openai","source":"acct-mix","auth_index":"auth-mix","tokens":{"input_tokens":100000,"output_tokens":0,"cache_read_tokens":100000,"total_tokens":100000}}`,
	}
	events := make([]usage.Event, 0, len(rawEvents))
	for i, raw := range rawEvents {
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw[%d]: %v", i, err)
		}
		events = append(events, ev)
	}
	if _, err := st.InsertEvents(ctx, events); err != nil {
		t.Fatalf("InsertEvents: %v", err)
	}

	dayStart := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	nowMS := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	catchUpCube(t, ctx, st, nowMS)

	// Per-event evaluation totals: complete+fallback = $1.50, all-known = $1.80.
	var evalCompleteSum, evalKnownSum float64
	statuses := make([]pricing.CostStatus, 0, len(events))
	for _, ev := range events {
		eval := pricing.EvaluateCostForModelCandidatesWithServiceTier(
			[]string{ev.ResolvedModel, ev.Model},
			ev.ServiceTier,
			pricing.ModelTokens{
				InputTokens:         ev.InputTokens,
				OutputTokens:        ev.OutputTokens,
				ReasoningTokens:     ev.ReasoningTokens,
				CachedTokens:        ev.CachedTokens,
				CacheReadTokens:     ev.CacheReadTokens,
				CacheCreationTokens: ev.CacheCreationTokens,
			},
			prices,
		)
		statuses = append(statuses, eval.Status)
		evalKnownSum += eval.Cost
		if eval.Complete {
			evalCompleteSum += eval.Cost
		}
	}
	wantStatuses := []pricing.CostStatus{
		pricing.CostStatusComplete,
		pricing.CostStatusEstimatedFallback,
		pricing.CostStatusPartial,
		pricing.CostStatusUnpriced,
		pricing.CostStatusConfiguredZero,
	}
	for i := range wantStatuses {
		if statuses[i] != wantStatuses[i] {
			t.Fatalf("event[%d] status = %q, want %q", i, statuses[i], wantStatuses[i])
		}
	}
	if math.Abs(evalCompleteSum-1.5) > 1e-9 || math.Abs(evalKnownSum-1.8) > 1e-9 {
		t.Fatalf("per-event sums: complete=%.6f known=%.6f, want 1.50 / 1.80", evalCompleteSum, evalKnownSum)
	}

	const wantRequests = int64(5)
	const wantTokens = int64(1_410_000)

	// 1. Monitoring
	monSvc := monitoring.New(st, true)
	analyticsResp, err := monSvc.Analytics(ctx, monitoring.Request{
		FromMS:  dayStart,
		ToMS:    nowMS,
		NowMS:   nowMS,
		Include: monitoring.Include{Summary: true, ModelStats: true, AccountStats: true, APIKeyStats: true},
	})
	if err != nil {
		t.Fatalf("monitoring.Analytics: %v", err)
	}
	if analyticsResp.Summary.TotalCalls != wantRequests || analyticsResp.Summary.TotalTokens != wantTokens {
		t.Fatalf("monitoring counts = %d calls / %d tokens, want %d / %d",
			analyticsResp.Summary.TotalCalls, analyticsResp.Summary.TotalTokens, wantRequests, wantTokens)
	}
	if math.Abs(analyticsResp.Summary.TotalCost-1.5) > 1e-9 ||
		math.Abs(analyticsResp.Summary.AverageCostPerCall-0.5) > 1e-9 ||
		!analyticsResp.Summary.PricingPartial || analyticsResp.Summary.PricingUnavailable {
		t.Fatalf("monitoring summary = %+v, want TotalCost=1.50 AverageCostPerCall=0.50 PricingPartial=true PricingUnavailable=false", analyticsResp.Summary)
	}
	if len(analyticsResp.AccountStats) != 1 ||
		math.Abs(analyticsResp.AccountStats[0].Cost-1.5) > 1e-9 ||
		!analyticsResp.AccountStats[0].PricingPartial || analyticsResp.AccountStats[0].PricingUnavailable {
		t.Fatalf("monitoring account row = %+v, want Cost=1.50 PricingPartial=true PricingUnavailable=false", analyticsResp.AccountStats)
	}
	if len(analyticsResp.APIKeyStats) != 1 ||
		math.Abs(analyticsResp.APIKeyStats[0].Cost-1.5) > 1e-9 ||
		!analyticsResp.APIKeyStats[0].PricingPartial || analyticsResp.APIKeyStats[0].PricingUnavailable {
		t.Fatalf("monitoring api key row = %+v, want Cost=1.50 PricingPartial=true PricingUnavailable=false", analyticsResp.APIKeyStats)
	}
	for _, m := range analyticsResp.AccountStats[0].Models {
		if m.Model == "model-partial" && (!m.PricingUnavailable || !m.PricingPartial || m.Cost != 0) {
			t.Fatalf("account model-partial = %+v, want PricingUnavailable=true PricingPartial=true Cost=0", m)
		}
		if m.Model == "model-unpriced" && (!m.PricingUnavailable || m.PricingPartial || m.Cost != 0) {
			t.Fatalf("account model-unpriced = %+v, want PricingUnavailable=true PricingPartial=false Cost=0", m)
		}
		if m.Model == "model-free" && (m.PricingUnavailable || m.PricingPartial || m.Cost != 0) {
			t.Fatalf("account model-free = %+v, want explicit free flags=false Cost=0", m)
		}
	}

	// 2. Dashboard
	dashResp, err := dashboard.New(st).Summary(ctx, dashboard.SummaryParams{
		TodayStartMS: dayStart,
		NowMS:        nowMS,
	})
	if err != nil {
		t.Fatalf("dashboard.Summary: %v", err)
	}
	if dashResp.Today.TotalCalls != wantRequests || dashResp.Today.TotalTokens != wantTokens {
		t.Fatalf("dashboard counts = %d calls / %d tokens, want %d / %d",
			dashResp.Today.TotalCalls, dashResp.Today.TotalTokens, wantRequests, wantTokens)
	}
	if math.Abs(dashResp.Today.TotalCost-1.5) > 1e-9 || !dashResp.Today.PricingPartial || dashResp.Today.PricingUnavailable {
		t.Fatalf("dashboard today = %+v, want TotalCost=1.50 PricingPartial=true PricingUnavailable=false", dashResp.Today)
	}

	// 3. AnalyticsCube
	cubeResp, err := monSvc.AnalyticsCube(ctx, monitoring.AnalyticsCubeRequest{
		FromMS:      dayStart,
		ToMS:        nowMS,
		Granularity: "day",
	})
	if err != nil {
		t.Fatalf("AnalyticsCube: %v", err)
	}
	cubeCost, cubePriced := sumCubeCostAndPricedCalls(t, cubeResp)
	if math.Abs(cubeCost-1.5) > 1e-9 || cubePriced != 3 ||
		cubeResp.Pricing.TotalRequests != wantRequests ||
		cubeResp.Pricing.PricedRequests != 3 ||
		cubeResp.Pricing.DegradedReason != "partial_model_prices" ||
		cubeResp.Pricing.PricingUnavailable {
		t.Fatalf("cube = cost=%.6f priced=%d pricing=%+v, want 1.50 / 3 of 5 / partial_model_prices", cubeCost, cubePriced, cubeResp.Pricing)
	}

	// 4. Wrapped
	wrappedResp, err := monSvc.AnalyticsWrappedSummary(ctx, monitoring.WrappedRequest{Year: 2026})
	if err != nil {
		t.Fatalf("AnalyticsWrappedSummary: %v", err)
	}
	if wrappedResp.Totals.Requests != wantRequests || wrappedResp.Totals.TotalTokens != wantTokens {
		t.Fatalf("wrapped counts = %d / %d, want %d / %d", wrappedResp.Totals.Requests, wrappedResp.Totals.TotalTokens, wantRequests, wantTokens)
	}
	if wrappedResp.Totals.EstimatedCostUSD == nil || math.Abs(*wrappedResp.Totals.EstimatedCostUSD-1.5) > 1e-9 {
		t.Fatalf("wrapped EstimatedCostUSD = %v, want 1.50", wrappedResp.Totals.EstimatedCostUSD)
	}
	if wrappedResp.Totals.EstimatedCacheNetSavingUSD == nil || math.Abs(*wrappedResp.Totals.EstimatedCacheNetSavingUSD-4.5) > 1e-9 {
		t.Fatalf("wrapped EstimatedCacheNetSavingUSD = %v, want 4.50", wrappedResp.Totals.EstimatedCacheNetSavingUSD)
	}
	if wrappedResp.PricingTruth.PricedRequests != 3 || wrappedResp.PricingTruth.DegradedReason != "partial_model_prices" {
		t.Fatalf("wrapped pricingTruth = %+v, want 3 priced / partial_model_prices", wrappedResp.PricingTruth)
	}

	// 5. IdentityUsage (nullable total contract: nil when key has partial/unpriced rows, all 5 requests & tokens preserved)
	const canonicalKeyID = domainidentity.APIKeyID("key-mix-5")
	rows, err := st.SQLDB().QueryContext(ctx, `select id, event_hash, coalesce(request_id, ''), timestamp_ms, coalesce(api_key_hash, '') from usage_events order by id asc`)
	if err != nil {
		t.Fatalf("query usage_events for identity projection: %v", err)
	}
	type evMeta struct {
		id         int64
		eventHash  string
		requestID  string
		tsMS       int64
		apiKeyHash string
	}
	var metas []evMeta
	for rows.Next() {
		var m evMeta
		if err := rows.Scan(&m.id, &m.eventHash, &m.requestID, &m.tsMS, &m.apiKeyHash); err != nil {
			_ = rows.Close()
			t.Fatalf("scan usage_events: %v", err)
		}
		metas = append(metas, m)
	}
	_ = rows.Close()
	for _, m := range metas {
		if _, err := st.SQLDB().ExecContext(ctx, `insert into gateway_usage_identity_projection_v1
			(usage_event_id, event_hash, request_id, evidence_timestamp_ms, api_key_state, api_key_id, api_key_source_hash,
			 credential_state, credential_id, credential_source_auth_id, schema_version, projected_at_ms)
			values (?, ?, ?, ?, 'mapped', ?, ?, 'unknown', null, '', 1, ?)`,
			m.id, m.eventHash, m.requestID, m.tsMS, string(canonicalKeyID), m.apiKeyHash, m.tsMS); err != nil {
			t.Fatalf("insert identity projection: %v", err)
		}
	}
	idRepo := sqliteidentityusage.New(st.SQLDB())
	idWindows, err := idRepo.Windows(ctx, []portidentityusage.KeyRange{
		{APIKeyID: canonicalKeyID, FromMS: dayStart, SlotsFromMS: dayStart},
	}, nowMS)
	if err != nil {
		t.Fatalf("identityusage.Windows: %v", err)
	}
	idWin := idWindows[canonicalKeyID]
	if idWin.Totals.Calls != wantRequests || idWin.Totals.TotalTokens != wantTokens {
		t.Fatalf("identityusage counts = %d / %d, want %d / %d", idWin.Totals.Calls, idWin.Totals.TotalTokens, wantRequests, wantTokens)
	}
	if idWin.EstimatedCostUSD != nil {
		t.Fatalf("identityusage EstimatedCostUSD = %.6f, want nil when key contains partial/unpriced events", *idWin.EstimatedCostUSD)
	}

	// 6. AccountHistory (nullable total contract: nil when account has partial/unpriced rows, all 5 requests & tokens preserved)
	histResp, err := monSvc.AccountHistory(ctx, monitoring.AccountHistoryRequest{
		Accounts: []monitoring.AccountHistoryTarget{
			{
				RowKey:               "acct-mix-row",
				AuthProviderSnapshot: "openai",
				AuthIndex:            "auth-mix",
				Source:               "acct-mix",
			},
		},
	})
	if err != nil {
		t.Fatalf("AccountHistory: %v", err)
	}
	if len(histResp.Items) != 1 || !histResp.Items[0].Matched ||
		histResp.Items[0].TotalRequests != wantRequests || histResp.Items[0].TotalTokens != wantTokens {
		t.Fatalf("AccountHistory item = %+v, want matched with 5 requests / 1,410,000 tokens", histResp.Items)
	}
	if histResp.Items[0].TotalCost != nil {
		t.Fatalf("AccountHistory TotalCost = %.6f, want nil for mixed partial/unpriced account", *histResp.Items[0].TotalCost)
	}

	// 7. AccountWindowUsage ($1.50 complete+fallback with PricingPartial=true, all 5 requests & tokens preserved)
	winResp, err := monSvc.AccountWindowUsage(ctx, monitoring.AccountWindowUsageRequest{
		Windows: []monitoring.AccountWindowUsageTarget{
			{
				RequestKey:           "mix-win",
				RowKey:               "acct-mix-row",
				ProviderWindowID:     "seven-day",
				Period:               "current",
				FromMS:               dayStart,
				ToMS:                 nowMS,
				AuthProviderSnapshot: "openai",
				AuthIndex:            "auth-mix",
				Source:               "acct-mix",
			},
		},
	})
	if err != nil {
		t.Fatalf("AccountWindowUsage: %v", err)
	}
	if len(winResp.Items) != 1 || !winResp.Items[0].Matched ||
		winResp.Items[0].TotalRequests != wantRequests || winResp.Items[0].TotalTokens != wantTokens {
		t.Fatalf("AccountWindowUsage item = %+v, want matched with 5 requests / 1,410,000 tokens", winResp.Items)
	}
	if math.Abs(winResp.Items[0].TotalCost-1.5) > 1e-9 || !winResp.Items[0].PricingPartial || winResp.Items[0].PricingUnavailable {
		t.Fatalf("AccountWindowUsage item = %+v, want TotalCost=1.50 PricingPartial=true PricingUnavailable=false", winResp.Items[0])
	}
}
