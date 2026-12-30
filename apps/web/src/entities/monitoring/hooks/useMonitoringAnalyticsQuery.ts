import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import {
  useRequestMonitoringAvailability,
  type RequestMonitoringUnavailableReason,
} from '@/hooks/useRequestMonitoringAvailability';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  isSwrWriteTokenValid,
  readSwrSnapshot,
  serializeSwrQueryKey,
  trackSwrActivity,
  writeSwrSnapshot,
  type SwrWriteToken,
} from '@/services/cache/swrCache';
import { useAuthStore } from '@/stores';

export interface MonitoringAnalyticsQueryOptions<TReq, TRes> {
  request: TReq | null;
  dataScopeKey: string;
  fetcher: (
    base: string,
    managementKey: string | undefined,
    request: TReq,
    signal?: AbortSignal
  ) => Promise<TRes>;
  enabled?: boolean;
  allowWhenDisabled?: boolean;
  allowStoredData?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
  swrCacheKeyPrefix?: string;
}

export interface MonitoringAnalyticsQueryRefreshOptions {
  force?: boolean;
  skipIfFresh?: boolean;
}

export interface MonitoringAnalyticsQueryResult<TRes> {
  enabled: boolean;
  loading: boolean;
  error: string;
  data: TRes | null;
  dataStale: boolean;
  isTransitioning: boolean;
  lastRefreshedAt: Date | null;
  serviceBase: string;
  unavailableReason: RequestMonitoringUnavailableReason | '';
  refresh: (options?: MonitoringAnalyticsQueryRefreshOptions) => Promise<void>;
}
const MAX_SWR_INVALIDATION_RETRIES = 3;

export function useMonitoringAnalyticsQuery<TReq, TRes>({
  request,
  dataScopeKey,
  fetcher,
  enabled: callerEnabled = true,
  allowWhenDisabled = false,
  allowStoredData = false,
  paused = false,
  keepPreviousData = false,
  securityScopeKey = '',
  swrCacheKeyPrefix,
}: MonitoringAnalyticsQueryOptions<TReq, TRes>): MonitoringAnalyticsQueryResult<TRes> {
  const managementKey = useAuthStore((state) => state.managementKey);
  const apiBase = useAuthStore((state) => state.apiBase);
  const availability = useRequestMonitoringAvailability();
  const serviceBase = availability.serviceBase;
  const analyticsReadable =
    availability.available ||
    (availability.managerServiceAvailable &&
      (allowStoredData || (allowWhenDisabled && availability.reason === 'monitoring_disabled')));
  const enabled = Boolean(callerEnabled && analyticsReadable && serviceBase && request);
  const connectionScope = JSON.stringify([apiBase, serviceBase, managementKey]);
  const swrScopeKey = useMemo(
    () => buildSwrScopeKey([apiBase, serviceBase, managementKey, securityScopeKey]),
    [apiBase, managementKey, securityScopeKey, serviceBase]
  );
  const swrQueryKey = useMemo(
    () =>
      swrCacheKeyPrefix && dataScopeKey
        ? ([swrCacheKeyPrefix, dataScopeKey] as const)
        : null,
    [dataScopeKey, swrCacheKeyPrefix]
  );
  const swrQueryKeySerialized = useMemo(
    () => (swrQueryKey ? serializeSwrQueryKey(swrQueryKey) : ''),
    [swrQueryKey]
  );
  const requestKey = useMemo(() => (request ? JSON.stringify(request) : ''), [request]);
  const initialSnapshot =
    enabled && swrQueryKey ? readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey) : null;

  const [data, setData] = useState<TRes | null>(() => initialSnapshot?.data ?? null);
  const [dataScopeStateKey, setDataScopeStateKey] = useState(() =>
    initialSnapshot ? dataScopeKey : ''
  );
  const [securityScopeStateKey, setSecurityScopeStateKey] = useState(() =>
    initialSnapshot ? securityScopeKey : ''
  );
  const [connectionScopeStateKey, setConnectionScopeStateKey] = useState(() =>
    initialSnapshot ? connectionScope : ''
  );
  const [loading, setLoading] = useState(() => Boolean(enabled && !paused && !initialSnapshot));
  const [errorState, setErrorState] = useState<{
    message: string;
    connectionScope: string;
    securityScopeKey: string;
  }>(() => ({
    message: '',
    connectionScope,
    securityScopeKey,
  }));
  const [lastRefreshedAt, setLastRefreshedAt] = useState<Date | null>(() =>
    initialSnapshot ? new Date(initialSnapshot.updatedAt) : null
  );
  const requestIdRef = useRef(0);
  const inFlightScopeRef = useRef('');
  const inFlightRequestKeyRef = useRef('');
  const inFlightIdRef = useRef(0);
  const inFlightWriteTokenRef = useRef<SwrWriteToken | undefined>(undefined);
  const abortControllerRef = useRef<AbortController | null>(null);
  const lastFetchedScopeRef = useRef('');
  const lastFetchedRequestKeyRef = useRef('');
  const connectionScopeRef = useRef(connectionScope);
  connectionScopeRef.current = connectionScope;
  const securityScopeKeyRef = useRef(securityScopeKey);
  securityScopeKeyRef.current = securityScopeKey;
  const mountedRef = useRef(true);
  const enabledRef = useRef(enabled);
  enabledRef.current = enabled;
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const invalidationRetryCountRef = useRef(0);
  const refreshRef = useRef<(options?: MonitoringAnalyticsQueryRefreshOptions) => Promise<void>>(
    async () => undefined
  );
  const prevConnectionScopeRef = useRef(connectionScope);
  const prevSecurityScopeKeyRef = useRef(securityScopeKey);
  const prevDataScopeKeyRef = useRef(dataScopeKey);
  const prevSwrQueryKeySerializedRef = useRef(swrQueryKeySerialized);
  const prevEnabledRef = useRef(enabled);
  const prevPausedRef = useRef(paused);
  const lastEffectIdentityRef = useRef<{
    connectionScope: string;
    securityScopeKey: string;
    dataScopeKey: string;
    requestKey: string;
  } | null>(null);
  const clearQueryState = useCallback(
    (clearError: boolean) => {
      requestIdRef.current += 1;
      abortControllerRef.current?.abort();
      abortControllerRef.current = null;
      inFlightScopeRef.current = '';
      inFlightRequestKeyRef.current = '';
      inFlightIdRef.current = 0;
      inFlightWriteTokenRef.current = undefined;
      lastFetchedScopeRef.current = '';
      lastFetchedRequestKeyRef.current = '';
      invalidationRetryCountRef.current = 0;
      setData(null);
      setDataScopeStateKey('');
      setSecurityScopeStateKey('');
      setConnectionScopeStateKey('');
      setLastRefreshedAt(null);
      setLoading(false);
      if (clearError) {
        setErrorState({ message: '', connectionScope, securityScopeKey });
      }
    },
    [connectionScope, securityScopeKey]
  );

  const abortInFlight = useCallback(() => {
    abortControllerRef.current?.abort();
    abortControllerRef.current = null;
    if (inFlightIdRef.current !== 0) {
      requestIdRef.current += 1;
      inFlightScopeRef.current = '';
      inFlightRequestKeyRef.current = '';
      inFlightIdRef.current = 0;
      inFlightWriteTokenRef.current = undefined;
    }
    setLoading(false);
  }, []);

  useLayoutEffect(() => {
    if (
      prevConnectionScopeRef.current !== connectionScope ||
      prevSecurityScopeKeyRef.current !== securityScopeKey
    ) {
      prevConnectionScopeRef.current = connectionScope;
      prevSecurityScopeKeyRef.current = securityScopeKey;
      prevDataScopeKeyRef.current = dataScopeKey;
      prevSwrQueryKeySerializedRef.current = swrQueryKeySerialized;
      prevEnabledRef.current = enabled;
      prevPausedRef.current = paused;
      lastEffectIdentityRef.current = null;
      requestIdRef.current += 1;
      abortControllerRef.current?.abort();
      abortControllerRef.current = null;
      inFlightScopeRef.current = '';
      inFlightRequestKeyRef.current = '';
      inFlightIdRef.current = 0;
      inFlightWriteTokenRef.current = undefined;
      lastFetchedScopeRef.current = '';
      lastFetchedRequestKeyRef.current = '';
      invalidationRetryCountRef.current = 0;

      const snapshot =
        enabled && swrQueryKey ? readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey) : null;
      if (snapshot) {
        setData(snapshot.data);
        setDataScopeStateKey(dataScopeKey);
        setSecurityScopeStateKey(securityScopeKey);
        setConnectionScopeStateKey(connectionScope);
        setLastRefreshedAt(new Date(snapshot.updatedAt));
        setLoading(false);
        setErrorState({ message: '', connectionScope, securityScopeKey });
      } else {
        setData(null);
        setDataScopeStateKey('');
        setSecurityScopeStateKey('');
        setConnectionScopeStateKey('');
        setLastRefreshedAt(null);
        setLoading(Boolean(enabled && !paused));
        setErrorState({ message: '', connectionScope, securityScopeKey });
      }
    }
    return () => {
      requestIdRef.current += 1;
    };
    // Intentionally keyed on connectionScope and securityScopeKey so same-scope
    // filter/timestamp changes do not invalidate in-flight requestIdRef.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connectionScope, securityScopeKey]);

  useLayoutEffect(() => {
    if (enabled) return;
    lastEffectIdentityRef.current = null;
    clearQueryState(true);
  }, [clearQueryState, enabled]);

  useLayoutEffect(() => {
    const dataScopeChanged = prevDataScopeKeyRef.current !== dataScopeKey;
    const queryKeyChanged = prevSwrQueryKeySerializedRef.current !== swrQueryKeySerialized;
    const enabledBecameTrue = !prevEnabledRef.current && enabled;
    const pausedBecameFalse = prevPausedRef.current && !paused;
    prevDataScopeKeyRef.current = dataScopeKey;
    prevSwrQueryKeySerializedRef.current = swrQueryKeySerialized;
    prevEnabledRef.current = enabled;
    prevPausedRef.current = paused;

    if (!dataScopeChanged && !queryKeyChanged && !enabledBecameTrue && !pausedBecameFalse) {
      return;
    }
    if (!enabled) {
      return;
    }
    if (dataScopeChanged || queryKeyChanged) {
      invalidationRetryCountRef.current = 0;
    }

    const snapshot = swrQueryKey ? readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey) : null;
    if (snapshot) {
      if (inFlightScopeRef.current && inFlightScopeRef.current !== dataScopeKey) {
        abortInFlight();
      }
      setData(snapshot.data);
      setDataScopeStateKey(dataScopeKey);
      setSecurityScopeStateKey(securityScopeKey);
      setConnectionScopeStateKey(connectionScope);
      setLastRefreshedAt(new Date(snapshot.updatedAt));
      setErrorState({ message: '', connectionScope, securityScopeKey });
      setLoading(false);
    } else if (
      (enabledBecameTrue || pausedBecameFalse) &&
      !paused &&
      lastFetchedScopeRef.current !== dataScopeKey
    ) {
      setLoading(true);
    }
  }, [
    abortInFlight,
    connectionScope,
    dataScopeKey,
    enabled,
    paused,
    securityScopeKey,
    swrQueryKey,
    swrQueryKeySerialized,
    swrScopeKey,
  ]);

  const refresh = useCallback(
    async (options: MonitoringAnalyticsQueryRefreshOptions = {}) => {
      if (
        connectionScopeRef.current !== connectionScope ||
        securityScopeKeyRef.current !== securityScopeKey
      ) {
        return;
      }
      if (!enabled || !request || !serviceBase) {
        clearQueryState(true);
        return;
      }
      if (paused) {
        abortInFlight();
        return;
      }

      if (!options.force && options.skipIfFresh === true && swrQueryKey) {
        const snapshot = readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey);
        if (snapshot && !snapshot.isStale) {
          abortControllerRef.current?.abort();
          abortControllerRef.current = null;
          requestIdRef.current += 1;
          inFlightScopeRef.current = '';
          inFlightRequestKeyRef.current = '';
          inFlightIdRef.current = 0;
          inFlightWriteTokenRef.current = undefined;
          lastFetchedScopeRef.current = dataScopeKey;
          lastFetchedRequestKeyRef.current = requestKey;
          setData((prev) => (Object.is(prev, snapshot.data) ? prev : snapshot.data));
          setDataScopeStateKey((prev) => (prev === dataScopeKey ? prev : dataScopeKey));
          setSecurityScopeStateKey((prev) =>
            prev === securityScopeKey ? prev : securityScopeKey
          );
          setConnectionScopeStateKey((prev) =>
            prev === connectionScope ? prev : connectionScope
          );
          setLastRefreshedAt((prev) =>
            prev?.getTime() === snapshot.updatedAt ? prev : new Date(snapshot.updatedAt)
          );
          setErrorState({ message: '', connectionScope, securityScopeKey });
          setLoading(false);
          return;
        }
      }

      const inFlightWriteTokenValid =
        !inFlightWriteTokenRef.current || isSwrWriteTokenValid(inFlightWriteTokenRef.current);
      if (
        inFlightScopeRef.current === dataScopeKey &&
        inFlightRequestKeyRef.current === requestKey &&
        inFlightWriteTokenValid
      ) {
        return;
      }
      if (
        !options.force &&
        lastFetchedScopeRef.current === dataScopeKey &&
        lastFetchedRequestKeyRef.current === requestKey
      ) {
        const snapshot = swrQueryKey ? readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey) : null;
        if (!swrQueryKey || (snapshot && !snapshot.isStale)) {
          setErrorState({ message: '', connectionScope, securityScopeKey });
          setLoading(false);
          return;
        }
      }

      const requestId = requestIdRef.current + 1;
      abortControllerRef.current?.abort();
      const controller = new AbortController();
      abortControllerRef.current = controller;
      requestIdRef.current = requestId;
      inFlightScopeRef.current = dataScopeKey;
      inFlightRequestKeyRef.current = requestKey;
      inFlightIdRef.current = requestId;
      const swrWriteToken = swrQueryKey
        ? captureSwrWriteToken(swrScopeKey, swrQueryKey)
        : undefined;
      inFlightWriteTokenRef.current = swrWriteToken;
      setLoading(true);
      setErrorState({ message: '', connectionScope, securityScopeKey });

      try {
        const response = await trackSwrActivity(
          fetcher(serviceBase, managementKey, request, controller.signal)
        );
        if (
          requestIdRef.current !== requestId ||
          connectionScopeRef.current !== connectionScope ||
          securityScopeKeyRef.current !== securityScopeKey
        ) {
          return;
        }
        if (swrWriteToken && !isSwrWriteTokenValid(swrWriteToken)) {
          if (inFlightIdRef.current === requestId) {
            inFlightScopeRef.current = '';
            inFlightRequestKeyRef.current = '';
            inFlightIdRef.current = 0;
            inFlightWriteTokenRef.current = undefined;
          }
          if (abortControllerRef.current === controller) {
            abortControllerRef.current = null;
          }
          if (
            mountedRef.current &&
            enabledRef.current &&
            !pausedRef.current &&
            invalidationRetryCountRef.current < MAX_SWR_INVALIDATION_RETRIES
          ) {
            invalidationRetryCountRef.current += 1;
            void refreshRef.current({ force: true });
          } else if (mountedRef.current) {
            invalidationRetryCountRef.current = 0;
            setErrorState({
              message: 'Analytics refresh was repeatedly invalidated. Please retry.',
              connectionScope,
              securityScopeKey,
            });
            setLoading(false);
          }
          return;
        }
        invalidationRetryCountRef.current = 0;
        if (swrQueryKey) {
          writeSwrSnapshot(swrScopeKey, swrQueryKey, response, swrWriteToken);
        }
        lastFetchedScopeRef.current = dataScopeKey;
        lastFetchedRequestKeyRef.current = requestKey;
        setData(response);
        setDataScopeStateKey(dataScopeKey);
        setSecurityScopeStateKey(securityScopeKey);
        setConnectionScopeStateKey(connectionScope);
        setLastRefreshedAt(new Date());
      } catch (err) {
        if (controller.signal.aborted) return;
        if (
          requestIdRef.current !== requestId ||
          connectionScopeRef.current !== connectionScope ||
          securityScopeKeyRef.current !== securityScopeKey
        ) {
          return;
        }
        invalidationRetryCountRef.current = 0;
        setErrorState({
          message: err instanceof Error ? err.message : String(err),
          connectionScope,
          securityScopeKey,
        });
      } finally {
        if (inFlightIdRef.current === requestId) {
          inFlightScopeRef.current = '';
          inFlightRequestKeyRef.current = '';
          inFlightIdRef.current = 0;
          inFlightWriteTokenRef.current = undefined;
        }
        if (abortControllerRef.current === controller) {
          abortControllerRef.current = null;
        }
        if (requestIdRef.current === requestId) {
          setLoading(false);
        }
      }
    },
    [
      abortInFlight,
      clearQueryState,
      connectionScope,
      dataScopeKey,
      enabled,
      fetcher,
      managementKey,
      paused,
      request,
      requestKey,
      securityScopeKey,
      serviceBase,
      swrQueryKey,
      swrScopeKey,
    ]
  );
  refreshRef.current = refresh;

  useEffect(() => {
    if (!enabled) {
      lastEffectIdentityRef.current = null;
      void refresh();
      return;
    }
    if (paused) {
      abortInFlight();
      return;
    }
    if (availability.checking) return;
    const previous = lastEffectIdentityRef.current;
    const isSameScopeTimestampUpdate = Boolean(
      previous &&
        previous.connectionScope === connectionScope &&
        previous.securityScopeKey === securityScopeKey &&
        previous.dataScopeKey === dataScopeKey &&
        previous.requestKey !== requestKey
    );
    lastEffectIdentityRef.current = {
      connectionScope,
      securityScopeKey,
      dataScopeKey,
      requestKey,
    };
    void refresh(isSameScopeTimestampUpdate ? {} : { skipIfFresh: true });
  }, [
    abortInFlight,
    availability.checking,
    connectionScope,
    dataScopeKey,
    enabled,
    paused,
    refresh,
    requestKey,
    securityScopeKey,
  ]);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      abortControllerRef.current?.abort();
      abortControllerRef.current = null;
    };
  }, []);

  const resetPending =
    !enabled ||
    securityScopeStateKey !== securityScopeKey ||
    connectionScopeStateKey !== connectionScope;
  const hasScopeMismatch = Boolean(dataScopeKey && data && dataScopeStateKey !== dataScopeKey);
  const dataStale = !resetPending && hasScopeMismatch;
  const scopedData = resetPending
    ? null
    : dataScopeStateKey === dataScopeKey
      ? data
      : keepPreviousData
        ? data
        : null;
  const scopedError =
    enabled &&
    errorState.connectionScope === connectionScope &&
    errorState.securityScopeKey === securityScopeKey
      ? errorState.message
      : '';
  const scopedLastRefreshedAt = resetPending ? null : lastRefreshedAt;
  const isTransitioning = Boolean(
    keepPreviousData && !resetPending && loading && data && dataScopeStateKey !== dataScopeKey
  );
  const pendingColdStart = Boolean(
    enabled &&
      !paused &&
      dataScopeKey &&
      !scopedData &&
      !scopedError &&
      lastFetchedScopeRef.current !== dataScopeKey &&
      !(swrQueryKey && readSwrSnapshot<TRes>(swrScopeKey, swrQueryKey))
  );

  return useMemo(
    () => ({
      enabled,
      loading: availability.checking || loading || pendingColdStart,
      error: scopedError,
      data: scopedData,
      dataStale,
      isTransitioning,
      lastRefreshedAt: scopedLastRefreshedAt,
      serviceBase,
      unavailableReason: availability.reason,
      refresh,
    }),
    [
      availability.checking,
      availability.reason,
      dataStale,
      enabled,
      isTransitioning,
      loading,
      pendingColdStart,
      refresh,
      scopedData,
      scopedError,
      scopedLastRefreshedAt,
      serviceBase,
    ]
  );
}
