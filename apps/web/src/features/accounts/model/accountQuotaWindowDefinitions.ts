import type { AccountQuotaSnapshotWindow } from '@/services/api/usageService';
import type { QuotaModelScope, QuotaObservationSource, QuotaWindowMode } from '@/types';
import type {
  AccountQuotaDisplayWindow,
  AccountQuotaWindowKind,
  AccountQuotaWindowSource,
} from './accountQuotaDisplayWindows';
import {
  MIN_QUOTA_PROJECTION_USED_PERCENT,
  isForecastDeltaPercentUsable,
} from './estimateWindowUsage';

export const QUOTA_BOUNDARY_JITTER_MS = 60_000;

export type AccountQuotaBoundaryAccuracy = 'exact' | 'derived' | 'estimated' | 'unknown';
export type AccountQuotaUsagePeriod = 'current' | 'previous' | 'previous_equal_range';
export type AccountQuotaUsageRangeVariant = 'default' | 'observed' | 'segment';
export type AccountQuotaForecastTransitionKind =
  | 'scheduled'
  | 'early_reset'
  | 'quota_refill'
  | 'counter_discontinuity'
  | 'counter_correction'
  | 'provisional';
export type AccountQuotaPreviousPeriodEndReason =
  | 'scheduled'
  | 'early_reset'
  | 'provider_reset';
export type AccountQuotaPreviousPeriodBoundaryAccuracy = 'exact' | 'derived';
export type AccountQuotaPreviousUsageSource =
  | 'accounting_previous'
  | 'accounting_previous_period'
  | 'history_only';

export interface AccountQuotaAccountingPreviousPeriodDefinition {
  startMs: number;
  endMs: number;
  scheduledStartMs?: number | null;
  scheduledEndMs?: number | null;
  endReason: AccountQuotaPreviousPeriodEndReason;
  boundaryAccuracy: AccountQuotaPreviousPeriodBoundaryAccuracy;
  refillCount: number;
}

export interface ResolvedAccountingPreviousUsageRange {
  fromMs: number;
  toMs: number;
  historyOnly: boolean;
  source: AccountQuotaPreviousUsageSource;
}

export interface AccountQuotaAccountingCycleDefinition {
  startMs: number;
  endMs: number;
  refillCount: number;
  complete: boolean;
  lastRefillAtMs?: number | null;
  previousStartMs?: number | null;
  previousEndMs?: number | null;
  previousPeriod?: AccountQuotaAccountingPreviousPeriodDefinition | null;
}

export interface AccountQuotaForecastSegmentDefinition {
  startMs: number;
  baselineObservedAtMs: number;
  baselineUsedPercent: number;
  observedAtMs: number;
  usedPercent: number;
  transitionKind: AccountQuotaForecastTransitionKind;
  eligible: boolean;
  reason?: string;
}
export interface AccountQuotaCycleDefinition {
  id: number;
  activationId: number;
  state: string;
  scheduledStartMs: number | null;
  scheduledEndMs: number | null;
  actualStartMs: number;
  actualEndMs: number | null;
  durationSeconds: number | null;
  boundaryAccuracy: AccountQuotaBoundaryAccuracy;
  endReason: string;
  parentCycleId: number | null;
  forecastEligible: boolean;
  historyOnly?: boolean;
}

export interface AccountQuotaWindowDefinition {
  key: string;
  providerWindowId: string;
  provider: AccountQuotaWindowSource;
  label: string;
  kind: AccountQuotaWindowKind;
  windowMode: QuotaWindowMode;
  modelScope: QuotaModelScope;
  providerWindowAliases?: string[];
  observationSource: QuotaObservationSource;
  fieldSources?: AccountQuotaSnapshotWindow['field_sources'];
  observedAtMs: number | null;
  quotaProgressObservedAtMs: number | null;
  boundaryAccuracy: AccountQuotaBoundaryAccuracy;
  cycleStartMs: number | null;
  cycleEndMs: number | null;
  durationSeconds: number | null;
  remainingPercent: number | null;
  usedPercent: number | null;
  stale: boolean;
  logicalWindowId?: number;
  activationGeneration?: number;
  availability?: string;
  relationshipKind?: string;
  containerProviderWindowId?: string;
  firstSeenAtMs?: number;
  lastSeenAtMs?: number;
  missingSinceMs?: number | null;
  deactivatedAtMs?: number | null;
  currentCycle?: AccountQuotaCycleDefinition | null;
  previousCycle?: AccountQuotaCycleDefinition | null;
  accountingCycle?: AccountQuotaAccountingCycleDefinition | null;
  forecastSegment?: AccountQuotaForecastSegmentDefinition | null;
  snapshotUnavailable?: boolean;
  display: AccountQuotaDisplayWindow;
}

export interface AccountQuotaUsageRange {
  period: AccountQuotaUsagePeriod;
  fromMs: number;
  toMs: number;
  variant?: AccountQuotaUsageRangeVariant;
}

export const FORECAST_TRANSITION_KINDS: Record<AccountQuotaForecastTransitionKind, true> = {
  scheduled: true,
  early_reset: true,
  quota_refill: true,
  counter_discontinuity: true,
  counter_correction: true,
  provisional: true,
};

export const isForecastTransitionKind = (
  value: unknown
): value is AccountQuotaForecastTransitionKind =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(FORECAST_TRANSITION_KINDS, value);

const PREVIOUS_PERIOD_END_REASONS: Record<AccountQuotaPreviousPeriodEndReason, true> = {
  scheduled: true,
  early_reset: true,
  provider_reset: true,
};

export const isPreviousPeriodEndReason = (
  value: unknown
): value is AccountQuotaPreviousPeriodEndReason =>
  typeof value === 'string' &&
  Object.prototype.hasOwnProperty.call(PREVIOUS_PERIOD_END_REASONS, value);

const isPositiveFiniteMs = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value > 0;

const isValidPercent = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 100;

export const isValidAccountingCycle = (
  cycle: AccountQuotaAccountingCycleDefinition | null | undefined
): cycle is AccountQuotaAccountingCycleDefinition => {
  if (!cycle) return false;
  if (
    !isPositiveFiniteMs(cycle.startMs) ||
    !isPositiveFiniteMs(cycle.endMs) ||
    cycle.startMs >= cycle.endMs ||
    typeof cycle.refillCount !== 'number' ||
    !Number.isInteger(cycle.refillCount) ||
    cycle.refillCount < 0 ||
    typeof cycle.complete !== 'boolean'
  ) {
    return false;
  }
  if (cycle.lastRefillAtMs !== undefined && cycle.lastRefillAtMs !== null) {
    if (
      !isPositiveFiniteMs(cycle.lastRefillAtMs) ||
      cycle.refillCount === 0 ||
      cycle.lastRefillAtMs < cycle.startMs ||
      cycle.lastRefillAtMs > cycle.endMs
    ) {
      return false;
    }
  }
  return true;
};

export const hasValidAccountingPreviousRange = (
  cycle: AccountQuotaAccountingCycleDefinition | null | undefined
): cycle is AccountQuotaAccountingCycleDefinition & {
  previousStartMs: number;
  previousEndMs: number;
} =>
  isValidAccountingCycle(cycle) &&
  isPositiveFiniteMs(cycle.previousStartMs) &&
  isPositiveFiniteMs(cycle.previousEndMs) &&
  cycle.previousStartMs < cycle.previousEndMs &&
  cycle.previousEndMs <= cycle.startMs + QUOTA_BOUNDARY_JITTER_MS;

export const isValidAccountingPreviousPeriod = (
  period: AccountQuotaAccountingPreviousPeriodDefinition | null | undefined,
  accountingStartMs?: number | null
): period is AccountQuotaAccountingPreviousPeriodDefinition => {
  if (!period || typeof period !== 'object') return false;
  if (
    !isPositiveFiniteMs(period.startMs) ||
    !isPositiveFiniteMs(period.endMs) ||
    period.startMs >= period.endMs ||
    !isPreviousPeriodEndReason(period.endReason) ||
    !isReliableBoundary(period.boundaryAccuracy) ||
    typeof period.refillCount !== 'number' ||
    !Number.isInteger(period.refillCount) ||
    period.refillCount < 0
  ) {
    return false;
  }
  if (accountingStartMs !== undefined && accountingStartMs !== null) {
    if (!isPositiveFiniteMs(accountingStartMs) || period.endMs > accountingStartMs) {
      return false;
    }
  }
  const hasScheduledStart =
    period.scheduledStartMs !== undefined && period.scheduledStartMs !== null;
  const hasScheduledEnd =
    period.scheduledEndMs !== undefined && period.scheduledEndMs !== null;
  if (hasScheduledStart && !isPositiveFiniteMs(period.scheduledStartMs)) {
    return false;
  }
  if (hasScheduledEnd && !isPositiveFiniteMs(period.scheduledEndMs)) {
    return false;
  }
  if (
    hasScheduledStart &&
    hasScheduledEnd &&
    period.scheduledStartMs! >= period.scheduledEndMs!
  ) {
    return false;
  }
  return true;
};

export const isAccountingCycleConsistentWithCurrentCycle = (
  accountingCycle: AccountQuotaAccountingCycleDefinition,
  currentCycle: AccountQuotaCycleDefinition | null,
  fallbackEndMs: number | null = null
): boolean => {
  if (!isValidAccountingCycle(accountingCycle)) return false;
  if (currentCycle !== null) {
    if (
      !isPositiveFiniteMs(currentCycle.scheduledEndMs) ||
      Math.abs(accountingCycle.endMs - currentCycle.scheduledEndMs) > QUOTA_BOUNDARY_JITTER_MS ||
      !isPositiveFiniteMs(currentCycle.actualStartMs) ||
      accountingCycle.startMs > currentCycle.actualStartMs + QUOTA_BOUNDARY_JITTER_MS
    ) {
      return false;
    }
    return true;
  }
  return (
    fallbackEndMs === null ||
    (isPositiveFiniteMs(fallbackEndMs) &&
      Math.abs(accountingCycle.endMs - fallbackEndMs) <= QUOTA_BOUNDARY_JITTER_MS)
  );
};

export const isValidForecastSegment = (
  segment: AccountQuotaForecastSegmentDefinition | null | undefined
): segment is AccountQuotaForecastSegmentDefinition =>
  Boolean(
    segment &&
      isPositiveFiniteMs(segment.startMs) &&
      isPositiveFiniteMs(segment.baselineObservedAtMs) &&
      isPositiveFiniteMs(segment.observedAtMs) &&
      isValidPercent(segment.baselineUsedPercent) &&
      isValidPercent(segment.usedPercent) &&
      isForecastTransitionKind(segment.transitionKind) &&
      typeof segment.eligible === 'boolean' &&
      segment.baselineObservedAtMs >= segment.startMs &&
      segment.observedAtMs >= segment.baselineObservedAtMs
  );

export const isForecastSegmentConsistentWithAccounting = (
  segment: AccountQuotaForecastSegmentDefinition,
  accountingStartMs: number,
  accountingEndMs: number,
  accountingCycle: AccountQuotaAccountingCycleDefinition | null = null
): boolean => {
  if (
    !isValidForecastSegment(segment) ||
    !isPositiveFiniteMs(accountingStartMs) ||
    !isPositiveFiniteMs(accountingEndMs) ||
    accountingStartMs >= accountingEndMs ||
    segment.startMs < accountingStartMs ||
    segment.observedAtMs >= accountingEndMs
  ) {
    return false;
  }
  if (accountingCycle) {
    if (accountingCycle.refillCount > 0 && segment.transitionKind === 'scheduled') {
      return false;
    }
    if (accountingCycle.refillCount === 0 && segment.transitionKind === 'quota_refill') {
      return false;
    }
    if (
      accountingCycle.refillCount > 0 &&
      isPositiveFiniteMs(accountingCycle.lastRefillAtMs) &&
      segment.transitionKind === 'quota_refill' &&
      segment.baselineObservedAtMs < accountingCycle.lastRefillAtMs
    ) {
      return false;
    }
  }
  return true;
};

export const isInclusiveStartForecastSegment = (
  segment: AccountQuotaForecastSegmentDefinition,
  accountingStartMs: number
): boolean =>
  segment.transitionKind !== 'quota_refill' &&
  segment.transitionKind !== 'counter_discontinuity' &&
  segment.transitionKind !== 'provisional' &&
  segment.baselineUsedPercent === 0 &&
  segment.startMs === accountingStartMs &&
  segment.baselineObservedAtMs === accountingStartMs;

const isReliableBoundary = (accuracy: AccountQuotaBoundaryAccuracy) =>
  accuracy === 'exact' || accuracy === 'derived';

export const hasReliablePreviousCycleRange = (
  cycle: AccountQuotaCycleDefinition | null | undefined
): cycle is AccountQuotaCycleDefinition & { actualEndMs: number } =>
  Boolean(
    cycle &&
      isReliableBoundary(cycle.boundaryAccuracy) &&
      isPositiveFiniteMs(cycle.actualStartMs) &&
      isPositiveFiniteMs(cycle.actualEndMs) &&
      cycle.actualStartMs < cycle.actualEndMs
  );

export const resolveAccountingPreviousUsageRange = (
  accountingCycle: AccountQuotaAccountingCycleDefinition | null | undefined,
  currentCycle: AccountQuotaCycleDefinition | null | undefined,
  previousCycle: AccountQuotaCycleDefinition | null | undefined
): ResolvedAccountingPreviousUsageRange | null => {
  const accountingCycleObj = isValidAccountingCycle(accountingCycle) ? accountingCycle : null;
  const accountingConsistentForPrevious =
    accountingCycleObj !== null &&
    (currentCycle == null ||
      currentCycle.scheduledEndMs === null ||
      Math.abs(accountingCycleObj.endMs - currentCycle.scheduledEndMs) <=
        QUOTA_BOUNDARY_JITTER_MS);
  if (!accountingConsistentForPrevious) {
    return null;
  }
  if (hasValidAccountingPreviousRange(accountingCycleObj)) {
    return {
      fromMs: accountingCycleObj.previousStartMs,
      toMs: accountingCycleObj.previousEndMs,
      historyOnly: false,
      source: 'accounting_previous',
    };
  }
  if (accountingCycleObj.previousPeriod !== undefined) {
    return isValidAccountingPreviousPeriod(
      accountingCycleObj.previousPeriod,
      accountingCycleObj.startMs
    )
      ? {
          fromMs: accountingCycleObj.previousPeriod.startMs,
          toMs: accountingCycleObj.previousPeriod.endMs,
          historyOnly: true,
          source: 'accounting_previous_period',
        }
      : null;
  }
  if (previousCycle?.historyOnly === true && hasReliablePreviousCycleRange(previousCycle)) {
    return {
      fromMs: previousCycle.actualStartMs,
      toMs: previousCycle.actualEndMs,
      historyOnly: true,
      source: 'history_only',
    };
  }
  return null;
};

const hasLifecycleEvidence = (definition: AccountQuotaWindowDefinition): boolean =>
  definition.availability !== undefined ||
  definition.currentCycle !== undefined ||
  definition.previousCycle !== undefined ||
  definition.accountingCycle !== undefined ||
  definition.forecastSegment !== undefined;
const isValidUsageRange = (range: AccountQuotaUsageRange): boolean =>
  Number.isFinite(range.fromMs) &&
  Number.isFinite(range.toMs) &&
  range.fromMs > 0 &&
  range.fromMs < range.toMs;

const resolveBoundaryAccuracy = (
  window: AccountQuotaDisplayWindow
): AccountQuotaBoundaryAccuracy => {
  if (window.resetAccuracy === 'exact') return 'exact';
  if (
    window.resetAccuracy === 'estimated' &&
    window.limitWindowSeconds !== null &&
    window.cycleStartMs !== null &&
    window.cycleEndMs !== null &&
    window.observedAtMs !== null
  ) {
    return 'derived';
  }
  return window.resetAccuracy;
};

const definitionSortRank = (definition: AccountQuotaWindowDefinition): number => {
  if (definition.windowMode === 'non_window' || definition.windowMode === 'unknown') {
    return Number.MAX_SAFE_INTEGER;
  }
  return definition.durationSeconds ?? Number.MAX_SAFE_INTEGER - 1;
};

export const buildAccountQuotaWindowDefinitions = (
  windows: AccountQuotaDisplayWindow[],
  nowMs = Date.now()
): AccountQuotaWindowDefinition[] =>
  windows
    .map((window): AccountQuotaWindowDefinition => {
      const boundaryAccuracy = resolveBoundaryAccuracy(window);
      const stale =
        (window.windowMode === 'fixed' || window.windowMode === 'calendar') &&
        typeof window.cycleEndMs === 'number' &&
        window.cycleEndMs <= nowMs;
      return {
        key: window.key,
        providerWindowId: window.key,
        provider: window.source ?? 'summary',
        label: window.label,
        kind: window.kind ?? 'unknown',
        windowMode: window.windowMode ?? 'unknown',
        modelScope: window.modelScope ?? { kind: 'all', complete: false },
        providerWindowAliases: window.providerWindowAliases,
        observationSource: window.observationSource ?? 'api_query',
        observedAtMs: window.observedAtMs ?? null,
        quotaProgressObservedAtMs: window.quotaProgressObservedAtMs ?? null,
        boundaryAccuracy,
        cycleStartMs: window.cycleStartMs ?? null,
        cycleEndMs: window.cycleEndMs ?? null,
        durationSeconds: window.limitWindowSeconds,
        remainingPercent: window.remainingPercent,
        usedPercent: window.usedPercent,
        stale,
        display: window,
      };
    })
    .sort((left, right) => {
      const rank = definitionSortRank(left) - definitionSortRank(right);
      if (rank !== 0) return rank;
      return left.providerWindowId.localeCompare(right.providerWindowId);
    });

const appendForecastAlignedRanges = (
  ranges: AccountQuotaUsageRange[],
  definition: AccountQuotaWindowDefinition,
  currentStartMs: number,
  currentEndMs: number,
  currentRangeToMs: number,
  accountingCycleObj: AccountQuotaAccountingCycleDefinition | null,
  hasAccountingCycleField: boolean,
  currentForecastEligible: boolean
): void => {
  if (hasAccountingCycleField && (!accountingCycleObj || !accountingCycleObj.complete)) {
    return;
  }
  if (!currentForecastEligible) {
    return;
  }

  if (definition.forecastSegment !== undefined) {
    const segment = definition.forecastSegment;
    if (
      !isValidForecastSegment(segment) ||
      !segment.eligible ||
      segment.transitionKind === 'provisional' ||
      !isForecastDeltaPercentUsable(segment.baselineUsedPercent, segment.usedPercent) ||
      !isForecastSegmentConsistentWithAccounting(
        segment,
        currentStartMs,
        currentEndMs,
        accountingCycleObj
      )
    ) {
      return;
    }
    const obsToMs = segment.observedAtMs + 1;
    if (!Number.isSafeInteger(obsToMs) || currentStartMs >= obsToMs) {
      return;
    }
    if (obsToMs !== currentRangeToMs) {
      ranges.push({
        period: 'current',
        fromMs: currentStartMs,
        toMs: obsToMs,
        variant: 'observed',
      });
    }
    if (!isInclusiveStartForecastSegment(segment, currentStartMs)) {
      const segFromMs = segment.baselineObservedAtMs + 1;
      if (
        Number.isSafeInteger(segFromMs) &&
        segFromMs < obsToMs &&
        !(segFromMs === currentStartMs && obsToMs === currentRangeToMs)
      ) {
        ranges.push({
          period: 'current',
          fromMs: segFromMs,
          toMs: obsToMs,
          variant: 'segment',
        });
      }
    }
    return;
  }

  const obsAtMs = definition.quotaProgressObservedAtMs;
  const usedPercent = definition.usedPercent;
  if (
    !isPositiveFiniteMs(obsAtMs) ||
    typeof usedPercent !== 'number' ||
    !Number.isFinite(usedPercent) ||
    usedPercent < MIN_QUOTA_PROJECTION_USED_PERCENT ||
    usedPercent > 100 ||
    obsAtMs < currentStartMs ||
    obsAtMs >= currentEndMs
  ) {
    return;
  }
  const obsToMs = obsAtMs + 1;
  // On the ordinary path without forecastSegment, emit an observed cutoff only
  // when the snapshot lags currentRangeToMs (preserves rc.4 when aligned).
  if (Number.isSafeInteger(obsToMs) && currentStartMs < obsToMs && obsToMs < currentRangeToMs) {
    ranges.push({
      period: 'current',
      fromMs: currentStartMs,
      toMs: obsToMs,
      variant: 'observed',
    });
  }
};

export const buildAccountQuotaUsageRanges = (
  definition: AccountQuotaWindowDefinition,
  nowMs = Date.now()
): AccountQuotaUsageRange[] => {
  const durationSeconds = definition.durationSeconds ?? 0;
  const durationMs = durationSeconds * 1000;
  if (
    !Number.isFinite(durationSeconds) ||
    !Number.isFinite(durationMs) ||
    !Number.isFinite(durationMs * 2) ||
    durationMs <= 0
  ) {
    return [];
  }

  if (definition.windowMode === 'rolling') {
    const ranges: AccountQuotaUsageRange[] = [
      { period: 'current', fromMs: nowMs - durationMs, toMs: nowMs },
      {
        period: 'previous_equal_range',
        fromMs: nowMs - 2 * durationMs,
        toMs: nowMs - durationMs,
      },
    ];
    return ranges.filter((range) => range.fromMs > 0 && range.fromMs < range.toMs);
  }

  if (definition.windowMode !== 'fixed' && definition.windowMode !== 'calendar') {
    return [];
  }

  const hasAccountingCycleField = definition.accountingCycle !== undefined;
  const accountingCycleObj = isValidAccountingCycle(definition.accountingCycle)
    ? definition.accountingCycle
    : null;

  if (hasLifecycleEvidence(definition)) {
    const ranges: AccountQuotaUsageRange[] = [];
    const currentCycle = definition.currentCycle ?? null;
    const fallbackEndMs =
      currentCycle?.scheduledEndMs ??
      (isReliableBoundary(definition.boundaryAccuracy) ? definition.cycleEndMs : null);
    const accountingConsistentForCurrent =
      !hasAccountingCycleField ||
      (accountingCycleObj !== null &&
        currentCycle !== null &&
        isAccountingCycleConsistentWithCurrentCycle(
          accountingCycleObj,
          currentCycle,
          fallbackEndMs
        ));
    const effectiveStartMs =
      accountingCycleObj && accountingConsistentForCurrent
        ? accountingCycleObj.startMs
        : currentCycle?.actualStartMs ?? null;
    const effectiveEndMs =
      accountingCycleObj && accountingConsistentForCurrent
        ? accountingCycleObj.endMs
        : fallbackEndMs;
    if (
      currentCycle &&
      !definition.stale &&
      (definition.availability === undefined || definition.availability === 'active') &&
      currentCycle.state === 'active' &&
      currentCycle.actualEndMs === null &&
      isReliableBoundary(currentCycle.boundaryAccuracy) &&
      accountingConsistentForCurrent &&
      typeof effectiveStartMs === 'number' &&
      Number.isFinite(effectiveStartMs) &&
      typeof effectiveEndMs === 'number' &&
      Number.isFinite(effectiveEndMs)
    ) {
      const currentEnd = Math.min(nowMs, effectiveEndMs);
      const currentRange: AccountQuotaUsageRange = {
        period: 'current',
        fromMs: effectiveStartMs,
        toMs: currentEnd,
      };
      if (isValidUsageRange(currentRange)) {
        ranges.push(currentRange);
        appendForecastAlignedRanges(
          ranges,
          definition,
          effectiveStartMs,
          effectiveEndMs,
          currentEnd,
          accountingCycleObj,
          hasAccountingCycleField,
          currentCycle.forecastEligible === true ||
            (accountingCycleObj?.complete === true &&
              definition.forecastSegment?.eligible === true &&
              (definition.forecastSegment.transitionKind === 'counter_discontinuity' ||
                definition.forecastSegment.transitionKind === 'quota_refill'))
        );
      }
    }

    if (hasAccountingCycleField) {
      const previousRange = resolveAccountingPreviousUsageRange(
        definition.accountingCycle,
        currentCycle,
        definition.previousCycle
      );
      if (previousRange) {
        ranges.push({
          period: 'previous',
          fromMs: previousRange.fromMs,
          toMs: previousRange.toMs,
        });
      }
    } else {
      const previousCycle = definition.previousCycle;
      if (hasReliablePreviousCycleRange(previousCycle)) {
        ranges.push({
          period: 'previous',
          fromMs: previousCycle.actualStartMs,
          toMs: previousCycle.actualEndMs,
        });
      }
    }

    return ranges.filter(isValidUsageRange);
  }

  if (
    !isReliableBoundary(definition.boundaryAccuracy) ||
    definition.stale ||
    definition.cycleStartMs === null ||
    definition.cycleEndMs === null
  ) {
    return [];
  }

  const currentEnd = Math.min(nowMs, definition.cycleEndMs);
  const ranges: AccountQuotaUsageRange[] = [];
  if (definition.cycleStartMs < currentEnd) {
    ranges.push({
      period: 'current',
      fromMs: definition.cycleStartMs,
      toMs: currentEnd,
    });
    appendForecastAlignedRanges(
      ranges,
      definition,
      definition.cycleStartMs,
      definition.cycleEndMs,
      currentEnd,
      null,
      false,
      true
    );
  }
  ranges.push({
    period: 'previous',
    fromMs: definition.cycleStartMs - durationMs,
    toMs: definition.cycleStartMs,
  });
  return ranges.filter(isValidUsageRange);
};
