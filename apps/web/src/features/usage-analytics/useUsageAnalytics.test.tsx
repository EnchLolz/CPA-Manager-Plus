import { useEffect } from 'react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { RouteActivityContext } from '@/router/routeActivity';
import {
  useMonitoringAnalytics,
  useMonitoringAnalyticsClients,
  useMonitoringAnalyticsCube,
  useMonitoringAnalyticsTelemetry,
  type UseMonitoringAnalyticsClientsParams,
  type UseMonitoringAnalyticsClientsReturn,
  type UseMonitoringAnalyticsCubeParams,
  type UseMonitoringAnalyticsCubeReturn,
  type UseMonitoringAnalyticsParams,
  type UseMonitoringAnalyticsReturn,
  type UseMonitoringAnalyticsTelemetryParams,
  type UseMonitoringAnalyticsTelemetryReturn,
} from '@/entities/monitoring';
import {
  ANALYTICS_CUBE_COLUMNS,
  type AnalyticsClientsResponse,
  type AnalyticsCubeResponse,
  type AnalyticsTelemetryResponse,
  type ApiKeyAlias,
  type MonitoringAnalyticsCoverage,
  type MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import { USAGE_ANALYTICS_DEFAULT_FILTERS } from './usageAnalyticsModel';
import { USAGE_ANALYTICS_UI_STATE_STORAGE_KEY } from './usageAnalyticsUiState';
import { CUBE_COL } from './model/cubePivot';
import { useUsageAnalytics } from './hooks/useUsageAnalytics';

const usageDataMocks = vi.hoisted(() => ({
  apiKeyAliases: [] as ApiKeyAlias[],
  apiKeyAliasesLoaded: true as boolean | undefined,
  apiKeyAliasesError: false,
  loadApiKeyAliases: vi.fn(async () => {}),
}));

const monitoringMetaMocks = vi.hoisted(() => ({
  load: vi.fn(),
}));

vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/entities/monitoring')>();
  return {
    ...actual,
    useMonitoringAnalytics: vi.fn(),
    useMonitoringAnalyticsCube: vi.fn(),
    useMonitoringAnalyticsClients: vi.fn(),
    useMonitoringAnalyticsTelemetry: vi.fn(),
    useUsageData: () => ({
      apiKeyAliases: usageDataMocks.apiKeyAliases,
      apiKeyAliasesLoaded: usageDataMocks.apiKeyAliasesLoaded,
      apiKeyAliasesError: usageDataMocks.apiKeyAliasesError,
      loadApiKeyAliases: usageDataMocks.loadApiKeyAliases,
    }),
    loadMonitoringMetaPayload: monitoringMetaMocks.load,
  };
});

const authMocks = vi.hoisted(() => ({ apiBase: 'https://a.test', managementKey: 'key-a' }));

vi.mock('@/stores', () => ({
  useConfigStore: (selector: (state: { config: null }) => unknown) => selector({ config: null }),
  useAuthStore: (selector: (state: { apiBase: string; managementKey: string }) => unknown) =>
    selector(authMocks),
}));

const useMonitoringAnalyticsMock = vi.mocked(useMonitoringAnalytics);
const useMonitoringAnalyticsCubeMock = vi.mocked(useMonitoringAnalyticsCube);
const useMonitoringAnalyticsClientsMock = vi.mocked(useMonitoringAnalyticsClients);
const useMonitoringAnalyticsTelemetryMock = vi.mocked(useMonitoringAnalyticsTelemetry);

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const HOUR_MS = 60 * 60 * 1000;
const BASE_HOUR_MS = Date.UTC(2026, 6, 1, 10, 0, 0);

const archivedCoverage: MonitoringAnalyticsCoverage = {
  scope: 'time_range',
  mode: 'raw',
  raw_complete: true,
  core_aggregate_used: false,
  raw_event_count: 10,
  raw_deleted_event_count: 0,
  min_deleted_timestamp_ms: 0,
  max_deleted_timestamp_ms: 0,
  fidelity_limitations: [],
};

const makeCubeRow = (overrides: Partial<Record<number, number>> = {}): number[] => {
  const row = new Array<number>(ANALYTICS_CUBE_COLUMNS.length).fill(0);
  row[CUBE_COL.BUCKET_MS] = BASE_HOUR_MS;
  row[CUBE_COL.MODEL_IDX] = 0;
  row[CUBE_COL.PROVIDER_IDX] = 0;
  row[CUBE_COL.API_KEY_IDX] = 0;
  row[CUBE_COL.CREDENTIAL_IDX] = 0;
  row[CUBE_COL.FAILED] = 0;
  row[CUBE_COL.CALLS] = 5;
  row[CUBE_COL.INPUT_TOKENS] = 500;
  row[CUBE_COL.OUTPUT_TOKENS] = 250;
  row[CUBE_COL.REASONING_TOKENS] = 50;
  row[CUBE_COL.UNCACHED_INPUT_TOKENS] = 300;
  row[CUBE_COL.CACHE_READ_TOKENS] = 150;
  row[CUBE_COL.CACHE_CREATION_TOKENS] = 50;
  row[CUBE_COL.REGULAR_OUTPUT_TOKENS] = 200;
  row[CUBE_COL.TOTAL_TOKENS] = 750;
  row[CUBE_COL.COST_USD] = 1.25;
  row[CUBE_COL.PRICED_CALLS] = 5;
  row[CUBE_COL.LATENCY_SUM_MS] = 1500;
  row[CUBE_COL.LATENCY_SAMPLES] = 5;
  row[CUBE_COL.TTFT_SUM_MS] = 500;
  row[CUBE_COL.TTFT_SAMPLES] = 5;
  row[CUBE_COL.STREAM_CALLS] = 5;
  row[CUBE_COL.STREAM_OUTPUT_TOKENS] = 250;
  row[CUBE_COL.STREAM_DECODE_MS_SUM] = 2500;
  for (const [idxStr, value] of Object.entries(overrides)) {
    row[Number(idxStr)] = value ?? 0;
  }
  return row;
};

const sampleCubeResponse = (): AnalyticsCubeResponse => ({
  generated_at_ms: BASE_HOUR_MS + 2 * HOUR_MS,
  source: 'cube',
  window: {
    from_ms: BASE_HOUR_MS,
    to_ms: BASE_HOUR_MS + 2 * HOUR_MS,
    timezone: 'UTC',
    requested_granularity: 'auto',
    granularity: 'hour',
    coarsened: false,
    first_stored_ms: BASE_HOUR_MS - 4 * HOUR_MS,
  },
  coverage: archivedCoverage,
  pricing: {
    pricing_unavailable: false,
    priced_requests: 8,
    total_requests: 8,
    priced_ratio: 1,
    historical_banding_partial: false,
  },
  dims: {
    models: ['gpt-5', 'claude-sonnet'],
    providers: ['Codex', 'Anthropic'],
    api_keys: ['hash_prod', 'hash_dev'],
    credentials: ['auth-idx-1', 'backup.json'],
  },
  columns: ANALYTICS_CUBE_COLUMNS,
  rows: [
    makeCubeRow({
      [CUBE_COL.MODEL_IDX]: 0,
      [CUBE_COL.PROVIDER_IDX]: 0,
      [CUBE_COL.API_KEY_IDX]: 0,
      [CUBE_COL.CREDENTIAL_IDX]: 0,
      [CUBE_COL.CALLS]: 5,
      [CUBE_COL.COST_USD]: 1.25,
      [CUBE_COL.PRICED_CALLS]: 5,
    }),
    makeCubeRow({
      [CUBE_COL.BUCKET_MS]: BASE_HOUR_MS + HOUR_MS,
      [CUBE_COL.MODEL_IDX]: 1,
      [CUBE_COL.PROVIDER_IDX]: 1,
      [CUBE_COL.API_KEY_IDX]: 1,
      [CUBE_COL.CREDENTIAL_IDX]: 1,
      [CUBE_COL.FAILED]: 1,
      [CUBE_COL.CALLS]: 3,
      [CUBE_COL.TOTAL_TOKENS]: 300,
      [CUBE_COL.COST_USD]: 0.75,
      [CUBE_COL.PRICED_CALLS]: 3,
    }),
  ],
  comparison: {
    window: {
      from_ms: BASE_HOUR_MS - 2 * HOUR_MS,
      to_ms: BASE_HOUR_MS,
      timezone: 'UTC',
      requested_granularity: 'auto',
      granularity: 'hour',
      coarsened: false,
    },
    coverage: archivedCoverage,
    pricing: {
      pricing_unavailable: false,
      priced_requests: 6,
      total_requests: 6,
      priced_ratio: 1,
      historical_banding_partial: false,
    },
    baseline_mode: 'robust',
    active_buckets: 2,
    metrics: {
      cost_usd: {
        current: 2,
        previous: 1,
        baseline: 1,
        delta: 1,
        delta_pct: 100,
        kind: 'normal',
      },
      total_tokens: {
        current: 1050,
        previous: 700,
        baseline: 700,
        delta: 350,
        delta_pct: 50,
        kind: 'normal',
      },
      calls: {
        current: 8,
        previous: 6,
        baseline: 6,
        delta: 2,
        delta_pct: 33.3,
        kind: 'normal',
      },
      avg_latency_ms: {
        current: 300,
        previous: 250,
        baseline: 250,
        delta: 50,
        delta_pct: 20,
        kind: 'normal',
      },
    },
    series: [
      {
        offset_index: 0,
        bucket_ms: BASE_HOUR_MS - 2 * HOUR_MS,
        calls: 4,
        total_tokens: 400,
        cost_usd: 0.5,
        avg_latency_ms: 250,
      },
    ],
  },
});

const sampleClientsResponse = (): AnalyticsClientsResponse => ({
  generated_at_ms: BASE_HOUR_MS + 2 * HOUR_MS,
  coverage: {
    fact_requests: 8,
    retained_requests: 8,
    retention_start_ms: BASE_HOUR_MS - 10 * HOUR_MS,
    is_truncated_by_retention: false,
  },
  categories: [
    {
      category: 'ide',
      calls: 6,
      failed_calls: 0,
      success_rate: 100,
      total_tokens: 800,
      avg_latency_ms: 280,
      share_pct: 75,
      raw_prefixes: ['Cursor/1.0'],
    },
    {
      category: 'cli',
      calls: 2,
      failed_calls: 1,
      success_rate: 50,
      total_tokens: 250,
      avg_latency_ms: 350,
      share_pct: 25,
    },
  ],
});

const sampleTelemetryResponse = (): AnalyticsTelemetryResponse => ({
  generated_at_ms: BASE_HOUR_MS + 2 * HOUR_MS,
  tps_mode: 'exclude_ttft',
  dimension: 'model',
  window: {
    from_ms: BASE_HOUR_MS,
    to_ms: BASE_HOUR_MS + 2 * HOUR_MS,
    timezone: 'UTC',
    requested_granularity: 'hour',
    granularity: 'hour',
    coarsened: false,
  },
  coverage: {
    fact_requests: 8,
    retained_requests: 8,
    retention_start_ms: BASE_HOUR_MS - 10 * HOUR_MS,
    is_truncated_by_retention: false,
    missing_response_model_calls: 0,
  },
  summary: {
    total_calls: 8,
    failed_calls: 1,
    success_rate: 87.5,
    latency: { samples: 8, sampled: false, avg: 300, p50: 280, p95: 600 },
    ttft: { samples: 6, sampled: false, avg: 120, p50: 110, p95: 220 },
    tps: { samples: 6, sampled: false, avg: 44, p50: 42, p95: 68 },
  },
  buckets: [],
  by_dimension: [],
  model_provider_matrix: [],
  scatter: [],
  movers: { risers: [], fallers: [], baseline_mode: 'unavailable' },
  failure_groups: [],
  substitution_pairs: [],
});

describe('useUsageAnalytics phase-2 orchestration', () => {
  let renderer: ReactTestRenderer | null = null;
  let latestResult: ReturnType<typeof useUsageAnalytics> | null = null;
  let latestLocation = { pathname: '/usage-analytics', search: '' };
  let navigateFn: ((to: string) => void) | null = null;
  let memoryStorage: Map<string, string>;

  const cubeRefresh = vi.fn(async () => {});
  const clientsRefresh = vi.fn(async () => {});
  const telemetryRefresh = vi.fn(async () => {});
  const heatmapRefresh = vi.fn(async () => {});
  let cubeDataOverride: AnalyticsCubeResponse | null = null;
  let clientsDataOverride: AnalyticsClientsResponse | null = null;
  let telemetryDataOverride: AnalyticsTelemetryResponse | null = null;
  let cubeQueryMeta = { loading: false, dataStale: false, isTransitioning: false };
  let telemetryQueryMeta = { loading: false, dataStale: false, isTransitioning: false };
  let heatmapResponseOverride: MonitoringAnalyticsResponse | null = null;
  let heatmapDateResponses: Record<string, MonitoringAnalyticsResponse> = {};
  let heatmapDateLoading = false;
  let heatmapDateError = '';
  const mount = async (initialEntries = ['/usage-analytics']) => {
    function Harness() {
      const value = useUsageAnalytics({
        language: 'en',
        totalLabel: 'Total',
        otherLabel: 'Other',
      });
      const location = useLocation();
      const navigate = useNavigate();
      useEffect(() => {
        latestResult = value;
        latestLocation = { pathname: location.pathname, search: location.search };
        navigateFn = navigate;
      });
      return null;
    }

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={initialEntries}>
          <Harness />
        </MemoryRouter>
      );
      await Promise.resolve();
    });
  };

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(BASE_HOUR_MS + 2 * HOUR_MS);
    memoryStorage = new Map<string, string>();
    vi.stubGlobal('window', {
      localStorage: {
        getItem: (key: string) => (memoryStorage.has(key) ? memoryStorage.get(key)! : null),
        setItem: (key: string, value: string) => {
          memoryStorage.set(key, value);
        },
        removeItem: (key: string) => {
          memoryStorage.delete(key);
        },
      },
    });
    usageDataMocks.apiKeyAliases = [];
    usageDataMocks.apiKeyAliasesLoaded = true;
    usageDataMocks.apiKeyAliasesError = false;
    usageDataMocks.loadApiKeyAliases.mockClear();
    monitoringMetaMocks.load.mockReset();
    monitoringMetaMocks.load.mockResolvedValue({
      authFiles: [{ name: 'backup.json', auth_index: 'auth-idx-1', provider: 'codex' }],
      authFilesLoaded: true,
      channels: [],
      channelsLoaded: true,
      error: '',
    });
    cubeRefresh.mockClear();
    clientsRefresh.mockClear();
    telemetryRefresh.mockClear();
    heatmapRefresh.mockClear();
    cubeDataOverride = sampleCubeResponse();
    clientsDataOverride = sampleClientsResponse();
    telemetryDataOverride = sampleTelemetryResponse();
    cubeQueryMeta = { loading: false, dataStale: false, isTransitioning: false };
    telemetryQueryMeta = { loading: false, dataStale: false, isTransitioning: false };
    heatmapResponseOverride = {
      generated_at_ms: BASE_HOUR_MS + 2 * HOUR_MS,
      granularity: 'hour',
      first_stored_ms: BASE_HOUR_MS - 3 * HOUR_MS,
      coverage: archivedCoverage,
      summary: {
        total_calls: 8,
        success_calls: 7,
        failure_calls: 1,
        success_rate: 7 / 8,
        input_tokens: 700,
        output_tokens: 350,
        cached_tokens: 200,
        cache_read_tokens: 150,
        cache_creation_tokens: 50,
        reasoning_tokens: 50,
        total_tokens: 1050,
        total_cost: 2,
        average_latency_ms: 250,
        zero_token_calls: 0,
        rpm_30m: 0,
        tpm_30m: 0,
        avg_daily_requests: 8,
        avg_daily_tokens: 1050,
        approx_tasks: 0,
        approx_task_failures: 0,
        approx_task_success_rate: 1,
        zero_token_models: [],
      },
      heatmap: [
        {
          weekday: 3,
          hour: 10,
          calls: 5,
          success: 5,
          failure: 0,
          tokens: 750,
          cost: 1.25,
          failure_rate: 0,
        },
      ],
    };
    heatmapDateResponses = {};
    heatmapDateLoading = false;
    heatmapDateError = '';

    useMonitoringAnalyticsCubeMock.mockImplementation(
      (params: UseMonitoringAnalyticsCubeParams): UseMonitoringAnalyticsCubeReturn => ({
        data: params.enabled ? cubeDataOverride : null,
        dataStale: cubeQueryMeta.dataStale,
        isTransitioning: cubeQueryMeta.isTransitioning,
        loading: cubeQueryMeta.loading,
        error: '',
        enabled: Boolean(params.enabled),
        serviceBase: '',
        unavailableReason: '',
        lastRefreshedAt: params.enabled ? new Date(BASE_HOUR_MS) : null,
        refresh: cubeRefresh,
      })
    );

    useMonitoringAnalyticsClientsMock.mockImplementation(
      (params: UseMonitoringAnalyticsClientsParams): UseMonitoringAnalyticsClientsReturn => ({
        data: params.enabled ? clientsDataOverride : null,
        dataStale: false,
        isTransitioning: false,
        loading: false,
        error: '',
        enabled: Boolean(params.enabled),
        serviceBase: '',
        unavailableReason: '',
        lastRefreshedAt: params.enabled ? new Date(BASE_HOUR_MS) : null,
        refresh: clientsRefresh,
      })
    );

    useMonitoringAnalyticsTelemetryMock.mockImplementation(
      (params: UseMonitoringAnalyticsTelemetryParams): UseMonitoringAnalyticsTelemetryReturn => ({
        data: params.enabled ? telemetryDataOverride : null,
        dataStale: telemetryQueryMeta.dataStale,
        isTransitioning: telemetryQueryMeta.isTransitioning,
        loading: telemetryQueryMeta.loading,
        error: '',
        enabled: Boolean(params.enabled),
        serviceBase: '',
        unavailableReason: '',
        lastRefreshedAt: params.enabled ? new Date(BASE_HOUR_MS) : null,
        refresh: telemetryRefresh,
      })
    );
    useMonitoringAnalyticsMock.mockImplementation(
      (params: UseMonitoringAnalyticsParams): UseMonitoringAnalyticsReturn => {
        const active = typeof params.fromMs === 'number' && typeof params.toMs === 'number';
        const isDateSlice = Boolean(params.include?.heatmap && !params.include?.summary);
        let dateKey = '';
        if (isDateSlice && params.dataScopeKey) {
          const parsed: unknown = JSON.parse(params.dataScopeKey);
          if (parsed && typeof parsed === 'object' && 'date' in parsed) {
            const dateObj = parsed.date;
            if (dateObj && typeof dateObj === 'object' && 'key' in dateObj && typeof dateObj.key === 'string') {
              dateKey = dateObj.key;
            }
          }
        }
        return {
          data: !active
            ? null
            : isDateSlice
              ? (heatmapDateResponses[dateKey] ?? null)
              : heatmapResponseOverride,
          dataStale: false,
          isTransitioning: false,
          loading: isDateSlice ? heatmapDateLoading : false,
          error: isDateSlice ? heatmapDateError : '',
          enabled: true,
          serviceBase: '',
          unavailableReason: '',
          lastRefreshedAt: active ? new Date(BASE_HOUR_MS) : null,
          refresh: heatmapRefresh,
        };
      }
    );
  });

  afterEach(async () => {
    vi.unstubAllEnvs();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
        await Promise.resolve();
      });
      renderer = null;
    }
    latestResult = null;
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('fetches cube + clients in parallel on insights without calling getAnalytics until rhythm is opened', async () => {
    await mount();

    expect(latestResult?.activeTab).toBe('insights');
    expect(latestResult?.headlineMetrics.calls).toBe(8);
    expect(latestResult?.clientsData?.categories).toHaveLength(2);
    const lastCubeCall = () =>
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0];
    const lastClientsCall = () =>
      useMonitoringAnalyticsClientsMock.mock.calls[useMonitoringAnalyticsClientsMock.mock.calls.length - 1]?.[0];

    expect(lastCubeCall()?.enabled).toBe(true);
    expect(lastCubeCall()?.paused).toBe(false);
    expect(lastCubeCall()?.keepPreviousData).toBe(true);
    expect(lastClientsCall()?.enabled).toBe(true);
    expect(lastClientsCall()?.paused).toBe(false);
    expect(lastClientsCall()?.keepPreviousData).toBe(true);
    const initialHeatmapCall = useMonitoringAnalyticsMock.mock.calls.find(
      (call) => call[0].include?.heatmap && call[0].include?.summary
    );
    expect(initialHeatmapCall?.[0].fromMs).toBeUndefined();
    expect(initialHeatmapCall?.[0].toMs).toBeUndefined();

    act(() => {
      latestResult?.setActiveTab('performance');
    });
    expect(lastCubeCall()?.enabled).toBe(true);
    expect(lastCubeCall()?.paused).toBe(true);
    expect(lastClientsCall()?.enabled).toBe(true);
    expect(lastClientsCall()?.paused).toBe(true);
    act(() => {
      latestResult?.setActiveTab('rhythm');
    });
    const activeHeatmapCall =
      useMonitoringAnalyticsMock.mock.calls[useMonitoringAnalyticsMock.mock.calls.length - 2]?.[0];
    expect(activeHeatmapCall?.include).toEqual({
      summary: true,
      summary_profile: 'compact',
      heatmap: true,
      granularity: 'hour',
    });
    expect(activeHeatmapCall?.fromMs).toBeTypeOf('number');
    expect(latestResult?.heatmapFirstStoredMs).toBe(BASE_HOUR_MS - 3 * HOUR_MS);
  });

  it('pivots client-side cube dimensions with zero extra network scope invalidation', async () => {
    await mount();

    const lastCubeCall = () =>
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0];
    const lastClientsCall = () =>
      useMonitoringAnalyticsClientsMock.mock.calls[useMonitoringAnalyticsClientsMock.mock.calls.length - 1]?.[0];

    const initialCubeScope = lastCubeCall()?.dataScopeKey;
    const initialClientsScope = lastClientsCall()?.dataScopeKey;

    act(() => {
      latestResult?.toggleFilterDimension('model', 'gpt-5');
    });
    expect(latestResult?.filters.model).toBe('gpt-5');
    expect(lastCubeCall()?.dataScopeKey).toBe(initialCubeScope);
    const afterModelClientsScope = lastClientsCall()?.dataScopeKey;
    expect(afterModelClientsScope).not.toBe(initialClientsScope);
    expect(lastClientsCall()?.filters).toEqual({
      models: ['gpt-5'],
    });

    act(() => {
      latestResult?.toggleFilterDimension('clientCategory', 'ide');
    });
    expect(latestResult?.filters.clientCategory).toBe('ide');
    expect(lastCubeCall()?.filters).toEqual({
      client_category: 'ide',
    });
    expect(lastClientsCall()?.dataScopeKey).toBe(afterModelClientsScope);
  });

  it('maps legacy 6-tab URLs + focus hints and migrates persisted 7d/trends state', async () => {
    memoryStorage.set(
      USAGE_ANALYTICS_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        activeTab: 'trends',
        filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: '7d' },
      })
    );

    await mount(['/usage-analytics']);
    expect(latestResult?.activeTab).toBe('performance');
    expect(latestResult?.filters.timeRange).toBe('custom');

    await act(async () => {
      navigateFn?.('/usage-analytics?tab=apiKeys');
      await Promise.resolve();
    });
    expect(latestResult?.activeTab).toBe('insights');
    expect(latestResult?.focusHint).toBe('apiKeys');

    act(() => {
      latestResult?.clearFocusHint();
    });
    expect(latestResult?.focusHint).toBeNull();
  });

  it('resolves apiKeyId to multi-hash union, fails closed when unresolved, and stays interactive', async () => {
    usageDataMocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash_prod',
        apiKeyId: 'key_prod',
        alias: 'Prod Active',
        maskedPreview: 'sk-****1111',
        lifecycle: 'active',
        updatedAtMs: 200,
      },
      {
        apiKeyHash: 'hash_dev',
        apiKeyId: 'key_prod',
        alias: 'Prod Rotated',
        maskedPreview: 'sk-****0000',
        lifecycle: 'rotated',
        updatedAtMs: 100,
      },
    ];

    await mount(['/usage-analytics?apiKeyId=key_prod']);
    expect(latestResult?.activeTab).toBe('insights');
    expect(latestResult?.focusHint).toBe('apiKeys');
    expect(latestResult?.filters.apiKeyHash).toBe('hash_prod');
    expect(latestResult?.filters.apiKeyHashes).toEqual(['hash_prod', 'hash_dev']);
    expect(latestResult?.headlineMetrics.calls).toBe(8);
    expect(latestResult?.error).toBe('');

    const stored = JSON.parse(memoryStorage.get(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY) ?? '{}');
    expect(stored.filters?.apiKeyId).toBeUndefined();
    expect(stored.filters?.apiKeyHashes).toBeUndefined();

    await act(async () => {
      renderer?.unmount();
      await Promise.resolve();
    });
    renderer = null;

    usageDataMocks.apiKeyAliases = [];
    usageDataMocks.apiKeyAliasesLoaded = false;
    usageDataMocks.apiKeyAliasesError = true;
    await mount(['/usage-analytics?apiKeyId=missing_key']);

    expect(latestResult?.apiKeyResolutionFailed).toBe(true);
    expect(latestResult?.error).toBe('');
    expect(latestResult?.headlineMetrics.calls).toBe(0);
    expect(
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0].enabled
    ).toBe(false);
    expect(
      useMonitoringAnalyticsClientsMock.mock.calls[useMonitoringAnalyticsClientsMock.mock.calls.length - 1]?.[0].enabled
    ).toBe(false);
    act(() => {
      latestResult?.setActiveTab('performance');
    });
    expect(latestResult?.activeTab).toBe('performance');
    expect(latestLocation.search).toContain('tab=performance');
  });

  it('clears heatmap date selection cleanly, passes date-level coverage, and forces refresh per active tab', async () => {
    // The clock is set in UTC, so west of it the day would still be June 30.
    vi.stubEnv('TZ', 'UTC');
    const dayKey = '2026-07-01';
    const dayCoverage: MonitoringAnalyticsCoverage = {
      ...archivedCoverage,
      pricing_unavailable: true,
      pricing_degraded_reason: 'pricing_rollup_incomplete',
    };
    heatmapDateResponses[dayKey] = {
      generated_at_ms: BASE_HOUR_MS,
      granularity: 'hour',
      coverage: dayCoverage,
      heatmap: [
        {
          weekday: 3,
          hour: 10,
          calls: 2,
          success: 2,
          failure: 0,
          tokens: 200,
          cost: 0,
          failure_rate: 0,
        },
      ],
    };

    await mount(['/usage-analytics?tab=rhythm']);
    act(() => {
      latestResult?.selectHeatmapCell({ weekday: 3, hour: 10 });
    });
    act(() => {
      latestResult?.selectHeatmapDate(dayKey);
    });
    expect(latestResult?.selectedHeatmapDateKey).toBe(dayKey);
    expect(latestResult?.heatmapDateCoverage).toEqual(dayCoverage);
    expect(latestResult?.heatmapDetailPricingUnavailable).toBe(true);

    act(() => {
      latestResult?.refresh();
    });
    expect(heatmapRefresh).toHaveBeenCalledWith({ force: true });
    expect(cubeRefresh).not.toHaveBeenCalled();

    act(() => {
      latestResult?.setActiveTab('insights');
    });
    act(() => {
      latestResult?.refresh();
    });
    expect(cubeRefresh).toHaveBeenCalledWith({ force: true });
    expect(clientsRefresh).toHaveBeenCalledWith({ force: true });
  });

  it('omits the comparison overlay on cost trend when comparison pricing is unavailable/unpriced', async () => {
    const base = sampleCubeResponse();
    const comparison = base.comparison!;
    cubeDataOverride = {
      ...base,
      comparison: {
        ...comparison,
        pricing: { ...comparison.pricing, pricing_unavailable: false, priced_requests: 0 },
        metrics: {
          ...comparison.metrics,
          cost_usd: { ...comparison.metrics.cost_usd, kind: 'unavailable' },
        },
      },
    };

    await mount();
    expect(latestResult?.comparisonPricingUnavailable).toBe(true);
    act(() => {
      latestResult?.setCompare(true);
    });
    expect(latestResult?.compare).toBe(true);
    // Cost metric + unavailable comparison pricing: no overlay series.
    expect(latestResult?.trendSeries.comparisonValues).toBeNull();

    // Switching to a different metric keeps the comparison overlay available.
    act(() => {
      latestResult?.setMetric('calls');
    });
    expect(latestResult?.trendSeries.comparisonValues).not.toBeNull();
  });

  it('lazy-fetches telemetry only on performance tab, syncs tps_mode/perf_dim/perf_view, and enforces fail-closed sentinel & resolved credential', async () => {
    const lastTelemetryCall = () => {
      const calls = useMonitoringAnalyticsTelemetryMock.mock.calls;
      return calls[calls.length - 1]?.[0];
    };
    await mount(['/usage-analytics?tab=insights']);
    expect(lastTelemetryCall()?.enabled).toBe(true);
    expect(lastTelemetryCall()?.paused).toBe(true);
    expect(lastTelemetryCall()?.keepPreviousData).toBe(true);
    expect(latestResult?.telemetryData?.summary.total_calls).toBe(8);

    act(() => {
      latestResult?.setActiveTab('performance');
    });
    expect(lastTelemetryCall()?.enabled).toBe(true);
    expect(lastTelemetryCall()?.paused).toBe(false);
    expect(lastTelemetryCall()?.tpsMode).toBe('exclude_ttft');
    expect(lastTelemetryCall()?.dimension).toBe('model');
    expect(latestResult?.telemetryData?.summary.total_calls).toBe(8);

    act(() => {
      latestResult?.setTpsMode('include_ttft');
      latestResult?.setPerfDimension('provider');
      latestResult?.setPerfView('scatter');
      latestResult?.setFilters({
        credential: 'auth-idx-1',
        searchQuery: 'timeout',
        status: 'failed',
      });
    });
    await act(async () => {
      vi.advanceTimersByTime(350);
      await Promise.resolve();
    });

    expect(latestLocation.search).toContain('tps_mode=include_ttft');
    expect(latestLocation.search).toContain('perf_dim=provider');
    expect(latestLocation.search).toContain('perf_view=scatter');
    expect(lastTelemetryCall()?.tpsMode).toBe('include_ttft');
    expect(lastTelemetryCall()?.dimension).toBe('provider');
    expect(lastTelemetryCall()?.searchQuery).toBe('timeout');
    expect(lastTelemetryCall()?.filters?.auth_files).toEqual(['backup.json']);
    expect(lastTelemetryCall()?.filters?.failed_only).toBe(true);

    act(() => {
      latestResult?.refresh();
    });
    expect(telemetryRefresh).toHaveBeenCalledWith({ force: true });

    act(() => {
      latestResult?.setFilters({ apiKeyId: 'missing-key-id' });
    });
    expect(lastTelemetryCall()?.enabled).toBe(false);
    expect(latestResult?.telemetryData).toBeNull();
  });


  it('masks prior-scope analytics data during unresolved apiKeyId transition and clears sticky sentinel on bare navigation', async () => {
    usageDataMocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash_prod',
        apiKeyId: 'tenant-a',
        alias: 'Tenant A',
        maskedPreview: 'sk-****1111',
        lifecycle: 'active',
        updatedAtMs: 200,
      },
    ];
    usageDataMocks.apiKeyAliasesLoaded = true;
    usageDataMocks.apiKeyAliasesError = false;

    await mount(['/usage-analytics?apiKeyId=tenant-a']);
    expect(latestResult?.headlineMetrics.calls).toBe(5);
    expect(latestResult?.clientsData?.categories).toHaveLength(2);

    // Transition to an unresolved apiKeyId while aliases are not yet loaded.
    usageDataMocks.apiKeyAliases = [];
    usageDataMocks.apiKeyAliasesLoaded = false;
    usageDataMocks.apiKeyAliasesError = false;
    await act(async () => {
      navigateFn?.('/usage-analytics?apiKeyId=tenant-b');
      await Promise.resolve();
    });
    expect(latestResult?.cube).toBeNull();
    expect(latestResult?.clientsData).toBeNull();
    expect(latestResult?.telemetryData).toBeNull();
    expect(latestResult?.heatmap).toEqual([]);
    expect(latestResult?.headlineMetrics.calls).toBe(0);

    // Alias resolution fails: stays masked with sentinel.
    usageDataMocks.apiKeyAliasesError = true;
    await act(async () => {
      navigateFn?.('/usage-analytics?apiKeyId=tenant-b&tab=rhythm');
      await Promise.resolve();
    });
    expect(latestResult?.apiKeyResolutionFailed).toBe(true);
    expect(latestResult?.filters.apiKeyHash).toBe('__no_matching_api_key_id__');
    expect(latestResult?.heatmap).toEqual([]);
    expect(latestResult?.cube).toBeNull();
    expect(latestResult?.clientsData).toBeNull();
    expect(latestResult?.telemetryData).toBeNull();

    // Navigating back to bare /usage-analytics clears sticky sentinel and apiKeyId.
    await act(async () => {
      navigateFn?.('/usage-analytics');
      await Promise.resolve();
    });
    expect(latestResult?.apiKeyResolutionFailed).toBe(false);
    expect(latestResult?.filters.apiKeyId).toBeUndefined();
    expect(latestResult?.filters.apiKeyHash).toBe('all');
    expect(latestResult?.filters.apiKeyHashes).toBeUndefined();
  });

  it('maps compareMode per time range, exposes cubeCompareMode, and keeps effectiveMetric stable during loading/stale transitions', async () => {
    const lastCubeCall = () =>
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0];

    // Unsettled initial load (!cubeData): effectiveMetric remains 'cost'.
    cubeDataOverride = null;
    cubeQueryMeta = { loading: true, dataStale: false, isTransitioning: false };
    await mount(['/usage-analytics?time_range=today']);
    expect(lastCubeCall()?.compareMode).toBe('same_time_previous_day');
    expect(latestResult?.cubeCompareMode).toBe('previous_span');
    expect(latestResult?.effectiveMetric).toBe('cost');

    // Settled response with compare_mode and pricing_unavailable switches effectiveMetric to 'tokens'.
    const base = sampleCubeResponse();
    cubeDataOverride = {
      ...base,
      pricing: { ...base.pricing, pricing_unavailable: true, priced_requests: 0 },
      comparison: { ...base.comparison!, compare_mode: 'same_time_previous_day' },
    };
    cubeQueryMeta = { loading: false, dataStale: false, isTransitioning: false };
    act(() => {
      latestResult?.setFilters({ timeRange: 'this_week' });
    });
    expect(lastCubeCall()?.compareMode).toBe('same_time_previous_week');
    expect(latestResult?.cubeCompareMode).toBe('same_time_previous_day');
    expect(latestResult?.effectiveMetric).toBe('tokens');

    // Transitioning/stale keeps previous cube data and does not flip metric to 'tokens'.
    cubeDataOverride = {
      ...base,
      pricing: { ...base.pricing, pricing_unavailable: false, priced_requests: 0 },
    };
    cubeQueryMeta = { loading: true, dataStale: true, isTransitioning: true };
    act(() => {
      latestResult?.setFilters({ timeRange: 'yesterday' });
    });
    expect(lastCubeCall()?.compareMode).toBeUndefined();
    expect(latestResult?.cube).not.toBeNull();
    expect(latestResult?.isTransitioning).toBe(true);
    expect(latestResult?.effectiveMetric).toBe('cost');

    // Performance tab surfaces telemetry isTransitioning and prefers fresh telemetry coverage over stale paused cube coverage.
    const freshCoverage: MonitoringAnalyticsCoverage = {
      ...archivedCoverage,
      raw_event_count: 99,
    };
    telemetryDataOverride = {
      ...sampleTelemetryResponse(),
      coverage: { ...sampleTelemetryResponse().coverage, analytics_coverage: freshCoverage },
    };
    telemetryQueryMeta = { loading: true, dataStale: true, isTransitioning: true };
    act(() => {
      latestResult?.setActiveTab('performance');
    });
    expect(latestResult?.isTransitioning).toBe(true);
    expect(latestResult?.coverage).toEqual(freshCoverage);

    act(() => {
      latestResult?.refresh();
    });
    expect(telemetryRefresh).toHaveBeenCalledWith({ force: true });
    expect(cubeRefresh).not.toHaveBeenCalled();
  });

  it('gates URL sync and pauses all analytics queries while inactive, then refreshes bounds and active queries on reactivation', async () => {
    function ActivityHarness() {
      const value = useUsageAnalytics({
        language: 'en',
        totalLabel: 'Total',
        otherLabel: 'Other',
      });
      const location = useLocation();
      const navigate = useNavigate();
      useEffect(() => {
        latestResult = value;
        latestLocation = { pathname: location.pathname, search: location.search };
        navigateFn = navigate;
      });
      return null;
    }

    const renderWithActivity = async (active: boolean) => {
      await act(async () => {
        renderer?.update(
          <RouteActivityContext.Provider value={active}>
            <MemoryRouter initialEntries={['/usage-analytics?tab=insights&model=gpt-5']}>
              <ActivityHarness />
            </MemoryRouter>
          </RouteActivityContext.Provider>
        );
        await Promise.resolve();
      });
    };

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <MemoryRouter initialEntries={['/usage-analytics?tab=insights&model=gpt-5']}>
            <ActivityHarness />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });

    const lastCubeCall = () =>
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0];
    const lastClientsCall = () =>
      useMonitoringAnalyticsClientsMock.mock.calls[useMonitoringAnalyticsClientsMock.mock.calls.length - 1]?.[0];
    const lastTelemetryCall = () =>
      useMonitoringAnalyticsTelemetryMock.mock.calls[useMonitoringAnalyticsTelemetryMock.mock.calls.length - 1]?.[0];
    const lastHeatmapCall = () =>
      [...useMonitoringAnalyticsMock.mock.calls]
        .reverse()
        .find((call) => call[0].include?.heatmap && call[0].include?.summary)?.[0];
    const lastHeatmapDateCall = () =>
      [...useMonitoringAnalyticsMock.mock.calls]
        .reverse()
        .find((call) => call[0].include?.heatmap && !call[0].include?.summary)?.[0];

    const initialToMs = lastCubeCall()?.toMs ?? 0;
    expect(initialToMs).toBeGreaterThan(0);
    expect(lastCubeCall()?.paused).toBe(false);
    expect(lastClientsCall()?.paused).toBe(false);
    expect(lastTelemetryCall()?.paused).toBe(true);
    expect(lastHeatmapCall()?.paused).toBe(true);

    // Park the route inside HotRouteHost: every query is paused and URL sync stops.
    await renderWithActivity(false);
    expect(lastCubeCall()?.paused).toBe(true);
    expect(lastClientsCall()?.paused).toBe(true);
    expect(lastTelemetryCall()?.paused).toBe(true);
    expect(lastHeatmapCall()?.paused).toBe(true);
    expect(lastHeatmapDateCall()?.paused).toBe(true);
    cubeRefresh.mockClear();
    clientsRefresh.mockClear();
    telemetryRefresh.mockClear();
    heatmapRefresh.mockClear();

    await act(async () => {
      latestResult?.setFilters({ model: 'claude' });
      await Promise.resolve();
    });
    expect(latestLocation.search).toContain('model=gpt-5');
    expect(latestLocation.search).not.toContain('model=claude');

    await act(async () => {
      navigateFn?.('/usage-analytics?tab=insights&model=gemini');
      await Promise.resolve();
    });
    expect(latestLocation.search).toBe('?tab=insights&model=gemini');
    expect(latestResult?.filters.model).toBe('claude');

    // Advance clock and reactivate: bounds advance, URL syncs, and active tab queries refresh.
    vi.setSystemTime(Date.now() + 60_000);
    await renderWithActivity(true);

    expect(cubeRefresh).toHaveBeenCalledWith({ force: true });
    expect(clientsRefresh).toHaveBeenCalledWith({ force: true });
    expect(telemetryRefresh).not.toHaveBeenCalled();
    expect(heatmapRefresh).not.toHaveBeenCalled();
    expect(lastCubeCall()?.paused).toBe(false);
    expect(lastClientsCall()?.paused).toBe(false);
    expect(lastCubeCall()?.toMs).toBe(initialToMs + 60_000);
    expect(lastClientsCall()?.toMs).toBe(initialToMs + 60_000);
    expect(latestResult?.filters.model).toBe('gemini');
  });

  it('clears a manual selection when navigating to the bare analytics URL', async () => {
    await mount(['/usage-analytics?api_key_hashes=hash_prod&api_key_hashes=hash_dev']);
    await act(async () => {
      navigateFn?.('/usage-analytics');
      await Promise.resolve();
    });
    expect(latestResult?.filters.apiKeyHash).toBe('all');
    expect(latestResult?.filters.apiKeyHashes).toBeUndefined();
  });

  it('preserves manual multi-hash scope in requests and URL, then clears it', async () => {
    await mount(['/usage-analytics?api_key_hashes=hash_prod&api_key_hashes=hash_dev']);
    expect(latestResult?.filters.apiKeyHashes).toEqual(['hash_prod', 'hash_dev']);
    const hashes = ['hash_prod', 'hash_dev'];
    const cubeCalls = useMonitoringAnalyticsCubeMock.mock.calls;
    const clientCalls = useMonitoringAnalyticsClientsMock.mock.calls;
    const telemetryCalls = useMonitoringAnalyticsTelemetryMock.mock.calls;
    expect(cubeCalls[cubeCalls.length - 1]?.[0].filters?.api_key_hashes).toEqual(hashes);
    expect(clientCalls[clientCalls.length - 1]?.[0].filters?.api_key_hashes).toEqual(hashes);
    expect(telemetryCalls[telemetryCalls.length - 1]?.[0].filters?.api_key_hashes).toEqual(hashes);
    expect(new URLSearchParams(latestLocation.search).getAll('api_key_hashes')).toEqual(hashes);
    await act(async () => {
      latestResult?.setActiveTab('rhythm');
      await Promise.resolve();
    });
    const heatmap = [...useMonitoringAnalyticsMock.mock.calls].reverse()
      .find((call) => call[0].include?.heatmap && call[0].include?.summary)?.[0];
    expect(heatmap?.filters?.api_key_hashes).toEqual(hashes);
    await act(async () => {
      latestResult?.resetFilters();
      await Promise.resolve();
    });
    expect(latestResult?.filters.apiKeyHashes).toBeUndefined();
    expect(new URLSearchParams(latestLocation.search).has('api_key_hashes')).toBe(false);
    const latestCubeCalls = useMonitoringAnalyticsCubeMock.mock.calls;
    expect(latestCubeCalls[latestCubeCalls.length - 1]?.[0].filters?.api_key_hashes).toBeUndefined();
    const stored = JSON.parse(memoryStorage.get(USAGE_ANALYTICS_UI_STATE_STORAGE_KEY) ?? '{}');
    expect(stored.filters.apiKeyHashes).toBeUndefined();
  });

  it('forwards apiKeyHash/apiKeyHashes server-side in cube requests and exposes stale-scope + Rhythm transition contract', async () => {
    useMonitoringAnalyticsCubeMock.mockImplementation(() => ({
      enabled: true,
      loading: false,
      error: '',
      data: null,
      dataStale: true,
      isTransitioning: false,
      lastRefreshedAt: null,
      serviceBase: 'http://manager.local',
      unavailableReason: '',
      refresh: vi.fn(),
    }));
    useMonitoringAnalyticsMock.mockImplementation((params) => ({
      enabled: true,
      loading: Boolean(params.include?.summary),
      error: '',
      data: params.include?.summary ? heatmapResponseOverride : null,
      dataStale: Boolean(params.include?.summary),
      isTransitioning: Boolean(params.include?.summary),
      lastRefreshedAt: new Date(),
      serviceBase: 'http://manager.local',
      unavailableReason: '',
      refresh: vi.fn(),
    }));

    await mount(['/usage-analytics?api_key_hash=hash_prod']);
    const cubeCall =
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0];
    expect(cubeCall?.filters).toEqual({ api_key_hashes: ['hash_prod'] });
    expect(latestResult?.cubeDataStale).toBe(true);
    expect(latestResult?.activeDataStale).toBe(true);
    expect(latestResult?.analyticsSecurityScopeKey).toContain('hash_prod');

    await act(async () => {
      latestResult?.setActiveTab('rhythm');
      await Promise.resolve();
    });
    const heatmapCall = [...useMonitoringAnalyticsMock.mock.calls]
      .reverse()
      .find((call) => call[0].include?.heatmap && call[0].include?.summary)?.[0];
    expect(heatmapCall?.keepPreviousData).toBe(true);
    expect(heatmapCall?.securityScopeKey).toBe(JSON.stringify(['', '']));
    expect(latestResult?.heatmapDataStale).toBe(true);
    expect(latestResult?.activeDataStale).toBe(true);
    expect(latestResult?.isTransitioning).toBe(true);
    expect(latestResult?.heatmapLoaded).toBe(true);
  });

  it('keeps query securityScopeKey stable across interactive multi-key toggles while isolating apiKeyId boundaries', async () => {
    await mount(['/usage-analytics']);
    const initialSecurityKey =
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0]
        .securityScopeKey;

    await act(async () => {
      latestResult?.setFilters({
        apiKeyHash: 'hash_prod',
        apiKeyHashes: ['hash_prod'],
      });
      await Promise.resolve();
    });
    const oneKeySecurityKey =
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0]
        .securityScopeKey;
    expect(oneKeySecurityKey).toBe(initialSecurityKey);

    await act(async () => {
      latestResult?.setFilters({
        apiKeyHash: 'hash_prod',
        apiKeyHashes: ['hash_prod', 'hash_dev'],
      });
      await Promise.resolve();
    });
    const twoKeySecurityKey =
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0]
        .securityScopeKey;
    expect(twoKeySecurityKey).toBe(initialSecurityKey);
    expect(latestResult?.analyticsSecurityScopeKey).toContain('hash_dev');

    await act(async () => {
      latestResult?.setFilters({ apiKeyId: 'key-isolated-1' });
      await Promise.resolve();
    });
    const apiKeyIdSecurityKey =
      useMonitoringAnalyticsCubeMock.mock.calls[useMonitoringAnalyticsCubeMock.mock.calls.length - 1]?.[0]
        .securityScopeKey;
    expect(apiKeyIdSecurityKey).not.toBe(initialSecurityKey);
    expect(apiKeyIdSecurityKey).toContain('key-isolated-1');
  });
});
