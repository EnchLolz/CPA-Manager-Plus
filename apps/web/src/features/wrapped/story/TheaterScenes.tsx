import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { formatCompactTokens } from '../model/scenes';
import type { ScaleLensId } from './AfterEnterStage';
import type { AfterEnterModel } from './storyModel';
import { cpampSymbolColor, resolveClientBrand, resolveModelBrand } from './storyBrandIcons';
import { FirstLightLiquidCanvas } from './FirstLightLiquidCanvas';
import { buildFirstLightTimeline, nearestFirstLightDay, type FirstLightNeedle } from './firstLightTimeline';
import {
  buildOvertureMedallions,
  buildOvertureShards,
  type MetricGlyphKind,
} from './overtureConstellation';
import styles from './TheaterScenes.module.scss';

function formatMonthDayLocal(dateStr: string, lang: string): string {
  const parts = dateStr.split('-').map(Number);
  if (parts.length !== 3 || parts.some((n) => Number.isNaN(n))) return dateStr;
  const d = new Date(Date.UTC(parts[0], parts[1] - 1, parts[2]));
  try {
    return new Intl.DateTimeFormat(lang, {
      month: 'long',
      day: 'numeric',
      timeZone: 'UTC',
    }).format(d);
  } catch {
    return dateStr;
  }
}

function formatClockFromMsLocal(ms: number, timezone: string, lang: string): string {
  if (!ms) return '';
  try {
    return new Intl.DateTimeFormat(lang, {
      timeZone: timezone || 'UTC',
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hour12: false,
    }).format(new Date(ms));
  } catch {
    return new Date(ms).toISOString().slice(5, 19).replace('T', ' ');
  }
}

function getDayPeriodKey(hour: number): 'dawn' | 'morning' | 'afternoon' | 'night' {
  if (hour >= 0 && hour < 6) return 'dawn';
  if (hour >= 6 && hour < 12) return 'morning';
  if (hour >= 12 && hour < 18) return 'afternoon';
  return 'night';
}

/* ============================================================================
 * ACT 00 · OVERTURE —《CPAMP 年度高光与模型/客户端品牌浮层 · 点击爆散穿越》
 * Official CPAMP sapphire-cyan proscenium light + real annual highlights +
 * floating model/client brand icon medallions in true 3D spatial depth.
 * Clicking Start scatters every shard and brand medallion past the camera.
 * ========================================================================== */

export interface OvertureCastSceneProps {
  model: AfterEnterModel;
  isLaunching: boolean;
  reducedMotion: boolean;
  onStart: () => void;
}

function MetricMicroGlyph({ kind }: { kind: MetricGlyphKind }) {
  switch (kind) {
    case 'tokens':
      return (
        <svg viewBox="0 0 18 18" className={styles.shardGlyphSvg} aria-hidden="true">
          <path d="M9 2.2 15.2 5.6 9 9 2.8 5.6Z" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
          <path d="M2.8 9.2 9 12.6 15.2 9.2" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          <path d="M2.8 12.6 9 16 15.2 12.6" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'calendar':
      return (
        <svg viewBox="0 0 18 18" className={styles.shardGlyphSvg} aria-hidden="true">
          <rect x="2.6" y="3.8" width="12.8" height="11.4" rx="2.2" fill="none" stroke="currentColor" strokeWidth="1.4" />
          <path d="M2.6 7.4h12.8M6 2.2v2.8M12 2.2v2.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
          <circle cx="9" cy="11.3" r="1.5" fill="currentColor" />
        </svg>
      );
    case 'burst':
      return (
        <svg viewBox="0 0 18 18" className={styles.shardGlyphSvg} aria-hidden="true">
          <path d="M2.4 9h3.1l1.9-5 3.1 10 2-5h3.1" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'cache':
      return (
        <svg viewBox="0 0 18 18" className={styles.shardGlyphSvg} aria-hidden="true">
          <path d="M14.4 8.2A5.5 5.5 0 0 0 4.6 5.6M3.6 9.8a5.5 5.5 0 0 0 9.8 2.6" fill="none" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
          <path d="M4.2 3.1v2.9h2.9M13.8 14.9V12h-2.9" fill="none" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    default:
      return (
        <svg viewBox="0 0 18 18" className={styles.shardGlyphSvg} aria-hidden="true">
          <circle cx="9" cy="9" r="5.6" fill="none" stroke="currentColor" strokeWidth="1.4" />
          <path d="M9 5.8V9l2.3 1.5" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
        </svg>
      );
  }
}

function ClientTerminalGlyph() {
  return (
    <svg viewBox="0 0 24 24" className={styles.medallionFallbackSvg} aria-hidden="true">
      <rect x="3" y="4.5" width="18" height="15" rx="3.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
      <path
        d="M7.5 10.2 10.8 12.6 7.5 15"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path d="M13 15h3.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
    </svg>
  );
}

export function OvertureCastScene({
  model,
  isLaunching,
  reducedMotion,
  onStart,
}: OvertureCastSceneProps) {
  const { t, i18n } = useTranslation();
  const [hoveredId, setHoveredId] = useState<string | null>(null);
  const [isCompactViewport, setIsCompactViewport] = useState<boolean>(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(max-width: 960px)').matches
      : false
  );

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mq = window.matchMedia('(max-width: 960px)');
    const sync = () => setIsCompactViewport(mq.matches);
    sync();
    mq.addEventListener('change', sync);
    return () => mq.removeEventListener('change', sync);
  }, []);

  const shards = useMemo(
    () =>
      buildOvertureShards(model, {
        lang: i18n.language,
        t: (key, params) => t(key, params),
        formatMonthDay: formatMonthDayLocal,
        getDayPeriodKey,
      }),
    [i18n.language, model, t]
  );

  const medallions = useMemo(
    () => buildOvertureMedallions(model, i18n.language, (key, params) => t(key, params)),
    [i18n.language, model, t]
  );

  return (
    <section
      className={styles.overtureStage}
      data-launching={isLaunching ? 'true' : 'false'}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_00_name')}
    >
      {/* Calm Autonomous Zero-Gravity Constellation + CPAMP Hexagonal Core */}
      <div className={styles.constellationViewport}>
        <div className={styles.constellation3d}>
          {/* Floating Brand Icons + Orbiting Data Nodes */}
          <div className={styles.shardOrbitLayer} role="list" aria-label={t('wrapped_story.cast_list_aria')}>
            {medallions.length > 0 && (
              <div className={styles.medallionOrbitGroup}>
                {medallions.map((med, idx) => {
                const medKey = `medallion-${med.id}`;
                const isFocused = hoveredId === medKey;
                const pullX = Math.round((50 - med.xPct) * 3.2);
                const pullY = Math.round((50 - med.yPct) * 2.1);
                const anchorTransform =
                  isLaunching && !reducedMotion
                    ? `translate3d(calc(-50% + ${pullX}px), calc(-50% + ${pullY}px), 0) scale(0.56)`
                    : 'translate(-50%, -50%)';
                const anchorStyle: CSSProperties = isCompactViewport
                  ? {}
                  : {
                      left: `${med.xPct}%`,
                      top: `${med.yPct}%`,
                      transform: anchorTransform,
                      opacity: isFocused ? 1 : isLaunching ? 0 : med.depthOpacity,
                    };
                const orbStyle: CSSProperties = reducedMotion
                  ? {}
                  : {
                      animationDelay: `${idx * 70 + 140}ms, ${med.floatDelaySec}s`,
                      animationDuration: `820ms, ${med.floatSec}s`,
                    };
                const iconSizeStyle: CSSProperties | undefined = isCompactViewport
                  ? undefined
                  : { width: `${med.iconSizePx}px`, height: `${med.iconSizePx}px` };

                return (
                  <div
                    key={medKey}
                    role="listitem"
                    className={styles.medallionAnchor}
                    data-accent={med.accent}
                    data-focused={isFocused ? 'true' : 'false'}
                    style={anchorStyle}
                  >
                    <button
                      type="button"
                      className={styles.brandMedallion}
                      data-drift={med.drift}
                      style={orbStyle}
                      aria-label={med.summaryText}
                      onMouseEnter={() => setHoveredId(medKey)}
                      onMouseLeave={() => setHoveredId(null)}
                      onFocus={() => setHoveredId(medKey)}
                      onBlur={() => setHoveredId(null)}
                      onClick={() => setHoveredId((prev) => (prev === medKey ? null : medKey))}
                    >
                      <span className={styles.medallionIconBare} aria-hidden="true">
                        {med.iconUrl ? (
                          <img
                            src={med.iconUrl}
                            alt=""
                            className={styles.medallionIconImg}
                            style={iconSizeStyle}
                            draggable={false}
                          />
                        ) : med.kind === 'client' ? (
                          <ClientTerminalGlyph />
                        ) : (
                          <span className={styles.medallionMonogram}>{med.monogram}</span>
                        )}
                      </span>
                      <span className={styles.medallionCaption}>{med.name}</span>
                      <span className={styles.medallionLocalHint} aria-hidden={!isFocused}>
                        {med.compactStat}
                      </span>
                    </button>
                  </div>
                );
                })}
              </div>
            )}

            {shards.length > 0 && (
              <div
                className={styles.shardOrbitGroup}
                data-odd={shards.length % 2 === 1 ? 'true' : 'false'}
              >
                {shards.map((shard, idx) => {
                const isFocused = hoveredId === shard.id;
                const alignRight = shard.xPct > 75;
                const pullX = Math.round((50 - shard.xPct) * 3.4);
                const pullY = Math.round((50 - shard.yPct) * 2.2);
                const anchorTransform =
                  isLaunching && !reducedMotion
                    ? `translate3d(calc(-50% + ${pullX}px), calc(-50% + ${pullY}px), 0) scale(0.52)`
                    : 'translate(-50%, -50%)';
                const anchorStyle: CSSProperties = isCompactViewport
                  ? {}
                  : {
                      left: `${shard.xPct}%`,
                      top: `${shard.yPct}%`,
                      transform: anchorTransform,
                    };
                const cardStyle: CSSProperties = reducedMotion
                  ? {}
                  : {
                      animationDelay: `${idx * 55 + 60}ms, ${shard.floatDelaySec}s`,
                      animationDuration: `760ms, ${shard.floatSec}s`,
                    };

                return (
                  <div
                    key={shard.id}
                    role="listitem"
                    className={styles.shardAnchor}
                    data-tier={shard.tier}
                    data-accent={shard.accent}
                    data-focused={isFocused ? 'true' : 'false'}
                    style={anchorStyle}
                  >
                    <button
                      type="button"
                      className={styles.shardCard}
                      data-drift={shard.drift}
                      data-align={alignRight ? 'right' : 'left'}
                      style={cardStyle}
                      onMouseEnter={() => setHoveredId(shard.id)}
                      onMouseLeave={() => setHoveredId(null)}
                      onFocus={() => setHoveredId(shard.id)}
                      onBlur={() => setHoveredId(null)}
                      onClick={() => setHoveredId((prev) => (prev === shard.id ? null : shard.id))}
                    >
                      <span className={styles.shardAccentTick} aria-hidden="true" />
                      <span className={styles.shardIconBare} data-accent={shard.accent} aria-hidden="true">
                        {shard.iconUrl ? (
                          <img src={shard.iconUrl} alt="" className={styles.shardBrandImg} draggable={false} />
                        ) : shard.glyph ? (
                          <MetricMicroGlyph kind={shard.glyph} />
                        ) : (
                          <span className={styles.semanticDot} data-color={shard.accent} />
                        )}
                      </span>
                      <span className={styles.shardTextCol}>
                        <span className={shard.isMono ? styles.shardPrimaryMono : styles.shardPrimaryNum}>
                          {shard.primary}
                        </span>
                        <span className={styles.shardLabel}>{shard.label}</span>
                      </span>
                      {shard.localHint && (
                        <span className={styles.shardLocalHint} aria-hidden={!isFocused}>
                          {shard.localHint}
                        </span>
                      )}
                    </button>
                  </div>
                );
              })}
              </div>
            )}
          </div>

          {/* Serene CPAMP Hexagonal Core + Year Mark + Minimal Luminous Filament Entry */}
          <div className={styles.overtureCenterpiece}>
            <div className={styles.overtureCoreStack}>
              <button
                type="button"
                className={styles.overtureHexCoreBtn}
                data-story-core=""
                disabled={isLaunching}
                aria-label={t('wrapped_story.press_enter_cta')}
                onClick={onStart}
              >
                <span className={styles.overtureCoreAura} aria-hidden="true" />
                <svg
                  viewBox="12 4 276 312"
                  fill="none"
                  className={styles.overtureCoreHexOuter}
                  aria-hidden="true"
                >
                  <defs>
                    <linearGradient id="cpamp-core-hex-outer-grad" x1="0%" y1="0%" x2="100%" y2="100%">
                      <stop offset="0%" stopColor="var(--story-hex-grad-start)" />
                      <stop offset="55%" stopColor="var(--story-hex-grad-mid)" />
                      <stop offset="100%" stopColor="var(--story-hex-grad-end)" />
                    </linearGradient>
                  </defs>
                  <path
                    d="M136 32 L36 89.7 Q26 95.5 26 107 L26 146 M164 32 L264 89.7 Q274 95.5 274 107 L274 146 M26 174 L26 213 Q26 224.5 36 230.3 L136 288 M274 174 L274 213 Q274 224.5 264 230.3 L164 288"
                    stroke="url(#cpamp-core-hex-outer-grad)"
                    strokeWidth="1.05"
                    strokeDasharray="22 12"
                    strokeLinecap="round"
                    vectorEffect="non-scaling-stroke"
                  />
                </svg>
                <svg
                  viewBox="12 4 276 312"
                  fill="none"
                  className={styles.overtureCoreHexInner}
                  aria-hidden="true"
                >
                  <defs>
                    <linearGradient id="cpamp-core-hex-inner-grad" x1="0%" y1="0%" x2="100%" y2="100%">
                      <stop offset="0%" stopColor="var(--story-hex-grad-start)" />
                      <stop offset="50%" stopColor="var(--story-hex-grad-mid)" />
                      <stop offset="100%" stopColor="var(--story-hex-grad-end)" />
                    </linearGradient>
                  </defs>
                  <path
                    d="M136 32 L36 89.7 Q26 95.5 26 107 L26 146 M164 32 L264 89.7 Q274 95.5 274 107 L274 146 M26 174 L26 213 Q26 224.5 36 230.3 L136 288 M274 174 L274 213 Q274 224.5 264 230.3 L164 288"
                    stroke="url(#cpamp-core-hex-inner-grad)"
                    strokeWidth="1.4"
                    strokeLinecap="round"
                    vectorEffect="non-scaling-stroke"
                  />
                </svg>
                <img
                  src={cpampSymbolColor}
                  alt=""
                  className={styles.overtureCoreLogo}
                  aria-hidden="true"
                  draggable={false}
                />
              </button>

              <h1 className={styles.cpampHeroEyebrow}>
                {model.year} · {t('wrapped_story.overture_badge_title')}
              </h1>

              <button
                type="button"
                className={styles.overtureFilamentBtn}
                disabled={isLaunching}
                onClick={onStart}
              >
                <span className={styles.overtureFilamentRow}>
                  <span>{t('wrapped_story.press_enter_cta')}</span>
                  <span className={styles.theaterCtaArrow} aria-hidden="true">→</span>
                </span>
                <span className={styles.overtureFilamentLine} aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}

/* ============================================================================
 * ACT 01 · FIRST LIGHT —《第一盏灯》
 * 4-beat progressive disclosure: first-day ice-white ignition -> sapphire-to-ice
 * calendar horizon sweep -> amber-gold peak foreshadowing -> interactive hover.
 * ========================================================================== */

export interface FirstLightStageSceneProps {
  model: AfterEnterModel;
  replayNonce: number;
  reducedMotion: boolean;
  exiting?: boolean;
  handoffPeakRef?: RefObject<{ x: number; y: number } | null>;
  onInteractingChange?: (interacting: boolean) => void;
}

export function FirstLightStageScene({
  model,
  replayNonce,
  reducedMotion,
  exiting = false,
  handoffPeakRef,
  onInteractingChange,
}: FirstLightStageSceneProps) {
  const { t, i18n } = useTranslation();
  const [settledReplayNonce, setSettledReplayNonce] = useState<number | null>(null);
  const [hoveredDate, setHoveredDate] = useState<string | null>(null);
  const [focusedIndex, setFocusedIndex] = useState(0);
  const timeline = useMemo(() => buildFirstLightTimeline(model), [model]);

  // Keep hover / scrub strictly disabled until the 4.55s aurora sweep finishes
  // so an already-resting cursor never triggers an isolated beam over empty black sky.
  const revealReady = reducedMotion || settledReplayNonce === replayNonce;
  useEffect(() => {
    if (reducedMotion) return;
    const timer = window.setTimeout(() => {
      setSettledReplayNonce(replayNonce);
    }, 4550);
    return () => window.clearTimeout(timer);
  }, [reducedMotion, replayNonce]);

  const effectiveHoveredDate = revealReady && !exiting ? hoveredDate : null;

  const activeNeedle: FirstLightNeedle | null = useMemo(() => {
    if (!effectiveHoveredDate) return null;
    return timeline.needles.find((n) => n.date === effectiveHoveredDate) ?? null;
  }, [effectiveHoveredDate, timeline.needles]);

  // Pause auto-advance while user is actively scrubbing or focusing a day
  useEffect(() => {
    onInteractingChange?.(Boolean(effectiveHoveredDate));
    return () => onInteractingChange?.(false);
  }, [effectiveHoveredDate, onInteractingChange]);

  const firstDateLabel = model.firstDate
    ? formatMonthDayLocal(model.firstDate, i18n.language)
    : String(model.year);

  const factSegments = useMemo(() => {
    const segs: string[] = [];
    if (model.activeDays > 0) {
      segs.push(t('wrapped_story.first_light_fact_days', { days: model.activeDays }));
    }
    if (model.longestStreakDays >= 2) {
      segs.push(t('wrapped_story.first_light_fact_streak', { days: model.longestStreakDays }));
    }
    if (model.distinctModels > 0) {
      segs.push(t('wrapped_story.first_light_fact_models', { models: model.distinctModels }));
    }
    return segs;
  }, [model.activeDays, model.distinctModels, model.longestStreakDays, t]);

  const hoverMetricText = useMemo(() => {
    if (!activeNeedle) return null;
    const dateStr = formatMonthDayLocal(activeNeedle.date, i18n.language);
    const primaryMetric =
      activeNeedle.tokens > 0
        ? `${formatCompactTokens(activeNeedle.tokens, i18n.language)} Token`
        : `${activeNeedle.calls.toLocaleString(i18n.language)} ${t('wrapped_story.calls_unit')}`;
    const parts = [dateStr, primaryMetric];
    if (activeNeedle.dominantModelName) {
      parts.push(activeNeedle.dominantModelName);
    }
    return parts.join(' · ');
  }, [activeNeedle, i18n.language, t]);

  const hoverXPct = activeNeedle ? activeNeedle.xPct : 50;
  const hoverAlign: 'start' | 'center' | 'end' =
    hoverXPct < 24 ? 'start' : hoverXPct > 68 ? 'end' : 'center';

  return (
    <section
      key={replayNonce}
      className={styles.firstLightStage}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      data-exiting={exiting ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_01_name')}
    >
      {/* Beat 1 (0.95s) & Beat 3 (4.25s): Sculptural Opening Header */}
      <header className={styles.firstLightHeader}>
        <span className={styles.firstLightKicker}>
          01 · {t('wrapped_story.scene_01_name')}
        </span>
        <div className={styles.firstLightDateWrap}>
          <span className={styles.firstLightDateFlare} aria-hidden="true" />
          <h1 className={styles.firstLightDateHero}>{firstDateLabel}</h1>
        </div>
        <p className={styles.firstLightSubtitle}>
          {timeline.isSingleDay
            ? t('wrapped_story.first_light_subtitle_single')
            : t('wrapped_story.first_light_subtitle_rise')}
        </p>
        {factSegments.length > 0 && (
          <p className={styles.firstLightFactStrip}>
            {factSegments.join('  ·  ')}
          </p>
        )}
      </header>

      {/* Interactive Full-Bleed Liquid Aurora Horizon Band */}
      <div className={styles.firstLightTimelineWrap}>
        <div className={styles.firstLightHoverRail} aria-live="polite">
          <span
            className={styles.firstLightHoverHint}
            data-hidden={Boolean(activeNeedle && hoverMetricText)}
            aria-hidden={Boolean(activeNeedle && hoverMetricText)}
          >
            {t('wrapped_story.first_light_hover_hint')}
          </span>
          {activeNeedle && hoverMetricText && (
            <div
              className={styles.firstLightHoverPill}
              data-peak={activeNeedle.isPeak ? 'true' : 'false'}
              data-first={activeNeedle.isFirst ? 'true' : 'false'}
              data-align={hoverAlign}
              style={{
                left: `${hoverXPct}%`,
                maxWidth: `${hoverAlign === 'start' ? 100 - hoverXPct : hoverAlign === 'end' ? hoverXPct : 2 * Math.min(hoverXPct, 100 - hoverXPct)}%`,
              }}
            >
              <span className={styles.firstLightHoverText}>{hoverMetricText}</span>
            </div>
          )}
        </div>

        <div
          className={styles.firstLightCinemaField}
          data-reveal-ready={revealReady ? 'true' : 'false'}
          role="list"
          aria-label={t('wrapped_story.first_light_timeline_aria')}
          onPointerMove={(event) => {
            if (!revealReady || event.pointerType !== 'mouse') return;
            const bounds = event.currentTarget.getBoundingClientRect();
            const xPct = ((event.clientX - bounds.left) / bounds.width) * 100;
            setHoveredDate(nearestFirstLightDay(timeline.needles, xPct));
          }}
          onPointerLeave={(event) => {
            if (event.pointerType === 'mouse') setHoveredDate(null);
          }}
          onPointerDown={(event) => {
            if (!revealReady || event.pointerType === 'mouse') return;
            const bounds = event.currentTarget.getBoundingClientRect();
            const date = nearestFirstLightDay(
              timeline.needles,
              ((event.clientX - bounds.left) / bounds.width) * 100
            );
            setHoveredDate((current) => (current === date ? null : date));
          }}
        >
          <FirstLightLiquidCanvas
            timeline={timeline}
            hoveredDate={effectiveHoveredDate}
            replayNonce={replayNonce}
            reducedMotion={reducedMotion}
            exiting={exiting}
            handoffPeakRef={handoffPeakRef}
            className={styles.firstLightLiquidCanvas}
          />

          {/* Accessible roving-tabindex keyboard scrubbers across every real active day */}
          {timeline.needles.map((needle, index) => {
            const metricAria =
              needle.tokens > 0
                ? `${formatCompactTokens(needle.tokens, i18n.language)} Token`
                : `${needle.calls.toLocaleString(i18n.language)} ${t('wrapped_story.calls_unit')}`;
            return (
              <div
                key={needle.id}
                role="listitem"
                className={styles.firstLightDayHitSlot}
                style={{ left: `${needle.xPct}%` }}
              >
                <button
                  type="button"
                  className={styles.firstLightDayHitBtn}
                  aria-label={`${formatMonthDayLocal(needle.date, i18n.language)} · ${metricAria}`}
                  tabIndex={index === focusedIndex ? 0 : -1}
                  onFocus={() => {
                    setFocusedIndex(index);
                    if (revealReady) setHoveredDate(needle.date);
                  }}
                  onBlur={() => setHoveredDate((prev) => (prev === needle.date ? null : prev))}
                  onKeyDown={(event) => {
                    if (event.key === ' ' || event.key === 'Enter') event.stopPropagation();
                    const step = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
                    if (!step) return;
                    event.preventDefault();
                    event.stopPropagation();
                    const next =
                      event.currentTarget.parentElement?.[
                        step > 0 ? 'nextElementSibling' : 'previousElementSibling'
                      ];
                    next?.querySelector('button')?.focus();
                  }}
                  onClick={(event) => {
                    if (revealReady && event.detail === 0) setHoveredDate(needle.date);
                  }}
                />
              </div>
            );
          })}
        </div>

        {/* Beat 3: Pixel-aligned real coordinate axis anchors */}
        <div className={styles.firstLightAxis} aria-label={t('wrapped_story.calendar_axis_aria')}>
          {timeline.firstNeedle && (
            <span
              className={styles.firstLightAnchor}
              data-kind="first"
              data-align={timeline.firstNeedle.xPct < 18 ? 'start' : 'center'}
              style={{ left: `${timeline.firstNeedle.xPct}%` }}
            >
              {formatMonthDayLocal(timeline.firstNeedle.date, i18n.language)}
              {!timeline.isSingleDay && ` · ${t('wrapped_story.first_light_anchor_first')}`}
            </span>
          )}
          {timeline.showPeakAnchor && timeline.peakNeedle && (
            <span
              className={styles.firstLightAnchor}
              data-kind="peak"
              data-align="center"
              data-offset-row={timeline.peakNeedsOffset}
              style={{ left: `${timeline.peakNeedle.xPct}%` }}
            >
              <span className={styles.firstLightPeakDot} aria-hidden="true" />
              {formatMonthDayLocal(timeline.peakNeedle.date, i18n.language)} ·{' '}
              {t('wrapped_story.first_light_anchor_peak')}
            </span>
          )}
          {timeline.showLastAnchor && timeline.lastNeedle && (
            <span
              className={styles.firstLightAnchor}
              data-kind="last"
              data-align={timeline.lastNeedle.xPct > 82 ? 'end' : 'center'}
              style={{ left: `${timeline.lastNeedle.xPct}%` }}
            >
              {formatMonthDayLocal(timeline.lastNeedle.date, i18n.language)} ·{' '}
              {t('wrapped_story.first_light_anchor_last')}
            </span>
          )}
        </div>

      </div>
    </section>
  );
}

/* ============================================================================
 * ACT 02 · SCALE — Interactive proportional Token ring
 * Visible arcs and accessible dimension controls share one preview and selection.
 * ========================================================================== */

export interface ContextScaleSceneProps {
  model: AfterEnterModel;
  scaleLens: ScaleLensId;
  previewLens: ScaleLensId | null;
  hitTestRing: (x: number, y: number) => ScaleLensId | null;
  reducedMotion: boolean;
  onSelectLens: (lens: ScaleLensId) => void;
  onPreviewLensChange: (lens: ScaleLensId | null) => void;
}

export function ContextScaleScene({
  model,
  scaleLens,
  previewLens,
  hitTestRing,
  reducedMotion,
  onSelectLens,
  onPreviewLensChange,
}: ContextScaleSceneProps) {
  const { t, i18n } = useTranslation();
  const [hoveredArc, setHoveredArc] = useState<ScaleLensId | null>(null);

  const breakdown = useMemo(() => {
    const totalTokens = Math.max(1, model.totalTokens);
    const cacheReadTokens = Math.max(0, Math.min(totalTokens, model.cacheReadTokens));
    const outputTokens = Math.max(0, Math.min(totalTokens - cacheReadTokens, model.regularOutputTokens));
    const reasoningTokens = Math.max(
      0,
      Math.min(totalTokens - cacheReadTokens - outputTokens, model.reasoningTokens)
    );
    const freshInputTokens = Math.max(0, totalTokens - cacheReadTokens - outputTokens - reasoningTokens);

    const cachePct = (cacheReadTokens / totalTokens) * 100;
    const freshInputPct = (freshInputTokens / totalTokens) * 100;
    const outputPct = (outputTokens / totalTokens) * 100;
    const reasoningPct = (reasoningTokens / totalTokens) * 100;
    const freshTotalPct = Math.max(0, 100 - cachePct);

    return {
      totalTokens,
      cacheReadTokens,
      freshInputTokens,
      outputTokens,
      reasoningTokens,
      cachePct,
      freshInputPct,
      outputPct,
      reasoningPct,
      freshTotalPct,
    };
  }, [model]);

  const displayLens = previewLens ?? scaleLens;

  const activeHeadline = useMemo(() => {
    const totalFmt = formatCompactTokens(model.totalTokens, i18n.language);
    const cacheFmt = formatCompactTokens(breakdown.cacheReadTokens, i18n.language);
    const inputFmt = formatCompactTokens(breakdown.freshInputTokens, i18n.language);
    const outputFmt = formatCompactTokens(breakdown.outputTokens, i18n.language);
    const reasonFmt = formatCompactTokens(breakdown.reasoningTokens, i18n.language);

    if (displayLens === 'cache') {
      return {
        digits: cacheFmt,
        unit: t('wrapped_story.lens_cache_unit'),
        sentence: t('wrapped_story.scale_sentence_cache', {
          share: breakdown.cachePct.toFixed(1),
          hit: (model.cacheHitRatio * 100).toFixed(1),
        }),
        accent: 'blue' as const,
      };
    }
    if (displayLens === 'input') {
      return {
        digits: inputFmt,
        unit: t('wrapped_story.lens_input_unit'),
        sentence: t('wrapped_story.scale_sentence_input', {
          share: breakdown.freshInputPct.toFixed(1),
        }),
        accent: 'amber' as const,
      };
    }
    if (displayLens === 'output') {
      return {
        digits: outputFmt,
        unit: t('wrapped_story.lens_output_unit'),
        sentence: t('wrapped_story.scale_sentence_output', {
          share: breakdown.outputPct.toFixed(1),
        }),
        accent: 'cyan' as const,
      };
    }
    if (displayLens === 'reasoning') {
      return {
        digits: reasonFmt,
        unit: t('wrapped_story.lens_reasoning_unit'),
        sentence: t('wrapped_story.scale_sentence_reasoning', {
          share: breakdown.reasoningPct.toFixed(1),
        }),
        accent: 'violet' as const,
      };
    }
    return {
      digits: totalFmt,
      unit: 'TOKENS',
      sentence:
        breakdown.cacheReadTokens > 0
          ? t('wrapped_story.scale_sentence_total_cache', {
              cache: cacheFmt,
              fresh: breakdown.freshTotalPct.toFixed(1),
            })
          : t('wrapped_story.scale_sentence_total_plain', {
              requests: model.totalRequests.toLocaleString(i18n.language),
            }),
      accent: 'blue' as const,
    };
  }, [breakdown, displayLens, i18n.language, model.cacheHitRatio, model.totalRequests, model.totalTokens, t]);

  const { primaryRow, secondaryRow, allOptions } = useMemo(() => {
    type LensOpt = {
      id: ScaleLensId;
      label: string;
      pctText: string | null;
      color: 'blue' | 'emerald' | 'amber' | 'cyan' | 'violet';
    };
    const row1: LensOpt[] = [{ id: 'total', label: t('wrapped_story.lens_total'), pctText: null, color: 'blue' }];
    if (breakdown.cacheReadTokens > 0) {
      row1.push({
        id: 'cache',
        label: t('wrapped_story.lens_cache'),
        pctText: `${breakdown.cachePct.toFixed(1)}%`,
        color: 'blue',
      });
    }
    if (breakdown.freshInputTokens > 0) {
      row1.push({
        id: 'input',
        label: t('wrapped_story.lens_input'),
        pctText: `${breakdown.freshInputPct.toFixed(1)}%`,
        color: 'amber',
      });
    }
    const row2: LensOpt[] = [];
    if (breakdown.outputTokens > 0) {
      row2.push({
        id: 'output',
        label: t('wrapped_story.lens_output'),
        pctText: `${breakdown.outputPct.toFixed(1)}%`,
        color: 'cyan',
      });
    }
    if (breakdown.reasoningTokens > 0) {
      row2.push({
        id: 'reasoning',
        label: t('wrapped_story.lens_reasoning'),
        pctText: `${breakdown.reasoningPct.toFixed(1)}%`,
        color: 'violet',
      });
    }
    return { primaryRow: row1, secondaryRow: row2, allOptions: [...row1, ...row2] };
  }, [breakdown, t]);

  const clearPreview = () => {
    setHoveredArc(null);
    onPreviewLensChange(null);
  };

  const toggleLens = (next: ScaleLensId) => {
    clearPreview();
    onSelectLens(scaleLens === next ? 'total' : next);
  };

  const cycleLens = () => {
    const ids = allOptions.map((o) => o.id);
    const curIdx = ids.indexOf(scaleLens);
    const nextId = ids[(curIdx + 1) % ids.length] ?? 'total';
    toggleLens(nextId);
  };

  const renderLensButton = (opt: (typeof allOptions)[number]) => {
    const isSelected = scaleLens === opt.id;
    const isHovered = previewLens === opt.id;
    return (
      <button
        key={opt.id}
        type="button"
        role="tab"
        aria-selected={isSelected}
        className={styles.theaterLensBtn}
        data-active={isSelected || isHovered ? 'true' : 'false'}
        data-selected={isSelected ? 'true' : 'false'}
        data-color={opt.color}
        onPointerEnter={(event) => {
          if (event.pointerType !== 'mouse') return;
          setHoveredArc(null);
          onPreviewLensChange(opt.id);
        }}
        onFocus={(event) => {
          if (event.currentTarget.matches(':focus-visible')) onPreviewLensChange(opt.id);
        }}
        onBlur={() => onPreviewLensChange(null)}
        onClick={() => toggleLens(opt.id)}
      >
        {opt.id !== 'total' && <span className={styles.semanticDot} data-color={opt.color} aria-hidden="true" />}
        <span>{opt.label}</span>
        {opt.pctText && <span className={styles.lensPct}>{opt.pctText}</span>}
      </button>
    );
  };

  return (
    <section
      className={styles.scaleStage}
      data-lens={displayLens}
      data-ring-hover={hoveredArc ?? undefined}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_02_name')}
      onPointerMove={(event) => {
        if (event.pointerType !== 'mouse' || (event.target as Element).closest('button')) return;
        const lens = hitTestRing(event.clientX, event.clientY);
        setHoveredArc(lens);
        onPreviewLensChange(lens);
      }}
      onPointerLeave={clearPreview}
      onClick={(event) => {
        if ((event.target as Element).closest('button')) return;
        const lens = hitTestRing(event.clientX, event.clientY);
        if (lens) toggleLens(lens);
        else if (event.target === event.currentTarget && scaleLens !== 'total') toggleLens('total');
      }}
    >
      <div className={styles.scaleRingCenter}>
        <span className={styles.scaleKicker}>02 · {t('wrapped_story.scene_02_name')}</span>
        <button
          type="button"
          className={styles.scaleRingHeroBtn}
          data-accent={activeHeadline.accent}
          onPointerEnter={clearPreview}
          onClick={cycleLens}
          aria-label={t('wrapped_story.lens_aria')}
        >
          <span className={styles.scaleRingDigits}>{activeHeadline.digits}</span>
          <span className={styles.scaleRingUnit}>{activeHeadline.unit}</span>
        </button>

        {/* Symmetric 3 + 2 pills nested cleanly along the circle's inner chord */}
        <div
          className={styles.scaleLensStack}
          role="tablist"
          aria-label={t('wrapped_story.lens_aria')}
        >
          <div className={styles.lensBar}>{primaryRow.map(renderLensButton)}</div>
          {secondaryRow.length > 0 && (
            <div className={styles.lensBar}>{secondaryRow.map(renderLensButton)}</div>
          )}
        </div>

        {/* Unboxed editorial insight — breathes directly inside the luminous ring */}
        <p className={styles.scaleRingInsight}>{activeHeadline.sentence}</p>

        {/* Hairline 3-column summary (zero nested box-in-box clutter) */}
        <div className={styles.scaleRingStats}>
          <div className={styles.scaleRingStatCell}>
            <span className={styles.scaleRingStatLabel}>{t('wrapped_story.scale_avg_daily')}</span>
            <strong className={styles.scaleRingStatVal}>
              {formatCompactTokens(Math.round(model.avgDailyTokens), i18n.language)}
            </strong>
          </div>
          {model.peakDayDate && model.peakDayTokens > 0 && (
            <div className={styles.scaleRingStatCell}>
              <span className={styles.scaleRingStatLabel}>
                {t('wrapped_story.scale_peak_day_label', {
                  date: formatMonthDayLocal(model.peakDayDate, i18n.language),
                })}
              </span>
              <strong className={styles.scaleRingStatVal}>
                {formatCompactTokens(model.peakDayTokens, i18n.language)}
              </strong>
            </div>
          )}
          <div className={styles.scaleRingStatCell}>
            <span className={styles.scaleRingStatLabel}>{t('wrapped_story.scale_requests')}</span>
            <strong className={styles.scaleRingStatVal}>
              {model.totalRequests.toLocaleString(i18n.language)}
            </strong>
          </div>
        </div>
      </div>

      <p className={styles.scaleRingHint}>{t('wrapped_story.scale_ring_hint')}</p>
    </section>
  );
}

/* ============================================================================
 * ACT 03 · GUESS THE LEAD — Scheme B: 3D Tilted Concentric Orbital Tuner
 * Left/top: Three.js 3-orbit silk orrery (split directly from Act 02's ring)
 * Right/bottom: ultra-clean transparent 3-row model index + ensemble resonance
 * ========================================================================== */

export interface GuessLeadStageSceneProps {
  model: AfterEnterModel;
  guessedModel: string | null;
  hoveredModel: string | null;
  soloModelName: string | null;
  reducedMotion: boolean;
  arenaRef: RefObject<HTMLDivElement | null>;
  tetherRef: RefObject<((anchor: { x: number; y: number; color: string } | null) => void) | null>;
  hitTestOrb: (x: number, y: number) => string | null;
  onHoverModel: (name: string | null) => void;
  onInteractCandidate: (modelName: string, instrumentIndex: number) => void;
  onPlayEnsemble: () => void;
}

export function GuessLeadStageScene({
  model,
  guessedModel,
  hoveredModel,
  soloModelName,
  reducedMotion,
  arenaRef,
  tetherRef,
  hitTestOrb,
  onHoverModel,
  onInteractCandidate,
  onPlayEnsemble,
}: GuessLeadStageSceneProps) {
  const { t, i18n } = useTranslation();
  const [hoveredOrb, setHoveredOrb] = useState<string | null>(null);
  const stageRef = useRef<HTMLElement | null>(null);
  const rowRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const tetherLineRef = useRef<SVGPolylineElement | null>(null);
  const tetherDotRef = useRef<SVGCircleElement | null>(null);
  const hoveredModelRef = useRef<string | null>(hoveredModel);

  useEffect(() => {
    hoveredModelRef.current = hoveredModel;
    if (!hoveredModel) {
      if (tetherLineRef.current) tetherLineRef.current.style.opacity = '0';
      if (tetherDotRef.current) tetherDotRef.current.style.opacity = '0';
    }
  }, [hoveredModel]);

  const revealed = Boolean(guessedModel) || model.guessMode === 'solo';
  const hasCandidates = model.ticketCandidates.length > 0;

  const baseCandidates = useMemo(() => {
    return model.ticketCandidates.slice(0, 3).map((cand, idx) => ({
      cand,
      orbitIdx: idx,
      brand: resolveModelBrand(cand.model.name),
    }));
  }, [model.ticketCandidates]);

  // After reveal, sort rows outer->inner by real Token share to match the gravity-resorted 3D orbits 1-to-1
  const displayCandidates = useMemo(() => {
    if (!revealed) return baseCandidates;
    return [...baseCandidates].sort((a, b) =>
      a.cand.isWinner !== b.cand.isWinner
        ? a.cand.isWinner
          ? -1
          : 1
        : b.cand.model.share_pct - a.cand.model.share_pct
    );
  }, [baseCandidates, revealed]);

  const maxSharePct = useMemo(
    () => Math.max(1, ...baseCandidates.map((entry) => entry.cand.model.share_pct)),
    [baseCandidates]
  );

  const topShareTotalPct = useMemo(
    () => displayCandidates.reduce((sum, entry) => sum + entry.cand.model.share_pct, 0),
    [displayCandidates]
  );

  // 60fps imperative SVG optical lead-line linking hovered 3D planet core -> right index row
  useEffect(() => {
    tetherRef.current = (anchor) => {
      const lineEl = tetherLineRef.current;
      const dotEl = tetherDotRef.current;
      const stageEl = stageRef.current;
      const targetName = hoveredModelRef.current;
      if (!lineEl || !dotEl || !stageEl || !anchor || !targetName) {
        if (lineEl) lineEl.style.opacity = '0';
        if (dotEl) dotEl.style.opacity = '0';
        return;
      }
      const rowEl = rowRefs.current[targetName];
      if (!rowEl) {
        lineEl.style.opacity = '0';
        dotEl.style.opacity = '0';
        return;
      }
      const stageRect = stageEl.getBoundingClientRect();
      const rowRect = rowEl.getBoundingClientRect();
      if (rowRect.left - stageRect.left < stageRect.width * 0.42) {
        lineEl.style.opacity = '0';
        dotEl.style.opacity = '0';
        return;
      }
      const x1 = anchor.x - stageRect.left;
      const y1 = anchor.y - stageRect.top;
      const x3 = rowRect.left - stageRect.left - 6;
      const y3 = rowRect.top + rowRect.height * 0.5 - stageRect.top;
      if (x3 - x1 < 22) {
        lineEl.style.opacity = '0';
        dotEl.style.opacity = '0';
        return;
      }
      const x2 = x3 - Math.min(44, Math.max(18, (x3 - x1) * 0.28));
      lineEl.setAttribute(
        'points',
        `${x1.toFixed(1)},${y1.toFixed(1)} ${x2.toFixed(1)},${y1.toFixed(1)} ${x3.toFixed(1)},${y3.toFixed(1)}`
      );
      lineEl.setAttribute('stroke', anchor.color);
      lineEl.style.opacity = '0.68';
      dotEl.setAttribute('cx', x3.toFixed(1));
      dotEl.setAttribute('cy', y3.toFixed(1));
      dotEl.setAttribute('fill', anchor.color);
      dotEl.style.opacity = '0.92';
    };
    return () => {
      tetherRef.current = null;
    };
  }, [tetherRef]);

  const titleText = !hasCandidates
    ? t('wrapped_story.guess_no_models')
    : model.guessMode === 'solo'
      ? t('wrapped_story.guess_solo_title', { model: model.topModel?.name ?? '' })
      : revealed && model.topModel
        ? t('wrapped_story.guess_revealed_title', { model: model.topModel.name })
        : t('wrapped_story.guess_title', { count: model.distinctModels });

  const subtitleText = !hasCandidates
    ? null
    : !guessedModel
      ? model.guessMode === 'solo'
        ? t('wrapped_story.guess_reveal_hint')
        : t('wrapped_story.guess_tuner_hint')
      : guessedModel === model.topModel?.name
        ? t('wrapped_story.guess_right_feedback')
        : model.hasCallVsTokenInversion && guessedModel === model.callLeader?.name
          ? t('wrapped_story.guess_wrong_inversion_feedback')
          : t('wrapped_story.guess_wrong_generic_feedback');

  const focusedEntry = useMemo(() => {
    if (!revealed || displayCandidates.length === 0) return null;
    const activeName = hoveredModel ?? soloModelName ?? model.topModel?.name ?? null;
    const rankIdx = displayCandidates.findIndex((c) => c.cand.model.name === activeName);
    const resolvedIdx = rankIdx >= 0 ? rankIdx : 0;
    return { ...displayCandidates[resolvedIdx], rank: resolvedIdx + 1 };
  }, [displayCandidates, hoveredModel, model.topModel?.name, revealed, soloModelName]);

  const hoveredBlindEntry = useMemo(() => {
    if (revealed || !hoveredModel) return null;
    return baseCandidates.find((c) => c.cand.model.name === hoveredModel) ?? null;
  }, [baseCandidates, hoveredModel, revealed]);

  const clearHover = () => {
    setHoveredOrb(null);
    onHoverModel(null);
  };

  return (
    <section
      ref={stageRef}
      className={styles.guessStage}
      data-revealed={revealed ? 'true' : 'false'}
      data-orb-hover={hoveredOrb ?? undefined}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_03_name')}
      onPointerMove={(event) => {
        if (event.pointerType !== 'mouse' || (event.target as Element).closest('button')) return;
        const hit = hitTestOrb(event.clientX, event.clientY);
        setHoveredOrb(hit);
        onHoverModel(hit);
      }}
      onPointerLeave={clearHover}
      onClick={(event) => {
        if ((event.target as Element).closest('button')) return;
        const hit = hitTestOrb(event.clientX, event.clientY);
        if (!hit) return;
        const entry = baseCandidates.find((c) => c.cand.model.name === hit);
        if (entry) onInteractCandidate(entry.cand.model.name, entry.cand.instrumentIndex);
      }}
    >
      <svg className={styles.guessTetherSvg} aria-hidden="true">
        <polyline
          ref={tetherLineRef}
          className={styles.guessTetherLine}
          fill="none"
          strokeWidth="1.25"
          strokeDasharray="3 4"
        />
        <circle ref={tetherDotRef} className={styles.guessTetherDot} r="3" />
      </svg>

      <header className={styles.guessHeader}>
        <span className={styles.scaleKicker}>03 · {t('wrapped_story.scene_03_name')}</span>
        <h1 className={styles.guessTitle}>{titleText}</h1>
        {subtitleText && <p className={styles.guessSub}>{subtitleText}</p>}
      </header>

      <div className={styles.guessWorkspace}>
        {/* Left/Top: 3D tilted concentric orbital tuner + self-contained center sanctuary readout */}
        <div ref={arenaRef} className={styles.guessArena} data-guess-arena="true">
          <div className={styles.guessCenterReadout} aria-live="polite">
            {revealed && focusedEntry ? (
              <>
                <span
                  className={styles.guessCenterTag}
                  style={{ '--guess-color': focusedEntry.cand.colorHex } as CSSProperties}
                >
                  {focusedEntry.cand.isWinner
                    ? t('wrapped_story.guess_rank_lead')
                    : `#${focusedEntry.rank}`}
                </span>
                <span className={styles.guessCenterPct}>{focusedEntry.cand.model.share_pct.toFixed(1)}%</span>
                <span className={styles.guessCenterSub}>
                  {t('wrapped_story.guess_center_token_share', {
                    tokens: formatCompactTokens(focusedEntry.cand.model.tokens, i18n.language),
                  })}
                </span>
                <span className={styles.guessCenterModelRow}>
                  {focusedEntry.brand.iconUrl ? (
                    <img
                      src={focusedEntry.brand.iconUrl}
                      alt=""
                      className={styles.guessCenterBrandIcon}
                      aria-hidden="true"
                    />
                  ) : (
                    <span className={styles.guessCenterBrandMonogram} aria-hidden="true">
                      {focusedEntry.brand.monogram}
                    </span>
                  )}
                  <span className={styles.guessCenterModelName}>{focusedEntry.cand.model.name}</span>
                </span>
              </>
            ) : hoveredBlindEntry ? (
              <>
                <span
                  className={styles.guessMysteryRing}
                  data-locked="true"
                  style={{ '--guess-color': hoveredBlindEntry.cand.colorHex } as CSSProperties}
                >
                  {hoveredBlindEntry.brand.iconUrl ? (
                    <img
                      src={hoveredBlindEntry.brand.iconUrl}
                      alt=""
                      className={styles.guessCenterBlindIcon}
                      aria-hidden="true"
                    />
                  ) : (
                    <span>{hoveredBlindEntry.brand.monogram}</span>
                  )}
                </span>
                <span className={styles.guessCenterModelName}>{hoveredBlindEntry.cand.model.name}</span>
                <span className={styles.guessCenterSub}>{t('wrapped_story.guess_center_pick_label')}</span>
              </>
            ) : (
              <>
                <span className={styles.guessMysteryRing} data-locked="false">
                  ?
                </span>
                <span className={styles.guessCenterSub}>{t('wrapped_story.guess_center_blind_label')}</span>
              </>
            )}
          </div>
        </div>

        {/* Right/Bottom: clear Top 3 token leaderboard + subtle top-right ensemble easter egg */}
        <div className={styles.guessIndexCol} onPointerLeave={clearHover}>
          {hasCandidates && (
            <div className={styles.guessIndexHeader}>
              <span className={styles.guessIndexSummary}>
                {revealed
                  ? t('wrapped_story.guess_top3_summary', {
                      count: displayCandidates.length,
                      pct: topShareTotalPct.toFixed(1),
                    })
                  : t('wrapped_story.guess_pick_header', { count: model.distinctModels })}
              </span>
              {revealed && displayCandidates.length > 1 && (
                <button
                  type="button"
                  className={styles.guessEnsembleMiniBtn}
                  data-guess-ensemble="true"
                  title={t('wrapped_story.guess_ensemble_btn')}
                  aria-label={t('wrapped_story.guess_ensemble_btn')}
                  onPointerEnter={clearHover}
                  onClick={onPlayEnsemble}
                >
                  <span aria-hidden="true">♪</span>
                  <span>{t('wrapped_story.guess_ensemble_mini')}</span>
                </button>
              )}
            </div>
          )}

          <div className={styles.guessTrackList}>
            {displayCandidates.map(({ cand, brand }, displayIdx) => {
              const rank = displayIdx + 1;
              const isWinner = revealed && cand.isWinner;
              const isCallLeader =
                revealed &&
                model.hasCallVsTokenInversion &&
                model.callLeader?.name === cand.model.name &&
                !cand.isWinner;
              const isUserPick =
                revealed && model.guessMode !== 'solo' && guessedModel === cand.model.name;
              const isHovered = hoveredModel === cand.model.name;
              const isFocused = revealed && focusedEntry?.cand.model.name === cand.model.name;
              const isSoloActive = revealed && soloModelName === cand.model.name;
              const barPct = Math.max(8, Math.round((cand.model.share_pct / maxSharePct) * 100));
              const rowStyle = { '--guess-color': cand.colorHex } as CSSProperties;

              return (
                <button
                  key={cand.model.name}
                  ref={(el) => {
                    rowRefs.current[cand.model.name] = el;
                  }}
                  type="button"
                  className={styles.guessTrackRow}
                  style={rowStyle}
                  data-candidate={cand.model.name}
                  data-winner={isWinner ? 'true' : 'false'}
                  data-hovered={isHovered ? 'true' : 'false'}
                  data-focused={isFocused ? 'true' : 'false'}
                  data-solo-active={isSoloActive ? 'true' : 'false'}
                  onPointerEnter={(event) => {
                    if (event.pointerType !== 'mouse') return;
                    setHoveredOrb(null);
                    onHoverModel(cand.model.name);
                  }}
                  onFocus={(event) => {
                    if (event.currentTarget.matches(':focus-visible')) onHoverModel(cand.model.name);
                  }}
                  onBlur={() => onHoverModel(null)}
                  onClick={() => onInteractCandidate(cand.model.name, cand.instrumentIndex)}
                >
                  <div className={styles.guessRowTop}>
                    <span className={styles.guessBrandWrap}>
                      {revealed ? (
                        <span className={styles.guessRankNum}>#{rank}</span>
                      ) : (
                        <span className={styles.guessOrbitDot} aria-hidden="true" />
                      )}
                      {brand.iconUrl ? (
                        <img src={brand.iconUrl} alt="" className={styles.guessBrandIcon} aria-hidden="true" />
                      ) : (
                        <span className={styles.guessBrandMonogram} aria-hidden="true">
                          {brand.monogram}
                        </span>
                      )}
                      <span className={styles.guessModelName}>{cand.model.name}</span>
                    </span>

                    {revealed ? (
                      <span className={styles.guessSharePct}>{cand.model.share_pct.toFixed(1)}%</span>
                    ) : (
                      <span className={styles.guessPickCue}>
                        <span>{t('wrapped_story.guess_pick_action')}</span>
                        <span className={styles.guessPromptArrow} aria-hidden="true">
                          →
                        </span>
                      </span>
                    )}
                  </div>

                  {revealed && (
                    <>
                      <div className={styles.guessShareTrack} aria-hidden="true">
                        <span className={styles.guessShareFill} style={{ width: `${barPct}%` }} />
                      </div>
                      <div className={styles.guessRowMeta}>
                        <span className={styles.guessMetricsText}>
                          {formatCompactTokens(cand.model.tokens, i18n.language)} Token ·{' '}
                          {cand.model.calls.toLocaleString(i18n.language)} {t('wrapped_story.calls_unit')}
                        </span>
                        <span className={styles.guessBadgeGroup}>
                          {isUserPick && (
                            <span className={styles.guessPickedTag}>
                              {t('wrapped_story.guess_your_pick_tag')}
                            </span>
                          )}
                          {isWinner && (
                            <span className={styles.guessWinnerTag}>{t('wrapped_story.guess_lead_badge')}</span>
                          )}
                          {isCallLeader && (
                            <span className={styles.guessCallLeaderTag}>
                              {t('wrapped_story.guess_calls_leader_tag')}
                            </span>
                          )}
                        </span>
                      </div>
                    </>
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </section>
  );
}

/* ============================================================================
 * ACT 04 · REMEMBER THE DAY —《突然认出那一天》
 * Pure Dark Theater 24-Hour Horizontal Stage synced to WebGL Amber Spotlight.
 * No cream card, no duplicate charts — Date, Hour, OMP & Models ARE the stars.
 * ========================================================================== */

export interface PeakDayStageSceneProps {
  model: AfterEnterModel;
  selectedHour: number;
  hoveredHour: number | null;
  memoryNote: string;
  showMemoryInput: boolean;
  arenaRef: RefObject<HTMLDivElement | null>;
  anchorRef: RefObject<
    ((payload: {
      tip: { x: number; y: number; color: string } | null;
      cardinals: Array<{ hour: number; x: number; y: number }>;
    } | null) => void) | null
  >;
  hitTestSundial: (x: number, y: number) => number | null;
  onHoverHour: (hour: number | null) => void;
  onSelectHour: (hour: number) => void;
  onChangeMemoryNote: (val: string) => void;
  onToggleMemoryInput: (open: boolean) => void;
}

export function PeakDayStageScene({
  model,
  selectedHour,
  hoveredHour,
  memoryNote,
  showMemoryInput,
  arenaRef,
  anchorRef,
  hitTestSundial,
  onHoverHour,
  onSelectHour,
  onChangeMemoryNote,
  onToggleMemoryInput,
}: PeakDayStageSceneProps) {
  const { t, i18n } = useTranslation();
  const [orbHoveredHour, setOrbHoveredHour] = useState<number | null>(null);
  const stageRef = useRef<HTMLElement | null>(null);
  const lensAnchorRef = useRef<HTMLDivElement | null>(null);
  const tetherLineRef = useRef<SVGPolylineElement | null>(null);
  const tetherDotRef = useRef<SVGCircleElement | null>(null);
  const cardinalRefs = useRef<Record<number, HTMLSpanElement | null>>({});

  const peakVal = useMemo(
    () => (model.hasPeakDayHourly ? Math.max(1, ...model.peakDayHourly) : 1),
    [model.hasPeakDayHourly, model.peakDayHourly]
  );
  const hourlySum = useMemo(
    () => (model.hasPeakDayHourly ? model.peakDayHourly.reduce((acc, v) => acc + Math.max(0, v), 0) : 0),
    [model.hasPeakDayHourly, model.peakDayHourly]
  );

  const activeHour = hoveredHour ?? selectedHour;
  const activeVal = model.hasPeakDayHourly ? (model.peakDayHourly[activeHour] ?? 0) : 0;
  const activeHourLabel = `${String(activeHour).padStart(2, '0')}:00`;
  const nextHourLabel = `${String((activeHour + 1) % 24).padStart(2, '0')}:00`;
  const peakHourLabel = `${String(model.peakDayHourPeak).padStart(2, '0')}:00`;
  const isViewingPeak = activeHour === model.peakDayHourPeak;
  const activeSharePct = hourlySum > 0 && activeVal > 0 ? (activeVal / hourlySum) * 100 : 0;
  const activeBarPct = activeVal > 0 ? Math.max(6, Math.round((activeVal / peakVal) * 100)) : 0;

  const activeCompactVal =
    model.peakDayHourlyBasis === 'calls'
      ? activeVal.toLocaleString(i18n.language)
      : formatCompactTokens(activeVal, i18n.language);
  const activeUnitLabel =
    model.peakDayHourlyBasis === 'calls' ? t('wrapped_story.calls_unit') : 'Token';

  const dateLabel = model.peakDayDate
    ? formatMonthDayLocal(model.peakDayDate, i18n.language)
    : `${model.year}`;

  const periodKey = getDayPeriodKey(model.peakDayHourPeak);
  const questionKey = model.isInstanceScope
    ? `wrapped_story.remember_stage_q_instance_${periodKey}`
    : `wrapped_story.remember_stage_q_personal_${periodKey}`;

  const peakDayClues = model.peakDayClues;
  const clientBrand = useMemo(
    () => (peakDayClues?.topClientLabel ? resolveClientBrand('', peakDayClues.topClientLabel) : null),
    [peakDayClues]
  );
  const modelCostars = useMemo(
    () =>
      (peakDayClues?.topModels ?? []).map((name) => ({
        name,
        brand: resolveModelBrand(name),
      })),
    [peakDayClues]
  );

  // 60fps imperative SVG optical tether + projected 4-cardinal astronomical rim stamps (00/06/12/18)
  useEffect(() => {
    anchorRef.current = (payload) => {
      const lineEl = tetherLineRef.current;
      const dotEl = tetherDotRef.current;
      const stageEl = stageRef.current;
      const lensEl = lensAnchorRef.current;
      const arenaEl = arenaRef.current;

      if (!payload || !stageEl) {
        if (lineEl) lineEl.style.opacity = '0';
        if (dotEl) dotEl.style.opacity = '0';
        return;
      }

      const stageRect = stageEl.getBoundingClientRect();

      if (arenaEl) {
        const arenaRect = arenaEl.getBoundingClientRect();
        for (const c of payload.cardinals) {
          const el = cardinalRefs.current[c.hour];
          if (!el) continue;
          const cx = c.x - arenaRect.left;
          const cy = c.y - arenaRect.top;
          el.style.transform = `translate3d(${cx.toFixed(1)}px, ${cy.toFixed(1)}px, 0) translate(-50%, -50%)`;
          el.style.opacity = '1';
        }
      }

      if (!lineEl || !dotEl || !lensEl || !payload.tip) {
        if (lineEl) lineEl.style.opacity = '0';
        if (dotEl) dotEl.style.opacity = '0';
        return;
      }

      const lensRect = lensEl.getBoundingClientRect();
      // Left-to-right optical tether: lens card right edge -> glowing diamond tip of right 3D spire
      const x1 = lensRect.right - stageRect.left + 6;
      const y1 = lensRect.top + 28 - stageRect.top;
      const x3 = payload.tip.x - stageRect.left;
      const y3 = payload.tip.y - stageRect.top;
      if (x3 - x1 < 18 || lensRect.right > stageRect.left + stageRect.width * 0.62) {
        lineEl.style.opacity = '0';
        dotEl.style.opacity = '0';
        return;
      }
      const x2 = x1 + Math.min(46, Math.max(16, (x3 - x1) * 0.22));
      lineEl.setAttribute(
        'points',
        `${x1.toFixed(1)},${y1.toFixed(1)} ${x2.toFixed(1)},${y1.toFixed(1)} ${x3.toFixed(1)},${y3.toFixed(1)}`
      );
      lineEl.setAttribute('stroke', payload.tip.color);
      lineEl.style.opacity = '0.62';
      dotEl.setAttribute('cx', x1.toFixed(1));
      dotEl.setAttribute('cy', y1.toFixed(1));
      dotEl.setAttribute('fill', payload.tip.color);
      dotEl.style.opacity = '0.9';
    };
    return () => {
      anchorRef.current = null;
    };
  }, [anchorRef, arenaRef]);

  const handleStagePointerMove = useCallback(
    (e: React.PointerEvent<HTMLElement>) => {
      if (e.pointerType !== 'mouse') return;
      const target = e.target as HTMLElement | null;
      if (target?.closest('[data-sundial-index="true"]')) {
        if (orbHoveredHour !== null) setOrbHoveredHour(null);
        return;
      }
      const hit = hitTestSundial(e.clientX, e.clientY);
      if (hit !== orbHoveredHour) {
        setOrbHoveredHour(hit);
        onHoverHour(hit);
      }
    },
    [hitTestSundial, onHoverHour, orbHoveredHour]
  );

  const handleStagePointerLeave = useCallback(() => {
    setOrbHoveredHour(null);
    onHoverHour(null);
  }, [onHoverHour]);

  const handleStageClick = useCallback(
    (e: React.MouseEvent<HTMLElement>) => {
      const target = e.target as HTMLElement | null;
      if (target?.closest('button, input, [data-sundial-index="true"]')) return;
      const hit = hitTestSundial(e.clientX, e.clientY);
      if (hit !== null) {
        onSelectHour(hit);
      }
    },
    [hitTestSundial, onSelectHour]
  );

  return (
    <section
      ref={stageRef}
      className={styles.sundialStage}
      data-sundial-hover={orbHoveredHour !== null ? String(orbHoveredHour) : undefined}
      aria-label={t('wrapped_story.scene_04_name')}
      onPointerMove={handleStagePointerMove}
      onPointerLeave={handleStagePointerLeave}
      onClick={handleStageClick}
    >
      {/* 60fps imperative optical lead-line linking active 3D needle star-tip -> right lens */}
      <svg className={styles.sundialTetherSvg} aria-hidden="true">
        <polyline
          ref={tetherLineRef}
          className={styles.sundialTetherLine}
          fill="none"
          strokeWidth="1.2"
          strokeDasharray="3 3"
        />
        <circle ref={tetherDotRef} className={styles.sundialTetherDot} r="3" />
      </svg>

      {/* Top Editorial Header (same breathing rhythm as Acts 02 & 03) */}
      <header className={styles.sundialHeader}>
        <span className={styles.dayKicker}>04 · {t('wrapped_story.scene_04_name')}</span>
        <div className={styles.sundialTitleRow}>
          <h1 className={styles.sundialDateTitle}>{dateLabel}</h1>
          {model.peakVsOtherActiveRatio !== null && (
            <span className={styles.sundialRatioBadge}>
              ×{model.peakVsOtherActiveRatio}
            </span>
          )}
        </div>
        <p className={styles.sundialSubtitle}>
          {model.peakVsOtherActiveRatio !== null
            ? t('wrapped_story.remember_stage_day_total_ratio', {
                tokens: formatCompactTokens(model.peakDayTokens, i18n.language),
                ratio: model.peakVsOtherActiveRatio,
              })
            : t('wrapped_story.remember_stage_day_total', {
                tokens: formatCompactTokens(model.peakDayTokens, i18n.language),
              })}
        </p>
      </header>

      {/* Split Borderless Workspace: Left Transparent Telemetry | Right 3D 24h Luminous Spires */}
      <div className={styles.sundialWorkspace}>
        {/* Left (Desktop) / Bottom (Mobile): Transparent Telemetry + Brand Co-Stars */}
        <div className={styles.sundialIndexCol} data-sundial-index="true">
          {/* Row 1: Active Hour Lens (Origin for Left -> Right 60fps Optical Tether) */}
          {model.hasPeakDayHourly ? (
            <div
              ref={lensAnchorRef}
              className={styles.sundialHourLens}
              data-peak={isViewingPeak ? 'true' : 'false'}
            >
              <div className={styles.sundialLensTop}>
                <span className={styles.sundialLensWindow}>
                  {activeHourLabel} – {nextHourLabel}
                </span>
                {isViewingPeak ? (
                  <span className={styles.dayPeakPill}>{t('wrapped_story.remember_peak_badge')}</span>
                ) : (
                  <button
                    type="button"
                    className={styles.dayReturnPeakBtn}
                    onClick={() => {
                      onHoverHour(null);
                      onSelectHour(model.peakDayHourPeak);
                    }}
                  >
                    {t('wrapped_story.remember_back_to_peak', { hour: peakHourLabel })}
                  </button>
                )}
              </div>

              <div className={styles.sundialLensMetricRow}>
                <strong className={styles.sundialLensValue}>
                  {activeCompactVal} <span className={styles.sundialLensUnit}>{activeUnitLabel}</span>
                </strong>
                <span className={styles.sundialLensShare}>
                  {activeVal > 0
                    ? `${activeSharePct.toFixed(1)}%`
                    : t('wrapped_story.remember_hour_silent')}
                </span>
              </div>

              <div className={styles.sundialLensBarTrack} aria-hidden="true">
                <div
                  className={styles.sundialLensBarFill}
                  style={{ width: `${activeBarPct}%` }}
                />
              </div>

              {/* Precision 24-tick interactive micro-scrubber (keyboard + touch + mouse) */}
              <div
                className={styles.sundialTickScrubber}
                role="group"
                aria-label={t('wrapped_story.day_wave_aria')}
                onPointerLeave={() => onHoverHour(null)}
              >
                {model.peakDayHourly.map((val, hour) => {
                  const hPct = val > 0 ? Math.max(18, Math.round((val / peakVal) * 100)) : 12;
                  const isAct = activeHour === hour;
                  const isSel = selectedHour === hour;
                  const isPk = hour === model.peakDayHourPeak && val > 0;
                  return (
                    <button
                      key={hour}
                      type="button"
                      className={styles.sundialTickBtn}
                      data-active={isAct ? 'true' : 'false'}
                      data-selected={isSel ? 'true' : 'false'}
                      data-peak={isPk ? 'true' : 'false'}
                      data-empty={val <= 0 ? 'true' : 'false'}
                      aria-pressed={isSel}
                      aria-label={`${String(hour).padStart(2, '0')}:00 · ${
                        model.peakDayHourlyBasis === 'calls'
                          ? `${val.toLocaleString(i18n.language)} ${t('wrapped_story.calls_unit')}`
                          : formatCompactTokens(val, i18n.language)
                      }`}
                      onPointerEnter={(e) => {
                        if (e.pointerType === 'mouse') onHoverHour(hour);
                      }}
                      onClick={() => onSelectHour(hour)}
                    >
                      <span
                        className={styles.sundialTickFill}
                        style={{ height: `${hPct}%` }}
                        aria-hidden="true"
                      />
                    </button>
                  );
                })}
              </div>
              <div className={styles.sundialTickAxis} aria-hidden="true">
                <span>00</span>
                <span>06</span>
                <span>12</span>
                <span>18</span>
                <span>23</span>
              </div>
            </div>
          ) : (
            <p className={styles.dayNoHourly}>{t('wrapped_story.remember_day_no_hourly')}</p>
          )}

          {/* Row 2: Transparent Hairline Co-Stars with Brand Icons */}
          {peakDayClues && (
            <div className={styles.sundialClues} aria-label={t('wrapped_story.remember_clues_aria')}>
              {peakDayClues.topClientLabel && (
                <div className={styles.sundialClueRow}>
                  <span className={styles.costarRole}>{t('wrapped_story.remember_clue_client')}</span>
                  <span className={styles.costarChip}>
                    {clientBrand?.iconUrl && (
                      <img src={clientBrand.iconUrl} alt="" className={styles.costarIcon} aria-hidden="true" />
                    )}
                    <span className={styles.costarNameClient}>{peakDayClues.topClientLabel}</span>
                  </span>
                </div>
              )}
              {modelCostars.length > 0 && (
                <div className={styles.sundialClueRow}>
                  <span className={styles.costarRole}>{t('wrapped_story.remember_clue_model_single')}</span>
                  <span className={styles.sundialClueModels}>
                    {modelCostars.map(({ name, brand }) => (
                      <span key={name} className={styles.costarChip}>
                        {brand.iconUrl && (
                          <img src={brand.iconUrl} alt="" className={styles.costarIcon} aria-hidden="true" />
                        )}
                        <span className={styles.costarNameModel}>{name}</span>
                      </span>
                    ))}
                  </span>
                </div>
              )}
              {peakDayClues.calls > 0 && (
                <div className={styles.sundialClueRow}>
                  <span className={styles.costarRole}>{t('wrapped_story.remember_clue_calls')}</span>
                  <span className={styles.costarNameStat}>
                    {peakDayClues.calls.toLocaleString(i18n.language)}
                  </span>
                </div>
              )}
            </div>
          )}

          {/* Row 3: Quiet Emotional Question + Optional Memory Note */}
          <div className={styles.sundialFooter}>
            <p className={styles.sundialQuestion}>{t(questionKey)}</p>
            {!showMemoryInput ? (
              <button
                type="button"
                className={styles.dayNoteTrigger}
                onClick={() => onToggleMemoryInput(true)}
              >
                {memoryNote ? `“${memoryNote}”` : t('wrapped_story.remember_write_cta')}
              </button>
            ) : (
              <div className={styles.dayNoteForm}>
                <input
                  type="text"
                  className={styles.dayNoteInput}
                  maxLength={80}
                  value={memoryNote}
                  placeholder={t('wrapped_story.remember_input_placeholder')}
                  onChange={(e) => onChangeMemoryNote(e.target.value)}
                />
                <button
                  type="button"
                  className={styles.dayNoteTrigger}
                  onClick={() => onToggleMemoryInput(false)}
                >
                  {t('wrapped_story.done')}
                </button>
              </div>
            )}
          </div>
        </div>

        {/* Right (Desktop) / Top (Mobile): Frameless 3D 24-Hour Luminous Horizon Spires */}
        <div ref={arenaRef} className={styles.sundialArena} data-sundial-arena="true">
          {[0, 6, 12, 18, 23].map((h) => (
            <span
              key={h}
              ref={(el) => {
                cardinalRefs.current[h] = el;
              }}
              className={styles.sundialCardinal}
              data-active={activeHour === h ? 'true' : 'false'}
              aria-hidden="true"
            >
              {String(h).padStart(2, '0')}
            </span>
          ))}
        </div>
      </div>
    </section>
  );
}

/* ============================================================================
 * ACT 05 · POLYPHONY —《从独奏进入合奏》
 * Real Multi-Lane Concurrent Request Timeline.
 * Playhead sweeps smoothly from solo to full 32-voice simultaneous ignition
 * at the exact real Amber peak moment, with Rose active lanes + real models.
 * ========================================================================== */

export interface EnsemblePolyphonySceneProps {
  model: AfterEnterModel;
  climaxBloomed: boolean;
  climaxEntryNonce: number;
  slowMo: boolean;
  reducedMotion: boolean;
  onReplaySlow: () => void;
  onNormalSpeed: () => void;
}

export function EnsemblePolyphonyScene({
  model,
  climaxBloomed,
  climaxEntryNonce,
  slowMo,
  reducedMotion,
  onReplaySlow,
  onNormalSpeed,
}: EnsemblePolyphonySceneProps) {
  const { t, i18n } = useTranslation();
  const [sweepFrac, setSweepFrac] = useState<number>(reducedMotion ? 1 : 0);
  const [hoveredLaneId, setHoveredLaneId] = useState<number | null>(null);
  const sweepRafRef = useRef<number | null>(null);

  const ensemble = useMemo(() => {
    const winStart = model.burstWindowStartMs;
    const winEnd = model.burstWindowEndMs;
    const winMs = Math.max(1000, winEnd - winStart);
    const peakFrac =
      winStart > 0 && model.peakConcurrencyAtMs >= winStart && model.peakConcurrencyAtMs <= winEnd
        ? (model.peakConcurrencyAtMs - winStart) / winMs
        : 0.5;

    const lanes = model.burstTracks.map((tr, idx) => {
      const start = Math.max(0, Math.min(0.995, tr.offsetMs / winMs));
      const end = Math.max(start + 0.008, Math.min(1, (tr.offsetMs + tr.durationMs) / winMs));
      return {
        id: idx,
        lane: tr.lane,
        start,
        end,
        durationSec: Math.max(0.1, tr.durationMs / 1000),
        model: tr.model,
        activeAtPeak: tr.activeAtPeak,
        failed: tr.failed,
      };
    });

    const laneCount = Math.max(1, model.burstLaneCount);
    const peakTracks = lanes.filter((l) => l.activeAtPeak);
    const byModel = new Map<string, number>();
    for (const tr of peakTracks.length > 0 ? peakTracks : lanes) {
      byModel.set(tr.model, (byModel.get(tr.model) ?? 0) + 1);
    }
    const castModels = Array.from(byModel.entries())
      .map(([name, count]) => ({ name, count, brand: resolveModelBrand(name) }))
      .sort((a, b) => b.count - a.count)
      .slice(0, 5);

    return {
      winMs,
      peakFrac,
      lanes,
      laneCount,
      castModels,
      windowSeconds: Math.round(winMs / 1000),
    };
  }, [model]);

  // Drive snappy playhead sweep synced to buildup -> climax peak (~1.45s normal, 2.6s slow replay)
  useEffect(() => {
    if (reducedMotion) {
      return undefined;
    }
    if (sweepRafRef.current !== null) {
      window.cancelAnimationFrame(sweepRafRef.current);
      sweepRafRef.current = null;
    }

    const startTime = performance.now();
    const toPeakMs = slowMo ? 2600 : 1450;
    const afterPeakMs = slowMo ? 2400 : 1150;
    const peakF = Math.max(0.12, Math.min(0.88, ensemble.peakFrac));

    const tick = (now: number) => {
      const elapsed = now - startTime;
      let frac: number;
      if (elapsed <= toPeakMs) {
        const p = elapsed / toPeakMs;
        // Slight ease-in-out building into the exact peak chord
        const eased = p < 0.5 ? 2 * p * p : 1 - Math.pow(-2 * p + 2, 2) / 2;
        frac = eased * peakF;
      } else {
        const p = Math.min(1, (elapsed - toPeakMs) / afterPeakMs);
        const eased = 1 - Math.pow(1 - p, 2);
        frac = peakF + eased * (1 - peakF);
      }
      setSweepFrac(frac);
      if (frac < 0.999) {
        sweepRafRef.current = window.requestAnimationFrame(tick);
      } else {
        sweepRafRef.current = null;
      }
    };

    sweepRafRef.current = window.requestAnimationFrame(tick);
    return () => {
      if (sweepRafRef.current !== null) {
        window.cancelAnimationFrame(sweepRafRef.current);
        sweepRafRef.current = null;
      }
    };
  }, [climaxEntryNonce, ensemble.peakFrac, reducedMotion, slowMo]);

  // If reducedMotion or Opus audio clock triggers bloom early, ensure sweep immediately reaches/crosses peak
  const effectiveSweep = reducedMotion
    ? 1
    : climaxBloomed
      ? Math.max(sweepFrac, ensemble.peakFrac + 0.01)
      : sweepFrac;
  const reachedPeak = climaxBloomed || effectiveSweep >= ensemble.peakFrac - 0.005;

  // Live active count at current sweep position (or real observed peak once settled)
  const liveActiveCount = useMemo(() => {
    if (ensemble.lanes.length === 0) return model.peakConcurrency;
    if (reachedPeak && effectiveSweep >= 0.95) return model.peakConcurrency;
    let c = 0;
    for (const lane of ensemble.lanes) {
      if (lane.start <= effectiveSweep && lane.end >= effectiveSweep) c += 1;
    }
    return reachedPeak ? Math.max(c, model.peakConcurrency) : c;
  }, [effectiveSweep, ensemble.lanes, model.peakConcurrency, reachedPeak]);

  const peakClock = model.peakConcurrencyAtMs
    ? formatClockFromMsLocal(model.peakConcurrencyAtMs, model.timezone, i18n.language)
    : t('wrapped_story.scene_05_name');

  const viewW = 960;
  const viewH = 264;
  const padX = 16;
  const padY = 18;
  const plotW = viewW - padX * 2;
  const plotH = viewH - padY * 2;
  const laneStep = plotH / Math.max(1, ensemble.laneCount);
  const barStroke = Math.max(1.8, Math.min(4.2, laneStep * 0.56));
  const peakX = padX + ensemble.peakFrac * plotW;
  const sweepX = padX + effectiveSweep * plotW;

  return (
    <section
      className={styles.ensembleStage}
      data-bloomed={reachedPeak ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_05_name')}
    >
      <div className={styles.ensembleHeader}>
        <span className={styles.ensembleTimestamp}>05 · {peakClock}</span>
        <h1 className={styles.ensembleHeadline}>
          {model.peakConcurrency > 1 ? (
            <>
              <span>{t('wrapped_story.ensemble_headline_prefix')}</span>
              <span className={styles.ensemblePeakNum}>
                {reachedPeak ? model.peakConcurrency : Math.max(1, liveActiveCount)}
              </span>
              <span>{t('wrapped_story.ensemble_headline_suffix')}</span>
            </>
          ) : (
            t('wrapped_story.polyphony_serial_desc')
          )}
        </h1>
      </div>

      {/* Real Multi-Lane Horizontal Ensemble Timeline */}
      {ensemble.lanes.length > 0 ? (
        <div className={styles.ensembleBoard} onPointerLeave={() => setHoveredLaneId(null)}>
          <div className={styles.ensembleBoardTop}>
            <span className={styles.ensembleBoardMeta}>
              {(() => {
                const hl = hoveredLaneId !== null ? ensemble.lanes.find((l) => l.id === hoveredLaneId) : null;
                if (hl) {
                  return `${hl.model} · ${t('wrapped_story.ensemble_lane_duration', {
                    sec: hl.durationSec.toFixed(1),
                  })}${hl.activeAtPeak ? ` · ${t('wrapped_story.remember_peak_badge')}` : ''}`;
                }
                return t('wrapped_story.ensemble_window_meta', {
                  seconds: ensemble.windowSeconds,
                  total: model.burstOverlappingCount || ensemble.lanes.length,
                });
              })()}
            </span>
            <span className={styles.ensemblePeakTag} data-active={reachedPeak ? 'true' : 'false'}>
              <span className={styles.semanticDot} data-color="rose" aria-hidden="true" />
              <span>
                {t('wrapped_story.ensemble_peak_tag', { peak: model.peakConcurrency })}
              </span>
            </span>
          </div>

          <svg
            className={styles.ensembleSvg}
            viewBox={`0 0 ${viewW} ${viewH}`}
            role="img"
            aria-label={t('wrapped_story.ensemble_aria', {
              peak: model.peakConcurrency,
              lanes: ensemble.lanes.length,
            })}
          >
            {/* Subtle luminous peak corridor band around conductor line */}
            <rect
              x={Math.max(padX, peakX - 28)}
              y={padY}
              width={56}
              height={plotH}
              className={reachedPeak ? styles.peakCorridorActive : styles.peakCorridorWaiting}
            />

            {/* Subtle horizontal lane rails */}
            <line x1={padX} y1={padY} x2={viewW - padX} y2={padY} className={styles.laneFrameRule} />
            <line
              x1={padX}
              y1={viewH - padY}
              x2={viewW - padX}
              y2={viewH - padY}
              className={styles.laneFrameRule}
            />
            {[0.25, 0.5, 0.75].map((tick) => (
              <line
                key={tick}
                x1={padX + tick * plotW}
                y1={padY}
                x2={padX + tick * plotW}
                y2={viewH - padY}
                className={styles.laneGridRule}
              />
            ))}

            {/* Real Request Lanes */}
            {ensemble.lanes.map((lane) => {
              const y = padY + (lane.lane + 0.5) * laneStep;
              const x1 = padX + lane.start * plotW;
              const fullX2 = padX + lane.end * plotW;
              const visibleX2 = Math.min(fullX2, sweepX);
              const started = effectiveSweep >= lane.start;
              const ignitedPeak = lane.activeAtPeak && reachedPeak;
              const isHoveredLane = hoveredLaneId === lane.id;

              return (
                <g
                  key={lane.id}
                  className={styles.laneHitGroup}
                  onPointerEnter={() => setHoveredLaneId(lane.id)}
                >
                  <line
                    x1={x1}
                    y1={y}
                    x2={fullX2}
                    y2={y}
                    strokeWidth={Math.max(8, laneStep)}
                    className={styles.laneHitArea}
                  />
                  <line
                    x1={x1}
                    y1={y}
                    x2={fullX2}
                    y2={y}
                    strokeWidth={Math.max(1, barStroke * 0.45)}
                    className={styles.laneGhost}
                  />
                  {started && visibleX2 > x1 + 0.5 && (
                    <line
                      x1={x1}
                      y1={y}
                      x2={visibleX2}
                      y2={y}
                      strokeWidth={
                        isHoveredLane
                          ? barStroke * 1.45
                          : ignitedPeak
                            ? barStroke
                            : Math.max(1.4, barStroke * 0.72)
                      }
                      strokeLinecap="round"
                      className={
                        isHoveredLane
                          ? styles.laneHovered
                          : ignitedPeak
                            ? styles.laneActiveRose
                            : styles.laneContextBlue
                      }
                    />
                  )}
                  {ignitedPeak && (
                    <circle
                      cx={peakX}
                      cy={y}
                      r={Math.max(2.0, Math.min(3.4, laneStep * 0.36))}
                      className={styles.lanePeakNode}
                    />
                  )}
                </g>
              );
            })}

            {/* Amber Conductor Line at Exact Real Peak Timestamp */}
            <line
              x1={peakX}
              y1={4}
              x2={peakX}
              y2={viewH - 4}
              className={reachedPeak ? styles.conductorPeakActive : styles.conductorPeakWaiting}
            />
            <circle cx={peakX} cy={6} r={3.5} className={styles.conductorHead} />

            {/* Moving Playhead while sweeping */}
            {effectiveSweep < 0.995 && (
              <line
                x1={sweepX}
                y1={padY}
                x2={sweepX}
                y2={viewH - padY}
                className={styles.sweepLine}
              />
            )}
          </svg>

          <div className={styles.ensembleAxis}>
            <span>0s</span>
            <span>{Math.round(ensemble.windowSeconds / 2)}s</span>
            <span>{ensemble.windowSeconds}s</span>
          </div>
        </div>
      ) : (
        <div className={styles.ensembleFallback}>
          <p className={styles.dayNoHourly}>{t('wrapped_story.ensemble_no_traces')}</p>
        </div>
      )}

      {/* Participating Real Models with Brand Icons + Replay Control */}
      <div className={styles.ensembleFooter}>
        {ensemble.castModels.length > 0 && (
          <div className={styles.ensembleCastRow} aria-label={t('wrapped_story.polyphony_models_aria')}>
            {ensemble.castModels.map((item) => (
              <span key={item.name} className={styles.ensembleModelTag}>
                {item.brand.iconUrl && (
                  <img src={item.brand.iconUrl} alt="" className={styles.ensembleBrandIcon} aria-hidden="true" />
                )}
                <span className={styles.ensembleModelName}>{item.name}</span>
                <span className={styles.ensembleModelCount}>×{item.count}</span>
              </span>
            ))}
          </div>
        )}

        <div className={styles.ensembleActions}>
          {model.burstSampled && (
            <span className={styles.sampledWhisper}>{t('wrapped_story.polyphony_sampled_note')}</span>
          )}
          <button type="button" className={styles.replayBtn} onClick={onReplaySlow}>
            {t('wrapped_story.polyphony_replay_slow')}
          </button>
          {slowMo && (
            <button type="button" className={styles.replayBtn} onClick={onNormalSpeed}>
              {t('wrapped_story.polyphony_normal_speed')}
            </button>
          )}
        </div>
      </div>
    </section>
  );
}
