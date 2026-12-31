import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  fetchSwr,
  getActiveSwrFetchCount,
  getEmptySwrEntrySnapshot,
  getSwrEntrySnapshotBySerializedKey,
  serializeSwrQueryKey,
  subscribeSwrActivity,
  subscribeSwrEntryBySerializedKey,
} from '@/services/cache/swrCache';

export type SwrPlaceholderStrategy = 'sameScope' | 'keepPrevious' | 'none';

export interface UseSwrQueryOptions<T> {
  scopeKey: string;
  queryKey: string | readonly unknown[];
  fetcher: () => Promise<T>;
  enabled?: boolean;
  staleTimeMs?: number;
  placeholderStrategy?: SwrPlaceholderStrategy;
  silent?: boolean;
  refetchIntervalMs?: number;
}

export interface UseSwrQueryResult<T> {
  data: T | undefined;
  error: Error | null;
  isInitialLoading: boolean;
  isFetching: boolean;
  isPlaceholderData: boolean;
  updatedAt: number | null;
  refresh: (force?: boolean) => Promise<T | undefined>;
}

interface PreviousDataState<T> {
  scopeKey: string;
  serializedQueryKey: string;
  data: T;
  updatedAt: number | null;
}

interface ClearedErrorState {
  targetKey: string;
  error: Error;
}
const getActivitySnapshot = () => getActiveSwrFetchCount() > 0;
const getServerActivitySnapshot = () => false;

export function useSwrActivity(): boolean {
  return useSyncExternalStore(
    subscribeSwrActivity,
    getActivitySnapshot,
    getServerActivitySnapshot
  );
}

export function useSwrQuery<T>(options: UseSwrQueryOptions<T>): UseSwrQueryResult<T> {
  const {
    scopeKey,
    queryKey,
    fetcher,
    enabled = true,
    staleTimeMs = DEFAULT_SWR_STALE_TIME_MS,
    placeholderStrategy = 'sameScope',
    silent = false,
    refetchIntervalMs,
  } = options;

  const serializedQueryKey = serializeSwrQueryKey(queryKey);
  const targetKey = `${scopeKey.length}:${scopeKey}:${serializedQueryKey}`;

  const fetcherRef = useRef(fetcher);
  const queryKeyRef = useRef(queryKey);
  const lastAutoFetchRef = useRef<{ targetKey: string; invalidationVersion: number } | null>(null);
  const activeFetchRef = useRef<{ id: number; targetKey: string } | null>(null);
  const fetchSeqRef = useRef(0);
  const failedAfterClearTargetRef = useRef<string | null>(null);
  const isMountedRef = useRef(false);

  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
      activeFetchRef.current = null;
    };
  }, []);

  useEffect(() => {
    fetcherRef.current = fetcher;
    queryKeyRef.current = queryKey;
  });
  const subscribe = useCallback(
    (listener: () => void) =>
      subscribeSwrEntryBySerializedKey(scopeKey, serializedQueryKey, listener),
    [scopeKey, serializedQueryKey]
  );

  const getSnapshot = useCallback(
    () => getSwrEntrySnapshotBySerializedKey<T>(scopeKey, serializedQueryKey),
    [scopeKey, serializedQueryKey]
  );

  const snapshot = useSyncExternalStore(subscribe, getSnapshot, getEmptySwrEntrySnapshot<T>);

  const [lastResolved, setLastResolved] = useState<PreviousDataState<T> | null>(() =>
    snapshot.hasData
      ? {
          scopeKey,
          serializedQueryKey,
          data: snapshot.data as T,
          updatedAt: snapshot.updatedAt,
        }
      : null
  );
  const [clearedError, setClearedError] = useState<ClearedErrorState | null>(null);
  const [recoveryNonce, setRecoveryNonce] = useState(0);

  if (
    clearedError !== null &&
    (!enabled ||
      snapshot.hasData ||
      snapshot.isFetching ||
      snapshot.error !== null ||
      clearedError.targetKey !== targetKey)
  ) {
    setClearedError(null);
  }

  const activeClearedError =
    enabled &&
    !snapshot.hasData &&
    !snapshot.isFetching &&
    snapshot.error === null &&
    clearedError?.targetKey === targetKey
      ? clearedError.error
      : null;
  const effectiveError = snapshot.error ?? activeClearedError;

  const canUsePlaceholder =
    !snapshot.hasData &&
    !effectiveError &&
    placeholderStrategy !== 'none' &&
    lastResolved !== null &&
    lastResolved.scopeKey === scopeKey &&
    lastResolved.serializedQueryKey !== serializedQueryKey;

  if (
    snapshot.hasData &&
    (lastResolved === null ||
      lastResolved.scopeKey !== scopeKey ||
      lastResolved.serializedQueryKey !== serializedQueryKey ||
      !Object.is(lastResolved.data, snapshot.data) ||
      lastResolved.updatedAt !== snapshot.updatedAt)
  ) {
    setLastResolved({
      scopeKey,
      serializedQueryKey,
      data: snapshot.data as T,
      updatedAt: snapshot.updatedAt,
    });
  } else if (!snapshot.hasData && lastResolved !== null && !canUsePlaceholder) {
    setLastResolved(null);
  }

  const runTrackedFetch = useCallback(
    (fetchOptions: { staleTimeMs: number; forceRefresh: boolean }): Promise<T> => {
      const fetchTargetKey = targetKey;
      const fetchId = ++fetchSeqRef.current;
      activeFetchRef.current = { id: fetchId, targetKey: fetchTargetKey };
      if (failedAfterClearTargetRef.current === fetchTargetKey) {
        failedAfterClearTargetRef.current = null;
      }

      return fetchSwr(scopeKey, queryKeyRef.current, () => fetcherRef.current(), {
        staleTimeMs: fetchOptions.staleTimeMs,
        forceRefresh: fetchOptions.forceRefresh,
        silent,
      }).then(
        (result) => {
          if (activeFetchRef.current?.id === fetchId) {
            activeFetchRef.current = null;
            if (isMountedRef.current) {
              const latest = getSwrEntrySnapshotBySerializedKey<T>(scopeKey, serializedQueryKey);
              if (!latest.hasData && !latest.isFetching && latest.status === 'idle') {
                setRecoveryNonce((count) => count + 1);
              }
            }
          }
          return result;
        },
        (rawError) => {
          const error = rawError instanceof Error ? rawError : new Error(String(rawError));
          if (activeFetchRef.current?.id === fetchId) {
            activeFetchRef.current = null;
            const latest = getSwrEntrySnapshotBySerializedKey<T>(scopeKey, serializedQueryKey);
            if (
              !latest.hasData &&
              !latest.isFetching &&
              latest.status === 'idle' &&
              latest.error === null
            ) {
              failedAfterClearTargetRef.current = fetchTargetKey;
              if (isMountedRef.current) {
                setClearedError({ targetKey: fetchTargetKey, error });
              }
            }
          }
          throw error;
        }
      );
    },
    [scopeKey, serializedQueryKey, silent, targetKey]
  );

  useEffect(() => {
    if (!enabled) {
      lastAutoFetchRef.current = null;
      failedAfterClearTargetRef.current = null;
      activeFetchRef.current = null;
      return;
    }

    if (snapshot.hasData && failedAfterClearTargetRef.current === targetKey) {
      failedAfterClearTargetRef.current = null;
    }

    const prev = lastAutoFetchRef.current;
    const isNewTarget = prev === null || prev.targetKey !== targetKey;
    if (isNewTarget && failedAfterClearTargetRef.current !== null) {
      failedAfterClearTargetRef.current = null;
    }
    const wasInvalidated =
      prev !== null && !isNewTarget && snapshot.invalidationVersion > prev.invalidationVersion;
    if (wasInvalidated && failedAfterClearTargetRef.current === targetKey) {
      failedAfterClearTargetRef.current = null;
    }
    const hasInFlightOwnFetch = activeFetchRef.current?.targetKey === targetKey;
    const hasFailedAfterClear = failedAfterClearTargetRef.current === targetKey;
    const wasCleared =
      !snapshot.hasData &&
      !snapshot.isFetching &&
      snapshot.status === 'idle' &&
      !hasInFlightOwnFetch &&
      !hasFailedAfterClear;

    if (!isNewTarget && !wasInvalidated && !wasCleared) {
      return;
    }

    lastAutoFetchRef.current = {
      targetKey,
      invalidationVersion: snapshot.invalidationVersion,
    };

    if (isNewTarget) {
      const isStale =
        !snapshot.hasData ||
        snapshot.invalidatedAt >= (snapshot.updatedAt ?? -1) ||
        staleTimeMs <= 0 ||
        Date.now() - (snapshot.updatedAt ?? 0) >= staleTimeMs;
      if (!isStale) {
        return;
      }
    }

    void runTrackedFetch({ staleTimeMs, forceRefresh: false }).catch(() => {});
  }, [
    enabled,
    targetKey,
    staleTimeMs,
    recoveryNonce,
    runTrackedFetch,
    snapshot.hasData,
    snapshot.isFetching,
    snapshot.status,
    snapshot.updatedAt,
    snapshot.invalidatedAt,
    snapshot.invalidationVersion,
  ]);

  useEffect(() => {
    if (!enabled || !refetchIntervalMs || refetchIntervalMs <= 0) {
      return;
    }

    const id = setInterval(() => {
      void runTrackedFetch({ staleTimeMs: 0, forceRefresh: false }).catch(() => {});
    }, refetchIntervalMs);

    return () => clearInterval(id);
  }, [enabled, refetchIntervalMs, runTrackedFetch]);

  const refresh = useCallback(
    async (force = true): Promise<T | undefined> => {
      setClearedError((prev) => (prev !== null ? null : prev));
      try {
        return await runTrackedFetch({ staleTimeMs, forceRefresh: force });
      } catch {
        return undefined;
      }
    },
    [runTrackedFetch, staleTimeMs]
  );

  const isPlaceholderData = canUsePlaceholder;
  const data = snapshot.hasData
    ? (snapshot.data as T)
    : isPlaceholderData
      ? lastResolved.data
      : undefined;
  const updatedAt = snapshot.hasData ? snapshot.updatedAt : null;
  const isInitialLoading =
    !snapshot.hasData &&
    !isPlaceholderData &&
    !effectiveError &&
    (snapshot.isFetching || (enabled && snapshot.status === 'idle'));

  return {
    data,
    error: effectiveError,
    isInitialLoading,
    isFetching: snapshot.isFetching,
    isPlaceholderData,
    updatedAt,
    refresh,
  };
}
