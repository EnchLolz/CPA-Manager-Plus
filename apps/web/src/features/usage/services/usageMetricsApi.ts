import axios from 'axios';
import { isDemoMode } from '@/features/demo/demoMode';

/** One model at one speed in one time bucket. Token kinds do not overlap. */
export interface UsageRow {
  bucket_ms: number;
  model: string;
  fast: boolean;
  calls: number;
  failures: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  /** The part of output spent thinking. */
  reasoning_tokens: number;
  latency_sum_ms: number;
  latency_samples: number;
  cost: number;
  input_cost: number;
  cache_read_cost: number;
  cache_write_cost: number;
  output_cost: number;
  cache_savings: number;
  fast_premium: number;
}

export interface UsageMetrics {
  from_ms: number;
  to_ms: number;
  granularity: 'hour' | 'day';
  cost_unavailable: boolean;
  rows: UsageRow[];
}

export interface LiveAccount {
  auth_file: string;
  auth_index: string;
  calls: number;
  last_seen_ms: number;
}

export interface LiveUsage {
  window_minutes: number;
  calls: number;
  tokens: number;
  accounts: LiveAccount[];
}

/** Every request of one hour, all models together. */
export interface ActivityHour {
  start_ms: number;
  calls: number;
  failures: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cost: number;
  cache_savings: number;
  latency_sum_ms: number;
  latency_samples: number;
  /** Most requests running at the same moment. */
  peak: number;
  first_token_sum_ms: number;
  first_token_samples: number;
}

export interface Activity {
  from_ms: number;
  to_ms: number;
  cost_unavailable: boolean;
  /** Oldest first, without the hours nothing happened in. */
  hours: ActivityHour[];
}

/** How many requests failed with one HTTP status; 0 means there was none. */
export interface FailureReason {
  status: number;
  count: number;
}

export interface UsageRequest {
  fromMs: number;
  toMs: number;
  granularity: 'hour' | 'day';
}

const HOUR = 3_600_000;

const demoUsage = ({ fromMs, toMs, granularity }: UsageRequest): UsageMetrics => {
  const step = granularity === 'day' ? 24 * HOUR : HOUR;
  const models = [
    { model: 'claude-opus-5-6', weight: 1, price: 0.47, fast: false },
    { model: 'gpt-6.3-astra', weight: 0.8, price: 1.1, fast: true },
    { model: 'claude-haiku-5-5', weight: 0.12, price: 0.2, fast: false },
    { model: 'gpt-6-luna', weight: 0.2, price: 0.22, fast: false },
    { model: 'claude-unpriced-preview', weight: 0.05, price: 0, fast: false },
  ];
  const rows: UsageRow[] = [];
  for (let bucket = fromMs, i = 0; bucket < toMs; bucket += step, i += 1) {
    models.forEach((entry, m) => {
      const wave = Math.max(0, Math.sin(i / 2.3 + m * 1.7) + Math.sin(i / 5.1 + m) * 0.7);
      const tokens = Math.round(wave * entry.weight * (step / HOUR) * 9_000_000);
      if (tokens === 0) return;
      const calls = Math.max(1, Math.round(tokens / 90_000));
      const cost = (tokens / 1_000_000) * entry.price;
      rows.push({
        bucket_ms: bucket,
        model: entry.model,
        fast: entry.fast,
        calls,
        failures: Math.round(calls * 0.012),
        input_tokens: Math.round(tokens * 0.022),
        cache_read_tokens: Math.round(tokens * 0.963),
        cache_write_tokens: Math.round(tokens * 0.01),
        output_tokens: Math.round(tokens * 0.005),
        reasoning_tokens: Math.round(tokens * 0.0014),
        latency_sum_ms: calls * (5200 + m * 1400),
        latency_samples: calls,
        cost,
        input_cost: cost * 0.17,
        cache_read_cost: cost * 0.54,
        cache_write_cost: cost * 0.09,
        output_cost: cost * 0.2,
        cache_savings: cost * 9,
        fast_premium: entry.fast ? cost * 0.5 : 0,
      });
    });
  }
  return { from_ms: fromMs, to_ms: toMs, granularity, cost_unavailable: false, rows };
};

const demoActivity = (fromMs: number, toMs: number): Activity => {
  const usage = demoUsage({ fromMs, toMs, granularity: 'hour' });
  const hours = new Map<number, ActivityHour>();
  for (const row of usage.rows) {
    // People sleep, and a demo that never does looks made up.
    if (new Date(row.bucket_ms).getHours() < 7) continue;
    const hour = hours.get(row.bucket_ms) ?? {
      start_ms: row.bucket_ms,
      calls: 0,
      failures: 0,
      input_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      cost: 0,
      cache_savings: 0,
      latency_sum_ms: 0,
      latency_samples: 0,
      peak: 0,
      first_token_sum_ms: 0,
      first_token_samples: 0,
    };
    hour.calls += row.calls;
    hour.failures += row.failures;
    hour.input_tokens += row.input_tokens;
    hour.cache_read_tokens += row.cache_read_tokens;
    hour.cache_write_tokens += row.cache_write_tokens;
    hour.cost += row.cost;
    hour.cache_savings += row.cache_savings;
    hour.latency_sum_ms += row.latency_sum_ms;
    hour.latency_samples += row.latency_samples;
    hour.peak += 1 + Math.round(row.calls / 40);
    hour.first_token_sum_ms += row.calls * 1800;
    hour.first_token_samples += row.calls;
    hours.set(row.bucket_ms, hour);
  }
  return {
    from_ms: fromMs,
    to_ms: toMs,
    cost_unavailable: false,
    hours: Array.from(hours.values()),
  };
};

const demoLive = (): LiveUsage => ({
  window_minutes: 30,
  calls: 160,
  tokens: 11_504_631,
  accounts: [
    {
      auth_file: 'claude-research-02.json',
      auth_index: '2',
      calls: 125,
      last_seen_ms: Date.now() - 20_000,
    },
    {
      auth_file: 'codex-email-user.json',
      auth_index: '12',
      calls: 35,
      last_seen_ms: Date.now() - 90_000,
    },
  ],
});

const get = async <T>(
  base: string,
  managementKey: string | null | undefined,
  path: string,
  params?: Record<string, string | number>,
  signal?: AbortSignal,
  timeout = 30_000
): Promise<T> => {
  const response = await axios.get<T>(
    `${base.replace(/\/+$/, '')}/v0/management/usage-metrics${path}`,
    {
      timeout,
      headers: managementKey ? { Authorization: `Bearer ${managementKey}` } : undefined,
      params,
      signal,
    }
  );
  return response.data;
};

export const fetchUsageMetrics = async (
  base: string,
  managementKey: string | null | undefined,
  request: UsageRequest,
  signal?: AbortSignal
): Promise<UsageMetrics> => {
  if (__DEMO_SITE__ && isDemoMode()) return demoUsage(request);
  return get<UsageMetrics>(
    base,
    managementKey,
    '',
    {
      from_ms: request.fromMs,
      to_ms: request.toMs,
      granularity: request.granularity,
      time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    },
    signal
  );
};

/** Requests in the last 30 minutes, by account. */
export const fetchLiveUsage = async (
  base: string,
  managementKey: string | null | undefined,
  signal?: AbortSignal
): Promise<LiveUsage> => {
  if (__DEMO_SITE__ && isDemoMode()) return demoLive();
  return get<LiveUsage>(base, managementKey, '/live', undefined, signal);
};

/** Requests, caching, failures and speed for every hour with requests. */
export const fetchActivity = async (
  base: string,
  managementKey: string | null | undefined,
  fromMs: number,
  toMs: number,
  signal?: AbortSignal
): Promise<Activity> => {
  if (__DEMO_SITE__ && isDemoMode()) return demoActivity(fromMs, toMs);
  return get<Activity>(
    base,
    managementKey,
    '/activity',
    {
      from_ms: fromMs,
      to_ms: toMs,
      time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    },
    signal
  );
};

/** Why requests failed, most common first. The first long range can take a minute. */
export const fetchFailureReasons = async (
  base: string,
  managementKey: string | null | undefined,
  { fromMs, toMs }: UsageRequest,
  signal?: AbortSignal
): Promise<FailureReason[]> => {
  if (__DEMO_SITE__ && isDemoMode()) {
    const scale = Math.max(1, Math.round((toMs - fromMs) / (24 * HOUR)));
    return [
      { status: 429, count: 21 * scale },
      { status: 400, count: 12 * scale },
      { status: 502, count: 6 * scale },
      { status: 499, count: 3 * scale },
    ];
  }
  const response = await get<{ reasons: FailureReason[] }>(
    base,
    managementKey,
    '/failures',
    { from_ms: fromMs, to_ms: toMs },
    signal,
    90_000
  );
  return response.reasons;
};
