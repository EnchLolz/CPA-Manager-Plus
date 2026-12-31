import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import type { ActivityHour } from '../services/usageMetricsApi';
import {
  averageAtOnce,
  buildHeatDays,
  cacheHitRate,
  describeFailures,
  failureRate,
  formatRate,
  healthByBucket,
  heatLevel,
  heatSteps,
  heatmapStart,
  heatValue,
  latencyMs,
  mergeHours,
  sumHours,
} from './healthModel';
import { buildBuckets, buildUsageRequest } from './usageModel';

const HOUR = 3_600_000;
const hour = (startMs: number, overrides: Partial<ActivityHour> = {}): ActivityHour => ({
  start_ms: startMs,
  calls: 10,
  failures: 1,
  input_tokens: 5,
  cache_read_tokens: 90,
  cache_write_tokens: 5,
  cost: 1,
  cache_savings: 9,
  latency_sum_ms: 20_000,
  latency_samples: 10,
  peak: 3,
  first_token_sum_ms: 5_000,
  first_token_samples: 10,
  ...overrides,
});

beforeAll(() => vi.stubEnv('TZ', 'America/Los_Angeles'));
afterAll(() => vi.unstubAllEnvs());

describe('health totals', () => {
  it('weighs rates by traffic and keeps the highest peak', () => {
    const total = sumHours([
      hour(0),
      hour(HOUR, { calls: 90, failures: 0, peak: 12, input_tokens: 95, cache_read_tokens: 0 }),
    ]);
    expect(failureRate(total)).toBe(0.01);
    expect(cacheHitRate(total)).toBe(0.45);
    expect(latencyMs(total)).toBe(2000);
    expect(total.peak).toBe(12);
    // 40 seconds of requests over 20 seconds: two were running on average.
    expect(averageAtOnce(total, 20_000)).toBe(2);
  });

  it('knows no rate where nothing ran', () => {
    const none = sumHours([]);
    expect([cacheHitRate(none), failureRate(none), latencyMs(none)]).toEqual([null, null, null]);
    expect(heatValue(none, 'requests')).toBeNull();
  });

  it('fills every bucket of the range', () => {
    const now = new Date(2026, 11, 31, 14, 30).getTime();
    const request = buildUsageRequest('7d', now);
    const buckets = buildBuckets('7d', request);
    const points = healthByBucket(
      [hour(new Date(2026, 11, 31, 12).getTime()), hour(new Date(2026, 11, 31, 13).getTime())],
      buckets,
      '7d'
    );
    expect(points).toHaveLength(buckets.length);
    expect(points[points.length - 1].calls).toBe(20);
    expect(points.slice(0, -1).every((p) => p.calls === 0)).toBe(true);
  });
});

describe('mergeHours', () => {
  it('replaces reloaded hours and drops the ones that left the window', () => {
    const merged = mergeHours(
      [hour(0), hour(HOUR), hour(2 * HOUR), hour(3 * HOUR)],
      [hour(2 * HOUR, { calls: 11 }), hour(4 * HOUR)],
      2 * HOUR,
      HOUR
    );
    expect(merged.map((h) => [h.start_ms / HOUR, h.calls])).toEqual([
      [1, 10],
      [2, 11],
      [4, 10],
    ]);
  });
});

describe('heat map', () => {
  it('puts hours in two-hour cells of local time and leaves the future out', () => {
    const now = new Date(2026, 11, 31, 14, 30).getTime();
    const days = buildHeatDays(
      [hour(new Date(2026, 11, 30, 9).getTime()), hour(new Date(2026, 11, 30, 8).getTime())],
      now,
      2
    );
    expect(days[0].dayMs).toBe(heatmapStart(now, 2));
    expect(days[0].cells).toHaveLength(12);
    expect(days[0].cells[4]?.health.calls).toBe(20);
    expect(days[1].cells.map((cell) => cell !== null)).toEqual([
      ...Array<boolean>(8).fill(true),
      ...Array<boolean>(4).fill(false),
    ]);
  });

  it('keeps cells in place across a daylight saving change', () => {
    // 2026-11-01 has 25 hours in Los Angeles.
    const now = new Date(2026, 10, 2, 23).getTime();
    const days = buildHeatDays([hour(new Date(2026, 10, 1, 22).getTime())], now, 2);
    expect(days[0].cells[11]?.health.calls).toBe(10);
    expect(new Date(days[1].dayMs).getHours()).toBe(0);
  });

  it('splits counts by how common they are', () => {
    const steps = heatSteps([1, 4, 20, 110, 700, 1800, 3600, 14_600], 'requests');
    expect([...steps].sort((a, b) => a - b)).toEqual(steps);
    expect(heatLevel(1, steps, 'requests')).toBe(1);
    expect(heatLevel(14_600, steps, 'requests')).toBe(steps.length + 1);
    expect(heatSteps([], 'requests')).toEqual([]);
    expect(heatSteps([1, 1, 1], 'peak')).toEqual([]);
  });

  it('gives a rate the same color whatever else is on screen', () => {
    const steps = heatSteps([], 'failures');
    expect([0, 0.005, 0.02, 0.05, 0.2, 0.6].map((v) => heatLevel(v, steps, 'failures'))).toEqual([
      0, 0, 1, 2, 3, 4,
    ]);
  });
});

describe('describeFailures', () => {
  it('names statuses and lists the most common reason first', () => {
    expect(
      describeFailures([
        { status: 400, count: 5 },
        { status: 429, count: 4 },
        { status: 502, count: 3 },
        { status: 500, count: 3 },
        { status: 0, count: 1 },
      ])
    ).toEqual([
      { label: 'Provider error', value: 6 },
      { label: 'Rejected request', value: 5 },
      { label: 'Rate limited', value: 4 },
      { label: 'Other', value: 1 },
    ]);
  });
});

describe('formatRate', () => {
  it('never hides an exception behind a round number', () => {
    expect([null, 0, 0.0004, 0.0123, 0.99996, 1].map(formatRate)).toEqual([
      '-',
      '0%',
      '<0.1%',
      '1.2%',
      '99.9%',
      '100%',
    ]);
  });
});
