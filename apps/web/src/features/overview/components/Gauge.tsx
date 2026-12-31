import { paceForWindow, toneForWindow, type OverviewWindow } from '../model/overviewModel';
import styles from '../OverviewPage.module.scss';

interface GaugeProps {
  window: OverviewWindow | null;
  nowMs: number;
  size?: 'row' | 'pool';
  /** The value is the last known one, not a current reading. */
  outdated?: boolean;
}

/** Filled part: quota left. Mark: what an even pace would have left by now. */
export function Gauge({ window, nowMs, size = 'row', outdated = false }: GaugeProps) {
  const remaining = window?.remainingPercent ?? null;
  const pace = window && size === 'row' ? paceForWindow(window, nowMs) : null;
  return (
    <span
      className={styles.gauge}
      data-size={size}
      data-tone={window ? toneForWindow(window, nowMs) : 'none'}
      data-outdated={outdated || undefined}
      aria-hidden="true"
    >
      <span className={styles.gaugeFill} style={{ width: `${remaining ?? 0}%` }} />
      {pace !== null && remaining !== null && (
        <span className={styles.gaugePace} style={{ left: `${pace}%` }} />
      )}
    </span>
  );
}
