import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import type { SharePosterPalette } from '@/shared/sharing/types';
import { formatCompactCount, formatCompactTokens } from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface TopographyActProps {
  summary: AnalyticsWrappedSummaryResponse;
  palette: SharePosterPalette;
  reducedMotion?: boolean;
  nextCue?: ReactNode;
}

interface CalendarDaySlot {
  dayIdx: number;
  date: string;
  tokens: number;
  calls: number;
  domIdx: number;
  isActive: boolean;
}

function addDaysIso(isoDate: string, delta: number): string {
  const parsed = new Date(`${isoDate}T00:00:00Z`);
  if (Number.isNaN(parsed.getTime())) return isoDate;
  parsed.setUTCDate(parsed.getUTCDate() + delta);
  return parsed.toISOString().slice(0, 10);
}

export function TopographyAct({
  summary,
  palette,
  reducedMotion = false,
  nextCue,
}: TopographyActProps) {
  const { t, i18n } = useTranslation();
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const scopeKey = `${summary.snapshot.from_ms}:${summary.snapshot.to_ms}:${summary.snapshot.scope_label}`;
  const [hoverState, setHoverState] = useState<{ key: string; value: number | null }>({
    key: scopeKey,
    value: null,
  });
  const [lockedState, setLockedState] = useState<{ key: string; value: number | null }>({
    key: scopeKey,
    value: null,
  });
  const hoverIdx = hoverState.key === scopeKey ? hoverState.value : null;
  const lockedIdx = lockedState.key === scopeKey ? lockedState.value : null;
  const setHoverIdx = (next: number | null) => setHoverState({ key: scopeKey, value: next });
  const setLockedIdx = (next: number | null | ((prev: number | null) => number | null)) =>
    setLockedState((prev) => {
      const cur = prev.key === scopeKey ? prev.value : null;
      return { key: scopeKey, value: typeof next === 'function' ? next(cur) : next };
    });

  // Build true calendar-day-indexed timeline so zero-usage gaps never compress silently.
  const slots = useMemo<CalendarDaySlot[]>(() => {
    const daily = summary.daily_series;
    if (daily.length === 0) return [];
    const sorted = [...daily].sort((a, b) => a.day_idx - b.day_idx);
    const minDay = sorted[0].day_idx;
    const maxDay = sorted[sorted.length - 1].day_idx;
    const byDay = new Map(sorted.map((item) => [item.day_idx, item]));
    const firstDate = sorted[0].date;

    const out: CalendarDaySlot[] = [];
    for (let d = minDay; d <= maxDay; d++) {
      const hit = byDay.get(d);
      if (hit) {
        out.push({
          dayIdx: d,
          date: hit.date,
          tokens: hit.tokens,
          calls: hit.calls,
          domIdx: hit.dominant_model_idx,
          isActive: hit.tokens > 0 || hit.calls > 0,
        });
      } else {
        out.push({
          dayIdx: d,
          date: addDaysIso(firstDate, d - minDay),
          tokens: 0,
          calls: 0,
          domIdx: -1,
          isActive: false,
        });
      }
    }
    return out;
  }, [summary.daily_series]);

  const peakSlotIdx = useMemo(() => {
    if (slots.length === 0) return -1;
    let best = 0;
    for (let i = 1; i < slots.length; i++) {
      if (slots[i].tokens > slots[best].tokens) best = i;
    }
    return best;
  }, [slots]);

  const inspectedIdx = hoverIdx ?? lockedIdx ?? peakSlotIdx;
  const inspectedSlot = inspectedIdx >= 0 && inspectedIdx < slots.length ? slots[inspectedIdx] : null;

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || slots.length === 0) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    let rafId = 0;
    let isVisible = true;
    const startTs = window.performance.now();

    const draw = (now: number) => {
      const tSec = reducedMotion ? 0 : Math.max(0, (now - startTs) / 1000);
      const rect = canvas.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.round(rect.width * dpr);
      canvas.height = Math.round(rect.height * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

      const w = rect.width;
      const h = rect.height;
      ctx.clearRect(0, 0, w, h);

      if (slots.length === 0) return;

      const padL = 56;
      const padR = 24;
      const padT = 36;
      const padB = 46;
      const pw = Math.max(1, w - padL - padR);
      const ph = Math.max(1, h - padT - padB);
      const maxT = Math.max(...slots.map((s) => s.tokens), 1);

      const modelColor = (idx: number) =>
        idx >= 0 ? palette.modelSeries[idx % palette.modelSeries.length] : palette.borderHairline;

      // Elevation reference hairlines
      ctx.strokeStyle = palette.borderHairline;
      ctx.lineWidth = 1;
      ctx.fillStyle = palette.inkMuted;
      ctx.font = '10px "SF Mono", ui-monospace, monospace';
      ctx.textAlign = 'right';
      ctx.textBaseline = 'middle';
      for (let i = 0; i <= 3; i++) {
        const y = padT + (ph * i) / 3;
        ctx.beginPath();
        ctx.moveTo(padL, y);
        ctx.lineTo(w - padR, y);
        ctx.stroke();
        if (i < 3) {
          ctx.fillText(
            formatCompactTokens(maxT * (1 - i / 3), i18n.language),
            padL - 8,
            y
          );
        }
      }

      const pts = slots.map((slot, idx) => ({
        x: padL + (slots.length === 1 ? pw / 2 : (idx / (slots.length - 1)) * pw),
        y: padT + ph - (slot.tokens / maxT) * ph,
        slot,
        col: modelColor(slot.domIdx),
      }));

      // Depth contour lines (50% & 75% echoes)
      if (pts.length > 1) {
        [0.5, 0.75].forEach((scale, layerIdx) => {
          ctx.beginPath();
          pts.forEach((p, i) => {
            const cy = padT + ph - (padT + ph - p.y) * scale;
            if (i === 0) ctx.moveTo(p.x, cy);
            else {
              const prev = pts[i - 1];
              const py = padT + ph - (padT + ph - prev.y) * scale;
              const mx = (prev.x + p.x) / 2;
              ctx.bezierCurveTo(mx, py, mx, cy, p.x, cy);
            }
          });
          ctx.strokeStyle = palette.borderHairline;
          ctx.globalAlpha = layerIdx === 0 ? 0.55 : 0.78;
          ctx.lineWidth = 1;
          ctx.stroke();
          ctx.globalAlpha = 1;
        });

        // Area fill
        const grad = ctx.createLinearGradient(0, padT, 0, padT + ph);
        grad.addColorStop(0, palette.glowSoft);
        grad.addColorStop(1, 'transparent');
        ctx.beginPath();
        ctx.moveTo(pts[0].x, padT + ph);
        pts.forEach((p, i) => {
          if (i === 0) ctx.lineTo(p.x, p.y);
          else {
            const prev = pts[i - 1];
            const mx = (prev.x + p.x) / 2;
            ctx.bezierCurveTo(mx, prev.y, mx, p.y, p.x, p.y);
          }
        });
        ctx.lineTo(pts[pts.length - 1].x, padT + ph);
        ctx.closePath();
        ctx.fillStyle = grad;
        ctx.fill();
      }

      // Per-day vertical stems for active days
      const stemW = Math.max(1.5, Math.min(5, (pw / Math.max(1, pts.length)) * 0.42));
      for (const p of pts) {
        if (!p.slot.isActive) continue;
        ctx.strokeStyle = p.col;
        ctx.globalAlpha = 0.28;
        ctx.lineWidth = stemW;
        ctx.beginPath();
        ctx.moveTo(p.x, padT + ph);
        ctx.lineTo(p.x, p.y);
        ctx.stroke();
      }
      ctx.globalAlpha = 1;

      // Coloured ridgeline segments (flat hairline across zero-usage gap days)
      if (pts.length === 1) {
        ctx.beginPath();
        ctx.arc(pts[0].x, pts[0].y, 5, 0, Math.PI * 2);
        ctx.fillStyle = pts[0].col;
        ctx.fill();
      } else {
        for (let i = 1; i < pts.length; i++) {
          const a = pts[i - 1];
          const b = pts[i];
          const mx = (a.x + b.x) / 2;
          ctx.beginPath();
          ctx.moveTo(a.x, a.y);
          ctx.bezierCurveTo(mx, a.y, mx, b.y, b.x, b.y);
          const bothZero = !a.slot.isActive && !b.slot.isActive;
          ctx.strokeStyle = bothZero ? palette.borderHairline : b.slot.isActive ? b.col : a.col;
          ctx.lineWidth = bothZero ? 1 : 2.3;
          ctx.stroke();
        }
      }

      // Longest streak golden rail
      const sFrom = summary.totals.longest_streak_from;
      const sTo = summary.totals.longest_streak_to;
      if (sFrom && sTo && summary.totals.longest_streak_days > 1) {
        const i0 = pts.findIndex((p) => p.slot.date >= sFrom);
        let i1 = -1;
        for (let i = pts.length - 1; i >= 0; i--) {
          if (pts[i].slot.date <= sTo) {
            i1 = i;
            break;
          }
        }
        if (i0 >= 0 && i1 >= i0) {
          const yRail = padT + ph + 10;
          ctx.strokeStyle = palette.prismAmber;
          ctx.lineWidth = 3;
          ctx.lineCap = 'round';
          ctx.beginPath();
          ctx.moveTo(pts[i0].x, yRail);
          ctx.lineTo(pts[i1].x, yRail);
          ctx.stroke();
          ctx.lineCap = 'butt';
          ctx.fillStyle = palette.inkAmber;
          ctx.font = '600 10px "SF Mono", ui-monospace, monospace';
          ctx.textAlign = 'left';
          ctx.textBaseline = 'alphabetic';
          const streakShort = t('wrapped.streak_days_short', {
            days: summary.totals.longest_streak_days,
          });
          const label = `${streakShort} (${sFrom.slice(5)}~${sTo.slice(5)})`;
          const labelX = Math.max(padL, Math.min(pts[i0].x, w - padR - ctx.measureText(label).width));
          ctx.fillText(label, labelX, yRail + 14, w - padL - padR);
        }
      }

      // Traveling CPAMP crystal pulse comet gliding along the exact cubic Bezier ridge crest
      if (!reducedMotion && pts.length > 1) {
        const sweepPos = ((tSec * 0.045) % 1) * (pts.length - 1);
        const idxLo = Math.floor(sweepPos);
        const idxHi = Math.min(pts.length - 1, idxLo + 1);
        const t = sweepPos - idxLo;
        const p0 = pts[idxLo];
        const p3 = pts[idxHi];
        const segMx = (p0.x + p3.x) / 2;
        // de Casteljau subdivision of cubic Bezier (p0, (segMx, p0.y), (segMx, p3.y), p3) on [0, t]
        const q1x = p0.x + (segMx - p0.x) * t;
        const q1y = p0.y;
        const p12x = segMx;
        const p12y = p0.y + (p3.y - p0.y) * t;
        const p23x = segMx + (p3.x - segMx) * t;
        const p23y = p3.y;
        const q2x = q1x + (p12x - q1x) * t;
        const q2y = q1y + (p12y - q1y) * t;
        const p123x = p12x + (p23x - p12x) * t;
        const p123y = p12y + (p23y - p12y) * t;
        const px = q2x + (p123x - q2x) * t;
        const py = q2y + (p123y - q2y) * t;

        const trailStart = Math.max(0, idxLo - 9);
        const trailSpan = Math.max(1, sweepPos - trailStart);
        ctx.save();
        ctx.lineCap = 'round';
        ctx.strokeStyle = palette.prismCyan;
        ctx.lineWidth = 2.6;
        for (let k = trailStart; k < idxLo; k++) {
          const a = pts[k];
          const b = pts[k + 1];
          const mx = (a.x + b.x) / 2;
          const alpha = ((k + 1 - trailStart) / trailSpan) * 0.72;
          ctx.globalAlpha = alpha;
          ctx.beginPath();
          ctx.moveTo(a.x, a.y);
          ctx.bezierCurveTo(mx, a.y, mx, b.y, b.x, b.y);
          ctx.stroke();
        }
        if (t > 0.001 && idxHi > idxLo) {
          ctx.globalAlpha = 0.72;
          ctx.beginPath();
          ctx.moveTo(p0.x, p0.y);
          ctx.bezierCurveTo(q1x, q1y, q2x, q2y, px, py);
          ctx.stroke();
        }
        ctx.globalAlpha = 0.28;
        ctx.fillStyle = palette.prismCyan;
        ctx.beginPath();
        ctx.arc(px, py, 9, 0, Math.PI * 2);
        ctx.fill();
        ctx.globalAlpha = 0.96;
        ctx.fillStyle = palette.prismCore;
        ctx.beginPath();
        ctx.arc(px, py, 3.6, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();
      }

      // Inspected day caliper, sonar beacon rings & callout
      const activeIdx = inspectedIdx >= 0 && inspectedIdx < pts.length ? inspectedIdx : peakSlotIdx;
      if (activeIdx >= 0) {
        const ap = pts[activeIdx];
        ctx.strokeStyle = palette.borderStrong;
        ctx.setLineDash([4, 4]);
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.moveTo(ap.x, padT - 4);
        ctx.lineTo(ap.x, padT + ph);
        ctx.stroke();
        ctx.setLineDash([]);

        if (!reducedMotion && ap.slot.isActive) {
          for (let ring = 0; ring < 2; ring++) {
            const p = (tSec * 0.28 + ring * 0.5) % 1;
            ctx.save();
            ctx.beginPath();
            ctx.arc(ap.x, ap.y, 5 + p * 18, 0, Math.PI * 2);
            ctx.strokeStyle = ap.col;
            ctx.globalAlpha = (1 - p) * 0.65;
            ctx.lineWidth = 1.6;
            ctx.stroke();
            ctx.restore();
          }
        }

        ctx.beginPath();
        ctx.arc(ap.x, ap.y, 4.5, 0, Math.PI * 2);
        ctx.fillStyle = ap.slot.isActive ? ap.col : palette.inkMuted;
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = palette.bgElevated;
        ctx.stroke();

        const tag = `${ap.slot.date.slice(5)} · ${formatCompactTokens(ap.slot.tokens, i18n.language)}`;
        ctx.font = '600 11px "SF Mono", ui-monospace, monospace';
        const tw = ctx.measureText(tag).width + 18;
        const tx = Math.max(padL, Math.min(w - padR - tw, ap.x - tw / 2));
        const ty = Math.max(6, ap.y - 30);
        ctx.fillStyle = palette.bgElevated;
        ctx.strokeStyle = ap.slot.isActive ? ap.col : palette.borderStrong;
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(tx, ty, tw, 22, 6);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = palette.inkPrimary;
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';
        ctx.fillText(tag, tx + tw / 2, ty + 11);
      }

      // Date ticks with >= 52px minimum horizontal separation
      ctx.fillStyle = palette.inkMuted;
      ctx.font = '10px "SF Mono", ui-monospace, monospace';
      ctx.textAlign = 'center';
      ctx.textBaseline = 'alphabetic';
      const step = Math.max(1, Math.floor(pts.length / 7));
      let lastTickX = -Infinity;
      const endTickX = pts[pts.length - 1].x;
      pts.forEach((p, i) => {
        const isLast = i === pts.length - 1;
        if (
          i === 0 ||
          isLast ||
          (i % step === 0 && p.x - lastTickX >= 52 && endTickX - p.x >= 52)
        ) {
          ctx.fillText(p.slot.date.slice(5), p.x, h - 8);
          lastTickX = p.x;
        }
      });
    };

    const tick = (now: number) => {
      if (isVisible) draw(now);
      if (!reducedMotion) {
        rafId = window.requestAnimationFrame(tick);
      }
    };

    const io =
      typeof IntersectionObserver !== 'undefined'
        ? new IntersectionObserver(
            (entries) => {
              isVisible = entries[0]?.isIntersecting ?? true;
            },
            { threshold: 0.01 }
          )
        : null;
    if (io) io.observe(canvas);

    draw(window.performance.now());
    if (!reducedMotion) {
      rafId = window.requestAnimationFrame(tick);
    }
    const ro =
      typeof ResizeObserver !== 'undefined'
        ? new ResizeObserver(() => draw(window.performance.now()))
        : null;
    if (ro) ro.observe(canvas);
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      if (io) io.disconnect();
      if (ro) ro.disconnect();
    };
  }, [i18n.language, inspectedIdx, palette, peakSlotIdx, reducedMotion, slots, summary.totals, t]);
  const resolveIndexFromPointer = (clientX: number): number | null => {
    const canvas = canvasRef.current;
    if (!canvas || slots.length === 0) return null;
    const rect = canvas.getBoundingClientRect();
    const padL = 56;
    const padR = 24;
    const pw = Math.max(1, rect.width - padL - padR);
    const ratio = Math.max(0, Math.min(1, (clientX - rect.left - padL) / pw));
    return Math.round(ratio * (slots.length - 1));
  };

  const leaderModel =
    inspectedSlot && inspectedSlot.domIdx >= 0 ? summary.models[inspectedSlot.domIdx] : null;
  const leaderColor =
    inspectedSlot && inspectedSlot.domIdx >= 0
      ? palette.modelSeries[inspectedSlot.domIdx % palette.modelSeries.length]
      : palette.inkMuted;

  return (
    <section id="act-topo" className={styles.chapter} aria-labelledby="act-topo-title">
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>01 · {t('wrapped.act01_kicker')}</div>
          <h2 id="act-topo-title" className={styles.actTitle}>
            {t('wrapped.act01_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act01_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {t('wrapped.metric_active_days')}: {summary.totals.active_days}
          <br />
          {t('wrapped.peak_day_short')}: {summary.totals.peak_day_date || '—'} (
          {formatCompactTokens(summary.totals.peak_day_tokens, i18n.language)})
        </div>
      </div>

      <div className={styles.plate}>
        {summary.models.length > 0 ? (
          <div className={styles.colorLegend} aria-label={t('wrapped.model_color_legend')}>
            {summary.models.slice(0, 6).map((m, idx) => (
              <span key={m.name} className={styles.legendItem}>
                <span
                  className={styles.legendDot}
                  style={{ background: palette.modelSeries[idx % palette.modelSeries.length] }}
                />
                <span>{m.name}</span>
              </span>
            ))}
          </div>
        ) : null}

        <canvas
          ref={canvasRef}
          className={styles.topoCanvas}
          tabIndex={0}
          role="img"
          aria-label={t('wrapped.act01_canvas_aria', {
            date: inspectedSlot?.date ?? '—',
            tokens: formatCompactTokens(inspectedSlot?.tokens ?? 0, i18n.language),
          })}
          onPointerMove={(e) => {
            if (e.pointerType !== 'touch') setHoverIdx(resolveIndexFromPointer(e.clientX));
          }}
          onPointerLeave={() => setHoverIdx(null)}
          onPointerCancel={() => setHoverIdx(null)}
          onClick={(e) => {
            const idx = resolveIndexFromPointer(e.clientX);
            if (idx !== null) {
              setHoverIdx(null);
              setLockedIdx((prev) => (prev === idx ? null : idx));
            }
          }}
          onKeyDown={(e) => {
            if (slots.length === 0) return;
            const cur = lockedIdx ?? peakSlotIdx;
            if (e.key === 'ArrowRight') {
              e.preventDefault();
              setLockedIdx(Math.min(slots.length - 1, cur + 1));
            } else if (e.key === 'ArrowLeft') {
              e.preventDefault();
              setLockedIdx(Math.max(0, cur - 1));
            } else if (e.key === 'Home') {
              e.preventDefault();
              setLockedIdx(0);
            } else if (e.key === 'End') {
              e.preventDefault();
              setLockedIdx(slots.length - 1);
            } else if (e.key === 'Escape') {
              setHoverIdx(null);
              setLockedIdx(null);
            }
          }}
        />

        <div className={styles.topoLoupe} aria-live="polite">
          <div className={styles.loupeCell}>
            <div className={styles.loupeKey}>{t('wrapped.loupe_date')}</div>
            <div className={styles.loupeVal}>
              {inspectedSlot
                ? `${inspectedSlot.date}${
                    inspectedIdx === peakSlotIdx ? ` (${t('wrapped.peak_tag')})` : ''
                  }`
                : '—'}
            </div>
          </div>
          <div className={styles.loupeCell}>
            <div className={styles.loupeKey}>{t('wrapped.loupe_tokens')}</div>
            <div className={styles.loupeVal}>
              {formatCompactTokens(inspectedSlot?.tokens ?? 0, i18n.language)}
            </div>
          </div>
          <div className={styles.loupeCell}>
            <div className={styles.loupeKey}>{t('wrapped.loupe_calls')}</div>
            <div className={styles.loupeVal}>{formatCompactCount(inspectedSlot?.calls ?? 0)}</div>
          </div>
          <div className={styles.loupeCell}>
            <div className={styles.loupeKey}>{t('wrapped.loupe_leader')}</div>
            <div className={styles.loupeVal} title={leaderModel?.name ?? ''}>
              {leaderModel ? (
                <>
                  <span style={{ color: leaderColor }}>● </span>
                  {leaderModel.name}
                </>
              ) : (
                t('wrapped.inactive_day_label')
              )}
            </div>
          </div>
        </div>

        <div className={styles.interactHint}>
          <span>{t('wrapped.topo_interact_hint')}</span>
          {lockedIdx !== null ? (
            <button
              type="button"
              className={styles.ctrlBtn}
              onClick={() => setLockedIdx(null)}
            >
              {t('wrapped.reset_to_peak')}
            </button>
          ) : null}
        </div>
      </div>
      {nextCue}
    </section>
  );
}
