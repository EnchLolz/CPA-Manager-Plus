import { buildMonitoringSourceDisplay } from '@/entities/monitoring';
import type {
  MonitoringAnalyticsAnomalyPoint,
  MonitoringAnalyticsApiKeyStatRow,
  MonitoringAnalyticsApiKeyTimelinePoint,
  MonitoringAnalyticsChannelShareRow,
  MonitoringAnalyticsCoverage,
  MonitoringAnalyticsCredentialStatRow,
  MonitoringAnalyticsCredentialTimelinePoint,
  MonitoringAnalyticsEventRow,
  MonitoringAnalyticsHeatmapContributor,
  MonitoringAnalyticsHeatmapPoint,
  MonitoringAnalyticsModelStat,
  MonitoringAnalyticsProviderStatRow,
  MonitoringAnalyticsResponse,
  MonitoringAnalyticsSummary,
  MonitoringAnalyticsSummaryComparison,
  MonitoringAnalyticsTimelinePoint,
} from '@/services/api/usageService';
import { lightDataPalette } from '@/utils/dataPalette';
import {
  calculateCacheHitRateFromTotals,
  getCacheHitTotals,
  normalizeAnalyticsModel,
} from '@/utils/usage';
import {
  DAY_MS,
  HOUR_MS,
  USAGE_HEATMAP_FAILURE_MIN_REQUESTS,
  computeCacheHitRate,
  computeRowsCacheHitRate,
  formatLocalBucketLabel,
  getLocalBucketStartMs,
  getNextUsageBucketStartMs,
  getRowCacheHitTotals,
  getUsageCacheTokens,
  normalizeApiKeyHash,
  projectIdForDisplay,
  resolveUsageApiKeyLabel,
  toNullableNumber,
  toNumber,
} from './filters';
import type {
  UsageAnalyticsRangeBounds,
  UsageAnalyticsResolvedGranularity,
  UsageAnomaly,
  UsageAnomalyAnalysis,
  UsageApiKeyContextRow,
  UsageApiKeyDisplayMap,
  UsageApiKeyTimelinePoint,
  UsageCredentialDisplayContext,
  UsageCredentialTimelinePoint,
  UsageDrilldownEvent,
  UsageEntityTrendSeries,
  UsageHeatmapCellDetail,
  UsageHeatmapCellSample,
  UsageHeatmapCellSelection,
  UsageHeatmapChartDatum,
  UsageHeatmapContributor,
  UsageHeatmapDateOption,
  UsageHeatmapHighlights,
  UsageHeatmapHighlight,
  UsageHeatmapMetricKey,
  UsageHeatmapPoint,
  UsageHeatmapRangeContext,
  UsageHeatmapScaleMode,
  UsageKeyAnomalyRow,
  UsageMetricKey,
  UsageModelKeyDistributionRow,
  UsageProviderRow,
  UsageRankRow,
  UsageServerAnomaly,
  UsageSummaryDelta,
  UsageSummaryMetrics,
  UsageTimelinePoint,
  UsageTrendMetricKey,
} from './types';

export const buildUsageSummary = (
  summary?: MonitoringAnalyticsSummary | null
): UsageSummaryMetrics => ({
  requestCount: toNumber(summary?.total_calls),
  totalTokens: toNumber(summary?.total_tokens),
  inputTokens: toNumber(summary?.input_tokens),
  outputTokens: toNumber(summary?.output_tokens),
  cachedTokens: toNumber(summary?.cached_tokens),
  cacheReadTokens: toNumber(summary?.cache_read_tokens),
  cacheCreationTokens: toNumber(summary?.cache_creation_tokens),
  cacheHitRate:
    typeof summary?.cache_hit_rate === 'number' && Number.isFinite(summary.cache_hit_rate)
      ? Math.min(1, Math.max(0, summary.cache_hit_rate))
      : undefined,
  estimatedCost: toNumber(summary?.total_cost),
  averageCostPerCall: toNumber(summary?.average_cost_per_call),
  successRate: toNumber(summary?.success_rate),
  failureCount: toNumber(summary?.failure_calls),
  averageLatencyMs: toNullableNumber(summary?.average_latency_ms),
  p95LatencyMs: toNullableNumber(summary?.p95_latency_ms),
  p95TtftMs: toNullableNumber(summary?.p95_ttft_ms),
  rpm30m: toNumber(summary?.rpm_30m),
  tpm30m: toNumber(summary?.tpm_30m),
});

const getBucketSizeMs = (granularity: UsageAnalyticsResolvedGranularity) =>
  granularity === 'day' ? DAY_MS : HOUR_MS;

export const buildUsageTimeline = (
  timeline: MonitoringAnalyticsTimelinePoint[] = [],
  granularity: UsageAnalyticsResolvedGranularity
): UsageTimelinePoint[] =>
  timeline.map((point) => {
    const requestCount = toNumber(point.calls);
    const totalTokens = toNumber(point.total_tokens ?? point.tokens);
    const cacheReadTokens = toNumber(point.cache_read_tokens);
    const inputTokens = toNumber(point.input_tokens);
    const successCount = toNumber(point.success);
    const failureCount = toNumber(point.failure);
    const bucketMs = toNumber(point.bucket_ms);
    return {
      bucketMs,
      bucketEndMs: toNumber(point.bucket_end_ms) || bucketMs + getBucketSizeMs(granularity),
      label: formatLocalBucketLabel(bucketMs, granularity),
      requestCount,
      totalTokens,
      inputTokens,
      outputTokens: toNumber(point.output_tokens),
      cachedTokens: toNumber(point.cached_tokens),
      cacheReadTokens,
      cacheCreationTokens: toNumber(point.cache_creation_tokens),
      reasoningTokens: toNumber(point.reasoning_tokens),
      estimatedCost: toNumber(point.cost),
      successCount,
      failureCount,
      successRate:
        toNumber(point.success_rate) || (requestCount > 0 ? successCount / requestCount : 0),
      failureRate:
        toNumber(point.failure_rate) || (requestCount > 0 ? failureCount / requestCount : 0),
      averageLatencyMs: toNullableNumber(point.average_latency_ms),
      p95LatencyMs: toNullableNumber(point.p95_latency_ms),
      p95TtftMs: toNullableNumber(point.p95_ttft_ms),
      cacheHitRate: computeCacheHitRate({
        inputTokens,
        cacheReadTokens,
        cacheCreationTokens: toNumber(point.cache_creation_tokens),
        cachedTokens: toNumber(point.cached_tokens),
        cacheHitRate: point.cache_hit_rate,
      }),
      averageTokensPerRequest: requestCount > 0 ? totalTokens / requestCount : 0,
    };
  });

const sortUsageTimeline = (timeline: UsageTimelinePoint[]) =>
  timeline.slice().sort((left, right) => left.bucketMs - right.bucketMs);

const buildEmptyUsageTimelinePoint = (
  bucketMs: number,
  granularity: UsageAnalyticsResolvedGranularity
): UsageTimelinePoint => ({
  bucketMs,
  bucketEndMs: bucketMs + getBucketSizeMs(granularity),
  label: formatLocalBucketLabel(bucketMs, granularity),
  requestCount: 0,
  totalTokens: 0,
  inputTokens: 0,
  outputTokens: 0,
  cachedTokens: 0,
  cacheReadTokens: 0,
  cacheCreationTokens: 0,
  reasoningTokens: 0,
  estimatedCost: 0,
  successCount: 0,
  failureCount: 0,
  successRate: 0,
  failureRate: 0,
  averageLatencyMs: null,
  p95LatencyMs: null,
  p95TtftMs: null,
  cacheHitRate: 0,
  averageTokensPerRequest: 0,
});

export const fillUsageTimelineBuckets = (
  timeline: UsageTimelinePoint[] = [],
  bounds: UsageAnalyticsRangeBounds | null | undefined,
  granularity: UsageAnalyticsResolvedGranularity
): UsageTimelinePoint[] => {
  const sortedTimeline = sortUsageTimeline(timeline);
  if (sortedTimeline.length === 0) {
    return sortedTimeline;
  }
  if (
    !bounds ||
    !Number.isFinite(bounds.fromMs) ||
    !Number.isFinite(bounds.toMs) ||
    bounds.fromMs >= bounds.toMs
  ) {
    return sortedTimeline;
  }

  const pointsByBucket = new Map<number, UsageTimelinePoint[]>();
  timeline.forEach((point) => {
    const bucketKey = getLocalBucketStartMs(point.bucketMs, granularity);
    const points = pointsByBucket.get(bucketKey);
    if (points) {
      points.push(point);
    } else {
      pointsByBucket.set(bucketKey, [point]);
    }
  });

  const filledTimeline: UsageTimelinePoint[] = [];
  const firstBucketMs = getLocalBucketStartMs(bounds.fromMs, granularity);
  for (
    let bucketMs = firstBucketMs;
    bucketMs < bounds.toMs;
    bucketMs = getNextUsageBucketStartMs(bucketMs, granularity)
  ) {
    const points = pointsByBucket.get(bucketMs);
    if (points) {
      filledTimeline.push(...points);
    } else {
      filledTimeline.push(buildEmptyUsageTimelinePoint(bucketMs, granularity));
    }
  }

  return sortUsageTimeline(filledTimeline);
};

type UsageCredentialDisplayInput = {
  id?: string;
  label?: string;
  auth_file_snapshot?: string;
  auth_index?: string;
  source?: string;
  source_hash?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
};

const isReadableCredentialLabel = (value: string | null | undefined) => {
  const trimmed = String(value ?? '').trim();
  return Boolean(trimmed) && trimmed !== '-';
};

const firstReadableCredentialLabel = (...values: Array<string | null | undefined>) =>
  values.find(isReadableCredentialLabel)?.trim() || '';

const resolveUsageCredentialDisplay = (
  row: UsageCredentialDisplayInput,
  context?: UsageCredentialDisplayContext
) => {
  const fallbackLabel =
    firstReadableCredentialLabel(
      row.label,
      row.auth_label_snapshot,
      row.account_snapshot,
      row.auth_file_snapshot,
      row.source,
      row.auth_index,
      row.id
    ) || '-';

  if (!context) {
    return {
      label: fallbackLabel,
      account: firstReadableCredentialLabel(row.account_snapshot, row.auth_label_snapshot),
      provider: row.auth_provider_snapshot,
    };
  }

  const display = buildMonitoringSourceDisplay(
    {
      source: row.source,
      sourceHash: row.source_hash,
      authIndex: row.auth_index,
      accountSnapshot: row.account_snapshot,
      authLabelSnapshot: row.auth_label_snapshot,
      authProviderSnapshot: row.auth_provider_snapshot,
    },
    context
  );

  const label =
    firstReadableCredentialLabel(display.sourceLabel, display.primary, fallbackLabel) || '-';

  return {
    label,
    account: firstReadableCredentialLabel(display.account, row.account_snapshot, label),
    provider: firstReadableCredentialLabel(display.provider, row.auth_provider_snapshot),
  };
};

export const buildUsageCredentialTimeline = (
  timeline: MonitoringAnalyticsCredentialTimelinePoint[] = [],
  granularity: UsageAnalyticsResolvedGranularity,
  credentialDisplayContext?: UsageCredentialDisplayContext
): UsageCredentialTimelinePoint[] =>
  timeline.map((point) => {
    const bucketMs = toNumber(point.bucket_ms);
    const display = resolveUsageCredentialDisplay(point, credentialDisplayContext);
    return {
      id: point.id || point.auth_file_snapshot || point.auth_index || point.source_hash || '-',
      label: display.label,
      bucketMs,
      bucketLabel: point.bucket_label || formatLocalBucketLabel(bucketMs, granularity),
      requestCount: toNumber(point.calls),
      totalTokens: toNumber(point.total_tokens ?? point.tokens),
      estimatedCost: toNumber(point.cost),
    };
  });

export const buildUsageApiKeyTimeline = (
  timeline: MonitoringAnalyticsApiKeyTimelinePoint[] = [],
  granularity: UsageAnalyticsResolvedGranularity
): UsageApiKeyTimelinePoint[] =>
  timeline.map((point) => {
    const bucketMs = toNumber(point.bucket_ms);
    return {
      apiKeyHash: normalizeApiKeyHash(point.api_key_hash),
      bucketMs,
      bucketLabel: point.bucket_label || formatLocalBucketLabel(bucketMs, granularity),
      requestCount: toNumber(point.calls),
      totalTokens: toNumber(point.total_tokens ?? point.tokens),
      estimatedCost: toNumber(point.cost),
    };
  });

const rowTotalCost = (row: { cost?: number }) => toNumber(row.cost);

const usageRankMetricValue = (row: UsageRankRow, metric: UsageTrendMetricKey) => {
  if (metric === 'estimatedCost') return row.estimatedCost;
  if (metric === 'totalTokens') return row.totalTokens;
  return row.requestCount;
};

const sumUsageRows = (rows: UsageRankRow[], metric: UsageTrendMetricKey) =>
  rows.reduce((sum, row) => sum + usageRankMetricValue(row, metric), 0);

const safeShare = (value: number, total: number) => (total > 0 ? value / total : 0);

export const getUsageHeatmapMetricValue = (
  point: UsageHeatmapPoint,
  metric: UsageHeatmapMetricKey
) => {
  if (metric === 'estimatedCost') return point.estimatedCost;
  if (metric === 'totalTokens') return point.totalTokens;
  if (metric === 'failureRate') return point.failureRate;
  return point.requestCount;
};

const hasValidHeatmapCoordinates = (point: UsageHeatmapPoint) =>
  Number.isInteger(point.weekday) &&
  point.weekday >= 0 &&
  point.weekday < 7 &&
  Number.isInteger(point.hour) &&
  point.hour >= 0 &&
  point.hour < 24;

const isValidUsageHeatmapPoint = (point: UsageHeatmapPoint) =>
  point.requestCount > 0 && hasValidHeatmapCoordinates(point);

const isRenderableUsageHeatmapPoint = (point: UsageHeatmapPoint) =>
  hasValidHeatmapCoordinates(point) && (point.requestCount > 0 || point.inRange === true);
const heatmapBaseline = (points: UsageHeatmapPoint[], metric: UsageHeatmapMetricKey) => {
  if (points.length === 0) return 0;
  if (metric === 'failureRate') {
    const failures = points.reduce((sum, point) => sum + point.failureCount, 0);
    const requests = points.reduce((sum, point) => sum + point.requestCount, 0);
    return safeShare(failures, requests);
  }
  return (
    points.reduce((sum, point) => sum + getUsageHeatmapMetricValue(point, metric), 0) /
    points.length
  );
};

const metricDelta = (current: number, baseline: number) => {
  if (baseline <= 0) return current > 0 ? 1 : 0;
  return (current - baseline) / baseline;
};

const usageHeatmapPointId = (point: Pick<UsageHeatmapPoint, 'weekday' | 'hour'>) =>
  `${point.weekday}-${point.hour}`;

const USAGE_HEATMAP_SAMPLE_PREVIEW_LIMIT = 4;
const MAX_JS_DATE_MS = 8.64e15;
export const MAX_HEATMAP_RANGE_HOURS = 400 * 24;
const WEEKDAY_INDEX_BY_SHORT_NAME: Record<string, number> = {
  Fri: 5,
  Mon: 1,
  Sat: 6,
  Sun: 0,
  Thu: 4,
  Tue: 2,
  Wed: 3,
};

const normalizeIntlTimeZone = (timeZone: string | null | undefined) => {
  const candidate = String(timeZone ?? '').trim() || 'UTC';
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: candidate }).format(new Date(0));
    return candidate;
  } catch {
    return 'UTC';
  }
};

const partValue = (parts: Intl.DateTimeFormatPart[], type: Intl.DateTimeFormatPartTypes) =>
  parts.find((part) => part.type === type)?.value ?? '';

const getHeatmapZonedHour = (timestampMs: number, zonedHourFormatter: Intl.DateTimeFormat) => {
  if (!Number.isFinite(timestampMs) || Math.abs(timestampMs) > MAX_JS_DATE_MS) {
    return null;
  }
  let parts: Intl.DateTimeFormatPart[];
  try {
    parts = zonedHourFormatter.formatToParts(new Date(timestampMs));
  } catch {
    return null;
  }
  const weekday = WEEKDAY_INDEX_BY_SHORT_NAME[partValue(parts, 'weekday')];
  const hour = Number(partValue(parts, 'hour'));
  const year = partValue(parts, 'year');
  const month = partValue(parts, 'month');
  const day = partValue(parts, 'day');
  if (
    !Number.isInteger(weekday) ||
    !Number.isInteger(hour) ||
    hour < 0 ||
    hour > 23 ||
    !year ||
    !month ||
    !day
  ) {
    return null;
  }
  return {
    dateKey: `${year}-${month}-${day}`,
    hour,
    weekday,
  };
};

export const buildUsageHeatmapRangeContext = (
  bounds: { fromMs?: number; toMs?: number } | null | undefined,
  locale: string,
  timeZone: string
): UsageHeatmapRangeContext => {
  const fromMs = Number(bounds?.fromMs);
  const toMs = Number(bounds?.toMs);
  if (
    !Number.isFinite(fromMs) ||
    !Number.isFinite(toMs) ||
    Math.abs(fromMs) > MAX_JS_DATE_MS ||
    Math.abs(toMs) > MAX_JS_DATE_MS ||
    fromMs >= toMs ||
    toMs - fromMs > MAX_HEATMAP_RANGE_HOURS * HOUR_MS
  ) {
    return {
      cellSamples: {},
      dateOptions: [],
      dayCount: 0,
      fromLabel: '-',
      rangeLabel: '-',
      sampleWindowCount: 0,
      toLabel: '-',
    };
  }

  const safeTimeZone = normalizeIntlTimeZone(timeZone);
  const effectiveLocale = locale || undefined;
  const zonedHourFormatter = new Intl.DateTimeFormat('en-US', {
    day: '2-digit',
    hour: '2-digit',
    hourCycle: 'h23',
    month: '2-digit',
    timeZone: safeTimeZone,
    weekday: 'short',
    year: 'numeric',
  });
  const sampleDateFormatter = new Intl.DateTimeFormat(effectiveLocale, {
    day: '2-digit',
    month: '2-digit',
    timeZone: safeTimeZone,
  });
  const contextDateTimeFormatter = new Intl.DateTimeFormat(effectiveLocale, {
    day: '2-digit',
    hour: '2-digit',
    hour12: false,
    minute: '2-digit',
    month: '2-digit',
    timeZone: safeTimeZone,
  });
  const cellSamples: Record<string, UsageHeatmapCellSample> = {};
  const dateOptionsByKey = new Map<string, UsageHeatmapDateOption>();
  const dateKeys = new Set<string>();
  const startMs = Math.floor(fromMs / HOUR_MS) * HOUR_MS;
  let sampleWindowCount = 0;

  for (
    let timestampMs = startMs, iterations = 0;
    timestampMs < toMs && iterations < MAX_HEATMAP_RANGE_HOURS + 2;
    timestampMs += HOUR_MS, iterations += 1
  ) {
    if (timestampMs + HOUR_MS <= fromMs) continue;
    const zonedHour = getHeatmapZonedHour(timestampMs, zonedHourFormatter);
    if (!zonedHour) continue;

    sampleWindowCount += 1;
    dateKeys.add(zonedHour.dateKey);

    const dateLabel = sampleDateFormatter.format(new Date(timestampMs));
    const clippedFromMs = Math.max(timestampMs, fromMs);
    const clippedToMs = Math.min(timestampMs + HOUR_MS, toMs);
    if (clippedFromMs < clippedToMs) {
      const dateOption = dateOptionsByKey.get(zonedHour.dateKey);
      if (dateOption) {
        dateOption.fromMs = Math.min(dateOption.fromMs, clippedFromMs);
        dateOption.toMs = Math.max(dateOption.toMs, clippedToMs);
        dateOption.sampleWindowCount += 1;
      } else {
        dateOptionsByKey.set(zonedHour.dateKey, {
          key: zonedHour.dateKey,
          label: dateLabel,
          fromMs: clippedFromMs,
          toMs: clippedToMs,
          sampleWindowCount: 1,
        });
      }
    }

    const cellKey = `${zonedHour.weekday}-${zonedHour.hour}`;
    const sample =
      cellSamples[cellKey] ??
      ({
        dateKeys: [],
        dateLabels: [],
        overflowCount: 0,
        sampleCount: 0,
        slots: [],
      } satisfies UsageHeatmapCellSample);
    sample.sampleCount += 1;
    if (!sample.dateKeys.includes(zonedHour.dateKey)) {
      sample.dateKeys.push(zonedHour.dateKey);
    }
    if (clippedFromMs < clippedToMs) {
      sample.slots = sample.slots ?? [];
      sample.slots.push({
        dateKey: zonedHour.dateKey,
        fromMs: clippedFromMs,
        toMs: clippedToMs,
      });
    }

    if (
      sample.dateLabels.length < USAGE_HEATMAP_SAMPLE_PREVIEW_LIMIT &&
      !sample.dateLabels.includes(dateLabel)
    ) {
      sample.dateLabels.push(dateLabel);
    }
    cellSamples[cellKey] = sample;
  }
  Object.values(cellSamples).forEach((sample) => {
    sample.overflowCount = Math.max(0, sample.sampleCount - sample.dateLabels.length);
  });

  const fromLabel = contextDateTimeFormatter.format(new Date(fromMs));
  const toLabel = contextDateTimeFormatter.format(new Date(toMs));
  return {
    cellSamples,
    dateOptions: Array.from(dateOptionsByKey.values()).sort(
      (left, right) => left.fromMs - right.fromMs
    ),
    dayCount: dateKeys.size,
    fromLabel,
    rangeLabel: `${fromLabel} - ${toLabel}`,
    sampleWindowCount,
    toLabel,
  };
};

export interface HeatmapCellStorageAndBounds {
  isBeforeFirstStored: boolean;
  hasPartialBeforeFirstStored: boolean;
  drillBounds: { fromMs: number; toMs: number } | null;
}

export const resolveHeatmapCellStorageAndBounds = (
  context: UsageHeatmapRangeContext,
  selection: UsageHeatmapCellSelection | null,
  firstStoredMs: number | null | undefined,
  selectedDateKey = 'all'
): HeatmapCellStorageAndBounds => {
  if (!selection) {
    return {
      isBeforeFirstStored: false,
      hasPartialBeforeFirstStored: false,
      drillBounds: null,
    };
  }
  const sample = context.cellSamples[`${selection.weekday}-${selection.hour}`];
  const slots = sample?.slots ?? [];
  const hasStorageCutoff = typeof firstStoredMs === 'number' && Number.isFinite(firstStoredMs) && firstStoredMs > 0;

  if (selectedDateKey !== 'all') {
    const matchedSlot = slots.find((slot) => slot.dateKey === selectedDateKey);
    if (matchedSlot) {
      return {
        isBeforeFirstStored: hasStorageCutoff && matchedSlot.toMs <= firstStoredMs,
        hasPartialBeforeFirstStored: false,
        drillBounds: { fromMs: matchedSlot.fromMs, toMs: matchedSlot.toMs },
      };
    }
    const dateOption = context.dateOptions.find((opt) => opt.key === selectedDateKey);
    if (dateOption) {
      return {
        isBeforeFirstStored: hasStorageCutoff && dateOption.toMs <= firstStoredMs,
        hasPartialBeforeFirstStored: false,
        drillBounds: { fromMs: dateOption.fromMs, toMs: dateOption.toMs },
      };
    }
  }

  const latestSlot = slots.length > 0 ? slots[slots.length - 1] : null;
  const isBeforeFirstStored =
    hasStorageCutoff && slots.length > 0 && slots.every((slot) => slot.toMs <= firstStoredMs);
  const hasPartialBeforeFirstStored =
    hasStorageCutoff &&
    slots.some((slot) => slot.toMs <= firstStoredMs) &&
    slots.some((slot) => slot.toMs > firstStoredMs);

  return {
    isBeforeFirstStored,
    hasPartialBeforeFirstStored,
    drillBounds: latestSlot ? { fromMs: latestSlot.fromMs, toMs: latestSlot.toMs } : null,
  };
};

export const buildUsageHeatmapCellDateOptions = (
  context: UsageHeatmapRangeContext,
  selection: UsageHeatmapCellSelection | null
): UsageHeatmapDateOption[] => {
  if (!selection) return context.dateOptions;
  const sample = context.cellSamples[`${selection.weekday}-${selection.hour}`];
  if (!sample) return [];
  const dateKeys = new Set(sample.dateKeys);
  return context.dateOptions.filter((option) => dateKeys.has(option.key));
};

const EMPTY_PROVIDER_ROW_ID = 'provider:';

type ProviderIdentity = {
  id: string;
  label: string;
  filterProvider?: string;
};

const resolveProviderIdentity = (value: string | undefined): ProviderIdentity => {
  const trimmed = String(value ?? '').trim();
  if (!trimmed) {
    return {
      id: EMPTY_PROVIDER_ROW_ID,
      label: 'Unknown',
      filterProvider: undefined,
    };
  }
  const canonical = trimmed.toLowerCase();
  return {
    id: `provider:${canonical}`,
    label: trimmed,
    filterProvider: canonical,
  };
};

export const buildModelRows = (
  rows: MonitoringAnalyticsModelStat[] = [],
  summary?: UsageSummaryMetrics
): UsageRankRow[] => {
  const totalCost = summary?.estimatedCost ?? rows.reduce((sum, row) => sum + rowTotalCost(row), 0);
  const totalTokens =
    summary?.totalTokens ?? rows.reduce((sum, row) => sum + toNumber(row.total_tokens), 0);
  return rows
    .map((row) => ({
      id: row.model || '-',
      label: row.model || '-',
      model: row.model || '-',
      requestCount: toNumber(row.calls),
      successCount: toNumber(row.success_calls),
      failureCount: toNumber(row.failure_calls),
      successRate: toNumber(row.success_rate),
      totalTokens: toNumber(row.total_tokens),
      inputTokens: toNumber(row.input_tokens),
      outputTokens: toNumber(row.output_tokens),
      cachedTokens: toNumber(row.cached_tokens),
      cacheReadTokens: toNumber(row.cache_read_tokens),
      cacheCreationTokens: toNumber(row.cache_creation_tokens),
      cacheHitTokens: row.cache_hit_tokens,
      cacheHitInputTokens: row.cache_hit_input_tokens,
      cacheHitRate: row.cache_hit_rate,
      estimatedCost: rowTotalCost(row),
      averageLatencyMs: null,
      share:
        totalCost > 0
          ? rowTotalCost(row) / totalCost
          : totalTokens > 0
            ? toNumber(row.total_tokens) / totalTokens
            : 0,
    }))
    .sort(
      (left, right) =>
        right.estimatedCost - left.estimatedCost ||
        right.requestCount - left.requestCount ||
        left.label.localeCompare(right.label)
    );
};

const buildModelSpendRows = (
  rows:
    | NonNullable<MonitoringAnalyticsApiKeyStatRow['models']>
    | NonNullable<MonitoringAnalyticsCredentialStatRow['models']>
    | NonNullable<MonitoringAnalyticsProviderStatRow['models']>
    | undefined
): UsageRankRow[] =>
  (rows ?? []).map((row) => ({
    id: row.model || '-',
    label: row.model || '-',
    model: row.model || '-',
    requestCount: toNumber(row.calls),
    successCount: toNumber(row.success_calls),
    failureCount: toNumber(row.failure_calls),
    successRate:
      row.success_rate !== undefined
        ? toNumber(row.success_rate)
        : safeShare(toNumber(row.success_calls), toNumber(row.calls)),
    totalTokens: toNumber(row.total_tokens),
    inputTokens: toNumber(row.input_tokens),
    outputTokens: toNumber(row.output_tokens),
    cachedTokens: toNumber(row.cached_tokens),
    cacheReadTokens: toNumber(row.cache_read_tokens),
    cacheCreationTokens: toNumber(row.cache_creation_tokens),
    cacheHitTokens: row.cache_hit_tokens,
    cacheHitInputTokens: row.cache_hit_input_tokens,
    cacheHitRate: row.cache_hit_rate,
    estimatedCost: rowTotalCost(row),
    averageLatencyMs: null,
    lastSeenMs: row.last_seen_ms,
    share: 0,
  }));

const buildApiKeyContextRows = (
  rows: NonNullable<MonitoringAnalyticsApiKeyStatRow['contexts']> | undefined
): UsageApiKeyContextRow[] =>
  (rows ?? []).map((row) => ({
    id: row.id || '-',
    provider: row.auth_provider_snapshot,
    account: row.account_snapshot || row.auth_label_snapshot,
    authIndex: row.auth_index,
    source: row.source,
    sourceHash: row.source_hash,
    requestCount: toNumber(row.calls),
    successCount: toNumber(row.success_calls),
    failureCount: toNumber(row.failure_calls),
    successRate: toNumber(row.success_rate),
    failureRate:
      row.failure_rate === undefined
        ? safeShare(toNumber(row.failure_calls), toNumber(row.calls))
        : toNumber(row.failure_rate),
    totalTokens: toNumber(row.total_tokens),
    estimatedCost: toNumber(row.cost),
    averageLatencyMs: row.average_latency_ms ?? null,
    lastSeenMs: row.last_seen_ms,
  }));

export const buildApiKeyRows = (
  rows: MonitoringAnalyticsApiKeyStatRow[] = [],
  summary?: UsageSummaryMetrics,
  keyword = '',
  apiKeyDisplayMap?: UsageApiKeyDisplayMap
): UsageRankRow[] => {
  const normalizedKeyword = keyword.trim().toLowerCase();
  const totalCost = summary?.estimatedCost ?? rows.reduce((sum, row) => sum + rowTotalCost(row), 0);
  const totalTokens =
    summary?.totalTokens ?? rows.reduce((sum, row) => sum + toNumber(row.total_tokens), 0);
  return rows
    .filter((row) => {
      const hash = normalizeApiKeyHash(row.api_key_hash || row.id || '');
      const display = apiKeyDisplayMap?.get(hash);
      const label = resolveUsageApiKeyLabel(hash, apiKeyDisplayMap);
      if (!normalizedKeyword) return true;
      const haystack = [
        hash,
        label,
        display?.label,
        display?.masked,
        display?.maskedPreview,
        display?.apiKeyId,
        row.account_snapshot,
        row.auth_label_snapshot,
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      return haystack.includes(normalizedKeyword);
    })
    .map((row) => {
      const hash = normalizeApiKeyHash(row.api_key_hash || row.id || '');
      return {
        id: hash || row.id || '-',
        label: resolveUsageApiKeyLabel(hash, apiKeyDisplayMap),
        apiKeyHash: hash,
        apiKeyCopyValue: apiKeyDisplayMap?.get(hash)?.copyValue,
        provider: row.auth_provider_snapshot,
        authIndex: row.auth_indices?.[0],
        source: row.sources?.[0],
        sourceHash: row.source_hashes?.[0],
        account: row.account_snapshot || row.auth_label_snapshot,
        requestCount: toNumber(row.calls),
        successCount: toNumber(row.success_calls),
        failureCount: toNumber(row.failure_calls),
        successRate: toNumber(row.success_rate),
        totalTokens: toNumber(row.total_tokens),
        inputTokens: toNumber(row.input_tokens),
        outputTokens: toNumber(row.output_tokens),
        cachedTokens: toNumber(row.cached_tokens),
        cacheReadTokens: toNumber(row.cache_read_tokens),
        cacheCreationTokens: toNumber(row.cache_creation_tokens),
        estimatedCost: rowTotalCost(row),
        averageLatencyMs: row.average_latency_ms ?? null,
        lastSeenMs: row.last_seen_ms,
        share:
          totalCost > 0
            ? rowTotalCost(row) / totalCost
            : totalTokens > 0
              ? toNumber(row.total_tokens) / totalTokens
              : 0,
        contexts: buildApiKeyContextRows(row.contexts),
        models: buildModelSpendRows(row.models),
      };
    })
    .sort(
      (left, right) =>
        right.estimatedCost - left.estimatedCost ||
        right.requestCount - left.requestCount ||
        left.label.localeCompare(right.label)
    );
};

export const buildCredentialRows = (
  rows: MonitoringAnalyticsCredentialStatRow[] = [],
  summary?: UsageSummaryMetrics,
  credentialDisplayContext?: UsageCredentialDisplayContext
): UsageRankRow[] => {
  const totalCost = summary?.estimatedCost ?? rows.reduce((sum, row) => sum + rowTotalCost(row), 0);
  const totalTokens =
    summary?.totalTokens ?? rows.reduce((sum, row) => sum + toNumber(row.total_tokens), 0);
  return rows
    .map((row) => {
      const display = resolveUsageCredentialDisplay(row, credentialDisplayContext);
      const label = display.label;
      return {
        id: row.id || label,
        label,
        provider: display.provider || row.auth_provider_snapshot,
        authFile: row.auth_file_snapshot,
        authIndex: row.auth_index,
        source: row.source,
        sourceHash: row.source_hash,
        account: display.account || row.account_snapshot || row.auth_label_snapshot,
        projectId: projectIdForDisplay(row.auth_provider_snapshot, row.auth_project_id_snapshot),
        requestCount: toNumber(row.calls),
        successCount: toNumber(row.success_calls),
        failureCount: toNumber(row.failure_calls),
        successRate: toNumber(row.success_rate),
        totalTokens: toNumber(row.total_tokens),
        inputTokens: toNumber(row.input_tokens),
        outputTokens: toNumber(row.output_tokens),
        cachedTokens: toNumber(row.cached_tokens),
        cacheReadTokens: toNumber(row.cache_read_tokens),
        cacheCreationTokens: toNumber(row.cache_creation_tokens),
        estimatedCost: rowTotalCost(row),
        averageLatencyMs: row.average_latency_ms ?? null,
        lastSeenMs: row.last_seen_ms,
        share:
          totalCost > 0
            ? rowTotalCost(row) / totalCost
            : totalTokens > 0
              ? toNumber(row.total_tokens) / totalTokens
              : 0,
        models: buildModelSpendRows(row.models),
      };
    })
    .sort(
      (left, right) =>
        right.estimatedCost - left.estimatedCost ||
        right.requestCount - left.requestCount ||
        left.label.localeCompare(right.label)
    );
};

const mergeProviderModelRow = (modelMap: Map<string, UsageRankRow>, model: UsageRankRow) => {
  const key = model.model || model.label || '-';
  const existing = modelMap.get(key);
  if (!existing) {
    modelMap.set(key, { ...model, id: key, label: key, model: key });
    return;
  }
  const existingCacheTotals = getRowCacheHitTotals(existing);
  const modelCacheTotals = getRowCacheHitTotals(model);
  existing.requestCount += model.requestCount;
  existing.successCount += model.successCount;
  existing.failureCount += model.failureCount;
  existing.successRate = safeShare(existing.successCount, existing.requestCount);
  existing.totalTokens += model.totalTokens;
  existing.inputTokens += model.inputTokens;
  existing.outputTokens += model.outputTokens;
  existing.cachedTokens += model.cachedTokens;
  existing.cacheReadTokens += model.cacheReadTokens;
  existing.cacheCreationTokens += model.cacheCreationTokens;
  existing.cacheHitTokens = existingCacheTotals.hitTokens + modelCacheTotals.hitTokens;
  existing.cacheHitInputTokens = existingCacheTotals.inputTokens + modelCacheTotals.inputTokens;
  existing.cacheHitRate = calculateCacheHitRateFromTotals(
    existing.cacheHitTokens,
    existing.cacheHitInputTokens
  );
  existing.estimatedCost += model.estimatedCost;
  existing.lastSeenMs = Math.max(existing.lastSeenMs ?? 0, model.lastSeenMs ?? 0);
};

const buildProviderModelsFromEntities = (
  rows: UsageRankRow[]
): Map<string, Map<string, UsageRankRow>> => {
  const providerModels = new Map<string, Map<string, UsageRankRow>>();
  rows.forEach((row) => {
    const { id: providerId } = resolveProviderIdentity(row.provider);
    const models = row.models && row.models.length > 0 ? row.models : [];
    if (models.length === 0) return;
    let modelMap = providerModels.get(providerId);
    if (!modelMap) {
      modelMap = new Map<string, UsageRankRow>();
      providerModels.set(providerId, modelMap);
    }
    models.forEach((model) => mergeProviderModelRow(modelMap, model));
  });
  return providerModels;
};

type LatencyAccumulator = {
  weightedSum: number;
  weightedWeight: number;
  unweightedSum: number;
  unweightedCount: number;
};

const createLatencyAccumulator = (): LatencyAccumulator => ({
  weightedSum: 0,
  weightedWeight: 0,
  unweightedSum: 0,
  unweightedCount: 0,
});

const addLatencySample = (
  acc: LatencyAccumulator,
  averageLatencyMs: number | null | undefined,
  requestCount: number
) => {
  if (
    averageLatencyMs === null ||
    averageLatencyMs === undefined ||
    !Number.isFinite(averageLatencyMs)
  ) {
    return;
  }
  if (requestCount > 0) {
    acc.weightedSum += averageLatencyMs * requestCount;
    acc.weightedWeight += requestCount;
    return;
  }
  acc.unweightedSum += averageLatencyMs;
  acc.unweightedCount += 1;
};

const resolveAverageLatency = (acc: LatencyAccumulator): number | null => {
  if (acc.weightedWeight > 0) {
    return acc.weightedSum / acc.weightedWeight;
  }
  if (acc.unweightedCount > 0) {
    return acc.unweightedSum / acc.unweightedCount;
  }
  return null;
};

const createEmptyProviderRow = (identity: ProviderIdentity): UsageProviderRow => ({
  id: identity.id,
  label: identity.label,
  ...(identity.filterProvider ? { filterProvider: identity.filterProvider } : {}),
  requestCount: 0,
  successCount: 0,
  failureCount: 0,
  successRate: 0,
  cacheRate: 0,
  totalTokens: 0,
  estimatedCost: 0,
  averageLatencyMs: null,
  requestShare: 0,
  costShare: 0,
  tokenShare: 0,
  share: 0,
  models: [],
});

const finalizeProviderRows = (
  entries: Array<{
    row: UsageProviderRow;
    models: UsageRankRow[];
    cacheRate: number;
    averageLatencyMs: number | null;
  }>,
  summary?: UsageSummaryMetrics
): UsageProviderRow[] => {
  const totalRequests =
    summary?.requestCount ?? entries.reduce((sum, entry) => sum + entry.row.requestCount, 0);
  const totalCost =
    summary?.estimatedCost ?? entries.reduce((sum, entry) => sum + entry.row.estimatedCost, 0);
  const totalTokens =
    summary?.totalTokens ?? entries.reduce((sum, entry) => sum + entry.row.totalTokens, 0);

  return entries
    .map(({ row, models, cacheRate, averageLatencyMs }) => {
      const sortedModels = [...models].sort(
        (left, right) =>
          right.estimatedCost - left.estimatedCost ||
          right.requestCount - left.requestCount ||
          left.label.localeCompare(right.label)
      );
      const modelTotal = sortedModels.reduce((sum, model) => sum + model.totalTokens, 0);
      const requestShare = safeShare(row.requestCount, totalRequests);
      return {
        ...row,
        successRate: safeShare(row.successCount, row.requestCount),
        cacheRate,
        averageLatencyMs,
        requestShare,
        costShare: safeShare(row.estimatedCost, totalCost),
        tokenShare: safeShare(row.totalTokens, totalTokens),
        share: requestShare,
        models: sortedModels.map((model) => ({
          ...model,
          share: safeShare(model.totalTokens, modelTotal),
        })),
      };
    })
    .sort(
      (left, right) =>
        right.requestCount - left.requestCount ||
        right.estimatedCost - left.estimatedCost ||
        left.label.localeCompare(right.label) ||
        left.id.localeCompare(right.id)
    );
};

export const buildProviderRows = (
  rows: MonitoringAnalyticsChannelShareRow[] = [],
  _apiKeyRows: UsageRankRow[] = [],
  credentialRows: UsageRankRow[] = [],
  summary?: UsageSummaryMetrics,
  providerStats: MonitoringAnalyticsProviderStatRow[] = []
): UsageProviderRow[] => {
  if (providerStats.length > 0) {
    const grouped = new Map<
      string,
      {
        row: UsageProviderRow;
        modelMap: Map<string, UsageRankRow>;
        latency: LatencyAccumulator;
        cacheHitTokens: number;
        cacheHitInputTokens: number;
        hasCacheTokenTotals: boolean;
        fallbackRateWeightedSum: number;
        fallbackRateWeight: number;
      }
    >();

    providerStats.forEach((stat) => {
      const identity = resolveProviderIdentity(stat.provider);
      let acc = grouped.get(identity.id);
      if (!acc) {
        acc = {
          row: createEmptyProviderRow(identity),
          modelMap: new Map<string, UsageRankRow>(),
          latency: createLatencyAccumulator(),
          cacheHitTokens: 0,
          cacheHitInputTokens: 0,
          hasCacheTokenTotals: false,
          fallbackRateWeightedSum: 0,
          fallbackRateWeight: 0,
        };
        grouped.set(identity.id, acc);
      } else if (
        identity.filterProvider &&
        acc.row.label !== identity.filterProvider &&
        identity.label === identity.filterProvider
      ) {
        acc.row.label = identity.label;
      }
      const requestCount = toNumber(stat.calls);
      acc.row.requestCount += requestCount;
      acc.row.successCount += toNumber(stat.success_calls);
      acc.row.failureCount += toNumber(stat.failure_calls);
      acc.row.totalTokens += toNumber(stat.total_tokens);
      acc.row.estimatedCost += rowTotalCost(stat);
      const hasLatencySamples =
        typeof stat.latency_samples === 'number' && Number.isFinite(stat.latency_samples);
      if (!hasLatencySamples || stat.latency_samples! > 0) {
        addLatencySample(
          acc.latency,
          stat.average_latency_ms,
          hasLatencySamples ? stat.latency_samples! : requestCount
        );
      }
      const hasExplicitCacheTotals =
        typeof stat.cache_hit_tokens === 'number' &&
        Number.isFinite(stat.cache_hit_tokens) &&
        typeof stat.cache_hit_input_tokens === 'number' &&
        Number.isFinite(stat.cache_hit_input_tokens);
      if (hasExplicitCacheTotals) {
        acc.cacheHitTokens += stat.cache_hit_tokens ?? 0;
        acc.cacheHitInputTokens += stat.cache_hit_input_tokens ?? 0;
        acc.hasCacheTokenTotals = true;
      } else {
        const cacheTotals = getCacheHitTotals({
          inputTokens: stat.input_tokens,
          cachedTokens: stat.cached_tokens,
          cacheReadTokens: stat.cache_read_tokens,
          cacheCreationTokens: stat.cache_creation_tokens,
        });
        acc.cacheHitTokens += cacheTotals.hitTokens;
        acc.cacheHitInputTokens += cacheTotals.inputTokens;
        if (cacheTotals.inputTokens > 0) {
          acc.hasCacheTokenTotals = true;
        }
      }
      if (typeof stat.cache_hit_rate === 'number' && Number.isFinite(stat.cache_hit_rate)) {
        const weight = requestCount > 0 ? requestCount : 1;
        acc.fallbackRateWeightedSum += stat.cache_hit_rate * weight;
        acc.fallbackRateWeight += weight;
      }

      buildModelSpendRows(stat.models).forEach((model) =>
        mergeProviderModelRow(acc.modelMap, model)
      );
    });

    return finalizeProviderRows(
      [...grouped.values()].map((acc) => {
        const models = [...acc.modelMap.values()];
        const cacheRate =
          models.length > 0
            ? computeRowsCacheHitRate(models)
            : acc.hasCacheTokenTotals || acc.cacheHitInputTokens > 0
              ? calculateCacheHitRateFromTotals(acc.cacheHitTokens, acc.cacheHitInputTokens)
              : acc.fallbackRateWeight > 0
                ? acc.fallbackRateWeightedSum / acc.fallbackRateWeight
                : 0;
        return {
          row: acc.row,
          models,
          cacheRate,
          averageLatencyMs: resolveAverageLatency(acc.latency),
        };
      }),
      summary
    );
  }

  const providerModels = buildProviderModelsFromEntities(credentialRows);
  const grouped = new Map<string, { row: UsageProviderRow; latency: LatencyAccumulator }>();
  const fallbackRows = new Map<string, UsageRankRow[]>();
  rows.forEach((row) => {
    const identity = resolveProviderIdentity(row.auth_provider_snapshot);
    let acc = grouped.get(identity.id);
    if (!acc) {
      acc = {
        row: createEmptyProviderRow(identity),
        latency: createLatencyAccumulator(),
      };
      grouped.set(identity.id, acc);
    } else if (
      identity.filterProvider &&
      acc.row.label !== identity.filterProvider &&
      identity.label === identity.filterProvider
    ) {
      acc.row.label = identity.label;
    }
    const requestCount = toNumber(row.calls);
    acc.row.requestCount += requestCount;
    acc.row.successCount += toNumber(row.success);
    acc.row.failureCount += toNumber(row.failure);
    acc.row.totalTokens += toNumber(row.tokens);
    acc.row.estimatedCost += rowTotalCost(row);
    addLatencySample(acc.latency, row.average_latency_ms, requestCount);
  });

  if (grouped.size === 0) {
    credentialRows.forEach((row) => {
      const identity = resolveProviderIdentity(row.provider);
      let acc = grouped.get(identity.id);
      if (!acc) {
        acc = {
          row: createEmptyProviderRow(identity),
          latency: createLatencyAccumulator(),
        };
        grouped.set(identity.id, acc);
      } else if (
        identity.filterProvider &&
        acc.row.label !== identity.filterProvider &&
        identity.label === identity.filterProvider
      ) {
        acc.row.label = identity.label;
      }
      acc.row.requestCount += row.requestCount;
      acc.row.successCount += row.successCount;
      acc.row.failureCount += row.failureCount;
      acc.row.totalTokens += row.totalTokens;
      acc.row.estimatedCost += row.estimatedCost;
      addLatencySample(acc.latency, row.averageLatencyMs, row.requestCount);
      fallbackRows.set(identity.id, [...(fallbackRows.get(identity.id) ?? []), row]);
    });
  }

  return finalizeProviderRows(
    [...grouped.values()].map(({ row, latency }) => {
      const models = [...(providerModels.get(row.id)?.values() ?? [])];
      return {
        row,
        models,
        cacheRate:
          models.length > 0
            ? computeRowsCacheHitRate(models)
            : computeRowsCacheHitRate(fallbackRows.get(row.id) ?? []),
        averageLatencyMs: resolveAverageLatency(latency),
      };
    }),
    summary
  );
};

export const buildEntityTrendSeries = (
  rows: UsageRankRow[],
  timeline: UsageTimelinePoint[],
  metric: UsageTrendMetricKey,
  limit = 4,
  shareRows = rows
): UsageEntityTrendSeries[] => {
  const total = sumUsageRows(shareRows, metric);
  const colors = [
    lightDataPalette.blue,
    lightDataPalette.teal,
    lightDataPalette.amber,
    lightDataPalette.red,
    lightDataPalette.slate,
  ];
  return rows
    .filter((row) => usageRankMetricValue(row, metric) > 0)
    .slice(0, limit)
    .map((row, index) => {
      const share = safeShare(usageRankMetricValue(row, metric), total);
      return {
        id: row.id,
        label: row.label,
        color: colors[index % colors.length],
        points: timeline.map((point) => ({
          bucketMs: point.bucketMs,
          label: point.label,
          value: point[metric] * share,
        })),
      };
    });
};

const usageApiKeyTimelineMetricValue = (
  point: UsageApiKeyTimelinePoint,
  metric: UsageTrendMetricKey
) => {
  if (metric === 'estimatedCost') return point.estimatedCost;
  if (metric === 'totalTokens') return point.totalTokens;
  return point.requestCount;
};

export const buildApiKeyTrendSeries = (
  rows: UsageRankRow[],
  timeline: UsageTimelinePoint[],
  apiKeyTimeline: UsageApiKeyTimelinePoint[],
  metric: UsageTrendMetricKey,
  limit = 4
): UsageEntityTrendSeries[] => {
  const valuesByAPIKey = new Map<string, Map<number, UsageApiKeyTimelinePoint>>();
  apiKeyTimeline.forEach((point) => {
    if (!point.apiKeyHash) return;
    let valuesByBucket = valuesByAPIKey.get(point.apiKeyHash);
    if (!valuesByBucket) {
      valuesByBucket = new Map();
      valuesByAPIKey.set(point.apiKeyHash, valuesByBucket);
    }
    valuesByBucket.set(point.bucketMs, point);
  });
  const colors = [
    lightDataPalette.blue,
    lightDataPalette.teal,
    lightDataPalette.amber,
    lightDataPalette.red,
    lightDataPalette.slate,
  ];
  return rows
    .filter((row) => {
      const apiKeyHash = normalizeApiKeyHash(row.apiKeyHash || row.id);
      return apiKeyHash !== '' && usageRankMetricValue(row, metric) > 0;
    })
    .slice(0, limit)
    .map((row, index) => {
      const apiKeyHash = normalizeApiKeyHash(row.apiKeyHash || row.id);
      const valuesByBucket = valuesByAPIKey.get(apiKeyHash);
      return {
        id: apiKeyHash,
        label: row.label,
        color: colors[index % colors.length],
        points: timeline.map((timelinePoint) => {
          const value = valuesByBucket?.get(timelinePoint.bucketMs);
          return {
            bucketMs: timelinePoint.bucketMs,
            label: timelinePoint.label,
            value: value ? usageApiKeyTimelineMetricValue(value, metric) : 0,
          };
        }),
      };
    });
};

const usageCredentialTimelineMetricValue = (
  point: UsageCredentialTimelinePoint,
  metric: UsageTrendMetricKey
) => {
  if (metric === 'estimatedCost') return point.estimatedCost;
  if (metric === 'totalTokens') return point.totalTokens;
  return point.requestCount;
};

const usageTimelineMetricValue = (point: UsageTimelinePoint, metric: UsageTrendMetricKey) => {
  if (metric === 'estimatedCost') return point.estimatedCost;
  if (metric === 'totalTokens') return point.totalTokens;
  return point.requestCount;
};

export const buildSelectedApiKeyTrendSeries = (
  selectedApiKey: UsageRankRow | null,
  timeline: UsageTimelinePoint[],
  metric: UsageTrendMetricKey
): UsageEntityTrendSeries[] => {
  if (!selectedApiKey || timeline.length === 0) return [];

  return [
    {
      id: selectedApiKey.apiKeyHash || selectedApiKey.id,
      label: selectedApiKey.label,
      color: lightDataPalette.blue,
      points: timeline
        .slice()
        .sort((left, right) => left.bucketMs - right.bucketMs)
        .map((point) => ({
          bucketMs: point.bucketMs,
          label: point.label,
          value: usageTimelineMetricValue(point, metric),
        })),
    },
  ];
};

export const buildSelectedCredentialTrendSeries = (
  selectedCredential: UsageRankRow | null,
  credentialTimeline: UsageCredentialTimelinePoint[],
  metric: UsageTrendMetricKey
): UsageEntityTrendSeries[] => {
  if (!selectedCredential) return [];

  const points = credentialTimeline
    .filter((point) => point.id === selectedCredential.id)
    .sort((left, right) => left.bucketMs - right.bucketMs)
    .map((point) => ({
      bucketMs: point.bucketMs,
      label: point.bucketLabel,
      value: usageCredentialTimelineMetricValue(point, metric),
    }));

  if (points.length === 0) return [];

  return [
    {
      id: selectedCredential.id,
      label: selectedCredential.label,
      color: lightDataPalette.blue,
      points,
    },
  ];
};

export const computeRowCacheHitRate = (row: UsageRankRow): number =>
  row.models?.length
    ? computeRowsCacheHitRate(row.models)
    : computeCacheHitRate({
        modelName: row.model || row.label,
        inputTokens: row.inputTokens,
        cacheReadTokens: row.cacheReadTokens,
        cacheCreationTokens: row.cacheCreationTokens,
        cachedTokens: row.cachedTokens,
        cacheHitRate: row.cacheHitRate,
      });

export const computeRowAverageCostPerCall = (row: UsageRankRow): number =>
  row.requestCount > 0 ? row.estimatedCost / row.requestCount : 0;

export const buildModelKeyDistribution = (
  modelId: string,
  apiKeyRows: UsageRankRow[],
  limit = 4
): UsageModelKeyDistributionRow[] => {
  const entries = apiKeyRows
    .map((keyRow) => {
      const modelRow = keyRow.models?.find((model) => model.id === modelId);
      if (!modelRow || modelRow.totalTokens <= 0) return null;
      return { id: keyRow.id, label: keyRow.label, totalTokens: modelRow.totalTokens };
    })
    .filter((entry): entry is { id: string; label: string; totalTokens: number } => entry !== null)
    .sort((left, right) => right.totalTokens - left.totalTokens);
  const total = entries.reduce((sum, entry) => sum + entry.totalTokens, 0);
  return entries.slice(0, limit).map((entry) => ({
    ...entry,
    share: safeShare(entry.totalTokens, total),
  }));
};

export const buildKeyAnomalies = (
  rows: UsageRankRow[],
  options?: { pricingUnavailable?: boolean }
): UsageKeyAnomalyRow[] => {
  const pricingUnavailable = Boolean(options?.pricingUnavailable);
  const severityScore = { high: 3, medium: 2, low: 1 };
  return rows
    .filter((row) =>
      pricingUnavailable
        ? row.failureCount > 0 || row.successRate < 0.96
        : row.failureCount > 0 || row.share >= 0.2 || row.successRate < 0.96
    )
    .map((row) => {
      const failureRate = safeShare(row.failureCount, row.requestCount);
      const severity: UsageKeyAnomalyRow['severity'] = pricingUnavailable
        ? failureRate >= 0.08
          ? 'high'
          : failureRate >= 0.03
            ? 'medium'
            : 'low'
        : failureRate >= 0.08 || row.share >= 0.32
          ? 'high'
          : failureRate >= 0.03 || row.share >= 0.22
            ? 'medium'
            : 'low';
      const reasonKey =
        !pricingUnavailable && row.share >= 0.3
          ? 'usage_analytics.anomaly_reason_cost_spike'
          : failureRate >= 0.03
            ? 'usage_analytics.anomaly_reason_error_rate'
            : 'usage_analytics.anomaly_reason_usage_skew';
      return {
        id: row.id,
        label: row.label,
        severity,
        reasonKey,
        triggeredAtMs: row.lastSeenMs ?? null,
        row,
      };
    })
    .sort(
      (left, right) =>
        severityScore[right.severity] - severityScore[left.severity] ||
        (pricingUnavailable
          ? right.row.failureCount - left.row.failureCount ||
            right.row.totalTokens - left.row.totalTokens
          : right.row.estimatedCost - left.row.estimatedCost)
    );
};

const buildUsageHeatmapContributors = (
  contributors: MonitoringAnalyticsHeatmapContributor[] = [],
  apiKeyDisplayMap?: UsageApiKeyDisplayMap
): UsageHeatmapContributor[] =>
  contributors.map((contributor) => {
    const key = normalizeApiKeyHash(contributor.key || contributor.label || '');
    return {
      key: contributor.key || key,
      label: apiKeyDisplayMap
        ? resolveUsageApiKeyLabel(key, apiKeyDisplayMap, contributor.label)
        : contributor.label || contributor.key || '',
      requestCount: toNumber(contributor.calls),
      successCount: toNumber(contributor.success),
      failureCount: toNumber(contributor.failure),
      totalTokens: toNumber(contributor.tokens),
      estimatedCost: toNumber(contributor.cost),
      failureRate: toNumber(contributor.failure_rate),
      share: toNumber(contributor.share),
    };
  });

export interface BuildUsageHeatmapOptions {
  rangeContext?: UsageHeatmapRangeContext;
  firstStoredMs?: number | null;
}

export const buildUsageHeatmap = (
  points: MonitoringAnalyticsHeatmapPoint[] = [],
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  options?: BuildUsageHeatmapOptions
): UsageHeatmapPoint[] => {
  const rangeContext = options?.rangeContext;
  const firstStoredMs = options?.firstStoredMs;
  const mapped = points.map((point): UsageHeatmapPoint => {
    const weekday = toNumber(point.weekday);
    const hour = toNumber(point.hour);
    const requestCount = toNumber(point.calls);
    const pricedCalls =
      typeof point.priced_calls === 'number' && Number.isFinite(point.priced_calls)
        ? point.priced_calls
        : undefined;
    const cellKey = `${weekday}-${hour}`;
    const hasRangeSample = Boolean(rangeContext?.cellSamples[cellKey]?.sampleCount);
    const beforeStorage =
      rangeContext && requestCount === 0
        ? resolveHeatmapCellStorageAndBounds(rangeContext, { weekday, hour }, firstStoredMs)
            .isBeforeFirstStored
        : rangeContext
          ? false
          : undefined;
    return {
      weekday,
      hour,
      requestCount,
      successCount: toNumber(point.success),
      failureCount: toNumber(point.failure),
      totalTokens: toNumber(point.tokens),
      estimatedCost: toNumber(point.cost),
      failureRate: toNumber(point.failure_rate),
      ...(rangeContext ? { inRange: hasRangeSample } : {}),
      ...(beforeStorage !== undefined ? { beforeStorage } : {}),
      ...(pricedCalls !== undefined ? { pricedCalls } : {}),
      modelContributors: buildUsageHeatmapContributors(point.model_contributors),
      apiKeyContributors: buildUsageHeatmapContributors(point.api_key_contributors, apiKeyDisplayMap),
      providerContributors: buildUsageHeatmapContributors(point.provider_contributors),
    };
  });

  if (!rangeContext?.cellSamples) {
    return mapped;
  }

  const existingKeys = new Set(mapped.map((point) => `${point.weekday}-${point.hour}`));
  const result = [...mapped];
  for (const [cellKey, sample] of Object.entries(rangeContext.cellSamples)) {
    if (sample.sampleCount <= 0 || existingKeys.has(cellKey)) continue;
    const [weekdayRaw, hourRaw] = cellKey.split('-');
    const weekday = Number(weekdayRaw);
    const hour = Number(hourRaw);
    if (
      !Number.isInteger(weekday) ||
      weekday < 0 ||
      weekday >= 7 ||
      !Number.isInteger(hour) ||
      hour < 0 ||
      hour >= 24
    ) {
      continue;
    }
    const storage = resolveHeatmapCellStorageAndBounds(
      rangeContext,
      { weekday, hour },
      firstStoredMs
    );
    result.push({
      weekday,
      hour,
      requestCount: 0,
      successCount: 0,
      failureCount: 0,
      totalTokens: 0,
      estimatedCost: 0,
      failureRate: 0,
      inRange: true,
      beforeStorage: storage.isBeforeFirstStored,
      pricedCalls: 0,
      modelContributors: [],
      apiKeyContributors: [],
      providerContributors: [],
    });
  }
  return result.sort((left, right) => left.weekday - right.weekday || left.hour - right.hour);
};

export const buildUsageHeatmapChartData = (
  points: UsageHeatmapPoint[],
  metric: UsageHeatmapMetricKey = 'requestCount',
  scaleMode: UsageHeatmapScaleMode = 'absolute'
): UsageHeatmapChartDatum[] => {
  const validPoints = points.filter(isRenderableUsageHeatmapPoint);
  const groupedMax = new Map<string, number>();
  if (scaleMode !== 'absolute') {
    validPoints.forEach((point) => {
      const groupKey =
        scaleMode === 'byWeekday' ? `weekday-${point.weekday}` : `hour-${point.hour}`;
      groupedMax.set(
        groupKey,
        Math.max(groupedMax.get(groupKey) ?? 0, getUsageHeatmapMetricValue(point, metric))
      );
    });
  }

  return validPoints.map((point) => {
    const rawValue = getUsageHeatmapMetricValue(point, metric);
    const groupKey = scaleMode === 'byWeekday' ? `weekday-${point.weekday}` : `hour-${point.hour}`;
    const visualValue =
      scaleMode === 'absolute' ? rawValue : safeShare(rawValue, groupedMax.get(groupKey) ?? 0);
    return [
      point.hour,
      point.weekday,
      visualValue,
      point.requestCount,
      point.successCount,
      point.failureCount,
      point.totalTokens,
      point.estimatedCost,
      point.failureRate,
    ];
  });
};

export const buildUsageHeatmapCellDetail = (
  points: UsageHeatmapPoint[],
  selection: UsageHeatmapCellSelection | null,
  metric: UsageHeatmapMetricKey
): UsageHeatmapCellDetail | null => {
  if (!selection) return null;
  const renderablePoints = points.filter(isRenderableUsageHeatmapPoint);
  const point =
    renderablePoints.find(
      (item) => item.weekday === selection.weekday && item.hour === selection.hour
    ) ?? null;
  if (!point) return null;

  const trafficPoints = renderablePoints.filter(isValidUsageHeatmapPoint);
  const metricValue = getUsageHeatmapMetricValue(point, metric);
  const sameWeekday = trafficPoints.filter((item) => item.weekday === point.weekday);
  const sameHour = trafficPoints.filter((item) => item.hour === point.hour);
  const overallBaseline = heatmapBaseline(trafficPoints, metric);
  const weekdayBaseline = heatmapBaseline(sameWeekday, metric);
  const hourBaseline = heatmapBaseline(sameHour, metric);
  const ranked = [...trafficPoints].sort(
    (left, right) =>
      getUsageHeatmapMetricValue(right, metric) - getUsageHeatmapMetricValue(left, metric)
  );
  const rankIndex = ranked.findIndex(
    (item) => usageHeatmapPointId(item) === usageHeatmapPointId(point)
  );

  return {
    point,
    metricValue,
    overallBaseline,
    weekdayBaseline,
    hourBaseline,
    overallDelta: metricDelta(metricValue, overallBaseline),
    weekdayDelta: metricDelta(metricValue, weekdayBaseline),
    hourDelta: metricDelta(metricValue, hourBaseline),
    rank: rankIndex >= 0 ? rankIndex + 1 : 0,
    totalCells: trafficPoints.length,
  };
};

const buildHeatmapHighlightsForMetric = (
  points: UsageHeatmapPoint[],
  metric: UsageHeatmapMetricKey,
  limit = 3
): UsageHeatmapHighlight[] =>
  points
    .filter(isValidUsageHeatmapPoint)
    .filter(
      (point) =>
        metric !== 'failureRate' || point.requestCount >= USAGE_HEATMAP_FAILURE_MIN_REQUESTS
    )
    .sort(
      (left, right) =>
        getUsageHeatmapMetricValue(right, metric) - getUsageHeatmapMetricValue(left, metric)
    )
    .slice(0, limit)
    .map((point) => ({
      id: `${metric}-${usageHeatmapPointId(point)}`,
      point,
      metric,
      value: getUsageHeatmapMetricValue(point, metric),
    }));

export const buildUsageHeatmapHighlights = (
  points: UsageHeatmapPoint[] = []
): UsageHeatmapHighlights => ({
  requestPeaks: buildHeatmapHighlightsForMetric(points, 'requestCount'),
  costPeaks: buildHeatmapHighlightsForMetric(points, 'estimatedCost'),
  failureRisks: buildHeatmapHighlightsForMetric(points, 'failureRate'),
});

export const buildServerAnomalyPoints = (
  points: MonitoringAnalyticsAnomalyPoint[] = []
): UsageServerAnomaly[] =>
  points.map((point) => ({
    bucketMs: toNumber(point.bucket_ms),
    bucketEndMs: toNumber(point.bucket_end_ms),
    label: point.label || formatLocalBucketLabel(toNumber(point.bucket_ms), 'hour'),
    severity: point.severity,
    metricKeys: point.metric_keys ?? [],
    requestCount: toNumber(point.calls),
    totalTokens: toNumber(point.total_tokens),
    estimatedCost: toNumber(point.cost),
    failureRate: toNumber(point.failure_rate),
    requestChange: toNumber(point.request_change),
    costChange: toNumber(point.cost_change),
    tokensPerRequestChange: toNumber(point.tokens_per_request_change),
    cacheHitRateChange: toNumber(point.cache_hit_rate_change),
    failureRateChange: toNumber(point.failure_rate_change),
    latencyP95Change: toNumber(point.latency_p95_change),
  }));

export const summarizeAnomalies = (
  points: UsageServerAnomaly[],
  options: { minRequests?: number; limit?: number } = {}
): UsageServerAnomaly[] => {
  const minRequests = options.minRequests ?? 10;
  const limit = options.limit ?? 3;
  const severityScore: Record<string, number> = { high: 3, medium: 2, low: 1 };
  return [...points]
    .filter((point) => point.requestCount >= minRequests)
    .sort(
      (left, right) =>
        (severityScore[right.severity] ?? 0) - (severityScore[left.severity] ?? 0) ||
        right.estimatedCost - left.estimatedCost ||
        right.requestCount - left.requestCount
    )
    .slice(0, limit);
};

export const buildDrilldownPreview = (
  rows: MonitoringAnalyticsEventRow[] = [],
  modelRows: UsageRankRow[] = [],
  apiKeyDisplayMap?: UsageApiKeyDisplayMap
): UsageDrilldownEvent[] => {
  const modelCostPerToken = new Map(
    modelRows.map((row) => [
      row.model || row.label,
      row.totalTokens > 0 ? row.estimatedCost / row.totalTokens : 0,
    ])
  );
  return rows.map((row) => {
    const requestedModel = row.requested_model || row.model;
    const model =
      row.analytics_model || normalizeAnalyticsModel(requestedModel) || row.resolved_model || '-';
    const totalTokens = toNumber(row.total_tokens);
    const costPerToken = modelCostPerToken.get(model) ?? 0;
    return {
      requestId: row.request_id || '',
      eventHash: row.event_hash,
      timestampMs: toNumber(row.timestamp_ms),
      model,
      apiKeyHash: normalizeApiKeyHash(row.api_key_hash || ''),
      apiKeyLabel: resolveUsageApiKeyLabel(row.api_key_hash || '', apiKeyDisplayMap),
      source: row.source || '',
      authIndex: row.auth_index || '',
      provider: row.auth_provider_snapshot || row.source || '',
      endpoint: row.endpoint || row.path || '',
      totalTokens,
      estimatedCost: totalTokens * costPerToken,
      latencyMs: row.latency_ms ?? null,
      ttftMs: row.ttft_ms ?? null,
      failed: Boolean(row.failed),
      failStatusCode: row.fail_status_code ?? null,
      failSummary: row.fail_summary ?? '',
      headerErrorKind: row.header_error_kind ?? '',
      headerErrorCode: row.header_error_code ?? '',
      headerTraceId: row.header_trace_id ?? '',
      headerQuotaPlanType: row.header_quota_plan_type ?? '',
      headerQuotaUsedPercent: row.header_quota_used_percent ?? null,
      headerQuotaRecoverAtMs: row.header_quota_recover_at_ms ?? null,
    };
  });
};

export const adaptUsageAnalyticsData = (
  data: MonitoringAnalyticsResponse | null | undefined,
  granularity: UsageAnalyticsResolvedGranularity,
  keyword = '',
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  credentialDisplayContext?: UsageCredentialDisplayContext,
  timelineBounds?: UsageAnalyticsRangeBounds | null
) => {
  const summary = buildUsageSummary(data?.summary);
  const mappedTimeline = buildUsageTimeline(data?.timeline ?? [], granularity);
  const timeline = data
    ? fillUsageTimelineBuckets(mappedTimeline, timelineBounds, granularity)
    : mappedTimeline;
  const credentialTimeline = buildUsageCredentialTimeline(
    data?.credential_timeline ?? [],
    granularity,
    credentialDisplayContext
  );
  const modelRows = buildModelRows(data?.model_stats ?? [], summary);
  const apiKeyRows = buildApiKeyRows(data?.api_key_stats ?? [], summary, keyword, apiKeyDisplayMap);
  const credentialRows = buildCredentialRows(
    data?.credential_stats ?? [],
    summary,
    credentialDisplayContext
  );
  const providerRows = buildProviderRows(
    data?.channel_share ?? [],
    apiKeyRows,
    credentialRows,
    data?.summary ? summary : undefined,
    data?.provider_stats ?? []
  );
  return {
    coverage: data?.coverage,
    summary,
    summaryComparison: data?.summary_comparison,
    timeline,
    credentialTimeline,
    modelRows,
    apiKeyRows,
    credentialRows,
    providerRows,
    heatmap: buildUsageHeatmap(data?.heatmap ?? [], apiKeyDisplayMap),
    anomalyPoints: buildServerAnomalyPoints(data?.anomaly_points ?? []),
    drilldownPreview: buildDrilldownPreview(
      data?.drilldown_preview?.items ?? [],
      modelRows,
      apiKeyDisplayMap
    ),
    filterOptions: data?.filter_options,
  };
};

const percentChange = (current: number, previous: number) => {
  if (previous <= 0) return current > 0 ? 1 : 0;
  return (current - previous) / previous;
};

export const isPricingUnavailableCoverage = (
  coverage?: MonitoringAnalyticsCoverage | null
): boolean => Boolean(coverage?.pricing_unavailable);

export const isComparisonPricingUnavailableCoverage = (
  coverage?: MonitoringAnalyticsCoverage | null
): boolean => Boolean(coverage?.comparison_pricing_unavailable);

export const buildUsageSummaryDelta = (
  summary: UsageSummaryMetrics,
  comparison?: MonitoringAnalyticsSummaryComparison | null,
  pricingUnavailable = false
): UsageSummaryDelta => {
  if (!comparison) {
    return { hasComparison: false, requestCount: 0, totalTokens: 0, estimatedCost: 0 };
  }
  return {
    hasComparison: true,
    requestCount: percentChange(summary.requestCount, toNumber(comparison.total_calls)),
    totalTokens: percentChange(summary.totalTokens, toNumber(comparison.total_tokens)),
    estimatedCost: pricingUnavailable
      ? 0
      : percentChange(summary.estimatedCost, toNumber(comparison.total_cost)),
  };
};

export const anomalyMetricLabelKey = (key: string) => {
  switch (key) {
    case 'request_spike':
      return 'usage_analytics.anomaly_request_spike';
    case 'cost_spike':
      return 'usage_analytics.anomaly_cost_spike';
    case 'tokens_per_request_spike':
    case 'token_per_request_spike':
      return 'usage_analytics.anomaly_token_per_request_spike';
    case 'cache_hit_drop':
      return 'usage_analytics.anomaly_cache_hit_drop';
    case 'failure_rate_spike':
      return 'usage_analytics.anomaly_failure_rate_spike';
    case 'latency_spike':
      return 'usage_analytics.anomaly_latency_spike';
    default:
      return 'usage_analytics.anomaly_unknown';
  }
};

export const buildUsageAnomalyCauseKeys = (
  changes: Partial<
    Record<
      | UsageMetricKey
      | 'cacheCreationTokens'
      | 'cacheHitRate'
      | 'averageTokensPerRequest'
      | 'failureRate'
      | 'averageLatencyMs',
      number
    >
  >
) => {
  const causes: string[] = [];

  if (toNumber(changes.requestCount) > 1) {
    causes.push('usage_analytics.cause_request_spike');
  } else if (toNumber(changes.requestCount) < -0.5) {
    causes.push('usage_analytics.cause_request_drop');
  }

  if (toNumber(changes.estimatedCost) > 1) {
    causes.push('usage_analytics.cause_cost_spike');
  } else if (toNumber(changes.estimatedCost) < -0.5) {
    causes.push('usage_analytics.cause_cost_drop');
  }

  if (toNumber(changes.averageTokensPerRequest) > 0.5) {
    causes.push('usage_analytics.cause_token_per_request_spike');
  }

  if (toNumber(changes.cacheHitRate) < -0.2) {
    causes.push('usage_analytics.cause_cache_hit_drop');
  } else if (toNumber(changes.cachedTokens) > 0.5) {
    causes.push('usage_analytics.cause_cache_growth');
  }

  if (toNumber(changes.failureRate) > 0.2) {
    causes.push('usage_analytics.cause_failure_rate_spike');
  }

  if (toNumber(changes.averageLatencyMs) > 0.5) {
    causes.push('usage_analytics.cause_latency_spike');
  }

  if (causes.length === 0) {
    causes.push('usage_analytics.cause_no_clear_anomaly');
  }

  return causes.slice(0, 4);
};

export const analyzeUsageBucket = (
  timeline: UsageTimelinePoint[],
  bucketMs: number
): UsageAnomalyAnalysis | null => {
  const index = timeline.findIndex((point) => point.bucketMs === bucketMs);
  if (index < 0) return null;
  const point = timeline[index];
  const previousPoint = index > 0 ? timeline[index - 1] : null;
  const comparisonPoint =
    previousPoint && previousPoint.requestCount > 0 && point.requestCount > 0
      ? previousPoint
      : null;
  const changes = {
    requestCount: previousPoint ? percentChange(point.requestCount, previousPoint.requestCount) : 0,
    totalTokens: previousPoint ? percentChange(point.totalTokens, previousPoint.totalTokens) : 0,
    inputTokens: previousPoint ? percentChange(point.inputTokens, previousPoint.inputTokens) : 0,
    outputTokens: previousPoint ? percentChange(point.outputTokens, previousPoint.outputTokens) : 0,
    cachedTokens: previousPoint
      ? percentChange(getUsageCacheTokens(point), getUsageCacheTokens(previousPoint))
      : 0,
    cacheCreationTokens: previousPoint
      ? percentChange(point.cacheCreationTokens, previousPoint.cacheCreationTokens)
      : 0,
    estimatedCost: previousPoint
      ? percentChange(point.estimatedCost, previousPoint.estimatedCost)
      : 0,
    cacheHitRate: comparisonPoint ? point.cacheHitRate - comparisonPoint.cacheHitRate : 0,
    averageTokensPerRequest: comparisonPoint
      ? percentChange(point.averageTokensPerRequest, comparisonPoint.averageTokensPerRequest)
      : 0,
    failureRate: comparisonPoint ? point.failureRate - comparisonPoint.failureRate : 0,
    averageLatencyMs:
      comparisonPoint &&
      comparisonPoint.averageLatencyMs !== null &&
      point.averageLatencyMs !== null
        ? percentChange(point.averageLatencyMs, comparisonPoint.averageLatencyMs)
        : 0,
  };
  const anomalies: UsageAnomaly[] = [];
  if (changes.requestCount > 1) {
    anomalies.push({
      key: 'request_spike',
      labelKey: 'usage_analytics.anomaly_request_spike',
      delta: changes.requestCount,
    });
  }
  if (changes.estimatedCost > 1) {
    anomalies.push({
      key: 'cost_spike',
      labelKey: 'usage_analytics.anomaly_cost_spike',
      delta: changes.estimatedCost,
    });
  }
  if (changes.averageTokensPerRequest > 0.5) {
    anomalies.push({
      key: 'token_per_request_spike',
      labelKey: 'usage_analytics.anomaly_token_per_request_spike',
      delta: changes.averageTokensPerRequest,
    });
  }
  if (changes.cacheHitRate < -0.2) {
    anomalies.push({
      key: 'cache_hit_drop',
      labelKey: 'usage_analytics.anomaly_cache_hit_drop',
      delta: changes.cacheHitRate,
    });
  }
  if (changes.failureRate > 0.2) {
    anomalies.push({
      key: 'failure_rate_spike',
      labelKey: 'usage_analytics.anomaly_failure_rate_spike',
      delta: changes.failureRate,
    });
  }
  if (changes.averageLatencyMs > 0.5) {
    anomalies.push({
      key: 'latency_spike',
      labelKey: 'usage_analytics.anomaly_latency_spike',
      delta: changes.averageLatencyMs,
    });
  }
  return {
    point,
    previousPoint,
    anomalies,
    changes,
    causeKeys: buildUsageAnomalyCauseKeys(changes),
  };
};
