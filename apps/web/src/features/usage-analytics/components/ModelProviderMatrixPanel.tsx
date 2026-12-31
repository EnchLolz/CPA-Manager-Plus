import { useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { IconArrowDownWideNarrow, IconArrowUpNarrowWide, IconEye } from '@/components/ui/icons';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import type {
  AnalyticsDistributionStats,
  AnalyticsTelemetryDimension,
  AnalyticsTelemetryDimensionRow,
} from '@/services/api/usageService';
import { formatCompactNumber, formatDurationMs, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import type { CubeEntityRankings } from '../model/cubePivot';
import {
  applyCredentialDrillFilters,
  buildMonitoringDetailUrl,
  canDrillToMonitoring,
  type MonitoringDetailUrlFilters,
} from '../model/drilldown';
import { resolveCredentialMetadata } from '../model/filters';
import type {
  UsageAnalyticsFiltersState,
  UsageAnalyticsRangeBounds,
  UsageCredentialDisplayContext,
} from '../model/types';
import type { EntityDrawerTarget } from './EntityDetailDrawer';
import styles from '../UsageAnalyticsPage.module.scss';
import panelStyles from './PerformancePanels.module.scss';
type MatrixTableMode = 'matrix' | 'dimension';
type MatrixSortKey = 'key' | 'calls' | 'success_rate' | 'ttft_p50' | 'latency_p50' | 'tps_p50';
const DEFAULT_MATRIX_LIMIT = 10;
export interface ModelProviderMatrixPanelProps {
  matrixRows: AnalyticsTelemetryDimensionRow[];
  dimensionRows: AnalyticsTelemetryDimensionRow[];
  dimension: AnalyticsTelemetryDimension;
  bounds: UsageAnalyticsRangeBounds | null;
  activeFilters: UsageAnalyticsFiltersState;
  credentialDisplayContext?: UsageCredentialDisplayContext;
  rankings?: CubeEntityRankings;
  onInspectEntity?: (target: EntityDrawerTarget) => void;
  drilldownsDisabled?: boolean;
}

const formatStatsPair = (
  stats: AnalyticsDistributionStats,
  formatter: (value: number) => string
): string => {
  if (stats.samples === 0 || stats.p50 === null || !Number.isFinite(stats.p50)) {
    return UNAVAILABLE_COST_DISPLAY;
  }
  const p50Text = formatter(stats.p50);
  const p95Text =
    stats.p95 !== null && Number.isFinite(stats.p95) ? formatter(stats.p95) : UNAVAILABLE_COST_DISPLAY;
  return `${p50Text} / ${p95Text}`;
};

const formatTpsValue = (value: number): string => `${value.toFixed(1)} tok/s`;

const readSortableMetric = (stats: AnalyticsDistributionStats): number | null =>
  stats.samples > 0 && stats.p50 !== null && Number.isFinite(stats.p50) ? stats.p50 : null;

export function ModelProviderMatrixPanel({
  matrixRows,
  dimensionRows,
  dimension,
  bounds,
  activeFilters,
  credentialDisplayContext,
  rankings,
  onInspectEntity,
  drilldownsDisabled = false,
}: ModelProviderMatrixPanelProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [tableMode, setTableMode] = useState<MatrixTableMode>('matrix');
  const [sortKey, setSortKey] = useState<MatrixSortKey>('calls');
  const [sortDesc, setSortDesc] = useState(true);
  const [multiOnlyOverride, setMultiOnlyOverride] = useState<boolean | null>(null);
  const [expanded, setExpanded] = useState(false);

  const modeTabs = useMemo<SegmentedTabItem<MatrixTableMode>[]>(
    () => [
      { id: 'matrix', label: t('usage_analytics.telemetry_matrix_tab_cross_provider') },
      { id: 'dimension', label: t('usage_analytics.telemetry_matrix_tab_dimension') },
    ],
    [t]
  );

  const { multiProviderModels, modelTotalCalls } = useMemo(() => {
    const providersByModel = new Map<string, Set<string>>();
    const totalsByModel = new Map<string, number>();
    for (const row of matrixRows) {
      const modelKey = row.key || '-';
      const providerKey = row.secondary_key || '-';
      let providers = providersByModel.get(modelKey);
      if (!providers) {
        providers = new Set<string>();
        providersByModel.set(modelKey, providers);
      }
      providers.add(providerKey);
      totalsByModel.set(modelKey, (totalsByModel.get(modelKey) ?? 0) + row.calls);
    }
    const multiSet = new Set<string>();
    for (const [modelKey, providers] of providersByModel.entries()) {
      if (providers.size >= 2) {
        multiSet.add(modelKey);
      }
    }
    return { multiProviderModels: multiSet, modelTotalCalls: totalsByModel };
  }, [matrixRows]);

  const hasMultiProviderModels = multiProviderModels.size > 0;
  const multiOnlyActive =
    tableMode === 'matrix' && hasMultiProviderModels ? (multiOnlyOverride ?? true) : false;

  const activeRows = useMemo(() => {
    if (tableMode !== 'matrix') return dimensionRows;
    if (!multiOnlyActive) return matrixRows;
    return matrixRows.filter((row) => multiProviderModels.has(row.key || '-'));
  }, [dimensionRows, matrixRows, multiOnlyActive, multiProviderModels, tableMode]);
  const sortedRows = useMemo(() => {
    const copy = [...activeRows];
    copy.sort((a, b) => {
      if (tableMode === 'matrix' && sortKey === 'calls') {
        const aModelTotal = modelTotalCalls.get(a.key || '-') ?? 0;
        const bModelTotal = modelTotalCalls.get(b.key || '-') ?? 0;
        if (aModelTotal !== bModelTotal) {
          return sortDesc ? bModelTotal - aModelTotal : aModelTotal - bModelTotal;
        }
        const modelCmp = (a.key || '').localeCompare(b.key || '');
        if (modelCmp !== 0) return modelCmp;
        return sortDesc ? b.calls - a.calls : a.calls - b.calls;
      }

      let cmp = 0;
      if (sortKey === 'key') {
        if (tableMode === 'matrix') {
          cmp = (a.key || '').localeCompare(b.key || '');
          if (cmp !== 0) return sortDesc ? -cmp : cmp;
          return b.calls - a.calls;
        }
        const aLabel = `${a.key} ${a.secondary_key ?? ''}`.trim();
        const bLabel = `${b.key} ${b.secondary_key ?? ''}`.trim();
        cmp = aLabel.localeCompare(bLabel);
      } else if (sortKey === 'calls') {
        cmp = a.calls - b.calls;
      } else if (sortKey === 'success_rate') {
        cmp = a.success_rate - b.success_rate;
      } else {
        const aMetric =
          sortKey === 'ttft_p50'
            ? readSortableMetric(a.ttft)
            : sortKey === 'latency_p50'
              ? readSortableMetric(a.latency)
              : readSortableMetric(a.tps);
        const bMetric =
          sortKey === 'ttft_p50'
            ? readSortableMetric(b.ttft)
            : sortKey === 'latency_p50'
              ? readSortableMetric(b.latency)
              : readSortableMetric(b.tps);
        if (aMetric === null && bMetric === null) return b.calls - a.calls;
        if (aMetric === null) return 1;
        if (bMetric === null) return -1;
        cmp = aMetric - bMetric;
      }
      if (cmp !== 0) return sortDesc ? -cmp : cmp;
      return b.calls - a.calls;
    });
    return copy;
  }, [activeRows, modelTotalCalls, sortDesc, sortKey, tableMode]);

  const visibleRows = useMemo(
    () => (expanded ? sortedRows : sortedRows.slice(0, DEFAULT_MATRIX_LIMIT)),
    [expanded, sortedRows]
  );
  const hasMoreRows = sortedRows.length > DEFAULT_MATRIX_LIMIT;


  const handleSort = (nextKey: MatrixSortKey) => {
    if (sortKey === nextKey) {
      setSortDesc((prev) => !prev);
    } else {
      setSortKey(nextKey);
      setSortDesc(nextKey !== 'key');
    }
  };

  const buildRowDrillFilters = (row: AnalyticsTelemetryDimensionRow): MonitoringDetailUrlFilters => {
    let next: MonitoringDetailUrlFilters = {
      model: activeFilters.model,
      provider: activeFilters.provider,
      apiKeyHash: activeFilters.apiKeyHash,
      apiKeyHashes: activeFilters.apiKeyHashes,
      apiKeyId: activeFilters.apiKeyId,
      authFile: activeFilters.authFile,
      status: activeFilters.status,
      searchQuery: activeFilters.searchQuery,
      minLatencyMs: activeFilters.minLatencyMs,
      cacheStatus: activeFilters.cacheStatus,
      clientCategory: activeFilters.clientCategory,
    };
    if (activeFilters.credential !== 'all') {
      next = applyCredentialDrillFilters(next, activeFilters.credential, credentialDisplayContext);
    }

    if (tableMode === 'matrix') {
      if (row.key && row.key !== '-') {
        next.model = row.key;
      }
      if (row.secondary_key && row.secondary_key !== '-') {
        next.provider = row.secondary_key;
      }
    } else if (dimension === 'model') {
      if (row.key && row.key !== '-') next.model = row.key;
    } else if (dimension === 'provider') {
      if (row.key && row.key !== '-') next.provider = row.key;
    } else if (dimension === 'credential') {
      if (row.key && row.key !== '-') {
        next = applyCredentialDrillFilters(next, row.key, credentialDisplayContext);
      }
    }
    return next;
  };

  const findInspectTarget = (row: AnalyticsTelemetryDimensionRow): EntityDrawerTarget | null => {
    if (!rankings || tableMode !== 'dimension') return null;
    const pool =
      dimension === 'model'
        ? rankings.models
        : dimension === 'provider'
          ? rankings.providers
          : rankings.credentials;
    const matched = pool.find(
      (candidate) =>
        candidate.rawKey === row.key ||
        candidate.filterValue === row.key ||
        candidate.label === row.key
    );
    return matched ? { kind: 'cube', row: matched } : null;
  };

  const renderSortIcon = (key: MatrixSortKey) => {
    if (sortKey !== key) return null;
    return sortDesc ? <IconArrowDownWideNarrow size={12} /> : <IconArrowUpNarrowWide size={12} />;
  };

  const dimensionHeading =
    tableMode === 'matrix'
      ? t('usage_analytics.col_model')
      : dimension === 'model'
        ? t('usage_analytics.col_model')
        : dimension === 'provider'
          ? t('usage_analytics.dimension_provider')
          : t('usage_analytics.dimension_credential');

  return (
    <section className={styles.panelCard} data-testid="model-provider-matrix-panel">
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h3 className={styles.panelTitle}>{t('usage_analytics.telemetry_matrix_title')}</h3>
          <p className={styles.panelSubtitle}>{t('usage_analytics.telemetry_matrix_subtitle')}</p>
        </div>
        <div className={panelStyles.matrixControlsRow}>
          {tableMode === 'matrix' && hasMultiProviderModels ? (
            <div className={panelStyles.matrixFilterToggleGroup}>
              <button
                type="button"
                className={['toggle-chip', multiOnlyActive ? 'is-active' : '']
                  .filter(Boolean)
                  .join(' ')}
                aria-pressed={multiOnlyActive}
                data-testid="matrix-multi-provider-toggle"
                onClick={() => setMultiOnlyOverride(!multiOnlyActive)}
              >
                {t('usage_analytics.telemetry_matrix_multi_only')}
              </button>
              <button
                type="button"
                className={['toggle-chip', !multiOnlyActive ? 'is-active' : '']
                  .filter(Boolean)
                  .join(' ')}
                aria-pressed={!multiOnlyActive}
                data-testid="matrix-show-all-toggle"
                onClick={() => setMultiOnlyOverride(false)}
              >
                {t('usage_analytics.telemetry_matrix_show_all_models', {
                  count: matrixRows.length,
                })}
              </button>
            </div>
          ) : null}
          <SegmentedTabs
            items={modeTabs}
            activeTab={tableMode}
            ariaLabel={t('usage_analytics.telemetry_matrix_title')}
            onChange={setTableMode}
            size="sm"
            variant="joined"
            responsiveFullWidth={false}
            roleMode="group"
            idBase="perf-matrix-mode"
          />
        </div>
      </div>

      {sortedRows.length === 0 ? (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.empty_title')}
          description={t('usage_analytics.telemetry_matrix_empty_description')}
        />
      ) : (
        <div className={styles.tableWrap}>
          <table className={styles.comparisonTable} data-testid="model-provider-matrix-table">
            <thead>
              <tr>
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'key' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('key')}
                  >
                    <span>{dimensionHeading}</span>
                    {renderSortIcon('key')}
                  </button>
                </th>
                {tableMode === 'matrix' ? <th>{t('usage_analytics.dimension_provider')}</th> : null}
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'calls' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('calls')}
                  >
                    <span>{t('usage_analytics.col_requests')}</span>
                    {renderSortIcon('calls')}
                  </button>
                </th>
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'success_rate' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('success_rate')}
                  >
                    <span>{t('usage_analytics.col_success_rate')}</span>
                    {renderSortIcon('success_rate')}
                  </button>
                </th>
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'ttft_p50' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('ttft_p50')}
                  >
                    <span>{t('usage_analytics.telemetry_col_ttft_p50_p95')}</span>
                    {renderSortIcon('ttft_p50')}
                  </button>
                </th>
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'latency_p50' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('latency_p50')}
                  >
                    <span>{t('usage_analytics.telemetry_col_latency_p50_p95')}</span>
                    {renderSortIcon('latency_p50')}
                  </button>
                </th>
                <th>
                  <button
                    type="button"
                    className={[
                      styles.sortHeaderButton,
                      sortKey === 'tps_p50' ? styles.sortHeaderActive : '',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                    onClick={() => handleSort('tps_p50')}
                  >
                    <span>{t('usage_analytics.telemetry_col_tps_p50_p95')}</span>
                    {renderSortIcon('tps_p50')}
                  </button>
                </th>
                <th>{t('usage_analytics.col_action')}</th>
              </tr>
            </thead>
            <tbody>
              {visibleRows.map((row, idx) => {
                const drillFilters = buildRowDrillFilters(row);
                const canDrill = Boolean(
                  !drilldownsDisabled &&
                    bounds &&
                    row.key &&
                    row.key !== '-' &&
                    canDrillToMonitoring(drillFilters)
                );
                const inspectTarget = onInspectEntity ? findInspectTarget(row) : null;
                const displayKey =
                  tableMode === 'dimension' && dimension === 'credential'
                    ? resolveCredentialMetadata(row.key, credentialDisplayContext).label
                    : row.key || UNAVAILABLE_COST_DISPLAY;
                const prevRow = idx > 0 ? visibleRows[idx - 1] : null;
                const isGroupBoundary =
                  tableMode === 'matrix' && prevRow !== null && prevRow.key !== row.key;
                const isGroupContinuation =
                  tableMode === 'matrix' && prevRow !== null && prevRow.key === row.key;
                const successRateClass =
                  row.calls <= 0
                    ? undefined
                    : row.success_rate < 80
                      ? panelStyles.successRateDanger
                      : row.success_rate < 95
                        ? panelStyles.successRateWarning
                        : panelStyles.successRateGood;
                const rowClassName = [
                  canDrill ? styles.comparisonRow : '',
                  isGroupBoundary ? panelStyles.matrixGroupBoundary : '',
                ]
                  .filter(Boolean)
                  .join(' ');

                return (
                  <tr
                    key={`${row.key}-${row.secondary_key ?? ''}-${idx}`}
                    className={rowClassName || undefined}
                    data-testid={`matrix-row-${idx}`}
                    onClick={
                      canDrill && bounds
                        ? () =>
                            navigate(
                              buildMonitoringDetailUrl(
                                { bucketMs: bounds.fromMs, bucketEndMs: bounds.toMs },
                                drillFilters
                              )
                            )
                        : undefined
                    }
                  >
                    <td>
                      <div className={styles.telemetryCellPrimary}>
                        <strong
                          className={
                            isGroupContinuation ? panelStyles.matrixModelContinued : undefined
                          }
                          title={displayKey}
                        >
                          {displayKey}
                        </strong>
                        {tableMode === 'dimension' && row.secondary_key ? (
                          <span className={styles.telemetrySubMeta}>{row.secondary_key}</span>
                        ) : null}
                      </div>
                    </td>
                    {tableMode === 'matrix' ? (
                      <td title={row.secondary_key || undefined}>
                        {row.secondary_key || UNAVAILABLE_COST_DISPLAY}
                      </td>
                    ) : null}
                    <td className={styles.numericCell}>{formatCompactNumber(row.calls)}</td>
                    <td
                      className={[styles.numericCell, successRateClass].filter(Boolean).join(' ')}
                      data-testid={`matrix-success-rate-${idx}`}
                    >
                      {row.calls > 0 ? `${row.success_rate.toFixed(1)}%` : UNAVAILABLE_COST_DISPLAY}
                    </td>
                    <td className={styles.numericCell}>
                      <div className={styles.telemetryCellStack}>
                        <span>{formatStatsPair(row.ttft, formatDurationMs)}</span>
                        <small className={styles.telemetrySubMeta}>
                          {t('usage_analytics.telemetry_samples_inline', {
                            count: formatCompactNumber(row.ttft.samples),
                          })}
                        </small>
                      </div>
                    </td>
                    <td className={styles.numericCell}>
                      <div className={styles.telemetryCellStack}>
                        <span>{formatStatsPair(row.latency, formatDurationMs)}</span>
                        <small className={styles.telemetrySubMeta}>
                          {t('usage_analytics.telemetry_samples_inline', {
                            count: formatCompactNumber(row.latency.samples),
                          })}
                        </small>
                      </div>
                    </td>
                    <td className={styles.numericCell}>
                      <div className={styles.telemetryCellStack}>
                        <span>{formatStatsPair(row.tps, formatTpsValue)}</span>
                        <small className={styles.telemetrySubMeta}>
                          {t('usage_analytics.telemetry_samples_inline', {
                            count: formatCompactNumber(row.tps.samples),
                          })}
                        </small>
                      </div>
                    </td>
                    <td className={panelStyles.colAction}>
                      <div className={styles.telemetryRowActions}>
                        {inspectTarget && onInspectEntity ? (
                          <button
                            type="button"
                            className={styles.inlineIconButton}
                            disabled={drilldownsDisabled}
                            title={t('usage_analytics.inspect_entity')}
                            aria-label={t('usage_analytics.inspect_entity')}
                            onClick={(event) => {
                              event.stopPropagation();
                              if (!drilldownsDisabled) {
                                onInspectEntity(inspectTarget);
                              }
                            }}
                          >
                            <IconEye size={14} />
                          </button>
                        ) : null}
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={!canDrill}
                          aria-label={t('usage_analytics.view_monitoring_details')}
                          title={t('usage_analytics.view_monitoring_details')}
                          data-testid={`matrix-drill-btn-${idx}`}
                          onClick={(event) => {
                            event.stopPropagation();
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
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {hasMoreRows ? (
            <div className={panelStyles.tableFooterToggle}>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                data-testid="matrix-expand-toggle"
                onClick={() => setExpanded((prev) => !prev)}
              >
                {expanded
                  ? t('usage_analytics.telemetry_table_show_less', { limit: DEFAULT_MATRIX_LIMIT })
                  : t('usage_analytics.telemetry_table_show_more', { total: sortedRows.length })}
              </Button>
            </div>
          ) : null}
        </div>
      )}
    </section>
  );
}
