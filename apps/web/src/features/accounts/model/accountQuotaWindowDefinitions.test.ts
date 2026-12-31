import { describe, expect, it } from 'vitest';
import type { AccountQuotaDisplayWindow } from './accountQuotaDisplayWindows';
import {
  buildAccountQuotaUsageRanges,
  buildAccountQuotaWindowDefinitions,
  isValidAccountingPreviousPeriod,
  resolveAccountingPreviousUsageRange,
} from './accountQuotaWindowDefinitions';
import type { AccountQuotaCycleDefinition } from './accountQuotaWindowDefinitions';

const makeWindow = (overrides: Partial<AccountQuotaDisplayWindow>): AccountQuotaDisplayWindow => ({
  key: 'five-hour',
  label: '5 hours',
  kind: 'five_hour',
  remainingPercent: 60,
  usedPercent: 40,
  resetLabel: 'reset',
  resetAccuracy: 'exact',
  limitWindowSeconds: 5 * 60 * 60,
  resetAtMs: 38_000_000,
  fromMs: 20_000_000,
  toMs: 30_000_000,
  source: 'codex',
  observationSource: 'api_query',
  observedAtMs: 30_000_000,
  quotaProgressObservedAtMs: 30_000_000,
  windowMode: 'fixed',
  cycleStartMs: 20_000_000,
  cycleEndMs: 38_000_000,
  modelScope: { kind: 'all', complete: true },
  ...overrides,
});

const makeCycle = (
  overrides: Partial<AccountQuotaCycleDefinition> = {}
): AccountQuotaCycleDefinition => ({
  id: 2,
  activationId: 1,
  state: 'active',
  scheduledStartMs: 20_000_000,
  scheduledEndMs: 38_000_000,
  actualStartMs: 20_000_000,
  actualEndMs: null,
  durationSeconds: 18_000,
  boundaryAccuracy: 'exact',
  endReason: '',
  parentCycleId: null,
  forecastEligible: true,
  ...overrides,
});

describe('accountQuotaWindowDefinitions', () => {
  it('propagates quota progress provenance separately from generic observation time', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([
      makeWindow({ observedAtMs: 30_000_000, quotaProgressObservedAtMs: 20_000_000 }),
    ]);

    expect(definition.observedAtMs).toBe(30_000_000);
    expect(definition.quotaProgressObservedAtMs).toBe(20_000_000);
  });

  it('builds separate current and previous half-open ranges for fixed windows', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: 20_000_000, toMs: 30_000_000 },
      { period: 'previous', fromMs: 2_000_000, toMs: 20_000_000 },
    ]);
  });

  it('classifies a complete fixed relative Header boundary as derived', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([
      makeWindow({
        observationSource: 'response_header',
        resetAccuracy: 'estimated',
      }),
    ]);

    expect(definition.boundaryAccuracy).toBe('derived');
  });

  it('uses actual lifecycle cycle bounds instead of subtracting the nominal duration', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.currentCycle = {
      id: 2,
      activationId: 1,
      state: 'active',
      scheduledStartMs: 20_000_000,
      scheduledEndMs: 38_000_000,
      actualStartMs: 20_000_000,
      actualEndMs: null,
      durationSeconds: 18_000,
      boundaryAccuracy: 'exact',
      endReason: '',
      parentCycleId: null,
      forecastEligible: true,
    };
    definition.previousCycle = {
      id: 1,
      activationId: 1,
      state: 'closed',
      scheduledStartMs: 2_000_000,
      scheduledEndMs: 20_000_000,
      actualStartMs: 8_000_000,
      actualEndMs: 20_000_000,
      durationSeconds: 18_000,
      boundaryAccuracy: 'exact',
      endReason: 'early_reset',
      parentCycleId: null,
      forecastEligible: false,
    };

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: 20_000_000, toMs: 30_000_000 },
      { period: 'previous', fromMs: 8_000_000, toMs: 20_000_000 },
    ]);
  });

  it('keeps a reliable previous cycle when the current cycle is provisional', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.boundaryAccuracy = 'unknown';
    definition.currentCycle = makeCycle({
      state: 'provisional',
      boundaryAccuracy: 'unknown',
    });
    definition.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      scheduledStartMs: 2_000_000,
      scheduledEndMs: 20_000_000,
      actualStartMs: 8_000,
      actualEndMs: 20_000,
      boundaryAccuracy: 'exact',
      endReason: 'scheduled',
      forecastEligible: false,
    });

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'previous', fromMs: 8_000, toMs: 20_000 },
    ]);
  });

  it('keeps reliable previous usage but rejects a stale lifecycle current cycle', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000);
    definition.stale = true;
    definition.availability = 'active';
    definition.currentCycle = makeCycle({
      state: 'active',
      scheduledStartMs: 10_000,
      scheduledEndMs: 20_000,
      actualStartMs: 10_000,
      boundaryAccuracy: 'exact',
    });
    definition.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      scheduledStartMs: 1_000,
      scheduledEndMs: 8_000,
      actualStartMs: 1_000,
      actualEndMs: 8_000,
      boundaryAccuracy: 'exact',
      endReason: 'scheduled',
      forecastEligible: false,
    });

    expect(buildAccountQuotaUsageRanges(definition, 30_000)).toEqual([
      { period: 'previous', fromMs: 1_000, toMs: 8_000 },
    ]);
  });

  it('rejects both lifecycle ranges when both cycles have unreliable boundaries', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.boundaryAccuracy = 'unknown';
    definition.currentCycle = makeCycle({
      state: 'provisional',
      boundaryAccuracy: 'unknown',
    });
    definition.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      actualStartMs: 8_000,
      actualEndMs: 20_000,
      boundaryAccuracy: 'estimated',
    });

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([]);
  });

  it('keeps an observation gap outside both lifecycle usage ranges', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.currentCycle = {
      id: 2,
      activationId: 1,
      state: 'active',
      scheduledStartMs: 25_000_000,
      scheduledEndMs: 38_000_000,
      actualStartMs: 25_000_000,
      actualEndMs: null,
      durationSeconds: 18_000,
      boundaryAccuracy: 'exact',
      endReason: '',
      parentCycleId: null,
      forecastEligible: true,
    };
    definition.previousCycle = {
      id: 1,
      activationId: 1,
      state: 'closed',
      scheduledStartMs: 2_000_000,
      scheduledEndMs: 20_000_000,
      actualStartMs: 8_000_000,
      actualEndMs: 20_000_000,
      durationSeconds: 18_000,
      boundaryAccuracy: 'exact',
      endReason: 'scheduled',
      parentCycleId: null,
      forecastEligible: true,
    };

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: 25_000_000, toMs: 30_000_000 },
      { period: 'previous', fromMs: 8_000_000, toMs: 20_000_000 },
    ]);
  });

  it('does not invent a previous range for the first lifecycle cycle', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.currentCycle = {
      id: 1,
      activationId: 1,
      state: 'active',
      scheduledStartMs: 20_000_000,
      scheduledEndMs: 38_000_000,
      actualStartMs: 20_000_000,
      actualEndMs: null,
      durationSeconds: 18_000,
      boundaryAccuracy: 'exact',
      endReason: '',
      parentCycleId: null,
      forecastEligible: true,
    };
    definition.previousCycle = null;

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: 20_000_000, toMs: 30_000_000 },
    ]);
  });

  it('uses previous_equal_range for rolling windows and never labels it previous', () => {
    const [definition] = buildAccountQuotaWindowDefinitions(
      [
        makeWindow({
          key: 'rolling-24h',
          windowMode: 'rolling',
          limitWindowSeconds: 24 * 60 * 60,
          cycleStartMs: null,
          cycleEndMs: null,
          resetAtMs: null,
          resetAccuracy: 'estimated',
        }),
      ],
      200_000_000
    );
    expect(
      buildAccountQuotaUsageRanges(definition, 200_000_000).map((item) => item.period)
    ).toEqual(['current', 'previous_equal_range']);
  });

  it('sorts timed windows by duration and places non-window quota last', () => {
    const definitions = buildAccountQuotaWindowDefinitions(
      [
        makeWindow({
          key: 'billing',
          kind: 'billing',
          windowMode: 'non_window',
          limitWindowSeconds: null,
        }),
        makeWindow({ key: 'weekly', kind: 'weekly', limitWindowSeconds: 7 * 24 * 60 * 60 }),
        makeWindow({ key: 'five-hour', limitWindowSeconds: 5 * 60 * 60 }),
      ],
      20_000_000
    );
    expect(definitions.map((item) => item.key)).toEqual(['five-hour', 'weekly', 'billing']);
  });

  it('does not generate ranges from unknown boundaries', () => {
    const [definition] = buildAccountQuotaWindowDefinitions(
      [makeWindow({ windowMode: 'unknown', resetAccuracy: 'unknown', cycleStartMs: null })],
      20_000_000
    );
    expect(buildAccountQuotaUsageRanges(definition, 20_000_000)).toEqual([]);
  });

  it('rejects non-finite usage durations instead of producing invalid ranges', () => {
    const [definition] = buildAccountQuotaWindowDefinitions([
      makeWindow({ limitWindowSeconds: Number.POSITIVE_INFINITY }),
    ]);

    expect(buildAccountQuotaUsageRanges(definition, 20_000_000)).toEqual([]);
  });

  it('uses accountingCycle bounds and emits inclusive observed cutoff deduped against current', () => {
    const startMs = 20_000_000;
    const endMs = 38_000_000;
    const prevStartMs = 2_000_000;
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    // Legacy previousCycle must be ignored when accountingCycle is present.
    definition.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      actualStartMs: startMs - 1_000,
      actualEndMs: startMs,
      endReason: 'early_reset',
      forecastEligible: false,
    });
    definition.accountingCycle = {
      startMs,
      endMs,
      refillCount: 0,
      complete: true,
      previousStartMs: prevStartMs,
      previousEndMs: startMs,
    };
    definition.forecastSegment = {
      startMs,
      baselineObservedAtMs: startMs,
      baselineUsedPercent: 0,
      observedAtMs: 30_000_000,
      usedPercent: 40,
      transitionKind: 'scheduled',
      eligible: true,
    };

    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'current', fromMs: startMs, toMs: 30_000_001, variant: 'observed' },
      { period: 'previous', fromMs: prevStartMs, toMs: startMs },
    ]);

    // When observedAtMs + 1 === current.toMs, observed is deduplicated away.
    definition.forecastSegment = {
      ...definition.forecastSegment,
      observedAtMs: 29_999_999,
    };
    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'previous', fromMs: prevStartMs, toMs: startMs },
    ]);
  });

  it('emits observed and baseline-excluded segment ranges for refills and omits previous when absent from accountingCycle', () => {
    const naturalStartMs = 10_000_000;
    const refillAtMs = 20_000_000;
    const obsMs = 25_000_000;
    const naturalEndMs = 28_000_000;
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 26_000_000);
    definition.currentCycle = makeCycle({
      id: 3,
      actualStartMs: refillAtMs,
      scheduledStartMs: naturalStartMs,
      scheduledEndMs: naturalEndMs,
    });
    // Split pre-refill segment in legacy previousCycle must never be queried as previous.
    definition.previousCycle = makeCycle({
      id: 2,
      state: 'closed',
      actualStartMs: naturalStartMs,
      actualEndMs: refillAtMs,
      endReason: 'early_reset',
      forecastEligible: false,
    });
    definition.accountingCycle = {
      startMs: naturalStartMs,
      endMs: naturalEndMs,
      refillCount: 2,
      complete: true,
      lastRefillAtMs: refillAtMs,
      previousStartMs: null,
      previousEndMs: null,
    };
    definition.forecastSegment = {
      startMs: refillAtMs,
      baselineObservedAtMs: refillAtMs,
      baselineUsedPercent: 3,
      observedAtMs: obsMs,
      usedPercent: 18,
      transitionKind: 'quota_refill',
      eligible: true,
    };

    expect(buildAccountQuotaUsageRanges(definition, 26_000_000)).toEqual([
      { period: 'current', fromMs: naturalStartMs, toMs: 26_000_000 },
      { period: 'current', fromMs: naturalStartMs, toMs: obsMs + 1, variant: 'observed' },
      { period: 'current', fromMs: refillAtMs + 1, toMs: obsMs + 1, variant: 'segment' },
    ]);
  });

  it('keeps synthetic P0 early_reset/counter_correction inclusive and emits ordinary observed cutoff when snapshot lags', () => {
    const startMs = 20_000_000;
    const endMs = 38_000_000;
    const [defCorrection] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    defCorrection.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    defCorrection.accountingCycle = {
      startMs,
      endMs,
      refillCount: 0,
      complete: true,
    };
    defCorrection.forecastSegment = {
      startMs,
      baselineObservedAtMs: startMs,
      baselineUsedPercent: 0,
      observedAtMs: 25_000_000,
      usedPercent: 12,
      transitionKind: 'counter_correction',
      eligible: true,
    };
    expect(buildAccountQuotaUsageRanges(defCorrection, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'current', fromMs: startMs, toMs: 25_000_001, variant: 'observed' },
    ]);

    // Ordinary path (no forecastSegment) emits observed cutoff when snapshot is behind nowMs.
    const [defOrdinary] = buildAccountQuotaWindowDefinitions(
      [makeWindow({ quotaProgressObservedAtMs: 25_000_000, usedPercent: 25 })],
      30_000_000
    );
    expect(buildAccountQuotaUsageRanges(defOrdinary, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'current', fromMs: startMs, toMs: 25_000_001, variant: 'observed' },
      { period: 'previous', fromMs: 2_000_000, toMs: startMs },
    ]);
  });

  it('suppresses forecast-aligned ranges for incomplete accounting, provisional segments, and sub-1pp deltas', () => {
    const startMs = 20_000_000;
    const endMs = 38_000_000;
    const [definition] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    definition.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    definition.accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: false,
      lastRefillAtMs: 22_000_000,
    };
    definition.forecastSegment = {
      startMs: 22_000_000,
      baselineObservedAtMs: 22_000_000,
      baselineUsedPercent: 0,
      observedAtMs: 25_000_000,
      usedPercent: 10,
      transitionKind: 'quota_refill',
      eligible: true,
    };
    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);

    definition.accountingCycle = { ...definition.accountingCycle, complete: true };
    definition.forecastSegment = { ...definition.forecastSegment, usedPercent: 0.5 };
    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);

    definition.forecastSegment = {
      ...definition.forecastSegment,
      usedPercent: 10,
      transitionKind: 'provisional',
    };
    expect(buildAccountQuotaUsageRanges(definition, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);
  });

  it('queries history_only previousCycle when accountingCycle lacks native previous, enforces reliable boundaries, and preserves native priority', () => {
    const startMs = 20_000_000;
    const endMs = 38_000_000;
    const histStartMs = 2_000_000;
    const histEndMs = 19_000_000;
    const nativePrevStartMs = 4_000_000;

    const [linked] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    linked.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    linked.accountingCycle = {
      startMs,
      endMs,
      refillCount: 0,
      complete: true,
    };
    linked.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      scheduledStartMs: histStartMs,
      scheduledEndMs: histEndMs,
      actualStartMs: histStartMs,
      actualEndMs: histEndMs,
      boundaryAccuracy: 'derived',
      endReason: 'scheduled',
      forecastEligible: false,
      historyOnly: true,
    });
    expect(buildAccountQuotaUsageRanges(linked, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'previous', fromMs: histStartMs, toMs: histEndMs },
    ]);

    // Valid native accounting previous takes priority over historyOnly previousCycle.
    linked.accountingCycle = {
      ...linked.accountingCycle,
      previousStartMs: nativePrevStartMs,
      previousEndMs: startMs,
    };
    expect(buildAccountQuotaUsageRanges(linked, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'previous', fromMs: nativePrevStartMs, toMs: startMs },
    ]);

    // Unreliable boundary on historyOnly previousCycle is rejected.
    linked.accountingCycle = { startMs, endMs, refillCount: 0, complete: true };
    linked.previousCycle = { ...linked.previousCycle, boundaryAccuracy: 'estimated' };
    expect(buildAccountQuotaUsageRanges(linked, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);

    // Ordinary lifecycle previousCycle without historyOnly never overrides accountingCycle.
    linked.previousCycle = {
      ...linked.previousCycle,
      boundaryAccuracy: 'exact',
      historyOnly: false,
    };
    expect(buildAccountQuotaUsageRanges(linked, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);

    // Refill current/observed/segment ranges stay intact alongside display-only history previous.
    const refillAtMs = 24_000_000;
    const obsMs = 27_000_000;
    linked.currentCycle = makeCycle({
      actualStartMs: refillAtMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    linked.accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: refillAtMs,
    };
    linked.forecastSegment = {
      startMs: refillAtMs,
      baselineObservedAtMs: refillAtMs,
      baselineUsedPercent: 4,
      observedAtMs: obsMs,
      usedPercent: 18,
      transitionKind: 'quota_refill',
      eligible: true,
    };
    linked.previousCycle = {
      ...linked.previousCycle,
      boundaryAccuracy: 'exact',
      historyOnly: true,
    };
    expect(buildAccountQuotaUsageRanges(linked, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'current', fromMs: startMs, toMs: obsMs + 1, variant: 'observed' },
      { period: 'current', fromMs: refillAtMs + 1, toMs: obsMs + 1, variant: 'segment' },
      { period: 'previous', fromMs: histStartMs, toMs: histEndMs },
    ]);
  });

  it('resolves accountingCycle.previousPeriod with native priority, strict end<=start, malformed fail-closed, and expired window handling', () => {
    const startMs = 20_000_000;
    const endMs = 38_000_000;
    const nativePrevStartMs = 2_000_000;
    const nativePrevEndMs = startMs;
    const periodStartMs = 3_000_000;
    const periodEndMs = 18_000_000;
    const histStartMs = 4_000_000;
    const histEndMs = 17_000_000;

    expect(
      isValidAccountingPreviousPeriod(
        {
          startMs: periodStartMs,
          endMs: startMs,
          endReason: 'scheduled',
          boundaryAccuracy: 'derived',
          refillCount: 0,
        },
        startMs
      )
    ).toBe(true);
    expect(
      isValidAccountingPreviousPeriod(
        {
          startMs: periodStartMs,
          endMs: startMs + 1,
          endReason: 'scheduled',
          boundaryAccuracy: 'exact',
          refillCount: 0,
        },
        startMs
      )
    ).toBe(false);

    const [def] = buildAccountQuotaWindowDefinitions([makeWindow({})], 30_000_000);
    def.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });

    // Valid native previous range wins even when a different valid previousPeriod exists; only one previous request is emitted.
    def.accountingCycle = {
      startMs,
      endMs,
      refillCount: 0,
      complete: true,
      previousStartMs: nativePrevStartMs,
      previousEndMs: nativePrevEndMs,
      previousPeriod: {
        startMs: periodStartMs,
        endMs: periodEndMs,
        scheduledStartMs: periodStartMs,
        scheduledEndMs: startMs,
        endReason: 'early_reset',
        boundaryAccuracy: 'exact',
        refillCount: 2,
      },
    };
    expect(
      resolveAccountingPreviousUsageRange(def.accountingCycle, def.currentCycle, def.previousCycle)
    ).toEqual({
      fromMs: nativePrevStartMs,
      toMs: nativePrevEndMs,
      historyOnly: false,
      source: 'accounting_previous',
    });
    expect(buildAccountQuotaUsageRanges(def, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'previous', fromMs: nativePrevStartMs, toMs: nativePrevEndMs },
    ]);

    // Without native previous range, valid previousPeriod wins over historyOnly and ordinary refill fragments.
    def.previousCycle = makeCycle({
      id: 1,
      state: 'closed',
      actualStartMs: histStartMs,
      actualEndMs: histEndMs,
      boundaryAccuracy: 'exact',
      endReason: 'early_reset',
      forecastEligible: false,
      historyOnly: true,
    });
    def.accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: 24_000_000,
      previousPeriod: {
        startMs: periodStartMs,
        endMs: periodEndMs,
        scheduledStartMs: periodStartMs,
        scheduledEndMs: startMs,
        endReason: 'provider_reset',
        boundaryAccuracy: 'derived',
        refillCount: 1,
      },
    };
    expect(
      resolveAccountingPreviousUsageRange(def.accountingCycle, def.currentCycle, def.previousCycle)
    ).toEqual({
      fromMs: periodStartMs,
      toMs: periodEndMs,
      historyOnly: true,
      source: 'accounting_previous_period',
    });
    expect(buildAccountQuotaUsageRanges(def, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'previous', fromMs: periodStartMs, toMs: periodEndMs },
    ]);

    // Expired window does not emit current usage query, while retaining reliable previousPeriod query.
    def.stale = true;
    expect(buildAccountQuotaUsageRanges(def, 40_000_000)).toEqual([
      { period: 'previous', fromMs: periodStartMs, toMs: periodEndMs },
    ]);
    def.stale = false;

    // Explicit malformed previousPeriod (null) fails closed and never falls back to refill fragment or historyOnly.
    def.accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: 24_000_000,
      previousPeriod: null,
    };
    expect(
      resolveAccountingPreviousUsageRange(def.accountingCycle, def.currentCycle, def.previousCycle)
    ).toBeNull();
    def.previousCycle = { ...def.previousCycle, historyOnly: false };
    expect(buildAccountQuotaUsageRanges(def, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
    ]);

    // Cross-window independence: another window without previousPeriod keeps history_only fallback.
    const [other] = buildAccountQuotaWindowDefinitions(
      [makeWindow({ key: 'seven-day', limitWindowSeconds: 7 * 24 * 3600 })],
      30_000_000
    );
    other.currentCycle = makeCycle({
      actualStartMs: startMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    other.accountingCycle = { startMs, endMs, refillCount: 0, complete: true };
    other.previousCycle = makeCycle({
      id: 9,
      state: 'closed',
      actualStartMs: histStartMs,
      actualEndMs: histEndMs,
      boundaryAccuracy: 'exact',
      endReason: 'scheduled',
      forecastEligible: false,
      historyOnly: true,
    });
    expect(
      resolveAccountingPreviousUsageRange(
        other.accountingCycle,
        other.currentCycle,
        other.previousCycle
      )
    ).toEqual({
      fromMs: histStartMs,
      toMs: histEndMs,
      historyOnly: true,
      source: 'history_only',
    });

    // Refill current/observed/segment ranges stay intact alongside independent previousPeriod.
    const refillAtMs = 24_000_000;
    const obsMs = 27_000_000;
    def.currentCycle = makeCycle({
      actualStartMs: refillAtMs,
      scheduledStartMs: startMs,
      scheduledEndMs: endMs,
    });
    def.accountingCycle = {
      startMs,
      endMs,
      refillCount: 1,
      complete: true,
      lastRefillAtMs: refillAtMs,
      previousPeriod: {
        startMs: periodStartMs,
        endMs: periodEndMs,
        scheduledStartMs: periodStartMs,
        scheduledEndMs: startMs,
        endReason: 'early_reset',
        boundaryAccuracy: 'exact',
        refillCount: 2,
      },
    };
    def.forecastSegment = {
      startMs: refillAtMs,
      baselineObservedAtMs: refillAtMs,
      baselineUsedPercent: 4,
      observedAtMs: obsMs,
      usedPercent: 18,
      transitionKind: 'quota_refill',
      eligible: true,
    };
    expect(buildAccountQuotaUsageRanges(def, 30_000_000)).toEqual([
      { period: 'current', fromMs: startMs, toMs: 30_000_000 },
      { period: 'current', fromMs: startMs, toMs: obsMs + 1, variant: 'observed' },
      { period: 'current', fromMs: refillAtMs + 1, toMs: obsMs + 1, variant: 'segment' },
      { period: 'previous', fromMs: periodStartMs, toMs: periodEndMs },
    ]);
  });
});
