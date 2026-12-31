import { type ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { RouteActivityContext } from '@/router/routeActivity';
import {
  monitoringAnalyticsApi,
  type MonitoringAnalyticsRequest,
  type MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  clearSwrCache,
  pruneSwrCache,
} from '@/services/cache/swrCache';
import { invalidateUsageAnalyticsCaches } from '@/services/cache/swrInvalidation';
import type { MonitoringAccountRow } from './hooks/useMonitoringData';
import { MonitoringCenterPage } from './MonitoringCenterPage';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  config: {},
  modelPrices: {},
  apiKeyAliases: [],
  headerItems: [],
  events: {},
  apiBase: 'http://cpa-a.local:8317',
  managementKey: 'manager-key-a',
  connectionStatus: 'connected' as 'connected' | 'connecting' | 'disconnected' | 'error',
  autoRefreshMs: '0',
  lastAccountRows: [] as MonitoringAccountRow[],
  lastOnRefreshAll: null as (() => void | Promise<void>) | null,
  lastHeaderRefresh: null as (() => void | Promise<void>) | null,
  loadMonitoringMetaPayload: vi.fn(),
  loadApiKeyAliases: vi.fn(async () => undefined),
  reloadModelPrices: vi.fn(async () => undefined),
  loadHeaderSnapshots: vi.fn(async () => undefined),
  getAnalytics: vi.fn(),
}));

vi.mock('react-router-dom', () => ({
  Link: ({ children, to }: { children?: ReactNode; to?: string }) => (
    <a href={typeof to === 'string' ? to : ''}>{children}</a>
  ),
  useLocation: () => ({ pathname: '/monitoring', search: '', hash: '', state: null, key: 'test' }),
  useNavigate: () => vi.fn(),
}));

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>();
  return {
    ...actual,
    useTranslation: () => ({
      t: (key: string) => key,
      i18n: { language: 'en' },
    }),
  };
});

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({
      apiBase: mocks.apiBase,
      managementKey: mocks.managementKey,
      connectionStatus: mocks.connectionStatus,
    }),
  useConfigStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ config: mocks.config, fetchConfig: vi.fn(async () => ({})) }),
  useNotificationStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ showNotification: vi.fn(), showConfirmation: vi.fn() }),
  useQuotaStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({
      antigravityQuota: {},
      claudeQuota: {},
      codexQuota: {},
      kimiQuota: {},
      genericQuota: {},
      xaiQuota: {},
      setAntigravityQuota: vi.fn(),
      setClaudeQuota: vi.fn(),
      setCodexQuota: vi.fn(),
      setKimiQuota: vi.fn(),
      setXaiQuota: vi.fn(),
      setGenericQuota: vi.fn(),
    }),
}));

vi.mock('@/stores/useUsageHeaderSnapshotStore', () => ({
  useUsageHeaderSnapshotStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ items: mocks.headerItems, generatedAtMs: 0 }),
}));

vi.mock('@/stores/useAccountCredentialMutationRevisionStore', () => ({
  useAccountCredentialMutationRevisionStore: (
    selector: (state: Record<string, unknown>) => unknown
  ) => selector({ events: mocks.events }),
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/usageService')>();
  return {
    ...actual,
    monitoringAnalyticsApi: {
      ...actual.monitoringAnalyticsApi,
      getAnalytics: mocks.getAnalytics,
    },
  };
});

vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/entities/monitoring')>();
  return {
    ...actual,
    loadMonitoringMetaPayload: mocks.loadMonitoringMetaPayload,
    useUsageData: () => ({
      loading: false,
      error: '',
      modelPrices: mocks.modelPrices,
      reloadModelPrices: mocks.reloadModelPrices,
      apiKeyAliases: mocks.apiKeyAliases,
      apiKeyAliasesLoaded: true,
      apiKeyAliasesError: false,
      loadApiKeyAliases: mocks.loadApiKeyAliases,
      exportUsage: vi.fn(),
      importUsage: vi.fn(),
      cancelUsageImport: vi.fn(),
    }),
  };
});

vi.mock('@/features/monitoring/hooks/useHeaderSnapshotsLoader', () => ({
  useHeaderSnapshotsLoader: () => mocks.loadHeaderSnapshots,
}));

vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn((callback: () => void | Promise<void>) => {
    mocks.lastHeaderRefresh = callback;
  }),
}));

vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: false,
    available: true,
    managerServiceAvailable: true,
    modelPricesAvailable: true,
    serviceBase: 'http://manager.local:8318',
    reason: '',
  }),
}));

vi.mock('@/hooks/useRequestMonitoringSwitch', () => ({
  useRequestMonitoringSwitch: () => ({
    enabling: false,
    failed: false,
    enableRequestMonitoring: vi.fn(async () => true),
  }),
}));

vi.mock('@/components/common/PageTransitionLayer', () => ({
  usePageTransitionLayer: () => null,
}));

vi.mock('@/components/common/useDatabaseMaintenance', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return {
    ...actual,
    useDatabaseMaintenance: () => ({ status: null }),
  };
});

vi.mock('@/features/monitoring/monitoringCenterUiState', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/features/monitoring/monitoringCenterUiState')>();
  return {
    ...actual,
    readMonitoringCenterUiState: () => ({
      ...actual.getDefaultMonitoringCenterUiState(),
      activeDataTab: 'accounts' as const,
      autoRefreshMs: mocks.autoRefreshMs,
    }),
  };
});

vi.mock('@/features/monitoring/components/AccountOverviewPanel', () => ({
  AccountOverviewPanel: (props: { rows: MonitoringAccountRow[] }) => {
    mocks.lastAccountRows = props.rows;
    return null;
  },
  AccountOverviewPanelActions: () => null,
}));

vi.mock('@/features/monitoring/components/AccountOverviewCard', () => ({
  AccountExpandedDetails: () => null,
  AccountOverviewCard: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringDataPanel', () => ({
  MonitoringDataPanel: (props: { activeTab: string; renderContent: (tab: string) => ReactNode }) =>
    props.renderContent(props.activeTab),
}));

vi.mock('@/features/monitoring/components/ApiKeySummaryPanel', () => ({
  ApiKeySummaryPanel: () => null,
  ApiKeySummaryPanelActions: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringActionBar', () => ({
  MonitoringActionBar: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringDatabaseMaintenanceHint', () => ({
  MonitoringDatabaseMaintenanceHint: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringFiltersPanel', () => ({
  MonitoringFiltersPanel: (props: { onRefreshAll?: () => void | Promise<void> }) => {
    mocks.lastOnRefreshAll = props.onRefreshAll ?? null;
    return null;
  },
}));

vi.mock('@/features/monitoring/components/UsageImportProgressModal', () => ({
  UsageImportProgressModal: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringSummarySection', () => ({
  MonitoringSummarySection: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringStatusHeader', () => ({
  MonitoringStatusHeader: () => null,
  MonitoringStatusSummary: () => null,
}));

vi.mock('@/features/monitoring/components/RealtimeEventsPanel', () => ({
  RealtimeEventsPanel: () => null,
  RealtimeEventsPanelActions: () => null,
}));

const getAnalyticsMock = vi.mocked(monitoringAnalyticsApi.getAnalytics);

const flushPromises = async () => {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
};

const createDeferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((nextResolve, nextReject) => {
    resolve = nextResolve;
    reject = nextReject;
  });
  return { promise, resolve, reject };
};

const makeAccountsAnalyticsResponse = (calls: number): MonitoringAnalyticsResponse => ({
  generated_at_ms: Date.now(),
  granularity: 'hour',
  summary: {
    total_calls: calls,
    success_calls: calls,
    failure_calls: 0,
    success_rate: 1,
    input_tokens: calls * 10,
    output_tokens: calls * 5,
    reasoning_tokens: 0,
    cached_tokens: 0,
    cache_read_tokens: 0,
    cache_creation_tokens: 0,
    cache_hit_rate: 0,
    total_tokens: calls * 15,
    total_cost: 0,
    average_cost_per_call: 0,
    average_latency_ms: 100,
    p95_latency_ms: null,
    p95_ttft_ms: null,
    zero_token_calls: 0,
    rpm_30m: 0,
    tpm_30m: 0,
    avg_daily_requests: 0,
    avg_daily_tokens: 0,
    approx_tasks: 0,
    approx_task_failures: 0,
    approx_task_success_rate: 1,
    zero_token_models: [],
  },
  account_stats: [
    {
      id: 'alice@example.com',
      account_snapshot: 'alice@example.com',
      auth_label_snapshot: 'Alice',
      auth_provider_snapshot: 'codex',
      auth_indices: ['auth-a'],
      sources: ['alice.json'],
      source_hashes: ['source-a'],
      calls,
      success_calls: calls,
      failure_calls: 0,
      success_rate: 1,
      input_tokens: calls * 10,
      output_tokens: calls * 5,
      cached_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      total_tokens: calls * 15,
      cost: 0,
      average_latency_ms: 100,
      last_seen_ms: Date.now(),
    },
  ],
});

const makeFilterSelectorsResponse = (accountCount: number): MonitoringAnalyticsResponse => ({
  generated_at_ms: Date.now(),
  granularity: 'hour',
  filter_options: {
    account_count: accountCount,
    api_key_count: 1,
    accounts: ['alice@example.com'],
    api_key_hashes: ['key-a'],
    models: ['gpt-5'],
    providers: ['codex'],
  },
});

const countMainAnalyticsCalls = () =>
  getAnalyticsMock.mock.calls.filter(
    (call) => Boolean((call[2] as MonitoringAnalyticsRequest | undefined)?.include?.account_stats)
  ).length;

const countFilterSelectorCalls = () =>
  getAnalyticsMock.mock.calls.filter(
    (call) => Boolean((call[2] as MonitoringAnalyticsRequest | undefined)?.include?.filter_selectors)
  ).length;

describe('MonitoringCenterPage hot-cache invalidation reactivation', () => {
  let renderer: ReactTestRenderer | null = null;
  let currentCalls = 10;

  const renderWithActivity = async (active: boolean) => {
    const element = (
      <RouteActivityContext.Provider value={active}>
        <MonitoringCenterPage />
      </RouteActivityContext.Provider>
    );
    await act(async () => {
      if (renderer) {
        renderer.update(element);
      } else {
        renderer = create(element);
      }
      await flushPromises();
    });
  };

  beforeEach(() => {
    vi.useFakeTimers();
    // Keep the default "today" range non-empty in every test time zone.
    vi.setSystemTime(new Date(2026, 11, 26, 12));
    clearSwrCache();
    currentCalls = 10;
    mocks.apiBase = 'http://cpa-a.local:8317';
    mocks.managementKey = 'manager-key-a';
    mocks.connectionStatus = 'connected';
    mocks.autoRefreshMs = '0';
    mocks.lastAccountRows = [];
    mocks.lastOnRefreshAll = null;
    mocks.lastHeaderRefresh = null;
    mocks.loadApiKeyAliases.mockClear();
    mocks.reloadModelPrices.mockClear();
    mocks.loadHeaderSnapshots.mockClear();
    mocks.loadMonitoringMetaPayload.mockReset().mockResolvedValue({
      authFiles: [{ name: 'alice.json', auth_index: 'auth-a', provider: 'codex' }],
      authFilesLoaded: true,
      channels: [],
      channelsLoaded: true,
      error: '',
    });
    mocks.getAnalytics.mockReset().mockImplementation(
      async (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) =>
        request.include?.filter_selectors
          ? makeFilterSelectorsResponse(1)
          : makeAccountsAnalyticsResponse(currentCalls)
    );
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = null;
    }
    clearSwrCache();
    vi.useRealTimers();
  });
  it('refreshes main stats once on warm return after coalesced invalidateUsageAnalyticsCaches() even with auto-refresh off and without reloading metadata', async () => {
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(1);
    expect(countFilterSelectorCalls()).toBe(1);
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(1);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(10);

    // Park hot route and emit multiple invalidations (e.g. confirm + rescan update): zero hidden fetches.
    await renderWithActivity(false);
    currentCalls = 25;
    invalidateUsageAnalyticsCaches();
    invalidateUsageAnalyticsCaches();
    invalidateUsageAnalyticsCaches();
    await act(async () => {
      await flushPromises();
    });
    expect(countMainAnalyticsCalls()).toBe(1);
    expect(countFilterSelectorCalls()).toBe(1);

    // Return quickly (< 1000ms throttleMs): coalesces to one stats refresh, zero metadata reloads.
    vi.advanceTimersByTime(200);
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(2);
    expect(countFilterSelectorCalls()).toBe(2);
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(1);
    expect(mocks.loadApiKeyAliases).toHaveBeenCalledTimes(0);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(25);

    // Subsequent hide/return without new invalidation does not refetch even past 30s and GC pruning.
    await renderWithActivity(false);
    vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS * 2);
    pruneSwrCache(1);
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(2);
    expect(countFilterSelectorCalls()).toBe(2);
  });

  it('does not refetch on warm return when no invalidation occurred even after exceeding SWR stale time', async () => {
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(1);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(10);

    await renderWithActivity(false);
    vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS * 3);
    pruneSwrCache(1);
    await renderWithActivity(true);

    expect(countMainAnalyticsCalls()).toBe(1);
    expect(countFilterSelectorCalls()).toBe(1);
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(1);
  });

  it('avoids duplicate analytics fetches when auto-refresh timer is enabled', async () => {
    mocks.autoRefreshMs = '30000';
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(1);
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(1);

    // Case A: return BEFORE interval elapses after invalidation -> stats-only refresh, no metadata reload.
    await renderWithActivity(false);
    currentCalls = 18;
    invalidateUsageAnalyticsCaches();
    vi.advanceTimersByTime(10_000);
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(2);
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(1);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(18);

    // Case B: return AFTER interval elapses after invalidation -> timer refreshAll covers analytics once (no double fetch).
    await renderWithActivity(false);
    currentCalls = 33;
    invalidateUsageAnalyticsCaches();
    vi.advanceTimersByTime(40_000);
    await renderWithActivity(true);
    await act(async () => {
      await flushPromises();
    });
    expect(mocks.loadMonitoringMetaPayload).toHaveBeenCalledTimes(2);
    expect(countMainAnalyticsCalls()).toBe(3);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(33);
  });

  it('respects connectionStatus and document visibility boundaries before running invalidated refresh', async () => {
    const originalDocument = globalThis.document;
    const visibilityListeners = new Set<() => void>();
    const fakeDocument = {
      visibilityState: 'visible' as DocumentVisibilityState,
      addEventListener: (event: string, listener: () => void) => {
        if (event === 'visibilitychange') visibilityListeners.add(listener);
      },
      removeEventListener: (event: string, listener: () => void) => {
        if (event === 'visibilitychange') visibilityListeners.delete(listener);
      },
    };
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      writable: true,
      value: fakeDocument,
    });

    try {
      await renderWithActivity(true);
      expect(countMainAnalyticsCalls()).toBe(1);

      // Disconnected boundary: returning while disconnected does not fetch until reconnected.
      await renderWithActivity(false);
      currentCalls = 21;
      invalidateUsageAnalyticsCaches();
      mocks.connectionStatus = 'disconnected';
      await renderWithActivity(true);
      expect(countMainAnalyticsCalls()).toBe(1);

      mocks.connectionStatus = 'connected';
      await renderWithActivity(true);
      expect(countMainAnalyticsCalls()).toBe(2);
      expect(mocks.lastAccountRows[0]?.totalCalls).toBe(21);

      // Document hidden boundary: invalidation while tab is hidden waits until tab becomes visible.
      await act(async () => {
        fakeDocument.visibilityState = 'hidden';
        visibilityListeners.forEach((listener) => listener());
        await flushPromises();
      });
      currentCalls = 29;
      invalidateUsageAnalyticsCaches();
      await act(async () => {
        await flushPromises();
      });
      expect(countMainAnalyticsCalls()).toBe(2);

      await act(async () => {
        fakeDocument.visibilityState = 'visible';
        visibilityListeners.forEach((listener) => listener());
        await flushPromises();
      });
      expect(countMainAnalyticsCalls()).toBe(3);
      expect(mocks.lastAccountRows[0]?.totalCalls).toBe(29);
    } finally {
      await act(async () => { renderer?.unmount(); });
      renderer = null;
      Object.defineProperty(globalThis, 'document', {
        configurable: true,
        writable: true,
        value: originalDocument,
      });
    }
  });

  it('aborts an in-flight invalidated refresh when parked and completes a clean one-time refresh on reactivation', async () => {
    await renderWithActivity(true);
    expect(countMainAnalyticsCalls()).toBe(1);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(10);

    // Park and invalidate, then return with a deferred main analytics response.
    await renderWithActivity(false);
    invalidateUsageAnalyticsCaches();

    const firstReturnDeferred = createDeferred<MonitoringAnalyticsResponse>();
    let firstReturnSignal: AbortSignal | undefined;
    let mainReturnAttempts = 0;
    mocks.getAnalytics.mockImplementation(
      (
        _base: string,
        _key: string | undefined,
        request: MonitoringAnalyticsRequest,
        signal?: AbortSignal
      ) => {
        if (request.include?.filter_selectors) {
          return Promise.resolve(makeFilterSelectorsResponse(1));
        }
        mainReturnAttempts += 1;
        if (mainReturnAttempts === 1) {
          firstReturnSignal = signal;
          return firstReturnDeferred.promise;
        }
        return Promise.resolve(makeAccountsAnalyticsResponse(42));
      }
    );

    await renderWithActivity(true);
    expect(mainReturnAttempts).toBe(1);
    expect(firstReturnSignal?.aborted).toBe(false);

    // Park mid-flight: aborts the in-flight request while preserving invalidated SWR state.
    await renderWithActivity(false);
    expect(firstReturnSignal?.aborted).toBe(true);

    // Reactivate again: retries cleanly once and updates the main table.
    await renderWithActivity(true);
    expect(mainReturnAttempts).toBe(2);
    expect(mocks.lastAccountRows[0]?.totalCalls).toBe(42);
  });

  it('reloads model prices on manual refresh and warm reactivation without polling prices on auto-refresh ticks', async () => {
    mocks.autoRefreshMs = '5000';
    await renderWithActivity(true);
    expect(mocks.reloadModelPrices).not.toHaveBeenCalled();

    // Auto-refresh interval tick refreshes monitoring data without polling model prices.
    await act(async () => {
      vi.advanceTimersByTime(5000);
      await flushPromises();
    });
    expect(mocks.loadApiKeyAliases).toHaveBeenCalledTimes(1);
    expect(mocks.reloadModelPrices).not.toHaveBeenCalled();

    // Manual toolbar refresh and header refresh both trigger silent model price reload.
    await act(async () => {
      await mocks.lastOnRefreshAll?.();
      await flushPromises();
    });
    expect(mocks.reloadModelPrices).toHaveBeenCalledTimes(1);
    expect(mocks.reloadModelPrices).toHaveBeenLastCalledWith({ silent: true });

    await act(async () => {
      await mocks.lastHeaderRefresh?.();
      await flushPromises();
    });
    expect(mocks.reloadModelPrices).toHaveBeenCalledTimes(2);
    expect(mocks.reloadModelPrices).toHaveBeenLastCalledWith({ silent: true });

    // Warm reactivation checks for invalidated model prices only.
    await renderWithActivity(false);
    await renderWithActivity(true);
    expect(mocks.reloadModelPrices).toHaveBeenCalledTimes(3);
    expect(mocks.reloadModelPrices).toHaveBeenLastCalledWith({
      silent: true,
      onlyIfInvalidated: true,
    });
  });
});
