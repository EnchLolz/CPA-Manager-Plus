import { useEffect } from 'react';
import { MemoryRouter } from 'react-router-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as EntitiesMonitoringModule from '@/entities/monitoring';
import { RouteActivityContext } from '@/router/routeActivity';
import type * as UsageServiceModule from '@/services/api/usageService';
import {
  ANALYTICS_CUBE_COLUMNS,
  type AnalyticsClientsRequest,
  type AnalyticsClientsResponse,
  type AnalyticsCubeRequest,
  type AnalyticsCubeResponse,
  type AnalyticsTelemetryRequest,
  type AnalyticsTelemetryResponse,
  type MonitoringAnalyticsRequest,
  type MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import { clearSwrCache } from '@/services/cache/swrCache';
import { useAuthStore, useConfigStore } from '@/stores';
import { useUsageAnalytics, type UseUsageAnalyticsReturn } from './hooks/useUsageAnalytics';

const getAnalyticsCubeMock =
  vi.fn<
    (
      base: string,
      managementKey: string | undefined,
      request: AnalyticsCubeRequest,
      signal?: AbortSignal
    ) => Promise<AnalyticsCubeResponse>
  >();
const getAnalyticsClientsMock =
  vi.fn<
    (
      base: string,
      managementKey: string | undefined,
      request: AnalyticsClientsRequest,
      signal?: AbortSignal
    ) => Promise<AnalyticsClientsResponse>
  >();
const getAnalyticsTelemetryMock =
  vi.fn<
    (
      base: string,
      managementKey: string | undefined,
      request: AnalyticsTelemetryRequest,
      signal?: AbortSignal
    ) => Promise<AnalyticsTelemetryResponse>
  >();
const getAnalyticsMock =
  vi.fn<
    (
      base: string,
      managementKey: string | undefined,
      request: MonitoringAnalyticsRequest,
      signal?: AbortSignal
    ) => Promise<MonitoringAnalyticsResponse>
  >();
const loadMonitoringMetaPayloadMock = vi.fn(async () => ({
  authFiles: [],
  authFilesLoaded: true,
  channels: [],
  channelsLoaded: true,
  error: '',
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof UsageServiceModule>();
  return {
    ...actual,
    monitoringAnalyticsApi: {
      ...actual.monitoringAnalyticsApi,
      getAnalyticsCube: (
        base: string,
        managementKey: string | undefined,
        request: AnalyticsCubeRequest,
        signal?: AbortSignal
      ) => getAnalyticsCubeMock(base, managementKey, request, signal),
      getAnalyticsClients: (
        base: string,
        managementKey: string | undefined,
        request: AnalyticsClientsRequest,
        signal?: AbortSignal
      ) => getAnalyticsClientsMock(base, managementKey, request, signal),
      getAnalyticsTelemetry: (
        base: string,
        managementKey: string | undefined,
        request: AnalyticsTelemetryRequest,
        signal?: AbortSignal
      ) => getAnalyticsTelemetryMock(base, managementKey, request, signal),
      getAnalytics: (
        base: string,
        managementKey: string | undefined,
        request: MonitoringAnalyticsRequest,
        signal?: AbortSignal
      ) => getAnalyticsMock(base, managementKey, request, signal),
    },
  };
});

vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    available: true,
    managerServiceAvailable: true,
    checking: false,
    serviceBase: 'http://manager.local:8318',
    modelPricesAvailable: true,
    reason: '',
  }),
}));

vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof EntitiesMonitoringModule>();
  return {
    ...actual,
    useUsageData: () => ({
      modelPrices: {},
      apiKeyAliases: [],
      apiKeyAliasesLoaded: true,
      apiKeyAliasesError: false,
      loadApiKeyAliases: vi.fn(async () => undefined),
    }),
    loadMonitoringMetaPayload: () => loadMonitoringMetaPayloadMock(),
  };
});

Reflect.set(globalThis, 'IS_REACT_ACT_ENVIRONMENT', true);
function buildCubeResponse(generatedAtMs: number): AnalyticsCubeResponse {
  return {
    generated_at_ms: generatedAtMs,
    source: 'cube',
    window: {
      from_ms: generatedAtMs - 60_000,
      to_ms: generatedAtMs,
      timezone: 'UTC',
      requested_granularity: 'auto',
      granularity: 'hour',
      coarsened: false,
    },
    coverage: {
      scope: 'time_range',
      mode: 'raw',
      raw_complete: true,
      core_aggregate_used: false,
      raw_event_count: 0,
      raw_deleted_event_count: 0,
      min_deleted_timestamp_ms: 0,
      max_deleted_timestamp_ms: 0,
      fidelity_limitations: [],
    },
    pricing: {
      pricing_unavailable: false,
      priced_requests: 0,
      total_requests: 0,
      priced_ratio: 1,
      historical_banding_partial: false,
    },
    dims: {
      models: [],
      providers: [],
      api_keys: [],
      credentials: [],
    },
    columns: ANALYTICS_CUBE_COLUMNS,
    rows: [],
  };
}

function buildClientsResponse(generatedAtMs: number): AnalyticsClientsResponse {
  return {
    generated_at_ms: generatedAtMs,
    coverage: {
      fact_requests: 0,
      retained_requests: 0,
      retention_start_ms: 0,
      is_truncated_by_retention: false,
    },
    categories: [],
  };
}

function buildTelemetryResponse(generatedAtMs: number): AnalyticsTelemetryResponse {
  return {
    generated_at_ms: generatedAtMs,
    tps_mode: 'exclude_ttft',
    dimension: 'model',
    window: {
      from_ms: generatedAtMs - 60_000,
      to_ms: generatedAtMs,
      timezone: 'UTC',
      requested_granularity: 'hour',
      granularity: 'hour',
      coarsened: false,
    },
    coverage: {
      fact_requests: 0,
      retained_requests: 0,
      retention_start_ms: 0,
      is_truncated_by_retention: false,
      missing_response_model_calls: 0,
    },
    summary: {
      total_calls: 0,
      failed_calls: 0,
      success_rate: 100,
      latency: { samples: 0, sampled: false, avg: 0, p50: 0, p95: 0 },
      ttft: { samples: 0, sampled: false, avg: 0, p50: 0, p95: 0 },
      tps: { samples: 0, sampled: false, avg: 0, p50: 0, p95: 0 },
    },
    buckets: [],
    by_dimension: [],
    model_provider_matrix: [],
    scatter: [],
    movers: { risers: [], fallers: [], baseline_mode: 'unavailable' },
    failure_groups: [],
    substitution_pairs: [],
  };
}

function buildAnalyticsResponse(generatedAtMs: number): MonitoringAnalyticsResponse {
  return {
    generated_at_ms: generatedAtMs,
    granularity: 'hour',
    heatmap: [],
  };
}

describe('useUsageAnalytics reactivation with real monitoring analytics hooks', () => {
  const initialAuthState = useAuthStore.getState();
  const initialConfigState = useConfigStore.getState();
  let renderer: ReactTestRenderer | null = null;
  let latestResult: UseUsageAnalyticsReturn | null = null;
  const storageMap = new Map<string, string>();

  function Harness() {
    const result = useUsageAnalytics();
    useEffect(() => {
      latestResult = result;
    });
    return null;
  }

  beforeEach(() => {
    storageMap.clear();
    const mockStorage = {
      getItem: (key: string) => storageMap.get(key) ?? null,
      setItem: (key: string, value: string) => {
        storageMap.set(key, String(value));
      },
      removeItem: (key: string) => {
        storageMap.delete(key);
      },
      clear: () => {
        storageMap.clear();
      },
      key: (index: number) => Array.from(storageMap.keys())[index] ?? null,
      get length() {
        return storageMap.size;
      },
    };
    vi.stubGlobal('window', { localStorage: mockStorage });
    vi.stubGlobal('localStorage', mockStorage);
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-23T10:00:00.000Z'));
    clearSwrCache();
    getAnalyticsCubeMock.mockReset();
    getAnalyticsClientsMock.mockReset();
    getAnalyticsTelemetryMock.mockReset();
    getAnalyticsMock.mockReset();
    getAnalyticsCubeMock.mockImplementation(async (_base, _key, req: AnalyticsCubeRequest) =>
      buildCubeResponse(req.to_ms)
    );
    getAnalyticsClientsMock.mockImplementation(async (_base, _key, req: { to_ms: number }) =>
      buildClientsResponse(req.to_ms)
    );
    getAnalyticsTelemetryMock.mockImplementation(async (_base, _key, req: { to_ms: number }) =>
      buildTelemetryResponse(req.to_ms)
    );
    getAnalyticsMock.mockImplementation(async (_base, _key, req: MonitoringAnalyticsRequest) =>
      buildAnalyticsResponse(req.to_ms)
    );
    useAuthStore.setState({
      isAuthenticated: true,
      apiBase: 'https://api.example.com',
      managementKey: 'mgmt-key-1',
    });
    useConfigStore.setState({
      config: null,
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = null;
    }
    latestResult = null;
    useAuthStore.setState(initialAuthState);
    useConfigStore.setState(initialConfigState);
    clearSwrCache();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('sends reactivated t1 timestamps to getAnalyticsCube and getAnalyticsClients instead of stale t0', async () => {
    const t0 = Date.now();
    const renderTree = (active: boolean) => (
      <RouteActivityContext.Provider value={active}>
        <MemoryRouter initialEntries={['/usage-analytics?time_range=today']}>
          <Harness />
        </MemoryRouter>
      </RouteActivityContext.Provider>
    );

    await act(async () => {
      renderer = create(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(getAnalyticsCubeMock).toHaveBeenCalledTimes(1);
    expect(getAnalyticsCubeMock.mock.calls[0]?.[2].to_ms).toBe(t0);
    expect(getAnalyticsClientsMock).toHaveBeenCalledTimes(1);
    expect(getAnalyticsClientsMock.mock.calls[0]?.[2].to_ms).toBe(t0);
    expect(latestResult?.cube?.generated_at_ms).toBe(t0);

    // Park the route, clear mock history, and advance the clock past the SWR stale window.
    await act(async () => {
      renderer?.update(renderTree(false));
      await Promise.resolve();
    });
    getAnalyticsCubeMock.mockClear();
    getAnalyticsClientsMock.mockClear();

    const t1 = t0 + 60_000;
    vi.setSystemTime(t1);

    let resolveReactivatedCube!: (value: AnalyticsCubeResponse) => void;
    getAnalyticsCubeMock.mockImplementationOnce(
      () =>
        new Promise<AnalyticsCubeResponse>((resolve) => {
          resolveReactivatedCube = resolve;
        })
    );

    // Reactivating must keep warm t0 data visible immediately and send t1 (never stale t0).
    await act(async () => {
      renderer?.update(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(latestResult?.cube?.generated_at_ms).toBe(t0);
    expect(getAnalyticsCubeMock).toHaveBeenCalledTimes(1);
    for (const call of getAnalyticsCubeMock.mock.calls) {
      expect(call[2].to_ms).toBe(t1);
    }
    expect(getAnalyticsClientsMock).toHaveBeenCalledTimes(1);
    for (const call of getAnalyticsClientsMock.mock.calls) {
      expect(call[2].to_ms).toBe(t1);
    }

    await act(async () => {
      resolveReactivatedCube(buildCubeResponse(t1));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(latestResult?.cube?.generated_at_ms).toBe(t1);
  });

  it('revalidates with fresh t1 timestamps on reactivation even within the 30s SWR stale window', async () => {
    const t0 = Date.now();
    const renderTree = (active: boolean) => (
      <RouteActivityContext.Provider value={active}>
        <MemoryRouter initialEntries={['/usage-analytics?time_range=today']}>
          <Harness />
        </MemoryRouter>
      </RouteActivityContext.Provider>
    );

    await act(async () => {
      renderer = create(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(latestResult?.cube?.generated_at_ms).toBe(t0);

    await act(async () => {
      renderer?.update(renderTree(false));
      await Promise.resolve();
    });
    getAnalyticsCubeMock.mockClear();
    loadMonitoringMetaPayloadMock.mockClear();

    const t1 = t0 + 10_000;
    vi.setSystemTime(t1);

    await act(async () => {
      renderer?.update(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(getAnalyticsCubeMock).toHaveBeenCalledTimes(1);
    expect(getAnalyticsCubeMock.mock.calls[0]?.[2].to_ms).toBe(t1);
    expect(latestResult?.cube?.generated_at_ms).toBe(t1);
    expect(loadMonitoringMetaPayloadMock).toHaveBeenCalledTimes(1);
  });

  it('sends reactivated t1 timestamps to getAnalytics on the rhythm tab', async () => {
    const t0 = Date.now();
    const renderTree = (active: boolean) => (
      <RouteActivityContext.Provider value={active}>
        <MemoryRouter initialEntries={['/usage-analytics?tab=rhythm&time_range=today']}>
          <Harness />
        </MemoryRouter>
      </RouteActivityContext.Provider>
    );

    await act(async () => {
      renderer = create(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(getAnalyticsMock.mock.calls[0]?.[2].to_ms).toBe(t0);
    expect(getAnalyticsMock.mock.calls[0]?.[2].now_ms).toBe(t0);

    await act(async () => {
      renderer?.update(renderTree(false));
      await Promise.resolve();
    });
    getAnalyticsMock.mockClear();

    const t1 = t0 + 60_000;
    vi.setSystemTime(t1);

    await act(async () => {
      renderer?.update(renderTree(true));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(getAnalyticsMock.mock.calls[0]?.[2].to_ms).toBe(t1);
    expect(getAnalyticsMock.mock.calls[0]?.[2].now_ms).toBe(t1);
  });
});
