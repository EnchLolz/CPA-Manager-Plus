import type { TFunction } from 'i18next';
import { describe, expect, it } from 'vitest';
import en from '@/i18n/locales/en.json';
import ru from '@/i18n/locales/ru.json';
import zhCN from '@/i18n/locales/zh-CN.json';
import zhTW from '@/i18n/locales/zh-TW.json';
import layoutSource from '@/components/layout/MainLayout.tsx?raw';
import { buildCanonicalNavModel, type NavSidebarIconSet } from '@/components/layout/navRegistry';
import routesSource from '@/router/MainRoutes.tsx?raw';
import pageSource from './UsageAnalyticsPage.tsx?raw';
import chartThemeSource from './charts/chartTheme.ts?raw';
import cubeTrendChartSource from './charts/CubeTrendChart.tsx?raw';
import performanceChartSource from './charts/PerformanceChart.tsx?raw';
import sankeyFlowChartSource from './charts/SankeyFlowChart.tsx?raw';
import usageHeatmapChartSource from './charts/UsageHeatmapChart.tsx?raw';
import toolbarSource from './components/AnalyticsFilterToolbar.tsx?raw';
import clientAttributionCardSource from './components/ClientAttributionCard.tsx?raw';
import entityDetailDrawerSource from './components/EntityDetailDrawer.tsx?raw';
import entityRankingGridSource from './components/EntityRankingGrid.tsx?raw';
import headlineMetricTilesSource from './components/HeadlineMetricTiles.tsx?raw';
import heatmapDetailPanelSource from './components/HeatmapDetailPanel.tsx?raw';
import heatmapTabSource from './components/HeatmapTab.tsx?raw';
import insightsTabSource from './components/InsightsTab.tsx?raw';
import keyComparisonPanelSource from './components/KeyComparisonPanel.tsx?raw';
import modelProviderMatrixPanelSource from './components/ModelProviderMatrixPanel.tsx?raw';
import moversPanelSource from './components/MoversPanel.tsx?raw';
import performanceTabSource from './components/PerformanceTab.tsx?raw';
import stabilityLanesPanelSource from './components/StabilityLanesPanel.tsx?raw';
import substitutionPairsPanelSource from './components/SubstitutionPairsPanel.tsx?raw';
import tokenAnatomyStripSource from './components/TokenAnatomyStrip.tsx?raw';
import usageHookSource from './hooks/useUsageAnalytics.ts?raw';
import usageMetaHookSource from './hooks/useUsageAnalyticsMeta.ts?raw';
const usageAnalyticsPageImport = `import { UsageAnalyticsPage } from '${[
  '@',
  'pages',
  'UsageAnalyticsPage',
].join('/')}';`;

describe('usage analytics app wiring', () => {
  it('registers /usage-analytics behind the request monitoring gate', () => {
    expect(routesSource).toContain(usageAnalyticsPageImport);
    const usageRouteIndex = routesSource.indexOf("path: '/usage-analytics'");
    const usageRouteSource = routesSource.slice(
      usageRouteIndex,
      routesSource.indexOf("path: '/codex-inspection'")
    );

    expect(usageRouteIndex).toBeGreaterThanOrEqual(0);
    expect(usageRouteSource).toContain('<MonitoringGate>');
    expect(usageRouteSource).toContain('<UsageAnalyticsPage />');
    expect(routesSource.indexOf("path: '/usage-analytics'")).toBeLessThan(
      routesSource.indexOf("path: '/monitoring'")
    );
  });

  it('places Usage Analytics with request monitoring in the monitoring and analytics group', () => {
    const stubIcons: NavSidebarIconSet = {
      dashboard: null,
      resources: null,
      clients: null,
      observe: null,
      aiProviders: null,
      authFiles: null,
      oauth: null,
      usageAnalytics: null,
      monitoring: null,
      plugins: null,
      config: null,
      logs: null,
      system: null,
      pinned: null,
    };
    const stubT = ((key: string) => key) as unknown as TFunction;

    const enabled = buildCanonicalNavModel({
      t: stubT,
      icons: stubIcons,
      featureAvailability: { requestMonitoringAvailable: true, modelPricesAvailable: true },
      hasHostRoutes: true,
      pluginControlMenuVisible: false,
      pluginResources: [],
      apiBase: '',
      renderPluginIcon: () => null,
    });
    const observe = enabled.canonicalSections.find((section) => section.id === 'observe');
    expect(observe).toBeDefined();
    const observePaths = observe!.items.map((item) => item.path);
    expect(observePaths.indexOf('/monitoring')).toBeGreaterThanOrEqual(0);
    expect(observePaths.indexOf('/usage-analytics')).toBeGreaterThan(
      observePaths.indexOf('/monitoring')
    );
    expect(observe!.items.find((item) => item.path === '/usage-analytics')?.label).toBe(
      'nav.usage_analytics'
    );

    const paused = buildCanonicalNavModel({
      t: stubT,
      icons: stubIcons,
      featureAvailability: {
        requestMonitoringAvailable: false,
        modelPricesAvailable: true,
        reason: 'monitoring_disabled',
      },
      hasHostRoutes: true,
      pluginControlMenuVisible: false,
      pluginResources: [],
      apiBase: '',
      renderPluginIcon: () => null,
    });
    expect(paused.canonicalItems.map((item) => item.path)).toContain('/monitoring');
    expect(paused.canonicalItems.map((item) => item.path)).toContain('/usage-analytics');

    const disabled = buildCanonicalNavModel({
      t: stubT,
      icons: stubIcons,
      featureAvailability: { requestMonitoringAvailable: false, modelPricesAvailable: false },
      hasHostRoutes: true,
      pluginControlMenuVisible: false,
      pluginResources: [],
      apiBase: '',
      renderPluginIcon: () => null,
    });
    expect(disabled.canonicalItems.map((item) => item.path)).not.toContain('/usage-analytics');
  });

  it('renders full sidebar labels when the sidebar is expanded', () => {
    expect(layoutSource).toContain('(showSidebarLabels || inFlyout)');
    expect(layoutSource).not.toContain('item.shortLabel ?? item.label');
  });

  it('keeps long English sidebar labels concise', () => {
    expect(en.nav.monitoring_center).toBe('Live Monitor');
    expect(en.nav.plugins).toBe('Plugins');
    expect(en.nav.accounts).toBe('Credentials');
  });

  it('escapes HTML-sensitive chart labels inside ECharts tooltip formatters', () => {
    expect(chartThemeSource).toContain('export const escapeHtml =');
    expect(cubeTrendChartSource).toContain('escapeHtml(');
    expect(performanceChartSource).toContain('escapeHtml(');
    expect(stabilityLanesPanelSource).toContain('escapeHtml(');
    expect(keyComparisonPanelSource).toContain('escapeHtml(');
    expect(usageHeatmapChartSource).toContain('escapeHtml(');
  });
  it('renders SankeyFlowChart as pure SVG without importing echarts', () => {
    expect(sankeyFlowChartSource).not.toContain('echarts');
    expect(sankeyFlowChartSource).toContain('<svg');
  });

  it('keeps usage-analytics decoupled from features/monitoring', () => {
    for (const source of [
      pageSource,
      usageHookSource,
      usageMetaHookSource,
      toolbarSource,
      insightsTabSource,
      performanceTabSource,
      performanceChartSource,
      modelProviderMatrixPanelSource,
      moversPanelSource,
      stabilityLanesPanelSource,
      substitutionPairsPanelSource,
      heatmapTabSource,
      heatmapDetailPanelSource,
      headlineMetricTilesSource,
      tokenAnatomyStripSource,
      entityRankingGridSource,
      clientAttributionCardSource,
      keyComparisonPanelSource,
      entityDetailDrawerSource,
    ]) {
      expect(source).not.toContain('@/features/monitoring');
    }
  });

  it('keeps all usage_analytics i18n keys identical across en, zh-CN, zh-TW, and ru locales', () => {
    const enKeys = Object.keys(en.usage_analytics).sort();
    expect(enKeys).toContain('tab_insights');
    expect(enKeys).toContain('tab_performance');
    expect(enKeys).toContain('tab_rhythm');
    expect(enKeys).toContain('heatmap_view_monitoring_details');
    expect(enKeys).toContain('heatmap_before_first_stored');
    expect(enKeys).toContain('client_category');
    expect(enKeys.filter((k) => k.startsWith('client_category_'))).toEqual([]);

    const enClientCategories = Object.keys(en.usage_analytics.client_category).sort();
    expect(enClientCategories.length).toBe(20);
    expect(enClientCategories).toContain('other');

    for (const [localeName, locale] of Object.entries({ ru, zhCN, zhTW })) {
      const localeKeys = Object.keys(locale.usage_analytics).sort();
      expect(localeKeys, `${localeName} keys mismatch`).toEqual(enKeys);
      expect(
        Object.keys(locale.usage_analytics.client_category).sort(),
        `${localeName} client_category keys mismatch`
      ).toEqual(enClientCategories);
    }
    expect(ru.monitoring.response_model).toBeTypeOf('string');
    expect(ru.monitoring.model_mismatch).toBeTypeOf('string');
    expect(en.nav.usage_analytics).toBeTypeOf('string');
    expect(ru.nav.usage_analytics).toBeTypeOf('string');
    expect(zhCN.nav.usage_analytics).toBeTypeOf('string');
    expect(zhTW.nav.usage_analytics).toBeTypeOf('string');
  });
});
