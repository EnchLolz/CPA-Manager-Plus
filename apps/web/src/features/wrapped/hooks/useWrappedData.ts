import { useCallback, useEffect, useMemo, useState } from 'react';
import { useMonitoringAnalyticsQuery } from '@/entities/monitoring/hooks/useMonitoringAnalyticsQuery';
import { useRequestMonitoringAvailability } from '@/hooks/useRequestMonitoringAvailability';
import {
  monitoringAnalyticsApi,
  usageServiceApi,
  type AnalyticsWrappedHighlightsResponse,
  type AnalyticsWrappedMode,
  type AnalyticsWrappedRequest,
  type AnalyticsWrappedSummaryResponse,
  type ApiKeyAlias,
} from '@/services/api/usageService';
import { useAuthStore } from '@/stores';

export interface UseWrappedDataParams {
  mode: AnalyticsWrappedMode;
  year: number;
  timezone: string;
  scopeKind: 'instance' | 'api_key';
  apiKeyHash: string;
  enabled?: boolean;
}

export interface UseWrappedDataResult {
  summary: AnalyticsWrappedSummaryResponse | null;
  highlights: AnalyticsWrappedHighlightsResponse | null;
  /** Cold initial load or cross-scope transition with no valid snapshot for current scope. */
  summaryLoading: boolean;
  /** Background revalidation while keeping last-known-good snapshot visible. */
  summaryRefreshing: boolean;
  /** True while switching scope/year and waiting for the new snapshot. */
  summaryTransitioning: boolean;
  /** Highlights query pending for the current scope. */
  highlightsLoading: boolean;
  /** Highlights revalidating while current-scope highlights remain mounted. */
  highlightsRefreshing: boolean;
  summaryError: string | null;
  highlightsError: string | null;
  apiKeyAliases: ApiKeyAlias[];
  refresh: () => void;
  refreshHighlights: () => void;
  selectedApiKeyHash: string;
}

export function resolveBrowserTimeZone(): string {
  try {
    const resolved = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (resolved && resolved !== 'Local') {
      return resolved;
    }
  } catch {
    // Fallback to UTC when Intl timezone lookup fails.
  }
  return 'UTC';
}

export function useWrappedData({
  mode,
  year,
  timezone,
  scopeKind,
  apiKeyHash,
  enabled = true,
}: UseWrappedDataParams): UseWrappedDataResult {
  const { serviceBase } = useRequestMonitoringAvailability();
  const managementKey = useAuthStore((state) => state.managementKey);
  const [aliasSnapshot, setAliasSnapshot] = useState<{
    serviceBase: string;
    managementKey: typeof managementKey;
    items: ApiKeyAlias[];
  } | null>(null);
  const apiKeyAliases =
    enabled &&
    aliasSnapshot?.serviceBase === serviceBase &&
    aliasSnapshot.managementKey === managementKey
      ? aliasSnapshot.items
      : [];
  // Preserve deep-linked / unaliased api_key scopes immediately without falling back to full-instance queries.
  const selectedApiKeyHash = scopeKind === 'api_key' ? apiKeyHash.trim() : '';

  useEffect(() => {
    if (!enabled || !serviceBase) return;
    let active = true;
    usageServiceApi.getApiKeyAliases(serviceBase, managementKey).then(
      ({ items }) => {
        if (active) setAliasSnapshot({ serviceBase, managementKey, items });
      },
      () => {
        if (active) setAliasSnapshot(null);
      }
    );
    return () => {
      active = false;
    };
  }, [serviceBase, enabled, managementKey]);

  const request = useMemo<AnalyticsWrappedRequest | null>(() => {
    if (!enabled) return null;
    const payload: AnalyticsWrappedRequest = {
      mode,
      timezone: timezone || 'UTC',
      scope: selectedApiKeyHash
        ? { kind: 'api_key', api_key_hash: selectedApiKeyHash }
        : { kind: 'instance' },
    };
    if (mode === 'calendar_year') {
      payload.year = year;
    }
    return payload;
  }, [enabled, mode, selectedApiKeyHash, timezone, year]);

  const scopeKey = useMemo(() => (request ? JSON.stringify(request) : ''), [request]);

  const summaryQuery = useMonitoringAnalyticsQuery<
    AnalyticsWrappedRequest,
    AnalyticsWrappedSummaryResponse
  >({
    request,
    dataScopeKey: scopeKey,
    fetcher: monitoringAnalyticsApi.getAnalyticsWrappedSummary,
    enabled,
    allowStoredData: true,
    keepPreviousData: false,
    swrCacheKeyPrefix: 'monitoring-analytics:wrapped-summary',
  });

  const highlightsQuery = useMonitoringAnalyticsQuery<
    AnalyticsWrappedRequest,
    AnalyticsWrappedHighlightsResponse
  >({
    request,
    dataScopeKey: scopeKey,
    fetcher: monitoringAnalyticsApi.getAnalyticsWrappedHighlights,
    enabled: enabled && Boolean(request),
    allowStoredData: true,
    keepPreviousData: false,
    swrCacheKeyPrefix: 'monitoring-analytics:wrapped-highlights',
  });

  // Strictly block stale cross-scope data from leaking under a new scope/year selection.
  const summary = summaryQuery.isTransitioning ? null : summaryQuery.data;
  const detail = highlightsQuery.isTransitioning ? null : highlightsQuery.data;
  const matchesWindow =
    Boolean(summary?.snapshot && detail?.snapshot) &&
    summary!.snapshot.from_ms === detail!.snapshot.from_ms &&
    summary!.snapshot.to_ms === detail!.snapshot.to_ms;
  const matchesScope =
    matchesWindow &&
    summary!.snapshot.scope_kind === detail!.snapshot.scope_kind &&
    summary!.snapshot.scope_label === detail!.snapshot.scope_label &&
    summary!.snapshot.timezone === detail!.snapshot.timezone;

  const refresh = useCallback(() => {
    void summaryQuery.refresh({ force: true });
    void highlightsQuery.refresh({ force: true });
  }, [highlightsQuery, summaryQuery]);

  const refreshHighlights = useCallback(() => {
    void highlightsQuery.refresh({ force: true });
  }, [highlightsQuery]);

  return {
    summary,
    highlights: matchesScope ? detail : null,
    summaryLoading: (summaryQuery.loading || summaryQuery.isTransitioning) && !summary,
    summaryRefreshing: summaryQuery.loading && Boolean(summary) && !summaryQuery.isTransitioning,
    summaryTransitioning: summaryQuery.isTransitioning,
    highlightsLoading: (highlightsQuery.loading || highlightsQuery.isTransitioning) && !matchesScope,
    highlightsRefreshing: highlightsQuery.loading && matchesScope && !highlightsQuery.isTransitioning,
    summaryError: summaryQuery.error || null,
    highlightsError: highlightsQuery.error || null,
    apiKeyAliases,
    selectedApiKeyHash,
    refresh,
    refreshHighlights,
  };
}
