import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  clearSwrCache,
  DEFAULT_SWR_GC_TIME_MS,
  DEFAULT_SWR_STALE_TIME_MS,
  fetchSwr,
  getActiveSwrFetchCount,
  getSwrEntrySnapshot,
  isSwrWriteTokenValid,
  invalidateSwr,
  prefetchSwr,
  pruneSwrCache,
  readSwrSnapshot,
  serializeSwrQueryKey,
  subscribeSwrActivity,
  subscribeSwrEntry,
  trackSwrActivity,
  writeSwrSnapshot,
} from './swrCache';
import {
  invalidateApiKeyCaches,
  invalidateAuthInventoryCaches,
  invalidateGatewayConfigCaches,
  invalidatePriceCaches,
  invalidateProviderCaches,
  invalidateRuntimeCaches,
  invalidateUsageAnalyticsCaches,
} from './swrInvalidation';

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason?: unknown) => void;
}

function createDeferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe('swrCache', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-23T10:00:00.000Z'));
    clearSwrCache();
  });

  afterEach(() => {
    clearSwrCache();
    vi.useRealTimers();
  });

  it('builds normalized scope keys and deterministic query keys', () => {
    expect(buildSwrScopeKey([' http://a:8317 ', 'key-1', true, 42, null, undefined])).toBe(
      'http://a:8317\u001fkey-1\u001ftrue\u001f42\u001f\u001f'
    );

    const keyA = serializeSwrQueryKey([
      'usage',
      { b: 2, a: 1, nested: { z: true, y: undefined, x: [1, undefined, 'k'] } },
    ]);
    const keyB = serializeSwrQueryKey([
      'usage',
      { a: 1, nested: { x: [1, undefined, 'k'], z: true }, b: 2 },
    ]);
    expect(keyA).toBe(keyB);
    expect(serializeSwrQueryKey('providers')).not.toBe(serializeSwrQueryKey(['providers']));

    const d = new Date('2026-01-02T03:04:05.000Z');
    expect(serializeSwrQueryKey(['events', { since: d, pattern: /abc/i, id: 10n }])).toBe(
      '["events",{"id":"10","pattern":"/abc/i","since":"2026-01-02T03:04:05.000Z"}]'
    );

    const circular: Record<string, unknown> = { name: 'loop' };
    circular.self = circular;
    expect(serializeSwrQueryKey(['loop', circular])).toContain('[Circular]');
  });

  it('serves fresh data within staleTimeMs with zero network calls and preserves falsy values', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const fetcher = vi.fn().mockResolvedValue({ count: 7 });

    const first = await fetchSwr(scope, ['dashboard', { range: '24h', page: 1 }], fetcher);
    expect(first).toEqual({ count: 7 });
    expect(fetcher).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS - 1);
    const snapshot = readSwrSnapshot<{ count: number }>(scope, [
      'dashboard',
      { page: 1, range: '24h' },
    ]);
    expect(snapshot).toEqual({
      data: { count: 7 },
      updatedAt: Date.now() - (DEFAULT_SWR_STALE_TIME_MS - 1),
      isStale: false,
    });

    const second = await fetchSwr(scope, ['dashboard', { page: 1, range: '24h' }], fetcher);
    expect(second).toEqual({ count: 7 });
    expect(fetcher).toHaveBeenCalledTimes(1);

    for (const value of [null, false, 0, '']) {
      const key = ['falsy', String(value)];
      writeSwrSnapshot(scope, key, value);
      const falsyFetcher = vi.fn().mockResolvedValue('unexpected');
      expect(await fetchSwr(scope, key, falsyFetcher)).toBe(value);
      expect(falsyFetcher).not.toHaveBeenCalled();
      expect(readSwrSnapshot(scope, key)?.data).toBe(value);
    }
  });

  it('keeps old data visible during stale background revalidation and updates on settle', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['stats', { window: '1h' }];
    writeSwrSnapshot(scope, key, { total: 10 });

    vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS);
    expect(readSwrSnapshot(scope, key)?.isStale).toBe(true);

    const deferred = createDeferred<{ total: number }>();
    const promise = fetchSwr(scope, key, () => deferred.promise);

    expect(readSwrSnapshot(scope, key)?.data).toEqual({ total: 10 });
    expect(getSwrEntrySnapshot(scope, key).isFetching).toBe(true);
    expect(getActiveSwrFetchCount()).toBe(1);

    deferred.resolve({ total: 25 });
    expect(await promise).toEqual({ total: 25 });
    expect(readSwrSnapshot(scope, key)).toEqual({
      data: { total: 25 },
      updatedAt: Date.now(),
      isStale: false,
    });
    expect(getSwrEntrySnapshot(scope, key).isFetching).toBe(false);
    expect(getActiveSwrFetchCount()).toBe(0);
  });

  it('deduplicates concurrent in-flight requests and upgrades silent prefetch to active', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const deferred = createDeferred<{ ok: boolean }>();
    const fetcher = vi.fn(() => deferred.promise);
    const activityEvents: number[] = [];
    const unsubscribeActivity = subscribeSwrActivity(() => {
      activityEvents.push(getActiveSwrFetchCount());
    });

    const p1 = fetchSwr(scope, ['items', { b: 2, a: 1 }], fetcher, { silent: true });
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityEvents).toEqual([]);

    const p2 = fetchSwr(scope, ['items', { a: 1, b: 2 }], fetcher, { silent: false });
    expect(p2).toBe(p1);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(activityEvents).toEqual([1]);

    deferred.resolve({ ok: true });
    expect(await Promise.all([p1, p2])).toEqual([{ ok: true }, { ok: true }]);
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityEvents).toEqual([1, 0]);
    unsubscribeActivity();
  });

  it('preserves previous data when background revalidation fails and records error', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['providers'];
    writeSwrSnapshot(scope, key, ['alpha']);

    await expect(
      fetchSwr(scope, key, () => Promise.reject(new Error('network down')), {
        forceRefresh: true,
      })
    ).rejects.toThrow('network down');

    expect(readSwrSnapshot<string[]>(scope, key)?.data).toEqual(['alpha']);
    const entry = getSwrEntrySnapshot<string[]>(scope, key);
    expect(entry.hasData).toBe(true);
    expect(entry.data).toEqual(['alpha']);
    expect(entry.status).toBe('error');
    expect(entry.error?.message).toBe('network down');
    expect(entry.isFetching).toBe(false);
    expect(getActiveSwrFetchCount()).toBe(0);
  });

  it('handles synchronous fetcher throws without leaving stuck active fetches', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['sync-error'];

    await expect(
      fetchSwr(scope, key, () => {
        throw new Error('boom');
      })
    ).rejects.toThrow('boom');

    expect(getActiveSwrFetchCount()).toBe(0);
    expect(readSwrSnapshot(scope, key)).toBeNull();
    expect(getSwrEntrySnapshot(scope, key).error?.message).toBe('boom');
  });

  it('marks matching entries stale on invalidateSwr without deleting data and supports same-ms cycles', async () => {
    const scopeA = buildSwrScopeKey(['http://a:8317', 'k1']);
    const scopeB = buildSwrScopeKey(['http://b:8317', 'k2']);
    const listener = vi.fn();
    const unsub = subscribeSwrEntry(scopeA, ['usage', { page: 1 }], listener);

    writeSwrSnapshot(scopeA, ['usage', { page: 1 }], { v: 1 });
    writeSwrSnapshot(scopeA, 'usage:summary', { s: 1 });
    writeSwrSnapshot(scopeA, ['providers'], { p: 1 });
    writeSwrSnapshot(scopeB, ['usage', { page: 1 }], { v: 99 });
    listener.mockClear();

    invalidateSwr('usage', scopeA);

    expect(listener).toHaveBeenCalledTimes(1);
    expect(readSwrSnapshot(scopeA, ['usage', { page: 1 }])).toMatchObject({
      data: { v: 1 },
      isStale: true,
    });
    expect(readSwrSnapshot(scopeA, 'usage:summary')).toMatchObject({
      data: { s: 1 },
      isStale: true,
    });
    expect(readSwrSnapshot(scopeA, ['providers'])?.isStale).toBe(false);
    expect(readSwrSnapshot(scopeB, ['usage', { page: 1 }])?.isStale).toBe(false);

    // Committing fresh data in the same millisecond clears the invalidation mark.
    writeSwrSnapshot(scopeA, ['usage', { page: 1 }], { v: 2 });
    expect(readSwrSnapshot(scopeA, ['usage', { page: 1 }])).toMatchObject({
      data: { v: 2 },
      isStale: false,
    });
    unsub();
  });

  it('supersedes pre-invalidation in-flight fetches so stale data cannot overwrite newer results', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['orders'];
    const firstDeferred = createDeferred<string[]>();
    const secondDeferred = createDeferred<string[]>();

    const first = fetchSwr(scope, key, () => firstDeferred.promise);
    invalidateSwr('orders', scope);
    const second = fetchSwr(scope, key, () => secondDeferred.promise);

    expect(second).not.toBe(first);
    expect(getActiveSwrFetchCount()).toBe(1);

    secondDeferred.resolve(['after-mutation']);
    await second;
    expect(readSwrSnapshot(scope, key)?.data).toEqual(['after-mutation']);

    firstDeferred.resolve(['before-mutation']);
    await first;
    expect(readSwrSnapshot(scope, key)?.data).toEqual(['after-mutation']);
    expect(getActiveSwrFetchCount()).toBe(0);
  });

  it('prevents invalidated in-flight fetches from committing pre-mutation data or errors without replacement fetch', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const resolveKey = ['orders', 'resolve'];
    const rejectKey = ['orders', 'reject'];
    const resolveDeferred = createDeferred<string[]>();
    const rejectDeferred = createDeferred<string[]>();
    const activityListener = vi.fn();
    const unsubActivity = subscribeSwrActivity(activityListener);

    const pendingResolve = fetchSwr(scope, resolveKey, () => resolveDeferred.promise);
    const pendingReject = fetchSwr(scope, rejectKey, () => rejectDeferred.promise);
    expect(getActiveSwrFetchCount()).toBe(2);
    activityListener.mockClear();

    invalidateSwr('orders', scope);
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(1);
    expect(getSwrEntrySnapshot(scope, resolveKey).isFetching).toBe(false);
    expect(getSwrEntrySnapshot(scope, resolveKey).status).toBe('idle');

    resolveDeferred.resolve(['before-mutation']);
    await pendingResolve;
    expect(readSwrSnapshot(scope, resolveKey)).toBeNull();
    expect(getSwrEntrySnapshot(scope, resolveKey).hasData).toBe(false);
    expect(getSwrEntrySnapshot(scope, resolveKey).status).toBe('idle');

    rejectDeferred.reject(new Error('pre-mutation error'));
    await expect(pendingReject).rejects.toThrow('pre-mutation error');
    expect(getSwrEntrySnapshot(scope, rejectKey).error).toBeNull();
    expect(getSwrEntrySnapshot(scope, rejectKey).status).toBe('idle');
    expect(getActiveSwrFetchCount()).toBe(0);

    unsubActivity();
  });

  it('matches invalidateSwr prefixes only on exact key or delimiter boundaries', () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    writeSwrSnapshot(scope, ['model'], 'exact-model');
    writeSwrSnapshot(scope, 'model:list', 'colon-model');
    writeSwrSnapshot(scope, 'model/list', 'slash-model');
    writeSwrSnapshot(scope, ['model-prices'], 'prices');
    writeSwrSnapshot(scope, ['model-price-usage-summary'], 'price-summary');
    writeSwrSnapshot(scope, ['usage'], 'usage');
    writeSwrSnapshot(scope, ['usage-maintenance'], 'maintenance');
    writeSwrSnapshot(scope, ['auth-files-list'], 'auth-files');
    writeSwrSnapshot(scope, ['api-key-aliases'], 'aliases');

    invalidateSwr('model', scope);
    expect(readSwrSnapshot(scope, ['model'])?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, 'model:list')?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, 'model/list')?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, ['model-prices'])?.isStale).toBe(false);
    expect(readSwrSnapshot(scope, ['model-price-usage-summary'])?.isStale).toBe(false);

    invalidateSwr('usage', scope);
    expect(readSwrSnapshot(scope, ['usage'])?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, ['usage-maintenance'])?.isStale).toBe(false);

    invalidateSwr('auth-files-list', scope);
    invalidateSwr('api-key-aliases', scope);
    invalidateSwr('model-price-usage-summary', scope);
    invalidateSwr('usage-maintenance', scope);
    expect(readSwrSnapshot(scope, ['auth-files-list'])?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, ['api-key-aliases'])?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, ['model-price-usage-summary'])?.isStale).toBe(true);
    expect(readSwrSnapshot(scope, ['usage-maintenance'])?.isStale).toBe(true);
  });

  it('drops in-flight stale responses on clearSwrCache, preserves subscribers, and keeps unrelated scopes intact', async () => {
    const scopeA = buildSwrScopeKey(['http://a:8317', 'k1']);
    const scopeB = buildSwrScopeKey(['http://b:8317', 'k2']);
    const key = ['models'];
    const deferredA = createDeferred<string[]>();
    const deferredB = createDeferred<string[]>();
    const listenerA = vi.fn();
    const activityListener = vi.fn();
    const unsubA = subscribeSwrEntry(scopeA, key, listenerA);
    const unsubActivity = subscribeSwrActivity(activityListener);

    const reqA = fetchSwr(scopeA, key, () => deferredA.promise);
    const reqB = fetchSwr(scopeB, key, () => deferredB.promise);
    expect(getActiveSwrFetchCount()).toBe(2);
    listenerA.mockClear();
    activityListener.mockClear();

    clearSwrCache(scopeA);
    expect(listenerA).toHaveBeenCalledTimes(1);
    expect(activityListener).toHaveBeenCalledTimes(1);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(readSwrSnapshot(scopeA, key)).toBeNull();

    // Unrelated scopeB still commits normally.
    deferredB.resolve(['b-model']);
    await reqB;
    expect(readSwrSnapshot(scopeB, key)?.data).toEqual(['b-model']);
    expect(getActiveSwrFetchCount()).toBe(0);

    // Cleared scopeA in-flight response is ignored by cache.
    deferredA.resolve(['stale-a-model']);
    await reqA;
    expect(readSwrSnapshot(scopeA, key)).toBeNull();

    // Mounted subscriber for scopeA still receives updates after clear.
    listenerA.mockClear();
    writeSwrSnapshot(scopeA, key, ['fresh-a-model']);
    expect(listenerA).toHaveBeenCalledTimes(1);
    expect(readSwrSnapshot(scopeA, key)?.data).toEqual(['fresh-a-model']);

    // Global clear also drops in-flight response and resets active count.
    const deferredGlobal = createDeferred<string[]>();
    const reqGlobal = fetchSwr(scopeB, key, () => deferredGlobal.promise, { forceRefresh: true });
    expect(getActiveSwrFetchCount()).toBe(1);
    clearSwrCache();
    expect(getActiveSwrFetchCount()).toBe(0);
    deferredGlobal.resolve(['late-global']);
    await reqGlobal;
    expect(readSwrSnapshot(scopeB, key)).toBeNull();

    unsubA();
    unsubActivity();
  });

  it('prevents superseded forceRefresh responses from overwriting newer cache entries', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['quota'];
    const d1 = createDeferred<number>();
    const d2 = createDeferred<number>();

    const p1 = fetchSwr(scope, key, () => d1.promise);
    const p2 = fetchSwr(scope, key, () => d2.promise, { forceRefresh: true });
    expect(getActiveSwrFetchCount()).toBe(1);

    d2.resolve(200);
    await p2;
    expect(readSwrSnapshot(scope, key)?.data).toBe(200);

    d1.resolve(100);
    await p1;
    expect(readSwrSnapshot(scope, key)?.data).toBe(200);
    expect(getActiveSwrFetchCount()).toBe(0);
  });

  it('enforces prefetchSwr silent flag, cooldown window, error swallowing, and reset on clear', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['logs'];
    const activityListener = vi.fn();
    const unsubActivity = subscribeSwrActivity(activityListener);
    const fetcher = vi.fn().mockRejectedValueOnce(new Error('temp fail')).mockResolvedValue(['ok']);

    await prefetchSwr(scope, key, fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).not.toHaveBeenCalled();

    // Still inside default 2500ms cooldown.
    vi.advanceTimersByTime(2_499);
    await prefetchSwr(scope, key, fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Past cooldown -> retries silently and populates cache.
    vi.advanceTimersByTime(1);
    await prefetchSwr(scope, key, fetcher);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(readSwrSnapshot(scope, key)?.data).toEqual(['ok']);
    expect(activityListener).not.toHaveBeenCalled();

    // Clear resets cooldown so prefetch runs immediately again.
    clearSwrCache(scope);
    const nextFetcher = vi.fn().mockResolvedValue(['after-clear']);
    await prefetchSwr(scope, key, nextFetcher);
    expect(nextFetcher).toHaveBeenCalledTimes(1);
    expect(readSwrSnapshot(scope, key)?.data).toEqual(['after-clear']);

    unsubActivity();
  });

  it('keeps writeSwrSnapshot authoritative over older in-flight requests', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['config'];
    const deferred = createDeferred<string>();

    const pending = fetchSwr(scope, key, () => deferred.promise);
    writeSwrSnapshot(scope, key, 'saved-value');
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(readSwrSnapshot(scope, key)?.data).toBe('saved-value');

    deferred.resolve('stale-read');
    await pending;
    expect(readSwrSnapshot(scope, key)?.data).toBe('saved-value');
  });

  it('returns referentially stable entry snapshots when state is unchanged', () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const key = ['stable'];

    expect(getSwrEntrySnapshot(scope, key)).toBe(getSwrEntrySnapshot(scope, key));
    writeSwrSnapshot(scope, key, { x: 1 });
    const first = getSwrEntrySnapshot(scope, key);
    const second = getSwrEntrySnapshot(scope, key);
    expect(second).toBe(first);
  });

  it('prunes unsubscribed expired entries and runs opportunistically above 120 entries', () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const unsub = subscribeSwrEntry(scope, ['pinned'], () => {});
    writeSwrSnapshot(scope, ['pinned'], 'keep');
    writeSwrSnapshot(scope, ['old'], 'drop');

    vi.advanceTimersByTime(DEFAULT_SWR_GC_TIME_MS);
    pruneSwrCache();
    expect(readSwrSnapshot(scope, ['old'])).toBeNull();
    expect(readSwrSnapshot(scope, ['pinned'])?.data).toBe('keep');

    // Fill > 120 entries to trigger opportunistic pruning on write.
    for (let i = 0; i < 121; i += 1) {
      writeSwrSnapshot(scope, ['bulk', i], i);
    }
    vi.advanceTimersByTime(DEFAULT_SWR_GC_TIME_MS);
    writeSwrSnapshot(scope, ['bulk', 999], 999);
    expect(readSwrSnapshot(scope, ['bulk', 0])).toBeNull();
    expect(readSwrSnapshot(scope, ['bulk', 999])?.data).toBe(999);
    expect(readSwrSnapshot(scope, ['pinned'])?.data).toBe('keep');

    unsub();
  });

  it('enforces LRU entry and prefetch cooldown caps in pruneSwrCache even when entries are fresh', async () => {
    const scope = buildSwrScopeKey(['http://cpa:8317', 'k1']);
    const unsubs: Array<() => void> = [];

    // Hold temporary subscriptions so >130 fresh entries coexist until pruneSwrCache runs.
    for (let i = 0; i < 135; i += 1) {
      const key = ['lru', i];
      unsubs.push(subscribeSwrEntry(scope, key, () => {}));
      writeSwrSnapshot(scope, key, i);
      vi.advanceTimersByTime(10);
    }
    for (const unsub of unsubs) {
      unsub();
    }

    pruneSwrCache();

    let surviving = 0;
    for (let i = 0; i < 135; i += 1) {
      if (readSwrSnapshot(scope, ['lru', i]) !== null) {
        surviving += 1;
      }
    }
    expect(surviving).toBe(120);
    expect(readSwrSnapshot(scope, ['lru', 0])).toBeNull();
    expect(readSwrSnapshot(scope, ['lru', 14])).toBeNull();
    expect(readSwrSnapshot(scope, ['lru', 15])?.data).toBe(15);
    expect(readSwrSnapshot(scope, ['lru', 134])?.data).toBe(134);

    // Populate >200 prefetch cooldown records using failing prefetches (still inside cooldownMs).
    const failingFetcher = vi.fn().mockRejectedValue(new Error('skip'));
    for (let i = 0; i < 205; i += 1) {
      await prefetchSwr(scope, ['cooldown', i], failingFetcher, { cooldownMs: 60_000 });
      vi.advanceTimersByTime(10);
    }
    pruneSwrCache();

    const retryOldest = vi.fn().mockResolvedValue('retried');
    const retryNewest = vi.fn().mockResolvedValue('skipped');
    await prefetchSwr(scope, ['cooldown', 0], retryOldest, { cooldownMs: 60_000 });
    await prefetchSwr(scope, ['cooldown', 204], retryNewest, { cooldownMs: 60_000 });
    expect(retryOldest).toHaveBeenCalledTimes(1);
    expect(retryNewest).not.toHaveBeenCalled();
  });

  it('tracks resolve, reject, concurrent promises, and clearSwrCache in trackSwrActivity', async () => {
    const activityListener = vi.fn();
    const unsubActivity = subscribeSwrActivity(activityListener);

    const resolved = createDeferred<string>();
    const trackedResolved = trackSwrActivity(resolved.promise);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(activityListener).toHaveBeenCalledTimes(1);

    resolved.resolve('ok');
    await expect(trackedResolved).resolves.toBe('ok');
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(2);

    const rejected = createDeferred<string>();
    const trackedRejected = trackSwrActivity(rejected.promise);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(activityListener).toHaveBeenCalledTimes(3);

    const failure = new Error('network failed');
    rejected.reject(failure);
    await expect(trackedRejected).rejects.toBe(failure);
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(4);

    const concurrentA = createDeferred<number>();
    const concurrentB = createDeferred<number>();
    const trackedA = trackSwrActivity(concurrentA.promise);
    const trackedB = trackSwrActivity(concurrentB.promise);
    expect(getActiveSwrFetchCount()).toBe(2);
    expect(activityListener).toHaveBeenCalledTimes(6);

    concurrentA.resolve(1);
    await expect(trackedA).resolves.toBe(1);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(activityListener).toHaveBeenCalledTimes(7);

    // Scoped clear leaves untied tracked activity running.
    clearSwrCache(buildSwrScopeKey(['http://cpa:8317', 'k1']));
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(activityListener).toHaveBeenCalledTimes(7);

    // Global clear resets active count once; later settle must not notify again or leak.
    clearSwrCache();
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(8);

    concurrentB.resolve(2);
    await expect(trackedB).resolves.toBe(2);
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(8);

    // Subsequent tracked promise still increments and decrements cleanly.
    const afterClear = createDeferred<boolean>();
    const trackedAfterClear = trackSwrActivity(afterClear.promise);
    expect(getActiveSwrFetchCount()).toBe(1);
    afterClear.reject(new Error('post-clear'));
    await expect(trackedAfterClear).rejects.toThrow('post-clear');
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(activityListener).toHaveBeenCalledTimes(10);

    unsubActivity();
  });

  it('validates write tokens against invalidation rules, scoped clears, and global clears', () => {
    const scopeA = buildSwrScopeKey(['http://a:8317', 'k1']);
    const scopeB = buildSwrScopeKey(['http://b:8317', 'k2']);

    // Token captured when no entry exists yet still invalidates on matching invalidateSwr.
    const tokenBeforeEntry = captureSwrWriteToken(scopeA, ['accounts-history-map', 'v1']);
    expect(isSwrWriteTokenValid(tokenBeforeEntry)).toBe(true);

    // Unrelated prefix or unrelated scope leaves the token valid.
    invalidateSwr('model-prices', scopeA);
    invalidateSwr('accounts-history-map', scopeB);
    expect(isSwrWriteTokenValid(tokenBeforeEntry)).toBe(true);

    // Matching prefix + scope invalidates the token even though no entry existed at capture time.
    invalidateSwr('accounts-history-map', scopeA);
    expect(isSwrWriteTokenValid(tokenBeforeEntry)).toBe(false);
    expect(
      writeSwrSnapshot(scopeA, ['accounts-history-map', 'v1'], { stale: true }, tokenBeforeEntry)
    ).toBe(false);
    expect(readSwrSnapshot(scopeA, ['accounts-history-map', 'v1'])).toBeNull();

    // Fresh token succeeds when no invalidation or clear occurs.
    const validToken = captureSwrWriteToken(scopeA, ['accounts-history-map', 'v1']);
    expect(isSwrWriteTokenValid(validToken)).toBe(true);
    expect(
      writeSwrSnapshot(scopeA, ['accounts-history-map', 'v1'], { fresh: true }, validToken)
    ).toBe(true);
    expect(readSwrSnapshot(scopeA, ['accounts-history-map', 'v1'])?.data).toEqual({ fresh: true });

    // Scoped clear drops tokens for the cleared scope while preserving tokens for other scopes.
    const scopeAToken = captureSwrWriteToken(scopeA, ['auth-files-list', 'v1']);
    const scopeBToken = captureSwrWriteToken(scopeB, ['auth-files-list', 'v1']);
    clearSwrCache(scopeA);
    expect(isSwrWriteTokenValid(scopeAToken)).toBe(false);
    expect(writeSwrSnapshot(scopeA, ['auth-files-list', 'v1'], ['stale'], scopeAToken)).toBe(false);
    expect(readSwrSnapshot(scopeA, ['auth-files-list', 'v1'])).toBeNull();
    expect(isSwrWriteTokenValid(scopeBToken)).toBe(true);
    expect(writeSwrSnapshot(scopeB, ['auth-files-list', 'v1'], ['scope-b'], scopeBToken)).toBe(true);
    expect(readSwrSnapshot(scopeB, ['auth-files-list', 'v1'])?.data).toEqual(['scope-b']);

    // Global clear drops tokens across all scopes.
    const globalTokenA = captureSwrWriteToken(scopeA, ['dashboard-stats', 'v1']);
    const globalTokenB = captureSwrWriteToken(scopeB, ['dashboard-stats', 'v1']);
    clearSwrCache();
    expect(isSwrWriteTokenValid(globalTokenA)).toBe(false);
    expect(isSwrWriteTokenValid(globalTokenB)).toBe(false);
    expect(writeSwrSnapshot(scopeA, ['dashboard-stats', 'v1'], { count: 1 }, globalTokenA)).toBe(
      false
    );
    expect(writeSwrSnapshot(scopeB, ['dashboard-stats', 'v1'], { count: 2 }, globalTokenB)).toBe(
      false
    );
    expect(readSwrSnapshot(scopeA, ['dashboard-stats', 'v1'])).toBeNull();
    expect(readSwrSnapshot(scopeB, ['dashboard-stats', 'v1'])).toBeNull();
  });

  it('rejects pre-mutation write tokens after an authoritative tokenless writeSwrSnapshot commits', () => {
    const scope = buildSwrScopeKey(['https://api.example.com', 'http://manager.local', 'key-1']);
    const queryKey = ['system-manager-config'] as const;

    const staleReadToken = captureSwrWriteToken(scope, queryKey);
    expect(isSwrWriteTokenValid(staleReadToken)).toBe(true);

    // Simulate a mutation committing an authoritative snapshot without an explicit invalidateSwr.
    expect(writeSwrSnapshot(scope, queryKey, { collectorEnabled: false })).toBe(true);
    expect(isSwrWriteTokenValid(staleReadToken)).toBe(false);
    expect(writeSwrSnapshot(scope, queryKey, { collectorEnabled: true }, staleReadToken)).toBe(
      false
    );
    expect(readSwrSnapshot(scope, queryKey)?.data).toEqual({ collectorEnabled: false });
  });
  it.each([
    [
      'invalidateAuthInventoryCaches',
      invalidateAuthInventoryCaches,
      [
        'auth-files-list',
        'accounts-history-map',
        'monitoring-meta',
        'dashboard-stats',
        'dashboard-health',
      ],
    ],
    [
      'invalidateApiKeyCaches',
      invalidateApiKeyCaches,
      ['api-key-aliases', 'dashboard-stats', 'dashboard-health', 'monitoring-meta'],
    ],
    [
      'invalidateProviderCaches',
      invalidateProviderCaches,
      ['monitoring-meta', 'dashboard-stats', 'dashboard-health'],
    ],
    [
      'invalidateUsageAnalyticsCaches',
      invalidateUsageAnalyticsCaches,
      [
        'dashboard-summary',
        'monitoring-analytics',
        'model-price-usage-summary',
        'usage-maintenance',
      ],
    ],
    [
      'invalidatePriceCaches',
      invalidatePriceCaches,
      ['model-prices', 'model-price-usage-summary', 'dashboard-summary', 'monitoring-analytics'],
    ],
    [
      'invalidateRuntimeCaches',
      invalidateRuntimeCaches,
      ['runtime-status', 'runtime-usage-status', 'dashboard-health', 'dashboard-stats'],
    ],
    [
      'invalidateGatewayConfigCaches',
      invalidateGatewayConfigCaches,
      ['api-key-aliases', 'monitoring-meta', 'dashboard-stats', 'dashboard-health'],
    ],
  ] as const)('%s invalidates only its domain prefixes within the target scope', (_name, fn, expected) => {
    const scopeA = buildSwrScopeKey(['http://a:8317', 'k1']);
    const scopeB = buildSwrScopeKey(['http://b:8317', 'k2']);
    const allPrefixes = [
      'auth-files-list',
      'accounts-history-map',
      'api-key-aliases',
      'monitoring-meta',
      'monitoring-analytics',
      'dashboard-stats',
      'dashboard-health',
      'dashboard-summary',
      'model-prices',
      'model-price-usage-summary',
      'usage-maintenance',
      'runtime-status',
      'runtime-usage-status',
      'unrelated-entry',
    ];

    for (const prefix of allPrefixes) {
      writeSwrSnapshot(scopeA, [prefix, 'v1'], prefix);
      writeSwrSnapshot(scopeB, [prefix, 'v1'], prefix);
    }

    fn(scopeA);

    for (const prefix of allPrefixes) {
      expect(readSwrSnapshot(scopeA, [prefix, 'v1'])?.isStale).toBe(
        expected.includes(prefix as never)
      );
      expect(readSwrSnapshot(scopeB, [prefix, 'v1'])?.isStale).toBe(false);
    }
  });
});
