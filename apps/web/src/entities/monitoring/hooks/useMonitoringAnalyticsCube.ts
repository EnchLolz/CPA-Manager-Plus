import { useMemo } from 'react';
import {
  monitoringAnalyticsApi,
  type AnalyticsCubeCompareMode,
  type AnalyticsCubeGranularity,
  type AnalyticsCubeRequest,
  type AnalyticsCubeResponse,
  type MonitoringAnalyticsFilters,
} from '@/services/api/usageService';
import {
  useMonitoringAnalyticsQuery,
  type MonitoringAnalyticsQueryResult,
} from './useMonitoringAnalyticsQuery';

export interface UseMonitoringAnalyticsCubeParams {
  fromMs?: number | null;
  toMs?: number | null;
  timezone?: string;
  granularity?: AnalyticsCubeGranularity;
  compareMode?: AnalyticsCubeCompareMode;
  includeComparison?: boolean;
  filters?: MonitoringAnalyticsFilters;
  dataScopeKey?: string;
  enabled?: boolean;
  allowWhenDisabled?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
}

export type UseMonitoringAnalyticsCubeReturn =
  MonitoringAnalyticsQueryResult<AnalyticsCubeResponse>;

const isFiniteTimestamp = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value);

export function useMonitoringAnalyticsCube({
  fromMs,
  toMs,
  timezone,
  granularity = 'auto',
  compareMode,
  includeComparison = true,
  filters,
  dataScopeKey,
  enabled = true,
  allowWhenDisabled = false,
  paused = false,
  keepPreviousData = false,
  securityScopeKey,
}: UseMonitoringAnalyticsCubeParams): UseMonitoringAnalyticsCubeReturn {
  const filtersKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);

  const request = useMemo<AnalyticsCubeRequest | null>(() => {
    if (!enabled || !isFiniteTimestamp(fromMs) || !isFiniteTimestamp(toMs) || fromMs <= 0 || fromMs >= toMs) {
      return null;
    }
    const parsedFilters = JSON.parse(filtersKey) as MonitoringAnalyticsFilters;
    const payload: AnalyticsCubeRequest = {
      from_ms: fromMs,
      to_ms: toMs,
      granularity,
      include_comparison: includeComparison,
    };
    if (compareMode) {
      payload.compare_mode = compareMode;
    }
    if (timezone) {
      payload.timezone = timezone;
    }
    if (Object.keys(parsedFilters).length > 0) {
      payload.filters = parsedFilters;
    }
    return payload;
  }, [compareMode, enabled, filtersKey, fromMs, granularity, includeComparison, timezone, toMs]);

  const resolvedScopeKey = useMemo(
    () => dataScopeKey || (request ? JSON.stringify(request) : ''),
    [dataScopeKey, request]
  );

  return useMonitoringAnalyticsQuery<AnalyticsCubeRequest, AnalyticsCubeResponse>({
    request,
    dataScopeKey: resolvedScopeKey,
    fetcher: monitoringAnalyticsApi.getAnalyticsCube,
    enabled,
    allowWhenDisabled,
    paused,
    keepPreviousData,
    securityScopeKey,
    swrCacheKeyPrefix: 'monitoring-analytics:cube',
  });
}
