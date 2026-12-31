if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      addEventListener: () => {},
      removeEventListener: () => {},
      getComputedStyle: () => ({ length: 0, item: () => '' }),
    },
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import { StrictMode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as PluginHostStyleModule from '@/features/plugins/pluginHostStyle';
import {
  PLUGIN_HOST_CONTEXT_MESSAGE,
  PLUGIN_REFRESH_BRIDGE_MESSAGE,
  PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
  PLUGIN_REQUEST_MESSAGE,
  type PluginHostStyleOptions,
} from '@/features/plugins/pluginHostStyle';
import {
  __resetPluginHostBridgeRegistryForTests,
  isPluginHostBridgeRegistered,
} from '@/features/plugins/pluginHostBridgeRegistry';
import type { AccountRow } from '@/features/accounts/model/accountRows';
import type * as StoresModule from '@/stores';
import {
  resolveAccountDetailPluginTabs,
  useAuthStore,
  usePluginCatalogStore,
  type AccountDetailPluginTab,
} from '@/stores';
import {
  buildPluginCatalogScopeKey,
  usePluginCatalogStore as useRealPluginCatalogStore,
} from '@/stores/usePluginCatalogStore';
import { pluginsApi } from '@/services/api/plugins';
import type {
  PluginExtensionManifest,
  PluginExtensionManifestFetchResult,
  PluginListEntry,
  PluginListResponse,
  VisualEffectsMode,
} from '@/types';
import { AccountPluginTab } from './AccountPluginTab';

const mocks = vi.hoisted(() => ({
  themeState: {
    resolvedTheme: 'light' as 'light' | 'dark',
  },
  visualEffectsState: {
    mode: 'full' as VisualEffectsMode,
  },
  authState: {
    sessionMode: 'manager_embedded' as 'manager_embedded' | 'external_panel' | '',
    apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
    connectionStatus: 'connected' as 'connected' | 'disconnected',
    supportsPlugin: true,
  },
  catalogState: {
    status: 'loaded' as 'idle' | 'loading' | 'loaded' | 'error' | 'revoked',
    pluginsEnabled: true,
    plugins: [
      {
        id: 'wb-plugin',
        effectiveEnabled: true,
        fused: false,
        runtimeGeneration: 2,
        artifactSha256: 'a'.repeat(64),
        managementRoutes: [{ method: 'GET', path: '/v0/management/plugins/wb-plugin/quota' }],
      },
    ] as PluginListEntry[],
    refreshCatalogCoalesced: vi.fn(
      async (): Promise<'ok' | 'revoked' | 'unavailable' | 'failed' | 'superseded'> => 'ok'
    ),
  },
  bridgeRefresh: vi.fn<(options?: Partial<PluginHostStyleOptions>) => boolean>(() => true),
  bridgeDisconnect: vi.fn(),
  createBridge: vi.fn(),
  useRealIntegration: false,
}));

vi.mock('@/stores', async (importOriginal) => {
  const actual = await importOriginal<typeof StoresModule>();
  const catalogHook = Object.assign(
    <T,>(selector: (state: unknown) => T) =>
      mocks.useRealIntegration
        ? actual.usePluginCatalogStore(selector as never)
        : selector(mocks.catalogState),
    {
      getState: () =>
        mocks.useRealIntegration ? actual.usePluginCatalogStore.getState() : mocks.catalogState,
      setState: actual.usePluginCatalogStore.setState,
      subscribe: actual.usePluginCatalogStore.subscribe,
    }
  );
  const authHook = Object.assign(
    <T,>(selector: (state: unknown) => T) =>
      mocks.useRealIntegration
        ? actual.useAuthStore(selector as never)
        : selector(mocks.authState),
    {
      getState: actual.useAuthStore.getState,
      setState: actual.useAuthStore.setState,
      subscribe: actual.useAuthStore.subscribe,
    }
  );
  return {
    ...actual,
    useThemeStore: <T,>(selector: (state: unknown) => T) =>
      mocks.useRealIntegration
        ? actual.useThemeStore(selector as never)
        : selector(mocks.themeState),
    useVisualEffectsStore: <T,>(selector: (state: unknown) => T) =>
      mocks.useRealIntegration
        ? actual.useVisualEffectsStore(selector as never)
        : selector(mocks.visualEffectsState),
    useAuthStore: authHook,
    usePluginCatalogStore: catalogHook,
  };
});

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    t: (key: string, options?: { defaultValue?: string }) => options?.defaultValue ?? key,
    i18n: {
      language: 'en',
      resolvedLanguage: 'en',
      dir: () => 'ltr',
    },
  }),
}));

vi.mock('@/features/plugins/pluginHostStyle', async (importOriginal) => {
  const actual = await importOriginal<typeof PluginHostStyleModule>();
  return {
    ...actual,
    createPluginHostStyleBridge: (iframe: HTMLIFrameElement, options: PluginHostStyleOptions) =>
      mocks.useRealIntegration
        ? actual.createPluginHostStyleBridge(iframe, options)
        : mocks.createBridge(iframe, options),
  };
});
const makePluginTab = (
  overrides: Partial<AccountDetailPluginTab> = {}
): AccountDetailPluginTab => ({
  fullTabId: 'plugin:wb-plugin:quota-tab',
  pluginId: 'wb-plugin',
  tabId: 'quota-tab',
  label: 'Workbuddy Quota',
  entryUrl: 'http://localhost:5173/v0/resource/plugins/wb-plugin/tabs/quota.html',
  order: 10,
  plugin: { id: 'wb-plugin' } as PluginListEntry,
  manifest: {
    schemaVersion: 1,
    ui: {
      nativeKit: true,
      shell: 'full-bleed',
    },
  },
  ...overrides,
});

const makeRow = (overrides: Partial<AccountRow> = {}): AccountRow =>
  ({
    key: 'wb-1.json',
    selectionKey: 'wb-1.json\u0000auth-wb-1',
    fileName: 'wb-1.json',
    accountLabel: 'wb@example.com',
    provider: 'wb',
    planType: 'pro',
    disabled: false,
    runtimeOnly: false,
    statusMessage: 'Active',
    authIndex: 'auth-wb-1',
    projectId: '',
    priority: 0,
    createdAtMs: null,
    updatedAtMs: null,
    authenticationAtMs: 0,
    availabilityBoundaryAtMs: 0,
    rawCredentialStatusSuperseded: false,
    quotaProvider: 'wb',
    quotaPluginId: 'wb-plugin',
    quota: {
      status: 'ok',
      remainingPercent: 80,
      usedPercent: 20,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: 'pro',
      source: 'plugin',
    },
    usage: {
      success: 0,
      failure: 0,
      successRate: 0,
      recentRequests: [],
    },
    inspection: null,
    raw: {
      name: 'wb-1.json',
      type: 'wb',
      provider: 'wb',
      authIndex: 'auth-wb-1',
      status: 'active',
    },
    subscriptionUntilMs: null,
    ...overrides,
  }) as AccountRow;

describe('AccountPluginTab', () => {
  let renderer: ReactTestRenderer | null = null;
  let lastBridgeOptions: PluginHostStyleOptions | null = null;
  let messageListeners: Array<(event: MessageEvent) => void> = [];
  let iframeWin: {
    readonly parent: unknown;
    document: unknown;
    location: { origin: string; pathname: string };
  };
  let iframeDoc: {
    nodeType: number;
    location: { pathname: string };
    documentElement: { scrollHeight: number };
    body: { scrollHeight: number };
  };
  let observerInstances: Array<{
    observe: (target: Element) => void;
    disconnect: () => void;
    trigger: () => void;
  }> = [];

  beforeEach(() => {
    lastBridgeOptions = null;
    messageListeners = [];
    observerInstances = [];
    mocks.themeState.resolvedTheme = 'light';
    mocks.visualEffectsState.mode = 'full';
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.authState.apiBase = 'http://localhost:5173/panel/api/v2/cpamp';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.catalogState.status = 'loaded';
    mocks.catalogState.pluginsEnabled = true;
    mocks.catalogState.plugins = [
      {
        id: 'wb-plugin',
        effectiveEnabled: true,
        fused: false,
        runtimeGeneration: 2,
        artifactSha256: 'a'.repeat(64),
        managementRoutes: [{ method: 'GET', path: '/v0/management/plugins/wb-plugin/quota' }],
      } as PluginListEntry,
    ];
    mocks.catalogState.refreshCatalogCoalesced.mockReset();
    mocks.catalogState.refreshCatalogCoalesced.mockResolvedValue('ok');
    __resetPluginHostBridgeRegistryForTests();

    iframeDoc = {
      nodeType: 9,
      location: { pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html' },
      documentElement: { scrollHeight: 480 },
      body: { scrollHeight: 480 },
    };
    iframeWin = {
      get parent() {
        return globalThis.window;
      },
      document: iframeDoc,
      location: {
        origin: 'http://localhost:5173',
        pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html',
      },
    };

    vi.stubGlobal('window', {
      location: { origin: 'http://localhost:5173' },
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      requestAnimationFrame: (cb: () => void) => {
        cb();
        return 1;
      },
      cancelAnimationFrame: vi.fn(),
      addEventListener: vi.fn((type: string, listener: (event: MessageEvent) => void) => {
        if (type === 'message') messageListeners.push(listener);
      }),
      removeEventListener: vi.fn((type: string, listener: (event: MessageEvent) => void) => {
        if (type === 'message') {
          messageListeners = messageListeners.filter((item) => item !== listener);
        }
      }),
      getComputedStyle: () => ({ length: 0, item: () => '' }),
    });

    vi.stubGlobal(
      'ResizeObserver',
      class MockResizeObserver {
        callback: () => void;
        observe = vi.fn();
        disconnect = vi.fn();
        constructor(callback: () => void) {
          this.callback = callback;
          observerInstances.push({
            observe: this.observe,
            disconnect: this.disconnect,
            trigger: () => this.callback(),
          });
        }
      }
    );

    mocks.bridgeRefresh.mockReset();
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
    mocks.useRealIntegration = false;
    vi.useRealTimers();
    if (renderer) {
      act(() => {
        renderer?.unmount();
      });
      renderer = null;
    }
    __resetPluginHostBridgeRegistryForTests();
    vi.unstubAllGlobals();
  });

  const emitMessage = (event: Partial<MessageEvent>) => {
    act(() => {
      for (const listener of [...messageListeners]) {
        listener({
          origin: 'http://localhost:5173',
          source: iframeWin,
          ...event,
        } as MessageEvent);
      }
    });
  };

  const renderTab = (
    overrides: Partial<{
      tab: AccountDetailPluginTab;
      row: AccountRow;
      onRefreshAccount: (selectionKey: string) => Promise<void> | void;
      onOpenNativeTab: (tab: 'overview' | 'quota' | 'models' | 'config' | 'diagnostics') => void;
      onStartReauth: (row: AccountRow) => void;
      onNotify: (tone: 'info' | 'success' | 'warning' | 'error', message: string) => void;
    }> = {}
  ) => {
    const props = {
      tab: makePluginTab(),
      row: makeRow(),
      apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
      onRefreshAccount: vi.fn(),
      onOpenNativeTab: vi.fn(),
      onStartReauth: vi.fn(),
      onNotify: vi.fn(),
      ...overrides,
    };

    act(() => {
      renderer = create(<AccountPluginTab {...props} />, {
        createNodeMock: (element) =>
          element.type === 'iframe'
            ? {
                contentWindow: iframeWin,
                contentDocument: iframeDoc,
              }
            : null,
      });
    });

    return { renderer: renderer!, props };
  };

  it('passes non-secret account context, fresh channelToken, and transparent surface when nativeKit is enabled', () => {
    const { renderer: view } = renderTab({
      row: makeRow({
        raw: {
          name: 'wb-1.json',
          type: 'wb',
          provider: 'wb',
          authIndex: 'auth-wb-1',
          status: 'active',
          access_token: 'super-secret-token',
          refresh_token: 'super-secret-refresh',
        },
      }),
    });

    const iframe = view.root.findByType('iframe');
    expect(iframe.props.src).toBe(
      'http://localhost:5173/v0/resource/plugins/wb-plugin/tabs/quota.html'
    );
    expect(iframe.props.referrerPolicy).toBe('no-referrer');
    expect(iframe.props.allow).toBe('clipboard-read; clipboard-write');
    expect(String(iframe.props.className)).toContain('frameNativeTransparent');
    expect(mocks.createBridge).not.toHaveBeenCalled();
    expect(lastBridgeOptions).toBeNull();

    act(() => {
      iframe.props.onLoad();
    });

    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    expect(typeof lastBridgeOptions?.isAllowedDocument).toBe('function');
    expect(
      lastBridgeOptions?.isAllowedDocument?.({
        contentWindow: iframeWin,
        contentDocument: iframeDoc,
      } as unknown as HTMLIFrameElement)
    ).toBe(true);
    expect(
      lastBridgeOptions?.isAllowedDocument?.({
        contentWindow: { location: { pathname: '/v0/resource/plugins/other/index.html' } },
        contentDocument: { location: { pathname: '/v0/resource/plugins/other/index.html' } },
      } as unknown as HTMLIFrameElement)
    ).toBe(false);
    expect(lastBridgeOptions).toMatchObject({
      surface: 'drawer-tab',
      shell: 'full-bleed',
      nativeKit: true,
      plugin: { id: 'wb-plugin', tabId: 'quota-tab' },
      account: {
        selectionKey: 'wb-1.json\u0000auth-wb-1',
        fileName: 'wb-1.json',
        authIndex: 'auth-wb-1',
        provider: 'wb',
        accountLabel: 'wb@example.com',
        status: 'active',
        disabled: false,
        runtimeOnly: false,
        quotaProvider: 'wb',
        quotaPluginId: 'wb-plugin',
      },
    });
    expect(typeof lastBridgeOptions?.channelToken).toBe('string');
    expect(lastBridgeOptions?.channelToken?.length).toBeGreaterThanOrEqual(16);
    expect(JSON.stringify(lastBridgeOptions?.account)).not.toContain('super-secret');
  });

  it('clamps ResizeObserver and cpamp:plugin-resize heights to [120, 4000] and disconnects old observers', () => {
    vi.useFakeTimers();
    const { renderer: view } = renderTab();
    const iframe = view.root.findByType('iframe');

    act(() => {
      iframe.props.onLoad();
    });

    expect(view.root.findByType('iframe').props.style).toMatchObject({ height: '480px' });
    expect(observerInstances).toHaveLength(1);

    iframeDoc.body.scrollHeight = 9999;
    iframeDoc.documentElement.scrollHeight = 9999;
    act(() => {
      observerInstances[0].trigger();
      vi.advanceTimersByTime(110);
    });
    expect(view.root.findByType('iframe').props.style).toMatchObject({ height: '4000px' });

    const token = lastBridgeOptions?.channelToken ?? '';
    emitMessage({
      data: {
        type: 'cpamp:plugin-resize',
        channelToken: token,
        height: 40,
      },
    });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(view.root.findByType('iframe').props.style).toMatchObject({ height: '120px' });

    // Unreadable (null) iframe pathname fails closed for cpamp:plugin-resize
    Object.defineProperty(iframeWin, 'location', {
      configurable: true,
      get() {
        throw new Error('SecurityError');
      },
    });
    Object.defineProperty(iframeDoc, 'location', {
      configurable: true,
      get() {
        throw new Error('SecurityError');
      },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-resize',
        channelToken: token,
        height: 900,
      },
    });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(view.root.findByType('iframe').props.style).toMatchObject({ height: '120px' });

    Object.defineProperty(iframeWin, 'location', {
      configurable: true,
      value: { pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html' },
    });
    Object.defineProperty(iframeDoc, 'location', {
      configurable: true,
      value: { pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html' },
    });
    // Wrong channelToken or origin is ignored
    emitMessage({
      origin: 'https://evil.example',
      data: { type: 'cpamp:plugin-resize', channelToken: token, height: 900 },
    });
    emitMessage({
      data: { type: 'cpamp:plugin-resize', channelToken: 'wrong-token', height: 900 },
    });
    act(() => {
      vi.advanceTimersByTime(110);
    });
    expect(view.root.findByType('iframe').props.style).toMatchObject({ height: '120px' });

    // Reloading disconnects the previous observer before creating a new one
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    expect(observerInstances[0].disconnect).toHaveBeenCalledTimes(1);
    expect(observerInstances).toHaveLength(2);
  });

  it('enforces all 4 security gates, allowlist, text sanitization, and cooldowns on cpamp:plugin-action', () => {
    vi.useFakeTimers();
    vi.setSystemTime(10_000);

    const { renderer: view, props } = renderTab();
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    const token = lastBridgeOptions?.channelToken ?? '';

    // Gate 1: origin mismatch
    emitMessage({
      origin: 'http://other.example',
      data: { type: 'cpamp:plugin-action', action: 'refresh-account', channelToken: token },
    });
    // Gate 2: source mismatch
    emitMessage({
      source: {} as Window,
      data: { type: 'cpamp:plugin-action', action: 'refresh-account', channelToken: token },
    });
    // Gate 3: channelToken or selectionKey mismatch
    emitMessage({
      data: { type: 'cpamp:plugin-action', action: 'refresh-account', channelToken: 'bad' },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: token,
        selectionKey: 'other-account.json\u0000auth-2',
      },
    });
    expect(props.onRefreshAccount).not.toHaveBeenCalled();

    // Gate 4: navigated outside plugin resource path
    iframeWin.location.pathname = '/v0/resource/plugins/other-plugin/tabs/quota.html';
    emitMessage({
      data: { type: 'cpamp:plugin-action', action: 'refresh-account', channelToken: token },
    });
    expect(props.onRefreshAccount).not.toHaveBeenCalled();

    // Gate 4: fail closed if reading iframe location throws
    Object.defineProperty(iframeWin, 'location', {
      configurable: true,
      get() {
        throw new Error('SecurityError');
      },
    });
    emitMessage({
      data: { type: 'cpamp:plugin-action', action: 'open-tab', tab: 'quota', channelToken: token },
    });
    expect(props.onOpenNativeTab).not.toHaveBeenCalled();

    // Restore owned pathname
    Object.defineProperty(iframeWin, 'location', {
      configurable: true,
      value: { pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html' },
    });

    // Reject disallowed action and disallowed tab
    emitMessage({
      data: { type: 'cpamp:plugin-action', action: 'delete-account', channelToken: token },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'open-tab',
        tab: 'plugin:other:tab',
        channelToken: token,
      },
    });
    expect(props.onOpenNativeTab).not.toHaveBeenCalled();

    // Gate 3 strictly requires matching string selectionKey (omitted and null rejected)
    emitMessage({
      data: { type: 'cpamp:plugin-action', action: 'refresh-account', channelToken: token },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: token,
        selectionKey: null,
      },
    });
    expect(props.onRefreshAccount).not.toHaveBeenCalled();

    // Allowed refresh-account + 1500ms cooldown
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onRefreshAccount).toHaveBeenCalledTimes(1);
    expect(props.onRefreshAccount).toHaveBeenCalledWith('wb-1.json\u0000auth-wb-1');

    vi.setSystemTime(11_600);
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onRefreshAccount).toHaveBeenCalledTimes(2);

    // Allowed notify: validates tone, strips HTML tags/entities, caps length, enforces 2000ms cooldown
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'notify',
        tone: 'bad-tone',
        message: 'Hello',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onNotify).not.toHaveBeenCalled();

    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'notify',
        tone: 'success',
        message: '\u0000\u202eSynced &amp; ready\nnow',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'notify',
        tone: 'info',
        message: 'Duplicate within cooldown',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onNotify).toHaveBeenCalledTimes(1);
    expect(props.onNotify).toHaveBeenCalledWith('success', 'Synced & readynow');

    // Allowed open-tab + 500ms cooldown
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'open-tab',
        tab: 'quota',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'open-tab',
        tab: 'overview',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onOpenNativeTab).toHaveBeenCalledTimes(1);
    expect(props.onOpenNativeTab).toHaveBeenCalledWith('quota');

    vi.setSystemTime(12_150);
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'open-tab',
        tab: 'overview',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onOpenNativeTab).toHaveBeenCalledTimes(2);
    expect(props.onOpenNativeTab).toHaveBeenLastCalledWith('overview');

    // Allowed start-reauth + 2000ms cooldown
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'start-reauth',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'start-reauth',
        channelToken: token,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onStartReauth).toHaveBeenCalledTimes(1);
    expect(props.onStartReauth).toHaveBeenCalledWith(props.row);
  });

  it('shows EmptyState on error and generates a fresh channelToken on Retry', () => {
    const { renderer: view } = renderTab();
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    const firstToken = lastBridgeOptions?.channelToken;

    act(() => {
      view.root.findByType('iframe').props.onError();
    });

    const retryBtn = view.root.findByType('button');
    expect(view.root.findByProps({ 'data-account-plugin-tab-state': 'error' })).toBeTruthy();

    act(() => {
      retryBtn.props.onClick();
    });
    const reloadedIframe = view.root.findByType('iframe');
    act(() => {
      reloadedIframe.props.onLoad();
    });

    const secondToken = lastBridgeOptions?.channelToken;
    expect(typeof secondToken).toBe('string');
    expect(secondToken).not.toBe(firstToken);
  });

  it('rejects unsafe external entryUrl with an EmptyState without rendering an iframe', () => {
    const { renderer: view } = renderTab({
      tab: makePluginTab({ entryUrl: 'https://evil.example/tab.html' }),
    });
    expect(view.root.findAllByType('iframe')).toHaveLength(0);
    expect(view.root.findByProps({ 'data-account-plugin-tab-state': 'error' })).toBeTruthy();
  });

  it('does not send channelToken or account context to about:blank before verified load and blocks unowned navigation', () => {
    iframeWin.location.pathname = 'about:blank';
    iframeDoc.location.pathname = 'about:blank';
    const { renderer: view, props } = renderTab();
    expect(mocks.createBridge).not.toHaveBeenCalled();
    expect(lastBridgeOptions).toBeNull();

    // Even if onLoad fires while pathname is still about:blank, bridge must not be created
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    expect(mocks.createBridge).not.toHaveBeenCalled();
    expect(lastBridgeOptions).toBeNull();
    expect(view.root.findByProps({ 'data-account-plugin-tab-state': 'error' })).toBeTruthy();

    // Recover via Retry once owned document loads, then navigate same-origin to another plugin
    iframeWin.location.pathname = '/v0/resource/plugins/wb-plugin/tabs/quota.html';
    iframeDoc.location.pathname = '/v0/resource/plugins/wb-plugin/tabs/quota.html';
    act(() => {
      view.root.findByType('button').props.onClick();
    });
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    const initialToken = lastBridgeOptions?.channelToken ?? '';
    expect(initialToken).not.toBe('');
    expect(observerInstances).toHaveLength(1);

    // Same-origin navigation to another plugin disconnects bridge/observer and rejects messages
    iframeWin.location.pathname = '/v0/resource/plugins/other/index.html';
    iframeDoc.location.pathname = '/v0/resource/plugins/other/index.html';
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    expect(mocks.bridgeDisconnect).toHaveBeenCalled();
    expect(observerInstances[0].disconnect).toHaveBeenCalled();
    expect(mocks.createBridge).toHaveBeenCalledTimes(1);
    expect(view.root.findByProps({ 'data-account-plugin-tab-state': 'error' })).toBeTruthy();

    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: initialToken,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onRefreshAccount).not.toHaveBeenCalled();
  });

  it('rotates channelToken on reload so the prior document token cannot be replayed and passes explicit nativeKit/shell on manifest removal', () => {
    const { renderer: view, props } = renderTab();
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    const firstToken = lastBridgeOptions?.channelToken ?? '';
    expect(firstToken.length).toBeGreaterThanOrEqual(16);

    // Manifest drops nativeKit/shell -> refresh receives explicit undefined to revoke native UI
    act(() => {
      view.update(
        <AccountPluginTab
          {...props}
          tab={makePluginTab({
            manifest: { schemaVersion: 1 },
          })}
        />
      );
    });
    expect(mocks.bridgeRefresh).toHaveBeenCalledWith(
      expect.objectContaining({
        nativeKit: undefined,
        shell: undefined,
      })
    );

    // Reloading the owned document generates a fresh channelToken and invalidates the old one
    act(() => {
      view.root.findByType('iframe').props.onLoad();
    });
    const secondToken = lastBridgeOptions?.channelToken ?? '';
    expect(secondToken).not.toBe('');
    expect(secondToken).not.toBe(firstToken);

    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: firstToken,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onRefreshAccount).not.toHaveBeenCalled();

    emitMessage({
      data: {
        type: 'cpamp:plugin-action',
        action: 'refresh-account',
        channelToken: secondToken,
        selectionKey: props.row.selectionKey,
      },
    });
    expect(props.onRefreshAccount).toHaveBeenCalledTimes(1);
  });

  it('uses solid opaque var(--app-surface-strong) as default frame background and transparent only when nativeKit is active', async () => {
    const stylesheetUrl = new URL('./AccountPluginTab.module.scss', import.meta.url);
    // apps/web/tsconfig.json targets browser globals without @types/node, so static `import 'node:fs'` fails tsc.
    const nodeFsSpecifier = 'node:fs';
    const { readFileSync } = (await import(nodeFsSpecifier)) as {
      readFileSync: (path: URL, encoding: 'utf8') => string;
    };
    const scssSource = readFileSync(stylesheetUrl, 'utf8');
    expect(scssSource).toMatch(/\.frame\s*\{[^}]*background:\s*var\(--app-surface-strong\)/);
    expect(scssSource).toMatch(/\.frameNativeTransparent\s*\{[^}]*background:\s*transparent/);
    const { renderer: plainView } = renderTab({
      tab: makePluginTab({
        manifest: { schemaVersion: 1 },
      }),
    });
    const plainIframe = plainView.root.findByType('iframe');
    expect(String(plainIframe.props.className)).not.toContain('frameNativeTransparent');
  });

  it('wires live bridge context, StrictMode registration, in-place generation updates, and channelToken preservation', async () => {
    const mountedIframes: HTMLIFrameElement[] = [];
    const props = {
      tab: makePluginTab(),
      row: makeRow(),
      apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
      onRefreshAccount: vi.fn(),
      onOpenNativeTab: vi.fn(),
      onStartReauth: vi.fn(),
      onNotify: vi.fn(),
    };
    const storageMap = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => storageMap.get(k) ?? null,
      setItem: (k: string, v: string) => {
        storageMap.set(k, String(v));
      },
      removeItem: (k: string) => {
        storageMap.delete(k);
      },
      clear: () => {
        storageMap.clear();
      },
    });
    const origRefreshCatalogCoalesced =
      useRealPluginCatalogStore.getState().refreshCatalogCoalesced;
    useAuthStore.setState({
      isAuthenticated: true,
      connectionStatus: 'connected',
      apiBase: 'http://localhost:5173/panel/api/v2/cpamp',
      managementKey: '',
      supportsPlugin: true,
      sessionMode: 'manager_embedded',
    });
    useRealPluginCatalogStore.setState({
      status: 'loaded',
      scopeKey: buildPluginCatalogScopeKey(
        'connected',
        'http://localhost:5173/panel/api/v2/cpamp',
        '',
        true
      ),
      pluginsEnabled: true,
      plugins: mocks.catalogState.plugins,
      refreshCatalogCoalesced: mocks.catalogState.refreshCatalogCoalesced,
    });

    try {

    act(() => {
      renderer = create(
        <StrictMode>
          <AccountPluginTab {...props} />
        </StrictMode>,
        {
          createNodeMock: (element) => {
            if (element.type !== 'iframe') return null;
            const frame = {
              isConnected: true,
              contentWindow: iframeWin,
              contentDocument: iframeDoc,
            } as unknown as HTMLIFrameElement;
            mountedIframes.push(frame);
            return frame;
          },
        }
      );
    });

    const activeIframe = mountedIframes[mountedIframes.length - 1];
    expect(isPluginHostBridgeRegistered(activeIframe)).toBe(true);

    act(() => {
      renderer!.root.findByType('iframe').props.onLoad();
    });
    const initialToken = lastBridgeOptions?.channelToken ?? '';
    expect(initialToken.length).toBeGreaterThanOrEqual(16);
    expect(lastBridgeOptions?.bridge).toMatchObject({
      version: 1,
      mode: 'full-web',
      pluginId: 'wb-plugin',
      runtimeGeneration: 2,
      managementBase: '/panel/api/v2/cpamp/v8/management',
      pluginRouteBase: '/panel/api/v2/cpamp/v8/management/plugin-routes/wb-plugin',
    });

    // Live generation update refreshes bridge in place while preserving active channelToken
    mocks.catalogState.plugins = [
      {
        id: 'wb-plugin',
        effectiveEnabled: true,
        fused: false,
        runtimeGeneration: 3,
        artifactSha256: 'b'.repeat(64),
        managementRoutes: [{ method: 'GET', path: '/v0/management/plugins/wb-plugin/quota' }],
      } as PluginListEntry,
    ];
    useRealPluginCatalogStore.setState({ plugins: mocks.catalogState.plugins });
    act(() => {
      renderer!.update(
        <StrictMode>
          <AccountPluginTab {...props} />
        </StrictMode>
      );
    });
    expect(isPluginHostBridgeRegistered(activeIframe)).toBe(true);
    expect(lastBridgeOptions?.channelToken).toBe(initialToken);
    expect(lastBridgeOptions?.bridge?.runtimeGeneration).toBe(3);
    await lastBridgeOptions?.onRefreshBridge?.(
      { observedGeneration: 2 },
      activeIframe.contentWindow!
    );
    expect(mocks.catalogState.refreshCatalogCoalesced).toHaveBeenCalledTimes(1);

    // Revocation cleanly unregisters iframe and clears bridge snapshot
    mocks.catalogState.status = 'revoked';
    act(() => {
      renderer!.update(
        <StrictMode>
          <AccountPluginTab {...props} />
        </StrictMode>
      );
    });
    expect(isPluginHostBridgeRegistered(activeIframe)).toBe(false);
    expect(lastBridgeOptions?.bridge).toBeNull();
    } finally {
      useRealPluginCatalogStore.setState({ refreshCatalogCoalesced: origRefreshCatalogCoalesced });
      useRealPluginCatalogStore.getState().reset();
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

  it('real parent integration: preserves mount & channelToken during same-artifact generation refresh, and remounts with rotated token & deterministic abort when artifactSha256 changes', async () => {
    mocks.useRealIntegration = true;
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-18T12:00:00.000Z'));

    const storageMap = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => storageMap.get(k) ?? null,
      setItem: (k: string, v: string) => {
        storageMap.set(k, String(v));
      },
      removeItem: (k: string) => {
        storageMap.delete(k);
      },
      clear: () => {
        storageMap.clear();
      },
    });

    const hostDocAttrs = new Map<string, string>();
    const hostDocElement = {
      getAttribute: (name: string) => hostDocAttrs.get(name) ?? null,
      setAttribute: (name: string, val: string) => {
        hostDocAttrs.set(name, val);
      },
      removeAttribute: (name: string) => {
        hostDocAttrs.delete(name);
      },
      style: {},
    };
    vi.stubGlobal('document', {
      documentElement: hostDocElement,
      querySelector: () => null,
    });
    vi.stubGlobal(
      'MutationObserver',
      class MockMutationObserver {
        observe() {}
        disconnect() {}
      }
    );

    const winListeners = new Map<string, Set<EventListener>>();
    const hostWin = {
      location: {
        origin: 'http://localhost:5173',
        href: 'http://localhost:5173/panel/accounts',
      },
      document: globalThis.document,
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
      requestAnimationFrame: (cb: () => void) => {
        cb();
        return 1;
      },
      cancelAnimationFrame: vi.fn(),
      addEventListener: (type: string, listener: EventListener) => {
        const set = winListeners.get(type) ?? new Set<EventListener>();
        set.add(listener);
        winListeners.set(type, set);
      },
      removeEventListener: (type: string, listener: EventListener) => {
        winListeners.get(type)?.delete(listener);
      },
      dispatchEvent: (event: Event) => {
        for (const listener of Array.from(winListeners.get(event.type) ?? [])) {
          listener(event);
        }
        return true;
      },
      getComputedStyle: () => ({ length: 0, item: () => '', getPropertyValue: () => '' }),
    };
    vi.stubGlobal('window', hostWin);

    const shaA = 'a'.repeat(64);
    const shaB = 'b'.repeat(64);
    const apiBase = 'http://localhost:5173/panel/api/v2/cpamp';
    const drawerManifest: PluginExtensionManifest = {
      schemaVersion: 1,
      ui: { nativeKit: true, shell: 'full-bleed' },
      drawerTabs: [
        {
          id: 'quota-tab',
          target: 'account-detail',
          providers: ['wb'],
          label: { en: 'Workbuddy Quota' },
          entry: '/v0/resource/plugins/wb-plugin/tabs/quota.html',
          order: 10,
        },
      ],
    };

    const makeCatalogPlugin = (gen: number, sha: string): PluginListEntry => ({
      id: 'wb-plugin',
      path: 'plugins/wb-plugin.so',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      fused: false,
      supportsOAuth: true,
      oauthProviders: ['wb'],
      logo: '',
      configFields: [],
      menus: [],
      runtimeGeneration: gen,
      artifactSha256: sha,
      managementRoutes: [
        { method: 'GET', path: '/v0/management/cpamp-ext/wb-plugin/manifest' },
        { method: 'GET', path: '/v0/management/plugins/wb-plugin/quota' },
      ],
      metadata: { name: 'WB', version: '1.0.0', author: 'a', githubRepository: '', logo: '', configFields: [] },
    });

    const listSpy = vi.spyOn(pluginsApi, 'list');
    const manifestSpy = vi.spyOn(pluginsApi, 'getExtensionManifest');

    const flushMicrotasks = async () => {
      for (let i = 0; i < 6; i += 1) {
        await Promise.resolve();
      }
    };

    interface IntegrationFrameRecord {
      iframe: HTMLIFrameElement;
      contentWindow: Window;
      postMessage: ReturnType<typeof vi.fn>;
    }
    const createdFrames: IntegrationFrameRecord[] = [];

    const makeIntegrationIframe = (): HTMLIFrameElement => {
      const postMessage = vi.fn();
      const styleMap = new Map<string, string>();
      const attrMap = new Map<string, string>();
      const iframeDocElement = {
        scrollHeight: 480,
        dataset: {} as Record<string, string>,
        style: {
          setProperty: (k: string, v: string) => styleMap.set(k, v),
          removeProperty: (k: string) => styleMap.delete(k),
          getPropertyValue: (k: string) => styleMap.get(k) ?? '',
        },
        setAttribute: (k: string, v: string) => attrMap.set(k, v),
        getAttribute: (k: string) => attrMap.get(k) ?? null,
        removeAttribute: (k: string) => attrMap.delete(k),
      };
      const iframeDoc = {
        nodeType: 9,
        location: { pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html' },
        documentElement: iframeDocElement,
        body: { scrollHeight: 480 },
        head: { querySelector: () => null, appendChild: vi.fn() },
        getElementById: () => null,
        querySelector: () => null,
        createElement: () => ({ id: '', textContent: '', remove: vi.fn() }),
      };
      const frameListeners = new Map<string, Set<EventListener>>();
      const win = {
        parent: hostWin,
        location: {
          origin: 'http://localhost:5173',
          pathname: '/v0/resource/plugins/wb-plugin/tabs/quota.html',
        },
        document: iframeDoc,
        postMessage,
        addEventListener: (type: string, listener: EventListener) => {
          const set = frameListeners.get(type) ?? new Set<EventListener>();
          set.add(listener);
          frameListeners.set(type, set);
        },
        removeEventListener: (type: string, listener: EventListener) => {
          frameListeners.get(type)?.delete(listener);
        },
      } as unknown as Window;
      const iframe = {
        isConnected: true,
        contentWindow: win,
        contentDocument: iframeDoc,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      } as unknown as HTMLIFrameElement;
      createdFrames.push({ iframe, contentWindow: win, postMessage });
      return iframe;
    };

    const dispatchFrameMessage = (sourceWin: Window, data: unknown) => {
      for (const listener of Array.from(winListeners.get('message') ?? [])) {
        listener({
          type: 'message',
          origin: 'http://localhost:5173',
          source: sourceWin,
          data,
        } as unknown as MessageEvent);
      }
    };

    function RealDrawerHost({ row }: { row: AccountRow }) {
      const pluginsEnabled = usePluginCatalogStore((s) => s.pluginsEnabled);
      const plugins = usePluginCatalogStore((s) => s.plugins);
      const manifestsByPluginId = usePluginCatalogStore((s) => s.manifestsByPluginId);
      const tabs = resolveAccountDetailPluginTabs(
        { pluginsEnabled, plugins, manifestsByPluginId },
        {
          provider: row.provider,
          quotaProvider: row.quotaProvider,
          quotaPluginId: row.quotaPluginId,
        },
        'en',
        apiBase
      );
      const matched = tabs.find((candidate) => candidate.fullTabId === 'plugin:wb-plugin:quota-tab');
      if (!matched) {
        return <div data-testid="drawer-loading">loading</div>;
      }
      return (
        <AccountPluginTab
          key={`${matched.pluginId}:${matched.tabId}:${row.selectionKey}`}
          tab={matched}
          row={row}
          apiBase={apiBase}
          onRefreshAccount={vi.fn()}
          onOpenNativeTab={vi.fn()}
          onStartReauth={vi.fn()}
          onNotify={vi.fn()}
        />
      );
    }

    try {
      __resetPluginHostBridgeRegistryForTests();
      usePluginCatalogStore.getState().reset();
      useAuthStore.setState({
        isAuthenticated: true,
        apiBase,
        managementKey: 'real-admin-key',
        rememberPassword: false,
        connectionStatus: 'connected',
        connectionError: null,
        supportsPlugin: true,
        sessionMode: 'manager_embedded',
        serverVersion: 'v8.1.30',
      });

      // Initial load: gen 1 + shaA
      listSpy.mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [makeCatalogPlugin(1, shaA)],
      });
      manifestSpy.mockResolvedValueOnce({ status: 'ok', manifest: drawerManifest });
      await usePluginCatalogStore.getState().ensureLoaded({ force: true });

      const row = makeRow();
      await act(async () => {
        renderer = create(<RealDrawerHost row={row} />, {
          createNodeMock: (el) => (el.type === 'iframe' ? makeIntegrationIframe() : null),
        });
        await flushMicrotasks();
      });

      expect(createdFrames).toHaveLength(1);
      const frame1 = createdFrames[0];
      expect(isPluginHostBridgeRegistered(frame1.iframe)).toBe(true);

      await act(async () => {
        renderer!.root.findByType('iframe').props.onLoad();
        await flushMicrotasks();
      });

      const initialContextMsg = frame1.postMessage.mock.calls
        .map(([msg]) => msg)
        .find((msg) => msg?.type === PLUGIN_HOST_CONTEXT_MESSAGE && msg?.bridge);
      expect(initialContextMsg).toBeDefined();
      const token1 = initialContextMsg.channelToken as string;
      expect(token1.length).toBeGreaterThanOrEqual(16);
      expect(initialContextMsg.bridge.runtimeGeneration).toBe(1);
      expect(initialContextMsg.bridge.artifactSha256).toBe(shaA);

      // (a) Same-artifact generation refresh (gen 1 -> gen 2, SAME shaA) with DELAYED manifest fetch:
      // AccountPluginTab stays mounted, preserves channelToken, and delivers correlated updated result!
      let resolveGen2Manifest!: (res: PluginExtensionManifestFetchResult) => void;
      listSpy.mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [makeCatalogPlugin(2, shaA)],
      } satisfies PluginListResponse);
      manifestSpy.mockImplementationOnce(
        () =>
          new Promise<PluginExtensionManifestFetchResult>((resolve) => {
            resolveGen2Manifest = resolve;
          })
      );
      frame1.postMessage.mockClear();

      await act(async () => {
        dispatchFrameMessage(frame1.contentWindow, {
          type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
          version: 1,
          requestId: 'same-sha-refresh',
          observedGeneration: 1,
          channelToken: token1,
        });
        await flushMicrotasks();
      });

      // While delayed manifest fetch is still pending, AccountPluginTab MUST remain mounted (no drawer-loading!)
      expect(renderer!.root.findAllByProps({ 'data-testid': 'drawer-loading' })).toHaveLength(0);
      expect(createdFrames).toHaveLength(1);
      expect(isPluginHostBridgeRegistered(frame1.iframe)).toBe(true);

      await act(async () => {
        resolveGen2Manifest({ status: 'ok', manifest: drawerManifest });
        await flushMicrotasks();
      });

      const refreshResultMsg = frame1.postMessage.mock.calls
        .map(([msg]) => msg)
        .find((msg) => msg?.type === PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE);
      expect(refreshResultMsg).toMatchObject({
        type: PLUGIN_REFRESH_BRIDGE_RESULT_MESSAGE,
        version: 1,
        requestId: 'same-sha-refresh',
        channelToken: token1,
        status: 'updated',
        bridge: {
          runtimeGeneration: 2,
          artifactSha256: shaA,
        },
      });
      expect(createdFrames).toHaveLength(1);

      // (b) Changed artifactSha256 (shaA -> shaB) with DELAYED manifest fetch:
      // Unmounts AccountPluginTab immediately, aborts in-flight cpamp:plugin-request, suppresses stale reply,
      // and remounts cleanly with a freshly rotated channelToken once manifest settles!
      let pendingFetchSignal: AbortSignal | undefined;
      vi.stubGlobal(
        'fetch',
        vi.fn((_url: string, init?: RequestInit) => {
          pendingFetchSignal = init?.signal ?? undefined;
          return new Promise<Response>(() => {});
        })
      );
      await act(async () => {
        dispatchFrameMessage(frame1.contentWindow, {
          type: PLUGIN_REQUEST_MESSAGE,
          version: 1,
          requestId: 'inflight-before-sha-change',
          channelToken: token1,
          request: { target: 'config', method: 'GET' },
        });
        await flushMicrotasks();
      });
      expect(pendingFetchSignal?.aborted).toBe(false);

      vi.advanceTimersByTime(3100);
      let resolveGen3Manifest!: (res: PluginExtensionManifestFetchResult) => void;
      listSpy.mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [makeCatalogPlugin(3, shaB)],
      } satisfies PluginListResponse);
      manifestSpy.mockImplementationOnce(
        () =>
          new Promise<PluginExtensionManifestFetchResult>((resolve) => {
            resolveGen3Manifest = resolve;
          })
      );
      frame1.postMessage.mockClear();

      await act(async () => {
        dispatchFrameMessage(frame1.contentWindow, {
          type: PLUGIN_REFRESH_BRIDGE_MESSAGE,
          version: 1,
          requestId: 'changed-sha-refresh',
          observedGeneration: 2,
          channelToken: token1,
        });
        await flushMicrotasks();
      });

      // Immediately unmounted during loading -> iframe1 unregistered and pending fetch aborted!
      expect(renderer!.root.findAllByProps({ 'data-testid': 'drawer-loading' })).toHaveLength(1);
      expect(isPluginHostBridgeRegistered(frame1.iframe)).toBe(false);
      expect(pendingFetchSignal?.aborted).toBe(true);

      await act(async () => {
        resolveGen3Manifest({ status: 'ok', manifest: drawerManifest });
        await flushMicrotasks();
      });

      // Stale frame1 never received a reply; fresh frame2 mounted with rotated channelToken
      expect(frame1.postMessage).not.toHaveBeenCalled();
      expect(createdFrames).toHaveLength(2);
      const frame2 = createdFrames[1];
      expect(frame2.iframe).not.toBe(frame1.iframe);
      expect(isPluginHostBridgeRegistered(frame2.iframe)).toBe(true);

      await act(async () => {
        renderer!.root.findByType('iframe').props.onLoad();
        await flushMicrotasks();
      });

      const remountedContextMsg = frame2.postMessage.mock.calls
        .map(([msg]) => msg)
        .find((msg) => msg?.type === PLUGIN_HOST_CONTEXT_MESSAGE && msg?.bridge);
      expect(remountedContextMsg).toBeDefined();
      const token2 = remountedContextMsg.channelToken as string;
      expect(token2.length).toBeGreaterThanOrEqual(16);
      expect(token2).not.toBe(token1);
      expect(remountedContextMsg.bridge.runtimeGeneration).toBe(3);
      expect(remountedContextMsg.bridge.artifactSha256).toBe(shaB);
    } finally {
      if (renderer) {
        act(() => {
          renderer?.unmount();
        });
        renderer = null;
      }
      listSpy.mockRestore();
      manifestSpy.mockRestore();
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
});
