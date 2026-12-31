export type CredentialHistoryRunState = 'idle' | 'waiting' | 'scanning' | 'complete' | 'failed';

export type CredentialHistoryWaitingReason = 'upgrade_verification' | 'awaiting_new_usage';

export type CredentialHistoryGateReason = 'upgrade_incomplete' | 'backfill_incomplete';

export type CredentialHistoryDisplayMode = 'masked' | 'full';

export type CredentialHistoryScanSummary = {
  totalFiles: number;
  pendingFiles: number;
  waitingUsageFiles: number;
  completedFiles: number;
  discovering?: boolean;
};
export type CredentialHistoryItemState =
  | 'auto_linked'
  | 'confirmed'
  | 'needs_review'
  | 'blocked'
  | 'revoked'
  | 'already_linked'
  | 'deferred';

export type CredentialHistoryReasonCode =
  | 'stable_account_match'
  | 'ambiguous_generations'
  | 'multiple_active_bindings'
  | 'insufficient_identity_evidence'
  | 'identity_conflict'
  | 'overlapping_activity_window'
  | 'evidence_warning'
  | 'awaiting_new_usage'
  | 'existing_lineage'
  | 'existing_lineage_conflict'
  | 'operator_revoked'
  | 'existing_lineage_revoked'
  | 'evidence_changed'
  | 'operator_confirmed';

export type CredentialHistoryBadgeTone = 'success' | 'info' | 'warning' | 'danger' | 'neutral';

export type CredentialHistoryItem = {
  id: string;
  provider: string;
  account: string;
  fullAccount?: string;
  oldIndex: string;
  newIndex: string;
  state: CredentialHistoryItemState | string;
  reason: CredentialHistoryReasonCode | string;
  oldCalls: number;
  newCalls: number;
  oldTokens: number;
  newTokens: number;
  oldFirstMs: number;
  oldLastMs: number;
  newFirstMs: number;
  newLastMs: number;
  revision: number;
};

export type CredentialHistoryStatus = {
  state: CredentialHistoryRunState | string;
  waitingReason?: CredentialHistoryWaitingReason | string;
  gateReason?: CredentialHistoryGateReason | string;
  summary?: CredentialHistoryScanSummary;
  revision: number;
  items: CredentialHistoryItem[];
};
export type CredentialHistoryActionRequest = {
  id: string;
  revision: number;
};

export type CredentialHistoryActionResponse = {
  ok: boolean;
};

export type CredentialHistorySummaryCounts = {
  total: number;
  autoLinked: number;
  confirmed: number;
  needsReview: number;
  blocked: number;
  revoked: number;
  alreadyLinked: number;
  deferred: number;
};

export const CREDENTIAL_HISTORY_RUN_STATES = [
  'idle',
  'waiting',
  'scanning',
  'complete',
  'failed',
] as const satisfies readonly CredentialHistoryRunState[];

export const CREDENTIAL_HISTORY_ITEM_STATES = [
  'auto_linked',
  'confirmed',
  'needs_review',
  'blocked',
  'revoked',
  'already_linked',
  'deferred',
] as const satisfies readonly CredentialHistoryItemState[];

export const CREDENTIAL_HISTORY_REASON_CODES = [
  'stable_account_match',
  'ambiguous_generations',
  'multiple_active_bindings',
  'insufficient_identity_evidence',
  'identity_conflict',
  'overlapping_activity_window',
  'evidence_warning',
  'awaiting_new_usage',
  'existing_lineage',
  'existing_lineage_conflict',
  'operator_revoked',
  'existing_lineage_revoked',
  'evidence_changed',
  'operator_confirmed',
] as const satisfies readonly CredentialHistoryReasonCode[];

const RUN_STATE_SET = new Set<string>(CREDENTIAL_HISTORY_RUN_STATES);
const ITEM_STATE_SET = new Set<string>(CREDENTIAL_HISTORY_ITEM_STATES);
const REASON_CODE_SET = new Set<string>(CREDENTIAL_HISTORY_REASON_CODES);

const isPlainRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value);

const readTrimmedString = (value: unknown): string =>
  typeof value === 'string' ? value.trim() : '';

const readNonNegativeSafeInt = (value: unknown): number | null => {
  if (typeof value !== 'number' || !Number.isFinite(value)) return null;
  const truncated = Math.trunc(value);
  if (truncated < 0 || !Number.isSafeInteger(truncated) || truncated !== value) return null;
  return truncated;
};

const readNonNegativeMetric = (value: unknown): number => {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return 0;
  return Math.trunc(value);
};

export const isValidCredentialHistoryActionRequest = (
  request: CredentialHistoryActionRequest
): boolean =>
  typeof request.id === 'string' &&
  request.id.trim().length > 0 &&
  typeof request.revision === 'number' &&
  Number.isSafeInteger(request.revision) &&
  request.revision > 0;

export const normalizeCredentialHistoryItem = (raw: unknown): CredentialHistoryItem | null => {
  if (!isPlainRecord(raw)) return null;
  const id = readTrimmedString(raw.id);
  const state = readTrimmedString(raw.state);
  const parsedRevision = readNonNegativeSafeInt(raw.revision);
  const revision = parsedRevision !== null && parsedRevision > 0 ? parsedRevision : null;
  if (!id || !state || revision === null) return null;
  const fullAccount = readTrimmedString(raw.fullAccount);
  return {
    id,
    provider: readTrimmedString(raw.provider),
    account: readTrimmedString(raw.account),
    ...(fullAccount ? { fullAccount } : {}),
    oldIndex: readTrimmedString(raw.oldIndex),
    newIndex: readTrimmedString(raw.newIndex),
    state,
    reason: readTrimmedString(raw.reason),
    oldCalls: readNonNegativeMetric(raw.oldCalls),
    newCalls: readNonNegativeMetric(raw.newCalls),
    oldTokens: readNonNegativeMetric(raw.oldTokens),
    newTokens: readNonNegativeMetric(raw.newTokens),
    oldFirstMs: readNonNegativeMetric(raw.oldFirstMs),
    oldLastMs: readNonNegativeMetric(raw.oldLastMs),
    newFirstMs: readNonNegativeMetric(raw.newFirstMs),
    newLastMs: readNonNegativeMetric(raw.newLastMs),
    revision,
  };
};

export const normalizeCredentialHistoryStatus = (raw: unknown): CredentialHistoryStatus | null => {
  if (!isPlainRecord(raw)) return null;
  const state = readTrimmedString(raw.state);
  const revision = readNonNegativeSafeInt(raw.revision);
  if (!state || revision === null || !Array.isArray(raw.items)) return null;

  const items: CredentialHistoryItem[] = [];
  for (const entry of raw.items) {
    const normalized = normalizeCredentialHistoryItem(entry);
    if (!normalized) return null;
    items.push(normalized);
  }

  const waitingReason = readTrimmedString(raw.waitingReason);
  const gateReason = readTrimmedString(raw.gateReason);
  let summary: CredentialHistoryScanSummary | undefined;
  if (isPlainRecord(raw.summary)) {
    const totalFiles = readNonNegativeSafeInt(raw.summary.totalFiles);
    const pendingFiles = readNonNegativeSafeInt(raw.summary.pendingFiles);
    const waitingUsageFiles = readNonNegativeSafeInt(raw.summary.waitingUsageFiles);
    const completedFiles = readNonNegativeSafeInt(raw.summary.completedFiles);
    if (
      totalFiles !== null &&
      pendingFiles !== null &&
      waitingUsageFiles !== null &&
      completedFiles !== null
    ) {
      summary = {
        totalFiles,
        pendingFiles,
        waitingUsageFiles,
        completedFiles,
        ...(raw.summary.discovering === true ? { discovering: true } : {}),
      };
    }
  }
  return {
    state,
    ...(waitingReason ? { waitingReason } : {}),
    ...(gateReason ? { gateReason } : {}),
    ...(summary ? { summary } : {}),
    revision,
    items,
  };
};
export const normalizeCredentialHistoryActionResponse = (
  raw: unknown
): CredentialHistoryActionResponse | null => {
  if (!isPlainRecord(raw) || raw.ok !== true) return null;
  return { ok: true };
};

export const isCredentialHistoryStaleError = (error: unknown): boolean => {
  if (!isPlainRecord(error)) return false;
  if ('status' in error && error.status === 409) return true;
  const code = 'code' in error ? error.code : undefined;
  return code === 'history_stale' || code === 'stale' || code === 'conflict';
};

export const isCredentialHistoryUnavailableOrUnauthorizedError = (error: unknown): boolean => {
  if (!isPlainRecord(error) || !('status' in error)) return false;
  const status = error.status;
  return status === 401 || status === 403 || status === 404 || status === 405;
};
export const resolveCredentialHistoryWaitingReason = (
  status: CredentialHistoryStatus | null | undefined
): CredentialHistoryWaitingReason | null => {
  if (status?.state !== 'waiting') return null;
  if (status.waitingReason === 'upgrade_verification') return 'upgrade_verification';
  if (status.waitingReason === 'awaiting_new_usage') return 'awaiting_new_usage';
  return null;
};

export const isCredentialHistoryUpgradeWaiting = (
  status: CredentialHistoryStatus | null | undefined
): boolean => resolveCredentialHistoryWaitingReason(status) === 'upgrade_verification';

export const stripCredentialHistoryFullFields = (
  status: CredentialHistoryStatus
): CredentialHistoryStatus => ({
  ...status,
  items: status.items.map((item) => {
    if (!item.fullAccount) return item;
    const next: CredentialHistoryItem = { ...item };
    delete next.fullAccount;
    return next;
  }),
});

export const isCredentialHistoryRunActive = (
  status: CredentialHistoryStatus | null | undefined
): boolean => status?.state === 'waiting' || status?.state === 'scanning';
const hasValidRevisionTarget = (item: CredentialHistoryItem): boolean =>
  Boolean(item.id.trim()) && Number.isSafeInteger(item.revision) && item.revision > 0;

export const isCredentialHistoryConflictLocked = (item: CredentialHistoryItem): boolean =>
  item.state === 'blocked' ||
  item.reason === 'identity_conflict' ||
  item.reason === 'existing_lineage_conflict' ||
  item.reason === 'overlapping_activity_window';

export const canConfirmCredentialHistoryItem = (item: CredentialHistoryItem): boolean =>
  hasValidRevisionTarget(item) &&
  item.state === 'needs_review' &&
  !isCredentialHistoryConflictLocked(item) &&
  item.reason !== 'existing_lineage' &&
  item.reason !== 'existing_lineage_revoked';
export const canRestoreCredentialHistoryItem = (item: CredentialHistoryItem): boolean =>
  hasValidRevisionTarget(item) &&
  item.state === 'revoked' &&
  item.reason === 'operator_revoked' &&
  !isCredentialHistoryConflictLocked(item);

export const canRevokeCredentialHistoryItem = (item: CredentialHistoryItem): boolean =>
  hasValidRevisionTarget(item) && (item.state === 'auto_linked' || item.state === 'confirmed');
export const resolveCredentialHistoryRunStateKey = (state: string): string =>
  RUN_STATE_SET.has(state)
    ? `monitoring.credential_history.run_state_${state}`
    : 'monitoring.credential_history.run_state_unknown';

export const resolveCredentialHistoryStateKey = (state: string): string =>
  ITEM_STATE_SET.has(state)
    ? `monitoring.credential_history.state_${state}`
    : 'monitoring.credential_history.state_unknown';

export const resolveCredentialHistoryReasonKey = (reason: string): string =>
  REASON_CODE_SET.has(reason)
    ? `monitoring.credential_history.reason_${reason}`
    : 'monitoring.credential_history.reason_unknown';

export const resolveCredentialHistoryRunStateTone = (state: string): CredentialHistoryBadgeTone => {
  switch (state) {
    case 'complete':
      return 'success';
    case 'waiting':
    case 'scanning':
      return 'info';
    case 'failed':
      return 'danger';
    default:
      return 'neutral';
  }
};

export const resolveCredentialHistoryItemStateTone = (
  state: string
): CredentialHistoryBadgeTone => {
  switch (state) {
    case 'auto_linked':
    case 'confirmed':
      return 'success';
    case 'needs_review':
      return 'warning';
    case 'blocked':
      return 'danger';
    case 'already_linked':
      return 'info';
    case 'revoked':
    case 'deferred':
    default:
      return 'neutral';
  }
};

export const summarizeCredentialHistoryItems = (
  items: ReadonlyArray<CredentialHistoryItem>
): CredentialHistorySummaryCounts => {
  const counts: CredentialHistorySummaryCounts = {
    total: items.length,
    autoLinked: 0,
    confirmed: 0,
    needsReview: 0,
    blocked: 0,
    revoked: 0,
    alreadyLinked: 0,
    deferred: 0,
  };
  for (const item of items) {
    switch (item.state) {
      case 'auto_linked':
        counts.autoLinked += 1;
        break;
      case 'confirmed':
        counts.confirmed += 1;
        break;
      case 'needs_review':
        counts.needsReview += 1;
        break;
      case 'blocked':
        counts.blocked += 1;
        break;
      case 'revoked':
        counts.revoked += 1;
        break;
      case 'already_linked':
        counts.alreadyLinked += 1;
        break;
      case 'deferred':
        counts.deferred += 1;
        break;
      default:
        break;
    }
  }
  return counts;
};

export const isSameCredentialHistoryStatus = (
  left: CredentialHistoryStatus | null | undefined,
  right: CredentialHistoryStatus | null | undefined
): boolean => {
  if (left === right) return true;
  if (!left || !right) return false;
  if (
    left.state !== right.state ||
    (left.waitingReason ?? '') !== (right.waitingReason ?? '') ||
    (left.gateReason ?? '') !== (right.gateReason ?? '') ||
    (left.summary?.totalFiles ?? -1) !== (right.summary?.totalFiles ?? -1) ||
    (left.summary?.pendingFiles ?? -1) !== (right.summary?.pendingFiles ?? -1) ||
    (left.summary?.waitingUsageFiles ?? -1) !== (right.summary?.waitingUsageFiles ?? -1) ||
    (left.summary?.completedFiles ?? -1) !== (right.summary?.completedFiles ?? -1) ||
    Boolean(left.summary?.discovering) !== Boolean(right.summary?.discovering) ||
    left.revision !== right.revision ||
    left.items.length !== right.items.length
  ) {
    return false;
  }
  for (let i = 0; i < left.items.length; i += 1) {
    const a = left.items[i];
    const b = right.items[i];
    if (
      a.id !== b.id ||
      a.provider !== b.provider ||
      a.account !== b.account ||
      (a.fullAccount ?? '') !== (b.fullAccount ?? '') ||
      a.oldIndex !== b.oldIndex ||
      a.newIndex !== b.newIndex ||
      a.state !== b.state ||
      a.reason !== b.reason ||
      a.oldCalls !== b.oldCalls ||
      a.newCalls !== b.newCalls ||
      a.oldTokens !== b.oldTokens ||
      a.newTokens !== b.newTokens ||
      a.oldFirstMs !== b.oldFirstMs ||
      a.oldLastMs !== b.oldLastMs ||
      a.newFirstMs !== b.newFirstMs ||
      a.newLastMs !== b.newLastMs ||
      a.revision !== b.revision
    ) {
      return false;
    }
  }
  return true;
};
