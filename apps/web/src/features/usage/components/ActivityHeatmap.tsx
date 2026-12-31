import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import { useThemeStore } from '@/stores';
import { HEALTH_COLORS } from '@/utils/dataPalette';
import type { ActivityData } from '../hooks/useUsageMetrics';
import {
  buildHeatDays,
  cacheHitRate,
  CELL_HOURS,
  failureRate,
  formatCell,
  formatRate,
  HEAT_LEVELS,
  HEATMAP_DAYS,
  heatLevel,
  heatSteps,
  heatValue,
  latencyMs,
  sumHours,
  type HeatMetric,
} from '../model/healthModel';
import { formatCost, formatInteger, formatLatency } from '../model/usageModel';
import styles from '../UsagePage.module.scss';

const METRICS: Array<{ id: HeatMetric; label: string }> = [
  { id: 'requests', label: 'Requests' },
  { id: 'peak', label: 'At once' },
  { id: 'cache', label: 'Cache hits' },
  { id: 'failures', label: 'Failures' },
];
const ROWS = 24 / CELL_HOURS;
const LEFT = 48;
const BOTTOM = 26;
const GAP = 2;
/** Narrower cells than this are hard to point at, so small screens show fewer days. */
const MIN_PITCH = 11.4;
const MIN_DAYS = 21;

interface ActivityHeatmapProps {
  activity: ActivityData;
  metric: HeatMetric;
  onMetric: (metric: HeatMetric) => void;
  locale: string;
}

export function ActivityHeatmap({ activity, metric, onMetric, locale }: ActivityHeatmapProps) {
  const theme = useThemeStore((state) => state.resolvedTheme);
  const colors = HEALTH_COLORS[theme];
  const frame = useRef<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(0);
  const [active, setActive] = useState<{ day: number; row: number } | null>(null);

  useEffect(() => {
    const element = frame.current;
    if (!element) return;
    const measure = () => setWidth(element.clientWidth);
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const dayCount = Math.min(
    HEATMAP_DAYS,
    Math.max(MIN_DAYS, Math.floor((width - LEFT) / MIN_PITCH))
  );
  const pitch = Math.max(0, (width - LEFT) / dayCount);
  const days = useMemo(
    () => buildHeatDays(activity.hours, activity.loadedAtMs, dayCount),
    [activity, dayCount]
  );
  const total = useMemo(
    () => sumHours(activity.hours.filter((hour) => hour.start_ms >= days[0].dayMs)),
    [activity.hours, days]
  );
  const steps = useMemo(
    () =>
      heatSteps(
        days.flatMap((day) =>
          day.cells.flatMap((cell) => {
            const value = cell ? heatValue(cell.health, metric) : null;
            return value === null ? [] : [value];
          })
        ),
        metric
      ),
    [days, metric]
  );

  // Failures start at 0, a normal hour, and every other metric at 1.
  const firstLevel = metric === 'failures' ? 0 : 1;
  const lastLevel = firstLevel + steps.length;
  const levels = Array.from({ length: steps.length + 1 }, (_, i) => firstLevel + i);
  const ramp = metric === 'failures' ? colors.badRamp : colors.ramp;
  const colorOf = (level: number) =>
    // Fewer levels than colors still use the whole ramp.
    level === 0
      ? colors.calm
      : ramp[Math.round(((level - 1) * (HEAT_LEVELS - 1)) / Math.max(1, lastLevel - 1))];

  const isRate = metric === 'cache' || metric === 'failures';
  const formatStep = (value: number) =>
    isRate ? `${Math.round(value * 100)}%` : formatInteger(value);
  const summary =
    metric === 'requests'
      ? `${formatInteger(total.calls)} requests, ${formatInteger(total.calls / dayCount)} a day`
      : metric === 'peak'
        ? `At most ${formatInteger(total.peak)} running at the same time`
        : metric === 'cache'
          ? `${formatRate(cacheHitRate(total))} read from cache${
              activity.costUnavailable ? '' : `, ${formatCost(total.cacheSavings)} saved`
            }`
          : `${formatRate(failureRate(total))} failed, ${formatInteger(total.failures)} requests`;

  const cell = active ? days[active.day]?.cells[active.row] : null;
  const point = (event: PointerEvent<SVGSVGElement>) => {
    const box = event.currentTarget.getBoundingClientRect();
    const day = Math.floor((event.clientX - box.left - LEFT) / pitch);
    const row = Math.floor((event.clientY - box.top) / pitch);
    setActive(days[day]?.cells[row] ? { day, row } : null);
  };
  const move = (event: KeyboardEvent<SVGSVGElement>) => {
    const step = {
      ArrowLeft: [-1, 0],
      ArrowRight: [1, 0],
      ArrowUp: [0, -1],
      ArrowDown: [0, 1],
    }[event.key];
    if (event.key === 'Escape') setActive(null);
    if (!step) return;
    event.preventDefault();
    const from = active ?? { day: dayCount - 1, row: 0 };
    const day = Math.min(dayCount - 1, Math.max(0, from.day + step[0]));
    const row = Math.min(ROWS - 1, Math.max(0, from.row + step[1]));
    if (days[day].cells[row]) setActive({ day, row });
  };

  const labelEvery = dayCount > 45 ? 14 : 7;
  const tooltipLeft = active ? LEFT + (active.day + 0.5) * pitch : 0;

  return (
    <section className={styles.heatmap} aria-label="Activity">
      <header>
        <SegmentedTabs
          items={METRICS}
          activeTab={metric}
          onChange={onMetric}
          ariaLabel="Activity metric"
          idBase="usage-heat"
          className={styles.tabs}
        />
        <p>
          <strong>{summary}</strong> in {dayCount} days
        </p>
      </header>
      <div className={styles.heatFrame} ref={frame}>
        {width > 0 && (
          <svg
            width={width}
            height={ROWS * pitch + BOTTOM}
            role="group"
            tabIndex={0}
            aria-label={`${summary} in ${dayCount} days. Use the arrow keys to read each ${CELL_HOURS} hours.`}
            onPointerMove={point}
            onPointerDown={point}
            onPointerLeave={() => setActive(null)}
            onKeyDown={move}
            onBlur={() => setActive(null)}
          >
            {[0, 6, 12, 18].map((hour) => (
              <text key={hour} x={0} y={(hour / CELL_HOURS + 0.5) * pitch} dy="0.35em">
                {new Date(2026, 0, 5, hour).toLocaleTimeString(locale, { hour: 'numeric' })}
              </text>
            ))}
            {days.map((day, d) => (
              <g key={day.dayMs} transform={`translate(${LEFT + d * pitch} 0)`}>
                {day.cells.map((entry, r) => {
                  if (!entry) return null;
                  const value = heatValue(entry.health, metric);
                  return (
                    <rect
                      key={entry.startMs}
                      x={GAP / 2}
                      y={r * pitch + GAP / 2}
                      width={pitch - GAP}
                      height={pitch - GAP}
                      rx={2}
                      fill={
                        value === null ? colors.empty : colorOf(heatLevel(value, steps, metric))
                      }
                    />
                  );
                })}
                {(dayCount - 1 - d) % labelEvery === 0 && (
                  <text
                    x={d === dayCount - 1 ? pitch : pitch / 2}
                    y={ROWS * pitch + 18}
                    textAnchor={d === dayCount - 1 ? 'end' : d < 2 ? 'start' : 'middle'}
                  >
                    {d === dayCount - 1
                      ? 'Today'
                      : new Date(day.dayMs).toLocaleDateString(locale, {
                          month: 'short',
                          day: 'numeric',
                        })}
                  </text>
                )}
              </g>
            ))}
            {active && cell && (
              <rect
                className={styles.heatActive}
                x={LEFT + active.day * pitch}
                y={active.row * pitch}
                width={pitch}
                height={pitch}
                rx={3}
              />
            )}
          </svg>
        )}
        {active && cell && (
          <div
            className={styles.heatTooltip}
            style={{
              left: Math.min(Math.max(tooltipLeft, 116), Math.max(116, width - 116)),
              top: (active.row + 1) * pitch + 8,
            }}
            role="status"
          >
            <div className={styles.tooltipBox}>
              <div className={styles.tooltipTitle}>{formatCell(cell, locale)}</div>
              {cell.health.calls === 0 ? (
                <div className={styles.tooltipRow}>
                  <span className={styles.tooltipName}>No requests</span>
                </div>
              ) : (
                [
                  ['Requests', formatInteger(cell.health.calls)],
                  ['Most at once', formatInteger(cell.health.peak)],
                  ['Cache hit rate', formatRate(cacheHitRate(cell.health))],
                  [
                    'Failed',
                    `${formatInteger(cell.health.failures)} (${formatRate(failureRate(cell.health))})`,
                  ],
                  ['Average latency', formatLatency(latencyMs(cell.health))],
                ].map(([name, value]) => (
                  <div key={name} className={styles.tooltipRow}>
                    <span className={styles.tooltipName}>{name}</span>
                    <span className={styles.tooltipValue}>{value}</span>
                  </div>
                ))
              )}
            </div>
          </div>
        )}
      </div>
      <ul className={styles.heatLegend} aria-label="Color scale">
        <li>
          <i style={{ background: colors.empty }} />
          No requests
        </li>
        {levels.map((level) => (
          <li key={level}>
            <i style={{ background: colorOf(level) }} />
            {level === firstLevel
              ? steps.length > 0
                ? `Under ${formatStep(steps[0])}`
                : 'Any'
              : `${formatStep(steps[level - firstLevel - 1])}${level === lastLevel ? ' or more' : '+'}`}
          </li>
        ))}
      </ul>
    </section>
  );
}
