import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  ACCOUNT_ACTION_CANDIDATES_DEFAULT_PAGE_SIZE,
  ACCOUNT_ACTION_CANDIDATES_PAGE_SIZE_OPTIONS,
  ACCOUNT_ACTION_CANDIDATES_STATUS_FILTERS,
  ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY,
  getDefaultAccountActionCandidatesUiState,
  normalizeAccountActionCandidateStatusFilter,
  normalizeAccountActionCandidatesPageSize,
  normalizeAccountActionCandidatesUiState,
  readAccountActionCandidatesUiState,
  writeAccountActionCandidatesUiState,
} from './accountActionCandidatesUiState';

type StorageLike = {
  getItem: (key: string) => string | null;
  setItem: (key: string, value: string) => void;
  removeItem: (key: string) => void;
  clear: () => void;
};

const createMemoryStorage = (): StorageLike => {
  const store = new Map<string, string>();
  return {
    getItem: (key) => (store.has(key) ? (store.get(key) as string) : null),
    setItem: (key, value) => {
      store.set(key, value);
    },
    removeItem: (key) => {
      store.delete(key);
    },
    clear: () => {
      store.clear();
    },
  };
};

const originalWindow = (globalThis as { window?: unknown }).window;

describe('accountActionCandidatesUiState', () => {
  let storage: StorageLike;

  beforeEach(() => {
    storage = createMemoryStorage();
    (globalThis as { window?: unknown }).window = { localStorage: storage };
  });

  afterEach(() => {
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      (globalThis as { window?: unknown }).window = originalWindow;
    }
  });

  it('normalizes status filter and page size against strict whitelists', () => {
    expect(ACCOUNT_ACTION_CANDIDATES_STATUS_FILTERS).toEqual([
      'pending',
      'all',
      'ignored',
      'resolved',
      'deleted',
    ]);
    expect(ACCOUNT_ACTION_CANDIDATES_DEFAULT_PAGE_SIZE).toBe(20);
    expect(ACCOUNT_ACTION_CANDIDATES_PAGE_SIZE_OPTIONS).toEqual([20, 50, 100]);

    expect(normalizeAccountActionCandidateStatusFilter('ignored')).toBe('ignored');
    expect(normalizeAccountActionCandidateStatusFilter('resolved')).toBe('resolved');
    expect(normalizeAccountActionCandidateStatusFilter('deleted')).toBe('deleted');
    expect(normalizeAccountActionCandidateStatusFilter('all')).toBe('all');
    expect(normalizeAccountActionCandidateStatusFilter('invalid')).toBe('pending');
    expect(normalizeAccountActionCandidateStatusFilter(123)).toBe('pending');

    expect(normalizeAccountActionCandidatesPageSize(50)).toBe(50);
    expect(normalizeAccountActionCandidatesPageSize('100')).toBe(100);
    expect(normalizeAccountActionCandidatesPageSize(25)).toBe(20);
    expect(normalizeAccountActionCandidatesPageSize(null)).toBe(20);
  });

  it('normalizes full ui state and handles partial legacy JSON backward compatibility', () => {
    expect(normalizeAccountActionCandidatesUiState(null)).toEqual(
      getDefaultAccountActionCandidatesUiState()
    );
    expect(
      normalizeAccountActionCandidatesUiState({
        filter: 'resolved',
      })
    ).toEqual({
      filter: 'resolved',
      pageSize: 20,
    });
    expect(
      normalizeAccountActionCandidatesUiState({
        pageSize: 100,
      })
    ).toEqual({
      filter: 'pending',
      pageSize: 100,
    });
    expect(
      normalizeAccountActionCandidatesUiState({
        filter: 'unknown',
        pageSize: 999,
      })
    ).toEqual(getDefaultAccountActionCandidatesUiState());
  });

  it('persists and reads ui state via localStorage', () => {
    writeAccountActionCandidatesUiState({
      filter: 'ignored',
      pageSize: 50,
    });

    expect(
      JSON.parse(storage.getItem(ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY) ?? '{}')
    ).toEqual({
      filter: 'ignored',
      pageSize: 50,
    });
    expect(readAccountActionCandidatesUiState()).toEqual({
      filter: 'ignored',
      pageSize: 50,
    });
  });

  it('degrades gracefully on missing window, invalid JSON, and throwing localStorage', () => {
    storage.setItem(ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY, '{not json');
    expect(readAccountActionCandidatesUiState()).toEqual(
      getDefaultAccountActionCandidatesUiState()
    );

    delete (globalThis as { window?: unknown }).window;
    expect(() => writeAccountActionCandidatesUiState({ filter: 'all', pageSize: 100 })).not.toThrow();
    expect(readAccountActionCandidatesUiState()).toEqual(
      getDefaultAccountActionCandidatesUiState()
    );

    (globalThis as { window?: unknown }).window = {
      localStorage: {
        getItem: () => {
          throw new Error('blocked');
        },
        setItem: () => {
          throw new Error('quota');
        },
      },
    };
    expect(() => writeAccountActionCandidatesUiState({ filter: 'all', pageSize: 100 })).not.toThrow();
    expect(readAccountActionCandidatesUiState()).toEqual(
      getDefaultAccountActionCandidatesUiState()
    );
  });
});
