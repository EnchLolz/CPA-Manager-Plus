import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  DEFAULT_MONITORING_DATA_TAB,
  MONITORING_CENTER_UI_STATE_STORAGE_KEY,
  MONITORING_DATA_TABS,
  getDefaultMonitoringCenterUiState,
  normalizeMonitoringCenterUiState,
  normalizeMonitoringApiKeyHashes,
  normalizeMonitoringAutoRefreshMs,
  normalizeMonitoringDataTab,
  normalizeMonitoringStatusFilter,
  normalizeMonitoringTimeRange,
  readMonitoringCenterUiState,
  writeMonitoringCenterUiState,
} from './monitoringCenterUiState';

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

describe('monitoringCenterUiState', () => {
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

  it('falls back to default tab for unknown values', () => {
    expect(normalizeMonitoringDataTab('weird')).toBe(DEFAULT_MONITORING_DATA_TAB);
    expect(normalizeMonitoringDataTab(undefined)).toBe(DEFAULT_MONITORING_DATA_TAB);
    expect(normalizeMonitoringDataTab(42)).toBe(DEFAULT_MONITORING_DATA_TAB);
    expect(DEFAULT_MONITORING_DATA_TAB).toBe('realtime');
    expect(MONITORING_DATA_TABS).toEqual(['realtime', 'accounts', 'apiKeys']);
  });

  it('keeps known tab ids during normalization', () => {
    expect(normalizeMonitoringDataTab('accounts')).toBe('accounts');
    expect(normalizeMonitoringDataTab('apiKeys')).toBe('apiKeys');
    expect(normalizeMonitoringDataTab('realtime')).toBe('realtime');
  });

  it('normalizes persisted filter fields', () => {
    expect(normalizeMonitoringTimeRange('30d')).toBe('custom');
    expect(normalizeMonitoringTimeRange('14d')).toBe('today');
    expect(normalizeMonitoringTimeRange('all')).toBe('today');
    expect(normalizeMonitoringTimeRange('this_week')).toBe('this_week');
    expect(normalizeMonitoringTimeRange('yesterday')).toBe('yesterday');
    expect(normalizeMonitoringTimeRange('bad')).toBe('today');
    expect(normalizeMonitoringStatusFilter('failed')).toBe('failed');
    expect(normalizeMonitoringStatusFilter('bad')).toBe('all');
    expect(normalizeMonitoringAutoRefreshMs(30000)).toBe('30000');
    expect(normalizeMonitoringAutoRefreshMs('123')).toBe('30000');
  });


  it('migrates legacy persisted ranges to the shared contract', () => {
    const expectMigrated = (legacy: '7d' | '30d', days: number) => {
      const before = Date.now();
      const state = normalizeMonitoringCenterUiState({ timeRange: legacy });
      const after = Date.now();
      expect(state.timeRange).toBe('custom');
      const startMs = new Date(state.customStartInput).getTime();
      const endMs = new Date(state.customEndInput).getTime();
      const windowMs = 24 * 60 * 60 * 1000;
      expect(startMs).toBeGreaterThanOrEqual(before - days * windowMs - 60_000);
      expect(startMs).toBeLessThanOrEqual(after - days * windowMs + 60_000);
      expect(endMs).toBeGreaterThanOrEqual(before - 60_000);
      expect(endMs).toBeLessThanOrEqual(after + 60_000);
    };
    expectMigrated('7d', 7);
    expectMigrated('30d', 30);
    // Legacy rolling presets replace stale persisted custom inputs with fresh bounds.
    const migratedWithStaleInputs = normalizeMonitoringCenterUiState({
      timeRange: '7d',
      customStartInput: '2026-05-01T00:00',
      customEndInput: '2026-05-02T00:00',
    });
    expect(migratedWithStaleInputs.timeRange).toBe('custom');
    expect(migratedWithStaleInputs.customStartInput).not.toBe('2026-05-01T00:00');
    expect(migratedWithStaleInputs.customEndInput).not.toBe('2026-05-02T00:00');
    expect(
      new Date(migratedWithStaleInputs.customEndInput).getTime() -
        new Date(migratedWithStaleInputs.customStartInput).getTime()
    ).toBe(7 * 24 * 60 * 60 * 1000);
    expect(normalizeMonitoringCenterUiState({ timeRange: '14d' }).timeRange).toBe('today');
    expect(normalizeMonitoringCenterUiState({ timeRange: 'all' }).timeRange).toBe('today');
    // Persisted custom range without valid bounds falls back to the default.
    expect(normalizeMonitoringCenterUiState({ timeRange: 'custom' }).timeRange).toBe('today');
    expect(
      normalizeMonitoringCenterUiState({
        timeRange: 'custom',
        customStartInput: '2026-05-02T00:00',
        customEndInput: '2026-05-01T00:00',
      }).timeRange
    ).toBe('today');
    expect(
      normalizeMonitoringCenterUiState({
        timeRange: 'custom',
        customStartInput: '2026-05-01T00:00',
        customEndInput: '2026-05-02T00:00',
      })
    ).toMatchObject({
      timeRange: 'custom',
      customStartInput: '2026-05-01T00:00',
      customEndInput: '2026-05-02T00:00',
    });
  });

  it('normalizes ui state from arbitrary input', () => {
    expect(normalizeMonitoringCenterUiState(null)).toEqual(getDefaultMonitoringCenterUiState());
    expect(normalizeMonitoringCenterUiState({ activeDataTab: 'realtime' })).toEqual({
      ...getDefaultMonitoringCenterUiState(),
      activeDataTab: 'realtime',
    });
    expect(
      normalizeMonitoringCenterUiState({
        activeDataTab: 'nope',
        timeRange: 'custom',
        customStartInput: '2026-05-01T00:00',
        customEndInput: '2026-05-02T00:00',
        searchInput: 'gpt',
        autoRefreshMs: '60000',
        selectedAccount: 'account@example.com',
        selectedProvider: 'codex',
        selectedModel: 'gpt-5',
        selectedChannel: 'default',
        selectedApiKeyHash: 'hash',
        selectedStatus: 'failed',
        apiKeyPageSize: 50,
        realtimePageSize: 150,
      })
    ).toEqual({
      ...getDefaultMonitoringCenterUiState(),
      activeDataTab: DEFAULT_MONITORING_DATA_TAB,
      timeRange: 'custom',
      customStartInput: '2026-05-01T00:00',
      customEndInput: '2026-05-02T00:00',
      searchInput: 'gpt',
      autoRefreshMs: '60000',
      selectedAccount: 'account@example.com',
      selectedProvider: 'codex',
      selectedModel: 'gpt-5',
      selectedChannel: 'default',
      selectedApiKeyHash: 'hash',
      selectedStatus: 'failed',
      apiKeyPageSize: 50,
      realtimePageSize: 150,
    });
  });

  it('normalizes and persists multi-key selections without sentinel values', () => {
    expect(
      normalizeMonitoringApiKeyHashes([
        ' HASH-A ',
        'hash-b',
        'hash-a',
        'all',
        '__no_matching_api_key_id__',
        '',
      ])
    ).toEqual(['hash-a', 'hash-b']);

    writeMonitoringCenterUiState({
      selectedApiKeyHash: '__no_matching_api_key_id__',
      selectedApiKeyHashes: ['HASH-B', 'hash-a', 'hash-b', 'all'],
    });
    expect(readMonitoringCenterUiState()).toEqual({
      ...getDefaultMonitoringCenterUiState(),
      selectedApiKeyHash: 'hash-b',
      selectedApiKeyHashes: ['hash-b', 'hash-a'],
    });

    writeMonitoringCenterUiState({
      selectedApiKeyHash: '__no_matching_api_key_id__',
      selectedApiKeyHashes: ['all', '__no_matching_api_key_id__'],
    });
    expect(readMonitoringCenterUiState()).toEqual(getDefaultMonitoringCenterUiState());
  });

  it('persists and reads ui state via localStorage', () => {
    writeMonitoringCenterUiState({
      activeDataTab: 'apiKeys',
      timeRange: 'yesterday',
      selectedProvider: 'claude',
      apiKeyPageSize: 20,
    });
    expect(JSON.parse(storage.getItem(MONITORING_CENTER_UI_STATE_STORAGE_KEY) ?? '{}')).toEqual({
      ...getDefaultMonitoringCenterUiState(),
      activeDataTab: 'apiKeys',
      timeRange: 'yesterday',
      selectedProvider: 'claude',
      apiKeyPageSize: 20,
    });
    expect(readMonitoringCenterUiState()).toEqual({
      ...getDefaultMonitoringCenterUiState(),
      activeDataTab: 'apiKeys',
      timeRange: 'yesterday',
      selectedProvider: 'claude',
      apiKeyPageSize: 20,
    });
  });

  it('returns defaults when stored payload is invalid JSON', () => {
    storage.setItem(MONITORING_CENTER_UI_STATE_STORAGE_KEY, '{not json');
    expect(readMonitoringCenterUiState()).toEqual(getDefaultMonitoringCenterUiState());
  });
});
