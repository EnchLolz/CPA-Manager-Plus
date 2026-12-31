import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  CODEX_INSPECTION_DEFAULT_RESULT_PAGE_SIZE,
  CODEX_INSPECTION_LOG_LEVEL_FILTERS,
  CODEX_INSPECTION_UI_STATE_STORAGE_KEY,
  getDefaultCodexInspectionUiState,
  hasStoredCodexInspectionUiState,
  normalizeCodexInspectionHandlingFilter,
  normalizeCodexInspectionLogLevelFilter,
  normalizeCodexInspectionResultPageSize,
  normalizeCodexInspectionUiState,
  readCodexInspectionUiState,
  writeCodexInspectionUiState,
} from './codexInspectionUiState';
import { CODEX_INSPECTION_RESULT_PAGE_SIZE_OPTIONS, HANDLING_FILTERS } from './codexInspectionPresentation';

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

describe('codexInspectionUiState', () => {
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

  it('normalizes all five preference fields against strict whitelists', () => {
    expect(CODEX_INSPECTION_DEFAULT_RESULT_PAGE_SIZE).toBe(
      CODEX_INSPECTION_RESULT_PAGE_SIZE_OPTIONS[0]
    );
    expect(HANDLING_FILTERS).toEqual(['all', 'pending', 'no_action']);
    expect(CODEX_INSPECTION_LOG_LEVEL_FILTERS).toEqual([
      'all',
      'info',
      'success',
      'warning',
      'error',
    ]);

    expect(normalizeCodexInspectionResultPageSize(50)).toBe(50);
    expect(normalizeCodexInspectionResultPageSize('100')).toBe(100);
    expect(normalizeCodexInspectionResultPageSize(15)).toBe(20);
    expect(normalizeCodexInspectionResultPageSize('bad')).toBe(20);

    expect(normalizeCodexInspectionHandlingFilter('pending')).toBe('pending');
    expect(normalizeCodexInspectionHandlingFilter('no_action')).toBe('no_action');
    expect(normalizeCodexInspectionHandlingFilter('other')).toBe('all');

    expect(normalizeCodexInspectionLogLevelFilter('warning')).toBe('warning');
    expect(normalizeCodexInspectionLogLevelFilter('error')).toBe('error');
    expect(normalizeCodexInspectionLogLevelFilter('debug')).toBe('all');

    expect(
      normalizeCodexInspectionUiState({
        resultPageSize: 100,
        handlingFilter: 'pending',
        logLevelFilter: 'error',
        logsCollapsed: true,
        actionFilter: 'http_401',
      })
    ).toEqual({
      resultPageSize: 100,
      handlingFilter: 'pending',
      logLevelFilter: 'error',
      logsCollapsed: true,
      actionFilter: 'reauth',
    });

    expect(
      normalizeCodexInspectionUiState({
        resultPageSize: 999,
        handlingFilter: 'invalid',
        logLevelFilter: 'invalid',
        logsCollapsed: 'yes',
        actionFilter: 'invalid',
      })
    ).toEqual(getDefaultCodexInspectionUiState());
  });

  it('isolates local and server preferences under the shared storage key', () => {
    expect(hasStoredCodexInspectionUiState('local')).toBe(false);
    expect(hasStoredCodexInspectionUiState('server')).toBe(false);

    writeCodexInspectionUiState('local', {
      resultPageSize: 50,
      handlingFilter: 'pending',
      logLevelFilter: 'warning',
      logsCollapsed: true,
      actionFilter: 'delete',
    });

    expect(hasStoredCodexInspectionUiState('local')).toBe(true);
    expect(hasStoredCodexInspectionUiState('server')).toBe(false);
    expect(readCodexInspectionUiState('server')).toEqual(getDefaultCodexInspectionUiState());

    writeCodexInspectionUiState('server', {
      resultPageSize: 100,
      handlingFilter: 'no_action',
      logLevelFilter: 'error',
      logsCollapsed: false,
      actionFilter: 'disable',
    });

    expect(readCodexInspectionUiState('local')).toEqual({
      resultPageSize: 50,
      handlingFilter: 'pending',
      logLevelFilter: 'warning',
      logsCollapsed: true,
      actionFilter: 'delete',
    });
    expect(readCodexInspectionUiState('server')).toEqual({
      resultPageSize: 100,
      handlingFilter: 'no_action',
      logLevelFilter: 'error',
      logsCollapsed: false,
      actionFilter: 'disable',
    });
  });

  it('uses legacyFallback only when the new key has no stored entry for that mode', () => {
    expect(
      readCodexInspectionUiState('local', {
        legacyFallback: { logsCollapsed: true, actionFilter: 'delete' },
      })
    ).toEqual({
      resultPageSize: 20,
      handlingFilter: 'all',
      logLevelFilter: 'all',
      logsCollapsed: true,
      actionFilter: 'delete',
    });

    writeCodexInspectionUiState('local', {
      resultPageSize: 50,
      handlingFilter: 'pending',
      logLevelFilter: 'info',
      logsCollapsed: false,
      actionFilter: 'keep',
    });

    expect(
      readCodexInspectionUiState('local', {
        legacyFallback: { logsCollapsed: true, actionFilter: 'delete' },
      })
    ).toEqual({
      resultPageSize: 50,
      handlingFilter: 'pending',
      logLevelFilter: 'info',
      logsCollapsed: false,
      actionFilter: 'keep',
    });
  });

  it('preserves backward compatibility for partial stored payloads and degrades cleanly when storage fails', () => {
    storage.setItem(
      CODEX_INSPECTION_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        local: {
          resultPageSize: 50,
        },
      })
    );
    expect(readCodexInspectionUiState('local')).toEqual({
      resultPageSize: 50,
      handlingFilter: 'all',
      logLevelFilter: 'all',
      logsCollapsed: false,
      actionFilter: 'all',
    });

    storage.setItem(CODEX_INSPECTION_UI_STATE_STORAGE_KEY, '{corrupt');
    expect(readCodexInspectionUiState('local')).toEqual(getDefaultCodexInspectionUiState());

    delete (globalThis as { window?: unknown }).window;
    expect(() => writeCodexInspectionUiState('local', { resultPageSize: 50 })).not.toThrow();
    expect(readCodexInspectionUiState('local')).toEqual(getDefaultCodexInspectionUiState());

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
    expect(() => writeCodexInspectionUiState('server', { resultPageSize: 100 })).not.toThrow();
    expect(readCodexInspectionUiState('server')).toEqual(getDefaultCodexInspectionUiState());
  });
});
