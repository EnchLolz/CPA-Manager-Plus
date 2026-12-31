import type { ArchiveHistoryFilter, ArchiveHistorySource } from './usageMaintenanceModel';

export const USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY = 'cpamp.usageMaintenance.uiState.v1';

export const PAGE_SIZE_OPTIONS = [10, 20, 50] as const;
export const DEFAULT_PAGE_SIZE = 20;

export const ARCHIVE_STATUS_FILTERS: readonly ArchiveHistoryFilter[] = [
  'all',
  'previewed',
  'archiving',
  'archived',
  'verifying',
  'verified',
  'deleting',
  'completed',
  'failed',
  'cancelled',
];

export interface UsageMaintenanceUiState {
  pageSize: number;
  statusFilter: ArchiveHistoryFilter;
  sourceFilter: ArchiveHistorySource;
}

export const DEFAULT_USAGE_MAINTENANCE_UI_STATE: UsageMaintenanceUiState = {
  pageSize: DEFAULT_PAGE_SIZE,
  statusFilter: 'all',
  sourceFilter: 'all',
};

const VALID_STATUS_FILTERS: Record<ArchiveHistoryFilter, true> = {
  all: true,
  previewed: true,
  archiving: true,
  archived: true,
  verifying: true,
  verified: true,
  deleting: true,
  completed: true,
  failed: true,
  cancelled: true,
};

const VALID_SOURCE_FILTERS: Record<ArchiveHistorySource, true> = {
  all: true,
  manual: true,
  retention: true,
};

export const normalizeUsageMaintenanceUiState = (value: unknown): UsageMaintenanceUiState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return { ...DEFAULT_USAGE_MAINTENANCE_UI_STATE };
  }

  const record = value as Record<string, unknown>;
  const pageSize =
    typeof record.pageSize === 'number' &&
    Number.isFinite(record.pageSize) &&
    (PAGE_SIZE_OPTIONS as readonly number[]).includes(record.pageSize)
      ? record.pageSize
      : DEFAULT_USAGE_MAINTENANCE_UI_STATE.pageSize;

  const statusFilter =
    typeof record.statusFilter === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_STATUS_FILTERS, record.statusFilter)
      ? (record.statusFilter as ArchiveHistoryFilter)
      : DEFAULT_USAGE_MAINTENANCE_UI_STATE.statusFilter;

  const sourceFilter =
    typeof record.sourceFilter === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_SOURCE_FILTERS, record.sourceFilter)
      ? (record.sourceFilter as ArchiveHistorySource)
      : DEFAULT_USAGE_MAINTENANCE_UI_STATE.sourceFilter;

  return { pageSize, statusFilter, sourceFilter };
};

const getStorage = (): Storage | null => {
  try {
    if (typeof window === 'undefined') return null;
    return window.localStorage ?? null;
  } catch {
    return null;
  }
};

export const readUsageMaintenanceUiState = (): UsageMaintenanceUiState => {
  const storage = getStorage();
  if (!storage) {
    return { ...DEFAULT_USAGE_MAINTENANCE_UI_STATE };
  }

  try {
    const raw = storage.getItem(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY);
    if (!raw) {
      return { ...DEFAULT_USAGE_MAINTENANCE_UI_STATE };
    }
    return normalizeUsageMaintenanceUiState(JSON.parse(raw));
  } catch {
    return { ...DEFAULT_USAGE_MAINTENANCE_UI_STATE };
  }
};

export const writeUsageMaintenanceUiState = (state: UsageMaintenanceUiState): void => {
  const storage = getStorage();
  if (!storage) {
    return;
  }

  try {
    storage.setItem(
      USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY,
      JSON.stringify(normalizeUsageMaintenanceUiState(state))
    );
  } catch {
    // Ignore storage quota or private browsing errors
  }
};
