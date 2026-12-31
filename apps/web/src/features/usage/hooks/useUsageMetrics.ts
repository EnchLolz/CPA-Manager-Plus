import { useCallback, useEffect, useRef, useState } from 'react';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { useIsRouteActive } from '@/router/routeActivity';
import { useAuthStore } from '@/stores';
import { activityRefreshFrom, heatmapStart, mergeHours } from '../model/healthModel';
import { buildUsageRequest, type UsageRange } from '../model/usageModel';
import {
  fetchActivity,
  fetchFailureReasons,
  fetchLiveUsage,
  fetchUsageMetrics,
  type ActivityHour,
  type FailureReason,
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
const ACTIVITY_REFRESH_MS = 60_000;

export interface UsageData {
  range: UsageRange;
  request: UsageRequest;
  rows: UsageRow[];
  costUnavailable: boolean;
}

export interface ActivityData {
  /** The latest 90 days, hour by hour. */
  hours: ActivityHour[];
  costUnavailable: boolean;
  loadedAtMs: number;
}

export interface UsageMetricsState {
  /** The last loaded range. It stays up while another one loads. */
  data: UsageData | null;
  live: LiveUsage | null;
  activity: ActivityData | null;
  /** Why requests in the range failed, or null while unknown. */
  failureReasons: { range: UsageRange; reasons: FailureReason[] } | null;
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
  const ready = Boolean(base);
  const [data, setData] = useState<UsageData | null>(null);
  const [live, setLive] = useState<LiveUsage | null>(null);
  const [activity, setActivity] = useState<ActivityData | null>(null);
  const [failureReasons, setFailureReasons] = useState<UsageMetricsState['failureReasons']>(null);
  const [activityError, setActivityError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const inFlight = useRef<AbortController | null>(null);
  // The page stays mounted while another one is open; it must not poll then.
  const isActive = useIsRouteActive();
  const active = useRef(isActive);
  useEffect(() => {
    active.current = isActive;
  }, [isActive]);
  const activityLoaded = useRef<{ base: string; hours: ActivityHour[] } | null>(null);

  const load = useCallback(async () => {
    if (!ready) return;
    inFlight.current?.abort();
    const controller = new AbortController();
    inFlight.current = controller;
    const request = buildUsageRequest(range, Date.now());
    setLoading(true);
    // Reading why old requests failed can be slow, so nothing else waits for it.
    fetchFailureReasons(base, managementKey, request, controller.signal)
      .then((reasons) => {
        if (!controller.signal.aborted) setFailureReasons({ range, reasons });
      })
      .catch(() => {
        // The failure rate still shows; the next refresh tries the reasons again.
      });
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

  // Only the first load reads the whole quarter. Older hours no longer change.
  const loadActivity = useCallback(async () => {
    if (!ready) return;
    const nowMs = Date.now();
    const startMs = heatmapStart(nowMs);
    const known = activityLoaded.current?.base === base ? activityLoaded.current.hours : null;
    const fromMs = known ? activityRefreshFrom(nowMs) : startMs;
    try {
      const response = await fetchActivity(base, managementKey, fromMs, nowMs);
      const hours = known ? mergeHours(known, response.hours, fromMs, startMs) : response.hours;
      activityLoaded.current = { base, hours };
      setActivity({ hours, costUnavailable: response.cost_unavailable, loadedAtMs: nowMs });
      setActivityError(null);
    } catch (loadError) {
      setActivityError(messageOf(loadError));
    }
  }, [base, managementKey, ready]);

  useEffect(() => {
    void Promise.resolve().then(loadActivity);
    const timer = window.setInterval(() => {
      if (!document.hidden && active.current) void loadActivity();
    }, ACTIVITY_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [loadActivity]);

  useEffect(() => {
    void Promise.resolve().then(load);
    const timer = window.setInterval(() => {
      if (!document.hidden && active.current) void load();
    }, REFRESH_MS[range]);
    return () => {
      window.clearInterval(timer);
      inFlight.current?.abort();
    };
  }, [load, range]);

  useEffect(() => {
    void Promise.resolve().then(loadLive);
    const timer = window.setInterval(() => {
      if (!document.hidden && active.current) void loadLive();
    }, LIVE_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [loadLive]);

  const refresh = useCallback(async () => {
    await Promise.all([load(), loadLive(), loadActivity()]);
  }, [load, loadActivity, loadLive]);
  useHeaderRefresh(refresh);

  const unavailable = !ready && !availability.checking;
  return {
    data,
    live,
    activity,
    failureReasons,
    loading: !unavailable && loading,
    error: unavailable
      ? 'Usage needs the manager server, which did not answer.'
      : (error ?? activityError),
  };
}
