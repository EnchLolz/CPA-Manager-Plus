import type { ReactNode } from 'react';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { MonitoringAnalyticsCoverage } from '@/services/api/usageService';
import { MonitoringCenterPage } from './MonitoringCenterPage';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  coverage: {
    scope: 'time_range',
    mode: 'mixed' as const,
    raw_complete: true,
    core_aggregate_used: true,
    raw_event_count: 10,
    raw_deleted_event_count: 0,
    min_deleted_timestamp_ms: 0,
    max_deleted_timestamp_ms: 0,
    fidelity_limitations: ['pricing_metrics_unavailable'],
    pricing_unavailable: true,
    pricing_degraded_reason: 'model_identity_mismatch',
    pricing_degraded_detail: 'core_models=[gpt-5.6-sol-tw] pricing_models=[gpt-5.6-sol]',
    pricing_affected_from_ms: Date.UTC(2026, 6, 2, 1, 0, 0),
    pricing_affected_to_ms: Date.UTC(2026, 6, 2, 2, 0, 0),
    pricing_affected_models: ['gpt-5.6-sol', 'gpt-5.6-sol-tw'],
  } as MonitoringAnalyticsCoverage,
}));

vi.mock('react-router-dom', () => ({
  Link: ({ children, to }: { children?: ReactNode; to?: string }) => (
    <a href={typeof to === 'string' ? to : ''}>{children}</a>
  ),
  useLocation: () => ({ pathname: '/monitoring', search: '', hash: '', state: null, key: 'test' }),
  useNavigate: () => vi.fn(),
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({
      apiBase: '/console/api/v2/cpamp',
      managementKey: 'manager-key-a',
      connectionStatus: 'connected',
    }),
  useConfigStore: (selector: (state: Record<string, unknown>) => unknown) =>
    selector({ config: {} }),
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

vi.mock('@/stores/useAccountCredentialMutationRevisionStore', () => ({
  useAccountCredentialMutationRevisionStore: (
    selector: (state: Record<string, unknown>) => unknown
  ) => selector({ events: [] }),
}));

vi.mock('@/features/monitoring/hooks/useHeaderSnapshotsLoader', () => ({
  useHeaderSnapshotsLoader: () => vi.fn(async () => undefined),
}));

vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn(),
}));

vi.mock('@/hooks/useInterval', () => ({
  useInterval: vi.fn(),
}));

vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: false,
    available: true,
    serviceBase: 'http://manager.local:8318',
    modelPricesAvailable: true,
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

vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/entities/monitoring')>();
  return {
    ...actual,
    useUsageData: () => ({
      loading: false,
      error: '',
      modelPrices: {
        'gpt-5': { prompt: 10, completion: 20, cache: 1 },
      },
      apiKeyAliases: [],
      apiKeyAliasesLoaded: true,
      apiKeyAliasesError: false,
      loadApiKeyAliases: vi.fn(async () => undefined),
      exportUsage: vi.fn(),
      importUsage: vi.fn(),
      cancelUsageImport: vi.fn(),
    }),
  };
});

vi.mock('@/features/monitoring/hooks/useMonitoringData', () => {
  const accountRows = [
    {
      id: 'account-older',
      account: 'older@example.com',
      displayAccount: 'older@example.com',
      accountMasked: 'old***@example.com',
      authLabels: ['alpha'],
      authIndices: ['1'],
      channels: ['default'],
      totalCalls: 5,
      successCalls: 5,
      failureCalls: 0,
      successRate: 1,
      inputTokens: 100,
      outputTokens: 50,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      totalTokens: 150,
      totalCost: 0,
      averageLatencyMs: 120,
      lastSeenAt: 1_780_000_000_000,
      recentPattern: [true],
      models: [
        {
          model: 'gpt-5',
          totalCalls: 5,
          successCalls: 5,
          failureCalls: 0,
          successRate: 1,
          inputTokens: 100,
          outputTokens: 50,
          cachedTokens: 0,
          cacheReadTokens: 0,
          cacheCreationTokens: 0,
          totalTokens: 150,
          totalCost: 0,
          lastSeenAt: 1_780_000_000_000,
        },
      ],
    },
  ];
  const apiKeyRows = [
    {
      id: 'hash-1',
      apiKeyHash: 'hash-1',
      apiKeyLabel: 'Team Key',
      apiKeyMasked: 'sk-...1',
      isUnknown: false,
      authLabels: ['alpha'],
      sourceLabels: ['alpha'],
      channels: ['default'],
      totalCalls: 5,
      successCalls: 5,
      failureCalls: 0,
      successRate: 1,
      inputTokens: 100,
      outputTokens: 50,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      totalTokens: 150,
      totalCost: 0,
      averageLatencyMs: 120,
      lastSeenAt: 1_780_000_000_000,
      models: accountRows[0].models,
    },
  ];
  const filteredRows = [
    {
      id: 'evt-1',
      timestampMs: 1_780_000_000_000,
      timestampLabel: '12:00:00',
      model: 'gpt-5',
      requestedModel: 'gpt-5',
      resolvedModel: 'gpt-5',
      provider: 'openai',
      channel: 'default',
      channelHost: 'api.openai.com',
      source: 'alpha',
      sourceMasked: 'alpha',
      account: 'older@example.com',
      accountMasked: 'old***@example.com',
      apiKeyHash: 'hash-1',
      apiKeyLabel: 'Team Key',
      apiKeyMasked: 'sk-...1',
      authIndex: '1',
      failed: false,
      inputTokens: 100,
      outputTokens: 50,
      reasoningTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      totalTokens: 150,
      totalCost: 0.42,
      latencyMs: 120,
      ttftMs: 50,
      headerTraceId: '',
      serviceTier: '',
      executorType: 'openai',
      statusCode: 200,
    },
  ];
  return {
    buildRealtimeMonitorRows: () => [],
    getRangeBounds: () => ({ startMs: 0, endMs: Date.now() }),
    useMonitoringData: () => ({
      loading: false,
      error: '',
      coverage: mocks.coverage,
      authFiles: [],
      channels: [],
      summary: {
        totalCalls: 5,
        successCalls: 5,
        failureCalls: 0,
        successRate: 1,
        inputTokens: 100,
        outputTokens: 50,
        reasoningTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        totalTokens: 150,
        totalCost: 0,
        averageLatencyMs: 120,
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
        configuredModels: 1,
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
      accountRows,
      apiKeyRows,
      filterOptions: {
        accountRows,
        apiKeyRows,
        providers: ['openai'],
        models: ['gpt-5'],
        channels: ['default'],
        headerTraceIds: [],
      },
      filteredRows,
      eventsHasMore: false,
      eventsLoadingMore: false,
      eventsRetentionLimited: false,
      eventsTotalCount: 1,
      eventsLoadedCount: 1,
      lastRefreshedAt: new Date(1_780_000_000_000),
      isTransitioningScope: false,
      hasPresentationSnapshot: true,
      refreshMeta: vi.fn(async () => undefined),
      loadMoreEvents: vi.fn(),
    }),
  };
});

const getText = (node: ReactTestInstance): string =>
  node.children
    .map((child) => {
      if (typeof child === 'string' || typeof child === 'number') return String(child);
      return getText(child);
    })
    .join('');

let renderer: ReactTestRenderer | null = null;

afterEach(async () => {
  if (renderer) {
    const active = renderer;
    renderer = null;
    await act(async () => {
      active.unmount();
    });
  }
});

describe('MonitoringCenterPage pricing coverage degradation', () => {
  it('replaces $0.00 KPI and table costs with unavailable markers across all tabs', async () => {
    await act(async () => {
      renderer = create(<MonitoringCenterPage />);
    });
    if (!renderer) throw new Error('renderer not created');

    const accountsText = getText(renderer.root);
    expect(accountsText).toContain('monitoring.pricing_degraded_title');
    expect(accountsText).toContain('usage_analytics.pricing_unavailable_short');
    expect(accountsText).toContain('—');
    expect(accountsText).not.toContain('$0.00');
    expect(accountsText).not.toContain('monitoring.estimated_cost_missing');

    const sortHeaders = renderer.root
      .findAllByType('th')
      .filter((th) => Boolean(th.props['aria-sort']));
    expect(
      sortHeaders.some((th) => getText(th).includes('monitoring.account_overview_col_cost'))
    ).toBe(false);

    const apiKeyTab = renderer.root
      .findAllByType('button')
      .find((button) => button.props.role === 'tab' && button.props.id?.endsWith('-apiKeys'));
    if (!apiKeyTab) throw new Error('API key tab button not found');
    await act(async () => {
      apiKeyTab.props.onClick();
    });
    const apiKeyText = getText(renderer.root);
    expect(apiKeyText).toContain('Team Key');
    expect(apiKeyText).toContain('—');
    expect(apiKeyText).not.toContain('$0.00');

    const realtimeTab = renderer.root
      .findAllByType('button')
      .find((button) => button.props.role === 'tab' && button.props.id?.endsWith('-realtime'));
    if (!realtimeTab) throw new Error('Realtime tab button not found');
    await act(async () => {
      realtimeTab.props.onClick();
    });
    const realtimeText = getText(renderer.root);
    expect(realtimeText).toContain('—');
    expect(realtimeText).not.toContain('$0.420');
    expect(realtimeText).not.toContain('$0.00');
  });

  it('renders permanent incomplete-day warning on healthy pricing responses without deletions', async () => {
    const originalCoverage = mocks.coverage;
    mocks.coverage = {
      scope: 'time_range',
      mode: 'raw',
      raw_complete: false,
      core_aggregate_used: false,
      raw_event_count: 10,
      raw_deleted_event_count: 0,
      min_deleted_timestamp_ms: 0,
      max_deleted_timestamp_ms: 0,
      fidelity_limitations: [],
      incomplete: true,
      incomplete_days: [{ day: '2026-04-02', reason: 'upgrade_partial' }],
    };
    try {
      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
      });
      if (!renderer) throw new Error('renderer not created');

      const text = getText(renderer.root);
      expect(text).toContain('monitoring.coverage_incomplete_title');
      expect(text).toContain('monitoring.coverage_incomplete_lower_bound');
      expect(text).not.toContain('monitoring.pricing_degraded_title');
      expect(text).not.toContain('monitoring.coverage_warning_title');
    } finally {
      mocks.coverage = originalCoverage;
    }
  });

  it('uses an isolated monitoring coverage warning dismissal storage key', async () => {
    const originalWindow = (globalThis as { window?: unknown }).window;
    const store = new Map<string, string>();
    store.set('usage.coverage_warning_dismissed', 'true');
    (globalThis as { window?: unknown }).window = {
      localStorage: {
        getItem: (key: string) => (store.has(key) ? (store.get(key) as string) : null),
        setItem: (key: string, value: string) => {
          store.set(key, value);
        },
        removeItem: (key: string) => {
          store.delete(key);
        },
      },
    };

    const originalCoverage = mocks.coverage;
    mocks.coverage = {
      scope: 'time_range',
      mode: 'mixed',
      raw_complete: false,
      core_aggregate_used: true,
      raw_event_count: 10,
      raw_deleted_event_count: 5,
      min_deleted_timestamp_ms: Date.UTC(2026, 6, 1, 0, 0, 0),
      max_deleted_timestamp_ms: Date.UTC(2026, 6, 1, 1, 0, 0),
      fidelity_limitations: [],
    };
    try {
      await act(async () => {
        renderer = create(<MonitoringCenterPage />);
      });
      if (!renderer) throw new Error('renderer not created');

      // Usage Analytics dismissal must NOT hide Monitoring Center's warning.
      expect(getText(renderer.root)).toContain('monitoring.coverage_warning_title');

      const dismissButton = renderer.root
        .findAllByType('button')
        .find((button) => getText(button).includes('monitoring.coverage_warning_dismiss'));
      expect(dismissButton).toBeDefined();
      await act(async () => {
        dismissButton!.props.onClick();
      });

      expect(store.get('monitoring.coverage_warning_dismissed')).toBe('true');
      expect(getText(renderer.root)).not.toContain('monitoring.coverage_warning_title');
    } finally {
      mocks.coverage = originalCoverage;
      if (originalWindow === undefined) {
        delete (globalThis as { window?: unknown }).window;
      } else {
        (globalThis as { window?: unknown }).window = originalWindow;
      }
    }
  });
});
