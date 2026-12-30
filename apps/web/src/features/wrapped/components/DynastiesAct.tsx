import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import type { SharePosterPalette } from '@/shared/sharing/types';
import { formatCompactCount, formatCompactTokens } from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface DynastiesActProps {
  summary: AnalyticsWrappedSummaryResponse;
  palette: SharePosterPalette;
  reducedMotion?: boolean;
  nextCue?: ReactNode;
}

interface StreamCalendarSlot {
  dayIdx: number;
  date: string;
  byModel: [number, number, number, number, number, number, number];
}

function addDaysIso(isoDate: string, delta: number): string {
  const parsed = new Date(`${isoDate}T00:00:00Z`);
  if (Number.isNaN(parsed.getTime())) return isoDate;
  parsed.setUTCDate(parsed.getUTCDate() + delta);
  return parsed.toISOString().slice(0, 10);
}

export function DynastiesAct({
  summary,
  palette,
  reducedMotion = false,
  nextCue,
}: DynastiesActProps) {
  const { t, i18n } = useTranslation();
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const scopeKey = `${summary.snapshot.from_ms}:${summary.snapshot.to_ms}:${summary.snapshot.scope_label}`;
  const [soloState, setSoloState] = useState<{ key: string; value: number | null }>({
    key: scopeKey,
    value: null,
  });
  const [tailState, setTailState] = useState<{ key: string; value: boolean }>({
    key: scopeKey,
    value: false,
  });
  const soloIdx = soloState.key === scopeKey ? soloState.value : null;
  const tailExpanded = tailState.key === scopeKey ? tailState.value : false;
  const setSoloIdx = (next: number | null | ((prev: number | null) => number | null)) =>
    setSoloState((prev) => {
      const cur = prev.key === scopeKey ? prev.value : null;
      return { key: scopeKey, value: typeof next === 'function' ? next(cur) : next };
    });
  const setTailExpanded = (next: boolean | ((prev: boolean) => boolean)) =>
    setTailState((prev) => {
      const cur = prev.key === scopeKey ? prev.value : false;
      return { key: scopeKey, value: typeof next === 'function' ? next(cur) : next };
    });

  const topModels = useMemo(() => summary.models.slice(0, 6), [summary.models]);
  const tailModels = useMemo(() => summary.models.slice(6), [summary.models]);
  const tailTotals = useMemo(() => {
    let tokens = 0;
    let calls = 0;
    let share = 0;
    for (const m of tailModels) {
      tokens += m.tokens;
      calls += m.calls;
      share += m.share_pct;
    }
    return { count: tailModels.length, tokens, calls, share };
  }, [tailModels]);

  const slots = useMemo<StreamCalendarSlot[]>(() => {
    const daily = summary.daily_series;
    if (daily.length === 0) return [];
    const sorted = [...daily].sort((a, b) => a.day_idx - b.day_idx);
    const minDay = sorted[0].day_idx;
    const maxDay = sorted[sorted.length - 1].day_idx;
    const byDay = new Map(sorted.map((d) => [d.day_idx, d]));
    const firstDate = sorted[0].date;

    const out: StreamCalendarSlot[] = [];
    for (let d = minDay; d <= maxDay; d++) {
      const hit = byDay.get(d);
      const vec: [number, number, number, number, number, number, number] = [0, 0, 0, 0, 0, 0, 0];
      if (hit) {
        if (Array.isArray(hit.by_model) && hit.by_model.length > 0) {
          for (let s = 0; s < 7; s++) {
            vec[s] = hit.by_model[s] ?? 0;
          }
        } else if (hit.tokens > 0) {
          const slot =
            hit.dominant_model_idx >= 0 && hit.dominant_model_idx < 6
              ? hit.dominant_model_idx
              : 6;
          vec[slot] = hit.tokens;
        }
        out.push({ dayIdx: d, date: hit.date, byModel: vec });
      } else {
        out.push({ dayIdx: d, date: addDaysIso(firstDate, d - minDay), byModel: vec });
      }
    }
    return out;
  }, [summary.daily_series]);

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

      const padL = 20;
      const padR = 20;
      const padT = 18;
      const padB = 34;
      const pw = Math.max(1, w - padL - padR);
      const ph = Math.max(1, h - padT - padB);
      const nSlots = 7;

      const totals = slots.map((s) => s.byModel.reduce((acc, v) => acc + v, 0));
      const maxTotal = Math.max(...totals, 1);

      // Compute centered Streamgraph y0/y1 envelopes per slot across true calendar timeline
      const layers: Array<Array<{ x: number; y0: number; y1: number }>> = Array.from(
        { length: nSlots },
        () => []
      );
      slots.forEach((slot, i) => {
        const x = padL + (slots.length === 1 ? pw / 2 : (i / (slots.length - 1)) * pw);
        const tot = totals[i];
        const stackH = (tot / maxTotal) * ph * 0.9;
        let curY = padT + ph / 2 - stackH / 2;
        for (let s = 0; s < nSlots; s++) {
          const val = slot.byModel[s];
          const segH = tot > 0 ? (val / tot) * stackH : 0;
          layers[s].push({ x, y0: curY, y1: curY + segH });
          curY += segH;
        }
      });

      // Centerline hairline
      ctx.strokeStyle = palette.borderHairline;
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(padL, padT + ph / 2);
      ctx.lineTo(w - padR, padT + ph / 2);
      ctx.stroke();

      // Render ribbons (Other first in back, then Top 6)
      const order = [6, 5, 4, 3, 2, 1, 0];
      for (const s of order) {
        const pts = layers[s];
        const hasAny = pts.some((p) => p.y1 - p.y0 > 0.25);
        if (!hasAny) continue;
        const isDim = soloIdx !== null && soloIdx !== s;
        const color = palette.modelSeries[s % palette.modelSeries.length];

        ctx.save();
        ctx.globalAlpha = isDim ? 0.14 : soloIdx === s ? 0.96 : 0.84;

        if (pts.length === 1) {
          ctx.fillStyle = color;
          ctx.fillRect(pts[0].x - 14, pts[0].y0, 28, Math.max(2, pts[0].y1 - pts[0].y0));
        } else {
          ctx.beginPath();
          ctx.moveTo(pts[0].x, pts[0].y0);
          for (let i = 1; i < pts.length; i++) {
            const p0 = pts[i - 1];
            const p1 = pts[i];
            const mx = (p0.x + p1.x) / 2;
            ctx.bezierCurveTo(mx, p0.y0, mx, p1.y0, p1.x, p1.y0);
          }
          ctx.lineTo(pts[pts.length - 1].x, pts[pts.length - 1].y1);
          for (let i = pts.length - 2; i >= 0; i--) {
            const p0 = pts[i + 1];
            const p1 = pts[i];
            const mx = (p0.x + p1.x) / 2;
            ctx.bezierCurveTo(mx, p0.y1, mx, p1.y1, p1.x, p1.y1);
          }
          ctx.closePath();
          ctx.fillStyle = color;
          ctx.fill();
        }
        ctx.restore();
      }

      // Luminous CPAMP holographic prism sheen clipped strictly inside streamgraph ribbons
      if (!reducedMotion && slots.length > 1) {
        const sheenPhase = (tSec * 0.075) % 1;
        const sx = padL - 90 + sheenPhase * (pw + 180);
        const grad = ctx.createLinearGradient(sx - 75, 0, sx + 75, 0);
        grad.addColorStop(0, 'transparent');
        grad.addColorStop(0.5, palette.glowSoft);
        grad.addColorStop(1, 'transparent');
        ctx.save();
        ctx.globalCompositeOperation = 'source-atop';
        ctx.fillStyle = grad;
        ctx.fillRect(padL, padT, pw, ph);
        ctx.restore();
      }

      // Date ticks with >= 52px minimum horizontal separation
      ctx.fillStyle = palette.inkMuted;
      ctx.font = '10px "SF Mono", ui-monospace, monospace';
      ctx.textAlign = 'center';
      ctx.textBaseline = 'alphabetic';
      const step = Math.max(1, Math.floor(slots.length / 6));
      let lastTickX = -Infinity;
      const endTickX = padL + pw;
      slots.forEach((item, i) => {
        const x = padL + (slots.length === 1 ? pw / 2 : (i / (slots.length - 1)) * pw);
        const isLast = i === slots.length - 1;
        if (
          i === 0 ||
          isLast ||
          (i % step === 0 && x - lastTickX >= 52 && endTickX - x >= 52)
        ) {
          ctx.fillText(item.date.slice(5), x, h - 8);
          lastTickX = x;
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
  }, [palette, reducedMotion, slots, soloIdx]);
  return (
    <section id="act-dynasties" className={styles.chapter} aria-labelledby="act-dynasties-title">
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>03 · {t('wrapped.act03_kicker')}</div>
          <h2 id="act-dynasties-title" className={styles.actTitle}>
            {t('wrapped.act03_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act03_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {t('wrapped.models_count', { count: summary.models.length })}
          <br />
          {t('wrapped.reigns_count', { count: summary.reigns.length })}
        </div>
      </div>

      <div className={styles.plate}>
        {summary.reigns.length > 0 ? (
          <div className={styles.eraRail}>
            {summary.reigns.map((reign, idx) => {
              const mIdx = topModels.findIndex((m) => m.name === reign.model_name);
              const accentColor =
                mIdx >= 0
                  ? palette.modelSeries[mIdx % palette.modelSeries.length]
                  : palette.prismSlate;
              const spanDays = Math.max(1, reign.end_day - reign.start_day + 1);
              return (
                <div
                  key={`${reign.model_name}-${reign.start_date}-${idx}`}
                  className={styles.eraChip}
                  style={{
                    borderLeftColor: accentColor,
                    transitionDelay: reducedMotion ? undefined : `${Math.min(idx, 5) * 60}ms`,
                  }}
                >
                  <div className={styles.eraNum}>
                    {t('wrapped.era_badge', { index: String(idx + 1).padStart(2, '0') })}
                  </div>
                  <div className={styles.eraModel} title={reign.model_name}>
                    {reign.model_name}
                  </div>
                  <div className={styles.eraSpan}>
                    {reign.start_date.slice(5)} ~ {reign.end_date.slice(5)} ·{' '}
                    {t('wrapped.era_days_tokens', {
                      days: spanDays,
                      tokens: `${reign.share_pct.toFixed(1)}%`,
                    })}
                  </div>
                </div>
              );
            })}
          </div>
        ) : null}
        <div className={styles.streamToolbar}>
          <span className={styles.streamCaption}>{t('wrapped.stream_click_hint')}</span>
          {soloIdx !== null ? (
            <button
              type="button"
              className={styles.ctrlBtn}
              onClick={() => setSoloIdx(null)}
            >
              {t('wrapped.show_all_models')}
            </button>
          ) : null}
        </div>

        <canvas
          ref={canvasRef}
          className={styles.streamCanvas}
          role="img"
          aria-label={t('wrapped.act03_title')}
        />

        {/* Full-width proportional gravity ribbon including tail segment */}
        <div className={styles.gravityBar} aria-hidden="true">
          {topModels.map((m, i) => (
            <span
              key={m.name}
              className={styles.gravitySeg}
              style={{
                width: `${Math.max(0.8, m.share_pct)}%`,
                background: palette.modelSeries[i % palette.modelSeries.length],
              }}
              title={`${m.name} · ${m.share_pct.toFixed(1)}%`}
            />
          ))}
          {tailTotals.count > 0 && tailTotals.share > 0 ? (
            <span
              className={styles.gravitySeg}
              style={{
                width: `${Math.max(0.8, tailTotals.share)}%`,
                background: palette.prismSlate,
              }}
              title={`${t('wrapped.other_models_tail', { count: tailTotals.count })} · ${tailTotals.share.toFixed(1)}%`}
            />
          ) : null}
        </div>

        {/* Single unified accessible button ledger (no duplicate pills + cards) */}
        <div className={styles.modelTable} role="group" aria-label={t('wrapped.model_ledger_label')}>
          {topModels.map((m, i) => {
            const isActive = soloIdx === i;
            const isDimmed = soloIdx !== null && soloIdx !== i;
            return (
              <button
                key={m.name}
                type="button"
                className={`${styles.modelCard} ${isActive ? styles.modelCardActive : ''} ${
                  isDimmed ? styles.modelCardDimmed : ''
                }`}
                style={{
                  transitionDelay: reducedMotion ? undefined : `${Math.min(i, 6) * 45}ms`,
                }}
                aria-pressed={isActive}
                onClick={() => setSoloIdx((prev) => (prev === i ? null : i))}
              >
                <span className={styles.modelLeft}>
                  <span
                    className={styles.modelSwatch}
                    style={{ background: palette.modelSeries[i % palette.modelSeries.length] }}
                  />
                  <span style={{ minWidth: 0 }}>
                    <span className={styles.modelName} style={{ display: 'block' }} title={m.name}>
                      {m.name}
                    </span>
                    <span className={styles.modelMeta} style={{ display: 'block' }}>
                      {formatCompactTokens(m.tokens, i18n.language)} · {formatCompactCount(m.calls)}{' '}
                      {t('wrapped.calls_unit')}
                    </span>
                  </span>
                </span>
                <span className={styles.modelShare}>{m.share_pct.toFixed(1)}%</span>
              </button>
            );
          })}

          {tailTotals.count > 0 ? (
            <button
              type="button"
              className={`${styles.modelCard} ${soloIdx === 6 ? styles.modelCardActive : ''} ${
                soloIdx !== null && soloIdx !== 6 ? styles.modelCardDimmed : ''
              }`}
              style={{
                transitionDelay: reducedMotion ? undefined : `${Math.min(topModels.length, 6) * 45}ms`,
              }}
              aria-pressed={soloIdx === 6}
              onClick={() => setSoloIdx((prev) => (prev === 6 ? null : 6))}
            >
              <span className={styles.modelLeft}>
                <span
                  className={styles.modelSwatch}
                  style={{ background: palette.prismSlate }}
                />
                <span style={{ minWidth: 0 }}>
                  <span className={styles.modelName} style={{ display: 'block' }}>
                    {t('wrapped.other_models_tail', { count: tailTotals.count })}
                  </span>
                  <span className={styles.modelMeta} style={{ display: 'block' }}>
                    {formatCompactTokens(tailTotals.tokens, i18n.language)} ·{' '}
                    {formatCompactCount(tailTotals.calls)} {t('wrapped.calls_unit')}
                  </span>
                </span>
              </span>
              <span className={styles.modelShare}>{tailTotals.share.toFixed(1)}%</span>
            </button>
          ) : null}
        </div>

        {tailModels.length > 0 ? (
          <div className={styles.tailDisclosure}>
            <div className={styles.tailSummary}>
              <span className={styles.streamCaption}>
                {t('wrapped.tail_models_summary', {
                  count: tailModels.length,
                  share: tailTotals.share.toFixed(1),
                })}
              </span>
              <button
                type="button"
                className={styles.ctrlBtn}
                aria-expanded={tailExpanded}
                onClick={() => setTailExpanded((prev) => !prev)}
              >
                {tailExpanded
                  ? t('wrapped.collapse_tail_models')
                  : t('wrapped.expand_tail_models', { count: tailModels.length })}
              </button>
            </div>
            {tailExpanded ? (
              <div className={styles.tailList}>
                {tailModels.map((m) => (
                  <div key={m.name} className={styles.tailRow}>
                    <span className={styles.tailName} title={m.name}>
                      {m.name}
                    </span>
                    <span className={styles.tailVal}>
                      {formatCompactTokens(m.tokens, i18n.language)} ({m.share_pct.toFixed(1)}%)
                    </span>
                  </div>
                ))}
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
      {nextCue}
    </section>
  );
}
