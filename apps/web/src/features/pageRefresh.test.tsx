import { useState, type ReactNode, type ReactElement } from 'react';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as PluginStoreModule from './plugins/PluginStorePage';
import { LogsPage } from './logs/LogsPage';
import { PluginsPage } from './plugins/PluginsPage';
import { PluginResourcePage } from './plugins/PluginResourcePage';
import { SystemPage } from './system/SystemPage';
import { DashboardPage } from './dashboard/DashboardPage';
import { AccountActionCandidatesPage } from './monitoring/AccountActionCandidatesPage';
import { DatabaseStatusCard } from './system/components/DatabaseStatusCard';
import { VersionCard } from './dashboard/components/VersionCard';
import { UsageMetricsCard } from './dashboard/components/UsageMetricsCard';
import { TrafficOverviewCard } from './dashboard/components/TrafficOverviewCard';
import { HealthAlertsCard } from './dashboard/components/HealthAlertsCard';
import { AccountProcessingPolicySection } from './config/components/AccountProcessingPolicySection';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import { DropdownMenu } from '@/components/ui/DropdownMenu';
import { usePluginCatalogStore } from '@/stores';
import type { PluginListResponse, PluginStoreResponse } from '@/types';
import { normalizePluginList, normalizePluginStoreList } from '@/services/api/plugins';

const mocks = vi.hoisted(() => ({
  auth: {
    apiBase: 'https://a.test',
    managementKey: 'a',
    connectionStatus: 'connected',
    supportsPlugin: true,
    sessionMode: undefined as string | undefined,
  },
  managerBase: 'https://manager.test',
  params: new URLSearchParams(),
  t: (key: string, options?: { returnObjects?: boolean }) => options?.returnObjects ? [] : key,
  headerRefresh: undefined as undefined | (() => Promise<unknown>),
  plugins: vi.fn(),
  pluginStore: vi.fn(),
  updatePlugin: vi.fn(),
  installPlugin: vi.fn(),
  deletePlugin: vi.fn(),
  logs: vi.fn(),
  errorLogs: vi.fn(),
  status: vi.fn(),
  managerConfig: vi.fn(),
  aliases: vi.fn(),
  meta: vi.fn(),
  candidates: vi.fn(),
  ignoreCandidate: vi.fn(),
  deleteCandidate: vi.fn(),
  usageSummary: { loading: false, summary: null as object | null, error: '' },
  clearLogs: vi.fn(),
  confirmation: vi.fn(),
  keys: vi.fn(),
  files: vi.fn(),
  providers: vi.fn(),
  noop: vi.fn(),
  fetchModels: vi.fn(),
  fetchConfig: vi.fn(),
  models: {
    models: [{ name: 'gpt-retained' }], loading: false, error: null as string | null,
    cache: { data: [{ name: 'gpt-retained' }], timestamp: 1, apiBase: 'https://a.test', apiKey: 'key' },
  },
  config: { loggingToFile: true, requestLog: true, apiKeys: ['key'] },
  scrollNode: { scrollTop: 10, scrollHeight: 1000, clientHeight: 100 },
  requestScroll: vi.fn(),
  policy: vi.fn(), updatePolicy: vi.fn(),
  getPluginConfig: vi.fn(),
  patchPluginConfig: vi.fn(),
}));
vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({ t: mocks.t, i18n: { language: 'en' } }),
}));
vi.mock('react-router-dom', () => ({
  Link: ({ children }: { children: ReactNode }) => <a>{children}</a>,
  useNavigate: () => mocks.noop,
  useSearchParams: () => [mocks.params, mocks.noop],
  useParams: () => ({ pluginId: 'retained-plugin', menuIndex: '0' }),
}));
vi.mock('@/stores/useAuthStore', () => ({
  useAuthStore: Object.assign(
    (selector?: (s: typeof mocks.auth) => unknown) =>
      selector ? selector(mocks.auth) : mocks.auth,
    {
      getState: () => mocks.auth,
      subscribe: () => () => undefined,
      setState: () => undefined,
    }
  ),
}));
vi.mock('@/stores', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/stores')>();
  const useAuthStore = Object.assign(
    (selector?: (s: typeof mocks.auth) => unknown) =>
      selector ? selector(mocks.auth) : mocks.auth,
    {
      getState: () => mocks.auth,
      subscribe: () => () => undefined,
      setState: () => undefined,
    }
  );
  return {
    ...actual,
    useAuthStore,
    useThemeStore: (selector: (s: object) => unknown) => selector({ resolvedTheme: 'light' }),
    useConfigStore: (selector: (s: object) => unknown) =>
      selector({ config: mocks.config, fetchConfig: mocks.fetchConfig, clearCache: mocks.noop }),
    useNotificationStore: (selector?: (s: object) => unknown) => {
      const state = { showNotification: mocks.noop, showConfirmation: mocks.confirmation };
      return selector ? selector(state) : state;
    },
    useModelsStore: (selector: (s: object) => unknown) =>
      selector({ ...mocks.models, fetchModels: mocks.fetchModels }),
  };
});
vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: (refresh: () => Promise<unknown>) => {
    mocks.headerRefresh = refresh;
  },
}));
vi.mock('@/hooks/useLocalStorage', () => ({
  useLocalStorage: (_key: string, initial: unknown) => useState(initial),
}));
vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    checking: false,
    panelHostConfirmed: true,
    panelHostMode: 'manager_embedded',
    panelBase: mocks.auth.apiBase,
    managerServiceAvailable: true,
    managerServiceBase: mocks.managerBase,
    requestMonitoringAvailable: true,
  }),
}));
vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: false,
    available: true,
    serviceBase: mocks.managerBase,
  }),
}));
vi.mock('@/services/api/plugins', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/plugins')>();
  return {
    ...actual,
    pluginsApi: {
      ...actual.pluginsApi,
      list: mocks.plugins,
      updateEnabled: mocks.updatePlugin,
      deletePlugin: mocks.deletePlugin,
      getConfig: mocks.getPluginConfig,
      patchConfig: mocks.patchPluginConfig,
      getExtensionManifest: vi.fn(async () => ({ status: 'absent' as const })),
    },
  };
});
vi.mock('@/services/api', () => ({
  pluginsApi: {
    list: mocks.plugins,
    updateEnabled: mocks.updatePlugin,
    deletePlugin: mocks.deletePlugin,
    getConfig: mocks.getPluginConfig,
    patchConfig: mocks.patchPluginConfig,
    getExtensionManifest: vi.fn(async () => ({ status: 'absent' })),
  },
  pluginStoreApi: { list: mocks.pluginStore, install: mocks.installPlugin },
  apiKeysApi: { list: mocks.keys },
  authFilesApi: { list: mocks.files },
  providersApi: {
    getGeminiKeys: mocks.providers,
    getCodexConfigs: mocks.providers,
    getXAIConfigs: mocks.providers,
    getClaudeConfigs: mocks.providers,
    getOpenAIProviders: mocks.providers,
  },
}));
vi.mock('@/services/api/apiKeys', () => ({ apiKeysApi: { list: mocks.keys } }));
vi.mock('@/services/api/logs', () => ({
  logsApi: { fetchLogs: mocks.logs, fetchErrorLogs: mocks.errorLogs, clearLogs: mocks.clearLogs },
}));
vi.mock('@/services/api/usageService', () => ({
  usageServiceApi: {
    getStatus: mocks.status,
    listAccountActionCandidates: mocks.candidates,
    ignoreAccountActionCandidate: mocks.ignoreCandidate,
    deleteAccountActionCandidateAuthFile: mocks.deleteCandidate,
    getManagerConfig: mocks.managerConfig,
    getApiKeyAliases: mocks.aliases,
    getAccountProcessingPolicy: mocks.policy, updateAccountProcessingPolicy: mocks.updatePolicy,
  },
  getUsageServiceErrorCode: (err: { status?: number }) => (err?.status === 401 ? 'invalid_admin_key' : undefined),
}));
vi.mock('@/entities/monitoring', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/entities/monitoring')>();
  return {
    ...actual,
    loadMonitoringMetaPayload: mocks.meta,
  };
});
vi.mock('./dashboard/hooks/useDashboardUsageSummary', () => ({
  useDashboardUsageSummary: () => ({
    enabled: true,
    ...mocks.usageSummary,
    recentFailures: [],
    topModels: [],
    modelCostRank: [],
    trafficTimeline: [],
    hourlyActivity: [],
    tokenMix: [],
    channelHealth: [],
    failureSources: [],
    serviceBase: mocks.managerBase,
    refresh: mocks.noop,
  }),
}));
vi.mock('./system/ManagerUpdates', () => ({ useManagerUpdates: () => ({ available: false }) }));
vi.mock('./system/components/DatabaseStatusCard', () => ({
  DatabaseStatusCard: ({ status, error }: { status: unknown; error: string }) => (
    <section>
      {JSON.stringify(status)}
      {error}
    </section>
  ),
}));
vi.mock('./dashboard/components/VersionCard', () => ({
  VersionCard: ({
    collectorStatus,
    errorLogCount,
    collectorError,
    errorLogsError,
  }: {
    collectorStatus: unknown;
    errorLogCount: number;
    collectorError: string;
    errorLogsError: string;
  }) => (
    <section>
      {JSON.stringify(collectorStatus)}
      {errorLogCount}
      {collectorError}
      {errorLogsError}
    </section>
  ),
}));
vi.mock('./dashboard/components/UsageMetricsCard', () => ({ UsageMetricsCard: () => null }));
vi.mock('./dashboard/components/HealthAlertsCard', () => ({ HealthAlertsCard: () => null }));
vi.mock('./dashboard/components/TrafficOverviewCard', () => ({ TrafficOverviewCard: () => null }));
vi.mock('./plugins/PluginStorePage', () => ({ PluginStorePage: () => null }));
vi.mock('./plugins/pluginHostStyle', () => ({ createPluginHostStyleBridge: () => null }));
vi.mock('./logs/hooks/useLogScroller', () => ({
  isNearBottom: (node: typeof mocks.scrollNode) =>
    !node || node.scrollHeight - node.scrollTop - node.clientHeight < 24,
  useLogScroller: () => ({
    logViewerRef: {
      get current() {
        return mocks.scrollNode;
      },
      set current(_value: typeof mocks.scrollNode | null) {
        // react-test-renderer attaches null without createNodeMock; preserve mocks.scrollNode.
      },
    },
    canLoadMore: false,
    handleLogScroll: mocks.noop,
    requestScrollToBottom: mocks.requestScroll,
    scrollToBottom: mocks.noop,
  }),
}));
vi.mock('@/components/ui/Modal', () => ({ Modal: () => null }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
};
const text = (node: ReactTestInstance): string =>
  node.children.map((c) => (typeof c === 'string' ? c : text(c))).join('');
let renderer: ReactTestRenderer;
const mount = async (element: ReactElement) => {
  await act(async () => {
    renderer = create(element);
  });
};
const refresh = () => mocks.headerRefresh!();
beforeEach(() => {
  usePluginCatalogStore.getState().reset();
  vi.stubGlobal('window', {
    setInterval,
    clearInterval,
    dispatchEvent: mocks.noop,
    setTimeout: mocks.noop,
    addEventListener: mocks.noop,
    removeEventListener: mocks.noop,
    location: { search: '', origin: 'https://a.test' },
  });
  mocks.auth.managementKey = 'a';
  mocks.auth.apiBase = 'https://a.test';
  mocks.usageSummary = { loading: false, summary: null, error: '' };
  mocks.auth.connectionStatus = 'connected';
  mocks.auth.supportsPlugin = true;
  mocks.managerBase = 'https://manager.test';
  mocks.params = new URLSearchParams();
  mocks.models.loading = false;
  mocks.models.error = null;
  // Notification and navigation sinks are shared: reset them per test so a
  // notification from an earlier case cannot be read as this one's feedback.
  mocks.noop.mockClear();
  mocks.requestScroll.mockClear();
  mocks.fetchModels.mockResolvedValue(mocks.models.models);
  mocks.fetchConfig.mockResolvedValue({});
  mocks.plugins.mockReset();
  mocks.pluginStore.mockReset();
  mocks.installPlugin.mockReset().mockResolvedValue({ restartRequired: false });
  mocks.deletePlugin.mockReset();
  mocks.updatePlugin.mockReset();
  mocks.updatePlugin.mockResolvedValue(undefined);
  mocks.logs.mockReset();
  mocks.errorLogs.mockReset();
  mocks.status.mockReset();
  mocks.managerConfig.mockReset().mockResolvedValue({
    config: { cpaConnection: { cpaBaseUrl: 'https://cpa.last-good' } },
  });
  mocks.aliases.mockReset().mockResolvedValue({ items: [] });
  mocks.meta.mockReset().mockResolvedValue({
    authFiles: [],
    authFilesLoaded: true,
    channels: [],
    channelsLoaded: true,
    error: '',
  });
  mocks.candidates.mockReset();
  mocks.confirmation.mockReset();
  mocks.clearLogs.mockReset();
  mocks.clearLogs.mockResolvedValue(undefined);
  mocks.deleteCandidate.mockReset().mockResolvedValue({});
  mocks.ignoreCandidate.mockReset();
  mocks.keys.mockResolvedValue(['key']);
  mocks.files.mockResolvedValue({ files: [] });
  mocks.providers.mockResolvedValue([{}]);
  mocks.status.mockResolvedValue({ collector: { enabled: true }, marker: 'last-good' });
  mocks.errorLogs.mockResolvedValue({ files: [{ name: 'error-retained.log' }] });
});
afterEach(() => {
  act(() => renderer?.unmount());
  vi.unstubAllGlobals();
});

const pluginData: PluginListResponse = {
  pluginsEnabled: true,
  pluginsDir: 'plugins',
  plugins: [
    {
      id: 'retained-plugin',
      path: 'plugins/retained.so',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: false,
      logo: '',
      configFields: [],
      metadata: { name: 'Retained Plugin', version: '1.0', author: 'test', configFields: [], githubRepository: 'https://github.com/router-for-me/retained-plugin', logo: '' },
      menus: [{ menu: 'Resource', path: '/v0/resource/plugins/retained-plugin/page', description: '' }],
    },
  ],
};

const storeData: PluginStoreResponse = {
  pluginsEnabled: true,
  pluginsDir: 'plugins',
  sources: [],
  sourceErrors: [],
  plugins: [
    {
      storeId: 'official:retained-plugin',
      sourceId: 'official',
      sourceName: 'official',
      sourceUrl: '',
      id: 'retained-plugin',
      name: 'Retained Store Plugin',
      description: '',
      author: 'test',
      version: '2.0',
      repository: 'https://github.com/router-for-me/retained-plugin',
      installType: 'local',
      authRequired: false,
      authConfigured: true,
      platforms: [],
      logo: '',
      homepage: '',
      license: '',
      tags: [],
      installed: false,
      installedVersion: '',
      path: '',
      configured: false,
      registered: false,
      enabled: false,
      effectiveEnabled: false,
      updateAvailable: false,
    },
  ],
};

const emptyPluginData: PluginListResponse = {
  pluginsEnabled: true,
  pluginsDir: 'plugins',
  plugins: [],
};

const matchedInstalledStoreData: PluginStoreResponse = {
  ...storeData,
  sources: [{ id: 'official', name: 'official', url: '' }],
  plugins: [
    {
      ...storeData.plugins[0],
      installed: true,
      installedVersion: '1.0',
      installedSourceId: 'official',
      installSourceStatus: 'matched',
      path: 'plugins/retained.so',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
    },
  ],
};

const installOptions = () =>
  renderer.root.find(
    (node) => typeof node.type === 'function' && node.type.name === 'PluginInstallOptionsModal'
  );
const reinstallConfirmModal = () =>
  renderer.root.find(
    (node) => typeof node.type === 'function' && node.type.name === 'PluginReinstallConfirmModal'
  );
const clickButton = (label: string) =>
  renderer.root
    .findAllByType('button')
    .find((node) => text(node) === label)!
    .props.onClick();

describe('page refresh interactions', () => {
  it.each([
    { kind: 'logs', scope: 'apiBase' },
    { kind: 'logs', scope: 'managementKey' },
    { kind: 'candidates', scope: 'apiBase' },
    { kind: 'candidates', scope: 'managementKey' },
    { kind: 'candidates', scope: 'managerBase' },
  ] as const)(
    'invalidates a global destructive $kind confirmation across A to B to A ($scope)',
    async ({ kind, scope }) => {
      mocks.logs.mockResolvedValue({ lines: ['retained log'] });
      mocks.candidates.mockResolvedValue({ items: [{ id: 1, status: 'pending', accountSnapshot: 'account', actionType: 'delete' }], pendingCount: 1 });
      const element = () => kind === 'logs' ? <LogsPage /> : <AccountActionCandidatesPage />;
      const open = () => clickButton(kind === 'logs' ? 'logs.clear_button' : 'account_actions.delete_auth_file');
      const mutation = kind === 'logs' ? mocks.clearLogs : mocks.deleteCandidate;
      await mount(element());
      act(() => { open(); });
      const staleConfirm = mocks.confirmation.mock.lastCall![0].onConfirm;
      const original = scope === 'managerBase' ? mocks.managerBase : mocks.auth[scope];
      for (const value of ['https://other.test', original]) {
        if (scope === 'managerBase') mocks.managerBase = value;
        else mocks.auth[scope] = value;
        await act(async () => { renderer.update(element()); });
        await act(async () => { await staleConfirm(); });
        expect(mutation).not.toHaveBeenCalled();
      }
      act(() => { open(); });
      await act(async () => { await mocks.confirmation.mock.lastCall![0].onConfirm(); });
      expect(mutation).toHaveBeenCalledOnce();
    }
  );

  it('preserves a successful empty candidate snapshot through refresh and failure', async () => {
    mocks.candidates.mockResolvedValue({ items: [], pendingCount: 0 });
    await mount(<AccountActionCandidatesPage />);
    expect(text(renderer.root)).toContain('account_actions.empty_title');
    const next = deferred<unknown>();
    mocks.candidates.mockReturnValueOnce(next.promise);
    let pending!: Promise<unknown>;
    act(() => { pending = clickButton('common.refresh'); });
    expect(text(renderer.root)).toContain('account_actions.empty_title');
    expect(renderer.root.findAllByType('table')).toHaveLength(0);
    await act(async () => { next.reject(new Error('empty refresh offline')); await pending; });
    expect(text(renderer.root)).toContain('account_actions.empty_title');
    expect(text(renderer.root)).toContain('empty refresh offline');
  });

  it('keeps candidate bootstrap failure distinct from a successful empty result', async () => {
    mocks.candidates.mockRejectedValueOnce(new Error('candidate bootstrap offline'));
    await mount(<AccountActionCandidatesPage />);
    const output = text(renderer.root);
    expect(output).toContain('candidate bootstrap offline');
    expect(output).not.toContain('account_actions.empty_title');
  });

  it('keeps installed-plugin bootstrap failure distinct from a successful empty result', async () => {
    mocks.plugins.mockRejectedValueOnce(new Error('plugin bootstrap offline'));
    await mount(<PluginsPage />);
    await act(async () => { await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); });
    const output = text(renderer.root);
    expect(output).toContain('plugin bootstrap offline');
    expect(output).not.toContain('plugin_management.no_plugins');
  });

  it('does not render dashboard no-data regions after a bootstrap summary failure', async () => {
    mocks.usageSummary = { loading: false, summary: null, error: 'summary bootstrap offline' };
    await mount(<DashboardPage />);
    expect(renderer.root.findAllByType(UsageMetricsCard)).toHaveLength(1);
    expect(renderer.root.findAllByType(TrafficOverviewCard)).toHaveLength(0);
    expect(renderer.root.findAllByType(HealthAlertsCard)).toHaveLength(0);
  });

  it('keeps manager CPA base unknown when manager config bootstrap fails', async () => {
    mocks.managerConfig.mockRejectedValueOnce(new Error('manager config bootstrap offline'));
    await mount(<DashboardPage />);
    const version = renderer.root.findByType(VersionCard);

    expect(version.props.cpaBase).toBe('');
    expect(text(renderer.root)).toContain('notification.refresh_failed');
  });

  it('uses channel config fallback only until a successful remote snapshot exists', async () => {
    const fallbackChannel = {
      key: 'fallback:0',
      name: 'fallback',
      baseUrl: 'https://fallback.test',
      host: 'fallback.test',
      disabled: false,
      authIndices: ['auth-fallback'],
      modelNames: [],
    };
    const unavailable = {
      authFiles: [],
      authFilesLoaded: true,
      channels: [fallbackChannel],
      channelsLoaded: false,
      error: 'notification.channels_unavailable',
    };
    mocks.meta.mockResolvedValueOnce(unavailable);

    await mount(<DashboardPage />);
    const health = () => renderer.root.findByType(HealthAlertsCard);
    expect(health().props.channelByAuthIndex.has('auth-fallback')).toBe(true);
    expect(text(renderer.root)).toContain('notification.channels_unavailable');
    expect(text(renderer.root)).not.toContain('notification.refresh_failed');

    mocks.meta.mockResolvedValueOnce({
      authFiles: [],
      authFilesLoaded: true,
      channels: [],
      channelsLoaded: true,
      error: '',
    });
    await act(async () => { await refresh(); });
    expect(health().props.channelByAuthIndex.has('auth-fallback')).toBe(false);

    expect(text(renderer.root)).not.toContain('notification.channels_unavailable');

    mocks.meta.mockResolvedValueOnce(unavailable);
    await act(async () => { await refresh(); });
    expect(health().props.channelByAuthIndex.has('auth-fallback')).toBe(false);
    expect(text(renderer.root)).toContain('notification.channels_unavailable');
    expect(text(renderer.root)).not.toContain('notification.refresh_failed');
  });

  it('retains dashboard auxiliary snapshots across real partial meta refresh failures', async () => {
    mocks.meta.mockResolvedValue({
      authFiles: [
        {
          name: 'retained.json',
          type: 'codex',
          provider: 'codex',
          authIndex: 'auth-retained',
          account: 'retained@example.com',
        },
      ],
      authFilesLoaded: true,
      channels: [
        {
          key: 'retained:0',
          name: 'retained',
          baseUrl: 'https://channel.test',
          host: 'channel.test',
          disabled: false,
          authIndices: ['auth-retained'],
          modelNames: [],
        },
      ],
      channelsLoaded: true,
      error: '',
    });
    mocks.aliases.mockResolvedValue({
      items: [{ apiKeyHash: 'retained-hash', alias: 'Retained key' }],
    });

    await mount(<DashboardPage />);
    const version = () => renderer.root.findByType(VersionCard);
    const health = () => renderer.root.findByType(HealthAlertsCard);
    expect(version().props.cpaBase).toBe('https://cpa.last-good');
    expect(health().props.authFileMap.has('auth-retained')).toBe(true);
    expect(health().props.channelByAuthIndex.has('auth-retained')).toBe(true);
    expect(health().props.apiKeyAliasMap.has('retained-hash')).toBe(true);

    mocks.managerConfig.mockRejectedValueOnce(new Error('manager config offline'));
    mocks.meta.mockResolvedValueOnce({
      authFiles: [],
      authFilesLoaded: false,
      channels: [],
      channelsLoaded: false,
      error: 'meta offline',
    });
    mocks.aliases.mockRejectedValueOnce(new Error('aliases offline'));
    await act(async () => { await refresh(); });

    expect(version().props.cpaBase).toBe('https://cpa.last-good');
    expect(health().props.authFileMap.has('auth-retained')).toBe(true);
    expect(health().props.channelByAuthIndex.has('auth-retained')).toBe(true);
    expect(health().props.apiKeyAliasMap.has('retained-hash')).toBe(true);
    expect(text(renderer.root)).toContain('notification.refresh_failed');
  });

  it('uses a successful empty dashboard summary during background refresh', async () => {
    await mount(<DashboardPage />);
    mocks.usageSummary.loading = true;
    await act(async () => { renderer.update(<DashboardPage />); });
    expect(renderer.root.findAllByType(UsageMetricsCard).every(n => n.props.loading)).toBe(true);
    mocks.usageSummary.summary = { window: { now_ms: 1 } };
    await act(async () => { renderer.update(<DashboardPage />); });
    for (const component of [UsageMetricsCard, TrafficOverviewCard, HealthAlertsCard]) {
      const cards = renderer.root.findAllByType(component);
      expect(cards.length).toBeGreaterThan(0);
      expect(cards.every(n => n.props.loading === false)).toBe(true);
    }
  });

  it('distinguishes error-log bootstrap failure from a successfully loaded zero count', async () => {
    mocks.errorLogs.mockRejectedValueOnce(new Error('bootstrap logs offline'));
    await mount(<DashboardPage />);
    const version = () => renderer.root.findByType(VersionCard).props;
    expect(version().errorLogsLoaded).toBe(false);
    expect(version().errorLogsError).toBe('bootstrap logs offline');
    mocks.errorLogs.mockResolvedValueOnce({ files: [] });
    await act(async () => { await refresh(); });
    expect(version().errorLogsLoaded).toBe(true);
    expect(version().errorLogCount).toBe(0);
    mocks.errorLogs.mockRejectedValueOnce(new Error('refresh logs offline'));
    await act(async () => { await refresh(); });
    expect(version().errorLogsLoaded).toBe(true);
    expect(version().errorLogCount).toBe(0);
  });

  describe.each(['installed', 'store'])('reinstall reconciliation on %s', (view) => {
    const old = pluginData.plugins[0];
    const card = matchedInstalledStoreData.plugins[0];
    const running = {
      ...old,
      metadata: { ...old.metadata!, version: '2.0' },
      runtimeGeneration: 8,
    };
    const updated = {
      ...matchedInstalledStoreData,
      plugins: [{ ...card, installedVersion: '2.0', updateAvailable: false }],
    };
    const deletion = {
      status: 'deleted',
      id: old.id,
      path: old.path,
      fileDeleted: true,
      configuredRemoved: true,
      restartRequired: false,
    };
    const receipt = {
      status: 'installed',
      id: old.id,
      version: '2.0',
      installType: card.installType,
      sourceId: card.sourceId,
      path: old.path,
      pluginsEnabled: true,
      restartRequired: false,
    };
    const open = async (local = pluginData, catalog = matchedInstalledStoreData) => {
      const { PluginStorePage } = await vi.importActual<typeof PluginStoreModule>(
        './plugins/PluginStorePage'
      );
      mocks.plugins.mockResolvedValue(local);
      mocks.pluginStore.mockResolvedValue(catalog);
      mocks.deletePlugin.mockResolvedValue(deletion);
      mocks.installPlugin.mockResolvedValue(receipt);
      await mount(view === 'installed' ? <PluginsPage /> : <PluginStorePage />);
      await act(async () => {
        if (view === 'store') clickButton('plugin_store.reinstall_plugin');
        else
          await renderer.root
            .findByType(DropdownMenu)
            .props.items.find((item: { key: string }) => item.key === 'reinstall')
            .onClick();
      });
      return reinstallConfirmModal().props.onConfirm as () => Promise<void>;
    };
    const sequence = (local = pluginData, clean = storeData) => {
      mocks.plugins
        .mockResolvedValueOnce(local)
        .mockResolvedValueOnce(emptyPluginData)
        .mockResolvedValue({ ...pluginData, plugins: [running] });
      mocks.pluginStore
        .mockResolvedValueOnce(matchedInstalledStoreData)
        .mockResolvedValueOnce(clean)
        .mockResolvedValue(updated);
    };
    const assertWrites = (deletes: number, installs: number) => {
      expect(mocks.deletePlugin).toHaveBeenCalledTimes(deletes);
      expect(mocks.installPlugin).toHaveBeenCalledTimes(installs);
    };
    const expectResult = (state: string, reason?: string) => {
      const message = [state, reason].filter(Boolean).map((key) => 'plugin_operation.' + key);
      const panel = renderer.root.findByProps({ role: 'status' });
      expect(text(panel)).toContain(message[0]);
      if (reason) expect(text(panel)).toContain(message[1]);
      expect(mocks.noop).toHaveBeenCalledWith(
        message.join(' · '),
        state === 'verified' ? 'success' : 'warning'
      );
      if (state !== 'verified')
        expect(mocks.noop).not.toHaveBeenCalledWith(expect.anything(), 'success');
    };

    it.each(['delete', 'read', 'install', 'poll'])(
      'keeps the write lock and result through header refresh during %s',
      async (stage) => {
        const confirm = await open();
        const pause = deferred<unknown>();
        sequence();
        if (stage === 'delete') mocks.deletePlugin.mockReturnValueOnce(pause.promise);
        if (stage === 'install') mocks.installPlugin.mockReturnValueOnce(pause.promise);
        if (stage === 'read' || stage === 'poll') {
          mocks.plugins.mockReset().mockResolvedValueOnce(pluginData);
          if (stage === 'poll') mocks.plugins.mockResolvedValueOnce(emptyPluginData);
          mocks.plugins
            .mockReturnValueOnce(pause.promise)
            .mockResolvedValue({ ...pluginData, plugins: [running] });
        }
        let pending!: Promise<void>;
        await act(async () => {
          pending = confirm();
        });
        assertWrites(1, stage === 'delete' || stage === 'read' ? 0 : 1);
        if (stage === 'poll') expect(text(renderer.root)).toContain('plugin_operation.submitted');
        await act(async () => {
          await refresh();
          await confirm();
        });
        if (stage === 'read') {
          await act(async () => {
            usePluginCatalogStore.getState().invalidate();
          });
        }
        await act(async () => {
          pause.resolve(
            stage === 'delete'
              ? deletion
              : stage === 'install'
                ? receipt
                : stage === 'read'
                  ? emptyPluginData
                  : { ...pluginData, plugins: [running] }
          );
          await pending;
        });
        assertWrites(1, 1);
        expectResult('verified');
        await act(async () => {
          usePluginCatalogStore.setState((state) => ({
            status: 'loaded',
            loaded: true,
            plugins: [
              {
                ...running,
                runtimeGeneration: 9,
                metadata: { ...running.metadata, version: '3.0' },
              },
            ],
            catalogRevision: state.catalogRevision + 1,
          }));
        });
        const panel = text(renderer.root.findByProps({ role: 'status' }));
        expect(panel).toContain('plugin_operation.verified');
        expect(panel).toContain('3.0');
        expect(panel).toContain('2.0');
        assertWrites(1, 1);
      }
    );

    it('does not publish or resume after unmount during the clear check', async () => {
      const confirm = await open();
      const delay = deferred<PluginListResponse>();
      sequence();
      mocks.plugins
        .mockReset()
        .mockResolvedValueOnce(pluginData)
        .mockReturnValueOnce(delay.promise);
      let pending!: Promise<void>;
      await act(async () => {
        pending = confirm();
      });
      assertWrites(1, 0);
      await act(async () => {
        renderer.unmount();
      });
      await act(async () => {
        delay.resolve(emptyPluginData);
        await pending;
      });
      assertWrites(1, 0);
      expect(mocks.noop).not.toHaveBeenCalledWith(
        expect.stringContaining('plugin_operation.'),
        expect.anything()
      );
    });

    it.each(['read', 'poll'])('drops late %s after a separate catalog 403', async (phase) => {
      const confirm = await open();
      const delay = deferred<PluginListResponse>();
      sequence();
      mocks.plugins.mockReset().mockResolvedValueOnce(pluginData);
      if (phase === 'poll') mocks.plugins.mockResolvedValueOnce(emptyPluginData);
      mocks.plugins.mockReturnValueOnce(delay.promise);
      let pending!: Promise<void>;
      await act(async () => {
        pending = confirm();
      });
      await act(async () => {
        usePluginCatalogStore.setState({
          status: 'revoked',
          errorStatus: 403,
          loaded: false,
          plugins: [],
        });
      });
      await act(async () => {
        delay.resolve(phase === 'poll' ? { ...pluginData, plugins: [running] } : emptyPluginData);
        await pending;
      });
      assertWrites(1, phase === 'poll' ? 1 : 0);
      expect(text(renderer.root)).not.toContain('plugin_operation.operation');
      expect(mocks.noop).not.toHaveBeenCalledWith(expect.anything(), 'success');
    });

    it.each(['path', 'registered', 'source', 'alias', 'response', 'outage', 'url'])(
      'refuses %s before the destructive request',
      async (field) => {
        const confirm = await open();
        const invalidFields: Record<string, unknown> = {
          path: { path: undefined },
          registered: { registered: undefined },
          source: { installSourceStatus: ['matched'] },
          alias: { installed_version: '8.0' },
        };
        const broken = invalidFields[field] ?? {};
        mocks.pluginStore.mockResolvedValue(
          normalizePluginStoreList({
            ...matchedInstalledStoreData,
            plugins: [{ ...card, ...broken }],
            sourceErrors:
              field === 'outage' ? [{ sourceId: card.sourceId, message: 'offline' }] : [],
            sources: field === 'url' ? [{ id: card.sourceId, url: 'https://other.test' }] : [],
          })
        );
        if (field === 'response')
          mocks.plugins.mockResolvedValue(
            normalizePluginList({ ...pluginData, plugins: [{ ...old, success: false }] })
          );
        await act(async () => {
          await confirm();
        });
        assertWrites(0, 0);
        expect(mocks.noop).toHaveBeenCalledWith(
          ['url', 'outage'].includes(field)
            ? 'plugin_store.stale_confirm_trust_changed'
            : 'plugin_store.stale_confirm_provenance_changed',
          'warning'
        );
      }
    );

    it('stops on source-list-only URL drift after removal', async () => {
      const before = {
        ...matchedInstalledStoreData,
        sources: [{ id: card.sourceId, name: 'official', url: 'https://original.test' }],
      };
      const confirm = await open(pluginData, before);
      mocks.plugins.mockResolvedValueOnce(pluginData).mockResolvedValue(emptyPluginData);
      mocks.pluginStore.mockResolvedValueOnce(before).mockResolvedValue({
        ...storeData,
        sources: [{ ...before.sources[0], url: 'https://other.test' }],
      });
      await act(async () => {
        await confirm();
      });
      assertWrites(1, 0);
      expectResult('partial', 'drift');
    });

    it.each([{ enabled: true }, { registered: undefined }, { success: false }])(
      'stops on residual or incomplete same-ID evidence %j',
      async (fields) => {
        const confirm = await open();
        sequence(
          pluginData,
          normalizePluginStoreList({
            ...storeData,
            plugins: [{ ...storeData.plugins[0], ...fields }],
          })
        );
        await act(async () => {
          await confirm();
        });
        assertWrites(1, 0);
        expectResult('partial', 'residual');
      }
    );

    it('accepts config-only removal without runtime generation, digest or source URL', async () => {
      const local = {
        ...pluginData,
        plugins: [{ ...old, path: '', registered: false, effectiveEnabled: false, metadata: null }],
      };
      const config = {
        ...matchedInstalledStoreData,
        plugins: [
          {
            ...card,
            path: '',
            installed: false,
            installedVersion: '',
            registered: false,
            effectiveEnabled: false,
          },
        ],
      };
      const confirm = await open(local, config);
      mocks.deletePlugin.mockResolvedValue({ ...deletion, path: '', fileDeleted: false });
      mocks.plugins
        .mockResolvedValueOnce(local)
        .mockResolvedValueOnce(emptyPluginData)
        .mockResolvedValue({
          ...pluginData,
          plugins: [{ ...running, runtimeGeneration: undefined }],
        });
      mocks.pluginStore
        .mockResolvedValueOnce(config)
        .mockResolvedValueOnce(storeData)
        .mockResolvedValue(updated);
      await act(async () => {
        await confirm();
      });
      assertWrites(1, 1);
      expectResult('verified');
    });

    it('keeps an unconfigured file with assumed origin outside clean reinstall', async () => {
      const local = {
        ...pluginData,
        plugins: [
          {
            ...old,
            configured: false,
            registered: false,
            effectiveEnabled: false,
            enabled: false,
            metadata: null,
          },
        ],
      };
      const file = {
        ...matchedInstalledStoreData,
        plugins: [
          {
            ...card,
            configured: false,
            registered: false,
            effectiveEnabled: false,
            installedSourceId: '',
            installSourceStatus: 'assumed',
          },
        ],
      };
      const { PluginStorePage } = await vi.importActual<typeof PluginStoreModule>(
        './plugins/PluginStorePage'
      );
      mocks.plugins.mockResolvedValue(local);
      mocks.pluginStore.mockResolvedValue(file);
      await mount(view === 'installed' ? <PluginsPage /> : <PluginStorePage />);
      if (view === 'installed') {
        const item = renderer.root
          .findByType(DropdownMenu)
          .props.items.find((action: { key: string }) => action.key === 'reinstall');
        expect(item?.disabled ?? true).toBe(true);
      } else {
        const button = renderer.root
          .findAllByType('button')
          .find((node) => text(node) === 'plugin_store.reinstall_plugin');
        expect(button?.props.disabled ?? true).toBe(true);
      }
      expect(reinstallConfirmModal().props.open).toBe(false);
      assertWrites(0, 0);
    });
  });

  it.each(['installed-read', 'installed-delete', 'store-delete'] as const)(
    'never resumes an old reinstall after capability revoke and restore (%s)',
    async (phase) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>('./plugins/PluginStorePage');
      const installed = matchedInstalledStoreData;
      mocks.plugins.mockResolvedValue(pluginData);
      mocks.pluginStore.mockResolvedValue(installed);
      mocks.deletePlugin.mockResolvedValue({
        status: 'deleted',
        id: 'retained-plugin',
        path: 'plugins/retained.so',
        fileDeleted: true,
        configuredRemoved: true,
        restartRequired: false,
      });
      const element = () => (phase === 'store-delete' ? <PluginStorePage /> : <PluginsPage />);
      const open = async () => {
        if (phase === 'store-delete') {
          clickButton('plugin_store.reinstall_plugin');
        } else {
          await renderer.root
            .findByType(DropdownMenu)
            .props.items.find((item: { key: string }) => item.key === 'reinstall')
            .onClick();
        }
      };
      await mount(element());
      await act(async () => {
        await open();
      });
      const staleConfirm = reinstallConfirmModal().props.onConfirm as () => Promise<unknown>;
      const next = deferred<unknown>();
      (phase === 'installed-read' ? mocks.pluginStore : mocks.deletePlugin).mockReturnValueOnce(next.promise);
      let pending!: Promise<unknown>;
      await act(async () => {
        pending = staleConfirm();
        await Promise.resolve();
        await Promise.resolve();
      });
      for (const supports of [false, true]) {
        mocks.auth.supportsPlugin = supports;
        await act(async () => { renderer.update(element()); });
      }
      expect(text(renderer.root)).toContain(phase === 'store-delete' ? 'Retained Store Plugin' : 'Retained Plugin');
      await act(async () => {
        next.resolve(phase === 'installed-read' ? installed : { restartRequired: false });
        await pending;
        await staleConfirm();
      });
      expect(mocks.installPlugin).not.toHaveBeenCalled();
      expect(mocks.deletePlugin).toHaveBeenCalledTimes(phase === 'installed-read' ? 0 : 1);

      // Fresh reinstall after restore succeeds end-to-end: preflight sees installed, post-delete sees clean slot, post-install sees v2.0.
      const reinstalledPluginData: PluginListResponse = {
        ...pluginData,
        plugins: [
          {
            ...pluginData.plugins[0],
            metadata: { ...pluginData.plugins[0].metadata!, version: '2.0' },
          },
        ],
      };
      const reinstalledStoreData: PluginStoreResponse = {
        ...installed,
        plugins: [{ ...installed.plugins[0], installedVersion: '2.0', updateAvailable: false }],
      };
      mocks.plugins
        .mockReset()
        .mockResolvedValueOnce(pluginData)
        .mockResolvedValueOnce(emptyPluginData)
        .mockResolvedValue(reinstalledPluginData);
      mocks.pluginStore
        .mockReset()
        .mockResolvedValueOnce(installed)
        .mockResolvedValueOnce(installed)
        .mockResolvedValueOnce(storeData)
        .mockResolvedValue(reinstalledStoreData);
      if (phase === 'store-delete') {
        mocks.pluginStore
          .mockReset()
          .mockResolvedValueOnce(installed)
          .mockResolvedValueOnce(storeData)
          .mockResolvedValue(reinstalledStoreData);
      }
      await act(async () => {
        await open();
      });
      await act(async () => {
        await reinstallConfirmModal().props.onConfirm();
      });
      expect(mocks.installPlugin).toHaveBeenCalledOnce();
    }
  );

  const notifiedWith = (key: string) => mocks.noop.mock.calls.some((call) => call[0] === key);
  const pluginResourceEvents = () =>
    mocks.noop.mock.calls.filter(
      (call) => call[0] instanceof Event && (call[0] as Event).type === 'plugin-resources-refresh'
    ).length;

  it('stops a toggle that resolves after plugin access is revoked', async () => {
    mocks.plugins.mockResolvedValue(pluginData);
    await mount(<PluginsPage />);

    const next = deferred<unknown>();
    mocks.updatePlugin.mockReturnValueOnce(next.promise);
    const toggle = renderer.root.findByType(ToggleSwitch);
    act(() => {
      toggle.props.onChange(true);
    });
    expect(mocks.updatePlugin).toHaveBeenCalledOnce();

    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginsPage />);
    });
    const eventsBefore = pluginResourceEvents();

    await act(async () => {
      next.resolve(undefined);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(notifiedWith('plugin_management.toggle_success')).toBe(false);
    expect(pluginResourceEvents()).toBe(eventsBefore);
    expect(renderer.root.findAllByType(ToggleSwitch).every((node) => node.props.disabled)).toBe(
      true
    );
  });

  it('stops a delete that resolves after plugin access is revoked', async () => {
    mocks.plugins.mockResolvedValue(pluginData);
    await mount(<PluginsPage />);

    const next = deferred<unknown>();
    mocks.deletePlugin.mockReturnValueOnce(next.promise);
    act(() => {
      renderer.root
        .findByType(DropdownMenu)
        .props.items.find((item: { key: string }) => item.key === 'delete')
        .onClick();
    });
    const staleConfirm = mocks.confirmation.mock.lastCall![0].onConfirm;
    let pending!: Promise<unknown>;
    await act(async () => {
      pending = staleConfirm();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledOnce();

    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginsPage />);
    });
    const eventsBefore = pluginResourceEvents();

    await act(async () => {
      next.resolve({ restartRequired: false });
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    await pending;

    // Neither the old success path nor its failure fallback may speak for the
    // revoked session.
    expect(
      mocks.noop.mock.calls.some(
        (call) => typeof call[0] === 'string' && call[0].startsWith('plugin_management.delete_')
      )
    ).toBe(false);
    expect(pluginResourceEvents()).toBe(eventsBefore);
  });

  it.each(['delete', 'reinstall'] as const)(
    'keeps a new install busy after an abandoned store %s completes',
    async (kind) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      const installed = matchedInstalledStoreData;
      mocks.plugins.mockResolvedValue(pluginData);
      mocks.pluginStore.mockResolvedValue(installed);
      await mount(<PluginStorePage />);

      const abandoned = deferred<{ restartRequired: boolean }>();
      mocks.deletePlugin.mockReturnValueOnce(abandoned.promise);
      act(() => {
        if (kind === 'delete') {
          renderer.root
            .findAllByType('button')
            .find((node) => node.props.title === 'plugin_store.delete_plugin')!
            .props.onClick();
        } else {
          clickButton('plugin_store.reinstall_plugin');
        }
      });
      let abandonedPending!: Promise<unknown>;
      await act(async () => {
        abandonedPending =
          kind === 'delete'
            ? mocks.confirmation.mock.lastCall![0].onConfirm()
            : reinstallConfirmModal().props.onConfirm();
        await Promise.resolve();
        await Promise.resolve();
      });

      mocks.auth.supportsPlugin = false;
      await act(async () => {
        renderer.update(<PluginStorePage />);
      });
      usePluginCatalogStore.getState().reset();
      mocks.plugins.mockResolvedValue(emptyPluginData);
      mocks.pluginStore.mockResolvedValue(storeData);
      mocks.auth.supportsPlugin = true;
      await act(async () => {
        renderer.update(<PluginStorePage />);
        await Promise.resolve();
      });

      const current = deferred<{ restartRequired: boolean }>();
      mocks.installPlugin.mockReturnValueOnce(current.promise);
      act(() => {
        clickButton('plugin_store.install');
      });
      let currentPending!: Promise<unknown>;
      await act(async () => {
        currentPending = installOptions().props.onConfirm('');
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(installOptions().props.installing).toBe(true);

      try {
        await act(async () => {
          abandoned.resolve({ restartRequired: false });
          await abandonedPending;
        });
        // The abandoned delete/reinstall must not clear the newer install's busy state.
        expect(installOptions().props.installing).toBe(true);
      } finally {
        await act(async () => {
          current.resolve({ restartRequired: true });
          await currentPending;
        });
      }
    }
  );

  it.each(['delete', 'reinstall'] as const)(
    'does not publish store %s feedback after reconciliation loses access',
    async (kind) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      const installed = matchedInstalledStoreData;
      mocks.plugins.mockResolvedValue(pluginData);
      mocks.pluginStore.mockResolvedValueOnce(installed);
      await mount(<PluginStorePage />);

      const poll = deferred<PluginStoreResponse>();
      mocks.pluginStore.mockResolvedValueOnce(installed).mockReturnValueOnce(poll.promise);
      mocks.deletePlugin.mockResolvedValueOnce({ restartRequired: true });
      act(() => {
        if (kind === 'delete') {
          renderer.root
            .findAllByType('button')
            .find((node) => node.props.title === 'plugin_store.delete_plugin')!
            .props.onClick();
        } else {
          clickButton('plugin_store.reinstall_plugin');
        }
      });
      let pending!: Promise<unknown>;
      await act(async () => {
        pending =
          kind === 'delete'
            ? mocks.confirmation.mock.lastCall![0].onConfirm()
            : reinstallConfirmModal().props.onConfirm();
        await Promise.resolve();
        await Promise.resolve();
      });

      mocks.auth.supportsPlugin = false;
      await act(async () => {
        renderer.update(<PluginStorePage />);
      });
      const countBefore = pluginResourceEvents();
      await act(async () => {
        poll.resolve(installed);
        await pending;
      });

      expect(pluginResourceEvents()).toBe(countBefore);
    }
  );

  it('stops a store install that resolves after plugin access is revoked', async () => {
    const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
      './plugins/PluginStorePage'
    );
    mocks.plugins.mockResolvedValue(emptyPluginData);
    mocks.pluginStore.mockResolvedValue(storeData);
    await mount(<PluginStorePage />);

    const next = deferred<unknown>();
    mocks.installPlugin.mockReturnValueOnce(next.promise);
    act(() => {
      clickButton('plugin_store.install');
    });
    let installPending!: Promise<unknown>;
    await act(async () => {
      installPending = installOptions().props.onConfirm('');
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.installPlugin).toHaveBeenCalledOnce();

    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginStorePage />);
    });
    const eventsBefore = pluginResourceEvents();

    await act(async () => {
      next.resolve({ restartRequired: false });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(notifiedWith('plugin_store.install_success')).toBe(false);
    expect(pluginResourceEvents()).toBe(eventsBefore);
    await act(async () => {
      await installPending;
    });
  });

  it.each([false, true])(
    'does not roll back a successful store mutation when an earlier read arrives (update=%s)',
    async (isUpdate) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      const before: PluginStoreResponse = isUpdate
        ? {
            ...matchedInstalledStoreData,
            plugins: [{ ...matchedInstalledStoreData.plugins[0], updateAvailable: true }],
          }
        : storeData;
      mocks.plugins.mockResolvedValue(isUpdate ? pluginData : emptyPluginData);
      mocks.pluginStore.mockResolvedValueOnce(before);
      await mount(<PluginStorePage />);
      const old = deferred<PluginStoreResponse>();
      mocks.pluginStore.mockReturnValueOnce(old.promise);
      let pending!: Promise<unknown>;
      act(() => {
        pending = refresh();
      });
      act(() => {
        clickButton(isUpdate ? 'plugin_store.update' : 'plugin_store.install');
      });
      const after: PluginStoreResponse = {
        ...matchedInstalledStoreData,
        plugins: [
          {
            ...matchedInstalledStoreData.plugins[0],
            installedVersion: '2.0',
            updateAvailable: false,
          },
        ],
      };
      mocks.pluginStore.mockResolvedValueOnce(before).mockResolvedValueOnce(after);
      await act(async () => {
        await installOptions().props.onConfirm(isUpdate ? '2.0' : '');
      });
      expect(mocks.installPlugin).toHaveBeenCalledOnce();
      expect(text(renderer.root)).toContain('v2.0');
      const refreshReleased = !(
        renderer.root.findAllByType('button').find((n) => text(n) === 'plugin_store.refresh')!.props
          .disabled
      );
      await act(async () => {
        old.resolve(before);
        await pending;
      });
      expect(text(renderer.root)).toContain('v2.0');
      expect(
        renderer.root
          .findAllByType('button')
          .some((n) => text(n) === 'plugin_store.update' || text(n) === 'plugin_store.install')
      ).toBe(false);
      expect(refreshReleased).toBe(true);
    }
  );

  it.each(
    (['installed', 'store'] as const).flatMap((kind) =>
      ([401, 403, 404, 'capability'] as const).map((reason) => ({ kind, reason }))
    )
  )(
    'removes $kind data and blocks captured operations after access is revoked ($reason)',
    async ({ kind, reason }) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      mocks.auth.supportsPlugin = true;
      mocks.plugins.mockResolvedValue(kind === 'installed' ? pluginData : emptyPluginData);
      mocks.pluginStore.mockResolvedValue(storeData);
      const element = () => (kind === 'installed' ? <PluginsPage /> : <PluginStorePage />);
      await mount(element());
      let staleOperation: () => Promise<unknown>;
      if (kind === 'installed') {
        const toggle = renderer.root.findByType(ToggleSwitch).props.onChange;
        staleOperation = () => toggle(false);
      } else {
        act(() => {
          clickButton('plugin_store.install');
        });
        staleOperation = installOptions().props.onConfirm;
      }
      if (reason === 'capability') {
        mocks.auth.supportsPlugin = false;
        await act(async () => {
          renderer.update(element());
        });
      } else {
        const api = kind === 'installed' ? mocks.plugins : mocks.pluginStore;
        api.mockRejectedValueOnce(Object.assign(new Error('access revoked'), { status: reason }));
        await act(async () => {
          await refresh();
        });
      }
      expect(text(renderer.root)).not.toContain(
        kind === 'installed' ? 'Retained Plugin' : 'Retained Store Plugin'
      );
      expect(text(renderer.root)).toContain(
        reason === 'capability' || reason === 404 ? 'unsupported_backend' : 'access revoked'
      );
      await act(async () => {
        await staleOperation();
      });
      expect(mocks.updatePlugin).not.toHaveBeenCalled();
      expect(mocks.installPlugin).not.toHaveBeenCalled();
    }
  );

  it.each(['installed', 'store'] as const)(
    'blocks a captured %s delete confirmation and ignores a read after capability revocation',
    async (kind) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      mocks.plugins.mockResolvedValue(pluginData);
      mocks.pluginStore.mockResolvedValue(matchedInstalledStoreData);
      const element = () => (kind === 'installed' ? <PluginsPage /> : <PluginStorePage />);
      await mount(element());
      act(() => {
        if (kind === 'installed') {
          renderer.root
            .findByType(DropdownMenu)
            .props.items.find((item: { key: string }) => item.key === 'delete')
            .onClick();
        } else {
          renderer.root
            .findAllByType('button')
            .find((n) => n.props['aria-label'] === 'plugin_store.delete_plugin')!
            .props.onClick();
        }
      });
      const confirm = mocks.confirmation.mock.lastCall![0].onConfirm;
      const old = deferred<unknown>();
      (kind === 'installed' ? mocks.plugins : mocks.pluginStore).mockReturnValueOnce(old.promise);
      let pending!: Promise<unknown>;
      act(() => {
        pending = refresh();
      });
      mocks.auth.supportsPlugin = false;
      await act(async () => {
        renderer.update(element());
      });
      await act(async () => {
        await confirm();
        old.resolve(kind === 'installed' ? pluginData : storeData);
        await pending;
      });
      expect(mocks.deletePlugin).not.toHaveBeenCalled();
      expect(text(renderer.root)).not.toContain(
        kind === 'installed' ? 'Retained Plugin' : 'Retained Store Plugin'
      );
    }
  );

  it.each(['installed', 'store'] as const)(
    'clears %s data when mutation reconciliation rejects access',
    async (kind) => {
      const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
        './plugins/PluginStorePage'
      );
      mocks.plugins.mockResolvedValue(kind === 'installed' ? pluginData : emptyPluginData);
      mocks.pluginStore.mockResolvedValueOnce(storeData);
      await mount(kind === 'installed' ? <PluginsPage /> : <PluginStorePage />);
      if (kind === 'store') {
        mocks.pluginStore.mockResolvedValueOnce(storeData);
      }
      (kind === 'installed' ? mocks.plugins : mocks.pluginStore).mockRejectedValueOnce(
        Object.assign(new Error('access revoked during reconciliation'), { status: 403 })
      );
      await act(async () => {
        if (kind === 'installed') {
          await renderer.root.findByType(ToggleSwitch).props.onChange(false);
        } else {
          clickButton('plugin_store.install');
        }
      });
      if (kind === 'store') {
        await act(async () => { await installOptions().props.onConfirm(''); });
      }
      expect(text(renderer.root)).not.toContain(
        kind === 'installed' ? 'Retained Plugin' : 'Retained Store Plugin'
      );
      expect(text(renderer.root)).toContain('access revoked during reconciliation');
    }
  );

  it('does not restore store data when reconciliation finishes after capability revocation', async () => {
    const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>(
      './plugins/PluginStorePage'
    );
    mocks.plugins.mockResolvedValue(emptyPluginData);
    mocks.pluginStore.mockResolvedValueOnce(storeData).mockResolvedValueOnce(storeData);
    await mount(<PluginStorePage />);
    act(() => {
      clickButton('plugin_store.install');
    });
    const poll = deferred<PluginStoreResponse>();
    mocks.pluginStore.mockReturnValueOnce(poll.promise);
    let mutation!: Promise<unknown>;
    await act(async () => {
      mutation = installOptions().props.onConfirm('');
      await Promise.resolve();
      await Promise.resolve();
    });
    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginStorePage active={false} />);
    });
    await act(async () => {
      poll.resolve({ ...storeData, plugins: [{ ...storeData.plugins[0], installed: true }] });
      await mutation;
    });
    expect(text(renderer.root)).not.toContain('Retained Store Plugin');
  });

  it('does not let an abandoned toggle release the busy state of a newer one', async () => {
    mocks.plugins.mockResolvedValue(pluginData);
    await mount(<PluginsPage />);

    const abandoned = deferred<unknown>();
    mocks.updatePlugin.mockReturnValueOnce(abandoned.promise);
    act(() => {
      renderer.root.findByType(ToggleSwitch).props.onChange(false);
    });
    expect(renderer.root.findByType(ToggleSwitch).props.disabled).toBe(true);

    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginsPage />);
    });
    // Revoking access must not leave the restored connection blocked on the
    // abandoned request.
    mocks.auth.supportsPlugin = true;
    await act(async () => {
      renderer.update(<PluginsPage />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findByType(ToggleSwitch).props.disabled).toBe(false);

    const current = deferred<unknown>();
    mocks.updatePlugin.mockReturnValueOnce(current.promise);
    act(() => {
      renderer.root.findByType(ToggleSwitch).props.onChange(true);
    });
    expect(renderer.root.findByType(ToggleSwitch).props.disabled).toBe(true);

    await act(async () => {
      abandoned.resolve(undefined);
      await Promise.resolve();
      await Promise.resolve();
    });
    // The abandoned operation's `finally` must not unlock the newer mutation.
    expect(renderer.root.findByType(ToggleSwitch).props.disabled).toBe(true);

    await act(async () => {
      current.resolve(undefined);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findByType(ToggleSwitch).props.disabled).toBe(false);
  });

  it('keeps a restored connection install dialog when an older install completes', async () => {
    const { PluginStorePage } =
      await vi.importActual<typeof PluginStoreModule>('./plugins/PluginStorePage');
    mocks.plugins.mockResolvedValue(emptyPluginData);
    mocks.pluginStore.mockResolvedValue(storeData);
    await mount(<PluginStorePage />);
    const old = deferred<{ restartRequired: boolean }>();
    mocks.installPlugin.mockReturnValueOnce(old.promise);
    act(() => {
      clickButton('plugin_store.install');
    });
    let oldPending!: Promise<unknown>;
    await act(async () => {
      oldPending = installOptions().props.onConfirm('');
      await Promise.resolve();
      await Promise.resolve();
    });
    mocks.auth.supportsPlugin = false;
    await act(async () => {
      renderer.update(<PluginStorePage />);
    });
    mocks.auth.supportsPlugin = true;
    await act(async () => {
      renderer.update(<PluginStorePage />);
      await Promise.resolve();
    });
    const current = deferred<{ restartRequired: boolean }>();
    mocks.installPlugin.mockReturnValueOnce(current.promise);
    act(() => {
      clickButton('plugin_store.install');
    });
    let currentPending!: Promise<unknown>;
    await act(async () => {
      currentPending = installOptions().props.onConfirm('');
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(installOptions().props.entry).not.toBeNull();
    expect(installOptions().props.installing).toBe(true);
    try {
      await act(async () => {
        old.resolve({ restartRequired: false });
        await oldPending;
      });
      expect(installOptions().props.entry).not.toBeNull();
      expect(installOptions().props.installing).toBe(true);
    } finally {
      await act(async () => {
        current.resolve({ restartRequired: true });
        await currentPending;
      });
    }
  });

  it('attributes an error-log-only failure to logs while keeping collector health and last-known count', async () => {
    await mount(<DashboardPage />);
    mocks.errorLogs.mockRejectedValueOnce(new Error('logs offline'));
    await act(async () => {
      await refresh();
    });
    const version = () => renderer.root.findByType(VersionCard);
    expect(version().props.collectorError).toBe('');
    expect(version().props.errorLogsError).toBe('logs offline');
    expect(version().props.errorLogCount).toBe(1);
    expect(version().props.collectorStatus.marker).toBe('last-good');
    await act(async () => {
      await refresh();
    });
    expect(version().props.errorLogsError).toBe('');
  });

  it('keeps cached model count visible and exposes a failed background refresh', async () => {
    await mount(<DashboardPage />);
    const modelLink = () =>
      renderer.root.findAllByType('a').find((n) => text(n).includes('dashboard.available_models'))!;
    expect(text(modelLink())).toContain('1');
    mocks.fetchModels.mockImplementationOnce(async () => {
      mocks.models.error = 'models offline';
    });
    await act(async () => {
      await refresh();
      renderer.update(<DashboardPage />);
    });
    expect(text(modelLink())).toContain('1');
    expect(
      renderer.root
        .findAllByProps({ role: 'alert' })
        .some((n) => text(n).includes('models offline'))
    ).toBe(true);
    mocks.models.error = null;
    await act(async () => {
      renderer.update(<DashboardPage />);
    });
    expect(text(renderer.root)).not.toContain('models offline');
  });

  it('degrades available models card to dash without rendering a duplicate alert when initial model discovery has no cache', async () => {
    const retainedModels = mocks.models.models;
    const retainedCache = mocks.models.cache;
    mocks.models.models = [];
    mocks.models.cache = null as unknown as typeof retainedCache;
    mocks.models.error = 'Request failed with status code 401';
    try {
      await mount(<DashboardPage />);
      const modelCard = renderer.root
        .findAllByType('a')
        .find((n) => text(n).includes('dashboard.available_models'))!;
      expect(text(modelCard)).toContain('-');
      expect(
        renderer.root
          .findAllByProps({ role: 'alert' })
          .some((n) => text(n).includes('Request failed with status code 401'))
      ).toBe(false);
    } finally {
      mocks.models.models = retainedModels;
      mocks.models.cache = retainedCache;
      mocks.models.error = null;
    }
  });

  it('keeps store results on failure and only accepts the latest overlapping refresh', async () => {
    const { PluginStorePage } = await vi.importActual<typeof import('./plugins/PluginStorePage')>('./plugins/PluginStorePage');
    const data = { plugins: [], sources: [], sourceErrors: [], pluginsEnabled: true, pluginsDir: 'plugins' };
    mocks.pluginStore.mockResolvedValueOnce(data);
    await mount(<PluginStorePage />);
    const old = deferred<unknown>(), next = deferred<unknown>();
    mocks.pluginStore.mockReturnValueOnce(old.promise).mockReturnValueOnce(next.promise);
    let first!: Promise<unknown>, second!: Promise<unknown>;
    act(() => { first = refresh(); second = refresh(); });
    await act(async () => { next.reject(new Error('current-offline')); await second; });
    expect(text(renderer.root)).toContain('current-offline');
    await act(async () => { old.reject(new Error('stale-offline')); await first; });
    expect(text(renderer.root)).not.toContain('stale-offline');
    expect(text(renderer.root)).toContain('current-offline');
    expect(text(renderer.root)).toContain('plugin_store.sources');
    expect(text(renderer.root)).toContain('plugins');
  });

  it('releases refresh busy state when plugin mutation reconciliation supersedes a read', async () => {
    mocks.plugins.mockResolvedValueOnce(pluginData);
    await mount(<PluginsPage />);
    const old = deferred<PluginListResponse>();
    mocks.plugins.mockReturnValueOnce(old.promise);
    let pending!: Promise<unknown>;
    act(() => { pending = refresh(); });
    mocks.plugins.mockResolvedValueOnce({ ...pluginData, plugins: [{ ...pluginData.plugins[0], enabled: false }] });
    await act(async () => { await renderer.root.findByType(ToggleSwitch).props.onChange(false); });
    expect(renderer.root.findByType(ToggleSwitch).props.checked).toBe(false);
    expect(renderer.root.findAllByType('button').find(n => text(n) === 'plugin_management.refresh')!.props.disabled).toBe(false);
    await act(async () => { old.resolve(pluginData); await pending; });
    expect(renderer.root.findByType(ToggleSwitch).props.checked).toBe(false);
  });

  it('does not resurrect cleared logs when an earlier refresh finishes', async () => {
    mocks.logs.mockResolvedValueOnce({ lines: ['before-clear'] });
    await mount(<LogsPage />);
    const next = deferred<unknown>();
    mocks.logs.mockReturnValueOnce(next.promise);
    let pending!: Promise<unknown>;
    act(() => { pending = refresh(); });
    await act(async () => {
      renderer.root.findAllByType('button').find(n => text(n) === 'logs.clear_button')!.props.onClick();
      await mocks.confirmation.mock.calls[0][0].onConfirm();
    });
    expect(text(renderer.root)).not.toContain('before-clear');
    await act(async () => { next.resolve({ lines: ['stale-cleared-line'] }); await pending; });
    expect(text(renderer.root)).not.toContain('stale-cleared-line');
    expect(mocks.clearLogs).toHaveBeenCalled();
  });

  it('reconciles a completed mutation using the current candidate filter', async () => {
    const candidate = { id: 1, accountSnapshot: 'pending-account', status: 'pending', actionType: 'disable' };
    mocks.candidates.mockResolvedValue({ items: [candidate], pendingCount: 1 });
    await mount(<AccountActionCandidatesPage />);
    const mutation = deferred<unknown>();
    mocks.ignoreCandidate.mockReturnValueOnce(mutation.promise);
    let pending!: Promise<unknown>;
    act(() => { pending = renderer.root.findAllByType('button').find(n => text(n) === 'account_actions.ignore')!.props.onClick(); });
    await act(async () => {
      renderer.root.findAllByType('button').find(n => text(n) === 'account_actions.filter_all')!.props.onClick();
    });
    await act(async () => { mutation.resolve({}); await pending; });
    expect(mocks.candidates.mock.lastCall?.[2]).toBe('');
    expect(text(renderer.root)).toContain('pending-account');
  });

  it('keeps policy controls visible and busy during refresh and isolates a new manager', async () => {
    const capability = { enabled: true, configured: true, source: 'database', locked: false, envKey: 'ENV', configFileKey: 'field' };
    mocks.policy.mockResolvedValueOnce({ codexQuotaCooldown: capability, authIssueQueue: capability, authIssueAutoDisable: capability });
    await mount(<AccountProcessingPolicySection />);
    expect(renderer.root.findAllByType(ToggleSwitch).map(n => n.props.checked)).toEqual([true, true, true]);
    const next = deferred<unknown>(); mocks.policy.mockReturnValueOnce(next.promise);
    const refreshButton = renderer.root.findAllByType('button').find(n => text(n) === 'accountPolicy.refresh')!;
    let pending!: Promise<unknown>; act(() => { pending = refreshButton.props.onClick(); });
    expect(renderer.root.findAllByType(ToggleSwitch).every(n => n.props.disabled)).toBe(true);
    await act(async () => { next.reject(new Error('offline')); await pending; });
    expect(renderer.root.findAllByType(ToggleSwitch).map(n => n.props.checked)).toEqual([true, true, true]);
    expect(text(renderer.root)).toContain('offline');
    mocks.policy.mockReturnValue(new Promise(() => {})); mocks.managerBase = 'https://new-manager.test';
    await act(async () => { renderer.update(<AccountProcessingPolicySection />); });
    expect(renderer.root.findAllByType(ToggleSwitch)).toHaveLength(0);
  });

  it('does not publish a policy mutation result after switching managers', async () => {
    mocks.policy.mockReset();
    mocks.updatePolicy.mockReset();
    mocks.noop.mockClear();
    const capability = { enabled: true, configured: true, source: 'database', locked: false, envKey: 'ENV', configFileKey: 'field' };
    const policy = { codexQuotaCooldown: capability, authIssueQueue: capability, authIssueAutoDisable: capability };
    mocks.policy.mockResolvedValueOnce(policy);
    await mount(<AccountProcessingPolicySection />);

    const mutation = deferred<unknown>();
    mocks.updatePolicy.mockReturnValueOnce(mutation.promise);
    act(() => {
      renderer.root.findAllByType(ToggleSwitch)[0].props.onChange(false);
    });

    mocks.policy.mockReturnValue(new Promise(() => {}));
    mocks.managerBase = 'https://new-manager.test';
    await act(async () => {
      renderer.update(<AccountProcessingPolicySection />);
    });

    await act(async () => {
      mutation.resolve(policy);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      mocks.noop.mock.calls.some(([message]) => message === 'accountPolicy.save_success')
    ).toBe(false);
  });

  it.each(['logs', 'system', 'dashboard', 'candidates'] as const)('rejects a late %s response after a connection switch', async (kind) => {
    const old = deferred<unknown>(), next = deferred<unknown>();
    mocks.logs.mockResolvedValue({ lines: [] }); mocks.candidates.mockResolvedValue({ items: [], pendingCount: 0 });
    const api = kind === 'logs' ? mocks.logs : kind === 'candidates' ? mocks.candidates : mocks.status;
    api.mockReturnValueOnce(old.promise).mockReturnValueOnce(next.promise);
    const element = () => kind === 'logs' ? <LogsPage /> : kind === 'system' ? <SystemPage /> : kind === 'dashboard' ? <DashboardPage /> : <AccountActionCandidatesPage />;
    await mount(element());
    mocks.auth.managementKey = 'b';
    await act(async () => { renderer.update(element()); });
    await act(async () => { old.resolve(kind === 'logs' ? { lines: ['old-scope-secret'] } : kind === 'candidates' ? { items: [{ id: 1, accountSnapshot: 'old-scope-secret' }], pendingCount: 1 } : { marker: 'old-scope-secret' }); });
    expect(text(renderer.root)).not.toContain('old-scope-secret');
    await act(async () => { next.resolve(kind === 'logs' ? { lines: ['new-scope-result'] } : kind === 'candidates' ? { items: [{ id: 2, accountSnapshot: 'new-scope-result' }], pendingCount: 1 } : { marker: 'new-scope-result' }); });
    expect(text(renderer.root)).toContain('new-scope-result');
  });

  it.each(['installed', 'resource'])(
    'keeps the %s plugin mounted through pending/failure and clears it on connection change',
    async (kind) => {
      const element = kind === 'installed' ? <PluginsPage /> : <PluginResourcePage />;
      mocks.plugins.mockResolvedValueOnce(pluginData);
      await mount(element);
      const getNode = () =>
        kind === 'resource'
          ? renderer.root.findByType('iframe')
          : renderer.root.findByProps({ role: 'table' });
      const original = getNode();
      const next = deferred<PluginListResponse>();
      mocks.plugins.mockReturnValueOnce(next.promise);
      let pending!: Promise<unknown>;
      act(() => {
        pending = refresh();
      });
      expect(getNode()).toBe(original);
      await act(async () => {
        next.reject(new Error('offline'));
        await pending;
      });
      expect(getNode()).toBe(original);
      expect(text(renderer.root)).toContain('offline');
      mocks.plugins.mockReturnValueOnce(new Promise(() => {}));
      mocks.auth.managementKey = 'b';
      await act(async () => {
        renderer.update(kind === 'installed' ? <PluginsPage /> : <PluginResourcePage />);
      });
      expect(renderer.root.findAllByType(kind === 'resource' ? 'iframe' : 'table')).toHaveLength(0);
      expect(text(renderer.root)).not.toContain('Retained Plugin');
    }
  );

  it.each([
    ['logs', 'bootstrap logs offline', 'logs.empty_title'],
    ['errors', 'bootstrap errors offline', 'logs.error_logs_empty'],
  ] as const)(
    'does not render a known-empty state when %s bootstrap fails',
    async (tab, message, emptyKey) => {
      if (tab === 'errors') {
        mocks.params = new URLSearchParams('tab=errors');
        mocks.errorLogs.mockRejectedValueOnce(new Error(message));
      } else {
        mocks.logs.mockRejectedValueOnce(new Error(message));
      }

      await mount(<LogsPage />);
      expect(text(renderer.root)).toContain(message);
      expect(text(renderer.root)).not.toContain(emptyKey);
    }
  );

  it('keeps logs visible and reports auto-refresh failures', async () => {
    mocks.logs.mockResolvedValueOnce({ lines: ['poll-retained-line'], latestAfter: 1 });
    await mount(<LogsPage />);
    expect(text(renderer.root)).toContain('poll-retained-line');

    let poll: (() => void) | null = null;
    (window as unknown as { setInterval: (handler: () => void) => number }).setInterval = (
      handler
    ) => {
      poll = handler;
      return 1;
    };
    const autoRefreshToggle = renderer.root
      .findAllByType(ToggleSwitch)
      .find((node) => text(node).includes('logs.auto_refresh'));
    expect(autoRefreshToggle).toBeTruthy();
    act(() => { autoRefreshToggle!.props.onChange(true); });
    expect(poll).not.toBeNull();

    const next = deferred<unknown>();
    mocks.logs.mockReturnValueOnce(next.promise);
    act(() => { poll!(); });
    await act(async () => {
      next.reject(new Error('poll offline'));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(text(renderer.root)).toContain('poll-retained-line');
    expect(text(renderer.root)).toContain('poll offline');
  });

  it.each(['logs', 'errors'])(
    'keeps existing %s while refreshing, reports failure, and replaces successful data',
    async (tab) => {
      if (tab === 'errors') mocks.params = new URLSearchParams('tab=errors');
      mocks.logs.mockResolvedValue({ lines: ['old-visible-line'], latestAfter: 1 });
      await mount(<LogsPage />);
      const expected = tab === 'logs' ? 'old-visible-line' : 'error-retained.log';
      expect(text(renderer.root)).toContain(expected);
      mocks.requestScroll.mockClear();
      const next = deferred<unknown>();
      const api = tab === 'logs' ? mocks.logs : mocks.errorLogs;
      api.mockReturnValueOnce(next.promise);
      let pending!: Promise<unknown>;
      act(() => {
        pending = refresh();
      });
      expect(text(renderer.root)).toContain(expected);
      if (tab === 'logs') expect(mocks.requestScroll).not.toHaveBeenCalled();
      await act(async () => {
        next.reject(new Error('offline'));
        await pending;
      });
      expect(text(renderer.root)).toContain(expected);
      expect(text(renderer.root)).toContain('offline');
      api.mockResolvedValueOnce(
        tab === 'logs' ? { lines: ['new-visible-line'] } : { files: [{ name: 'new-error.log' }] }
      );
      await act(async () => {
        await refresh();
      });
      expect(text(renderer.root)).toContain(tab === 'logs' ? 'new-visible-line' : 'new-error.log');
    }
  );

  it('retains system models and database status through refresh failure', async () => {
    await mount(<SystemPage />);
    expect(text(renderer.root)).toContain('gpt-retained');
    const originalStatus = renderer.root.findByType(DatabaseStatusCard).props.status;
    const next = deferred<unknown>();
    mocks.status.mockReturnValueOnce(next.promise);
    mocks.models.loading = true;
    await act(async () => {
      renderer.update(<SystemPage />);
    });
    let pending!: Promise<unknown>;
    act(() => {
      pending = refresh();
    });
    expect(text(renderer.root)).toContain('gpt-retained');
    expect(renderer.root.findByType(DatabaseStatusCard).props.status).toBe(originalStatus);
    await act(async () => {
      next.reject(new Error('offline'));
      await pending;
    });
    expect(renderer.root.findByType(DatabaseStatusCard).props.status).toBe(originalStatus);
    expect(renderer.root.findByType(DatabaseStatusCard).props.error).toBe('offline');
  });

  it('retains dashboard counts and operational snapshots when only some endpoints fail', async () => {
    await mount(<DashboardPage />);
    const version = () => renderer.root.findByType(VersionCard);
    const collector = version().props.collectorStatus;
    expect(version().props.errorLogCount).toBe(1);
    const next = deferred<unknown>();
    mocks.status.mockReturnValueOnce(next.promise);
    mocks.providers.mockRejectedValue(new Error('providers offline'));
    mocks.errorLogs.mockRejectedValueOnce(new Error('logs offline'));
    let pending!: Promise<unknown>;
    act(() => {
      pending = refresh();
    });
    expect(version().props.collectorStatus).toBe(collector);
    expect(version().props.errorLogCount).toBe(1);
    await act(async () => {
      next.reject(new Error('collector offline'));
      await pending;
    });
    expect(version().props.collectorStatus).toBe(collector);
    expect(version().props.errorLogCount).toBe(1);
    expect(text(renderer.root)).toContain('notification.refresh_failed');
    const providerLink = renderer.root
      .findAllByType('a')
      .find((n) => text(n).includes('nav.ai_providers'));
    expect(providerLink).toBeDefined();
    expect(text(providerLink!)).toContain('5');
  });

  it('degrades SystemPage model probe 401 on manager_embedded without false admin-key error when uncached', async () => {
    const retainedModels = mocks.models.models;
    const retainedCache = mocks.models.cache;
    const retainedSessionMode = mocks.auth.sessionMode;
    mocks.auth.sessionMode = 'manager_embedded';
    mocks.models.models = [];
    mocks.models.cache = null as unknown as typeof retainedCache;
    mocks.models.error = 'Request failed with status code 401';
    mocks.fetchModels.mockRejectedValueOnce({ status: 401, message: 'Request failed with status code 401' });
    try {
      await mount(<SystemPage />);
      expect(text(renderer.root)).toContain('system_info.models_empty');
      expect(text(renderer.root)).not.toContain('usage_service_errors.invalid_admin_key');
      expect(text(renderer.root)).not.toContain('Request failed with status code 401');
    } finally {
      mocks.auth.sessionMode = retainedSessionMode;
      mocks.models.models = retainedModels;
      mocks.models.cache = retainedCache;
      mocks.models.error = null;
    }
  });

  it('retains candidates after failure and clears them on filter or manager changes', async () => {
    mocks.candidates.mockResolvedValueOnce({
      items: [
        {
          id: 1,
          accountSnapshot: 'retained-account',
          authFileName: 'retained.json',
          provider: 'codex',
          status: 'pending',
          actionType: 'disable',
          reason: 'test',
        },
      ],
      pendingCount: 1,
    });
    await mount(<AccountActionCandidatesPage />);
    const next = deferred<unknown>();
    mocks.candidates.mockReturnValueOnce(next.promise);
    const button = renderer.root.findAllByType('button').find((n) => text(n) === 'common.refresh')!;
    let pending!: Promise<unknown>;
    act(() => {
      pending = button.props.onClick();
    });
    expect(text(renderer.root)).toContain('retained-account');
    await act(async () => {
      next.reject(new Error('offline'));
      await pending;
    });
    expect(text(renderer.root)).toContain('retained-account');
    expect(text(renderer.root)).toContain('offline');
    mocks.candidates.mockReturnValue(new Promise(() => {}));
    act(() => {
      renderer.root
        .findAllByType('button')
        .find((n) => text(n) === 'account_actions.filter_all')!
        .props.onClick();
    });
    expect(text(renderer.root)).not.toContain('retained-account');
  });
});
