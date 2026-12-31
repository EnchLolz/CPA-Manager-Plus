import type { CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { EmptyState } from '@/components/ui/EmptyState';
import { IconEye } from '@/components/ui/icons';
import type {
  AnalyticsClientCategoryRow,
  AnalyticsClientsResponse,
} from '@/services/api/usageService';
import {
  formatCompactNumber,
  formatDurationMs,
  UNAVAILABLE_COST_DISPLAY,
} from '@/utils/usage';
import styles from '../UsageAnalyticsPage.module.scss';

export interface ClientAttributionCardProps {
  data: AnalyticsClientsResponse | null;
  loading: boolean;
  error?: string;
  activeCategory: string;
  onToggleCategory: (category: string) => void;
  onInspectCategory: (row: AnalyticsClientCategoryRow) => void;
}

export function ClientAttributionCard({
  data,
  loading,
  error,
  activeCategory,
  onToggleCategory,
  onInspectCategory,
}: ClientAttributionCardProps) {
  const { t } = useTranslation();

  const categories = data?.categories ?? [];
  const coverage = data?.coverage;

  return (
    <section className={`${styles.panelCard} ${styles.rankCard}`} data-testid="client-attribution-card">
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h3 className={styles.panelTitle}>{t('usage_analytics.client_attribution_title')}</h3>
          <p className={styles.panelSubtitle}>
            {coverage
              ? t('usage_analytics.client_coverage_caption', {
                  retained: formatCompactNumber(coverage.retained_requests),
                  fact: formatCompactNumber(coverage.fact_requests),
                })
              : t('usage_analytics.client_attribution_subtitle')}
          </p>
        </div>
        {coverage?.is_truncated_by_retention ? (
          <span className={styles.retentionTruncatedBadge}>
            {t('usage_analytics.client_retention_truncated')}
          </span>
        ) : null}
      </div>

      {error ? (
        <p className={styles.inlineErrorText}>{error}</p>
      ) : loading && categories.length === 0 ? (
        <EmptyState variant="canvas" title={t('common.loading')} description="" />
      ) : categories.length === 0 ? (
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.empty_title')}
          description={t('usage_analytics.empty_description')}
        />
      ) : (
        <ul className={styles.rankList}>
          {categories.map((row) => {
            const isSelected = activeCategory === row.category;
            const shareRatio = Math.min(1, Math.max(0, (row.share_pct ?? 0) / 100));
            const rawPrefixes = Array.isArray(row.raw_prefixes)
              ? row.raw_prefixes.filter((prefix) => Boolean(prefix && prefix.trim()))
              : [];
            const topPrefixes = rawPrefixes.slice(0, 3);
            // Redacted client prefixes are displayed inline (top 3) and in tooltip; never included in URLs or CSV exports.
            const hoverPrefixes = rawPrefixes.length > 0 ? rawPrefixes.join(', ') : undefined;
            const successRatePct = row.success_rate ?? 0;
            const successRateClass =
              successRatePct < 80
                ? styles.rateDanger
                : successRatePct < 95
                  ? styles.rateWarning
                  : styles.rateGood;

            return (
              <li key={row.category} className={styles.rankItemWrap}>
                <button
                  type="button"
                  className={[
                    styles.rankRowButton,
                    isSelected ? styles.rankRowActive : '',
                  ]
                    .filter(Boolean)
                    .join(' ')}
                  aria-pressed={isSelected}
                  title={hoverPrefixes}
                  data-testid={`client-category-row-${row.category}`}
                  onClick={() => onToggleCategory(row.category)}
                >
                  <div className={styles.rankRowTop}>
                    <span className={styles.rankRowName}>
                      {t(`usage_analytics.client_category.${row.category}`, {
                        defaultValue: row.category,
                      })}
                    </span>
                    <span className={styles.rankRowStats}>
                      <strong>{formatCompactNumber(row.calls)}</strong>
                      <span>{(row.share_pct ?? 0).toFixed(1)}%</span>
                      <span className={successRateClass}>{successRatePct.toFixed(1)}%</span>
                      <span>
                        {row.avg_latency_ms === null
                          ? UNAVAILABLE_COST_DISPLAY
                          : formatDurationMs(row.avg_latency_ms)}
                      </span>
                    </span>
                  </div>
                  <div className={styles.rankBarTrack} aria-hidden="true">
                    <div
                      className={styles.rankBarFill}
                      style={
                        {
                          '--rank-color': 'var(--data-teal-base)',
                          '--rank-share': shareRatio,
                        } as CSSProperties
                      }
                    />
                  </div>
                  {topPrefixes.length > 0 ? (
                    <div
                      className={styles.clientPrefixList}
                      aria-label={t('usage_analytics.client_top_prefixes_label')}
                      data-testid={`client-prefixes-${row.category}`}
                    >
                      {topPrefixes.map((prefix) => (
                        <span key={prefix} className={styles.clientPrefixPill}>
                          {prefix}
                        </span>
                      ))}
                    </div>
                  ) : null}
                </button>
                <button
                  type="button"
                  className={styles.rankInspectButton}
                  aria-label={t('usage_analytics.inspect_entity_aria', { name: row.category })}
                  title={t('usage_analytics.inspect_entity')}
                  onClick={() => onInspectCategory(row)}
                >
                  <IconEye size={14} />
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
