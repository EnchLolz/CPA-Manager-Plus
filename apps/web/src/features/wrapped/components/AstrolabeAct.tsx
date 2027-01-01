import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import type { SharePosterPalette } from '@/shared/sharing/types';
import { formatCompactCount, formatCompactTokens, formatHourLabel } from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface AstrolabeActProps {
  summary: AnalyticsWrappedSummaryResponse;
  palette: SharePosterPalette;
  reducedMotion?: boolean;
  nextCue?: ReactNode;
}

interface AstroSelection {
  hour: number;
  dayIdx: number | null;
  tokens: number;
  calls: number | null;
  modelIdx: number | null;
}

function getDialGeometry(width: number, height: number) {
  const isNarrow = width < 380;
  const outerR = Math.max(
    76,
    Math.min(width / 2 - (isNarrow ? 46 : 56), height / 2 - (isNarrow ? 34 : 40))
  );
  const innerR = outerR * (isNarrow ? 0.44 : 0.39);
  return { isNarrow, outerR, innerR };
}

export function AstrolabeAct({
  summary,
  palette,
  reducedMotion = false,
  nextCue,
}: AstrolabeActProps) {
  const { t, i18n } = useTranslation();
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const readoutRef = useRef<HTMLDivElement | null>(null);
  const scopeKey = `${summary.snapshot.from_ms}:${summary.snapshot.to_ms}:${summary.snapshot.scope_label}`;
  const [hoverState, setHoverState] = useState<{ key: string; value: AstroSelection | null }>({
    key: scopeKey,
    value: null,
  });
  const [lockedState, setLockedState] = useState<{ key: string; value: AstroSelection | null }>({
    key: scopeKey,
    value: null,
  });
  const hoverSel = hoverState.key === scopeKey ? hoverState.value : null;
  const lockedSel = lockedState.key === scopeKey ? lockedState.value : null;
  const setHoverSel = (next: AstroSelection | null) =>
    setHoverState({ key: scopeKey, value: next });
  const setLockedSel = (
    next: AstroSelection | null | ((prev: AstroSelection | null) => AstroSelection | null)
  ) =>
    setLockedState((prev) => {
      const cur = prev.key === scopeKey ? prev.value : null;
      return { key: scopeKey, value: typeof next === 'function' ? next(cur) : next };
    });

  const hourlyAgg = useMemo(() => {
    const calls = Array<number>(24).fill(0);
    const tokens = Array<number>(24).fill(0);
    summary.hourly_distribution.forEach((c, h) => {
      if (h >= 0 && h < 24) calls[h] = c;
    });
    for (const [, hr, , tok] of summary.hourly_activity) {
      if (hr >= 0 && hr < 24) tokens[hr] += tok;
    }
    return { calls, tokens };
  }, [summary.hourly_activity, summary.hourly_distribution]);

  const dayDateByIdx = useMemo(
    () => new Map(summary.daily_series.map((d) => [d.day_idx, d.date])),
    [summary.daily_series]
  );

  const dayRange = useMemo(() => {
    if (summary.hourly_activity.length === 0) return { minDay: 0, maxDay: 0, span: 1, maxTok: 1 };
    let minDay = summary.hourly_activity[0][0];
    let maxDay = summary.hourly_activity[0][0];
    let maxTok = 1;
    for (const [d, , , tok] of summary.hourly_activity) {
      if (d < minDay) minDay = d;
      if (d > maxDay) maxDay = d;
      if (tok > maxTok) maxTok = tok;
    }
    return { minDay, maxDay, span: Math.max(1, maxDay - minDay + 1), maxTok };
  }, [summary.hourly_activity]);

  const activeSel = hoverSel ?? lockedSel;
  const activeHour = activeSel?.hour ?? summary.totals.peak_hour;

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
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

      const cx = w / 2;
      const cy = h / 2;
      const { isNarrow, outerR, innerR } = getDialGeometry(w, h);
      const readout = readoutRef.current;
      if (readout) {
        // Fit the corners of the three-line readout inside the ring, not just its centerline.
        const width = `${Math.floor(Math.sqrt(2) * (innerR - 3))}px`;
        if (readout.style.width !== width) readout.style.width = width;
      }

      // Midnight twilight wedge (00:00..06:00)
      ctx.save();
      ctx.beginPath();
      ctx.moveTo(cx, cy);
      ctx.arc(cx, cy, outerR, -Math.PI / 2, 0);
      ctx.closePath();
      ctx.fillStyle = palette.glowSoft;
      ctx.fill();
      ctx.restore();

      // Guide rings
      [0.35, 0.57, 0.79, 1.0].forEach((ratio, idx) => {
        ctx.beginPath();
        ctx.arc(cx, cy, innerR + (outerR - innerR) * ratio, 0, Math.PI * 2);
        ctx.strokeStyle = palette.borderHairline;
        ctx.lineWidth = idx === 3 ? 1.2 : 0.7;
        ctx.stroke();
      });

      // Outer horological bezel + 60 ticks
      ctx.beginPath();
      ctx.arc(cx, cy, outerR + 10, 0, Math.PI * 2);
      ctx.strokeStyle = palette.borderHairline;
      ctx.lineWidth = 1;
      ctx.stroke();

      for (let i = 0; i < 60; i++) {
        const a = (i / 60) * Math.PI * 2 - Math.PI / 2;
        const major = i % 5 === 0;
        const r1 = outerR + (major ? 2 : 5);
        const r2 = outerR + 10;
        ctx.beginPath();
        ctx.moveTo(cx + Math.cos(a) * r1, cy + Math.sin(a) * r1);
        ctx.lineTo(cx + Math.cos(a) * r2, cy + Math.sin(a) * r2);
        ctx.strokeStyle = major ? palette.borderStrong : palette.borderHairline;
        ctx.lineWidth = major ? 1.4 : 0.8;
        ctx.stroke();
      }

      // Live CPAMP radar sweep beam & sector glow
      const hourArc = (Math.PI * 2) / 24;
      const radarAngle = ((tSec * 0.30) % (Math.PI * 2)) - Math.PI / 2;
      if (!reducedMotion) {
        const fanSlices = 14;
        const fanSpan = 0.58;
        for (let i = 0; i < fanSlices; i++) {
          const frac = i / fanSlices;
          const a0 = radarAngle - fanSpan * (1 - frac);
          const a1 = radarAngle - fanSpan * (1 - (i + 1) / fanSlices);
          ctx.beginPath();
          ctx.arc(cx, cy, outerR, a0, a1);
          ctx.arc(cx, cy, innerR, a1, a0, true);
          ctx.closePath();
          ctx.fillStyle = i > fanSlices - 4 ? palette.prismCyan : palette.prismCore;
          ctx.globalAlpha = frac * frac * 0.22;
          ctx.fill();
        }
        ctx.globalAlpha = 0.72;
        ctx.strokeStyle = palette.prismCyan;
        ctx.lineWidth = 1.6;
        ctx.beginPath();
        ctx.moveTo(cx + Math.cos(radarAngle) * innerR, cy + Math.sin(radarAngle) * innerR);
        ctx.lineTo(cx + Math.cos(radarAngle) * outerR, cy + Math.sin(radarAngle) * outerR);
        ctx.stroke();
        ctx.globalAlpha = 1;
      }

      // Highlighted hour spoke
      if (activeSel) {
        const ha0 = activeSel.hour * hourArc - Math.PI / 2;
        const ha1 = (activeSel.hour + 1) * hourArc - Math.PI / 2;
        ctx.beginPath();
        ctx.arc(cx, cy, outerR, ha0, ha1);
        ctx.arc(cx, cy, innerR, ha1, ha0, true);
        ctx.closePath();
        ctx.fillStyle = palette.glowSoft;
        ctx.fill();
      }

      // Radial jewel arcs (with reactive shimmer boost as radar sweeps past)
      const lw = Math.max(1.8, Math.min(5.2, ((outerR - innerR) / dayRange.span) * 0.76));
      for (const [dayIdx, hr, mIdx, tok] of summary.hourly_activity) {
        const tNorm = (dayIdx - dayRange.minDay + 0.5) / dayRange.span;
        const r = innerR + 4 + tNorm * (outerR - innerR - 8);
        const a0 = hr * hourArc - Math.PI / 2 + 0.018;
        const a1 = (hr + 1) * hourArc - Math.PI / 2 - 0.018;
        const intensity = Math.pow(tok / dayRange.maxTok, 0.42);
        const isHot =
          activeSel !== null &&
          activeSel.hour === hr &&
          (activeSel.dayIdx === null || activeSel.dayIdx === dayIdx);

        let sweepBoost = 0;
        if (!reducedMotion) {
          const midA = (a0 + a1) / 2;
          let delta = (radarAngle - midA) % (Math.PI * 2);
          if (delta < 0) delta += Math.PI * 2;
          if (delta < 0.75) {
            sweepBoost = (1 - delta / 0.75) * 0.32;
          }
        }

        ctx.beginPath();
        ctx.arc(cx, cy, r, a0, a1);
        ctx.strokeStyle =
          isHot && activeSel?.dayIdx !== null
            ? palette.inkPrimary
            : palette.modelSeries[Math.max(0, mIdx) % palette.modelSeries.length];
        ctx.globalAlpha = isHot ? 1 : Math.min(1, 0.26 + intensity * 0.7 + sweepBoost);
        ctx.lineWidth = isHot && activeSel?.dayIdx !== null ? lw + 2 : lw + sweepBoost * 2.2;
        ctx.stroke();
      }
      ctx.globalAlpha = 1;

      // Inner aperture mask with subtle breathing CPAMP core ring
      ctx.beginPath();
      ctx.arc(cx, cy, innerR - 2, 0, Math.PI * 2);
      ctx.fillStyle = palette.bgElevated;
      ctx.fill();
      ctx.strokeStyle = reducedMotion ? palette.borderStrong : palette.prismCore;
      ctx.globalAlpha = reducedMotion ? 1 : 0.52 + 0.38 * (0.5 + 0.5 * Math.sin(tSec * 1.1));
      ctx.lineWidth = 1.4;
      ctx.stroke();
      ctx.globalAlpha = 1;

      // Cardinal clock markers guaranteed inside bounds
      ctx.font = `600 ${isNarrow ? 9.5 : 11}px "SF Mono", ui-monospace, monospace`;
      ctx.fillStyle = palette.inkSecondary;
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';
      const lblR = outerR + (isNarrow ? 20 : 25);
      const cardinals: Array<[string, number]> = [
        ['00:00', -Math.PI / 2],
        ['06:00', 0],
        ['12:00', Math.PI / 2],
        ['18:00', Math.PI],
      ];
      for (const [txt, a] of cardinals) {
        const rx = Math.abs(Math.cos(a)) > 0.5 ? lblR + (isNarrow ? 6 : 10) : lblR;
        ctx.fillText(txt, cx + Math.cos(a) * rx, cy + Math.sin(a) * lblR);
      }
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
  }, [activeSel, dayRange, palette, reducedMotion, summary.hourly_activity]);
  const resolvePointerSelection = (clientX: number, clientY: number): AstroSelection | null => {
    const canvas = canvasRef.current;
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    const mx = clientX - rect.left - rect.width / 2;
    const my = clientY - rect.top - rect.height / 2;
    const dist = Math.hypot(mx, my);
    const { outerR, innerR } = getDialGeometry(rect.width, rect.height);

    if (dist < innerR || dist > outerR + 14) return null;

    let ang = Math.atan2(my, mx) + Math.PI / 2;
    if (ang < 0) ang += Math.PI * 2;
    const hr = Math.floor((ang / (Math.PI * 2)) * 24) % 24;

    const targetDay =
      dayRange.minDay + ((dist - innerR) / Math.max(1, outerR - innerR)) * dayRange.span;
    let best: [number, number, number, number, number] | null = null;
    let bestDelta = Infinity;
    for (const c of summary.hourly_activity) {
      if (c[1] !== hr) continue;
      const delta = Math.abs(c[0] - targetDay);
      if (delta < bestDelta) {
        bestDelta = delta;
        best = c;
      }
    }

    if (best && bestDelta <= 3) {
      return {
        hour: hr,
        dayIdx: best[0],
        tokens: best[3],
        modelIdx: best[2],
        calls: hourlyAgg.calls[hr] ?? 0,
      };
    }
    return {
      hour: hr,
      dayIdx: null,
      tokens: hourlyAgg.tokens[hr] ?? 0,
      modelIdx: null,
      calls: hourlyAgg.calls[hr] ?? 0,
    };
  };

  // Build circadian wave SVG points
  const waveData = useMemo(() => {
    const maxCalls = Math.max(...hourlyAgg.calls, 1);
    const w = 480;
    const h = 152;
    const padL = 42;
    const padR = 14;
    const padT = 18;
    const padB = 26;
    const pw = w - padL - padR;
    const ph = h - padT - padB;
    const pts = hourlyAgg.calls.map((v, hr) => ({
      hr,
      v,
      x: padL + (hr / 23) * pw,
      y: padT + ph - (v / maxCalls) * ph,
    }));
    const lineD = pts
      .map((p, i) => {
        if (i === 0) return `M ${p.x.toFixed(1)} ${p.y.toFixed(1)}`;
        const prev = pts[i - 1];
        const mx = (prev.x + p.x) / 2;
        return `C ${mx.toFixed(1)} ${prev.y.toFixed(1)} ${mx.toFixed(1)} ${p.y.toFixed(1)} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`;
      })
      .join(' ');
    const areaD = `${lineD} L ${(padL + pw).toFixed(1)} ${(padT + ph).toFixed(1)} L ${padL} ${(padT + ph).toFixed(1)} Z`;
    const nightW = (6 / 23) * pw;
    return { w, h, padL, padR, padT, padB, pw, ph, maxCalls, pts, lineD, areaD, nightW };
  }, [hourlyAgg.calls]);

  const readoutTop = activeSel
    ? activeSel.dayIdx !== null
      ? `${(dayDateByIdx.get(activeSel.dayIdx) ?? '').slice(5)} · ${formatHourLabel(activeSel.hour)}`
      : `${formatHourLabel(activeSel.hour)} · ${t('wrapped.hour_aggregate_short')}`
    : t('wrapped.peak_hour_short');

  const readoutMain = activeSel
    ? formatCompactTokens(activeSel.tokens, i18n.language)
    : formatHourLabel(summary.totals.peak_hour);

  const readoutSub = activeSel
    ? activeSel.modelIdx !== null
      ? (summary.models[activeSel.modelIdx]?.name ?? t('wrapped.other_models_short'))
      : t('wrapped.hour_calls_summary', { calls: formatCompactCount(activeSel.calls ?? 0) })
    : t('wrapped.astrolabe_hover_hint');

  const activeWavePt = waveData.pts[activeHour] ?? waveData.pts[0];

  return (
    <section id="act-astrolabe" className={styles.chapter} aria-labelledby="act-astrolabe-title">
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>02 · {t('wrapped.act02_kicker')}</div>
          <h2 id="act-astrolabe-title" className={styles.actTitle}>
            {t('wrapped.act02_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act02_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {t('wrapped.peak_hour_short')}：{formatHourLabel(summary.totals.peak_hour)}
          <br />
          {t('wrapped.timezone_label', { tz: summary.snapshot.timezone })}
        </div>
      </div>

      <div className={styles.astrolabeGrid}>
        <div className={`${styles.plate} ${styles.astrolabeWrap}`}>
          <div className={styles.astrolabeStage}>
            <canvas
              ref={canvasRef}
              className={styles.astrolabeCanvas}
              tabIndex={0}
              role="img"
              aria-label={t('wrapped.act02_canvas_aria', {
                hour: formatHourLabel(activeHour),
                tokens: formatCompactTokens(hourlyAgg.tokens[activeHour] ?? 0, i18n.language),
              })}
              onPointerMove={(e) => {
                if (e.pointerType !== 'touch') setHoverSel(resolvePointerSelection(e.clientX, e.clientY));
              }}
              onPointerLeave={() => setHoverSel(null)}
              onPointerCancel={() => setHoverSel(null)}
              onClick={(e) => {
                const hit = resolvePointerSelection(e.clientX, e.clientY);
                if (hit) {
                  setHoverSel(null);
                  setLockedSel((prev) =>
                    prev && prev.hour === hit.hour && prev.dayIdx === hit.dayIdx ? null : hit
                  );
                }
              }}
              onKeyDown={(e) => {
                const curHr = activeSel?.hour ?? summary.totals.peak_hour;
                if (e.key === 'ArrowRight' || e.key === 'ArrowUp') {
                  e.preventDefault();
                  const next = (curHr + 1) % 24;
                  setLockedSel({
                    hour: next,
                    dayIdx: null,
                    tokens: hourlyAgg.tokens[next] ?? 0,
                    modelIdx: null,
                    calls: hourlyAgg.calls[next] ?? 0,
                  });
                } else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') {
                  e.preventDefault();
                  const prev = (curHr + 23) % 24;
                  setLockedSel({
                    hour: prev,
                    dayIdx: null,
                    tokens: hourlyAgg.tokens[prev] ?? 0,
                    modelIdx: null,
                    calls: hourlyAgg.calls[prev] ?? 0,
                  });
                } else if (e.key === 'Escape') {
                  setHoverSel(null);
                  setLockedSel(null);
                }
              }}
            />
            <div ref={readoutRef} className={styles.astrolabeReadout} aria-live="polite">
              <div className={styles.readoutTop}>{readoutTop}</div>
              <div className={styles.readoutMain}>{readoutMain}</div>
              <div className={styles.readoutSub}>{readoutSub}</div>
            </div>
          </div>

          <div className={styles.interactHint} style={{ width: '100%' }}>
            <span>{t('wrapped.astrolabe_interact_hint')}</span>
            {lockedSel ? (
              <button
                type="button"
                className={styles.ctrlBtn}
                onClick={() => setLockedSel(null)}
              >
                {t('wrapped.reset_to_peak')}
              </button>
            ) : null}
          </div>
        </div>

        <div className={`${styles.plate} ${styles.cadencePanel}`}>
          <div className={styles.waveBox}>
            <div className={styles.waveHead}>
              <span className={styles.waveTitle}>{t('wrapped.circadian_wave_title')}</span>
              <span className={styles.waveActiveReadout}>
                {formatHourLabel(activeHour)} · {formatCompactCount(hourlyAgg.calls[activeHour] ?? 0)}{' '}
                {t('wrapped.calls_unit')}
              </span>
            </div>

            <svg
              viewBox={`0 0 ${waveData.w} ${waveData.h}`}
              className={styles.waveSvg}
              role="img"
              aria-label={t('wrapped.circadian_wave_title')}
            >
              <defs>
                <linearGradient id="wrappedWaveGrad" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--wrapped-prism-core)" stopOpacity="0.34" />
                  <stop offset="100%" stopColor="var(--wrapped-prism-core)" stopOpacity="0" />
                </linearGradient>
              </defs>

              <rect
                x={waveData.padL}
                y={waveData.padT}
                width={waveData.nightW}
                height={waveData.ph}
                fill="var(--wrapped-accent-soft)"
                rx="4"
              />

              {/* Y-axis peak & midpoint rulers */}
              <line
                x1={waveData.padL}
                y1={waveData.padT}
                x2={waveData.w - waveData.padR}
                y2={waveData.padT}
                stroke="var(--wrapped-border-hairline)"
                strokeDasharray="3 3"
              />
              <line
                x1={waveData.padL}
                y1={waveData.padT + waveData.ph / 2}
                x2={waveData.w - waveData.padR}
                y2={waveData.padT + waveData.ph / 2}
                stroke="var(--wrapped-border-hairline)"
                strokeDasharray="3 3"
              />
              <text
                x={waveData.padL - 6}
                y={waveData.padT + 4}
                textAnchor="end"
                fill="var(--wrapped-ink-muted)"
                fontFamily="var(--font-mono)"
                fontSize="9"
              >
                {formatCompactCount(waveData.maxCalls)}
              </text>
              <text
                x={waveData.padL - 6}
                y={waveData.padT + waveData.ph / 2 + 3}
                textAnchor="end"
                fill="var(--wrapped-ink-muted)"
                fontFamily="var(--font-mono)"
                fontSize="9"
              >
                {formatCompactCount(Math.round(waveData.maxCalls / 2))}
              </text>
              <text
                x={waveData.padL + 6}
                y={waveData.padT + 12}
                fill="var(--wrapped-ink-core)"
                fontFamily="var(--font-mono)"
                fontSize="9"
              >
                00–06
              </text>

              <path d={waveData.areaD} fill="url(#wrappedWaveGrad)" />
              <path
                d={waveData.lineD}
                fill="none"
                stroke="var(--wrapped-prism-core)"
                strokeWidth="2.2"
              />

              {activeWavePt ? (
                <>
                  <line
                    x1={activeWavePt.x}
                    y1={waveData.padT}
                    x2={activeWavePt.x}
                    y2={waveData.padT + waveData.ph}
                    stroke="var(--wrapped-prism-amber)"
                    strokeDasharray="3 3"
                  />
                  <circle
                    cx={activeWavePt.x}
                    cy={activeWavePt.y}
                    r="4.5"
                    fill="var(--wrapped-prism-amber)"
                  />
                </>
              ) : null}

              {[0, 6, 12, 18, 23].map((hr) => (
                <text
                  key={hr}
                  x={waveData.padL + (hr / 23) * waveData.pw}
                  y={waveData.h - 6}
                  textAnchor="middle"
                  fill="var(--wrapped-ink-muted)"
                  fontFamily="var(--font-mono)"
                  fontSize="10"
                >
                  {formatHourLabel(hr)}
                </text>
              ))}
            </svg>
          </div>

          <div className={styles.cadenceNote}>
            {t('wrapped.cadence_summary_line', {
              peakHour: formatHourLabel(summary.totals.peak_hour),
              peakCalls: formatCompactCount(hourlyAgg.calls[summary.totals.peak_hour] ?? 0),
              nightPct: summary.totals.night_share_pct.toFixed(1),
              weekendPct: summary.totals.weekend_share_pct.toFixed(1),
            })}
          </div>

          <div className={styles.cadenceStats}>
            <div className={styles.miniSpec}>
              <div className={styles.miniSpecKey}>{t('wrapped.night_share_label')}</div>
              <div className={styles.miniSpecVal}>
                {summary.totals.night_share_pct.toFixed(1)}%
              </div>
              <div className={styles.miniSpecSub}>00:00 – 06:00</div>
            </div>
            <div className={styles.miniSpec}>
              <div className={styles.miniSpecKey}>{t('wrapped.weekend_share_label')}</div>
              <div className={styles.miniSpecVal}>
                {summary.totals.weekend_share_pct.toFixed(1)}%
              </div>
              <div className={styles.miniSpecSub}>{t('wrapped.weekend_sub')}</div>
            </div>
            <div className={styles.miniSpec}>
              <div className={styles.miniSpecKey}>{t('wrapped.longest_streak_label')}</div>
              <div className={styles.miniSpecVal}>
                {t('wrapped.streak_days_short', { days: summary.totals.longest_streak_days })}
              </div>
              <div className={styles.miniSpecSub}>
                {summary.totals.longest_streak_from && summary.totals.longest_streak_to
                  ? `${summary.totals.longest_streak_from.slice(5)} ~ ${summary.totals.longest_streak_to.slice(5)}`
                  : '—'}
              </div>
            </div>
          </div>
        </div>
      </div>
      {nextCue}
    </section>
  );
}
