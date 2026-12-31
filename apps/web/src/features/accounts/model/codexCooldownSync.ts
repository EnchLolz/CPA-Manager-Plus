import type { QuotaCooldownInfo, UsageHeaderSnapshot } from '@/services/api';
import type { AuthFileItem, CodexQuotaState } from '@/types';
import {
  getAuthFileCredentialStatusCodes,
  isObservedCodexAuthenticationError,
} from '@/features/authFiles/model/credentialStatus';
import {
  normalizeCodexMemberSnapshot,
  readAuthFileStatusAccountIdInvalid,
  readAuthFileStatusCodexMemberInvalid,
  resolveCredentialIdentity,
} from '@/utils/authFileCredentialIdentity';
import { normalizeAuthIndex } from '@/utils/authIndex';
import {
  getHeaderSnapshotErrorCode,
  getHeaderSnapshotErrorKind,
} from '@/utils/usageHeaderSnapshots';
import { isKnownHealthyCodexQuota } from './accountCredentialEvidence';
import { isAuthOrPolicyCooldownEntry } from './proxyCooldown';
import {
  classifyAccountObservedDiagnosticEvidence,
  classifyAccountQuotaRefreshEvidence,
  classifyAccountRequestEvidence,
  isAccountInspectionAuthenticationFailure,
  orderAccountRequestEvidence,
  type AccountRequestEvidenceInput,
} from './accountHealthEvidence';
import type { AccountRow } from './accountRows';

export const CODEX_COOLDOWN_OWNER = 'cpamp_usage_429';
const NON_FAILURE_GATEWAY_STATES: Record<string, true> = {
  '': true,
  active: true,
  available: true,
  enabled: true,
  healthy: true,
  ok: true,
  disabled: true,
};

export interface CodexCooldownTarget {
  authIndex: string;
  gateway: boolean;
  manager: QuotaCooldownInfo | null;
  accountId: string | null;
  accountSnapshot: string | null;
  credentialSignature: string;
  gatewaySignature: string;
}

export const canReconcileCodexCooldownFromQuota = (
  quota: CodexQuotaState,
  mainRateLimitHealthy: boolean | undefined
): boolean => mainRateLimitHealthy === true && isKnownHealthyCodexQuota(quota);

export const hasBlockingCodexCooldownDiagnostics = (
  row: AccountRow,
  requests?: AccountRequestEvidenceInput,
  header?: UsageHeaderSnapshot,
  refreshStartedAtMs?: number
): boolean => {
  const latest = orderAccountRequestEvidence(requests)[0];
  const kind = latest ? classifyAccountRequestEvidence(latest) : null;
  const headerErrorKind = getHeaderSnapshotErrorKind(header);
  const headerErrorCode = getHeaderSnapshotErrorCode(header);
  const hasNewQuotaFailure =
    refreshStartedAtMs !== undefined &&
    ((latest?.failed === true && latest.timestamp_ms >= refreshStartedAtMs && kind === 'quota') ||
      (header !== undefined &&
        header.timestamp_ms >= refreshStartedAtMs &&
        classifyAccountRequestEvidence({
          timestamp_ms: header.timestamp_ms,
          failed: true,
          header_error_kind: headerErrorKind,
          header_error_code: headerErrorCode,
        }) === 'quota') ||
      (row.inspection !== null &&
        row.inspection.createdAtMs >= refreshStartedAtMs &&
        (row.inspection.isQuota === true || row.inspection.statusCode === 429)));
  return (
    // Successful live usage supersedes historical diagnostics, but not failures
    // observed during the refresh or explicit failure in the live inventory.
    (row.inspection !== null &&
      row.inspection.createdAtMs >= (refreshStartedAtMs ?? 0) &&
      (row.inspection.statusCode === 403 || isAccountInspectionAuthenticationFailure(row))) ||
    ((row.quota.failedAtMs ?? row.quota.fetchedAtMs ?? 0) >= (refreshStartedAtMs ?? 0) &&
      (row.quota.errorStatus === 403 ||
        classifyAccountQuotaRefreshEvidence(row) === 'credential_failure')) ||
    ((row.quota.observedAtMs ?? 0) >= (refreshStartedAtMs ?? 0) &&
      classifyAccountObservedDiagnosticEvidence(row) === 'credential_failure') ||
    (latest?.failed === true &&
      latest.timestamp_ms >= (refreshStartedAtMs ?? 0) &&
      (latest.fail_status_code === 403 || kind === 'credential_failure')) ||
    (header !== undefined &&
      header.timestamp_ms >= (refreshStartedAtMs ?? 0) &&
      isObservedCodexAuthenticationError(headerErrorKind, headerErrorCode)) ||
    hasNewQuotaFailure
  );
};

export const readCodexGatewayCooldown = (file: AuthFileItem) => {
  const status = String(file.status ?? '')
    .trim()
    .toLowerCase();
  const message = String(file.statusMessage ?? file['status_message'] ?? '')
    .trim()
    .toLowerCase();
  const codes = getAuthFileCredentialStatusCodes(file);
  const statusText = `${status} ${message}`;
  const textCode =
    /^([45]\d\d)\b|\b(?:http(?: status)?[ :]+|status(?:_code)?[" :]+)([45]\d\d)\b/.exec(message);
  const textStatus = textCode ? Number(textCode[1] ?? textCode[2]) : null;
  const classify = (summary: string) =>
    classifyAccountRequestEvidence({
      failed: true,
      timestamp_ms: 0,
      fail_status_code: codes.find((code) => code >= 400) ?? textStatus,
      fail_summary: summary,
    });
  const structured = readStructuredCodexCooldowns(file);
  const legacyQuota =
    file.quota_blocked === true ||
    file.quota_blocked === 'true' ||
    file.quota_exceeded === true ||
    classify(statusText) === 'quota';
  // When CPA v8's structured `cooldowns` array is present it is authoritative:
  // an empty or all-expired array must not fall back to stale scalar fields.
  const quota = structured.present ? structured.quota : legacyQuota;
  const blocked =
    [...codes, textStatus ?? 0].some((code) => code >= 400 && code !== 402 && code !== 429) ||
    /\b(?:401|403|forbidden)\b|\bmanually[_ -]disabled\b/.test(statusText) ||
    isObservedCodexAuthenticationError(status, message) ||
    structured.blocked ||
    (message !== '' && !NON_FAILURE_GATEWAY_STATES[message] && classify(message) !== 'quota') ||
    (!quota && (file.unavailable === true || !NON_FAILURE_GATEWAY_STATES[status]));
  return { quota, blocked, status, message, codes };
};

/**
 * Reads CPA v8's structured `cooldowns[]` plus v8 auth-failure fields so a
 * Codex credential with a structured-only cooldown gets the unified Codex
 * cooldown workflow (and never a duplicate generic proxy-cooldown card).
 */
const readStructuredCodexCooldowns = (
  file: AuthFileItem
): { present: boolean; quota: boolean; blocked: boolean } => {
  const nowMs = Date.now();
  let quota = false;
  let blocked = false;
  const requiresSignIn = file.requires_sign_in === true || file.requires_sign_in === 'true';
  const recoveryStage = String(file.recovery_stage ?? file['recoveryStage'] ?? '')
    .trim()
    .toLowerCase();
  if (requiresSignIn || recoveryStage === 'sign_in_required') {
    blocked = true;
  }
  const refreshError = file.refresh_error ?? file['refreshError'];
  if (refreshError && typeof refreshError === 'object' && !Array.isArray(refreshError)) {
    const record = refreshError as Record<string, unknown>;
    const httpStatus = Number(record.http_status ?? record.httpStatus);
    const code = String(record.code ?? '').trim();
    const message = String(record.message ?? '').trim();
    if (httpStatus === 401 || httpStatus === 403 || code !== '' || message !== '') {
      blocked = true;
    }
  }
  const raw = file.cooldowns;
  const present = Array.isArray(raw);
  if (present && Array.isArray(raw)) {
    for (const item of raw) {
      if (!item || typeof item !== 'object' || Array.isArray(item)) continue;
      const record = item as Record<string, unknown>;
      // Codex treats HTTP 402 as quota, so payment_required stays quota here.
      if (isAuthOrPolicyCooldownEntry(record, { blockPaymentRequired: false })) {
        blocked = true;
        continue;
      }
      const retryAtMs = readCooldownTimestampMs(record.retry_at ?? record.retryAt);
      const remaining =
        typeof record.remaining_seconds === 'number'
          ? record.remaining_seconds
          : typeof record.remainingSeconds === 'number'
            ? record.remainingSeconds
            : null;
      const active =
        remaining !== null ? remaining > 0 : retryAtMs !== null && retryAtMs > nowMs;
      if (active) quota = true;
    }
  }
  return { present, quota, blocked };
};

/** Stable cooldown descriptors for signatures: never include the ticking `remaining_seconds`. */
const describeStableCodexCooldowns = (raw: unknown): string[] => {
  if (!Array.isArray(raw)) return [];
  return raw
    .map((item) => {
      if (!item || typeof item !== 'object' || Array.isArray(item)) return '';
      const record = item as Record<string, unknown>;
      const httpStatus = Number(record.http_status ?? record.httpStatus);
      return JSON.stringify([
        typeof record.scope === 'string' ? record.scope : '',
        typeof record.model_key === 'string' ? record.model_key : '',
        typeof record.reason === 'string' ? record.reason.trim().toLowerCase() : '',
        Number.isFinite(httpStatus) ? httpStatus : null,
        readCooldownTimestampMs(record.retry_at ?? record.retryAt),
      ]);
    })
    .filter((value) => value !== '')
    .sort();
};

const readCooldownTimestampMs = (value: unknown): number | null => {
  if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
    return value < 1e12 ? value * 1000 : value;
  }
  if (typeof value === 'string' && value.trim()) {
    const numeric = Number(value);
    if (Number.isFinite(numeric) && numeric > 0) return numeric < 1e12 ? numeric * 1000 : numeric;
    const parsed = Date.parse(value);
    if (Number.isFinite(parsed) && parsed > 0) return parsed;
  }
  return null;
};

export const classifyCodexCooldownIdentity = (
  credential: AuthFileItem,
  record: QuotaCooldownInfo | null
): 'missing' | 'conflicting' | 'matching' => {
  const locators = [credential.authIndex, credential.auth_index, credential['auth-index']]
    .map(normalizeAuthIndex)
    .filter((value) => value !== null);
  if (
    new Set(locators).size > 1 ||
    readAuthFileStatusAccountIdInvalid(credential) ||
    readAuthFileStatusCodexMemberInvalid(credential) ||
    record?.identityConflict
  ) {
    return 'conflicting';
  }
  const identity = resolveCredentialIdentity(credential);
  const accountId = record?.accountId;
  const member = normalizeCodexMemberSnapshot(record?.accountSnapshot);
  if (
    (accountId && identity.accountId && accountId !== identity.accountId) ||
    (member && identity.accountSnapshot && member !== identity.accountSnapshot)
  )
    return 'conflicting';
  if (
    (accountId && !identity.accountId) ||
    (member && !identity.accountSnapshot) ||
    (!identity.accountId && !identity.accountSnapshot)
  )
    return 'missing';
  return 'matching';
};

export const hasSameCodexCredentialIdentity = (
  expected: AuthFileItem,
  live: AuthFileItem
): boolean => {
  if (
    expected.name !== live.name ||
    classifyCodexCooldownIdentity(expected, null) !== 'matching' ||
    classifyCodexCooldownIdentity(live, null) !== 'matching'
  ) {
    return false;
  }
  const expectedIdentity = resolveCredentialIdentity(expected);
  const liveIdentity = resolveCredentialIdentity(live);
  return (
    expectedIdentity.provider === 'codex' &&
    liveIdentity.provider === 'codex' &&
    expectedIdentity.authIndex !== null &&
    expectedIdentity.authIndex === liveIdentity.authIndex &&
    expectedIdentity.accountId === liveIdentity.accountId &&
    expectedIdentity.accountSnapshot === liveIdentity.accountSnapshot
  );
};

export const getCodexCooldownTarget = (
  file: AuthFileItem,
  cooldowns: Iterable<QuotaCooldownInfo>
): CodexCooldownTarget | null => {
  const identity = resolveCredentialIdentity(file);
  if (
    identity.provider !== 'codex' ||
    !identity.authIndex ||
    file.runtimeOnly === true ||
    file.runtimeOnly === 'true' ||
    file.runtime_only === true
  ) {
    return null;
  }
  const matching = Array.from(cooldowns).filter(
    (cooldown) =>
      cooldown.owner === CODEX_COOLDOWN_OWNER &&
      cooldown.provider === 'codex' &&
      cooldown.authFileName === file.name &&
      normalizeAuthIndex(cooldown.authIndex) === identity.authIndex
  );
  if (matching.length > 1) return null;
  const manager = matching[0] ?? null;
  // Locators select a candidate; strong identity evidence decides whether it
  // can be used. Conflicting evidence never falls back to filename/auth_index.
  if (
    manager?.earlyRecoveryBlocked ||
    classifyCodexCooldownIdentity(file, manager) !== 'matching'
  ) {
    return null;
  }
  const gateway = readCodexGatewayCooldown(file);
  if (gateway.blocked || (file.disabled === true && !manager) || (!gateway.quota && !manager)) {
    return null;
  }
  return {
    authIndex: identity.authIndex,
    gateway: gateway.quota,
    manager,
    accountId: identity.accountId,
    accountSnapshot: identity.accountSnapshot,
    credentialSignature: JSON.stringify([
      identity,
      file.disabled === true,
      file.modified,
      file.lastRefresh ?? file.last_refresh,
    ]),
    gatewaySignature: JSON.stringify([
      file.unavailable === true,
      file.quota_blocked === true,
      describeStableCodexCooldowns(file.cooldowns),
      gateway,
      file.next_retry_after ?? file.nextRetryAfter,
      file.updated_at ?? file.updatedAt,
    ]),
  };
};

const getRecordVersion = (record: QuotaCooldownInfo | null) =>
  record &&
  JSON.stringify([
    record.cooldownId,
    record.updatedAtMs,
    record.accountId,
    record.authFileName,
    record.authIndex,
    record.provider,
    record.owner,
    normalizeCodexMemberSnapshot(record.accountSnapshot),
    record.createdAtMs,
    record.disabledAtMs,
    record.recoverAtMs,
  ]);

export const matchesCodexCooldownTarget = (
  expected: CodexCooldownTarget,
  current: CodexCooldownTarget | null,
  gatewayWasReset = false
): boolean =>
  Boolean(
    current &&
    current.credentialSignature === expected.credentialSignature &&
    getRecordVersion(current.manager) === getRecordVersion(expected.manager) &&
    ((gatewayWasReset && !current.gateway) ||
      current.gatewaySignature === expected.gatewaySignature)
  );

export const hasCodexCooldownGeneration = (
  record: QuotaCooldownInfo
): record is QuotaCooldownInfo & { cooldownId: number; updatedAtMs: number } =>
  Number.isSafeInteger(record.cooldownId) &&
  (record.cooldownId ?? 0) > 0 &&
  Number.isSafeInteger(record.updatedAtMs) &&
  (record.updatedAtMs ?? 0) > 0;

type CooldownSideOutcome = 'not_attempted' | 'succeeded' | 'failed' | 'stale';

export type CodexCooldownOutcome = {
  status: 'complete_success' | 'partial_success' | 'failed' | 'stale_cancelled';
  gateway: CooldownSideOutcome;
  manager: CooldownSideOutcome;
};

export function codexCooldownOutcome(
  status: CodexCooldownOutcome['status'],
  gateway: CooldownSideOutcome = 'not_attempted',
  manager: CooldownSideOutcome = 'not_attempted'
): CodexCooldownOutcome {
  return { status, gateway, manager };
}

export const shouldReloadAfterCooldown = ({ gateway, manager }: CodexCooldownOutcome): boolean =>
  // A lost reply or failed post-write verification can leave the server changed.
  gateway !== 'not_attempted' || manager !== 'not_attempted';

export async function reconcileCodexCooldown({
  target,
  isCurrent,
  readInventory,
  readCooldowns,
  resetGateway,
  recoverManager,
}: {
  target: CodexCooldownTarget;
  isCurrent: () => boolean;
  readInventory: () => Promise<AuthFileItem[]>;
  readCooldowns: () => Promise<QuotaCooldownInfo[]>;
  resetGateway: (authIndex: string) => Promise<boolean>;
  recoverManager: (
    record: QuotaCooldownInfo & { cooldownId: number; updatedAtMs: number }
  ) => Promise<boolean>;
}): Promise<CodexCooldownOutcome> {
  const verified = async (gatewayWasReset = false) => {
    const [files, records] = await Promise.all([readInventory(), readCooldowns()]);
    if (!isCurrent()) return false;
    const matches = files.filter(
      (file) => resolveCredentialIdentity(file).authIndex === target.authIndex
    );
    // A workspace id is shared by its members. When the live inventory has
    // sibling credentials, require the selected member as well as its locator.
    if (
      target.accountId &&
      !target.accountSnapshot &&
      files.some((file) => {
        if (file === matches[0]) return false;
        const identity = resolveCredentialIdentity(file);
        return identity.provider === 'codex' && identity.accountId === target.accountId;
      })
    )
      return false;
    return (
      matches.length === 1 &&
      matchesCodexCooldownTarget(
        target,
        getCodexCooldownTarget(matches[0], records),
        gatewayWasReset
      )
    );
  };

  let gateway: CooldownSideOutcome = 'not_attempted';
  let manager: CooldownSideOutcome = 'not_attempted';
  const finish = (status: CodexCooldownOutcome['status']) =>
    codexCooldownOutcome(
      status !== 'complete_success' && (gateway === 'succeeded' || manager === 'succeeded')
        ? 'partial_success'
        : status,
      gateway,
      manager
    );
  try {
    if (target.manager && !hasCodexCooldownGeneration(target.manager))
      return finish('stale_cancelled');
    if (!isCurrent() || !(await verified()) || !isCurrent()) return finish('stale_cancelled');
    if (target.gateway) {
      // CPA /reset-quota accepts only auth_index. Re-reading immediately before
      // dispatch narrows but cannot close the CPA-side check/write race.
      gateway = 'failed';
      if (!(await resetGateway(target.authIndex))) return finish('failed');
      gateway = 'succeeded';
    }
    if (target.manager && hasCodexCooldownGeneration(target.manager)) {
      if (!isCurrent() || (target.gateway && !(await verified(true))) || !isCurrent()) {
        return finish('stale_cancelled');
      }
      manager = 'failed';
      if (!(await recoverManager(target.manager))) {
        manager = 'stale';
        return finish('stale_cancelled');
      }
      manager = 'succeeded';
    }
    // All requested writes actually completed, even if the page subsequently
    // moved on. Only the caller may decide whether to publish or reload.
    return finish('complete_success');
  } catch {
    return finish(isCurrent() ? 'failed' : 'stale_cancelled');
  }
}
