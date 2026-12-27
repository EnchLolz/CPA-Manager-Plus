import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PublicApiError, type PublicApiClient } from '@/fullweb/publicApi';
import i18n from '@/i18n';
import { RuntimeStatusPage } from './RuntimeStatusPage';
import { apiKeysApi } from '@/services/api/apiKeys';
import { modelsApi } from '@/services/api/models';
import { usageServiceApi } from '@/services/api/usageService';
import { memoryStorage } from './cpaUpdateTestFixtures';
import { useAuthStore, useConfigStore, useModelsStore, useNotificationStore } from '@/stores';
import { RouteActivityContext } from '@/router/routeActivity';
import { clearSwrCache } from '@/services/cache/swrCache';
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
  ])('renders engine version source for %s artifact state', async (_label, artifactPayload, key) => {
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

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-page' })
    ).toBeTruthy();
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

    expect(
      renderer!.root.findByProps({ 'data-testid': 'runtime-status-page' })
    ).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'runtime-status-engine-source' })
    ).toHaveLength(0);
    expect(JSON.stringify(renderer!.toJSON())).toContain('healthy');
  });
  it('uses prop credential in refreshUsageStatus when auth.managementKey is empty', async () => {
    availabilityMock.managerServiceAvailable = true;
    availabilityMock.managerServiceBase = 'https://manager.test';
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
      expect(
        summary.findAllByProps({ 'data-testid': 'runtime-copy-snapshot-btn' })
      ).toHaveLength(0);
    }
  });

  it('fetches models in manager_embedded mode even when apiKeys list is empty', async () => {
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

    const apiKeysSpy = vi.spyOn(apiKeysApi, 'list').mockResolvedValue([]);
    const fetchModelsSpy = vi
      .spyOn(modelsApi, 'fetchModels')
      .mockResolvedValue([{ name: 'gpt-4o' }, { name: 'claude-3-7-sonnet' }]);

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
      expect(fetchModelsSpy).toHaveBeenCalledWith(
        '/console/api/v2/cpamp',
        undefined,
        { Authorization: 'Bearer admin-secret' }
      );
      expect(useModelsStore.getState().models).toHaveLength(2);
      expect(renderer!.root.findByProps({ 'data-testid': 'runtime-models-card' })).toBeTruthy();
      expect(JSON.stringify(renderer!.toJSON())).toContain('gpt-4o');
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

      // Late resolution of initial refreshModels(false) must be ignored by refreshModelsSeqRef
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
    const pageChildren = renderer!.root.findByProps({ 'data-testid': 'runtime-status-page' }).children;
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
      await renderer!.root
        .findByProps({ 'data-testid': 'runtime-status-start' })
        .props.onClick();
    });

    expect(operationText()).toContain(
      i18n.t('runtime_status.operation_running', { lng: 'zh-CN' })
    );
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
    ).toBe(i18n.t('runtime_status.state_ready', { lng: 'en' }));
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

    await act(async () => {
      rejectSlowArtifact(new PublicApiError('authentication', 401));
      await Promise.resolve();
      await Promise.resolve();
    });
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
