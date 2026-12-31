import { describe, expect, it } from 'vitest';
import type { AuthFileItem } from '@/types';
import {
  getProxyCooldownClearAvailability,
  isCredentialExplicitlyDisabled,
  readProxyCooldownState,
} from './proxyCooldown';

const NOW = 1_800_000_000_000;

const makeFile = (overrides: Partial<AuthFileItem> = {}): AuthFileItem => ({
  name: 'cred.json',
  type: 'claude',
  provider: 'claude',
  auth_index: 'auth-1',
  status: 'active',
  ...overrides,
});

describe('readProxyCooldownState', () => {
  it('detects active entries from the CPA v8 cooldowns array across providers', () => {
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          model_key: '',
          reason: 'quota',
          retry_at: new Date(NOW + 120_000).toISOString(),
          remaining_seconds: 120,
        },
        {
          scope: 'model',
          model_key: 'claude-sonnet',
          reason: 'cooldown',
          retry_at: new Date(NOW - 10_000).toISOString(),
          remaining_seconds: 0,
        },
      ],
    });
    const state = readProxyCooldownState(file, NOW);
    expect(state.active).toBe(true);
    expect(state.entries).toHaveLength(1);
    expect(state.entries[0]).toMatchObject({ scope: 'credential', reason: 'quota' });
    expect(state.recoverAtMs).toBe(Date.parse(new Date(NOW + 120_000).toISOString()));
  });

  it('ignores expired entries and reports inactive when none remain', () => {
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(NOW - 60_000).toISOString(),
          remaining_seconds: 0,
        },
      ],
    });
    expect(readProxyCooldownState(file, NOW)).toEqual({
      active: false,
      entries: [],
      recoverAtMs: null,
    });
  });

  it('falls back to scalar quota_exceeded + future next_retry_after for older builds', () => {
    const file = makeFile({
      quota_exceeded: true,
      next_retry_after: Math.floor((NOW + 300_000) / 1000),
      status: 'error',
      statusMessage: '429 rate_limit_exceeded',
    });
    const state = readProxyCooldownState(file, NOW);
    expect(state.active).toBe(true);
    expect(state.recoverAtMs).toBe(Math.floor((NOW + 300_000) / 1000) * 1000);
  });

  it('does not treat auth or policy failures as proxy cooldowns', () => {
    for (const file of [
      makeFile({ unavailable: true, status: 'error', statusMessage: '401 unauthorized' }),
      makeFile({ unavailable: true, status: 'error', statusMessage: '403 forbidden' }),
      makeFile({ unavailable: true, status: 'error', statusMessage: 'account suspended' }),
      makeFile({ unavailable: true, status: 'error', statusMessage: 'account banned' }),
      makeFile({ unavailable: true, status: 'manually_disabled' }),
      makeFile({ unavailable: true, statusCode: 401 }),
    ]) {
      expect(readProxyCooldownState(file, NOW).active).toBe(false);
    }
  });

  it('does not treat expired scalar hints as active', () => {
    const file = makeFile({
      quota_exceeded: true,
      next_retry_after: Math.floor((NOW - 60_000) / 1000),
      status: 'error',
    });
    expect(readProxyCooldownState(file, NOW).active).toBe(false);
  });

  it('treats auth_failure cooldown entries as auth failure, not active quota cooldown', () => {
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'auth_failure',
          retry_at: new Date(NOW + 120_000).toISOString(),
          remaining_seconds: 120,
        },
      ],
    });
    expect(readProxyCooldownState(file, NOW).active).toBe(false);
  });

  it('supports CPA v8 quota_blocked scalar with cooldowns absent/null', () => {
    for (const cooldowns of [undefined, null] as const) {
      const file = makeFile({
        cooldowns: cooldowns as AuthFileItem['cooldowns'],
        quota_blocked: true,
        next_retry_after: new Date(NOW + 300_000).toISOString(),
        status: 'error',
      });
      const state = readProxyCooldownState(file, NOW);
      expect(state.active).toBe(true);
      expect(state.recoverAtMs).toBe(NOW + 300_000);
    }
  });

  it('treats an authoritative empty cooldowns array as inactive, ignoring stale scalars', () => {
    const file = makeFile({
      cooldowns: [],
      quota_blocked: true,
      quota_exceeded: true,
      unavailable: true,
      next_retry_after: new Date(NOW + 300_000).toISOString(),
      status: 'error',
    });
    expect(readProxyCooldownState(file, NOW)).toEqual({
      active: false,
      entries: [],
      recoverAtMs: null,
    });
  });

  it('treats explicit remaining_seconds <= 0 as expired even with a future retry_at', () => {
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(NOW + 300_000).toISOString(),
          remaining_seconds: 0,
        },
      ],
    });
    expect(readProxyCooldownState(file, NOW)).toEqual({
      active: false,
      entries: [],
      recoverAtMs: null,
    });
  });
});

describe('isCredentialExplicitlyDisabled', () => {
  it('flags disabled boolean and disabled statuses', () => {
    expect(isCredentialExplicitlyDisabled(makeFile({ disabled: true }))).toBe(true);
    expect(isCredentialExplicitlyDisabled(makeFile({ status: 'disabled' }))).toBe(true);
    expect(isCredentialExplicitlyDisabled(makeFile({ status: 'manually_disabled' }))).toBe(true);
    expect(isCredentialExplicitlyDisabled(makeFile({ statusMessage: 'manually_disabled' }))).toBe(
      true
    );
    expect(isCredentialExplicitlyDisabled(makeFile())).toBe(false);
  });
});

describe('getProxyCooldownClearAvailability', () => {
  const activeFile = makeFile({
    cooldowns: [
      {
        scope: 'credential',
        reason: 'quota',
        retry_at: new Date(NOW + 120_000).toISOString(),
        remaining_seconds: 120,
      },
    ],
  });

  it('is visible for an active cooldown on a routable credential', () => {
    expect(getProxyCooldownClearAvailability(activeFile, { nowMs: NOW })).toEqual({
      visible: true,
    });
  });

  it('is never offered for explicitly disabled credentials', () => {
    expect(
      getProxyCooldownClearAvailability({ ...activeFile, disabled: true }, { nowMs: NOW })
    ).toEqual({ visible: false, blockedReason: 'disabled' });
  });

  it('is not offered for runtime-only or missing auth_index credentials', () => {
    expect(
      getProxyCooldownClearAvailability(activeFile, { nowMs: NOW, runtimeOnly: true })
    ).toEqual({ visible: false, blockedReason: 'runtime_only' });
    expect(
      getProxyCooldownClearAvailability({ ...activeFile, auth_index: '' }, { nowMs: NOW })
    ).toEqual({ visible: false, blockedReason: 'missing_auth_index' });
  });

  it('is not offered when an auth/policy failure explains the state', () => {
    expect(
      getProxyCooldownClearAvailability(
        { ...activeFile, statusCode: 401, statusMessage: 'unauthorized' },
        { nowMs: NOW }
      )
    ).toEqual({ visible: false, blockedReason: 'auth_or_policy_failure' });
    expect(
      getProxyCooldownClearAvailability({ ...activeFile, requires_sign_in: true }, { nowMs: NOW })
    ).toEqual({ visible: false, blockedReason: 'auth_or_policy_failure' });
    expect(
      getProxyCooldownClearAvailability(
        { ...activeFile, recovery_stage: 'sign_in_required' },
        { nowMs: NOW }
      )
    ).toEqual({ visible: false, blockedReason: 'auth_or_policy_failure' });
    expect(
      getProxyCooldownClearAvailability(
        {
          ...activeFile,
          refresh_error: { code: 'invalid_grant', message: 're-auth', http_status: 401 },
        },
        { nowMs: NOW }
      )
    ).toEqual({ visible: false, blockedReason: 'auth_or_policy_failure' });
    expect(
      getProxyCooldownClearAvailability(
        { ...activeFile, refresh_error: { code: 'refresh_failed', message: 'token refresh 500' } },
        { nowMs: NOW }
      )
    ).toEqual({ visible: false, blockedReason: 'auth_or_policy_failure' });
  });

  it('is not offered when the row is disabled (including inspection-disabled state)', () => {
    expect(
      getProxyCooldownClearAvailability(activeFile, { nowMs: NOW, disabled: true })
    ).toEqual({ visible: false, blockedReason: 'disabled' });
  });

  it('is not offered when no proxy cooldown is active', () => {
    expect(
      getProxyCooldownClearAvailability(makeFile({ cooldowns: [] }), { nowMs: NOW })
    ).toEqual({ visible: false, blockedReason: 'not_active' });
  });

  it.each([
    ['unauthorized', { reason: 'unauthorized', http_status: 401 }],
    ['invalid_grant', { reason: 'invalid_grant' }],
    ['payment_required', { reason: 'payment_required', http_status: 402 }],
    ['forbidden', { reason: 'forbidden', http_status: 403 }],
    ['nested 401', { reason: 'quota', http_status: 401 }],
    ['nested 402', { reason: 'quota', http_status: 402 }],
    ['nested 403', { reason: 'quota', http_status: 403 }],
  ])('blocks structured-only auth/policy cooldown entry: %s', (_name, entry) => {
    const file = makeFile({
      status: 'active',
      statusMessage: '',
      cooldowns: [
        {
          scope: 'credential',
          retry_at: new Date(NOW + 120_000).toISOString(),
          remaining_seconds: 120,
          ...entry,
        },
      ],
    });
    expect(readProxyCooldownState(file, NOW).active).toBe(false);
    expect(getProxyCooldownClearAvailability(file, { nowMs: NOW })).toEqual({
      visible: false,
      blockedReason: 'auth_or_policy_failure',
    });
  });

  it('blocks clear when mixed quota and auth cooldown entries coexist', () => {
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(NOW + 120_000).toISOString(),
          remaining_seconds: 120,
        },
        {
          scope: 'model',
          model_key: 'claude-sonnet',
          reason: 'unauthorized',
          http_status: 401,
          retry_at: new Date(NOW + 60_000).toISOString(),
          remaining_seconds: 60,
        },
      ],
    });
    expect(getProxyCooldownClearAvailability(file, { nowMs: NOW })).toEqual({
      visible: false,
      blockedReason: 'auth_or_policy_failure',
    });
  });

  it('blocks when live credential payload itself carries runtime_only: true', () => {
    const file = makeFile({
      runtime_only: true,
      cooldowns: [
        {
          scope: 'credential',
          reason: 'quota',
          retry_at: new Date(NOW + 120_000).toISOString(),
          remaining_seconds: 120,
        },
      ],
    });
    expect(getProxyCooldownClearAvailability(file, { nowMs: NOW })).toEqual({
      visible: false,
      blockedReason: 'runtime_only',
    });
  });

  it('allows Codex reader to extract payment_required/402 recovery timestamps while generic reader blocks them', () => {
    const retryAtMs = NOW + 180_000;
    const file = makeFile({
      cooldowns: [
        {
          scope: 'credential',
          reason: 'payment_required',
          http_status: 402,
          retry_at: new Date(retryAtMs).toISOString(),
          remaining_seconds: 180,
        },
      ],
    });
    expect(readProxyCooldownState(file, NOW).active).toBe(false);
    expect(readProxyCooldownState(file, NOW, { blockPaymentRequired: false })).toMatchObject({
      active: true,
      recoverAtMs: retryAtMs,
    });
  });
});
