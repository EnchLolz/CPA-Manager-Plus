import type { CSSProperties } from 'react';
import styles from './Skeleton.module.scss';

export type SkeletonRadius = 'xs' | 'sm' | 'md' | 'lg' | 'pill';

export type SkeletonProps = {
  width?: number | string;
  height?: number | string;
  radius?: SkeletonRadius;
  row?: number;
  className?: string;
};

export type MetricSummaryGridSkeletonProps = {
  count?: number;
  columns?: number;
  compact?: boolean;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
};

export type WorkspaceTableSkeletonProps = {
  rows?: number;
  columns?: number;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
};

export type WorkspaceCardsSkeletonProps = {
  count?: number;
  columns?: number;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
};

export type ConfigSectionSkeletonProps = {
  sections?: number;
  rowsPerSection?: number;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
};

export type ChartCardSkeletonVariant = 'chart' | 'list' | 'matrix';

export type ChartCardSkeletonProps = {
  height?: number;
  lines?: number;
  variant?: ChartCardSkeletonVariant;
  bare?: boolean;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
};

type SkeletonStyle = CSSProperties & {
  '--skeleton-row'?: string;
};

type SkeletonRootStyle = CSSProperties & {
  '--skeleton-columns'?: string;
  '--skeleton-chart-height'?: string;
  '--skeleton-lines'?: string;
};

const radiusClassName: Record<SkeletonRadius, string> = {
  xs: styles.radiusXs,
  sm: styles.radiusSm,
  md: styles.radiusMd,
  lg: styles.radiusLg,
  pill: styles.radiusPill,
};

const METRIC_LABEL_WIDTHS = ['58%', '46%', '64%', '52%', '60%', '48%'] as const;
const METRIC_VALUE_WIDTHS = ['76%', '64%', '82%', '70%', '78%', '60%'] as const;
const METRIC_META_WIDTHS = ['54%', '68%', '48%', '62%', '52%', '66%'] as const;

const TABLE_HEADER_WIDTHS = ['48%', '58%', '42%', '64%', '52%', '46%'] as const;
const TABLE_CELL_WIDTHS = [
  ['72%', '56%', '64%', '48%', '58%', '66%'],
  ['64%', '62%', '52%', '58%', '48%', '70%'],
  ['78%', '48%', '68%', '54%', '62%', '52%'],
  ['58%', '70%', '56%', '66%', '52%', '60%'],
] as const;

const CARD_TITLE_WIDTHS = ['68%', '56%', '74%', '62%', '70%', '52%'] as const;
const CARD_SUBTITLE_WIDTHS = ['42%', '36%', '48%', '32%', '44%', '38%'] as const;
const CARD_ROW_LABEL_WIDTHS = ['30%', '38%', '26%', '34%'] as const;
const CARD_ROW_VALUE_WIDTHS = ['42%', '32%', '48%', '36%'] as const;

const CONFIG_TITLE_WIDTHS = ['36%', '30%'] as const;
const CONFIG_DESCRIPTION_WIDTHS = ['58%', '48%'] as const;
const CONFIG_ROW_LABEL_WIDTHS = ['34%', '42%', '28%', '38%'] as const;
const CONFIG_ROW_DESCRIPTION_WIDTHS = ['52%', '44%', '60%', '48%'] as const;
const CONFIG_CONTROL_WIDTHS = [96, 72, 112, 84] as const;

const CHART_BAR_HEIGHTS = [46, 68, 54, 82, 62, 74, 50, 66] as const;
const CHART_LIST_LABEL_WIDTHS = ['64%', '52%', '72%', '58%', '68%', '48%'] as const;
const CHART_LIST_VALUE_WIDTHS = [56, 72, 48, 64] as const;

const pick = <T,>(values: readonly T[], index: number): T => values[index % values.length];

const normalizeCount = (value: number, fallback = 0) => {
  if (!Number.isFinite(value)) return fallback;
  return Math.max(0, Math.floor(value));
};

const joinClassNames = (...values: Array<string | false | undefined | null>) =>
  values.filter(Boolean).join(' ');

const buildStatusProps = ({
  baseClassName,
  className,
  testId,
  label,
  immediate,
}: {
  baseClassName: string;
  className?: string;
  testId?: string;
  label?: string;
  immediate?: boolean;
}) => ({
  className: joinClassNames(
    baseClassName,
    styles.reveal,
    immediate ? styles.revealImmediate : '',
    className
  ),
  role: 'status' as const,
  'aria-busy': true as const,
  'aria-label': label || 'Loading',
  'data-testid': testId,
  'data-skeleton-immediate': immediate ? 'true' : undefined,
});

export function Skeleton({
  width,
  height,
  radius = 'sm',
  row = 0,
  className,
}: SkeletonProps) {
  const style: SkeletonStyle = {
    ...(width !== undefined ? { width } : null),
    ...(height !== undefined ? { height } : null),
    '--skeleton-row': String(row),
  };

  return (
    <span
      className={joinClassNames(styles.skeleton, radiusClassName[radius], className)}
      style={style}
      aria-hidden="true"
      data-skeleton-bar="true"
    />
  );
}

export function MetricSummaryGridSkeleton({
  count = 6,
  columns = 6,
  compact = false,
  className,
  testId = 'metric-summary-grid-skeleton',
  label,
  immediate = false,
}: MetricSummaryGridSkeletonProps) {
  const total = normalizeCount(count);
  const columnCount = Math.max(1, normalizeCount(columns, 6));
  const rootStyle: SkeletonRootStyle = { '--skeleton-columns': String(columnCount) };

  return (
    <div
      {...buildStatusProps({
        baseClassName: joinClassNames(
          styles.metricGrid,
          compact ? styles.metricGridCompact : ''
        ),
        className,
        testId,
        label,
        immediate,
      })}
      style={rootStyle}
      data-skeleton-compact={compact ? 'true' : undefined}
    >
      {Array.from({ length: total }, (_, index) => {
        const row = index % columnCount;
        return (
          <div
            key={index}
            className={joinClassNames(
              styles.metricCard,
              compact ? styles.metricCardCompact : ''
            )}
            data-skeleton-metric-card="true"
          >
            <div className={styles.metricHeader}>
              <Skeleton
                width={compact ? 24 : 28}
                height={compact ? 24 : 28}
                radius="sm"
                row={row}
              />
              <Skeleton
                width={pick(METRIC_LABEL_WIDTHS, index)}
                height={compact ? 9 : 11}
                radius="xs"
                row={row}
              />
            </div>
            <div className={styles.metricBody}>
              <Skeleton
                width={pick(METRIC_VALUE_WIDTHS, index)}
                height={compact ? 18 : 24}
                radius="sm"
                row={row}
              />
              <Skeleton
                width={pick(METRIC_META_WIDTHS, index)}
                height={compact ? 8 : 10}
                radius="xs"
                row={row}
              />
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function WorkspaceTableSkeleton({
  rows = 6,
  columns = 5,
  className,
  testId = 'workspace-table-skeleton',
  label,
  immediate = false,
}: WorkspaceTableSkeletonProps) {
  const rowCount = normalizeCount(rows);
  const columnCount = Math.max(1, normalizeCount(columns, 5));
  const rootStyle: SkeletonRootStyle = { '--skeleton-columns': String(columnCount) };

  return (
    <div
      {...buildStatusProps({
        baseClassName: styles.workspaceTable,
        className,
        testId,
        label,
        immediate,
      })}
      style={rootStyle}
    >
      <div className={styles.tableHeader} data-skeleton-table-header="true">
        {Array.from({ length: columnCount }, (_, columnIndex) => (
          <div key={columnIndex} className={styles.tableCell}>
            <Skeleton
              width={pick(TABLE_HEADER_WIDTHS, columnIndex)}
              height={8}
              radius="xs"
              row={0}
            />
          </div>
        ))}
      </div>
      {Array.from({ length: rowCount }, (_, rowIndex) => (
        <div key={rowIndex} className={styles.tableRow} data-skeleton-table-row="true">
          {Array.from({ length: columnCount }, (_, columnIndex) => (
            <div key={columnIndex} className={styles.tableCell}>
              <Skeleton
                width={pick(pick(TABLE_CELL_WIDTHS, rowIndex), columnIndex)}
                height={10}
                radius="xs"
                row={rowIndex}
              />
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

export function WorkspaceCardsSkeleton({
  count = 6,
  columns = 3,
  className,
  testId = 'workspace-cards-skeleton',
  label,
  immediate = false,
}: WorkspaceCardsSkeletonProps) {
  const total = normalizeCount(count);
  const columnCount = Math.max(1, normalizeCount(columns, 3));
  const rootStyle: SkeletonRootStyle = { '--skeleton-columns': String(columnCount) };

  return (
    <div
      {...buildStatusProps({
        baseClassName: styles.workspaceCards,
        className,
        testId,
        label,
        immediate,
      })}
      style={rootStyle}
    >
      {Array.from({ length: total }, (_, index) => {
        const row = Math.floor(index / columnCount);
        return (
          <div
            key={index}
            className={styles.workspaceCard}
            data-skeleton-workspace-card="true"
          >
            <div className={styles.workspaceCardHeader}>
              <Skeleton width={36} height={36} radius="sm" row={row} />
              <div className={styles.workspaceCardHeading}>
                <Skeleton
                  width={pick(CARD_TITLE_WIDTHS, index)}
                  height={12}
                  radius="xs"
                  row={row}
                />
                <Skeleton
                  width={pick(CARD_SUBTITLE_WIDTHS, index)}
                  height={9}
                  radius="xs"
                  row={row}
                />
              </div>
              <Skeleton width={44} height={18} radius="pill" row={row} />
            </div>
            <div className={styles.workspaceCardBody}>
              {Array.from({ length: 3 }, (_, rowIndex) => (
                <div key={rowIndex} className={styles.workspaceCardMetric}>
                  <Skeleton
                    width={pick(CARD_ROW_LABEL_WIDTHS, index + rowIndex)}
                    height={10}
                    radius="xs"
                    row={row}
                  />
                  <Skeleton
                    width={pick(CARD_ROW_VALUE_WIDTHS, index + rowIndex)}
                    height={10}
                    radius="xs"
                    row={row}
                  />
                </div>
              ))}
            </div>
            <div className={styles.workspaceCardFooter}>
              <Skeleton width={82} height={28} radius="sm" row={row} />
              <Skeleton width={64} height={28} radius="sm" row={row} />
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function ConfigSectionSkeleton({
  sections = 2,
  rowsPerSection = 4,
  className,
  testId = 'config-section-skeleton',
  label,
  immediate = false,
}: ConfigSectionSkeletonProps) {
  const sectionCount = normalizeCount(sections);
  const rowCount = normalizeCount(rowsPerSection);

  return (
    <div
      {...buildStatusProps({
        baseClassName: styles.configSections,
        className,
        testId,
        label,
        immediate,
      })}
    >
      {Array.from({ length: sectionCount }, (_, sectionIndex) => (
        <div
          key={sectionIndex}
          className={styles.configCard}
          data-skeleton-config-section="true"
        >
          <div className={styles.configHeader}>
            <div className={styles.configHeaderText}>
              <Skeleton
                width={pick(CONFIG_TITLE_WIDTHS, sectionIndex)}
                height={14}
                radius="xs"
                row={sectionIndex}
              />
              <Skeleton
                width={pick(CONFIG_DESCRIPTION_WIDTHS, sectionIndex)}
                height={10}
                radius="xs"
                row={sectionIndex}
              />
            </div>
            <Skeleton width={64} height={24} radius="sm" row={sectionIndex} />
          </div>
          <div className={styles.configRows}>
            {Array.from({ length: rowCount }, (_, rowIndex) => {
              const row = sectionIndex * rowCount + rowIndex;
              return (
                <div
                  key={rowIndex}
                  className={styles.configRow}
                  data-skeleton-config-row="true"
                >
                  <div className={styles.configRowText}>
                    <Skeleton
                      width={pick(CONFIG_ROW_LABEL_WIDTHS, rowIndex)}
                      height={11}
                      radius="xs"
                      row={row}
                    />
                    <Skeleton
                      width={pick(CONFIG_ROW_DESCRIPTION_WIDTHS, rowIndex)}
                      height={9}
                      radius="xs"
                      row={row}
                    />
                  </div>
                  <Skeleton
                    width={pick(CONFIG_CONTROL_WIDTHS, rowIndex)}
                    height={28}
                    radius="sm"
                    row={row}
                  />
                </div>
              );
            })}
          </div>
        </div>
      ))}
    </div>
  );
}

export function ChartCardSkeleton({
  height = 220,
  lines = 4,
  variant = 'chart',
  bare = false,
  className,
  testId = 'chart-card-skeleton',
  label,
  immediate = false,
}: ChartCardSkeletonProps) {
  const lineCount = Math.max(1, normalizeCount(lines, 4));
  const resolvedHeight = Number.isFinite(height) && height > 0 ? height : 220;
  const rootStyle: SkeletonRootStyle = {
    '--skeleton-chart-height': `${resolvedHeight}px`,
    '--skeleton-lines': String(lineCount),
  };

  return (
    <div
      {...buildStatusProps({
        baseClassName: joinClassNames(styles.chartCard, bare ? styles.chartCardBare : ''),
        className,
        testId,
        label,
        immediate,
      })}
      style={rootStyle}
      data-skeleton-variant={variant}
      data-skeleton-bare={bare ? 'true' : undefined}
    >
      {!bare ? (
        <div className={styles.chartHeader} data-skeleton-chart-header="true">
          <Skeleton width="34%" height={12} radius="xs" row={0} />
          <Skeleton width={64} height={20} radius="pill" row={0} />
        </div>
      ) : null}
      <div className={styles.chartBody}>
        {variant === 'chart' ? (
          <div className={styles.chartPlot} data-skeleton-chart-plot="true">
            <div className={styles.chartGrid}>
              {Array.from({ length: lineCount }, (_, index) => (
                <Skeleton
                  key={index}
                  width="100%"
                  height={1}
                  radius="xs"
                  row={index}
                  className={styles.chartGridLine}
                />
              ))}
            </div>
            <div className={styles.chartBars}>
              {CHART_BAR_HEIGHTS.map((barHeight, index) => (
                <Skeleton
                  key={index}
                  width="100%"
                  height={`${barHeight}%`}
                  radius="xs"
                  row={index % lineCount}
                  className={styles.chartBar}
                />
              ))}
            </div>
          </div>
        ) : null}

        {variant === 'list' ? (
          <div className={styles.listRows}>
            {Array.from({ length: lineCount }, (_, index) => (
              <div key={index} className={styles.listRow} data-skeleton-list-row="true">
                <Skeleton width={10} height={10} radius="pill" row={index} />
                <div className={styles.listRowText}>
                  <Skeleton
                    width={pick(CHART_LIST_LABEL_WIDTHS, index)}
                    height={10}
                    radius="xs"
                    row={index}
                  />
                </div>
                <Skeleton
                  width={pick(CHART_LIST_VALUE_WIDTHS, index)}
                  height={10}
                  radius="xs"
                  row={index}
                />
              </div>
            ))}
          </div>
        ) : null}

        {variant === 'matrix' ? (
          <div className={styles.matrixGrid} data-skeleton-matrix="true">
            {Array.from({ length: lineCount * 6 }, (_, index) => (
              <Skeleton
                key={index}
                radius="sm"
                row={Math.floor(index / 6)}
                className={styles.matrixCell}
              />
            ))}
          </div>
        ) : null}
      </div>
    </div>
  );
}
