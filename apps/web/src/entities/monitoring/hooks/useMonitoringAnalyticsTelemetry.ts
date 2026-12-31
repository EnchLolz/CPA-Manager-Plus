import { useMemo } from 'react';
import {
  monitoringAnalyticsApi,
  type AnalyticsTelemetryDimension,
  type AnalyticsTelemetryRequest,
  type AnalyticsTelemetryResponse,
  type AnalyticsTpsMode,
  type MonitoringAnalyticsFilters,
} from '@/services/api/usageService';
import {
  useMonitoringAnalyticsQuery,
  type MonitoringAnalyticsQueryResult,
} from './useMonitoringAnalyticsQuery';

export interface UseMonitoringAnalyticsTelemetryParams {
  fromMs?: number | null;
  toMs?: number | null;
  timezone?: string;
  granularity?: 'auto' | 'hour' | 'day';
  tpsMode?: AnalyticsTpsMode;
  dimension?: AnalyticsTelemetryDimension;
  searchQuery?: string;
  searchApiKeyHash?: string;
  filters?: MonitoringAnalyticsFilters;
  dataScopeKey?: string;
  enabled?: boolean;
  allowWhenDisabled?: boolean;
  paused?: boolean;
  keepPreviousData?: boolean;
  securityScopeKey?: string;
}

export type UseMonitoringAnalyticsTelemetryReturn =
  MonitoringAnalyticsQueryResult<AnalyticsTelemetryResponse>;

const isFiniteTimestamp = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value);

export function useMonitoringAnalyticsTelemetry({
  fromMs,
  toMs,
  timezone,
  granularity = 'auto',
  tpsMode = 'exclude_ttft',
  dimension = 'model',
  searchQuery,
  searchApiKeyHash,
  filters,
  dataScopeKey,
  enabled = true,
  allowWhenDisabled = false,
  paused = false,
  keepPreviousData = false,
  securityScopeKey,
}: UseMonitoringAnalyticsTelemetryParams): UseMonitoringAnalyticsTelemetryReturn {
  const filtersKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);

  const request = useMemo<AnalyticsTelemetryRequest | null>(() => {
    if (
      !enabled ||
      !isFiniteTimestamp(fromMs) ||
      !isFiniteTimestamp(toMs) ||
      fromMs <= 0 ||
      fromMs >= toMs
    ) {
      return null;
    }
    const parsedFilters = JSON.parse(filtersKey) as MonitoringAnalyticsFilters;
    const payload: AnalyticsTelemetryRequest = {
      from_ms: fromMs,
      to_ms: toMs,
      granularity,
      tps_mode: tpsMode,
      dimension,
    };
    if (timezone) {
      payload.timezone = timezone;
    }
    const normalizedSearchQuery = searchQuery?.trim();
    if (normalizedSearchQuery) {
      payload.search_query = normalizedSearchQuery;
    }
    const normalizedApiKeyHash = searchApiKeyHash?.trim();
    if (normalizedApiKeyHash) {
      payload.search_api_key_hash = normalizedApiKeyHash;
    }
    if (Object.keys(parsedFilters).length > 0) {
      payload.filters = parsedFilters;
    }
    return payload;
  }, [
    dimension,
    enabled,
    filtersKey,
    fromMs,
    granularity,
    searchApiKeyHash,
    searchQuery,
    timezone,
    toMs,
    tpsMode,
  ]);

  const resolvedScopeKey = useMemo(
    () => dataScopeKey || (request ? JSON.stringify(request) : ''),
    [dataScopeKey, request]
  );

  return useMonitoringAnalyticsQuery<AnalyticsTelemetryRequest, AnalyticsTelemetryResponse>({
    request,
    dataScopeKey: resolvedScopeKey,
    fetcher: monitoringAnalyticsApi.getAnalyticsTelemetry,
    enabled,
    allowWhenDisabled,
    paused,
    keepPreviousData,
    securityScopeKey,
    swrCacheKeyPrefix: 'monitoring-analytics:telemetry',
  });
}
