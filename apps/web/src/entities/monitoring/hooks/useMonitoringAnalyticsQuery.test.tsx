import { useEffect, useMemo } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  clearSwrCache,
  getActiveSwrFetchCount,
  invalidateSwr,
} from '@/services/cache/swrCache';
import {
  invalidatePriceCaches,
  invalidateUsageAnalyticsCaches,
} from '@/services/cache/swrInvalidation';
import {
  useMonitoringAnalyticsQuery,
  type MonitoringAnalyticsQueryResult,
} from './useMonitoringAnalyticsQuery';
const connection = vi.hoisted(() => ({
  apiBase: 'http://cpa.local',
  managementKey: 'admin-key',
  serviceBase: 'http://manager.local',
  available: true,
  managerServiceAvailable: true,
  checking: false,
  reason: '' as '' | 'monitoring_disabled' | 'service_not_configured' | 'service_unavailable',
}));

vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: connection.checking,
    available: connection.available,
    managerServiceAvailable: connection.managerServiceAvailable,
    modelPricesAvailable: true,
    serviceBase: connection.serviceBase,
    reason: connection.reason,
  }),
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: { apiBase: string; managementKey: string }) => unknown) =>
    selector(connection),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (error: unknown) => void;
}

const createDeferred = <T,>(): Deferred<T> => {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
};

const flushPromises = async () => {
  await Promise.resolve();
  await Promise.resolve();
};

interface TestResponse {
  id: string;
}

interface HarnessProps {
  dataScopeKey: string;
  toMs?: number;
  enabled?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
  swrCacheKeyPrefix?: string;
  onRender?: (result: MonitoringAnalyticsQueryResult<TestResponse>) => void;
  fetcher: (
    base: string,
    managementKey: string | undefined,
    request: { scope: string; toMs?: number },
    signal?: AbortSignal
  ) => Promise<TestResponse>;
}

describe('useMonitoringAnalyticsQuery', () => {
  let renderer: ReactTestRenderer | null = null;
  let latest: MonitoringAnalyticsQueryResult<TestResponse> | null = null;

  afterEach(() => {
    renderer?.unmount();
    renderer = null;
    latest = null;
    clearSwrCache();
    connection.apiBase = 'http://cpa.local';
    connection.managementKey = 'admin-key';
    connection.serviceBase = 'http://manager.local';
    connection.available = true;
    connection.managerServiceAvailable = true;
    connection.checking = false;
    connection.reason = '';
  });

  function Harness({
    dataScopeKey,
    toMs,
    enabled = true,
    paused = false,
    keepPreviousData = false,
    securityScopeKey,
    swrCacheKeyPrefix,
    onRender,
    fetcher,
  }: HarnessProps) {
    const request = useMemo(
      () => (toMs === undefined ? { scope: dataScopeKey } : { scope: dataScopeKey, toMs }),
      [dataScopeKey, toMs]
    );
    const result = useMonitoringAnalyticsQuery<{ scope: string; toMs?: number }, TestResponse>({
      request,
      dataScopeKey,
      fetcher,
      enabled,
      paused,
      keepPreviousData,
      securityScopeKey,
      swrCacheKeyPrefix,
    });
    onRender?.(result);
    useEffect(() => {
      latest = result;
    });
    return null;
  }

  it('keeps prior data hidden on scope change when keepPreviousData is false', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(<Harness dataScopeKey="scope-a" fetcher={fetcher} />);
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'a' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'a' });
    expect(latest?.dataStale).toBe(false);
    expect(latest?.isTransitioning).toBe(false);

    await act(async () => {
      renderer?.update(<Harness dataScopeKey="scope-b" fetcher={fetcher} />);
      await flushPromises();
    });
    expect(latest?.data).toBeNull();
    expect(latest?.dataStale).toBe(true);
    expect(latest?.isTransitioning).toBe(false);
  });

  it('retains previous data and sets dataStale/isTransitioning during transitions when keepPreviousData is true', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range-today"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'today' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'today' });
    expect(latest?.dataStale).toBe(false);
    expect(latest?.isTransitioning).toBe(false);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range-week"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'today' });
    expect(latest?.dataStale).toBe(true);
    expect(latest?.loading).toBe(true);
    expect(latest?.isTransitioning).toBe(true);

    await act(async () => {
      deferreds[1].resolve({ id: 'week' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'week' });
    expect(latest?.dataStale).toBe(false);
    expect(latest?.loading).toBe(false);
    expect(latest?.isTransitioning).toBe(false);
  });

  it('keeps cached data warm while paused, aborts in-flight requests, and skips redundant fetches on resume', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const signals: Array<AbortSignal | undefined> = [];
    const fetcher = vi.fn((_b, _k, _req, signal?: AbortSignal) => {
      signals.push(signal);
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="scope-a"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'a' });
      await flushPromises();
    });
    const refreshedAt = latest?.lastRefreshedAt;
    expect(latest?.data).toEqual({ id: 'a' });
    expect(refreshedAt).toBeInstanceOf(Date);

    // Pause without changing scope: keeps cached data and does not refetch on resume.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-a"
          paused
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'a' });
    expect(latest?.lastRefreshedAt).toBe(refreshedAt);
    expect(fetcher).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-a"
          paused={false}
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(latest?.data).toEqual({ id: 'a' });

    // Start a new request, then pause mid-flight: aborts in-flight and preserves prior data.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-b"
          paused={false}
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(signals[1]?.aborted).toBe(false);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-b"
          paused
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(signals[1]?.aborted).toBe(true);
    expect(latest?.data).toEqual({ id: 'a' });
    expect(latest?.loading).toBe(false);

    // Scope changes while paused do not trigger fetch until resumed.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-c"
          paused
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(latest?.data).toEqual({ id: 'a' });

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-c"
          paused={false}
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(latest?.isTransitioning).toBe(true);

    await act(async () => {
      deferreds[2].resolve({ id: 'c' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'c' });
    expect(latest?.isTransitioning).toBe(false);
  });

  it('clears cached data immediately on securityScopeKey change (even paused) and discards late replies', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const signals: Array<AbortSignal | undefined> = [];
    const fetcher = vi.fn((_b, _k, _req, signal?: AbortSignal) => {
      signals.push(signal);
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="scope-shared"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'secret-a' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'secret-a' });

    // Start refresh for tenant-a, then switch security scope while paused.
    let pending!: Promise<void>;
    await act(async () => {
      pending = latest!.refresh({ force: true });
    });
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-shared"
          paused
          keepPreviousData
          securityScopeKey="tenant-b"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(signals[1]?.aborted).toBe(true);
    expect(latest?.data).toBeNull();
    expect(latest?.lastRefreshedAt).toBeNull();

    // Late reply from tenant-a must never appear under tenant-b.
    await act(async () => {
      deferreds[1].resolve({ id: 'late-secret-a' });
      await pending;
      await flushPromises();
    });
    expect(latest?.data).toBeNull();

    // Unpause for tenant-b fetches fresh data cleanly.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-shared"
          paused={false}
          keepPreviousData
          securityScopeKey="tenant-b"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(3);
    await act(async () => {
      deferreds[2].resolve({ id: 'tenant-b-data' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'tenant-b-data' });
  });

  it('clears cached data immediately when disabled even when keepPreviousData and paused are true', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="scope-a"
          enabled
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'a' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'a' });

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-a"
          enabled={false}
          paused
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.data).toBeNull();
    expect(latest?.dataStale).toBe(false);
    expect(latest?.isTransitioning).toBe(false);
  });

  it('clears transient error when returning to a previously cached scope', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="scope-a"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'a' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'a' });
    expect(latest?.error).toBe('');

    // Switch to scope-b and fail
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-b"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    await act(async () => {
      deferreds[1].reject(new Error('500 failed'));
      await flushPromises();
    });
    expect(latest?.error).toBe('500 failed');
    expect(latest?.data).toEqual({ id: 'a' });

    // Returning to cached scope-a must clear stale error without refetching
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="scope-a"
          keepPreviousData
          securityScopeKey="tenant-a"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.error).toBe('');
    expect(latest?.data).toEqual({ id: 'a' });
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it('hydrates warm SWR snapshots on remount, skips fresh network refetches, tracks activity, and revalidates when stale', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const getLatest = (): MonitoringAnalyticsQueryResult<TestResponse> | null => latest;
    const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:today"
          toMs={10_000}
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(getActiveSwrFetchCount()).toBe(1);

    await act(async () => {
      deferreds[0].resolve({ id: 'warm-today' });
      await flushPromises();
    });
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(latest?.data).toEqual({ id: 'warm-today' });
    expect(latest?.loading).toBe(false);
    expect(latest?.lastRefreshedAt).toBeInstanceOf(Date);

    // Unmount and remount within fresh stale window with rolled toMs: instant warm paint and zero network fetch.
    await act(async () => {
      renderer?.unmount();
      renderer = null;
    });
    latest = null;

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:today"
          toMs={15_000}
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(getLatest()?.data).toEqual({ id: 'warm-today' });
    expect(getLatest()?.loading).toBe(false);
    // After SWR invalidation, remount paints stale snapshot immediately and revalidates in background.
    invalidateSwr('monitoring-analytics-cube');
    await act(async () => {
      renderer?.unmount();
      renderer = null;
    });
    latest = null;

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:today"
          toMs={20_000}
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(fetcher.mock.calls[1]?.[2]).toEqual({ scope: 'range:today', toMs: 20_000 });
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(getLatest()?.data).toEqual({ id: 'warm-today' });

    await act(async () => {
      deferreds[1].resolve({ id: 'revalidated-today' });
      await flushPromises();
    });
    expect(getActiveSwrFetchCount()).toBe(0);
    expect(getLatest()?.data).toEqual({ id: 'revalidated-today' });
    expect(getLatest()?.loading).toBe(false);
  });

  it('isolates SWR snapshots strictly by securityScopeKey across tenant switches and remounts', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const getLatest = (): MonitoringAnalyticsQueryResult<TestResponse> | null => latest;
    const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="shared-range"
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'tenant-a-secret' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'tenant-a-secret' });

    // Switch to tenant-b with identical dataScopeKey: must fail closed and never hydrate tenant-a snapshot.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="shared-range"
          keepPreviousData
          securityScopeKey="tenant-b"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.data).toBeNull();
    expect(fetcher).toHaveBeenCalledTimes(2);

    await act(async () => {
      deferreds[1].resolve({ id: 'tenant-b-secret' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'tenant-b-secret' });

    // Returning to tenant-a hydrates tenant-a's own fresh snapshot with zero cross-tenant leakage or refetch.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="shared-range"
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 'tenant-a-secret' });
    expect(fetcher).toHaveBeenCalledTimes(2);

    // Fresh mount for tenant-c must not see tenant-a or tenant-b snapshots.
    await act(async () => {
      renderer?.unmount();
      renderer = null;
    });
    latest = null;
    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="shared-range"
          securityScopeKey="tenant-c"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
    });
    expect(getLatest()?.data).toBeNull();
    expect(fetcher).toHaveBeenCalledTimes(3);
  });

  it('re-fetches when requestKey timestamps advance under an unchanged dataScopeKey (including after pause)', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:today"
          toMs={10_000}
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
    });
    await act(async () => {
      deferreds[0].resolve({ id: 't0' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 't0' });

    // Advance request timestamp while SWR entry is still fresh and dataScopeKey is unchanged.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:today"
          toMs={15_000}
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(fetcher.mock.calls[1]?.[2]).toEqual({ scope: 'range:today', toMs: 15_000 });
    expect(latest?.data).toEqual({ id: 't0' });

    await act(async () => {
      deferreds[1].resolve({ id: 't1' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 't1' });

    // Park (paused=true), advance timestamp, and unpause: must fetch with fresh t2 timestamps.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:today"
          toMs={15_000}
          paused
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(2);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:today"
          toMs={20_000}
          paused={false}
          keepPreviousData
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics-cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(fetcher.mock.calls[2]?.[2]).toEqual({ scope: 'range:today', toMs: 20_000 });
    expect(latest?.data).toEqual({ id: 't1' });

    await act(async () => {
      deferreds[2].resolve({ id: 't2' });
      await flushPromises();
    });
    expect(latest?.data).toEqual({ id: 't2' });
  });

  it('matches invalidatePriceCaches and invalidateUsageAnalyticsCaches across colon-namespaced analytics prefixes and refetches after clearSwrCache', async () => {
    for (const prefix of [
      'monitoring-analytics:cube',
      'monitoring-analytics:clients',
      'monitoring-analytics:telemetry',
    ] as const) {
      clearSwrCache();
      const deferreds: Array<Deferred<TestResponse>> = [];
      const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
        const d = createDeferred<TestResponse>();
        deferreds.push(d);
        return d.promise;
      });

      await act(async () => {
        renderer = create(
          <Harness
            dataScopeKey="range:week"
            securityScopeKey="tenant-a"
            swrCacheKeyPrefix={prefix}
            fetcher={fetcher}
          />
        );
      });
      expect(fetcher).toHaveBeenCalledTimes(1);

      // Invalidate while cold request is in flight: write token must be rejected so stale
      // pre-mutation data NEVER becomes visible and a fresh forced fetch starts automatically.
      invalidatePriceCaches();
      await act(async () => {
        deferreds[0].resolve({ id: `${prefix}-stale-in-flight` });
        await flushPromises();
      });
      expect(latest?.data).toBeNull();
      expect(fetcher).toHaveBeenCalledTimes(2);

      // Subsequent non-forced refresh deduplicates with the in-flight forced revalidation.
      await act(async () => {
        void latest?.refresh();
        await flushPromises();
      });
      expect(fetcher).toHaveBeenCalledTimes(2);

      await act(async () => {
        deferreds[1].resolve({ id: `${prefix}-fresh` });
        await flushPromises();
      });
      expect(latest?.data).toEqual({ id: `${prefix}-fresh` });

      // Cross-page usage analytics invalidation marks the cached entry stale and triggers refetch.
      invalidateUsageAnalyticsCaches();
      await act(async () => {
        void latest?.refresh();
        await flushPromises();
      });
      expect(fetcher).toHaveBeenCalledTimes(3);
      await act(async () => {
        deferreds[2].resolve({ id: `${prefix}-after-invalidation` });
        await flushPromises();
      });

      // Clearing SWR cache must also force a refetch on non-forced refresh.
      clearSwrCache();
      await act(async () => {
        void latest?.refresh();
        await flushPromises();
      });
      expect(fetcher).toHaveBeenCalledTimes(4);
      await act(async () => {
        deferreds[3].resolve({ id: `${prefix}-after-clear` });
        await flushPromises();
      });

      await act(async () => {
        renderer?.unmount();
        renderer = null;
      });
      latest = null;
    }
  });

  it('sets loading synchronously in useLayoutEffect when unpausing a cold query so no empty pre-skeleton frame paints', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });
    const renderLog: Array<{ loading: boolean; fetchCalls: number }> = [];
    const recordRender = (res: MonitoringAnalyticsQueryResult<TestResponse>) => {
      renderLog.push({ loading: res.loading, fetchCalls: fetcher.mock.calls.length });
    };

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="cold-tab"
          paused
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics:telemetry"
          onRender={recordRender}
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(latest?.loading).toBe(false);
    expect(fetcher).toHaveBeenCalledTimes(0);
    renderLog.length = 0;

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="cold-tab"
          paused={false}
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics:telemetry"
          onRender={recordRender}
          fetcher={fetcher}
        />
      );
    });
    // useLayoutEffect must commit loading=true BEFORE useEffect triggers fetcher (fetchCalls === 0).
    expect(renderLog.some((entry) => entry.loading && entry.fetchCalls === 0)).toBe(true);
    expect(latest?.loading).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);
    await act(async () => {
      deferreds[0].resolve({ id: 'cold-loaded' });
      await flushPromises();
    });
    expect(latest?.loading).toBe(false);
    expect(latest?.data).toEqual({ id: 'cold-loaded' });
  });

  it('synchronously gates data, error, lastRefreshedAt, dataStale, and isTransitioning on the same render when scope revokes', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });
    const renders: Array<MonitoringAnalyticsQueryResult<TestResponse>> = [];

    function SyncHarness(props: {
      securityScopeKey: string;
      dataScopeKey: string;
      request: { tag: string } | null;
    }) {
      const result = useMonitoringAnalyticsQuery<{ tag: string }, TestResponse>({
        swrCacheKeyPrefix: 'monitoring-analytics:sync-revocation',
        request: props.request,
        dataScopeKey: props.dataScopeKey,
        securityScopeKey: props.securityScopeKey,
        keepPreviousData: true,
        fetcher,
      });
      renders.push(result);
      return null;
    }

    await act(async () => {
      renderer = create(
        <SyncHarness securityScopeKey="key-a" dataScopeKey="scope-1" request={{ tag: '1' }} />
      );
      await flushPromises();
    });
    await act(async () => {
      deferreds[0].resolve({ id: 'key-a-data' });
      await flushPromises();
    });
    // Trigger a failing transition on scope-2 so error + stale data + lastRefreshedAt are all populated.
    await act(async () => {
      renderer?.update(
        <SyncHarness securityScopeKey="key-a" dataScopeKey="scope-2" request={{ tag: '2' }} />
      );
      await flushPromises();
    });
    await act(async () => {
      deferreds[1].reject(new Error('transition failed'));
      await flushPromises();
    });
    const beforeRevoke = renders[renders.length - 1];
    expect(beforeRevoke?.data).toEqual({ id: 'key-a-data' });
    expect(beforeRevoke?.error).toBe('transition failed');
    expect(beforeRevoke?.lastRefreshedAt).not.toBeNull();
    expect(beforeRevoke?.dataStale).toBe(true);

    // Revoke security scope: the VERY FIRST render after switching must synchronously gate all fields.
    renders.length = 0;
    await act(async () => {
      renderer?.update(
        <SyncHarness securityScopeKey="key-b" dataScopeKey="scope-2" request={{ tag: '2' }} />
      );
      await flushPromises();
    });
    const firstRenderAfterRevoke = renders[0];
    expect(firstRenderAfterRevoke?.data).toBeNull();
    expect(firstRenderAfterRevoke?.error).toBe('');
    expect(firstRenderAfterRevoke?.lastRefreshedAt).toBeNull();
    expect(firstRenderAfterRevoke?.dataStale).toBe(false);
    expect(firstRenderAfterRevoke?.isTransitioning).toBe(false);

    // Load key-b data, then disable via request=null: first render after disable synchronously gates all fields.
    await act(async () => {
      deferreds[2].resolve({ id: 'key-b-data' });
      await flushPromises();
    });
    renders.length = 0;
    await act(async () => {
      renderer?.update(
        <SyncHarness securityScopeKey="key-b" dataScopeKey="scope-2" request={null} />
      );
      await flushPromises();
    });
    const firstRenderAfterDisable = renders[0];
    expect(firstRenderAfterDisable?.data).toBeNull();
    expect(firstRenderAfterDisable?.error).toBe('');
    expect(firstRenderAfterDisable?.lastRefreshedAt).toBeNull();
    expect(firstRenderAfterDisable?.dataStale).toBe(false);
    expect(firstRenderAfterDisable?.isTransitioning).toBe(false);
  });

  it('settles into a retryable error state instead of loading forever when consecutive invalidations exhaust retries on a cold query', async () => {
    const deferreds: Array<Deferred<TestResponse>> = [];
    const fetcher = vi.fn<HarnessProps['fetcher']>(() => {
      const d = createDeferred<TestResponse>();
      deferreds.push(d);
      return d.promise;
    });

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="cold-exhaust"
          securityScopeKey="tenant-a"
          swrCacheKeyPrefix="monitoring-analytics:cube"
          fetcher={fetcher}
        />
      );
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Invalidate on initial + 3 retries (4 consecutive invalidated responses)
    for (let i = 0; i < 4; i += 1) {
      invalidatePriceCaches();
      await act(async () => {
        deferreds[i].resolve({ id: `stale-${i}` });
        await flushPromises();
      });
    }

    expect(fetcher).toHaveBeenCalledTimes(4);
    expect(latest?.data).toBeNull();
    expect(latest?.loading).toBe(false);
    expect(latest?.error).toContain('invalidated');

    // Manual retry succeeds cleanly
    await act(async () => {
      void latest?.refresh({ force: true });
      await flushPromises();
    });
    expect(fetcher).toHaveBeenCalledTimes(5);
    await act(async () => {
      deferreds[4].resolve({ id: 'recovered' });
      await flushPromises();
    });
    expect(latest?.loading).toBe(false);
    expect(latest?.error).toBe('');
    expect(latest?.data).toEqual({ id: 'recovered' });
  });
});
