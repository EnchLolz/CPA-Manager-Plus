/**
 * Overview model (personal fork).
 *
 * Pure functions that turn account rows plus merged quota window definitions
 * into the compact per-provider / per-credential view. No React, no i18n, so it
 * stays trivially testable and independent from upstream page code.
 */
import type { AccountRow } from '@/features/accounts/model/accountRows';
import type { AccountQuotaWindowDefinition } from '@/features/accounts/model/accountQuotaWindowDefinitions';
import { getAccountQuotaSemanticGroup } from '@/features/accounts/model/accountQuotaDisplayWindows';
import type { LiveAccount, LiveUsage } from '@/features/usage/services/usageMetricsApi';
import type { FableQuota, RoutingAccount, RoutingStatusByProvider } from '../services/routingApi';

/**
 * `fast`: at this rate the limit runs out before it resets. `low`: under 10%
 * left. `out`: nothing left.
 */
export type OverviewTone = 'ok' | 'fast' | 'low' | 'out' | 'none';

export interface OverviewWindow {
  notice?: string;
  observedAtMs?: number;
  id: string;
  label: string;
  remainingPercent: number | null;
  resetAtMs: number | null;
  durationSeconds: number | null;
  modelScoped: boolean;
  billing: boolean;
  stale: boolean;
}

export interface OverviewCredential {
  key: string;
  fileName: string;
  accountLabel: string;
  provider: string;
  planType: string | null;
  disabled: boolean;
  priority: number | null;
  windows: OverviewWindow[];
  headline: OverviewWindow | null;
  nextResetAtMs: number | null;
  raw: AccountRow;
  refreshAtMs?: number;
}

export interface OverviewSegment {
  key: string;
  window: OverviewWindow | null;
}

export interface OverviewProvider {
  provider: string;
  credentials: OverviewCredential[];
  headlineLabel: string;
  remainingPercent: number | null;
  capacityPercent: number;
  nextResetAtMs: number | null;
  segments: OverviewSegment[];
  /** Window ids shared by every row's columns, or null when rows lay out their own. */
  windowColumns: string[] | null;
}

export const PROVIDER_ORDER = [
  'claude',
  'codex',
  'antigravity',
  'xai',
  'kimi',
  'gemini',
  'devin',
  'meta',
];

export const MAX_WINDOWS_PER_CREDENTIAL = 3;
const NO_READING = 'Not read yet';

const SNAPSHOT_WINDOW_LABELS: Record<string, string> = {
  'five-hour': '5-hour limit',
  'seven-day': '7-day limit',
  'seven-day-opus': '7-day Opus',
  'seven-day-sonnet': '7-day Sonnet',
  'seven-day-oauth-apps': '7-day OAuth apps',
};

/** Label for a window that only exists in the persisted snapshot store. */
export const labelForSnapshotWindowId = (providerWindowId: string): string =>
  SNAPSHOT_WINDOW_LABELS[providerWindowId] ??
  providerWindowId.replace(/[-_]+/g, ' ').replace(/^\w/, (c) => c.toUpperCase());

const CLAUDE_MODEL_WINDOW = /^seven-day-(opus|sonnet)$/;

const isModelWindow = (definition: AccountQuotaWindowDefinition): boolean =>
  getAccountQuotaSemanticGroup(definition.display) === 'model' ||
  CLAUDE_MODEL_WINDOW.test(definition.providerWindowId);

const isDisplayable = (definition: AccountQuotaWindowDefinition): boolean => {
  const group = getAccountQuotaSemanticGroup(definition.display);
  if (group === 'standard' || group === 'model') return true;
  // xAI exposes a billing-period window; show it when it carries a percentage.
  return definition.kind === 'billing' && resolveRemaining(definition) !== null;
};

const resolveRemaining = (definition: AccountQuotaWindowDefinition): number | null => {
  if (
    typeof definition.remainingPercent === 'number' &&
    Number.isFinite(definition.remainingPercent)
  ) {
    return clamp(definition.remainingPercent);
  }
  if (typeof definition.usedPercent === 'number' && Number.isFinite(definition.usedPercent)) {
    return clamp(100 - definition.usedPercent);
  }
  return null;
};

const clamp = (value: number) => Math.max(0, Math.min(100, value));

const resolveResetAt = (definition: AccountQuotaWindowDefinition, nowMs: number): number | null => {
  const candidate = definition.cycleEndMs ?? definition.display.resetAtMs ?? null;
  return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > nowMs
    ? candidate
    : null;
};

const windowLabel = (definition: AccountQuotaWindowDefinition): string => {
  const base = definition.label || labelForSnapshotWindowId(definition.providerWindowId);
  const group = definition.display.groupLabel?.trim();
  return group && !base.includes(group) ? `${base} · ${group}` : base;
};

const toOverviewWindow = (
  definition: AccountQuotaWindowDefinition,
  nowMs: number
): OverviewWindow => ({
  id: definition.providerWindowId,
  label: windowLabel(definition),
  remainingPercent: resolveRemaining(definition),
  resetAtMs: resolveResetAt(definition, nowMs),
  durationSeconds: definition.durationSeconds ?? definition.display.limitWindowSeconds ?? null,
  modelScoped: isModelWindow(definition),
  billing: definition.kind === 'billing',
  stale: definition.stale,
});

const byDuration = (a: OverviewWindow, b: OverviewWindow) =>
  (a.durationSeconds ?? Number.MAX_SAFE_INTEGER) - (b.durationSeconds ?? Number.MAX_SAFE_INTEGER);
const byDurationDesc = (a: OverviewWindow, b: OverviewWindow) =>
  (b.durationSeconds ?? -1) - (a.durationSeconds ?? -1);

/**
 * Longest window wins; an account-wide window beats a model-scoped one of equal
 * length, since it caps every model and is the window routing ranks by.
 */
const byHeadlinePreference = (a: OverviewWindow, b: OverviewWindow) => {
  const duration = byDurationDesc(a, b);
  if (duration !== 0) return duration;
  return Number(a.modelScoped) - Number(b.modelScoped);
};

/**
 * Display order: the headline window first (the longest limit, which is what
 * actually gates sustained use), then the other account-wide windows shortest
 * to longest, then model-scoped windows, then billing windows.
 */
const orderWindows = (windows: OverviewWindow[]): OverviewWindow[] => {
  const headline = selectHeadlineWindow(windows);
  if (!headline) return [];
  const rest = windows.filter((w) => w !== headline);
  const limits = rest.filter((w) => !w.billing);
  const standard = limits.filter((w) => !w.modelScoped).sort(byDuration);
  const model = limits.filter((w) => w.modelScoped).sort(byDurationDesc);
  return [headline, ...standard, ...model, ...rest.filter((w) => w.billing)];
};

/**
 * Pick the windows worth showing on one row, in display order. Duplicated ids
 * collapse to the freshest entry.
 */
export const selectDisplayWindows = (
  definitions: AccountQuotaWindowDefinition[],
  nowMs = Date.now()
): OverviewWindow[] => {
  const byId = new Map<string, OverviewWindow>();
  for (const definition of definitions) {
    if (!isDisplayable(definition)) continue;
    const window = toOverviewWindow(definition, nowMs);
    const existing = byId.get(window.id);
    if (
      !existing ||
      (existing.stale && !window.stale) ||
      (existing.remainingPercent === null && window.remainingPercent !== null)
    ) {
      byId.set(window.id, window);
    }
  }
  return orderWindows(Array.from(byId.values())).slice(0, MAX_WINDOWS_PER_CREDENTIAL);
};

/**
 * Columns shared by one provider's rows, so a window an account lacks leaves
 * its column empty instead of shifting the rest. Anthropic no longer reports a
 * five-hour limit for Max plans while Team plans keep one, so without this a
 * Max row's model window would sit under Team rows' five-hour window. Null
 * when the windows need more columns than a row has, or when sharing columns
 * would reorder some row's own windows; rows then lay out their own.
 */
export const buildWindowColumns = (credentials: OverviewCredential[]): string[] | null => {
  const representatives = new Map<string, OverviewWindow>();
  for (const credential of credentials) {
    for (const window of credential.windows) {
      if (!representatives.has(window.id)) representatives.set(window.id, window);
    }
  }
  const columns = orderWindows(Array.from(representatives.values())).map((w) => w.id);
  if (columns.length === 0 || columns.length > MAX_WINDOWS_PER_CREDENTIAL) return null;
  const keepsRowOrder = credentials.every((credential) =>
    credential.windows.every(
      (window, i) =>
        i === 0 || columns.indexOf(credential.windows[i - 1].id) < columns.indexOf(window.id)
    )
  );
  return keepsRowOrder ? columns : null;
};

/** A window with neither a reading nor a reason why has nothing to say. */
export const hasReading = (window: OverviewWindow): boolean =>
  window.remainingPercent !== null || Boolean(window.notice);

/** The window that best represents "how much of this subscription is left". */
export const selectHeadlineWindow = (windows: OverviewWindow[]): OverviewWindow | null =>
  windows.length ? [...windows].sort(byHeadlinePreference)[0] : null;

/** `plan_max` / `PLAN_PRO` / `max` -> `Max`. */
export const formatPlanType = (planType: string | null): string | null => {
  if (!planType) return null;
  const cleaned = planType
    .trim()
    .replace(/^plan[_\s-]*/i, '')
    .replace(/[_-]+/g, ' ');
  if (!cleaned) return null;
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1).toLowerCase();
};

/**
 * The plan of a Claude login as CPA reports it, `claude_max` as `plan_max`. Known in
 * every browser, unlike the plan from a quota refresh.
 */
export const claudePlanOf = (file: object): string | null => {
  const type = (file as { organization_type?: unknown }).organization_type;
  return typeof type === 'string' && /^claude_\w+$/.test(type)
    ? type.replace('claude_', 'plan_')
    : null;
};

/** Pro is the one paid Claude plan without a Fable allowance. */
const planHasFable = (planType: string | null): boolean =>
  /max|team|enterprise/i.test(planType ?? '');

// Claude's inactive scoped entry can continue reporting zero used while the
// request itself is rejected, so only what requests reported is shown as a number.
const applyFableEvidence = (
  windows: OverviewWindow[],
  quota: FableQuota | undefined,
  planType: string | null,
  nowMs: number
) => {
  const other = windows.filter(
    (w) => w.id !== 'weekly-scoped-fable' && !(w.modelScoped && /^Fable(?:\s|$)/i.test(w.label))
  );
  if (quota?.not_included || (!quota && !planHasFable(planType))) return other;
  const block = (quota?.blocked_until_ms ?? 0) > nowMs ? quota?.block : undefined;
  const resetAtMs = quota?.reset_ms && quota.reset_ms > nowMs ? quota.reset_ms : null;
  // The allowance starts over when its week ends; the manager confirms it on its next check.
  const startedOver = quota?.reset_ms !== undefined && resetAtMs === null;
  const remainingPercent =
    block === 'unknown' || block === 'credits'
      ? null
      : startedOver
        ? 100
        : (quota?.remaining ?? null);
  const notice =
    block === 'credits'
      ? 'Credits required'
      : block === 'session'
        ? '5-hour limit reached'
        : block === 'unknown'
          ? 'Rate limited'
          : remainingPercent === null
            ? NO_READING
            : undefined;
  const fable: OverviewWindow = {
    id: 'weekly-scoped-fable',
    label: 'Fable',
    modelScoped: true,
    billing: false,
    stale: false,
    remainingPercent,
    resetAtMs,
    durationSeconds: 604800,
    notice,
    observedAtMs: quota?.observed_at_ms,
  };
  // Keep the weekly Fable percentage even during an account-wide session block.
  if (block === 'session' && quota?.blocked_until_ms) {
    const session: OverviewWindow = {
      id: 'five-hour',
      label: '5-hour limit',
      remainingPercent: 0,
      resetAtMs: quota.blocked_until_ms,
      modelScoped: false,
      billing: false,
      stale: false,
      durationSeconds: 18000,
    };
    const index = other.findIndex((w) => w.id === session.id);
    if (index >= 0) other[index] = session;
    else other.push(session);
  }
  return orderWindows([...other.slice(0, MAX_WINDOWS_PER_CREDENTIAL - 1), fable]);
};

export const buildOverviewCredential = (
  row: AccountRow,
  definitions: AccountQuotaWindowDefinition[],
  nowMs = Date.now(),
  fable?: FableQuota
): OverviewCredential => {
  const selected = selectDisplayWindows(definitions, nowMs);
  const windows =
    row.provider === 'claude' ? applyFableEvidence(selected, fable, row.planType, nowMs) : selected;
  const headline = selectHeadlineWindow(windows);
  const resets = windows.map((w) => w.resetAtMs).filter((v): v is number => v !== null);
  return {
    key: row.selectionKey,
    fileName: row.fileName,
    accountLabel: row.accountLabel,
    provider: row.provider,
    planType: row.planType,
    disabled: row.disabled,
    priority: row.priority,
    windows,
    headline,
    nextResetAtMs: resets.length ? Math.min(...resets) : null,
    raw: row,
  };
};

/**
 * Routing-aligned ordering: enabled credentials with remaining quota first,
 * earliest headline reset first (the reset-priority worker uses the same
 * rule), then exhausted ones, then credentials without data, then disabled.
 */
export const sortCredentials = (credentials: OverviewCredential[]): OverviewCredential[] => {
  const rank = (c: OverviewCredential): number => {
    if (c.disabled) return 3;
    if (!c.headline || c.headline.remainingPercent === null) return 2;
    if (c.headline.remainingPercent <= 0) return 1;
    return 0;
  };
  return [...credentials].sort((a, b) => {
    const r = rank(a) - rank(b);
    if (r !== 0) return r;
    const ar = a.headline?.resetAtMs ?? Number.MAX_SAFE_INTEGER;
    const br = b.headline?.resetAtMs ?? Number.MAX_SAFE_INTEGER;
    if (ar !== br) return ar - br;
    return a.fileName.localeCompare(b.fileName);
  });
};

/** Where one credential sits in its provider's live routing order. */
export interface RoutingSlot {
  rank: number;
  account: RoutingAccount;
  strategy: string;
  pinUntilMs: number | null;
}

export interface QuotaIssue {
  label: string;
  title: string;
  /** Only signing in again fixes it. */
  signIn: boolean;
  /** Signing in again may fix it, but waiting or refreshing may as well. */
  mayNeedSignIn?: boolean;
}

/**
 * Why the routing worker cannot read an account's quota, when that matters: a
 * rejected login needs a new sign-in, and an unknown quota changes the rank.
 * A rate-limited read while the last observation is still current does not.
 */
export const describeQuotaIssue = (
  account: RoutingAccount | null,
  refresh: { error: string | null; status: number | null } = { error: null, status: null }
): QuotaIssue | null => {
  if (account?.quota_error_status === 401 || refresh.status === 401) {
    const detail = refresh.status === 401 ? refresh.error : account?.quota_error;
    return {
      label: 'Sign-in expired',
      title: `The provider rejected this login. Sign in again to use it.${detail ? ` Last check: ${detail}.` : ''}`,
      signIn: true,
    };
  }
  if (refresh.error) {
    return {
      label: refresh.status === 429 ? 'Refresh rate limited' : 'Refresh failed',
      title: `${refresh.error}. The limits shown are the last known ones.`,
      signIn: false,
      mayNeedSignIn: refresh.status !== 429,
    };
  }
  if (account?.quota_unknown) {
    return {
      label: 'Limit unknown',
      title: `No current weekly limit, so this account is used after the ones with quota left.${account.quota_error ? ` Last check: ${account.quota_error}.` : ''}`,
      signIn: false,
    };
  }
  return null;
};

/** Routing slots per provider, keyed by credential file name. Off workers have none. */
export const buildRoutingSlots = (
  routing: RoutingStatusByProvider
): Map<string, Map<string, RoutingSlot>> => {
  const byProvider = new Map<string, Map<string, RoutingSlot>>();
  for (const [provider, status] of Object.entries(routing)) {
    if (!status.enabled) continue;
    const pinUntilMs = status.pin?.until_ms ?? null;
    byProvider.set(
      provider,
      new Map(
        status.order.map((account, index) => [
          account.name,
          { rank: index + 1, account, strategy: status.strategy, pinUntilMs },
        ])
      )
    );
  }
  return byProvider;
};

/**
 * Lists credentials in the order CPA routes them, so a pinned account moves to
 * the top. Credentials outside the routing order keep their place after it.
 */
export const orderByRoutingRank = (
  credentials: OverviewCredential[],
  slots: Map<string, RoutingSlot> | undefined
): OverviewCredential[] => {
  if (!slots || slots.size === 0) return credentials;
  const rank = (c: OverviewCredential) => slots.get(c.fileName)?.rank ?? Number.MAX_SAFE_INTEGER;
  return [...credentials].sort((a, b) => rank(a) - rank(b));
};

const describeDuration = (seconds: number): string => {
  if (seconds === 18_000) return '5-hour limit';
  if (seconds === 86_400) return 'Daily limit';
  if (seconds === 604_800) return '7-day limit';
  if (seconds >= 28 * 86_400 && seconds <= 31 * 86_400) return 'Monthly limit';
  return 'Longest limit';
};

/**
 * Card label for a provider: the shared window label when every credential
 * agrees, otherwise a neutral description of the window length so one
 * account's model-specific name is not presented as the group's.
 */
export const resolveHeadlineLabel = (headlines: OverviewWindow[]): string => {
  if (headlines.length === 0) return 'Quota';
  const labels = new Set(headlines.map((w) => w.label));
  if (labels.size === 1) return headlines[0].label;
  const durations = new Set(headlines.map((w) => w.durationSeconds));
  if (durations.size === 1 && headlines[0].durationSeconds !== null) {
    return describeDuration(headlines[0].durationSeconds);
  }
  return 'Longest limit';
};

export const buildOverviewProviders = (credentials: OverviewCredential[]): OverviewProvider[] => {
  const groups = new Map<string, OverviewCredential[]>();
  for (const credential of credentials) {
    const list = groups.get(credential.provider) ?? [];
    list.push(credential);
    groups.set(credential.provider, list);
  }
  const providers = Array.from(groups.entries()).map(([provider, list]) => {
    const sorted = sortCredentials(list);
    const withHeadline = sorted.filter((c) => !c.disabled && c.headline);
    const measured = withHeadline.filter((c) => c.headline?.remainingPercent !== null);
    const resets = withHeadline
      .map((c) => c.headline?.resetAtMs ?? null)
      .filter((v): v is number => v !== null);
    return {
      provider,
      credentials: sorted,
      headlineLabel: resolveHeadlineLabel(withHeadline.map((c) => c.headline as OverviewWindow)),
      remainingPercent: measured.length
        ? Math.round(measured.reduce((sum, c) => sum + (c.headline?.remainingPercent ?? 0), 0))
        : null,
      capacityPercent: withHeadline.length * 100,
      nextResetAtMs: resets.length ? Math.min(...resets) : null,
      segments: sorted.filter((c) => !c.disabled).map((c) => ({ key: c.key, window: c.headline })),
      windowColumns: buildWindowColumns(sorted),
    };
  });
  const order = (p: string) => {
    const index = PROVIDER_ORDER.indexOf(p);
    return index === -1 ? PROVIDER_ORDER.length : index;
  };
  return providers.sort(
    (a, b) => order(a.provider) - order(b.provider) || a.provider.localeCompare(b.provider)
  );
};

/** How far behind an even pace a window may fall before it is worth a color. */
const PACE_TOLERANCE_PERCENT = 10;
const LOW_PERCENT = 10;

/**
 * Share of the window still to come, 0 to 100. Using quota evenly would leave
 * exactly this much, so quota left above it is spare. Null without a running window.
 */
export const paceForWindow = (window: OverviewWindow, nowMs = Date.now()): number | null => {
  if (window.resetAtMs === null || !window.durationSeconds || window.billing) return null;
  return clamp(((window.resetAtMs - nowMs) / (window.durationSeconds * 1000)) * 100);
};

export const toneForWindow = (window: OverviewWindow, nowMs = Date.now()): OverviewTone => {
  const { remainingPercent } = window;
  if (remainingPercent === null) return 'none';
  if (remainingPercent < 0.5) return 'out';
  if (remainingPercent < LOW_PERCENT) return 'low';
  const pace = paceForWindow(window, nowMs);
  return pace !== null && remainingPercent < pace - PACE_TOLERANCE_PERCENT ? 'fast' : 'ok';
};

const SHORT_WINDOW_LABELS: Record<string, string> = {
  '7-day limit': 'Weekly',
  'Weekly limit': 'Weekly',
  '5-hour limit': '5-hour',
};
export const shortWindowLabel = (label: string): string => SHORT_WINDOW_LABELS[label] ?? label;

const EMAIL = /([^@\s/]+)@([^@\s/]+)/;

/**
 * The email's name, which is how people know their accounts:
 * `claude-52aa2655-jo@example.com.json` -> `jo`. Accounts of a provider that
 * would share a name and plan get the domain, or the start of their file's id
 * when the whole address is the same too.
 */
export const nameAccounts = (credentials: OverviewCredential[]): Map<string, string> => {
  const parts = credentials.map((credential) => {
    const raw = credential.raw.raw as { email?: unknown } | undefined;
    const base = credential.fileName.replace(/\.json$/i, '');
    const prefix = new RegExp(`^${credential.provider}-(?:([0-9a-f]{8})-)?`, 'i');
    const id = prefix.exec(base)?.[1]?.slice(0, 4);
    const source =
      typeof raw?.email === 'string' && raw.email ? raw.email : base.replace(prefix, '');
    const match = EMAIL.exec(source);
    const short = match ? match[1] : source;
    const group = [credential.provider, formatPlanType(credential.planType)].join('\n');
    return {
      key: credential.key,
      group,
      names: [short, match ? `${short}@${match[2]}` : base, id ? `${short} (${id})` : base],
    };
  });
  const isShared = (group: string, name: string, level: number) =>
    parts.filter((part) => part.group === group && part.names[level] === name).length > 1;
  return new Map(
    parts.map(({ key, group, names }) => [
      key,
      names.find((name, level) => !isShared(group, name, level)) ?? names[names.length - 1],
    ])
  );
};

/** `nathan@example.com` -> `n•••`, for sharing the screen. */
export const maskAccountName = (name: string): string => `${name.slice(0, 1)}•••`;

/** Requests this recent mean the account is in use right now. */
const IN_USE_MS = 10 * 60_000;

export const findLiveAccount = (
  credential: OverviewCredential,
  live: LiveUsage | null,
  nowMs = Date.now()
): LiveAccount | null =>
  live?.accounts.find(
    (account) =>
      account.auth_file === credential.fileName && nowMs - account.last_seen_ms <= IN_USE_MS
  ) ?? null;

export interface AccountState {
  live: LiveAccount | null;
  routing: RoutingSlot | null;
  issue: QuotaIssue | null;
}

export interface ResetParts {
  relative: string;
  absolute: string;
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

export const formatResetParts = (
  resetAtMs: number | null,
  nowMs = Date.now(),
  locale = 'en-US'
): ResetParts | null => {
  if (resetAtMs === null || !Number.isFinite(resetAtMs)) return null;
  const delta = resetAtMs - nowMs;
  let relative: string;
  if (delta <= 0) relative = 'now';
  else if (delta < HOUR) relative = `in ${Math.max(1, Math.round(delta / MINUTE))} min`;
  else if (delta < DAY) {
    const hours = Math.round(delta / HOUR);
    relative = `in ${hours} hour${hours === 1 ? '' : 's'}`;
  } else {
    const days = Math.round(delta / DAY);
    relative = `in ${days} day${days === 1 ? '' : 's'}`;
  }
  const absolute = new Intl.DateTimeFormat(locale, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(new Date(resetAtMs));
  return { relative, absolute };
};

/** Time until a reset in its two largest units: `45m`, `5h 12m`, `3d 4h`. */
export const formatCountdown = (atMs: number, nowMs = Date.now()): string => {
  const minutes = Math.max(0, Math.ceil((atMs - nowMs) / MINUTE));
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  if (days > 0) return hours > 0 ? `${days}d ${hours}h` : `${days}d`;
  if (hours > 0) return minutes % 60 > 0 ? `${hours}h ${minutes % 60}m` : `${hours}h`;
  return `${minutes}m`;
};

export const formatPercentValue = (value: number | null): string =>
  value === null ? '-' : `${Math.round(value)}%`;
