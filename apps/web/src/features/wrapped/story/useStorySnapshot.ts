import { useCallback, useEffect, useMemo, useState } from 'react';
import { useRequestMonitoringAvailability } from '@/hooks/useRequestMonitoringAvailability';
import {
  monitoringAnalyticsApi,
  usageServiceApi,
  type AnalyticsWrappedRequest,
  type AnalyticsWrappedStoryResponse,
  type ApiKeyAlias,
} from '@/services/api/usageService';
import { useAuthStore } from '@/stores';

export interface UseStorySnapshotParams {
  year: number;
  timezone: string;
  scopeKind: 'instance' | 'api_key';
  apiKeyHash: string;
  enabled?: boolean;
}

export interface UseStorySnapshotResult {
  snapshot: AnalyticsWrappedStoryResponse | null;
  loading: boolean;
  error: string | null;
  apiKeyAliases: ApiKeyAlias[];
  refresh: () => void;
}

export function useStorySnapshot({
  year,
  timezone,
  scopeKind,
  apiKeyHash,
  enabled = true,
}: UseStorySnapshotParams): UseStorySnapshotResult {
  const { serviceBase } = useRequestMonitoringAvailability();
  const managementKey = useAuthStore((state) => state.managementKey);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [apiKeyAliases, setApiKeyAliases] = useState<ApiKeyAlias[]>([]);
  const [state, setState] = useState<{
    scopeKey: string;
    snapshot: AnalyticsWrappedStoryResponse | null;
    loading: boolean;
    error: string | null;
  }>({
    scopeKey: '',
    snapshot: null,
    loading: true,
    error: null,
  });

  const selectedHash = scopeKind === 'api_key' ? apiKeyHash.trim() : '';

  const request = useMemo<AnalyticsWrappedRequest | null>(() => {
    if (!enabled) return null;
    return {
      mode: 'calendar_year',
      year,
      timezone: timezone || 'UTC',
      scope: selectedHash
        ? { kind: 'api_key', api_key_hash: selectedHash }
        : { kind: 'instance' },
    };
  }, [enabled, selectedHash, timezone, year]);

  const scopeKey = useMemo(
    () => (request ? `${serviceBase ?? ''}::${JSON.stringify(request)}::${reloadNonce}` : ''),
    [reloadNonce, request, serviceBase]
  );

  useEffect(() => {
    if (!enabled || !serviceBase) return;
    let active = true;
    usageServiceApi.getApiKeyAliases(serviceBase, managementKey).then(
      ({ items }) => {
        if (active) setApiKeyAliases(items);
      },
      () => {
        if (active) setApiKeyAliases([]);
      }
    );
    return () => {
      active = false;
    };
  }, [enabled, managementKey, serviceBase]);

  useEffect(() => {
    if (!enabled || !serviceBase || !request) return;
    const controller = new AbortController();
    const key = scopeKey;

    monitoringAnalyticsApi
      .getAnalyticsWrappedStory(serviceBase, managementKey, request, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        setState({
          scopeKey: key,
          snapshot: res,
          loading: false,
          error: null,
        });
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        const msg = err instanceof Error ? err.message : String(err ?? 'Failed to load story');
        setState({
          scopeKey: key,
          snapshot: null,
          loading: false,
          error: msg,
        });
      });

    return () => {
      controller.abort();
    };
  }, [enabled, managementKey, request, scopeKey, serviceBase]);

  const refresh = useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  const currentSnapshot = state.scopeKey === scopeKey ? state.snapshot : null;
  const currentError = state.scopeKey === scopeKey ? state.error : null;
  const currentLoading = state.scopeKey !== scopeKey ? Boolean(enabled && serviceBase) : state.loading;

  return {
    snapshot: currentSnapshot,
    loading: currentLoading,
    error: currentError,
    apiKeyAliases,
    refresh,
  };
}
