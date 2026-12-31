import {
  buildMonitoringSourceDisplay,
  formatApiKeyDisplayName,
  readString,
  sanitizeApiKeyDisplayText,
} from '@/entities/monitoring';
import type {
  MonitoringAnalyticsFilters,
  MonitoringAnalyticsInclude,
} from '@/services/api/usageService';
import {
  DEFAULT_VISIBLE_TIME_RANGE,
  VISIBLE_TIME_RANGES,
  getUsageVisibleRangeBounds,
} from '@/components/usage/timeRangePresets';
import { lightDataPalette } from '@/utils/dataPalette';
import {
  calculateCacheHitRate,
  calculateCacheHitRateFromTotals,
  formatCompactNumber,
  formatCostMetricValue,
  formatUsd,
  getCacheHitTotals,
  normalizeAuthIndex,
  normalizeUsageSourceId,
  UNAVAILABLE_COST_DISPLAY,
} from '@/utils/usage';
import type {
  UsageAnalyticsFiltersState,
  UsageAnalyticsRangeBounds,
  UsageAnalyticsResolvedGranularity,
  UsageAnalyticsTab,
  UsageAnalyticsTimeRange,
  UsageApiKeyDisplayMap,
  UsageCredentialDisplayContext,
  UsageHeatmapMetricKey,
  UsageHeatmapScaleMode,
  UsageMetricDefinition,
  UsageMetricKey,
  UsageRankRow,
  UsageSummaryMetrics,
  UsageTimelinePoint,
} from './types';

export const USAGE_ANALYTICS_DEFAULT_FILTERS: UsageAnalyticsFiltersState = {
  timeRange: DEFAULT_VISIBLE_TIME_RANGE,
  customRange: null,
  granularity: 'auto',
  model: 'all',
  apiKeyHash: 'all',
  provider: 'all',
  authFile: 'all',
  credential: 'all',
  clientCategory: 'all',
  status: 'all',
  searchQuery: '',
  minLatencyMs: 'all',
  cacheStatus: 'all',
  apiKeyKeyword: '',
};

export const USAGE_ANALYTICS_TABS: UsageAnalyticsTab[] = [
  'insights',
  'performance',
  'rhythm',
];

export const USAGE_TIME_RANGES: UsageAnalyticsTimeRange[] = [...VISIBLE_TIME_RANGES];

export const USAGE_METRICS: UsageMetricDefinition[] = [
  {
    key: 'requestCount',
    labelKey: 'usage_analytics.metric_request_count',
    color: lightDataPalette.blue,
    axis: 'requests',
  },
  {
    key: 'totalTokens',
    labelKey: 'usage_analytics.metric_total_tokens',
    color: lightDataPalette.teal,
    axis: 'tokens',
  },
  {
    key: 'inputTokens',
    labelKey: 'usage_analytics.metric_input_tokens',
    color: lightDataPalette.blue,
    axis: 'tokens',
  },
  {
    key: 'outputTokens',
    labelKey: 'usage_analytics.metric_output_tokens',
    color: lightDataPalette.green,
    axis: 'tokens',
  },
  {
    key: 'cachedTokens',
    labelKey: 'usage_analytics.metric_cached_tokens',
    color: lightDataPalette.cyan,
    axis: 'tokens',
  },
  {
    key: 'estimatedCost',
    labelKey: 'usage_analytics.metric_estimated_cost',
    color: lightDataPalette.amber,
    axis: 'cost',
  },
];

export const DEFAULT_SELECTED_METRICS: UsageMetricKey[] = [
  'requestCount',
  'totalTokens',
  'estimatedCost',
];

export const USAGE_HEATMAP_METRICS: UsageHeatmapMetricKey[] = [
  'requestCount',
  'totalTokens',
  'estimatedCost',
  'failureRate',
];

export const USAGE_HEATMAP_SCALE_MODES: UsageHeatmapScaleMode[] = [
  'absolute',
  'byWeekday',
  'byHour',
];

export const USAGE_MODEL_TOP_SHARE_THRESHOLD = 0.45;
export const USAGE_MODEL_LONG_TAIL_SHARE = 0.08;
export const USAGE_SUCCESS_RATE_WATCH_THRESHOLD = 0.97;

export const HOUR_MS = 60 * 60 * 1000;
export const DAY_MS = 24 * HOUR_MS;
export const USAGE_HEATMAP_FAILURE_MIN_REQUESTS = 5;

const CODEX_ACCOUNT_ID_SNAPSHOT_PREFIX = 'codex-account-id:v1:';
const UNKNOWN_CLIENT_API_KEY_PREFIX = 'unknown-client-api-key:';

export const projectIdForDisplay = (provider: unknown, projectId: unknown): string | undefined => {
  const value = typeof projectId === 'string' ? projectId.trim() : '';
  const normalizedProvider = typeof provider === 'string' ? provider.trim().toLowerCase() : '';
  if (
    normalizedProvider.replace(/_/g, '-') === 'codex' &&
    value.startsWith(CODEX_ACCOUNT_ID_SNAPSHOT_PREFIX)
  ) {
    return undefined;
  }
  return value || undefined;
};

export const toNumber = (value: unknown): number => {
  const parsed = typeof value === 'number' ? value : Number(value);
  return Number.isFinite(parsed) ? parsed : 0;
};

export const toNullableNumber = (value: unknown): number | null => {
  if (value === null || value === undefined) return null;
  const parsed = toNumber(value);
  return Number.isFinite(parsed) ? parsed : null;
};

export const normalizeSelectValue = (value: string | null | undefined) => {
  const trimmed = String(value ?? '').trim();
  return trimmed || 'all';
};

export const isActiveSelectValue = (value: string | null | undefined) =>
  normalizeSelectValue(value) !== 'all';

export const normalizeLowerSelectValue = (value: string) => value.trim().toLowerCase();

const INVALID_API_KEY_HASH_SENTINEL = '__no_matching_api_key_id__';

export const getSelectableApiKeyHash = (value: string | null | undefined) => {
  const hash = normalizeLowerSelectValue(String(value ?? ''));
  return hash &&
    hash !== 'all' &&
    hash !== INVALID_API_KEY_HASH_SENTINEL &&
    !hash.startsWith(UNKNOWN_CLIENT_API_KEY_PREFIX)
    ? hash
    : '';
};

export const padDateUnit = (value: number) => String(value).padStart(2, '0');

export const formatDateTimeLocalValue = (date: Date) =>
  `${date.getFullYear()}-${padDateUnit(date.getMonth() + 1)}-${padDateUnit(date.getDate())}T${padDateUnit(date.getHours())}:${padDateUnit(date.getMinutes())}`;

export const parseDateTimeLocalValue = (value: string) => {
  if (!value) return null;
  const timestamp = new Date(value).getTime();
  return Number.isFinite(timestamp) ? timestamp : null;
};

export const formatLocalBucketLabel = (
  timestampMs: number,
  granularity: UsageAnalyticsResolvedGranularity
) => {
  const date = new Date(timestampMs);
  if (granularity === 'day') {
    return `${padDateUnit(date.getMonth() + 1)}/${padDateUnit(date.getDate())}`;
  }
  return `${padDateUnit(date.getMonth() + 1)}/${padDateUnit(date.getDate())} ${padDateUnit(date.getHours())}:00`;
};

export const formatLocalDateTime = (timestampMs: number, locale: string) =>
  new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(new Date(timestampMs));

export const localDayStartMs = (timestampMs: number) => {
  const date = new Date(timestampMs);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
};

export const getLocalBucketStartMs = (
  timestampMs: number,
  granularity: UsageAnalyticsResolvedGranularity
) => {
  if (granularity === 'day') return localDayStartMs(timestampMs);
  const date = new Date(timestampMs);
  date.setMinutes(0, 0, 0);
  return date.getTime();
};

export const getNextUsageBucketStartMs = (
  bucketMs: number,
  granularity: UsageAnalyticsResolvedGranularity
) => {
  const date = new Date(bucketMs);
  if (granularity === 'hour') {
    date.setHours(date.getHours() + 1, 0, 0, 0);
    return date.getTime();
  }
  date.setDate(date.getDate() + 1);
  return date.getTime();
};

const MIN_VALID_USAGE_TIMESTAMP_MS = Date.UTC(2000, 0, 1);
const MAX_VALID_USAGE_TIMESTAMP_MS = Date.UTC(2100, 0, 1);
const MAX_USAGE_RANGE_SPAN_MS = 400 * DAY_MS;

export const getUsageRangeBounds = (
  filters: Pick<UsageAnalyticsFiltersState, 'timeRange' | 'customRange'>,
  nowMs: number
): UsageAnalyticsRangeBounds | null => {
  if (filters.timeRange === 'custom') {
    const range = filters.customRange;
    if (
      !range ||
      !Number.isSafeInteger(range.startMs) ||
      !Number.isSafeInteger(range.endMs) ||
      range.startMs < MIN_VALID_USAGE_TIMESTAMP_MS ||
      range.endMs > MAX_VALID_USAGE_TIMESTAMP_MS ||
      range.startMs >= range.endMs ||
      range.endMs - range.startMs > MAX_USAGE_RANGE_SPAN_MS
    ) {
      return null;
    }
    return { fromMs: range.startMs, toMs: range.endMs };
  }

  const { startMs, endMs } = getUsageVisibleRangeBounds(filters.timeRange, nowMs);
  return { fromMs: startMs, toMs: endMs };
};

export const getUsagePresentationRangeScopeKey = (
  filters: Pick<UsageAnalyticsFiltersState, 'timeRange'>,
  bounds: UsageAnalyticsRangeBounds | null
): string => {
  switch (filters.timeRange) {
    case 'today':
    case 'yesterday':
    case 'this_week':
    case 'this_month':
      return `${filters.timeRange}:${bounds?.fromMs ?? 'unavailable'}`;
    case 'custom':
      return `custom:${bounds?.fromMs ?? 'unavailable'}:${bounds?.toMs ?? 'unavailable'}`;
    default:
      return filters.timeRange;
  }
};

export const resolveUsageGranularity = (
  filters: Pick<UsageAnalyticsFiltersState, 'timeRange' | 'customRange' | 'granularity'>,
  nowMs: number
): UsageAnalyticsResolvedGranularity => {
  if (filters.granularity === 'hour' || filters.granularity === 'day') {
    return filters.granularity;
  }

  if (
    filters.timeRange === 'today' ||
    filters.timeRange === 'yesterday' ||
    filters.timeRange === 'this_week'
  ) {
    return 'hour';
  }
  if (filters.timeRange === 'this_month') return 'day';

  const bounds = getUsageRangeBounds(filters, nowMs);
  if (!bounds) return 'hour';
  return bounds.toMs - bounds.fromMs <= 7 * DAY_MS ? 'hour' : 'day';
};

export const buildUsageAnalyticsFilters = (
  filters: Partial<
    Pick<
      UsageAnalyticsFiltersState,
      | 'model'
      | 'apiKeyHash'
      | 'apiKeyHashes'
      | 'provider'
      | 'authFile'
      | 'credential'
      | 'clientCategory'
      | 'status'
      | 'minLatencyMs'
      | 'cacheStatus'
    >
  >
): MonitoringAnalyticsFilters => {
  const payload: MonitoringAnalyticsFilters = {};
  const model = filters.model ?? 'all';
  const extraApiKeyHashes = Array.isArray(filters.apiKeyHashes)
    ? Array.from(
        new Set(
          filters.apiKeyHashes
            .map((value) => getSelectableApiKeyHash(value))
            .filter(Boolean)
        )
      )
    : [];
  const apiKeyHash = getSelectableApiKeyHash(filters.apiKeyHash);
  const provider = filters.provider ?? 'all';
  const authFile = filters.authFile ?? 'all';
  const credential = filters.credential ?? 'all';
  const clientCategory = filters.clientCategory ?? 'all';
  if (isActiveSelectValue(model)) {
    payload.models = [model.trim()];
  }
  if (extraApiKeyHashes.length > 0) {
    payload.api_key_hashes = extraApiKeyHashes;
  } else if (apiKeyHash) {
    payload.api_key_hashes = [apiKeyHash];
  }
  if (isActiveSelectValue(provider)) {
    payload.providers = [normalizeLowerSelectValue(provider)];
  }
  if (isActiveSelectValue(authFile)) {
    payload.auth_files = [authFile.trim()];
  }
  if (isActiveSelectValue(credential)) {
    payload.credential_ids = [credential.trim()];
  }
  if (isActiveSelectValue(clientCategory)) {
    payload.client_category = clientCategory.trim();
  }
  if (filters.status === 'success') {
    payload.include_failed = false;
  } else if (filters.status === 'failed') {
    payload.failed_only = true;
  }
  const minLatencyMs = filters.minLatencyMs ?? 'all';
  if (minLatencyMs !== 'all') {
    payload.min_latency_ms = Number(minLatencyMs);
  }
  const cacheStatus = filters.cacheStatus ?? 'all';
  if (cacheStatus !== 'all') {
    payload.cache_status = cacheStatus;
  }
  return payload;
};

export const buildUsageAnalyticsCubeServerFilters = (
  filters: Partial<
    Pick<
      UsageAnalyticsFiltersState,
      'apiKeyHash' | 'apiKeyHashes' | 'authFile' | 'clientCategory' | 'minLatencyMs' | 'cacheStatus'
    >
  >
): MonitoringAnalyticsFilters => {
  const payload: MonitoringAnalyticsFilters = {};
  const hasSentinel =
    filters.apiKeyHash === INVALID_API_KEY_HASH_SENTINEL ||
    Boolean(filters.apiKeyHashes?.includes(INVALID_API_KEY_HASH_SENTINEL));
  if (hasSentinel) {
    payload.api_key_hashes = [INVALID_API_KEY_HASH_SENTINEL];
  } else {
    const extraApiKeyHashes = Array.isArray(filters.apiKeyHashes)
      ? Array.from(
          new Set(
            filters.apiKeyHashes
              .map((value) => getSelectableApiKeyHash(value))
              .filter(Boolean)
          )
        )
      : [];
    const apiKeyHash = getSelectableApiKeyHash(filters.apiKeyHash);
    if (extraApiKeyHashes.length > 0) {
      payload.api_key_hashes = extraApiKeyHashes;
    } else if (apiKeyHash) {
      payload.api_key_hashes = [apiKeyHash];
    }
  }
  if (isActiveSelectValue(filters.authFile)) {
    payload.auth_files = [String(filters.authFile).trim()];
  }
  if (isActiveSelectValue(filters.clientCategory)) {
    payload.client_category = String(filters.clientCategory).trim();
  }
  const minLatencyMs = filters.minLatencyMs ?? 'all';
  if (minLatencyMs !== 'all') {
    payload.min_latency_ms = Number(minLatencyMs);
  }
  const cacheStatus = filters.cacheStatus ?? 'all';
  if (cacheStatus !== 'all') {
    payload.cache_status = cacheStatus;
  }
  return payload;
};

export const buildUsageAnalyticsClientsServerFilters = (
  filters: Partial<
    Pick<
      UsageAnalyticsFiltersState,
      | 'model'
      | 'apiKeyHash'
      | 'apiKeyHashes'
      | 'provider'
      | 'authFile'
      | 'credential'
      | 'status'
      | 'minLatencyMs'
      | 'cacheStatus'
    >
  >,
  credentialDisplayContext?: UsageCredentialDisplayContext
): MonitoringAnalyticsFilters =>
  buildUsageAnalyticsTelemetryFilters(
    {
      ...filters,
      clientCategory: 'all',
    },
    credentialDisplayContext
  );

export const resolveCredentialMetadata = (
  rawCred: string,
  context?: UsageCredentialDisplayContext
): {
  label: string;
  provider?: string;
  account?: string;
  authIndex?: string;
  authFile?: string;
} => {
  const trimmed = rawCred.trim();
  if (!trimmed) {
    return { label: 'Unknown' };
  }
  if (!context) {
    return {
      label: trimmed,
      authFile: trimmed.endsWith('.json') ? trimmed : undefined,
    };
  }

  const normalizedIdx = normalizeAuthIndex(trimmed);
  let matchedMeta = normalizedIdx ? context.authMetaMap.get(normalizedIdx) : undefined;
  if (!matchedMeta) {
    for (const entry of context.authMetaMap.values()) {
      const mappedName = context.authFileMap?.get(entry.authIndex)?.name;
      if (entry.label === trimmed || entry.account === trimmed || mappedName === trimmed) {
        matchedMeta = entry;
        break;
      }
    }
  }

  const authIndex = matchedMeta?.authIndex || normalizedIdx || undefined;
  const authFileInfo = authIndex ? context.authFileMap?.get(authIndex) : undefined;
  const display = buildMonitoringSourceDisplay(
    {
      source: trimmed,
      authIndex: authIndex ?? trimmed,
      accountSnapshot: matchedMeta?.account,
      authLabelSnapshot: matchedMeta?.label || authFileInfo?.name,
      authProviderSnapshot: matchedMeta?.provider,
    },
    context
  );
  const normalizedSource = normalizeUsageSourceId(trimmed);
  const hasKnownContextMatch = Boolean(
    matchedMeta ||
      authFileInfo ||
      (authIndex &&
        (context.channelByAuthIndex?.get(authIndex) ||
          context.sourceInfoMap?.byAuthIndex.get(authIndex))) ||
      (normalizedSource && context.sourceInfoMap?.bySource.get(normalizedSource))
  );
  const label =
    display.sourceLabel && display.sourceLabel !== '-'
      ? display.sourceLabel
      : display.primary && display.primary !== '-'
        ? display.primary
        : matchedMeta?.label || authFileInfo?.name || trimmed;
  const resolvedProvider =
    display.provider && display.provider !== '-'
      ? display.provider
      : matchedMeta?.provider || undefined;
  const resolvedAccount = hasKnownContextMatch
    ? matchedMeta?.account ||
      (display.account && display.account !== '-' ? display.account : undefined)
    : undefined;

  return {
    label,
    provider: resolvedProvider,
    account: resolvedAccount,
    authIndex: matchedMeta?.authIndex || undefined,
    authFile: trimmed.endsWith('.json')
      ? trimmed
      : authFileInfo?.name && authFileInfo.name.endsWith('.json')
        ? authFileInfo.name
        : undefined,
  };
};

export const buildUsageAnalyticsTelemetryFilters = (
  filters: Partial<
    Pick<
      UsageAnalyticsFiltersState,
      | 'model'
      | 'apiKeyHash'
      | 'apiKeyHashes'
      | 'provider'
      | 'authFile'
      | 'credential'
      | 'clientCategory'
      | 'status'
      | 'minLatencyMs'
      | 'cacheStatus'
    >
  >,
  credentialDisplayContext?: UsageCredentialDisplayContext
): MonitoringAnalyticsFilters => {
  const payload: MonitoringAnalyticsFilters = {};
  if (isActiveSelectValue(filters.model)) {
    payload.models = [String(filters.model).trim()];
  }

  const hasSentinel =
    filters.apiKeyHash === INVALID_API_KEY_HASH_SENTINEL ||
    Boolean(filters.apiKeyHashes?.includes(INVALID_API_KEY_HASH_SENTINEL));
  if (hasSentinel) {
    payload.api_key_hashes = [INVALID_API_KEY_HASH_SENTINEL];
  } else {
    const extraApiKeyHashes = Array.isArray(filters.apiKeyHashes)
      ? Array.from(
          new Set(
            filters.apiKeyHashes
              .map((value) => getSelectableApiKeyHash(value))
              .filter(Boolean)
          )
        )
      : [];
    const apiKeyHash = getSelectableApiKeyHash(filters.apiKeyHash);
    if (extraApiKeyHashes.length > 0) {
      payload.api_key_hashes = extraApiKeyHashes;
    } else if (apiKeyHash) {
      payload.api_key_hashes = [apiKeyHash];
    }
  }

  if (isActiveSelectValue(filters.provider)) {
    payload.providers = [normalizeLowerSelectValue(String(filters.provider))];
  }
  if (isActiveSelectValue(filters.authFile)) {
    payload.auth_files = [String(filters.authFile).trim()];
  }
  if (isActiveSelectValue(filters.credential)) {
    const rawCredential = String(filters.credential).trim();
    const resolved = resolveCredentialMetadata(rawCredential, credentialDisplayContext);
    if (resolved.authFile) {
      if (!payload.auth_files) {
        payload.auth_files = [resolved.authFile];
      } else if (!payload.auth_files.includes(resolved.authFile)) {
        // Keep auth_files and credential constraint as an AND intersection;
        // SQL IN (...) over auth_files would widen the filter to OR.
        if (resolved.authIndex) {
          payload.auth_indices = [resolved.authIndex];
        } else {
          payload.credential_ids = [rawCredential];
        }
      }
    } else if (resolved.authIndex) {
      payload.auth_indices = [resolved.authIndex];
    } else {
      payload.credential_ids = [rawCredential];
    }
  }
  if (isActiveSelectValue(filters.clientCategory)) {
    payload.client_category = String(filters.clientCategory).trim();
  }
  if (filters.status === 'success') {
    payload.include_failed = false;
  } else if (filters.status === 'failed') {
    payload.failed_only = true;
  }
  const minLatencyMs = filters.minLatencyMs ?? 'all';
  if (minLatencyMs !== 'all') {
    payload.min_latency_ms = Number(minLatencyMs);
  }
  const cacheStatus = filters.cacheStatus ?? 'all';
  if (cacheStatus !== 'all') {
    payload.cache_status = cacheStatus;
  }
  return payload;
};

export const buildUsageAnalyticsInclude = (
  activeTab: UsageAnalyticsTab,
  granularity: UsageAnalyticsResolvedGranularity
): MonitoringAnalyticsInclude => {
  const include: MonitoringAnalyticsInclude = {
    summary: true,
    summary_profile: 'compact',
    granularity,
  };
  if (activeTab === 'rhythm') {
    include.heatmap = true;
  }
  return include;
};

export const buildUsageAnalyticsFilterSelectorsInclude = (): MonitoringAnalyticsInclude => ({
  filter_options: true,
  filter_selectors: true,
});

export const computeCacheHitRate = (tokens: {
  modelName?: string;
  inputTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  cachedTokens: number;
  cacheHitRate?: number;
}): number => {
  if (typeof tokens.cacheHitRate === 'number' && Number.isFinite(tokens.cacheHitRate)) {
    return Math.min(1, Math.max(0, tokens.cacheHitRate));
  }
  return calculateCacheHitRate(tokens);
};

export const getUsageCacheTokens = (tokens: {
  cachedTokens: unknown;
  cacheReadTokens: unknown;
  cacheCreationTokens: unknown;
}): number =>
  Math.max(toNumber(tokens.cachedTokens), 0) +
  Math.max(toNumber(tokens.cacheReadTokens), 0) +
  Math.max(toNumber(tokens.cacheCreationTokens), 0);

export const getRowCacheHitTotals = (row: UsageRankRow) => {
  const hasExplicitTotals =
    typeof row.cacheHitTokens === 'number' &&
    Number.isFinite(row.cacheHitTokens) &&
    typeof row.cacheHitInputTokens === 'number' &&
    Number.isFinite(row.cacheHitInputTokens);
  return hasExplicitTotals
    ? { hitTokens: row.cacheHitTokens ?? 0, inputTokens: row.cacheHitInputTokens ?? 0 }
    : getCacheHitTotals({
        modelName: row.model || row.label,
        inputTokens: row.inputTokens,
        cachedTokens: row.cachedTokens,
        cacheReadTokens: row.cacheReadTokens,
        cacheCreationTokens: row.cacheCreationTokens,
      });
};

export const computeRowsCacheHitRate = (rows: UsageRankRow[]): number => {
  const totals = rows.reduce(
    (current, row) => {
      const rowTotals = getRowCacheHitTotals(row);
      current.hitTokens += rowTotals.hitTokens;
      current.inputTokens += rowTotals.inputTokens;
      return current;
    },
    { hitTokens: 0, inputTokens: 0 }
  );
  return calculateCacheHitRateFromTotals(totals.hitTokens, totals.inputTokens);
};

export const maskApiKeyHash = (hash: string | null | undefined) => {
  const value = String(hash ?? '').trim();
  if (!value || value.startsWith(UNKNOWN_CLIENT_API_KEY_PREFIX)) return '-';
  const lower = value.toLowerCase();
  if (lower === '__no_matching_api_key_id__') {
    return '-';
  }
  if (lower.startsWith('sk-') || lower.startsWith('cpamp_sk_')) {
    const head = lower.startsWith('sk-') ? value.slice(0, 3) : value.slice(0, 9);
    const tail = value.length > head.length + 4 ? value.slice(-4) : '';
    return tail ? `${head}****${tail}` : `${head}****`;
  }
  if (lower.startsWith('sha256:')) {
    const raw = lower.slice('sha256:'.length);
    return raw ? `sha256:${raw.slice(0, 8)}` : '-';
  }
  return `sha256:${lower.slice(0, 8)}`;
};

export const normalizeApiKeyHash = (value: string | null | undefined) =>
  String(value ?? '')
    .trim()
    .toLowerCase();

const isSameApiKeyIdentity = (label: string, hash: string) =>
  Boolean(label) && Boolean(hash) && label.trim().toLowerCase() === hash;

export const resolveUsageApiKeyLabel = (
  apiKeyHash: string | null | undefined,
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  fallbackLabel?: string | null,
  unmatchedApiKeyId?: string | null
) => {
  const hash = normalizeApiKeyHash(apiKeyHash);
  const fallback = sanitizeApiKeyDisplayText(String(fallbackLabel ?? ''));

  if (!hash) {
    return fallback || '-';
  }
  if (hash === '__no_matching_api_key_id__') {
    const rawId = String(unmatchedApiKeyId ?? '').trim();
    if (rawId) {
      return rawId.length > 18 ? `ID: ${rawId.slice(0, 10)}…${rawId.slice(-4)}` : `ID: ${rawId}`;
    }
    return fallback || '-';
  }

  const display = apiKeyDisplayMap?.get(hash);
  const displayLabel = display
    ? readString(display.displayName) ||
      formatApiKeyDisplayName(
        sanitizeApiKeyDisplayText(display.label),
        readString(display.maskedPreview) || sanitizeApiKeyDisplayText(display.masked),
        Boolean(display.isRevoked || display.lifecycle === 'superseded'),
        undefined,
        Boolean(display.isRotated || display.lifecycle === 'rotated')
      )
    : '';
  if (displayLabel && !isSameApiKeyIdentity(displayLabel, hash)) {
    return displayLabel;
  }
  if (fallback && !isSameApiKeyIdentity(fallback, hash)) {
    return fallback;
  }

  return maskApiKeyHash(hash);
};

export const buildOptionValues = (values: Array<string | undefined | null>) =>
  Array.from(new Set(values.map((value) => String(value ?? '').trim()).filter(Boolean))).sort(
    (left, right) => left.localeCompare(right)
  );

export const formatMetricValue = (key: UsageMetricKey, value: number) => {
  if (key === 'estimatedCost') return formatUsd(value);
  return formatCompactNumber(value);
};

export const formatHeatmapMetricValue = (key: UsageHeatmapMetricKey, value: number) => {
  if (key === 'failureRate') return `${((Number.isFinite(value) ? value : 0) * 100).toFixed(1)}%`;
  if (key === 'estimatedCost') return formatUsd(value);
  return formatCompactNumber(value);
};

export const hasUsageData = (summary: UsageSummaryMetrics, timeline: UsageTimelinePoint[]) =>
  summary.requestCount > 0 || summary.totalTokens > 0 || timeline.length > 0;

export { formatCostMetricValue, UNAVAILABLE_COST_DISPLAY };
