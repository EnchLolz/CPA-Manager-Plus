import {
  getCustomQuickRangeBounds,
  isLegacyCustomTimeRange,
} from '@/components/usage/timeRangePresets';
import type {
  AnalyticsTelemetryDimension,
  AnalyticsTpsMode,
} from '@/services/api/usageService';
import { USAGE_ANALYTICS_DEFAULT_FILTERS } from './filters';
import type {
  CanonicalAnalyticsTab,
  UsageAnalyticsCacheStatus,
  UsageAnalyticsCustomRange,
  UsageAnalyticsFiltersState,
  UsageAnalyticsGranularity,
  UsageAnalyticsLatencyFilter,
  UsageAnalyticsStatus,
  UsageAnalyticsTab,
  UsageAnalyticsTimeRange,
  UsageCubeGroupBy,
  UsageCubeMetricKey,
  UsageHeatmapMetricKey,
  UsageHeatmapScaleMode,
  UsageInsightsFocusHint,
  UsagePerformanceView,
  UsageTokenAnatomyScope,
} from './types';

export const USAGE_ANALYTICS_UI_STATE_STORAGE_KEY = 'usageAnalytics.uiState';
export const USAGE_ANALYTICS_MIN_CUSTOM_TIMESTAMP_MS = Date.UTC(2000, 0, 1);
export const USAGE_ANALYTICS_MAX_CUSTOM_TIMESTAMP_MS = Date.UTC(2100, 0, 1);
export const USAGE_ANALYTICS_MAX_CUSTOM_RANGE_MS = 400 * 86_400_000;

const isValidCustomTimestampMs = (value: unknown): value is number =>
  typeof value === 'number' &&
  Number.isSafeInteger(value) &&
  value >= USAGE_ANALYTICS_MIN_CUSTOM_TIMESTAMP_MS &&
  value <= USAGE_ANALYTICS_MAX_CUSTOM_TIMESTAMP_MS;

const isValidCustomRangeBounds = (startMs: unknown, endMs: unknown): boolean =>
  isValidCustomTimestampMs(startMs) &&
  isValidCustomTimestampMs(endMs) &&
  startMs < endMs &&
  endMs - startMs <= USAGE_ANALYTICS_MAX_CUSTOM_RANGE_MS;

export const CANONICAL_ANALYTICS_TABS: readonly CanonicalAnalyticsTab[] = [
  'insights',
  'performance',
  'rhythm',
];

export const CUBE_METRIC_KEYS: readonly UsageCubeMetricKey[] = [
  'cost',
  'tokens',
  'calls',
  'latency',
];

export const CUBE_GROUP_BY_OPTIONS: readonly UsageCubeGroupBy[] = [
  'total',
  'model',
  'apiKey',
  'provider',
  'credential',
];

export const TOKEN_ANATOMY_SCOPES: readonly UsageTokenAnatomyScope[] = ['all', 'net'];

const CANONICAL_TAB_BY_RAW_KEY: Record<string, CanonicalAnalyticsTab> = {
  overview: 'insights',
  models: 'insights',
  apikeys: 'insights',
  credentials: 'insights',
  insights: 'insights',
  trends: 'performance',
  performance: 'performance',
  heatmap: 'rhythm',
  rhythm: 'rhythm',
};

export const resolveCanonicalAnalyticsTab = (rawTab: unknown): CanonicalAnalyticsTab => {
  if (typeof rawTab !== 'string') return 'insights';
  const normalized = rawTab.trim().toLowerCase();
  return CANONICAL_TAB_BY_RAW_KEY[normalized] ?? 'insights';
};

export const resolveAnalyticsFocusHint = (
  rawTab: unknown,
  hasApiKeyId = false
): UsageInsightsFocusHint => {
  const normalized = typeof rawTab === 'string' ? rawTab.trim().toLowerCase() : '';
  if (normalized === 'models') return 'models';
  if (normalized === 'apikeys') return 'apiKeys';
  if (normalized === 'credentials') return 'credentials';
  if (!normalized && hasApiKeyId) return 'apiKeys';
  return null;
};

export type UsageKeyComparisonView = 'table' | 'chart' | 'matrix';

export type UsageAnalyticsDisplayState = {
  metric: UsageCubeMetricKey;
  groupBy: UsageCubeGroupBy;
  compare: boolean;
  anatomyScope: UsageTokenAnatomyScope;
  keyComparisonView: UsageKeyComparisonView;
  heatmapMetric: UsageHeatmapMetricKey;
  heatmapScaleMode: UsageHeatmapScaleMode;
  advancedOpen: boolean;
  tpsMode: AnalyticsTpsMode;
  perfDimension: AnalyticsTelemetryDimension;
  perfView: UsagePerformanceView;
};

export type UsageAnalyticsUiState = {
  activeTab: UsageAnalyticsTab;
  focusHint?: UsageInsightsFocusHint;
  filters: UsageAnalyticsFiltersState;
  display: UsageAnalyticsDisplayState;
};

export type UsageAnalyticsUiStatePatch = {
  activeTab?: UsageAnalyticsTab;
  filters?: Partial<UsageAnalyticsFiltersState>;
  display?: Partial<UsageAnalyticsDisplayState>;
};

const TIME_RANGE_VALID: Record<UsageAnalyticsTimeRange, true> = {
  today: true,
  yesterday: true,
  this_week: true,
  this_month: true,
  custom: true,
};
const GRANULARITY_VALID: Record<UsageAnalyticsGranularity, true> = {
  auto: true,
  hour: true,
  day: true,
};
const STATUS_VALID: Record<UsageAnalyticsStatus, true> = {
  all: true,
  success: true,
  failed: true,
};
const LATENCY_VALID: Record<UsageAnalyticsLatencyFilter, true> = {
  all: true,
  '3000': true,
  '10000': true,
  '30000': true,
};
const CACHE_STATUS_VALID: Record<UsageAnalyticsCacheStatus, true> = {
  all: true,
  hit: true,
  miss: true,
};
const TAB_VALID: Record<UsageAnalyticsTab, true> = {
  insights: true,
  performance: true,
  rhythm: true,
};
const CUBE_METRIC_VALID: Record<UsageCubeMetricKey, true> = {
  cost: true,
  tokens: true,
  calls: true,
  latency: true,
};
const ANATOMY_SCOPE_VALID: Record<UsageTokenAnatomyScope, true> = {
  all: true,
  net: true,
};
const KEY_COMPARISON_VIEW_VALID: Record<UsageKeyComparisonView, true> = {
  table: true,
  chart: true,
  matrix: true,
};
const HEATMAP_METRIC_VALID: Record<UsageHeatmapMetricKey, true> = {
  requestCount: true,
  totalTokens: true,
  estimatedCost: true,
  failureRate: true,
};
const HEATMAP_SCALE_VALID: Record<UsageHeatmapScaleMode, true> = {
  absolute: true,
  byWeekday: true,
  byHour: true,
};
const TPS_MODE_VALID: Record<AnalyticsTpsMode, true> = {
  exclude_ttft: true,
  include_ttft: true,
};
const PERF_DIMENSION_VALID: Record<AnalyticsTelemetryDimension, true> = {
  model: true,
  provider: true,
  credential: true,
};
const PERF_VIEW_VALID: Record<UsagePerformanceView, true> = {
  tps: true,
  ttft: true,
  latency: true,
  scatter: true,
};

const GROUP_BY_BY_RAW_KEY: Record<string, UsageCubeGroupBy> = {
  total: 'total',
  model: 'model',
  apikey: 'apiKey',
  api_key: 'apiKey',
  provider: 'provider',
  credential: 'credential',
};

const hasKey = <T extends string>(map: Record<T, true>, value: unknown): value is T =>
  typeof value === 'string' && Object.prototype.hasOwnProperty.call(map, value);
export const USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE: UsageAnalyticsDisplayState = {
  metric: 'cost',
  groupBy: 'total',
  compare: false,
  anatomyScope: 'all',
  keyComparisonView: 'table',
  heatmapMetric: 'requestCount',
  heatmapScaleMode: 'absolute',
  advancedOpen: false,
  tpsMode: 'exclude_ttft',
  perfDimension: 'model',
  perfView: 'tps',
};

export const getDefaultUsageAnalyticsDisplayState = (): UsageAnalyticsDisplayState => ({
  ...USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE,
});

type NormalizedTimeRange = {
  timeRange: UsageAnalyticsTimeRange;
  customRange: UsageAnalyticsCustomRange | null;
};

const normalizeTimeRange = (
  value: unknown,
  customRange: UsageAnalyticsCustomRange | null,
  nowMs: number
): NormalizedTimeRange => {
  if (typeof value === 'string' && hasKey(TIME_RANGE_VALID, value)) {
    const timeRange = value;
    if (timeRange === 'custom') {
      return customRange
        ? { timeRange, customRange }
        : { timeRange: USAGE_ANALYTICS_DEFAULT_FILTERS.timeRange, customRange: null };
    }
    return { timeRange, customRange: null };
  }
  if (typeof value === 'string' && isLegacyCustomTimeRange(value)) {
    const bounds = getCustomQuickRangeBounds(value, nowMs);
    return {
      timeRange: 'custom',
      customRange: { startMs: bounds.startMs, endMs: bounds.endMs },
    };
  }
  return { timeRange: USAGE_ANALYTICS_DEFAULT_FILTERS.timeRange, customRange: null };
};

const normalizeActiveTab = (value: unknown): UsageAnalyticsTab =>
  hasKey(TAB_VALID, value) ? value : resolveCanonicalAnalyticsTab(value);

const normalizeSelectValue = (value: unknown): string => {
  const normalized = typeof value === 'string' ? value.trim() : '';
  return normalized || 'all';
};
const normalizeCustomRange = (value: unknown): UsageAnalyticsCustomRange | null => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;

  const record = value as Record<string, unknown>;
  const startMs = record.startMs;
  const endMs = record.endMs;
  if (!isValidCustomRangeBounds(startMs, endMs)) {
    return null;
  }
  return { startMs: startMs as number, endMs: endMs as number };
};

export const normalizeUsageAnalyticsDisplayState = (
  value: unknown
): UsageAnalyticsDisplayState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return getDefaultUsageAnalyticsDisplayState();
  }

  const record = value as Record<string, unknown>;
  const defaults = USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE;
  const normalizedGroupBy =
    typeof record.groupBy === 'string'
      ? GROUP_BY_BY_RAW_KEY[record.groupBy.trim().toLowerCase()] ?? null
      : null;

  return {
    metric: hasKey(CUBE_METRIC_VALID, record.metric) ? record.metric : defaults.metric,
    groupBy: normalizedGroupBy ?? defaults.groupBy,
    compare: typeof record.compare === 'boolean' ? record.compare : defaults.compare,
    anatomyScope: hasKey(ANATOMY_SCOPE_VALID, record.anatomyScope)
      ? record.anatomyScope
      : defaults.anatomyScope,
    keyComparisonView: hasKey(KEY_COMPARISON_VIEW_VALID, record.keyComparisonView)
      ? record.keyComparisonView
      : defaults.keyComparisonView,
    heatmapMetric: hasKey(HEATMAP_METRIC_VALID, record.heatmapMetric)
      ? record.heatmapMetric
      : defaults.heatmapMetric,
    heatmapScaleMode: hasKey(HEATMAP_SCALE_VALID, record.heatmapScaleMode)
      ? record.heatmapScaleMode
      : defaults.heatmapScaleMode,
    advancedOpen:
      typeof record.advancedOpen === 'boolean' ? record.advancedOpen : defaults.advancedOpen,
    tpsMode: hasKey(TPS_MODE_VALID, record.tpsMode) ? record.tpsMode : defaults.tpsMode,
    perfDimension: hasKey(PERF_DIMENSION_VALID, record.perfDimension)
      ? record.perfDimension
      : defaults.perfDimension,
    perfView: hasKey(PERF_VIEW_VALID, record.perfView) ? record.perfView : defaults.perfView,
  };
};

export const getDefaultUsageAnalyticsUiState = (): UsageAnalyticsUiState => ({
  activeTab: 'insights',
  filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
  display: getDefaultUsageAnalyticsDisplayState(),
});

export const normalizeUsageAnalyticsFilters = (
  value: unknown,
  nowMs: number = Date.now()
): UsageAnalyticsFiltersState => {
  const defaults = USAGE_ANALYTICS_DEFAULT_FILTERS;
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return defaults;
  }

  const record = value as Record<string, unknown>;
  const { timeRange, customRange } = normalizeTimeRange(
    record.timeRange,
    normalizeCustomRange(record.customRange),
    nowMs
  );
  const apiKeyId = typeof record.apiKeyId === 'string' ? record.apiKeyId.trim() : '';
  const apiKeyHashes =
    Array.isArray(record.apiKeyHashes)
      ? Array.from(
          new Set(
            record.apiKeyHashes
              .filter((item): item is string => typeof item === 'string')
              .map((item) => item.trim().toLowerCase())
              .filter(
                (item) => Boolean(item) && item !== 'all' && item !== '__no_matching_api_key_id__'
              )
          )
        )
      : [];
  return {
    timeRange,
    customRange,
    granularity: hasKey(GRANULARITY_VALID, record.granularity)
      ? record.granularity
      : defaults.granularity,
    model: normalizeSelectValue(record.model),
    apiKeyHash:
      normalizeSelectValue(record.apiKeyHash) === '__no_matching_api_key_id__' && !apiKeyId
        ? defaults.apiKeyHash
        : normalizeSelectValue(record.apiKeyHash),
    ...(apiKeyHashes.length > 0 ? { apiKeyHashes } : {}),
    ...(apiKeyId ? { apiKeyId } : {}),
    provider: normalizeSelectValue(record.provider),
    authFile: normalizeSelectValue(record.authFile),
    credential: normalizeSelectValue(record.credential),
    clientCategory: normalizeSelectValue(record.clientCategory),
    status: hasKey(STATUS_VALID, record.status) ? record.status : defaults.status,
    searchQuery: typeof record.searchQuery === 'string' ? record.searchQuery : '',
    minLatencyMs: hasKey(LATENCY_VALID, record.minLatencyMs)
      ? record.minLatencyMs
      : defaults.minLatencyMs,
    cacheStatus: hasKey(CACHE_STATUS_VALID, record.cacheStatus)
      ? record.cacheStatus
      : defaults.cacheStatus,
    apiKeyKeyword: typeof record.apiKeyKeyword === 'string' ? record.apiKeyKeyword : '',
  };
};

export const normalizeUsageAnalyticsUiState = (
  value: unknown,
  nowMs: number = Date.now()
): UsageAnalyticsUiState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return getDefaultUsageAnalyticsUiState();
  }

  const record = value as Record<string, unknown>;
  return {
    activeTab: normalizeActiveTab(record.activeTab),
    filters: normalizeUsageAnalyticsFilters(record.filters, nowMs),
    display: normalizeUsageAnalyticsDisplayState(record.display),
  };
};

const getStorage = (): Storage | null => {
  try {
    if (typeof window === 'undefined') return null;
    return window.localStorage ?? null;
  } catch {
    return null;
  }
};

const stripTransientApiKeyScope = (
  state: UsageAnalyticsUiState
): UsageAnalyticsUiState => {
  const filters = { ...state.filters };
  if (filters.apiKeyId) {
    delete filters.apiKeyHashes;
    filters.apiKeyHash = USAGE_ANALYTICS_DEFAULT_FILTERS.apiKeyHash;
  }
  delete filters.apiKeyId;
  if (filters.apiKeyHash === '__no_matching_api_key_id__') {
    filters.apiKeyHash = USAGE_ANALYTICS_DEFAULT_FILTERS.apiKeyHash;
  }
  return { ...state, filters };
};

export const readUsageAnalyticsUiState = (
  nowMs: number = Date.now()
): UsageAnalyticsUiState => {
  const storage = getStorage();
  if (!storage) {
    return getDefaultUsageAnalyticsUiState();
  }

  try {
    const raw = storage.getItem(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY);
    if (raw) {
      return stripTransientApiKeyScope(normalizeUsageAnalyticsUiState(JSON.parse(raw), nowMs));
    }
  } catch {
    // Ignore storage failures and fall back to defaults.
  }

  return getDefaultUsageAnalyticsUiState();
};

const parseQueryTimestamp = (params: URLSearchParams, key: string) => {
  const raw = params.get(key)?.trim() ?? '';
  if (!raw) return null;
  const value = Number(raw);
  return isValidCustomTimestampMs(value) ? value : null;
};

const ANALYTICS_URL_FILTER_KEYS = [
  'time_range',
  'from_ms',
  'to_ms',
  'granularity',
  'model',
  'apiKeyId',
  'api_key_hash',
  'api_key_hashes',
  'apiKey',
  'provider',
  'auth_file',
  'credential',
  'client_category',
  'status',
  'search',
  'min_latency_ms',
  'cache_status',
  'api_key_keyword',
] as const;

const ANALYTICS_URL_DISPLAY_KEYS = [
  'metric',
  'group_by',
  'compare',
  'anatomy_scope',
  'tps_mode',
  'perf_dim',
  'perf_view',
] as const;

const queryHasAnyAnalyticsParam = (params: URLSearchParams) =>
  params.has('tab') ||
  ANALYTICS_URL_FILTER_KEYS.some((key) => params.has(key)) ||
  ANALYTICS_URL_DISPLAY_KEYS.some((key) => params.has(key));
const parseDisplayFromSearchParams = (
  params: URLSearchParams,
  fallbackDisplay: UsageAnalyticsDisplayState
): UsageAnalyticsDisplayState => {
  const next: Record<string, unknown> = { ...fallbackDisplay };
  if (params.has('metric')) {
    const rawMetric = params.get('metric')?.trim();
    if (hasKey(CUBE_METRIC_VALID, rawMetric)) {
      next.metric = rawMetric;
    }
  }
  if (params.has('group_by')) {
    const rawGroupBy = params.get('group_by');
    const parsedGroupBy =
      typeof rawGroupBy === 'string'
        ? GROUP_BY_BY_RAW_KEY[rawGroupBy.trim().toLowerCase()] ?? null
        : null;
    if (parsedGroupBy) {
      next.groupBy = parsedGroupBy;
    }
  }
  if (params.has('compare')) {
    const rawCompare = params.get('compare')?.trim().toLowerCase();
    if (rawCompare === '1' || rawCompare === 'true') {
      next.compare = true;
    } else if (rawCompare === '0' || rawCompare === 'false') {
      next.compare = false;
    }
  }
  if (params.has('anatomy_scope')) {
    const rawScope = params.get('anatomy_scope')?.trim().toLowerCase();
    if (hasKey(ANATOMY_SCOPE_VALID, rawScope)) {
      next.anatomyScope = rawScope;
    }
  }
  if (params.has('tps_mode')) {
    const rawTpsMode = params.get('tps_mode')?.trim().toLowerCase();
    if (hasKey(TPS_MODE_VALID, rawTpsMode)) {
      next.tpsMode = rawTpsMode;
    }
  }
  if (params.has('perf_dim')) {
    const rawPerfDim = params.get('perf_dim')?.trim().toLowerCase();
    if (hasKey(PERF_DIMENSION_VALID, rawPerfDim)) {
      next.perfDimension = rawPerfDim;
    }
  }
  if (params.has('perf_view')) {
    const rawPerfView = params.get('perf_view')?.trim().toLowerCase();
    if (hasKey(PERF_VIEW_VALID, rawPerfView)) {
      next.perfView = rawPerfView;
    }
  }
  return normalizeUsageAnalyticsDisplayState(next);
};

export const buildUsageAnalyticsUiStateFromSearchParams = (
  params: URLSearchParams,
  fallback: UsageAnalyticsUiState = getDefaultUsageAnalyticsUiState(),
  nowMs: number = Date.now()
): UsageAnalyticsUiState => {
  if (!queryHasAnyAnalyticsParam(params)) {
    return {
      activeTab: resolveCanonicalAnalyticsTab(fallback.activeTab),
      filters: normalizeUsageAnalyticsFilters(fallback.filters, nowMs),
      display: normalizeUsageAnalyticsDisplayState(fallback.display),
    };
  }

  const apiKeyIdParam = params.get('apiKeyId')?.trim() || '';
  const rawTab = params.has('tab') ? params.get('tab') : null;
  const activeTab = params.has('tab') ? resolveCanonicalAnalyticsTab(rawTab) : 'insights';
  const focusHint = resolveAnalyticsFocusHint(rawTab, Boolean(apiKeyIdParam));
  const fallbackDisplay = normalizeUsageAnalyticsDisplayState(fallback.display);
  const urlDisplayBaseline: UsageAnalyticsDisplayState = {
    ...USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE,
    keyComparisonView: fallbackDisplay.keyComparisonView,
    heatmapMetric: fallbackDisplay.heatmapMetric,
    heatmapScaleMode: fallbackDisplay.heatmapScaleMode,
    advancedOpen: fallbackDisplay.advancedOpen,
  };
  const display = parseDisplayFromSearchParams(params, urlDisplayBaseline);

  const record: Record<string, unknown> = { ...USAGE_ANALYTICS_DEFAULT_FILTERS };
  if (apiKeyIdParam) {
    record.apiKeyId = apiKeyIdParam;
    if (!params.has('api_key_hash')) {
      record.apiKeyHash = 'all';
    }
  }
  const fromMs = parseQueryTimestamp(params, 'from_ms');
  const toMs = parseQueryTimestamp(params, 'to_ms');
  const hasRange = isValidCustomRangeBounds(fromMs, toMs);

  const timeRangeParam = params.get('time_range');
  if (hasRange) {
    record.timeRange = 'custom';
    record.customRange = { startMs: fromMs as number, endMs: toMs as number };
  } else if (params.has('time_range') && isLegacyCustomTimeRange(timeRangeParam)) {
    record.timeRange = 'custom';
    record.customRange = getCustomQuickRangeBounds(timeRangeParam, nowMs);
  } else if (params.has('time_range')) {
    record.timeRange = timeRangeParam;
    record.customRange = null;
  }
  if (params.has('granularity')) record.granularity = params.get('granularity');
  if (params.has('model')) record.model = params.get('model');
  if (params.has('api_key_hashes')) {
    const normalizedHashes = Array.from(
      new Set(
        params
          .getAll('api_key_hashes')
          .map((item) => item.trim().toLowerCase())
          .filter(
            (item) => Boolean(item) && item !== 'all' && item !== '__no_matching_api_key_id__'
          )
      )
    );
    record.apiKeyHashes = normalizedHashes;
    record.apiKeyHash = normalizedHashes[0] || 'all';
  } else if (params.has('api_key_hash') || params.has('apiKey')) {
    record.apiKeyHash = params.get('api_key_hash') ?? params.get('apiKey');
  }
  if (params.has('provider')) record.provider = params.get('provider');
  if (params.has('auth_file')) record.authFile = params.get('auth_file');
  if (params.has('credential')) record.credential = params.get('credential');
  if (params.has('client_category')) record.clientCategory = params.get('client_category');
  if (params.has('status')) record.status = params.get('status');
  if (params.has('search')) record.searchQuery = params.get('search') ?? '';
  if (params.has('min_latency_ms')) record.minLatencyMs = params.get('min_latency_ms');
  if (params.has('cache_status')) record.cacheStatus = params.get('cache_status');
  if (params.has('api_key_keyword')) record.apiKeyKeyword = params.get('api_key_keyword') ?? '';

  return {
    activeTab,
    ...(focusHint ? { focusHint } : {}),
    filters: normalizeUsageAnalyticsFilters(record, nowMs),
    display,
  };
};

const setNonDefaultParam = (
  params: URLSearchParams,
  key: string,
  value: string,
  defaultValue = ''
) => {
  const trimmed = value.trim();
  if (trimmed && trimmed !== defaultValue) {
    params.set(key, trimmed);
  }
};

export const buildUsageAnalyticsSearchParams = (
  state: Pick<UsageAnalyticsUiState, 'activeTab' | 'filters'> & {
    display?: Partial<UsageAnalyticsDisplayState>;
  }
) => {
  const normalized = normalizeUsageAnalyticsUiState(state);
  const { activeTab, filters, display } = normalized;
  const defaults = USAGE_ANALYTICS_DEFAULT_FILTERS;
  const defaultDisplay = USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE;
  const params = new URLSearchParams();

  if (activeTab !== 'insights') params.set('tab', activeTab);
  if (filters.timeRange !== defaults.timeRange || filters.timeRange === 'custom') {
    params.set('time_range', filters.timeRange);
  }
  if (filters.timeRange === 'custom' && filters.customRange) {
    params.set('from_ms', String(filters.customRange.startMs));
    params.set('to_ms', String(filters.customRange.endMs));
  }
  if (filters.granularity !== defaults.granularity) {
    params.set('granularity', filters.granularity);
  }
  setNonDefaultParam(params, 'model', filters.model, defaults.model);
  const effectiveApiKeyHash =
    filters.apiKeyHash === '__no_matching_api_key_id__'
      ? defaults.apiKeyHash
      : filters.apiKeyHash;
  if (filters.apiKeyId) {
    params.set('apiKeyId', filters.apiKeyId);
  } else if (filters.apiKeyHashes?.length) {
    filters.apiKeyHashes.forEach((hash) => params.append('api_key_hashes', hash));
  } else if (effectiveApiKeyHash !== defaults.apiKeyHash) {
    params.append('api_key_hashes', effectiveApiKeyHash);
  }
  setNonDefaultParam(params, 'provider', filters.provider, defaults.provider);
  setNonDefaultParam(params, 'auth_file', filters.authFile, defaults.authFile);
  setNonDefaultParam(params, 'credential', filters.credential, defaults.credential);
  setNonDefaultParam(params, 'client_category', filters.clientCategory, defaults.clientCategory);
  if (filters.status !== defaults.status) params.set('status', filters.status);
  setNonDefaultParam(params, 'search', filters.searchQuery, defaults.searchQuery);
  if (filters.minLatencyMs !== defaults.minLatencyMs) {
    params.set('min_latency_ms', filters.minLatencyMs);
  }
  if (filters.cacheStatus !== defaults.cacheStatus) {
    params.set('cache_status', filters.cacheStatus);
  }
  setNonDefaultParam(params, 'api_key_keyword', filters.apiKeyKeyword, defaults.apiKeyKeyword);

  if (state.display) {
    if (display.metric !== defaultDisplay.metric) {
      params.set('metric', display.metric);
    }
    if (display.groupBy !== defaultDisplay.groupBy) {
      params.set('group_by', display.groupBy);
    }
    if (display.compare !== defaultDisplay.compare) {
      params.set('compare', display.compare ? '1' : '0');
    }
    if (display.anatomyScope !== defaultDisplay.anatomyScope) {
      params.set('anatomy_scope', display.anatomyScope);
    }
    if (display.tpsMode !== defaultDisplay.tpsMode) {
      params.set('tps_mode', display.tpsMode);
    }
    if (display.perfDimension !== defaultDisplay.perfDimension) {
      params.set('perf_dim', display.perfDimension);
    }
    if (display.perfView !== defaultDisplay.perfView) {
      params.set('perf_view', display.perfView);
    }
  }

  return params;
};

export const writeUsageAnalyticsUiState = (state: UsageAnalyticsUiStatePatch) => {
  const storage = getStorage();
  if (!storage) return;

  try {
    const current = readUsageAnalyticsUiState();
    const mergedFilters = state.filters ? { ...current.filters, ...state.filters } : current.filters;
    const persistableFilters = { ...mergedFilters };
    if (persistableFilters.apiKeyId) {
      delete persistableFilters.apiKeyHashes;
      persistableFilters.apiKeyHash = USAGE_ANALYTICS_DEFAULT_FILTERS.apiKeyHash;
    }
    delete persistableFilters.apiKeyId;
    if (persistableFilters.apiKeyHash === '__no_matching_api_key_id__') {
      persistableFilters.apiKeyHash = USAGE_ANALYTICS_DEFAULT_FILTERS.apiKeyHash;
    }
    const mergedDisplay = state.display
      ? { ...current.display, ...state.display }
      : current.display;
    const next = normalizeUsageAnalyticsUiState({
      activeTab: state.activeTab ?? current.activeTab,
      filters: persistableFilters,
      display: mergedDisplay,
    });
    storage.setItem(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // Ignore storage failures and keep the runtime state in memory only.
  }
};
