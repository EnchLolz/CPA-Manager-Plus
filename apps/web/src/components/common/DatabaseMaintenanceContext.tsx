import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { isHistoricalBackfillActive } from '@/services/api/historicalBackfill';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type UsageServiceDatabaseMaintenanceStatus,
  type UsageServiceStatus,
} from '@/services/api/usageService';
import { useAuthStore } from '@/stores';
import {
  DatabaseMaintenanceContext,
  isDatabaseMaintenanceExecutionActive,
  isDatabaseMaintenanceExecutionRegression,
  type DatabaseMaintenanceContextValue,
} from './useDatabaseMaintenance';

export const DATABASE_MAINTENANCE_ACTIVE_REFRESH_INTERVAL_MS = 2_000;
export const DATABASE_MAINTENANCE_REFRESH_INTERVAL_MS = 60_000;
export const HISTORICAL_BACKFILL_REFRESH_INTERVAL_MS = 10_000;

const readErrorMessage = (error: unknown): string =>
  error instanceof Error ? error.message : typeof error === 'string' ? error : String(error);

const readMaintenanceFromError = (
  error: unknown
): UsageServiceDatabaseMaintenanceStatus | null => {
  if (!error || typeof error !== 'object') return null;
  const payload =
    'data' in error && error.data !== undefined
      ? error.data
      : 'details' in error
        ? error.details
        : undefined;
  if (!payload || typeof payload !== 'object' || !('databaseMaintenance' in payload)) return null;
  const maintenance = payload.databaseMaintenance;
  if (!maintenance || typeof maintenance !== 'object' || !('required' in maintenance)) return null;
  if (typeof maintenance.required !== 'boolean') return null;
  return maintenance as UsageServiceDatabaseMaintenanceStatus;
};

type ContextSnapshot = {
  scope: { base: string; key: string };
  status: UsageServiceStatus | null;
  loading: boolean;
  error: string;
  archiveBlockedByConflict: boolean;
  actionPending: boolean;
  actionError: string;
  actionErrorCode: string;
  bannerCollapsed: boolean;
};

const emptySnapshot = (scope: { base: string; key: string }): ContextSnapshot => ({
  scope,
  status: null,
  loading: false,
  error: '',
  archiveBlockedByConflict: false,
  actionPending: false,
  actionError: '',
  actionErrorCode: '',
  bannerCollapsed: false,
});

export function DatabaseMaintenanceProvider({ children }: { children: ReactNode }) {
  const managementKey = useAuthStore((state) => state.managementKey);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const { checking, managerServiceAvailable, managerServiceBase } = usePanelFeatureAvailability();
  const scope = useMemo(
    () =>
      !__PANEL_LITE__ &&
      !checking &&
      connectionStatus === 'connected' &&
      managerServiceAvailable &&
      managerServiceBase &&
      managementKey
        ? { base: managerServiceBase, key: managementKey }
        : null,
    [checking, connectionStatus, managerServiceAvailable, managerServiceBase, managementKey]
  );
  const [snapshot, setSnapshot] = useState<ContextSnapshot | null>(null);
  const current = snapshot?.scope === scope ? snapshot : null;
  const status = current?.status ?? null;
  const loading = current?.loading ?? false;
  const error = current?.error ?? '';
  const archiveBlockedByConflict = current?.archiveBlockedByConflict ?? false;
  const actionPending = current?.actionPending ?? false;
  const actionError = current?.actionError ?? '';
  const actionErrorCode = current?.actionErrorCode ?? '';
  const bannerCollapsed = current?.bannerCollapsed ?? false;
  const canControl = scope !== null;
  const maintenanceActive = isDatabaseMaintenanceExecutionActive(
    status?.databaseMaintenance?.execution
  );
  const backfillActive = isHistoricalBackfillActive(status?.historicalBackfill);
  const inFlight = useRef<{
    scope: NonNullable<typeof scope>;
    promise: Promise<UsageServiceStatus | null>;
  } | null>(null);
  const mutationInFlight = useRef<NonNullable<typeof scope> | null>(null);
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const currentOperationIdRef = useRef('');
  currentOperationIdRef.current = status?.databaseMaintenance?.execution?.operationId ?? '';

  const refresh = useCallback<DatabaseMaintenanceContextValue['refresh']>(
    (options) => {
      if (typeof window === 'undefined' || !scope) return Promise.resolve();
      const archiveConflict = options?.archiveConflict === true;
      // A pre-conflict response cannot establish that the server gate is now clear.
      if (!archiveConflict && inFlight.current?.scope === scope) return inFlight.current.promise;

      setSnapshot((previous) => {
        const base = previous?.scope === scope ? previous : emptySnapshot(scope);
        return {
          ...base,
          loading: true,
          error: '',
          archiveBlockedByConflict: archiveConflict || base.archiveBlockedByConflict,
        };
      });
      const promise = Promise.resolve().then(async () => {
        if (inFlight.current?.promise !== promise) return null;
        try {
          const nextStatus = await usageServiceApi.getStatus(
            scope.base,
            scope.key,
            'database-maintenance'
          );
          if (inFlight.current?.promise !== promise) return null;
          setSnapshot((previous) => {
            const base = previous?.scope === scope ? previous : emptySnapshot(scope);
            const prevMaintenance = base.status?.databaseMaintenance;
            const nextMaintenance = nextStatus?.databaseMaintenance;
            const keepPreviousMaintenance = isDatabaseMaintenanceExecutionRegression(
              prevMaintenance?.execution,
              nextMaintenance?.execution
            );
            const effectiveMaintenance = keepPreviousMaintenance ? prevMaintenance : nextMaintenance;
            const clearActionError =
              isDatabaseMaintenanceExecutionActive(effectiveMaintenance?.execution) ||
              !effectiveMaintenance?.required;
            return {
              ...base,
              status: keepPreviousMaintenance
                ? { ...nextStatus, databaseMaintenance: prevMaintenance }
                : nextStatus,
              loading: false,
              error: '',
              archiveBlockedByConflict: false,
              actionError: clearActionError ? '' : base.actionError,
              actionErrorCode: clearActionError ? '' : base.actionErrorCode,
            };
          });
          return nextStatus;
        } catch (nextError: unknown) {
          if (inFlight.current?.promise !== promise) return null;
          setSnapshot((previous) => {
            const base = previous?.scope === scope ? previous : emptySnapshot(scope);
            return {
              ...base,
              loading: false,
              error: readErrorMessage(nextError),
            };
          });
          return null;
        } finally {
          if (inFlight.current?.promise === promise) inFlight.current = null;
        }
      });
      inFlight.current = { scope, promise };
      return promise;
    },
    [scope]
  );

  const applyMaintenanceUpdate = useCallback(
    (
      targetScope: NonNullable<typeof scope>,
      nextMaintenance: UsageServiceDatabaseMaintenanceStatus,
      overrides: Partial<Pick<ContextSnapshot, 'actionPending' | 'actionError' | 'actionErrorCode' | 'bannerCollapsed'>> = {}
    ) => {
      // Invalidate any status GET started before this mutation settled so an older response cannot regress UI state.
      if (inFlight.current?.scope === targetScope) inFlight.current = null;
      setSnapshot((previous) => {
        const base = previous?.scope === targetScope ? previous : emptySnapshot(targetScope);
        const prevMaintenance = base.status?.databaseMaintenance;
        const keepPreviousMaintenance = isDatabaseMaintenanceExecutionRegression(
          prevMaintenance?.execution,
          nextMaintenance.execution
        );
        return {
          ...base,
          status: {
            ...(base.status ?? {}),
            databaseMaintenance: keepPreviousMaintenance ? prevMaintenance : nextMaintenance,
          },
          loading: false,
          ...overrides,
        };
      });
    },
    []
  );

  const setBannerCollapsed = useCallback(
    (collapsed: boolean) => {
      if (!scope || scopeRef.current !== scope) return;
      setSnapshot((previous) => {
        if (scopeRef.current !== scope) return previous;
        const base = previous?.scope === scope ? previous : emptySnapshot(scope);
        if (base.bannerCollapsed === collapsed) return base;
        return { ...base, bannerCollapsed: collapsed };
      });
    },
    [scope]
  );

  const runMaintenance = useCallback<NonNullable<DatabaseMaintenanceContextValue['runMaintenance']>>(
    async (options) => {
      if (!scope || mutationInFlight.current === scope) return null;
      mutationInFlight.current = scope;
      setSnapshot((previous) => {
        const base = previous?.scope === scope ? previous : emptySnapshot(scope);
        return { ...base, actionPending: true, actionError: '', actionErrorCode: '' };
      });
      try {
        const response = await usageServiceApi.runDatabaseMaintenance(
          scope.base,
          scope.key,
          options
        );
        if (scopeRef.current !== scope) return null;
        const nextMaintenance = response?.databaseMaintenance;
        if (nextMaintenance) {
          applyMaintenanceUpdate(scope, nextMaintenance, {
            actionPending: false,
            actionError: '',
            actionErrorCode: '',
            bannerCollapsed: false,
          });
          return nextMaintenance;
        }
        setSnapshot((previous) => {
          const base = previous?.scope === scope ? previous : emptySnapshot(scope);
          return { ...base, actionPending: false, bannerCollapsed: false };
        });
        void refresh();
        return null;
      } catch (nextError: unknown) {
        if (scopeRef.current !== scope) return null;
        const code = getUsageServiceErrorCode(nextError);
        const message = readErrorMessage(nextError);
        const nextMaintenance = readMaintenanceFromError(nextError);
        if (nextMaintenance) {
          applyMaintenanceUpdate(scope, nextMaintenance, {
            actionPending: false,
            actionError: message,
            actionErrorCode: code,
          });
        } else {
          setSnapshot((previous) => {
            const base = previous?.scope === scope ? previous : emptySnapshot(scope);
            return {
              ...base,
              actionPending: false,
              actionError: message,
              actionErrorCode: code,
            };
          });
        }
        return nextMaintenance;
      } finally {
        if (mutationInFlight.current === scope) mutationInFlight.current = null;
      }
    },
    [scope, applyMaintenanceUpdate, refresh]
  );

  const cancelMaintenance = useCallback<
    NonNullable<DatabaseMaintenanceContextValue['cancelMaintenance']>
  >(async () => {
    const operationId = currentOperationIdRef.current.trim();
    if (!scope || !operationId || mutationInFlight.current === scope) return null;
    mutationInFlight.current = scope;
    setSnapshot((previous) => {
      const base = previous?.scope === scope ? previous : emptySnapshot(scope);
      return { ...base, actionPending: true, actionError: '', actionErrorCode: '' };
    });
    try {
      const response = await usageServiceApi.cancelDatabaseMaintenance(
        scope.base,
        scope.key,
        operationId
      );
      if (scopeRef.current !== scope) return null;
      const nextMaintenance = response?.databaseMaintenance;
      if (nextMaintenance) {
        applyMaintenanceUpdate(scope, nextMaintenance, {
          actionPending: false,
          actionError: '',
          actionErrorCode: '',
        });
        return nextMaintenance;
      }
      setSnapshot((previous) => {
        const base = previous?.scope === scope ? previous : emptySnapshot(scope);
        return { ...base, actionPending: false };
      });
      void refresh();
      return null;
    } catch (nextError: unknown) {
      if (scopeRef.current !== scope) return null;
      const code = getUsageServiceErrorCode(nextError);
      const message = readErrorMessage(nextError);
      const nextMaintenance = readMaintenanceFromError(nextError);
      if (nextMaintenance) {
        applyMaintenanceUpdate(scope, nextMaintenance, {
          actionPending: false,
          actionError: message,
          actionErrorCode: code,
        });
      } else {
        setSnapshot((previous) => {
          const base = previous?.scope === scope ? previous : emptySnapshot(scope);
          return {
            ...base,
            actionPending: false,
            actionError: message,
            actionErrorCode: code,
          };
        });
      }
      if (code === 'operation_mismatch') void refresh();
      return nextMaintenance;
    } finally {
      if (mutationInFlight.current === scope) mutationInFlight.current = null;
    }
  }, [scope, applyMaintenanceUpdate, refresh]);

  useEffect(() => {
    void refresh();
    return () => {
      if (inFlight.current?.scope === scope) inFlight.current = null;
      if (mutationInFlight.current === scope) mutationInFlight.current = null;
    };
  }, [scope, refresh]);

  useEffect(() => {
    if (typeof window === 'undefined' || !scope) return;
    const interval = maintenanceActive
      ? DATABASE_MAINTENANCE_ACTIVE_REFRESH_INTERVAL_MS
      : backfillActive
        ? HISTORICAL_BACKFILL_REFRESH_INTERVAL_MS
        : DATABASE_MAINTENANCE_REFRESH_INTERVAL_MS;
    const timer = window.setInterval(() => {
      if (typeof document === 'undefined' || document.visibilityState === 'visible') void refresh();
    }, interval);
    return () => window.clearInterval(timer);
  }, [maintenanceActive, backfillActive, scope, refresh]);

  useEffect(() => {
    if (typeof document === 'undefined' || !scope) return;
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') void refresh();
    };
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => document.removeEventListener('visibilitychange', handleVisibilityChange);
  }, [scope, refresh]);

  const value = useMemo<DatabaseMaintenanceContextValue>(
    () => ({
      status,
      loading,
      error,
      archiveBlockedByConflict,
      actionPending,
      actionError,
      actionErrorCode,
      bannerCollapsed,
      canControl,
      setBannerCollapsed,
      refresh,
      runMaintenance,
      cancelMaintenance,
    }),
    [
      status,
      loading,
      error,
      archiveBlockedByConflict,
      actionPending,
      actionError,
      actionErrorCode,
      bannerCollapsed,
      canControl,
      setBannerCollapsed,
      refresh,
      runMaintenance,
      cancelMaintenance,
    ]
  );

  return (
    <DatabaseMaintenanceContext.Provider value={value}>
      {children}
    </DatabaseMaintenanceContext.Provider>
  );
}
