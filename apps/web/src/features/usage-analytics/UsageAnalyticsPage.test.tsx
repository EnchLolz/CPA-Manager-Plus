import { act } from 'react';
import { create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { EChartsView } from '@/components/charts/EChartsView';
import { Select } from '@/components/ui/Select';
import { MultiSelect } from '@/components/ui/MultiSelect';
import { UsageCoverageWarning } from '@/components/usage/UsageCoverageWarning';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import type { UseUsageAnalyticsReturn } from './hooks/useUsageAnalytics';
import { buildUsageAnalyticsCsvExport } from './model/csvExport';
import type {
  CubeEntityRow,
  CubeHeadlineMetrics,
  CubeTokenAnatomy,
  CubeTrendResult,
  KeyModelCompositionResult,
  SankeyFlowResult,
} from './model/cubePivot';
import {
  USAGE_ANALYTICS_DEFAULT_FILTERS,
  buildUsageHeatmapRangeContext,
  type UsageHeatmapCellDetail,
  type UsageHeatmapPoint,
} from './usageAnalyticsModel';
import { UsageAnalyticsPage } from './UsageAnalyticsPage';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    navigate: vi.fn(),
    copyToClipboard: vi.fn(async () => true),
    downloadBlob: vi.fn(),
    translationCalls: [] as Array<[string, Record<string, unknown> | undefined]>,
    usageState: null as unknown,
    monitoringSwitch: {
      enabled: false,
      loaded: true,
      saving: false,
      failed: false,
      writable: true,
      setEnabled: vi.fn(async () => {}),
    },
  },
}));

vi.mock('react-router-dom', () => ({
  useNavigate: () => mocks.navigate,
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    i18n: { language: 'en' },
    t: (key: string, options?: Record<string, unknown>) => {
      mocks.translationCalls.push([key, options]);
      if (!options) return key;
      return Object.entries(options).reduce(
        (value, [name, replacement]) => value.replace(`{{${name}}}`, String(replacement)),
        key
      );
    },
  }),
}));

vi.mock('./hooks/useUsageAnalytics', () => ({
  useUsageAnalytics: () => mocks.usageState,
}));

vi.mock('@/utils/download', () => ({
  downloadBlob: (options: unknown) => mocks.downloadBlob(options),
}));

vi.mock('@/hooks/useRequestMonitoringSwitch', () => ({
  useRequestMonitoringSwitch: () => mocks.monitoringSwitch,
}));

vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: mocks.copyToClipboard,
}));
vi.mock('@/components/ui/Drawer', () => ({
  Drawer: ({
    open,
    title,
    footer,
    children,
  }: {
    open: boolean;
    title?: unknown;
    footer?: unknown;
    children?: unknown;
  }) =>
    open ? (
      <div data-testid="entity-detail-drawer">
        <div>{title as never}</div>
        <div>{children as never}</div>
        <div>{footer as never}</div>
      </div>
    ) : null,
}));


const getText = (node: ReactTestInstance): string =>
  node.children
    .map((child) => {
      if (typeof child === 'string' || typeof child === 'number') return String(child);
      return getText(child);
    })
    .join('');

const renderPage = () => {
  let renderer!: ReactTestRenderer;
  act(() => {
    renderer = create(<UsageAnalyticsPage />);
  });
  return renderer;
};

const findHostButtonByText = (renderer: ReactTestRenderer, text: string) => {
  const button = renderer.root.findAllByType('button').find((node) => getText(node).includes(text));
  if (!button) throw new Error(`Button not found: ${text}`);
  return button;
};

const clickHostButton = (button: ReactTestInstance) => {
  const onClick = button.props.onClick as
    | ((event?: { preventDefault: () => void; stopPropagation?: () => void }) => void)
    | undefined;
  if (!onClick) throw new Error('Button onClick not found');
  act(() => {
    onClick({ preventDefault: () => {}, stopPropagation: () => {} });
  });
};

const BASE_MS = Date.UTC(2026, 5, 8, 9, 0, 0);
const HOUR_MS = 60 * 60 * 1000;

const createAnatomy = (): CubeTokenAnatomy => ({
  uncachedInput: 500,
  cacheRead: 300,
  cacheWrite: 100,
  regularOutput: 250,
  reasoningOutput: 50,
  totalWithCache: 1200,
  netTokens: 900,
  cacheHitRate: 300 / 900,
  reasoningShare: 50 / 300,
  segments: [
    { key: 'cacheRead', tokens: 300, shareAll: 0.25, shareNet: 0 },
    { key: 'cacheWrite', tokens: 100, shareAll: 100 / 1200, shareNet: 100 / 900 },
    { key: 'uncachedInput', tokens: 500, shareAll: 500 / 1200, shareNet: 500 / 900 },
    { key: 'regularOutput', tokens: 250, shareAll: 250 / 1200, shareNet: 250 / 900 },
    { key: 'reasoningOutput', tokens: 50, shareAll: 50 / 1200, shareNet: 50 / 900 },
  ],
});

const createCubeEntity = (overrides: Partial<CubeEntityRow> = {}): CubeEntityRow => ({
  dimension: 'model',
  id: 'gpt-4o',
  rawKey: 'gpt-4o',
  filterValue: 'gpt-4o',
  label: 'gpt-4o',
  canDrill: true,
  calls: 12,
  successCalls: 11,
  failedCalls: 1,
  successRate: 11 / 12,
  totalTokens: 1200,
  inputTokens: 900,
  outputTokens: 300,
  reasoningTokens: 50,
  uncachedInputTokens: 500,
  cacheReadTokens: 300,
  cacheCreationTokens: 100,
  regularOutputTokens: 250,
  cacheHitRate: 300 / 900,
  reasoningShare: 50 / 300,
  costUsdRaw: 1.25,
  costUsd: 1.25,
  pricedCalls: 12,
  costPerCall: 1.25 / 12,
  avgLatencyMs: 250,
  latencySamples: 12,
  avgTtftMs: 90,
  ttftSamples: 12,
  avgStreamTps: 42,
  streamCalls: 12,
  share: 1,
  requestShare: 1,
  tokenShare: 1,
  costShare: 1,
  sparkline: [5, 7],
  anatomy: createAnatomy(),
  relatedBreakdown: [
    {
      id: 'codex',
      label: 'codex',
      calls: 12,
      failedCalls: 1,
      successRate: 11 / 12,
      totalTokens: 1200,
      costUsd: 1.25,
      avgLatencyMs: 250,
      share: 1,
    },
  ],
  ...overrides,
});

const createHeadlineMetrics = (
  overrides: Partial<CubeHeadlineMetrics> = {}
): CubeHeadlineMetrics => ({
  calls: 12,
  successCalls: 11,
  failedCalls: 1,
  successRate: 11 / 12,
  totalTokens: 1200,
  inputTokens: 900,
  outputTokens: 300,
  reasoningTokens: 50,
  costUsdRaw: 1.25,
  costUsd: 1.25,
  pricedCalls: 12,
  pricedRatio: 1,
  isPartialPricing: false,
  pricingUnavailable: false,
  historicalBandingPartial: false,
  avgLatencyMs: 250,
  latencySamples: 12,
  avgTtftMs: 90,
  ttftSamples: 12,
  avgStreamTps: 42,
  streamCalls: 12,
  comparisonAvailable: true,
  baselineMode: 'robust',
  comparisons: {
    costUsd: { current: 1.25, previous: 1, baseline: 1, delta: 0.25, delta_pct: 25, kind: 'normal' },
    totalTokens: { current: 1200, previous: 1000, baseline: 1000, delta: 200, delta_pct: 20, kind: 'normal' },
    calls: { current: 12, previous: 10, baseline: 10, delta: 2, delta_pct: 20, kind: 'normal' },
    avgLatencyMs: { current: 250, previous: 260, baseline: 260, delta: -10, delta_pct: -3.8, kind: 'normal' },
  },
  ...overrides,
});

const createTrendSeries = (metric: 'cost' | 'tokens' | 'calls' | 'latency' = 'cost'): CubeTrendResult => ({
  metric,
  groupBy: 'total',
  granularity: 'hour',
  buckets: [BASE_MS, BASE_MS + HOUR_MS],
  bucketLabels: ['06/08 09:00', '06/08 10:00'],
  series: [
    {
      id: 'total',
      label: 'Total',
      filterValue: 'total',
      isOther: false,
      values: metric === 'latency' ? [240, 260] : [0.5, 0.75],
      callsByBucket: [5, 7],
      tokensByBucket: [500, 700],
      costByBucket: [0.5, 0.75],
      pricedCallsByBucket: [5, 7],
      totalValue: metric === 'latency' ? 250 : 1.25,
    },
  ],
  comparisonValues: [0.4, 0.6],
});

const createUsageState = (
  overrides: Partial<UseUsageAnalyticsReturn> = {}
): UseUsageAnalyticsReturn => {
  const modelEntity = createCubeEntity();
  const providerEntity = createCubeEntity({
    dimension: 'provider',
    id: 'codex',
    rawKey: 'Codex',
    filterValue: 'codex',
    label: 'Codex',
  });
  const apiKeyEntity = createCubeEntity({
    dimension: 'apiKey',
    id: 'abcdef1234567890',
    rawKey: 'abcdef1234567890',
    filterValue: 'abcdef1234567890',
    label: 'sha256:abcdef12',
    apiKeyCopyValue: 'sk-client-key-original',
  });
  const credentialEntity = createCubeEntity({
    dimension: 'credential',
    id: 'auth-idx-1',
    rawKey: 'auth-idx-1',
    filterValue: 'auth-idx-1',
    label: 'Codex Primary',
    provider: 'codex',
    account: 'ops@example.com',
    authIndex: 'auth-idx-1',
    authFile: 'codex.json',
  });

  const bounds = {
    fromMs: BASE_MS - HOUR_MS,
    toMs: BASE_MS + 2 * HOUR_MS,
  };
  const heatmapPoint: UsageHeatmapPoint = {
    weekday: 1,
    hour: 9,
    requestCount: 12,
    successCount: 11,
    failureCount: 1,
    totalTokens: 1200,
    estimatedCost: 1.25,
    failureRate: 1 / 12,
    modelContributors: [
      {
        key: 'gpt-4o',
        label: 'gpt-4o',
        requestCount: 12,
        successCount: 11,
        failureCount: 1,
        totalTokens: 1200,
        estimatedCost: 1.25,
        failureRate: 1 / 12,
        share: 1,
      },
    ],
    apiKeyContributors: [
      {
        key: 'abcdef1234567890',
        label: 'abcdef1234567890',
        requestCount: 12,
        successCount: 11,
        failureCount: 1,
        totalTokens: 1200,
        estimatedCost: 1.25,
        failureRate: 1 / 12,
        share: 1,
      },
    ],
    providerContributors: [
      {
        key: 'codex',
        label: 'codex',
        requestCount: 12,
        successCount: 11,
        failureCount: 1,
        totalTokens: 1200,
        estimatedCost: 1.25,
        failureRate: 1 / 12,
        share: 1,
      },
    ],
  };

  const heatmapDetail: UsageHeatmapCellDetail = {
    point: heatmapPoint,
    metricValue: 12,
    overallBaseline: 12,
    weekdayBaseline: 12,
    hourBaseline: 12,
    overallDelta: 0,
    weekdayDelta: 0,
    hourDelta: 0,
    rank: 1,
    totalCells: 1,
  };

  const composition: KeyModelCompositionResult = {
    keys: [
      {
        keyId: apiKeyEntity.id,
        label: apiKeyEntity.label,
        rawKey: apiKeyEntity.rawKey,
        filterValue: apiKeyEntity.filterValue,
        totalCalls: apiKeyEntity.calls,
        totalTokens: apiKeyEntity.totalTokens,
        totalCostUsd: apiKeyEntity.costUsd,
        totalCostUsdRaw: apiKeyEntity.costUsdRaw,
        pricedCalls: apiKeyEntity.pricedCalls,
        isOther: false,
      },
    ],
    models: [{ modelId: 'gpt-4o', label: 'gpt-4o', filterValue: 'gpt-4o', isOther: false }],
    cells: {
      abcdef1234567890: {
        'gpt-4o': {
          calls: 12,
          failedCalls: 1,
          successRate: 11 / 12,
          totalTokens: 1200,
          costUsd: 1.25,
          costUsdRaw: 1.25,
          pricedCalls: 12,
          avgLatencyMs: 250,
          shareOfKey: 1,
        },
      },
    },
    series: [
      {
        modelId: 'gpt-4o',
        label: 'gpt-4o',
        isOther: false,
        values: [1.25],
      },
    ],
  };

  const sankeyFlow: SankeyFlowResult = {
    flowMetric: 'cost',
    totalValue: 1.25,
    nodes: [
      {
        id: 'key:abcdef1234567890',
        column: 0,
        dimension: 'apiKey',
        label: 'sha256:abcdef12',
        rawKey: 'abcdef1234567890',
        filterValue: 'abcdef1234567890',
        isOther: false,
        value: 1.25,
        calls: 12,
        failedCalls: 1,
        totalTokens: 1200,
        costUsd: 1.25,
        share: 1,
      },
      {
        id: 'model:gpt-4o',
        column: 1,
        dimension: 'model',
        label: 'gpt-4o',
        rawKey: 'gpt-4o',
        filterValue: 'gpt-4o',
        isOther: false,
        value: 1.25,
        calls: 12,
        failedCalls: 1,
        totalTokens: 1200,
        costUsd: 1.25,
        share: 1,
      },
      {
        id: 'provider:codex',
        column: 2,
        dimension: 'provider',
        label: 'Codex',
        rawKey: 'Codex',
        filterValue: 'codex',
        isOther: false,
        value: 1.25,
        calls: 12,
        failedCalls: 1,
        totalTokens: 1200,
        costUsd: 1.25,
        share: 1,
      },
    ],
    links: [
      {
        id: 'key:abcdef1234567890->model:gpt-4o',
        sourceId: 'key:abcdef1234567890',
        targetId: 'model:gpt-4o',
        sourceLabel: 'sha256:abcdef12',
        targetLabel: 'gpt-4o',
        value: 1.25,
        calls: 12,
        totalTokens: 1200,
        costUsd: 1.25,
        share: 1,
      },
      {
        id: 'model:gpt-4o->provider:codex',
        sourceId: 'model:gpt-4o',
        targetId: 'provider:codex',
        sourceLabel: 'gpt-4o',
        targetLabel: 'Codex',
        value: 1.25,
        calls: 12,
        totalTokens: 1200,
        costUsd: 1.25,
        share: 1,
      },
    ],
  };

  return {
    activeTab: 'insights',
    setActiveTab: vi.fn(),
    focusHint: null,
    clearFocusHint: vi.fn(),
    filters: USAGE_ANALYTICS_DEFAULT_FILTERS,
    setFilters: vi.fn(),
    resetFilters: vi.fn(),
    clearFilter: vi.fn(),
    toggleFilterDimension: vi.fn(),
    metric: 'cost',
    effectiveMetric: 'cost',
    setMetric: vi.fn(),
    groupBy: 'total',
    setGroupBy: vi.fn(),
    compare: false,
    setCompare: vi.fn(),
    anatomyScope: 'all',
    setAnatomyScope: vi.fn(),
    keyComparisonView: 'table',
    setKeyComparisonView: vi.fn(),
    heatmapMetric: 'requestCount',
    setHeatmapMetric: vi.fn(),
    heatmapScaleMode: 'absolute',
    setHeatmapScaleMode: vi.fn(),
    advancedOpen: false,
    setAdvancedOpen: vi.fn(),
    tpsMode: 'exclude_ttft',
    setTpsMode: vi.fn(),
    perfDimension: 'model',
    setPerfDimension: vi.fn(),
    perfView: 'tps',
    setPerfView: vi.fn(),
    bounds,
    resolvedGranularity: 'hour',
    browserTimeZone: 'UTC',
    loading: false,
    isTransitioning: false,
    clientsLoading: false,
    telemetryLoading: false,
    apiKeyResolutionFailed: false,
    error: '',
    clientsError: '',
    telemetryError: '',
    cubeDataStale: false,
    telemetryDataStale: false,
    heatmapDataStale: false,
    activeDataStale: false,
    analyticsSecurityScopeKey: 'scope:default',
    enabled: true,
    unavailableReason: '',
    lastRefreshedAt: null,
    refresh: vi.fn(),
    apiKeyDisplayMap: new Map(),
    credentialDisplayContext: {
      authMetaMap: new Map(),
      authFileMap: new Map(),
      sourceInfoMap: buildSourceInfoMap({}),
      channelByAuthIndex: new Map(),
    },
    authFiles: ['codex.json'],
    coverage: null,
    cubeCompareMode: 'previous_span',
    pricingUnavailable: false,
    comparisonPricingUnavailable: false,
    isCubeFiltered: false,
    isCubeDimensionFiltered: false,
    cube: null,
    cubeSource: 'cube',
    cubeCoarsened: false,
    cubeResolvedGranularity: 'hour',
    cubeFirstStoredMs: BASE_MS - 12 * HOUR_MS,
    filteredCubeRows: [],
    headlineMetrics: createHeadlineMetrics(),
    tokenAnatomy: createAnatomy(),
    trendSeries: createTrendSeries('cost'),
    latencyTrendSeries: createTrendSeries('latency'),
    rankings: {
      hasPricedCalls: true,
      models: [modelEntity],
      providers: [providerEntity],
      apiKeys: [apiKeyEntity],
      credentials: [credentialEntity],
    },
    keyModelComposition: composition,
    sankeyFlow,
    facetOptions: {
      models: [{ value: 'gpt-4o', label: 'gpt-4o' }],
      providers: [{ value: 'codex', label: 'Codex' }],
      apiKeys: [{ value: 'abcdef1234567890', label: 'sha256:abcdef12' }],
      credentials: [{ value: 'auth-idx-1', label: 'Codex Primary' }],
    },
    clientsData: {
      generated_at_ms: BASE_MS,
      coverage: {
        fact_requests: 12,
        retained_requests: 12,
        retention_start_ms: BASE_MS - 24 * HOUR_MS,
        is_truncated_by_retention: false,
      },
      categories: [
        {
          category: 'ide',
          calls: 10,
          failed_calls: 0,
          success_rate: 98.5,
          total_tokens: 1000,
          avg_latency_ms: 210,
          share_pct: 83.3,
          raw_prefixes: ['Cursor/1.2'],
        },
      ],
    },
    telemetryData: {
      generated_at_ms: BASE_MS,
      tps_mode: 'exclude_ttft',
      dimension: 'model',
      window: {
        from_ms: BASE_MS,
        to_ms: BASE_MS + HOUR_MS,
        timezone: 'UTC',
        requested_granularity: 'hour',
        granularity: 'hour',
        coarsened: false,
      },
      coverage: {
        fact_requests: 12,
        retained_requests: 12,
        retention_start_ms: BASE_MS - 24 * HOUR_MS,
        is_truncated_by_retention: false,
        missing_response_model_calls: 0,
      },
      summary: {
        total_calls: 12,
        failed_calls: 1,
        success_rate: 91.7,
        latency: { samples: 12, sampled: false, avg: 250, p50: 240, p95: 420 },
        ttft: { samples: 10, sampled: false, avg: 110, p50: 105, p95: 180 },
        tps: { samples: 10, sampled: false, avg: 44, p50: 42.0, p95: 68.0 },
      },
      buckets: [
        {
          bucket_ms: BASE_MS,
          calls: 12,
          failed_calls: 1,
          latency_p50_ms: 240,
          latency_p95_ms: 420,
          ttft_p50_ms: 105,
          ttft_p95_ms: 180,
          tps_p50: 42.0,
          tps_p95: 68.0,
          rate_limit_429: 1,
          upstream_5xx: 0,
          stream_truncated: 0,
          force_cooldown: 0,
          other_failed: 0,
        },
      ],
      by_dimension: [],
      model_provider_matrix: [],
      scatter: [],
      movers: { risers: [], fallers: [], baseline_mode: 'unavailable' },
      failure_groups: [],
      substitution_pairs: [],
    },
    summary: {
      requestCount: 12,
      totalTokens: 1200,
      inputTokens: 900,
      outputTokens: 300,
      cachedTokens: 400,
      cacheReadTokens: 300,
      cacheCreationTokens: 100,
      estimatedCost: 1.25,
      averageCostPerCall: 1.25 / 12,
      successRate: 11 / 12,
      failureCount: 1,
      averageLatencyMs: 250,
      p95LatencyMs: 420,
      p95TtftMs: 180,
      rpm30m: 0,
      tpm30m: 0,
    },
    heatmap: [heatmapPoint],
    heatmapFirstStoredMs: BASE_MS - 12 * HOUR_MS,
    heatmapRangeContext: buildUsageHeatmapRangeContext(bounds, 'en', 'UTC'),
    heatmapDateOptions: [
      {
        key: '2026-06-08',
        label: '06/08',
        fromMs: Date.UTC(2026, 5, 8, 0, 0, 0),
        toMs: Date.UTC(2026, 5, 9, 0, 0, 0),
        sampleWindowCount: 24,
      },
    ],
    selectedHeatmapDateKey: 'all',
    selectHeatmapDate: vi.fn(),
    heatmapDateLoading: false,
    heatmapLoaded: true,
    heatmapDateLoaded: true,
    heatmapDateError: '',
    heatmapDateCoverage: null,
    heatmapDetailPricingUnavailable: false,
    selectedHeatmapCell: null,
    selectHeatmapCell: vi.fn(),
    heatmapDetail,
    heatmapHighlights: {
      requestPeaks: [
        { id: 'requestCount-1-9', metric: 'requestCount', value: 12, point: heatmapPoint },
      ],
      costPeaks: [
        { id: 'estimatedCost-1-9', metric: 'estimatedCost', value: 1.25, point: heatmapPoint },
      ],
      failureRisks: [
        { id: 'failureRate-1-9', metric: 'failureRate', value: 1 / 12, point: heatmapPoint },
      ],
    },
    ...overrides,
  };
};

beforeEach(() => {
  mocks.navigate.mockReset();
  mocks.copyToClipboard.mockReset();
  mocks.copyToClipboard.mockResolvedValue(true);
  mocks.downloadBlob.mockReset();
  mocks.translationCalls.length = 0;
  mocks.usageState = createUsageState();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('UsageAnalyticsPage', () => {
  it('renders insights as the default canonical tab with tiles, trend, token anatomy, rankings, key comparison, and sankey flow', () => {
    const renderer = renderPage();
    const text = getText(renderer.root);

    expect(text).toContain('usage_analytics.tab_insights');
    expect(text).toContain('usage_analytics.tab_performance');
    expect(text).toContain('usage_analytics.tab_rhythm');
    expect(text).toContain('usage_analytics.token_anatomy_title');
    expect(text).toContain('usage_analytics.ranking_models_title');
    expect(text).toContain('usage_analytics.ranking_providers_title');
    expect(text).toContain('usage_analytics.ranking_credentials_title');
    expect(text).toContain('usage_analytics.client_attribution_title');
    expect(text).toContain('usage_analytics.key_comparison_title');
    expect(text).toContain('usage_analytics.sankey_title');
  });

  it('switches metrics on clickable HeadlineMetricTiles and disables cost tile when pricing is unavailable', () => {
    const setMetric = vi.fn();
    mocks.usageState = createUsageState({ setMetric });
    let renderer = renderPage();

    const tokensTile = renderer.root.findByProps({ 'data-testid': 'headline-tile-tokens' });
    clickHostButton(tokensTile);
    expect(setMetric).toHaveBeenCalledWith('tokens');
    renderer.unmount();

    mocks.usageState = createUsageState({
      pricingUnavailable: true,
      effectiveMetric: 'tokens',
      headlineMetrics: createHeadlineMetrics({
        pricingUnavailable: true,
        costUsd: null,
        pricedCalls: 0,
        pricedRatio: 0,
      }),
    });
    renderer = renderPage();
    const costTile = renderer.root.findByProps({ 'data-testid': 'headline-tile-cost' });
    expect(costTile.props.disabled).toBe(true);
    expect(getText(costTile)).toContain('—');
    expect(getText(costTile)).toContain('usage_analytics.pricing_unavailable_short');
    expect(getText(costTile)).not.toContain('$0.00');
  });

  it('shows partial pricing badge on cost tile using truncated percent formatting (never 100%)', () => {
    mocks.usageState = createUsageState({
      headlineMetrics: createHeadlineMetrics({
        isPartialPricing: true,
        calls: 10000,
        pricedCalls: 9997,
        pricedRatio: 0.9997,
      }),
    });
    const renderer = renderPage();
    const badge = renderer.root.findByProps({ 'data-testid': 'partial-pricing-badge' });
    expect(getText(badge)).toContain('usage_analytics.partial_pricing_badge');
    // Badge and price-attention accessory share one non-overlapping corner row.
    const corner = badge.parent;
    expect(corner).not.toBeNull();
    expect(getText(corner!)).toContain('usage_analytics.partial_pricing_badge');
    expect(mocks.translationCalls).toContainEqual([
      'usage_analytics.partial_pricing_badge',
      { percent: '99.9' },
    ]);
  });

  it('hides compare toggle and granularity badge on rhythm tab, and renders transition indicator', () => {
    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      bounds: { fromMs: BASE_MS, toMs: BASE_MS + 2 * 24 * HOUR_MS },
    });
    let renderer = renderPage();
    expect(
      renderer.root
        .findAllByType('button')
        .filter((b) => b.props['data-testid'] === 'usage-analytics-compare-toggle')
    ).toHaveLength(0);
    expect(getText(renderer.root)).not.toContain('usage_analytics.resolved_granularity');
    expect(
      renderer.root.findByProps({ 'data-testid': 'heatmap-sparse-range-notice' })
    ).toBeDefined();
    const switchBtn = renderer.root.findByProps({ 'data-testid': 'heatmap-switch-month-btn' });
    clickHostButton(switchBtn);
    expect((mocks.usageState as UseUsageAnalyticsReturn).setFilters).toHaveBeenCalledWith({
      timeRange: 'this_month',
    });
    renderer.unmount();

    mocks.usageState = createUsageState({
      activeTab: 'performance',
    });
    renderer = renderPage();
    expect(
      renderer.root
        .findAllByType('button')
        .filter((b) => b.props['data-testid'] === 'usage-analytics-compare-toggle')
    ).toHaveLength(0);
    renderer.unmount();

    mocks.usageState = createUsageState({
      activeTab: 'insights',
      isTransitioning: true,
      cubeCompareMode: 'same_time_previous_day',
    });
    renderer = renderPage();
    expect(
      renderer.root
        .findAllByType('button')
        .filter((b) => b.props['data-testid'] === 'usage-analytics-compare-toggle')
    ).toHaveLength(1);
    expect(
      renderer.root.findByProps({ 'data-testid': 'usage-analytics-transitioning-indicator' })
    ).toBeDefined();
    expect(getText(renderer.root)).toContain('usage_analytics.vs_same_time_yesterday');
  });

  it('hides empty drawer identity section for model entities and shows compact KPI grid', () => {
    const modelWithoutIdentity = createCubeEntity({
      dimension: 'model',
      provider: undefined,
      account: undefined,
      authFile: undefined,
    });
    mocks.usageState = createUsageState({
      rankings: {
        hasPricedCalls: true,
        models: [modelWithoutIdentity],
        providers: [],
        apiKeys: [],
        credentials: [],
      },
    });
    const renderer = renderPage();
    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    expect(renderer.root.findByProps({ 'data-testid': 'drawer-kpi-grid' })).toBeDefined();
    expect(getText(renderer.root)).not.toContain('usage_analytics.drawer_identity_section');
    expect(renderer.root.findByProps({ 'data-testid': 'drawer-related-list' })).toBeDefined();
  });

  it('toggles TokenAnatomyStrip between all and net views', () => {
    const setAnatomyScope = vi.fn();
    mocks.usageState = createUsageState({ setAnatomyScope });
    const renderer = renderPage();

    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.anatomy_scope_net'));
    expect(setAnatomyScope).toHaveBeenCalledWith('net');
  });

  it('renders ClientAttributionCard retention caption, inline redacted raw_prefixes (top 3), and opens EntityDetailDrawer with 0..100 success rate', () => {
    const toggleFilterDimension = vi.fn();
    mocks.usageState = createUsageState({
      toggleFilterDimension,
      clientsData: {
        generated_at_ms: BASE_MS,
        coverage: {
          fact_requests: 20,
          retained_requests: 10,
          retention_start_ms: BASE_MS - 48 * HOUR_MS,
          is_truncated_by_retention: true,
        },
        categories: [
          {
            category: 'ide',
            calls: 10,
            failed_calls: 0,
            success_rate: 98.5,
            total_tokens: 1000,
            avg_latency_ms: 210,
            share_pct: 100,
            raw_prefixes: ['Cursor/1.2.3', 'omp/19.0.0', 'codex-tui/0.166.0', 'hidden/4.0.0'],
          },
        ],
      },
    });

    const renderer = renderPage();
    const card = renderer.root.findByProps({ 'data-testid': 'client-attribution-card' });
    const cardText = getText(card);
    expect(cardText).toContain('usage_analytics.client_retention_truncated');
    expect(cardText).toContain('98.5%');
    expect(cardText).not.toContain('9850.0%');
    expect(cardText).toContain('Cursor/1.2.3');
    expect(cardText).toContain('omp/19.0.0');
    expect(cardText).toContain('codex-tui/0.166.0');
    expect(cardText).not.toContain('hidden/4.0.0');

    const rowBtn = renderer.root.findByProps({ 'data-testid': 'client-category-row-ide' });
    expect(rowBtn.props.title).toContain('Cursor/1.2.3');
    expect(rowBtn.props.title).toContain('hidden/4.0.0');
    clickHostButton(rowBtn);
    expect(toggleFilterDimension).toHaveBeenCalledWith('clientCategory', 'ide');
    const inspectBtn = card.findByProps({
      'aria-label': 'usage_analytics.inspect_entity_aria',
    });
    clickHostButton(inspectBtn);

    const drawerText = getText(renderer.root);
    expect(drawerText).toContain('98.5% usage_analytics.success_short');
    expect(drawerText).not.toContain('9850.0%');
  });

  it('copies API key safely, hides copy without apiKeyCopyValue, switches views, and renders drawer drilldown', async () => {
    const usageState = createUsageState();
    mocks.usageState = usageState;
    let renderer = renderPage();

    const copyBtn = renderer.root
      .findAllByType('button')
      .find((node) => node.props['aria-label'] === 'usage_analytics.copy_api_key');
    if (!copyBtn) throw new Error('Copy button not found');
    clickHostButton(copyBtn);
    await act(async () => Promise.resolve());
    expect(mocks.copyToClipboard).toHaveBeenCalledWith('sk-client-key-original');
    expect(usageState.toggleFilterDimension).not.toHaveBeenCalled();

    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.key_view_matrix'));
    expect(usageState.setKeyComparisonView).toHaveBeenCalledWith('matrix');

    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.drawer_narrow_filter'));
    expect(usageState.toggleFilterDimension).toHaveBeenCalledWith('model', 'gpt-4o');

    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.view_monitoring_details'));
    expect(mocks.navigate).toHaveBeenCalledWith(expect.stringContaining('/monitoring?'));
    expect(mocks.navigate).toHaveBeenCalledWith(expect.stringContaining('model=gpt-4o'));
    renderer.unmount();

    const noCopyKey = createCubeEntity({
      dimension: 'apiKey',
      id: 'hash-2',
      rawKey: 'hash-2',
      filterValue: 'hash-2',
      label: 'Prod (cpamp_sk_…2f85)',
      apiKeyCopyValue: undefined,
    });
    mocks.usageState = createUsageState({
      rankings: {
        hasPricedCalls: true,
        models: [],
        providers: [],
        apiKeys: [noCopyKey],
        credentials: [],
      },
    });
    renderer = renderPage();
    expect(
      renderer.root.findAllByType('button').some((node) => node.props['aria-label'] === 'usage_analytics.copy_api_key')
    ).toBe(false);
  });

  it('renders interactive filter chip bar with narrowed count when filters are active', () => {
    const clearFilter = vi.fn();
    mocks.usageState = createUsageState({
      clearFilter,
      isCubeDimensionFiltered: true,
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        model: 'gpt-4o',
        credential: 'auth-idx-1',
      },
    });

    const renderer = renderPage();
    const chipBar = renderer.root.findByProps({ 'data-testid': 'active-filter-chip-bar' });
    expect(getText(chipBar)).toContain('usage_analytics.narrowed_filter_count');
    clickHostButton(chipBar.findAllByType('button')[0]);
    expect(clearFilter).toHaveBeenCalled();
  });

  it('renders PerformanceTab phase-3 telemetry KPIs, ECharts charts, and stability/substitution workspaces', () => {
    mocks.usageState = createUsageState({ activeTab: 'performance' });
    const renderer = renderPage();
    const text = getText(renderer.root);

    expect(text).toContain('usage_analytics.telemetry_kpi_tps_p50');
    expect(text).toContain('usage_analytics.telemetry_kpi_ttft_p50');
    expect(text).toContain('usage_analytics.telemetry_kpi_latency_p50');
    expect(text).toContain('42.0 tok/s');
    expect(text).toContain('91.7%');
    expect(renderer.root.findAllByType(EChartsView).length).toBeGreaterThanOrEqual(2);
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-movers-panel' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'stability-lanes-panel' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'substitution-pairs-panel' })).toBeDefined();
  });

  it('preserves active credential and searchQuery when drilling down from EntityDetailDrawer and HeatmapDetailPanel', () => {
    const rangeStart = Date.UTC(2026, 5, 8, 9, 0, 0);
    const bounds = { fromMs: rangeStart, toMs: rangeStart + HOUR_MS };
    const rangeContext = buildUsageHeatmapRangeContext(bounds, 'en', 'UTC');
    const authMetaMap = new Map([
      [
        'auth-idx-1',
        {
          authIndex: 'auth-idx-1',
          label: 'Codex Primary',
          provider: 'codex',
          account: 'acct-1',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: 'pro',
          updatedAt: '2026-07-01T00:00:00Z',
        },
      ],
    ]);
    const authFileMap = new Map([['auth-idx-1', { name: 'codex-primary.json', type: 'codex' }]]);
    mocks.usageState = createUsageState({
      bounds,
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        credential: 'prod-backup',
        searchQuery: 'prod',
      },
    });
    let renderer = renderPage();
    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.view_monitoring_details'));
    const drawerUrl = mocks.navigate.mock.calls[mocks.navigate.mock.calls.length - 1]?.[0] as string;
    const drawerParams = new URLSearchParams(drawerUrl.split('?')[1]);
    expect(drawerParams.get('model')).toBe('gpt-4o');
    expect(drawerParams.get('search')).toBe('prod prod-backup');
    renderer.unmount();

    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      bounds,
      heatmapRangeContext: rangeContext,
      selectedHeatmapCell: { weekday: 1, hour: 9 },
      filters: {
        ...USAGE_ANALYTICS_DEFAULT_FILTERS,
        credential: 'auth-idx-1',
        searchQuery: 'prod',
      },
      credentialDisplayContext: {
        authMetaMap,
        authFileMap,
        sourceInfoMap: buildSourceInfoMap({}),
        channelByAuthIndex: new Map(),
      },
    });
    renderer = renderPage();
    clickHostButton(renderer.root.findByProps({ 'data-testid': 'heatmap-view-monitoring-btn' }));
    const heatmapUrl = mocks.navigate.mock.calls[mocks.navigate.mock.calls.length - 1]?.[0] as string;
    const heatmapParams = new URLSearchParams(heatmapUrl.split('?')[1]);
    expect(heatmapParams.get('auth_index')).toBe('auth-idx-1');
    expect(heatmapParams.get('auth_file')).toBe('codex-primary.json');
    expect(heatmapParams.get('search')).toBe('prod');
  });

  it('hides CubeTrendChart comparison overlay and legend toggle when cost pricing is unavailable', () => {
    mocks.usageState = createUsageState({
      compare: true,
      metric: 'cost',
      pricingUnavailable: true,
      trendSeries: {
        ...createTrendSeries('cost'),
        comparisonValues: [1.1, 1.3],
      },
    });
    const renderer = renderPage();
    const trendChart = renderer.root.findAllByType(EChartsView)[0];
    expect(trendChart.props.option.series).toHaveLength(1);
    expect(
      renderer.root
        .findAllByType('button')
        .some((b) => getText(b).includes('usage_analytics.show_legend'))
    ).toBe(false);
  });

  it('distinguishes pre-storage heatmap cells from zero traffic and drills down to monitoring with exact bounds', () => {
    const beforeStorageCell = { weekday: 1, hour: 9 };
    const rangeStart = Date.UTC(2026, 5, 8, 9, 0, 0);
    const bounds = { fromMs: rangeStart, toMs: rangeStart + HOUR_MS };
    const rangeContext = buildUsageHeatmapRangeContext(bounds, 'en', 'UTC');

    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      bounds,
      heatmapRangeContext: rangeContext,
      heatmapFirstStoredMs: rangeStart + 2 * HOUR_MS,
      selectedHeatmapCell: beforeStorageCell,
      heatmap: [],
      heatmapDetail: null,
    });

    let renderer = renderPage();
    expect(getText(renderer.root)).toContain('usage_analytics.heatmap_before_first_stored_detail');
    const drillBtn = renderer.root.findByProps({ 'data-testid': 'heatmap-view-monitoring-btn' });
    clickHostButton(drillBtn);
    expect(mocks.navigate).toHaveBeenCalledWith(
      `/monitoring?from_ms=${rangeStart}&to_ms=${rangeStart + HOUR_MS}`
    );
    renderer.unmount();

    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      bounds,
      heatmapRangeContext: rangeContext,
      heatmapFirstStoredMs: rangeStart - HOUR_MS,
      selectedHeatmapCell: beforeStorageCell,
      heatmap: [],
      heatmapDetail: null,
    });
    renderer = renderPage();
    expect(getText(renderer.root)).toContain('usage_analytics.heatmap_zero_traffic_detail');
  });

  it('renders MonitoringPausedNotice, coarsened/partial-banding banners, error/empty states, and CSV export', async () => {
    mocks.usageState = createUsageState({
      unavailableReason: 'monitoring_disabled',
      cubeCoarsened: true,
      cubeResolvedGranularity: 'day',
      headlineMetrics: createHeadlineMetrics({
        calls: 0,
        totalTokens: 0,
        historicalBandingPartial: true,
      }),
    });

    const renderer = renderPage();
    const text = getText(renderer.root);
    expect(text).toContain('usage_analytics.monitoring_paused_title');
    expect(text).toContain('usage_analytics.empty_title');
    expect(renderer.root.findByProps({ 'data-testid': 'cube-coarsened-banner' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'cube-partial-banding-banner' })).toBeDefined();

    clickHostButton(
      renderer.root.findByProps({ 'data-testid': 'usage-analytics-enable-request-monitoring' })
    );
    expect(mocks.monitoringSwitch.setEnabled).toHaveBeenCalledWith(true);

    const exportBtn = renderer.root.findByProps({ 'data-testid': 'usage-analytics-export-csv' });
    clickHostButton(exportBtn);
    expect(mocks.downloadBlob).toHaveBeenCalledTimes(1);
    const call = mocks.downloadBlob.mock.calls[0]?.[0] as { filename: string; blob: Blob };
    expect(call.filename).toBe('usage-analytics-insights-today.csv');
    const expected = buildUsageAnalyticsCsvExport({
      activeTab: 'insights',
      timeline: [],
      modelRows: [],
      apiKeyRows: [],
      credentialRows: [],
      providerRows: [],
      heatmap: [],
      cubeApiKeyRows: (mocks.usageState as UseUsageAnalyticsReturn).rankings.apiKeys,
      cubeModelRows: (mocks.usageState as UseUsageAnalyticsReturn).rankings.models,
      cubeProviderRows: (mocks.usageState as UseUsageAnalyticsReturn).rankings.providers,
      cubeCredentialRows: (mocks.usageState as UseUsageAnalyticsReturn).rankings.credentials,
      pricingUnavailable: false,
      timeRange: 'today',
    });
    expect(expected?.content.startsWith('\uFEFF')).toBe(true);

    mocks.usageState = createUsageState({
      error: 'cube fetch failed',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(getText(renderer.root)).toContain('cube fetch failed');
  });

  it('uses dedicated storage keys for page and selected-date coverage warnings and retains empty heatmap snapshot', () => {
    const coverage = {
      scope: 'time_range' as const,
      mode: 'raw' as const,
      raw_complete: false,
      core_aggregate_used: false,
      raw_event_count: 2,
      raw_deleted_event_count: 1,
      min_deleted_timestamp_ms: 1,
      max_deleted_timestamp_ms: 2,
      fidelity_limitations: [],
    };
    const state = createUsageState({
      activeTab: 'rhythm',
      coverage,
      selectedHeatmapCell: { weekday: 1, hour: 9 },
      selectedHeatmapDateKey: '2026-06-08',
      heatmapDateLoaded: true,
      heatmapDetail: null,
      heatmapDateCoverage: { ...coverage, pricing_unavailable: true },
      heatmapDetailPricingUnavailable: true,
    });
    mocks.usageState = state;
    const renderer = renderPage();
    const warnings = renderer.root.findAllByType(UsageCoverageWarning);
    expect(warnings.map((w) => w.props.storageKey)).toEqual([
      'usageAnalytics.coverage_warning_dismissed',
      'usageAnalytics.heatmap_coverage_warning_dismissed',
    ]);

    state.heatmapDateLoading = true;
    act(() => renderer.update(<UsageAnalyticsPage />));
    expect(getText(renderer.root)).toContain('usage_analytics.heatmap_zero_traffic_detail');

    clickHostButton(findHostButtonByText(renderer, 'usage_analytics.show_advanced_filters'));
    expect(state.setAdvancedOpen).toHaveBeenCalledWith(true);

    mocks.usageState = createUsageState({ advancedOpen: true });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(
      renderer.root
        .findAllByType(Select)
        .some((s) => s.props.ariaLabel === 'usage_analytics.filter_cache_status')
    ).toBe(true);
  });

  it('retains selected key options and sends the complete selection from the toolbar', () => {
    const state = createUsageState({
      filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, apiKeyHash: 'hash-a', apiKeyHashes: ['hash-a', 'hash-stale'] },
    });
    mocks.usageState = state;
    const renderer = renderPage();
    const select = renderer.root.findAllByType(MultiSelect)
      .find((item) => item.props.ariaLabel === 'usage_analytics.filter_api_key');
    expect(select).toBeDefined();
    expect(select!.props.size).toBe('sm');
    expect(select!.props.values).toEqual(['hash-a', 'hash-stale']);
    expect(select!.props.options.map((option: { value: string }) => option.value)).toContain('hash-stale');
    act(() => select!.props.onChange(['hash-a', 'hash-b']));
    expect(state.setFilters).toHaveBeenCalledWith({ apiKeyHash: 'hash-a', apiKeyHashes: ['hash-a', 'hash-b'] });
    act(() => select!.props.onChange([]));
    expect(state.setFilters).toHaveBeenLastCalledWith({ apiKeyHash: 'all', apiKeyHashes: [] });
  });

  it('shows height-matched skeletons on insights cold load and keeps real content when cube data is present', () => {
    mocks.usageState = createUsageState({
      loading: true,
      cube: null,
      error: '',
      isTransitioning: false,
    });
    const renderer = renderPage();
    expect(renderer.root.findByProps({ 'data-testid': 'insights-kpi-skeleton' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'insights-trend-skeleton' })).toBeDefined();
    const rankingSkeleton = renderer.root.findByProps({
      'data-testid': 'insights-ranking-skeleton',
    });
    expect(rankingSkeleton.findAllByProps({ 'data-skeleton-variant': 'list' })).toHaveLength(4);
    expect(renderer.root.findByProps({ 'data-testid': 'insights-table-skeleton' })).toBeDefined();
    expect(renderer.root.findAllByProps({ 'data-testid': 'headline-metric-tiles' })).toHaveLength(0);

    const warmCube = {} as NonNullable<UseUsageAnalyticsReturn['cube']>;
    mocks.usageState = createUsageState({
      loading: true,
      cube: warmCube,
      error: '',
      isTransitioning: false,
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'insights-kpi-skeleton' })).toHaveLength(0);
    expect(renderer.root.findByProps({ 'data-testid': 'headline-metric-tiles' })).toBeDefined();

    mocks.usageState = createUsageState({
      loading: true,
      cube: warmCube,
      error: '',
      isTransitioning: true,
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'insights-kpi-skeleton' })).toHaveLength(0);
    expect(renderer.root.findByProps({ 'data-testid': 'headline-metric-tiles' })).toBeDefined();
  });

  it('shows height-matched skeletons on heatmap cold load and renders real heatmap once data exists', () => {
    const emptySummary = {
      ...createUsageState().summary,
      requestCount: 0,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      failureCount: 0,
    };
    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      loading: true,
      heatmapLoaded: false,
      heatmap: [],
      summary: emptySummary,
      error: '',
    });
    const renderer = renderPage();
    expect(renderer.root.findByProps({ 'data-testid': 'heatmap-kpi-skeleton' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'heatmap-chart-skeleton' })).toBeDefined();

    // Even when an empty range has 0 requests, once heatmapLoaded is true warm revalidation must NOT flash skeletons.
    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      loading: true,
      heatmapLoaded: true,
      heatmap: [],
      summary: emptySummary,
      error: '',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'heatmap-kpi-skeleton' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-testid': 'heatmap-chart-skeleton' })).toHaveLength(0);
    expect(getText(renderer.root)).toContain('usage_analytics.heatmap_title');
  });

  it('stacks page error and distinct telemetryError in one alertStack and deduplicates identical errors', () => {
    mocks.usageState = createUsageState({
      activeTab: 'performance',
      error: 'monitoring meta failed',
      telemetryError: 'telemetry failed',
    });
    const renderer = renderPage();
    const alerts = renderer.root.findAllByProps({ role: 'alert' });
    expect(alerts).toHaveLength(2);
    expect(
      renderer.root.findAllByProps({ 'data-testid': 'telemetry-error-banner' })
    ).toHaveLength(1);
    expect(getText(renderer.root)).toContain('monitoring meta failed');
    expect(getText(renderer.root)).toContain('telemetry failed');

    mocks.usageState = createUsageState({
      activeTab: 'performance',
      error: 'shared failure',
      telemetryError: 'shared failure',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ role: 'alert' })).toHaveLength(1);
    expect(
      renderer.root.findAllByProps({ 'data-testid': 'telemetry-error-banner' })
    ).toHaveLength(0);
  });

  it('closes EntityDetailDrawer on security scope change, tab switch, or cube revocation', () => {
    const warmCube = {} as NonNullable<UseUsageAnalyticsReturn['cube']>;
    mocks.usageState = createUsageState({
      cube: warmCube,
      analyticsSecurityScopeKey: 'scope:a',
    });
    const renderer = renderPage();

    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    expect(renderer.root.findByProps({ 'data-testid': 'entity-detail-drawer' })).toBeDefined();

    mocks.usageState = createUsageState({
      cube: warmCube,
      analyticsSecurityScopeKey: 'scope:b',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'entity-detail-drawer' })).toHaveLength(0);

    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    expect(renderer.root.findByProps({ 'data-testid': 'entity-detail-drawer' })).toBeDefined();

    mocks.usageState = createUsageState({
      cube: warmCube,
      analyticsSecurityScopeKey: 'scope:b',
      activeTab: 'performance',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'entity-detail-drawer' })).toHaveLength(0);

    mocks.usageState = createUsageState({
      cube: warmCube,
      analyticsSecurityScopeKey: 'scope:b',
      activeTab: 'insights',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    clickHostButton(renderer.root.findByProps({ 'data-testid': 'inspect-model-gpt-4o' }));
    expect(renderer.root.findByProps({ 'data-testid': 'entity-detail-drawer' })).toBeDefined();

    mocks.usageState = createUsageState({
      cube: null,
      analyticsSecurityScopeKey: 'scope:b',
      activeTab: 'insights',
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'entity-detail-drawer' })).toHaveLength(0);
  });

  it('disables CSV export and blocks download when activeDataStale or isTransitioning', () => {
    mocks.usageState = createUsageState({ activeDataStale: true });
    const renderer = renderPage();
    const exportBtn = renderer.root.findByProps({ 'data-testid': 'usage-analytics-export-csv' });
    expect(exportBtn.props.disabled).toBe(true);
    clickHostButton(exportBtn);
    expect(mocks.downloadBlob).not.toHaveBeenCalled();

    mocks.usageState = createUsageState({ isTransitioning: true });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    const transitioningBtn = renderer.root.findByProps({
      'data-testid': 'usage-analytics-export-csv',
    });
    expect(transitioningBtn.props.disabled).toBe(true);
    clickHostButton(transitioningBtn);
    expect(mocks.downloadBlob).not.toHaveBeenCalled();
  });

  it('aligns skeleton heights and skips heatmap cold skeleton during transitions', () => {
    mocks.usageState = createUsageState({
      loading: true,
      cube: null,
      error: '',
      isTransitioning: false,
    });
    const renderer = renderPage();
    expect(
      renderer.root.findByProps({ 'data-testid': 'insights-trend-skeleton' }).props.style[
        '--skeleton-chart-height'
      ]
    ).toBe('320px');

    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      loading: true,
      heatmapLoaded: false,
      error: '',
      isTransitioning: false,
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(
      renderer.root.findByProps({ 'data-testid': 'heatmap-chart-skeleton' }).props.style[
        '--skeleton-chart-height'
      ]
    ).toBe('380px');

    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      loading: true,
      heatmapLoaded: false,
      error: '',
      isTransitioning: true,
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'heatmap-chart-skeleton' })).toHaveLength(0);
  });

  it('renders heatmap sub-cent tooltip costs, unpriced em-dash, zero-traffic cells, beforeStorage dashes, and keyboard selector', () => {
    const selectHeatmapCell = vi.fn();
    const rangeStart = Date.UTC(2026, 5, 8, 9, 0, 0);
    const bounds = { fromMs: rangeStart, toMs: rangeStart + 4 * HOUR_MS };
    const rangeContext = buildUsageHeatmapRangeContext(bounds, 'en', 'UTC');
    mocks.usageState = createUsageState({
      activeTab: 'rhythm',
      bounds,
      heatmapMetric: 'estimatedCost',
      heatmapRangeContext: rangeContext,
      selectHeatmapCell,
      heatmap: [
        {
          weekday: 1,
          hour: 9,
          requestCount: 4,
          successCount: 4,
          failureCount: 0,
          totalTokens: 200,
          estimatedCost: 0.002,
          failureRate: 0,
          pricedCalls: 4,
        } as UsageHeatmapPoint,
        {
          weekday: 1,
          hour: 10,
          requestCount: 2,
          successCount: 2,
          failureCount: 0,
          totalTokens: 100,
          estimatedCost: 0,
          failureRate: 0,
          pricedCalls: 0,
        } as UsageHeatmapPoint,
        {
          weekday: 1,
          hour: 11,
          requestCount: 0,
          successCount: 0,
          failureCount: 0,
          totalTokens: 0,
          estimatedCost: 0,
          failureRate: 0,
          beforeStorage: true,
        } as UsageHeatmapPoint,
      ],
    });

    const renderer = renderPage();
    const chart = renderer.root.findByType(EChartsView);
    const formatter = chart.props.option.tooltip.formatter as (params: unknown) => string;
    const seriesData = chart.props.option.series[0].data as Array<
      number[] | { value: number[]; itemStyle?: { borderType?: string } }
    >;
    const subCentDatum = seriesData.find((d) => (Array.isArray(d) ? d[0] : d.value[0]) === 9)!;
    const unpricedDatum = seriesData.find((d) => (Array.isArray(d) ? d[0] : d.value[0]) === 10)!;
    const beforeDatum = seriesData.find((d) => (Array.isArray(d) ? d[0] : d.value[0]) === 11)!;
    const zeroTrafficDatum = seriesData.find((d) => (Array.isArray(d) ? d[0] : d.value[0]) === 12)!;
    expect(formatter({ value: Array.isArray(subCentDatum) ? subCentDatum : subCentDatum.value })).toContain(
      '&lt;$0.01'
    );
    expect(formatter({ value: Array.isArray(unpricedDatum) ? unpricedDatum : unpricedDatum.value })).toContain(
      '—'
    );
    expect(formatter({ value: Array.isArray(zeroTrafficDatum) ? zeroTrafficDatum : zeroTrafficDatum.value })).toContain(
      'usage_analytics.heatmap_zero_traffic'
    );
    if (Array.isArray(beforeDatum)) {
      throw new Error('Expected styled object datum for beforeStorage cell');
    }
    expect(beforeDatum.itemStyle?.borderType).toBe('dashed');
    expect(formatter({ value: beforeDatum.value })).toContain(
      'usage_analytics.heatmap_before_first_stored'
    );
    const keyboardBar = renderer.root.findByProps({ 'data-testid': 'heatmap-keyboard-controls' });
    const slotSelect = keyboardBar.findByType(Select);
    act(() => {
      slotSelect.props.onChange('1-9');
    });
    expect(selectHeatmapCell).toHaveBeenCalledWith({ weekday: 1, hour: 9 });
  });

  it('renders CubeTrendChart for all-zero free traffic and keeps latency null gaps disconnected', () => {
    mocks.usageState = createUsageState({
      metric: 'cost',
      trendSeries: {
        metric: 'cost',
        groupBy: 'total',
        granularity: 'hour',
        buckets: [BASE_MS, BASE_MS + HOUR_MS],
        bucketLabels: ['09:00', '10:00'],
        series: [
          {
            id: 'total',
            label: 'Total',
            filterValue: 'total',
            isOther: false,
            values: [0, 0],
            callsByBucket: [3, 5],
            tokensByBucket: [300, 500],
            costByBucket: [0, 0],
            pricedCallsByBucket: [3, 5],
            totalValue: 0,
          },
        ],
        comparisonValues: null,
      },
    });
    const renderer = renderPage();
    expect(renderer.root.findAllByType(EChartsView).length).toBeGreaterThanOrEqual(1);

    mocks.usageState = createUsageState({
      metric: 'latency',
      compare: true,
      trendSeries: {
        metric: 'latency',
        groupBy: 'total',
        granularity: 'hour',
        buckets: [BASE_MS, BASE_MS + HOUR_MS, BASE_MS + 2 * HOUR_MS],
        bucketLabels: ['09:00', '10:00', '11:00'],
        series: [
          {
            id: 'total',
            label: 'Total',
            filterValue: 'total',
            isOther: false,
            values: [120, null, 200],
            callsByBucket: [1, 0, 2],
            tokensByBucket: [10, 0, 20],
            costByBucket: [0.1, null, 0.2],
            pricedCallsByBucket: [1, 0, 2],
            totalValue: 160,
          },
        ],
        comparisonValues: [100, null, 180],
      },
    });
    act(() => {
      renderer.update(<UsageAnalyticsPage />);
    });
    const latencyChart = renderer.root.findAllByType(EChartsView)[0];
    expect(latencyChart.props.option.series[0].connectNulls).toBe(false);
    expect(latencyChart.props.option.series[1].connectNulls).toBe(false);
  });

  it('switches ranking card sort order via SegmentedTabs group buttons', () => {
    const baseState = createUsageState();
    mocks.usageState = createUsageState({
      rankings: {
        ...baseState.rankings,
        models: [
          createCubeEntity({
            id: 'high-cost-model',
            rawKey: 'high-cost-model',
            filterValue: 'high-cost-model',
            label: 'high-cost-model',
            calls: 2,
            successCalls: 2,
            failedCalls: 0,
            successRate: 1,
            costUsd: 5,
            costUsdRaw: 5,
            costShare: 0.8,
            share: 0.8,
          }),
          createCubeEntity({
            id: 'high-calls-low-sr-model',
            rawKey: 'high-calls-low-sr-model',
            filterValue: 'high-calls-low-sr-model',
            label: 'high-calls-low-sr-model',
            calls: 20,
            successCalls: 10,
            failedCalls: 10,
            successRate: 0.5,
            costUsd: 1,
            costUsdRaw: 1,
            costShare: 0.2,
            share: 0.2,
          }),
        ],
      },
    });
    const renderer = renderPage();
    const modelCard = renderer.root.findByProps({ 'data-testid': 'ranking-card-model' });
    const sortGroup = modelCard.findByProps({ role: 'group' });
    const buttons = sortGroup.findAllByType('button');
    expect(buttons.map((btn) => btn.props['aria-pressed'])).toEqual([true, false, false]);

    act(() => {
      buttons[1].props.onClick();
    });
    expect(sortGroup.findAllByType('button').map((btn) => btn.props['aria-pressed'])).toEqual([
      false,
      true,
      false,
    ]);
    const cardDump = JSON.stringify(renderer.toJSON());
    expect(cardDump.indexOf('high-calls-low-sr-model')).toBeGreaterThan(-1);
    expect(cardDump.indexOf('high-cost-model')).toBeGreaterThan(-1);
    expect(cardDump.indexOf('high-calls-low-sr-model')).toBeLessThan(
      cardDump.indexOf('high-cost-model')
    );
  });
});
