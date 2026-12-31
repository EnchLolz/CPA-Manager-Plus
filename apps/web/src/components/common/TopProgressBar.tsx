import { useEffect, useState } from 'react';
import styles from './TopProgressBar.module.scss';

export type TopProgressBarProps = {
  active: boolean;
  delayMs?: number;
  className?: string;
  label?: string;
};

export function TopProgressBar({
  active,
  delayMs = 180,
  className = '',
  label,
}: TopProgressBarProps) {
  const [prevActive, setPrevActive] = useState(active);
  const [delayedVisible, setDelayedVisible] = useState(false);

  if (prevActive !== active) {
    setPrevActive(active);
    setDelayedVisible(false);
  }

  useEffect(() => {
    if (!active || delayMs <= 0) {
      return;
    }

    const timer = setTimeout(() => {
      setDelayedVisible(true);
    }, delayMs);

    return () => {
      clearTimeout(timer);
    };
  }, [active, delayMs]);

  const visible = active && (delayMs <= 0 || delayedVisible);

  if (!visible) {
    return null;
  }

  const rootClassName = [styles.progressBar, className].filter(Boolean).join(' ');

  return (
    <div
      className={rootClassName}
      role="progressbar"
      aria-label={label || 'Loading'}
      aria-busy
      data-top-progress-bar="true"
    >
      <span className={styles.bar} />
    </div>
  );
}
