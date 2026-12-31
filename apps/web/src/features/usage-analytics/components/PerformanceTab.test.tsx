import { act } from 'react';
import { create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { EChartsView } from '@/components/charts/EChartsView';
import type { AnalyticsTelemetryResponse } from '@/services/api/usageService';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import type { UseUsageAnalyticsReturn } from '../hooks/useUsageAnalytics';
import { USAGE_ANALYTICS_DEFAULT_FILTERS } from '../model/filters';
import { PerformanceTab } from './PerformanceTab';

const { mockNavigate } = vi.hoisted(() => ({
  mockNavigate: vi.fn(),
}));

vi.mock('react-router-dom', () => ({
  useNavigate: () => mockNavigate,
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    i18n: { language: 'en' },
    t: (key: string, options?: Record<string, unknown>) => {
      if (!options) return key;
      return `${key} ${Object.entries(options)
        .map(([name, rep]) => `${name}=${String(rep)}`)
        .join(' ')}`;
    },
  }),
}));

vi.mock('@/components/charts/EChartsView', () => ({
  EChartsView: (props: Record<string, unknown>) => <div data-testid="mock-echarts" {...props} />,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const BASE_MS = Date.UTC(2026, 6, 1, 10, 0, 0);
const HOUR_MS = 60 * 60 * 1000;

const getText = (node: ReactTestInstance): string =>
  node.children
    .map((child) => {
      if (typeof child === 'string' || typeof child === 'number') return String(child);
      return getText(child);
    })
    .join('');

const createTelemetryResponse = (
  overrides: Partial<AnalyticsTelemetryResponse> = {}
): AnalyticsTelemetryResponse => ({
  generated_at_ms: BASE_MS + 2 * HOUR_MS,
  tps_mode: 'exclude_ttft',
  dimension: 'model',
  window: {
    from_ms: BASE_MS,
    to_ms: BASE_MS + 2 * HOUR_MS,
    timezone: 'UTC',
    requested_granularity: 'hour',
    granularity: 'hour',
    coarsened: false,
  },
  coverage: {
    fact_requests: 500,
    retained_requests: 320,
    retention_start_ms: BASE_MS - 24 * HOUR_MS,
    is_truncated_by_retention: true,
    missing_response_model_calls: 14,
  },
  summary: {
    total_calls: 100,
    failed_calls: 8,
    success_rate: 92.5,
    latency: { samples: 100, sampled: true, avg: 610, p50: 420, p95: 1350 },
    ttft: { samples: 85, sampled: false, avg: 180, p50: 145, p95: 380 },
    tps: { samples: 80, sampled: false, avg: 48.2, p50: 46.4, p95: 72.1 },
  },
  buckets: [
    {
      bucket_ms: BASE_MS,
      calls: 60,
      failed_calls: 5,
      latency_p50_ms: 400,
      latency_p95_ms: 1200,
      ttft_p50_ms: 140,
      ttft_p95_ms: 340,
      tps_p50: 45.0,
      tps_p95: 70.0,
      rate_limit_429: 2,
      upstream_5xx: 1,
      stream_truncated: 1,
      force_cooldown: 1,
      client_canceled_499: 1,
      other_failed: 0,
    },
    {
      bucket_ms: BASE_MS + HOUR_MS,
      calls: 40,
      failed_calls: 3,
      latency_p50_ms: null,
      latency_p95_ms: null,
      ttft_p50_ms: null,
      ttft_p95_ms: null,
      tps_p50: null,
      tps_p95: null,
      rate_limit_429: 0,
      upstream_5xx: 2,
      stream_truncated: 0,
      force_cooldown: 0,
      client_canceled_499: 0,
      other_failed: 1,
    },
  ],
  by_dimension: [
    {
      key: 'gpt-4o',
      calls: 70,
      failed_calls: 4,
      success_rate: 94.3,
      latency: { samples: 70, sampled: false, avg: 380, p50: 360, p95: 900 },
      ttft: { samples: 65, sampled: false, avg: 140, p50: 130, p95: 290 },
      tps: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
    },
  ],
  model_provider_matrix: [
    {
      key: 'gpt-4o',
      secondary_key: 'codex',
      calls: 70,
      failed_calls: 4,
      success_rate: 94.3,
      latency: { samples: 70, sampled: false, avg: 380, p50: 360, p95: 900 },
      ttft: { samples: 65, sampled: false, avg: 140, p50: 130, p95: 290 },
      tps: { samples: 60, sampled: false, avg: 50, p50: 48.0, p95: 75.0 },
    },
    {
      key: 'claude-3-7',
      secondary_key: 'anthropic',
      calls: 30,
      failed_calls: 4,
      success_rate: 86.7,
      latency: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
      ttft: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
      tps: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
    },
  ],
  scatter: [
    {
      timestamp_ms: BASE_MS + 1000,
      ttft_ms: 120,
      latency_ms: 480,
      tps: 52.3,
      model: 'gpt-4o<script>xss</script>',
      provider: 'codex&co',
      failed: false,
    },
    {
      timestamp_ms: BASE_MS + 2000,
      ttft_ms: 350,
      latency_ms: 1400,
      tps: null,
      model: 'claude-3-7',
      provider: 'anthropic',
      failed: true,
    },
  ],
  movers: {
    baseline_mode: 'robust',
    risers: [
      {
        key: 'gpt-4o',
        dimension: 'model',
        current_calls: 70,
        previous_calls: 25,
        baseline_calls: 20,
        delta_calls: 50,
        delta_pct: 250,
        z_score: 3.4,
        direction: 'riser',
        kind: 'normal',
      },
      {
        key: 'o3-mini',
        dimension: 'model',
        current_calls: 15,
        previous_calls: 0,
        baseline_calls: 0,
        delta_calls: 15,
        delta_pct: null,
        z_score: 2.1,
        direction: 'riser',
        kind: 'new',
      },
    ],
    fallers: [
      {
        key: 'legacy-model',
        dimension: 'model',
        current_calls: 0,
        previous_calls: 30,
        baseline_calls: 30,
        delta_calls: -30,
        delta_pct: -100,
        z_score: -3.8,
        direction: 'faller',
        kind: 'silent',
      },
    ],
  },
  failure_groups: [
    {
      model: 'gpt-4o',
      provider: 'codex',
      credential: 'auth-idx-1',
      calls: 5,
      share_pct: 62.5,
      latest_timestamp_ms: BASE_MS + HOUR_MS,
      status_code_counts: { '429': 5 },
      fail_code_counts: { rate_limited: 5 },
      sample_summary: 'Upstream quota exhausted',
    },
    {
      model: 'claude-3-7',
      provider: 'anthropic',
      credential: '-',
      calls: 3,
      share_pct: 37.5,
      latest_timestamp_ms: BASE_MS + HOUR_MS,
      status_code_counts: { '502': 2, '504': 1 },
      fail_code_counts: { bad_gateway: 2, timeout: 1 },
      sample_summary: 'Gateway timeout',
    },
  ],
  substitution_pairs: [
    {
      requested_model: 'gpt-4o-latest',
      response_model: 'gpt-4o-2025-11',
      resolved_model: 'gpt-4o-2025-11',
      calls: 42,
      share_pct: 60.0,
      matches_resolved: true,
    },
    {
      requested_model: 'sonnet-fast',
      response_model: 'haiku-fallback',
      resolved_model: 'sonnet-4',
      calls: 8,
      share_pct: 11.4,
      matches_resolved: false,
    },
  ],
  ...overrides,
});

const createMockUsage = (
  telemetry: AnalyticsTelemetryResponse | null,
  overrides: Partial<UseUsageAnalyticsReturn> = {}
): UseUsageAnalyticsReturn => {
  const base = {
    activeTab: 'performance' as const,
    setActiveTab: vi.fn(),
    focusHint: null,
    clearFocusHint: vi.fn(),
    filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS },
    setFilters: vi.fn(),
    resetFilters: vi.fn(),
    clearFilter: vi.fn(),
    toggleFilterDimension: vi.fn(),
    metric: 'cost' as const,
    effectiveMetric: 'cost' as const,
    setMetric: vi.fn(),
    groupBy: 'total' as const,
    setGroupBy: vi.fn(),
    compare: false,
    setCompare: vi.fn(),
    anatomyScope: 'all' as const,
    setAnatomyScope: vi.fn(),
    keyComparisonView: 'table' as const,
    setKeyComparisonView: vi.fn(),
    heatmapMetric: 'requestCount' as const,
    setHeatmapMetric: vi.fn(),
    heatmapScaleMode: 'absolute' as const,
    setHeatmapScaleMode: vi.fn(),
    advancedOpen: false,
    setAdvancedOpen: vi.fn(),
    tpsMode: 'exclude_ttft' as const,
    setTpsMode: vi.fn(),
    perfDimension: 'model' as const,
    setPerfDimension: vi.fn(),
    perfView: 'tps' as const,
    setPerfView: vi.fn(),
    bounds: { fromMs: BASE_MS, toMs: BASE_MS + 2 * HOUR_MS },
    resolvedGranularity: 'hour' as const,
    browserTimeZone: 'UTC',
    loading: false,
    clientsLoading: false,
    telemetryLoading: false,
    error: '',
    clientsError: '',
    telemetryError: '',
    enabled: true,
    unavailableReason: '',
    lastRefreshedAt: null,
    refresh: vi.fn(),
    apiKeyDisplayMap: new Map(),
    credentialDisplayContext: {
      authMetaMap: new Map([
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
      ]),
      authFileMap: new Map([
        ['auth-idx-1', { name: 'codex-primary.json', type: 'codex' }],
      ]),
      sourceInfoMap: buildSourceInfoMap({}),
      channelByAuthIndex: new Map(),
    },
    authFiles: ['codex-primary.json'],
    coverage: null,
    pricingUnavailable: false,
    comparisonPricingUnavailable: false,
    isCubeFiltered: false,
    isCubeDimensionFiltered: false,
    cube: null,
    cubeSource: 'cube' as const,
    cubeCoarsened: false,
    cubeResolvedGranularity: 'hour' as const,
    cubeFirstStoredMs: null,
    filteredCubeRows: [],
    headlineMetrics: {
      calls: 100,
      failedCalls: 8,
      successRate: 0.925,
      totalTokens: 0,
      totalCostUsd: 0,
      pricedCalls: 0,
      pricedRatio: 0,
      avgLatencyMs: 610,
      avgTtftMs: 180,
      streamTps: 46.4,
      tpsSamples: 80,
      streamCalls: 80,
      pricingUnavailable: false,
      partialPricing: false,
      historicalBandingPartial: false,
      deltas: { calls: null, tokens: null, cost: null, latency: null },
      baselineMode: 'unavailable' as const,
      baselineCalls: null,
      baselineTokens: null,
      baselineCostUsd: null,
      baselineLatencyMs: null,
    },
    tokenAnatomy: {
      uncachedInput: 0,
      cacheRead: 0,
      cacheWrite: 0,
      regularOutput: 0,
      reasoningOutput: 0,
      totalWithCache: 0,
      netTokens: 0,
      cacheHitRate: 0,
      reasoningShare: 0,
      segments: [],
    },
    trendSeries: {
      buckets: [],
      bucketLabels: [],
      granularity: 'hour' as const,
      metric: 'cost' as const,
      groupBy: 'total' as const,
      series: [],
      comparisonValues: null,
    },
    latencyTrendSeries: {
      buckets: [],
      bucketLabels: [],
      granularity: 'hour' as const,
      metric: 'latency' as const,
      groupBy: 'total' as const,
      series: [],
      comparisonValues: null,
    },
    rankings: { hasPricedCalls: false, models: [], providers: [], apiKeys: [], credentials: [] },
    keyModelComposition: { keys: [], models: [], cells: {}, series: [] },
    sankeyFlow: { nodes: [], links: [], totalValue: 0, flowMetric: 'calls' as const },
    facetOptions: { models: [], providers: [], apiKeys: [], credentials: [] },
    clientsData: null,
    telemetryData: telemetry,
    cubeDataStale: false,
    telemetryDataStale: false,
    heatmapDataStale: false,
    activeDataStale: false,
    analyticsSecurityScopeKey: 'scope:default',
    summary: {
      requestCount: 100,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageCostPerCall: 0,
      successRate: 0.925,
      failureCount: 8,
      averageLatencyMs: 610,
      p95LatencyMs: 1350,
      p95TtftMs: 380,
      rpm30m: 0,
      tpm30m: 0,
    },
    heatmap: [],
    heatmapFirstStoredMs: null,
    heatmapRangeContext: null,
    heatmapDateOptions: [],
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
    heatmapDetail: null,
    ...overrides,
  };
  return base as unknown as UseUsageAnalyticsReturn;
};

describe('PerformanceTab phase-3 telemetry workspace', () => {
  beforeEach(() => {
    mockNavigate.mockClear();
  });

  it('renders retention/sampling banner without duplicate missing-model notice, KPI cards with em-dash on zero samples, and exact success_rate %', () => {
    const telemetry = createTelemetryResponse({
      summary: {
        total_calls: 100,
        failed_calls: 8,
        success_rate: 92.5,
        latency: { samples: 100, sampled: true, avg: 610, p50: 420, p95: 1350 },
        ttft: { samples: 85, sampled: false, avg: 180, p50: 145, p95: 380 },
        tps: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
      },
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    const banner = renderer.root.findByProps({ 'data-testid': 'telemetry-coverage-banner' });
    expect(getText(banner)).toContain('usage_analytics.telemetry_sampled_badge');
    expect(getText(banner)).toContain('320');
    expect(getText(banner)).toContain('500');
    // Duplicate missing-response-model notice removed from top banner (lives only in SubstitutionPairsPanel)
    expect(getText(banner)).not.toContain('telemetry_missing_response_model_notice');
    const subCaption = renderer.root.findByProps({ 'data-testid': 'substitution-missing-model-caption' });
    expect(getText(subCaption)).toContain('14');

    // Dimension bar moved out of PerformanceChart and placed above matrix panel
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-dimension-bar' })).toBeDefined();
    const chartPanel = renderer.root.findByProps({ 'data-testid': 'performance-telemetry-chart-panel' });
    expect(chartPanel.findAllByProps({ id: 'perf-dimension-model' })).toHaveLength(0);

    const kpiGrid = renderer.root.findByProps({ 'data-testid': 'telemetry-kpi-grid' });
    const kpiText = getText(kpiGrid);
    expect(kpiText).toContain('92.5%');
    expect(kpiText).not.toContain('9250');
    expect(kpiText).toContain('145ms');
    expect(kpiText).toContain('420ms');
    expect(kpiText).toContain('—');
    expect(kpiText).not.toContain('0.0 tok/s');

    // Exact + non-truncated hides top coverage banner entirely; isTransitioning sets aria-busy without blanking tab
    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(
            createTelemetryResponse({
              coverage: {
                fact_requests: 100,
                retained_requests: 100,
                retention_start_ms: null,
                is_truncated_by_retention: false,
                missing_response_model_calls: 14,
              },
              summary: {
                total_calls: 100,
                failed_calls: 2,
                success_rate: 98.0,
                latency: { samples: 100, sampled: false, avg: 400, p50: 350, p95: 900 },
                ttft: { samples: 100, sampled: false, avg: 120, p50: 110, p95: 250 },
                tps: { samples: 100, sampled: false, avg: 50, p50: 48, p95: 70 },
              },
            }),
            { isTransitioning: true }
          )}
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-coverage-banner' })).toHaveLength(0);
    expect(renderer.root.findByProps({ 'data-testid': 'performance-tab' }).props['aria-busy']).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-transitioning-hint' })).toBeDefined();
  });

  it('breaks null line gaps with connectNulls=false, restricts TTFT mode toggle to TPS view, fixes right margin, and supports scatter P99/all/log scales + reference line + XSS escaping', () => {
    const outlierScatter = [
      ...Array.from({ length: 99 }, (_, i) => ({
        timestamp_ms: BASE_MS + i * 1000,
        ttft_ms: i === 0 ? 120 : i === 1 ? 0 : 100 + (i % 5) * 20,
        latency_ms: i === 0 ? 480 : 400 + (i % 5) * 80,
        tps: 52.3,
        model: i === 0 ? 'gpt-4o<script>xss</script>' : 'gpt-4o',
        provider: i === 0 ? 'codex&co' : 'codex',
        failed: i === 1,
      })),
      {
        timestamp_ms: BASE_MS + 100_000,
        ttft_ms: 9500,
        latency_ms: 45000,
        tps: null,
        model: 'outlier-model',
        provider: 'anthropic',
        failed: true,
      },
    ];
    const telemetry = createTelemetryResponse({ scatter: outlierScatter });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry, { perfView: 'tps' })} />);
    });

    const chartPanelTps = renderer.root.findByProps({ 'data-testid': 'performance-telemetry-chart-panel' });
    expect(chartPanelTps.findAllByProps({ 'aria-label': 'usage_analytics.telemetry_tps_mode_label' })).toHaveLength(1);
    expect(chartPanelTps.findAllByProps({ 'data-testid': 'scatter-scale-tabs' })).toHaveLength(0);

    const lineChart = renderer.root
      .findByProps({ 'data-testid': 'performance-chart-tps' })
      .findByType(EChartsView);
    expect(lineChart.props.option.grid.right).toBe(28);
    expect(lineChart.props.option.grid.containLabel).toBe(true);
    expect(lineChart.props.option.series[0].connectNulls).toBe(false);
    expect(lineChart.props.option.series[0].data).toEqual([45.0, null]);
    expect(lineChart.props.option.series[1].data).toEqual([70.0, null]);

    // TTFT mode toggle hidden on ttft & latency views
    act(() => {
      renderer.update(<PerformanceTab usage={createMockUsage(telemetry, { perfView: 'ttft' })} />);
    });
    expect(
      renderer.root
        .findByProps({ 'data-testid': 'performance-telemetry-chart-panel' })
        .findAllByProps({ 'aria-label': 'usage_analytics.telemetry_tps_mode_label' })
    ).toHaveLength(0);

    // Scatter view: default Focus P99 clips outlier, shows badge, has diagonal reference line, escapes XSS
    act(() => {
      renderer.update(
        <PerformanceTab usage={createMockUsage(telemetry, { perfView: 'scatter' })} />
      );
    });
    const chartPanelScatter = renderer.root.findByProps({ 'data-testid': 'performance-telemetry-chart-panel' });
    expect(chartPanelScatter.findAllByProps({ 'aria-label': 'usage_analytics.telemetry_tps_mode_label' })).toHaveLength(0);
    expect(chartPanelScatter.findByProps({ 'data-testid': 'scatter-scale-tabs' })).toBeDefined();

    const outlierBadge = renderer.root.findByProps({ 'data-testid': 'scatter-outliers-hidden-badge' });
    expect(getText(outlierBadge)).toContain('count=1');

    const scatterChartP99 = renderer.root
      .findByProps({ 'data-testid': 'performance-chart-scatter' })
      .findByType(EChartsView);
    expect(scatterChartP99.props.option.grid.right).toBe(28);
    expect(scatterChartP99.props.option.xAxis.max).toBe(575);
    expect(scatterChartP99.props.option.yAxis.max).toBe(Math.ceil(720 * 1.15));
    // Series 2 is the diagonal TTFT = Latency reference line
    expect(scatterChartP99.props.option.series[2].type).toBe('line');
    expect(scatterChartP99.props.option.series[2].silent).toBe(true);
    expect(scatterChartP99.props.option.series[2].symbol).toBe('none');

    const scatterFormatter = scatterChartP99.props.option.tooltip.formatter as (raw: unknown) => string;
    const htmlSuccess = scatterFormatter({
      data: { value: [120, 480], point: telemetry.scatter[0] },
    });
    expect(htmlSuccess).toContain('gpt-4o&lt;script&gt;xss&lt;/script&gt;');
    expect(htmlSuccess).not.toContain('<script>');
    expect(htmlSuccess).toContain('codex&amp;co');
    expect(htmlSuccess).toContain('52.3 tok/s');

    const htmlFailed = scatterFormatter({
      data: { value: [9500, 45000], point: outlierScatter[99] },
    });
    expect(htmlFailed).toContain('—');

    // Switch to Full Range
    const allBtn = renderer.root.findByProps({ 'data-testid': 'scatter-scale-all' });
    act(() => {
      allBtn.props.onClick({ stopPropagation: () => {} });
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'scatter-outliers-hidden-badge' })).toHaveLength(0);
    const scatterChartAll = renderer.root
      .findByProps({ 'data-testid': 'performance-chart-scatter' })
      .findByType(EChartsView);
    expect(scatterChartAll.props.option.xAxis.max).toBeUndefined();

    // Switch to Log Scale (clamps 0ms to >= 1ms)
    const logBtn = renderer.root.findByProps({ 'data-testid': 'scatter-scale-log' });
    act(() => {
      logBtn.props.onClick({ stopPropagation: () => {} });
    });
    const scatterChartLog = renderer.root
      .findByProps({ 'data-testid': 'performance-chart-scatter' })
      .findByType(EChartsView);
    expect(scatterChartLog.props.option.xAxis.type).toBe('log');
    expect(scatterChartLog.props.option.yAxis.type).toBe('log');
    const failedPoint = scatterChartLog.props.option.series[1].data[0];
    expect(failedPoint.value[0]).toBeGreaterThanOrEqual(1);
  });

  it('switches matrix/dimension table, toggles 6 stability lanes, omits z-score on new movers, sorts substitutions, and guards monitoring drilldowns', () => {
    const telemetry = createTelemetryResponse();
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    // Movers: z-score rendered on normal/silent, omitted on kind === 'new' with New · N reqs badge
    const moversPanel = renderer.root.findByProps({ 'data-testid': 'telemetry-movers-panel' });
    const moversText = getText(moversPanel);
    expect(moversText).toContain('z = +3.4');
    expect(moversText).toContain('z = -3.8');
    expect(moversText).not.toContain('z = +2.1');
    expect(moversText).toContain('usage_analytics.telemetry_mover_new_calls calls=15');
    expect(moversText).toContain('usage_analytics.telemetry_mover_silent');

    // Stability lanes: 6 lanes including client_canceled_499
    const lanesChartBefore = renderer.root
      .findByProps({ 'data-testid': 'stability-lanes-chart' })
      .findByType(EChartsView);
    expect(lanesChartBefore.props.option.series).toHaveLength(6);
    expect(lanesChartBefore.props.option.grid.right).toBe(28);

    const chip499 = renderer.root.findByProps({ 'data-testid': 'stability-lane-chip-client_canceled_499' });
    expect(getText(chip499)).toContain('1');
    act(() => {
      chip499.props.onClick();
    });
    const lanesChartAfter = renderer.root
      .findByProps({ 'data-testid': 'stability-lanes-chart' })
      .findByType(EChartsView);
    expect(lanesChartAfter.props.option.series).toHaveLength(5);

    // Failure group 0 has single fail_code -> drills with status=failed, model, provider, auth_file, fail_code
    const fg0Btn = renderer.root.findByProps({ 'data-testid': 'failure-group-drill-0' });
    expect(fg0Btn.props['aria-label']).toBe('usage_analytics.view_monitoring_details');
    act(() => {
      fg0Btn.props.onClick();
    });
    expect(mockNavigate).toHaveBeenLastCalledWith(
      expect.stringContaining('status=failed')
    );
    const fg0Url = mockNavigate.mock.calls[mockNavigate.mock.calls.length - 1]?.[0] as string;
    const fg0Params = new URLSearchParams(fg0Url.split('?')[1]);
    expect(fg0Params.get('model')).toBe('gpt-4o');
    expect(fg0Params.get('provider')).toBe('codex');
    expect(fg0Params.get('auth_file')).toBe('codex-primary.json');
    expect(fg0Params.get('fail_code')).toBe('rate_limited');

    // Failure group 1 has two fail_codes -> fail_code omitted
    const fg1Btn = renderer.root.findByProps({ 'data-testid': 'failure-group-drill-1' });
    act(() => {
      fg1Btn.props.onClick();
    });
    const fg1Url = mockNavigate.mock.calls[mockNavigate.mock.calls.length - 1]?.[0] as string;
    const fg1Params = new URLSearchParams(fg1Url.split('?')[1]);
    expect(fg1Params.get('status')).toBe('failed');
    expect(fg1Params.has('fail_code')).toBe(false);

    // Substitution pairs sorted unexpected first -> sonnet-fast is index 0
    const subPanel = renderer.root.findByProps({ 'data-testid': 'substitution-pairs-panel' });
    expect(getText(subPanel)).toContain('usage_analytics.telemetry_substitution_expected_alias');
    expect(getText(subPanel)).toContain('usage_analytics.telemetry_substitution_mismatch');
    const subBtn = renderer.root.findByProps({ 'data-testid': 'substitution-pair-drill-0' });
    act(() => {
      subBtn.props.onClick();
    });
    const subUrl = mockNavigate.mock.calls[mockNavigate.mock.calls.length - 1]?.[0] as string;
    expect(new URLSearchParams(subUrl.split('?')[1]).get('model')).toBe('sonnet-fast');

    // Matrix row click triggers monitoring drilldown with model + provider
    const matrixBtn = renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' });
    act(() => {
      matrixBtn.props.onClick({ stopPropagation: () => {} });
    });
    const matrixUrl = mockNavigate.mock.calls[mockNavigate.mock.calls.length - 1]?.[0] as string;
    const matrixParams = new URLSearchParams(matrixUrl.split('?')[1]);
    expect(matrixParams.get('model')).toBe('gpt-4o');
    expect(matrixParams.get('provider')).toBe('codex');

    // Sentinel blocked disables all monitoring drilldowns
    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            filters: {
              ...USAGE_ANALYTICS_DEFAULT_FILTERS,
              apiKeyHash: '__no_matching_api_key_id__',
            },
          })}
        />
      );
    });
    expect(renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'failure-group-drill-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'substitution-pair-drill-0' }).props.disabled).toBe(true);

    // Sentinel in apiKeyHashes array (with apiKeyHash='all') also disables all monitoring drilldowns
    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            filters: {
              ...USAGE_ANALYTICS_DEFAULT_FILTERS,
              apiKeyHash: 'all',
              apiKeyHashes: ['__no_matching_api_key_id__'],
            },
          })}
        />
      );
    });
    expect(renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'failure-group-drill-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'substitution-pair-drill-0' }).props.disabled).toBe(true);
  });

  it('groups multi-provider matrix rows by default, supports show-all and top-10 expand/collapse', () => {
    const makeRow = (key: string, secondary_key: string, calls: number, success_rate = 97) => ({
      key,
      secondary_key,
      calls,
      failed_calls: 0,
      success_rate,
      latency: { samples: calls, sampled: false, avg: 300, p50: 280, p95: 700 },
      ttft: { samples: calls, sampled: false, avg: 100, p50: 90, p95: 200 },
      tps: { samples: calls, sampled: false, avg: 50, p50: 48, p95: 70 },
    });
    const matrixRows = [
      makeRow('single-huge', 'only-prov', 500, 99),
      makeRow('shared-a', 'prov-1', 100, 75),
      makeRow('shared-b', 'prov-1', 80, 90),
      makeRow('shared-a', 'prov-2', 60, 96),
      makeRow('shared-b', 'prov-2', 50, 98),
      ...Array.from({ length: 8 }, (_, idx) => makeRow(`solo-${idx}`, 'only-prov', 20 - idx, 95)),
    ];
    const telemetry = createTelemetryResponse({ model_provider_matrix: matrixRows });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    // Multi-provider defaults ON: single-huge omitted, shared-a rows immediately adjacent (total 160 > shared-b total 130)
    expect(renderer.root.findByProps({ 'data-testid': 'matrix-multi-provider-toggle' }).props['aria-pressed']).toBe(true);
    expect(getText(renderer.root.findByProps({ 'data-testid': 'matrix-row-0' }))).toContain('shared-a');
    expect(getText(renderer.root.findByProps({ 'data-testid': 'matrix-row-0' }))).toContain('prov-1');
    expect(getText(renderer.root.findByProps({ 'data-testid': 'matrix-row-1' }))).toContain('shared-a');
    expect(getText(renderer.root.findByProps({ 'data-testid': 'matrix-row-1' }))).toContain('prov-2');
    expect(getText(renderer.root.findByProps({ 'data-testid': 'matrix-row-2' }))).toContain('shared-b');
    expect(renderer.root.findAllByProps({ 'data-testid': 'matrix-row-4' })).toHaveLength(0);

    // Show all -> capped to top 10 with expand toggle
    act(() => {
      renderer.root.findByProps({ 'data-testid': 'matrix-show-all-toggle' }).props.onClick();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'matrix-row-9' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-testid': 'matrix-row-10' })).toHaveLength(0);
    const expandToggle = renderer.root.findByProps({ 'data-testid': 'matrix-expand-toggle' });
    expect(getText(expandToggle)).toContain('total=13');

    act(() => {
      expandToggle.props.onClick();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'matrix-row-12' })).toHaveLength(1);
  });

  it('distinguishes variant suffix normalizations and shows reassuring empty state when Unexpected only finds none', () => {
    const telemetry = createTelemetryResponse({
      substitution_pairs: [
        {
          requested_model: 'gpt-5-high',
          response_model: 'gpt-5',
          resolved_model: 'gpt-5',
          calls: 20,
          share_pct: 50,
          matches_resolved: false,
          is_variant_suffix: true,
        },
        {
          requested_model: 'gpt-4o-latest',
          response_model: 'gpt-4o-2025',
          resolved_model: 'gpt-4o-2025',
          calls: 20,
          share_pct: 50,
          matches_resolved: true,
        },
      ],
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    const subPanel = renderer.root.findByProps({ 'data-testid': 'substitution-pairs-panel' });
    expect(getText(subPanel)).toContain('usage_analytics.telemetry_sub_variant_suffix');
    expect(getText(subPanel)).toContain('usage_analytics.telemetry_substitution_expected_alias');

    act(() => {
      renderer.root.findByProps({ 'data-testid': 'substitution-anomalies-toggle' }).props.onClick();
    });
    const noAnomalies = renderer.root.findByProps({ 'data-testid': 'substitution-no-anomalies' });
    expect(getText(noAnomalies)).toContain('usage_analytics.telemetry_sub_no_anomalies');
  });

  it('collapses failure groups and substitution pairs to top 10 with expand toggle', () => {
    const failureGroups = Array.from({ length: 12 }, (_, idx) => ({
      model: `model-${idx}`,
      provider: 'codex',
      credential: '-',
      calls: 12 - idx,
      share_pct: 8.3,
      latest_timestamp_ms: BASE_MS + HOUR_MS,
      status_code_counts: { '502': 1 },
      fail_code_counts: { bad_gateway: 1 },
      sample_summary: 'Upstream error',
    }));
    const substitutionPairs = Array.from({ length: 12 }, (_, idx) => ({
      requested_model: `req-${idx}`,
      response_model: `res-${idx}`,
      resolved_model: `resolved-${idx}`,
      calls: 12 - idx,
      share_pct: 8.3,
      matches_resolved: false,
    }));
    const telemetry = createTelemetryResponse({
      failure_groups: failureGroups,
      substitution_pairs: substitutionPairs,
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    expect(renderer.root.findAllByProps({ 'data-testid': 'failure-group-row-10' })).toHaveLength(0);
    act(() => {
      renderer.root.findByProps({ 'data-testid': 'failure-groups-expand-toggle' }).props.onClick();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'failure-group-row-11' })).toHaveLength(1);

    expect(renderer.root.findAllByProps({ 'data-testid': 'substitution-pair-row-10' })).toHaveLength(0);
    act(() => {
      renderer.root.findByProps({ 'data-testid': 'substitution-expand-toggle' }).props.onClick();
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'substitution-pair-row-11' })).toHaveLength(1);
  });

  it('renders honest empty state when movers baseline_mode is unavailable', () => {
    const telemetry = createTelemetryResponse({
      movers: { baseline_mode: 'unavailable', risers: [], fallers: [] },
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(<PerformanceTab usage={createMockUsage(telemetry)} />);
    });

    expect(
      renderer.root.findByProps({ 'data-testid': 'movers-baseline-unavailable' })
    ).toBeDefined();
    expect(getText(renderer.root)).toContain(
      'usage_analytics.telemetry_movers_baseline_unavailable_title'
    );
  });

  it('shows height-matched skeletons on cold load and keeps real telemetry panels when data is present', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <PerformanceTab
          usage={createMockUsage(null, {
            telemetryLoading: true,
            telemetryError: '',
            isTransitioning: false,
          })}
        />
      );
    });
    expect(renderer.root.findByProps({ 'data-testid': 'performance-tab' }).props['aria-busy']).toBe(
      true
    );
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-kpi-skeleton' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-chart-skeleton' })).toBeDefined();
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-table-skeleton' })).toBeDefined();
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-loading-banner' })).toHaveLength(
      0
    );
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-kpi-grid' })).toHaveLength(0);

    const telemetry = createTelemetryResponse();
    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            telemetryLoading: true,
            telemetryError: '',
            isTransitioning: false,
          })}
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-kpi-skeleton' })).toHaveLength(
      0
    );
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-kpi-grid' })).toBeDefined();

    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            telemetryLoading: true,
            telemetryError: '',
            isTransitioning: true,
          })}
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-kpi-skeleton' })).toHaveLength(
      0
    );
    expect(renderer.root.findByProps({ 'data-testid': 'telemetry-kpi-grid' })).toBeDefined();
  });

  it('shows telemetry error alert without skeletons on error and respects suppressErrorBanner', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <PerformanceTab
          usage={createMockUsage(null, {
            telemetryLoading: true,
            telemetryError: 'telemetry request failed',
          })}
        />
      );
    });
    const banner = renderer.root.findByProps({ 'data-testid': 'telemetry-error-banner' });
    expect(banner.props.role).toBe('alert');
    expect(getText(banner)).toContain('telemetry request failed');
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-kpi-skeleton' })).toHaveLength(
      0
    );

    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(null, {
            telemetryLoading: false,
            telemetryError: 'telemetry request failed',
          })}
          suppressErrorBanner
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-testid': 'telemetry-error-banner' })).toHaveLength(
      0
    );
  });

  it('interprets retained telemetry rows using displayed response dimension/window and guards stale drilldowns', () => {
    const responseFromMs = BASE_MS - 5 * HOUR_MS;
    const responseToMs = BASE_MS - 3 * HOUR_MS;
    const telemetry = createTelemetryResponse({
      dimension: 'model',
      window: {
        from_ms: responseFromMs,
        to_ms: responseToMs,
        timezone: 'UTC',
        requested_granularity: 'hour',
        granularity: 'hour',
        coarsened: false,
      },
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            perfDimension: 'provider',
            bounds: { fromMs: BASE_MS, toMs: BASE_MS + 2 * HOUR_MS },
          })}
        />
      );
    });

    const matrixTabs = renderer.root
      .findByProps({ 'data-testid': 'model-provider-matrix-panel' })
      .findAllByType('button');
    const dimTab = matrixTabs.find((b) =>
      getText(b).includes('usage_analytics.telemetry_matrix_tab_dimension')
    )!;
    act(() => {
      dimTab.props.onClick({ stopPropagation: () => {} });
    });

    const matrixTable = renderer.root.findByProps({ 'data-testid': 'model-provider-matrix-table' });
    expect(getText(matrixTable)).toContain('usage_analytics.col_model');
    act(() => {
      renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' }).props.onClick({
        stopPropagation: () => {},
      });
    });
    const drillUrl = mockNavigate.mock.calls[mockNavigate.mock.calls.length - 1]?.[0] as string;
    const params = new URLSearchParams(drillUrl.split('?')[1]);
    expect(params.get('model')).toBe('gpt-4o');
    expect(params.has('provider')).toBe(false);
    expect(params.get('from_ms')).toBe(String(responseFromMs));
    expect(params.get('to_ms')).toBe(String(responseToMs));

    mockNavigate.mockClear();
    act(() => {
      renderer.update(
        <PerformanceTab
          usage={createMockUsage(telemetry, {
            telemetryDataStale: true,
          })}
        />
      );
    });
    expect(renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'failure-group-drill-0' }).props.disabled).toBe(true);
    expect(renderer.root.findByProps({ 'data-testid': 'substitution-pair-drill-0' }).props.disabled).toBe(true);
    act(() => {
      renderer.root.findByProps({ 'data-testid': 'matrix-drill-btn-0' }).props.onClick({
        stopPropagation: () => {},
      });
    });
    expect(mockNavigate).not.toHaveBeenCalled();

    const chip499 = renderer.root.findByProps({ 'data-testid': 'stability-lane-chip-client_canceled_499' });
    expect(String(chip499.props.className)).not.toContain('is-active');
    expect(String(chip499.props.className)).toContain('laneChipActive');
  });
});
