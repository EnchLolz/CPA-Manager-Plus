import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import type { SharePosterPalette, SharePosterTheme } from '@/shared/sharing/types';
import { useOnceCountUp } from '../hooks/useActMotion';
import {
  computeReconciledCostLeverage,
  formatCacheHitPercent,
  formatCompactCount,
  formatCompactTokens,
  resolveCoverageSummaryText,
} from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface MonographCoverProps {
  summary: AnalyticsWrappedSummaryResponse;
  palette: SharePosterPalette;
  theme: SharePosterTheme;
  reducedMotion: boolean;
  onBeginReading: () => void;
}

export function MonographCover({
  summary,
  palette,
  theme,
  reducedMotion,
  onBeginReading,
}: MonographCoverProps) {
  const { t, i18n } = useTranslation();
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const parallaxTargetRef = useRef<{ x: number; y: number }>({ x: 0, y: 0 });
  const parallaxCurrentRef = useRef<{ x: number; y: number }>({ x: 0, y: 0 });
  const targetTokens = summary.totals.total_tokens;
  const countProgress = useOnceCountUp(true, reducedMotion || targetTokens <= 0, 760);

  const yearLabel =
    summary.snapshot.mode === 'trailing_365d'
      ? '365D'
      : String(summary.snapshot.year || new Date(summary.snapshot.to_ms).getUTCFullYear());

  const totalTokensStr = countProgress === null
    ? '—'
    : formatCompactTokens(Math.round(targetTokens * countProgress), i18n.language);
  const requestsStr = formatCompactCount(summary.totals.requests);
  const cacheHitStr = formatCacheHitPercent(summary.totals.cache_hit_ratio);
  const lever = computeReconciledCostLeverage(summary);
  const coverageText = resolveCoverageSummaryText(summary, t);

  const scopeTitle =
    summary.snapshot.scope_kind === 'instance'
      ? t('wrapped.scope_instance')
      : summary.snapshot.scope_label;
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    let rafId = 0;
    let isVisible = true;
    let dims: { w: number; h: number } | null = null;
    const startTs = window.performance.now();

    // Deterministic starlight particles orbiting the CPAMP prism dial
    const particles = Array.from({ length: 28 }, (_, idx) => ({
      ringRatio: [0.36, 0.56, 0.76, 0.96][idx % 4],
      baseAngle: (idx / 28) * Math.PI * 2,
      speed: (idx % 2 === 0 ? 1 : -1) * (0.02 + (idx % 5) * 0.008),
      size: 1.4 + (idx % 3) * 0.85,
      phase: idx * 0.9,
      colorIdx: idx % 4,
    }));

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return null;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.round(rect.width * dpr);
      canvas.height = Math.round(rect.height * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      dims = { w: rect.width, h: rect.height };
      return dims;
    };

    const draw = (now: number) => {
      const current = dims ?? resize();
      if (!current) return;
      const { w, h } = current;
      const tSec = reducedMotion ? 0 : Math.max(0, (now - startTs) / 1000);
      ctx.clearRect(0, 0, w, h);

      // Keep center subtly offset to right so rings never cut through headline digits,
      // with ultra-subtle damped optical parallax (+/-6px) when pointer moves across cover.
      const pTarget = parallaxTargetRef.current;
      const pCurr = parallaxCurrentRef.current;
      pCurr.x = reducedMotion ? 0 : pCurr.x + (pTarget.x - pCurr.x) * 0.08;
      pCurr.y = reducedMotion ? 0 : pCurr.y + (pTarget.y - pCurr.y) * 0.08;
      const cx = (w > 960 ? w * 0.72 : w * 0.5) + pCurr.x;
      const cy = h * 0.5 + pCurr.y;
      const maxR = Math.min(w, h) * 0.45;
      const isDark = theme === 'dark';
      const baseAlpha = isDark ? 1 : 0.78;

      // Breathing ambient CPAMP crystal aura at orbital core
      const pulse = reducedMotion ? 0.5 : 0.5 + 0.5 * Math.sin(tSec * 0.75);
      const coreAura = ctx.createRadialGradient(cx, cy, maxR * 0.05, cx, cy, maxR * 0.98);
      coreAura.addColorStop(0, palette.glowSoft);
      coreAura.addColorStop(0.55, palette.glowEmerald);
      coreAura.addColorStop(1, 'transparent');
      ctx.save();
      ctx.globalAlpha = (isDark ? 0.52 : 0.44) + pulse * 0.16;
      ctx.fillStyle = coreAura;
      ctx.beginPath();
      ctx.arc(cx, cy, maxR * 0.98, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();

      // Volumetric CPAMP rotating radar sweep wedge
      const sweepAngle = tSec * 0.22 - Math.PI / 3;
      const wedgeSlices = 18;
      const wedgeSpan = 0.85;
      for (let i = 0; i < wedgeSlices; i++) {
        const frac = i / wedgeSlices;
        const a0 = sweepAngle - wedgeSpan * (1 - frac);
        const a1 = sweepAngle - wedgeSpan * (1 - (i + 1) / wedgeSlices);
        ctx.beginPath();
        ctx.moveTo(cx, cy);
        ctx.arc(cx, cy, maxR * 0.94, a0, a1);
        ctx.closePath();
        ctx.fillStyle = i > wedgeSlices - 5 ? palette.prismCyan : palette.prismCore;
        ctx.globalAlpha = frac * frac * (isDark ? 0.14 : 0.11);
        ctx.fill();
      }

      // Leading razor beam of the radar sweep
      ctx.save();
      ctx.globalAlpha = isDark ? 0.58 : 0.42;
      ctx.strokeStyle = palette.prismCyan;
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      ctx.moveTo(cx, cy);
      ctx.lineTo(cx + Math.cos(sweepAngle) * maxR * 0.95, cy + Math.sin(sweepAngle) * maxR * 0.95);
      ctx.stroke();
      ctx.restore();

      // Concentric CPAMP precision orbital rings
      [0.36, 0.56, 0.76, 0.96].forEach((ratio, idx) => {
        ctx.beginPath();
        ctx.arc(cx, cy, maxR * ratio, 0, Math.PI * 2);
        ctx.strokeStyle = idx === 2 ? palette.borderStrong : palette.borderHairline;
        ctx.globalAlpha = baseAlpha * (idx === 2 ? 0.95 : 0.7);
        ctx.lineWidth = idx === 2 ? 1.2 : 1;
        ctx.stroke();
      });

      // Three counter-rotating luminous energy arcs with comet heads
      const arcs: Array<{ r: number; a: number; span: number; color: string; lw: number }> = [
        { r: maxR * 0.96, a: tSec * 0.13, span: 1.15, color: palette.prismCore, lw: 2.4 },
        { r: maxR * 0.76, a: -tSec * 0.18 + 1.4, span: 1.05, color: palette.prismCyan, lw: 2.2 },
        { r: maxR * 0.56, a: tSec * 0.24 + 2.8, span: 0.9, color: palette.prismEmerald, lw: 1.9 },
      ];
      for (const arc of arcs) {
        ctx.save();
        ctx.globalAlpha = isDark ? 0.72 : 0.55;
        ctx.strokeStyle = arc.color;
        ctx.lineWidth = arc.lw;
        ctx.lineCap = 'round';
        ctx.beginPath();
        ctx.arc(cx, cy, arc.r, arc.a, arc.a + arc.span);
        ctx.stroke();

        const headX = cx + Math.cos(arc.a + arc.span) * arc.r;
        const headY = cy + Math.sin(arc.a + arc.span) * arc.r;
        ctx.globalAlpha = isDark ? 0.95 : 0.85;
        ctx.fillStyle = arc.color;
        ctx.beginPath();
        ctx.arc(headX, headY, arc.lw + 1.4, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();
      }

      // Orbiting starlight particles
      const pColors = [palette.prismCore, palette.prismCyan, palette.prismViolet, palette.prismEmerald];
      for (const p of particles) {
        const a = p.baseAngle + tSec * p.speed;
        const r = maxR * p.ringRatio;
        const px = cx + Math.cos(a) * r;
        const py = cy + Math.sin(a) * r;
        const twinkle = reducedMotion ? 0.7 : 0.38 + 0.62 * (0.5 + 0.5 * Math.sin(tSec * 1.2 + p.phase));
        ctx.globalAlpha = twinkle * (isDark ? 0.85 : 0.65);
        ctx.fillStyle = pColors[p.colorIdx];
        ctx.beginPath();
        ctx.arc(px, py, p.size, 0, Math.PI * 2);
        ctx.fill();
      }

      // 60 fine bezel ticks
      ctx.globalAlpha = baseAlpha * 0.85;
      for (let i = 0; i < 60; i++) {
        const a = (i / 60) * Math.PI * 2;
        const major = i % 5 === 0;
        const r1 = maxR * (major ? 0.915 : 0.942);
        const r2 = maxR * 0.96;
        ctx.beginPath();
        ctx.moveTo(cx + Math.cos(a) * r1, cy + Math.sin(a) * r1);
        ctx.lineTo(cx + Math.cos(a) * r2, cy + Math.sin(a) * r2);
        ctx.strokeStyle = major ? palette.borderStrong : palette.borderHairline;
        ctx.lineWidth = major ? 1.3 : 0.75;
        ctx.stroke();
      }
      ctx.globalAlpha = 1;
    };

    resize();
    const tick = (now: number) => {
      if (isVisible) {
        draw(now);
      }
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

    const onResize = () => {
      resize();
      draw(window.performance.now());
    };
    window.addEventListener('resize', onResize);
    draw(window.performance.now());
    if (!reducedMotion) {
      rafId = window.requestAnimationFrame(tick);
    }
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      if (io) io.disconnect();
      window.removeEventListener('resize', onResize);
    };
  }, [palette, reducedMotion, theme]);

  return (
    <section
      id="act-cover"
      className={styles.cover}
      aria-label={t('wrapped.chapter_cover')}
      onPointerMove={
        reducedMotion
          ? undefined
          : (e) => {
              if (e.pointerType === 'touch') return;
              const rect = e.currentTarget.getBoundingClientRect();
              if (rect.width <= 0 || rect.height <= 0) return;
              const nx = (e.clientX - rect.left) / rect.width - 0.5;
              const ny = (e.clientY - rect.top) / rect.height - 0.5;
              parallaxTargetRef.current = { x: nx * 12, y: ny * 12 };
            }
      }
      onPointerLeave={() => {
        parallaxTargetRef.current = { x: 0, y: 0 };
      }}
    >
      <canvas ref={canvasRef} className={styles.coverCanvas} aria-hidden="true" />
      <div className={styles.coverYearWatermark} aria-hidden="true">
        {yearLabel}
      </div>

      <div className={styles.coverGrid}>
        <div>
          <div className={styles.coverEdition}>
            <span className={styles.coverDot} aria-hidden="true" />
            <span>
              {t('wrapped.cover_edition_line', {
                year: yearLabel,
                from: summary.snapshot.from_date,
                to: summary.snapshot.to_date,
              })}
            </span>
          </div>

          <h1 className={styles.coverNumber}>{totalTokensStr}</h1>
          <div className={styles.coverUnit}>
            {t('wrapped.cover_total_tokens_unit', { scope: scopeTitle })}
          </div>

          <p className={styles.coverStatement}>
            {t('wrapped.cover_statement_prefix', {
              days: summary.totals.active_days,
              requests: requestsStr,
            })}{' '}
            <strong className={styles.coverStatementStrong}>{cacheHitStr}</strong>{' '}
            {t('wrapped.cover_statement_mid', {
              models: summary.models.length,
              providers: summary.gateway_shield.distinct_providers,
            })}
          </p>

          <div className={styles.coverActions}>
            <button type="button" className={styles.coverCta} onClick={onBeginReading}>
              <span>{t('wrapped.cover_begin_reading')}</span>
              <span aria-hidden="true">↓</span>
            </button>
          </div>

          <div className={styles.coverCoverageNote}>
            {t('wrapped.provenance_coverage')}: {coverageText} · {summary.snapshot.timezone}
          </div>
        </div>

        <div className={styles.coverLedger} aria-label={t('wrapped.cover_ledger_label')}>
          <div className={styles.ledgerRow}>
            <span className={styles.ledgerLabel}>{t('wrapped.metric_total_requests')}</span>
            <span className={styles.ledgerVal}>
              {requestsStr}
              <span className={styles.ledgerSub}>
                {t('wrapped.success_rate_inline', {
                  rate: summary.totals.success_rate_pct.toFixed(1),
                })}
              </span>
            </span>
          </div>

          <div className={styles.ledgerRow}>
            <span className={styles.ledgerLabel}>{t('wrapped.metric_cache_hit')}</span>
            <span className={`${styles.ledgerVal} ${styles.ledgerValEmerald}`}>
              {cacheHitStr}
              <span className={styles.ledgerSub}>
                {t('wrapped.poster_cache_read_sub', {
                  tokens: formatCompactTokens(summary.totals.cache_read_tokens, i18n.language),
                })}
              </span>
            </span>
          </div>

          <div className={styles.ledgerRow}>
            <span className={styles.ledgerLabel}>
              {lever.available && lever.hasPositiveSaving
                ? t('wrapped.metric_est_cache_saving_short')
                : t('wrapped.poster_top_leader')}
            </span>
            <span
              className={`${styles.ledgerVal} ${
                lever.available && lever.hasPositiveSaving ? styles.ledgerValEmerald : ''
              }`}
            >
              {lever.available && lever.hasPositiveSaving && lever.savingText
                ? lever.savingText
                : (summary.models[0]?.name ?? '—')}
              <span className={styles.ledgerSub}>
                {lever.available && lever.hasPositiveSaving && lever.actualText
                  ? t('wrapped.cover_saving_sub', { cost: lever.actualText })
                  : summary.models[0]
                    ? t('wrapped.poster_share_sub', {
                        pct: summary.models[0].share_pct.toFixed(1),
                      })
                    : t('wrapped.pricing_unavailable_short')}
              </span>
            </span>
          </div>

          <div className={styles.ledgerRow}>
            <span className={styles.ledgerLabel}>{t('wrapped.metric_active_days')}</span>
            <span className={styles.ledgerVal}>
              {t('wrapped.active_days_short', { count: summary.totals.active_days })}
              <span className={styles.ledgerSub}>
                {t('wrapped.streak_compact', { days: summary.totals.longest_streak_days })}
              </span>
            </span>
          </div>
        </div>
      </div>
    </section>
  );
}
