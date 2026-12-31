import { formatShare } from '../model/usageModel';
import styles from '../UsagePage.module.scss';

export interface SplitPart {
  label: string;
  value: number;
}

interface SplitBarProps {
  title: string;
  parts: SplitPart[];
  format: (value: number) => string;
  note?: string;
}

/** One total split into parts, darkest to lightest in the order given. */
export function SplitBar({ title, parts, format, note }: SplitBarProps) {
  const total = parts.reduce((sum, part) => sum + part.value, 0);
  const shades = parts.map((_, i) =>
    parts.length === 1 ? 1 : 0.24 + (0.76 * i) / (parts.length - 1)
  );
  return (
    <section className={styles.split}>
      <header>
        <h2>{title}</h2>
        {note && <span>{note}</span>}
      </header>
      <div className={styles.splitBar} aria-hidden="true">
        {parts.map(
          (part, i) =>
            part.value > 0 && (
              <span
                key={part.label}
                style={{ flexGrow: part.value / total, opacity: shades[i] }}
                title={`${part.label}: ${format(part.value)}, ${formatShare(part.value, total)}`}
              />
            )
        )}
      </div>
      <ul className={styles.splitLegend}>
        {parts.map((part, i) => (
          <li key={part.label} title={formatShare(part.value, total)}>
            <i style={{ opacity: shades[i] }} aria-hidden="true" />
            {part.label}
            <strong>{format(part.value)}</strong>
          </li>
        ))}
      </ul>
    </section>
  );
}
