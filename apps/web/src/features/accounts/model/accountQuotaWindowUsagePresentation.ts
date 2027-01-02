import type {
  MonitoringAccountWindowUsageItem,
} from '@/services/api/usageService';
import type {
  AccountQuotaDisplayWindow,
} from './accountQuotaDisplayWindows';
import { accountWindowUsageRequestKey } from './accountWindowUsageRows';
import {
  FORECAST_COST_EPSILON,
  computeRemainingForecastMetrics,
  estimateWindowUsage,
  isForecastDeltaPercentUsable,
  type WindowUsageForecast,
  type WindowUsageForecastMetrics,
} from './estimateWindowUsage';
import type { AccountRow } from './accountRows';
import {
  QUOTA_BOUNDARY_JITTER_MS,
  hasValidAccountingPreviousRange,
  hasReliablePreviousCycleRange,
  resolveAccountingPreviousUsageRange,
  isAccountingCycleConsistentWithCurrentCycle,
  isForecastSegmentConsistentWithAccounting,
  isInclusiveStartForecastSegment,
  isValidAccountingCycle,
  isValidForecastSegment,
  type AccountQuotaAccountingCycleDefinition,
  type AccountQuotaCycleDefinition,
  type AccountQuotaForecastSegmentDefinition,
} from './accountQuotaWindowDefinitions';

export { FORECAST_COST_EPSILON };

export type AccountQuotaForecastState =
  | 'ready'
  | 'recalibrating'
  | 'insufficient_evidence'
  | 'unavailable';

export interface AccountDetailWindowUsageSummary {
  fromMs: number;
  toMs: number;
  matched: boolean;
  totalRequests: number;
  successCalls: number;
  failureCalls: number;
  totalTokens: number;
  totalCost: number;
  pricingUnavailable?: boolean;
  pricingPartial?: boolean;
  successRate: number | null;
  lastSeenMs: number | null;
  syncStatus: string;
  scopeMatchStatus: string;
  unmatchedRequests: number;
  coverageIncomplete?: boolean;
}

export interface AccountQuotaWindowUsagePresentationInput
  extends Omit<Partial<AccountQuotaDisplayWindow>, 'windowMode'> {
  key: string;
  providerWindowId?: string;
  availability?: string;
  windowMode?: AccountQuotaDisplayWindow['windowMode'];
  currentCycle?: AccountQuotaCycleDefinition | null;
  previousCycle?: AccountQuotaCycleDefinition | null;
  accountingCycle?: AccountQuotaAccountingCycleDefinition | null;
  forecastSegment?: AccountQuotaForecastSegmentDefinition | null;
  stale?: boolean;
  snapshotUnavailable?: boolean;
}

export interface AccountQuotaWindowUsagePresentation {
  providerWindowId: string;
  currentUsage: AccountDetailWindowUsageSummary | null;
  previousUsage: AccountDetailWindowUsageSummary | null;
  previousPeriod: 'previous' | 'previous_equal_range' | null;
  forecast: WindowUsageForecast | null;
  forecastRemaining: WindowUsageForecastMetrics | null;
  forecastObservedAtMs: number | null;
  hasTrustedCurrentActual: boolean;
  currentCost: number | null;
  currentTokens: number | null;
  forecastCost: number | null;
  forecastTokens: number | null;
  forecastState: AccountQuotaForecastState;
}

export const toWindowUsageSummary = (
  item: MonitoringAccountWindowUsageItem | undefined
): AccountDetailWindowUsageSummary | null => {
  if (!item) return null;
  return {
    fromMs: item.from_ms,
    toMs: item.to_ms,
    matched: item.matched,
    totalRequests: item.total_requests,
    successCalls: item.success_calls,
    failureCalls: item.failure_calls,
    totalTokens: item.total_tokens,
    totalCost: item.total_cost,
    ...(item.pricing_unavailable === true ? { pricingUnavailable: true } : {}),
    ...(item.pricing_partial === true ? { pricingPartial: true } : {}),
    successRate: item.success_rate === null ? null : item.success_rate * 100,
    lastSeenMs: item.last_seen_ms,
    syncStatus: item.sync_status,
    scopeMatchStatus: item.scope_match_status ?? 'complete',
    unmatchedRequests: item.unmatched_requests ?? 0,
    ...(item.coverage_incomplete === true ? { coverageIncomplete: true } : {}),
  };
};

const isTrustedCostSummary = (
  item: AccountDetailWindowUsageSummary | null | undefined
): boolean =>
  item !== null &&
  item !== undefined &&
  item.pricingUnavailable !== true &&
  item.pricingPartial !== true;

const isReliableLifecycleAccuracy = (accuracy: string | undefined): boolean =>
  accuracy === 'exact' || accuracy === 'derived';

const isEarlyResetTransition = (endReason: string | undefined): boolean =>
  endReason === 'early_reset' || endReason === 'provider_reset';

export const requiresConfirmedQuotaLifecycle = (provider: string | undefined): boolean =>
  provider === 'claude' || provider === 'antigravity';

const isUsableActual = (
  actual: { requests: number; tokens: number; cost: number } | null
): actual is { requests: number; tokens: number; cost: number } =>
  actual !== null &&
  Number.isFinite(actual.requests) &&
  actual.requests >= 0 &&
  Number.isFinite(actual.tokens) &&
  actual.tokens >= 0 &&
  Number.isFinite(actual.cost) &&
  actual.cost >= 0;

/**
 * Resolves the current quota window's actual usage and forecast projection.
 *
 * `forecastEligible` describes whether the quota lifecycle boundary is
 * trustworthy; `forecastInputAligned` describes whether the usage range,
 * model scope, progress observation and cycle generation all belong to the
 * same cycle. Only both together allow a percentage or segment-delta projection.
 */
export const resolveAccountQuotaWindowUsageAndForecast = (
  row: AccountRow,
  window: AccountQuotaWindowUsagePresentationInput,
  windowUsageByKey: Map<string, MonitoringAccountWindowUsageItem>
): AccountQuotaWindowUsagePresentation => {
  const providerWindowId = window.providerWindowId ?? window.key;
  const modelScope = window.modelScope
    ? {
        kind: window.modelScope.kind,
        key: window.modelScope.key,
        models: window.modelScope.models,
        complete: window.modelScope.complete,
      }
    : undefined;
  const scopeAllowsUsage = modelScope?.complete !== false;
  const currentUsage = toWindowUsageSummary(
    windowUsageByKey.get(
      accountWindowUsageRequestKey(row.selectionKey, providerWindowId, 'current', modelScope)
    )
  );
  const observedUsage = toWindowUsageSummary(
    windowUsageByKey.get(
      accountWindowUsageRequestKey(
        row.selectionKey,
        providerWindowId,
        'current',
        modelScope,
        'observed'
      )
    )
  );
  const segmentUsage = toWindowUsageSummary(
    windowUsageByKey.get(
      accountWindowUsageRequestKey(
        row.selectionKey,
        providerWindowId,
        'current',
        modelScope,
        'segment'
      )
    )
  );
  const previousPeriod =
    window.windowMode === 'rolling'
      ? ('previous_equal_range' as const)
      : window.windowMode === 'fixed' || window.windowMode === 'calendar'
        ? ('previous' as const)
        : null;
  const rawPreviousUsage = previousPeriod
    ? toWindowUsageSummary(
        windowUsageByKey.get(
          accountWindowUsageRequestKey(
            row.selectionKey,
            providerWindowId,
            previousPeriod,
            modelScope
          )
        )
      )
    : null;
  const hasAccountingCycleField = window.accountingCycle !== undefined;
  const hasForecastSegmentField = window.forecastSegment !== undefined;
  const hasLifecycleEvidence =
    window.availability !== undefined ||
    window.currentCycle !== undefined ||
    window.previousCycle !== undefined ||
    hasAccountingCycleField ||
    hasForecastSegmentField;
  const lifecycleActive = window.availability === undefined || window.availability === 'active';
  const currentCycle = window.currentCycle ?? null;
  const previousCycle = window.previousCycle ?? null;
  const lifecyclePreviousCycle = previousCycle?.historyOnly === true ? null : previousCycle;
  const accountingPreviousRange = hasAccountingCycleField
    ? resolveAccountingPreviousUsageRange(window.accountingCycle, currentCycle, previousCycle)
    : null;
  const previousUsage =
    previousPeriod === 'previous' && hasAccountingCycleField
      ? accountingPreviousRange !== null &&
        rawPreviousUsage !== null &&
        rawPreviousUsage.fromMs === accountingPreviousRange.fromMs &&
        rawPreviousUsage.toMs === accountingPreviousRange.toMs
        ? rawPreviousUsage
        : null
      : previousPeriod === 'previous' && window.previousCycle === null
        ? null
        : previousPeriod === 'previous' && previousCycle?.historyOnly === true
          ? hasReliablePreviousCycleRange(previousCycle) &&
            rawPreviousUsage !== null &&
            rawPreviousUsage.fromMs === previousCycle.actualStartMs &&
            rawPreviousUsage.toMs === previousCycle.actualEndMs
            ? rawPreviousUsage
            : null
          : rawPreviousUsage;
  const accountingCycleObj = isValidAccountingCycle(window.accountingCycle)
    ? window.accountingCycle
    : null;
  const accountingCycleMalformed = hasAccountingCycleField && accountingCycleObj === null;
  const forecastSegmentObj = isValidForecastSegment(window.forecastSegment)
    ? window.forecastSegment
    : null;
  const forecastSegmentMalformed = hasForecastSegmentField && forecastSegmentObj === null;
  const snapshotUnavailable = window.snapshotUnavailable === true;
  // Claude and Antigravity windows can reset quota counters mid-cycle while the
  // natural reset timestamp stays unchanged, so percentage projection requires
  // a confirmed current lifecycle generation from Manager Server.
  const requiresLifecycleEvidence = requiresConfirmedQuotaLifecycle(row.provider);
  const hasConfirmedCurrentCycle =
    currentCycle !== null &&
    currentCycle.state === 'active' &&
    currentCycle.actualEndMs === null &&
    isReliableLifecycleAccuracy(currentCycle.boundaryAccuracy) &&
    Number.isFinite(currentCycle.actualStartMs);
  const fallbackEndMs =
    currentCycle?.scheduledEndMs ??
    (typeof window.cycleEndMs === 'number' && Number.isFinite(window.cycleEndMs)
      ? window.cycleEndMs
      : null);
  const accountingCycleConflict =
    accountingCycleMalformed ||
    (accountingCycleObj !== null &&
      !isAccountingCycleConsistentWithCurrentCycle(
        accountingCycleObj,
        currentCycle,
        fallbackEndMs
      ));
  const accountingCycleIncomplete =
    accountingCycleObj !== null && accountingCycleObj.complete !== true;
  const accountingStartMs =
    accountingCycleObj !== null && !accountingCycleConflict
      ? accountingCycleObj.startMs
      : currentCycle && Number.isFinite(currentCycle.actualStartMs)
        ? currentCycle.actualStartMs
        : typeof window.cycleStartMs === 'number' && Number.isFinite(window.cycleStartMs)
          ? window.cycleStartMs
          : null;
  const accountingEndMs =
    accountingCycleObj !== null && !accountingCycleConflict
      ? accountingCycleObj.endMs
      : fallbackEndMs;
  const currentForecastEligible = currentCycle
    ? (currentCycle.forecastEligible === true ||
        (requiresLifecycleEvidence && accountingCycleObj?.complete === true &&
          forecastSegmentObj?.eligible === true &&
          (forecastSegmentObj.transitionKind === 'counter_discontinuity' ||
            forecastSegmentObj.transitionKind === 'quota_refill'))) &&
      hasConfirmedCurrentCycle &&
      typeof currentCycle.scheduledEndMs === 'number' &&
      Number.isFinite(currentCycle.scheduledEndMs)
    : !hasLifecycleEvidence && !requiresLifecycleEvidence;
  const hasCompleteScheduledPreviousCycle = (cycle: AccountQuotaCycleDefinition): boolean => {
    if (
      cycle.historyOnly === true ||
      cycle.forecastEligible !== true ||
      cycle.endReason !== 'scheduled' ||
      !isReliableLifecycleAccuracy(cycle.boundaryAccuracy)
    ) {
      return false;
    }
    if (
      cycle.scheduledEndMs !== null &&
      cycle.actualEndMs !== null &&
      cycle.actualEndMs < cycle.scheduledEndMs - QUOTA_BOUNDARY_JITTER_MS
    ) {
      return false;
    }
    // On Claude and Antigravity, an early_reset creates a truncated successor
    // cycle whose natural expiry is later recorded as endReason='scheduled'.
    // Tolerate <= 60s near-scheduled-rollover boundary jitter while rejecting
    // genuinely truncated post-reset cycles; Codex response_header windows can
    // start after scheduledStartMs during normal idle rollovers.
    if (requiresLifecycleEvidence) {
      if (
        cycle.scheduledStartMs === null ||
        cycle.scheduledEndMs === null ||
        cycle.actualEndMs === null ||
        cycle.scheduledEndMs <= cycle.scheduledStartMs ||
        Math.abs(cycle.actualStartMs - cycle.scheduledStartMs) > QUOTA_BOUNDARY_JITTER_MS ||
        cycle.actualEndMs < cycle.scheduledEndMs - QUOTA_BOUNDARY_JITTER_MS
      ) {
        return false;
      }
      if (
        typeof cycle.durationSeconds === 'number' &&
        Number.isFinite(cycle.durationSeconds) &&
        cycle.durationSeconds > 0 &&
        cycle.scheduledEndMs - cycle.scheduledStartMs < cycle.durationSeconds * 1000 * 0.9
      ) {
        return false;
      }
    }
    return true;
  };
  const hasFiniteWindowMode =
    window.windowMode === 'fixed' || window.windowMode === 'calendar';
  const quotaProgressObservedAtMs =
    typeof window.quotaProgressObservedAtMs === 'number' &&
    Number.isFinite(window.quotaProgressObservedAtMs) &&
    window.quotaProgressObservedAtMs > 0
      ? window.quotaProgressObservedAtMs
      : null;
  const usedPercent =
    typeof window.usedPercent === 'number' && Number.isFinite(window.usedPercent)
      ? window.usedPercent
      : null;
  const segmentMatchesWindowProgress =
    forecastSegmentObj !== null &&
    usedPercent !== null &&
    Math.abs(usedPercent - forecastSegmentObj.usedPercent) <= 1e-6 &&
    (quotaProgressObservedAtMs === null ||
      quotaProgressObservedAtMs === forecastSegmentObj.observedAtMs);
  const segmentConsistentWithCycle =
    forecastSegmentObj !== null &&
    accountingStartMs !== null &&
    accountingEndMs !== null &&
    isForecastSegmentConsistentWithAccounting(
      forecastSegmentObj,
      accountingStartMs,
      accountingEndMs,
      accountingCycleObj !== null && !accountingCycleConflict ? accountingCycleObj : null
    );
  const forecastSegmentConflict =
    forecastSegmentMalformed ||
    (forecastSegmentObj !== null &&
      (!segmentConsistentWithCycle || !segmentMatchesWindowProgress));
  const hasDataConflict = accountingCycleConflict || forecastSegmentConflict;
  const hasCoverageIncomplete =
    currentUsage?.coverageIncomplete === true ||
    observedUsage?.coverageIncomplete === true ||
    segmentUsage?.coverageIncomplete === true;
  const actualStartMs =
    currentCycle && Number.isFinite(currentCycle.actualStartMs)
      ? currentCycle.actualStartMs
      : typeof window.cycleStartMs === 'number' && Number.isFinite(window.cycleStartMs)
        ? window.cycleStartMs
        : null;
  const progressAtBoundary =
    quotaProgressObservedAtMs !== null &&
    actualStartMs !== null &&
    quotaProgressObservedAtMs <= actualStartMs;
  // Codex fixed windows derived from trustworthy response headers can report
  // actualStartMs up to 60s around scheduledStartMs (e.g. PHX -1155ms); never
  // grant this on provisional sliding idle zeros.
  const startJitterWithinLimit =
    currentCycle !== null &&
    currentCycle.scheduledStartMs !== null &&
    Math.abs(currentCycle.actualStartMs - currentCycle.scheduledStartMs) <=
      QUOTA_BOUNDARY_JITTER_MS;
  const codexConfirmedNewFixedCycle =
    row.provider === 'codex' &&
    window.windowMode === 'fixed' &&
    hasConfirmedCurrentCycle &&
    currentCycle.forecastEligible === true &&
    startJitterWithinLimit &&
    (window.observationSource === 'response_header' ||
      window.observationSource === 'api_query' ||
      window.observationSource === 'inspection' ||
      currentCycle.boundaryAccuracy === 'exact');
  const resetStartNotProviderScheduled =
    currentCycle === null ||
    currentCycle.scheduledStartMs === null ||
    (codexConfirmedNewFixedCycle
      ? !startJitterWithinLimit
      : currentCycle.actualStartMs !== currentCycle.scheduledStartMs);
  // When an early/provider reset happens without an independently reported
  // provider reset-start timestamp (including Claude/Antigravity where
  // scheduledStartMs is derived from resetTime - duration), split usage from
  // the detection point is partial and cannot be projected by dividing by
  // cumulative percentage; stay in recalibrating until the next scheduled cycle
  // or a confirmed forecastSegment recovery baseline.
  const earlyResetRecalibrating =
    !hasForecastSegmentField &&
    hasLifecycleEvidence &&
    isEarlyResetTransition(lifecyclePreviousCycle?.endReason) &&
    (requiresLifecycleEvidence ||
      progressAtBoundary ||
      resetStartNotProviderScheduled ||
      currentCycle?.boundaryAccuracy === 'estimated' ||
      currentCycle?.boundaryAccuracy === 'unknown');
  const segmentRecalibrating =
    forecastSegmentObj !== null &&
    !hasDataConflict &&
    !hasCoverageIncomplete &&
    !accountingCycleIncomplete &&
    (forecastSegmentObj.transitionKind === 'quota_refill' ||
      forecastSegmentObj.transitionKind === 'early_reset' ||
      forecastSegmentObj.transitionKind === 'counter_discontinuity' ||
      forecastSegmentObj.transitionKind === 'counter_correction' ||
      (forecastSegmentObj.transitionKind === 'provisional' &&
        isEarlyResetTransition(lifecyclePreviousCycle?.endReason)));
  const lifecycleAllowsForecast = requiresLifecycleEvidence
    ? hasConfirmedCurrentCycle && currentForecastEligible && !snapshotUnavailable
    : !snapshotUnavailable &&
      (hasLifecycleEvidence
        ? currentForecastEligible
        : typeof window.cycleStartMs === 'number' &&
          typeof window.cycleEndMs === 'number');
  const forecastEligible =
    scopeAllowsUsage &&
    lifecycleActive &&
    !window.stale &&
    hasFiniteWindowMode &&
    lifecycleAllowsForecast &&
    !earlyResetRecalibrating &&
    !hasDataConflict &&
    !accountingCycleIncomplete &&
    !hasCoverageIncomplete;

  const isReliableUsageSummary = (
    item: AccountDetailWindowUsageSummary | null
  ): item is AccountDetailWindowUsageSummary =>
    item !== null &&
    item.matched === true &&
    item.scopeMatchStatus === 'complete' &&
    item.syncStatus === 'ready' &&
    item.coverageIncomplete !== true &&
    isUsableActual({
      requests: item.totalRequests,
      tokens: item.totalTokens,
      cost: item.totalCost,
    });

  const currentUsageWithinCycleRange =
    currentUsage !== null &&
    !accountingCycleConflict &&
    (accountingCycleObj !== null
      ? currentUsage.fromMs === accountingCycleObj.startMs &&
        (accountingEndMs === null || currentUsage.toMs <= accountingEndMs) &&
        (currentUsage.lastSeenMs === null || currentUsage.lastSeenMs >= accountingCycleObj.startMs)
      : currentCycle === null ||
        (currentUsage.fromMs >= currentCycle.actualStartMs &&
          (currentUsage.lastSeenMs === null ||
            currentUsage.lastSeenMs >= currentCycle.actualStartMs)));
  const hasReliableCurrentUsage =
    isReliableUsageSummary(currentUsage) &&
    currentUsageWithinCycleRange &&
    (!requiresLifecycleEvidence || hasConfirmedCurrentCycle);
  const trustedCurrentActual =
    hasReliableCurrentUsage && currentUsage
      ? {
          requests: currentUsage.totalRequests,
          tokens: currentUsage.totalTokens,
          cost: currentUsage.totalCost,
        }
      : null;
  const hasTrustedCurrentActual = trustedCurrentActual !== null;
  const hasTrustedCurrentCost = hasTrustedCurrentActual && isTrustedCostSummary(currentUsage);

  if (!lifecycleActive) {
    return {
      providerWindowId,
      currentUsage,
      previousUsage,
      previousPeriod,
      forecast: null,
      forecastRemaining: null,
      forecastObservedAtMs: null,
      hasTrustedCurrentActual,
      currentCost: hasTrustedCurrentCost && trustedCurrentActual ? trustedCurrentActual.cost : null,
      currentTokens: trustedCurrentActual?.tokens ?? null,
      forecastCost: null,
      forecastTokens: null,
      forecastState: 'unavailable',
    };
  }

  const nominalDurationSeconds = currentCycle?.durationSeconds ?? window.limitWindowSeconds ?? null;
  const previousForecastEligible = hasAccountingCycleField
    ? (() => {
        if (
          accountingCycleConflict ||
          accountingCycleIncomplete ||
          !accountingCycleObj ||
          accountingCycleObj.refillCount > 0 ||
          !hasValidAccountingPreviousRange(accountingCycleObj)
        ) {
          return false;
        }
        if (
          typeof nominalDurationSeconds === 'number' &&
          Number.isFinite(nominalDurationSeconds) &&
          nominalDurationSeconds > 0 &&
          accountingCycleObj.previousEndMs - accountingCycleObj.previousStartMs <
            nominalDurationSeconds * 1000 * 0.9
        ) {
          return false;
        }
        if (
          lifecyclePreviousCycle !== null &&
          lifecyclePreviousCycle.scheduledEndMs !== null &&
          Math.abs(lifecyclePreviousCycle.scheduledEndMs - accountingCycleObj.previousEndMs) <=
            QUOTA_BOUNDARY_JITTER_MS &&
          !hasCompleteScheduledPreviousCycle(lifecyclePreviousCycle)
        ) {
          return false;
        }
        return (
          previousUsage !== null &&
          previousUsage.fromMs === accountingCycleObj.previousStartMs &&
          previousUsage.toMs === accountingCycleObj.previousEndMs
        );
      })()
    : previousCycle
      ? hasCompleteScheduledPreviousCycle(previousCycle)
      : !hasLifecycleEvidence && !requiresLifecycleEvidence;
  const previousUsageFallbackEligible =
    previousForecastEligible && isReliableUsageSummary(previousUsage);

  const resolveObservedSuperset = (
    current: AccountDetailWindowUsageSummary,
    observed: AccountDetailWindowUsageSummary
  ): { now: { requests: number; tokens: number; cost: number }; costTrusted: boolean } | null => {
    const costTrusted = isTrustedCostSummary(current) && isTrustedCostSummary(observed);
    if (current.toMs >= observed.toMs) {
      if (
        current.totalRequests < observed.totalRequests ||
        current.totalTokens < observed.totalTokens ||
        (costTrusted && current.totalCost + FORECAST_COST_EPSILON < observed.totalCost)
      ) {
        return null;
      }
      return {
        now: {
          requests: current.totalRequests,
          tokens: current.totalTokens,
          cost: current.totalCost,
        },
        costTrusted,
      };
    }
    if (
      observed.totalRequests < current.totalRequests ||
      observed.totalTokens < current.totalTokens ||
      (costTrusted && observed.totalCost + FORECAST_COST_EPSILON < current.totalCost)
    ) {
      return null;
    }
    return {
      now: {
        requests: observed.totalRequests,
        tokens: observed.totalTokens,
        cost: observed.totalCost,
      },
      costTrusted,
    };
  };

  const isTotalConsistentWithActual = (
    candidate: WindowUsageForecast,
    actual: { requests: number; tokens: number; cost: number },
    compareCost: boolean
  ): boolean =>
    candidate.requests >= actual.requests &&
    candidate.tokens >= actual.tokens &&
    (!compareCost || candidate.cost + FORECAST_COST_EPSILON >= actual.cost);

  const codexIdleZeroPreviousFallbackEligible =
    row.provider === 'codex' &&
    scopeAllowsUsage &&
    lifecycleActive &&
    !window.stale &&
    window.windowMode === 'fixed' &&
    !snapshotUnavailable &&
    !hasCoverageIncomplete &&
    !accountingCycleConflict &&
    !accountingCycleIncomplete &&
    accountingCycleObj === null &&
    !hasConfirmedCurrentCycle &&
    usedPercent === 0 &&
    forecastSegmentObj !== null &&
    !forecastSegmentMalformed &&
    forecastSegmentObj.transitionKind === 'provisional' &&
    forecastSegmentObj.eligible === false &&
    forecastSegmentObj.usedPercent === 0 &&
    forecastSegmentObj.baselineUsedPercent === 0 &&
    segmentMatchesWindowProgress &&
    !(
      currentUsage?.matched === true &&
      currentUsage.scopeMatchStatus === 'complete' &&
      ((currentUsage.lastSeenMs !== null &&
        currentUsage.lastSeenMs > forecastSegmentObj.observedAtMs) ||
        currentUsage.totalRequests > 0)
    ) &&
    previousCycle !== null &&
    hasReliablePreviousCycleRange(previousCycle) &&
    hasCompleteScheduledPreviousCycle(previousCycle) &&
    (previousCycle.scheduledStartMs === null ||
      Math.abs(previousCycle.actualStartMs - previousCycle.scheduledStartMs) <=
        QUOTA_BOUNDARY_JITTER_MS) &&
    (typeof nominalDurationSeconds !== 'number' ||
      !Number.isFinite(nominalDurationSeconds) ||
      nominalDurationSeconds <= 0 ||
      ((previousCycle.durationSeconds === null ||
        previousCycle.durationSeconds === nominalDurationSeconds) &&
        previousCycle.actualEndMs - previousCycle.actualStartMs >=
          nominalDurationSeconds * 1000 * 0.9)) &&
    previousUsage !== null &&
    isReliableUsageSummary(previousUsage) &&
    previousUsage.fromMs === previousCycle.actualStartMs &&
    previousUsage.toMs === previousCycle.actualEndMs;

  let resolvedForecast: WindowUsageForecast | null = null;
  let forecastRemaining: WindowUsageForecastMetrics | null = null;
  let forecastObservedAtMs: number | null = null;
  let isRecalibrating = earlyResetRecalibrating;

  if (hasForecastSegmentField) {
    isRecalibrating = segmentRecalibrating;
    if (forecastEligible && forecastSegmentObj !== null && accountingStartMs !== null) {
      const deltaUsable = isForecastDeltaPercentUsable(
        forecastSegmentObj.baselineUsedPercent,
        forecastSegmentObj.usedPercent
      );
      const obsMs = forecastSegmentObj.observedAtMs;
      const expectedObsTo = obsMs + 1;
      const currentUsageAheadOfForecastObservation =
        currentUsage?.matched === true &&
        currentUsage.scopeMatchStatus === 'complete' &&
        currentUsage.lastSeenMs !== null &&
        currentUsage.lastSeenMs > obsMs;
      if (
        currentUsageAheadOfForecastObservation &&
        forecastSegmentObj.eligible &&
        deltaUsable &&
        forecastSegmentObj.transitionKind !== 'provisional'
      ) {
        isRecalibrating = false;
      }
      const alignedObservedUsage =
        observedUsage !== null
          ? isReliableUsageSummary(observedUsage) &&
            observedUsage.fromMs === accountingStartMs &&
            observedUsage.toMs === expectedObsTo &&
            (observedUsage.lastSeenMs === null ||
              (observedUsage.lastSeenMs >= accountingStartMs &&
                observedUsage.lastSeenMs <= obsMs))
            ? observedUsage
            : null
          : hasReliableCurrentUsage &&
              currentUsage !== null &&
              currentUsage.fromMs === accountingStartMs &&
              currentUsage.toMs === expectedObsTo &&
              (currentUsage.lastSeenMs === null ||
                (currentUsage.lastSeenMs >= accountingStartMs &&
                  currentUsage.lastSeenMs <= obsMs))
            ? currentUsage
            : null;

      if (
        forecastSegmentObj.eligible &&
        forecastSegmentObj.transitionKind !== 'provisional' &&
        deltaUsable &&
        !currentUsageAheadOfForecastObservation &&
        hasReliableCurrentUsage &&
        currentUsage !== null &&
        alignedObservedUsage !== null
      ) {
        const superset = resolveObservedSuperset(currentUsage, alignedObservedUsage);
        if (superset !== null) {
          const actualAtObservation = {
            requests: alignedObservedUsage.totalRequests,
            tokens: alignedObservedUsage.totalTokens,
            cost: alignedObservedUsage.totalCost,
            ...(isTrustedCostSummary(alignedObservedUsage) ? {} : { costUnavailable: true }),
          };
          let candidate: WindowUsageForecast | null = null;
          if (isInclusiveStartForecastSegment(forecastSegmentObj, accountingStartMs)) {
            candidate = estimateWindowUsage({
              usedPercent: forecastSegmentObj.usedPercent,
              current: actualAtObservation,
              forecastEligible: true,
              forecastInputAligned: true,
              previousEligible: false,
            });
          } else if (obsMs > forecastSegmentObj.baselineObservedAtMs) {
            const expectedSegFrom = forecastSegmentObj.baselineObservedAtMs + 1;
            const alignedSegmentUsage =
              segmentUsage !== null &&
              isReliableUsageSummary(segmentUsage) &&
              segmentUsage.fromMs === expectedSegFrom &&
              segmentUsage.toMs === expectedObsTo &&
              (segmentUsage.lastSeenMs === null ||
                (segmentUsage.lastSeenMs > forecastSegmentObj.baselineObservedAtMs &&
                  segmentUsage.lastSeenMs <= obsMs))
                ? segmentUsage
                : null;
            if (alignedSegmentUsage !== null) {
              candidate = estimateWindowUsage({
                usedPercent: forecastSegmentObj.usedPercent,
                current: null,
                segment: {
                  actualAtObservation,
                  usageSinceBaseline: {
                    requests: alignedSegmentUsage.totalRequests,
                    tokens: alignedSegmentUsage.totalTokens,
                    cost: alignedSegmentUsage.totalCost,
                    ...(isTrustedCostSummary(alignedSegmentUsage) ? {} : { costUnavailable: true }),
                  },
                  baselineUsedPercent: forecastSegmentObj.baselineUsedPercent,
                  usedPercent: forecastSegmentObj.usedPercent,
                },
                forecastEligible: true,
                forecastInputAligned: true,
                previousEligible: false,
              });
            }
          }
          if (
            candidate !== null &&
            isTotalConsistentWithActual(
              candidate,
              superset.now,
              superset.costTrusted && candidate.costUnavailable !== true
            )
          ) {
            resolvedForecast = candidate;
            forecastRemaining = computeRemainingForecastMetrics(candidate, superset.now);
            forecastObservedAtMs = obsMs;
          }
        }
      } else if (
        !deltaUsable &&
        forecastSegmentObj.transitionKind === 'scheduled' &&
        (accountingCycleObj === null || accountingCycleObj.refillCount === 0) &&
        !currentUsageAheadOfForecastObservation &&
        previousUsageFallbackEligible &&
        previousUsage !== null
      ) {
        const candidate: WindowUsageForecast = {
          requests: previousUsage.totalRequests,
          tokens: previousUsage.totalTokens,
          cost: previousUsage.totalCost,
          basis: 'previous',
        };
        if (
          trustedCurrentActual === null ||
          isTotalConsistentWithActual(
            candidate,
            trustedCurrentActual,
            isTrustedCostSummary(previousUsage) && hasTrustedCurrentCost
          )
        ) {
          resolvedForecast = candidate;
          forecastRemaining = trustedCurrentActual
            ? computeRemainingForecastMetrics(candidate, trustedCurrentActual)
            : null;
          forecastObservedAtMs = null;
        }
      }
    } else if (codexIdleZeroPreviousFallbackEligible && previousUsage !== null) {
      resolvedForecast = {
        requests: previousUsage.totalRequests,
        tokens: previousUsage.totalTokens,
        cost: previousUsage.totalCost,
        basis: 'previous',
      };
      forecastRemaining = null;
      forecastObservedAtMs = null;
    }
  } else if (observedUsage !== null) {
    // Ordinary path with explicit observation-aligned cutoff; hide stale
    // forecast when usage newer than quotaProgressObservedAtMs has arrived.
    if (
      forecastEligible &&
      usedPercent !== null &&
      quotaProgressObservedAtMs !== null &&
      accountingStartMs !== null &&
      hasReliableCurrentUsage &&
      currentUsage !== null &&
      isReliableUsageSummary(observedUsage) &&
      observedUsage.fromMs === accountingStartMs &&
      observedUsage.toMs === quotaProgressObservedAtMs + 1 &&
      (observedUsage.lastSeenMs === null ||
        (observedUsage.lastSeenMs >= accountingStartMs &&
          observedUsage.lastSeenMs <= quotaProgressObservedAtMs))
    ) {
      const currentUsageAheadOfObserved =
        currentUsage.lastSeenMs !== null && currentUsage.lastSeenMs > quotaProgressObservedAtMs;
      const superset = resolveObservedSuperset(currentUsage, observedUsage);
      if (superset !== null && !currentUsageAheadOfObserved) {
        const observedCostTrusted = isTrustedCostSummary(observedUsage);
        const candidate = estimateWindowUsage({
          usedPercent,
          current: {
            requests: observedUsage.totalRequests,
            tokens: observedUsage.totalTokens,
            cost: observedCostTrusted ? observedUsage.totalCost : 0,
            ...(observedCostTrusted ? {} : { costUnavailable: true }),
          },
          forecastEligible: true,
          forecastInputAligned: true,
          previousEligible: false,
        });
        if (candidate !== null) {
          if (isTotalConsistentWithActual(candidate, superset.now, superset.costTrusted)) {
            resolvedForecast = candidate;
            forecastRemaining = computeRemainingForecastMetrics(candidate, superset.now);
            forecastObservedAtMs = quotaProgressObservedAtMs;
          }
        } else if (
          usedPercent < 1 &&
          previousUsageFallbackEligible &&
          previousUsage !== null
        ) {
          const prevCandidate: WindowUsageForecast = {
            requests: previousUsage.totalRequests,
            tokens: previousUsage.totalTokens,
            cost: previousUsage.totalCost,
            basis: 'previous',
          };
          if (
            isTotalConsistentWithActual(
              prevCandidate,
              superset.now,
              isTrustedCostSummary(previousUsage) && superset.costTrusted
            )
          ) {
            resolvedForecast = prevCandidate;
            forecastRemaining = computeRemainingForecastMetrics(prevCandidate, superset.now);
            forecastObservedAtMs = null;
          }
        }
      }
    }
  } else {
    // Legacy rc.4 path when optional forecastSegment and observedUsage are absent.
    const quotaProgressWithinCurrentCycle =
      quotaProgressObservedAtMs !== null &&
      (accountingStartMs === null ||
        (currentCycle === null && accountingCycleObj === null
          ? true
          : quotaProgressObservedAtMs >= accountingStartMs));
    const hasReliableQuotaProgress = usedPercent !== null && quotaProgressWithinCurrentCycle;
    // Even if currentUsage started before the confirmed cycle boundary, usage
    // newer than the quota observation still invalidates falling back to the
    // previous cycle.
    const currentUsageAheadOfQuotaProgressObservation =
      currentUsage?.matched === true &&
      currentUsage.scopeMatchStatus === 'complete' &&
      hasReliableQuotaProgress &&
      quotaProgressObservedAtMs !== null &&
      currentUsage.lastSeenMs !== null &&
      currentUsage.lastSeenMs > quotaProgressObservedAtMs;
    const progressAlignedWithUsage =
      hasReliableQuotaProgress &&
      quotaProgressObservedAtMs !== null &&
      currentUsage !== null &&
      currentUsageWithinCycleRange &&
      currentUsage.lastSeenMs !== null &&
      currentUsage.lastSeenMs <= quotaProgressObservedAtMs;
    const forecastInputAligned =
      !earlyResetRecalibrating &&
      hasTrustedCurrentActual &&
      hasReliableQuotaProgress &&
      progressAlignedWithUsage;
    const currentForecastUsage =
      forecastInputAligned && trustedCurrentActual
        ? {
            ...trustedCurrentActual,
            ...(hasTrustedCurrentCost ? {} : { costUnavailable: true }),
          }
        : null;

    // A complete scheduled previous window does not depend on current percentage
    // progress; only an ahead-of-observation current usage rejects fallback.
    const previousForecast =
      !earlyResetRecalibrating &&
      !currentUsageAheadOfQuotaProgressObservation &&
      previousUsageFallbackEligible &&
      previousUsage
        ? {
            requests: previousUsage.totalRequests,
            tokens: previousUsage.totalTokens,
            cost: previousUsage.totalCost,
            ...(isTrustedCostSummary(previousUsage) ? {} : { costUnavailable: true }),
          }
        : null;
    const candidate = estimateWindowUsage({
      usedPercent,
      current: currentForecastUsage,
      forecastEligible,
      forecastInputAligned,
      previousEligible: Boolean(previousForecast),
      previous: previousForecast,
    });
    const consistent =
      candidate === null ||
      trustedCurrentActual === null ||
      isTotalConsistentWithActual(
        candidate,
        trustedCurrentActual,
        (candidate.basis === 'previous'
          ? isTrustedCostSummary(previousUsage)
          : hasTrustedCurrentCost) && hasTrustedCurrentCost
      );
    if (candidate !== null && consistent) {
      resolvedForecast = candidate;
      forecastRemaining = trustedCurrentActual
        ? computeRemainingForecastMetrics(candidate, trustedCurrentActual)
        : null;
      forecastObservedAtMs = candidate.basis === 'previous' ? null : quotaProgressObservedAtMs;
    }
  }

  const forecastUnavailable =
    !lifecycleActive ||
    window.stale === true ||
    !hasFiniteWindowMode ||
    !scopeAllowsUsage;
  const forecastState: AccountQuotaForecastState = resolvedForecast
    ? 'ready'
    : forecastUnavailable
      ? 'unavailable'
      : isRecalibrating
        ? 'recalibrating'
        : 'insufficient_evidence';

  const currentUsageConfirmedEmpty =
    currentUsage !== null &&
    currentUsage.matched === false &&
    currentUsage.syncStatus === 'empty' &&
    currentUsage.scopeMatchStatus === 'complete' &&
    currentUsage.coverageIncomplete !== true &&
    !accountingCycleConflict &&
    (accountingStartMs !== null
      ? currentUsage.fromMs === accountingStartMs
      : currentCycle === null);
  const canPublishStandalonePreviousForecast =
    row.provider === 'codex' &&
    resolvedForecast !== null &&
    resolvedForecast.basis === 'previous' &&
    usedPercent === 0 &&
    (codexIdleZeroPreviousFallbackEligible || currentUsageConfirmedEmpty);

  const hasTrustedForecastCost =
    resolvedForecast !== null &&
    resolvedForecast.costUnavailable !== true &&
    (resolvedForecast.basis === 'previous'
      ? isTrustedCostSummary(previousUsage)
      : resolvedForecast.basis === 'segment_delta'
        ? hasTrustedCurrentCost &&
          (observedUsage ? isTrustedCostSummary(observedUsage) : true) &&
          isTrustedCostSummary(segmentUsage)
        : hasTrustedCurrentCost &&
          (observedUsage ? isTrustedCostSummary(observedUsage) : true));
  const hasTrustedForecastRemainingCost =
    hasTrustedForecastCost &&
    (currentUsage === null ? true : hasTrustedCurrentCost) &&
    (observedUsage !== null ? isTrustedCostSummary(observedUsage) : true);
  const publishedForecast =
    resolvedForecast !== null && !hasTrustedForecastCost
      ? { ...resolvedForecast, costUnavailable: true }
      : resolvedForecast;
  const publishedForecastRemaining =
    forecastRemaining !== null && !hasTrustedForecastRemainingCost
      ? { ...forecastRemaining, costUnavailable: true }
      : forecastRemaining;

  return {
    providerWindowId,
    currentUsage,
    previousUsage,
    previousPeriod,
    forecast: publishedForecast,
    forecastRemaining: publishedForecastRemaining,
    forecastObservedAtMs,
    hasTrustedCurrentActual,
    currentCost: hasTrustedCurrentCost && trustedCurrentActual ? trustedCurrentActual.cost : null,
    currentTokens: trustedCurrentActual?.tokens ?? null,
    forecastCost:
      (hasTrustedCurrentActual || canPublishStandalonePreviousForecast) &&
      publishedForecast &&
      hasTrustedForecastCost
        ? publishedForecast.cost
        : null,
    forecastTokens:
      (hasTrustedCurrentActual || canPublishStandalonePreviousForecast) && publishedForecast
        ? publishedForecast.tokens
        : null,
    forecastState,
  };
};
