import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import type { ModelPriceSyncResponse } from '@/services/api/usageService';
import {
  buildSwrScopeKey,
  clearSwrCache,
  DEFAULT_SWR_STALE_TIME_MS,
  prefetchSwr,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import { invalidatePriceCaches } from '@/services/cache/swrInvalidation';
import type { ModelPrice } from '@/utils/usage';
import { useUsageData, type UseUsageDataReturn } from './useUsageData';

const mocks = vi.hoisted(() => ({
  auth: { apiBase: 'https://gateway-a.test', managementKey: 'key-a' },
  availability: {} as PanelFeatureAvailability,
  getModelPrices: vi.fn(),
  saveModelPrices: vi.fn(),
  syncModelPrices: vi.fn(),
  getApiKeyAliases: vi.fn(),
  loadLocalPrices: vi.fn(),
  saveLocalPrices: vi.fn(),
  clearLocalPrices: vi.fn(),
  loadScopedPrices: vi.fn(),
  saveScopedPrices: vi.fn(),
  clearScopedPrices: vi.fn(),
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => mocks.availability,
}));
vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: typeof mocks.auth) => unknown) => selector(mocks.auth),
}));
vi.mock('@/stores/useNotificationStore', () => ({
  useNotificationStore: { getState: () => ({ showNotification: vi.fn() }) },
}));
vi.mock('@/i18n', () => ({ default: { t: (key: string) => key } }));
vi.mock('@/services/api/usageService', () => ({
  usageServiceApi: {
    getModelPrices: mocks.getModelPrices,
    saveModelPrices: mocks.saveModelPrices,
    syncModelPrices: mocks.syncModelPrices,
    getApiKeyAliases: mocks.getApiKeyAliases,
    getUsage: vi.fn(),
  },
}));
vi.mock('@/utils/usage', () => ({
  loadModelPrices: mocks.loadLocalPrices,
  saveModelPrices: mocks.saveLocalPrices,
  clearModelPrices: mocks.clearLocalPrices,
  loadModelPriceFallback: mocks.loadScopedPrices,
  saveModelPriceFallback: mocks.saveScopedPrices,
  clearModelPriceFallback: mocks.clearScopedPrices,
}));
vi.mock('@/services/usageImportSession', () => ({
  cancelUsageImportFile: vi.fn(),
  uploadUsageImportFile: vi.fn(),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const availabilityFor = (managerServiceBase: string): PanelFeatureAvailability => ({
  checking: false,
  panelHostConfirmed: true,
  panelHostMode: 'manager_embedded',
  panelBase: managerServiceBase,
  managerServiceBase,
  managerServiceAvailable: true,
  requestMonitoringAvailable: true,
  modelPricesAvailable: true,
  serverCodexInspectionAvailable: true,
  dockerSetupAvailable: true,
  externalManagerConfigAvailable: false,
  reason: '',
});

const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
};

const price = (prompt: number): ModelPrice => ({ prompt, completion: prompt * 2, cache: 0 });

describe('useUsageData model price scope', () => {
  let renderer: ReactTestRenderer | undefined;
  let latest: UseUsageDataReturn;

  function Harness({ paused = false }: { paused?: boolean }) {
    const result = useUsageData({ loadUsageEvents: false, paused });
    useEffect(() => {
      latest = result;
    }, [result]);
    return null;
  }

  const mount = async (paused = false) => {
    await act(async () => {
      renderer = create(<Harness paused={paused} />);
      await Promise.resolve();
    });
  };
  const rerender = async (paused = false) => {
    await act(async () => {
      renderer!.update(<Harness paused={paused} />);
      await Promise.resolve();
    });
  };

  beforeEach(() => {
    vi.clearAllMocks();
    mocks.auth = { apiBase: 'https://gateway-a.test', managementKey: 'key-a' };
    mocks.availability = availabilityFor('http://manager-a.local');
    mocks.loadLocalPrices.mockReturnValue({});
    mocks.loadScopedPrices.mockReturnValue({});
    mocks.getApiKeyAliases.mockResolvedValue({ items: [] });
  });

  afterEach(() => {
    act(() => renderer?.unmount());
    renderer = undefined;
  });

  it('drops a previous-connection price response that resolves after the new scope loaded', async () => {
    const oldRead = deferred<{ prices: Record<string, ModelPrice> }>();
    const newRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(oldRead.promise).mockReturnValueOnce(newRead.promise);

    await mount();

    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();
    expect(latest.modelPrices).toEqual({});

    await act(async () => {
      newRead.resolve({ prices: { 'b-model': price(2) } });
      await Promise.resolve();
    });
    expect(Object.keys(latest.modelPrices)).toEqual(['b-model']);

    await act(async () => {
      oldRead.resolve({ prices: { 'a-model': price(9) } });
      await Promise.resolve();
    });
    expect(Object.keys(latest.modelPrices)).toEqual(['b-model']);
  });

  it('keeps the new scope prices when the previous-connection read fails', async () => {
    const oldRead = deferred<{ prices: Record<string, ModelPrice> }>();
    const newRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(oldRead.promise).mockReturnValueOnce(newRead.promise);

    await mount();
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();

    await act(async () => {
      newRead.resolve({ prices: { 'b-model': price(2) } });
      await Promise.resolve();
    });
    mocks.loadLocalPrices.mockReturnValue({ 'local-model': price(7) });

    await act(async () => {
      oldRead.reject(new Error('old scope offline'));
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'b-model': price(2) });
    expect(latest.modelPricesLoaded).toBe(true);
  });

  it('treats a successful empty price result as a loaded snapshot', async () => {
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    // Nothing to migrate: this exercises the verified-empty branch, not the
    // save-backfill fallback.
    mocks.loadLocalPrices.mockReturnValue({});

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    expect(latest.modelPricesLoaded).toBe(true);
    expect(latest.modelPrices).toEqual({});
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();
  });

  it('keeps the last successful snapshot when a same-scope re-read fails', async () => {
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'a-model': price(3) } });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'a-model': price(3) });

    mocks.loadLocalPrices.mockReturnValue({ 'local-model': price(5) });
    mocks.getModelPrices.mockRejectedValueOnce(new Error('offline'));
    await act(async () => {
      await latest.reloadModelPrices();
    });

    expect(latest.modelPrices).toEqual({ 'a-model': price(3) });
    expect(latest.modelPricesLoaded).toBe(true);
  });

  it('still migrates legacy unscoped prices into the current scope', async () => {
    mocks.loadLocalPrices.mockReturnValue({ 'legacy-model': price(6) });
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.saveModelPrices.mockResolvedValueOnce({ prices: { 'legacy-model': price(6) } });

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);
    expect(mocks.saveModelPrices.mock.calls[0][1]).toEqual({ 'legacy-model': price(6) });
    expect(latest.modelPrices).toEqual({ 'legacy-model': price(6) });
    expect(mocks.clearLocalPrices).toHaveBeenCalled();
  });

  it('drops a scoped fallback when the server returns an authoritative empty result', async () => {
    mocks.loadScopedPrices.mockReturnValue({ 'local-edit': price(8) });
    mocks.getModelPrices.mockResolvedValue({ prices: {} });

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    expect(mocks.saveModelPrices).not.toHaveBeenCalled();
    expect(latest.modelPrices).toEqual({});
    expect(mocks.clearScopedPrices).toHaveBeenCalledWith(expect.stringContaining('gateway-a.test'));
  });

  it('uses scoped local edits only when the read itself fails', async () => {
    mocks.loadScopedPrices.mockReturnValue({ 'local-edit': price(8) });
    mocks.getModelPrices.mockRejectedValue(new Error('offline'));

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    expect(latest.modelPrices).toEqual({ 'local-edit': price(8) });
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();
    expect(mocks.clearScopedPrices).not.toHaveBeenCalled();
  });

  it('keeps a failed save for its own scope instead of the shared legacy entry', async () => {
    // Behavioural storage double: the scoped entry and the legacy entry are
    // separate, exactly like localStorage.
    const scopedStore = new Map<string, Record<string, ModelPrice>>();
    let legacyStore: Record<string, ModelPrice> = {};
    mocks.saveScopedPrices.mockImplementation(
      (scope: string, prices: Record<string, ModelPrice>) => {
        scopedStore.set(scope, prices);
      }
    );
    mocks.loadScopedPrices.mockImplementation((scope: string) => scopedStore.get(scope) ?? {});
    mocks.saveLocalPrices.mockImplementation((prices: Record<string, ModelPrice>) => {
      legacyStore = prices;
    });
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);

    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(true);

    mocks.saveModelPrices.mockRejectedValueOnce(new Error('save offline'));
    await act(async () => {
      await expect(latest.setModelPrices({ 'a-model': price(9) })).rejects.toThrow('save offline');
    });
    expect(mocks.saveLocalPrices).not.toHaveBeenCalled();
    expect(legacyStore).toEqual({});
    expect(scopedStore.size).toBe(0);
    expect(latest.modelPrices).toEqual({});

    const apiSavesBefore = mocks.saveModelPrices.mock.calls.length;
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    await rerender();
    await act(async () => {
      await Promise.resolve();
    });

    // Connection B must neither migrate A's failed edits nor show them.
    expect(mocks.saveModelPrices.mock.calls.length).toBe(apiSavesBefore);
    expect(latest.modelPrices).toEqual({});
    expect(latest.modelPricesLoaded).toBe(true);
  });

  it('does not publish a read that resolves after a successful save in the same scope', async () => {
    const read = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(read.promise);
    await mount();

    mocks.saveModelPrices.mockResolvedValueOnce({ prices: { 'saved-model': price(4) } });
    await act(async () => {
      await latest.setModelPrices({ 'saved-model': price(4) });
    });
    expect(latest.modelPrices).toEqual({ 'saved-model': price(4) });

    await act(async () => {
      read.resolve({ prices: { 'old-model': price(1) } });
      await Promise.resolve();
    });

    expect(latest.modelPrices).toEqual({ 'saved-model': price(4) });
  });

  it('reports a superseded sync as stale instead of returning the previous scope result', async () => {
    const sync = deferred<ModelPriceSyncResponse>();
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    mocks.syncModelPrices.mockReturnValueOnce(sync.promise);

    let pending!: Promise<ModelPriceSyncResponse | null>;
    act(() => {
      pending = latest.syncModelPrices(['a-model']);
    });

    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();

    sync.resolve({
      prices: {},
      imported: 0,
      skipped: 0,
      candidates: [
        {
          model: 'a-model',
          candidates: [
            {
              sourceModelId: 'gateway-a-model',
              score: 0.9,
              reason: 'similar-name',
              price: price(3),
            },
          ],
        },
      ],
      unmatched: [],
      preserved: [],
    });
    await act(async () => {
      expect(await pending).toBeNull();
    });

    expect(latest.modelPrices).toEqual({});
  });

  it('forwards includeRuntimeModels sync options to usageServiceApi.syncModelPrices', async () => {
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: { 'runtime-model': price(2) },
      imported: 1,
      skipped: 0,
      runtimeModelCount: 1,
    });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    await act(async () => {
      await latest.syncModelPrices([], { includeRuntimeModels: true });
    });

    expect(mocks.syncModelPrices).toHaveBeenCalledWith(
      'http://manager-a.local',
      'key-a',
      [],
      { includeRuntimeModels: true }
    );
    expect(latest.modelPrices).toEqual({ 'runtime-model': price(2) });
  });

  it('ignores a stale scope save without disturbing the current scope', async () => {
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'a-model': price(1) } });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    const staleSetter = latest.setModelPrices;

    // Switch to B while B's price read is still in flight.
    const bRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(bRead.promise);
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();

    const apiSavesBefore = mocks.saveModelPrices.mock.calls.length;
    await act(async () => {
      await staleSetter({ 'stale-model': price(9) });
    });
    // The previous connection's captured setter must not write anything, nor
    // invalidate the read that is in flight for the current connection.
    expect(mocks.saveModelPrices.mock.calls.length).toBe(apiSavesBefore);

    await act(async () => {
      bRead.resolve({ prices: { 'b-model': price(2) } });
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'b-model': price(2) });
  });

  it('ignores a stale scope sync without disturbing the current scope', async () => {
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'a-model': price(1) } });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    const staleSync = latest.syncModelPrices;

    const bRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(bRead.promise);
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();

    const syncCallsBefore = mocks.syncModelPrices.mock.calls.length;
    let result: ModelPriceSyncResponse | null = null;
    await act(async () => {
      result = await staleSync(['a-model']);
    });
    expect(result).toBeNull();
    expect(mocks.syncModelPrices.mock.calls.length).toBe(syncCallsBefore);

    await act(async () => {
      bRead.resolve({ prices: { 'b-model': price(2) } });
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'b-model': price(2) });
  });

  it('reports the price read in flight for the current scope only', async () => {
    const readA = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(readA.promise);
    await mount();
    expect(latest.modelPricesLoading).toBe(true);

    const readB = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(readB.promise);
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();
    expect(latest.modelPricesLoading).toBe(true);

    await act(async () => {
      readA.resolve({ prices: { 'a-model': price(1) } });
      await Promise.resolve();
    });
    // The stale read must not clear the current scope's loading state.
    expect(latest.modelPricesLoading).toBe(true);

    await act(async () => {
      readB.resolve({ prices: {} });
      await Promise.resolve();
    });
    expect(latest.modelPricesLoading).toBe(false);
  });

  it('clears modelPricesLoading when a save supersedes an in-flight read', async () => {
    const read = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(read.promise);
    await mount();
    expect(latest.modelPricesLoading).toBe(true);

    mocks.saveModelPrices.mockRejectedValueOnce(new Error('save offline'));
    await act(async () => {
      await expect(latest.setModelPrices({ 'saved-model': price(4) })).rejects.toThrow(
        'save offline'
      );
    });
    expect(latest.modelPricesLoading).toBe(false);

    await act(async () => {
      read.reject(new Error('read offline'));
      await Promise.resolve();
    });
    expect(latest.modelPricesLoading).toBe(false);
  });

  it('ignores a stale scope reloadModelPrices without sticking modelPricesLoading or dropping the current read', async () => {
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'a-model': price(1) } });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    const staleReload = latest.reloadModelPrices;

    const bRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(bRead.promise);
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender();

    const readsBefore = mocks.getModelPrices.mock.calls.length;
    await act(async () => {
      await staleReload();
    });
    expect(mocks.getModelPrices.mock.calls.length).toBe(readsBefore);

    await act(async () => {
      bRead.resolve({ prices: { 'b-model': price(2) } });
      await Promise.resolve();
    });
    expect(latest.modelPricesLoading).toBe(false);
    expect(latest.modelPrices).toEqual({ 'b-model': price(2) });
  });

  it('suppresses automatic price and alias fetches while paused and resumes cleanly when unpaused', async () => {
    mocks.getModelPrices.mockResolvedValue({ prices: { 'a-model': price(1) } });
    mocks.getApiKeyAliases.mockResolvedValue({ items: [] });

    await mount(true);
    expect(mocks.getModelPrices).not.toHaveBeenCalled();
    expect(mocks.getApiKeyAliases).not.toHaveBeenCalled();
    expect(latest.modelPricesLoading).toBe(false);

    // Config/availability change while paused still triggers zero background requests.
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = availabilityFor('http://manager-b.local');
    await rerender(true);
    expect(mocks.getModelPrices).not.toHaveBeenCalled();
    expect(mocks.getApiKeyAliases).not.toHaveBeenCalled();

    // Unpausing fetches immediately.
    await rerender(false);
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
    expect(mocks.getApiKeyAliases).toHaveBeenCalledTimes(1);
  });

  it('synchronizes saved and synced model prices across mounted same-scope consumers and supersedes stale reads', async () => {
    clearSwrCache();
    let monitoringState!: UseUsageDataReturn;
    let pricesPageState!: UseUsageDataReturn;

    function DualHarness() {
      const monitoring = useUsageData({ loadUsageEvents: false });
      const pricesPage = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        monitoringState = monitoring;
        pricesPageState = pricesPage;
      }, [monitoring, pricesPage]);
      return null;
    }

    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    await act(async () => {
      renderer = create(<DualHarness />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(monitoringState.modelPrices).toEqual({});
    expect(monitoringState.modelPricesLoaded).toBe(true);

    // Start a slow read on consumer A while consumer B syncs prices.
    const staleRead = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(staleRead.promise);
    const syncedPrices = { 'gpt-6.3-astra': price(8) };
    mocks.syncModelPrices.mockResolvedValueOnce({
      prices: syncedPrices,
      candidates: [],
      matched: syncedPrices,
      unmatched: [],
      imported: 1,
      skipped: 0,
    } satisfies ModelPriceSyncResponse);

    let staleReloadPromise!: Promise<void>;
    await act(async () => {
      staleReloadPromise = monitoringState.reloadModelPrices({ silent: true });
      await pricesPageState.syncModelPrices(['gpt-6.3-astra']);
      await Promise.resolve();
    });

    // Consumer A receives the synced snapshot immediately without another GET.
    expect(monitoringState.modelPrices).toEqual(syncedPrices);
    expect(monitoringState.modelPricesLoaded).toBe(true);

    // Resolving the earlier stale empty GET must not overwrite the synced prices.
    await act(async () => {
      staleRead.resolve({ prices: {} });
      await staleReloadPromise;
      await Promise.resolve();
    });
    expect(monitoringState.modelPrices).toEqual(syncedPrices);

    // Subsequent manual save on consumer B also propagates immediately to consumer A.
    const savedPrices = { 'gpt-6.3-astra': price(8), 'gpt-5.6-luna': price(0.2) };
    mocks.saveModelPrices.mockResolvedValueOnce({ prices: savedPrices });
    await act(async () => {
      await pricesPageState.setModelPrices(savedPrices);
      await Promise.resolve();
    });
    expect(monitoringState.modelPrices).toEqual(savedPrices);
  });

  it('does not let another consumer GET overwrite an in-flight save or cancel an in-flight sync', async () => {
    clearSwrCache();
    let monitoringState!: UseUsageDataReturn;
    let pricesPageState!: UseUsageDataReturn;

    function DualHarness() {
      const monitoring = useUsageData({ loadUsageEvents: false });
      const pricesPage = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        monitoringState = monitoring;
        pricesPageState = pricesPage;
      }, [monitoring, pricesPage]);
      return null;
    }

    mocks.getModelPrices.mockResolvedValue({ prices: { 'old-model': price(1) } });
    await act(async () => {
      renderer = create(<DualHarness />);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Consumer B begins an in-flight save with optimistic state while consumer A finishes an older GET.
    const pendingSave = deferred<{ prices: Record<string, ModelPrice> }>();
    const editedPrices = { 'old-model': price(1), 'edited-model': price(5) };
    mocks.saveModelPrices.mockReturnValueOnce(pendingSave.promise);
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'old-model': price(1) } });

    let savePromise!: Promise<void>;
    await act(async () => {
      savePromise = pricesPageState.setModelPrices(editedPrices);
      await Promise.resolve();
    });
    expect(pricesPageState.modelPrices).toEqual(editedPrices);

    await act(async () => {
      await monitoringState.reloadModelPrices({ silent: true });
      await Promise.resolve();
    });
    expect(pricesPageState.modelPrices).toEqual(editedPrices);

    await act(async () => {
      pendingSave.resolve({ prices: editedPrices });
      await savePromise;
      await Promise.resolve();
    });
    expect(monitoringState.modelPrices).toEqual(editedPrices);
    expect(pricesPageState.modelPrices).toEqual(editedPrices);

    // Consumer B begins an in-flight sync while consumer A finishes a GET; sync must still settle and propagate.
    const pendingSync = deferred<ModelPriceSyncResponse>();
    const syncedPrices = { ...editedPrices, 'synced-model': price(9) };
    mocks.syncModelPrices.mockReturnValueOnce(pendingSync.promise);
    mocks.getModelPrices.mockResolvedValueOnce({ prices: editedPrices });

    let syncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      syncPromise = pricesPageState.syncModelPrices(['synced-model']);
      await monitoringState.reloadModelPrices({ silent: true });
      await Promise.resolve();
    });

    let syncResult: ModelPriceSyncResponse | null = null;
    await act(async () => {
      pendingSync.resolve({
        prices: syncedPrices,
        candidates: [],
        matched: { 'synced-model': price(9) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      syncResult = await syncPromise;
      await Promise.resolve();
    });
    expect(syncResult).not.toBeNull();
    expect(pricesPageState.modelPrices).toEqual(syncedPrices);
    expect(monitoringState.modelPrices).toEqual(syncedPrices);
  });

  it('reloads only on explicit invalidation when reloadModelPrices is called with onlyIfInvalidated', async () => {
    vi.useFakeTimers();
    try {
      clearSwrCache();
      mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'a-model': price(1) } });
      await mount();
      await act(async () => {
        await Promise.resolve();
      });
      expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
      expect(latest.modelPrices).toEqual({ 'a-model': price(1) });

      // Age past stale time without explicit invalidation: no refetch.
      vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS * 2);
      await act(async () => {
        await latest.reloadModelPrices({ silent: true, onlyIfInvalidated: true });
        await Promise.resolve();
      });
      expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);

      // Explicit invalidation without a direct snapshot write triggers one silent refetch.
      invalidatePriceCaches();
      mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'b-model': price(2) } });
      await act(async () => {
        await latest.reloadModelPrices({ silent: true, onlyIfInvalidated: true });
        await Promise.resolve();
      });
      expect(mocks.getModelPrices).toHaveBeenCalledTimes(2);
      expect(latest.modelPrices).toEqual({ 'b-model': price(2) });
    } finally {
      vi.useRealTimers();
    }
  });

  it('completes legacy price migration even if a same-key prefetch GET writes {} while migration PUT is in flight', async () => {
    clearSwrCache();
    const legacyPrices = { 'legacy-model': price(4) };
    mocks.loadLocalPrices.mockReturnValue(legacyPrices);

    const migrationPut = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockResolvedValueOnce({ prices: {} });
    mocks.saveModelPrices.mockReturnValueOnce(migrationPut.promise);

    let monitoringState!: UseUsageDataReturn;
    let secondaryState!: UseUsageDataReturn;
    function DualHarness() {
      const monitoring = useUsageData({ loadUsageEvents: false });
      const secondary = useUsageData({ loadUsageEvents: false, paused: true });
      useEffect(() => {
        monitoringState = monitoring;
        secondaryState = secondary;
      }, [monitoring, secondary]);
      return null;
    }

    await act(async () => {
      renderer = create(<DualHarness />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);

    // A concurrent route-prefetch GET finishes with {} on the exact same SWR key while migration PUT is pending.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    await act(async () => {
      await prefetchSwr(swrScopeKey, ['model-prices'], async () => ({}), { cooldownMs: 0 });
      await Promise.resolve();
    });

    // Migration PUT settles: must publish migrated prices, clear legacy storage, and propagate to peers.
    await act(async () => {
      migrationPut.resolve({ prices: legacyPrices });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(monitoringState.modelPrices).toEqual(legacyPrices);
    expect(secondaryState.modelPrices).toEqual(legacyPrices);
    expect(mocks.clearLocalPrices).toHaveBeenCalled();
    expect(mocks.clearScopedPrices).toHaveBeenCalled();
  });

  it('ignores an in-flight GET resolved after clearSwrCache and allows onlyIfInvalidated reload to refetch', async () => {
    clearSwrCache();
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'v1-model': price(1) } });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'v1-model': price(1) });

    // Start a GET, then clear SWR cache before the GET settles.
    const staleGet = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(staleGet.promise);
    let staleReload!: Promise<void>;
    await act(async () => {
      staleReload = latest.reloadModelPrices({ silent: true });
      await Promise.resolve();
    });

    clearSwrCache();
    mocks.clearScopedPrices.mockClear();

    await act(async () => {
      staleGet.resolve({ prices: {} });
      await staleReload;
      await Promise.resolve();
    });

    // Rejected GET must neither overwrite state with {} nor clear invalidation / fallback storage.
    expect(latest.modelPrices).toEqual({ 'v1-model': price(1) });
    expect(mocks.clearScopedPrices).not.toHaveBeenCalled();

    // Next onlyIfInvalidated reload must still refetch because clearSwrCache invalidated the loaded snapshot.
    mocks.getModelPrices.mockResolvedValueOnce({ prices: { 'v2-model': price(2) } });
    await act(async () => {
      await latest.reloadModelPrices({ silent: true, onlyIfInvalidated: true });
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'v2-model': price(2) });
  });

  it('reconciles to a newer confirmed shared snapshot when a local mutation fails', async () => {
    clearSwrCache();
    const initialPrices = { 'model-a': price(1) };
    mocks.getModelPrices.mockResolvedValueOnce({ prices: initialPrices });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(initialPrices);

    const pendingSave = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.saveModelPrices.mockReturnValueOnce(pendingSave.promise);
    const localDraft = { 'model-a': price(1), 'local-only': price(3) };

    let saveOutcome: Promise<void>;
    await act(async () => {
      saveOutcome = latest.setModelPrices(localDraft).catch(() => undefined);
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(localDraft);

    // Another consumer publishes a newer confirmed snapshot while local save is in flight.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    const newerSharedPrices = { 'model-a': price(1), 'peer-saved': price(9) };
    await act(async () => {
      writeSwrSnapshot(swrScopeKey, ['model-prices'], newerSharedPrices);
      await Promise.resolve();
    });
    // Local optimistic edit stays intact while in flight.
    expect(latest.modelPrices).toEqual(localDraft);

    // Once the local save fails, consumer reconciles to the newer shared snapshot rather than stale initialPrices.
    await act(async () => {
      pendingSave.reject(new Error('save failed'));
      await saveOutcome!;
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(newerSharedPrices);
  });

  it('still executes legacy migration when a same-key prefetch GET writes {} before the initial hook GET resolves', async () => {
    clearSwrCache();
    let legacyStore: Record<string, ModelPrice> = { 'legacy-pre-put': price(6) };
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);
    mocks.clearLocalPrices.mockImplementation(() => {
      legacyStore = {};
    });

    const initialGet = deferred<{ prices: Record<string, ModelPrice> }>();
    const migrationPut = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(initialGet.promise);
    mocks.saveModelPrices.mockReturnValueOnce(migrationPut.promise);

    await mount();
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);

    // Same-key route prefetch finishes with {} BEFORE the hook's own GET resolves.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    await act(async () => {
      await prefetchSwr(swrScopeKey, ['model-prices'], async () => ({}), { cooldownMs: 0 });
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(false);

    // Initial GET now resolves empty -> migration PUT must still start and complete.
    await act(async () => {
      initialGet.resolve({ prices: {} });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);

    await act(async () => {
      migrationPut.resolve({ prices: { 'legacy-pre-put': price(6) } });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'legacy-pre-put': price(6) });
    expect(latest.modelPricesLoaded).toBe(true);
    expect(legacyStore).toEqual({});
  });

  it('joins an in-flight legacy migration on manual reload instead of superseding the PUT', async () => {
    clearSwrCache();
    let legacyStore: Record<string, ModelPrice> = { 'legacy-manual-reload': price(7) };
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);
    mocks.clearLocalPrices.mockImplementation(() => {
      legacyStore = {};
    });

    const migrationPut = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.saveModelPrices.mockReturnValueOnce(migrationPut.promise);

    await mount();
    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);

    // Trigger manual silent reload while migration PUT is pending.
    let reloadPromise!: Promise<void>;
    await act(async () => {
      reloadPromise = latest.reloadModelPrices({ silent: true });
      await Promise.resolve();
    });
    // Reload joined the pending migration instead of firing a competing GET.
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);

    await act(async () => {
      migrationPut.resolve({ prices: { 'legacy-manual-reload': price(7) } });
      await reloadPromise;
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual({ 'legacy-manual-reload': price(7) });
    expect(latest.modelPricesLoaded).toBe(true);
    expect(legacyStore).toEqual({});
  });

  it('serializes cross-route writes behind an in-flight legacy migration so delayed migration cannot overwrite newer prices', async () => {
    clearSwrCache();
    let legacyStore: Record<string, ModelPrice> = { 'legacy-old': price(2) };
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);
    mocks.clearLocalPrices.mockImplementation(() => {
      legacyStore = {};
    });

    const migrationPut = deferred<{ prices: Record<string, ModelPrice> }>();
    const userSavePut = deferred<{ prices: Record<string, ModelPrice> }>();
    const callOrder: string[] = [];

    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.saveModelPrices.mockImplementation((_base: string, prices: Record<string, ModelPrice>) => {
      if ('legacy-old' in prices) {
        callOrder.push('migration');
        return migrationPut.promise;
      }
      callOrder.push('user-save');
      return userSavePut.promise;
    });

    let monitoringState!: UseUsageDataReturn;
    let pricesPageState!: UseUsageDataReturn;
    function DualHarness() {
      const monitoring = useUsageData({ loadUsageEvents: false });
      const pricesPage = useUsageData({ loadUsageEvents: false, paused: true });
      useEffect(() => {
        monitoringState = monitoring;
        pricesPageState = pricesPage;
      }, [monitoring, pricesPage]);
      return null;
    }

    await act(async () => {
      renderer = create(<DualHarness />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(callOrder).toEqual(['migration']);

    // Another route sees the remote scope mutation as pending so editors wait for the fresh baseline.
    expect(pricesPageState.modelPricesLoading).toBe(true);

    // Even if a caller directly invokes setModelPrices built from the stale pre-migration map,
    // it queues behind migration and aborts once migration updates the scope baseline.
    const staleReplacement = { 'gpt-6.3-astra': price(8) };
    let saveErrorMessage = '';
    let userSavePromise!: Promise<void>;
    await act(async () => {
      userSavePromise = pricesPageState.setModelPrices(staleReplacement).catch((err: unknown) => {
        saveErrorMessage = err instanceof Error ? err.message : String(err);
      });
      await Promise.resolve();
    });
    expect(callOrder).toEqual(['migration']);

    // Migration completes first; the queued stale replacement must NOT overwrite it.
    await act(async () => {
      migrationPut.resolve({ prices: { 'legacy-old': price(2) } });
      await userSavePromise;
      await Promise.resolve();
    });
    expect(callOrder).toEqual(['migration']);
    expect(saveErrorMessage).toBe('model_prices_baseline_stale');
    expect(monitoringState.modelPrices).toEqual({ 'legacy-old': price(2) });
    expect(pricesPageState.modelPrices).toEqual({ 'legacy-old': price(2) });
    expect(pricesPageState.modelPricesLoading).toBe(false);
    // Prevent unused deferred warning in lint/type-check.
    userSavePut.resolve({ prices: {} });
  });

  it('reconciles to a confirmed shared snapshot arriving between two queued failing saves', async () => {
    clearSwrCache();
    const initialPrices = { 'model-a': price(1) };
    mocks.getModelPrices.mockResolvedValueOnce({ prices: initialPrices });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(initialPrices);

    const saveA = deferred<{ prices: Record<string, ModelPrice> }>();
    const saveB = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.saveModelPrices.mockReturnValueOnce(saveA.promise).mockReturnValueOnce(saveB.promise);

    let outcomeA!: Promise<void>;
    await act(async () => {
      outcomeA = latest.setModelPrices({ 'draft-a': price(2) }).catch(() => undefined);
      await Promise.resolve();
    });

    // Shared snapshot Y arrives while save A is in flight, BEFORE save B is enqueued.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    const sharedY = { 'model-a': price(1), 'peer-y': price(9) };
    await act(async () => {
      writeSwrSnapshot(swrScopeKey, ['model-prices'], sharedY);
      await Promise.resolve();
    });

    let outcomeB!: Promise<void>;
    await act(async () => {
      outcomeB = latest.setModelPrices({ 'draft-b': price(3) }).catch(() => undefined);
      await Promise.resolve();
    });

    // Both queued saves fail; after save B settles, consumer must reconcile to sharedY (not stale initialPrices).
    await act(async () => {
      saveA.reject(new Error('save A failed'));
      await outcomeA;
      await Promise.resolve();
    });
    await act(async () => {
      saveB.reject(new Error('save B failed'));
      await outcomeB;
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(sharedY);
  });

  it('publishes a successful migration to a joining route even after the initiating route unmounts', async () => {
    clearSwrCache();
    let legacyStore: Record<string, ModelPrice> = { 'legacy-handoff': price(5) };
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);
    mocks.clearLocalPrices.mockImplementation(() => {
      legacyStore = {};
    });

    const migrationPut = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.saveModelPrices.mockReturnValueOnce(migrationPut.promise);

    let ownerState!: UseUsageDataReturn;
    let joinerState!: UseUsageDataReturn;
    function Owner() {
      const state = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        ownerState = state;
      }, [state]);
      return null;
    }
    function Joiner() {
      const state = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        joinerState = state;
      }, [state]);
      return null;
    }

    // Mount initiating route (e.g. Model Prices on mobile) and start migration PUT.
    await act(async () => {
      renderer = create(<Owner />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(ownerState.modelPricesLoaded).toBe(false);
    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);

    // Unmount initiating route and mount Monitoring route while PUT is still in flight.
    await act(async () => {
      renderer!.update(<Joiner />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
    expect(joinerState.modelPricesLoading).toBe(true);

    // Migration PUT settles after the initiating route unmounted.
    await act(async () => {
      migrationPut.resolve({ prices: { 'legacy-handoff': price(5) } });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(joinerState.modelPrices).toEqual({ 'legacy-handoff': price(5) });
    expect(joinerState.modelPricesLoaded).toBe(true);
    expect(joinerState.modelPricesLoading).toBe(false);
    expect(legacyStore).toEqual({});
  });

  it('does not let an older pre-read nonempty cache entry defeat migration after server prices are cleared', async () => {
    clearSwrCache();
    let legacyStore: Record<string, ModelPrice> = { 'legacy-fresh': price(3) };
    mocks.loadLocalPrices.mockImplementation(() => legacyStore);
    mocks.clearLocalPrices.mockImplementation(() => {
      legacyStore = {};
    });

    // Seed an older nonempty prefetch entry in SWR before the hook mounts or reloads.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    writeSwrSnapshot(swrScopeKey, ['model-prices'], {
      prices: { 'stale-server-model': price(9) },
      revision: 'rev-stale',
      revisionKnown: true,
    });

    await mount();
    expect(latest.modelPrices).toEqual({ 'stale-server-model': price(9) });

    // Server prices are cleared externally; manual reload reads {} while legacy prices remain.
    mocks.getModelPrices.mockResolvedValueOnce({ prices: {} });
    mocks.saveModelPrices.mockResolvedValueOnce({ prices: { 'legacy-fresh': price(3) } });

    await act(async () => {
      await latest.reloadModelPrices({ silent: true });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);
    expect(latest.modelPrices).toEqual({ 'legacy-fresh': price(3) });
    expect(legacyStore).toEqual({});
  });

  it('publishes an unmounted sync to the live scope and blocks a remounted editor from overwriting synced models with a stale full map', async () => {
    clearSwrCache();
    const initialPrices = { 'existing-model': price(1) };
    mocks.getModelPrices.mockResolvedValue({ prices: initialPrices });

    const pendingSync = deferred<ModelPriceSyncResponse>();
    mocks.syncModelPrices.mockReturnValueOnce(pendingSync.promise);

    let ownerState!: UseUsageDataReturn;
    let remountedEditorState!: UseUsageDataReturn;
    let monitoringState!: UseUsageDataReturn;

    function SyncOwner() {
      const state = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        ownerState = state;
      }, [state]);
      return null;
    }
    function RemountedEditor() {
      const state = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        remountedEditorState = state;
      }, [state]);
      return null;
    }
    function MonitoringConsumer() {
      const state = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        monitoringState = state;
      }, [state]);
      return null;
    }

    await act(async () => {
      renderer = create(
        <>
          <SyncOwner />
          <MonitoringConsumer />
        </>
      );
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(ownerState.modelPrices).toEqual(initialPrices);
    expect(monitoringState.modelPrices).toEqual(initialPrices);

    // Start slow sync on SyncOwner, then unmount SyncOwner (narrow/non-retained route leave)
    // and mount a fresh RemountedEditor while sync is still pending.
    let syncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      syncPromise = ownerState.syncModelPrices(['gpt-6.3-astra']);
      await Promise.resolve();
    });
    await act(async () => {
      renderer!.update(
        <>
          <RemountedEditor />
          <MonitoringConsumer />
        </>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    // Remounted editor sees the remote scope sync as pending (locks edit baseline).
    expect(remountedEditorState.modelPricesLoading).toBe(true);

    // Even if a stale delete/edit is queued from the pre-sync snapshot, it must not overwrite synced models.
    let staleSaveErrorMessage = '';
    let staleSavePromise!: Promise<void>;
    await act(async () => {
      staleSavePromise = remountedEditorState.setModelPrices({}).catch((err: unknown) => {
        staleSaveErrorMessage = err instanceof Error ? err.message : String(err);
      });
      await Promise.resolve();
    });
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();

    // Unmounted sync resolves on the server: publishes to SWR, propagates to Monitoring & RemountedEditor,
    // and aborts the stale queued delete so synced models are preserved.
    const syncedPrices = {
      'existing-model': price(1),
      'gpt-6.3-astra': price(8),
    };
    await act(async () => {
      pendingSync.resolve({
        prices: syncedPrices,
        candidates: [],
        matched: { 'gpt-6.3-astra': price(8) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await syncPromise;
      await staleSavePromise;
      await Promise.resolve();
    });

    expect(mocks.saveModelPrices).not.toHaveBeenCalled();
    expect(staleSaveErrorMessage).toBe('model_prices_baseline_stale');
    expect(monitoringState.modelPrices).toEqual(syncedPrices);
    expect(remountedEditorState.modelPrices).toEqual(syncedPrices);
    expect(remountedEditorState.modelPricesLoading).toBe(false);
  });

  it('does not repopulate SWR cache when a global cache reset occurs while migration or sync is in flight', async () => {
    clearSwrCache();
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    const pendingSync = deferred<ModelPriceSyncResponse>();
    mocks.syncModelPrices.mockReturnValueOnce(pendingSync.promise);

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    let syncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      syncPromise = latest.syncModelPrices(['gpt-6.3-astra']);
      await Promise.resolve();
    });

    // Simulate logout clearing the entire SWR cache while sync is still in flight.
    clearSwrCache();
    act(() => {
      renderer?.unmount();
      renderer = undefined;
    });

    await act(async () => {
      pendingSync.resolve({
        prices: { 'gpt-6.3-astra': price(8) },
        candidates: [],
        matched: { 'gpt-6.3-astra': price(8) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await syncPromise;
      await Promise.resolve();
    });

    // SWR cache must stay clean after logout/reset instead of being repopulated by the old session's sync.
    mocks.getModelPrices.mockResolvedValueOnce({ prices: {} });
    await mount();
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(2);
    expect(latest.modelPrices).toEqual({});
  });

  it('requires a current-epoch authoritative reload when a remounted same-connection editor overlaps an old-epoch sync across cache reset', async () => {
    clearSwrCache();
    const preSyncPrices = { 'old-model': price(1) };
    const postSyncPrices = { 'old-model': price(1), 'synced-model': price(8) };

    mocks.getModelPrices.mockResolvedValueOnce({ prices: preSyncPrices });
    const oldSessionSync = deferred<ModelPriceSyncResponse>();
    mocks.syncModelPrices.mockReturnValueOnce(oldSessionSync.promise);

    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(preSyncPrices);

    // 1. Start slow sync in session 1, then logout (clearSwrCache + unmount) BEFORE it resolves.
    let oldSyncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      oldSyncPromise = latest.syncModelPrices(['synced-model']);
      await Promise.resolve();
    });
    clearSwrCache();
    act(() => {
      renderer?.unmount();
      renderer = undefined;
    });

    // 2. Reauthenticate to the same connection and mount Model Prices BEFORE old sync completes.
    //    Its initial GET returns the pre-sync map, while the foreign mutation keeps edits locked.
    mocks.getModelPrices.mockResolvedValueOnce({ prices: preSyncPrices });
    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(preSyncPrices);
    expect(latest.modelPricesLoading).toBe(true);

    // 3. Old sync persists on the server; new session must NOT unlock stale edits and must
    //    trigger an authoritative current-epoch reload.
    const reconcileGet = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(reconcileGet.promise);

    await act(async () => {
      oldSessionSync.resolve({
        prices: postSyncPrices,
        candidates: [],
        matched: { 'synced-model': price(8) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await oldSyncPromise;
      await Promise.resolve();
    });

    // While authoritative reload is pending, edits stay locked and stale replacement is rejected.
    expect(latest.modelPricesLoading).toBe(true);
    expect(latest.modelPricesLoaded).toBe(false);
    await expect(latest.setModelPrices({})).rejects.toThrow('model_prices_baseline_stale');
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();

    // If the authoritative reload fails, edits remain disabled until a subsequent reload succeeds.
    await act(async () => {
      reconcileGet.reject(new Error('network offline'));
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(false);
    await expect(latest.setModelPrices({})).rejects.toThrow('model_prices_baseline_stale');
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();

    // Unmount and remount the editor before recovery: the invalidated pre-sync snapshot
    // must STILL keep edits locked and reject stale replacement even if the retry also fails.
    const remountRetryGet = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(remountRetryGet.promise);
    act(() => {
      renderer?.unmount();
      renderer = undefined;
    });
    await mount();
    expect(latest.modelPricesLoaded).toBe(false);
    expect(latest.modelPricesLoading).toBe(true);
    await expect(latest.setModelPrices({})).rejects.toThrow('model_prices_baseline_stale');

    await act(async () => {
      remountRetryGet.reject(new Error('still offline'));
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(false);
    await expect(latest.setModelPrices({})).rejects.toThrow('model_prices_baseline_stale');
    expect(mocks.saveModelPrices).not.toHaveBeenCalled();

    // Once an authoritative current-epoch read succeeds, the post-sync baseline is published and unlocked.
    mocks.getModelPrices.mockResolvedValueOnce({ prices: postSyncPrices });
    await act(async () => {
      await latest.reloadModelPrices({ silent: true });
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(true);
    expect(latest.modelPricesLoading).toBe(false);
    expect(latest.modelPrices).toEqual(postSyncPrices);
  });

  it('fences an unmounted route-prefetch pre-sync snapshot when an overlapping old-epoch write commits', async () => {
    clearSwrCache();
    const preSyncPrices = { 'old-model': price(1) };
    const postSyncPrices = { 'old-model': price(1), 'synced-model': price(8) };

    mocks.getModelPrices.mockResolvedValueOnce({ prices: preSyncPrices });
    const oldSessionSync = deferred<ModelPriceSyncResponse>();
    mocks.syncModelPrices.mockReturnValueOnce(oldSessionSync.promise);

    await mount();
    await act(async () => {
      await Promise.resolve();
    });

    let oldSyncPromise!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      oldSyncPromise = latest.syncModelPrices(['synced-model']);
      await Promise.resolve();
    });
    clearSwrCache();
    act(() => {
      renderer?.unmount();
      renderer = undefined;
    });

    // No consumers mounted; route prefetch writes the pre-sync map into the fresh session cache.
    const swrScopeKey = buildSwrScopeKey([
      JSON.stringify(['https://gateway-a.test', 'key-a', 'http://manager-a.local']),
    ]);
    await prefetchSwr(swrScopeKey, ['model-prices'], async () => preSyncPrices, { cooldownMs: 0 });

    // Old-epoch sync commits while zero listeners are mounted -> must still invalidate the prefetched cache.
    await act(async () => {
      oldSessionSync.resolve({
        prices: postSyncPrices,
        candidates: [],
        matched: { 'synced-model': price(8) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await oldSyncPromise;
      await Promise.resolve();
    });

    // Mounting an editor afterward must see the prefetched snapshot as invalidated and reload authoritatively.
    const freshGet = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockReturnValueOnce(freshGet.promise);
    await mount();
    expect(latest.modelPricesLoaded).toBe(false);
    expect(latest.modelPricesLoading).toBe(true);
    await expect(latest.setModelPrices({})).rejects.toThrow('model_prices_baseline_stale');

    await act(async () => {
      freshGet.resolve({ prices: postSyncPrices });
      await Promise.resolve();
    });
    expect(latest.modelPricesLoaded).toBe(true);
    expect(latest.modelPricesLoading).toBe(false);
    expect(latest.modelPrices).toEqual(postSyncPrices);
  });

  it('does not trigger an automatic retry loop between retained consumers when legacy migration PUT fails', async () => {
    clearSwrCache();
    const legacyPrices = { 'legacy-failing': price(4) };
    mocks.loadLocalPrices.mockReturnValue(legacyPrices);

    const firstPut = deferred<{ prices: Record<string, ModelPrice> }>();
    const unexpectedSecondPut = deferred<{ prices: Record<string, ModelPrice> }>();
    mocks.getModelPrices.mockResolvedValue({ prices: {} });
    mocks.saveModelPrices
      .mockReturnValueOnce(firstPut.promise)
      .mockReturnValueOnce(unexpectedSecondPut.promise);

    let monitoringState!: UseUsageDataReturn;
    let pricesPageState!: UseUsageDataReturn;
    function DualRetainedHarness() {
      const monitoring = useUsageData({ loadUsageEvents: false });
      const pricesPage = useUsageData({ loadUsageEvents: false });
      useEffect(() => {
        monitoringState = monitoring;
        pricesPageState = pricesPage;
      }, [monitoring, pricesPage]);
      return null;
    }

    await act(async () => {
      renderer = create(<DualRetainedHarness />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);

    // Reject the migration PUT and flush multiple microtask turns: peer must NOT auto-reload/retry.
    await act(async () => {
      firstPut.reject(new Error('backend unavailable'));
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.saveModelPrices).toHaveBeenCalledTimes(1);
    expect(monitoringState.modelPricesLoading).toBe(false);
    expect(pricesPageState.modelPricesLoading).toBe(false);
    unexpectedSecondPut.resolve({ prices: {} });
  });

  it('does not unload an unrelated active connection editor when a late old-connection sync commits', async () => {
    clearSwrCache();
    const connAPrices = { 'conn-a-model': price(1) };
    const connBPrices = { 'conn-b-model': price(5) };

    mocks.getModelPrices.mockResolvedValueOnce({ prices: connAPrices });
    const slowSyncA = deferred<ModelPriceSyncResponse>();
    mocks.syncModelPrices.mockReturnValueOnce(slowSyncA.promise);

    await mount();
    await act(async () => {
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(connAPrices);

    // Start slow sync on connection A, then log out / clear cache and switch to unrelated connection B.
    let syncPromiseA!: Promise<ModelPriceSyncResponse | null>;
    await act(async () => {
      syncPromiseA = latest.syncModelPrices(['conn-a-new']);
      await Promise.resolve();
    });

    clearSwrCache();
    mocks.auth = { apiBase: 'https://gateway-b.test', managementKey: 'key-b' };
    mocks.availability = {
      ...mocks.availability,
      checking: false,
      managerServiceAvailable: true,
      managerServiceBase: 'http://manager-b.local',
      modelPricesAvailable: true,
    };
    mocks.getModelPrices.mockResolvedValueOnce({ prices: connBPrices });

    await act(async () => {
      renderer!.update(<Harness />);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(latest.modelPrices).toEqual(connBPrices);
    expect(latest.modelPricesLoaded).toBe(true);

    // Late connection A sync resolves: must NOT invalidate or unload unrelated connection B.
    await act(async () => {
      slowSyncA.resolve({
        prices: { 'conn-a-model': price(1), 'conn-a-new': price(8) },
        candidates: [],
        matched: { 'conn-a-new': price(8) },
        unmatched: [],
        imported: 1,
        skipped: 0,
      });
      await syncPromiseA;
      await Promise.resolve();
    });

    expect(latest.modelPrices).toEqual(connBPrices);
    expect(latest.modelPricesLoaded).toBe(true);
    expect(latest.modelPricesLoading).toBe(false);
  });
});
