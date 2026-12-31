import { useMemo } from 'react';
import type { LineSeriesOption } from 'echarts/charts';
import type { GridComponentOption, TooltipComponentOption } from 'echarts/components';
import type { ComposeOption } from 'echarts/core';
import { EChartsView } from '@/components/charts/EChartsView';
import { providerColor } from '@/features/overview/providerColors';
import { useThemeStore } from '@/stores';
import type { ResolvedTheme } from '@/types';
import { hexToRgba } from '@/utils/dataPalette';
import {
  formatBucket,
  formatCount,
  formatMetric,
  type ProviderUsage,
  type UsageMetric,
  type UsageRange,
} from '../model/usageModel';
import styles from '../UsagePage.module.scss';

type ChartOption = ComposeOption<LineSeriesOption | GridComponentOption | TooltipComponentOption>;

// Canvas text cannot read CSS variables; these match personal.scss.
const CHROME: Record<ResolvedTheme, { text: string; grid: string; line: string; page: string }> = {
  dark: { text: '#858585', grid: 'rgba(255,255,255,0.09)', line: '#a8a8a8', page: '#000000' },
  light: { text: '#707070', grid: 'rgba(0,0,0,0.08)', line: '#525252', page: '#ffffff' },
};

/** Short, round labels: 0, $30, $1.5K, 6B. */
const axisValue = (value: number, metric: UsageMetric): string => {
  if (value === 0) return '0';
  const prefix = metric === 'cost' ? '$' : '';
  if (value < 1000) return `${prefix}${Number(value.toFixed(2))}`;
  const text = formatCount(value);
  return `${prefix}${Number(text.slice(0, -1))}${text.slice(-1)}`;
};

const axisBucket = (bucketMs: number, range: UsageRange, locale: string): string => {
  const date = new Date(bucketMs);
  return range === '24h'
    ? date.toLocaleTimeString(locale, { hour: 'numeric' })
    : date.toLocaleDateString(locale, { month: 'short', day: 'numeric' });
};

const el = (className: string, text = '') => {
  const node = document.createElement('div');
  node.className = className;
  node.textContent = text;
  return node;
};

interface UsageChartProps {
  providers: ProviderUsage[];
  buckets: number[];
  range: UsageRange;
  metric: UsageMetric;
  labelOf: (provider: string) => string;
  locale: string;
  ariaLabel: string;
}

export function UsageChart({
  providers,
  buckets,
  range,
  metric,
  labelOf,
  locale,
  ariaLabel,
}: UsageChartProps) {
  const theme = useThemeStore((state) => state.resolvedTheme);

  const option = useMemo<ChartOption>(() => {
    const chrome = CHROME[theme];
    // Six evenly spaced labels at most; the rest is in the tooltip.
    const step = range === '7d' ? 4 : Math.max(1, Math.ceil(buckets.length / 6));
    return {
      animationDuration: 250,
      grid: { left: 0, right: 12, top: 12, bottom: 4, containLabel: true },
      tooltip: {
        trigger: 'axis',
        confine: true,
        className: styles.tooltip,
        backgroundColor: 'transparent',
        borderWidth: 0,
        padding: 0,
        extraCssText: 'box-shadow:none',
        axisPointer: { type: 'line', lineStyle: { color: chrome.line, width: 1, type: 'solid' } },
        formatter: (params) => {
          const index = (Array.isArray(params) ? params[0] : params)?.dataIndex ?? 0;
          const box = el(styles.tooltipBox);
          box.append(el(styles.tooltipTitle, formatBucket(buckets[index], range, locale)));
          for (const { provider, series } of providers) {
            const line = el(styles.tooltipRow);
            const key = el(styles.tooltipKey);
            key.style.background = providerColor(provider, theme);
            line.append(
              key,
              el(styles.tooltipName, labelOf(provider)),
              el(styles.tooltipValue, formatMetric(series[metric][index], metric))
            );
            box.append(line);
          }
          return box;
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: buckets.map((bucket) => axisBucket(bucket, range, locale)),
        axisLine: { lineStyle: { color: chrome.grid } },
        axisTick: { show: false },
        axisLabel: {
          color: chrome.text,
          fontSize: 12,
          margin: 12,
          interval: (index: number) => index % step === 0,
          alignMinLabel: 'left',
        },
      },
      yAxis: {
        type: 'value',
        splitNumber: 3,
        minInterval: metric === 'cost' ? undefined : 1,
        axisLabel: {
          color: chrome.text,
          fontSize: 12,
          margin: 12,
          formatter: (value: number) => axisValue(value, metric),
        },
        splitLine: { lineStyle: { color: chrome.grid, width: 1 } },
      },
      series: providers.map(({ provider, series }) => {
        const color = providerColor(provider, theme);
        return {
          type: 'line',
          name: labelOf(provider),
          data: series[metric],
          smooth: 0.35,
          // Keeps the curve from dipping below zero or past a peak.
          smoothMonotone: 'x',
          symbol: 'circle',
          symbolSize: 9,
          showSymbol: false,
          lineStyle: { color, width: 2, cap: 'round', join: 'round' },
          itemStyle: { color, borderColor: chrome.page, borderWidth: 2 },
          areaStyle: { color: hexToRgba(color, 0.12) },
          emphasis: { disabled: false, lineStyle: { width: 2 } },
        };
      }),
    };
  }, [buckets, labelOf, locale, metric, providers, range, theme]);

  return <EChartsView option={option} ariaLabel={ariaLabel} className={styles.chart} />;
}
