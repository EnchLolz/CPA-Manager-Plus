export type HistoricalBackfillLifecycleStatus =
  | 'pending'
  | 'running'
  | 'paused'
  | 'verifying'
  | 'completed'
  | 'failed';

export interface UsageServiceHistoricalBackfillStatus {
  status: HistoricalBackfillLifecycleStatus;
  totalEvents: number;
  hotCopiedEvents: number;
  copiedEvents: number;
  skippedDuplicates: number;
  percent: number;
  hotCutoffTimestampMs: number;
  startedAtMs?: number;
  updatedAtMs: number;
  completedAtMs?: number;
  verifiedAtMs?: number;
  lastError?: string;
  canRemoveSourceMount: boolean;
}

export function isHistoricalBackfillActive(backfill?: UsageServiceHistoricalBackfillStatus) {
  return backfill?.status === 'pending' || backfill?.status === 'running' ||
    backfill?.status === 'paused' || backfill?.status === 'verifying';
}

export function normalizeHistoricalBackfillPercent(backfill?: UsageServiceHistoricalBackfillStatus) {
  if (!backfill) return 0;
  if (backfill.status === 'completed') return 100;
  const percent = Number.isFinite(backfill.percent)
    ? backfill.percent
    : (backfill.copiedEvents / backfill.totalEvents) * 100;
  return Number.isFinite(percent) ? Math.max(0, Math.min(99.9, percent)) : 0;
}
