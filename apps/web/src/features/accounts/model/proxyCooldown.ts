import type { AuthFileItem } from '@/types';
import { getAuthFileCredentialStatusCodes } from '@/features/authFiles/model/credentialStatus';
import { normalizeAuthIndex } from '@/utils/authIndex';

/**
 * CPA v8 exposes proxy-local routing cooldown state on each credential entry
 * (`internal/api/handlers/management/auth_files.go`, v8 builder):
 *  - `cooldowns`: array of cooldown views (`{ scope, model_key, reason,
 *    retry_at, remaining_seconds }`). On v8 it is authoritative even when empty.
 *  - scalar recovery fields: `quota_blocked` (v8), plus legacy `quota_exceeded`,
 *    `unavailable`, `next_retry_after` on older builds.
 *
 * A credential may be temporarily unroutable for reasons that are NOT a local
 * cooldown (invalid/expired token, sign-in required, banned/suspended policy
 * rejection, explicit manual disable). Those must never be presented as or
 * converted into a cooldown clear: clearing a cooldown will not fix them and
 * CPA's reset handler intentionally leaves such credentials untouched.
 */

export interface ProxyCooldownEntry {
  scope: string;
  modelKey: string;
  reason: string;
  retryAtMs: number | null;
  remainingSeconds: number | null;
}

export interface ProxyCooldownState {
  /** At least one proxy-local routing cooldown is currently active. */
  active: boolean;
  /** Active cooldown entries parsed from `cooldowns` (empty when only scalar hints exist). */
  entries: ProxyCooldownEntry[];
  /** Earliest future retry timestamp across entries/scalar hints, if known. */
  recoverAtMs: number | null;
}

const readTimestampMs = (value: unknown): number | null => {
  if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
    return value < 1e12 ? value * 1000 : value;
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (!trimmed) return null;
    const numeric = Number(trimmed);
    if (Number.isFinite(numeric) && numeric > 0) {
      return numeric < 1e12 ? numeric * 1000 : numeric;
    }
    const parsed = Date.parse(trimmed);
    if (Number.isFinite(parsed) && parsed > 0) return parsed;
  }
  return null;
};

const readKind = (value: unknown): string =>
  typeof value === 'string' ? value.trim().toLowerCase() : '';

const readBool = (value: unknown): boolean => value === true || value === 'true';

const readNumeric = (value: unknown): number | null => {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string' && value.trim()) {
    const parsed = Number(value.trim());
    if (Number.isFinite(parsed)) return parsed;
  }
  return null;
};

const AUTH_OR_POLICY_COOLDOWN_REASONS: Record<string, true> = {
  auth_failure: true,
  invalid_grant: true,
  unauthorized: true,
  forbidden: true,
  payment_required: true,
  account_deactivated: true,
  account_suspended: true,
  account_banned: true,
  suspended: true,
  banned: true,
  revoked: true,
  sign_in_required: true,
  disabled: true,
  manually_disabled: true,
};

/**
 * CPA v8 structured cooldown entries carry a sanitized `reason` and, for HTTP
 * failures, a nested `http_status`. Auth/policy/billing failures must never be
 * treated as quota cooldown recovery: clearing a cooldown cannot fix them and
 * CPA's reset handler intentionally leaves those credentials untouched.
 *
 * Codex treats 402 as quota for parity with the rest of the Codex workflow, so
 * callers there pass `{ blockPaymentRequired: false }`.
 */
export const isAuthOrPolicyCooldownEntry = (
  record: Record<string, unknown>,
  options?: { blockPaymentRequired?: boolean }
): boolean => {
  const blockPaymentRequired = options?.blockPaymentRequired ?? true;
  const reason = readKind(record.reason);
  if (reason && AUTH_OR_POLICY_COOLDOWN_REASONS[reason]) {
    if (blockPaymentRequired || reason !== 'payment_required') return true;
  }
  const httpStatus = readNumeric(record.http_status ?? record.httpStatus);
  if (httpStatus === 401 || httpStatus === 403) return true;
  if (blockPaymentRequired && httpStatus === 402) return true;
  return false;
};

const hasRefreshErrorAuthFailure = (value: unknown): boolean => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  const httpStatus = readNumeric(record.http_status ?? record.httpStatus);
  if (httpStatus === 401 || httpStatus === 403) return true;
  // CPA v8 only emits refresh_error when the credential's refresh failed;
  // any present object with an error code or message is an auth failure.
  return Boolean(readKind(record.code) || readKind(record.message));
};

const hasAuthOrPolicyCooldownEntry = (file: AuthFileItem): boolean => {
  const raw = file.cooldowns;
  if (!Array.isArray(raw)) return false;
  return raw.some(
    (item) =>
      Boolean(item) &&
      typeof item === 'object' &&
      !Array.isArray(item) &&
      isAuthOrPolicyCooldownEntry(item as Record<string, unknown>)
  );
};

/** Auth/policy failures must never be offered as or mistaken for quota cooldown recovery. */
export const hasBlockingProxyAuthOrPolicyFailure = (file: AuthFileItem): boolean => {
  if (
    readBool(file.requires_sign_in) ||
    readBool(file.requiresSignIn) ||
    readKind(file.recovery_stage ?? file.recoveryStage) === 'sign_in_required' ||
    hasRefreshErrorAuthFailure(file.refresh_error ?? file.refreshError) ||
    hasAuthOrPolicyCooldownEntry(file)
  ) {
    return true;
  }
  const status = readKind(file.status);
  const message = readKind(file.statusMessage ?? file['status_message']);
  const text = `${status} ${message}`;
  const codes = getAuthFileCredentialStatusCodes(file);
  if (codes.some((code) => code === 401 || code === 403)) return true;
  if (
    /\b(?:401|403|unauthori[sz]ed|forbidden|banned|suspended|revoked|invalid[_ -]?grant)\b/.test(
      text
    )
  ) {
    return true;
  }
  if (/\b(?:invalid|expired|revoked)[_ -]?(?:token|api[_ -]?key|credential|grant)\b/.test(text)) {
    return true;
  }
  if (/\bmanually[_ -]disabled\b/.test(text)) return true;
  return false;
};

export const isCredentialExplicitlyDisabled = (file: AuthFileItem): boolean => {
  if (readBool(file.disabled)) return true;
  const status = readKind(file.status);
  if (status === 'disabled' || status === 'manually_disabled') return true;
  const message = readKind(file.statusMessage ?? file['status_message']);
  return message === 'manually_disabled' || message === 'disabled';
};

const isCooldownEntryActive = (
  record: Record<string, unknown>,
  nowMs: number,
  options?: { blockPaymentRequired?: boolean }
): { active: boolean; retryAtMs: number | null; remainingSeconds: number | null } => {
  // Auth/policy/billing failures are never local quota cooldowns; CPA's reset
  // intentionally leaves those credentials untouched.
  if (isAuthOrPolicyCooldownEntry(record, options)) {
    return { active: false, retryAtMs: null, remainingSeconds: null };
  }
  const retryAtMs = readTimestampMs(record.retry_at ?? record.retryAt);
  const remainingRaw = readNumeric(record.remaining_seconds ?? record.remainingSeconds);
  // Explicit numeric remaining_seconds is authoritative: <= 0 means expired even
  // if the client clock lags behind retry_at.
  if (remainingRaw !== null) {
    return { active: remainingRaw > 0, retryAtMs, remainingSeconds: remainingRaw };
  }
  return { active: retryAtMs !== null && retryAtMs > nowMs, retryAtMs, remainingSeconds: null };
};

const readCooldownArray = (
  file: AuthFileItem,
  nowMs: number,
  options?: { blockPaymentRequired?: boolean }
): ProxyCooldownEntry[] => {
  const raw = file.cooldowns;
  if (!Array.isArray(raw)) return [];
  const entries: ProxyCooldownEntry[] = [];
  for (const item of raw) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) continue;
    const record = item as Record<string, unknown>;
    const { active, retryAtMs, remainingSeconds } = isCooldownEntryActive(record, nowMs, options);
    if (!active) continue;
    entries.push({
      scope: typeof record.scope === 'string' ? record.scope : '',
      modelKey: typeof record.model_key === 'string' ? record.model_key : '',
      reason: typeof record.reason === 'string' ? record.reason : '',
      retryAtMs,
      remainingSeconds,
    });
  }
  return entries;
};

export const readProxyCooldownState = (
  file: AuthFileItem,
  nowMs: number = Date.now(),
  options?: { blockPaymentRequired?: boolean }
): ProxyCooldownState => {
  const cooldownsRaw = file.cooldowns;
  if (Array.isArray(cooldownsRaw)) {
    // Authoritative CPA v8 contract: an empty (or auth-failure-only) cooldowns
    // array means no active local cooldown; never fall through to scalar hints.
    const entries = readCooldownArray(file, nowMs, options);
    if (entries.length > 0) {
      const retryTimes = entries
        .map((entry) => entry.retryAtMs)
        .filter((value): value is number => value !== null && value > nowMs);
      return {
        active: true,
        entries,
        recoverAtMs: retryTimes.length > 0 ? Math.min(...retryTimes) : null,
      };
    }
    return { active: false, entries: [], recoverAtMs: null };
  }

  // Older CPA builds without the structured array: fall back to scalar hints,
  // but only when the state is not explained by an auth/policy failure or disable.
  if (hasBlockingProxyAuthOrPolicyFailure(file)) {
    return { active: false, entries: [], recoverAtMs: null };
  }
  const nextRetryAtMs = readTimestampMs(file.next_retry_after ?? file.nextRetryAfter);
  const quotaBlocked = readBool(
    file.quota_blocked ??
      file.quotaBlocked ??
      file.quota_exceeded ??
      file.quotaExceeded
  );
  const unavailable = readBool(file.unavailable);
  const hasFutureRetry = nextRetryAtMs !== null && nextRetryAtMs > nowMs;
  const activeScalar = (quotaBlocked || unavailable) && hasFutureRetry;
  if (!activeScalar) {
    return { active: false, entries: [], recoverAtMs: null };
  }
  return {
    active: true,
    entries: [],
    recoverAtMs: nextRetryAtMs,
  };
};

export type ProxyCooldownClearBlockReason =
  | 'disabled'
  | 'runtime_only'
  | 'missing_auth_index'
  | 'auth_or_policy_failure'
  | 'not_active';

export interface ProxyCooldownClearAvailability {
  /** The separate "Clear proxy cooldown" action should be offered. */
  visible: boolean;
  /** If not actionable, why. */
  blockedReason?: ProxyCooldownClearBlockReason;
}

/**
 * Decide whether a credential can be offered the per-account proxy-local
 * cooldown clear action. Visibility requires an active proxy-local cooldown on
 * a routable, non-disabled credential with a stable `auth_index`.
 */
export const getProxyCooldownClearAvailability = (
  file: AuthFileItem,
  options?: { runtimeOnly?: boolean; nowMs?: number; disabled?: boolean }
): ProxyCooldownClearAvailability => {
  if (options?.runtimeOnly || readBool(file.runtime_only ?? file.runtimeOnly)) {
    return { visible: false, blockedReason: 'runtime_only' };
  }
  if (options?.disabled === true || isCredentialExplicitlyDisabled(file)) {
    return { visible: false, blockedReason: 'disabled' };
  }
  if (!normalizeAuthIndex(file.authIndex ?? file['auth_index'])) {
    return { visible: false, blockedReason: 'missing_auth_index' };
  }
  if (hasBlockingProxyAuthOrPolicyFailure(file)) {
    return { visible: false, blockedReason: 'auth_or_policy_failure' };
  }
  const state = readProxyCooldownState(file, options?.nowMs);
  if (!state.active) {
    return { visible: false, blockedReason: 'not_active' };
  }
  return { visible: true };
};
