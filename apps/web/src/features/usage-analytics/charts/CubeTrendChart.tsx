import { useMemo, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import type { ComposeOption } from 'echarts/core';
import type { LineSeriesOption } from 'echarts/charts';
import type {
  GridComponentOption,
  LegendComponentOption,
  TooltipComponentOption,
} from 'echarts/components';
import { EChartsView } from '@/components/charts/EChartsView';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { formatCompactNumber, formatUsd, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { formatUsageUsd, type CubeTrendResult } from '../model/cubePivot';
import type { UsageCubeGroupBy, UsageCubeMetricKey } from '../model/types';
import { CUBE_GROUP_BY_OPTIONS } from '../model/urlState';
import {
  appendHexAlpha,
  escapeHtml,
  getTooltipOption,
  tooltipHtml,
  tooltipRowHtml,
  useUsageChartTheme,
} from './chartTheme';
import styles from '../UsageAnalyticsPage.module.scss';

type CubeTrendOption = ComposeOption<
  LineSeriesOption | GridComponentOption | TooltipComponentOption | LegendComponentOption
>;

export interface CubeTrendChartProps {
  trend: CubeTrendResult;
  groupBy: UsageCubeGroupBy;
  onGroupByChange?: (groupBy: UsageCubeGroupBy) => void;
  showGroupBySelector?: boolean;
  compareEnabled: boolean;
  pricingUnavailable?: boolean;
  title?: string;
  subtitle?: string;
}

const formatSeriesMetricValue = (
  metric: UsageCubeMetricKey,
  value: number | null | undefined,
  pricingUnavailable: boolean
): string => {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return UNAVAILABLE_COST_DISPLAY;
  }
  if (metric === 'cost') {
    return pricingUnavailable ? UNAVAILABLE_COST_DISPLAY : formatUsageUsd(value);
  }
  if (metric === 'latency') {
    return `${Math.round(value)} ms`;
  }
  return formatCompactNumber(value);
};

export function CubeTrendChart({
  trend,
  groupBy,
  onGroupByChange,
  showGroupBySelector = true,
  compareEnabled,
  pricingUnavailable = false,
  title,
  subtitle,
}: CubeTrendChartProps) {
  const { t } = useTranslation();
  const chartTheme = useUsageChartTheme();
  const [showLegend, setShowLegend] = useState(true);

  const metricColor = useMemo(() => {
    if (trend.metric === 'cost') return chartTheme.metricColors.estimatedCost;
    if (trend.metric === 'tokens') return chartTheme.metricColors.totalTokens;
    if (trend.metric === 'latency') return chartTheme.healthColors.latency;
    return chartTheme.metricColors.requestCount;
  }, [chartTheme, trend.metric]);

  const seriesPalette = useMemo(
    () => [
      metricColor,
      chartTheme.metricColors.totalTokens,
      chartTheme.metricColors.requestCount,
      chartTheme.metricColors.estimatedCost,
      chartTheme.healthColors.success,
      chartTheme.metricColors.cachedTokens,
      chartTheme.categoryPalette[3],
    ],
    [chartTheme, metricColor]
  );

  const groupByItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageCubeGroupBy>>>(
    () =>
      CUBE_GROUP_BY_OPTIONS.map((option) => ({
        id: option,
        label: t(`usage_analytics.group_by_${option}`),
      })),
    [t]
  );

  const hasData =
    trend.buckets.length > 0 &&
    trend.series.some(
      (item) =>
        item.values.some((v) => typeof v === 'number' && Number.isFinite(v) && v > 0) ||
        (item.callsByBucket.some((c) => c > 0) &&
          item.values.some((v) => typeof v === 'number' && Number.isFinite(v)))
    );

  const hasComparisonOverlay =
    compareEnabled &&
    !(trend.metric === 'cost' && pricingUnavailable) &&
    Array.isArray(trend.comparisonValues) &&
    trend.comparisonValues.some((v) => v !== null);

  const option = useMemo<CubeTrendOption>(() => {
    const showArea = trend.series.length === 1 && !trend.series[0].isOther;
    const lineSeries: LineSeriesOption[] = trend.series.map((seriesItem, idx) => {
      const color = seriesItem.isOther
        ? chartTheme.surface.axisLabel
        : seriesPalette[idx % seriesPalette.length];
      return {
        name: seriesItem.label,
        type: 'line',
        smooth: 0.25,
        smoothMonotone: 'x',
        showSymbol: trend.buckets.length <= 2,
        symbolSize: 6,
        connectNulls: false,
        data: seriesItem.values,
        lineStyle: {
          width: seriesItem.isOther ? 1.5 : 2,
          type: seriesItem.isOther ? 'dotted' : 'solid',
          color,
        },
        itemStyle: { color },
        ...(showArea
          ? {
              areaStyle: {
                color: {
                  type: 'linear',
                  x: 0,
                  y: 0,
                  x2: 0,
                  y2: 1,
                  colorStops: [
                    { offset: 0, color: appendHexAlpha(color, '2E') },
                    { offset: 1, color: appendHexAlpha(color, '03') },
                  ],
                },
              },
            }
          : {}),
      };
    });

    if (hasComparisonOverlay && trend.comparisonValues) {
      lineSeries.push({
        name: t('usage_analytics.previous_window_baseline'),
        type: 'line',
        smooth: 0.25,
        smoothMonotone: 'x',
        showSymbol: false,
        connectNulls: false,
        data: trend.comparisonValues,
        lineStyle: {
          width: 2,
          type: 'dashed',
          color: chartTheme.surface.axisLabel,
        },
        itemStyle: { color: chartTheme.surface.axisLabel },
      });
    }

    return {
      animationDuration: 260,
      grid: {
        top: showLegend && lineSeries.length > 1 ? 40 : 18,
        right: 28,
        bottom: 24,
        left: 12,
        containLabel: true,
      },
      legend: {
        show: showLegend && lineSeries.length > 1,
        top: 0,
        type: 'scroll',
        textStyle: {
          color: chartTheme.surface.axisLabel,
          fontSize: 12,
        },
      },
      tooltip: {
        ...getTooltipOption(chartTheme),
        trigger: 'axis',
        axisPointer: {
          type: 'line',
          lineStyle: { color: chartTheme.surface.axisPointer },
        },
        formatter: (params: unknown) => {
          const list = Array.isArray(params) ? params : params ? [params] : [];
          if (list.length === 0) return '';
          const first = list[0] as { axisValueLabel?: string };
          const rows = list
            .map((raw) => {
              const item = raw as { seriesName?: string; value?: number | null };
              const val = typeof item.value === 'number' ? item.value : null;
              return tooltipRowHtml(
                chartTheme,
                escapeHtml(item.seriesName ?? ''),
                escapeHtml(formatSeriesMetricValue(trend.metric, val, pricingUnavailable))
              );
            })
            .join('');
          return tooltipHtml(chartTheme, rows, escapeHtml(first.axisValueLabel ?? ''));
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: trend.bucketLabels,
        axisLine: { lineStyle: { color: chartTheme.surface.axisLine } },
        axisLabel: { color: chartTheme.surface.axisLabel, fontSize: 11 },
      },
      yAxis: {
        type: 'value',
        splitLine: { lineStyle: { color: chartTheme.surface.splitLine } },
        axisLabel: {
          color: chartTheme.surface.axisLabel,
          fontSize: 11,
          formatter: (val: number) => {
            if (trend.metric === 'cost') {
              return pricingUnavailable ? UNAVAILABLE_COST_DISPLAY : formatUsd(val);
            }
            if (trend.metric === 'latency') return `${Math.round(val)}ms`;
            return formatCompactNumber(val);
          },
        },
      },
      series: lineSeries,
    };
  }, [chartTheme, hasComparisonOverlay, pricingUnavailable, seriesPalette, showLegend, t, trend]);

  const resolvedTitle =
    title ?? t(`usage_analytics.cube_trend_title_${trend.metric}`);
  const resolvedSubtitle =
    subtitle ??
    t('usage_analytics.cube_trend_granularity_hint', {
      granularity: t(`usage_analytics.granularity_${trend.granularity}`),
    });

  return (
    <section className={styles.panelCard} data-testid="cube-trend-card">
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h2 className={styles.panelTitle}>
            <span
              className={styles.metricDot}
              style={{ '--metric-color': metricColor } as CSSProperties}
              aria-hidden="true"
            />
            {resolvedTitle}
          </h2>
          <p className={styles.panelSubtitle}>{resolvedSubtitle}</p>
        </div>
        <div className={styles.panelActions}>
          {showGroupBySelector && onGroupByChange ? (
            <SegmentedTabs
              ariaLabel={t('usage_analytics.group_by_aria_label')}
              items={groupByItems}
              activeTab={groupBy}
              onChange={onGroupByChange}
              variant="joined"
              roleMode="group"
              size="sm"
              responsiveFullWidth={false}
            />
          ) : null}
          {trend.series.length > 1 || (compareEnabled && hasComparisonOverlay) ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              aria-pressed={showLegend}
              onClick={() => setShowLegend((prev) => !prev)}
            >
              {showLegend
                ? t('usage_analytics.hide_legend')
                : t('usage_analytics.show_legend')}
            </Button>
          ) : null}
        </div>
      </div>

      {hasData ? (
        <div className={styles.chartWrap}>
          <EChartsView
            option={option}
            ariaLabel={resolvedTitle}
            style={{ width: '100%', height: '320px' }}
          />
        </div>
      ) : (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.empty_title')}
          description={t('usage_analytics.empty_description')}
        />
      )}
    </section>
  );
}
