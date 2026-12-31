import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useRequestMonitoringAvailability } from '@/hooks/useRequestMonitoringAvailability';
import { useIsRouteActive } from '@/router/routeActivity';
import { dashboardApi, type DashboardSummaryResponse } from '@/services/api/usageService';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  buildSwrScopeKey,
  fetchSwr,
  readSwrSnapshot,
} from '@/services/cache/swrCache';
import { useAuthStore } from '@/stores';

const REFRESH_INTERVAL_MS = 60_000;
const DASHBOARD_SUMMARY_QUERY_KEY = ['dashboard-summary'] as const;

const getTodayStartMs = () => {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  return today.getTime();
};

export interface UseDashboardUsageSummaryReturn {
  enabled: boolean;
  loading: boolean;
  error: string;
  summary: DashboardSummaryResponse | null;
  recentFailures: DashboardSummaryResponse['recent_failures'];
  topModels: DashboardSummaryResponse['top_models_today'];
  modelCostRank: NonNullable<DashboardSummaryResponse['model_cost_rank']>;
  trafficTimeline: NonNullable<DashboardSummaryResponse['traffic_timeline']>;
  hourlyActivity: NonNullable<DashboardSummaryResponse['hourly_activity']>;
  todayRequestHealthTimeline: NonNullable<DashboardSummaryResponse['today_request_health_timeline']> | null;
  tokenMix: NonNullable<DashboardSummaryResponse['token_mix']>;
  channelHealth: NonNullable<DashboardSummaryResponse['channel_health']>;
  failureSources: NonNullable<DashboardSummaryResponse['failure_sources']>;
  lastRefreshedAt: Date | null;
  serviceBase: string;
  refresh: (force?: boolean) => Promise<void>;
}

export function useDashboardUsageSummary(): UseDashboardUsageSummaryReturn {
  const isRouteActive = useIsRouteActive();
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const availability = useRequestMonitoringAvailability();
  const enabled = availability.available && Boolean(availability.serviceBase);
  const serviceBase = availability.serviceBase;
  const swrScopeKey = buildSwrScopeKey([apiBase, serviceBase, managementKey]);
  const [initialSnapshot] = useState(() =>
    enabled
      ? readSwrSnapshot<DashboardSummaryResponse>(
          swrScopeKey,
          DASHBOARD_SUMMARY_QUERY_KEY,
          DEFAULT_SWR_STALE_TIME_MS
        )
      : null
  );
  const [summary, setSummary] = useState<DashboardSummaryResponse | null>(
    () => initialSnapshot?.data ?? null
  );
  const [loading, setLoading] = useState(() => (enabled ? !initialSnapshot : false));
  const [error, setError] = useState('');
  const [lastRefreshedAt, setLastRefreshedAt] = useState<Date | null>(() =>
    initialSnapshot ? new Date(initialSnapshot.updatedAt) : null
  );
  const requestIdRef = useRef(0);

  useLayoutEffect(() => {
    requestIdRef.current += 1;
    if (enabled) {
      const snapshot = readSwrSnapshot<DashboardSummaryResponse>(
        swrScopeKey,
        DASHBOARD_SUMMARY_QUERY_KEY,
        DEFAULT_SWR_STALE_TIME_MS
      );
      if (snapshot) {
        setSummary(snapshot.data);
        setLastRefreshedAt((current) =>
          current && current.getTime() === snapshot.updatedAt
            ? current
            : new Date(snapshot.updatedAt)
        );
        setError('');
        setLoading(false);
      } else {
        setSummary(null);
        setLastRefreshedAt(null);
        setError('');
        setLoading(true);
      }
    } else {
      setSummary(null);
      setLastRefreshedAt(null);
      setError('');
      setLoading(false);
    }
    return () => {
      requestIdRef.current += 1;
    };
  }, [enabled, managementKey, serviceBase, swrScopeKey]);

  const refresh = useCallback(
    async (force = true) => {
      if (!enabled || !serviceBase) {
        setSummary(null);
        setLastRefreshedAt(null);
        setLoading(false);
        return;
      }

      const snapshot = readSwrSnapshot<DashboardSummaryResponse>(
        swrScopeKey,
        DASHBOARD_SUMMARY_QUERY_KEY,
        DEFAULT_SWR_STALE_TIME_MS
      );
      if (!force && snapshot && !snapshot.isStale) {
        setSummary(snapshot.data);
        setLastRefreshedAt((current) =>
          current && current.getTime() === snapshot.updatedAt
            ? current
            : new Date(snapshot.updatedAt)
        );
        setError('');
        setLoading(false);
        return;
      }

      const hasExistingSummary = Boolean(snapshot);
      const requestId = requestIdRef.current + 1;
      requestIdRef.current = requestId;
      if (force || !hasExistingSummary) {
        setLoading(true);
      }
      setError('');

      try {
        const response = await fetchSwr(
          swrScopeKey,
          DASHBOARD_SUMMARY_QUERY_KEY,
          () =>
            dashboardApi.getSummary(serviceBase, managementKey, {
              todayStartMs: getTodayStartMs(),
              nowMs: Date.now(),
              topModels: 5,
              recentFailures: 5,
            }),
          {
            forceRefresh: force,
            staleTimeMs: DEFAULT_SWR_STALE_TIME_MS,
            silent: false,
          }
        );
        if (requestIdRef.current !== requestId) return;
        const latestSnapshot = readSwrSnapshot<DashboardSummaryResponse>(
          swrScopeKey,
          DASHBOARD_SUMMARY_QUERY_KEY,
          DEFAULT_SWR_STALE_TIME_MS
        );
        setSummary(response);
        setLastRefreshedAt(new Date(latestSnapshot?.updatedAt ?? Date.now()));
      } catch (err) {
        if (requestIdRef.current !== requestId) return;
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (requestIdRef.current === requestId) {
          setLoading(false);
        }
      }
    },
    [enabled, managementKey, serviceBase, swrScopeKey]
  );

  useEffect(() => {
    if (availability.checking || !isRouteActive) {
      return;
    }
    void refresh(false);
  }, [availability.checking, isRouteActive, refresh]);

  useEffect(() => {
    if (!enabled || !isRouteActive) {
      return;
    }
    const timer = window.setInterval(() => {
      void refresh(false);
    }, REFRESH_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [enabled, isRouteActive, refresh]);

  return useMemo(
    () => ({
      enabled,
      loading: availability.checking || loading,
      error,
      summary,
      recentFailures: summary?.recent_failures ?? [],
      topModels: summary?.top_models_today ?? [],
      modelCostRank: summary?.model_cost_rank ?? [],
      trafficTimeline: summary?.traffic_timeline ?? [],
      hourlyActivity: summary?.hourly_activity ?? [],
      todayRequestHealthTimeline: summary?.today_request_health_timeline ?? null,
      tokenMix: summary?.token_mix ?? [],
      channelHealth: summary?.channel_health ?? [],
      failureSources: summary?.failure_sources ?? [],
      lastRefreshedAt,
      serviceBase,
      refresh,
    }),
    [availability.checking, enabled, error, lastRefreshedAt, loading, refresh, serviceBase, summary]
  );
}
