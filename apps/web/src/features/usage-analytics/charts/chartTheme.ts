import type { ECElementEvent } from 'echarts/core';
import { useThemeStore } from '@/stores';
import { getDataPalette, hexToRgba } from '@/utils/dataPalette';
import { USAGE_METRICS, formatMetricValue } from '../model/filters';
import { compactNumber } from '../model/displayHelpers';
import type { UsageHeatmapCellSelection, UsageMetricKey } from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

export const usageChartAxisKeys = {
  requests: 0,
  tokens: 1,
  cost: 2,
} as const;

export type UsageChartTheme = {
  axisColors: Record<'requests' | 'tokens' | 'cost', string>;
  categoryPalette: string[];
  heatmapColors: string[];
  healthColors: {
    failure: string;
    latency: string;
    success: string;
  };
  metricColors: Record<UsageMetricKey, string>;
  surface: {
    axisLabel: string;
    axisLine: string;
    axisPointer: string;
    barBackground: string;
    heatmapCellBorder: string;
    heatmapEmphasisBorder: string;
    pieBorder: string;
    pieShadow: string;
    selectedLine: string;
    splitLine: string;
    tooltipBackground: string;
    tooltipBorder: string;
    tooltipMuted: string;
    tooltipShadow: string;
    tooltipText: string;
  };
  tokenStructureColors: string[];
};

export const getUsageChartTheme = (resolvedTheme: 'light' | 'dark'): UsageChartTheme => {
  const palette = getDataPalette(resolvedTheme);
  const inputTokenColor = resolvedTheme === 'dark' ? palette.blue : palette.blueSoft;

  return {
    axisColors: {
      requests: palette.blue,
      tokens: palette.teal,
      cost: palette.amber,
    },
    categoryPalette: [
      palette.blue,
      palette.teal,
      palette.amber,
      palette.red,
      resolvedTheme === 'dark' ? palette.slate : palette.slateMuted,
    ],
    heatmapColors: [...palette.heatmap],
    healthColors: {
      failure: palette.red,
      latency: palette.cyan,
      success: palette.green,
    },
    metricColors: {
      cachedTokens: palette.cyan,
      estimatedCost: palette.amber,
      inputTokens: inputTokenColor,
      outputTokens: palette.green,
      requestCount: palette.blue,
      totalTokens: palette.teal,
    },
    surface: {
      axisLabel: palette.surface.axisLabel,
      axisLine: palette.surface.usageAxisLine,
      axisPointer: palette.surface.axisPointer,
      barBackground: palette.surface.barBackground,
      heatmapCellBorder: palette.surface.cellBorder,
      heatmapEmphasisBorder: palette.surface.emphasisBorder,
      pieBorder: palette.surface.cellBorder,
      pieShadow: palette.surface.pieShadow,
      selectedLine: palette.surface.axisPointer,
      splitLine: palette.surface.usageSplitLine,
      tooltipBackground: palette.surface.tooltipBackground,
      tooltipBorder: palette.surface.usageTooltipBorder,
      tooltipMuted: palette.surface.tooltipMuted,
      tooltipShadow: palette.surface.tooltipShadow,
      tooltipText: palette.surface.usageTooltipText,
    },
    tokenStructureColors: [inputTokenColor, palette.green, palette.cyan, palette.amber],
  };
};

export const useUsageChartTheme = () => {
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  return getUsageChartTheme(resolvedTheme);
};

export const appendHexAlpha = (color: string, alphaHex: string) =>
  hexToRgba(color, Number.parseInt(alphaHex, 16) / 255);

export const getThemedUsageMetrics = (chartTheme: UsageChartTheme): typeof USAGE_METRICS =>
  USAGE_METRICS.map((metric) => ({
    ...metric,
    color: chartTheme.metricColors[metric.key],
  })) as typeof USAGE_METRICS;

export const getMetricAxisIndex = (axis: (typeof USAGE_METRICS)[number]['axis']) =>
  usageChartAxisKeys[axis];

export const getAxisValueFormatter = (axis: (typeof USAGE_METRICS)[number]['axis']) => {
  if (axis === 'cost') return (value: number) => formatMetricValue('estimatedCost', value);
  return (value: number) => compactNumber(value);
};

export const escapeHtml = (value: string | number | null | undefined) =>
  String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');

export const tooltipTitleHtml = (chartTheme: UsageChartTheme, titleHtml: string) =>
  `<b style="color:${chartTheme.surface.tooltipText}">${titleHtml}</b>`;

export const tooltipRowHtml = (
  chartTheme: UsageChartTheme,
  labelHtml: string,
  valueHtml: string
) =>
  `<div class="${styles.echartsTooltipRow}" style="color:${chartTheme.surface.tooltipMuted}"><span>${labelHtml}</span><strong style="color:${chartTheme.surface.tooltipText}">${valueHtml}</strong></div>`;

export const tooltipHtml = (
  chartTheme: UsageChartTheme,
  rowsHtml: string,
  titleHtml?: string | null
) =>
  `<div class="${styles.echartsTooltip}" style="color:${chartTheme.surface.tooltipMuted}">${
    titleHtml ? tooltipTitleHtml(chartTheme, titleHtml) : ''
  }${rowsHtml}</div>`;

export const getTooltipOption = (chartTheme: UsageChartTheme) => ({
  backgroundColor: chartTheme.surface.tooltipBackground,
  borderColor: chartTheme.surface.tooltipBorder,
  extraCssText: chartTheme.surface.tooltipShadow,
  textStyle: {
    color: chartTheme.surface.tooltipMuted,
  },
});

export const getHeatmapEventSelection = (
  event: ECElementEvent
): UsageHeatmapCellSelection | null => {
  const value = event.value;
  if (!Array.isArray(value)) return null;
  const [hour, weekday] = value;
  if (typeof hour !== 'number' || typeof weekday !== 'number') return null;
  return { weekday, hour };
};
