import { afterEach, describe, expect, it, vi } from 'vitest';
import { pluginsApi, pluginStoreApi } from '@/services/api';
import type { PluginListEntry, PluginStoreEntry } from '@/types';
import {
  isPluginPollingAbortError,
  isPluginStoreInstallSettled,
  pollPluginOperation,
  waitForPluginState,
  waitForPluginStoreState,
} from './pluginPolling';

const createStoreEntry = (patch: Partial<PluginStoreEntry> = {}): PluginStoreEntry => ({
  storeId: 'official/demo-plugin',
  sourceId: 'official',
  sourceName: 'official',
  sourceUrl: 'https://example.test/registry.json',
  id: 'demo-plugin',
  name: 'Demo Plugin',
  description: '',
  author: '',
  version: '1.0.0',
  repository: 'router-for-me/demo-plugin',
  installType: 'github-release',
  authRequired: false,
  authConfigured: false,
  platforms: [],
  logo: '',
  homepage: '',
  license: '',
  tags: [],
  installed: true,
  installSourceStatus: 'matched',
  installedVersion: '1.0.0',
  path: 'plugins/demo-plugin-v1.0.0.so',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  updateAvailable: false,
  ...patch,
});

describe('plugin store install polling helpers', () => {
  it('requires a target version from the snapshot or receipt, even when no update is advertised', () => {
    expect(isPluginStoreInstallSettled(createStoreEntry())).toBe(false);
    expect(isPluginStoreInstallSettled(createStoreEntry({ updateAvailable: true }))).toBe(false);
  });

  it('settles explicit version installs even when CPA still reports an update', () => {
    expect(
      isPluginStoreInstallSettled(
        createStoreEntry({
          installedVersion: '0.3.0',
          version: '0.4.0',
          updateAvailable: true,
        }),
        'v0.3.0'
      )
    ).toBe(true);
  });

  it.each(['installedVersion', 'sourceUrl', 'installSourceStatus', 'installedSourceId'])(
    'does not settle a display value with invalid %s evidence',
    (field) => {
      expect(isPluginStoreInstallSettled(createStoreEntry({ unavailable: [field] }), '1.0.0')).toBe(
        false
      );
    }
  );

  it('keeps waiting when the requested version is not installed yet', () => {
    expect(
      isPluginStoreInstallSettled(
        createStoreEntry({
          installedVersion: '0.2.0',
          version: '0.4.0',
          updateAvailable: true,
        }),
        '0.3.0'
      )
    ).toBe(false);
  });

  it('never settles a store entry whose installSourceStatus is different', () => {
    expect(
      isPluginStoreInstallSettled(
        createStoreEntry({
          installed: true,
          installedVersion: '0.3.0',
          installSourceStatus: 'different',
          updateAvailable: false,
        }),
        'v0.3.0'
      )
    ).toBe(false);
  });
});

const createPluginEntry = (patch: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'demo-plugin',
  path: 'plugins/demo-plugin.so',
  configured: true,
  registered: false,
  enabled: true,
  effectiveEnabled: false,
  supportsOAuth: false,
  logo: '',
  configFields: [],
  menus: [],
  metadata: null,
  ...patch,
});

describe('waitForPluginState and waitForPluginStoreState cancellation and scope', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it('passes captured requestScope across polling iterations and cancels immediately when aborted', async () => {
    vi.useFakeTimers();
    const scope = { apiBase: 'https://cpa-a.example.test', managementKey: 'key-a' };

    const listSpy = vi
      .spyOn(pluginsApi, 'list')
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [createPluginEntry({ registered: false })],
      })
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        plugins: [createPluginEntry({ registered: true, effectiveEnabled: true })],
      });

    const promise = waitForPluginState(
      'demo-plugin',
      (plugin) => plugin.registered,
      5000,
      200,
      { requestScope: scope }
    );
    await vi.advanceTimersByTimeAsync(200);
    const result = await promise;

    expect(result.timedOut).toBe(false);
    expect(result.plugin?.registered).toBe(true);
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(listSpy).toHaveBeenNthCalledWith(1, scope);
    expect(listSpy).toHaveBeenNthCalledWith(2, scope);

    // Aborting during sleep rejects immediately without issuing another poll.
    listSpy.mockReset().mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      plugins: [createPluginEntry({ registered: false })],
    });
    const controller = new AbortController();
    const abortingPromise = waitForPluginState(
      'demo-plugin',
      (plugin) => plugin.registered,
      10_000,
      1000,
      { signal: controller.signal, requestScope: scope }
    );
    await vi.waitFor(() => {
      expect(listSpy).toHaveBeenCalledTimes(1);
    });
    controller.abort();
    await expect(abortingPromise).rejects.toSatisfy(isPluginPollingAbortError);
    await vi.advanceTimersByTimeAsync(5000);
    expect(listSpy).toHaveBeenCalledTimes(1);
  });

  it('passes captured requestScope across store polling iterations and aborts immediately on pre-aborted or in-flight signal', async () => {
    vi.useFakeTimers();
    const scope = { apiBase: 'https://cpa-b.example.test', managementKey: 'key-b' };
    const storeListSpy = vi
      .spyOn(pluginStoreApi, 'list')
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        sources: [],
        sourceErrors: [],
        plugins: [createStoreEntry({ installed: false })],
      })
      .mockResolvedValueOnce({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        sources: [],
        sourceErrors: [],
        plugins: [createStoreEntry({ installed: true, updateAvailable: false })],
      });

    const pollPromise = waitForPluginStoreState(
      'demo-plugin',
      'official',
      (plugin) => isPluginStoreInstallSettled(plugin, '1.0.0'),
      5000,
      200,
      { requestScope: scope }
    );
    await vi.advanceTimersByTimeAsync(200);
    const settled = await pollPromise;
    expect(settled.timedOut).toBe(false);
    expect(storeListSpy).toHaveBeenCalledTimes(2);
    expect(storeListSpy).toHaveBeenNthCalledWith(1, scope);
    expect(storeListSpy).toHaveBeenNthCalledWith(2, scope);

    // Pre-aborted signal makes zero requests.
    storeListSpy.mockReset();
    const preAborted = new AbortController();
    preAborted.abort();
    await expect(
      waitForPluginStoreState(
        'demo-plugin',
        'official',
        (plugin) => isPluginStoreInstallSettled(plugin, '1.0.0'),
        5000,
        200,
        { signal: preAborted.signal, requestScope: scope }
      )
    ).rejects.toSatisfy(isPluginPollingAbortError);
    expect(storeListSpy).not.toHaveBeenCalled();

    // Aborting during sleep stops immediately without a second request.
    storeListSpy.mockResolvedValue({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [],
      sourceErrors: [],
      plugins: [createStoreEntry({ installed: false })],
    });
    const midSleepController = new AbortController();
    const midSleepPromise = waitForPluginStoreState(
      'demo-plugin',
      'official',
      (plugin) => isPluginStoreInstallSettled(plugin, '1.0.0'),
      10_000,
      1000,
      { signal: midSleepController.signal, requestScope: scope }
    );
    await vi.waitFor(() => {
      expect(storeListSpy).toHaveBeenCalledTimes(1);
    });
    midSleepController.abort();
    await expect(midSleepPromise).rejects.toSatisfy(isPluginPollingAbortError);
    await vi.advanceTimersByTimeAsync(5000);
    expect(storeListSpy).toHaveBeenCalledTimes(1);

    // Aborting while a request is in flight throws AbortError upon resolution without looping.
    let resolveInFlight!: (value: {
      pluginsEnabled: boolean;
      pluginsDir: string;
      sources: [];
      sourceErrors: [];
      plugins: PluginStoreEntry[];
    }) => void;
    storeListSpy.mockReset().mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveInFlight = resolve;
        })
    );
    const inFlightController = new AbortController();
    const inFlightPromise = waitForPluginStoreState(
      'demo-plugin',
      'official',
      (plugin) => isPluginStoreInstallSettled(plugin, '1.0.0'),
      10_000,
      1000,
      { signal: inFlightController.signal, requestScope: scope }
    );
    inFlightController.abort();
    resolveInFlight({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [],
      sourceErrors: [],
      plugins: [createStoreEntry({ installed: true, updateAvailable: false })],
    });
    await expect(inFlightPromise).rejects.toSatisfy(isPluginPollingAbortError);
    expect(storeListSpy).toHaveBeenCalledTimes(1);
  });

  it('does not leak an unhandled rejection when a lagged read rejects with 403 after pollPluginOperation times out', async () => {
    vi.useFakeTimers();
    const rawProcess: unknown = Reflect.get(globalThis, 'process');
    const hasProcessEvents = (
      value: unknown
    ): value is {
      on: (event: string, listener: (reason: unknown) => void) => void;
      off: (event: string, listener: (reason: unknown) => void) => void;
    } =>
      typeof value === 'object' &&
      value !== null &&
      typeof Reflect.get(value, 'on') === 'function' &&
      typeof Reflect.get(value, 'off') === 'function';
    expect(hasProcessEvents(rawProcess)).toBe(true);
    const nodeProcess = hasProcessEvents(rawProcess) ? rawProcess : undefined;
    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason);
    };
    nodeProcess?.on('unhandledRejection', onUnhandled);
    try {
      let rejectList!: (error: unknown) => void;
      vi.spyOn(pluginsApi, 'list').mockImplementationOnce(
        () =>
          new Promise((_, reject) => {
            rejectList = reject;
          })
      );
      vi.spyOn(pluginStoreApi, 'list').mockResolvedValue({
        pluginsEnabled: true,
        pluginsDir: 'plugins',
        sources: [],
        sourceErrors: [],
        plugins: [],
      });

      const controller = new AbortController();
      const pollPromise = pollPluginOperation(
        { apiBase: 'https://cpa-a.test', managementKey: 'key-a' },
        controller.signal,
        () => false,
        () => true
      );

      await vi.advanceTimersByTimeAsync(16_000);
      await expect(pollPromise).resolves.toEqual({});

      rejectList(Object.assign(new Error('forbidden'), { status: 403 }));
      await Promise.resolve();
      await Promise.resolve();
      expect(unhandled).toHaveLength(0);
    } finally {
      nodeProcess?.off('unhandledRejection', onUnhandled);
    }
  });
});
