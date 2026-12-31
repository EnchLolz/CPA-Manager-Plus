import { useMemo, type ReactNode } from 'react';
import type { BarSeriesOption, LineSeriesOption } from 'echarts/charts';
import type { GridComponentOption, TooltipComponentOption } from 'echarts/components';
import type { ComposeOption } from 'echarts/core';
import { EChartsView } from '@/components/charts/EChartsView';
import { useThemeStore } from '@/stores';
import { CHART_CHROME, hexToRgba } from '@/utils/dataPalette';
import { HEALTH_COLORS } from '@/utils/dataPalette';
import { formatBucket, type UsageRange } from '../model/usageModel';
import { axisBucket, el } from './chartParts';
import styles from '../UsagePage.module.scss';

type ChartOption = ComposeOption<
  LineSeriesOption | BarSeriesOption | GridComponentOption | TooltipComponentOption
>;

interface HealthPanelProps {
  title: string;
  value: string;
  /** What the value covers, beside it. */
  note: string;
  /** One per bucket, null where nothing ran. */
  values: Array<number | null>;
  /** Extra line for the tooltip of a bucket. */
  detail?: (index: number) => string;
  format: (value: number) => string;
  formatAxis?: (value: number) => string;
  kind: 'line' | 'bar';
  tone?: 'accent' | 'bad';
  /** Rates close to 100% need the axis to start higher to show any change. */
  axis?: { min: number; max: number };
  buckets: number[];
  range: UsageRange;
  locale: string;
  children?: ReactNode;
}

export function HealthPanel({
  title,
  value,
  note,
  values,
  detail,
  format,
  formatAxis = format,
  kind,
  tone = 'accent',
  axis,
  buckets,
  range,
  locale,
  children,
}: HealthPanelProps) {
  const theme = useThemeStore((state) => state.resolvedTheme);

  const option = useMemo<ChartOption>(() => {
    const chrome = CHART_CHROME[theme];
    const color = HEALTH_COLORS[theme][tone];
    const step = range === '7d' ? 8 : Math.max(1, Math.ceil(buckets.length / 4));
    const series: LineSeriesOption | BarSeriesOption =
      kind === 'bar'
        ? {
            type: 'bar',
            data: values,
            barMaxWidth: 14,
            barCategoryGap: '25%',
            itemStyle: { color, borderRadius: [3, 3, 0, 0] },
          }
        : {
            type: 'line',
            // A value between two quiet buckets has no line to sit on, so it gets a dot.
            data: values.map((entry, i) => ({
              value: entry ?? '-',
              symbol:
                entry !== null &&
                (values[i - 1] ?? null) === null &&
                (values[i + 1] ?? null) === null
                  ? 'circle'
                  : 'none',
            })),
            symbolSize: 5,
            lineStyle: { color, width: 2, cap: 'round', join: 'round' },
            itemStyle: { color },
            areaStyle: { color: hexToRgba(color, 0.12), origin: 'start' },
            emphasis: { disabled: true },
          };
    return {
      animationDuration: 250,
      grid: { left: 0, right: 8, top: 10, bottom: 2, containLabel: true },
      tooltip: {
        trigger: 'axis',
        confine: true,
        className: styles.tooltip,
        backgroundColor: 'transparent',
        borderWidth: 0,
        padding: 0,
        extraCssText: 'box-shadow:none',
        axisPointer:
          kind === 'bar'
            ? { type: 'shadow', shadowStyle: { color: chrome.grid } }
            : { type: 'line', lineStyle: { color: chrome.line, width: 1, type: 'solid' } },
        formatter: (params) => {
          const index = (Array.isArray(params) ? params[0] : params)?.dataIndex ?? 0;
          const entry = values[index];
          const box = el(styles.tooltipBox);
          box.append(el(styles.tooltipTitle, formatBucket(buckets[index], range, locale)));
          const line = el(styles.tooltipRow);
          line.append(
            el(styles.tooltipName, entry === null ? 'No requests' : title),
            el(styles.tooltipValue, entry === null ? '' : format(entry))
          );
          box.append(line);
          if (entry !== null && detail) box.append(el(styles.tooltipDetail, detail(index)));
          return box;
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: kind === 'bar',
        data: buckets.map((bucket) => axisBucket(bucket, range, locale)),
        axisLine: { lineStyle: { color: chrome.grid } },
        axisTick: { show: false },
        axisLabel: {
          color: chrome.text,
          fontSize: 12,
          margin: 10,
          interval: (index: number) => index % step === 0,
          alignMinLabel: 'left',
        },
      },
      yAxis: {
        type: 'value',
        min: axis?.min ?? 0,
        max: axis?.max,
        splitNumber: 2,
        axisLabel: { color: chrome.text, fontSize: 12, margin: 10, formatter: formatAxis },
        splitLine: { lineStyle: { color: chrome.grid, width: 1 } },
      },
      series: [series],
    };
  }, [axis, buckets, detail, format, formatAxis, kind, locale, range, theme, title, tone, values]);

  return (
    <section className={styles.panel}>
      <header>
        <h2>{title}</h2>
        <p>
          <strong>{value}</strong>
          <span>{note}</span>
        </p>
      </header>
      <EChartsView
        option={option}
        ariaLabel={`${title} over time. ${value} ${note}.`}
        className={styles.panelChart}
      />
      {children}
    </section>
  );
}
