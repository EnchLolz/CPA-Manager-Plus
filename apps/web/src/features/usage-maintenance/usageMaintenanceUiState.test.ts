import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ARCHIVE_STATUS_FILTERS,
  DEFAULT_PAGE_SIZE,
  DEFAULT_USAGE_MAINTENANCE_UI_STATE,
  PAGE_SIZE_OPTIONS,
  USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY,
  normalizeUsageMaintenanceUiState,
  readUsageMaintenanceUiState,
  writeUsageMaintenanceUiState,
} from './usageMaintenanceUiState';

function createMemoryStorage(): Storage {
  const store = new Map<string, string>();
  return {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(key, String(value));
    },
  };
}

describe('usageMaintenanceUiState', () => {
  beforeEach(() => {
    vi.stubGlobal('window', {
      localStorage: createMemoryStorage(),
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('uses the expected storage key and validated defaults', () => {
    expect(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY).toBe(
      'cpamp.usageMaintenance.uiState.v1'
    );
    expect(PAGE_SIZE_OPTIONS).toEqual([10, 20, 50]);
    expect(DEFAULT_PAGE_SIZE).toBe(20);
    expect(DEFAULT_USAGE_MAINTENANCE_UI_STATE).toEqual({
      pageSize: 20,
      statusFilter: 'all',
      sourceFilter: 'all',
    });
  });

  it('returns safe defaults when storage is empty or unavailable', () => {
    expect(readUsageMaintenanceUiState()).toEqual(DEFAULT_USAGE_MAINTENANCE_UI_STATE);

    vi.unstubAllGlobals();
    expect(readUsageMaintenanceUiState()).toEqual(DEFAULT_USAGE_MAINTENANCE_UI_STATE);

    vi.stubGlobal('window', {});
    expect(readUsageMaintenanceUiState()).toEqual(DEFAULT_USAGE_MAINTENANCE_UI_STATE);
  });

  it('persists and restores valid maintenance UI preferences', () => {
    writeUsageMaintenanceUiState({
      pageSize: 50,
      statusFilter: 'failed',
      sourceFilter: 'manual',
    });

    expect(window.localStorage.getItem(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY)).toBe(
      JSON.stringify({
        pageSize: 50,
        statusFilter: 'failed',
        sourceFilter: 'manual',
      })
    );
    expect(readUsageMaintenanceUiState()).toEqual({
      pageSize: 50,
      statusFilter: 'failed',
      sourceFilter: 'manual',
    });
  });

  it('accepts every whitelisted status and source filter', () => {
    for (const statusFilter of ARCHIVE_STATUS_FILTERS) {
      expect(
        normalizeUsageMaintenanceUiState({
          pageSize: 10,
          statusFilter,
          sourceFilter: 'retention',
        })
      ).toEqual({ pageSize: 10, statusFilter, sourceFilter: 'retention' });
    }
    for (const sourceFilter of ['all', 'manual', 'retention'] as const) {
      expect(
        normalizeUsageMaintenanceUiState({
          pageSize: 20,
          statusFilter: 'archived',
          sourceFilter,
        })
      ).toEqual({ pageSize: 20, statusFilter: 'archived', sourceFilter });
    }
  });

  it('falls back field-by-field when stored JSON contains invalid values', () => {
    window.localStorage.setItem(
      USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        pageSize: 30,
        statusFilter: 'completed',
        sourceFilter: 'automatic',
      })
    );

    expect(readUsageMaintenanceUiState()).toEqual({
      pageSize: 20,
      statusFilter: 'completed',
      sourceFilter: 'all',
    });

    expect(
      normalizeUsageMaintenanceUiState({
        pageSize: 50,
        statusFilter: 'paused',
        sourceFilter: 'manual',
      })
    ).toEqual({
      pageSize: 50,
      statusFilter: 'all',
      sourceFilter: 'manual',
    });
  });

  it('drops non-persisted fields such as search text and cursor state', () => {
    expect(
      normalizeUsageMaintenanceUiState({
        pageSize: 10,
        statusFilter: 'verified',
        sourceFilter: 'retention',
        searchQuery: 'run-123',
        currentCursor: 'cursor-2',
        cursorStack: ['cursor-1'],
      })
    ).toEqual({
      pageSize: 10,
      statusFilter: 'verified',
      sourceFilter: 'retention',
    });

    window.localStorage.setItem(
      USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        pageSize: 10,
        statusFilter: 'verified',
        sourceFilter: 'retention',
        searchQuery: 'run-123',
        currentCursor: 'cursor-2',
        cursorStack: ['cursor-1'],
      })
    );
    writeUsageMaintenanceUiState(readUsageMaintenanceUiState());
    expect(
      JSON.parse(window.localStorage.getItem(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY)!)
    ).toEqual({
      pageSize: 10,
      statusFilter: 'verified',
      sourceFilter: 'retention',
    });
  });

  it('handles malformed JSON, non-object inputs, and throwing localStorage gracefully', () => {
    window.localStorage.setItem(USAGE_MAINTENANCE_UI_STATE_STORAGE_KEY, '{broken');
    expect(readUsageMaintenanceUiState()).toEqual(DEFAULT_USAGE_MAINTENANCE_UI_STATE);

    expect(normalizeUsageMaintenanceUiState(null)).toEqual(
      DEFAULT_USAGE_MAINTENANCE_UI_STATE
    );
    expect(normalizeUsageMaintenanceUiState(['failed'])).toEqual(
      DEFAULT_USAGE_MAINTENANCE_UI_STATE
    );
    expect(normalizeUsageMaintenanceUiState('failed')).toEqual(
      DEFAULT_USAGE_MAINTENANCE_UI_STATE
    );

    vi.stubGlobal('window', {
      localStorage: {
        getItem: () => {
          throw new Error('blocked');
        },
        setItem: () => {
          throw new Error('quota');
        },
      },
    });

    expect(readUsageMaintenanceUiState()).toEqual(DEFAULT_USAGE_MAINTENANCE_UI_STATE);
    expect(() =>
      writeUsageMaintenanceUiState(DEFAULT_USAGE_MAINTENANCE_UI_STATE)
    ).not.toThrow();
  });
});
