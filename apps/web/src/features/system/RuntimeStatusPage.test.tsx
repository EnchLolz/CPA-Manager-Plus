import { StrictMode, useEffect, type ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PublicApiError, type PublicApiClient } from '@/fullweb/publicApi';
import i18n from '@/i18n';
import { RuntimeStatusPage, type RuntimeStatusResponse } from './RuntimeStatusPage';
import { DatabaseMaintenanceProvider } from '@/components/common/DatabaseMaintenanceContext';
import { triggerHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { RouteActivityContext } from '@/router/routeActivity';
import { apiKeysApi } from '@/services/api/apiKeys';
import { configApi } from '@/services/api/config';
import { modelsApi } from '@/services/api/models';
import { usageServiceApi } from '@/services/api/usageService';
import { buildSwrScopeKey, clearSwrCache, readSwrSnapshot } from '@/services/cache/swrCache';
import { memoryStorage } from './cpaUpdateTestFixtures';
import { useAuthStore, useConfigStore, useModelsStore, useNotificationStore } from '@/stores';
import type { Config } from '@/types';
import { CACHE_EXPIRY_MS } from '@/utils/constants';
import type { ModelInfo } from '@/utils/models';
const availabilityMock = vi.hoisted(() => ({
  managerServiceAvailable: false,
  managerServiceBase: '',
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => availabilityMock,
}));

const DIGEST = 'sha256:' + 'd'.repeat(64);

function embeddedStatus() {
  return {
    mode: 'embedded' as const,
    status: 'healthy',
    observedAt: '2026-11-09T00:00:00Z',
    manager: { state: 'ready' },
    gateway: {
      state: 'online',
      ready: true,
      artifactId: DIGEST,
      capabilities: ['restart', 'stop'],
    },
  };
}

// The web app targets ES2020. Keep response timing controlled by each test.
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((onResolve, onReject) => {
    resolve = onResolve;
    reject = onReject;
  });
  return { promise, resolve, reject };
}

function InitialConfigLoad({ children }: { children: ReactNode }) {
  const fetchConfig = useConfigStore((state) => state.fetchConfig);
  useEffect(() => {
    void fetchConfig().catch(() => {});
  }, [fetchConfig]);
  return children;
}

describe('RuntimeStatusPage artifact origin display', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    await i18n.changeLanguage('zh-CN');
    availabilityMock.managerServiceAvailable = false;
    availabilityMock.managerServiceBase = '';
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      setInterval,
      clearInterval,
      location: { hash: '', search: '' },
    });
    vi.stubGlobal('document', {
      visibilityState: 'visible',
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    // Unmounting cancels the poll, but a refresh that is already awaiting its
    // reads still settles its state later; flush it before the stubbed globals
    // (window, document) go away, so it cannot run against a bare test context.
    await act(async () => {});
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function mount(client: PublicApiClient) {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <RuntimeStatusPage client={client} credential="admin-secret" />
        </MemoryRouter>
      );
      await Promise.resolve();
      await Promise.resolve();
    });
  }

  it.each([
    [
      'bundled',
      {
        schemaVersion: 1,
        pinned: { version: '8.1.29', artifactId: DIGEST },
        active: { artifactId: DIGEST, origin: 'bundled' },
        required: false,
        operation: null,
        cdnPresets: [],
      },
      'runtime_status.engine_source_bundled',
    ],
    [
      'acquired',
      {
        schemaVersion: 1,
        pinned: { version: '8.1.29', artifactId: DIGEST },
        active: { artifactId: DIGEST, origin: 'acquired' },
        required: false,
        operation: null,
        cdnPresets: [],
      },
      'runtime_status.engine_source_acquired',
    ],
    [
      'required',
      {
        schemaVersion: 1,
        pinned: { version: '8.1.29', artifactId: DIGEST },
        active: null,
        required: true,
        operation: null,
        cdnPresets: [],
      },
      'runtime_status.engine_source_required',
    ],
  ])(
    'renders engine version source for %s artifact state',
    async (_label, artifactPayload, key) => {
      const client: PublicApiClient = {
        get: vi.fn(async (resource: string) => {
          if (resource === 'runtime/status') return embeddedStatus();
          if (resource === 'runtime/artifact') return artifactPayload;
          throw new Error(`unexpected resource ${resource}`);
        }) as PublicApiClient['get'],
        post: vi.fn(),
        put: vi.fn(),
      };

      await mount(client);

      expect(client.get).toHaveBeenCalledWith('runtime/status', {
        kind: 'admin',
        value: 'admin-secret',
      });
      expect(client.get).toHaveBeenCalledWith('runtime/artifact', {
        kind: 'admin',
        value: 'admin-secret',
      });
      const valueNode = renderer!.root.findByProps({
        'data-testid': 'runtime-status-engine-source-value',
      });
      // The value is named by the console catalog, so the test asserts the state is
      // translated rather than pinning one wording of one language.
      expect(valueNode.props.children).toBe(i18n.t(key, { lng: 'zh-CN' }));
    }
  );

  it('only requests an artifact for a current embedded observation, including across polls', async () => {
    let external = true;
    const get = vi.fn(async (resource: string) => {
      if (resource === 'runtime/status') {
        return external
          ? { ...embeddedStatus(), mode: 'external', gateway: { state: 'ready' } }
          : embeddedStatus();
      }
      if (resource === 'runtime/artifact') {
        return {
          schemaVersion: 1,
          required: false,
          active: { artifactId: DIGEST, origin: 'bundled' },
        };
      }
      throw new Error(`unexpected resource ${resource}`);
    });
    await mount({ get: get as PublicApiClient['get'], post: vi.fn(), put: vi.fn() });
    const poll = async () => {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(30_000);
      });
    };
    await poll();
    expect(get.mock.calls.map(([path]) => path)).toEqual(['runtime/status', 'runtime/status']);
    external = false;
    await poll();
    const source = renderer!.root.findByProps({
      'data-testid': 'runtime-status-engine-source-value',
    });
    expect(source.props.children).toBe(i18n.t('runtime_status.engine_source_bundled'));
    external = true;
    await poll();
    expect(get.mock.calls.filter(([path]) => path === 'runtime/artifact')).toHaveLength(1);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-cpa-version' })
    ).toBeTruthy();
  });

  it('does not report a last-known External gateway as reachable after a failed observation', async () => {
    const gateway = { state: 'ready', ready: true, version: '8.1.29', versionSupport: 'supported' };
    const client: PublicApiClient = {
      get: vi
        .fn()
        .mockResolvedValueOnce({ ...embeddedStatus(), mode: 'external', status: 'ready', gateway })
        .mockResolvedValueOnce({
          mode: 'external',
          status: 'unknown',
          manager: { state: 'ready' },
          lastKnown: gateway,
        }),
      post: vi.fn(),
      put: vi.fn(),
    };
    await mount(client);
    const gatewayState = () =>
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children;
    expect(gatewayState()).toBe(i18n.t('runtime_status.management_reachable'));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(gatewayState()).toBe(i18n.t('runtime_status.unknown'));
    expect(JSON.stringify(renderer!.toJSON())).not.toContain(
      i18n.t('runtime_status.writes_allowed')
    );
  });

  it('shows nothing extra on unsupported_platform and does not break the page when runtime/artifact fails', async () => {
    const unsupportedClient: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') {
          throw new PublicApiError('http', 409, undefined, 'unsupported_platform');
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(unsupportedClient);

    expect(renderer!.root.findByProps({ 'data-testid': 'runtime-status-page' })).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-engine-source' })
    ).toHaveLength(0);

    const failingClient: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        throw new PublicApiError('network');
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(failingClient);

    expect(renderer!.root.findByProps({ 'data-testid': 'runtime-status-page' })).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-engine-source' })
    ).toHaveLength(0);
    expect(JSON.stringify(renderer!.toJSON())).toContain('healthy');
  });
  it('loads usage with the prop credential after discovery without repeating runtime reads', async () => {
    const getStatusSpy = vi
      .spyOn(usageServiceApi, 'getStatus')
      .mockResolvedValue({ service: 'ok', events: 12, deadLetters: 0 });
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);

    availabilityMock.managerServiceAvailable = true;
    availabilityMock.managerServiceBase = 'https://manager.test';
    await act(async () => {
      renderer!.update(
        <MemoryRouter>
          <RuntimeStatusPage client={client} credential="admin-secret" />
        </MemoryRouter>
      );
    });
    expect(vi.mocked(client.get).mock.calls.map(([path]) => path)).toEqual([
      'runtime/status',
      'runtime/artifact',
    ]);
    expect(getStatusSpy).toHaveBeenCalledWith('https://manager.test', 'admin-secret');
    getStatusSpy.mockRestore();
  });
  it('copies diagnostic snapshot through copyToClipboard fallback when navigator.clipboard is unavailable', async () => {
    const execCommand = vi.fn(() => true);
    const textarea = {
      value: '',
      style: {} as Record<string, string>,
      setAttribute: vi.fn(),
      focus: vi.fn(),
      select: vi.fn(),
      setSelectionRange: vi.fn(),
      remove: vi.fn(),
    };
    vi.stubGlobal('navigator', {});
    vi.stubGlobal('document', {
      createElement: vi.fn(() => textarea),
      body: { appendChild: vi.fn(), removeChild: vi.fn() },
      execCommand,
    });
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);
    const copyButton = renderer!.root.findByProps({
      'data-testid': 'runtime-copy-snapshot-btn',
    });
    await act(async () => {
      await copyButton.props.onClick({ preventDefault: vi.fn(), stopPropagation: vi.fn() });
    });

    expect(execCommand).toHaveBeenCalledWith('copy');
    expect(textarea.value).toContain('healthy');

    const summaries = renderer!.root.findAllByType('summary');
    for (const summary of summaries) {
      expect(summary.findAllByProps({ 'data-testid': 'runtime-copy-snapshot-btn' })).toHaveLength(
        0
      );
    }
  });

  it('does not assume an embedded runtime on a cold network failure', async () => {
    const get = vi
      .fn()
      .mockRejectedValueOnce(new PublicApiError('network'))
      .mockResolvedValue({ ...embeddedStatus(), mode: 'external', status: 'ready' });
    const client = { get, put: vi.fn(), post: vi.fn() };
    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <RuntimeStatusPage client={client} credential="cold-network" />
        </MemoryRouter>
      );
    });
    const mode = () =>
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-mode' }).props.children;
    expect(mode()).toBe(i18n.t('runtime_status.unknown'));
    expect(renderer!.root.findAllByProps({ className: 'runtime-mode-chip' })).toHaveLength(0);
    expect(JSON.stringify(renderer!.toJSON())).not.toContain('runtime-gateway-action-footer');
    expect(JSON.stringify(renderer!.toJSON())).not.toContain(
      i18n.t('runtime_status.mode_embedded')
    );
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-recovery' })
    ).toHaveLength(0);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(mode()).toBe(i18n.t('runtime_status.mode_external'));
    expect(get.mock.calls.map(([path]) => path)).toEqual(['runtime/status', 'runtime/status']);
  });

  it('keeps a failed poll unknown on remount while the next observation is pending', async () => {
    const healthy = { ...embeddedStatus(), mode: 'external', status: 'ready' };
    const get = vi
      .fn()
      .mockResolvedValueOnce(healthy)
      .mockRejectedValueOnce(new PublicApiError('network'))
      .mockImplementationOnce(() => new Promise(() => {}));
    const client = { get, post: vi.fn(), put: vi.fn() };
    await mount(client);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown'));
    expect(JSON.stringify(renderer!.toJSON())).not.toContain(
      i18n.t('runtime_status.management_reachable')
    );
  });

  it('drops late status results after a credential change or unmount', async () => {
    const unauthorized = vi.fn();
    let rejectOld!: (err: unknown) => void;
    let resolveNew!: (value: unknown) => void;
    const get = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise((_, reject) => {
            rejectOld = reject;
          })
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveNew = resolve;
          })
      );
    const client = { get, post: vi.fn(), put: vi.fn() };
    const page = (key: string) => (
      <MemoryRouter>
        <RuntimeStatusPage client={client} credential={key} onUnauthorized={unauthorized} />
      </MemoryRouter>
    );
    await act(async () => {
      renderer = create(page('old'));
    });
    await act(async () => {
      renderer!.update(page('new'));
    });
    await act(async () => {
      rejectOld(new PublicApiError('authentication'));
    });
    expect(unauthorized).not.toHaveBeenCalled();
    await act(async () => {
      renderer!.unmount();
      renderer = undefined;
    });
    await act(async () => {
      resolveNew(embeddedStatus());
    });
    expect(get.mock.calls.map(([path]) => path)).toEqual(['runtime/status', 'runtime/status']);
  });

  it('recovers after StrictMode cleanup without polling again on a short hot-route return', async () => {
    availabilityMock.managerServiceAvailable = true;
    availabilityMock.managerServiceBase = 'https://manager.test';
    const usage = vi.spyOn(usageServiceApi, 'getStatus').mockRejectedValue(new Error('offline'));
    const client = {
      get: vi.fn().mockResolvedValue({ ...embeddedStatus(), mode: 'external', status: 'ready' }),
      post: vi.fn(),
      put: vi.fn(),
    };
    const page = (active: boolean) => (
      <StrictMode>
        <MemoryRouter>
          <RouteActivityContext.Provider value={active}>
            <RuntimeStatusPage client={client} credential="strict-mode" />
          </RouteActivityContext.Provider>
        </MemoryRouter>
      </StrictMode>
    );
    try {
      await act(async () => {
        renderer = create(page(true));
      });
      expect(
        renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
      ).toBe(i18n.t('runtime_status.management_reachable'));
      const before = usage.mock.calls.length;
      expect(before).toBeGreaterThan(0);
      await act(async () => {
        renderer!.update(page(false));
      });
      await act(async () => {
        renderer!.update(page(true));
      });
      expect(usage).toHaveBeenCalledTimes(before);
    } finally {
      usage.mockRestore();
    }
  });

  it('skips fetching models in non-embedded mode when apiKeys list is empty and no modelManagerCredential exists', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    vi.stubGlobal('localStorage', memoryStorage());
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: 'https://cpa.example/v0/management',
      sessionMode: 'external_panel',
      managementKey: 'direct-key',
    });
    useConfigStore.setState({ config: { apiKeys: [] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    const apiKeysSpy = vi.spyOn(apiKeysApi, 'list').mockResolvedValue([]);
    const fetchModelsSpy = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(apiKeysSpy).toHaveBeenCalledTimes(1);
      expect(fetchModelsSpy).not.toHaveBeenCalled();
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      apiKeysSpy.mockRestore();
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  it('tolerates apiKeysApi.list() failure in both embedded and external modes', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    vi.stubGlobal('localStorage', memoryStorage());
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: '/console/api/v2/cpamp',
      sessionMode: 'manager_embedded',
      managementKey: 'admin-secret',
    });
    useConfigStore.setState({ config: { apiKeys: [] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    const apiKeysSpy = vi.spyOn(apiKeysApi, 'list').mockRejectedValue(new Error('list failed'));
    const fetchModelsSpy = vi
      .spyOn(modelsApi, 'fetchModels')
      .mockResolvedValue([{ name: 'fallback-embedded-model' }]);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(apiKeysSpy).not.toHaveBeenCalled();
      expect(fetchModelsSpy).toHaveBeenCalledWith('/console/api/v2/cpamp', undefined, {
        Authorization: 'Bearer admin-secret',
      });
      expect(JSON.stringify(renderer!.toJSON())).toContain('fallback-embedded-model');

      fetchModelsSpy.mockClear();
      apiKeysSpy.mockClear();
      useAuthStore.setState({
        connectionStatus: 'connected',
        apiBase: 'https://cpa.example/v0/management',
        sessionMode: 'external_panel',
        managementKey: 'direct-key',
      });
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(apiKeysSpy).toHaveBeenCalledTimes(1);
      expect(fetchModelsSpy).not.toHaveBeenCalled();
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      apiKeysSpy.mockRestore();
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  it('ignores stale refreshModels(false) once manual refreshModels(true) has started and keeps forced models', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    vi.stubGlobal('localStorage', memoryStorage());
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: 'https://cpa.example/v0/management',
      sessionMode: 'external_panel',
      managementKey: 'direct-key',
    });
    useConfigStore.setState({ config: { apiKeys: [] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    let resolveInitialList!: (value: string[]) => void;
    const apiKeysSpy = vi
      .spyOn(apiKeysApi, 'list')
      .mockImplementationOnce(
        () =>
          new Promise<string[]>((resolve) => {
            resolveInitialList = resolve;
          })
      )
      .mockResolvedValueOnce(['sk-manual']);
    const fetchModelsSpy = vi
      .spyOn(modelsApi, 'fetchModels')
      .mockResolvedValue([{ name: 'forced-model' }]);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      expect(apiKeysSpy).toHaveBeenCalledTimes(1);
      expect(fetchModelsSpy).not.toHaveBeenCalled();

      // Trigger manual refreshModels(true) while initial refreshModels(false) is still awaiting apiKeysApi.list()
      const modelsCard = renderer!.root.findByProps({ 'data-testid': 'runtime-models-card' });
      const refreshBtn = modelsCard.findByProps({ 'data-testid': 'runtime-models-refresh-btn' });
      await act(async () => {
        refreshBtn.props.onClick();
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(apiKeysSpy).toHaveBeenCalledTimes(2);
      expect(fetchModelsSpy).toHaveBeenCalledTimes(1);
      expect(fetchModelsSpy).toHaveBeenCalledWith(
        'https://cpa.example/v0/management',
        'sk-manual',
        {}
      );
      expect(JSON.stringify(renderer!.toJSON())).toContain('forced-model');

      // The manual intent now owns publication, so the old key lookup cannot issue a GET.
      await act(async () => {
        resolveInitialList(['sk-stale']);
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(fetchModelsSpy).toHaveBeenCalledTimes(1);
      expect(useModelsStore.getState().models.map((m) => m.name)).toEqual(['forced-model']);
      expect(JSON.stringify(renderer!.toJSON())).toContain('forced-model');
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      apiKeysSpy.mockRestore();
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  it('localizes 503 gateway pending configuration errors and avoids refetching when config.apiKeys keeps identical values', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    vi.stubGlobal('localStorage', memoryStorage());
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: '/console/api/v2/cpamp',
      sessionMode: 'manager_embedded',
      managementKey: 'admin-secret',
    });
    useConfigStore.setState({ config: { apiKeys: ['sk-same'] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    const pending503 = Object.assign(new Error('Request failed with status code 503'), {
      isAxiosError: true,
      response: {
        status: 503,
        data: { error: 'gateway pending configuration' },
      },
    });
    const fetchModelsSpy = vi.spyOn(modelsApi, 'fetchModels').mockRejectedValue(pending503);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(fetchModelsSpy).toHaveBeenCalledTimes(1);
      const modelsCard = renderer!.root.findByProps({ 'data-testid': 'runtime-models-card' });
      const errorBox = modelsCard.findByProps({ className: 'error-box' });
      expect(errorBox.props.children).toBe(
        i18n.t('system_info.models_gateway_pending', { lng: 'zh-CN' })
      );

      // Updating config with a new array holding identical keys must not trigger another fetchModels call
      await act(async () => {
        useConfigStore.setState({ config: { apiKeys: [' sk-same '] } as never });
        await Promise.resolve();
      });
      expect(fetchModelsSpy).toHaveBeenCalledTimes(1);
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  it('surfaces gateway version, recovery state, copyable artifact digest, and places anomaly banner before hero cards', async () => {
    const execCommand = vi.fn(() => true);
    const textarea = {
      value: '',
      style: {} as Record<string, string>,
      setAttribute: vi.fn(),
      focus: vi.fn(),
      select: vi.fn(),
      setSelectionRange: vi.fn(),
      remove: vi.fn(),
    };
    vi.stubGlobal('navigator', {});
    vi.stubGlobal('document', {
      visibilityState: 'visible',
      createElement: vi.fn(() => textarea),
      body: { appendChild: vi.fn(), removeChild: vi.fn() },
      execCommand,
    });

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            mode: 'embedded' as const,
            status: 'degraded',
            observedAt: '2026-11-19T11:20:14Z',
            manager: { state: 'ready' },
            gateway: {
              identity: 'embedded-default',
              protocolVersion: 'v1',
              state: 'starting',
              ready: false,
              version: '8.0.78',
              artifactId: DIGEST,
              capabilities: ['restart', 'stop'],
              recovery: { state: 'armed', attemptsRemaining: 3 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-version' }).props.children
    ).toBe('v8.0.78');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-recovery' }).props.children
    ).toBe(i18n.t('runtime_status.recovery_armed', { lng: 'zh-CN', count: 3 }));

    // Anomaly banner is promoted above the hero lifecycle cards
    const pageChildren = renderer!.root.findByProps({
      'data-testid': 'runtime-status-page',
    }).children;
    const anomalyIndex = pageChildren.findIndex(
      (child) =>
        typeof child !== 'string' &&
        String(child.props.className ?? '').includes('runtime-status-anomaly')
    );
    const heroIndex = pageChildren.findIndex(
      (child) => typeof child !== 'string' && child.props.className === 'runtime-status-cards'
    );
    expect(anomalyIndex).toBeGreaterThan(-1);
    expect(heroIndex).toBeGreaterThan(anomalyIndex);

    // Clicking abbreviated artifact digest copies full sha256 digest
    const digestBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-artifact-digest-btn' });
    await act(async () => {
      await digestBtn.props.onClick();
    });
    expect(execCommand).toHaveBeenCalledWith('copy');
    expect(textarea.value).toBe(DIGEST);
  });

  it('filters available models and copies model ID on chip click', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    const execCommand = vi.fn(() => true);
    const textarea = {
      value: '',
      style: {} as Record<string, string>,
      setAttribute: vi.fn(),
      focus: vi.fn(),
      select: vi.fn(),
      setSelectionRange: vi.fn(),
      remove: vi.fn(),
    };
    vi.stubGlobal('localStorage', memoryStorage());
    vi.stubGlobal('navigator', {});
    vi.stubGlobal('document', {
      visibilityState: 'visible',
      createElement: vi.fn(() => textarea),
      body: { appendChild: vi.fn(), removeChild: vi.fn() },
      execCommand,
    });
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: '/console/api/v2/cpamp',
      sessionMode: 'manager_embedded',
      managementKey: 'admin-secret',
    });
    useConfigStore.setState({ config: { apiKeys: ['sk-test'] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    const fetchModelsSpy = vi
      .spyOn(modelsApi, 'fetchModels')
      .mockResolvedValue([{ name: 'gpt-6.1-terra' }, { name: 'claude-sonnet-4-5' }]);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      const toggleBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-models-toggle-btn' });
      await act(async () => {
        toggleBtn.props.onClick();
      });

      const filterInput = renderer!.root.findByProps({
        'data-testid': 'runtime-models-filter-input',
      });
      await act(async () => {
        filterInput.props.onChange({ target: { value: 'claude' } });
      });

      const chips = renderer!.root.findAllByProps({ 'data-testid': 'runtime-model-chip' });
      expect(chips).toHaveLength(1);
      expect(chips[0].props.title).toBe('claude-sonnet-4-5');

      await act(async () => {
        await chips[0].props.onClick();
      });
      expect(execCommand).toHaveBeenCalledWith('copy');
      expect(textarea.value).toBe('claude-sonnet-4-5');
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  it('triggers upstream model refresh and reloads models list on sync button click', async () => {
    const prevAuth = {
      connectionStatus: useAuthStore.getState().connectionStatus,
      apiBase: useAuthStore.getState().apiBase,
      sessionMode: useAuthStore.getState().sessionMode,
      managementKey: useAuthStore.getState().managementKey,
    };
    const prevConfig = useConfigStore.getState().config;

    vi.stubGlobal('localStorage', memoryStorage());
    useAuthStore.setState({
      connectionStatus: 'connected',
      apiBase: '/console/api/v2/cpamp',
      sessionMode: 'manager_embedded',
      managementKey: 'admin-secret',
    });
    useConfigStore.setState({ config: { apiKeys: ['sk-test'] } as never });
    useModelsStore.getState().clearCache();
    useModelsStore.setState({ models: [], loading: false, error: null, cache: null });

    const refreshUpstreamSpy = vi
      .spyOn(modelsApi, 'refreshUpstreamModels')
      .mockResolvedValue({ status: 'ok' });
    const fetchModelsSpy = vi
      .spyOn(modelsApi, 'fetchModels')
      .mockResolvedValueOnce([{ name: 'gpt-old' }])
      .mockResolvedValueOnce([{ name: 'gpt-old' }, { name: 'gpt-new-upstream' }]);

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    try {
      await mount(client);
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      const syncBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-models-sync-btn' });
      await act(async () => {
        await syncBtn.props.onClick();
      });

      expect(refreshUpstreamSpy).toHaveBeenCalledWith('/console/api/v2/cpamp', 'admin-secret');
      expect(fetchModelsSpy).toHaveBeenCalledTimes(2);
      expect(useModelsStore.getState().models.map((m) => m.name)).toContain('gpt-new-upstream');
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      refreshUpstreamSpy.mockRestore();
      fetchModelsSpy.mockRestore();
      useModelsStore.getState().clearCache();
      useModelsStore.setState({ models: [], loading: false, error: null, cache: null });
      useConfigStore.setState({ config: prevConfig });
      useAuthStore.setState(prevAuth);
    }
  });

  describe('initial model read coordination', () => {
    const base = '/console/api/v2/cpamp';
    const managementKey = 'admin-secret';
    let restoreStores: () => void;

    beforeEach(() => {
      const { apiBase, connectionStatus, sessionMode, managementKey: key, isAuthenticated } = useAuthStore.getState();
      const { config, loading, error } = useConfigStore.getState();
      restoreStores = () => {
        clearSwrCache();
        useModelsStore.getState().clearCache();
        useConfigStore.getState().clearCache();
        useConfigStore.setState({ config, loading, error });
        useAuthStore.setState({ apiBase, connectionStatus, sessionMode, managementKey: key, isAuthenticated });
        useNotificationStore.getState().clearAll();
      };
      vi.stubGlobal('localStorage', memoryStorage());
      clearSwrCache();
      useConfigStore.getState().clearCache();
      useModelsStore.getState().clearCache();
      useNotificationStore.getState().clearAll();
      useAuthStore.setState({
        apiBase: base,
        connectionStatus: 'connected',
        sessionMode: 'manager_embedded',
        managementKey,
        isAuthenticated: true,
      });
    });

    afterEach(async () => {
      if (renderer) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
      }
      restoreStores();
      vi.restoreAllMocks();
    });

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        throw new PublicApiError('network');
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    async function renderModels(active = true, withInitialConfig = false) {
      const page = <RuntimeStatusPage client={client} />;
      const tree = (
        <MemoryRouter>
          <RouteActivityContext.Provider value={active}>
            {withInitialConfig ? <InitialConfigLoad>{page}</InitialConfigLoad> : page}
          </RouteActivityContext.Provider>
        </MemoryRouter>
      );
      await act(async () => {
        if (renderer) renderer.update(tree);
        else renderer = create(tree);
      });
    }

    const modelsButton = (action: 'refresh' | 'sync' | 'toggle') =>
      renderer!.root.findByProps({ 'data-testid': `runtime-models-${action}-btn` });

    it.each(['success', 'failure'] as const)(
      'coalesces card and header refresh while the parent loads config (%s)',
      async (outcome) => {
        const configRead = deferred<Config>();
        const modelRead = deferred<ModelInfo[]>();
        const apiKey = outcome === 'success' ? 'sk-config' : '';
        const previousModels = [{ name: 'same-scope-model' }];
        useModelsStore.setState({
          models: previousModels,
          cache: { data: previousModels, timestamp: Date.now(), apiBase: base, apiKey: '', managementKey },
        });
        const getConfig = vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
        const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockReturnValue(modelRead.promise);

        await renderModels(true, true);
        expect(getConfig).toHaveBeenCalledTimes(1);
        expect(fetchModels).not.toHaveBeenCalled();
        let headerDone = false;
        let headerRefresh!: Promise<void>;
        await act(async () => {
          modelsButton('toggle').props.onClick();
          modelsButton('refresh').props.onClick();
          modelsButton('refresh').props.onClick();
          headerRefresh = triggerHeaderRefresh().then(() => {
            headerDone = true;
          });
        });
        expect(headerDone).toBe(false);
        expect(fetchModels).not.toHaveBeenCalled();

        await act(async () => {
          if (outcome === 'success') configRead.resolve({ apiKeys: [apiKey] });
          else configRead.reject(new Error('Initial configuration unavailable'));
        });
        expect(fetchModels).toHaveBeenCalledExactlyOnceWith(
          base,
          apiKey || undefined,
          { Authorization: `Bearer ${managementKey}` }
        );
        expect(headerDone).toBe(false);
        expect(JSON.stringify(renderer!.toJSON())).toContain('same-scope-model');

        await act(async () => {
          modelRead.resolve([]);
          await headerRefresh;
        });
        expect(headerDone).toBe(true);
        expect(JSON.stringify(renderer!.toJSON())).not.toContain('same-scope-model');
        expect(JSON.stringify(renderer!.toJSON())).toContain(i18n.t('system_info.models_empty'));

        await renderModels(false, true);
        await renderModels(true, true);
        expect(fetchModels).toHaveBeenCalledTimes(1);
        expect(useModelsStore.getState().cache?.data).toEqual([]);
      }
    );

    it('does not wait indefinitely when mounted without a config loader', async () => {
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([{ name: 'standalone-model' }]);
      await renderModels();
      expect(fetchModels).toHaveBeenCalledTimes(1);
      expect(JSON.stringify(renderer!.toJSON())).toContain('standalone-model');
    });

    it('finishes warm sync after an ordinary refresh and route re-entry during POST', async () => {
      const sync = deferred<{ status: string }>();
      const refreshUpstream = vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(sync.promise);
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'first-model' }])
        .mockResolvedValueOnce([{ name: 'reloaded-model' }])
        .mockResolvedValueOnce([{ name: 'synced-model' }]);
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
      await renderModels();

      await act(async () => modelsButton('sync').props.onClick());
      expect(refreshUpstream).toHaveBeenCalledExactlyOnceWith(base, managementKey);
      expect(fetchModels).toHaveBeenCalledTimes(1);
      expect(modelsButton('sync').props.loading).toBe(true);

      await act(async () => triggerHeaderRefresh());
      await renderModels(false);
      await renderModels(true);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(modelsButton('sync').props.loading).toBe(true);

      await act(async () => { sync.resolve({ status: 'ok' }); });
      expect(fetchModels).toHaveBeenCalledTimes(3);
      expect(fetchModels).toHaveBeenLastCalledWith(base, 'sk-current', {
        Authorization: `Bearer ${managementKey}`,
      });
      expect(modelsButton('sync').props.loading).toBe(false);
      expect(modelsButton('toggle').props['aria-expanded']).toBe(true);
      expect(JSON.stringify(renderer!.toJSON())).toContain('synced-model');
      expect(useNotificationStore.getState().notifications).toMatchObject([
        { type: 'success', message: i18n.t('system_info.models_sync_upstream_success', { count: 1 }) },
      ]);
    });

    it.each(['post-first', 'config-first', 'config-failure'] as const)(
      'shares one cold sync read with the header across route changes (%s)',
      async (order) => {
        const initial = deferred<Config>();
        const config = deferred<Config>();
        const post = deferred<unknown>();
        const read = deferred<ModelInfo[]>();
        const getConfig = vi.spyOn(configApi, 'getConfig')
          .mockReturnValueOnce(initial.promise)
          .mockReturnValueOnce(config.promise);
        vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
        const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockReturnValue(read.promise);
        await renderModels(true, true);
        expect(modelsButton('sync').props.disabled).toBe(false);
        await act(async () => modelsButton('sync').props.onClick());
        if (order !== 'config-first') await act(async () => post.resolve({}));
        expect(fetchModels).not.toHaveBeenCalled();

        let headerState: 'pending' | 'resolved' | 'rejected' = 'pending';
        let configRejection: unknown;
        await act(async () => {
          // Same order as MainLayout.handleRefreshAll, superseding the initial config request.
          void useConfigStore
            .getState()
            .fetchConfig(undefined, true)
            .catch((err: unknown) => {
              configRejection = err;
            });
          void triggerHeaderRefresh().then(
            () => {
              headerState = 'resolved';
            },
            () => {
              headerState = 'rejected';
            }
          );
          initial.resolve({ apiKeys: ['sk-initial'] });
        });
        await renderModels(false, true);
        expect(fetchModels).not.toHaveBeenCalled();
        await act(async () => {
          if (order === 'config-failure') config.reject(new Error('config unavailable'));
          else config.resolve({ apiKeys: ['sk-current'] });
        });
        if (order === 'config-failure') {
          expect(configRejection).toMatchObject({ message: 'config unavailable' });
        } else {
          expect(configRejection).toBeUndefined();
        }
        if (order === 'config-first') {
          expect(fetchModels).not.toHaveBeenCalled();
          await act(async () => post.resolve({}));
        }
        await renderModels(true, true);
        expect(getConfig).toHaveBeenCalledTimes(2);
        expect(fetchModels).toHaveBeenCalledExactlyOnceWith(
          base, order === 'config-failure' ? undefined : 'sk-current', { Authorization: `Bearer ${managementKey}` }
        );
        expect(headerState).toBe('pending');
        expect(modelsButton('sync').props.loading).toBe(true);
        expect(useNotificationStore.getState().notifications).toEqual([]);
        await act(async () => read.resolve([]));
        expect(headerState).toBe('resolved');
        expect(fetchModels).toHaveBeenCalledTimes(1);
        expect(modelsButton('sync').props.loading).toBe(false);
        expect(useNotificationStore.getState().notifications).toMatchObject([
          { type: 'success', message: i18n.t('system_info.models_sync_upstream_success', { count: 0 }) },
        ]);
      }
    );

    it.each(['same', 'changed', 'failed'] as const)(
      'holds the sync result until global refresh resolves the current key and read (%s)',
      async (outcome) => {
        const config = deferred<Config>();
        const read = deferred<ModelInfo[]>();
        const replacement = deferred<ModelInfo[]>();
        const getConfig = vi.spyOn(configApi, 'getConfig').mockReturnValue(config.promise);
        useConfigStore.setState({ config: { apiKeys: ['sk-current'] } });
        vi.spyOn(modelsApi, 'refreshUpstreamModels').mockResolvedValue({});
        const fetchModels = vi.spyOn(modelsApi, 'fetchModels')
          .mockResolvedValueOnce([{ name: 'previous' }])
          .mockReturnValueOnce(read.promise)
          .mockReturnValueOnce(replacement.promise);
        await renderModels();
        await act(async () => modelsButton('sync').props.onClick());
        expect(fetchModels).toHaveBeenCalledTimes(2);
        await renderModels(false);
        await renderModels(true);
        let header: 'pending' | 'done' | 'failed' = 'pending';
        let headerError: unknown;
        await act(async () => {
          void useConfigStore.getState().fetchConfig(undefined, true);
          void triggerHeaderRefresh().then(
            () => {
              header = 'done';
            },
            (err: unknown) => {
              header = 'failed';
              headerError = err;
            }
          );
        });
        expect(fetchModels).toHaveBeenCalledTimes(2);
        await act(async () => {
          if (outcome === 'failed') read.reject(new Error('read unavailable'));
          else read.resolve([{ name: 'one' }, { name: 'two' }]);
        });
        expect(header).toBe('pending');
        expect(modelsButton('sync').props.loading).toBe(true);
        expect(useNotificationStore.getState().notifications).toEqual([]);
        await act(async () => config.resolve({ apiKeys: [outcome === 'changed' ? 'sk-new' : 'sk-current'] }));
        if (outcome === 'changed') {
          expect(fetchModels).toHaveBeenLastCalledWith(base, 'sk-new', { Authorization: `Bearer ${managementKey}` });
          expect(header).toBe('pending');
          expect(useNotificationStore.getState().notifications).toEqual([]);
          await act(async () => replacement.resolve([{ name: 'replacement' }]));
          expect(JSON.stringify(renderer!.toJSON())).toContain('replacement');
        }
        expect(getConfig).toHaveBeenCalledTimes(1);
        expect(fetchModels).toHaveBeenCalledTimes(outcome === 'changed' ? 3 : 2);
        expect(modelsButton('sync').props.loading).toBe(false);
        expect(header).toBe(outcome === 'failed' ? 'failed' : 'done');
        if (outcome === 'failed') {
          expect(headerError).toBeInstanceOf(Error);
          if (headerError instanceof Error) {
            expect(headerError.message).toBe(i18n.t('system_info.models_error'));
          }
          expect(JSON.stringify(renderer!.toJSON())).toContain('previous');
          expect(JSON.stringify(renderer!.toJSON())).toContain('read unavailable');
          expect(useNotificationStore.getState().notifications).toMatchObject([
            { type: 'error', message: i18n.t('system_info.models_error') },
          ]);
        } else {
          expect(headerError).toBeUndefined();
          expect(useNotificationStore.getState().notifications).toMatchObject([
            {
              type: 'success',
              message: i18n.t('system_info.models_sync_upstream_success', {
                count: outcome === 'changed' ? 1 : 2,
              }),
            },
          ]);
        }
      }
    );

    it('uses a post-mutation read even if the header started a pending read before POST returned', async () => {
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] } });
      const post = deferred<unknown>();
      const previous = deferred<ModelInfo[]>();
      const current = deferred<ModelInfo[]>();
      vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([])
        .mockReturnValueOnce(previous.promise)
        .mockReturnValueOnce(current.promise);
      await renderModels();
      await act(async () => modelsButton('sync').props.onClick());
      let headerDone = false;
      let header!: Promise<PromiseSettledResult<void>[]>;
      await act(async () => {
        header = Promise.allSettled([triggerHeaderRefresh().then(() => { headerDone = true; })]);
      });
      expect(fetchModels).toHaveBeenCalledTimes(2);
      await act(async () => post.resolve({}));
      expect(fetchModels).toHaveBeenCalledTimes(3);
      await act(async () => previous.resolve([{ name: 'obsolete-model' }]));
      expect(headerDone).toBe(false);
      expect(useNotificationStore.getState().notifications).toEqual([]);
      await act(async () => {
        current.resolve([{ name: 'current-model' }]);
        await expect(header).resolves.toEqual([{ status: 'fulfilled', value: undefined }]);
      });
      expect(headerDone).toBe(true);
      expect(JSON.stringify(renderer!.toJSON())).toContain('current-model');
      expect(JSON.stringify(renderer!.toJSON())).not.toContain('obsolete-model');
    });

    it('does not report a successful readback when no model key is available', async () => {
      useAuthStore.setState({ apiBase: 'https://panel.test' });
      vi.spyOn(apiKeysApi, 'list').mockResolvedValue([]);
      vi.spyOn(modelsApi, 'refreshUpstreamModels').mockResolvedValue({});
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);
      await renderModels();
      await act(async () => modelsButton('sync').props.onClick());
      expect(fetchModels).not.toHaveBeenCalled();
      expect(useNotificationStore.getState().notifications).toMatchObject([
        { type: 'error', message: i18n.t('system_info.models_error') },
      ]);
    });

    it.each(['newer request', 'reconnect', 'current'] as const)(
      'checks status request ownership before auth handoff while pending (%s)',
      async (change) => {
        const firstStatus = deferred<RuntimeStatusResponse>();
        const secondStatus = deferred<RuntimeStatusResponse>();
        const artifact = deferred<unknown>();
        const onUnauthorized = vi.fn();
        vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);
        let statusCalls = 0;
        const get = vi.fn(async (resource: string) => {
          if (resource === 'runtime/artifact') return artifact.promise;
          statusCalls += 1;
          return statusCalls === 1 ? firstStatus.promise : secondStatus.promise;
        });
        await act(async () => {
          renderer = create(
            <MemoryRouter>
              <RuntimeStatusPage client={{ ...client, get: get as PublicApiClient['get'] }} onUnauthorized={onUnauthorized} />
            </MemoryRouter>
          );
        });
        expect(onUnauthorized).not.toHaveBeenCalled();
        let header: Promise<PromiseSettledResult<void>[]> | undefined;
        if (change === 'newer request') {
          await act(async () => { header = Promise.allSettled([triggerHeaderRefresh()]); });
          expect(get.mock.calls.filter(([path]) => path === 'runtime/status')).toHaveLength(2);
        } else if (change === 'reconnect') {
          await act(async () => {
            useAuthStore.setState({ connectionStatus: 'disconnected' });
            useAuthStore.setState({ connectionStatus: 'connected' });
          });
        }
        await act(async () => {
          firstStatus.reject(new PublicApiError('authentication'));
          if (change === 'newer request') {
            secondStatus.reject(new PublicApiError('authentication'));
          }
          artifact.resolve(null);
          if (header) await expect(header).resolves.toEqual([{ status: 'fulfilled', value: undefined }]);
        });
        expect(onUnauthorized).toHaveBeenCalledTimes(change === 'reconnect' ? 0 : 1);
      }
    );

    it('discards old refresh intent and sync ownership even when the connection returns to the same values', async () => {
      const previousSync = deferred<{ status: string }>();
      const currentSync = deferred<{ status: string }>();
      vi.spyOn(modelsApi, 'refreshUpstreamModels')
        .mockReturnValueOnce(previousSync.promise)
        .mockReturnValueOnce(currentSync.promise);
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'current-model' }])
        .mockResolvedValueOnce([{ name: 'current-synced-model' }]);
      useConfigStore.setState({ loading: true });
      await renderModels();
      let previousRefreshState: 'pending' | 'resolved' | 'rejected' = 'pending';
      await act(async () => {
        modelsButton('sync').props.onClick();
        void triggerHeaderRefresh().then(
          () => {
            previousRefreshState = 'resolved';
          },
          () => {
            previousRefreshState = 'rejected';
          }
        );
      });
      expect(previousRefreshState).toBe('pending');

      await act(async () => {
        useAuthStore.setState({ connectionStatus: 'disconnected' });
        useAuthStore.setState({ connectionStatus: 'connected' });
      });
      expect(previousRefreshState).toBe('resolved');
      expect(fetchModels).not.toHaveBeenCalled();
      expect(modelsButton('sync').props.loading).toBe(false);

      await act(async () => {
        useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
      });
      await act(async () => modelsButton('sync').props.onClick());
      await act(async () => { previousSync.resolve({ status: 'ok' }); });
      expect(fetchModels).toHaveBeenCalledTimes(1);
      expect(modelsButton('sync').props.loading).toBe(true);
      expect(useNotificationStore.getState().notifications).toEqual([]);

      await act(async () => { currentSync.resolve({ status: 'ok' }); });
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(modelsButton('sync').props.loading).toBe(false);
      expect(JSON.stringify(renderer!.toJSON())).toContain('current-synced-model');
      expect(useNotificationStore.getState().notifications).toHaveLength(1);
    });

    it('does not publish an old model reply while a new connection is waiting for config', async () => {
      const oldRead = deferred<ModelInfo[]>();
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockReturnValueOnce(oldRead.promise)
        .mockResolvedValueOnce([{ name: 'new-connection-model' }]);
      useConfigStore.setState({ config: { apiKeys: ['sk-old'] }, loading: true });
      await renderModels();
      expect(fetchModels).toHaveBeenCalledTimes(1); // A retained config is sufficient for first read.

      await act(async () => {
        useConfigStore.setState({ config: null, loading: true });
        useAuthStore.setState({ managementKey: 'new-management-key' });
        oldRead.resolve([{ name: 'old-connection-model' }]);
      });
      expect(fetchModels).toHaveBeenCalledTimes(1);
      expect(useModelsStore.getState().cache).toBeNull();
      expect(JSON.stringify(renderer!.toJSON())).not.toContain('old-connection-model');

      await act(async () => {
        useConfigStore.setState({ config: { apiKeys: ['sk-new'] }, loading: false });
      });
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(fetchModels).toHaveBeenLastCalledWith(base, 'sk-new', {
        Authorization: 'Bearer new-management-key',
      });
      expect(JSON.stringify(renderer!.toJSON())).toContain('new-connection-model');
    });

    it.each(['unmount-during-post', 'unmount-during-get'] as const)(
      'completes sync POST and forced readback in the shared store across real unmount and Dashboard bridge reads (%s)',
      async (phase) => {
        const post = deferred<{ status: string }>();
        const previous = [{ name: 'before-sync' }];
        const syncRead = deferred<ModelInfo[]>();
        useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
        vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
        const fetchModels = vi
          .spyOn(modelsApi, 'fetchModels')
          .mockResolvedValueOnce(previous)
          .mockReturnValueOnce(syncRead.promise)
          .mockRejectedValue(new Error('bridge revalidation failed'));

        await renderModels();
        expect(useModelsStore.getState().models).toEqual([{ name: 'before-sync' }]);

        await act(async () => modelsButton('sync').props.onClick());
        if (phase === 'unmount-during-get') {
          await act(async () => post.resolve({ status: 'ok' }));
          expect(fetchModels).toHaveBeenCalledTimes(2);
          expect(fetchModels).toHaveBeenLastCalledWith(base, 'sk-current', {
            Authorization: `Bearer ${managementKey}`,
          });
        }

        // Real mobile route unmount (not RouteActivityContext toggle).
        await act(async () => {
          renderer!.unmount();
        });
        renderer = undefined;

        // DashboardPage in manager_embedded bridge mode calls fetchModels with primaryKey=undefined.
        let dashboardRead!: Promise<PromiseSettledResult<ModelInfo[]>[]>;
        await act(async () => {
          dashboardRead = Promise.allSettled([
            useModelsStore.getState().fetchModels(base, undefined, false, managementKey),
          ]);
        });
        expect(useModelsStore.getState().models).toEqual(previous);
        if (phase === 'unmount-during-post') {
          await expect(dashboardRead).resolves.toEqual([{ status: 'fulfilled', value: previous }]);
          expect(fetchModels).toHaveBeenCalledTimes(1);
          await act(async () => post.resolve({ status: 'ok' }));
        }
        expect(fetchModels).toHaveBeenCalledTimes(2);
        expect(useModelsStore.getState().syncing).toBe(true);
        expect(useNotificationStore.getState().notifications).toEqual([]);

        const syncedPayload = phase === 'unmount-during-post' ? [{ name: 'synced-while-unmounted' }] : [];
        await act(async () => {
          syncRead.resolve(syncedPayload);
        });
        if (phase === 'unmount-during-get') {
          await expect(dashboardRead).resolves.toEqual([{ status: 'fulfilled', value: syncedPayload }]);
        }
        expect(useModelsStore.getState().syncing).toBe(false);
        expect(useModelsStore.getState().models).toEqual(syncedPayload);
        expect(useModelsStore.getState().cache).toMatchObject({
          apiBase: base,
          apiKey: '', // The configured client key is inert on the admin bridge.
          managementKey,
          data: syncedPayload,
        });
        expect(useNotificationStore.getState().notifications).toMatchObject([
          {
            type: 'success',
            message: i18n.t('system_info.models_sync_upstream_success', {
              count: syncedPayload.length,
            }),
          },
        ]);

        // Mobile Dashboard can be entered only after protection is released.
        // Its real store call must still see the just-published snapshot (including []).
        await act(async () => {
          await expect(useModelsStore.getState().fetchModels(base, undefined, false, managementKey))
            .resolves.toEqual(syncedPayload);
        });
        expect(fetchModels).toHaveBeenCalledTimes(2);
        expect(useModelsStore.getState().cache?.data).toBe(syncedPayload);
        expect(useModelsStore.getState().error).toBeNull();

        const callsBeforeRemount = fetchModels.mock.calls.length;
        await renderModels();
        expect(fetchModels).toHaveBeenCalledTimes(callsBeforeRemount);
        expect(modelsButton('toggle').props['aria-expanded']).toBe(true);
        if (syncedPayload.length > 0) {
          expect(JSON.stringify(renderer!.toJSON())).toContain('synced-while-unmounted');
        } else {
          expect(JSON.stringify(renderer!.toJSON())).toContain(i18n.t('system_info.models_empty'));
        }

        // A genuine later Dashboard revalidation failure still retains the same scope.
        await act(async () => {
          vi.advanceTimersByTime(CACHE_EXPIRY_MS + 1);
          await expect(useModelsStore.getState().fetchModels(base, undefined, false, managementKey))
            .rejects.toThrow('bridge revalidation failed');
        });
        expect(fetchModels).toHaveBeenCalledTimes(3);
        expect(useModelsStore.getState().models).toBe(syncedPayload);
        expect(useModelsStore.getState().cache?.data).toBe(syncedPayload);
      }
    );

    it.each([
      { label: 'bridge admin', apiBase: base, firstKey: 'sk-inert', nextKey: undefined, firstAdmin: 'admin-a', nextAdmin: 'admin-b' },
      { label: 'bridge without admin', apiBase: base, firstKey: 'sk-a', nextKey: 'sk-b' },
      { label: 'external client key', apiBase: 'https://external.test', firstKey: 'sk-a', nextKey: 'sk-b' },
    ])('never reuses models across different $label credentials', async ({ apiBase, firstKey, nextKey, firstAdmin, nextAdmin }) => {
      const otherCredentialRead = deferred<ModelInfo[]>();
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'previous-credential' }])
        .mockReturnValueOnce(otherCredentialRead.promise);
      const { fetchModels: fetchFromStore } = useModelsStore.getState();
      await fetchFromStore(apiBase, firstKey, false, firstAdmin);
      const next = fetchFromStore(apiBase, nextKey, false, nextAdmin);
      expect(useModelsStore.getState()).toMatchObject({ models: [], cache: null, loading: true });
      otherCredentialRead.resolve([{ name: 'changed-credential' }]);
      await expect(next).resolves.toEqual([{ name: 'changed-credential' }]);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(fetchModels).toHaveBeenLastCalledWith(apiBase, nextKey, nextAdmin ? { Authorization: `Bearer ${nextAdmin}` } : {});
    });

    it('coalesces same-scope reads during sync readback while preserving non-sync cache supersession', async () => {
      const preDispatched = deferred<ModelInfo[]>();
      const post = deferred<{ status: string }>();
      const syncRead = deferred<ModelInfo[]>();
      const laterRefresh = deferred<ModelInfo[]>();
      useConfigStore.setState({ config: { apiKeys: [] }, loading: false });
      vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'initial-empty-key' }])
        .mockReturnValueOnce(preDispatched.promise)
        .mockReturnValueOnce(syncRead.promise)
        .mockReturnValueOnce(laterRefresh.promise);

      await renderModels();
      expect(fetchModels).toHaveBeenCalledTimes(1);

      // Pre-dispatched forced read started before Sync begins.
      const preReadPromise = useModelsStore.getState().fetchModels(base, undefined, true, managementKey);
      expect(fetchModels).toHaveBeenCalledTimes(2);

      await act(async () => modelsButton('sync').props.onClick());
      // Dashboard ordinary read during Sync POST hits same-scope valid cache without cancelling Sync.
      const duringPostCached = await useModelsStore
        .getState()
        .fetchModels(base, undefined, false, managementKey);
      expect(duringPostCached).toEqual([{ name: 'initial-empty-key' }]);
      expect(fetchModels).toHaveBeenCalledTimes(2);

      await act(async () => post.resolve({ status: 'ok' }));
      expect(fetchModels).toHaveBeenCalledTimes(3);

      // Pre-POST read settling after POST must not overwrite state or complete Sync.
      await act(async () => {
        preDispatched.resolve([{ name: 'stale-pre-sync' }]);
        await preReadPromise;
      });
      expect(useModelsStore.getState().models).toEqual([{ name: 'initial-empty-key' }]);
      expect(useNotificationStore.getState().notifications).toEqual([]);

      // Same-scope Dashboard non-forced read and concurrent forced read coalesce onto the post-POST GET.
      const coalescedNormal = useModelsStore.getState().fetchModels(base, undefined, false, managementKey);
      const coalescedForced = useModelsStore.getState().fetchModels(base, undefined, true, managementKey);
      expect(fetchModels).toHaveBeenCalledTimes(3);

      await act(async () => {
        syncRead.resolve([{ name: 'authoritative-synced' }]);
      });
      await expect(coalescedNormal).resolves.toEqual([{ name: 'authoritative-synced' }]);
      await expect(coalescedForced).resolves.toEqual([{ name: 'authoritative-synced' }]);
      expect(useModelsStore.getState().models).toEqual([{ name: 'authoritative-synced' }]);

      // Once Sync has settled, non-sync direct forced refresh remains supersedable by a valid cache read.
      const nonSyncPending = useModelsStore.getState().fetchModels(base, undefined, true, managementKey);
      expect(fetchModels).toHaveBeenCalledTimes(4);
      await useModelsStore.getState().fetchModels(base, undefined, false, managementKey);
      expect(useModelsStore.getState().loading).toBe(false);
      await act(async () => {
        laterRefresh.resolve([{ name: 'superseded-after-sync' }]);
        await nonSyncPending;
      });
      expect(useModelsStore.getState().models).toEqual([{ name: 'authoritative-synced' }]);
    });

    it('does not dispatch an old models GET when logout clears the pending config', async () => {
      const configRead = deferred<Config>();
      vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);
      const pendingConfig = expect(useConfigStore.getState().fetchConfig()).rejects.toMatchObject({
        code: 'CONFIG_REQUEST_SUPERSEDED',
      });
      const refresh = useModelsStore.getState().requestSessionModelRefresh();
      expect(useConfigStore.getState().loading).toBe(true);
      expect(useModelsStore.getState().forcePending).toBe(true);
      expect(fetchModels).not.toHaveBeenCalled();

      useAuthStore.getState().logout();
      await expect(refresh).resolves.toEqual({ status: 'aborted' });
      expect(useConfigStore.getState().loading).toBe(false);
      expect(useModelsStore.getState().forcePending).toBe(false);
      expect(fetchModels).not.toHaveBeenCalled();

      configRead.resolve({ apiKeys: ['sk-old'] });
      await pendingConfig;
      expect(fetchModels).not.toHaveBeenCalled();
    });

    it.each(['logout', 'a-b-a', 'reconnect'] as const)(
      'suppresses stale results, errors, and notifications across %s while unmounted',
      async (transition) => {
        const post = deferred<{ status: string }>();
        const read = deferred<ModelInfo[]>();
        useConfigStore.setState({ config: { apiKeys: ['sk-a'] }, loading: false });
        vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
        vi.spyOn(modelsApi, 'fetchModels')
          .mockResolvedValueOnce([{ name: 'session-a-initial' }])
          .mockReturnValueOnce(read.promise);

        await renderModels();
        await act(async () => modelsButton('sync').props.onClick());
        await act(async () => post.resolve({ status: 'ok' }));
        await act(async () => {
          renderer!.unmount();
        });
        renderer = undefined;

        await act(async () => {
          if (transition === 'logout') {
            useAuthStore.getState().logout();
          } else if (transition === 'a-b-a') {
            useAuthStore.setState({ managementKey: 'other-admin-key' });
            useAuthStore.setState({ managementKey });
          } else {
            useAuthStore.setState({ connectionStatus: 'disconnected' });
            useAuthStore.setState({ connectionStatus: 'connected' });
          }
        });

        await act(async () => {
          if (transition === 'logout') {
            read.reject(new Error('stale-session-failure'));
          } else {
            read.resolve([{ name: 'stale-session-a-model' }]);
          }
        });
        expect(useModelsStore.getState().models).toEqual([]);
        expect(useModelsStore.getState().cache).toBeNull();
        expect(useModelsStore.getState().error).toBeNull();
        expect(useModelsStore.getState().lastFailure).toBeNull();
        expect(useModelsStore.getState().syncing).toBe(false);
        expect(useNotificationStore.getState().notifications).toEqual([]);
      }
    );

    it('distinguishes skipped, unmount-aborted, and genuinely failed ordinary header refreshes', async () => {
      // 1. External panel without configured API key -> skipped (must not reject).
      useAuthStore.setState({
        apiBase: 'https://cpa.example/v0/management',
        connectionStatus: 'connected',
        sessionMode: 'external_panel',
        managementKey: 'panel-secret',
      });
      useConfigStore.setState({ config: { apiKeys: [] }, loading: false });
      vi.spyOn(apiKeysApi, 'list').mockResolvedValue([]);
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels');

      await renderModels();
      await expect(triggerHeaderRefresh()).resolves.toBeUndefined();
      expect(fetchModels).not.toHaveBeenCalled();

      // 2. Real unmount during in-flight ordinary header refresh -> aborted (must not reject even if GET later fails).
      await act(async () => {
        renderer!.unmount();
      });
      renderer = undefined;
      useAuthStore.setState({
        apiBase: base,
        connectionStatus: 'connected',
        sessionMode: 'manager_embedded',
        managementKey,
      });
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
      const slowHeaderGet = deferred<ModelInfo[]>();
      fetchModels
        .mockResolvedValueOnce([{ name: 'retained-model' }])
        .mockReturnValueOnce(slowHeaderGet.promise)
        .mockRejectedValueOnce(new Error('genuine-upstream-502'));

      await renderModels();
      let unmountRefreshState: 'pending' | 'resolved' | 'rejected' = 'pending';
      await act(async () => {
        void triggerHeaderRefresh().then(
          () => {
            unmountRefreshState = 'resolved';
          },
          () => {
            unmountRefreshState = 'rejected';
          }
        );
      });
      expect(unmountRefreshState).toBe('pending');
      await act(async () => {
        renderer!.unmount();
      });
      renderer = undefined;
      await act(async () => {
        slowHeaderGet.reject(new Error('cancelled-after-unmount'));
      });
      expect(unmountRefreshState).toBe('resolved');

      // 3. Mounted active header refresh with genuine model failure -> rejects with models_error & retains previous list.
      useModelsStore.setState({
        models: [{ name: 'retained-model' }],
        cache: {
          data: [{ name: 'retained-model' }],
          timestamp: Date.now(),
          apiBase: base,
          apiKey: '',
          managementKey,
        },
        error: null,
        lastFailure: null,
      });
      await renderModels();
      let genuineFailure: unknown;
      await act(async () => {
        await triggerHeaderRefresh().catch((err: unknown) => {
          genuineFailure = err;
        });
      });
      expect(genuineFailure).toBeInstanceOf(Error);
      if (genuineFailure instanceof Error) {
        expect(genuineFailure.message).toBe(i18n.t('system_info.models_error'));
      }
      expect(JSON.stringify(renderer!.toJSON())).toContain('retained-model');
      expect(JSON.stringify(renderer!.toJSON())).toContain('genuine-upstream-502');
    });

    it('recovers the single initial model read after a cold sync POST fails and never polls or refetches empty lists', async () => {
      const configRead = deferred<Config>();
      const coldPost = deferred<unknown>();
      vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
      vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(coldPost.promise);
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);

      await renderModels(true, true);
      await act(async () => modelsButton('sync').props.onClick());
      await act(async () => configRead.resolve({ apiKeys: ['sk-cold'] }));
      // Cold sync still reserves the first read while POST is pending.
      expect(fetchModels).not.toHaveBeenCalled();

      await act(async () => {
        coldPost.reject(Object.assign(new Error('upstream sync unavailable'), { status: 500 }));
      });
      expect(useNotificationStore.getState().notifications).toMatchObject([
        {
          type: 'error',
          message: i18n.t('system_info.models_sync_upstream_failed', {
            error: 'upstream sync unavailable',
          }),
        },
      ]);
      // Initial model read automatically recovers once after cold POST failure.
      expect(fetchModels).toHaveBeenCalledExactlyOnceWith(base, 'sk-cold', {
        Authorization: `Bearer ${managementKey}`,
      });

      await act(async () => {
        modelsButton('toggle').props.onClick();
        vi.advanceTimersByTime(90_000);
      });
      await renderModels(true, true);
      expect(fetchModels).toHaveBeenCalledTimes(1);
    });

    it.each([
      { label: 'old key', staleKeys: ['sk-obsolete'] },
      { label: 'no key', staleKeys: [] },
    ])(
      'waits for config-first header rotation and discards the pending ordinary lookup ($label)',
      async ({ staleKeys }) => {
        const panelBase = 'https://external.test';
        const retained = [{ name: 'retained-external-model' }];
        const staleLookup = deferred<string[]>();
        const rotatedConfig = deferred<Config>();
        const rotatedModels = deferred<ModelInfo[]>();
        useAuthStore.setState({ apiBase: panelBase, sessionMode: 'external_panel' });
        useConfigStore.setState({ config: { apiKeys: ['sk-***'] }, loading: false });
        useModelsStore.setState({
          models: retained,
          cache: { data: retained, timestamp: Date.now(), apiBase: panelBase, apiKey: 'sk-old', managementKey: '' },
        });
        const list = vi.spyOn(apiKeysApi, 'list').mockReturnValueOnce(staleLookup.promise);
        const getConfig = vi.spyOn(configApi, 'getConfig').mockReturnValue(rotatedConfig.promise);
        const fetchModels = vi.spyOn(modelsApi, 'fetchModels')
          .mockImplementation(async (_base, key) => {
            if (key === 'sk-rotated') return rotatedModels.promise;
            throw new Error('an obsolete key cannot be read');
          });

        await renderModels();
        expect(list).toHaveBeenCalledTimes(1);
        expect(fetchModels).not.toHaveBeenCalled();

        let headerDone = false;
        let batch!: Promise<PromiseSettledResult<unknown>[]>;
        await act(async () => {
          batch = Promise.allSettled([
            useConfigStore.getState().fetchConfig(undefined, true),
            triggerHeaderRefresh().then(() => { headerDone = true; }),
          ]);
        });
        await act(async () => staleLookup.resolve(staleKeys));
        expect(fetchModels).not.toHaveBeenCalled();
        expect(useModelsStore.getState().models).toBe(retained);
        expect(useModelsStore.getState().cache?.data).toBe(retained);
        expect(useModelsStore.getState().error).toBeNull();
        expect(headerDone).toBe(false);

        await act(async () => rotatedConfig.resolve({ apiKeys: ['sk-rotated'] }));
        expect(headerDone).toBe(false);
        expect(fetchModels).toHaveBeenCalledExactlyOnceWith(panelBase, 'sk-rotated', {});
        expect(getConfig).toHaveBeenCalledTimes(1);
        expect(list).toHaveBeenCalledTimes(1);

        await act(async () => {
          rotatedModels.resolve([{ name: 'rotated-key-model' }]);
          await expect(batch).resolves.toEqual([
            { status: 'fulfilled', value: { apiKeys: ['sk-rotated'] } },
            { status: 'fulfilled', value: undefined },
          ]);
        });
        expect(headerDone).toBe(true);
        expect(useModelsStore.getState().cache?.apiKey).toBe('sk-rotated');
        expect(JSON.stringify(renderer!.toJSON())).toContain('rotated-key-model');
      }
    );

    it.each([
      { label: 'obsolete key before successful POST', staleKeys: ['sk-obsolete'], failAfterUnmount: false },
      { label: 'empty key list before successful POST', staleKeys: [], failAfterUnmount: false },
      { label: 'empty key list before failed POST after unmount', staleKeys: [], failAfterUnmount: true },
    ])('reserves model publication from Sync intent ($label)', async ({ staleKeys, failAfterUnmount }) => {
      const panelBase = 'https://external.test';
      const retained = [{ name: 'retained-before-sync' }];
      const staleLookup = deferred<string[]>();
      const configRead = deferred<Config>();
      const post = deferred<unknown>();
      useAuthStore.setState({ apiBase: panelBase, sessionMode: 'external_panel' });
      useConfigStore.setState({ config: { apiKeys: [] }, loading: false });
      useModelsStore.setState({
        models: retained,
        cache: { data: retained, timestamp: Date.now(), apiBase: panelBase, apiKey: 'sk-old', managementKey: '' },
      });
      const list = vi.spyOn(apiKeysApi, 'list').mockReturnValueOnce(staleLookup.promise);
      const fetchConfig = vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
      const sync = vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
      const fetchModels = vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([{ name: 'post-sync-model' }]);

      await renderModels();
      expect(list).toHaveBeenCalledTimes(1);
      expect(modelsButton('sync').props.disabled).toBe(false);
      await act(async () => modelsButton('sync').props.onClick());
      expect(sync).toHaveBeenCalledExactlyOnceWith(panelBase, managementKey);

      // Resolve the old lookup while POST is still in flight, before any header intent exists.
      await act(async () => staleLookup.resolve(staleKeys));
      expect(fetchModels).not.toHaveBeenCalled();
      expect(useModelsStore.getState().models).toBe(retained);
      expect(useModelsStore.getState().cache?.data).toBe(retained);
      expect(useModelsStore.getState().error).toBeNull();

      let batch!: Promise<PromiseSettledResult<unknown>[]>;
      await act(async () => {
        batch = Promise.allSettled([
          useConfigStore.getState().fetchConfig(undefined, true),
          triggerHeaderRefresh(),
        ]);
      });
      expect(useModelsStore.getState().forcePending).toBe(true);
      if (failAfterUnmount) {
        await act(async () => renderer!.unmount());
        renderer = undefined;
        await act(async () => post.reject(new Error('sync POST failed')));
        expect(useConfigStore.getState().loading).toBe(true);
        expect(useModelsStore.getState()).toMatchObject({ forcePending: false, syncing: false, models: retained });
      } else {
        await act(async () => post.resolve({}));
        expect(useModelsStore.getState().syncing).toBe(true);
      }
      expect(fetchModels).not.toHaveBeenCalled();
      await act(async () => {
        configRead.resolve({ apiKeys: ['sk-current'] });
        const [configResult, headerResult] = await batch;
        expect(configResult.status).toBe('fulfilled');
        expect(headerResult).toEqual({ status: 'fulfilled', value: undefined });
      });
      expect(fetchConfig).toHaveBeenCalledTimes(1);
      expect(list).toHaveBeenCalledTimes(1);
      if (failAfterUnmount) {
        expect(fetchModels).not.toHaveBeenCalled();
        expect(useModelsStore.getState().models).toBe(retained);
        expect(useNotificationStore.getState().notifications).toMatchObject([{ type: 'error' }]);
      } else {
        expect(fetchModels).toHaveBeenCalledExactlyOnceWith(panelBase, 'sk-current', {});
        expect(JSON.stringify(renderer!.toJSON())).toContain('post-sync-model');
        expect(useNotificationStore.getState().notifications).toMatchObject([{ type: 'success' }]);
      }
    });

    it.each([
      {
        label: 'cold external with plaintext config key before POST and stale lookup error',
        preseedOldCache: false,
        staleOutcome: 'error' as const,
        resolvedConfigKeys: ['sk-current'],
      },
      {
        label: 'retained external cache with masked config before POST and stale obsolete key',
        preseedOldCache: true,
        staleOutcome: 'obsolete' as const,
        resolvedConfigKeys: ['sk-***'],
      },
    ])(
      'blocks header refresh from pre-empting cold external sync when config finishes before POST, while keeping warm header refresh ($label)',
      async ({ preseedOldCache, staleOutcome, resolvedConfigKeys }) => {
        const panelBase = 'https://external.test';
        const retained = [{ name: 'retained-old-key-model' }];
        const staleLookup = deferred<string[]>();
        const configRead = deferred<Config>();
        const post = deferred<unknown>();
        const postRead = deferred<ModelInfo[]>();
        const warmPost = deferred<unknown>();
        useAuthStore.setState({ apiBase: panelBase, sessionMode: 'external_panel' });
        useConfigStore.setState({ config: { apiKeys: ['sk-***'] }, loading: false });
        if (preseedOldCache) {
          useModelsStore.setState({
            models: retained,
            cache: {
              data: retained,
              timestamp: Date.now(),
              apiBase: panelBase,
              apiKey: 'sk-old',
              managementKey: '',
            },
          });
        }
        const list = vi
          .spyOn(apiKeysApi, 'list')
          .mockReturnValueOnce(staleLookup.promise)
          .mockResolvedValue(['sk-discovered']);
        vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
        vi.spyOn(modelsApi, 'refreshUpstreamModels')
          .mockReturnValueOnce(post.promise)
          .mockReturnValueOnce(warmPost.promise);
        const fetchModels = vi
          .spyOn(modelsApi, 'fetchModels')
          .mockReturnValueOnce(postRead.promise)
          .mockResolvedValueOnce([{ name: 'warm-header-during-post' }])
          .mockResolvedValueOnce([{ name: 'warm-post-readback' }]);

        await renderModels();
        expect(list).toHaveBeenCalledTimes(1);
        expect(fetchModels).not.toHaveBeenCalled();

        await act(async () => modelsButton('sync').props.onClick());
        let headerDone = false;
        let batch!: Promise<PromiseSettledResult<unknown>[]>;
        await act(async () => {
          batch = Promise.allSettled([
            useConfigStore.getState().fetchConfig(undefined, true),
            triggerHeaderRefresh().then(() => {
              headerDone = true;
            }),
          ]);
        });

        await act(async () => {
          if (staleOutcome === 'error') staleLookup.reject(new Error('stale key lookup failed'));
          else staleLookup.resolve(['sk-obsolete']);
        });
        expect(useModelsStore.getState().error).toBeNull();
        if (preseedOldCache) {
          expect(useModelsStore.getState().models).toBe(retained);
        }

        // Config finishes BEFORE Sync POST settles: still 0 model GETs and 0 extra key lookups before POST.
        await act(async () => configRead.resolve({ apiKeys: resolvedConfigKeys }));
        expect(fetchModels).not.toHaveBeenCalled();
        expect(list).toHaveBeenCalledTimes(1);
        expect(headerDone).toBe(false);
        expect(useNotificationStore.getState().notifications).toEqual([]);

        await act(async () => post.resolve({ status: 'ok' }));
        const expectedKey = resolvedConfigKeys[0] === 'sk-current' ? 'sk-current' : 'sk-discovered';
        expect(fetchModels).toHaveBeenCalledExactlyOnceWith(panelBase, expectedKey, {});
        expect(headerDone).toBe(false);
        expect(useNotificationStore.getState().notifications).toEqual([]);

        await act(async () => {
          postRead.resolve([{ name: 'cold-external-synced' }]);
          const [configResult, headerResult] = await batch;
          expect(configResult.status).toBe('fulfilled');
          expect(headerResult).toEqual({ status: 'fulfilled', value: undefined });
        });
        expect(headerDone).toBe(true);
        expect(fetchModels).toHaveBeenCalledTimes(1);
        expect(useModelsStore.getState().models).toEqual([{ name: 'cold-external-synced' }]);
        expect(useNotificationStore.getState().notifications).toMatchObject([
          {
            type: 'success',
            message: i18n.t('system_info.models_sync_upstream_success', { count: 1 }),
          },
        ]);

        // Once warm (a model GET has actually been dispatched), header refresh during POST still runs.
        useNotificationStore.getState().clearAll();
        await act(async () => modelsButton('sync').props.onClick());
        await act(async () => {
          await expect(triggerHeaderRefresh()).resolves.toBeUndefined();
        });
        expect(fetchModels).toHaveBeenCalledTimes(2);
        expect(useModelsStore.getState().models).toEqual([{ name: 'warm-header-during-post' }]);

        await act(async () => warmPost.resolve({ status: 'ok' }));
        expect(fetchModels).toHaveBeenCalledTimes(3);
        expect(useModelsStore.getState().models).toEqual([{ name: 'warm-post-readback' }]);
      }
    );

    it('retains same-scope external models and rejects header refresh on transient key lookup failure, while skipping cleanly on confirmed empty keys', async () => {
      const panelBase = 'https://external.test';
      useAuthStore.setState({ apiBase: panelBase, sessionMode: 'external_panel' });
      useConfigStore.setState({ config: { apiKeys: ['sk-***'] }, loading: false });
      const list = vi
        .spyOn(apiKeysApi, 'list')
        .mockResolvedValueOnce(['sk-ext-1'])
        .mockRejectedValueOnce(new Error('key lookup 502'))
        .mockResolvedValueOnce(['sk-ext-1'])
        .mockResolvedValueOnce([])
        .mockRejectedValueOnce(new Error('cold lookup 503'));
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'retained-ext-model' }])
        .mockResolvedValueOnce([{ name: 'recovered-ext-model' }]);

      await renderModels();
      await act(async () => modelsButton('toggle').props.onClick());
      expect(fetchModels).toHaveBeenCalledExactlyOnceWith(panelBase, 'sk-ext-1', {});
      expect(JSON.stringify(renderer!.toJSON())).toContain('retained-ext-model');
      const initialModels = useModelsStore.getState().models;

      // Transient key lookup failure: retain same-scope snapshot, mark stale, surface error, reject header refresh.
      let refreshError: unknown;
      await act(async () => {
        await triggerHeaderRefresh().catch((err: unknown) => {
          refreshError = err;
        });
      });
      expect(list).toHaveBeenCalledTimes(2);
      expect(fetchModels).toHaveBeenCalledTimes(1);
      expect(refreshError).toEqual(new Error(i18n.t('system_info.models_error')));
      expect(useModelsStore.getState().models).toBe(initialModels);
      expect(useModelsStore.getState().cache).toMatchObject({
        apiBase: panelBase,
        apiKey: 'sk-ext-1',
        managementKey: '',
        data: initialModels,
        stale: true,
      });
      expect(JSON.stringify(renderer!.toJSON())).toContain('retained-ext-model');
      expect(JSON.stringify(renderer!.toJSON())).toContain('key lookup 502');

      // Stale flag triggers automatic recovery on hot-route re-entry.
      await renderModels(false);
      await renderModels(true);
      expect(list).toHaveBeenCalledTimes(3);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(useModelsStore.getState().error).toBeNull();
      expect(useModelsStore.getState().lastFailure).toBeNull();
      expect(JSON.stringify(renderer!.toJSON())).toContain('recovered-ext-model');

      // Confirmed empty key list: skip cleanly without reporting a failure, clearing the now-keyless snapshot.
      await act(async () => {
        await expect(triggerHeaderRefresh()).resolves.toBeUndefined();
      });
      expect(list).toHaveBeenCalledTimes(4);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(useModelsStore.getState()).toMatchObject({
        models: [],
        cache: null,
        error: null,
        lastFailure: null,
      });

      // Cold external key lookup failure also rejects header refresh instead of reporting false success.
      await act(async () => {
        await expect(triggerHeaderRefresh()).rejects.toThrow(i18n.t('system_info.models_error'));
      });
      expect(list).toHaveBeenCalledTimes(5);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(useModelsStore.getState().error).toBe('cold lookup 503');
    });

    it.each(['cold', 'expired', 'unattached'] as const)(
      'runs one recovery read for attached fetchModels waiters after mobile unmount and sync POST failure without leaking unattached intents (%s)',
      async (mode) => {
        const configRead = deferred<Config>();
        const post = deferred<unknown>();
        vi.spyOn(modelsApi, 'refreshUpstreamModels').mockReturnValue(post.promise);
        const fetchModels = vi.spyOn(modelsApi, 'fetchModels');

        if (mode === 'expired') {
          useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
          fetchModels
            .mockResolvedValueOnce([{ name: 'before-expiry' }])
            .mockResolvedValueOnce([{ name: 'recovered-after-post-fail' }]);
          await renderModels();
          expect(fetchModels).toHaveBeenCalledTimes(1);
          await act(async () => {
            vi.advanceTimersByTime(CACHE_EXPIRY_MS + 1);
          });
        } else {
          vi.spyOn(configApi, 'getConfig').mockReturnValue(configRead.promise);
          fetchModels.mockResolvedValueOnce([{ name: 'recovered-after-post-fail' }]);
          await renderModels(true, true);
          expect(fetchModels).not.toHaveBeenCalled();
        }

        await act(async () => modelsButton('sync').props.onClick());
        let unattachedHeader: Promise<PromiseSettledResult<void>[]> | undefined;
        if (mode === 'unattached') {
          await act(async () => {
            unattachedHeader = Promise.allSettled([triggerHeaderRefresh()]);
          });
        }

        // Real mobile unmount before POST settles.
        await act(async () => {
          renderer!.unmount();
        });
        renderer = undefined;

        if (mode === 'unattached') {
          await act(async () => {
            post.reject(Object.assign(new Error('sync unsupported'), { status: 404 }));
          });
          expect(useModelsStore.getState()).toMatchObject({
            forcePending: false,
            loading: false,
            syncing: false,
            pendingSyncOpen: false,
          });
          await act(async () => {
            configRead.resolve({ apiKeys: ['sk-after-unmount'] });
            useConfigStore.setState({ config: { apiKeys: ['sk-second-update'] }, loading: false });
            if (unattachedHeader) {
              await expect(unattachedHeader).resolves.toEqual([
                { status: 'fulfilled', value: undefined },
              ]);
            }
          });
          expect(fetchModels).not.toHaveBeenCalled();
          return;
        }

        // DashboardPage / SystemPage attach via fetchModels while Sync POST is still pending.
        let attachedBatch!: Promise<[ModelInfo[], ModelInfo[]]>;
        await act(async () => {
          attachedBatch = Promise.all([
            useModelsStore.getState().fetchModels(base, undefined, false, managementKey),
            useModelsStore.getState().fetchModels(base, 'sk-current', false, managementKey),
          ]);
        });
        const callsBeforePostFailure = mode === 'expired' ? 1 : 0;
        expect(fetchModels).toHaveBeenCalledTimes(callsBeforePostFailure);
        if (mode === 'expired') {
          expect(useModelsStore.getState().models).toEqual([{ name: 'before-expiry' }]);
        }

        if (mode === 'cold') {
          await act(async () => configRead.resolve({ apiKeys: ['sk-current'] }));
          // Still waiting on cold Sync POST before issuing any GET.
          expect(fetchModels).toHaveBeenCalledTimes(0);
        }

        await act(async () => {
          post.reject(Object.assign(new Error('upstream sync failed'), { status: 500 }));
        });
        await expect(attachedBatch).resolves.toEqual([
          [{ name: 'recovered-after-post-fail' }],
          [{ name: 'recovered-after-post-fail' }],
        ]);
        expect(fetchModels).toHaveBeenCalledTimes(callsBeforePostFailure + 1);
        expect(useModelsStore.getState()).toMatchObject({
          models: [{ name: 'recovered-after-post-fail' }],
          forcePending: false,
          loading: false,
          syncing: false,
          pendingSyncOpen: false,
        });
        expect(useNotificationStore.getState().notifications).toMatchObject([
          {
            type: 'error',
            message: i18n.t('system_info.models_sync_upstream_failed', {
              error: 'upstream sync failed',
            }),
          },
        ]);
      }
    );

    it.each([
      { transition: 'logout', last: 'status' },
      { transition: 'unmount', last: 'artifact' },
      { transition: 'credential switch', last: 'maintenance' },
      { transition: 'no change', last: 'maintenance' },
    ])('settles the whole header batch after a model failure ($transition / $last)', async ({ transition, last }) => {
      vi.stubGlobal('document', Object.assign(new EventTarget(), { visibilityState: 'visible' }));
      const modelRead = deferred<ModelInfo[]>();
      const statusRead = deferred<RuntimeStatusResponse>();
      const artifactRead = deferred<unknown>();
      const maintenanceRead = deferred<never>();
      let statusCalls = 0;
      let artifactCalls = 0;
      let maintenanceCalls = 0;
      availabilityMock.managerServiceBase = 'https://manager.test';
      availabilityMock.managerServiceAvailable = true;
      const healthyUsage = { service: 'ok', events: 0, deadLetters: 0 };
      const getUsage = vi.spyOn(usageServiceApi, 'getStatus').mockImplementation(async (_base, _key, scope) => {
        if (scope === 'database-maintenance' && ++maintenanceCalls === 2 && last === 'maintenance') {
          return maintenanceRead.promise;
        }
        return healthyUsage;
      });
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] } });
      vi.spyOn(configApi, 'getConfig').mockResolvedValue({ apiKeys: ['sk-current'] });
      vi.spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'before-header' }])
        .mockReturnValueOnce(modelRead.promise)
        .mockResolvedValue([{ name: 'current-session' }]);
      const get = vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          if (++statusCalls === 2 && last === 'status') return statusRead.promise;
          return embeddedStatus();
        }
        if (resource === 'runtime/artifact' && ++artifactCalls === 2 && last === 'artifact') {
          return artifactRead.promise;
        }
        return null;
      });
      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <DatabaseMaintenanceProvider>
              <RuntimeStatusPage client={{ ...client, get: get as PublicApiClient['get'] }} />
            </DatabaseMaintenanceProvider>
          </MemoryRouter>
        );
      });
      expect(getUsage).toHaveBeenCalledWith('https://manager.test', managementKey, 'database-maintenance');

      let headerSettled = false;
      let batch!: Promise<PromiseSettledResult<unknown>[]>;
      await act(async () => {
        batch = Promise.allSettled([
          useConfigStore.getState().fetchConfig(undefined, true),
          triggerHeaderRefresh().finally(() => { headerSettled = true; }),
        ]);
      });
      expect(statusCalls).toBe(2);
      expect(artifactCalls).toBe(last === 'status' ? 1 : 2);
      expect(maintenanceCalls).toBe(2);
      await act(async () => modelRead.reject(new Error('model failed before the last batch member')));
      expect(useModelsStore.getState().error).toBe('model failed before the last batch member');
      expect(headerSettled).toBe(false);

      await act(async () => {
        if (transition === 'logout') useAuthStore.getState().logout();
        if (transition === 'credential switch') useAuthStore.setState({ managementKey: 'other-admin' });
        if (transition === 'unmount') renderer!.unmount();
      });
      if (transition === 'unmount') renderer = undefined;
      expect(headerSettled).toBe(false);

      await act(async () => {
        if (last === 'status') statusRead.resolve(embeddedStatus());
        if (last === 'artifact') artifactRead.resolve(null);
        if (last === 'maintenance') maintenanceRead.reject(new Error('maintenance unavailable'));
        const [configResult, headerResult] = await batch;
        expect(configResult.status).toBe('fulfilled');
        if (transition === 'no change') {
          expect(headerResult).toEqual({
            status: 'rejected',
            reason: new Error(i18n.t('usage_service_errors.request_failed')),
          });
        } else {
          expect(headerResult).toEqual({ status: 'fulfilled', value: undefined });
        }
      });
      expect(headerSettled).toBe(true);
    });

    it('keeps a delayed operation on an unmounted page from claiming the new status SWR write', async () => {
      const pendingOperation = deferred<unknown>();
      const newStatus = deferred<RuntimeStatusResponse>();
      vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);
      const oldGet = vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return embeddedStatus();
        if (resource.startsWith('runtime/operations/')) return pendingOperation.promise;
        return null;
      });
      const oldClient = {
        ...client,
        get: oldGet as PublicApiClient['get'],
        post: vi.fn(async () => ({ operationId: 'old-op', action: 'restart', state: 'unknown' })) as PublicApiClient['post'],
      };
      await mount(oldClient);
      const restart = renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' });
      await act(async () => restart.props.onClick());
      let submission!: Promise<unknown>;
      await act(async () => {
        const { options } = useNotificationStore.getState().confirmation;
        expect(options?.onConfirm).toBeTypeOf('function');
        submission = Promise.resolve(options?.onConfirm());
      });
      expect(oldGet.mock.calls.some(([resource]) => resource.startsWith('runtime/operations/'))).toBe(true);

      await mount({
        ...client,
        get: (async (resource: string) => resource === 'runtime/status' ? newStatus.promise : null) as PublicApiClient['get'],
      });
      await act(async () => {
        pendingOperation.resolve({ operationId: 'old-op', action: 'restart', state: 'succeeded' });
        await submission;
      });
      expect(oldGet.mock.calls.filter(([path]) => path === 'runtime/status')).toHaveLength(1);

      await act(async () => newStatus.resolve({ ...embeddedStatus(), status: 'degraded' }));
      const scope = buildSwrScopeKey([base, useAuthStore.getState().sessionMode, managementKey]);
      expect(readSwrSnapshot<{ status: RuntimeStatusResponse }>(scope, ['runtime-status'])?.data.status.status)
        .toBe('degraded');
    });

    it('revalidates on hot-route re-entry after a background refresh finishes when failed or expired', async () => {
      const bgSuccess = deferred<ModelInfo[]>();
      const bgFail = deferred<ModelInfo[]>();
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });
      const fetchModels = vi
        .spyOn(modelsApi, 'fetchModels')
        .mockResolvedValueOnce([{ name: 'v1' }])
        .mockReturnValueOnce(bgSuccess.promise)
        .mockReturnValueOnce(bgFail.promise)
        .mockResolvedValueOnce([{ name: 'v3-recovered' }])
        .mockResolvedValueOnce([{ name: 'v4-after-expiry' }]);

      await renderModels(true);
      await act(async () => {
        modelsButton('toggle').props.onClick();
        modelsButton('refresh').props.onClick();
      });
      expect(fetchModels).toHaveBeenCalledTimes(2);

      // Leave hot route before background refresh finishes.
      await renderModels(false);
      await act(async () => bgSuccess.resolve([{ name: 'v2-bg' }]));

      // Immediate re-entry uses the fresh background snapshot without an extra GET.
      await renderModels(true);
      expect(fetchModels).toHaveBeenCalledTimes(2);
      expect(JSON.stringify(renderer!.toJSON())).toContain('v2-bg');

      // Background refresh that fails while parked must trigger revalidation on re-entry.
      await act(async () => modelsButton('refresh').props.onClick());
      expect(fetchModels).toHaveBeenCalledTimes(3);
      await renderModels(false);
      await act(async () => bgFail.reject(new Error('transient background error')));
      await renderModels(true);
      expect(fetchModels).toHaveBeenCalledTimes(4);
      expect(JSON.stringify(renderer!.toJSON())).toContain('v3-recovered');

      // Once cache expires while parked, re-entry revalidates again.
      await renderModels(false);
      await act(async () => {
        vi.advanceTimersByTime(CACHE_EXPIRY_MS + 1);
      });
      await renderModels(true);
      expect(fetchModels).toHaveBeenCalledTimes(5);
      expect(JSON.stringify(renderer!.toJSON())).toContain('v4-after-expiry');
    });

    it('deduplicates StrictMode initial 401/network errors, ignores delayed 401 after unmount, and blocks old instance SWR pollution', async () => {
      vi.spyOn(modelsApi, 'fetchModels').mockResolvedValue([]);
      useConfigStore.setState({ config: { apiKeys: ['sk-current'] }, loading: false });

      // 1. StrictMode first-screen 401 deduplication.
      const strict401 = deferred<never>();
      const onUnauthorizedStrict = vi.fn();
      const strict401Get = vi.fn((resource: string) => {
        if (resource === 'runtime/status') return strict401.promise;
        return Promise.resolve(null);
      });
      await act(async () => {
        renderer = create(
          <StrictMode>
            <MemoryRouter>
              <RuntimeStatusPage
                client={{ ...client, get: strict401Get as PublicApiClient['get'] }}
                onUnauthorized={onUnauthorizedStrict}
              />
            </MemoryRouter>
          </StrictMode>
        );
      });
      expect(strict401Get.mock.calls.filter(([path]) => path === 'runtime/status')).toHaveLength(1);
      await act(async () => {
        strict401.reject(new PublicApiError('authentication'));
      });
      expect(onUnauthorizedStrict).toHaveBeenCalledTimes(1);
      await act(async () => renderer!.unmount());
      renderer = undefined;

      // 2. StrictMode first-screen network error deduplication.
      const strictNet = deferred<never>();
      const strictNetGet = vi.fn((resource: string) => {
        if (resource === 'runtime/status') return strictNet.promise;
        return Promise.resolve(null);
      });
      await act(async () => {
        renderer = create(
          <StrictMode>
            <MemoryRouter>
              <RuntimeStatusPage client={{ ...client, get: strictNetGet as PublicApiClient['get'] }} />
            </MemoryRouter>
          </StrictMode>
        );
      });
      expect(strictNetGet.mock.calls.filter(([path]) => path === 'runtime/status')).toHaveLength(1);
      await act(async () => {
        strictNet.reject(new PublicApiError('network'));
      });
      expect(JSON.stringify(renderer!.toJSON())).toContain(
        i18n.t('runtime_status.unknown_happened', {
          defaultValue: 'The latest gateway observation is unavailable.',
        })
      );
      await act(async () => renderer!.unmount());
      renderer = undefined;

      // 3. Real unmount before delayed 401 settles must not invoke onUnauthorized.
      const delayed401 = deferred<never>();
      const onUnauthorizedUnmounted = vi.fn();
      const delayed401Get = vi.fn((resource: string) => {
        if (resource === 'runtime/status') return delayed401.promise;
        return Promise.resolve(null);
      });
      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <RuntimeStatusPage
              client={{ ...client, get: delayed401Get as PublicApiClient['get'] }}
              onUnauthorized={onUnauthorizedUnmounted}
            />
          </MemoryRouter>
        );
      });
      await act(async () => renderer!.unmount());
      renderer = undefined;
      await act(async () => {
        delayed401.reject(new PublicApiError('authentication'));
      });
      expect(onUnauthorizedUnmounted).not.toHaveBeenCalled();

      // 4. Two concurrent instances & older request finally: older status response must not pollute SWR,
      //    poison newer write token, or clear loading while a newer status request is still pending.
      clearSwrCache();
      const swrScopeKey = buildSwrScopeKey([base, useAuthStore.getState().sessionMode, managementKey]);
      const instanceOneStatus = deferred<RuntimeStatusResponse>();
      const instanceTwoStatus = deferred<RuntimeStatusResponse>();
      let statusCallCount = 0;
      const sharedGet = vi.fn((resource: string) => {
        if (resource === 'runtime/status') {
          statusCallCount += 1;
          return statusCallCount === 1 ? instanceOneStatus.promise : instanceTwoStatus.promise;
        }
        return Promise.resolve(null);
      });
      const sharedClient: PublicApiClient = {
        ...client,
        get: sharedGet as PublicApiClient['get'],
      };
      let firstInstance: ReactTestRenderer | undefined;
      try {
        await act(async () => {
          firstInstance = create(
            <MemoryRouter>
              <RuntimeStatusPage client={sharedClient} />
            </MemoryRouter>
          );
          renderer = create(
            <MemoryRouter>
              <RuntimeStatusPage client={sharedClient} />
            </MemoryRouter>
          );
        });
        expect(statusCallCount).toBe(2);

        await act(async () => {
          instanceOneStatus.resolve({ ...embeddedStatus(), status: 'degraded' });
        });
        expect(readSwrSnapshot(swrScopeKey, ['runtime-status'])).toBeNull();
        // Second instance is still awaiting instanceTwoStatus and remains in loading state.
        expect(
          renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).children
        ).toContain(i18n.t('runtime_status.loading', { defaultValue: 'Loading' }));

        await act(async () => {
          instanceTwoStatus.resolve({ ...embeddedStatus(), status: 'healthy' });
        });
        expect(
          readSwrSnapshot<{ status: RuntimeStatusResponse }>(swrScopeKey, [
            'runtime-status',
          ])?.data.status.status
        ).toBe('healthy');
      } finally {
        if (firstInstance) {
          await act(async () => firstInstance!.unmount());
        }
      }

      // 5. Same-instance older status finally & same-value reconnect discard stale success/loading/SWR write.
      await act(async () => renderer!.unmount());
      renderer = undefined;
      clearSwrCache();
      const firstStatus = deferred<RuntimeStatusResponse>();
      const secondStatus = deferred<RuntimeStatusResponse>();
      let seqCount = 0;
      const reconnectGet = vi.fn((resource: string) => {
        if (resource === 'runtime/status') {
          seqCount += 1;
          return seqCount === 1 ? firstStatus.promise : secondStatus.promise;
        }
        return Promise.resolve(null);
      });
      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <RuntimeStatusPage client={{ ...client, get: reconnectGet as PublicApiClient['get'] }} />
          </MemoryRouter>
        );
      });
      let header!: Promise<PromiseSettledResult<void>[]>;
      await act(async () => {
        header = Promise.allSettled([triggerHeaderRefresh()]);
      });
      expect(seqCount).toBe(2);
      await act(async () => {
        firstStatus.resolve({ ...embeddedStatus(), status: 'degraded' });
      });
      // Older request's finally must not clear loading or publish degraded while secondStatus is pending.
      expect(
        renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).children
      ).toContain(i18n.t('runtime_status.loading', { defaultValue: 'Loading' }));
      expect(readSwrSnapshot(swrScopeKey, ['runtime-status'])).toBeNull();

      await act(async () => {
        useAuthStore.setState({ connectionStatus: 'disconnected' });
        useAuthStore.setState({ connectionStatus: 'connected' });
      });
      // Complete the same batch after its owning session has been invalidated.
      await act(async () => {
        secondStatus.resolve({ ...embeddedStatus(), status: 'healthy' });
        await expect(header).resolves.toEqual([{ status: 'fulfilled', value: undefined }]);
      });
      expect(readSwrSnapshot(swrScopeKey, ['runtime-status'])).toBeNull();
    });
  });
});
describe('RuntimeStatusPage state wording', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    availabilityMock.managerServiceAvailable = false;
    availabilityMock.managerServiceBase = '';
    await i18n.changeLanguage('zh-CN');
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      setInterval,
      clearInterval,
      location: { hash: '', search: '' },
    });
    vi.stubGlobal('document', {
      visibilityState: 'visible',
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    // Unmounting cancels the poll, but a refresh that is already awaiting its
    // reads still settles its state later; flush it before the stubbed globals
    // (window, document) go away, so it cannot run against a bare test context.
    await act(async () => {});
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function mount(client: PublicApiClient) {
    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <RuntimeStatusPage client={client} credential="admin-secret" />
        </MemoryRouter>
      );
    });
  }

  function stateNode(testID: string) {
    return renderer!.root.findByProps({ 'data-testid': testID }).props.children as string;
  }

  function statusClient(status: unknown, operationState = 'running'): PublicApiClient {
    return {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') return status;
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(async () => ({ action: 'start', state: operationState })),
      put: vi.fn(),
    } as unknown as PublicApiClient;
  }

  // The text of an operation line, which is a sentence plus an optional trailing
  // note, so the strings it renders are read out of the node.
  function operationText() {
    const children = renderer!.root.findByProps({
      'data-testid': 'runtime-status-operation',
    }).props.children as unknown;
    return (Array.isArray(children) ? children : [children])
      .filter((child): child is string => typeof child === 'string')
      .join('');
  }

  // This language's own entry, without the zh-CN fallback: a missing key comes
  // back as the key itself, so a state that only appears translated because the
  // default language filled the gap cannot pass.
  function ownText(language: string, key: string, vars?: Record<string, string>) {
    return i18n.t(key, { lng: language, fallbackLng: false, ...vars });
  }

  // One observation per state, mounted fresh so each one is rendered by the page
  // exactly as it renders a real response.
  async function renderObservation(
    status: string,
    gateway: Record<string, unknown> = { state: status, ready: status === 'ready' }
  ) {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await mount(
      statusClient({
        mode: 'embedded',
        status,
        observedAt: '2026-11-09T00:00:00Z',
        manager: { state: status },
        gateway,
      })
    );
  }

  it('names the Manager and gateway states in the console language, never the wire value', async () => {
    await mount(
      statusClient({
        mode: 'embedded',
        status: 'ready',
        observedAt: '2026-11-09T00:00:00Z',
        manager: { state: 'ready' },
        gateway: { state: 'offline', ready: false },
      })
    );

    expect(stateNode('runtime-status-state')).toBe(
      i18n.t('runtime_status.state_ready', { lng: 'zh-CN' })
    );
    expect(stateNode('runtime-status-manager-state')).toBe(
      i18n.t('runtime_status.state_ready', { lng: 'zh-CN' })
    );
    expect(stateNode('runtime-status-gateway-state')).toBe(
      i18n.t('runtime_status.state_offline', { lng: 'zh-CN' })
    );
    expect(stateNode('runtime-status-gateway-state')).not.toBe('offline');

    await act(async () => {
      await i18n.changeLanguage('en');
    });
    expect(stateNode('runtime-status-state')).toBe(
      i18n.t('runtime_status.state_ready', { lng: 'en' })
    );
    expect(stateNode('runtime-status-gateway-state')).toBe(
      i18n.t('runtime_status.state_offline', { lng: 'en' })
    );

    await act(async () => {
      await i18n.changeLanguage('ru');
    });
    expect(stateNode('runtime-status-gateway-state')).toBe(
      i18n.t('runtime_status.state_offline', { lng: 'ru' })
    );
  });

  it('names a running operation in the console language', async () => {
    // The Manager reports `running` while an operation is in flight; an unnamed
    // state would print the wire word in every language.
    const mounted = statusClient({
      mode: 'embedded',
      status: 'ready',
      manager: { state: 'ready' },
      gateway: { state: 'offline', ready: false, capabilities: ['start', 'stop'] },
    });
    await mount(mounted);
    await act(async () => {
      await renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
    });

    expect(operationText()).toContain(i18n.t('runtime_status.operation_running', { lng: 'zh-CN' }));
    expect(operationText()).not.toMatch(/\brunning\b/);
  });

  it.each(['zh-CN', 'zh-TW', 'en', 'ru'])(
    'renders every Manager, gateway and operation state in %s',
    async (language) => {
      await act(async () => {
        await i18n.changeLanguage(language);
      });

      // The Manager's closed state set, rendered one observation at a time. The
      // expected sentence is looked up in this language without the zh-CN
      // fallback, so an entry this language does not carry renders as the key
      // instead of the default language's sentence and fails here.
      for (const state of ['ready', 'offline', 'starting', 'unknown'] as const) {
        await renderObservation(state);
        const key = `runtime_status.state_${state}`;
        const expected = ownText(language, key);
        expect(expected, key).not.toBe(key);
        for (const testID of [
          'runtime-status-state',
          'runtime-status-manager-state',
          'runtime-status-gateway-state',
        ]) {
          expect(stateNode(testID), `${testID}/${language}`).toBe(expected);
          // The wire word is never what the page shows an operator.
          expect(stateNode(testID), `${testID}/${language}`).not.toBe(state);
        }
      }

      // The operation states a Start leaves on screen, driven through the same
      // button an operator presses rather than through the label helper.
      for (const state of ['accepted', 'running', 'succeeded', 'failed'] as const) {
        if (renderer) {
          await act(async () => renderer!.unmount());
          renderer = undefined;
        }
        await mount(
          statusClient(
            {
              mode: 'embedded',
              status: 'ready',
              observedAt: '2026-11-09T00:00:00Z',
              manager: { state: 'ready' },
              gateway: { state: 'offline', ready: false, capabilities: ['start', 'stop'] },
            },
            state
          )
        );
        await act(async () => {
          await renderer!.root
            .findByProps({ 'data-testid': 'runtime-status-start' })
            .props.onClick();
        });

        const key = `runtime_status.operation_${state}`;
        const expectedState = ownText(language, key);
        expect(expectedState, key).not.toBe(key);
        expect(expectedState, key).not.toBe(state);
        const expected = ownText(language, 'runtime_status.operation_status', {
          action: ownText(language, 'runtime_status.start'),
          state: expectedState,
        });
        // The line is this language's sentence, not a key left unresolved.
        expect(expected, key).not.toContain('runtime_status.');
        expect(operationText(), `${key}/${language}`).toBe(expected);
      }
    }
  );
});

describe('RuntimeStatusPage manual_intervention recovery CTA', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    availabilityMock.managerServiceAvailable = false;
    availabilityMock.managerServiceBase = '';
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      setInterval,
      clearInterval,
      location: { hash: '', search: '' },
    });
    vi.stubGlobal('document', {
      visibilityState: 'visible',
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await act(async () => {});
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function mount(client: PublicApiClient) {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <RuntimeStatusPage client={client} credential="admin-secret" />
        </MemoryRouter>
      );
      await Promise.resolve();
      await Promise.resolve();
    });
  }
  it('surfaces a Start gateway CTA in the anomaly banner when offline in manual_intervention', async () => {
    const post = vi.fn(async () => ({
      operationId: 'op-recover-start',
      operationType: 'start',
      state: 'succeeded',
    }));
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            ...embeddedStatus(),
            status: 'ready',
            gateway: {
              state: 'offline',
              ready: false,
              capabilities: ['start'],
              recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client);

    const anomaly = renderer!.root.findByProps({ 'data-testid': 'runtime-status-anomaly' });
    expect(anomaly.props.className).toContain('is-danger');
    const recoverBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' });
    expect(recoverBtn).toBeTruthy();

    await act(async () => {
      await recoverBtn.props.onClick();
    });
    expect(post).toHaveBeenCalledWith(
      'runtime/operations',
      expect.objectContaining({ action: 'start' }),
      { kind: 'admin', value: 'admin-secret' }
    );
  });

  it('surfaces a Restart gateway CTA and opens confirmation when non-offline in manual_intervention', async () => {
    const post = vi.fn(async () => ({
      operationId: 'op-recover-restart',
      operationType: 'restart',
      state: 'succeeded',
    }));
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            ...embeddedStatus(),
            status: 'ready',
            gateway: {
              state: 'starting',
              ready: false,
              capabilities: ['restart'],
              recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client);

    const recoverBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' });
    await act(async () => {
      await recoverBtn.props.onClick();
    });
    expect(post).not.toHaveBeenCalled();
    const confirmation = useNotificationStore.getState().confirmation;
    expect(confirmation.isOpen).toBe(true);
    expect(confirmation.options?.onConfirm).toBeTypeOf('function');
    await act(async () => {
      await confirmation.options?.onConfirm();
    });
    expect(post).toHaveBeenCalledWith(
      'runtime/operations',
      expect.objectContaining({ action: 'restart' }),
      { kind: 'admin', value: 'admin-secret' }
    );
  });

  it('does not render manual recovery CTA when recovery is armed', async () => {
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            ...embeddedStatus(),
            gateway: {
              state: 'starting',
              ready: false,
              capabilities: ['restart'],
              recovery: { state: 'armed', attemptsRemaining: 2 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-anomaly-recover' })
    ).toHaveLength(0);
  });

  it('disables the recovery CTA and prevents duplicate requests while an operation submission is in flight', async () => {
    let resolvePost!: (value: unknown) => void;
    const post = vi.fn(
      () =>
        new Promise((resolve) => {
          resolvePost = resolve;
        })
    );
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            ...embeddedStatus(),
            status: 'ready',
            gateway: {
              state: 'offline',
              ready: false,
              capabilities: ['start'],
              recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client);

    const recoverBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' });
    expect(recoverBtn.props.disabled).toBe(false);

    await act(async () => {
      void recoverBtn.props.onClick();
      void recoverBtn.props.onClick();
      await Promise.resolve();
    });

    expect(post).toHaveBeenCalledTimes(1);
    const pendingBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' });
    expect(pendingBtn.props.disabled).toBe(true);

    await act(async () => {
      resolvePost({
        operationId: 'op-recover-start',
        operationType: 'start',
        state: 'succeeded',
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    const settledBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' });
    expect(settledBtn.props.disabled).toBe(false);
  });
});

describe('RuntimeStatusPage current observation vs lastKnown and confirmation invalidation', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    clearSwrCache();
    useNotificationStore.getState().clearAll();
    useNotificationStore.getState().hideConfirmation();
    await i18n.changeLanguage('en');
    availabilityMock.managerServiceAvailable = false;
    availabilityMock.managerServiceBase = '';
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      setInterval,
      clearInterval,
      location: { hash: '', search: '' },
    });
    vi.stubGlobal('document', {
      visibilityState: 'visible',
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await act(async () => {});
    clearSwrCache();
    useNotificationStore.getState().clearAll();
    useNotificationStore.getState().hideConfirmation();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  async function mount(
    client: PublicApiClient,
    routeActive = true,
    onUnauthorized?: () => void
  ) {
    if (renderer) {
      await act(async () => renderer!.unmount());
      renderer = undefined;
    }
    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={routeActive}>
          <MemoryRouter>
            <RuntimeStatusPage
              client={client}
              credential="admin-secret"
              onUnauthorized={onUnauthorized}
            />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });
  }

  function gatewaySubtitleText(): string {
    const gatewayTitle = i18n.t('runtime_status.gateway', { lng: 'en' });
    const cardTitles = renderer!.root.findAllByProps({ className: 'runtime-card-titles' });
    const gatewayHeading = cardTitles.find(
      (node) => node.findByType('h2').props.children === gatewayTitle
    );
    if (!gatewayHeading) throw new Error('CPA gateway card heading not found');
    return gatewayHeading.findByType('small').props.children as string;
  }

  function diagnosticJson(): Record<string, unknown> {
    const raw = renderer!.root.findByProps({ className: 'runtime-snapshot-pre' }).props
      .children as string;
    return JSON.parse(raw) as Record<string, unknown>;
  }

  it('keeps unknown observations strictly unknown while preserving lastKnown only in diagnostic details', async () => {
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/status') {
          return {
            mode: 'embedded' as const,
            status: 'unknown',
            observedAt: '2026-11-19T11:20:14Z',
            manager: { state: 'ready' },
            errorCode: 'runtime_unreachable',
            lastKnown: {
              identity: 'embedded-default',
              generation: 4,
              protocolVersion: 'v1',
              state: 'ready',
              ready: true,
              version: '8.1.29',
              artifactId: DIGEST,
              capabilities: ['restart', 'stop'],
              recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
            },
          };
        }
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-manager-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));

    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(gatewaySubtitleText()).not.toBe(i18n.t('runtime_status.ready', { lng: 'en' }));
    expect(gatewaySubtitleText()).not.toBe(i18n.t('runtime_status.not_ready', { lng: 'en' }));

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-version' }).props.children
    ).toBe('—');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-recovery' }).props.children
    ).toBe('—');
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-artifact-digest-btn' })
    ).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-details-meta-strip' })
    ).toHaveLength(0);

    // lastKnown must not grant lifecycle actions or fallback recovery CTAs.
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-start' })).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-anomaly-recover' })
    ).toHaveLength(0);

    const anomalyDescriptions = renderer!.root
      .findByProps({ 'data-testid': 'runtime-status-anomaly' })
      .findAllByType('dd')
      .map((node) => node.props.children);
    expect(anomalyDescriptions).toEqual([
      i18n.t('runtime_status.unknown_happened', { lng: 'en' }),
      i18n.t('runtime_status.unknown_impact', { lng: 'en' }),
      i18n.t('runtime_status.unknown_next', { lng: 'en' }),
    ]);

    // lastKnown remains available in the explicit diagnostic JSON disclosure.
    const snapshot = diagnosticJson();
    expect(snapshot.status).toBe('unknown');
    expect(snapshot.errorCode).toBe('runtime_unreachable');
    expect(snapshot).not.toHaveProperty('gateway');
    expect(snapshot.lastKnown).toMatchObject({
      identity: 'embedded-default',
      state: 'ready',
      ready: true,
      version: '8.1.29',
    });
  });

  it('transitions to unknown on HTTP disconnect without SWR resurrection and restores offline/start and known-ready capabilities on recovery', async () => {
    type StepMode = 'ready' | 'http_fail' | 'pending_reconnect' | 'offline_manual' | 'recovered_ready';
    let step: StepMode = 'ready';
    let resolvePendingReconnect!: (value: unknown) => void;

    const post = vi.fn(async (resource: string, body: unknown) => {
      expect(resource).toBe('runtime/operations');
      const payload = body as { action: string; requestId: string };
      return {
        requestId: payload.requestId,
        action: payload.action,
        operationId: `op-${payload.action}`,
        state: 'succeeded',
      };
    });

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        if (resource !== 'runtime/status') throw new Error(`unexpected resource ${resource}`);
        if (step === 'ready' || step === 'recovered_ready') {
          return {
            mode: 'embedded' as const,
            status: 'ready',
            observedAt: '2026-11-19T12:00:00Z',
            manager: { state: 'ready' },
            gateway: {
              identity: 'embedded-default',
              generation: 2,
              protocolVersion: 'v1',
              state: 'ready',
              ready: true,
              version: '8.1.29',
              artifactId: DIGEST,
              capabilities: ['restart', 'stop'],
              recovery: { state: 'armed', attemptsRemaining: 3 },
            },
          };
        }
        if (step === 'http_fail') {
          throw new PublicApiError('http', 502);
        }
        if (step === 'pending_reconnect') {
          return new Promise((resolve) => {
            resolvePendingReconnect = resolve;
          });
        }
        return {
          mode: 'embedded' as const,
          status: 'offline',
          observedAt: '2026-11-19T12:01:00Z',
          manager: { state: 'ready' },
          gateway: {
            identity: 'embedded-default',
            generation: 3,
            protocolVersion: 'v1',
            state: 'offline',
            ready: false,
            version: '8.1.29',
            capabilities: ['start', 'stop'],
            recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
          },
        };
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    // 1) Initial known-ready state
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.ready', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.disabled
    ).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(false);

    // 2) Production disconnect (HTTP 502 on poll)
    step = 'http_fail';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-manager-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-version' }).props.children
    ).toBe('—');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-recovery' }).props.children
    ).toBe('—');
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    const disconnectedSnapshot = diagnosticJson();
    expect(disconnectedSnapshot.status).toBe('unknown');
    expect(disconnectedSnapshot.errorCode).toBe('manager_unreachable');
    expect(disconnectedSnapshot).not.toHaveProperty('gateway');
    expect(disconnectedSnapshot.lastKnown).toMatchObject({
      state: 'ready',
      ready: true,
      version: '8.1.29',
    });

    // 3) Navigating away and remounting while reconnect is still in flight must not resurrect stale Ready from SWR
    step = 'pending_reconnect';
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);

    // 4) Reconnect resolves to known offline + manual_intervention -> Start & recovery CTA restored
    step = 'offline_manual';
    await act(async () => {
      resolvePendingReconnect({
        mode: 'embedded' as const,
        status: 'offline',
        observedAt: '2026-11-19T12:01:00Z',
        manager: { state: 'ready' },
        gateway: {
          identity: 'embedded-default',
          generation: 3,
          protocolVersion: 'v1',
          state: 'offline',
          ready: false,
          version: '8.1.29',
          capabilities: ['start', 'stop'],
          recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
        },
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-manager-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.not_ready', { lng: 'en' }));
    const startBtn = renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' });
    expect(startBtn.props.disabled).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-anomaly-recover' }).props.disabled
    ).toBe(false);

    // Clicking Start recovers to known-ready and restores Restart/Stop capability matrix
    step = 'recovered_ready';
    await act(async () => {
      await startBtn.props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(post).toHaveBeenCalledTimes(1);
    expect(post).toHaveBeenCalledWith(
      'runtime/operations',
      expect.objectContaining({ action: 'start' }),
      { kind: 'admin', value: 'admin-secret' }
    );
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.ready', { lng: 'en' }));
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-anomaly' })).toHaveLength(
      0
    );
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.disabled
    ).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(false);
  });

  it('expires open confirmations when observation becomes unknown (payload or HTTP failure), blocks clicks after expiry, and never revives old confirmations after recovery', async () => {
    let mode: 'ready' | 'unknown_payload' | 'http_fail' = 'ready';
    const post = vi.fn(async (_resource: string, body: unknown) => {
      const payload = body as { action: string; requestId: string };
      return {
        requestId: payload.requestId,
        action: payload.action,
        operationId: `op-${payload.action}`,
        state: 'succeeded',
      };
    });

    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        if (resource !== 'runtime/status') throw new Error(`unexpected resource ${resource}`);
        if (mode === 'http_fail') {
          throw new PublicApiError('network');
        }
        if (mode === 'unknown_payload') {
          return {
            mode: 'embedded' as const,
            status: 'unknown',
            observedAt: '2026-11-19T12:00:00Z',
            manager: { state: 'ready' },
            errorCode: 'runtime_unreachable',
            lastKnown: {
              state: 'online',
              ready: true,
              capabilities: ['restart', 'stop'],
            },
          };
        }
        return embeddedStatus();
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client);

    // Case A: Open Stop confirmation, keep it alive across a healthy poll, then expire on unknown payload
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleStopConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    // Healthy poll preserves the active confirmation
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);

    // Observation becomes unknown with lastKnown -> confirmation closes and expires
    mode = 'unknown_payload';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(useNotificationStore.getState().confirmation.options).toBeNull();

    // Clicking captured confirmation while expired sends 0 mutations
    await act(async () => {
      await staleStopConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Recovery back to ready must neither reopen the old confirmation nor re-arm its callback
    mode = 'ready';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_online', { lng: 'en', defaultValue: 'online' }));
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);

    await act(async () => {
      await staleStopConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Case B: Open Restart confirmation, expire via HTTP/network failure, recover, verify old cannot revive and fresh confirm works
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleRestartConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    mode = 'http_fail';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);

    await act(async () => {
      await staleRestartConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    mode = 'ready';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleRestartConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Fresh confirmation after recovery executes cleanly
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.onClick();
    });
    const freshConfirm = useNotificationStore.getState().confirmation.options?.onConfirm;
    expect(freshConfirm).toBeTypeOf('function');
    await act(async () => {
      await freshConfirm!();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(1);
    expect(post).toHaveBeenCalledWith(
      'runtime/operations',
      expect.objectContaining({ action: 'restart' }),
      { kind: 'admin', value: 'admin-secret' }
    );
  });

  it('preserves read-only External mode without lifecycle controls and reports unknown instead of lastKnown when External observation fails', async () => {
    let externalUnknown = false;
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        if (resource !== 'runtime/status') throw new Error(`unexpected resource ${resource}`);
        if (externalUnknown) {
          return {
            mode: 'external' as const,
            status: 'unknown',
            observedAt: '2026-11-19T12:00:00Z',
            manager: { state: 'ready' },
            errorCode: 'runtime_unreachable',
            lastKnown: {
              state: 'ready',
              ready: true,
              version: '8.1.29',
              versionSupport: 'supported',
              writeBlocked: false,
            },
          };
        }
        return {
          mode: 'external' as const,
          status: 'ready',
          observedAt: '2026-11-19T12:00:00Z',
          manager: { state: 'ready' },
          gateway: {
            state: 'ready',
            ready: true,
            version: '8.1.29',
            versionSupport: 'supported',
            writeBlocked: false,
          },
        };
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.management_reachable', { lng: 'en' }));
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-start' })).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    externalUnknown = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));

    const versionGrid = renderer!.root.findByProps({
      'data-testid': 'runtime-status-cpa-version',
    });
    const ddValues = versionGrid.findAllByType('dd').map((node) => node.props.children);
    const unknownText = i18n.t('runtime_status.unknown', { lng: 'en' });
    expect(ddValues).toEqual([unknownText, unknownText, unknownText]);

    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-start' })).toHaveLength(0);
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);
  });

  it('treats missing or gateway.state="unknown" payloads as unknown even if top-level status or lastKnown appears ready', async () => {
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        if (resource === 'runtime/status') {
          return {
            mode: 'embedded' as const,
            status: 'ready',
            observedAt: '2026-11-19T12:00:00Z',
            manager: { state: 'ready' },
            gateway: {
              state: 'unknown',
              ready: false,
              capabilities: ['restart', 'stop'],
            },
            lastKnown: {
              state: 'ready',
              ready: true,
              capabilities: ['restart', 'stop'],
            },
          };
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn(),
      put: vi.fn(),
    };

    await mount(client);

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);
    const anomalyDescriptions = renderer!.root
      .findByProps({ 'data-testid': 'runtime-status-anomaly' })
      .findAllByType('dd')
      .map((node) => node.props.children);
    expect(anomalyDescriptions).toEqual([
      i18n.t('runtime_status.unknown_happened', { lng: 'en' }),
      i18n.t('runtime_status.unknown_impact', { lng: 'en' }),
      i18n.t('runtime_status.unknown_next', { lng: 'en' }),
    ]);
  });

  it('does not clobber another component confirmation when runtime observation expires and invalidates owned confirmation across route deactivation', async () => {
    let disconnected = false;
    const post = vi.fn();
    const client: PublicApiClient = {
      get: vi.fn(async (resource: string) => {
        if (resource === 'runtime/artifact') throw new PublicApiError('network');
        if (resource === 'runtime/status') {
          if (disconnected) throw new PublicApiError('network');
          return embeddedStatus();
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client, true);

    // 1) Route deactivation closes our confirmation and prevents revival upon reactivation
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    const deactivatedStaleConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={false}>
          <MemoryRouter>
            <RuntimeStatusPage client={client} credential="admin-secret" />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);

    await act(async () => {
      renderer!.update(
        <RouteActivityContext.Provider value={true}>
          <MemoryRouter>
            <RuntimeStatusPage client={client} credential="admin-secret" />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await deactivatedStaleConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // 2) Superseding foreign confirmation stays open when runtime observation fails
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    const supersededConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;
    const foreignOptions = {
      title: 'Other workspace confirmation',
      message: 'Owned by another screen',
      onConfirm: vi.fn(),
    };
    await act(async () => {
      useNotificationStore.getState().showConfirmation(foreignOptions);
    });

    disconnected = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);

    await act(async () => {
      await supersededConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();
    expect(useNotificationStore.getState().confirmation.options).toBe(foreignOptions);
  });

  it('invalidates open confirmations immediately when status becomes unknown or withdraws capability while runtime/artifact stays pending, sends 0 POSTs before and after recovery, and consumes late artifact rejections', async () => {
    const bundledArtifact = {
      schemaVersion: 1,
      pinned: { version: '8.1.29', artifactId: DIGEST },
      active: { artifactId: DIGEST, origin: 'bundled' as const },
      required: false,
      operation: null,
      cdnPresets: [],
    };
    const acquiredArtifact = {
      schemaVersion: 1,
      pinned: { version: '8.1.29', artifactId: DIGEST },
      active: { artifactId: DIGEST, origin: 'acquired' as const },
      required: false,
      operation: null,
      cdnPresets: [],
    };
    type PollPhase = 'initial_ready' | 'unknown_artifact_pending' | 'recovered_ready' | 'withdrawn_stop_pending' | 'restored_stop';
    let phase: PollPhase = 'initial_ready';
    let rejectSlowUnknownArtifact!: (reason?: unknown) => void;
    let resolveSlowCapabilityArtifact!: (value: unknown) => void;
    const post = vi.fn();

    const client: PublicApiClient = {
      get: vi.fn((resource: string) => {
        if (resource === 'runtime/status') {
          if (phase === 'unknown_artifact_pending') {
            return Promise.resolve({
              mode: 'embedded' as const,
              status: 'unknown',
              observedAt: '2026-11-19T12:01:00Z',
              manager: { state: 'ready' },
              errorCode: 'runtime_unreachable',
              lastKnown: {
                state: 'ready',
                ready: true,
                version: '8.1.29',
                artifactId: DIGEST,
                capabilities: ['restart', 'stop'],
              },
            });
          }
          if (phase === 'withdrawn_stop_pending') {
            return Promise.resolve({
              mode: 'embedded' as const,
              status: 'ready',
              observedAt: '2026-11-19T12:03:00Z',
              manager: { state: 'ready' },
              gateway: {
                state: 'ready',
                ready: true,
                version: '8.1.29',
                artifactId: DIGEST,
                capabilities: ['restart'],
              },
            });
          }
          return Promise.resolve({
            mode: 'embedded' as const,
            status: 'ready',
            observedAt: '2026-11-19T12:04:00Z',
            manager: { state: 'ready' },
            gateway: {
              state: 'ready',
              ready: true,
              version: '8.1.29',
              artifactId: DIGEST,
              capabilities: ['restart', 'stop'],
            },
          });
        }
        if (resource === 'runtime/artifact') {
          if (phase === 'unknown_artifact_pending') {
            return new Promise((_resolve, reject) => {
              rejectSlowUnknownArtifact = reject;
            });
          }
          if (phase === 'withdrawn_stop_pending') {
            return new Promise((resolve) => {
              resolveSlowCapabilityArtifact = resolve;
            });
          }
          if (phase === 'recovered_ready' || phase === 'restored_stop') {
            return Promise.resolve(acquiredArtifact);
          }
          return Promise.resolve(bundledArtifact);
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-engine-source-value' }).props
        .children
    ).toBe(i18n.t('runtime_status.engine_source_bundled', { lng: 'en' }));

    // 1) Open Stop confirmation, then status returns Unknown while runtime/artifact stays pending
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleUnknownConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    phase = 'unknown_artifact_pending';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Status published immediately without waiting for runtime/artifact
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    // Clicking captured confirmation while artifact is still pending produces 0 POSTs
    await act(async () => {
      await staleUnknownConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Recover back to Ready while the previous artifact request is still pending
    phase = 'recovered_ready';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);

    // Clicking old confirmation after recovery still produces 0 POSTs
    await act(async () => {
      await staleUnknownConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Late rejection from the older request's artifact promise is consumed cleanly without clobbering newer artifact
    await act(async () => {
      rejectSlowUnknownArtifact(new PublicApiError('network'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-engine-source-value' }).props
        .children
    ).toBe(i18n.t('runtime_status.engine_source_acquired', { lng: 'en' }));

    // 2) Open Stop confirmation, then status withdraws 'stop' capability while runtime/artifact stays pending
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleWithdrawnConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    phase = 'withdrawn_stop_pending';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(true);

    await act(async () => {
      await staleWithdrawnConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    phase = 'restored_stop';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    await act(async () => {
      await staleWithdrawnConfirm();
      await Promise.resolve();
    });
    expect(post).not.toHaveBeenCalled();

    // Late resolution of superseded artifact does not overwrite newer Acquired artifact
    await act(async () => {
      resolveSlowCapabilityArtifact(bundledArtifact);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-engine-source-value' }).props
        .children
    ).toBe(i18n.t('runtime_status.engine_source_acquired', { lng: 'en' }));
  });

  it('hands off 401/403 authentication errors immediately without waiting for pending runtime/artifact or writing transient unreachable snapshots', async () => {
    let unauthorized = false;
    let rejectSlowArtifact!: (reason?: unknown) => void;
    const onUnauthorized = vi.fn();
    const post = vi.fn();

    const client: PublicApiClient = {
      get: vi.fn((resource: string) => {
        if (resource === 'runtime/status') {
          if (unauthorized) {
            return Promise.reject(new PublicApiError('authentication', 401));
          }
          return Promise.resolve(embeddedStatus());
        }
        if (resource === 'runtime/artifact') {
          if (unauthorized) {
            return new Promise((_resolve, reject) => {
              rejectSlowArtifact = reject;
            });
          }
          return Promise.reject(new PublicApiError('network'));
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    await mount(client, true, onUnauthorized);

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleConfirm = useNotificationStore.getState().confirmation.options!.onConfirm;

    unauthorized = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Immediate auth handoff and confirmation invalidation while artifact is still pending
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(diagnosticJson().errorCode).toBeUndefined();

    await act(async () => {
      await staleConfirm();
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(post).not.toHaveBeenCalled();

    if (rejectSlowArtifact) {
      await act(async () => {
        rejectSlowArtifact(new PublicApiError('authentication', 401));
        await Promise.resolve();
        await Promise.resolve();
      });
    }
  });

  it('preserves in-flight status reads and SWR writes when POST fails with 409 or 503 across Unknown, Offline, and capability-withdrawn observations without resurrecting controls on remount', async () => {
    type GetMode = 'ready' | 'pending_in_flight' | 'pending_remount';
    let getMode: GetMode = 'ready';
    let resolveInFlightGet!: (value: unknown) => void;
    let rejectInFlightGet!: (reason?: unknown) => void;
    let resolveRemountGet!: (value: unknown) => void;
    let rejectPendingPost!: (reason?: unknown) => void;

    const readyPayload = {
      mode: 'embedded' as const,
      status: 'ready',
      observedAt: '2026-11-19T12:00:00Z',
      manager: { state: 'ready' },
      gateway: {
        identity: 'embedded-default',
        generation: 2,
        protocolVersion: 'v1',
        state: 'ready',
        ready: true,
        version: '8.1.29',
        artifactId: DIGEST,
        capabilities: ['restart', 'stop'],
        recovery: { state: 'armed', attemptsRemaining: 3 },
      },
    };

    const post = vi.fn(
      () =>
        new Promise((_resolve, reject) => {
          rejectPendingPost = reject;
        })
    );

    const client: PublicApiClient = {
      get: vi.fn((resource: string) => {
        if (resource === 'runtime/artifact') {
          return Promise.reject(new PublicApiError('network'));
        }
        if (resource !== 'runtime/status') {
          throw new Error(`unexpected resource ${resource}`);
        }
        if (getMode === 'pending_in_flight') {
          return new Promise((resolve, reject) => {
            resolveInFlightGet = resolve;
            rejectInFlightGet = reject;
          });
        }
        if (getMode === 'pending_remount') {
          return new Promise((resolve) => {
            resolveRemountGet = resolve;
          });
        }
        return Promise.resolve(readyPayload);
      }) as PublicApiClient['get'],
      post: post as PublicApiClient['post'],
      put: vi.fn(),
    };

    // Case A: POST fails with 409 while in-flight GET is running, then GET resolves to HTTP 200 Unknown
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    const confirmStop = useNotificationStore.getState().confirmation.options!.onConfirm;
    await act(async () => {
      void confirmStop();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(1);

    // Poll starts in-flight GET while POST is still pending
    getMode = 'pending_in_flight';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });

    // POST fails first with 409 Conflict
    await act(async () => {
      rejectPendingPost(new PublicApiError('http', 409));
      await Promise.resolve();
      await Promise.resolve();
    });

    // In-flight GET now returns HTTP 200 Unknown (with lastKnown Ready)
    await act(async () => {
      resolveInFlightGet({
        mode: 'embedded' as const,
        status: 'unknown',
        observedAt: '2026-11-19T12:00:35Z',
        manager: { state: 'ready' },
        errorCode: 'runtime_unreachable',
        lastKnown: readyPayload.gateway,
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    // Mounted page reflects Unknown and hides Ready lifecycle controls
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    // Remounting while fresh GET is still pending must not display Ready from SWR
    getMode = 'pending_remount';
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    // Restore Ready baseline for Case B
    await act(async () => {
      resolveRemountGet(readyPayload);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));

    // Case B: POST fails with 503 while in-flight GET is running, then GET fails with 502 (manager_unreachable)
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.onClick();
    });
    const confirmRestart = useNotificationStore.getState().confirmation.options!.onConfirm;
    await act(async () => {
      void confirmRestart();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(2);

    getMode = 'pending_in_flight';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });

    // POST fails first with 503 Service Unavailable
    await act(async () => {
      rejectPendingPost(new PublicApiError('http', 503));
      await Promise.resolve();
      await Promise.resolve();
    });

    // Even if a confirmation was opened before in-flight GET settled, in-flight GET rejection closes it and switches to Unknown
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);

    await act(async () => {
      rejectInFlightGet(new PublicApiError('http', 502));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-manager-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    // Remounting after POST 503 + GET 502 must also remain Unknown and never resurrect Ready
    getMode = 'pending_remount';
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_unknown', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.unknown_impact', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-stop' })).toHaveLength(0);

    // Restore Ready baseline for Case C
    await act(async () => {
      resolveRemountGet(readyPayload);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));

    // Case C: POST fails with 409 while in-flight GET is running, then GET resolves to known Offline
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    const confirmStopBeforeOffline = useNotificationStore.getState().confirmation.options!.onConfirm;
    await act(async () => {
      void confirmStopBeforeOffline();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(3);

    getMode = 'pending_in_flight';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });

    await act(async () => {
      rejectPendingPost(new PublicApiError('http', 409));
      await Promise.resolve();
      await Promise.resolve();
    });

    // Open a Restart confirmation before the in-flight GET resolves to Offline
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleRestartBeforeOffline =
      useNotificationStore.getState().confirmation.options!.onConfirm;

    await act(async () => {
      resolveInFlightGet({
        mode: 'embedded' as const,
        status: 'offline',
        observedAt: '2026-11-19T12:01:05Z',
        manager: { state: 'ready' },
        gateway: {
          identity: 'embedded-default',
          generation: 3,
          protocolVersion: 'v1',
          state: 'offline',
          ready: false,
          version: '8.1.29',
          capabilities: ['start'],
          recovery: { state: 'manual_intervention', attemptsRemaining: 0 },
        },
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(true);

    await act(async () => {
      await staleRestartBeforeOffline();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(3);

    // Remounting while fresh GET is pending must retain Offline from SWR and never resurrect Restart/Stop
    getMode = 'pending_remount';
    await mount(client);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-gateway-state' }).props.children
    ).toBe(i18n.t('runtime_status.state_offline', { lng: 'en' }));
    expect(gatewaySubtitleText()).toBe(i18n.t('runtime_status.not_ready', { lng: 'en' }));
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-restart' })
    ).toHaveLength(0);
    const remountOfflineStopBtn = renderer!.root.findByProps({
      'data-testid': 'runtime-status-stop',
    });
    expect(remountOfflineStopBtn.props.disabled).toBe(true);
    await act(async () => {
      remountOfflineStopBtn.props.onClick();
      await staleRestartBeforeOffline();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(post).toHaveBeenCalledTimes(3);

    // Restore Ready baseline for Case D
    await act(async () => {
      resolveRemountGet(readyPayload);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(false);

    // Case D: POST fails with 503 while in-flight GET is running, then GET withdraws 'stop' capability
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-restart' }).props.onClick();
    });
    const confirmRestartBeforeWithdrawn =
      useNotificationStore.getState().confirmation.options!.onConfirm;
    await act(async () => {
      void confirmRestartBeforeWithdrawn();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(4);

    getMode = 'pending_in_flight';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });

    await act(async () => {
      rejectPendingPost(new PublicApiError('http', 503));
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.onClick();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(true);
    const staleStopBeforeWithdrawn =
      useNotificationStore.getState().confirmation.options!.onConfirm;

    await act(async () => {
      resolveInFlightGet({
        ...readyPayload,
        observedAt: '2026-11-19T12:02:05Z',
        gateway: {
          ...readyPayload.gateway,
          generation: 4,
          capabilities: ['restart'],
        },
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-stop' }).props.disabled
    ).toBe(true);
    await act(async () => {
      await staleStopBeforeWithdrawn();
      await Promise.resolve();
    });
    expect(post).toHaveBeenCalledTimes(4);

    // Remounting while fresh GET is pending must retain withdrawn 'stop' capability and never re-enable Stop
    getMode = 'pending_remount';
    await mount(client);
    const remountWithdrawnStopBtn = renderer!.root.findByProps({
      'data-testid': 'runtime-status-stop',
    });
    expect(remountWithdrawnStopBtn.props.disabled).toBe(true);
    await act(async () => {
      remountWithdrawnStopBtn.props.onClick();
      await staleStopBeforeWithdrawn();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().confirmation.isOpen).toBe(false);
    expect(post).toHaveBeenCalledTimes(4);

    await act(async () => {
      resolveRemountGet(readyPayload);
      await Promise.resolve();
      await Promise.resolve();
    });
  });

  it('guards lifecycle POST, queryOperation, notifications, follow-up refresh, and busy state with active operation sequence across A -> B -> A scope transitions', async () => {
    const offlineStartable = {
      mode: 'embedded' as const,
      status: 'offline',
      observedAt: '2026-11-19T12:05:00Z',
      manager: { state: 'ready' },
      gateway: {
        identity: 'embedded-default',
        generation: 5,
        protocolVersion: 'v1',
        state: 'offline',
        ready: false,
        version: '8.1.29',
        capabilities: ['start'],
      },
    };

    const pendingPosts: Array<{
      resolve: (value: unknown) => void;
      reject: (reason?: unknown) => void;
      body: { action: string; requestId: string };
    }> = [];
    const pendingOpQueries: Array<{
      resolve: (value: unknown) => void;
      reject: (reason?: unknown) => void;
    }> = [];
    let statusReads = 0;
    const onUnauthorized = vi.fn();

    const client: PublicApiClient = {
      get: vi.fn((resource: string) => {
        if (resource === 'runtime/artifact') {
          return Promise.reject(new PublicApiError('network'));
        }
        if (resource === 'runtime/status') {
          statusReads += 1;
          return Promise.resolve(offlineStartable);
        }
        if (resource.startsWith('runtime/operations/')) {
          return new Promise((resolve, reject) => {
            pendingOpQueries.push({ resolve, reject });
          });
        }
        throw new Error(`unexpected resource ${resource}`);
      }) as PublicApiClient['get'],
      post: vi.fn((_resource: string, body: unknown) => {
        return new Promise((resolve, reject) => {
          pendingPosts.push({
            resolve,
            reject,
            body: body as { action: string; requestId: string },
          });
        });
      }) as PublicApiClient['post'],
      put: vi.fn(),
    };

    const rerenderWithCredential = async (nextCredential: string) => {
      await act(async () => {
        renderer!.update(
          <RouteActivityContext.Provider value={true}>
            <MemoryRouter>
              <RuntimeStatusPage
                client={client}
                credential={nextCredential}
                onUnauthorized={onUnauthorized}
              />
            </MemoryRouter>
          </RouteActivityContext.Provider>
        );
        await Promise.resolve();
        await Promise.resolve();
      });
    };

    await act(async () => {
      renderer = create(
        <RouteActivityContext.Provider value={true}>
          <MemoryRouter>
            <RuntimeStatusPage
              client={client}
              credential="admin-a"
              onUnauthorized={onUnauthorized}
            />
          </MemoryRouter>
        </RouteActivityContext.Provider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    // 1) Start op #1 in scope A, transition A -> B -> A, start op #2 in returned A, then settle op #1
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
      await Promise.resolve();
    });
    expect(pendingPosts).toHaveLength(1);

    await rerenderWithCredential('admin-b');
    await rerenderWithCredential('admin-a');
    useNotificationStore.getState().clearAll();

    // Start op #2 in returned scope A -> busy=true
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
      await Promise.resolve();
    });
    expect(pendingPosts).toHaveLength(2);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.disabled
    ).toBe(true);

    // Stale op #1 rejects with 409 after A -> B -> A: no notification, must not unlock op #2
    await act(async () => {
      pendingPosts[0]!.reject(new PublicApiError('http', 409));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(useNotificationStore.getState().notifications).toHaveLength(0);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.disabled
    ).toBe(true);

    // Op #2 returns state='unknown' and starts queryOperation, then A -> B -> A occurs before queryOperation settles
    await act(async () => {
      pendingPosts[1]!.resolve({
        requestId: pendingPosts[1]!.body.requestId,
        action: 'start',
        operationId: 'op-2',
        state: 'unknown',
      });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(pendingOpQueries).toHaveLength(1);

    await rerenderWithCredential('admin-b');
    await rerenderWithCredential('admin-a');
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-operation' })
    ).toHaveLength(0);

    // 2) Also start op #3 in returned A, transition A -> B -> A while POST #3 itself is pending
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
      await Promise.resolve();
    });
    expect(pendingPosts).toHaveLength(3);

    await rerenderWithCredential('admin-b');
    await rerenderWithCredential('admin-a');
    const readsAfterReturn = statusReads;

    // Late queryOperation (from op #2) and late POST success (from op #3) must publish neither operation banner, auth callback, nor extra refresh
    await act(async () => {
      pendingOpQueries[0]!.resolve({
        requestId: pendingPosts[1]!.body.requestId,
        action: 'start',
        operationId: 'op-2',
        state: 'succeeded',
      });
      pendingPosts[2]!.resolve({
        requestId: pendingPosts[2]!.body.requestId,
        action: 'start',
        operationId: 'op-3',
        state: 'succeeded',
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-operation' })
    ).toHaveLength(0);
    expect(statusReads).toBe(readsAfterReturn);
    expect(onUnauthorized).not.toHaveBeenCalled();

    // 3) Stale queryOperation authentication error across A -> B -> A must neither fire onUnauthorized nor poison returned scope A
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
      await Promise.resolve();
    });
    expect(pendingPosts).toHaveLength(4);
    await act(async () => {
      pendingPosts[3]!.resolve({
        requestId: pendingPosts[3]!.body.requestId,
        action: 'start',
        operationId: 'op-4',
        state: 'unknown',
      });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(pendingOpQueries).toHaveLength(2);

    await rerenderWithCredential('admin-b');
    await rerenderWithCredential('admin-a');

    await act(async () => {
      pendingOpQueries[1]!.reject(new PublicApiError('authentication', 401));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(onUnauthorized).not.toHaveBeenCalled();

    // Returned scope A remains operational for a fresh Start
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-start' }).props.onClick();
      await Promise.resolve();
    });
    expect(pendingPosts).toHaveLength(5);
    await act(async () => {
      pendingPosts[4]!.resolve({
        requestId: pendingPosts[4]!.body.requestId,
        action: 'start',
        operationId: 'op-5',
        state: 'succeeded',
      });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-operation' })
    ).toHaveLength(1);
  });
});
