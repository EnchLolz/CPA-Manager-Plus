import { describe, expect, it } from 'vitest';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import { projectPublicShare } from '../afterEnterExport';
import { buildAfterEnterModel, packBurstLanes } from '../storyModel';

function makeSummary(overrides: Partial<AnalyticsWrappedSummaryResponse> = {}): AnalyticsWrappedSummaryResponse {
  return {
    snapshot: {
      generated_at_ms: Date.now(),
      mode: 'calendar_year',
      year: 2026,
      from_ms: Date.UTC(2026, 0, 1),
      to_ms: Date.UTC(2026, 11, 31),
      from_date: '2026-01-01',
      to_date: '2026-12-31',
      timezone: 'Asia/Shanghai',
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
      first_stored_ms: Date.UTC(2026, 10, 4),
      window_days: 365,
      active_span_days: 50,
      is_partial_year: false,
      incomplete: false,
      limitations: [],
    },
    pricing_truth: {
      basis: 'current_price_snapshot',
      pricing_unavailable: false,
      priced_requests: 320000,
      total_requests: 320000,
      priced_ratio: 1,
      unpriced_requests: 0,
      historical_banding_partial: false,
    },
    totals: {
      requests: 320000,
      success_requests: 318000,
      failed_requests: 2000,
      success_rate_pct: 99.4,
      total_tokens: 53_460_000_000,
      uncached_input_tokens: 3_250_000_000,
      cache_read_tokens: 46_750_000_000,
      cache_creation_tokens: 0,
      regular_output_tokens: 2_800_000_000,
      reasoning_tokens: 660_000_000,
      long_context_input_tokens: 15_000_000_000,
      long_context_ratio: 0.3,
      active_days: 50,
      longest_streak_days: 22,
      longest_streak_from: '2026-11-10',
      longest_streak_to: '2026-12-01',
      peak_day_date: '2026-12-15',
      peak_day_tokens: 3_750_000_000,
      peak_hour: 15,
      night_share_pct: 12,
      weekend_share_pct: 25,
      estimated_cost_usd: 18799,
      estimated_cache_net_saving_usd: 109789,
      cache_hit_ratio: 0.935,
      avg_latency_ms: 1200,
      avg_ttft_ms: 350,
      avg_stream_tps: 88,
    },
    hourly_activity: [[348, 15, 0, 900_000_000, 4200]],
    daily_series: [
      {
        date: '2026-11-04',
        day_idx: 307,
        tokens: 800_000_000,
        calls: 5000,
        dominant_model_idx: 0,
        by_model: [800_000_000, 0, 0, 0, 0, 0, 0],
      },
      {
        date: '2026-12-15',
        day_idx: 348,
        tokens: 3_750_000_000,
        calls: 19000,
        dominant_model_idx: 0,
        by_model: [3_000_000_000, 750_000_000, 0, 0, 0, 0, 0],
      },
    ],
    hourly_distribution: Array.from({ length: 24 }, (_, h) => (h >= 9 && h <= 18 ? 1000 : 120)),
    hourly_tokens: Array.from({ length: 24 }, (_, h) => (h >= 9 && h <= 18 ? 2_000_000 : 100_000)),
    months: [],
    models: [
      {
        name: 'gemini-4-neon-xhigh',
        tokens: 15_700_000_000,
        calls: 45_000,
        share_pct: 29.4,
        estimated_cost_usd: 9000,
        unpriced_requests: 0,
        first_day: '2026-11-04',
        last_day: '2026-12-28',
        long_context_tokens: 5_000_000_000,
      },
      {
        name: 'gemini-4-hydrogen-xhigh',
        tokens: 11_300_000_000,
        calls: 39_000,
        share_pct: 21.2,
        estimated_cost_usd: 5000,
        unpriced_requests: 0,
        first_day: '2026-11-06',
        last_day: '2026-12-28',
        long_context_tokens: 2_000_000_000,
      },
      {
        name: 'deepseek-v4.1-flash',
        tokens: 9_950_000_000,
        calls: 89_211,
        share_pct: 18.6,
        estimated_cost_usd: 1000,
        unpriced_requests: 0,
        first_day: '2026-11-04',
        last_day: '2026-12-28',
        long_context_tokens: 500_000_000,
      },
    ],
    reigns: [],
    providers: [],
    gateway_shield: {
      distinct_providers: 10,
      distinct_credentials: 24,
      distinct_api_keys: 5,
      success_rate_pct: 99.4,
      avg_ttft_ms: 350,
      avg_stream_tps: 88,
    },
    available_years: [2026],
    ...overrides,
  };
}

function makeHighlights(): AnalyticsWrappedHighlightsResponse {
  return {
    snapshot: makeSummary().snapshot,
    coverage: {
      mode: 'raw',
      fact_requests: 320000,
      retained_requests: 320000,
      retention_start_ms: Date.UTC(2026, 10, 4),
      is_truncated_by_retention: false,
      truncated_by_work_limit: false,
      incomplete: false,
      limitations: [],
    },
    clients: [],
    concurrency: {
      peak: 32,
      peak_at_ms: Date.UTC(2026, 10, 11, 7, 20, 0),
      basis: 'request_start_plus_latency_retained_raw',
      sampled_requests: 320000,
    },
    peak_minute_burst: {
      window_start_ms: Date.UTC(2026, 10, 11, 7, 19, 45),
      window_end_ms: Date.UTC(2026, 10, 11, 7, 20, 45),
      peak_at_ms: Date.UTC(2026, 10, 11, 7, 20, 0),
      peak_count: 32,
      total_in_window: 53,
      window_started_count: 50,
      window_overlapping_count: 53,
      traces: [
        {
          offset_ms: 0,
          duration_ms: 20_000,
          ttft_ms: 0,
          model: 'gemini-4-neon-xhigh',
          output_tokens: 400,
          failed: false,
          continues_before: true,
          active_at_peak: true,
        },
        {
          offset_ms: 14_000,
          duration_ms: 4_000,
          ttft_ms: 500,
          model: 'deepseek-v4.1-flash',
          output_tokens: 180,
          failed: false,
          active_at_peak: true,
        },
      ],
    },
    longest_request: null,
    effort: null,
    substitutions: { total_substituted_calls: 0, top_pairs: [] },
  };
}

describe('After Enter storyModel', () => {
  it('detects call-vs-token inversion, selects polyphonic conductor, and builds deterministic 8-slot signature', () => {
    const summary = makeSummary();
    const highlights = makeHighlights();
    const a = buildAfterEnterModel('snap-1', summary, highlights);
    const b = buildAfterEnterModel('snap-1', summary, highlights);

    expect(a.hasCallVsTokenInversion).toBe(true);
    expect(a.callLeader?.name).toBe('deepseek-v4.1-flash');
    expect(a.ticketCandidates).toHaveLength(3);
    expect(a.ticketCandidates.some((c) => c.isCallHeavyDecoy)).toBe(true);
    expect(a.primaryRole.id).toBe('polyphonic_conductor');
    expect(a.signatureSlots).toHaveLength(8);
    expect(a.signatureSlots).toEqual(b.signatureSlots);
    expect(a.peakVsOtherActiveRatio).toBe(3.7);
  });

  it('keeps the guess order stable on replay and allows the winner in every slot', () => {
    for (const count of [2, 3]) {
      const slots = new Set<number>();
      const summary = makeSummary();
      for (let offset = 0; offset < count; offset += 1) {
        const scoped = {
          ...summary,
          models: summary.models.slice(0, count),
          totals: { ...summary.totals, requests: summary.totals.requests + offset },
        };
        const first = buildAfterEnterModel('first', scoped, null);
        const replay = buildAfterEnterModel('replay', scoped, null);
        const names = first.ticketCandidates.map(({ model }) => model.name);
        expect(names).toEqual(replay.ticketCandidates.map(({ model }) => model.name));
        expect(new Set(names)).toEqual(new Set(scoped.models.map(({ name }) => name)));
        expect(first.ticketCandidates.find(({ isWinner }) => isWinner)?.model.name).toBe(scoped.models[0].name);
        slots.add(first.ticketCandidates.findIndex(({ isWinner }) => isWinner));
      }
      expect(slots).toEqual(new Set(Array.from({ length: count }, (_, i) => i)));
    }
  });

  it('assigns opening_guest cleanly when data is minimal', () => {
    const low = makeSummary({
      totals: {
        ...makeSummary().totals,
        requests: 3,
        total_tokens: 1200,
        active_days: 1,
        longest_streak_days: 1,
        cache_hit_ratio: 0,
        cache_read_tokens: 0,
        long_context_ratio: 0,
        night_share_pct: 0,
      },
      models: [],
    });
    const m = buildAfterEnterModel('snap-low', low, null);
    expect(m.primaryRole.id).toBe('opening_guest');
    expect(m.guessMode).toBe('time_fallback');
  });

  it('packs cross-window overlapping burst traces without fabricating TTFT for carry-in rows', () => {
    const { items, laneCount } = packBurstLanes(
      makeHighlights().peak_minute_burst!.traces,
      new Map([['gemini-4-neon-xhigh', '#38bdf8']])
    );
    expect(items).toHaveLength(2);
    expect(laneCount).toBe(2);
    expect(items[0].continuesBefore).toBe(true);
    expect(items[0].ttftMs).toBe(0);
    expect(items[1].ttftMs).toBe(500);
  });

  it('strictly omits sensitive fields in default public share allowlist projection', () => {
    const model = buildAfterEnterModel('snap-pub', makeSummary(), makeHighlights());
    const projected = projectPublicShare(model, {
      includeTokens: false,
      includeModels: false,
      includeDates: false,
      includePricing: false,
      includeMemoryNote: false,
      customTitle: '',
      memoryNote: 'secret launch night',
      keycapMaterial: 'prism',
      roleTitle: '并行指挥家',
      roleTagline: '32 道光，曾经同时亮起。',
      subRoleTitles: ['回声炼金师'],
      receiptDept: 'CPAMP 并行处理部',
      receiptPunchline: '此票可以报喜，不可报销。',
      language: 'zh-CN',
    });

    expect(projected.publicMetricLine).toBeNull();
    expect(projected.models).toHaveLength(0);
    expect(projected.specialDateText).toBeNull();
    expect(projected.pricingText).toBeNull();
    expect(projected.memoryNote).toBeNull();
    expect(projected.roleTitle).toBe('并行指挥家');
  });

  it('unpacks backend 5-tuple [day_idx, hour, model_idx, tokens, calls] without mixing model_idx into tokens', () => {
    const summary = makeSummary({
      hourly_activity: [
        [348, 9, 0, 200_000_000, 120],
        [348, 13, 2, 1_500_000_000, 800],
        [348, 13, 1, 300_000_000, 150],
        [307, 22, 0, 9_999_999_999, 500],
      ],
    });
    const m = buildAfterEnterModel('snap-tuples', summary, null);
    expect(m.hasPeakDayHourly).toBe(true);
    expect(m.peakDayHourlyBasis).toBe('tokens');
    expect(m.peakDayHourly[9]).toBe(200_000_000);
    expect(m.peakDayHourly[13]).toBe(1_800_000_000);
    expect(m.peakDayHourly[22]).toBe(0);
    expect(m.peakDayHourPeak).toBe(13);
  });

  it('marks hasPeakDayHourly false instead of substituting annual hourly totals when peak-day hourly slices are absent', () => {
    const summary = makeSummary({
      hourly_activity: [[307, 10, 0, 500_000, 10]],
    });
    const m = buildAfterEnterModel('snap-no-hourly', summary, null);
    expect(m.hasPeakDayHourly).toBe(false);
    expect(m.peakDayHourlyBasis).toBeNull();
    expect(m.peakDayHourly.every((v) => v === 0)).toBe(true);
  });
});
