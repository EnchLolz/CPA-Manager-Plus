import { useEffect, useId, useMemo, useRef, useState, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { EmptyState } from '@/components/ui/EmptyState';
import { formatCompactNumber, UNAVAILABLE_COST_DISPLAY } from '@/utils/usage';
import {
  formatUsageUsd,
  type SankeyFlowLink,
  type SankeyFlowNode,
  type SankeyFlowResult,
} from '../model/cubePivot';
import styles from '../UsageAnalyticsPage.module.scss';

export interface SankeyFlowChartProps {
  flow: SankeyFlowResult;
  pricingUnavailable?: boolean;
  activeFilters: {
    model: string;
    provider: string;
    apiKeyHash: string;
  };
  onNodeClick: (node: SankeyFlowNode) => void;
}

const COLUMN_COLOR_VARS: Record<SankeyFlowNode['dimension'], string[]> = {
  apiKey: [
    'var(--sankey-col0-0)',
    'var(--sankey-col0-1)',
    'var(--sankey-col0-2)',
    'var(--sankey-col0-3)',
    'var(--sankey-col0-4)',
    'var(--sankey-col0-5)',
    'var(--sankey-col0-6)',
  ],
  model: [
    'var(--sankey-col1-0)',
    'var(--sankey-col1-1)',
    'var(--sankey-col1-2)',
    'var(--sankey-col1-3)',
    'var(--sankey-col1-4)',
    'var(--sankey-col1-5)',
    'var(--sankey-col1-6)',
  ],
  provider: [
    'var(--sankey-col2-0)',
    'var(--sankey-col2-1)',
    'var(--sankey-col2-2)',
    'var(--sankey-col2-3)',
    'var(--sankey-col2-4)',
    'var(--sankey-col2-5)',
    'var(--sankey-col2-6)',
  ],
};

const OTHER_NODE_COLOR = 'var(--sankey-other-color)';

interface PositionedNode extends SankeyFlowNode {
  x: number;
  y: number;
  width: number;
  height: number;
  color: string;
  displayLabel: string;
}

interface PositionedLink extends SankeyFlowLink {
  path: string;
  gradientId: string;
  x0: number;
  x1: number;
  sourceColor: string;
  targetColor: string;
  sourceDisplayLabel: string;
  targetDisplayLabel: string;
  involvesOther: boolean;
}

interface TooltipCoords {
  x: number;
  y: number;
}

const DEFAULT_SVG_WIDTH = 960;
const MIN_SVG_WIDTH = 640;
const TOP_PAD = 28;
const BOTTOM_PAD = 14;
const LEFT_PAD = 8;
const NODE_WIDTH = 7;
const LABEL_OFFSET_X = 10;

const isWideChar = (codePoint: number): boolean =>
  codePoint >= 0x1100 &&
  (codePoint <= 0x115f ||
    codePoint === 0x2329 ||
    codePoint === 0x232a ||
    (codePoint >= 0x2e80 && codePoint <= 0xa4cf && codePoint !== 0x303f) ||
    (codePoint >= 0xac00 && codePoint <= 0xd7a3) ||
    (codePoint >= 0xf900 && codePoint <= 0xfaff) ||
    (codePoint >= 0xfe10 && codePoint <= 0xfe19) ||
    (codePoint >= 0xfe30 && codePoint <= 0xfe6f) ||
    (codePoint >= 0xff00 && codePoint <= 0xff60) ||
    (codePoint >= 0xffe0 && codePoint <= 0xffe6) ||
    (codePoint >= 0x20000 && codePoint <= 0x3fffd));

const truncateLabel = (text: string, maxWidth = 26): string => {
  const chars = Array.from(text);
  let totalWidth = 0;
  for (const ch of chars) {
    totalWidth += isWideChar(ch.codePointAt(0) ?? 0) ? 2 : 1;
  }
  if (totalWidth <= maxWidth) return text;
  const budget = Math.max(0, maxWidth - 1);
  let width = 0;
  let out = '';
  for (const ch of chars) {
    const chWidth = isWideChar(ch.codePointAt(0) ?? 0) ? 2 : 1;
    if (width + chWidth > budget) break;
    out += ch;
    width += chWidth;
  }
  return `${out}…`;
};

const formatSankeyLabel = (label: string): string =>
  label.replace(/\(\s*(?:\.{2,}|…)([^)]+)\)/g, '(****$1)');

const formatFlowMetric = (
  metric: SankeyFlowResult['flowMetric'],
  value: number,
  pricingUnavailable: boolean
): string => {
  if (metric === 'cost') {
    return pricingUnavailable ? UNAVAILABLE_COST_DISPLAY : formatUsageUsd(value);
  }
  return formatCompactNumber(value);
};

export function SankeyFlowChart({
  flow,
  pricingUnavailable = false,
  activeFilters,
  onNodeClick,
}: SankeyFlowChartProps) {
  const { t } = useTranslation();
  const rawGradientPrefix = useId();
  const gradientPrefix = useMemo(
    () => `sankey-grad-${rawGradientPrefix.replace(/[^a-zA-Z0-9_-]/g, '')}`,
    [rawGradientPrefix]
  );

  const wrapRef = useRef<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = useState<number>(DEFAULT_SVG_WIDTH);
  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);
  const [hoveredLinkId, setHoveredLinkId] = useState<string | null>(null);
  const [tooltipCoords, setTooltipCoords] = useState<TooltipCoords | null>(null);

  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;

    const updateWidth = (nextWidth: number) => {
      if (!Number.isFinite(nextWidth) || nextWidth <= 0) return;
      const quantized = Math.max(MIN_SVG_WIDTH, Math.round(nextWidth));
      setContainerWidth((prev) => (Math.abs(prev - quantized) >= 2 ? quantized : prev));
    };

    const initialRect = el.getBoundingClientRect();
    if (initialRect.width > 0) {
      updateWidth(initialRect.width);
    }

    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      updateWidth(entry.contentRect.width);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const svgWidth = Math.max(MIN_SVG_WIDTH, containerWidth);

  const layout = useMemo(() => {
    const columns: [SankeyFlowNode[], SankeyFlowNode[], SankeyFlowNode[]] = [[], [], []];
    for (const node of flow.nodes) {
      columns[node.column].push(node);
    }

    const maxNodesInCol = Math.max(columns[0].length, columns[1].length, columns[2].length, 1);
    const svgHeight = maxNodesInCol <= 5 ? 304 : maxNodesInCol <= 7 ? 328 : 348;

    const rightLabelSpace = Math.min(184, Math.max(138, Math.round(svgWidth * 0.145)));
    const col0X = LEFT_PAD;
    const col2X = Math.max(col0X + 360, svgWidth - rightLabelSpace - NODE_WIDTH);
    const col1X = Math.round((col0X + col2X) / 2);
    const colX = [col0X, col1X, col2X] as const;

    const spanWidth = Math.max(160, col1X - col0X - NODE_WIDTH);
    const colMaxChars: [number, number, number] = [
      Math.max(20, Math.min(26, Math.floor((spanWidth * 0.48) / 7))),
      Math.max(20, Math.min(26, Math.floor((spanWidth * 0.48) / 7))),
      Math.max(16, Math.min(24, Math.floor((rightLabelSpace - LABEL_OFFSET_X - 4) / 7))),
    ];

    const usableHeight = svgHeight - TOP_PAD - BOTTOM_PAD;
    const positionedNodes: PositionedNode[] = [];
    const nodeById = new Map<string, PositionedNode>();

    columns.forEach((colNodes, colIdx) => {
      if (colNodes.length === 0) return;
      const nodeGap = colNodes.length <= 5 ? 12 : colNodes.length <= 7 ? 10 : 9;
      const totalGap = Math.max(0, colNodes.length - 1) * nodeGap;
      const available = Math.max(40, usableHeight - totalGap);
      const colSum = colNodes.reduce(
        (sum, item) => sum + (Number.isFinite(item.value) && item.value > 0 ? item.value : 0),
        0
      );
      const minNodeHeight = Math.min(5, available / Math.max(1, colNodes.length));
      const rawHeights = colNodes.map((item) => {
        const val = Number.isFinite(item.value) && item.value > 0 ? item.value : 0;
        return colSum > 0 ? Math.max(minNodeHeight, (val / colSum) * available) : minNodeHeight;
      });
      const rawTotal = rawHeights.reduce((sum, h) => sum + h, 0);
      const scale = rawTotal > 0 ? available / rawTotal : 1;

      let cursorY = TOP_PAD;
      colNodes.forEach((node, idx) => {
        const height = Math.max(4, rawHeights[idx] * scale);
        const palette = COLUMN_COLOR_VARS[node.dimension];
        const color = node.isOther ? OTHER_NODE_COLOR : palette[idx % palette.length];
        const positioned: PositionedNode = {
          ...node,
          x: colX[colIdx],
          y: cursorY,
          width: NODE_WIDTH,
          height,
          color,
          displayLabel: formatSankeyLabel(node.label),
        };
        positionedNodes.push(positioned);
        nodeById.set(node.id, positioned);
        cursorY += height + nodeGap;
      });
    });

    interface ValidLinkEntry {
      link: SankeyFlowLink;
      source: PositionedNode;
      target: PositionedNode;
    }

    const validLinks: ValidLinkEntry[] = [];
    const outgoingTotals = new Map<string, number>();
    const incomingTotals = new Map<string, number>();

    for (const link of flow.links) {
      if (!Number.isFinite(link.value) || link.value <= 0) continue;
      const source = nodeById.get(link.sourceId);
      const target = nodeById.get(link.targetId);
      if (!source || !target || source.value <= 0 || target.value <= 0) continue;
      validLinks.push({ link, source, target });
      outgoingTotals.set(source.id, (outgoingTotals.get(source.id) ?? 0) + link.value);
      incomingTotals.set(target.id, (incomingTotals.get(target.id) ?? 0) + link.value);
    }

    // Sort per-node outgoing slots by target vertical center and incoming slots by
    // source vertical center to eliminate unnecessary ribbon crossings at node ports.
    const sourceSlots = new Map<string, { top: number; bottom: number }>();
    const targetSlots = new Map<string, { top: number; bottom: number }>();

    const outBySource = new Map<string, ValidLinkEntry[]>();
    const inByTarget = new Map<string, ValidLinkEntry[]>();

    for (const entry of validLinks) {
      const outList = outBySource.get(entry.source.id);
      if (outList) outList.push(entry);
      else outBySource.set(entry.source.id, [entry]);

      const inList = inByTarget.get(entry.target.id);
      if (inList) inList.push(entry);
      else inByTarget.set(entry.target.id, [entry]);
    }

    for (const [sourceId, entries] of outBySource.entries()) {
      const source = nodeById.get(sourceId);
      const total = outgoingTotals.get(sourceId) ?? 0;
      if (!source || total <= 0) continue;

      entries.sort((a, b) => {
        const ay = a.target.y + a.target.height / 2;
        const by = b.target.y + b.target.height / 2;
        return ay - by || b.link.value - a.link.value;
      });

      const sourceBottom = source.y + source.height;
      let offset = 0;
      for (const entry of entries) {
        const sHeight = (entry.link.value / total) * source.height;
        const y0Top = Math.min(Math.max(source.y, source.y + offset), sourceBottom);
        const y0Bottom = Math.min(sourceBottom, Math.max(y0Top, y0Top + sHeight));
        sourceSlots.set(entry.link.id, { top: y0Top, bottom: y0Bottom });
        offset = Math.max(0, offset + sHeight);
      }
    }

    for (const [targetId, entries] of inByTarget.entries()) {
      const target = nodeById.get(targetId);
      const total = incomingTotals.get(targetId) ?? 0;
      if (!target || total <= 0) continue;

      entries.sort((a, b) => {
        const ay = a.source.y + a.source.height / 2;
        const by = b.source.y + b.source.height / 2;
        return ay - by || b.link.value - a.link.value;
      });

      const targetBottom = target.y + target.height;
      let offset = 0;
      for (const entry of entries) {
        const tHeight = (entry.link.value / total) * target.height;
        const y1Top = Math.min(Math.max(target.y, target.y + offset), targetBottom);
        const y1Bottom = Math.min(targetBottom, Math.max(y1Top, y1Top + tHeight));
        targetSlots.set(entry.link.id, { top: y1Top, bottom: y1Bottom });
        offset = Math.max(0, offset + tHeight);
      }
    }

    const positionedLinks: PositionedLink[] = [];
    validLinks.forEach(({ link, source, target }, idx) => {
      const sSlot = sourceSlots.get(link.id);
      const tSlot = targetSlots.get(link.id);
      if (!sSlot || !tSlot) return;

      const x0 = source.x + source.width;
      const x1 = target.x;
      const cx = (x0 + x1) / 2;

      const path = [
        `M ${x0} ${sSlot.top.toFixed(2)}`,
        `C ${cx} ${sSlot.top.toFixed(2)}, ${cx} ${tSlot.top.toFixed(2)}, ${x1} ${tSlot.top.toFixed(2)}`,
        `L ${x1} ${tSlot.bottom.toFixed(2)}`,
        `C ${cx} ${tSlot.bottom.toFixed(2)}, ${cx} ${sSlot.bottom.toFixed(2)}, ${x0} ${sSlot.bottom.toFixed(2)}`,
        'Z',
      ].join(' ');

      positionedLinks.push({
        ...link,
        path,
        gradientId: `${gradientPrefix}-${idx}`,
        x0,
        x1,
        sourceColor: source.color,
        targetColor: target.color,
        sourceDisplayLabel: source.displayLabel,
        targetDisplayLabel: target.displayLabel,
        involvesOther: source.isOther || target.isOther,
      });
    });

    return {
      svgHeight,
      colX,
      colMaxChars,
      positionedNodes,
      positionedLinks,
      nodeById,
    };
  }, [flow, gradientPrefix, svgWidth]);

  const isNodeActiveFilter = (node: SankeyFlowNode): boolean => {
    if (node.isOther || !node.filterValue) return false;
    if (node.dimension === 'apiKey') {
      return activeFilters.apiKeyHash.toLowerCase() === node.filterValue.toLowerCase();
    }
    if (node.dimension === 'model') {
      return activeFilters.model === node.filterValue;
    }
    return activeFilters.provider.toLowerCase() === node.filterValue.toLowerCase();
  };

  const connectedNodeIds = useMemo(() => {
    if (!hoveredNodeId && !hoveredLinkId) return null;
    const set = new Set<string>();
    if (hoveredNodeId) {
      set.add(hoveredNodeId);
      for (const link of flow.links) {
        if (link.sourceId === hoveredNodeId || link.targetId === hoveredNodeId) {
          set.add(link.sourceId);
          set.add(link.targetId);
        }
      }
    }
    if (hoveredLinkId) {
      const link = flow.links.find((item) => item.id === hoveredLinkId);
      if (link) {
        set.add(link.sourceId);
        set.add(link.targetId);
      }
    }
    return set;
  }, [flow.links, hoveredLinkId, hoveredNodeId]);

  const hoveredNode = useMemo(
    () => (hoveredNodeId ? layout.nodeById.get(hoveredNodeId) ?? null : null),
    [hoveredNodeId, layout.nodeById]
  );

  const hoveredLink = useMemo(
    () =>
      hoveredLinkId
        ? layout.positionedLinks.find((item) => item.id === hoveredLinkId) ?? null
        : null,
    [hoveredLinkId, layout.positionedLinks]
  );

  const updatePointerCoords = (event: MouseEvent<SVGElement>) => {
    const wrap = wrapRef.current;
    if (!wrap) return;
    const rect = wrap.getBoundingClientRect();
    setTooltipCoords({
      x: event.clientX - rect.left,
      y: event.clientY - rect.top,
    });
  };

  const clearHover = () => {
    setHoveredNodeId(null);
    setHoveredLinkId(null);
    setTooltipCoords(null);
  };

  const topMobileSummary = useMemo(() => {
    const topLink = flow.links[0];
    if (!topLink) return '';
    return `${formatSankeyLabel(topLink.sourceLabel)} → ${formatSankeyLabel(topLink.targetLabel)} (${(
      topLink.share * 100
    ).toFixed(1)}%)`;
  }, [flow.links]);

  const metricBadgeLabel = t(
    flow.flowMetric === 'cost'
      ? 'usage_analytics.col_cost'
      : flow.flowMetric === 'tokens'
        ? 'usage_analytics.col_tokens'
        : 'usage_analytics.col_requests'
  );

  if (flow.nodes.length === 0 || flow.links.length === 0) {
    return (
      <section className={`${styles.panelCard} ${styles.sankeyCard}`} data-testid="sankey-flow-card">
        <div className={`${styles.panelHeader} ${styles.sankeyHeader}`}>
          <div className={styles.panelTitleGroup}>
            <h2 className={styles.panelTitle}>{t('usage_analytics.sankey_title')}</h2>
          </div>
          <span className={styles.sankeyMetricTag}>{metricBadgeLabel}</span>
        </div>
        <EmptyState
          variant="canvas"
          title={t('usage_analytics.empty_title')}
          description={t('usage_analytics.empty_description')}
        />
      </section>
    );
  }

  const tooltipNearRight = tooltipCoords ? tooltipCoords.x > svgWidth * 0.62 : false;
  const tooltipNearTop = tooltipCoords ? tooltipCoords.y < 92 : false;

  return (
    <section className={`${styles.panelCard} ${styles.sankeyCard}`} data-testid="sankey-flow-card">
      <div className={`${styles.panelHeader} ${styles.sankeyHeader}`}>
        <div className={styles.panelTitleGroup}>
          <h2 className={styles.panelTitle}>{t('usage_analytics.sankey_title')}</h2>
        </div>
        <span className={styles.sankeyMetricTag}>{metricBadgeLabel}</span>
      </div>

      <div
        ref={wrapRef}
        className={styles.sankeySvgWrap}
        data-testid="sankey-flow-diagram"
        onMouseLeave={clearHover}
      >
        <svg
          className={styles.sankeySvg}
          width="100%"
          height={layout.svgHeight}
          viewBox={`0 0 ${svgWidth} ${layout.svgHeight}`}
          role="group"
          aria-label={t('usage_analytics.sankey_title')}
        >
          <defs>
            {layout.positionedLinks.map((link) => (
              <linearGradient
                key={link.gradientId}
                id={link.gradientId}
                gradientUnits="userSpaceOnUse"
                x1={link.x0}
                y1={0}
                x2={link.x1}
                y2={0}
              >
                <stop offset="0%" style={{ stopColor: link.sourceColor }} />
                <stop offset="100%" style={{ stopColor: link.targetColor }} />
              </linearGradient>
            ))}
          </defs>

          <text x={layout.colX[0]} y={13} className={styles.sankeyColumnTitle} textAnchor="start">
            {t('usage_analytics.sankey_col_api_key')}
          </text>
          <text x={layout.colX[1]} y={13} className={styles.sankeyColumnTitle} textAnchor="start">
            {t('usage_analytics.sankey_col_model')}
          </text>
          <text x={layout.colX[2]} y={13} className={styles.sankeyColumnTitle} textAnchor="start">
            {t('usage_analytics.sankey_col_provider')}
          </text>

          <g>
            {layout.positionedLinks.map((link) => {
              const isHighlighted =
                hoveredLinkId === link.id ||
                (hoveredNodeId !== null &&
                  (link.sourceId === hoveredNodeId || link.targetId === hoveredNodeId));
              const isDimmed =
                (hoveredNodeId !== null || hoveredLinkId !== null) && !isHighlighted;
              const baseOpacity = link.involvesOther ? 0.14 : 0.21;
              return (
                <path
                  key={link.id}
                  d={link.path}
                  fill={`url(#${link.gradientId})`}
                  className={styles.sankeyLink}
                  fillOpacity={isHighlighted ? 0.56 : isDimmed ? 0.05 : baseOpacity}
                  onMouseEnter={(event) => {
                    setHoveredLinkId(link.id);
                    setHoveredNodeId(null);
                    updatePointerCoords(event);
                  }}
                  onMouseMove={updatePointerCoords}
                  onMouseLeave={() => setHoveredLinkId(null)}
                >
                  <title>
                    {`${link.sourceDisplayLabel} → ${link.targetDisplayLabel}: ${formatFlowMetric(
                      flow.flowMetric,
                      link.value,
                      pricingUnavailable
                    )} (${(link.share * 100).toFixed(1)}%)`}
                  </title>
                </path>
              );
            })}
          </g>

          <g>
            {layout.positionedNodes.map((node) => {
              const clickable = !node.isOther && Boolean(node.filterValue);
              const isActive = isNodeActiveFilter(node);
              const isDimmed =
                connectedNodeIds !== null && !connectedNodeIds.has(node.id);
              const labelX = node.x + node.width + LABEL_OFFSET_X;
              const labelY = node.y + node.height / 2;
              const radius = Math.min(2.5, node.height / 2);
              const maxChars = layout.colMaxChars[node.column];

              return (
                <g
                  key={node.id}
                  className={clickable ? styles.sankeyNodeClickable : styles.sankeyNode}
                  opacity={isDimmed ? 0.34 : 1}
                  role={clickable ? 'button' : undefined}
                  tabIndex={clickable ? 0 : undefined}
                  aria-pressed={clickable ? isActive : undefined}
                  aria-label={
                    clickable
                      ? `${node.displayLabel} (${(node.share * 100).toFixed(1)}%)`
                      : undefined
                  }
                  onMouseEnter={(event) => {
                    setHoveredNodeId(node.id);
                    setHoveredLinkId(null);
                    updatePointerCoords(event);
                  }}
                  onMouseMove={updatePointerCoords}
                  onMouseLeave={() => setHoveredNodeId(null)}
                  onFocus={() => {
                    setHoveredNodeId(node.id);
                    setHoveredLinkId(null);
                  }}
                  onBlur={() => setHoveredNodeId(null)}
                  onClick={() => {
                    if (clickable) onNodeClick(node);
                  }}
                  onKeyDown={(event) => {
                    if (!clickable) return;
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault();
                      onNodeClick(node);
                    }
                  }}
                >
                  <rect
                    x={node.x}
                    y={node.y}
                    width={node.width}
                    height={node.height}
                    rx={radius}
                    ry={radius}
                    style={{ fill: node.color }}
                    stroke={isActive ? 'var(--text-primary)' : 'none'}
                    strokeWidth={isActive ? 1.5 : 0}
                  />
                  <text
                    x={labelX}
                    y={labelY}
                    dy="0.35em"
                    textAnchor="start"
                    className={
                      node.isOther
                        ? `${styles.sankeyNodeLabel} ${styles.sankeyNodeLabelMuted}`
                        : styles.sankeyNodeLabel
                    }
                  >
                    {truncateLabel(node.displayLabel, maxChars)}
                  </text>
                  <title>
                    {`${node.displayLabel}: ${formatFlowMetric(
                      flow.flowMetric,
                      node.value,
                      pricingUnavailable
                    )} (${(node.share * 100).toFixed(1)}%)`}
                  </title>
                </g>
              );
            })}
          </g>
        </svg>

        {(hoveredNode || hoveredLink) && (
          <div
            className={`${styles.sankeyTooltip} ${
              tooltipNearRight ? styles.sankeyTooltipLeft : ''
            } ${tooltipNearTop ? styles.sankeyTooltipBelow : ''}`}
            data-testid="sankey-tooltip"
            role="status"
            style={
              tooltipCoords
                ? { left: `${Math.round(tooltipCoords.x)}px`, top: `${Math.round(tooltipCoords.y)}px` }
                : { left: '50%', top: '16px' }
            }
          >
            {hoveredLink ? (
              <>
                <div className={styles.sankeyTooltipHeader}>
                  <span
                    className={styles.sankeyTooltipDot}
                    style={{ background: hoveredLink.sourceColor }}
                  />
                  <span className={styles.sankeyTooltipTitle}>
                    {`${hoveredLink.sourceDisplayLabel} → ${hoveredLink.targetDisplayLabel}`}
                  </span>
                </div>
                <div className={styles.sankeyTooltipStats}>
                  <strong>
                    {formatFlowMetric(flow.flowMetric, hoveredLink.value, pricingUnavailable)}
                  </strong>
                  <span>{`${(hoveredLink.share * 100).toFixed(1)}%`}</span>
                  <span>
                    {`${formatCompactNumber(hoveredLink.calls)} ${t('usage_analytics.requests_unit')}`}
                  </span>
                </div>
              </>
            ) : hoveredNode ? (
              <>
                <div className={styles.sankeyTooltipHeader}>
                  <span
                    className={styles.sankeyTooltipDot}
                    style={{ background: hoveredNode.color }}
                  />
                  <span className={styles.sankeyTooltipTitle}>{hoveredNode.displayLabel}</span>
                </div>
                <div className={styles.sankeyTooltipStats}>
                  <strong>
                    {formatFlowMetric(flow.flowMetric, hoveredNode.value, pricingUnavailable)}
                  </strong>
                  <span>{`${(hoveredNode.share * 100).toFixed(1)}%`}</span>
                  <span>
                    {`${formatCompactNumber(hoveredNode.calls)} ${t('usage_analytics.requests_unit')}`}
                  </span>
                </div>
                {!hoveredNode.isOther && Boolean(hoveredNode.filterValue) && (
                  <div className={styles.sankeyTooltipHint}>
                    {t('usage_analytics.sankey_subtitle')}
                  </div>
                )}
              </>
            ) : null}
          </div>
        )}
      </div>

      <div className={styles.sankeyMobileNote} data-testid="sankey-mobile-note">
        <span>{t('usage_analytics.sankey_mobile_notice')}</span>
        {topMobileSummary ? <strong>{topMobileSummary}</strong> : null}
      </div>
    </section>
  );
}
