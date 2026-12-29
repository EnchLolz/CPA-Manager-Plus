import { type ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ApiKeyAlias } from '@/services/api/usageService';
import { buildAnalyticsFilters } from '@/features/monitoring/model/analyticsAdapters';
import { buildMonitoringInitialStateFromQuery } from '@/features/monitoring/model/monitoringCenterPageModel';
import { getDefaultMonitoringCenterUiState } from '@/features/monitoring/monitoringCenterUiState';
import { MonitoringCenterPage } from './MonitoringCenterPage';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  search: '?apiKeyId=key_prod',
  apiKeyAliases: [] as ApiKeyAlias[],
  apiKeyAliasesLoaded: true,
  apiKeyAliasesError: false,
  lastScopeFilters: undefined as
    | {
        account?: string;
        channel?: string;
        authIndex?: string;
        clientCategory?: string;
        failCode?: string;
        apiKeyHash?: string;
        apiKeyHashes?: string[];
      }
    | undefined,
  lastScopeApiKeyHash: '' as string | undefined,
  lastScopeApiKeyHashes: undefined as string[] | undefined,
  lastSuspendAnalytics: false,
  lastCombinedError: '',
  lastActiveDataTab: '',
  lastSelectedAccount: '',
  lastSelectedChannel: '',
  lastActiveDrilldownFilters: [] as Array<{
    key: string;
    label: string;
    value: string;
    onClear?: () => void;
  }>,
  navigate: vi.fn(),
  lastClearFilters: undefined as (() => void) | undefined,
  lastApiKeyChange: undefined as ((value: string) => void) | undefined,
  lastApiKeyHashesChange: undefined as ((values: string[]) => void) | undefined,
  lastSelectedApiKeyHashes: undefined as readonly string[] | undefined,
  lastTimeRangeChange: undefined as ((value: string) => void) | undefined,
  lastCustomRangeApply: undefined as ((value: { startMs: number; endMs: number }) => void) | undefined,
  lastModelChange: undefined as ((value: string) => void) | undefined,
  lastRealtimePageSizeChange: undefined as ((pageSize: number) => void) | undefined,
  lastAccountPageSizeChange: undefined as ((pageSize: number) => void) | undefined,
  lastAccountPageSize: undefined as number | undefined,
  unscopedActiveCalls: 0,
}));

vi.mock('react-router-dom', () => ({
  useLocation: () => ({
    pathname: '/monitoring',
    search: mocks.search,
    hash: '',
    state: null,
    key: 'test',
  }),
  useNavigate: () => mocks.navigate,
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => undefined },
  useTranslation: () => ({
    t: (key: string, options?: { defaultValue?: string }) => options?.defaultValue || key,
    i18n: { language: 'en' },
  }),
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({
      apiBase: '/console/api/v2/cpamp',
      managementKey: 'manager-key',
      connectionStatus: 'connected',
    }),
  useConfigStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ config: { apiKeys: [] } }),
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
    selector({ items: [], generatedAtMs: 0 }),
}));

vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/entities/monitoring')>();
  return {
    ...actual,
    useUsageData: () => ({
      loading: false,
      error: '',
      modelPrices: {},
      apiKeyAliases: mocks.apiKeyAliases,
      apiKeyAliasesLoaded: mocks.apiKeyAliasesLoaded,
      apiKeyAliasesError: mocks.apiKeyAliasesError,
      loadApiKeyAliases: vi.fn(async () => undefined),
      exportUsage: vi.fn(),
      importUsage: vi.fn(),
      cancelUsageImport: vi.fn(),
    }),
  };
});

vi.mock('@/features/monitoring/hooks/useMonitoringData', () => ({
  buildRealtimeMonitorRows: () => [],
  getRangeBounds: () => ({ startMs: 0, endMs: Date.now() }),
  useMonitoringData: (params: {
    scopeFilters?: {
      account?: string;
      channel?: string;
      authIndex?: string;
      clientCategory?: string;
      failCode?: string;
      apiKeyHash?: string;
      apiKeyHashes?: string[];
    };
    suspendAnalytics?: boolean;
  }) => {
    mocks.lastScopeFilters = params?.scopeFilters;
    mocks.lastScopeApiKeyHash = params?.scopeFilters?.apiKeyHash;
    mocks.lastScopeApiKeyHashes = params?.scopeFilters?.apiKeyHashes;
    mocks.lastSuspendAnalytics = Boolean(params?.suspendAnalytics);
    if (!params?.suspendAnalytics && params?.scopeFilters?.apiKeyHash === 'all') {
      mocks.unscopedActiveCalls += 1;
    }
    return {
      loading: false,
      error: '',
      authFiles: [],
      channels: [],
      summary: {
        totalCalls: 0,
        successCalls: 0,
        failureCalls: 0,
        successRate: 0,
        inputTokens: 0,
        outputTokens: 0,
        reasoningTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        totalTokens: 0,
        totalCost: 0,
        averageLatencyMs: null,
        rpm30m: 0,
        tpm30m: 0,
        avgDailyRequests: 0,
        avgDailyTokens: 0,
        approxTasks: 0,
        approxTaskFailures: 0,
        approxTaskSuccessRate: 0,
        zeroTokenCalls: 0,
        zeroTokenModels: [],
      },
      metadata: {
        totalAuthFiles: 0,
        activeAuthFiles: 0,
        unavailableAuthFiles: 0,
        runtimeOnlyAuthFiles: 0,
        totalChannels: 0,
        enabledChannels: 0,
        configuredModels: 0,
        planTypes: [],
      },
      statusChips: [],
      timeline: [],
      timelineGranularity: 'hour' as const,
      hourlyDistribution: [],
      modelShareRows: [],
      channelRows: [],
      modelRows: [],
      failureSourceRows: [],
      taskBuckets: [],
      recentFailures: [],
      accountRows: [],
      apiKeyRows: [],
      filterOptions: {
        accountRows: [],
        apiKeyRows: [],
        providers: [],
        models: [],
        channels: [],
        headerTraceIds: [],
      },
      filteredRows: [],
      eventsHasMore: false,
      eventsLoadingMore: false,
      eventsRetentionLimited: false,
      eventsTotalCount: 0,
      eventsLoadedCount: 0,
      lastRefreshedAt: new Date(1),
      isTransitioningScope: false,
      hasPresentationSnapshot: true,
      refreshMeta: vi.fn(),
      loadMoreEvents: vi.fn(),
    };
  },
}));

vi.mock('@/features/monitoring/hooks/useHeaderSnapshotsLoader', () => ({
  useHeaderSnapshotsLoader: () => vi.fn(async () => undefined),
}));
vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn(),
}));
vi.mock('@/hooks/useInterval', () => ({ useInterval: vi.fn() }));
vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: false,
    available: true,
    serviceBase: 'http://manager.local:8318',
    modelPricesAvailable: true,
    reason: '',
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
vi.mock('@/features/monitoring/components/MonitoringDataPanel', () => ({
  MonitoringDataPanel: (props: { activeTab: string; renderContent: (tab: string) => ReactNode }) => {
    mocks.lastActiveDataTab = props.activeTab;
    return props.renderContent(props.activeTab);
  },
}));
vi.mock('@/features/monitoring/components/AccountOverviewPanel', () => ({
  AccountOverviewPanel: (props: {
    accountPageSize?: number;
    onPageSizeChange?: (pageSize: number) => void;
  }) => {
    mocks.lastAccountPageSize = props.accountPageSize;
    mocks.lastAccountPageSizeChange = props.onPageSizeChange;
    return null;
  },
  AccountOverviewPanelActions: () => null,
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
  MonitoringFiltersPanel: (props: {
    selectedAccount?: string;
    selectedChannel?: string;
    selectedApiKeyHashes?: readonly string[];
    activeDrilldownFilters?: Array<{
      key: string;
      label: string;
      value: string;
      onClear?: () => void;
    }>;
    combinedError?: string;
    onClearFilters?: () => void;
    onApiKeyChange?: (value: string) => void;
    onApiKeyHashesChange?: (values: string[]) => void;
    onTimeRangeChange?: (value: string) => void;
    onCustomRangeApply?: (value: { startMs: number; endMs: number }) => void;
    onModelChange?: (value: string) => void;
  }) => {
    mocks.lastSelectedAccount = props.selectedAccount || '';
    mocks.lastSelectedChannel = props.selectedChannel || '';
    mocks.lastSelectedApiKeyHashes = props.selectedApiKeyHashes;
    mocks.lastActiveDrilldownFilters = props.activeDrilldownFilters ?? [];
    mocks.lastCombinedError = props.combinedError || '';
    mocks.lastClearFilters = props.onClearFilters;
    mocks.lastApiKeyChange = props.onApiKeyChange;
    mocks.lastApiKeyHashesChange = props.onApiKeyHashesChange;
    mocks.lastTimeRangeChange = props.onTimeRangeChange;
    mocks.lastCustomRangeApply = props.onCustomRangeApply;
    mocks.lastModelChange = props.onModelChange;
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
  RealtimeEventsPanel: (props: { onPageSizeChange?: (pageSize: number) => void }) => {
    mocks.lastRealtimePageSizeChange = props.onPageSizeChange;
    return null;
  },
  RealtimeEventsPanelActions: () => null,
}));

describe('MonitoringCenterPage ?apiKeyId deep link', () => {
  let renderer: ReactTestRenderer | null = null;

  beforeEach(() => {
    mocks.search = '?apiKeyId=key_prod';
    mocks.apiKeyAliasesLoaded = true;
    mocks.apiKeyAliasesError = false;
    mocks.lastScopeFilters = undefined;
    mocks.lastScopeApiKeyHash = undefined;
    mocks.lastScopeApiKeyHashes = undefined;
    mocks.lastSuspendAnalytics = false;
    mocks.lastCombinedError = '';
    mocks.lastActiveDataTab = '';
    mocks.lastSelectedAccount = '';
    mocks.lastSelectedChannel = '';
    mocks.lastActiveDrilldownFilters = [];
    mocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash-old-rotated',
        alias: 'Prod',
        updatedAtMs: 100,
        apiKeyId: 'key_prod',
        maskedPreview: 'cpamp_sk_…old1',
        origin: 'workspace',
        lifecycle: 'rotated',
      },
      {
        apiKeyHash: 'hash-active-current',
        alias: 'Prod',
        updatedAtMs: 200,
        apiKeyId: 'key_prod',
        maskedPreview: 'cpamp_sk_…new4',
        origin: 'workspace',
        lifecycle: 'active',
      },
    ];
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = null;
    }
  });

  it('selects the matching active apiKeyHash for ?apiKeyId=<canonicalId> and opens realtime view', async () => {
    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });

    expect(mocks.lastScopeApiKeyHash).toBe('hash-active-current');
    expect(mocks.lastScopeApiKeyHashes).toEqual(['hash-old-rotated', 'hash-active-current']);
    expect(mocks.lastSuspendAnalytics).toBe(false);
    expect(mocks.lastActiveDataTab).toBe('realtime');
  });

  it('preserves an explicit ?tab= after async ?apiKeyId alias resolution', async () => {
    mocks.search = '?apiKeyId=key_prod&tab=accounts';
    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });

    expect(mocks.lastScopeApiKeyHash).toBe('hash-active-current');
    expect(mocks.lastActiveDataTab).toBe('accounts');
  });

  it('falls back to the latest superseded apiKeyHash when all hashes for ?apiKeyId are revoked', async () => {
    mocks.search = '?apiKeyId=key_revoked';
    mocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash-revoked-older',
        alias: 'Legacy',
        updatedAtMs: 100,
        apiKeyId: 'key_revoked',
        maskedPreview: 'cpamp_sk_…1111',
        origin: 'workspace',
        lifecycle: 'superseded',
      },
      {
        apiKeyHash: 'hash-revoked-latest',
        alias: 'Legacy',
        updatedAtMs: 300,
        apiKeyId: 'key_revoked',
        maskedPreview: 'cpamp_sk_…2222',
        origin: 'workspace',
        lifecycle: 'superseded',
      },
    ];

    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });

    expect(mocks.lastScopeApiKeyHash).toBe('hash-revoked-latest');
    expect(mocks.lastActiveDataTab).toBe('realtime');
  });

  it('fails closed and suspends analytics when ?apiKeyId alias resolution fails', async () => {
    mocks.search = '?apiKeyId=key_prod';
    mocks.apiKeyAliases = [];
    mocks.apiKeyAliasesLoaded = false;
    mocks.apiKeyAliasesError = true;

    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });

    expect(mocks.lastSuspendAnalytics).toBe(true);
    expect(mocks.lastCombinedError).toContain('Failed to resolve Client API Key filter');
  });

  it('strips ?apiKeyId= from location search when clearFilters is invoked and avoids sentinel leakage', async () => {
    mocks.navigate.mockReset();
    mocks.navigate.mockImplementation((to: { search?: string } | string) => {
      if (typeof to === 'object' && to !== null) {
        mocks.search = to.search ?? '';
      }
    });
    mocks.search = '?apiKeyId=key_deleted_unknown';
    mocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash-active-current',
        alias: 'Prod',
        updatedAtMs: 200,
        apiKeyId: 'key_prod',
        maskedPreview: 'cpamp_sk_…new4',
        origin: 'workspace',
        lifecycle: 'active',
      },
    ];

    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });

    expect(mocks.lastClearFilters).toBeTypeOf('function');
    await act(async () => {
      mocks.lastClearFilters?.();
      await Promise.resolve();
    });

    expect(mocks.navigate).toHaveBeenCalledWith(
      expect.objectContaining({ pathname: '/monitoring', search: '' }),
      { replace: true }
    );
    expect(mocks.lastScopeApiKeyHash).toBe('all');
  });

  it('suspends unscoped initial render before appliedApiKeyId commits and preserves manual <Select> change across deferred router transition', async () => {
    mocks.unscopedActiveCalls = 0;
    let commitDeferredNavigation: (() => void) | null = null;
    mocks.navigate.mockReset();
    mocks.navigate.mockImplementation((to: { search?: string } | string) => {
      commitDeferredNavigation = () => {
        if (typeof to === 'object' && to !== null) {
          mocks.search = to.search ?? '';
        }
      };
    });
    mocks.search = '?apiKeyId=key_prod';
    mocks.apiKeyAliasesLoaded = true;
    mocks.apiKeyAliasesError = false;
    mocks.apiKeyAliases = [
      {
        apiKeyHash: 'hash-prod',
        alias: 'Prod',
        updatedAtMs: 200,
        apiKeyId: 'key_prod',
        maskedPreview: 'cpamp_sk_…new4',
        origin: 'workspace',
        lifecycle: 'active',
      },
      {
        apiKeyHash: 'hash-staging',
        alias: 'Staging',
        updatedAtMs: 150,
        apiKeyId: 'key_staging',
        maskedPreview: 'cpamp_sk_…stg9',
        origin: 'workspace',
        lifecycle: 'active',
      },
    ];

    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });
    // Zero unscoped active analytics calls before appliedApiKeyId committed!
    expect(mocks.unscopedActiveCalls).toBe(0);
    expect(mocks.lastScopeApiKeyHash).toBe('hash-prod');

    // User manually selects 'hash-staging' BEFORE router transition commits location.search = ''!
    await act(async () => {
      mocks.lastApiKeyChange?.('hash-staging');
      await Promise.resolve();
    });
    expect(mocks.lastScopeApiKeyHash).toBe('hash-staging');
    expect(mocks.lastScopeApiKeyHashes).toBeUndefined();

    // Now router startTransition commits location.search = '' and re-renders: selection MUST remain 'hash-staging'!
    await act(async () => {
      commitDeferredNavigation?.();
      renderer?.update(<MonitoringCenterPage />);
      await Promise.resolve();
    });
    expect(mocks.lastScopeApiKeyHash).toBe('hash-staging');
    expect(mocks.lastScopeApiKeyHashes).toBeUndefined();
  });

  it('treats re-selecting active unmatched sentinel option in <Select> as a no-op without stripping ?apiKeyId=', async () => {
    mocks.navigate.mockReset();
    mocks.search = '?apiKeyId=key_unknown';
    mocks.apiKeyAliasesLoaded = true;
    mocks.apiKeyAliasesError = false;
    mocks.apiKeyAliases = [];

    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
      await Promise.resolve();
    });
    expect(mocks.lastScopeApiKeyHash).toBe('__no_matching_api_key_id__');

    await act(async () => {
      mocks.lastApiKeyChange?.('__no_matching_api_key_id__');
      await Promise.resolve();
    });
    expect(mocks.navigate).not.toHaveBeenCalled();
    expect(mocks.lastScopeApiKeyHash).toBe('__no_matching_api_key_id__');
    expect(mocks.lastScopeApiKeyHashes).toEqual(['__no_matching_api_key_id__']);
  });

  describe('UI state persistence and deep-link overwrite protection', () => {
    const originalWindow = (globalThis as { window?: unknown }).window;
    let store: Map<string, string>;

    beforeEach(() => {
      store = new Map<string, string>();
      (globalThis as { window?: unknown }).window = {
        localStorage: {
          getItem: (key: string) => (store.has(key) ? (store.get(key) as string) : null),
          setItem: (key: string, value: string) => {
            store.set(key, value);
          },
          removeItem: (key: string) => {
            store.delete(key);
          },
          clear: () => {
            store.clear();
          },
        },
      };
    });

    afterEach(() => {
      if (originalWindow === undefined) {
        delete (globalThis as { window?: unknown }).window;
      } else {
        (globalThis as { window?: unknown }).window = originalWindow;
      }
    });

    it('does not overwrite saved monitoring.centerUiState when opened with deep-link params', async () => {
      const saved = {
        activeDataTab: 'accounts',
        timeRange: '30d',
        customStartInput: '',
        customEndInput: '',
        searchInput: 'saved-search',
        autoRefreshMs: 30000,
        selectedAccount: 'all',
        selectedProvider: 'anthropic',
        selectedModel: 'claude-3-7',
        selectedChannel: 'all',
        selectedApiKeyHash: 'hash-saved',
        selectedHeaderTraceId: 'all',
        selectedStatus: 'all',
        apiKeyPageSize: 12,
        realtimePageSize: 20,
      };
      store.set('monitoring.centerUiState', JSON.stringify(saved));

      mocks.search = '?model=gpt-4o&status=failed&apiKeyId=key_prod';
      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(mocks.lastActiveDataTab).toBe('realtime');
      expect(mocks.lastScopeApiKeyHash).toBe('hash-active-current');
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toEqual(saved);

      // Mutating a non-URL preference persists it without clobbering URL-overridden saved fields.
      await act(async () => {
        mocks.lastRealtimePageSizeChange?.(50);
        await Promise.resolve();
      });
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        activeDataTab: 'accounts',
        selectedModel: 'claude-3-7',
        selectedStatus: 'all',
        selectedApiKeyHash: 'hash-saved',
        realtimePageSize: 50,
      });
    });

    it.each(['?source=usage-analytics', '?from_ms=1777593600000&to_ms=1777680000000'])(
      'keeps implicit drilldown resets temporary and saves only user edits for %s',
      async (search) => {
        const key = 'monitoring.centerUiState';
        const saved = {
          activeDataTab: 'accounts',
          timeRange: 'this_week',
          searchInput: 'saved-search',
          selectedAccount: 'acct:team',
          selectedProvider: 'anthropic',
          selectedChannel: 'saved-channel',
          selectedModel: 'saved-model',
          selectedStatus: 'failed',
          selectedApiKeyHash: 'hash-saved',
          realtimePageSize: 20,
        };
        store.set(key, JSON.stringify(saved));
        mocks.search = search;
        await act(async () => {
          renderer = create(<MonitoringCenterPage />);
        });
        expect(mocks.lastActiveDataTab).toBe('realtime');
        expect(mocks.lastSelectedAccount).toBe('all');
        expect(mocks.lastSelectedChannel).toBe('all');
        expect(JSON.parse(store.get(key) ?? '{}')).toEqual(saved);

        await act(async () => {
          mocks.lastRealtimePageSizeChange?.(50);
        });
        expect(JSON.parse(store.get(key) ?? '{}')).toMatchObject({ ...saved, realtimePageSize: 50 });
        await act(async () => {
          mocks.lastModelChange?.('chosen-model');
        });
        const edited = { ...saved, realtimePageSize: 50, selectedModel: 'chosen-model' };
        expect(JSON.parse(store.get(key) ?? '{}')).toMatchObject(edited);

        mocks.search = '';
        await act(async () => {
          renderer?.update(<MonitoringCenterPage />);
        });
        expect(mocks.lastActiveDataTab).toBe('accounts');
        expect(mocks.lastSelectedAccount).toBe(saved.selectedAccount);
        expect(mocks.lastSelectedChannel).toBe(saved.selectedChannel);
        expect(JSON.parse(store.get(key) ?? '{}')).toMatchObject(edited);
      }
    );

    it('fails closed on analytics when ?apiKeyId alias resolution fails without deadlocking persistence', async () => {
      const saved = {
        activeDataTab: 'accounts',
        timeRange: '14d',
        customStartInput: '',
        customEndInput: '',
        searchInput: '',
        autoRefreshMs: 0,
        selectedAccount: 'all',
        selectedProvider: 'all',
        selectedModel: 'all',
        selectedChannel: 'all',
        selectedApiKeyHash: 'hash-saved',
        selectedHeaderTraceId: 'all',
        selectedStatus: 'all',
        apiKeyPageSize: 12,
        realtimePageSize: 10,
      };
      store.set('monitoring.centerUiState', JSON.stringify(saved));

      mocks.search = '?apiKeyId=key_prod';
      mocks.apiKeyAliases = [];
      mocks.apiKeyAliasesLoaded = false;
      mocks.apiKeyAliasesError = true;

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(mocks.lastSuspendAnalytics).toBe(true);
      expect(mocks.lastCombinedError).toContain('Failed to resolve Client API Key filter');
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toEqual(saved);

      await act(async () => {
        mocks.lastTimeRangeChange?.('this_week');
        await Promise.resolve();
      });
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        timeRange: 'this_week',
        activeDataTab: 'accounts',
        selectedApiKeyHash: 'hash-saved',
      });
    });

    it('restores and persists account overview tablePageSize', async () => {
      store.set(
        'monitoring.accountOverviewUiState',
        JSON.stringify({
          mode: 'table',
          accountDisplayMode: 'masked',
          sort: { key: 'lastSeenAt', direction: 'desc' },
          tablePageSize: 50,
          cardPagination: { page: 1, pageSize: 12 },
        })
      );
      mocks.search = '';
      store.set(
        'monitoring.centerUiState',
        JSON.stringify({
          activeDataTab: 'accounts',
        })
      );

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(mocks.lastAccountPageSize).toBe(50);

      await act(async () => {
        mocks.lastAccountPageSizeChange?.(100);
        await Promise.resolve();
      });

      expect(JSON.parse(store.get('monitoring.accountOverviewUiState') ?? '{}')).toMatchObject({
        tablePageSize: 100,
      });
    });

    it('does not overwrite persisted selectedHeaderTraceId from ?header_trace_id deep link on unrelated mutations', async () => {
      const saved = {
        activeDataTab: 'accounts',
        timeRange: '24h',
        customStartInput: '',
        customEndInput: '',
        searchInput: '',
        autoRefreshMs: 0,
        selectedAccount: 'all',
        selectedProvider: 'all',
        selectedModel: 'all',
        selectedChannel: 'all',
        selectedApiKeyHash: 'all',
        selectedHeaderTraceId: 'all',
        selectedStatus: 'all',
        apiKeyPageSize: 12,
        realtimePageSize: 20,
      };
      store.set('monitoring.centerUiState', JSON.stringify(saved));
      mocks.search = '?header_trace_id=trace-deep-1';

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toEqual(saved);

      await act(async () => {
        mocks.lastCustomRangeApply?.({ startMs: Date.UTC(2026, 4, 1), endMs: Date.UTC(2026, 4, 2) });
        await Promise.resolve();
      });

      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        timeRange: 'custom',
        activeDataTab: 'accounts',
        selectedHeaderTraceId: 'all',
      });
    });
    it('applies ?tab, ?account, ?channel, ?auth_index, ?client_category, and ?fail_code deep links and allows clearing auth_index', async () => {
      const saved = {
        activeDataTab: 'realtime',
        timeRange: '24h',
        customStartInput: '',
        customEndInput: '',
        searchInput: '',
        autoRefreshMs: 0,
        selectedAccount: 'all',
        selectedProvider: 'all',
        selectedModel: 'all',
        selectedChannel: 'all',
        selectedApiKeyHash: 'all',
        selectedHeaderTraceId: 'all',
        selectedStatus: 'all',
        apiKeyPageSize: 12,
        realtimePageSize: 20,
      };
      store.set('monitoring.centerUiState', JSON.stringify(saved));
      mocks.search =
        '?tab=accounts&account=acct%3Ateam&channel=openai-main&auth_index=auth-idx-42&client_category=claude_code&fail_code=429';

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(mocks.lastActiveDataTab).toBe('accounts');
      expect(mocks.lastSelectedAccount).toBe('acct:team');
      expect(mocks.lastSelectedChannel).toBe('openai-main');
      expect(mocks.lastScopeFilters).toMatchObject({
        account: 'acct:team',
        channel: 'openai-main',
        authIndex: 'auth-idx-42',
        clientCategory: 'claude_code',
        failCode: '429',
      });
      expect(mocks.lastActiveDrilldownFilters.map((chip) => `${chip.key}:${chip.value}`)).toEqual([
        'auth_index:auth-idx-42',
        'client_category:claude_code',
        'fail_code:429',
      ]);

      // Individual auth_index chip clear works without leaving one-shot stuck state
      mocks.navigate.mockReset();
      mocks.navigate.mockImplementation((to: { search?: string } | string) => {
        if (typeof to === 'object' && to !== null) {
          mocks.search = to.search ?? '';
        }
      });
      const authIndexChip = mocks.lastActiveDrilldownFilters.find(
        (chip) => chip.key === 'auth_index'
      );
      await act(async () => {
        authIndexChip?.onClear?.();
        await Promise.resolve();
      });
      expect(mocks.lastScopeFilters?.authIndex).toBeUndefined();
      expect(mocks.lastActiveDrilldownFilters.some((chip) => chip.key === 'auth_index')).toBe(false);
      expect(mocks.navigate).toHaveBeenCalledWith(
        expect.objectContaining({ pathname: '/monitoring' }),
        { replace: true }
      );
      expect(mocks.search).not.toContain('auth_index');

      // clearFilters clears all remaining deep-link scope filters as well
      await act(async () => {
        mocks.lastClearFilters?.();
        await Promise.resolve();
      });
      expect(mocks.lastScopeFilters?.account).toBe('all');
      expect(mocks.lastScopeFilters?.channel).toBe('all');
      expect(mocks.lastScopeFilters?.clientCategory).toBeUndefined();
      expect(mocks.lastScopeFilters?.failCode).toBeUndefined();
      expect(mocks.lastActiveDrilldownFilters).toEqual([]);
      const clearedParams = new URLSearchParams(mocks.search);
      expect(clearedParams.has('account')).toBe(false);
      expect(clearedParams.has('channel')).toBe(false);
      expect(clearedParams.has('client_category')).toBe(false);
      expect(clearedParams.has('fail_code')).toBe(false);
      expect(clearedParams.has('auth_index')).toBe(false);
      expect(clearedParams.get('tab')).toBe('accounts');
    });

    it('honors ?tab=apiKeys and HealthAlertsCard ?tab=realtime / ?tab=accounts links', async () => {
      store.set(
        'monitoring.centerUiState',
        JSON.stringify({ activeDataTab: 'accounts' })
      );
      mocks.search = '?tab=realtime';
      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });
      expect(mocks.lastActiveDataTab).toBe('realtime');

      act(() => renderer?.unmount());
      renderer = null;

      store.set(
        'monitoring.centerUiState',
        JSON.stringify({ activeDataTab: 'realtime' })
      );
      mocks.search = '?tab=apiKeys';
      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });
      expect(mocks.lastActiveDataTab).toBe('apiKeys');
    });
    it('routes ?provider=codex and ?provider=unknown deep links through monitoring query parser into analytics filters', () => {
      const base = getDefaultMonitoringCenterUiState();
      const codexState = buildMonitoringInitialStateFromQuery(
        '?from_ms=1700000000000&to_ms=1700003600000&provider=codex',
        base
      );
      expect(codexState.selectedProvider).toBe('codex');
      expect(codexState.activeDataTab).toBe('realtime');
      expect(
        buildAnalyticsFilters({ provider: codexState.selectedProvider }, new Map(), [])
      ).toEqual({
        providers: ['codex'],
      });

      const unknownState = buildMonitoringInitialStateFromQuery(
        '?from_ms=1700000000000&to_ms=1700003600000&provider=unknown',
        base
      );
      expect(unknownState.selectedProvider).toBe('unknown');
      expect(unknownState.activeDataTab).toBe('realtime');
      expect(
        buildAnalyticsFilters({ provider: unknownState.selectedProvider }, new Map(), [])
      ).toEqual({
        providers: ['unknown'],
      });
    });

    it('reads repeated api_key_hashes deep links, protects saved state, syncs URL updates, and clears cleanly', async () => {
      mocks.navigate.mockReset();
      mocks.navigate.mockImplementation((to: { search?: string } | string) => {
        if (typeof to === 'object' && to !== null) {
          mocks.search = to.search ?? '';
        }
      });
      const saved = {
        activeDataTab: 'accounts',
        timeRange: 'this_week',
        selectedAccount: 'all',
        selectedProvider: 'all',
        selectedModel: 'all',
        selectedChannel: 'all',
        selectedApiKeyHash: 'hash-saved',
        selectedApiKeyHashes: ['hash-saved', 'hash-saved-2'],
        selectedHeaderTraceId: 'all',
        selectedStatus: 'all',
        apiKeyPageSize: 12,
        realtimePageSize: 20,
      };
      store.set('monitoring.centerUiState', JSON.stringify(saved));
      mocks.search = '?api_key_hashes=hash-a&api_key_hashes=hash-b';

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });

      expect(mocks.lastActiveDataTab).toBe('realtime');
      expect(mocks.lastScopeApiKeyHash).toBe('hash-a');
      expect(mocks.lastScopeApiKeyHashes).toEqual(['hash-a', 'hash-b']);
      expect(mocks.lastSelectedApiKeyHashes).toEqual(['hash-a', 'hash-b']);
      expect(
        buildAnalyticsFilters(
          { apiKeyHash: mocks.lastScopeApiKeyHash, apiKeyHashes: mocks.lastScopeApiKeyHashes },
          new Map(),
          []
        )
      ).toEqual({ api_key_hashes: ['hash-a', 'hash-b'] });
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        selectedApiKeyHash: 'hash-saved',
        selectedApiKeyHashes: ['hash-saved', 'hash-saved-2'],
      });

      await act(async () => {
        mocks.lastRealtimePageSizeChange?.(50);
        await Promise.resolve();
      });
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        selectedApiKeyHash: 'hash-saved',
        selectedApiKeyHashes: ['hash-saved', 'hash-saved-2'],
        realtimePageSize: 50,
      });

      await act(async () => {
        mocks.lastApiKeyHashesChange?.(['HASH-C', 'hash-d', 'hash-c']);
        await Promise.resolve();
      });
      expect(new URLSearchParams(mocks.search).getAll('api_key_hashes')).toEqual([
        'hash-c',
        'hash-d',
      ]);
      expect(mocks.lastScopeApiKeyHash).toBe('hash-c');
      expect(mocks.lastScopeApiKeyHashes).toEqual(['hash-c', 'hash-d']);
      expect(JSON.parse(store.get('monitoring.centerUiState') ?? '{}')).toMatchObject({
        selectedApiKeyHash: 'hash-c',
        selectedApiKeyHashes: ['hash-c', 'hash-d'],
      });

      await act(async () => {
        mocks.lastClearFilters?.();
        await Promise.resolve();
      });
      expect(new URLSearchParams(mocks.search).has('api_key_hashes')).toBe(false);
      expect(mocks.lastScopeApiKeyHash).toBe('all');
      expect(mocks.lastScopeApiKeyHashes).toBeUndefined();
      const clearedStored = JSON.parse(store.get('monitoring.centerUiState') ?? '{}');
      expect(clearedStored.selectedApiKeyHash).toBe('all');
      expect(clearedStored.selectedApiKeyHashes).toBeUndefined();
    });

    it('replaces ?apiKeyId= with repeated api_key_hashes when the multi-select changes', async () => {
      mocks.navigate.mockReset();
      mocks.navigate.mockImplementation((to: { search?: string } | string) => {
        if (typeof to === 'object' && to !== null) {
          mocks.search = to.search ?? '';
        }
      });
      mocks.search = '?apiKeyId=key_prod&model=gpt-4o';

      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
        await Promise.resolve();
      });
      expect(mocks.lastSelectedApiKeyHashes).toEqual(['hash-old-rotated', 'hash-active-current']);

      await act(async () => {
        mocks.lastApiKeyHashesChange?.(['hash-active-current', 'hash-other']);
        await Promise.resolve();
      });
      const updatedParams = new URLSearchParams(mocks.search);
      expect(updatedParams.has('apiKeyId')).toBe(false);
      expect(updatedParams.get('model')).toBe('gpt-4o');
      expect(updatedParams.getAll('api_key_hashes')).toEqual([
        'hash-active-current',
        'hash-other',
      ]);
      expect(mocks.lastScopeApiKeyHashes).toEqual(['hash-active-current', 'hash-other']);
    });
  });
});
