import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  clearSwrCache,
  DEFAULT_SWR_STALE_TIME_MS,
  invalidateSwr,
  prefetchSwr,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import {
  useSwrActivity,
  useSwrQuery,
  type SwrPlaceholderStrategy,
  type UseSwrQueryResult,
} from './useSwrQuery';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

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

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

interface ProbeProps<T> {
  scopeKey: string;
  queryKey: string | readonly unknown[];
  fetcher: () => Promise<T>;
  enabled?: boolean;
  staleTimeMs?: number;
  placeholderStrategy?: SwrPlaceholderStrategy;
  silent?: boolean;
  refetchIntervalMs?: number;
  onState: (state: UseSwrQueryResult<T>) => void;
}

function QueryProbe<T>(props: ProbeProps<T>) {
  const result = useSwrQuery({
    scopeKey: props.scopeKey,
    queryKey: props.queryKey,
    fetcher: props.fetcher,
    enabled: props.enabled,
    staleTimeMs: props.staleTimeMs,
    placeholderStrategy: props.placeholderStrategy,
    silent: props.silent,
    refetchIntervalMs: props.refetchIntervalMs,
  });
  props.onState(result);
  return null;
}

function ActivityProbe({ onActivity }: { onActivity: (active: boolean) => void }) {
  onActivity(useSwrActivity());
  return null;
}

describe('useSwrQuery & useSwrActivity', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-23T12:00:00.000Z'));
    clearSwrCache();
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
    clearSwrCache();
    vi.useRealTimers();
  });

  it('tracks non-silent network activity through useSwrActivity and ignores silent prefetch', async () => {
    let active = false;
    const deferred = createDeferred<string>();
    const silentDeferred = createDeferred<string>();

    await act(async () => {
      renderer = create(
        <>
          <ActivityProbe
            onActivity={(next) => {
              active = next;
            }}
          />
          <QueryProbe
            scopeKey="scope-a"
            queryKey={['summary']}
            fetcher={() => deferred.promise}
            onState={() => {}}
          />
        </>
      );
    });

    expect(active).toBe(true);

    await act(async () => {
      deferred.resolve('ok');
      await flushMicrotasks();
    });
    expect(active).toBe(false);

    let prefetchPromise!: Promise<void>;
    await act(async () => {
      prefetchPromise = prefetchSwr('scope-a', ['other'], () => silentDeferred.promise);
    });
    expect(active).toBe(false);

    await act(async () => {
      silentDeferred.resolve('prefetched');
      await prefetchPromise;
    });
    expect(active).toBe(false);
  });

  it('serves fresh cache immediately on mount with zero fetcher calls and avoids loops on inline inputs', async () => {
    writeSwrSnapshot('scope-a', ['usage', { page: 1, range: '24h' }], { rows: [1, 2] });
    const fetcher = vi.fn<() => Promise<{ rows: number[] }>>().mockResolvedValue({ rows: [9] });
    let latest!: UseSwrQueryResult<{ rows: number[] }>;
    let renders = 0;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-a"
          queryKey={['usage', { range: '24h', page: 1 }]}
          fetcher={() => fetcher()}
          onState={(state) => {
            renders += 1;
            latest = state;
          }}
        />
      );
    });

    expect(latest.data).toEqual({ rows: [1, 2] });
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(false);
    expect(latest.isPlaceholderData).toBe(false);
    expect(fetcher).not.toHaveBeenCalled();

    // Rerendering with freshly allocated inline queryKey object and inline fetcher stays stable.
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-a"
          queryKey={['usage', { page: 1, range: '24h' }]}
          fetcher={() => fetcher()}
          onState={(state) => {
            renders += 1;
            latest = state;
          }}
        />
      );
    });
    expect(fetcher).not.toHaveBeenCalled();
    expect(renders).toBeLessThanOrEqual(4);
  });

  it('keeps stale data during mount revalidation and revalidates when invalidateSwr runs while mounted', async () => {
    writeSwrSnapshot('scope-a', ['providers'], ['old']);
    vi.advanceTimersByTime(DEFAULT_SWR_STALE_TIME_MS);

    const mountDeferred = createDeferred<string[]>();
    const invalidatedDeferred = createDeferred<string[]>();
    const fetcher = vi
      .fn<() => Promise<string[]>>()
      .mockImplementationOnce(() => mountDeferred.promise)
      .mockImplementationOnce(() => invalidatedDeferred.promise);
    let latest!: UseSwrQueryResult<string[]>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-a"
          queryKey={['providers']}
          fetcher={fetcher}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });

    expect(latest.data).toEqual(['old']);
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);

    await act(async () => {
      mountDeferred.resolve(['fresh']);
      await flushMicrotasks();
    });
    expect(latest.data).toEqual(['fresh']);
    expect(latest.isFetching).toBe(false);

    await act(async () => {
      invalidateSwr('providers', 'scope-a');
    });
    expect(latest.data).toEqual(['fresh']);
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(2);

    await act(async () => {
      invalidatedDeferred.resolve(['after-invalidate']);
      await flushMicrotasks();
    });
    expect(latest.data).toEqual(['after-invalidate']);
    expect(latest.isFetching).toBe(false);
  });

  it('preserves previous data on sameScope param change and drops immediately on scope change', async () => {
    const first = createDeferred<string>();
    const second = createDeferred<string>();
    const otherScope = createDeferred<string>();
    const states: Array<UseSwrQueryResult<string>> = [];
    let latest!: UseSwrQueryResult<string>;

    const record = (state: UseSwrQueryResult<string>) => {
      states.push(state);
      latest = state;
    };

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="server-1"
          queryKey={['usage', { page: 1 }]}
          fetcher={() => first.promise}
          onState={record}
        />
      );
    });
    expect(states[0]?.isInitialLoading).toBe(true);

    await act(async () => {
      first.resolve('server-1-page-1');
      await flushMicrotasks();
    });
    expect(latest.data).toBe('server-1-page-1');
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.updatedAt).toBe(Date.now());

    // Change queryKey inside same scope -> keeps page 1 as placeholder until page 2 resolves.
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="server-1"
          queryKey={['usage', { page: 2 }]}
          fetcher={() => second.promise}
          onState={record}
        />
      );
    });
    expect(latest.data).toBe('server-1-page-1');
    expect(latest.isPlaceholderData).toBe(true);
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(true);
    expect(latest.updatedAt).toBeNull();

    await act(async () => {
      second.resolve('server-1-page-2');
      await flushMicrotasks();
    });
    expect(latest.data).toBe('server-1-page-2');
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isFetching).toBe(false);

    // Change scopeKey -> immediately drops previous server's data.
    states.length = 0;
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="server-2"
          queryKey={['usage', { page: 2 }]}
          fetcher={() => otherScope.promise}
          onState={record}
        />
      );
    });
    expect(states[0]?.data).toBeUndefined();
    expect(states[0]?.isPlaceholderData).toBe(false);
    expect(states[0]?.isInitialLoading).toBe(true);
    expect(latest.data).toBeUndefined();
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isInitialLoading).toBe(true);
    expect(latest.isFetching).toBe(true);

    await act(async () => {
      otherScope.resolve('server-2-page-2');
      await flushMicrotasks();
    });
    expect(latest.data).toBe('server-2-page-2');
    expect(latest.isInitialLoading).toBe(false);
  });

  it('keeps same-scope data on keepPrevious, blocks cross-scope leakage, and drops immediately on none', async () => {
    writeSwrSnapshot('scope-1', ['list', 1], 'one');
    const sameScopeDeferred = createDeferred<string>();
    const otherScopeDeferred = createDeferred<string>();
    const noneDeferred = createDeferred<string>();
    let latest!: UseSwrQueryResult<string>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['list', 1]}
          placeholderStrategy="keepPrevious"
          fetcher={() => sameScopeDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBe('one');

    // Same scope with different key keeps previous data as placeholder.
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['list', 2]}
          placeholderStrategy="keepPrevious"
          fetcher={() => sameScopeDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBe('one');
    expect(latest.isPlaceholderData).toBe(true);
    expect(latest.isInitialLoading).toBe(false);

    // Different scope never leaks placeholder data even with keepPrevious.
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-2"
          queryKey={['list', 2]}
          placeholderStrategy="keepPrevious"
          fetcher={() => otherScopeDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBeUndefined();
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isInitialLoading).toBe(true);

    await act(async () => {
      otherScopeDeferred.resolve('scope-2-data');
      await flushMicrotasks();
    });
    expect(latest.data).toBe('scope-2-data');
    expect(latest.isPlaceholderData).toBe(false);

    // Strategy "none" drops immediately even inside the same scope.
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-2"
          queryKey={['list', 3]}
          placeholderStrategy="none"
          fetcher={() => noneDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBeUndefined();
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isInitialLoading).toBe(true);

    await act(async () => {
      sameScopeDeferred.resolve('same-done');
      noneDeferred.resolve('none-done');
      await flushMicrotasks();
    });
  });

  it('clears stale placeholder data when a new key fails to load', async () => {
    writeSwrSnapshot('scope-1', ['list', 1], 'page-1');
    const failingDeferred = createDeferred<string>();
    let latest!: UseSwrQueryResult<string>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['list', 1]}
          fetcher={() => failingDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBe('page-1');

    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['list', 2]}
          fetcher={() => failingDeferred.promise}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toBe('page-1');
    expect(latest.isPlaceholderData).toBe(true);

    await act(async () => {
      failingDeferred.reject(new Error('page 2 failed'));
      await flushMicrotasks();
    });
    expect(latest.data).toBeUndefined();
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.error?.message).toBe('page 2 failed');
  });

  it('drops cleared data, re-triggers a fetch, and recovers from isInitialLoading after clearSwrCache while mounted', async () => {
    writeSwrSnapshot('scope-1', ['items'], ['cached']);
    const recoveryDeferred = createDeferred<string[]>();
    const fetcher = vi.fn<() => Promise<string[]>>(() => recoveryDeferred.promise);
    let latest!: UseSwrQueryResult<string[]>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['items']}
          fetcher={fetcher}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.data).toEqual(['cached']);
    expect(fetcher).not.toHaveBeenCalled();

    await act(async () => {
      clearSwrCache('scope-1');
    });
    expect(latest.data).toBeUndefined();
    expect(latest.isPlaceholderData).toBe(false);
    expect(latest.isInitialLoading).toBe(true);
    expect(latest.isFetching).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);

    await act(async () => {
      recoveryDeferred.resolve(['recovered']);
      await flushMicrotasks();
    });
    expect(latest.data).toEqual(['recovered']);
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(false);
  });

  it('does not loop on initial fetch error and supports refresh and enabled toggles', async () => {
    const fetcher = vi
      .fn<() => Promise<string>>()
      .mockRejectedValueOnce(new Error('server error'))
      .mockResolvedValueOnce('recovered');
    let latest!: UseSwrQueryResult<string>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['health']}
          fetcher={fetcher}
          enabled={false}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(latest.isInitialLoading).toBe(false);
    expect(fetcher).not.toHaveBeenCalled();

    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['health']}
          fetcher={fetcher}
          enabled
          onState={(state) => {
            latest = state;
          }}
        />
      );
      await flushMicrotasks();
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(latest.data).toBeUndefined();
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.error?.message).toBe('server error');

    // Manual refresh resolves cleanly and updates cached data.
    let refreshResult: string | undefined;
    await act(async () => {
      refreshResult = await latest.refresh();
    });
    expect(refreshResult).toBe('recovered');
    expect(latest.data).toBe('recovered');
    expect(latest.error).toBeNull();
  });

  it('polls on refetchIntervalMs without overlapping slow requests', async () => {
    const first = createDeferred<number>();
    const second = createDeferred<number>();
    const fetcher = vi
      .fn<() => Promise<number>>()
      .mockImplementationOnce(() => first.promise)
      .mockImplementationOnce(() => second.promise);
    let latest!: UseSwrQueryResult<number>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-1"
          queryKey={['metrics']}
          fetcher={fetcher}
          refetchIntervalMs={5_000}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(fetcher).toHaveBeenCalledTimes(1);

    // Still in-flight when interval fires -> deduped, no second request.
    await act(async () => {
      vi.advanceTimersByTime(5_000);
    });
    expect(fetcher).toHaveBeenCalledTimes(1);

    await act(async () => {
      first.resolve(1);
      await flushMicrotasks();
    });
    expect(latest.data).toBe(1);

    await act(async () => {
      vi.advanceTimersByTime(5_000);
    });
    expect(fetcher).toHaveBeenCalledTimes(2);

    await act(async () => {
      second.resolve(2);
      await flushMicrotasks();
    });
    expect(latest.data).toBe(2);
  });

  it('does not retry in a loop when a failing fetcher clears the SWR cache on 401', async () => {
    const firstAttempt = createDeferred<string>();
    let callCount = 0;
    const fetcher = vi.fn<() => Promise<string>>(async () => {
      callCount += 1;
      if (callCount === 1) {
        try {
          return await firstAttempt.promise;
        } catch (error) {
          clearSwrCache();
          throw error;
        }
      }
      return 'recovered-after-refresh';
    });
    let latest!: UseSwrQueryResult<string>;

    await act(async () => {
      renderer = create(
        <QueryProbe
          scopeKey="scope-auth"
          queryKey={['usage-summary']}
          fetcher={fetcher}
          onState={(state) => {
            latest = state;
          }}
        />
      );
    });
    expect(fetcher).toHaveBeenCalledTimes(1);

    await act(async () => {
      firstAttempt.reject(new Error('Unauthorized'));
      await flushMicrotasks();
      await flushMicrotasks();
    });

    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(latest.data).toBeUndefined();
    expect(latest.isInitialLoading).toBe(false);
    expect(latest.isFetching).toBe(false);
    expect(latest.error?.message).toBe('Unauthorized');

    // Explicit refresh clears the captured error and fetches again cleanly.
    let refreshed: string | undefined;
    await act(async () => {
      refreshed = await latest.refresh();
      await flushMicrotasks();
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(refreshed).toBe('recovered-after-refresh');
    expect(latest.data).toBe('recovered-after-refresh');
    expect(latest.error).toBeNull();
    expect(latest.isInitialLoading).toBe(false);

    // Also handles synchronous clearSwrCache() + rejection without looping.
    const syncFailingFetcher = vi.fn<() => Promise<string>>(() => {
      clearSwrCache();
      return Promise.reject(new Error('Unauthorized'));
    });
    await act(async () => {
      renderer?.update(
        <QueryProbe
          scopeKey="scope-auth"
          queryKey={['usage-summary-sync']}
          fetcher={syncFailingFetcher}
          onState={(state) => {
            latest = state;
          }}
        />
      );
      await flushMicrotasks();
      await flushMicrotasks();
    });
    expect(syncFailingFetcher).toHaveBeenCalledTimes(1);
    expect(latest.error?.message).toBe('Unauthorized');
    expect(latest.isInitialLoading).toBe(false);
  });
});
