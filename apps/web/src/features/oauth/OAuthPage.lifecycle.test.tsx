import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PluginListEntry } from '@/types';
import type * as PluginAssetsModule from '@/utils/pluginAssets';
import { OAuthPage } from './OAuthPage';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const { mocks } = vi.hoisted(() => ({
  mocks: {
    apiBase: 'http://cpa-a.local:8317',
    managementKey: 'key-a',
    startAuth: vi.fn(),
    getAuthStatus: vi.fn(),
    submitCallback: vi.fn(),
    cancelSession: vi.fn(),
    authFilesList: vi.fn(async () => ({ files: [] })),
    pluginList: vi.fn(async () => ({ plugins: [] })),
    ensureLoaded: vi.fn(async () => undefined),
    vertexImport: vi.fn(),
    showNotification: vi.fn(),
    navigate: vi.fn(),
    recordMutationMarker: vi.fn(),
    publishMutationRevision: vi.fn(),
    pollCallbacks: [] as Array<() => void | Promise<void>>,
    supportsPlugin: false,
    catalogPlugins: [] as PluginListEntry[],
    catalogPluginsEnabled: true,
    catalogStatus: undefined as
      | 'idle'
      | 'loading'
      | 'loaded'
      | 'error'
      | 'revoked'
      | undefined,
    catalogError: null as string | null,
    catalogLoaded: undefined as boolean | undefined,
    catalogLoading: false,
    catalogManifestsSettled: undefined as boolean | undefined,
  },
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => undefined },
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock('react-router-dom', () => ({
  useLocation: () => ({ key: 'lifecycle', pathname: '/oauth', search: '', hash: '' }),
  useNavigate: () => mocks.navigate,
}));

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    open,
    title,
    children,
    footer,
  }: {
    open: boolean;
    title?: React.ReactNode;
    children?: React.ReactNode;
    footer?: React.ReactNode;
  }) =>
    open ? (
      <div data-testid="modal">
        <div>{title}</div>
        <div>{children}</div>
        <div>{footer}</div>
      </div>
    ) : null,
}));

vi.mock('@/stores', () => {
  const readAuthState = () => ({
    apiBase: mocks.apiBase,
    managementKey: mocks.managementKey,
    connectionStatus: 'connected' as const,
    supportsPlugin: mocks.supportsPlugin,
  });
  const readCatalogState = () => {
    const state = readAuthState();
    const active = state.connectionStatus === 'connected' && Boolean(state.supportsPlugin);
    const loaded = mocks.catalogLoaded ?? active;
    const status =
      mocks.catalogStatus ??
      (mocks.catalogError
        ? ('error' as const)
        : mocks.catalogLoading
          ? ('loading' as const)
          : loaded
            ? ('loaded' as const)
            : ('idle' as const));
    return {
      scopeKey: active ? 'lifecycle-scope' : '',
      pluginsEnabled: mocks.catalogPluginsEnabled,
      plugins: mocks.catalogPlugins,
      manifestsByPluginId: {},
      manifestStatesByPluginId: {},
      status,
      loading: mocks.catalogLoading,
      loaded,
      manifestsSettled: mocks.catalogManifestsSettled ?? active,
      error: mocks.catalogError,
      lastFetchedAt: active ? 1 : null,
      ensureLoaded: mocks.ensureLoaded,
      invalidate: () => undefined,
      reset: () => undefined,
    };
  };
  const usePluginCatalogStore = Object.assign(
    (selector: (state: ReturnType<typeof readCatalogState>) => unknown) =>
      selector(readCatalogState()),
    {
      getState: readCatalogState,
      subscribe: () => () => undefined,
      setState: () => undefined,
    }
  );
  return {
    publishAccountCredentialMutationRevision: mocks.publishMutationRevision,
    usePluginCatalogStore,
    useAuthStore: Object.assign(
      (selector: (state: Record<string, unknown>) => unknown) => selector(readAuthState()),
      { getState: readAuthState }
    ),
    useNotificationStore: (
      selector?: (state: { showNotification: typeof mocks.showNotification }) => unknown
    ) => {
      const state = { showNotification: mocks.showNotification };
      return selector ? selector(state) : state;
    },
    useThemeStore: (selector: (state: { resolvedTheme: 'light' }) => unknown) =>
      selector({ resolvedTheme: 'light' }),
  };
});

vi.mock('@/services/api', () => ({
  oauthApi: {
    startAuth: mocks.startAuth,
    getAuthStatus: mocks.getAuthStatus,
    submitCallback: mocks.submitCallback,
    cancelSession: mocks.cancelSession,
  },
  authFilesApi: {
    list: mocks.authFilesList,
  },
  pluginsApi: {
    list: mocks.pluginList,
  },
}));

vi.mock('@/services/api/vertex', () => ({
  vertexApi: {
    importCredential: mocks.vertexImport,
  },
}));

vi.mock('@/utils/connectionFingerprint', () => ({
  createConnectionFingerprint: (apiBase: string, managementKey: string) =>
    apiBase && managementKey ? `${apiBase}:${managementKey}` : null,
}));

vi.mock('@/features/accounts/model/accountCredentialMutationMarker', () => ({
  createAccountCredentialMutationBaseline: (_files: unknown[], provider: string) => ({
    provider,
    credentials: [],
  }),
  recordAccountCredentialMutationMarker: mocks.recordMutationMarker,
}));

vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: vi.fn(async () => true),
}));

vi.mock('@/utils/pluginAssets', async () => {
  const actual = await vi.importActual<typeof PluginAssetsModule>('@/utils/pluginAssets');
  return {
    ...actual,
    getPluginTitle: (plugin: { id: string }) => plugin.id,
    resolvePluginAssetURL: () => '',
  };
});

const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((nextResolve, nextReject) => {
    resolve = nextResolve;
    reject = nextReject;
  });
  return { promise, reject, resolve };
};

const textContent = (node: ReactTestInstance): string =>
  node.children.map((child) => (typeof child === 'string' ? child : textContent(child))).join('');

const treeText = (renderer: ReactTestRenderer): string =>
  renderer.root.children
    .map((child) => (typeof child === 'string' ? child : textContent(child)))
    .join('');

const findTileButton = (renderer: ReactTestRenderer, label: string): ReactTestInstance => {
  const button = renderer.root
    .findAllByType('button')
    .find((candidate) => candidate.props['aria-label'] === label);
  if (!button) throw new Error(`Tile button not found: ${label}`);
  return button;
};

const findButton = (renderer: ReactTestRenderer, text: string): ReactTestInstance => {
  const button = renderer.root
    .findAllByType('button')
    .find((candidate) => textContent(candidate) === text);
  if (!button) throw new Error(`Button not found: ${text}`);
  return button;
};

const mountedRenderers = new Set<ReactTestRenderer>();

const renderOAuthPage = async (): Promise<ReactTestRenderer> => {
  let renderer!: ReactTestRenderer;
  await act(async () => {
    renderer = create(<OAuthPage />);
    await Promise.resolve();
  });
  mountedRenderers.add(renderer);
  return renderer;
};

const startCodexAuth = async (renderer: ReactTestRenderer): Promise<void> => {
  await act(async () => {
    findTileButton(renderer, 'Codex').props.onClick();
    await Promise.resolve();
  });
};

describe('OAuthPage connection lifecycle', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.apiBase = 'http://cpa-a.local:8317';
    mocks.managementKey = 'key-a';
    mocks.supportsPlugin = false;
    mocks.catalogPlugins = [];
    mocks.catalogPluginsEnabled = true;
    mocks.catalogStatus = undefined;
    mocks.catalogError = null;
    mocks.catalogLoaded = undefined;
    mocks.catalogLoading = false;
    mocks.catalogManifestsSettled = undefined;
    mocks.pollCallbacks = [];
    mocks.authFilesList.mockReset();
    mocks.authFilesList.mockResolvedValue({ files: [] });
    vi.stubGlobal('window', {
      requestAnimationFrame: vi.fn(() => 1),
      cancelAnimationFrame: vi.fn(),
      setInterval: vi.fn(() => 1),
      clearInterval: vi.fn(),
      setTimeout: vi.fn((callback: () => void | Promise<void>, delay?: number) => {
        if (delay === 3000) {
          mocks.pollCallbacks.push(callback);
        }
        return mocks.pollCallbacks.length + 100;
      }),
      clearTimeout: vi.fn(),
      open: vi.fn(),
    });
  });

  afterEach(async () => {
    await act(async () => {
      mountedRenderers.forEach((renderer) => renderer.unmount());
    });
    mountedRenderers.clear();
    vi.unstubAllGlobals();
  });

  it('ignores a late startAuth response after the CPA connection changes', async () => {
    const startA = deferred<{ url: string; state: string }>();
    mocks.startAuth.mockReturnValue(startA.promise);
    const renderer = await renderOAuthPage();

    await startCodexAuth(renderer);
    expect(mocks.startAuth).toHaveBeenCalledWith(
      'codex',
      { apiBase: 'http://cpa-a.local:8317', managementKey: 'key-a' },
      expect.any(AbortSignal)
    );

    mocks.apiBase = 'http://cpa-b.local:8317';
    mocks.managementKey = 'key-b';
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });

    await act(async () => {
      startA.resolve({ url: 'https://auth.example/a', state: 'state-a' });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(treeText(renderer)).not.toContain('auth.example');
    expect(mocks.pollCallbacks).toHaveLength(0);
  });

  it('ignores a late polling completion after the CPA connection changes', async () => {
    const pollA = deferred<{ status: 'ok' }>();
    mocks.startAuth.mockResolvedValue({ url: 'https://auth.example/codex', state: 'state-a' });
    mocks.getAuthStatus.mockReturnValue(pollA.promise);
    const renderer = await renderOAuthPage();

    await startCodexAuth(renderer);
    await act(async () => {
      await Promise.resolve();
    });
    expect(mocks.pollCallbacks).toHaveLength(1);

    await act(async () => {
      mocks.pollCallbacks[0]();
      await Promise.resolve();
    });
    expect(mocks.getAuthStatus).toHaveBeenCalledWith(
      'state-a',
      { apiBase: 'http://cpa-a.local:8317', managementKey: 'key-a' },
      expect.any(AbortSignal)
    );

    mocks.apiBase = 'http://cpa-b.local:8317';
    mocks.managementKey = 'key-b';
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });

    await act(async () => {
      pollA.resolve({ status: 'ok' });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      'auth_login.codex_oauth_status_success',
      'success'
    );
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
  });

  it('ignores a late Vertex import completion after the CPA connection changes', async () => {
    const importA = deferred<{ project_id: string }>();
    mocks.vertexImport.mockReturnValue(importA.promise);
    const renderer = await renderOAuthPage();

    await act(async () => {
      findTileButton(renderer, 'vertex_import.tile_title').props.onClick();
    });

    const fileInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.type === 'file');
    if (!fileInput) throw new Error('Vertex file input not found');
    act(() =>
      fileInput.props.onChange({
        target: { files: [{ name: 'vertex-a.json', size: 512 }], value: 'vertex-a.json' },
      })
    );

    await act(async () => {
      findButton(renderer, 'vertex_import.import_button').props.onClick();
      await Promise.resolve();
    });
    expect(mocks.vertexImport).toHaveBeenCalledWith(
      { name: 'vertex-a.json', size: 512 },
      undefined,
      { apiBase: 'http://cpa-a.local:8317', managementKey: 'key-a' },
      expect.any(AbortSignal)
    );

    mocks.apiBase = 'http://cpa-b.local:8317';
    mocks.managementKey = 'key-b';
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });

    await act(async () => {
      importA.resolve({ project_id: 'project-a' });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(treeText(renderer)).not.toContain('project-a');
    expect(mocks.showNotification).not.toHaveBeenCalledWith('vertex_import.success', 'success');
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
  });

  it('records one scoped mutation marker when callback success races with polling success', async () => {
    const polling = deferred<{ status: 'ok' }>();
    const callbackStatus = deferred<{ status: 'ok' }>();
    const callback = deferred<{ status: 'ok' }>();
    mocks.startAuth.mockResolvedValue({ url: 'https://auth.example/codex', state: 'state-a' });
    mocks.getAuthStatus
      .mockReturnValueOnce(polling.promise)
      .mockReturnValueOnce(callbackStatus.promise);
    mocks.submitCallback.mockReturnValue(callback.promise);
    const renderer = await renderOAuthPage();

    await startCodexAuth(renderer);
    await act(async () => {
      await Promise.resolve();
    });

    await act(async () => {
      mocks.pollCallbacks[0]();
      await Promise.resolve();
    });

    const callbackInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.placeholder === 'auth_login.oauth_callback_placeholder');
    if (!callbackInput) throw new Error('Callback input not found');
    act(() => callbackInput.props.onChange({ target: { value: 'http://callback?code=1' } }));

    const callbackForm = renderer.root.findByType('form');
    await act(async () => {
      callbackForm.props.onSubmit({ preventDefault: vi.fn() });
      await Promise.resolve();
    });

    await act(async () => {
      callback.resolve({ status: 'ok' });
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();

    await act(async () => {
      callbackStatus.resolve({ status: 'ok' });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).toHaveBeenCalledTimes(1);
    expect(mocks.recordMutationMarker).toHaveBeenCalledWith({
      connectionFingerprint: 'http://cpa-a.local:8317:key-a',
      provider: 'codex',
      baseline: { provider: 'codex', credentials: [] },
      requireObservedMutation: true,
    });
    expect(mocks.showNotification).toHaveBeenCalledWith(
      'auth_login.oauth_callback_success',
      'success'
    );

    await act(async () => {
      polling.resolve({ status: 'ok' });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).toHaveBeenCalledTimes(1);
    expect(
      mocks.showNotification.mock.calls.filter(
        ([message, level]) =>
          message === 'auth_login.codex_oauth_status_success' && level === 'success'
      )
    ).toHaveLength(1);
  });

  it('keeps the provider attempt pending after an accepted callback', async () => {
    mocks.startAuth.mockResolvedValue({ url: 'https://auth.example/codex', state: 'state-a' });
    mocks.submitCallback.mockResolvedValue({ status: 'ok' });
    mocks.getAuthStatus.mockResolvedValue({ status: 'wait' });
    const renderer = await renderOAuthPage();

    await startCodexAuth(renderer);
    await act(async () => {
      await Promise.resolve();
    });

    const callbackInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.placeholder === 'auth_login.oauth_callback_placeholder');
    if (!callbackInput) throw new Error('Callback input not found');
    act(() => callbackInput.props.onChange({ target: { value: 'http://callback?code=1' } }));

    await act(async () => {
      renderer.root.findByType('form').props.onSubmit({ preventDefault: vi.fn() });
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.getAuthStatus).toHaveBeenCalledWith(
      'state-a',
      { apiBase: 'http://cpa-a.local:8317', managementKey: 'key-a' },
      expect.any(AbortSignal)
    );
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
    expect(treeText(renderer)).toContain('auth_login.oauth_callback_status_success');
    expect(treeText(renderer)).toContain('auth_login.codex_oauth_status_waiting');
  });

  it('confirms an already-completed callback only through provider status', async () => {
    mocks.startAuth.mockResolvedValue({ url: 'https://auth.example/codex', state: 'state-a' });
    mocks.submitCallback.mockRejectedValue(
      Object.assign(new Error('oauth flow is already completed'), { status: 409 })
    );
    mocks.getAuthStatus.mockResolvedValue({ status: 'ok' });
    const renderer = await renderOAuthPage();

    await startCodexAuth(renderer);
    await act(async () => {
      await Promise.resolve();
    });

    const callbackInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.placeholder === 'auth_login.oauth_callback_placeholder');
    if (!callbackInput) throw new Error('Callback input not found');
    act(() => callbackInput.props.onChange({ target: { value: 'http://callback?code=1' } }));

    await act(async () => {
      renderer.root.findByType('form').props.onSubmit({ preventDefault: vi.fn() });
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.getAuthStatus).toHaveBeenCalledWith(
      'state-a',
      { apiBase: 'http://cpa-a.local:8317', managementKey: 'key-a' },
      expect.any(AbortSignal)
    );
    expect(mocks.recordMutationMarker).toHaveBeenCalledTimes(1);
  });

  it('cancels active plugin OAuth attempts on revocation, disable, fuse, and owner swap without affecting built-in OAuth', async () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });

    mocks.supportsPlugin = true;
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];

    // 1. Mid-start revocation cancels attempt and blocks late startAuth resolution while codex keeps running
    const codexStartDeferred = deferred<{ url: string; state: string }>();
    const wbStartDeferred = deferred<{ url: string; state: string }>();
    mocks.startAuth.mockImplementation((provider: string) =>
      provider === 'codex' ? codexStartDeferred.promise : wbStartDeferred.promise
    );

    const renderer = await renderOAuthPage();
    await startCodexAuth(renderer);
    await act(async () => {
      findTileButton(renderer, 'WB A').props.onClick();
      await Promise.resolve();
    });
    expect(mocks.startAuth).toHaveBeenCalledTimes(2);
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);

    // Revoke plugin catalog while built-in codex stays valid
    mocks.catalogStatus = 'revoked';
    mocks.catalogLoaded = false;
    mocks.catalogPlugins = [];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });
    // Modal closed when wb-oauth disappeared
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);

    // Resolve both in-flight starts: wb-oauth must be discarded, codex completes polling
    await act(async () => {
      wbStartDeferred.resolve({ url: 'https://wb.example/auth', state: 'wb-state-1' });
      codexStartDeferred.resolve({ url: 'https://codex.example/auth', state: 'codex-state-1' });
      await Promise.resolve();
    });
    expect(mocks.getAuthStatus).not.toHaveBeenCalledWith(
      'wb-state-1',
      expect.anything(),
      expect.anything()
    );

    // Restoring wb-plugin-a later must show idle tile (not revived stale state) and must NOT reopen modal
    mocks.catalogStatus = 'loaded';
    mocks.catalogLoaded = true;
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);
    expect(textContent(findTileButton(renderer, 'WB A'))).not.toContain('auth_login.tile_status_waiting');

    // Built-in codex still completes normally despite plugin catalog churn
    mocks.getAuthStatus.mockResolvedValueOnce({ status: 'ok' });
    await act(async () => {
      await mocks.pollCallbacks[0]?.();
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).toHaveBeenCalledTimes(1);

    // 2. Mid-poll owner swap (wb-plugin-a -> wb-plugin-b) cancels wb-plugin-a attempt and closes modal
    mocks.pollCallbacks = [];
    mocks.recordMutationMarker.mockReset();
    const wbPollDeferred = deferred<{ status: 'ok' | 'wait' }>();
    mocks.startAuth.mockResolvedValueOnce({ url: 'https://wb.example/auth2', state: 'wb-state-2' });
    mocks.getAuthStatus.mockImplementationOnce(() => wbPollDeferred.promise);

    await act(async () => {
      findTileButton(renderer, 'WB A').props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);

    // Trigger poll, then swap owner to higher-priority wb-plugin-b before poll resolves
    const pollPromise = mocks.pollCallbacks[0]?.();
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-b',
        priority: 20,
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB B' }],
      }),
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);

    await act(async () => {
      wbPollDeferred.resolve({ status: 'ok' });
      await pollPromise;
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
    expect(textContent(findTileButton(renderer, 'WB B'))).not.toContain('auth_login.tile_status_added');

    // 3. Mid-callback fuse/disable cancels wb-plugin-b attempt and blocks late completion
    const wbCallbackDeferred = deferred<void>();
    mocks.startAuth.mockResolvedValueOnce({ url: 'https://wb.example/auth3', state: 'wb-state-3' });
    mocks.submitCallback.mockImplementationOnce(() => wbCallbackDeferred.promise);

    await act(async () => {
      findTileButton(renderer, 'WB B').props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });
    const cbInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.placeholder === 'auth_login.oauth_callback_placeholder');
    if (!cbInput) throw new Error('Callback input not found');
    act(() => cbInput.props.onChange({ target: { value: 'http://callback?code=wb' } }));

    await act(async () => {
      renderer.root.findByType('form').props.onSubmit({ preventDefault: vi.fn() });
      await Promise.resolve();
    });

    // Fuse plugin mid-callback
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-b',
        priority: 20,
        fused: true,
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB B' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);

    await act(async () => {
      wbCallbackDeferred.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.getAuthStatus).not.toHaveBeenCalledWith(
      'wb-state-3',
      expect.anything(),
      expect.anything()
    );
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
  });

  it('cancels active plugin OAuth mid-poll and mid-callback on same-ID runtimeGeneration or artifactSha256 change while preserving same-instance catalog refreshes', async () => {
    const makePlugin = (overrides: Partial<PluginListEntry> & { id: string }): PluginListEntry => ({
      path: `/plugins/${overrides.id}`,
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
      ...overrides,
    });

    mocks.supportsPlugin = true;
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        runtimeGeneration: 1,
        artifactSha256: 'a'.repeat(64),
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];

    const renderer = await renderOAuthPage();

    // 1. Mid-poll same-ID generation bump (runtimeGeneration: 1 -> 2) cancels attempt, closes modal, blocks late completion
    const pollGen1 = deferred<{ status: 'ok' | 'wait' }>();
    mocks.startAuth.mockResolvedValueOnce({ url: 'https://wb.example/gen1', state: 'wb-gen1-state' });
    mocks.getAuthStatus.mockImplementationOnce(() => pollGen1.promise);

    await act(async () => {
      findTileButton(renderer, 'WB A').props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);
    expect(mocks.pollCallbacks).toHaveLength(1);

    const pollPromise = mocks.pollCallbacks[0]?.();
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        runtimeGeneration: 2,
        artifactSha256: 'a'.repeat(64),
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });

    // Modal closes synchronously when instance identity changes and tile returns to idle
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);
    expect(textContent(findTileButton(renderer, 'WB A'))).not.toContain('auth_login.tile_status_waiting');

    await act(async () => {
      pollGen1.resolve({ status: 'ok' });
      await pollPromise;
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      'auth_login.plugin_oauth_status_success',
      'success'
    );
    expect(textContent(findTileButton(renderer, 'WB A'))).not.toContain('auth_login.tile_status_added');

    // 2. Mid-callback same-ID artifactSha256 change cancels attempt, closes modal, blocks late callback status probe & completion
    mocks.pollCallbacks = [];
    const callbackGen2 = deferred<void>();
    mocks.startAuth.mockResolvedValueOnce({ url: 'https://wb.example/gen2', state: 'wb-gen2-state' });
    mocks.submitCallback.mockImplementationOnce(() => callbackGen2.promise);

    await act(async () => {
      findTileButton(renderer, 'WB A').props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);

    const cbInput = renderer.root
      .findAllByType('input')
      .find((input) => input.props.placeholder === 'auth_login.oauth_callback_placeholder');
    if (!cbInput) throw new Error('Callback input not found');
    act(() => cbInput.props.onChange({ target: { value: 'http://callback?code=gen2' } }));

    await act(async () => {
      renderer.root.findByType('form').props.onSubmit({ preventDefault: vi.fn() });
      await Promise.resolve();
    });

    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        runtimeGeneration: 2,
        artifactSha256: 'b'.repeat(64),
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(0);

    await act(async () => {
      callbackGen2.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.getAuthStatus).not.toHaveBeenCalledWith(
      'wb-gen2-state',
      expect.anything(),
      expect.anything()
    );
    expect(mocks.recordMutationMarker).not.toHaveBeenCalled();

    // 3. Normal catalog refresh keeping same (id, runtimeGeneration, artifactSha256) does NOT cancel built-in or plugin OAuth
    mocks.pollCallbacks = [];
    mocks.startAuth.mockImplementation(async (provider: string) =>
      provider === 'codex'
        ? { url: 'https://codex.example/keep', state: 'codex-keep-state' }
        : { url: 'https://wb.example/keep', state: 'wb-keep-state' }
    );

    await startCodexAuth(renderer);
    await act(async () => {
      await Promise.resolve();
    });
    await act(async () => {
      findTileButton(renderer, 'WB A').props.onClick();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);
    expect(mocks.pollCallbacks).toHaveLength(2);

    const codexPollKeep = deferred<{ status: 'ok' | 'wait' }>();
    const wbPollKeep = deferred<{ status: 'ok' | 'wait' }>();
    mocks.getAuthStatus.mockImplementation((state: string) =>
      state === 'codex-keep-state' ? codexPollKeep.promise : wbPollKeep.promise
    );
    const codexPollPromise = mocks.pollCallbacks[0]?.();
    const wbPollPromise = mocks.pollCallbacks[1]?.();

    // Refresh catalog with fresh array/object references preserving exact (id, runtimeGeneration, artifactSha256)
    mocks.catalogPlugins = [
      makePlugin({
        id: 'wb-plugin-a',
        priority: 10,
        runtimeGeneration: 2,
        artifactSha256: 'b'.repeat(64),
        oauthProvider: 'wb-oauth',
        oauthProviderEntries: [{ identifier: 'wb-oauth', name: 'WB A' }],
      }),
      makePlugin({
        id: 'extra-plugin',
        priority: 5,
        runtimeGeneration: 1,
        artifactSha256: 'c'.repeat(64),
        oauthProvider: 'extra-oauth',
        oauthProviderEntries: [{ identifier: 'extra-oauth', name: 'Extra OAuth' }],
      }),
    ];
    await act(async () => {
      renderer.update(<OAuthPage />);
      await Promise.resolve();
    });

    // Both modal and active waiting status stay intact
    expect(renderer.root.findAllByProps({ 'data-testid': 'modal' })).toHaveLength(1);
    expect(textContent(findTileButton(renderer, 'WB A'))).toContain('auth_login.tile_status_waiting');
    expect(textContent(findTileButton(renderer, 'Codex'))).toContain('auth_login.tile_status_waiting');

    await act(async () => {
      wbPollKeep.resolve({ status: 'ok' });
      codexPollKeep.resolve({ status: 'ok' });
      await Promise.all([codexPollPromise, wbPollPromise]);
      await Promise.resolve();
    });
    expect(mocks.recordMutationMarker).toHaveBeenCalledTimes(2);
    expect(mocks.recordMutationMarker).toHaveBeenCalledWith(
      expect.objectContaining({ provider: 'wb-oauth' })
    );
    expect(mocks.recordMutationMarker).toHaveBeenCalledWith(
      expect.objectContaining({ provider: 'codex' })
    );
  });
});
