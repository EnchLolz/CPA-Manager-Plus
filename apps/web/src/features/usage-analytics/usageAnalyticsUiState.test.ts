import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getCustomQuickRangeBounds } from '@/components/usage/timeRangePresets';
import { USAGE_ANALYTICS_DEFAULT_FILTERS } from './usageAnalyticsModel';
import {
  CANONICAL_ANALYTICS_TABS,
  USAGE_ANALYTICS_UI_STATE_STORAGE_KEY,
  buildUsageAnalyticsSearchParams,
  buildUsageAnalyticsUiStateFromSearchParams,
  getDefaultUsageAnalyticsUiState,
  normalizeUsageAnalyticsDisplayState,
  normalizeUsageAnalyticsFilters,
  normalizeUsageAnalyticsUiState,
  readUsageAnalyticsUiState,
  resolveAnalyticsFocusHint,
  resolveCanonicalAnalyticsTab,
  writeUsageAnalyticsUiState,
  type UsageAnalyticsDisplayState,
} from './usageAnalyticsUiState';

const SAMPLE_START_MS = Date.UTC(2026, 5, 1, 0, 0, 0);
const SAMPLE_END_MS = Date.UTC(2026, 5, 1, 1, 0, 0);

const defaultDisplay: UsageAnalyticsDisplayState = {
  metric: 'cost',
  groupBy: 'total',
  compare: false,
  anatomyScope: 'all',
  keyComparisonView: 'table',
  heatmapMetric: 'requestCount',
  heatmapScaleMode: 'absolute',
  advancedOpen: false,
  tpsMode: 'exclude_ttft',
  perfDimension: 'model',
  perfView: 'tps',
};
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

describe('usageAnalyticsUiState', () => {
  let storage: StorageLike;

  beforeEach(() => {
    storage = createMemoryStorage();
    vi.stubGlobal('window', { localStorage: storage });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('uses insights + today defaults when storage is empty', () => {
    expect(CANONICAL_ANALYTICS_TABS).toEqual(['insights', 'performance', 'rhythm']);
    expect(getDefaultUsageAnalyticsUiState()).toEqual({
      activeTab: 'insights',
      filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
      display: defaultDisplay,
    });
    expect(readUsageAnalyticsUiState()).toEqual(getDefaultUsageAnalyticsUiState());
    expect(readUsageAnalyticsUiState().filters.timeRange).toBe('today');
  });

  it('normalizes persisted filters including credential and clientCategory while stripping removed fields', () => {
    const filters = normalizeUsageAnalyticsFilters({
      timeRange: 'custom',
      customRange: { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS },
      granularity: 'day',
      model: ' gpt-4o ',
      apiKeyHash: ' hash ',
      provider: '',
      authFile: 'auth.json',
      credential: ' auth-idx-1 ',
      clientCategory: ' ide ',
      status: 'failed',
      searchQuery: 'req-42',
      minLatencyMs: '10000',
      cacheStatus: 'hit',
      apiKeyKeyword: 'key',
      requestType: 'codex',
      projectId: 'project-a',
      excludeZeroToken: true,
    });

    expect(filters).toEqual({
      ...USAGE_ANALYTICS_DEFAULT_FILTERS,
      timeRange: 'custom',
      customRange: { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS },
      granularity: 'day',
      model: 'gpt-4o',
      apiKeyHash: 'hash',
      provider: 'all',
      authFile: 'auth.json',
      credential: 'auth-idx-1',
      clientCategory: 'ide',
      status: 'failed',
      searchQuery: 'req-42',
      minLatencyMs: '10000',
      cacheStatus: 'hit',
      apiKeyKeyword: 'key',
    });
    expect('requestType' in filters).toBe(false);
    expect('projectId' in filters).toBe(false);
    expect('excludeZeroToken' in filters).toBe(false);
  });

  it('falls back to safe defaults for dirty persisted values', () => {
    expect(
      normalizeUsageAnalyticsUiState({
        activeTab: 'bogus',
        filters: {
          timeRange: 'custom',
          customRange: { startMs: 3_000, endMs: 2_000 },
          granularity: 'bad',
          status: 'bad',
          minLatencyMs: '1',
          cacheStatus: 'read',
          model: '',
          searchQuery: 42,
        },
      })
    ).toEqual({
      activeTab: 'insights',
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        model: 'all',
      },
      display: defaultDisplay,
    });
  });

  it('normalizes persisted display preferences and rejects dirty values', () => {
    expect(
      normalizeUsageAnalyticsUiState({
        display: {
          metric: 'tokens',
          groupBy: 'api_key',
          compare: true,
          anatomyScope: 'net',
          keyComparisonView: 'matrix',
          heatmapMetric: 'failureRate',
          heatmapScaleMode: 'byHour',
          advancedOpen: true,
        },
      })
    ).toEqual({
      activeTab: 'insights',
      filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
      display: {
        metric: 'tokens',
        groupBy: 'apiKey',
        compare: true,
        anatomyScope: 'net',
        keyComparisonView: 'matrix',
        heatmapMetric: 'failureRate',
        heatmapScaleMode: 'byHour',
        advancedOpen: true,
        tpsMode: 'exclude_ttft',
        perfDimension: 'model',
        perfView: 'tps',
      },
    });

    expect(
      normalizeUsageAnalyticsDisplayState({
        metric: 'bad',
        groupBy: 'bad',
        compare: 'yes',
        anatomyScope: 'bad',
        keyComparisonView: 'bogus',
        heatmapMetric: 'bad',
        heatmapScaleMode: 'relative',
        advancedOpen: 'true',
      })
    ).toEqual(defaultDisplay);
  });

  it('migrates legacy persisted tabs and 7d time range to canonical phase-2 state', () => {
    const nowMs = 1_800_000_000_000;
    storage.setItem(
      USAGE_ANALYTICS_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        activeTab: 'trends',
        filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: '7d' } as Record<string, unknown>,
      })
    );

    const state = readUsageAnalyticsUiState(nowMs);
    expect(state.activeTab).toBe('performance');
    expect(state.filters.timeRange).toBe('custom');
    expect(state.filters.customRange).toEqual(getCustomQuickRangeBounds('7d', nowMs));
    expect(state.display).toEqual(defaultDisplay);
  });

  it('migrates legacy persisted 24h/7d/30d presets to custom rolling bounds', () => {
    const nowMs = 1_800_000_000_000;
    for (const legacy of ['24h', '7d', '30d'] as const) {
      const filters = normalizeUsageAnalyticsFilters(
        { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: legacy } as Record<string, unknown>,
        nowMs
      );
      expect(filters.timeRange).toBe('custom');
      expect(filters.customRange).toEqual(getCustomQuickRangeBounds(legacy, nowMs));
    }
    const unknown = normalizeUsageAnalyticsFilters(
      { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: '14d' } as Record<string, unknown>,
      nowMs
    );
    expect(unknown.timeRange).toBe('today');
    expect(unknown.customRange).toBeNull();
  });

  it('persists and reads filters via localStorage', () => {
    const customRange = { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS };
    writeUsageAnalyticsUiState({
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'custom',
        customRange,
        model: 'gpt-4o',
        credential: 'auth-idx-1',
        clientCategory: 'cli',
        cacheStatus: 'miss',
      },
    });

    expect(JSON.parse(storage.getItem(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY) ?? '{}')).toEqual({
      activeTab: 'insights',
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'custom',
        customRange,
        model: 'gpt-4o',
        credential: 'auth-idx-1',
        clientCategory: 'cli',
        cacheStatus: 'miss',
      },
      display: defaultDisplay,
    });
  });

  it('merges display and filter patches without clobbering each other and strips transient apiKey scope', () => {
    writeUsageAnalyticsUiState({
      display: {
        metric: 'tokens',
        groupBy: 'model',
        compare: true,
      },
    });
    writeUsageAnalyticsUiState({ filters: { model: 'gpt-4o' } });
    writeUsageAnalyticsUiState({ display: { advancedOpen: true } });

    expect(readUsageAnalyticsUiState()).toEqual({
      activeTab: 'insights',
      filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, model: 'gpt-4o' },
      display: {
        ...defaultDisplay,
        metric: 'tokens',
        groupBy: 'model',
        compare: true,
        advancedOpen: true,
      },
    });

    writeUsageAnalyticsUiState({
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        apiKeyId: 'key_prod',
        apiKeyHashes: ['hash-active'],
        apiKeyHash: '__no_matching_api_key_id__',
      },
    });
    const stored = JSON.parse(storage.getItem(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY) ?? '{}');
    expect(stored.filters).not.toHaveProperty('apiKeyId');
    expect(stored.filters).not.toHaveProperty('apiKeyHashes');
    expect(stored.filters.apiKeyHash).toBe('all');
    expect(stored.display.metric).toBe('tokens');
    expect(stored.display.advancedOpen).toBe(true);
  });

  it('strips transient apiKey scope on read even when stored payload still has it', () => {
    storage.setItem(
      USAGE_ANALYTICS_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        activeTab: 'insights',
        filters: {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          apiKeyId: 'key_prod',
          apiKeyHashes: ['hash-active'],
          apiKeyHash: '__no_matching_api_key_id__',
        },
        display: defaultDisplay,
      })
    );

    const state = readUsageAnalyticsUiState();
    expect(state.filters).not.toHaveProperty('apiKeyId');
    expect(state.filters).not.toHaveProperty('apiKeyHashes');
    expect(state.filters.apiKeyHash).toBe(USAGE_ANALYTICS_DEFAULT_FILTERS.apiKeyHash);
  });

  it('round trips manual hash selections and accepts legacy single-hash links', () => {
    const parsed = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('api_key_hashes=HASH-A&api_key_hashes=hash-b&model=gpt-4o')
    );
    expect(parsed.filters.apiKeyHashes).toEqual(['hash-a', 'hash-b']);
    expect(parsed.filters.model).toBe('gpt-4o');
    const params = buildUsageAnalyticsSearchParams(parsed);
    expect(params.getAll('api_key_hashes')).toEqual(['hash-a', 'hash-b']);
    expect(buildUsageAnalyticsUiStateFromSearchParams(params).filters.apiKeyHashes)
      .toEqual(['hash-a', 'hash-b']);
    for (const key of ['api_key_hash', 'apiKey']) {
      const legacy = buildUsageAnalyticsUiStateFromSearchParams(new URLSearchParams(`${key}=hash-old`));
      expect(legacy.filters.apiKeyHash).toBe('hash-old');
      expect(buildUsageAnalyticsSearchParams(legacy).getAll('api_key_hashes')).toEqual(['hash-old']);
    }
    writeUsageAnalyticsUiState({ filters: parsed.filters });
    expect(readUsageAnalyticsUiState().filters.apiKeyHashes).toEqual(['hash-a', 'hash-b']);

    const sanitized = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('api_key_hashes=&api_key_hashes=all&api_key_hashes=HASH-B')
    );
    expect(sanitized.filters.apiKeyHash).toBe('hash-b');
    expect(sanitized.filters.apiKeyHashes).toEqual(['hash-b']);

    const onlyAll = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('api_key_hashes=all')
    );
    expect(onlyAll.filters.apiKeyHash).toBe('all');
    expect(onlyAll.filters.apiKeyHashes).toBeUndefined();
  });

  it('does not persist a resolved identity primary hash', () => {
    writeUsageAnalyticsUiState({ filters: {
      apiKeyId: 'key-prod', apiKeyHash: 'hash-active', apiKeyHashes: ['hash-active', 'hash-old'],
    } });
    expect(readUsageAnalyticsUiState().filters.apiKeyHash).toBe('all');
    expect(readUsageAnalyticsUiState().filters.apiKeyHashes).toBeUndefined();
  });

  it('returns defaults when stored payload is invalid JSON', () => {
    storage.setItem(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY, '{not json');
    expect(readUsageAnalyticsUiState()).toEqual(getDefaultUsageAnalyticsUiState());
  });

  it('builds canonical ui state and focusHint from legacy and canonical query parameters', () => {
    const state = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams(
        `tab=apiKeys&time_range=custom&from_ms=${SAMPLE_START_MS}&to_ms=${SAMPLE_END_MS}&granularity=day&model=gpt-4o&api_key_hash=ABC&provider=OpenAI&auth_file=auth.json&credential=auth-idx-1&client_category=ide&status=failed&search=req-42&min_latency_ms=10000&cache_status=hit&api_key_keyword=key&metric=tokens&group_by=model&compare=1&anatomy_scope=net`
      )
    );

    expect(state).toEqual({
      activeTab: 'insights',
      focusHint: 'apiKeys',
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'custom',
        customRange: { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS },
        granularity: 'day',
        model: 'gpt-4o',
        apiKeyHash: 'ABC',
        provider: 'OpenAI',
        authFile: 'auth.json',
        credential: 'auth-idx-1',
        clientCategory: 'ide',
        status: 'failed',
        searchQuery: 'req-42',
        minLatencyMs: '10000',
        cacheStatus: 'hit',
        apiKeyKeyword: 'key',
      },
      display: {
        ...defaultDisplay,
        metric: 'tokens',
        groupBy: 'model',
        compare: true,
        anatomyScope: 'net',
      },
    });
  });

  it('resets URL-owned display params to fixed defaults while preserving non-URL fallback preferences on deep-link URLs', () => {
    const fallback = {
      ...getDefaultUsageAnalyticsUiState(),
      display: {
        ...defaultDisplay,
        metric: 'tokens' as const,
        groupBy: 'model' as const,
        compare: true,
        advancedOpen: true,
        keyComparisonView: 'matrix' as const,
      },
    };
    const state = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('model=gpt-4o'),
      fallback
    );

    expect(state.filters.model).toBe('gpt-4o');
    expect(state.display).toEqual({
      ...defaultDisplay,
      advancedOpen: true,
      keyComparisonView: 'matrix',
    });
  });

  it('serializes URL-backed display params while keeping advancedOpen and keyComparisonView out of URL', () => {
    const state = normalizeUsageAnalyticsUiState({
      activeTab: 'performance',
      filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, model: 'gpt-4o' },
      display: {
        ...defaultDisplay,
        metric: 'calls',
        groupBy: 'provider',
        compare: true,
        anatomyScope: 'net',
        keyComparisonView: 'matrix',
        advancedOpen: true,
      },
    });
    const params = buildUsageAnalyticsSearchParams(state);

    expect(params.toString()).toBe(
      'tab=performance&model=gpt-4o&metric=calls&group_by=provider&compare=1&anatomy_scope=net'
    );
    expect(params.has('advancedOpen')).toBe(false);
    expect(params.has('keyComparisonView')).toBe(false);
  });

  it('serializes non-default usage analytics filters into query parameters', () => {
    const params = buildUsageAnalyticsSearchParams({
      activeTab: 'rhythm',
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'custom',
        customRange: { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS },
        granularity: 'day',
        model: 'gpt-4o',
        apiKeyHash: 'ABC',
        provider: 'OpenAI',
        authFile: 'auth.json',
        credential: 'auth-idx-1',
        clientCategory: 'ide',
        status: 'failed',
        searchQuery: 'req-42',
        minLatencyMs: '10000',
        cacheStatus: 'hit',
        apiKeyKeyword: 'key',
      },
    });

    expect(params.get('tab')).toBe('rhythm');
    expect(params.get('time_range')).toBe('custom');
    expect(params.get('from_ms')).toBe(String(SAMPLE_START_MS));
    expect(params.get('to_ms')).toBe(String(SAMPLE_END_MS));
    expect(params.get('granularity')).toBe('day');
    expect(params.get('model')).toBe('gpt-4o');
    expect(params.getAll('api_key_hashes')).toEqual(['ABC']);
    expect(params.get('provider')).toBe('OpenAI');
    expect(params.get('auth_file')).toBe('auth.json');
    expect(params.get('credential')).toBe('auth-idx-1');
    expect(params.get('client_category')).toBe('ide');
    expect(params.get('status')).toBe('failed');
    expect(params.get('search')).toBe('req-42');
    expect(params.get('min_latency_ms')).toBe('10000');
    expect(params.get('cache_status')).toBe('hit');
    expect(params.get('api_key_keyword')).toBe('key');
  });

  it('migrates legacy URL time range presets to custom rolling ranges', () => {
    const nowMs = 1_800_000_000_000;
    for (const legacy of ['24h', '7d', '30d'] as const) {
      const state = buildUsageAnalyticsUiStateFromSearchParams(
        new URLSearchParams(`time_range=${legacy}&model=gpt-4o`),
        undefined,
        nowMs
      );
      expect(state.filters.timeRange).toBe('custom');
      expect(state.filters.customRange).toEqual(getCustomQuickRangeBounds(legacy, nowMs));
      expect(state.filters.model).toBe('gpt-4o');
    }

    const unknown = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('time_range=14d'),
      undefined,
      nowMs
    );
    expect(unknown.filters.timeRange).toBe('today');
    expect(unknown.filters.customRange).toBeNull();
  });

  it('preserves explicit custom URL range bounds and explicit from/to without a time_range', () => {
    const nowMs = 1_800_000_000_000;
    const explicit = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams(`time_range=custom&from_ms=${SAMPLE_START_MS}&to_ms=${SAMPLE_END_MS}`),
      undefined,
      nowMs
    );
    expect(explicit.filters.timeRange).toBe('custom');
    expect(explicit.filters.customRange).toEqual({ startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS });

    const withoutRange = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams(`from_ms=${SAMPLE_START_MS}&to_ms=${SAMPLE_END_MS}`),
      undefined,
      nowMs
    );
    expect(withoutRange.filters.timeRange).toBe('custom');
    expect(withoutRange.filters.customRange).toEqual({ startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS });

    const customWithoutBounds = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('time_range=custom'),
      undefined,
      nowMs
    );
    expect(customWithoutBounds.filters.timeRange).toBe('today');
    expect(customWithoutBounds.filters.customRange).toBeNull();
  });

  it('omits the default time_range=today and insights tab and writes explicit custom bounds', () => {
    const defaults = buildUsageAnalyticsSearchParams({
      activeTab: 'insights',
      filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
    });
    expect(defaults.has('time_range')).toBe(false);
    expect(defaults.has('tab')).toBe(false);

    const custom = buildUsageAnalyticsSearchParams({
      activeTab: 'insights',
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'custom',
        customRange: { startMs: SAMPLE_START_MS, endMs: SAMPLE_END_MS },
      },
    });
    expect(custom.get('time_range')).toBe('custom');
    expect(custom.get('from_ms')).toBe(String(SAMPLE_START_MS));
    expect(custom.get('to_ms')).toBe(String(SAMPLE_END_MS));
  });

  it('degrades safely when window.localStorage getter throws SecurityError', () => {
    const originalDescriptor = Object.getOwnPropertyDescriptor(window, 'localStorage');
    Object.defineProperty(window, 'localStorage', {
      configurable: true,
      get() {
        throw new Error('SecurityError');
      },
    });
    try {
      expect(readUsageAnalyticsUiState()).toEqual(getDefaultUsageAnalyticsUiState());
      expect(() =>
        writeUsageAnalyticsUiState({
          activeTab: 'performance',
          display: { compare: true },
        })
      ).not.toThrow();
    } finally {
      if (originalDescriptor) {
        Object.defineProperty(window, 'localStorage', originalDescriptor);
      }
    }
  });

  it('resolves legacy 6-tab keys, canonical 3-tab keys, and insights focus hints', () => {
    expect(resolveCanonicalAnalyticsTab('overview')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab('models')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab('apiKeys')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab('credentials')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab('insights')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab('trends')).toBe('performance');
    expect(resolveCanonicalAnalyticsTab('performance')).toBe('performance');
    expect(resolveCanonicalAnalyticsTab('heatmap')).toBe('rhythm');
    expect(resolveCanonicalAnalyticsTab('rhythm')).toBe('rhythm');
    expect(resolveCanonicalAnalyticsTab(' TRENDS ')).toBe('performance');
    expect(resolveCanonicalAnalyticsTab('unknown')).toBe('insights');
    expect(resolveCanonicalAnalyticsTab(null)).toBe('insights');

    expect(resolveAnalyticsFocusHint('models', false)).toBe('models');
    expect(resolveAnalyticsFocusHint('apiKeys', false)).toBe('apiKeys');
    expect(resolveAnalyticsFocusHint('credentials', false)).toBe('credentials');
    expect(resolveAnalyticsFocusHint(null, true)).toBe('apiKeys');
    expect(resolveAnalyticsFocusHint('overview', true)).toBeNull();
    expect(resolveAnalyticsFocusHint('trends', false)).toBeNull();
    expect(resolveAnalyticsFocusHint('heatmap', false)).toBeNull();
  });

  it('round-trips phase-3 performance display parameters in URL search params', () => {
    const params = buildUsageAnalyticsSearchParams({
      activeTab: 'performance',
      filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
      display: {
        ...defaultDisplay,
        tpsMode: 'include_ttft',
        perfDimension: 'provider',
        perfView: 'scatter',
      },
    });
    expect(params.get('tps_mode')).toBe('include_ttft');
    expect(params.get('perf_dim')).toBe('provider');
    expect(params.get('perf_view')).toBe('scatter');

    const parsed = buildUsageAnalyticsUiStateFromSearchParams(params);
    expect(parsed.activeTab).toBe('performance');
    expect(parsed.display).toEqual({
      ...defaultDisplay,
      tpsMode: 'include_ttft',
      perfDimension: 'provider',
      perfView: 'scatter',
    });

    const defaultsParams = buildUsageAnalyticsSearchParams({
      activeTab: 'performance',
      filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
      display: defaultDisplay,
    });
    expect(defaultsParams.has('perf_dim')).toBe(false);
    expect(defaultsParams.has('perf_view')).toBe(false);
  });

  it('rejects out-of-range and oversized custom timestamps in URL and storage normalization', () => {
    const oversizedFrom = Date.UTC(2025, 0, 1);
    const oversizedTo = oversizedFrom + 401 * 86_400_000;

    for (const query of [
      'time_range=custom&from_ms=1000&to_ms=2000',
      'time_range=custom&from_ms=100000000000000000&to_ms=100000000003600000',
      `time_range=custom&from_ms=${Number.MAX_SAFE_INTEGER - 1000}&to_ms=${Number.MAX_SAFE_INTEGER}`,
      `time_range=custom&from_ms=${oversizedFrom}&to_ms=${oversizedTo}`,
      `time_range=custom&from_ms=${SAMPLE_END_MS}&to_ms=${SAMPLE_START_MS}`,
    ]) {
      const parsed = buildUsageAnalyticsUiStateFromSearchParams(new URLSearchParams(query));
      expect(parsed.filters.timeRange).toBe('today');
      expect(parsed.filters.customRange).toBeNull();
    }

    const normalizedInvalidStorage = normalizeUsageAnalyticsFilters({
      timeRange: 'custom',
      customRange: { startMs: 1e17, endMs: 1e17 + 3_600_000 },
    });
    expect(normalizedInvalidStorage.timeRange).toBe('today');
    expect(normalizedInvalidStorage.customRange).toBeNull();

    const normalizedOversizedStorage = normalizeUsageAnalyticsFilters({
      timeRange: 'custom',
      customRange: { startMs: oversizedFrom, endMs: oversizedTo },
    });
    expect(normalizedOversizedStorage.timeRange).toBe('today');
    expect(normalizedOversizedStorage.customRange).toBeNull();
  });

  it('isolates shared deep-linked URLs from conflicting persisted UI state while restoring fallback on bare URLs', () => {
    const conflictingFallback = {
      activeTab: 'rhythm' as const,
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        timeRange: 'this_month' as const,
        granularity: 'day' as const,
        provider: 'anthropic',
        status: 'failed' as const,
        clientCategory: 'ide',
        credential: 'cred-1',
        authFile: 'auth.json',
        searchQuery: 'persisted-query',
      },
      display: {
        ...defaultDisplay,
        metric: 'tokens' as const,
        groupBy: 'provider' as const,
        compare: true,
        anatomyScope: 'net' as const,
        tpsMode: 'include_ttft' as const,
        perfDimension: 'provider' as const,
        perfView: 'scatter' as const,
        advancedOpen: true,
        heatmapMetric: 'estimatedCost' as const,
      },
    };

    // Shared URL with any analytics param decodes omitted URL-owned fields against fixed defaults.
    const shared = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams('model=gpt-4o'),
      conflictingFallback
    );
    expect(shared.activeTab).toBe('insights');
    expect(shared.filters).toEqual({
      ...USAGE_ANALYTICS_DEFAULT_FILTERS,
      model: 'gpt-4o',
    });
    expect(shared.display).toEqual({
      ...defaultDisplay,
      advancedOpen: true,
      heatmapMetric: 'estimatedCost',
    });

    // Bare URL restores the persisted fallback cleanly.
    const bare = buildUsageAnalyticsUiStateFromSearchParams(
      new URLSearchParams(''),
      conflictingFallback
    );
    expect(bare.activeTab).toBe('rhythm');
    expect(bare.filters.timeRange).toBe('this_month');
    expect(bare.filters.provider).toBe('anthropic');
    expect(bare.filters.status).toBe('failed');
    expect(bare.display.metric).toBe('tokens');
    expect(bare.display.compare).toBe(true);
  });
});
