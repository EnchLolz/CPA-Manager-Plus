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
  if (!plugin.installed) return false;
  if ((plugin.installSourceStatus ?? '').trim().toLowerCase() === 'different') return false;
  const version = requestedVersion.trim();
  if (version) return pluginVersionMatches(plugin.installedVersion, version);
  return !plugin.updateAvailable;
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
  error !== null &&
  typeof error === 'object' &&
  'name' in error &&
  error.name === 'AbortError';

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
