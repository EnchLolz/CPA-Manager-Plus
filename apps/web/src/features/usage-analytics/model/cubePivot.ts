import type {
  AnalyticsComparisonMetric,
  AnalyticsCubeComparison,
  AnalyticsCubeComparisonSeriesPoint,
  AnalyticsCubePricing,
  AnalyticsCubeResponse,
} from '@/services/api/usageService';
import { UNAVAILABLE_COST_DISPLAY, formatUsd } from '@/utils/usage';
import {
  formatLocalBucketLabel,
  getLocalBucketStartMs,
  getNextUsageBucketStartMs,
  getSelectableApiKeyHash,
  isActiveSelectValue,
  normalizeApiKeyHash,
  normalizeLowerSelectValue,
  resolveCredentialMetadata,
  resolveUsageApiKeyLabel,
} from './filters';
import type {
  UsageAnalyticsResolvedGranularity,
  UsageAnalyticsStatus,
  UsageApiKeyDisplayMap,
  UsageCredentialDisplayContext,
  UsageCubeGroupBy,
  UsageCubeMetricKey,
} from './types';

export const CUBE_COL = {
  BUCKET_MS: 0,
  MODEL_IDX: 1,
  PROVIDER_IDX: 2,
  API_KEY_IDX: 3,
  CREDENTIAL_IDX: 4,
  FAILED: 5,
  CALLS: 6,
  INPUT_TOKENS: 7,
  OUTPUT_TOKENS: 8,
  REASONING_TOKENS: 9,
  UNCACHED_INPUT_TOKENS: 10,
  CACHE_READ_TOKENS: 11,
  CACHE_CREATION_TOKENS: 12,
  REGULAR_OUTPUT_TOKENS: 13,
  TOTAL_TOKENS: 14,
  COST_USD: 15,
  PRICED_CALLS: 16,
  LATENCY_SUM_MS: 17,
  LATENCY_SAMPLES: 18,
  TTFT_SUM_MS: 19,
  TTFT_SAMPLES: 20,
  STREAM_CALLS: 21,
  STREAM_OUTPUT_TOKENS: 22,
  STREAM_DECODE_MS_SUM: 23,
} as const;

export const INVALID_API_KEY_SENTINEL = '__no_matching_api_key_id__';

export interface CubeInteractiveFilters {
  model?: string;
  provider?: string;
  apiKeyHash?: string;
  apiKeyHashes?: string[];
  credential?: string;
  status?: UsageAnalyticsStatus;
  searchQuery?: string;
}

export interface CubeHeadlineMetrics {
  calls: number;
  successCalls: number;
  failedCalls: number;
  successRate: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  reasoningTokens: number;
  costUsd: number | null;
  costUsdRaw: number;
  pricedCalls: number;
  pricedRatio: number;
  pricingUnavailable: boolean;
  isPartialPricing: boolean;
  historicalBandingPartial: boolean;
  avgLatencyMs: number | null;
  latencySamples: number;
  avgTtftMs: number | null;
  ttftSamples: number;
  avgStreamTps: number | null;
  streamCalls: number;
  comparisonAvailable: boolean;
  baselineMode: 'robust' | 'raw' | 'unavailable';
  comparisons: {
    costUsd: AnalyticsComparisonMetric;
    totalTokens: AnalyticsComparisonMetric;
    calls: AnalyticsComparisonMetric;
    avgLatencyMs: AnalyticsComparisonMetric;
  };
}

export type TokenAnatomySegmentKey =
  | 'cacheRead'
  | 'cacheWrite'
  | 'uncachedInput'
  | 'regularOutput'
  | 'reasoningOutput';

export interface TokenAnatomySegment {
  key: TokenAnatomySegmentKey;
  tokens: number;
  shareAll: number;
  shareNet: number;
}

export interface CubeTokenAnatomy {
  cacheRead: number;
  cacheWrite: number;
  uncachedInput: number;
  regularOutput: number;
  reasoningOutput: number;
  totalWithCache: number;
  netTokens: number;
  cacheHitRate: number;
  reasoningShare: number;
  segments: TokenAnatomySegment[];
}

export interface CubeTrendSeriesItem {
  id: string;
  label: string;
  filterValue: string;
  isOther: boolean;
  values: Array<number | null>;
  callsByBucket: number[];
  tokensByBucket: number[];
  costByBucket: Array<number | null>;
  pricedCallsByBucket: number[];
  totalValue: number;
}

export interface CubeTrendResult {
  buckets: number[];
  bucketLabels: string[];
  granularity: 'hour' | 'day' | 'week';
  metric: UsageCubeMetricKey;
  groupBy: UsageCubeGroupBy;
  series: CubeTrendSeriesItem[];
  comparisonValues: Array<number | null> | null;
}

export interface CubeEntityRelatedRow {
  id: string;
  label: string;
  calls: number;
  failedCalls: number;
  successRate: number;
  totalTokens: number;
  costUsd: number | null;
  avgLatencyMs: number | null;
  share: number;
}

export interface CubeEntityRow {
  id: string;
  dimension: 'model' | 'provider' | 'apiKey' | 'credential';
  rawKey: string;
  label: string;
  filterValue: string;
  canDrill: boolean;
  provider?: string;
  account?: string;
  authIndex?: string;
  authFile?: string;
  apiKeyCopyValue?: string;
  apiKeyId?: string;
  calls: number;
  successCalls: number;
  failedCalls: number;
  successRate: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  reasoningTokens: number;
  uncachedInputTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  regularOutputTokens: number;
  cacheHitRate: number;
  reasoningShare: number;
  costUsd: number | null;
  costUsdRaw: number;
  pricedCalls: number;
  costPerCall: number | null;
  avgLatencyMs: number | null;
  latencySamples: number;
  avgTtftMs: number | null;
  ttftSamples: number;
  avgStreamTps: number | null;
  streamCalls: number;
  share: number;
  requestShare: number;
  tokenShare: number;
  costShare: number;
  sparkline: number[];
  anatomy: CubeTokenAnatomy;
  relatedBreakdown: CubeEntityRelatedRow[];
}

export interface CubeEntityRankings {
  models: CubeEntityRow[];
  providers: CubeEntityRow[];
  apiKeys: CubeEntityRow[];
  credentials: CubeEntityRow[];
  hasPricedCalls: boolean;
}

export interface KeyModelCompositionCell {
  calls: number;
  failedCalls: number;
  successRate: number;
  totalTokens: number;
  costUsd: number | null;
  costUsdRaw: number;
  pricedCalls: number;
  avgLatencyMs: number | null;
  shareOfKey: number;
  costSharePct?: number;
  callsSharePct?: number;
  displaySharePct?: number;
  heatIntensity?: number;
}

export interface KeyModelCompositionResult {
  keys: Array<{
    keyId: string;
    label: string;
    rawKey: string;
    filterValue: string;
    totalCalls: number;
    totalTokens: number;
    totalCostUsd: number | null;
    totalCostUsdRaw: number;
    pricedCalls: number;
    isOther: boolean;
  }>;
  models: Array<{
    modelId: string;
    label: string;
    filterValue: string;
    isOther: boolean;
  }>;
  cells: Record<string, Record<string, KeyModelCompositionCell>>;
  series: Array<{
    modelId: string;
    label: string;
    isOther: boolean;
    values: number[];
  }>;
}

export type SankeyColumnIndex = 0 | 1 | 2;

export interface SankeyFlowNode {
  id: string;
  column: SankeyColumnIndex;
  dimension: 'apiKey' | 'model' | 'provider';
  label: string;
  rawKey: string;
  filterValue: string;
  isOther: boolean;
  value: number;
  calls: number;
  failedCalls: number;
  totalTokens: number;
  costUsd: number;
  share: number;
}

export interface SankeyFlowLink {
  id: string;
  sourceId: string;
  targetId: string;
  sourceLabel: string;
  targetLabel: string;
  value: number;
  calls: number;
  totalTokens: number;
  costUsd: number;
  share: number;
}

export interface SankeyFlowResult {
  flowMetric: 'cost' | 'tokens' | 'calls';
  totalValue: number;
  nodes: SankeyFlowNode[];
  links: SankeyFlowLink[];
}

export interface CubeFacetOption {
  value: string;
  label: string;
}

export interface CubeFacetOptions {
  models: CubeFacetOption[];
  providers: CubeFacetOption[];
  apiKeys: CubeFacetOption[];
  credentials: CubeFacetOption[];
}

const num = (row: number[], idx: number): number => {
  const val = row[idx];
  return typeof val === 'number' && Number.isFinite(val) ? val : 0;
};

const readDim = (arr: string[] | undefined, idx: number): string => {
  if (!arr || idx < 0 || idx >= arr.length) return '';
  return String(arr[idx] ?? '').trim();
};

const buildEmptyComparisonMetric = (current: number): AnalyticsComparisonMetric => ({
  current,
  previous: 0,
  baseline: 0,
  delta: 0,
  delta_pct: null,
  kind: 'unavailable',
});

export function formatPartialPricingPercent(
  pricedRequests: number,
  totalRequests: number
): string {
  if (
    !Number.isFinite(totalRequests) ||
    !Number.isFinite(pricedRequests) ||
    totalRequests <= 0 ||
    pricedRequests <= 0
  ) {
    return '0%';
  }
  if (pricedRequests >= totalRequests) {
    return '100%';
  }
  const pct = Math.min(99.9, Math.floor((pricedRequests / totalRequests) * 1000) / 10);
  return pct % 1 === 0 ? `${pct.toFixed(0)}%` : `${pct.toFixed(1)}%`;
}

export function formatUsageUsd(
  value: number | null | undefined,
  options?: { unitPrice?: boolean }
): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return UNAVAILABLE_COST_DISPLAY;
  }
  if (value === 0) {
    return '$0.00';
  }
  const abs = Math.abs(value);
  if (options?.unitPrice) {
    if (abs < 0.0001) {
      return value < 0 ? '-<$0.0001' : '<$0.0001';
    }
    if (abs < 0.01) {
      return formatUsd(value, 4);
    }
    return formatUsd(value, 2);
  }
  if (abs < 0.01) {
    return value < 0 ? '-<$0.01' : '<$0.01';
  }
  return formatUsd(value, 2);
}

export const hasActiveCubeDimensionFilters = (filters: CubeInteractiveFilters): boolean =>
  Boolean(
    isActiveSelectValue(filters.model) ||
      isActiveSelectValue(filters.provider) ||
      Boolean(getSelectableApiKeyHash(filters.apiKeyHash)) ||
      filters.apiKeyHash === INVALID_API_KEY_SENTINEL ||
      (Array.isArray(filters.apiKeyHashes) && filters.apiKeyHashes.length > 0) ||
      isActiveSelectValue(filters.credential) ||
      (filters.status && filters.status !== 'all') ||
      Boolean(filters.searchQuery?.trim())
  );

export { resolveCredentialMetadata };

export function filterCubeRows(
  cube: AnalyticsCubeResponse | null | undefined,
  activeFilters: CubeInteractiveFilters,
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  credentialDisplayContext?: UsageCredentialDisplayContext
): number[][] {
  if (!cube || !Array.isArray(cube.rows) || cube.rows.length === 0) {
    return [];
  }

  if (
    activeFilters.apiKeyHash === INVALID_API_KEY_SENTINEL ||
    activeFilters.apiKeyHashes?.includes(INVALID_API_KEY_SENTINEL)
  ) {
    return [];
  }

  const { dims } = cube;

  let allowedModels: Set<number> | null = null;
  if (isActiveSelectValue(activeFilters.model)) {
    const target = String(activeFilters.model).trim();
    allowedModels = new Set<number>();
    dims.models.forEach((value, idx) => {
      if (value.trim() === target) allowedModels!.add(idx);
    });
    if (allowedModels.size === 0) return [];
  }

  let allowedProviders: Set<number> | null = null;
  if (isActiveSelectValue(activeFilters.provider)) {
    const target = normalizeLowerSelectValue(String(activeFilters.provider));
    allowedProviders = new Set<number>();
    dims.providers.forEach((value, idx) => {
      if (value.trim().toLowerCase() === target) allowedProviders!.add(idx);
    });
    if (allowedProviders.size === 0) return [];
  }

  let allowedApiKeys: Set<number> | null = null;
  if (Array.isArray(activeFilters.apiKeyHashes) && activeFilters.apiKeyHashes.length > 0) {
    const hashSet = new Set(
      activeFilters.apiKeyHashes
        .map((item) => getSelectableApiKeyHash(item))
        .filter(Boolean)
    );
    if (hashSet.size === 0) return [];
    allowedApiKeys = new Set<number>();
    dims.api_keys.forEach((value, idx) => {
      if (hashSet.has(normalizeApiKeyHash(value))) allowedApiKeys!.add(idx);
    });
    if (allowedApiKeys.size === 0) return [];
  } else {
    const targetHash = getSelectableApiKeyHash(activeFilters.apiKeyHash);
    if (targetHash) {
      allowedApiKeys = new Set<number>();
      dims.api_keys.forEach((value, idx) => {
        if (normalizeApiKeyHash(value) === targetHash) allowedApiKeys!.add(idx);
      });
      if (allowedApiKeys.size === 0) return [];
    }
  }

  let allowedCredentials: Set<number> | null = null;
  if (isActiveSelectValue(activeFilters.credential)) {
    const target = String(activeFilters.credential).trim();
    allowedCredentials = new Set<number>();
    dims.credentials.forEach((value, idx) => {
      const resolved = resolveCredentialMetadata(value, credentialDisplayContext);
      if (value.trim() === target || resolved.label === target) {
        allowedCredentials!.add(idx);
      }
    });
    if (allowedCredentials.size === 0) return [];
  }

  const status = activeFilters.status ?? 'all';
  const query = activeFilters.searchQuery?.trim().toLowerCase() ?? '';
  const modelSearchCache = new Map<number, boolean>();
  const providerSearchCache = new Map<number, boolean>();
  const apiKeySearchCache = new Map<number, boolean>();
  const credSearchCache = new Map<number, boolean>();

  const matchesSearch = (row: number[]): boolean => {
    if (!query) return true;
    const mIdx = num(row, CUBE_COL.MODEL_IDX);
    if (mIdx >= 0) {
      let ok = modelSearchCache.get(mIdx);
      if (ok === undefined) {
        ok = readDim(dims.models, mIdx).toLowerCase().includes(query);
        modelSearchCache.set(mIdx, ok);
      }
      if (ok) return true;
    }
    const pIdx = num(row, CUBE_COL.PROVIDER_IDX);
    if (pIdx >= 0) {
      let ok = providerSearchCache.get(pIdx);
      if (ok === undefined) {
        ok = readDim(dims.providers, pIdx).toLowerCase().includes(query);
        providerSearchCache.set(pIdx, ok);
      }
      if (ok) return true;
    }
    const kIdx = num(row, CUBE_COL.API_KEY_IDX);
    if (kIdx >= 0) {
      let ok = apiKeySearchCache.get(kIdx);
      if (ok === undefined) {
        const raw = readDim(dims.api_keys, kIdx);
        const label = resolveUsageApiKeyLabel(raw, apiKeyDisplayMap);
        ok = raw.toLowerCase().includes(query) || label.toLowerCase().includes(query);
        apiKeySearchCache.set(kIdx, ok);
      }
      if (ok) return true;
    }
    const cIdx = num(row, CUBE_COL.CREDENTIAL_IDX);
    if (cIdx >= 0) {
      let ok = credSearchCache.get(cIdx);
      if (ok === undefined) {
        const raw = readDim(dims.credentials, cIdx);
        const resolved = resolveCredentialMetadata(raw, credentialDisplayContext);
        ok =
          raw.toLowerCase().includes(query) ||
          resolved.label.toLowerCase().includes(query) ||
          (resolved.account?.toLowerCase().includes(query) ?? false);
        credSearchCache.set(cIdx, ok);
      }
      if (ok) return true;
    }
    return false;
  };

  return cube.rows.filter((row) => {
    if (allowedModels && !allowedModels.has(num(row, CUBE_COL.MODEL_IDX))) return false;
    if (allowedProviders && !allowedProviders.has(num(row, CUBE_COL.PROVIDER_IDX))) return false;
    if (allowedApiKeys && !allowedApiKeys.has(num(row, CUBE_COL.API_KEY_IDX))) return false;
    if (allowedCredentials && !allowedCredentials.has(num(row, CUBE_COL.CREDENTIAL_IDX))) {
      return false;
    }
    if (status === 'success' && num(row, CUBE_COL.FAILED) !== 0) return false;
    if (status === 'failed' && num(row, CUBE_COL.FAILED) === 0) return false;
    if (query && !matchesSearch(row)) return false;
    return true;
  });
}

export function computeHeadlineMetrics(
  rows: number[][],
  pricing: AnalyticsCubePricing | null | undefined,
  comparison: AnalyticsCubeComparison | null | undefined,
  isFiltered: boolean
): CubeHeadlineMetrics {
  let calls = 0;
  let failedCalls = 0;
  let totalTokens = 0;
  let inputTokens = 0;
  let outputTokens = 0;
  let reasoningTokens = 0;
  let costUsdRaw = 0;
  let pricedCalls = 0;
  let latencySumMs = 0;
  let latencySamples = 0;
  let ttftSumMs = 0;
  let ttftSamples = 0;
  let streamCalls = 0;
  let streamOutputTokens = 0;
  let streamDecodeMsSum = 0;

  for (const row of rows) {
    const rowCalls = num(row, CUBE_COL.CALLS);
    calls += rowCalls;
    if (num(row, CUBE_COL.FAILED) !== 0) {
      failedCalls += rowCalls;
    }
    inputTokens += num(row, CUBE_COL.INPUT_TOKENS);
    outputTokens += num(row, CUBE_COL.OUTPUT_TOKENS);
    reasoningTokens += num(row, CUBE_COL.REASONING_TOKENS);
    totalTokens += num(row, CUBE_COL.TOTAL_TOKENS);
    costUsdRaw += num(row, CUBE_COL.COST_USD);
    pricedCalls += num(row, CUBE_COL.PRICED_CALLS);
    latencySumMs += num(row, CUBE_COL.LATENCY_SUM_MS);
    latencySamples += num(row, CUBE_COL.LATENCY_SAMPLES);
    ttftSumMs += num(row, CUBE_COL.TTFT_SUM_MS);
    ttftSamples += num(row, CUBE_COL.TTFT_SAMPLES);
    streamCalls += num(row, CUBE_COL.STREAM_CALLS);
    streamOutputTokens += num(row, CUBE_COL.STREAM_OUTPUT_TOKENS);
    streamDecodeMsSum += num(row, CUBE_COL.STREAM_DECODE_MS_SUM);
  }

  const successCalls = Math.max(0, calls - failedCalls);
  const successRate = calls > 0 ? successCalls / calls : 0;
  const pricingUnavailable = Boolean(pricing?.pricing_unavailable);
  const costUsd = pricingUnavailable || pricedCalls === 0 ? null : costUsdRaw;
  const pricedRatio = pricingUnavailable
    ? 0
    : !isFiltered && pricing
      ? Math.min(1, Math.max(0, pricing.priced_ratio))
      : calls > 0
        ? Math.min(1, Math.max(0, pricedCalls / calls))
        : 0;
  const isPartialPricing = costUsd !== null && pricedRatio > 0 && pricedRatio < 1;
  const avgLatencyMs = latencySamples > 0 ? latencySumMs / latencySamples : null;
  const avgTtftMs = ttftSamples > 0 ? ttftSumMs / ttftSamples : null;
  const avgStreamTps = streamDecodeMsSum > 0 ? (streamOutputTokens * 1000) / streamDecodeMsSum : null;

  const comparisonAvailable =
    !isFiltered && Boolean(comparison) && comparison?.baseline_mode !== 'unavailable';

  const comparisons = comparisonAvailable && comparison
    ? {
        costUsd:
          pricingUnavailable ||
          comparison.pricing?.pricing_unavailable ||
          ((comparison.pricing?.total_requests ?? 0) > 0 &&
            (comparison.pricing?.priced_requests ?? 0) === 0) ||
          pricedCalls === 0
            ? { ...comparison.metrics.cost_usd, kind: 'unavailable' as const }
            : comparison.metrics.cost_usd,
        totalTokens: comparison.metrics.total_tokens,
        calls: comparison.metrics.calls,
        avgLatencyMs: comparison.metrics.avg_latency_ms,
      }
    : {
        costUsd: buildEmptyComparisonMetric(costUsdRaw),
        totalTokens: buildEmptyComparisonMetric(totalTokens),
        calls: buildEmptyComparisonMetric(calls),
        avgLatencyMs: buildEmptyComparisonMetric(avgLatencyMs ?? 0),
      };

  return {
    calls,
    successCalls,
    failedCalls,
    successRate,
    totalTokens,
    inputTokens,
    outputTokens,
    reasoningTokens,
    costUsd,
    costUsdRaw,
    pricedCalls,
    pricedRatio,
    pricingUnavailable,
    isPartialPricing,
    historicalBandingPartial: Boolean(pricing?.historical_banding_partial),
    avgLatencyMs,
    latencySamples,
    avgTtftMs,
    ttftSamples,
    avgStreamTps,
    streamCalls,
    comparisonAvailable,
    baselineMode: comparisonAvailable && comparison ? comparison.baseline_mode : 'unavailable',
    comparisons,
  };
}

export function computeTokenAnatomy(rows: number[][]): CubeTokenAnatomy {
  let cacheRead = 0;
  let cacheWrite = 0;
  let uncachedInput = 0;
  let regularOutput = 0;
  let reasoningOutput = 0;

  for (const row of rows) {
    uncachedInput += num(row, CUBE_COL.UNCACHED_INPUT_TOKENS);
    cacheRead += num(row, CUBE_COL.CACHE_READ_TOKENS);
    cacheWrite += num(row, CUBE_COL.CACHE_CREATION_TOKENS);
    regularOutput += num(row, CUBE_COL.REGULAR_OUTPUT_TOKENS);
    reasoningOutput += num(row, CUBE_COL.REASONING_TOKENS);
  }

  const totalWithCache =
    cacheRead + cacheWrite + uncachedInput + regularOutput + reasoningOutput;
  const netTokens = Math.max(0, totalWithCache - cacheRead);
  const inputDenom = cacheRead + uncachedInput + cacheWrite;
  const cacheHitRate = inputDenom > 0 ? cacheRead / inputDenom : 0;
  const outputDenom = regularOutput + reasoningOutput;
  const reasoningShare = outputDenom > 0 ? reasoningOutput / outputDenom : 0;

  const segments: TokenAnatomySegment[] = [
    {
      key: 'cacheRead',
      tokens: cacheRead,
      shareAll: totalWithCache > 0 ? cacheRead / totalWithCache : 0,
      shareNet: 0,
    },
    {
      key: 'cacheWrite',
      tokens: cacheWrite,
      shareAll: totalWithCache > 0 ? cacheWrite / totalWithCache : 0,
      shareNet: netTokens > 0 ? cacheWrite / netTokens : 0,
    },
    {
      key: 'uncachedInput',
      tokens: uncachedInput,
      shareAll: totalWithCache > 0 ? uncachedInput / totalWithCache : 0,
      shareNet: netTokens > 0 ? uncachedInput / netTokens : 0,
    },
    {
      key: 'regularOutput',
      tokens: regularOutput,
      shareAll: totalWithCache > 0 ? regularOutput / totalWithCache : 0,
      shareNet: netTokens > 0 ? regularOutput / netTokens : 0,
    },
    {
      key: 'reasoningOutput',
      tokens: reasoningOutput,
      shareAll: totalWithCache > 0 ? reasoningOutput / totalWithCache : 0,
      shareNet: netTokens > 0 ? reasoningOutput / netTokens : 0,
    },
  ];

  return {
    cacheRead,
    cacheWrite,
    uncachedInput,
    regularOutput,
    reasoningOutput,
    totalWithCache,
    netTokens,
    cacheHitRate,
    reasoningShare,
    segments,
  };
}

export interface ComputeTrendSeriesOptions {
  granularity?: 'hour' | 'day' | 'week';
  windowFromMs?: number;
  windowToMs?: number;
  timezone?: string;
  isFiltered?: boolean;
  apiKeyDisplayMap?: UsageApiKeyDisplayMap;
  credentialDisplayContext?: UsageCredentialDisplayContext;
  totalLabel?: string;
  otherLabel?: string;
}

type TrendBucketAccumulator = {
  calls: number;
  tokens: number;
  costUsd: number;
  pricedCalls: number;
  latencySumMs: number;
  latencySamples: number;
};

const TREND_WEEKDAY_BY_SHORT: Record<string, number> = {
  Sun: 0,
  Mon: 1,
  Tue: 2,
  Wed: 3,
  Thu: 4,
  Fri: 5,
  Sat: 6,
};

const normalizeTrendTimeZone = (timeZone?: string): string => {
  const candidate =
    String(timeZone ?? '').trim() ||
    (typeof Intl !== 'undefined' ? Intl.DateTimeFormat().resolvedOptions().timeZone : '') ||
    'UTC';
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: candidate }).format(new Date(0));
    return candidate;
  } catch {
    return 'UTC';
  }
};

const createZonedPartsFormatter = (timeZone: string) =>
  new Intl.DateTimeFormat('en-US', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    weekday: 'short',
    hourCycle: 'h23',
  });

const getZonedDateParts = (utcMs: number, formatter: Intl.DateTimeFormat) => {
  if (!Number.isFinite(utcMs) || Math.abs(utcMs) > 8.64e15) return null;
  try {
    const parts = formatter.formatToParts(new Date(utcMs));
    const read = (type: Intl.DateTimeFormatPartTypes) =>
      parts.find((part) => part.type === type)?.value ?? '';
    const year = Number(read('year'));
    const month = Number(read('month'));
    const day = Number(read('day'));
    const rawHour = Number(read('hour'));
    const hour = rawHour === 24 ? 0 : rawHour;
    const minute = Number(read('minute'));
    const second = Number(read('second'));
    const weekday = TREND_WEEKDAY_BY_SHORT[read('weekday')];
    if (
      !Number.isInteger(year) ||
      !Number.isInteger(month) ||
      !Number.isInteger(day) ||
      !Number.isInteger(hour) ||
      !Number.isInteger(minute) ||
      !Number.isInteger(second) ||
      !Number.isInteger(weekday)
    ) {
      return null;
    }
    return { year, month, day, hour, minute, second, weekday };
  } catch {
    return null;
  }
};

const addCalendarDays = (year: number, month: number, day: number, deltaDays: number) => {
  const shifted = new Date(Date.UTC(year, month - 1, day + deltaDays));
  return {
    year: shifted.getUTCFullYear(),
    month: shifted.getUTCMonth() + 1,
    day: shifted.getUTCDate(),
  };
};

const zonedMidnightToUtcMs = (
  year: number,
  month: number,
  day: number,
  formatter: Intl.DateTimeFormat
): number => {
  const targetUtc = Date.UTC(year, month - 1, day, 0, 0, 0);
  let guess = targetUtc;
  for (let attempt = 0; attempt < 4; attempt += 1) {
    const parts = getZonedDateParts(guess, formatter);
    if (!parts) break;
    const renderedUtc = Date.UTC(
      parts.year,
      parts.month - 1,
      parts.day,
      parts.hour,
      parts.minute,
      parts.second
    );
    const diff = targetUtc - renderedUtc;
    if (diff === 0) return guess;
    guess += diff;
  }
  return guess;
};

const formatTrendBucketLabel = (
  bucketMs: number,
  granularity: 'hour' | 'day' | 'week',
  zonedFormatter: Intl.DateTimeFormat | null
): string => {
  const resolved: UsageAnalyticsResolvedGranularity = granularity === 'hour' ? 'hour' : 'day';
  if (zonedFormatter) {
    const parts = getZonedDateParts(bucketMs, zonedFormatter);
    if (parts) {
      const mm = String(parts.month).padStart(2, '0');
      const dd = String(parts.day).padStart(2, '0');
      if (resolved === 'day') return `${mm}/${dd}`;
      const hh = String(parts.hour).padStart(2, '0');
      return `${mm}/${dd} ${hh}:00`;
    }
  }
  return formatLocalBucketLabel(bucketMs, resolved);
};

export function computeTrendSeries(
  rows: number[][],
  dims: AnalyticsCubeResponse['dims'],
  metric: UsageCubeMetricKey,
  groupBy: UsageCubeGroupBy,
  topN = 6,
  comparisonSeries?: AnalyticsCubeComparisonSeriesPoint[] | null,
  options: ComputeTrendSeriesOptions = {}
): CubeTrendResult {
  const granularity = options.granularity ?? 'hour';
  const totalLabel = options.totalLabel ?? 'Total';
  const otherLabel = options.otherLabel ?? 'Other';
  const explicitTimeZone = options.timezone?.trim() ? normalizeTrendTimeZone(options.timezone) : null;
  const zonedPartsFormatter =
    granularity === 'week' || explicitTimeZone
      ? createZonedPartsFormatter(explicitTimeZone ?? normalizeTrendTimeZone())
      : null;

  const bucketSet = new Set<number>();
  for (const row of rows) {
    bucketSet.add(num(row, CUBE_COL.BUCKET_MS));
  }

  if (
    typeof options.windowFromMs === 'number' &&
    typeof options.windowToMs === 'number' &&
    Number.isFinite(options.windowFromMs) &&
    Number.isFinite(options.windowToMs) &&
    options.windowFromMs < options.windowToMs
  ) {
    if (granularity === 'week' && zonedPartsFormatter) {
      const startParts = getZonedDateParts(options.windowFromMs, zonedPartsFormatter);
      if (startParts) {
        const isoMondayOffset = (startParts.weekday + 6) % 7;
        let weekDate = addCalendarDays(
          startParts.year,
          startParts.month,
          startParts.day,
          -isoMondayOffset
        );
        let cursor = zonedMidnightToUtcMs(
          weekDate.year,
          weekDate.month,
          weekDate.day,
          zonedPartsFormatter
        );
        for (let guard = 0; cursor < options.windowToMs && guard < 1000; guard += 1) {
          bucketSet.add(cursor);
          weekDate = addCalendarDays(weekDate.year, weekDate.month, weekDate.day, 7);
          const nextCursor = zonedMidnightToUtcMs(
            weekDate.year,
            weekDate.month,
            weekDate.day,
            zonedPartsFormatter
          );
          if (!Number.isFinite(nextCursor) || nextCursor <= cursor) break;
          cursor = nextCursor;
        }
      }
    } else if (granularity === 'day' && explicitTimeZone && zonedPartsFormatter) {
      const startParts = getZonedDateParts(options.windowFromMs, zonedPartsFormatter);
      if (startParts) {
        let dayDate = { year: startParts.year, month: startParts.month, day: startParts.day };
        let cursor = zonedMidnightToUtcMs(
          dayDate.year,
          dayDate.month,
          dayDate.day,
          zonedPartsFormatter
        );
        for (let guard = 0; cursor < options.windowToMs && guard < 1200; guard += 1) {
          bucketSet.add(cursor);
          dayDate = addCalendarDays(dayDate.year, dayDate.month, dayDate.day, 1);
          const nextCursor = zonedMidnightToUtcMs(
            dayDate.year,
            dayDate.month,
            dayDate.day,
            zonedPartsFormatter
          );
          if (!Number.isFinite(nextCursor) || nextCursor <= cursor) break;
          cursor = nextCursor;
        }
      }
    } else {
      const resolvedGranularity: UsageAnalyticsResolvedGranularity =
        granularity === 'day' ? 'day' : 'hour';
      const firstBucket = getLocalBucketStartMs(options.windowFromMs, resolvedGranularity);
      for (
        let cursor = firstBucket, guard = 0;
        cursor < options.windowToMs && guard < 1200;
        cursor = getNextUsageBucketStartMs(cursor, resolvedGranularity), guard += 1
      ) {
        bucketSet.add(cursor);
      }
    }
  }

  const buckets = Array.from(bucketSet).sort((left, right) => left - right);
  const bucketLabels = buckets.map((ms) =>
    formatTrendBucketLabel(ms, granularity, explicitTimeZone ? zonedPartsFormatter : null)
  );

  const groupMeta = new Map<
    string,
    {
      id: string;
      label: string;
      filterValue: string;
      rankTotal: number;
      latencySumMs: number;
      latencySamples: number;
      byBucket: Map<number, TrendBucketAccumulator>;
    }
  >();

  const resolveGroup = (
    row: number[]
  ): { id: string; label: string; filterValue: string } => {
    if (groupBy === 'total') {
      return { id: 'total', label: totalLabel, filterValue: '' };
    }
    if (groupBy === 'model') {
      const raw = readDim(dims.models, num(row, CUBE_COL.MODEL_IDX));
      const label = raw || 'Unknown';
      return { id: `model:${label}`, label, filterValue: raw };
    }
    if (groupBy === 'provider') {
      const raw = readDim(dims.providers, num(row, CUBE_COL.PROVIDER_IDX));
      const canonical = raw ? raw.toLowerCase() : '';
      return {
        id: `provider:${canonical}`,
        label: raw || 'Unknown',
        filterValue: canonical,
      };
    }
    if (groupBy === 'apiKey') {
      const raw = readDim(dims.api_keys, num(row, CUBE_COL.API_KEY_IDX));
      const selectable = getSelectableApiKeyHash(raw);
      const label = resolveUsageApiKeyLabel(raw, options.apiKeyDisplayMap);
      return {
        id: selectable ? `apiKey:${selectable}` : 'apiKey:unknown',
        label: label === '-' ? 'Unknown' : label,
        filterValue: selectable,
      };
    }
    const raw = readDim(dims.credentials, num(row, CUBE_COL.CREDENTIAL_IDX));
    const resolved = resolveCredentialMetadata(raw, options.credentialDisplayContext);
    return {
      id: raw ? `credential:${raw}` : 'credential:unknown',
      label: resolved.label,
      filterValue: raw,
    };
  };

  for (const row of rows) {
    const bucketMs = num(row, CUBE_COL.BUCKET_MS);
    const group = resolveGroup(row);
    let entry = groupMeta.get(group.id);
    if (!entry) {
      entry = {
        id: group.id,
        label: group.label,
        filterValue: group.filterValue,
        rankTotal: 0,
        latencySumMs: 0,
        latencySamples: 0,
        byBucket: new Map<number, TrendBucketAccumulator>(),
      };
      groupMeta.set(group.id, entry);
    }

    const calls = num(row, CUBE_COL.CALLS);
    const tokens = num(row, CUBE_COL.TOTAL_TOKENS);
    const costUsd = num(row, CUBE_COL.COST_USD);
    const pricedCalls = num(row, CUBE_COL.PRICED_CALLS);
    const latencySum = num(row, CUBE_COL.LATENCY_SUM_MS);
    const latencySamples = num(row, CUBE_COL.LATENCY_SAMPLES);

    entry.latencySumMs += latencySum;
    entry.latencySamples += latencySamples;
    if (metric === 'cost') {
      entry.rankTotal += costUsd > 0 ? costUsd : 0;
    } else if (metric === 'tokens') {
      entry.rankTotal += tokens;
    } else {
      entry.rankTotal += calls;
    }

    let acc = entry.byBucket.get(bucketMs);
    if (!acc) {
      acc = {
        calls: 0,
        tokens: 0,
        costUsd: 0,
        pricedCalls: 0,
        latencySumMs: 0,
        latencySamples: 0,
      };
      entry.byBucket.set(bucketMs, acc);
    }
    acc.calls += calls;
    acc.tokens += tokens;
    acc.costUsd += costUsd;
    acc.pricedCalls += pricedCalls;
    acc.latencySumMs += latencySum;
    acc.latencySamples += latencySamples;
  }

  const sortedGroups = Array.from(groupMeta.values()).sort(
    (left, right) => right.rankTotal - left.rankTotal || left.label.localeCompare(right.label)
  );

  const effectiveTopN = groupBy === 'total' ? 1 : Math.max(1, topN);
  const primaryGroups = sortedGroups.slice(0, effectiveTopN);
  const tailGroups = sortedGroups.slice(effectiveTopN);

  const extractMetricValue = (acc: TrendBucketAccumulator | undefined): number | null => {
    if (!acc) {
      return metric === 'latency' ? null : 0;
    }
    if (metric === 'cost') return acc.pricedCalls > 0 ? acc.costUsd : null;
    if (metric === 'tokens') return acc.tokens;
    if (metric === 'calls') return acc.calls;
    return acc.latencySamples > 0 ? acc.latencySumMs / acc.latencySamples : null;
  };

  const extractBucketCost = (
    acc: TrendBucketAccumulator | undefined
  ): number | null => {
    if (!acc || acc.pricedCalls === 0) return null;
    return acc.costUsd;
  };

  const series: CubeTrendSeriesItem[] = primaryGroups.map((group) => {
    const values: Array<number | null> = [];
    const callsByBucket: number[] = [];
    const tokensByBucket: number[] = [];
    const costByBucket: Array<number | null> = [];
    const pricedCallsByBucket: number[] = [];
    for (const bucketMs of buckets) {
      const acc = group.byBucket.get(bucketMs);
      values.push(extractMetricValue(acc));
      callsByBucket.push(acc?.calls ?? 0);
      tokensByBucket.push(acc?.tokens ?? 0);
      costByBucket.push(extractBucketCost(acc));
      pricedCallsByBucket.push(acc?.pricedCalls ?? 0);
    }
    const totalValue =
      metric === 'latency'
        ? group.latencySamples > 0
          ? group.latencySumMs / group.latencySamples
          : 0
        : group.rankTotal;
    return {
      id: group.id,
      label: group.label,
      filterValue: group.filterValue,
      isOther: false,
      values,
      callsByBucket,
      tokensByBucket,
      costByBucket,
      pricedCallsByBucket,
      totalValue,
    };
  });

  if (tailGroups.length > 0) {
    const values: Array<number | null> = [];
    const callsByBucket: number[] = [];
    const tokensByBucket: number[] = [];
    const costByBucket: Array<number | null> = [];
    const pricedCallsByBucket: number[] = [];
    let otherRankTotal = 0;
    let otherLatencySum = 0;
    let otherLatencySamples = 0;
    for (const bucketMs of buckets) {
      const merged: TrendBucketAccumulator = {
        calls: 0,
        tokens: 0,
        costUsd: 0,
        pricedCalls: 0,
        latencySumMs: 0,
        latencySamples: 0,
      };
      for (const tail of tailGroups) {
        const acc = tail.byBucket.get(bucketMs);
        if (!acc) continue;
        merged.calls += acc.calls;
        merged.tokens += acc.tokens;
        merged.costUsd += acc.costUsd;
        merged.pricedCalls += acc.pricedCalls;
        merged.latencySumMs += acc.latencySumMs;
        merged.latencySamples += acc.latencySamples;
      }
      otherLatencySum += merged.latencySumMs;
      otherLatencySamples += merged.latencySamples;
      if (metric === 'cost') otherRankTotal += merged.costUsd;
      else if (metric === 'tokens') otherRankTotal += merged.tokens;
      else otherRankTotal += merged.calls;

      values.push(extractMetricValue(merged));
      callsByBucket.push(merged.calls);
      tokensByBucket.push(merged.tokens);
      costByBucket.push(extractBucketCost(merged));
      pricedCallsByBucket.push(merged.pricedCalls);
    }
    series.push({
      id: `${groupBy}:__other__`,
      label: otherLabel,
      filterValue: '',
      isOther: true,
      values,
      callsByBucket,
      tokensByBucket,
      costByBucket,
      pricedCallsByBucket,
      totalValue:
        metric === 'latency'
          ? otherLatencySamples > 0
            ? otherLatencySum / otherLatencySamples
            : 0
          : otherRankTotal,
    });
  }

  let comparisonValues: Array<number | null> | null = null;
  if (!options.isFiltered && Array.isArray(comparisonSeries) && comparisonSeries.length > 0) {
    const isAdditive = metric === 'cost' || metric === 'tokens' || metric === 'calls';
    const aligned = new Array<number | null>(buckets.length).fill(isAdditive ? 0 : null);
    const byOffset = new Map<number, AnalyticsCubeComparisonSeriesPoint>();
    for (const point of comparisonSeries) {
      byOffset.set(point.offset_index, point);
    }
    for (let idx = 0; idx < buckets.length; idx += 1) {
      const point = byOffset.get(idx);
      if (!point) continue;
      if (metric === 'cost') {
        aligned[idx] =
          point.calls > 0 && typeof point.priced_calls === 'number' && point.priced_calls === 0
            ? null
            : point.cost_usd;
      }
      else if (metric === 'tokens') aligned[idx] = point.total_tokens;
      else if (metric === 'calls') aligned[idx] = point.calls;
      else aligned[idx] = point.calls > 0 ? point.avg_latency_ms : null;
    }
    comparisonValues = aligned;
  }

  return {
    buckets,
    bucketLabels,
    granularity,
    metric,
    groupBy,
    series,
    comparisonValues,
  };
}

type EntityAccumulator = {
  id: string;
  dimension: 'model' | 'provider' | 'apiKey' | 'credential';
  rawKey: string;
  label: string;
  filterValue: string;
  canDrill: boolean;
  provider?: string;
  account?: string;
  authIndex?: string;
  authFile?: string;
  apiKeyCopyValue?: string;
  apiKeyId?: string;
  calls: number;
  failedCalls: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  reasoningTokens: number;
  uncachedInputTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  regularOutputTokens: number;
  costUsdRaw: number;
  pricedCalls: number;
  latencySumMs: number;
  latencySamples: number;
  ttftSumMs: number;
  ttftSamples: number;
  streamCalls: number;
  streamOutputTokens: number;
  streamDecodeMsSum: number;
  bucketCalls: Map<number, number>;
  related: Map<
    string,
    {
      id: string;
      label: string;
      calls: number;
      failedCalls: number;
      totalTokens: number;
      costUsdRaw: number;
      pricedCalls: number;
      latencySumMs: number;
      latencySamples: number;
    }
  >;
};

export function computeEntityRankings(
  rows: number[][],
  dims: AnalyticsCubeResponse['dims'],
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  credentialDisplayContext?: UsageCredentialDisplayContext
): CubeEntityRankings {
  const bucketSet = new Set<number>();
  let grandCalls = 0;
  let grandTokens = 0;
  let grandCost = 0;
  let grandPricedCalls = 0;

  for (const row of rows) {
    bucketSet.add(num(row, CUBE_COL.BUCKET_MS));
    grandCalls += num(row, CUBE_COL.CALLS);
    grandTokens += num(row, CUBE_COL.TOTAL_TOKENS);
    grandCost += num(row, CUBE_COL.COST_USD);
    grandPricedCalls += num(row, CUBE_COL.PRICED_CALLS);
  }
  const sortedBuckets = Array.from(bucketSet).sort((left, right) => left - right);

  const modelMap = new Map<string, EntityAccumulator>();
  const providerMap = new Map<string, EntityAccumulator>();
  const apiKeyMap = new Map<string, EntityAccumulator>();
  const credentialMap = new Map<string, EntityAccumulator>();

  const accumulate = (
    map: Map<string, EntityAccumulator>,
    meta: {
      id: string;
      dimension: 'model' | 'provider' | 'apiKey' | 'credential';
      rawKey: string;
      label: string;
      filterValue: string;
      canDrill: boolean;
      provider?: string;
      account?: string;
      authIndex?: string;
      authFile?: string;
      apiKeyCopyValue?: string;
      apiKeyId?: string;
    },
    row: number[],
    relatedKey: string,
    relatedLabel: string
  ) => {
    let entry = map.get(meta.id);
    if (!entry) {
      entry = {
        ...meta,
        calls: 0,
        failedCalls: 0,
        totalTokens: 0,
        inputTokens: 0,
        outputTokens: 0,
        reasoningTokens: 0,
        uncachedInputTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        regularOutputTokens: 0,
        costUsdRaw: 0,
        pricedCalls: 0,
        latencySumMs: 0,
        latencySamples: 0,
        ttftSumMs: 0,
        ttftSamples: 0,
        streamCalls: 0,
        streamOutputTokens: 0,
        streamDecodeMsSum: 0,
        bucketCalls: new Map<number, number>(),
        related: new Map(),
      };
      map.set(meta.id, entry);
    }

    const rowCalls = num(row, CUBE_COL.CALLS);
    const isFailed = num(row, CUBE_COL.FAILED) !== 0;
    const rowTokens = num(row, CUBE_COL.TOTAL_TOKENS);
    const rowCost = num(row, CUBE_COL.COST_USD);
    const rowPriced = num(row, CUBE_COL.PRICED_CALLS);
    const rowLatSum = num(row, CUBE_COL.LATENCY_SUM_MS);
    const rowLatSamples = num(row, CUBE_COL.LATENCY_SAMPLES);
    const bucketMs = num(row, CUBE_COL.BUCKET_MS);

    entry.calls += rowCalls;
    if (isFailed) entry.failedCalls += rowCalls;
    entry.totalTokens += rowTokens;
    entry.inputTokens += num(row, CUBE_COL.INPUT_TOKENS);
    entry.outputTokens += num(row, CUBE_COL.OUTPUT_TOKENS);
    entry.reasoningTokens += num(row, CUBE_COL.REASONING_TOKENS);
    entry.uncachedInputTokens += num(row, CUBE_COL.UNCACHED_INPUT_TOKENS);
    entry.cacheReadTokens += num(row, CUBE_COL.CACHE_READ_TOKENS);
    entry.cacheCreationTokens += num(row, CUBE_COL.CACHE_CREATION_TOKENS);
    entry.regularOutputTokens += num(row, CUBE_COL.REGULAR_OUTPUT_TOKENS);
    entry.costUsdRaw += rowCost;
    entry.pricedCalls += rowPriced;
    entry.latencySumMs += rowLatSum;
    entry.latencySamples += rowLatSamples;
    entry.ttftSumMs += num(row, CUBE_COL.TTFT_SUM_MS);
    entry.ttftSamples += num(row, CUBE_COL.TTFT_SAMPLES);
    entry.streamCalls += num(row, CUBE_COL.STREAM_CALLS);
    entry.streamOutputTokens += num(row, CUBE_COL.STREAM_OUTPUT_TOKENS);
    entry.streamDecodeMsSum += num(row, CUBE_COL.STREAM_DECODE_MS_SUM);
    entry.bucketCalls.set(bucketMs, (entry.bucketCalls.get(bucketMs) ?? 0) + rowCalls);

    if (relatedKey) {
      let rel = entry.related.get(relatedKey);
      if (!rel) {
        rel = {
          id: relatedKey,
          label: relatedLabel,
          calls: 0,
          failedCalls: 0,
          totalTokens: 0,
          costUsdRaw: 0,
          pricedCalls: 0,
          latencySumMs: 0,
          latencySamples: 0,
        };
        entry.related.set(relatedKey, rel);
      }
      rel.calls += rowCalls;
      if (isFailed) rel.failedCalls += rowCalls;
      rel.totalTokens += rowTokens;
      rel.costUsdRaw += rowCost;
      rel.pricedCalls += rowPriced;
      rel.latencySumMs += rowLatSum;
      rel.latencySamples += rowLatSamples;
    }
  };

  for (const row of rows) {
    const rawModel = readDim(dims.models, num(row, CUBE_COL.MODEL_IDX));
    const modelLabel = rawModel || 'Unknown';
    const rawProvider = readDim(dims.providers, num(row, CUBE_COL.PROVIDER_IDX));
    const providerCanonical = rawProvider ? rawProvider.toLowerCase() : '';
    const providerLabel = rawProvider || 'Unknown';
    const rawApiKey = readDim(dims.api_keys, num(row, CUBE_COL.API_KEY_IDX));
    const selectableHash = getSelectableApiKeyHash(rawApiKey);
    const apiKeyInfo = selectableHash ? apiKeyDisplayMap?.get(selectableHash) : undefined;
    const apiKeyLabel = resolveUsageApiKeyLabel(rawApiKey, apiKeyDisplayMap);
    const rawCred = readDim(dims.credentials, num(row, CUBE_COL.CREDENTIAL_IDX));
    const credMeta = resolveCredentialMetadata(rawCred, credentialDisplayContext);

    accumulate(
      modelMap,
      {
        id: rawModel || 'unknown',
        dimension: 'model',
        rawKey: rawModel,
        label: modelLabel,
        filterValue: rawModel,
        canDrill: Boolean(rawModel),
      },
      row,
      providerCanonical || 'unknown',
      providerLabel
    );

    accumulate(
      providerMap,
      {
        id: `provider:${providerCanonical}`,
        dimension: 'provider',
        rawKey: providerCanonical,
        label: providerLabel,
        filterValue: providerCanonical,
        canDrill: Boolean(providerCanonical),
        provider: providerCanonical || undefined,
      },
      row,
      rawModel || 'unknown',
      modelLabel
    );

    accumulate(
      apiKeyMap,
      {
        id: selectableHash || 'unknown-client-api-key',
        dimension: 'apiKey',
        rawKey: selectableHash || rawApiKey,
        label: apiKeyLabel,
        filterValue: selectableHash,
        canDrill: Boolean(selectableHash),
        apiKeyCopyValue: apiKeyInfo?.copyValue || undefined,
        apiKeyId: apiKeyInfo?.apiKeyId || undefined,
      },
      row,
      rawModel || 'unknown',
      modelLabel
    );

    accumulate(
      credentialMap,
      {
        id: rawCred || 'credential:unknown',
        dimension: 'credential',
        rawKey: rawCred,
        label: credMeta.label,
        filterValue: rawCred,
        canDrill: Boolean(rawCred),
        provider: credMeta.provider,
        account: credMeta.account,
        authIndex: credMeta.authIndex,
        authFile: credMeta.authFile,
      },
      row,
      rawModel || 'unknown',
      modelLabel
    );
  }

  const finalize = (map: Map<string, EntityAccumulator>): CubeEntityRow[] => {
    const items: CubeEntityRow[] = [];
    for (const entry of map.values()) {
      const successCalls = Math.max(0, entry.calls - entry.failedCalls);
      const successRate = entry.calls > 0 ? successCalls / entry.calls : 0;
      const costUsd = entry.pricedCalls > 0 ? entry.costUsdRaw : null;
      const costPerCall =
        entry.pricedCalls > 0 ? entry.costUsdRaw / entry.pricedCalls : null;
      const avgLatencyMs =
        entry.latencySamples > 0 ? entry.latencySumMs / entry.latencySamples : null;
      const avgTtftMs = entry.ttftSamples > 0 ? entry.ttftSumMs / entry.ttftSamples : null;
      const avgStreamTps =
        entry.streamDecodeMsSum > 0
          ? (entry.streamOutputTokens * 1000) / entry.streamDecodeMsSum
          : null;

      const totalWithCache =
        entry.cacheReadTokens +
        entry.cacheCreationTokens +
        entry.uncachedInputTokens +
        entry.regularOutputTokens +
        entry.reasoningTokens;
      const netTokens = Math.max(0, totalWithCache - entry.cacheReadTokens);
      const inputDenom =
        entry.cacheReadTokens + entry.uncachedInputTokens + entry.cacheCreationTokens;
      const cacheHitRate = inputDenom > 0 ? entry.cacheReadTokens / inputDenom : 0;
      const outputDenom = entry.regularOutputTokens + entry.reasoningTokens;
      const reasoningShare = outputDenom > 0 ? entry.reasoningTokens / outputDenom : 0;

      const requestShare = grandCalls > 0 ? entry.calls / grandCalls : 0;
      const tokenShare = grandTokens > 0 ? entry.totalTokens / grandTokens : 0;
      const costShare = grandCost > 0 ? entry.costUsdRaw / grandCost : 0;
      const share =
        grandPricedCalls > 0 && grandCost > 0
          ? costShare
          : grandTokens > 0
            ? tokenShare
            : requestShare;

      const sparkline = sortedBuckets.map((ms) => entry.bucketCalls.get(ms) ?? 0);

      const anatomy: CubeTokenAnatomy = {
        cacheRead: entry.cacheReadTokens,
        cacheWrite: entry.cacheCreationTokens,
        uncachedInput: entry.uncachedInputTokens,
        regularOutput: entry.regularOutputTokens,
        reasoningOutput: entry.reasoningTokens,
        totalWithCache,
        netTokens,
        cacheHitRate,
        reasoningShare,
        segments: [
          {
            key: 'cacheRead',
            tokens: entry.cacheReadTokens,
            shareAll: totalWithCache > 0 ? entry.cacheReadTokens / totalWithCache : 0,
            shareNet: 0,
          },
          {
            key: 'cacheWrite',
            tokens: entry.cacheCreationTokens,
            shareAll: totalWithCache > 0 ? entry.cacheCreationTokens / totalWithCache : 0,
            shareNet: netTokens > 0 ? entry.cacheCreationTokens / netTokens : 0,
          },
          {
            key: 'uncachedInput',
            tokens: entry.uncachedInputTokens,
            shareAll: totalWithCache > 0 ? entry.uncachedInputTokens / totalWithCache : 0,
            shareNet: netTokens > 0 ? entry.uncachedInputTokens / netTokens : 0,
          },
          {
            key: 'regularOutput',
            tokens: entry.regularOutputTokens,
            shareAll: totalWithCache > 0 ? entry.regularOutputTokens / totalWithCache : 0,
            shareNet: netTokens > 0 ? entry.regularOutputTokens / netTokens : 0,
          },
          {
            key: 'reasoningOutput',
            tokens: entry.reasoningTokens,
            shareAll: totalWithCache > 0 ? entry.reasoningTokens / totalWithCache : 0,
            shareNet: netTokens > 0 ? entry.reasoningTokens / netTokens : 0,
          },
        ],
      };

      const relatedBreakdown: CubeEntityRelatedRow[] = Array.from(entry.related.values())
        .map((rel) => ({
          id: rel.id,
          label: rel.label,
          calls: rel.calls,
          failedCalls: rel.failedCalls,
          successRate: rel.calls > 0 ? (rel.calls - rel.failedCalls) / rel.calls : 0,
          totalTokens: rel.totalTokens,
          costUsd: rel.pricedCalls > 0 ? rel.costUsdRaw : null,
          avgLatencyMs: rel.latencySamples > 0 ? rel.latencySumMs / rel.latencySamples : null,
          share:
            entry.pricedCalls > 0 && entry.costUsdRaw > 0
              ? rel.costUsdRaw / entry.costUsdRaw
              : entry.calls > 0
                ? rel.calls / entry.calls
                : 0,
        }))
        .sort((a, b) => b.calls - a.calls || b.totalTokens - a.totalTokens)
        .slice(0, 6);

      items.push({
        id: entry.id,
        dimension: entry.dimension,
        rawKey: entry.rawKey,
        label: entry.label,
        filterValue: entry.filterValue,
        canDrill: entry.canDrill,
        provider: entry.provider,
        account: entry.account,
        authIndex: entry.authIndex,
        authFile: entry.authFile,
        apiKeyCopyValue: entry.apiKeyCopyValue,
        apiKeyId: entry.apiKeyId,
        calls: entry.calls,
        successCalls,
        failedCalls: entry.failedCalls,
        successRate,
        totalTokens: entry.totalTokens,
        inputTokens: entry.inputTokens,
        outputTokens: entry.outputTokens,
        reasoningTokens: entry.reasoningTokens,
        uncachedInputTokens: entry.uncachedInputTokens,
        cacheReadTokens: entry.cacheReadTokens,
        cacheCreationTokens: entry.cacheCreationTokens,
        regularOutputTokens: entry.regularOutputTokens,
        cacheHitRate,
        reasoningShare,
        costUsd,
        costUsdRaw: entry.costUsdRaw,
        pricedCalls: entry.pricedCalls,
        costPerCall,
        avgLatencyMs,
        latencySamples: entry.latencySamples,
        avgTtftMs,
        ttftSamples: entry.ttftSamples,
        avgStreamTps,
        streamCalls: entry.streamCalls,
        share,
        requestShare,
        tokenShare,
        costShare,
        sparkline,
        anatomy,
        relatedBreakdown,
      });
    }

    return items.sort((left, right) => {
      if (grandPricedCalls > 0) {
        return (
          right.costUsdRaw - left.costUsdRaw ||
          right.calls - left.calls ||
          right.totalTokens - left.totalTokens ||
          left.label.localeCompare(right.label)
        );
      }
      return (
        right.calls - left.calls ||
        right.totalTokens - left.totalTokens ||
        left.label.localeCompare(right.label)
      );
    });
  };

  return {
    models: finalize(modelMap),
    providers: finalize(providerMap),
    apiKeys: finalize(apiKeyMap),
    credentials: finalize(credentialMap),
    hasPricedCalls: grandPricedCalls > 0,
  };
}

export function computeKeyModelComposition(
  rows: number[][],
  dims: AnalyticsCubeResponse['dims'],
  topKeys = 8,
  topModels = 6,
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  otherLabel = 'Other',
  pricingUnavailable = false
): KeyModelCompositionResult {
  const keyTotals = new Map<
    string,
    {
      keyId: string;
      label: string;
      rawKey: string;
      filterValue: string;
      totalCalls: number;
      totalTokens: number;
      totalCostUsdRaw: number;
      pricedCalls: number;
    }
  >();
  const modelTotals = new Map<
    string,
    { modelId: string; label: string; filterValue: string; calls: number; tokens: number; costUsdRaw: number }
  >();
  const pairAcc = new Map<
    string,
    {
      calls: number;
      failedCalls: number;
      totalTokens: number;
      costUsdRaw: number;
      pricedCalls: number;
      latencySumMs: number;
      latencySamples: number;
    }
  >();

  let grandPricedCalls = 0;
  for (const row of rows) {
    const rawKey = readDim(dims.api_keys, num(row, CUBE_COL.API_KEY_IDX));
    const selectableHash = getSelectableApiKeyHash(rawKey);
    const keyId = selectableHash || 'unknown-client-api-key';
    const keyLabel = resolveUsageApiKeyLabel(rawKey, apiKeyDisplayMap);
    const rawModel = readDim(dims.models, num(row, CUBE_COL.MODEL_IDX));
    const modelId = rawModel || 'unknown';
    const modelLabel = rawModel || 'Unknown';

    const calls = num(row, CUBE_COL.CALLS);
    const failedCalls = num(row, CUBE_COL.FAILED) !== 0 ? calls : 0;
    const tokens = num(row, CUBE_COL.TOTAL_TOKENS);
    const costUsdRaw = num(row, CUBE_COL.COST_USD);
    const pricedCalls = num(row, CUBE_COL.PRICED_CALLS);
    const latSum = num(row, CUBE_COL.LATENCY_SUM_MS);
    const latSamples = num(row, CUBE_COL.LATENCY_SAMPLES);
    grandPricedCalls += pricedCalls;

    let kEntry = keyTotals.get(keyId);
    if (!kEntry) {
      kEntry = {
        keyId,
        label: keyLabel,
        rawKey: selectableHash || rawKey,
        filterValue: selectableHash,
        totalCalls: 0,
        totalTokens: 0,
        totalCostUsdRaw: 0,
        pricedCalls: 0,
      };
      keyTotals.set(keyId, kEntry);
    }
    kEntry.totalCalls += calls;
    kEntry.totalTokens += tokens;
    kEntry.totalCostUsdRaw += costUsdRaw;
    kEntry.pricedCalls += pricedCalls;

    let mEntry = modelTotals.get(modelId);
    if (!mEntry) {
      mEntry = {
        modelId,
        label: modelLabel,
        filterValue: rawModel,
        calls: 0,
        tokens: 0,
        costUsdRaw: 0,
      };
      modelTotals.set(modelId, mEntry);
    }
    mEntry.calls += calls;
    mEntry.tokens += tokens;
    mEntry.costUsdRaw += costUsdRaw;

    const pairKey = `${keyId}::${modelId}`;
    let pEntry = pairAcc.get(pairKey);
    if (!pEntry) {
      pEntry = {
        calls: 0,
        failedCalls: 0,
        totalTokens: 0,
        costUsdRaw: 0,
        pricedCalls: 0,
        latencySumMs: 0,
        latencySamples: 0,
      };
      pairAcc.set(pairKey, pEntry);
    }
    pEntry.calls += calls;
    pEntry.failedCalls += failedCalls;
    pEntry.totalTokens += tokens;
    pEntry.costUsdRaw += costUsdRaw;
    pEntry.pricedCalls += pricedCalls;
    pEntry.latencySumMs += latSum;
    pEntry.latencySamples += latSamples;
  }

  const hasCost = !pricingUnavailable && grandPricedCalls > 0;
  const sortByScore = <T extends { totalCostUsdRaw?: number; costUsdRaw?: number; totalCalls?: number; calls?: number; label: string }>(
    list: T[]
  ) =>
    list.sort((a, b) => {
      if (hasCost) {
        const diffCost = (b.totalCostUsdRaw ?? b.costUsdRaw ?? 0) - (a.totalCostUsdRaw ?? a.costUsdRaw ?? 0);
        if (diffCost !== 0) return diffCost;
      }
      const diffCalls = (b.totalCalls ?? b.calls ?? 0) - (a.totalCalls ?? a.calls ?? 0);
      if (diffCalls !== 0) return diffCalls;
      return a.label.localeCompare(b.label);
    });

  const sortedKeys = sortByScore(Array.from(keyTotals.values())).slice(0, Math.max(1, topKeys));
  const sortedModelsAll = sortByScore(Array.from(modelTotals.values()));
  const hasModelOther = sortedModelsAll.length > Math.max(1, topModels);
  const topModelList = sortedModelsAll.slice(0, Math.max(1, topModels));
  const topModelSet = new Set(topModelList.map((m) => m.modelId));

  const keys = sortedKeys.map((item) => ({
    keyId: item.keyId,
    label: item.label,
    rawKey: item.rawKey,
    filterValue: item.filterValue,
    totalCalls: item.totalCalls,
    totalTokens: item.totalTokens,
    totalCostUsd: !pricingUnavailable && item.pricedCalls > 0 ? item.totalCostUsdRaw : null,
    totalCostUsdRaw: item.totalCostUsdRaw,
    pricedCalls: item.pricedCalls,
    isOther: false,
  }));
  const models = topModelList.map((item) => ({
    modelId: item.modelId,
    label: item.label,
    filterValue: item.filterValue,
    isOther: false,
  }));
  if (hasModelOther) {
    models.push({
      modelId: '__other__',
      label: otherLabel,
      filterValue: '',
      isOther: true,
    });
  }

  const cells: Record<string, Record<string, KeyModelCompositionCell>> = {};
  for (const keyRow of keys) {
    const rowCells: Record<string, KeyModelCompositionCell> = {};
    const latAcc: Record<string, { sum: number; samples: number }> = {};
    for (const modelCol of models) {
      rowCells[modelCol.modelId] = {
        calls: 0,
        failedCalls: 0,
        successRate: 0,
        totalTokens: 0,
        costUsd: null,
        costUsdRaw: 0,
        pricedCalls: 0,
        avgLatencyMs: null,
        shareOfKey: 0,
        costSharePct: 0,
        callsSharePct: 0,
        displaySharePct: 0,
        heatIntensity: 0,
      };
      latAcc[modelCol.modelId] = { sum: 0, samples: 0 };
    }

    for (const mItem of sortedModelsAll) {
      const pEntry = pairAcc.get(`${keyRow.keyId}::${mItem.modelId}`);
      if (!pEntry) continue;
      const targetModelId = topModelSet.has(mItem.modelId) ? mItem.modelId : '__other__';
      const cell = rowCells[targetModelId];
      if (!cell) continue;
      cell.calls += pEntry.calls;
      cell.failedCalls += pEntry.failedCalls;
      cell.totalTokens += pEntry.totalTokens;
      cell.costUsdRaw += pEntry.costUsdRaw;
      cell.pricedCalls += pEntry.pricedCalls;
      latAcc[targetModelId].sum += pEntry.latencySumMs;
      latAcc[targetModelId].samples += pEntry.latencySamples;
    }

    const keyHasPricedSpend = hasCost && keyRow.pricedCalls > 0 && keyRow.totalCostUsdRaw > 0;
    for (const modelCol of models) {
      const cell = rowCells[modelCol.modelId];
      const lat = latAcc[modelCol.modelId];
      cell.successRate = cell.calls > 0 ? (cell.calls - cell.failedCalls) / cell.calls : 0;
      cell.costUsd = !pricingUnavailable && cell.pricedCalls > 0 ? cell.costUsdRaw : null;
      cell.avgLatencyMs = lat && lat.samples > 0 ? lat.sum / lat.samples : null;
      const costShare =
        keyHasPricedSpend && cell.costUsd !== null
          ? cell.costUsd / keyRow.totalCostUsdRaw
          : 0;
      const callsShare = keyRow.totalCalls > 0 ? cell.calls / keyRow.totalCalls : 0;
      const displayShare = keyHasPricedSpend ? costShare : callsShare;
      cell.shareOfKey = displayShare;
      cell.costSharePct = costShare * 100;
      cell.callsSharePct = callsShare * 100;
      cell.displaySharePct = displayShare * 100;
    }

    cells[keyRow.keyId] = rowCells;
  }

  let maxCost = 0;
  let maxCalls = 0;
  for (const keyRow of keys) {
    const rowCells = cells[keyRow.keyId];
    if (!rowCells) continue;
    for (const modelCol of models) {
      const cell = rowCells[modelCol.modelId];
      if (!cell) continue;
      if (cell.costUsd !== null && cell.costUsd > maxCost) {
        maxCost = cell.costUsd;
      }
      if (cell.calls > maxCalls) {
        maxCalls = cell.calls;
      }
    }
  }
  const heatUsesCost = hasCost && maxCost > 0;
  for (const keyRow of keys) {
    const rowCells = cells[keyRow.keyId];
    if (!rowCells) continue;
    for (const modelCol of models) {
      const cell = rowCells[modelCol.modelId];
      if (!cell) continue;
      const raw = heatUsesCost
        ? (cell.costUsd ?? 0) / maxCost
        : maxCalls > 0
          ? cell.calls / maxCalls
          : 0;
      cell.heatIntensity = Math.min(1, Math.max(0, Number.isFinite(raw) ? raw : 0));
    }
  }

  const series = models.map((modelCol) => ({
    modelId: modelCol.modelId,
    label: modelCol.label,
    isOther: modelCol.isOther,
    values: keys.map((keyRow) => {
      const cell = cells[keyRow.keyId]?.[modelCol.modelId];
      if (!cell) return 0;
      // Every bar shares one physical unit. When pricing is available and any
      // cell has priced calls we chart USD (0 for unpriced cells) instead of
      // mixing tokens into the cost axis; tooltips distinguish pricedCalls === 0 as unavailable.
      return hasCost ? cell.costUsdRaw : cell.totalTokens;
    }),
  }));

  return { keys, models, cells, series };
}

export function computeSankeyFlow(
  rows: number[][],
  dims: AnalyticsCubeResponse['dims'],
  metric: UsageCubeMetricKey,
  maxPerColumn = 8,
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  otherLabel = 'Other'
): SankeyFlowResult {
  let totalCostAll = 0;
  for (const row of rows) {
    totalCostAll += num(row, CUBE_COL.COST_USD);
  }
  const flowMetric: 'cost' | 'tokens' | 'calls' =
    metric === 'cost' && totalCostAll > 0
      ? 'cost'
      : metric === 'tokens'
        ? 'tokens'
        : 'calls';

  const weightOf = (row: number[]): number => {
    if (flowMetric === 'cost') return num(row, CUBE_COL.COST_USD);
    if (flowMetric === 'tokens') return num(row, CUBE_COL.TOTAL_TOKENS);
    return num(row, CUBE_COL.CALLS);
  };

  const keyWeights = new Map<string, { id: string; label: string; rawKey: string; filterValue: string; value: number }>();
  const modelWeights = new Map<string, { id: string; label: string; rawKey: string; filterValue: string; value: number }>();
  const providerWeights = new Map<string, { id: string; label: string; rawKey: string; filterValue: string; value: number }>();

  const rowRefs = rows.map((row) => {
    const rawKey = readDim(dims.api_keys, num(row, CUBE_COL.API_KEY_IDX));
    const selectableHash = getSelectableApiKeyHash(rawKey);
    const keyId = selectableHash || 'unknown-client-api-key';
    const keyLabel = resolveUsageApiKeyLabel(rawKey, apiKeyDisplayMap);

    const rawModel = readDim(dims.models, num(row, CUBE_COL.MODEL_IDX));
    const modelId = rawModel || 'unknown';
    const modelLabel = rawModel || 'Unknown';

    const rawProvider = readDim(dims.providers, num(row, CUBE_COL.PROVIDER_IDX));
    const providerCanonical = rawProvider ? rawProvider.toLowerCase() : '';
    const providerId = providerCanonical || 'unknown';
    const providerLabel = rawProvider || 'Unknown';

    const w = weightOf(row);
    if (w > 0) {
      const k = keyWeights.get(keyId) ?? {
        id: `key:${keyId}`,
        label: keyLabel === '-' ? 'Unknown' : keyLabel,
        rawKey: selectableHash || rawKey,
        filterValue: selectableHash,
        value: 0,
      };
      k.value += w;
      keyWeights.set(keyId, k);

      const m = modelWeights.get(modelId) ?? {
        id: `model:${modelId}`,
        label: modelLabel,
        rawKey: rawModel,
        filterValue: rawModel,
        value: 0,
      };
      m.value += w;
      modelWeights.set(modelId, m);

      const p = providerWeights.get(providerId) ?? {
        id: `provider:${providerId}`,
        label: providerLabel,
        rawKey: providerCanonical,
        filterValue: providerCanonical,
        value: 0,
      };
      p.value += w;
      providerWeights.set(providerId, p);
    }

    return { row, keyId, modelId, providerId, w };
  });

  const cap = Math.max(1, maxPerColumn);
  const keepTopIds = (
    weights: Map<string, { id: string; label: string; rawKey: string; filterValue: string; value: number }>
  ) => {
    const sorted = Array.from(weights.entries()).sort(
      (a, b) => b[1].value - a[1].value || a[1].label.localeCompare(b[1].label)
    );
    const keepCount = sorted.length > cap && cap >= 2 ? cap - 1 : cap;
    return new Set(sorted.slice(0, keepCount).map(([rawId]) => rawId));
  };

  const keptKeys = keepTopIds(keyWeights);
  const keptModels = keepTopIds(modelWeights);
  const keptProviders = keepTopIds(providerWeights);

  const nodeMap = new Map<string, SankeyFlowNode>();
  const linkMap = new Map<string, SankeyFlowLink>();

  const ensureNode = (
    nodeId: string,
    column: SankeyColumnIndex,
    dimension: 'apiKey' | 'model' | 'provider',
    label: string,
    rawKey: string,
    filterValue: string,
    isOther: boolean
  ): SankeyFlowNode => {
    let node = nodeMap.get(nodeId);
    if (!node) {
      node = {
        id: nodeId,
        column,
        dimension,
        label,
        rawKey,
        filterValue,
        isOther,
        value: 0,
        calls: 0,
        failedCalls: 0,
        totalTokens: 0,
        costUsd: 0,
        share: 0,
      };
      nodeMap.set(nodeId, node);
    }
    return node;
  };

  const ensureLink = (source: SankeyFlowNode, target: SankeyFlowNode): SankeyFlowLink => {
    const id = `${source.id}->${target.id}`;
    let link = linkMap.get(id);
    if (!link) {
      link = {
        id,
        sourceId: source.id,
        targetId: target.id,
        sourceLabel: source.label,
        targetLabel: target.label,
        value: 0,
        calls: 0,
        totalTokens: 0,
        costUsd: 0,
        share: 0,
      };
      linkMap.set(id, link);
    }
    return link;
  };

  let totalValue = 0;

  for (const { row, keyId, modelId, providerId, w } of rowRefs) {
    if (w <= 0) continue;
    totalValue += w;
    const calls = num(row, CUBE_COL.CALLS);
    const failedCalls = num(row, CUBE_COL.FAILED) !== 0 ? calls : 0;
    const tokens = num(row, CUBE_COL.TOTAL_TOKENS);
    const costUsd = num(row, CUBE_COL.COST_USD);

    const kMeta = keyWeights.get(keyId);
    const kKept = keptKeys.has(keyId);
    const kNode = ensureNode(
      kKept && kMeta ? kMeta.id : 'key:__other__',
      0,
      'apiKey',
      kKept && kMeta ? kMeta.label : otherLabel,
      kKept && kMeta ? kMeta.rawKey : '',
      kKept && kMeta ? kMeta.filterValue : '',
      !kKept
    );

    const mMeta = modelWeights.get(modelId);
    const mKept = keptModels.has(modelId);
    const mNode = ensureNode(
      mKept && mMeta ? mMeta.id : 'model:__other__',
      1,
      'model',
      mKept && mMeta ? mMeta.label : otherLabel,
      mKept && mMeta ? mMeta.rawKey : '',
      mKept && mMeta ? mMeta.filterValue : '',
      !mKept
    );

    const pMeta = providerWeights.get(providerId);
    const pKept = keptProviders.has(providerId);
    const pNode = ensureNode(
      pKept && pMeta ? pMeta.id : 'provider:__other__',
      2,
      'provider',
      pKept && pMeta ? pMeta.label : otherLabel,
      pKept && pMeta ? pMeta.rawKey : '',
      pKept && pMeta ? pMeta.filterValue : '',
      !pKept
    );

    for (const node of [kNode, mNode, pNode]) {
      node.value += w;
      node.calls += calls;
      node.failedCalls += failedCalls;
      node.totalTokens += tokens;
      node.costUsd += costUsd;
    }

    for (const link of [ensureLink(kNode, mNode), ensureLink(mNode, pNode)]) {
      link.value += w;
      link.calls += calls;
      link.totalTokens += tokens;
      link.costUsd += costUsd;
    }
  }

  const nodes = Array.from(nodeMap.values())
    .map((node) => ({
      ...node,
      share: totalValue > 0 ? node.value / totalValue : 0,
    }))
    .sort((a, b) => {
      if (a.column !== b.column) return a.column - b.column;
      if (a.isOther !== b.isOther) return a.isOther ? 1 : -1;
      return b.value - a.value || a.label.localeCompare(b.label);
    });

  const links = Array.from(linkMap.values())
    .map((link) => ({
      ...link,
      share: totalValue > 0 ? link.value / totalValue : 0,
    }))
    .sort((a, b) => b.value - a.value);

  return { flowMetric, totalValue, nodes, links };
}

export function extractFacetOptions(
  cube: AnalyticsCubeResponse | null | undefined,
  apiKeyDisplayMap?: UsageApiKeyDisplayMap,
  credentialDisplayContext?: UsageCredentialDisplayContext
): CubeFacetOptions {
  if (!cube) {
    return { models: [], providers: [], apiKeys: [], credentials: [] };
  }

  const models = Array.from(
    new Set(cube.dims.models.map((item) => item.trim()).filter(Boolean))
  )
    .sort((a, b) => a.localeCompare(b))
    .map((value) => ({ value, label: value }));

  const providerMap = new Map<string, string>();
  for (const raw of cube.dims.providers) {
    const trimmed = raw.trim();
    if (!trimmed) continue;
    const canonical = trimmed.toLowerCase();
    if (!providerMap.has(canonical)) {
      providerMap.set(canonical, trimmed);
    }
  }
  const providers = Array.from(providerMap.entries())
    .sort((a, b) => a[1].localeCompare(b[1]))
    .map(([value, label]) => ({ value, label }));

  const apiKeyMap = new Map<string, string>();
  for (const raw of cube.dims.api_keys) {
    const selectable = getSelectableApiKeyHash(raw);
    if (!selectable || apiKeyMap.has(selectable)) continue;
    apiKeyMap.set(selectable, resolveUsageApiKeyLabel(selectable, apiKeyDisplayMap));
  }
  const apiKeys = Array.from(apiKeyMap.entries())
    .sort((a, b) => a[1].localeCompare(b[1]))
    .map(([value, label]) => ({ value, label }));

  const credentialMap = new Map<string, string>();
  for (const raw of cube.dims.credentials) {
    const trimmed = raw.trim();
    if (!trimmed || credentialMap.has(trimmed)) continue;
    credentialMap.set(trimmed, resolveCredentialMetadata(trimmed, credentialDisplayContext).label);
  }
  const credentials = Array.from(credentialMap.entries())
    .sort((a, b) => a[1].localeCompare(b[1]))
    .map(([value, label]) => ({ value, label }));

  return { models, providers, apiKeys, credentials };
}
