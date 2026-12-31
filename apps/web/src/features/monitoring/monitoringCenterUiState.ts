import {
  DEFAULT_VISIBLE_TIME_RANGE,
  VISIBLE_TIME_RANGES,
  formatDateTimeLocalInput,
  migrateLegacyUsageTimeRange,
  parseDateTimeLocalInput,
  type UsageVisibleTimeRange,
} from '@/components/usage/timeRangePresets';

export type MonitoringDataTab = 'realtime' | 'accounts' | 'apiKeys';
export type MonitoringCenterTimeRange = UsageVisibleTimeRange;
export type MonitoringCenterStatusFilter = 'all' | 'success' | 'failed';

export const MONITORING_DATA_TABS: readonly MonitoringDataTab[] = [
  'realtime',
  'accounts',
  'apiKeys',
] as const;

export const DEFAULT_MONITORING_DATA_TAB: MonitoringDataTab = 'realtime';
export const DEFAULT_MONITORING_TIME_RANGE: MonitoringCenterTimeRange = DEFAULT_VISIBLE_TIME_RANGE;
export const DEFAULT_MONITORING_AUTO_REFRESH_MS = '30000';
export const DEFAULT_MONITORING_TABLE_PAGE_SIZE = 12;
export const DEFAULT_MONITORING_REALTIME_PAGE_SIZE = 10;

export const MONITORING_CENTER_UI_STATE_STORAGE_KEY = 'monitoring.centerUiState';

export type MonitoringCenterUiState = {
  activeDataTab: MonitoringDataTab;
  timeRange: MonitoringCenterTimeRange;
  customStartInput: string;
  customEndInput: string;
  searchInput: string;
  autoRefreshMs: string;
  selectedAccount: string;
  selectedProvider: string;
  selectedModel: string;
  selectedChannel: string;
  selectedApiKeyHash: string;
  selectedApiKeyHashes?: string[];
  selectedHeaderTraceId: string;
  selectedStatus: MonitoringCenterStatusFilter;
  apiKeyPageSize: number;
  realtimePageSize: number;
};

const TAB_SET = new Set<MonitoringDataTab>(MONITORING_DATA_TABS);
const TIME_RANGE_SET = new Set<UsageVisibleTimeRange>(VISIBLE_TIME_RANGES);
const STATUS_FILTER_SET = new Set<MonitoringCenterStatusFilter>(['all', 'success', 'failed']);
const AUTO_REFRESH_MS_SET = new Set(['0', '5000', '10000', '30000', '60000', '300000']);
const TABLE_PAGE_SIZE_OPTIONS = [12, 20, 50, 100] as const;
const REALTIME_PAGE_SIZE_OPTIONS = [10, 50, 100, 150, 300] as const;

export const normalizeMonitoringDataTab = (value: unknown): MonitoringDataTab =>
  typeof value === 'string' && TAB_SET.has(value as MonitoringDataTab)
    ? (value as MonitoringDataTab)
    : DEFAULT_MONITORING_DATA_TAB;

export const normalizeMonitoringTimeRange = (
  value: unknown,
  nowMs: number = Date.now()
): MonitoringCenterTimeRange => {
  const migrated = migrateLegacyUsageTimeRange(value, nowMs);
  if (migrated) return migrated.timeRange;
  return typeof value === 'string' && TIME_RANGE_SET.has(value as MonitoringCenterTimeRange)
    ? (value as MonitoringCenterTimeRange)
    : DEFAULT_MONITORING_TIME_RANGE;
};

export const normalizeMonitoringStatusFilter = (value: unknown): MonitoringCenterStatusFilter =>
  typeof value === 'string' && STATUS_FILTER_SET.has(value as MonitoringCenterStatusFilter)
    ? (value as MonitoringCenterStatusFilter)
    : 'all';

export const normalizeMonitoringAutoRefreshMs = (value: unknown): string => {
  const stringValue = typeof value === 'number' ? String(value) : value;
  return typeof stringValue === 'string' && AUTO_REFRESH_MS_SET.has(stringValue)
    ? stringValue
    : DEFAULT_MONITORING_AUTO_REFRESH_MS;
};

const normalizeString = (value: unknown, fallback = ''): string =>
  typeof value === 'string' ? value : fallback;

const normalizeSelectValue = (value: unknown): string => {
  const normalized = normalizeString(value, 'all').trim();
  return normalized || 'all';
};

export const normalizeMonitoringApiKeyHashes = (values: unknown): string[] => {
  if (!Array.isArray(values)) return [];
  return Array.from(
    new Set(
      values
        .filter((value): value is string => typeof value === 'string')
        .map((value) => value.trim().toLowerCase())
        .filter((value) => Boolean(value) && value !== 'all' && value !== '__no_matching_api_key_id__')
    )
  );
};

const normalizePageSize = (
  value: unknown,
  options: readonly number[],
  fallback: number
): number => {
  const parsed = typeof value === 'string' ? Number(value) : value;
  return typeof parsed === 'number' && options.includes(parsed) ? parsed : fallback;
};

export const getDefaultMonitoringCenterUiState = (): MonitoringCenterUiState => ({
  activeDataTab: DEFAULT_MONITORING_DATA_TAB,
  timeRange: DEFAULT_MONITORING_TIME_RANGE,
  customStartInput: '',
  customEndInput: '',
  searchInput: '',
  autoRefreshMs: DEFAULT_MONITORING_AUTO_REFRESH_MS,
  selectedAccount: 'all',
  selectedProvider: 'all',
  selectedModel: 'all',
  selectedChannel: 'all',
  selectedApiKeyHash: 'all',
  selectedHeaderTraceId: 'all',
  selectedStatus: 'all',
  apiKeyPageSize: DEFAULT_MONITORING_TABLE_PAGE_SIZE,
  realtimePageSize: DEFAULT_MONITORING_REALTIME_PAGE_SIZE,
});

export const normalizeMonitoringCenterUiState = (value: unknown): MonitoringCenterUiState => {
  const defaults = getDefaultMonitoringCenterUiState();
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return defaults;
  }

  const record = value as Record<string, unknown>;
  const nowMs = Date.now();
  const migratedRange = migrateLegacyUsageTimeRange(record.timeRange, nowMs);
  const timeRange: MonitoringCenterTimeRange = migratedRange
    ? migratedRange.timeRange
    : normalizeMonitoringTimeRange(record.timeRange, nowMs);
  let customStartInput = normalizeString(record.customStartInput);
  let customEndInput = normalizeString(record.customEndInput);
  let resolvedTimeRange = timeRange;
  if (migratedRange?.timeRange === 'custom' && migratedRange.customRange) {
    // Legacy rolling presets always replace persisted inputs: those inputs may
    // belong to an earlier custom selection and would otherwise pin stale bounds.
    customStartInput = formatDateTimeLocalInput(migratedRange.customRange.startMs);
    customEndInput = formatDateTimeLocalInput(migratedRange.customRange.endMs);
  } else if (resolvedTimeRange === 'custom') {
    const customStartMs = parseDateTimeLocalInput(customStartInput);
    const customEndMs = parseDateTimeLocalInput(customEndInput);
    if (customStartMs === null || customEndMs === null || customStartMs >= customEndMs) {
      resolvedTimeRange = DEFAULT_MONITORING_TIME_RANGE;
    }
  }
  const selectedApiKeyHashes = normalizeMonitoringApiKeyHashes(record.selectedApiKeyHashes);
  const normalizedPrimaryHash = normalizeSelectValue(record.selectedApiKeyHash);
  const selectedApiKeyHash =
    normalizedPrimaryHash === '__no_matching_api_key_id__'
      ? 'all'
      : selectedApiKeyHashes.length > 0
        ? selectedApiKeyHashes[0]
        : normalizedPrimaryHash;
  return {
    activeDataTab: normalizeMonitoringDataTab(record.activeDataTab),
    timeRange: resolvedTimeRange,
    customStartInput,
    customEndInput,
    searchInput: normalizeString(record.searchInput),
    autoRefreshMs: normalizeMonitoringAutoRefreshMs(record.autoRefreshMs),
    selectedAccount: normalizeSelectValue(record.selectedAccount),
    selectedProvider: normalizeSelectValue(record.selectedProvider),
    selectedModel: normalizeSelectValue(record.selectedModel),
    selectedChannel: normalizeSelectValue(record.selectedChannel),
    selectedApiKeyHash,
    ...(selectedApiKeyHashes.length > 0 ? { selectedApiKeyHashes } : {}),
    // Trace IDs are high-cardinality diagnostics. Keep URL-driven exact filters
    // supported at runtime, but do not persist hidden trace filters across visits.
    selectedHeaderTraceId: defaults.selectedHeaderTraceId,
    selectedStatus: normalizeMonitoringStatusFilter(record.selectedStatus),
    apiKeyPageSize: normalizePageSize(
      record.apiKeyPageSize,
      TABLE_PAGE_SIZE_OPTIONS,
      defaults.apiKeyPageSize
    ),
    realtimePageSize: normalizePageSize(
      record.realtimePageSize,
      REALTIME_PAGE_SIZE_OPTIONS,
      defaults.realtimePageSize
    ),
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

export const readMonitoringCenterUiState = (): MonitoringCenterUiState => {
  const storage = getStorage();
  if (!storage) {
    return getDefaultMonitoringCenterUiState();
  }

  try {
    const raw = storage.getItem(MONITORING_CENTER_UI_STATE_STORAGE_KEY);
    if (raw) {
      return normalizeMonitoringCenterUiState(JSON.parse(raw));
    }
  } catch {
    // Ignore storage failures and fall back to defaults.
  }

  return getDefaultMonitoringCenterUiState();
};

export const writeMonitoringCenterUiState = (state: Partial<MonitoringCenterUiState>) => {
  const storage = getStorage();
  if (!storage) {
    return;
  }

  try {
    storage.setItem(
      MONITORING_CENTER_UI_STATE_STORAGE_KEY,
      JSON.stringify(normalizeMonitoringCenterUiState(state))
    );
  } catch {
    // Ignore storage failures and keep the runtime state in memory only.
  }
};
