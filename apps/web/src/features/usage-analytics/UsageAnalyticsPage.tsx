import { useCallback, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { usePageTransitionLayer } from '@/components/common/PageTransitionLayer';
import { EmptyState } from '@/components/ui/EmptyState';
import { IconInfo, IconShield, IconTriangleAlert } from '@/components/ui/icons';
import { UsageCoverageWarning } from '@/components/usage/UsageCoverageWarning';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { downloadBlob } from '@/utils/download';
import { AnalyticsFilterToolbar } from './components/AnalyticsFilterToolbar';
import { EntityDetailDrawer, type EntityDrawerTarget } from './components/EntityDetailDrawer';
import { HeatmapTab } from './components/HeatmapTab';
import { InsightsTab } from './components/InsightsTab';
import { MonitoringPausedNotice } from './components/MonitoringPausedNotice';
import { PerformanceTab } from './components/PerformanceTab';
import { useUsageAnalytics } from './hooks/useUsageAnalytics';
import { buildUsageAnalyticsCsvExport } from './model/csvExport';
import { PricingUnavailableContext } from './model/displayHelpers';
import styles from './UsageAnalyticsPage.module.scss';

function UsageAnalyticsPageInner() {
  const { t, i18n } = useTranslation();
  const usage = useUsageAnalytics({
    language: i18n.language,
    totalLabel: t('usage_analytics.group_by_total'),
    otherLabel: t('usage_analytics.other_bucket'),
  });
  const pricingUnavailable = Boolean(
    usage.pricingUnavailable || usage.coverage?.pricing_unavailable
  );
  const pageTransitionLayer = usePageTransitionLayer();
  const isCurrentLayer = pageTransitionLayer
    ? (pageTransitionLayer.isCurrentLayer ?? pageTransitionLayer.status === 'current')
    : true;
  useHeaderRefresh(usage.refresh, isCurrentLayer);

  const drawerScopeKey = `${usage.analyticsSecurityScopeKey ?? ''}|${usage.activeTab}|${usage.cube ? '1' : '0'}|${usage.telemetryData ? '1' : '0'}|${usage.cubeDataStale ? '1' : '0'}`;
  const [drawerState, setDrawerState] = useState<{
    scopeKey: string;
    target: EntityDrawerTarget | null;
  }>({ scopeKey: drawerScopeKey, target: null });
  if (drawerState.scopeKey !== drawerScopeKey) {
    setDrawerState({ scopeKey: drawerScopeKey, target: null });
  }
  const inspectedEntity = drawerState.scopeKey === drawerScopeKey ? drawerState.target : null;
  const setInspectedEntity = useCallback(
    (target: EntityDrawerTarget | null) => {
      setDrawerState({ scopeKey: drawerScopeKey, target });
    },
    [drawerScopeKey]
  );

  const csvExport = useMemo(
    () =>
      buildUsageAnalyticsCsvExport({
        activeTab: usage.activeTab,
        timeline: [],
        modelRows: [],
        apiKeyRows: [],
        credentialRows: [],
        providerRows: [],
        heatmap: usage.heatmap,
        cubeApiKeyRows: usage.rankings.apiKeys,
        cubeModelRows: usage.rankings.models,
        cubeProviderRows: usage.rankings.providers,
        cubeCredentialRows: usage.rankings.credentials,
        cubeTrend: usage.activeTab === 'performance' ? usage.latencyTrendSeries : usage.trendSeries,
        insightsFocusDimension:
          usage.focusHint === 'models' || usage.focusHint === 'credentials'
            ? usage.focusHint
            : 'apiKeys',
        telemetry: usage.telemetryData,
        pricingUnavailable,
        timeRange: usage.filters.timeRange,
      }),
    [
      pricingUnavailable,
      usage.activeTab,
      usage.filters.timeRange,
      usage.focusHint,
      usage.heatmap,
      usage.latencyTrendSeries,
      usage.rankings.apiKeys,
      usage.rankings.credentials,
      usage.rankings.models,
      usage.rankings.providers,
      usage.telemetryData,
      usage.trendSeries,
    ]
  );

  const canExportCsv = Boolean(
    csvExport && !usage.activeDataStale && !usage.isTransitioning
  );

  const handleExportCsv = useCallback(() => {
    if (!canExportCsv || !csvExport) return;
    downloadBlob({
      filename: csvExport.filename,
      blob: new Blob([csvExport.content], { type: 'text/csv;charset=utf-8' }),
    });
  }, [canExportCsv, csvExport]);

  const handleNarrowFromDrawer = useCallback(
    (target: EntityDrawerTarget) => {
      if (target.kind === 'client') {
        usage.toggleFilterDimension('clientCategory', target.row.category);
      } else {
        const { row } = target;
        if (row.dimension === 'model') {
          usage.toggleFilterDimension('model', row.filterValue);
        } else if (row.dimension === 'provider') {
          usage.toggleFilterDimension('provider', row.filterValue);
        } else if (row.dimension === 'apiKey') {
          usage.toggleFilterDimension('apiKeyHash', row.filterValue);
        } else {
          usage.toggleFilterDimension('credential', row.filterValue);
        }
      }
      setInspectedEntity(null);
    },
    [setInspectedEntity, usage]
  );

  const isInsightsTab = usage.activeTab === 'insights';
  const errorMessage = usage.apiKeyResolutionFailed
    ? t('usage_analytics.api_key_deep_link_error')
    : usage.error;
  const showTelemetryError =
    usage.activeTab === 'performance' &&
    Boolean(usage.telemetryError) &&
    usage.telemetryError !== errorMessage;
  const showEmptyWorkspaceBanner =
    !usage.loading &&
    !errorMessage &&
    !showTelemetryError &&
    (usage.activeTab === 'rhythm'
      ? usage.summary.requestCount === 0 && usage.heatmap.length === 0
      : usage.activeTab === 'performance'
        ? !usage.telemetryLoading &&
          !usage.isCubeFiltered &&
          (usage.telemetryData?.summary.total_calls ?? 0) === 0
        : !usage.isCubeFiltered && usage.headlineMetrics.calls === 0);
  return (
    <PricingUnavailableContext.Provider value={pricingUnavailable}>
      <div className={styles.page}>
        <AnalyticsFilterToolbar
          usage={usage}
          advancedOpen={usage.advancedOpen}
          onToggleAdvanced={() => usage.setAdvancedOpen(!usage.advancedOpen)}
          onExportCsv={handleExportCsv}
          canExportCsv={canExportCsv}
        />

        {usage.unavailableReason === 'monitoring_disabled' ? <MonitoringPausedNotice /> : null}

        {errorMessage || showTelemetryError ? (
          <div className={styles.alertStack}>
            {errorMessage ? (
              <section className={styles.alertPanel} role="alert">
                <IconShield size={22} />
                <div>
                  <strong>{t('usage_analytics.error_title')}</strong>
                  <span>{errorMessage}</span>
                </div>
              </section>
            ) : null}
            {showTelemetryError ? (
              <div className={styles.alertPanel} role="alert" data-testid="telemetry-error-banner">
                <IconTriangleAlert size={18} />
                <div>
                  <strong>{t('usage_analytics.telemetry_error_title')}</strong>
                  <span>{usage.telemetryError}</span>
                </div>
              </div>
            ) : null}
          </div>
        ) : null}

        <UsageCoverageWarning
          coverage={usage.coverage ?? undefined}
          t={t}
          storageKey="usageAnalytics.coverage_warning_dismissed"
        />

        {isInsightsTab && usage.cubeCoarsened ? (
          <section className={styles.noticeBanner} data-testid="cube-coarsened-banner">
            <IconInfo size={16} />
            <span>
              {t('usage_analytics.cube_coarsened_notice', {
                granularity: t(`usage_analytics.granularity_${usage.cubeResolvedGranularity}`),
              })}
            </span>
          </section>
        ) : null}

        {isInsightsTab && usage.headlineMetrics.historicalBandingPartial ? (
          <section className={styles.noticeBanner} data-testid="cube-partial-banding-banner">
            <IconInfo size={16} />
            <span>{t('usage_analytics.historical_banding_partial_notice')}</span>
          </section>
        ) : null}

        {showEmptyWorkspaceBanner ? (
          <EmptyState
            variant="inline"
            title={t('usage_analytics.empty_title')}
            description={t('usage_analytics.empty_body')}
          />
        ) : null}

        <div
          className={[
            styles.tabViewport,
            usage.isTransitioning ? styles.tabViewportTransitioning : '',
          ]
            .filter(Boolean)
            .join(' ')}
          aria-busy={usage.isTransitioning || undefined}
        >
          {usage.isTransitioning ? (
            <div
              className={styles.transitionProgressOverlay}
              role="status"
              aria-live="polite"
              data-testid="usage-analytics-transitioning-indicator"
            >
              <div className={styles.transitionShimmerBar} aria-hidden="true" />
              <span className={styles.transitionHintPill}>
                {t('usage_analytics.transitioning_hint')}
              </span>
            </div>
          ) : null}

          <div className={styles.tabViewportContent}>
            {usage.activeTab === 'insights' ? (
              <InsightsTab usage={usage} onInspectEntity={setInspectedEntity} />
            ) : null}

            {usage.activeTab === 'performance' ? (
              <PerformanceTab
                usage={usage}
                onInspectEntity={setInspectedEntity}
                suppressErrorBanner
              />
            ) : null}

            {usage.activeTab === 'rhythm' ? (
              <HeatmapTab usage={usage} pricingUnavailable={pricingUnavailable} />
            ) : null}
          </div>
        </div>
        <EntityDetailDrawer
          target={inspectedEntity}
          onClose={() => setInspectedEntity(null)}
          bounds={usage.bounds}
          activeFilters={usage.filters}
          credentialDisplayContext={usage.credentialDisplayContext}
          pricingUnavailable={pricingUnavailable}
          onNarrowFilter={handleNarrowFromDrawer}
        />
      </div>
    </PricingUnavailableContext.Provider>
  );
}

export function UsageAnalyticsPage() {
  return <UsageAnalyticsPageInner />;
}
