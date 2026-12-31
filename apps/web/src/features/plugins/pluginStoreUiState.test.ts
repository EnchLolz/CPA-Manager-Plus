import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  DEFAULT_PLUGIN_STORE_UI_STATE,
  PLUGIN_STORE_UI_STATE_STORAGE_KEY,
  STORE_DEFAULT_PAGE_SIZE,
  STORE_PAGE_SIZE_OPTIONS,
  normalizePluginStoreUiState,
  readPluginStoreUiState,
  writePluginStoreUiState,
} from './pluginStoreUiState';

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

describe('pluginStoreUiState', () => {
  beforeEach(() => {
    vi.stubGlobal('window', {
      localStorage: createMemoryStorage(),
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('uses the expected storage key and validated defaults', () => {
    expect(PLUGIN_STORE_UI_STATE_STORAGE_KEY).toBe('cpamp.pluginStore.uiState.v1');
    expect(STORE_PAGE_SIZE_OPTIONS).toEqual([20, 40, 80]);
    expect(STORE_DEFAULT_PAGE_SIZE).toBe(20);
    expect(DEFAULT_PLUGIN_STORE_UI_STATE).toEqual({
      pageSize: 20,
      statusFilter: 'all',
    });
  });

  it('returns safe defaults when storage is empty or unavailable', () => {
    expect(readPluginStoreUiState()).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);

    vi.unstubAllGlobals();
    expect(readPluginStoreUiState()).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);

    vi.stubGlobal('window', {});
    expect(readPluginStoreUiState()).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);
  });

  it('persists and restores valid plugin store UI preferences', () => {
    writePluginStoreUiState({ pageSize: 80, statusFilter: 'updates' });

    expect(window.localStorage.getItem(PLUGIN_STORE_UI_STATE_STORAGE_KEY)).toBe(
      JSON.stringify({ pageSize: 80, statusFilter: 'updates' })
    );
    expect(readPluginStoreUiState()).toEqual({ pageSize: 80, statusFilter: 'updates' });
  });

  it('accepts every whitelisted page size and status filter', () => {
    for (const pageSize of STORE_PAGE_SIZE_OPTIONS) {
      expect(normalizePluginStoreUiState({ pageSize, statusFilter: 'installed' })).toEqual({
        pageSize,
        statusFilter: 'installed',
      });
    }
    for (const statusFilter of ['all', 'installed', 'notInstalled', 'updates'] as const) {
      expect(normalizePluginStoreUiState({ pageSize: 40, statusFilter })).toEqual({
        pageSize: 40,
        statusFilter,
      });
    }
  });

  it('falls back field-by-field when stored JSON contains invalid values', () => {
    window.localStorage.setItem(
      PLUGIN_STORE_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        pageSize: 30,
        statusFilter: 'notInstalled',
      })
    );

    expect(readPluginStoreUiState()).toEqual({
      pageSize: 20,
      statusFilter: 'notInstalled',
    });

    expect(
      normalizePluginStoreUiState({
        pageSize: 40,
        statusFilter: 'pending',
      })
    ).toEqual({
      pageSize: 40,
      statusFilter: 'all',
    });
  });

  it('drops non-persisted fields such as search text and install modal state', () => {
    expect(
      normalizePluginStoreUiState({
        pageSize: 40,
        statusFilter: 'installed',
        filter: 'demo',
        installOptionsEntry: { id: 'demo' },
      })
    ).toEqual({ pageSize: 40, statusFilter: 'installed' });

    window.localStorage.setItem(
      PLUGIN_STORE_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        pageSize: 40,
        statusFilter: 'installed',
        filter: 'demo',
        installOptionsEntry: { id: 'demo' },
      })
    );
    writePluginStoreUiState(readPluginStoreUiState());
    expect(
      JSON.parse(window.localStorage.getItem(PLUGIN_STORE_UI_STATE_STORAGE_KEY)!)
    ).toEqual({ pageSize: 40, statusFilter: 'installed' });
  });

  it('handles malformed JSON, non-object inputs, and throwing localStorage gracefully', () => {
    window.localStorage.setItem(PLUGIN_STORE_UI_STATE_STORAGE_KEY, '{broken');
    expect(readPluginStoreUiState()).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);

    expect(normalizePluginStoreUiState(null)).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);
    expect(normalizePluginStoreUiState(['updates'])).toEqual(
      DEFAULT_PLUGIN_STORE_UI_STATE
    );
    expect(normalizePluginStoreUiState('updates')).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);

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

    expect(readPluginStoreUiState()).toEqual(DEFAULT_PLUGIN_STORE_UI_STATE);
    expect(() => writePluginStoreUiState(DEFAULT_PLUGIN_STORE_UI_STATE)).not.toThrow();
  });
});
