import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import {
  PricingUnavailableContext,
  compactNumber,
  formatHeatmapMetricDisplay,
  formatHeatmapWindowLabel,
  weekdayLabelKeys,
} from '../model/displayHelpers';
import type { UsageHeatmapCellSelection, UsageHeatmapHighlights } from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

function HeatmapHighlightGroup({
  emptyLabel,
  onSelect,
  rows,
  selectedCell,
  title,
  tone,
}: {
  emptyLabel: string;
  onSelect: (cell: UsageHeatmapCellSelection) => void;
  rows: UsageHeatmapHighlights['requestPeaks'];
  selectedCell: UsageHeatmapCellSelection | null;
  title: string;
  tone: 'request' | 'cost' | 'failure';
}) {
  const { t } = useTranslation();
  const pricingUnavailable = useContext(PricingUnavailableContext);
  const weekdays = weekdayLabelKeys.map((key) => t(key));
  const toneClass = {
    cost: styles.heatmapHighlightCardCost,
    failure: styles.heatmapHighlightCardFailure,
    request: styles.heatmapHighlightCardRequest,
  }[tone];
  const effectiveRows = pricingUnavailable && tone === 'cost' ? [] : rows;
  const effectiveEmptyLabel =
    pricingUnavailable && tone === 'cost'
      ? t('usage_analytics.pricing_unavailable_short')
      : emptyLabel;
  return (
    <div className={styles.heatmapHighlightGroup}>
      <h3>{title}</h3>
      {effectiveRows.length === 0 ? (
        <span className={styles.shortcutEmpty}>{effectiveEmptyLabel}</span>
      ) : (
        effectiveRows.map((row, index) => {
          const selected =
            selectedCell?.weekday === row.point.weekday && selectedCell.hour === row.point.hour;
          return (
            <button
              key={row.id}
              type="button"
              className={`${styles.heatmapHighlightCard} ${toneClass} ${
                selected ? styles.heatmapHighlightCardSelected : ''
              }`}
              onClick={() => onSelect({ weekday: row.point.weekday, hour: row.point.hour })}
            >
              <span className={styles.heatmapHighlightRank}>#{index + 1}</span>
              <span className={styles.heatmapHighlightMain}>
                <strong>{formatHeatmapWindowLabel(row.point, weekdays)}</strong>
                <em>
                  {t('usage_analytics.heatmap_highlight_meta', {
                    requests: compactNumber(row.point.requestCount),
                    failures: compactNumber(row.point.failureCount),
                  })}
                </em>
              </span>
              <b>{formatHeatmapMetricDisplay(row.metric, row.value, pricingUnavailable)}</b>
            </button>
          );
        })
      )}
    </div>
  );
}

export function HeatmapHighlightsPanel({
  highlights,
  onSelect,
  selectedCell,
  timeZone,
}: {
  highlights: UsageHeatmapHighlights;
  onSelect: (cell: UsageHeatmapCellSelection) => void;
  selectedCell: UsageHeatmapCellSelection | null;
  timeZone: string;
}) {
  const { t } = useTranslation();
  const pricingUnavailable = useContext(PricingUnavailableContext);
  return (
    <div className={styles.panel}>
      <div className={styles.panelHeader}>
        <div>
          <h2>{t('usage_analytics.heatmap_focus_title')}</h2>
          <p>{t('usage_analytics.heatmap_focus_hint', { timeZone })}</p>
        </div>
      </div>
      <div className={styles.heatmapHighlightGrid}>
        <HeatmapHighlightGroup
          title={t('usage_analytics.heatmap_peak_requests')}
          rows={highlights.requestPeaks}
          emptyLabel={t('usage_analytics.empty_title')}
          onSelect={onSelect}
          selectedCell={selectedCell}
          tone="request"
        />
        <HeatmapHighlightGroup
          title={t('usage_analytics.heatmap_peak_cost')}
          rows={pricingUnavailable ? [] : highlights.costPeaks}
          emptyLabel={
            pricingUnavailable
              ? t('usage_analytics.pricing_unavailable_short')
              : t('usage_analytics.empty_title')
          }
          onSelect={onSelect}
          selectedCell={selectedCell}
          tone="cost"
        />
        <HeatmapHighlightGroup
          title={t('usage_analytics.heatmap_peak_failure')}
          rows={highlights.failureRisks}
          emptyLabel={t('usage_analytics.heatmap_failure_sample_empty')}
          onSelect={onSelect}
          selectedCell={selectedCell}
          tone="failure"
        />
      </div>
    </div>
  );
}
