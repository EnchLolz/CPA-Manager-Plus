import { describe, expect, it } from 'vitest';
import type { TFunction } from 'i18next';
import type {
  AuthFileItem,
  CodexQuotaState,
  CredentialScopedQuotaState,
  XaiBillingSummary,
} from '@/types';
import type { MonitoringAccountWindowUsageItem } from '@/services/api';
import type { AccountQuotaSnapshotWindow } from '@/services/api/usageService';
import { buildAccountRows, type AccountQuotaStores } from './accountRows';
import {
  buildAccountQuotaDisplayWindow,
  buildAccountQuotaDisplayWindows,
  buildGenericQuotaDisplayWindows,
  getAccountQuotaSemanticGroup,
  getQuotaWindowShortLabel,
  isIntervalAccountQuotaWindow,
  isModelScopedAccountQuotaWindow,
  isStandardAccountQuotaListWindow,
  parseQuotaResetLabelMs,
  type TranslateQuotaWindowLabel,
} from './accountQuotaDisplayWindows';
import {
  getQuotaWindowReadableLabel,
  selectAccountQuotaMainListWindows,
} from './accountsPagePresentation';
import {
  buildQuotaCredentialIdentity,
  getQuotaCredentialStoreKey,
} from '@/utils/quota/credentialScope';
import { parseGenericQuotaResponse } from '@/utils/quota';
import { buildAccountDetailViewModel } from './accountDetailViewModel';
import { buildAccountListItem } from './accountListPresentation';
import { buildAccountRecommendation } from './quotaRecommendations';
import { buildAccountQuotaWindowDefinitions } from './accountQuotaWindowDefinitions';
import { accountWindowUsageRequestKey } from './accountWindowUsageRows';

const emptyStores = (): AccountQuotaStores => ({
  antigravityQuota: {},
  claudeQuota: {},
  codexQuota: {},
  kimiQuota: {},
  xaiQuota: {},
});

const t = ((key: string, options?: Record<string, string | number>) => {
  const translations: Record<string, string> = {
    'antigravity_quota.group_gemini_models': 'Gemini models',
    'antigravity_quota.daily_limit': 'Daily limit',
    'claude_quota.extra_usage_label': 'Extra Usage',
    'claude_quota.five_hour': '5-hour limit',
    'claude_quota.seven_day': '7-day limit',
    'kimi_quota.reset_hint': `resets in ${options?.hint ?? ''}`,
    'kimi_quota.weekly_limit': 'Weekly limit',
    'xai_quota.weekly_credits': 'Weekly credits',
    'xai_quota.monthly_credits': 'Monthly credits',
    'xai_quota.pay_as_you_go_label': 'Pay-as-you-go',
    'xai_quota.usage_amount': `${options?.remaining ?? '--'} / ${options?.limit ?? '--'} remaining`,
    'accounts.col_quota': 'Quota',
  };
  return translations[key] ?? key;
}) as TFunction;

const translateQuotaWindowLabel: TranslateQuotaWindowLabel = (label, labelKey, labelParams) =>
  labelKey ? t(labelKey, labelParams) : (label ?? 'Quota');

const buildRow = (file: AuthFileItem, stores: AccountQuotaStores = emptyStores()) => {
  const records = [
    stores.antigravityQuota,
    stores.claudeQuota,
    stores.codexQuota,
    stores.kimiQuota,
    stores.xaiQuota,
  ] as Array<Record<string, CredentialScopedQuotaState>>;
  records.forEach((record) => {
    const legacy = record[file.name];
    if (!legacy) return;
    const identity = buildQuotaCredentialIdentity(file);
    const storeKey = legacy.authFileKey || getQuotaCredentialStoreKey(file);
    record[storeKey] = { ...legacy, ...identity, authFileKey: storeKey };
  });
  return buildAccountRows([file], stores)[0];
};

const makeXaiBilling = (overrides: Partial<XaiBillingSummary> = {}): XaiBillingSummary => ({
  periodType: 'weekly',
  usagePercent: null,
  productUsage: [],
  monthlyLimitCents: null,
  usedCents: null,
  includedUsedCents: null,
  onDemandCapCents: null,
  onDemandUsedCents: null,
  onDemandUsedPercent: null,
  usedPercent: null,
  ...overrides,
});

const buildXaiObservedWindows = (billing: XaiBillingSummary, planType?: string) => {
  const stores = emptyStores();
  const file = { name: 'xai-observed.json', type: 'xai', authIndex: '1', planType } as AuthFileItem;
  stores.xaiQuota[file.name] = { status: 'success', billing };
  const row = buildRow(file, stores);
  return {
    row,
    stores,
    windows: buildAccountQuotaDisplayWindows(row, { stores, translateQuotaWindowLabel, t }),
  };
};

describe('accountQuotaDisplayWindows', () => {
  describe('quota window classification', () => {
    it.each(['fixed', 'calendar', 'rolling'] as const)(
      'classifies an account-wide %s window as standard quota',
      (windowMode) => {
        const window = {
          windowMode,
          source: 'claude' as const,
          modelScope: { kind: 'all' as const, complete: true },
        };

        expect(isIntervalAccountQuotaWindow(window)).toBe(true);
        expect(isModelScopedAccountQuotaWindow(window)).toBe(false);
        expect(isStandardAccountQuotaListWindow(window)).toBe(true);
      }
    );

    it.each([
      { kind: 'models' as const, models: ['gemini-3-pro'], complete: true },
      { kind: 'family' as const, key: 'gemini', complete: true },
    ])('classifies an explicitly model-scoped fixed window as model quota', (modelScope) => {
      const window = { windowMode: 'fixed' as const, source: 'antigravity' as const, modelScope };

      expect(isIntervalAccountQuotaWindow(window)).toBe(true);
      expect(isModelScopedAccountQuotaWindow(window)).toBe(true);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('keeps the complete Codex main family in standard quota', () => {
      const window = {
        windowMode: 'fixed' as const,
        source: 'codex' as const,
        modelScope: { kind: 'family' as const, key: 'codex_main', complete: true },
      };

      expect(isModelScopedAccountQuotaWindow(window)).toBe(false);
      expect(isStandardAccountQuotaListWindow(window)).toBe(true);
    });

    it.each([
      { kind: 'billing' as const, windowMode: 'non_window' as const },
      { kind: 'payg' as const, windowMode: 'non_window' as const },
      { kind: 'product' as const, windowMode: 'non_window' as const },
      { kind: 'unknown' as const, windowMode: 'unknown' as const },
    ])('does not classify a $kind $windowMode item as standard quota', ({ kind, windowMode }) => {
      const window = {
        kind,
        windowMode,
        source: 'xai' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(isIntervalAccountQuotaWindow(window)).toBe(false);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('keeps a fixed billing interval out of the list while retaining interval semantics', () => {
      const window = {
        kind: 'billing' as const,
        windowMode: 'fixed' as const,
        source: 'xai' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(isIntervalAccountQuotaWindow(window)).toBe(true);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('fails closed when a provider reports an incomplete account-wide scope', () => {
      const window = {
        windowMode: 'fixed' as const,
        source: 'antigravity' as const,
        modelScope: { kind: 'all' as const, complete: false },
      };

      expect(isModelScopedAccountQuotaWindow(window)).toBe(true);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('classifies unknown-boundary weekly account-wide window as standard semantic group while failing closed for intervals', () => {
      const window = {
        kind: 'weekly' as const,
        windowMode: 'unknown' as const,
        source: 'kimi' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(getAccountQuotaSemanticGroup(window)).toBe('standard');
      expect(isIntervalAccountQuotaWindow(window)).toBe(false);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('classifies unknown-boundary weekly model-scoped window as model semantic group', () => {
      const window = {
        kind: 'weekly' as const,
        windowMode: 'unknown' as const,
        source: 'codex' as const,
        modelScope: { kind: 'models' as const, models: ['gpt-5'], complete: true },
      };

      expect(getAccountQuotaSemanticGroup(window)).toBe('model');
    });

    it('classifies an explicit unknown fixed account-wide interval as standard quota', () => {
      const window = {
        kind: 'unknown' as const,
        windowMode: 'fixed' as const,
        source: 'antigravity' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(isIntervalAccountQuotaWindow(window)).toBe(true);
      expect(getAccountQuotaSemanticGroup(window)).toBe('standard');
      expect(isStandardAccountQuotaListWindow(window)).toBe(true);
    });

    it('classifies an explicit unknown fixed model-scoped interval as model quota', () => {
      const window = {
        kind: 'unknown' as const,
        windowMode: 'fixed' as const,
        source: 'antigravity' as const,
        modelScope: { kind: 'family' as const, key: 'gemini', complete: true },
      };

      expect(isIntervalAccountQuotaWindow(window)).toBe(true);
      expect(getAccountQuotaSemanticGroup(window)).toBe('model');
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('keeps an explicit unknown kind without a reliable interval as other quota', () => {
      const window = {
        kind: 'unknown' as const,
        windowMode: 'unknown' as const,
        source: 'antigravity' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(isIntervalAccountQuotaWindow(window)).toBe(false);
      expect(getAccountQuotaSemanticGroup(window)).toBe('other');
    });

    it('classifies fixed billing window as other semantic group without entering standard quota', () => {
      const window = {
        kind: 'billing' as const,
        windowMode: 'fixed' as const,
        source: 'xai' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(getAccountQuotaSemanticGroup(window)).toBe('other');
      expect(isIntervalAccountQuotaWindow(window)).toBe(true);
      expect(isStandardAccountQuotaListWindow(window)).toBe(false);
    });

    it('retains backward compatibility by classifying undefined kind with fixed interval as standard semantic group', () => {
      const window = {
        windowMode: 'fixed' as const,
        source: 'kimi' as const,
        modelScope: { kind: 'all' as const, complete: true },
      };

      expect(getAccountQuotaSemanticGroup(window)).toBe('standard');
    });
  });

  it('rolls legacy yearless reset labels into the next calendar year', () => {
    const nowMs = new Date(2026, 11, 31, 23, 0, 0, 0).getTime();

    expect(parseQuotaResetLabelMs('01/01 01:30', nowMs)).toBe(
      new Date(2027, 0, 1, 1, 30, 0, 0).getTime()
    );
    expect(parseQuotaResetLabelMs('02/31 10:00', nowMs)).toBeNull();
  });

  it('parses ambiguous legacy reset labels using the formatter locale order', () => {
    const nowMs = new Date(2026, 0, 1, 0, 0, 0, 0).getTime();

    expect(parseQuotaResetLabelMs('04/05, 10:30', nowMs, 'en-US')).toBe(
      new Date(2026, 3, 5, 10, 30, 0, 0).getTime()
    );
    expect(parseQuotaResetLabelMs('04/05, 10:30', nowMs, 'en-GB')).toBe(
      new Date(2026, 4, 4, 10, 30, 0, 0).getTime()
    );
    expect(parseQuotaResetLabelMs('04.05., 10:30', nowMs, 'ru-RU')).toBe(
      new Date(2026, 4, 4, 10, 30, 0, 0).getTime()
    );
  });

  it('rejects numeric reset labels outside the JavaScript date range', () => {
    expect(parseQuotaResetLabelMs(String(Number.MAX_VALUE))).toBeNull();
  });

  it('rejects an invalid normalized reset timestamp and falls back to a parseable label', () => {
    const nowMs = new Date(2026, 11, 31, 23, 0, 0, 0).getTime();
    const window = buildAccountQuotaDisplayWindow({
      key: 'legacy',
      label: 'Legacy window',
      remainingPercent: 50,
      usedPercent: 50,
      resetLabel: '01/01 01:30',
      resetAtMs: Number.MAX_VALUE,
      resetAccuracy: 'exact',
      nowMs,
    });

    expect(window.resetAtMs).toBe(new Date(2027, 0, 1, 1, 30, 0, 0).getTime());
    expect(window.resetAccuracy).toBe('unknown');
  });

  it.each(['claude', 'antigravity', 'kimi', 'xai'] as const)(
    'keeps observedAt compatibility for %s when progress provenance is absent',
    (source) => {
      const window = buildAccountQuotaDisplayWindow({
        key: `${source}-window`,
        label: 'Quota',
        remainingPercent: 60,
        usedPercent: 40,
        resetLabel: '-',
        source,
        observedAtMs: 2_000,
      });

      expect(window.quotaProgressObservedAtMs).toBe(2_000);
    }
  );

  it('keeps Codex explicit unknown progress provenance from falling back to observedAt', () => {
    const window = buildAccountQuotaDisplayWindow({
      key: 'five-hour',
      label: '5H',
      remainingPercent: 40,
      usedPercent: 60,
      resetLabel: '-',
      source: 'codex',
      observedAtMs: 2_000,
      quotaProgressObservedAtMs: null,
    });

    expect(window.quotaProgressObservedAtMs).toBeNull();
  });

  it('falls back to observedAt for legacy Codex windows without explicit provenance', () => {
    const window = buildAccountQuotaDisplayWindow({
      key: 'five-hour',
      label: '5H',
      remainingPercent: 40,
      usedPercent: 60,
      resetLabel: '-',
      source: 'codex',
      observedAtMs: 2_000,
    });

    expect(window.quotaProgressObservedAtMs).toBe(2_000);
  });

  it('uses auth-index scoped Codex quota and preserves request window ranges', () => {
    const resetAtMs = Date.parse('2026-07-09T14:00:00Z');
    const quota: CodexQuotaState = {
      status: 'success',
      windows: [
        {
          id: 'primary',
          label: 'Primary',
          usedPercent: 75,
          resetLabel: '2026-07-09T14:00:00Z',
          resetAtMs,
          resetAccuracy: 'exact',
          limitWindowSeconds: 18_000,
        },
      ],
    };
    const row = buildRow({ name: 'shared.codex.json', type: 'codex', authIndex: '1' });

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores: emptyStores(),
      getDisplayCodexQuota: () => quota,
      translateQuotaWindowLabel,
      t,
      nowMs: Date.parse('2026-07-09T12:00:00Z'),
    });

    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      key: 'primary',
      kind: 'five_hour',
      remainingPercent: 25,
      usedPercent: 75,
      resetAtMs,
      resetAccuracy: 'exact',
      limitWindowSeconds: 18_000,
      source: 'codex',
    });
    expect(windows[0].fromMs).toBe(Date.parse('2026-07-09T09:00:00Z'));
    expect(windows[0].toMs).toBe(Date.parse('2026-07-09T12:00:00Z'));
    expect(getQuotaWindowShortLabel(windows[0])).toBe('5H');
  });

  it('maps Claude quota windows through translated labels', () => {
    const stores = {
      ...emptyStores(),
      claudeQuota: {
        'claude.json': {
          status: 'success',
          fetchedAtMs: 2_000,
          windows: [
            {
              id: 'seven_day',
              label: 'Weekly',
              labelKey: 'kimi_quota.weekly_limit',
              usedPercent: 40,
              resetLabel: '07/10, 12:00',
              resetAtMs: Date.parse('2026-07-10T12:00:00Z'),
              resetAccuracy: 'exact',
              limitWindowSeconds: 7 * 24 * 60 * 60,
              modelScope: { kind: 'all', complete: true },
            },
          ],
          extraUsage: {
            is_enabled: true,
            used_credits: 150,
            monthly_limit: 500,
            utilization: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'claude.json', type: 'claude' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(2);
    expect(windows[0]).toMatchObject({
      key: 'seven_day',
      label: 'Weekly limit',
      kind: 'weekly',
      remainingPercent: 60,
      resetAtMs: Date.parse('2026-07-10T12:00:00Z'),
      resetAccuracy: 'exact',
      limitWindowSeconds: 7 * 24 * 60 * 60,
      modelScope: { kind: 'all', complete: true },
      source: 'claude',
    });
    expect(windows[1]).toMatchObject({
      key: 'extra-usage',
      label: 'Extra Usage',
      kind: 'billing',
      remainingPercent: 70,
      usedPercent: 30,
      amountLabel: '$1.50 / $5.00',
      source: 'claude',
      observedAtMs: 2_000,
      quotaProgressObservedAtMs: 2_000,
    });
    expect(getAccountQuotaSemanticGroup(windows[1])).toBe('other');
  });

  it('flattens Antigravity groups while retaining group and bucket metadata', () => {
    const stores = {
      ...emptyStores(),
      antigravityQuota: {
        'ag.json': {
          status: 'success',
          groups: [
            {
              id: 'gemini',
              label: 'Gemini models',
              models: ['gemini-3-pro'],
              description: 'models within this group: gemini-3-pro',
              buckets: [
                {
                  id: 'daily',
                  label: 'Daily limit',
                  window: 'daily',
                  remainingFraction: 0.42,
                  resetTime: '2026-07-10T00:00:00Z',
                  description: 'Daily model quota',
                },
                {
                  id: 'month-end-five-hour',
                  label: '5 Hour Limit',
                  window: '5h',
                  remainingFraction: 0.52,
                  resetTime: '2026-07-09T10:00:00Z',
                },
              ],
            },
            {
              id: 'claude-gpt',
              label: 'Claude and GPT models',
              buckets: [
                {
                  id: 'weekly',
                  label: 'Weekly limit',
                  window: 'weekly',
                  remainingFraction: 0.65,
                  resetTime: '2026-07-15T00:00:00Z',
                },
              ],
            },
          ],
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'ag.json', type: 'antigravity' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(3);
    expect(windows[0]).toMatchObject({
      key: 'gemini:daily',
      label: 'Daily limit',
      kind: 'daily',
      remainingPercent: 42,
      usedPercent: 58,
      groupLabel: 'Gemini models',
      description: 'Daily model quota',
      resetAtMs: Date.parse('2026-07-10T00:00:00Z'),
      resetAccuracy: 'exact',
      limitWindowSeconds: 24 * 60 * 60,
      modelScope: { kind: 'models', models: ['gemini-3-pro'], complete: true },
      source: 'antigravity',
    });
    expect(getQuotaWindowShortLabel(windows[0])).toBe('24H');
    expect(windows[1]).toMatchObject({
      key: 'gemini:month-end-five-hour',
      kind: 'five_hour',
      remainingPercent: 52,
      usedPercent: 48,
      limitWindowSeconds: 5 * 60 * 60,
      modelScope: { kind: 'models', models: ['gemini-3-pro'], complete: true },
    });
    expect(getQuotaWindowShortLabel(windows[1])).toBe('5H');
    expect(windows[2]).toMatchObject({
      key: 'claude-gpt:weekly',
      kind: 'weekly',
      limitWindowSeconds: 7 * 24 * 60 * 60,
      modelScope: { kind: 'family', key: 'claude_gpt', complete: true },
    });
  });

  it('carries non-Codex fetchedAt through the production forecast chain', () => {
    const fetchedAtMs = Date.parse('2026-07-01T01:00:00Z');
    const resetAtMs = fetchedAtMs + 4 * 60 * 60 * 1000;
    const nowMs = fetchedAtMs + 60 * 60 * 1000;
    const stores = {
      ...emptyStores(),
      antigravityQuota: {
        'ag.json': {
          status: 'success',
          fetchedAtMs,
          groups: [
            {
              id: 'gemini',
              label: 'Gemini models',
              models: ['gemini-3-pro'],
              buckets: [
                {
                  id: 'five-hour',
                  label: '5 Hour Limit',
                  window: '5h',
                  remainingFraction: 0.5,
                  resetTime: new Date(resetAtMs).toISOString(),
                },
              ],
            },
          ],
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'ag.json', type: 'antigravity' }, stores);
    const displayWindows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
      nowMs,
    });
    const [definition] = buildAccountQuotaWindowDefinitions(displayWindows, nowMs);
    const currentUsage: MonitoringAccountWindowUsageItem = {
      row_key: row.selectionKey,
      window_key: definition.providerWindowId,
      from_ms: definition.cycleStartMs ?? fetchedAtMs,
      to_ms: nowMs,
      matched: true,
      total_requests: 100,
      success_calls: 100,
      failure_calls: 0,
      total_tokens: 1_000_000,
      total_cost: 5,
      success_rate: 1,
      last_seen_ms: fetchedAtMs - 100,
      sync_status: 'ready',
      scope_match_status: 'complete',
    };
    const usageByKey = new Map([
      [
        accountWindowUsageRequestKey(
          row.selectionKey,
          definition.providerWindowId,
          'current',
          definition.modelScope
        ),
        currentUsage,
      ],
    ]);
    const unconfirmedDetail = buildAccountDetailViewModel(row, {
      quotaWindows: [{ ...definition, resetLabel: definition.display.resetLabel }],
      windowUsageByKey: usageByKey,
    });
    const detail = buildAccountDetailViewModel(row, {
      quotaWindows: [
        {
          ...definition,
          availability: 'active',
          currentCycle: {
            id: 1,
            activationId: 1,
            state: 'active',
            scheduledStartMs: definition.cycleStartMs ?? fetchedAtMs,
            scheduledEndMs: definition.cycleEndMs ?? resetAtMs,
            actualStartMs: definition.cycleStartMs ?? fetchedAtMs,
            actualEndMs: null,
            durationSeconds: definition.durationSeconds ?? 5 * 60 * 60,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: null,
            forecastEligible: true,
          },
          resetLabel: definition.display.resetLabel,
        },
      ],
      windowUsageByKey: usageByKey,
    });

    expect(displayWindows[0]).toMatchObject({
      usedPercent: 50,
      observedAtMs: fetchedAtMs,
      quotaProgressObservedAtMs: fetchedAtMs,
    });
    expect(definition).toMatchObject({
      observedAtMs: fetchedAtMs,
      quotaProgressObservedAtMs: fetchedAtMs,
    });
    expect(unconfirmedDetail.quota.windows[0].forecast).toBeNull();
    expect(detail.quota.windows[0].forecast).toMatchObject({ basis: 'quota' });
  });

  it('adds Kimi usage amounts and formatted reset hints', () => {
    const stores = {
      ...emptyStores(),
      kimiQuota: {
        'kimi.json': {
          status: 'success',
          rows: [
            {
              id: 'weekly',
              labelKey: 'kimi_quota.weekly_limit',
              used: 3,
              limit: 10,
              resetHint: '2d',
              resetAtMs: Date.parse('2026-07-31T10:00:00Z'),
              resetAccuracy: 'estimated',
              scope: 'FEATURE_CODING',
              limitWindowSeconds: 7 * 24 * 60 * 60,
            },
          ],
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'kimi.json', type: 'kimi' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows[0]).toMatchObject({
      key: 'weekly',
      label: 'Weekly limit',
      kind: 'weekly',
      remainingPercent: 70,
      usedPercent: 30,
      resetLabel: 'resets in 2d',
      resetAtMs: Date.parse('2026-07-31T10:00:00Z'),
      resetAccuracy: 'estimated',
      limitWindowSeconds: 7 * 24 * 60 * 60,
      modelScope: { kind: 'all', complete: true },
      amountLabel: '3 / 10',
      source: 'kimi',
    });
  });

  it('builds top-level Kimi weekly quota with 604800s duration as fixed weekly interval in standard semantic group', () => {
    const stores = {
      ...emptyStores(),
      kimiQuota: {
        'kimi.json': {
          status: 'success',
          rows: [
            {
              id: 'summary',
              labelKey: 'kimi_quota.weekly_limit',
              used: 17,
              limit: 100,
              resetAtMs: Date.parse('2026-09-13T00:24:47.694Z'),
              resetAccuracy: 'exact',
              limitWindowSeconds: 604_800,
            },
          ],
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'kimi.json', type: 'kimi' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      key: 'summary',
      kind: 'weekly',
      windowMode: 'fixed',
      limitWindowSeconds: 604_800,
    });
    expect(getAccountQuotaSemanticGroup(windows[0])).toBe('standard');
    expect(isIntervalAccountQuotaWindow(windows[0])).toBe(true);
    expect(isStandardAccountQuotaListWindow(windows[0])).toBe(true);
  });

  it('splits xAI billing into monthly and pay-as-you-go windows', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'monthly',
            usagePercent: null,
            productUsage: [],
            monthlyLimitCents: 10_000,
            usedCents: 12_500,
            includedUsedCents: 10_000,
            onDemandCapCents: 5_000,
            onDemandUsedCents: 2_500,
            onDemandUsedPercent: 50,
            billingPeriodEnd: '2026-07-31T00:00:00Z',
            usedPercent: 100,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai', planType: 'SuperGrok' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(2);
    expect(windows[0]).toMatchObject({
      key: 'billing',
      label: 'Monthly credits',
      kind: 'billing',
      remainingPercent: 0,
      amountLabel: '$0.00 / $100.00 remaining',
      source: 'xai',
    });
    expect(windows[1]).toMatchObject({
      key: 'pay-as-you-go',
      label: 'Pay-as-you-go',
      kind: 'payg',
      remainingPercent: 50,
      amountLabel: '$25.00 / $50.00 remaining',
      source: 'xai',
    });
    expect(getQuotaWindowShortLabel(windows[1])).toBe('PAYG');
  });

  it('keeps a monthly xAI billing period as an interval while hiding it from the list', () => {
    const periodStartMs = Date.parse('2026-08-01T00:00:00Z');
    const periodEndMs = Date.parse('2026-09-01T00:00:00Z');
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'monthly',
            usagePercent: 20,
            periodStart: '2026-08-01T00:00:00Z',
            periodEnd: '2026-09-01T00:00:00Z',
            productUsage: [{ product: 'Grok Code Fast', usagePercent: 20 }],
            monthlyLimitCents: 10_000,
            usedCents: 2_000,
            includedUsedCents: 2_000,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            billingPeriodStart: '2026-08-01T00:00:00Z',
            billingPeriodEnd: '2026-09-01T00:00:00Z',
            usedPercent: 20,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai', planType: 'SuperGrok' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
      nowMs: Date.parse('2026-08-15T00:00:00Z'),
    });
    const periodWindow = windows.find((window) => window.key === 'credits-period');

    expect(periodWindow).toMatchObject({
      kind: 'billing',
      windowMode: 'fixed',
      cycleStartMs: periodStartMs,
      cycleEndMs: periodEndMs,
      modelScope: { kind: 'all', complete: true },
    });
    expect(periodWindow).toBeDefined();
    expect(isIntervalAccountQuotaWindow(periodWindow!)).toBe(true);
    expect(isModelScopedAccountQuotaWindow(periodWindow!)).toBe(false);
    expect(isStandardAccountQuotaListWindow(periodWindow!)).toBe(false);
  });

  it('shows xAI weekly credits as a separate quota window', () => {
    const billingPeriodEndMs = Date.parse('2026-07-08T00:00:00Z');
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 42,
            periodStart: '2026-07-01T00:00:00Z',
            periodEnd: '2026-07-08T00:00:00Z',
            billingPeriodEnd: String(billingPeriodEndMs / 1000),
            productUsage: [{ product: 'Grok Code Fast', usagePercent: 37 }],
            monthlyLimitCents: 10_000,
            usedCents: 4_000,
            includedUsedCents: 4_000,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            usedPercent: 40,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai', planType: 'SuperGrok' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(3);
    expect(windows[0]).toMatchObject({
      key: 'credits-period',
      label: 'Weekly credits',
      kind: 'weekly',
      remainingPercent: 58,
      usedPercent: 42,
      resetAtMs: billingPeriodEndMs,
      resetAccuracy: 'exact',
      limitWindowSeconds: 7 * 24 * 60 * 60,
      cycleStartMs: Date.parse('2026-07-01T00:00:00Z'),
      cycleEndMs: billingPeriodEndMs,
      windowMode: 'fixed',
      source: 'xai',
    });
    expect(windows[1]).toMatchObject({
      key: 'billing',
      label: 'Monthly credits',
      remainingPercent: 60,
      resetAtMs: billingPeriodEndMs,
      resetAccuracy: 'exact',
      source: 'xai',
    });
    expect(windows[2]).toMatchObject({
      key: 'product-0-grok-code-fast',
      label: 'Grok Code Fast',
      kind: 'product',
      remainingPercent: 63,
      usedPercent: 37,
      resetAtMs: billingPeriodEndMs,
      resetAccuracy: 'exact',
      source: 'xai',
    });
  });

  it('does not create a monthly window from an on-demand billing reset alone', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 0,
            periodStart: '2026-08-13T00:00:00Z',
            periodEnd: '2026-08-20T00:00:00Z',
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: null,
            includedUsedCents: null,
            onDemandCapCents: 5_000,
            onDemandUsedCents: 0,
            onDemandUsedPercent: 0,
            billingPeriodEnd: '2026-09-01T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai', planType: 'SuperGrok' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows.map((window) => window.key)).toEqual(['credits-period', 'pay-as-you-go']);
  });

  it.each([0, 42])(
    'shows observed weekly usage %s while unknown plan remains ineligible',
    (usagePercent) => {
      const { row, windows } = buildXaiObservedWindows(
        makeXaiBilling({
          usagePercent,
          monthlyLimitCents: 10_000,
          usedPercent: 20,
          onDemandCapCents: 5_000,
        })
      );
      expect(windows.map((window) => window.key)).toEqual(['credits-period']);
      expect(windows[0]).toMatchObject({
        remainingPercent: 100 - usagePercent,
        usedPercent: usagePercent,
      });
      expect(row.quota).toMatchObject({ status: 'unknown', remainingPercent: null });
    }
  );

  it.each([undefined, 'unknown'])(
    'keeps observed windows separate from list and drawer health for plan %s',
    (planType) => {
      for (const usagePercent of [0, 42, 100]) {
        const { row, windows } = buildXaiObservedWindows(
          makeXaiBilling({
            usagePercent,
            periodStart: '2026-07-01T00:00:00Z',
            periodEnd: '2026-07-08T00:00:00Z',
            productUsage: [{ product: 'Grok', usagePercent }],
          }),
          planType
        );
        expect(windows.map((window) => window.kind)).toEqual(['weekly', 'product']);
        expect(row.quota.status).toBe('unknown');
        expect(buildAccountListItem(row, { t, quotaWindows: windows }).health.status).toBe('raw');
        const detail = buildAccountDetailViewModel(row, { t, quotaWindows: windows });
        expect(detail.health.status).toBe('raw');
        expect(detail.quota.windows).toHaveLength(2);
        expect(buildAccountRecommendation(row)).toBeNull();
      }
    }
  );

  it.each([
    [42, 'available'],
    [100, 'weekly_exhausted'],
  ] as const)('retains confirmed paid xAI health for observed usage %s', (usagePercent, health) => {
    const { row, windows } = buildXaiObservedWindows(makeXaiBilling({ usagePercent }), 'SuperGrok');
    expect(buildAccountListItem(row, { t, quotaWindows: windows }).health.status).toBe(health);
    expect(buildAccountDetailViewModel(row, { t, quotaWindows: windows }).health.status).toBe(
      health
    );
  });

  it.each(['periodStart', 'periodEnd'] as const)(
    'shows unknown-plan weekly period with only valid %s',
    (field) => {
      const { windows } = buildXaiObservedWindows(
        makeXaiBilling({ [field]: '2026-07-01T00:00:00Z' })
      );
      expect(windows).toHaveLength(1);
      expect(windows[0]).toMatchObject({ key: 'credits-period', usedPercent: null });
      if (field === 'periodStart')
        expect(windows[0]).toMatchObject({ resetAtMs: null, resetAccuracy: 'unknown' });
    }
  );

  it('shows only finite product observations for an unknown plan', () => {
    const { row, windows } = buildXaiObservedWindows(
      makeXaiBilling({
        periodType: 'unknown',
        productUsage: [
          { product: 'observed', usagePercent: 0 },
          { product: 'unobserved', usagePercent: null },
          { product: 'invalid', usagePercent: NaN },
        ],
        billingPeriodEnd: '2026-08-01T00:00:00Z',
      })
    );
    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      kind: 'product',
      usedPercent: 0,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
    });
    expect(row.quota.status).toBe('unknown');
  });

  it.each(['free', 'Free Tier'])(
    'does not expose observed OAuth quota for explicit %s plan',
    (planType) => {
      expect(
        buildXaiObservedWindows(
          makeXaiBilling({
            usagePercent: 42,
            productUsage: [{ product: 'Grok', usagePercent: 37 }],
          }),
          planType
        ).windows
      ).toEqual([]);
    }
  );

  it('does not expose OAuth windows from official API health', () => {
    expect(
      buildXaiObservedWindows(
        makeXaiBilling({
          usagePercent: 42,
          officialApiHealth: {
            source: 'api.x.ai/v1/me',
            userId: 'u',
            teamId: 't',
            teamBlocked: false,
          },
        }),
        'SuperGrok'
      ).windows
    ).toEqual([]);
  });

  it('does not turn malformed weekly evidence into an unknown-plan window', () => {
    expect(
      buildXaiObservedWindows(
        makeXaiBilling({
          usagePercent: NaN,
          periodStart: 'invalid',
          periodEnd: 'invalid',
          productUsage: [{ product: 'Grok', usagePercent: Infinity }],
        })
      ).windows
    ).toEqual([]);
  });

  it('keeps weekly and product resets unknown when only the monthly boundary exists', () => {
    const { windows } = buildXaiObservedWindows(
      makeXaiBilling({
        usagePercent: 25,
        productUsage: [{ product: 'Grok', usagePercent: 37 }],
        monthlyLimitCents: 10_000,
        onDemandCapCents: 5_000,
        billingPeriodEnd: '2026-08-01T00:00:00Z',
      }),
      'SuperGrok'
    );
    for (const window of windows.filter(
      (entry) => entry.key === 'credits-period' || entry.kind === 'product'
    )) {
      expect(window).toMatchObject({
        resetLabel: '-',
        resetAtMs: null,
        resetAccuracy: 'unknown',
        cycleEndMs: null,
      });
    }
    for (const window of windows.filter(
      (entry) => entry.key === 'billing' || entry.key === 'pay-as-you-go'
    )) {
      expect(window.resetAtMs).toBe(Date.parse('2026-08-01T00:00:00Z'));
    }
  });

  it.each([0, null, NaN])(
    'does not synthesize monthly quota from monthly limit %s without usage',
    (monthlyLimitCents) => {
      const { windows } = buildXaiObservedWindows(
        makeXaiBilling({ periodType: 'monthly', monthlyLimitCents }),
        'SuperGrok'
      );
      expect(windows).toEqual([]);
    }
  );

  it('preserves genuinely observed zero monthly usage even with a zero limit', () => {
    const { windows } = buildXaiObservedWindows(
      makeXaiBilling({ periodType: 'monthly', monthlyLimitCents: 0, usedPercent: 0 }),
      'SuperGrok'
    );
    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({ key: 'billing', usedPercent: 0, remainingPercent: 100 });
  });

  it('does not reuse observed xAI quota after credential identity changes', () => {
    const { row, stores } = buildXaiObservedWindows(makeXaiBilling({ usagePercent: 42 }));
    const changed = buildAccountRows([{ ...row.raw, authIndex: '2' }], stores)[0];
    expect(
      buildAccountQuotaDisplayWindows(changed, { stores, translateQuotaWindowLabel, t })
    ).toEqual([]);
  });

  it('does not create quota windows for unknown plan even when positive limits exist', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'monthly',
            usagePercent: null,
            productUsage: [],
            monthlyLimitCents: 10_000,
            usedCents: 2_000,
            includedUsedCents: 2_000,
            onDemandCapCents: 5_000,
            onDemandUsedCents: 2_500,
            onDemandUsedPercent: 50,
            billingPeriodEnd: '2026-07-31T00:00:00Z',
            usedPercent: 100,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai' }, stores);

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('shows observed weekly zero without creating monthly quota from protobuf placeholders', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 0,
            periodStart: '2026-08-13T00:00:00Z',
            periodEnd: '2026-08-20T00:00:00Z',
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: 0,
            includedUsedCents: 0,
            onDemandCapCents: 0,
            onDemandUsedCents: 0,
            onDemandUsedPercent: null,
            billingPeriodEnd: '2026-09-01T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      key: 'credits-period',
      remainingPercent: 100,
      usedPercent: 0,
    });
    expect(row.quota.status).toBe('unknown');
  });

  it('shows an observed weekly period without granting unknown-plan monthly quota', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: null,
            periodStart: '2026-09-05T00:00:00Z',
            periodEnd: '2026-09-12T00:00:00Z',
            productUsage: [],
            monthlyLimitCents: 0,
            usedCents: 0,
            includedUsedCents: 0,
            onDemandCapCents: 0,
            onDemandUsedCents: 0,
            onDemandUsedPercent: null,
            billingPeriodStart: '2026-09-01T00:00:00Z',
            billingPeriodEnd: '2026-10-01T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai' }, stores);

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      key: 'credits-period',
      usedPercent: null,
      remainingPercent: null,
    });
    expect(row.quota.status).toBe('unknown');
  });

  it('does not create xAI quota windows for an explicit Free plan', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai-free.json': {
          status: 'success',
          billing: {
            periodType: 'monthly',
            usagePercent: 20,
            productUsage: [],
            monthlyLimitCents: 10_000,
            usedCents: 2_000,
            includedUsedCents: 2_000,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            billingPeriodEnd: '2026-09-01T00:00:00Z',
            usedPercent: 20,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai-free.json', type: 'xai', planType: 'free' }, stores);

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('does not create xAI quota windows for an explicit Free plan with weekly current-period data', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai-free-weekly.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 42,
            periodStart: '2026-09-05T00:00:00Z',
            periodEnd: '2026-09-12T00:00:00Z',
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: null,
            includedUsedCents: null,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            billingPeriodEnd: '2026-09-12T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow(
      { name: 'xai-free-weekly.json', type: 'xai', planType: 'Free Tier' },
      stores
    );

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('does not create xAI quota windows for an explicit Free plan with positive on-demand cap', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai-free-payg.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 0,
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: null,
            includedUsedCents: null,
            onDemandCapCents: 5_000,
            onDemandUsedCents: 1_000,
            onDemandUsedPercent: 20,
            billingPeriodEnd: '2026-10-01T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai-free-payg.json', type: 'xai', planType: 'free' }, stores);

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('creates weekly quota window for confirmed paid plan SuperGrok without legacy monthly limit', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai-supergrok.json': {
          status: 'success',
          billing: {
            periodType: 'weekly',
            usagePercent: 42,
            periodStart: '2026-09-05T00:00:00Z',
            periodEnd: '2026-09-12T00:00:00Z',
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: null,
            includedUsedCents: null,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow(
      { name: 'xai-supergrok.json', type: 'xai', planType: 'SuperGrok' },
      stores
    );

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
    });

    expect(windows).toHaveLength(1);
    expect(windows[0]).toMatchObject({
      key: 'credits-period',
      label: 'Weekly credits',
      kind: 'weekly',
      remainingPercent: 58,
      usedPercent: 42,
      cycleStartMs: Date.parse('2026-09-05T00:00:00Z'),
      cycleEndMs: Date.parse('2026-09-12T00:00:00Z'),
      source: 'xai',
    });
  });

  it('does not create a monthly window when usage exists without limit evidence', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'xai.json': {
          status: 'success',
          billing: {
            periodType: 'monthly',
            usagePercent: null,
            productUsage: [],
            monthlyLimitCents: null,
            usedCents: 500,
            includedUsedCents: 500,
            onDemandCapCents: null,
            onDemandUsedCents: null,
            onDemandUsedPercent: null,
            billingPeriodEnd: '2026-09-01T00:00:00Z',
            usedPercent: null,
          },
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'xai.json', type: 'xai' }, stores);

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('does not render billing windows for official API identity health', () => {
    const stores = {
      ...emptyStores(),
      xaiQuota: {
        'paid-xai.json': {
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
        },
      },
    } satisfies AccountQuotaStores;
    const row = buildRow({ name: 'paid-xai.json', type: 'xai' }, stores);

    expect(
      buildAccountQuotaDisplayWindows(row, {
        stores,
        translateQuotaWindowLabel,
        t,
      })
    ).toEqual([]);
  });

  it('builds generic plugin display windows for percentage buckets and summary metrics', () => {
    const resetIso = '2026-12-08T12:00:00Z';
    const fetchedAtMs = Date.parse('2026-12-08T10:00:00Z');
    const pluginFile: AuthFileItem = {
      name: 'acme.json',
      type: 'acme-ai',
      supports_quota: true,
      quota_provider: 'acme-ai',
      quota_plugin_id: 'acme-quota',
    };
    const storeKey = getQuotaCredentialStoreKey(pluginFile);
    const stores: AccountQuotaStores = {
      ...emptyStores(),
      genericQuota: {
        [storeKey]: {
          ...buildQuotaCredentialIdentity(pluginFile),
          status: 'success',
          pluginId: 'acme-quota',
          provider: 'acme-ai',
          fetchedAtMs,
          serverTimeOffsetMs: 60_000,
          subscription: { plan: 'pro', tierName: 'Pro', tierId: 'pro-1' },
          groups: [
            {
              displayName: 'Chat',
              buckets: [
                {
                  window: '5h',
                  remainingFraction: 0.75,
                  resetTime: resetIso,
                  description: '5-hour rolling',
                },
              ],
            },
          ],
          summary: [
            {
              key: 'balance',
              label: 'Balance',
              value: 12.5,
              unit: 'USD',
              format: 'currency',
              currency: 'USD',
            },
            {
              key: 'requests',
              label: 'Requests',
              value: 320,
              unit: 'requests',
            },
          ],
        },
      },
    };
    const row = buildRow(pluginFile, stores);
    expect(row.supportsQuota).toBe(true);
    expect(row.quotaPluginId).toBe('acme-quota');
    expect(row.planType).toBe('Pro');

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores,
      translateQuotaWindowLabel,
      t,
      locale: 'en-US',
    });

    expect(windows).toHaveLength(3);
    expect(windows[0]).toMatchObject({
      key: 'generic:bucket:Chat:5h',
      label: '5h',
      groupLabel: 'Chat',
      source: 'generic',
      remainingPercent: 75,
      usedPercent: 25,
      resetAtMs: Date.parse(resetIso) - 60_000,
      description: '5-hour rolling',
      windowMode: 'fixed',
      modelScope: { kind: 'family', key: 'Chat', complete: true },
      planType: 'Pro',
    });
    expect(windows[1]).toMatchObject({
      key: 'generic:summary:balance',
      label: 'Balance',
      kind: 'summary',
      windowMode: 'non_window',
      source: 'generic',
      remainingPercent: null,
      usedPercent: null,
      amountLabel: '$12.50',
      usedValue: 12.5,
      quotaUnit: 'currency:USD',
      modelScope: { kind: 'feature', key: 'Balance', complete: true },
      planType: 'Pro',
    });
    expect(windows[2]).toMatchObject({
      key: 'generic:summary:requests',
      label: 'Requests',
      kind: 'summary',
      windowMode: 'non_window',
      source: 'generic',
      remainingPercent: null,
      amountLabel: '320 requests',
      usedValue: 320,
      quotaUnit: 'requests',
    });

    expect(getQuotaWindowReadableLabel(windows[0], t)).toBe('Chat 5h');
    expect(getQuotaWindowReadableLabel(windows[1], t)).toBe('Balance');
    expect(selectAccountQuotaMainListWindows(row, windows, 3).map((item) => item.key)).toEqual([
      'generic:bucket:Chat:5h',
      'generic:summary:balance',
      'generic:summary:requests',
    ]);

    const directWindows = buildGenericQuotaDisplayWindows(stores.genericQuota![storeKey], {
      locale: 'en-US',
      t,
    });
    expect(directWindows.map((item) => item.key)).toEqual(windows.map((item) => item.key));
  });

  it('uses unknown windowMode for resetTime buckets without duration and produces order-independent lossless keys', () => {
    const resetIso = '2026-12-31T00:00:00Z';
    const forward = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [
          {
            id: 'grp:1',
            displayName: 'A B',
            buckets: [
              { id: 'bkt#1', window: 'monthly', remainingFraction: 0.8, resetTime: resetIso },
              { id: 'bkt#2', window: 'Session Window', remainingFraction: 0.6, resetTime: resetIso },
            ],
          },
          {
            displayName: 'A-B',
            buckets: [{ window: 'A B', remainingFraction: 0.4, resetTime: resetIso }],
          },
          {
            displayName: 'A B',
            buckets: [{ window: 'A-B', remainingFraction: 0.2, resetTime: resetIso }],
          },
          {
            displayName: '对话额度',
            buckets: [{ window: '每5小时', remainingFraction: 0.5 }],
          },
        ],
        summary: [
          { key: 'balance', label: 'Balance', value: -5.25, currency: 'USD' },
          { key: 'A B', label: 'A B', value: 10 },
          { key: 'A-B', label: 'A-B', value: 20 },
        ],
      },
      { locale: 'en-US', t }
    );
    const reversed = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [
          {
            displayName: '对话额度',
            buckets: [{ window: '每5小时', remainingFraction: 0.5 }],
          },
          {
            displayName: 'A B',
            buckets: [{ window: 'A-B', remainingFraction: 0.2, resetTime: resetIso }],
          },
          {
            displayName: 'A-B',
            buckets: [{ window: 'A B', remainingFraction: 0.4, resetTime: resetIso }],
          },
          {
            id: 'grp:1',
            displayName: 'A B',
            buckets: [
              { id: 'bkt#2', window: 'Session Window', remainingFraction: 0.6, resetTime: resetIso },
              { id: 'bkt#1', window: 'monthly', remainingFraction: 0.8, resetTime: resetIso },
            ],
          },
        ],
        summary: [
          { key: 'A-B', label: 'A-B', value: 20 },
          { key: 'A B', label: 'A B', value: 10 },
          { key: 'balance', label: 'Balance', value: -5.25, currency: 'USD' },
        ],
      },
      { locale: 'en-US', t }
    );

    const byKeyForward = new Map(forward.map((w) => [w.key, w]));
    const byKeyReversed = new Map(reversed.map((w) => [w.key, w]));
    expect(Array.from(byKeyForward.keys()).sort()).toEqual(
      Array.from(byKeyReversed.keys()).sort()
    );
    expect(byKeyForward.size).toBe(8);
    expect(byKeyForward.get('generic:bucket:id=grp%3A1:id=bkt%231')).toMatchObject({
      windowMode: 'unknown',
      resetAtMs: Date.parse(resetIso),
      resetAccuracy: 'exact',
      modelScope: { kind: 'family', key: 'A B', complete: true },
    });
    expect(byKeyForward.get('generic:bucket:id=grp%3A1:id=bkt%232')).toMatchObject({
      windowMode: 'unknown',
      resetAtMs: Date.parse(resetIso),
      resetAccuracy: 'exact',
    });
    expect(byKeyForward.get('generic:summary:balance')).toMatchObject({
      usedValue: -5.25,
      amountLabel: '-$5.25',
      quotaUnit: 'currency:USD',
    });
  });

  it('assigns order-independent keys to distinguishable duplicate buckets and summary metrics when response order reverses', () => {
    const bucketA = { window: '5h', remainingFraction: 0.8, description: 'Fast tier' };
    const bucketB = { window: '5h', remainingFraction: 0.3, description: 'Slow tier' };
    const metricA = { key: 'balance', label: 'Balance', value: 10, currency: 'USD' };
    const metricB = { key: 'balance', label: 'Balance', value: 25, currency: 'EUR' };

    const forward = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [{ displayName: 'Chat', buckets: [bucketA, bucketB] }],
        summary: [metricA, metricB],
      },
      { locale: 'en-US', t }
    );
    const reversed = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [{ displayName: 'Chat', buckets: [bucketB, bucketA] }],
        summary: [metricB, metricA],
      },
      { locale: 'en-US', t }
    );

    const forwardByDesc = new Map(forward.map((w) => [w.description ?? w.amountLabel, w.key]));
    const reversedByDesc = new Map(reversed.map((w) => [w.description ?? w.amountLabel, w.key]));
    expect(forwardByDesc.get('Fast tier')).toBe('generic:bucket:Chat:5h');
    expect(forwardByDesc.get('Slow tier')).toBe('generic:bucket:Chat:5h#2');
    expect(forwardByDesc.get('Fast tier')).toBe(reversedByDesc.get('Fast tier'));
    expect(forwardByDesc.get('Slow tier')).toBe(reversedByDesc.get('Slow tier'));
    expect(forwardByDesc.get('Fast tier')).not.toBe(forwardByDesc.get('Slow tier'));
    expect(forwardByDesc.get('$10.00')).toBe(reversedByDesc.get('$10.00'));
    expect(forwardByDesc.get('€25.00')).toBe(reversedByDesc.get('€25.00'));
    expect(forwardByDesc.get('$10.00')).not.toBe(forwardByDesc.get('€25.00'));
    expect(forward.every((w) => w.ambiguousIdentity === true)).toBe(true);
  });

  it('keeps order-independent UI keys for tied-percentage duplicate buckets and marks only colliding entries ambiguous', () => {
    const resetIso = '2026-12-08T15:00:00Z';
    const tiedA = {
      window: '5h',
      remainingFraction: 0.5,
      resetTime: resetIso,
      description: 'Alpha tier',
    };
    const tiedB = {
      window: '5h',
      remainingFraction: 0.5,
      resetTime: resetIso,
      description: 'Beta tier',
    };
    const stableA = {
      id: 'pool-a',
      window: '5h',
      remainingFraction: 0.5,
      resetTime: resetIso,
      description: 'A: 100 / 200',
    };
    const stableB = {
      id: 'pool-b',
      window: '5h',
      remainingFraction: 0.5,
      resetTime: resetIso,
      description: 'M: 100 / 200',
    };

    const forward = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [{ displayName: 'Chat', buckets: [tiedA, tiedB, stableA, stableB] }],
        summary: [],
      },
      { locale: 'en-US', t }
    );
    const reversed = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: [
          {
            displayName: 'Chat',
            buckets: [tiedB, tiedA, { ...stableA, description: 'Z: 99 / 200' }, stableB],
          },
        ],
        summary: [],
      },
      { locale: 'en-US', t }
    );

    const forwardByDesc = new Map(forward.map((w) => [w.description, w]));
    const reversedByDesc = new Map(reversed.map((w) => [w.description, w]));
    expect(forwardByDesc.get('Alpha tier')?.key).toBe('generic:bucket:Chat:5h');
    expect(forwardByDesc.get('Beta tier')?.key).toBe('generic:bucket:Chat:5h#2');
    expect(reversedByDesc.get('Alpha tier')?.key).toBe('generic:bucket:Chat:5h');
    expect(reversedByDesc.get('Beta tier')?.key).toBe('generic:bucket:Chat:5h#2');
    expect(forwardByDesc.get('Alpha tier')?.ambiguousIdentity).toBe(true);
    expect(forwardByDesc.get('Beta tier')?.ambiguousIdentity).toBe(true);

    // Explicit stable IDs are unambiguous and keep exact key when description changes.
    const stableForwardA = forward.find((w) => w.key === 'generic:bucket:Chat:id=pool-a');
    const stableReversedA = reversed.find((w) => w.key === 'generic:bucket:Chat:id=pool-a');
    expect(stableForwardA?.ambiguousIdentity).toBeUndefined();
    expect(stableReversedA?.ambiguousIdentity).toBeUndefined();
    expect(stableForwardA?.description).toBe('A: 100 / 200');
    expect(stableReversedA?.description).toBe('Z: 99 / 200');
  });

  it('preserves HEAD duplicate key ranking through parseGenericQuotaResponse while sanitizing displayed descriptions', () => {
    const resetIso = '2026-12-08T15:00:00Z';
    const parsed = parseGenericQuotaResponse({
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            { window: '5h', remainingFraction: 0.5, resetTime: resetIso, description: 'A\nB' },
            { window: '5h', remainingFraction: 0.5, resetTime: resetIso, description: 'A Z' },
          ],
        },
      ],
    });
    expect(parsed.ok).toBe(true);
    const windows = buildGenericQuotaDisplayWindows(
      {
        status: 'success',
        pluginId: 'acme-quota',
        provider: 'acme-ai',
        fetchedAtMs: 1_773_000_000_000,
        groups: parsed.data.groups,
        summary: parsed.data.summary,
      },
      { locale: 'en-US', t }
    );
    const byDesc = new Map(windows.map((w) => [w.description, w]));
    // At HEAD JSON.stringify("A Z") < JSON.stringify("A\\nB"), so "A Z" owns the base key.
    expect(byDesc.get('A Z')?.key).toBe('generic:bucket:Chat:5h');
    expect(byDesc.get('A B')?.key).toBe('generic:bucket:Chat:5h#2');
    expect(windows.every((w) => w.ambiguousIdentity === true)).toBe(true);
  });

  it('renders passive Claude snapshot windows when manual claudeQuota store is absent or idle, preserving 0% and billing separation', () => {
    const file = {
      name: 'claude-passive.json',
      type: 'claude',
      provider: 'claude',
      auth_index: 'auth-c1',
    } as AuthFileItem;
    const [row] = buildAccountRows([file], emptyStores(), []);
    const nowMs = 1_794_550_000_000;
    const snapshots: AccountQuotaSnapshotWindow[] = [
      {
        provider_window_id: 'five-hour',
        window_kind: 'five_hour',
        window_mode: 'fixed',
        model_scope_kind: 'all',
        source: 'response_header',
        observed_at_ms: nowMs - 1_000,
        boundary_accuracy: 'derived',
        duration_seconds: 18_000,
        cycle_start_ms: nowMs - 20_000_000,
        cycle_end_ms: nowMs - 2_000_000,
        used_percent: 0,
        remaining_percent: 100,
        stale: false,
        availability: 'active',
      },
      {
        provider_window_id: 'seven-day',
        window_kind: 'weekly',
        window_mode: 'unknown',
        model_scope_kind: 'all',
        source: 'response_header',
        observed_at_ms: nowMs - 1_000,
        boundary_accuracy: 'unknown',
        duration_seconds: 604_800,
        cycle_start_ms: undefined,
        cycle_end_ms: undefined,
        used_percent: 32,
        remaining_percent: 68,
        stale: false,
        availability: 'active',
      },
      {
        provider_window_id: 'extra-usage',
        window_kind: 'billing',
        window_mode: 'non_window',
        model_scope_kind: 'all',
        source: 'api_query',
        observed_at_ms: nowMs - 5_000,
        boundary_accuracy: 'unknown',
        duration_seconds: undefined,
        cycle_start_ms: undefined,
        cycle_end_ms: undefined,
        used_percent: 15,
        remaining_percent: 85,
        stale: false,
        availability: 'active',
      },
    ];

    const windows = buildAccountQuotaDisplayWindows(row, {
      stores: emptyStores(),
      translateQuotaWindowLabel: (label, key) => (key ? t(key) : (label ?? '')),
      t,
      nowMs,
      quotaSnapshotWindows: snapshots,
    });

    expect(windows).toHaveLength(3);
    expect(windows[0]).toMatchObject({
      key: 'five-hour',
      label: '5-hour limit',
      kind: 'five_hour',
      windowMode: 'fixed',
      usedPercent: 0,
      remainingPercent: 100,
      observationSource: 'response_header',
    });
    expect(windows[1]).toMatchObject({
      key: 'seven-day',
      label: '7-day limit',
      kind: 'weekly',
      windowMode: 'unknown',
      resetAtMs: null,
      usedPercent: 32,
      remainingPercent: 68,
    });
    expect(windows[2]).toMatchObject({
      key: 'extra-usage',
      label: 'Extra Usage',
      kind: 'billing',
      windowMode: 'non_window',
    });
    const definitions = buildAccountQuotaWindowDefinitions(windows, nowMs);
    const byKey = new Map(definitions.map((item) => [item.key, item]));
    expect(byKey.get('five-hour')?.stale).toBe(true);
    expect(byKey.get('seven-day')?.stale).toBe(false);
  });

  it('does not synthesize a summary window for Claude rows when manual store and snapshot windows are omitted', () => {
    const baseRow = buildRow({
      name: 'claude-summary-only.json',
      type: 'claude',
      provider: 'claude',
    });
    const row = {
      ...baseRow,
      quota: {
        ...baseRow.quota,
        status: 'ok' as const,
        remainingPercent: 80,
        usedPercent: 20,
      },
    };
    const windows = buildAccountQuotaDisplayWindows(row, {
      stores: emptyStores(),
      translateQuotaWindowLabel: (label, key) => (key ? t(key) : (label ?? '')),
      t,
    });
    expect(windows).toEqual([]);
  });
});
