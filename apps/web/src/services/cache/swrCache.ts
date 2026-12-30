/**
 * Module-level SWR cache with scope isolation, request deduplication,
 * staleness invalidation, opportunistic pruning, and activity tracking.
 *
 * Zero external dependencies so it bundles cleanly in both Full Web and Panel Lite.
 */

export const DEFAULT_SWR_STALE_TIME_MS = 30_000;
export const DEFAULT_SWR_GC_TIME_MS = 10 * 60_000;

const DEFAULT_PREFETCH_COOLDOWN_MS = 2_500;
const MAX_CACHE_ENTRIES = 120;
const MAX_COOLDOWN_ENTRIES = 200;
const SCOPE_KEY_SEPARATOR = '\u001f';

export type SwrEntryStatus = 'idle' | 'pending' | 'success' | 'error';

export interface SwrSnapshot<T> {
  data: T;
  updatedAt: number;
  isStale: boolean;
}

export interface SwrEntrySnapshot<T> {
  data: T | undefined;
  error: Error | null;
  hasData: boolean;
  status: SwrEntryStatus;
  updatedAt: number | null;
  invalidatedAt: number;
  invalidationVersion: number;
  isFetching: boolean;
  isStale: boolean;
}

export interface FetchSwrOptions {
  staleTimeMs?: number;
  forceRefresh?: boolean;
  silent?: boolean;
}

export interface PrefetchSwrOptions {
  staleTimeMs?: number;
  cooldownMs?: number;
}

export interface SwrWriteToken {
  readonly scopeKey: string;
  readonly queryKeySerialized: string;
  readonly keyPrefix: string;
  readonly globalClearEpoch: number;
  readonly scopeEpoch: number;
  readonly invalidationSeq: number;
}

interface SwrInvalidationRule {
  prefix: string | undefined;
  scopeKey: string | undefined;
  seq: number;
}
interface SwrCacheEntry<T = unknown> {
  scopeKey: string;
  queryKeySerialized: string;
  keyPrefix: string;
  data: T | undefined;
  error: Error | null;
  hasData: boolean;
  status: SwrEntryStatus;
  updatedAt: number;
  invalidatedAt: number;
  invalidationVersion: number;
  lastWriteSeq: number;
  inFlightPromise: Promise<T> | null;
  inFlightSilent: boolean;
  inFlightInvalidationVersion: number;
  activeRequestId: number;
  epoch: number;
  lastTouchedAt: number;
  snapshot: SwrEntrySnapshot<T>;
}

interface PrefetchCooldownRecord {
  scopeKey: string;
  at: number;
}

const EMPTY_ENTRY_SNAPSHOT: SwrEntrySnapshot<unknown> = Object.freeze({
  data: undefined,
  error: null,
  hasData: false,
  status: 'idle',
  updatedAt: null,
  invalidatedAt: -1,
  invalidationVersion: 0,
  isFetching: false,
  isStale: true,
});

const entries = new Map<string, SwrCacheEntry>();
const entryListeners = new Map<string, Set<() => void>>();
const activityListeners = new Set<() => void>();
const activeFetches = new Map<number, string>();
const prefetchCooldowns = new Map<string, PrefetchCooldownRecord>();
const scopeEpochs = new Map<string, number>();
const invalidationRules = new Map<string, SwrInvalidationRule>();

let resetEpoch = 0;
let globalClearEpoch = 0;
let requestSeq = 0;
let invalidationSeq = 0;
function toError(raw: unknown): Error {
  if (raw instanceof Error) {
    return raw;
  }
  if (typeof raw === 'string') {
    return new Error(raw);
  }
  return new Error('Request failed');
}

function getScopeEpoch(scopeKey: string): number {
  return scopeEpochs.get(scopeKey) ?? 0;
}

function buildMapKey(scopeKey: string, queryKeySerialized: string): string {
  return `${scopeKey.length}:${scopeKey}:${queryKeySerialized}`;
}

function resolveKeyPrefix(queryKey: string | readonly unknown[]): string {
  if (typeof queryKey === 'string') {
    return queryKey;
  }
  if (Array.isArray(queryKey) && queryKey.length > 0) {
    const first = queryKey[0];
    return first === null || first === undefined ? '' : String(first);
  }
  return '';
}

function matchesKeyPrefix(keyPrefix: string, prefix: string): boolean {
  return (
    keyPrefix === prefix ||
    keyPrefix.startsWith(`${prefix}:`) ||
    keyPrefix.startsWith(`${prefix}/`)
  );
}

function canonicalizeValue(value: unknown, seen: WeakSet<object>): unknown {
  if (value === null || value === undefined) {
    return value;
  }

  const valueType = typeof value;
  if (valueType === 'bigint') {
    return value.toString();
  }
  if (valueType !== 'object') {
    return value;
  }

  if (value instanceof Date) {
    return Number.isNaN(value.getTime()) ? 'Invalid Date' : value.toISOString();
  }
  if (value instanceof RegExp) {
    return value.toString();
  }

  const obj = value as object;
  if (seen.has(obj)) {
    return '[Circular]';
  }
  seen.add(obj);

  try {
    if (Array.isArray(obj)) {
      return obj.map((item) => {
        if (item === undefined || typeof item === 'function' || typeof item === 'symbol') {
          return null;
        }
        return canonicalizeValue(item, seen);
      });
    }

    const record = obj as Record<string, unknown>;
    const sortedKeys = Object.keys(record).sort();
    const normalized: Record<string, unknown> = {};
    for (const key of sortedKeys) {
      const prop = record[key];
      if (prop === undefined || typeof prop === 'function' || typeof prop === 'symbol') {
        continue;
      }
      normalized[key] = canonicalizeValue(prop, seen);
    }
    return normalized;
  } finally {
    seen.delete(obj);
  }
}

export function buildSwrScopeKey(
  parts: ReadonlyArray<string | number | boolean | null | undefined>
): string {
  return parts.map((part) => (part === null || part === undefined ? '' : String(part).trim())).join(
    SCOPE_KEY_SEPARATOR
  );
}

export function serializeSwrQueryKey(queryKey: string | readonly unknown[]): string {
  const normalized = canonicalizeValue(queryKey, new WeakSet<object>());
  return JSON.stringify(normalized);
}

function isEntryStale(entry: SwrCacheEntry, staleTimeMs: number): boolean {
  if (!entry.hasData) {
    return true;
  }
  if (entry.invalidatedAt >= entry.updatedAt) {
    return true;
  }
  if (staleTimeMs <= 0) {
    return true;
  }
  return Date.now() - entry.updatedAt >= staleTimeMs;
}

function buildSnapshot<T>(entry: SwrCacheEntry<T>): SwrEntrySnapshot<T> {
  return Object.freeze({
    data: entry.data,
    error: entry.error,
    hasData: entry.hasData,
    status: entry.status,
    updatedAt: entry.hasData ? entry.updatedAt : null,
    invalidatedAt: entry.invalidatedAt,
    invalidationVersion: entry.invalidationVersion,
    isFetching: entry.inFlightPromise !== null,
    isStale: isEntryStale(entry, DEFAULT_SWR_STALE_TIME_MS),
  });
}

function refreshEntrySnapshot(entry: SwrCacheEntry): void {
  const nextIsFetching = entry.inFlightPromise !== null;
  const nextIsStale = isEntryStale(entry, DEFAULT_SWR_STALE_TIME_MS);
  const nextUpdatedAt = entry.hasData ? entry.updatedAt : null;
  const current = entry.snapshot;

  if (
    Object.is(current.data, entry.data) &&
    current.error === entry.error &&
    current.hasData === entry.hasData &&
    current.status === entry.status &&
    current.updatedAt === nextUpdatedAt &&
    current.invalidatedAt === entry.invalidatedAt &&
    current.invalidationVersion === entry.invalidationVersion &&
    current.isFetching === nextIsFetching &&
    current.isStale === nextIsStale
  ) {
    return;
  }

  entry.snapshot = buildSnapshot(entry);
}

function getOrCreateEntry<T>(
  mapKey: string,
  scopeKey: string,
  queryKeySerialized: string,
  keyPrefix: string
): SwrCacheEntry<T> {
  const existing = entries.get(mapKey);
  if (existing) {
    return existing as SwrCacheEntry<T>;
  }

  const entry: SwrCacheEntry<T> = {
    scopeKey,
    queryKeySerialized,
    keyPrefix,
    data: undefined,
    error: null,
    hasData: false,
    status: 'idle',
    updatedAt: 0,
    invalidatedAt: -1,
    invalidationVersion: 0,
    lastWriteSeq: 0,
    inFlightPromise: null,
    inFlightSilent: false,
    inFlightInvalidationVersion: 0,
    activeRequestId: 0,
    epoch: resetEpoch,
    lastTouchedAt: Date.now(),
    snapshot: EMPTY_ENTRY_SNAPSHOT as SwrEntrySnapshot<T>,
  };
  entries.set(mapKey, entry as SwrCacheEntry);
  return entry;
}

function notifyEntry(mapKey: string): void {
  const listeners = entryListeners.get(mapKey);
  if (!listeners || listeners.size === 0) {
    return;
  }
  for (const listener of Array.from(listeners)) {
    listener();
  }
}

function notifyActivity(): void {
  if (activityListeners.size === 0) {
    return;
  }
  for (const listener of Array.from(activityListeners)) {
    listener();
  }
}

export function readSwrSnapshot<T>(
  scopeKey: string,
  queryKey: string | readonly unknown[],
  staleTimeMs: number = DEFAULT_SWR_STALE_TIME_MS
): SwrSnapshot<T> | null {
  const mapKey = buildMapKey(scopeKey, serializeSwrQueryKey(queryKey));
  const entry = entries.get(mapKey);
  if (!entry || !entry.hasData) {
    return null;
  }

  return {
    data: entry.data as T,
    updatedAt: entry.updatedAt,
    isStale: isEntryStale(entry, staleTimeMs),
  };
}
export function captureSwrWriteToken(
  scopeKey: string,
  queryKey: string | readonly unknown[]
): SwrWriteToken {
  return {
    scopeKey,
    queryKeySerialized: serializeSwrQueryKey(queryKey),
    keyPrefix: resolveKeyPrefix(queryKey),
    globalClearEpoch,
    scopeEpoch: getScopeEpoch(scopeKey),
    invalidationSeq,
  };
}

export function isSwrScopeActive(token: SwrWriteToken): boolean {
  return (
    token.globalClearEpoch === globalClearEpoch &&
    token.scopeEpoch === getScopeEpoch(token.scopeKey)
  );
}

export function isSwrWriteTokenValid(token: SwrWriteToken): boolean {
  if (!isSwrScopeActive(token)) {
    return false;
  }
  const mapKey = buildMapKey(token.scopeKey, token.queryKeySerialized);
  const existing = entries.get(mapKey);
  if (
    existing &&
    (existing.invalidationVersion > token.invalidationSeq ||
      existing.lastWriteSeq > token.invalidationSeq)
  ) {
    return false;
  }
  for (const rule of invalidationRules.values()) {
    if (rule.seq <= token.invalidationSeq) {
      continue;
    }
    if (rule.scopeKey !== undefined && rule.scopeKey !== token.scopeKey) {
      continue;
    }
    if (rule.prefix !== undefined && !matchesKeyPrefix(token.keyPrefix, rule.prefix)) {
      continue;
    }
    return false;
  }
  return true;
}

export function writeSwrSnapshot<T>(
  scopeKey: string,
  queryKey: string | readonly unknown[],
  data: T,
  token?: SwrWriteToken
): boolean {
  if (token && !isSwrWriteTokenValid(token)) {
    return false;
  }
  const queryKeySerialized = serializeSwrQueryKey(queryKey);
  const keyPrefix = resolveKeyPrefix(queryKey);
  const mapKey = buildMapKey(scopeKey, queryKeySerialized);
  const entry = getOrCreateEntry<T>(mapKey, scopeKey, queryKeySerialized, keyPrefix);
  const now = Date.now();
  let activityChanged = false;

  if (entry.activeRequestId !== 0) {
    activityChanged = activeFetches.delete(entry.activeRequestId);
    entry.activeRequestId = ++requestSeq;
    entry.inFlightPromise = null;
    entry.inFlightSilent = false;
  }

  entry.data = data;
  entry.error = null;
  entry.hasData = true;
  entry.status = 'success';
  entry.updatedAt = now;
  entry.invalidatedAt = -1;
  entry.lastWriteSeq = ++invalidationSeq;
  entry.epoch = resetEpoch;
  entry.lastTouchedAt = now;

  refreshEntrySnapshot(entry as SwrCacheEntry);
  if (entries.size > MAX_CACHE_ENTRIES) {
    pruneSwrCache();
  }

  if (activityChanged) {
    notifyActivity();
  }
  notifyEntry(mapKey);
  return true;
}

export function fetchSwr<T>(
  scopeKey: string,
  queryKey: string | readonly unknown[],
  fetcher: () => Promise<T>,
  options?: FetchSwrOptions
): Promise<T> {
  const staleTimeMs = options?.staleTimeMs ?? DEFAULT_SWR_STALE_TIME_MS;
  const forceRefresh = options?.forceRefresh ?? false;
  const silent = options?.silent ?? false;
  const queryKeySerialized = serializeSwrQueryKey(queryKey);
  const keyPrefix = resolveKeyPrefix(queryKey);
  const mapKey = buildMapKey(scopeKey, queryKeySerialized);
  const existing = entries.get(mapKey);

  if (!forceRefresh && existing) {
    if (
      existing.inFlightPromise &&
      existing.inFlightInvalidationVersion === existing.invalidationVersion
    ) {
      if (!silent && existing.inFlightSilent) {
        existing.inFlightSilent = false;
        if (!activeFetches.has(existing.activeRequestId)) {
          activeFetches.set(existing.activeRequestId, mapKey);
          notifyActivity();
        }
      }
      return existing.inFlightPromise as Promise<T>;
    }

    if (!existing.inFlightPromise && !isEntryStale(existing, staleTimeMs)) {
      return Promise.resolve(existing.data as T);
    }
  }

  const entry = getOrCreateEntry<T>(mapKey, scopeKey, queryKeySerialized, keyPrefix);
  const prevActiveCount = activeFetches.size;

  if (entry.activeRequestId !== 0) {
    activeFetches.delete(entry.activeRequestId);
  }

  const requestId = ++requestSeq;
  const startGlobalClearEpoch = globalClearEpoch;
  const startScopeEpoch = getScopeEpoch(scopeKey);
  const startEntryEpoch = entry.epoch;
  const startInvalidationVersion = entry.invalidationVersion;

  entry.activeRequestId = requestId;
  entry.inFlightSilent = silent;
  entry.inFlightInvalidationVersion = startInvalidationVersion;
  entry.lastTouchedAt = Date.now();
  if (!entry.hasData) {
    entry.status = 'pending';
  }

  if (!silent) {
    activeFetches.set(requestId, mapKey);
  }

  const isCurrent = (): boolean =>
    globalClearEpoch === startGlobalClearEpoch &&
    getScopeEpoch(scopeKey) === startScopeEpoch &&
    entries.get(mapKey) === (entry as SwrCacheEntry) &&
    entry.epoch === startEntryEpoch &&
    entry.activeRequestId === requestId &&
    entry.invalidationVersion === startInvalidationVersion;

  const releaseActiveFetch = (): void => {
    if (activeFetches.delete(requestId)) {
      notifyActivity();
    }
  };

  let rawPromise: Promise<T>;
  try {
    rawPromise = Promise.resolve(fetcher());
  } catch (syncError) {
    rawPromise = Promise.reject(syncError);
  }

  const wrappedPromise = rawPromise.then(
    (data) => {
      releaseActiveFetch();
      if (isCurrent()) {
        const now = Date.now();
        entry.data = data;
        entry.error = null;
        entry.hasData = true;
        entry.status = 'success';
        entry.updatedAt = now;
        entry.invalidatedAt = -1;
        entry.inFlightPromise = null;
        entry.inFlightSilent = false;
        entry.epoch = resetEpoch;
        entry.lastTouchedAt = now;
        refreshEntrySnapshot(entry as SwrCacheEntry);
        if (entries.size > MAX_CACHE_ENTRIES) {
          pruneSwrCache();
        }
        notifyEntry(mapKey);
      }
      return data;
    },
    (rawError) => {
      const error = toError(rawError);
      releaseActiveFetch();
      if (isCurrent()) {
        entry.error = error;
        entry.status = 'error';
        entry.inFlightPromise = null;
        entry.inFlightSilent = false;
        entry.epoch = resetEpoch;
        entry.lastTouchedAt = Date.now();
        refreshEntrySnapshot(entry as SwrCacheEntry);
        notifyEntry(mapKey);
      }
      throw error;
    }
  );

  entry.inFlightPromise = wrappedPromise;
  refreshEntrySnapshot(entry as SwrCacheEntry);

  if (activeFetches.size !== prevActiveCount) {
    notifyActivity();
  }
  notifyEntry(mapKey);

  return wrappedPromise;
}

export async function prefetchSwr<T>(
  scopeKey: string,
  queryKey: string | readonly unknown[],
  fetcher: () => Promise<T>,
  options?: PrefetchSwrOptions
): Promise<void> {
  const staleTimeMs = options?.staleTimeMs ?? DEFAULT_SWR_STALE_TIME_MS;
  const cooldownMs = options?.cooldownMs ?? DEFAULT_PREFETCH_COOLDOWN_MS;
  const queryKeySerialized = serializeSwrQueryKey(queryKey);
  const mapKey = buildMapKey(scopeKey, queryKeySerialized);
  const now = Date.now();

  const existing = entries.get(mapKey);
  if (
    existing?.inFlightPromise &&
    existing.inFlightInvalidationVersion === existing.invalidationVersion
  ) {
    return;
  }
  if (existing && !isEntryStale(existing, staleTimeMs)) {
    return;
  }

  const lastPrefetch = prefetchCooldowns.get(mapKey);
  if (cooldownMs > 0 && lastPrefetch !== undefined && now - lastPrefetch.at < cooldownMs) {
    return;
  }

  prefetchCooldowns.set(mapKey, { scopeKey, at: now });
  if (prefetchCooldowns.size > MAX_COOLDOWN_ENTRIES) {
    pruneSwrCache();
  }
  try {
    await fetchSwr(scopeKey, queryKey, fetcher, {
      staleTimeMs,
      silent: true,
    });
  } catch {
    // Prefetch is opportunistic; errors stay silent.
  }
}

export function invalidateSwr(prefix?: string, scopeKey?: string): void {
  const now = Date.now();
  const nextInvalidationSeq = ++invalidationSeq;
  const ruleKey = `${scopeKey ?? '*'}|${prefix ?? '*'}`;
  invalidationRules.set(ruleKey, { prefix, scopeKey, seq: nextInvalidationSeq });
  if (invalidationRules.size > MAX_COOLDOWN_ENTRIES) {
    const oldestKey = invalidationRules.keys().next().value;
    if (oldestKey !== undefined) {
      invalidationRules.delete(oldestKey);
    }
  }
  const keysToNotify: string[] = [];
  let activityChanged = false;
  for (const [mapKey, entry] of entries) {
    if (scopeKey !== undefined && entry.scopeKey !== scopeKey) {
      continue;
    }
    if (prefix !== undefined && !matchesKeyPrefix(entry.keyPrefix, prefix)) {
      continue;
    }

    entry.invalidatedAt = Math.max(now, entry.updatedAt);
    entry.invalidationVersion = nextInvalidationSeq;
    entry.lastTouchedAt = now;
    if (entry.activeRequestId !== 0 || entry.inFlightPromise !== null) {
      if (entry.activeRequestId !== 0 && activeFetches.delete(entry.activeRequestId)) {
        activityChanged = true;
      }
      entry.activeRequestId = ++requestSeq;
      entry.inFlightPromise = null;
      entry.inFlightSilent = false;
      if (!entry.hasData && entry.status === 'pending') {
        entry.status = 'idle';
      }
    }
    refreshEntrySnapshot(entry);
    keysToNotify.push(mapKey);
  }

  if (activityChanged) {
    notifyActivity();
  }
  for (const mapKey of keysToNotify) {
    notifyEntry(mapKey);
  }
}

export function clearSwrCache(scopeKey?: string): void {
  resetEpoch += 1;
  const prevActiveCount = activeFetches.size;
  const keysToNotify: string[] = [];

  if (scopeKey === undefined) {
    globalClearEpoch += 1;
    scopeEpochs.clear();
    for (const [mapKey, entry] of entries) {
      entry.epoch = resetEpoch;
      entry.activeRequestId = 0;
      keysToNotify.push(mapKey);
    }
    entries.clear();
    prefetchCooldowns.clear();
    invalidationRules.clear();
    activeFetches.clear();
  } else {
    scopeEpochs.set(scopeKey, getScopeEpoch(scopeKey) + 1);
    for (const [mapKey, entry] of entries) {
      if (entry.scopeKey !== scopeKey) {
        continue;
      }
      entry.epoch = resetEpoch;
      if (entry.activeRequestId !== 0) {
        activeFetches.delete(entry.activeRequestId);
      }
      entry.activeRequestId = 0;
      entries.delete(mapKey);
      keysToNotify.push(mapKey);
    }
    for (const [mapKey, record] of prefetchCooldowns) {
      if (record.scopeKey === scopeKey) {
        prefetchCooldowns.delete(mapKey);
      }
    }
  }

  if (activeFetches.size !== prevActiveCount) {
    notifyActivity();
  }
  for (const mapKey of keysToNotify) {
    notifyEntry(mapKey);
  }
}

export function pruneSwrCache(gcTimeMs: number = DEFAULT_SWR_GC_TIME_MS): void {
  const now = Date.now();

  for (const [mapKey, entry] of entries) {
    if (entry.inFlightPromise !== null) {
      continue;
    }
    const listeners = entryListeners.get(mapKey);
    if (listeners && listeners.size > 0) {
      continue;
    }
    const ageBase = entry.hasData ? entry.updatedAt : entry.lastTouchedAt;
    if (now - ageBase >= gcTimeMs) {
      entries.delete(mapKey);
    }
  }

  if (entries.size > MAX_CACHE_ENTRIES) {
    const evictable: Array<[string, number]> = [];
    for (const [mapKey, entry] of entries) {
      if (entry.inFlightPromise !== null) {
        continue;
      }
      const listeners = entryListeners.get(mapKey);
      if (listeners && listeners.size > 0) {
        continue;
      }
      evictable.push([mapKey, entry.lastTouchedAt]);
    }
    evictable.sort((a, b) => a[1] - b[1]);
    const overflow = entries.size - MAX_CACHE_ENTRIES;
    for (let i = 0; i < overflow && i < evictable.length; i += 1) {
      entries.delete(evictable[i][0]);
    }
  }

  for (const [mapKey, record] of prefetchCooldowns) {
    if (now - record.at >= gcTimeMs) {
      prefetchCooldowns.delete(mapKey);
    }
  }

  if (prefetchCooldowns.size > MAX_COOLDOWN_ENTRIES) {
    const evictableCooldowns = Array.from(
      prefetchCooldowns.entries(),
      ([mapKey, record]) => [mapKey, record.at] as const
    );
    evictableCooldowns.sort((a, b) => a[1] - b[1]);
    const cooldownOverflow = prefetchCooldowns.size - MAX_COOLDOWN_ENTRIES;
    for (let i = 0; i < cooldownOverflow; i += 1) {
      prefetchCooldowns.delete(evictableCooldowns[i][0]);
    }
  }
}

export function subscribeSwrEntryBySerializedKey(
  scopeKey: string,
  queryKeySerialized: string,
  listener: () => void
): () => void {
  const mapKey = buildMapKey(scopeKey, queryKeySerialized);
  let listeners = entryListeners.get(mapKey);
  if (!listeners) {
    listeners = new Set();
    entryListeners.set(mapKey, listeners);
  }
  listeners.add(listener);

  return () => {
    const current = entryListeners.get(mapKey);
    if (!current) {
      return;
    }
    current.delete(listener);
    if (current.size === 0) {
      entryListeners.delete(mapKey);
    }
  };
}

export function subscribeSwrEntry(
  scopeKey: string,
  queryKey: string | readonly unknown[],
  listener: () => void
): () => void {
  return subscribeSwrEntryBySerializedKey(scopeKey, serializeSwrQueryKey(queryKey), listener);
}

export function getSwrEntrySnapshotBySerializedKey<T>(
  scopeKey: string,
  queryKeySerialized: string
): SwrEntrySnapshot<T> {
  const mapKey = buildMapKey(scopeKey, queryKeySerialized);
  const entry = entries.get(mapKey);
  if (!entry) {
    return EMPTY_ENTRY_SNAPSHOT as SwrEntrySnapshot<T>;
  }
  refreshEntrySnapshot(entry);
  return entry.snapshot as SwrEntrySnapshot<T>;
}

export function getSwrEntrySnapshot<T>(
  scopeKey: string,
  queryKey: string | readonly unknown[]
): SwrEntrySnapshot<T> {
  return getSwrEntrySnapshotBySerializedKey<T>(scopeKey, serializeSwrQueryKey(queryKey));
}

export function getEmptySwrEntrySnapshot<T>(): SwrEntrySnapshot<T> {
  return EMPTY_ENTRY_SNAPSHOT as SwrEntrySnapshot<T>;
}

export function getActiveSwrFetchCount(): number {
  return activeFetches.size;
}

export function trackSwrActivity<T>(promise: Promise<T>): Promise<T> {
  const activityId = ++requestSeq;
  activeFetches.set(activityId, 'activity');
  notifyActivity();

  return promise.finally(() => {
    if (activeFetches.delete(activityId)) {
      notifyActivity();
    }
  });
}

export function subscribeSwrActivity(listener: () => void): () => void {
  activityListeners.add(listener);
  return () => {
    activityListeners.delete(listener);
  };
}
