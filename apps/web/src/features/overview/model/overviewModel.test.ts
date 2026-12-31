import { describe, expect, it } from 'vitest';
import type { AccountRow } from '@/features/accounts/model/accountRows';
import type { AccountQuotaWindowDefinition } from '@/features/accounts/model/accountQuotaWindowDefinitions';
import type { FableQuota, RoutingAccount } from '../services/routingApi';
import {
  buildOverviewCredential,
  buildOverviewProviders,
  buildRoutingSlots,
  buildWindowColumns,
  claudePlanOf,
  describeQuotaIssue,
  formatPlanType,
  formatResetParts,
  hasReading,
  labelForSnapshotWindowId,
  orderByRoutingRank,
  resolveHeadlineLabel,
  selectDisplayWindows,
  sortCredentials,
  toneForWindow,
  findLiveAccount,
  formatCountdown,
  maskAccountName,
  nameAccounts,
  paceForWindow,
  type OverviewWindow,
} from './overviewModel';

const NOW = Date.UTC(2026, 8, 10, 12, 0, 0);
const HOUR = 3_600_000;
const DAY = 24 * HOUR;

const definition = (
  overrides: Partial<AccountQuotaWindowDefinition> & { providerWindowId: string }
): AccountQuotaWindowDefinition =>
  ({
    key: overrides.providerWindowId,
    provider: 'claude',
    label: '',
    kind: 'weekly',
    windowMode: 'fixed',
    modelScope: { kind: 'all', complete: true },
    observationSource: 'api_query',
    observedAtMs: NOW,
    quotaProgressObservedAtMs: NOW,
    boundaryAccuracy: 'exact',
    cycleStartMs: NOW - DAY,
    cycleEndMs: NOW + DAY,
    durationSeconds: 7 * 86_400,
    remainingPercent: null,
    usedPercent: null,
    stale: false,
    display: {
      key: overrides.providerWindowId,
      label: '',
      kind: overrides.kind ?? 'weekly',
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      resetAccuracy: 'exact',
      limitWindowSeconds: null,
      resetAtMs: null,
      fromMs: null,
      toMs: null,
      modelScope: overrides.modelScope ?? { kind: 'all', complete: true },
      windowMode: 'fixed',
    },
    ...overrides,
  }) as AccountQuotaWindowDefinition;

const row = (overrides: Partial<AccountRow> & { selectionKey: string }): AccountRow =>
  ({
    key: overrides.selectionKey,
    fileName: `${overrides.selectionKey}.json`,
    accountLabel: overrides.selectionKey,
    provider: 'claude',
    planType: 'max',
    disabled: false,
    runtimeOnly: false,
    statusMessage: '',
    authIndex: overrides.selectionKey,
    projectId: '',
    priority: null,
    createdAtMs: null,
    updatedAtMs: null,
    subscriptionUntilMs: null,
    authenticationAtMs: 0,
    rawCredentialStatusSuperseded: false,
    quota: {
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: null,
      source: 'none',
    },
    usage: {} as AccountRow['usage'],
    inspection: null,
    raw: { name: `${overrides.selectionKey}.json` },
    ...overrides,
  }) as AccountRow;

describe('selectDisplayWindows', () => {
  it('leads with the account-wide weekly window over a model-family weekly window', () => {
    const windows = selectDisplayWindows(
      [
        definition({ providerWindowId: 'seven-day', label: '7-day limit', usedPercent: 25 }),
        definition({
          providerWindowId: 'five-hour',
          label: '5-hour limit',
          kind: 'five_hour',
          durationSeconds: 18_000,
          usedPercent: 0,
        }),
        definition({ providerWindowId: 'seven-day-opus', label: '7-day Opus', usedPercent: 42 }),
      ],
      NOW
    );
    expect(windows.map((w) => w.id)).toEqual(['seven-day', 'five-hour', 'seven-day-opus']);
    expect(windows[0].modelScoped).toBe(false);
    expect(windows[0].remainingPercent).toBe(75);
  });

  it('keeps a model weekly window ahead of a billing window when slots run out', () => {
    const windows = selectDisplayWindows(
      [
        definition({
          providerWindowId: 'extra-usage',
          label: 'Extra Usage',
          kind: 'billing',
          durationSeconds: null,
          usedPercent: 91,
        }),
        definition({ providerWindowId: 'seven-day', label: '7-day limit', usedPercent: 25 }),
        definition({
          providerWindowId: 'five-hour',
          label: '5-hour limit',
          kind: 'five_hour',
          durationSeconds: 18_000,
          usedPercent: 0,
        }),
        definition({ providerWindowId: 'seven-day-opus', label: '7-day Opus', usedPercent: 42 }),
      ],
      NOW
    );
    expect(windows.map((w) => w.id)).toEqual(['seven-day', 'five-hour', 'seven-day-opus']);
  });

  it('leads with the weekly limit for codex even when a model-scoped 5-hour window exists', () => {
    const windows = selectDisplayWindows(
      [
        definition({
          providerWindowId: 'codex-review-5h',
          label: 'Code review 5-hour limit',
          kind: 'five_hour',
          durationSeconds: 18_000,
          usedPercent: 40,
          modelScope: { kind: 'feature', key: 'code-review', complete: true },
        }),
        definition({
          providerWindowId: 'primary',
          label: '5-hour limit',
          kind: 'five_hour',
          durationSeconds: 18_000,
          usedPercent: 60,
        }),
        definition({ providerWindowId: 'secondary', label: 'Weekly limit', usedPercent: 30 }),
      ],
      NOW
    );
    expect(windows.map((w) => w.id)).toEqual(['secondary', 'primary', 'codex-review-5h']);
  });

  it('leads with the longest model-scoped window and keeps group names', () => {
    const grouped = (id: string, seconds: number, group: string) =>
      definition({
        providerWindowId: id,
        label: seconds === 18_000 ? '5-hour limit' : 'Weekly limit',
        kind: seconds === 18_000 ? 'five_hour' : 'weekly',
        durationSeconds: seconds,
        usedPercent: 10,
        modelScope: { kind: 'family', key: group, complete: true },
        display: {
          key: id,
          label: '',
          kind: seconds === 18_000 ? 'five_hour' : 'weekly',
          remainingPercent: null,
          usedPercent: null,
          resetLabel: '-',
          resetAccuracy: 'exact',
          limitWindowSeconds: seconds,
          resetAtMs: null,
          fromMs: null,
          toMs: null,
          groupLabel: group,
          modelScope: { kind: 'family', key: group, complete: true },
          windowMode: 'fixed',
        },
      });
    const windows = selectDisplayWindows(
      [
        grouped('g1-5h', 18_000, 'Gemini models'),
        grouped('g2-5h', 18_000, 'Claude and GPT models'),
        grouped('g1-week', 604_800, 'Gemini models'),
      ],
      NOW
    );
    expect(windows[0].id).toBe('g1-week');
    expect(windows[0].label).toBe('Weekly limit · Gemini models');
    expect(windows).toHaveLength(3);
  });

  it('drops billing windows without a percentage and ignores past resets', () => {
    const windows = selectDisplayWindows(
      [
        definition({ providerWindowId: 'billing', kind: 'billing', usedPercent: null }),
        definition({ providerWindowId: 'seven-day', usedPercent: 10, cycleEndMs: NOW - 1 }),
      ],
      NOW
    );
    expect(windows).toHaveLength(1);
    expect(windows[0].resetAtMs).toBeNull();
  });

  it('prefers a fresh duplicate over a stale one', () => {
    const windows = selectDisplayWindows(
      [
        definition({ providerWindowId: 'seven-day', usedPercent: 90, stale: true }),
        definition({ providerWindowId: 'seven-day', usedPercent: 10, stale: false }),
      ],
      NOW
    );
    expect(windows).toHaveLength(1);
    expect(windows[0].remainingPercent).toBe(90);
  });
});

describe('sortCredentials / buildOverviewProviders', () => {
  const make = (key: string, used: number | null, resetInDays: number | null, disabled = false) =>
    buildOverviewCredential(
      row({ selectionKey: key, disabled }),
      resetInDays === null
        ? []
        : [
            definition({
              providerWindowId: 'seven-day',
              usedPercent: used,
              cycleEndMs: NOW + resetInDays * DAY,
            }),
          ],
      NOW
    );

  it('orders by earliest reset among usable credentials, then exhausted, then unknown, then disabled', () => {
    const sorted = sortCredentials([
      make('late', 20, 5),
      make('disabled', 0, 1, true),
      make('nodata', null, null),
      make('exhausted', 100, 2),
      make('soon', 40, 1),
    ]);
    expect(sorted.map((c) => c.key)).toEqual(['soon', 'late', 'exhausted', 'nodata', 'disabled']);
  });

  it('aggregates remaining percent against the enabled capacity', () => {
    const [claude] = buildOverviewProviders([
      make('a', 40, 1),
      make('b', 10, 3),
      make('off', 0, 1, true),
    ]);
    expect(claude.provider).toBe('claude');
    expect(claude.remainingPercent).toBe(150);
    expect(claude.capacityPercent).toBe(200);
    expect(claude.nextResetAtMs).toBe(NOW + DAY);
    expect(claude.segments.map((s) => s.window?.remainingPercent)).toEqual([60, 90]);
  });

  it('summarizes Claude by the account weekly limit, not a scoped model limit', () => {
    const fable = (used: number, resetInDays: number) =>
      definition({
        providerWindowId: 'weekly-scoped-fable',
        label: 'Fable',
        usedPercent: used,
        cycleEndMs: NOW + resetInDays * DAY,
        modelScope: { kind: 'models', models: ['claude-fable-5-1'], complete: true },
      });
    const weekly = (used: number, resetInDays: number) =>
      definition({
        providerWindowId: 'seven-day',
        label: '7-day limit',
        usedPercent: used,
        cycleEndMs: NOW + resetInDays * DAY,
      });
    const exhausted = buildOverviewCredential(
      row({ selectionKey: 'exhausted' }),
      [fable(20, 1), weekly(100, 1)],
      NOW
    );
    const open = buildOverviewCredential(
      row({ selectionKey: 'open' }),
      [fable(2, 5), weekly(85, 5)],
      NOW
    );

    const [claude] = buildOverviewProviders([exhausted, open]);
    expect(claude.headlineLabel).toBe('7-day limit');
    expect(claude.remainingPercent).toBe(15);
    expect(claude.credentials.map((c) => c.key)).toEqual(['open', 'exhausted']);
    expect(claude.segments.map((s) => s.window?.remainingPercent)).toEqual([15, 0]);
  });
});

describe('buildWindowColumns', () => {
  const weekly = definition({
    providerWindowId: 'seven-day',
    label: '7-day limit',
    usedPercent: 30,
  });
  const fiveHour = definition({
    providerWindowId: 'five-hour',
    label: '5-hour limit',
    kind: 'five_hour',
    durationSeconds: 18_000,
    usedPercent: 0,
  });
  const fable = definition({
    providerWindowId: 'weekly-scoped-fable',
    label: 'Fable',
    usedPercent: 0,
    modelScope: { kind: 'models', models: ['claude-fable-5-1'], complete: true },
  });
  const credential = (key: string, definitions: AccountQuotaWindowDefinition[]) =>
    buildOverviewCredential(row({ selectionKey: key }), definitions, NOW);

  it('keeps a Max row without a five-hour limit aligned with Team rows', () => {
    const max = credential('max', [weekly, fable]);
    const team = credential('team', [weekly, fiveHour, fable]);
    const columns = buildWindowColumns([max, team]);
    expect(columns).toEqual(['seven-day', 'five-hour', 'weekly-scoped-fable']);
    const [claude] = buildOverviewProviders([max, team]);
    expect(claude.windowColumns).toEqual(columns);
  });

  it('lets rows lay out their own windows when they need more than one row of columns', () => {
    const opus = definition({
      providerWindowId: 'seven-day-opus',
      label: '7-day Opus',
      usedPercent: 10,
    });
    expect(
      buildWindowColumns([
        credential('a', [weekly, fiveHour, fable]),
        credential('b', [weekly, opus]),
      ])
    ).toBeNull();
  });

  it('never reorders a row to share columns', () => {
    // A monthly limit leads this row, but would land after the weekly column.
    const monthly = definition({
      providerWindowId: 'monthly',
      label: 'Monthly limit',
      durationSeconds: 30 * 86_400,
      usedPercent: 5,
    });
    // Pro has no Fable column to add.
    const credential = (key: string, definitions: AccountQuotaWindowDefinition[]) =>
      buildOverviewCredential(row({ selectionKey: key, planType: 'plan_pro' }), definitions, NOW);
    const weeklyOnly = credential('weekly', [weekly]);
    const monthlyFirst = credential('monthly', [monthly, weekly]);
    expect(monthlyFirst.windows.map((w) => w.id)).toEqual(['monthly', 'seven-day']);
    expect(buildWindowColumns([weeklyOnly, monthlyFirst])).toEqual(['monthly', 'seven-day']);
    const reversed = credential('reversed', [weekly, fiveHour]);
    const fiveHourOnly = credential('short', [fiveHour]);
    expect(buildWindowColumns([reversed, fiveHourOnly])).toEqual(['seven-day', 'five-hour']);
  });
});

describe('describeQuotaIssue', () => {
  const account = (overrides: Partial<RoutingAccount>): RoutingAccount => ({
    name: 'a.json',
    auth_index: 'a',
    priority: 10,
    ...overrides,
  });

  it('asks for a new sign-in when the provider rejected the login', () => {
    const issue = describeQuotaIssue(
      account({
        quota_unknown: true,
        quota_error: 'provider HTTP 401; quota refresh deferred',
        quota_error_status: 401,
      })
    );
    expect(issue).toMatchObject({ label: 'Sign-in expired', signIn: true });
    expect(issue?.title).toContain('provider HTTP 401');
  });

  it('flags an unknown quota but not a rate-limited read with a current quota', () => {
    expect(describeQuotaIssue(account({ quota_unknown: true }))).toMatchObject({
      label: 'Limit unknown',
      signIn: false,
    });
    expect(
      describeQuotaIssue(
        account({ quota_error: 'provider HTTP 429', quota_error_status: 429, used_percent: 10 })
      )
    ).toBeNull();
    expect(describeQuotaIssue(account({}))).toBeNull();
  });

  it('asks for a new sign-in when a manual refresh is rejected, routed or not', () => {
    const rejected = { error: 'HTTP 401', status: 401 };
    expect(describeQuotaIssue(null, rejected)?.signIn).toBe(true);
    expect(describeQuotaIssue(account({}), rejected)?.signIn).toBe(true);
    expect(describeQuotaIssue(null, { error: 'timeout', status: null })).toMatchObject({
      label: 'Refresh failed',
      signIn: false,
    });
  });
});

describe('pace and tone', () => {
  const week = (remainingPercent: number | null, resetInDays: number | null): OverviewWindow => ({
    id: 'seven-day',
    label: '7-day limit',
    remainingPercent,
    resetAtMs: resetInDays === null ? null : NOW + resetInDays * DAY,
    durationSeconds: 604_800,
    modelScoped: false,
    billing: false,
    stale: false,
  });

  it('measures how much of the window is still to come', () => {
    expect(paceForWindow(week(50, 3.5), NOW)).toBe(50);
    expect(paceForWindow(week(50, null), NOW)).toBeNull();
    expect(paceForWindow({ ...week(50, 3.5), durationSeconds: null }, NOW)).toBeNull();
    expect(paceForWindow({ ...week(50, 3.5), billing: true }, NOW)).toBeNull();
  });

  it('colors quota by whether it lasts until the reset, not by how much is left', () => {
    // 37% with five hours to go is plenty; 60% with six days to go is not.
    expect(toneForWindow(week(37, 5 / 24), NOW)).toBe('ok');
    expect(toneForWindow(week(60, 6), NOW)).toBe('fast');
    expect(toneForWindow(week(5, 0.1), NOW)).toBe('low');
    expect(toneForWindow(week(0, 3), NOW)).toBe('out');
    expect(toneForWindow(week(null, 3), NOW)).toBe('none');
    expect(toneForWindow(week(100, null), NOW)).toBe('ok');
  });
});

describe('accounts at a glance', () => {
  const credential = (selectionKey: string, overrides: Partial<AccountRow> = {}) =>
    buildOverviewCredential(row({ selectionKey, ...overrides }), [], NOW);

  it('names accounts by their email and tells same-named ones apart', () => {
    const accounts = [
      credential('claude-52aa2655-jo@one.com', { planType: 'team' }),
      credential('claude-3c53bcdc-jo@one.com', { planType: 'max' }),
      credential('claude-0db9a0c2-sam@one.com'),
      credential('claude-0db9a0c2-sam@two.com'),
      credential('codex-5552f23c-jo@one.com-pro', { provider: 'codex' }),
      credential('kimi-1784357897531', { provider: 'kimi' }),
    ];
    expect(Array.from(nameAccounts(accounts).values())).toEqual([
      'jo',
      'jo',
      'sam@one.com',
      'sam@two.com',
      'jo',
      '1784357897531',
    ]);
    expect(maskAccountName('nathan')).toBe('n•••');
  });

  it('reads the plan CPA reports for a Claude login', () => {
    expect(claudePlanOf({ organization_type: 'claude_team' })).toBe('plan_team');
    expect(claudePlanOf({ organization_type: 'enterprise' })).toBeNull();
    expect(claudePlanOf({})).toBeNull();
  });

  it('tells two logins of one address apart even before their plans are known', () => {
    const accounts = [
      credential('claude-52aa2655-jo@one.com'),
      credential('claude-3c53bcdc-jo@one.com'),
    ];
    expect(Array.from(nameAccounts(accounts).values())).toEqual(['jo (52aa)', 'jo (3c53)']);
  });

  it('marks an account in use only while requests are recent', () => {
    const account = { auth_file: 'a.json', auth_index: 'a', calls: 4, last_seen_ms: NOW - 60_000 };
    const live = { window_minutes: 30, calls: 4, tokens: 9, accounts: [account] };
    expect(findLiveAccount(credential('a'), live, NOW)).toBe(account);
    expect(findLiveAccount(credential('b'), live, NOW)).toBeNull();
    expect(findLiveAccount(credential('a'), live, NOW + 20 * 60_000)).toBeNull();
    expect(findLiveAccount(credential('a'), null, NOW)).toBeNull();
  });
});

describe('formatting helpers', () => {
  it('counts down in the two largest units', () => {
    const at = (ms: number) => formatCountdown(NOW + ms, NOW);
    expect([at(45 * 60_000), at(5 * HOUR + 12 * 60_000), at(11 * HOUR)]).toEqual([
      '45m',
      '5h 12m',
      '11h',
    ]);
    expect([at(3 * DAY + 4 * HOUR), at(7 * DAY), at(20_000), at(-1)]).toEqual([
      '3d 4h',
      '7d',
      '1m',
      '0m',
    ]);
  });

  it('formats relative and absolute reset parts', () => {
    expect(formatResetParts(NOW + 3 * HOUR, NOW)?.relative).toBe('in 3 hours');
    expect(formatResetParts(NOW + 2 * DAY, NOW)?.relative).toBe('in 2 days');
    expect(formatResetParts(NOW + 10 * 60_000, NOW)?.relative).toBe('in 10 min');
    expect(formatResetParts(null, NOW)).toBeNull();
  });

  it('names the provider card by consensus, not by one credential', () => {
    const w = (label: string, durationSeconds: number | null) => ({
      id: label,
      label,
      remainingPercent: 50,
      resetAtMs: null,
      durationSeconds,
      modelScoped: false,
      billing: false,
      stale: false,
    });
    expect(resolveHeadlineLabel([w('7-day Opus', 604_800), w('7-day Opus', 604_800)])).toBe(
      '7-day Opus'
    );
    expect(resolveHeadlineLabel([w('7-day Opus', 604_800), w('7-day limit', 604_800)])).toBe(
      '7-day limit'
    );
    expect(resolveHeadlineLabel([w('Weekly', 604_800), w('Monthly', 2_592_000)])).toBe(
      'Longest limit'
    );
    expect(resolveHeadlineLabel([])).toBe('Quota');
  });

  it('formats plan types for display', () => {
    expect(formatPlanType('plan_max')).toBe('Max');
    expect(formatPlanType('PLAN_PRO')).toBe('Pro');
    expect(formatPlanType('team')).toBe('Team');
    expect(formatPlanType('')).toBeNull();
    expect(formatPlanType(null)).toBeNull();
  });

  it('labels known snapshot windows and humanizes unknown ids', () => {
    expect(labelForSnapshotWindowId('seven-day-opus')).toBe('7-day Opus');
    expect(labelForSnapshotWindowId('primary_window')).toBe('Primary window');
  });
});

describe('buildRoutingSlots / orderByRoutingRank', () => {
  const account = (name: string, priority: number, pinned = false) => ({
    name: `${name}.json`,
    auth_index: name,
    priority,
    pinned,
  });
  const status = {
    strategy: 'earliest weekly reset first',
    last_poll_at_ms: NOW,
    last_applied_at_ms: NOW,
  };
  const credential = (key: string, disabled = false) =>
    buildOverviewCredential(
      row({ selectionKey: key, disabled }),
      [definition({ providerWindowId: 'seven-day', usedPercent: 0 })],
      NOW
    );

  it('ranks only providers whose priority worker is on and carries the pin end', () => {
    const slots = buildRoutingSlots({
      claude: {
        ...status,
        enabled: true,
        order: [account('nine-hour', 20, true), account('seven-hour', 10)],
        pin: {
          auth_index: 'nine-hour',
          name: 'nine-hour.json',
          pinned_at_ms: NOW,
          until_ms: NOW + 9 * HOUR,
        },
      },
      codex: { ...status, enabled: false, order: [account('plus', 10)] },
    });
    expect(slots.has('codex')).toBe(false);
    expect(slots.get('claude')?.get('nine-hour.json')).toMatchObject({
      rank: 1,
      pinUntilMs: NOW + 9 * HOUR,
      account: { pinned: true },
    });
    expect(slots.get('claude')?.get('seven-hour.json')?.rank).toBe(2);
  });

  it('lists credentials in routing order so a pinned account moves to the top', () => {
    const slots = buildRoutingSlots({
      claude: {
        ...status,
        enabled: true,
        order: [account('nine-hour', 20, true), account('seven-hour', 10)],
      },
    }).get('claude');
    const ordered = orderByRoutingRank(
      [credential('seven-hour'), credential('off', true), credential('nine-hour')],
      slots
    );
    expect(ordered.map((c) => c.key)).toEqual(['nine-hour', 'seven-hour', 'off']);
    const unrouted = [credential('b'), credential('a')];
    expect(orderByRoutingRank(unrouted, undefined)).toBe(unrouted);
  });
});

describe('Fable request evidence on Overview', () => {
  const cached = definition({
    providerWindowId: 'weekly-scoped-fable',
    label: 'Fable',
    usedPercent: 0,
    modelScope: { kind: 'models', models: [], complete: false },
  });
  const base = definition({ providerWindowId: 'seven-day', remainingPercent: 49 });
  const account = row({ selectionKey: 'a' });
  const evidence = {
    observed_at_ms: NOW - 5000,
    remaining: 0,
    reset_ms: NOW + DAY,
    block: 'weekly' as const,
    blocked_until_ms: NOW + DAY,
  };
  it('replaces cached 100% with the rejected weekly allowance and reset', () => {
    const result = buildOverviewCredential(account, [base, cached], NOW, evidence);
    expect(result.windows.map((w) => w.remainingPercent)).toEqual([49, 0]);
    expect(result.windows[1].resetAtMs).toBe(NOW + DAY);
    expect(result.headline?.remainingPercent).toBe(49);
  });
  it('shows credits required even without a cached Fable window', () => {
    const result = buildOverviewCredential(account, [base], NOW, {
      observed_at_ms: NOW,
      block: 'credits',
      blocked_until_ms: NOW + DAY,
    });
    expect(result.windows[1]).toMatchObject({
      label: 'Fable',
      remainingPercent: null,
      notice: 'Credits required',
      resetAtMs: null,
    });
  });
  it('keeps the session block separate and starts over once the Fable week ends', () => {
    const session = {
      ...evidence,
      block: 'session' as const,
      blocked_until_ms: NOW + HOUR,
      remaining: 52,
    };
    const { windows } = buildOverviewCredential(account, [base, cached], NOW, session);
    expect(windows[1]).toMatchObject({
      id: 'five-hour',
      remainingPercent: 0,
      resetAtMs: NOW + HOUR,
    });
    expect(windows[2]).toMatchObject({ remainingPercent: 52, notice: '5-hour limit reached' });
    expect(
      buildOverviewCredential(account, [base, cached], NOW + HOUR, session).windows[1].notice
    ).toBeUndefined();
    expect(
      buildOverviewCredential(account, [base, cached], NOW + DAY, session).windows[1]
    ).toMatchObject({ remainingPercent: 100, resetAtMs: null, notice: undefined });
  });
  it('shows a full allowance that has no running week', () => {
    const { windows } = buildOverviewCredential(account, [base], NOW, {
      observed_at_ms: NOW - DAY,
      remaining: 100,
    });
    expect(windows[1]).toMatchObject({ label: 'Fable', remainingPercent: 100, resetAtMs: null });
  });
  it('always lists Fable for plans that include it, never for the ones that do not', () => {
    const fableOf = (planType: string | null, quota?: FableQuota) =>
      buildOverviewCredential(
        row({ selectionKey: 'a', planType }),
        [base, cached],
        NOW,
        quota
      ).windows.find((w) => w.label === 'Fable');
    // The cached 100% is not evidence, so it must not appear as a number.
    for (const plan of ['plan_max', 'plan_team', 'claude_team']) {
      expect(fableOf(plan)).toMatchObject({ remainingPercent: null, notice: 'Not read yet' });
      expect(hasReading(fableOf(plan) as OverviewWindow)).toBe(true);
    }
    expect(fableOf('plan_pro')).toBeUndefined();
    expect(fableOf('plan_max', { observed_at_ms: NOW, not_included: true })).toBeUndefined();
  });
});
