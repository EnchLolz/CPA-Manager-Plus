import type { TFunction } from 'i18next';
import { describe, expect, it } from 'vitest';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import { evaluateWrappedHonors } from './honors';
import {
  buildPosterDossierData,
  computeReconciledCostLeverage,
  formatCompactTokens,
  formatDurationMs,
  formatFloorPercent,
  MONOGRAPH_CHAPTERS,
  resolveCoverageSummaryText,
  resolveHighlightsCoverageRatio,
} from './scenes';

const stubT = ((key: string, params?: Record<string, unknown>) =>
  params ? `${key}:${JSON.stringify(params)}` : key) as unknown as TFunction;

function makeSummary(
  overrides: Partial<AnalyticsWrappedSummaryResponse> = {}
): AnalyticsWrappedSummaryResponse {
  return {
    snapshot: {
      mode: 'calendar_year',
      year: 2026,
      from_date: '2026-01-01',
      to_date: '2026-12-28',
      from_ms: Date.UTC(2026, 0, 1),
      to_ms: Date.UTC(2026, 11, 28),
      timezone: 'Asia/Shanghai',
      timezone_subhour_approximated: false,
      scope_kind: 'instance',
      scope_label: 'all_instance',
      generated_at_ms: Date.UTC(2026, 11, 28, 12, 0, 0),
    },
    available_years: [2026],
    coverage: {
      source: 'cube',
      cube_ready: true,
      window_days: 362,
      active_span_days: 54,
      is_partial_year: false,
      incomplete: false,
      historical_banding_partial: false,
      pre_cube_deleted_history: false,
      raw_deleted_event_count: 0,
      limitations: [],
    },
    pricing_truth: {
      basis: 'public_list_estimate',
      priced_requests: 1000,
      total_requests: 1000,
      priced_ratio: 1,
      unpriced_requests: 0,
      pricing_unavailable: false,
      historical_banding_partial: false,
    },
    totals: {
      requests: 1000,
      success_requests: 995,
      failed_requests: 5,
      success_rate_pct: 99.5,
      total_tokens: 53_460_000_000,
      uncached_input_tokens: 3_400_000_000,
      regular_output_tokens: 149_000_000,
      reasoning_tokens: 151_000_000,
      cache_read_tokens: 49_730_000_000,
      cache_creation_tokens: 30_000_000,
      long_context_input_tokens: 13_130_000_000,
      cache_hit_ratio: 0.9355,
      long_context_ratio: 0.247,
      estimated_cost_usd: 18798.6,
      estimated_cache_net_saving_usd: 109788.7,
      active_days: 50,
      longest_streak_days: 25,
      longest_streak_from: '2026-11-04',
      longest_streak_to: '2026-11-28',
      peak_day_date: '2026-12-15',
      peak_day_tokens: 3_750_000_000,
      peak_hour: 9,
      night_share_pct: 12.1,
      weekend_share_pct: 29.8,
      avg_latency_ms: 4200,
      avg_ttft_ms: 680,
      avg_stream_tps: 150,
    },
    daily_series: [
      {
        day_idx: 307,
        date: '2026-11-04',
        tokens: 800_000_000,
        calls: 250,
        dominant_model_idx: 0,
        by_model: [600_000_000, 200_000_000, 0, 0, 0, 0, 0],
      },
      {
        day_idx: 348,
        date: '2026-12-15',
        tokens: 3_750_000_000,
        calls: 750,
        dominant_model_idx: 1,
        by_model: [1_000_000_000, 2_750_000_000, 0, 0, 0, 0, 0],
      },
    ],
    months: [],
    hourly_distribution: Array.from({ length: 24 }, (_, h) => (h === 9 ? 120 : 10)),
    hourly_tokens: Array.from({ length: 24 }, (_, h) => (h === 9 ? 500_000_000 : 10_000_000)),
    hourly_activity: [[348, 9, 1, 500_000_000, 120]],
    models: [
      {
        name: 'gemini-4-neon-xhigh',
        tokens: 30_000_000_000,
        calls: 600,
        share_pct: 56.1,
        estimated_cost_usd: 10000,
        unpriced_requests: 0,
        first_day: '2026-11-04',
        last_day: '2026-12-27',
        long_context_tokens: 7_000_000_000,
      },
      {
        name: 'gemini-4-hydrogen-xhigh',
        tokens: 23_460_000_000,
        calls: 400,
        share_pct: 43.9,
        estimated_cost_usd: 8798.6,
        unpriced_requests: 0,
        first_day: '2026-11-04',
        last_day: '2026-12-27',
        long_context_tokens: 6_130_000_000,
      },
    ],
    reigns: [
      {
        model_idx: 0,
        model_name: 'gemini-4-neon-xhigh',
        start_day: 307,
        end_day: 360,
        start_date: '2026-11-04',
        end_date: '2026-12-27',
        share_pct: 56.1,
      },
    ],
    providers: [
      {
        name: 'antigravity',
        calls: 700,
        tokens: 37_000_000_000,
        share_pct: 69.2,
        success_rate_pct: 99.6,
        avg_ttft_ms: 600,
        avg_stream_tps: 173,
      },
      {
        name: 'codex',
        calls: 300,
        tokens: 16_460_000_000,
        share_pct: 30.8,
        success_rate_pct: 99.2,
        avg_ttft_ms: 780,
        avg_stream_tps: 106,
      },
    ],
    gateway_shield: {
      distinct_providers: 2,
      distinct_credentials: 8,
      distinct_api_keys: 4,
      success_rate_pct: 99.5,
      avg_ttft_ms: 680,
      avg_stream_tps: 150,
    },
    ...overrides,
  };
}

describe('wrapped monograph scenes & truth helpers', () => {
  it('never rounds partial coverage or pricing ratios up to 100%', () => {
    expect(formatFloorPercent(0.9997, 2)).toBe('99.97%');
    expect(formatFloorPercent(0.99999, 2)).toBe('99.99%');
    expect(formatFloorPercent(321296 / 321366, 2)).toBe('99.97%');
    expect(formatFloorPercent(1, 2)).toBe('100%');
    expect(formatFloorPercent(0, 2)).toBe('0%');
    expect(formatFloorPercent(null, 2)).toBe('0%');
  });

  it('keeps unpriced snapshots strictly unavailable instead of fabricating $0 / 100% savings', () => {
    const unpriced = makeSummary({
      pricing_truth: {
        basis: 'public_list_estimate',
        priced_requests: 0,
        total_requests: 12,
        priced_ratio: 0,
        unpriced_requests: 12,
        pricing_unavailable: true,
        historical_banding_partial: false,
      },
      totals: {
        ...makeSummary().totals,
        estimated_cost_usd: null,
        estimated_cache_net_saving_usd: null,
        cache_hit_ratio: 0,
      },
    });
    const lever = computeReconciledCostLeverage(unpriced);
    expect(lever.available).toBe(false);
    expect(lever.unavailableReason).toBe('unpriced');
    expect(lever.actualText).toBeNull();
    expect(lever.savingText).toBeNull();
    expect(lever.uncachedText).toBeNull();
  });

  it('distinguishes $0-rate catalog entries from missing pricing entries', () => {
    const zeroRate = makeSummary({
      totals: {
        ...makeSummary().totals,
        estimated_cost_usd: 0,
        estimated_cache_net_saving_usd: 0,
      },
    });
    const lever = computeReconciledCostLeverage(zeroRate);
    expect(lever.available).toBe(false);
    expect(lever.unavailableReason).toBe('zero_cost');
  });

  it('reconciles rounded display figures consistently across $10/$1,000 boundaries', () => {
    const summary = makeSummary();
    const lever = computeReconciledCostLeverage(summary);
    expect(lever.available).toBe(true);
    expect(lever.unavailableReason).toBeNull();
    expect(lever.hasPositiveSaving).toBe(true);
    expect(lever.actualText).toBe('$18,799');
    expect(lever.savingText).toBe('$109,789');
    expect(lever.uncachedText).toBe('$128,588');

    const cross1000 = computeReconciledCostLeverage(
      makeSummary({
        totals: { ...makeSummary().totals, estimated_cost_usd: 200.4, estimated_cache_net_saving_usd: 1000.4 },
      })
    );
    expect([cross1000.uncachedText, cross1000.actualText, cross1000.savingText]).toEqual([
      '$1,200',
      '$200',
      '$1,000',
    ]);

    const cross10 = computeReconciledCostLeverage(
      makeSummary({
        totals: { ...makeSummary().totals, estimated_cost_usd: 5.04, estimated_cache_net_saving_usd: 5.04 },
      })
    );
    expect([cross10.uncachedText, cross10.actualText, cross10.savingText]).toEqual([
      '$10.0',
      '$5.0',
      '$5.0',
    ]);
  });

  it('never renders 60s when rounding minute durations', () => {
    expect(formatDurationMs(119_600)).toBe('2m 0s');
    expect(formatDurationMs(59_600)).toBe('1m 0s');
    expect(formatDurationMs(59_400)).toBe('59.4s');
  });

  it('handles zero-saving priced snapshots without claiming positive cache savings', () => {
    const summary = makeSummary({
      totals: {
        ...makeSummary().totals,
        estimated_cost_usd: 42.5,
        estimated_cache_net_saving_usd: 0,
        cache_hit_ratio: 0,
      },
    });
    const lever = computeReconciledCostLeverage(summary);
    expect(lever.available).toBe(true);
    expect(lever.hasPositiveSaving).toBe(false);
    expect(lever.actualText).toBe('$42.5');
  });

  it('keeps actual cost while marking counterfactual unavailable when estimated_cache_net_saving_usd is null', () => {
    const summary = makeSummary({
      totals: {
        ...makeSummary().totals,
        estimated_cost_usd: 1.0,
        estimated_cache_net_saving_usd: null,
        cache_hit_ratio: 1,
      },
    });
    const lever = computeReconciledCostLeverage(summary);
    expect(lever.available).toBe(false);
    expect(lever.unavailableReason).toBe('unpriced');
    expect(lever.actualExact).toBe(1.0);
    expect(lever.actualText).toBe('$1.00');
    expect(lever.savingExact).toBeNull();
    expect(lever.savingText).toBeNull();
    expect(lever.uncachedExact).toBeNull();
    expect(lever.uncachedText).toBeNull();
  });

  it('exposes all 7 ordered monograph chapters and formats compact tokens per locale', () => {
    expect(MONOGRAPH_CHAPTERS.map((c) => c.id)).toEqual([
      'act-cover',
      'act-topo',
      'act-astrolabe',
      'act-dynasties',
      'act-leverage',
      'act-recorder',
      'act-atelier',
    ]);
    expect(formatCompactTokens(53_460_000_000, 'en')).toBe('53.46B');
    expect(formatCompactTokens(53_460_000_000, 'zh-CN')).toBe('534.6 亿');
  });

  it('builds poster dossier data with floored pricing %, calendar daily series, and highlightsPending', () => {
    const summary = makeSummary({
      pricing_truth: {
        basis: 'public_list_estimate',
        priced_requests: 9997,
        total_requests: 10000,
        priced_ratio: 0.9997,
        unpriced_requests: 3,
        pricing_unavailable: false,
        historical_banding_partial: false,
      },
    });
    const honors = evaluateWrappedHonors(summary, null);
    const poster = buildPosterDossierData(summary, null, honors[0], true, stubT, 'en');
    expect(poster.highlightsPending).toBe(true);
    expect(poster.dailySeries).toHaveLength(2);
    expect(poster.pricingBasisLabel).toContain('99.97%');
    expect(resolveCoverageSummaryText(summary, stubT)).toContain('wrapped.coverage_cube_complete');
    expect(resolveHighlightsCoverageRatio(null, 1000)).toBeNull();
  });
});
