import type {
  QuotaCooldownInfo,
  QuotaCooldownRecoveryResponse,
} from '@/services/api';
import type { AuthFileItem, ClaudeQuotaState } from '@/types';
import {
  readAuthFileStatusProvider,
  resolveCredentialIdentity,
} from '@/utils/authFileCredentialIdentity';
import { normalizeAuthIndex } from '@/utils/authIndex';
import {
  classifyAccountQuotaRefreshEvidence,
  classifyAccountRequestEvidence,
  type AccountRequestEvidenceInput,
} from './accountHealthEvidence';
import type { AccountRow } from './accountRows';

export const CLAUDE_COOLDOWN_OWNER = 'cpamp_claude_quota_429';
export const CLAUDE_COOLDOWN_REASON_CODE = 'claude_shared_quota_exhausted';
const CLAUDE_SHARED_WINDOW_IDS: Record<string, true> = {
  'five-hour': true,
  'seven-day': true,
};

export type ClaudeCooldownIdentityStatus = 'matching' | 'missing' | 'conflicting';

export type ClaudeCooldownTarget = {
  authIndex: string;
  manager: QuotaCooldownInfo;
  accountSnapshot: string | null;
  credentialSignature: string;
};

export type ClaudeCooldownOutcome = {
  status: 'complete_success' | 'failed' | 'stale_cancelled';
  manager: 'not_attempted' | 'succeeded' | 'failed' | 'stale';
  reason?: string;
};

const readTrimmedString = (value: unknown): string =>
  typeof value === 'string' ? value.trim() : '';

export const normalizeClaudeAccountSnapshot = (value: unknown): string => {
  const trimmed = readTrimmedString(value);
  return trimmed ? trimmed.toLowerCase() : '';
};

const resolveClaudeSnapshot = (
  file: AuthFileItem
): { snapshot: string; conflict: boolean } => {
  const record = file as Record<string, unknown>;
  const candidates = [
    record.accountSnapshot,
    record.account_snapshot,
    file.account,
    file.email,
  ]
    .map(normalizeClaudeAccountSnapshot)
    .filter(Boolean);
  const first = candidates[0] ?? '';
  if (candidates.some((candidate) => candidate !== first)) {
    return { snapshot: '', conflict: true };
  }
  return { snapshot: first, conflict: false };
};

const hasConflictingClaudeAuthIndex = (file: AuthFileItem): boolean => {
  const record = file as Record<string, unknown>;
  const locators = [record.authIndex, record.auth_index, record['auth-index']]
    .map(normalizeAuthIndex)
    .filter((value): value is string => Boolean(value));
  return new Set(locators).size > 1;
};

const isClaudeFile = (file: AuthFileItem): boolean =>
  readAuthFileStatusProvider(file) === 'claude';

const hasBlockingClaudeStatusText = (raw: string): boolean => {
  const lower = raw.toLowerCase();
  if (!lower) return false;
  return (
    /\b401\b/.test(lower) ||
    /\b403\b/.test(lower) ||
    lower.includes('unauthorized') ||
    lower.includes('forbidden') ||
    lower.includes('invalid_grant') ||
    lower.includes('invalid_token') ||
    lower.includes('authentication') ||
    lower.includes('reauth') ||
    lower.includes('requires_sign_in') ||
    lower.includes('refresh_error') ||
    lower.includes('manually_disabled') ||
    lower.includes('manual_disable')
  );
};

export const hasBlockingClaudeCredentialStatus = (file: AuthFileItem): boolean => {
  const record = file as Record<string, unknown>;
  const status = readTrimmedString(file.status).toLowerCase();
  if (
    status === 'manually_disabled' ||
    status === 'requires_sign_in' ||
    status === 'refresh_error' ||
    status === 'unauthorized' ||
    status === 'forbidden'
  ) {
    return true;
  }
  const statusMessage = readTrimmedString(
    record.statusMessage ?? record.status_message
  );
  if (status === 'error' && hasBlockingClaudeStatusText(statusMessage)) {
    return true;
  }
  if (hasBlockingClaudeStatusText(statusMessage)) {
    return true;
  }
  return false;
};

export const hasBlockingClaudeCooldownDiagnostics = (
  row: AccountRow,
  requestEvidence?: AccountRequestEvidenceInput | null,
  refreshStartedAtMs?: number | null
): boolean => {
  if (hasBlockingClaudeCredentialStatus(row.raw)) {
    return true;
  }
  if (row.quota.status === 'error') {
    return true;
  }
  if (classifyAccountQuotaRefreshEvidence(row) === 'credential_failure') {
    return true;
  }
  const latest = requestEvidence?.latestRequest;
  if (latest?.failed === true) {
    const failureAtMs =
      typeof latest.timestamp_ms === 'number' && Number.isFinite(latest.timestamp_ms)
        ? latest.timestamp_ms
        : null;
    const isRelevantFailure =
      refreshStartedAtMs === undefined ||
      refreshStartedAtMs === null ||
      (failureAtMs !== null && failureAtMs >= refreshStartedAtMs);
    if (isRelevantFailure) {
      const kind = classifyAccountRequestEvidence(latest);
      if (
        latest.fail_status_code === 401 ||
        latest.fail_status_code === 403 ||
        kind === 'credential_failure'
      ) {
        return true;
      }
      if (
        refreshStartedAtMs !== undefined &&
        refreshStartedAtMs !== null &&
        (latest.fail_status_code === 429 || kind === 'quota')
      ) {
        return true;
      }
    }
  }
  return false;
};

export const hasClaudeCooldownGeneration = (
  record: QuotaCooldownInfo | null | undefined
): boolean =>
  typeof record?.cooldownId === 'number' &&
  Number.isSafeInteger(record.cooldownId) &&
  record.cooldownId > 0 &&
  typeof record?.updatedAtMs === 'number' &&
  Number.isSafeInteger(record.updatedAtMs) &&
  record.updatedAtMs > 0;

export const classifyClaudeCooldownIdentity = (
  file: AuthFileItem,
  record: QuotaCooldownInfo | null | undefined
): ClaudeCooldownIdentityStatus => {
  if (!record || !isClaudeFile(file)) return 'conflicting';
  if (record.provider !== 'claude' || record.authFileName !== file.name) {
    return 'conflicting';
  }
  if (record.identityConflict === true) {
    return 'conflicting';
  }
  if (hasConflictingClaudeAuthIndex(file)) {
    return 'conflicting';
  }
  const fileIdentity = resolveCredentialIdentity(file);
  const recordAuthIndex = normalizeAuthIndex(record.authIndex);
  if (!fileIdentity.authIndex || !recordAuthIndex) {
    return 'missing';
  }
  if (fileIdentity.authIndex !== recordAuthIndex) {
    return 'conflicting';
  }
  const { snapshot: fileSnapshot, conflict: fileSnapshotConflict } =
    resolveClaudeSnapshot(file);
  if (fileSnapshotConflict) {
    return 'conflicting';
  }
  const recordSnapshot = normalizeClaudeAccountSnapshot(record.accountSnapshot);
  if (recordSnapshot) {
    if (!fileSnapshot) return 'missing';
    if (fileSnapshot !== recordSnapshot) return 'conflicting';
  }
  return 'matching';
};

export const getClaudeCredentialSignature = (file: AuthFileItem): string | null => {
  if (!isClaudeFile(file) || hasConflictingClaudeAuthIndex(file)) return null;
  const authIndex = resolveCredentialIdentity(file).authIndex;
  if (!authIndex) return null;
  const { snapshot, conflict } = resolveClaudeSnapshot(file);
  if (conflict) return null;
  return JSON.stringify([file.name, 'claude', authIndex, snapshot]);
};

export const hasSameClaudeCredentialIdentity = (
  expected: AuthFileItem,
  live: AuthFileItem
): boolean => {
  const expectedSig = getClaudeCredentialSignature(expected);
  const liveSig = getClaudeCredentialSignature(live);
  return Boolean(expectedSig && liveSig && expectedSig === liveSig);
};

export const isKnownHealthyClaudeQuota = (
  state: ClaudeQuotaState | null | undefined
): boolean => {
  if (!state || state.status !== 'success') return false;
  if (state.error || (typeof state.errorStatus === 'number' && state.errorStatus >= 400)) {
    return false;
  }
  const seen = new Set<string>();
  for (const window of state.windows) {
    if (CLAUDE_SHARED_WINDOW_IDS[window.id] !== true) continue;
    const scope = window.modelScope;
    if (scope && (scope.complete === false || (scope.kind && scope.kind !== 'all'))) continue;
    const used = window.usedPercent;
    if (
      typeof used !== 'number' || !Number.isFinite(used) || used < 0 || used >= 100 ||
      seen.has(window.id)
    ) {
      return false;
    }
    seen.add(window.id);
  }
  return seen.has('five-hour') && seen.has('seven-day');
};

export const getClaudeCooldownTarget = (
  file: AuthFileItem,
  cooldowns: QuotaCooldownInfo[]
): ClaudeCooldownTarget | null => {
  if (file.runtimeOnly || !isClaudeFile(file)) return null;
  if (hasBlockingClaudeCredentialStatus(file)) return null;
  const credentialSignature = getClaudeCredentialSignature(file);
  if (!credentialSignature) return null;
  const authIndex = resolveCredentialIdentity(file).authIndex;
  if (!authIndex) return null;

  const matching = cooldowns.filter(
    (cooldown) =>
      cooldown.owner === CLAUDE_COOLDOWN_OWNER &&
      cooldown.provider === 'claude' &&
      cooldown.authFileName === file.name &&
      normalizeAuthIndex(cooldown.authIndex) === authIndex
  );
  if (matching.length !== 1) return null;
  const manager = matching[0];
  if (manager.earlyRecoveryBlocked) return null;
  if (classifyClaudeCooldownIdentity(file, manager) !== 'matching') return null;

  const { snapshot } = resolveClaudeSnapshot(file);
  const recordSnapshot = normalizeClaudeAccountSnapshot(manager.accountSnapshot);
  return {
    authIndex,
    manager,
    accountSnapshot: recordSnapshot || snapshot || null,
    credentialSignature,
  };
};

export const matchesClaudeCooldownTarget = (
  expected: ClaudeCooldownTarget,
  live: ClaudeCooldownTarget | null
): boolean => {
  if (!live) return false;
  if (expected.authIndex !== live.authIndex) return false;
  if (expected.credentialSignature !== live.credentialSignature) return false;
  if (expected.manager.cooldownId !== live.manager.cooldownId) return false;
  if (expected.manager.updatedAtMs !== live.manager.updatedAtMs) return false;
  if (expected.manager.authFileName !== live.manager.authFileName) return false;
  if (
    normalizeAuthIndex(expected.manager.authIndex) !==
    normalizeAuthIndex(live.manager.authIndex)
  ) {
    return false;
  }
  if ((expected.accountSnapshot ?? '') !== (live.accountSnapshot ?? '')) {
    return false;
  }
  return true;
};

export const reconcileClaudeCooldown = async ({
  target,
  isCurrent,
  readInventory,
  readCooldowns,
  recoverManager,
}: {
  target: ClaudeCooldownTarget;
  isCurrent: () => boolean;
  readInventory: () => Promise<AuthFileItem[]>;
  readCooldowns: () => Promise<QuotaCooldownInfo[]>;
  recoverManager: (
    manager: QuotaCooldownInfo
  ) => Promise<QuotaCooldownRecoveryResponse>;
}): Promise<ClaudeCooldownOutcome> => {
  if (!isCurrent()) {
    return { status: 'stale_cancelled', manager: 'stale', reason: 'stale_context' };
  }
  if (!hasClaudeCooldownGeneration(target.manager)) {
    return { status: 'stale_cancelled', manager: 'stale', reason: 'stale_generation' };
  }

  let liveFiles: AuthFileItem[];
  let liveCooldowns: QuotaCooldownInfo[];
  try {
    [liveFiles, liveCooldowns] = await Promise.all([
      readInventory(),
      readCooldowns(),
    ]);
  } catch {
    return { status: 'failed', manager: 'failed', reason: 'reload_failed' };
  }
  if (!isCurrent()) {
    return { status: 'stale_cancelled', manager: 'stale', reason: 'stale_context' };
  }

  const matchedFiles = liveFiles.filter(
    (file) =>
      !file.runtimeOnly &&
      isClaudeFile(file) &&
      normalizeAuthIndex(file.auth_index) === target.authIndex
  );
  if (matchedFiles.length !== 1) {
    return { status: 'stale_cancelled', manager: 'stale', reason: 'identity_mismatch' };
  }
  const liveFile = matchedFiles[0];
  const liveTarget = getClaudeCooldownTarget(liveFile, liveCooldowns);
  if (!matchesClaudeCooldownTarget(target, liveTarget)) {
    const blockedMatch = liveCooldowns.find(
      (cooldown) =>
        cooldown.owner === CLAUDE_COOLDOWN_OWNER &&
        cooldown.provider === 'claude' &&
        cooldown.authFileName === liveFile.name &&
        normalizeAuthIndex(cooldown.authIndex) === target.authIndex &&
        cooldown.earlyRecoveryBlocked
    );
    return {
      status: 'stale_cancelled',
      manager: 'stale',
      reason: blockedMatch ? 'early_recovery_blocked' : 'stale_generation',
    };
  }

  if (!isCurrent()) {
    return { status: 'stale_cancelled', manager: 'stale', reason: 'stale_context' };
  }

  try {
    const response = await recoverManager(target.manager);
    if (!response?.recovered) {
      return {
        status: 'stale_cancelled',
        manager: 'stale',
        reason: response?.reason || 'stale_generation',
      };
    }
    return { status: 'complete_success', manager: 'succeeded' };
  } catch {
    return { status: 'failed', manager: 'failed', reason: 'request_failed' };
  }
};
