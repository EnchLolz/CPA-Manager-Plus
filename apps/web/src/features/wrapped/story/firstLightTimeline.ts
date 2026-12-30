import type { AfterEnterModel, CityTowerPoint } from './storyModel';

export interface FirstLightNeedle {
  id: string;
  date: string;
  tokens: number;
  calls: number;
  heightPct: number; // 10..100
  xPct: number; // 3..97 along the horizon track
  dominantModelName: string;
  isFirst: boolean;
  isPeak: boolean;
  isLast: boolean;
  hasCrownStar: boolean;
  revealDelayMs: number;
}

export interface FirstLightStardustMote {
  id: string;
  xPct: number;
  startBottomPct: number;
  durationSec: number;
  delaySec: number;
  isAmber: boolean;
}

export interface FirstLightTimelineLayout {
  needles: FirstLightNeedle[];
  isSingleDay: boolean;
  firstNeedle: FirstLightNeedle | null;
  peakNeedle: FirstLightNeedle | null;
  lastNeedle: FirstLightNeedle | null;
  showPeakAnchor: boolean;
  showLastAnchor: boolean;
  peakNeedsOffset: boolean;
  barWidthPx: number;
  needleWidthPct: number;
  horizonStartPct: number;
  horizonEndPct: number;
  /** Smooth SVG mountain-ridge spline in viewBox "0 0 1000 220" */
  ridgePath: string;
  /** Closed aurora curtain polygon under ridgePath down to baseline y=220 */
  auroraAreaPath: string;
  /** Deterministic rising stardust motes anchored above real active peaks */
  stardustMotes: FirstLightStardustMote[];
}

const SVG_WIDTH = 1000;
const SVG_HEIGHT = 220;
const SVG_MAX_NEEDLE_H = 198;

function parseUtcDayMs(isoDate: string): number {
  const parts = isoDate.split('-').map(Number);
  if (parts.length !== 3 || parts.some((n) => !Number.isFinite(n))) return 0;
  return Date.UTC(parts[0], parts[1] - 1, parts[2]);
}

function buildSmoothSplinePaths(
  needles: readonly FirstLightNeedle[],
  dayOffsets: readonly number[]
): { ridgePath: string; auroraAreaPath: string } {
  if (needles.length < 2) {
    return { ridgePath: '', auroraAreaPath: '' };
  }

  // Insert subtle dark valley points inside real multi-day quiet gaps so rest periods read naturally
  const pts: Array<{ x: number; y: number }> = [];
  for (let i = 0; i < needles.length; i += 1) {
    const n = needles[i];
    const x = Number(((n.xPct / 100) * SVG_WIDTH).toFixed(2));
    const y = Number((SVG_HEIGHT - (n.heightPct / 100) * SVG_MAX_NEEDLE_H).toFixed(2));

    if (i > 0) {
      const gapDays = dayOffsets[i] - dayOffsets[i - 1];
      if (gapDays >= 2) {
        const prev = pts[pts.length - 1];
        const midX = Number(((prev.x + x) / 2).toFixed(2));
        const valleyY = gapDays >= 4 ? SVG_HEIGHT - 6 : SVG_HEIGHT - 16;
        pts.push({ x: midX, y: valleyY });
      }
    }
    pts.push({ x, y });
  }

  // Smooth Catmull-Rom -> cubic Bezier segments clamped vertically inside [8, SVG_HEIGHT - 2]
  const clampY = (v: number) => Math.max(8, Math.min(SVG_HEIGHT - 2, v));
  const segs: string[] = [`M ${pts[0].x} ${pts[0].y}`];
  for (let i = 0; i < pts.length - 1; i += 1) {
    const p0 = pts[Math.max(0, i - 1)];
    const p1 = pts[i];
    const p2 = pts[i + 1];
    const p3 = pts[Math.min(pts.length - 1, i + 2)];
    const tension = 0.22;
    const cp1x = Number((p1.x + (p2.x - p0.x) * tension).toFixed(2));
    const cp1y = Number(clampY(p1.y + (p2.y - p0.y) * tension).toFixed(2));
    const cp2x = Number((p2.x - (p3.x - p1.x) * tension).toFixed(2));
    const cp2y = Number(clampY(p2.y - (p3.y - p1.y) * tension).toFixed(2));
    segs.push(`C ${cp1x} ${cp1y}, ${cp2x} ${cp2y}, ${p2.x} ${p2.y}`);
  }

  const ridgePath = segs.join(' ');
  const firstPt = pts[0];
  const lastPt = pts[pts.length - 1];
  const auroraAreaPath = `${ridgePath} L ${lastPt.x} ${SVG_HEIGHT} L ${firstPt.x} ${SVG_HEIGHT} Z`;
  return { ridgePath, auroraAreaPath };
}

/**
 * Projects real active days (`model.cityTowers`) onto an expressive optical mountain ridge
 * with authentic quiet valleys, mirror-ready SVG splines, and collision-safe axis anchors.
 */
export function buildFirstLightTimeline(model: AfterEnterModel): FirstLightTimelineLayout {
  const sorted: CityTowerPoint[] = [...model.cityTowers].sort((a, b) =>
    a.date.localeCompare(b.date)
  );

  if (sorted.length === 0) {
    return {
      needles: [],
      isSingleDay: false,
      firstNeedle: null,
      peakNeedle: null,
      lastNeedle: null,
      showPeakAnchor: false,
      showLastAnchor: false,
      peakNeedsOffset: false,
      barWidthPx: 4,
      needleWidthPct: 100,
      horizonStartPct: 50,
      horizonEndPct: 50,
      ridgePath: '',
      auroraAreaPath: '',
      stardustMotes: [],
    };
  }

  if (sorted.length === 1) {
    const only = sorted[0];
    const needle: FirstLightNeedle = {
      id: only.date,
      date: only.date,
      tokens: only.tokens,
      calls: only.calls,
      heightPct: 82,
      xPct: 50,
      dominantModelName: only.dominantModelName,
      isFirst: true,
      isPeak: true,
      isLast: true,
      hasCrownStar: true,
      revealDelayMs: 140,
    };
    return {
      needles: [needle],
      isSingleDay: true,
      firstNeedle: needle,
      peakNeedle: needle,
      lastNeedle: needle,
      showPeakAnchor: false,
      showLastAnchor: false,
      peakNeedsOffset: false,
      barWidthPx: 5,
      needleWidthPct: 100,
      horizonStartPct: 26,
      horizonEndPct: 74,
      ridgePath: '',
      auroraAreaPath: '',
      stardustMotes: [
        { id: 'mote-single-0', xPct: 48.5, startBottomPct: 46, durationSec: 5.4, delaySec: -1.1, isAmber: false },
        { id: 'mote-single-1', xPct: 51.5, startBottomPct: 62, durationSec: 6.2, delaySec: -3.2, isAmber: false },
      ],
    };
  }

  const firstMs = parseUtcDayMs(sorted[0].date);
  const lastMs = parseUtcDayMs(sorted[sorted.length - 1].date);
  const spanDays = Math.max(1, Math.round((lastMs - firstMs) / 86_400_000));

  const padPct =
    sorted.length <= 3
      ? 28
      : sorted.length <= 7
        ? 18
        : sorted.length <= 16
          ? 10
          : 4;
  const usableSpan = 100 - padPct * 2;

  // Slender optical light shafts instead of chunky chart bars
  const effectiveSlots = Math.max(sorted.length, Math.min(spanDays + 1, 180));
  const barWidthPx =
    effectiveSlots <= 12
      ? 5
      : effectiveSlots <= 32
        ? 4
        : effectiveSlots <= 75
          ? 3.2
          : effectiveSlots <= 140
            ? 2.5
            : 2;

  const hasTokens = sorted.some((day) => day.tokens > 0);
  const metricOf = (d: CityTowerPoint) => (hasTokens ? d.tokens : d.calls);
  let maxVal = 0;
  let peakIndex = hasTokens ? sorted.findIndex((t) => t.isPeak && t.tokens > 0) : -1;
  sorted.forEach((t, idx) => {
    const v = metricOf(t);
    if (v > maxVal) {
      maxVal = v;
      if (peakIndex < 0) peakIndex = idx;
    }
  });
  if (peakIndex >= 0) {
    maxVal = Math.max(maxVal, metricOf(sorted[peakIndex]));
  }
  const safeMax = Math.max(1, maxVal);

  const sweepStartMs = 620;
  const sweepSpanMs = 1140;
  const dayOffsets: number[] = [];

  const needles: FirstLightNeedle[] = sorted.map((t, idx) => {
    const dayOffset = Math.max(0, Math.round((parseUtcDayMs(t.date) - firstMs) / 86_400_000));
    dayOffsets.push(dayOffset);
    const frac = spanDays > 0 ? dayOffset / spanDays : idx / Math.max(1, sorted.length - 1);
    const xPct = Number((padPct + frac * usableSpan).toFixed(3));
    const isFirst = idx === 0;
    const isLast = idx === sorted.length - 1;
    const isPeak = idx === peakIndex;

    // Expressive power curve (ratio^0.62) gives genuine valleys (10..26%) and dramatic high ridges (68..100%)
    const ratio = Math.max(0, Math.min(1, metricOf(t) / safeMax));
    let heightPct = Math.round(10 + Math.pow(ratio, 0.62) * 84);
    if (isFirst) heightPct = Math.max(heightPct, 36);
    if (isPeak) heightPct = 100;

    const revealDelayMs = isFirst
      ? 140
      : Math.round(sweepStartMs + frac * sweepSpanMs);

    return {
      id: t.date,
      date: t.date,
      tokens: t.tokens,
      calls: t.calls,
      heightPct,
      xPct,
      dominantModelName: t.dominantModelName,
      isFirst,
      isPeak,
      isLast,
      hasCrownStar: isFirst || isPeak || heightPct >= 72,
      revealDelayMs,
    };
  });

  const { ridgePath, auroraAreaPath } = buildSmoothSplinePaths(needles, dayOffsets);

  // Deterministically seed up to 8 gentle rising stardust motes above prominent ridges + first/peak lighthouses
  const sortedByHeight = [...needles].sort((a, b) => b.heightPct - a.heightPct);
  const moteSources: FirstLightNeedle[] = [];
  if (needles[0]) moteSources.push(needles[0]);
  if (needles[peakIndex] && needles[peakIndex] !== needles[0]) moteSources.push(needles[peakIndex]);
  for (const n of sortedByHeight) {
    if (moteSources.length >= 8) break;
    if (moteSources.every((s) => Math.abs(s.xPct - n.xPct) > 7)) {
      moteSources.push(n);
    }
  }
  const stardustMotes: FirstLightStardustMote[] = moteSources.map((n, idx) => ({
    id: `mote-${n.id}`,
    xPct: n.xPct,
    startBottomPct: Math.min(82, Math.max(24, n.heightPct - 8)),
    durationSec: Number((5.2 + (idx % 4) * 1.15).toFixed(2)),
    delaySec: Number((-0.7 - idx * 0.95).toFixed(2)),
    isAmber: n.isPeak && !n.isFirst,
  }));

  const firstNeedle = needles[0];
  const lastNeedle = needles[needles.length - 1];
  const peakNeedle = needles[peakIndex] ?? null;

  const showPeakAnchor = Boolean(peakNeedle && !peakNeedle.isFirst && !peakNeedle.isLast);
  const peakNeedsOffset =
    showPeakAnchor &&
    peakNeedle !== null &&
    Math.min(peakNeedle.xPct - firstNeedle.xPct, lastNeedle.xPct - peakNeedle.xPct) < 20;

  return {
    needles,
    isSingleDay: false,
    firstNeedle,
    peakNeedle,
    lastNeedle,
    showPeakAnchor,
    showLastAnchor: true,
    peakNeedsOffset,
    barWidthPx,
    needleWidthPct: (usableSpan / spanDays) * 0.6,
    horizonStartPct: padPct,
    horizonEndPct: 100 - padPct,
    ridgePath,
    auroraAreaPath,
    stardustMotes,
  };
}

/** The whole track is a hit surface, so narrow needles never obscure adjacent days. */
export function nearestFirstLightDay(needles: readonly FirstLightNeedle[], xPct: number): string | null {
  if (needles.length === 0) return null;
  let low = 0;
  let high = needles.length - 1;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (xPct <= (needles[mid].xPct + needles[mid + 1].xPct) / 2) high = mid;
    else low = mid + 1;
  }
  return needles[low].date;
}
