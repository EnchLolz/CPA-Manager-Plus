import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import {
  MetricSummaryCard,
  type MetricSummaryCardAccent,
  type MetricSummaryCardIcon,
  type MetricSummaryCardTone,
} from '@/components/common/MetricSummaryCard';
import { ModelPriceAttentionLink } from '@/features/model-price-attention';
import type {
  AnalyticsComparisonMetric,
  AnalyticsCubeCompareMode,
} from '@/services/api/usageService';
import {
  UNAVAILABLE_COST_DISPLAY,
  formatCompactNumber,
  formatDurationMs,
} from '@/utils/usage';
import {
  formatPartialPricingPercent,
  formatUsageUsd,
  type CubeHeadlineMetrics,
} from '../model/cubePivot';
import type { UsageCubeMetricKey } from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

export interface HeadlineMetricTilesProps {
  metrics: CubeHeadlineMetrics;
  activeMetric: UsageCubeMetricKey;
  onSelectMetric: (metric: UsageCubeMetricKey) => void;
  compareEnabled: boolean;
  compareMode?: AnalyticsCubeCompareMode;
  isFiltered: boolean;
}

const formatComparisonDelta = (
  metric: AnalyticsComparisonMetric,
  compareMode: AnalyticsCubeCompareMode | undefined,
  t: TFunction
): { text: string; tone?: MetricSummaryCardTone } => {
  if (metric.kind === 'new') {
    return { text: t('usage_analytics.comparison_new'), tone: 'good' };
  }
  if (metric.kind === 'noise') {
    return { text: t('usage_analytics.comparison_noise') };
  }
  if (metric.kind === 'normal' && metric.delta_pct !== null && Number.isFinite(metric.delta_pct)) {
    const sign = metric.delta_pct > 0 ? '+' : '';
    const refLabel =
      compareMode === 'same_time_previous_day'
        ? t('usage_analytics.vs_same_time_yesterday')
        : compareMode === 'same_time_previous_week'
          ? t('usage_analytics.vs_same_time_last_week')
          : t('usage_analytics.vs_previous_period');
    return { text: `${sign}${metric.delta_pct.toFixed(1)}% ${refLabel}` };
  }
  return { text: t('usage_analytics.current_window_only') };
};

export function HeadlineMetricTiles({
  metrics,
  activeMetric,
  onSelectMetric,
  compareEnabled,
  compareMode,
  isFiltered,
}: HeadlineMetricTilesProps) {
  const { t } = useTranslation();

  const costUnavailable = metrics.pricingUnavailable || metrics.pricedCalls === 0 || metrics.costUsd === null;
  const partialPct = formatPartialPricingPercent(metrics.pricedCalls, metrics.calls).replace(
    /%$/,
    ''
  );

  const costDelta = metrics.comparisonAvailable
    ? formatComparisonDelta(metrics.comparisons.costUsd, compareMode, t)
    : null;
  const tokensDelta = metrics.comparisonAvailable
    ? formatComparisonDelta(metrics.comparisons.totalTokens, compareMode, t)
    : null;
  const callsDelta = metrics.comparisonAvailable
    ? formatComparisonDelta(metrics.comparisons.calls, compareMode, t)
    : null;
  const latencyDelta = metrics.comparisonAvailable
    ? formatComparisonDelta(metrics.comparisons.avgLatencyMs, compareMode, t)
    : null;

  const tiles: Array<{
    key: UsageCubeMetricKey;
    label: string;
    value: string;
    valueTitle?: string;
    meta: string;
    tone?: MetricSummaryCardTone;
    icon: MetricSummaryCardIcon;
    accent: MetricSummaryCardAccent;
    disabled?: boolean;
    badge?: string;
    isCost?: boolean;
  }> = [
    {
      key: 'cost',
      label: t('usage_analytics.metric_estimated_cost'),
      value: costUnavailable ? UNAVAILABLE_COST_DISPLAY : formatUsageUsd(metrics.costUsd),
      valueTitle: costUnavailable ? t('usage_analytics.pricing_unavailable_short') : undefined,
      meta: costUnavailable
        ? t('usage_analytics.pricing_unavailable_short')
        : isFiltered
          ? t('usage_analytics.filtered_slice_note')
          : compareEnabled && costDelta
            ? costDelta.text
            : costDelta?.text ?? t('usage_analytics.current_window_only'),
      tone: costUnavailable ? 'warn' : costDelta?.tone,
      icon: 'cost',
      accent: 'amber',
      disabled: costUnavailable,
      badge: metrics.isPartialPricing
        ? t('usage_analytics.partial_pricing_badge', { percent: partialPct })
        : undefined,
      isCost: true,
    },
    {
      key: 'tokens',
      label: t('usage_analytics.metric_total_tokens'),
      value: formatCompactNumber(metrics.totalTokens),
      valueTitle: metrics.totalTokens.toLocaleString(),
      meta: isFiltered
        ? t('usage_analytics.filtered_slice_note')
        : tokensDelta?.text ?? t('usage_analytics.current_window_only'),
      tone: tokensDelta?.tone,
      icon: 'tokens',
      accent: 'teal',
    },
    {
      key: 'calls',
      label: t('usage_analytics.metric_request_count'),
      value: formatCompactNumber(metrics.calls),
      valueTitle: metrics.calls.toLocaleString(),
      meta: isFiltered
        ? `${(metrics.successRate * 100).toFixed(1)}% ${t('usage_analytics.success_short')} · ${t(
            'usage_analytics.filtered_slice_note'
          )}`
        : `${(metrics.successRate * 100).toFixed(1)}% ${t('usage_analytics.success_short')} · ${
            callsDelta?.text ?? t('usage_analytics.current_window_only')
          }`,
      tone: metrics.failedCalls > 0 && metrics.successRate < 0.95 ? 'warn' : callsDelta?.tone,
      icon: 'calls',
      accent: 'blue',
    },
    {
      key: 'latency',
      label: t('usage_analytics.metric_avg_latency'),
      value:
        metrics.avgLatencyMs === null
          ? UNAVAILABLE_COST_DISPLAY
          : formatDurationMs(metrics.avgLatencyMs),
      meta: `${t('usage_analytics.ttft_short')} ${
        metrics.avgTtftMs === null
          ? UNAVAILABLE_COST_DISPLAY
          : formatDurationMs(metrics.avgTtftMs)
      } · ${
        metrics.avgStreamTps === null
          ? UNAVAILABLE_COST_DISPLAY
          : `${metrics.avgStreamTps.toFixed(1)} tok/s`
      }${!isFiltered && latencyDelta ? ` · ${latencyDelta.text}` : ''}`,
      tone: latencyDelta?.tone,
      icon: 'latency',
      accent: 'indigo',
    },
  ];

  return (
    <div className={styles.headlineMetricGrid} data-testid="headline-metric-tiles">
      {tiles.map((tile) => {
        const isActive = activeMetric === tile.key && !tile.disabled;
        return (
          <div
            key={tile.key}
            className={[
              styles.metricTileWrap,
              isActive ? styles.metricTileActive : '',
              tile.disabled ? styles.metricTileDisabled : '',
            ]
              .filter(Boolean)
              .join(' ')}
          >
            <button
              type="button"
              className={styles.metricTileButton}
              disabled={tile.disabled}
              aria-pressed={isActive}
              data-testid={`headline-tile-${tile.key}`}
              onClick={() => onSelectMetric(tile.key)}
            >
              <MetricSummaryCard
                label={tile.label}
                value={tile.value}
                valueTitle={tile.valueTitle}
                meta={tile.meta}
                tone={tile.tone}
                icon={tile.icon}
                accent={tile.accent}
              />
            </button>
            {tile.badge || tile.isCost ? (
              <div className={styles.metricTileCornerAccessory}>
                {tile.badge ? (
                  <span
                    className={styles.partialPricingBadge}
                    data-testid="partial-pricing-badge"
                  >
                    {tile.badge}
                  </span>
                ) : null}
                {tile.isCost ? <ModelPriceAttentionLink variant="inline" /> : null}
              </div>
            ) : null}
          </div>
        );
      })}
    </div>
  );
}
