import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import type { UsageRow } from '../services/usageMetricsApi';
import {
  bucketStart,
  buildBuckets,
  buildBucketUsage,
  buildModelUsage,
  buildProviderUsage,
  buildUsageRequest,
  formatCost,
  formatCount,
  formatShare,
  formatSuccessRate,
  missingPrices,
  providerOfModel,
  requestsPerDay,
  sumRows,
  USAGE_RANGES,
} from './usageModel';

const row = (overrides: Partial<UsageRow>): UsageRow => ({
  bucket_ms: 0,
  model: 'claude-opus-5-6',
  fast: false,
  calls: 1,
  failures: 0,
  input_tokens: 10,
  cache_read_tokens: 20,
  cache_write_tokens: 5,
  output_tokens: 15,
  reasoning_tokens: 4,
  latency_sum_ms: 1000,
  latency_samples: 1,
  cost: 1,
  input_cost: 0.25,
  cache_read_cost: 0.25,
  cache_write_cost: 0.25,
  output_cost: 0.25,
  cache_savings: 2,
  fast_premium: 0,
  ...overrides,
});

describe('usage model', () => {
  let now = 0;
  beforeAll(() => {
    vi.stubEnv('TZ', 'America/Los_Angeles');
    now = new Date(2026, 11, 31, 12, 20).getTime();
  });
  afterAll(() => vi.unstubAllEnvs());

  it('covers whole buckets that end with the current one', () => {
    const sizes = USAGE_RANGES.map((range) => {
      const request = buildUsageRequest(range, now);
      const buckets = buildBuckets(range, request);
      expect(buckets[0]).toBe(request.fromMs);
      expect(buckets[buckets.length - 1]).toBe(bucketStart(now, range));
      return buckets.length;
    });
    // 6 full days of four 6-hour buckets, plus 3 so far today.
    expect(sizes).toEqual([24, 27, 30, 90]);
  });

  it('keeps every bucket on the local clock across a daylight saving change', () => {
    const afterChange = new Date(2026, 10, 4, 9).getTime();
    for (const range of ['7d', '30d'] as const) {
      const buckets = buildBuckets(range, buildUsageRequest(range, afterChange));
      for (const bucket of buckets) expect(bucketStart(bucket, range)).toBe(bucket);
      expect(new Set(buckets).size).toBe(buckets.length);
    }
  });

  it('plots every row, so the series add up to the total', () => {
    for (const range of USAGE_RANGES) {
      const request = buildUsageRequest(range, now);
      const buckets = buildBuckets(range, request);
      const rows = [
        row({ bucket_ms: request.fromMs }),
        row({ bucket_ms: bucketStart(now, range), model: 'gpt-6.3-astra', cost: 3 }),
        row({ bucket_ms: bucketStart(now, range), model: 'kimi-k3', cost: 5 }),
      ];
      const providers = buildProviderUsage(rows, buckets, range);
      expect(providers.map((p) => p.provider)).toEqual(['claude', 'codex', 'other']);
      const plotted = providers.flatMap((p) => p.series.cost).reduce((a, b) => a + b, 0);
      expect(plotted).toBe(sumRows(rows).cost);
    }
  });

  it('always lists Claude and Codex, and others only when used', () => {
    expect(buildProviderUsage([], [0], '24h').map((p) => p.provider)).toEqual(['claude', 'codex']);
  });

  it('assigns models to providers', () => {
    const cases = {
      'claude-opus-5-6': 'claude',
      'anthropic/claude-haiku-5-5': 'claude',
      'gpt-6.3-astra': 'codex',
      'openai/gpt-6-luna': 'codex',
      'o4-mini': 'codex',
      'gemini-4-neon': 'other',
      'kimi-k3': 'other',
    };
    for (const [model, provider] of Object.entries(cases)) {
      expect(providerOfModel(model), model).toBe(provider);
    }
  });

  it('merges speeds, ranks by the chosen metric and marks missing prices', () => {
    const rows = [
      row({ cost: 2 }),
      row({ fast: true, cost: 4, fast_premium: 2 }),
      row({ model: 'gpt-6.3-astra', cost: 0, cache_read_tokens: 900 }),
      row({
        model: 'failed-only',
        cost: 0,
        input_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        output_tokens: 0,
      }),
    ];
    const byCost = buildModelUsage(rows, 'cost');
    expect(byCost.map((m) => [m.model, m.unpriced])).toEqual([
      ['claude-opus-5-6', false],
      ['gpt-6.3-astra', true],
      ['failed-only', false],
    ]);
    expect(byCost[0].totals).toMatchObject({ calls: 2, cost: 6, fastCost: 4, fastPremium: 2 });
    expect(buildModelUsage(rows, 'tokens')[0].model).toBe('gpt-6.3-astra');
  });

  it('warns about missing prices only when they change the total', () => {
    const priced = row({ cache_read_tokens: 10_000 });
    const tiny = row({ model: 'gpt-new', cost: 0 });
    const large = row({ model: 'gpt-new', cost: 0, cache_read_tokens: 5_000 });
    expect(missingPrices(buildModelUsage([priced, tiny], 'cost'))).toBe(0);
    expect(missingPrices(buildModelUsage([priced, large], 'cost'))).toBe(1);
    expect(missingPrices([])).toBe(0);
  });

  it('lists buckets newest first', () => {
    const request = buildUsageRequest('24h', now);
    const rows = [row({ bucket_ms: request.fromMs }), row({ bucket_ms: bucketStart(now, '24h') })];
    expect(buildBucketUsage(rows, '24h').map((b) => b.bucketMs)).toEqual([
      rows[1].bucket_ms,
      rows[0].bucket_ms,
    ]);
  });

  it('averages requests over the days covered, never over less than one', () => {
    const totals = sumRows([row({ calls: 600 })]);
    const day = 86_400_000;
    expect(requestsPerDay(totals, { fromMs: 0, toMs: 6 * day, granularity: 'day' })).toBe(100);
    expect(requestsPerDay(totals, { fromMs: 0, toMs: day / 2, granularity: 'hour' })).toBe(600);
  });

  it('formats values without misleading rounding', () => {
    expect(
      [1_090_000_000, 414_000_000, 23_800_000, 3_500_000, 999_999, 812, 0].map(formatCount)
    ).toEqual(['1.09B', '414M', '23.8M', '3.50M', '1.00M', '812', '0']);
    expect([768.89, 7805.58, 32189.35, 0.001, 0].map(formatCost)).toEqual([
      '$768.89',
      '$7,805.58',
      '$32,189',
      '<$0.01',
      '$0.00',
    ]);
    expect([formatShare(1, 3), formatShare(1, 100_000), formatShare(0, 0)]).toEqual([
      '33.3%',
      '<0.1%',
      '0%',
    ]);
    expect([1, 0.99999, 0.982, null].map(formatSuccessRate)).toEqual([
      '100%',
      '99.9%',
      '98.2%',
      '-',
    ]);
  });
});
