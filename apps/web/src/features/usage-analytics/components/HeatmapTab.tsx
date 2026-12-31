import { useCallback, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { IconInfo, IconX } from '@/components/ui/icons';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { ChartCardSkeleton, MetricSummaryGridSkeleton } from '@/components/ui/Skeleton';
import { UsageHeatmapChart } from '../charts/UsageHeatmapChart';
import { heatmapMetricOptions, heatmapScaleOptions } from '../model/displayHelpers';
import { buildUsageHeatmapSummaryCards } from '../model/presentation';
import type { UsageHeatmapMetricKey, UsageHeatmapScaleMode } from '../model/types';
import type { UseUsageAnalyticsReturn } from '../hooks/useUsageAnalytics';
import { HeatmapDetailPanel } from './HeatmapDetailPanel';
import { HeatmapHighlightsPanel } from './HeatmapHighlightsPanel';
import { UsageSummarySection } from './UsageSummaryCards';
import styles from '../UsageAnalyticsPage.module.scss';

export function HeatmapTab({
  usage,
  pricingUnavailable,
}: {
  usage: UseUsageAnalyticsReturn;
  pricingUnavailable: boolean;
}) {
  const { t, i18n } = useTranslation();
  const [dismissedSparseKey, setDismissedSparseKey] = useState<string | null>(null);
  const sparseSpanMs = usage.bounds ? usage.bounds.toMs - usage.bounds.fromMs : null;
  const sparseNoticeKey = usage.bounds
    ? `${usage.filters.timeRange}:${usage.bounds.fromMs}:${usage.bounds.toMs}`
    : null;
  const showSparseRangeHint =
    sparseSpanMs !== null &&
    sparseSpanMs < 6.5 * 24 * 60 * 60 * 1000 &&
    dismissedSparseKey !== sparseNoticeKey;

  const heatmapSummaryCards = useMemo(
    () =>
      buildUsageHeatmapSummaryCards({
        locale: i18n.language,
        pricingUnavailable,
        summary: usage.summary,
        t,
      }),
    [i18n.language, pricingUnavailable, t, usage.summary]
  );

  const heatmapMetricItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageHeatmapMetricKey>>>(
    () =>
      heatmapMetricOptions.map((option) => {
        const isPricingDisabled = pricingUnavailable && option.value === 'estimatedCost';
        return {
          id: option.value,
          label: t(option.labelKey),
          disabled: isPricingDisabled,
          title: isPricingDisabled ? t('usage_analytics.pricing_unavailable_short') : undefined,
        };
      }),
    [pricingUnavailable, t]
  );

  const effectiveHeatmapMetric =
    pricingUnavailable && usage.heatmapMetric === 'estimatedCost'
      ? ('' as UsageHeatmapMetricKey)
      : usage.heatmapMetric;

  const handleHeatmapMetricChange = useCallback(
    (metric: UsageHeatmapMetricKey) => {
      if (pricingUnavailable && metric === 'estimatedCost') return;
      usage.setHeatmapMetric(metric);
    },
    [pricingUnavailable, usage]
  );

  const heatmapScaleItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageHeatmapScaleMode>>>(
    () =>
      heatmapScaleOptions.map((option) => ({
        id: option.value,
        label: t(option.labelKey),
      })),
    [t]
  );

  const isInitialLoading = Boolean(
    usage.loading && !usage.heatmapLoaded && !usage.error && !usage.isTransitioning
  );

  if (isInitialLoading) {
    const loadingLabel = t('common.loading');
    return (
      <div className={styles.tabContent}>
        <MetricSummaryGridSkeleton
          count={4}
          columns={4}
          label={loadingLabel}
          testId="heatmap-kpi-skeleton"
        />
        <ChartCardSkeleton
          variant="matrix"
          height={380}
          label={loadingLabel}
          testId="heatmap-chart-skeleton"
        />
      </div>
    );
  }

  return (
    <>
      <UsageSummarySection cards={heatmapSummaryCards} />
      <section className={styles.chartPanel}>
        <div className={`${styles.panelHeader} ${styles.heatmapPanelHeader}`}>
          <div>
            <h2>{t('usage_analytics.heatmap_title')}</h2>
            <p>
              {t('usage_analytics.heatmap_hint')}{' '}
              {t('usage_analytics.heatmap_timezone_hint', {
                timeZone: usage.browserTimeZone,
              })}
            </p>
          </div>
          <div className={styles.heatmapToolbar}>
            <SegmentedTabs<UsageHeatmapMetricKey>
              variant="joined"
              roleMode="group"
              responsiveFullWidth={false}
              ariaLabel={t('usage_analytics.filter_metric')}
              activeTab={effectiveHeatmapMetric}
              onChange={handleHeatmapMetricChange}
              className={styles.heatmapSegmented}
              items={heatmapMetricItems}
            />
            <SegmentedTabs<UsageHeatmapScaleMode>
              variant="joined"
              roleMode="group"
              responsiveFullWidth={false}
              ariaLabel={t('usage_analytics.heatmap_scale_label')}
              activeTab={usage.heatmapScaleMode}
              onChange={usage.setHeatmapScaleMode}
              className={styles.heatmapSegmented}
              items={heatmapScaleItems}
            />
          </div>
        </div>
        {showSparseRangeHint ? (
          <div className={styles.heatmapSparseNotice} data-testid="heatmap-sparse-range-notice">
            <div className={styles.heatmapSparseNoticeLead}>
              <IconInfo size={14} aria-hidden="true" />
              <span>{t('usage_analytics.heatmap_sparse_range_hint')}</span>
            </div>
            <div className={styles.heatmapSparseNoticeActions}>
              <Button
                type="button"
                variant="secondary"
                size="xs"
                data-testid="heatmap-switch-month-btn"
                onClick={() => usage.setFilters({ timeRange: 'this_month' })}
              >
                {t('usage_analytics.heatmap_switch_to_month')}
              </Button>
              <button
                type="button"
                className={styles.inlineIconButton}
                aria-label={t('common.close')}
                onClick={() => setDismissedSparseKey(sparseNoticeKey)}
              >
                <IconX size={14} />
              </button>
            </div>
          </div>
        ) : null}
        {usage.heatmapFirstStoredMs &&
        usage.bounds &&
        usage.heatmapFirstStoredMs > usage.bounds.fromMs ? (
          <p className={styles.heatmapStorageNotice} data-testid="heatmap-first-stored-notice">
            {t('usage_analytics.heatmap_first_stored_notice', {
              time: new Intl.DateTimeFormat(i18n.language || 'en-US', {
                year: 'numeric',
                month: '2-digit',
                day: '2-digit',
                hour: '2-digit',
                minute: '2-digit',
                hour12: false,
              }).format(new Date(usage.heatmapFirstStoredMs)),
            })}
          </p>
        ) : null}
        <UsageHeatmapChart
          firstStoredMs={usage.heatmapFirstStoredMs}
          metric={usage.heatmapMetric}
          points={usage.heatmap}
          rangeContext={usage.heatmapRangeContext}
          scaleMode={usage.heatmapScaleMode}
          selectedCell={usage.selectedHeatmapCell}
          onSelect={usage.selectHeatmapCell}
        />
      </section>
      <section className={styles.heatmapWorkspace}>
        {usage.selectedHeatmapCell ? (
          <HeatmapDetailPanel
            activeFilters={usage.filters}
            bounds={usage.bounds}
            credentialDisplayContext={usage.credentialDisplayContext}
            dateCoverage={usage.heatmapDateCoverage}
            dateError={usage.heatmapDateError}
            dateLoading={usage.heatmapDateLoading}
            dateLoaded={usage.heatmapDateLoaded}
            dateOptions={usage.heatmapDateOptions}
            detail={usage.heatmapDetail}
            detailPricingUnavailable={usage.heatmapDetailPricingUnavailable}
            firstStoredMs={usage.heatmapFirstStoredMs}
            metric={usage.heatmapMetric}
            rangeContext={usage.heatmapRangeContext}
            selectedCell={usage.selectedHeatmapCell}
            selectedDateKey={usage.selectedHeatmapDateKey}
            timeZone={usage.browserTimeZone}
            onClear={() => usage.selectHeatmapCell(null)}
            onSelectDate={usage.selectHeatmapDate}
          />
        ) : (
          <HeatmapHighlightsPanel
            highlights={usage.heatmapHighlights}
            selectedCell={usage.selectedHeatmapCell}
            timeZone={usage.browserTimeZone}
            onSelect={usage.selectHeatmapCell}
          />
        )}
      </section>
    </>
  );
}
