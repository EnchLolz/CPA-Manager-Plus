import { describe, expect, it, vi } from 'vitest';
import type {
  MonitoringAnalyticsApiKeyStatRow,
  MonitoringAnalyticsResponse,
} from '@/services/api/usageService';
import { buildSourceInfoMap } from '@/utils/sourceResolver';
import type { UsageRankRow, UsageSummaryMetrics, UsageTimelinePoint } from './usageAnalyticsModel';
import {
  analyzeUsageBucket,
  adaptUsageAnalyticsData,
  buildApiKeyTrendSeries,
  buildApiKeyRows,
  buildCredentialRows,
  buildSelectedApiKeyTrendSeries,
  buildSelectedCredentialTrendSeries,
  buildDrilldownPreview,
  buildKeyAnomalies,
  buildModelKeyDistribution,
  buildUsageSummaryDelta,
  buildMonitoringDetailUrl,
  applyCredentialDrillFilters,
  resolveCredentialDrillFilters,
  canDrillToMonitoring,
  buildUsageAnalyticsCsvExport,
  buildCsvExportFilename,
  escapeCsvField,
  sanitizeCsvCell,
  serializeCsvRows,
  buildProviderRows,
  buildUsageAnalyticsClientsServerFilters,
  buildUsageAnalyticsCubeServerFilters,
  buildUsageAnalyticsFilters,
  buildUsageAnalyticsFilterSelectorsInclude,
  buildUsageAnalyticsInclude,
  buildUsageAnalyticsTelemetryFilters,
  buildUsageAnomalyCauseKeys,
  buildUsageHeatmapCellDetail,
  buildUsageHeatmapCellDateOptions,
  buildUsageHeatmapChartData,
  buildUsageHeatmapHighlights,
  buildUsageHeatmapRangeContext,
  buildUsageHeatmap,
  buildUsageCredentialTimeline,
  buildUsageApiKeyTimeline,
  buildUsageTimeline,
  fillUsageTimelineBuckets,
  computeCacheHitRate,
  computeRowAverageCostPerCall,
  computeRowCacheHitRate,
  formatCostMetricValue,
  getUsageCacheTokens,
  getUsagePresentationRangeScopeKey,
  getUsageRangeBounds,
  getSelectableApiKeyHash,
  isComparisonPricingUnavailableCoverage,
  isPricingUnavailableCoverage,
  maskApiKeyHash,
  resolveUsageGranularity,
  UNAVAILABLE_COST_DISPLAY,
  USAGE_ANALYTICS_DEFAULT_FILTERS,
} from './usageAnalyticsModel';
import { buildUsageHeatmapSummaryCards } from './model/presentation';

const NOW_MS = Date.UTC(2026, 5, 4, 12, 0, 0);
const HOUR_MS = 60 * 60 * 1000;
const DAY_MS = 24 * HOUR_MS;

const localDateMs = (day: number, hour = 0) => new Date(2026, 7, day, hour, 0, 0, 0).getTime();

const expectZeroTimelinePoint = (point: UsageTimelinePoint) => {
  expect(point).toMatchObject({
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
    cacheHitRate: 0,
    averageTokensPerRequest: 0,
  });
  expect(point.averageLatencyMs).toBeNull();
  expect(point.p95LatencyMs).toBeNull();
  expect(point.p95TtftMs).toBeNull();
};

describe('usage analytics request model', () => {
  it('keeps synthetic fallback groups out of API key filters', () => {
    expect(getSelectableApiKeyHash('unknown-client-api-key:source:auth:provider')).toBe('');
    expect(getSelectableApiKeyHash(' UNKNOWN-CLIENT-API-KEY:legacy ')).toBe('');
    expect(getSelectableApiKeyHash('all')).toBe('');
    expect(getSelectableApiKeyHash('__no_matching_api_key_id__')).toBe('');
    expect(getSelectableApiKeyHash(' __NO_MATCHING_API_KEY_ID__ ')).toBe('');
    expect(getSelectableApiKeyHash(' ABCDEF1234567890 ')).toBe('abcdef1234567890');
    expect(
      buildUsageAnalyticsFilters({ apiKeyHash: 'unknown-client-api-key:analytics-filter' })
    ).not.toHaveProperty('api_key_hashes');
    expect(
      buildMonitoringDetailUrl(
        { bucketMs: 1000, bucketEndMs: 2000 },
        { apiKeyHash: 'unknown-client-api-key:monitoring-link' }
      )
    ).not.toContain('api_key_hash');
  });

  it('keeps calendar-range presentation stable on refresh but separates new calendar days', () => {
    const todayFilters = { timeRange: 'today' as const, customRange: null };
    const today = getUsageRangeBounds(todayFilters, localDateMs(20, 12));
    const tomorrow = getUsageRangeBounds(todayFilters, localDateMs(21, 1));
    expect(getUsagePresentationRangeScopeKey(todayFilters, tomorrow)).not.toBe(
      getUsagePresentationRangeScopeKey(todayFilters, today)
    );

    const weekFilters = { timeRange: 'this_week' as const, customRange: null };
    const weekBounds = getUsageRangeBounds(weekFilters, localDateMs(20, 12));
    expect(weekBounds).not.toBeNull();
    expect(getUsagePresentationRangeScopeKey(weekFilters, weekBounds)).toBe(
      `this_week:${weekBounds?.fromMs}`
    );
    expect(
      getUsagePresentationRangeScopeKey(weekFilters, {
        fromMs: (weekBounds?.fromMs ?? 0) + 1,
        toMs: weekBounds?.toMs ?? 0,
      })
    ).not.toBe(getUsagePresentationRangeScopeKey(weekFilters, weekBounds));

    const monthFilters = { timeRange: 'this_month' as const, customRange: null };
    const monthBounds = getUsageRangeBounds(monthFilters, localDateMs(20, 12));
    expect(monthBounds).not.toBeNull();
    expect(getUsagePresentationRangeScopeKey(monthFilters, monthBounds)).toBe(
      `this_month:${monthBounds?.fromMs}`
    );
    expect(
      getUsagePresentationRangeScopeKey(monthFilters, {
        fromMs: (monthBounds?.fromMs ?? 0) + 1,
        toMs: monthBounds?.toMs ?? 0,
      })
    ).not.toBe(getUsagePresentationRangeScopeKey(monthFilters, monthBounds));

    const customFilters = { timeRange: 'custom' as const, customRange: null };
    expect(
      getUsagePresentationRangeScopeKey(customFilters, { fromMs: 1000, toMs: 2000 })
    ).not.toBe(getUsagePresentationRangeScopeKey(customFilters, { fromMs: 2000, toMs: 3000 }));
  });

  it('resolves time ranges and default granularity rules', () => {
    expect(USAGE_ANALYTICS_DEFAULT_FILTERS.timeRange).toBe('today');
    expect(getUsageRangeBounds({ timeRange: 'today', customRange: null }, NOW_MS)).toEqual({
      fromMs: new Date(NOW_MS).setHours(0, 0, 0, 0),
      toMs: NOW_MS,
    });

    expect(
      resolveUsageGranularity({ ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: 'today' }, NOW_MS)
    ).toBe('hour');
    expect(
      resolveUsageGranularity(
        { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: 'yesterday' },
        NOW_MS
      )
    ).toBe('hour');
    expect(
      resolveUsageGranularity(
        { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: 'this_week' },
        NOW_MS
      )
    ).toBe('hour');
    expect(
      resolveUsageGranularity(
        { ...USAGE_ANALYTICS_DEFAULT_FILTERS, timeRange: 'this_month' },
        NOW_MS
      )
    ).toBe('day');

    expect(
      resolveUsageGranularity(
        {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          timeRange: 'custom',
          customRange: { startMs: NOW_MS - 7 * DAY_MS, endMs: NOW_MS },
        },
        NOW_MS
      )
    ).toBe('hour');
    expect(
      resolveUsageGranularity(
        {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          timeRange: 'custom',
          customRange: { startMs: NOW_MS - 8 * DAY_MS, endMs: NOW_MS },
        },
        NOW_MS
      )
    ).toBe('day');
    expect(
      resolveUsageGranularity(
        {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          timeRange: 'custom',
          customRange: { startMs: NOW_MS - 30 * DAY_MS, endMs: NOW_MS },
        },
        NOW_MS
      )
    ).toBe('day');
    expect(
      resolveUsageGranularity(
        {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          timeRange: 'custom',
          customRange: { startMs: new Date(NOW_MS).setMonth(new Date(NOW_MS).getMonth() - 6), endMs: NOW_MS },
        },
        NOW_MS
      )
    ).toBe('day');
    expect(
      resolveUsageGranularity(
        {
          ...USAGE_ANALYTICS_DEFAULT_FILTERS,
          timeRange: 'custom',
          customRange: null,
        },
        NOW_MS
      )
    ).toBe('hour');
  });

  it('maps model, API key, and status filters to analytics request fields', () => {
    expect(
      buildUsageAnalyticsFilters({
        model: 'gpt-4o',
        apiKeyHash: ' ABCDEF1234 ',
        status: 'success',
        minLatencyMs: '10000',
        cacheStatus: 'hit',
      })
    ).toEqual({
      models: ['gpt-4o'],
      api_key_hashes: ['abcdef1234'],
      include_failed: false,
      min_latency_ms: 10000,
      cache_status: 'hit',
    });
    expect(
      buildUsageAnalyticsFilters({
        model: 'all',
        apiKeyHash: 'all',
        status: 'failed',
      })
    ).toEqual({
      failed_only: true,
    });
  });

  it('builds the minimum analytics include for each canonical tab', () => {
    expect(buildUsageAnalyticsInclude('insights', 'day')).toEqual({
      summary: true,
      summary_profile: 'compact',
      granularity: 'day',
    });
    expect(buildUsageAnalyticsInclude('performance', 'hour')).toEqual({
      summary: true,
      summary_profile: 'compact',
      granularity: 'hour',
    });
    expect(buildUsageAnalyticsInclude('rhythm', 'day')).toEqual({
      summary: true,
      summary_profile: 'compact',
      heatmap: true,
      granularity: 'day',
    });
    expect(buildUsageAnalyticsFilterSelectorsInclude()).toEqual({
      filter_options: true,
      filter_selectors: true,
    });
  });

  it('separates server-side cube and clients filters from client-side cube dimensions', () => {
    expect(
      buildUsageAnalyticsCubeServerFilters({
        authFile: 'auth.json',
        clientCategory: 'ide',
        minLatencyMs: '10000',
        cacheStatus: 'hit',
      })
    ).toEqual({
      auth_files: ['auth.json'],
      client_category: 'ide',
      min_latency_ms: 10000,
      cache_status: 'hit',
    });

    expect(
      buildUsageAnalyticsClientsServerFilters({
        model: 'gpt-5',
        provider: 'Codex',
        apiKeyHash: 'hash-1',
        authFile: 'auth.json',
        credential: 'auth-idx-1',
        status: 'failed',
        minLatencyMs: '10000',
        cacheStatus: 'miss',
      })
    ).toEqual({
      models: ['gpt-5'],
      providers: ['codex'],
      api_key_hashes: ['hash-1'],
      auth_files: ['auth.json'],
      credential_ids: ['auth-idx-1'],
      failed_only: true,
      min_latency_ms: 10000,
      cache_status: 'miss',
    });

    expect(
      buildUsageAnalyticsClientsServerFilters({
        apiKeyHash: '__no_matching_api_key_id__',
        apiKeyHashes: ['hash-1'],
      })
    ).toEqual({
      api_key_hashes: ['__no_matching_api_key_id__'],
    });
  });
});

describe('usage analytics adapters', () => {
  it('fills a missing middle hourly bucket with zero metrics', () => {
    const fromMs = localDateMs(10, 10);
    const toMs = localDateMs(10, 13);
    const timeline = fillUsageTimelineBuckets(
      buildUsageTimeline(
        [
          { bucket_ms: fromMs, label: '', calls: 2, tokens: 20, success: 2, failure: 0 },
          {
            bucket_ms: fromMs + 2 * HOUR_MS,
            label: '',
            calls: 3,
            tokens: 30,
            success: 3,
            failure: 0,
          },
        ],
        'hour'
      ),
      { fromMs, toMs },
      'hour'
    );

    expect(timeline.map((point) => point.bucketMs)).toEqual([
      fromMs,
      fromMs + HOUR_MS,
      fromMs + 2 * HOUR_MS,
    ]);
    expectZeroTimelinePoint(timeline[1]);
    expect(timeline[1].bucketEndMs).toBe(fromMs + 2 * HOUR_MS);
  });

  it('does not synthesize a duplicate local hour across DST fall-back', () => {
    vi.stubEnv('TZ', 'America/New_York');

    try {
      const firstMidnight = Date.parse('2026-11-01T04:00:00.000Z');
      const firstOneAm = Date.parse('2026-11-01T05:00:00.000Z');
      const repeatedOneAm = Date.parse('2026-11-01T06:00:00.000Z');
      const twoAm = Date.parse('2026-11-01T07:00:00.000Z');
      const threeAm = Date.parse('2026-11-01T08:00:00.000Z');
      const mappedTimeline = buildUsageTimeline(
        [
          {
            bucket_ms: firstMidnight,
            label: '',
            calls: 1,
            tokens: 10,
            success: 1,
            failure: 0,
            cost: 1,
          },
          {
            bucket_ms: firstOneAm,
            label: '',
            calls: 2,
            tokens: 20,
            success: 2,
            failure: 0,
            cost: 2,
          },
          {
            bucket_ms: twoAm,
            label: '',
            calls: 3,
            tokens: 30,
            success: 3,
            failure: 0,
            cost: 3,
          },
        ],
        'hour'
      );
      const timeline = fillUsageTimelineBuckets(
        mappedTimeline,
        { fromMs: firstMidnight, toMs: threeAm },
        'hour'
      );

      expect(timeline.map((point) => point.bucketMs)).toEqual([firstMidnight, firstOneAm, twoAm]);
      expect(timeline.some((point) => point.bucketMs === repeatedOneAm)).toBe(false);
      expect(timeline).toEqual(mappedTimeline);
      expect(timeline.map((point) => point.requestCount)).toEqual([1, 2, 3]);
      expect(timeline.map((point) => point.totalTokens)).toEqual([10, 20, 30]);
      expect(timeline.map((point) => point.estimatedCost)).toEqual([1, 2, 3]);
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it('fills missing daily buckets and respects the exclusive range end', () => {
    const fromMs = localDateMs(10);
    const toMs = localDateMs(13);
    const timeline = fillUsageTimelineBuckets(
      buildUsageTimeline(
        [
          { bucket_ms: fromMs, label: '', calls: 1, tokens: 10, success: 1, failure: 0 },
          {
            bucket_ms: localDateMs(12),
            label: '',
            calls: 2,
            tokens: 20,
            success: 2,
            failure: 0,
          },
        ],
        'day'
      ),
      { fromMs, toMs },
      'day'
    );

    expect(timeline.map((point) => point.bucketMs)).toEqual([
      localDateMs(10),
      localDateMs(11),
      localDateMs(12),
    ]);
    expectZeroTimelinePoint(timeline[1]);
    expect(timeline.some((point) => point.bucketMs === toMs)).toBe(false);
  });

  it('fills both leading and trailing buckets without changing real points', () => {
    const fromMs = localDateMs(10);
    const toMs = localDateMs(14);
    const realPoint = buildUsageTimeline(
      [{ bucket_ms: localDateMs(12), label: '', calls: 4, tokens: 40, success: 3, failure: 1 }],
      'day'
    )[0];
    const timeline = fillUsageTimelineBuckets([realPoint], { fromMs, toMs }, 'day');

    expect(timeline.map((point) => point.bucketMs)).toEqual([
      localDateMs(10),
      localDateMs(11),
      localDateMs(12),
      localDateMs(13),
    ]);
    expectZeroTimelinePoint(timeline[0]);
    expectZeroTimelinePoint(timeline[1]);
    expectZeroTimelinePoint(timeline[3]);
    expect(timeline[2]).toBe(realPoint);
    expect(timeline[2]).toMatchObject({ requestCount: 4, totalTokens: 40, failureCount: 1 });
  });

  it('returns a complete timeline unchanged apart from ordering', () => {
    const fromMs = localDateMs(10, 10);
    const toMs = localDateMs(10, 13);
    const mappedTimeline = buildUsageTimeline(
      [
        {
          bucket_ms: fromMs + 2 * HOUR_MS,
          label: '',
          calls: 3,
          tokens: 30,
          success: 3,
          failure: 0,
        },
        { bucket_ms: fromMs, label: '', calls: 1, tokens: 10, success: 1, failure: 0 },
        { bucket_ms: fromMs + HOUR_MS, label: '', calls: 2, tokens: 20, success: 1, failure: 1 },
      ],
      'hour'
    );
    const timeline = fillUsageTimelineBuckets(mappedTimeline, { fromMs, toMs }, 'hour');

    expect(timeline).toEqual(
      mappedTimeline.slice().sort((left, right) => left.bucketMs - right.bucketMs)
    );
    expect(timeline).toHaveLength(3);
  });

  it('keeps a successful empty analytics response empty', () => {
    const fromMs = localDateMs(10, 10);
    const toMs = localDateMs(10, 13);
    const adapted = adaptUsageAnalyticsData(
      { generated_at_ms: 1, granularity: 'hour', timeline: [] },
      'hour',
      '',
      undefined,
      undefined,
      { fromMs, toMs }
    );

    expect(adapted.timeline).toEqual([]);
  });

  it('builds heatmap chart data from non-empty valid request buckets only', () => {
    expect(
      buildUsageHeatmapChartData([
        {
          weekday: 2,
          hour: 1,
          requestCount: 128,
          successCount: 126,
          failureCount: 2,
          totalTokens: 1000,
          estimatedCost: 3.25,
          failureRate: 2 / 128,
        },
        {
          weekday: 2,
          hour: 2,
          requestCount: 0,
          successCount: 0,
          failureCount: 0,
          totalTokens: 0,
          estimatedCost: 0,
          failureRate: 0,
        },
        {
          weekday: 9,
          hour: 1,
          requestCount: 12,
          successCount: 12,
          failureCount: 0,
          totalTokens: 100,
          estimatedCost: 0.5,
          failureRate: 0,
        },
      ])
    ).toEqual([[1, 2, 128, 128, 126, 2, 1000, 3.25, 2 / 128]]);
  });

  it('normalizes heatmap color values and builds cell detail without changing raw metrics', () => {
    const points = [
      {
        weekday: 1,
        hour: 9,
        requestCount: 10,
        successCount: 9,
        failureCount: 1,
        totalTokens: 100,
        estimatedCost: 1,
        failureRate: 0.1,
      },
      {
        weekday: 1,
        hour: 10,
        requestCount: 20,
        successCount: 20,
        failureCount: 0,
        totalTokens: 400,
        estimatedCost: 2,
        failureRate: 0,
      },
      {
        weekday: 2,
        hour: 9,
        requestCount: 5,
        successCount: 3,
        failureCount: 2,
        totalTokens: 50,
        estimatedCost: 0.5,
        failureRate: 0.4,
      },
    ];

    expect(buildUsageHeatmapChartData(points, 'totalTokens', 'byWeekday')).toEqual([
      [9, 1, 0.25, 10, 9, 1, 100, 1, 0.1],
      [10, 1, 1, 20, 20, 0, 400, 2, 0],
      [9, 2, 1, 5, 3, 2, 50, 0.5, 0.4],
    ]);

    const detail = buildUsageHeatmapCellDetail(points, { weekday: 1, hour: 9 }, 'requestCount');
    expect(detail).toMatchObject({
      metricValue: 10,
      overallBaseline: 35 / 3,
      weekdayBaseline: 15,
      hourBaseline: 7.5,
      rank: 2,
      totalCells: 3,
    });

    const highlights = buildUsageHeatmapHighlights(points);
    expect(highlights.requestPeaks[0].value).toBe(20);
    expect(highlights.costPeaks[0].value).toBe(2);
    expect(highlights.failureRisks[0]).toMatchObject({
      metric: 'failureRate',
      value: 0.4,
    });
  });

  it('builds heatmap range context from the active time window', () => {
    const context = buildUsageHeatmapRangeContext(
      {
        fromMs: Date.UTC(2026, 5, 8, 0, 0, 0),
        toMs: Date.UTC(2026, 5, 16, 0, 0, 0),
      },
      'en-US',
      'UTC'
    );

    expect(context.dayCount).toBe(8);
    expect(context.sampleWindowCount).toBe(8 * 24);
    expect(context.rangeLabel).toContain('06/08');
    expect(context.dateOptions[0]).toMatchObject({
      key: '2026-06-08',
      label: '06/08',
      sampleWindowCount: 24,
    });
    expect(context.cellSamples['1-9']).toMatchObject({
      dateKeys: ['2026-06-08', '2026-06-15'],
      dateLabels: ['06/08', '06/15'],
      overflowCount: 0,
      sampleCount: 2,
    });
    expect(
      buildUsageHeatmapCellDateOptions(context, { weekday: 1, hour: 9 }).map((option) => option.key)
    ).toEqual(['2026-06-08', '2026-06-15']);
    expect(
      buildUsageHeatmapCellDateOptions(context, { weekday: 2, hour: 9 }).map((option) => option.key)
    ).toEqual(['2026-06-09']);
    expect(buildUsageHeatmapCellDateOptions(context, null)).toHaveLength(8);
  });

  it('builds a 6-month heatmap range context with consistent cells and labels', () => {
    const nowMs = Date.UTC(2026, 5, 16, 12, 0, 0);
    const fromMs = new Date(nowMs).setMonth(new Date(nowMs).getMonth() - 6);
    const context = buildUsageHeatmapRangeContext(
      { fromMs, toMs: nowMs },
      'en-US',
      'UTC'
    );

    expect(context.dayCount).toBeGreaterThan(180);
    expect(context.dateOptions.length).toBe(context.dayCount);
    expect(context.sampleWindowCount).toBeGreaterThan(context.dayCount * 24 - 48);
    expect(context.sampleWindowCount).toBeLessThan(context.dayCount * 24 + 48);
    expect(context.fromLabel).toContain('12/16');
    expect(context.toLabel).toContain('06/16');
    expect(context.rangeLabel).toBe(`${context.fromLabel} - ${context.toLabel}`);
    expect(context.cellSamples['1-9']).toBeDefined();
    expect(context.cellSamples['1-9'].sampleCount).toBeGreaterThan(0);
    expect(Object.values(context.cellSamples).every((sample) => sample.sampleCount > 0)).toBe(
      true
    );
  });

  it('maps heatmap contributor fields from backend analytics', () => {
    const rows = buildUsageHeatmap([
      {
        weekday: 1,
        hour: 9,
        calls: 3,
        success: 2,
        failure: 1,
        tokens: 300,
        cost: 4,
        failure_rate: 1 / 3,
        model_contributors: [
          {
            key: 'gpt-a',
            label: 'gpt-a',
            calls: 2,
            success: 1,
            failure: 1,
            tokens: 200,
            cost: 2,
            failure_rate: 0.5,
            share: 2 / 3,
          },
        ],
        api_key_contributors: [
          {
            key: 'abcdef1234567890',
            calls: 2,
            success: 1,
            failure: 1,
            tokens: 200,
            cost: 2,
            failure_rate: 0.5,
            share: 2 / 3,
          },
        ],
        provider_contributors: [
          {
            key: 'openai',
            label: 'openai',
            calls: 2,
            success: 1,
            failure: 1,
            tokens: 200,
            cost: 2,
            failure_rate: 0.5,
            share: 2 / 3,
          },
        ],
      },
    ]);

    expect(rows[0].modelContributors?.[0]).toMatchObject({
      key: 'gpt-a',
      requestCount: 2,
      failureRate: 0.5,
      share: 2 / 3,
    });
    expect(rows[0].apiKeyContributors?.[0]).toMatchObject({
      key: 'abcdef1234567890',
      label: 'abcdef1234567890',
    });
    expect(rows[0].providerContributors?.[0]).toMatchObject({
      key: 'openai',
      estimatedCost: 2,
    });
  });

  it('keeps detailed token and cost fields from backend timeline buckets', () => {
    const points = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS,
          label: '',
          calls: 3,
          tokens: 111,
          total_tokens: 120,
          success: 2,
          failure: 1,
          input_tokens: 80,
          output_tokens: 30,
          cached_tokens: 10,
          cache_read_tokens: 8,
          cache_creation_tokens: 4,
          cost: 0.42,
          average_latency_ms: 250,
        },
      ],
      'hour'
    );

    expect(points[0]).toMatchObject({
      requestCount: 3,
      totalTokens: 120,
      inputTokens: 80,
      outputTokens: 30,
      cachedTokens: 10,
      cacheReadTokens: 8,
      cacheCreationTokens: 4,
      estimatedCost: 0.42,
      failureCount: 1,
      successRate: 2 / 3,
      averageLatencyMs: 250,
    });
  });

  it('combines compatible, cache-read, and cache-creation buckets for display', () => {
    expect(
      getUsageCacheTokens({
        cachedTokens: 0,
        cacheReadTokens: 80,
        cacheCreationTokens: 20,
      })
    ).toBe(100);
    expect(
      getUsageCacheTokens({
        cachedTokens: 5,
        cacheReadTokens: 4,
        cacheCreationTokens: 1,
      })
    ).toBe(10);
  });

  it('builds selected credential trend series from backend credential timeline buckets', () => {
    const credentialTimeline = buildUsageCredentialTimeline(
      [
        {
          id: 'credential-a',
          label: 'prod-auth',
          bucket_ms: NOW_MS,
          bucket_label: '06/04',
          calls: 3,
          tokens: 300,
          success: 3,
          failure: 0,
          total_tokens: 300,
          cost: 0.3,
        },
        {
          id: 'credential-a',
          label: 'prod-auth',
          bucket_ms: NOW_MS + HOUR_MS,
          bucket_label: '06/04 13:00',
          calls: 5,
          tokens: 500,
          success: 4,
          failure: 1,
          total_tokens: 500,
          cost: 0.5,
        },
      ],
      'hour'
    );
    const rows: UsageRankRow[] = [
      {
        id: 'credential-a',
        label: 'prod-auth',
        requestCount: 8,
        successCount: 7,
        failureCount: 1,
        successRate: 7 / 8,
        totalTokens: 800,
        inputTokens: 800,
        outputTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        estimatedCost: 0.8,
        averageLatencyMs: null,
        share: 1,
      },
    ];

    const result = buildSelectedCredentialTrendSeries(rows[0], credentialTimeline, 'requestCount');

    expect(result).toHaveLength(1);
    expect(result[0].id).toBe('credential-a');
    expect(result[0].points.map((point) => point.value)).toEqual([3, 5]);
  });

  it('resolves credential labels from the same source metadata as request monitoring', () => {
    const credentialDisplayContext = {
      authMetaMap: new Map(),
      authFileMap: new Map(),
      sourceInfoMap: buildSourceInfoMap({
        codexApiKeys: [{ apiKey: 'sk-Key-secret-e9GW', prefix: 'Codex Team Key' }],
      }),
      channelByAuthIndex: new Map(),
    };

    const credentialRows = buildCredentialRows(
      [
        {
          id: 'source-hash-a',
          source: 'm:sk-K...e9GW',
          source_hash: 'source-hash-a',
          auth_index: '',
          auth_file_snapshot: '',
          account_snapshot: '',
          auth_label_snapshot: '',
          auth_provider_snapshot: 'codex',
          calls: 3,
          success_calls: 3,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 100,
          output_tokens: 20,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 120,
          cost: 0.12,
          average_latency_ms: null,
          last_seen_ms: NOW_MS,
        },
      ],
      undefined,
      credentialDisplayContext
    );
    const credentialTimeline = buildUsageCredentialTimeline(
      [
        {
          id: 'source-hash-a',
          source: 'm:sk-K...e9GW',
          source_hash: 'source-hash-a',
          auth_index: '',
          auth_file_snapshot: '',
          account_snapshot: '',
          auth_label_snapshot: '',
          auth_provider_snapshot: 'codex',
          bucket_ms: NOW_MS,
          bucket_label: '06/04',
          calls: 3,
          tokens: 120,
          success: 3,
          failure: 0,
          total_tokens: 120,
          cost: 0.12,
        },
      ],
      'hour',
      credentialDisplayContext
    );

    expect(credentialRows[0]).toMatchObject({
      id: 'source-hash-a',
      label: 'Codex Team Key',
      provider: 'codex',
    });
    expect(credentialRows[0].label).not.toContain('m:sk-K');
    expect(credentialTimeline[0]).toMatchObject({
      id: 'source-hash-a',
      label: 'Codex Team Key',
    });
  });

  it('does not estimate selected credential trend when backend timeline is missing', () => {
    const row: UsageRankRow = {
      id: 'credential-a',
      label: 'prod-auth',
      requestCount: 8,
      successCount: 7,
      failureCount: 1,
      successRate: 7 / 8,
      totalTokens: 800,
      inputTokens: 800,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0.8,
      averageLatencyMs: null,
      share: 1,
    };

    expect(buildSelectedCredentialTrendSeries(row, [], 'requestCount')).toEqual([]);
  });

  it('builds selected API key trend from the filtered timeline without estimating share', () => {
    const row: UsageRankRow = {
      id: 'abcdef1234567890',
      label: 'sk-****7890',
      apiKeyHash: 'abcdef1234567890',
      requestCount: 10,
      successCount: 9,
      failureCount: 1,
      successRate: 0.9,
      totalTokens: 700,
      inputTokens: 700,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0.7,
      averageLatencyMs: null,
      share: 0.25,
    };
    const timeline = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS + HOUR_MS,
          label: '13:00',
          calls: 7,
          tokens: 500,
          total_tokens: 500,
          success: 6,
          failure: 1,
          cost: 0.5,
        },
        {
          bucket_ms: NOW_MS,
          label: '12:00',
          calls: 3,
          tokens: 200,
          total_tokens: 200,
          success: 3,
          failure: 0,
          cost: 0.2,
        },
      ],
      'hour'
    );

    const result = buildSelectedApiKeyTrendSeries(row, timeline, 'requestCount');

    expect(result).toHaveLength(1);
    expect(result[0].id).toBe('abcdef1234567890');
    expect(result[0].points.map((point) => point.value)).toEqual([3, 7]);
  });

  it('builds overview API key trends from exact per-key buckets', () => {
    const rows: UsageRankRow[] = [
      {
        id: 'key-a',
        label: 'Key A',
        apiKeyHash: 'key-a',
        requestCount: 8,
        successCount: 8,
        failureCount: 0,
        successRate: 1,
        totalTokens: 800,
        inputTokens: 800,
        outputTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        estimatedCost: 0.8,
        averageLatencyMs: null,
        share: 0.8,
      },
      {
        id: 'key-b',
        label: 'Key B',
        apiKeyHash: 'key-b',
        requestCount: 2,
        successCount: 2,
        failureCount: 0,
        successRate: 1,
        totalTokens: 200,
        inputTokens: 200,
        outputTokens: 0,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        estimatedCost: 0.2,
        averageLatencyMs: null,
        share: 0.2,
      },
    ];
    const timeline = buildUsageTimeline(
      [
        { bucket_ms: NOW_MS, label: '12:00', calls: 5, tokens: 500, success: 5, failure: 0 },
        {
          bucket_ms: NOW_MS + HOUR_MS,
          label: '13:00',
          calls: 5,
          tokens: 500,
          success: 5,
          failure: 0,
        },
      ],
      'hour'
    );
    const apiKeyTimeline = buildUsageApiKeyTimeline(
      [
        { api_key_hash: 'key-a', bucket_ms: NOW_MS, calls: 2, tokens: 200, success: 2, failure: 0 },
        {
          api_key_hash: 'key-a',
          bucket_ms: NOW_MS + HOUR_MS,
          calls: 6,
          tokens: 600,
          success: 6,
          failure: 0,
        },
        { api_key_hash: 'key-b', bucket_ms: NOW_MS, calls: 3, tokens: 300, success: 3, failure: 0 },
      ],
      'hour'
    );

    const result = buildApiKeyTrendSeries(rows, timeline, apiKeyTimeline, 'requestCount');

    expect(result).toHaveLength(2);
    expect(result[0].points.map((point) => point.value)).toEqual([2, 6]);
    expect(result[1].points.map((point) => point.value)).toEqual([3, 0]);
  });

  it('does not render selected API key trend when the filtered timeline is missing', () => {
    const row = {
      id: 'abcdef1234567890',
      label: 'sk-****7890',
      requestCount: 0,
      successCount: 0,
      failureCount: 0,
      successRate: 0,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageLatencyMs: null,
      share: 0,
    };

    expect(buildSelectedApiKeyTrendSeries(row, [], 'requestCount')).toEqual([]);
  });

  it('filters API key rows by keyword and never exposes a raw key value', () => {
    const data: Pick<MonitoringAnalyticsResponse, 'api_key_stats'> = {
      api_key_stats: [
        {
          id: 'hash-a',
          api_key_hash: 'abcdef1234567890',
          account_snapshot: 'team-alpha',
          auth_label_snapshot: 'prod',
          calls: 10,
          success_calls: 9,
          failure_calls: 1,
          success_rate: 0.9,
          input_tokens: 100,
          output_tokens: 20,
          cached_tokens: 5,
          cache_read_tokens: 3,
          cache_creation_tokens: 2,
          total_tokens: 120,
          cost: 1.25,
          average_latency_ms: null,
          last_seen_ms: NOW_MS,
          contexts: [
            {
              id: 'ctx-a',
              account_snapshot: 'team-alpha',
              auth_provider_snapshot: 'codex',
              auth_index: 'auth-1',
              source: 'source-a',
              source_hash: 'source-hash-a',
              calls: 10,
              success_calls: 9,
              failure_calls: 1,
              success_rate: 0.9,
              failure_rate: 0.1,
              total_tokens: 120,
              cost: 1.25,
              average_latency_ms: 250,
              last_seen_ms: NOW_MS,
            },
          ],
        },
      ],
    };

    const rows = buildApiKeyRows(data.api_key_stats, undefined, 'team-alpha');

    expect(rows).toHaveLength(1);
    expect(rows[0].label).toBe('sha256:abcdef12');
    expect(rows[0].label).not.toContain('abcdef1234567890');
    expect(rows[0].contexts?.[0]).toMatchObject({
      account: 'team-alpha',
      authIndex: 'auth-1',
      estimatedCost: 1.25,
      failureRate: 0.1,
      provider: 'codex',
      requestCount: 10,
      source: 'source-a',
      sourceHash: 'source-hash-a',
    });
    expect(maskApiKeyHash('sk-live-raw-secret-value')).toBe('sk-****alue');
  });

  it('ranks API keys by cost before request count', () => {
    const createRow = (
      id: string,
      calls: number,
      cost: number
    ): MonitoringAnalyticsApiKeyStatRow => ({
      id,
      api_key_hash: id,
      calls,
      success_calls: calls,
      failure_calls: 0,
      success_rate: 1,
      input_tokens: 0,
      output_tokens: 0,
      cached_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      total_tokens: 0,
      cost,
      average_latency_ms: null,
      last_seen_ms: NOW_MS,
    });

    const rows = buildApiKeyRows([
      createRow('key-a', 1000, 1),
      createRow('key-b', 100, 20),
      createRow('key-c', 50, 20),
    ]);

    expect(
      rows.map(({ apiKeyHash, requestCount, estimatedCost }) => ({
        apiKeyHash,
        requestCount,
        estimatedCost,
      }))
    ).toEqual([
      { apiKeyHash: 'key-b', requestCount: 100, estimatedCost: 20 },
      { apiKeyHash: 'key-c', requestCount: 50, estimatedCost: 20 },
      { apiKeyHash: 'key-a', requestCount: 1000, estimatedCost: 1 },
    ]);
  });

  it('resolves API key aliases by hash across analytics views', () => {
    const displayMap = new Map([
      [
        'abcdef1234567890',
        {
          label: 'Team Alpha Key',
          masked: 'sk-****7890',
          copyValue: 'sk-team-alpha-original',
        },
      ],
    ]);
    const apiKeyRows = buildApiKeyRows(
      [
        {
          id: 'hash-a',
          api_key_hash: 'ABCDEF1234567890',
          account_snapshot: 'team-alpha',
          calls: 10,
          success_calls: 9,
          failure_calls: 1,
          success_rate: 0.9,
          input_tokens: 100,
          output_tokens: 20,
          cached_tokens: 5,
          cache_read_tokens: 3,
          cache_creation_tokens: 2,
          total_tokens: 120,
          cost: 1.25,
          average_latency_ms: null,
          last_seen_ms: NOW_MS,
          models: [
            {
              model: 'gpt-4o',
              calls: 10,
              success_calls: 9,
              failure_calls: 1,
              success_rate: 0.9,
              input_tokens: 100,
              output_tokens: 20,
              cached_tokens: 5,
              cache_read_tokens: 3,
              cache_creation_tokens: 2,
              total_tokens: 120,
              cost: 1.25,
              last_seen_ms: NOW_MS,
            },
          ],
        },
      ],
      undefined,
      'team alpha key',
      displayMap
    );

    expect(apiKeyRows[0]).toMatchObject({
      apiKeyHash: 'abcdef1234567890',
      label: 'Team Alpha Key (sk-****7890)',
      apiKeyCopyValue: 'sk-team-alpha-original',
    });
    const heatmapRows = buildUsageHeatmap(
      [
        {
          weekday: 1,
          hour: 9,
          calls: 10,
          success: 9,
          failure: 1,
          tokens: 120,
          cost: 1.25,
          failure_rate: 0.1,
          api_key_contributors: [
            {
              key: 'ABCDEF1234567890',
              label: 'ABCDEF1234567890',
              calls: 10,
              success: 9,
              failure: 1,
              tokens: 120,
              cost: 1.25,
              failure_rate: 0.1,
              share: 1,
            },
          ],
        },
      ],
      displayMap
    );
    expect(heatmapRows[0].apiKeyContributors?.[0].label).toBe('Team Alpha Key (sk-****7890)');

    const drilldownRows = buildDrilldownPreview(
      [
        {
          event_hash: 'event-a',
          timestamp_ms: NOW_MS,
          model: 'gpt-4o',
          endpoint: '/v1/chat/completions',
          method: 'POST',
          path: '/v1/chat/completions',
          auth_index: '0',
          source: 'codex',
          source_hash: 'source-a',
          api_key_hash: 'ABCDEF1234567890',
          account_snapshot: 'team-alpha',
          auth_label_snapshot: 'prod',
          auth_provider_snapshot: 'openai',
          input_tokens: 60,
          output_tokens: 40,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          reasoning_tokens: 0,
          total_tokens: 100,
          latency_ms: 250,
          failed: false,
          header_error_kind: 'rate_limit',
          header_error_code: 'retry_after',
          header_trace_id: 'req-header',
          header_quota_plan_type: 'plus',
          header_quota_used_percent: 87,
          header_quota_recover_at_ms: 1780000060000,
        },
      ],
      [],
      displayMap
    );
    expect(drilldownRows[0]).toMatchObject({
      apiKeyHash: 'abcdef1234567890',
      apiKeyLabel: 'Team Alpha Key (sk-****7890)',
    });
  });

  it('builds key anomaly rows from ranked usage rows', () => {
    const apiKeyRows = buildApiKeyRows(
      [
        {
          id: 'hash-a',
          api_key_hash: 'abcdef1234567890',
          account_snapshot: 'team-alpha',
          calls: 100,
          success_calls: 92,
          failure_calls: 8,
          success_rate: 0.92,
          input_tokens: 1000,
          output_tokens: 500,
          cached_tokens: 120,
          cache_read_tokens: 90,
          cache_creation_tokens: 30,
          total_tokens: 1500,
          cost: 9,
          average_latency_ms: 300,
          last_seen_ms: NOW_MS,
          models: [
            {
              model: 'gpt-4o',
              calls: 80,
              success_calls: 74,
              failure_calls: 6,
              success_rate: 0.925,
              input_tokens: 900,
              output_tokens: 400,
              cached_tokens: 100,
              cache_read_tokens: 80,
              cache_creation_tokens: 20,
              total_tokens: 1300,
              cost: 8,
              last_seen_ms: NOW_MS,
            },
          ],
        },
      ],
      undefined
    );

    const anomalies = buildKeyAnomalies(apiKeyRows);
    expect(anomalies[0]).toMatchObject({
      id: 'abcdef1234567890',
      label: 'sha256:abcdef12',
      severity: 'high',
      reasonKey: 'usage_analytics.anomaly_reason_cost_spike',
    });
  });

  it('displays v2 directory names with real masked previews, revoked indicator, multi-hash filtering, and no copyValue', () => {
    const displayMap = new Map([
      [
        'hash-active',
        {
          label: 'Prod',
          masked: 'cpamp_sk_…2f85',
          displayName: 'Prod (cpamp_sk_…2f85)',
          apiKeyId: 'key_prod',
          maskedPreview: 'cpamp_sk_…2f85',
          origin: 'workspace',
          lifecycle: 'active',
        },
      ],
      [
        'hash-old',
        {
          label: 'Prod',
          masked: 'cpamp_sk_…old1',
          displayName: 'Prod (cpamp_sk_…old1) · Revoked',
          apiKeyId: 'key_prod',
          maskedPreview: 'cpamp_sk_…old1',
          origin: 'workspace',
          lifecycle: 'superseded',
          isRevoked: true,
        },
      ],
    ]);
    const rows = buildApiKeyRows(
      [
        {
          id: 'hash-active',
          api_key_hash: 'hash-active',
          calls: 10,
          success_calls: 10,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 100,
          output_tokens: 20,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 120,
          cost: 2,
          average_latency_ms: 100,
          last_seen_ms: NOW_MS,
        },
        {
          id: 'hash-old',
          api_key_hash: 'hash-old',
          calls: 4,
          success_calls: 4,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 40,
          output_tokens: 10,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 50,
          cost: 1,
          average_latency_ms: 100,
          last_seen_ms: NOW_MS - 1000,
        },
      ],
      undefined,
      'cpamp_sk_…old1',
      displayMap
    );
    expect(rows).toHaveLength(1);
    expect(rows[0].label).toBe('Prod (cpamp_sk_…old1) · Revoked');
    expect(rows[0].apiKeyCopyValue).toBeUndefined();

    expect(
      buildUsageAnalyticsFilters({
        apiKeyHash: 'hash-active',
        apiKeyHashes: ['hash-active', 'hash-old'],
      }).api_key_hashes
    ).toEqual(['hash-active', 'hash-old']);
  });

  it('keeps provider request, cost, and token shares separate', () => {
    const rows = buildProviderRows([
      {
        auth_index: 'auth-a',
        auth_provider_snapshot: 'codex',
        calls: 80,
        success: 78,
        failure: 2,
        tokens: 900,
        cost: 9,
        average_latency_ms: null,
      },
      {
        auth_index: 'auth-b',
        auth_provider_snapshot: 'mimo',
        calls: 20,
        success: 18,
        failure: 2,
        tokens: 100,
        cost: 1,
        average_latency_ms: null,
      },
    ]);

    expect(rows[0]).toMatchObject({
      label: 'codex',
      requestShare: 0.8,
      costShare: 0.9,
      tokenShare: 0.9,
      share: 0.8,
    });
    expect(rows[1]).toMatchObject({
      label: 'mimo',
      requestShare: 0.2,
      costShare: 0.1,
      tokenShare: 0.1,
      share: 0.2,
    });
  });

  it('builds provider rows from provider_stats without cross-provider API key contamination and avoids fallback double-counting', () => {
    const adapted = adaptUsageAnalyticsData({
      generated_at_ms: 1_780_000_000_000,
      granularity: 'hour',
      summary: {
        total_calls: 2,
        success_calls: 2,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 10,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 2,
        cache_creation_tokens: 0,
        reasoning_tokens: 0,
        total_tokens: 10,
        total_cost: 10,
        average_latency_ms: 180,
        p95_latency_ms: 240,
        p95_ttft_ms: 100,
        zero_token_calls: 0,
        rpm_30m: 0.1,
        tpm_30m: 0.5,
        avg_daily_requests: 2,
        avg_daily_tokens: 10,
        approx_tasks: 0,
        approx_task_failures: 0,
        approx_task_success_rate: 0,
        zero_token_models: [],
      },
      provider_stats: [
        {
          provider: 'codex',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 9,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          cache_hit_tokens: 0,
          cache_hit_input_tokens: 9,
          cache_hit_rate: 0,
          total_tokens: 9,
          cost: 9,
          average_latency_ms: 240,
          latency_samples: 1,
          models: [
            {
              model: 'gpt6-astra',
              calls: 1,
              success_calls: 1,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 9,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 0,
              cache_creation_tokens: 0,
              total_tokens: 9,
              cost: 9,
              last_seen_ms: NOW_MS,
            },
          ],
        },
        {
          provider: 'antigravity',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 1,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 2,
          cache_creation_tokens: 0,
          cache_hit_tokens: 2,
          cache_hit_input_tokens: 1,
          cache_hit_rate: 1,
          total_tokens: 1,
          cost: 1,
          average_latency_ms: 120,
          latency_samples: 1,
          models: [
            {
              model: 'gemini',
              calls: 1,
              success_calls: 1,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 1,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 2,
              cache_creation_tokens: 0,
              total_tokens: 1,
              cost: 1,
              last_seen_ms: NOW_MS,
            },
          ],
        },
      ],
      api_key_stats: [
        {
          id: 'shared-key',
          api_key_hash: 'shared-key',
          auth_provider_snapshot: 'codex',
          calls: 2,
          success_calls: 2,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 10,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 2,
          cache_creation_tokens: 0,
          total_tokens: 10,
          cost: 10,
          average_latency_ms: 180,
          last_seen_ms: 1,
          models: [
            {
              model: 'gemini',
              calls: 1,
              success_calls: 1,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 1,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 2,
              cache_creation_tokens: 0,
              total_tokens: 1,
              cost: 1,
              last_seen_ms: 1,
            },
            {
              model: 'gpt6-astra',
              calls: 1,
              success_calls: 1,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 9,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 0,
              cache_creation_tokens: 0,
              total_tokens: 9,
              cost: 9,
              last_seen_ms: 1,
            },
          ],
        },
      ],
      credential_stats: [
        {
          id: 'cx.json',
          source: 'cx.json',
          auth_index: 'auth-cx',
          auth_provider_snapshot: 'codex',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 9,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 9,
          cost: 9,
          average_latency_ms: 240,
          last_seen_ms: 1,
        },
        {
          id: 'ag.json',
          source: 'ag.json',
          auth_index: 'auth-ag',
          auth_provider_snapshot: 'antigravity',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 1,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 2,
          cache_creation_tokens: 0,
          total_tokens: 1,
          cost: 1,
          average_latency_ms: 120,
          last_seen_ms: 1,
        },
      ],
    }, 'hour');

    expect(adapted.providerRows).toHaveLength(2);
    const codex = adapted.providerRows.find((row) => row.id === 'provider:codex');
    const antigravity = adapted.providerRows.find((row) => row.id === 'provider:antigravity');
    expect(codex?.models.map((m) => m.model)).toEqual(['gpt6-astra']);
    expect(codex?.cacheRate).toBe(0);
    expect(antigravity?.models.map((m) => m.model)).toEqual(['gemini']);
    expect(antigravity?.cacheRate).toBe(1);

    // Without provider_stats or channel_share, fallback must pick credentialRows ONLY (not apiKeyRows + credentialRows).
    const fallbackRows = buildProviderRows([], adapted.apiKeyRows, adapted.credentialRows);
    expect(fallbackRows).toHaveLength(2);
    expect(fallbackRows.find((row) => row.id === 'provider:codex')?.estimatedCost).toBe(9);
    expect(fallbackRows.find((row) => row.id === 'provider:antigravity')?.estimatedCost).toBe(1);
  });

  it('computes non-zero provider shares when summary is omitted and preserves normalized cache totals across provider models', () => {
    const adapted = adaptUsageAnalyticsData({
      generated_at_ms: 1_780_000_000_000,
      granularity: 'hour',
      provider_stats: [
        {
          provider: 'OpenAI',
          calls: 3,
          success_calls: 3,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 200,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 140,
          cache_creation_tokens: 50,
          cache_hit_tokens: 140,
          cache_hit_input_tokens: 300,
          cache_hit_rate: 140 / 300,
          total_tokens: 300,
          cost: 6,
          average_latency_ms: 100,
          latency_samples: 1,
          models: [
            {
              model: 'internal-fast',
              calls: 3,
              success_calls: 3,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 200,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 140,
              cache_creation_tokens: 50,
              cache_hit_tokens: 140,
              cache_hit_input_tokens: 300,
              total_tokens: 300,
              cost: 6,
              last_seen_ms: NOW_MS,
            },
          ],
        },
        {
          provider: 'openai',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 100,
          output_tokens: 0,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          cache_hit_tokens: 0,
          cache_hit_input_tokens: 100,
          cache_hit_rate: 0,
          total_tokens: 100,
          cost: 4,
          average_latency_ms: 300,
          latency_samples: 3,
          models: [
            {
              model: 'gpt-4o',
              calls: 1,
              success_calls: 1,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 100,
              output_tokens: 0,
              cached_tokens: 0,
              cache_read_tokens: 0,
              cache_creation_tokens: 0,
              cache_hit_tokens: 0,
              cache_hit_input_tokens: 100,
              total_tokens: 100,
              cost: 4,
              last_seen_ms: NOW_MS,
            },
          ],
        },
      ],
    }, 'hour');

    expect(adapted.providerRows).toHaveLength(1);
    expect(adapted.providerRows[0]).toMatchObject({
      id: 'provider:openai',
      label: 'openai',
      filterProvider: 'openai',
      requestCount: 4,
      estimatedCost: 10,
      requestShare: 1,
      costShare: 1,
      tokenShare: 1,
    });
    expect(adapted.providerRows[0].averageLatencyMs).toBeCloseTo(250, 6);
    expect(adapted.providerRows[0].cacheRate).toBeCloseTo(140 / 400, 6);
  });

  it('keeps blank provider disjoint from literal Unknown in providerRows', () => {
    const providerRows = buildProviderRows([], [], [], undefined, [
      {
        provider: '',
        calls: 2,
        success_calls: 2,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 100,
        cost: 2,
        average_latency_ms: null,
        models: [
          {
            model: 'blank-model',
            calls: 2,
            success_calls: 2,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 100,
            output_tokens: 0,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 100,
            cost: 2,
            last_seen_ms: NOW_MS,
          },
        ],
      },
      {
        provider: 'Unknown',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 50,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 50,
        cost: 5,
        average_latency_ms: null,
        models: [
          {
            model: 'literal-model',
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 50,
            output_tokens: 0,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 50,
            cost: 5,
            last_seen_ms: NOW_MS,
          },
        ],
      },
    ]);

    expect(providerRows).toHaveLength(2);
    const blankRow = providerRows.find((row) => row.id === 'provider:');
    const literalRow = providerRows.find((row) => row.id === 'provider:unknown');
    expect(blankRow).toMatchObject({
      label: 'Unknown',
      requestCount: 2,
    });
    expect(blankRow?.filterProvider).toBeUndefined();
    expect(literalRow).toMatchObject({
      label: 'Unknown',
      filterProvider: 'unknown',
      requestCount: 1,
    });

  });

  it('builds provider breakdown from channel_share when provider_stats is omitted and computes latency weighted average', () => {
    const usageRow = (overrides: Partial<UsageRankRow>): UsageRankRow => ({
      id: 'row',
      label: 'row',
      requestCount: 0,
      successCount: 0,
      failureCount: 0,
      successRate: 0,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageLatencyMs: null,
      share: 0,
      ...overrides,
    });
    const credentialRows = [
      usageRow({
        id: 'credential-a',
        label: 'a',
        provider: 'OpenAI',
        models: [
          usageRow({
            id: 'internal-fast',
            label: 'internal-fast',
            model: 'internal-fast',
            inputTokens: 100,
            cacheReadTokens: 90,
            cacheHitTokens: 90,
            cacheHitInputTokens: 100,
          }),
        ],
      }),
      usageRow({
        id: 'credential-b',
        label: 'b',
        provider: 'OpenAI',
        models: [
          usageRow({
            id: 'internal-fast',
            label: 'internal-fast',
            model: 'internal-fast',
            inputTokens: 100,
            cacheReadTokens: 50,
            cacheCreationTokens: 50,
            cacheHitTokens: 50,
            cacheHitInputTokens: 200,
          }),
        ],
      }),
    ];

    const rows = buildProviderRows(
      [
        {
          auth_index: 'auth-a',
          auth_provider_snapshot: 'OpenAI',
          calls: 1,
          success: 1,
          failure: 0,
          tokens: 100,
          cost: 1,
          average_latency_ms: 100,
        },
        {
          auth_index: 'auth-b',
          auth_provider_snapshot: 'openai',
          calls: 3,
          success: 3,
          failure: 0,
          tokens: 300,
          cost: 3,
          average_latency_ms: 300,
        },
      ],
      [],
      credentialRows
    );

    expect(rows).toHaveLength(1);
    expect(rows[0].cacheRate).toBeCloseTo(140 / 300, 6);
    expect(rows[0].averageLatencyMs).toBeCloseTo(250, 6);
  });

  it('keeps blank provider disjoint from literal __empty__ and converges merged case variants to canonical lowercase', () => {
    const rows = buildProviderRows([], [], [], undefined, [
      {
        provider: '',
        calls: 2,
        success_calls: 2,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 110,
        cost: 2,
        average_latency_ms: 100,
        latency_samples: 2,
        models: [
          {
            model: 'shared-model',
            calls: 2,
            success_calls: 2,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 100,
            output_tokens: 10,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 110,
            cost: 2,
            last_seen_ms: NOW_MS,
          },
        ],
      },
      {
        provider: '__empty__',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 50,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 60,
        cost: 1,
        average_latency_ms: 200,
        latency_samples: 1,
        models: [
          {
            model: 'shared-model',
            calls: 1,
            success_calls: 1,
            failure_calls: 0,
            success_rate: 1,
            input_tokens: 50,
            output_tokens: 10,
            cached_tokens: 0,
            cache_read_tokens: 0,
            cache_creation_tokens: 0,
            total_tokens: 60,
            cost: 1,
            last_seen_ms: NOW_MS,
          },
        ],
      },
      {
        provider: 'codex',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 25,
        output_tokens: 5,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 30,
        cost: 2,
        average_latency_ms: 60,
        latency_samples: 1,
      },
      {
        provider: 'Codex',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 25,
        output_tokens: 5,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 30,
        cost: 3,
        average_latency_ms: 100,
        latency_samples: 1,
      },
    ]);

    expect(rows).toHaveLength(3);
    const byId = new Map(rows.map((row) => [row.id, row]));
    expect(byId.get('provider:')).toMatchObject({
      label: 'Unknown',
      requestCount: 2,
      estimatedCost: 2,
    });
    expect(byId.get('provider:')?.filterProvider).toBeUndefined();
    expect(byId.get('provider:__empty__')).toMatchObject({
      label: '__empty__',
      filterProvider: '__empty__',
      requestCount: 1,
      estimatedCost: 1,
    });
    expect(byId.get('provider:codex')).toMatchObject({
      label: 'codex',
      filterProvider: 'codex',
      requestCount: 2,
      estimatedCost: 5,
      averageLatencyMs: 80,
    });
  });


  it('unifies credentialRows case variants and keeps providerRows separate when models are omitted', () => {
    const usageRow = (overrides: Partial<UsageRankRow>): UsageRankRow => ({
      id: 'row',
      label: 'row',
      requestCount: 0,
      successCount: 0,
      failureCount: 0,
      successRate: 0,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageLatencyMs: null,
      share: 0,
      ...overrides,
    });

    const credentialFallbackRows: UsageRankRow[] = [
      usageRow({
        id: 'cred-blank',
        label: 'cred-blank',
        provider: '',
        requestCount: 3,
        successCount: 3,
        totalTokens: 120,
        estimatedCost: 2,
        models: [
          usageRow({
            id: 'shared-model',
            label: 'shared-model',
            model: 'shared-model',
            requestCount: 3,
            successCount: 3,
            totalTokens: 120,
            estimatedCost: 2,
          }),
        ],
      }),
      usageRow({
        id: 'cred-unknown',
        label: 'cred-unknown',
        provider: 'Unknown',
        requestCount: 1,
        successCount: 1,
        totalTokens: 60,
        estimatedCost: 1,
        models: [
          usageRow({
            id: 'shared-model',
            label: 'shared-model',
            model: 'shared-model',
            requestCount: 1,
            successCount: 1,
            totalTokens: 60,
            estimatedCost: 1,
          }),
        ],
      }),
      usageRow({
        id: 'cred-codex-upper',
        label: 'cred-codex-upper',
        provider: 'Codex',
        requestCount: 2,
        successCount: 2,
        totalTokens: 200,
        estimatedCost: 2.5,
        models: [
          usageRow({
            id: 'shared-model',
            label: 'shared-model',
            model: 'shared-model',
            requestCount: 1,
            successCount: 1,
            totalTokens: 100,
            estimatedCost: 2,
          }),
          usageRow({
            id: 'codex-upper-only',
            label: 'codex-upper-only',
            model: 'codex-upper-only',
            requestCount: 1,
            successCount: 1,
            totalTokens: 100,
            estimatedCost: 0.5,
          }),
        ],
      }),
      usageRow({
        id: 'cred-codex-lower',
        label: 'cred-codex-lower',
        provider: 'codex',
        requestCount: 2,
        successCount: 2,
        totalTokens: 300,
        estimatedCost: 4,
        models: [
          usageRow({
            id: 'shared-model',
            label: 'shared-model',
            model: 'shared-model',
            requestCount: 1,
            successCount: 1,
            totalTokens: 150,
            estimatedCost: 3,
          }),
          usageRow({
            id: 'codex-lower-only',
            label: 'codex-lower-only',
            model: 'codex-lower-only',
            requestCount: 1,
            successCount: 1,
            totalTokens: 150,
            estimatedCost: 1,
          }),
        ],
      }),
    ];

    const providerRowsWithoutModels = buildProviderRows([
      {
        auth_index: 'auth-codex',
        auth_provider_snapshot: 'Codex',
        calls: 4,
        success: 4,
        failure: 0,
        tokens: 500,
        cost: 6.5,
        average_latency_ms: 100,
      },
    ]);
    expect(providerRowsWithoutModels[0].models).toEqual([]);
    const fallbackProviders = buildProviderRows([], [], credentialFallbackRows);
    expect(fallbackProviders.map((row) => row.id)).toEqual([
      'provider:codex',
      'provider:',
      'provider:unknown',
    ]);
    expect(fallbackProviders[0]).toMatchObject({
      label: 'codex',
      requestCount: 4,
      estimatedCost: 6.5,
    });

  });

  it('weights merged provider latency by latency_samples, skips latency_samples <= 0, and isolates zero-call averages', () => {
    const sampleWeighted = buildProviderRows([], [], [], undefined, [
      {
        provider: 'Codex',
        calls: 100,
        success_calls: 100,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 110,
        cost: 1,
        average_latency_ms: 100,
        latency_samples: 1,
      },
      {
        provider: 'codex',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 10,
        output_tokens: 5,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 15,
        cost: 1,
        average_latency_ms: 300,
        latency_samples: 1,
      },
      {
        provider: 'codex',
        calls: 50,
        success_calls: 50,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 50,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 50,
        cost: 0,
        average_latency_ms: 999,
        latency_samples: 0,
      },
    ]);
    expect(sampleWeighted).toHaveLength(1);
    expect(sampleWeighted[0].averageLatencyMs).toBeCloseTo(200, 6);

    const unsampledOnly = buildProviderRows([], [], [], undefined, [
      {
        provider: 'codex',
        calls: 10,
        success_calls: 10,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 100,
        cost: 1,
        average_latency_ms: 400,
        latency_samples: 0,
      },
    ]);
    expect(unsampledOnly[0].averageLatencyMs).toBeNull();

    const legacyCallWeighted = buildProviderRows([], [], [], undefined, [
      {
        provider: 'Codex',
        calls: 100,
        success_calls: 100,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 110,
        cost: 1,
        average_latency_ms: 100,
      },
      {
        provider: 'codex',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 10,
        output_tokens: 5,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 15,
        cost: 1,
        average_latency_ms: 300,
      },
      {
        provider: 'codex',
        calls: 0,
        success_calls: 0,
        failure_calls: 0,
        success_rate: 0,
        input_tokens: 0,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 0,
        cost: 0,
        average_latency_ms: 900,
      },
    ]);
    expect(legacyCallWeighted).toHaveLength(1);
    expect(legacyCallWeighted[0].averageLatencyMs).toBeCloseTo((100 * 100 + 300) / 101, 6);

    const unweightedOnly = buildProviderRows([], [], [], undefined, [
      {
        provider: 'codex',
        calls: 0,
        success_calls: 0,
        failure_calls: 0,
        success_rate: 0,
        input_tokens: 0,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        total_tokens: 0,
        cost: 0,
        average_latency_ms: 250,
      },
    ]);
    expect(unweightedOnly[0].averageLatencyMs).toBeCloseTo(250, 6);
  });

  it('computes accurate cacheRate on provider-only provider_stats rows without explicit cache_hit_tokens', () => {
    const rows = buildProviderRows([], [], [], undefined, [
      {
        provider: 'codex',
        calls: 2,
        success_calls: 2,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 200,
        output_tokens: 40,
        cached_tokens: 20,
        cache_read_tokens: 60,
        cache_creation_tokens: 10,
        total_tokens: 240,
        cost: 2,
        average_latency_ms: 100,
      },
      {
        provider: 'OpenAI',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 50,
        cache_creation_tokens: 0,
        cache_hit_tokens: 50,
        cache_hit_input_tokens: 100,
        total_tokens: 110,
        cost: 1,
        average_latency_ms: 100,
      },
      {
        provider: 'openai',
        calls: 1,
        success_calls: 1,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 100,
        output_tokens: 10,
        cached_tokens: 0,
        cache_read_tokens: 30,
        cache_creation_tokens: 0,
        cache_hit_tokens: 999,
        total_tokens: 110,
        cost: 1,
        average_latency_ms: 100,
      },
      {
        provider: 'antigravity',
        calls: 2,
        success_calls: 2,
        failure_calls: 0,
        success_rate: 1,
        input_tokens: 0,
        output_tokens: 0,
        cached_tokens: 0,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        cache_hit_rate: 0.25,
        total_tokens: 0,
        cost: 0,
        average_latency_ms: null,
      },
    ]);

    const byId = new Map(rows.map((row) => [row.id, row]));
    expect(byId.get('provider:codex')?.cacheRate).toBeCloseTo(80 / 200, 6);
    expect(byId.get('provider:openai')?.cacheRate).toBeCloseTo(80 / 200, 6);
    expect(byId.get('provider:antigravity')?.cacheRate).toBeCloseTo(0.25, 6);
  });

  it('never leaks apiKeyRows models or double-counts in legacy buildProviderRows fallbacks', () => {
    const usageRow = (overrides: Partial<UsageRankRow>): UsageRankRow => ({
      id: 'row',
      label: 'row',
      requestCount: 0,
      successCount: 0,
      failureCount: 0,
      successRate: 0,
      totalTokens: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageLatencyMs: null,
      share: 0,
      ...overrides,
    });
    const apiKeyRows = [
      usageRow({
        id: 'shared-key',
        label: 'sk-****1111',
        provider: 'antigravity',
        requestCount: 10,
        successCount: 10,
        totalTokens: 1000,
        estimatedCost: 10,
        models: [
          usageRow({
            id: 'gpt6-astra',
            label: 'gpt6-astra',
            model: 'gpt6-astra',
            requestCount: 5,
            successCount: 5,
            totalTokens: 900,
            estimatedCost: 9,
          }),
          usageRow({
            id: 'gemini',
            label: 'gemini',
            model: 'gemini',
            requestCount: 5,
            successCount: 5,
            totalTokens: 100,
            estimatedCost: 1,
          }),
        ],
      }),
    ];
    const credentialRows = [
      usageRow({
        id: 'cred-ag',
        label: 'ag-cred',
        provider: 'antigravity',
        requestCount: 5,
        successCount: 5,
        totalTokens: 100,
        estimatedCost: 1,
        averageLatencyMs: 120,
        models: [
          usageRow({
            id: 'gemini',
            label: 'gemini',
            model: 'gemini',
            requestCount: 5,
            successCount: 5,
            totalTokens: 100,
            estimatedCost: 1,
          }),
        ],
      }),
    ];

    // 1) Legacy channel_share with weighted latency + no credentialRows: apiKeyRows models must NOT leak onto antigravity.
    const weightedChannelShareRows = buildProviderRows(
      [
        {
          auth_index: 'auth-ag-1',
          auth_provider_snapshot: 'antigravity',
          calls: 90,
          success: 90,
          failure: 0,
          tokens: 900,
          cost: 9,
          average_latency_ms: 100,
        },
        {
          auth_index: 'auth-ag-2',
          auth_provider_snapshot: 'antigravity',
          calls: 10,
          success: 10,
          failure: 0,
          tokens: 100,
          cost: 1,
          average_latency_ms: 1000,
        },
      ],
      apiKeyRows,
      []
    );
    expect(weightedChannelShareRows).toHaveLength(1);
    expect(weightedChannelShareRows[0].averageLatencyMs).toBeCloseTo(190, 6);
    expect(weightedChannelShareRows[0].models).toEqual([]);

    // 2) Legacy empty channel_share with both apiKeyRows and credentialRows must NOT double-count.
    const noDoubleCountRows = buildProviderRows([], apiKeyRows, credentialRows);
    expect(noDoubleCountRows).toHaveLength(1);
    expect(noDoubleCountRows[0]).toMatchObject({
      label: 'antigravity',
      requestCount: 5,
      totalTokens: 100,
      estimatedCost: 1,
      averageLatencyMs: 120,
    });
    expect(noDoubleCountRows[0].models.map((model) => model.model)).toEqual(['gemini']);

    // 4) When provider_stats, channel_share, and credentialRows are all absent, apiKeyRows must NOT synthesize providerRows.
    expect(buildProviderRows([], apiKeyRows, [])).toEqual([]);
    expect(
      adaptUsageAnalyticsData(
        {
          generated_at_ms: NOW_MS,
          granularity: 'day',
          api_key_stats: [
            {
              id: 'shared-key',
              api_key_hash: 'shared-key',
              auth_provider_snapshot: 'antigravity',
              calls: 10,
              success_calls: 10,
              failure_calls: 0,
              success_rate: 1,
              input_tokens: 900,
              output_tokens: 100,
              cached_tokens: 0,
              cache_read_tokens: 0,
              cache_creation_tokens: 0,
              total_tokens: 1000,
              cost: 10,
              average_latency_ms: 100,
              last_seen_ms: NOW_MS,
            },
          ],
        },
        'day'
      ).providerRows
    ).toEqual([]);
  });

  it('uses canonical analytics models to estimate drilldown preview cost', () => {
    const rows = buildDrilldownPreview(
      [
        {
          event_hash: 'event-a',
          timestamp_ms: NOW_MS,
          model: 'deepseek-v4-flash(max)',
          analytics_model: 'deepseek-v4-flash',
          requested_model: 'deepseek-v4-flash(max)',
          resolved_model: 'deepseek-v4-flash-202608',
          endpoint: '/v1/chat/completions',
          method: 'POST',
          path: '/v1/chat/completions',
          auth_index: '0',
          source: 'codex',
          source_hash: 'source-a',
          api_key_hash: 'abcdef1234567890',
          account_snapshot: 'team-alpha',
          auth_label_snapshot: 'prod',
          auth_provider_snapshot: 'openai',
          input_tokens: 60,
          output_tokens: 40,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          reasoning_tokens: 0,
          total_tokens: 100,
          latency_ms: 250,
          failed: false,
          header_error_kind: 'rate_limit',
          header_error_code: 'retry_after',
          header_trace_id: 'req-header',
          header_quota_plan_type: 'plus',
          header_quota_used_percent: 87,
          header_quota_recover_at_ms: 1780000060000,
        },
        {
          event_hash: 'event-b',
          timestamp_ms: NOW_MS,
          model: 'deepseek-v4-flash(high)',
          requested_model: 'deepseek-v4-flash(high)',
          endpoint: '/v1/chat/completions',
          method: 'POST',
          path: '/v1/chat/completions',
          auth_index: '0',
          source: 'codex',
          source_hash: 'source-a',
          api_key_hash: 'abcdef1234567890',
          account_snapshot: 'team-alpha',
          auth_label_snapshot: 'prod',
          auth_provider_snapshot: 'openai',
          input_tokens: 60,
          output_tokens: 40,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          reasoning_tokens: 0,
          total_tokens: 100,
          latency_ms: 250,
          failed: false,
        },
      ],
      [
        {
          id: 'deepseek-v4-flash',
          label: 'deepseek-v4-flash',
          model: 'deepseek-v4-flash',
          requestCount: 10,
          successCount: 10,
          failureCount: 0,
          successRate: 1,
          totalTokens: 1000,
          inputTokens: 700,
          outputTokens: 300,
          cachedTokens: 0,
          cacheReadTokens: 0,
          cacheCreationTokens: 0,
          estimatedCost: 2,
          averageLatencyMs: null,
          share: 1,
        },
      ]
    );

    expect(rows[0]).toMatchObject({
      eventHash: 'event-a',
      model: 'deepseek-v4-flash',
      estimatedCost: 0.2,
      headerErrorKind: 'rate_limit',
      headerErrorCode: 'retry_after',
      headerTraceId: 'req-header',
      headerQuotaPlanType: 'plus',
      headerQuotaUsedPercent: 87,
      headerQuotaRecoverAtMs: 1780000060000,
    });
    expect(rows[1]).toMatchObject({
      eventHash: 'event-b',
      model: 'deepseek-v4-flash',
      estimatedCost: 0.2,
    });
  });
});

describe('cache hit rate', () => {
  it('uses normalized total input as the denominator for Anthropic usage', () => {
    expect(
      computeCacheHitRate({
        inputTokens: 450,
        cacheReadTokens: 300,
        cacheCreationTokens: 50,
        cachedTokens: 0,
      })
    ).toBeCloseTo(300 / 450, 6);
  });

  it('falls back to cached tokens for OpenAI usage where input already includes cache', () => {
    expect(
      computeCacheHitRate({
        inputTokens: 1000,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        cachedTokens: 400,
      })
    ).toBeCloseTo(0.4, 6);
  });

  it('does not double count GPT-5.6 fine-grained cache tokens', () => {
    expect(
      computeCacheHitRate({
        modelName: 'openai/gpt-5.6-sol',
        inputTokens: 152_600,
        cacheReadTokens: 151_000,
        cacheCreationTokens: 1_000,
        cachedTokens: 0,
      })
    ).toBeCloseTo(151_000 / 152_600, 6);
  });

  it('returns 0 without input and clamps malformed ratios to 1', () => {
    expect(
      computeCacheHitRate({
        inputTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        cachedTokens: 0,
      })
    ).toBe(0);
    expect(
      computeCacheHitRate({
        inputTokens: 10,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        cachedTokens: 1000,
      })
    ).toBe(1);
  });
});

describe('model rank derivations', () => {
  const rankRow = (overrides: Partial<UsageRankRow>): UsageRankRow => ({
    id: 'row',
    label: 'row',
    requestCount: 0,
    successCount: 0,
    failureCount: 0,
    successRate: 0,
    totalTokens: 0,
    inputTokens: 0,
    outputTokens: 0,
    cachedTokens: 0,
    cacheReadTokens: 0,
    cacheCreationTokens: 0,
    estimatedCost: 0,
    averageLatencyMs: null,
    share: 0,
    ...overrides,
  });

  it('derives per-row cache hit rate and average cost per call', () => {
    const row = rankRow({
      requestCount: 50,
      inputTokens: 450,
      cacheReadTokens: 300,
      cacheCreationTokens: 50,
      estimatedCost: 10,
    });
    expect(computeRowCacheHitRate(row)).toBeCloseTo(300 / 450, 6);
    expect(computeRowAverageCostPerCall(row)).toBeCloseTo(0.2, 6);
    expect(computeRowAverageCostPerCall(rankRow({ estimatedCost: 10 }))).toBe(0);
  });

  it('uses model-aware cache semantics for GPT-5.6 rank rows', () => {
    const row = rankRow({
      model: 'gpt-5.6-sol',
      label: 'gpt-5.6-sol',
      inputTokens: 152_600,
      cacheReadTokens: 151_000,
      cacheCreationTokens: 1_000,
    });
    expect(computeRowCacheHitRate(row)).toBeCloseTo(151_000 / 152_600, 6);
  });

  it('uses server-normalized cache totals when a display alias hides GPT-5.6', () => {
    const row = rankRow({
      model: 'internal-fast',
      label: 'internal-fast',
      inputTokens: 152_600,
      cacheReadTokens: 151_000,
      cacheCreationTokens: 1_000,
      cacheHitTokens: 151_000,
      cacheHitInputTokens: 152_600,
      cacheHitRate: 151_000 / 152_600,
    });
    expect(computeRowCacheHitRate(row)).toBeCloseTo(151_000 / 152_600, 6);
    expect(computeRowCacheHitRate(rankRow({ models: [row] }))).toBeCloseTo(151_000 / 152_600, 6);
  });

  it('builds the reverse key distribution for a model from API key breakdowns', () => {
    const apiKeyRows = [
      rankRow({
        id: 'hash-a',
        label: 'sk-****aaaa',
        models: [
          rankRow({ id: 'gpt-5.5', label: 'gpt-5.5', totalTokens: 900 }),
          rankRow({ id: 'glm-5', label: 'glm-5', totalTokens: 50 }),
        ],
      }),
      rankRow({
        id: 'hash-b',
        label: 'sk-****bbbb',
        models: [rankRow({ id: 'gpt-5.5', label: 'gpt-5.5', totalTokens: 100 })],
      }),
      rankRow({ id: 'hash-c', label: 'sk-****cccc', models: [] }),
    ];

    const distribution = buildModelKeyDistribution('gpt-5.5', apiKeyRows);

    expect(distribution).toEqual([
      { id: 'hash-a', label: 'sk-****aaaa', totalTokens: 900, share: 0.9 },
      { id: 'hash-b', label: 'sk-****bbbb', totalTokens: 100, share: 0.1 },
    ]);
    expect(buildModelKeyDistribution('unknown-model', apiKeyRows)).toEqual([]);
  });

  it('caps the reverse key distribution at the requested limit', () => {
    const apiKeyRows = Array.from({ length: 6 }, (_, index) =>
      rankRow({
        id: `hash-${index}`,
        label: `sk-****${index}`,
        models: [rankRow({ id: 'gpt-5.5', totalTokens: 100 - index })],
      })
    );
    expect(buildModelKeyDistribution('gpt-5.5', apiKeyRows)).toHaveLength(4);
  });
});

describe('usage anomaly drilldown', () => {
  it('detects request, cost, average-token, and cache-hit anomalies', () => {
    const timeline = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS,
          label: '',
          calls: 10,
          tokens: 100,
          success: 10,
          failure: 0,
          input_tokens: 100,
          output_tokens: 0,
          cache_read_tokens: 80,
          cost: 1,
        },
        {
          bucket_ms: NOW_MS + HOUR_MS,
          label: '',
          calls: 25,
          tokens: 500,
          success: 24,
          failure: 1,
          input_tokens: 500,
          output_tokens: 0,
          cache_read_tokens: 100,
          cost: 3,
        },
      ],
      'hour'
    );

    const analysis = analyzeUsageBucket(timeline, NOW_MS + HOUR_MS);

    expect(analysis?.anomalies.map((item) => item.key)).toEqual([
      'request_spike',
      'cost_spike',
      'token_per_request_spike',
      'cache_hit_drop',
    ]);
    expect(analysis?.causeKeys).toEqual([
      'usage_analytics.cause_request_spike',
      'usage_analytics.cause_cost_spike',
      'usage_analytics.cause_token_per_request_spike',
      'usage_analytics.cause_cache_hit_drop',
    ]);
  });

  it('does not treat zero-request buckets as health anomaly samples', () => {
    const timeline = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS,
          label: '',
          calls: 10,
          tokens: 100,
          success: 9,
          failure: 1,
          input_tokens: 100,
          cache_read_tokens: 80,
          cost: 1,
          average_latency_ms: 500,
        },
        {
          bucket_ms: NOW_MS + HOUR_MS,
          label: '',
          calls: 0,
          tokens: 0,
          success: 0,
          failure: 0,
          input_tokens: 0,
          cache_read_tokens: 0,
          cost: 0,
        },
        {
          bucket_ms: NOW_MS + 2 * HOUR_MS,
          label: '',
          calls: 10,
          tokens: 100,
          success: 5,
          failure: 5,
          input_tokens: 100,
          cache_read_tokens: 80,
          cost: 1,
          average_latency_ms: 400,
        },
      ],
      'hour'
    );

    const emptyAnalysis = analyzeUsageBucket(timeline, NOW_MS + HOUR_MS);
    expect(emptyAnalysis?.changes).toMatchObject({
      requestCount: -1,
      cacheHitRate: 0,
      averageTokensPerRequest: 0,
      failureRate: 0,
      averageLatencyMs: 0,
    });
    expect(emptyAnalysis?.anomalies).toEqual([]);

    const recoveryAnalysis = analyzeUsageBucket(timeline, NOW_MS + 2 * HOUR_MS);
    expect(recoveryAnalysis?.changes).toMatchObject({
      requestCount: 1,
      cacheHitRate: 0,
      averageTokensPerRequest: 0,
      failureRate: 0,
      averageLatencyMs: 0,
    });
    expect(recoveryAnalysis?.anomalies).toEqual([]);
  });

  it('uses direction-aware anomaly cause copy', () => {
    expect(
      buildUsageAnomalyCauseKeys({
        requestCount: -0.8,
        totalTokens: -0.8,
        inputTokens: -0.8,
        outputTokens: -0.8,
        cachedTokens: 0,
        cacheCreationTokens: 0,
        estimatedCost: -0.7,
        cacheHitRate: 0,
        averageTokensPerRequest: 0,
      })
    ).toEqual(['usage_analytics.cause_request_drop', 'usage_analytics.cause_cost_drop']);
  });

  it('detects cache growth from fine-grained cache buckets', () => {
    const timeline = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS,
          label: '',
          calls: 1,
          tokens: 100,
          success: 1,
          failure: 0,
          input_tokens: 100,
          cache_read_tokens: 10,
          cache_creation_tokens: 0,
        },
        {
          bucket_ms: NOW_MS + HOUR_MS,
          label: '',
          calls: 1,
          tokens: 100,
          success: 1,
          failure: 0,
          input_tokens: 100,
          cache_read_tokens: 25,
          cache_creation_tokens: 5,
        },
      ],
      'hour'
    );

    const analysis = analyzeUsageBucket(timeline, NOW_MS + HOUR_MS);

    expect(analysis?.changes.cachedTokens).toBe(2);
    expect(analysis?.causeKeys).toContain('usage_analytics.cause_cache_growth');
  });

  it('builds stable monitoring detail query parameters', () => {
    const point = buildUsageTimeline(
      [
        {
          bucket_ms: NOW_MS,
          label: '',
          calls: 1,
          tokens: 1,
          success: 1,
          failure: 0,
        },
      ],
      'hour'
    )[0];

    expect(
      buildMonitoringDetailUrl(point, {
        model: 'gpt-4o',
        apiKeyHash: ' ABCDEF1234 ',
        provider: 'OpenAI',
        authFile: 'codex-auth.json',
        projectId: 'project-1',
        requestType: 'codex',
        status: 'failed',
        searchQuery: ' req-42 ',
        minLatencyMs: '10000',
        cacheStatus: 'hit',
      })
    ).toBe(
      `/monitoring?from_ms=${NOW_MS}&to_ms=${NOW_MS + HOUR_MS}&model=gpt-4o&api_key_hashes=abcdef1234&provider=openai&auth_file=codex-auth.json&project_id=project-1&request_type=codex&status=failed&search=req-42&min_latency_ms=10000&cache_status=hit`
    );
  });

  it('displays updated CPA v8 provider aliases for Interactions, native, and OpenAI credentials over stale snapshots', () => {
    const credentialDisplayContext = {
      authMetaMap: new Map(),
      authFileMap: new Map(),
      sourceInfoMap: buildSourceInfoMap({
        interactionsApiKeys: [
          {
            name: 'Interactions Alias',
            apiKey: 'AIza-inter-1234567890',
            authIndex: 'inter-idx-1',
          },
        ],
        claudeApiKeys: [
          {
            name: 'Anthropic Renamed',
            prefix: 'old-claude',
            apiKey: 'sk-ant-1234567890abcdef',
            authIndex: 'claude-idx-1',
          },
        ],
        openaiCompatibility: [
          {
            name: 'OpenRouter Renamed',
            baseUrl: 'https://openrouter.ai/api/v1',
            apiKeyEntries: [{ apiKey: 'sk-or-1111111111aaaa', authIndex: 'or-idx-1' }],
          },
        ],
      }),
      channelByAuthIndex: new Map(),
    };

    const rows = buildCredentialRows(
      [
        {
          id: 'cred-interactions',
          source: 'm:AIza...7890',
          source_hash: 'hash-inter',
          auth_index: 'inter-idx-1',
          auth_file_snapshot: '',
          account_snapshot: 'interactions-apikey',
          auth_label_snapshot: 'interactions-apikey',
          auth_provider_snapshot: 'interactions',
          calls: 5,
          success_calls: 5,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 200,
          output_tokens: 50,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 250,
          cost: 0.25,
          average_latency_ms: 420,
          last_seen_ms: NOW_MS,
        },
        {
          id: 'cred-claude',
          source: 't:old-claude',
          source_hash: 'hash-claude',
          auth_index: 'claude-idx-1',
          auth_file_snapshot: '',
          account_snapshot: 'Old Claude Name',
          auth_label_snapshot: 'Old Claude Name',
          auth_provider_snapshot: 'claude',
          calls: 2,
          success_calls: 2,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 80,
          output_tokens: 20,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 100,
          cost: 0.1,
          average_latency_ms: 300,
          last_seen_ms: NOW_MS,
        },
        {
          id: 'cred-openai',
          source: 'm:sk-o...aaaa',
          source_hash: 'hash-openai',
          auth_index: 'or-idx-1',
          auth_file_snapshot: '',
          account_snapshot: 'Old OpenRouter',
          auth_label_snapshot: 'Old OpenRouter',
          auth_provider_snapshot: 'openai',
          calls: 1,
          success_calls: 1,
          failure_calls: 0,
          success_rate: 1,
          input_tokens: 40,
          output_tokens: 10,
          cached_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          total_tokens: 50,
          cost: 0.05,
          average_latency_ms: 250,
          last_seen_ms: NOW_MS,
        },
      ],
      undefined,
      credentialDisplayContext
    );

    expect(rows[0]).toMatchObject({
      id: 'cred-interactions',
      label: 'Interactions Alias',
      account: 'Interactions Alias',
      provider: 'interactions',
    });
    expect(rows[1]).toMatchObject({
      id: 'cred-claude',
      label: 'Anthropic Renamed',
      account: 'Anthropic Renamed',
      provider: 'claude',
    });
    expect(rows[2]).toMatchObject({
      id: 'cred-openai',
      label: 'OpenRouter Renamed',
      account: 'OpenRouter Renamed',
      provider: 'openai',
    });
  });

  it('marks cost formatting and comparison cost deltas unavailable in degraded mode', () => {
    expect(formatCostMetricValue(0, true)).toBe(UNAVAILABLE_COST_DISPLAY);
    expect(formatCostMetricValue(12.5, false)).toBe('$12.50');
    expect(
      isPricingUnavailableCoverage({
        scope: 'time_range',
        mode: 'mixed',
        raw_complete: true,
        core_aggregate_used: true,
        raw_deleted_event_count: 0,
        min_deleted_timestamp_ms: 0,
        max_deleted_timestamp_ms: 0,
        fidelity_limitations: ['pricing_metrics_unavailable'],
        pricing_unavailable: true,
      })
    ).toBe(true);
    expect(
      isComparisonPricingUnavailableCoverage({
        scope: 'time_range',
        mode: 'mixed',
        raw_complete: true,
        core_aggregate_used: true,
        raw_deleted_event_count: 0,
        min_deleted_timestamp_ms: 0,
        max_deleted_timestamp_ms: 0,
        fidelity_limitations: ['comparison_pricing_unavailable'],
        comparison_pricing_unavailable: true,
      })
    ).toBe(true);

    const delta = buildUsageSummaryDelta(
      {
        requestCount: 150,
        failureCount: 5,
        successRate: 145 / 150,
        totalTokens: 3000,
        inputTokens: 2000,
        outputTokens: 1000,
        cachedTokens: 0,
        cacheReadTokens: 0,
        cacheCreationTokens: 0,
        estimatedCost: 0,
        averageLatencyMs: 200,
        p95LatencyMs: 400,
        p95TtftMs: null,
        averageCostPerCall: 0,
        rpm30m: 0,
        tpm30m: 0,
      },
      {
        from_ms: NOW_MS - HOUR_MS,
        to_ms: NOW_MS,
        total_calls: 100,
        success_calls: 95,
        failure_calls: 5,
        success_rate: 0.95,
        total_tokens: 2000,
        total_cost: 10,
      },
      true
    );
    expect(delta.hasComparison).toBe(true);
    expect(delta.requestCount).toBeCloseTo(0.5);
    expect(delta.totalTokens).toBeCloseTo(0.5);
    expect(delta.estimatedCost).toBe(0);
  });

  it('suppresses pure share-based spend anomalies while preserving failure anomalies when pricing is unavailable', () => {
    const makeRow = (overrides: Partial<UsageRankRow>): UsageRankRow => ({
      id: 'row',
      label: 'row',
      requestCount: 100,
      successCount: 100,
      failureCount: 0,
      successRate: 1,
      totalTokens: 1000,
      inputTokens: 600,
      outputTokens: 400,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0,
      averageLatencyMs: null,
      share: 0,
      ...overrides,
    });
    const rows: UsageRankRow[] = [
      makeRow({
        id: 'healthy-heavy-token-key',
        label: 'sk-****1111',
        share: 0.55,
        totalTokens: 90000,
        failureCount: 0,
        successRate: 1,
      }),
      makeRow({
        id: 'low-failure-heavy-token-key',
        label: 'sk-****2222',
        share: 0.35,
        requestCount: 100,
        successCount: 99,
        failureCount: 1,
        successRate: 0.99,
        totalTokens: 60000,
      }),
      makeRow({
        id: 'medium-failure-lower-tokens',
        label: 'sk-****3333',
        share: 0.05,
        requestCount: 100,
        successCount: 95,
        failureCount: 5,
        successRate: 0.95,
        totalTokens: 5000,
      }),
      makeRow({
        id: 'medium-failure-higher-tokens',
        label: 'sk-****4444',
        share: 0.03,
        requestCount: 100,
        successCount: 95,
        failureCount: 5,
        successRate: 0.95,
        totalTokens: 15000,
      }),
      makeRow({
        id: 'high-failure-key',
        label: 'sk-****5555',
        share: 0.02,
        requestCount: 100,
        successCount: 90,
        failureCount: 10,
        successRate: 0.9,
        totalTokens: 2000,
      }),
    ];

    const defaultAnomalies = buildKeyAnomalies(rows);
    expect(defaultAnomalies.find((item) => item.id === 'healthy-heavy-token-key')).toMatchObject({
      severity: 'high',
      reasonKey: 'usage_analytics.anomaly_reason_cost_spike',
    });

    const degradedAnomalies = buildKeyAnomalies(rows, { pricingUnavailable: true });
    expect(
      degradedAnomalies.some(
        (item) => item.reasonKey === 'usage_analytics.anomaly_reason_cost_spike'
      )
    ).toBe(false);
    expect(degradedAnomalies.map((item) => item.id)).toEqual([
      'high-failure-key',
      'medium-failure-higher-tokens',
      'medium-failure-lower-tokens',
      'low-failure-heavy-token-key',
    ]);
    expect(degradedAnomalies).toMatchObject([
      {
        id: 'high-failure-key',
        severity: 'high',
        reasonKey: 'usage_analytics.anomaly_reason_error_rate',
      },
      {
        id: 'medium-failure-higher-tokens',
        severity: 'medium',
        reasonKey: 'usage_analytics.anomaly_reason_error_rate',
      },
      {
        id: 'medium-failure-lower-tokens',
        severity: 'medium',
        reasonKey: 'usage_analytics.anomaly_reason_error_rate',
      },
      {
        id: 'low-failure-heavy-token-key',
        severity: 'low',
        reasonKey: 'usage_analytics.anomaly_reason_usage_skew',
      },
    ]);
  });
});

describe('monitoring deep-link helpers', () => {
  it('validates drilldown eligibility and formats canonical monitoring query parameters', () => {
    expect(canDrillToMonitoring({ provider: 'codex' })).toBe(true);
    expect(canDrillToMonitoring({ apiKeyHash: '__no_matching_api_key_id__' })).toBe(false);
    expect(canDrillToMonitoring({ apiKeyHashes: ['__no_matching_api_key_id__'] })).toBe(false);
    expect(canDrillToMonitoring({ provider: '   ' })).toBe(false);
    expect(canDrillToMonitoring({ provider: 'all' })).toBe(true);

    const url = buildMonitoringDetailUrl(
      { bucketMs: 1_780_000_000_000, bucketEndMs: 1_780_003_600_000 },
      {
        provider: 'Codex',
        authFile: 'auth.json',
        account: 'acct-1@example.com',
        channel: 'chan-primary',
        authIndex: 'auth-idx-9',
        clientCategory: 'ide',
        failCode: 'rate_limit',
        tab: 'accounts',
      }
    );
    const params = new URLSearchParams(url.slice(url.indexOf('?')));
    expect(url.startsWith('/monitoring?')).toBe(true);
    expect(params.get('tab')).toBe('accounts');
    expect(params.get('provider')).toBe('codex');
    expect(params.get('auth_file')).toBe('auth.json');
    expect(params.get('account')).toBe('acct-1@example.com');
    expect(params.get('channel')).toBe('chan-primary');
    expect(params.get('auth_index')).toBe('auth-idx-9');
    expect(params.get('client_category')).toBe('ide');
    expect(params.get('fail_code')).toBe('rate_limit');
  });

  it('carries every manually selected hash and other filters to monitoring', () => {
    const url = buildMonitoringDetailUrl(null, {
      apiKeyHash: 'hash-a', apiKeyHashes: ['hash-a', 'hash-b'],
      model: 'gpt-4o', provider: 'OpenAI', status: 'failed',
    });
    const params = new URLSearchParams(url.slice(url.indexOf('?')));
    expect(params.getAll('api_key_hashes')).toEqual(['hash-a', 'hash-b']);
    expect(params.get('model')).toBe('gpt-4o');
    expect(params.get('provider')).toBe('openai');
    expect(params.get('status')).toBe('failed');
  });

  it('fails closed on sentinel apiKey scopes that have no resolvable apiKeyId', () => {
    expect(canDrillToMonitoring({ apiKeyId: 'key_prod' })).toBe(true);
    expect(
      canDrillToMonitoring({ apiKeyHash: '__no_matching_api_key_id__', apiKeyId: 'key_prod' })
    ).toBe(false);
    expect(
      canDrillToMonitoring({
        apiKeyId: 'missing-key',
        apiKeyHash: '__no_matching_api_key_id__',
        apiKeyHashes: ['__no_matching_api_key_id__'],
      })
    ).toBe(false);
    expect(
      canDrillToMonitoring({
        apiKeyHash: '__no_matching_api_key_id__',
        apiKeyHashes: ['hash-active'],
      })
    ).toBe(false);
    expect(
      canDrillToMonitoring({
        apiKeyHashes: ['__no_matching_api_key_id__', 'hash-active'],
      })
    ).toBe(false);
    expect(canDrillToMonitoring({ apiKeyHashes: ['__no_matching_api_key_id__'] })).toBe(false);
    expect(canDrillToMonitoring({ apiKeyHash: 'abcdef1234' })).toBe(true);
  });

  it('keeps the fail-closed sentinel in detail URLs instead of widening them', () => {
    const point = { bucketMs: 1_780_000_000_000, bucketEndMs: 1_780_003_600_000 };
    const sentinelUrl = buildMonitoringDetailUrl(point, {
      apiKeyHash: '__no_matching_api_key_id__',
    });
    expect(new URLSearchParams(sentinelUrl.slice(sentinelUrl.indexOf('?'))).get('api_key_hash')).toBe(
      '__no_matching_api_key_id__'
    );

    const unresolvedUrl = buildMonitoringDetailUrl(point, {
      apiKeyHash: '__no_matching_api_key_id__',
      apiKeyId: 'missing-key',
      apiKeyHashes: ['__no_matching_api_key_id__'],
    });
    const unresolvedParams = new URLSearchParams(unresolvedUrl.slice(unresolvedUrl.indexOf('?')));
    expect(unresolvedParams.has('apiKeyId')).toBe(false);
    expect(unresolvedParams.get('api_key_hash')).toBe('__no_matching_api_key_id__');

    const resolvedUrl = buildMonitoringDetailUrl(point, {
      apiKeyHash: 'hash-active',
      apiKeyId: 'key_prod',
      apiKeyHashes: ['hash-active'],
    });
    const resolvedParams = new URLSearchParams(resolvedUrl.slice(resolvedUrl.indexOf('?')));
    expect(resolvedParams.get('apiKeyId')).toBe('key_prod');
    expect(resolvedParams.has('api_key_hash')).toBe(false);
  });

  it('omits range parameters for missing bounds while keeping active filters', () => {
    const url = buildMonitoringDetailUrl(null, {
      provider: 'codex',
      model: 'gpt-4o',
      apiKeyId: 'key_prod',
      apiKeyHashes: ['hash-active'],
      status: 'failed',
    });
    const params = new URLSearchParams(url.slice(url.indexOf('?')));
    expect(params.has('from_ms')).toBe(false);
    expect(params.has('to_ms')).toBe(false);
    expect(params.get('provider')).toBe('codex');
    expect(params.get('model')).toBe('gpt-4o');
    expect(params.get('apiKeyId')).toBe('key_prod');
    expect(params.get('status')).toBe('failed');
  });
});

describe('credential drilldown filter preservation', () => {
  const credentialContext = {
    authMetaMap: new Map([
      [
        'auth-idx-1',
        {
          authIndex: 'auth-idx-1',
          label: 'Codex Primary',
          account: 'ops@example.com',
          provider: 'codex',
          status: 'active',
          disabled: false,
          unavailable: false,
          runtimeOnly: false,
          planType: 'pro',
          updatedAt: '2026-07-01T00:00:00Z',
        },
      ],
    ]),
    authFileMap: new Map([['auth-idx-1', { name: 'codex-primary.json', type: 'codex' }]]),
    sourceInfoMap: buildSourceInfoMap({}),
    channelByAuthIndex: new Map(),
  };

  it('resolves an active credential filter into monitoring auth_index/auth_file/account', () => {
    expect(resolveCredentialDrillFilters('auth-idx-1', credentialContext)).toMatchObject({
      authIndex: 'auth-idx-1',
      authFile: 'codex-primary.json',
    });
    expect(resolveCredentialDrillFilters('Codex Primary', credentialContext)).toMatchObject({
      authIndex: 'auth-idx-1',
    });
    expect(resolveCredentialDrillFilters('all', credentialContext)).toEqual({});
    // Unknown credential without context falls back to a search term.
    expect(resolveCredentialDrillFilters('codex-primary.json', undefined)).toEqual({
      authFile: 'codex-primary.json',
    });
  });

  it('carries the credential constraint while preserving an unrelated base search query', () => {
    const merged = applyCredentialDrillFilters(
      { model: 'gpt-4o', searchQuery: 'cursor' },
      'auth-idx-1',
      credentialContext
    );
    expect(merged).toMatchObject({
      model: 'gpt-4o',
      searchQuery: 'cursor',
      authIndex: 'auth-idx-1',
      authFile: 'codex-primary.json',
    });

    // A raw credential value with no metadata match still carries through as auth_index,
    // while a filename-like value keeps an auth_file and search fallback.
    const combined = applyCredentialDrillFilters(
      { searchQuery: 'cursor' },
      'codex-primary.json',
      credentialContext
    );
    const url = buildMonitoringDetailUrl(
      { bucketMs: 1_780_000_000_000, bucketEndMs: 1_780_003_600_000 },
      combined
    );
    const params = new URLSearchParams(url.slice(url.indexOf('?')));
    expect(params.get('search')).toBe('cursor');
    expect(params.get('auth_file')).toBe('codex-primary.json');
    expect(canDrillToMonitoring(combined)).toBe(true);

    // Without a credential display context, an unresolvable credential falls back to a
    // free-text search term which is merged with (never replaces) an active search.
    const fallback = applyCredentialDrillFilters(
      { searchQuery: 'cursor' },
      'unknown-credential-xyz',
      undefined
    );
    const fallbackUrl = buildMonitoringDetailUrl(
      { bucketMs: 1_780_000_000_000, bucketEndMs: 1_780_003_600_000 },
      fallback
    );
    const fallbackParams = new URLSearchParams(fallbackUrl.slice(fallbackUrl.indexOf('?')));
    expect(fallbackParams.get('search')).toBe('cursor unknown-credential-xyz');
  });
});

describe('usage analytics CSV export', () => {
  it('neutralizes formula prefixes, prepends UTF-8 BOM, and uses CRLF line endings', () => {
    expect(sanitizeCsvCell('=SUM(A1:A2)')).toBe("'=SUM(A1:A2)");
    expect(sanitizeCsvCell('+1+1')).toBe("'+1+1");
    expect(sanitizeCsvCell('-cmd')).toBe("'-cmd");
    expect(sanitizeCsvCell('@HYPERLINK')).toBe("'@HYPERLINK");
    expect(sanitizeCsvCell('\t=2*3')).toBe("'\t=2*3");
    expect(sanitizeCsvCell('  =cmd()')).toBe("'  =cmd()");
    expect(sanitizeCsvCell('|cmd')).toBe("'|cmd");
    expect(sanitizeCsvCell('\u200B=SUM(A1)')).toBe("'\u200B=SUM(A1)");
    expect(sanitizeCsvCell('\uFEFF=1+1')).toBe("'\uFEFF=1+1");
    expect(sanitizeCsvCell('\x01=SUM(A1)')).toBe("'\x01=SUM(A1)");
    expect(sanitizeCsvCell('\u2060+1')).toBe("'\u2060+1");
    expect(sanitizeCsvCell(-42)).toBe('-42');
    expect(sanitizeCsvCell(-0.5)).toBe('-0.5');
    expect(sanitizeCsvCell(Number.NaN)).toBe('');
    expect(escapeCsvField('a,"b"\nc')).toBe('"a,""b""\nc"');

    const serialized = serializeCsvRows(
      ['col_a', 'col_b'],
      [['=1+1', 'plain, value']]
    );
    expect(serialized.startsWith('\uFEFF')).toBe(true);
    expect(serialized).toBe('\uFEFFcol_a,col_b\r\n\'=1+1,"plain, value"');
    expect(buildCsvExportFilename('apiKeys', '7d')).toBe(
      'usage-analytics-insights-7d.csv'
    );
    expect(buildCsvExportFilename('performance', 'today')).toBe(
      'usage-analytics-performance-today.csv'
    );
    expect(buildCsvExportFilename('rhythm', 'this_week')).toBe(
      'usage-analytics-rhythm-this_week.csv'
    );
  });

  it('exports active tab datasets safely without raw secrets, user_agent, fail_body, or request_id', () => {
    const apiKeyResult = buildUsageAnalyticsCsvExport({
      activeTab: 'insights',
      insightsFocusDimension: 'apiKeys',
      timeline: [],
      modelRows: [],
      apiKeyRows: [
        {
          id: 'abcdef1234567890',
          label: '=Team Alpha (sk-****7890)',
          apiKeyHash: 'abcdef1234567890',
          apiKeyCopyValue: 'sk-secret-raw-token',
          requestCount: 15,
          successCount: 14,
          failureCount: 1,
          successRate: 14 / 15,
          totalTokens: 2500,
          inputTokens: 1500,
          outputTokens: 900,
          cachedTokens: 100,
          cacheReadTokens: 100,
          cacheCreationTokens: 0,
          estimatedCost: 1.25,
          averageLatencyMs: 200,
          share: 0.5,
          contexts: [
            {
              id: 'ctx-1',
              provider: 'openai',
              account: 'user@example.com',
              authIndex: 'auth-1',
              source: 'raw-ua-or-source',
              sourceHash: 'src-hash',
              requestCount: 15,
              successCount: 14,
              failureCount: 1,
              successRate: 14 / 15,
              totalTokens: 2500,
              estimatedCost: 1.25,
              averageLatencyMs: 200,
              failureRate: 1 / 15,
              lastSeenMs: 1_780_000_000_000,
            },
          ],
        },
      ],
      credentialRows: [],
      providerRows: [],
      heatmap: [],
      pricingUnavailable: true,
      timeRange: '24h',
    });

    expect(apiKeyResult).not.toBeNull();
    expect(apiKeyResult?.filename).toBe('usage-analytics-insights-24h.csv');
    expect(apiKeyResult?.content.startsWith('\uFEFF')).toBe(true);
    expect(apiKeyResult?.content).toContain('—');
    expect(apiKeyResult?.content).not.toContain('sk-secret-raw-token');
    expect(apiKeyResult?.content).not.toContain('fail_body');
    expect(apiKeyResult?.content).not.toContain('user_agent');
    expect(apiKeyResult?.content).not.toContain('request_id');

    const emptyInsights = buildUsageAnalyticsCsvExport({
      activeTab: 'insights',
      timeline: [],
      modelRows: [],
      apiKeyRows: [],
      credentialRows: [],
      providerRows: [],
      heatmap: [],
      timeRange: 'today',
    });
    expect(emptyInsights).toBeNull();
  });

  it('exports em-dash (never 0.000000) for unpriced trend buckets and priced_calls === 0', () => {
    const result = buildUsageAnalyticsCsvExport({
      activeTab: 'performance',
      timeline: [],
      modelRows: [],
      apiKeyRows: [],
      credentialRows: [],
      providerRows: [],
      heatmap: [],
      cubeTrend: {
        buckets: [1_780_000_000_000, 1_780_003_600_000],
        bucketLabels: ['06/08 09:00', '06/08 10:00'],
        granularity: 'hour',
        metric: 'cost',
        groupBy: 'total',
        comparisonValues: null,
        series: [
          {
            id: 'total',
            label: 'Total',
            filterValue: '',
            isOther: false,
            values: [2, null],
            callsByBucket: [2, 3],
            tokensByBucket: [500, 12000],
            costByBucket: [2, null],
            pricedCallsByBucket: [2, 0],
            totalValue: 2,
          },
        ],
      },
      pricingUnavailable: false,
      timeRange: 'today',
    });

    expect(result).not.toBeNull();
    const [header, firstRow, secondRow] = result!.content.replace(/^\uFEFF/, '').split('\r\n');
    expect(header).toContain('estimated_cost_usd');
    expect(firstRow.split(',')).toContain('2.000000');
    // Second bucket has priced_calls === 0: both cost columns are unavailable.
    expect(secondRow.split(',')).toContain('—');
    expect(secondRow).not.toContain('0.000000');
  });

  it('always merges baseSearch and resolvedSearch in applyCredentialDrillFilters when resolvedSearch contains baseSearch', () => {
    const merged = applyCredentialDrillFilters(
      { searchQuery: 'prod' },
      'prod-backup'
    );
    expect(merged.searchQuery).toBe('prod prod-backup');

    const kept = applyCredentialDrillFilters(
      { searchQuery: 'prod-backup' },
      'prod'
    );
    expect(kept.searchQuery).toBe('prod-backup');
  });

  it('builds telemetry filters with resolved credential -> auth_files and fail-closed sentinel handling', () => {
    const credentialDisplayContext = {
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
      authFileMap: new Map([['auth-idx-1', { name: 'codex-primary.json', type: 'codex' }]]),
      sourceInfoMap: buildSourceInfoMap({}),
      channelByAuthIndex: new Map(),
    };

    expect(
      buildUsageAnalyticsTelemetryFilters(
        {
          model: 'gpt-4o',
          provider: 'Codex',
          apiKeyHashes: ['hash-1', 'hash-2'],
          credential: 'auth-idx-1',
          clientCategory: 'ide',
          status: 'failed',
          minLatencyMs: '3000',
          cacheStatus: 'hit',
        },
        credentialDisplayContext
      )
    ).toEqual({
      models: ['gpt-4o'],
      providers: ['codex'],
      api_key_hashes: ['hash-1', 'hash-2'],
      auth_files: ['codex-primary.json'],
      client_category: 'ide',
      failed_only: true,
      min_latency_ms: 3000,
      cache_status: 'hit',
    });

    expect(
      buildUsageAnalyticsTelemetryFilters({
        apiKeyHash: '__no_matching_api_key_id__',
        apiKeyHashes: ['hash-1'],
      })
    ).toEqual({
      api_key_hashes: ['__no_matching_api_key_id__'],
    });

    expect(
      buildUsageAnalyticsTelemetryFilters(
        {
          authFile: 'other.json',
          credential: 'auth-idx-1',
        },
        credentialDisplayContext
      )
    ).toEqual({
      auth_files: ['other.json'],
      auth_indices: ['auth-idx-1'],
    });

    expect(
      buildUsageAnalyticsTelemetryFilters(
        {
          authFile: 'other.json',
          credential: 'codex-primary.json',
        },
        credentialDisplayContext
      )
    ).toEqual({
      auth_files: ['other.json'],
      auth_indices: ['auth-idx-1'],
    });

    expect(
      buildUsageAnalyticsTelemetryFilters(
        {
          authFile: 'other.json',
          credential: 'unmapped-other.json',
        },
        credentialDisplayContext
      )
    ).toEqual({
      auth_files: ['other.json'],
      credential_ids: ['unmapped-other.json'],
    });
  });

  it('exports phase-3 telemetry performance rows safely with em-dash for null stats and formula protection', () => {
    const csv = buildUsageAnalyticsCsvExport({
      activeTab: 'performance',
      timeline: [],
      modelRows: [],
      apiKeyRows: [],
      credentialRows: [],
      providerRows: [],
      heatmap: [],
      telemetry: {
        generated_at_ms: 1_780_000_000_000,
        tps_mode: 'exclude_ttft',
        dimension: 'model',
        window: {
          from_ms: 1_780_000_000_000,
          to_ms: 1_780_003_600_000,
          timezone: 'UTC',
          requested_granularity: 'hour',
          granularity: 'hour',
          coarsened: false,
        },
        coverage: {
          fact_requests: 10,
          retained_requests: 10,
          retention_start_ms: null,
          is_truncated_by_retention: false,
          missing_response_model_calls: 0,
        },
        summary: {
          total_calls: 10,
          failed_calls: 1,
          success_rate: 90,
          latency: { samples: 10, sampled: false, avg: 200, p50: 180, p95: 400 },
          ttft: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
          tps: { samples: 8, sampled: false, avg: 44, p50: 42.5, p95: 65.25 },
        },
        buckets: [],
        by_dimension: [],
        model_provider_matrix: [
          {
            key: '=CMD()',
            secondary_key: 'codex',
            calls: 10,
            failed_calls: 1,
            success_rate: 90,
            latency: { samples: 10, sampled: false, avg: 200, p50: 180, p95: 400 },
            ttft: { samples: 0, sampled: false, avg: null, p50: null, p95: null },
            tps: { samples: 8, sampled: false, avg: 44, p50: 42.5, p95: 65.25 },
          },
        ],
        scatter: [],
        movers: { risers: [], fallers: [], baseline_mode: 'unavailable' },
        failure_groups: [],
        substitution_pairs: [],
      },
      timeRange: 'today',
    });

    expect(csv).not.toBeNull();
    expect(csv?.content.startsWith('\uFEFF')).toBe(true);
    expect(csv?.content).toContain('\r\n');
    expect(csv?.content).toContain("'=CMD()");
    expect(csv?.content).toContain('90.00%');
    expect(csv?.content).toContain('42.50');
    expect(csv?.content).toContain('—');
    expect(csv?.content).not.toContain('fail_body');
    expect(csv?.content).not.toContain('user_agent');
  });
});

describe('usage analytics bounds, cube server key filters, and rhythm cell parity', () => {
  it('guards buildUsageHeatmapRangeContext and getUsageRangeBounds against out-of-range and oversized spans', () => {
    for (const bounds of [
      { fromMs: 1e17, toMs: 1e17 + 3_600_000 },
      { fromMs: Number.MAX_SAFE_INTEGER - 3_600_000, toMs: Number.MAX_SAFE_INTEGER },
      { fromMs: Date.UTC(2025, 0, 1), toMs: Date.UTC(2025, 0, 1) + 401 * 86_400_000 },
      { fromMs: Number.NaN, toMs: Date.UTC(2026, 0, 1) },
    ]) {
      const ctx = buildUsageHeatmapRangeContext(bounds, 'en-US', 'UTC');
      expect(ctx.dayCount).toBe(0);
      expect(ctx.sampleWindowCount).toBe(0);
      expect(ctx.cellSamples).toEqual({});
      expect(
        getUsageRangeBounds(
          {
            timeRange: 'custom',
            customRange: { startMs: bounds.fromMs, endMs: bounds.toMs },
          },
          NOW_MS
        )
      ).toBeNull();
    }
  });

  it('forwards apiKeyHash and apiKeyHashes in buildUsageAnalyticsCubeServerFilters', () => {
    expect(
      buildUsageAnalyticsCubeServerFilters({
        apiKeyHash: 'hash_prod',
        authFile: 'auth.json',
      })
    ).toEqual({
      api_key_hashes: ['hash_prod'],
      auth_files: ['auth.json'],
    });

    expect(
      buildUsageAnalyticsCubeServerFilters({
        apiKeyHash: 'all',
        apiKeyHashes: ['hash_a', 'hash_b', 'hash_a'],
      })
    ).toEqual({
      api_key_hashes: ['hash_a', 'hash_b'],
    });

    expect(
      buildUsageAnalyticsCubeServerFilters({
        apiKeyHash: 'all',
      })
    ).toEqual({});
  });

  it('formats Rhythm sub-cent cost KPI as <$0.01 while preserving $0.00 and unavailable em-dash', () => {
    const t = (key: string) => key;
    const baseSummary: UsageSummaryMetrics = {
      requestCount: 12,
      totalTokens: 1200,
      inputTokens: 800,
      outputTokens: 400,
      cachedTokens: 0,
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      estimatedCost: 0.002,
      averageCostPerCall: 0.00016,
      successRate: 1,
      failureCount: 0,
      averageLatencyMs: 120,
      p95LatencyMs: 240,
      p95TtftMs: 90,
      rpm30m: 0,
      tpm30m: 0,
    };
    const subCent = buildUsageHeatmapSummaryCards({
      locale: 'en-US',
      pricingUnavailable: false,
      summary: baseSummary,
      t: t as unknown as Parameters<typeof buildUsageHeatmapSummaryCards>[0]['t'],
    });
    expect(subCent.find((c) => c.icon === 'cost')?.value).toBe('<$0.01');

    const zero = buildUsageHeatmapSummaryCards({
      locale: 'en-US',
      pricingUnavailable: false,
      summary: { ...baseSummary, estimatedCost: 0 },
      t: t as unknown as Parameters<typeof buildUsageHeatmapSummaryCards>[0]['t'],
    });
    expect(zero.find((c) => c.icon === 'cost')?.value).toBe('$0.00');

    const unavailable = buildUsageHeatmapSummaryCards({
      locale: 'en-US',
      pricingUnavailable: true,
      summary: baseSummary,
      t: t as unknown as Parameters<typeof buildUsageHeatmapSummaryCards>[0]['t'],
    });
    expect(unavailable.find((c) => c.icon === 'cost')?.value).toBe(UNAVAILABLE_COST_DISPLAY);
  });

  it('emits sampled in-range zero-traffic heatmap cells with beforeStorage/inRange/pricedCalls metadata while leaving out-of-range slots absent', () => {
    // 3-hour UTC window on Monday 2026-06-01 00:00..03:00 (weekday 1, hours 0, 1, 2).
    const rangeStart = Date.UTC(2026, 5, 1, 0, 0, 0);
    const rangeEnd = Date.UTC(2026, 5, 1, 3, 0, 0);
    const firstStoredMs = Date.UTC(2026, 5, 1, 1, 0, 0); // hour 0 is before storage; hour 1 & 2 are stored
    const rangeContext = buildUsageHeatmapRangeContext(
      { fromMs: rangeStart, toMs: rangeEnd },
      'en-US',
      'UTC'
    );

    const points = buildUsageHeatmap(
      [
        {
          weekday: 1,
          hour: 2,
          calls: 10,
          success: 10,
          failure: 0,
          tokens: 1000,
          cost: 0.5,
          failure_rate: 0,
          priced_calls: 10,
        },
      ],
      undefined,
      { rangeContext, firstStoredMs }
    );

    // Exactly the 3 in-range hours exist; out-of-range slots (e.g. weekday 1 hour 3, weekday 2) are absent.
    expect(points.map((p) => `${p.weekday}-${p.hour}`)).toEqual(['1-0', '1-1', '1-2']);
    expect(points[0]).toMatchObject({
      weekday: 1,
      hour: 0,
      requestCount: 0,
      inRange: true,
      beforeStorage: true,
      pricedCalls: 0,
    });
    expect(points[1]).toMatchObject({
      weekday: 1,
      hour: 1,
      requestCount: 0,
      inRange: true,
      beforeStorage: false,
      pricedCalls: 0,
    });
    expect(points[2]).toMatchObject({
      weekday: 1,
      hour: 2,
      requestCount: 10,
      inRange: true,
      beforeStorage: false,
      pricedCalls: 10,
    });

    const chartData = buildUsageHeatmapChartData(points, 'requestCount', 'absolute');
    expect(chartData).toHaveLength(3);

    // Selecting an empty in-range cell succeeds while highlights remain traffic-only.
    const emptyDetail = buildUsageHeatmapCellDetail(points, { weekday: 1, hour: 1 }, 'requestCount');
    expect(emptyDetail?.point).toMatchObject({
      weekday: 1,
      hour: 1,
      requestCount: 0,
      inRange: true,
      beforeStorage: false,
    });
    expect(emptyDetail?.totalCells).toBe(1);

    const highlights = buildUsageHeatmapHighlights(points);
    expect(highlights.requestPeaks).toHaveLength(1);
    expect(highlights.requestPeaks[0]).toMatchObject({
      id: 'requestCount-1-2',
      value: 10,
      point: { weekday: 1, hour: 2, requestCount: 10 },
    });
  });
});
