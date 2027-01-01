import { describe, expect, it } from 'vitest';
import type { AuthFileItem, CodexQuotaState, XaiQuotaState } from '@/types';
import type {
  AccountActionCandidate,
  MonitoringAnalyticsEventRow,
  MonitoringAnalyticsRecentFailure,
  MonitoringAnalyticsSummary,
  MonitoringAccountHistoryItem,
  MonitoringAccountWindowUsageItem,
} from '@/services/api';
import type { AccountQuotaSnapshotWindow } from '@/services/api/usageService';
import type { AccountRow } from './accountRows';
import {
  buildAccountDetailViewModel,
  type AccountDetailQuotaWindowInput,
} from './accountDetailViewModel';
import {
  accountWindowUsageRequestKey,
  buildAccountWindowUsageByKey,
  buildAccountWindowUsageTargetEntries,
  filterAccountWindowUsageByTargetRanges,
} from './accountWindowUsageRows';
import { mergeAccountQuotaSnapshotWindows } from './accountQuotaSnapshots';
import type { UsageValueRow } from './usageValueRows';

const CODEX_MAIN_SCOPE = { kind: 'family', key: 'codex_main', complete: true } as const;

type AccountRowOverrides = Omit<Partial<AccountRow>, 'quota'> & {
  quota?: Partial<AccountRow['quota']>;
};

const makeRow = (overrides: AccountRowOverrides = {}): AccountRow => {
  const { quota: quotaOverrides, ...rowOverrides } = overrides;
  const raw: AuthFileItem = {
    name: overrides.fileName ?? 'shared.codex.json',
    type: overrides.provider ?? 'codex',
    provider: overrides.provider ?? 'codex',
    authIndex: overrides.authIndex ?? '0',
    account: overrides.accountLabel ?? 'codex@example.com',
  };

  return {
    key: raw.name,
    selectionKey: `${raw.name}\u0000${overrides.authIndex ?? '0'}`,
    fileName: raw.name,
    accountLabel: String(raw.account),
    provider: 'codex',
    planType: 'plus',
    disabled: false,
    runtimeOnly: false,
    statusMessage: '',
    authIndex: '0',
    projectId: '',
    priority: 0,
    createdAtMs: null,
    updatedAtMs: null,
    authenticationAtMs: 0,
    availabilityBoundaryAtMs: 0,
    rawCredentialStatusSuperseded: false,
    quota: {
      status: 'ok',
      remainingPercent: 80,
      usedPercent: 20,
      resetLabel: 'later',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: 'plus',
      source: 'cache',
      ...quotaOverrides,
    },
    usage: {
      success: 9,
      failure: 1,
      successRate: 90,
      recentRequests: [],
    },
    inspection: null,
    raw,
    ...rowOverrides,
    subscriptionUntilMs: rowOverrides.subscriptionUntilMs ?? null,
  };
};

const makeCandidate = (
  overrides: Partial<AccountActionCandidate> = {}
): AccountActionCandidate => ({
  id: 1,
  actionType: 'reauth',
  status: 'pending',
  provider: 'codex',
  authFileName: 'shared.codex.json',
  authIndex: '0',
  accountSnapshot: 'codex@example.com',
  authLabel: 'codex@example.com',
  reason: 'expired',
  firstSeenAtMs: 100,
  lastSeenAtMs: 200,
  hitCount: 1,
  createdAtMs: 100,
  updatedAtMs: 200,
  ...overrides,
});

const makeWindowUsage = (
  overrides: Partial<MonitoringAccountWindowUsageItem> = {}
): MonitoringAccountWindowUsageItem => ({
  row_key: 'shared.codex.json\u00000',
  window_key: 'weekly',
  from_ms: 1000,
  to_ms: 2000,
  matched: true,
  total_requests: 10,
  success_calls: 9,
  failure_calls: 1,
  total_tokens: 1200,
  total_cost: 0.42,
  success_rate: 0.9,
  last_seen_ms: 1900,
  sync_status: 'ready',
  ...overrides,
});

const makeForecastWindow = (
  overrides: Partial<AccountDetailQuotaWindowInput> = {}
): AccountDetailQuotaWindowInput => ({
  key: 'weekly',
  providerWindowId: 'weekly',
  label: 'Weekly',
  kind: 'weekly',
  remainingPercent: 100,
  usedPercent: 0,
  resetLabel: 'later',
  resetAtMs: 10_000,
  resetAccuracy: 'exact',
  observedAtMs: 2_000,
  quotaProgressObservedAtMs: 2_000,
  limitWindowSeconds: 7 * 24 * 60 * 60,
  windowMode: 'fixed',
  cycleStartMs: 1_000,
  cycleEndMs: 10_000,
  modelScope: { kind: 'all', complete: true },
  availability: 'active',
  currentCycle: {
    id: 2,
    activationId: 1,
    state: 'active',
    scheduledStartMs: 1_000,
    scheduledEndMs: 10_000,
    actualStartMs: 1_000,
    actualEndMs: null,
    durationSeconds: 9,
    boundaryAccuracy: 'exact',
    endReason: '',
    parentCycleId: null,
    forecastEligible: true,
  },
  previousCycle: {
    id: 1,
    activationId: 1,
    state: 'closed',
    scheduledStartMs: 0,
    scheduledEndMs: 1_000,
    actualStartMs: 0,
    actualEndMs: 1_000,
    durationSeconds: 1,
    boundaryAccuracy: 'exact',
    endReason: 'scheduled',
    parentCycleId: null,
    forecastEligible: true,
  },
  ...overrides,
});

const buildForecastWindow = (
  options: {
    current?: Partial<MonitoringAccountWindowUsageItem>;
    previous?: Partial<MonitoringAccountWindowUsageItem>;
    quota?: Partial<AccountDetailQuotaWindowInput>;
  } = {}
) => {
  const row = makeRow({ provider: 'antigravity' });
  const quotaWindow = makeForecastWindow(options.quota);
  const providerWindowId = quotaWindow.providerWindowId ?? quotaWindow.key;
  const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>();

  if (options.current) {
    windowUsageByKey.set(
      accountWindowUsageRequestKey(
        row.selectionKey,
        providerWindowId,
        'current',
        quotaWindow.modelScope
      ),
      makeWindowUsage({ window_key: providerWindowId, ...options.current })
    );
  }
  if (options.previous) {
    windowUsageByKey.set(
      accountWindowUsageRequestKey(
        row.selectionKey,
        providerWindowId,
        'previous',
        quotaWindow.modelScope
      ),
      makeWindowUsage({ window_key: providerWindowId, ...options.previous })
    );
  }

  return buildAccountDetailViewModel(row, {
    quotaWindows: [quotaWindow],
    windowUsageByKey,
  }).quota.windows[0];
};

const makeHistory = (
  overrides: Partial<MonitoringAccountHistoryItem> = {}
): MonitoringAccountHistoryItem => ({
  row_key: 'shared.codex.json\u00000',
  account_key: 'codex@example.com',
  matched: true,
  total_requests: 12,
  success_calls: 10,
  failure_calls: 2,
  total_tokens: 2400,
  total_cost: 0.84,
  success_rate: 10 / 12,
  first_seen_ms: 100,
  last_seen_ms: 200,
  sync_status: 'ready',
  ...overrides,
});

const makeAnalyticsEvent = (
  overrides: Partial<MonitoringAnalyticsEventRow> = {}
): MonitoringAnalyticsEventRow => ({
  request_id: 'req-1',
  event_hash: 'event-1',
  timestamp_ms: 2000,
  model: 'gpt-5',
  endpoint: '/v1/responses',
  method: 'POST',
  path: '/v1/responses',
  auth_index: '0',
  source: 'shared.codex.json',
  source_hash: 'source-hash',
  api_key_hash: 'api-key-hash',
  account_snapshot: 'codex@example.com',
  auth_label_snapshot: 'codex@example.com',
  auth_file_snapshot: 'shared.codex.json',
  auth_provider_snapshot: 'codex',
  input_tokens: 10,
  output_tokens: 5,
  cached_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  reasoning_tokens: 0,
  total_tokens: 15,
  latency_ms: 120,
  failed: false,
  ...overrides,
});

const makeMonitoringValue = (
  row: AccountRow,
  overrides: Partial<UsageValueRow> = {}
): UsageValueRow => ({
  key: `monitoring:${row.selectionKey}`,
  accountLabel: row.accountLabel,
  fileName: row.fileName,
  provider: row.provider,
  requests: 7,
  successRate: 85.7,
  inputTokens: 800,
  outputTokens: 400,
  estimatedCost: 0.42,
  lastSeenMs: 1_700_000_000_000,
  rating: 'normal',
  source: 'monitoring',
  row,
  ...overrides,
});

describe('accountDetailViewModel', () => {
  it('uses the full unified plan label for credential details', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        planType: 'self_serve_business_prolite',
      })
    );

    expect(viewModel.identity.planPresentation).toMatchObject({
      rawPlanType: 'self_serve_business_prolite',
      canonicalPlanType: 'business_premium_5x',
      shortLabel: 'Business 5x',
      fullLabel: 'Business Premium 5x',
      known: true,
    });
    expect(viewModel.overview.credential.fields).toContainEqual(
      expect.objectContaining({
        key: 'planType',
        value: 'Business Premium 5x',
      })
    );
  });

  it('preserves unknown plan casing in credential details', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        planType: 'Antigravity Future',
        quota: { planType: 'Antigravity Future' },
      })
    );

    expect(viewModel.identity.planPresentation).toMatchObject({
      rawPlanType: 'Antigravity Future',
      canonicalPlanType: 'unknown:antigravity:antigravity future',
      shortLabel: 'Antigravity Future',
      fullLabel: 'Antigravity Future',
      known: false,
    });
    expect(viewModel.overview.credential.fields).toContainEqual(
      expect.objectContaining({
        key: 'planType',
        value: 'Antigravity Future',
      })
    );
  });

  it('keeps credential identity fields focused and hides missing values', () => {
    const populated = buildAccountDetailViewModel(
      makeRow({
        authIndex: 'auth-1',
        projectId: 'project-1',
        provider: 'xai',
        planType: 'pro',
        priority: 0,
      })
    );
    const sparse = buildAccountDetailViewModel(
      makeRow({ authIndex: '', projectId: '', planType: null, priority: null })
    );

    expect(populated.auth.fields.map((field) => field.key)).toEqual([
      'authIndex',
      'projectId',
      'runtime',
    ]);
    expect(sparse.auth.fields.map((field) => field.key)).toEqual(['runtime']);
  });

  it('matches window usage and action candidates by file name plus auth index', () => {
    const row = makeRow({
      selectionKey: 'shared.codex.json\u00001',
      authIndex: '1',
      accountLabel: 'second@example.com',
      raw: {
        name: 'shared.codex.json',
        type: 'codex',
        provider: 'codex',
        authIndex: '1',
        account: 'second@example.com',
      } as AuthFileItem,
    });
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        accountWindowUsageRequestKey('shared.codex.json\u00000', 'rate_limit:weekly'),
        makeWindowUsage({
          row_key: 'shared.codex.json\u00000',
          total_requests: 11,
          total_cost: 0.11,
        }),
      ],
      [
        accountWindowUsageRequestKey('shared.codex.json\u00001', 'rate_limit:weekly'),
        makeWindowUsage({
          row_key: 'shared.codex.json\u00001',
          total_requests: 22,
          total_cost: 0.22,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'weekly',
          providerWindowId: 'rate_limit:weekly',
          label: 'Weekly',
          kind: 'weekly',
          remainingPercent: 40,
          usedPercent: 60,
          resetLabel: 'later',
          fromMs: 1000,
          toMs: 2000,
          amountLabel: '40 / 100',
          groupLabel: 'Gemini models',
          description: 'Weekly shared model quota',
        },
      ],
      windowUsageByKey,
      actionCandidates: [
        makeCandidate({ id: 1, authIndex: '0', reason: 'first account' }),
        makeCandidate({
          id: 2,
          authIndex: '1',
          reasonCode: 'invalid_credentials',
          reason: 'second account',
          lastSeenAtMs: 300,
        }),
        makeCandidate({ id: 3, authIndex: undefined, reason: 'file-level fallback' }),
      ],
    });

    expect(viewModel.quota.windows[0].usage?.totalRequests).toBe(22);
    expect(viewModel.quota.windows[0].usage?.totalCost).toBe(0.22);
    expect(viewModel.quota.windows[0]).toMatchObject({
      providerWindowId: 'rate_limit:weekly',
      kind: 'weekly',
      amountLabel: '40 / 100',
      groupLabel: 'Gemini models',
      description: 'Weekly shared model quota',
    });
    expect(viewModel.strategy.actionCandidates).toHaveLength(1);
    expect(viewModel.strategy.actionCandidates[0]).toMatchObject({
      id: 2,
      reasonCode: 'invalid_credentials',
      reason: 'second account',
    });
  });

  it('estimates usage for calendar windows with reliable boundaries', () => {
    const row = makeRow();
    const nowMs = Date.now();
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        accountWindowUsageRequestKey(row.selectionKey, 'calendar-week', 'current'),
        makeWindowUsage({
          window_key: 'calendar-week',
          total_requests: 50,
          total_tokens: 500_000,
          total_cost: 5,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'calendar-week',
          providerWindowId: 'calendar-week',
          label: 'Calendar week',
          kind: 'weekly',
          remainingPercent: 50,
          usedPercent: 50,
          resetLabel: 'later',
          resetAtMs: nowMs + 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs,
          quotaProgressObservedAtMs: nowMs,
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'calendar',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 60 * 60 * 1000,
          modelScope: { kind: 'all', complete: true },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].forecast).toMatchObject({
      basis: 'quota',
      requests: 100,
      tokens: 1_000_000,
      cost: 10,
    });
  });

  it('keeps previous usage and forecast for model-scoped windows', () => {
    const row = makeRow({ provider: 'antigravity' });
    const nowMs = Date.now();
    const modelScope = { kind: 'family' as const, key: 'gemini', complete: true };
    const currentKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'current',
      modelScope
    );
    const previousKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'previous',
      modelScope
    );
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          from_ms: nowMs - 60 * 60 * 1000,
          to_ms: nowMs,
          total_requests: 2,
          total_tokens: 6_400,
          total_cost: 0.02,
          last_seen_ms: nowMs,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          from_ms: nowMs - 25 * 60 * 60 * 1000,
          to_ms: nowMs - 24 * 60 * 60 * 1000,
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'antigravity-gemini',
          providerWindowId: 'antigravity-gemini',
          label: 'Gemini',
          kind: 'daily',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs,
          quotaProgressObservedAtMs: nowMs,
          limitWindowSeconds: 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 23 * 60 * 60 * 1000,
          modelScope,
          availability: 'active',
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: nowMs - 60 * 60 * 1000,
            scheduledEndMs: nowMs + 23 * 60 * 60 * 1000,
            actualStartMs: nowMs - 60 * 60 * 1000,
            actualEndMs: null,
            durationSeconds: 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].previousUsage).toMatchObject({
      matched: true,
      totalRequests: 20,
      totalTokens: 200_000,
    });
    expect(viewModel.quota.windows[0].forecast).toMatchObject({
      basis: 'quota',
      requests: 200,
      tokens: 640_000,
      cost: 2,
    });
  });

  it('does not use partial model-scope usage as a forecast basis', () => {
    const row = makeRow({ provider: 'antigravity' });
    const nowMs = Date.now();
    const modelScope = { kind: 'family' as const, key: 'gemini', complete: true };
    const currentKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'current',
      modelScope
    );
    const previousKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'previous',
      modelScope
    );
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          total_requests: 2,
          total_tokens: 6_400,
          total_cost: 0.02,
          last_seen_ms: nowMs,
          scope_match_status: 'partial',
          unmatched_requests: 1,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
          scope_match_status: 'partial',
          unmatched_requests: 2,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'antigravity-gemini',
          providerWindowId: 'antigravity-gemini',
          label: 'Gemini',
          kind: 'daily',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs,
          limitWindowSeconds: 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 23 * 60 * 60 * 1000,
          modelScope,
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].currentUsage).toMatchObject({
      matched: true,
      scopeMatchStatus: 'partial',
      unmatchedRequests: 1,
    });
    expect(viewModel.quota.windows[0].previousUsage).toMatchObject({
      matched: true,
      scopeMatchStatus: 'partial',
      unmatchedRequests: 2,
    });
    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('does not forecast an incomplete quota scope even when cached usage is present', () => {
    const row = makeRow({ provider: 'codex' });
    const nowMs = Date.now();
    const modelScope = { kind: 'feature' as const, key: 'future_feature', complete: false };
    const currentKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'future-feature-weekly-0',
      'current',
      modelScope
    );
    const previousKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'future-feature-weekly-0',
      'previous',
      modelScope
    );
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'future-feature-weekly-0',
          total_requests: 250,
          total_tokens: 29_000_000,
          total_cost: 21.23,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'future-feature-weekly-0',
          total_requests: 250,
          total_tokens: 29_000_000,
          total_cost: 21.23,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'future-feature-weekly-0',
          providerWindowId: 'future-feature-weekly-0',
          label: 'Future Feature',
          kind: 'weekly',
          remainingPercent: 100,
          usedPercent: 0,
          resetLabel: 'later',
          resetAtMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs,
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          modelScope,
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('does not fall back to an eligible previous cycle when usage is newer than quota observation', () => {
    const row = makeRow({ provider: 'antigravity' });
    const nowMs = Date.now();
    const modelScope = { kind: 'family' as const, key: 'gemini', complete: true };
    const currentKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'current',
      modelScope
    );
    const previousKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'previous',
      modelScope
    );
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          total_requests: 1_300,
          total_tokens: 181_600_000,
          total_cost: 6.95,
          last_seen_ms: nowMs,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'antigravity-gemini',
          providerWindowId: 'antigravity-gemini',
          label: 'Gemini',
          kind: 'daily',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs - 1_000,
          quotaProgressObservedAtMs: nowMs - 1_000,
          limitWindowSeconds: 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 23 * 60 * 60 * 1000,
          modelScope,
          availability: 'active',
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: nowMs - 60 * 60 * 1000,
            scheduledEndMs: nowMs + 23 * 60 * 60 * 1000,
            actualStartMs: nowMs - 60 * 60 * 1000,
            actualEndMs: null,
            durationSeconds: 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: null,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: nowMs - 25 * 60 * 60 * 1000,
            scheduledEndMs: nowMs - 24 * 60 * 60 * 1000,
            actualStartMs: nowMs - 25 * 60 * 60 * 1000,
            actualEndMs: nowMs - 24 * 60 * 60 * 1000,
            durationSeconds: 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].currentUsage).toMatchObject({
      totalRequests: 1_300,
      totalTokens: 181_600_000,
      totalCost: 6.95,
      lastSeenMs: nowMs,
    });
    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('resumes quota projection once the quota progress observation catches up with current usage', () => {
    const current = {
      total_requests: 1_300,
      total_tokens: 181_600_000,
      total_cost: 6.95,
      last_seen_ms: 1_500,
    };
    const previous = {
      total_requests: 149,
      total_tokens: 20_100_000,
      total_cost: 0.68,
    };

    const delayed = buildForecastWindow({
      current,
      previous,
      quota: { usedPercent: 66, observedAtMs: 2_000, quotaProgressObservedAtMs: 1_499 },
    });
    expect(delayed.forecast).toBeNull();

    const recovered = buildForecastWindow({
      current,
      previous,
      quota: { usedPercent: 66, observedAtMs: 2_000, quotaProgressObservedAtMs: 1_500 },
    });
    expect(recovered.forecast).toEqual({
      requests: 1_970,
      tokens: 275_151_515,
      cost: 10.53,
      basis: 'quota',
    });
    expect(recovered.forecast?.requests).toBeGreaterThan(current.total_requests);
    expect(recovered.forecast?.tokens).toBeGreaterThan(current.total_tokens);
    expect(recovered.forecast?.cost).toBeGreaterThanOrEqual(current.total_cost);
  });

  it('rejects previous fallback when current usage is ahead of quota progress provenance', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 100,
        total_tokens: 1_000_000,
        total_cost: 5,
        last_seen_ms: 1_500,
      },
      previous: {
        total_requests: 200,
        total_tokens: 2_000_000,
        total_cost: 10,
      },
      quota: {
        usedPercent: 50,
        observedAtMs: 2_000,
        quotaProgressObservedAtMs: 1_000,
      },
    });

    expect(window.forecast).toBeNull();
  });

  it('does not use quota provenance without a finite used percentage', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 100,
        total_tokens: 1_000_000,
        total_cost: 5,
        last_seen_ms: 1_900,
      },
      previous: {
        total_requests: 200,
        total_tokens: 2_000_000,
        total_cost: 10,
      },
      quota: {
        usedPercent: null,
        observedAtMs: 2_000,
        quotaProgressObservedAtMs: 2_000,
      },
    });

    expect(window.forecast).toEqual({
      requests: 200,
      tokens: 2_000_000,
      cost: 10,
      basis: 'previous',
    });
  });

  it('preserves previous fallback when current usage is unavailable', () => {
    const window = buildForecastWindow({
      previous: {
        total_requests: 149,
        total_tokens: 20_100_000,
        total_cost: 0.68,
      },
      quota: { usedPercent: null, observedAtMs: null },
    });

    expect(window.forecast).toEqual({
      requests: 149,
      tokens: 20_100_000,
      cost: 0.68,
      basis: 'previous',
    });
  });

  it('preserves previous fallback when current usage has no quota-aligned observation timestamp', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 100,
        total_tokens: 1_000_000,
        total_cost: 5,
        last_seen_ms: null,
      },
      previous: {
        total_requests: 200,
        total_tokens: 2_000_000,
        total_cost: 10,
      },
      quota: { usedPercent: null, observedAtMs: null },
    });

    expect(window.forecast).toEqual({
      requests: 200,
      tokens: 2_000_000,
      cost: 10,
      basis: 'previous',
    });
  });

  it('invalidates a forecast that is below every trusted current actual metric', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 1_000,
        total_tokens: 100_000_000,
        total_cost: 5,
        last_seen_ms: null,
      },
      previous: {
        total_requests: 100,
        total_tokens: 10_000_000,
        total_cost: 0.5,
      },
      quota: { usedPercent: null, observedAtMs: null },
    });

    expect(window.forecast).toBeNull();
  });

  it('invalidates a forecast when any metric is below trusted current actual', () => {
    const current = {
      total_requests: 1_000,
      total_tokens: 100_000_000,
      total_cost: 5,
      last_seen_ms: null,
    };
    const previousCases = [
      { total_requests: 999, total_tokens: 100_000_000, total_cost: 5 },
      { total_requests: 1_000, total_tokens: 99_999_999, total_cost: 5 },
      { total_requests: 1_000, total_tokens: 100_000_000, total_cost: 4.99 },
    ];

    for (const previous of previousCases) {
      const window = buildForecastWindow({
        current,
        previous,
        quota: { usedPercent: null, observedAtMs: null },
      });
      expect(window.forecast).toBeNull();
    }
  });

  it('keeps a normal quota forecast that covers trusted current actual', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 100,
        total_tokens: 1_000_000,
        total_cost: 5,
        last_seen_ms: 1_900,
      },
      quota: { usedPercent: 50, observedAtMs: 2_000 },
    });

    expect(window.forecast).toEqual({
      requests: 200,
      tokens: 2_000_000,
      cost: 10,
      basis: 'quota',
    });
  });

  it('allows a quota forecast equal to trusted current actual at full provider usage', () => {
    const window = buildForecastWindow({
      current: {
        total_requests: 100,
        total_tokens: 1_000_000,
        total_cost: 5,
        last_seen_ms: 1_900,
      },
      quota: { usedPercent: 100, observedAtMs: 2_000 },
    });

    expect(window.forecast).toEqual({
      requests: 100,
      tokens: 1_000_000,
      cost: 5,
      basis: 'quota',
    });
  });

  it('does not forecast from the previous cycle when the current cycle is not forecast eligible', () => {
    const row = makeRow({ provider: 'codex' });
    const nowMs = Date.now();
    const currentKey = accountWindowUsageRequestKey(row.selectionKey, 'weekly', 'current');
    const previousKey = accountWindowUsageRequestKey(row.selectionKey, 'weekly', 'previous');
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'weekly',
          total_requests: 2,
          total_tokens: 6_400,
          total_cost: 0.02,
          last_seen_ms: nowMs,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'weekly',
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          label: 'Weekly',
          kind: 'weekly',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          resetAccuracy: 'estimated',
          observedAtMs: nowMs,
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs,
          cycleEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          modelScope: { kind: 'all', complete: true },
          availability: 'active',
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: nowMs,
            scheduledEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
            actualStartMs: nowMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'estimated',
            endReason: '',
            parentCycleId: null,
            forecastEligible: false,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: nowMs - 7 * 24 * 60 * 60 * 1000,
            scheduledEndMs: nowMs,
            actualStartMs: nowMs - 7 * 24 * 60 * 60 * 1000,
            actualEndMs: nowMs,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('does not forecast a stale lifecycle current window from previous usage', () => {
    const row = makeRow({ provider: 'codex' });
    const nowMs = Date.now();
    const previousKey = accountWindowUsageRequestKey(row.selectionKey, 'weekly', 'previous');
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        previousKey,
        makeWindowUsage({
          window_key: 'weekly',
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          label: 'Weekly',
          kind: 'weekly',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs,
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs - 60 * 60 * 1000,
          cycleEndMs: nowMs + 23 * 60 * 60 * 1000,
          modelScope: { kind: 'all', complete: true },
          availability: 'active',
          stale: true,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: nowMs - 60 * 60 * 1000,
            scheduledEndMs: nowMs + 23 * 60 * 60 * 1000,
            actualStartMs: nowMs - 60 * 60 * 1000,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: null,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: nowMs - 8 * 24 * 60 * 60 * 1000,
            scheduledEndMs: nowMs - 7 * 24 * 60 * 60 * 1000,
            actualStartMs: nowMs - 8 * 24 * 60 * 60 * 1000,
            actualEndMs: nowMs - 7 * 24 * 60 * 60 * 1000,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('does not use stale quota progress without matched previous usage', () => {
    const row = makeRow({ provider: 'antigravity' });
    const nowMs = Date.now();
    const modelScope = { kind: 'family' as const, key: 'gemini', complete: true };
    const currentKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'current',
      modelScope
    );
    const previousKey = accountWindowUsageRequestKey(
      row.selectionKey,
      'antigravity-gemini',
      'previous',
      modelScope
    );
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        currentKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          total_requests: 2,
          total_tokens: 6_400,
          total_cost: 0.02,
          last_seen_ms: nowMs,
        }),
      ],
      [
        previousKey,
        makeWindowUsage({
          window_key: 'antigravity-gemini',
          matched: false,
          total_requests: 0,
          total_tokens: 0,
          total_cost: 0,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'antigravity-gemini',
          providerWindowId: 'antigravity-gemini',
          label: 'Gemini',
          kind: 'weekly',
          remainingPercent: 99,
          usedPercent: 1,
          resetLabel: 'later',
          resetAtMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          observedAtMs: nowMs - 1_000,
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs,
          cycleEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          modelScope,
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].currentUsage).toMatchObject({
      matched: true,
      totalRequests: 2,
    });
    expect(viewModel.quota.windows[0].previousUsage).toMatchObject({ matched: false });
    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('does not fall back to a previous cycle that ended early', () => {
    const row = makeRow({ provider: 'codex' });
    const nowMs = Date.now();
    const previousKey = accountWindowUsageRequestKey(row.selectionKey, 'weekly', 'previous');
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        previousKey,
        makeWindowUsage({
          window_key: 'weekly',
          total_requests: 200,
          total_tokens: 2_000_000,
          total_cost: 20,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          label: 'Weekly',
          kind: 'weekly',
          remainingPercent: null,
          usedPercent: null,
          resetLabel: 'later',
          resetAtMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          resetAccuracy: 'exact',
          limitWindowSeconds: 7 * 24 * 60 * 60,
          windowMode: 'fixed',
          cycleStartMs: nowMs,
          cycleEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
          modelScope: { kind: 'all', complete: true },
          availability: 'active',
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: nowMs,
            scheduledEndMs: nowMs + 7 * 24 * 60 * 60 * 1000,
            actualStartMs: nowMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: null,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: nowMs - 7 * 24 * 60 * 60 * 1000,
            scheduledEndMs: nowMs,
            actualStartMs: nowMs - 3 * 24 * 60 * 60 * 1000,
            actualEndMs: nowMs,
            durationSeconds: 7 * 24 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
        },
      ],
      windowUsageByKey,
    });

    expect(viewModel.quota.windows[0].previousUsage).toMatchObject({
      matched: true,
      totalRequests: 200,
    });
    expect(viewModel.quota.windows[0].forecast).toBeNull();
  });

  it('accepts safely pre-scoped file-level action candidates', () => {
    const row = makeRow({ authIndex: '1' });
    const fileLevelCandidate = makeCandidate({
      id: 4,
      authIndex: undefined,
      reason: 'file-level fallback',
    });

    const viewModel = buildAccountDetailViewModel(row, {
      actionCandidates: [],
      matchedActionCandidates: [fileLevelCandidate],
    });

    expect(viewModel.strategy.actionCandidates).toHaveLength(1);
    expect(viewModel.strategy.actionCandidates[0]).toMatchObject({
      id: 4,
      reason: 'file-level fallback',
    });
  });

  it('builds diagnostics activity from the complete summary and latest known activity', () => {
    const row = makeRow();
    const viewModel = buildAccountDetailViewModel(row, {
      valueRow: makeMonitoringValue(row, { lastSeenMs: 2500 }),
      diagnosticsSummary: {
        total_calls: 42,
        failure_calls: 7,
        p95_latency_ms: 2345,
      } as MonitoringAnalyticsSummary,
      diagnosticsRecentFailure: {
        timestamp_ms: 1800,
        model: 'gpt-5',
        fail_status_code: 503,
        fail_summary: 'full-range failure',
      } as MonitoringAnalyticsRecentFailure,
      diagnosticsEvents: [makeAnalyticsEvent({ timestamp_ms: 2000 })],
      diagnosticsTotalCount: 1,
    });

    expect(viewModel.strategy.activity).toMatchObject({
      totalCalls: 42,
      failureCalls: 7,
      failureRate: (7 / 42) * 100,
      p95LatencyMs: 2345,
      latestActivityAtMs: 2500,
      latestSuccessAtMs: 2000,
      latestFailureAtMs: 1800,
      recentFailure: {
        timestampMs: 1800,
        reason: 'full-range failure',
        statusCode: 503,
        model: 'gpt-5',
      },
    });
  });

  it('uses a newer successful request as the current diagnosis over stale inspection advice', () => {
    const row = makeRow({
      inspection: {
        source: 'local',
        action: 'reauth',
        actionReason: 'expired token',
        actionStatus: 'pending',
        statusCode: 401,
        usedPercent: null,
        isQuota: false,
        runId: 0,
        resultId: -1,
        createdAtMs: 1000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      recommendation: {
        row,
        action: 'reauth',
        priority: 'critical',
        reasonKey: 'accounts.recommend_reason_inspection',
      },
      diagnosticsEvents: [makeAnalyticsEvent({ timestamp_ms: 2000, failed: false })],
    });

    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_normal',
      reasonKey: 'accounts.recommend_normal_desc',
      priority: null,
      sourceLabelKey: 'accounts.latest_request_time_title',
      observedAtMs: 2000,
      evidenceStatus: 'current',
      evidenceStatusLabelKey: 'accounts.detail_diagnostic_evidence_current',
      latestActivityAtMs: 2000,
    });
    expect(viewModel.health.status).toBe('available');
  });

  it('uses a newer successful request over stale quota refresh failure advice', () => {
    const row = makeRow({
      quota: {
        status: 'error',
        error: 'upstream unavailable',
        errorStatus: 503,
        failedAtMs: 1_000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      recommendation: {
        row,
        action: 'refresh',
        priority: 'medium',
        reasonKey: 'accounts.recommend_reason_error',
      },
      diagnosticsEvents: [makeAnalyticsEvent({ timestamp_ms: 2_000, failed: false })],
    });

    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_normal',
      reasonKey: 'accounts.recommend_normal_desc',
      priority: null,
      sourceLabelKey: 'accounts.latest_request_time_title',
      observedAtMs: 2_000,
      evidenceStatus: 'current',
    });
    expect(viewModel.health.status).toBe('available');
  });

  it('keeps a newer healthy Provider result as the detail diagnosis over stale inspection advice', () => {
    const row = makeRow({
      quota: {
        status: 'ok',
        remainingPercent: 80,
        usedPercent: 20,
        source: 'cache',
        fetchedAtMs: 2_000,
      },
      inspection: {
        source: 'server',
        action: 'reauth',
        actionReason: 'expired token',
        actionStatus: 'pending',
        statusCode: 401,
        usedPercent: null,
        isQuota: false,
        runId: 1,
        resultId: 2,
        createdAtMs: 1_000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row);

    expect(viewModel.health.status).toBe('available');
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.quota_source_cache',
      observedAtMs: 2_000,
    });
    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_normal',
      reasonKey: 'accounts.recommend_normal_desc',
      sourceLabelKey: 'accounts.quota_source_cache',
      observedAtMs: 2_000,
      evidenceStatus: 'current',
    });
  });

  it('uses the quota refresh failure time as the detail authentication basis', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'error',
          error: 'HTTP 401 unauthorized',
          errorStatus: 401,
          failedAtMs: 2_500,
          fetchedAtMs: 1_000,
          source: 'cache',
        },
      })
    );

    expect(viewModel.health).toMatchObject({
      status: 'reauth',
      reasonKey: 'accounts.health_reason_reauth_quota_refresh',
    });
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.quota_source_cache',
      observedAtMs: 2_500,
    });
    expect(viewModel.strategy.conclusion).toMatchObject({
      reasonKey: 'accounts.recommend_reason_quota_auth',
      sourceLabelKey: 'accounts.quota_source_cache',
      observedAtMs: 2_500,
    });
  });

  it('records a newer HTTP 499 without replacing the credential diagnosis', () => {
    const row = makeRow({
      inspection: {
        source: 'local',
        action: 'reauth',
        actionReason: 'expired token',
        actionStatus: 'pending',
        statusCode: 401,
        usedPercent: null,
        isQuota: false,
        runId: 0,
        resultId: -1,
        createdAtMs: 1_000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      diagnosticsEvents: [
        makeAnalyticsEvent({ timestamp_ms: 2_000, failed: true, fail_status_code: 499 }),
      ],
    });

    expect(viewModel.health.status).toBe('reauth');
    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_action_reauth',
      sourceLabelKey: 'accounts.inspection_source_local',
      observedAtMs: 1_000,
      evidenceStatus: 'current',
      latestActivityAtMs: 2_000,
    });
    expect(viewModel.strategy.activity.latestFailureAtMs).toBe(2_000);
    expect(viewModel.strategy.activity.latestHealthEvidenceAtMs).toBeNull();
  });

  it('uses a newer credential failure as the current diagnosis over a healthy inspection', () => {
    const row = makeRow({
      inspection: {
        source: 'server',
        action: 'keep',
        actionReason: 'healthy',
        actionStatus: 'none',
        statusCode: 200,
        usedPercent: 20,
        isQuota: false,
        runId: 1,
        resultId: 2,
        createdAtMs: 1000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      diagnosticsRecentFailure: {
        timestamp_ms: 2200,
        model: 'gpt-5',
        fail_status_code: 401,
        fail_summary: 'token expired',
      } as MonitoringAnalyticsRecentFailure,
    });

    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_action_reauth',
      reasonKey: 'accounts.recommend_reason_request_auth',
      priority: 'critical',
      sourceLabelKey: 'accounts.latest_request_time_title',
      observedAtMs: 2200,
      evidenceStatus: 'current',
      latestActivityAtMs: 2200,
    });
    expect(viewModel.health.status).toBe('reauth');
  });

  it('uses the last qualified direction instead of any newer success or failure', () => {
    const row = makeRow({
      inspection: {
        source: 'local',
        action: 'reauth',
        actionReason: 'expired token',
        actionStatus: 'pending',
        statusCode: 401,
        usedPercent: null,
        isQuota: false,
        runId: 0,
        resultId: -1,
        createdAtMs: 1_000,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      diagnosticsEvents: [
        makeAnalyticsEvent({ timestamp_ms: 2_500, failed: true, fail_status_code: 401 }),
        makeAnalyticsEvent({ timestamp_ms: 2_000, failed: false }),
      ],
    });

    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_action_reauth',
      reasonKey: 'accounts.recommend_reason_request_auth',
      sourceLabelKey: 'accounts.latest_request_time_title',
      observedAtMs: 2_500,
      evidenceStatus: 'current',
    });
  });

  it('shows newer transient health without reviving an older request authentication failure', () => {
    for (const authenticatedEvent of [
      makeAnalyticsEvent({ timestamp_ms: 3_000, failed: false }),
      makeAnalyticsEvent({ timestamp_ms: 3_000, failed: true, fail_status_code: 429 }),
    ]) {
      const viewModel = buildAccountDetailViewModel(makeRow(), {
        diagnosticsEvents: [
          makeAnalyticsEvent({ timestamp_ms: 5_000, failed: true, fail_status_code: 503 }),
          makeAnalyticsEvent({ timestamp_ms: 4_000, failed: true, fail_status_code: 502 }),
          authenticatedEvent,
          makeAnalyticsEvent({ timestamp_ms: 2_000, failed: true, fail_status_code: 401 }),
        ],
      });

      expect(viewModel.health.status).toBe('exception');
      expect(viewModel.strategy.recommendation).toMatchObject({
        action: 'review',
        reasonKey: 'accounts.recommend_reason_request_failure',
      });
      expect(viewModel.strategy.conclusion).toMatchObject({
        actionLabelKey: 'accounts.recommend_action_review',
        reasonKey: 'accounts.recommend_reason_request_failure',
        sourceLabelKey: 'accounts.latest_request_time_title',
        observedAtMs: 5_000,
        evidenceStatus: 'current',
      });
    }
  });

  it('counts one transient failure only once when detail sources repeat it', () => {
    const repeatedFailure = {
      timestamp_ms: 3_000,
      failed: true,
      fail_status_code: 503,
      fail_summary: 'upstream unavailable',
    };
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({
        latest_request: repeatedFailure,
        recent_requests: [repeatedFailure],
        last_seen_ms: repeatedFailure.timestamp_ms,
      }),
      diagnosticsEvents: [
        makeAnalyticsEvent({
          ...repeatedFailure,
          event_hash: 'repeated-event',
          request_id: 'repeated-request',
        }),
      ],
      diagnosticsRecentFailure: {
        timestamp_ms: repeatedFailure.timestamp_ms,
        model: 'gpt-5',
        api_key_hash: 'api-key-hash',
        source_hash: 'source-hash',
        auth_index: '0',
        endpoint: '/v1/responses',
        duration_ms: 120,
        fail_status_code: repeatedFailure.fail_status_code,
        fail_summary: repeatedFailure.fail_summary,
      },
    });

    expect(viewModel.health.status).toBe('available');
    expect(viewModel.strategy.activity).toMatchObject({
      latestActivityAtMs: 3_000,
      latestFailureAtMs: 3_000,
      latestHealthDirection: null,
      latestHealthEvidenceAtMs: null,
    });
  });

  it('keeps two distinct transient failures as current negative evidence', () => {
    const latestFailure = {
      timestamp_ms: 3_000,
      failed: true,
      fail_status_code: 503,
      fail_summary: 'upstream unavailable',
    };
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({
        latest_request: latestFailure,
        recent_requests: [
          latestFailure,
          {
            timestamp_ms: 2_500,
            failed: true,
            fail_status_code: 502,
            fail_summary: 'bad gateway',
          },
        ],
        last_seen_ms: latestFailure.timestamp_ms,
      }),
    });

    expect(viewModel.health.status).toBe('exception');
    expect(viewModel.strategy.activity).toMatchObject({
      latestHealthDirection: 'negative',
      latestHealthEvidenceAtMs: 3_000,
    });
    expect(viewModel.strategy.conclusion.reasonKey).toBe(
      'accounts.recommend_reason_request_failure'
    );
  });

  it('combines distinct transient failures from history and diagnostic events', () => {
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({
        latest_request: {
          timestamp_ms: 3_000,
          failed: true,
          fail_status_code: 503,
          fail_summary: 'upstream unavailable',
        },
        recent_requests: [
          {
            timestamp_ms: 3_000,
            failed: true,
            fail_status_code: 503,
            fail_summary: 'upstream unavailable',
          },
        ],
        last_seen_ms: 3_000,
      }),
      diagnosticsEvents: [
        makeAnalyticsEvent({
          timestamp_ms: 2_500,
          failed: true,
          fail_status_code: 502,
          fail_summary: 'bad gateway',
        }),
      ],
    });

    expect(viewModel.health.status).toBe('exception');
    expect(viewModel.strategy.activity).toMatchObject({
      latestHealthDirection: 'negative',
      latestHealthEvidenceAtMs: 3_000,
    });
    expect(viewModel.strategy.conclusion.reasonKey).toBe(
      'accounts.recommend_reason_request_failure'
    );
  });

  it('keeps requests current when CPA persists runtime state after request start', () => {
    const requestAtMs = 1_700_000_002_000;
    const persistedAtMs = 1_700_000_003_000;
    const row = makeRow({
      createdAtMs: persistedAtMs,
      updatedAtMs: persistedAtMs,
      raw: {
        name: 'shared.codex.json',
        type: 'codex',
        provider: 'codex',
        authIndex: '0',
        account: 'codex@example.com',
        modtime: persistedAtMs,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      history: makeHistory({
        latest_request: { timestamp_ms: requestAtMs, failed: false },
        recent_requests: [{ timestamp_ms: requestAtMs, failed: false }],
        last_seen_ms: requestAtMs,
      }),
    });

    expect(viewModel.strategy.activity).toMatchObject({
      latestActivityAtMs: requestAtMs,
      latestSuccessAtMs: requestAtMs,
      latestHealthDirection: 'positive',
      latestHealthEvidenceAtMs: requestAtMs,
    });
    expect(viewModel.strategy.conclusion.sourceLabelKey).toBe('accounts.latest_request_time_title');
  });

  it('does not use a successful request to clear a quota recommendation', () => {
    const row = makeRow({
      quota: {
        status: 'exhausted',
        remainingPercent: 0,
        usedPercent: 100,
      },
    });
    const viewModel = buildAccountDetailViewModel(row, {
      recommendation: {
        row,
        action: 'disable',
        priority: 'critical',
        reasonKey: 'accounts.recommend_reason_exhausted',
      },
      diagnosticsEvents: [makeAnalyticsEvent({ timestamp_ms: 2000, failed: false })],
    });

    expect(viewModel.strategy.conclusion).toMatchObject({
      actionLabelKey: 'accounts.recommend_action_disable',
      reasonKey: 'accounts.recommend_reason_exhausted',
      evidenceStatus: 'current',
    });
  });

  it('uses the latest request as the detail decision basis for request-only quota limits', () => {
    const requestAtMs = 2_000;
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({
        latest_request: {
          timestamp_ms: requestAtMs,
          failed: true,
          fail_status_code: 429,
          fail_summary: 'rate limit exceeded',
        },
        recent_requests: [
          {
            timestamp_ms: requestAtMs,
            failed: true,
            fail_status_code: 429,
            fail_summary: 'rate limit exceeded',
          },
        ],
        last_seen_ms: requestAtMs,
      }),
    });

    expect(viewModel.overview.decision).toMatchObject({
      status: 'limited',
      reasonKey: 'accounts.health_reason_limited_request',
      basisLabelKey: 'accounts.latest_request_time_title',
      observedAtMs: requestAtMs,
    });
  });

  it('exposes inspection source and localizes keyed inspection reasons', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        inspection: {
          source: 'local',
          action: 'reauth',
          actionReason: 'monitoring.xai_inspection_reason_auth_invalid',
          actionStatus: 'pending',
          statusCode: 401,
          usedPercent: null,
          isQuota: false,
          runId: 0,
          resultId: -1,
          createdAtMs: 1000,
        },
      })
    );

    expect(viewModel.strategy.inspectionFields).toEqual(
      expect.arrayContaining([
        {
          key: 'source',
          labelKey: 'accounts.detail_inspection_source',
          value: 'accounts.inspection_source_local',
          valueKind: 'i18n',
        },
        {
          key: 'reason',
          labelKey: 'accounts.detail_reason',
          value: 'monitoring.xai_inspection_reason_auth_invalid',
          valueKind: 'i18n',
        },
      ])
    );
  });

  it('does not expose a stale pending action status for a keep inspection', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        inspection: {
          source: 'server',
          action: 'keep',
          actionReason: 'healthy',
          actionStatus: 'pending',
          statusCode: 200,
          usedPercent: 20,
          isQuota: false,
          runId: 1,
          resultId: 2,
          createdAtMs: 1000,
        },
      })
    );

    expect(viewModel.strategy.inspectionFields).not.toEqual(
      expect.arrayContaining([{ key: 'actionStatus' }])
    );
  });

  it('exposes xAI official API reachability without billing details', () => {
    const xaiQuota: XaiQuotaState = {
      status: 'success',
      billing: {
        periodType: 'unknown',
        usagePercent: null,
        productUsage: [],
        monthlyLimitCents: null,
        usedCents: null,
        includedUsedCents: null,
        onDemandCapCents: null,
        onDemandUsedCents: null,
        onDemandUsedPercent: null,
        usedPercent: null,
        officialApiHealth: {
          source: 'api.x.ai/v1/me',
          userId: 'user-1',
          teamId: 'team-1',
          teamBlocked: false,
        },
      },
    };

    const viewModel = buildAccountDetailViewModel(
      makeRow({ provider: 'xai', fileName: 'paid-xai.json' }),
      { xaiQuota }
    );

    expect(viewModel.quota.diagnostics).toContainEqual({
      key: 'xaiOfficialApiHealth',
      labelKey: 'xai_quota.official_api_plan',
      value: 'xai_quota.official_api_health',
      valueKind: 'i18n',
    });
  });

  it('keeps raw secrets and candidate evidence out of the drawer contract', () => {
    const row = makeRow({
      key: 'secret.codex.json',
      selectionKey: 'secret.codex.json\u00000',
      fileName: 'secret.codex.json',
      raw: {
        name: 'secret.codex.json',
        type: 'codex',
        provider: 'codex',
        authIndex: '0',
        account: 'secret@example.com',
        access_token: 'sk-raw-access-secret',
        refresh_token: 'sk-raw-refresh-secret',
        cookie: 'raw-cookie-secret',
        id_token: {
          email: 'secret@example.com',
          token: 'id-token-secret',
        },
      } as AuthFileItem,
    });
    const codexQuota: CodexQuotaState = {
      status: 'success',
      windows: [],
      rateLimitResetCreditsAvailableCount: 2,
      authFileKey: 'secret.codex.json::0',
    };

    const viewModel = buildAccountDetailViewModel(row, {
      codexQuota,
      history: makeHistory(),
      actionCandidates: [
        makeCandidate({
          authFileName: 'secret.codex.json',
          evidence: {
            raw_json: 'evidence-secret',
            fail_body: 'failure-body-secret',
          },
        }),
      ],
    });
    const serialized = JSON.stringify(viewModel);

    expect(viewModel.quota.resetCreditsAvailableCount).toBe(2);
    expect(viewModel.strategy.actionCandidates[0].hasEvidence).toBe(true);
    expect(serialized).not.toContain('sk-raw-access-secret');
    expect(serialized).not.toContain('sk-raw-refresh-secret');
    expect(serialized).not.toContain('raw-cookie-secret');
    expect(serialized).not.toContain('id-token-secret');
    expect(serialized).not.toContain('evidence-secret');
    expect(serialized).not.toContain('failure-body-secret');
  });

  it('preserves unavailable historical cost without losing matched request or token counts', () => {
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({ total_cost: null }),
    });

    expect(viewModel.history).toMatchObject({
      matched: true,
      totalRequests: 12,
      totalTokens: 2400,
      totalCost: null,
    });
  });

  it('keeps overview activity scoped to matched seven-day monitoring data', () => {
    const row = makeRow();
    const viewModel = buildAccountDetailViewModel(row, {
      history: makeHistory({
        total_requests: 99,
        total_tokens: 12345,
        total_cost: 6.78,
      }),
      valueRow: makeMonitoringValue(row),
    });

    expect(viewModel.history?.successRate).toBeCloseTo(83.333, 2);
    expect(viewModel.overview.activity).toMatchObject({
      scope: 'monitoring_7d',
      scopeDays: 7,
      sourceLabelKey: 'accounts.value_source_monitoring',
      hasActivity: true,
    });
    expect(viewModel.overview.activity.metrics).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ key: 'requests', value: 7 }),
        expect.objectContaining({ key: 'tokens', value: 1200 }),
        expect.objectContaining({ key: 'cost', value: 0.42 }),
        expect.objectContaining({
          key: 'lastSeenMs',
          labelKey: 'accounts.detail_overview_activity_last_active',
          value: 1_700_000_000_000,
          valueKind: 'timestamp',
        }),
      ])
    );
    expect(viewModel.overview.activity.metrics).not.toEqual(
      expect.arrayContaining([
        expect.objectContaining({ key: 'requests', value: 99 }),
        expect.objectContaining({ key: 'tokens', value: 12345 }),
        expect.objectContaining({ key: 'cost', value: 6.78 }),
      ])
    );
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.quota_source_cache',
      observedAtMs: null,
    });
  });

  it('uses newer inspection evidence over an older quota-refresh reauth result', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'error',
          error: 'quota refresh failed: HTTP 401',
          fetchedAtMs: 1_700_000_100_000,
          source: 'cache',
        },
        inspection: {
          source: 'server',
          action: 'reauth',
          actionReason: 'monitoring.xai_inspection_reason_auth_invalid',
          actionStatus: 'none',
          statusCode: 401,
          usedPercent: null,
          runId: 1,
          resultId: 1,
          createdAtMs: 1_700_000_200_000,
        },
      })
    );

    expect(viewModel.health.reasonKey).toBe('accounts.health_reason_reauth_inspection');
    expect(viewModel.overview.attention).toMatchObject({
      actionLabelKey: 'accounts.recommend_action_reauth',
      reasonKey: 'accounts.recommend_reason_inspection',
      targetTab: 'diagnostics',
    });
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.detail_overview_basis_inspection',
      observedAtMs: 1_700_000_200_000,
    });
  });

  it('attributes merged header failures to the observed header instead of cached quota', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'ok',
          source: 'cache',
          fetchedAtMs: 1_700_000_100_000,
          observedAtMs: 1_700_000_300_000,
          observedErrorKind: 'rate_limit',
          observedErrorCode: 'usage_limit_reached',
        },
        inspection: {
          source: 'server',
          action: 'disable',
          actionReason: 'monitoring.xai_inspection_reason_spending_limit_disable',
          actionStatus: 'none',
          statusCode: 429,
          usedPercent: null,
          runId: 1,
          resultId: 1,
          createdAtMs: 1_700_000_200_000,
        },
      })
    );

    expect(viewModel.health.reasonKey).toBe('accounts.health_reason_limited_header');
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.quota_source_observed_header',
      observedAtMs: 1_700_000_300_000,
    });
  });

  it('uses the cooldown record and disable time as the overview decision basis', () => {
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      quotaCooldown: {
        authFileName: 'shared.codex.json',
        authIndex: '0',
        recoverAtMs: 1_700_001_000_000,
        createdAtMs: 1_700_000_100_000,
        disabledAtMs: 1_700_000_200_000,
      },
    });

    expect(viewModel.health.reasonKey).toBe('accounts.health_reason_limited_cooldown');
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.detail_overview_basis_cooldown',
      observedAtMs: 1_700_000_200_000,
    });
  });

  it('summarizes mixed Antigravity model groups without marking the credential unavailable', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        quota: {
          status: 'ok',
          remainingPercent: 66,
          usedPercent: 34,
          resetLabel: '2026-07-30T02:00:00Z',
          planType: 'pro',
          source: 'cache',
        },
      }),
      {
        quotaWindows: [
          {
            key: 'gemini:five-hour',
            label: 'Five hour',
            groupLabel: 'Gemini models',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '2026-07-30T02:00:00Z',
            resetAtMs: Date.parse('2026-07-30T02:00:00Z'),
          },
          {
            key: 'claude:five-hour',
            label: 'Five hour',
            groupLabel: 'Claude and GPT models',
            remainingPercent: 82,
            usedPercent: 18,
            resetLabel: '2026-07-30T01:00:00Z',
            resetAtMs: Date.parse('2026-07-30T01:00:00Z'),
          },
          {
            key: 'claude:weekly',
            label: 'Weekly',
            groupLabel: 'Claude and GPT models',
            remainingPercent: 66,
            usedPercent: 34,
            resetLabel: '2026-08-04T02:00:00Z',
            resetAtMs: Date.parse('2026-08-04T02:00:00Z'),
          },
        ],
      }
    );

    expect(viewModel.overview.decision.status).toBe('partial');
    expect(viewModel.overview.capacity).toMatchObject({
      kind: 'group_availability',
      statusLabelKey: 'accounts.health_partial',
      availableGroupCount: 1,
      totalGroupCount: 2,
    });
    expect(viewModel.overview.capacity.fields).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          key: 'overviewLimitedGroups',
          value: 'Gemini models',
        }),
        expect.objectContaining({
          key: 'overviewGroupRecovery',
          value: Date.parse('2026-07-30T02:00:00Z'),
          valueKind: 'quota_reset',
        }),
      ])
    );
  });

  it('uses the conservative recovery window in overview capacity', () => {
    const earlierResetAtMs = Date.parse('2026-07-30T04:00:00Z');
    const laterResetAtMs = Date.parse('2026-07-30T06:00:00Z');
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      quotaWindows: [
        {
          key: 'weekly-base',
          label: 'Weekly base',
          kind: 'weekly',
          remainingPercent: 0,
          usedPercent: 100,
          resetLabel: '2026-07-30T04:00:00Z',
          resetAtMs: earlierResetAtMs,
          resetAccuracy: 'exact',
          modelScope: CODEX_MAIN_SCOPE,
        },
        {
          key: 'weekly-model',
          label: 'Weekly model',
          kind: 'weekly',
          remainingPercent: 0,
          usedPercent: 100,
          resetLabel: '2026-07-30T06:00:00Z',
          resetAtMs: laterResetAtMs,
          resetAccuracy: 'exact',
          modelScope: CODEX_MAIN_SCOPE,
        },
      ],
    });

    expect(viewModel.overview.decision.status).toBe('weekly_exhausted');
    expect(viewModel.overview.capacity.fields).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ key: 'overviewQuotaWindow', value: 'Weekly model' }),
        expect.objectContaining({
          key: 'reset',
          value: laterResetAtMs,
          valueKind: 'quota_reset',
        }),
      ])
    );
  });

  it('does not fall back to a stale summary reset when the limiting window is unknown', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'exhausted',
          remainingPercent: 0,
          usedPercent: 100,
          resetLabel: '2026-07-30T04:00:00Z',
          resetAtMs: Date.parse('2026-07-30T04:00:00Z'),
          resetAccuracy: 'exact',
        },
      }),
      {
        quotaWindows: [
          {
            key: 'weekly-known',
            label: 'Weekly known',
            kind: 'weekly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '2026-07-30T04:00:00Z',
            resetAtMs: Date.parse('2026-07-30T04:00:00Z'),
            resetAccuracy: 'exact',
            modelScope: CODEX_MAIN_SCOPE,
          },
          {
            key: 'weekly-unknown',
            label: 'Weekly unknown',
            kind: 'weekly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '-',
            resetAtMs: null,
            resetAccuracy: 'unknown',
            modelScope: CODEX_MAIN_SCOPE,
          },
        ],
      }
    );

    expect(viewModel.overview.capacity.fields).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ key: 'overviewQuotaWindow', value: 'Weekly unknown' }),
      ])
    );
    expect(viewModel.overview.capacity.fields).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'reset' })])
    );
  });

  it('uses credential update time and prefers a live subscription end time', () => {
    const liveSubscriptionUntil = '2026-08-31T23:59:59Z';
    const liveSubscriptionUntilSeconds = Date.parse(liveSubscriptionUntil) / 1000;
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        createdAtMs: 1_700_000_000_000,
        updatedAtMs: 1_700_100_000_000,
        raw: {
          name: 'shared.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          id_token: {
            plan_type: 'pro',
            chatgpt_subscription_active_until: '2026-09-30T23:59:59Z',
          },
        },
      }),
      {
        codexQuota: {
          status: 'success',
          windows: [],
          planType: 'pro',
          subscriptionActiveUntil: liveSubscriptionUntilSeconds,
        },
      }
    );

    expect(viewModel.overview.credential.fields).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          key: 'updatedAtMs',
          labelKey: 'accounts.detail_updated_at',
          value: 1_700_100_000_000,
        }),
        expect.objectContaining({
          key: 'subscriptionUntilMs',
          labelKey: 'accounts.detail_subscription_until',
          value: Date.parse(liveSubscriptionUntil),
          valueKind: 'quota_reset',
        }),
      ])
    );
    expect(viewModel.overview.credential.fields.map((item) => item.key)).not.toContain(
      'createdAtMs'
    );
    expect(viewModel.overview.credential.targetTab).toBe('config');
  });

  it('falls back to the Codex ID token subscription end time and marks its source', () => {
    const tokenSubscriptionUntil = '2026-09-30T23:59:59Z';
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        raw: {
          name: 'shared.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          id_token: {
            plan_type: 'plus',
            chatgpt_subscription_active_until: tokenSubscriptionUntil,
          },
        },
      }),
      {
        codexQuota: {
          status: 'success',
          windows: [],
          planType: 'plus',
          subscriptionActiveUntil: 'invalid-date',
        },
      }
    );

    expect(viewModel.overview.credential.fields).toContainEqual(
      expect.objectContaining({
        key: 'subscriptionUntilMs',
        labelKey: 'accounts.detail_subscription_until_token',
        value: Date.parse(tokenSubscriptionUntil),
      })
    );
  });

  it('reads subscription end claims from JSON and JWT id_token containers', () => {
    const jsonSubscriptionUntil = '2026-09-30T23:59:59Z';
    const jwtSubscriptionUntil = '2026-10-31T23:59:59Z';
    const jwtPayload = globalThis
      .btoa(
        JSON.stringify({
          plan_type: 'plus',
          chatgpt_subscription_active_until: jwtSubscriptionUntil,
        })
      )
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/g, '');
    const jsonViewModel = buildAccountDetailViewModel(
      makeRow({
        planType: null,
        quota: { planType: null },
        raw: {
          name: 'json-token.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          metadata: {
            id_token: JSON.stringify({
              plan_type: 'plus',
              chatgpt_subscription_active_until: jsonSubscriptionUntil,
            }),
          },
        },
      })
    );
    const jwtViewModel = buildAccountDetailViewModel(
      makeRow({
        planType: null,
        quota: { planType: null },
        raw: {
          name: 'jwt-token.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          attributes: {
            id_token: `e30.${jwtPayload}.signature`,
          },
        },
      })
    );

    expect(jsonViewModel.overview.credential.fields).toContainEqual(
      expect.objectContaining({
        key: 'subscriptionUntilMs',
        labelKey: 'accounts.detail_subscription_until_token',
        value: Date.parse(jsonSubscriptionUntil),
      })
    );
    expect(jwtViewModel.overview.credential.fields).toContainEqual(
      expect.objectContaining({
        key: 'subscriptionUntilMs',
        labelKey: 'accounts.detail_subscription_until_token',
        value: Date.parse(jwtSubscriptionUntil),
      })
    );
  });

  it('does not infer subscription validity from another provider or an invalid token claim', () => {
    const invalidCodex = buildAccountDetailViewModel(
      makeRow({
        raw: {
          name: 'shared.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          id_token: {
            plan_type: 'plus',
            chatgpt_subscription_active_until: 'not-a-date',
          },
        },
      })
    );
    const claude = buildAccountDetailViewModel(
      makeRow({
        provider: 'claude',
        raw: {
          name: 'claude.json',
          type: 'claude',
          provider: 'claude',
          authIndex: '0',
          id_token: {
            chatgpt_subscription_active_until: '2026-09-30T23:59:59Z',
          },
        },
      }),
      {
        codexQuota: {
          status: 'success',
          windows: [],
          subscriptionActiveUntil: '2026-10-31T23:59:59Z',
        },
      }
    );

    expect(invalidCodex.overview.credential.fields.map((item) => item.key)).not.toContain(
      'subscriptionUntilMs'
    );
    expect(claude.overview.credential.fields.map((item) => item.key)).not.toContain(
      'subscriptionUntilMs'
    );
  });

  it('does not present a stale subscription end time for a Free Codex plan', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        planType: 'plus',
        raw: {
          name: 'free.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          id_token: {
            plan_type: 'plus',
            chatgpt_subscription_active_until: '2026-09-30T23:59:59Z',
          },
        },
      }),
      {
        codexQuota: {
          status: 'success',
          windows: [],
          planType: 'FREE',
          subscriptionActiveUntil: '2026-10-31T23:59:59Z',
        },
      }
    );

    expect(viewModel.overview.credential.fields.map((item) => item.key)).not.toContain(
      'subscriptionUntilMs'
    );
  });

  it('drops subscription timestamps outside the JavaScript date range', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        raw: {
          name: 'shared.codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          id_token: {
            plan_type: 'plus',
            chatgpt_subscription_active_until: Number.MAX_VALUE,
          },
        },
      }),
      {
        codexQuota: {
          status: 'success',
          windows: [],
          subscriptionActiveUntil: Number.MAX_VALUE,
        },
      }
    );

    expect(viewModel.overview.credential.fields.map((item) => item.key)).not.toContain(
      'subscriptionUntilMs'
    );
  });

  it('drops unmatched lifetime history instead of presenting it as credential evidence', () => {
    const viewModel = buildAccountDetailViewModel(makeRow(), {
      history: makeHistory({
        matched: false,
        total_requests: 999,
        total_tokens: 99999,
        total_cost: 99,
      }),
    });

    expect(viewModel.history).toBeNull();
    expect(viewModel.overview.activity.scope).toBe('recent_snapshot');
    expect(viewModel.overview.activity.metrics).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ key: 'requests', value: 10 }),
        expect.objectContaining({ key: 'successCalls', value: 9 }),
        expect.objectContaining({ key: 'failureCalls', value: 1 }),
      ])
    );
    expect(viewModel.overview.activity.metrics).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ value: 999 })])
    );
  });

  it('labels recent request data as fallback and omits synthetic cost and token metrics', () => {
    const viewModel = buildAccountDetailViewModel(makeRow());
    const metricKeys = viewModel.overview.activity.metrics.map((metric) => metric.key);

    expect(viewModel.value).toMatchObject({
      source: 'recent',
      requests: 10,
      estimatedCost: null,
    });
    expect(viewModel.overview.activity).toMatchObject({
      scope: 'recent_snapshot',
      scopeDays: null,
      sourceLabelKey: 'accounts.value_source_recent',
    });
    expect(metricKeys).not.toContain('cost');
    expect(metricKeys).not.toContain('tokens');
  });

  it('falls back to the selected credential when monitoring data belongs to another row', () => {
    const row = makeRow();
    const otherRow = makeRow({
      selectionKey: 'shared.codex.json\u00001',
      authIndex: '1',
      accountLabel: 'other@example.com',
    });
    const viewModel = buildAccountDetailViewModel(row, {
      valueRow: makeMonitoringValue(otherRow, { requests: 77 }),
    });

    expect(viewModel.value.source).toBe('recent');
    expect(viewModel.overview.activity.scope).toBe('recent_snapshot');
    expect(viewModel.overview.activity.metrics).toContainEqual(
      expect.objectContaining({ key: 'requests', value: 10 })
    );
  });

  it('exposes explicit missing states without inventing quota or activity evidence', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'unknown',
          remainingPercent: null,
          usedPercent: null,
          resetLabel: '-',
          planType: null,
          source: 'none',
        },
        usage: {
          success: 0,
          failure: 0,
          successRate: null,
          recentRequests: [],
        },
      })
    );

    expect(viewModel.overview.capacity).toMatchObject({
      remainingPercent: null,
      hasData: false,
    });
    expect(viewModel.overview.activity.hasActivity).toBe(false);
    expect(viewModel.overview.decision.observedAtMs).toBeNull();
    expect(viewModel.overview.decision.basisLabelKey).toBe(
      'accounts.detail_overview_basis_credential_state'
    );
  });

  it('aggregates recent status from request buckets and preserves the current status message', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        statusMessage: 'rate_limit_reached',
        updatedAtMs: 1_000,
        raw: { ...makeRow().raw, status_code: 429 },
        quota: {
          status: 'ok',
          remainingPercent: 80,
          usedPercent: 20,
          resetLabel: 'later',
          source: 'cache',
          fetchedAtMs: 500,
        },
        usage: {
          success: 99,
          failure: 1,
          successRate: 99,
          recentRequests: [
            { success: 2, failed: 1 },
            { success: 3, failed: 0 },
          ],
        },
      })
    );

    expect(viewModel.overview.recentStatus).toMatchObject({
      success: 5,
      failure: 1,
      successRate: (5 / 6) * 100,
      statusMessage: 'rate_limit_reached',
    });
    expect(viewModel.overview.decision).toMatchObject({
      basisLabelKey: 'accounts.detail_overview_basis_credential_state',
      observedAtMs: 1_000,
    });
  });

  it('omits neutral or superseded raw status messages from the current overview diagnosis', () => {
    const unavailableQuota = {
      status: 'unknown' as const,
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      source: 'none' as const,
    };
    const currentAuthFailure = buildAccountDetailViewModel(
      makeRow({
        statusMessage: 'unauthorized',
        updatedAtMs: 1_000,
        raw: { ...makeRow().raw, status_code: 401 },
        quota: unavailableQuota,
      })
    );
    const supersededAuthFailure = buildAccountDetailViewModel(
      makeRow({
        statusMessage: 'unauthorized',
        updatedAtMs: 1_000,
        raw: { ...makeRow().raw, status_code: 401 },
        quota: unavailableQuota,
      }),
      {
        history: makeHistory({
          latest_request: { timestamp_ms: 2_000, failed: false },
          recent_requests: [{ timestamp_ms: 2_000, failed: false }],
          last_seen_ms: 2_000,
        }),
      }
    );
    const neutralCancellation = buildAccountDetailViewModel(
      makeRow({
        statusMessage: 'context canceled',
        updatedAtMs: 3_000,
        raw: { ...makeRow().raw, status_code: 499 },
        quota: unavailableQuota,
      })
    );

    expect(currentAuthFailure.overview.recentStatus.statusMessage).toBe('unauthorized');
    expect(supersededAuthFailure.overview.recentStatus.statusMessage).toBe('');
    expect(neutralCancellation.overview.recentStatus.statusMessage).toBe('');
  });

  it('treats a failed cached quota lookup without values or windows as missing capacity data', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        quota: {
          status: 'error',
          remainingPercent: null,
          usedPercent: null,
          resetLabel: '-',
          resetAtMs: null,
          source: 'cache',
          error: 'quota refresh failed',
        },
      })
    );

    expect(viewModel.overview.capacity).toMatchObject({
      hasData: false,
      descriptionKey: 'accounts.detail_overview_capacity_missing_desc',
    });
  });

  it('only adds the attention block when an action is available', () => {
    const row = makeRow();
    const normalViewModel = buildAccountDetailViewModel(row);
    const attentionViewModel = buildAccountDetailViewModel(row, {
      recommendation: {
        row,
        action: 'refresh',
        priority: 'high',
        reasonKey: 'accounts.recommend_reason_low',
      },
    });

    expect(normalViewModel.overview.attention).toBeNull();
    expect(attentionViewModel.overview.attention).toEqual({
      priority: 'high',
      actionLabelKey: 'accounts.recommend_action_refresh',
      reasonKey: 'accounts.recommend_reason_low',
      targetTab: 'quota',
    });
  });
});

describe('published spend-control diagnostics', () => {

  it('shows structured spend-control details without presenting a zero budget as 100% used', () => {
    const resetAtMs = 1_793_491_200_000;
    const row = makeRow({
      quota: {
        spendControlReached: true,
        fetchedAtMs: 2_000,
        spendControlIndividualLimit: {
          source: 'workspace_spend_controls',
          unit: 'credit',
          limit: '0',
          used: '0.0',
          remaining: '0.0',
          usedPercent: 100,
          remainingPercent: 0,
          resetAfterSeconds: 3600,
          resetAtMs: 1_793_491_200_000,
        },
      },
    });

    const viewModel = buildAccountDetailViewModel(row);

    expect(viewModel.quota.diagnostics).toEqual(
      expect.arrayContaining([
        {
          key: 'spendControlSource',
          labelKey: 'accounts.detail_spend_control_source',
          value: 'workspace_spend_controls',
          valueKind: 'text',
        },
        {
          key: 'spendControlUnit',
          labelKey: 'accounts.detail_spend_control_unit',
          value: 'credit',
          valueKind: 'text',
        },
        {
          key: 'spendControlLimit',
          labelKey: 'accounts.detail_spend_control_limit',
          value: '0',
          valueKind: 'text',
        },
        {
          key: 'spendControlUsed',
          labelKey: 'accounts.detail_spend_control_used',
          value: '0.0',
          valueKind: 'text',
        },
        {
          key: 'spendControlRemaining',
          labelKey: 'accounts.detail_spend_control_remaining',
          value: '0.0',
          valueKind: 'text',
        },
        {
          key: 'spendControlResetAt',
          labelKey: 'accounts.detail_spend_control_reset_at',
          value: resetAtMs,
          valueKind: 'timestamp',
        },
      ])
    );
    expect(
      viewModel.quota.diagnostics.find((field) => field.key === 'spendControlUsedPercent')
    ).toBeUndefined();
    expect(
      viewModel.quota.diagnostics.find((field) => field.key === 'spendControlRemainingPercent')
    ).toBeUndefined();
  });

  it('shows usage percentages for an exhausted non-zero spend-control budget', () => {
    const row = makeRow({
      quota: {
        spendControlReached: true,
        fetchedAtMs: 2_000,
        spendControlIndividualLimit: {
          source: 'workspace_spend_controls',
          unit: 'credit',
          limit: '100',
          used: '100',
          remaining: '0',
          usedPercent: 100,
          remainingPercent: 0,
          resetAfterSeconds: 3600,
          resetAtMs: 1_793_491_200_000,
        },
      },
    });

    const viewModel = buildAccountDetailViewModel(row);

    expect(
      viewModel.quota.diagnostics.find((field) => field.key === 'spendControlUsedPercent')
    ).toMatchObject({
      value: 100,
      valueKind: 'percent',
    });
    expect(
      viewModel.quota.diagnostics.find((field) => field.key === 'spendControlRemainingPercent')
    ).toMatchObject({
      value: 0,
      valueKind: 'percent',
    });
  });
});

describe('SIWC overview credential metadata', () => {
  it('includes active, invalid, bound, and unbound SIWC states while omitting stale unbound expiry', () => {
    const expiresIso = '2035-01-01T00:00:00Z';
    const expiredIso = '2020-01-01T00:00:00Z';

    const activeViewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        raw: {
          name: 'codex.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          siwc_bind_supported: true,
          siwc_bound: true,
          use_siwc: true,
          siwc_status: 'valid',
          siwc_expires_at: expiresIso,
        },
      })
    );

    expect(activeViewModel.overview.credential.fields).toEqual(
      expect.arrayContaining([
        {
          key: 'siwcStatus',
          labelKey: 'siwc.detail_status_label',
          value: 'siwc.active',
          valueKind: 'i18n',
        },
        {
          key: 'siwcExpiresAt',
          labelKey: 'siwc.detail_expires_label',
          value: Date.parse(expiresIso),
          valueKind: 'timestamp',
        },
      ])
    );

    const invalidViewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        raw: {
          name: 'codex-invalid.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          siwc_bind_supported: true,
          siwc_bound: true,
          use_siwc: true,
          siwc_status: 'invalid',
          siwc_expires_at: expiredIso,
        },
      })
    );

    expect(invalidViewModel.overview.credential.fields).toEqual(
      expect.arrayContaining([
        {
          key: 'siwcStatus',
          labelKey: 'siwc.detail_status_label',
          value: 'siwc.invalid',
          valueKind: 'i18n',
        },
        {
          key: 'siwcExpiresAt',
          labelKey: 'siwc.detail_expires_label',
          value: Date.parse(expiredIso),
          valueKind: 'timestamp',
        },
      ])
    );

    const boundViewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        raw: {
          name: 'codex-bound.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          siwc_bind_supported: true,
          siwc_bound: true,
          use_siwc: false,
          siwc_expires_at: expiresIso,
        },
      })
    );

    expect(boundViewModel.overview.credential.fields).toEqual(
      expect.arrayContaining([
        {
          key: 'siwcStatus',
          labelKey: 'siwc.detail_status_label',
          value: 'siwc.bound',
          valueKind: 'i18n',
        },
        {
          key: 'siwcExpiresAt',
          labelKey: 'siwc.detail_expires_label',
          value: Date.parse(expiresIso),
          valueKind: 'timestamp',
        },
      ])
    );

    const unboundViewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        raw: {
          name: 'codex-unbound.json',
          type: 'codex',
          provider: 'codex',
          authIndex: '0',
          siwcBindSupported: true,
          siwcBound: false,
          useSiwc: false,
          siwcExpiresAt: expiresIso,
        },
      })
    );

    expect(unboundViewModel.overview.credential.fields).toContainEqual({
      key: 'siwcStatus',
      labelKey: 'siwc.detail_status_label',
      value: 'siwc.unbound',
      valueKind: 'i18n',
    });
    expect(
      unboundViewModel.overview.credential.fields.find((field) => field.key === 'siwcExpiresAt')
    ).toBeUndefined();
  });

  it('omits SIWC metadata when siwc_bind_supported is not enabled', () => {
    const unsupportedCodex = buildAccountDetailViewModel(makeRow({ provider: 'codex' }));
    const claude = buildAccountDetailViewModel(
      makeRow({
        provider: 'claude',
        raw: {
          name: 'claude.json',
          type: 'claude',
          provider: 'claude',
          authIndex: '0',
        },
      })
    );

    expect(unsupportedCodex.overview.credential.fields.map((field) => field.key)).not.toContain(
      'siwcStatus'
    );
    expect(claude.overview.credential.fields.map((field) => field.key)).not.toContain(
      'siwcStatus'
    );
  });
});

describe('pending_absent folding and generalized multi-group overview capacity', () => {
  it('excludes pending_absent and inactive windows from overview selection and summary when active windows exist, falling back only when zero active exist', () => {
    const activeFirst = buildAccountDetailViewModel(
      makeRow({
        provider: 'wb',
        quota: {
          status: 'ok',
          remainingPercent: 75,
          usedPercent: 25,
        },
      }),
      {
        quotaWindows: [
          {
            key: 'daily-active',
            label: 'Daily Active',
            kind: 'daily',
            remainingPercent: 75,
            usedPercent: 25,
            resetLabel: '4h',
            resetAccuracy: 'exact',
            availability: 'active',
          },
          {
            key: 'stale-pending',
            label: 'Legacy Bucket',
            kind: 'weekly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '2d',
            resetAccuracy: 'exact',
            availability: 'pending_absent',
          },
          {
            key: 'stale-inactive',
            label: 'Retired Bucket',
            kind: 'monthly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '10d',
            resetAccuracy: 'exact',
            availability: 'inactive',
          },
        ],
      }
    );

    expect(activeFirst.overview.capacity.kind).toBe('percent');
    expect(activeFirst.overview.capacity.remainingPercent).toBe(75);
    expect(activeFirst.overview.capacity.statusLabelKey).toBe('accounts.quota_status_ok');
    expect(activeFirst.overview.decision.status).toBe('available');
    // Raw windows stay untouched for AccountQuotaTab
    expect(activeFirst.quota.windows.map((w) => w.availability)).toEqual([
      'active',
      'pending_absent',
      'inactive',
    ]);

    const onlyUnavailable = buildAccountDetailViewModel(
      makeRow({
        provider: 'wb',
        quota: {
          status: 'exhausted',
          remainingPercent: 0,
          usedPercent: 100,
        },
      }),
      {
        quotaWindows: [
          {
            key: 'stale-only',
            label: 'Legacy Only',
            kind: 'daily',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '2d',
            resetAccuracy: 'exact',
            availability: 'pending_absent',
          },
        ],
      }
    );

    expect(onlyUnavailable.overview.capacity.remainingPercent).toBe(0);
    expect(onlyUnavailable.overview.capacity.statusLabelKey).toBe('accounts.quota_status_exhausted');
  });

  it('generalizes group_availability aggregation to any multi-group provider with distinct groups while keeping single-group providers in percent mode', () => {
    const multiGroupPlugin = buildAccountDetailViewModel(
      makeRow({
        provider: 'wb',
        quota: {
          status: 'ok',
          remainingPercent: null,
          usedPercent: null,
        },
      }),
      {
        quotaWindows: [
          {
            key: 'chat-daily',
            label: 'Chat',
            groupLabel: 'Chat Tier',
            kind: 'daily',
            remainingPercent: 80,
            usedPercent: 20,
            resetLabel: '3h',
            resetAccuracy: 'exact',
            availability: 'active',
          },
          {
            key: 'agent-weekly',
            label: 'Agent',
            groupLabel: 'Agent Tier',
            kind: 'weekly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '2d',
            resetAccuracy: 'exact',
            availability: 'active',
          },
          {
            key: 'retired-group',
            label: 'Retired',
            groupLabel: 'Retired Tier',
            kind: 'monthly',
            remainingPercent: 0,
            usedPercent: 100,
            resetLabel: '9d',
            resetAccuracy: 'exact',
            availability: 'pending_absent',
          },
        ],
      }
    );

    expect(multiGroupPlugin.overview.capacity).toMatchObject({
      kind: 'group_availability',
      statusLabelKey: 'accounts.health_partial',
      availableGroupCount: 1,
      totalGroupCount: 2,
    });

    const singleGroupPlugin = buildAccountDetailViewModel(
      makeRow({
        provider: 'wb',
        quota: {
          status: 'ok',
          remainingPercent: 60,
          usedPercent: 40,
        },
      }),
      {
        quotaWindows: [
          {
            key: 'w1',
            label: '5h',
            groupLabel: 'Main',
            kind: 'five_hour',
            remainingPercent: 60,
            usedPercent: 40,
            resetLabel: '1h',
            resetAccuracy: 'exact',
          },
          {
            key: 'w2',
            label: 'Weekly',
            groupLabel: 'Main',
            kind: 'weekly',
            remainingPercent: 85,
            usedPercent: 15,
            resetLabel: '4d',
            resetAccuracy: 'exact',
          },
        ],
      }
    );

    expect(singleGroupPlugin.overview.capacity.kind).toBe('percent');
    expect(singleGroupPlugin.overview.capacity.remainingPercent).toBe(60);
  });

  it('derives overview remainingPercent from active merged groups rather than stale row.quota.remainingPercent', () => {
    const viewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'wb',
        quota: {
          status: 'exhausted',
          remainingPercent: 0,
          usedPercent: 100,
        },
      }),
      {
        quotaWindows: [
          {
            key: 'chat-daily',
            label: 'Chat',
            groupLabel: 'Chat Tier',
            kind: 'daily',
            remainingPercent: 65,
            usedPercent: 35,
            resetLabel: '3h',
            resetAccuracy: 'exact',
            availability: 'active',
          },
          {
            key: 'agent-weekly',
            label: 'Agent',
            groupLabel: 'Agent Tier',
            kind: 'weekly',
            remainingPercent: 80,
            usedPercent: 20,
            resetLabel: '2d',
            resetAccuracy: 'exact',
            availability: 'active',
          },
        ],
      }
    );

    expect(viewModel.overview.capacity).toMatchObject({
      kind: 'group_availability',
      statusLabelKey: 'accounts.quota_status_ok',
      remainingPercent: 80,
      availableGroupCount: 2,
      totalGroupCount: 2,
    });
  });

  it('exposes Antigravity validation and appeal action links without overriding validation errors with generic 403 guidance', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';
    const appealUrl = 'https://forms.gle/exampleAppeal123';

    const viewModel = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        tosAppealUrl: appealUrl,
        quota: {
          status: 'error',
          error: 'Verify your account to continue.',
          errorStatus: 403,
          validation: { url: verifyUrl, kind: 'validation' },
        },
      })
    );

    expect(viewModel.quota.actionLink).toEqual({ url: verifyUrl, kind: 'validation' });
    expect(viewModel.overview.decision.actionLink).toEqual({ url: verifyUrl, kind: 'validation' });
    expect(viewModel.overview.recentStatus.actionLink).toEqual({ url: appealUrl, kind: 'appeal' });
    expect(viewModel.quota.diagnostics.find((field) => field.key === 'errorGuidance')).toBeUndefined();
  });

  it('surfaces a 403 VALIDATION_REQUIRED link from statusMessage alone and suppresses stale tosAppealUrl after newer positive evidence', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=status123';
    const appealUrl = 'https://forms.gle/exampleAppeal123';

    const statusOnlyView = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        statusMessage: `HTTP 403 VALIDATION_REQUIRED: Verify your account to continue (${verifyUrl})`,
        updatedAtMs: 1_700_000_000_000,
      })
    );
    expect(statusOnlyView.overview.recentStatus.statusMessage).toContain('VALIDATION_REQUIRED');
    expect(statusOnlyView.overview.recentStatus.actionLink).toEqual({
      url: verifyUrl,
      kind: 'validation',
    });
    expect(statusOnlyView.overview.decision.actionLink).toEqual({
      url: verifyUrl,
      kind: 'validation',
    });

    const recoveredView = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        statusMessage: 'HTTP 403 TOS_VIOLATION',
        tosAppealUrl: appealUrl,
        updatedAtMs: 1_700_000_000_000,
        quota: {
          status: 'ok',
          remainingPercent: 80,
          usedPercent: 20,
          fetchedAtMs: 1_700_000_060_000,
        },
      })
    );
    expect(recoveredView.overview.recentStatus.statusMessage).toBe('');
    expect(recoveredView.overview.recentStatus.actionLink).toBeUndefined();
    expect(recoveredView.overview.decision.actionLink).toBeUndefined();
  });

  it('classifies localized 403 validation errors, gates recovered quota/transient action links, and scopes patterns to Antigravity', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=localized123';

    const localizedQuotaValidation = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        quota: {
          status: 'error',
          error: '请验证账号以继续。',
          errorStatus: 403,
          failedAtMs: 1_700_000_000_000,
          validation: { url: verifyUrl, kind: 'validation' },
        },
      })
    );
    expect(localizedQuotaValidation.overview.decision.status).toBe('reauth');
    expect(localizedQuotaValidation.overview.decision.actionLink).toEqual({
      url: verifyUrl,
      kind: 'validation',
    });

    const recoveredAfterQuotaValidation = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        quota: {
          status: 'error',
          error: 'Verify your account to continue.',
          errorStatus: 403,
          failedAtMs: 1_700_000_000_000,
          validation: { url: verifyUrl, kind: 'validation' },
        },
      }),
      {
        history: {
          row_key: 'antigravity-row',
          account_key: 'antigravity-row',
          matched: true,
          sync_status: 'ready',
          total_requests: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 100,
          total_tokens: 100,
          total_cost: 0,
          first_seen_ms: 1_700_000_120_000,
          last_seen_ms: 1_700_000_120_000,
          latest_request: {
            timestamp_ms: 1_700_000_120_000,
            failed: false,
          },
        },
      }
    );
    expect(recoveredAfterQuotaValidation.overview.decision.status).toBe('available');
    expect(recoveredAfterQuotaValidation.overview.decision.actionLink).toBeUndefined();
    expect(recoveredAfterQuotaValidation.quota.actionLink).toBeUndefined();
    expect(recoveredAfterQuotaValidation.quota.error).toBeUndefined();
    expect(recoveredAfterQuotaValidation.quota.validation).toBeUndefined();

    const recoveredTransientStatus = buildAccountDetailViewModel(
      makeRow({
        provider: 'antigravity',
        statusMessage: `HTTP 503 upstream: {"validation_url":"${verifyUrl}"}`,
        updatedAtMs: 1_700_000_000_000,
      }),
      {
        history: {
          row_key: 'antigravity-row',
          account_key: 'antigravity-row',
          matched: true,
          sync_status: 'ready',
          total_requests: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 100,
          total_tokens: 100,
          total_cost: 0,
          first_seen_ms: 1_700_000_120_000,
          last_seen_ms: 1_700_000_120_000,
          latest_request: {
            timestamp_ms: 1_700_000_120_000,
            failed: false,
          },
        },
      }
    );
    expect(recoveredTransientStatus.overview.recentStatus.statusMessage).toContain('HTTP 503');
    expect(recoveredTransientStatus.overview.recentStatus.actionLink).toBeUndefined();

    const nonAntigravity400 = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        statusMessage: 'HTTP 400 VALIDATION_REQUIRED: invalid input field',
      })
    );
    expect(nonAntigravity400.overview.decision.status).not.toBe('reauth');
  });

  it('exposes accountingCycle, forecastSegment, forecastRemaining, forecastObservedAtMs, and coverageIncomplete on AccountDetailQuotaWindow', () => {
    const row = makeRow({ provider: 'claude' });
    const startMs = Date.parse('2026-12-20T00:00:00Z');
    const refillAtMs = Date.parse('2026-12-22T00:00:00Z');
    const obsMs = Date.parse('2026-12-22T01:00:00Z');
    const nowMs = Date.parse('2026-12-22T02:00:00Z');
    const endMs = Date.parse('2026-12-27T00:00:00Z');
    const accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: refillAtMs,
    };
    const forecastSegment = {
      startMs: refillAtMs,
      baselineObservedAtMs: refillAtMs,
      baselineUsedPercent: 5,
      observedAtMs: obsMs,
      usedPercent: 25,
      transitionKind: 'quota_refill' as const,
      eligible: true,
    };
    const windowUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
        makeWindowUsage({
          row_key: row.selectionKey,
          window_key: 'seven-day',
          from_ms: startMs,
          to_ms: nowMs,
          total_requests: 100,
          total_tokens: 1_000_000,
          total_cost: 10,
          last_seen_ms: obsMs,
        }),
      ],
      [
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current', undefined, 'observed'),
        makeWindowUsage({
          row_key: row.selectionKey,
          window_key: 'seven-day',
          from_ms: startMs,
          to_ms: obsMs + 1,
          total_requests: 100,
          total_tokens: 1_000_000,
          total_cost: 10,
          last_seen_ms: obsMs,
        }),
      ],
      [
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current', undefined, 'segment'),
        makeWindowUsage({
          row_key: row.selectionKey,
          window_key: 'seven-day',
          from_ms: refillAtMs + 1,
          to_ms: obsMs + 1,
          total_requests: 20,
          total_tokens: 200_000,
          total_cost: 2,
          last_seen_ms: obsMs,
        }),
      ],
    ]);

    const viewModel = buildAccountDetailViewModel(row, {
      quotaWindows: [
        makeForecastWindow({
          key: 'seven-day',
          providerWindowId: 'seven-day',
          usedPercent: 25,
          remainingPercent: 75,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          cycleStartMs: refillAtMs,
          cycleEndMs: endMs,
          resetAtMs: endMs,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: endMs,
            actualStartMs: refillAtMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          accountingCycle,
          forecastSegment,
        }),
      ],
      windowUsageByKey,
    });

    const detailWindow = viewModel.quota.windows[0];
    expect(detailWindow.accountingCycle).toEqual(accountingCycle);
    expect(detailWindow.forecastSegment).toEqual(forecastSegment);
    expect(detailWindow.forecastState).toBe('ready');
    expect(detailWindow.forecastObservedAtMs).toBe(obsMs);
    expect(detailWindow.forecast).toEqual({
      requests: 175,
      tokens: 1_750_000,
      cost: 17.5,
      basis: 'segment_delta',
    });
    expect(detailWindow.forecastRemaining).toEqual({
      requests: 75,
      tokens: 750_000,
      cost: 7.5,
    });

    // coverage_incomplete propagates to currentUsage and suppresses forecast.
    const incompleteMap = new Map(windowUsageByKey);
    const currentKey = accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current');
    incompleteMap.set(currentKey, {
      ...incompleteMap.get(currentKey)!,
      coverage_incomplete: true,
    });
    const incompleteWindow = buildAccountDetailViewModel(row, {
      quotaWindows: [
        makeForecastWindow({
          key: 'seven-day',
          providerWindowId: 'seven-day',
          usedPercent: 25,
          remainingPercent: 75,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          cycleStartMs: refillAtMs,
          cycleEndMs: endMs,
          resetAtMs: endMs,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: endMs,
            actualStartMs: refillAtMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          accountingCycle,
          forecastSegment,
        }),
      ],
      windowUsageByKey: incompleteMap,
    }).quota.windows[0];
    expect(incompleteWindow.currentUsage?.coverageIncomplete).toBe(true);
    expect(incompleteWindow.forecast).toBeNull();
    expect(incompleteWindow.forecastRemaining).toBeNull();
    expect(incompleteWindow.forecastObservedAtMs).toBeNull();
  });

  it('surfaces history_only previous usage through the snapshot->target->detail consumer pipeline, blocks forecast fallback, and drops it after revocation', () => {
    const row = makeRow({
      fileName: 'claude-linked.json',
      provider: 'claude',
      accountLabel: 'linked@example.com',
    });
    const startMs = Date.parse('2026-12-20T00:00:00Z');
    const endMs = Date.parse('2026-12-27T00:00:00Z');
    const histStartMs = Date.parse('2026-12-13T00:00:00Z');
    const histEndMs = Date.parse('2026-12-20T00:00:00Z');
    const obsMs = Date.parse('2026-12-20T02:00:00Z');
    const nowMs = Date.parse('2026-12-20T03:00:00Z');

    const baseSnapshot: AccountQuotaSnapshotWindow = {
      provider_window_id: 'seven-day',
      window_kind: 'weekly',
      window_mode: 'fixed',
      model_scope_kind: 'all',
      source: 'api_query',
      observed_at_ms: obsMs,
      boundary_accuracy: 'exact',
      cycle_start_ms: startMs,
      cycle_end_ms: endMs,
      duration_seconds: 7 * 24 * 3600,
      used_percent: 0,
      remaining_percent: 100,
      stale: false,
      availability: 'active',
      current_cycle: {
        id: 2,
        activation_id: 1,
        state: 'active',
        scheduled_start_ms: startMs,
        scheduled_end_ms: endMs,
        actual_start_ms: startMs,
        duration_seconds: 7 * 24 * 3600,
        boundary_accuracy: 'exact',
        forecast_eligible: true,
      },
      accounting_cycle: {
        start_ms: startMs,
        end_ms: endMs,
        refill_count: 0,
        complete: true,
      },
      forecast_segment: {
        start_ms: startMs,
        baseline_observed_at_ms: startMs,
        baseline_used_percent: 0,
        observed_at_ms: obsMs,
        used_percent: 0,
        transition_kind: 'scheduled',
        eligible: true,
      },
    };
    const linkedSnapshot: AccountQuotaSnapshotWindow = {
      ...baseSnapshot,
      previous_cycle: {
        id: 1,
        activation_id: 9,
        state: 'closed',
        scheduled_start_ms: histStartMs,
        scheduled_end_ms: histEndMs,
        actual_start_ms: histStartMs,
        actual_end_ms: histEndMs,
        duration_seconds: 7 * 24 * 3600,
        boundary_accuracy: 'exact',
        end_reason: 'early_reset',
        forecast_eligible: false,
        history_only: true,
      },
    };

    const [linkedDef] = mergeAccountQuotaSnapshotWindows([], [linkedSnapshot], {
      provider: 'claude',
    });
    const linkedTargets = buildAccountWindowUsageTargetEntries(
      [row],
      new Map([[row.selectionKey, [linkedDef]]]),
      nowMs
    );
    const linkedPrevTarget = linkedTargets.find((entry) => entry.period === 'previous');
    expect(linkedPrevTarget?.target.from_ms).toBe(histStartMs);
    expect(linkedPrevTarget?.target.to_ms).toBe(histEndMs);

    const linkedUsageItems: MonitoringAccountWindowUsageItem[] = linkedTargets.map((entry) =>
      makeWindowUsage({
        request_key: entry.requestKey,
        row_key: row.selectionKey,
        window_key: entry.windowKey,
        provider_window_id: entry.providerWindowId,
        period: entry.period,
        from_ms: entry.target.from_ms,
        to_ms: entry.target.to_ms,
        total_requests: entry.period === 'previous' ? 240 : 0,
        total_tokens: entry.period === 'previous' ? 2_400_000 : 0,
        total_cost: entry.period === 'previous' ? 24 : 0,
        last_seen_ms: entry.period === 'previous' ? histEndMs - 1_000 : null,
      })
    );
    const linkedUsageByKey = filterAccountWindowUsageByTargetRanges(
      linkedTargets,
      buildAccountWindowUsageByKey(linkedTargets, linkedUsageItems)
    );
    const toDetailWindowInput = (
      def: typeof linkedDef
    ): AccountDetailQuotaWindowInput => ({
      ...def.display,
      key: def.key,
      providerWindowId: def.providerWindowId,
      fromMs: def.cycleStartMs,
      toMs: def.cycleEndMs,
      observationSource: def.observationSource,
      observedAtMs: def.observedAtMs,
      quotaProgressObservedAtMs: def.quotaProgressObservedAtMs,
      windowMode: def.windowMode,
      cycleStartMs: def.cycleStartMs,
      cycleEndMs: def.cycleEndMs,
      limitWindowSeconds: def.durationSeconds,
      modelScope: def.modelScope,
      boundaryAccuracy: def.boundaryAccuracy,
      stale: def.stale,
      availability: def.availability,
      currentCycle: def.currentCycle,
      previousCycle: def.previousCycle,
      accountingCycle: def.accountingCycle,
      forecastSegment: def.forecastSegment,
    });

    const linkedDetailWindow = buildAccountDetailViewModel(row, {
      quotaWindows: [toDetailWindowInput(linkedDef)],
      windowUsageByKey: linkedUsageByKey,
    }).quota.windows[0];
    expect(linkedDetailWindow.previousUsage).toMatchObject({
      fromMs: histStartMs,
      toMs: histEndMs,
      totalRequests: 240,
      totalTokens: 2_400_000,
      totalCost: 24,
    });
    expect(linkedDetailWindow.forecast).toBeNull();
    expect(linkedDetailWindow.forecastState).toBe('insufficient_evidence');

    // Revoke link: snapshot omits previous_cycle even at the same observed_at_ms.
    const [revokedDef] = mergeAccountQuotaSnapshotWindows([linkedDef], [baseSnapshot], {
      provider: 'claude',
    });
    expect(revokedDef.previousCycle).toBeNull();
    const revokedTargets = buildAccountWindowUsageTargetEntries(
      [row],
      new Map([[row.selectionKey, [revokedDef]]]),
      nowMs
    );
    expect(revokedTargets.some((entry) => entry.period === 'previous')).toBe(false);

    const revokedFilteredUsage = filterAccountWindowUsageByTargetRanges(
      revokedTargets,
      linkedUsageByKey
    );
    const revokedDetailWindow = buildAccountDetailViewModel(row, {
      quotaWindows: [toDetailWindowInput(revokedDef)],
      windowUsageByKey: revokedFilteredUsage,
    }).quota.windows[0];
    expect(revokedDetailWindow.previousUsage).toBeNull();
    expect(revokedDetailWindow.forecast).toBeNull();

    // Even with an unfiltered stale cache map, revoked previous usage must stay hidden.
    const revokedStaleCacheDetailWindow = buildAccountDetailViewModel(row, {
      quotaWindows: [toDetailWindowInput(revokedDef)],
      windowUsageByKey: linkedUsageByKey,
    }).quota.windows[0];
    expect(revokedStaleCacheDetailWindow.previousUsage).toBeNull();
    expect(revokedStaleCacheDetailWindow.forecast).toBeNull();
  });

  it('hides dated quota-refresh auth errors superseded by authenticationAtMs in the detail quota tab while keeping undated 401 and quota 429 errors visible', () => {
    const stale401Detail = buildAccountDetailViewModel(
      makeRow({
        authenticationAtMs: 5_000,
        quota: {
          status: 'error',
          error: 'HTTP 401 token_revoked',
          errorStatus: 401,
          failedAtMs: 4_000,
        },
      })
    );
    expect(stale401Detail.quota.error).toBeUndefined();
    expect(stale401Detail.quota.errorStatus).toBeUndefined();

    const undated401Detail = buildAccountDetailViewModel(
      makeRow({
        authenticationAtMs: 5_000,
        quota: {
          status: 'error',
          error: 'HTTP 401 unauthorized',
          errorStatus: 401,
          failedAtMs: undefined,
        },
      })
    );
    expect(undated401Detail.quota.error).toBe('HTTP 401 unauthorized');
    expect(undated401Detail.quota.errorStatus).toBe(401);

    const quota429Detail = buildAccountDetailViewModel(
      makeRow({
        authenticationAtMs: 5_000,
        quota: {
          status: 'error',
          error: 'HTTP 429 quota_exceeded',
          errorStatus: 429,
          failedAtMs: 4_000,
        },
      })
    );
    expect(quota429Detail.quota.error).toBe('HTTP 429 quota_exceeded');
    expect(quota429Detail.quota.errorStatus).toBe(429);
  });

  it('matches list availability and observation basis in detail overview for fresh persisted response_header snapshots when row quota is unknown', () => {
    const observedAtMs = Date.parse('2026-12-31T04:10:00Z');
    const detail = buildAccountDetailViewModel(
      makeRow({
        provider: 'codex',
        authenticationAtMs: 0,
        availabilityBoundaryAtMs: 0,
        quota: {
          status: 'unknown',
          remainingPercent: null,
          usedPercent: null,
          resetLabel: '-',
          resetAtMs: null,
          resetAccuracy: 'unknown',
          planType: 'pro',
          source: 'none',
        },
      }),
      {
        quotaWindows: [
          {
            key: 'weekly',
            label: 'Weekly',
            kind: 'weekly',
            remainingPercent: 90,
            usedPercent: 10,
            resetLabel: '5d',
            resetAtMs: null,
            resetAccuracy: 'exact',
            modelScope: { kind: 'family', key: 'codex_main', complete: true },
            observationSource: 'response_header',
            observedAtMs,
            quotaObservedAtMs: observedAtMs,
            quotaProgressObservedAtMs: observedAtMs,
            stale: false,
            availability: 'active',
          },
        ],
      }
    );

    expect(detail.overview.decision.status).toBe('available');
    expect(detail.overview.decision.basisLabelKey).toBe('accounts.quota_source_observed_header');
    expect(detail.overview.decision.observedAtMs).toBe(observedAtMs);
    expect(detail.overview.capacity.remainingPercent).toBe(90);
    expect(detail.overview.capacity.statusLabelKey).toBe('accounts.quota_status_ok');
    expect(detail.overview.capacity.hasData).toBe(true);
    expect(
      detail.overview.capacity.fields.find((item) => item.key === 'source')?.value
    ).toBe('accounts.quota_source_observed_header');
    expect(
      detail.overview.capacity.fields.find((item) => item.key === 'overviewQuotaObservedAt')?.value
    ).toBe(observedAtMs);
  });
});
