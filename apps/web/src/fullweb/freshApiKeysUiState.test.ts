import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  DEFAULT_FRESH_API_KEYS_UI_STATE,
  FRESH_API_KEYS_UI_STORAGE_KEY,
  normalizeFreshApiKeysUiState,
  readFreshApiKeysUiState,
  writeFreshApiKeysUiState,
  type FreshApiKeysUiState,
} from './freshApiKeysUiState';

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

describe('freshApiKeysUiState', () => {
  beforeEach(() => {
    vi.stubGlobal('window', {
      localStorage: createMemoryStorage(),
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('returns safe defaults when storage is empty, window is missing, or window.localStorage is missing', () => {
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);

    const readResult = readFreshApiKeysUiState();
    readResult.sortBy.key = 'name';
    expect(DEFAULT_FRESH_API_KEYS_UI_STATE.sortBy.key).toBe('created');

    vi.stubGlobal('window', {});
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(() => writeFreshApiKeysUiState(DEFAULT_FRESH_API_KEYS_UI_STATE)).not.toThrow();

    vi.unstubAllGlobals();
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(() => writeFreshApiKeysUiState(DEFAULT_FRESH_API_KEYS_UI_STATE)).not.toThrow();
  });

  it('persists and restores valid workspace UI preferences', () => {
    const state: FreshApiKeysUiState = {
      viewMode: 'cards',
      pageSize: 50,
      sortBy: {
        key: 'cost',
        direction: 'asc',
      },
      usageWindow: '7d',
    };

    writeFreshApiKeysUiState(state);

    expect(window.localStorage.getItem(FRESH_API_KEYS_UI_STORAGE_KEY)).toBe(JSON.stringify(state));
    expect(readFreshApiKeysUiState()).toEqual(state);

    const secondState: FreshApiKeysUiState = {
      viewMode: 'table',
      pageSize: 10,
      sortBy: {
        key: 'tokens',
        direction: 'desc',
      },
      usageWindow: '30d',
    };
    writeFreshApiKeysUiState(secondState);
    expect(readFreshApiKeysUiState()).toEqual(secondState);
  });

  it('supports partial payloads and backward-compatible missing fields', () => {
    window.localStorage.setItem(
      FRESH_API_KEYS_UI_STORAGE_KEY,
      JSON.stringify({
        viewMode: 'cards',
        sortBy: {
          key: 'recent',
        },
      })
    );

    expect(readFreshApiKeysUiState()).toEqual({
      viewMode: 'cards',
      pageSize: 20,
      sortBy: {
        key: 'recent',
        direction: 'desc',
      },
      usageWindow: '24h',
    });

    expect(
      normalizeFreshApiKeysUiState({
        usageWindow: '30d',
        sortBy: {
          direction: 'asc',
        },
      })
    ).toEqual({
      viewMode: 'table',
      pageSize: 20,
      sortBy: {
        key: 'created',
        direction: 'asc',
      },
      usageWindow: '30d',
    });
  });

  it('rejects out-of-range or non-whitelisted values field-by-field and strips unexpected keys', () => {
    const payload = {
      viewMode: 'grid',
      pageSize: 99,
      sortBy: {
        key: 'toString',
        direction: 'sideways',
      },
      usageWindow: '90d',
      secret: 'cpamp_sk_should_never_persist',
      search: 'alpha',
      filter: 'all',
      runtimeFilter: 'attention',
      workspaceTab: 'access',
    };

    expect(normalizeFreshApiKeysUiState(payload)).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);

    window.localStorage.setItem(
      FRESH_API_KEYS_UI_STORAGE_KEY,
      JSON.stringify({
        viewMode: 'cards',
        pageSize: 25,
        sortBy: {
          key: 'calls24h',
          direction: 'invalid',
        },
        usageWindow: '7d',
      })
    );

    expect(readFreshApiKeysUiState()).toEqual({
      viewMode: 'cards',
      pageSize: 20,
      sortBy: {
        key: 'calls24h',
        direction: 'desc',
      },
      usageWindow: '7d',
    });

    expect(normalizeFreshApiKeysUiState({ pageSize: '50', sortBy: ['created'] })).toEqual(
      DEFAULT_FRESH_API_KEYS_UI_STATE
    );

    writeFreshApiKeysUiState(payload as unknown as FreshApiKeysUiState);
    const written = JSON.parse(
      window.localStorage.getItem(FRESH_API_KEYS_UI_STORAGE_KEY) || '{}'
    ) as Record<string, unknown>;
    expect(Object.keys(written).sort()).toEqual(['pageSize', 'sortBy', 'usageWindow', 'viewMode']);
  });

  it('handles malformed JSON, non-object inputs, and throwing/incomplete localStorage gracefully', () => {
    window.localStorage.setItem(FRESH_API_KEYS_UI_STORAGE_KEY, '{broken');
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);

    expect(normalizeFreshApiKeysUiState(null)).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(normalizeFreshApiKeysUiState(undefined)).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(normalizeFreshApiKeysUiState('cards')).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(normalizeFreshApiKeysUiState(['cards'])).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);

    // window without .localStorage while global localStorage throws
    vi.stubGlobal('window', { location: new URL('https://manager.example/console') });
    vi.stubGlobal('localStorage', {
      setItem: vi.fn(() => {
        throw new Error('forbidden');
      }),
    });
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(() => writeFreshApiKeysUiState(DEFAULT_FRESH_API_KEYS_UI_STATE)).not.toThrow();
    expect(localStorage.setItem).not.toHaveBeenCalled();

    // window.localStorage with throwing getItem / setItem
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
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(() => writeFreshApiKeysUiState(DEFAULT_FRESH_API_KEYS_UI_STATE)).not.toThrow();

    // window.localStorage getter itself throws (strict sandboxed environments)
    const strictWindow = {};
    Object.defineProperty(strictWindow, 'localStorage', {
      get() {
        throw new Error('SecurityError');
      },
    });
    vi.stubGlobal('window', strictWindow);
    expect(readFreshApiKeysUiState()).toEqual(DEFAULT_FRESH_API_KEYS_UI_STATE);
    expect(() => writeFreshApiKeysUiState(DEFAULT_FRESH_API_KEYS_UI_STATE)).not.toThrow();
  });
});
