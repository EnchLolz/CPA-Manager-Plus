import { pluginsApi, pluginStoreApi, type ApiClientRequestScope } from '@/services/api';
import type {
  PluginListEntry,
  PluginListResponse,
  PluginStoreEntry,
  PluginStoreResponse,
} from '@/types';

const PLUGIN_STATE_TIMEOUT_MS = 15_000;
const PLUGIN_STATE_INTERVAL_MS = 500;

const normalizePluginVersion = (version: string) => version.trim().replace(/^v/i, '');

export const pluginVersionMatches = (left: string, right: string) =>
  normalizePluginVersion(left) === normalizePluginVersion(right);

export const isPluginStoreInstallSettled = (
  plugin: PluginStoreEntry,
  requestedVersion = ''
): boolean => {
  if (
    plugin.unavailable?.some((key) => key !== 'path') ||
    !plugin.installed ||
    !plugin.configured ||
    !plugin.registered ||
    !plugin.enabled ||
    !plugin.effectiveEnabled ||
    !plugin.installedVersion
  )
    return false;
  if (
    !plugin.sourceId ||
    plugin.installSourceStatus !== 'matched' ||
    (plugin.installedSourceId && plugin.installedSourceId !== plugin.sourceId)
  )
    return false;
  const version = requestedVersion.trim();
  return (
    Boolean(normalizePluginVersion(version)) &&
    pluginVersionMatches(plugin.installedVersion, version)
  );
};

export interface PluginPollingOptions {
  signal?: AbortSignal;
  requestScope?: ApiClientRequestScope;
}

const createAbortError = (reason?: unknown): Error => {
  if (reason instanceof Error && reason.name === 'AbortError') {
    return reason;
  }
  if (typeof DOMException !== 'undefined') {
    return new DOMException('The operation was aborted.', 'AbortError');
  }
  const error = new Error('The operation was aborted.');
  error.name = 'AbortError';
  return error;
};

export const isPluginPollingAbortError = (error: unknown): boolean =>
  error !== null && typeof error === 'object' && 'name' in error && error.name === 'AbortError';

const throwIfAborted = (signal?: AbortSignal): void => {
  if (signal?.aborted) {
    throw createAbortError(signal.reason);
  }
};

const wait = (ms: number, signal?: AbortSignal): Promise<void> => {
  if (signal?.aborted) {
    return Promise.reject(createAbortError(signal.reason));
  }
  return new Promise<void>((resolve, reject) => {
    const onAbort = () => {
      globalThis.clearTimeout(timer);
      reject(createAbortError(signal?.reason));
    };
    const timer = globalThis.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
};

export interface PluginStateWaitResult {
  response: PluginListResponse;
  plugin: PluginListEntry | null;
  timedOut: boolean;
}

export interface PluginStoreStateWaitResult {
  response: PluginStoreResponse;
  plugin: PluginStoreEntry | null;
  timedOut: boolean;
}

export async function waitForPluginState(
  id: string,
  predicate: (plugin: PluginListEntry, response: PluginListResponse) => boolean,
  timeoutMs = PLUGIN_STATE_TIMEOUT_MS,
  intervalMs = PLUGIN_STATE_INTERVAL_MS,
  options?: PluginPollingOptions
): Promise<PluginStateWaitResult> {
  const signal = options?.signal;
  const requestScope = options?.requestScope;
  throwIfAborted(signal);
  const deadline = Date.now() + timeoutMs;
  let latest = await pluginsApi.list(requestScope);
  throwIfAborted(signal);

  for (;;) {
    const plugin = latest.plugins.find((item) => item.id === id) ?? null;
    if (plugin && predicate(plugin, latest)) {
      return { response: latest, plugin, timedOut: false };
    }
    if (Date.now() >= deadline) {
      return { response: latest, plugin, timedOut: true };
    }
    await wait(Math.min(intervalMs, Math.max(0, deadline - Date.now())), signal);
    throwIfAborted(signal);
    latest = await pluginsApi.list(requestScope);
    throwIfAborted(signal);
  }
}

export async function waitForPluginStoreState(
  id: string,
  sourceId: string,
  predicate: (plugin: PluginStoreEntry, response: PluginStoreResponse) => boolean,
  timeoutMs = PLUGIN_STATE_TIMEOUT_MS,
  intervalMs = PLUGIN_STATE_INTERVAL_MS,
  options?: PluginPollingOptions
): Promise<PluginStoreStateWaitResult> {
  const signal = options?.signal;
  const requestScope = options?.requestScope;
  throwIfAborted(signal);
  const deadline = Date.now() + timeoutMs;
  let latest = await pluginStoreApi.list(requestScope);
  throwIfAborted(signal);

  for (;;) {
    const plugin =
      latest.plugins.find((item) => item.id === id && (!sourceId || item.sourceId === sourceId)) ??
      null;
    if (plugin && predicate(plugin, latest)) {
      return { response: latest, plugin, timedOut: false };
    }
    if (Date.now() >= deadline) {
      return { response: latest, plugin, timedOut: true };
    }
    await wait(Math.min(intervalMs, Math.max(0, deadline - Date.now())), signal);
    throwIfAborted(signal);
    latest = await pluginStoreApi.list(requestScope);
    throwIfAborted(signal);
  }
}

// Read both views under the captured request scope. A slow request cannot
// extend the deadline, and a late response never publishes on its own.
export interface OperationRead {
  list?: PluginListResponse;
  store?: PluginStoreResponse;
}

export async function pollPluginOperation(
  requestScope: ApiClientRequestScope,
  signal: AbortSignal,
  settled: (read: OperationRead) => boolean,
  current: () => boolean
): Promise<OperationRead> {
  const deadline = Date.now() + PLUGIN_STATE_TIMEOUT_MS;
  let latest: OperationRead = {};
  const timer = new AbortController();
  const timeout = wait(PLUGIN_STATE_TIMEOUT_MS, timer.signal).then(
    () => null,
    () => null
  );
  const cancel = () => timer.abort();
  signal.addEventListener('abort', cancel, { once: true });
  try {
    while (current() && Date.now() < deadline) {
      throwIfAborted(signal);
      let raceSettled = false;
      const onFailure = (error: unknown): undefined => {
        if (
          !raceSettled &&
          current() &&
          error &&
          typeof error === 'object' &&
          'status' in error &&
          (error.status === 401 || error.status === 403)
        )
          throw error;
        return undefined;
      };
      const reads = Promise.all([
        Promise.resolve(pluginsApi.list(requestScope)).catch(onFailure),
        Promise.resolve(pluginStoreApi.list(requestScope)).catch(onFailure),
      ]);
      // Suppress unhandled rejections if the race already settled via timeout or abort
      // before an in-flight read rejects with 401/403.
      void reads.catch(() => undefined);
      let pair: [PluginListResponse | undefined, PluginStoreResponse | undefined] | null;
      try {
        pair = await Promise.race([reads, timeout]);
      } finally {
        raceSettled = true;
      }
      throwIfAborted(signal);
      if (!pair || !current()) break;
      latest = { list: pair[0], store: pair[1] };
      if (settled(latest) || !latest.list || !latest.store) break;
      await wait(Math.min(PLUGIN_STATE_INTERVAL_MS, Math.max(0, deadline - Date.now())), signal);
    }
    return latest;
  } finally {
    timer.abort();
    signal.removeEventListener('abort', cancel);
  }
}
