import type { ApiKeyDisplayInfo, MonitoringAuthMeta, MonitoringChannelMeta } from '@/entities/monitoring';
import type { UsageVisibleTimeRange } from '@/components/usage/timeRangePresets';
import type { CredentialInfo } from '@/types/sourceInfo';
import type { buildSourceInfoMap } from '@/utils/sourceResolver';

export type UsageAnalyticsTab = 'insights' | 'performance' | 'rhythm';

export type CanonicalAnalyticsTab = UsageAnalyticsTab;

export type LegacyUsageAnalyticsTab =
  | 'overview'
  | 'trends'
  | 'models'
  | 'apiKeys'
  | 'credentials'
  | 'heatmap';

export type UsageInsightsFocusHint = 'models' | 'apiKeys' | 'credentials' | null;
export type UsageCubeMetricKey = 'cost' | 'tokens' | 'calls' | 'latency';
export type UsageCubeGroupBy = 'total' | 'model' | 'apiKey' | 'provider' | 'credential';
export type UsageTokenAnatomyScope = 'all' | 'net';
export type UsagePerformanceView = 'tps' | 'ttft' | 'latency' | 'scatter';
export type UsageAnalyticsTimeRange = UsageVisibleTimeRange;
export type UsageAnalyticsGranularity = 'auto' | 'hour' | 'day';
export type UsageAnalyticsResolvedGranularity = 'hour' | 'day';
export type UsageAnalyticsStatus = 'all' | 'success' | 'failed';
export type UsageAnalyticsLatencyFilter = 'all' | '3000' | '10000' | '30000';
export type UsageAnalyticsCacheStatus = 'all' | 'hit' | 'miss';

export type UsageAnalyticsCustomRange = {
  startMs: number;
  endMs: number;
};

export type UsageAnalyticsRangeBounds = {
  fromMs: number;
  toMs: number;
};

export type UsageAnalyticsFiltersState = {
  timeRange: UsageAnalyticsTimeRange;
  customRange: UsageAnalyticsCustomRange | null;
  granularity: UsageAnalyticsGranularity;
  model: string;
  apiKeyHashes?: string[];
  apiKeyId?: string;
  apiKeyHash: string;
  provider: string;
  credential: string;
  clientCategory: string;
  authFile: string;
  status: UsageAnalyticsStatus;
  searchQuery: string;
  minLatencyMs: UsageAnalyticsLatencyFilter;
  cacheStatus: UsageAnalyticsCacheStatus;
  apiKeyKeyword: string;
};

export type UsageMetricKey =
  | 'requestCount'
  | 'totalTokens'
  | 'inputTokens'
  | 'outputTokens'
  | 'cachedTokens'
  | 'estimatedCost';

export type UsageTrendMetricKey = 'requestCount' | 'totalTokens' | 'estimatedCost';
export type UsageHeatmapMetricKey = 'requestCount' | 'totalTokens' | 'estimatedCost' | 'failureRate';
export type UsageHeatmapScaleMode = 'absolute' | 'byWeekday' | 'byHour';

export type UsageMetricDefinition = {
  key: UsageMetricKey;
  labelKey: string;
  color: string;
  axis: 'requests' | 'tokens' | 'cost';
};

export type UsageTimelinePoint = {
  bucketMs: number;
  bucketEndMs: number;
  label: string;
  requestCount: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  cachedTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  reasoningTokens: number;
  estimatedCost: number;
  successCount: number;
  failureCount: number;
  successRate: number;
  failureRate: number;
  averageLatencyMs: number | null;
  p95LatencyMs: number | null;
  p95TtftMs: number | null;
  cacheHitRate: number;
  averageTokensPerRequest: number;
};

export type UsageSummaryMetrics = {
  requestCount: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  cachedTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  cacheHitRate?: number;
  estimatedCost: number;
  averageCostPerCall: number;
  successRate: number;
  failureCount: number;
  averageLatencyMs: number | null;
  p95LatencyMs: number | null;
  p95TtftMs: number | null;
  rpm30m: number;
  tpm30m: number;
};

export type UsageSummaryDelta = {
  hasComparison: boolean;
  requestCount: number;
  totalTokens: number;
  estimatedCost: number;
};

export type UsageApiKeyContextRow = {
  id: string;
  provider?: string;
  account?: string;
  authIndex?: string;
  source?: string;
  sourceHash?: string;
  requestCount: number;
  successCount: number;
  failureCount: number;
  successRate: number;
  failureRate: number;
  totalTokens: number;
  estimatedCost: number;
  averageLatencyMs: number | null;
  lastSeenMs?: number;
};

export type UsageRankRow = {
  id: string;
  label: string;
  model?: string;
  apiKeyHash?: string;
  apiKeyCopyValue?: string;
  provider?: string;
  authFile?: string;
  authIndex?: string;
  source?: string;
  sourceHash?: string;
  account?: string;
  projectId?: string;
  requestCount: number;
  successCount: number;
  failureCount: number;
  successRate: number;
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  cachedTokens: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  cacheHitTokens?: number;
  cacheHitInputTokens?: number;
  cacheHitRate?: number;
  estimatedCost: number;
  averageLatencyMs: number | null;
  lastSeenMs?: number;
  share: number;
  contexts?: UsageApiKeyContextRow[];
  models?: UsageRankRow[];
};

export type UsageProviderRow = {
  id: string;
  label: string;
  filterProvider?: string;
  requestCount: number;
  successCount: number;
  failureCount: number;
  successRate: number;
  cacheRate: number;
  totalTokens: number;
  estimatedCost: number;
  averageLatencyMs: number | null;
  requestShare: number;
  costShare: number;
  tokenShare: number;
  share: number;
  models: UsageRankRow[];
};

export type UsageEntityTrendSeries = {
  id: string;
  label: string;
  color: string;
  points: Array<{
    bucketMs: number;
    label: string;
    value: number;
  }>;
};

export type UsageCredentialTimelinePoint = {
  id: string;
  label: string;
  bucketMs: number;
  bucketLabel: string;
  requestCount: number;
  totalTokens: number;
  estimatedCost: number;
};

export type UsageApiKeyTimelinePoint = {
  apiKeyHash: string;
  bucketMs: number;
  bucketLabel: string;
  requestCount: number;
  totalTokens: number;
  estimatedCost: number;
};

export type UsageKeyAnomalyRow = {
  id: string;
  label: string;
  severity: 'low' | 'medium' | 'high';
  reasonKey: string;
  triggeredAtMs: number | null;
  row: UsageRankRow;
};

export type UsageHeatmapPoint = {
  weekday: number;
  hour: number;
  requestCount: number;
  successCount: number;
  failureCount: number;
  totalTokens: number;
  estimatedCost: number;
  failureRate: number;
  inRange?: boolean;
  beforeStorage?: boolean;
  pricedCalls?: number;
  modelContributors?: UsageHeatmapContributor[];
  apiKeyContributors?: UsageHeatmapContributor[];
  providerContributors?: UsageHeatmapContributor[];
};

export type UsageHeatmapContributor = {
  key: string;
  label: string;
  requestCount: number;
  successCount: number;
  failureCount: number;
  totalTokens: number;
  estimatedCost: number;
  failureRate: number;
  share: number;
};

export type UsageHeatmapChartDatum = [
  hour: number,
  weekday: number,
  visualValue: number,
  requestCount: number,
  successCount: number,
  failureCount: number,
  totalTokens: number,
  estimatedCost: number,
  failureRate: number,
];

export type UsageHeatmapCellSelection = {
  weekday: number;
  hour: number;
};

export type UsageHeatmapCellDetail = {
  point: UsageHeatmapPoint;
  metricValue: number;
  overallBaseline: number;
  weekdayBaseline: number;
  hourBaseline: number;
  overallDelta: number;
  weekdayDelta: number;
  hourDelta: number;
  rank: number;
  totalCells: number;
};

export type UsageHeatmapCellSample = {
  sampleCount: number;
  dateKeys: string[];
  dateLabels: string[];
  overflowCount: number;
  slots?: Array<{
    dateKey: string;
    fromMs: number;
    toMs: number;
  }>;
};

export type UsageHeatmapDateOption = {
  key: string;
  label: string;
  fromMs: number;
  toMs: number;
  sampleWindowCount: number;
};

export type UsageHeatmapRangeContext = {
  fromLabel: string;
  toLabel: string;
  rangeLabel: string;
  dayCount: number;
  sampleWindowCount: number;
  dateOptions: UsageHeatmapDateOption[];
  cellSamples: Record<string, UsageHeatmapCellSample>;
};

export type UsageHeatmapHighlight = {
  id: string;
  point: UsageHeatmapPoint;
  metric: UsageHeatmapMetricKey;
  value: number;
};

export type UsageHeatmapHighlights = {
  requestPeaks: UsageHeatmapHighlight[];
  costPeaks: UsageHeatmapHighlight[];
  failureRisks: UsageHeatmapHighlight[];
};

export type UsageServerAnomaly = {
  bucketMs: number;
  bucketEndMs: number;
  label: string;
  severity: 'low' | 'medium' | 'high' | string;
  metricKeys: string[];
  requestCount: number;
  totalTokens: number;
  estimatedCost: number;
  failureRate: number;
  requestChange: number;
  costChange: number;
  tokensPerRequestChange: number;
  cacheHitRateChange: number;
  failureRateChange: number;
  latencyP95Change: number;
};

export type UsageDrilldownEvent = {
  requestId: string;
  eventHash: string;
  timestampMs: number;
  model: string;
  apiKeyHash: string;
  apiKeyLabel: string;
  source: string;
  authIndex: string;
  provider: string;
  endpoint: string;
  totalTokens: number;
  estimatedCost: number;
  latencyMs: number | null;
  ttftMs: number | null;
  failed: boolean;
  failStatusCode: number | null;
  failSummary: string;
  headerErrorKind: string;
  headerErrorCode: string;
  headerTraceId: string;
  headerQuotaPlanType: string;
  headerQuotaUsedPercent: number | null;
  headerQuotaRecoverAtMs: number | null;
};

export type UsageAnomaly = {
  key:
    | 'request_spike'
    | 'cost_spike'
    | 'token_per_request_spike'
    | 'cache_hit_drop'
    | 'failure_rate_spike'
    | 'latency_spike';
  labelKey: string;
  delta: number;
};

export type UsageAnomalyAnalysis = {
  point: UsageTimelinePoint;
  previousPoint: UsageTimelinePoint | null;
  anomalies: UsageAnomaly[];
  changes: Record<
    | UsageMetricKey
    | 'cacheCreationTokens'
    | 'cacheHitRate'
    | 'averageTokensPerRequest'
    | 'failureRate'
    | 'averageLatencyMs',
    number
  >;
  causeKeys: string[];
};

export type UsageModelKeyDistributionRow = {
  id: string;
  label: string;
  totalTokens: number;
  share: number;
};

export type UsageApiKeyDisplayMap = ReadonlyMap<string, ApiKeyDisplayInfo>;

export type UsageSourceInfoMap = ReturnType<typeof buildSourceInfoMap>;

export type UsageCredentialDisplayContext = {
  authMetaMap: Map<string, MonitoringAuthMeta>;
  authFileMap: Map<string, CredentialInfo>;
  sourceInfoMap: UsageSourceInfoMap;
  channelByAuthIndex: Map<string, MonitoringChannelMeta>;
};

export type UsageSelectedFilterKey =
  | 'model'
  | 'apiKeyHash'
  | 'provider'
  | 'authFile'
  | 'credential'
  | 'clientCategory'
  | 'minLatencyMs'
  | 'cacheStatus'
  | 'status';
