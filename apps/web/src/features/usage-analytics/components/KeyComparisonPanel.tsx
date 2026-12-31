import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { ComposeOption, ECElementEvent } from 'echarts/core';
import type { BarSeriesOption } from 'echarts/charts';
import type {
  GridComponentOption,
  LegendComponentOption,
  TooltipComponentOption,
} from 'echarts/components';
import { EChartsView } from '@/components/charts/EChartsView';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { Select, type SelectOption } from '@/components/ui/Select';
import { IconCheck, IconCopy, IconSearch } from '@/components/ui/icons';
import { copyToClipboard } from '@/utils/clipboard';
import {
  UNAVAILABLE_COST_DISPLAY,
  formatCompactNumber,
  formatDurationMs,
  formatUsd,
} from '@/utils/usage';
import {
  escapeHtml,
  getTooltipOption,
  tooltipHtml,
  tooltipRowHtml,
  useUsageChartTheme,
} from '../charts/chartTheme';
import {
  formatUsageUsd,
  type CubeEntityRow,
  type KeyModelCompositionResult,
} from '../model/cubePivot';
import { maskApiKeyHash } from '../model/filters';
import type { UsageKeyComparisonView } from '../model/urlState';
import styles from '../UsageAnalyticsPage.module.scss';

type StackedBarOption = ComposeOption<
  BarSeriesOption | GridComponentOption | TooltipComponentOption | LegendComponentOption
>;

export interface KeyComparisonPanelProps {
  apiKeyRows: CubeEntityRow[];
  composition: KeyModelCompositionResult;
  activeApiKeyHash: string;
  activeModel: string;
  apiKeyKeyword: string;
  onApiKeyKeywordChange: (keyword: string) => void;
  viewMode: UsageKeyComparisonView;
  onViewModeChange: (view: UsageKeyComparisonView) => void;
  pricingUnavailable: boolean;
  isFocused?: boolean;
  onToggleApiKey: (hash: string) => void;
  onSelectKeyModelPair: (apiKeyHash: string, model: string) => void;
  onInspectApiKey: (row: CubeEntityRow) => void;
}

type SortKey =
  | 'calls'
  | 'totalTokens'
  | 'costUsd'
  | 'costPerCall'
  | 'cacheHitRate'
  | 'reasoningShare'
  | 'avgTtftMs'
  | 'avgLatencyMs'
  | 'successRate'
  | 'share';

function MiniSparkline({ points, label }: { points: number[]; label: string }) {
  if (points.length === 0) {
    return <span className={styles.sparklineEmpty}>-</span>;
  }
  const max = Math.max(...points, 0);
  const pathPoints =
    points.length === 1
      ? `2,${max > 0 ? 10 : 17} 70,${max > 0 ? 10 : 17}`
      : points
          .map((val, idx) => {
            const x = 2 + (idx / (points.length - 1)) * 68;
            const norm = max > 0 ? val / max : 0;
            const y = 18 - norm * 14;
            return `${x.toFixed(1)},${y.toFixed(1)}`;
          })
          .join(' ');

  return (
    <svg
      className={styles.miniSparkline}
      viewBox="0 0 72 20"
      width={72}
      height={20}
      role="img"
      aria-label={label}
    >
      <polyline
        fill="none"
        stroke="var(--data-blue-base)"
        strokeWidth={1.6}
        strokeLinecap="round"
        strokeLinejoin="round"
        points={pathPoints}
      />
    </svg>
  );
}

export function KeyComparisonPanel({
  apiKeyRows,
  composition,
  activeApiKeyHash,
  activeModel,
  apiKeyKeyword,
  onApiKeyKeywordChange,
  viewMode,
  onViewModeChange,
  pricingUnavailable,
  isFocused = false,
  onToggleApiKey,
  onSelectKeyModelPair,
  onInspectApiKey,
}: KeyComparisonPanelProps) {
  const { t } = useTranslation();
  const chartTheme = useUsageChartTheme();
  const [sortKey, setSortKey] = useState<SortKey>(pricingUnavailable ? 'calls' : 'costUsd');
  const [sortDir, setSortDir] = useState<'desc' | 'asc'>('desc');
  const effectiveSortKey: SortKey =
    pricingUnavailable && (sortKey === 'costUsd' || sortKey === 'costPerCall') ? 'calls' : sortKey;
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [compositionScale, setCompositionScale] = useState<'absolute' | 'percent'>('absolute');

  const [keyboardKeyHash, setKeyboardKeyHash] = useState('');
  const [keyboardModel, setKeyboardModel] = useState('');
  const viewItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageKeyComparisonView>>>(
    () => [
      { id: 'table', label: t('usage_analytics.key_view_table') },
      { id: 'chart', label: t('usage_analytics.key_view_chart') },
      { id: 'matrix', label: t('usage_analytics.key_view_matrix') },
    ],
    [t]
  );

  const scaleItems = useMemo<ReadonlyArray<SegmentedTabItem<'absolute' | 'percent'>>>(
    () => [
      { id: 'absolute', label: t('usage_analytics.composition_scale_absolute') },
      { id: 'percent', label: t('usage_analytics.composition_scale_percent') },
    ],
    [t]
  );
  const filteredAndSortedRows = useMemo(() => {
    const keyword = apiKeyKeyword.trim().toLowerCase();
    const filtered = keyword
      ? apiKeyRows.filter((row) => {
          const masked = maskApiKeyHash(row.rawKey).toLowerCase();
          return (
            row.label.toLowerCase().includes(keyword) ||
            masked.includes(keyword) ||
            row.rawKey.toLowerCase().includes(keyword)
          );
        })
      : apiKeyRows;

    const getSortVal = (row: CubeEntityRow): number | null => {
      switch (effectiveSortKey) {
        case 'calls':
          return row.calls;
        case 'totalTokens':
          return row.totalTokens;
        case 'costUsd':
          return row.costUsd;
        case 'costPerCall':
          return row.costPerCall;
        case 'cacheHitRate':
          return row.cacheHitRate;
        case 'reasoningShare':
          return row.reasoningShare;
        case 'avgTtftMs':
          return row.avgTtftMs;
        case 'avgLatencyMs':
          return row.avgLatencyMs;
        case 'successRate':
          return row.successRate;
        case 'share':
          return row.share;
      }
    };

    return [...filtered].sort((left, right) => {
      const leftVal = getSortVal(left);
      const rightVal = getSortVal(right);
      const leftMissing = leftVal === null || !Number.isFinite(leftVal);
      const rightMissing = rightVal === null || !Number.isFinite(rightVal);
      if (leftMissing && rightMissing) return left.label.localeCompare(right.label);
      if (leftMissing) return 1;
      if (rightMissing) return -1;
      const diff = rightVal - leftVal;
      const signed = sortDir === 'desc' ? diff : -diff;
      return signed !== 0 ? signed : left.label.localeCompare(right.label);
    });
  }, [apiKeyKeyword, apiKeyRows, effectiveSortKey, sortDir]);

  const toggleSort = (nextKey: SortKey) => {
    if (effectiveSortKey === nextKey) {
      setSortDir((prev) => (prev === 'desc' ? 'asc' : 'desc'));
    } else {
      setSortKey(nextKey);
      setSortDir('desc');
    }
  };

  const handleCopy = async (row: CubeEntityRow) => {
    if (!row.apiKeyCopyValue) return;
    try {
      const copied = await copyToClipboard(row.apiKeyCopyValue);
      if (!copied) return;
      setCopiedId(row.id);
      if (typeof window !== 'undefined') {
        window.setTimeout(() => {
          setCopiedId((curr) => (curr === row.id ? null : curr));
        }, 1600);
      }
    } catch {
      // Ignore clipboard failures in restricted environments.
    }
  };

  const hasCost = useMemo(
    () => !pricingUnavailable && composition.keys.some((k) => k.pricedCalls > 0),
    [composition.keys, pricingUnavailable]
  );
  const matrixHeatUsesCost = useMemo(
    () =>
      hasCost &&
      composition.keys.some((keyRow) =>
        composition.models.some(
          (modelCol) => (composition.cells[keyRow.keyId]?.[modelCol.modelId]?.costUsd ?? 0) > 0
        )
      ),
    [composition.cells, composition.keys, composition.models, hasCost]
  );
  const selectableKeyOptions = useMemo<SelectOption[]>(
    () =>
      composition.keys
        .filter((k) => !k.isOther && Boolean(k.filterValue))
        .map((k) => ({ value: k.filterValue, label: k.label })),
    [composition.keys]
  );
  const selectableModelOptions = useMemo<SelectOption[]>(
    () =>
      composition.models
        .filter((m) => !m.isOther && Boolean(m.filterValue))
        .map((m) => ({ value: m.filterValue, label: m.label })),
    [composition.models]
  );
  const effectiveKeyboardKey = selectableKeyOptions.some((o) => o.value === keyboardKeyHash)
    ? keyboardKeyHash
    : (selectableKeyOptions.find(
        (o) => o.value.toLowerCase() === activeApiKeyHash.toLowerCase()
      )?.value ??
        selectableKeyOptions[0]?.value ??
        '');
  const effectiveKeyboardModel = selectableModelOptions.some((o) => o.value === keyboardModel)
    ? keyboardModel
    : (selectableModelOptions.find((o) => o.value === activeModel)?.value ??
        selectableModelOptions[0]?.value ??
        '');
  const isKeyboardPairSelected =
    Boolean(effectiveKeyboardKey && effectiveKeyboardModel) &&
    activeApiKeyHash.toLowerCase() === effectiveKeyboardKey.toLowerCase() &&
    activeModel === effectiveKeyboardModel;

  const chartOption = useMemo<StackedBarOption>(() => {
    const palette = [
      chartTheme.metricColors.requestCount,
      chartTheme.metricColors.totalTokens,
      chartTheme.metricColors.estimatedCost,
      chartTheme.healthColors.success,
      chartTheme.metricColors.cachedTokens,
      chartTheme.categoryPalette[3],
      chartTheme.surface.axisLabel,
    ];
    const keyLabels = composition.keys.map((k) => k.label);
    const keyTotals = composition.keys.map((_, keyIdx) =>
      composition.series.reduce((sum, s) => sum + Math.max(0, s.values[keyIdx] ?? 0), 0)
    );
    const isPercent = compositionScale === 'percent';

    return {
      animationDuration: 240,
      grid: { top: 36, right: 36, bottom: 20, left: 16, containLabel: true },
      legend: {
        top: 0,
        type: 'scroll',
        textStyle: { color: chartTheme.surface.axisLabel, fontSize: 12 },
      },
      tooltip: {
        ...getTooltipOption(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const list = Array.isArray(params) ? params : params ? [params] : [];
          if (list.length === 0) return '';
          const first = list[0] as { axisValueLabel?: string; dataIndex?: number };
          const keyIdx = typeof first.dataIndex === 'number' ? first.dataIndex : -1;
          const keyRow = keyIdx >= 0 ? composition.keys[keyIdx] : undefined;
          const rows = list
            .map((raw) => {
              const item = raw as { seriesName?: string; value?: number; seriesIndex?: number };
              const val = typeof item.value === 'number' ? item.value : 0;
              const seriesIdx = typeof item.seriesIndex === 'number' ? item.seriesIndex : -1;
              const rawVal =
                seriesIdx >= 0 && keyIdx >= 0
                  ? (composition.series[seriesIdx]?.values[keyIdx] ?? 0)
                  : val;
              const modelCol = seriesIdx >= 0 ? composition.models[seriesIdx] : undefined;
              const cell =
                keyRow && modelCol
                  ? composition.cells[keyRow.keyId]?.[modelCol.modelId]
                  : undefined;
              const cellUnpriced =
                hasCost && Boolean(cell && cell.calls > 0 && cell.pricedCalls === 0);
              if (rawVal <= 0 && !cellUnpriced) return '';
              const formattedValue = cellUnpriced
                ? UNAVAILABLE_COST_DISPLAY
                : isPercent
                  ? `${hasCost ? formatUsageUsd(rawVal) : formatCompactNumber(rawVal)} (${val.toFixed(1)}%)`
                  : hasCost
                    ? formatUsageUsd(rawVal)
                    : formatCompactNumber(rawVal);
              return tooltipRowHtml(
                chartTheme,
                escapeHtml(item.seriesName ?? ''),
                escapeHtml(formattedValue)
              );
            })
            .filter(Boolean)
            .join('');
          return tooltipHtml(chartTheme, rows, escapeHtml(first.axisValueLabel ?? ''));
        },
      },
      xAxis: {
        type: 'value',
        ...(isPercent ? { max: 100 } : {}),
        splitLine: { lineStyle: { color: chartTheme.surface.splitLine } },
        axisLabel: {
          color: chartTheme.surface.axisLabel,
          fontSize: 11,
          formatter: (val: number) =>
            isPercent
              ? `${Math.round(val)}%`
              : hasCost
                ? formatUsd(val)
                : formatCompactNumber(val),
        },
      },
      yAxis: {
        type: 'category',
        inverse: true,
        data: keyLabels,
        axisLine: { lineStyle: { color: chartTheme.surface.axisLine } },
        axisLabel: { color: chartTheme.surface.axisLabel, fontSize: 11 },
      },
      series: composition.series.map((s, idx) => ({
        name: s.label,
        type: 'bar',
        stack: 'models',
        barMaxWidth: 24,
        data: isPercent
          ? s.values.map((val, keyIdx) => {
              const total = keyTotals[keyIdx] ?? 0;
              return total > 0 ? (Math.max(0, val) / total) * 100 : 0;
            })
          : s.values,
        itemStyle: {
          color: s.isOther
            ? chartTheme.surface.axisLabel
            : palette[idx % Math.max(1, palette.length - 1)],
        },
      })),
    };
  }, [chartTheme, composition, compositionScale, hasCost]);

  const handleChartClick = useMemo(
    () => (event: ECElementEvent) => {
      const keyIdx = typeof event.dataIndex === 'number' ? event.dataIndex : -1;
      const modelIdx = typeof event.seriesIndex === 'number' ? event.seriesIndex : -1;
      const keyRow = composition.keys[keyIdx];
      const modelCol = composition.models[modelIdx];
      if (!keyRow || !modelCol || modelCol.isOther) return;
      if (!keyRow.filterValue || !modelCol.filterValue) return;
      onSelectKeyModelPair(keyRow.filterValue, modelCol.filterValue);
    },
    [composition.keys, composition.models, onSelectKeyModelPair]
  );

  const renderSortHeader = (key: SortKey, label: string) => {
    const active = effectiveSortKey === key;
    return (
      <button
        type="button"
        className={[styles.sortHeaderButton, active ? styles.sortHeaderActive : '']
          .filter(Boolean)
          .join(' ')}
        onClick={() => toggleSort(key)}
      >
        <span>{label}</span>
        {active ? (
          <span aria-hidden="true">{sortDir === 'desc' ? '↓' : '↑'}</span>
        ) : null}
      </button>
    );
  };

  return (
    <section
      className={[styles.panelCard, isFocused ? styles.panelCardFocused : '']
        .filter(Boolean)
        .join(' ')}
      data-testid="key-comparison-panel"
      data-focused={isFocused ? 'true' : undefined}
    >
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h2 className={styles.panelTitle}>{t('usage_analytics.key_comparison_title')}</h2>
          <p className={styles.panelSubtitle}>{t('usage_analytics.key_comparison_subtitle')}</p>
        </div>
        <div className={styles.keyPanelActions}>
          {viewMode === 'table' ? (
            <div className={styles.keySearchWrap}>
              <Input
                value={apiKeyKeyword}
                onChange={(event) => onApiKeyKeywordChange(event.target.value)}
                placeholder={t('usage_analytics.api_key_search_placeholder')}
                aria-label={t('usage_analytics.api_key_search_placeholder')}
                className={styles.scopeSearchInput}
                rightElement={<IconSearch size={14} className={styles.searchIcon} />}
              />
            </div>
          ) : null}
          {viewMode === 'chart' ? (
            <SegmentedTabs
              ariaLabel={t('usage_analytics.key_view_chart')}
              items={scaleItems}
              activeTab={compositionScale}
              onChange={setCompositionScale}
              variant="joined"
              roleMode="group"
              size="sm"
              responsiveFullWidth={false}
            />
          ) : null}
          <SegmentedTabs
            ariaLabel={t('usage_analytics.key_view_aria_label')}
            items={viewItems}
            activeTab={viewMode}
            onChange={onViewModeChange}
            variant="joined"
            roleMode="group"
            size="sm"
            responsiveFullWidth={false}
          />
        </div>
      </div>

      {viewMode === 'table' ? (
        filteredAndSortedRows.length === 0 ? (
          <EmptyState
            variant="canvas"
            title={t('usage_analytics.empty_title')}
            description={t('usage_analytics.empty_description')}
          />
        ) : (
          <div className={styles.tableWrap}>
            <table className={styles.comparisonTable} data-testid="key-comparison-table">
              <thead>
                <tr>
                  <th>{t('usage_analytics.col_api_key')}</th>
                  <th>{t('usage_analytics.col_trend')}</th>
                  <th>{renderSortHeader('calls', t('usage_analytics.col_requests'))}</th>
                  <th>{renderSortHeader('totalTokens', t('usage_analytics.col_tokens'))}</th>
                  <th>{renderSortHeader('costUsd', t('usage_analytics.col_cost'))}</th>
                  <th>{renderSortHeader('costPerCall', t('usage_analytics.col_cost_per_call'))}</th>
                  <th>{renderSortHeader('cacheHitRate', t('usage_analytics.col_cache_hit'))}</th>
                  <th>{renderSortHeader('reasoningShare', t('usage_analytics.col_reasoning_share'))}</th>
                  <th>{renderSortHeader('avgTtftMs', t('usage_analytics.col_avg_ttft'))}</th>
                  <th>{renderSortHeader('avgLatencyMs', t('usage_analytics.col_avg_latency'))}</th>
                  <th>{renderSortHeader('successRate', t('usage_analytics.col_success_rate'))}</th>
                  <th>{renderSortHeader('share', t('usage_analytics.col_share'))}</th>
                  <th>{t('usage_analytics.col_action')}</th>
                </tr>
              </thead>
              <tbody>
                {filteredAndSortedRows.map((row) => {
                  const isFilteredKey =
                    Boolean(row.filterValue) &&
                    activeApiKeyHash.toLowerCase() === row.filterValue.toLowerCase();
                  const masked = maskApiKeyHash(row.rawKey);
                  return (
                    <tr
                      key={row.id}
                      className={[
                        styles.comparisonRow,
                        isFilteredKey ? styles.comparisonRowActive : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                      onClick={() => onInspectApiKey(row)}
                    >
                      <td>
                        <div className={styles.keyIdentityCell}>
                          <span className={styles.keyPrimaryLabel}>{row.label}</span>
                          {masked !== '-' && masked !== row.label ? (
                            <span className={styles.keyMaskedSub}>{masked}</span>
                          ) : null}
                          {row.apiKeyCopyValue ? (
                            <button
                              type="button"
                              className={styles.inlineIconButton}
                              aria-label={t('usage_analytics.copy_api_key')}
                              title={t('usage_analytics.copy_api_key')}
                              onClick={(event) => {
                                event.stopPropagation();
                                void handleCopy(row);
                              }}
                            >
                              {copiedId === row.id ? (
                                <IconCheck size={12} />
                              ) : (
                                <IconCopy size={12} />
                              )}
                            </button>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <MiniSparkline points={row.sparkline} label={row.label} />
                      </td>
                      <td className={styles.numericCell}>{formatCompactNumber(row.calls)}</td>
                      <td className={styles.numericCell}>
                        {formatCompactNumber(row.totalTokens)}
                      </td>
                      <td className={styles.numericCell}>
                        {pricingUnavailable || row.costUsd === null
                          ? UNAVAILABLE_COST_DISPLAY
                          : formatUsageUsd(row.costUsd)}
                      </td>
                      <td className={styles.numericCell}>
                        {pricingUnavailable || row.costPerCall === null
                          ? UNAVAILABLE_COST_DISPLAY
                          : formatUsageUsd(row.costPerCall, { unitPrice: true })}
                      </td>
                      <td className={styles.numericCell}>
                        {(row.cacheHitRate * 100).toFixed(1)}%
                      </td>
                      <td className={styles.numericCell}>
                        {(row.reasoningShare * 100).toFixed(1)}%
                      </td>
                      <td className={styles.numericCell}>
                        {row.avgTtftMs === null
                          ? UNAVAILABLE_COST_DISPLAY
                          : formatDurationMs(row.avgTtftMs)}
                      </td>
                      <td className={styles.numericCell}>
                        {row.avgLatencyMs === null
                          ? UNAVAILABLE_COST_DISPLAY
                          : formatDurationMs(row.avgLatencyMs)}
                      </td>
                      <td
                        className={[
                          styles.numericCell,
                          row.successRate < 0.8
                            ? styles.rateDanger
                            : row.successRate < 0.95
                              ? styles.rateWarning
                              : styles.rateGood,
                        ].join(' ')}
                      >
                        {(row.successRate * 100).toFixed(1)}%
                      </td>
                      <td className={styles.numericCell}>{(row.share * 100).toFixed(1)}%</td>
                      <td>
                        <div className={styles.keyActionGroup}>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            disabled={!row.filterValue}
                            aria-pressed={isFilteredKey}
                            onClick={(event) => {
                              event.stopPropagation();
                              if (row.filterValue) onToggleApiKey(row.filterValue);
                            }}
                          >
                            {isFilteredKey
                              ? t('usage_analytics.clear_filter')
                              : t('usage_analytics.filter_this_key')}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            onClick={(event) => {
                              event.stopPropagation();
                              onInspectApiKey(row);
                            }}
                          >
                            {t('usage_analytics.key_action_inspect')}
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )
      ) : viewMode === 'chart' ? (
        composition.keys.length === 0 ? (
          <EmptyState
            variant="canvas"
            title={t('usage_analytics.empty_title')}
            description={t('usage_analytics.empty_description')}
          />
        ) : (
          <div className={styles.chartWrap} data-testid="key-model-chart">
            <EChartsView
              option={chartOption}
              ariaLabel={t('usage_analytics.key_comparison_title')}
              onClick={handleChartClick}
              style={{ width: '100%', height: `${Math.max(240, composition.keys.length * 38 + 70)}px` }}
            />
            {selectableKeyOptions.length > 0 && selectableModelOptions.length > 0 ? (
              <div
                className={styles.matrixKeyboardBar}
                data-testid="key-model-chart-keyboard-controls"
              >
                <Select
                  size="sm"
                  value={effectiveKeyboardKey}
                  options={selectableKeyOptions}
                  onChange={setKeyboardKeyHash}
                  ariaLabel={t('usage_analytics.col_api_key')}
                />
                <Select
                  size="sm"
                  value={effectiveKeyboardModel}
                  options={selectableModelOptions}
                  onChange={setKeyboardModel}
                  ariaLabel={t('usage_analytics.col_model')}
                />
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  aria-pressed={isKeyboardPairSelected}
                  onClick={() => {
                    if (effectiveKeyboardKey && effectiveKeyboardModel) {
                      onSelectKeyModelPair(effectiveKeyboardKey, effectiveKeyboardModel);
                    }
                  }}
                >
                  {isKeyboardPairSelected
                    ? t('usage_analytics.clear_filter')
                    : t('usage_analytics.filter_this_key')}
                </Button>
              </div>
            ) : null}
          </div>
        )
      ) : composition.keys.length === 0 ? (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.empty_title')}
          description={t('usage_analytics.empty_description')}
        />
      ) : (
        <div className={styles.tableWrap}>
          <p className={styles.matrixBasisNote} data-testid="key-model-matrix-basis-note">
            {matrixHeatUsesCost
              ? t('usage_analytics.key_matrix_basis_cost')
              : t('usage_analytics.key_matrix_basis_calls')}
          </p>
          <table className={styles.matrixTable} data-testid="key-model-matrix">
            <thead>
              <tr>
                <th>{t('usage_analytics.col_api_key')}</th>
                {composition.models.map((modelCol) => (
                  <th key={modelCol.modelId}>{modelCol.label}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {composition.keys.map((keyRow) => (
                <tr key={keyRow.keyId}>
                  <th scope="row" className={styles.matrixRowHeader}>
                    {keyRow.label}
                  </th>
                  {composition.models.map((modelCol) => {
                    const cell = composition.cells[keyRow.keyId]?.[modelCol.modelId];
                    const clickable =
                      Boolean(cell && cell.calls > 0) &&
                      !modelCol.isOther &&
                      Boolean(keyRow.filterValue && modelCol.filterValue);
                    const isPairSelected =
                      clickable &&
                      activeApiKeyHash.toLowerCase() === keyRow.filterValue.toLowerCase() &&
                      activeModel === modelCol.filterValue;
                    const heatIntensity = Math.min(1, Math.max(0, cell?.heatIntensity ?? 0));
                    const heatPct = Math.round(4 + heatIntensity * 18);
                    const displaySharePct =
                      cell && (cell.displaySharePct ?? cell.shareOfKey * 100);
                    return (
                      <td
                        key={modelCol.modelId}
                        className={[
                          styles.matrixCell,
                          isPairSelected ? styles.matrixCellActive : '',
                        ]
                          .filter(Boolean)
                          .join(' ')}
                      >
                        {cell && cell.calls > 0 ? (
                          <button
                            type="button"
                            className={styles.matrixCellButton}
                            style={{
                              background: `color-mix(in srgb, var(--primary-color) ${heatPct}%, transparent)`,
                            }}
                            disabled={!clickable}
                            aria-pressed={isPairSelected}
                            onClick={() => {
                              if (clickable) {
                                onSelectKeyModelPair(keyRow.filterValue, modelCol.filterValue);
                              }
                            }}
                          >
                            <strong>
                              {hasCost
                                ? cell.pricedCalls === 0 || cell.costUsd === null
                                  ? UNAVAILABLE_COST_DISPLAY
                                  : formatUsageUsd(cell.costUsd)
                                : formatCompactNumber(cell.totalTokens)}
                            </strong>
                            <span>
                              {formatCompactNumber(cell.calls)} · {(displaySharePct ?? 0).toFixed(0)}%
                            </span>
                          </button>
                        ) : (
                          <span className={styles.matrixCellEmpty}>{UNAVAILABLE_COST_DISPLAY}</span>
                        )}
                      </td>
                    );
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
