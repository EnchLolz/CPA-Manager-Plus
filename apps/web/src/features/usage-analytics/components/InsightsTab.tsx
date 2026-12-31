import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ChartCardSkeleton,
  MetricSummaryGridSkeleton,
  WorkspaceTableSkeleton,
} from '@/components/ui/Skeleton';
import type { AnalyticsClientCategoryRow } from '@/services/api/usageService';
import { CubeTrendChart } from '../charts/CubeTrendChart';
import { SankeyFlowChart } from '../charts/SankeyFlowChart';
import type { UseUsageAnalyticsReturn } from '../hooks/useUsageAnalytics';
import type { CubeEntityRow, SankeyFlowNode } from '../model/cubePivot';
import type { EntityDrawerTarget } from './EntityDetailDrawer';
import { EntityRankingGrid } from './EntityRankingGrid';
import { HeadlineMetricTiles } from './HeadlineMetricTiles';
import { KeyComparisonPanel } from './KeyComparisonPanel';
import { TokenAnatomyStrip } from './TokenAnatomyStrip';
import styles from '../UsageAnalyticsPage.module.scss';

export interface InsightsTabProps {
  usage: UseUsageAnalyticsReturn;
  onInspectEntity: (target: EntityDrawerTarget) => void;
}

export function InsightsTab({ usage, onInspectEntity }: InsightsTabProps) {
  const { t } = useTranslation();
  const handleSelectKeyModelPair = useCallback(
    (apiKeyHash: string, model: string) => {
      const samePair =
        (usage.filters.apiKeyHashes?.length ?? 0) <= 1 &&
        usage.filters.apiKeyHash.toLowerCase() === apiKeyHash.toLowerCase() &&
        usage.filters.model === model;
      if (samePair) {
        usage.setFilters({ apiKeyHash: 'all', model: 'all' });
      } else {
        usage.setFilters({ apiKeyHash, model });
      }
    },
    [usage]
  );

  const handleSankeyNodeClick = useCallback(
    (node: SankeyFlowNode) => {
      if (node.isOther || !node.filterValue) return;
      if (node.dimension === 'apiKey') {
        usage.toggleFilterDimension('apiKeyHash', node.filterValue);
      } else if (node.dimension === 'model') {
        usage.toggleFilterDimension('model', node.filterValue);
      } else {
        usage.toggleFilterDimension('provider', node.filterValue);
      }
    },
    [usage]
  );

  const handleInspectCubeEntity = useCallback(
    (row: CubeEntityRow) => {
      onInspectEntity({ kind: 'cube', row });
    },
    [onInspectEntity]
  );

  const handleInspectClientCategory = useCallback(
    (row: AnalyticsClientCategoryRow) => {
      onInspectEntity({
        kind: 'client',
        row,
        coverage: usage.clientsData?.coverage ?? null,
      });
    },
    [onInspectEntity, usage.clientsData?.coverage]
  );

  const isInitialLoading = Boolean(
    usage.loading && !usage.cube && !usage.error && !usage.isTransitioning
  );

  if (isInitialLoading) {
    const loadingLabel = t('common.loading');
    return (
      <div className={styles.tabContent} data-testid="insights-tab">
        <MetricSummaryGridSkeleton
          count={4}
          columns={4}
          label={loadingLabel}
          testId="insights-kpi-skeleton"
        />
        <ChartCardSkeleton
          height={320}
          label={loadingLabel}
          testId="insights-trend-skeleton"
        />
        <div className={styles.entityRankingGrid} data-testid="insights-ranking-skeleton">
          {Array.from({ length: 4 }, (_, index) => (
            <ChartCardSkeleton
              key={index}
              variant="list"
              lines={5}
              label={loadingLabel}
            />
          ))}
        </div>
        <WorkspaceTableSkeleton
          rows={5}
          columns={5}
          label={loadingLabel}
          testId="insights-table-skeleton"
        />
      </div>
    );
  }

  return (
    <div className={styles.tabContent} data-testid="insights-tab">
      <HeadlineMetricTiles
        metrics={usage.headlineMetrics}
        activeMetric={usage.effectiveMetric}
        onSelectMetric={usage.setMetric}
        compareEnabled={usage.compare}
        compareMode={usage.cubeCompareMode}
        isFiltered={usage.isCubeDimensionFiltered}
      />

      <CubeTrendChart
        trend={usage.trendSeries}
        groupBy={usage.groupBy}
        onGroupByChange={usage.setGroupBy}
        compareEnabled={usage.compare}
        pricingUnavailable={usage.pricingUnavailable}
      />

      <TokenAnatomyStrip
        anatomy={usage.tokenAnatomy}
        scope={usage.anatomyScope}
        onScopeChange={usage.setAnatomyScope}
      />

      <EntityRankingGrid
        rankings={usage.rankings}
        clientsData={usage.clientsData}
        clientsLoading={usage.clientsLoading}
        clientsError={usage.clientsError}
        pricingUnavailable={usage.pricingUnavailable}
        activeFilters={{
          model: usage.filters.model,
          provider: usage.filters.provider,
          credential: usage.filters.credential,
          clientCategory: usage.filters.clientCategory,
        }}
        focusHint={usage.focusHint}
        onToggleDimension={usage.toggleFilterDimension}
        onInspectCubeEntity={handleInspectCubeEntity}
        onInspectClientCategory={handleInspectClientCategory}
      />

      <KeyComparisonPanel
        apiKeyRows={usage.rankings.apiKeys}
        composition={usage.keyModelComposition}
        activeApiKeyHash={usage.filters.apiKeyHash}
        activeModel={usage.filters.model}
        apiKeyKeyword={usage.filters.apiKeyKeyword}
        onApiKeyKeywordChange={(apiKeyKeyword) => usage.setFilters({ apiKeyKeyword })}
        viewMode={usage.keyComparisonView}
        onViewModeChange={usage.setKeyComparisonView}
        pricingUnavailable={usage.pricingUnavailable}
        isFocused={usage.focusHint === 'apiKeys'}
        onToggleApiKey={(hash) => usage.toggleFilterDimension('apiKeyHash', hash)}
        onSelectKeyModelPair={handleSelectKeyModelPair}
        onInspectApiKey={handleInspectCubeEntity}
      />

      <SankeyFlowChart
        flow={usage.sankeyFlow}
        pricingUnavailable={usage.pricingUnavailable}
        activeFilters={{
          model: usage.filters.model,
          provider: usage.filters.provider,
          apiKeyHash: usage.filters.apiKeyHash,
        }}
        onNodeClick={handleSankeyNodeClick}
      />
    </div>
  );
}
