import { describe, expect, it } from 'vitest';
import type {
  AccountQuotaSnapshotCycle,
  AccountQuotaSnapshotWindow,
} from '@/services/api/usageService';
import { CODEX_SPARK_MODEL_ID } from '@/utils/quota/codexQuota';
import { shouldAutoFetchCodexResetCreditDetails } from '@/utils/quota/resetCredits';
import { CODEX_CONFIG } from '@/components/quota/quotaConfigs';
import type { CodexQuotaData } from '@/utils/quota/providerRequests';
import type {
  AccountQuotaCycleDefinition,
  AccountQuotaWindowDefinition,
} from './accountQuotaWindowDefinitions';
import {
  buildAccountQuotaSnapshotQueryAccounts,
  buildAccountQuotaSnapshotWriteEntries,
  extractPlanTypeFromQuotaSnapshots,
  getConfirmedApiQueryQuotaSnapshotAtMs,
  mergeCodexResetCreditsFromQuotaSnapshots,
  mergeAccountQuotaSnapshotWindows,
} from './accountQuotaSnapshots';
import type { AccountRow } from './accountRows';
import {
  buildAccountQuotaDisplayWindow,
  buildGenericQuotaDisplayWindows,
  getAccountQuotaSemanticGroup,
  type AccountQuotaDisplayWindow,
} from './accountQuotaDisplayWindows';
import {
  buildAccountQuotaUsageRanges,
  buildAccountQuotaWindowDefinitions,
} from './accountQuotaWindowDefinitions';
import { buildAccountSubscriptionPresentation } from './accountSubscriptionPresentation';

const makeDefinition = (
  overrides: Partial<AccountQuotaWindowDefinition> = {}
): AccountQuotaWindowDefinition => ({
  key: 'five-hour',
  providerWindowId: 'five-hour',
  provider: 'codex',
  label: '5H',
  kind: 'five_hour',
  windowMode: 'fixed',
  modelScope: { kind: 'all', complete: true },
  observationSource: 'api_query',
  observedAtMs: 10_000,
  quotaProgressObservedAtMs: 10_000,
  boundaryAccuracy: 'exact',
  cycleStartMs: 1_000,
  cycleEndMs: 19_001_000,
  durationSeconds: 19_000,
  remainingPercent: 80,
  usedPercent: 20,
  stale: false,
  display: {
    key: 'five-hour',
    label: '5H',
    kind: 'five_hour',
    remainingPercent: 80,
    usedPercent: 20,
    resetLabel: '-',
    resetAccuracy: 'exact',
    limitWindowSeconds: 19_000,
    resetAtMs: 19_001_000,
    fromMs: 1_000,
    toMs: 10_000,
    source: 'codex',
    observedAtMs: 10_000,
    quotaProgressObservedAtMs: 10_000,
  },
  ...overrides,
});

const makeSnapshot = (
  overrides: Partial<AccountQuotaSnapshotWindow> = {}
): AccountQuotaSnapshotWindow => ({
  provider_window_id: 'five-hour',
  window_kind: 'five_hour',
  window_mode: 'fixed',
  model_scope_kind: 'all',
  source: 'response_header',
  observed_at_ms: 20_000,
  boundary_accuracy: 'derived',
  cycle_start_ms: 1_000,
  cycle_end_ms: 19_001_000,
  duration_seconds: 19_000,
  used_percent: 35,
  remaining_percent: 65,
  stale: false,
  ...overrides,
});

const makeSnapshotCycle = (
  overrides: Partial<AccountQuotaSnapshotCycle> = {}
): AccountQuotaSnapshotCycle => ({
  id: 10,
  activation_id: 1,
  state: 'active',
  scheduled_start_ms: 1_000,
  scheduled_end_ms: 19_001_000,
  actual_start_ms: 1_000,
  duration_seconds: 19_000,
  boundary_accuracy: 'exact',
  forecast_eligible: true,
  ...overrides,
});

const makeDefinitionCycle = (
  overrides: Partial<AccountQuotaCycleDefinition> = {}
): AccountQuotaCycleDefinition => ({
  id: 10,
  activationId: 1,
  state: 'active',
  scheduledStartMs: 1_000,
  scheduledEndMs: 19_001_000,
  actualStartMs: 1_000,
  actualEndMs: null,
  durationSeconds: 19_000,
  boundaryAccuracy: 'exact',
  endReason: '',
  parentCycleId: null,
  forecastEligible: true,
  ...overrides,
});

const makeSnapshotRow = (provider: 'codex' | 'antigravity' = 'codex'): AccountRow =>
  ({
    selectionKey: `${provider}.json\u0000auth-1`,
    fileName: `${provider}.json`,
    provider,
    authIndex: 'auth-1',
    accountLabel: 'user@example.com',
    raw: {
      name: `${provider}.json`,
      provider,
      type: provider,
      auth_index: 'auth-1',
      account: 'user@example.com',
    },
  }) as unknown as AccountRow;

describe('account quota snapshots', () => {
  it.each([null, 'scheduled', 'provider_reset'] as const)(
    'clears idle sliding boundaries and retains previous cycle %s',
    (endReason) => {
      const liveReset = Date.parse('2026-12-25T14:05:00Z');
      const previousStart = Date.parse('2026-12-25T04:00:00Z');
      const previousEnd = Date.parse('2026-12-25T09:00:00Z');
      const live = makeDefinition({
        cycleEndMs: liveReset,
        display: { ...makeDefinition().display, resetAtMs: liveReset, resetLabel: 'sliding' },
      });
      const snapshot = makeSnapshot({
        logical_window_id: 1,
        availability: 'active',
        current_cycle: null as unknown as AccountQuotaSnapshotCycle,
        previous_cycle: endReason
          ? makeSnapshotCycle({
              state: 'closed',
              actual_start_ms: previousStart,
              actual_end_ms: previousEnd,
              end_reason: endReason,
            })
          : undefined,
        boundary_accuracy: 'unknown',
        cycle_end_ms: liveReset,
        used_percent: 0,
      });
      for (const definitions of [[live], []]) {
        const [merged] = mergeAccountQuotaSnapshotWindows(definitions, [snapshot], {
          provider: 'codex',
        });
        expect(merged).toMatchObject({
          cycleStartMs: null,
          cycleEndMs: null,
          currentCycle: null,
          display: { resetAtMs: null, resetLabel: '-', fromMs: null, toMs: null },
        });
        const ranges = buildAccountQuotaUsageRanges(merged, liveReset);
        expect(ranges.some((range) => range.period === 'current')).toBe(false);
        if (endReason) {
          expect(merged.previousCycle).toMatchObject({
            endReason,
            actualStartMs: previousStart,
            actualEndMs: previousEnd,
          });
          expect(ranges).toEqual([{ period: 'previous', fromMs: previousStart, toMs: previousEnd }]);
        } else {
          expect(merged.previousCycle).toBeNull();
          expect(ranges).toEqual([]);
        }
      }
    }
  );

  it('restores a confirmed current cycle after an idle snapshot', () => {
    const start = Date.parse('2026-12-25T10:00:00Z');
    const end = Date.parse('2026-12-25T15:00:00Z');
    const [idle] = mergeAccountQuotaSnapshotWindows(
      [makeDefinition()],
      [makeSnapshot({
        availability: 'active',
        current_cycle: null as unknown as AccountQuotaSnapshotCycle,
        boundary_accuracy: 'unknown',
      })]
    );
    const [confirmed] = mergeAccountQuotaSnapshotWindows(
      [idle],
      [makeSnapshot({
        observed_at_ms: 30_000,
        availability: 'active',
        current_cycle: makeSnapshotCycle({ actual_start_ms: start, scheduled_end_ms: end }),
      })]
    );
    expect(confirmed).toMatchObject({
      cycleStartMs: start,
      cycleEndMs: end,
      display: { resetAtMs: end },
    });
    expect(buildAccountQuotaUsageRanges(confirmed, start + 60_000)).toContainEqual({
      period: 'current',
      fromMs: start,
      toMs: start + 60_000,
    });
  });

  it('keeps live reset times without lifecycle evidence, for unknown availability, degraded sync, or rolling windows', () => {
    const live = makeDefinition({ display: { ...makeDefinition().display, resetAtMs: 50_000 } });
    const [standalone] = mergeAccountQuotaSnapshotWindows(
      [live],
      [makeSnapshot({ boundary_accuracy: 'unknown' })]
    );
    expect(standalone.display.resetAtMs).toBe(50_000);
    const [unknownAvailability] = mergeAccountQuotaSnapshotWindows(
      [live],
      [makeSnapshot({ availability: 'unknown', boundary_accuracy: 'unknown' })]
    );
    expect(unknownAvailability.display.resetAtMs).toBe(50_000);
    expect(unknownAvailability.currentCycle).toBeUndefined();
    expect(unknownAvailability.previousCycle).toBeUndefined();
    const [rolling] = mergeAccountQuotaSnapshotWindows([live], [makeSnapshot({
      window_mode: 'rolling',
      availability: 'active',
      boundary_accuracy: 'unknown',
      cycle_end_ms: 60_000,
    })]);
    expect(rolling.cycleEndMs).toBe(60_000);
    expect(rolling.display.resetAtMs).toBe(50_000);
    const liveWithBounds = makeDefinition({
      cycleStartMs: 20_000,
      cycleEndMs: 50_000,
      display: { ...makeDefinition().display, resetAtMs: 50_000 },
    });
    const [unavailable] = mergeAccountQuotaSnapshotWindows(
      [{ ...liveWithBounds, snapshotUnavailable: true }],
      [makeSnapshot({ availability: 'active', boundary_accuracy: 'unknown', cycle_end_ms: 99_000 })]
    );
    expect(unavailable.cycleEndMs).toBe(50_000);
    expect(unavailable.display.resetAtMs).toBe(50_000);
    const [degradedOption] = mergeAccountQuotaSnapshotWindows(
      [liveWithBounds],
      [makeSnapshot({
        observed_at_ms: liveWithBounds.observedAtMs ?? 10_000,
        availability: 'active',
        current_cycle: null as unknown as AccountQuotaSnapshotCycle,
        boundary_accuracy: 'unknown',
        cycle_start_ms: 81_000,
        cycle_end_ms: 99_000,
      })],
      { snapshotUnavailable: true }
    );
    expect(degradedOption.cycleEndMs).toBe(50_000);
    expect(degradedOption.display.resetAtMs).toBe(50_000);
    expect(degradedOption.cycleEndMs ?? degradedOption.display.resetAtMs).toBe(50_000);
  });

  it('clears provisional calendar cycle boundaries', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows([makeDefinition()], [makeSnapshot({
      window_mode: 'calendar',
      availability: 'active',
      current_cycle: makeSnapshotCycle({ state: 'provisional', boundary_accuracy: 'unknown' }),
    })]);
    expect(merged).toMatchObject({
      cycleStartMs: null,
      cycleEndMs: null,
      display: { resetAtMs: null, resetLabel: '-' },
    });
    expect(buildAccountQuotaUsageRanges(merged, 20_000)).toEqual([]);
  });

  it('overlays server provenance, boundaries, scope, and stale state', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [makeDefinition()],
      [
        makeSnapshot({
          stale: true,
        }),
      ]
    );

    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      observationSource: 'response_header',
      boundaryAccuracy: 'derived',
      stale: true,
      modelScope: { kind: 'all', complete: true },
    });
  });

  it('preserves quota progress provenance when a newer snapshot only provides metadata', () => {
    const definition = makeDefinition({
      observedAtMs: 1_000,
      quotaProgressObservedAtMs: 1_000,
      currentCycle: makeDefinitionCycle(),
      remainingPercent: 50,
      usedPercent: 50,
      display: {
        ...makeDefinition().display,
        observedAtMs: 1_000,
        quotaProgressObservedAtMs: 1_000,
        remainingPercent: 50,
        usedPercent: 50,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: undefined,
          remaining_percent: undefined,
          availability: 'active',
          field_sources: {
            quota: { source: 'response_header', observed_at_ms: 2_000 },
          },
          current_cycle: makeSnapshotCycle(),
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 2_000,
      usedPercent: 50,
      remainingPercent: 50,
      quotaProgressObservedAtMs: 1_000,
      display: {
        observedAtMs: 2_000,
        usedPercent: 50,
        remainingPercent: 50,
        quotaProgressObservedAtMs: 1_000,
      },
    });
  });

  it('uses field-level quota provenance for new snapshot progress', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 3_000,
      used_percent: 60,
      remaining_percent: 40,
      field_sources: {
        quota: { source: 'api_query', observed_at_ms: 2_000 },
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [makeDefinition({ observedAtMs: 1_000, quotaProgressObservedAtMs: 1_000 })],
      [snapshot]
    );

    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
    });

    const [snapshotOnly] = mergeAccountQuotaSnapshotWindows([], [snapshot]);
    expect(snapshotOnly).toMatchObject({
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
      display: { quotaProgressObservedAtMs: 2_000 },
    });
  });

  it.each([
    { label: 'cycle id', id: 11, activationId: 1, cycle: { id: 11 } },
    { label: 'activation id', id: 10, activationId: 2, cycle: { activation_id: 2 } },
  ])(
    'does not inherit quota across a different lifecycle $label',
    ({ cycle, id, activationId }) => {
      const [merged] = mergeAccountQuotaSnapshotWindows(
        [
          makeDefinition({
            observedAtMs: 1_000,
            usedPercent: 95,
            remainingPercent: 5,
            currentCycle: makeDefinitionCycle(),
          }),
        ],
        [
          makeSnapshot({
            observed_at_ms: 2_000,
            used_percent: undefined,
            remaining_percent: undefined,
            current_cycle: makeSnapshotCycle(cycle),
          }),
        ]
      );

      expect(merged).toMatchObject({
        usedPercent: null,
        remainingPercent: null,
        quotaProgressObservedAtMs: null,
        currentCycle: { id, activationId },
      });
    }
  );

  it('does not let an older different-cycle used snapshot supersede newer live quota', () => {
    const definition = makeDefinition({
      observedAtMs: 3_000,
      quotaProgressObservedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      currentCycle: makeDefinitionCycle({ id: 11 }),
      display: {
        ...makeDefinition().display,
        observedAtMs: 3_000,
        quotaProgressObservedAtMs: 3_000,
        usedPercent: 3,
        remainingPercent: 97,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: 95,
          remaining_percent: 5,
          current_cycle: makeSnapshotCycle({ id: 10 }),
        }),
      ]
    );

    expect(merged).toBe(definition);
    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      quotaProgressObservedAtMs: 3_000,
      currentCycle: { id: 11 },
    });
  });

  it('does not let an older different-cycle remaining snapshot clear newer live quota', () => {
    const definition = makeDefinition({
      observedAtMs: 3_000,
      quotaProgressObservedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      currentCycle: makeDefinitionCycle({ id: 11 }),
      display: {
        ...makeDefinition().display,
        observedAtMs: 3_000,
        quotaProgressObservedAtMs: 3_000,
        usedPercent: 3,
        remainingPercent: 97,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: undefined,
          remaining_percent: 40,
          current_cycle: makeSnapshotCycle({ id: 10 }),
        }),
      ]
    );

    expect(merged).toBe(definition);
    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      quotaProgressObservedAtMs: 3_000,
      currentCycle: { id: 11 },
    });
  });

  it('does not let an older different-cycle metadata snapshot clear newer live quota', () => {
    const definition = makeDefinition({
      observedAtMs: 3_000,
      quotaProgressObservedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      currentCycle: makeDefinitionCycle({ id: 11 }),
      display: {
        ...makeDefinition().display,
        observedAtMs: 3_000,
        quotaProgressObservedAtMs: 3_000,
        usedPercent: 3,
        remainingPercent: 97,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: undefined,
          remaining_percent: undefined,
          current_cycle: makeSnapshotCycle({ id: 10 }),
        }),
      ]
    );

    expect(merged).toBe(definition);
    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 3,
      remainingPercent: 97,
      quotaProgressObservedAtMs: 3_000,
      currentCycle: { id: 11 },
    });
  });

  it('does not let an older boundary-only cycle snapshot supersede newer live quota', () => {
    const oldCycleStartMs = 1_700_000_000_000;
    const oldCycleEndMs = oldCycleStartMs + 5 * 60 * 60 * 1000;
    const newCycleStartMs = oldCycleEndMs;
    const newCycleEndMs = newCycleStartMs + 5 * 60 * 60 * 1000;
    const definition = makeDefinition({
      observedAtMs: newCycleStartMs + 1_000,
      quotaProgressObservedAtMs: newCycleStartMs + 1_000,
      usedPercent: 3,
      remainingPercent: 97,
      cycleStartMs: newCycleStartMs,
      cycleEndMs: newCycleEndMs,
      durationSeconds: 18_000,
      currentCycle: undefined,
      display: {
        ...makeDefinition().display,
        observedAtMs: newCycleStartMs + 1_000,
        quotaProgressObservedAtMs: newCycleStartMs + 1_000,
        usedPercent: 3,
        remainingPercent: 97,
        resetAtMs: newCycleEndMs,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: oldCycleStartMs + 1_000,
          cycle_start_ms: oldCycleStartMs,
          cycle_end_ms: oldCycleEndMs,
          duration_seconds: 18_000,
          used_percent: undefined,
          remaining_percent: undefined,
          current_cycle: undefined,
        }),
      ]
    );

    expect(merged).toBe(definition);
    expect(merged).toMatchObject({
      observedAtMs: newCycleStartMs + 1_000,
      cycleStartMs: newCycleStartMs,
      cycleEndMs: newCycleEndMs,
      usedPercent: 3,
      remainingPercent: 97,
      quotaProgressObservedAtMs: newCycleStartMs + 1_000,
    });
  });

  it('accepts new-cycle used quota without old-cycle freshness blocking it', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 3_000,
          quotaProgressObservedAtMs: 2_000,
          usedPercent: 95,
          remainingPercent: 5,
          currentCycle: makeDefinitionCycle(),
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 4_000,
          used_percent: 3,
          remaining_percent: 97,
          field_sources: { quota: { source: 'api_query', observed_at_ms: 1_000 } },
          current_cycle: makeSnapshotCycle({ id: 11 }),
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: 3,
      remainingPercent: 97,
      quotaProgressObservedAtMs: 1_000,
      currentCycle: { id: 11 },
    });
  });

  it('keeps only remaining evidence when a new cycle snapshot is remaining-only', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          usedPercent: 95,
          remainingPercent: 5,
          currentCycle: makeDefinitionCycle(),
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          used_percent: undefined,
          remaining_percent: 40,
          current_cycle: makeSnapshotCycle({ id: 11 }),
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: null,
      remainingPercent: 40,
      quotaProgressObservedAtMs: null,
    });
  });

  it('clears all inherited quota for a new-cycle metadata-only snapshot', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          usedPercent: 95,
          remainingPercent: 5,
          currentCycle: makeDefinitionCycle(),
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          used_percent: undefined,
          remaining_percent: undefined,
          current_cycle: makeSnapshotCycle({ id: 11 }),
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: null,
      remainingPercent: null,
      quotaProgressObservedAtMs: null,
    });
  });

  it('clears inherited quota on a boundary-only fixed-window rollover', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 1_000,
          cycleEndMs: 1_000_000,
          durationSeconds: 18_000,
          usedPercent: 95,
          remainingPercent: 5,
          currentCycle: undefined,
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          cycle_start_ms: 1_000_000,
          cycle_end_ms: 19_000_000,
          duration_seconds: 18_000,
          used_percent: undefined,
          remaining_percent: undefined,
          current_cycle: undefined,
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: null,
      remainingPercent: null,
      quotaProgressObservedAtMs: null,
      cycleEndMs: 19_000_000,
    });
  });

  it('clears inherited quota after a materially backward boundary correction', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 1_000,
          quotaProgressObservedAtMs: 1_000,
          cycleEndMs: 2_000_000,
          usedPercent: 60,
          remainingPercent: 40,
          currentCycle: undefined,
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 3_000,
          cycle_start_ms: 1_000,
          cycle_end_ms: 1_000_000,
          used_percent: undefined,
          remaining_percent: undefined,
          boundary_accuracy: 'estimated',
          current_cycle: undefined,
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: null,
      remainingPercent: null,
      quotaProgressObservedAtMs: null,
    });
  });

  it('keeps newer live quota progress when persisted metadata is newer', () => {
    const definition = makeDefinition({
      observedAtMs: 2_500,
      quotaProgressObservedAtMs: 2_500,
      usedPercent: 60,
      remainingPercent: 40,
      display: {
        ...makeDefinition().display,
        observedAtMs: 2_500,
        quotaProgressObservedAtMs: 2_500,
        usedPercent: 60,
        remainingPercent: 40,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          observed_at_ms: 3_000,
          used_percent: 50,
          remaining_percent: 50,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: 2_000 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_500,
      display: {
        observedAtMs: 3_000,
        usedPercent: 60,
        remainingPercent: 40,
        quotaProgressObservedAtMs: 2_500,
      },
    });
  });

  it('keeps newer live metadata while accepting a newer persisted quota field', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 3_000,
          quotaProgressObservedAtMs: 2_000,
          usedPercent: 50,
          remainingPercent: 50,
          display: {
            ...makeDefinition().display,
            observedAtMs: 3_000,
            quotaProgressObservedAtMs: 2_000,
            usedPercent: 50,
            remainingPercent: 50,
          },
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 2_500,
          used_percent: 60,
          remaining_percent: 40,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: 2_500 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_500,
      display: {
        observedAtMs: 3_000,
        usedPercent: 60,
        remainingPercent: 40,
        quotaProgressObservedAtMs: 2_500,
      },
    });
  });

  it('uses newer persisted quota progress when live progress is older', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 2_500,
          quotaProgressObservedAtMs: 1_000,
          usedPercent: 50,
          remainingPercent: 50,
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 3_000,
          used_percent: 60,
          remaining_percent: 40,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: 2_000 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
    });
  });

  it('does not advance quota progress from a remaining-only snapshot', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [makeDefinition({ observedAtMs: 1_000, quotaProgressObservedAtMs: 1_000 })],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: undefined,
          remaining_percent: 40,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: 2_000 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 2_000,
      usedPercent: null,
      remainingPercent: 40,
      quotaProgressObservedAtMs: null,
      display: {
        observedAtMs: 2_000,
        usedPercent: null,
        remainingPercent: 40,
        quotaProgressObservedAtMs: null,
      },
    });

    const [snapshotOnly] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: undefined,
          remaining_percent: 35,
        }),
      ]
    );
    expect(snapshotOnly).toMatchObject({
      usedPercent: null,
      remainingPercent: 35,
      quotaProgressObservedAtMs: null,
      display: {
        usedPercent: null,
        remainingPercent: 35,
        quotaProgressObservedAtMs: null,
      },
    });
  });

  it('does not let stale remaining evidence override a newer live quota pair', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          observedAtMs: 3_000,
          quotaProgressObservedAtMs: 2_500,
          usedPercent: 20,
          remainingPercent: 80,
          display: {
            ...makeDefinition().display,
            observedAtMs: 3_000,
            quotaProgressObservedAtMs: 2_500,
            usedPercent: 20,
            remainingPercent: 80,
          },
        }),
      ],
      [
        makeSnapshot({
          observed_at_ms: 3_000,
          used_percent: undefined,
          remaining_percent: 40,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: 2_000 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      observedAtMs: 3_000,
      usedPercent: 20,
      remainingPercent: 80,
      quotaProgressObservedAtMs: 2_500,
      display: {
        observedAtMs: 3_000,
        usedPercent: 20,
        remainingPercent: 80,
        quotaProgressObservedAtMs: 2_500,
      },
    });
  });

  it('derives the remaining percentage when a newer snapshot only has used percentage', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 2_000,
      used_percent: 60,
      remaining_percent: undefined,
      field_sources: {
        quota: { source: 'api_query', observed_at_ms: 2_000 },
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [makeDefinition({ quotaProgressObservedAtMs: 1_000 })],
      [snapshot]
    );

    expect(merged).toMatchObject({
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
    });

    const [snapshotOnly] = mergeAccountQuotaSnapshotWindows([], [snapshot]);
    expect(snapshotOnly).toMatchObject({
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
    });
  });

  it('restores legacy snapshot quota provenance from the snapshot observation time', () => {
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          observed_at_ms: 2_000,
          used_percent: 60,
          remaining_percent: undefined,
        }),
      ]
    );

    expect(merged).toMatchObject({
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: 2_000,
      display: { quotaProgressObservedAtMs: 2_000 },
    });
  });

  it('preserves non-Codex observedAt compatibility for snapshot write and stale merge', () => {
    const observedAtMs = 3_000;
    const display: AccountQuotaDisplayWindow = buildAccountQuotaDisplayWindow({
      key: 'antigravity-five-hour',
      label: '5H',
      kind: 'five_hour',
      remainingPercent: 40,
      usedPercent: 60,
      resetLabel: '-',
      source: 'antigravity',
      observedAtMs,
    });
    const [definition] = buildAccountQuotaWindowDefinitions([display]);

    expect(definition.quotaProgressObservedAtMs).toBe(observedAtMs);

    const row = makeSnapshotRow('antigravity');
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [definition]]]),
      {
        getObservation: () => ({
          source: 'api_query',
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'antigravity:quota',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(entry.windows[0]).toMatchObject({
      observed_at_ms: observedAtMs,
      used_percent: 60,
      remaining_percent: 40,
    });

    const [merged] = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          provider_window_id: definition.providerWindowId,
          observed_at_ms: 2_000,
          used_percent: 50,
          remaining_percent: 50,
        }),
      ],
      { provider: 'antigravity' }
    );

    expect(merged).toMatchObject({
      observedAtMs: observedAtMs,
      usedPercent: 60,
      remainingPercent: 40,
      quotaProgressObservedAtMs: observedAtMs,
    });
  });

  it('does not persist old quota progress under a newer snapshot observation', () => {
    const row = makeSnapshotRow();
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              observedAtMs: 2_000,
              quotaProgressObservedAtMs: 1_000,
              usedPercent: 50,
              remainingPercent: 50,
            }),
          ],
        ],
      ]),
      {
        getObservation: () => ({
          source: 'response_header',
          source_observation_id: 'header-1',
          observed_at_ms: 2_000,
          inventory_scope_key: 'codex:rate-limits',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(entry.windows[0]).not.toHaveProperty('used_percent');
    expect(entry.windows[0]).not.toHaveProperty('remaining_percent');
    expect(entry.windows[0].observed_at_ms).toBe(2_000);
  });

  it('persists same-observation remaining-only quota without used provenance', () => {
    const row = makeSnapshotRow();
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              observedAtMs: 2_000,
              quotaProgressObservedAtMs: null,
              usedPercent: null,
              remainingPercent: 35,
            }),
          ],
        ],
      ]),
      {
        getObservation: () => ({
          source: 'response_header',
          source_observation_id: 'header-remaining-only',
          observed_at_ms: 2_000,
          inventory_scope_key: 'codex:rate-limits',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(entry.windows[0]).toMatchObject({
      observed_at_ms: 2_000,
      remaining_percent: 35,
    });
    expect(entry.windows[0]).not.toHaveProperty('used_percent');
  });

  it('round-trips remaining-only quota through snapshot write and restore', () => {
    const row = makeSnapshotRow();
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              observedAtMs: 2_000,
              quotaProgressObservedAtMs: null,
              usedPercent: null,
              remainingPercent: 35,
            }),
          ],
        ],
      ]),
      {
        getObservation: () => ({
          source: 'response_header',
          observed_at_ms: 2_000,
          inventory_scope_key: 'codex:rate-limits',
          inventory_mode: 'complete',
        }),
      }
    );
    const snapshot = { ...entry.windows[0], stale: false } as AccountQuotaSnapshotWindow;
    const [restored] = mergeAccountQuotaSnapshotWindows([], [snapshot], { provider: 'codex' });

    expect(restored).toMatchObject({
      observedAtMs: 2_000,
      usedPercent: null,
      remainingPercent: 35,
      quotaProgressObservedAtMs: null,
      display: {
        usedPercent: null,
        remainingPercent: 35,
        quotaProgressObservedAtMs: null,
      },
    });
  });

  it('keeps an unknown-kind fixed interval snapshot in the model semantic group after restore', () => {
    const [restored] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'custom-12h',
          window_kind: 'unknown',
          window_mode: 'fixed',
          model_scope_kind: 'family',
          model_scope_key: 'gemini',
          duration_seconds: 43_200,
          cycle_end_ms: 43_201_000,
        }),
      ],
      { provider: 'antigravity' }
    );

    expect(restored).toMatchObject({
      kind: 'unknown',
      windowMode: 'fixed',
      modelScope: { kind: 'family', key: 'gemini', complete: true },
      display: {
        kind: 'unknown',
        windowMode: 'fixed',
      },
    });
    expect(getAccountQuotaSemanticGroup(restored.display)).toBe('model');
  });

  it('canonicalizes a legacy Claude extra usage snapshot to billing semantics', () => {
    const [restored] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'extra-usage',
          window_kind: 'monthly',
          window_mode: 'unknown',
          model_scope_kind: 'all',
          used_percent: 30,
          remaining_percent: 70,
        }),
      ],
      { provider: 'claude' }
    );

    expect(restored).toMatchObject({
      providerWindowId: 'extra-usage',
      kind: 'billing',
      windowMode: 'non_window',
      remainingPercent: 70,
      display: {
        kind: 'billing',
        windowMode: 'non_window',
        remainingPercent: 70,
      },
    });
    expect(getAccountQuotaSemanticGroup(restored.display)).toBe('other');
  });

  it('keeps live Claude extra usage billing semantics when a legacy snapshot is newer', () => {
    const liveDefinition = makeDefinition({
      key: 'extra-usage',
      providerWindowId: 'extra-usage',
      provider: 'claude',
      kind: 'billing',
      windowMode: 'non_window',
      observedAtMs: 1_000,
      quotaProgressObservedAtMs: 1_000,
      remainingPercent: 80,
      usedPercent: 20,
      display: {
        ...makeDefinition().display,
        key: 'extra-usage',
        kind: 'billing',
        source: 'claude',
        windowMode: 'non_window',
        observedAtMs: 1_000,
        quotaProgressObservedAtMs: 1_000,
        remainingPercent: 80,
        usedPercent: 20,
      },
    });
    const [merged] = mergeAccountQuotaSnapshotWindows(
      [liveDefinition],
      [
        makeSnapshot({
          provider_window_id: 'extra-usage',
          window_kind: 'monthly',
          window_mode: 'unknown',
          model_scope_kind: 'all',
          observed_at_ms: 2_000,
          used_percent: 30,
          remaining_percent: 70,
        }),
      ],
      { provider: 'claude' }
    );

    expect(merged).toMatchObject({
      kind: 'billing',
      windowMode: 'non_window',
      remainingPercent: 70,
      display: {
        kind: 'billing',
        windowMode: 'non_window',
        remainingPercent: 70,
      },
    });
    expect(getAccountQuotaSemanticGroup(merged.display)).toBe('other');
  });

  it('does not restamp remaining-only quota under a newer snapshot observation', () => {
    const row = makeSnapshotRow();
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              observedAtMs: 1_000,
              quotaProgressObservedAtMs: null,
              usedPercent: null,
              remainingPercent: 35,
            }),
          ],
        ],
      ]),
      {
        getObservation: () => ({
          source: 'response_header',
          observed_at_ms: 2_000,
          inventory_scope_key: 'codex:rate-limits',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(entry.windows[0]).toMatchObject({ observed_at_ms: 2_000 });
    expect(entry.windows[0]).not.toHaveProperty('used_percent');
    expect(entry.windows[0]).not.toHaveProperty('remaining_percent');
  });

  it('persists quota progress when its provenance matches the snapshot observation', () => {
    const row = makeSnapshotRow();
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              observedAtMs: 2_000,
              quotaProgressObservedAtMs: 2_000,
              usedPercent: 60,
              remainingPercent: 40,
            }),
          ],
        ],
      ]),
      {
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: 'api-1',
          observed_at_ms: 2_000,
          inventory_scope_key: 'codex:rate-limits',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(entry.windows[0]).toMatchObject({
      observed_at_ms: 2_000,
      used_percent: 60,
      remaining_percent: 40,
    });
  });

  it('merges legacy primary and secondary ids into the current Codex main windows', () => {
    const primary = makeDefinition({
      key: 'five-hour',
      providerWindowId: 'five-hour',
      kind: 'five_hour',
      modelScope: { kind: 'family', key: 'codex_main', complete: true },
    });
    const monthly = makeDefinition({
      key: 'monthly',
      providerWindowId: 'monthly',
      kind: 'monthly',
      modelScope: { kind: 'family', key: 'codex_main', complete: true },
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [primary, monthly],
      [
        makeSnapshot({
          provider_window_id: 'primary',
          window_kind: 'five_hour',
          model_scope_kind: 'all',
          used_percent: 11,
        }),
        makeSnapshot({
          provider_window_id: 'secondary',
          window_kind: 'monthly',
          model_scope_kind: 'all',
          used_percent: 22,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toHaveLength(2);
    expect(merged.find((window) => window.providerWindowId === 'five-hour')).toMatchObject({
      usedPercent: 11,
      modelScope: { kind: 'family', key: 'codex_main', complete: true },
    });
    expect(merged.find((window) => window.providerWindowId === 'monthly')).toMatchObject({
      usedPercent: 22,
      modelScope: { kind: 'family', key: 'codex_main', complete: true },
    });
  });

  it('does not apply Codex legacy suppression rules to another provider', () => {
    const accountWide = makeDefinition({
      key: 'shared-all',
      provider: 'antigravity',
      providerWindowId: 'shared-window',
      modelScope: { kind: 'all', complete: true },
    });
    const scoped = makeDefinition({
      key: 'shared-model',
      provider: 'antigravity',
      providerWindowId: 'shared-window',
      modelScope: { kind: 'models', models: ['model-alpha'], complete: true },
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [accountWide, scoped],
      [
        makeSnapshot({
          provider_window_id: 'shared-window',
          model_scope_kind: 'all',
          used_percent: 12,
        }),
        makeSnapshot({
          provider_window_id: 'shared-window',
          model_scope_kind: 'models',
          model_ids: ['model-alpha'],
          used_percent: 34,
        }),
      ],
      { provider: 'antigravity' }
    );

    expect(merged).toHaveLength(2);
    expect(merged.find((window) => window.key === 'shared-all')?.usedPercent).toBe(12);
    expect(merged.find((window) => window.key === 'shared-model')?.usedPercent).toBe(34);
  });

  it('keeps newer live quota definitions ahead of an older persisted snapshot', () => {
    const definition = makeDefinition({
      observedAtMs: 30_000,
      quotaProgressObservedAtMs: 30_000,
      usedPercent: 12,
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [definition],
      [makeSnapshot({ observed_at_ms: 20_000, used_percent: 91 })]
    );

    expect(merged[0]).toBe(definition);
    expect(merged[0].usedPercent).toBe(12);
  });

  it('uses server lifecycle cycles as the canonical current and previous ranges', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [makeDefinition()],
      [
        makeSnapshot({
          availability: 'active',
          activation_generation: 2,
          relationship_kind: 'concurrent_subwindow',
          container_provider_window_id: 'weekly',
          current_cycle: {
            id: 12,
            activation_id: 8,
            state: 'active',
            scheduled_end_ms: 30_000,
            actual_start_ms: 12_000,
            duration_seconds: 18,
            boundary_accuracy: 'exact',
            parent_cycle_id: 11,
            forecast_eligible: true,
          },
          previous_cycle: {
            id: 10,
            activation_id: 8,
            state: 'closed',
            actual_start_ms: 4_000,
            actual_end_ms: 12_000,
            duration_seconds: 18,
            boundary_accuracy: 'exact',
            end_reason: 'early_reset',
            forecast_eligible: false,
          },
        }),
      ]
    );

    expect(merged[0]).toMatchObject({
      cycleStartMs: 12_000,
      cycleEndMs: 30_000,
      durationSeconds: 18,
      availability: 'active',
      activationGeneration: 2,
      relationshipKind: 'concurrent_subwindow',
      containerProviderWindowId: 'weekly',
      currentCycle: { id: 12, actualStartMs: 12_000, parentCycleId: 11 },
      previousCycle: {
        id: 10,
        actualStartMs: 4_000,
        actualEndMs: 12_000,
        endReason: 'early_reset',
        forecastEligible: false,
      },
    });
  });

  it('does not assign a snapshot to another model-scoped quota item', () => {
    const alpha = makeDefinition({
      key: 'shared-alpha',
      providerWindowId: 'shared-window',
      provider: 'antigravity',
      modelScope: { kind: 'models', models: ['model-alpha'], complete: true },
      usedPercent: 10,
    });
    const beta = makeDefinition({
      key: 'shared-beta',
      providerWindowId: 'shared-window',
      provider: 'antigravity',
      modelScope: { kind: 'models', models: ['model-beta'], complete: true },
      usedPercent: 20,
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [alpha, beta],
      [
        makeSnapshot({
          provider_window_id: 'shared-window',
          model_scope_kind: 'models',
          model_ids: ['model-beta'],
          used_percent: 72,
        }),
        makeSnapshot({
          provider_window_id: 'shared-window',
          model_scope_kind: 'models',
          model_ids: ['model-alpha'],
          used_percent: 31,
        }),
      ]
    );

    expect(merged.find((item) => item.key === 'shared-alpha')?.usedPercent).toBe(31);
    expect(merged.find((item) => item.key === 'shared-beta')?.usedPercent).toBe(72);
  });

  it('round-trips an incomplete model scope without duplicating the live window', () => {
    const incomplete = makeDefinition({
      key: 'shared-incomplete',
      providerWindowId: 'shared-window',
      provider: 'antigravity',
      modelScope: { kind: 'models', models: [], complete: false },
      boundaryAccuracy: 'unknown',
      windowMode: 'unknown',
    });
    const row = {
      selectionKey: 'antigravity.json\u0000auth-1',
      fileName: 'antigravity.json',
      provider: 'antigravity',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'antigravity.json',
        provider: 'antigravity',
        type: 'antigravity',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [incomplete]]]),
      { nowMs: 20_000 }
    );

    expect(entry.windows).toEqual([
      expect.objectContaining({
        provider_window_id: 'shared-window',
        model_scope_kind: 'feature',
        model_scope_key: 'scope_unknown',
        model_ids: undefined,
      }),
    ]);

    const merged = mergeAccountQuotaSnapshotWindows(
      [incomplete],
      [
        makeSnapshot({
          ...entry.windows[0],
          stale: false,
        }),
      ],
      { provider: 'antigravity' }
    );

    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      key: 'shared-incomplete',
      providerWindowId: 'shared-window',
      modelScope: { kind: 'models', models: [], complete: false },
    });
  });

  it('encodes an incomplete all scope as fail-closed feature scope', () => {
    const incomplete = makeDefinition({
      key: 'unknown-window',
      providerWindowId: 'future-feature-weekly-0',
      modelScope: { kind: 'all', complete: false },
      boundaryAccuracy: 'unknown',
      windowMode: 'unknown',
    });
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [incomplete]]]),
      { nowMs: 20_000 }
    );

    expect(entry.windows[0]).toMatchObject({
      model_scope_kind: 'feature',
      model_scope_key: 'scope_unknown',
      model_ids: undefined,
      window_mode: 'unknown',
      boundary_accuracy: 'unknown',
    });

    const merged = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          ...entry.windows[0],
          provider_window_id: 'future-feature-weekly-0',
          window_kind: 'weekly',
          stale: false,
        }),
      ],
      { provider: 'codex' }
    );
    expect(merged).toMatchObject([
      expect.objectContaining({
        providerWindowId: 'future-feature-weekly-0',
        modelScope: { kind: 'models', models: [], complete: false },
      }),
    ]);
  });

  it('suppresses a legacy non-main all-scope snapshot when no replacement is complete', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'fast-coding-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 50,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toEqual([]);
  });

  it('gives snapshot-only model scopes distinct display keys while preserving provider identity', () => {
    const snapshots = [
      makeSnapshot({
        provider_window_id: 'shared-window',
        model_scope_kind: 'models',
        model_ids: ['model-beta'],
      }),
      makeSnapshot({
        provider_window_id: 'shared-window',
        model_scope_kind: 'models',
        model_ids: ['model-alpha'],
      }),
    ];

    const merged = mergeAccountQuotaSnapshotWindows([], snapshots, { provider: 'antigravity' });
    const keys = merged.map((item) => item.key);

    expect(merged).toHaveLength(2);
    expect(new Set(keys).size).toBe(2);
    expect(merged.every((item) => item.providerWindowId === 'shared-window')).toBe(true);
    expect(merged.every((item) => item.display.key === item.key)).toBe(true);
    expect(
      mergeAccountQuotaSnapshotWindows([], [...snapshots].reverse(), {
        provider: 'antigravity',
      })
        .map((item) => item.key)
        .sort()
    ).toEqual([...keys].sort());
  });

  it('suppresses a legacy Spark all-scope snapshot when scoped evidence exists', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'gpt-5-3-codex-spark-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 50,
          observed_at_ms: 10_000,
        }),
        makeSnapshot({
          provider_window_id: 'spark-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'models',
          model_ids: [CODEX_SPARK_MODEL_ID],
          used_percent: 0,
          observed_at_ms: 20_000,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      providerWindowId: 'spark-weekly-0',
      usedPercent: 0,
      modelScope: {
        kind: 'models',
        models: [CODEX_SPARK_MODEL_ID],
        complete: true,
      },
    });
  });

  it('suppresses a legacy display-label Spark snapshot through the live alias', () => {
    const definition = makeDefinition({
      key: 'spark-weekly-0',
      providerWindowId: 'spark-weekly-0',
      provider: 'codex',
      modelScope: {
        kind: 'models',
        models: [CODEX_SPARK_MODEL_ID],
        complete: true,
      },
      providerWindowAliases: ['fast-coding-weekly-0'],
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          provider_window_id: 'fast-coding-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 50,
          observed_at_ms: 10_000,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      providerWindowId: 'spark-weekly-0',
      usedPercent: definition.usedPercent,
      modelScope: definition.modelScope,
    });
  });

  it('suppresses only the matching legacy all-scope snapshot for an incomplete feature', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'future-feature-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 50,
          observed_at_ms: 10_000,
        }),
        makeSnapshot({
          provider_window_id: 'future-feature-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'feature',
          model_scope_key: 'future_feature',
          used_percent: 0,
          observed_at_ms: 20_000,
        }),
        makeSnapshot({
          provider_window_id: 'other-feature-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 25,
          observed_at_ms: 15_000,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toHaveLength(2);
    expect(
      merged.find((item) => item.providerWindowId === 'future-feature-weekly-0')
    ).toMatchObject({
      usedPercent: 0,
      modelScope: { kind: 'feature', key: 'future_feature', complete: false },
    });
    expect(merged.find((item) => item.providerWindowId === 'other-feature-weekly-0')).toMatchObject(
      {
        usedPercent: 25,
        modelScope: { kind: 'all', complete: true },
      }
    );
  });

  it('keeps an explicitly incomplete all-scope replacement from restoring legacy account-wide usage', () => {
    const definition = makeDefinition({
      key: 'future-feature-weekly-0',
      providerWindowId: 'future-feature-weekly-0',
      provider: 'codex',
      kind: 'weekly',
      modelScope: { kind: 'all', complete: false },
      windowMode: 'unknown',
      boundaryAccuracy: 'unknown',
    });
    const merged = mergeAccountQuotaSnapshotWindows(
      [definition],
      [
        makeSnapshot({
          provider_window_id: 'future-feature-weekly-0',
          window_kind: 'weekly',
          model_scope_kind: 'all',
          used_percent: 75,
        }),
      ],
      { provider: 'codex' }
    );

    expect(merged).toHaveLength(1);
    expect(merged[0]).toBe(definition);
    expect(merged[0].modelScope).toEqual({ kind: 'all', complete: false });
  });

  it('adds snapshot-only rolling windows and keeps them ahead of non-window quotas', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          key: 'billing',
          providerWindowId: 'billing',
          provider: 'xai',
          kind: 'billing',
          windowMode: 'non_window',
          durationSeconds: null,
        }),
      ],
      [
        makeSnapshot({
          provider_window_id: 'included-free-rolling-24h',
          window_kind: 'rolling_24h',
          window_mode: 'rolling',
          model_scope_kind: 'models',
          model_scope_key: 'grok-4.5-build-free',
          model_ids: ['grok-4.5-build-free'],
          source: 'response_body',
          boundary_accuracy: 'estimated',
          cycle_start_ms: undefined,
          cycle_end_ms: 86_410_000,
          duration_seconds: 86_400,
          used_value: 1_000_000,
          limit_value: 1_000_000,
          quota_unit: 'tokens',
        }),
      ],
      { provider: 'xai', getLabel: () => 'Last 24 hours' }
    );

    expect(merged.map((item) => item.providerWindowId)).toEqual([
      'included-free-rolling-24h',
      'billing',
    ]);
    expect(merged[0]).toMatchObject({
      provider: 'xai',
      label: 'Last 24 hours',
      windowMode: 'rolling',
      observationSource: 'response_body',
      boundaryAccuracy: 'estimated',
      durationSeconds: 86_400,
    });
    expect(merged[0].display.amountLabel).toBe('1000000 / 1000000 tokens');
  });

  it('writes only standardized allowlisted fields', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
        access_token: 'must-not-leak',
      },
    } as unknown as AccountRow;
    const entries = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [makeDefinition()]]]),
      { nowMs: 20_000 }
    );

    expect(entries).toHaveLength(1);
    expect(JSON.stringify(entries)).not.toContain('must-not-leak');
    expect(entries[0].windows[0]).toMatchObject({
      provider_window_id: 'five-hour',
      source: 'api_query',
      boundary_accuracy: 'exact',
    });
  });

  it('does not persist live definitions when an observation provider has no observation', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;

    expect(
      buildAccountQuotaSnapshotWriteEntries(
        [row],
        new Map([[row.selectionKey, [makeDefinition()]]]),
        { getObservation: () => undefined }
      )
    ).toEqual([]);
  });

  it('writes a complete empty provider inventory and links Codex subwindows', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const observation = {
      source: 'api_query' as const,
      source_observation_id: 'provider-query-1',
      observed_at_ms: 20_000,
      inventory_scope_key: 'codex:rate-limits',
      inventory_mode: 'complete' as const,
    };

    const empty = buildAccountQuotaSnapshotWriteEntries([row], new Map([[row.selectionKey, []]]), {
      getObservation: () => observation,
    });
    expect(empty).toEqual([
      expect.objectContaining({
        observation,
        windows: [],
      }),
    ]);

    const partialEmpty = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, []]]),
      {
        getObservation: () => ({ ...observation, inventory_mode: 'partial' }),
      }
    );
    expect(partialEmpty).toEqual([]);

    const weekly = makeDefinition({
      key: 'weekly',
      providerWindowId: 'weekly',
      label: '7D',
      kind: 'weekly',
      cycleEndMs: 604_801_000,
      durationSeconds: 604_800,
    });
    const linked = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [makeDefinition(), weekly]]]),
      { getObservation: () => observation }
    );
    expect(linked[0].windows[0]).toMatchObject({
      provider_window_id: 'five-hour',
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'weekly',
    });
  });

  it('links each Codex subwindow to the weekly window with the same model scope', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const scopedDefinitions = [
      makeDefinition({
        key: 'five-gemini',
        providerWindowId: 'five-gemini',
        modelScope: { kind: 'family', key: 'gemini', complete: true },
      }),
      makeDefinition({
        key: 'weekly-claude',
        providerWindowId: 'weekly-claude',
        kind: 'weekly',
        modelScope: { kind: 'family', key: 'claude_gpt', complete: true },
      }),
      makeDefinition({
        key: 'five-claude',
        providerWindowId: 'five-claude',
        modelScope: { kind: 'family', key: 'claude_gpt', complete: true },
      }),
      makeDefinition({
        key: 'weekly-gemini',
        providerWindowId: 'weekly-gemini',
        kind: 'weekly',
        modelScope: { kind: 'family', key: 'gemini', complete: true },
      }),
    ];

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, scopedDefinitions]])
    );
    const byID = new Map(entry.windows.map((window) => [window.provider_window_id, window]));
    expect(byID.get('five-gemini')).toMatchObject({
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'weekly-gemini',
    });
    expect(byID.get('five-claude')).toMatchObject({
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'weekly-claude',
    });
  });

  it('links multiple Codex quota families independently within the same model scope', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const definitions = [
      makeDefinition(),
      makeDefinition({
        key: 'weekly',
        providerWindowId: 'weekly',
        kind: 'weekly',
        durationSeconds: 604_800,
      }),
      makeDefinition({
        key: 'code-review-five-hour',
        providerWindowId: 'code-review-five-hour',
      }),
      makeDefinition({
        key: 'code-review-weekly',
        providerWindowId: 'code-review-weekly',
        kind: 'weekly',
        durationSeconds: 604_800,
      }),
      makeDefinition({
        key: 'credits-five-hour-0',
        providerWindowId: 'credits-five-hour-0',
      }),
      makeDefinition({
        key: 'credits-weekly-0',
        providerWindowId: 'credits-weekly-0',
        kind: 'weekly',
        durationSeconds: 604_800,
      }),
    ];

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, definitions]])
    );
    const byID = new Map(entry.windows.map((window) => [window.provider_window_id, window]));
    expect(byID.get('five-hour')).toMatchObject({
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'weekly',
    });
    expect(byID.get('code-review-five-hour')).toMatchObject({
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'code-review-weekly',
    });
    expect(byID.get('credits-five-hour-0')).toMatchObject({
      relationship_kind: 'concurrent_subwindow',
      container_provider_window_id: 'credits-weekly-0',
    });
  });

  it('does not link a Codex subwindow to a sole weekly window from another scope', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      fileName: 'codex.json',
      provider: 'codex',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;
    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([
        [
          row.selectionKey,
          [
            makeDefinition({
              key: 'five-gemini',
              providerWindowId: 'five-hour',
              modelScope: { kind: 'family', key: 'gemini', complete: true },
            }),
            makeDefinition({
              key: 'weekly-claude',
              providerWindowId: 'weekly',
              kind: 'weekly',
              modelScope: { kind: 'family', key: 'claude_gpt', complete: true },
            }),
          ],
        ],
      ])
    );

    expect(entry.windows[0].relationship_kind).toBeUndefined();
    expect(entry.windows[0].container_provider_window_id).toBeUndefined();
  });

  it('matches snapshot scopes with normalized key casing', () => {
    const merged = mergeAccountQuotaSnapshotWindows(
      [
        makeDefinition({
          modelScope: { kind: 'family', key: 'Gemini', complete: true },
        }),
      ],
      [
        makeSnapshot({
          model_scope_kind: 'family',
          model_scope_key: ' gemini ',
          used_percent: 35,
        }),
      ]
    );

    expect(merged).toHaveLength(1);
    expect(merged[0].usedPercent).toBe(35);
  });

  it('uses field-level snapshot provenance for Codex reset-credit display fallback', () => {
    const merged = mergeCodexResetCreditsFromQuotaSnapshots(
      {
        status: 'error',
        windows: [],
        fetchedAtMs: 10_000,
        rateLimitResetCreditsAvailableCount: null,
      },
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          reset_credits_available: 2,
          reset_credits: [{ id: 'credit-1', expires_at_ms: 100_000 }],
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 15_000 },
            reset_credits: { source: 'api_query', observed_at_ms: 15_000 },
          },
        }),
      ]
    );

    expect(merged).toMatchObject({
      status: 'error',
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [
        {
          id: 'credit-1',
          status: 'available',
          expiresAt: new Date(100_000).toISOString(),
        },
      ],
    });
  });

  it('does not restore reset credits from stale or inactive snapshots', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 30_000,
      rateLimitResetCreditsAvailableCount: 1,
      rateLimitResetCredits: [
        {
          id: 'local-credit',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(100_000).toISOString(),
        },
      ],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        stale: true,
        reset_credits_available: 9,
        reset_credits: [{ id: 'stale-credit', expires_at_ms: 200_000 }],
      }),
      makeSnapshot({
        availability: 'inactive',
        reset_credits_available: 8,
        reset_credits: [{ id: 'inactive-credit', expires_at_ms: 300_000 }],
      }),
    ]);

    expect(merged).toBe(quota);
  });

  it('preserves verified reset-credit detail when a newer count-only snapshot reports zero', () => {
    const merged = mergeCodexResetCreditsFromQuotaSnapshots(
      {
        status: 'success',
        windows: [],
        fetchedAtMs: 10_000,
        rateLimitResetCreditsAvailableCount: 1,
        rateLimitResetCredits: [
          {
            id: 'old-credit',
            status: 'available',
            grantedAt: '',
            expiresAt: new Date(100_000).toISOString(),
          },
        ],
      },
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          reset_credits_available: 0,
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          },
        }),
      ]
    );
    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('old-credit');
    expect(merged?.resetCreditsDetailStale).toBe(true);
  });

  it('preserves a known positive count when a newer snapshot only reports zero', () => {
    const merged = mergeCodexResetCreditsFromQuotaSnapshots(
      {
        status: 'success',
        windows: [],
        rateLimitResetCreditsAvailableCount: 2,
        rateLimitResetCredits: [],
        resetCreditsCountEvidenceAtMs: 10_000,
        resetCreditsDetailEvidenceAtMs: null,
        resetCreditsDetailStale: true,
      },
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          reset_credits_available: 0,
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          },
        }),
      ]
    );

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(10_000);
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailStale).toBe(true);
  });

  it('accepts an explicit empty reset-credit detail as authoritative zero', () => {
    const merged = mergeCodexResetCreditsFromQuotaSnapshots(
      {
        status: 'success',
        windows: [],
        fetchedAtMs: 10_000,
        rateLimitResetCreditsAvailableCount: 1,
        rateLimitResetCredits: [
          {
            id: 'old-credit',
            status: 'available',
            grantedAt: '',
            expiresAt: new Date(100_000).toISOString(),
          },
        ],
      },
      [
        makeSnapshot({
          observed_at_ms: 20_000,
          reset_credits_available: 0,
          reset_credits: [],
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
            reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
          },
        }),
      ]
    );
    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(0);
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it('uses a deterministic tie-break for snapshots observed at the same time', () => {
    const snapshots = [
      makeSnapshot({
        provider_window_id: 'z-window',
        source_observation_id: 'z-observation',
        reset_credits_available: 9,
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
      makeSnapshot({
        provider_window_id: 'a-window',
        source_observation_id: 'a-observation',
        reset_credits_available: 3,
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ];
    const forward = mergeCodexResetCreditsFromQuotaSnapshots(undefined, snapshots);
    const reverse = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [...snapshots].reverse());

    expect(forward?.rateLimitResetCreditsAvailableCount).toBe(3);
    expect(reverse?.rateLimitResetCreditsAvailableCount).toBe(3);
  });

  it('protects newer local reset-credit evidence from older snapshots', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 10_000,
      resetCreditsEvidenceAtMs: 25_000,
      rateLimitResetCreditsAvailableCount: 0,
      rateLimitResetCredits: [],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 2,
        reset_credits: [{ id: 'older-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged).toBe(quota);
    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(0);
    expect(merged?.rateLimitResetCredits).toEqual([]);
  });

  it('allows newer snapshots to update reset credits when observed after local reset evidence', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 10_000,
      resetCreditsEvidenceAtMs: 25_000,
      rateLimitResetCreditsAvailableCount: 0,
      rateLimitResetCredits: [],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 30_000,
        reset_credits_available: 3,
        reset_credits: [{ id: 'newer-credit', expires_at_ms: 300_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 30_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 30_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(3);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.resetCreditsEvidenceAtMs).toBe(30_000);
  });

  it('falls back to fetchedAtMs when resetCreditsEvidenceAtMs is absent', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 15_000,
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'snapshot-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
  });

  it('Test 7: compares count evidence and detail evidence independently without cross-contamination', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 10_000,
      resetCreditsCountEvidenceAtMs: 30_000,
      resetCreditsDetailEvidenceAtMs: 10_000,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [
        {
          id: 'local-credit',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(100_000).toISOString(),
        },
      ],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 25_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'snap-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 25_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(30_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('snap-credit');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(25_000);
  });

  it('Test 8: updates count and preserves fresh local detail when snapshot has newer count evidence and older detail evidence', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 10_000,
      resetCreditsCountEvidenceAtMs: 10_000,
      resetCreditsDetailEvidenceAtMs: 30_000,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [
        {
          id: 'fresh-local-credit',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(100_000).toISOString(),
        },
      ],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 2,
        reset_credits: [{ id: 'old-snap-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 15_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('fresh-local-credit');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(30_000);
  });

  it('Test 9: updates detail and preserves local count when snapshot has newer detail evidence and older count evidence', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 10_000,
      resetCreditsCountEvidenceAtMs: 30_000,
      resetCreditsDetailEvidenceAtMs: 10_000,
      rateLimitResetCreditsAvailableCount: 3,
      rateLimitResetCredits: [
        {
          id: 'old-local-credit',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(100_000).toISOString(),
        },
      ],
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 25_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'new-snap-credit', expires_at_ms: 300_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 25_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(3);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(30_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('new-snap-credit');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(25_000);
  });

  it('Test 11: round-trip protection: does not attach inherited or stale reset_credits to snapshot write entries', () => {
    const row = makeSnapshotRow('codex');
    const definition = makeDefinition({
      observedAtMs: 50_000,
    });

    const codexQuotaSummaryRefreshed = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: 50_000,
      resetCreditsCountEvidenceAtMs: 50_000,
      resetCreditsDetailEvidenceAtMs: 20_000,
      resetCreditsDetailStale: false,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [
        {
          id: 'inherited-credit',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(200_000).toISOString(),
        },
      ],
    };

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [definition]]]),
      {
        getCodexQuota: () => codexQuotaSummaryRefreshed,
      }
    );

    expect(entry.windows).toHaveLength(1);
    expect(entry.windows[0].reset_credits_available).toBe(2);
    expect(entry.windows[0].reset_credits).toBeUndefined();
  });

  it('writes explicit empty reset_credits array when detail is genuinely observed as empty in current observation (Test H)', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      authFileKey: 'codex.json::auth-1',
      provider: 'codex',
      fileName: 'codex.json',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;

    const t2 = 50_000;
    const definition = makeDefinition({
      observedAtMs: t2,
    });

    const codexQuotaFullDetailEmpty = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: t2,
      resetCreditsCountEvidenceAtMs: t2,
      resetCreditsDetailEvidenceAtMs: t2,
      resetCreditsDetailStale: false,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [],
    };

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [definition]]]),
      {
        getCodexQuota: () => codexQuotaFullDetailEmpty,
        nowMs: t2,
      }
    );

    expect(entry.windows).toHaveLength(1);
    expect(entry.windows[0].reset_credits_available).toBe(2);
    expect(entry.windows[0].reset_credits).toEqual([]);
    expect(entry.windows[0].reset_credits).not.toBeUndefined();
  });

  it('omits reset_credits and writes only reset_credits_available when detail is unobserved (count=2 @ T2, detailEvidence=null, credits=[])', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      authFileKey: 'codex.json::auth-1',
      provider: 'codex',
      fileName: 'codex.json',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;

    const t2 = 50_000;
    const definition = makeDefinition({
      observedAtMs: t2,
    });

    const codexQuotaCountOnly = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: t2,
      resetCreditsCountEvidenceAtMs: t2,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: false,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [],
    };

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [definition]]]),
      {
        getCodexQuota: () => codexQuotaCountOnly,
        nowMs: t2,
      }
    );

    expect(entry.windows).toHaveLength(1);
    expect(entry.windows[0].reset_credits_available).toBe(2);
    expect(entry.windows[0].reset_credits).toBeUndefined();
  });

  it('omits reset_credits when detail evidence belongs to earlier observation (Test I)', () => {
    const row = {
      selectionKey: 'codex.json\u0000auth-1',
      authFileKey: 'codex.json::auth-1',
      provider: 'codex',
      fileName: 'codex.json',
      authIndex: 'auth-1',
      accountLabel: 'user@example.com',
      raw: {
        name: 'codex.json',
        provider: 'codex',
        type: 'codex',
        auth_index: 'auth-1',
        account: 'user@example.com',
      },
    } as unknown as AccountRow;

    const t1 = 20_000;
    const t2 = 50_000;
    const definition = makeDefinition({
      observedAtMs: t2,
    });

    const codexQuotaSummaryRefreshed = {
      status: 'success' as const,
      windows: [],
      fetchedAtMs: t2,
      resetCreditsCountEvidenceAtMs: t2,
      resetCreditsDetailEvidenceAtMs: t1,
      resetCreditsDetailStale: false,
      rateLimitResetCreditsAvailableCount: 2,
      rateLimitResetCredits: [
        {
          id: 'credit-a',
          status: 'available' as const,
          grantedAt: '',
          expiresAt: new Date(200_000).toISOString(),
        },
      ],
    };

    const [entry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, [definition]]]),
      {
        getCodexQuota: () => codexQuotaSummaryRefreshed,
        nowMs: t2,
      }
    );

    expect(entry.windows).toHaveLength(1);
    expect(entry.windows[0].reset_credits_available).toBe(2);
    expect(entry.windows[0].reset_credits).toBeUndefined();
  });

  it('does not revive stale reset-credit details when snapshot detail is from before the count invalidation boundary', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: 1,
      resetCreditsCountEvidenceAtMs: 20_000,
      rateLimitResetCredits: [],
      resetCreditsDetailEvidenceAtMs: 10_000,
      resetCreditsDetailStale: true,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'old-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 10_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailStale).toBe(true);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(10_000);
    expect(shouldAutoFetchCodexResetCreditDetails(merged)).toBe(true);
  });

  it('restores reset-credit details when snapshot detail observedAt is newer than the stale invalidation boundary', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: 1,
      resetCreditsCountEvidenceAtMs: 20_000,
      rateLimitResetCredits: [],
      resetCreditsDetailEvidenceAtMs: 10_000,
      resetCreditsDetailStale: true,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 25_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'new-credit', expires_at_ms: 300_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 25_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('new-credit');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(25_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it('adopts snapshot count when local count is unknown despite generic fetchedAtMs being newer (Requirement 3)', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      fetchedAtMs: 30_000,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 2,
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
  });

  it('Test A: does not let older snapshots cross mutation invalidation boundary', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      resetCreditsEvidenceAtMs: 30_000,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: true,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 2,
        reset_credits: [{ id: 'old-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBeNull();
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailStale).toBe(true);
    expect(merged?.resetCreditsEvidenceAtMs).toBe(30_000);
  });

  it('Test B: allows newer snapshots observed after mutation invalidation to restore state', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      resetCreditsEvidenceAtMs: 30_000,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: true,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        observed_at_ms: 40_000,
        reset_credits_available: 1,
        reset_credits: [{ id: 'new-credit', expires_at_ms: 400_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 40_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 40_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.rateLimitResetCredits).toEqual([expect.objectContaining({ id: 'new-credit' })]);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(40_000);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(40_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
    expect(merged?.resetCreditsEvidenceAtMs).toBe(40_000);
  });

  it('Test C: adopts newer snapshot count while blocking older snapshot details when invalidation is active', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      resetCreditsEvidenceAtMs: 30_000,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: true,
    };

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [
      makeSnapshot({
        reset_credits_available: 1,
        reset_credits: [{ id: 'old-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 40_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(40_000);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBeNull();
    expect(merged?.resetCreditsDetailStale).toBe(true);
    expect(merged?.resetCreditsEvidenceAtMs).toBe(40_000);
  });

  it('Test D: post-reset partial refresh retains invalidation boundary and blocks older snapshot recovery', () => {
    const localInvalidated = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      resetCreditsEvidenceAtMs: 30_000,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: true,
    };

    const partialData: CodexQuotaData = {
      windows: [],
      quotaInventoryObserved: true,
      planType: null,
      subscriptionActiveUntil: null,
      creditsHasCredits: null,
      creditsUnlimited: null,
      creditsBalance: null,
      creditsOverageLimitReached: null,
      creditsApproxLocalMessages: null,
      creditsApproxCloudMessages: null,
      spendControlReached: null,
      spendControlIndividualLimit: null,
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      rateLimitResetCreditsError: 'credit endpoint timeout',
      resetCreditsEvidenceAtMs: null,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      observedAtMs: 35_000,
    };

    const postRefreshState = CODEX_CONFIG.buildSuccessState(
      partialData,
      { name: 'codex.json', type: 'codex', authIndex: 'auth-1' } as Parameters<
        typeof CODEX_CONFIG.buildSuccessState
      >[1],
      localInvalidated
    );

    expect(postRefreshState.resetCreditsEvidenceAtMs).toBe(30_000);
    expect(postRefreshState.resetCreditsDetailStale).toBe(true);

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(postRefreshState, [
      makeSnapshot({
        observed_at_ms: 20_000,
        reset_credits_available: 2,
        reset_credits: [{ id: 'old-credit', expires_at_ms: 200_000 }],
        field_sources: {
          reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
          reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
        },
      }),
    ]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBeNull();
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailStale).toBe(true);
  });

  it('Test E: post-reset full detail success establishes newer genuine evidence and clears stale state', () => {
    const localInvalidated = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: null,
      rateLimitResetCredits: [],
      resetCreditsEvidenceAtMs: 30_000,
      resetCreditsCountEvidenceAtMs: null,
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: true,
    };

    const fullDetailData: CodexQuotaData = {
      windows: [],
      quotaInventoryObserved: true,
      planType: null,
      subscriptionActiveUntil: null,
      creditsHasCredits: null,
      creditsUnlimited: null,
      creditsBalance: null,
      creditsOverageLimitReached: null,
      creditsApproxLocalMessages: null,
      creditsApproxCloudMessages: null,
      spendControlReached: null,
      spendControlIndividualLimit: null,
      rateLimitResetCreditsAvailableCount: 1,
      rateLimitResetCredits: [
        {
          id: 'new-credit',
          status: 'available',
          grantedAt: new Date(40_000).toISOString(),
          expiresAt: new Date(400_000).toISOString(),
        },
      ],
      rateLimitResetCreditsError: null,
      resetCreditsEvidenceAtMs: 40_000,
      resetCreditsCountEvidenceAtMs: 40_000,
      resetCreditsDetailEvidenceAtMs: 40_000,
      observedAtMs: 40_000,
    };

    const postRefreshState = CODEX_CONFIG.buildSuccessState(
      fullDetailData,
      { name: 'codex.json', type: 'codex', authIndex: 'auth-1' } as Parameters<
        typeof CODEX_CONFIG.buildSuccessState
      >[1],
      localInvalidated
    );

    expect(postRefreshState.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(postRefreshState.rateLimitResetCredits).toHaveLength(1);
    expect(postRefreshState.resetCreditsCountEvidenceAtMs).toBe(40_000);
    expect(postRefreshState.resetCreditsDetailEvidenceAtMs).toBe(40_000);
    expect(postRefreshState.resetCreditsDetailStale).toBe(false);
  });

  it('derives effective count from newer detail when older count was zero (older zero + newer detail)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: 0,
      reset_credits: [{ id: 'credit-a', expires_at_ms: 200_000 }],
      field_sources: {
        reset_credits_available: { source: 'api_query', observed_at_ms: 10_000 },
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('credit-a');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it('derives effective count from newer snapshot detail when local count evidence is older zero', () => {
    const quota = {
      status: 'success' as const,
      windows: [],
      rateLimitResetCreditsAvailableCount: 0,
      resetCreditsCountEvidenceAtMs: 10_000,
      rateLimitResetCredits: [],
      resetCreditsDetailEvidenceAtMs: null,
      resetCreditsDetailStale: false,
    };
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits: [{ id: 'credit-a', expires_at_ms: 200_000 }],
      field_sources: {
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(quota, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(1);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('credit-a');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it('derives effective count from newer detail when older count was positive (older positive count + newer detail)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: 5,
      reset_credits: [
        { id: 'credit-a', expires_at_ms: 200_000 },
        { id: 'credit-b', expires_at_ms: 300_000 },
      ],
      field_sources: {
        reset_credits_available: { source: 'api_query', observed_at_ms: 10_000 },
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(2);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it('keeps explicit count authoritative when count and detail share equal timestamp (equal timestamp explicit count wins)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: 5,
      reset_credits: [{ id: 'credit-a', expires_at_ms: 200_000 }],
      field_sources: {
        reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(5);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.rateLimitResetCredits?.[0].id).toBe('credit-a');
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
  });

  it('keeps explicit count authoritative and does not overwrite with older detail (newer count wins)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: 5,
      reset_credits: [{ id: 'credit-a', expires_at_ms: 200_000 }],
      field_sources: {
        reset_credits_available: { source: 'api_query', observed_at_ms: 20_000 },
        reset_credits: { source: 'api_query', observed_at_ms: 10_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(5);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(1);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(10_000);
  });

  it('derives effective count zero when newer detail is explicit empty (newer explicit empty)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: 5,
      reset_credits: [],
      field_sources: {
        reset_credits_available: { source: 'api_query', observed_at_ms: 10_000 },
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(0);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toEqual([]);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  it.each([undefined, 1_500])(
    'invalidates older details when snapshot count changes (detail source %s)',
    (snapshotDetailAt) => {
      const credit = {
        id: 'old',
        status: 'available',
        grantedAt: '',
        expiresAt: new Date(100_000).toISOString(),
      };
      const prior = {
        status: 'success' as const,
        windows: [],
        rateLimitResetCreditsAvailableCount: 2,
        rateLimitResetCredits: [credit, { ...credit, id: 'old-2' }],
        resetCreditsCountEvidenceAtMs: 1_000,
        resetCreditsDetailEvidenceAtMs: 1_000,
        resetCreditsDetailStale: false,
      };
      const merged = mergeCodexResetCreditsFromQuotaSnapshots(prior, [
        makeSnapshot({
          observed_at_ms: 2_000,
          reset_credits_available: 1,
          ...(snapshotDetailAt
            ? { reset_credits: [{ id: 'old-snapshot', expires_at_ms: 100_000 }] }
            : {}),
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 2_000 },
            ...(snapshotDetailAt
              ? {
                  reset_credits: { source: 'api_query' as const, observed_at_ms: snapshotDetailAt },
                }
              : {}),
          },
        }),
      ]);
      expect(merged).toMatchObject({
        rateLimitResetCreditsAvailableCount: 1,
        resetCreditsCountEvidenceAtMs: 2_000,
        rateLimitResetCredits: [],
        resetCreditsDetailStale: true,
      });
      expect(shouldAutoFetchCodexResetCreditDetails(merged, 2_001)).toBe(true);
      const replayed = mergeCodexResetCreditsFromQuotaSnapshots(merged, [
        makeSnapshot({
          observed_at_ms: 1_900,
          reset_credits: [{ id: 'replay', expires_at_ms: 100_000 }],
          field_sources: { reset_credits: { source: 'api_query', observed_at_ms: 1_900 } },
        }),
      ]);
      expect(replayed?.rateLimitResetCredits).toEqual([]);
      expect(replayed?.resetCreditsDetailStale).toBe(true);
    }
  );

  it.each([2_000, 3_000])(
    'keeps independently fresh detail after count changes (detail clock %s)',
    (detailAt) => {
      const prior = {
        status: 'success' as const,
        windows: [],
        rateLimitResetCreditsAvailableCount: 2,
        resetCreditsCountEvidenceAtMs: 1_000,
      };
      const merged = mergeCodexResetCreditsFromQuotaSnapshots(prior, [
        makeSnapshot({
          observed_at_ms: 3_000,
          reset_credits_available: 1,
          reset_credits: [{ id: 'fresh', expires_at_ms: 100_000 }],
          field_sources: {
            reset_credits_available: { source: 'api_query', observed_at_ms: 2_000 },
            reset_credits: { source: 'api_query', observed_at_ms: detailAt },
          },
        }),
      ]);
      expect(merged?.rateLimitResetCredits?.[0].id).toBe('fresh');
      expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(detailAt);
      expect(merged?.resetCreditsDetailStale).toBe(false);
    }
  );

  it('derives effective count from detail when count evidence is absent (no count, only detail)', () => {
    const snapshot = makeSnapshot({
      observed_at_ms: 20_000,
      reset_credits_available: undefined,
      reset_credits: [
        { id: 'credit-a', expires_at_ms: 200_000 },
        { id: 'credit-b', expires_at_ms: 300_000 },
      ],
      field_sources: {
        reset_credits: { source: 'api_query', observed_at_ms: 20_000 },
      },
    });

    const merged = mergeCodexResetCreditsFromQuotaSnapshots(undefined, [snapshot]);

    expect(merged?.rateLimitResetCreditsAvailableCount).toBe(2);
    expect(merged?.resetCreditsCountEvidenceAtMs).toBe(20_000);
    expect(merged?.rateLimitResetCredits).toHaveLength(2);
    expect(merged?.resetCreditsDetailEvidenceAtMs).toBe(20_000);
    expect(merged?.resetCreditsDetailStale).toBe(false);
  });

  const makeCustomSnapshotRow = (overrides: {
    selectionKey: string;
    provider: string;
    authIndex: string;
    runtimeOnly?: boolean;
    supportsQuota?: boolean;
    quotaProvider?: string;
    quotaPluginId?: string;
  }): AccountRow =>
    ({
      selectionKey: overrides.selectionKey,
      fileName: `${overrides.provider}.json`,
      provider: overrides.provider,
      authIndex: overrides.authIndex,
      accountLabel: 'user@example.com',
      runtimeOnly: overrides.runtimeOnly ?? false,
      supportsQuota: overrides.supportsQuota,
      quotaProvider: overrides.quotaProvider,
      quotaPluginId: overrides.quotaPluginId,
      raw: {
        name: `${overrides.provider}.json`,
        provider: overrides.provider,
        type: overrides.provider,
        auth_index: overrides.authIndex,
        account: 'user@example.com',
        runtime_only: overrides.runtimeOnly ?? false,
        supports_quota: overrides.supportsQuota,
        quota_provider: overrides.quotaProvider,
        quota_plugin_id: overrides.quotaPluginId,
      },
    }) as unknown as AccountRow;

  it('includes compliant generic plugin rows and excludes unsupported or reserved providers in snapshot queries', () => {
    const rows: AccountRow[] = [
      makeCustomSnapshotRow({ selectionKey: 'codex-1', provider: 'codex', authIndex: '1' }),
      makeCustomSnapshotRow({
        selectionKey: 'plugin-1',
        provider: 'acme-ai',
        authIndex: '2',
        supportsQuota: true,
        quotaPluginId: 'acme-quota',
      }),
      makeCustomSnapshotRow({
        selectionKey: 'plugin-reserved',
        provider: 'summary',
        authIndex: '3',
        supportsQuota: true,
        quotaPluginId: 'bad-quota',
      }),
      makeCustomSnapshotRow({
        selectionKey: 'plugin-missing-id',
        provider: 'acme-ai',
        authIndex: '4',
        supportsQuota: true,
      }),
      makeCustomSnapshotRow({
        selectionKey: 'ordinary-gemini',
        provider: 'gemini',
        authIndex: '5',
      }),
      makeCustomSnapshotRow({
        selectionKey: 'runtime-only-plugin',
        provider: 'acme-ai',
        authIndex: '6',
        runtimeOnly: true,
        supportsQuota: true,
        quotaPluginId: 'acme-quota',
      }),
    ];

    const queryAccounts = buildAccountQuotaSnapshotQueryAccounts(rows);
    expect(queryAccounts.map((entry) => entry.row_key)).toEqual(['codex-1', 'plugin-1']);
    expect(queryAccounts.map((entry) => entry.provider)).toEqual(['codex', 'acme-ai']);
  });

  it('round-trips generic plugin buckets, summary metrics, and plan_type through write and restore', () => {
    const observedAtMs = Date.parse('2026-12-08T10:00:00Z');
    const cycleEndMs = Date.parse('2026-12-08T15:00:00Z');
    const row = makeCustomSnapshotRow({
      selectionKey: 'acme-row',
      provider: 'acme-ai',
      authIndex: 'auth-acme',
      supportsQuota: true,
      quotaProvider: 'acme-ai',
      quotaPluginId: 'acme-quota',
    });
    const genericState = {
      status: 'success' as const,
      pluginId: 'acme-quota',
      provider: 'acme-ai',
      fetchedAtMs: observedAtMs,
      subscription: { plan: 'pro', tierName: 'Pro', tierId: 'pro-1' },
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            {
              window: '5h',
              remainingFraction: 0.75,
              resetTime: new Date(cycleEndMs).toISOString(),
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
      ],
    };
    const displayWindows = buildGenericQuotaDisplayWindows(genericState, { locale: 'en-US' });
    const definitions = buildAccountQuotaWindowDefinitions(displayWindows);
    const [writeEntry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, definitions]]),
      {
        getGenericQuota: () => genericState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:acme-quota',
          inventory_mode: 'complete',
        }),
      }
    );

    expect(writeEntry.provider).toBe('acme-ai');
    expect(writeEntry.observation).toMatchObject({
      source: 'api_query',
      inventory_scope_key: 'generic-plugin:acme-quota',
      inventory_mode: 'complete',
    });
    expect(writeEntry.windows).toHaveLength(2);
    expect(writeEntry.windows[0]).toMatchObject({
      provider_window_id: 'generic:bucket:Chat:5h',
      window_mode: 'fixed',
      model_scope_kind: 'family',
      model_scope_key: 'Chat',
      remaining_percent: 75,
      used_percent: 25,
      cycle_end_ms: cycleEndMs,
      plan_type: 'Pro',
    });
    expect(writeEntry.windows[1]).toMatchObject({
      provider_window_id: 'generic:summary:balance',
      window_kind: 'summary',
      window_mode: 'non_window',
      boundary_accuracy: 'unknown',
      model_scope_kind: 'feature',
      model_scope_key: 'Balance',
      used_value: 12.5,
      quota_unit: 'currency:USD',
      plan_type: 'Pro',
    });

    const persistedSnapshots = writeEntry.windows.map(
      (window) => ({ ...window, stale: false }) as AccountQuotaSnapshotWindow
    );
    const restored = mergeAccountQuotaSnapshotWindows([], persistedSnapshots, {
      provider: 'acme-ai',
      locale: 'en-US',
    });

    expect(restored).toHaveLength(2);
    expect(restored[0]).toMatchObject({
      provider: 'generic',
      providerWindowId: 'generic:bucket:Chat:5h',
      remainingPercent: 75,
      usedPercent: 25,
      display: {
        source: 'generic',
        groupLabel: 'Chat',
        label: '5h',
        remainingPercent: 75,
        planType: 'Pro',
      },
    });
    expect(restored[1]).toMatchObject({
      provider: 'generic',
      providerWindowId: 'generic:summary:balance',
      kind: 'summary',
      windowMode: 'non_window',
      remainingPercent: null,
      modelScope: { kind: 'feature', key: 'Balance', complete: true },
      display: {
        source: 'generic',
        label: 'Balance',
        remainingPercent: null,
        amountLabel: '$12.50',
        usedValue: 12.5,
        quotaUnit: 'currency:USD',
        planType: 'Pro',
      },
    });

    const restoredPlanType = extractPlanTypeFromQuotaSnapshots(persistedSnapshots);
    expect(restoredPlanType).toBe('Pro');
    const subscriptionPresentation = buildAccountSubscriptionPresentation({
      row,
      snapshotPlanType: restoredPlanType,
    });
    expect(subscriptionPresentation.planPresentation?.shortLabel).toBe('Pro');
  });

  it('round-trips monthly/session reset boundaries as unknown+exact, signed balances, and lossless colliding/CJK labels regardless of order', () => {
    const observedAtMs = 1_773_100_000_000;
    const resetIso = '2026-12-31T00:00:00Z';
    const resetMs = Date.parse(resetIso);
    const row = makeCustomSnapshotRow({
      selectionKey: 'acme-edge-row',
      provider: 'acme-ai',
      authIndex: 'auth-acme-edge',
      supportsQuota: true,
      quotaProvider: 'acme-ai',
      quotaPluginId: 'acme-quota',
    });
    const genericState = {
      status: 'success' as const,
      pluginId: 'acme-quota',
      provider: 'acme-ai',
      fetchedAtMs: observedAtMs,
      subscription: { plan: 'Pro', tierName: 'Pro', tierId: 'pro' },
      groups: [
        {
          displayName: 'A B',
          buckets: [
            { window: 'monthly', remainingFraction: 0.8, resetTime: resetIso },
            { window: 'Session Window', remainingFraction: 0.6, resetTime: resetIso },
          ],
        },
        {
          displayName: 'A-B',
          buckets: [{ window: 'A B', remainingFraction: 0.4, resetTime: resetIso }],
        },
        {
          displayName: '对话额度',
          buckets: [{ window: '每5小时', remainingFraction: 0.5 }],
        },
      ],
      summary: [
        { key: 'balance', label: 'Balance', value: -5.25, currency: 'USD' },
        { key: 'credits', label: 'Credits', value: 120, unit: 'credits' },
      ],
    };
    const displayWindows = buildGenericQuotaDisplayWindows(genericState, { locale: 'en-US' });
    const definitions = buildAccountQuotaWindowDefinitions(displayWindows);
    const [writeEntry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, definitions]]),
      {
        getGenericQuota: () => genericState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:acme-quota',
          inventory_mode: 'complete',
        }),
      }
    );

    const byId = new Map(writeEntry.windows.map((w) => [w.provider_window_id, w]));
    expect(byId.get('generic:bucket:A%20B:monthly')).toMatchObject({
      window_mode: 'unknown',
      boundary_accuracy: 'exact',
      cycle_end_ms: resetMs,
      duration_seconds: undefined,
    });
    expect(byId.get('generic:bucket:A%20B:Session%20Window')).toMatchObject({
      window_mode: 'unknown',
      boundary_accuracy: 'exact',
      cycle_end_ms: resetMs,
    });
    expect(byId.get('generic:summary:balance')).toMatchObject({
      window_kind: 'summary',
      window_mode: 'non_window',
      used_value: -5.25,
      quota_unit: 'currency:USD',
    });
    expect(byId.get('generic:summary:balance')?.limit_value).toBeUndefined();

    const persistedSnapshots = writeEntry.windows.map(
      (window) => ({ ...window, stale: false }) as AccountQuotaSnapshotWindow
    );
    const restored = mergeAccountQuotaSnapshotWindows([], persistedSnapshots, {
      provider: 'acme-ai',
      locale: 'en-US',
    });
    const restoredById = new Map(restored.map((item) => [item.providerWindowId, item]));
    expect(restoredById.get('generic:bucket:A%20B:Session%20Window')?.display).toMatchObject({
      label: 'Session Window',
      groupLabel: 'A B',
      resetAtMs: resetMs,
    });
    expect(restoredById.get('generic:bucket:A-B:A%20B')?.display).toMatchObject({
      label: 'A B',
      groupLabel: 'A-B',
    });
    expect(
      restoredById.get('generic:bucket:%E5%AF%B9%E8%AF%9D%E9%A2%9D%E5%BA%A6:%E6%AF%8F5%E5%B0%8F%E6%97%B6')
        ?.display
    ).toMatchObject({
      label: '每5小时',
      groupLabel: '对话额度',
    });
    expect(restoredById.get('generic:summary:balance')?.display).toMatchObject({
      label: 'Balance',
      amountLabel: '-$5.25',
      usedValue: -5.25,
    });
  });

  it('preserves original bucket display labels independently of explicit group/bucket ids across snapshot-only restoration', () => {
    const observedAtMs = 1_773_200_000_000;
    const row = makeCustomSnapshotRow({
      selectionKey: 'acme-explicit-ids',
      provider: 'acme-ai',
      authIndex: 'auth-acme-explicit',
      supportsQuota: true,
      quotaProvider: 'acme-ai',
      quotaPluginId: 'acme-quota',
    });
    const genericState = {
      status: 'success' as const,
      pluginId: 'acme-quota',
      provider: 'acme-ai',
      fetchedAtMs: observedAtMs,
      groups: [
        {
          id: 'grp:1',
          displayName: 'Pro Tier',
          buckets: [
            { id: 'bkt#1', window: 'monthly', remainingFraction: 0.75 },
            { id: 'bkt#2', window: 'Monthly Fast Lane', remainingFraction: 0.5 },
          ],
        },
      ],
      summary: [],
    };
    const definitions = buildAccountQuotaWindowDefinitions(
      buildGenericQuotaDisplayWindows(genericState, { locale: 'en-US' })
    );
    const [writeEntry] = buildAccountQuotaSnapshotWriteEntries(
      [row],
      new Map([[row.selectionKey, definitions]]),
      {
        getGenericQuota: () => genericState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:acme-quota',
          inventory_mode: 'complete',
        }),
      }
    );
    expect(writeEntry.windows).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          provider_window_id: 'generic:bucket:id=grp%3A1:id=bkt%231',
          window_label: 'monthly',
        }),
        expect.objectContaining({
          provider_window_id: 'generic:bucket:id=grp%3A1:id=bkt%232',
          window_label: 'Monthly Fast Lane',
        }),
      ])
    );

    const persistedSnapshots = writeEntry.windows.map(
      (window) => ({ ...window, stale: false }) as AccountQuotaSnapshotWindow
    );
    const restored = mergeAccountQuotaSnapshotWindows([], persistedSnapshots, {
      provider: 'acme-ai',
      locale: 'en-US',
    });
    const restoredById = new Map(restored.map((item) => [item.providerWindowId, item]));
    expect(restoredById.get('generic:bucket:id=grp%3A1:id=bkt%231')?.display).toMatchObject({
      label: 'monthly',
      groupLabel: 'Pro Tier',
    });
    expect(restoredById.get('generic:bucket:id=grp%3A1:id=bkt%232')?.display).toMatchObject({
      label: 'Monthly Fast Lane',
      groupLabel: 'Pro Tier',
    });
  });

  it('persists and restores generic bucket description without affecting non-generic providers', () => {
    const observedAtMs = 1_774_100_000_000;
    const genericRow = makeCustomSnapshotRow({
      selectionKey: 'workbuddy:wb-1',
      provider: 'workbuddy-cn',
      authIndex: 'wb-1',
      supportsQuota: true,
      quotaProvider: 'workbuddy-cn',
      quotaPluginId: 'workbuddy-quota',
    });
    const genericState = {
      status: 'success' as const,
      pluginId: 'workbuddy-quota',
      provider: 'workbuddy-cn',
      fetchedAtMs: observedAtMs,
      groups: [
        {
          displayName: '',
          buckets: [
            {
              window: '总积分',
              remainingFraction: 0.8915,
              description: '  \u0000838\n/\t940 积分  ',
            },
          ],
        },
      ],
      summary: [],
    };
    const liveDefinitions = buildAccountQuotaWindowDefinitions(
      buildGenericQuotaDisplayWindows(genericState, { locale: 'zh-CN' })
    );
    const [writeEntry] = buildAccountQuotaSnapshotWriteEntries(
      [genericRow],
      new Map([[genericRow.selectionKey, liveDefinitions]]),
      {
        getGenericQuota: () => genericState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:workbuddy-quota',
          inventory_mode: 'complete',
        }),
      }
    );
    expect(writeEntry.windows).toHaveLength(1);
    expect(writeEntry.windows[0]).toMatchObject({
      provider_window_id: 'generic:bucket:default:%E6%80%BB%E7%A7%AF%E5%88%86',
      window_label: '总积分',
      description: '838 / 940 积分',
    });

    const persistedSnapshot: AccountQuotaSnapshotWindow = {
      ...writeEntry.windows[0],
      stale: false,
    };
    const [restoredOnly] = mergeAccountQuotaSnapshotWindows([], [persistedSnapshot], {
      provider: 'workbuddy-cn',
      locale: 'zh-CN',
    });
    expect(restoredOnly?.display).toMatchObject({
      source: 'generic',
      label: '总积分',
      description: '838 / 940 积分',
    });

    const newerSnapshot: AccountQuotaSnapshotWindow = {
      ...persistedSnapshot,
      observed_at_ms: observedAtMs + 60_000,
      description: '837 / 940 积分',
    };
    const [mergedNewer] = mergeAccountQuotaSnapshotWindows(liveDefinitions, [newerSnapshot], {
      provider: 'workbuddy-cn',
      locale: 'zh-CN',
    });
    expect(mergedNewer?.display.description).toBe('837 / 940 积分');

    const clearedNewerSnapshot: AccountQuotaSnapshotWindow = {
      ...persistedSnapshot,
      observed_at_ms: observedAtMs + 120_000,
      description: undefined,
    };
    const [mergedCleared] = mergeAccountQuotaSnapshotWindows(
      liveDefinitions,
      [clearedNewerSnapshot],
      {
        provider: 'workbuddy-cn',
        locale: 'zh-CN',
      }
    );
    expect(mergedCleared?.display.description).toBeUndefined();

    const legacyEqualTsSnapshot: AccountQuotaSnapshotWindow = {
      ...persistedSnapshot,
      observed_at_ms: observedAtMs,
      description: undefined,
    };
    const [mergedEqualTs] = mergeAccountQuotaSnapshotWindows(
      liveDefinitions,
      [legacyEqualTsSnapshot],
      {
        provider: 'workbuddy-cn',
        locale: 'zh-CN',
      }
    );
    expect(mergedEqualTs?.display.description).toBe('838 / 940 积分');

    // Colliding ID-less generic buckets must not be persisted with unstable suffix IDs or
    // silently reuse legacy persisted windows, while sibling unique buckets persist normally.
    const collidingState = {
      status: 'success' as const,
      pluginId: 'workbuddy-quota',
      provider: 'workbuddy-cn',
      fetchedAtMs: observedAtMs,
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            { window: '5h', remainingFraction: 0.8, description: 'Fast tier' },
            { window: '5h', remainingFraction: 0.3, description: 'Slow tier' },
            { id: 'stable-5h', window: '5h', remainingFraction: 0.5, description: '50 / 100 积分' },
          ],
        },
      ],
      summary: [],
    };
    const collidingDefs = buildAccountQuotaWindowDefinitions(
      buildGenericQuotaDisplayWindows(collidingState, { locale: 'zh-CN' })
    );
    const [collidingWriteEntry] = buildAccountQuotaSnapshotWriteEntries(
      [genericRow],
      new Map([[genericRow.selectionKey, collidingDefs]]),
      {
        getGenericQuota: () => collidingState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:workbuddy-quota',
          inventory_mode: 'complete',
        }),
      }
    );
    expect(collidingWriteEntry.windows.map((w) => w.provider_window_id)).toEqual([
      'generic:bucket:Chat:id=stable-5h',
    ]);
    expect(collidingWriteEntry.windows[0]?.description).toBe('50 / 100 积分');

    expect(collidingWriteEntry.observation?.inventory_mode).toBe('partial');

    // When every bucket in a response is ambiguous, do not emit an empty complete write entry.
    const allCollidingState = {
      ...collidingState,
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            { window: '5h', remainingFraction: 0.8, description: 'Fast tier' },
            { window: '5h', remainingFraction: 0.3, description: 'Slow tier' },
          ],
        },
      ],
    };
    const allCollidingDefs = buildAccountQuotaWindowDefinitions(
      buildGenericQuotaDisplayWindows(allCollidingState, { locale: 'zh-CN' })
    );
    const allCollidingWriteEntries = buildAccountQuotaSnapshotWriteEntries(
      [genericRow],
      new Map([[genericRow.selectionKey, allCollidingDefs]]),
      {
        getGenericQuota: () => allCollidingState,
        getObservation: () => ({
          source: 'api_query',
          source_observation_id: `accounts-provider-query:${observedAtMs}`,
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'generic-plugin:workbuddy-quota',
          inventory_mode: 'complete',
        }),
      }
    );
    expect(allCollidingWriteEntries).toEqual([]);
    // Legacy persisted collision snapshots must not attach to or duplicate live ambiguous buckets.
    const legacyCollisionSnapshots: AccountQuotaSnapshotWindow[] = [
      {
        provider_window_id: 'generic:bucket:Chat:5h',
        window_label: '5h',
        description: 'Legacy owner A',
        window_kind: 'five_hour',
        window_mode: 'unknown',
        model_scope_kind: 'family',
        model_scope_key: 'Chat',
        source: 'api_query',
        observed_at_ms: observedAtMs + 60_000,
        boundary_accuracy: 'unknown',
        used_percent: 90,
        remaining_percent: 10,
        stale: false,
      },
      {
        provider_window_id: 'generic:bucket:Chat:5h#2',
        window_label: '5h',
        description: 'Legacy owner B',
        window_kind: 'five_hour',
        window_mode: 'unknown',
        model_scope_kind: 'family',
        model_scope_key: 'Chat',
        source: 'api_query',
        observed_at_ms: observedAtMs + 60_000,
        boundary_accuracy: 'unknown',
        used_percent: 10,
        remaining_percent: 90,
        stale: false,
      },
    ];
    const mergedColliding = mergeAccountQuotaSnapshotWindows(
      collidingDefs,
      legacyCollisionSnapshots,
      { provider: 'workbuddy-cn', locale: 'zh-CN' }
    );
    expect(mergedColliding).toHaveLength(3);
    expect(
      mergedColliding.find((d) => d.key === 'generic:bucket:Chat:5h')?.display.description
    ).toBe('Fast tier');
    expect(
      mergedColliding.find((d) => d.key === 'generic:bucket:Chat:5h#2')?.display.description
    ).toBe('Slow tier');

    // Non-generic providers (e.g. Antigravity) must neither serialize nor inject description.
    const agRow = makeCustomSnapshotRow({
      selectionKey: 'antigravity:ag-1',
      provider: 'antigravity',
      authIndex: 'ag-1',
    });
    const agDef = makeDefinition({
      key: 'gemini-models:gemini-models-weekly',
      providerWindowId: 'gemini-models:gemini-models-weekly',
      provider: 'antigravity',
      label: 'Weekly limit',
      kind: 'weekly',
      windowMode: 'fixed',
      observedAtMs,
      display: {
        key: 'gemini-models:gemini-models-weekly',
        label: 'Weekly limit',
        kind: 'weekly',
        remainingPercent: 80,
        usedPercent: 20,
        resetLabel: '-',
        resetAccuracy: 'exact',
        limitWindowSeconds: 604_800,
        resetAtMs: observedAtMs + 604_800_000,
        fromMs: observedAtMs,
        toMs: observedAtMs + 604_800_000,
        description: 'Antigravity prose description must stay local',
        source: 'antigravity',
      },
    });
    const [agWriteEntry] = buildAccountQuotaSnapshotWriteEntries(
      [agRow],
      new Map([[agRow.selectionKey, [agDef]]]),
      {
        getObservation: () => ({
          source: 'api_query',
          observed_at_ms: observedAtMs,
          inventory_scope_key: 'antigravity:quota',
          inventory_mode: 'complete',
        }),
      }
    );
    expect(agWriteEntry.windows[0]).not.toHaveProperty('description');

    const [agRestored] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        {
          ...agWriteEntry.windows[0],
          description: 'should not leak to antigravity',
          stale: false,
        },
      ],
      { provider: 'antigravity', locale: 'en-US' }
    );
    expect(agRestored?.display.description).toBeUndefined();
  });

  it('restores deterministic Antigravity groupLabel for snapshot-only windows when live quota is absent', () => {
    const observedAtMs = 1_774_200_000_000;
    const cycleStartMs = observedAtMs - 2 * 24 * 3600 * 1000;
    const cycleEndMs = cycleStartMs + 7 * 24 * 3600 * 1000;
    const snapshots: AccountQuotaSnapshotWindow[] = [
      {
        provider_window_id: 'gemini-models:gemini-models-weekly',
        window_kind: 'weekly',
        window_mode: 'fixed',
        model_scope_kind: 'family',
        model_scope_key: 'gemini',
        model_ids: [],
        source: 'api_query',
        observed_at_ms: observedAtMs,
        boundary_accuracy: 'exact',
        duration_seconds: 7 * 24 * 3600,
        cycle_start_ms: cycleStartMs,
        cycle_end_ms: cycleEndMs,
        remaining_percent: 98,
        used_percent: 2,
        stale: false,
        availability: 'active',
      },
      {
        provider_window_id: 'claude-and-gpt-models:claude-and-gpt-models-5h',
        window_kind: 'five_hour',
        window_mode: 'fixed',
        model_scope_kind: 'family',
        model_scope_key: 'claude_gpt',
        model_ids: [],
        source: 'api_query',
        observed_at_ms: observedAtMs,
        boundary_accuracy: 'exact',
        duration_seconds: 5 * 3600,
        cycle_start_ms: observedAtMs - 3600 * 1000,
        cycle_end_ms: observedAtMs + 4 * 3600 * 1000,
        remaining_percent: 100,
        used_percent: 0,
        stale: false,
        availability: 'active',
      },
    ];
    const restored = mergeAccountQuotaSnapshotWindows([], snapshots, {
      provider: 'antigravity',
      locale: 'en-US',
    });
    const byId = new Map(restored.map((item) => [item.providerWindowId, item]));
    expect(byId.get('gemini-models:gemini-models-weekly')?.display.groupLabel).toBe('Gemini');
    expect(byId.get('claude-and-gpt-models:claude-and-gpt-models-5h')?.display.groupLabel).toBe('Claude');
  });

  it('prefers api_query over response_header at equal timestamp for Claude, preserves fieldSources, keeps scoped/extra-usage windows, and skips inactive unmatched windows', () => {
    const sharedCycleStart = 1_794_524_400_000;
    const sharedCycleEnd = 1_794_542_400_000;
    const liveFiveHour = makeDefinition({
      key: 'five-hour',
      providerWindowId: 'five-hour',
      provider: 'claude',
      label: '5-hour limit',
      kind: 'five_hour',
      windowMode: 'fixed',
      observationSource: 'api_query',
      observedAtMs: 2_000,
      quotaProgressObservedAtMs: 2_000,
      cycleStartMs: sharedCycleStart,
      cycleEndMs: sharedCycleEnd,
      durationSeconds: 18_000,
      usedPercent: 40,
      remainingPercent: 60,
      display: {
        ...makeDefinition().display,
        key: 'five-hour',
        label: '5-hour limit',
        kind: 'five_hour',
        source: 'claude',
        observationSource: 'api_query',
        observedAtMs: 2_000,
        quotaProgressObservedAtMs: 2_000,
        usedPercent: 40,
        remainingPercent: 60,
      },
    });
    const liveScoped = makeDefinition({
      key: 'weekly-scoped-sonnet',
      providerWindowId: 'weekly-scoped-sonnet',
      provider: 'claude',
      label: '7-day Sonnet',
      kind: 'weekly',
      windowMode: 'fixed',
      modelScope: { kind: 'models', models: ['claude-sonnet'], complete: true },
      observationSource: 'api_query',
      observedAtMs: 1_500,
      quotaProgressObservedAtMs: 1_500,
      durationSeconds: 604_800,
      usedPercent: 12,
      remainingPercent: 88,
    });
    const snapshots: AccountQuotaSnapshotWindow[] = [
      makeSnapshot({
        provider_window_id: 'five-hour',
        window_kind: 'unknown',
        window_mode: 'fixed',
        model_scope_kind: 'all',
        source: 'response_header',
        observed_at_ms: 2_000,
        used_percent: 99,
        remaining_percent: 1,
        cycle_start_ms: sharedCycleStart,
        cycle_end_ms: sharedCycleEnd,
        duration_seconds: 18_000,
        availability: 'active',
        field_sources: {
          quota: { source: 'response_header', observed_at_ms: 2_000 },
        },
      }),
      makeSnapshot({
        provider_window_id: 'seven-day',
        window_kind: 'unknown',
        window_mode: 'fixed',
        model_scope_kind: 'all',
        source: 'response_header',
        observed_at_ms: 2_500,
        used_percent: 0,
        remaining_percent: 100,
        cycle_start_ms: sharedCycleEnd - 604_800_000,
        cycle_end_ms: sharedCycleEnd,
        duration_seconds: undefined,
        availability: 'active',
        field_sources: {
          quota: { source: 'response_header', observed_at_ms: 2_500 },
        },
      }),
      makeSnapshot({
        provider_window_id: 'extra-usage',
        window_kind: 'billing',
        window_mode: 'non_window',
        model_scope_kind: 'all',
        source: 'api_query',
        observed_at_ms: 1_500,
        used_percent: 5,
        remaining_percent: 95,
        availability: 'active',
      }),
      makeSnapshot({
        provider_window_id: 'weekly-scoped-opus',
        window_kind: 'weekly',
        window_mode: 'fixed',
        model_scope_kind: 'models',
        model_ids: ['claude-opus'],
        source: 'api_query',
        observed_at_ms: 1_500,
        used_percent: 10,
        remaining_percent: 90,
        availability: 'inactive',
      }),
    ];

    const merged = mergeAccountQuotaSnapshotWindows([liveFiveHour, liveScoped], snapshots, {
      provider: 'claude',
    });
    const byId = new Map(merged.map((item) => [item.providerWindowId, item]));
    expect(byId.get('five-hour')).toMatchObject({
      observationSource: 'api_query',
      usedPercent: 40,
      remainingPercent: 60,
    });
    expect(byId.get('seven-day')).toMatchObject({
      kind: 'weekly',
      label: '7-day limit',
      durationSeconds: 604_800,
      observationSource: 'response_header',
      usedPercent: 0,
      remainingPercent: 100,
      fieldSources: {
        quota: { source: 'response_header', observed_at_ms: 2_500 },
      },
    });
    expect(byId.get('weekly-scoped-sonnet')).toMatchObject({
      usedPercent: 12,
    });
    expect(byId.get('extra-usage')).toMatchObject({
      kind: 'billing',
      windowMode: 'non_window',
    });
    expect(byId.has('weekly-scoped-opus')).toBe(false);
  });

  it('clears cached Claude percentage on a newer boundary-only rollover and accepts subsequent fresh progress', () => {
    const oldCycleStart = 1_794_524_400_000;
    const oldCycleEnd = 1_794_542_400_000;
    const newCycleStart = oldCycleEnd;
    const newCycleEnd = oldCycleEnd + 18_000_000;
    const liveExhaustedFiveHour = makeDefinition({
      key: 'five-hour',
      providerWindowId: 'five-hour',
      provider: 'claude',
      label: '5-hour limit',
      kind: 'five_hour',
      windowMode: 'fixed',
      observationSource: 'api_query',
      observedAtMs: oldCycleEnd - 60_000,
      quotaProgressObservedAtMs: oldCycleEnd - 60_000,
      cycleStartMs: oldCycleStart,
      cycleEndMs: oldCycleEnd,
      durationSeconds: 18_000,
      usedPercent: 100,
      remainingPercent: 0,
      display: {
        ...makeDefinition().display,
        key: 'five-hour',
        label: '5-hour limit',
        kind: 'five_hour',
        source: 'claude',
        observationSource: 'api_query',
        observedAtMs: oldCycleEnd - 60_000,
        quotaProgressObservedAtMs: oldCycleEnd - 60_000,
        usedPercent: 100,
        remainingPercent: 0,
      },
    });

    const rolloverBoundaryOnly = makeSnapshot({
      provider_window_id: 'five-hour',
      window_kind: 'five_hour',
      window_mode: 'fixed',
      model_scope_kind: 'all',
      source: 'response_header',
      observed_at_ms: newCycleStart + 30_000,
      cycle_start_ms: newCycleStart,
      cycle_end_ms: newCycleEnd,
      duration_seconds: 18_000,
      used_percent: undefined,
      remaining_percent: undefined,
      availability: 'active',
      field_sources: {
        boundary: { source: 'response_header', observed_at_ms: newCycleStart + 30_000 },
      },
    });

    const afterRollover = mergeAccountQuotaSnapshotWindows(
      [liveExhaustedFiveHour],
      [rolloverBoundaryOnly],
      { provider: 'claude' }
    );
    expect(afterRollover).toHaveLength(1);
    expect(afterRollover[0]).toMatchObject({
      providerWindowId: 'five-hour',
      cycleEndMs: newCycleEnd,
      usedPercent: null,
      remainingPercent: null,
    });
    expect(afterRollover[0].display.usedPercent).toBeNull();
    expect(afterRollover[0].display.remainingPercent).toBeNull();

    const freshProgress = makeSnapshot({
      ...rolloverBoundaryOnly,
      observed_at_ms: newCycleStart + 60_000,
      used_percent: 14,
      remaining_percent: 86,
      field_sources: {
        quota: { source: 'response_header', observed_at_ms: newCycleStart + 60_000 },
        boundary: { source: 'response_header', observed_at_ms: newCycleStart + 30_000 },
      },
    });
    const afterFresh = mergeAccountQuotaSnapshotWindows(
      [liveExhaustedFiveHour],
      [freshProgress],
      { provider: 'claude' }
    );
    expect(afterFresh[0]).toMatchObject({
      providerWindowId: 'five-hour',
      cycleEndMs: newCycleEnd,
      usedPercent: 14,
      remainingPercent: 86,
    });
  });

  it('normalizes accounting_cycle and forecast_segment, fails closed on malformed fields, and clears stale values across updates', () => {
    const startMs = Date.parse('2026-12-20T00:00:00Z');
    const refillAtMs = Date.parse('2026-12-22T12:00:00Z');
    const obsMs = Date.parse('2026-12-22T14:00:00Z');
    const endMs = Date.parse('2026-12-27T00:00:00Z');
    const [normalized] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs,
          used_percent: 18,
          remaining_percent: 82,
          boundary_accuracy: 'exact',
          current_cycle: makeSnapshotCycle({
            id: 2,
            scheduled_start_ms: startMs,
            scheduled_end_ms: endMs,
            actual_start_ms: refillAtMs,
          }),
          accounting_cycle: {
            start_ms: startMs,
            end_ms: endMs,
            refill_count: 1,
            complete: true,
            last_refill_at_ms: refillAtMs,
            previous_start_ms: startMs - 7 * 24 * 3600 * 1000,
            previous_end_ms: startMs,
          },
          forecast_segment: {
            start_ms: refillAtMs,
            baseline_observed_at_ms: refillAtMs,
            baseline_used_percent: 3,
            observed_at_ms: obsMs,
            used_percent: 18,
            transition_kind: 'quota_refill',
            eligible: true,
            reason: 'same_end_drop',
          },
        }),
      ],
      { provider: 'claude' }
    );
    expect(normalized.cycleStartMs).toBe(refillAtMs);
    expect(normalized.accountingCycle).toEqual({
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: refillAtMs,
      previousStartMs: startMs - 7 * 24 * 3600 * 1000,
      previousEndMs: startMs,
    });
    expect(normalized.forecastSegment).toEqual({
      startMs: refillAtMs,
      baselineObservedAtMs: refillAtMs,
      baselineUsedPercent: 3,
      observedAtMs: obsMs,
      usedPercent: 18,
      transitionKind: 'quota_refill',
      eligible: true,
      reason: 'same_end_drop',
    });

    // Newer snapshot without optional fields clears stale accountingCycle/forecastSegment.
    const [cleared] = mergeAccountQuotaSnapshotWindows(
      [normalized],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs + 60_000,
          used_percent: 22,
          remaining_percent: 78,
          boundary_accuracy: 'exact',
          current_cycle: makeSnapshotCycle({
            id: 2,
            scheduled_start_ms: startMs,
            scheduled_end_ms: endMs,
            actual_start_ms: refillAtMs,
          }),
        }),
      ],
      { provider: 'claude' }
    );
    expect(cleared.accountingCycle).toBeUndefined();
    expect(cleared.forecastSegment).toBeUndefined();

    // Newer quota-only update clears stale forecastSegment.
    const [quotaCleared] = mergeAccountQuotaSnapshotWindows(
      [normalized],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs - 1_000,
          cycle_start_ms: startMs,
          cycle_end_ms: endMs,
          duration_seconds: 7 * 24 * 3600,
          used_percent: 25,
          remaining_percent: 75,
          field_sources: {
            quota: { source: 'response_header', observed_at_ms: obsMs + 30_000 },
          },
        }),
      ],
      { provider: 'claude' }
    );
    expect(quotaCleared.usedPercent).toBe(25);
    expect(quotaCleared.forecastSegment).toBeUndefined();

    // Malformed accounting_cycle and unsupported transition_kind normalize to null (not undefined).
    const [malformed] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs,
          boundary_accuracy: 'exact',
          current_cycle: makeSnapshotCycle({
            id: 2,
            scheduled_start_ms: startMs,
            scheduled_end_ms: endMs,
            actual_start_ms: startMs,
          }),
          accounting_cycle: {
            start_ms: endMs,
            end_ms: startMs,
            refill_count: 0,
            complete: true,
          },
          forecast_segment: {
            start_ms: startMs,
            baseline_observed_at_ms: startMs,
            baseline_used_percent: 0,
            observed_at_ms: obsMs,
            used_percent: 10,
            transition_kind: 'unknown_future_kind' as never,
            eligible: true,
          },
        }),
      ],
      { provider: 'claude' }
    );
    expect(malformed.accountingCycle).toBeNull();
    expect(malformed.forecastSegment).toBeNull();

    // Provisional sliding idle zero with accounting_cycle/forecast_segment stays unconfirmed.
    const [provisional] = mergeAccountQuotaSnapshotWindows(
      [makeDefinition()],
      [
        makeSnapshot({
          observed_at_ms: obsMs,
          boundary_accuracy: 'unknown',
          used_percent: 0,
          current_cycle: null as unknown as AccountQuotaSnapshotCycle,
          forecast_segment: {
            start_ms: startMs,
            baseline_observed_at_ms: startMs,
            baseline_used_percent: 0,
            observed_at_ms: obsMs,
            used_percent: 0,
            transition_kind: 'provisional',
            eligible: false,
          },
        }),
      ],
      { provider: 'codex' }
    );
    expect(provisional.cycleStartMs).toBeNull();
    expect(provisional.cycleEndMs).toBeNull();
    expect(provisional.display.resetAtMs).toBeNull();
  });

  it('normalizes accounting_cycle.previous_period independently, fails closed on malformed values, and clears stale values', () => {
    const startMs = Date.parse('2026-12-20T00:00:00Z');
    const endMs = Date.parse('2026-12-27T00:00:00Z');
    const obsMs = Date.parse('2026-12-22T14:00:00Z');
    const prevStartMs = Date.parse('2026-12-13T00:00:00Z');
    const prevActualEndMs = Date.parse('2026-12-18T06:00:00Z');
    const prevScheduledEndMs = Date.parse('2026-12-20T00:00:00Z');

    const [withPreviousPeriod] = mergeAccountQuotaSnapshotWindows(
      [],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs,
          boundary_accuracy: 'exact',
          current_cycle: makeSnapshotCycle({
            id: 2,
            scheduled_start_ms: startMs,
            scheduled_end_ms: endMs,
            actual_start_ms: startMs,
          }),
          accounting_cycle: {
            start_ms: startMs,
            end_ms: endMs,
            refill_count: 1,
            complete: true,
            last_refill_at_ms: startMs + 3_600_000,
            previous_period: {
              start_ms: prevStartMs,
              end_ms: prevActualEndMs,
              scheduled_start_ms: prevStartMs,
              scheduled_end_ms: prevScheduledEndMs,
              end_reason: 'early_reset',
              boundary_accuracy: 'exact',
              refill_count: 2,
            },
          },
        }),
      ],
      { provider: 'claude' }
    );
    expect(withPreviousPeriod.accountingCycle).toEqual({
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: startMs + 3_600_000,
      previousStartMs: null,
      previousEndMs: null,
      previousPeriod: {
        startMs: prevStartMs,
        endMs: prevActualEndMs,
        scheduledStartMs: prevStartMs,
        scheduledEndMs: prevScheduledEndMs,
        endReason: 'early_reset',
        boundaryAccuracy: 'exact',
        refillCount: 2,
      },
    });

    // Newer snapshot from an older server omitting previous_period clears stale previousPeriod.
    const [clearedPreviousPeriod] = mergeAccountQuotaSnapshotWindows(
      [withPreviousPeriod],
      [
        makeSnapshot({
          provider_window_id: 'seven-day',
          window_kind: 'weekly',
          observed_at_ms: obsMs + 60_000,
          boundary_accuracy: 'exact',
          current_cycle: makeSnapshotCycle({
            id: 2,
            scheduled_start_ms: startMs,
            scheduled_end_ms: endMs,
            actual_start_ms: startMs,
          }),
          accounting_cycle: {
            start_ms: startMs,
            end_ms: endMs,
            refill_count: 1,
            complete: true,
            last_refill_at_ms: startMs + 3_600_000,
          },
        }),
      ],
      { provider: 'claude' }
    );
    expect(clearedPreviousPeriod.accountingCycle?.previousPeriod).toBeUndefined();

    // Malformed previous_period normalizes to null while leaving accountingCycle intact.
    const malformedPayloads: unknown[] = [
      null,
      {
        start_ms: prevStartMs,
        end_ms: startMs + 1,
        end_reason: 'scheduled',
        boundary_accuracy: 'exact',
        refill_count: 0,
      },
      {
        start_ms: prevActualEndMs,
        end_ms: prevStartMs,
        end_reason: 'scheduled',
        boundary_accuracy: 'exact',
        refill_count: 0,
      },
      {
        start_ms: prevStartMs,
        end_ms: prevActualEndMs,
        end_reason: 'quota_refill',
        boundary_accuracy: 'exact',
        refill_count: 0,
      },
      {
        start_ms: prevStartMs,
        end_ms: prevActualEndMs,
        end_reason: 'provider_reset',
        boundary_accuracy: 'estimated',
        refill_count: 0,
      },
      {
        start_ms: prevStartMs,
        end_ms: prevActualEndMs,
        end_reason: 'provider_reset',
        boundary_accuracy: 'derived',
        refill_count: -1,
      },
      {
        start_ms: prevStartMs,
        end_ms: prevActualEndMs,
        scheduled_start_ms: prevScheduledEndMs,
        scheduled_end_ms: prevStartMs,
        end_reason: 'early_reset',
        boundary_accuracy: 'exact',
        refill_count: 0,
      },
      {
        start_ms: prevStartMs,
        end_ms: prevActualEndMs,
        end_reason: 'scheduled',
        boundary_accuracy: 'exact',
        refill_count: 1.5,
      },
    ];
    malformedPayloads.forEach((payload) => {
      const [result] = mergeAccountQuotaSnapshotWindows(
        [],
        [
          makeSnapshot({
            provider_window_id: 'seven-day',
            window_kind: 'weekly',
            observed_at_ms: obsMs,
            boundary_accuracy: 'exact',
            current_cycle: makeSnapshotCycle({
              id: 2,
              scheduled_start_ms: startMs,
              scheduled_end_ms: endMs,
              actual_start_ms: startMs,
            }),
            accounting_cycle: {
              start_ms: startMs,
              end_ms: endMs,
              refill_count: 0,
              complete: true,
              previous_period: payload as never,
            },
          }),
        ],
        { provider: 'claude' }
      );
      expect(result.accountingCycle).toEqual({
        startMs,
        endMs,
        refillCount: 0,
        complete: true,
        lastRefillAtMs: null,
        previousStartMs: null,
        previousEndMs: null,
        previousPeriod: null,
      });
    });
  });
});

describe('getConfirmedApiQueryQuotaSnapshotAtMs', () => {
  it('returns the newest active api_query observation even when stale, and ignores header/history/inactive snapshots', () => {
    expect(getConfirmedApiQueryQuotaSnapshotAtMs(undefined)).toBe(0);
    expect(getConfirmedApiQueryQuotaSnapshotAtMs([])).toBe(0);

    const result = getConfirmedApiQueryQuotaSnapshotAtMs([
      makeSnapshot({
        provider_window_id: 'five-hour',
        source: 'api_query',
        observed_at_ms: 5_000,
        stale: true,
      }),
      makeSnapshot({
        provider_window_id: 'seven-day',
        source: 'response_header',
        observed_at_ms: 9_000,
      }),
      makeSnapshot({
        provider_window_id: 'history-only',
        source: 'api_query',
        observed_at_ms: 10_000,
        current_cycle: makeSnapshotCycle({ history_only: true }),
      }),
      makeSnapshot({
        provider_window_id: 'inactive-window',
        source: 'api_query',
        observed_at_ms: 11_000,
        availability: 'inactive',
      }),
      makeSnapshot({
        provider_window_id: 'pending-absent-window',
        source: 'api_query',
        observed_at_ms: 12_000,
        availability: 'pending_absent',
      }),
      makeSnapshot({
        provider_window_id: 'header-field-source',
        source: 'api_query',
        observed_at_ms: 13_000,
        field_sources: {
          quota: { source: 'response_header', observed_at_ms: 13_000 },
        },
      }),
      makeSnapshot({
        provider_window_id: 'explicit-api-query-field-source',
        source: 'response_header',
        observed_at_ms: 14_000,
        field_sources: {
          quota: { source: 'api_query', observed_at_ms: 7_500 },
        },
      }),
    ]);
    expect(result).toBe(7_500);
  });

  it('ignores invalid, zero, negative, or non-finite timestamps', () => {
    expect(
      getConfirmedApiQueryQuotaSnapshotAtMs([
        makeSnapshot({ provider_window_id: 'zero', source: 'api_query', observed_at_ms: 0 }),
        makeSnapshot({ provider_window_id: 'neg', source: 'api_query', observed_at_ms: -500 }),
        makeSnapshot({ provider_window_id: 'nan', source: 'api_query', observed_at_ms: Number.NaN }),
        makeSnapshot({
          provider_window_id: 'inf',
          source: 'api_query',
          observed_at_ms: Number.POSITIVE_INFINITY,
        }),
        makeSnapshot({
          provider_window_id: 'field-nan',
          source: 'api_query',
          observed_at_ms: Number.NEGATIVE_INFINITY,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: Number.NaN },
          },
        }),
      ])
    ).toBe(0);

    expect(
      getConfirmedApiQueryQuotaSnapshotAtMs([
        makeSnapshot({ provider_window_id: 'nan', source: 'api_query', observed_at_ms: Number.NaN }),
        makeSnapshot({ provider_window_id: 'valid', source: 'api_query', observed_at_ms: 8_200 }),
      ])
    ).toBe(8_200);
  });

  it('preserves quota progress observation timestamp for remaining-only snapshots without letting metadata updates revive stale progress', () => {
    const quotaAtMs = Date.parse('2026-12-31T04:00:00Z');
    const metadataAtMs = Date.parse('2026-12-31T05:00:00Z');
    const merged = mergeAccountQuotaSnapshotWindows(
      [],
      [
        {
          provider_window_id: 'weekly',
          window_kind: 'weekly',
          window_mode: 'fixed',
          model_scope_kind: 'all',
          source: 'api_query',
          observed_at_ms: metadataAtMs,
          boundary_accuracy: 'exact',
          duration_seconds: 604_800,
          remaining_percent: 80,
          field_sources: {
            quota: { source: 'api_query', observed_at_ms: quotaAtMs },
            boundary: { source: 'api_query', observed_at_ms: metadataAtMs },
          },
          stale: false,
          availability: 'active',
        },
      ],
      { provider: 'kimi' }
    );

    expect(merged).toHaveLength(1);
    expect(merged[0].remainingPercent).toBe(80);
    expect(merged[0].observedAtMs).toBe(metadataAtMs);
    expect(merged[0].quotaProgressObservedAtMs).toBeNull();
    expect(merged[0].display.quotaObservedAtMs).toBe(quotaAtMs);
  });
});
