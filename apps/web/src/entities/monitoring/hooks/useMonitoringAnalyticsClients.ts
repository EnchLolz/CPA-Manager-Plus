import { useMemo } from 'react';
import {
  monitoringAnalyticsApi,
  type AnalyticsClientsRequest,
  type AnalyticsClientsResponse,
  type MonitoringAnalyticsFilters,
} from '@/services/api/usageService';
import {
  useMonitoringAnalyticsQuery,
  type MonitoringAnalyticsQueryResult,
} from './useMonitoringAnalyticsQuery';

export interface UseMonitoringAnalyticsClientsParams {
  fromMs?: number | null;
  toMs?: number | null;
  filters?: MonitoringAnalyticsFilters;
  dataScopeKey?: string;
  enabled?: boolean;
  allowWhenDisabled?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
}

export type UseMonitoringAnalyticsClientsReturn =
  MonitoringAnalyticsQueryResult<AnalyticsClientsResponse>;

const isFiniteTimestamp = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value);

export function useMonitoringAnalyticsClients({
  fromMs,
  toMs,
  filters,
  dataScopeKey,
  enabled = true,
  allowWhenDisabled = false,
  paused = false,
  keepPreviousData = false,
  securityScopeKey,
}: UseMonitoringAnalyticsClientsParams): UseMonitoringAnalyticsClientsReturn {
  const filtersKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);

  const request = useMemo<AnalyticsClientsRequest | null>(() => {
    if (!enabled || !isFiniteTimestamp(fromMs) || !isFiniteTimestamp(toMs) || fromMs <= 0 || fromMs >= toMs) {
      return null;
    }
    const parsedFilters = JSON.parse(filtersKey) as MonitoringAnalyticsFilters;
    const payload: AnalyticsClientsRequest = {
      from_ms: fromMs,
      to_ms: toMs,
    };
    if (Object.keys(parsedFilters).length > 0) {
      payload.filters = parsedFilters;
    }
    return payload;
  }, [enabled, filtersKey, fromMs, toMs]);

  const resolvedScopeKey = useMemo(
    () => dataScopeKey || (request ? JSON.stringify(request) : ''),
    [dataScopeKey, request]
  );

  return useMonitoringAnalyticsQuery<AnalyticsClientsRequest, AnalyticsClientsResponse>({
    request,
    dataScopeKey: resolvedScopeKey,
    fetcher: monitoringAnalyticsApi.getAnalyticsClients,
    enabled,
    allowWhenDisabled,
    paused,
    keepPreviousData,
    securityScopeKey,
    swrCacheKeyPrefix: 'monitoring-analytics:clients',
  });
}
