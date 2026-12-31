import { describe, expect, it, vi } from 'vitest';
import type { QuotaCooldownInfo } from '@/services/api';
import type { AuthFileItem, CodexQuotaState } from '@/types';
import {
  CODEX_COOLDOWN_OWNER,
  canReconcileCodexCooldownFromQuota,
  classifyCodexCooldownIdentity,
  codexCooldownOutcome,
  getCodexCooldownTarget,
  hasCodexCooldownGeneration,
  hasSameCodexCredentialIdentity,
  matchesCodexCooldownTarget,
  readCodexGatewayCooldown,
  reconcileCodexCooldown,
  shouldReloadAfterCooldown,
} from './codexCooldownSync';

const makeCodexFile = (overrides: Partial<AuthFileItem> = {}): AuthFileItem => ({
  name: 'codex-a.json',
  type: 'codex',
  provider: 'codex',
  auth_index: 'auth-1',
  account: 'alice@example.com',
  account_id: 'workspace-1',
  disabled: false,
  status: 'active',
  ...overrides,
});

const makeCooldown = (overrides: Partial<QuotaCooldownInfo> = {}): QuotaCooldownInfo => ({
  cooldownId: 10,
  updatedAtMs: 5000,
  authFileName: 'codex-a.json',
  authIndex: 'auth-1',
  accountId: 'workspace-1',
  accountSnapshot: 'alice@example.com',
  provider: 'codex',
  owner: CODEX_COOLDOWN_OWNER,
  recoverAtMs: Date.now() + 60_000,
  ...overrides,
});

const makeHealthyQuota = (): CodexQuotaState => ({
  status: 'success',
  quotaInventoryObserved: true,
  windows: [
    {
      id: 'five-hour',
      label: 'Five hours',
      usedPercent: 15,
      resetLabel: 'later',
      limitWindowSeconds: 18_000,
    },
  ],
});

describe('codexCooldownSync', () => {
  it('requires both mainRateLimitHealthy=true and known healthy quota windows', () => {
    const healthy = makeHealthyQuota();
    expect(canReconcileCodexCooldownFromQuota(healthy, true)).toBe(true);
    expect(canReconcileCodexCooldownFromQuota(healthy, false)).toBe(false);
    expect(canReconcileCodexCooldownFromQuota(healthy, undefined)).toBe(false);
  });

  it('classifies gateway quota cooldowns vs blocking auth/server errors', () => {
    expect(readCodexGatewayCooldown(makeCodexFile({ quota_exceeded: true }))).toMatchObject({
      quota: true,
      blocked: false,
    });
    expect(
      readCodexGatewayCooldown(
        makeCodexFile({ quota_exceeded: true, status: 'error', statusMessage: '401 unauthorized' })
      )
    ).toMatchObject({
      blocked: true,
    });
    expect(
      readCodexGatewayCooldown(makeCodexFile({ status: 'manually_disabled' }))
    ).toMatchObject({
      blocked: true,
    });
  });

  it('reads structured CPA v8 cooldowns without legacy scalar fields', () => {
    const structured = makeCodexFile({
      status: 'error',
      statusMessage: '429 rate_limit_exceeded',
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(readCodexGatewayCooldown(structured)).toMatchObject({
      quota: true,
      blocked: false,
    });
    const authFailure = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'auth_failure',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(readCodexGatewayCooldown(authFailure)).toMatchObject({ blocked: true });
    expect(
      readCodexGatewayCooldown(makeCodexFile({ requires_sign_in: true }))
    ).toMatchObject({ blocked: true });
    expect(
      readCodexGatewayCooldown(makeCodexFile({ quota_blocked: true }))
    ).toMatchObject({ quota: true });
  });

  it('fails closed on conflicting or missing Codex cooldown identity', () => {
    expect(classifyCodexCooldownIdentity(makeCodexFile(), makeCooldown())).toBe('matching');
    expect(
      classifyCodexCooldownIdentity(
        makeCodexFile(),
        makeCooldown({ accountId: 'other-workspace' })
      )
    ).toBe('conflicting');
    expect(
      classifyCodexCooldownIdentity(makeCodexFile(), makeCooldown({ identityConflict: true }))
    ).toBe('conflicting');
    expect(
      classifyCodexCooldownIdentity(
        makeCodexFile({ account_id: undefined, account: undefined }),
        makeCooldown({ accountId: undefined, accountSnapshot: undefined })
      )
    ).toBe('missing');
  });

  it('requires exact filename, authIndex, workspace, and member identity parity between observed and live credentials', () => {
    const base = makeCodexFile();
    expect(hasSameCodexCredentialIdentity(base, makeCodexFile({ disabled: true }))).toBe(true);
    expect(hasSameCodexCredentialIdentity(base, makeCodexFile({ account_id: 'workspace-2' }))).toBe(
      false
    );
    expect(
      hasSameCodexCredentialIdentity(base, makeCodexFile({ account: 'bob@example.com' }))
    ).toBe(false);
    expect(
      hasSameCodexCredentialIdentity(base, makeCodexFile({ name: 'codex-b.json' }))
    ).toBe(false);
    expect(
      hasSameCodexCredentialIdentity(base, makeCodexFile({ auth_index: 'auth-2' }))
    ).toBe(false);
  });

  it('rejects targets with pre-disabled cooldowns, duplicate records, or disabled files without manager cooldown', () => {
    const file = makeCodexFile({ disabled: true, quota_exceeded: true });
    expect(getCodexCooldownTarget(file, [makeCooldown()])).not.toBeNull();
    expect(
      getCodexCooldownTarget(file, [makeCooldown({ earlyRecoveryBlocked: true })])
    ).toBeNull();
    expect(getCodexCooldownTarget(file, [])).toBeNull();
    expect(
      getCodexCooldownTarget(file, [makeCooldown({ cooldownId: 1 }), makeCooldown({ cooldownId: 2 })])
    ).toBeNull();
  });

  it('validates generation fields and target version matching', () => {
    expect(hasCodexCooldownGeneration(makeCooldown())).toBe(true);
    expect(hasCodexCooldownGeneration(makeCooldown({ cooldownId: 0 }))).toBe(false);
    expect(hasCodexCooldownGeneration(makeCooldown({ updatedAtMs: undefined }))).toBe(false);

    const file = makeCodexFile({ quota_exceeded: true, disabled: true });
    const baseCooldown = makeCooldown();
    const target = getCodexCooldownTarget(file, [baseCooldown])!;
    expect(matchesCodexCooldownTarget(target, getCodexCooldownTarget(file, [baseCooldown]))).toBe(
      true
    );
    expect(
      matchesCodexCooldownTarget(
        target,
        getCodexCooldownTarget(file, [makeCooldown({ updatedAtMs: 5001 })])
      )
    ).toBe(false);
  });

  it('reconciles both gateway and manager cooldowns and stops when generation changes', async () => {
    const cooledFile = makeCodexFile({ quota_exceeded: true, disabled: true });
    const clearedGatewayFile = makeCodexFile({ quota_exceeded: false, disabled: true });
    const cooldown = makeCooldown();
    const target = getCodexCooldownTarget(cooledFile, [cooldown])!;

    let files = [cooledFile];
    const resetGateway = vi.fn(async () => {
      files = [clearedGatewayFile];
      return true;
    });
    const recoverManager = vi.fn(async () => true);

    const ok = await reconcileCodexCooldown({
      target,
      isCurrent: () => true,
      readInventory: async () => files,
      readCooldowns: async () => [cooldown],
      resetGateway,
      recoverManager,
    });
    expect(ok).toEqual(codexCooldownOutcome('complete_success', 'succeeded', 'succeeded'));
    expect(shouldReloadAfterCooldown(ok)).toBe(true);
    expect(resetGateway).toHaveBeenCalledWith('auth-1');
    expect(recoverManager).toHaveBeenCalledWith(cooldown);

    // Generation bump cancels before any write.
    const resetGateway2 = vi.fn(async () => true);
    const recoverManager2 = vi.fn(async () => true);
    const stale = await reconcileCodexCooldown({
      target,
      isCurrent: () => true,
      readInventory: async () => [cooledFile],
      readCooldowns: async () => [makeCooldown({ updatedAtMs: 9999 })],
      resetGateway: resetGateway2,
      recoverManager: recoverManager2,
    });
    expect(stale).toEqual(codexCooldownOutcome('stale_cancelled', 'not_attempted', 'not_attempted'));
    expect(shouldReloadAfterCooldown(stale)).toBe(false);
    expect(resetGateway2).not.toHaveBeenCalled();
    expect(recoverManager2).not.toHaveBeenCalled();
  });

  it('keeps gatewaySignature stable while remaining_seconds ticks', () => {
    const retryAt = new Date(Date.now() + 60_000).toISOString();
    const fileAt60 = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: retryAt,
          remaining_seconds: 60,
        },
      ],
    });
    const fileAt59 = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: retryAt,
          remaining_seconds: 59,
        },
      ],
    });
    const targetAt60 = getCodexCooldownTarget(fileAt60, [])!;
    const targetAt59 = getCodexCooldownTarget(fileAt59, [])!;
    expect(targetAt59.gatewaySignature).toBe(targetAt60.gatewaySignature);
    expect(matchesCodexCooldownTarget(targetAt60, targetAt59)).toBe(true);
  });

  it('changes gatewaySignature when retry_at genuinely changes', () => {
    const fileA = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    const fileB = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(Date.now() + 120_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(getCodexCooldownTarget(fileA, [])!.gatewaySignature).not.toBe(
      getCodexCooldownTarget(fileB, [])!.gatewaySignature
    );
  });

  it.each([
    ['unauthorized', { reason: 'unauthorized', http_status: 401 }],
    ['invalid_grant', { reason: 'invalid_grant' }],
    ['forbidden', { reason: 'quota', http_status: 403 }],
  ])('treats structured-only auth/policy cooldown as blocked: %s', (_name, entry) => {
    const file = makeCodexFile({
      status: 'active',
      statusMessage: '',
      cooldowns: [
        {
          scope: 'credential',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
          ...entry,
        },
      ],
    });
    expect(readCodexGatewayCooldown(file)).toMatchObject({ blocked: true, quota: false });
    expect(getCodexCooldownTarget(file, [])).toBeNull();
  });

  it('keeps HTTP 402 / payment_required as quota on the Codex workflow', () => {
    const file = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'payment_required',
          http_status: 402,
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(readCodexGatewayCooldown(file)).toMatchObject({ quota: true, blocked: false });
  });

  it('treats an authoritative empty or expired cooldowns array as non-quota, ignoring stale scalars', () => {
    const empty = makeCodexFile({ cooldowns: [], quota_blocked: true, quota_exceeded: true });
    expect(readCodexGatewayCooldown(empty)).toMatchObject({ quota: false });
    const expired = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 0,
        },
      ],
      quota_blocked: true,
    });
    expect(readCodexGatewayCooldown(expired)).toMatchObject({ quota: false });
  });

  it('treats mixed quota + auth structured entries as blocked', () => {
    const file = makeCodexFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
        {
          scope: 'model',
          model_key: 'gpt-5',
          reason: 'invalid_grant',
          http_status: 400,
          retry_at: new Date(Date.now() + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(readCodexGatewayCooldown(file)).toMatchObject({ blocked: true });
    expect(getCodexCooldownTarget(file, [])).toBeNull();
  });
});
