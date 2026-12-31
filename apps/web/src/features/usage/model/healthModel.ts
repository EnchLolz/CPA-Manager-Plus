/**
 * Health model (personal fork): turns hourly activity into the heat map and the
 * health panels of the Usage page. Pure functions, no React.
 */
import type { ActivityHour, FailureReason } from '../services/usageMetricsApi';
import { bucketStart, type UsageRange } from './usageModel';

const HOUR = 3_600_000;
/** Hours per heat map cell: 12 rows a day keep a quarter's cells square on a desktop. */
export const CELL_HOURS = 2;
export const HEATMAP_DAYS = 90;

export interface Health {
  calls: number;
  failures: number;
  inputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  cost: number;
  cacheSavings: number;
  latencySumMs: number;
  latencySamples: number;
  firstTokenSumMs: number;
  firstTokenSamples: number;
  /** Most requests running at the same moment. */
  peak: number;
}

export const sumHours = (hours: readonly ActivityHour[]): Health => {
  const total: Health = {
    calls: 0,
    failures: 0,
    inputTokens: 0,
    cacheReadTokens: 0,
    cacheWriteTokens: 0,
    cost: 0,
    cacheSavings: 0,
    latencySumMs: 0,
    latencySamples: 0,
    firstTokenSumMs: 0,
    firstTokenSamples: 0,
    peak: 0,
  };
  for (const hour of hours) {
    total.calls += hour.calls;
    total.failures += hour.failures;
    total.inputTokens += hour.input_tokens;
    total.cacheReadTokens += hour.cache_read_tokens;
    total.cacheWriteTokens += hour.cache_write_tokens;
    total.cost += hour.cost;
    total.cacheSavings += hour.cache_savings;
    total.latencySumMs += hour.latency_sum_ms;
    total.latencySamples += hour.latency_samples;
    total.firstTokenSumMs += hour.first_token_sum_ms;
    total.firstTokenSamples += hour.first_token_samples;
    total.peak = Math.max(total.peak, hour.peak);
  }
  return total;
};

const ratio = (part: number, whole: number): number | null => (whole > 0 ? part / whole : null);

/** Share of prompt tokens that came from the cache. */
export const cacheHitRate = (h: Health): number | null =>
  ratio(h.cacheReadTokens, h.inputTokens + h.cacheReadTokens + h.cacheWriteTokens);
export const failureRate = (h: Health): number | null => ratio(h.failures, h.calls);
export const latencyMs = (h: Health): number | null => ratio(h.latencySumMs, h.latencySamples);
export const firstTokenMs = (h: Health): number | null =>
  ratio(h.firstTokenSumMs, h.firstTokenSamples);
/** Requests running at any moment, averaged over the whole period. */
export const averageAtOnce = (h: Health, periodMs: number): number =>
  periodMs > 0 ? h.latencySumMs / periodMs : 0;

/** Newer hours replace the ones already loaded; hours before `fromMs` are dropped. */
export const mergeHours = (
  current: readonly ActivityHour[],
  update: readonly ActivityHour[],
  updateFromMs: number,
  fromMs: number
): ActivityHour[] => [
  ...current.filter((hour) => hour.start_ms >= fromMs && hour.start_ms < updateFromMs),
  // A zone half an hour off starts the update inside an hour that is already complete.
  ...update.filter((hour) => hour.start_ms >= updateFromMs),
];

const groupBy = (hours: readonly ActivityHour[], keyOf: (startMs: number) => number) => {
  const groups = new Map<number, ActivityHour[]>();
  for (const hour of hours) {
    const key = keyOf(hour.start_ms);
    const group = groups.get(key);
    if (group) group.push(hour);
    else groups.set(key, [hour]);
  }
  return groups;
};

/** One entry per plotted bucket, including the ones without any requests. */
export const healthByBucket = (
  hours: readonly ActivityHour[],
  buckets: readonly number[],
  range: UsageRange
): Health[] => {
  const groups = groupBy(hours, (ms) => bucketStart(ms, range));
  return buckets.map((bucket) => sumHours(groups.get(bucket) ?? []));
};

export type HeatMetric = 'requests' | 'peak' | 'cache' | 'failures';

export interface HeatCell {
  startMs: number;
  endMs: number;
  health: Health;
}

export interface HeatDay {
  dayMs: number;
  /** First hour of the day first. Null for cells still to come. */
  cells: Array<HeatCell | null>;
}

const localDay = (ms: number, hour = 0): Date => {
  const date = new Date(ms);
  date.setHours(hour, 0, 0, 0);
  return date;
};

/** The start of the first heat map day, in local time. */
export const heatmapStart = (nowMs: number, days = HEATMAP_DAYS): number => {
  const date = localDay(nowMs);
  date.setDate(date.getDate() - (days - 1));
  return date.getTime();
};

/** Days ending today, oldest first, each cut into cells of local time. */
export const buildHeatDays = (
  hours: readonly ActivityHour[],
  nowMs: number,
  days: number
): HeatDay[] => {
  const cellOf = (ms: number) => {
    const hour = new Date(ms).getHours();
    return localDay(ms, hour - (hour % CELL_HOURS)).getTime();
  };
  const groups = groupBy(hours, cellOf);
  return Array.from({ length: days }, (_, i) => {
    const day = new Date(heatmapStart(nowMs, days - i));
    const cells = Array.from({ length: 24 / CELL_HOURS }, (_, c) => {
      const startMs = localDay(day.getTime(), c * CELL_HOURS).getTime();
      if (startMs > nowMs) return null;
      return {
        startMs,
        endMs: localDay(day.getTime(), (c + 1) * CELL_HOURS).getTime(),
        health: sumHours(groups.get(startMs) ?? []),
      };
    });
    return { dayMs: day.getTime(), cells };
  });
};

/** Null when nothing ran, which is not the same as zero. */
export const heatValue = (health: Health, metric: HeatMetric): number | null => {
  if (metric === 'requests') return health.calls || null;
  if (metric === 'peak') return health.peak || null;
  return metric === 'cache' ? cacheHitRate(health) : failureRate(health);
};

export const HEAT_LEVELS = 5;
/** Rates have a meaning of their own, so the same color is the same rate every day. */
const RATE_STEPS: Record<'cache' | 'failures', number[]> = {
  cache: [0.5, 0.8, 0.9, 0.95],
  failures: [0.01, 0.03, 0.1, 0.25],
};

const roundStep = (value: number): number => {
  if (value < 10) return value;
  // Down, so the value itself still reaches the step.
  const unit = 10 ** Math.floor(Math.log10(value)) / 2;
  return Math.floor(value / unit) * unit;
};

/**
 * Lower bounds of level 2 and up. Counts are split by how common they are, since
 * one burst of thousands would otherwise leave every normal hour looking empty.
 */
export const heatSteps = (values: readonly number[], metric: HeatMetric): number[] => {
  if (metric === 'cache' || metric === 'failures') return RATE_STEPS[metric];
  const sorted = [...values].sort((a, b) => a - b);
  if (sorted.length === 0) return [];
  const steps = [0.25, 0.5, 0.75, 0.93].map((q) =>
    roundStep(sorted[Math.min(sorted.length - 1, Math.floor(q * sorted.length))])
  );
  return steps.filter((step, i) => step > (i === 0 ? 1 : steps[i - 1]));
};

/** 1 to 5, or for failures 0 to 4: a stray failure among hundreds is a normal hour. */
export const heatLevel = (value: number, steps: readonly number[], metric: HeatMetric): number =>
  (metric === 'failures' ? 0 : 1) + steps.filter((step) => value >= step).length;

const REASONS: Array<{ label: string; matches: (status: number) => boolean }> = [
  { label: 'Rate limited', matches: (s) => s === 429 },
  { label: 'Rejected request', matches: (s) => s === 400 || s === 404 || s === 413 || s === 422 },
  { label: 'Provider error', matches: (s) => s >= 500 },
  { label: 'Cancelled', matches: (s) => s === 499 },
  { label: 'Timed out', matches: (s) => s === 408 },
  { label: 'Sign-in or plan', matches: (s) => s === 401 || s === 402 || s === 403 },
];

/** HTTP statuses in words, most common first. */
export const describeFailures = (
  reasons: readonly FailureReason[]
): Array<{ label: string; value: number }> => {
  const totals = new Map<string, number>();
  for (const { status, count } of reasons) {
    const label = REASONS.find((reason) => reason.matches(status))?.label ?? 'Other';
    totals.set(label, (totals.get(label) ?? 0) + count);
  }
  return Array.from(totals, ([label, value]) => ({ label, value })).sort(
    (a, b) => b.value - a.value || a.label.localeCompare(b.label)
  );
};

export const formatRate = (rate: number | null): string => {
  if (rate === null) return '-';
  const percent = rate * 100;
  if (percent > 0 && percent < 0.1) return '<0.1%';
  // Never round a rate with exceptions to a clean 100%.
  if (percent < 100 && percent > 99.9) return '99.9%';
  return `${Number(percent.toFixed(1))}%`;
};

export const formatCell = (cell: HeatCell, locale: string): string => {
  const hour = (ms: number) => new Date(ms).toLocaleTimeString(locale, { hour: 'numeric' });
  const day = new Date(cell.startMs).toLocaleDateString(locale, {
    weekday: 'short',
    month: 'short',
    day: 'numeric',
  });
  return `${day}, ${hour(cell.startMs)} to ${hour(cell.endMs)}`;
};

export const ACTIVITY_REFRESH_HOURS = 48;
export const activityRefreshFrom = (nowMs: number): number =>
  Math.floor(nowMs / HOUR) * HOUR - ACTIVITY_REFRESH_HOURS * HOUR;
