import { describe, expect, it } from 'vitest';
import type { AuthFileItem } from '@/types';
import {
  buildClaudeResetCredentialFingerprint,
  getClaudeResetBlockReason,
  getClaudeResetsRemaining,
  listClaudeResetGrants,
  parseClaudeResetStatus,
} from './claudeReset';

const now = Date.parse('2026-12-04T12:00:00Z');
const grant = {
  id: 'winter_weekly',
  label: 'Weekly reset',
  resets_total: 3,
  resets_left: 2,
  starts_at: '2026-12-01T00:00:00Z',
  ends_at: '2026-12-31T00:00:00Z',
  type: 'weekly',
  clears: ['seven_day'],
  usable_now: true,
  use_requires_limit: true,
  percent_used: { seven_day: 100 },
};
const payload = (overrides: Record<string, unknown> = {}) => ({
  eligible: true,
  at_limit: true,
  grants: [grant],
  next_grant_id: grant.id,
  ...overrides,
});

const status = (overrides: Record<string, unknown> = {}) => {
  const result = parseClaudeResetStatus(payload(overrides));
  expect(result).not.toBeNull();
  return result!;
};

describe('Claude reset entitlement parsing', () => {
  it('preserves counts, grant selection, reset type and expiry from CPA response fields', () => {
    expect(status()).toMatchObject({
      eligible: true,
      atLimit: true,
      nextGrantId: 'winter_weekly',
      grants: [
        {
          id: 'winter_weekly',
          resetsLeft: 2,
          resetsTotal: 3,
          resetType: 'weekly',
          endsAt: '2026-12-31T00:00:00Z',
          clears: ['seven_day'],
        },
      ],
    });
    expect(getClaudeResetsRemaining(status(), now)).toBe(2);
  });

  it('distinguishes absent/malformed evidence from a known zero count', () => {
    expect(parseClaudeResetStatus(undefined)).toBeNull();
    expect(parseClaudeResetStatus({})).toBeNull();
    expect(getClaudeResetsRemaining(null, now)).toBeNull();
    expect(getClaudeResetsRemaining(status({ grants: [] }), now)).toBe(0);
  });

  it.each([
    { resets_left: -1 },
    { resets_left: 4 },
    { resets_left: 0.5 },
    { resets_left: '2' },
    { resets_total: Number.MAX_SAFE_INTEGER + 1 },
    { id: '../other-account' },
    { usable_now: 'true' },
    { paused: 1 },
    { ends_at: 'not-a-date' },
    { clears: 'seven_day' },
  ])('rejects unsafe or ambiguous grant metadata: %j', (override) => {
    expect(parseClaudeResetStatus(payload({ grants: [{ ...grant, ...override }] }))).toBeNull();
  });

  it('rejects duplicate grant identifiers instead of choosing one arbitrarily', () => {
    expect(parseClaudeResetStatus(payload({ grants: [grant, grant] }))).toBeNull();
  });

  it('normalizes untrusted labels as text and ignores an unknown next grant', () => {
    const parsed = status({
      grants: [{ ...grant, label: ' Weekly\nreset\u0000 ' }],
      next_grant_id: 'other',
    });
    expect(parsed.grants[0].label).toBe('Weekly reset');
    expect(parsed.nextGrantId).toBeNull();
  });

  it('does not count expired or not-yet-started grants', () => {
    expect(
      getClaudeResetsRemaining(
        status({
          grants: [
            { ...grant, id: 'expired', ends_at: '2026-12-03T00:00:00Z' },
            { ...grant, id: 'future', starts_at: '2026-12-05T00:00:00Z' },
          ],
        }),
        now
      )
    ).toBe(0);
  });
});

describe('Claude reset action eligibility', () => {
  it('allows only an explicitly usable live entitlement', () => {
    expect(getClaudeResetBlockReason(status(), grant.id, now)).toBeNull();
  });

  it.each([
    [{ eligible: false }, 'ineligible'],
    [{ at_limit: false }, 'not_limited'],
    [{ grants: [{ ...grant, paused: true }] }, 'paused'],
    [{ grants: [{ ...grant, usable_now: false }] }, 'not_usable'],
    [{ grants: [{ ...grant, resets_left: 0 }] }, 'exhausted'],
    [{ grants: [{ ...grant, ends_at: '2026-12-03T00:00:00Z' }] }, 'expired'],
    [{ cooldown_until: '2026-12-04T13:00:00Z' }, 'cooldown'],
    [{ grants: [{ ...grant, gives_back_weekly: true, percent_used: { fable: 0 } }] }, 'no_usage'],
  ] as const)('blocks an unavailable grant: %s', (override, reason) => {
    expect(getClaudeResetBlockReason(status(override), grant.id, now)).toBe(reason);
  });

  it('blocks a grant missing from the latest entitlement read', () => {
    expect(getClaudeResetBlockReason(status(), 'other', now)).toBe('unknown_grant');
  });
});

describe('Claude reset available count', () => {
  it('excludes paused grants from the available count', () => {
    const paused = { ...grant, id: 'paused_grant', resets_total: 4, resets_left: 4, paused: true };
    expect(getClaudeResetsRemaining(status({ grants: [grant, paused] }), now)).toBe(2);
  });

  it('reports no available resets for an ineligible account instead of the raw grant total', () => {
    expect(getClaudeResetsRemaining(status({ eligible: false }), now)).toBe(0);
  });

  it('keeps unknown evidence unknown', () => {
    expect(getClaudeResetsRemaining(null, now)).toBeNull();
  });
});

describe('Claude reset grant listing', () => {
  it('lists started grants with resets left, soonest expiry first and open-ended grants last', () => {
    const openEnded = { ...grant, id: 'open_ended', ends_at: null };
    const later = { ...grant, id: 'later', ends_at: '2027-01-15T00:00:00Z' };
    const exhausted = { ...grant, id: 'exhausted', resets_left: 0 };
    const future = { ...grant, id: 'future', starts_at: '2027-01-01T00:00:00Z' };
    const ended = { ...grant, id: 'ended', ends_at: '2026-12-01T00:00:00Z' };
    const paused = { ...grant, id: 'paused_grant', paused: true };
    const listed = listClaudeResetGrants(
      status({ grants: [openEnded, later, exhausted, future, ended, grant, paused] }),
      now
    );
    expect(listed.map((item) => item.id)).toEqual([
      'winter_weekly',
      'paused_grant',
      'later',
      'open_ended',
    ]);
    expect(listed.find((item) => item.id === 'open_ended')?.endsAtMs).toBeNull();
    expect(listed.find((item) => item.id === 'paused_grant')?.paused).toBe(true);
  });

  it('returns no grants for unknown evidence', () => {
    expect(listClaudeResetGrants(null, now)).toEqual([]);
  });
});

describe('Claude reset credential fingerprint', () => {
  const file = {
    name: 'claude-a.json',
    type: 'claude',
    auth_index: 'auth-1',
    email: 'first@example.com',
    label: 'Primary',
  } as AuthFileItem;

  it('is a stable opaque value that does not store the account email', () => {
    const fingerprint = buildClaudeResetCredentialFingerprint(file);
    expect(fingerprint).toMatch(/^[0-9a-f]{14}$/);
    expect(buildClaudeResetCredentialFingerprint({ ...file })).toBe(fingerprint);
    expect(fingerprint).not.toContain('example');
  });

  it('changes when the same file name and auth index now hold another account', () => {
    expect(
      buildClaudeResetCredentialFingerprint({ ...file, email: 'second@example.com' })
    ).not.toBe(buildClaudeResetCredentialFingerprint(file));
  });

  it('ignores presentation-only fields such as the label', () => {
    expect(buildClaudeResetCredentialFingerprint({ ...file, label: 'Renamed' })).toBe(
      buildClaudeResetCredentialFingerprint(file)
    );
  });
});
