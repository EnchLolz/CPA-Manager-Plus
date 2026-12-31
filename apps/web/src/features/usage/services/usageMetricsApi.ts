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
  signal?: AbortSignal
): Promise<T> => {
  const response = await axios.get<T>(
    `${base.replace(/\/+$/, '')}/v0/management/usage-metrics${path}`,
    {
      timeout: 30_000,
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
