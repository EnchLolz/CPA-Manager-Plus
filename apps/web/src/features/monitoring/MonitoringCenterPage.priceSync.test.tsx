import { useEffect, type ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useUsageData, type UseUsageDataReturn } from '@/entities/monitoring/hooks/useUsageData';
import type { PanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { RouteActivityContext } from '@/router/routeActivity';
import type {
  ModelPriceSyncResponse,
  MonitoringAnalyticsRequest,
  MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import { clearSwrCache } from '@/services/cache/swrCache';
import type { ModelPrice } from '@/utils/usage';
import { MonitoringCenterPage } from './MonitoringCenterPage';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

type SummaryCardLike = {
  label?: string;
  fullLabel?: string;
  value?: string;
  meta?: string;
};

const mocks = vi.hoisted(() => ({
  auth: {
    apiBase: 'http://cpa-a.local:8317',
    managementKey: 'manager-key-a',
    connectionStatus: 'connected' as 'connected' | 'connecting' | 'disconnected' | 'error',
  },
  availability: {
    checking: false,
    panelHostConfirmed: true,
    panelHostMode: 'manager_embedded',
    panelBase: 'http://manager.local:8318',
    managerServiceBase: 'http://manager.local:8318',
    managerServiceAvailable: true,
    requestMonitoringAvailable: true,
    modelPricesAvailable: true,
    serverCodexInspectionAvailable: true,
    dockerSetupAvailable: true,
    externalManagerConfigAvailable: false,
    reason: '',
  } satisfies PanelFeatureAvailability,
  config: {},
  activeDataTab: 'accounts' as 'accounts' | 'realtime',
  lastPrimaryCards: [] as SummaryCardLike[],
  committedCostValues: [] as string[],
  lastHasPrices: false,
  lastRealtimeHasPrices: false,
  getModelPrices: vi.fn(),
  saveModelPrices: vi.fn(),
  syncModelPrices: vi.fn(),
  getApiKeyAliases: vi.fn(),
  getAnalytics: vi.fn(),
  loadMonitoringMetaPayload: vi.fn(),
  loadHeaderSnapshots: vi.fn(async () => undefined),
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

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => mocks.availability,
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: typeof mocks.auth) => unknown) => selector(mocks.auth),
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

vi.mock('@/stores/useNotificationStore', () => ({
  useNotificationStore: Object.assign(
    (selector: (state: Record<string, unknown>) => unknown) =>
      selector({ showNotification: vi.fn(), showConfirmation: vi.fn() }),
    { getState: () => ({ showNotification: vi.fn(), showConfirmation: vi.fn() }) }
  ),
}));

vi.mock('@/stores/useUsageHeaderSnapshotStore', () => ({
  useUsageHeaderSnapshotStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ items: [], generatedAtMs: 0 }),
}));

vi.mock('@/stores/useAccountCredentialMutationRevisionStore', () => ({
  useAccountCredentialMutationRevisionStore: (
    selector: (state: Record<string, unknown>) => unknown
  ) => selector({ events: {} }),
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/usageService')>();
  return {
    ...actual,
    usageServiceApi: {
      ...actual.usageServiceApi,
      getModelPrices: mocks.getModelPrices,
      saveModelPrices: mocks.saveModelPrices,
      syncModelPrices: mocks.syncModelPrices,
      getApiKeyAliases: mocks.getApiKeyAliases,
    },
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
  };
});

vi.mock('@/features/monitoring/hooks/useHeaderSnapshotsLoader', () => ({
  useHeaderSnapshotsLoader: () => mocks.loadHeaderSnapshots,
}));

vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn(),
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
      activeDataTab: mocks.activeDataTab,
      autoRefreshMs: '0',
    }),
  };
});

vi.mock('@/features/monitoring/components/MonitoringSummarySection', () => ({
  MonitoringSummarySection: (props: { primaryCards: SummaryCardLike[] }) => {
    mocks.lastPrimaryCards = props.primaryCards;
    const costCard = props.primaryCards.find(
      (card) => card.fullLabel === 'monitoring.estimated_cost'
    );
    if (costCard?.value !== undefined) {
      mocks.committedCostValues.push(costCard.value);
    }
    return null;
  },
}));

vi.mock('@/features/monitoring/components/AccountOverviewPanel', () => ({
  AccountOverviewPanel: (props: { hasPrices: boolean }) => {
    mocks.lastHasPrices = props.hasPrices;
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
  MonitoringFiltersPanel: () => null,
}));

vi.mock('@/features/monitoring/components/UsageImportProgressModal', () => ({
  UsageImportProgressModal: () => null,
}));

vi.mock('@/features/monitoring/components/MonitoringStatusHeader', () => ({
  MonitoringStatusHeader: () => null,
  MonitoringStatusSummary: () => null,
}));

vi.mock('@/features/monitoring/components/RealtimeEventsPanel', () => ({
  RealtimeEventsPanel: (props: { hasPrices: boolean }) => {
    mocks.lastRealtimeHasPrices = props.hasPrices;
    return null;
  },
  RealtimeEventsPanelActions: () => null,
}));

const flushPromises = async () => {
  await Promise.resolve();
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

const makeAnalyticsResponse = (totalCost: number): MonitoringAnalyticsResponse => ({
  generated_at_ms: Date.now(),
  granularity: 'hour',
  summary: {
    total_calls: 33,
    success_calls: 33,
    failure_calls: 0,
    success_rate: 1,
    input_tokens: 7_000_000,
    output_tokens: 5_000,
    reasoning_tokens: 316,
    cached_tokens: 6_900_000,
    cache_read_tokens: 0,
    cache_creation_tokens: 0,
    cache_hit_rate: 0.984,
    total_tokens: 7_100_000,
    total_cost: totalCost,
    average_cost_per_call: totalCost / 33,
    average_latency_ms: 9_670,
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
      calls: 33,
      success_calls: 33,
      failure_calls: 0,
      success_rate: 1,
      input_tokens: 7_000_000,
      output_tokens: 5_000,
      cached_tokens: 6_900_000,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      total_tokens: 7_100_000,
      cost: totalCost,
      average_latency_ms: 9_670,
      last_seen_ms: Date.now(),
    },
  ],
  coverage: {
    scope: 'time_range',
    mode: 'raw',
    raw_complete: true,
    core_aggregate_used: false,
    raw_event_count: 33,
    raw_deleted_event_count: 0,
    min_deleted_timestamp_ms: 0,
    max_deleted_timestamp_ms: 0,
    fidelity_limitations: [],
    pricing_unavailable: false,
  },
});

const makeFilterSelectorsResponse = (): MonitoringAnalyticsResponse => ({
  generated_at_ms: Date.now(),
  granularity: 'hour',
  filter_options: {
    account_count: 1,
    api_key_count: 0,
    accounts: ['alice@example.com'],
    api_key_hashes: [],
    models: ['gpt-6.3-astra'],
    providers: ['codex'],
  },
});

const getCostCard = () =>
  mocks.lastPrimaryCards.find((card) => card.fullLabel === 'monitoring.estimated_cost');

describe('MonitoringCenterPage cross-route price sync', () => {
  let renderer: ReactTestRenderer | null = null;
  let pricesPageApi!: UseUsageDataReturn;

  function DualWorkspace({ monitoringActive }: { monitoringActive: boolean }) {
    const pricesApi = useUsageData({ loadUsageEvents: false });
    useEffect(() => {
      pricesPageApi = pricesApi;
    }, [pricesApi]);
    return (
      <RouteActivityContext.Provider value={monitoringActive}>
        <MonitoringCenterPage />
      </RouteActivityContext.Provider>
    );
  }

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 12, 0, 0));
    clearSwrCache();
    mocks.activeDataTab = 'accounts';
    mocks.lastPrimaryCards = [];
    mocks.committedCostValues = [];
    mocks.lastHasPrices = false;
    mocks.lastRealtimeHasPrices = false;
    mocks.getModelPrices.mockReset().mockResolvedValue({ prices: {} });
    mocks.saveModelPrices.mockReset();
    mocks.syncModelPrices.mockReset();
    mocks.getApiKeyAliases.mockReset().mockResolvedValue({ items: [] });
    mocks.loadHeaderSnapshots.mockClear();
    mocks.loadMonitoringMetaPayload.mockReset().mockResolvedValue({
      authFiles: [{ name: 'alice.json', auth_index: 'auth-a', provider: 'codex' }],
      authFilesLoaded: true,
      channels: [],
      channelsLoaded: true,
      error: '',
    });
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

  it('updates cost card from missing prices to synced cost on warm return without flashing $0.00 while analytics revalidates', async () => {
    const revalidatedAnalytics = createDeferred<MonitoringAnalyticsResponse>();
    let mainCalls = 0;
    mocks.getAnalytics.mockImplementation(
      (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) => {
        if (request.include?.filter_selectors) {
          return Promise.resolve(makeFilterSelectorsResponse());
        }
        mainCalls += 1;
        return mainCalls === 1 ? Promise.resolve(makeAnalyticsResponse(0)) : revalidatedAnalytics.promise;
      }
    );

    const syncedPrices: Record<string, ModelPrice> = {
      'gpt-6.3-astra': { prompt: 8, completion: 40, cache: 0.4 },
    };
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: syncedPrices,
      candidates: [],
      matched: syncedPrices,
      unmatched: [],
      imported: 1,
      skipped: 0,
    } satisfies ModelPriceSyncResponse);

    await act(async () => {
      renderer = create(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('--');
    expect(getCostCard()?.meta).toBe('monitoring.estimated_cost_missing');
    expect(mocks.lastHasPrices).toBe(false);

    // Park Monitoring (user navigates to Model Prices), sync prices, then return to warm Monitoring.
    await act(async () => {
      renderer!.update(<DualWorkspace monitoringActive={false} />);
      await flushPromises();
    });
    await act(async () => {
      await pricesPageApi.syncModelPrices(['gpt-6.3-astra']);
      await flushPromises();
    });
    await act(async () => {
      renderer!.update(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });

    // While revalidated analytics is still pending, never commit a false $0.00 from the pre-pricing aggregate.
    expect(mainCalls).toBe(2);
    expect(getCostCard()?.value).toBe('--');
    expect(mocks.committedCostValues).not.toContain('$0.00');
    expect(mocks.lastHasPrices).toBe(false);

    // Once revalidated analytics resolves, the cost card publishes the real amount atomically.
    await act(async () => {
      revalidatedAnalytics.resolve(makeAnalyticsResponse(9.51));
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('$9.51');
    expect(getCostCard()?.meta).toBe('monitoring.estimated_cost_hint');
    expect(mocks.committedCostValues).not.toContain('$0.00');
    expect(mocks.lastHasPrices).toBe(true);
  });

  it('revalidates active Monitoring analytics when a deferred price sync settles after returning from Model Prices', async () => {
    const deferredSync = createDeferred<ModelPriceSyncResponse>();
    const revalidatedAnalytics = createDeferred<MonitoringAnalyticsResponse>();
    let mainCalls = 0;
    mocks.getAnalytics.mockImplementation(
      (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) => {
        if (request.include?.filter_selectors) {
          return Promise.resolve(makeFilterSelectorsResponse());
        }
        mainCalls += 1;
        return mainCalls === 1 ? Promise.resolve(makeAnalyticsResponse(0)) : revalidatedAnalytics.promise;
      }
    );
    mocks.syncModelPrices.mockReturnValueOnce(deferredSync.promise);

    await act(async () => {
      renderer = create(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(mainCalls).toBe(1);
    expect(getCostCard()?.value).toBe('--');

    // Navigate to Model Prices, start slow sync, then return to Monitoring BEFORE sync finishes.
    await act(async () => {
      renderer!.update(<DualWorkspace monitoringActive={false} />);
      await flushPromises();
    });
    let syncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      syncPromise = pricesPageApi.syncModelPrices(['gpt-6.3-astra']);
      await flushPromises();
    });
    await act(async () => {
      renderer!.update(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(mainCalls).toBe(1);

    // Deferred sync now completes while Monitoring is active and auto-refresh is off.
    const syncedPrices: Record<string, ModelPrice> = {
      'gpt-6.3-astra': { prompt: 8, completion: 40, cache: 0.4 },
    };
    await act(async () => {
      deferredSync.resolve({
        prices: syncedPrices,
        candidates: [],
        matched: syncedPrices,
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await syncPromise;
      await flushPromises();
    });

    // Active monitor automatically triggers analytics revalidation and never commits $0.00 before it resolves.
    expect(mainCalls).toBe(2);
    expect(getCostCard()?.value).toBe('--');
    expect(mocks.committedCostValues).not.toContain('$0.00');
    expect(mocks.lastHasPrices).toBe(false);

    await act(async () => {
      revalidatedAnalytics.resolve(makeAnalyticsResponse(9.51));
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('$9.51');
    expect(getCostCard()?.meta).toBe('monitoring.estimated_cost_hint');
    expect(mocks.committedCostValues).not.toContain('$0.00');
    expect(mocks.lastHasPrices).toBe(true);
  });

  it('keeps client-recomputed realtime row prices available immediately while aggregate analytics revalidates', async () => {
    mocks.activeDataTab = 'realtime';
    const revalidatedAnalytics = createDeferred<MonitoringAnalyticsResponse>();
    let mainCalls = 0;
    mocks.getAnalytics.mockImplementation(
      (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) => {
        if (request.include?.filter_selectors) {
          return Promise.resolve(makeFilterSelectorsResponse());
        }
        mainCalls += 1;
        return mainCalls === 1 ? Promise.resolve(makeAnalyticsResponse(0)) : revalidatedAnalytics.promise;
      }
    );

    const syncedPrices: Record<string, ModelPrice> = {
      'gpt-6.3-astra': { prompt: 8, completion: 40, cache: 0.4 },
    };
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: syncedPrices,
      candidates: [],
      matched: syncedPrices,
      unmatched: [],
      imported: 1,
      skipped: 0,
    } satisfies ModelPriceSyncResponse);

    await act(async () => {
      renderer = create(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(mocks.lastRealtimeHasPrices).toBe(false);

    await act(async () => {
      await pricesPageApi.syncModelPrices(['gpt-6.3-astra']);
      await flushPromises();
    });

    // Realtime panel receives rawHasPrices=true immediately while server aggregate is still pending.
    expect(mocks.lastRealtimeHasPrices).toBe(true);
    expect(mocks.committedCostValues).not.toContain('$0.00');

    await act(async () => {
      revalidatedAnalytics.resolve(makeAnalyticsResponse(9.51));
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('$9.51');
  });

  it('does not expose false $0.00 when filter-selector revalidation fails while main analytics is still pending', async () => {
    const revalidatedAnalytics = createDeferred<MonitoringAnalyticsResponse>();
    let mainCalls = 0;
    let selectorCalls = 0;
    mocks.getAnalytics.mockImplementation(
      (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) => {
        if (request.include?.filter_selectors) {
          selectorCalls += 1;
          return selectorCalls === 1
            ? Promise.resolve(makeFilterSelectorsResponse())
            : Promise.reject(new Error('selector failed'));
        }
        mainCalls += 1;
        return mainCalls === 1 ? Promise.resolve(makeAnalyticsResponse(0)) : revalidatedAnalytics.promise;
      }
    );

    const syncedPrices: Record<string, ModelPrice> = {
      'gpt-6.3-astra': { prompt: 8, completion: 40, cache: 0.4 },
    };
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: syncedPrices,
      candidates: [],
      matched: syncedPrices,
      unmatched: [],
      imported: 1,
      skipped: 0,
    } satisfies ModelPriceSyncResponse);

    await act(async () => {
      renderer = create(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('--');

    await act(async () => {
      await pricesPageApi.syncModelPrices(['gpt-6.3-astra']);
      await flushPromises();
    });

    // Selector request failed, but main analytics is still pending: must NOT flash $0.00.
    expect(selectorCalls).toBe(2);
    expect(mainCalls).toBe(2);
    expect(getCostCard()?.value).toBe('--');
    expect(mocks.committedCostValues).not.toContain('$0.00');

    await act(async () => {
      revalidatedAnalytics.resolve(makeAnalyticsResponse(9.51));
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('$9.51');
  });

  it('does not commit a transient $0.00 on initial hydration when Monitoring genuinely remounts with newly synced prices and an invalidated zero-cost aggregate', async () => {
    const revalidatedAnalytics = createDeferred<MonitoringAnalyticsResponse>();
    let mainCalls = 0;
    mocks.getAnalytics.mockImplementation(
      (_base: string, _key: string | undefined, request: MonitoringAnalyticsRequest) => {
        if (request.include?.filter_selectors) {
          return Promise.resolve(makeFilterSelectorsResponse());
        }
        mainCalls += 1;
        return mainCalls === 1 ? Promise.resolve(makeAnalyticsResponse(0)) : revalidatedAnalytics.promise;
      }
    );

    const syncedPrices: Record<string, ModelPrice> = {
      'gpt-6.3-astra': { prompt: 8, completion: 40, cache: 0.4 },
    };
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: syncedPrices,
      candidates: [],
      matched: syncedPrices,
      unmatched: [],
      imported: 1,
      skipped: 0,
    } satisfies ModelPriceSyncResponse);

    function PricesOnlyHost() {
      const pricesApi = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        pricesPageApi = pricesApi;
      }, [pricesApi]);
      return null;
    }

    // 1. Mount Monitoring initially with empty prices and zero-cost server aggregate.
    await act(async () => {
      renderer = create(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('--');

    // 2. Genuinely unmount Monitoring (narrow/mobile navigation), sync prices on Model Prices.
    await act(async () => {
      renderer!.update(<PricesOnlyHost />);
      await flushPromises();
    });
    await act(async () => {
      await pricesPageApi.syncModelPrices(['gpt-6.3-astra']);
      await flushPromises();
    });

    // 3. Remount a brand-new MonitoringCenterPage while revalidated analytics is still pending.
    mocks.committedCostValues = [];
    await act(async () => {
      renderer!.update(<DualWorkspace monitoringActive={true} />);
      await flushPromises();
    });

    // Initial synchronous hydration must already observe invalidated=true and never commit $0.00.
    expect(mainCalls).toBe(2);
    expect(mocks.committedCostValues).not.toContain('$0.00');
    expect(getCostCard()?.value).toBe('--');

    await act(async () => {
      revalidatedAnalytics.resolve(makeAnalyticsResponse(9.51));
      await flushPromises();
    });
    expect(getCostCard()?.value).toBe('$9.51');
    expect(mocks.committedCostValues).not.toContain('$0.00');
  });
});
