import {
  formatCountdown,
  formatPercentValue,
  formatResetParts,
  shortWindowLabel,
  type OverviewWindow,
} from '../model/overviewModel';
import { Gauge } from './Gauge';
import styles from '../OverviewPage.module.scss';

interface WindowCellProps {
  window: OverviewWindow;
  nowMs: number;
  locale: string;
}

export function WindowCell({ window, nowMs, locale }: WindowCellProps) {
  const label = shortWindowLabel(window.label);
  const reset = formatResetParts(window.resetAtMs, nowMs, locale);
  const known = window.remainingPercent !== null;
  const details = [
    known ? `${label}: ${formatPercentValue(window.remainingPercent)} left` : label,
    reset ? `resets ${reset.absolute}` : null,
    window.observedAtMs ? `read ${new Date(window.observedAtMs).toLocaleString(locale)}` : null,
  ]
    .filter(Boolean)
    .join(', ');
  return (
    <div className={styles.window} title={details}>
      <span className={styles.windowLabel}>{label}</span>
      <span className={styles.windowValue}>
        {known ? formatPercentValue(window.remainingPercent) : ''}
      </span>
      {window.notice ? (
        <span className={styles.windowNotice}>{window.notice}</span>
      ) : (
        window.resetAtMs !== null && (
          <span className={styles.windowReset}>
            resets in {formatCountdown(window.resetAtMs, nowMs)}
          </span>
        )
      )}
      <Gauge window={window} nowMs={nowMs} />
    </div>
  );
}
