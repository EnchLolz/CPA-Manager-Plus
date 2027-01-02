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
import type { PluginListEntry } from '@/types';
import enLocale from '@/i18n/locales/en.json';
import { DropdownMenu } from '@/components/ui/DropdownMenu';
import { PluginInstallGateModal } from './components/PluginInstallGateModal';
import { PluginReinstallConfirmModal } from './components/PluginReinstallConfirmModal';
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
    });

    expect(mocks.showConfirmation).toHaveBeenCalledTimes(1);
    expect(mocks.showConfirmation.mock.calls[0]?.[0]?.message).toContain('OAuth & Plugin');

    // A non-official matched store entry must open the destructive reinstall
    // modal first (with decoded title) and then the third-party install gate
    // BEFORE deleting the installed plugin, so a gate decline leaves it intact.
    mocks.showConfirmation.mockClear();
    mocks.deletePlugin.mockClear();
    mocks.storeInstall.mockClear();
    mocks.deletePlugin.mockResolvedValue({
      status: 'deleted',
      restartRequired: false,
      ...{
        id: baseInstalledPlugin.id,
        path: baseInstalledPlugin.path,
        fileDeleted: true,
        configuredRemoved: true,
      },
    });
    const nonOfficialStoreEntry: Record<string, unknown> = {
      storeId: 'thirdparty/oauth-plugin',
      sourceId: 'third-party',
      sourceName: 'Third Party',
      sourceUrl: 'https://example.com/source',
      id: 'oauth-plugin',
      installed: true,
      installedVersion: '1.0.0',
      installedSourceId: 'third-party',
      installSourceStatus: 'matched',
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
    };
    const thirdPartyStoreBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'third-party', name: 'Third Party', url: 'https://example.com/source' }],
      sourceErrors: [],
      plugins: [nonOfficialStoreEntry],
    };
    const thirdPartyStoreAfterDelete = {
      ...thirdPartyStoreBefore,
      plugins: [
        {
          ...nonOfficialStoreEntry,
          installed: false,
          configured: false,
          registered: false,
          effectiveEnabled: false,
          installedVersion: '',
          installedSourceId: '',
          enabled: false,
          installSourceStatus: '',
        },
      ],
    };
    const thirdPartyLocalPlugin = {
      ...baseInstalledPlugin,
      metadata: {
        ...baseInstalledPlugin.metadata,
        githubRepository: 'https://github.com/thirdparty/oauth-plugin',
      },
    };
    mocks.catalog.plugins = [thirdPartyLocalPlugin];
    await act(async () => {
      renderer?.unmount();
    });
    await renderInstalled();
    mocks.storeList
      .mockResolvedValueOnce(thirdPartyStoreBefore)
      .mockResolvedValueOnce(thirdPartyStoreBefore)
      .mockResolvedValueOnce(thirdPartyStoreAfterDelete);
    mocks.pluginsList
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [thirdPartyLocalPlugin],
      })
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [],
      })
      .mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [thirdPartyLocalPlugin],
      });

    const reinstallMenu = renderer!.root
      .findByType(DropdownMenu)
      .props.items.find((item: { key: string }) => item.key === 'reinstall');
    await act(async () => {
      await reinstallMenu?.onClick?.();
      await flushPromises();
    });
    const reinstallConfirmModal = renderer!.root.findByType(PluginReinstallConfirmModal);
    expect(reinstallConfirmModal.props.open).toBe(true);
    expect(reinstallConfirmModal.props.pluginName).toBe('OAuth & Plugin');
    expect(reinstallConfirmModal.props.thirdPartyFollowUp).toBe(true);

    // Proceeding from reinstall confirm opens the third-party gate without deleting yet.
    await act(async () => {
      await reinstallConfirmModal.props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.storeInstall).not.toHaveBeenCalled();
    expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(true);
    // Gate confirmation hands off to executeReinstallPlugin, which verifies,
    // deletes, verifies post-delete, and reinstalls with pinned version.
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
        version: '1.0.0',
        requestScope: expect.objectContaining({ managementKey: 'secret' }),
      })
    );

    // A trusted CPAMP official entry (cpamp source + cpamp-hq repository) must
    // skip the gate and reinstall directly after the destructive confirmation.
    mocks.deletePlugin.mockClear();
    mocks.storeInstall.mockClear();
    mocks.storeList.mockReset();
    mocks.pluginsList.mockReset();
    const trustedEntry = {
      ...nonOfficialStoreEntry,
      storeId: 'cpamp:oauth-plugin',
      sourceId: 'cpamp',
      sourceName: 'CPAMP Plugins Store',
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      isCpamp: true,
      isCpampRepository: true,
      installedSourceId: 'cpamp',
      installSourceStatus: 'matched',
      repository: 'https://github.com/cpamp-hq/oauth-plugin',
    };
    const trustedStoreBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'cpamp', name: 'CPAMP Plugins Store', url: '', isCpamp: true }],
      sourceErrors: [],
      plugins: [trustedEntry],
    };
    const trustedStoreAfterDelete = {
      ...trustedStoreBefore,
      plugins: [
        {
          ...trustedEntry,
          installed: false,
          configured: false,
          registered: false,
          effectiveEnabled: false,
          installedVersion: '',
          installedSourceId: '',
          enabled: false,
          installSourceStatus: '',
        },
      ],
    };
    // Re-mount cleanly so cached storeSnapshot from the third-party test doesn't stick.
    const trustedLocalPlugin = {
      ...baseInstalledPlugin,
      metadata: {
        ...baseInstalledPlugin.metadata,
        githubRepository: 'https://github.com/cpamp-hq/oauth-plugin',
      },
    };
    mocks.catalog.plugins = [trustedLocalPlugin];
    await act(async () => {
      renderer?.unmount();
    });
    mocks.storeList
      .mockResolvedValueOnce(trustedStoreBefore)
      .mockResolvedValueOnce(trustedStoreBefore)
      .mockResolvedValueOnce(trustedStoreAfterDelete);
    mocks.pluginsList
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [trustedLocalPlugin],
      })
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [],
      })
      .mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [trustedLocalPlugin],
      });
    await renderInstalled();

    const trustedReinstallMenu = renderer!.root
      .findByType(DropdownMenu)
      .props.items.find((item: { key: string }) => item.key === 'reinstall');
    await act(async () => {
      await trustedReinstallMenu?.onClick?.();
      await flushPromises();
    });
    const trustedModal = renderer!.root.findByType(PluginReinstallConfirmModal);
    expect(trustedModal.props.open).toBe(true);
    expect(trustedModal.props.thirdPartyFollowUp).toBe(false);
    await act(async () => {
      await trustedModal.props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledWith(
      'oauth-plugin',
      expect.objectContaining({ apiBase: 'https://cpa.test', managementKey: 'secret' })
    );
    expect(mocks.storeInstall).toHaveBeenCalledWith(
      'oauth-plugin',
      expect.objectContaining({ sourceId: 'cpamp', version: '1.0.0' })
    );
    expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(false);
    expect(mocks.clearCache).toHaveBeenCalledWith('plugins');
    expect(mocks.clearCache).not.toHaveBeenCalledWith();

    // Revocation mid-poll aborts waitForPluginState without throwing or emitting success toast.
    mocks.noop.mockClear();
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

describe('G11-01 PluginsPage source consistency and reinstall safety matrix', () => {
  let renderer: ReactTestRenderer | undefined;

  const installedPlugin: PluginListEntry = {
    id: 'multi-source-plugin',
    path: '/plugins/multi-source-plugin.so',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: false,
    logo: '',
    configFields: [],
    menus: [],
    metadata: {
      name: 'Multi Source Plugin',
      version: '1.0.0',
      author: 'cpamp-hq',
      githubRepository: 'https://github.com/cpamp-hq/multi-source-plugin',
      logo: '',
      configFields: [],
    },
    runtimeGeneration: 2,
    artifactSha256: 'sha-v1',
  };

  const matchedEntryA = {
    storeId: 'cpamp:multi-source-plugin',
    sourceId: 'cpamp',
    sourceName: 'CPAMP Plugins Store',
    sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
    isCpamp: true,
    isCpampRepository: true,
    id: 'multi-source-plugin',
    name: 'Multi Source Plugin',
    description: '',
    author: 'cpamp-hq',
    version: '1.2.0',
    repository: 'https://github.com/cpamp-hq/multi-source-plugin',
    installType: 'github-release',
    authRequired: false,
    authConfigured: false,
    platforms: [],
    logo: '',
    homepage: '',
    license: '',
    tags: [],
    installed: true,
    installedVersion: '1.0.0',
    installedSourceId: 'cpamp',
    installSourceStatus: 'matched',
    path: '',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    updateAvailable: true,
  };

  const deleted = {
    status: 'deleted',
    id: installedPlugin.id,
    path: installedPlugin.path,
    fileDeleted: true,
    configuredRemoved: true,
    restartRequired: false,
  };
  const installed = {
    status: 'installed',
    id: installedPlugin.id,
    path: installedPlugin.path,
    sourceId: matchedEntryA.sourceId,
    sourceUrl: matchedEntryA.sourceUrl,
    version: matchedEntryA.version,
    installType: matchedEntryA.installType,
    pluginsEnabled: true,
    restartRequired: false,
  };

  const differentEntryB = {
    ...matchedEntryA,
    storeId: 'mirror-b:multi-source-plugin',
    sourceId: 'mirror-b',
    sourceName: 'Mirror B',
    sourceUrl: 'https://mirror-b.example/registry.json',
    isCpamp: false,
    isCpampRepository: false,
    author: 'mirror-author',
    version: '9.9.9',
    repository: 'https://github.com/mirror-author/multi-source-plugin',
    installed: true,
    installedSourceId: 'cpamp',
    installSourceStatus: 'different',
  };

  const renderPage = async (pluginOverride: PluginListEntry = installedPlugin) => {
    mocks.catalog.plugins = [pluginOverride];
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/plugins']}>
          <PluginsPage />
        </MemoryRouter>
      );
      await flushPromises();
    });
  };

  const getMenuItem = (key: string) =>
    (renderer!.root.findByType(DropdownMenu).props.items as Array<{
      key: string;
      disabled?: boolean;
      onClick?: () => void;
    }>).find((item) => item.key === key)!;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    mocks.authState.apiBase = 'https://cpa.test';
    mocks.authState.managementKey = 'secret';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.catalog.pluginsEnabled = true;
    mocks.catalog.pluginsDir = 'plugins';
    mocks.catalog.plugins = [installedPlugin];
    mocks.catalog.loading = false;
    mocks.catalog.error = null;
    mocks.catalog.errorStatus = null;
    mocks.catalog.catalogRevision = 1;
    mocks.deletePlugin.mockReset().mockResolvedValue(deleted);
    mocks.storeList.mockReset();
    mocks.storeInstall.mockReset().mockResolvedValue({ status: 'ok', restartRequired: false });
    mocks.pluginsList.mockReset();
    mocks.noop.mockReset();
    mocks.showConfirmation.mockReset();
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

  it.each([{}, { id: 'other' }, { status: 'ok' }, { configuredRemoved: false }])(
    'shows unconfirmed deletion and never installs after %j',
    async (patch) => {
      mocks.storeList.mockResolvedValue({
        plugins: [matchedEntryA],
        ...{ sources: [], sourceErrors: [], pluginsEnabled: true, pluginsDir: 'plugins' },
      });
      mocks.pluginsList.mockResolvedValue({
        pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin],
      });
      mocks.deletePlugin.mockResolvedValue(Object.keys(patch).length
        ? { ...deleted, ...patch }
        : { status: '', restartRequired: false });
      await renderPage();
      await act(async () => {
        await getMenuItem('reinstall').onClick?.();
      });
      await act(async () => {
        await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      });
      expect(mocks.deletePlugin).toHaveBeenCalledOnce();
      expect(mocks.storeInstall).not.toHaveBeenCalled();
      expect(mocks.noop).toHaveBeenCalledWith(
        expect.stringContaining(enLocale.plugin_operation.delete_unknown), 'warning'
      );
      expect(JSON.stringify(renderer!.toJSON())).toContain(enLocale.plugin_operation.unknown);
      expect(renderer!.root.findByType(PluginReinstallConfirmModal).props.open).toBe(false);
    }
  );

  it.each([401, 403])(
    'resets catalog and shows error without continuing reinstall when delete returns HTTP %s',
    async (status) => {
      mocks.catalog.reset.mockReset();
      const store = {
        plugins: [matchedEntryA],
        sources: [],
        sourceErrors: [],
        pluginsEnabled: true,
        pluginsDir: 'plugins',
      };
      mocks.storeList.mockResolvedValue(store);
      mocks.pluginsList.mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [installedPlugin],
      });
      mocks.deletePlugin.mockRejectedValueOnce(
        Object.assign(new Error(`access denied (${status})`), { status })
      );
      await renderPage();
      await act(async () => {
        await getMenuItem('reinstall').onClick?.();
      });
      await act(async () => {
        await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      });
      expect(mocks.deletePlugin).toHaveBeenCalledOnce();
      expect(mocks.storeInstall).not.toHaveBeenCalled();
      expect(mocks.catalog.reset).toHaveBeenCalledOnce();
      expect(mocks.noop).not.toHaveBeenCalled();
      expect(JSON.stringify(renderer!.toJSON())).toContain(`access denied (${status})`);
    }
  );

  it('02/03/09: always selects matched A over different B regardless of [B, A] order and even when an unrelated source fails', async () => {
    const storeBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [
        { id: 'mirror-b', name: 'Mirror B', url: 'https://mirror-b.example/registry.json' },
        { id: 'cpamp', name: 'CPAMP Plugins Store', url: '', isCpamp: true },
      ],
      sourceErrors: [
        { sourceId: 'unrelated-source', sourceName: 'Down Source', sourceUrl: '', message: '503' },
      ],
      // Deliberately put different B BEFORE matched A!
      plugins: [differentEntryB, matchedEntryA],
    };
    const storeAfterDelete = {
      ...storeBefore,
      plugins: [
        { ...differentEntryB, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
        { ...matchedEntryA, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
      ],
    };
    mocks.storeList
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete)
      .mockResolvedValue({
        ...storeBefore,
        plugins: [{ ...matchedEntryA, installedVersion: '1.2.0' }],
      });
    const reinstalledPlugin = {
      ...installedPlugin,
      runtimeGeneration: 3,
      metadata: { ...installedPlugin.metadata!, version: '1.2.0' },
    };
    mocks.pluginsList
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [reinstalledPlugin] });

    await renderPage();

    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });

    const modal = renderer!.root.findByType(PluginReinstallConfirmModal);
    expect(modal.props.open).toBe(true);
    expect(modal.props.targetSourceLabel).toBe(enLocale.plugin_store.cpamp_source_name);
    expect(modal.props.targetVersion).toBe('v1.2.0');

    const callOrder: string[] = [];
    mocks.deletePlugin.mockImplementationOnce(async () => {
      callOrder.push('delete');
      return deleted;
    });
    mocks.storeInstall.mockImplementationOnce(async () => {
      callOrder.push('install');
      return installed;
    });

    await act(async () => {
      await modal.props.onConfirm();
      await flushPromises();
    });

    expect(callOrder).toEqual(['delete', 'install']);
    expect(mocks.noop).toHaveBeenCalledWith(enLocale.plugin_operation.verified, 'success');
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).toHaveBeenCalledWith(
      'multi-source-plugin',
      expect.objectContaining({ sourceId: 'cpamp', version: '1.2.0' })
    );
  });

  it('04/05/06/08: blocks reinstall when multiple matched, only different, unknown, or original source unreachable, while preserving independent delete', async () => {
    const scenarios = [
      {
        name: 'only-different-and-orig-unreachable',
        store: {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [{ id: 'mirror-b', name: 'Mirror B', url: '' }],
          sourceErrors: [{ sourceId: 'cpamp', sourceName: 'CPAMP', sourceUrl: '', message: 'timeout' }],
          plugins: [differentEntryB],
        },
      },
      {
        name: 'multiple-matched',
        store: {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [
            matchedEntryA,
            { ...differentEntryB, installSourceStatus: 'matched', installedSourceId: 'mirror-b' },
          ],
        },
      },
      {
        name: 'unknown-single-candidate',
        store: {
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          sources: [],
          sourceErrors: [],
          plugins: [{ ...matchedEntryA, installedSourceId: '', installSourceStatus: 'unknown' }],
        },
      },
    ];

    for (const scenario of scenarios) {
      mocks.storeList.mockReset().mockResolvedValue(scenario.store);
      mocks.pluginsList.mockReset().mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [installedPlugin],
      });
      mocks.deletePlugin.mockReset().mockResolvedValue({ status: 'ok', restartRequired: false });
      mocks.storeInstall.mockReset();
      mocks.showConfirmation.mockReset();
      mocks.noop.mockReset();
      if (renderer) {
        await act(async () => {
          renderer?.unmount();
        });
        renderer = undefined;
      }
      await renderPage();

      await act(async () => {
        await getMenuItem('reinstall').onClick?.();
        await flushPromises();
      });

      expect(renderer!.root.findByType(PluginReinstallConfirmModal).props.open).toBe(false);
      expect(mocks.deletePlugin).not.toHaveBeenCalled();
      expect(mocks.storeInstall).not.toHaveBeenCalled();
      expect(mocks.noop).toHaveBeenCalledWith(expect.any(String), 'warning');

      // Independent uninstall remains fully enabled and functional!
      const deleteItem = getMenuItem('delete');
      expect(deleteItem.disabled).toBe(false);
      act(() => {
        deleteItem.onClick?.();
      });
      expect(mocks.showConfirmation).toHaveBeenCalledTimes(1);
    }
  });

  it('16: aborts reinstall with zero writes when provenance or version drifts after confirmation opens', async () => {
    const storeBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'cpamp', name: 'CPAMP Plugins Store', url: '', isCpamp: true }],
      sourceErrors: [],
      plugins: [matchedEntryA],
    };
    const storeDrifted = {
      ...storeBefore,
      plugins: [{ ...matchedEntryA, installSourceStatus: 'different', installedSourceId: 'mirror-b' }],
    };
    mocks.storeList
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeDrifted);
    mocks.pluginsList.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [installedPlugin],
    });

    await renderPage();
    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });

    const modal = renderer!.root.findByType(PluginReinstallConfirmModal);
    expect(modal.props.open).toBe(true);

    await act(async () => {
      await modal.props.onConfirm();
      await flushPromises();
    });

    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.storeInstall).not.toHaveBeenCalled();
    expect(mocks.noop).toHaveBeenCalledWith(
      enLocale.plugin_store.stale_confirm_provenance_changed,
      'warning'
    );
  });

  it('18/19/20: stops on delete error, delete restartRequired, post-delete leftover, and reports accurate post-delete install failure without switching sources', async () => {
    const storeBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'cpamp', name: 'CPAMP Plugins Store', url: '', isCpamp: true }],
      sourceErrors: [],
      plugins: [matchedEntryA, differentEntryB],
    };
    const storeAfterDelete = {
      ...storeBefore,
      plugins: [
        { ...matchedEntryA, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
        { ...differentEntryB, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
      ],
    };

    // Case 18: deletePlugin rejects -> 0 storeInstall calls.
    mocks.storeList.mockResolvedValueOnce(storeBefore).mockResolvedValueOnce(storeBefore);
    mocks.pluginsList.mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] });
    mocks.deletePlugin.mockRejectedValueOnce(new Error('disk busy'));
    await renderPage();
    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).not.toHaveBeenCalled();

    // Case 19: deletePlugin returns restartRequired -> 0 storeInstall calls.
    mocks.deletePlugin.mockReset().mockResolvedValueOnce({ ...deleted, restartRequired: true });
    mocks.storeInstall.mockReset();
    mocks.storeList.mockReset().mockResolvedValue(storeBefore);
    mocks.pluginsList.mockReset().mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] });
    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).not.toHaveBeenCalled();

    // Case 20: deletePlugin succeeds, post-delete clean, storeInstall returns structured CPA rejection -> accurate error, 0 fallback source calls.
    mocks.deletePlugin.mockReset().mockResolvedValueOnce(deleted);
    mocks.storeInstall.mockReset().mockRejectedValueOnce(
      Object.assign(new Error('release download failed'), {
        status: 502,
        data: { error: 'plugin_not_found', message: 'release not found' },
      })
    );
    mocks.noop.mockReset();
    mocks.storeList
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });

    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });

    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).toHaveBeenCalledWith(
      'multi-source-plugin',
      expect.objectContaining({ sourceId: 'cpamp', version: '1.2.0' })
    );
    expect(mocks.noop).toHaveBeenCalledWith(
      expect.stringContaining(enLocale.plugin_operation.cleared),
      'error'
    );

    // Case 20b: storeInstall rejects (e.g. config_save_failed) AFTER binary landed -> reconcile finds local file -> warning (NOT "already deleted")!
    mocks.deletePlugin.mockReset().mockResolvedValueOnce(deleted);
    mocks.storeInstall.mockReset().mockRejectedValueOnce({ status: 500, data: { error: 'config_save_failed' } });
    mocks.noop.mockReset();
    mocks.storeList
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] });

    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });

    expect(mocks.noop).toHaveBeenCalledWith(
      expect.stringContaining(enLocale.plugin_operation.partial),
      'warning'
    );
    expect(mocks.noop).not.toHaveBeenCalledWith(
      expect.stringContaining('already deleted'),
      'error'
    );

    // Case 20c: transport timeout/lost response (no HTTP status) with empty /plugins read -> stay unknown warning (CPA may still be writing).
    mocks.deletePlugin.mockReset().mockResolvedValueOnce(deleted);
    mocks.storeInstall.mockReset().mockRejectedValueOnce(new Error('network timeout'));
    mocks.noop.mockReset();
    mocks.storeList
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });

    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });

    expect(mocks.noop).toHaveBeenCalledWith(
      [enLocale.plugin_operation.partial, enLocale.plugin_operation.install_unknown, enLocale.plugin_operation.cleared].join(' · '),
      'warning'
    );
    expect(mocks.noop).not.toHaveBeenCalledWith(
      expect.stringContaining('already deleted'),
      'error'
    );

    // Case 20d: gateway/proxy status-only 502 and 504 with empty /plugins read -> stay unknown warning (CPA may still be writing).
    for (const gatewayErr of [
      Object.assign(new Error('upstream management request failed'), {
        status: 502,
        data: { error: 'upstream management request failed' },
      }),
      Object.assign(new Error('Gateway Timeout'), { status: 504 }),
    ]) {
      mocks.deletePlugin.mockReset().mockResolvedValueOnce(deleted);
      mocks.storeInstall.mockReset().mockRejectedValueOnce(gatewayErr);
      mocks.noop.mockReset();
      mocks.storeList
        .mockReset()
        .mockResolvedValueOnce(storeBefore)
        .mockResolvedValueOnce(storeBefore)
        .mockResolvedValueOnce(storeAfterDelete);
      mocks.pluginsList
        .mockReset()
        .mockResolvedValueOnce({
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [installedPlugin],
        })
        .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
        .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });

      await act(async () => {
        await getMenuItem('reinstall').onClick?.();
        await flushPromises();
      });
      await act(async () => {
        await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
        await flushPromises();
      });

      expect(mocks.noop).toHaveBeenCalledWith(
        [enLocale.plugin_operation.partial, enLocale.plugin_operation.install_unknown, enLocale.plugin_operation.cleared].join(' · '),
        'warning'
      );
      expect(mocks.noop).not.toHaveBeenCalledWith(
        expect.stringContaining('already deleted'),
        'error'
      );
    }
  });

  it('21/22: disables reinstall immediately for disabled plugins and blocks same-tick duplicate submit', async () => {
    await renderPage({ ...installedPlugin, enabled: false, effectiveEnabled: false });
    const disabledReinstall = getMenuItem('reinstall');
    expect(disabledReinstall.disabled).toBe(true);
    expect(mocks.storeList).not.toHaveBeenCalled();
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.storeInstall).not.toHaveBeenCalled();

    // Re-render enabled plugin and test same-tick double confirmation submit.
    await act(async () => {
      renderer?.unmount();
    });
    const storeBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'cpamp', name: 'CPAMP Plugins Store', url: '', isCpamp: true }],
      sourceErrors: [],
      plugins: [matchedEntryA],
    };
    const storeAfterDelete = {
      ...storeBefore,
      plugins: [{ ...matchedEntryA, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' }],
    };
    mocks.storeList
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete);
    const reinstalledPlugin = {
      ...installedPlugin,
      runtimeGeneration: 3,
      metadata: { ...installedPlugin.metadata!, version: '1.2.0' },
    };
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [reinstalledPlugin] });

    await renderPage(installedPlugin);
    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });

    const modal = renderer!.root.findByType(PluginReinstallConfirmModal);
    await act(async () => {
      const p1 = modal.props.onConfirm();
      const p2 = modal.props.onConfirm();
      await Promise.all([p1, p2]);
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.storeInstall).toHaveBeenCalledTimes(1);
  });

  it('separates post-delete verify failure, post-install sync failure, and standalone delete local drift', async () => {
    // 1. Standalone delete aborts if local version changed between confirm open and submit.
    mocks.pluginsList.mockReset().mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [
        {
          ...installedPlugin,
          metadata: { ...installedPlugin.metadata!, version: '2.0.0' },
        },
      ],
    });
    mocks.showConfirmation.mockReset().mockImplementationOnce(({ onConfirm }) => {
      void onConfirm?.();
    });

    await renderPage(installedPlugin);
    await act(async () => {
      getMenuItem('delete').onClick?.();
      await flushPromises();
    });
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.noop).toHaveBeenCalledWith(
      enLocale.plugin_store.stale_confirm_provenance_changed,
      'warning'
    );

    // 2. Post-install sync failure after storeInstall succeeds emits warning, NOT "already deleted".
    mocks.noop.mockReset();
    mocks.deletePlugin.mockReset().mockResolvedValueOnce(deleted);
    mocks.storeInstall.mockReset().mockResolvedValueOnce(installed);
    const storeBefore = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'cpamp', name: 'CPAMP', url: '' }],
      sourceErrors: [],
      plugins: [matchedEntryA],
    };
    const storeAfterDelete = {
      ...storeBefore,
      plugins: [
        {
          ...matchedEntryA,
          installed: false,
          configured: false,
          registered: false,
          effectiveEnabled: false,
          installedVersion: '',
          installedSourceId: '',
          enabled: false,
          installSourceStatus: '',
        },
      ],
    };
    mocks.storeList
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedPlugin] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockRejectedValue(new Error('network blip after install'));
    mocks.catalog.ensureLoaded.mockRejectedValueOnce(new Error('network blip after install'));

    await act(async () => {
      await getMenuItem('reinstall').onClick?.();
      await flushPromises();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });

    expect(mocks.storeInstall).toHaveBeenCalledTimes(1);
    expect(mocks.noop).toHaveBeenCalledWith(
      expect.stringContaining(enLocale.plugin_operation.read_failed),
      'warning'
    );
    expect(mocks.noop).not.toHaveBeenCalledWith(
      expect.stringContaining('already deleted'),
      'error'
    );
  });
});
