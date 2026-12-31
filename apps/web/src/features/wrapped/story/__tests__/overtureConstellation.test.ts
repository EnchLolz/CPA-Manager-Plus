import { describe, expect, it } from 'vitest';
import type { AfterEnterModel } from '../storyModel';
import {
  buildOvertureMedallions,
  buildOvertureShards,
  pickBalancedMedallionSlots,
  pickBalancedShardSlots,
} from '../overtureConstellation';

function makeModel(overrides: Partial<AfterEnterModel> = {}): AfterEnterModel {
  return {
    snapshotId: 'snap-test',
    year: 2026,
    timezone: 'Asia/Shanghai',
    isInstanceScope: true,
    scopeLabel: 'instance',
    hasData: true,
    isPartialYear: false,
    isPartialCoverage: false,
    firstDate: '2026-01-01',
    lastDate: '2026-12-31',
    activeDays: 50,
    longestStreakDays: 14,
    totalTokens: 53_460_000_000,
    totalRequests: 321_366,
    distinctModels: 12,
    cacheReadTokens: 49_700_000_000,
    cacheHitRatio: 0.93,
    regularOutputTokens: 2_800_000_000,
    reasoningTokens: 660_000_000,
    longContextRatio: 0.3,
    avgDailyTokens: 1_069_200_000,
    peakDayDate: '2026-12-15',
    peakDayTokens: 3_750_000_000,
    peakDaySharePct: 7.0,
    peakVsOtherActiveRatio: 3.7,
    peakDayHourly: new Array(24).fill(0),
    hasPeakDayHourly: true,
    peakDayHourlyBasis: 'tokens',
    peakDayHourPeak: 13,
    peakDayDominantModel: 'gemini-4-neon-xhigh',
    peakDayClues: {
      topClientLabel: 'OMP',
      peakWindowLabel: '13:00–15:00',
      topModels: ['gemini-4-neon-xhigh'],
      calls: 19_855,
    },
    hourlyTotals: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 100, 200, 500, 900, 400, 0, 0, 0, 0, 0, 0, 0, 0, 0],
    nightSharePct: 12,
    weekendSharePct: 24,
    cityTowers: [],
    models: [
      {
        name: 'gemini-4-neon-xhigh',
        tokens: 15_730_000_000,
        calls: 78_482,
        share_pct: 29.4,
        estimated_cost_usd: 0,
        unpriced_requests: 0,
        long_context_tokens: 0,
      },
      {
        name: 'gemini-4-hydrogen-xhigh',
        tokens: 11_330_000_000,
        calls: 51_200,
        share_pct: 21.2,
        estimated_cost_usd: 0,
        unpriced_requests: 0,
        long_context_tokens: 0,
      },
      {
        name: 'deepseek-v4.1-flash',
        tokens: 9_950_000_000,
        calls: 42_100,
        share_pct: 18.6,
        estimated_cost_usd: 0,
        unpriced_requests: 0,
        long_context_tokens: 0,
      },
    ],
    topModel: null,
    topClients: [
      { category: 'omp', label: 'OMP', calls: 120_000, tokens: 20_000_000_000, sharePct: 37.3 },
      { category: 'codex-cli', label: 'Codex CLI', calls: 474, tokens: 80_000_000, sharePct: 0.1 },
    ],
    ticketCandidates: [],
    guessMode: 'trio',
    hasCallVsTokenInversion: false,
    callLeader: null,
    peakConcurrency: 32,
    peakConcurrencyAtMs: Date.UTC(2026, 11, 15, 5, 0, 0),
    burstWindowStartMs: 0,
    burstWindowEndMs: 0,
    burstStartedCount: 0,
    burstOverlappingCount: 0,
    burstSampled: false,
    burstTruncated: false,
    burstTracks: [],
    burstLaneCount: 0,
    pricingAvailable: true,
    pricingCoveragePct: 100,
    estimatedCostUsd: 0,
    estimatedCacheSavingUsd: 0,
    unpricedRequests: 0,
    receiptDeptKey: 'dept',
    receiptStampKey: 'stamp',
    primaryRole: {
      id: 'scroll_architect',
      enSubtitle: 'SCROLL ARCHITECT',
      accentHex: '#3b82f6',
      secondaryHex: '#93c5fd',
      evidenceMetric: '',
      score: 100,
    },
    subRoles: [],
    allQualifiedRoles: [],
    signatureSlots: [],
    rawTruncatedByRetention: false,
    incompleteDaysCount: 0,
    ...overrides,
  };
}

const mockT = (key: string, params?: Record<string, string | number>) => {
  if (!params) return key;
  return `${key}:${Object.entries(params)
    .map(([k, v]) => `${k}=${v}`)
    .join(',')}`;
};

const baseCtx = {
  lang: 'zh-CN',
  t: mockT,
  formatMonthDay: (d: string) => d,
  getDayPeriodKey: (h: number): 'dawn' | 'morning' | 'afternoon' | 'night' =>
    h < 6 ? 'dawn' : h < 12 ? 'morning' : h < 18 ? 'afternoon' : 'night',
};

describe('overtureConstellation', () => {
  it('balances outer shard slots across both upper and lower halves for any count >= 2', () => {
    for (let n = 2; n <= 8; n += 1) {
      const slots = pickBalancedShardSlots(n);
      expect(slots).toHaveLength(n);
      const hasUpper = slots.some((s) => s.yPct < 50);
      const hasLower = slots.some((s) => s.yPct > 50);
      expect(hasUpper).toBe(true);
      expect(hasLower).toBe(true);
    }
    for (let m = 2; m <= 6; m += 1) {
      const slots = pickBalancedMedallionSlots(m);
      expect(slots).toHaveLength(m);
      expect(slots.some((s) => s.yPct < 50)).toBe(true);
      expect(slots.some((s) => s.yPct > 50)).toBe(true);
    }
  });

  it('preserves all 8 canonical shards on rich annual snapshots without invoking fallback dimensions', () => {
    const shards = buildOvertureShards(makeModel(), baseCtx);
    expect(shards.map((s) => s.id)).toEqual([
      'model-gemini-4-neon-xhigh',
      'total-tokens',
      'peak-day',
      'peak-concurrency',
      'cache-reuse',
      'model-gemini-4-hydrogen-xhigh',
      'model-deepseek-v4.1-flash',
      'requests-days',
    ]);
  });

  it('handles 1-day, 1-model, no-cache, no-concurrency snapshots with honest copy and balanced fallback dimensions', () => {
    const sparse = makeModel({
      activeDays: 1,
      longestStreakDays: 1,
      totalTokens: 42_000,
      totalRequests: 18,
      distinctModels: 1,
      cacheReadTokens: 0,
      cacheHitRatio: 0,
      regularOutputTokens: 12_000,
      reasoningTokens: 3_000,
      peakConcurrency: 1,
      peakDayTokens: 42_000,
      peakDayClues: { topClientLabel: 'other', peakWindowLabel: '13:00–15:00', topModels: ['claude-sonnet-4'], calls: 18 },
      topClients: [],
      models: [
        {
          name: 'claude-sonnet-4',
          tokens: 42_000,
          calls: 18,
          share_pct: 100,
          estimated_cost_usd: 0,
          unpriced_requests: 0,
          long_context_tokens: 0,
        },
      ],
    });

    const shards = buildOvertureShards(sparse, baseCtx);
    // 4 primary (model, total-tokens, peak-day, requests-days) + 2 real fallbacks (favorite-hour, reasoning-tokens)
    expect(shards).toHaveLength(6);
    const peakShard = shards.find((s) => s.id === 'peak-day');
    expect(peakShard?.label).toContain('wrapped_story.overture_shard_single_day');
    expect(peakShard?.label).not.toContain('wrapped_story.scale_peak_day');

    const reqShard = shards.find((s) => s.id === 'requests-days');
    expect(reqShard?.localHint).not.toContain('overture_hint_daily_avg');

    // Balanced across upper and lower halves
    expect(shards.some((s) => s.yPct > 70)).toBe(true);
    expect(shards.some((s) => s.yPct < 25)).toBe(true);

    // Generic 'other' client must not leak into brand medallions
    const meds = buildOvertureMedallions(sparse, 'zh-CN', mockT);
    expect(meds.map((m) => m.id)).toEqual(['claude']);
  });

  it('never renders false zero token shards when legacy records have requests only (totalTokens === 0)', () => {
    const legacy = makeModel({
      activeDays: 3,
      longestStreakDays: 2,
      totalTokens: 0,
      totalRequests: 25,
      distinctModels: 1,
      cacheReadTokens: 0,
      regularOutputTokens: 0,
      reasoningTokens: 0,
      peakDayTokens: 0,
      peakConcurrency: 1,
      hourlyTotals: new Array(24).fill(0),
      peakDayClues: { topClientLabel: '', peakWindowLabel: '10:00–12:00', topModels: ['gpt-5'], calls: 12 },
      topClients: [],
      models: [
        {
          name: 'gpt-5',
          tokens: 0,
          calls: 25,
          share_pct: 0,
          estimated_cost_usd: 0,
          unpriced_requests: 0,
          long_context_tokens: 0,
        },
      ],
    });

    const shards = buildOvertureShards(legacy, baseCtx);
    expect(shards.find((s) => s.id === 'total-tokens')).toBeUndefined();
    expect(shards.find((s) => s.id === 'cache-reuse')).toBeUndefined();
    const modelShard = shards.find((s) => s.id === 'model-gpt-5');
    expect(modelShard?.label).toContain('25');
    expect(modelShard?.label).not.toContain('0.0%');
    const peakShard = shards.find((s) => s.id === 'peak-day');
    expect(peakShard?.label).toContain('12');
    // Balanced 4-corner layout (model, peak-day, requests-days, longest-streak)
    expect(shards).toHaveLength(4);
    expect(shards.filter((s) => s.yPct < 50)).toHaveLength(2);
    expect(shards.filter((s) => s.yPct > 50)).toHaveLength(2);
  });
});
