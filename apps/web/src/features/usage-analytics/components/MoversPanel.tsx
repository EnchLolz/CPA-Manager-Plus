import { useTranslation } from 'react-i18next';
import { EmptyState } from '@/components/ui/EmptyState';
import type {
  AnalyticsTelemetryDimension,
  AnalyticsTelemetryMover,
  AnalyticsTelemetryResponse,
} from '@/services/api/usageService';
import { formatCompactNumber, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import { resolveCredentialMetadata } from '../model/filters';
import type { UsageCredentialDisplayContext } from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';
import panelStyles from './PerformancePanels.module.scss';
export interface MoversPanelProps {
  movers: AnalyticsTelemetryResponse['movers'];
  dimension: AnalyticsTelemetryDimension;
  credentialDisplayContext?: UsageCredentialDisplayContext;
}

const formatDeltaPercent = (deltaPct: number | null): string => {
  if (deltaPct === null || !Number.isFinite(deltaPct)) return UNAVAILABLE_COST_DISPLAY;
  const sign = deltaPct > 0 ? '+' : '';
  return `${sign}${deltaPct.toFixed(1)}%`;
};

const formatZScore = (zScore: number | null): string => {
  if (zScore === null || !Number.isFinite(zScore)) return UNAVAILABLE_COST_DISPLAY;
  const sign = zScore > 0 ? '+' : '';
  return `z = ${sign}${zScore.toFixed(1)}`;
};

export function MoversPanel({
  movers,
  dimension,
  credentialDisplayContext,
}: MoversPanelProps) {
  const { t } = useTranslation();

  const baselineBadgeLabel =
    movers.baseline_mode === 'robust'
      ? t('usage_analytics.telemetry_baseline_robust')
      : movers.baseline_mode === 'raw'
        ? t('usage_analytics.telemetry_baseline_raw')
        : t('usage_analytics.telemetry_baseline_unavailable');

  const renderMoverRow = (mover: AnalyticsTelemetryMover, idx: number) => {
    const label =
      dimension === 'credential'
        ? resolveCredentialMetadata(mover.key, credentialDisplayContext).label
        : mover.key || UNAVAILABLE_COST_DISPLAY;

    const hasZScore = mover.z_score !== null && Number.isFinite(mover.z_score);
    const isNew = mover.kind === 'new';

    const kindBadge = isNew ? (
      <span className="status-pill is-info">
        {t('usage_analytics.telemetry_mover_new_calls', {
          calls: formatCompactNumber(mover.current_calls),
        })}
      </span>
    ) : mover.kind === 'silent' ? (
      <span className="status-pill is-warning">{t('usage_analytics.telemetry_mover_silent')}</span>
    ) : (
      <span
        className={[
          styles.telemetryDeltaBadge,
          mover.direction === 'riser' ? styles.deltaUp : styles.deltaDown,
        ].join(' ')}
      >
        {formatDeltaPercent(mover.delta_pct)}
      </span>
    );

    return (
      <li key={`${mover.direction}-${mover.key}-${idx}`} className={styles.telemetryMoverItem}>
        <div className={styles.telemetryMoverMain}>
          <strong className={styles.telemetryMoverKey}>{label}</strong>
          <span className={styles.telemetrySubMeta}>
            {t('usage_analytics.telemetry_mover_calls_compare', {
              current: formatCompactNumber(mover.current_calls),
              baseline: formatCompactNumber(mover.baseline_calls),
            })}
          </span>
        </div>
        <div className={styles.telemetryMoverMetrics}>
          {kindBadge}
          {!isNew && hasZScore ? (
            <span className={styles.telemetryZScoreChip} data-testid="mover-z-score">
              {formatZScore(mover.z_score)}
            </span>
          ) : null}
        </div>
      </li>
    );
  };

  return (
    <section className={styles.panelCard} data-testid="telemetry-movers-panel">
      <div className={styles.panelHeader}>
        <div className={styles.panelTitleGroup}>
          <h3 className={styles.panelTitle}>{t('usage_analytics.telemetry_movers_title')}</h3>
          <p className={styles.panelSubtitle}>{t('usage_analytics.telemetry_movers_subtitle')}</p>
        </div>
        <span
          className={`status-pill${movers.baseline_mode === 'unavailable' ? '' : ' is-info'}`}
          data-testid="movers-baseline-mode-badge"
        >
          {baselineBadgeLabel}
        </span>
      </div>

      {movers.baseline_mode === 'unavailable' ? (
        <div data-testid="movers-baseline-unavailable">
          <EmptyState
            variant="canvas"
            title={t('usage_analytics.telemetry_movers_baseline_unavailable_title')}
            description={t('usage_analytics.telemetry_movers_baseline_unavailable_description')}
          />
        </div>
      ) : movers.risers.length === 0 && movers.fallers.length === 0 ? (
        <div data-testid="movers-empty">
          <EmptyState
            variant="canvas"
            title={t('usage_analytics.telemetry_movers_empty_title')}
            description={t('usage_analytics.telemetry_movers_empty_description')}
          />
        </div>
      ) : (
        <div className={`${styles.telemetryMoversGrid} ${panelStyles.moversGridCompact}`}>
          <div className={styles.telemetryMoverColumn} data-testid="movers-risers-column">
            <h4 className={styles.telemetryColumnHeading}>
              {t('usage_analytics.telemetry_movers_risers')}
            </h4>
            {movers.risers.length === 0 ? (
              <p className={styles.telemetryColumnEmpty}>
                {t('usage_analytics.telemetry_movers_no_risers')}
              </p>
            ) : (
              <ul className={styles.telemetryMoverList}>
                {movers.risers.map((mover, idx) => renderMoverRow(mover, idx))}
              </ul>
            )}
          </div>

          <div className={styles.telemetryMoverColumn} data-testid="movers-fallers-column">
            <h4 className={styles.telemetryColumnHeading}>
              {t('usage_analytics.telemetry_movers_fallers')}
            </h4>
            {movers.fallers.length === 0 ? (
              <p className={styles.telemetryColumnEmpty}>
                {t('usage_analytics.telemetry_movers_no_fallers')}
              </p>
            ) : (
              <ul className={styles.telemetryMoverList}>
                {movers.fallers.map((mover, idx) => renderMoverRow(mover, idx))}
              </ul>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
