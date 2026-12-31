export const PLUGIN_STORE_UI_STATE_STORAGE_KEY = 'cpamp.pluginStore.uiState.v1';

export const STORE_PAGE_SIZE_OPTIONS = [20, 40, 80] as const;
export const STORE_DEFAULT_PAGE_SIZE = 20;

export type StoreStatusFilter = 'all' | 'installed' | 'notInstalled' | 'updates';

export interface PluginStoreUiState {
  pageSize: number;
  statusFilter: StoreStatusFilter;
}

export const DEFAULT_PLUGIN_STORE_UI_STATE: PluginStoreUiState = {
  pageSize: STORE_DEFAULT_PAGE_SIZE,
  statusFilter: 'all',
};

const VALID_STATUS_FILTERS: Record<StoreStatusFilter, true> = {
  all: true,
  installed: true,
  notInstalled: true,
  updates: true,
};

export const normalizePluginStoreUiState = (value: unknown): PluginStoreUiState => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return { ...DEFAULT_PLUGIN_STORE_UI_STATE };
  }

  const record = value as Record<string, unknown>;
  const pageSize =
    typeof record.pageSize === 'number' &&
    Number.isFinite(record.pageSize) &&
    (STORE_PAGE_SIZE_OPTIONS as readonly number[]).includes(record.pageSize)
      ? record.pageSize
      : DEFAULT_PLUGIN_STORE_UI_STATE.pageSize;

  const statusFilter =
    typeof record.statusFilter === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_STATUS_FILTERS, record.statusFilter)
      ? (record.statusFilter as StoreStatusFilter)
      : DEFAULT_PLUGIN_STORE_UI_STATE.statusFilter;

  return { pageSize, statusFilter };
};

const getStorage = (): Storage | null => {
  try {
    if (typeof window === 'undefined') return null;
    return window.localStorage ?? null;
  } catch {
    return null;
  }
};

export const readPluginStoreUiState = (): PluginStoreUiState => {
  const storage = getStorage();
  if (!storage) {
    return { ...DEFAULT_PLUGIN_STORE_UI_STATE };
  }

  try {
    const raw = storage.getItem(PLUGIN_STORE_UI_STATE_STORAGE_KEY);
    if (!raw) {
      return { ...DEFAULT_PLUGIN_STORE_UI_STATE };
    }
    return normalizePluginStoreUiState(JSON.parse(raw));
  } catch {
    return { ...DEFAULT_PLUGIN_STORE_UI_STATE };
  }
};

export const writePluginStoreUiState = (state: PluginStoreUiState): void => {
  const storage = getStorage();
  if (!storage) {
    return;
  }

  try {
    storage.setItem(
      PLUGIN_STORE_UI_STATE_STORAGE_KEY,
      JSON.stringify(normalizePluginStoreUiState(state))
    );
  } catch {
    // Ignore storage quota or private browsing errors
  }
};
