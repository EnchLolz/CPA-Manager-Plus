import { describe, expect, it } from 'vitest';
import type { AfterEnterModel, CityTowerPoint } from '../storyModel';
import { buildFirstLightTimeline, nearestFirstLightDay } from '../firstLightTimeline';

function makeTower(date: string, tokens: number, isPeak = false, heightNorm = 0.5): CityTowerPoint {
  return {
    date,
    dayIndex: 0,
    tokens,
    calls: Math.max(1, Math.round(tokens / 5000)),
    heightNorm,
    dominantModelIdx: 0,
    dominantModelName: 'gemini-4-neon-xhigh',
    colorHex: '#38bdf8',
    isPeak,
  };
}

function makeModel(cityTowers: CityTowerPoint[]): AfterEnterModel {
  return {
    snapshotId: 'snap-fl',
    year: 2026,
    timezone: 'Asia/Shanghai',
    isInstanceScope: true,
    scopeLabel: 'instance',
    hasData: cityTowers.length > 0,
    isPartialYear: false,
    isPartialCoverage: false,
    firstDate: cityTowers[0]?.date ?? null,
    lastDate: cityTowers[cityTowers.length - 1]?.date ?? null,
    activeDays: cityTowers.length,
    longestStreakDays: Math.min(cityTowers.length, 10),
    totalTokens: cityTowers.reduce((s, t) => s + t.tokens, 0),
    totalRequests: cityTowers.reduce((s, t) => s + t.calls, 0),
    distinctModels: 1,
    cacheReadTokens: 0,
    cacheHitRatio: 0,
    regularOutputTokens: 0,
    reasoningTokens: 0,
    longContextRatio: 0,
    avgDailyTokens: 0,
    peakDayDate: cityTowers.find((t) => t.isPeak)?.date ?? cityTowers[0]?.date ?? null,
    peakDayTokens: cityTowers.find((t) => t.isPeak)?.tokens ?? 0,
    peakDaySharePct: 0,
    peakVsOtherActiveRatio: null,
    peakDayHourly: new Array(24).fill(0),
    hasPeakDayHourly: false,
    peakDayHourlyBasis: null,
    peakDayHourPeak: 13,
    peakDayDominantModel: 'gemini-4-neon-xhigh',
    peakDayClues: null,
    hourlyTotals: new Array(24).fill(0),
    nightSharePct: 0,
    weekendSharePct: 0,
    cityTowers,
    models: [],
    topModel: null,
    topClients: [],
    ticketCandidates: [],
    guessMode: 'solo',
    hasCallVsTokenInversion: false,
    callLeader: null,
    peakConcurrency: 1,
    peakConcurrencyAtMs: 0,
    burstWindowStartMs: 0,
    burstWindowEndMs: 0,
    burstStartedCount: 0,
    burstOverlappingCount: 0,
    burstSampled: false,
    burstTruncated: false,
    burstTracks: [],
    burstLaneCount: 0,
    pricingAvailable: false,
    pricingCoveragePct: 0,
    estimatedCostUsd: null,
    estimatedCacheSavingUsd: null,
    unpricedRequests: 0,
    receiptDeptKey: 'dept',
    receiptStampKey: 'stamp',
    primaryRole: {
      id: 'scroll_architect',
      enSubtitle: 'SCROLL ARCHITECT',
      accentHex: '#3b82f6',
      secondaryHex: '#93c5fd',
      evidenceMetric: '',
      score: 100,
    },
    subRoles: [],
    allQualifiedRoles: [],
    signatureSlots: [],
    rawTruncatedByRetention: false,
    incompleteDaysCount: 0,
  };
}

describe('buildFirstLightTimeline', () => {
  it('centers a single active day and suppresses redundant peak/last anchors', () => {
    const layout = buildFirstLightTimeline(makeModel([makeTower('2026-11-04', 42_000, true, 1)]));
    expect(layout.isSingleDay).toBe(true);
    expect(layout.needles).toHaveLength(1);
    expect(layout.needles[0].xPct).toBe(50);
    expect(layout.needles[0].isFirst).toBe(true);
    expect(layout.showPeakAnchor).toBe(false);
    expect(layout.showLastAnchor).toBe(false);
  });

  it('preserves real calendar gaps and places peak anchor at exact peak needle coordinate', () => {
    const towers = [
      makeTower('2026-11-01', 100_000, false, 0.3),
      makeTower('2026-11-02', 120_000, false, 0.4),
      // 10-day quiet gap
      makeTower('2026-11-12', 900_000, true, 1.0),
      makeTower('2026-11-21', 200_000, false, 0.5),
    ];
    const layout = buildFirstLightTimeline(makeModel(towers));
    expect(layout.isSingleDay).toBe(false);
    expect(layout.showPeakAnchor).toBe(true);
    expect(layout.peakNeedle?.date).toBe('2026-11-12');
    expect(layout.peakNeedle?.heightPct).toBe(100);
    // Gap between day 2 and day 12 must be much wider than between day 1 and day 2
    const gap12 = layout.needles[1].xPct - layout.needles[0].xPct;
    const gap23 = layout.needles[2].xPct - layout.needles[1].xPct;
    expect(gap23).toBeGreaterThan(gap12 * 5);
    // First needle ignites before chronological sweep
    expect(layout.needles[0].revealDelayMs).toBeLessThan(layout.needles[1].revealDelayMs);
    // Expressive valley contrast + smooth SVG mountain ridge & aurora area generated
    expect(layout.needles[1].heightPct).toBeLessThan(40);
    expect(layout.ridgePath.startsWith('M ')).toBe(true);
    expect(layout.auroraAreaPath.endsWith('Z')).toBe(true);
    expect(layout.stardustMotes.length).toBeGreaterThanOrEqual(2);
  });

  it('moves a crowded peak label to another row, retaining the real day coordinate', () => {
    const towers = [
      makeTower('2026-11-01', 100_000, false, 0.3),
      makeTower('2026-11-10', 120_000, false, 0.4),
      makeTower('2026-11-29', 900_000, true, 1.0),
      makeTower('2026-11-30', 200_000, false, 0.5),
    ];
    const layout = buildFirstLightTimeline(makeModel(towers));
    expect(layout.peakNeedle?.date).toBe('2026-11-29');
    expect(layout.showPeakAnchor).toBe(true);
    expect(layout.peakNeedsOffset).toBe(true);
    expect(layout.showLastAnchor).toBe(true);
  });

  it('keeps every dense calendar day individually selectable at its position', () => {
    const towers = Array.from({ length: 365 }, (_, idx) =>
      makeTower(new Date(Date.UTC(2026, 0, 1 + idx)).toISOString().slice(0, 10), idx + 1)
    );
    const layout = buildFirstLightTimeline(makeModel(towers));
    expect(layout.needleWidthPct).toBeLessThan(layout.needles[1].xPct - layout.needles[0].xPct);
    expect(layout.needles.map((needle) => nearestFirstLightDay(layout.needles, needle.xPct)))
      .toEqual(towers.map((tower) => tower.date));
  });
});
