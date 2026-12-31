import type { SortDirection } from '../components/ui/SortControl';

export const FRESH_API_KEYS_UI_STORAGE_KEY = 'cpamp.apiKeys.workspaceUi.v1';

export const FRESH_API_KEYS_PAGE_SIZE_OPTIONS = [10, 20, 50] as const;

export type FreshApiKeysViewMode = 'table' | 'cards';

export type FreshApiKeysSortKey =
  | 'created'
  | 'recent'
  | 'calls24h'
  | 'cost'
  | 'tokens'
  | 'name';

export type FreshApiKeysUsageWindow = '24h' | '7d' | '30d';

export interface FreshApiKeysUiState {
  viewMode: FreshApiKeysViewMode;
  pageSize: number;
  sortBy: {
    key: FreshApiKeysSortKey;
    direction: SortDirection;
  };
  usageWindow: FreshApiKeysUsageWindow;
}

export const DEFAULT_FRESH_API_KEYS_UI_STATE: FreshApiKeysUiState = {
  viewMode: 'table',
  pageSize: 20,
  sortBy: {
    key: 'created',
    direction: 'desc',
  },
  usageWindow: '24h',
};

const VALID_VIEW_MODES: Record<FreshApiKeysViewMode, true> = {
  table: true,
  cards: true,
};

const VALID_SORT_KEYS: Record<FreshApiKeysSortKey, true> = {
  created: true,
  recent: true,
  calls24h: true,
  cost: true,
  tokens: true,
  name: true,
};

const VALID_SORT_DIRECTIONS: Record<SortDirection, true> = {
  asc: true,
  desc: true,
};

const VALID_USAGE_WINDOWS: Record<FreshApiKeysUsageWindow, true> = {
  '24h': true,
  '7d': true,
  '30d': true,
};

function cloneDefaultFreshApiKeysUiState(): FreshApiKeysUiState {
  return {
    viewMode: DEFAULT_FRESH_API_KEYS_UI_STATE.viewMode,
    pageSize: DEFAULT_FRESH_API_KEYS_UI_STATE.pageSize,
    sortBy: {
      key: DEFAULT_FRESH_API_KEYS_UI_STATE.sortBy.key,
      direction: DEFAULT_FRESH_API_KEYS_UI_STATE.sortBy.direction,
    },
    usageWindow: DEFAULT_FRESH_API_KEYS_UI_STATE.usageWindow,
  };
}

export function normalizeFreshApiKeysUiState(value: unknown): FreshApiKeysUiState {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return cloneDefaultFreshApiKeysUiState();
  }

  const record = value as Record<string, unknown>;

  const viewMode =
    typeof record.viewMode === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_VIEW_MODES, record.viewMode)
      ? (record.viewMode as FreshApiKeysViewMode)
      : DEFAULT_FRESH_API_KEYS_UI_STATE.viewMode;

  const pageSize =
    typeof record.pageSize === 'number' &&
    Number.isFinite(record.pageSize) &&
    (FRESH_API_KEYS_PAGE_SIZE_OPTIONS as readonly number[]).includes(record.pageSize)
      ? record.pageSize
      : DEFAULT_FRESH_API_KEYS_UI_STATE.pageSize;

  const rawSortBy =
    record.sortBy && typeof record.sortBy === 'object' && !Array.isArray(record.sortBy)
      ? (record.sortBy as Record<string, unknown>)
      : null;

  const sortKey =
    rawSortBy &&
    typeof rawSortBy.key === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_SORT_KEYS, rawSortBy.key)
      ? (rawSortBy.key as FreshApiKeysSortKey)
      : DEFAULT_FRESH_API_KEYS_UI_STATE.sortBy.key;

  const sortDirection =
    rawSortBy &&
    typeof rawSortBy.direction === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_SORT_DIRECTIONS, rawSortBy.direction)
      ? (rawSortBy.direction as SortDirection)
      : DEFAULT_FRESH_API_KEYS_UI_STATE.sortBy.direction;

  const usageWindow =
    typeof record.usageWindow === 'string' &&
    Object.prototype.hasOwnProperty.call(VALID_USAGE_WINDOWS, record.usageWindow)
      ? (record.usageWindow as FreshApiKeysUsageWindow)
      : DEFAULT_FRESH_API_KEYS_UI_STATE.usageWindow;

  return {
    viewMode,
    pageSize,
    sortBy: {
      key: sortKey,
      direction: sortDirection,
    },
    usageWindow,
  };
}

export function readFreshApiKeysUiState(): FreshApiKeysUiState {
  if (typeof window === 'undefined') {
    return cloneDefaultFreshApiKeysUiState();
  }

  try {
    const storage = window.localStorage;
    if (!storage || typeof storage.getItem !== 'function') {
      return cloneDefaultFreshApiKeysUiState();
    }
    const raw = storage.getItem(FRESH_API_KEYS_UI_STORAGE_KEY);
    if (!raw) {
      return cloneDefaultFreshApiKeysUiState();
    }
    return normalizeFreshApiKeysUiState(JSON.parse(raw));
  } catch {
    return cloneDefaultFreshApiKeysUiState();
  }
}

export function writeFreshApiKeysUiState(state: FreshApiKeysUiState): void {
  if (typeof window === 'undefined') {
    return;
  }

  try {
    const storage = window.localStorage;
    if (!storage || typeof storage.setItem !== 'function') {
      return;
    }
    storage.setItem(
      FRESH_API_KEYS_UI_STORAGE_KEY,
      JSON.stringify(normalizeFreshApiKeysUiState(state))
    );
  } catch {
    // Ignore storage quota, disabled storage, or private browsing errors
  }
}
