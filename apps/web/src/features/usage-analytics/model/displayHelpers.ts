import { createContext } from 'react';
import type { TFunction } from 'i18next';
import type { SelectOption } from '@/components/ui/Select';
import { getPlanPresentation } from '@/utils/plans';
import {
  UNAVAILABLE_COST_DISPLAY,
  USAGE_HEATMAP_METRICS,
  USAGE_HEATMAP_SCALE_MODES,
  USAGE_METRICS,
  buildOptionValues,
  formatCostMetricValue,
  formatHeatmapMetricValue,
  formatLocalDateTime,
  formatMetricValue,
  getUsageCacheTokens,
  maskApiKeyHash,
} from './filters';
import type {
  UsageDrilldownEvent,
  UsageHeatmapContributor,
  UsageHeatmapMetricKey,
  UsageHeatmapPoint,
  UsageHeatmapScaleMode,
  UsageMetricKey,
  UsageRankRow,
  UsageTimelinePoint,
  UsageTrendMetricKey,
} from './types';

export const PricingUnavailableContext = createContext(false);

export const chartHeight = 360;
export const compactChartHeight = 220;

export const trendMetricOptions: Array<{ value: UsageTrendMetricKey; labelKey: string }> = [
  { value: 'requestCount', labelKey: 'usage_analytics.trend_metric_requestCount' },
  { value: 'totalTokens', labelKey: 'usage_analytics.trend_metric_totalTokens' },
  { value: 'estimatedCost', labelKey: 'usage_analytics.trend_metric_estimatedCost' },
];

export const heatmapMetricOptions: Array<{ value: UsageHeatmapMetricKey; labelKey: string }> =
  USAGE_HEATMAP_METRICS.map((metric) => ({
    value: metric,
    labelKey: `usage_analytics.heatmap_metric_${metric}`,
  }));

export const heatmapScaleOptions: Array<{ value: UsageHeatmapScaleMode; labelKey: string }> =
  USAGE_HEATMAP_SCALE_MODES.map((mode) => ({
    value: mode,
    labelKey: `usage_analytics.heatmap_scale_${mode}`,
  }));

export const weekdayLabelKeys = [
  'usage_analytics.weekday_sun',
  'usage_analytics.weekday_mon',
  'usage_analytics.weekday_tue',
  'usage_analytics.weekday_wed',
  'usage_analytics.weekday_thu',
  'usage_analytics.weekday_fri',
  'usage_analytics.weekday_sat',
] as const;

export const compactNumber = (value: number) => {
  if (!Number.isFinite(value)) return '0';
  if (Math.abs(value) >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(2)}B`;
  if (Math.abs(value) >= 1_000_000) return `${(value / 1_000_000).toFixed(2)}M`;
  if (Math.abs(value) >= 1_000) return `${(value / 1_000).toFixed(1)}K`;
  return String(Math.round(value));
};

export const formatPercent = (value: number) =>
  `${(Number.isFinite(value) ? value * 100 : 0).toFixed(2)}%`;

export const formatDrilldownDiagnostics = (
  row: UsageDrilldownEvent,
  locale: string,
  t: TFunction
) => {
  const parts: string[] = [];
  if (row.headerErrorCode || row.headerErrorKind) {
    parts.push(
      `${t('monitoring.header_error')}: ${[row.headerErrorKind, row.headerErrorCode]
        .filter(Boolean)
        .join(' / ')}`
    );
  }
  if (row.headerTraceId) {
    parts.push(`${t('monitoring.header_trace')}: ${row.headerTraceId}`);
  }
  const planLabel = getPlanPresentation({
    provider: row.provider,
    planType: row.headerQuotaPlanType,
    t,
  })?.fullLabel;
  const quotaParts = [
    planLabel,
    typeof row.headerQuotaUsedPercent === 'number'
      ? formatPercent(row.headerQuotaUsedPercent / 100)
      : '',
    row.headerQuotaRecoverAtMs
      ? `${t('monitoring.header_recover_at')} ${formatLocalDateTime(row.headerQuotaRecoverAtMs, locale)}`
      : '',
  ].filter(Boolean);
  if (quotaParts.length > 0) {
    parts.push(`${t('monitoring.header_quota')}: ${quotaParts.join(' · ')}`);
  }
  return parts.join('\n');
};

export const formatDelta = (value: number) => {
  const sign = value > 0 ? '+' : '';
  return `${sign}${(value * 100).toFixed(1)}%`;
};

export const formatHeatmapMetricDisplay = (
  metric: UsageHeatmapMetricKey,
  value: number,
  pricingUnavailable = false
) =>
  metric === 'estimatedCost' && pricingUnavailable
    ? UNAVAILABLE_COST_DISPLAY
    : formatHeatmapMetricValue(metric, value);

export const formatHeatmapMetricDifference = (
  metric: UsageHeatmapMetricKey,
  value: number,
  pricingUnavailable = false
) => {
  if (metric === 'estimatedCost' && pricingUnavailable) return UNAVAILABLE_COST_DISPLAY;
  if (!Number.isFinite(value) || value === 0) return formatHeatmapMetricValue(metric, 0);
  const sign = value > 0 ? '+' : '-';
  return `${sign}${formatHeatmapMetricValue(metric, Math.abs(value))}`;
};

export const formatHeatmapVisualValue = (
  metric: UsageHeatmapMetricKey,
  scaleMode: UsageHeatmapScaleMode,
  value: number,
  pricingUnavailable = false
) =>
  scaleMode === 'absolute'
    ? formatHeatmapMetricDisplay(metric, value, pricingUnavailable)
    : `${Math.round((Number.isFinite(value) ? value : 0) * 100)}%`;

export const heatmapMetricValueFromDatum = (
  metric: UsageHeatmapMetricKey,
  calls = 0,
  tokens = 0,
  cost = 0,
  failureRate = 0
) => {
  if (metric === 'estimatedCost') return cost;
  if (metric === 'totalTokens') return tokens;
  if (metric === 'failureRate') return failureRate;
  return calls;
};

export const formatHeatmapWindowLabel = (
  point: Pick<UsageHeatmapPoint, 'hour' | 'weekday'>,
  weekdays: string[]
) => `${weekdays[point.weekday] ?? ''} ${String(point.hour).padStart(2, '0')}:00`;

export const getMetricLabel = (key: UsageMetricKey, t: TFunction) => {
  const metric = USAGE_METRICS.find((item) => item.key === key);
  return metric ? t(metric.labelKey) : key;
};

export const formatTrendMetricValue = (
  key: UsageTrendMetricKey,
  value: number,
  pricingUnavailable = false
) => {
  if (key === 'estimatedCost') return formatCostMetricValue(value, pricingUnavailable);
  if (key === 'totalTokens') return formatMetricValue('totalTokens', value);
  return formatMetricValue('requestCount', value);
};

export const metricValue = (point: UsageTimelinePoint, key: UsageMetricKey) =>
  key === 'cachedTokens' ? getUsageCacheTokens(point) : point[key];

export const getApiKeyRowDisplayLabel = (row: Pick<UsageRankRow, 'apiKeyHash' | 'id' | 'label'>) => {
  const hash = row.apiKeyHash || row.id || '';
  const label = row.label?.trim();
  return label && label.toLowerCase() !== hash.toLowerCase() ? label : maskApiKeyHash(hash);
};

export const getApiKeyContributorDisplayLabel = (row: UsageHeatmapContributor) => {
  const label = row.label?.trim();
  return label && label.toLowerCase() !== row.key.toLowerCase() ? label : maskApiKeyHash(row.key);
};

export type StableUsageOptionCache = {
  models: string[];
  providers: string[];
  authFiles: string[];
  apiKeys: SelectOption[];
};

export const emptyStableOptionCache = (): StableUsageOptionCache => ({
  models: [],
  providers: [],
  authFiles: [],
  apiKeys: [],
});

export const mergeSelectOptions = (options: SelectOption[]) =>
  Array.from(
    new Map(
      options
        .filter((option) => option.value.trim())
        .map((option) => [option.value, option] as const)
    ).values()
  ).sort((left, right) => left.label.localeCompare(right.label));

export const mergeStableOptionCache = (
  current: StableUsageOptionCache,
  incoming: StableUsageOptionCache
): StableUsageOptionCache => ({
  models: buildOptionValues([...current.models, ...incoming.models]),
  providers: buildOptionValues([...current.providers, ...incoming.providers]),
  authFiles: buildOptionValues([...current.authFiles, ...incoming.authFiles]),
  apiKeys: mergeSelectOptions([...current.apiKeys, ...incoming.apiKeys]),
});

export const stableOptionCachesEqual = (
  left: StableUsageOptionCache,
  right: StableUsageOptionCache
) =>
  left.models.join('\n') === right.models.join('\n') &&
  left.providers.join('\n') === right.providers.join('\n') &&
  left.authFiles.join('\n') === right.authFiles.join('\n') &&
  left.apiKeys.map((option) => `${option.value}:${option.label}`).join('\n') ===
    right.apiKeys.map((option) => `${option.value}:${option.label}`).join('\n');

export const buildStableSelectOptions = (
  allLabel: string,
  values: Array<string | null | undefined>,
  currentValue?: string,
  currentLabel?: string
): SelectOption[] => {
  const normalizedCurrent = currentValue?.trim();
  const options = buildOptionValues([
    ...values,
    normalizedCurrent && normalizedCurrent !== 'all' ? normalizedCurrent : undefined,
  ]).map((value) => ({
    value,
    label: value === normalizedCurrent && currentLabel ? currentLabel : value,
  }));
  return [{ value: 'all', label: allLabel }, ...options];
};
