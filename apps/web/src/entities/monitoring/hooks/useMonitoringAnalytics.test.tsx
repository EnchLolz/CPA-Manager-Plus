import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  monitoringAnalyticsApi,
  type MonitoringAnalyticsFilters,
  type MonitoringAnalyticsInclude,
  type MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import {
  clearSwrCache,
  getActiveSwrFetchCount,
  invalidateSwr,
} from '@/services/cache/swrCache';
import {
  buildStableAnalyticsCacheKey,
  useMonitoringAnalytics,
  type UseMonitoringAnalyticsReturn,
} from './useMonitoringAnalytics';

const connection = vi.hoisted(() => ({
  apiBase: 'http://cpa.local',
  managementKey: 'admin-key',
  serviceBase: 'http://manager.local',
  available: true,
  managerServiceAvailable: true,
  reason: '' as '' | 'monitoring_disabled' | 'service_not_configured' | 'service_unavailable',
}));
vi.mock('@/hooks/useRequestMonitoringAvailability', () => ({
  useRequestMonitoringAvailability: () => ({
    checking: false,
    available: connection.available,
    managerServiceAvailable: connection.managerServiceAvailable,
    modelPricesAvailable: true,
    serviceBase: connection.serviceBase,
    reason: connection.reason,
  }),
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: { managementKey: string }) => unknown) => selector(connection),
}));

vi.mock('@/services/api/usageService', () => ({
  monitoringAnalyticsApi: {
    getAnalytics: vi.fn(),
  },
}));

const getAnalyticsMock = vi.mocked(monitoringAnalyticsApi.getAnalytics);

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (error: unknown) => void;
}

interface HarnessProps {
  dataScopeKey?: string;
  fromMs?: number | null;
  toMs?: number | null;
  nowMs?: number;
  searchQuery?: string;
  filters?: MonitoringAnalyticsFilters;
  include?: MonitoringAnalyticsInclude;
  allowWhenDisabled?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
  onRender?: (result: UseMonitoringAnalyticsReturn) => void;
}

const flushPromises = async () => {
  await Promise.resolve();
  await Promise.resolve();
};

const createDeferred = <T,>(): Deferred<T> => {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
};

const createResponse = (generatedAtMS: number): MonitoringAnalyticsResponse => ({
  generated_at_ms: generatedAtMS,
  granularity: 'hour',
});

const getExpectedTimeZonePayload = () => {
  const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
  return timeZone ? { time_zone: timeZone } : {};
};

const installDeferredAnalyticsMock = () => {
  const requests: Array<Deferred<MonitoringAnalyticsResponse>> = [];
  getAnalyticsMock.mockImplementation(() => {
    const request = createDeferred<MonitoringAnalyticsResponse>();
    requests.push(request);
    return request.promise;
  });
  return requests;
};

describe('useMonitoringAnalytics', () => {
  let renderer: ReactTestRenderer | null = null;
  let latestResult: UseMonitoringAnalyticsReturn | null = null;

  afterEach(() => {
    renderer?.unmount();
    renderer = null;
    latestResult = null;
    clearSwrCache();
    getAnalyticsMock.mockReset();
    connection.apiBase = 'http://cpa.local';
    connection.managementKey = 'admin-key';
    connection.serviceBase = 'http://manager.local';
    connection.available = true;
    connection.managerServiceAvailable = true;
    connection.reason = '';
  });

  function Harness({
    dataScopeKey = 'today',
    fromMs = 1,
    toMs = 10_000,
    nowMs = toMs ?? undefined,
    searchQuery,
    filters,
    include = { summary: true },
    allowWhenDisabled,
    paused,
    keepPreviousData,
    securityScopeKey,
    onRender,
  }: HarnessProps) {
    const result = useMonitoringAnalytics({
      fromMs,
      toMs,
      nowMs,
      dataScopeKey,
      searchQuery,
      filters,
      include,
      throttleMs: 0,
      allowWhenDisabled,
      paused,
      keepPreviousData,
      securityScopeKey,
    });
    onRender?.(result);
    useEffect(() => {
      latestResult = result;
    }, [result]);
    return null;
  }

  it('does not supersede an in-flight refresh for the same data scope', async () => {
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness nowMs={10_000} />);
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.update(<Harness nowMs={15_000} />);
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      requests[0]?.resolve(createResponse(1));
      await flushPromises();
    });

    await act(async () => {
      renderer?.update(<Harness nowMs={20_000} />);
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
  });

  it.each(['apiBase', 'managementKey', 'serviceBase'] as const)(
    'invalidates prior snapshots and late replies on %s change',
    async (field) => {
      const requests = installDeferredAnalyticsMock();
      await act(async () => {
        renderer = create(<Harness />);
      });
      await act(async () => {
        requests[0].resolve(createResponse(1));
        await flushPromises();
      });
      expect(latestResult?.data?.generated_at_ms).toBe(1);
      let pending!: Promise<void>;
      await act(async () => {
        pending = latestResult!.refresh();
      });
      connection[field] = 'changed';
      await act(async () => {
        renderer?.update(<Harness />);
      });
      expect(latestResult?.data).toBeNull();
      await act(async () => {
        requests[1].resolve(createResponse(2));
        await pending;
      });
      expect(latestResult?.data).toBeNull();
      await act(async () => {
        requests[2].resolve(createResponse(3));
        await flushPromises();
      });
      expect(latestResult?.data?.generated_at_ms).toBe(3);
    }
  );

  it('starts a new request when the analytics scope changes', async () => {
    installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:today" />);
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="search:error|range:7d|model:gpt-5"
          fromMs={2}
          toMs={20_000}
          nowMs={20_000}
          searchQuery=" error "
          filters={{ models: ['gpt-5'] }}
          include={{ summary: true, granularity: 'day' }}
        />
      );
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
    expect((getAnalyticsMock.mock.calls[0]?.[3] as AbortSignal | undefined)?.aborted).toBe(true);
    expect(getAnalyticsMock.mock.calls[1]?.[2]).toEqual({
      from_ms: 2,
      to_ms: 20_000,
      ...getExpectedTimeZonePayload(),
      now_ms: 20_000,
      search_query: 'error',
      filters: { models: ['gpt-5'] },
      include: { summary: true, granularity: 'day' },
    });
  });

  it('allows a root events page refresh to supersede in-flight pagination', async () => {
    const requests = installDeferredAnalyticsMock();
    const scopeKey = 'range:today';

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey={scopeKey}
          include={{
            summary: true,
            events_page: { limit: 500, before_ms: 12_345, before_id: 99 },
          }}
        />
      );
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey={scopeKey}
          nowMs={15_000}
          include={{
            summary: true,
            events_page: { limit: 500, before_ms: null, before_id: null },
          }}
        />
      );
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
    expect(getAnalyticsMock.mock.calls[0]?.[2].include?.events_page).toEqual({
      limit: 500,
      before_ms: 12_345,
      before_id: 99,
    });
    expect(getAnalyticsMock.mock.calls[1]?.[2].include?.events_page).toEqual({
      limit: 500,
      before_ms: null,
      before_id: null,
    });

    await act(async () => {
      requests[1]?.resolve(createResponse(2));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(2);

    await act(async () => {
      requests[0]?.resolve(createResponse(1));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(2);
  });

  it('ignores stale responses that resolve after a newer scope', async () => {
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:today" />);
    });

    await act(async () => {
      renderer?.update(<Harness dataScopeKey="range:7d" fromMs={2} toMs={20_000} />);
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);

    await act(async () => {
      requests[1]?.resolve(createResponse(2));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(2);

    await act(async () => {
      requests[0]?.resolve(createResponse(1));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(2);
  });

  it('clears in-flight state after a failed request and allows retry', async () => {
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:today" />);
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      requests[0]?.reject(new Error('network failed'));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.error).toBe('network failed');

    await act(async () => {
      void latestResult?.refresh({ force: true });
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
    expect(latestResult?.loading).toBe(true);
    expect(latestResult?.error).toBe('');

    await act(async () => {
      requests[1]?.resolve(createResponse(2));
      await flushPromises();
    });

    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(2);
  });

  it('reads historical analytics when monitoring is disabled only if allowWhenDisabled is enabled', async () => {
    connection.available = false;
    connection.managerServiceAvailable = true;
    connection.reason = 'monitoring_disabled';
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:paused-default" />);
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(0);
    expect(latestResult?.enabled).toBe(false);
    expect(latestResult?.unavailableReason).toBe('monitoring_disabled');

    await act(async () => {
      renderer?.update(<Harness dataScopeKey="range:paused-history" allowWhenDisabled />);
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(latestResult?.enabled).toBe(true);
    expect(latestResult?.unavailableReason).toBe('monitoring_disabled');

    await act(async () => {
      requests[0]?.resolve(createResponse(99));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(99);
  });

  it('hits fresh SWR cache immediately on remount with rolling nowMs/fromMs/toMs and same dataScopeKey', async () => {
    const requests = installDeferredAnalyticsMock();
    const getLatestResult = (): UseMonitoringAnalyticsReturn | null => latestResult;
    const unmountHarness = async () => {
      await act(async () => {
        renderer?.unmount();
        renderer = null;
      });
      latestResult = null;
    };

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:24h|tab:overview"
          fromMs={1_000}
          toMs={10_000}
          nowMs={10_000}
          filters={{ models: ['gpt-5'] }}
          include={{ summary: true, granularity: 'hour' }}
        />
      );
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(getActiveSwrFetchCount()).toBe(1);

    await act(async () => {
      requests[0]?.resolve(createResponse(42));
      await flushPromises();
    });

    expect(getActiveSwrFetchCount()).toBe(0);
    expect(getLatestResult()?.loading).toBe(false);
    expect(getLatestResult()?.data?.generated_at_ms).toBe(42);

    await unmountHarness();

    // Remount within staleTimeMs with rolled window timestamps and a new nowMs.
    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:24h|tab:overview"
          fromMs={6_000}
          toMs={15_000}
          nowMs={15_000}
          filters={{ models: ['gpt-5'] }}
          include={{ summary: true, granularity: 'hour' }}
        />
      );
      await flushPromises();
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(getLatestResult()?.loading).toBe(false);
    expect(getLatestResult()?.data?.generated_at_ms).toBe(42);

    // Once invalidated, remounting serves cached data and revalidates with the live request timestamps.
    invalidateSwr('monitoring-analytics');
    await unmountHarness();

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:24h|tab:overview"
          fromMs={11_000}
          toMs={20_000}
          nowMs={20_000}
          filters={{ models: ['gpt-5'] }}
          include={{ summary: true, granularity: 'hour' }}
        />
      );
    });

    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
    expect(getActiveSwrFetchCount()).toBe(1);
    expect(getLatestResult()?.data?.generated_at_ms).toBe(42);
    expect(getAnalyticsMock.mock.calls[1]?.[2]).toMatchObject({
      from_ms: 11_000,
      to_ms: 20_000,
      now_ms: 20_000,
    });

    await act(async () => {
      requests[1]?.resolve(createResponse(84));
      await flushPromises();
    });

    expect(getActiveSwrFetchCount()).toBe(0);
    expect(getLatestResult()?.data?.generated_at_ms).toBe(84);
  });

  it('strips only now_ms when dataScopeKey is absent and keeps non-timestamp request options', () => {
    const keyA = buildStableAnalyticsCacheKey(
      {
        from_ms: 1_000,
        to_ms: 10_000,
        now_ms: 10_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'hour' },
      },
      undefined
    );
    const keyB = buildStableAnalyticsCacheKey(
      {
        from_ms: 1_000,
        to_ms: 10_000,
        now_ms: 25_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'hour' },
      },
      undefined
    );
    const keyDifferentBounds = buildStableAnalyticsCacheKey(
      {
        from_ms: 2_000,
        to_ms: 11_000,
        now_ms: 25_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'hour' },
      },
      undefined
    );
    const keyDifferentOption = buildStableAnalyticsCacheKey(
      {
        from_ms: 1_000,
        to_ms: 10_000,
        now_ms: 10_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'day' },
      },
      'range:24h'
    );
    const keyScopedA = buildStableAnalyticsCacheKey(
      {
        from_ms: 1_000,
        to_ms: 10_000,
        now_ms: 10_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'hour' },
      },
      'range:24h'
    );
    const keyScopedB = buildStableAnalyticsCacheKey(
      {
        from_ms: 6_000,
        to_ms: 15_000,
        now_ms: 15_000,
        filters: { models: ['gpt-5'] },
        include: { summary: true, granularity: 'hour' },
      },
      'range:24h'
    );

    expect(keyA).toBe(keyB);
    expect(keyA).not.toBe(keyDifferentBounds);
    expect(keyScopedA).toBe(keyScopedB);
    expect(keyScopedA).not.toBe(keyDifferentOption);
  });

  it('preserves warm cached data while paused, aborts in-flight requests, and resumes cleanly', async () => {
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:pause-test" />);
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      requests[0]?.resolve(createResponse(1));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(1);
    expect(latestResult?.loading).toBe(false);

    // Pausing preserves warm data and fires no fetches; unpausing on same fresh scope skips refetch.
    await act(async () => {
      renderer?.update(<Harness dataScopeKey="range:pause-test" paused />);
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(1);
    expect(latestResult?.loading).toBe(false);
    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer?.update(<Harness dataScopeKey="range:pause-test" paused={false} />);
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);
    expect(latestResult?.data?.generated_at_ms).toBe(1);

    // Start a new scope request, then pause mid-flight: aborts in-flight and preserves prior warm data.
    await act(async () => {
      renderer?.update(
        <Harness dataScopeKey="range:pause-test-2" fromMs={2} toMs={20_000} paused={false} keepPreviousData />
      );
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);
    const secondSignal = getAnalyticsMock.mock.calls[1]?.[3] as AbortSignal | undefined;
    expect(secondSignal?.aborted).toBe(false);

    await act(async () => {
      renderer?.update(
        <Harness dataScopeKey="range:pause-test-2" fromMs={2} toMs={20_000} paused keepPreviousData />
      );
      await flushPromises();
    });
    expect(secondSignal?.aborted).toBe(true);
    expect(latestResult?.loading).toBe(false);
    expect(latestResult?.data?.generated_at_ms).toBe(1);

    // Scope changes while paused do not fetch until resumed.
    await act(async () => {
      renderer?.update(
        <Harness dataScopeKey="range:pause-test-3" fromMs={3} toMs={30_000} paused keepPreviousData />
      );
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);

    await act(async () => {
      renderer?.update(
        <Harness dataScopeKey="range:pause-test-3" fromMs={3} toMs={30_000} paused={false} keepPreviousData />
      );
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(3);

    await act(async () => {
      requests[2]?.resolve(createResponse(3));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(3);
    expect(latestResult?.loading).toBe(false);

    // Connection scope changes while paused still clear data immediately and stay idle until resumed.
    connection.managementKey = 'rotated-key';
    await act(async () => {
      renderer?.update(
        <Harness dataScopeKey="range:pause-test-3" fromMs={3} toMs={30_000} paused keepPreviousData />
      );
      await flushPromises();
    });
    expect(latestResult?.data).toBeNull();
    expect(latestResult?.loading).toBe(false);
    expect(getAnalyticsMock).toHaveBeenCalledTimes(3);
  });

  it('discards invalidated in-flight SWR responses without publishing stale data and automatically triggers a forced revalidation', async () => {
    const requests = installDeferredAnalyticsMock();

    await act(async () => {
      renderer = create(<Harness dataScopeKey="range:inv-race" fromMs={1} toMs={10_000} />);
      await flushPromises();
    });
    expect(getAnalyticsMock).toHaveBeenCalledTimes(1);

    // Invalidate SWR cache while request 0 is in flight.
    invalidateSwr('monitoring-analytics');

    await act(async () => {
      requests[0]?.resolve(createResponse(111));
      await flushPromises();
    });
    // Stale pre-invalidation response MUST NEVER become visible, and a fresh fetch must start automatically.
    expect(latestResult?.data).toBeNull();
    expect(getAnalyticsMock).toHaveBeenCalledTimes(2);

    await act(async () => {
      requests[1]?.resolve(createResponse(222));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(222);
    expect(latestResult?.loading).toBe(false);
  });

  it('synchronously gates data, error, lastRefreshedAt, dataStale, and isTransitioning on scope revocation and exposes Rhythm keepPreviousData transitions', async () => {
    const requests = installDeferredAnalyticsMock();
    const renders: UseMonitoringAnalyticsReturn[] = [];

    await act(async () => {
      renderer = create(
        <Harness
          dataScopeKey="range:rhythm-1"
          securityScopeKey="key-a"
          fromMs={1}
          toMs={10_000}
          keepPreviousData
          onRender={(r) => renders.push(r)}
        />
      );
      await flushPromises();
    });
    await act(async () => {
      requests[0]?.resolve(createResponse(10));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(10);
    expect(latestResult?.dataStale).toBe(false);
    expect(latestResult?.isTransitioning).toBe(false);

    // Warm transition on same security scope keeps previous data with dataStale=true and isTransitioning=true.
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:rhythm-2"
          securityScopeKey="key-a"
          fromMs={2}
          toMs={20_000}
          keepPreviousData
          onRender={(r) => renders.push(r)}
        />
      );
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(10);
    expect(latestResult?.dataStale).toBe(true);
    expect(latestResult?.isTransitioning).toBe(true);

    // If transition fails, dataStale stays true while stale snapshot remains visible and error is surfaced.
    await act(async () => {
      requests[1]?.reject(new Error('rhythm refresh failed'));
      await flushPromises();
    });
    expect(latestResult?.data?.generated_at_ms).toBe(10);
    expect(latestResult?.error).toBe('rhythm refresh failed');
    expect(latestResult?.dataStale).toBe(true);
    expect(latestResult?.isTransitioning).toBe(false);

    // Revoking security scope synchronously clears data, error, lastRefreshedAt, dataStale, isTransitioning on the VERY FIRST render.
    renders.length = 0;
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:rhythm-2"
          securityScopeKey="key-b"
          fromMs={2}
          toMs={20_000}
          keepPreviousData
          onRender={(r) => renders.push(r)}
        />
      );
      await flushPromises();
    });
    expect(renders[0]?.data).toBeNull();
    expect(renders[0]?.error).toBe('');
    expect(renders[0]?.lastRefreshedAt).toBeNull();
    expect(renders[0]?.dataStale).toBe(false);
    expect(renders[0]?.isTransitioning).toBe(false);

    // Load key-b, then revoke via enabled=false (fromMs=undefined): synchronously gates on first render.
    await act(async () => {
      requests[2]?.resolve(createResponse(20));
      await flushPromises();
    });
    renders.length = 0;
    await act(async () => {
      renderer?.update(
        <Harness
          dataScopeKey="range:rhythm-2"
          securityScopeKey="key-b"
          fromMs={null}
          toMs={null}
          keepPreviousData
          onRender={(r) => renders.push(r)}
        />
      );
      await flushPromises();
    });
    expect(renders[0]?.data).toBeNull();
    expect(renders[0]?.error).toBe('');
    expect(renders[0]?.lastRefreshedAt).toBeNull();
    expect(renders[0]?.dataStale).toBe(false);
    expect(renders[0]?.isTransitioning).toBe(false);
  });
});
