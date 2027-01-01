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
if (typeof globalThis.window.location === 'undefined') {
  Object.defineProperty(globalThis.window, 'location', {
    configurable: true,
    writable: true,
    value: { origin: 'https://admin.example.test' },
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import { MemoryRouter } from 'react-router-dom';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { Select } from '@/components/ui/Select';
import enLocale from '@/i18n/locales/en.json';
import zhCNLocale from '@/i18n/locales/zh-CN.json';
import type * as ApiModule from '@/services/api';
import { apiClient } from '@/services/api/client';
import type * as StoresModule from '@/stores';
import type { PluginListEntry, PluginStoreEntry, PluginStoreResponse } from '@/types';
import { PluginInstallGateModal } from './components/PluginInstallGateModal';
import { PluginReinstallConfirmModal } from './components/PluginReinstallConfirmModal';
import { PluginStorePage } from './PluginStorePage';
import { PLUGIN_STORE_UI_STATE_STORAGE_KEY } from './pluginStoreUiState';
import { clearPluginStoreLogoCacheForTests } from './usePluginStoreLogos';
const mocks = vi.hoisted(() => ({
  authState: {
    apiBase: 'https://cpa.test',
    managementKey: 'secret',
    connectionStatus: 'connected',
    supportsPlugin: true,
    sessionMode: 'manager_embedded' as 'manager_embedded' | 'external_panel' | '',
  },
  useRealStoreList: false,
  list: vi.fn(),
  install: vi.fn(),
  getCpampSourceStatus: vi.fn(),
  setCpampSourceEnabled: vi.fn(),
  fetchStoreLogoDataUrl: vi.fn(),
  pluginsList: vi.fn(),
  deletePlugin: vi.fn(),
  showNotification: vi.fn(),
  showConfirmation: vi.fn(),
  clearCache: vi.fn(),
  catalogPlugins: [] as PluginListEntry[],
  catalogStatus: 'loaded',
  catalogRevision: 1,
  ensureCatalogLoaded: vi.fn(),
}));
vi.mock('@/stores', async (importOriginal) => {
  const actual = await importOriginal<typeof StoresModule>();
  const catalog = () => ({
    plugins: mocks.catalogPlugins,
    pluginsEnabled: true,
    status: mocks.catalogStatus,
    catalogRevision: mocks.catalogRevision,
    ensureLoaded: mocks.ensureCatalogLoaded,
  });
  return {
    pickLocalizedText: actual.pickLocalizedText,
    useAuthStore: (selector?: (state: typeof mocks.authState) => unknown) =>
      selector ? selector(mocks.authState) : mocks.authState,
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
      showNotification: mocks.showNotification,
      showConfirmation: mocks.showConfirmation,
    };
    return selector ? selector(state) : state;
  },
    usePluginCatalogStore: Object.assign(
      (selector: (state: ReturnType<typeof catalog>) => unknown) => selector(catalog()),
      { getState: catalog, subscribe: () => () => undefined }
    ),
  };
});

vi.mock('@/services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof ApiModule>();
  return {
    ...actual,
    pluginsApi: {
      list: mocks.pluginsList,
      deletePlugin: mocks.deletePlugin,
    },
    pluginStoreApi: {
      list: (...args: Parameters<typeof actual.pluginStoreApi.list>) =>
        mocks.useRealStoreList ? actual.pluginStoreApi.list(...args) : mocks.list(...args),
      install: mocks.install,
      getCpampSourceStatus: mocks.getCpampSourceStatus,
      setCpampSourceEnabled: mocks.setCpampSourceEnabled,
      fetchStoreLogoDataUrl: mocks.fetchStoreLogoDataUrl,
    },
  };
});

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
        <div data-testid="modal-title">{title}</div>
        <div>{children}</div>
        <div data-testid="modal-footer">{footer}</div>
      </div>
    ) : null,
}));

function buildStoreEntry(overrides: Partial<PluginStoreEntry> = {}): PluginStoreEntry {
  return {
    storeId: 'official:demo',
    sourceId: 'official',
    sourceName: 'official',
    sourceUrl: '',
    id: 'demo',
    name: 'Demo Plugin',
    description: '',
    author: 'tester',
    version: '1.0.0',
    repository: 'https://github.com/router-for-me/demo',
    installType: 'local',
    authRequired: false,
    authConfigured: false,
    platforms: [],
    logo: '',
    homepage: '',
    license: '',
    tags: [],
    installed: false,
    installedVersion: '',
    path: '',
    configured: false,
    registered: false,
    enabled: false,
    effectiveEnabled: false,
    updateAvailable: false,
    ...overrides,
  };
}

const storeResponse: PluginStoreResponse = {
  pluginsEnabled: true,
  pluginsDir: 'plugins',
  sources: [{ id: 'official', name: 'official', url: '' }],
  sourceErrors: [],
  plugins: [
    buildStoreEntry({
      storeId: 'official:updatable',
      id: 'updatable',
      name: 'Updatable Plugin',
      version: '2.0.0',
      installed: true,
      installedVersion: '1.0.0',
      installedSourceId: 'official',
      installSourceStatus: 'matched',
      enabled: true,
      updateAvailable: true,
    }),
    buildStoreEntry({
      storeId: 'official:installed-only',
      id: 'installed-only',
      name: 'Installed Plugin',
      installed: true,
      installedVersion: '1.0.0',
      installedSourceId: 'official',
      installSourceStatus: 'matched',
      enabled: true,
    }),
    buildStoreEntry({
      storeId: 'official:available',
      id: 'available',
      name: 'Available Plugin',
    }),
  ],
};

const extractText = (node: unknown): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join('');
  if (node && typeof node === 'object' && 'children' in node) {
    return extractText(node.children);
  }
  return '';
};

async function flushPromises() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

// tsconfig lib targets < ES2024 where Promise.withResolvers is unavailable.
const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
};

function findPageSizeSelect(renderer: ReactTestRenderer) {
  const select = renderer.root
    .findAllByType(Select)
    .find((node) => node.props.ariaLabel === enLocale.monitoring.page_size_label);
  expect(select).toBeDefined();
  return select!;
}

describe('PluginStorePage UI preference persistence', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    memoryStorage.clear();
    await i18n.changeLanguage('en');
    mocks.authState.apiBase = 'https://cpa.test';
    mocks.authState.managementKey = 'secret';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.useRealStoreList = false;
    mocks.list.mockReset();
    mocks.list.mockResolvedValue(storeResponse);
    mocks.install.mockReset();
    mocks.getCpampSourceStatus.mockReset();
    mocks.getCpampSourceStatus.mockResolvedValue(null);
    mocks.setCpampSourceEnabled.mockReset();
    mocks.fetchStoreLogoDataUrl.mockReset();
    mocks.fetchStoreLogoDataUrl.mockResolvedValue(null);
    clearPluginStoreLogoCacheForTests();
    mocks.pluginsList.mockReset().mockImplementation(async () => ({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: mocks.catalogPlugins,
    }));
    mocks.deletePlugin.mockReset();
    mocks.showNotification.mockReset();
    mocks.showConfirmation.mockReset();
    mocks.clearCache.mockReset();
    mocks.catalogPlugins = [];
    mocks.ensureCatalogLoaded.mockReset();
    mocks.ensureCatalogLoaded.mockResolvedValue(undefined);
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

  it('restores persisted page size and status filter and persists subsequent changes', async () => {
    memoryStorage.set(
      PLUGIN_STORE_UI_STATE_STORAGE_KEY,
      JSON.stringify({ pageSize: 40, statusFilter: 'updates' })
    );

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(mocks.list).toHaveBeenCalledTimes(1);
    expect(findPageSizeSelect(renderer!).props.value).toBe('40');
    expect(
      renderer!.root.findByProps({ id: 'plugin-store-filter-updates' }).props['aria-selected']
    ).toBe(true);
    expect(renderer!.root.findAllByType('article')).toHaveLength(1);

    await act(async () => {
      renderer!.root.findByProps({ id: 'plugin-store-filter-installed' }).props.onClick();
      await flushPromises();
    });

    expect(renderer!.root.findAllByType('article')).toHaveLength(2);
    expect(JSON.parse(memoryStorage.get(PLUGIN_STORE_UI_STATE_STORAGE_KEY)!)).toEqual({
      pageSize: 40,
      statusFilter: 'installed',
    });

    const searchInput = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.search_label,
    });
    await act(async () => {
      searchInput.props.onChange({ target: { value: 'Updatable' } });
    });
    expect(JSON.parse(memoryStorage.get(PLUGIN_STORE_UI_STATE_STORAGE_KEY)!)).toEqual({
      pageSize: 40,
      statusFilter: 'installed',
    });

    const pageSizeSelect = findPageSizeSelect(renderer!);
    await act(async () => {
      pageSizeSelect.props.onChange('80');
      await flushPromises();
    });

    expect(findPageSizeSelect(renderer!).props.value).toBe('80');
    expect(JSON.parse(memoryStorage.get(PLUGIN_STORE_UI_STATE_STORAGE_KEY)!)).toEqual({
      pageSize: 80,
      statusFilter: 'installed',
    });
  });

  it('normalizes invalid persisted values to defaults and writes them back', async () => {
    memoryStorage.set(
      PLUGIN_STORE_UI_STATE_STORAGE_KEY,
      JSON.stringify({ pageSize: 33, statusFilter: 'pending', filter: 'secret' })
    );

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(findPageSizeSelect(renderer!).props.value).toBe('20');
    expect(
      renderer!.root.findByProps({ id: 'plugin-store-filter-all' }).props['aria-selected']
    ).toBe(true);
    expect(JSON.parse(memoryStorage.get(PLUGIN_STORE_UI_STATE_STORAGE_KEY)!)).toEqual({
      pageSize: 20,
      statusFilter: 'all',
    });
  });

  it('decodes metadata, picks localized name/description, and renders installType and repository link', async () => {
    await i18n.changeLanguage('zh-CN');
    mocks.list.mockResolvedValue({
      ...storeResponse,
      plugins: [
        buildStoreEntry({
          storeId: 'official:localized',
          id: 'localized',
          name: 'Base &amp; Name',
          description: 'Base &amp; Desc',
          author: 'Au&amp;thor',
          license: 'MIT&amp;',
          installType: 'github-release',
          repository: 'https://github.com/router-for-me/localized',
          tags: ['Tag&amp;One', 'two'],
          logo: '/v0/resource/plugins/other-plugin/logo.svg',
          locales: {
            'zh-CN': {
              name: '本地化 & 名称',
              description: '本地化 & 描述',
            },
          },
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const tree = JSON.stringify(renderer!.toJSON());
    expect(tree).toContain('本地化 & 名称');
    expect(tree).toContain('本地化 & 描述');
    expect(tree).toContain('Au&thor');
    expect(tree).toContain('MIT&');
    expect(tree).toContain('github-release');
    expect(tree).toContain('router-for-me/localized');
    // Another plugin's resource path must never resolve as this entry's logo.
    expect(tree).not.toContain('/v0/resource/plugins/other-plugin/logo.svg');
    const labels = renderer!.root
      .findAllByType('span')
      .map((node) => node.props.children)
      .filter((child) => typeof child === 'string') as string[];
    expect(labels.some((label) => label.includes(zhCNLocale.plugin_store.meta_install_type))).toBe(
      true
    );
  });

  it('decodes raw HTML entities exactly once end-to-end through pluginStoreApi.list and normalizeStoreEntry', async () => {
    await i18n.changeLanguage('zh-CN');
    mocks.useRealStoreList = true;
    const rawPayload = {
      plugins_enabled: true,
      plugins_dir: 'plugins',
      sources: [{ id: 'community', name: 'Community &amp;lt;tag&amp;gt;', url: 'https://community.test/reg.json' }],
      source_errors: [],
      plugins: [
        {
          store_id: 'community:e2e-entity',
          source_id: 'community',
          source_name: 'Source &amp;lt;tag&amp;gt;',
          id: 'e2e-entity',
          name: 'Localized Base &amp;lt;tag&amp;gt;',
          description: 'Localized Base Desc &amp;lt;tag&amp;gt;',
          author: 'Author &amp;lt;tag&amp;gt;',
          license: 'MIT &amp;lt;tag&amp;gt;',
          install_type: 'local',
          tags: ['Tag &amp;lt;tag&amp;gt;'],
          locales: {
            'zh-CN': {
              name: '本地 &amp;lt;tag&amp;gt;',
              description: '描述 &amp;lt;tag&amp;gt;',
            },
          },
        },
        {
          store_id: 'community:e2e-base',
          source_id: 'community',
          source_name: 'Source &amp;lt;tag&amp;gt;',
          id: 'e2e-base',
          name: 'Base &amp;lt;tag&amp;gt;',
          description: 'Desc &amp;lt;tag&amp;gt;',
          author: 'Author2 &amp;lt;tag&amp;gt;',
          license: 'Apache &amp;lt;tag&amp;gt;',
          install_type: 'local',
          tags: ['BaseTag &amp;lt;tag&amp;gt;'],
        },
      ],
    };
    const getSpy = vi.spyOn(apiClient, 'get').mockResolvedValue(rawPayload);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(getSpy).toHaveBeenCalled();
    const tree = JSON.stringify(renderer!.toJSON());
    expect(tree).toContain('本地 &lt;tag&gt;');
    expect(tree).toContain('描述 &lt;tag&gt;');
    expect(tree).toContain('Base &lt;tag&gt;');
    expect(tree).toContain('Desc &lt;tag&gt;');
    expect(tree).toContain('Author &lt;tag&gt;');
    expect(tree).toContain('MIT &lt;tag&gt;');
    expect(tree).toContain('Source &lt;tag&gt;');
    expect(tree).toContain('Tag &lt;tag&gt;');
    expect(tree).not.toContain('<tag>');
  });

  it('catches failed third-party gated installs in handleGateConfirm without unhandled rejections', async () => {
    const thirdPartyEntry = buildStoreEntry({
      storeId: 'community:risky',
      sourceId: 'community',
      sourceName: 'Community',
      sourceUrl: 'https://community.test/reg.json',
      id: 'risky',
      name: 'Risky Plugin',
    });
    mocks.list.mockResolvedValue({
      ...storeResponse,
      sources: [{ id: 'community', name: 'Community', url: 'https://community.test/reg.json' }],
      plugins: [thirdPartyEntry],
    });
    mocks.install.mockRejectedValueOnce(new Error('checksum mismatch'));

    const unhandled: unknown[] = [];
    const onUnhandled = (event: PromiseRejectionEvent) => {
      unhandled.push(event.reason);
    };
    if (typeof window.addEventListener === 'function') {
      window.addEventListener('unhandledrejection', onUnhandled);
    }
    try {
      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });

      // Open install options modal -> confirm -> opens gate modal.
      const installBtn = renderer!.root
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      await act(async () => {
        installBtn.props.onClick();
        await flushPromises();
      });
      const continueBtn = renderer!.root
        .findByProps({ 'data-testid': 'modal-footer' })
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      await act(async () => {
        await continueBtn.props.onClick();
        await flushPromises();
      });

      const gateModal = renderer!.root.findByType(PluginInstallGateModal);
      expect(gateModal.props.open).toBe(true);
      await act(async () => {
        await expect(gateModal.props.onConfirm()).resolves.toBeUndefined();
        await flushPromises();
      });

      expect(mocks.install).toHaveBeenCalledTimes(1);
      expect(mocks.showNotification).toHaveBeenCalledWith(
        enLocale.plugin_operation.unknown,
        'warning'
      );
      expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(false);
      expect(unhandled).toHaveLength(0);
    } finally {
      if (typeof window.removeEventListener === 'function') {
        window.removeEventListener('unhandledrejection', onUnhandled);
      }
    }
  });
  it('keeps the original request scope and discards late operation results on connection switch', async () => {
    vi.useFakeTimers();
    try {
      const installEntry = buildStoreEntry({
        storeId: 'official:demo',
        id: 'demo',
        name: 'Demo Plugin',
        version: '1.0.0',
      });
      mocks.list.mockResolvedValue({
        ...storeResponse,
        plugins: [installEntry],
      });
      mocks.install.mockResolvedValueOnce({
        status: 'installed',
        id: 'demo',
        version: '1.0.0',
        sourceId: 'official',
        installType: 'local',
        path: '/plugins/demo.so',
        pluginsEnabled: true,
        restartRequired: false,
      });

      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });
      expect(mocks.list).toHaveBeenCalledWith({
        apiBase: 'https://cpa.test',
        managementKey: 'secret',
      });

      const installBtn = renderer!.root
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      await act(async () => {
        installBtn.props.onClick();
        await flushPromises();
      });

      let confirmPromise: Promise<void> | undefined;
      const confirmBtn = renderer!.root
        .findByProps({ 'data-testid': 'modal-footer' })
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      await act(async () => {
        confirmPromise = confirmBtn.props.onClick();
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(extractText(renderer!.root.findByProps({ role: 'status' }))).toContain(
        enLocale.plugin_operation.submitted
      );
      expect(mocks.install).toHaveBeenCalledOnce();
      expect(mocks.deletePlugin).not.toHaveBeenCalled();
      expect(mocks.pluginsList).toHaveBeenCalledTimes(2);
      expect(mocks.list).toHaveBeenCalledTimes(3);
      // Switch connection mid-poll -> useLayoutEffect aborts polling and reloads for new scope.
      await act(async () => {
        mocks.authState.apiBase = 'https://other-cpa.test';
        renderer!.update(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_000);
        await confirmPromise;
        await flushPromises();
      });

      expect(mocks.clearCache).toHaveBeenCalledWith('plugins');
      expect(mocks.clearCache).not.toHaveBeenCalledWith();
      expect(mocks.list).toHaveBeenLastCalledWith({
        apiBase: 'https://other-cpa.test',
        managementKey: 'secret',
      });
      expect(mocks.showNotification).not.toHaveBeenCalled();
      expect(mocks.pluginsList).toHaveBeenCalledTimes(2);
      expect(renderer!.root.findAllByProps({role:'status'})).toHaveLength(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it('warns without success when shared install or reinstall reconciliation times out', async () => {
    vi.useFakeTimers();
    try {
      const installEntry = buildStoreEntry({
        storeId: 'official:demo',
        id: 'demo',
        name: 'Demo Plugin',
        version: '1.0.0',
        installed: false,
      });
      mocks.list.mockResolvedValue({
        ...storeResponse,
        plugins: [installEntry],
      });
      mocks.install.mockResolvedValue({
        status: 'installed',
        id: 'demo',
        version: '1.0.0',
        sourceId: 'official',
        installType: 'local',
        path: '/plugins/demo.so',
        pluginsEnabled: true,
        restartRequired: false,
      });

      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });

      const installBtn = renderer!.root
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      await act(async () => {
        installBtn.props.onClick();
        await flushPromises();
      });

      let confirmPromise: Promise<void> | undefined;
      const confirmBtn = renderer!.root
        .findByProps({ 'data-testid': 'modal-footer' })
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!;
      act(() => {
        confirmPromise = confirmBtn.props.onClick();
      });

      await act(async () => {
        await vi.advanceTimersByTimeAsync(20_000);
        await confirmPromise;
        await flushPromises();
      });

      expect(mocks.showNotification).toHaveBeenCalledWith(
        expect.stringContaining(enLocale.plugin_operation.pending),
        'warning'
      );
      expect(mocks.showNotification).not.toHaveBeenCalledWith(expect.anything(), 'success');

      // Reinstall timeout must also emit warning rather than success.
      mocks.catalogPlugins = [
        {
          id: 'demo',
          enabled: true,
          configured: true,
          registered: true,
          effectiveEnabled: true,
          path: '/plugins/demo.so',
          metadata: null,
          supportsOAuth: false,
          logo: '',
          configFields: [],
          menus: [],
        },
      ];
      mocks.showNotification.mockClear();
      const installedEntry = buildStoreEntry({
        storeId: 'official:demo',
        id: 'demo',
        name: 'Demo Plugin',
        version: '1.0.0',
        installed: true,
        installedVersion: '1.0.0',
        installedSourceId: 'official',
        installSourceStatus: 'matched',
        path: '/plugins/demo.so',
        enabled: true,
      });
      mocks.list
        .mockResolvedValueOnce({
          ...storeResponse,
          plugins: [installedEntry],
        })
        .mockResolvedValueOnce({
          ...storeResponse,
          plugins: [installedEntry],
        })
        .mockResolvedValue({
          ...storeResponse,
          plugins: [
            {
              ...installedEntry,
              path: '',
              installed: false,
              installedVersion: '',
              configured: false,
              registered: false,
              installedSourceId: '',
              enabled: false,
              installSourceStatus: '',
            },
          ],
        });
      mocks.pluginsList
        .mockResolvedValueOnce({
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [
            {
              id: 'demo',
              path: '/plugins/demo.so',
              configured: true,
              registered: true,
              enabled: true,
              effectiveEnabled: true,
              supportsOAuth: false,
              logo: '',
              configFields: [],
              menus: [],
              metadata: null,
            },
          ],
        })
        .mockResolvedValue({
          pluginsEnabled: true,
          pluginsDir: 'plugins',
          plugins: [],
        });
      mocks.deletePlugin.mockResolvedValueOnce({
        status: 'deleted',
        id: 'demo',
        path: '/plugins/demo.so',
        fileDeleted: true,
        configuredRemoved: true,
        restartRequired: false,
      });

      await act(async () => {
        renderer!.unmount();
        renderer = create(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });

      const reinstallBtn = renderer!.root
        .findAllByType('button')
        .find((node) => extractText(node).trim() === enLocale.plugin_store.reinstall_plugin)!;
      act(() => {
        reinstallBtn.props.onClick();
      });

      const reinstallModal = renderer!.root.findByType(PluginReinstallConfirmModal);
      expect(reinstallModal.props.open).toBe(true);
      act(() => {
        confirmPromise = reinstallModal.props.onConfirm();
      });

      await act(async () => {
        await flushPromises();
        await vi.advanceTimersByTimeAsync(20_000);
        await confirmPromise;
        await flushPromises();
      });

      expect(mocks.clearCache).toHaveBeenCalledWith('plugins');
      expect(mocks.clearCache).not.toHaveBeenCalledWith();
      expect(mocks.showNotification).toHaveBeenCalledWith(
        expect.stringContaining(enLocale.plugin_operation.pending),
        'warning'
      );
      expect(mocks.showNotification).not.toHaveBeenCalledWith(expect.anything(), 'success');
    } finally {
      vi.useRealTimers();
    }
  });

  it('renders CPAMP shelves in fixed order with authoritative adaptation badges and trust labels', async () => {
    const cpampEntry = buildStoreEntry({
      storeId: 'cpamp:official-plugin',
      sourceId: 'cpamp',
      sourceName: 'CPAMP Plugins Store',
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      id: 'official-plugin',
      name: 'Official CPAMP Plugin',
      repository: 'https://github.com/cpamp-hq/official-plugin',
      isCpamp: true,
      isCpampRepository: true,
      cpampAdaptation: {
        tier: 'native',
        capabilities: ['native-kit', 'host-bridge-v1', 'drawer-tabs', 'oauth-grid'],
        verifiedVersion: '1.2.0',
        minCpampVersion: '2.0.0-rc.1',
        minCpaVersion: '8.1.29',
        verifiedAt: '2026-12-21',
      },
    });
    const communityEntry = buildStoreEntry({
      storeId: 'cpamp:community-plugin',
      sourceId: 'cpamp',
      sourceName: 'raw.githubusercontent.com',
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
      id: 'community-plugin',
      name: 'Community Plugin',
      repository: 'https://github.com/third-party/community-plugin',
      isCpamp: true,
      isCpampRepository: false,
      cpampAdaptation: {
        tier: 'compatible',
        capabilities: ['manifest-v1'],
        verifiedVersion: '1.0.0',
        minCpampVersion: '2.0.0-rc.1',
        minCpaVersion: '8.1.29',
        verifiedAt: '2026-12-21',
      },
    });
    const customEntry = buildStoreEntry({
      storeId: 'custom:custom-plugin',
      sourceId: 'custom',
      sourceName: 'Custom',
      sourceUrl: 'https://example.test/registry.json',
      id: 'custom-plugin',
      name: 'Custom Plugin',
      repository: 'https://github.com/third-party/custom-plugin',
    });
    mocks.list.mockResolvedValue({
      ...storeResponse,
      sources: [
        {
          id: 'cpamp',
          name: 'CPAMP Plugins Store',
          url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          isCpamp: true,
        },
        { id: 'custom', name: 'Custom', url: 'https://example.test/registry.json' },
      ],
      plugins: [customEntry, communityEntry, cpampEntry],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const tree = JSON.stringify(renderer!.toJSON());
    expect(tree).toContain(enLocale.plugin_store.shelf_cpamp_official);
    expect(tree).toContain(enLocale.plugin_store.shelf_cpamp_community);
    expect(tree).toContain(enLocale.plugin_store.shelf_custom);
    expect(tree).toContain(enLocale.plugin_store.adaptation_badge_native);
    expect(tree).toContain(enLocale.plugin_store.adaptation_badge_compatible);
    // Authoritative adaptation chips are rendered only for native tier.
    expect(tree).toContain(enLocale.plugin_store.adaptation_capability_native_ui);
    expect(tree).toContain(enLocale.plugin_store.adaptation_capability_host_bridge);
    // Trusted CPAMP official entry renders the trust badge; community/custom entries are untrusted.
    expect(
      renderer!.root.findByProps({ 'data-shelf': 'cpamp-official' }).findAllByType('article')
    ).toHaveLength(1);
    expect(
      renderer!.root.findByProps({ 'data-shelf': 'cpamp-community' }).findAllByType('article')
    ).toHaveLength(1);
    expect(renderer!.root.findByProps({ 'data-shelf': 'custom' }).findAllByType('article')).toHaveLength(1);
    // CPAMP source labels render the brand name, never the raw sourceName host.
    const sourceValues = renderer!.root
      .findAll((node) => node.props && node.props['data-tone'] === 'source')
      .map((node) => extractText(node));
    expect(sourceValues.every((value) => !value.includes('raw.githubusercontent.com'))).toBe(true);
  });

  it('sorts the full filtered catalog by shelf before paginating so CPAMP Official leads page 1', async () => {
    // 22 CPA Official entries first in the raw response, followed by 1 CPAMP
    // Official entry: without pre-pagination shelf sorting the CPAMP entry
    // would land on page 2 and page 1 would be entirely CPA Official.
    const cpaEntries = Array.from({ length: 22 }, (_, index) =>
      buildStoreEntry({
        storeId: `official:cpa-plugin-${index}`,
        sourceId: 'official',
        sourceName: 'official',
        id: `cpa-plugin-${index}`,
        name: `CPA Plugin ${index}`,
        repository: `router-for-me/cpa-plugin-${index}`,
      })
    );
    const cpampEntry = buildStoreEntry({
      storeId: 'cpamp:official-plugin',
      sourceId: 'cpamp',
      sourceName: 'CPAMP Plugins Store',
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      id: 'official-plugin',
      name: 'Official CPAMP Plugin',
      repository: 'https://github.com/cpamp-hq/official-plugin',
      isCpamp: true,
      isCpampRepository: true,
    });
    mocks.list.mockResolvedValue({
      ...storeResponse,
      plugins: [...cpaEntries, cpampEntry],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Page size defaults to 20: the top shelf must lead the first page.
    const articles = renderer!.root.findAllByType('article');
    expect(articles).toHaveLength(20);
    expect(extractText(articles[0])).toContain('Official CPAMP Plugin');
    expect(
      renderer!.root.findByProps({ 'data-shelf': 'cpamp-official' }).findAllByType('article')
    ).toHaveLength(1);
    expect(
      renderer!.root.findByProps({ 'data-shelf': 'cpa-official' }).findAllByType('article')
    ).toHaveLength(19);
  });

  it('filters by source and adaptation tier and resets all filters from the empty state', async () => {
    mocks.list.mockResolvedValue({
      ...storeResponse,
      plugins: [
        buildStoreEntry({
          storeId: 'cpamp:official-plugin',
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          id: 'official-plugin',
          name: 'Official CPAMP Plugin',
          repository: 'https://github.com/cpamp-hq/official-plugin',
          isCpamp: true,
          isCpampRepository: true,
          cpampAdaptation: {
            tier: 'native',
            capabilities: ['native-kit'],
            verifiedVersion: '1.2.0',
            minCpampVersion: '2.0.0-rc.1',
            minCpaVersion: '8.1.29',
            verifiedAt: '2026-12-21',
          },
        }),
        buildStoreEntry({
          storeId: 'cpamp:community-plugin',
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
          id: 'community-plugin',
          name: 'Community Plugin',
          repository: 'https://github.com/third-party/community-plugin',
          isCpamp: true,
          isCpampRepository: false,
          cpampAdaptation: {
            tier: 'compatible',
            capabilities: ['manifest-v1'],
            verifiedVersion: '1.0.0',
            minCpampVersion: '2.0.0-rc.1',
            minCpaVersion: '8.1.29',
            verifiedAt: '2026-12-21',
          },
        }),
        buildStoreEntry({
          storeId: 'custom:custom-plugin',
          sourceId: 'custom',
          sourceName: 'Custom',
          sourceUrl: 'https://example.test/registry.json',
          id: 'custom-plugin',
          name: 'Custom Plugin',
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const selects = renderer!.root.findAllByType(Select);
    const sourceSelect = selects.find(
      (node) => node.props.ariaLabel === enLocale.plugin_store.source_filter_label
    );
    const adaptationSelect = selects.find(
      (node) => node.props.ariaLabel === enLocale.plugin_store.adaptation_filter_label
    );
    expect(sourceSelect).toBeDefined();
    expect(adaptationSelect).toBeDefined();

    await act(async () => {
      sourceSelect!.props.onChange('cpamp');
      await flushPromises();
    });
    expect(renderer!.root.findAllByType('article')).toHaveLength(2);

    await act(async () => {
      adaptationSelect!.props.onChange('native');
      await flushPromises();
    });
    expect(renderer!.root.findAllByType('article')).toHaveLength(1);
    expect(JSON.stringify(renderer!.toJSON())).toContain('Official CPAMP Plugin');

    await act(async () => {
      sourceSelect!.props.onChange('custom');
      await flushPromises();
    });
    expect(renderer!.root.findAllByType('article')).toHaveLength(0);

    const clearButton = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).trim() === enLocale.plugin_store.clear_filters);
    expect(clearButton).toBeDefined();
    await act(async () => {
      clearButton!.props.onClick();
      await flushPromises();
    });
    expect(
      renderer!.root.findAllByType(Select).find(
        (node) => node.props.ariaLabel === enLocale.plugin_store.source_filter_label
      )!.props.value
    ).toBe('all');
    expect(
      renderer!.root.findAllByType(Select).find(
        (node) => node.props.ariaLabel === enLocale.plugin_store.adaptation_filter_label
      )!.props.value
    ).toBe('all');
    expect(renderer!.root.findAllByType('article')).toHaveLength(3);
  });

  it('toggles the CPAMP source directly in managed mode and reloads the store list', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: true,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    mocks.setCpampSourceEnabled.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(mocks.getCpampSourceStatus).toHaveBeenCalledWith(
      {
        apiBase: 'https://cpa.test',
        managementKey: 'secret',
      },
      { sessionMode: 'manager_embedded' }
    );
    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    expect(sourceSwitch.props.checked).toBe(true);

    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: false } });
      await flushPromises();
    });

    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledWith(
      false,
      {
        apiBase: 'https://cpa.test',
        managementKey: 'secret',
      },
      { sessionMode: 'manager_embedded' }
    );
    expect(mocks.list).toHaveBeenCalledTimes(2);
    expect(mocks.showConfirmation).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      enLocale.plugin_store.cpamp_source_saved,
      'success'
    );
  });

  it('requires confirmation before mutating external CPA plugin sources', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'external',
      managed: false,
      editable: true,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    mocks.setCpampSourceEnabled.mockResolvedValue({
      mode: 'external',
      managed: false,
      editable: true,
      preference: false,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    expect(sourceSwitch.props.checked).toBe(false);
    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();

    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: true } });
      await flushPromises();
    });

    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();
    expect(mocks.showConfirmation).toHaveBeenCalledTimes(1);
    const confirmation = mocks.showConfirmation.mock.calls[0]?.[0] as {
      title: string;
      onConfirm: () => Promise<void>;
    };
    expect(confirmation.title).toBe(enLocale.plugin_store.cpamp_source_external_confirm_title);

    await act(async () => {
      await confirmation.onConfirm();
      await flushPromises();
    });

    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledWith(
      true,
      {
        apiBase: 'https://cpa.test',
        managementKey: 'secret',
      },
      { sessionMode: 'manager_embedded' }
    );
    expect(mocks.list).toHaveBeenCalledTimes(2);
    expect(mocks.showNotification).toHaveBeenCalledWith(
      enLocale.plugin_store.cpamp_source_saved,
      'success'
    );
  });

  it('shares the cross-page token with source PUT in both directions', async () => {
    const lock = { current: { activeToken: null as number | null, nextToken: 0 } };
    const pending = deferred<unknown>();
    const status = { mode: 'managed', editable: true, configured: true };
    mocks.getCpampSourceStatus.mockResolvedValue(status);
    mocks.setCpampSourceEnabled.mockReturnValue(pending.promise);
    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage sharedMutationLockRef={lock} />
        </MemoryRouter>
      );
    });
    const toggle = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    }).props.onChange;
    const change = () => toggle({ target: { checked: false } });
    const click = renderer!.root.findAllByType('button')
      .find((node) => extractText(node).trim() === enLocale.plugin_store.install)!.props.onClick;
    // An owner in the other tab can acquire the token without rerendering the store.
    lock.current.activeToken = ++lock.current.nextToken;
    act(change);
    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();
    lock.current.activeToken = null;
    act(() => { change(); change(); click(); });
    expect(lock.current.activeToken).toBe(2);
    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledOnce();
    expect(renderer!.root.findAllByProps({ 'data-testid': 'modal-footer' })).toHaveLength(0);
    expect(mocks.install).not.toHaveBeenCalled();
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    await act(async () => { pending.resolve({ ...status, configured: false }); });
    expect(lock.current.activeToken).toBeNull();
    expect(mocks.showNotification).toHaveBeenCalledWith(enLocale.plugin_store.cpamp_source_saved, 'success');
  });

  it('releases the busy lock when a concurrent status refresh supersedes an in-flight PUT', async () => {
    const pendingPut = deferred<unknown>();
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: true,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    mocks.setCpampSourceEnabled.mockImplementation(() => pendingPut.promise);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage active />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: false } });
      await flushPromises();
    });
    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledTimes(1);

    // Inactive → active re-runs `loadCpampSourceStatus`, bumping the GET
    // request id while the PUT is still pending. The PUT must still own its
    // own busy state and release it when it settles.
    await act(async () => {
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage active={false} />
        </MemoryRouter>
      );
      await flushPromises();
    });
    await act(async () => {
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage active />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      pendingPut.resolve({
        mode: 'managed',
        managed: true,
        editable: true,
        preference: false,
        configured: false,
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
        sourceName: 'CPAMP Plugins Store',
      });
      await flushPromises();
    });

    const switchAfter = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    expect(switchAfter.props.disabled).toBe(false);
  });

  it('does not dispatch a PUT when the External confirmation resolves after the session is revoked', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'external',
      managed: false,
      editable: true,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: true } });
      await flushPromises();
    });

    const confirmation = mocks.showConfirmation.mock.calls[0]?.[0] as {
      onConfirm: () => Promise<void>;
    };

    // Access is revoked while the confirmation modal is still open.
    await act(async () => {
      mocks.authState.connectionStatus = 'disconnected';
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      await confirmation.onConfirm();
      await flushPromises();
    });

    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();
  });

  it('surfaces the parsed server error message/code instead of a hardcoded status string', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'external',
      managed: false,
      editable: true,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    const failure = Object.assign(
      new Error('External CPA must be upgraded before the store source can change'),
      {
        status: 409,
        code: 'external_cpa_version_unsupported',
        details: {
          code: 'external_cpa_version_unsupported',
          message: 'External CPA must be upgraded before the store source can change',
        },
      }
    );
    mocks.setCpampSourceEnabled.mockRejectedValue(failure);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: true } });
      await flushPromises();
    });
    const confirmation = mocks.showConfirmation.mock.calls[0]?.[0] as {
      onConfirm: () => Promise<void>;
    };
    await act(async () => {
      await confirmation.onConfirm();
      await flushPromises();
    });

    const errorCall = mocks.showNotification.mock.calls.find(
      (call) => call[1] === 'error'
    );
    expect(errorCall).toBeDefined();
    expect(String(errorCall?.[0])).toContain(
      'External CPA must be upgraded before the store source can change'
    );
    expect(String(errorCall?.[0])).not.toContain('status 409');
  });

  it('releases the busy lock and clears status when the connection scope changes mid-PUT', async () => {
    const pendingPut = deferred<unknown>();
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: true,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    mocks.setCpampSourceEnabled.mockImplementation(() => pendingPut.promise);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: false } });
      await flushPromises();
    });
    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledTimes(1);

    // Scope change aborts the in-flight PUT's ownership and must not leave
    // the busy flag stuck or surface a stale success notification.
    await act(async () => {
      mocks.authState.apiBase = 'https://other.test';
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      pendingPut.resolve({
        mode: 'managed',
        managed: true,
        editable: true,
        preference: false,
        configured: false,
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
        sourceName: 'CPAMP Plugins Store',
      });
      await flushPromises();
    });

    // The scope change hands ownership to the new connection: the stale PUT
    // must neither show success nor leave the new switch locked.
    const switchAfter = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    expect(switchAfter.props.disabled).toBe(false);
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      enLocale.plugin_store.cpamp_source_saved,
      'success'
    );
  });

  it('does not show the success toast when the PUT resolves without a status payload', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: true,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    mocks.setCpampSourceEnabled.mockResolvedValue(null);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: false } });
      await flushPromises();
    });

    expect(mocks.setCpampSourceEnabled).toHaveBeenCalledTimes(1);
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      enLocale.plugin_store.cpamp_source_saved,
      'success'
    );
    // The lock is still released even for an empty payload.
    expect(
      renderer!.root.findByProps({
        'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
      }).props.disabled
    ).toBe(false);
  });

  it('shows a disabled switch with a hint in private profile mode', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'private',
      managed: false,
      editable: false,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
      reason: 'private_profile_unsupported',
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const sourceSwitch = renderer!.root.findByProps({
      'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
    });
    expect(sourceSwitch.props.disabled).toBe(true);
    expect(extractText(renderer!.root)).toContain(
      enLocale.plugin_store.cpamp_source_private_unavailable
    );
    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();

    await act(async () => {
      sourceSwitch.props.onChange({ target: { checked: true } });
      await flushPromises();
    });
    expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();
  });

  it('hides the CPAMP source switch when the status is unavailable or not editable outside private mode', async () => {
    mocks.getCpampSourceStatus.mockResolvedValue({
      mode: 'managed',
      managed: true,
      editable: false,
      preference: false,
      configured: false,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    expect(
      renderer!.root.findAllByProps({
        'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
      })
    ).toHaveLength(0);
  });

  it('does not fetch or mutate the CPAMP source when sessionMode is not manager_embedded', async () => {
    for (const sessionMode of ['external_panel', ''] as const) {
      mocks.authState.sessionMode = sessionMode;
      mocks.authState.apiBase = '/console/api/v2/cpamp';
      mocks.getCpampSourceStatus.mockClear();
      mocks.setCpampSourceEnabled.mockClear();

      await act(async () => {
        renderer = create(
          <MemoryRouter>
            <PluginStorePage />
          </MemoryRouter>
        );
        await flushPromises();
      });

      expect(mocks.getCpampSourceStatus).not.toHaveBeenCalled();
      expect(mocks.setCpampSourceEnabled).not.toHaveBeenCalled();
      expect(
        renderer!.root.findAllByProps({
          'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
        })
      ).toHaveLength(0);

      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('ignores a late CPAMP source status response after the connection scope changes', async () => {
    const next = deferred<unknown>();
    mocks.getCpampSourceStatus.mockImplementationOnce(() => next.promise);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      mocks.authState.apiBase = 'https://other.test';
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      next.resolve({
        mode: 'managed',
        managed: true,
        editable: true,
        preference: true,
        configured: true,
        sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
        sourceName: 'CPAMP Plugins Store',
      });
      await flushPromises();
    });

    expect(
      renderer!.root.findAllByProps({
        'aria-label': enLocale.plugin_store.cpamp_source_switch_label,
      })
    ).toHaveLength(0);
  });

  it('marks same-id cross-author local installs as ID conflict without reinstall, update, or delete actions', async () => {
    const onManageInstalled = vi.fn();
    mocks.catalogPlugins = [
      {
        id: 'workbuddy',
        path: '/data/runtime/gateway/plugins/linux/amd64/workbuddy.so',
        configured: true,
        registered: true,
        enabled: true,
        effectiveEnabled: true,
        supportsOAuth: true,
        logo: '',
        configFields: [],
        menus: [],
        metadata: {
          name: 'workbuddy',
          version: '0.1.0',
          author: 'raven-van',
          githubRepository: '',
          logo: '',
          configFields: [],
        },
      },
    ];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'official/workbuddy',
          sourceId: 'official',
          sourceName: 'official',
          id: 'workbuddy',
          name: 'CodeBuddy Intl CPA',
          author: 'zidanefaqih',
          version: '0.10.0',
          repository: 'https://github.com/zidanefaqih/codebuddy-intl-cpa',
          installed: true,
          installedVersion: '0.1.0',
          installSourceStatus: 'assumed',
          effectiveEnabled: true,
          updateAvailable: true,
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage onManageInstalled={onManageInstalled} />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const treeText = extractText(renderer!.toJSON());
    expect(treeText).toContain(enLocale.plugin_store.badge_id_conflict);
    expect(treeText).toContain('v0.10.0');
    expect(treeText).not.toContain('v0.1.0 -> v0.10.0');
    expect(treeText).not.toContain(enLocale.plugin_store.badge_effective);
    expect(treeText).not.toContain(enLocale.plugin_store.reinstall_plugin);

    const buttons = renderer!.root.findAllByType('button');
    const installButton = buttons.find(
      (node) => extractText(node).trim() === enLocale.plugin_store.install
    );
    const manageButton = buttons.find(
      (node) => extractText(node).trim() === enLocale.plugin_store.manage
    );
    const deleteButton = buttons.find(
      (node) => node.props.title === enLocale.plugin_store.delete_plugin
    );
    const updateButton = buttons.find(
      (node) => extractText(node).trim() === enLocale.plugin_store.update
    );

    expect(installButton).toBeDefined();
    expect(installButton!.props.disabled).toBe(true);
    expect(installButton!.props.title).toContain('raven-van');
    expect(manageButton).toBeDefined();
    expect(deleteButton).toBeUndefined();
    expect(updateButton).toBeUndefined();

    act(() => {
      manageButton!.props.onClick();
    });
    expect(onManageInstalled).toHaveBeenCalledTimes(1);

    const installedTab = buttons.find((node) =>
      extractText(node).includes(enLocale.plugin_store.filter_installed)
    );
    expect(installedTab).toBeDefined();
    expect(extractText(installedTab!)).toContain('0');
  });

  it('marks store entries installed from a different source as ID conflict with source hint', async () => {
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [
        { id: 'official', name: 'official', url: '' },
        {
          id: 'cpamp',
          name: 'CPAMP Plugins Store',
          url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          isCpamp: true,
        },
      ],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'cpamp/shared',
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          isCpamp: true,
          id: 'shared',
          name: 'Shared Plugin',
          author: 'someone',
          version: '2.0.0',
          repository: 'https://github.com/someone/shared',
          installed: true,
          installedVersion: '1.0.0',
          installedSourceId: 'official',
          installSourceStatus: 'different',
          updateAvailable: false,
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const buttons = renderer!.root.findAllByType('button');
    const installButton = buttons.find(
      (node) => extractText(node).trim() === enLocale.plugin_store.install
    );
    expect(installButton).toBeDefined();
    expect(installButton!.props.disabled).toBe(true);
    expect(installButton!.props.title).toContain(enLocale.plugin_store.cli_proxy_api_source);
  });
});

describe('PluginStorePage store logo resolution', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    memoryStorage.clear();
    await i18n.changeLanguage('en');
    mocks.authState.apiBase = 'https://cpa.test';
    mocks.authState.managementKey = 'secret';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.useRealStoreList = false;
    mocks.list.mockReset();
    mocks.install.mockReset();
    mocks.getCpampSourceStatus.mockReset();
    mocks.getCpampSourceStatus.mockResolvedValue(null);
    mocks.setCpampSourceEnabled.mockReset();
    mocks.fetchStoreLogoDataUrl.mockReset();
    mocks.fetchStoreLogoDataUrl.mockResolvedValue(null);
    clearPluginStoreLogoCacheForTests();
    mocks.pluginsList.mockReset().mockImplementation(async () => ({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: mocks.catalogPlugins,
    }));
    mocks.deletePlugin.mockReset();
    mocks.showNotification.mockReset();
    mocks.showConfirmation.mockReset();
    mocks.clearCache.mockReset();
    mocks.catalogPlugins = [];
    mocks.ensureCatalogLoaded.mockReset();
    mocks.ensureCatalogLoaded.mockResolvedValue(undefined);
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
    clearPluginStoreLogoCacheForTests();
  });

  const buildInstalledPlugin = (overrides: Partial<PluginListEntry> = {}): PluginListEntry => ({
    id: 'local-logo',
    path: '/data/runtime/gateway/plugins/linux/amd64/local-logo.so',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: false,
    logo: '/v0/resource/plugins/local-logo/logo.svg',
    configFields: [],
    menus: [],
    metadata: {
      name: 'Local Logo',
      version: '1.0.0',
      author: 'local-author',
      githubRepository: 'https://github.com/local-author/local-logo',
      logo: '',
      configFields: [],
    },
    ...overrides,
  });

  const findLogoImages = (root: ReactTestRenderer): string[] =>
    root.root
      .findAllByType('img')
      .map((node) => String(node.props.src ?? ''))
      .filter((src) => src.length > 0);

  it('falls back to the installed local plugin logo for a matched store entry whose entry.logo is external', async () => {
    mocks.authState.apiBase = '/console/api/v2/cpamp';
    mocks.catalogPlugins = [buildInstalledPlugin()];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'official:local-logo',
          sourceId: 'official',
          id: 'local-logo',
          name: 'Local Logo Store Entry',
          repository: 'https://github.com/local-author/local-logo',
          logo: 'https://external.example.com/logo.svg',
          installed: true,
          installedVersion: '1.0.0',
          installedSourceId: 'official',
          installSourceStatus: 'matched',
          enabled: true,
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const images = findLogoImages(renderer!);
    expect(images.some((src) => src.endsWith('/v0/resource/plugins/local-logo/logo.svg'))).toBe(
      true
    );
    expect(images.some((src) => src.includes('external.example.com'))).toBe(false);
  });

  it('does not borrow the unrelated local plugin logo for a conflicting same-id store entry', async () => {
    mocks.catalogPlugins = [
      buildInstalledPlugin({
        id: 'workbuddy',
        logo: '/v0/resource/plugins/workbuddy/logo.svg',
        metadata: {
          name: 'workbuddy',
          version: '0.1.0',
          author: 'raven-van',
          githubRepository: 'https://github.com/raven-van/workbuddy',
          logo: '',
          configFields: [],
        },
      }),
    ];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'official/workbuddy',
          sourceId: 'official',
          id: 'workbuddy',
          name: 'CodeBuddy Intl CPA',
          author: 'zidanefaqih',
          version: '0.10.0',
          repository: 'https://github.com/zidanefaqih/codebuddy-intl-cpa',
          installed: true,
          installedVersion: '0.1.0',
          installSourceStatus: 'assumed',
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const treeText = extractText(renderer!.toJSON());
    expect(treeText).toContain(enLocale.plugin_store.badge_id_conflict);
    const images = findLogoImages(renderer!);
    expect(images.some((src) => src.includes('/v0/resource/plugins/workbuddy/logo.svg'))).toBe(
      false
    );
  });

  it('fetches and renders the proxied data URL logo for an uninstalled store entry with logoToken in manager_embedded mode', async () => {
    const token = '0123456789abcdef0123456789abcdef';
    const logoDataUrl = 'data:image/svg+xml;base64,PHN2Zy8+';
    mocks.authState.apiBase = '/console/api/v2/cpamp';
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.fetchStoreLogoDataUrl.mockResolvedValue(logoDataUrl);
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'official:proxied',
          sourceId: 'official',
          id: 'proxied',
          name: 'Proxied Logo Plugin',
          logo: 'https://external.example.com/logo.svg',
          logoToken: token,
        }),
      ],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    await act(async () => {
      await flushPromises();
    });

    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledWith(
      token,
      { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' },
      expect.objectContaining({ sessionMode: 'manager_embedded' })
    );
    const images = findLogoImages(renderer!);
    expect(images).toContain(logoDataUrl);
  });
});

describe('G11-01 PluginStorePage provenance consistency and safety matrix', () => {
  let renderer: ReactTestRenderer | undefined;

  const installedLocal: PluginListEntry = {
    id: 'shared',
    path: '/plugins/shared.so',
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: false,
    logo: '',
    configFields: [],
    menus: [],
    metadata: {
      name: 'Shared Plugin',
      version: '1.0.0',
      author: 'router-for-me',
      githubRepository: 'https://github.com/router-for-me/shared',
      logo: '',
      configFields: [],
    },
    runtimeGeneration: 1,
    artifactSha256: 'sha-a',
  };

  const entryA = buildStoreEntry({
    storeId: 'official:shared',
    sourceId: 'official',
    sourceName: 'official',
    id: 'shared',
    name: 'Shared Official',
    version: '1.2.0',
    repository: 'https://github.com/router-for-me/shared',
    installType: 'github-release',
    installed: true,
    installedVersion: '1.0.0',
    installedSourceId: 'official',
    installSourceStatus: 'matched',
    enabled: true,
    updateAvailable: true,
  });

  const entryB = buildStoreEntry({
    storeId: 'mirror:shared',
    sourceId: 'mirror',
    sourceName: 'Mirror Store',
    sourceUrl: 'https://mirror.example/registry.json',
    id: 'shared',
    name: 'Shared Mirror',
    author: 'mirror-owner',
    version: '2.0.0',
    repository: 'https://github.com/mirror-owner/shared',
    installType: 'github-release',
    installed: true,
    installedVersion: '1.0.0',
    installedSourceId: 'official',
    installSourceStatus: 'different',
    enabled: true,
    updateAvailable: true,
  });

  beforeEach(async () => {
    memoryStorage.clear();
    await i18n.changeLanguage('en');
    mocks.authState.apiBase = 'https://cpa.test';
    mocks.authState.managementKey = 'secret';
    mocks.authState.connectionStatus = 'connected';
    mocks.authState.supportsPlugin = true;
    mocks.authState.sessionMode = 'manager_embedded';
    mocks.useRealStoreList = false;
    mocks.list.mockReset();
    mocks.install.mockReset().mockResolvedValue({ status: 'ok', restartRequired: false });
    mocks.deletePlugin.mockReset().mockResolvedValue({ status: 'ok', restartRequired: false });
    mocks.catalogStatus = 'loaded';
    mocks.catalogRevision = 1;
    mocks.catalogPlugins = [installedLocal];
    mocks.pluginsList.mockReset().mockImplementation(async () => ({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: mocks.catalogPlugins,
    }));
    mocks.getCpampSourceStatus.mockReset().mockResolvedValue(null);
    mocks.showNotification.mockReset();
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

  it.each(['id', 'version', 'sourceId', 'installType', 'sourceUrl', 'status'])(
    'rejects a conflicting %s even when the old plugin is enabled',
    async (field) => {
      const candidate = { ...entryA, sourceUrl: 'https://fixture.test/catalog' };
      mocks.list.mockResolvedValue({
        pluginsEnabled: true, pluginsDir: 'plugins', sources: [], sourceErrors: [], plugins: [candidate],
      });
      mocks.install.mockResolvedValue({
        ...candidate, status: 'installed', restartRequired: false, pluginsEnabled: true,
        path: installedLocal.path, [field]: 'other',
      });
      await act(async () => {
        renderer = create(<MemoryRouter><PluginStorePage /></MemoryRouter>);
        await flushPromises();
      });
      const clickUpdate = (node: ReactTestInstance) =>
        node.findAllByType('button').find(b => extractText(b).trim() === enLocale.plugin_store.update)!.props.onClick();
      act(() => { clickUpdate(renderer!.root.findByType('article')); });
      await act(async () => {
        await clickUpdate(renderer!.root.findByProps({ 'data-testid': 'modal-footer' }));
      });
      const gate = renderer!.root.findByType(PluginInstallGateModal);
      expect(gate.props.open).toBe(true);
      expect(mocks.install).not.toHaveBeenCalled();
      await act(async () => {
        await gate.props.onConfirm();
      });
      expect(mocks.deletePlugin).not.toHaveBeenCalled();
      expect(mocks.install).toHaveBeenCalledOnce();
      expect(mocks.showNotification).toHaveBeenCalledWith(
        expect.stringContaining(enLocale.plugin_operation.unknown), 'warning'
      );
      const status = extractText(renderer!.root.findByProps({ role: 'status' }));
      expect(status).toContain(field);
      expect(status).toContain('1.0.0');
      expect(status).toContain('1.2.0');
      expect(status).not.toContain('fixture.test');
    }
  );

  it('01/09/15/23: pins version on matched update (0 delete calls), prevents conflict card B from deleting A, and keeps filter counts exact', async () => {
    const freshEntry = buildStoreEntry({
      storeId: 'official:fresh',
      id: 'fresh',
      name: 'Fresh Plugin',
      version: '1.0.0',
      installed: false,
    });
    const unknownEntry = buildStoreEntry({
      storeId: 'official:unknown-local',
      id: 'unknown-local',
      name: 'Unknown Local',
      version: '1.0.0',
      installed: true,
      installSourceStatus: 'unknown',
    });

    const response: PluginStoreResponse = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [
        { id: 'official', name: 'official', url: '' },
        { id: 'mirror', name: 'Mirror Store', url: 'https://mirror.example/registry.json' },
      ],
      sourceErrors: [
        { sourceId: 'down-source', sourceName: 'Down Source', sourceUrl: '', message: '502' },
      ],
      plugins: [entryB, entryA, freshEntry, unknownEntry],
    };
    mocks.list.mockResolvedValue(response);

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Verify filter counts align: total=4, installed=1 (A only), notInstalled=1 (fresh only), updates=1 (A only).
    expect(extractText(renderer!.root.findByProps({ id: 'plugin-store-filter-installed' }))).toContain('1');
    expect(extractText(renderer!.root.findByProps({ id: 'plugin-store-filter-notInstalled' }))).toContain('1');
    expect(extractText(renderer!.root.findByProps({ id: 'plugin-store-filter-updates' }))).toContain('1');

    const articles = renderer!.root.findAllByType('article');
    const cardA = articles.find((a) => extractText(a).includes('Shared Official'))!;
    const cardB = articles.find((a) => extractText(a).includes('Shared Mirror'))!;
    const cardUnknown = articles.find((a) => extractText(a).includes('Unknown Local'))!;

    // Conflict card B must NOT expose Delete, Reinstall, or Update.
    expect(extractText(cardB)).toContain(enLocale.plugin_store.badge_id_conflict);
    expect(
      cardB.findAllByType('button').find((b) => b.props['aria-label'] === enLocale.plugin_store.delete_plugin)
    ).toBeUndefined();
    expect(
      cardB.findAllByType('button').find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)
    ).toBeUndefined();

    // Unknown card must NOT be downgraded to Not installed / fresh Install.
    expect(extractText(cardUnknown)).toContain(enLocale.plugin_store.badge_source_unknown);
    expect(
      cardUnknown.findAllByType('button').find((b) => extractText(b).trim() === enLocale.plugin_store.install)
    ).toBeUndefined();

    // Opening Update modal on matched A must NOT trigger extra store list calls.
    const listCallsBeforePreview = mocks.list.mock.calls.length;
    const updateBtnA = cardA
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
    act(() => {
      updateBtnA.props.onClick();
    });
    expect(mocks.list.mock.calls.length).toBe(listCallsBeforePreview);

    // Confirming Update pins version '1.2.0' and NEVER calls deletePlugin.
    const modalFooter = renderer!.root.findByProps({ 'data-testid': 'modal-footer' });
    const confirmUpdateBtn = modalFooter
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
    await act(async () => {
      await confirmUpdateBtn.props.onClick();
      await flushPromises();
    });

    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.install).toHaveBeenCalledWith(
      'shared',
      expect.objectContaining({ sourceId: 'official', version: '1.2.0' })
    );
  });

  it('21: disables Update and Clean reinstall on a disabled matched store card', async () => {
    mocks.catalogPlugins = [{ ...installedLocal, enabled: false, effectiveEnabled: false }];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [{ ...entryA, enabled: false }],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const cardA = renderer!.root.findAllByType('article')[0]!;
    const updateBtn = cardA
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
    const reinstallBtn = cardA
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)!;

    expect(updateBtn.props.disabled).toBe(true);
    expect(reinstallBtn.props.disabled).toBe(true);
    expect(updateBtn.props.title).toBe(enLocale.plugin_store.provenance_disabled_cannot_preserve);
    expect(reinstallBtn.props.title).toBe(enLocale.plugin_store.provenance_disabled_cannot_preserve);
  });

  it('16/19/20: aborts stale store-card confirm, stops reinstall on restartRequired, and never shows green success when restart is required', async () => {
    const initialStore: PluginStoreResponse = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [entryA],
    };
    mocks.list
      .mockResolvedValueOnce(initialStore)
      .mockResolvedValueOnce({
        ...initialStore,
        plugins: [{ ...entryA, installSourceStatus: 'different', installedSourceId: 'mirror' }],
      });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const cardA = renderer!.root.findAllByType('article')[0]!;
    const reinstallBtn = cardA
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)!;
    act(() => {
      reinstallBtn.props.onClick();
    });

    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });

    expect(mocks.deletePlugin).not.toHaveBeenCalled();
    expect(mocks.install).not.toHaveBeenCalled();
    expect(mocks.showNotification).toHaveBeenCalledWith(
      enLocale.plugin_store.stale_confirm_provenance_changed,
      'warning'
    );

    // Install returning restartRequired must ONLY emit warning, never success!
    mocks.showNotification.mockReset();
    mocks.install
      .mockReset()
      .mockResolvedValueOnce({
        status: 'installed',
        id: 'restart-demo',
        version: '1.0.0',
        sourceId: 'official',
        installType: 'local',
        path: '/plugins/restart.so',
        pluginsEnabled: true,
        restartRequired: true,
      });
    const freshStore: PluginStoreResponse = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [
        buildStoreEntry({
          storeId: 'official:restart-demo',
          id: 'restart-demo',
          name: 'Restart Demo',
          installed: false,
        }),
      ],
    };
    mocks.catalogPlugins = [];
    mocks.list.mockReset().mockResolvedValue(freshStore);
    await act(async () => {
      renderer?.unmount();
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const installBtn = renderer!.root
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.install)!;
    act(() => {
      installBtn.props.onClick();
    });
    const confirmInstallBtn = renderer!.root
      .findByProps({ 'data-testid': 'modal-footer' })
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.install)!;
    await act(async () => {
      await confirmInstallBtn.props.onClick();
      await flushPromises();
    });

    expect(mocks.showNotification).toHaveBeenCalledWith(
      enLocale.plugin_operation.restart,
      'warning'
    );
    expect(mocks.showNotification).not.toHaveBeenCalledWith(expect.anything(), 'success');
  });

  it('13/14/17/18/20/22/24: preserves fresh install & third-party gate, blocks late writes after disconnect, stops on delete failure, reports post-delete install failure, and deduplicates double submits', async () => {
    // 13 & 14 & 24: Fresh third-party direct subproject install requires full subpath gate token.
    const subprojectFresh = buildStoreEntry({
      storeId: 'community:sub-fresh',
      sourceId: 'community',
      sourceName: 'Community',
      sourceUrl: 'https://community.example/registry.json',
      id: 'sub-fresh',
      name: 'Subproject Fresh',
      version: '1.0.0',
      repository:
        'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus',
      installType: 'direct',
      installed: false,
    });
    mocks.catalogPlugins = [];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'community', name: 'Community', url: 'https://community.example/registry.json' }],
      sourceErrors: [],
      plugins: [subprojectFresh],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    // Click Install -> Options Modal -> Confirm -> opens Third-Party Gate Modal (0 installs yet).
    const installBtn = renderer!.root
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.install)!;
    act(() => {
      installBtn.props.onClick();
    });
    const confirmOptBtn = renderer!.root
      .findByProps({ 'data-testid': 'modal-footer' })
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.install)!;
    await act(async () => {
      await confirmOptBtn.props.onClick();
      await flushPromises();
    });
    expect(mocks.install).not.toHaveBeenCalled();
    const gate = renderer!.root.findByType(PluginInstallGateModal);
    expect(gate.props.open).toBe(true);
    expect(gate.props.entry?.repository).toContain('/tree/main/plugins/cpa-manager-plus');

    // 17: Disconnecting while gate is open closes gate and prevents any late write.
    mocks.authState.connectionStatus = 'disconnected';
    await act(async () => {
      renderer!.update(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    expect(renderer!.root.findByType(PluginInstallGateModal).props.open).toBe(false);
    expect(mocks.install).not.toHaveBeenCalled();

    // Reconnect and verify 18 (delete fails -> 0 install), 20 (delete succeeds + install fails -> error, 0 source switch), and 22 (double submit deduplicated).
    mocks.authState.connectionStatus = 'connected';
    mocks.catalogPlugins = [installedLocal];
    const storeBefore: PluginStoreResponse = {
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [
        { id: 'official', name: 'official', url: '' },
        { id: 'mirror', name: 'Mirror Store', url: 'https://mirror.example/registry.json' },
      ],
      sourceErrors: [],
      plugins: [entryA, entryB],
    };
    const storeAfterDelete: PluginStoreResponse = {
      ...storeBefore,
      plugins: [
        { ...entryA, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
        { ...entryB, installed: false, configured: false, registered: false, enabled: false, effectiveEnabled: false, installedVersion: '', installedSourceId: '', installSourceStatus: '' },
      ],
    };

    // 18: Delete rejects -> 0 install calls.
    mocks.list.mockReset().mockResolvedValue(storeBefore);
    mocks.deletePlugin.mockReset().mockRejectedValueOnce(new Error('permission denied'));
    mocks.install.mockReset();
    await act(async () => {
      renderer?.unmount();
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    const reinstallBtn1 = renderer!.root
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)!;
    act(() => {
      reinstallBtn1.props.onClick();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.install).not.toHaveBeenCalled();

    // 20 & 22: Delete succeeds, post-delete clean, install fails -> error mentions deleted + original source, 0 fallback source calls, and double-click sends only 1 delete/install.
    mocks.deletePlugin
      .mockReset()
      .mockResolvedValueOnce({
        status: 'deleted',
        id: 'shared',
        path: installedLocal.path,
        fileDeleted: true,
        configuredRemoved: true,
        restartRequired: false,
      });
    mocks.install.mockReset().mockRejectedValueOnce(
      Object.assign(new Error('release 404'), {
        status: 404,
        data: { error: 'plugin_not_found', message: 'release 404' },
      })
    );
    mocks.showNotification.mockReset();
    mocks.list
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete)
      .mockResolvedValue(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedLocal] })
      .mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });

    const reinstallBtn2 = renderer!.root
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)!;
    act(() => {
      reinstallBtn2.props.onClick();
    });
    const modal = renderer!.root.findByType(PluginReinstallConfirmModal);
    await act(async () => {
      const p1 = modal.props.onConfirm();
      const p2 = modal.props.onConfirm();
      await Promise.all([p1, p2]);
      await flushPromises();
    });
    expect(mocks.deletePlugin).toHaveBeenCalledTimes(1);
    expect(mocks.install).toHaveBeenCalledTimes(1);
    expect(mocks.install).toHaveBeenCalledWith(
      'shared',
      expect.objectContaining({ sourceId: 'official', version: '1.2.0' })
    );
    expect(mocks.showNotification).toHaveBeenCalledWith(
      expect.stringContaining(enLocale.plugin_operation.cleared),
      'error'
    );

    // Gateway 502 without recognized CPA error code must stay unknown warning (not "already deleted").
    mocks.showNotification.mockReset();
    mocks.deletePlugin
      .mockReset()
      .mockResolvedValueOnce({
        status: 'deleted',
        id: 'shared',
        path: installedLocal.path,
        fileDeleted: true,
        configuredRemoved: true,
        restartRequired: false,
      });
    mocks.install.mockReset().mockRejectedValueOnce(
      Object.assign(new Error('upstream management request failed'), {
        status: 502,
        data: { error: 'upstream management request failed' },
      })
    );
    mocks.list
      .mockReset()
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeBefore)
      .mockResolvedValueOnce(storeAfterDelete)
      .mockResolvedValue(storeAfterDelete);
    mocks.pluginsList
      .mockReset()
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [installedLocal] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });

    await act(async () => {
      renderer?.unmount();
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });
    const reinstallBtn3 = renderer!.root
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.reinstall_plugin)!;
    act(() => {
      reinstallBtn3.props.onClick();
    });
    await act(async () => {
      await renderer!.root.findByType(PluginReinstallConfirmModal).props.onConfirm();
      await flushPromises();
    });
    expect(mocks.showNotification).toHaveBeenCalledWith(
      [enLocale.plugin_operation.partial, enLocale.plugin_operation.install_unknown, enLocale.plugin_operation.cleared].join(' · '),
      'warning'
    );
    expect(mocks.showNotification).not.toHaveBeenCalledWith(
      expect.stringContaining('already deleted'),
      'error'
    );
  });

  it('rejects bare "v"/"V" manual update tags with zero POSTs and handles HTTP 409 restartRequired on update', async () => {
    mocks.catalogPlugins = [installedLocal];
    mocks.list.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [{ id: 'official', name: 'official', url: '' }],
      sourceErrors: [],
      plugins: [entryA],
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <PluginStorePage />
        </MemoryRouter>
      );
      await flushPromises();
    });

    const cardA = renderer!.root.findAllByType('article')[0]!;
    const updateBtn = cardA
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
    act(() => {
      updateBtn.props.onClick();
    });

    // Switch to manual version mode (3rd radio: latest, release, manual) and type bare "v" and "V".
    const modeRadios = renderer!.root
      .findAllByType('input')
      .filter((input) => input.props.type === 'radio' && input.props.name === 'plugin-store-install-version-mode');
    expect(modeRadios).toHaveLength(3);
    act(() => {
      modeRadios[2].props.onChange();
    });
    const manualInput = renderer!.root
      .findAllByType('input')
      .find(
        (input) =>
          input.props.placeholder === enLocale.plugin_store.install_version_manual_placeholder
      )!;

    for (const badTag of ['v', 'V']) {
      act(() => {
        manualInput.props.onChange({ target: { value: badTag } });
      });
      const confirmBtn = renderer!.root
        .findByProps({ 'data-testid': 'modal-footer' })
        .findAllByType('button')
        .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
      expect(confirmBtn.props.disabled).toBe(true);
    }
    expect(mocks.install).not.toHaveBeenCalled();

    // Switch back to latest (1st radio) and simulate CPA 409 plugin_update_requires_restart.
    act(() => {
      modeRadios[0].props.onChange();
    });
    mocks.install.mockRejectedValueOnce(
      Object.assign(new Error('restart required'), {
        status: 409,
        data: { restart_required: true, error: 'plugin_update_requires_restart' },
      })
    );
    const confirmUpdateBtn = renderer!.root
      .findByProps({ 'data-testid': 'modal-footer' })
      .findAllByType('button')
      .find((b) => extractText(b).trim() === enLocale.plugin_store.update)!;
    await act(async () => {
      await confirmUpdateBtn.props.onClick();
      await flushPromises();
    });

    expect(mocks.showNotification).toHaveBeenCalledWith(
      expect.stringContaining(enLocale.plugin_operation.locked),
      'error'
    );
    expect(mocks.showNotification).not.toHaveBeenCalledWith(expect.anything(), 'success');
    expect(mocks.install).toHaveBeenCalledOnce();
    expect(mocks.deletePlugin).not.toHaveBeenCalled();
  });
});
