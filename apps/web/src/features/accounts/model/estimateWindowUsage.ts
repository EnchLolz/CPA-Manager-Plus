export interface WindowUsageForecastMetrics {
  requests: number;
  tokens: number;
  cost: number;
  costUnavailable?: boolean;
}

export type WindowUsageForecastBasis = 'quota' | 'previous' | 'segment_delta';

export interface WindowUsageForecast extends WindowUsageForecastMetrics {
  basis: WindowUsageForecastBasis;
}

export interface WindowUsageForecastSegmentInput {
  actualAtObservation: WindowUsageForecastMetrics;
  usageSinceBaseline: WindowUsageForecastMetrics;
  baselineUsedPercent: number;
  usedPercent: number;
}

const isUsableMetrics = (
  metrics: WindowUsageForecastMetrics | null | undefined
): metrics is WindowUsageForecastMetrics =>
  metrics !== null &&
  metrics !== undefined &&
  Number.isFinite(metrics.requests) &&
  metrics.requests >= 0 &&
  Number.isFinite(metrics.tokens) &&
  metrics.tokens >= 0 &&
  Number.isFinite(metrics.cost) &&
  metrics.cost >= 0;

const hasUsage = (metrics: WindowUsageForecastMetrics): boolean =>
  metrics.requests > 0 || metrics.tokens > 0 || metrics.cost > 0;

export const FORECAST_COST_EPSILON = 1e-9;
export const FORECAST_PERCENT_EPSILON = 1e-12;

export const roundForecastCost = (value: number): number => {
  const scaled = value * 100;
  return Number.isFinite(scaled) ? Math.round(scaled) / 100 : value;
};

// Sub-1% quota progress amplifies rounding and event lag by >100x and never
// qualifies for a percentage projection.
export const MIN_QUOTA_PROJECTION_USED_PERCENT = 1;

export const isQuotaProjectionProgressUsable = (usedPercent: number | null): boolean =>
  usedPercent !== null &&
  Number.isFinite(usedPercent) &&
  usedPercent >= MIN_QUOTA_PROJECTION_USED_PERCENT &&
  usedPercent <= 100;

export const isForecastDeltaPercentUsable = (
  baselineUsedPercent: number | null,
  usedPercent: number | null
): boolean =>
  baselineUsedPercent !== null &&
  usedPercent !== null &&
  Number.isFinite(baselineUsedPercent) &&
  Number.isFinite(usedPercent) &&
  baselineUsedPercent >= 0 &&
  baselineUsedPercent <= 100 &&
  usedPercent >= 0 &&
  usedPercent <= 100 &&
  (usedPercent === 100 ||
    usedPercent - baselineUsedPercent + FORECAST_PERCENT_EPSILON >= MIN_QUOTA_PROJECTION_USED_PERCENT);

export const computeRemainingForecastMetrics = (
  total: WindowUsageForecastMetrics,
  actual: WindowUsageForecastMetrics
): WindowUsageForecastMetrics => ({
  requests: Math.max(0, total.requests - actual.requests),
  tokens: Math.max(0, total.tokens - actual.tokens),
  cost: Math.max(0, roundForecastCost(total.cost - actual.cost)),
});

const estimateSegmentDeltaUsage = (
  segment: WindowUsageForecastSegmentInput
): WindowUsageForecast | null => {
  if (
    !isUsableMetrics(segment.actualAtObservation) ||
    !isUsableMetrics(segment.usageSinceBaseline) ||
    !hasUsage(segment.usageSinceBaseline)
  ) {
    return null;
  }
  const bothCostsTrusted =
    segment.actualAtObservation.costUnavailable !== true &&
    segment.usageSinceBaseline.costUnavailable !== true;
  if (
    segment.actualAtObservation.requests < segment.usageSinceBaseline.requests ||
    segment.actualAtObservation.tokens < segment.usageSinceBaseline.tokens ||
    (bothCostsTrusted &&
      segment.actualAtObservation.cost + FORECAST_COST_EPSILON < segment.usageSinceBaseline.cost) ||
    !isForecastDeltaPercentUsable(segment.baselineUsedPercent, segment.usedPercent)
  ) {
    return null;
  }
  const deltaPercent = segment.usedPercent - segment.baselineUsedPercent;
  const remainingPercent = 100 - segment.usedPercent;
  const factor = remainingPercent === 0 ? 0 : remainingPercent / deltaPercent;
  if (!Number.isFinite(factor) || factor < 0) {
    return null;
  }
  const forecast = {
    requests: Math.max(
      segment.actualAtObservation.requests,
      Math.round(segment.actualAtObservation.requests + segment.usageSinceBaseline.requests * factor)
    ),
    tokens: Math.max(
      segment.actualAtObservation.tokens,
      Math.round(segment.actualAtObservation.tokens + segment.usageSinceBaseline.tokens * factor)
    ),
    cost: bothCostsTrusted
      ? Math.max(
          segment.actualAtObservation.cost,
          roundForecastCost(segment.actualAtObservation.cost + segment.usageSinceBaseline.cost * factor)
        )
      : 0,
    ...(bothCostsTrusted ? {} : { costUnavailable: true }),
    basis: 'segment_delta',
  } satisfies WindowUsageForecast;
  if (
    !Number.isFinite(forecast.requests) ||
    !Number.isFinite(forecast.tokens) ||
    !Number.isFinite(forecast.cost)
  ) {
    return null;
  }
  return forecast;
};

export const estimateWindowUsage = (input: {
  usedPercent: number | null;
  current: WindowUsageForecastMetrics | null;
  previous?: WindowUsageForecastMetrics | null;
  segment?: WindowUsageForecastSegmentInput | null;
  forecastEligible?: boolean;
  forecastInputAligned?: boolean;
  previousEligible?: boolean;
}): WindowUsageForecast | null => {
  const forecastEligible = input.forecastEligible !== false;
  const forecastInputAligned = input.forecastInputAligned !== false;
  const previousEligible = input.previousEligible !== false;
  if (!forecastEligible) {
    return null;
  }
  if (input.segment !== undefined) {
    if (forecastInputAligned && input.segment !== null) {
      const segmentForecast = estimateSegmentDeltaUsage(input.segment);
      if (segmentForecast) {
        return segmentForecast;
      }
    }
    if (previousEligible && isUsableMetrics(input.previous)) {
      return { ...input.previous, basis: 'previous' };
    }
    return null;
  }
  const hasCurrentUsage = isUsableMetrics(input.current) && hasUsage(input.current);
  const hasQuotaProgress = isQuotaProjectionProgressUsable(input.usedPercent);
  if (
    forecastInputAligned &&
    hasCurrentUsage &&
    hasQuotaProgress &&
    input.current &&
    input.usedPercent !== null
  ) {
    const multiplier = 100 / input.usedPercent;
    const costUnavailable = input.current.costUnavailable === true;
    const cost = costUnavailable
      ? 0
      : Math.max(input.current.cost, roundForecastCost(input.current.cost * multiplier));
    const forecast = {
      requests: Math.max(input.current.requests, Math.round(input.current.requests * multiplier)),
      tokens: Math.max(input.current.tokens, Math.round(input.current.tokens * multiplier)),
      cost,
      ...(costUnavailable ? { costUnavailable: true } : {}),
      basis: 'quota',
    } satisfies WindowUsageForecast;
    if (
      Number.isFinite(multiplier) &&
      Number.isFinite(forecast.requests) &&
      Number.isFinite(forecast.tokens) &&
      (costUnavailable || Number.isFinite(forecast.cost))
    ) {
      return forecast;
    }
  }
  // Only a complete scheduled previous window qualifies as a fallback.
  if (previousEligible && isUsableMetrics(input.previous)) {
    return { ...input.previous, basis: 'previous' };
  }
  return null;
};
