import { useCallback, useEffect, useRef, useState } from 'react';
import { isDemoMode } from '@/features/demo/demoMode';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { useAuthStore } from '@/stores';
import { buildUsageRequest, type UsageRange } from '../model/usageModel';
import {
  fetchLiveUsage,
  fetchUsageMetrics,
  type LiveUsage,
  type UsageRequest,
  type UsageRow,
} from '../services/usageMetricsApi';

const REFRESH_MS: Record<UsageRange, number> = {
  '24h': 60_000,
  '7d': 5 * 60_000,
  '30d': 5 * 60_000,
  '90d': 5 * 60_000,
};
const LIVE_REFRESH_MS = 30_000;

export interface UsageData {
  range: UsageRange;
  request: UsageRequest;
  rows: UsageRow[];
  costUnavailable: boolean;
}

export interface UsageMetricsState {
  /** The last loaded range. It stays up while another one loads. */
  data: UsageData | null;
  live: LiveUsage | null;
  loading: boolean;
  error: string | null;
}

const messageOf = (error: unknown): string => {
  const server = (error as { response?: { data?: { error?: unknown } } } | null)?.response?.data
    ?.error;
  if (typeof server === 'string' && server) return server;
  return error instanceof Error ? error.message : String(error);
};

export function useUsageMetrics(range: UsageRange): UsageMetricsState {
  const managementKey = useAuthStore((state) => state.managementKey);
  const availability = usePanelFeatureAvailability();
  const base = availability.managerServiceAvailable ? availability.managerServiceBase : '';
  const ready = Boolean(base) || (__DEMO_SITE__ && isDemoMode());
  const [data, setData] = useState<UsageData | null>(null);
  const [live, setLive] = useState<LiveUsage | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const inFlight = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    if (!ready) return;
    inFlight.current?.abort();
    const controller = new AbortController();
    inFlight.current = controller;
    const request = buildUsageRequest(range, Date.now());
    setLoading(true);
    try {
      const response = await fetchUsageMetrics(base, managementKey, request, controller.signal);
      if (controller.signal.aborted) return;
      setData({ range, request, rows: response.rows, costUnavailable: response.cost_unavailable });
      setError(null);
    } catch (loadError) {
      if (controller.signal.aborted) return;
      setError(messageOf(loadError));
    }
    setLoading(false);
  }, [base, managementKey, range, ready]);

  const loadLive = useCallback(async () => {
    if (!ready) return;
    try {
      setLive(await fetchLiveUsage(base, managementKey));
    } catch {
      setLive(null);
    }
  }, [base, managementKey, ready]);

  useEffect(() => {
    void Promise.resolve().then(load);
    const timer = window.setInterval(() => {
      if (!document.hidden) void load();
    }, REFRESH_MS[range]);
    return () => {
      window.clearInterval(timer);
      inFlight.current?.abort();
    };
  }, [load, range]);

  useEffect(() => {
    void Promise.resolve().then(loadLive);
    const timer = window.setInterval(() => {
      if (!document.hidden) void loadLive();
    }, LIVE_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [loadLive]);

  const refresh = useCallback(async () => {
    await Promise.all([load(), loadLive()]);
  }, [load, loadLive]);
  useHeaderRefresh(refresh);

  const unavailable = !ready && !availability.checking;
  return {
    data,
    live,
    loading: !unavailable && loading,
    error: unavailable ? 'Usage needs the manager server, which did not answer.' : error,
  };
}
