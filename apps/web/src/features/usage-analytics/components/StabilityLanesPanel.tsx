import { useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import type { ComposeOption } from 'echarts/core';
import type { BarSeriesOption } from 'echarts/charts';
import type {
  GridComponentOption,
  LegendComponentOption,
  TooltipComponentOption,
} from 'echarts/components';
import { EChartsView } from '@/components/charts/EChartsView';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import {
  ANALYTICS_TELEMETRY_FAILURE_LANES,
  type AnalyticsFailureGroup,
  type AnalyticsTelemetryBucket,
  type AnalyticsTelemetryFailureLane,
} from '@/services/api/usageService';
import { useThemeStore } from '@/stores';
import { getDataPalette } from '@/utils/dataPalette';
import { formatCompactNumber, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import {
  escapeHtml,
  getTooltipOption,
  tooltipHtml,
  tooltipRowHtml,
  useUsageChartTheme,
} from '../charts/chartTheme';
import {
  applyCredentialDrillFilters,
  buildMonitoringDetailUrl,
  canDrillToMonitoring,
  type MonitoringDetailUrlFilters,
} from '../model/drilldown';
import { formatLocalBucketLabel, formatLocalDateTime, resolveCredentialMetadata } from '../model/filters';
import type {
  UsageAnalyticsFiltersState,
  UsageAnalyticsRangeBounds,
  UsageAnalyticsResolvedGranularity,
  UsageCredentialDisplayContext,
} from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';
import panelStyles from './PerformancePanels.module.scss';

const STABILITY_FAILURE_LANES = ANALYTICS_TELEMETRY_FAILURE_LANES;
type StabilityFailureLane = AnalyticsTelemetryFailureLane;

const DEFAULT_FAILURE_LIMIT = 10;

const pad2 = (value: number): string => String(value).padStart(2, '0');

const formatCompactDateTime = (timestampMs: number): string => {
  const date = new Date(timestampMs);
  return `${pad2(date.getMonth() + 1)}/${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
};
type StabilityChartOption = ComposeOption<
  BarSeriesOption | GridComponentOption | TooltipComponentOption | LegendComponentOption
>;

const readAxisSeriesItem = (
  raw: unknown
): { axisValueLabel?: string; seriesName?: string; value?: number } => {
  if (!raw || typeof raw !== 'object') return {};
  return {
    axisValueLabel:
      'axisValueLabel' in raw && typeof raw.axisValueLabel === 'string'
        ? raw.axisValueLabel
        : undefined,
    seriesName:
      'seriesName' in raw && typeof raw.seriesName === 'string' ? raw.seriesName : undefined,
    value: 'value' in raw && typeof raw.value === 'number' ? raw.value : undefined,
  };
};

export interface StabilityLanesPanelProps {
  buckets: AnalyticsTelemetryBucket[];
  failureGroups: AnalyticsFailureGroup[];
  granularity: UsageAnalyticsResolvedGranularity;
  bounds: UsageAnalyticsRangeBounds | null;
  activeFilters: UsageAnalyticsFiltersState;
  credentialDisplayContext?: UsageCredentialDisplayContext;
  drilldownsDisabled?: boolean;
}

export function StabilityLanesPanel({
  buckets,
  failureGroups,
  granularity,
  bounds,
  activeFilters,
  credentialDisplayContext,
  drilldownsDisabled = false,
}: StabilityLanesPanelProps) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const chartTheme = useUsageChartTheme();
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const palette = getDataPalette(resolvedTheme);
  const [expanded, setExpanded] = useState(false);
  const [enabledLanes, setEnabledLanes] = useState<Record<StabilityFailureLane, boolean>>({
    rate_limit_429: true,
    upstream_5xx: true,
    stream_truncated: true,
    force_cooldown: true,
    client_canceled_499: true,
    other_failed: true,
  });

  const laneDefinitions = useMemo(
    () => [
      {
        id: 'rate_limit_429' as const,
        label: t('usage_analytics.telemetry_lane_429'),
        color: palette.amber,
      },
      {
        id: 'upstream_5xx' as const,
        label: t('usage_analytics.telemetry_lane_5xx'),
        color: palette.red,
      },
      {
        id: 'stream_truncated' as const,
        label: t('usage_analytics.telemetry_lane_stream_truncated'),
        color: palette.violet,
      },
      {
        id: 'force_cooldown' as const,
        label: t('usage_analytics.telemetry_lane_force_cooldown'),
        color: palette.blue,
      },
      {
        id: 'client_canceled_499' as const,
        label: t('usage_analytics.telemetry_lane_499'),
        color: palette.cyan,
      },
      {
        id: 'other_failed' as const,
        label: t('usage_analytics.telemetry_lane_other_failed'),
        color: resolvedTheme === 'dark' ? palette.slate : palette.slateMuted,
      },
    ],
    [
      palette.amber,
      palette.blue,
      palette.cyan,
      palette.red,
      palette.slate,
      palette.slateMuted,
      palette.violet,
      resolvedTheme,
      t,
    ]
  );

  const laneTotals = useMemo(() => {
    const totals: Record<StabilityFailureLane, number> = {
      rate_limit_429: 0,
      upstream_5xx: 0,
      stream_truncated: 0,
      force_cooldown: 0,
      client_canceled_499: 0,
      other_failed: 0,
    };
    for (const bucket of buckets) {
      totals.rate_limit_429 += bucket.rate_limit_429;
      totals.upstream_5xx += bucket.upstream_5xx;
      totals.stream_truncated += bucket.stream_truncated;
      totals.force_cooldown += bucket.force_cooldown;
      totals.client_canceled_499 += bucket.client_canceled_499 ?? 0;
      totals.other_failed += bucket.other_failed;
    }
    return totals;
  }, [buckets]);

  const totalFailures = useMemo(
    () => STABILITY_FAILURE_LANES.reduce((sum, lane) => sum + laneTotals[lane], 0),
    [laneTotals]
  );

  const activeLanes = useMemo(
    () => laneDefinitions.filter((lane) => enabledLanes[lane.id]),
    [enabledLanes, laneDefinitions]
  );

  const chartOption = useMemo<StabilityChartOption>(() => {
    const labels = buckets.map((bucket) =>
      formatLocalBucketLabel(bucket.bucket_ms, granularity === 'day' ? 'day' : 'hour')
    );

    return {
      animationDuration: 220,
      grid: { top: 24, right: 28, bottom: 20, left: 16, containLabel: true },
      tooltip: {
        ...getTooltipOption(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const list = Array.isArray(params) ? params : params ? [params] : [];
          if (list.length === 0) return '';
          const first = readAxisSeriesItem(list[0]);
          let sum = 0;
          const rows = list
            .map((raw) => {
              const item = readAxisSeriesItem(raw);
              const val =
                typeof item.value === 'number' && Number.isFinite(item.value) ? item.value : 0;
              sum += val;
              if (val <= 0) return '';
              return tooltipRowHtml(
                chartTheme,
                escapeHtml(item.seriesName ?? ''),
                escapeHtml(formatCompactNumber(val))
              );
            })
            .filter(Boolean)
            .join('');
          const totalRow = tooltipRowHtml(
            chartTheme,
            escapeHtml(t('usage_analytics.metric_failure_count')),
            escapeHtml(formatCompactNumber(sum))
          );
          return tooltipHtml(chartTheme, `${rows}${totalRow}`, escapeHtml(first.axisValueLabel ?? ''));
        },
      },
      xAxis: {
        type: 'category',
        data: labels,
        axisLine: { lineStyle: { color: chartTheme.surface.axisLine } },
        axisLabel: { color: chartTheme.surface.axisLabel, fontSize: 11 },
      },
      yAxis: {
        type: 'value',
        minInterval: 1,
        splitLine: { lineStyle: { color: chartTheme.surface.splitLine } },
        axisLabel: {
          color: chartTheme.surface.axisLabel,
          fontSize: 11,
          formatter: (val: number) => formatCompactNumber(val),
        },
      },
      series: activeLanes.map((lane) => ({
        name: lane.label,
        type: 'bar',
        stack: 'failures',
        barMaxWidth: 24,
        itemStyle: { color: lane.color },
        data: buckets.map((bucket) =>
          lane.id === 'client_canceled_499' ? (bucket.client_canceled_499 ?? 0) : bucket[lane.id]
        ),
      })),
    };
  }, [activeLanes, buckets, chartTheme, granularity, t]);

  const toggleLane = (laneId: StabilityFailureLane) => {
    setEnabledLanes((prev) => ({ ...prev, [laneId]: !prev[laneId] }));
  };

  const visibleFailureGroups = useMemo(
    () => (expanded ? failureGroups : failureGroups.slice(0, DEFAULT_FAILURE_LIMIT)),
    [expanded, failureGroups]
  );
  const hasMoreFailureGroups = failureGroups.length > DEFAULT_FAILURE_LIMIT;

  const buildFailureGroupDrillFilters = (group: AnalyticsFailureGroup): MonitoringDetailUrlFilters => {
    let next: MonitoringDetailUrlFilters = {
      model: activeFilters.model,
      provider: activeFilters.provider,
      apiKeyHash: activeFilters.apiKeyHash,
      apiKeyHashes: activeFilters.apiKeyHashes,
      apiKeyId: activeFilters.apiKeyId,
      authFile: activeFilters.authFile,
      status: 'failed',
      searchQuery: activeFilters.searchQuery,
      minLatencyMs: activeFilters.minLatencyMs,
      cacheStatus: activeFilters.cacheStatus,
      clientCategory: activeFilters.clientCategory,
    };
    if (activeFilters.credential !== 'all') {
      next = applyCredentialDrillFilters(next, activeFilters.credential, credentialDisplayContext);
    }
    if (group.model && group.model !== '-') {
      next.model = group.model;
    }
    if (group.provider && group.provider !== '-') {
      next.provider = group.provider;
    }
    if (group.credential && group.credential !== '-') {
      next = applyCredentialDrillFilters(next, group.credential, credentialDisplayContext);
    }
    const failCodes = Object.entries(group.fail_code_counts ?? {}).filter(
      ([code, count]) => code.trim() !== '' && code.trim() !== '-' && count > 0
    );
    if (failCodes.length === 1) {
      next.failCode = failCodes[0][0].trim();
    }
    return next;
  };

  return (
    <section className={styles.panelCard} data-testid="stability-lanes-panel">
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h3 className={styles.panelTitle}>{t('usage_analytics.telemetry_stability_title')}</h3>
          <p className={styles.panelSubtitle}>{t('usage_analytics.telemetry_stability_subtitle')}</p>
        </div>

        <div className={styles.telemetryLaneChips} data-testid="stability-lane-chips">
          {laneDefinitions.map((lane) => {
            const active = enabledLanes[lane.id];
            return (
              <button
                key={lane.id}
                type="button"
                className={[
                  'toggle-chip',
                  active ? panelStyles.laneChipActive : '',
                  styles.telemetryLaneChip,
                ]
                  .filter(Boolean)
                  .join(' ')}
                aria-pressed={active}
                data-testid={`stability-lane-chip-${lane.id}`}
                onClick={() => toggleLane(lane.id)}
              >
                <span
                  className={styles.telemetryLaneDot}
                  style={{ backgroundColor: lane.color }}
                  aria-hidden="true"
                />
                <span>{lane.label}</span>
                <strong>{formatCompactNumber(laneTotals[lane.id])}</strong>
              </button>
            );
          })}
        </div>
      </div>

      {buckets.length === 0 || totalFailures === 0 ? (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.telemetry_stability_empty_title')}
          description={t('usage_analytics.telemetry_stability_empty_description')}
        />
      ) : activeLanes.length === 0 ? (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.telemetry_stability_no_lanes_title')}
          description={t('usage_analytics.telemetry_stability_no_lanes_description')}
        />
      ) : (
        <div className={styles.chartWrap} data-testid="stability-lanes-chart">
          <EChartsView
            option={chartOption}
            ariaLabel={t('usage_analytics.telemetry_stability_title')}
            style={{ width: '100%', height: '240px' }}
          />
        </div>
      )}

      {failureGroups.length > 0 ? (
        <>
          <div className={styles.tableWrap}>
            <table
              className={`${styles.comparisonTable} ${panelStyles.failureTable}`}
              data-testid="failure-groups-table"
            >
              <thead>
                <tr>
                  <th>{t('usage_analytics.col_model')}</th>
                  <th>{t('usage_analytics.dimension_provider')}</th>
                  <th>{t('usage_analytics.dimension_credential')}</th>
                  <th>{t('usage_analytics.col_requests')}</th>
                  <th>{t('usage_analytics.col_share')}</th>
                  <th>{t('usage_analytics.telemetry_col_status_codes')}</th>
                  <th>{t('usage_analytics.telemetry_col_fail_codes')}</th>
                  <th>{t('usage_analytics.telemetry_col_latest_time')}</th>
                  <th>{t('usage_analytics.telemetry_col_sample_summary')}</th>
                  <th className={panelStyles.colAction}>{t('usage_analytics.col_action')}</th>
                </tr>
              </thead>
              <tbody>
                {visibleFailureGroups.map((group, idx) => {
                  const drillFilters = buildFailureGroupDrillFilters(group);
                  const canDrill = Boolean(
                    !drilldownsDisabled && bounds && canDrillToMonitoring(drillFilters)
                  );
                  const credentialLabel =
                    group.credential && group.credential !== '-'
                      ? resolveCredentialMetadata(group.credential, credentialDisplayContext).label
                      : UNAVAILABLE_COST_DISPLAY;
                  const statusEntries = Object.entries(group.status_code_counts ?? {}).sort(
                    (a, b) => b[1] - a[1]
                  );
                  const failCodeEntries = Object.entries(group.fail_code_counts ?? {}).sort(
                    (a, b) => b[1] - a[1]
                  );
                  const modelLabel = group.model || UNAVAILABLE_COST_DISPLAY;
                  const providerLabel = group.provider || UNAVAILABLE_COST_DISPLAY;
                  const fullTimeLabel =
                    group.latest_timestamp_ms > 0
                      ? formatLocalDateTime(group.latest_timestamp_ms, i18n.language || 'en-US')
                      : undefined;

                  return (
                    <tr
                      key={`${group.model}-${group.provider}-${group.credential}-${idx}`}
                      data-testid={`failure-group-row-${idx}`}
                    >
                      <td className={panelStyles.colModel} title={modelLabel}>
                        <strong>{modelLabel}</strong>
                      </td>
                      <td className={panelStyles.colProvider} title={providerLabel}>
                        {providerLabel}
                      </td>
                      <td className={panelStyles.colCredential} title={credentialLabel}>
                        {credentialLabel}
                      </td>
                      <td className={styles.numericCell}>{formatCompactNumber(group.calls)}</td>
                      <td className={styles.numericCell}>
                        {group.calls > 0 ? `${group.share_pct.toFixed(1)}%` : UNAVAILABLE_COST_DISPLAY}
                      </td>
                      <td className={panelStyles.colStatusChips}>
                        <div className={styles.telemetryChipGroup}>
                          {statusEntries.length > 0
                            ? statusEntries.map(([code, count]) => {
                                const label = `${code} ×${formatCompactNumber(count)}`;
                                return (
                                  <span key={code} className="status-pill is-danger" title={label}>
                                    {label}
                                  </span>
                                );
                              })
                            : UNAVAILABLE_COST_DISPLAY}
                        </div>
                      </td>
                      <td className={panelStyles.colFailChips}>
                        <div className={styles.telemetryChipGroup}>
                          {failCodeEntries.length > 0
                            ? failCodeEntries.map(([code, count]) => {
                                const label = `${code} ×${formatCompactNumber(count)}`;
                                return (
                                  <span key={code} className="status-pill is-warning" title={label}>
                                    {label}
                                  </span>
                                );
                              })
                            : UNAVAILABLE_COST_DISPLAY}
                        </div>
                      </td>
                      <td
                        className={`${styles.numericCell} ${panelStyles.colLatestTime}`}
                        title={fullTimeLabel}
                      >
                        {group.latest_timestamp_ms > 0
                          ? formatCompactDateTime(group.latest_timestamp_ms)
                          : UNAVAILABLE_COST_DISPLAY}
                      </td>
                      <td className={panelStyles.colSampleSummary}>
                        <span
                          className={panelStyles.summaryClamp}
                          title={group.sample_summary || ''}
                        >
                          {group.sample_summary || UNAVAILABLE_COST_DISPLAY}
                        </span>
                      </td>
                      <td className={panelStyles.colAction}>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={!canDrill}
                          aria-label={t('usage_analytics.view_monitoring_details')}
                          title={t('usage_analytics.view_monitoring_details')}
                          data-testid={`failure-group-drill-${idx}`}
                          onClick={() => {
                            if (canDrill && bounds) {
                              navigate(
                                buildMonitoringDetailUrl(
                                  { bucketMs: bounds.fromMs, bucketEndMs: bounds.toMs },
                                  drillFilters
                                )
                              );
                            }
                          }}
                        >
                          {t('usage_analytics.telemetry_drill_short')}
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {hasMoreFailureGroups ? (
            <div className={panelStyles.tableFooterToggle}>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                data-testid="failure-groups-expand-toggle"
                onClick={() => setExpanded((prev) => !prev)}
              >
                {expanded
                  ? t('usage_analytics.telemetry_table_show_less', { limit: DEFAULT_FAILURE_LIMIT })
                  : t('usage_analytics.telemetry_table_show_more', { total: failureGroups.length })}
              </Button>
            </div>
          ) : null}
        </>
      ) : null}
    </section>
  );
}
