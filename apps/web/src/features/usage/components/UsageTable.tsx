import { useState } from 'react';
import { providerColor } from '@/features/overview/providerColors';
import { ProviderGlyph } from '@/features/overview/components/ProviderGlyph';
import { useThemeStore } from '@/stores';
import {
  formatBucket,
  formatCost,
  formatCount,
  formatInteger,
  formatShare,
  formatSuccessRate,
  metricValue,
  successRate,
  type BucketUsage,
  type ModelUsage,
  type UsageMetric,
  type UsageRange,
  type UsageTotals,
} from '../model/usageModel';
import styles from '../UsagePage.module.scss';

const COLLAPSED_ROWS = 8;

interface UsageTableProps {
  view: 'model' | 'time';
  models: ModelUsage[];
  buckets: BucketUsage[];
  totals: UsageTotals;
  metric: UsageMetric;
  range: UsageRange;
  locale: string;
}

export function UsageTable({
  view,
  models,
  buckets,
  totals,
  metric,
  range,
  locale,
}: UsageTableProps) {
  const theme = useThemeStore((state) => state.resolvedTheme);
  const [showAll, setShowAll] = useState(false);
  const rowCount = view === 'model' ? models.length : buckets.length;
  // One hidden row would take less room than the button that reveals it.
  const limit = showAll || rowCount <= COLLAPSED_ROWS + 1 ? rowCount : COLLAPSED_ROWS;
  const whole = metricValue(totals, metric);
  const cells = (row: UsageTotals, unpriced = false) => (
    <>
      <td data-unpriced={unpriced || undefined}>{unpriced ? 'No price' : formatCost(row.cost)}</td>
      <td>{formatCount(row.tokens)}</td>
      <td>{formatInteger(row.calls)}</td>
      <td className={styles.optional}>{formatSuccessRate(successRate(row))}</td>
      <td className={styles.optional}>{formatShare(metricValue(row, metric), whole)}</td>
    </>
  );
  return (
    <>
      <table className={styles.table}>
        <thead>
          <tr>
            <th scope="col">{view === 'model' ? 'Model' : 'Time'}</th>
            <th scope="col">Cost</th>
            <th scope="col">Tokens</th>
            <th scope="col">Requests</th>
            <th scope="col" className={styles.optional}>
              Success
            </th>
            <th scope="col" className={styles.optional}>
              Share
            </th>
          </tr>
        </thead>
        <tbody>
          {view === 'model'
            ? models.slice(0, limit).map((row) => (
                <tr key={row.model}>
                  <th scope="row">
                    <span className={styles.modelName}>
                      <ProviderGlyph
                        provider={row.provider === 'other' ? '' : row.provider}
                        size="sm"
                      />
                      {row.model}
                    </span>
                    <span
                      className={styles.modelBar}
                      style={{
                        width: `${whole > 0 ? (metricValue(row.totals, metric) / whole) * 100 : 0}%`,
                        background: providerColor(row.provider, theme),
                      }}
                      aria-hidden="true"
                    />
                  </th>
                  {cells(row.totals, row.unpriced)}
                </tr>
              ))
            : buckets.slice(0, limit).map((row) => (
                <tr key={row.bucketMs}>
                  <th scope="row">{formatBucket(row.bucketMs, range, locale)}</th>
                  {cells(row.totals)}
                </tr>
              ))}
        </tbody>
      </table>
      {rowCount > COLLAPSED_ROWS + 1 && (
        <button
          type="button"
          className={styles.more}
          onClick={() => setShowAll(!showAll)}
          aria-expanded={showAll}
        >
          {showAll ? 'Show fewer' : `Show all ${rowCount}`}
        </button>
      )}
    </>
  );
}
