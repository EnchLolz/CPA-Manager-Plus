import type { AuthFileItem } from '@/types';
import type { ClaudeResetGrant, ClaudeResetStatus } from '@/types/quota';
import { resolveCredentialIdentity } from '@/utils/authFileCredentialIdentity';
import { isRecord } from '@/utils/helpers';

const GRANT_ID = /^[a-z0-9_-]{1,40}$/;
const WINDOW_IDS = ['five_hour', 'seven_day', 'seven_day_overage_included'];
const isCount = (value: unknown): value is number =>
  typeof value === 'number' && Number.isSafeInteger(value) && value >= 0;
const dateValue = (value: unknown): string | null | undefined =>
  value == null
    ? null
    : typeof value === 'string' && Number.isFinite(Date.parse(value))
      ? value
      : undefined;
const boolValue = (value: unknown, fallback: boolean): boolean | undefined =>
  value == null ? fallback : typeof value === 'boolean' ? value : undefined;

const parseGrant = (raw: unknown): ClaudeResetGrant | null => {
  if (!isRecord(raw) || typeof raw.id !== 'string' || !GRANT_ID.test(raw.id)) return null;
  if (!isCount(raw.resets_total) || !isCount(raw.resets_left) || raw.resets_left > raw.resets_total)
    return null;
  const startsAt = dateValue(raw.starts_at);
  const endsAt = dateValue(raw.ends_at);
  const paused = boolValue(raw.paused, false);
  const usableNow = boolValue(raw.usable_now, false);
  const useRequiresLimit = boolValue(raw.use_requires_limit, true);
  const givesBackWeekly = boolValue(raw.gives_back_weekly, false);
  if ([startsAt, endsAt, paused, usableNow, useRequiresLimit, givesBackWeekly].includes(undefined))
    return null;
  if (raw.clears != null && !Array.isArray(raw.clears)) return null;
  const percentages = isRecord(raw.percent_used) ? Object.entries(raw.percent_used) : [];
  const validPercentages = percentages.every(
    ([, value]) => typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 100
  );
  return {
    id: raw.id,
    label:
      typeof raw.label === 'string'
        ? raw.label
            .replace(/\p{Cc}/gu, ' ')
            .replace(/\s+/g, ' ')
            .trim()
            .slice(0, 120)
        : '',
    resetsTotal: raw.resets_total,
    resetsLeft: raw.resets_left,
    startsAt: startsAt!,
    endsAt: endsAt!,
    paused: paused!,
    usableNow: usableNow!,
    useRequiresLimit: useRequiresLimit!,
    givesBackWeekly: givesBackWeekly!,
    clears: WINDOW_IDS.filter((window) => Array.isArray(raw.clears) && raw.clears.includes(window)),
    percentUsed: validPercentages
      ? (Object.fromEntries(percentages) as Record<string, number>)
      : {},
    resetType:
      raw.type === 'weekly' || raw.type === 'session' || raw.type === 'full' ? raw.type : null,
  };
};

export const parseClaudeResetStatus = (raw: unknown): ClaudeResetStatus | null => {
  if (!isRecord(raw) || typeof raw.eligible !== 'boolean') return null;
  const values = raw.grants ?? [];
  if (!Array.isArray(values)) return null;
  const grants: ClaudeResetGrant[] = [];
  for (const value of values) {
    const grant = parseGrant(value);
    if (!grant || grants.some((existing) => existing.id === grant.id)) return null;
    grants.push(grant);
  }
  const atLimit = boolValue(raw.at_limit, false);
  const cooldownUntil = dateValue(raw.cooldown_until);
  if (atLimit === undefined || cooldownUntil === undefined) return null;
  return {
    eligible: raw.eligible,
    atLimit,
    grants,
    cooldownUntil,
    nextGrantId:
      typeof raw.next_grant_id === 'string' &&
      grants.some((grant) => grant.id === raw.next_grant_id)
        ? raw.next_grant_id
        : null,
  };
};

const isActiveGrant = (grant: ClaudeResetGrant, now: number): boolean =>
  (!grant.startsAt || Date.parse(grant.startsAt) <= now) &&
  (!grant.endsAt || Date.parse(grant.endsAt) > now);

/** Resets that can be redeemed: an ineligible account or a paused grant has none available. */
export const getClaudeResetsRemaining = (
  status: ClaudeResetStatus | null | undefined,
  now = Date.now()
): number | null => {
  if (!status) return null;
  if (!status.eligible) return 0;
  return status.grants.reduce(
    (sum, grant) => sum + (isActiveGrant(grant, now) && !grant.paused ? grant.resetsLeft : 0),
    0
  );
};

export interface ClaudeResetGrantListItem {
  id: string;
  label: string;
  resetsLeft: number;
  resetsTotal: number;
  /** null when the grant has no expiry date. */
  endsAtMs: number | null;
  paused: boolean;
}

/** Started grants with resets left, soonest expiry first and open-ended grants last. */
export const listClaudeResetGrants = (
  status: ClaudeResetStatus | null | undefined,
  now = Date.now()
): ClaudeResetGrantListItem[] =>
  (status?.grants ?? [])
    .filter((grant) => grant.resetsLeft > 0 && isActiveGrant(grant, now))
    .map((grant) => ({
      id: grant.id,
      label: grant.label || grant.id,
      resetsLeft: grant.resetsLeft,
      resetsTotal: grant.resetsTotal,
      endsAtMs: grant.endsAt ? Date.parse(grant.endsAt) : null,
      paused: grant.paused,
    }))
    .sort((left, right) => {
      if (left.endsAtMs === right.endsAtMs) return 0;
      if (left.endsAtMs === null) return 1;
      if (right.endsAtMs === null) return -1;
      return left.endsAtMs - right.endsAtMs;
    });

export const CLAUDE_RESET_FINGERPRINT_PATTERN = /^[0-9a-f]{14}$/;

// 53-bit string hash (cyrb53). It only detects identity drift between two reads of
// the same credential; it is not a security boundary.
const hashIdentity = (value: string): string => {
  let h1 = 0xdeadbeef;
  let h2 = 0x41c6ce57;
  for (let index = 0; index < value.length; index += 1) {
    const code = value.charCodeAt(index);
    h1 = Math.imul(h1 ^ code, 2654435761);
    h2 = Math.imul(h2 ^ code, 1597334677);
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(16).padStart(14, '0');
};

/**
 * Opaque snapshot of the account behind an auth file. A file re-uploaded under the
 * same name and auth index for another account yields a different value, so a stored
 * reset record cannot be replayed against it. Presentation fields such as the label
 * are excluded, and the raw account email is never stored.
 */
export const buildClaudeResetCredentialFingerprint = (file: AuthFileItem): string => {
  const identity = resolveCredentialIdentity(file);
  return hashIdentity(
    JSON.stringify([
      identity.provider,
      identity.physicalName,
      identity.authIndex,
      identity.accountId,
      identity.accountSnapshot,
    ])
  );
};

export const getClaudeResetBlockReason = (
  status: ClaudeResetStatus,
  grantId: string,
  now = Date.now()
): string | null => {
  if (!status.eligible) return 'ineligible';
  const grant = status.grants.find((item) => item.id === grantId);
  if (!grant) return 'unknown_grant';
  if (!isActiveGrant(grant, now)) return 'expired';
  if (grant.paused) return 'paused';
  if (!grant.usableNow) return 'not_usable';
  if (grant.resetsLeft <= 0) return 'exhausted';
  if (status.cooldownUntil && Date.parse(status.cooldownUntil) > now) return 'cooldown';
  if (grant.useRequiresLimit && !status.atLimit) return 'not_limited';
  const usage = Object.values(grant.percentUsed);
  if (grant.givesBackWeekly && usage.length > 0 && usage.every((value) => value === 0))
    return 'no_usage';
  return null;
};
