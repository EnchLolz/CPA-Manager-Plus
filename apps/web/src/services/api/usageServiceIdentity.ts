// Shared by the Manager API and the Panel Lite stub; no transport dependencies.
export const USAGE_SERVICE_ID = 'cpamp';
export const LEGACY_USAGE_SERVICE_ID = 'cpa-manager';
export const LEGACY_USAGE_SERVICE_IDS = [
  'cpa-manager-plus',
  LEGACY_USAGE_SERVICE_ID,
  'cpa-usage-service',
] as const;

export const USAGE_SERVICE_LAST_CPA_BASE_KEY = 'cpamp:last-cpa-base';
export const LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEY = 'cpa-manager:last-cpa-base';
export const LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEYS = [
  'cpa-manager-plus:last-cpa-base',
  LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEY,
  'cpa-usage-service:last-cpa-base',
] as const;

export const isUsageServiceId = (service?: string): boolean =>
  service === USAGE_SERVICE_ID || LEGACY_USAGE_SERVICE_IDS.some((legacy) => legacy === service);

export function readLastUsageServiceCpaBase(storage: Pick<Storage, 'getItem'>): string {
  const current = storage.getItem(USAGE_SERVICE_LAST_CPA_BASE_KEY);
  if (current !== null) return current;

  for (const key of LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEYS) {
    const legacy = storage.getItem(key);
    if (legacy) return legacy;
  }
  return '';
}

export const ANALYTICS_CUBE_COLUMNS = [
  'bucket_ms',
  'model_idx',
  'provider_idx',
  'api_key_idx',
  'credential_idx',
  'failed',
  'calls',
  'input_tokens',
  'output_tokens',
  'reasoning_tokens',
  'uncached_input_tokens',
  'cache_read_tokens',
  'cache_creation_tokens',
  'regular_output_tokens',
  'total_tokens',
  'cost_usd',
  'priced_calls',
  'latency_sum_ms',
  'latency_samples',
  'ttft_sum_ms',
  'ttft_samples',
  'stream_calls',
  'stream_output_tokens',
  'stream_decode_ms_sum',
] as const;

export type AnalyticsCubeColumn = (typeof ANALYTICS_CUBE_COLUMNS)[number];

export const ANALYTICS_TPS_MODES = ['exclude_ttft', 'include_ttft'] as const;
export type AnalyticsTpsMode = (typeof ANALYTICS_TPS_MODES)[number];

export const ANALYTICS_TELEMETRY_DIMENSIONS = ['model', 'provider', 'credential'] as const;
export type AnalyticsTelemetryDimension = (typeof ANALYTICS_TELEMETRY_DIMENSIONS)[number];

export const ANALYTICS_TELEMETRY_FAILURE_LANES = [
  'rate_limit_429',
  'upstream_5xx',
  'stream_truncated',
  'force_cooldown',
  'client_canceled_499',
  'other_failed',
] as const;
export type AnalyticsTelemetryFailureLane = (typeof ANALYTICS_TELEMETRY_FAILURE_LANES)[number];
