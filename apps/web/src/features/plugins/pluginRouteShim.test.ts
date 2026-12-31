import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { memoryStorage } = vi.hoisted(() => {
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
  return { memoryStorage: storage };
});

import type { PluginListEntry } from '@/types';
import type { PluginListResponse } from '@/types';
import { pluginsApi } from '@/services/api/plugins';
import { useAuthStore } from '@/stores/useAuthStore';
import {
  buildPluginCatalogScopeKey,
  usePluginCatalogStore,
} from '@/stores/usePluginCatalogStore';
import type { PluginCatalogRefreshOutcome } from '@/stores/usePluginCatalogStore';
import {
  PluginHostBridgeError,
  __resetPluginHostBridgeRegistryForTests,
  registerPluginHostBridge,
  type PluginHostBridgeRefreshOptions,
  type PluginHostBridgeRefreshResult,
  type PluginHostBridgeRequest,
  type PluginHostBridgeShimNotice,
  type PluginHostBridgeResponse,
} from './pluginHostBridgeRegistry';

const HOST_ORIGIN = 'http://localhost:5173';
const API_BASE = `${HOST_ORIGIN}/ctrl/api/v2/cpamp`;
const PLUGIN_ID = 'sub2api-balance';
const IFRAME_PATHNAME = `/v0/resource/plugins/${PLUGIN_ID}/index.html`;
const FAKE_CALLER_KEY = 'user-entered-key';
const ADMIN_KEY = 'manager-admin-key-for-tests';
const ARTIFACT_SHA_UPPER = 'ABCDEF0123456789'.repeat(4);
const ARTIFACT_SHA_LOWER = ARTIFACT_SHA_UPPER.toLowerCase();
const PAGE_URL = `${HOST_ORIGIN}${IFRAME_PATHNAME}`;
const ROUTE_BASE_REL_PATH = `/ctrl/api/v2/cpamp/v8/management/plugin-routes/${PLUGIN_ID}/sub2api-balance/state`;

const SUB2API_ROUTES = [
  { method: 'GET', path: '/v0/management/sub2api-balance/state' },
  { method: 'POST', path: '/v0/management/sub2api-balance/refresh' },
  { method: 'PUT', path: '/v0/management/sub2api-balance/settings' },
];

const pluginEntry = (overrides: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: PLUGIN_ID,
  path: `plugins/${PLUGIN_ID}.so`,
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: `/v0/resource/plugins/${PLUGIN_ID}/logo.png`,
  configFields: [],
  menus: [
    {
      menu: 'Sub2API Balance',
      path: IFRAME_PATHNAME,
      description: '',
    },
  ],
  metadata: {
    name: 'Sub2API Balance',
    version: '0.3.3',
    author: 'cpamp',
    githubRepository: '',
    logo: '',
    configFields: [],
  },
  runtimeGeneration: 3,
  artifactSha256: ARTIFACT_SHA_UPPER,
  fused: false,
  managementRoutes: SUB2API_ROUTES,
  ...overrides,
});

const seedStores = (options?: {
  apiBase?: string;
  managementKey?: string;
  sessionMode?: 'manager_embedded' | 'external_panel' | '';
  plugins?: PluginListEntry[];
  pluginsEnabled?: boolean;
  status?: 'idle' | 'loading' | 'loaded' | 'error' | 'revoked';
  supportsPlugin?: boolean;
  connectionStatus?: 'connected' | 'disconnected';
}) => {
  const apiBase = options?.apiBase ?? API_BASE;
  const managementKey = options?.managementKey ?? ADMIN_KEY;
  const connectionStatus = options?.connectionStatus ?? 'connected';
  const supportsPlugin = options?.supportsPlugin ?? true;
  useAuthStore.setState({
    isAuthenticated: connectionStatus === 'connected',
    apiBase,
    managementKey,
    rememberPassword: false,
    connectionStatus,
    connectionError: null,
    supportsPlugin,
    sessionMode: options?.sessionMode ?? 'manager_embedded',
    serverVersion: 'v8.1.30',
  });
  const scopeKey = buildPluginCatalogScopeKey(
    connectionStatus,
    apiBase,
    managementKey,
    supportsPlugin
  );
  usePluginCatalogStore.setState({
    scopeKey,
    status: options?.status ?? 'loaded',
    pluginsEnabled: options?.pluginsEnabled ?? true,
    pluginsDir: 'plugins',
    plugins: options?.plugins ?? [pluginEntry()],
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

type ShimmableWindow = Window & {
  fetch: typeof fetch;
  XMLHttpRequest?: typeof XMLHttpRequest;
};

const headersRecord = (
  headers: HeadersInit | undefined
): Record<string, string> => {
  const out: Record<string, string> = {};
  if (!headers) return out;
  if (headers instanceof Headers) {
    headers.forEach((value, key) => {
      out[key.toLowerCase()] = value;
    });
    return out;
  }
  if (Array.isArray(headers)) {
    for (const pair of headers) out[String(pair[0]).toLowerCase()] = String(pair[1]);
    return out;
  }
  for (const [key, value] of Object.entries(headers)) out[key.toLowerCase()] = value;
  return out;
};

type RouteFetchMock = ReturnType<
  typeof vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>
>;

const newXhr = (win: ShimmableWindow): XMLHttpRequest => {
  const XhrCtor = win.XMLHttpRequest;
  expect(XhrCtor).toBeDefined();
  return new XhrCtor!();
};

const jsonResponse = (status: number, body: unknown, statusText = '') =>
  new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

interface PluginFrame {
  iframe: HTMLIFrameElement;
  contentWindow: Window;
  document: Document;
  pathname: string;
  setPathname: (next: string) => void;
  setDocument: (next: Document) => void;
  dispatchPageHide: () => void;
}

const createPluginFrame = (
  hostWindow: Window,
  options?: { pathname?: string; parent?: unknown; origin?: string; windowOverride?: Window }
): PluginFrame => {
  const origin = options?.origin ?? HOST_ORIGIN;
  const pathname = options?.pathname ?? IFRAME_PATHNAME;
  const doc = { nodeType: 9 } as unknown as Document;
  const windowListeners = new Map<string, Set<EventListener>>();
  let currentPathname = pathname;
  const locationState = {
    origin,
    get href() {
      return `${origin}${currentPathname}`;
    },
    get pathname() {
      return currentPathname;
    },
  };
  const baseWindow = {
    parent: options?.parent ?? hostWindow,
    location: locationState,
    document: doc,
    addEventListener: (type: string, listener: EventListener) => {
      const set = windowListeners.get(type) ?? new Set<EventListener>();
      set.add(listener);
      windowListeners.set(type, set);
    },
    removeEventListener: (type: string, listener: EventListener) => {
      windowListeners.get(type)?.delete(listener);
    },
  };
  const contentWindow = options?.windowOverride ?? (baseWindow as unknown as Window);
  const iframe = {
    isConnected: true,
    contentWindow,
    contentDocument: doc,
  } as unknown as HTMLIFrameElement;
  return {
    iframe,
    contentWindow,
    document: doc,
    pathname,
    setPathname: (next: string) => {
      currentPathname = next;
    },
    setDocument: (next: Document) => {
      (contentWindow as unknown as { document: Document }).document = next;
      (iframe as unknown as { contentDocument: Document }).contentDocument = next;
    },
    dispatchPageHide: () => {
      const event = new Event('pagehide');
      windowListeners.get('pagehide')?.forEach((listener) => listener(event));
    },
  };
};

interface ShimWorld {
  hostWindow: Window;
  childWindow: Window;
  frame: PluginFrame;
  nativeFetch: (input: unknown, init?: RequestInit) => Promise<Response>;
  nativeFetchCalls: Array<{ input: unknown; init: RequestInit | undefined }>;
  nativeXhrCalls: Array<{
    method: string;
    url: string;
    async: boolean;
    headers: Array<[string, string]>;
    body: unknown;
    aborted: boolean;
  }>;
}

type CrossRealmWindow = ShimmableWindow & {
  Error: ErrorConstructor;
  TypeError: TypeErrorConstructor;
};

const createWorld = (options: {
  shimScript: string;
  pathname?: string;
  origin?: string;
  topLevel?: boolean;
  withHostFacade?: boolean;
  withXhr?: boolean;
  nativeXhrResponder?: (record: NativeXhrRecord) => { status: number } | undefined;
  nativeFetchResponder?: (input: unknown, init?: RequestInit) => Promise<Response> | Response;
}): ShimWorld => {
  const origin = options?.origin ?? HOST_ORIGIN;
  const pathname = options?.pathname ?? IFRAME_PATHNAME;
  const hostDocument = { querySelector: () => null } as unknown as Document;
  const hostWindow = {
    location: {
      origin,
      href: `${origin}/console/plugins`,
      pathname: '/console/plugins',
    },
    document: hostDocument,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  } as unknown as Window;

  const nativeFetchCalls: Array<{ input: unknown; init: RequestInit | undefined }> = [];
  const nativeFetch = vi.fn(async (input: unknown, init?: RequestInit) => {
    nativeFetchCalls.push({ input, init });
    if (options.nativeFetchResponder) {
      return await options.nativeFetchResponder(input, init);
    }
    return new Response('native', { status: 404, statusText: 'Not Found' });
  });

  const frame = createPluginFrame(hostWindow, {
    pathname,
    origin,
    parent: options.topLevel ? undefined : hostWindow,
  });
  if (options.topLevel) {
    // Build a self-parented top-level window with the plugin URL path.
    const selfWindow = {
      location: {
        origin,
        href: `${origin}${pathname}`,
        pathname,
      },
      document: frame.document,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      fetch: nativeFetch,
    } as unknown as ShimmableWindow;
    (selfWindow as unknown as { parent: Window }).parent = selfWindow;
    const selfFrame = frame;
    // Use the self window directly for the shim world.
    const nativeXhrCalls: ShimWorld['nativeXhrCalls'] = [];
    if (options.withXhr !== false) {
      installNativeXhr(selfWindow, nativeXhrCalls);
    }
    runShimInWindow(selfWindow, options.shimScript);
    return {
      hostWindow: selfWindow,
      childWindow: selfWindow,
      frame: selfFrame,
      nativeFetch,
      nativeFetchCalls,
      nativeXhrCalls,
    };
  }

  const childWindow = frame.contentWindow as unknown as ShimmableWindow;
  childWindow.fetch = nativeFetch as unknown as typeof fetch;

  const nativeXhrCalls: ShimWorld['nativeXhrCalls'] = [];
  if (options.withXhr !== false) {
    installNativeXhr(childWindow, nativeXhrCalls, options.nativeXhrResponder);
  }
  if (options.withHostFacade !== false) {
    Object.defineProperty(hostWindow, '__CPAMP_PLUGIN_HOST__', {
      value: {
        version: 1,
        getBridgeContext: () => null,
        request: async () => {
          throw new Error('facade.request must be replaced by real registry');
        },
        reportShimNotice: () => false,
        refreshBridge: async () => ({ status: 'unchanged', bridge: null }),
      },
      writable: true,
      configurable: true,
      enumerable: false,
    });
  }
  runShimInWindow(childWindow, options.shimScript);
  return {
    hostWindow,
    childWindow,
    frame,
    nativeFetch,
    nativeFetchCalls,
    nativeXhrCalls,
  };
};

const createCrossRealmWorld = async (options: {
  shimScript: string;
  pathname?: string;
  origin?: string;
}): Promise<ShimWorld & { childWindow: CrossRealmWindow }> => {
  const origin = options.origin ?? HOST_ORIGIN;
  const pathname = options.pathname ?? IFRAME_PATHNAME;
  const hostDocument = { querySelector: () => null } as unknown as Document;
  const hostWindow = {
    location: {
      origin,
      href: `${origin}/console/plugins`,
      pathname: '/console/plugins',
    },
    document: hostDocument,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  } as unknown as Window;

  const nativeFetchCalls: Array<{ input: unknown; init: RequestInit | undefined }> = [];
  const nativeFetch = vi.fn(async (input: unknown, init?: RequestInit) => {
    nativeFetchCalls.push({ input, init });
    return new Response('native', { status: 404, statusText: 'Not Found' });
  });

  const nativeXhrCalls: ShimWorld['nativeXhrCalls'] = [];
  const baseFrame = createPluginFrame(hostWindow, { pathname, origin, parent: hostWindow });
  const sandbox: Record<string, unknown> = {
    parent: hostWindow,
    location: baseFrame.contentWindow.location,
    document: baseFrame.document,
    addEventListener: baseFrame.contentWindow.addEventListener,
    removeEventListener: baseFrame.contentWindow.removeEventListener,
    fetch: nativeFetch,
    URL: globalThis.URL,
    URLSearchParams: globalThis.URLSearchParams,
    Headers: globalThis.Headers,
    Request: globalThis.Request,
    Response: globalThis.Response,
    FormData: globalThis.FormData,
    Blob: globalThis.Blob,
    ReadableStream: globalThis.ReadableStream,
    TextDecoder: globalThis.TextDecoder,
    AbortController: globalThis.AbortController,
    DOMException: globalThis.DOMException,
    Event: globalThis.Event,
    console,
    setTimeout: globalThis.setTimeout,
    clearTimeout: globalThis.clearTimeout,
  };
  installNativeXhr(sandbox as unknown as ShimmableWindow, nativeXhrCalls);

  // Node-only test helper: tsconfig lacks @types/node, so load node:vm dynamically for a distinct V8 realm.
  const vmSpecifier = 'node:vm';
  const { runInNewContext } = (await import(vmSpecifier)) as {
    runInNewContext: (code: string, contextObject?: Record<string, unknown>) => unknown;
  };
  const vmGlobal = runInNewContext(
    `var window = globalThis; var self = globalThis; window.Error = Error; window.TypeError = TypeError;\n${options.shimScript}\nglobalThis;`,
    sandbox
  );

  const childWindow = vmGlobal as CrossRealmWindow;
  const frame = createPluginFrame(hostWindow, {
    pathname,
    origin,
    parent: hostWindow,
    windowOverride: childWindow,
  });
  Object.defineProperty(hostWindow, '__CPAMP_PLUGIN_HOST__', {
    value: {
      version: 1,
      getBridgeContext: () => null,
      request: async () => {
        throw new Error('facade.request must be replaced by real registry');
      },
      reportShimNotice: () => false,
      refreshBridge: async () => ({ status: 'unchanged', bridge: null }),
    },
    writable: true,
    configurable: true,
    enumerable: false,
  });

  return {
    hostWindow,
    childWindow,
    frame,
    nativeFetch,
    nativeFetchCalls,
    nativeXhrCalls,
  };
};

function runShimInWindow(targetWindow: ShimmableWindow, shimScript: string) {
  const execute = new Function(
    'window',
    'document',
    'location',
    'URL',
    'Headers',
    'Request',
    'Response',
    'FormData',
    'Blob',
    'ReadableStream',
    'XMLHttpRequest',
    'Event',
    'console',
    'setTimeout',
    'clearTimeout',
    shimScript
  );
  execute.call(
    targetWindow,
    targetWindow,
    targetWindow.document,
    targetWindow.location,
    globalThis.URL,
    globalThis.Headers,
    globalThis.Request,
    globalThis.Response,
    globalThis.FormData,
    globalThis.Blob,
    globalThis.ReadableStream,
    targetWindow.XMLHttpRequest,
    globalThis.Event,
    console,
    globalThis.setTimeout,
    globalThis.clearTimeout
  );
}

interface NativeXhrRecord {
  method: string;
  url: string;
  async: boolean;
  headers: Array<[string, string]>;
  body: unknown;
  aborted: boolean;
}

function installNativeXhr(
  targetWindow: ShimmableWindow,
  calls: NativeXhrRecord[],
  responder?: (record: NativeXhrRecord) => { status: number } | undefined
) {
  type StoredListener = { fn: (evt: unknown) => void; once: boolean };
  const getListeners = (instance: Record<string, unknown>) => {
    let map = instance.__listeners as Map<string, StoredListener[]> | undefined;
    if (!map) {
      map = new Map<string, StoredListener[]>();
      instance.__listeners = map;
    }
    return map;
  };
  const emitNativeEvent = (instance: Record<string, unknown>, type: string) => {
    const map = getListeners(instance);
    const entries = (map.get(type) ?? []).slice();
    const evt = typeof Event === 'function' ? new Event(type) : { type, target: instance };
    for (const entry of entries) {
      if (entry.once) {
        const current = map.get(type);
        if (current) {
          map.set(
            type,
            current.filter((item) => item !== entry)
          );
        }
      }
      entry.fn.call(instance, evt);
    }
    const propHandler = instance[`on${type}`];
    if (typeof propHandler === 'function') {
      (propHandler as (evt: unknown) => void).call(instance, evt);
    }
  };

  const NativeXhr = function NativeXhr(
    this: Record<string, unknown>,
    method: string,
    url: string,
    asyncFlag?: boolean
  ) {
    this.__open = { method: String(method), url: String(url), async: asyncFlag !== false };
    this.__headers = [] as Array<[string, string]>;
    this.__listeners = new Map<string, StoredListener[]>();
  } as unknown as typeof XMLHttpRequest;
  Object.assign(NativeXhr.prototype as unknown as Record<string, unknown>, {
    readyState: 0,
    status: 0,
    statusText: '',
    responseType: '',
    response: '',
    responseText: '',
    responseURL: '',
    timeout: 0,
    withCredentials: false,
    open(this: Record<string, unknown>, method: string, url: string, asyncFlag?: boolean) {
      this.__open = { method: String(method), url: String(url), async: asyncFlag !== false };
    },
    setRequestHeader(this: Record<string, unknown>, name: string, value: string) {
      const list = (this.__headers as Array<[string, string]> | undefined) ?? [];
      list.push([String(name), String(value)]);
      this.__headers = list;
    },
    addEventListener(
      this: Record<string, unknown>,
      type: string,
      listener: ((evt: unknown) => void) | null,
      options?: boolean | { once?: boolean }
    ) {
      if (typeof listener !== 'function') return;
      const map = getListeners(this);
      const list = map.get(type) ?? [];
      list.push({
        fn: listener,
        once: Boolean(options && typeof options === 'object' && options.once),
      });
      map.set(type, list);
    },
    removeEventListener(
      this: Record<string, unknown>,
      type: string,
      listener: ((evt: unknown) => void) | null
    ) {
      if (typeof listener !== 'function') return;
      const map = getListeners(this);
      const list = map.get(type);
      if (!list) return;
      map.set(
        type,
        list.filter((entry) => entry.fn !== listener)
      );
    },
    send(this: Record<string, unknown>, body?: unknown) {
      const open = (this.__open as NativeXhrRecord | undefined) ?? {
        method: 'GET',
        url: '',
        async: true,
      };
      const record: NativeXhrRecord = {
        method: open.method,
        url: open.url,
        async: open.async,
        headers: ((this.__headers as Array<[string, string]> | undefined) ?? []).slice(),
        body,
        aborted: false,
      };
      calls.push(record);
      if (responder) {
        const outcome = responder(record);
        if (outcome) {
          queueMicrotask(() => {
            this.readyState = 4;
            this.status = outcome.status;
            emitNativeEvent(this, 'readystatechange');
            emitNativeEvent(this, 'load');
            emitNativeEvent(this, 'loadend');
          });
        }
      }
    },
    abort(this: Record<string, unknown>) {
      const open = (this.__open as NativeXhrRecord | undefined) ?? {
        method: 'GET',
        url: '',
        async: true,
      };
      calls.push({
        method: open.method,
        url: open.url,
        async: open.async,
        headers: ((this.__headers as Array<[string, string]> | undefined) ?? []).slice(),
        body: undefined,
        aborted: true,
      });
    },
    getResponseHeader() {
      return null;
    },
    getAllResponseHeaders() {
      return '';
    },
  });
  targetWindow.XMLHttpRequest = NativeXhr;
}



type HostFacadeShape = {
  getBridgeContext: (callerWindow: unknown) => unknown;
  request: (callerWindow: unknown, req: PluginHostBridgeRequest) => Promise<PluginHostBridgeResponse>;
  refreshBridge: (
    callerWindow: unknown,
    options?: PluginHostBridgeRefreshOptions
  ) => Promise<PluginHostBridgeRefreshResult>;
  reportShimNotice?: (callerWindow: unknown, kind: unknown) => boolean;
};

const configureHostFacade = (hostWindow: Window, facade: HostFacadeShape) => {
  Object.defineProperty(hostWindow, '__CPAMP_PLUGIN_HOST__', {
    value: {
      version: 1,
      getBridgeContext: facade.getBridgeContext,
      request: facade.request,
      refreshBridge: facade.refreshBridge,
      ...(facade.reportShimNotice ? { reportShimNotice: facade.reportShimNotice } : {}),
    },
    writable: true,
    configurable: true,
    enumerable: false,
  });
};

describe('plugin_route_shim.js', () => {
  let shimScript: string;
  let shimPath: URL;
  let registeredFrames: HTMLIFrameElement[] = [];
  let originalRefreshFn: (() => Promise<PluginCatalogRefreshOutcome>) | null = null;

  beforeEach(async () => {
    registeredFrames = [];
    memoryStorage.clear();
    vi.stubGlobal('localStorage', memoryStorage);
    __resetPluginHostBridgeRegistryForTests();
    originalRefreshFn = usePluginCatalogStore.getState().refreshCatalogCoalesced;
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

    const fsSpecifier = 'node:fs';
    // Node-only test helper: reads the embedded single-source shim from disk.
    const { readFileSync } = (await import(fsSpecifier)) as {
      readFileSync: (path: URL, encoding: 'utf8') => string;
    };
    shimPath = new URL(
      '../../../../manager-server/internal/service/proxy/assets/plugin_route_shim.js',
      import.meta.url
    );
    shimScript = readFileSync(shimPath, 'utf8');
  });

  afterEach(() => {
    vi.useRealTimers();
    for (const iframe of registeredFrames) {
      (iframe as unknown as { isConnected: boolean }).isConnected = false;
    }
    registeredFrames = [];
    if (originalRefreshFn) {
      usePluginCatalogStore.setState({ refreshCatalogCoalesced: originalRefreshFn });
    }
    __resetPluginHostBridgeRegistryForTests();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('reads the real shim from disk with no literal script-closing sequence', () => {
    expect(shimPath.pathname.endsWith('/plugin_route_shim.js')).toBe(true);
    expect(shimScript.length).toBeGreaterThan(1000);
    expect(shimScript.toLowerCase()).not.toContain('</script');
  });

  // -------------------------------------------------------------------------
  // 1. Unmodified Sub2API Balance v0.3.3 flow
  // -------------------------------------------------------------------------
  describe('unmodified Sub2API Balance v0.3.3 flow', () => {
    it('routes declared GET/POST through the real bridge while built-ins fall through to native fetch', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
        const target = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
        if (target === ROUTE_BASE_REL_PATH) {
          return jsonResponse(200, {
            providers: [{ id: 'p1', name: 'Primary', balance: 12.5 }],
            settings: { currency: 'USD', threshold: 5 },
          });
        }
        if (target === `${ROUTE_BASE_REL_PATH.replace('/state', '/refresh')}`) {
          return jsonResponse(200, { refreshed: true });
        }
        return jsonResponse(500, { code: 'unexpected_host_route', target });
      });
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const stateRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        headers: new Headers({
          Authorization: `Bearer ${FAKE_CALLER_KEY}`,
          'Content-Type': 'application/json',
        }),
        cache: 'no-store',
      });
      expect(stateRes.status).toBe(200);
      const stateBody = (await stateRes.json()) as { providers: unknown[]; settings: unknown };
      expect(stateBody.providers).toHaveLength(1);
      expect(stateBody.settings).toEqual({ currency: 'USD', threshold: 5 });

      expect(routeFetch).toHaveBeenCalledTimes(1);
      const [sentUrl, sentInit] = routeFetch.mock.calls[0]!;
      expect(sentUrl).toBe(ROUTE_BASE_REL_PATH);
      expect(sentInit).toMatchObject({
        method: 'GET',
        credentials: 'omit',
        redirect: 'error',
        cache: 'no-store',
      });
      const sentHeaders = headersRecord(sentInit?.headers);
      expect(sentHeaders['authorization']).toBe(`Bearer ${ADMIN_KEY}`);
      expect(sentHeaders['x-cpa-plugin-generation']).toBe('3');
      expect(sentHeaders['x-cpa-plugin-sha256']).toBe(ARTIFACT_SHA_LOWER);
      expect(sentHeaders['content-type']).toBe('application/json');
      expect(JSON.stringify(sentHeaders)).not.toContain(FAKE_CALLER_KEY);

      const builtinPaths = [
        '/v0/management/openai-compatibility',
        '/v0/management/claude-api-key',
        '/v0/management/auth-files',
        '/v0/management/config.yaml',
      ];
      const settled = await Promise.allSettled(
        builtinPaths.map((path) => world.childWindow.fetch(path))
      );
      for (const outcome of settled) {
        expect(outcome.status).toBe('fulfilled');
        if (outcome.status === 'fulfilled') {
          expect(outcome.value.status).toBe(404);
        }
      }
      expect(world.nativeFetchCalls.map((call) => call.input)).toEqual(builtinPaths);
      expect(routeFetch).toHaveBeenCalledTimes(1);

      routeFetch.mockImplementationOnce(async () => jsonResponse(200, { refreshed: true }));
      const refreshRes = await world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: `Bearer ${FAKE_CALLER_KEY}`,
        },
        body: JSON.stringify({ providers: ['p1'], force: true }),
      });
      expect(refreshRes.status).toBe(200);
      expect(await refreshRes.json()).toEqual({ refreshed: true });
      expect(routeFetch).toHaveBeenCalledTimes(2);
      const [refreshUrl, refreshInit] = routeFetch.mock.calls[1]!;
      expect(refreshUrl).toBe(`${ROUTE_BASE_REL_PATH.replace('/state', '/refresh')}`);
      expect(refreshInit?.method).toBe('POST');
      expect(refreshInit?.body).toBe(JSON.stringify({ providers: ['p1'], force: true }));
      const refreshHeaders = headersRecord(refreshInit?.headers);
      expect(refreshHeaders['authorization']).toBe(`Bearer ${ADMIN_KEY}`);
      expect(refreshHeaders['x-cpa-plugin-generation']).toBe('3');
      expect(world.nativeFetchCalls).toHaveLength(builtinPaths.length);
    });
  });

  // -------------------------------------------------------------------------
  // 2. One-shot 409 plugin_generation_mismatch refresh & retry
  // -------------------------------------------------------------------------
  describe('one-shot 409 plugin_generation_mismatch refresh & retry', () => {
    it('refreshes once on GET, retries with the updated generation, and never retries POST', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });
      const routeFetch: RouteFetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const target = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
        const headers = headersRecord(init?.headers);
        if (target.endsWith('/sub2api-balance/refresh')) {
          return jsonResponse(409, { code: 'plugin_generation_mismatch' });
        }
        if (headers['x-cpa-plugin-generation'] === '3') {
          return jsonResponse(409, { code: 'plugin_generation_mismatch' });
        }
        return jsonResponse(200, { providers: [], settings: {} });
      });
      vi.stubGlobal('fetch', routeFetch);
      const refreshSpy = vi.fn(async () => {
        seedStores({ plugins: [pluginEntry({ runtimeGeneration: 4 })] });
        return 'ok' as const;
      });
      usePluginCatalogStore.setState({ refreshCatalogCoalesced: refreshSpy });
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const stateRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(stateRes.status).toBe(200);
      expect(refreshSpy).toHaveBeenCalledTimes(1);
      expect(routeFetch).toHaveBeenCalledTimes(2);
      const generations = routeFetch.mock.calls.map(
        ([, init]) => headersRecord(init?.headers)['x-cpa-plugin-generation']
      );
      expect(generations).toEqual(['3', '4']);

      const postRes = await world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ force: true }),
      });
      expect(postRes.status).toBe(409);
      expect(refreshSpy).toHaveBeenCalledTimes(1);
    });

    it('does not loop when the GET retry still returns 409', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });
      const routeFetch = vi.fn(async () =>
        jsonResponse(409, { code: 'plugin_generation_mismatch' })
      );
      vi.stubGlobal('fetch', routeFetch);
      const refreshSpy = vi.fn(async () => {
        seedStores({ plugins: [pluginEntry({ runtimeGeneration: 4 })] });
        return 'ok' as const;
      });
      usePluginCatalogStore.setState({ refreshCatalogCoalesced: refreshSpy });
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(409);
      expect(refreshSpy).toHaveBeenCalledTimes(1);
      expect(routeFetch).toHaveBeenCalledTimes(2);
    });

    it.each(['throttled', 'unchanged', 'revoked'] as const)(
      'does not retry when refreshBridge returns %s',
      async (refreshStatus) => {
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });
        const routeFetch = vi.fn(async () =>
          jsonResponse(409, { code: 'plugin_generation_mismatch' })
        );
        vi.stubGlobal('fetch', routeFetch);
        const refreshBridgeMock = vi.fn(async () => ({
          status: refreshStatus,
          bridge: null,
        }));
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        // Re-install the facade after registration (registerPluginHostBridge
        // calls ensurePluginHostBridgeFacade, which would overwrite a facade
        // installed before the iframe is registered).
        const currentFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
        configureHostFacade(world.hostWindow, {
          getBridgeContext: currentFacade.getBridgeContext,
          request: currentFacade.request,
          refreshBridge: refreshBridgeMock,
        });

        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(409);
        expect(refreshBridgeMock).toHaveBeenCalledTimes(1);
        expect(routeFetch).toHaveBeenCalledTimes(1);
      }
    );

    it('recovers a staggered concurrent GET aborted with runtime_changed after a sibling refreshes to a newer generation, and never retries POST', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });

      let bGen3Started = false;
      const routeFetch: RouteFetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const target = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
        const hdrs = headersRecord(init?.headers);
        const gen = hdrs['x-cpa-plugin-generation'];

        if (target.endsWith('/sub2api-balance/refresh')) {
          return new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              reject(new DOMException('Aborted', 'AbortError'));
            });
          });
        }

        if (gen === '3') {
          if (!bGen3Started && target.includes('req=b')) {
            bGen3Started = true;
            return new Promise<Response>((_resolve, reject) => {
              init?.signal?.addEventListener('abort', () => {
                reject(new DOMException('Aborted', 'AbortError'));
              });
            });
          }
          return Promise.resolve(jsonResponse(409, { code: 'plugin_generation_mismatch' }));
        }

        return Promise.resolve(jsonResponse(200, { generation: gen, target }));
      });
      vi.stubGlobal('fetch', routeFetch);

      const listGate = deferred<PluginListResponse>();
      const listSpy = vi.spyOn(pluginsApi, 'list').mockImplementation(() => listGate.promise);
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });

      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const pendingB = world.childWindow.fetch('/v0/management/sub2api-balance/state?req=b');
      await vi.waitFor(() => {
        expect(bGen3Started).toBe(true);
      });

      const pendingA = world.childWindow.fetch('/v0/management/sub2api-balance/state?req=a');
      await vi.waitFor(() => {
        expect(listSpy).toHaveBeenCalledTimes(1);
      });

      listGate.resolve({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [pluginEntry({ runtimeGeneration: 4, artifactSha256: ARTIFACT_SHA_LOWER })],
      });

      const [resA, resB] = await Promise.all([pendingA, pendingB]);
      expect(resA.status).toBe(200);
      expect(resB.status).toBe(200);
      expect(await resA.json()).toMatchObject({ generation: '4' });
      expect(await resB.json()).toMatchObject({ generation: '4' });
      expect(listSpy).toHaveBeenCalledTimes(1);
      expect(routeFetch).toHaveBeenCalledTimes(4);
      expect(
        routeFetch.mock.calls.map(([, init]) => headersRecord(init?.headers)['x-cpa-plugin-generation'])
      ).toEqual(['3', '3', '4', '4']);

      const postCallsBefore = routeFetch.mock.calls.length;
      const pendingPost = world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ force: true }),
      });
      await vi.waitFor(() => {
        expect(routeFetch).toHaveBeenCalledTimes(postCallsBefore + 1);
      });
      seedStores({
        plugins: [pluginEntry({ runtimeGeneration: 5, artifactSha256: ARTIFACT_SHA_LOWER })],
      });
      await expect(pendingPost).rejects.toMatchObject({ code: 'runtime_changed' });
      expect(routeFetch).toHaveBeenCalledTimes(postCallsBefore + 1);
    });
  });

  // -------------------------------------------------------------------------
  // 3. Fetch edge cases
  // -------------------------------------------------------------------------
  describe('fetch edge cases', () => {
    it('handles Request/URL inputs, preserves query params, and applies init overrides', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(
        async (_input: RequestInfo | URL, _init?: RequestInit) => jsonResponse(200, { ok: true })
      );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // Request input with its own headers/signal + init override of method/headers.
      const handler = new AbortController();
      const request = new Request(
        `${HOST_ORIGIN}/v0/management/sub2api-balance/state?limit=50&tag=a&tag=b`,
        {
          method: 'GET',
          headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          signal: handler.signal,
        }
      );
      const res = await world.childWindow.fetch(request, {
        headers: new Headers({ Accept: 'text/plain' }),
      });
      expect(res.status).toBe(200);
      expect(routeFetch).toHaveBeenCalledTimes(1);
      const [url, init] = routeFetch.mock.calls[0]!;
      expect(url).toBe(`${ROUTE_BASE_REL_PATH}?limit=50&tag=a&tag=b`);
      expect(init?.method).toBe('GET');
      const headers = headersRecord(init?.headers);
      expect(headers['accept']).toBe('text/plain');
      expect(headers['authorization']).toBe(`Bearer ${ADMIN_KEY}`);
      // Request.signal is inherited when the init does not override it.
      expect(init?.signal).toBeDefined();
      expect(init?.signal?.aborted).toBe(false);

      // URL object input with a POST/path; URL-relative forms must resolve.
      const urlObj = new URL('/v0/management/sub2api-balance/state?x=1', HOST_ORIGIN);
      routeFetch.mockImplementationOnce(async () => jsonResponse(200, { two: true }));
      const res2 = await world.childWindow.fetch(urlObj);
      expect(res2.status).toBe(200);
      expect(routeFetch.mock.calls[1]?.[0]).toBe(`${ROUTE_BASE_REL_PATH}?x=1`);
    });

    it('encodes URLSearchParams, slices Uint8Array subarrays, and falls through for unsupported bodies', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(
        async (_input: RequestInfo | URL, _init?: RequestInit) => jsonResponse(200, { ok: true })
      );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // URLSearchParams body sets default content type.
      const params = new URLSearchParams();
      params.set('force', 'true');
      params.set('provider', 'p1');
      const formRes = await world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
        method: 'POST',
        body: params,
      });
      expect(formRes.status).toBe(200);
      const [, formInit] = routeFetch.mock.calls[0]!;
      expect(formInit?.body).toBe('force=true&provider=p1');
      expect(headersRecord(formInit?.headers)['content-type']).toBe(
        'application/x-www-form-urlencoded;charset=UTF-8'
      );

      // Uint8Array subarray with non-zero byteOffset/byteLength.
      const full = new TextEncoder().encode('XXXXhello worldYYYY');
      const subarray = full.subarray(4, 15);
      expect(subarray.byteOffset).toBeGreaterThan(0);
      expect(subarray.byteLength).toBe(11);
      routeFetch.mockImplementationOnce(async () => jsonResponse(200, { ok: true }));
      const u8Res = await world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
        method: 'POST',
        body: subarray,
        headers: { 'Content-Type': 'text/plain' },
      });
      expect(u8Res.status).toBe(200);
      expect(routeFetch.mock.calls[1]?.[1]?.body).toBe('hello world');

      // Unsupported bodies fall through to native fetch, never throwing.
      const formData = new FormData();
      formData.set('field', 'value');
      const blob = new Blob(['blob body'], { type: 'text/plain' });
      const invalidUtf8 = new Uint8Array([0xff, 0xfe, 0xfd]);
      const callsBefore = routeFetch.mock.calls.length;
      for (const body of [formData, blob, invalidUtf8]) {
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/refresh', {
          method: 'POST',
          body,
        });
        expect(res.status).toBe(404);
      }
      expect(routeFetch.mock.calls.length).toBe(callsBefore);
      expect(world.nativeFetchCalls).toHaveLength(3);
    });

    it('constructs valid responses for 204/304/HEAD without throwing, and stays idempotent on double execution', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({
        plugins: [
          pluginEntry({
            managementRoutes: [
              ...SUB2API_ROUTES,
              { method: 'HEAD', path: '/v0/management/sub2api-balance/state' },
            ],
          }),
        ],
      });
      const routeFetch: RouteFetchMock = vi.fn(
        async (_input: RequestInfo | URL, _init?: RequestInit) =>
          new Response(null, { status: 204, statusText: 'No Content' })
      );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const noContent = await world.childWindow.fetch('/v0/management/sub2api-balance/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ threshold: 1 }),
      });
      expect(noContent.status).toBe(204);
      expect(noContent.body).toBeNull();

      routeFetch.mockImplementationOnce(
        async () => new Response(null, { status: 304, statusText: 'Not Modified' })
      );
      const notModified = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(notModified.status).toBe(304);
      expect(notModified.body).toBeNull();

      routeFetch.mockImplementationOnce(async () => jsonResponse(200, { ignored: true }, 'OK'));
      const headRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        method: 'HEAD',
      });
      expect(headRes.status).toBe(200);
      expect(headRes.body).toBeNull();

      // Idempotence: a second script execution must not re-wrap window.fetch.
      const headersBefore = (world.childWindow as ShimmableWindow).XMLHttpRequest;
      const wrappedFetch = world.childWindow.fetch;
      runShimInWindow(world.childWindow, shimScript);
      expect(world.childWindow.fetch).toBe(wrappedFetch);
      expect((world.childWindow as ShimmableWindow).XMLHttpRequest).toBe(headersBefore);

      routeFetch.mockImplementationOnce(async () => jsonResponse(200, { after: true }, 'OK'));
      const afterDouble = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(afterDouble.status).toBe(200);
      expect(routeFetch).toHaveBeenCalledTimes(4);
    });

    it('falls through to native fetch without mangling binary non-UTF-8 Request bodies', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({
        plugins: [
          pluginEntry({
            managementRoutes: [
              ...SUB2API_ROUTES,
              { method: 'POST', path: '/v0/management/sub2api-balance/upload' },
            ],
          }),
        ],
      });
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { bridged: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const binaryBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0xff, 0xfe]);
      const request = new Request(`${HOST_ORIGIN}/v0/management/sub2api-balance/upload`, {
        method: 'POST',
        body: binaryBytes,
      });

      let observedBodyBytes: number[] = [];
      let sawUnusedBody = false;
      vi.mocked(world.nativeFetch).mockImplementationOnce(async (input, init) => {
        world.nativeFetchCalls.push({ input, init });
        const passedReq = input as Request;
        sawUnusedBody = !passedReq.bodyUsed;
        observedBodyBytes = Array.from(new Uint8Array(await passedReq.arrayBuffer()));
        return new Response('native', { status: 404, statusText: 'Not Found' });
      });

      const res = await world.childWindow.fetch(request);
      expect(res.status).toBe(404);
      expect(routeFetch).not.toHaveBeenCalled();
      expect(world.nativeFetchCalls).toHaveLength(1);
      expect(sawUnusedBody).toBe(true);
      expect(observedBodyBytes).toEqual(Array.from(binaryBytes));
    });

    it('combines duplicate allowlisted headers with ", ", skips empty header values, strips privileged headers, and resolves relative URLs against document.baseURI', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // Same-origin <base href> resolves relative fetch path
      (world.frame.document as unknown as { baseURI?: string }).baseURI =
        `${HOST_ORIGIN}/v0/management/`;
      const fetchRes = await world.childWindow.fetch('sub2api-balance/state', {
        headers: [
          ['Accept', 'application/json'],
          ['Accept', 'text/plain'],
          ['If-Match', ''],
          ['If-None-Match', '   '],
          ['Cookie', 'session=leak'],
          ['X-CPA-Plugin-Generation', '999'],
          ['X-CPAMP-Internal', 'secret'],
        ],
      });
      expect(fetchRes.status).toBe(200);
      expect(routeFetch).toHaveBeenCalledTimes(1);
      const [fetchUrl, fetchInit] = routeFetch.mock.calls[0]!;
      expect(fetchUrl).toBe(ROUTE_BASE_REL_PATH);
      const fetchHeaders = headersRecord(fetchInit?.headers);
      expect(fetchHeaders['accept']).toBe('application/json, text/plain');
      expect(fetchHeaders['if-match']).toBeUndefined();
      expect(fetchHeaders['if-none-match']).toBeUndefined();
      expect(fetchHeaders['cookie']).toBeUndefined();
      expect(fetchHeaders['x-cpamp-internal']).toBeUndefined();
      expect(fetchHeaders['x-cpa-plugin-generation']).toBe('3');

      // Empty allowlisted header alone does not trigger invalid_header_value
      const emptyHeaderRes = await world.childWindow.fetch('sub2api-balance/state', {
        headers: { Accept: '   ' },
      });
      expect(emptyHeaderRes.status).toBe(200);
      expect(routeFetch).toHaveBeenCalledTimes(2);

      // Cross-origin <base href> fails closed to native fetch
      (world.frame.document as unknown as { baseURI?: string }).baseURI =
        'https://other.example/v0/management/';
      const crossOriginRes = await world.childWindow.fetch('sub2api-balance/state');
      expect(crossOriginRes.status).toBe(404);
      expect(routeFetch).toHaveBeenCalledTimes(2);
      expect(world.nativeFetchCalls).toHaveLength(1);
    });

    it('rejects aborted fetch with AbortError or custom signal.reason while host.request is in flight', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(
        () => deferred<Response>().promise
      );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const acDefault = new AbortController();
      const defaultPending = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        signal: acDefault.signal,
      });
      await Promise.resolve();
      acDefault.abort();
      await expect(defaultPending).rejects.toMatchObject({ name: 'AbortError' });

      const customReason = new Error('user-cancelled');
      const acCustom = new AbortController();
      const customPending = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        signal: acCustom.signal,
      });
      await Promise.resolve();
      acCustom.abort(customReason);
      await expect(customPending).rejects.toBe(customReason);
    });

    it('coalesces two concurrent 409 plugin_generation_mismatch GETs onto one catalog refresh and retries both to 200', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });
      const routeFetch: RouteFetchMock = vi.fn(async (_input, init) => {
        const hdrs = headersRecord(init?.headers);
        if (hdrs['x-cpa-plugin-generation'] === '3') {
          return jsonResponse(409, { code: 'plugin_generation_mismatch' });
        }
        return jsonResponse(200, { generation: hdrs['x-cpa-plugin-generation'] });
      });
      vi.stubGlobal('fetch', routeFetch);
      const listGate = deferred<PluginListResponse>();
      const listSpy = vi.spyOn(pluginsApi, 'list').mockImplementation(() => listGate.promise);
      vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValue({ status: 'absent' });
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const p1 = world.childWindow.fetch('/v0/management/sub2api-balance/state');
      const p2 = world.childWindow.fetch('/v0/management/sub2api-balance/state');
      await vi.waitFor(() => {
        expect(routeFetch).toHaveBeenCalledTimes(2);
        expect(listSpy).toHaveBeenCalledTimes(1);
      });

      listGate.resolve({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [pluginEntry({ runtimeGeneration: 4, artifactSha256: ARTIFACT_SHA_LOWER })],
      });

      const [r1, r2] = await Promise.all([p1, p2]);
      expect(r1.status).toBe(200);
      expect(r2.status).toBe(200);
      expect(await r1.json()).toEqual({ generation: '4' });
      expect(await r2.json()).toEqual({ generation: '4' });
      expect(listSpy).toHaveBeenCalledTimes(1);
      expect(routeFetch).toHaveBeenCalledTimes(4);
    });

    it('surfaces 409 without retrying when host.refreshBridge is missing or throws', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);
      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const ctx = realFacade.getBridgeContext(world.frame.contentWindow);

      const routeFetch: RouteFetchMock = vi.fn(async () =>
        jsonResponse(409, { code: 'plugin_generation_mismatch' })
      );
      vi.stubGlobal('fetch', routeFetch);

      // Missing refreshBridge on host facade
      Object.defineProperty(world.hostWindow, '__CPAMP_PLUGIN_HOST__', {
        value: {
          version: 1,
          getBridgeContext: () => ctx,
          request: realFacade.request,
        },
        writable: true,
        configurable: true,
        enumerable: false,
      });
      const noRefreshRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(noRefreshRes.status).toBe(409);
      expect(routeFetch).toHaveBeenCalledTimes(1);

      // Throwing refreshBridge on host facade
      configureHostFacade(world.hostWindow, {
        getBridgeContext: () => ctx,
        request: realFacade.request,
        refreshBridge: async () => {
          throw new Error('refreshBridge failed');
        },
      });
      const throwRefreshRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(throwRefreshRes.status).toBe(409);
      expect(routeFetch).toHaveBeenCalledTimes(2);
    });

    it('waits during startup loading until bridge registers and preserves abort reason if aborted during wait', async () => {
      vi.useFakeTimers();
      try {
        // Case 1: bridge registers while document.readyState === "loading"
        {
          const world = createWorld({ shimScript });
          vi.stubGlobal('window', world.hostWindow);
          vi.stubGlobal('document', world.hostWindow.document);
          seedStores();
          (world.frame.document as unknown as { readyState: string }).readyState = 'loading';
          const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ready: true }));
          vi.stubGlobal('fetch', routeFetch);

          const pending = world.childWindow.fetch('/v0/management/sub2api-balance/state');
          await vi.advanceTimersByTimeAsync(15);
          const epoch = registerPluginHostBridge(world.frame.iframe, {
            pluginId: PLUGIN_ID,
            apiBase: API_BASE,
          });
          if (epoch !== null) {
            registeredFrames.push(world.frame.iframe);
          }
          await vi.advanceTimersByTimeAsync(20);

          const res = await pending;
          expect(res.status).toBe(200);
          expect(await res.json()).toEqual({ ready: true });
          expect(routeFetch).toHaveBeenCalledTimes(1);
          expect(world.nativeFetchCalls).toHaveLength(0);
        }

        // Case 2: signal aborts during startup wait loop with custom signal.reason
        {
          __resetPluginHostBridgeRegistryForTests();
          const world = createWorld({ shimScript });
          vi.stubGlobal('window', world.hostWindow);
          vi.stubGlobal('document', world.hostWindow.document);
          seedStores();
          (world.frame.document as unknown as { readyState: string }).readyState = 'loading';
          const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { unused: true }));
          vi.stubGlobal('fetch', routeFetch);

          const ac = new AbortController();
          const reason = new Error('aborted-during-startup');
          const pending = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
            signal: ac.signal,
          });
          ac.abort(reason);

          await expect(pending).rejects.toBe(reason);
          expect(routeFetch).not.toHaveBeenCalled();
          expect(world.nativeFetchCalls).toHaveLength(0);
        }
      } finally {
        vi.useRealTimers();
      }
    });

    it('rejects binary image/png and invalid UTF-8 responses via shim with child-realm Errors instead of returning corrupted 200 OK', async () => {
      const world = await createCrossRealmWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(new Uint8Array([0x89, 0x50, 0x4e, 0x47]), {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'image/png' },
          })
        )
        .mockResolvedValueOnce(
          new Response(new Uint8Array([0xff, 0xfe, 0xfd]), {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
          })
        );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      let binaryErr: unknown;
      try {
        await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      } catch (err) {
        binaryErr = err;
      }
      expect(binaryErr).toBeInstanceOf(world.childWindow.Error);
      expect(binaryErr).toMatchObject({ code: 'unsupported_response_content_type' });

      let encodingErr: unknown;
      try {
        await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      } catch (err) {
        encodingErr = err;
      }
      expect(encodingErr).toBeInstanceOf(world.childWindow.Error);
      expect(encodingErr).toMatchObject({ code: 'invalid_response_encoding' });
    });

    it('wraps cross-realm PluginHostBridgeError rejections into child-realm TypeError or Error with code preserved', async () => {
      const world = await createCrossRealmWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const requestMock = vi
        .fn()
        .mockRejectedValueOnce(new PluginHostBridgeError('request_failed', 'Network unreachable'))
        .mockRejectedValueOnce(new PluginHostBridgeError('redirect_blocked', 'Redirects blocked'))
        .mockRejectedValueOnce(new PluginHostBridgeError('response_too_large', 'Body exceeded 4 MiB'));
      configureHostFacade(world.hostWindow, {
        getBridgeContext: realFacade.getBridgeContext,
        request: requestMock,
        refreshBridge: realFacade.refreshBridge,
      });

      let failedErr: unknown;
      try {
        await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      } catch (err) {
        failedErr = err;
      }
      expect(failedErr).toBeInstanceOf(world.childWindow.TypeError);
      expect(failedErr).not.toBeInstanceOf(globalThis.Error);
      expect(failedErr).toMatchObject({ code: 'request_failed', message: 'Network unreachable' });

      let redirectErr: unknown;
      try {
        await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      } catch (err) {
        redirectErr = err;
      }
      expect(redirectErr).toBeInstanceOf(world.childWindow.TypeError);
      expect(redirectErr).not.toBeInstanceOf(globalThis.Error);
      expect(redirectErr).toMatchObject({ code: 'redirect_blocked', message: 'Redirects blocked' });

      let tooLargeErr: unknown;
      try {
        await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      } catch (err) {
        tooLargeErr = err;
      }
      expect(tooLargeErr).toBeInstanceOf(world.childWindow.Error);
      expect(tooLargeErr).not.toBeInstanceOf(world.childWindow.TypeError);
      expect(tooLargeErr).not.toBeInstanceOf(globalThis.Error);
      expect(tooLargeErr).toMatchObject({
        code: 'response_too_large',
        message: 'Body exceeded 4 MiB',
      });
    });

    it('rejects fetch immediately with AbortError or custom signal.reason when aborted while host.refreshBridge() is pending', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const refreshGate1 = deferred<PluginHostBridgeRefreshResult>();
      const refreshGate2 = deferred<PluginHostBridgeRefreshResult>();
      const refreshGate3 = deferred<PluginHostBridgeRefreshResult>();
      const refreshMock = vi
        .fn()
        .mockReturnValueOnce(refreshGate1.promise)
        .mockReturnValueOnce(refreshGate2.promise)
        .mockReturnValueOnce(refreshGate3.promise);
      const requestMock = vi.fn(async () => ({
        ok: false,
        status: 409,
        statusText: 'Conflict',
        etag: null,
        contentType: 'application/json',
        headers: {},
        body: JSON.stringify({ code: 'plugin_generation_mismatch' }),
        errorCode: 'plugin_generation_mismatch',
      }));
      configureHostFacade(world.hostWindow, {
        getBridgeContext: realFacade.getBridgeContext,
        request: requestMock,
        refreshBridge: refreshMock,
      });

      const ac1 = new AbortController();
      const p1 = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        signal: ac1.signal,
      });
      await vi.waitFor(() => {
        expect(refreshMock).toHaveBeenCalledTimes(1);
      });
      ac1.abort();
      await expect(p1).rejects.toMatchObject({ name: 'AbortError' });

      const ac2 = new AbortController();
      const customReason = new Error('refresh-cancelled-by-caller');
      const p2 = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        signal: ac2.signal,
      });
      await vi.waitFor(() => {
        expect(refreshMock).toHaveBeenCalledTimes(2);
      });
      ac2.abort(customReason);
      await expect(p2).rejects.toBe(customReason);

      const removeListenerSpy = vi.fn();
      const addListenerSpy = vi.fn();
      const customSignal = {
        aborted: false,
        addEventListener: addListenerSpy,
        removeEventListener: removeListenerSpy,
      } as unknown as AbortSignal;
      const p3 = world.childWindow.fetch('/v0/management/sub2api-balance/state', {
        signal: customSignal,
      });
      await vi.waitFor(() => {
        expect(refreshMock).toHaveBeenCalledTimes(3);
      });
      refreshGate3.resolve({
        status: 'unchanged',
        bridge: null,
      });
      const res3 = await p3;
      expect(res3.status).toBe(409);
      expect(removeListenerSpy).toHaveBeenCalledWith('abort', expect.any(Function));
    });

    it('exposes Response.url on bridged fetch() responses', async () => {
      const origin = 'https://cpamp.example';
      const apiBase = `${origin}/ctrl/api/v2/cpamp`;
      const world = createWorld({ shimScript, origin });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ apiBase });
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(200);
      expect(res.url).toBe('https://cpamp.example/v0/management/sub2api-balance/state');
    });
  });

  // -------------------------------------------------------------------------
  // 4. XMLHttpRequest compatibility
  // -------------------------------------------------------------------------
  describe('XMLHttpRequest compatibility', () => {
    const waitUntil = async (predicate: () => boolean) => {
      for (let i = 0; i < 200; i += 1) {
        if (predicate()) return;
        await Promise.resolve();
        await new Promise((resolve) => globalThis.setTimeout(resolve, 1));
      }
      throw new Error('condition not met');
    };

    it('routes async GET/POST through the bridge, exposes headers/events, and parses json', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async (input: RequestInfo | URL) => {
        const target = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
        if (target.endsWith('/sub2api-balance/refresh')) {
          return new Response(JSON.stringify({ refreshed: true }), {
            status: 200,
            statusText: 'OK',
            headers: {
              'Content-Type': 'application/json',
              'ETag': '"etag-x"',
              'Cache-Control': 'no-store',
            },
          });
        }
        return new Response('not-json', {
          status: 200,
          statusText: 'OK',
          headers: { 'Content-Type': 'text/plain', 'X-CPA-Version': '8.1.30' },
        });
      });
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const xhrJson = newXhr(world.childWindow as ShimmableWindow);
      const eventsJson: string[] = [];
      xhrJson.onreadystatechange = () => eventsJson.push(`rs:${xhrJson.readyState}`);
      xhrJson.onload = () => eventsJson.push('load');
      xhrJson.onloadend = () => eventsJson.push('loadend');
      xhrJson.open('GET', '/v0/management/sub2api-balance/state?limit=1');
      xhrJson.responseType = 'json';
      xhrJson.setRequestHeader('Content-Type', 'application/json');
      xhrJson.send();
      await waitUntil(() => eventsJson.includes('loadend'));

      expect(xhrJson.readyState).toBe(4);
      expect(xhrJson.status).toBe(200);
      expect(xhrJson.statusText).toBe('OK');
      expect(xhrJson.responseText).toBe('not-json');
      expect(xhrJson.response).toBeNull();
      expect(xhrJson.getResponseHeader('Content-Type')).toBe('text/plain');
      expect(xhrJson.getResponseHeader('X-CPA-Version')).toBe('8.1.30');
      expect(xhrJson.getResponseHeader('Content-Type')).toBe('text/plain');
      expect(xhrJson.getAllResponseHeaders()).toContain('content-type: text/plain\r\n');
      expect(eventsJson).toEqual(['rs:2', 'rs:3', 'rs:4', 'load', 'loadend']);
      expect(routeFetch).toHaveBeenCalledTimes(1);
      expect(routeFetch.mock.calls[0]?.[0]).toBe(
        `${ROUTE_BASE_REL_PATH}?limit=1`
      );
      expect(headersRecord(routeFetch.mock.calls[0]?.[1]?.headers)['authorization']).toBe(
        `Bearer ${ADMIN_KEY}`
      );

      const xhrPost = newXhr(world.childWindow as ShimmableWindow);
      const eventsPost: string[] = [];
      xhrPost.onreadystatechange = () => eventsPost.push(`rs:${xhrPost.readyState}`);
      xhrPost.onload = () => eventsPost.push('load');
      xhrPost.onloadend = () => eventsPost.push('loadend');
      xhrPost.open('POST', '/v0/management/sub2api-balance/refresh');
      xhrPost.setRequestHeader('Content-Type', 'application/json');
      xhrPost.send(JSON.stringify({ force: true }));
      await waitUntil(() => eventsPost.includes('loadend'));

      expect(xhrPost.readyState).toBe(4);
      expect(xhrPost.status).toBe(200);
      expect(xhrPost.responseType).toBe('');
      expect(xhrPost.responseText).toBe(JSON.stringify({ refreshed: true }));
      expect(routeFetch).toHaveBeenCalledTimes(2);
      expect(routeFetch.mock.calls[1]?.[1]?.body).toBe(JSON.stringify({ force: true }));
      expect(world.nativeXhrCalls).toHaveLength(0);
    });

    it('parses responseType=json for successful responses', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch = vi.fn(async () => jsonResponse(200, { value: 5 }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const xhr = newXhr(world.childWindow as ShimmableWindow);
      let loaded = false;
      xhr.onload = () => {
        loaded = true;
      };
      xhr.open('GET', '/v0/management/sub2api-balance/state');
      xhr.responseType = 'json';
      xhr.send();
      await waitUntil(() => loaded);
      expect(xhr.readyState).toBe(4);
      expect(xhr.status).toBe(200);
      expect(xhr.response).toEqual({ value: 5 });
    });

    it('aborts in-flight bridge requests and dispatches abort + loadend', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      let resolveFetch!: (response: Response) => void;
      const routeFetch: RouteFetchMock = vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            resolveFetch = resolve;
          })
      );
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const xhr = newXhr(world.childWindow as ShimmableWindow);
      const events: string[] = [];
      xhr.onreadystatechange = () => events.push(`rs:${xhr.readyState}`);
      xhr.onabort = () => events.push('abort');
      xhr.onloadend = () => events.push('loadend');
      xhr.open('GET', '/v0/management/sub2api-balance/state');
      xhr.send();
      await waitUntil(() => routeFetch.mock.calls.length === 1);
      expect(xhr.readyState).toBe(1);
      xhr.abort();
      expect(events).toContain('abort');
      expect(events).toContain('loadend');
      expect(xhr.status).toBe(0);
      expect(xhr.readyState).toBe(0);
      resolveFetch(jsonResponse(200, { late: true }));
      await Promise.resolve();
      expect(events).toEqual(['rs:4', 'abort', 'loadend']);
    });

    it('passes synchronous XHR and responseType=blob through to native XHR', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotIntercept: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const sync = newXhr(world.childWindow as ShimmableWindow);
      sync.open('GET', '/v0/management/sub2api-balance/state', false);
      sync.send();
      expect(world.nativeXhrCalls).toHaveLength(1);
      expect(routeFetch).toHaveBeenCalledTimes(0);

      const blob = newXhr(world.childWindow as ShimmableWindow);
      blob.open('GET', '/v0/management/sub2api-balance/state');
      blob.responseType = 'blob';
      blob.send();
      expect(world.nativeXhrCalls).toHaveLength(2);
      expect(routeFetch).toHaveBeenCalledTimes(0);
    });

    it('suppresses stale events after re-entrant xhr.open() inside onreadystatechange and abort', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // Re-entrant xhr.open() inside onreadystatechange at readyState === 2
      const xhr = newXhr(world.childWindow as ShimmableWindow);
      const events: string[] = [];
      xhr.onreadystatechange = () => {
        events.push(`rs:${xhr.readyState}`);
        if (xhr.readyState === 2) {
          xhr.open('GET', '/other/unbridged');
        }
      };
      xhr.onload = () => events.push('load');
      xhr.onloadend = () => events.push('loadend');
      xhr.onabort = () => events.push('abort');
      xhr.onerror = () => events.push('error');

      xhr.open('GET', '/v0/management/sub2api-balance/state');
      xhr.send();
      await waitUntil(() => events.includes('rs:2'));

      // Run a second independent bridged request to flush any queued completion callbacks
      const probeXhr = newXhr(world.childWindow as ShimmableWindow);
      let probeDone = false;
      probeXhr.onloadend = () => {
        probeDone = true;
      };
      probeXhr.open('GET', '/v0/management/sub2api-balance/state');
      probeXhr.send();
      await waitUntil(() => probeDone);
      expect(events).toEqual(['rs:2']);
      expect(xhr.readyState).toBe(0);

      // Re-entrant xhr.open() inside abort's readystatechange suppresses abort & loadend
      const pendingGate = deferred<Response>();
      routeFetch.mockImplementationOnce(() => pendingGate.promise);
      const xhr2 = newXhr(world.childWindow as ShimmableWindow);
      const abortEvents: string[] = [];
      xhr2.onreadystatechange = () => {
        abortEvents.push(`rs:${xhr2.readyState}`);
        if (xhr2.readyState === 4) {
          xhr2.open('GET', '/other/reopened');
        }
      };
      xhr2.onabort = () => abortEvents.push('abort');
      xhr2.onloadend = () => abortEvents.push('loadend');
      xhr2.open('GET', '/v0/management/sub2api-balance/state');
      xhr2.send();
      await waitUntil(() => routeFetch.mock.calls.length === 3);
      xhr2.abort();
      pendingGate.resolve(jsonResponse(200, { late: true }));
      for (let i = 0; i < 6; i += 1) {
        await Promise.resolve();
      }
      expect(abortEvents).toEqual(['rs:4']);
    });

    it('combines repeated setRequestHeader values, dispatches error events, and guards double send()', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // 1. Repeated setRequestHeader + empty header + stripped Cookie/X-CPA-Plugin-* + double send() guard
      const firstGate = deferred<Response>();
      routeFetch.mockImplementationOnce(() => firstGate.promise);
      const xhr = newXhr(world.childWindow as ShimmableWindow);
      let loaded = false;
      xhr.onloadend = () => {
        loaded = true;
      };
      xhr.open('GET', '/v0/management/sub2api-balance/state');
      xhr.setRequestHeader('Accept', 'application/json');
      xhr.setRequestHeader('Accept', 'text/plain');
      xhr.setRequestHeader('If-Match', '   ');
      xhr.setRequestHeader('Cookie', 'sid=forbidden');
      xhr.setRequestHeader('X-CPA-Plugin-Generation', '999');
      xhr.setRequestHeader('X-CPAMP-Internal', 'forbidden');
      xhr.send();

      // Double send() while in-flight must throw InvalidStateError
      expect(() => xhr.send()).toThrowError(
        expect.objectContaining({ name: 'InvalidStateError' })
      );

      await waitUntil(() => routeFetch.mock.calls.length === 1);
      const hdrs = headersRecord(routeFetch.mock.calls[0]?.[1]?.headers);
      expect(hdrs['accept']).toBe('application/json, text/plain');
      expect(hdrs['if-match']).toBeUndefined();
      expect(hdrs['cookie']).toBeUndefined();
      expect(hdrs['x-cpamp-internal']).toBeUndefined();
      expect(hdrs['x-cpa-plugin-generation']).toBe('3');

      firstGate.resolve(jsonResponse(200, { done: true }));
      await waitUntil(() => loaded);
      // Double send() after completion without open() also throws InvalidStateError
      expect(() => xhr.send()).toThrowError(
        expect.objectContaining({ name: 'InvalidStateError' })
      );

      // 2. XHR network error dispatches error + loadend
      routeFetch.mockRejectedValueOnce(new Error('network down'));
      const xhrError = newXhr(world.childWindow as ShimmableWindow);
      const errorEvents: string[] = [];
      xhrError.onreadystatechange = () => errorEvents.push(`rs:${xhrError.readyState}`);
      xhrError.onerror = () => errorEvents.push('error');
      xhrError.onloadend = () => errorEvents.push('loadend');
      xhrError.open('GET', '/v0/management/sub2api-balance/state');
      xhrError.send();
      await waitUntil(() => errorEvents.includes('loadend'));
      expect(errorEvents).toEqual(['rs:4', 'error', 'loadend']);
      expect(xhrError.status).toBe(0);
    });

    it('dispatches XHR timeout + loadend and forwards clamped timeoutMs to host.request', async () => {
      vi.useFakeTimers();
      try {
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch: RouteFetchMock = vi.fn(
          () => deferred<Response>().promise
        );
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
        const requestSpy = vi.fn(realFacade.request);
        configureHostFacade(world.hostWindow, {
          getBridgeContext: realFacade.getBridgeContext,
          request: requestSpy,
          refreshBridge: realFacade.refreshBridge,
        });

        const xhrTimeout = newXhr(world.childWindow as ShimmableWindow);
        const timeoutEvents: string[] = [];
        xhrTimeout.onreadystatechange = () => timeoutEvents.push(`rs:${xhrTimeout.readyState}`);
        xhrTimeout.ontimeout = () => timeoutEvents.push('timeout');
        xhrTimeout.onloadend = () => timeoutEvents.push('loadend');
        xhrTimeout.timeout = 20;
        xhrTimeout.open('GET', '/v0/management/sub2api-balance/state');
        xhrTimeout.send();
        await vi.advanceTimersByTimeAsync(25);
        expect(timeoutEvents).toEqual(['rs:4', 'timeout', 'loadend']);
        expect(requestSpy.mock.calls[0]?.[1]?.timeoutMs).toBe(1000);
      } finally {
        vi.useRealTimers();
      }
    });

    it('dispatches error + loadend when xhr.timeout === 0 encounters request_timeout, and timeout + loadend when xhr.timeout > 0', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const requestMock = vi
        .fn()
        .mockRejectedValue(
          new PluginHostBridgeError('request_timeout', 'Plugin bridge request timed out')
        );
      configureHostFacade(world.hostWindow, {
        getBridgeContext: realFacade.getBridgeContext,
        request: requestMock,
        refreshBridge: realFacade.refreshBridge,
      });

      const xhrZero = newXhr(world.childWindow as ShimmableWindow);
      const zeroEvents: string[] = [];
      xhrZero.onreadystatechange = () => zeroEvents.push(`rs:${xhrZero.readyState}`);
      xhrZero.ontimeout = () => zeroEvents.push('timeout');
      xhrZero.onerror = () => zeroEvents.push('error');
      xhrZero.onloadend = () => zeroEvents.push('loadend');
      xhrZero.open('GET', '/v0/management/sub2api-balance/state');
      xhrZero.send();
      await waitUntil(() => zeroEvents.includes('loadend'));
      expect(zeroEvents).toEqual(['rs:4', 'error', 'loadend']);

      const xhrNonZero = newXhr(world.childWindow as ShimmableWindow);
      const nonZeroEvents: string[] = [];
      xhrNonZero.onreadystatechange = () => nonZeroEvents.push(`rs:${xhrNonZero.readyState}`);
      xhrNonZero.ontimeout = () => nonZeroEvents.push('timeout');
      xhrNonZero.onerror = () => nonZeroEvents.push('error');
      xhrNonZero.onloadend = () => nonZeroEvents.push('loadend');
      xhrNonZero.timeout = 1500;
      xhrNonZero.open('GET', '/v0/management/sub2api-balance/state');
      xhrNonZero.send();
      await waitUntil(() => nonZeroEvents.includes('loadend'));
      expect(nonZeroEvents).toEqual(['rs:4', 'timeout', 'loadend']);
      expect(requestMock.mock.calls[1]?.[1]?.timeoutMs).toBe(1500);
    });
  });

  // -------------------------------------------------------------------------
  // 5. Mode, lifecycle & revocation boundaries
  // -------------------------------------------------------------------------
  describe('mode, lifecycle & revocation boundaries', () => {

    it('does not intercept in panel-lite mode', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ sessionMode: 'external_panel', apiBase: HOST_ORIGIN });
      const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: HOST_ORIGIN,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);
      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const ctx = realFacade.getBridgeContext(world.frame.contentWindow);
      expect(ctx?.mode).toBe('panel-lite');
      // Panel-lite can still advertise a pluginRouteBase on CPA v8.1.29+, but
      // the early-boot shim is explicitly L1 full-web only.
      expect(ctx?.pluginRouteBase).not.toBeNull();
      // Spy on the real facade transport so we can also assert that the shim
      // never invokes the host bridge for a panel-lite page.
      const requestSpy = vi.fn(realFacade.request);
      configureHostFacade(world.hostWindow, {
        getBridgeContext: () => ctx,
        request: requestSpy,
        refreshBridge: realFacade.refreshBridge,
      });
      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(404);
      expect(requestSpy).not.toHaveBeenCalled();
      expect(routeFetch).not.toHaveBeenCalled();
      expect(world.nativeFetchCalls).toHaveLength(1);
    });

    it('does not intercept when window.parent === window (top-level document)', async () => {
      const world = createWorld({ shimScript, topLevel: true });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
      vi.stubGlobal('fetch', routeFetch);
      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(404);
      expect(routeFetch).not.toHaveBeenCalled();
      expect(world.nativeFetchCalls).toHaveLength(1);
    });

    it('does not intercept when pluginRouteBase is null (missing runtimeGeneration)', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({
        plugins: [pluginEntry({ runtimeGeneration: undefined as unknown as number })],
      });
      const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
      vi.stubGlobal('fetch', routeFetch);
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);
      const realFacade = world.hostWindow.__CPAMP_PLUGIN_HOST__!;
      const ctx = realFacade.getBridgeContext(world.frame.contentWindow);
      expect(ctx?.pluginRouteBase).toBeNull();
      expect(ctx?.runtimeGeneration).toBeNull();
      // Provide a context whose pluginRouteBase is explicitly null while the
      // plugin is otherwise a full-web bridge.
      const nullRouteFacade = {
        ...ctx,
        mode: 'full-web' as const,
        pluginRouteBase: null,
        runtimeGeneration: null,
        headers: {},
        capabilities: ['config', 'host-request'] as const,
      };
      const requestSpy = vi.fn(realFacade.request);
      configureHostFacade(world.hostWindow, {
        getBridgeContext: () => nullRouteFacade,
        request: requestSpy,
        refreshBridge: realFacade.refreshBridge,
      });

      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(requestSpy).not.toHaveBeenCalled();
      expect(res.status).toBe(404);
      expect(routeFetch).not.toHaveBeenCalled();
      expect(world.nativeFetchCalls).toHaveLength(1);
    });

    it('falls through or fails closed after logout, disable, fuse, revocation, and pathname drift', async () => {
      // 1. Logout
      {
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        useAuthStore.setState({ connectionStatus: 'disconnected', isAuthenticated: false });
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(404);
        expect(routeFetch).not.toHaveBeenCalled();
        expect(world.nativeFetchCalls).toHaveLength(1);
      }

      // 2. Plugin disabled
      {
        __resetPluginHostBridgeRegistryForTests();
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        seedStores({ plugins: [pluginEntry({ effectiveEnabled: false })] });
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(404);
        expect(routeFetch).not.toHaveBeenCalled();
        expect(world.nativeFetchCalls).toHaveLength(1);
      }

      // 3. Plugin fused
      {
        __resetPluginHostBridgeRegistryForTests();
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        seedStores({ plugins: [pluginEntry({ fused: true })] });
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(404);
        expect(routeFetch).not.toHaveBeenCalled();
        expect(world.nativeFetchCalls).toHaveLength(1);
      }

      // 4. Catalog revoked
      {
        __resetPluginHostBridgeRegistryForTests();
        const world = createWorld({ shimScript });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        seedStores({ status: 'revoked' });
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(404);
        expect(routeFetch).not.toHaveBeenCalled();
        expect(world.nativeFetchCalls).toHaveLength(1);
      }

      // 5. Document pathname drift
      {
        __resetPluginHostBridgeRegistryForTests();
        const world = createWorld({ shimScript, pathname: IFRAME_PATHNAME });
        vi.stubGlobal('window', world.hostWindow);
        vi.stubGlobal('document', world.hostWindow.document);
        seedStores();
        const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
        vi.stubGlobal('fetch', routeFetch);
        const epoch = registerPluginHostBridge(world.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
        });
        expect(epoch).not.toBeNull();
        registeredFrames.push(world.frame.iframe);
        world.frame.setPathname(`/v0/resource/plugins/other-plugin/index.html`);
        const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
        expect(res.status).toBe(404);
        expect(routeFetch).not.toHaveBeenCalled();
        expect(world.nativeFetchCalls).toHaveLength(1);
      }
    });

    it('rejects fail-closed when the real bridge is absent or unregistered', async () => {
      // Case A: no host facade exists at all (e.g. plugin document opened outside
      // the Console) -> shim must fall through to native fetch.
      const world = createWorld({ shimScript, withHostFacade: false });
      seedStores();
      const routeFetch = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
      vi.stubGlobal('fetch', routeFetch);
      expect(world.hostWindow.__CPAMP_PLUGIN_HOST__).toBeUndefined();
      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(404);
      expect(routeFetch).not.toHaveBeenCalled();
      expect(world.nativeFetchCalls).toHaveLength(1);

      // Case B: a real host facade exists but the iframe was never registered ->
      // bridge context is null, so the shim falls through.
      __resetPluginHostBridgeRegistryForTests();
      const unregistered = createWorld({ shimScript });
      vi.stubGlobal('window', unregistered.hostWindow);
      vi.stubGlobal('document', unregistered.hostWindow.document);
      seedStores();
      const routeFetch2 = vi.fn(async () => jsonResponse(200, { shouldNotBeUsed: true }));
      vi.stubGlobal('fetch', routeFetch2);
      const facade = (await import('./pluginHostBridgeRegistry')).ensurePluginHostBridgeFacade();
      expect(facade).not.toBeNull();
      expect(
        facade?.getBridgeContext(unregistered.frame.contentWindow)
      ).toBeNull();
      const res2 = await unregistered.childWindow.fetch(
        '/v0/management/sub2api-balance/state'
      );
      expect(res2.status).toBe(404);
      expect(routeFetch2).not.toHaveBeenCalled();
      expect(unregistered.nativeFetchCalls).toHaveLength(1);
    });

    it('honors a revoked refresh response by not retrying and surfacing the 409', async () => {
      const world = createWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores({ plugins: [pluginEntry({ runtimeGeneration: 3 })] });
      const routeFetch = vi.fn(async () =>
        jsonResponse(409, { code: 'plugin_generation_mismatch' })
      );
      vi.stubGlobal('fetch', routeFetch);
      const refreshSpy = vi.fn(async () => 'revoked' as const);
      usePluginCatalogStore.setState({ refreshCatalogCoalesced: refreshSpy });
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const res = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(res.status).toBe(409);
      expect(refreshSpy).toHaveBeenCalledTimes(1);
      expect(routeFetch).toHaveBeenCalledTimes(1);
    });
  });

  // -------------------------------------------------------------------------
  // 6. On-demand restricted request notices
  // -------------------------------------------------------------------------
  describe('on-demand restricted request notices', () => {
    it('reports undeclared_management_route on 404 for undeclared /v0/management/* and /v8/management/* fetch requests, and stays quiet for 200 / declared / non-management / panel-lite', async () => {
      const world = createWorld({
        shimScript,
        nativeFetchResponder: (input) => {
          const url = String(input);
          if (url.includes('status=200')) {
            return new Response(JSON.stringify({ ok: true }), { status: 200 });
          }
          return new Response('not found', { status: 404, statusText: 'Not Found' });
        },
      });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi.fn(async () => jsonResponse(200, { ok: true }));
      vi.stubGlobal('fetch', routeFetch);
      const notices: PluginHostBridgeShimNotice[] = [];
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
        onShimNotice: (notice) => notices.push(notice),
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // Declared route -> 200 via host bridge, zero notices
      const declaredRes = await world.childWindow.fetch('/v0/management/sub2api-balance/state');
      expect(declaredRes.status).toBe(200);
      expect(notices).toEqual([]);

      // Non-management path returning 404 -> zero notices
      const staticRes = await world.childWindow.fetch('/assets/missing.js');
      expect(staticRes.status).toBe(404);
      expect(notices).toEqual([]);

      // Prefixed /ctrl/api/v2/cpamp/v8/management/* returning 404 -> zero notices
      const prefixedRes = await world.childWindow.fetch('/ctrl/api/v2/cpamp/v8/management/config');
      expect(prefixedRes.status).toBe(404);
      expect(notices).toEqual([]);

      // Non-404 on undeclared management paths -> zero notices
      const okUndeclaredV0 = await world.childWindow.fetch(
        '/v0/management/openai-compatibility?status=200'
      );
      expect(okUndeclaredV0.status).toBe(200);
      const okUndeclaredV8 = await world.childWindow.fetch('/v8/management/config?status=200');
      expect(okUndeclaredV8.status).toBe(200);
      expect(notices).toEqual([]);

      // Undeclared /v0/management/* and /v8/management/* returning 404 -> notifies once per 404
      const undeclaredV0 = await world.childWindow.fetch('/v0/management/openai-compatibility');
      expect(undeclaredV0.status).toBe(404);
      const undeclaredV8 = await world.childWindow.fetch('/v8/management/config');
      expect(undeclaredV8.status).toBe(404);
      expect(notices).toEqual([
        { kind: 'undeclared_management_route' },
        { kind: 'undeclared_management_route' },
      ]);

      // Panel-lite mode stays quiet even on 404 for /v0/management/* and /v8/management/*
      __resetPluginHostBridgeRegistryForTests();
      const panelNotices: PluginHostBridgeShimNotice[] = [];
      const panelWorld = createWorld({ shimScript });
      vi.stubGlobal('window', panelWorld.hostWindow);
      vi.stubGlobal('document', panelWorld.hostWindow.document);
      seedStores({ sessionMode: 'external_panel', apiBase: HOST_ORIGIN });
      const panelEpoch = registerPluginHostBridge(panelWorld.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: HOST_ORIGIN,
        onShimNotice: (notice) => panelNotices.push(notice),
      });
      expect(panelEpoch).not.toBeNull();
      registeredFrames.push(panelWorld.frame.iframe);

      const panelV0 = await panelWorld.childWindow.fetch('/v0/management/openai-compatibility');
      const panelV8 = await panelWorld.childWindow.fetch('/v8/management/config');
      expect(panelV0.status).toBe(404);
      expect(panelV8.status).toBe(404);
      expect(panelNotices).toEqual([]);
    });

    it('reports undeclared_management_route on 404 for async XHR fallthroughs (immediate, post-startup, and /v8/management/*) and stays quiet on 200 or panel-lite', async () => {
      const notices: PluginHostBridgeShimNotice[] = [];
      const world = createWorld({
        shimScript,
        nativeXhrResponder: (record) => ({
          status: record.url.includes('status=200') ? 200 : 404,
        }),
      });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
        onShimNotice: (notice) => notices.push(notice),
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      const runXhr = (targetWin: ShimmableWindow, url: string) => {
        const done = deferred<XMLHttpRequest>();
        const xhr = newXhr(targetWin);
        xhr.onloadend = () => done.resolve(xhr);
        xhr.open('GET', url);
        xhr.send();
        return done.promise;
      };

      // 200 -> no notice
      const xhrOk = await runXhr(
        world.childWindow as ShimmableWindow,
        '/v0/management/openai-compatibility?status=200'
      );
      expect(xhrOk.status).toBe(200);
      expect(notices).toEqual([]);

      // Undeclared /v0/management/* 404 -> notice
      const xhrV0 = await runXhr(
        world.childWindow as ShimmableWindow,
        '/v0/management/openai-compatibility'
      );
      expect(xhrV0.status).toBe(404);
      expect(notices).toEqual([{ kind: 'undeclared_management_route' }]);

      // /v8/management/* 404 -> notice
      const xhrV8 = await runXhr(world.childWindow as ShimmableWindow, '/v8/management/config');
      expect(xhrV8.status).toBe(404);
      expect(notices).toEqual([
        { kind: 'undeclared_management_route' },
        { kind: 'undeclared_management_route' },
      ]);

      // Post-startup wait fallthrough (document.readyState === 'loading') -> notice
      vi.useFakeTimers();
      try {
        __resetPluginHostBridgeRegistryForTests();
        const startupNotices: PluginHostBridgeShimNotice[] = [];
        const startupWorld = createWorld({
          shimScript,
          nativeXhrResponder: () => ({ status: 404 }),
        });
        vi.stubGlobal('window', startupWorld.hostWindow);
        vi.stubGlobal('document', startupWorld.hostWindow.document);
        seedStores();
        (startupWorld.frame.document as unknown as { readyState: string }).readyState = 'loading';

        const startupDone = runXhr(
          startupWorld.childWindow as ShimmableWindow,
          '/v0/management/openai-compatibility'
        );
        await vi.advanceTimersByTimeAsync(15);
        const startupEpoch = registerPluginHostBridge(startupWorld.frame.iframe, {
          pluginId: PLUGIN_ID,
          apiBase: API_BASE,
          onShimNotice: (notice) => startupNotices.push(notice),
        });
        expect(startupEpoch).not.toBeNull();
        registeredFrames.push(startupWorld.frame.iframe);
        await vi.advanceTimersByTimeAsync(20);

        const startupXhr = await startupDone;
        expect(startupXhr.status).toBe(404);
        expect(startupNotices).toEqual([{ kind: 'undeclared_management_route' }]);
      } finally {
        vi.useRealTimers();
      }

      // Panel-lite mode stays quiet on 404 XHR fallthroughs
      __resetPluginHostBridgeRegistryForTests();
      const panelNotices: PluginHostBridgeShimNotice[] = [];
      const panelWorld = createWorld({
        shimScript,
        nativeXhrResponder: () => ({ status: 404 }),
      });
      vi.stubGlobal('window', panelWorld.hostWindow);
      vi.stubGlobal('document', panelWorld.hostWindow.document);
      seedStores({ sessionMode: 'external_panel', apiBase: HOST_ORIGIN });
      const panelEpoch = registerPluginHostBridge(panelWorld.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: HOST_ORIGIN,
        onShimNotice: (notice) => panelNotices.push(notice),
      });
      expect(panelEpoch).not.toBeNull();
      registeredFrames.push(panelWorld.frame.iframe);

      const panelXhrV0 = await runXhr(
        panelWorld.childWindow as ShimmableWindow,
        '/v0/management/openai-compatibility'
      );
      const panelXhrV8 = await runXhr(
        panelWorld.childWindow as ShimmableWindow,
        '/v8/management/config'
      );
      expect(panelXhrV0.status).toBe(404);
      expect(panelXhrV8.status).toBe(404);
      expect(panelNotices).toEqual([]);
    });

    it('reports unsupported_response for both fetch and XHR when bridged routes reject binary, SSE, or invalid UTF-8 responses', async () => {
      const world = await createCrossRealmWorld({ shimScript });
      vi.stubGlobal('window', world.hostWindow);
      vi.stubGlobal('document', world.hostWindow.document);
      seedStores();
      const routeFetch: RouteFetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(new Uint8Array([0x89, 0x50, 0x4e, 0x47]), {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'image/png' },
          })
        )
        .mockResolvedValueOnce(
          new Response('data: ok\n\n', {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'text/event-stream' },
          })
        )
        .mockResolvedValueOnce(
          new Response(new Uint8Array([0xff, 0xfe, 0xfd]), {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
          })
        )
        .mockResolvedValueOnce(
          new Response('data: sse\n\n', {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'text/event-stream' },
          })
        )
        .mockResolvedValueOnce(
          new Response(new Uint8Array([0xff, 0xfe, 0xfd]), {
            status: 200,
            statusText: 'OK',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
          })
        );
      vi.stubGlobal('fetch', routeFetch);
      const notices: PluginHostBridgeShimNotice[] = [];
      const epoch = registerPluginHostBridge(world.frame.iframe, {
        pluginId: PLUGIN_ID,
        apiBase: API_BASE,
        onShimNotice: (notice) => notices.push(notice),
      });
      expect(epoch).not.toBeNull();
      registeredFrames.push(world.frame.iframe);

      // fetch: unsupported_response_content_type (image/png + SSE)
      await expect(
        world.childWindow.fetch('/v0/management/sub2api-balance/state')
      ).rejects.toMatchObject({ code: 'unsupported_response_content_type' });
      await expect(
        world.childWindow.fetch('/v0/management/sub2api-balance/state')
      ).rejects.toMatchObject({ code: 'unsupported_response_content_type' });

      // fetch: invalid_response_encoding
      await expect(
        world.childWindow.fetch('/v0/management/sub2api-balance/state')
      ).rejects.toMatchObject({ code: 'invalid_response_encoding' });

      // XHR: unsupported_response_content_type (SSE) & invalid_response_encoding dispatch error + loadend and report notice
      for (let attempt = 0; attempt < 2; attempt += 1) {
        const xhrDone = deferred<string[]>();
        const xhr = newXhr(world.childWindow as ShimmableWindow);
        const events: string[] = [];
        xhr.onreadystatechange = () => events.push(`rs:${xhr.readyState}`);
        xhr.onerror = () => events.push('error');
        xhr.onloadend = () => {
          events.push('loadend');
          xhrDone.resolve(events);
        };
        xhr.open('GET', '/v0/management/sub2api-balance/state');
        xhr.send();
        expect(await xhrDone.promise).toEqual(['rs:4', 'error', 'loadend']);
      }
      expect(notices).toEqual([
        { kind: 'unsupported_response' },
        { kind: 'unsupported_response' },
        { kind: 'unsupported_response' },
        { kind: 'unsupported_response' },
        { kind: 'unsupported_response' },
      ]);
    });
  });
});

// Ensure `PAGE_URL` participates in tests that construct Request objects.
void PAGE_URL;
