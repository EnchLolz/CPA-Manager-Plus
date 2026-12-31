import { describe, expect, it } from 'vitest';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import { evaluateWrappedHonors } from './honors';

function makeSummary(
  overrides: Partial<AnalyticsWrappedSummaryResponse> = {}
): AnalyticsWrappedSummaryResponse {
  return {
    snapshot: {
      generated_at_ms: 1798000000000,
      mode: 'calendar_year',
      year: 2026,
      from_ms: 1767225600000,
      to_ms: 1798761600000,
      from_date: '2026-01-01',
      to_date: '2026-12-31',
      timezone: 'UTC',
      timezone_subhour_approximated: false,
      scope_kind: 'instance',
      scope_label: 'instance',
    },
    coverage: {
      source: 'cube',
      cube_ready: true,
      pre_cube_deleted_history: false,
      historical_banding_partial: false,
      raw_deleted_event_count: 0,
      incomplete: false,
      is_partial_year: false,
      window_days: 365,
      active_span_days: 300,
    },
    pricing_truth: {
      basis: 'public_list_estimate',
      pricing_unavailable: false,
      priced_requests: 12000,
      total_requests: 12000,
      priced_ratio: 1,
      unpriced_requests: 0,
      historical_banding_partial: false,
    },
    totals: {
      requests: 12000,
      success_requests: 11900,
      failed_requests: 100,
      success_rate_pct: 99.2,
      total_tokens: 1_250_000_000,
      uncached_input_tokens: 300_000_000,
      cache_read_tokens: 700_000_000,
      cache_creation_tokens: 100_000_000,
      regular_output_tokens: 100_000_000,
      reasoning_tokens: 50_000_000,
      long_context_input_tokens: 200_000_000,
      long_context_ratio: 0.2,
      active_days: 300,
      longest_streak_days: 90,
      peak_day_date: '2026-09-12',
      peak_day_tokens: 42_000_000,
      peak_hour: 23,
      night_share_pct: 28,
      weekend_share_pct: 35,
      estimated_cost_usd: 2840,
      estimated_cache_net_saving_usd: 1420,
      cache_hit_ratio: 0.64,
      avg_latency_ms: 2100,
      avg_ttft_ms: 420,
      avg_stream_tps: 84,
    },
    hourly_activity: [[0, 23, 0, 100000, 10]],
    daily_series: [{ day_idx: 0, date: '2026-01-01', tokens: 100000, calls: 10, dominant_model_idx: 0 }],
    hourly_distribution: Array(24).fill(500),
    hourly_tokens: Array(24).fill(100000),
    months: [{ month: '2026-01', tokens: 100000000, calls: 1000, estimated_cost_usd: 220, unpriced_requests: 0 }],
    models: [
      {
        name: 'claude-opus-4-6',
        tokens: 800_000_000,
        calls: 7000,
        share_pct: 64,
        estimated_cost_usd: 2000,
        unpriced_requests: 0,
        long_context_tokens: 150_000_000,
      },
    ],
    reigns: [],
    providers: [
      { name: 'anthropic', tokens: 800_000_000, calls: 7000, share_pct: 64, success_rate_pct: 99.4, avg_ttft_ms: 400, avg_stream_tps: 82 },
    ],
    gateway_shield: {
      distinct_providers: 3,
      distinct_credentials: 8,
      distinct_api_keys: 2,
      success_rate_pct: 99.2,
      avg_ttft_ms: 420,
      avg_stream_tps: 84,
    },
    available_years: [2026],
    ...overrides,
  };
}

describe('evaluateWrappedHonors', () => {
  it('returns multiple earned honors in deterministic priority order when thresholds pass', () => {
    const highlights: AnalyticsWrappedHighlightsResponse = {
      snapshot: makeSummary().snapshot,
      coverage: {
        mode: 'raw',
        fact_requests: 12000,
        retained_requests: 12000,
        retention_start_ms: 1767225600000,
        is_truncated_by_retention: false,
        truncated_by_work_limit: false,
        incomplete: false,
      },
      clients: [],
      concurrency: { peak: 18, peak_at_ms: 1780000000000, basis: 'request_start_plus_latency_retained_raw', sampled_requests: 12000 },
      longest_request: null,
      effort: {
        observed_requests: 500,
        total_success_requests: 11900,
        top_effort_requests: 300,
        top_effort_share_pct: 60,
        top_effort_tokens: 400_000_000,
        top_effort_token_share_pct: 58,
      },
      substitutions: { total_substituted_calls: 0, top_pairs: [] },
    };

    const honors = evaluateWrappedHonors(makeSummary(), highlights);
    expect(honors.length).toBeGreaterThanOrEqual(5);
    expect(honors.every((h) => h.tier === 'earned')).toBe(true);
    expect(honors[0].id).toBe('chronometer_keeper');
    expect(honors.some((h) => h.id === 'peak_burst_pilot')).toBe(true);
    expect(honors.some((h) => h.id === 'cache_actuary')).toBe(true);
  });

  it('distinguishes approaching near-honors instead of fabricating earned badges', () => {
    const partial = makeSummary({
      totals: {
        ...makeSummary().totals,
        requests: 80,
        total_tokens: 500_000_000,
        longest_streak_days: 36,
        cache_hit_ratio: 0.2,
        cache_read_tokens: 10_000,
        long_context_input_tokens: 0,
        long_context_ratio: 0,
        night_share_pct: 5,
        weekend_share_pct: 10,
        reasoning_tokens: 0,
        avg_stream_tps: 40,
      },
      gateway_shield: {
        distinct_providers: 1,
        distinct_credentials: 1,
        distinct_api_keys: 1,
        success_rate_pct: 95,
        avg_ttft_ms: 400,
        avg_stream_tps: 40,
      },
    });

    const honors = evaluateWrappedHonors(partial, null);
    expect(honors).toHaveLength(1);
    expect(honors[0].tier).toBe('near');
    expect(honors[0].id).toBe('chronometer_keeper');
    expect(honors[0].progress).toBeCloseTo(0.6, 2);
  });

  it('falls back cleanly to gateway_chronicler for tiny fresh histories', () => {
    const tiny = makeSummary({
      totals: {
        ...makeSummary().totals,
        requests: 5,
        total_tokens: 12_000,
        active_days: 2,
        longest_streak_days: 2,
        cache_read_tokens: 0,
        cache_hit_ratio: 0,
        long_context_input_tokens: 0,
        long_context_ratio: 0,
        reasoning_tokens: 0,
        avg_stream_tps: null,
      },
      gateway_shield: {
        distinct_providers: 1,
        distinct_credentials: 1,
        distinct_api_keys: 1,
        success_rate_pct: 100,
        avg_ttft_ms: null,
        avg_stream_tps: null,
      },
    });
    const honors = evaluateWrappedHonors(tiny, null);
    expect(honors).toHaveLength(1);
    expect(honors[0].id).toBe('gateway_chronicler');
    expect(honors[0].tier).toBe('earned');
  });
});
