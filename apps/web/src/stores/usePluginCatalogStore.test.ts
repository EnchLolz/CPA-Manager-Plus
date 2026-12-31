import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { memoryStorage, windowBus } = vi.hoisted(() => {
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
  const bus = {
    location: { origin: 'https://panel.example.test' },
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
  vi.stubGlobal('window', bus);
  return { memoryStorage: storage, windowBus: bus };
});

import i18n from '@/i18n';
import { pluginsApi } from '@/services/api/plugins';
import type {
  PluginExtensionManifest,
  PluginExtensionManifestFetchResult,
  PluginListEntry,
  PluginListResponse,
} from '@/types';
import {
  __resetPluginHostBridgeRegistryForTests,
  isPluginHostBridgeRegistered,
  registerPluginHostBridge,
} from '@/features/plugins/pluginHostBridgeRegistry';
import { useAuthStore } from './useAuthStore';
import {
  PLUGIN_CATALOG_STALE_TTL_MS,
  buildPluginCatalogScopeKey,
  computePluginProviderOwnership,
  getPluginInstanceKey,
  initPluginCatalogSubscriptions,
  parsePluginDetailTabId,
  pickLocalizedText,
  resolveAccountDetailPluginTabs,
  resolveEffectivePluginOAuthEntryOwners,
  resolvePluginOAuthReauthTarget,
  resolvePluginProviderBrand,
  selectEffectivePlugins,
  usePluginCatalogStore,
} from './usePluginCatalogStore';

const makePlugin = (overrides: Partial<PluginListEntry> = {}): PluginListEntry => {
  const id = overrides.id ?? 'workbuddy';
  return {
    id,
    oauthProvider: 'wb-cn',
    oauthProviders: ['wb-cn'],
    oauthProviderEntries: [{ identifier: 'wb-cn', name: 'WorkBuddy CN' }],
    credentialProvider: 'wb-cred',
    quotaProvider: 'wb-quota',
    path: `/plugins/${id}`,
    configured: true,
    registered: true,
    enabled: true,
    effectiveEnabled: true,
    supportsOAuth: true,
    logo: `/v0/resource/plugins/${id}/logo.png`,
    configFields: [],
    menus: [],
    metadata: {
      name: 'WorkBuddy',
      version: '1.0.0',
      author: 'Author',
      githubRepository: '',
      logo: `/v0/resource/plugins/${id}/logo.png`,
      configFields: [],
    },
    runtimeGeneration: 1,
    artifactSha256: 'a'.repeat(64),
    fused: false,
    priority: 10,
    managementRoutes: [{ method: 'GET', path: `/v0/management/cpamp-ext/${id}/manifest` }],
    ...overrides,
  };
};
const resetAuthDisconnected = () => {
  useAuthStore.setState({
    isAuthenticated: false,
    apiBase: '',
    managementKey: '',
    connectionStatus: 'disconnected',
    connectionError: null,
    supportsPlugin: false,
    serverVersion: null,
  });
};

const connectAuth = (
  overrides: { apiBase?: string; managementKey?: string; supportsPlugin?: boolean } = {}
) => {
  useAuthStore.setState({
    isAuthenticated: true,
    apiBase: overrides.apiBase ?? 'https://cpa.example.test',
    managementKey: overrides.managementKey ?? 'secret-token-123',
    connectionStatus: 'connected',
    connectionError: null,
    supportsPlugin: overrides.supportsPlugin ?? true,
    serverVersion: 'v8.1.29',
  });
};

describe('usePluginCatalogStore', () => {
  beforeEach(() => {
    memoryStorage.clear();
    vi.stubGlobal('localStorage', memoryStorage);
    vi.stubGlobal('window', windowBus);
    resetAuthDisconnected();
    usePluginCatalogStore.getState().reset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
    resetAuthDisconnected();
    usePluginCatalogStore.getState().reset();
  });

  it('hashes managementKey synchronously in scopeKey without keeping plaintext secret', () => {
    const k1 = buildPluginCatalogScopeKey(
      'connected',
      'https://cpa.example.test',
      'super-secret-A',
      true
    );
    const k2 = buildPluginCatalogScopeKey(
      'connected',
      'https://cpa.example.test',
      'super-secret-B',
      true
    );
    const k3 = buildPluginCatalogScopeKey(
      'disconnected',
      'https://cpa.example.test',
      'super-secret-A',
      true
    );
    const k4 = buildPluginCatalogScopeKey(
      'connected',
      'https://cpa.example.test',
      'super-secret-A',
      false
    );

    expect(k1).not.toContain('super-secret-A');
    expect(k2).not.toContain('super-secret-B');
    expect(k1).not.toBe(k2);
    expect(k1).not.toBe(k3);
    expect(k1).not.toBe(k4);
  });

  it('deduplicates concurrent ensureLoaded calls, honors 30s TTL, and reuses cached manifests across matching generation/sha', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-17T10:00:00.000Z'));
    connectAuth();

    const plugin1 = makePlugin({ id: 'wb', runtimeGeneration: 1, artifactSha256: 'hash-1' });
    const pluginNoRoute = makePlugin({ id: 'plain', managementRoutes: [] });
    const manifest1: PluginExtensionManifest = { schemaVersion: 1, ui: { nativeKit: true } };

    let resolveList!: (val: PluginListResponse) => void;
    const listSpy = vi
      .spyOn(pluginsApi, 'list')
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveList = resolve;
          })
      )
      .mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [plugin1, pluginNoRoute],
      });
    const manifestSpy = vi
      .spyOn(pluginsApi, 'getExtensionManifest')
      .mockResolvedValue({ status: 'ok', manifest: manifest1 });

    const p1 = usePluginCatalogStore.getState().ensureLoaded();
    const p2 = usePluginCatalogStore.getState().ensureLoaded();
    resolveList({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [plugin1, pluginNoRoute],
    });
    await Promise.all([p1, p2]);

    expect(listSpy).toHaveBeenCalledTimes(1);
    expect(manifestSpy).toHaveBeenCalledTimes(1);
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: manifest1 });
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId).toEqual({
      wb: 'ready',
      plain: 'absent',
    });

    // Within 30s TTL: does not re-fetch list.
    await vi.advanceTimersByTimeAsync(PLUGIN_CATALOG_STALE_TTL_MS - 5000);
    await usePluginCatalogStore.getState().ensureLoaded();
    expect(listSpy).toHaveBeenCalledTimes(1);

    // Past 30s TTL with unchanged (id, runtimeGeneration, artifactSha256): list refreshes, manifest reuses cache.
    await vi.advanceTimersByTimeAsync(6000);
    await usePluginCatalogStore.getState().ensureLoaded();
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(manifestSpy).toHaveBeenCalledTimes(1);

    // When generation bumps, manifest is re-fetched.
    const plugin1Gen2 = makePlugin({ id: 'wb', runtimeGeneration: 2, artifactSha256: 'hash-2' });
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [plugin1Gen2, pluginNoRoute],
    });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(listSpy).toHaveBeenCalledTimes(3);
    expect(manifestSpy).toHaveBeenCalledTimes(2);
  });

  it('performs at most 1 re-list and manifest refresh on 409 generation_mismatch', async () => {
    connectAuth();
    const gen1 = makePlugin({ id: 'wb', runtimeGeneration: 1 });
    const gen2 = makePlugin({ id: 'wb', runtimeGeneration: 2 });
    const manifest: PluginExtensionManifest = { schemaVersion: 1, ui: { shell: 'full-bleed' } };

    const listSpy = vi
      .spyOn(pluginsApi, 'list')
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [gen1] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [gen2] });
    const manifestSpy = vi
      .spyOn(pluginsApi, 'getExtensionManifest')
      .mockResolvedValueOnce({ status: 'generation_mismatch' })
      .mockResolvedValueOnce({ status: 'ok', manifest });

    await usePluginCatalogStore.getState().ensureLoaded();
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(manifestSpy).toHaveBeenCalledTimes(2);
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: manifest });
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId).toEqual({ wb: 'ready' });

    // Persistent generation_mismatch stops after 1 retry and records error state instead of looping.
    const gen3 = makePlugin({ id: 'wb', runtimeGeneration: 3 });
    listSpy
      .mockReset()
      .mockResolvedValue({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [gen3] });
    manifestSpy.mockReset().mockResolvedValue({ status: 'generation_mismatch' });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(manifestSpy).toHaveBeenCalledTimes(2);
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId).toEqual({ wb: 'error' });
  });

  it('resets state on disconnect/scope change and drops stale in-flight responses', async () => {
    connectAuth({ managementKey: 'key-1' });
    let resolveList!: (val: PluginListResponse) => void;
    vi.spyOn(pluginsApi, 'list').mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveList = resolve;
        })
    );

    const inflight = usePluginCatalogStore.getState().ensureLoaded();

    // Switch managementKey mid-flight -> scopeKey changes and resets state.
    connectAuth({ managementKey: 'key-2' });
    const newScopeKey = usePluginCatalogStore.getState().scopeKey;
    expect(newScopeKey).not.toBe('');

    // Resolve old response; must be discarded.
    resolveList({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'stale-plugin' })],
    });
    await inflight;

    expect(usePluginCatalogStore.getState().plugins).toEqual([]);
    expect(usePluginCatalogStore.getState().loaded).toBe(false);
    expect(usePluginCatalogStore.getState().scopeKey).toBe(newScopeKey);

    // Disconnecting clears scopeKey and state completely.
    resetAuthDisconnected();
    expect(usePluginCatalogStore.getState().scopeKey).toBe('');
    expect(usePluginCatalogStore.getState().plugins).toEqual([]);
  });

  it('responds to unauthorized and plugin-resources-refresh window events', async () => {
    connectAuth();
    const p1 = makePlugin({ id: 'wb', runtimeGeneration: 1 });
    const p2 = makePlugin({ id: 'wb', runtimeGeneration: 2 });
    const m1: PluginExtensionManifest = { schemaVersion: 1, ui: { nativeKit: false } };
    const m2: PluginExtensionManifest = { schemaVersion: 1, ui: { nativeKit: true } };

    const listSpy = vi
      .spyOn(pluginsApi, 'list')
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [p1] })
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [p2] });
    const manifestSpy = vi
      .spyOn(pluginsApi, 'getExtensionManifest')
      .mockResolvedValueOnce({ status: 'ok', manifest: m1 })
      .mockResolvedValueOnce({ status: 'ok', manifest: m2 });

    await usePluginCatalogStore.getState().ensureLoaded();
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m1 });

    windowBus.dispatchEvent(new Event('plugin-resources-refresh'));
    await vi.waitFor(() => {
      expect(listSpy).toHaveBeenCalledTimes(2);
      expect(manifestSpy).toHaveBeenCalledTimes(2);
      expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m2 });
    });

    windowBus.dispatchEvent(new Event('unauthorized'));
    expect(usePluginCatalogStore.getState().scopeKey).toBe('');
    expect(usePluginCatalogStore.getState().status).toBe('revoked');
    expect(usePluginCatalogStore.getState().pluginsDir).toBeNull();
    expect(usePluginCatalogStore.getState().plugins).toEqual([]);
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
  });

  it('commits zero-manifest loads once without oscillating loading or manifestsSettled and preserves pluginsDir', async () => {
    connectAuth();
    const plainPlugin = makePlugin({ id: 'plain', managementRoutes: [] });
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: '/srv/custom-plugins',
      plugins: [plainPlugin],
    });

    const transitions: Array<{ status: string; loading: boolean; loaded: boolean; settled: boolean }> =
      [];
    const unsub = usePluginCatalogStore.subscribe((state) => {
      transitions.push({
        status: state.status,
        loading: state.loading,
        loaded: state.loaded,
        settled: state.manifestsSettled,
      });
    });

    await usePluginCatalogStore.getState().ensureLoaded();
    unsub();

    expect(transitions).toEqual([
      { status: 'loading', loading: true, loaded: false, settled: false },
      { status: 'loaded', loading: false, loaded: true, settled: true },
    ]);
    expect(usePluginCatalogStore.getState().pluginsDir).toBe('/srv/custom-plugins');
  });

  it('enters error status on initial 500 failure and preserves loaded flag on subsequent refresh failure', async () => {
    connectAuth();
    const initialRev = usePluginCatalogStore.getState().catalogRevision;
    vi.spyOn(pluginsApi, 'list').mockRejectedValueOnce(
      Object.assign(new Error('Internal Server Error'), { status: 500 })
    );

    await usePluginCatalogStore.getState().ensureLoaded();
    const afterFirstFailure = usePluginCatalogStore.getState();
    expect(afterFirstFailure.status).toBe('error');
    expect(afterFirstFailure.loaded).toBe(false);
    expect(afterFirstFailure.loading).toBe(false);
    expect(afterFirstFailure.manifestsSettled).toBe(true);
    expect(afterFirstFailure.error).toBe('Internal Server Error');
    expect(afterFirstFailure.errorStatus).toBe(500);
    expect(afterFirstFailure.catalogRevision).toBeGreaterThan(initialRev);

    // After a successful load, a subsequent 500 transitions status to error while keeping loaded=true.
    const plain = makePlugin({ id: 'plain', managementRoutes: [] });
    vi.spyOn(pluginsApi, 'list')
      .mockResolvedValueOnce({ pluginsEnabled: true, pluginsDir: '/srv/plugins', plugins: [plain] })
      .mockRejectedValueOnce(Object.assign(new Error('Upstream Timeout'), { status: 502 }));

    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().status).toBe('loaded');
    expect(usePluginCatalogStore.getState().loaded).toBe(true);

    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().status).toBe('error');
    expect(usePluginCatalogStore.getState().loaded).toBe(true);
    expect(usePluginCatalogStore.getState().loading).toBe(false);
    expect(usePluginCatalogStore.getState().manifestsSettled).toBe(true);
    expect(usePluginCatalogStore.getState().plugins).toEqual([plain]);
  });

  it('wipes cached catalog and enters revoked status when getExtensionManifest returns 401 or 403', async () => {
    connectAuth();
    const plugin = makePlugin({ id: 'wb', runtimeGeneration: 1 });
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: '/var/lib/plugins',
      plugins: [plugin],
    });
    vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValueOnce({
      status: 'unauthorized',
      httpStatus: 403,
    });

    await usePluginCatalogStore.getState().ensureLoaded();
    const state = usePluginCatalogStore.getState();
    expect(state.status).toBe('revoked');
    expect(state.loaded).toBe(false);
    expect(state.loading).toBe(false);
    expect(state.manifestsSettled).toBe(true);
    expect(state.plugins).toEqual([]);
    expect(state.pluginsEnabled).toBe(false);
    expect(state.pluginsDir).toBeNull();
    expect(state.manifestsByPluginId).toEqual({});
    expect(state.manifestStatesByPluginId).toEqual({});
    expect(state.errorStatus).toBe(403);
    expect(state.error).toBeTruthy();
  });

  it('immediately revokes catalog and aborts sibling pending manifest fetches when one manifest returns 403', async () => {
    connectAuth();
    const pluginA = makePlugin({ id: 'plugin-a', runtimeGeneration: 1 });
    const pluginB = makePlugin({ id: 'plugin-b', runtimeGeneration: 1 });
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: '/var/lib/plugins',
      plugins: [pluginA, pluginB],
    });

    let resolveManifestA!: (val: { status: 'unauthorized'; httpStatus: 401 | 403 }) => void;
    let resolveManifestB!: (val: { status: 'ok'; manifest: PluginExtensionManifest }) => void;
    let signalB: AbortSignal | undefined;

    vi.spyOn(pluginsApi, 'getExtensionManifest').mockImplementation((plugin, options) => {
      if (plugin.id === 'plugin-a') {
        return new Promise((resolve) => {
          resolveManifestA = resolve;
        });
      }
      signalB = options?.signal;
      return new Promise((resolve) => {
        resolveManifestB = resolve;
      });
    });

    const loadPromise = usePluginCatalogStore.getState().ensureLoaded();
    await vi.waitFor(() => {
      expect(signalB).toBeDefined();
      expect(resolveManifestA).toBeDefined();
      expect(resolveManifestB).toBeDefined();
    });

    resolveManifestA({ status: 'unauthorized', httpStatus: 403 });
    await vi.waitFor(() => {
      expect(usePluginCatalogStore.getState().status).toBe('revoked');
    });

    const immediateState = usePluginCatalogStore.getState();
    expect(immediateState.plugins).toEqual([]);
    expect(immediateState.pluginsEnabled).toBe(false);
    expect(immediateState.manifestsSettled).toBe(true);
    expect(immediateState.errorStatus).toBe(403);
    expect(immediateState.error).toBe(
      i18n.t('plugin_management.catalog_access_revoked', { status: 403 })
    );
    expect(signalB?.aborted).toBe(true);

    // Resolving sibling B after immediate revocation must not restore any plugin or manifest.
    resolveManifestB({
      status: 'ok',
      manifest: {
        schemaVersion: 1,
        drawerTabs: [],
      },
    });
    await loadPromise;

    const finalState = usePluginCatalogStore.getState();
    expect(finalState.status).toBe('revoked');
    expect(finalState.plugins).toEqual([]);
    expect(finalState.pluginsEnabled).toBe(false);
    expect(finalState.manifestsByPluginId).toEqual({});
  });

  it('wipes cached catalog and enters revoked status on 401/403/404 from pluginsApi.list', async () => {
    connectAuth();
    const plain = makePlugin({ id: 'plain', managementRoutes: [] });
    const listSpy = vi.spyOn(pluginsApi, 'list');

    for (const httpStatus of [401, 403, 404]) {
      listSpy.mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: '/var/plugins',
        plugins: [plain],
      });
      await usePluginCatalogStore.getState().ensureLoaded({ force: true });
      expect(usePluginCatalogStore.getState().status).toBe('loaded');
      expect(usePluginCatalogStore.getState().pluginsDir).toBe('/var/plugins');

      listSpy.mockRejectedValueOnce(
        Object.assign(new Error(`HTTP ${httpStatus}`), { status: httpStatus })
      );
      await usePluginCatalogStore.getState().ensureLoaded({ force: true });

      const revoked = usePluginCatalogStore.getState();
      expect(revoked.status).toBe('revoked');
      expect(revoked.loaded).toBe(false);
      expect(revoked.loading).toBe(false);
      expect(revoked.manifestsSettled).toBe(true);
      expect(revoked.plugins).toEqual([]);
      expect(revoked.pluginsEnabled).toBe(false);
      expect(revoked.pluginsDir).toBeNull();
      expect(revoked.manifestsByPluginId).toEqual({});
      expect(revoked.manifestStatesByPluginId).toEqual({});
      expect(revoked.errorStatus).toBe(httpStatus);
    }
  });

  it('aborts in-flight fetch on invalidate, prevents stale overwrite, and starts a fresh fetch on subsequent ensureLoaded', async () => {
    connectAuth();
    const stalePlugin = makePlugin({ id: 'stale-plugin', managementRoutes: [] });
    const freshPlugin = makePlugin({ id: 'fresh-plugin', managementRoutes: [] });

    let resolveFirstList!: (val: PluginListResponse) => void;
    const listSpy = vi
      .spyOn(pluginsApi, 'list')
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirstList = resolve;
          })
      )
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: '/fresh/plugins',
        plugins: [freshPlugin],
      });

    const firstPromise = usePluginCatalogStore.getState().ensureLoaded();
    usePluginCatalogStore.getState().invalidate();

    expect(usePluginCatalogStore.getState().status).toBe('idle');
    expect(usePluginCatalogStore.getState().loaded).toBe(false);
    expect(usePluginCatalogStore.getState().loading).toBe(false);
    expect(usePluginCatalogStore.getState().manifestsSettled).toBe(true);

    const secondPromise = usePluginCatalogStore.getState().ensureLoaded();
    expect(listSpy).toHaveBeenCalledTimes(2);

    // Resolve the pre-invalidate response after starting the fresh fetch; it must be dropped.
    resolveFirstList({
      pluginsEnabled: true,
      pluginsDir: '/stale/plugins',
      plugins: [stalePlugin],
    });
    await Promise.all([firstPromise, secondPromise]);

    expect(usePluginCatalogStore.getState().plugins.map((p) => p.id)).toEqual(['fresh-plugin']);
    expect(usePluginCatalogStore.getState().pluginsDir).toBe('/fresh/plugins');
    expect(usePluginCatalogStore.getState().status).toBe('loaded');
  });

  it('commits new object references on manifest settlement without mutating previous snapshots', async () => {
    connectAuth();
    const plugin = makePlugin({ id: 'wb', runtimeGeneration: 1 });
    const manifest: PluginExtensionManifest = { schemaVersion: 1, ui: { nativeKit: true } };

    let resolveManifest!: (val: { status: 'ok'; manifest: PluginExtensionManifest }) => void;
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [plugin],
    });
    vi.spyOn(pluginsApi, 'getExtensionManifest').mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveManifest = resolve;
        })
    );

    const manifestRefs: Array<Record<string, PluginExtensionManifest>> = [];
    const stateRefs: Array<Record<string, string>> = [];
    const unsub = usePluginCatalogStore.subscribe((state) => {
      manifestRefs.push(state.manifestsByPluginId);
      stateRefs.push(state.manifestStatesByPluginId);
    });

    const loadPromise = usePluginCatalogStore.getState().ensureLoaded();
    await vi.waitFor(() => {
      expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('loading');
    });

    const intermediateManifests = usePluginCatalogStore.getState().manifestsByPluginId;
    const intermediateStates = usePluginCatalogStore.getState().manifestStatesByPluginId;
    expect(intermediateManifests).toEqual({});
    expect(intermediateStates).toEqual({ wb: 'loading' });

    resolveManifest({ status: 'ok', manifest });
    await loadPromise;
    unsub();

    const finalManifests = usePluginCatalogStore.getState().manifestsByPluginId;
    const finalStates = usePluginCatalogStore.getState().manifestStatesByPluginId;
    expect(finalManifests).not.toBe(intermediateManifests);
    expect(finalStates).not.toBe(intermediateStates);
    // Previously published snapshot objects were never mutated in place.
    expect(intermediateManifests).toEqual({});
    expect(intermediateStates).toEqual({ wb: 'loading' });
    expect(finalManifests).toEqual({ wb: manifest });
    expect(finalStates).toEqual({ wb: 'ready' });
    expect(manifestRefs.length).toBeGreaterThanOrEqual(2);
    expect(stateRefs.length).toBeGreaterThanOrEqual(2);
  });

  it('clears cached plugins and pluginsDir via clearCatalog and keeps subscriptions idempotent', async () => {
    connectAuth();
    const plain = makePlugin({ id: 'plain', managementRoutes: [] });
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: '/data/plugins',
      plugins: [plain],
    });

    await usePluginCatalogStore.getState().ensureLoaded();
    expect(usePluginCatalogStore.getState().pluginsDir).toBe('/data/plugins');
    const revBeforeClear = usePluginCatalogStore.getState().catalogRevision;

    usePluginCatalogStore.getState().clearCatalog();
    expect(usePluginCatalogStore.getState().scopeKey).toBe('');
    expect(usePluginCatalogStore.getState().plugins).toEqual([]);
    expect(usePluginCatalogStore.getState().pluginsDir).toBeNull();
    expect(usePluginCatalogStore.getState().status).toBe('idle');
    expect(usePluginCatalogStore.getState().catalogRevision).toBe(revBeforeClear + 1);

    // Re-initializing subscriptions cleans up prior handlers so window events fire once.
    initPluginCatalogSubscriptions();
    initPluginCatalogSubscriptions();
    const revBeforeEvent = usePluginCatalogStore.getState().catalogRevision;
    windowBus.dispatchEvent(new Event('unauthorized'));
    expect(usePluginCatalogStore.getState().catalogRevision).toBe(revBeforeEvent + 1);
  });

  it('clears all plugin host bridges across all 5 clearing and revocation paths', async () => {
    __resetPluginHostBridgeRegistryForTests();
    const registerMockFrame = (apiBase = 'https://panel.example.test/ctrl/api/v2/cpamp') => {
      const iframe = {
        isConnected: true,
        contentWindow: {},
      } as unknown as HTMLIFrameElement;
      const epoch = registerPluginHostBridge(iframe, { pluginId: 'workbuddy', apiBase });
      expect(epoch).not.toBeNull();
      return iframe;
    };

    // 1. clearCatalog() & reset()
    const apiBase = 'https://panel.example.test/ctrl/api/v2/cpamp';
    connectAuth({ apiBase });
    const frameClear = registerMockFrame(apiBase);
    usePluginCatalogStore.getState().clearCatalog();
    expect(isPluginHostBridgeRegistered(frameClear)).toBe(false);

    const frameReset = registerMockFrame(apiBase);
    usePluginCatalogStore.getState().reset();
    expect(isPluginHostBridgeRegistered(frameReset)).toBe(false);

    // 2. ensureLoaded catch on 401/403/404
    for (const status of [401, 403, 404]) {
      connectAuth({ apiBase, managementKey: `key-${status}` });
      const frameErr = registerMockFrame(apiBase);
      vi.spyOn(pluginsApi, 'list').mockRejectedValueOnce({ status, message: `HTTP ${status}` });
      await usePluginCatalogStore.getState().ensureLoaded({ force: true });
      expect(usePluginCatalogStore.getState().status).toBe('revoked');
      expect(isPluginHostBridgeRegistered(frameErr)).toBe(false);
    }

    // 3. revokeImmediately on manifest 401/403
    connectAuth({ apiBase, managementKey: 'key-manifest-401' });
    const frameManifestRevoke = registerMockFrame(apiBase);
    vi.spyOn(pluginsApi, 'list').mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'workbuddy' })],
    });
    vi.spyOn(pluginsApi, 'getExtensionManifest').mockResolvedValueOnce({
      status: 'unauthorized',
      httpStatus: 403,
    });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().status).toBe('revoked');
    expect(isPluginHostBridgeRegistered(frameManifestRevoke)).toBe(false);

    // 4. useAuthStore.subscribe direct scope transition
    connectAuth({ apiBase, managementKey: 'key-scope-1' });
    const frameScope = registerMockFrame(apiBase);
    expect(isPluginHostBridgeRegistered(frameScope)).toBe(true);
    connectAuth({ apiBase, managementKey: 'key-scope-2' });
    expect(isPluginHostBridgeRegistered(frameScope)).toBe(false);

    // 5. window 'unauthorized' event
    connectAuth({ apiBase, managementKey: 'key-unauth-evt' });
    const frameUnauth = registerMockFrame(apiBase);
    expect(isPluginHostBridgeRegistered(frameUnauth)).toBe(true);
    windowBus.dispatchEvent(new Event('unauthorized'));
    expect(usePluginCatalogStore.getState().status).toBe('revoked');
    expect(isPluginHostBridgeRegistered(frameUnauth)).toBe(false);
    __resetPluginHostBridgeRegistryForTests();
  });

  it('coalesces concurrent same-scope refreshCatalogCoalesced calls and classifies terminal outcomes accurately', async () => {
    // Disconnected -> unavailable without network call
    const listSpy = vi.spyOn(pluginsApi, 'list');
    expect(await usePluginCatalogStore.getState().refreshCatalogCoalesced()).toBe('unavailable');
    expect(listSpy).not.toHaveBeenCalled();

    // Concurrent calls in same scope share one forced refresh without aborting each other
    connectAuth({ apiBase: 'https://panel.example.test', managementKey: 'k-coalesce' });
    let resolveFirst!: (resp: PluginListResponse) => void;
    listSpy.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFirst = resolve;
        })
    );
    const p1 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    const p2 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    expect(listSpy).toHaveBeenCalledTimes(1);
    resolveFirst({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'plain', managementRoutes: [] })],
    });
    expect(await Promise.all([p1, p2])).toEqual(['ok', 'ok']);

    // pluginsEnabled: false -> unavailable
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: false,
      pluginsDir: 'plugins',
      plugins: [],
    });
    expect(await usePluginCatalogStore.getState().refreshCatalogCoalesced()).toBe('unavailable');

    // 500 error -> failed
    listSpy.mockRejectedValueOnce({ status: 500, message: 'Server error' });
    expect(await usePluginCatalogStore.getState().refreshCatalogCoalesced()).toBe('failed');

    // Scope change mid-refresh -> superseded
    let resolveSupersede!: (resp: PluginListResponse) => void;
    listSpy.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSupersede = resolve;
        })
    );
    const pSuperseded = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    connectAuth({ apiBase: 'https://panel.example.test', managementKey: 'k-next-scope' });
    resolveSupersede({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [],
    });
    expect(await pSuperseded).toBe('superseded');

    // 401 failure -> revoked, and subsequent refreshCatalogCoalesced short-circuits to revoked without network retry
    listSpy.mockRejectedValueOnce({ status: 401, message: 'Unauthorized' });
    expect(await usePluginCatalogStore.getState().refreshCatalogCoalesced()).toBe('revoked');
    const callCountAfterRevoke = listSpy.mock.calls.length;
    expect(await usePluginCatalogStore.getState().refreshCatalogCoalesced()).toBe('revoked');
    expect(listSpy).toHaveBeenCalledTimes(callCountAfterRevoke);
  });

  it('aborts pluginsApi.list signal and prevents callers from joining a superseded epoch after invalidate() or concurrent ensureLoaded({ force: true })', async () => {
    connectAuth({ apiBase: 'https://panel.example.test', managementKey: 'k-epoch' });

    const signals: Array<AbortSignal | undefined> = [];
    const resolvers: Array<(resp: PluginListResponse) => void> = [];
    const listSpy = vi.spyOn(pluginsApi, 'list').mockImplementation((_scope, options) => {
      signals.push(options?.signal);
      return new Promise<PluginListResponse>((resolve) => {
        resolvers.push(resolve);
      });
    });

    // 1. invalidate() supersedes in-flight refreshCatalogCoalesced and aborts its signal
    const p1 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    expect(listSpy).toHaveBeenCalledTimes(1);
    expect(signals[0]?.aborted).toBe(false);

    usePluginCatalogStore.getState().invalidate();
    expect(signals[0]?.aborted).toBe(true);

    // New caller BEFORE p1 resolves must NOT join superseded p1
    const p2 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(signals[1]?.aborted).toBe(false);

    resolvers[0]({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [makePlugin({ id: 'stale', managementRoutes: [] })] });
    resolvers[1]({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [makePlugin({ id: 'fresh', managementRoutes: [] })] });
    expect(await p1).toBe('superseded');
    expect(await p2).toBe('ok');
    expect(usePluginCatalogStore.getState().plugins.map((p) => p.id)).toEqual(['fresh']);

    // 2. Concurrent ensureLoaded({ force: true }) supersedes in-flight refreshCatalogCoalesced
    const p3 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    expect(listSpy).toHaveBeenCalledTimes(3);
    expect(signals[2]?.aborted).toBe(false);

    const pForce = usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(listSpy).toHaveBeenCalledTimes(4);
    expect(signals[2]?.aborted).toBe(true);
    expect(signals[3]?.aborted).toBe(false);

    // Subsequent refreshCatalogCoalesced must NOT join superseded p3
    const p4 = usePluginCatalogStore.getState().refreshCatalogCoalesced();
    expect(listSpy).toHaveBeenCalledTimes(5);
    expect(signals[3]?.aborted).toBe(true);
    expect(signals[4]?.aborted).toBe(false);

    resolvers[2]({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });
    resolvers[3]({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [] });
    resolvers[4]({ pluginsEnabled: true, pluginsDir: 'plugins', plugins: [makePlugin({ id: 'latest', managementRoutes: [] })] });

    await pForce;
    expect(await p3).toBe('superseded');
    expect(await p4).toBe('ok');
    expect(usePluginCatalogStore.getState().plugins.map((p) => p.id)).toEqual(['latest']);
  });

  it('retains valid cached manifest during same-artifact generation refresh and drops immediately on changed artifactSha256 or disabled/fused/removed manifest route', async () => {
    connectAuth({ apiBase: 'https://panel.example.test', managementKey: 'k-manifest-retain' });
    const shaA = 'a'.repeat(64);
    const shaB = 'b'.repeat(64);
    const m1: PluginExtensionManifest = {
      schemaVersion: 1,
      drawerTabs: [
        {
          id: 'quota',
          target: 'account-detail',
          providers: ['wb'],
          label: { en: 'Quota v1' },
          entry: '/v0/resource/plugins/wb/quota.html',
          order: 0,
        },
      ],
    };
    const m2: PluginExtensionManifest = {
      schemaVersion: 1,
      drawerTabs: [
        {
          id: 'quota',
          target: 'account-detail',
          providers: ['wb'],
          label: { en: 'Quota v2' },
          entry: '/v0/resource/plugins/wb/quota.html',
          order: 0,
        },
      ],
    };

    const listSpy = vi.spyOn(pluginsApi, 'list');
    const manifestSpy = vi.spyOn(pluginsApi, 'getExtensionManifest');

    // Initial load: gen 1, shaA
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 1, artifactSha256: shaA })],
    });
    manifestSpy.mockResolvedValueOnce({ status: 'ok', manifest: m1 });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m1 });

    // Same-artifact generation bump (gen 1 -> gen 2, SAME shaA) -> retains m1 while manifest fetch is pending
    let resolveSameSha!: (res: PluginExtensionManifestFetchResult) => void;
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 2, artifactSha256: shaA })],
    });
    manifestSpy.mockImplementationOnce(
      () =>
        new Promise<PluginExtensionManifestFetchResult>((resolve) => {
          resolveSameSha = resolve;
        })
    );
    const sameShaPromise = usePluginCatalogStore.getState().ensureLoaded({ force: true });
    await Promise.resolve();
    await Promise.resolve();
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('loading');
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m1 });
    resolveSameSha({ status: 'ok', manifest: m2 });
    await sameShaPromise;
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m2 });

    // Changed artifactSha256 (shaA -> shaB) -> drops cached manifest IMMEDIATELY while loading
    let resolveNewSha!: (res: PluginExtensionManifestFetchResult) => void;
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 3, artifactSha256: shaB })],
    });
    manifestSpy.mockImplementationOnce(
      () =>
        new Promise<PluginExtensionManifestFetchResult>((resolve) => {
          resolveNewSha = resolve;
        })
    );
    const newShaPromise = usePluginCatalogStore.getState().ensureLoaded({ force: true });
    await Promise.resolve();
    await Promise.resolve();
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('loading');
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
    resolveNewSha({ status: 'ok', manifest: m2 });
    await newShaPromise;
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m2 });

    // Fused -> drops immediately
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 3, artifactSha256: shaB, fused: true })],
    });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('absent');

    // Re-enable to verify disabled drops immediately
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 4, artifactSha256: shaB })],
    });
    manifestSpy.mockResolvedValueOnce({ status: 'ok', manifest: m2 });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m2 });

    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [
        makePlugin({
          id: 'wb',
          runtimeGeneration: 4,
          artifactSha256: shaB,
          enabled: false,
          effectiveEnabled: false,
        }),
      ],
    });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('absent');

    // Re-enable to verify manifest route removal drops immediately
    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [makePlugin({ id: 'wb', runtimeGeneration: 5, artifactSha256: shaB })],
    });
    manifestSpy.mockResolvedValueOnce({ status: 'ok', manifest: m2 });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({ wb: m2 });

    listSpy.mockResolvedValueOnce({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [
        makePlugin({
          id: 'wb',
          runtimeGeneration: 5,
          artifactSha256: shaB,
          managementRoutes: [],
        }),
      ],
    });
    await usePluginCatalogStore.getState().ensureLoaded({ force: true });
    expect(usePluginCatalogStore.getState().manifestsByPluginId).toEqual({});
    expect(usePluginCatalogStore.getState().manifestStatesByPluginId.wb).toBe('absent');
  });
});

describe('usePluginCatalogStore pure selectors', () => {
  it('picks localized text with exact, script/base-language, en, and fallback resolution', () => {
    const map = {
      'zh-CN': '简体名称',
      'zh-TW': '繁體名稱',
      en: 'English Name',
      ru: 'Русское имя',
    };
    expect(pickLocalizedText(map, 'zh-CN')).toBe('简体名称');
    expect(pickLocalizedText(map, 'zh_TW')).toBe('繁體名稱');
    expect(pickLocalizedText(map, 'zh-HK')).toBe('繁體名稱');
    expect(pickLocalizedText(map, 'ru-RU')).toBe('Русское имя');
    expect(pickLocalizedText(map, 'fr-FR')).toBe('English Name');
    expect(pickLocalizedText({ 'zh-CN': '仅中文' }, 'en', 'Default')).toBe('Default');
    expect(pickLocalizedText('  Static  ', 'en')).toBe('Static');
  });

  it('computes deterministic priority ownership excluding disabled, fused, and reserved providers', () => {
    const low = makePlugin({
      id: 'b-plugin',
      priority: 5,
      oauthProvider: 'shared',
      oauthProviders: ['shared'],
    });
    const high = makePlugin({
      id: 'z-plugin',
      priority: 20,
      oauthProvider: 'shared',
      oauthProviders: ['shared', 'codex'],
    });
    const tieA = makePlugin({
      id: 'a-tie',
      priority: 10,
      oauthProvider: 'tie-prov',
      oauthProviders: ['tie-prov'],
    });
    const tieB = makePlugin({
      id: 'b-tie',
      priority: 10,
      oauthProvider: 'tie-prov',
      oauthProviders: ['tie-prov'],
    });
    const fused = makePlugin({
      id: 'fused',
      fused: true,
      priority: 100,
      oauthProvider: 'shared',
      oauthProviders: ['shared'],
    });
    const disabled = makePlugin({
      id: 'disabled',
      effectiveEnabled: false,
      priority: 100,
      oauthProvider: 'shared',
      oauthProviders: ['shared'],
    });

    const { ownerByProvider, claimantsByProvider } = computePluginProviderOwnership([
      low,
      high,
      tieB,
      tieA,
      fused,
      disabled,
    ]);

    expect(ownerByProvider.get('shared')?.id).toBe('z-plugin');
    expect(claimantsByProvider.get('shared')?.map((p) => p.id)).toEqual(['z-plugin', 'b-plugin']);
    expect(ownerByProvider.get('tie-prov')?.id).toBe('a-tie');
    expect(ownerByProvider.has('codex')).toBe(false);
  });

  it('applies ASCII code-point tie-breaking and built-in reservation consistently for OAuth entry owners', () => {
    const upper = makePlugin({
      id: 'Z-plugin',
      priority: 10,
      oauthProvider: 'shared-oauth',
      oauthProviders: ['shared-oauth', 'muse', 'anti-gravity', 'siwc'],
      oauthProviderEntries: [{ identifier: 'shared-oauth', name: 'Upper' }],
    });
    const lower = makePlugin({
      id: 'a-plugin',
      priority: 10,
      oauthProvider: 'shared-oauth',
      oauthProviders: ['shared-oauth', 'lower-only'],
      oauthProviderEntries: [
        { identifier: 'shared-oauth', name: 'Lower' },
        { identifier: 'lower-only', name: 'Lower Only' },
      ],
    });
    const hyphen = makePlugin({
      id: 'a-b',
      priority: 10,
      oauthProvider: 'punct-oauth',
      oauthProviders: ['punct-oauth'],
    });
    const underscore = makePlugin({
      id: 'a_b',
      priority: 10,
      oauthProvider: 'punct-oauth',
      oauthProviders: ['punct-oauth'],
    });
    const fused = makePlugin({
      id: '0-fused',
      priority: 99,
      fused: true,
      oauthProvider: 'shared-oauth',
      oauthProviders: ['shared-oauth'],
    });
    const invalidId = makePlugin({
      id: 'bad..plugin',
      priority: 99,
      oauthProvider: 'shared-oauth',
      oauthProviders: ['shared-oauth'],
    });

    const all = [lower, upper, underscore, hyphen, fused, invalidId];
    expect(selectEffectivePlugins(all).map((p) => p.id)).toEqual([
      'Z-plugin',
      'a-b',
      'a-plugin',
      'a_b',
    ]);

    const owners = resolveEffectivePluginOAuthEntryOwners(all);
    expect(owners.get('shared-oauth')?.plugin.id).toBe('Z-plugin');
    expect(owners.get('punct-oauth')?.plugin.id).toBe('a-b');
    expect(owners.get('lower-only')?.plugin.id).toBe('a-plugin');
    expect(owners.has('muse')).toBe(false);
    expect(owners.has('anti-gravity')).toBe(false);
    expect(owners.has('siwc')).toBe(false);

    const providerOwnership = computePluginProviderOwnership(all);
    expect(providerOwnership.ownerByProvider.get('shared-oauth')?.id).toBe('Z-plugin');
    expect(providerOwnership.ownerByProvider.get('punct-oauth')?.id).toBe('a-b');
    expect(providerOwnership.ownerByProvider.has('muse')).toBe(false);
    expect(providerOwnership.ownerByProvider.has('anti-gravity')).toBe(false);
    expect(providerOwnership.ownerByProvider.has('siwc')).toBe(false);
  });

  it('resolves provider brand names and themed logos safely', () => {
    const plugin = makePlugin({
      id: 'wb',
      oauthProvider: 'wb-cn',
      oauthProviders: ['wb-cn', 'wb-global'],
      oauthProviderEntries: [
        {
          identifier: 'wb-cn',
          name: 'Entry &amp;amp; CN',
          logo: '/v0/resource/plugins/wb/entry-light.png',
          logoDark: '/v0/resource/plugins/wb/entry-dark.png',
        },
        {
          identifier: 'wb-global',
          name: 'Entry &amp; Global',
          logo: '/v0/resource/plugins/other/hijack.png',
        },
      ],
      logo: '/v0/resource/plugins/wb/plugin-logo.png',
      metadata: {
        name: 'Plugin &amp; Title',
        version: '1.0.0',
        author: 'A',
        githubRepository: '',
        logo: '/v0/resource/plugins/wb/plugin-logo.png',
        configFields: [],
      },
    });
    const manifest: PluginExtensionManifest = {
      schemaVersion: 1,
      locales: { 'zh-CN': { name: '插件中文' }, en: { name: 'Plugin EN' } },
      providers: {
        'wb-cn': {
          name: 'Static WB',
          locales: { 'zh-CN': { name: 'Manifest 华区' } },
          logo: '/v0/resource/plugins/wb/manifest-light.png',
          logoDark: '/v0/resource/plugins/wb/manifest-dark.png',
        },
      },
    };
    const state = { pluginsEnabled: true, plugins: [plugin], manifestsByPluginId: { wb: manifest } };

    vi.stubGlobal('window', { location: { origin: 'https://panel.example.test' } });

    expect(resolvePluginProviderBrand(state, 'codex', 'light', 'en', '')).toBeNull();
    expect(
      resolvePluginProviderBrand({ ...state, pluginsEnabled: false }, 'wb-cn', 'light', 'en', '')
    ).toBeNull();

    const cnZh = resolvePluginProviderBrand(state, 'wb_cn', 'dark', 'zh-CN', '');
    expect(cnZh?.displayName).toBe('Manifest 华区');
    expect(cnZh?.logoUrl).toBe('https://panel.example.test/v0/resource/plugins/wb/manifest-dark.png');

    // Falls back to entry.name (single-pass decoded) when manifest has no matching provider locale/name.
    const globalBrand = resolvePluginProviderBrand(state, 'wb-global', 'light', 'en', '');
    expect(globalBrand?.displayName).toBe('Entry & Global');
    // Rejects cross-plugin entry logo and falls back to owned plugin logo.
    expect(globalBrand?.logoUrl).toBe(
      'https://panel.example.test/v0/resource/plugins/wb/plugin-logo.png'
    );

    // Credential provider slug falls back to manifest.locales then getPluginTitle.
    const credBrand = resolvePluginProviderBrand(state, 'wb-cred', 'light', 'en', '');
    expect(credBrand?.displayName).toBe('Plugin EN');

    // Single-pass decoding on entry.name: &amp;amp; -> &amp;
    const cnEn = resolvePluginProviderBrand(
      { pluginsEnabled: true, plugins: [plugin], manifestsByPluginId: {} },
      'wb-cn',
      'light',
      'en',
      ''
    );
    expect(cnEn?.displayName).toBe('Entry &amp; CN');
  });

  it('resolves OAuth reauth targets cleanly and refuses to guess across ambiguous plugins or multi-entry suites', () => {
    const uniquePlugin = makePlugin({
      id: 'single-plugin',
      oauthProvider: 'single-oauth',
      oauthProviders: ['single-oauth'],
      oauthProviderEntries: [{ identifier: 'single-oauth' }],
      credentialProvider: 'single-cred',
    });
    const suitePlugin = makePlugin({
      id: 'suite-plugin',
      oauthProvider: 'suite-cn',
      oauthProviders: ['suite-cn', 'suite-global'],
      oauthProviderEntries: [{ identifier: 'suite-cn' }, { identifier: 'suite-global' }],
      credentialProvider: 'suite-cred',
    });
    const competingA = makePlugin({
      id: 'comp-a',
      priority: 50,
      oauthProvider: 'shared-slug',
      oauthProviders: ['shared-slug'],
    });
    const competingB = makePlugin({
      id: 'comp-b',
      priority: 10,
      oauthProvider: 'shared-slug',
      oauthProviders: ['shared-slug'],
    });

    const state = {
      pluginsEnabled: true,
      plugins: [uniquePlugin, suitePlugin, competingA, competingB],
      manifestsByPluginId: {},
    };

    expect(resolvePluginOAuthReauthTarget(state, 'codex')).toBeNull();
    expect(resolvePluginOAuthReauthTarget(state, 'single-cred')).toEqual({
      kind: 'unique',
      oauthProvider: 'single-oauth',
      pluginId: 'single-plugin',
      pluginInstanceKey: getPluginInstanceKey(uniquePlugin),
    });
    expect(resolvePluginOAuthReauthTarget(state, 'suite-global')).toEqual({
      kind: 'unique',
      oauthProvider: 'suite-global',
      pluginId: 'suite-plugin',
      pluginInstanceKey: getPluginInstanceKey(suitePlugin),
    });
    expect(
      getPluginInstanceKey(makePlugin({ id: 'wb', runtimeGeneration: 1, artifactSha256: 'aaa' }))
    ).not.toBe(
      getPluginInstanceKey(makePlugin({ id: 'wb', runtimeGeneration: 2, artifactSha256: 'aaa' }))
    );
    expect(
      getPluginInstanceKey(makePlugin({ id: 'wb', runtimeGeneration: 1, artifactSha256: 'aaa' }))
    ).not.toBe(
      getPluginInstanceKey(makePlugin({ id: 'wb', runtimeGeneration: 1, artifactSha256: 'bbb' }))
    );
    expect(resolvePluginOAuthReauthTarget(state, 'suite-cred')).toEqual({
      kind: 'ambiguous',
      pluginIds: ['suite-plugin'],
      oauthProviders: ['suite-cn', 'suite-global'],
    });
    expect(resolvePluginOAuthReauthTarget(state, 'shared-slug')).toEqual({
      kind: 'ambiguous',
      pluginIds: ['comp-a', 'comp-b'],
    });
  });

  it('resolves and sorts account-detail plugin tabs safely and parses tab IDs', () => {
    vi.stubGlobal('window', { location: { origin: 'https://panel.example.test' } });
    const plugin = makePlugin({ id: 'wb' });
    const manifest: PluginExtensionManifest = {
      schemaVersion: 1,
      drawerTabs: [
        {
          id: 'z-tab',
          target: 'account-detail',
          providers: ['wb-cn'],
          label: { en: 'Z Tab' },
          entry: '/v0/resource/plugins/wb/z.html',
          order: 1,
        },
        {
          id: 'a-tab',
          target: 'account-detail',
          providers: ['wb-cn'],
          label: { en: 'A Tab' },
          entry: '/v0/resource/plugins/wb/a.html',
          order: 1,
        },
        {
          id: 'quota-tab',
          target: 'account-detail',
          providers: ['wb-quota'],
          label: { en: 'Quota Tab', 'zh-CN': '额度' },
          entry: '/v0/resource/plugins/wb/q.html',
          order: 0,
        },
        {
          id: 'bad-entry',
          target: 'account-detail',
          providers: ['wb-cn'],
          label: { en: 'Bad' },
          entry: '/v0/resource/plugins/other/evil.html',
          order: 0,
        },
      ],
    };

    const state = { pluginsEnabled: true, plugins: [plugin], manifestsByPluginId: { wb: manifest } };

    expect(resolveAccountDetailPluginTabs(state, { provider: 'codex' }, 'en', '')).toEqual([]);
    const tabs = resolveAccountDetailPluginTabs(
      state,
      { provider: 'wb_cn', quotaProvider: 'wb_quota', quotaPluginId: 'wb' },
      'zh-CN',
      ''
    );
    expect(tabs.map((t) => t.fullTabId)).toEqual([
      'plugin:wb:quota-tab',
      'plugin:wb:a-tab',
      'plugin:wb:z-tab',
    ]);
    expect(tabs[0].label).toBe('额度');
    expect(tabs[0].entryUrl).toBe('https://panel.example.test/v0/resource/plugins/wb/q.html');

    // Mismatched quotaPluginId when provider isn't directly owned yields [].
    expect(
      resolveAccountDetailPluginTabs(
        state,
        { provider: 'unknown-acct', quotaProvider: 'wb-quota', quotaPluginId: 'other-plugin' },
        'en',
        ''
      )
    ).toEqual([]);

    expect(parsePluginDetailTabId('plugin:wb:quota-tab')).toEqual({
      pluginId: 'wb',
      tabId: 'quota-tab',
    });
    expect(parsePluginDetailTabId('plugin:a..b:tab')).toBeNull();
    expect(parsePluginDetailTabId('plugin:wb:UpperCase')).toBeNull();
    expect(parsePluginDetailTabId('overview')).toBeNull();
  });
});
