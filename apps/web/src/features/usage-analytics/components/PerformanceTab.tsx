import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { MetricSummaryCard } from '@/components/common/MetricSummaryCard';
import { IconInfo, IconTriangleAlert } from '@/components/ui/icons';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import {
  ChartCardSkeleton,
  MetricSummaryGridSkeleton,
  WorkspaceTableSkeleton,
} from '@/components/ui/Skeleton';
import type {
  AnalyticsDistributionStats,
  AnalyticsTelemetryDimension,
} from '@/services/api/usageService';
import { formatCompactNumber, formatDurationMs, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { PerformanceChart } from '../charts/PerformanceChart';
import type { UseUsageAnalyticsReturn } from '../hooks/useUsageAnalytics';
import { formatLocalDateTime } from '../model/filters';
import type { EntityDrawerTarget } from './EntityDetailDrawer';
import { ModelProviderMatrixPanel } from './ModelProviderMatrixPanel';
import { MoversPanel } from './MoversPanel';
import { StabilityLanesPanel } from './StabilityLanesPanel';
import { SubstitutionPairsPanel } from './SubstitutionPairsPanel';
import styles from '../UsageAnalyticsPage.module.scss';
import panelStyles from './PerformancePanels.module.scss';
export interface PerformanceTabProps {
  usage: UseUsageAnalyticsReturn;
  onInspectEntity?: (target: EntityDrawerTarget) => void;
  suppressErrorBanner?: boolean;
}

const formatTpsStat = (value: number): string => `${value.toFixed(1)} tok/s`;

const formatStatValue = (
  stats: AnalyticsDistributionStats | undefined,
  field: 'p50' | 'p95',
  formatter: (val: number) => string
): string => {
  if (!stats || stats.samples === 0) return UNAVAILABLE_COST_DISPLAY;
  const raw = stats[field];
  if (raw === null || !Number.isFinite(raw)) return UNAVAILABLE_COST_DISPLAY;
  return formatter(raw);
};

export function PerformanceTab({
  usage,
  onInspectEntity,
  suppressErrorBanner = false,
}: PerformanceTabProps) {
  const { t, i18n } = useTranslation();
  const telemetry = usage.telemetryData;
  const summary = telemetry?.summary;
  const displayedDimension = telemetry?.dimension ?? usage.perfDimension;
  const displayedBounds = telemetry?.window
    ? { fromMs: telemetry.window.from_ms, toMs: telemetry.window.to_ms }
    : usage.bounds;
  const drilldownsDisabled = Boolean(usage.telemetryDataStale || usage.isTransitioning);
  const isInitialLoading = Boolean(
    usage.telemetryLoading && !telemetry && !usage.telemetryError && !usage.isTransitioning
  );
  const anySampled = Boolean(
    summary && (summary.latency.sampled || summary.ttft.sampled || summary.tps.sampled)
  );
  const isRetentionTruncated = Boolean(telemetry?.coverage.is_truncated_by_retention);
  const dimensionTabs = useMemo<SegmentedTabItem<AnalyticsTelemetryDimension>[]>(
    () => [
      { id: 'model', label: t('usage_analytics.dimension_model') },
      { id: 'provider', label: t('usage_analytics.dimension_provider') },
      { id: 'credential', label: t('usage_analytics.dimension_credential') },
    ],
    [t]
  );
  const telemetryGranularity: 'hour' | 'day' =
    telemetry?.window.granularity === 'day'
      ? 'day'
      : telemetry?.window.granularity === 'hour'
        ? 'hour'
        : usage.resolvedGranularity;

  const buildStatMeta = (
    stats: AnalyticsDistributionStats | undefined,
    formatter: (val: number) => string
  ): string => {
    if (!stats || stats.samples === 0) {
      return t('usage_analytics.telemetry_kpi_no_samples');
    }
    const p95Text = formatStatValue(stats, 'p95', formatter);
    return t('usage_analytics.telemetry_kpi_p95_samples_meta', {
      p95: p95Text,
      count: formatCompactNumber(stats.samples),
    });
  };

  return (
    <div
      className={styles.tabContent}
      aria-busy={usage.isTransitioning || isInitialLoading || undefined}
      data-testid="performance-tab"
    >
      {!suppressErrorBanner && usage.telemetryError ? (
        <div className={styles.alertPanel} role="alert" data-testid="telemetry-error-banner">
          <IconTriangleAlert size={18} />
          <div>
            <strong>{t('usage_analytics.telemetry_error_title')}</strong>
            <span>{usage.telemetryError}</span>
          </div>
        </div>
      ) : null}

      {isInitialLoading ? (
        <>
          <MetricSummaryGridSkeleton
            count={4}
            columns={4}
            label={t('common.loading')}
            testId="telemetry-kpi-skeleton"
          />
          <ChartCardSkeleton
            height={300}
            label={t('common.loading')}
            testId="telemetry-chart-skeleton"
          />
          <WorkspaceTableSkeleton
            rows={5}
            columns={6}
            label={t('common.loading')}
            testId="telemetry-table-skeleton"
          />
        </>
      ) : (
        <>
      {telemetry && isRetentionTruncated ? (
        <div className={styles.telemetryStatusBanner} data-testid="telemetry-coverage-banner">
          <div className={styles.telemetryBannerLead}>
            <span
              className={`status-pill ${anySampled ? 'is-warning' : 'is-info'}`}
              data-testid="telemetry-sampling-badge"
            >
              {anySampled
                ? t('usage_analytics.telemetry_sampled_badge')
                : t('usage_analytics.telemetry_exact_badge')}
            </span>

            <span className={styles.telemetryBannerNote} data-testid="telemetry-retention-notice">
              <IconInfo size={14} />
              <span>
                {t('usage_analytics.telemetry_retention_truncated_notice', {
                  retained: formatCompactNumber(telemetry.coverage.retained_requests),
                  fact: formatCompactNumber(telemetry.coverage.fact_requests),
                })}
                {telemetry.coverage.retention_start_ms
                  ? ` (${formatLocalDateTime(
                      telemetry.coverage.retention_start_ms,
                      i18n.language || 'en-US'
                    )})`
                  : ''}
              </span>
            </span>
          </div>
        </div>
      ) : telemetry && anySampled ? (
        <div className={panelStyles.compactCoverageRow} data-testid="telemetry-coverage-banner">
          <span className="status-pill is-warning" data-testid="telemetry-sampling-badge">
            {t('usage_analytics.telemetry_sampled_badge')}
          </span>
        </div>
      ) : null}
      <div className={styles.headlineMetricGrid} data-testid="telemetry-kpi-grid">
        <MetricSummaryCard
          label={t('usage_analytics.col_success_rate')}
          value={
            summary && summary.total_calls > 0
              ? `${summary.success_rate.toFixed(1)}%`
              : UNAVAILABLE_COST_DISPLAY
          }
          meta={
            summary
              ? t('usage_analytics.failed_calls_meta', {
                  failed: formatCompactNumber(summary.failed_calls),
                  total: formatCompactNumber(summary.total_calls),
                })
              : UNAVAILABLE_COST_DISPLAY
          }
          icon="success"
          accent={summary && summary.failed_calls > 0 && summary.success_rate < 95 ? 'amber' : 'green'}
          tone={
            summary && summary.total_calls > 0
              ? summary.failed_calls > 0 && summary.success_rate < 95
                ? 'warn'
                : 'good'
              : undefined
          }
        />

        <MetricSummaryCard
          label={t('usage_analytics.telemetry_kpi_tps_p50')}
          value={formatStatValue(summary?.tps, 'p50', formatTpsStat)}
          meta={buildStatMeta(summary?.tps, formatTpsStat)}
          icon="tokens"
          accent="teal"
        />

        <MetricSummaryCard
          label={t('usage_analytics.telemetry_kpi_ttft_p50')}
          value={formatStatValue(summary?.ttft, 'p50', formatDurationMs)}
          meta={buildStatMeta(summary?.ttft, formatDurationMs)}
          icon="trend"
          accent="cyan"
        />

        <MetricSummaryCard
          label={t('usage_analytics.telemetry_kpi_latency_p50')}
          value={formatStatValue(summary?.latency, 'p50', formatDurationMs)}
          meta={buildStatMeta(summary?.latency, formatDurationMs)}
          icon="latency"
          accent="indigo"
        />
      </div>

      <PerformanceChart
        buckets={telemetry?.buckets ?? []}
        scatter={telemetry?.scatter ?? []}
        granularity={telemetryGranularity}
        view={usage.perfView}
        onViewChange={usage.setPerfView}
        tpsMode={usage.tpsMode}
        onTpsModeChange={usage.setTpsMode}
        loading={usage.telemetryLoading}
      />

      <div className={panelStyles.dimensionControlBar} data-testid="telemetry-dimension-bar">
        <div className={panelStyles.dimensionBarLead}>
          <span className={panelStyles.dimensionBarLabel}>
            {t('usage_analytics.telemetry_dimension_bar_label')}
          </span>
          {usage.isTransitioning ? (
            <span
              className={panelStyles.transitioningHint}
              data-testid="telemetry-transitioning-hint"
            >
              {t('usage_analytics.transitioning_hint')}
            </span>
          ) : null}
        </div>
        <SegmentedTabs
          items={dimensionTabs}
          activeTab={usage.perfDimension}
          ariaLabel={t('usage_analytics.telemetry_dimension_label')}
          onChange={usage.setPerfDimension}
          size="sm"
          variant="joined"
          responsiveFullWidth={false}
          roleMode="group"
          idBase="perf-dimension"
        />
      </div>

      <ModelProviderMatrixPanel
        matrixRows={telemetry?.model_provider_matrix ?? []}
        dimensionRows={telemetry?.by_dimension ?? []}
        dimension={displayedDimension}
        bounds={displayedBounds}
        activeFilters={usage.filters}
        credentialDisplayContext={usage.credentialDisplayContext}
        rankings={usage.cubeDataStale ? undefined : usage.rankings}
        onInspectEntity={onInspectEntity}
        drilldownsDisabled={drilldownsDisabled}
      />

      <MoversPanel
        movers={
          telemetry?.movers ?? {
            risers: [],
            fallers: [],
            baseline_mode: 'unavailable',
          }
        }
        dimension={displayedDimension}
        credentialDisplayContext={usage.credentialDisplayContext}
      />

      <StabilityLanesPanel
        buckets={telemetry?.buckets ?? []}
        failureGroups={telemetry?.failure_groups ?? []}
        granularity={telemetryGranularity}
        bounds={displayedBounds}
        activeFilters={usage.filters}
        credentialDisplayContext={usage.credentialDisplayContext}
        drilldownsDisabled={drilldownsDisabled}
      />

      <SubstitutionPairsPanel
        pairs={telemetry?.substitution_pairs ?? []}
        missingResponseModelCalls={telemetry?.coverage.missing_response_model_calls ?? 0}
        bounds={displayedBounds}
        activeFilters={usage.filters}
        credentialDisplayContext={usage.credentialDisplayContext}
        drilldownsDisabled={drilldownsDisabled}
      />
        </>
      )}
    </div>
  );
}
