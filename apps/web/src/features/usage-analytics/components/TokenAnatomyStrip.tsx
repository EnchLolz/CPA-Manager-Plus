import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { formatCompactNumber } from '@/utils/usage';
import type { CubeTokenAnatomy, TokenAnatomySegmentKey } from '../model/cubePivot';
import type { UsageTokenAnatomyScope } from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

export interface TokenAnatomyStripProps {
  anatomy: CubeTokenAnatomy;
  scope: UsageTokenAnatomyScope;
  onScopeChange: (scope: UsageTokenAnatomyScope) => void;
  compact?: boolean;
}

const SEGMENT_CLASS_MAP: Record<TokenAnatomySegmentKey, string> = {
  cacheRead: styles.anatomySegCacheRead,
  cacheWrite: styles.anatomySegCacheWrite,
  uncachedInput: styles.anatomySegUncachedInput,
  regularOutput: styles.anatomySegRegularOutput,
  reasoningOutput: styles.anatomySegReasoningOutput,
};

export function TokenAnatomyStrip({
  anatomy,
  scope,
  onScopeChange,
  compact = false,
}: TokenAnatomyStripProps) {
  const { t } = useTranslation();

  const scopeItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageTokenAnatomyScope>>>(
    () => [
      { id: 'all', label: t('usage_analytics.anatomy_scope_all') },
      { id: 'net', label: t('usage_analytics.anatomy_scope_net') },
    ],
    [t]
  );

  const visibleSegments = useMemo(
    () =>
      anatomy.segments
        .filter((segment) => (scope === 'net' ? segment.key !== 'cacheRead' : true))
        .map((segment) => ({
          ...segment,
          share: scope === 'net' ? segment.shareNet : segment.shareAll,
        })),
    [anatomy.segments, scope]
  );

  const activeTotal = scope === 'net' ? anatomy.netTokens : anatomy.totalWithCache;

  return (
    <section
      className={[styles.panelCard, compact ? styles.anatomyCompactCard : '']
        .filter(Boolean)
        .join(' ')}
      data-testid="token-anatomy-strip"
    >
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h2 className={styles.panelTitle}>{t('usage_analytics.token_anatomy_title')}</h2>
          <p className={styles.panelSubtitle}>
            {t('usage_analytics.token_anatomy_scope_total', {
              total: formatCompactNumber(activeTotal),
            })}
          </p>
        </div>
        <div className={styles.panelActions}>
          <div className={styles.anatomyCallouts}>
            <span
              className={styles.anatomyStatPill}
              title={t('usage_analytics.cache_hit_rate_hint')}
              data-testid="anatomy-cache-hit-rate"
            >
              {t('usage_analytics.cache_hit_rate')}:{' '}
              <strong>{(anatomy.cacheHitRate * 100).toFixed(1)}%</strong>
            </span>
            <span
              className={styles.anatomyStatPill}
              title={t('usage_analytics.reasoning_share_hint')}
              data-testid="anatomy-reasoning-share"
            >
              {t('usage_analytics.reasoning_share')}:{' '}
              <strong>{(anatomy.reasoningShare * 100).toFixed(1)}%</strong>
            </span>
          </div>
          <SegmentedTabs
            ariaLabel={t('usage_analytics.anatomy_scope_aria_label')}
            items={scopeItems}
            activeTab={scope}
            onChange={onScopeChange}
            variant="joined"
            roleMode="group"
            size="sm"
            responsiveFullWidth={false}
          />
        </div>
      </div>

      <div className={styles.anatomyBar} role="img" aria-label={t('usage_analytics.token_anatomy_title')}>
        {activeTotal > 0 ? (
          visibleSegments.map((segment) =>
            segment.tokens > 0 ? (
              <div
                key={segment.key}
                className={[styles.anatomyBarSegment, SEGMENT_CLASS_MAP[segment.key]].join(' ')}
                style={{ width: `${Math.max(0.5, segment.share * 100)}%` }}
                title={`${t(`usage_analytics.anatomy_${segment.key}`)}: ${formatCompactNumber(
                  segment.tokens
                )} (${(segment.share * 100).toFixed(1)}%)`}
              />
            ) : null
          )
        ) : (
          <div className={styles.anatomyBarEmpty} />
        )}
      </div>

      <div
        className={[styles.anatomyLegend, compact ? styles.anatomyLegendCompact : '']
          .filter(Boolean)
          .join(' ')}
      >
        {visibleSegments.map((segment) => (
          <div key={segment.key} className={styles.anatomyLegendItem}>
            <span
              className={[styles.anatomySwatch, SEGMENT_CLASS_MAP[segment.key]].join(' ')}
              aria-hidden="true"
            />
            <span className={styles.anatomyLegendLabel}>
              {t(`usage_analytics.anatomy_${segment.key}`)}
            </span>
            <strong className={styles.anatomyLegendValue}>
              {formatCompactNumber(segment.tokens)}
            </strong>
            <span className={styles.anatomyLegendPct}>
              {(segment.share * 100).toFixed(1)}%
            </span>
          </div>
        ))}
      </div>
    </section>
  );
}
