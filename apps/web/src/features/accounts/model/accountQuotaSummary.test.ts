import { describe, expect, it } from 'vitest';
import type { AuthFileItem, CodexQuotaState, XaiBillingSummary } from '@/types';
import type { AccountQuotaSnapshotWindow } from '@/services/api/usageService';
import { getAuthFileSelectionKey } from '@/features/authFiles/model/credentialStatus';
import { CODEX_SPARK_MODEL_ID } from '@/utils/quota/codexQuota';
import { buildQuotaCredentialIdentity } from '@/utils/quota/credentialScope';
import {
  hasConfirmedXaiBillingEntitlement,
  isAuthFileVerifiedAutomaticRefresh,
  readAuthFileAvailabilityRefreshBoundaryAtMs,
  readAuthFileCredentialRefreshAtMs,
  readAuthFileVerifiedAuthAtMs,
  resolveAccountQuota,
  type AccountQuotaStores,
} from './accountQuotaSummary';

const emptyStores = (): AccountQuotaStores => ({
  antigravityQuota: {},
  claudeQuota: {},
  codexQuota: {},
  kimiQuota: {},
  xaiQuota: {},
});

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

describe('resolveAccountQuota', () => {
  it.each(['weekly', 'product'] as const)(
    'does not substitute monthly reset for observed %s quota',
    (observation) => {
      const file = {
        name: 'xai-paid-reset.json',
        type: 'xai',
        planType: 'SuperGrok',
      } as AuthFileItem;
      const stores = emptyStores();
      stores.xaiQuota[file.name] = {
        ...buildQuotaCredentialIdentity(file),
        status: 'success',
        billing: makeXaiBilling({
          usagePercent: observation === 'weekly' ? 100 : null,
          productUsage: observation === 'product' ? [{ product: 'Grok', usagePercent: 100 }] : [],
          monthlyLimitCents: 10_000,
          includedUsedCents: 0,
          usedPercent: 0,
          billingPeriodEnd: '2026-08-01T00:00:00Z',
        }),
      };
      expect(resolveAccountQuota(file, stores)).toMatchObject({
        remainingPercent: 0,
        usedPercent: 100,
        resetLabel: '-',
        resetAtMs: null,
        resetAccuracy: 'unknown',
      });
    }
  );

  it('keeps the genuine weekly reset separate from monthly reset', () => {
    const file = {
      name: 'xai-paid-weekly.json',
      type: 'xai',
      planType: 'SuperGrok',
    } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        usagePercent: 100,
        periodEnd: '2026-07-08T00:00:00Z',
        billingPeriodEnd: '2026-08-01T00:00:00Z',
      }),
    };
    expect(resolveAccountQuota(file, stores)).toMatchObject({
      resetAtMs: Date.parse('2026-07-08T00:00:00Z'),
      resetAccuracy: 'exact',
    });
  });

  it.each([
    {
      label: 'weekly current-period data',
      billing: makeXaiBilling({
        usagePercent: 42,
        periodStart: '2026-09-05T00:00:00Z',
        periodEnd: '2026-09-12T00:00:00Z',
      }),
    },
    {
      label: 'legacy monthly data without a positive limit',
      billing: makeXaiBilling({
        periodType: 'monthly',
        usedPercent: 20,
        usedCents: 2_000,
        includedUsedCents: 2_000,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    },
  ])('does not expose $label as xAI account quota', ({ billing }) => {
    const file = { name: 'xai.json', type: 'xai' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing,
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
      resetLabel: '-',
      resetAtMs: null,
    });
  });

  it('does not expose billing quota for an explicitly Free xAI plan', () => {
    const file = { name: 'xai-free.json', type: 'xai', planType: 'free' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'monthly',
        monthlyLimitCents: 10_000,
        usedCents: 2_000,
        includedUsedCents: 2_000,
        usedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
    });
  });

  it('keeps confirmed paid xAI billing quota available', () => {
    const file = { name: 'xai-paid.json', type: 'xai', planType: 'SuperGrok' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'monthly',
        monthlyLimitCents: 10_000,
        usedCents: 2_000,
        includedUsedCents: 2_000,
        usedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'ok',
      remainingPercent: 80,
      usedPercent: 20,
      resetLabel: '2026-10-01T00:00:00Z',
    });
  });

  it('does not expose quota when plan is unknown even if positive limits exist', () => {
    const file = { name: 'xai-unknown.json', type: 'xai' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'monthly',
        monthlyLimitCents: 10_000,
        usedCents: 2_000,
        includedUsedCents: 2_000,
        usedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
    });
  });

  it('does not expose billing quota for an explicitly Free xAI plan even with positive on-demand cap', () => {
    const file = { name: 'xai-free-payg.json', type: 'xai', planType: 'free' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'weekly',
        onDemandCapCents: 5_000,
        onDemandUsedCents: 1_000,
        onDemandUsedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
    });
  });

  it('does not expose quota when plan is unknown even if positive on-demand cap exists', () => {
    const file = { name: 'xai-unknown-payg.json', type: 'xai' } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'weekly',
        onDemandCapCents: 5_000,
        onDemandUsedCents: 1_000,
        onDemandUsedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'unknown',
      remainingPercent: null,
      usedPercent: null,
    });
  });

  it('exposes pay-as-you-go quota for confirmed paid plan', () => {
    const file = {
      name: 'xai-paid-payg.json',
      type: 'xai',
      planType: 'SuperGrok',
    } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'weekly',
        onDemandCapCents: 5_000,
        onDemandUsedCents: 1_000,
        onDemandUsedPercent: 20,
        billingPeriodEnd: '2026-10-01T00:00:00Z',
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'ok',
      remainingPercent: 80,
      usedPercent: 20,
      resetLabel: '2026-10-01T00:00:00Z',
      planType: 'SuperGrok',
    });
  });

  it('exposes weekly quota for confirmed paid SuperGrok plan without legacy monthly limits', () => {
    const file = {
      name: 'xai-supergrok.json',
      type: 'xai',
      planType: 'SuperGrok',
    } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'weekly',
        usagePercent: 42,
        periodStart: '2026-09-05T00:00:00Z',
        periodEnd: '2026-09-12T00:00:00Z',
        monthlyLimitCents: null,
        onDemandCapCents: null,
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'ok',
      remainingPercent: 58,
      usedPercent: 42,
      resetLabel: '2026-09-12T00:00:00Z',
      planType: 'SuperGrok',
    });
  });

  it.each([
    { planType: 'SuperGrok Heavy', label: 'SuperGrok Heavy' },
    { planType: 'X Premium', label: 'X Premium' },
    { planType: 'Premium+', label: 'Premium+' },
  ])('exposes quota for confirmed paid plan $label without legacy limits', ({ planType }) => {
    const file = {
      name: `xai-${planType}.json`,
      type: 'xai',
      planType,
    } as AuthFileItem;
    const stores = emptyStores();
    stores.xaiQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      billing: makeXaiBilling({
        periodType: 'weekly',
        usagePercent: 30,
        periodStart: '2026-09-05T00:00:00Z',
        periodEnd: '2026-09-12T00:00:00Z',
        monthlyLimitCents: null,
        onDemandCapCents: null,
      }),
    };

    expect(resolveAccountQuota(file, stores)).toMatchObject({
      status: 'ok',
      remainingPercent: 70,
      usedPercent: 30,
      resetLabel: '2026-09-12T00:00:00Z',
      planType,
    });
  });

  it.each(['Free', 'Free Tier', 'free-tier', 'free_tier'])(
    'does not expose billing quota for %s xAI plan even with weekly usage and limits null',
    (planType) => {
      const file = { name: 'xai-free.json', type: 'xai', planType } as AuthFileItem;
      const stores = emptyStores();
      stores.xaiQuota[file.name] = {
        ...buildQuotaCredentialIdentity(file),
        status: 'success',
        billing: makeXaiBilling({
          periodType: 'weekly',
          usagePercent: 42,
          periodStart: '2026-09-05T00:00:00Z',
          periodEnd: '2026-09-12T00:00:00Z',
          monthlyLimitCents: null,
          onDemandCapCents: null,
        }),
      };

      expect(resolveAccountQuota(file, stores)).toMatchObject({
        status: 'unknown',
        remainingPercent: null,
        usedPercent: null,
      });
    }
  );

  it('keeps the account summary on Codex Main when Spark is more constrained', () => {
    const file = {
      name: 'codex.json',
      type: 'codex',
      authIndex: 'auth-1',
    } as AuthFileItem;
    const quota: CodexQuotaState = {
      status: 'success',
      windows: [
        {
          id: 'weekly',
          label: 'Weekly',
          usedPercent: 36,
          resetLabel: 'main-reset',
          modelScope: { kind: 'family', key: 'codex_main', complete: true },
        },
        {
          id: 'spark-weekly-0',
          label: 'Spark Weekly',
          usedPercent: 95,
          resetLabel: 'spark-reset',
          modelScope: {
            kind: 'models',
            models: [CODEX_SPARK_MODEL_ID],
            complete: true,
          },
        },
      ],
    };

    const summary = resolveAccountQuota(file, emptyStores(), {
      codexQuotaBySelectionKey: new Map([[getAuthFileSelectionKey(file), quota]]),
    });

    expect(summary).toMatchObject({
      usedPercent: 36,
      remainingPercent: 64,
      resetLabel: 'main-reset',
    });
  });

  it('does not treat a scoped Header observation as fresh account-wide quota evidence', () => {
    const file = {
      name: 'codex.json',
      type: 'codex',
      authIndex: 'auth-1',
    } as AuthFileItem;
    const quota: CodexQuotaState = {
      status: 'success',
      fetchedAtMs: 1_000,
      observedAtMs: 2_000,
      observedFromUsageHeaders: true,
      observedModelScope: {
        kind: 'models',
        models: [CODEX_SPARK_MODEL_ID],
        complete: true,
      },
      observedTraceId: 'spark-trace',
      activeLimit: 'main',
      windows: [
        {
          id: 'weekly',
          label: 'Weekly',
          usedPercent: 36,
          resetLabel: 'main-reset',
          modelScope: { kind: 'family', key: 'codex_main', complete: true },
        },
        {
          id: 'spark-weekly-0',
          label: 'Spark Weekly',
          usedPercent: 0,
          resetLabel: 'spark-reset',
          modelScope: {
            kind: 'models',
            models: [CODEX_SPARK_MODEL_ID],
            complete: true,
          },
        },
      ],
    };

    const summary = resolveAccountQuota(file, emptyStores(), {
      codexQuotaBySelectionKey: new Map([[getAuthFileSelectionKey(file), quota]]),
    });

    expect(summary).toMatchObject({
      source: 'cache',
      fetchedAtMs: 1_000,
      observedAtMs: 2_000,
      observedTraceId: 'spark-trace',
      activeLimit: 'main',
      usedPercent: 36,
      remainingPercent: 64,
    });
    expect(summary.observedQuotaAtMs).toBeUndefined();
  });

  it('uses Antigravity tier metadata when the stored plan is unknown', () => {
    const file = {
      name: 'antigravity.json',
      type: 'antigravity',
      authIndex: 'auth-1',
      planType: 'unknown',
    } as AuthFileItem;
    const stores = emptyStores();
    stores.antigravityQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      groups: [],
      subscription: {
        plan: 'unknown',
        tierName: 'Antigravity Future',
        tierId: 'future-tier',
      },
    };

    expect(resolveAccountQuota(file, stores).planType).toBe('Antigravity Future');
  });
});

describe('hasConfirmedXaiBillingEntitlement', () => {
  it('returns false when billing is null or undefined', () => {
    expect(hasConfirmedXaiBillingEntitlement(null, 'SuperGrok')).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(undefined, 'SuperGrok')).toBe(false);
  });

  it('returns false for explicit Free plans regardless of limits', () => {
    const withLimit = makeXaiBilling({ monthlyLimitCents: 10_000 });
    const withoutLimit = makeXaiBilling();
    for (const plan of ['free', 'Free', 'Free Tier', 'free-tier', 'free_tier', 'xaifree']) {
      expect(hasConfirmedXaiBillingEntitlement(withLimit, plan)).toBe(false);
      expect(hasConfirmedXaiBillingEntitlement(withoutLimit, plan)).toBe(false);
    }
  });

  it('returns true for confirmed paid plans even when limits are null', () => {
    const withoutLimit = makeXaiBilling({
      monthlyLimitCents: null,
      onDemandCapCents: null,
    });
    for (const plan of [
      'SuperGrok',
      'SuperGrok Heavy',
      'supergrok-heavy',
      'Super Grok',
      'X Premium',
      'x-premium',
      'X Premium+',
      'Premium+',
      'Premium',
    ]) {
      expect(hasConfirmedXaiBillingEntitlement(withoutLimit, plan)).toBe(true);
    }
  });

  it('returns false when plan is unknown and limits are absent', () => {
    const withoutLimit = makeXaiBilling({
      monthlyLimitCents: null,
      onDemandCapCents: null,
    });
    expect(hasConfirmedXaiBillingEntitlement(withoutLimit, null)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withoutLimit, undefined)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withoutLimit, '')).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withoutLimit, '   ')).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withoutLimit, 'unknown')).toBe(false);
  });

  it('returns false when plan is unknown even if positive limits exist', () => {
    const withMonthlyLimit = makeXaiBilling({ monthlyLimitCents: 10_000 });
    const withOnDemandLimit = makeXaiBilling({ onDemandCapCents: 5_000 });
    expect(hasConfirmedXaiBillingEntitlement(withMonthlyLimit, null)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withMonthlyLimit, undefined)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withMonthlyLimit, 'unknown')).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withOnDemandLimit, null)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withOnDemandLimit, undefined)).toBe(false);
    expect(hasConfirmedXaiBillingEntitlement(withOnDemandLimit, 'unknown')).toBe(false);
  });
});

describe('resolveAccountQuota passive Claude snapshots', () => {
  const makeClaudeSnapshot = (
    overrides: Partial<AccountQuotaSnapshotWindow> = {}
  ): AccountQuotaSnapshotWindow => ({
    provider_window_id: 'five-hour',
    window_kind: 'five_hour',
    window_mode: 'fixed',
    model_scope_kind: 'all',
    source: 'response_header',
    observed_at_ms: 2_000,
    boundary_accuracy: 'derived',
    duration_seconds: 18_000,
    cycle_start_ms: 1_794_524_400_000,
    cycle_end_ms: 1_794_542_400_000,
    used_percent: 28,
    remaining_percent: 72,
    stale: false,
    availability: 'active',
    ...overrides,
  });

  it('computes summary health from passive five-hour and seven-day snapshots before manual refresh', () => {
    const file = {
      name: 'claude-passive.json',
      type: 'claude',
      provider: 'claude',
      auth_index: 'auth-c1',
    } as AuthFileItem;
    const selectionKey = getAuthFileSelectionKey(file);
    const summary = resolveAccountQuota(file, emptyStores(), {
      claudeQuotaSnapshotsBySelectionKey: new Map([
        [
          selectionKey,
          [
            makeClaudeSnapshot({ provider_window_id: 'five-hour', used_percent: 0, remaining_percent: 100 }),
            makeClaudeSnapshot({
              provider_window_id: 'seven-day',
              window_kind: 'weekly',
              duration_seconds: 604_800,
              used_percent: 32,
              remaining_percent: 68,
            }),
            makeClaudeSnapshot({
              provider_window_id: 'extra-usage',
              window_kind: 'billing',
              window_mode: 'non_window',
              used_percent: 99,
              remaining_percent: 1,
            }),
            makeClaudeSnapshot({
              provider_window_id: 'weekly-scoped-sonnet',
              window_kind: 'weekly',
              model_scope_kind: 'models',
              model_ids: ['claude-sonnet'],
              used_percent: 100,
              remaining_percent: 0,
            }),
          ],
        ],
      ]),
    });

    expect(summary).toMatchObject({
      status: 'ok',
      usedPercent: 32,
      remainingPercent: 68,
      source: 'observed-header',
      observedAtMs: 2_000,
      observedQuotaAtMs: 2_000,
    });
  });

  it('preserves manual 401/403 auth errors over passive Claude snapshots', () => {
    const file = {
      name: 'claude-auth-fail.json',
      type: 'claude',
      provider: 'claude',
      auth_index: 'auth-c2',
    } as AuthFileItem;
    const selectionKey = getAuthFileSelectionKey(file);
    const stores = emptyStores();
    stores.claudeQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'error',
      error: 'Unauthorized',
      errorStatus: 401,
      failedAtMs: 5_000,
      windows: [],
    };

    const summary = resolveAccountQuota(file, stores, {
      claudeQuotaSnapshotsBySelectionKey: new Map([[selectionKey, [makeClaudeSnapshot()]]]),
    });

    expect(summary.status).toBe('error');
    expect(summary.errorStatus).toBe(401);
  });

  it('keeps disabled Claude credentials disabled while displaying known snapshot percentages', () => {
    const file = {
      name: 'claude-disabled.json',
      type: 'claude',
      provider: 'claude',
      auth_index: 'auth-c3',
      disabled: true,
    } as AuthFileItem;
    const selectionKey = getAuthFileSelectionKey(file);

    const summary = resolveAccountQuota(file, emptyStores(), {
      claudeQuotaSnapshotsBySelectionKey: new Map([
        [selectionKey, [makeClaudeSnapshot({ used_percent: 100, remaining_percent: 0 })]],
      ]),
    });

    expect(summary).toMatchObject({
      status: 'disabled',
      usedPercent: 100,
      remainingPercent: 0,
      source: 'observed-header',
    });
  });

  it('clears cached 100% Claude summary on a newer boundary-only rollover and adopts fresh progress', () => {
    const file = {
      name: 'claude-rollover.json',
      type: 'claude',
      provider: 'claude',
      auth_index: 'auth-c4',
    } as AuthFileItem;
    const selectionKey = getAuthFileSelectionKey(file);
    const oldCycleEnd = 1_794_542_400_000;
    const newCycleEnd = oldCycleEnd + 18_000_000;
    const stores = emptyStores();
    stores.claudeQuota[file.name] = {
      ...buildQuotaCredentialIdentity(file),
      status: 'success',
      fetchedAtMs: oldCycleEnd - 60_000,
      windows: [
        {
          id: 'five-hour',
          label: '5-hour limit',
          usedPercent: 100,
          resetLabel: 'old-reset',
          resetAtMs: oldCycleEnd,
          resetAccuracy: 'exact',
        },
      ],
    };

    const rolloverOnlySummary = resolveAccountQuota(file, stores, {
      claudeQuotaSnapshotsBySelectionKey: new Map([
        [
          selectionKey,
          [
            makeClaudeSnapshot({
              observed_at_ms: oldCycleEnd + 30_000,
              cycle_start_ms: oldCycleEnd,
              cycle_end_ms: newCycleEnd,
              used_percent: undefined,
              remaining_percent: undefined,
              field_sources: {
                boundary: { source: 'response_header', observed_at_ms: oldCycleEnd + 30_000 },
              },
            }),
          ],
        ],
      ]),
    });
    expect(rolloverOnlySummary.usedPercent).toBeNull();
    expect(rolloverOnlySummary.remainingPercent).toBeNull();

    const freshSummary = resolveAccountQuota(file, stores, {
      claudeQuotaSnapshotsBySelectionKey: new Map([
        [
          selectionKey,
          [
            makeClaudeSnapshot({
              observed_at_ms: oldCycleEnd + 60_000,
              cycle_start_ms: oldCycleEnd,
              cycle_end_ms: newCycleEnd,
              used_percent: 12,
              remaining_percent: 88,
              field_sources: {
                quota: { source: 'response_header', observed_at_ms: oldCycleEnd + 60_000 },
                boundary: { source: 'response_header', observed_at_ms: oldCycleEnd + 30_000 },
              },
            }),
          ],
        ],
      ]),
    });
    expect(freshSummary).toMatchObject({
      status: 'ok',
      usedPercent: 12,
      remainingPercent: 88,
    });
  });
});

describe('readAuthFileCredentialRefreshAtMs and readAuthFileVerifiedAuthAtMs', () => {
  it('keeps readAuthFileCredentialRefreshAtMs restricted to explicit last_refresh fields', () => {
    const explicitRefreshIso = '2026-12-27T11:00:00Z';
    const explicitRefreshMs = Date.parse(explicitRefreshIso);
    const verifiedIso = '2026-12-27T14:00:00Z';

    expect(
      readAuthFileCredentialRefreshAtMs({
        name: 'codex-explicit-refresh.json',
        type: 'codex',
        status: 'error',
        last_refresh: explicitRefreshIso,
      })
    ).toBe(explicitRefreshMs);

    // Adoption, disk modtime, and verification timestamps never leak into explicit credentialRefreshAtMs.
    expect(
      readAuthFileCredentialRefreshAtMs({
        name: 'codex-no-last-refresh.json',
        type: 'codex',
        status: 'active',
        adopted: true,
        adopted_at: verifiedIso,
        modtime: verifiedIso,
        updated_at: verifiedIso,
        renewal_verified: true,
        last_renewal_verified_at: verifiedIso,
        inference_verified: true,
        last_inference_verified_at: verifiedIso,
      })
    ).toBeNull();
  });

  it('does not infer verification from adopted_at or modtime across restarts, missing files, or metadata edits', () => {
    const metadataEditIso = '2026-12-27T10:05:00Z';
    const restartIso = '2026-12-27T10:10:00Z';

    // Metadata-only edit after a failure followed by a CPA restart must never emit a cutoff.
    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-meta-then-restart.json',
        type: 'codex',
        status: 'active',
        source: 'file',
        size: 1024,
        adopted: true,
        adopted_at: restartIso,
        updated_at: restartIso,
        modtime: metadataEditIso,
      })
    ).toBeNull();

    // Missing or un-statted file on restart where CPA leaves modtime = runtime updated_at must fail closed.
    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-unstat-restart.json',
        type: 'codex',
        status: 'active',
        source: 'memory',
        size: 0,
        adopted: true,
        adopted_at: restartIso,
        updated_at: restartIso,
        modtime: restartIso,
      })
    ).toBeNull();

    // Unverified live adoption (even with matching modtime and adopted_at) does not claim verification.
    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-adopted-only.json',
        type: 'codex',
        status: 'active',
        source: 'file',
        size: 1024,
        adopted: true,
        adopted_at: restartIso,
        modtime: restartIso,
      })
    ).toBeNull();
  });

  it('returns the newest healthy CPA v8 renewal_verified or inference_verified timestamp', () => {
    const renewalMs = Date.parse('2026-12-27T14:00:00Z');
    const inferenceMs = Date.parse('2026-12-27T15:00:00Z');

    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-renewed.json',
        type: 'codex',
        status: 'active',
        renewal_verified: true,
        last_renewal_verified_at: '2026-12-27T14:00:00Z',
      })
    ).toBe(renewalMs);

    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-inferred.json',
        type: 'codex',
        status: 'active',
        renewal_verified: 'true',
        last_renewal_verified_at: '2026-12-27T14:00:00Z',
        inference_verified: 'true',
        last_inference_verified_at: '2026-12-27T15:00:00Z',
      })
    ).toBe(inferenceMs);

    expect(
      readAuthFileVerifiedAuthAtMs({
        name: 'codex-unverified.json',
        type: 'codex',
        status: 'active',
        renewal_verified: false,
        last_renewal_verified_at: '2026-12-27T14:00:00Z',
        inference_verified: false,
        last_inference_verified_at: '2026-12-27T15:00:00Z',
      })
    ).toBeNull();
  });

  it('ignores verification timestamps when credential reports unhealthy, sign-in-required, or credential_saved state', () => {
    const base: AuthFileItem = {
      name: 'codex-unhealthy.json',
      type: 'codex',
      status: 'active',
      renewal_verified: true,
      last_renewal_verified_at: '2026-12-27T12:00:05Z',
      inference_verified: true,
      last_inference_verified_at: '2026-12-27T12:00:06Z',
    };

    expect(readAuthFileVerifiedAuthAtMs({ ...base, requires_sign_in: true })).toBeNull();
    expect(readAuthFileVerifiedAuthAtMs({ ...base, requires_sign_in: 'true' })).toBeNull();
    expect(
      readAuthFileVerifiedAuthAtMs({ ...base, recovery_stage: 'sign_in_required' })
    ).toBeNull();
    expect(
      readAuthFileVerifiedAuthAtMs({ ...base, recovery_stage: 'credential_saved' })
    ).toBeNull();
    expect(readAuthFileVerifiedAuthAtMs({ ...base, disabled: true })).toBeNull();
    expect(readAuthFileVerifiedAuthAtMs({ ...base, unavailable: true })).toBeNull();
    expect(readAuthFileVerifiedAuthAtMs({ ...base, status: 'error' })).toBeNull();
    expect(
      readAuthFileVerifiedAuthAtMs({ ...base, status_message: 'HTTP 401 token_revoked' })
    ).toBeNull();
    expect(
      readAuthFileVerifiedAuthAtMs({ ...base, refresh_error: { code: 'token_revoked' } })
    ).toBeNull();
  });

  it('distinguishes CPA v8 verified automatic token renewals from external reauth across second and millisecond precision', () => {
    const refreshSecMs = Date.parse('2026-12-31T04:30:05Z');
    const refreshNanoMs = refreshSecMs + 850;
    const modtimeMs = refreshSecMs + 2_200;

    const adoptedAtMs = Date.parse('2026-12-31T04:10:00Z');
    const autoRefreshed: AuthFileItem = {
      name: 'codex-auto.json',
      type: 'codex',
      status: 'active',
      adopted_at: new Date(adoptedAtMs).toISOString(),
      last_refresh: new Date(refreshNanoMs).toISOString(),
      modtime: new Date(modtimeMs).toISOString(),
      renewal_verified: true,
      last_renewal_verified_at: new Date(refreshSecMs).toISOString(),
    };
    expect(isAuthFileVerifiedAutomaticRefresh(autoRefreshed)).toBe(true);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(autoRefreshed)).toBe(0);
    expect(readAuthFileCredentialRefreshAtMs(autoRefreshed)).toBe(modtimeMs);

    // A refresh in the very next second (even <1000ms after last_renewal_verified_at) is NOT the same renewal
    const nextSecondRefresh: AuthFileItem = {
      ...autoRefreshed,
      last_refresh: new Date(refreshSecMs + 1_050).toISOString(),
    };
    expect(isAuthFileVerifiedAutomaticRefresh(nextSecondRefresh)).toBe(false);

    const staleRenewalBeforeReauth: AuthFileItem = {
      ...autoRefreshed,
      last_refresh: new Date(refreshSecMs + 10_000).toISOString(),
    };
    expect(isAuthFileVerifiedAutomaticRefresh(staleRenewalBeforeReauth)).toBe(false);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(staleRenewalBeforeReauth)).toBe(
      refreshSecMs + 10_000
    );

    const unverifiedExternalReauth: AuthFileItem = {
      name: 'claude-reauth.json',
      type: 'claude',
      status: 'active',
      last_refresh: new Date(refreshNanoMs).toISOString(),
      renewal_verified: false,
    };
    expect(isAuthFileVerifiedAutomaticRefresh(unverifiedExternalReauth)).toBe(false);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(unverifiedExternalReauth)).toBe(
      refreshNanoMs
    );

    const failedAutoRefresh: AuthFileItem = {
      ...autoRefreshed,
      refresh_error: { code: 'invalid_grant' },
    };
    expect(isAuthFileVerifiedAutomaticRefresh(failedAutoRefresh)).toBe(false);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(failedAutoRefresh)).toBe(modtimeMs);

    // Intermediate external replacement (T0 old last_refresh < T2 adopted_at with matching modtime, unverified)
    const oldRefreshMs = Date.parse('2026-12-31T02:00:00Z');
    const replacedAtMs = Date.parse('2026-12-31T04:00:00Z');
    const externallyReplacedWithOldRefresh: AuthFileItem = {
      name: 'codex-external-replace.json',
      type: 'codex',
      status: 'active',
      last_refresh: new Date(oldRefreshMs).toISOString(),
      adopted_at: new Date(replacedAtMs).toISOString(),
      modtime: new Date(replacedAtMs).toISOString(),
      renewal_verified: false,
    };
    expect(isAuthFileVerifiedAutomaticRefresh(externallyReplacedWithOldRefresh)).toBe(false);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(externallyReplacedWithOldRefresh)).toBe(
      replacedAtMs
    );

    // Normal CPA restart of an untouched file keeps old modtime behind boot-time adopted_at
    // even if runtime updated_at later advances.
    const restartedUnchangedFile: AuthFileItem = {
      name: 'codex-cpa-restart.json',
      type: 'codex',
      status: 'active',
      last_refresh: new Date(oldRefreshMs).toISOString(),
      modtime: new Date(oldRefreshMs + 500).toISOString(),
      updated_at: new Date(replacedAtMs + 5_000).toISOString(),
      adopted_at: new Date(replacedAtMs).toISOString(),
      renewal_verified: false,
    };
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(restartedUnchangedFile)).toBe(
      oldRefreshMs + 500
    );

    // First verified automatic renewal after a CPA restart: CPA stamps AdoptedAt = now
    // alongside LastRenewalVerifiedAt = now and LastRefreshedAt = now on an unchanged disk file.
    const firstRenewalAfterRestart: AuthFileItem = {
      name: 'codex-first-renewal-after-restart.json',
      type: 'codex',
      status: 'active',
      adopted_at: new Date(refreshSecMs).toISOString(),
      last_refresh: new Date(refreshNanoMs).toISOString(),
      modtime: new Date(modtimeMs).toISOString(),
      updated_at: new Date(modtimeMs).toISOString(),
      renewal_verified: true,
      last_renewal_verified_at: new Date(refreshSecMs).toISOString(),
    };
    expect(isAuthFileVerifiedAutomaticRefresh(firstRenewalAfterRestart)).toBe(true);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(firstRenewalAfterRestart)).toBe(0);
    expect(readAuthFileCredentialRefreshAtMs(firstRenewalAfterRestart)).toBe(modtimeMs);

    // Second verified automatic renewal after CPA restart: CPA preserves AdoptedAt = T3
    // while advancing last_refresh, last_renewal_verified_at, and modtime to T4.
    const secondRefreshSecMs = Date.parse('2026-12-31T05:30:05Z');
    const secondRefreshNanoMs = secondRefreshSecMs + 400;
    const secondRenewalAfterRestart: AuthFileItem = {
      name: 'codex-second-renewal-after-restart.json',
      type: 'codex',
      status: 'active',
      adopted_at: new Date(refreshSecMs).toISOString(),
      last_refresh: new Date(secondRefreshNanoMs).toISOString(),
      modtime: new Date(secondRefreshNanoMs + 300).toISOString(),
      updated_at: new Date(secondRefreshNanoMs + 300).toISOString(),
      renewal_verified: true,
      last_renewal_verified_at: new Date(secondRefreshSecMs).toISOString(),
    };
    expect(isAuthFileVerifiedAutomaticRefresh(secondRenewalAfterRestart)).toBe(true);
    expect(readAuthFileAvailabilityRefreshBoundaryAtMs(secondRenewalAfterRestart)).toBe(0);
    expect(readAuthFileCredentialRefreshAtMs(secondRenewalAfterRestart)).toBe(
      secondRefreshNanoMs + 300
    );
  });
});
