/**
 * Usage (personal fork): how the system has been doing, then what was spent and
 * on which models. The heat map always covers the latest 90 days; the range
 * scopes everything below it.
 */
import { useCallback, useMemo, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { ProviderGlyph } from '@/features/overview/components/ProviderGlyph';
import { providerColor } from '@/features/overview/providerColors';
import { useThemeStore } from '@/stores';
import { ActivityHeatmap } from './components/ActivityHeatmap';
import { HealthPanels } from './components/HealthPanels';
import { SplitBar } from './components/SplitBar';
import { UsageChart } from './components/UsageChart';
import { UsageTable } from './components/UsageTable';
import { useUsageMetrics } from './hooks/useUsageMetrics';
import type { HeatMetric } from './model/healthModel';
import {
  buildBuckets,
  buildBucketUsage,
  buildModelUsage,
  buildProviderUsage,
  formatCost,
  formatCount,
  formatInteger,
  formatMetric,
  formatShare,
  metricValue,
  missingPrices,
  requestsPerDay,
  sumRows,
  type UsageMetric,
  type UsageRange,
} from './model/usageModel';
import styles from './UsagePage.module.scss';

const RANGE_TABS: Array<{ id: UsageRange; label: string }> = [
  { id: '24h', label: '24 hours' },
  { id: '7d', label: '7 days' },
  { id: '30d', label: '30 days' },
  { id: '90d', label: '90 days' },
];
const METRIC_TABS: Array<{ id: UsageMetric; label: string }> = [
  { id: 'cost', label: 'Cost' },
  { id: 'tokens', label: 'Tokens' },
  { id: 'requests', label: 'Requests' },
];
const HEAT_METRICS: HeatMetric[] = ['requests', 'peak', 'cache', 'failures'];
const VIEW_TABS = [
  { id: 'model' as const, label: 'By model' },
  { id: 'time' as const, label: 'By time' },
];
const PROVIDER_LABELS: Record<string, string> = {
  claude: 'Claude',
  codex: 'Codex',
  other: 'Other',
};
const METRIC_NAMES: Record<UsageMetric, string> = {
  cost: 'Cost',
  tokens: 'Tokens',
  requests: 'Requests',
};
const labelOf = (provider: string) => PROVIDER_LABELS[provider] ?? provider;

const readChoice = <T extends string>(key: string, allowed: readonly T[], fallback: T): T => {
  try {
    const value = localStorage.getItem(key) as T | null;
    return value !== null && allowed.includes(value) ? value : fallback;
  } catch {
    return fallback;
  }
};

const useStoredChoice = <T extends string>(key: string, allowed: readonly T[], fallback: T) => {
  const [value, setValue] = useState<T>(() => readChoice(key, allowed, fallback));
  const choose = useCallback(
    (next: T) => {
      setValue(next);
      try {
        localStorage.setItem(key, next);
      } catch {
        // Only the remembered choice is lost.
      }
    },
    [key]
  );
  return [value, choose] as const;
};

export function UsagePage() {
  const { i18n } = useTranslation();
  const locale = i18n.language || 'en-US';
  const theme = useThemeStore((state) => state.resolvedTheme);
  const [range, setRange] = useStoredChoice(
    'usage.range',
    RANGE_TABS.map((tab) => tab.id),
    '24h'
  );
  const [metric, setMetric] = useStoredChoice(
    'usage.metric',
    METRIC_TABS.map((tab) => tab.id),
    'cost'
  );
  const [heatMetric, setHeatMetric] = useStoredChoice('usage.heat', HEAT_METRICS, 'requests');
  const [view, setView] = useState<'model' | 'time'>('model');
  const { data, live, activity, failureReasons, loading, error } = useUsageMetrics(range);

  const summary = useMemo(() => {
    if (!data) return null;
    const buckets = buildBuckets(data.range, data.request);
    return {
      ...data,
      buckets,
      totals: sumRows(data.rows),
      providers: buildProviderUsage(data.rows, buckets, data.range),
      byTime: buildBucketUsage(data.rows, data.range),
    };
  }, [data]);
  const models = useMemo(() => (data ? buildModelUsage(data.rows, metric) : []), [data, metric]);
  const unpriced = missingPrices(models);

  const heatmap = activity && (
    <ActivityHeatmap
      activity={activity}
      metric={heatMetric}
      onMetric={setHeatMetric}
      locale={locale}
    />
  );
  const rangeTabs = (
    <SegmentedTabs
      items={RANGE_TABS}
      activeTab={range}
      onChange={setRange}
      ariaLabel="Time range"
      idBase="usage-range"
      className={styles.tabs}
    />
  );

  if (!summary) {
    return (
      <div className={styles.page}>
        <h1 className={styles.srOnly}>Usage</h1>
        {heatmap}
        {rangeTabs}
        <p className={styles.empty} role={error ? 'alert' : undefined}>
          {error ?? (loading ? 'Loading usage' : 'No usage recorded yet.')}
        </p>
      </div>
    );
  }

  const { totals, providers, buckets, byTime, request } = summary;
  const whole = metricValue(totals, metric);

  return (
    <div className={styles.page}>
      <h1 className={styles.srOnly}>Usage</h1>
      {heatmap}
      {rangeTabs}
      {error && (
        <p className={styles.error} role="alert">
          Could not refresh: {error}
        </p>
      )}
      <div className={styles.body} data-stale={(loading && summary.range !== range) || undefined}>
        {activity && (
          <HealthPanels
            activity={activity}
            request={request}
            buckets={buckets}
            range={summary.range}
            live={live}
            failureReasons={failureReasons}
            locale={locale}
          />
        )}

        <div className={styles.lead}>
          <div className={styles.summary}>
            <SegmentedTabs
              items={METRIC_TABS}
              activeTab={metric}
              onChange={setMetric}
              ariaLabel="Metric"
              idBase="usage-metric"
              className={styles.tabs}
            />
            <p className={styles.hero}>{formatMetric(whole, metric)}</p>
            <p className={styles.heroNote}>
              {summary.costUnavailable && metric === 'cost'
                ? 'Price history is incomplete for this range, so costs are missing.'
                : metric === 'cost'
                  ? 'At API prices'
                  : metric === 'tokens'
                    ? 'Tokens processed'
                    : `Requests sent, ${formatInteger(requestsPerDay(totals, request))} a day`}
            </p>
            <ul className={styles.providers}>
              {providers.map(({ provider, totals: own }) => (
                <li
                  key={provider}
                  style={{ '--provider-color': providerColor(provider, theme) } as CSSProperties}
                >
                  <span className={styles.providerName}>
                    <i aria-hidden="true" />
                    {provider !== 'other' && <ProviderGlyph provider={provider} size="sm" />}
                    {labelOf(provider)}
                  </span>
                  <strong>{formatMetric(metricValue(own, metric), metric)}</strong>
                  <span className={styles.providerShare}>
                    {formatShare(metricValue(own, metric), whole)}
                  </span>
                </li>
              ))}
            </ul>
          </div>
          <UsageChart
            providers={providers}
            buckets={buckets}
            range={summary.range}
            metric={metric}
            labelOf={labelOf}
            locale={locale}
            ariaLabel={`${METRIC_NAMES[metric]} over time by provider. The table below lists the same values by time.`}
          />
        </div>

        {metric !== 'requests' && (
          <div className={styles.splits}>
            {metric === 'cost' ? (
              <>
                <SplitBar
                  title="Cost by type"
                  format={formatCost}
                  parts={[
                    { label: 'Cache read', value: totals.cacheReadCost },
                    { label: 'Input', value: totals.inputCost },
                    { label: 'Cache write', value: totals.cacheWriteCost },
                    { label: 'Output', value: totals.outputCost },
                  ]}
                />
                {totals.fastCost > totals.cost * 0.001 && (
                  <SplitBar
                    title="Cost by speed"
                    format={formatCost}
                    note={`Fast mode added ${formatCost(totals.fastPremium)}`}
                    parts={[
                      { label: 'Standard', value: totals.cost - totals.fastCost },
                      { label: 'Fast', value: totals.fastCost },
                    ]}
                  />
                )}
              </>
            ) : (
              <SplitBar
                title="Tokens by type"
                format={formatCount}
                parts={[
                  { label: 'Cache read', value: totals.cacheReadTokens },
                  { label: 'Input', value: totals.inputTokens },
                  { label: 'Cache write', value: totals.cacheWriteTokens },
                  { label: 'Thinking', value: totals.reasoningTokens },
                  { label: 'Other output', value: totals.outputTokens - totals.reasoningTokens },
                ]}
              />
            )}
          </div>
        )}

        <section className={styles.breakdown}>
          <header>
            <SegmentedTabs
              items={VIEW_TABS}
              activeTab={view}
              onChange={setView}
              ariaLabel="Breakdown"
              idBase="usage-view"
              className={styles.tabs}
            />
            {unpriced > 0 && !summary.costUnavailable && (
              <p>
                {unpriced === 1 ? '1 model has' : `${unpriced} models have`} no price yet, so the
                total cost is too low.
              </p>
            )}
          </header>
          <UsageTable
            view={view}
            models={models}
            buckets={byTime}
            totals={totals}
            metric={metric}
            range={summary.range}
            locale={locale}
          />
        </section>
      </div>
    </div>
  );
}
