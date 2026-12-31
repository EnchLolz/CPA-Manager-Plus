const memoryStorage = new Map<string, string>();
Object.defineProperty(globalThis, 'localStorage', {
  configurable: true,
  value: {
    getItem: (key: string) => memoryStorage.get(key) ?? null,
    setItem: (key: string, value: string) => {
      memoryStorage.set(key, String(value));
    },
    removeItem: (key: string) => {
      memoryStorage.delete(key);
    },
    clear: () => {
      memoryStorage.clear();
    },
  },
});

if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      getComputedStyle: () => ({ length: 0, item: () => '' }),
    },
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import { StrictMode } from 'react';
import type * as ReactRouterDomModule from 'react-router-dom';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import type { PluginExtensionManifest, PluginListEntry, VisualEffectsMode } from '@/types';
import { useAuthStore } from '@/stores/useAuthStore';
import {
  buildPluginCatalogScopeKey,
  usePluginCatalogStore,
} from '@/stores/usePluginCatalogStore';
import type * as PluginHostStyleModule from './pluginHostStyle';
import type { PluginHostStyleOptions } from './pluginHostStyle';
import {
  __resetPluginHostBridgeRegistryForTests,
  isPluginHostBridgeRegistered,
} from './pluginHostBridgeRegistry';
import { PluginResourcePage } from './PluginResourcePage';

const mocks = vi.hoisted(() => ({
  authState: {
    connectionStatus: 'connected' as 'connected' | 'disconnected',
    apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
    managementKey: 'admin-key',
    supportsPlugin: true,
    sessionMode: 'manager_embedded' as 'manager_embedded' | 'external_panel' | '',
  },
  themeState: {
    resolvedTheme: 'light' as 'light' | 'dark',
  },
  visualEffectsState: {
    mode: 'full' as VisualEffectsMode,
  },
  catalogState: {
    status: 'loaded' as 'idle' | 'loading' | 'loaded' | 'error' | 'revoked',
    pluginsEnabled: true,
    plugins: [] as PluginListEntry[],
    manifestsByPluginId: {} as Record<string, PluginExtensionManifest | null>,
    loading: false,
    loaded: true,
    error: '',
    ensureLoaded: vi.fn(async () => {}),
    refreshCatalogCoalesced: vi.fn(
      async (): Promise<'ok' | 'revoked' | 'unavailable' | 'failed' | 'superseded'> => 'ok'
    ),
  },
  iframePathname: '' as string | Error,
  bridgeRefresh: vi.fn(() => true),
  bridgeDisconnect: vi.fn(),
  createBridge: vi.fn(),
  navigate: vi.fn(),
  realUseNavigate: null as (() => (to: string) => void) | null,
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof ReactRouterDomModule>();
  mocks.realUseNavigate = actual.useNavigate as unknown as () => (to: string) => void;
  return {
    ...actual,
    useNavigate: () => mocks.navigate,
  };
});

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: typeof mocks.authState) => unknown) => selector(mocks.authState),
  useThemeStore: (selector: (state: typeof mocks.themeState) => unknown) => selector(mocks.themeState),
  useVisualEffectsStore: (selector: (state: typeof mocks.visualEffectsState) => unknown) =>
    selector(mocks.visualEffectsState),
  usePluginCatalogStore: (selector: (state: typeof mocks.catalogState) => unknown) =>
    selector(mocks.catalogState),
}));

vi.mock('./pluginHostStyle', async (importOriginal) => {
  const actual = await importOriginal<typeof PluginHostStyleModule>();
  return {
    ...actual,
    createPluginHostStyleBridge: (iframe: HTMLIFrameElement, options: PluginHostStyleOptions) =>
      mocks.createBridge(iframe, options),
  };
});

const createPluginEntry = (patch: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'workbuddy',
  path: 'plugins/workbuddy.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: false,
  logo: '',
  configFields: [],
  menus: [
    {
      menu: 'Workbuddy UI',
      path: '/v0/resource/plugins/workbuddy/index.html',
      description: '',
    },
  ],
  metadata: {
    name: 'Workbuddy',
    version: '1.0.0',
    author: 'router-for-me',
    githubRepository: 'router-for-me/workbuddy',
    logo: '',
    configFields: [],
  },
  ...patch,
});

async function flushPromises() {
  await Promise.resolve();
  await Promise.resolve();
}

describe('PluginResourcePage CPAMC compatibility & native host integration', () => {
  let renderer: ReactTestRenderer | null = null;
  let lastBridgeOptions: PluginHostStyleOptions | null = null;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      getComputedStyle: () => ({ length: 0, item: () => '' }),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    });

    mocks.authState.connectionStatus = 'connected';
    mocks.authState.apiBase = 'http://localhost:5173/panel/api/v2/cpamp';
    mocks.authState.managementKey = 'admin-key';
    mocks.authState.supportsPlugin = true;
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.themeState.resolvedTheme = 'light';
    mocks.visualEffectsState.mode = 'full';

    mocks.catalogState.status = 'loaded';
    mocks.catalogState.pluginsEnabled = true;
    mocks.catalogState.plugins = [];
    mocks.catalogState.manifestsByPluginId = {};
    mocks.catalogState.loading = false;
    mocks.catalogState.loaded = true;
    mocks.catalogState.error = '';
    mocks.catalogState.ensureLoaded.mockReset();
    mocks.catalogState.ensureLoaded.mockResolvedValue(undefined);
    mocks.catalogState.refreshCatalogCoalesced.mockReset();
    mocks.catalogState.refreshCatalogCoalesced.mockResolvedValue('ok');
    __resetPluginHostBridgeRegistryForTests();
    mocks.navigate.mockReset();

    mocks.iframePathname = '';
    lastBridgeOptions = null;
    mocks.bridgeRefresh.mockImplementation((nextOptions?: Partial<PluginHostStyleOptions>) => {
      if (lastBridgeOptions && nextOptions) {
        lastBridgeOptions = { ...lastBridgeOptions, ...nextOptions };
      }
      return true;
    });
    mocks.bridgeDisconnect.mockReset();
    mocks.createBridge.mockReset();
    mocks.createBridge.mockImplementation(
      (_iframe: HTMLIFrameElement, options: PluginHostStyleOptions) => {
        lastBridgeOptions = options;
        return {
          refresh: mocks.bridgeRefresh,
          disconnect: mocks.bridgeDisconnect,
          dispose: mocks.bridgeDisconnect,
        };
      }
    );
  });

  afterEach(() => {
    if (renderer) {
      act(() => {
        renderer?.unmount();
      });
      renderer = null;
    }
    __resetPluginHostBridgeRegistryForTests();
    vi.unstubAllGlobals();
  });

  const extractText = (node: unknown): string => {
    if (typeof node === 'string' || typeof node === 'number') return String(node);
    if (Array.isArray(node)) return node.map(extractText).join('');
    if (node && typeof node === 'object' && 'children' in node) {
      return extractText(node.children);
    }
    return '';
  };

  const renderPage = async (route: string) => {
    if (renderer) {
      act(() => {
        renderer?.unmount();
      });
      renderer = null;
    }
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={[route]}>
          <Routes>
            <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
          </Routes>
        </MemoryRouter>,
        {
          createNodeMock: (element) =>
            element.type === 'iframe'
              ? {
                  contentWindow: {
                    location: {
                      get pathname() {
                        if (mocks.iframePathname instanceof Error) {
                          throw mocks.iframePathname;
                        }
                        return mocks.iframePathname;
                      },
                    },
                  },
                }
              : null,
        }
      );
      await flushPromises();
    });
    return renderer!;
  };

  it('renders same-origin plugin iframe without sandbox, opaque by default, and sets matching colorScheme', async () => {
    mocks.catalogState.plugins = [createPluginEntry()];

    const view = await renderPage('/plugin-pages/workbuddy/0');
    const iframe = view.root.findByType('iframe');
    const wrapper = view.root.find(
      (node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined
    );

    expect(iframe.props.sandbox).toBeUndefined();
    expect(iframe.props.referrerPolicy).toBe('no-referrer');
    expect(iframe.props.allow).toBe('clipboard-read; clipboard-write');
    expect(iframe.props.src).toBe('http://localhost:5173/v0/resource/plugins/workbuddy/index.html');
    expect(iframe.props.title).toBe('Workbuddy UI');
    expect(iframe.props.style).toEqual({ colorScheme: 'light' });
    expect(wrapper.props['data-plugin-native-ui']).toBe('false');
    expect(wrapper.props['data-plugin-shell']).toBe('full-bleed');
    expect(String(iframe.props.className)).not.toContain('frameNativeTransparent');
    expect(mocks.catalogState.ensureLoaded).toHaveBeenCalledTimes(1);
  });

  it('rejects external and cross-plugin iframe targets and offers Retry / Manage Plugins actions', async () => {
    mocks.catalogState.plugins = [
      createPluginEntry({
        id: 'external-plugin',
        menus: [
          {
            menu: 'External',
            path: 'https://external.example/ui',
            description: '',
          },
          {
            menu: 'Cross Plugin',
            path: '/v0/resource/plugins/other-plugin/index.html',
            description: '',
          },
        ],
      }),
    ];

    const view = await renderPage('/plugin-pages/external-plugin/0');
    expect(view.root.findAllByType('iframe')).toHaveLength(0);
    expect(JSON.stringify(view.toJSON())).toContain('This plugin page cannot be displayed');

    const buttons = view.root.findAllByType('button');
    expect(buttons.length).toBeGreaterThanOrEqual(2);
    await act(async () => {
      buttons.find((btn) => extractText(btn).includes('Manage Plugins'))?.props.onClick();
    });
    expect(mocks.navigate).toHaveBeenCalledWith('/plugins');

    const crossView = await renderPage('/plugin-pages/external-plugin/1');
    expect(crossView.root.findAllByType('iframe')).toHaveLength(0);
    expect(JSON.stringify(crossView.toJSON())).toContain('This plugin page cannot be displayed');
  });

  it('enables transparent native surface and contained shell from manifest and onNativeUiDetected', async () => {
    mocks.catalogState.plugins = [createPluginEntry()];
    mocks.catalogState.manifestsByPluginId = {
      workbuddy: {
        schemaVersion: 1,
        ui: {
          nativeKit: true,
          shell: 'contained',
        },
      },
    };

    const view = await renderPage('/plugin-pages/workbuddy/0');
    const iframe = view.root.findByType('iframe');
    const wrapper = view.root.find(
      (node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined
    );

    expect(wrapper.props['data-plugin-native-ui']).toBe('true');
    expect(wrapper.props['data-plugin-shell']).toBe('contained');
    expect(String(wrapper.props.className)).toContain('pageContained');
    expect(String(iframe.props.className)).toContain('frameNativeTransparent');

    // Simulate iframe document declaring opt-out meta via onNativeUiDetected(false, 'full-bleed').
    expect(mocks.createBridge).not.toHaveBeenCalled();
    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';
    await act(async () => {
      iframe.props.onLoad();
      await flushPromises();
    });
    expect(lastBridgeOptions?.shell).toBe('contained');

    await act(async () => {
      lastBridgeOptions?.onNativeUiDetected?.(false, 'full-bleed');
      await flushPromises();
    });

    const updatedWrapper = view.root.find(
      (node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined
    );
    const updatedIframe = view.root.findByType('iframe');
    expect(updatedWrapper.props['data-plugin-native-ui']).toBe('false');
    expect(updatedWrapper.props['data-plugin-shell']).toBe('full-bleed');
    expect(String(updatedIframe.props.className)).not.toContain('frameNativeTransparent');
  });

  it('propagates live theme, locale, and visualEffects changes to the open plugin bridge only after loading an owned document', async () => {
    mocks.catalogState.plugins = [createPluginEntry()];
    mocks.iframePathname = 'blank';
    const view = await renderPage('/plugin-pages/workbuddy/0');

    expect(mocks.createBridge).not.toHaveBeenCalled();

    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';
    await act(async () => {
      view.root.findByType('iframe').props.onLoad();
      await flushPromises();
    });

    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    expect(lastBridgeOptions).toMatchObject({
      theme: 'light',
      locale: 'en',
      visualEffects: 'full',
      surface: 'page',
      shell: undefined,
      nativeKit: undefined,
      plugin: { id: 'workbuddy', menuIndex: 0 },
    });
    expect(typeof lastBridgeOptions?.isAllowedDocument).toBe('function');

    mocks.themeState.resolvedTheme = 'dark';
    mocks.visualEffectsState.mode = 'reduced';
    await act(async () => {
      await i18n.changeLanguage('zh-CN');
      view.update(
        <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
          <Routes>
            <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
          </Routes>
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(mocks.bridgeRefresh).toHaveBeenLastCalledWith(
      expect.objectContaining({
        theme: 'dark',
        locale: 'zh-CN',
        visualEffects: 'reduced',
        shell: undefined,
        nativeKit: undefined,
      })
    );
    expect(view.root.findByType('iframe').props.style).toEqual({ colorScheme: 'dark' });
  });

  it('shows LoadingSpinner on initial uncached load and zero spinner flash when cached', async () => {
    mocks.catalogState.loaded = false;
    mocks.catalogState.loading = true;
    const loadingView = await renderPage('/plugin-pages/workbuddy/0');
    expect(loadingView.root.findAllByType('iframe')).toHaveLength(0);
    expect(JSON.stringify(loadingView.toJSON())).toContain('Loading');

    mocks.catalogState.loaded = true;
    mocks.catalogState.loading = false;
    mocks.catalogState.plugins = [createPluginEntry()];
    const cachedView = await renderPage('/plugin-pages/workbuddy/0');
    expect(cachedView.root.findAllByType('iframe')).toHaveLength(1);
    expect(JSON.stringify(cachedView.toJSON())).not.toContain('Loading...');
  });

  it('renders EmptyState when plugins are globally disabled and styled alert banner when cached refresh fails', async () => {
    mocks.catalogState.loaded = true;
    mocks.catalogState.pluginsEnabled = false;
    mocks.catalogState.plugins = [createPluginEntry()];

    const disabledView = await renderPage('/plugin-pages/workbuddy/0');
    expect(disabledView.root.findAllByType('iframe')).toHaveLength(0);
    expect(JSON.stringify(disabledView.toJSON())).toContain('Plugins are disabled');

    mocks.catalogState.pluginsEnabled = true;
    mocks.catalogState.error = 'network degraded';
    const errorBannerView = await renderPage('/plugin-pages/workbuddy/0');
    expect(errorBannerView.root.findAllByType('iframe')).toHaveLength(1);
    const alert = errorBannerView.root.findByProps({ role: 'alert' });
    expect(extractText(alert)).toContain('network degraded');
    expect(String(alert.props.className)).toContain('errorBanner');
  });

  it('disconnects bridge, refuses styling, and reverts to opaque state when iframe navigates to another plugin or cross-origin', async () => {
    mocks.catalogState.plugins = [createPluginEntry()];
    mocks.catalogState.manifestsByPluginId = {
      workbuddy: {
        schemaVersion: 1,
        ui: { nativeKit: true, shell: 'contained' },
      },
    };
    mocks.iframePathname = 'blank';

    const view = await renderPage('/plugin-pages/workbuddy/0');
    expect(mocks.createBridge).not.toHaveBeenCalled();
    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';
    await act(async () => {
      view.root.findByType('iframe').props.onLoad();
      await flushPromises();
    });
    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    expect(
      view.root.find((node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined)
        .props['data-plugin-native-ui']
    ).toBe('true');

    // Simulate in-iframe navigation to another plugin's document.
    mocks.iframePathname = '/v0/resource/plugins/other-plugin/secret.html';
    await act(async () => {
      view.root.findByType('iframe').props.onLoad();
      await flushPromises();
    });

    expect(mocks.bridgeDisconnect).toHaveBeenCalled();
    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    const wrapper = view.root.find(
      (node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined
    );
    const iframe = view.root.findByType('iframe');
    expect(wrapper.props['data-plugin-native-ui']).toBe('false');
    expect(wrapper.props['data-plugin-shell']).toBe('full-bleed');
    expect(String(iframe.props.className)).not.toContain('frameNativeTransparent');
  });

  it('reverts frame to opaque non-native state when manifest removes nativeKit (true -> undefined)', async () => {
    const actualHostStyle = await vi.importActual<typeof PluginHostStyleModule>('./pluginHostStyle');
    const attrs = new Map<string, string>();
    const classes = new Set<string>();
    const headChildren: Array<{ id?: string; textContent?: string; parentNode?: unknown; nextSibling?: unknown; remove?: () => void }> = [];
    const byId = new Map<string, (typeof headChildren)[number]>();
    const head = {
      get firstElementChild() {
        return headChildren[0] ?? null;
      },
      get firstChild() {
        return headChildren[0] ?? null;
      },
      removeChild: (el: (typeof headChildren)[number]) => {
        const idx = headChildren.indexOf(el);
        if (idx >= 0) headChildren.splice(idx, 1);
        el.parentNode = null;
        return el;
      },
      insertBefore: (el: (typeof headChildren)[number], ref: unknown) => {
        const existing = headChildren.indexOf(el);
        if (existing >= 0) headChildren.splice(existing, 1);
        const refIdx = ref ? headChildren.indexOf(ref as (typeof headChildren)[number]) : -1;
        if (refIdx >= 0) headChildren.splice(refIdx, 0, el);
        else headChildren.push(el);
        el.parentNode = head;
        return el;
      },
    };
    const doc = {
      head,
      documentElement: {
        setAttribute: (name: string, val: string) => attrs.set(name, val),
        getAttribute: (name: string) => attrs.get(name) ?? null,
        removeAttribute: (name: string) => attrs.delete(name),
        classList: {
          add: (cls: string) => classes.add(cls),
          toggle: (cls: string, force?: boolean) => {
            if (force) classes.add(cls);
            else classes.delete(cls);
          },
          contains: (cls: string) => classes.has(cls),
        },
      },
      createElement: () => {
        let rawId = '';
        const el: (typeof headChildren)[number] = {
          get id() {
            return rawId;
          },
          set id(nextId: string) {
            if (rawId) byId.delete(rawId);
            rawId = nextId;
            if (nextId) byId.set(nextId, el);
          },
          textContent: '',
          parentNode: null,
          get nextSibling() {
            const idx = headChildren.indexOf(el);
            return idx >= 0 ? (headChildren[idx + 1] ?? null) : null;
          },
          remove: () => head.removeChild(el),
        };
        return el;
      },
      getElementById: (id: string) => {
        const el = byId.get(id);
        return el && headChildren.includes(el) ? el : null;
      },
      querySelectorAll: () => [],
    };

    mocks.createBridge.mockImplementation((iframe, options) => {
      const ownedFrame = Object.assign(iframe, {
        contentDocument: doc,
        contentWindow: {
          location: { pathname: '/v0/resource/plugins/workbuddy/index.html' },
          postMessage: vi.fn(),
          document: doc,
        },
      });
      return actualHostStyle.createPluginHostStyleBridge(ownedFrame, options);
    });

    mocks.catalogState.plugins = [createPluginEntry()];
    mocks.catalogState.manifestsByPluginId = {
      workbuddy: {
        schemaVersion: 1,
        ui: { nativeKit: true, shell: 'contained' },
      },
    };
    mocks.iframePathname = 'blank';

    const view = await renderPage('/plugin-pages/workbuddy/0');
    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';
    await act(async () => {
      view.root.findByType('iframe').props.onLoad();
      await flushPromises();
    });
    expect(attrs.get('data-cpamp-ui')).toBe('native');
    expect(
      view.root.find((node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined)
        .props['data-plugin-native-ui']
    ).toBe('true');

    mocks.catalogState.manifestsByPluginId = {};
    await act(async () => {
      view.update(
        <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
          <Routes>
            <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
          </Routes>
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(attrs.has('data-cpamp-ui')).toBe(false);
    expect(attrs.has('data-cpamp-shell')).toBe(false);
    const wrapper = view.root.find(
      (node) => node.type === 'div' && node.props['data-plugin-native-ui'] !== undefined
    );
    expect(wrapper.props['data-plugin-native-ui']).toBe('false');
    expect(wrapper.props['data-plugin-shell']).toBe('full-bleed');
    expect(String(view.root.findByType('iframe').props.className)).not.toContain(
      'frameNativeTransparent'
    );
  });

  it('registers iframe synchronously, updates bridge in place on generation change, survives StrictMode, and isolates Plugin A to B transitions', async () => {
    const mountedIframes: HTMLIFrameElement[] = [];
    const sha1 = '1'.repeat(64);
    const sha2 = '2'.repeat(64);
    mocks.catalogState.plugins = [
      createPluginEntry({
        id: 'plugin-a',
        runtimeGeneration: 1,
        artifactSha256: sha1,
        managementRoutes: [{ method: 'GET', path: '/v0/management/plugins/plugin-a/state' }],
        menus: [{ menu: 'Plugin A', path: '/v0/resource/plugins/plugin-a/index.html', description: '' }],
      }),
      createPluginEntry({
        id: 'plugin-b',
        runtimeGeneration: 5,
        artifactSha256: sha2,
        managementRoutes: [{ method: 'POST', path: '/v0/management/plugins/plugin-b/run' }],
        menus: [{ menu: 'Plugin B', path: '/v0/resource/plugins/plugin-b/index.html', description: '' }],
      }),
    ];
    mocks.iframePathname = '/v0/resource/plugins/plugin-a/index.html';

    const origRefreshCatalogCoalesced = usePluginCatalogStore.getState().refreshCatalogCoalesced;
    useAuthStore.setState({
      isAuthenticated: true,
      connectionStatus: 'connected',
      apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
      managementKey: 'admin-key',
      supportsPlugin: true,
      sessionMode: 'manager_embedded',
    });
    usePluginCatalogStore.setState({
      status: 'loaded',
      scopeKey: buildPluginCatalogScopeKey(
        'connected',
        'http://localhost:5173/panel/api/v2/cpamp',
        'admin-key',
        true
      ),
      pluginsEnabled: true,
      plugins: mocks.catalogState.plugins,
      refreshCatalogCoalesced: mocks.catalogState.refreshCatalogCoalesced,
    });

    const makeMockIframe = () => {
      const frameDoc = { nodeType: 9 } as unknown as Document;
      const frame = {
        isConnected: true,
        contentDocument: frameDoc,
        contentWindow: {
          get parent() {
            return globalThis.window;
          },
          document: frameDoc,
          location: {
            origin: 'http://localhost:5173',
            get pathname() {
              if (mocks.iframePathname instanceof Error) throw mocks.iframePathname;
              return mocks.iframePathname;
            },
          },
        },
      } as unknown as HTMLIFrameElement;
      mountedIframes.push(frame);
      return frame;
    };

    let driveNavigate: ((to: string) => void) | null = null;
    function RouteDriver() {
      driveNavigate = mocks.realUseNavigate ? mocks.realUseNavigate() : null;
      return null;
    }

    try {
    await act(async () => {
      renderer = create(
        <StrictMode>
          <MemoryRouter initialEntries={['/plugin-pages/plugin-a/0']}>
            <RouteDriver />
            <Routes>
              <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
            </Routes>
          </MemoryRouter>
        </StrictMode>,
        {
          createNodeMock: (el) => (el.type === 'iframe' ? makeMockIframe() : null),
        }
      );
      await flushPromises();
    });

    const iframeA = mountedIframes[mountedIframes.length - 1];
    expect(isPluginHostBridgeRegistered(iframeA)).toBe(true);
    expect(lastBridgeOptions?.bridge).toMatchObject({
      version: 1,
      mode: 'full-web',
      pluginId: 'plugin-a',
      runtimeGeneration: 1,
      artifactSha256: sha1,
      managementBase: '/panel/api/v2/cpamp/v8/management',
      pluginRouteBase: '/panel/api/v2/cpamp/v8/management/plugin-routes/plugin-a',
    });
    const initialRev = lastBridgeOptions?.bridge?.bridgeRevision ?? 0;

    // Metadata update (runtimeGeneration 1 -> 2) on same iframeSrc updates bridge in place without remounting
    mocks.catalogState.plugins = [
      createPluginEntry({
        id: 'plugin-a',
        runtimeGeneration: 2,
        artifactSha256: sha2,
        managementRoutes: [{ method: 'GET', path: '/v0/management/plugins/plugin-a/state' }],
        menus: [{ menu: 'Plugin A', path: '/v0/resource/plugins/plugin-a/index.html', description: '' }],
      }),
      mocks.catalogState.plugins[1],
    ];
    usePluginCatalogStore.setState({ plugins: mocks.catalogState.plugins });
    await act(async () => {
      renderer!.update(
        <StrictMode>
          <MemoryRouter initialEntries={['/plugin-pages/plugin-a/0']}>
            <RouteDriver />
            <Routes>
              <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
            </Routes>
          </MemoryRouter>
        </StrictMode>
      );
      await flushPromises();
    });
    expect(isPluginHostBridgeRegistered(iframeA)).toBe(true);
    expect(lastBridgeOptions?.bridge?.runtimeGeneration).toBe(2);
    expect(lastBridgeOptions?.bridge?.artifactSha256).toBe(sha2);
    expect(lastBridgeOptions?.bridge?.bridgeRevision).toBeGreaterThan(initialRev);

    // onRefreshBridge delegates to refreshCatalogCoalesced using the verified sender window
    await lastBridgeOptions?.onRefreshBridge?.({ observedGeneration: 1 }, iframeA.contentWindow!);
    expect(mocks.catalogState.refreshCatalogCoalesced).toHaveBeenCalledTimes(1);

    // Switch Plugin A -> Plugin B inside the SAME MemoryRouter instance (no key remount!)
    mocks.bridgeDisconnect.mockClear();
    mocks.iframePathname = '/v0/resource/plugins/plugin-b/index.html';
    expect(driveNavigate).not.toBeNull();
    await act(async () => {
      driveNavigate!('/plugin-pages/plugin-b/0');
      await flushPromises();
    });
    const iframeB = mountedIframes[mountedIframes.length - 1];
    expect(iframeB).not.toBe(iframeA);
    expect(mocks.bridgeDisconnect).toHaveBeenCalled();
    expect(isPluginHostBridgeRegistered(iframeA)).toBe(false);
    expect(isPluginHostBridgeRegistered(iframeB)).toBe(true);
    expect(lastBridgeOptions?.bridge?.pluginId).toBe('plugin-b');
    expect(lastBridgeOptions?.bridge?.runtimeGeneration).toBe(5);

    // Unmount cleanly disconnects style bridge and unregisters Plugin B
    mocks.bridgeDisconnect.mockClear();
    act(() => {
      renderer?.unmount();
    });
    renderer = null;
    expect(mocks.bridgeDisconnect).toHaveBeenCalled();
    expect(isPluginHostBridgeRegistered(iframeB)).toBe(false);
    } finally {
      usePluginCatalogStore.setState({ refreshCatalogCoalesced: origRefreshCatalogCoalesced });
      usePluginCatalogStore.getState().reset();
      useAuthStore.setState({
        isAuthenticated: false,
        apiBase: '',
        managementKey: '',
        connectionStatus: 'disconnected',
        supportsPlugin: false,
        sessionMode: '',
      });
    }
  });

  describe('capability-unavailable route notice banner', () => {
    const findRouteNotice = (view: ReactTestRenderer) =>
      view.root.findAll(
        (node) => node.type === 'div' && node.props['data-testid'] === 'plugin-route-capability-notice'
      );

    it('shows a dismissible notice in full-web mode when the bridge has no pluginRouteBase capability', async () => {
      mocks.catalogState.plugins = [createPluginEntry()];
      const view = await renderPage('/plugin-pages/workbuddy/0');

      const notices = findRouteNotice(view);
      expect(notices).toHaveLength(1);
      const notice = notices[0];
      expect(String(notice.props.className)).toContain('warningBanner');
      expect(extractText(notice)).toContain('does not advertise scoped plugin management route capability');
      expect(extractText(notice)).toContain('Upgrade CPA');

      await act(async () => {
        const closeButton = notice.findByType('button');
        closeButton.props.onClick();
        await flushPromises();
      });

      expect(findRouteNotice(view)).toHaveLength(0);
      expect(view.root.findAllByType('iframe')).toHaveLength(1);
    });

    it('hides the notice when the bridge advertises a pluginRouteBase capability', async () => {
      mocks.catalogState.plugins = [
        createPluginEntry({ runtimeGeneration: 2, artifactSha256: 'a'.repeat(64) }),
      ];
      const view = await renderPage('/plugin-pages/workbuddy/0');

      expect(findRouteNotice(view)).toHaveLength(0);
    });

    it('does not show the notice in panel-lite mode even without runtimeGeneration', async () => {
      mocks.authState.sessionMode = 'external_panel';
      mocks.authState.apiBase = 'http://localhost:5173/v0/management';
      mocks.catalogState.plugins = [createPluginEntry()];
      const view = await renderPage('/plugin-pages/workbuddy/0');

      expect(findRouteNotice(view)).toHaveLength(0);
    });

    it('resets the dismissed notice when the plugin or iframe source changes', async () => {
      mocks.catalogState.plugins = [
        createPluginEntry(),
        createPluginEntry({
          id: 'other-plugin',
          menus: [
            {
              menu: 'Other UI',
              path: '/v0/resource/plugins/other-plugin/index.html',
              description: '',
            },
          ],
        }),
      ];
      let driveNavigate: ((to: string) => void) | null = null;
      function RouteDriver() {
        driveNavigate = mocks.realUseNavigate ? mocks.realUseNavigate() : null;
        return null;
      }
      await act(async () => {
        renderer = create(
          <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
            <RouteDriver />
            <Routes>
              <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
            </Routes>
          </MemoryRouter>
        );
        await flushPromises();
      });
      const view = renderer!;
      expect(findRouteNotice(view)).toHaveLength(1);

      await act(async () => {
        findRouteNotice(view)[0].findByType('button').props.onClick();
        await flushPromises();
      });
      expect(findRouteNotice(view)).toHaveLength(0);

      // Switching to another plugin page resets the dismissed state.
      expect(driveNavigate).not.toBeNull();
      await act(async () => {
        driveNavigate!('/plugin-pages/other-plugin/0');
        await flushPromises();
      });
      expect(findRouteNotice(view)).toHaveLength(1);

      // Dismiss again and change the iframe src via a catalog update for the same plugin.
      await act(async () => {
        findRouteNotice(view)[0].findByType('button').props.onClick();
        await flushPromises();
      });
      expect(findRouteNotice(view)).toHaveLength(0);

      mocks.catalogState.plugins = [
        createPluginEntry({
          id: 'other-plugin',
          menus: [
            {
              menu: 'Other UI',
              path: '/v0/resource/plugins/other-plugin/other.html',
              description: '',
            },
          ],
        }),
      ];
      await act(async () => {
        view.update(
          <MemoryRouter initialEntries={['/plugin-pages/other-plugin/0']}>
            <RouteDriver />
            <Routes>
              <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
            </Routes>
          </MemoryRouter>
        );
        await flushPromises();
      });
      expect(view.root.findByType('iframe').props.src).toBe(
        'http://localhost:5173/v0/resource/plugins/other-plugin/other.html'
      );
      expect(findRouteNotice(view)).toHaveLength(1);
    });
  });

  describe('on-demand shim notice banner', () => {
    const findShimNotice = (view: ReactTestRenderer) =>
      view.root.findAll(
        (node) => node.type === 'div' && node.props['data-testid'] === 'plugin-shim-notice'
      );

    it('stays hidden by default on CPA >= v8.1.29, shows on undeclared_management_route and unsupported_response, navigates to /plugins, dismisses, and resets on plugin change', async () => {
      const sha = 'a'.repeat(64);
      const apiBase = 'http://localhost:5173/panel/api/v2/cpamp';
      const mountedIframes: HTMLIFrameElement[] = [];
      const workbuddy = createPluginEntry({
        id: 'workbuddy',
        runtimeGeneration: 2,
        artifactSha256: sha,
        menus: [
          { menu: 'Workbuddy UI', path: '/v0/resource/plugins/workbuddy/index.html', description: '' },
        ],
      });
      const otherPlugin = createPluginEntry({
        id: 'other-plugin',
        runtimeGeneration: 4,
        artifactSha256: 'b'.repeat(64),
        menus: [
          { menu: 'Other UI', path: '/v0/resource/plugins/other-plugin/index.html', description: '' },
        ],
      });

      mocks.catalogState.plugins = [workbuddy, otherPlugin];
      mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';

      const origRefreshCatalogCoalesced = usePluginCatalogStore.getState().refreshCatalogCoalesced;
      useAuthStore.setState({
        isAuthenticated: true,
        connectionStatus: 'connected',
        apiBase,
        managementKey: 'admin-key',
        supportsPlugin: true,
        sessionMode: 'manager_embedded',
      });
      usePluginCatalogStore.setState({
        status: 'loaded',
        scopeKey: buildPluginCatalogScopeKey('connected', apiBase, 'admin-key', true),
        pluginsEnabled: true,
        plugins: mocks.catalogState.plugins,
        refreshCatalogCoalesced: mocks.catalogState.refreshCatalogCoalesced,
      });

      const makeMockIframe = () => {
        const frameDoc = { nodeType: 9 } as unknown as Document;
        const frame = {
          isConnected: true,
          contentDocument: frameDoc,
          contentWindow: {
            get parent() {
              return globalThis.window;
            },
            document: frameDoc,
            location: {
              origin: 'http://localhost:5173',
              get pathname() {
                if (mocks.iframePathname instanceof Error) throw mocks.iframePathname;
                return mocks.iframePathname;
              },
            },
          },
        } as unknown as HTMLIFrameElement;
        mountedIframes.push(frame);
        return frame;
      };

      let driveNavigate: ((to: string) => void) | null = null;
      function RouteDriver() {
        driveNavigate = mocks.realUseNavigate ? mocks.realUseNavigate() : null;
        return null;
      }

      try {
        await act(async () => {
          renderer = create(
            <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
              <RouteDriver />
              <Routes>
                <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
              </Routes>
            </MemoryRouter>,
            {
              createNodeMock: (el) => (el.type === 'iframe' ? makeMockIframe() : null),
            }
          );
          await flushPromises();
        });
        const view = renderer!;

        // Hidden by default on CPA >= v8.1.29 (zero clutter for adapted plugins)
        expect(findShimNotice(view)).toHaveLength(0);

        const iframeWorkbuddy = mountedIframes[mountedIframes.length - 1];
        expect(isPluginHostBridgeRegistered(iframeWorkbuddy)).toBe(true);

        // Trigger undeclared_management_route via host facade
        await act(async () => {
          expect(
            window.__CPAMP_PLUGIN_HOST__?.reportShimNotice(
              iframeWorkbuddy.contentWindow,
              'undeclared_management_route'
            )
          ).toBe(true);
          await flushPromises();
        });

        const notices = findShimNotice(view);
        expect(notices).toHaveLength(1);
        const notice = notices[0];
        expect(notice.props['data-notice-kind']).toBe('undeclared_management_route');
        expect(notice.props.role).toBe('status');
        expect(String(notice.props.className)).toContain('warningBanner');
        expect(extractText(notice)).toContain('general or undeclared management request');

        // Clicking Manage Plugins navigates to /plugins
        const buttons = notice.findAllByType('button');
        expect(buttons).toHaveLength(2);
        await act(async () => {
          buttons.find((btn) => extractText(btn).includes('Manage Plugins'))?.props.onClick();
          await flushPromises();
        });
        expect(mocks.navigate).toHaveBeenCalledWith('/plugins');

        // Clicking Close dismisses the notice and keeps it dismissed on subsequent reports for the same page
        await act(async () => {
          buttons.find((btn) => extractText(btn).includes('Close'))?.props.onClick();
          await flushPromises();
        });
        expect(findShimNotice(view)).toHaveLength(0);

        await act(async () => {
          window.__CPAMP_PLUGIN_HOST__?.reportShimNotice(
            iframeWorkbuddy.contentWindow,
            'undeclared_management_route'
          );
          await flushPromises();
        });
        expect(findShimNotice(view)).toHaveLength(0);

        // Navigating to another plugin resets the notice & dismissed state
        mocks.iframePathname = '/v0/resource/plugins/other-plugin/index.html';
        expect(driveNavigate).not.toBeNull();
        await act(async () => {
          driveNavigate!('/plugin-pages/other-plugin/0');
          await flushPromises();
        });
        expect(findShimNotice(view)).toHaveLength(0);

        const iframeOther = mountedIframes[mountedIframes.length - 1];
        expect(iframeOther).not.toBe(iframeWorkbuddy);
        await act(async () => {
          expect(
            window.__CPAMP_PLUGIN_HOST__?.reportShimNotice(
              iframeOther.contentWindow,
              'unsupported_response'
            )
          ).toBe(true);
          await flushPromises();
        });
        const otherNotices = findShimNotice(view);
        expect(otherNotices).toHaveLength(1);
        expect(otherNotices[0].props['data-notice-kind']).toBe('unsupported_response');
        expect(extractText(otherNotices[0])).toContain(
          'binary, streaming, or non-UTF-8 content'
        );

        // Navigating back to workbuddy resets cleanly
        mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';
        await act(async () => {
          driveNavigate!('/plugin-pages/workbuddy/0');
          await flushPromises();
        });
        expect(findShimNotice(view)).toHaveLength(0);
      } finally {
        usePluginCatalogStore.setState({ refreshCatalogCoalesced: origRefreshCatalogCoalesced });
        usePluginCatalogStore.getState().reset();
        useAuthStore.setState({
          isAuthenticated: false,
          apiBase: '',
          managementKey: '',
          connectionStatus: 'disconnected',
          supportsPlugin: false,
          sessionMode: '',
        });
      }
    });

  it('binds a per-load channelToken on bridge creation and rotates it on reload and target change', async () => {
    mocks.catalogState.plugins = [
      createPluginEntry({
        id: 'workbuddy',
        menus: [
          {
            menu: 'Workbuddy UI',
            path: '/v0/resource/plugins/workbuddy/index.html',
            description: '',
          },
        ],
      }),
      createPluginEntry({
        id: 'other-plugin',
        menus: [
          {
            menu: 'Other UI',
            path: '/v0/resource/plugins/other-plugin/index.html',
            description: '',
          },
        ],
      }),
    ];
    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';

    let driveNavigate: ((to: string) => void) | null = null;
    function NavDriver() {
      const nav = mocks.realUseNavigate?.();
      driveNavigate = nav ?? null;
      return null;
    }

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
          <NavDriver />
          <Routes>
            <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
          </Routes>
        </MemoryRouter>,
        {
          createNodeMock: (element) =>
            element.type === 'iframe'
              ? {
                  contentWindow: {
                    location: {
                      get pathname() {
                        return mocks.iframePathname;
                      },
                    },
                  },
                }
              : null,
        }
      );
      await flushPromises();
    });

    expect(mocks.createBridge).toHaveBeenCalled();
    const readLastToken = () =>
      (
        mocks.createBridge.mock.calls[
          mocks.createBridge.mock.calls.length - 1
        ]?.[1] as PluginHostStyleOptions
      ).channelToken;
    const firstToken = readLastToken();
    expect(typeof firstToken).toBe('string');
    expect(firstToken!.length).toBeGreaterThanOrEqual(16);

    const iframe = renderer!.root.findByType('iframe');
    await act(async () => {
      iframe.props.onLoad();
      await flushPromises();
    });
    const secondToken = readLastToken();
    expect(typeof secondToken).toBe('string');
    expect(secondToken!.length).toBeGreaterThanOrEqual(16);
    expect(secondToken).not.toBe(firstToken);

    await act(async () => {
      iframe.props.onLoad();
      await flushPromises();
    });
    const thirdToken = readLastToken();
    expect(thirdToken).not.toBe(secondToken);

    mocks.iframePathname = '/v0/resource/plugins/other-plugin/index.html';
    await act(async () => {
      driveNavigate!('/plugin-pages/other-plugin/0');
      await flushPromises();
    });
    const nextTargetToken = readLastToken();
    expect(typeof nextTargetToken).toBe('string');
    expect(nextTargetToken!.length).toBeGreaterThanOrEqual(16);
    expect(nextTargetToken).not.toBe(thirdToken);
  });

  it('preserves channelToken when onLoad fires for the same pre-attached document, and rotates when a new document loads', async () => {
    mocks.catalogState.plugins = [
      createPluginEntry({
        id: 'workbuddy',
        menus: [
          {
            menu: 'Workbuddy UI',
            path: '/v0/resource/plugins/workbuddy/index.html',
            description: '',
          },
        ],
      }),
    ];
    mocks.iframePathname = '/v0/resource/plugins/workbuddy/index.html';

    let activeDoc: Record<string, unknown> = { id: 'doc-1' };
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugin-pages/workbuddy/0']}>
          <Routes>
            <Route path="/plugin-pages/:pluginId/:menuIndex" element={<PluginResourcePage />} />
          </Routes>
        </MemoryRouter>,
        {
          createNodeMock: (element) =>
            element.type === 'iframe'
              ? {
                  get contentDocument() {
                    return activeDoc;
                  },
                  contentWindow: {
                    get document() {
                      return activeDoc;
                    },
                    location: {
                      get pathname() {
                        return mocks.iframePathname;
                      },
                    },
                  },
                }
              : null,
        }
      );
      await flushPromises();
    });

    const initialBridgeCalls = mocks.createBridge.mock.calls.length;
    const firstToken = (
      mocks.createBridge.mock.calls[initialBridgeCalls - 1]?.[1] as PluginHostStyleOptions
    ).channelToken;
    expect(firstToken).toBeTruthy();

    const iframe = renderer!.root.findByType('iframe');
    await act(async () => {
      iframe.props.onLoad();
      await flushPromises();
    });
    expect(mocks.createBridge.mock.calls.length).toBe(initialBridgeCalls);

    activeDoc = { id: 'doc-2' };
    await act(async () => {
      iframe.props.onLoad();
      await flushPromises();
    });
    expect(mocks.createBridge.mock.calls.length).toBe(initialBridgeCalls + 1);
    const rotatedToken = (
      mocks.createBridge.mock.calls[mocks.createBridge.mock.calls.length - 1]?.[1] as PluginHostStyleOptions
    ).channelToken;
    expect(rotatedToken).not.toBe(firstToken);
  });
  });
});
