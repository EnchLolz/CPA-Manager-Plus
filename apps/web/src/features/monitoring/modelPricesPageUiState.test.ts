import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY,
  MODEL_PRICE_DEFAULT_PAGE_SIZE,
  MODEL_PRICE_PAGE_SIZE_OPTIONS,
  getDefaultModelPricesPageUiState,
  normalizeModelPriceFilter,
  normalizeModelPricePageSize,
  normalizeModelPricesPageUiState,
  readModelPricesPageUiState,
  writeModelPricesPageUiState,
} from './modelPricesPageUiState';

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

describe('modelPricesPageUiState', () => {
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

  it('normalizes filter values', () => {
    expect(normalizeModelPriceFilter('missing')).toBe('missing');
    expect(normalizeModelPriceFilter('candidates')).toBe('candidates');
    expect(normalizeModelPriceFilter('bad')).toBe('all');
  });

  it('normalizes pageSize against allowed options', () => {
    expect(MODEL_PRICE_DEFAULT_PAGE_SIZE).toBe(50);
    expect(MODEL_PRICE_PAGE_SIZE_OPTIONS).toEqual([20, 50, 100]);
    expect(normalizeModelPricePageSize(20)).toBe(20);
    expect(normalizeModelPricePageSize('100')).toBe(100);
    expect(normalizeModelPricePageSize(25)).toBe(50);
    expect(normalizeModelPricePageSize(undefined)).toBe(50);
    expect(normalizeModelPricePageSize(null)).toBe(50);
  });

  it('normalizes page state from arbitrary input and preserves backward compatibility', () => {
    expect(normalizeModelPricesPageUiState(null)).toEqual(getDefaultModelPricesPageUiState());
    expect(
      normalizeModelPricesPageUiState({
        search: 'gpt',
        filter: 'saved',
      })
    ).toEqual({
      search: 'gpt',
      filter: 'saved',
      pageSize: 50,
    });
    expect(
      normalizeModelPricesPageUiState({
        search: 'gpt',
        filter: 'saved',
        pageSize: 100,
      })
    ).toEqual({
      search: 'gpt',
      filter: 'saved',
      pageSize: 100,
    });
    expect(
      normalizeModelPricesPageUiState({
        search: 123,
        filter: 'unknown',
        pageSize: 999,
      })
    ).toEqual(getDefaultModelPricesPageUiState());
  });

  it('persists and reads ui state via localStorage', () => {
    writeModelPricesPageUiState({ search: 'claude', filter: 'missing', pageSize: 20 });
    expect(JSON.parse(storage.getItem(MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY) ?? '{}')).toEqual({
      search: 'claude',
      filter: 'missing',
      pageSize: 20,
    });
    expect(readModelPricesPageUiState()).toEqual({
      search: 'claude',
      filter: 'missing',
      pageSize: 20,
    });
  });

  it('returns defaults when stored payload is invalid JSON or storage throws', () => {
    storage.setItem(MODEL_PRICES_PAGE_UI_STATE_STORAGE_KEY, '{not json');
    expect(readModelPricesPageUiState()).toEqual(getDefaultModelPricesPageUiState());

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
    expect(() =>
      writeModelPricesPageUiState({ search: 'gpt', filter: 'saved', pageSize: 100 })
    ).not.toThrow();
    expect(readModelPricesPageUiState()).toEqual(getDefaultModelPricesPageUiState());
  });
});
