import type { ClaudeResetStatus } from '@/types/quota';
import { isRecord } from '@/utils/helpers';
import {
  CLAUDE_RESET_FINGERPRINT_PATTERN,
  getClaudeResetBlockReason,
  parseClaudeResetStatus,
} from '@/utils/quota/claudeReset';
import {
  CLAUDE_PROFILE_URL,
  CLAUDE_RESET_REQUEST_HEADERS,
  CLAUDE_RESET_STATUS_URL,
} from '@/utils/quota/constants';
import { getStatusFromError } from '@/utils/quota/formatters';
import {
  acquireCodexResetCreditLocks,
  isCodexResetCreditLockActive,
} from '@/utils/quota/resetCreditLock';
import { apiCallApi } from './apiCall';
import { authFilesApi } from './authFiles';
import { createScopedApiRequestConfig, type ApiClientRequestScope } from './client';

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const GRANT_ID = /^[a-z0-9_-]{1,40}$/;
const REQUEST_ID = /^[A-Za-z0-9_-]{1,64}$/;
/** An unknown claim may only be retried with its original request ID inside this window. */
const RETRY_MS = 10 * 60 * 1000;
/**
 * CPA gives up on an upstream call after 60 seconds, so once this long has passed since a
 * request ID was last sent, the live grant count shows whatever that request did.
 */
const IN_FLIGHT_MS = 2 * 60 * 1000;
/**
 * Management responses that are sent before the call leaves CPA: 400 for request validation or
 * an unresolvable `$TOKEN$`, and 401/403 from management authentication.
 */
const NOT_DISPATCHED_STATUSES = new Set([400, 401, 403]);
const RESULTS = [
  'reset',
  'already_used',
  'not_limited',
  'cooldown',
  'ineligible',
  'unavailable',
] as const;
export type ClaudeResetResult =
  | (typeof RESULTS)[number]
  | 'cooldown_clear_failed'
  | 'auth_error'
  | 'rate_limited';
export type ClaudeResetPending = {
  authIndex: string;
  organizationId: string;
  grantId: string;
  requestId: string;
  createdAt: number;
  /** The grant's resets_left read right before submission; absent on older records. */
  baselineRemaining?: number;
  /** Opaque credential identity snapshot; absent on older records. */
  credentialFingerprint?: string;
  /** Live Claude account UUID when the claim was prepared; absent on older records. */
  accountId?: string;
  /** When the request ID was last sent; older records only have `createdAt`. */
  lastDispatchAt?: number;
  /**
   * Set once the clock was found behind the last dispatch. The elapsed time is unknown from then
   * on, so the request ID is never sent again.
   */
  retryClosed?: true;
} & ({ phase: 'claim' } | { phase: 'sync'; outcome: 'reset' | 'already_used' });
type SyncPending = Extract<ClaudeResetPending, { phase: 'sync' }>;
type LiveIdentity = { organizationId: string; accountId: string | null };

export type ClaudeResetReconciliation =
  | { state: 'none' }
  // 'settling': past the retry window, but the last attempt may still reach Claude.
  | { state: 'claim' | 'sync' | 'settling'; pending: ClaudeResetPending }
  | {
      state: 'cleared';
      reason: 'not_consumed' | 'unverified' | 'identity_changed';
      status: ClaudeResetStatus | null;
    };

export interface ClaudeResetLock {
  renew: () => boolean;
  release: () => void;
}

export interface ClaudeResetSessionGuards {
  storage: Storage;
  storageKey: string;
  /** Resolves null when another tab or same-origin context holds the lock. */
  acquireLock: () => Promise<ClaudeResetLock | null>;
  isLockActive: () => boolean;
}

type IdentityParams = {
  authIndex: string;
  credentialFingerprint: string;
  requestScope: ApiClientRequestScope;
  isCurrent: () => boolean;
  now?: () => number;
};
type RedeemParams = IdentityParams & {
  grantId: string;
  expectedRemaining?: number;
  expectedRequestId?: string;
};

const readBody = async (authIndex: string, url: string, scope: ApiClientRequestScope) => {
  const result = await apiCallApi.request(
    { authIndex, method: 'GET', url, header: { ...CLAUDE_RESET_REQUEST_HEADERS } },
    { ...createScopedApiRequestConfig(scope), timeout: 12000 }
  );
  if (result.statusCode === 401 || result.statusCode === 403) throw new Error('auth_error');
  if (result.statusCode === 429) throw new Error('rate_limited');
  if (result.statusCode < 200 || result.statusCode >= 300 || !isRecord(result.body))
    throw new Error('read_error');
  return result.body;
};

/** Reads the reset program; null when the account is no longer offered it at all. */
const readResetProgram = async (
  authIndex: string,
  scope: ApiClientRequestScope
): Promise<ClaudeResetStatus | null> => {
  const body = await readBody(authIndex, CLAUDE_RESET_STATUS_URL, scope);
  if (body.cedar_ember == null) return null;
  const status = parseClaudeResetStatus(body.cedar_ember);
  if (!status) throw new Error('read_error');
  return status;
};

export const readClaudeResetStatus = async (
  authIndex: string,
  scope: ApiClientRequestScope
): Promise<ClaudeResetStatus> => {
  const status = await readResetProgram(authIndex, scope);
  if (!status) throw new Error('read_error');
  return status;
};

const secureRequestId = (): string => {
  if (typeof globalThis.crypto?.randomUUID === 'function') return globalThis.crypto.randomUUID();
  if (typeof globalThis.crypto?.getRandomValues !== 'function')
    throw new Error('safety_unavailable');
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('');
};

const isWithinRetryWindow = (pending: ClaudeResetPending, now: number): boolean => {
  const age = now - pending.createdAt;
  // A clock set back behind the last dispatch no longer says how much time has passed.
  return (
    !pending.retryClosed &&
    age >= 0 &&
    age < RETRY_MS &&
    now >= (pending.lastDispatchAt ?? pending.createdAt)
  );
};

// Without Web Locks the shared lease is the only cross-tab exclusion, so it is renewed right
// before every journal write, including the one ahead of a submission, and the operation stops
// if another context took over.
const keepLock = (lock: ClaudeResetLock | null): void => {
  if (lock && !lock.renew()) throw new Error('busy');
};

const isUuid = (value: unknown): value is string => typeof value === 'string' && UUID.test(value);
const isTime = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value);
const isCount = (value: unknown): boolean => Number.isSafeInteger(value) && Number(value) >= 0;
const isFingerprint = (value: unknown): boolean =>
  typeof value === 'string' && CLAUDE_RESET_FINGERPRINT_PATTERN.test(value);
/** Fields added after the first release are optional, but never accepted malformed. */
const isOptional = (value: unknown, valid: (value: unknown) => boolean): boolean =>
  value === undefined || valid(value);

const parsePending = (value: unknown): ClaudeResetPending => {
  if (
    !isRecord(value) ||
    typeof value.authIndex !== 'string' ||
    !value.authIndex ||
    !isUuid(value.organizationId) ||
    typeof value.grantId !== 'string' ||
    !GRANT_ID.test(value.grantId) ||
    typeof value.requestId !== 'string' ||
    !REQUEST_ID.test(value.requestId) ||
    !isTime(value.createdAt) ||
    !isOptional(value.baselineRemaining, isCount) ||
    !isOptional(value.credentialFingerprint, isFingerprint) ||
    !isOptional(value.accountId, isUuid) ||
    !isOptional(value.lastDispatchAt, isTime) ||
    !isOptional(value.retryClosed, (flag) => flag === true) ||
    (value.phase !== 'claim' && value.phase !== 'sync') ||
    (value.phase === 'sync' && value.outcome !== 'reset' && value.outcome !== 'already_used')
  )
    throw new Error('storage_error');
  return value as ClaudeResetPending;
};

export class ClaudeResetSession {
  private inFlight = false;
  private memoryPending: ClaudeResetPending | null = null;

  constructor(
    private readonly guards?: ClaudeResetSessionGuards,
    private readonly guardError?: string
  ) {}

  get pending(): ClaudeResetPending | null {
    if (!this.guards) return this.memoryPending;
    try {
      const raw = this.guards.storage.getItem(this.guards.storageKey);
      return raw ? parsePending(JSON.parse(raw)) : null;
    } catch {
      throw new Error('storage_error');
    }
  }

  /** True while this tab or another same-origin context is processing this credential. */
  isBusy(): boolean {
    if (this.inFlight) return true;
    try {
      return Boolean(this.guards?.isLockActive());
    } catch {
      return false;
    }
  }

  redeem(params: RedeemParams): Promise<ClaudeResetResult> {
    return this.withLock((lock) => this.execute(params, lock));
  }

  /** Resolves a stored record against the live account. Read-only: it never submits a claim. */
  reconcile(params: IdentityParams): Promise<ClaudeResetReconciliation> {
    return this.withLock((lock) => this.reconcileRecord(params, lock));
  }

  private savePending(value: ClaudeResetPending | null): void {
    if (this.guards) {
      try {
        if (value) this.guards.storage.setItem(this.guards.storageKey, JSON.stringify(value));
        else this.guards.storage.removeItem(this.guards.storageKey);
      } catch {
        throw new Error('storage_error');
      }
    }
    this.memoryPending = value;
  }

  /**
   * Replaces the journal entry this operation owns (`ownedRequestId`, or none). After an await
   * the lease may have lapsed and another tab may have taken over, so the lease is renewed and
   * the stored entry checked first; a stalled tab must never clobber a newer operation.
   */
  private commitPending(
    ownedRequestId: string | null,
    next: ClaudeResetPending | null,
    lock: ClaudeResetLock | null
  ): void {
    keepLock(lock);
    if ((this.pending?.requestId ?? null) !== ownedRequestId) throw new Error('request_changed');
    this.savePending(next);
  }

  private async withLock<T>(run: (lock: ClaudeResetLock | null) => Promise<T>): Promise<T> {
    if (this.guardError) throw new Error(this.guardError);
    if (this.inFlight) throw new Error('busy');
    this.inFlight = true;
    let lock: ClaudeResetLock | null = null;
    try {
      if (this.guards) {
        lock = await this.guards.acquireLock();
        if (!lock) throw new Error('busy');
      }
      return await run(lock);
    } finally {
      lock?.release();
      this.inFlight = false;
    }
  }

  /** The organization and account currently behind the credential's token. */
  private async readLiveIdentity(params: IdentityParams): Promise<LiveIdentity> {
    const profile = await readBody(params.authIndex, CLAUDE_PROFILE_URL, params.requestScope);
    if (!params.isCurrent()) throw new Error('connection_changed');
    const organizationId = isRecord(profile.organization) ? profile.organization.uuid : null;
    if (!isUuid(organizationId)) throw new Error('organization_error');
    const accountId = isRecord(profile.account) ? profile.account.uuid : null;
    return {
      organizationId: organizationId.toLowerCase(),
      accountId: isUuid(accountId) ? accountId.toLowerCase() : null,
    };
  }

  /** A re-uploaded file can keep its name and auth index, so check the live account as well. */
  private async matchesRecordedIdentity(
    pending: ClaudeResetPending,
    params: IdentityParams
  ): Promise<boolean> {
    if (pending.authIndex !== params.authIndex) return false;
    if (
      pending.credentialFingerprint !== undefined &&
      pending.credentialFingerprint !== params.credentialFingerprint
    )
      return false;
    const live = await this.readLiveIdentity(params);
    if (live.organizationId !== pending.organizationId) return false;
    // Several accounts can share an organization. Only records from before the account was
    // recorded fall back to the organization alone; otherwise the live account must match.
    return pending.accountId === undefined || live.accountId === pending.accountId;
  }

  private async prepare(params: RedeemParams, now: () => number): Promise<ClaudeResetPending> {
    if (!params.isCurrent()) throw new Error('connection_changed');
    const identity = await this.readLiveIdentity(params);
    const status = await readClaudeResetStatus(params.authIndex, params.requestScope);
    if (!params.isCurrent()) throw new Error('connection_changed');
    const reason = getClaudeResetBlockReason(status, params.grantId, now());
    if (reason) throw new Error(reason);
    const remaining = status.grants.find((grant) => grant.id === params.grantId)?.resetsLeft;
    if (remaining === undefined) throw new Error('unknown_grant');
    if (params.expectedRemaining !== undefined && remaining !== params.expectedRemaining)
      throw new Error('eligibility_changed');
    return {
      authIndex: params.authIndex,
      organizationId: identity.organizationId,
      ...(identity.accountId ? { accountId: identity.accountId } : {}),
      grantId: params.grantId,
      requestId: secureRequestId(),
      createdAt: now(),
      baselineRemaining: remaining,
      credentialFingerprint: params.credentialFingerprint,
      phase: 'claim',
    };
  }

  private async execute(
    params: RedeemParams,
    lock: ClaudeResetLock | null
  ): Promise<ClaudeResetResult> {
    const now = params.now ?? Date.now;
    if (!params.isCurrent()) throw new Error('connection_changed');
    const existing = this.pending;
    if (params.expectedRequestId !== undefined) {
      if (!existing || existing.requestId !== params.expectedRequestId)
        throw new Error('request_changed');
    } else if (existing) {
      throw new Error('pending');
    }
    if (!existing) return this.submit(await this.prepare(params, now), params, lock, false);
    if (existing.grantId !== params.grantId) throw new Error('pending');
    // Expired claims are resolved by read-only reconciliation, never by a late retry.
    if (existing.phase === 'claim' && !isWithinRetryWindow(existing, now()))
      throw new Error('retry_expired');
    if (!(await this.matchesRecordedIdentity(existing, params))) {
      this.commitPending(existing.requestId, null, lock);
      throw new Error('identity_changed');
    }
    if (existing.phase === 'sync') return this.synchronize(existing, params, lock);
    // The identity read takes time, so the window is checked again right before resending.
    if (!isWithinRetryWindow(existing, now())) throw new Error('retry_expired');
    return this.submit(existing, params, lock, true);
  }

  private async submit(
    pending: ClaudeResetPending,
    params: RedeemParams,
    lock: ClaudeResetLock | null,
    isRetry: boolean
  ): Promise<ClaudeResetResult> {
    // Persisted before sending, so a reload cannot mint another request ID and reconciliation
    // knows how long this request ID may still be on its way.
    const dispatched: ClaudeResetPending = {
      ...pending,
      lastDispatchAt: (params.now ?? Date.now)(),
    };
    this.commitPending(isRetry ? pending.requestId : null, dispatched, lock);
    let result: ClaudeResetResult;
    try {
      result = await this.claim(dispatched, params.requestScope);
    } catch (error) {
      // The management layer refused the call before it left CPA, so Claude never saw it.
      if (!isRetry && error instanceof Error && error.message === 'not_submitted')
        this.commitPending(dispatched.requestId, null, lock);
      throw error;
    }
    if (result === 'reset' || result === 'already_used') {
      const recovery: SyncPending = { ...dispatched, phase: 'sync', outcome: result };
      this.commitPending(dispatched.requestId, recovery, lock);
      return this.synchronize(recovery, params, lock);
    }
    // Any other answer settles a first submission. A retry's answer says nothing about the
    // original attempt, so its record stays for live reconciliation.
    if (!isRetry) this.commitPending(dispatched.requestId, null, lock);
    return result;
  }

  private async synchronize(
    pending: SyncPending,
    params: IdentityParams,
    lock: ClaudeResetLock | null
  ): Promise<ClaudeResetResult> {
    if (!params.isCurrent()) return 'cooldown_clear_failed';
    try {
      const sync = await authFilesApi.resetQuota(pending.authIndex, params.requestScope);
      if (sync.status !== 'ok' || sync.auth_index !== pending.authIndex)
        return 'cooldown_clear_failed';
    } catch {
      return 'cooldown_clear_failed';
    }
    this.commitPending(pending.requestId, null, lock);
    return pending.outcome;
  }

  private async claim(
    pending: ClaudeResetPending,
    scope: ApiClientRequestScope
  ): Promise<ClaudeResetResult> {
    let result;
    try {
      result = await apiCallApi.request(
        {
          authIndex: pending.authIndex,
          method: 'POST',
          url: `https://api.anthropic.com/api/organizations/${pending.organizationId}/reset_rate_limits`,
          header: { ...CLAUDE_RESET_REQUEST_HEADERS },
          data: JSON.stringify({
            program: 'cedar_ember',
            grant_id: pending.grantId,
            request_id: pending.requestId,
          }),
        },
        { ...createScopedApiRequestConfig(scope), timeout: 25000 }
      );
    } catch (error) {
      const status = getStatusFromError(error);
      if (status !== undefined && NOT_DISPATCHED_STATUSES.has(status))
        throw new Error('not_submitted');
      // A transport error cannot prove whether the grant was consumed.
      throw new Error('unknown');
    }
    if (result.statusCode === 401 || result.statusCode === 403) return 'auth_error';
    if (result.statusCode === 429) return 'rate_limited';
    const code = isRecord(result.body) ? result.body.result : null;
    if (
      result.statusCode >= 200 &&
      result.statusCode < 300 &&
      RESULTS.includes(code as (typeof RESULTS)[number])
    ) {
      return code as (typeof RESULTS)[number];
    }
    throw new Error('unknown');
  }

  private async reconcileRecord(
    params: IdentityParams,
    lock: ClaudeResetLock | null
  ): Promise<ClaudeResetReconciliation> {
    const now = params.now ?? Date.now;
    const pending = this.pending;
    if (!pending) return { state: 'none' };
    if (!(await this.matchesRecordedIdentity(pending, params))) {
      this.commitPending(pending.requestId, null, lock);
      return { state: 'cleared', reason: 'identity_changed', status: null };
    }
    if (pending.phase === 'sync') return { state: 'sync', pending };
    const status = await readResetProgram(params.authIndex, params.requestScope);
    if (!params.isCurrent()) throw new Error('connection_changed');
    const remaining = status?.grants.find((grant) => grant.id === pending.grantId)?.resetsLeft;
    const baseline = pending.baselineRemaining;
    if (remaining !== undefined && baseline !== undefined && remaining < baseline) {
      // The grant was spent after the claim was recorded: only the gateway sync remains.
      const recovery: SyncPending = { ...pending, phase: 'sync', outcome: 'reset' };
      this.commitPending(pending.requestId, recovery, lock);
      return { state: 'sync', pending: recovery };
    }
    if (isWithinRetryWindow(pending, now())) return { state: 'claim', pending };
    // Past the retry window nothing is resent, but the last attempt may still be on its way.
    const sinceDispatch = now() - (pending.lastDispatchAt ?? pending.createdAt);
    if (sinceDispatch < 0) {
      // The clock moved backwards, so the elapsed time is unknown: the window stays closed and
      // the last attempt gets a full in-flight period from now.
      const restarted: ClaudeResetPending = {
        ...pending,
        lastDispatchAt: now(),
        retryClosed: true,
      };
      this.commitPending(pending.requestId, restarted, lock);
      return { state: 'settling', pending: restarted };
    }
    if (sinceDispatch < IN_FLIGHT_MS) return { state: 'settling', pending };
    // Nothing sent for this record can still arrive, so live evidence resolves it instead of
    // blocking this credential indefinitely.
    this.commitPending(pending.requestId, null, lock);
    return {
      state: 'cleared',
      reason: remaining !== undefined && remaining === baseline ? 'not_consumed' : 'unverified',
      status,
    };
  }
}

const sessions = new Map<string, ClaudeResetSession>();

const acquireSharedLock = async (lockKey: string): Promise<ClaudeResetLock | null> => {
  const result = await acquireCodexResetCreditLocks([lockKey]);
  if (!result.acquired) return null;
  if (result.lockMechanism === 'memory') {
    // Neither Web Locks nor shared storage are usable, so other tabs could not see this lock.
    result.handle.release();
    throw new Error('safety_unavailable');
  }
  return result.handle;
};

export const getClaudeResetSession = (
  scopeKey: string,
  credentialKey: string
): ClaudeResetSession => {
  // scopeKey is the existing non-secret connection fingerprint, never a management key.
  const key = `cpamp:claude-reset:${scopeKey}:${credentialKey}`;
  const existing = sessions.get(key);
  if (existing) return existing;
  let session: ClaudeResetSession;
  try {
    const storage = globalThis.localStorage;
    if (!scopeKey || !storage) throw new Error('unavailable');
    // The shared reset lock uses Web Locks where available and a storage lease otherwise, so
    // plain-HTTP LAN deployments without Web Locks can still redeem safely.
    const lockKey = `${scopeKey}::claude-cred::${credentialKey}`;
    session = new ClaudeResetSession({
      storage,
      storageKey: key,
      acquireLock: () => acquireSharedLock(lockKey),
      isLockActive: () => isCodexResetCreditLockActive(lockKey),
    });
  } catch {
    session = new ClaudeResetSession(undefined, 'safety_unavailable');
  }
  sessions.set(key, session);
  return session;
};

/** Whether a recovery record exists. An unreadable record also needs the user's attention. */
export const hasClaudeResetPending = (scopeKey: string, credentialKey: string): boolean => {
  try {
    return getClaudeResetSession(scopeKey, credentialKey).pending !== null;
  } catch {
    return true;
  }
};
