import { authFilesApi, dashboardApi, usageServiceApi } from '@/services/api';
import {
  DEFAULT_SWR_STALE_TIME_MS,
  buildSwrScopeKey,
  prefetchSwr,
} from '@/services/cache/swrCache';
import { useConfigStore } from '@/stores';
import { createConnectionFingerprint } from '@/utils/connectionFingerprint';
import { assertValidAuthFileInventoryResponse } from '@/utils/authFileRecordValidation';

export const NAV_HOVER_INTENT_MS = 100;
export const ROUTE_PREFETCH_COOLDOWN_MS = 2_500;
export const IDLE_PREWARM_DELAY_MS = 2_500;
export const IDLE_PREWARM_ROUTES = ['/accounts', '/monitoring', '/usage-analytics'] as const;

export interface RoutePrefetchContext {
  apiBase: string;
  managementKey: string;
  managerServiceBase?: string | null;
  requestMonitoringAvailable?: boolean;
  modelPricesAvailable?: boolean;
  usageMaintenanceAvailable?: boolean;
}

const normalizeRoutePath = (pathname: string): string => {
  const trimmed =
    pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname;
  return trimmed || '/';
};

const getTodayStartMs = (): number => {
  const now = new Date();
  return new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
};

export const shouldSkipIdlePrewarm = (): boolean => {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return true;
  }
  if (document.visibilityState === 'hidden') {
    return true;
  }
  if (
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(max-width: 767px)').matches
  ) {
    return true;
  }
  const connection = (
    navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }
  ).connection;
  if (connection?.saveData) {
    return true;
  }
  return false;
};

export function prefetchRouteData(pathname: string, context: RoutePrefetchContext): void {
  const normalizedPath = normalizeRoutePath(pathname);
  const apiBase = (context.apiBase ?? '').trim();
  const managementKey = (context.managementKey ?? '').trim();
  const managerServiceBase = (context.managerServiceBase ?? '').trim();
  if (!apiBase && !managerServiceBase) {
    return;
  }

  const prefetchOptions = {
    staleTimeMs: DEFAULT_SWR_STALE_TIME_MS,
    cooldownMs: ROUTE_PREFETCH_COOLDOWN_MS,
  };

  // Personal fork: "/" is Overview, which loads its own data.
  if (normalizedPath === '/dashboard') {
    void useConfigStore.getState().fetchConfig().catch(() => {});
    if (managerServiceBase && managementKey && context.requestMonitoringAvailable !== false) {
      const scopeKey = buildSwrScopeKey([apiBase, managerServiceBase, managementKey]);
      void prefetchSwr(
        scopeKey,
        ['dashboard-summary'],
        () =>
          dashboardApi.getSummary(managerServiceBase, managementKey, {
            todayStartMs: getTodayStartMs(),
            nowMs: Date.now(),
            topModels: 5,
            recentFailures: 5,
          }),
        prefetchOptions
      );
    }
    return;
  }

  if (normalizedPath === '/accounts') {
    if (!apiBase) return;
    const connectionFingerprint = createConnectionFingerprint(apiBase, managementKey) ?? '';
    const scopeKey = buildSwrScopeKey([apiBase, managementKey, connectionFingerprint]);
    void prefetchSwr(
      scopeKey,
      ['auth-files-list'],
      async () => {
        const response = await authFilesApi.list({ apiBase, managementKey });
        return assertValidAuthFileInventoryResponse(response);
      },
      prefetchOptions
    );
    return;
  }

  if (normalizedPath === '/ai-providers' || normalizedPath === '/system/runtime') {
    void useConfigStore.getState().fetchConfig().catch(() => {});
    if (normalizedPath === '/system/runtime' && managerServiceBase && managementKey) {
      const runtimeScopeKey = buildSwrScopeKey([apiBase, managementKey, managerServiceBase]);
      void prefetchSwr(
        runtimeScopeKey,
        ['runtime-usage-status'],
        () => usageServiceApi.getStatus(managerServiceBase, managementKey),
        prefetchOptions
      );
    }
    return;
  }

  if (
    normalizedPath === '/monitoring' ||
    normalizedPath === '/usage-analytics' ||
    normalizedPath === '/model-prices'
  ) {
    void useConfigStore.getState().fetchConfig().catch(() => {});
    if (managerServiceBase && managementKey && context.modelPricesAvailable !== false) {
      const modelPricesScopeKey = buildSwrScopeKey([
        JSON.stringify([apiBase, managementKey, managerServiceBase]),
      ]);
      void prefetchSwr(
        modelPricesScopeKey,
        ['model-prices'],
        async () => {
          const response = await usageServiceApi.getModelPrices(managerServiceBase, managementKey);
          return {
            prices: response?.prices ?? {},
            revision: response?.revision,
            revisionKnown: true,
          };
        },
        prefetchOptions
      );
      void prefetchSwr(
        modelPricesScopeKey,
        ['api-key-aliases'],
        async () => {
          const response = await usageServiceApi.getApiKeyAliases(
            managerServiceBase,
            managementKey
          );
          return Array.isArray(response?.items) ? response.items : [];
        },
        prefetchOptions
      );
      if (normalizedPath === '/model-prices') {
        void prefetchSwr(
          modelPricesScopeKey,
          ['model-price-usage-summary'],
          () => usageServiceApi.getModelPriceUsageSummary(managerServiceBase, managementKey),
          prefetchOptions
        );
      }
    }
    return;
  }

  if (normalizedPath === '/usage-maintenance') {
    if (managerServiceBase && managementKey && context.usageMaintenanceAvailable !== false) {
      void useConfigStore.getState().fetchConfig().catch(() => {});
    }
  }
}

export function scheduleIdleRoutePrewarm(
  currentPathname: string,
  context: RoutePrefetchContext
): () => void {
  if (typeof window === 'undefined' || shouldSkipIdlePrewarm()) {
    return () => {};
  }

  const activePath = normalizeRoutePath(currentPathname);
  const targets = IDLE_PREWARM_ROUTES.filter((route) => {
    if (route === activePath) return false;
    if (
      (route === '/monitoring' || route === '/usage-analytics') &&
      context.requestMonitoringAvailable === false
    ) {
      return false;
    }
    return true;
  });

  if (targets.length === 0) {
    return () => {};
  }

  let cancelled = false;
  let idleHandle: number | undefined;
  let fallbackTimer: number | undefined;

  const runTargets = () => {
    if (cancelled || shouldSkipIdlePrewarm()) return;
    for (const target of targets) {
      prefetchRouteData(target, context);
    }
  };

  const delayTimer = window.setTimeout(() => {
    if (cancelled) return;
    const win = window as Window & {
      requestIdleCallback?: (cb: () => void, options?: { timeout?: number }) => number;
      cancelIdleCallback?: (handle: number) => void;
    };
    if (typeof win.requestIdleCallback === 'function') {
      idleHandle = win.requestIdleCallback(runTargets, { timeout: 1_500 });
    } else {
      fallbackTimer = window.setTimeout(runTargets, 0);
    }
  }, IDLE_PREWARM_DELAY_MS);

  return () => {
    cancelled = true;
    window.clearTimeout(delayTimer);
    window.clearTimeout(fallbackTimer);
    if (idleHandle !== undefined) {
      const win = window as Window & { cancelIdleCallback?: (handle: number) => void };
      win.cancelIdleCallback?.(idleHandle);
    }
  };
}
