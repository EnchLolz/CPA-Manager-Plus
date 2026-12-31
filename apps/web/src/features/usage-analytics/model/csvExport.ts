import type {
  AnalyticsDistributionStats,
  AnalyticsTelemetryResponse,
} from '@/services/api/usageService';
import { UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { computeRowCacheHitRate } from './adapters';
import type { CubeEntityRow, CubeTrendResult } from './cubePivot';
import { maskApiKeyHash } from './filters';
import type {
  LegacyUsageAnalyticsTab,
  UsageAnalyticsTab,
  UsageHeatmapPoint,
  UsageProviderRow,
  UsageRankRow,
  UsageTimelinePoint,
} from './types';
import { resolveCanonicalAnalyticsTab } from './urlState';

export type CsvCellValue = string | number | boolean | null | undefined;

export type UsageAnalyticsCsvExport = {
  filename: string;
  content: string;
  rowCount: number;
};

export type UsageAnalyticsCsvExportInput = {
  activeTab: UsageAnalyticsTab | LegacyUsageAnalyticsTab;
  timeline: UsageTimelinePoint[];
  modelRows: UsageRankRow[];
  apiKeyRows: UsageRankRow[];
  credentialRows: UsageRankRow[];
  providerRows: UsageProviderRow[];
  heatmap: UsageHeatmapPoint[];
  cubeApiKeyRows?: CubeEntityRow[];
  cubeModelRows?: CubeEntityRow[];
  cubeProviderRows?: CubeEntityRow[];
  cubeCredentialRows?: CubeEntityRow[];
  cubeTrend?: CubeTrendResult | null;
  telemetry?: AnalyticsTelemetryResponse | null;
  insightsFocusDimension?: 'apiKeys' | 'models' | 'providers' | 'credentials';
  pricingUnavailable?: boolean;
  timeRange?: string;
};

// eslint-disable-next-line no-control-regex
const FORMULA_INJECTION_PATTERN = /^[\u0000-\u001F\u200B-\u200D\u2060\uFEFF\s]*[=+\-@|\t\r]/;

const formatRatePercent = (rate: number) =>
  `${((Number.isFinite(rate) ? rate : 0) * 100).toFixed(2)}%`;

const formatSharePercent = (share: number) =>
  `${((Number.isFinite(share) ? share : 0) * 100).toFixed(2)}%`;

const formatCostForCsv = (cost: number | null | undefined, pricingUnavailable: boolean) =>
  pricingUnavailable || cost === null || cost === undefined
    ? UNAVAILABLE_COST_DISPLAY
    : (Number.isFinite(cost) ? cost : 0).toFixed(6);

const formatOptionalDuration = (ms: number | null | undefined) =>
  ms !== null && ms !== undefined && Number.isFinite(ms) ? Math.round(ms) : '';

const formatOptionalDecimal = (val: number | null | undefined) =>
  val !== null && val !== undefined && Number.isFinite(val) ? val.toFixed(2) : '';

export const sanitizeCsvCell = (value: CsvCellValue): string => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'number') {
    return Number.isFinite(value) ? String(value) : '';
  }
  const text = String(value);
  if (!text) return '';
  return FORMULA_INJECTION_PATTERN.test(text) ? `'${text}` : text;
};

export const escapeCsvField = (value: CsvCellValue): string => {
  const safe = sanitizeCsvCell(value);
  if (/[",\r\n]/.test(safe)) {
    return `"${safe.replace(/"/g, '""')}"`;
  }
  return safe;
};

export const serializeCsvRows = (headers: string[], rows: CsvCellValue[][]): string => {
  const lines = [
    headers.map(escapeCsvField).join(','),
    ...rows.map((row) => row.map(escapeCsvField).join(',')),
  ];
  return `\uFEFF${lines.join('\r\n')}`;
};

export const buildCsvExportFilename = (
  activeTab: UsageAnalyticsTab | LegacyUsageAnalyticsTab,
  timeRange = 'today'
): string => {
  const canonicalTab = resolveCanonicalAnalyticsTab(activeTab);
  const safeRange =
    timeRange
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9_-]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'custom';
  return `usage-analytics-${canonicalTab}-${safeRange}.csv`;
};

const serializeTimelineCsv = (
  timeline: UsageTimelinePoint[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'bucket_start_ms',
    'time_label',
    'requests',
    'success_count',
    'failure_count',
    'success_rate',
    'input_tokens',
    'output_tokens',
    'cached_tokens',
    'total_tokens',
    'estimated_cost_usd',
    'avg_latency_ms',
    'p95_latency_ms',
    'p95_ttft_ms',
    'cache_hit_rate',
  ],
  rows: timeline.map((point) => [
    point.bucketMs,
    point.label,
    point.requestCount,
    point.successCount,
    point.failureCount,
    formatRatePercent(point.successRate),
    point.inputTokens,
    point.outputTokens,
    point.cachedTokens,
    point.totalTokens,
    formatCostForCsv(point.estimatedCost, pricingUnavailable),
    formatOptionalDuration(point.averageLatencyMs),
    formatOptionalDuration(point.p95LatencyMs),
    formatOptionalDuration(point.p95TtftMs),
    formatRatePercent(point.cacheHitRate),
  ]),
});

const serializeCubeTrendCsv = (
  cubeTrend: CubeTrendResult,
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => {
  const primarySeries = cubeTrend.series[0];
  if (!primarySeries || cubeTrend.buckets.length === 0) {
    return { headers: [], rows: [] };
  }
  return {
    headers: [
      'bucket_start_ms',
      'time_label',
      'series',
      'requests',
      'total_tokens',
      'estimated_cost_usd',
      'metric_value',
    ],
    rows: cubeTrend.series.flatMap((seriesItem) =>
      cubeTrend.buckets.map((bucketMs, idx) => [
        bucketMs,
        cubeTrend.bucketLabels[idx] ?? '',
        seriesItem.label,
        seriesItem.callsByBucket[idx] ?? 0,
        seriesItem.tokensByBucket[idx] ?? 0,
        formatCostForCsv(
          seriesItem.costByBucket[idx],
          pricingUnavailable || (seriesItem.pricedCallsByBucket?.[idx] ?? 0) === 0
        ),
        cubeTrend.metric === 'cost'
          ? formatCostForCsv(
              seriesItem.values[idx],
              pricingUnavailable || (seriesItem.pricedCallsByBucket?.[idx] ?? 0) === 0
            )
          : (seriesItem.values[idx] ?? ''),
      ])
    ),
  };
};

// Explicitly omit raw apiKeyCopyValue, request_id, user_agent, raw_prefixes, fail_body, and secrets.
const serializeCubeEntityCsv = (
  rows: CubeEntityRow[],
  dimension: 'apiKeys' | 'models' | 'providers' | 'credentials',
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => {
  if (dimension === 'apiKeys') {
    return {
      headers: [
        'api_key_label',
        'api_key_hash_masked',
        'requests',
        'success_count',
        'failure_count',
        'success_rate',
        'total_tokens',
        'cache_hit_rate',
        'reasoning_share',
        'estimated_cost_usd',
        'cost_per_call_usd',
        'avg_ttft_ms',
        'avg_latency_ms',
        'avg_stream_tps',
        'share',
      ],
      rows: rows.map((row) => [
        row.label,
        maskApiKeyHash(row.rawKey || row.id),
        row.calls,
        row.successCalls,
        row.failedCalls,
        formatRatePercent(row.successRate),
        row.totalTokens,
        formatRatePercent(row.cacheHitRate),
        formatRatePercent(row.reasoningShare),
        formatCostForCsv(row.costUsd, pricingUnavailable),
        formatCostForCsv(row.costPerCall, pricingUnavailable),
        formatOptionalDuration(row.avgTtftMs),
        formatOptionalDuration(row.avgLatencyMs),
        formatOptionalDecimal(row.avgStreamTps),
        formatSharePercent(row.share),
      ]),
    };
  }

  const labelColumn =
    dimension === 'models' ? 'model' : dimension === 'providers' ? 'provider' : 'credential';
  return {
    headers: [
      labelColumn,
      'requests',
      'success_count',
      'failure_count',
      'success_rate',
      'total_tokens',
      'cache_hit_rate',
      'reasoning_share',
      'estimated_cost_usd',
      'avg_ttft_ms',
      'avg_latency_ms',
      'share',
    ],
    rows: rows.map((row) => [
      row.label,
      row.calls,
      row.successCalls,
      row.failedCalls,
      formatRatePercent(row.successRate),
      row.totalTokens,
      formatRatePercent(row.cacheHitRate),
      formatRatePercent(row.reasoningShare),
      formatCostForCsv(row.costUsd, pricingUnavailable),
      formatOptionalDuration(row.avgTtftMs),
      formatOptionalDuration(row.avgLatencyMs),
      formatSharePercent(row.share),
    ]),
  };
};

const serializeProviderCsv = (
  providerRows: UsageProviderRow[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'provider',
    'requests',
    'success_count',
    'failure_count',
    'success_rate',
    'cache_hit_rate',
    'total_tokens',
    'estimated_cost_usd',
    'avg_latency_ms',
    'request_share',
    'cost_share',
  ],
  rows: providerRows.map((row) => [
    row.label,
    row.requestCount,
    row.successCount,
    row.failureCount,
    formatRatePercent(row.successRate),
    formatRatePercent(row.cacheRate),
    row.totalTokens,
    formatCostForCsv(row.estimatedCost, pricingUnavailable),
    formatOptionalDuration(row.averageLatencyMs),
    formatSharePercent(row.requestShare),
    formatSharePercent(row.costShare),
  ]),
});

const serializeModelCsv = (
  modelRows: UsageRankRow[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'model',
    'requests',
    'success_count',
    'failure_count',
    'success_rate',
    'input_tokens',
    'output_tokens',
    'cached_tokens',
    'total_tokens',
    'cache_hit_rate',
    'estimated_cost_usd',
    'share',
  ],
  rows: modelRows.map((row) => [
    row.label,
    row.requestCount,
    row.successCount,
    row.failureCount,
    formatRatePercent(row.successRate),
    row.inputTokens,
    row.outputTokens,
    row.cachedTokens,
    row.totalTokens,
    formatRatePercent(computeRowCacheHitRate(row)),
    formatCostForCsv(row.estimatedCost, pricingUnavailable),
    formatSharePercent(row.share),
  ]),
});

const serializeApiKeyCsv = (
  apiKeyRows: UsageRankRow[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'api_key_label',
    'api_key_hash_masked',
    'requests',
    'success_count',
    'failure_count',
    'success_rate',
    'total_tokens',
    'cache_hit_rate',
    'estimated_cost_usd',
    'avg_latency_ms',
    'share',
  ],
  rows: apiKeyRows.map((row) => [
    row.label,
    maskApiKeyHash(row.apiKeyHash || row.id),
    row.requestCount,
    row.successCount,
    row.failureCount,
    formatRatePercent(row.successRate),
    row.totalTokens,
    formatRatePercent(computeRowCacheHitRate(row)),
    formatCostForCsv(row.estimatedCost, pricingUnavailable),
    formatOptionalDuration(row.averageLatencyMs),
    formatSharePercent(row.share),
  ]),
});

const serializeCredentialCsv = (
  credentialRows: UsageRankRow[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'credential',
    'provider',
    'account',
    'project_id',
    'requests',
    'success_count',
    'failure_count',
    'success_rate',
    'total_tokens',
    'cache_hit_rate',
    'estimated_cost_usd',
    'avg_latency_ms',
    'share',
  ],
  rows: credentialRows.map((row) => [
    row.label,
    row.provider ?? '',
    row.account ?? '',
    row.projectId ?? '',
    row.requestCount,
    row.successCount,
    row.failureCount,
    formatRatePercent(row.successRate),
    row.totalTokens,
    formatRatePercent(computeRowCacheHitRate(row)),
    formatCostForCsv(row.estimatedCost, pricingUnavailable),
    formatOptionalDuration(row.averageLatencyMs),
    formatSharePercent(row.share),
  ]),
});

const serializeHeatmapCsv = (
  heatmap: UsageHeatmapPoint[],
  pricingUnavailable: boolean
): { headers: string[]; rows: CsvCellValue[][] } => ({
  headers: [
    'weekday',
    'hour',
    'requests',
    'success_count',
    'failure_count',
    'failure_rate',
    'total_tokens',
    'estimated_cost_usd',
  ],
  rows: heatmap
    .filter((point) => point.requestCount > 0)
    .map((point) => [
    point.weekday,
    point.hour,
    point.requestCount,
    point.successCount,
    point.failureCount,
    formatRatePercent(point.failureRate),
    point.totalTokens,
    formatCostForCsv(point.estimatedCost, pricingUnavailable),
  ]),
});
const formatTelemetryMsForCsv = (
  stats: AnalyticsDistributionStats,
  field: 'p50' | 'p95'
): CsvCellValue => {
  if (stats.samples === 0) return UNAVAILABLE_COST_DISPLAY;
  const val = stats[field];
  if (val === null || !Number.isFinite(val)) return UNAVAILABLE_COST_DISPLAY;
  return Math.round(val);
};

const formatTelemetryTpsForCsv = (
  stats: AnalyticsDistributionStats,
  field: 'p50' | 'p95'
): CsvCellValue => {
  if (stats.samples === 0) return UNAVAILABLE_COST_DISPLAY;
  const val = stats[field];
  if (val === null || !Number.isFinite(val)) return UNAVAILABLE_COST_DISPLAY;
  return val.toFixed(2);
};

const serializeTelemetryCsv = (
  telemetry: AnalyticsTelemetryResponse
): { headers: string[]; rows: CsvCellValue[][] } => {
  const useMatrix = telemetry.model_provider_matrix.length > 0;
  const sourceRows = useMatrix ? telemetry.model_provider_matrix : telemetry.by_dimension;
  const scopeLabel = useMatrix ? 'model_provider' : telemetry.dimension;

  return {
    headers: [
      'scope',
      'key',
      'provider',
      'calls',
      'failed_calls',
      'success_rate',
      'ttft_samples',
      'ttft_p50_ms',
      'ttft_p95_ms',
      'latency_samples',
      'latency_p50_ms',
      'latency_p95_ms',
      'tps_samples',
      'tps_p50',
      'tps_p95',
    ],
    rows: sourceRows.map((row) => [
      scopeLabel,
      row.key || UNAVAILABLE_COST_DISPLAY,
      row.secondary_key || UNAVAILABLE_COST_DISPLAY,
      row.calls,
      row.failed_calls,
      `${Number.isFinite(row.success_rate) ? row.success_rate.toFixed(2) : '0.00'}%`,
      row.ttft.samples,
      formatTelemetryMsForCsv(row.ttft, 'p50'),
      formatTelemetryMsForCsv(row.ttft, 'p95'),
      row.latency.samples,
      formatTelemetryMsForCsv(row.latency, 'p50'),
      formatTelemetryMsForCsv(row.latency, 'p95'),
      row.tps.samples,
      formatTelemetryTpsForCsv(row.tps, 'p50'),
      formatTelemetryTpsForCsv(row.tps, 'p95'),
    ]),
  };
};

export const buildUsageAnalyticsCsvExport = ({
  activeTab,
  timeline,
  modelRows,
  apiKeyRows,
  credentialRows,
  providerRows,
  heatmap,
  cubeApiKeyRows = [],
  cubeModelRows = [],
  cubeProviderRows = [],
  cubeCredentialRows = [],
  cubeTrend = null,
  telemetry = null,
  insightsFocusDimension = 'apiKeys',
  pricingUnavailable = false,
  timeRange,
}: UsageAnalyticsCsvExportInput): UsageAnalyticsCsvExport | null => {
  const canonicalTab = resolveCanonicalAnalyticsTab(activeTab);
  let table: { headers: string[]; rows: CsvCellValue[][] } = { headers: [], rows: [] };
  if (canonicalTab === 'insights') {
    if (insightsFocusDimension === 'models' && cubeModelRows.length > 0) {
      table = serializeCubeEntityCsv(cubeModelRows, 'models', pricingUnavailable);
    } else if (insightsFocusDimension === 'providers' && cubeProviderRows.length > 0) {
      table = serializeCubeEntityCsv(cubeProviderRows, 'providers', pricingUnavailable);
    } else if (insightsFocusDimension === 'credentials' && cubeCredentialRows.length > 0) {
      table = serializeCubeEntityCsv(cubeCredentialRows, 'credentials', pricingUnavailable);
    } else if (cubeApiKeyRows.length > 0) {
      table = serializeCubeEntityCsv(cubeApiKeyRows, 'apiKeys', pricingUnavailable);
    } else if (cubeModelRows.length > 0) {
      table = serializeCubeEntityCsv(cubeModelRows, 'models', pricingUnavailable);
    } else if (cubeProviderRows.length > 0) {
      table = serializeCubeEntityCsv(cubeProviderRows, 'providers', pricingUnavailable);
    } else if (apiKeyRows.length > 0) {
      table = serializeApiKeyCsv(apiKeyRows, pricingUnavailable);
    } else if (modelRows.length > 0) {
      table = serializeModelCsv(modelRows, pricingUnavailable);
    } else if (providerRows.length > 0) {
      table = serializeProviderCsv(providerRows, pricingUnavailable);
    } else if (credentialRows.length > 0) {
      table = serializeCredentialCsv(credentialRows, pricingUnavailable);
    } else {
      table = serializeTimelineCsv(timeline, pricingUnavailable);
    }
  } else if (canonicalTab === 'performance') {
    if (
      telemetry &&
      (telemetry.model_provider_matrix.length > 0 || telemetry.by_dimension.length > 0)
    ) {
      table = serializeTelemetryCsv(telemetry);
    } else if (cubeTrend && cubeTrend.buckets.length > 0 && cubeTrend.series.length > 0) {
      table = serializeCubeTrendCsv(cubeTrend, pricingUnavailable);
    } else {
      table = serializeTimelineCsv(timeline, pricingUnavailable);
    }
  } else {
    table = serializeHeatmapCsv(heatmap, pricingUnavailable);
  }

  if (table.rows.length === 0) {
    return null;
  }

  return {
    filename: buildCsvExportFilename(canonicalTab, timeRange),
    content: serializeCsvRows(table.headers, table.rows),
    rowCount: table.rows.length,
  };
};
