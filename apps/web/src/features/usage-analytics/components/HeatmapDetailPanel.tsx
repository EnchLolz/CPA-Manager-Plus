import { useContext, useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { Button } from '@/components/ui/Button';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { IconBinary, IconDollarSign, IconInbox, IconRefreshCw, IconShield, IconX } from '@/components/ui/icons';
import { UsageCoverageWarning } from '@/components/usage/UsageCoverageWarning';
import type { MonitoringAnalyticsCoverage } from '@/services/api/usageService';
import { resolveHeatmapCellStorageAndBounds } from '../model/adapters';
import {
  applyCredentialDrillFilters,
  buildMonitoringDetailUrl,
  canDrillToMonitoring,
  type MonitoringDetailUrlFilters,
} from '../model/drilldown';
import { formatUsageUsd } from '../model/cubePivot';
import { UNAVAILABLE_COST_DISPLAY } from '../model/filters';
import {
  PricingUnavailableContext,
  compactNumber,
  formatDelta,
  formatHeatmapMetricDifference,
  formatHeatmapMetricDisplay,
  formatHeatmapWindowLabel,
  formatPercent,
  getApiKeyContributorDisplayLabel,
  weekdayLabelKeys,
} from '../model/displayHelpers';
import type {
  UsageAnalyticsFiltersState,
  UsageAnalyticsRangeBounds,
  UsageCredentialDisplayContext,
  UsageHeatmapCellDetail,
  UsageHeatmapCellSelection,
  UsageHeatmapContributor,
  UsageHeatmapDateOption,
  UsageHeatmapMetricKey,
  UsageHeatmapRangeContext,
} from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

function HeatmapDateTabs({
  dateOptions,
  onSelect,
  selectedKey,
}: {
  dateOptions: UsageHeatmapDateOption[];
  onSelect: (key: string) => void;
  selectedKey: string;
}) {
  const { t } = useTranslation();
  return (
    <div className={styles.heatmapDateTabsRow}>
      <SegmentedTabs<string>
        variant="joined"
        roleMode="group"
        responsiveFullWidth={false}
        ariaLabel={t('usage_analytics.heatmap_date_tabs_label')}
        activeTab={selectedKey}
        onChange={onSelect}
        className={styles.heatmapDateTabs}
        items={[
          { id: 'all', label: t('usage_analytics.heatmap_date_all') },
          ...dateOptions.map((option) => ({ id: option.key, label: option.label })),
        ]}
      />
    </div>
  );
}

function HeatmapContributorGroup({
  emptyLabel,
  kind,
  rows,
  title,
}: {
  emptyLabel: string;
  kind: 'model' | 'apiKey' | 'provider';
  rows: UsageHeatmapContributor[];
  title: string;
}) {
  const { t } = useTranslation();
  const pricingUnavailable = useContext(PricingUnavailableContext);
  return (
    <div className={styles.heatmapContributorGroup}>
      <h3>{title}</h3>
      {rows.length === 0 ? (
        <span className={styles.shortcutEmpty}>{emptyLabel}</span>
      ) : (
        rows.map((row) => {
          const label =
            kind === 'apiKey' ? getApiKeyContributorDisplayLabel(row) : row.label || row.key;
          return (
            <div key={`${kind}-${row.key}`} className={styles.heatmapContributorRow}>
              <div className={styles.heatmapContributorMain}>
                <span>
                  <strong>{label}</strong>
                  <b>{compactNumber(row.requestCount)}</b>
                </span>
                <em>
                  {t('usage_analytics.heatmap_contributor_meta', {
                    cost:
                      pricingUnavailable || (row.totalTokens === 0 && row.estimatedCost === 0)
                        ? UNAVAILABLE_COST_DISPLAY
                        : formatUsageUsd(row.estimatedCost),
                    share: formatPercent(row.share),
                    tokens: compactNumber(row.totalTokens),
                  })}
                </em>
              </div>
              <div className={styles.heatmapContributorProgress}>
                <span style={{ width: `${Math.min(100, Math.max(0, row.share * 100))}%` }} />
              </div>
            </div>
          );
        })
      )}
    </div>
  );
}

export function HeatmapDetailPanel({
  activeFilters,
  bounds,
  credentialDisplayContext,
  dateCoverage,
  dateError,
  dateLoading,
  dateLoaded,
  dateOptions,
  detail,
  detailPricingUnavailable,
  firstStoredMs = null,
  metric,
  onClear,
  onSelectDate,
  rangeContext,
  selectedCell,
  selectedDateKey,
  timeZone,
}: {
  activeFilters?: UsageAnalyticsFiltersState;
  bounds?: UsageAnalyticsRangeBounds | null;
  credentialDisplayContext?: UsageCredentialDisplayContext;
  dateCoverage?: MonitoringAnalyticsCoverage | null;
  dateError: string;
  dateLoading: boolean;
  dateLoaded: boolean;
  dateOptions: UsageHeatmapDateOption[];
  detail: UsageHeatmapCellDetail | null;
  detailPricingUnavailable?: boolean;
  firstStoredMs?: number | null;
  metric: UsageHeatmapMetricKey;
  onClear: () => void;
  onSelectDate: (key: string) => void;
  rangeContext?: UsageHeatmapRangeContext;
  selectedCell: UsageHeatmapCellSelection;
  selectedDateKey: string;
  timeZone: string;
}) {
  const { i18n, t } = useTranslation();
  const navigate = useNavigate();
  const contextPricingUnavailable = useContext(PricingUnavailableContext);
  const pricingUnavailable = detailPricingUnavailable ?? contextPricingUnavailable;
  const storageStatus = useMemo(
    () =>
      rangeContext
        ? resolveHeatmapCellStorageAndBounds(
            rangeContext,
            selectedCell,
            firstStoredMs,
            selectedDateKey
          )
        : { isBeforeFirstStored: false, hasPartialBeforeFirstStored: false, drillBounds: null },
    [firstStoredMs, rangeContext, selectedCell, selectedDateKey]
  );
  const drillFilters = useMemo<MonitoringDetailUrlFilters>(
    () =>
      applyCredentialDrillFilters(
        {
          model: activeFilters?.model,
          apiKeyHash: activeFilters?.apiKeyHash,
          apiKeyHashes: activeFilters?.apiKeyHashes,
          apiKeyId: activeFilters?.apiKeyId,
          provider: activeFilters?.provider,
          authFile: activeFilters?.authFile,
          clientCategory: activeFilters?.clientCategory,
          status: activeFilters?.status,
          searchQuery: activeFilters?.searchQuery,
          minLatencyMs: activeFilters?.minLatencyMs,
          cacheStatus: activeFilters?.cacheStatus,
        },
        activeFilters?.credential,
        credentialDisplayContext
      ),
    [activeFilters, credentialDisplayContext]
  );
  const canDrill = useMemo(() => {
    const targetBounds = storageStatus.drillBounds ?? bounds;
    return Boolean(targetBounds) && canDrillToMonitoring(drillFilters);
  }, [bounds, drillFilters, storageStatus.drillBounds]);
  const handleViewMonitoringDetails = () => {
    const targetBounds = storageStatus.drillBounds ?? bounds;
    if (!targetBounds || !canDrill) return;
    navigate(
      buildMonitoringDetailUrl(
        { bucketMs: targetBounds.fromMs, bucketEndMs: targetBounds.toMs },
        drillFilters
      )
    );
  };
  const scopedDatePricingCoverage = useMemo<MonitoringAnalyticsCoverage | null>(() => {
    if (!dateCoverage?.pricing_unavailable || contextPricingUnavailable) {
      return null;
    }
    return {
      ...dateCoverage,
      raw_deleted_event_count: 0,
      comparison_raw_deleted_event_count: 0,
      raw_complete: true,
      incomplete: false,
      incomplete_days: undefined,
      comparison_incomplete: false,
      comparison_incomplete_days: undefined,
      auxiliary_ranges: undefined,
      comparison_pricing_unavailable: false,
    };
  }, [contextPricingUnavailable, dateCoverage]);
  const detailNumberFormatter = useMemo(
    () => new Intl.NumberFormat(i18n.language),
    [i18n.language]
  );
  const weekdays = weekdayLabelKeys.map((key) => t(key));
  const selectedWindowLabel = formatHeatmapWindowLabel(detail?.point ?? selectedCell, weekdays);
  const metrics = detail
    ? [
        {
          accentClass: styles.heatmapDetailMetricBlue,
          icon: <IconInbox size={18} />,
          label: t('usage_analytics.metric_request_count'),
          title: detailNumberFormatter.format(detail.point.requestCount),
          value: compactNumber(detail.point.requestCount),
        },
        {
          accentClass: styles.heatmapDetailMetricTeal,
          icon: <IconBinary size={18} />,
          label: t('usage_analytics.metric_total_tokens'),
          title: detailNumberFormatter.format(detail.point.totalTokens),
          value: compactNumber(detail.point.totalTokens),
        },
        {
          accentClass: styles.heatmapDetailMetricAmber,
          icon: <IconDollarSign size={18} />,
          label: t('usage_analytics.metric_estimated_cost'),
          value:
            pricingUnavailable ||
            (detail.point.requestCount > 0 && detail.point.pricedCalls === 0)
              ? UNAVAILABLE_COST_DISPLAY
              : formatUsageUsd(detail.point.estimatedCost),
        },
        {
          accentClass: styles.heatmapDetailMetricRed,
          icon: <IconX size={18} />,
          label: t('usage_analytics.metric_failure_count'),
          title: detailNumberFormatter.format(detail.point.failureCount),
          toneClass:
            detail.point.failureCount > 0
              ? styles.heatmapDetailMetricDanger
              : styles.heatmapDetailMetricGood,
          value: compactNumber(detail.point.failureCount),
        },
        {
          accentClass: styles.heatmapDetailMetricRed,
          icon: <IconShield size={18} />,
          label: t('usage_analytics.failure_rate'),
          toneClass:
            detail.point.failureRate > 0
              ? styles.heatmapDetailMetricDanger
              : styles.heatmapDetailMetricGood,
          value: formatPercent(detail.point.failureRate),
        },
      ]
    : [];
  const comparisons = detail
    ? [
        {
          label: t('usage_analytics.heatmap_compare_overall'),
          average: detail.overallBaseline,
          delta: detail.overallDelta,
        },
        {
          label: t('usage_analytics.heatmap_compare_weekday'),
          average: detail.weekdayBaseline,
          delta: detail.weekdayDelta,
        },
        {
          label: t('usage_analytics.heatmap_compare_hour'),
          average: detail.hourBaseline,
          delta: detail.hourDelta,
        },
      ]
    : [];
  const contributorGroups = detail
    ? [
        {
          kind: 'model' as const,
          rows: detail.point.modelContributors ?? [],
          title: t('usage_analytics.heatmap_contributor_models'),
        },
        {
          kind: 'apiKey' as const,
          rows: detail.point.apiKeyContributors ?? [],
          title: t('usage_analytics.heatmap_contributor_api_keys'),
        },
        {
          kind: 'provider' as const,
          rows: detail.point.providerContributors ?? [],
          title: t('usage_analytics.heatmap_contributor_providers'),
        },
      ]
    : [];
  const dateCount = dateOptions.length;
  let content: ReactNode;

  if (dateLoading && !dateLoaded && !detail) {
    content = (
      <div className={styles.chartEmptyInline}>
        <IconRefreshCw size={24} />
        <span>{t('common.loading')}</span>
      </div>
    );
  } else if (dateError && !dateLoaded && !detail) {
    content = (
      <div className={styles.chartEmptyInline}>
        <IconX size={24} />
        <span>{t('usage_analytics.error_title')}</span>
        <span>{dateError}</span>
      </div>
    );
  } else if (!detail || detail.point.requestCount === 0) {
    const formattedFirstStored =
      firstStoredMs && firstStoredMs > 0
        ? new Intl.DateTimeFormat(i18n.language || 'en-US', {
            year: 'numeric',
            month: '2-digit',
            day: '2-digit',
            hour: '2-digit',
            minute: '2-digit',
            hour12: false,
          }).format(new Date(firstStoredMs))
        : '';
    content = (
      <div
        className={styles.chartEmptyInline}
        data-testid={
          storageStatus.isBeforeFirstStored
            ? 'heatmap-cell-before-first-stored'
            : 'heatmap-cell-zero-traffic'
        }
      >
        <IconInbox size={24} />
        <span>
          {storageStatus.isBeforeFirstStored
            ? t('usage_analytics.heatmap_before_first_stored_detail', {
                time: formattedFirstStored,
              })
            : t('usage_analytics.heatmap_zero_traffic_detail')}
        </span>
        {dateError ? <span role="alert">{dateError}</span> : null}
      </div>
    );
  } else {
    content = (
      <div
        className={`${styles.heatmapDetailBody} ${
          dateLoading ? styles.heatmapDetailBodyRefreshing : ''
        }`}
        aria-busy={dateLoading}
      >
        {dateError ? <div role="alert">{dateError}</div> : null}
        {dateLoading ? (
          <div className={styles.heatmapDetailRefreshBadge} role="status">
            <IconRefreshCw size={14} />
            <span>{t('common.loading')}</span>
          </div>
        ) : null}
        <div className={styles.heatmapDetailSummary}>
          <div className={styles.heatmapDetailMetrics}>
            {metrics.map((item) => (
              <div
                key={item.label}
                className={`${styles.heatmapDetailMetricCard} ${item.accentClass}`}
              >
                <div className={styles.heatmapDetailMetricHeader}>
                  <span className={styles.heatmapDetailMetricIcon}>{item.icon}</span>
                  <span className={styles.heatmapDetailMetricLabel}>{item.label}</span>
                </div>
                <strong
                  className={`${styles.heatmapDetailMetricValue} ${item.toneClass ?? ''}`}
                  title={item.title ?? item.value}
                >
                  {item.value}
                </strong>
                <div className={styles.heatmapDetailMetricChart} aria-hidden="true">
                  <svg viewBox="0 0 100 30" preserveAspectRatio="none">
                    <path d="M0,24 C18,8 28,22 42,16 S67,4 82,13 S94,22 100,10" />
                  </svg>
                </div>
              </div>
            ))}
          </div>
          <div className={styles.heatmapComparisonPanel}>
            <div className={styles.heatmapComparisonHeader}>
              <span>{t(`usage_analytics.heatmap_metric_${metric}`)}</span>
              <strong>
                {formatHeatmapMetricDisplay(metric, detail.metricValue, pricingUnavailable)}
              </strong>
            </div>
            <div className={styles.heatmapComparisonList}>
              {comparisons.map((item) => {
                const isCostMetricUnavailable = metric === 'estimatedCost' && pricingUnavailable;
                const direction = item.delta > 0 ? 'above' : item.delta < 0 ? 'below' : 'even';
                const difference = detail.metricValue - item.average;
                const directionClass =
                  isCostMetricUnavailable || direction === 'even'
                    ? styles.heatmapComparisonEven
                    : metric === 'failureRate'
                      ? direction === 'above'
                        ? styles.heatmapComparisonRisk
                        : styles.heatmapComparisonGood
                      : metric === 'estimatedCost'
                        ? direction === 'above'
                          ? styles.heatmapComparisonWarn
                          : styles.heatmapComparisonGood
                        : direction === 'above'
                          ? styles.heatmapComparisonAbove
                          : styles.heatmapComparisonBelow;
                return (
                  <div
                    key={item.label}
                    className={`${styles.heatmapComparisonCard} ${directionClass}`}
                  >
                    <span className={styles.heatmapComparisonLabel}>{item.label}</span>
                    <div className={styles.heatmapComparisonValues}>
                      <strong>
                        {t('usage_analytics.heatmap_compare_average_value', {
                          value: formatHeatmapMetricDisplay(
                            metric,
                            item.average,
                            pricingUnavailable
                          ),
                        })}
                      </strong>
                      <b>{formatHeatmapMetricDifference(metric, difference, pricingUnavailable)}</b>
                    </div>
                    <em>
                      {isCostMetricUnavailable
                        ? UNAVAILABLE_COST_DISPLAY
                        : `${t(`usage_analytics.heatmap_compare_${direction}`)} ${formatDelta(item.delta)}`}
                    </em>
                  </div>
                );
              })}
            </div>
          </div>
        </div>
        <div className={styles.heatmapContributorSection}>
          <h3>{t('usage_analytics.heatmap_contributors_title')}</h3>
          <div className={styles.heatmapContributorGrid}>
            {contributorGroups.map((group) => (
              <HeatmapContributorGroup
                key={group.kind}
                emptyLabel={t('usage_analytics.heatmap_contributor_empty')}
                kind={group.kind}
                rows={group.rows}
                title={group.title}
              />
            ))}
          </div>
        </div>
      </div>
    );
  }

  return (
    <PricingUnavailableContext.Provider value={pricingUnavailable}>
      <div className={`${styles.panel} ${styles.heatmapDetailPanel}`}>
        <div className={styles.heatmapDetailHero}>
          <div>
            <span>{t('usage_analytics.heatmap_detail_title')}</span>
            <h2>{selectedWindowLabel}</h2>
            <p>
              {t('usage_analytics.heatmap_detail_summary_meta', {
                count: dateCount,
                timeZone,
              })}
            </p>
          </div>
          <div className={styles.heatmapDetailHeroActions}>
            {detail ? (
              <div className={styles.heatmapRankBadge}>
                <span>{t('usage_analytics.heatmap_rank')}</span>
                <strong>
                  {metric === 'estimatedCost' && pricingUnavailable
                    ? UNAVAILABLE_COST_DISPLAY
                    : `${detail.rank}/${detail.totalCells}`}
                </strong>
              </div>
            ) : null}
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={!canDrill}
              data-testid="heatmap-view-monitoring-btn"
              onClick={handleViewMonitoringDetails}
            >
              {t('usage_analytics.heatmap_view_monitoring_details')}
            </Button>
            <button type="button" onClick={onClear}>
              {t('usage_analytics.heatmap_clear_selection')}
            </button>
          </div>
        </div>
        <HeatmapDateTabs
          dateOptions={dateOptions}
          selectedKey={selectedDateKey}
          onSelect={onSelectDate}
        />
        {scopedDatePricingCoverage ? (
          <UsageCoverageWarning
            coverage={scopedDatePricingCoverage}
            t={t}
            storageKey="usageAnalytics.heatmap_coverage_warning_dismissed"
          />
        ) : null}
        {content}
      </div>
    </PricingUnavailableContext.Provider>
  );
}
