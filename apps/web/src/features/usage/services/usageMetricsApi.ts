import axios from 'axios';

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
