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
  },
});
if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: globalThis,
  });
}
if (typeof globalThis.window.dispatchEvent !== 'function') {
  Object.defineProperty(globalThis.window, 'dispatchEvent', {
    configurable: true,
    writable: true,
    value: () => true,
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import type { ReactNode } from 'react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import enLocale from '@/i18n/locales/en.json';
import { DropdownMenu } from '@/components/ui/DropdownMenu';
import { PluginInstallGateModal } from './components/PluginInstallGateModal';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import { PluginsPage } from './PluginsPage';

const mocks = vi.hoisted(() => ({
  authState: {
    apiBase: 'https://cpa.test',
    managementKey: 'secret',
    connectionStatus: 'connected',
    supportsPlugin: true,
  },
  pluginsList: vi.fn(),
  getConfig: vi.fn(async () => ({})),
  patchConfig: vi.fn(async () => ({})),
  updateEnabled: vi.fn(async () => ({})),
  deletePlugin: vi.fn(async () => ({ status: 'ok', restartRequired: false })),
  storeList: vi.fn(async (): Promise<{ plugins: unknown[] }> => ({ plugins: [] })),
  storeInstall: vi.fn(async () => ({ status: 'ok', restartRequired: false })),
  noop: vi.fn(),
  showConfirmation: vi.fn(),
  clearCache: vi.fn(),
  catalog: {
    loaded: true,
    loading: false,
    error: null as string | null,
    errorStatus: null as number | null,
    pluginsEnabled: true,
    pluginsDir: 'plugins',
    catalogRevision: 1,
    plugins: [] as unknown[],
    manifestsByPluginId: {},
    manifestsSettled: true,
    scopeKey: 'test-scope',
    ensureLoaded: vi.fn(async () => true),
    reset: vi.fn(),
  },
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector?: (state: typeof mocks.authState) => unknown) =>
    selector ? selector(mocks.authState) : mocks.authState,
  usePluginCatalogStore: Object.assign(
    (selector?: (state: typeof mocks.catalog) => unknown) =>
      selector ? selector(mocks.catalog) : mocks.catalog,
    {
      getState: () => mocks.catalog,
      subscribe: () => () => undefined,
      setState: () => undefined,
    }
  ),
  useConfigStore: (selector?: (state: { clearCache: (section?: string) => void }) => unknown) => {
    const state = { clearCache: mocks.clearCache };
    return selector ? selector(state) : state;
  },
  useNotificationStore: (
    selector?: (state: {
      showNotification: (...args: unknown[]) => void;
      showConfirmation: (...args: unknown[]) => void;
    }) => unknown
  ) => {
    const state = {
      showNotification: mocks.noop,
      showConfirmation: mocks.showConfirmation,
    };
    return selector ? selector(state) : state;
  },
}));

vi.mock('@/services/api', () => ({
  pluginsApi: {
    list: mocks.pluginsList,
    getConfig: mocks.getConfig,
    patchConfig: mocks.patchConfig,
    updateEnabled: mocks.updateEnabled,
    deletePlugin: mocks.deletePlugin,
  },
  pluginStoreApi: { list: mocks.storeList, install: mocks.storeInstall },
}));
vi.mock('./PluginStorePage', () => ({
  PluginStorePage: ({
    active,
    tabsControl,
  }: {
    active?: boolean;
    tabsControl?: ReactNode;
  }) => (
    <div data-testid="plugin-store-page" data-active={String(Boolean(active))}>
      {tabsControl}
    </div>
  ),
}));

async function flushPromises() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function LocationSearchProbe() {
  const location = useLocation();
  return <span data-testid="location-search">{location.search}</span>;
}

function HistoryControls() {
  const navigate = useNavigate();
  return (
    <>
      <button data-testid="history-back" onClick={() => navigate(-1)} />
      <button data-testid="history-forward" onClick={() => navigate(1)} />
    </>
  );
}

const extractText = (node: unknown): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join('');
  if (node && typeof node === 'object' && 'children' in node) {
    return extractText(node.children);
  }
  return '';
};

function readLocationSearch(renderer: ReactTestRenderer): string {
  return renderer.root
    .findByProps({ 'data-testid': 'location-search' })
    .children.map((child) => (typeof child === 'string' ? child : ''))
    .join('');
}

function findStorePages(renderer: ReactTestRenderer) {
  return renderer.root.findAllByProps({ 'data-testid': 'plugin-store-page' });
}

function expectTabSelected(
  renderer: ReactTestRenderer,
  tab: 'installed' | 'store',
  expected: boolean
) {
  const tabs = renderer.root.findAllByProps({ id: `segmented-tabs-${tab}` });
  expect(tabs.length).toBeGreaterThan(0);
  for (const tabNode of tabs) {
    expect(tabNode.props['aria-selected']).toBe(expected);
  }
}

describe('PluginsPage URL tab sync', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    mocks.pluginsList.mockReset();
    mocks.pluginsList.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [],
    });
    mocks.noop.mockReset();
    mocks.clearCache.mockReset();
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('syncs the active tab with browser back/forward history and keeps the store mounted once opened', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins', '/plugins?tab=store']} initialIndex={1}>
          <PluginsPage />
          <LocationSearchProbe />
          <HistoryControls />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('?tab=store');
    expect(findStorePages(renderer!)).toHaveLength(1);
    expect(findStorePages(renderer!)[0].props['data-active']).toBe('true');
    expectTabSelected(renderer!, 'store', true);
    expectTabSelected(renderer!, 'installed', false);

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'history-back' }).props.onClick();
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('');
    expect(findStorePages(renderer!)).toHaveLength(1);
    expect(findStorePages(renderer!)[0].props['data-active']).toBe('false');
    expectTabSelected(renderer!, 'installed', true);
    expectTabSelected(renderer!, 'store', false);

    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'history-forward' }).props.onClick();
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('?tab=store');
    expect(findStorePages(renderer!)).toHaveLength(1);
    expect(findStorePages(renderer!)[0].props['data-active']).toBe('true');
    expectTabSelected(renderer!, 'store', true);
    expectTabSelected(renderer!, 'installed', false);
  });

  it('writes tab changes from router search params and preserves unrelated query parameters', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins?foo=bar']}>
          <PluginsPage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('?foo=bar');
    expectTabSelected(renderer!, 'installed', true);
    expect(findStorePages(renderer!)).toHaveLength(0);

    await act(async () => {
      renderer!.root.findAllByProps({ id: 'segmented-tabs-store' })[0].props.onClick();
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('?foo=bar&tab=store');
    expect(findStorePages(renderer!)).toHaveLength(1);
    expect(findStorePages(renderer!)[0].props['data-active']).toBe('true');
    expectTabSelected(renderer!, 'store', true);

    await act(async () => {
      renderer!.root.findAllByProps({ id: 'segmented-tabs-installed' })[0].props.onClick();
      await flushPromises();
    });

    expect(readLocationSearch(renderer!)).toBe('?foo=bar');
    expect(findStorePages(renderer!)).toHaveLength(1);
    expect(findStorePages(renderer!)[0].props['data-active']).toBe('false');
    expectTabSelected(renderer!, 'installed', true);
  });
});

describe('PluginsPage installed view features', () => {
  let renderer: ReactTestRenderer | undefined;

  const baseInstalledPlugin = {
    id: 'oauth-plugin',
    oauthProvider: 'workbuddy',
    oauthProviders: ['workbuddy', 'workbuddy-ai'],
    oauthProviderEntries: [
      { identifier: 'workbuddy', name: 'WorkBuddy &amp; CN' },
      { identifier: 'workbuddy-ai', name: 'WorkBuddy International' },
    ],
    path: '/plugins/oauth-plugin',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: true,
    logo: '/v0/resource/plugins/oauth-plugin/logo.svg',
    configFields: [],
    menus: [
      {
        path: '/v0/resource/plugins/oauth-plugin/page',
        menu: 'OAuth &amp; Page',
        description: 'Manage &lt;login&gt;',
      },
    ],
    metadata: {
      name: 'OAuth &amp; Plugin',
      version: '1.0.0',
      author: 'A&amp;B',
      githubRepository: 'https://github.com/router-for-me/oauth-plugin',
      logo: '/v0/resource/plugins/oauth-plugin/logo.svg',
      configFields: [],
    },
  };

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    mocks.authState.apiBase = 'https://cpa.test';
    mocks.authState.managementKey = 'secret';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.noop.mockReset();
    mocks.showConfirmation.mockReset();
    mocks.clearCache.mockReset();
    mocks.pluginsList.mockReset();
    mocks.updateEnabled.mockReset();
    mocks.updateEnabled.mockResolvedValue({});
    mocks.deletePlugin.mockReset();
    mocks.deletePlugin.mockResolvedValue({ status: 'ok', restartRequired: false });
    mocks.catalog.loaded = true;
    mocks.catalog.loading = false;
    mocks.catalog.error = null;
    mocks.catalog.errorStatus = null;
    mocks.catalog.pluginsEnabled = true;
    mocks.catalog.pluginsDir = 'plugins';
    mocks.catalog.catalogRevision = 1;
    mocks.catalog.plugins = [baseInstalledPlugin];
    mocks.catalog.ensureLoaded.mockReset();
    mocks.catalog.ensureLoaded.mockResolvedValue(true);
    mocks.catalog.reset.mockReset();
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  const renderInstalled = async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });
  };

  it('decodes plain entities and renders OAuth entry chips with deep links', async () => {
    await renderInstalled();
    const text = JSON.stringify(renderer!.toJSON());
    expect(text).toContain('OAuth & Plugin');
    expect(text).toContain('A&B');
    expect(text).toContain('Manage <login>');
    expect(text).toContain('WorkBuddy & CN');
    expect(text).toContain('WorkBuddy International');
  });

  it('does not repeat the not_registered badge label in the status details while keeping configured', async () => {
    mocks.catalog.plugins = [
      { ...baseInstalledPlugin, registered: false, configured: true, enabled: true, effectiveEnabled: false },
    ];
    mocks.pluginsList.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [],
    });

    await renderInstalled();

    const text = JSON.stringify(renderer!.toJSON());
    expect(text.split('Not registered').length - 1).toBe(1);
    expect(text).toContain('Configured');
  });

  it('preserves catalog pluginsDir and releases mutationSnapshot when a newer catalog revision arrives', async () => {
    mocks.catalog.pluginsDir = '/var/lib/cpamp/plugins';
    mocks.catalog.catalogRevision = 1;
    mocks.catalog.plugins = [
      { ...baseInstalledPlugin, enabled: false, effectiveEnabled: false },
    ];
    mocks.pluginsList.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: '/var/lib/cpamp/plugins',
      plugins: [{ ...baseInstalledPlugin, enabled: true, effectiveEnabled: true }],
    });

    await renderInstalled();
    expect(JSON.stringify(renderer!.toJSON())).toContain('/var/lib/cpamp/plugins');

    const toggle = renderer!.root.findByType(ToggleSwitch);
    await act(async () => {
      toggle.props.onChange(true);
      await flushPromises();
    });

    expect(mocks.pluginsList).toHaveBeenCalledWith({
      apiBase: 'https://cpa.test',
      managementKey: 'secret',
    });
    expect(renderer!.root.findByType(ToggleSwitch).props.checked).toBe(true);

    // Newer catalog revision arrives with updated state: mutationSnapshot must not overshadow it.
    mocks.catalog.catalogRevision = 2;
    mocks.catalog.plugins = [
      {
        ...baseInstalledPlugin,
        enabled: false,
        effectiveEnabled: false,
        metadata: { ...baseInstalledPlugin.metadata!, name: 'Catalog Revision 2' },
      },
    ];
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(JSON.stringify(renderer!.toJSON())).toContain('Catalog Revision 2');
    expect(renderer!.root.findByType(ToggleSwitch).props.checked).toBe(false);
  });

  it('discards out-of-order polling snapshot when a newer catalog revision arrived while polling was in flight', async () => {
    mocks.catalog.catalogRevision = 1;
    mocks.catalog.plugins = [
      { ...baseInstalledPlugin, enabled: false, effectiveEnabled: false },
    ];
    let resolvePollA!: (value: {
      pluginsEnabled: boolean;
      pluginsDir: string;
      plugins: typeof mocks.catalog.plugins;
    }) => void;
    mocks.pluginsList.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolvePollA = resolve;
        })
    );

    await renderInstalled();
    const toggle = renderer!.root.findByType(ToggleSwitch);
    let togglePromise: Promise<void> | undefined;
    act(() => {
      togglePromise = toggle.props.onChange(true);
    });
    await flushPromises();

    // Newer catalog revision B arrives while polling A is still in flight.
    mocks.catalog.catalogRevision = 2;
    mocks.catalog.plugins = [
      {
        ...baseInstalledPlugin,
        enabled: false,
        effectiveEnabled: false,
        metadata: { ...baseInstalledPlugin.metadata!, name: 'Catalog B' },
      },
    ];
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Now polling A resolves with stale snapshot A.
    await act(async () => {
      resolvePollA({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [
          {
            ...baseInstalledPlugin,
            enabled: true,
            effectiveEnabled: true,
            metadata: { ...baseInstalledPlugin.metadata!, name: 'Stale Poll A' },
          },
        ],
      });
      await togglePromise;
      await flushPromises();
    });

    expect(mocks.catalog.ensureLoaded).toHaveBeenLastCalledWith({ force: true });
    expect(mocks.catalog.ensureLoaded).not.toHaveBeenCalledWith(
      expect.objectContaining({
        listResponse: expect.objectContaining({
          plugins: expect.arrayContaining([
            expect.objectContaining({
              metadata: expect.objectContaining({ name: 'Stale Poll A' }),
            }),
          ]),
        }),
      })
    );
    const text = JSON.stringify(renderer!.toJSON());
    expect(text).toContain('Catalog B');
    expect(text).not.toContain('Stale Poll A');
    expect(renderer!.root.findByType(ToggleSwitch).props.checked).toBe(false);
  });

  it('refreshes catalog with warning instead of pinning stale snapshot or claiming success when polling times out', async () => {
    vi.useFakeTimers();
    try {
      mocks.catalog.plugins = [
        { ...baseInstalledPlugin, enabled: false, effectiveEnabled: false },
      ];
      mocks.pluginsList.mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [{ ...baseInstalledPlugin, enabled: false, effectiveEnabled: false }],
      });

      await renderInstalled();
      const toggle = renderer!.root.findByType(ToggleSwitch);
      let togglePromise: Promise<void> | undefined;
      act(() => {
        togglePromise = toggle.props.onChange(true);
      });

      await act(async () => {
        await vi.advanceTimersByTimeAsync(16_000);
        await togglePromise;
        await flushPromises();
      });

      expect(mocks.catalog.ensureLoaded).toHaveBeenCalledWith({ force: true });
      expect(mocks.noop).toHaveBeenCalledWith(expect.any(String), 'warning');
      expect(mocks.noop).not.toHaveBeenCalledWith(expect.any(String), 'success');
      expect(mocks.noop).not.toHaveBeenCalledWith(expect.any(String), 'error');
      expect(renderer!.root.findByType(ToggleSwitch).props.checked).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it('only renders OAuth chips and menu deep-links for winning CPA owners and never for colliding built-ins or disabled/fused plugins', async () => {
    const winner = {
      ...baseInstalledPlugin,
      id: 'winner-plugin',
      priority: 20,
      oauthProvider: 'workbuddy',
      oauthProviders: ['workbuddy'],
      oauthProviderEntries: [
        { identifier: 'codex', name: 'Shadowed Builtin' },
        { identifier: 'workbuddy', name: 'Winner WorkBuddy' },
      ],
      metadata: { ...baseInstalledPlugin.metadata!, name: 'Winner Plugin' },
    };
    const loser = {
      ...baseInstalledPlugin,
      id: 'loser-plugin',
      priority: 5,
      oauthProvider: 'workbuddy',
      oauthProviders: ['workbuddy'],
      oauthProviderEntries: [{ identifier: 'workbuddy', name: 'Loser WorkBuddy' }],
      metadata: { ...baseInstalledPlugin.metadata!, name: 'Loser Plugin' },
    };
    mocks.catalog.plugins = [loser, winner];

    await renderInstalled();

    const chipNames = renderer!.root
      .findAll((node) => node.type === 'button' && String(node.props.className).includes('oauthEntryChip'))
      .map((btn) => extractText(btn));
    expect(chipNames).toHaveLength(1);
    expect(chipNames[0]).toContain('Winner WorkBuddy');

    const menus = renderer!.root.findAllByType(DropdownMenu);
    const loserMenuKeys = (menus[0]!.props.items as Array<{ key: string }>).map((item) => item.key);
    const winnerMenuKeys = (menus[1]!.props.items as Array<{ key: string }>).map((item) => item.key);
    expect(loserMenuKeys.some((key: string) => key.startsWith('oauth'))).toBe(false);
    expect(winnerMenuKeys).toContain('oauth:workbuddy');
    expect(winnerMenuKeys).not.toContain('oauth:codex');
  });

  it('decodes plugin titles in delete and reinstall confirmation modals and aborts polling cleanly on revocation', async () => {
    await renderInstalled();

    const menu = renderer!.root.findByType(DropdownMenu);
    const menuItems = menu.props.items as Array<{ key: string; onClick?: () => void }>;
    const deleteItem = menuItems.find((item) => item.key === 'delete');
    const reinstallItem = menuItems.find((item) => item.key === 'reinstall');
    expect(deleteItem && 'onClick' in deleteItem).toBe(true);
    expect(reinstallItem && 'onClick' in reinstallItem).toBe(true);

    act(() => {
      deleteItem?.onClick?.();
      reinstallItem?.onClick?.();
    });

    expect(mocks.showConfirmation).toHaveBeenCalledTimes(2);
    expect(mocks.showConfirmation.mock.calls[0]?.[0]?.message).toContain('OAuth & Plugin');
    expect(mocks.showConfirmation.mock.calls[1]?.[0]?.message).toContain('OAuth & Plugin');

    // A non-official store entry must open the install gate BEFORE deleting the
    // installed plugin, so a gate decline leaves the plugin in place.
    mocks.showConfirmation.mockClear();
    mocks.deletePlugin.mockClear();
    mocks.storeInstall.mockClear();
    const nonOfficialStoreEntries: Array<Record<string, unknown>> = [
      {
        storeId: 'thirdparty/oauth-plugin',
        sourceId: 'third-party',
        sourceName: 'Third Party',
        sourceUrl: 'https://example.com/source',
        id: 'oauth-plugin',
        installed: true,
        installedVersion: '1.0.0',
        repository: 'thirdparty/oauth-plugin',
        name: 'OAuth &amp; Plugin',
        version: '1.0.0',
        description: '',
        author: 'Third Party',
        installType: 'registry',
        authRequired: false,
        authConfigured: false,
        platforms: [],
        logo: '',
        homepage: '',
        license: '',
        tags: [],
        path: '',
        configured: true,
        registered: true,
        enabled: true,
        effectiveEnabled: true,
        updateAvailable: false,
      },
    ];
    mocks.storeList.mockResolvedValue({ plugins: nonOfficialStoreEntries });

    const reinstallMenu = renderer!.root
      .findByType(DropdownMenu)
      .props.items.find((item: { key: string }) => item.key === 'reinstall');
    act(() => {
      reinstallMenu?.onClick?.();
    });
    const confirmCalls = mocks.showConfirmation.mock.calls;
    const confirmCall = confirmCalls[confirmCalls.length - 1]?.[0];
    expect(confirmCall).toBeTruthy();
    await act(async () => {
      await confirmCall?.onConfirm?.();
      await flushPromises();
    });
    // The gate modal opened and the installed plugin was NOT deleted yet.
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.storeInstall).not.toHaveBeenCalled();
    expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(true);
    // Gate confirmation hands off to executeReinstallPlugin, which deletes and
    // reinstalls the non-official entry.
    await act(async () => {
      await renderer!.root.findByType(PluginInstallGateModal).props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledWith(
      'oauth-plugin',
      expect.objectContaining({ apiBase: 'https://cpa.test', managementKey: 'secret' })
    );
    expect(mocks.storeInstall).toHaveBeenCalledWith(
      'oauth-plugin',
      expect.objectContaining({
        sourceId: 'third-party',
        requestScope: expect.objectContaining({ managementKey: 'secret' }),
      })
    );

    // A trusted CPAMP official entry (cpamp source + cpamp-hq repository) must
    // skip the gate and reinstall directly, matching the Plugin Store page.
    mocks.deletePlugin.mockClear();
    mocks.storeInstall.mockClear();
    mocks.showConfirmation.mockClear();
    mocks.storeList.mockResolvedValue({
      plugins: [
        {
          ...nonOfficialStoreEntries[0],
          storeId: 'cpamp:oauth-plugin',
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          isCpamp: true,
          isCpampRepository: true,
          repository: 'https://github.com/cpamp-hq/oauth-plugin',
        },
      ],
    });
    const trustedReinstallMenu = renderer!.root
      .findByType(DropdownMenu)
      .props.items.find((item: { key: string }) => item.key === 'reinstall');
    act(() => {
      trustedReinstallMenu?.onClick?.();
    });
    const trustedConfirmCalls = mocks.showConfirmation.mock.calls;
    const trustedConfirm = trustedConfirmCalls[trustedConfirmCalls.length - 1]?.[0];
    expect(trustedConfirm).toBeTruthy();
    await act(async () => {
      await trustedConfirm?.onConfirm?.();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledWith(
      'oauth-plugin',
      expect.objectContaining({ apiBase: 'https://cpa.test', managementKey: 'secret' })
    );
    expect(mocks.storeInstall).toHaveBeenCalledTimes(1);
    expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(false);
    expect(mocks.clearCache).toHaveBeenCalledWith('plugins');
    expect(mocks.clearCache).not.toHaveBeenCalledWith();

    // Revocation mid-poll aborts waitForPluginState without throwing or emitting success toast.
    vi.useFakeTimers();
    try {
      mocks.pluginsList.mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [{ ...baseInstalledPlugin, enabled: true, effectiveEnabled: true }],
      });
      let pendingToggle: Promise<void> | undefined;
      act(() => {
        pendingToggle = renderer!.root
          .findByType(ToggleSwitch)
          .props.onChange(false);
      });
      await flushPromises();
      await act(async () => {
        mocks.catalog.errorStatus = 403;
        renderer!.update(
          <MemoryRouter initialEntries={['/plugins']}>
            <PluginsPage />
            <LocationSearchProbe />
          </MemoryRouter>
        );
        await flushPromises();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
        await pendingToggle;
        await flushPromises();
      });
      expect(mocks.noop).not.toHaveBeenCalledWith(expect.any(String), 'success');
    } finally {
      vi.useRealTimers();
    }
  });

  it('renders the CPAMP Native badge and live capability pills from the loaded extension manifest', async () => {
    mocks.catalog.manifestsByPluginId = {
      'oauth-plugin': {
        schemaVersion: 1,
        ui: { nativeKit: true, shell: 'contained' },
        drawerTabs: [
          {
            id: 'account-overview',
            target: 'account-detail',
            providers: ['workbuddy'],
            label: 'Overview',
            entry: 'tabs/overview',
            order: 1,
          },
        ],
        providers: {
          workbuddy: { oauth: { flow: 'browser' } },
        },
      },
    };

    await renderInstalled();

    const nativeBadge = renderer!.root.findByProps({
      'data-testid': 'plugin-cpamp-native-oauth-plugin',
    });
    expect(extractText(nativeBadge)).toBe(enLocale.plugin_management.cpamp_native_badge);
    const tree = JSON.stringify(renderer!.toJSON());
    expect(tree).toContain(enLocale.plugin_management.cpamp_capability_native_kit);
    expect(tree).toContain(enLocale.plugin_management.cpamp_capability_drawer_tabs);
    expect(tree).toContain(enLocale.plugin_management.cpamp_capability_oauth);

    // Without a manifest there is no runtime-observed native badge.
    mocks.catalog.manifestsByPluginId = {};
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
          <LocationSearchProbe />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(
      renderer!.root.findAllByProps({ 'data-testid': 'plugin-cpamp-native-oauth-plugin' })
    ).toHaveLength(0);
    const plainTree = JSON.stringify(renderer!.toJSON());
    expect(plainTree).not.toContain(enLocale.plugin_management.cpamp_native_badge);
  });
});

describe('PluginsPage config editor safety (M4/S7)', () => {
  let renderer: ReactTestRenderer | undefined;

  const configPlugin = {
    id: 'config-plugin',
    path: '/plugins/config-plugin',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: false,
    logo: '',
    configFields: [
      { name: 'client_secret', type: 'string', enumValues: [], description: 'Secret &amp; value' },
      { name: 'secret_url', type: 'string', enumValues: [], description: '' },
      { name: 'retry_count', type: 'integer', enumValues: [], description: '' },
      { name: 'tags', type: 'array', enumValues: [], description: '', defaultValue: ['a', 'b'] },
      { name: 'typed_items', type: 'array', enumValues: [], description: '', defaultValue: [1, true, { a: 1 }] },
    ],
    menus: [],
    metadata: {
      name: 'Config Plugin',
      version: '1.0.0',
      author: 'tester',
      githubRepository: '',
      logo: '',
      configFields: [],
    },
  };

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    mocks.noop.mockReset();
    mocks.clearCache.mockReset();
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.catalog.loaded = true;
    mocks.catalog.loading = false;
    mocks.catalog.error = null;
    mocks.catalog.errorStatus = null;
    mocks.catalog.pluginsEnabled = true;
    mocks.catalog.pluginsDir = 'plugins';
    mocks.catalog.catalogRevision = 1;
    mocks.catalog.plugins = [configPlugin];
    mocks.showConfirmation.mockReset();
    mocks.getConfig.mockReset();
    mocks.getConfig.mockResolvedValue({
      client_secret: 'super-secret',
      secret_url: 'https://example.com',
      retry_count: 3,
      tags: ['x', 'y'],
      typed_items: [1, true, { a: 1 }],
    });
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('masks secret string fields, leaves non-secret metadata suffixes unmasked, and applies numeric inputMode', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Open the config drawer via the edit button.
    const editButtons = renderer!.root
      .findAllByType('button')
      .filter((node) => node.props['aria-label'] === 'Edit config');
    await act(async () => {
      editButtons[0]!.props.onClick();
      await flushPromises();
    });

    const inputs = renderer!.root.findAllByType('input');
    const secretInput = inputs.find((node) => node.props.id === 'plugin-field-client_secret');
    const nonSecretInput = inputs.find((node) => node.props.id === 'plugin-field-secret_url');
    const integerInput = inputs.find((node) => node.props.id === 'plugin-field-retry_count');
    expect(secretInput).toBeDefined();
    expect(secretInput!.props.type).toBe('password');
    expect(secretInput!.props.autoComplete).toBe('new-password');
    expect(secretInput!.props.spellCheck).toBe(false);
    expect(nonSecretInput!.props.type).not.toBe('password');
    expect(integerInput!.props.inputMode).toBe('numeric');
  });

  it('uses the string array editor for all-string arrays and keeps the JSON textarea for typed arrays', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const editButtons = renderer!.root
      .findAllByType('button')
      .filter((node) => node.props['aria-label'] === 'Edit config');
    await act(async () => {
      editButtons[0]!.props.onClick();
      await flushPromises();
    });

    const textareas = renderer!.root.findAllByType('textarea');
    const textareaIds = textareas.map((node) => node.props.id);
    expect(textareaIds).not.toContain('plugin-field-tags');
    expect(textareaIds).toContain('plugin-field-typed_items');
    // String array items render as string inputs.
    const itemInputs = renderer!.root
      .findAllByType('input')
      .filter((node) => node.props['aria-label'] === 'tags 1' || node.props['aria-label'] === 'tags 2');
    expect(itemInputs).toHaveLength(2);
  });

  it('keeps typed arrays in the JSON textarea after clearing to [] and clears dirty state when string arrays are restored', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const openDrawer = async () => {
      const editButtons = renderer!.root
        .findAllByType('button')
        .filter((node) => node.props['aria-label'] === 'Edit config');
      await act(async () => {
        editButtons[0]!.props.onClick();
        await flushPromises();
      });
    };

    await openDrawer();

    // Clearing numeric/typed array [1, true, { a: 1 }] to [] must NOT switch it to string-array editor.
    const typedTextarea = renderer!.root
      .findAllByType('textarea')
      .find((node) => node.props.id === 'plugin-field-typed_items')!;
    await act(async () => {
      typedTextarea.props.onChange({ target: { value: '[]' } });
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('textarea')
        .some((node) => node.props.id === 'plugin-field-typed_items')
    ).toBe(true);

    // Restore typed_items back to compact JSON equivalent -> clean again.
    await act(async () => {
      renderer!.root
        .findAllByType('textarea')
        .find((node) => node.props.id === 'plugin-field-typed_items')!
        .props.onChange({ target: { value: '[1,true,{"a":1}]' } });
      await flushPromises();
    });

    // Modify string-array `tags` by adding an empty item, then removing it to restore ['x', 'y'].
    const addItemBtn = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Add'))!;
    await act(async () => {
      addItemBtn.props.onClick();
      await flushPromises();
    });
    const saveWhileDirty = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Save'))!;
    expect(saveWhileDirty.props.disabled).toBe(false);

    const removeButtons = renderer!.root
      .findAllByType('button')
      .filter((node) => node.props['aria-label'] === 'Remove this item');
    await act(async () => {
      removeButtons[2]!.props.onClick();
      await flushPromises();
    });

    const saveAfterRestore = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Save'))!;
    expect(saveAfterRestore.props.disabled).toBe(true);

    // Closing via Cancel should not prompt for unsaved changes.
    const cancelButton = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Cancel'))!;
    await act(async () => {
      cancelButton.props.onClick();
      await flushPromises();
    });
    expect(mocks.showConfirmation).not.toHaveBeenCalled();
  });

  it('resets revealedSecrets when closing, reopening, or revoking access on the config drawer', async () => {
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const openDrawer = async () => {
      const editButtons = renderer!.root
        .findAllByType('button')
        .filter((node) => node.props['aria-label'] === 'Edit config');
      await act(async () => {
        editButtons[0]!.props.onClick();
        await flushPromises();
      });
    };

    await openDrawer();
    const getSecretInput = () =>
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')!;
    const toggleReveal = async () => {
      const btn = renderer!.root
        .findAllByType('button')
        .find(
          (node) => node.props['aria-label'] === 'Show' || node.props['aria-label'] === 'Hide'
        )!;
      await act(async () => {
        btn.props.onClick();
        await flushPromises();
      });
    };

    expect(getSecretInput().props.type).toBe('password');
    await toggleReveal();
    expect(getSecretInput().props.type).toBe('text');

    // Close and reopen -> secret is masked again.
    const cancelButton = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Cancel'))!;
    await act(async () => {
      cancelButton.props.onClick();
      await flushPromises();
    });
    await openDrawer();
    expect(getSecretInput().props.type).toBe('password');

    // Reveal again, then trigger access revocation -> restore -> reopen -> still masked.
    await toggleReveal();
    expect(getSecretInput().props.type).toBe('text');

    mocks.catalog.errorStatus = 403;
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    mocks.catalog.errorStatus = null;
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    await openDrawer();
    expect(getSecretInput().props.type).toBe('password');
  });

  it('closes drawer and clears revealedSecrets on external plugin deletion', async () => {
    mocks.catalog.plugins = [{ ...configPlugin, runtimeGeneration: 1, artifactSha256: 'sha-1' }];
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const editButtons = renderer!.root
      .findAllByType('button')
      .filter((node) => node.props['aria-label'] === 'Edit config');
    await act(async () => {
      editButtons[0]!.props.onClick();
      await flushPromises();
    });

    const revealBtn = renderer!.root
      .findAllByType('button')
      .find((node) => node.props['aria-label'] === 'Show')!;
    await act(async () => {
      revealBtn.props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')!.props.type
    ).toBe('text');

    // External deletion removes editingPlugin from catalog -> drawer closes immediately.
    mocks.catalog.catalogRevision = 2;
    mocks.catalog.plugins = [];
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')
    ).toBeUndefined();

    // Re-adding and reopening drawer keeps revealedSecrets cleared.
    mocks.catalog.catalogRevision = 3;
    mocks.catalog.plugins = [{ ...configPlugin, runtimeGeneration: 1, artifactSha256: 'sha-1' }];
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    const editButtonsAfter = renderer!.root
      .findAllByType('button')
      .filter((node) => node.props['aria-label'] === 'Edit config');
    await act(async () => {
      editButtonsAfter[0]!.props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')!.props.type
    ).toBe('password');
  });

  it('closes drawer, clears revealedSecrets, and blocks save when editingPlugin instance changes', async () => {
    mocks.patchConfig.mockReset();
    mocks.catalog.plugins = [{ ...configPlugin, runtimeGeneration: 1, artifactSha256: 'sha-1' }];
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const openDrawer = async () => {
      const editButtons = renderer!.root
        .findAllByType('button')
        .filter((node) => node.props['aria-label'] === 'Edit config');
      await act(async () => {
        editButtons[0]!.props.onClick();
        await flushPromises();
      });
    };

    await openDrawer();
    const revealBtn = renderer!.root
      .findAllByType('button')
      .find((node) => node.props['aria-label'] === 'Show')!;
    await act(async () => {
      revealBtn.props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')!.props.type
    ).toBe('text');

    // Reinstall / generation bump -> effect closes drawer and clears revealedSecrets.
    mocks.catalog.catalogRevision = 2;
    mocks.catalog.plugins = [{ ...configPlugin, runtimeGeneration: 2, artifactSha256: 'sha-1' }];
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')
    ).toBeUndefined();

    // Reopen on generation 2, edit field so Save is enabled, then bump generation in store before render and click Save.
    await openDrawer();
    const secretInput = renderer!.root
      .findAllByType('input')
      .find((node) => node.props.id === 'plugin-field-client_secret')!;
    expect(secretInput.props.type).toBe('password');
    await act(async () => {
      secretInput.props.onChange({ target: { value: 'updated-secret' } });
      await flushPromises();
    });

    mocks.catalog.catalogRevision = 3;
    mocks.catalog.plugins = [{ ...configPlugin, runtimeGeneration: 3, artifactSha256: 'sha-1' }];
    const saveBtn = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Save'))!;
    await act(async () => {
      await saveBtn.props.onClick();
      await flushPromises();
    });

    expect(mocks.patchConfig).not.toHaveBeenCalled();
    expect(
      renderer!.root
        .findAllByType('input')
        .find((node) => node.props.id === 'plugin-field-client_secret')
    ).toBeUndefined();
  });
});
