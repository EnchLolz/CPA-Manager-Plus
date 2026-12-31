/**
 * Usage page model (personal fork): turns server rows into the totals, series
 * and breakdowns the page shows. Pure functions, no React.
 */
import type { UsageRequest, UsageRow } from '../services/usageMetricsApi';

export type UsageRange = '24h' | '7d' | '30d' | '90d';
export type UsageMetric = 'cost' | 'tokens' | 'requests';
export type UsageProvider = 'claude' | 'codex' | 'other';

export const USAGE_RANGES: UsageRange[] = ['24h', '7d', '30d', '90d'];
export const USAGE_PROVIDERS: UsageProvider[] = ['claude', 'codex', 'other'];

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const RANGE_DAYS: Record<UsageRange, number> = { '24h': 1, '7d': 7, '30d': 30, '90d': 90 };
/** Hours per plotted point, where one per hour would be too many to read. */
const WEEK_BUCKET_HOURS = 6;

const localHour = (ms: number, hour?: number): number => {
  const date = new Date(ms);
  date.setHours(hour ?? date.getHours(), 0, 0, 0);
  return date.getTime();
};

/** The start of the plotted bucket that contains a moment, in local time. */
export const bucketStart = (ms: number, range: UsageRange): number => {
  if (range === '24h') return localHour(ms);
  if (range === '7d') {
    const hour = new Date(ms).getHours();
    return localHour(ms, hour - (hour % WEEK_BUCKET_HOURS));
  }
  return localHour(ms, 0);
};

/** Whole buckets ending with the current one: 24 hours, or 7, 30 or 90 days. */
export const buildUsageRequest = (range: UsageRange, nowMs: number): UsageRequest => {
  if (range === '24h') {
    return { fromMs: localHour(nowMs) - 23 * HOUR, toMs: nowMs, granularity: 'hour' };
  }
  const from = new Date(localHour(nowMs, 0));
  from.setDate(from.getDate() - (RANGE_DAYS[range] - 1));
  return {
    fromMs: from.getTime(),
    toMs: nowMs,
    granularity: range === '7d' ? 'hour' : 'day',
  };
};

/** Every plotted bucket, including the ones without any requests. */
export const buildBuckets = (range: UsageRange, request: UsageRequest): number[] => {
  const buckets: number[] = [];
  let current = bucketStart(request.fromMs, range);
  while (current < request.toMs) {
    buckets.push(current);
    const next = new Date(current);
    if (range === '24h') {
      current += HOUR;
      continue;
    }
    // Calendar steps, so a daylight saving change cannot shift later buckets.
    if (range === '7d') next.setHours(next.getHours() + WEEK_BUCKET_HOURS);
    else next.setDate(next.getDate() + 1);
    current = next.getTime();
  }
  return buckets;
};

export const providerOfModel = (model: string): UsageProvider => {
  const name = model.toLowerCase();
  if (name.includes('claude')) return 'claude';
  if (/^(gpt|chatgpt|codex|o\d)/.test(name.split('/').pop() ?? '')) return 'codex';
  return 'other';
};

export interface UsageTotals {
  calls: number;
  failures: number;
  inputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  outputTokens: number;
  reasoningTokens: number;
  tokens: number;
  latencySumMs: number;
  latencySamples: number;
  cost: number;
  inputCost: number;
  cacheReadCost: number;
  cacheWriteCost: number;
  outputCost: number;
  cacheSavings: number;
  fastCost: number;
  fastPremium: number;
}

export const sumRows = (rows: readonly UsageRow[]): UsageTotals => {
  const total: UsageTotals = {
    calls: 0,
    failures: 0,
    inputTokens: 0,
    cacheReadTokens: 0,
    cacheWriteTokens: 0,
    outputTokens: 0,
    reasoningTokens: 0,
    tokens: 0,
    latencySumMs: 0,
    latencySamples: 0,
    cost: 0,
    inputCost: 0,
    cacheReadCost: 0,
    cacheWriteCost: 0,
    outputCost: 0,
    cacheSavings: 0,
    fastCost: 0,
    fastPremium: 0,
  };
  for (const row of rows) {
    total.calls += row.calls;
    total.failures += row.failures;
    total.inputTokens += row.input_tokens;
    total.cacheReadTokens += row.cache_read_tokens;
    total.cacheWriteTokens += row.cache_write_tokens;
    total.outputTokens += row.output_tokens;
    total.reasoningTokens += row.reasoning_tokens;
    total.latencySumMs += row.latency_sum_ms;
    total.latencySamples += row.latency_samples;
    total.cost += row.cost;
    total.inputCost += row.input_cost;
    total.cacheReadCost += row.cache_read_cost;
    total.cacheWriteCost += row.cache_write_cost;
    total.outputCost += row.output_cost;
    total.cacheSavings += row.cache_savings;
    if (row.fast) total.fastCost += row.cost;
    total.fastPremium += row.fast_premium;
  }
  total.tokens =
    total.inputTokens + total.cacheReadTokens + total.cacheWriteTokens + total.outputTokens;
  return total;
};

export const metricValue = (totals: UsageTotals, metric: UsageMetric): number =>
  metric === 'cost' ? totals.cost : metric === 'tokens' ? totals.tokens : totals.calls;

const groupRows = <K>(rows: readonly UsageRow[], keyOf: (row: UsageRow) => K) => {
  const groups = new Map<K, UsageRow[]>();
  for (const row of rows) {
    const key = keyOf(row);
    const group = groups.get(key);
    if (group) group.push(row);
    else groups.set(key, [row]);
  }
  return groups;
};

export interface ProviderUsage {
  provider: UsageProvider;
  totals: UsageTotals;
  /** One value per bucket for each metric. */
  series: Record<UsageMetric, number[]>;
}

/** Claude and Codex always show; everything else only once it has requests. */
export const buildProviderUsage = (
  rows: readonly UsageRow[],
  buckets: readonly number[],
  range: UsageRange
): ProviderUsage[] => {
  const byProvider = groupRows(rows, (row) => providerOfModel(row.model));
  return USAGE_PROVIDERS.filter((p) => p !== 'other' || byProvider.has(p)).map((provider) => {
    const own = byProvider.get(provider) ?? [];
    const byBucket = groupRows(own, (row) => bucketStart(row.bucket_ms, range));
    const perBucket = buckets.map((bucket) => sumRows(byBucket.get(bucket) ?? []));
    return {
      provider,
      totals: sumRows(own),
      series: {
        cost: perBucket.map((t) => t.cost),
        tokens: perBucket.map((t) => t.tokens),
        requests: perBucket.map((t) => t.calls),
      },
    };
  });
};

export interface ModelUsage {
  model: string;
  provider: UsageProvider;
  totals: UsageTotals;
  /** Tokens were used but no price is known, so its cost is missing, not zero. */
  unpriced: boolean;
}

export const buildModelUsage = (rows: readonly UsageRow[], metric: UsageMetric): ModelUsage[] =>
  Array.from(groupRows(rows, (row) => row.model))
    .map(([model, own]) => {
      const totals = sumRows(own);
      return {
        model: model || 'Unknown model',
        provider: providerOfModel(model),
        totals,
        unpriced: totals.tokens > 0 && totals.cost === 0,
      };
    })
    .sort(
      (a, b) =>
        metricValue(b.totals, metric) - metricValue(a.totals, metric) ||
        b.totals.tokens - a.totals.tokens ||
        a.model.localeCompare(b.model)
    );

/**
 * How many models lack a price, or 0 when together they are under 1% of all
 * tokens and the total cost is close enough without them.
 */
export const missingPrices = (models: readonly ModelUsage[]): number => {
  const unpriced = models.filter((model) => model.unpriced);
  const tokens = (list: readonly ModelUsage[]) => list.reduce((n, m) => n + m.totals.tokens, 0);
  return tokens(unpriced) >= tokens(models) * 0.01 ? unpriced.length : 0;
};

export interface BucketUsage {
  bucketMs: number;
  totals: UsageTotals;
}

/** Newest first, without the buckets nothing happened in. */
export const buildBucketUsage = (rows: readonly UsageRow[], range: UsageRange): BucketUsage[] =>
  Array.from(groupRows(rows, (row) => bucketStart(row.bucket_ms, range)))
    .map(([bucketMs, own]) => ({ bucketMs, totals: sumRows(own) }))
    .sort((a, b) => b.bucketMs - a.bucketMs);

export const requestsPerDay = (totals: UsageTotals, request: UsageRequest): number =>
  totals.calls / Math.max(1, (request.toMs - request.fromMs) / DAY);

export const successRate = (totals: UsageTotals): number | null =>
  totals.calls > 0 ? (totals.calls - totals.failures) / totals.calls : null;

export const averageLatencyMs = (totals: UsageTotals): number | null =>
  totals.latencySamples > 0 ? totals.latencySumMs / totals.latencySamples : null;

export const formatCost = (value: number): string => {
  if (value > 0 && value < 0.005) return '<$0.01';
  const digits = value >= 10_000 ? 0 : 2;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  }).format(value);
};

/** 1.09B, 414M, 3.50M, 940K, 812. */
export const formatCount = (value: number): string => {
  const units: Array<[number, string]> = [
    [1e9, 'B'],
    [1e6, 'M'],
    [1e3, 'K'],
  ];
  for (const [size, suffix] of units) {
    // Below 1,000 of a unit after rounding, so 999,999 reads 1.00M, not 1000K.
    if (value < size * 0.9995) continue;
    const scaled = value / size;
    const digits = scaled >= 99.95 ? 0 : scaled >= 9.995 ? 1 : 2;
    return `${scaled.toFixed(digits)}${suffix}`;
  }
  return Math.round(value).toLocaleString('en-US');
};

export const formatInteger = (value: number): string => Math.round(value).toLocaleString('en-US');

export const formatMetric = (value: number, metric: UsageMetric): string =>
  metric === 'cost'
    ? formatCost(value)
    : metric === 'tokens'
      ? formatCount(value)
      : formatInteger(value);

export const formatShare = (part: number, whole: number): string => {
  if (whole <= 0 || part <= 0) return '0%';
  const percent = (part / whole) * 100;
  return percent < 0.1 ? '<0.1%' : `${percent.toFixed(1)}%`;
};

export const formatLatency = (ms: number | null): string => {
  if (ms === null) return '-';
  return ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`;
};

export const formatSuccessRate = (rate: number | null): string => {
  if (rate === null) return '-';
  // Never round a run with failures up to a clean 100%.
  return `${(rate < 1 ? Math.min(rate * 100, 99.9) : 100).toFixed(rate < 1 ? 1 : 0)}%`;
};

export const formatBucket = (bucketMs: number, range: UsageRange, locale: string): string => {
  const date = new Date(bucketMs);
  if (range === '24h') return date.toLocaleTimeString(locale, { hour: 'numeric' });
  const day = date.toLocaleDateString(locale, {
    ...(range === '7d' ? { weekday: 'short' as const } : {}),
    month: 'short',
    day: 'numeric',
  });
  if (range !== '7d') return day;
  const end = new Date(bucketMs);
  end.setHours(end.getHours() + WEEK_BUCKET_HOURS);
  const hour = (value: Date) => value.toLocaleTimeString(locale, { hour: 'numeric' });
  return `${day}, ${hour(date)} to ${hour(end)}`;
};
