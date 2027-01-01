import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { useEffect, useSyncExternalStore, type ReactNode } from 'react';
import type * as ReactDomModule from 'react-dom';
import { MemoryRouter, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MainLayout } from './MainLayout';
import { acquireOverlayScrollLock } from '@/components/ui/overlayEscapeStack';
import { getPinnedNavStorageKey } from './navPreferences';
import type { CanonicalNavModel } from './navRegistry';
import type { PluginExtensionManifest, PluginListEntry } from '@/types';
import { STORAGE_KEY_SIDEBAR } from '@/utils/constants';
import { useHeaderRefresh, type HeaderRefreshHandler } from '@/hooks/useHeaderRefresh';
import { apiClient } from '@/services/api/client';

const catalogListeners = new Set<() => void>();
const notifyCatalog = () => {
  for (const listener of catalogListeners) {
    listener();
  }
};

const state = vi.hoisted(() => ({
  fetchConfig: vi.fn().mockResolvedValue({}),
  ensurePluginCatalogLoaded: vi.fn().mockResolvedValue(undefined),
  showNotification: vi.fn(),
  pluginCatalog: {
    pluginsEnabled: false,
    plugins: [] as PluginListEntry[],
    manifestsByPluginId: {} as Record<string, PluginExtensionManifest | null>,
  },
  monitoring: true,
  prices: true,
  monitoringReason: '',
  supportsPlugin: false,
  connectionStatus: 'disconnected',
  apiBase: '',
  isAuthenticated: true,
  lastGetRouteOrder: null as ((pathname: string) => number | null) | null,
  lastPageTransitionSuppressScroll: false,
  lastPageTransitionRender: null as ((location: { pathname: string; search: string; hash: string; state: unknown; key: string }) => ReactNode) | null,
}));
vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof ReactDomModule>('react-dom');
  return { ...actual, createPortal: (node: ReactNode) => node };
});
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: { label?: string }) =>
      options?.label ? `${key}:${options.label}` : key,
  }),
}));
vi.mock('@/stores', () => {
  const store = (selector: (s: object) => unknown = (value) => value) =>
    selector({
      connectionStatus: state.connectionStatus,
      supportsPlugin: state.supportsPlugin,
      apiBase: state.apiBase,
      isAuthenticated: state.isAuthenticated,
      config: {},
      fetchConfig: state.fetchConfig,
      clearCache: vi.fn(),
      logout: vi.fn(),
      theme: 'white',
      setTheme: vi.fn(),
      mode: 'full',
      setMode: vi.fn(),
      language: 'en',
      setLanguage: vi.fn(),
      showNotification: state.showNotification,
    });
  const usePluginCatalogStore = <T,>(
    selector: (
      catalog: typeof state.pluginCatalog & { ensureLoaded: typeof state.ensurePluginCatalogLoaded }
    ) => T
  ): T =>
    useSyncExternalStore(
      (listener) => {
        catalogListeners.add(listener);
        return () => catalogListeners.delete(listener);
      },
      () =>
        selector({
          ...state.pluginCatalog,
          ensureLoaded: state.ensurePluginCatalogLoaded,
        })
    );
  return {
    useAuthStore: Object.assign(store, { getState: () => state }),
    useConfigStore: store,
    useThemeStore: store,
    useVisualEffectsStore: store,
    useLanguageStore: store,
    useNotificationStore: store,
    usePluginCatalogStore,
  };
});
vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    requestMonitoringAvailable: state.monitoring,
    modelPricesAvailable: state.prices,
    reason: state.monitoringReason,
  }),
}));
vi.mock('@/router/MainRoutes', () => ({ MainRoutes: () => null }));
// Personal fork: these tests cover upstream's navigation behavior on upstream's own
// menu. The fork's menu is covered in personalNav.test.tsx.
vi.mock('./personalNav', () => ({
  personalizeNav: (model: CanonicalNavModel) => ({ ...model, topItems: [model.dashboardItem] }),
}));
vi.mock('@/components/common/PageTransition', () => ({
  PageTransition: ({
    getRouteOrder,
    suppressScroll,
    render,
  }: {
    getRouteOrder?: (pathname: string) => number | null;
    suppressScroll?: boolean;
    render?: (location: { pathname: string; search: string; hash: string; state: unknown; key: string }) => ReactNode;
  }) => {
    state.lastGetRouteOrder = getRouteOrder ?? null;
    state.lastPageTransitionSuppressScroll = Boolean(suppressScroll);
    state.lastPageTransitionRender = render ?? null;
    return null;
  },
}));
vi.mock('@/components/common/DatabaseMaintenanceBanner', () => ({
  DatabaseMaintenanceBanner: () => null,
}));
vi.mock('@/components/common/DatabaseMaintenanceContext', () => ({
  DatabaseMaintenanceProvider: ({ children }: { children: React.ReactNode }) => children,
}));

let renderer: ReactTestRenderer | undefined;
let navigate: ReturnType<typeof useNavigate>;
function Navigation() {
  const routerNavigate = useNavigate();
  useEffect(() => {
    navigate = routerNavigate;
  }, [routerNavigate]);
  return null;
}
function HeaderRefreshFixture({ handler }: { handler: HeaderRefreshHandler }) {
  useHeaderRefresh(handler);
  return null;
}
const memory = new Map<string, string>();
const windowListeners = new Map<string, Set<EventListener>>();
const focusedLabels: string[] = [];
let footerTriggerMounts = 0;
async function mount(
  path: string,
  hostRoutes = true,
  options: {
    enablePinnedNav?: boolean;
    routeBase?: string;
    basename?: string;
    headerRefresh?: HeaderRefreshHandler;
  } = {}
) {
  const routeBase = options.routeBase ?? '';
  const initialEntry = routeBase ? `${routeBase}${path === '/' ? '' : path}` : path;
  await act(async () => {
    renderer = create(
      <MemoryRouter basename={options.basename} initialEntries={[initialEntry]}>
        <Navigation />
        {options.headerRefresh && <HeaderRefreshFixture handler={options.headerRefresh} />}
        <MainLayout
          routeBase={routeBase}
          navigationBase={routeBase}
          enablePinnedNav={options.enablePinnedNav}
          renderRoute={hostRoutes ? () => undefined : undefined}
        />
      </MemoryRouter>,
      {
        createNodeMock: (element) => {
          if (element.type === 'button' || element.type === 'a') {
            const props = element.props as Record<string, unknown>;
            if (props['data-testid'] === 'license-notices-trigger') {
              footerTriggerMounts += 1;
            }
            const label = String(props['aria-label'] ?? props.href ?? element.type);
            return {
              focus: () => {
                focusedLabels.push(label);
              },
              contains: () => false,
            };
          }
          return null;
        },
      }
    );
  });
}
const section = (label: string) =>
  renderer!.root
    .findAllByType('button')
    .find((node) => node.props['aria-label'] === `nav.group_${label}`)!;
const maybeSection = (label: string) =>
  renderer!.root
    .findAllByType('button')
    .find((node) => node.props['aria-label'] === `nav.group_${label}`);
const pinButton = (action: 'pin_item' | 'unpin_item', itemLabel: string) =>
  renderer!.root
    .findAllByType('button')
    .find((node) => node.props['aria-label'] === `nav.${action}:${itemLabel}`);
const navLinks = () =>
  renderer!.root.findAllByType('a').filter((node) => node.props.className?.startsWith('nav-item'));

beforeEach(() => {
  memory.clear();
  windowListeners.clear();
  focusedLabels.length = 0;
  footerTriggerMounts = 0;
  catalogListeners.clear();
  state.fetchConfig.mockReset().mockResolvedValue({});
  state.showNotification.mockClear();
  state.ensurePluginCatalogLoaded.mockClear();
  state.ensurePluginCatalogLoaded.mockResolvedValue(undefined);
  state.pluginCatalog = {
    pluginsEnabled: false,
    plugins: [],
    manifestsByPluginId: {},
  };
  state.monitoring = true;
  state.prices = true;
  state.monitoringReason = '';
  state.supportsPlugin = false;
  state.connectionStatus = 'disconnected';
  state.apiBase = '';
  state.isAuthenticated = true;
  state.lastPageTransitionSuppressScroll = false;
  state.lastPageTransitionRender = null;
  state.lastGetRouteOrder = null;
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => memory.get(key) ?? null,
    setItem: (key: string, value: string) => memory.set(key, value),
  });
  vi.stubGlobal('document', {
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    activeElement: null,
    body: { style: { overflow: '' } },
    documentElement: { style: { overflow: '', setProperty: vi.fn(), removeProperty: vi.fn() } },
  });
  vi.stubGlobal('window', {
    location: { origin: 'http://localhost:5173' },
    innerHeight: 900,
    addEventListener: vi.fn((event: string, listener: EventListener) => {
      const set = windowListeners.get(event) ?? new Set<EventListener>();
      set.add(listener);
      windowListeners.set(event, set);
    }),
    removeEventListener: vi.fn((event: string, listener: EventListener) => {
      windowListeners.get(event)?.delete(listener);
    }),
    setTimeout,
    clearTimeout,
    matchMedia: () => ({ matches: false }),
  });
});
afterEach(async () => {
  if (renderer) await act(async () => renderer?.unmount());
  renderer = undefined;
  vi.unstubAllGlobals();
});

describe('MainLayout header refresh notifications', () => {
  const sessionA = { apiBase: 'https://cpa-a.test', managementKey: 'test-a-key' };
  const sessionB = { apiBase: 'https://cpa-b.test', managementKey: 'test-b-key' };
  const clickRefresh = (): Promise<void> =>
    renderer!.root
      .findAllByType('button')
      .find((node) => node.props['aria-label'] === 'header.refresh_all')!
      .props.onClick();

  beforeEach(() => {
    apiClient.setConfig(sessionA, { newSession: true });
    state.apiBase = sessionA.apiBase;
    state.connectionStatus = 'connected';
    state.supportsPlugin = true;
  });

  it.each([
    ['config', 'logout'],
    ['plugin catalog', 'same-credentials reconnect'],
    ['active page', 'A → B → A'],
  ])('ignores a batch with %s still pending across %s', async (lastTask, transition) => {
    // Test source targets ES2022; use an externally controlled promise for the last task.
    let finish!: () => void;
    const remaining = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const pageRefresh = vi.fn().mockResolvedValue(undefined);
    await mount('/system/runtime', true, { headerRefresh: pageRefresh });
    if (lastTask === 'config') {
      state.fetchConfig.mockImplementationOnce(async () => {
        await remaining;
        throw new Error('Config store reset during fetch');
      });
    } else if (lastTask === 'plugin catalog') {
      state.ensurePluginCatalogLoaded.mockReturnValueOnce(remaining);
      pageRefresh.mockRejectedValueOnce(new Error('old model failure'));
    } else {
      pageRefresh.mockReturnValueOnce(remaining);
    }

    let refresh!: Promise<void>;
    await act(async () => {
      refresh = clickRefresh();
    });
    expect(state.fetchConfig).toHaveBeenCalledWith(undefined, true);
    expect(state.ensurePluginCatalogLoaded).toHaveBeenCalledWith({ force: true });
    expect(pageRefresh).toHaveBeenCalledOnce();
    expect(state.showNotification).not.toHaveBeenCalled();

    if (transition === 'logout') {
      state.isAuthenticated = false;
      apiClient.setConfig({ apiBase: '', managementKey: '' }, { newSession: true });
    } else if (transition === 'same-credentials reconnect') {
      apiClient.setConfig(sessionA, { newSession: true });
    } else {
      apiClient.setConfig(sessionB);
      apiClient.setConfig(sessionA);
    }
    finish();
    await act(async () => {
      await refresh;
    });
    expect(state.showNotification).not.toHaveBeenCalled();
  });

  it('keeps current notifications and does not publish from a replaced layout instance', async () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => {
      finish = resolve;
    });
    await mount('/system/runtime', true, { headerRefresh: () => pending });
    let refresh!: Promise<void>;
    await act(async () => {
      refresh = clickRefresh();
    });
    await act(async () => {
      renderer?.unmount();
    });

    const pageRefresh = vi.fn().mockRejectedValueOnce(new Error('current failure'));
    await mount('/system/runtime', true, { headerRefresh: pageRefresh });
    await act(clickRefresh);
    expect(state.showNotification).toHaveBeenLastCalledWith(
      'notification.refresh_failed: current failure',
      'error'
    );
    await act(clickRefresh);
    expect(state.showNotification).toHaveBeenLastCalledWith('notification.data_refreshed', 'success');

    finish();
    await act(async () => {
      await refresh;
    });
    expect(state.showNotification).toHaveBeenCalledTimes(2);
  });
});

describe('original MainLayout console navigation', () => {
  it('releases the mobile focus trap and scroll lock when resizing to desktop', async () => {
    let onViewportChange: ((event: { matches: boolean }) => void) | undefined;
    const mobileViewport = {
      matches: true,
      addEventListener: vi.fn((_event: string, listener: (event: { matches: boolean }) => void) => {
        onViewportChange = listener;
      }),
      removeEventListener: vi.fn(),
    };
    vi.spyOn(window, 'matchMedia').mockReturnValue(mobileViewport as unknown as MediaQueryList);
    const previousFocus = { isConnected: true, focus: vi.fn() };
    Object.assign(document, { activeElement: previousFocus });
    await mount('/accounts');
    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    expect(document.body.style.overflow).toBe('hidden');
    expect(renderer!.root.findByType('aside').props.className.split(/\s+/)).toContain('open');
    const keyboardListener = vi
      .mocked(document.addEventListener)
      .mock.calls.find(([event]) => event === 'keydown')?.[1];
    mobileViewport.matches = false;
    await act(async () => onViewportChange?.({ matches: false }));
    expect(document.body.style.overflow).toBe('');
    expect(renderer!.root.findByType('aside').props.className.split(/\s+/)).not.toContain('open');
    expect(document.removeEventListener).toHaveBeenCalledWith('keydown', keyboardListener);
    expect(mobileViewport.removeEventListener).toHaveBeenCalledWith('change', onViewportChange);
    expect(previousFocus.focus).toHaveBeenCalledWith({ preventScroll: true });
  });

  it('coordinates mobile sidebar scroll lock with overlayEscapeStack without leaking overflow hidden', async () => {
    const mobileViewport = {
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    };
    vi.spyOn(window, 'matchMedia').mockReturnValue(mobileViewport as unknown as MediaQueryList);
    await mount('/accounts');

    // Sequence 1: sidebar opens -> modal acquires lock -> sidebar closes -> modal releases lock
    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    expect(document.body.style.overflow).toBe('hidden');
    expect(document.documentElement.style.overflow).toBe('hidden');

    const releaseModalA = acquireOverlayScrollLock('modal');
    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    expect(document.body.style.overflow).toBe('hidden');

    releaseModalA();
    expect(document.body.style.overflow).toBe('');
    expect(document.documentElement.style.overflow).toBe('');

    // Sequence 2: modal acquires lock -> sidebar opens -> modal releases lock -> sidebar closes
    const releaseModalB = acquireOverlayScrollLock('modal');
    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    releaseModalB();
    expect(document.body.style.overflow).toBe('hidden');

    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    expect(document.body.style.overflow).toBe('');
    expect(document.documentElement.style.overflow).toBe('');
  });

  it('opens only the current group and keeps dashboard directly reachable', async () => {
    await mount('/accounts');
    expect(section('resources').props['aria-expanded']).toBe(true);
    expect(section('system').props['aria-expanded']).toBe(false);
    expect(navLinks().map((node) => node.props.href)).toEqual([
      '/',
      '/accounts',
      '/ai-providers',
      '/oauth',
    ]);
    expect(
      renderer!.root
        .findAllByType('button')
        .filter((node) => node.props.title === 'header.refresh_all')
    ).toHaveLength(1);
  });

  it('persists group choices and opens the destination group after route navigation', async () => {
    await mount('/accounts');
    await act(async () => section('observe').props.onClick({}));
    expect(JSON.parse(memory.get(`${STORAGE_KEY_SIDEBAR}-sections`)!)).toMatchObject({
      resources: true,
      observe: true,
    });
    await act(async () => section('observe').props.onClick({}));
    expect(section('observe').props['aria-expanded']).toBe(false);
    await act(async () => navigate('/usage-analytics'));
    expect(section('observe').props['aria-expanded']).toBe(true);
    expect(
      navLinks()
        .filter((node) => node.props['aria-current'] === 'page')
        .map((node) => node.props.href)
    ).toEqual(['/usage-analytics']);
  });

  it('keeps an explicitly persisted collapsed section on initial load while opening a newly navigated destination section', async () => {
    const sectionsKey = `${STORAGE_KEY_SIDEBAR}-sections`;
    memory.set(sectionsKey, JSON.stringify({ resources: false }));
    await mount('/accounts');

    expect(section('resources').props['aria-expanded']).toBe(false);
    expect(JSON.parse(memory.get(sectionsKey)!)).toMatchObject({ resources: false });

    await act(async () => navigate('/usage-analytics'));
    expect(section('observe').props['aria-expanded']).toBe(true);
    expect(JSON.parse(memory.get(sectionsKey)!)).toMatchObject({
      resources: false,
      observe: true,
    });
  });

  it('keeps an explicitly persisted collapsed plugins section when plugin nav resolves asynchronously on initial load', async () => {
    state.connectionStatus = 'connected';
    state.supportsPlugin = true;
    const sectionsKey = `${STORAGE_KEY_SIDEBAR}-sections`;
    memory.set(sectionsKey, JSON.stringify({ plugins: false }));

    let resolvePlugins: (() => void) | undefined;
    const deferred = new Promise<void>((resolve) => {
      resolvePlugins = resolve;
    });
    state.ensurePluginCatalogLoaded.mockReturnValueOnce(deferred);

    await mount('/plugin-pages/demo-plugin');
    expect(state.ensurePluginCatalogLoaded).toHaveBeenCalledTimes(1);

    await act(async () => {
      state.pluginCatalog = {
        ...state.pluginCatalog,
        pluginsEnabled: true,
        plugins: [
          {
            id: 'demo-plugin',
            path: 'plugins/demo-plugin.so',
            configured: true,
            registered: true,
            enabled: true,
            effectiveEnabled: true,
            supportsOAuth: false,
            logo: '',
            configFields: [],
            menus: [
              {
                menu: 'Demo Plugin Nav',
                description: 'Demo page',
                path: '/v0/resource/plugins/demo-plugin/index.html',
              },
            ],
            metadata: {
              name: 'Demo Plugin',
              version: '1.0.0',
              author: 'router-for-me',
              githubRepository: 'router-for-me/demo-plugin',
              logo: '',
              configFields: [],
            },
          },
        ],
      };
      notifyCatalog();
      resolvePlugins?.();
      await Promise.resolve();
    });

    expect(section('plugins').props['aria-expanded']).toBe(false);
    expect(JSON.parse(memory.get(sectionsKey)!)).toMatchObject({ plugins: false });
  });

  it('persists desktop sidebar collapse and tolerates storage write failures', async () => {
    await mount('/accounts');
    const shell = () =>
      renderer!.root
        .findAllByType('div')
        .find((node) => String(node.props.className ?? '').includes('app-shell'))!;
    const hamburger = () => renderer!.root.findByProps({ className: 'hamburger-container' });

    expect(shell().props.className.split(/\s+/)).not.toContain('sidebar-is-collapsed');
    await act(async () => hamburger().props.onClick());
    expect(shell().props.className.split(/\s+/)).toContain('sidebar-is-collapsed');
    expect(memory.get(STORAGE_KEY_SIDEBAR)).toBe('true');

    vi.stubGlobal('localStorage', {
      getItem: () => memory.get(STORAGE_KEY_SIDEBAR) ?? null,
      setItem: () => {
        throw new Error('quota exceeded');
      },
    });
    await act(async () => hamburger().props.onClick());
    expect(shell().props.className.split(/\s+/)).not.toContain('sidebar-is-collapsed');
  });

  it('selects updates without marking the system overview current', async () => {
    await mount('/system/updates');
    expect(
      navLinks()
        .filter((node) => node.props['aria-current'] === 'page')
        .map((node) => node.props.href)
    ).toEqual(['/system/updates']);
    expect(navLinks().map((node) => node.props.href)).toEqual([
      '/',
      '/system',
      '/system/runtime',
      '/usage-maintenance',
      '/config',
      '/system/updates',
      '/logs',
    ]);
  });

  it('keeps monitoring and model pricing gates and hides the host-only key entry in Panel', async () => {
    state.monitoring = false;
    state.prices = false;
    await mount('/', false);
    const labels = renderer!.root.findAllByType('button').map((node) => node.props['aria-label']);
    expect(labels).not.toContain('nav.group_observe');
    expect(labels).not.toContain('nav.group_clients');
  });

  it('keeps the monitoring entry when only the collector is switched off', async () => {
    state.monitoring = false;
    state.prices = false;
    state.monitoringReason = 'monitoring_disabled';
    await mount('/monitoring');

    expect(navLinks().map((node) => node.props.href)).toContain('/monitoring');
    expect(
      renderer!.root
        .findAllByType('button')
        .map((node) => node.props['aria-label'])
    ).toContain('nav.group_observe');
  });

  it('shows the nested provider task after its existing parent breadcrumb', async () => {
    await mount('/ai-providers/openai/new/models');
    const breadcrumb = renderer!.root.findByProps({ className: 'app-breadcrumb' });
    expect(breadcrumb.findAllByType('span').map((node) => node.children.join(''))).toContain(
      'nav.provider_models'
    );
    expect(breadcrumb.findByType('a').props.href).toBe('/ai-providers');
  });
});

describe('Full Web pinned navigation (Option A multi-expand)', () => {
  it('keeps Panel Lite free of pin buttons and Pinned section', async () => {
    await mount('/accounts', false, { enablePinnedNav: false });
    expect(maybeSection('pinned')).toBeUndefined();
    expect(
      renderer!.root
        .findAllByType('button')
        .filter((node) => String(node.props.className ?? '').includes('nav-pin-button'))
    ).toHaveLength(0);
  });

  it('keeps hosted links at their original addresses with a router basename', async () => {
    await mount('/accounts', true, {
      enablePinnedNav: true,
      routeBase: '/console',
      basename: '/console',
    });
    const hrefs = navLinks().map((node) => node.props.href);
    expect(hrefs).toContain('/console');
    expect(hrefs).toContain('/console/accounts');
    expect(hrefs.some((href) => href.includes('/console/console'))).toBe(false);
  });

  it('pins items in order without navigating or fetching, hides empty source groups, and restores on unpin', async () => {
    await mount('/accounts', true, { enablePinnedNav: true, routeBase: '/console' });
    expect(maybeSection('pinned')).toBeUndefined();
    const initialFetchCalls = state.fetchConfig.mock.calls.length;
    const initialPluginCalls = state.ensurePluginCatalogLoaded.mock.calls.length;

    // Expand clients (single item: api-keys) alongside resources (Option A multi-expand)
    await act(async () => section('clients').props.onClick({}));
    expect(section('resources').props['aria-expanded']).toBe(true);
    expect(section('clients').props['aria-expanded']).toBe(true);

    // Pin Accounts first: Pinned appears & auto-expands, resources stays open, focus follows pin button
    focusedLabels.length = 0;
    await act(async () => pinButton('pin_item', 'nav.accounts')!.props.onClick());
    expect(section('pinned').props['aria-expanded']).toBe(true);
    expect(section('resources').props['aria-expanded']).toBe(true);
    expect(focusedLabels[focusedLabels.length - 1]).toBe('nav.unpin_item:nav.accounts');

    // Pin API Keys second: clients becomes empty and hides automatically
    await act(async () => pinButton('pin_item', 'nav.api_keys')!.props.onClick());
    expect(maybeSection('clients')).toBeUndefined();

    // Pinned children preserve chronological pin order, no duplicates in sidebar
    const pinnedContainer = renderer!.root.findByProps({ id: 'nav-pinned' });
    expect(pinnedContainer.findAllByType('a').map((node) => node.props.href)).toEqual([
      '/console/accounts',
      '/console/api-keys',
    ]);
    expect(navLinks().filter((node) => node.props.href === '/console/accounts')).toHaveLength(1);

    // Breadcrumb and canonical route transition order remain anchored to original groups
    const breadcrumb = renderer!.root.findByProps({ className: 'app-breadcrumb' });
    expect(breadcrumb.findAllByType('span').map((node) => node.children.join(''))).toContain(
      'nav.group_resources'
    );
    expect(breadcrumb.findAllByType('span').map((node) => node.children.join(''))).not.toContain(
      'nav.group_pinned'
    );
    const accountsOrder = state.lastGetRouteOrder!('/console/accounts');
    const apiKeysOrder = state.lastGetRouteOrder!('/console/api-keys');
    expect(accountsOrder).not.toBeNull();
    expect(apiKeysOrder).not.toBeNull();
    expect(accountsOrder!).toBeLessThan(apiKeysOrder!);

    // Persistence uses scoped key with version + ordered stable IDs only
    const scopedKey = getPinnedNavStorageKey('/console', 'fullweb');
    expect(JSON.parse(memory.get(scopedKey)!)).toEqual({
      version: 1,
      pinnedIds: ['resources.accounts', 'clients.api_keys'],
    });

    // Pinning triggers zero extra network calls
    expect(state.fetchConfig.mock.calls.length).toBe(initialFetchCalls);
    expect(state.ensurePluginCatalogLoaded.mock.calls.length).toBe(initialPluginCalls);

    // Unpin API Keys: clients group reappears, focus moves to remaining Pinned sibling
    focusedLabels.length = 0;
    await act(async () => pinButton('unpin_item', 'nav.api_keys')!.props.onClick());
    expect(maybeSection('clients')).toBeDefined();
    expect(focusedLabels[focusedLabels.length - 1]).toBe('nav.unpin_item:nav.accounts');

    // Unpin last item (Accounts): Pinned hides completely, focus restores onto Accounts pin button
    focusedLabels.length = 0;
    await act(async () => pinButton('unpin_item', 'nav.accounts')!.props.onClick());
    expect(maybeSection('pinned')).toBeUndefined();
    expect(focusedLabels[focusedLabels.length - 1]).toBe('nav.pin_item:nav.accounts');
    expect(JSON.parse(memory.get(scopedKey)!)).toEqual({ version: 1, pinnedIds: [] });
  });

  it('keeps canonical breadcrumb on nested drill-down routes when parent entry is pinned', async () => {
    const scopedKey = getPinnedNavStorageKey('/console', 'fullweb');
    memory.set(scopedKey, JSON.stringify({ version: 1, pinnedIds: ['resources.ai_providers'] }));
    await mount('/ai-providers/openai/new/models', true, {
      enablePinnedNav: true,
      routeBase: '/console',
    });

    expect(section('pinned').props['aria-expanded']).toBe(true);
    const breadcrumb = renderer!.root.findByProps({ className: 'app-breadcrumb' });
    const crumbText = breadcrumb.findAllByType('span').map((node) => node.children.join(''));
    expect(crumbText).toContain('nav.group_resources');
    expect(crumbText).toContain('nav.provider_models');
    expect(crumbText).not.toContain('nav.group_pinned');
  });

  it('highlights a manually collapsed section containing the active route and resets Pinned collapse after empty', async () => {
    await mount('/accounts', true, { enablePinnedNav: true, routeBase: '/console' });
    await act(async () => pinButton('pin_item', 'nav.accounts')!.props.onClick());
    expect(section('pinned').props.className).not.toContain('section-has-active');

    // Manually collapse Pinned while active route is inside it
    await act(async () => section('pinned').props.onClick({}));
    expect(section('pinned').props['aria-expanded']).toBe(false);
    expect(section('pinned').props.className).toContain('section-has-active');

    // Re-expand and unpin last item, then pin again -> Pinned opens automatically
    await act(async () => section('pinned').props.onClick({}));
    await act(async () => pinButton('unpin_item', 'nav.accounts')!.props.onClick());
    expect(maybeSection('pinned')).toBeUndefined();
    await act(async () => pinButton('pin_item', 'nav.accounts')!.props.onClick());
    expect(section('pinned').props['aria-expanded']).toBe(true);
  });

  it('closes the collapsed-sidebar flyout cleanly with focus restoration and syncs storage events', async () => {
    memory.set(STORAGE_KEY_SIDEBAR, 'true');
    await mount('/accounts', true, { enablePinnedNav: true, routeBase: '/console' });

    // Open flyout for single-item clients section
    await act(async () =>
      section('clients').props.onClick({
        currentTarget: { getBoundingClientRect: () => ({ top: 120, right: 54 }) },
      })
    );
    expect(renderer!.root.findAllByProps({ className: 'nav-flyout' })).toHaveLength(1);

    // Pin API Keys inside flyout -> clients vanishes, flyout closes cleanly, focus lands on Pinned toggle
    focusedLabels.length = 0;
    await act(async () => pinButton('pin_item', 'nav.api_keys')!.props.onClick());
    expect(renderer!.root.findAllByProps({ className: 'nav-flyout' })).toHaveLength(0);
    expect(maybeSection('clients')).toBeUndefined();
    expect(maybeSection('pinned')).toBeDefined();
    expect(focusedLabels[focusedLabels.length - 1]).toBe('nav.group_pinned');

    // Cross-tab storage event updates pinned state without polling
    const scopedKey = getPinnedNavStorageKey('/console', 'fullweb');
    const storageListeners = Array.from(windowListeners.get('storage') ?? []);
    await act(async () => {
      for (const listener of storageListeners) {
        listener({
          key: scopedKey,
          newValue: JSON.stringify({ version: 1, pinnedIds: ['system.logs'] }),
        } as StorageEvent);
      }
    });
    expect(maybeSection('clients')).toBeDefined();
    expect(maybeSection('pinned')).toBeDefined();
  });

  it('toggles mobile/touch pin edit mode cleanly and skips sticky focus restoration on pointer clicks', async () => {
    await mount('/accounts', true, { enablePinnedNav: true, routeBase: '/console' });
    const aside = () => renderer!.root.findByType('aside');
    const editToggle = () =>
      renderer!.root
        .findAllByType('button')
        .find((node) => node.props['aria-label'] === 'nav.manage_pinned_aria')!;

    expect(aside().props.className).not.toContain('pin-edit-mode');
    expect(editToggle().props['aria-pressed']).toBe(false);

    await act(async () => editToggle().props.onClick());
    expect(aside().props.className).toContain('pin-edit-mode');
    expect(editToggle().props['aria-pressed']).toBe(true);

    // Pointer click (detail: 1) pins item without leaving sticky focus on the moved pin button
    focusedLabels.length = 0;
    await act(async () => pinButton('pin_item', 'nav.accounts')!.props.onClick({ detail: 1 }));
    expect(focusedLabels).toHaveLength(0);
    expect(aside().props.className).toContain('pin-edit-mode');

    // Closing edit mode exits pin-edit-mode
    await act(async () => editToggle().props.onClick());
    expect(aside().props.className).not.toContain('pin-edit-mode');

    // Opening mobile drawer, enabling edit mode, then closing drawer auto-exits pin-edit-mode
    const mobileViewport = {
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    };
    vi.spyOn(window, 'matchMedia').mockReturnValue(mobileViewport as unknown as MediaQueryList);
    await act(async () =>
      renderer!.root.findByProps({ className: 'hamburger-container' }).props.onClick()
    );
    expect(aside().props.className.split(/\s+/)).toContain('open');
    await act(async () => editToggle().props.onClick());
    expect(aside().props.className.split(/\s+/)).toContain('pin-edit-mode');
    await act(async () =>
      renderer!.root.findByProps({ className: 'sidebar-backdrop visible' }).props.onClick()
    );
    expect(aside().props.className.split(/\s+/)).not.toContain('open');
    expect(aside().props.className.split(/\s+/)).not.toContain('pin-edit-mode');
  });

  it('resolves owned plugin sidebar icons, resets failed icon state when src changes, and marks transparent plugin shell only for nativeKit manifests', async () => {
    state.connectionStatus = 'connected';
    state.supportsPlugin = true;
    const demoPlugin: PluginListEntry = {
      id: 'demo-plugin',
      path: 'plugins/demo-plugin.so',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: false,
      logo: '/v0/resource/plugins/demo-plugin/broken.png',
      configFields: [],
      menus: [
        {
          menu: 'Demo Plugin Nav',
          description: 'Demo page',
          path: '/v0/resource/plugins/demo-plugin/index.html',
        },
      ],
      metadata: {
        name: 'Demo Plugin',
        version: '1.0.0',
        author: 'router-for-me',
        githubRepository: 'router-for-me/demo-plugin',
        logo: '',
        configFields: [],
      },
    };
    const legacyPlugin: PluginListEntry = {
      id: 'legacy-plugin',
      path: 'plugins/legacy-plugin.so',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: false,
      logo: '/v0/resource/plugins/demo-plugin/unowned-logo.png',
      configFields: [],
      menus: [
        {
          menu: 'Legacy Plugin Nav',
          description: 'Legacy page',
          path: '/v0/resource/plugins/legacy-plugin/index.html',
        },
      ],
      metadata: {
        name: 'Legacy Plugin',
        version: '1.0.0',
        author: 'router-for-me',
        githubRepository: 'router-for-me/legacy-plugin',
        logo: '',
        configFields: [],
      },
    };
    state.pluginCatalog = {
      pluginsEnabled: true,
      manifestsByPluginId: {
        'demo-plugin': {
          schemaVersion: 1,
          ui: { nativeKit: true },
        },
      },
      plugins: [demoPlugin, legacyPlugin],
    };

    await mount('/plugin-pages/demo-plugin/0', true, { routeBase: '/console' });

    const appShell = () =>
      renderer!.root
        .findAllByType('div')
        .find((node) => String(node.props.className ?? '').includes('app-shell'))!;
    expect(appShell().props.className.split(/\s+/)).toContain('plugin-resource-shell');
    expect(appShell().props.className.split(/\s+/)).toContain('plugin-resource-shell-transparent');

    // Cross-plugin logo on legacy-plugin is rejected, leaving only demo-plugin's <img>.
    const initialImgs = renderer!.root
      .findAllByType('img')
      .filter((img) => String(img.props.src ?? '').includes('/v0/resource/plugins/'));
    expect(initialImgs).toHaveLength(1);
    expect(initialImgs[0].props.src).toBe(
      'http://localhost:5173/v0/resource/plugins/demo-plugin/broken.png'
    );

    // Simulate image load failure -> falls back to default icon.
    await act(async () => {
      initialImgs[0].props.onError();
    });
    expect(
      renderer!.root
        .findAllByType('img')
        .filter((img) => String(img.props.src ?? '').includes('/v0/resource/plugins/'))
    ).toHaveLength(0);

    // Updating the plugin icon src resets failed state and renders the new image cleanly.
    await act(async () => {
      state.pluginCatalog = {
        ...state.pluginCatalog,
        plugins: [
          {
            ...demoPlugin,
            logo: '/v0/resource/plugins/demo-plugin/fixed.png',
          },
          legacyPlugin,
        ],
      };
      notifyCatalog();
    });
    const recoveredImgs = renderer!.root
      .findAllByType('img')
      .filter((img) => String(img.props.src ?? '').includes('/v0/resource/plugins/'));
    expect(recoveredImgs).toHaveLength(1);
    expect(recoveredImgs[0].props.src).toBe(
      'http://localhost:5173/v0/resource/plugins/demo-plugin/fixed.png'
    );

    // Navigating to legacy-plugin (no nativeKit) keeps plugin-resource-shell opaque.
    await act(async () => navigate('/console/plugin-pages/legacy-plugin/0'));
    expect(appShell().props.className.split(/\s+/)).toContain('plugin-resource-shell');
    expect(appShell().props.className.split(/\s+/)).not.toContain(
      'plugin-resource-shell-transparent'
    );
  });

  it('remounts AppFooter across distinct routes and logs viewport mode changes', async () => {
    await mount('/accounts', true);
    expect(footerTriggerMounts).toBe(1);

    // Distinct routes mount a fresh footer element.
    await act(async () => navigate('/ai-providers'));
    expect(footerTriggerMounts).toBe(2);

    // Same-route search updates keep the current footer mounted.
    await act(async () => navigate('/ai-providers?tab=codex'));
    expect(footerTriggerMounts).toBe(2);

    // Spellings of one route share the same footer key.
    await act(async () => navigate('/dashboard'));
    expect(footerTriggerMounts).toBe(3);
    await act(async () => navigate('/dashboard/'));
    expect(footerTriggerMounts).toBe(3);

    // Logs viewport-locked mode and scrollable log tabs use distinct footer keys.
    await act(async () => navigate('/logs'));
    expect(footerTriggerMounts).toBe(4);
    await act(async () => navigate('/logs?tab=errors'));
    expect(footerTriggerMounts).toBe(5);
    await act(async () => navigate('/logs?tab=settings'));
    expect(footerTriggerMounts).toBe(5);
  });

  it('wires NavSelectionHighlight frame and desktop HotRouteHost mutual exclusion with PageTransition', async () => {
    await mount('/accounts', true, { routeBase: '/console' });

    // Sidebar nav items sit inside NavSelectionHighlight with stable highlight keys.
    expect(renderer!.root.findAllByProps({ className: 'nav-highlight-frame' })).toHaveLength(1);
    expect(renderer!.root.findAllByProps({ className: 'nav-selection-highlight' })).toHaveLength(1);
    expect(
      navLinks().every((link) => typeof link.props['data-nav-highlight-key'] === 'string')
    ).toBe(true);

    // Desktop hot route (/accounts) mounts in HotRouteHost while PageTransition returns null & suppresses scroll.
    expect(state.lastPageTransitionSuppressScroll).toBe(true);
    expect(
      state.lastPageTransitionRender?.({
        pathname: '/console/accounts',
        search: '',
        hash: '',
        state: null,
        key: 'k1',
      })
    ).toBeNull();
    expect(
      renderer!.root.findByProps({ 'data-hot-route': '/accounts' }).props['data-hot-route-active']
    ).toBe('true');

    // Navigating to a non-hot route (/system) parks /accounts in HotRouteHost and hands off to PageTransition.
    await act(async () => navigate('/console/system'));
    expect(state.lastPageTransitionSuppressScroll).toBe(false);
    expect(
      state.lastPageTransitionRender?.({
        pathname: '/console/system',
        search: '',
        hash: '',
        state: null,
        key: 'k2',
      })
    ).not.toBeNull();
    expect(
      renderer!.root.findByProps({ 'data-hot-route': '/accounts' }).props['data-hot-route-active']
    ).toBe('false');
  });

  it('disables HotRouteHost on narrow/mobile viewports so PageTransition renders hot routes directly', async () => {
    vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) =>
        ({
          matches: query === '(max-width: 900px)',
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
        }) as unknown as MediaQueryList
    );
    await mount('/accounts', true, { routeBase: '/console' });

    expect(renderer!.root.findAllByProps({ className: 'hot-route-host' })).toHaveLength(0);
    expect(state.lastPageTransitionSuppressScroll).toBe(false);
    expect(
      state.lastPageTransitionRender?.({
        pathname: '/console/accounts',
        search: '',
        hash: '',
        state: null,
        key: 'k-mobile',
      })
    ).not.toBeNull();
  });
});
