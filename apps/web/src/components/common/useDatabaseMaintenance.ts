import { createContext, useContext } from 'react';
import type {
  UsageServiceDatabaseMaintenanceExecution,
  UsageServiceDatabaseMaintenanceRunOptions,
  UsageServiceDatabaseMaintenanceStatus,
  UsageServiceStatus,
} from '@/services/api/usageService';

export type DatabaseMaintenanceTranslateFn = (
  key: string,
  options?: Record<string, unknown>
) => string;

export interface DatabaseMaintenanceContextValue {
  status: UsageServiceStatus | null;
  loading: boolean;
  error: string;
  archiveBlockedByConflict?: boolean;
  actionPending?: boolean;
  actionError?: string;
  actionErrorCode?: string;
  bannerCollapsed?: boolean;
  canControl?: boolean;
  setBannerCollapsed?: (collapsed: boolean) => void;
  refresh: (options?: { archiveConflict: true }) => Promise<UsageServiceStatus | null | void>;
  runMaintenance?: (
    options?: UsageServiceDatabaseMaintenanceRunOptions
  ) => Promise<UsageServiceDatabaseMaintenanceStatus | null>;
  cancelMaintenance?: () => Promise<UsageServiceDatabaseMaintenanceStatus | null>;
}

const KNOWN_BLOCKED_REASON_CODES: Record<string, true> = {
  self_update_active: true,
  archive_active: true,
  historical_backfill_active: true,
  insufficient_disk_space: true,
  subscribe_mode: true,
  retention_unverified: true,
  retention_budget_too_short: true,
  startup_write_freeze: true,
  offline_only_items: true,
  pending_receipts: true,
};

const KNOWN_ERROR_CODES: Record<string, true> = {
  disk_full: true,
  sqlite_busy: true,
  step_failed: true,
  quiesce_timeout: true,
  collector_backlog_deferred: true,
  preempted_by_self_update: true,
  cancelled: true,
  database_maintenance_active: true,
  self_update_active: true,
  archive_active: true,
  historical_backfill_active: true,
  subscribe_gap_ack_required: true,
  offline_maintenance_required: true,
  insufficient_disk_space: true,
  startup_write_freeze: true,
  operation_mismatch: true,
};

export const isDatabaseMaintenanceExecutionActive = (
  execution?: UsageServiceDatabaseMaintenanceExecution | null
): boolean =>
  execution?.state === 'auto_pending' ||
  execution?.state === 'running' ||
  execution?.state === 'pausing';

const EXECUTION_STATE_RANK: Record<string, number> = {
  idle: 0,
  auto_pending: 1,
  running: 2,
  pausing: 3,
  completed: 4,
  failed: 4,
  offline_only: 4,
};

export const isDatabaseMaintenanceExecutionRegression = (
  current?: UsageServiceDatabaseMaintenanceExecution | null,
  incoming?: UsageServiceDatabaseMaintenanceExecution | null
): boolean => {
  const currentId = current?.operationId?.trim() ?? '';
  const incomingId = incoming?.operationId?.trim() ?? '';
  if (!current || !incoming || !currentId || currentId !== incomingId) {
    return false;
  }
  const currentRank = EXECUTION_STATE_RANK[current.state] ?? -1;
  const incomingRank = EXECUTION_STATE_RANK[incoming.state] ?? -1;
  if (incomingRank < currentRank) return true;
  if (incomingRank > currentRank) return false;
  if (current.cancelRequested && !incoming.cancelRequested) return true;
  if (normalizeMaintenanceCount(incoming.completedSteps) < normalizeMaintenanceCount(current.completedSteps)) {
    return true;
  }
  const currentUpdated = normalizeMaintenanceCount(current.updatedAtMs);
  const incomingUpdated = normalizeMaintenanceCount(incoming.updatedAtMs);
  if (currentUpdated > 0 && incomingUpdated > 0 && incomingUpdated < currentUpdated) {
    return true;
  }
  return false;
};

export const isUpdatesPagePath = (pathname: string, hash = ''): boolean => {
  const normalizedPath = pathname.split('?')[0].split('#')[0];
  if (/(?:^|\/)system\/updates\/?$/.test(normalizedPath)) return true;
  const normalizedHash = hash.replace(/^#/, '').split('?')[0];
  return /(?:^|\/)system\/updates\/?$/.test(normalizedHash);
};

export const shouldSuppressMaintenanceBannerForRoute = (
  maintenance: UsageServiceDatabaseMaintenanceStatus | null | undefined,
  pathname: string,
  hash = ''
): boolean => Boolean(maintenance?.execution && isUpdatesPagePath(pathname, hash));

export const normalizeMaintenanceCount = (value: number | undefined): number =>
  Number.isFinite(value) && Number(value) >= 0 ? Number(value) : 0;

export const formatMaintenanceCount = (value: number | undefined, locale: string): string =>
  normalizeMaintenanceCount(value).toLocaleString(locale);

export const getDatabaseMaintenanceProgressPercent = (
  execution?: UsageServiceDatabaseMaintenanceExecution | null
): number => {
  if (!execution) return 0;
  const total = normalizeMaintenanceCount(execution.totalSteps);
  if (total <= 0) return execution.state === 'completed' ? 100 : 0;
  const completed = normalizeMaintenanceCount(execution.completedSteps);
  return Math.max(0, Math.min(100, Math.round((completed / total) * 100)));
};

export const resolveDatabaseMaintenanceReasonLabel = (
  code: string | undefined,
  t: DatabaseMaintenanceTranslateFn
): string => {
  const trimmed = typeof code === 'string' ? code.trim() : '';
  if (!trimmed) return '';
  if (Object.prototype.hasOwnProperty.call(KNOWN_BLOCKED_REASON_CODES, trimmed)) {
    return t(`database_maintenance.reason_${trimmed}`, { defaultValue: trimmed });
  }
  return '';
};

export const resolveDatabaseMaintenanceErrorLabel = (
  code: string | undefined,
  fallback: string | undefined,
  t: DatabaseMaintenanceTranslateFn
): string => {
  const trimmedCode = typeof code === 'string' ? code.trim() : '';
  if (trimmedCode && Object.prototype.hasOwnProperty.call(KNOWN_ERROR_CODES, trimmedCode)) {
    return t(`database_maintenance.error_${trimmedCode}`, {
      defaultValue: fallback?.trim() || t('usage_service_errors.request_failed'),
    });
  }
  return fallback?.trim() || '';
};

export const DatabaseMaintenanceContext = createContext<DatabaseMaintenanceContextValue | null>(
  null
);

export function useDatabaseMaintenance(): DatabaseMaintenanceContextValue {
  const context = useContext(DatabaseMaintenanceContext);
  if (context) return context;

  return {
    status: null,
    loading: false,
    error: '',
    actionPending: false,
    actionError: '',
    actionErrorCode: '',
    bannerCollapsed: false,
    canControl: false,
    setBannerCollapsed: () => {},
    refresh: async () => {},
    runMaintenance: async () => null,
    cancelMaintenance: async () => null,
  };
}
