import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import {
  useRequestMonitoringAvailability,
  type RequestMonitoringUnavailableReason,
} from '@/hooks/useRequestMonitoringAvailability';
import {
  monitoringAnalyticsApi,
  type MonitoringAnalyticsEventsPageRequest,
  type MonitoringAnalyticsFilters,
  type MonitoringAnalyticsInclude,
  type MonitoringAnalyticsRequest,
  type MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import { useAuthStore } from '@/stores';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  buildSwrScopeKey,
  captureSwrWriteToken,
  getSwrEntrySnapshot,
  isSwrWriteTokenValid,
  readSwrSnapshot,
  serializeSwrQueryKey,
  subscribeSwrEntry,
  trackSwrActivity,
  writeSwrSnapshot,
  type SwrWriteToken,
} from '@/services/cache/swrCache';

const DEFAULT_REFRESH_THROTTLE_MS = 5_000;
const MAX_SWR_INVALIDATION_RETRIES = 3;
export interface UseMonitoringAnalyticsParams {
  fromMs?: number | null;
  toMs?: number | null;
  nowMs?: number;
  dataScopeKey?: string;
  searchQuery?: string;
  searchApiKeyHash?: string;
  filters?: MonitoringAnalyticsFilters;
  include?: MonitoringAnalyticsInclude;
  eventsPage?: MonitoringAnalyticsEventsPageRequest | null;
  throttleMs?: number;
  /** Allow reading stored historical analytics when only the collector switch is off. */
  allowWhenDisabled?: boolean;
  paused?: boolean;
  resumeRevalidateMode?: 'stale' | 'manual';
  keepPreviousData?: boolean;
  securityScopeKey?: string;
}

export interface MonitoringAnalyticsRefreshOptions {
  force?: boolean;
  skipIfFresh?: boolean;
  staleTimeMs?: number;
}

export interface UseMonitoringAnalyticsReturn {
  enabled: boolean;
  loading: boolean;
  error: string;
  data: MonitoringAnalyticsResponse | null;
  dataStale: boolean;
  invalidated?: boolean;
  isTransitioning: boolean;
  lastRefreshedAt: Date | null;
  serviceBase: string;
  unavailableReason: RequestMonitoringUnavailableReason | '';
  refresh: (options?: MonitoringAnalyticsRefreshOptions) => Promise<void>;
}

const isFiniteTimestamp = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value);

const stableJson = (value: unknown) => JSON.stringify(value ?? {});

const parseJson = <T>(value: string): T => JSON.parse(value) as T;

const getBrowserTimeZone = () => {
  if (typeof Intl === 'undefined') return '';
  return Intl.DateTimeFormat().resolvedOptions().timeZone || '';
};

const buildInFlightRequestIdentityKey = (
  dataScopeKey: string | undefined,
  request: MonitoringAnalyticsRequest,
  requestKey: string
) => {
  if (!dataScopeKey) {
    return requestKey;
  }

  const eventsPage = request.include?.events_page;
  return stableJson({
    dataScopeKey,
    eventsPage: eventsPage
      ? {
          limit: eventsPage.limit ?? null,
          before_ms: eventsPage.before_ms ?? null,
          before_id: eventsPage.before_id ?? null,
        }
      : null,
  });
};

export const buildStableAnalyticsCacheKey = (
  request: MonitoringAnalyticsRequest | null,
  dataScopeKey?: string
): string => {
  if (!request) {
    return '';
  }

  const stableRequest: Record<string, unknown> = { ...request };
  delete stableRequest.now_ms;
  if (dataScopeKey?.trim()) {
    delete stableRequest.from_ms;
    delete stableRequest.to_ms;
    return serializeSwrQueryKey([dataScopeKey, stableRequest]);
  }
  return serializeSwrQueryKey([stableRequest]);
};

export function useMonitoringAnalytics({
  fromMs,
  toMs,
  nowMs,
  dataScopeKey,
  searchQuery,
  searchApiKeyHash,
  filters,
  include,
  eventsPage,
  throttleMs = DEFAULT_REFRESH_THROTTLE_MS,
  allowWhenDisabled = false,
  paused = false,
  resumeRevalidateMode = 'stale',
  keepPreviousData = false,
  securityScopeKey = '',
}: UseMonitoringAnalyticsParams): UseMonitoringAnalyticsReturn {
  const managementKey = useAuthStore((state) => state.managementKey);
  const apiBase = useAuthStore((state) => state.apiBase);
  const availability = useRequestMonitoringAvailability();
  const filtersKey = useMemo(() => stableJson(filters), [filters]);
  const includeKey = useMemo(() => stableJson(include), [include]);
  const eventsPageKey = useMemo(() => JSON.stringify(eventsPage ?? null), [eventsPage]);

  const request = useMemo<MonitoringAnalyticsRequest | null>(() => {
    if (!isFiniteTimestamp(fromMs) || !isFiniteTimestamp(toMs) || fromMs <= 0 || fromMs >= toMs) {
      return null;
    }

    const nextFilters = parseJson<MonitoringAnalyticsFilters>(filtersKey);
    const nextInclude = parseJson<MonitoringAnalyticsInclude>(includeKey);
    const nextEventsPage = parseJson<MonitoringAnalyticsEventsPageRequest | null>(eventsPageKey);
    if (nextEventsPage) {
      nextInclude.events_page = nextEventsPage;
    }

    const payload: MonitoringAnalyticsRequest = {
      from_ms: fromMs,
      to_ms: toMs,
    };
    const timeZone = getBrowserTimeZone();
    if (timeZone) {
      payload.time_zone = timeZone;
    }
    if (isFiniteTimestamp(nowMs)) {
      payload.now_ms = nowMs;
    }

    const normalizedSearchQuery = searchQuery?.trim();
    if (normalizedSearchQuery) {
      payload.search_query = normalizedSearchQuery;
    }

    const normalizedApiKeyHash = searchApiKeyHash?.trim();
    if (normalizedApiKeyHash) {
      payload.search_api_key_hash = normalizedApiKeyHash;
    }

    if (Object.keys(nextFilters).length > 0) {
      payload.filters = nextFilters;
    }
    if (Object.keys(nextInclude).length > 0) {
      payload.include = nextInclude;
    }
    return payload;
  }, [eventsPageKey, filtersKey, fromMs, includeKey, nowMs, searchApiKeyHash, searchQuery, toMs]);

  const requestKey = useMemo(() => (request ? stableJson(request) : ''), [request]);
  const inFlightRequestIdentityKey = useMemo(
    () => (request ? buildInFlightRequestIdentityKey(dataScopeKey, request, requestKey) : ''),
    [dataScopeKey, request, requestKey]
  );
  const activeDataScopeKey = dataScopeKey || requestKey;
  const serviceBase = availability.serviceBase;
  const analyticsReadable =
    availability.available ||
    (allowWhenDisabled &&
      availability.managerServiceAvailable &&
      availability.reason === 'monitoring_disabled');
  const enabled = analyticsReadable && Boolean(serviceBase) && Boolean(request);
  const connectionScope = JSON.stringify([apiBase, serviceBase, managementKey]);
  const swrScopeKey = useMemo(
    () => buildSwrScopeKey([apiBase, serviceBase, managementKey, securityScopeKey]),
    [apiBase, managementKey, securityScopeKey, serviceBase]
  );
  const stableCacheKey = useMemo(
    () => buildStableAnalyticsCacheKey(request, dataScopeKey),
    [dataScopeKey, request]
  );
  const swrQueryKey = useMemo(
    () => ['monitoring-analytics', stableCacheKey] as const,
    [stableCacheKey]
  );
  const initialEntry =
    enabled && stableCacheKey
      ? getSwrEntrySnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey)
      : null;
  const initialSnapshot =
    enabled && stableCacheKey
      ? readSwrSnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey)
      : null;

  const [dataState, setDataState] = useState<{
    connectionScope: string;
    securityScopeKey: string;
    response: MonitoringAnalyticsResponse | null;
    dataScopeStateKey: string;
    lastRefreshedAt: Date | null;
  }>(() => ({
    connectionScope,
    securityScopeKey,
    response: initialSnapshot?.data ?? null,
    dataScopeStateKey: initialSnapshot ? activeDataScopeKey : '',
    lastRefreshedAt: initialSnapshot ? new Date(initialSnapshot.updatedAt) : null,
  }));
  const dataStateRef = useRef(dataState);
  dataStateRef.current = dataState;
  const [loading, setLoading] = useState(() => Boolean(enabled && !paused && !initialSnapshot));
  const [invalidated, setInvalidated] = useState(() =>
    Boolean(
      resumeRevalidateMode === 'manual' &&
        initialEntry?.hasData &&
        initialEntry.invalidatedAt >= (initialEntry.updatedAt ?? 0)
    )
  );
  const [errorState, setErrorState] = useState<{
    message: string;
    connectionScope: string;
    securityScopeKey: string;
  }>(() => ({
    message: '',
    connectionScope,
    securityScopeKey,
  }));
  const requestIdRef = useRef(0);
  const lastStartedAtRef = useRef(0);
  const lastRequestKeyRef = useRef('');
  const inFlightRequestIdentityKeyRef = useRef('');
  const inFlightRequestIdRef = useRef(0);
  const inFlightWriteTokenRef = useRef<SwrWriteToken | undefined>(undefined);
  const abortControllerRef = useRef<AbortController | null>(null);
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
  const lastActiveInvalidationVersionRef = useRef(0);
  const refreshRef = useRef<(options?: MonitoringAnalyticsRefreshOptions) => Promise<void>>(
    async () => undefined
  );
  const prevConnectionScopeRef = useRef(connectionScope);
  const prevSecurityScopeKeyRef = useRef(securityScopeKey);
  const prevStableCacheKeyRef = useRef(stableCacheKey);
  const prevEnabledRef = useRef(enabled);
  const prevPausedRef = useRef(paused);
  const prevEffectPausedRef = useRef(paused);
  const lastEffectIdentityRef = useRef<{
    connectionScope: string;
    securityScopeKey: string;
    stableCacheKey: string;
    requestKey: string;
  } | null>(null);

  const abortInFlight = useCallback(() => {
    abortControllerRef.current?.abort();
    abortControllerRef.current = null;
    if (inFlightRequestIdRef.current !== 0) {
      requestIdRef.current += 1;
      inFlightRequestIdentityKeyRef.current = '';
      inFlightRequestIdRef.current = 0;
      inFlightWriteTokenRef.current = undefined;
      lastRequestKeyRef.current = '';
      lastStartedAtRef.current = 0;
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
      prevStableCacheKeyRef.current = stableCacheKey;
      prevEnabledRef.current = enabled;
      prevPausedRef.current = paused;
      lastEffectIdentityRef.current = null;
      requestIdRef.current += 1;
      abortControllerRef.current?.abort();
      abortControllerRef.current = null;
      inFlightRequestIdentityKeyRef.current = '';
      inFlightRequestIdRef.current = 0;
      inFlightWriteTokenRef.current = undefined;
      lastRequestKeyRef.current = '';
      lastStartedAtRef.current = 0;
      invalidationRetryCountRef.current = 0;
      lastActiveInvalidationVersionRef.current = 0;

      const nextEntry =
        enabled && stableCacheKey
          ? getSwrEntrySnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey)
          : null;
      setInvalidated(
        Boolean(
          resumeRevalidateMode === 'manual' &&
            nextEntry?.hasData &&
            nextEntry.invalidatedAt >= (nextEntry.updatedAt ?? 0)
        )
      );
      const snapshot =
        enabled && stableCacheKey
          ? readSwrSnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey)
          : null;
      setDataState({
        connectionScope,
        securityScopeKey,
        response: snapshot?.data ?? null,
        dataScopeStateKey: snapshot ? activeDataScopeKey : '',
        lastRefreshedAt: snapshot ? new Date(snapshot.updatedAt) : null,
      });
      setErrorState({ message: '', connectionScope, securityScopeKey });
      setLoading(Boolean(enabled && !paused && !snapshot));
    }
    return () => {
      requestIdRef.current += 1;
    };
    // Intentionally keyed on connectionScope and securityScopeKey so same-scope filter/nowMs changes do not invalidate in-flight requestIdRef.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connectionScope, securityScopeKey]);

  useLayoutEffect(() => {
    if (enabled) return;
    lastEffectIdentityRef.current = null;
    abortControllerRef.current?.abort();
    abortControllerRef.current = null;
    requestIdRef.current += 1;
    inFlightRequestIdentityKeyRef.current = '';
    inFlightRequestIdRef.current = 0;
    inFlightWriteTokenRef.current = undefined;
    lastRequestKeyRef.current = '';
    lastStartedAtRef.current = 0;
    invalidationRetryCountRef.current = 0;
    setDataState({
      connectionScope,
      securityScopeKey,
      response: null,
      dataScopeStateKey: '',
      lastRefreshedAt: null,
    });
    setErrorState({ message: '', connectionScope, securityScopeKey });
    setLoading(false);
  }, [connectionScope, enabled, securityScopeKey]);

  useLayoutEffect(() => {
    const cacheKeyChanged = prevStableCacheKeyRef.current !== stableCacheKey;
    const enabledBecameTrue = !prevEnabledRef.current && enabled;
    const pausedBecameFalse = prevPausedRef.current && !paused;
    prevStableCacheKeyRef.current = stableCacheKey;
    prevEnabledRef.current = enabled;
    prevPausedRef.current = paused;

    if (!cacheKeyChanged && !enabledBecameTrue && !pausedBecameFalse) {
      return;
    }
    if (!enabled || !stableCacheKey) {
      return;
    }
    if (cacheKeyChanged) {
      invalidationRetryCountRef.current = 0;
    }

    const snapshot = readSwrSnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey);
    if (snapshot) {
      setDataState((previous) =>
        previous.connectionScope === connectionScope &&
        previous.securityScopeKey === securityScopeKey &&
        previous.response === snapshot.data &&
        previous.dataScopeStateKey === activeDataScopeKey &&
        previous.lastRefreshedAt?.getTime() === snapshot.updatedAt
          ? previous
          : {
              connectionScope,
              securityScopeKey,
              response: snapshot.data,
              dataScopeStateKey: activeDataScopeKey,
              lastRefreshedAt: new Date(snapshot.updatedAt),
            }
      );
      setErrorState({ message: '', connectionScope, securityScopeKey });
      setLoading(false);
    } else if (
      (enabledBecameTrue || pausedBecameFalse) &&
      !paused &&
      lastRequestKeyRef.current !== requestKey
    ) {
      setLoading(true);
    }
  }, [
    activeDataScopeKey,
    connectionScope,
    enabled,
    paused,
    requestKey,
    securityScopeKey,
    stableCacheKey,
    swrQueryKey,
    swrScopeKey,
  ]);


  const refresh = useCallback(
    async (options: MonitoringAnalyticsRefreshOptions = {}) => {
      if (
        connectionScopeRef.current !== connectionScope ||
        securityScopeKeyRef.current !== securityScopeKey
      ) {
        return;
      }
      if (!enabled || !request || !serviceBase) {
        abortControllerRef.current?.abort();
        abortControllerRef.current = null;
        requestIdRef.current += 1;
        inFlightRequestIdentityKeyRef.current = '';
        inFlightRequestIdRef.current = 0;
        inFlightWriteTokenRef.current = undefined;
        lastRequestKeyRef.current = '';
        invalidationRetryCountRef.current = 0;
        setDataState({
          connectionScope,
          securityScopeKey,
          response: null,
          dataScopeStateKey: '',
          lastRefreshedAt: null,
        });
        setErrorState({ message: '', connectionScope, securityScopeKey });
        setLoading(false);
        return;
      }
      if (paused) {
        abortInFlight();
        return;
      }

      const inFlightWriteTokenValid =
        !inFlightWriteTokenRef.current || isSwrWriteTokenValid(inFlightWriteTokenRef.current);
      if (
        inFlightRequestIdentityKeyRef.current === inFlightRequestIdentityKey &&
        inFlightWriteTokenValid
      ) {
        return;
      }

      const staleTimeMs = options.staleTimeMs ?? DEFAULT_SWR_STALE_TIME_MS;
      const shouldSkipIfFresh = options.skipIfFresh === true || options.force === false;
      if (shouldSkipIfFresh && stableCacheKey) {
        const snapshot = readSwrSnapshot<MonitoringAnalyticsResponse>(
          swrScopeKey,
          swrQueryKey,
          staleTimeMs
        );
        if (snapshot && !snapshot.isStale) {
          abortControllerRef.current?.abort();
          abortControllerRef.current = null;
          requestIdRef.current += 1;
          inFlightRequestIdentityKeyRef.current = '';
          inFlightRequestIdRef.current = 0;
          inFlightWriteTokenRef.current = undefined;
          lastRequestKeyRef.current = requestKey;
          setDataState((previous) =>
            previous.connectionScope === connectionScope &&
            previous.securityScopeKey === securityScopeKey &&
            previous.response === snapshot.data &&
            previous.dataScopeStateKey === activeDataScopeKey &&
            previous.lastRefreshedAt?.getTime() === snapshot.updatedAt
              ? previous
              : {
                  connectionScope,
                  securityScopeKey,
                  response: snapshot.data,
                  dataScopeStateKey: activeDataScopeKey,
                  lastRefreshedAt: new Date(snapshot.updatedAt),
                }
          );
          setInvalidated(false);
          setErrorState({ message: '', connectionScope, securityScopeKey });
          setLoading(false);
          return;
        }
      }

      const startedAt = Date.now();
      const isSameRequest = lastRequestKeyRef.current === requestKey;
      if (
        !options.force &&
        isSameRequest &&
        startedAt - lastStartedAtRef.current < Math.max(0, throttleMs)
      ) {
        return;
      }

      const requestId = requestIdRef.current + 1;
      abortControllerRef.current?.abort();
      const controller = new AbortController();
      abortControllerRef.current = controller;
      requestIdRef.current = requestId;
      lastStartedAtRef.current = startedAt;
      lastRequestKeyRef.current = requestKey;
      inFlightRequestIdentityKeyRef.current = inFlightRequestIdentityKey;
      inFlightRequestIdRef.current = requestId;
      const swrWriteToken = stableCacheKey
        ? captureSwrWriteToken(swrScopeKey, swrQueryKey)
        : undefined;
      inFlightWriteTokenRef.current = swrWriteToken;
      setLoading(true);
      setErrorState({ message: '', connectionScope, securityScopeKey });

      try {
        const response = await trackSwrActivity(
          monitoringAnalyticsApi.getAnalytics(
            serviceBase,
            managementKey,
            request,
            controller.signal
          )
        );
        if (
          requestIdRef.current !== requestId ||
          connectionScopeRef.current !== connectionScope ||
          securityScopeKeyRef.current !== securityScopeKey
        ) {
          return;
        }
        if (swrWriteToken && !isSwrWriteTokenValid(swrWriteToken)) {
          if (inFlightRequestIdRef.current === requestId) {
            inFlightRequestIdentityKeyRef.current = '';
            inFlightRequestIdRef.current = 0;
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
            if (enabledRef.current && !pausedRef.current) {
              setErrorState({
                message: 'Analytics refresh was repeatedly invalidated. Please retry.',
                connectionScope,
                securityScopeKey,
              });
            }
            setLoading(false);
          }
          return;
        }
        invalidationRetryCountRef.current = 0;
        if (stableCacheKey) {
          writeSwrSnapshot(swrScopeKey, swrQueryKey, response, swrWriteToken);
        }
        setInvalidated(false);
        setDataState({
          connectionScope,
          securityScopeKey,
          response,
          dataScopeStateKey: activeDataScopeKey,
          lastRefreshedAt: new Date(),
        });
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
        if (inFlightRequestIdRef.current === requestId) {
          inFlightRequestIdentityKeyRef.current = '';
          inFlightRequestIdRef.current = 0;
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
      activeDataScopeKey,
      connectionScope,
      enabled,
      inFlightRequestIdentityKey,
      managementKey,
      paused,
      request,
      requestKey,
      securityScopeKey,
      serviceBase,
      stableCacheKey,
      swrQueryKey,
      swrScopeKey,
      throttleMs,
    ]
  );
  refreshRef.current = refresh;

  useEffect(() => {
    // Keep a parked monitor's snapshot and invalidation marker together across SWR pruning,
    // and trigger a coalesced revalidation when an active monitor is invalidated (e.g. a
    // deferred price sync completes after returning from Model Prices).
    if (resumeRevalidateMode !== 'manual' || !enabled || !stableCacheKey) {
      setInvalidated(false);
      return;
    }
    const syncInvalidation = (fromNotification: boolean) => {
      const entry = getSwrEntrySnapshot<MonitoringAnalyticsResponse>(swrScopeKey, swrQueryKey);
      const entryInvalidated = Boolean(
        entry.hasData && entry.invalidatedAt >= (entry.updatedAt ?? 0)
      );
      setInvalidated(entryInvalidated);
      if (
        !fromNotification ||
        !entryInvalidated ||
        pausedRef.current ||
        entry.invalidationVersion <= lastActiveInvalidationVersionRef.current
      ) {
        return;
      }
      const version = entry.invalidationVersion;
      lastActiveInvalidationVersionRef.current = version;
      queueMicrotask(() => {
        if (!mountedRef.current || !enabledRef.current || pausedRef.current) {
          return;
        }
        const latestEntry = getSwrEntrySnapshot<MonitoringAnalyticsResponse>(
          swrScopeKey,
          swrQueryKey
        );
        if (
          !latestEntry.hasData ||
          latestEntry.invalidatedAt < (latestEntry.updatedAt ?? 0) ||
          latestEntry.invalidationVersion !== version
        ) {
          return;
        }
        void refreshRef.current({
          skipIfFresh: true,
          staleTimeMs: Number.POSITIVE_INFINITY,
          force: true,
        });
      });
    };
    const unsubscribe = subscribeSwrEntry(swrScopeKey, swrQueryKey, () => {
      syncInvalidation(true);
    });
    syncInvalidation(false);
    return unsubscribe;
  }, [enabled, resumeRevalidateMode, stableCacheKey, swrQueryKey, swrScopeKey]);

  useEffect(() => {
    if (availability.checking) {
      return;
    }
    if (!enabled || !stableCacheKey) {
      prevEffectPausedRef.current = paused;
      lastEffectIdentityRef.current = null;
      void refresh({ skipIfFresh: true });
      return;
    }
    if (paused) {
      prevEffectPausedRef.current = true;
      abortInFlight();
      return;
    }
    const resumedFromPause = prevEffectPausedRef.current;
    prevEffectPausedRef.current = false;
    const previous = lastEffectIdentityRef.current;
    const isSameIdentity = Boolean(
      previous &&
        previous.connectionScope === connectionScope &&
        previous.securityScopeKey === securityScopeKey &&
        previous.stableCacheKey === stableCacheKey &&
        previous.requestKey === requestKey
    );
    const isSameCacheKeyTimestampUpdate = Boolean(
      previous &&
        previous.connectionScope === connectionScope &&
        previous.securityScopeKey === securityScopeKey &&
        previous.stableCacheKey === stableCacheKey &&
        previous.requestKey !== requestKey
    );
    const currentData = dataStateRef.current;
    const hasWarmDataForCurrentScope = Boolean(
      currentData.response &&
        currentData.connectionScope === connectionScope &&
        currentData.securityScopeKey === securityScopeKey &&
        currentData.dataScopeStateKey === activeDataScopeKey
    );
    lastEffectIdentityRef.current = {
      connectionScope,
      securityScopeKey,
      stableCacheKey,
      requestKey,
    };
    if (resumeRevalidateMode === 'manual' && resumedFromPause && isSameIdentity && hasWarmDataForCurrentScope) {
      // The page chooses either the due timer refresh or invalidated statistics, never both.
      return;
    }
    void refresh(isSameCacheKeyTimestampUpdate ? {} : { skipIfFresh: true });
  }, [
    abortInFlight,
    activeDataScopeKey,
    availability.checking,
    connectionScope,
    enabled,
    paused,
    refresh,
    requestKey,
    resumeRevalidateMode,
    securityScopeKey,
    stableCacheKey,
  ]);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      abortControllerRef.current?.abort();
      abortControllerRef.current = null;
    };
  }, []);

  const scopeRevoked =
    !enabled ||
    dataState.connectionScope !== connectionScope ||
    dataState.securityScopeKey !== securityScopeKey;
  const hasScopeMismatch = Boolean(
    activeDataScopeKey &&
      dataState.response &&
      dataState.dataScopeStateKey !== activeDataScopeKey
  );
  const resetPending = scopeRevoked || (!keepPreviousData && hasScopeMismatch);
  const scopedResponse = resetPending ? null : dataState.response;
  const scopedLastRefreshedAt = resetPending ? null : dataState.lastRefreshedAt;
  const scopedError =
    enabled &&
    errorState.connectionScope === connectionScope &&
    errorState.securityScopeKey === securityScopeKey
      ? errorState.message
      : '';
  const dataStale = !scopeRevoked && hasScopeMismatch;
  const isTransitioning = Boolean(
    keepPreviousData && !scopeRevoked && loading && hasScopeMismatch
  );

  return useMemo(
    () => ({
      enabled,
      loading: availability.checking || loading,
      error: scopedError,
      data: scopedResponse,
      dataStale,
      invalidated,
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
      invalidated,
      isTransitioning,
      loading,
      refresh,
      scopedError,
      scopedLastRefreshedAt,
      scopedResponse,
      serviceBase,
    ]
  );
}
