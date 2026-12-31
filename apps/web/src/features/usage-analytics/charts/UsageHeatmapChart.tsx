import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import type {
  GridComponentOption,
  TooltipComponentOption,
  VisualMapComponentOption,
} from 'echarts/components';
import type { HeatmapSeriesOption } from 'echarts/charts';
import type { ComposeOption } from 'echarts/core';
import { EChartsView } from '@/components/charts/EChartsView';
import { Button } from '@/components/ui/Button';
import { Select, type SelectOption } from '@/components/ui/Select';
import { IconInbox, IconRefreshCw } from '@/components/ui/icons';
import { UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { resolveHeatmapCellStorageAndBounds } from '../model/adapters';
import { formatUsageUsd } from '../model/cubePivot';
import {
  PricingUnavailableContext,
  compactNumber,
  formatHeatmapMetricDisplay,
  formatHeatmapVisualValue,
  formatPercent,
  heatmapMetricValueFromDatum,
  weekdayLabelKeys,
} from '../model/displayHelpers';
import type {
  UsageHeatmapCellSelection,
  UsageHeatmapChartDatum,
  UsageHeatmapMetricKey,
  UsageHeatmapPoint,
  UsageHeatmapRangeContext,
  UsageHeatmapScaleMode,
} from '../model/types';
import {
  appendHexAlpha,
  escapeHtml,
  getHeatmapEventSelection,
  getTooltipOption,
  tooltipHtml,
  tooltipRowHtml,
  useUsageChartTheme,
} from './chartTheme';
import styles from '../UsageAnalyticsPage.module.scss';

type HeatmapChartOption = ComposeOption<
  GridComponentOption | HeatmapSeriesOption | TooltipComponentOption | VisualMapComponentOption
>;

type HeatmapPointWithMeta = UsageHeatmapPoint & {
  beforeStorage?: boolean;
  pricedCalls?: number;
};

interface HeatmapCellRow {
  hour: number;
  weekday: number;
  visualValue: number;
  calls: number;
  success: number;
  failure: number;
  tokens: number;
  cost: number;
  failureRate: number;
  beforeFirstStored: boolean;
  cellPricingUnavailable: boolean;
  value: UsageHeatmapChartDatum;
}

const getPointMetricValue = (point: UsageHeatmapPoint, metric: UsageHeatmapMetricKey): number => {
  if (metric === 'estimatedCost') return point.estimatedCost;
  if (metric === 'totalTokens') return point.totalTokens;
  if (metric === 'failureRate') return point.failureRate;
  return point.requestCount;
};
export function UsageHeatmapChart({
  firstStoredMs = null,
  loading = false,
  metric,
  onSelect,
  points,
  rangeContext,
  scaleMode,
  selectedCell,
}: {
  firstStoredMs?: number | null;
  loading?: boolean;
  metric: UsageHeatmapMetricKey;
  onSelect: (cell: UsageHeatmapCellSelection | null) => void;
  points: UsageHeatmapPoint[];
  rangeContext?: UsageHeatmapRangeContext;
  scaleMode: UsageHeatmapScaleMode;
  selectedCell: UsageHeatmapCellSelection | null;
}) {
  const { t } = useTranslation();
  const chartTheme = useUsageChartTheme();
  const pricingUnavailable = useContext(PricingUnavailableContext);
  const hours = Array.from({ length: 24 }, (_, hour) => `${String(hour).padStart(2, '0')}:00`);
  const weekdays = weekdayLabelKeys.map((key) => t(key));
  const pointsByCell = new Map<string, HeatmapPointWithMeta>();
  for (const rawPoint of points as HeatmapPointWithMeta[]) {
    if (
      !Number.isInteger(rawPoint.weekday) ||
      rawPoint.weekday < 0 ||
      rawPoint.weekday >= 7 ||
      !Number.isInteger(rawPoint.hour) ||
      rawPoint.hour < 0 ||
      rawPoint.hour >= 24 ||
      !Number.isFinite(rawPoint.requestCount) ||
      rawPoint.requestCount < 0
    ) {
      continue;
    }
    pointsByCell.set(`${rawPoint.weekday}-${rawPoint.hour}`, rawPoint);
  }
  if (rangeContext?.cellSamples) {
    for (const [cellKey, sample] of Object.entries(rangeContext.cellSamples)) {
      if (sample.sampleCount <= 0 || pointsByCell.has(cellKey)) continue;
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
      pointsByCell.set(cellKey, {
        weekday,
        hour,
        requestCount: 0,
        successCount: 0,
        failureCount: 0,
        totalTokens: 0,
        estimatedCost: 0,
        failureRate: 0,
      });
    }
  }

  const effectivePoints = Array.from(pointsByCell.values()).sort(
    (left, right) => left.weekday - right.weekday || left.hour - right.hour
  );
  const groupedMax = new Map<string, number>();
  if (scaleMode !== 'absolute') {
    for (const point of effectivePoints) {
      const groupKey =
        scaleMode === 'byWeekday' ? `weekday-${point.weekday}` : `hour-${point.hour}`;
      groupedMax.set(
        groupKey,
        Math.max(groupedMax.get(groupKey) ?? 0, getPointMetricValue(point, metric))
      );
    }
  }

  const cellRows: HeatmapCellRow[] = effectivePoints.map((point) => {
    const rawValue = getPointMetricValue(point, metric);
    const groupKey = scaleMode === 'byWeekday' ? `weekday-${point.weekday}` : `hour-${point.hour}`;
    const groupMax = groupedMax.get(groupKey) ?? 0;
    const visualValue = scaleMode === 'absolute' ? rawValue : groupMax > 0 ? rawValue / groupMax : 0;
    const calls = point.requestCount;
    const beforeFirstStored =
      Boolean(point.beforeStorage) ||
      (calls === 0 && rangeContext
        ? resolveHeatmapCellStorageAndBounds(
            rangeContext,
            { weekday: point.weekday, hour: point.hour },
            firstStoredMs
          ).isBeforeFirstStored
        : false);
    const cellPricingUnavailable =
      pricingUnavailable ||
      (calls > 0 && typeof point.pricedCalls === 'number' && point.pricedCalls === 0);
    const value: UsageHeatmapChartDatum = [
      point.hour,
      point.weekday,
      visualValue,
      calls,
      point.successCount,
      point.failureCount,
      point.totalTokens,
      point.estimatedCost,
      point.failureRate,
    ];
    return {
      hour: point.hour,
      weekday: point.weekday,
      visualValue,
      calls,
      success: point.successCount,
      failure: point.failureCount,
      tokens: point.totalTokens,
      cost: point.estimatedCost,
      failureRate: point.failureRate,
      beforeFirstStored,
      cellPricingUnavailable,
      value,
    };
  });
  const cellMetaMap = new Map<string, HeatmapCellRow>(
    cellRows.map((row) => [`${row.weekday}-${row.hour}`, row])
  );
  const maxVisualValue = Math.max(0, ...cellRows.map((row) => row.visualValue));
  const maxValue = maxVisualValue > 0 ? maxVisualValue : 1;
  const minLegendLabel =
    metric === 'estimatedCost' && scaleMode === 'absolute' && !pricingUnavailable
      ? formatUsageUsd(0)
      : formatHeatmapVisualValue(metric, scaleMode, 0, pricingUnavailable);
  const maxLegendLabel =
    metric === 'estimatedCost' && scaleMode === 'absolute' && !pricingUnavailable
      ? formatUsageUsd(maxValue)
      : formatHeatmapVisualValue(metric, scaleMode, maxValue, pricingUnavailable);
  const chartData = cellRows.map((row) => {
    const selected = selectedCell?.hour === row.hour && selectedCell.weekday === row.weekday;
    if (selected) {
      return {
        value: row.value,
        itemStyle: {
          ...(row.calls === 0 ? { color: chartTheme.surface.barBackground } : {}),
          borderColor: chartTheme.axisColors.requests,
          borderWidth: 1,
          ...(row.beforeFirstStored ? { borderType: 'dashed' as const } : {}),
          shadowBlur: 8,
          shadowColor: appendHexAlpha(chartTheme.axisColors.requests, '66'),
        },
      };
    }
    if (row.beforeFirstStored) {
      return {
        value: row.value,
        itemStyle: {
          color: chartTheme.surface.barBackground,
          borderColor: chartTheme.surface.heatmapCellBorder,
          borderType: 'dashed' as const,
          opacity: 0.55,
        },
      };
    }
    if (row.calls === 0 || (metric === 'estimatedCost' && row.cellPricingUnavailable)) {
      return {
        value: row.value,
        itemStyle: {
          color: chartTheme.surface.barBackground,
          borderColor: chartTheme.surface.heatmapCellBorder,
          opacity: row.calls === 0 ? 0.8 : 0.65,
        },
      };
    }
    return row.value;
  });
  const slotOptions: SelectOption[] = [
    { value: '', label: t('usage_analytics.heatmap_select_slot_placeholder') },
    ...cellRows.map((row) => {
      const slotLabel = `${weekdays[row.weekday] ?? ''} ${hours[row.hour] ?? ''}`;
      const summaryText =
        row.calls > 0
          ? compactNumber(row.calls)
          : row.beforeFirstStored
            ? t('usage_analytics.heatmap_before_first_stored')
            : t('usage_analytics.heatmap_zero_traffic');
      return {
        value: `${row.weekday}-${row.hour}`,
        label: `${slotLabel} · ${summaryText}`,
      };
    }),
  ];
  const selectedSlotValue = selectedCell ? `${selectedCell.weekday}-${selectedCell.hour}` : '';
  const handleSlotSelect = (value: string) => {
    if (!value) {
      onSelect(null);
      return;
    }
    const [weekdayRaw, hourRaw] = value.split('-');
    const weekday = Number(weekdayRaw);
    const hour = Number(hourRaw);
    if (Number.isInteger(weekday) && Number.isInteger(hour)) {
      onSelect({ weekday, hour });
    }
  };
  const option: HeatmapChartOption = {
    animationDuration: 260,
    backgroundColor: 'transparent',
    grid: { bottom: 78, containLabel: true, left: 8, right: 14, top: 10 },
    tooltip: {
      appendToBody: true,
      ...getTooltipOption(chartTheme),
      borderRadius: 10,
      borderWidth: 1,
      confine: true,
      formatter: (params: unknown) => {
        const item = params as { value?: number[] };
        const [hour, weekday, visualValue, calls, success, failure, tokens, cost, failureRate] =
          item.value ?? [];
        const cellMeta =
          typeof weekday === 'number' && typeof hour === 'number'
            ? cellMetaMap.get(`${weekday}-${hour}`)
            : undefined;
        const metricValue = heatmapMetricValueFromDatum(metric, calls, tokens, cost, failureRate);
        const beforeFirstStored =
          cellMeta?.beforeFirstStored ??
          ((calls ?? 0) === 0 && rangeContext && typeof hour === 'number' && typeof weekday === 'number'
            ? resolveHeatmapCellStorageAndBounds(
                rangeContext,
                { weekday, hour },
                firstStoredMs
              ).isBeforeFirstStored
            : false);
        const cellPricingUnavailable = cellMeta?.cellPricingUnavailable ?? pricingUnavailable;
        const statusNoticeRow =
          (calls ?? 0) === 0
            ? tooltipRowHtml(
                chartTheme,
                escapeHtml(t('usage_analytics.heatmap_cell_status_label')),
                escapeHtml(
                  beforeFirstStored
                    ? t('usage_analytics.heatmap_before_first_stored')
                    : t('usage_analytics.heatmap_zero_traffic')
                )
              )
            : '';
        const metricDisplay =
          metric === 'estimatedCost'
            ? cellPricingUnavailable
              ? UNAVAILABLE_COST_DISPLAY
              : formatUsageUsd(metricValue)
            : formatHeatmapMetricDisplay(metric, metricValue, pricingUnavailable);
        const visualDisplay =
          metric === 'estimatedCost' && scaleMode === 'absolute'
            ? cellPricingUnavailable
              ? UNAVAILABLE_COST_DISPLAY
              : formatUsageUsd(visualValue ?? 0)
            : formatHeatmapVisualValue(metric, scaleMode, visualValue ?? 0, pricingUnavailable);
        const costDisplay = cellPricingUnavailable
          ? UNAVAILABLE_COST_DISPLAY
          : formatUsageUsd(cost ?? 0);
        return tooltipHtml(
          chartTheme,
          `${statusNoticeRow}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t(`usage_analytics.heatmap_metric_${metric}`)),
            escapeHtml(metricDisplay)
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.heatmap_color_value')),
            escapeHtml(visualDisplay)
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.metric_request_count')),
            escapeHtml(compactNumber(calls ?? 0))
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.metric_total_tokens')),
            escapeHtml(compactNumber(tokens ?? 0))
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.metric_estimated_cost')),
            escapeHtml(costDisplay)
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.metric_failure_count')),
            escapeHtml(compactNumber(failure ?? 0))
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.failure_rate')),
            escapeHtml(formatPercent(failureRate ?? 0))
          )}${tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.status_success')),
            escapeHtml(compactNumber(success ?? 0))
          )}`,
          escapeHtml(`${weekdays[weekday] ?? ''} ${hours[hour] ?? ''}`)
        );
      },
      padding: 0,
    },
    visualMap: {
      bottom: 28,
      calculable: true,
      dimension: 2,
      formatter: () => '',
      inRange: { color: chartTheme.heatmapColors },
      itemHeight: 148,
      itemWidth: 16,
      left: 'center',
      max: maxValue,
      min: 0,
      orient: 'horizontal',
      textStyle: { color: chartTheme.surface.axisLabel, fontSize: 11 },
    },
    xAxis: {
      axisLabel: { color: chartTheme.surface.axisLabel, fontSize: 10 },
      axisTick: { show: false },
      data: hours,
      splitArea: { show: true },
      type: 'category',
    },
    yAxis: {
      axisLabel: { color: chartTheme.surface.axisLabel, fontSize: 11, fontWeight: 700 },
      axisTick: { show: false },
      data: weekdays,
      splitArea: { show: true },
      type: 'category',
    },
    series: [
      {
        data: chartData,
        encode: { x: 0, y: 1, value: 2, tooltip: [2, 3, 4] },
        emphasis: {
          itemStyle: {
            borderColor: chartTheme.axisColors.requests,
            borderWidth: 1,
            shadowBlur: 6,
            shadowColor: appendHexAlpha(chartTheme.axisColors.requests, '4D'),
          },
        },
        itemStyle: { borderColor: chartTheme.surface.heatmapCellBorder, borderWidth: 1 },
        label: { show: false },
        name: t('usage_analytics.heatmap_title'),
        type: 'heatmap',
      },
    ],
  };

  if (loading) {
    return (
      <div className={styles.chartEmptyInline}>
        <IconRefreshCw size={24} />
        <span>{t('common.loading')}</span>
      </div>
    );
  }

  if (metric === 'estimatedCost' && pricingUnavailable) {
    return (
      <div className={styles.chartEmptyInline}>
        <IconInbox size={24} />
        <span>{t('usage_analytics.pricing_unavailable_short')}</span>
      </div>
    );
  }

  if (cellRows.length === 0) {
    return (
      <div className={styles.chartEmptyInline}>
        <IconInbox size={24} />
        <span>{t('usage_analytics.empty_title')}</span>
      </div>
    );
  }

  return (
    <div className={styles.heatmapChartFrame}>
      <EChartsView
        option={option}
        className={styles.echartsCanvas}
        style={{ height: 380 }}
        ariaLabel={t('usage_analytics.heatmap_title')}
        onClick={(event) => onSelect(getHeatmapEventSelection(event))}
      />
      <div className={styles.heatmapLegendLabels} aria-hidden="true">
        <span>{minLegendLabel}</span>
        <span>{maxLegendLabel}</span>
      </div>
      <div className={styles.heatmapKeyboardBar} data-testid="heatmap-keyboard-controls">
        <Select
          size="sm"
          value={selectedSlotValue}
          options={slotOptions}
          onChange={handleSlotSelect}
          ariaLabel={t('usage_analytics.heatmap_select_slot_label')}
        />
        {selectedCell ? (
          <Button type="button" variant="ghost" size="xs" onClick={() => onSelect(null)}>
            {t('usage_analytics.heatmap_clear_selection')}
          </Button>
        ) : null}
      </div>
    </div>
  );
}
