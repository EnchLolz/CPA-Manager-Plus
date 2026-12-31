import { describe, expect, it, vi } from 'vitest';
import type { QuotaCooldownInfo } from '@/services/api';
import type { AuthFileItem, ClaudeQuotaState } from '@/types';
import {
  CLAUDE_COOLDOWN_OWNER,
  CLAUDE_COOLDOWN_REASON_CODE,
  classifyClaudeCooldownIdentity,
  getClaudeCooldownTarget,
  hasBlockingClaudeCooldownDiagnostics,
  hasBlockingClaudeCredentialStatus,
  hasClaudeCooldownGeneration,
  hasSameClaudeCredentialIdentity,
  isKnownHealthyClaudeQuota,
  matchesClaudeCooldownTarget,
  reconcileClaudeCooldown,
} from './claudeCooldownSync';
import type { AccountRow } from './accountRows';

const makeClaudeFile = (overrides: Partial<AuthFileItem> = {}): AuthFileItem => ({
  name: 'claude-a.json',
  type: 'claude',
  provider: 'claude',
  auth_index: 'auth-claude-1',
  email: 'Alice@Example.com',
  disabled: false,
  status: 'active',
  ...overrides,
});

const makeCooldown = (overrides: Partial<QuotaCooldownInfo> = {}): QuotaCooldownInfo => ({
  cooldownId: 42,
  updatedAtMs: 12_000,
  authFileName: 'claude-a.json',
  authIndex: 'auth-claude-1',
  accountSnapshot: 'alice@example.com',
  provider: 'claude',
  owner: CLAUDE_COOLDOWN_OWNER,
  reasonCode: CLAUDE_COOLDOWN_REASON_CODE,
  windowKind: 'five_hour',
  recoverAtMs: 1_800_000_000_000,
  ...overrides,
});

const makeRow = (overrides: Partial<AccountRow> = {}): AccountRow => {
  const raw = overrides.raw ?? makeClaudeFile();
  return {
    selectionKey: 'claude-a.json::auth-claude-1',
    fileName: raw.name,
    provider: 'claude',
    authIndex: 'auth-claude-1',
    accountLabel: 'alice@example.com',
    disabled: Boolean(raw.disabled),
    runtimeOnly: Boolean(raw.runtimeOnly),
    raw,
    quota: {
      status: 'ok',
      remainingPercent: 72,
      usedPercent: 28,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: null,
      source: 'cache',
    },
    inspection: null,
    statusMessage: '',
    ...overrides,
  } as AccountRow;
};

describe('claudeCooldownSync', () => {
  it('exposes the frozen Claude cooldown owner and reason constants', () => {
    expect(CLAUDE_COOLDOWN_OWNER).toBe('cpamp_claude_quota_429');
    expect(CLAUDE_COOLDOWN_REASON_CODE).toBe('claude_shared_quota_exhausted');
  });

  it('classifies Claude identity using normalized email/account without Codex workspace rules', () => {
    const file = makeClaudeFile({ email: 'Alice@Example.com' });
    expect(classifyClaudeCooldownIdentity(file, makeCooldown())).toBe('matching');
    expect(
      classifyClaudeCooldownIdentity(
        makeClaudeFile({ email: 'alice@example.com' }),
        makeCooldown({ accountSnapshot: undefined })
      )
    ).toBe('matching');
    expect(
      classifyClaudeCooldownIdentity(
        makeClaudeFile({ email: undefined, account: undefined }),
        makeCooldown({ accountSnapshot: 'alice@example.com' })
      )
    ).toBe('missing');
    expect(
      classifyClaudeCooldownIdentity(
        makeClaudeFile({ email: 'bob@example.com' }),
        makeCooldown({ accountSnapshot: 'alice@example.com' })
      )
    ).toBe('conflicting');
    expect(
      classifyClaudeCooldownIdentity(
        makeClaudeFile({ email: 'alice@example.com', account: 'other@example.com' }),
        makeCooldown({ accountSnapshot: 'alice@example.com' })
      )
    ).toBe('conflicting');
    expect(
      classifyClaudeCooldownIdentity(file, makeCooldown({ identityConflict: true }))
    ).toBe('conflicting');
    expect(
      hasSameClaudeCredentialIdentity(
        makeClaudeFile({ email: 'Alice@Example.com' }),
        makeClaudeFile({ email: 'alice@example.com' })
      )
    ).toBe(true);
    expect(
      hasSameClaudeCredentialIdentity(
        makeClaudeFile({ email: 'alice@example.com' }),
        makeClaudeFile({ auth_index: 'auth-claude-2' })
      )
    ).toBe(false);
  });

  it('validates healthy Claude shared base windows strictly', () => {
    const base: ClaudeQuotaState = {
      status: 'success',
      windows: [
        { id: 'five-hour', label: '5-hour limit', usedPercent: 0, resetLabel: '-' },
        { id: 'seven-day', label: '7-day limit', usedPercent: 45, resetLabel: '-' },
      ],
    };
    expect(isKnownHealthyClaudeQuota(base)).toBe(true);
    expect(isKnownHealthyClaudeQuota({ ...base, windows: [base.windows[0]] })).toBe(false);
    expect(isKnownHealthyClaudeQuota({ ...base, windows: [base.windows[1]] })).toBe(false);
    expect(isKnownHealthyClaudeQuota({
      ...base,
      windows: [base.windows[0], { ...base.windows[1], usedPercent: null }],
    })).toBe(false);

    expect(
      isKnownHealthyClaudeQuota({
        status: 'success',
        windows: [
          { id: 'five-hour', label: '5-hour limit', usedPercent: 0, resetLabel: '-' },
          { id: 'seven-day', label: '7-day limit', usedPercent: 100, resetLabel: '-' },
        ],
      })
    ).toBe(false);

    expect(
      isKnownHealthyClaudeQuota({
        status: 'success',
        windows: [
          {
            id: 'weekly-scoped-sonnet',
            label: 'Weekly Sonnet',
            usedPercent: 10,
            resetLabel: '-',
            modelScope: { kind: 'models', models: ['claude-sonnet'], complete: true },
          },
        ],
      })
    ).toBe(false);

    expect(
      isKnownHealthyClaudeQuota({
        status: 'success',
        windows: [],
        extraUsage: { is_enabled: true, utilization: 10, monthly_limit: 1000, used_credits: 100 },
      })
    ).toBe(false);

    expect(
      isKnownHealthyClaudeQuota({
        status: 'error',
        error: '401 Unauthorized',
        errorStatus: 401,
        windows: [{ id: 'five-hour', label: '5-hour limit', usedPercent: 10, resetLabel: '-' }],
      })
    ).toBe(false);
  });

  it('fails closed for missing, pre-disabled, conflicting, blocking-status, or ambiguous cooldown targets', () => {
    const file = makeClaudeFile();
    expect(getClaudeCooldownTarget(file, [makeCooldown()])?.accountSnapshot).toBe(
      'alice@example.com'
    );
    expect(
      getClaudeCooldownTarget(file, [makeCooldown({ earlyRecoveryBlocked: true })])
    ).toBeNull();
    expect(
      getClaudeCooldownTarget(file, [makeCooldown({ owner: 'cpamp_usage_429' })])
    ).toBeNull();
    expect(
      getClaudeCooldownTarget(file, [
        makeCooldown({ cooldownId: 1 }),
        makeCooldown({ cooldownId: 2 }),
      ])
    ).toBeNull();
    expect(
      getClaudeCooldownTarget(
        makeClaudeFile({ status: 'error', status_message: '401 unauthorized' }),
        [makeCooldown()]
      )
    ).toBeNull();
    expect(
      hasBlockingClaudeCredentialStatus(makeClaudeFile({ status: 'manually_disabled' }))
    ).toBe(true);
    expect(
      hasBlockingClaudeCooldownDiagnostics(
        makeRow({
          quota: {
            status: 'error',
            remainingPercent: null,
            usedPercent: null,
            resetLabel: '-',
            resetAtMs: null,
            resetAccuracy: 'unknown',
            planType: null,
            source: 'none',
            errorStatus: 401,
            error: 'unauthorized',
          },
        })
      )
    ).toBe(true);
    expect(hasClaudeCooldownGeneration(makeCooldown({ cooldownId: 0 }))).toBe(false);
    expect(hasClaudeCooldownGeneration(makeCooldown())).toBe(true);
  });

  it('reconciles a matching Claude cooldown after re-verifying live inventory and cooldown generation', async () => {
    const file = makeClaudeFile({ disabled: true });
    const cooldown = makeCooldown();
    const target = getClaudeCooldownTarget(file, [cooldown]);
    expect(target).not.toBeNull();
    expect(matchesClaudeCooldownTarget(target!, target)).toBe(true);

    const recoverManager = vi.fn(async () => ({ recovered: true }));
    const outcome = await reconcileClaudeCooldown({
      target: target!,
      isCurrent: () => true,
      readInventory: async () => [file],
      readCooldowns: async () => [cooldown],
      recoverManager,
    });
    expect(outcome).toEqual({ status: 'complete_success', manager: 'succeeded' });
    expect(recoverManager).toHaveBeenCalledWith(cooldown);
  });

  it('cancels stale or blocked Claude recovery without calling recoverManager', async () => {
    const file = makeClaudeFile({ disabled: true });
    const cooldown = makeCooldown();
    const target = getClaudeCooldownTarget(file, [cooldown])!;
    const recoverManager = vi.fn(async () => ({ recovered: true }));

    const blocked = await reconcileClaudeCooldown({
      target,
      isCurrent: () => true,
      readInventory: async () => [file],
      readCooldowns: async () => [makeCooldown({ earlyRecoveryBlocked: true })],
      recoverManager,
    });
    expect(blocked).toEqual({
      status: 'stale_cancelled',
      manager: 'stale',
      reason: 'early_recovery_blocked',
    });
    expect(recoverManager).not.toHaveBeenCalled();

    const rejected = await reconcileClaudeCooldown({
      target,
      isCurrent: () => true,
      readInventory: async () => [file],
      readCooldowns: async () => [cooldown],
      recoverManager: async () => ({ recovered: false, reason: 'still_exhausted' }),
    });
    expect(rejected).toEqual({
      status: 'stale_cancelled',
      manager: 'stale',
      reason: 'still_exhausted',
    });
  });
});
