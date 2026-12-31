import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { memoryStorage, windowState } = vi.hoisted(() => {
  const store = new Map<string, string>();
  const storage = {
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
  };
  const listeners = new Map<string, Set<EventListener>>();
  const win = {
    location: {
      origin: 'http://localhost:5173',
      href: 'http://localhost:5173/panel/plugin-pages/workbuddy/0',
    },
    addEventListener: (type: string, fn: EventListener) => {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener: (type: string, fn: EventListener) => {
      listeners.get(type)?.delete(fn);
    },
    dispatchEvent: (event: Event) => {
      listeners.get(event.type)?.forEach((fn) => fn(event));
      return true;
    },
  };
  vi.stubGlobal('localStorage', storage);
  vi.stubGlobal('window', win);
  return { memoryStorage: storage, windowState: { win, listeners } };
});

import type { PluginListEntry } from '@/types';
import { useAuthStore } from '@/stores/useAuthStore';
import {
  buildPluginCatalogScopeKey,
  usePluginCatalogStore,
} from '@/stores/usePluginCatalogStore';
import { pluginsApi } from '@/services/api';
import {
  PLUGIN_HOST_GLOBAL_KEY,
  PluginHostBridgeError,
  __resetPluginHostBridgeRegistryForTests,
  buildPluginHostBridgeContext,
  clearAllPluginHostBridges,
  ensurePluginHostBridgeFacade,
  executePluginHostBridgeRefresh,
  executePluginHostBridgeRequest,
  isBlockedBridgeResponseContentType,
  isPluginHostBridgeRegistered,
  normalizePluginDeclaredRoutePath,
  parsePluginRouteRequestTarget,
  registerPluginHostBridge,
  reportPluginHostBridgeShimNotice,
  unregisterPluginHostBridge,
  type PluginHostBridgeErrorCode,
  type PluginHostBridgeRequest,
} from './pluginHostBridgeRegistry';
import {
  PLUGIN_REFRESH_BRIDGE_MESSAGE,
  PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
  createPluginHostStyleBridge,
} from './pluginHostStyle';
/** A promise the test settles by hand, so in-flight refresh ordering is observable. */
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const VALID_SHA_UPPER = 'ABCDEF0123456789'.repeat(4);
const VALID_SHA_LOWER = VALID_SHA_UPPER.toLowerCase();

const makePlugin = (overrides: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'model-router',
  path: 'plugins/model-router.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: '/v0/resource/plugins/model-router/logo.png',
  configFields: [],
  menus: [
    {
      menu: 'Model Router',
      path: '/v0/resource/plugins/model-router/index.html',
      description: '',
    },
  ],
  metadata: {
    name: 'Model Router',
    version: '1.0.0',
    author: 'cpamp',
    githubRepository: '',
    logo: '',
    configFields: [],
  },
  runtimeGeneration: 3,
  artifactSha256: VALID_SHA_UPPER,
  fused: false,
  managementRoutes: [
    { method: 'GET', path: '/v0/management/plugins/model-router/catalog' },
    { method: 'POST', path: '/plugins/model-router/sync' },
    { method: 'DELETE', path: 'plugins/model-router/cache' },
    { method: 'HEAD', path: '/v0/management/status' },
  ],
  ...overrides,
});

const seedConnectedAuthAndCatalog = (options?: {
  apiBase?: string;
  sessionMode?: 'manager_embedded' | 'external_panel' | '';
  managementKey?: string;
  rememberPassword?: boolean;
  plugins?: PluginListEntry[];
  pluginsEnabled?: boolean;
  status?: 'idle' | 'loading' | 'loaded' | 'error' | 'revoked';
}) => {
  const apiBase = options?.apiBase ?? 'http://localhost:5173/ctrl/api/v2/cpamp';
  const managementKey = options?.managementKey ?? 'secret-admin-key-xyz';
  const sessionMode = options?.sessionMode ?? 'manager_embedded';
  const rememberPassword = options?.rememberPassword ?? false;
  useAuthStore.setState({
    isAuthenticated: true,
    apiBase,
    managementKey,
    rememberPassword,
    connectionStatus: 'connected',
    connectionError: null,
    supportsPlugin: true,
    sessionMode,
    serverVersion: 'v8.1.30',
  });
  const scopeKey = buildPluginCatalogScopeKey('connected', apiBase, managementKey, true);
  usePluginCatalogStore.setState({
    scopeKey,
    status: options?.status ?? 'loaded',
    pluginsEnabled: options?.pluginsEnabled ?? true,
    pluginsDir: 'plugins',
    plugins: options?.plugins ?? [makePlugin()],
    manifestsByPluginId: {},
    manifestStatesByPluginId: {},
    loading: false,
    loaded: true,
    manifestsSettled: true,
    error: null,
    errorStatus: null,
    lastFetchedAt: Date.now(),
  });
};

const createMockPluginFrame = (options?: {
  pathname?: string;
  origin?: string;
  isConnected?: boolean;
  parent?: unknown;
  throwOnLocation?: boolean;
}) => {
  const doc = { nodeType: 9 } as unknown as Document;
  const iframeListeners = new Map<string, Set<EventListener>>();
  const windowListeners = new Map<string, Set<EventListener>>();
  const addListener = (
    map: Map<string, Set<EventListener>>,
    type: string,
    listener: EventListener
  ) => {
    const set = map.get(type) ?? new Set<EventListener>();
    set.add(listener);
    map.set(type, set);
  };
  const removeListener = (
    map: Map<string, Set<EventListener>>,
    type: string,
    listener: EventListener
  ) => {
    map.get(type)?.delete(listener);
  };
  const dispatchTo = (map: Map<string, Set<EventListener>>, type: string) => {
    const handlers = Array.from(map.get(type) ?? []);
    for (const handler of handlers) {
      handler({ type } as Event);
    }
  };

  const locationObj = options?.throwOnLocation
    ? {
        get origin(): string {
          throw new Error('Blocked cross-origin access');
        },
        get pathname(): string {
          throw new Error('Blocked cross-origin access');
        },
      }
    : {
        origin: options?.origin ?? 'http://localhost:5173',
        pathname: options?.pathname ?? '/v0/resource/plugins/model-router/index.html',
      };

  const mutableWin = {
    parent: options && 'parent' in options ? options.parent : windowState.win,
    location: locationObj,
    document: doc,
    addEventListener: (type: string, listener: EventListener) =>
      addListener(windowListeners, type, listener),
    removeEventListener: (type: string, listener: EventListener) =>
      removeListener(windowListeners, type, listener),
  };
  const contentWindow = mutableWin as unknown as Window;

  const mutableIframe = {
    isConnected: options?.isConnected ?? true,
    contentWindow,
    contentDocument: doc,
    addEventListener: (type: string, listener: EventListener) =>
      addListener(iframeListeners, type, listener),
    removeEventListener: (type: string, listener: EventListener) =>
      removeListener(iframeListeners, type, listener),
  };
  const iframe = mutableIframe as unknown as HTMLIFrameElement;

  return {
    iframe,
    contentWindow,
    doc,
    setConnected: (next: boolean) => {
      mutableIframe.isConnected = next;
    },
    setDocument: (next: Document) => {
      mutableWin.document = next;
      mutableIframe.contentDocument = next;
    },
    dispatchLoad: () => dispatchTo(iframeListeners, 'load'),
    dispatchPageHide: () => dispatchTo(windowListeners, 'pagehide'),
    getIframeListenerCount: (type: string) => iframeListeners.get(type)?.size ?? 0,
    getWindowListenerCount: (type: string) => windowListeners.get(type)?.size ?? 0,
  };
};

const createMockResponse = (init: {
  status?: number;
  statusText?: string;
  body?: string;
  headers?: Record<string, string>;
  type?: ResponseType;
  redirected?: boolean;
}) => {
  const status = init.status ?? 200;
  const headerEntries = new Map<string, string>();
  for (const [k, v] of Object.entries(init.headers ?? {})) {
    headerEntries.set(k.toLowerCase(), v);
  }
  const cancel = vi.fn(async () => undefined);
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: init.statusText ?? (status === 200 ? 'OK' : 'Error'),
    type: init.type ?? 'basic',
    redirected: init.redirected ?? false,
    headers: {
      get: (name: string) => headerEntries.get(name.toLowerCase()) ?? null,
    },
    text: vi.fn(async () => init.body ?? ''),
    body: { cancel },
  } as unknown as Response;
};

describe('pluginHostBridgeRegistry', () => {
  beforeEach(() => {
    memoryStorage.clear();
    vi.stubGlobal('localStorage', memoryStorage);
    vi.stubGlobal('window', windowState.win);
    vi.stubGlobal('document', {
      querySelector: () => null,
    });
    windowState.win.location.origin = 'http://localhost:5173';
    windowState.win.location.href = 'http://localhost:5173/ctrl/plugin-pages/model-router/0';
    __resetPluginHostBridgeRegistryForTests();
    useAuthStore.setState({
      isAuthenticated: false,
      apiBase: '',
      managementKey: '',
      rememberPassword: false,
      connectionStatus: 'disconnected',
      connectionError: null,
      supportsPlugin: false,
      sessionMode: '',
    });
    usePluginCatalogStore.getState().reset();
  });

  afterEach(() => {
    __resetPluginHostBridgeRegistryForTests();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.stubGlobal('localStorage', memoryStorage);
    vi.stubGlobal('window', windowState.win);
  });

  describe('normalizePluginDeclaredRoutePath', () => {
    it('accepts canonical, leading-slash, and bare subpath forms while preserving repeated plugin IDs', () => {
      expect(
        normalizePluginDeclaredRoutePath('/v0/management/plugins/model-router/catalog')
      ).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
      });
      expect(normalizePluginDeclaredRoutePath('/plugins/model-router/catalog')).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
      });
      expect(normalizePluginDeclaredRoutePath('plugins/model-router/catalog')).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
      });
      expect(normalizePluginDeclaredRoutePath('/v0/management/v1.2/status_ok-1')).toEqual({
        fullPath: '/v0/management/v1.2/status_ok-1',
        subpath: 'v1.2/status_ok-1',
      });
    });

    it('rejects non-canonical paths, percent encoding, dot segments, wildcards, schemes, trailing slashes, and unsafe chars', () => {
      const rejected = [
        '',
        '/',
        '/v0/management',
        'v0/management',
        '/v0/management/',
        '/v0/management/status/',
        'status/',
        '/v0/management/items/%2e%2e/secret',
        '/v0/management/items/foo%20bar',
        '/v0/management/items/../secret',
        '/v0/management/./status',
        '.',
        '..',
        '/v0/management//status',
        '//other.example/status',
        'http://other.example/v0/management/status',
        'https://other.example/status',
        '/v0/management/a\\b',
        '/v0/management/a;b=1',
        '/v0/management/a#frag',
        '/v0/management/a?b=1',
        '/v0/management/items/:id',
        '/v0/management/items/*',
        '/v0/management/a b',
        ' /v0/management/status',
        '/v0/management/a\r\nb',
        '/v0/management/a\0b',
        '/v0/management/a\x7fb',
        '/v0/management/中文',
      ];
      for (const candidate of rejected) {
        expect(normalizePluginDeclaredRoutePath(candidate), `should reject ${JSON.stringify(candidate)}`).toBeNull();
      }
    });
  });

  describe('parsePluginRouteRequestTarget', () => {
    it('separates query before path validation, preserves nested plugin subpaths, and allows encoded query values', () => {
      expect(
        parsePluginRouteRequestTarget(
          '/v0/management/plugins/model-router/catalog?filter=a%20b&tag=c%2Fd'
        )
      ).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
        query: 'filter=a%20b&tag=c%2Fd',
      });

      expect(
        parsePluginRouteRequestTarget('plugins/model-router/catalog', '?page=2&q=hello%20world')
      ).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
        query: 'page=2&q=hello%20world',
      });

      expect(
        parsePluginRouteRequestTarget('/plugins/model-router/catalog?base=1', {
          tag: ['a/b', 'c#d'],
          search: 'two words',
        })
      ).toEqual({
        fullPath: '/v0/management/plugins/model-router/catalog',
        subpath: 'plugins/model-router/catalog',
        query: 'base=1&tag=a%2Fb&tag=c%23d&search=two+words',
      });
    });

    it('rejects fragments, control chars, percent-encoded paths, traversal, and non-string query records', () => {
      expect(parsePluginRouteRequestTarget('/v0/management/status?a=1#frag')).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status', 'a=1#frag')).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status?a=1\r\nb')).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status?a=1\0b')).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status', { a: '1\n2' })).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status', { 'a\0': '1' })).toBeNull();
      expect(
        parsePluginRouteRequestTarget('/v0/management/status', {
          bad: 123 as unknown as string,
        })
      ).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/foo%2Fbar?a=1')).toBeNull();
      expect(parsePluginRouteRequestTarget('/v0/management/status/?a=1')).toBeNull();
      expect(parsePluginRouteRequestTarget('https://other.example/status?a=1')).toBeNull();
      expect(parsePluginRouteRequestTarget('//other.example/status?a=1')).toBeNull();
    });
  });

  describe('buildPluginHostBridgeContext', () => {
    it('builds deep-frozen full-web bridge context with zero secrets and zero prototype leakage', () => {
      const ctx = buildPluginHostBridgeContext({
        pluginId: 'model-router',
        plugin: makePlugin(),
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        sessionMode: 'manager_embedded',
        bridgeRevision: 4,
      });

      expect(ctx).not.toBeNull();
      expect(ctx).toEqual({
        version: 1,
        mode: 'full-web',
        pluginId: 'model-router',
        managementBase: '/ctrl/api/v2/cpamp/v8/management',
        pluginConfigUrl: '/ctrl/api/v2/cpamp/v8/management/config/plugins/configs/model-router',
        pluginRouteBase: '/ctrl/api/v2/cpamp/v8/management/plugin-routes/model-router',
        runtimeGeneration: 3,
        artifactSha256: VALID_SHA_LOWER,
        headers: {
          'X-CPA-Plugin-Generation': '3',
          'X-CPA-Plugin-SHA256': VALID_SHA_LOWER,
        },
        managementRoutes: [
          { method: 'GET', path: '/v0/management/plugins/model-router/catalog' },
          { method: 'POST', path: '/v0/management/plugins/model-router/sync' },
          { method: 'DELETE', path: '/v0/management/plugins/model-router/cache' },
          { method: 'HEAD', path: '/v0/management/status' },
        ],
        credentials: 'omit',
        capabilities: ['config', 'plugin-routes', 'host-request'],
        bridgeRevision: 4,
      });

      expect(Object.isFrozen(ctx)).toBe(true);
      expect(Object.isFrozen(ctx!.headers)).toBe(true);
      expect(Object.getPrototypeOf(ctx!.headers)).toBeNull();
      expect(Object.isFrozen(ctx!.managementRoutes)).toBe(true);
      expect(Object.isFrozen(ctx!.managementRoutes[0])).toBe(true);
      expect(Object.isFrozen(ctx!.capabilities)).toBe(true);
    });

    it('supports same-origin panel-lite mode and fails closed on cross-origin apiBase', () => {
      const sameOrigin = buildPluginHostBridgeContext({
        pluginId: 'model-router',
        plugin: makePlugin(),
        apiBase: 'http://localhost:5173',
        sessionMode: 'external_panel',
        bridgeRevision: 1,
      });
      expect(sameOrigin?.mode).toBe('panel-lite');
      expect(sameOrigin?.managementBase).toBe('/v8/management');
      expect(sameOrigin?.pluginConfigUrl).toBe('/v8/management/config/plugins/configs/model-router');
      expect(sameOrigin?.pluginRouteBase).toBe('/v8/management/plugin-routes/model-router');

      const crossOrigin = buildPluginHostBridgeContext({
        pluginId: 'model-router',
        plugin: makePlugin(),
        apiBase: 'https://remote-cpa.example:8317',
        sessionMode: 'external_panel',
        bridgeRevision: 1,
      });
      expect(crossOrigin).toBeNull();
    });

    it('omits plugin-routes capability and headers on CPA < v8.1.29 when runtimeGeneration is absent or invalid', () => {
      for (const badGen of [undefined, 0, -2, 1.5, Number.NaN]) {
        const ctx = buildPluginHostBridgeContext({
          pluginId: 'model-router',
          plugin: makePlugin({
            runtimeGeneration: badGen as number | undefined,
            artifactSha256: undefined,
            managementRoutes: undefined,
          }),
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
          sessionMode: 'manager_embedded',
        });
        expect(ctx).not.toBeNull();
        expect(ctx?.runtimeGeneration).toBeNull();
        expect(ctx?.pluginRouteBase).toBeNull();
        expect(ctx?.artifactSha256).toBeNull();
        expect(Object.keys(ctx!.headers)).toEqual([]);
        expect(ctx?.capabilities).toEqual(['config', 'host-request']);
      }
    });

    it('derives credentials from same-origin edge-auth cookie opt-in', () => {
      vi.stubGlobal('document', {
        querySelector: (selector: string) =>
          selector.includes('cpamp-edge-auth-same-origin-cookies')
            ? { getAttribute: () => 'true' }
            : null,
      });
      const ctx = buildPluginHostBridgeContext({
        pluginId: 'model-router',
        plugin: makePlugin(),
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        sessionMode: 'manager_embedded',
      });
      expect(ctx?.credentials).toBe('same-origin');
    });
  });

  describe('global facade, live validation, and epoch registration isolation', () => {
    it('installs non-writable, non-enumerable frozen window.__CPAMP_PLUGIN_HOST__ and enforces live caller boundaries', () => {
      seedConnectedAuthAndCatalog();
      const facade = ensurePluginHostBridgeFacade();
      expect(facade).not.toBeNull();
      const desc = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
      expect(desc?.writable).toBe(false);
      expect(desc?.enumerable).toBe(false);
      expect(Object.isFrozen(facade)).toBe(true);

      const { iframe, contentWindow, setConnected } = createMockPluginFrame();
      const epoch = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(epoch).toBeGreaterThan(0);

      // Valid authorized iframe gets live deep-frozen context without managementKey
      const ctx = window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow);
      expect(ctx?.runtimeGeneration).toBe(3);
      expect(JSON.stringify(ctx)).not.toContain('secret-admin-key-xyz');

      // Non-object / null / parent window / forged object / unregistered frame fail closed
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(null)).toBeNull();
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(undefined)).toBeNull();
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext('win')).toBeNull();
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(window)).toBeNull();
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext({})).toBeNull();

      const unregistered = createMockPluginFrame();
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(unregistered.contentWindow)).toBeNull();

      // Detached iframe fails closed
      setConnected(false);
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).toBeNull();
      setConnected(true);

      // Cross-origin / throwing location / grandchild / other plugin path all fail closed
      const crossOriginFrame = createMockPluginFrame({ origin: 'https://other.example' });
      registerPluginHostBridge(crossOriginFrame.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(crossOriginFrame.contentWindow)).toBeNull();

      const throwingFrame = createMockPluginFrame({ throwOnLocation: true });
      registerPluginHostBridge(throwingFrame.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(throwingFrame.contentWindow)).toBeNull();

      const grandchildFrame = createMockPluginFrame({ parent: {} });
      registerPluginHostBridge(grandchildFrame.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(grandchildFrame.contentWindow)).toBeNull();

      const wrongPluginPath = createMockPluginFrame({
        pathname: '/v0/resource/plugins/other-plugin/index.html',
      });
      registerPluginHostBridge(wrongPluginPath.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(wrongPluginPath.contentWindow)).toBeNull();

      // Live catalog update immediately reflects fresh generation and increments bridgeRevision
      const initialRev = ctx!.bridgeRevision;
      usePluginCatalogStore.setState({
        plugins: [makePlugin({ runtimeGeneration: 4 })],
      });
      const updated = window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow);
      expect(updated?.runtimeGeneration).toBe(4);
      expect(updated!.bridgeRevision).toBeGreaterThan(initialRev);
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)?.bridgeRevision).toBe(
        updated!.bridgeRevision
      );

      // Fused, disabled, revoked, or disconnected fails closed immediately
      usePluginCatalogStore.setState({ plugins: [makePlugin({ fused: true })] });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).toBeNull();

      usePluginCatalogStore.setState({ plugins: [makePlugin({ effectiveEnabled: false })] });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).toBeNull();

      usePluginCatalogStore.setState({ plugins: [makePlugin()], status: 'revoked' });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).toBeNull();

      usePluginCatalogStore.setState({ plugins: [makePlugin()], status: 'loaded' });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).not.toBeNull();

      useAuthStore.setState({ connectionStatus: 'disconnected' });
      expect(window.__CPAMP_PLUGIN_HOST__!.getBridgeContext(contentWindow)).toBeNull();
    });

    it('isolates registration epochs so stale StrictMode cleanup cannot remove a newer registration', () => {
      seedConnectedAuthAndCatalog();
      const { iframe } = createMockPluginFrame();
      const epoch1 = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(epoch1).not.toBeNull();
      unregisterPluginHostBridge(iframe, epoch1!);
      expect(isPluginHostBridgeRegistered(iframe)).toBe(false);

      const epoch2 = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(epoch2).not.toBeNull();
      expect(epoch2).not.toBe(epoch1);

      // Stale epoch1 cleanup does not remove epoch2
      unregisterPluginHostBridge(iframe, epoch1!);
      expect(isPluginHostBridgeRegistered(iframe, epoch2!)).toBe(true);

      // Matching epoch2 cleanup removes it cleanly
      unregisterPluginHostBridge(iframe, epoch2!);
      expect(isPluginHostBridgeRegistered(iframe)).toBe(false);
    });
  });

  describe('executePluginHostBridgeRequest & facade request transport', () => {
    it('authenticates config and route requests identically whether rememberPassword is false or true without exposing managementKey', async () => {
      for (const rememberPassword of [false, true]) {
        __resetPluginHostBridgeRegistryForTests();
        seedConnectedAuthAndCatalog({
          rememberPassword,
          managementKey: 'in-memory-key-999',
        });
        const { iframe, contentWindow } = createMockPluginFrame();
        registerPluginHostBridge(iframe, {
          pluginId: 'model-router',
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        });

        const fetchMock = vi
          .fn()
          .mockResolvedValueOnce(
            createMockResponse({
              status: 200,
              body: '{"enabled":true}',
              headers: {
                ETag: '"cfg-etag-1"',
                'Content-Type': 'application/json; charset=utf-8',
                'Cache-Control': 'no-store',
                'Set-Cookie': 'session=secret; HttpOnly',
              },
            })
          )
          .mockResolvedValueOnce(
            createMockResponse({
              status: 200,
              body: '{"items":["a"]}',
              headers: {
                'Content-Type': 'application/json',
              },
            })
          );
        vi.stubGlobal('fetch', fetchMock);

        const cfgResp = await window.__CPAMP_PLUGIN_HOST__!.request(contentWindow, {
          target: 'config',
          method: 'GET',
          headers: { accept: 'application/json', 'if-none-match': '"old"' },
        });
        expect(cfgResp.ok).toBe(true);
        expect(cfgResp.status).toBe(200);
        expect(cfgResp.etag).toBe('"cfg-etag-1"');
        expect(cfgResp.contentType).toBe('application/json; charset=utf-8');
        expect(cfgResp.headers['cache-control']).toBe('no-store');
        expect(cfgResp.headers['set-cookie']).toBeUndefined();
        expect(cfgResp.errorCode).toBeNull();
        expect(Object.isFrozen(cfgResp)).toBe(true);
        expect(Object.getPrototypeOf(cfgResp.headers)).toBeNull();

        expect(fetchMock.mock.calls[0]?.[0]).toBe(
          '/ctrl/api/v2/cpamp/v8/management/config/plugins/configs/model-router'
        );
        expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
          method: 'GET',
          credentials: 'omit',
          redirect: 'error',
          cache: 'no-store',
          headers: {
            Accept: 'application/json',
            'If-None-Match': '"old"',
            Authorization: 'Bearer in-memory-key-999',
          },
        });

        const routeResp = await window.__CPAMP_PLUGIN_HOST__!.request(contentWindow, {
          target: 'route',
          method: 'GET',
          path: '/plugins/model-router/catalog?filter=a%20b',
          query: { limit: '10' },
        });
        expect(routeResp.ok).toBe(true);
        expect(routeResp.body).toBe('{"items":["a"]}');
        expect(fetchMock.mock.calls[1]?.[0]).toBe(
          '/ctrl/api/v2/cpamp/v8/management/plugin-routes/model-router/plugins/model-router/catalog?filter=a%20b&limit=10'
        );
        expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({
          method: 'GET',
          headers: {
            Authorization: 'Bearer in-memory-key-999',
            'X-CPA-Plugin-Generation': '3',
            'X-CPA-Plugin-SHA256': VALID_SHA_LOWER,
          },
        });
      }
    });

    it('enforces exact route allowlist, header allowlist, own-property extraction, and method/body rules', async () => {
      seedConnectedAuthAndCatalog();
      const { iframe, contentWindow } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      const fetchMock = vi.fn();
      vi.stubGlobal('fetch', fetchMock);

      // Undeclared route or wrong method rejected
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'route',
          method: 'GET',
          path: '/v0/management/plugins/model-router/undeclared',
        })
      ).rejects.toMatchObject({ code: 'route_not_declared' });

      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'route',
          method: 'DELETE',
          path: '/v0/management/plugins/model-router/catalog',
        })
      ).rejects.toMatchObject({ code: 'route_not_declared' });

      // Disallowed methods / body on GET
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'POST' as 'PUT',
        })
      ).rejects.toMatchObject({ code: 'invalid_method' });

      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'GET',
          body: '{}',
        })
      ).rejects.toMatchObject({ code: 'invalid_body' });

      // Disallowed headers rejected
      for (const badHeader of [
        'Authorization',
        'Cookie',
        'Host',
        'Origin',
        'Referer',
        'X-Management-Key',
        'X-CPA-Plugin-Generation',
        'X-CPA-Plugin-SHA256',
        'X-Custom-Unknown',
      ]) {
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'config',
            headers: { [badHeader]: 'value' },
          }),
          `header ${badHeader} must be rejected`
        ).rejects.toMatchObject({ code: 'disallowed_header' });
      }

      // Header CR/LF rejected
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          headers: { Accept: 'application/json\r\nX-Extra: 1' },
        })
      ).rejects.toMatchObject({ code: 'invalid_header_value' });

      // Prototype-inherited objects fail closed as non-plain records; plain object missing target fails with invalid_target
      const inheritedReq = Object.create({ target: 'config', method: 'GET' });
      await expect(executePluginHostBridgeRequest(contentWindow, inheritedReq)).rejects.toMatchObject(
        { code: 'invalid_request' }
      );
      await expect(
        executePluginHostBridgeRequest(contentWindow, {} as unknown as PluginHostBridgeRequest)
      ).rejects.toMatchObject({ code: 'invalid_target' });

      expect(fetchMock).not.toHaveBeenCalled();
    });

    it('discriminates 409 error codes, preserves 401/403 cleanly without global logout, and blocks redirects', async () => {
      seedConnectedAuthAndCatalog({
        plugins: [
          makePlugin({
            managementRoutes: [
              { method: 'GET', path: '/v0/management/plugins/model-router/catalog' },
              { method: 'POST', path: '/v0/management/plugins/model-router/usage/prices/sync' },
            ],
          }),
        ],
      });
      const { iframe, contentWindow } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      const unauthorizedListener = vi.fn();
      window.addEventListener('unauthorized', unauthorizedListener);
      const etag64 = `"${'9'.repeat(64)}"`;
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          createMockResponse({
            status: 409,
            body: JSON.stringify({ error: 'plugin_generation_mismatch' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 409,
            body: JSON.stringify({ error: 'plugin_artifact_mismatch' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 409,
            body: JSON.stringify({ code: 'revision_conflict', error: 'ETag mismatch' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 409,
            body: JSON.stringify({ error: 'sync_in_progress' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 409,
            body: 'sync_in_progress',
            headers: { 'Content-Type': 'text/plain' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 412,
            statusText: 'Precondition Failed',
            body: JSON.stringify({ error: 'revision_conflict' }),
            headers: { 'Content-Type': 'application/json', ETag: etag64 },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 401,
            statusText: 'Unauthorized',
            body: JSON.stringify({ error: 'invalid_management_key' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 403,
            statusText: 'Forbidden',
            body: JSON.stringify({ error: 'forbidden' }),
            headers: { 'Content-Type': 'application/json' },
          })
        )
        .mockResolvedValueOnce(
          createMockResponse({
            status: 302,
            type: 'opaqueredirect',
            redirected: true,
          })
        );
      vi.stubGlobal('fetch', fetchMock);

      const r1 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(r1.ok).toBe(false);
      expect(r1.status).toBe(409);
      expect(r1.errorCode).toBe('plugin_generation_mismatch');

      const rArtifact = await executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(rArtifact.status).toBe(409);
      expect(rArtifact.errorCode).toBe('plugin_artifact_mismatch');

      const r2 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'PUT',
        headers: { 'If-Match': '"stale-etag"', 'Content-Type': 'application/json' },
        body: '{}',
      });
      expect(r2.status).toBe(409);
      expect(r2.errorCode).toBe('revision_conflict');

      const rSyncJson = await executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'POST',
        path: '/v0/management/plugins/model-router/usage/prices/sync',
        headers: { 'Content-Type': 'application/json' },
        body: '{}',
      });
      expect(rSyncJson.status).toBe(409);
      expect(rSyncJson.errorCode).toBe('sync_in_progress');

      const r3 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'PUT',
        body: '{}',
      });
      expect(r3.status).toBe(409);
      expect(r3.errorCode).toBeNull();

      const r412 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'PUT',
        headers: { 'If-Match': etag64, 'Content-Type': 'application/json' },
        body: '{}',
      });
      expect(r412.status).toBe(412);
      expect(r412.etag).toBe(etag64);
      expect(r412.errorCode).toBe('revision_conflict');

      // 401 and 403 are returned structured cleanly without global logout
      const r4 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(r4.ok).toBe(false);
      expect(r4.status).toBe(401);
      expect(r4.errorCode).toBe('invalid_management_key');

      const r403 = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(r403.ok).toBe(false);
      expect(r403.status).toBe(403);
      expect(r403.errorCode).toBe('forbidden');
      expect(unauthorizedListener).not.toHaveBeenCalled();
      expect(useAuthStore.getState().connectionStatus).toBe('connected');

      // Redirect fails closed
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'GET',
        })
      ).rejects.toMatchObject({ code: 'redirect_blocked' });

      window.removeEventListener('unauthorized', unauthorizedListener);
    });

    it('aborts and rejects in-flight requests on document reload, iframe navigation, or revocation', async () => {
      seedConnectedAuthAndCatalog();
      const { iframe, contentWindow, setDocument } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      // 1. Document reloads while fetch is in flight -> never delivers stale response
      let resolveFetch1!: (resp: Response) => void;
      const fetchMock = vi.fn().mockImplementationOnce(
        () =>
          new Promise<Response>((resolve) => {
            resolveFetch1 = resolve;
          })
      );
      vi.stubGlobal('fetch', fetchMock);

      const pending1 = executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      setDocument({ nodeType: 9 } as unknown as Document);
      resolveFetch1(createMockResponse({ status: 200, body: '{"secret":true}' }));
      await expect(pending1).rejects.toBeInstanceOf(PluginHostBridgeError);
      await expect(pending1).rejects.toMatchObject({ code: 'request_aborted' });

      // 2. clearAllPluginHostBridges aborts in-flight fetch signal immediately
      let capturedSignal: AbortSignal | undefined;
      fetchMock.mockImplementationOnce((_url: string, init?: RequestInit) => {
        capturedSignal = init?.signal ?? undefined;
        return new Promise<Response>((_resolve, reject) => {
          capturedSignal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'));
          });
        });
      });

      const pending2 = executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(capturedSignal?.aborted).toBe(false);
      clearAllPluginHostBridges();
      expect(capturedSignal?.aborted).toBe(true);
      await expect(pending2).rejects.toMatchObject({ code: 'request_aborted' });
    });

    it('routes all 14 Model Router v0.7.0 declared management routes, handles 304 Not Modified + If-None-Match, and allows X-CPA-Version', async () => {
      const modelRouterV070Routes: ReadonlyArray<{
        method: 'GET' | 'POST' | 'PUT';
        path: string;
        query?: string | Record<string, string | readonly string[]>;
        body?: string;
      }> = [
        // 9 GET routes
        { method: 'GET', path: '/v0/management/plugins/model-router/catalog' },
        { method: 'GET', path: '/v0/management/plugins/model-router/activity', query: { limit: '25' } },
        {
          method: 'GET',
          path: '/v0/management/plugins/model-router/activity/detail',
          query: 'id=evt-42&tag=a&tag=b',
        },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/dashboard' },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/overview' },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/groups' },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/requests' },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/prices' },
        { method: 'GET', path: '/v0/management/plugins/model-router/usage/preferences' },
        // 3 POST routes
        { method: 'POST', path: '/v0/management/plugins/model-router/validate', body: '{"rules":[]}' },
        { method: 'POST', path: '/v0/management/plugins/model-router/usage/prices/sync', body: '{}' },
        { method: 'POST', path: '/v0/management/plugins/model-router/usage/reset', body: '{}' },
        // 2 PUT routes
        { method: 'PUT', path: '/v0/management/plugins/model-router/usage/prices', body: '{"models":{}}' },
        {
          method: 'PUT',
          path: '/v0/management/plugins/model-router/usage/preferences',
          body: '{"currency":"USD"}',
        },
      ];
      expect(modelRouterV070Routes).toHaveLength(14);

      seedConnectedAuthAndCatalog({
        plugins: [
          makePlugin({
            managementRoutes: modelRouterV070Routes.map(({ method, path }) => ({ method, path })),
          }),
        ],
      });
      const { iframe, contentWindow } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
        createMockResponse({
          status: 200,
          body: JSON.stringify({ method: init?.method }),
          headers: {
            'Content-Type': 'application/json',
            'X-CPA-Version': 'v8.1.30',
            'Set-Cookie': 'edge=hidden',
          },
        })
      );
      vi.stubGlobal('fetch', fetchMock);

      for (const route of modelRouterV070Routes) {
        const resp = await executePluginHostBridgeRequest(contentWindow, {
          target: 'route',
          method: route.method,
          path: route.path,
          ...(route.query !== undefined ? { query: route.query } : {}),
          ...(route.body !== undefined
            ? { headers: { 'Content-Type': 'application/json' }, body: route.body }
            : {}),
        });
        expect(resp.ok).toBe(true);
        expect(resp.status).toBe(200);
        expect(resp.headers['x-cpa-version']).toBe('v8.1.30');
        expect(resp.headers['set-cookie']).toBeUndefined();
      }

      expect(fetchMock).toHaveBeenCalledTimes(14);
      // Verify nested route subpaths and query encoding preserved verbatim
      expect(fetchMock.mock.calls[2]?.[0]).toBe(
        '/ctrl/api/v2/cpamp/v8/management/plugin-routes/model-router/plugins/model-router/activity/detail?id=evt-42&tag=a&tag=b'
      );
      expect(fetchMock.mock.calls[10]?.[0]).toBe(
        '/ctrl/api/v2/cpamp/v8/management/plugin-routes/model-router/plugins/model-router/usage/prices/sync'
      );
      expect(fetchMock.mock.calls[13]?.[0]).toBe(
        '/ctrl/api/v2/cpamp/v8/management/plugin-routes/model-router/plugins/model-router/usage/preferences'
      );
      const lastInit = fetchMock.mock.calls[13]?.[1] as RequestInit;
      expect(Object.getPrototypeOf(lastInit.headers)).toBeNull();
      expect(lastInit.headers).toMatchObject({
        'X-CPA-Plugin-Generation': '3',
        'X-CPA-Plugin-SHA256': VALID_SHA_LOWER,
      });

      // 304 Not Modified with If-None-Match succeeds cleanly without triggering redirect_blocked
      const etag = `"${'c'.repeat(64)}"`;
      fetchMock.mockResolvedValueOnce(
        createMockResponse({
          status: 304,
          statusText: 'Not Modified',
          body: '',
          headers: { ETag: etag, 'X-CPA-Version': 'v8.1.30' },
        })
      );
      const notModified = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
        headers: { 'If-None-Match': etag },
      });
      expect(notModified.ok).toBe(false);
      expect(notModified.status).toBe(304);
      expect(notModified.body).toBe('');
      expect(notModified.etag).toBe(etag);
      expect(notModified.headers['x-cpa-version']).toBe('v8.1.30');
      expect(notModified.errorCode).toBeNull();

      // Still block opaqueredirect / redirected === true even on status 304, and block other 3xx statuses
      for (const blockedResp of [
        createMockResponse({ status: 304, type: 'opaqueredirect', redirected: false }),
        createMockResponse({ status: 304, type: 'basic', redirected: true }),
        createMockResponse({ status: 307, type: 'basic', redirected: false }),
      ]) {
        fetchMock.mockResolvedValueOnce(blockedResp);
        await expect(
          executePluginHostBridgeRequest(contentWindow, { target: 'config', method: 'GET' })
        ).rejects.toMatchObject({ code: 'redirect_blocked' });
      }
    });

    it('supports same-origin Panel Lite request transport and refuses cross-origin Panel Lite targets', async () => {
      seedConnectedAuthAndCatalog({
        sessionMode: 'external_panel',
        apiBase: 'http://localhost:5173',
        managementKey: 'panel-lite-secret',
        rememberPassword: false,
      });
      const { iframe, contentWindow } = createMockPluginFrame();
      const reg = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173',
      });
      expect(reg).not.toBeNull();

      const ctx = window.__CPAMP_PLUGIN_HOST__?.getBridgeContext(contentWindow);
      expect(ctx).toMatchObject({
        mode: 'panel-lite',
        managementBase: '/v8/management',
        pluginConfigUrl: '/v8/management/config/plugins/configs/model-router',
        pluginRouteBase: '/v8/management/plugin-routes/model-router',
        credentials: 'omit',
      });

      const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) =>
        createMockResponse({
          status: 200,
          body: '{"panelLite":true}',
          headers: { 'Content-Type': 'application/json', ETag: '"pl-1"' },
        })
      );
      vi.stubGlobal('fetch', fetchMock);

      const cfgResp = await window.__CPAMP_PLUGIN_HOST__!.request(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(cfgResp.ok).toBe(true);
      expect(fetchMock.mock.calls[0]?.[0]).toBe('/v8/management/config/plugins/configs/model-router');
      expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
        credentials: 'omit',
        headers: { Authorization: 'Bearer panel-lite-secret' },
      });

      const routeResp = await window.__CPAMP_PLUGIN_HOST__!.request(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(routeResp.ok).toBe(true);
      expect(fetchMock.mock.calls[1]?.[0]).toBe(
        '/v8/management/plugin-routes/model-router/plugins/model-router/catalog'
      );

      // Cross-origin Panel Lite apiBase refuses registration and request
      clearAllPluginHostBridges();
      seedConnectedAuthAndCatalog({
        sessionMode: 'external_panel',
        apiBase: 'https://remote-cpa.example:8317',
        managementKey: 'remote-key',
      });
      const crossFrame = createMockPluginFrame();
      expect(
        registerPluginHostBridge(crossFrame.iframe, {
          pluginId: 'model-router',
          apiBase: 'https://remote-cpa.example:8317',
        })
      ).toBeNull();
      await expect(
        window.__CPAMP_PLUGIN_HOST__!.request(crossFrame.contentWindow, {
          target: 'config',
          method: 'GET',
        })
      ).rejects.toMatchObject({ code: 'unauthorized_caller' });
    });

    it('enforces finite host timeout across fetch and streaming body reads, plus 4 MiB response cap and 2 MiB request body cap', async () => {
      vi.useFakeTimers();
      try {
        seedConnectedAuthAndCatalog();
        const { iframe, contentWindow, getIframeListenerCount, getWindowListenerCount } = createMockPluginFrame();
        registerPluginHostBridge(iframe, {
          pluginId: 'model-router',
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        });

        const fetchMock = vi.fn();
        vi.stubGlobal('fetch', fetchMock);

        // Invalid timeoutMs fails closed
        for (const badTimeout of [0, -50, Number.NaN, Number.POSITIVE_INFINITY, '200']) {
          await expect(
            executePluginHostBridgeRequest(contentWindow, {
              target: 'config',
              method: 'GET',
              timeoutMs: badTimeout as unknown as number,
            })
          ).rejects.toMatchObject({ code: 'invalid_timeout' });
        }

        // Request body > 2 MiB (ASCII and multi-byte UTF-8) fails closed without calling fetch
        const twoMiB = 2 * 1024 * 1024;
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'config',
            method: 'PUT',
            body: 'a'.repeat(twoMiB + 1),
          })
        ).rejects.toMatchObject({ code: 'request_body_too_large' });
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'config',
            method: 'PUT',
            // 700,000 CJK chars = 2,100,000 UTF-8 bytes (> 2,097,152) despite .length < 2 MiB
            body: '中'.repeat(700_000),
          })
        ).rejects.toMatchObject({ code: 'request_body_too_large' });
        expect(fetchMock).not.toHaveBeenCalled();

        // Exact 2 MiB request body succeeds
        fetchMock.mockResolvedValueOnce(createMockResponse({ status: 200, body: '{}' }));
        const okTwoMiB = await executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'PUT',
          body: 'a'.repeat(twoMiB),
        });
        expect(okTwoMiB.ok).toBe(true);

        // Timeout during stalled fetch (clamped min 100ms when passing 50ms)
        let stalledFetchSignal: AbortSignal | undefined;
        fetchMock.mockImplementationOnce((_url: string, init?: RequestInit) => {
          stalledFetchSignal = init?.signal ?? undefined;
          return new Promise<Response>(() => {
            // Never resolves
          });
        });
        const timedOutFetch = executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'GET',
          timeoutMs: 50,
        });
        const fetchRejection = expect(timedOutFetch).rejects.toMatchObject({
          code: 'request_timeout',
        });
        await vi.advanceTimersByTimeAsync(99);
        expect(stalledFetchSignal?.aborted).toBe(false);
        await vi.advanceTimersByTimeAsync(2);
        expect(stalledFetchSignal?.aborted).toBe(true);
        await fetchRejection;

        // Timeout during stalled streaming body read cancels reader and rejects with request_timeout
        const streamCancel = vi.fn(async () => undefined);
        const releaseLock = vi.fn();
        fetchMock.mockResolvedValueOnce({
          ok: true,
          status: 200,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: { get: () => null },
          body: {
            getReader: () => ({
              read: () => new Promise(() => {}),
              cancel: streamCancel,
              releaseLock,
            }),
            cancel: streamCancel,
          },
        } as unknown as Response);
        const timedOutStream = executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'GET',
          timeoutMs: 150,
        });
        const streamRejection = expect(timedOutStream).rejects.toMatchObject({
          code: 'request_timeout',
        });
        await vi.advanceTimersByTimeAsync(155);
        await streamRejection;
        expect(streamCancel).toHaveBeenCalled();
        expect(releaseLock).toHaveBeenCalled();

        // Response cap: upfront Content-Length > 4 MiB cancels body without reading
        const fourMiB = 4 * 1024 * 1024;
        const clCancel = vi.fn(async () => undefined);
        const clGetReader = vi.fn();
        fetchMock.mockResolvedValueOnce({
          ok: true,
          status: 200,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: {
            get: (name: string) => (name.toLowerCase() === 'content-length' ? String(fourMiB + 1) : null),
          },
          body: { getReader: clGetReader, cancel: clCancel },
        } as unknown as Response);
        await expect(
          executePluginHostBridgeRequest(contentWindow, { target: 'config', method: 'GET' })
        ).rejects.toMatchObject({ code: 'response_too_large' });
        expect(clCancel).toHaveBeenCalledTimes(1);
        expect(clGetReader).not.toHaveBeenCalled();

        // Response cap: streaming ReadableStream exceeding 4 MiB cancels reader without blocking on a hung cancel() Promise
        const oversizeCancel = vi.fn(() => new Promise<void>(() => {}));
        const oversizeReleaseLock = vi.fn();
        const chunk2MiB = new Uint8Array(2 * 1024 * 1024);
        chunk2MiB.fill(0x61);
        const chunkOver = new Uint8Array(2 * 1024 * 1024 + 1);
        chunkOver.fill(0x62);
        let readIndex = 0;
        fetchMock.mockResolvedValueOnce({
          ok: true,
          status: 200,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: { get: () => null },
          body: {
            getReader: () => ({
              read: vi.fn(async () => {
                readIndex += 1;
                if (readIndex === 1) return { done: false, value: chunk2MiB };
                if (readIndex === 2) return { done: false, value: chunkOver };
                return { done: true, value: undefined };
              }),
              cancel: oversizeCancel,
              releaseLock: oversizeReleaseLock,
            }),
            cancel: oversizeCancel,
          },
        } as unknown as Response);
        await expect(
          executePluginHostBridgeRequest(contentWindow, { target: 'config', method: 'GET' })
        ).rejects.toMatchObject({ code: 'response_too_large' });
        expect(oversizeCancel).toHaveBeenCalledTimes(1);
        expect(oversizeReleaseLock).toHaveBeenCalledTimes(1);
        expect(readIndex).toBe(2);
        expect(getIframeListenerCount('load')).toBe(0);
        expect(getWindowListenerCount('pagehide')).toBe(0);

        // Response cap: fallback response.text() when body is null enforces 4 MiB byte cap
        fetchMock.mockResolvedValueOnce({
          ok: true,
          status: 200,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: { get: () => null },
          body: null,
          text: vi.fn(async () => 'x'.repeat(fourMiB + 1)),
        } as unknown as Response);
        await expect(
          executePluginHostBridgeRequest(contentWindow, { target: 'config', method: 'GET' })
        ).rejects.toMatchObject({ code: 'response_too_large' });
      } finally {
        vi.useRealTimers();
      }
    });

    it('rejects non-plain objects in req/headers/query and enforces strict AbortSignal validation with leak-free cleanup', async () => {
      seedConnectedAuthAndCatalog();
      const { iframe, contentWindow, getIframeListenerCount, getWindowListenerCount } =
        createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) =>
        createMockResponse({ status: 200, body: '{}' })
      );
      vi.stubGlobal('fetch', fetchMock);

      class CustomBox {
        target = 'config';
        'If-Match' = '"v1"';
      }

      // Non-plain req rejected with invalid_request
      for (const nonPlainReq of [
        new Headers(),
        new URLSearchParams(),
        new Map([['target', 'config']]),
        new Set(),
        new CustomBox(),
      ]) {
        await expect(
          executePluginHostBridgeRequest(
            contentWindow,
            nonPlainReq as unknown as PluginHostBridgeRequest
          )
        ).rejects.toMatchObject({ code: 'invalid_request' });
      }

      // Non-plain req.headers rejected (never silently stripping If-Match!)
      for (const nonPlainHeaders of [
        new Headers({ 'If-Match': '"v1"' }),
        new URLSearchParams({ 'If-Match': '"v1"' }),
        new Map([['If-Match', '"v1"']]),
        new Set(['If-Match']),
        new CustomBox(),
      ]) {
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'config',
            method: 'PUT',
            headers: nonPlainHeaders as unknown as Record<string, string>,
            body: '{}',
          })
        ).rejects.toMatchObject({ code: 'invalid_headers' });
      }

      // Non-plain structured req.query rejected
      for (const nonPlainQuery of [
        new URLSearchParams({ limit: '10' }),
        new Map([['limit', '10']]),
        new Set(['limit']),
        new Headers({ limit: '10' }),
        new CustomBox(),
      ]) {
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'route',
            method: 'GET',
            path: '/v0/management/plugins/model-router/catalog',
            query: nonPlainQuery as unknown as Record<string, string>,
          })
        ).rejects.toMatchObject({ code: 'invalid_route_target' });
      }

      // Null-prototype plain records are accepted cleanly
      const nullProtoHeaders = Object.create(null) as Record<string, string>;
      nullProtoHeaders['If-Match'] = '"v1"';
      const okNullProto = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'PUT',
        headers: nullProtoHeaders,
        body: '{}',
      });
      expect(okNullProto.ok).toBe(true);
      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[0]?.[1]?.headers).toMatchObject({ 'If-Match': '"v1"' });

      // Incomplete duck-typed AbortSignal rejected
      for (const badSignal of [
        { aborted: false, addEventListener: vi.fn() },
        { aborted: 'false', addEventListener: vi.fn(), removeEventListener: vi.fn() },
        { aborted: false, removeEventListener: vi.fn() },
      ]) {
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'config',
            method: 'GET',
            signal: badSignal as unknown as AbortSignal,
          })
        ).rejects.toMatchObject({ code: 'invalid_signal' });
      }

      // Throwing signal.addEventListener cleans up without leaking listeners or controllers
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'config',
          method: 'GET',
          signal: {
            aborted: false,
            addEventListener: () => {
              throw new Error('listener attach failed');
            },
            removeEventListener: vi.fn(),
          } as unknown as AbortSignal,
        })
      ).rejects.toMatchObject({ code: 'request_failed' });
      expect(getIframeListenerCount('load')).toBe(0);
      expect(getWindowListenerCount('pagehide')).toBe(0);

      // Throwing signal.removeEventListener in finally does not mask a successful response
      const okWithThrowingCleanup = await executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
        signal: {
          aborted: false,
          addEventListener: vi.fn(),
          removeEventListener: () => {
            throw new Error('cleanup throw');
          },
        } as unknown as AbortSignal,
      });
      expect(okWithThrowingCleanup.ok).toBe(true);
      expect(getIframeListenerCount('load')).toBe(0);
      expect(getWindowListenerCount('pagehide')).toBe(0);
    });

    it('aborts in-flight scoped route requests on runtimeGeneration/artifactSha256 changes, route revocation, and active iframe reload', async () => {
      seedConnectedAuthAndCatalog();
      const { iframe, contentWindow, doc, setDocument, dispatchLoad, dispatchPageHide } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      const capturedSignals: AbortSignal[] = [];
      const fetchMock = vi.fn((_url: string, init?: RequestInit) => {
        if (init?.signal) capturedSignals.push(init.signal);
        return new Promise<Response>(() => {
          // Stays pending until aborted
        });
      });
      vi.stubGlobal('fetch', fetchMock);

      // 1. Mid-flight runtimeGeneration bump -> immediate abort + runtime_changed
      const pendingGen = executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(capturedSignals[0]?.aborted).toBe(false);
      usePluginCatalogStore.setState({
        plugins: [makePlugin({ runtimeGeneration: 4 })],
      });
      expect(capturedSignals[0]?.aborted).toBe(true);
      await expect(pendingGen).rejects.toMatchObject({ code: 'runtime_changed' });

      // 2. Mid-flight artifactSha256 change -> immediate abort + runtime_changed
      const pendingSha = executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(capturedSignals[1]?.aborted).toBe(false);
      usePluginCatalogStore.setState({
        plugins: [makePlugin({ runtimeGeneration: 4, artifactSha256: 'b'.repeat(64) })],
      });
      expect(capturedSignals[1]?.aborted).toBe(true);
      await expect(pendingSha).rejects.toMatchObject({ code: 'runtime_changed' });

      // 3. Mid-flight route removal -> immediate abort + route_revoked
      const pendingRoute = executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(capturedSignals[2]?.aborted).toBe(false);
      usePluginCatalogStore.setState({
        plugins: [
          makePlugin({
            runtimeGeneration: 4,
            artifactSha256: 'b'.repeat(64),
            managementRoutes: [{ method: 'HEAD', path: '/v0/management/status' }],
          }),
        ],
      });
      expect(capturedSignals[2]?.aborted).toBe(true);
      await expect(pendingRoute).rejects.toMatchObject({ code: 'route_revoked' });

      // 4a. Initial iframe 'load' event with the SAME document must NOT abort startup requests
      let resolveStartupFetch!: (res: Response) => void;
      fetchMock.mockImplementationOnce(
        (_input: unknown, init?: RequestInit) =>
          new Promise<Response>((resolve, reject) => {
            const sig = init?.signal;
            if (sig) capturedSignals.push(sig);
            resolveStartupFetch = resolve;
            sig?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')));
          })
      );
      const startupRequest = executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(capturedSignals[3]?.aborted).toBe(false);
      dispatchLoad();
      expect(capturedSignals[3]?.aborted).toBe(false);
      resolveStartupFetch(
        createMockResponse({
          status: 200,
          body: JSON.stringify({ startup: true }),
          headers: { 'content-type': 'application/json' },
        })
      );
      await expect(startupRequest).resolves.toMatchObject({
        ok: true,
        status: 200,
        body: JSON.stringify({ startup: true }),
      });

      // 4b. Subsequent iframe 'load' event AFTER document replacement aborts in-flight fetch immediately
      const pendingReload = executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(capturedSignals[4]?.aborted).toBe(false);
      dispatchLoad(); // initial load on same document still keeps it alive
      expect(capturedSignals[4]?.aborted).toBe(false);
      const replacedDoc = {} as Document;
      setDocument(replacedDoc);
      dispatchLoad(); // reload with replaced document aborts immediately
      expect(capturedSignals[4]?.aborted).toBe(true);
      await expect(pendingReload).rejects.toMatchObject({ code: 'request_aborted' });

      // Restore original document for pagehide check
      setDocument(doc);

      // 5. Active callerWindow 'pagehide' event aborts in-flight fetch immediately
      const pendingPageHide = executePluginHostBridgeRequest(contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(capturedSignals[5]?.aborted).toBe(false);
      dispatchPageHide();
      expect(capturedSignals[5]?.aborted).toBe(true);
      await expect(pendingPageHide).rejects.toMatchObject({ code: 'request_aborted' });
    });

    it('keeps a pre-reload cached window.__CPAMP_PLUGIN_HOST__ facade detached from stale state across vi.resetModules() and working with fresh registrations', async () => {
      __resetPluginHostBridgeRegistryForTests();
      vi.resetModules();

      const [{ useAuthStore: authV1 }, catalogModV1, registryV1] = await Promise.all([
        import('@/stores/useAuthStore'),
        import('@/stores/usePluginCatalogStore'),
        import('./pluginHostBridgeRegistry'),
      ]);

      const apiBase = 'http://localhost:5173/ctrl/api/v2/cpamp';
      authV1.setState({
        isAuthenticated: true,
        apiBase,
        managementKey: 'old-secret-before-reload',
        rememberPassword: false,
        connectionStatus: 'connected',
        connectionError: null,
        supportsPlugin: true,
        sessionMode: 'manager_embedded',
        serverVersion: 'v8.1.30',
      });
      catalogModV1.usePluginCatalogStore.setState({
        scopeKey: catalogModV1.buildPluginCatalogScopeKey(
          'connected',
          apiBase,
          'old-secret-before-reload',
          true
        ),
        status: 'loaded',
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [makePlugin({ runtimeGeneration: 3 })],
        manifestsByPluginId: {},
        manifestStatesByPluginId: {},
        loading: false,
        loaded: true,
        manifestsSettled: true,
        error: null,
        errorStatus: null,
        lastFetchedAt: Date.now(),
      });

      const oldFrame = createMockPluginFrame();
      registryV1.registerPluginHostBridge(oldFrame.iframe, { pluginId: 'model-router', apiBase });
      const cachedFacade = window.__CPAMP_PLUGIN_HOST__;
      expect(cachedFacade).toBeDefined();
      expect(cachedFacade!.getBridgeContext(oldFrame.contentWindow)?.runtimeGeneration).toBe(3);

      // Start an in-flight request before module reload
      let oldInFlightSignal: AbortSignal | undefined;
      const fetchMock = vi.fn((_url: string, init?: RequestInit) => {
        oldInFlightSignal = init?.signal ?? undefined;
        return new Promise<Response>(() => {});
      });
      vi.stubGlobal('fetch', fetchMock);
      const oldPending = cachedFacade!.request(oldFrame.contentWindow, {
        target: 'config',
        method: 'GET',
      });
      expect(oldInFlightSignal?.aborted).toBe(false);

      // Reload module graph WITHOUT resetting window.__CPAMP_PLUGIN_HOST__
      vi.resetModules();
      const [{ useAuthStore: authV2 }, catalogModV2, registryV2] = await Promise.all([
        import('@/stores/useAuthStore'),
        import('@/stores/usePluginCatalogStore'),
        import('./pluginHostBridgeRegistry'),
      ]);

      try {
        // Cached facade identity stays intact while previous module registrations & requests are torn down
        expect(window.__CPAMP_PLUGIN_HOST__).toBe(cachedFacade);
        expect(oldInFlightSignal?.aborted).toBe(true);
        await expect(oldPending).rejects.toMatchObject({ code: 'request_aborted' });
        expect(cachedFacade!.getBridgeContext(oldFrame.contentWindow)).toBeNull();
        await expect(
          cachedFacade!.request(oldFrame.contentWindow, { target: 'config', method: 'GET' })
        ).rejects.toMatchObject({ code: 'unauthorized_caller' });

        // Fresh post-reload auth + catalog + registration work through the SAME pre-reload cachedFacade
        authV2.setState({
          isAuthenticated: true,
          apiBase,
          managementKey: 'fresh-secret-after-reload',
          rememberPassword: false,
          connectionStatus: 'connected',
          connectionError: null,
          supportsPlugin: true,
          sessionMode: 'manager_embedded',
          serverVersion: 'v8.1.30',
        });
        catalogModV2.usePluginCatalogStore.setState({
          scopeKey: catalogModV2.buildPluginCatalogScopeKey(
            'connected',
            apiBase,
            'fresh-secret-after-reload',
            true
          ),
          status: 'loaded',
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [makePlugin({ runtimeGeneration: 9 })],
          manifestsByPluginId: {},
          manifestStatesByPluginId: {},
          loading: false,
          loaded: true,
          manifestsSettled: true,
          error: null,
          errorStatus: null,
          lastFetchedAt: Date.now(),
        });

        const newFrame = createMockPluginFrame();
        registryV2.registerPluginHostBridge(newFrame.iframe, { pluginId: 'model-router', apiBase });
        expect(cachedFacade!.getBridgeContext(newFrame.contentWindow)?.runtimeGeneration).toBe(9);

        fetchMock.mockResolvedValueOnce(createMockResponse({ status: 200, body: '{"reloaded":true}' }));
        const resp = await cachedFacade!.request(newFrame.contentWindow, {
          target: 'config',
          method: 'GET',
        });
        expect(resp.ok).toBe(true);
        expect(fetchMock.mock.calls[1]?.[1]?.headers).toMatchObject({
          Authorization: 'Bearer fresh-secret-after-reload',
        });
      } finally {
        registryV2.__resetPluginHostBridgeRegistryForTests();
      }
    });

    it('blocks binary and SSE Content-Types, validates UTF-8 strictly, and skips body reads for HEAD and null-body statuses', async () => {
      const blockedSamples = [
        'image/png',
        'Image/SVG+XML; charset=utf-8',
        'audio/mpeg',
        'video/mp4',
        'font/woff2',
        'multipart/form-data; boundary=abc',
        'text/event-stream',
        ' TEXT/EVENT-STREAM ; charset=utf-8 ',
        'application/octet-stream',
        'application/pdf',
        'application/zip',
        'application/gzip',
        'application/x-gzip',
        'application/x-tar',
        'application/x-bzip2',
        'application/x-xz',
        'application/x-7z-compressed',
        'application/x-rar-compressed',
        'application/wasm',
        'application/protobuf',
        'application/x-protobuf',
        'application/grpc',
        'application/msgpack',
        'application/cbor',
        'application/vnd.ms-excel',
        'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      ];
      for (const sample of blockedSamples) {
        expect(isBlockedBridgeResponseContentType(sample), `expected ${sample} blocked`).toBe(true);
      }
      for (const allowedSample of [
        null,
        '',
        '   ',
        '; charset=utf-8',
        'text/plain',
        'text/plain; charset=utf-8',
        'application/json',
        'application/problem+json; charset=utf-8',
        'text/html',
      ]) {
        expect(
          isBlockedBridgeResponseContentType(allowedSample),
          `expected ${String(allowedSample)} allowed`
        ).toBe(false);
      }

      seedConnectedAuthAndCatalog();
      const { iframe, contentWindow } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });

      const fetchMock = vi.fn();
      vi.stubGlobal('fetch', fetchMock);

      // 1. Blocked Content-Types reject with unsupported_response_content_type and cancel stream without reading body
      for (const blockedType of ['image/png', 'application/octet-stream', 'application/pdf', 'text/event-stream']) {
        const streamCancel = vi.fn(async () => undefined);
        const getReader = vi.fn();
        const textFn = vi.fn(async () => 'should-not-read');
        const arrayBufferFn = vi.fn(async () => new ArrayBuffer(4));
        fetchMock.mockResolvedValueOnce({
          ok: true,
          status: 200,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: {
            get: (name: string) => (name.toLowerCase() === 'content-type' ? blockedType : null),
          },
          body: { getReader, cancel: streamCancel },
          text: textFn,
          arrayBuffer: arrayBufferFn,
        } as unknown as Response);

        const rejectedCode: PluginHostBridgeErrorCode = 'unsupported_response_content_type';
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'route',
            method: 'GET',
            path: '/v0/management/plugins/model-router/catalog',
          })
        ).rejects.toMatchObject({ code: rejectedCode });
        expect(streamCancel).toHaveBeenCalledTimes(1);
        expect(getReader).not.toHaveBeenCalled();
        expect(textFn).not.toHaveBeenCalled();
        expect(arrayBufferFn).not.toHaveBeenCalled();
      }

      // 2. Non-UTF-8 bytes in streaming body under empty or text/plain Content-Type reject with invalid_response_encoding
      const invalidEncodingCode: PluginHostBridgeErrorCode = 'invalid_response_encoding';
      for (const ctHeader of [null, 'text/plain; charset=utf-8']) {
        fetchMock.mockResolvedValueOnce(
          new Response(new Uint8Array([0xff, 0xfe, 0x80]), {
            status: 200,
            statusText: 'OK',
            headers: ctHeader ? { 'Content-Type': ctHeader } : undefined,
          })
        );
        await expect(
          executePluginHostBridgeRequest(contentWindow, {
            target: 'route',
            method: 'GET',
            path: '/v0/management/plugins/model-router/catalog',
          })
        ).rejects.toMatchObject({ code: invalidEncodingCode });
      }

      // 3. Valid multi-byte UTF-8 split across chunks merges cleanly before decoding
      let splitIndex = 0;
      fetchMock.mockResolvedValueOnce({
        ok: true,
        status: 200,
        statusText: 'OK',
        type: 'basic',
        redirected: false,
        headers: { get: (name: string) => (name.toLowerCase() === 'content-type' ? 'text/plain' : null) },
        body: {
          getReader: () => ({
            read: async () => {
              splitIndex += 1;
              if (splitIndex === 1) return { done: false, value: new Uint8Array([0xe4, 0xb8]) };
              if (splitIndex === 2) return { done: false, value: new Uint8Array([0xad]) };
              return { done: true, value: undefined };
            },
            cancel: vi.fn(async () => undefined),
            releaseLock: vi.fn(),
          }),
          cancel: vi.fn(async () => undefined),
        },
      } as unknown as Response);
      const splitResp = await executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(splitResp.body).toBe('中');

      // 4. Fallback without response.body uses arrayBuffer + fatal UTF-8 decoder when available
      fetchMock.mockResolvedValueOnce({
        ok: true,
        status: 200,
        statusText: 'OK',
        type: 'basic',
        redirected: false,
        headers: { get: (name: string) => (name.toLowerCase() === 'content-type' ? 'text/plain' : null) },
        body: null,
        arrayBuffer: vi.fn(async () => new Uint8Array([0xff, 0xfe]).buffer),
        text: vi.fn(async () => 'should-not-use-text'),
      } as unknown as Response);
      await expect(
        executePluginHostBridgeRequest(contentWindow, {
          target: 'route',
          method: 'GET',
          path: '/v0/management/plugins/model-router/catalog',
        })
      ).rejects.toMatchObject({ code: 'invalid_response_encoding' });

      fetchMock.mockResolvedValueOnce({
        ok: true,
        status: 200,
        statusText: 'OK',
        type: 'basic',
        redirected: false,
        headers: { get: (name: string) => (name.toLowerCase() === 'content-type' ? 'text/plain' : null) },
        body: null,
        arrayBuffer: vi.fn(async () => new TextEncoder().encode('hello utf8').buffer),
      } as unknown as Response);
      const arrBufOk = await executePluginHostBridgeRequest(contentWindow, {
        target: 'route',
        method: 'GET',
        path: '/v0/management/plugins/model-router/catalog',
      });
      expect(arrBufOk.body).toBe('hello utf8');

      // 5. HEAD and null-body statuses (204, 205, 304) with application/octet-stream succeed without reading body
      for (const testCase of [
        { method: 'HEAD' as const, path: '/v0/management/status', status: 200 },
        { method: 'GET' as const, path: '/v0/management/plugins/model-router/catalog', status: 204 },
        { method: 'GET' as const, path: '/v0/management/plugins/model-router/catalog', status: 205 },
        { method: 'GET' as const, path: '/v0/management/plugins/model-router/catalog', status: 304 },
      ]) {
        const getReader = vi.fn();
        const cancel = vi.fn(async () => undefined);
        const text = vi.fn(async () => 'ignored');
        const arrayBuffer = vi.fn(async () => new ArrayBuffer(4));
        fetchMock.mockResolvedValueOnce({
          ok: testCase.status >= 200 && testCase.status < 300,
          status: testCase.status,
          statusText: 'OK',
          type: 'basic',
          redirected: false,
          headers: {
            get: (name: string) =>
              name.toLowerCase() === 'content-type' ? 'application/octet-stream' : null,
          },
          body: { getReader, cancel },
          text,
          arrayBuffer,
        } as unknown as Response);

        const resp = await executePluginHostBridgeRequest(contentWindow, {
          target: 'route',
          method: testCase.method,
          path: testCase.path,
        });
        expect(resp.status).toBe(testCase.status);
        expect(resp.body).toBe('');
        expect(resp.contentType).toBe('application/octet-stream');
        expect(getReader).not.toHaveBeenCalled();
        expect(text).not.toHaveBeenCalled();
        expect(arrayBuffer).not.toHaveBeenCalled();
        expect(cancel).not.toHaveBeenCalled();
      }
    });
  });

  describe('refreshBridge facade transport', () => {
    const seedRefreshCatalog = (overrides?: Parameters<typeof makePlugin>[0]) => {
      seedConnectedAuthAndCatalog({
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        plugins: [seedPlugin(overrides)],
      });
    };

    const registerCaller = () => {
      const frame = createMockPluginFrame();
      const epoch = registerPluginHostBridge(frame.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(epoch).not.toBeNull();
      return frame;
    };

    const seedPlugin = (overrides?: Parameters<typeof makePlugin>[0]) =>
      makePlugin({
        managementRoutes: [
          { method: 'GET', path: '/v0/management/cpamp-ext/model-router/manifest' },
        ],
        ...overrides,
      });

    const listResponseFor = (plugin: PluginListEntry) => ({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [plugin],
    });

    it('reports unchanged when the refreshed catalog yields the same semantic bridge context', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const listSpy = vi
        .spyOn(pluginsApi, 'list')
        .mockResolvedValue(listResponseFor(seedPlugin()));
      const manifestSpy = vi
        .spyOn(pluginsApi, 'getExtensionManifest')
        .mockResolvedValue({ status: 'absent' });

      const result = await executePluginHostBridgeRefresh(contentWindow);

      expect(listSpy).toHaveBeenCalledTimes(1);
      expect(manifestSpy).toHaveBeenCalledTimes(1);
      expect(result.status).toBe('unchanged');
      expect(result.bridge?.runtimeGeneration).toBe(3);
      expect(Object.isFrozen(result)).toBe(true);
      expect('retryAfterMs' in result).toBe(false);
      listSpy.mockRestore();
      manifestSpy.mockRestore();
    });

    it('reports updated when the refreshed catalog changes runtimeGeneration and artifactSha256', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const listSpy = vi.spyOn(pluginsApi, 'list').mockResolvedValue(
        listResponseFor(seedPlugin({ runtimeGeneration: 4, artifactSha256: VALID_SHA_LOWER }))
      );
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const result = await executePluginHostBridgeRefresh(contentWindow);

      expect(result.status).toBe('updated');
      expect(result.bridge?.runtimeGeneration).toBe(4);
      expect(result.bridge?.artifactSha256).toBe(VALID_SHA_LOWER);
      listSpy.mockRestore();
    });

    it('reports updated when observedGeneration does not match the refreshed bridge even if semantics are unchanged', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      vi.spyOn(pluginsApi, 'list').mockResolvedValue(listResponseFor(seedPlugin()));
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const result = await executePluginHostBridgeRefresh(contentWindow, {
        observedGeneration: 2,
      });

      expect(result.status).toBe('updated');
      expect(result.bridge?.runtimeGeneration).toBe(3);
    });

    it('throttles repeat refreshes within the 3000ms cooldown per iframe without calling the catalog again', async () => {
      vi.useFakeTimers();
      try {
        seedRefreshCatalog();
        const { contentWindow } = registerCaller();
        const listSpy = vi
          .spyOn(pluginsApi, 'list')
          .mockResolvedValue(listResponseFor(seedPlugin()));
        vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

        const first = await executePluginHostBridgeRefresh(contentWindow);
        expect(first.status).toBe('unchanged');
        expect(listSpy).toHaveBeenCalledTimes(1);

        vi.advanceTimersByTime(1000);
        const second = await executePluginHostBridgeRefresh(contentWindow);
        expect(second.status).toBe('throttled');
        expect(second.retryAfterMs).toBe(2000);
        expect(second.bridge?.runtimeGeneration).toBe(3);
        expect(Object.isFrozen(second)).toBe(true);
        expect(listSpy).toHaveBeenCalledTimes(1);

        vi.advanceTimersByTime(2000);
        const third = await executePluginHostBridgeRefresh(contentWindow);
        expect(third.status).toBe('unchanged');
        expect(listSpy).toHaveBeenCalledTimes(2);
      } finally {
        vi.useRealTimers();
      }
    });

    it('reports revoked and unavailable outcomes from the catalog without leaking bridge state', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const listSpy = vi
        .spyOn(pluginsApi, 'list')
        .mockRejectedValue(Object.assign(new Error('forbidden'), { status: 403 }));
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const revoked = await executePluginHostBridgeRefresh(contentWindow);
      expect(revoked.status).toBe('revoked');
      expect(revoked.bridge).toBeNull();
      expect(Object.isFrozen(revoked)).toBe(true);
      listSpy.mockRestore();

      __resetPluginHostBridgeRegistryForTests();
      seedRefreshCatalog();
      const second = registerCaller();
      vi.spyOn(pluginsApi, 'list').mockResolvedValue({
        pluginsEnabled: false,
        pluginsDir: 'plugins',
        plugins: [],
      });
      const unavailable = await executePluginHostBridgeRefresh(second.contentWindow);
      expect(unavailable.status).toBe('unavailable');
      expect(unavailable.bridge).toBeNull();
    });

    it('reports failed when the catalog refresh ends in an error state', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      vi.spyOn(pluginsApi, 'list').mockRejectedValue(new Error('network down'));

      const result = await executePluginHostBridgeRefresh(contentWindow);

      expect(result.status).toBe('failed');
      expect(result.bridge?.runtimeGeneration).toBe(3);
    });

    it('reports failed when the catalog refresh function throws', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
      usePluginCatalogStore.setState({
        refreshCatalogCoalesced: vi.fn(async () => {
          throw new Error('refresh crashed');
        }),
      });
      try {
        const result = await executePluginHostBridgeRefresh(contentWindow);
        expect(result.status).toBe('failed');
        expect(result.bridge?.runtimeGeneration).toBe(3);
        expect(Object.isFrozen(result)).toBe(true);
      } finally {
        usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
      }
    });

    it('reports superseded when the catalog refresh reports superseded for a scope change', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
      usePluginCatalogStore.setState({
        refreshCatalogCoalesced: vi.fn(async () => 'superseded' as const),
      });
      try {
        const result = await executePluginHostBridgeRefresh(contentWindow);
        expect(result.status).toBe('superseded');
        expect(result.bridge?.runtimeGeneration).toBe(3);
        expect(Object.isFrozen(result)).toBe(true);
      } finally {
        usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
      }
    });

    it('reports superseded when the iframe document is replaced or the registration is removed mid-refresh', async () => {
      seedRefreshCatalog();
      const frame = registerCaller();
      const listGate = deferred<ReturnType<typeof listResponseFor>>();
      vi.spyOn(pluginsApi, 'list').mockReturnValue(listGate.promise);
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const pendingDoc = executePluginHostBridgeRefresh(frame.contentWindow);
      await Promise.resolve();
      frame.setDocument({ nodeType: 9 } as unknown as Document);
      listGate.resolve(listResponseFor(seedPlugin()));
      const docResult = await pendingDoc;
      expect(docResult.status).toBe('superseded');
      expect(docResult.bridge).toBeNull();

      vi.restoreAllMocks();
      __resetPluginHostBridgeRegistryForTests();
      seedRefreshCatalog();
      const second = registerCaller();
      const secondGate = deferred<ReturnType<typeof listResponseFor>>();
      vi.spyOn(pluginsApi, 'list').mockReturnValue(secondGate.promise);
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const pendingUnregister = executePluginHostBridgeRefresh(second.contentWindow);
      await Promise.resolve();
      unregisterPluginHostBridge(second.iframe);
      secondGate.resolve(listResponseFor(seedPlugin()));
      const unregResult = await pendingUnregister;
      expect(unregResult.status).toBe('superseded');
      expect(unregResult.bridge).toBeNull();
    });

    it('returns unavailable for unauthorized, unregistered, forged, or disconnected callers', async () => {
      seedRefreshCatalog();
      const frame = registerCaller();
      vi.spyOn(pluginsApi, 'list').mockResolvedValue(listResponseFor(seedPlugin()));
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const unregistered = createMockPluginFrame();
      for (const caller of [null, undefined, 'win', window, {}, unregistered.contentWindow]) {
        const result = await executePluginHostBridgeRefresh(caller);
        expect(result.status).toBe('unavailable');
        expect(result.bridge).toBeNull();
        expect(Object.isFrozen(result)).toBe(true);
      }

      frame.setConnected(false);
      const disconnected = await executePluginHostBridgeRefresh(frame.contentWindow);
      expect(disconnected.status).toBe('unavailable');
      expect(disconnected.bridge).toBeNull();
    });

    it('returns revoked when the catalog is already revoked for an unauthorized caller', async () => {
      seedConnectedAuthAndCatalog({ status: 'revoked', apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp' });
      const result = await executePluginHostBridgeRefresh({});
      expect(result.status).toBe('revoked');
      expect(result.bridge).toBeNull();
    });

    it('rejects malformed options and reports unavailable when the catalog store lacks refreshCatalogCoalesced', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();

      const malformed = await executePluginHostBridgeRefresh(contentWindow, {
        observedGeneration: 0,
      });
      expect(malformed.status).toBe('unavailable');
      expect(malformed.bridge).toBeNull();

      const nonPlain = await executePluginHostBridgeRefresh(contentWindow, [] as never);
      expect(nonPlain.status).toBe('unavailable');

      const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
      usePluginCatalogStore.setState({
        refreshCatalogCoalesced: undefined as unknown as typeof original,
      });
      try {
        const result = await executePluginHostBridgeRefresh(contentWindow);
        expect(result.status).toBe('unavailable');
        expect(result.bridge).toBeNull();
      } finally {
        usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
      }
    });

    it('exposes refreshBridge on the frozen non-enumerable global facade and routes through the delegate', async () => {
      seedRefreshCatalog();
      const facade = ensurePluginHostBridgeFacade();
      expect(facade).not.toBeNull();
      expect(Object.isFrozen(facade)).toBe(true);
      expect(typeof facade!.refreshBridge).toBe('function');
      const desc = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
      expect(desc?.writable).toBe(false);
      expect(desc?.enumerable).toBe(false);

      const { contentWindow } = registerCaller();
      vi.spyOn(pluginsApi, 'list').mockResolvedValue(
        listResponseFor(seedPlugin({ runtimeGeneration: 5 }))
      );
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const result = await facade!.refreshBridge(contentWindow, { observedGeneration: 3 });
      expect(result.status).toBe('updated');
      expect(result.bridge?.runtimeGeneration).toBe(5);
    });

    it('coalesces concurrent refreshBridge calls from the same live iframe onto one catalog refresh', async () => {
      seedRefreshCatalog();
      const { contentWindow } = registerCaller();
      const listGate = deferred<{
        pluginsEnabled: boolean;
        pluginsDir: string;
        plugins: PluginListEntry[];
      }>();
      const listSpy = vi.spyOn(pluginsApi, 'list').mockReturnValue(listGate.promise);
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const firstPromise = executePluginHostBridgeRefresh(contentWindow, { observedGeneration: 3 });
      const secondPromise = executePluginHostBridgeRefresh(contentWindow, {
        observedGeneration: 3,
      });
      await Promise.resolve();
      expect(listSpy).toHaveBeenCalledTimes(1);

      listGate.resolve(
        listResponseFor(seedPlugin({ runtimeGeneration: 4, artifactSha256: VALID_SHA_LOWER }))
      );
      const [first, second] = await Promise.all([firstPromise, secondPromise]);

      expect(first.status).toBe('updated');
      expect(second.status).toBe('updated');
      expect(first.bridge?.runtimeGeneration).toBe(4);
      expect(second.bridge?.runtimeGeneration).toBe(4);
      expect(listSpy).toHaveBeenCalledTimes(1);
    });

    it('returns updated immediately within cooldown when observedGeneration is stale and throttles matching generation', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2026-12-20T12:00:00.000Z'));
      try {
        seedRefreshCatalog();
        const { contentWindow } = registerCaller();
        const listSpy = vi.spyOn(pluginsApi, 'list').mockResolvedValue(
          listResponseFor(seedPlugin({ runtimeGeneration: 4, artifactSha256: VALID_SHA_LOWER }))
        );
        vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

        const first = await executePluginHostBridgeRefresh(contentWindow, {
          observedGeneration: 3,
        });
        expect(first.status).toBe('updated');
        expect(first.bridge?.runtimeGeneration).toBe(4);
        expect(listSpy).toHaveBeenCalledTimes(1);

        vi.advanceTimersByTime(200);
        const staleCaller = await executePluginHostBridgeRefresh(contentWindow, {
          observedGeneration: 3,
        });
        expect(staleCaller.status).toBe('updated');
        expect(staleCaller.bridge?.runtimeGeneration).toBe(4);
        expect('retryAfterMs' in staleCaller).toBe(false);
        expect(listSpy).toHaveBeenCalledTimes(1);

        const sameGenCaller = await executePluginHostBridgeRefresh(contentWindow, {
          observedGeneration: 4,
        });
        expect(sameGenCaller.status).toBe('throttled');
        expect(sameGenCaller.retryAfterMs).toBe(2800);
        expect(sameGenCaller.bridge?.runtimeGeneration).toBe(4);
        expect(listSpy).toHaveBeenCalledTimes(1);
      } finally {
        vi.useRealTimers();
      }
    });

    it('returns superseded with null bridge when document is replaced or epoch rotates during thrown, failed, or superseded catalog refresh', async () => {
      // 1. Thrown refresh while document is replaced
      {
        seedRefreshCatalog();
        const frame = registerCaller();
        const gate = deferred<'ok'>();
        const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
        usePluginCatalogStore.setState({
          refreshCatalogCoalesced: vi.fn(() => gate.promise),
        });
        try {
          const pending = executePluginHostBridgeRefresh(frame.contentWindow);
          await Promise.resolve();
          frame.setDocument({ nodeType: 9 } as unknown as Document);
          gate.reject(new Error('network boom'));
          const res = await pending;
          expect(res.status).toBe('superseded');
          expect(res.bridge).toBeNull();
        } finally {
          usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
        }
      }

      // 2. 'failed' outcome while document is replaced
      {
        __resetPluginHostBridgeRegistryForTests();
        seedRefreshCatalog();
        const frame = registerCaller();
        const gate = deferred<'failed'>();
        const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
        usePluginCatalogStore.setState({
          refreshCatalogCoalesced: vi.fn(() => gate.promise),
        });
        try {
          const pending = executePluginHostBridgeRefresh(frame.contentWindow);
          await Promise.resolve();
          frame.setDocument({ nodeType: 9 } as unknown as Document);
          gate.resolve('failed');
          const res = await pending;
          expect(res.status).toBe('superseded');
          expect(res.bridge).toBeNull();
        } finally {
          usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
        }
      }

      // 3. 'superseded' outcome while document is replaced
      {
        __resetPluginHostBridgeRegistryForTests();
        seedRefreshCatalog();
        const frame = registerCaller();
        const gate = deferred<'superseded'>();
        const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
        usePluginCatalogStore.setState({
          refreshCatalogCoalesced: vi.fn(() => gate.promise),
        });
        try {
          const pending = executePluginHostBridgeRefresh(frame.contentWindow);
          await Promise.resolve();
          frame.setDocument({ nodeType: 9 } as unknown as Document);
          gate.resolve('superseded');
          const res = await pending;
          expect(res.status).toBe('superseded');
          expect(res.bridge).toBeNull();
        } finally {
          usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
        }
      }

      // 4. Epoch rotation (re-registering iframe for another plugin) during thrown & failed refresh
      for (const mode of ['throw', 'failed'] as const) {
        __resetPluginHostBridgeRegistryForTests();
        seedConnectedAuthAndCatalog({
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
          plugins: [
            seedPlugin(),
            seedPlugin({
              id: 'other-plugin',
              menus: [{ menu: 'Other', path: '/v0/resource/plugins/other-plugin/index.html', description: '' }],
            }),
          ],
        });
        const frame = registerCaller();
        const gate = deferred<'failed'>();
        const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
        usePluginCatalogStore.setState({
          refreshCatalogCoalesced: vi.fn(() => gate.promise),
        });
        try {
          const pending = executePluginHostBridgeRefresh(frame.contentWindow);
          await Promise.resolve();
          registerPluginHostBridge(frame.iframe, {
            pluginId: 'other-plugin',
            apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
          });
          if (mode === 'throw') {
            gate.reject(new Error('crash'));
          } else {
            gate.resolve('failed');
          }
          const res = await pending;
          expect(res.status).toBe('superseded');
          expect(res.bridge).toBeNull();
        } finally {
          usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
        }
      }
    });

    it('isolates cooldown per iframe, arms cooldown on failed/thrown refreshes, handles ok->null bridge, and rejects malformed options', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2026-12-20T12:00:00.000Z'));
      try {
        seedRefreshCatalog();
        const frameA = registerCaller();
        const frameB = registerCaller();

        const original = usePluginCatalogStore.getState().refreshCatalogCoalesced;
        let mode: 'throw' | 'failed' | 'ok' = 'failed';
        const refreshSpy = vi.fn(async (): Promise<'ok' | 'failed'> => {
          if (mode === 'throw') {
            throw new Error('boom');
          }
          return mode;
        });
        usePluginCatalogStore.setState({ refreshCatalogCoalesced: refreshSpy });

        try {
          // Failed refresh on frameA still arms cooldown for frameA, but not frameB
          const failA = await executePluginHostBridgeRefresh(frameA.contentWindow);
          expect(failA.status).toBe('failed');
          expect(refreshSpy).toHaveBeenCalledTimes(1);

          vi.advanceTimersByTime(500);
          const throttledA = await executePluginHostBridgeRefresh(frameA.contentWindow);
          expect(throttledA.status).toBe('throttled');
          expect(throttledA.retryAfterMs).toBe(2500);
          expect(refreshSpy).toHaveBeenCalledTimes(1);

          // frameB has independent cooldown and thrown refresh also arms frameB cooldown
          mode = 'throw';
          const throwB = await executePluginHostBridgeRefresh(frameB.contentWindow);
          expect(throwB.status).toBe('failed');
          expect(refreshSpy).toHaveBeenCalledTimes(2);

          vi.advanceTimersByTime(400);
          const throttledB = await executePluginHostBridgeRefresh(frameB.contentWindow);
          expect(throttledB.status).toBe('throttled');
          expect(throttledB.retryAfterMs).toBe(2600);
          expect(refreshSpy).toHaveBeenCalledTimes(2);

          // Malformed options fail closed without invoking refreshCatalogCoalesced
          vi.advanceTimersByTime(3100);
          for (const badOpts of [
            { observedGeneration: Number.NaN },
            { observedGeneration: -1 },
            null as unknown as Record<string, unknown>,
          ]) {
            const malformed = await executePluginHostBridgeRefresh(
              frameA.contentWindow,
              badOpts as never
            );
            expect(malformed.status).toBe('unavailable');
            expect(malformed.bridge).toBeNull();
          }
          expect(refreshSpy).toHaveBeenCalledTimes(2);

          // outcome === 'ok' when nextBridge becomes null (plugin removed -> unavailable; catalog revoked -> revoked)
          mode = 'ok';
          refreshSpy.mockImplementationOnce(async () => {
            usePluginCatalogStore.setState({ plugins: [] });
            return 'ok';
          });
          const missingNext = await executePluginHostBridgeRefresh(frameA.contentWindow);
          expect(missingNext.status).toBe('unavailable');
          expect(missingNext.bridge).toBeNull();

          usePluginCatalogStore.setState({ plugins: [seedPlugin()] });
          refreshSpy.mockImplementationOnce(async () => {
            usePluginCatalogStore.setState({ status: 'revoked' });
            return 'ok';
          });
          const revokedNext = await executePluginHostBridgeRefresh(frameB.contentWindow);
          expect(revokedNext.status).toBe('revoked');
          expect(revokedNext.bridge).toBeNull();
        } finally {
          usePluginCatalogStore.setState({ refreshCatalogCoalesced: original });
        }
      } finally {
        vi.useRealTimers();
      }
    });

    it('shares the 3000ms cooldown across host.refreshBridge() and postMessage cpamp:plugin-refresh-bridge in both orderings', async () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date('2026-12-20T12:00:00.000Z'));
      const winProps: Record<string, unknown> = windowState.win;
      const prevDoc = globalThis.document;
      const prevRaf = winProps.requestAnimationFrame;
      const prevCancelRaf = winProps.cancelAnimationFrame;
      const prevGetComputedStyle = winProps.getComputedStyle;
      const prevSetTimeout = winProps.setTimeout;
      const prevClearTimeout = winProps.clearTimeout;

      try {
        winProps.requestAnimationFrame = (cb: () => void) => {
          cb();
          return 1;
        };
        winProps.cancelAnimationFrame = vi.fn();
        winProps.getComputedStyle = () => ({
          length: 0,
          item: () => '',
          getPropertyValue: () => '',
        });
        winProps.setTimeout = globalThis.setTimeout;
        winProps.clearTimeout = globalThis.clearTimeout;
        const hostDocElement = {
          getAttribute: () => null,
          setAttribute: vi.fn(),
          removeAttribute: vi.fn(),
          style: {},
        };
        vi.stubGlobal('document', {
          documentElement: hostDocElement,
          querySelector: () => null,
        });

        const makeStyleBridgeFrame = () => {
          const postMessage = vi.fn();
          const styleMap = new Map<string, string>();
          const attrs = new Map<string, string>();
          const docEl = {
            style: {
              setProperty: (k: string, v: string) => styleMap.set(k, v),
              removeProperty: (k: string) => styleMap.delete(k),
              getPropertyValue: (k: string) => styleMap.get(k) ?? '',
            },
            setAttribute: (k: string, v: string) => attrs.set(k, v),
            getAttribute: (k: string) => attrs.get(k) ?? null,
            removeAttribute: (k: string) => attrs.delete(k),
          };
          const head = {
            firstElementChild: null,
            insertBefore: vi.fn(),
          };
          const doc = {
            nodeType: 9,
            head,
            documentElement: docEl,
            getElementById: () => null,
            querySelector: () => null,
            querySelectorAll: () => [],
            createElement: () => ({ id: '', textContent: '', remove: vi.fn() }),
          } as unknown as Document;
          const contentWindow = {
            parent: windowState.win,
            location: {
              origin: 'http://localhost:5173',
              pathname: '/v0/resource/plugins/model-router/index.html',
            },
            document: doc,
            postMessage,
          } as unknown as Window;
          const iframe = {
            isConnected: true,
            contentDocument: doc,
            contentWindow,
          } as unknown as HTMLIFrameElement;
          return { iframe, contentWindow, postMessage };
        };

        const flushMicrotasks = async () => {
          for (let i = 0; i < 16; i += 1) {
            await Promise.resolve();
          }
        };

        const dispatchRefreshPostMessage = (
          sourceWin: Window,
          requestId: string,
          channelToken: string
        ) => {
          const handlers = Array.from(windowState.listeners.get('message') ?? []);
          for (const handler of handlers) {
            handler({
              type: 'message',
              origin: 'http://localhost:5173',
              source: sourceWin,
              data: {
                type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
                version: 1,
                requestId,
                channelToken,
              },
            } as unknown as MessageEvent);
          }
        };

        const makeHandler = () => async (detail: { observedGeneration?: number }, targetWin: Window) => {
          const res = await executePluginHostBridgeRefresh(targetWin, detail);
          if (res.status === 'updated' || res.status === 'unchanged') {
            return { outcome: 'ok' as const, bridge: res.bridge };
          }
          if (res.status === 'throttled') {
            return {
              outcome: 'throttled' as const,
              retryAfterMs: res.retryAfterMs,
              bridge: res.bridge,
            };
          }
          return { outcome: res.status, bridge: res.bridge };
        };

        // Ordering 1: host.refreshBridge() -> postMessage 50ms later -> postMessage after cooldown expires
        seedRefreshCatalog();
        const frame1 = makeStyleBridgeFrame();
        registerPluginHostBridge(frame1.iframe, {
          pluginId: 'model-router',
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        });
        const listSpy = vi
          .spyOn(pluginsApi, 'list')
          .mockResolvedValue(listResponseFor(seedPlugin()));
        vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

        const styleBridge1 = createPluginHostStyleBridge(frame1.iframe, {
          theme: 'light',
          channelToken: 'tok-shared-1',
          bridge: ensurePluginHostBridgeFacade()!.getBridgeContext(frame1.contentWindow),
          onRefreshBridge: makeHandler(),
        });
        frame1.postMessage.mockClear();

        const directFirst = await executePluginHostBridgeRefresh(frame1.contentWindow);
        expect(directFirst.status).toBe('unchanged');
        expect(listSpy).toHaveBeenCalledTimes(1);

        vi.advanceTimersByTime(50);
        dispatchRefreshPostMessage(frame1.contentWindow, 'msg-after-direct', 'tok-shared-1');
        await flushMicrotasks();
        expect(listSpy).toHaveBeenCalledTimes(1);
        expect(frame1.postMessage.mock.calls[0]?.[0]).toMatchObject({
          type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
          requestId: 'msg-after-direct',
          status: 'throttled',
          retryAfterMs: 2950,
        });

        // After remaining 2950ms elapse, postMessage succeeds immediately (not extended to t=3050ms)
        frame1.postMessage.mockClear();
        vi.advanceTimersByTime(2950);
        dispatchRefreshPostMessage(frame1.contentWindow, 'msg-after-expiry', 'tok-shared-1');
        await flushMicrotasks();
        expect(listSpy).toHaveBeenCalledTimes(2);
        expect(frame1.postMessage.mock.calls[0]?.[0]).toMatchObject({
          type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
          requestId: 'msg-after-expiry',
          status: 'unchanged',
        });
        styleBridge1?.disconnect();

        // Ordering 2: postMessage -> host.refreshBridge() 50ms later
        const frame2 = makeStyleBridgeFrame();
        registerPluginHostBridge(frame2.iframe, {
          pluginId: 'model-router',
          apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        });
        const styleBridge2 = createPluginHostStyleBridge(frame2.iframe, {
          theme: 'light',
          channelToken: 'tok-shared-2',
          bridge: ensurePluginHostBridgeFacade()!.getBridgeContext(frame2.contentWindow),
          onRefreshBridge: makeHandler(),
        });
        frame2.postMessage.mockClear();
        listSpy.mockClear();

        dispatchRefreshPostMessage(frame2.contentWindow, 'msg-first', 'tok-shared-2');
        await flushMicrotasks();
        expect(listSpy).toHaveBeenCalledTimes(1);
        expect(frame2.postMessage.mock.calls[0]?.[0]).toMatchObject({
          type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
          requestId: 'msg-first',
          status: 'unchanged',
        });

        vi.advanceTimersByTime(50);
        const directAfterMsg = await executePluginHostBridgeRefresh(frame2.contentWindow);
        expect(directAfterMsg.status).toBe('throttled');
        expect(directAfterMsg.retryAfterMs).toBe(2950);
        expect(listSpy).toHaveBeenCalledTimes(1);
        styleBridge2?.disconnect();
      } finally {
        vi.useRealTimers();
        vi.stubGlobal('document', prevDoc);
        winProps.requestAnimationFrame = prevRaf;
        winProps.cancelAnimationFrame = prevCancelRaf;
        winProps.getComputedStyle = prevGetComputedStyle;
        winProps.setTimeout = prevSetTimeout;
        winProps.clearTimeout = prevClearTimeout;
      }
    });
  });

  describe('shim notice reporting', () => {
    it('exposes reportShimNotice on the frozen global facade and delivers frozen notices in full-web mode', () => {
      seedConnectedAuthAndCatalog();
      const facade = ensurePluginHostBridgeFacade();
      expect(facade).not.toBeNull();
      expect(Object.isFrozen(facade)).toBe(true);
      expect(typeof facade!.reportShimNotice).toBe('function');
      const desc = Object.getOwnPropertyDescriptor(window, PLUGIN_HOST_GLOBAL_KEY);
      expect(desc?.writable).toBe(false);
      expect(desc?.enumerable).toBe(false);

      const notices: Array<{ kind: string; frozen: boolean }> = [];
      const { iframe, contentWindow } = createMockPluginFrame();
      const epoch = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice: (notice) => {
          notices.push({ kind: notice.kind, frozen: Object.isFrozen(notice) });
        },
      });
      expect(epoch).toBeGreaterThan(0);

      expect(facade!.reportShimNotice(contentWindow, 'undeclared_management_route')).toBe(true);
      expect(facade!.reportShimNotice(contentWindow, 'unsupported_response')).toBe(true);
      expect(notices).toEqual([
        { kind: 'undeclared_management_route', frozen: true },
        { kind: 'unsupported_response', frozen: true },
      ]);
    });

    it('returns false and never invokes onShimNotice for invalid kinds, unauthorized callers, revoked state, or panel-lite mode', () => {
      seedConnectedAuthAndCatalog();
      const onShimNotice = vi.fn();
      const { iframe, contentWindow, setConnected } = createMockPluginFrame();
      registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice,
      });

      // Invalid kinds
      for (const badKind of ['', 'other', null, undefined, 123, { kind: 'undeclared_management_route' }]) {
        expect(reportPluginHostBridgeShimNotice(contentWindow, badKind)).toBe(false);
      }

      // Unauthorized / detached / mismatched callers
      const unregistered = createMockPluginFrame();
      const crossOrigin = createMockPluginFrame({ origin: 'https://other.example' });
      registerPluginHostBridge(crossOrigin.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice,
      });
      const grandchild = createMockPluginFrame({ parent: {} });
      registerPluginHostBridge(grandchild.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice,
      });
      const wrongPath = createMockPluginFrame({
        pathname: '/v0/resource/plugins/other-plugin/index.html',
      });
      registerPluginHostBridge(wrongPath.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice,
      });

      for (const badCaller of [
        null,
        undefined,
        window,
        {},
        unregistered.contentWindow,
        crossOrigin.contentWindow,
        grandchild.contentWindow,
        wrongPath.contentWindow,
      ]) {
        expect(
          reportPluginHostBridgeShimNotice(badCaller, 'undeclared_management_route')
        ).toBe(false);
      }

      setConnected(false);
      expect(
        reportPluginHostBridgeShimNotice(contentWindow, 'undeclared_management_route')
      ).toBe(false);
      setConnected(true);

      // Revoked catalog / disconnected auth fail closed
      usePluginCatalogStore.setState({ status: 'revoked' });
      expect(
        reportPluginHostBridgeShimNotice(contentWindow, 'undeclared_management_route')
      ).toBe(false);
      usePluginCatalogStore.setState({ status: 'loaded' });

      useAuthStore.setState({ connectionStatus: 'disconnected' });
      expect(
        reportPluginHostBridgeShimNotice(contentWindow, 'undeclared_management_route')
      ).toBe(false);

      // Panel-lite mode fails closed
      seedConnectedAuthAndCatalog({
        sessionMode: 'external_panel',
        apiBase: 'http://localhost:5173',
      });
      const panelFrame = createMockPluginFrame();
      const panelNotice = vi.fn();
      registerPluginHostBridge(panelFrame.iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173',
        onShimNotice: panelNotice,
      });
      expect(
        reportPluginHostBridgeShimNotice(panelFrame.contentWindow, 'undeclared_management_route')
      ).toBe(false);
      expect(panelNotice).not.toHaveBeenCalled();
      expect(onShimNotice).not.toHaveBeenCalled();
    });

    it('swallows callback errors safely, allows omitted callback, and updates callback in place without bumping epoch', () => {
      seedConnectedAuthAndCatalog();
      const facade = ensurePluginHostBridgeFacade()!;
      const { iframe, contentWindow } = createMockPluginFrame();

      // Omitted callback succeeds quietly
      const epoch1 = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
      });
      expect(epoch1).toBeGreaterThan(0);
      expect(facade.reportShimNotice(contentWindow, 'undeclared_management_route')).toBe(true);

      // Throwing callback is swallowed safely and returns true
      const throwingCallback = vi.fn(() => {
        throw new Error('listener failed');
      });
      const epoch2 = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice: throwingCallback,
      });
      expect(epoch2).toBe(epoch1);
      expect(() => facade.reportShimNotice(contentWindow, 'unsupported_response')).not.toThrow();
      expect(facade.reportShimNotice(contentWindow, 'unsupported_response')).toBe(true);
      expect(throwingCallback).toHaveBeenCalledTimes(2);

      // Updating callback in place replaces the previous callback without bumping epoch
      const latestCallback = vi.fn();
      const epoch3 = registerPluginHostBridge(iframe, {
        pluginId: 'model-router',
        apiBase: 'http://localhost:5173/ctrl/api/v2/cpamp',
        onShimNotice: latestCallback,
      });
      expect(epoch3).toBe(epoch1);
      expect(facade.reportShimNotice(contentWindow, 'undeclared_management_route')).toBe(true);
      expect(throwingCallback).toHaveBeenCalledTimes(2);
      expect(latestCallback).toHaveBeenCalledTimes(1);
      expect(latestCallback).toHaveBeenCalledWith({ kind: 'undeclared_management_route' });

      // Unregistering blocks further reports
      unregisterPluginHostBridge(iframe, epoch1!);
      expect(facade.reportShimNotice(contentWindow, 'undeclared_management_route')).toBe(false);
      expect(latestCallback).toHaveBeenCalledTimes(1);
    });
  });
});
