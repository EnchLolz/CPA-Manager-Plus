import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { formatCompactTokens } from '../model/scenes';
import type { ScaleLensId } from './AfterEnterStage';
import {
  getModelColor,
  getRoleI18nKeys,
  type AfterEnterModel,
  type AfterEnterRoleId,
  type KeycapMaterialId,
} from './storyModel';
import { RoleEmblem } from './RoleEmblem';
import { cpampSymbolColor, resolveClientBrand, resolveModelBrand } from './storyBrandIcons';
import { FirstLightLiquidCanvas } from './FirstLightLiquidCanvas';
import { buildFirstLightTimeline, nearestFirstLightDay, type FirstLightNeedle } from './firstLightTimeline';
import {
  buildOvertureMedallions,
  buildOvertureShards,
  type MetricGlyphKind,
} from './overtureConstellation';
import {
  copyCanvasPngToClipboard,
  downloadCanvasPng,
  preloadPassBrandIcons,
  renderObsidianPassCanvas,
  type PassLayoutKind,
  type PublicShareOptions,
} from './afterEnterExport';
import {
  REEL_DURATION_SEC,
  REEL_HEIGHT,
  REEL_WIDTH,
  renderHighlightReelFrame,
  warmHighlightReelCaches,
} from './afterEnterReel';
import styles from './TheaterScenes.module.scss';

function ActBrandKickerPrefix() {
  return (
    <span className={styles.actBrandPrefix}>
      <img src={cpampSymbolColor} alt="" className={styles.actBrandHex} aria-hidden="true" />
      <span>CPAMP</span>
      <span className={styles.actBrandSep} aria-hidden="true">·</span>
    </span>
  );
}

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
  model: AfterEnterModel | null;
  year: number;
  loading?: boolean;
  stageReady?: boolean;
  revealedFromLoading?: boolean;
  isLaunching: boolean;
  reducedMotion: boolean;
  onStart: () => void;
}

const LOADER_COMPASS_TICKS = Array.from({ length: 72 }, (_, i) => {
  const angle = (i / 72) * Math.PI * 2;
  const major = i % 6 === 0;
  const r0 = 196;
  const r1 = major ? 204 : 199;
  return {
    x1: Number((220 + Math.cos(angle) * r0).toFixed(2)),
    y1: Number((220 + Math.sin(angle) * r0).toFixed(2)),
    x2: Number((220 + Math.cos(angle) * r1).toFixed(2)),
    y2: Number((220 + Math.sin(angle) * r1).toFixed(2)),
    major,
  };
});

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
  year,
  loading = false,
  stageReady = true,
  revealedFromLoading = false,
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
      model
        ? buildOvertureShards(model, {
            lang: i18n.language,
            t: (key, params) => t(key, params),
            formatMonthDay: formatMonthDayLocal,
            getDayPeriodKey,
          })
        : [],
    [i18n.language, model, t]
  );

  const medallions = useMemo(
    () => (model ? buildOvertureMedallions(model, i18n.language, (key, params) => t(key, params)) : []),
    [i18n.language, model, t]
  );

  const isLoadingPhase = loading || !model;
  const showLoaderCompass = isLoadingPhase || !stageReady;

  return (
    <section
      className={styles.overtureStage}
      data-loading={isLoadingPhase ? 'true' : 'false'}
      data-just-ignited={!isLoadingPhase && revealedFromLoading ? 'true' : 'false'}
      data-launching={isLaunching ? 'true' : 'false'}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_00_name')}
      aria-busy={isLoadingPhase ? true : undefined}
    >
      {/* Pre-Ignition Celestial Compass SVG: 1:1 matched to the 3D WebGL 72-tick compass and cross-faded out on WebGL first frame */}
      <div
        className={styles.overtureLoaderCompass}
        data-visible={showLoaderCompass ? 'true' : 'false'}
        aria-hidden="true"
      >
        <svg viewBox="0 0 440 440" fill="none" className={styles.overtureLoaderCompassSvg}>
          <circle cx="220" cy="220" r="196" className={styles.overtureLoaderRingOuter} />
          <g className={styles.overtureLoaderTickGroup}>
            {LOADER_COMPASS_TICKS.map((tk, idx) => (
              <line
                key={idx}
                x1={tk.x1}
                y1={tk.y1}
                x2={tk.x2}
                y2={tk.y2}
                className={tk.major ? styles.overtureLoaderTickMajor : styles.overtureLoaderTickMinor}
              />
            ))}
          </g>
          <circle cx="220" cy="220" r="101.4" className={styles.overtureLoaderRingInner} />
          <circle cx="220" cy="220" r="196" className={styles.overtureLoaderSweepArc} />
        </svg>
      </div>

      {/* Calm Autonomous Zero-Gravity Constellation + CPAMP Hexagonal Core */}
      <div className={styles.constellationViewport}>
        <div className={styles.constellation3d}>
          {/* Floating Brand Icons + Orbiting Data Nodes */}
          {!isLoadingPhase && (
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
          )}

          {/* Serene CPAMP Hexagonal Core + Year Mark + Minimal Luminous Filament Entry */}
          <div className={styles.overtureCenterpiece}>
            <div className={styles.overtureCoreStack}>
              <button
                type="button"
                className={styles.overtureHexCoreBtn}
                data-story-core=""
                disabled={isLaunching || isLoadingPhase}
                aria-label={
                  isLoadingPhase
                    ? t('wrapped_story.loading_stage')
                    : t('wrapped_story.press_enter_cta')
                }
                onClick={isLoadingPhase ? undefined : onStart}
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

              <div className={styles.cpampHeroEyebrowRow}>
                <span className={styles.cpampHeroWing} aria-hidden="true" />
                <h1 className={styles.cpampHeroEyebrow}>
                  {model?.year ?? year} · {t('wrapped_story.overture_badge_title')}
                </h1>
                <span className={styles.cpampHeroWing} aria-hidden="true" />
              </div>

              <div className={styles.overtureActionSlot}>
                {isLoadingPhase ? (
                  <span
                    className={styles.overtureLoadingStatus}
                    role="status"
                    aria-live="polite"
                  >
                    {t('wrapped_story.loading_stage')}
                  </span>
                ) : (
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
                )}
              </div>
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
          <ActBrandKickerPrefix />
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

  // Center hero number & insight follow explicit clicked selection (`scaleLens`) so mouse pass-over
  // never hijacks text or causes hover-gap layout oscillation; `previewLens` smoothly highlights the 3D ring arc.
  const displayLens = scaleLens;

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
    const isHovered = previewLens === opt.id && !isSelected;
    return (
      <button
        key={opt.id}
        type="button"
        role="tab"
        aria-selected={isSelected}
        className={styles.theaterLensBtn}
        data-active={isSelected ? 'true' : 'false'}
        data-preview={isHovered ? 'true' : 'false'}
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
        const targetEl = event.target as Element;
        if (
          event.pointerType !== 'mouse' ||
          targetEl.closest('button') ||
          targetEl.closest('[data-lens-stack="true"]')
        ) {
          return;
        }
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
        <span className={styles.scaleKicker}>
          <ActBrandKickerPrefix />
          02 · {t('wrapped_story.scene_02_name')}
        </span>
        <button
          type="button"
          className={styles.scaleRingHeroBtn}
          data-accent={activeHeadline.accent}
          onPointerEnter={clearPreview}
          onClick={cycleLens}
          aria-label={t('wrapped_story.lens_aria')}
        >
          <span key={`d-${displayLens}`} className={styles.scaleRingDigits}>
            {activeHeadline.digits}
          </span>
          <span key={`u-${displayLens}`} className={styles.scaleRingUnit}>
            {activeHeadline.unit}
          </span>
        </button>

        {/* Symmetric 3 + 2 pills nested cleanly along the circle's inner chord */}
        <div
          className={styles.scaleLensStack}
          data-lens-stack="true"
          role="tablist"
          aria-label={t('wrapped_story.lens_aria')}
          onPointerLeave={() => onPreviewLensChange(null)}
        >
          <div className={styles.lensBar}>{primaryRow.map(renderLensButton)}</div>
          {secondaryRow.length > 0 && (
            <div className={styles.lensBar}>{secondaryRow.map(renderLensButton)}</div>
          )}
        </div>

        {/* Unboxed editorial insight — fixed 2-line height prevents vertical shift on lens switch */}
        <div className={styles.scaleRingInsightSlot}>
          <p key={`s-${displayLens}`} className={styles.scaleRingInsight}>
            {activeHeadline.sentence}
          </p>
        </div>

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
        <span className={styles.scaleKicker}>
          <ActBrandKickerPrefix />
          03 · {t('wrapped_story.scene_03_name')}
        </span>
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
                      <span className={styles.guessModelName} title={cand.model.name}>
                        {cand.model.name}
                      </span>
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
        <span className={styles.dayKicker}>
          <ActBrandKickerPrefix />
          04 · {t('wrapped_story.scene_04_name')}
        </span>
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
                    <span className={styles.costarNameClient} title={peakDayClues.topClientLabel}>
                      {peakDayClues.topClientLabel}
                    </span>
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
                        <span className={styles.costarNameModel} title={name}>
                          {name}
                        </span>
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
  hoveredModel: string | null;
  onHoverModel: (modelName: string | null) => void;
  onReplaySlow: () => void;
  onNormalSpeed: () => void;
}

export function EnsemblePolyphonyScene({
  model,
  climaxBloomed,
  climaxEntryNonce,
  slowMo,
  reducedMotion,
  hoveredModel,
  onHoverModel,
  onReplaySlow,
  onNormalSpeed,
}: EnsemblePolyphonySceneProps) {
  const { t, i18n } = useTranslation();
  const [displayPeak, setDisplayPeak] = useState<number>(
    reducedMotion || climaxBloomed ? model.peakConcurrency : 1
  );
  const countRafRef = useRef<number | null>(null);

  const castModels = useMemo(() => {
    const peakTracks = model.burstTracks.filter((tr) => tr.activeAtPeak);
    const source = peakTracks.length > 0 ? peakTracks : model.burstTracks;
    const byModel = new Map<string, number>();
    for (const tr of source) {
      byModel.set(tr.model, (byModel.get(tr.model) ?? 0) + 1);
    }
    return Array.from(byModel.entries())
      .map(([name, count]) => ({ name, count, brand: resolveModelBrand(name) }))
      .sort((a, b) => b.count - a.count)
      .slice(0, 5);
  }, [model.burstTracks]);

  // Crisp numeral count-up synchronized with the shockwave burst impact
  useEffect(() => {
    if (countRafRef.current !== null) {
      window.cancelAnimationFrame(countRafRef.current);
      countRafRef.current = null;
    }
    if (!climaxBloomed) return undefined;
    if (reducedMotion || model.peakConcurrency <= 1) {
      const id = window.requestAnimationFrame(() => setDisplayPeak(model.peakConcurrency));
      countRafRef.current = id;
      return () => {
        window.cancelAnimationFrame(id);
        countRafRef.current = null;
      };
    }

    const startTime = performance.now();
    const durMs = slowMo ? 780 : 420;
    const target = Math.max(1, model.peakConcurrency);
    const tick = (now: number) => {
      const p = Math.min(1, (now - startTime) / durMs);
      const eased = 1 - Math.pow(1 - p, 3);
      setDisplayPeak(Math.max(1, Math.round(1 + (target - 1) * eased)));
      if (p < 1) {
        countRafRef.current = window.requestAnimationFrame(tick);
      } else {
        countRafRef.current = null;
      }
    };
    countRafRef.current = window.requestAnimationFrame(tick);
    return () => {
      if (countRafRef.current !== null) {
        window.cancelAnimationFrame(countRafRef.current);
        countRafRef.current = null;
      }
    };
  }, [climaxBloomed, climaxEntryNonce, model.peakConcurrency, reducedMotion, slowMo]);

  const peakClock = model.peakConcurrencyAtMs
    ? formatClockFromMsLocal(model.peakConcurrencyAtMs, model.timezone, i18n.language)
    : t('wrapped_story.scene_05_name');

  const minuteTotal = Math.max(
    model.peakConcurrency,
    model.burstStartedCount || model.burstOverlappingCount || model.burstTracks.length
  );

  const activePeakCount = climaxBloomed ? displayPeak : 1;

  return (
    <section
      className={styles.ensembleStage}
      data-bloomed={climaxBloomed ? 'true' : 'false'}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_05_name')}
    >
      {/* Top quiet timestamp kicker (mirrors Acts 01–04) */}
      <header className={styles.ensembleHeader}>
        <span className={styles.ensembleTimestamp}>
          <ActBrandKickerPrefix />
          05 · {peakClock}
        </span>
      </header>

      {/* Center singularity focal hero over the 3D silk starburst */}
      <div className={styles.ensembleCenterHero}>
        {!climaxBloomed ? (
          <div className={styles.ensembleBuildBlock} key={`build-${climaxEntryNonce}`}>
            <h1 className={styles.ensembleBuildTitle}>{t('wrapped_story.polyphony_building')}</h1>
            <p className={styles.ensembleBuildSub}>{t('wrapped_story.polyphony_speed_note')}</p>
          </div>
        ) : (
          <div className={styles.ensembleBurstBlock} key={`burst-${climaxEntryNonce}`}>
            <div className={styles.ensembleNumeralWrap}>
              <h1 className={styles.ensembleMonumentNum} data-peak-number="true">
                {activePeakCount}
              </h1>
            </div>

            <p className={styles.ensembleCaptionPill}>
              {model.peakConcurrency > 1
                ? t('wrapped_story.polyphony_peak_desc', {
                    peak: model.peakConcurrency,
                    started: minuteTotal.toLocaleString(i18n.language),
                  })
                : t('wrapped_story.polyphony_serial_desc')}
            </p>

            {castModels.length > 0 && (
              <div
                className={styles.ensembleCastRow}
                aria-label={t('wrapped_story.polyphony_models_aria')}
                onPointerLeave={() => onHoverModel(null)}
              >
                {castModels.map((item) => {
                  const isActive = hoveredModel === item.name;
                  return (
                    <button
                      key={item.name}
                      type="button"
                      className={styles.ensembleModelTag}
                      data-polyphony-model={item.name}
                      data-active={isActive ? 'true' : 'false'}
                      onPointerEnter={() => onHoverModel(item.name)}
                      onFocus={() => onHoverModel(item.name)}
                      onBlur={() => onHoverModel(null)}
                      onClick={(e) => {
                        e.stopPropagation();
                        onHoverModel(isActive ? null : item.name);
                      }}
                    >
                      {item.brand.iconUrl && (
                        <img
                          src={item.brand.iconUrl}
                          alt=""
                          className={styles.ensembleBrandIcon}
                          aria-hidden="true"
                        />
                      )}
                      <span className={styles.ensembleModelName}>{item.name}</span>
                      <span className={styles.ensembleModelCount}>×{item.count}</span>
                    </button>
                  );
                })}
              </div>
            )}

            <div className={styles.ensembleActions}>
              <button
                type="button"
                className={styles.replayBtn}
                data-polyphony-replay="true"
                onClick={(e) => {
                  e.stopPropagation();
                  onHoverModel(null);
                  onReplaySlow();
                }}
              >
                <span aria-hidden="true">↻</span>
                <span>{t('wrapped_story.polyphony_replay_slow')}</span>
              </button>
              {slowMo && (
                <button
                  type="button"
                  className={styles.replayBtn}
                  onClick={(e) => {
                    e.stopPropagation();
                    onNormalSpeed();
                  }}
                >
                  {t('wrapped_story.polyphony_normal_speed')}
                </button>
              )}
            </div>

            {model.burstSampled && (
              <span className={styles.sampledWhisper}>{t('wrapped_story.polyphony_sampled_note')}</span>
            )}
          </div>
        )}
      </div>

      {/* Bottom spacer keeps optical center balanced above transport bar */}
      <div className={styles.ensembleBottomSpacer} aria-hidden="true" />
    </section>
  );
}

/* ============================================================================
 * ACT 06 · OBSIDIAN OPTICAL LEDGER —《年度总账》
 * Dark-titanium etched optical pass unified with Acts 01–05 obsidian silk DNA:
 * compute totals + cache reuse leverage, real brand-icon Top 3 models & clients,
 * opt-in public price & cache-saving vault, and precision aerospace stub footer.
 * ========================================================================== */

export interface ObsidianLedgerSceneProps {
  model: AfterEnterModel;
  primaryRoleTitle: string;
  showPricing: boolean;
  torn: boolean;
  reducedMotion: boolean;
  onTogglePricing: () => void;
  onTearAndSave: (cardEl: HTMLElement | null) => void;
}

export function ObsidianLedgerScene({
  model,
  primaryRoleTitle,
  showPricing,
  torn,
  reducedMotion,
  onTogglePricing,
  onTearAndSave,
}: ObsidianLedgerSceneProps) {
  const { t, i18n } = useTranslation();
  const cardHostRef = useRef<HTMLDivElement | null>(null);
  const foilRef = useRef<HTMLDivElement | null>(null);
  const edgeGlintRef = useRef<HTMLDivElement | null>(null);
  const bokehCanvasRef = useRef<HTMLCanvasElement | null>(null);
  const pointerRef = useRef<{ px: number; py: number; localX: number; localY: number; active: boolean }>({
    px: 50,
    py: 26,
    localX: -999,
    localY: -999,
    active: false,
  });
  const burstRef = useRef(0);

  const [rescanNonce, setRescanNonce] = useState(0);
  const [rollProgress, setRollProgress] = useState(showPricing ? 1 : 0);

  const topModels = useMemo(
    () =>
      model.models.slice(0, 3).map((m, idx) => ({
        ...m,
        brand: resolveModelBrand(m.name),
        colorHex: getModelColor(idx),
      })),
    [model.models]
  );

  const topClients = useMemo(
    () =>
      model.topClients
        .filter((c, idx) => idx === 0 || c.sharePct >= 0.5)
        .slice(0, 3)
        .map((c) => ({
          ...c,
          brand: resolveClientBrand(c.category, c.label),
        })),
    [model.topClients]
  );

  // Stationary brushed-titanium optical sheen (zero card tilt/wobble!) +
  // Act-01 signature luminous bokeh particles rising organically off the cache-energy ribbon
  useEffect(() => {
    const canvas = bokehCanvasRef.current;
    const ctx = canvas?.getContext('2d') ?? null;

    let seed = 20260606;
    const rand = () => {
      seed = (seed * 1664525 + 1013904223) >>> 0;
      return seed / 4294967296;
    };

    const COUNT = 86;
    const orbs = Array.from({ length: COUNT }, (_, i) => {
      const isHighlight = i < 24;
      const isWhite = !isHighlight && i < 42;
      return {
        u: rand(),
        phase: rand() * Math.PI * 2,
        speed: 0.14 + rand() * 0.24,
        radius: isHighlight ? 1.5 + rand() * 2.1 : 1.0 + rand() * 1.9,
        alpha: 0.28 + rand() * 0.54,
        sway: 6 + rand() * 12,
        x: 0,
        y: 0,
        vx: 0,
        vy: 0,
        kind: isHighlight ? ('highlight' as const) : isWhite ? ('white' as const) : ('blue' as const),
      };
    });

    let rafId = 0;
    let lastTs = performance.now();
    let elapsed = 0;
    let curPx = 50;
    let curPy = 26;
    let curSheen = 0.22;
    let cssW = 460;
    let cssH = 170;

    const resizeCanvas = () => {
      if (!canvas) return;
      const rect = canvas.getBoundingClientRect();
      if (rect.width < 10 || rect.height < 10) return;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      cssW = rect.width;
      cssH = rect.height;
      const targetW = Math.round(cssW * dpr);
      const targetH = Math.round(cssH * dpr);
      if (canvas.width !== targetW || canvas.height !== targetH) {
        canvas.width = targetW;
        canvas.height = targetH;
      }
      ctx?.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    resizeCanvas();
    const ro = canvas ? new ResizeObserver(resizeCanvas) : null;
    if (canvas && ro) ro.observe(canvas);

    const drawFrame = (now: number) => {
      const dt = Math.min(0.05, Math.max(0.001, (now - lastTs) / 1000));
      lastTs = now;
      if (!reducedMotion) elapsed += dt;

      const ptr = pointerRef.current;
      curPx += (ptr.px - curPx) * 0.1;
      curPy += (ptr.py - curPy) * 0.1;
      curSheen += ((ptr.active ? 0.72 : 0.2) - curSheen) * 0.08;

      const foil = foilRef.current;
      if (foil) {
        const accent = showPricing ? 'rgba(52, 211, 153, 0.14)' : 'rgba(56, 189, 248, 0.14)';
        foil.style.background = `radial-gradient(460px circle at ${curPx.toFixed(1)}% ${curPy.toFixed(1)}%, rgba(255, 255, 255, 0.09) 0%, ${accent} 34%, transparent 68%)`;
        foil.style.opacity = curSheen.toFixed(3);
      }

      const edge = edgeGlintRef.current;
      if (edge) {
        const edgeAccent = showPricing ? 'rgba(52, 211, 153, 0.36)' : 'rgba(56, 189, 248, 0.36)';
        edge.style.background = `radial-gradient(320px circle at ${curPx.toFixed(1)}% ${curPy.toFixed(1)}%, ${edgeAccent} 0%, transparent 68%)`;
        edge.style.opacity = (curSheen * 0.9).toFixed(3);
      }

      if (ctx && cssW > 10 && cssH > 10) {
        ctx.clearRect(0, 0, cssW, cssH);
        ctx.globalCompositeOperation = 'lighter';
        const burst = burstRef.current;
        if (burst > 0.005) burstRef.current *= Math.pow(0.22, dt);
        else burstRef.current = 0;

        // Ribbon sits near bottom of the top hero bokeh zone (~y = cssH - 18)
        const baseRibbonY = cssH - 16;
        for (let i = 0; i < orbs.length; i++) {
          const o = orbs[i];
          const cycle = reducedMotion
            ? ((o.phase / (Math.PI * 2)) % 1 + 1) % 1
            : ((elapsed * o.speed + o.phase) % 1 + 1) % 1;
          const riseH = cssH * (0.48 + (o.kind === 'highlight' ? 0.34 : 0.24));
          let tx = (0.04 + o.u * 0.92) * cssW + Math.sin(elapsed * 0.9 + o.phase) * o.sway;
          let ty = baseRibbonY - cycle * riseH - burst * 28 * cycle;

          // Subtle magnetic drift near pointer (Act 01 signature interaction without moving card!)
          let mag = 0;
          if (ptr.active && !reducedMotion && ptr.localY <= cssH + 40) {
            const dx = ptr.localX - tx;
            const dy = ptr.localY - ty;
            const dist = Math.hypot(dx, dy);
            if (dist < 96) {
              mag = 1 - dist / 96;
              const ang = Math.atan2(dy, dx);
              tx += Math.cos(ang + 1.1) * mag * 14;
              ty += Math.sin(ang + 1.1) * mag * 10;
            }
          }

          const env = Math.sin(cycle * Math.PI);
          const alpha = Math.min(0.92, o.alpha * env * (0.82 + burst * 0.55 + mag * 0.45));
          if (alpha < 0.02) continue;

          const r = o.radius * (1 + burst * 0.35 + mag * 0.28);
          if (o.kind === 'highlight') {
            ctx.fillStyle = showPricing
              ? `rgba(251, 191, 36, ${alpha})`
              : `rgba(52, 211, 153, ${alpha})`;
          } else if (o.kind === 'white') {
            ctx.fillStyle = `rgba(232, 244, 255, ${alpha * 0.88})`;
          } else {
            ctx.fillStyle = `rgba(116, 178, 255, ${alpha})`;
          }
          ctx.beginPath();
          ctx.arc(tx, ty, r, 0, Math.PI * 2);
          ctx.fill();

          if (r > 2.2) {
            ctx.fillStyle =
              o.kind === 'highlight'
                ? showPricing
                  ? `rgba(251, 191, 36, ${alpha * 0.22})`
                  : `rgba(52, 211, 153, ${alpha * 0.22})`
                : `rgba(116, 178, 255, ${alpha * 0.2})`;
            ctx.beginPath();
            ctx.arc(tx, ty, r * 2.4, 0, Math.PI * 2);
            ctx.fill();
          }
        }
        ctx.globalCompositeOperation = 'source-over';
      }

      if (!reducedMotion) {
        rafId = window.requestAnimationFrame(drawFrame);
      }
    };

    rafId = window.requestAnimationFrame(drawFrame);
    return () => {
      window.cancelAnimationFrame(rafId);
      ro?.disconnect();
    };
  }, [reducedMotion, showPricing]);

  // Smooth numeral roll-up when pricing vault unveils
  useEffect(() => {
    if (!showPricing) return undefined;
    if (reducedMotion) {
      const id = window.requestAnimationFrame(() => setRollProgress(1));
      return () => window.cancelAnimationFrame(id);
    }
    const start = performance.now();
    const dur = 540;
    let raf = 0;
    const step = (now: number) => {
      const p = Math.min(1, (now - start) / dur);
      setRollProgress(1 - Math.pow(1 - p, 3));
      if (p < 1) raf = window.requestAnimationFrame(step);
    };
    raf = window.requestAnimationFrame(step);
    return () => window.cancelAnimationFrame(raf);
  }, [showPricing, reducedMotion]);

  const handlePointerMove = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (reducedMotion || e.pointerType === 'touch') return;
      const rect = e.currentTarget.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return;
      const localX = e.clientX - rect.left;
      const localY = e.clientY - rect.top;
      pointerRef.current.px = Math.max(0, Math.min(100, (localX / rect.width) * 100));
      pointerRef.current.py = Math.max(0, Math.min(100, (localY / rect.height) * 100));
      pointerRef.current.localX = localX;
      pointerRef.current.localY = localY;
      pointerRef.current.active = true;
    },
    [reducedMotion]
  );

  const handlePointerLeave = useCallback(() => {
    pointerRef.current.px = 50;
    pointerRef.current.py = 26;
    pointerRef.current.localX = -999;
    pointerRef.current.localY = -999;
    pointerRef.current.active = false;
  }, []);

  const serialCode = `NO.${model.year}-${String(model.activeDays).padStart(3, '0')}D`;
  const hasCacheRead = model.cacheReadTokens > 0 && model.cacheHitRatio > 0;
  const cacheHitPct = Math.min(100, Math.max(0, model.cacheHitRatio * 100));
  const estCost = model.estimatedCostUsd ?? 0;
  const estSaving = model.estimatedCacheSavingUsd ?? 0;
  const hasCacheSavingUsd = model.estimatedCacheSavingUsd !== null && estSaving >= 1;
  const noCacheOrig = hasCacheSavingUsd ? estCost + estSaving : estCost;
  const savedPct = noCacheOrig > 0 && hasCacheSavingUsd ? (estSaving / noCacheOrig) * 100 : 0;

  const activeRoll = showPricing ? rollProgress : 0;
  const displayOrig = Math.round(noCacheOrig * activeRoll);
  const displaySaving = Math.round(estSaving * activeRoll);
  const displayCost = Math.round(estCost * activeRoll);

  return (
    <section
      className={styles.ledgerStage}
      data-pricing={showPricing ? 'true' : 'false'}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_06_name')}
    >
      <header className={styles.ledgerStageHeader}>
        <span className={styles.ledgerKicker}>06 · {t('wrapped_story.scene_06_name')}</span>
      </header>

      <div
        className={styles.ledgerPassWrap}
        onPointerMove={handlePointerMove}
        onPointerLeave={handlePointerLeave}
      >
        <div ref={cardHostRef} className={styles.ledgerSteadyHost} data-ledger-steady-host="true">
          {/* Top laser-aperture emitter strip */}
          <div className={styles.ledgerApertureBar} aria-hidden="true">
            <span className={styles.ledgerApertureLed} />
            <span className={styles.ledgerApertureLabel}>
              CPAMP OPTICAL LEDGER · {model.year}
            </span>
            <span className={styles.ledgerApertureSerial}>{serialCode}</span>
          </div>

          {/* Main Black-Titanium Laser-Etched Pass (rock-steady, zero mouse wobble) */}
          <article className={styles.ledgerPass} data-torn={torn ? 'true' : 'false'}>
            {/* Stationary specular sheen + Act-01 rising bokeh orbs over the cache-energy band */}
            <div ref={foilRef} className={styles.ledgerHoloFoil} aria-hidden="true" />
            <div ref={edgeGlintRef} className={styles.ledgerEdgeSpecular} aria-hidden="true" />
            <canvas ref={bokehCanvasRef} className={styles.ledgerBokehCanvas} aria-hidden="true" />
            {/* Print-in optical laser scanline + pricing re-scan laser beam */}
            {!reducedMotion && <div className={styles.ledgerLaserBeam} aria-hidden="true" />}
            {!reducedMotion && rescanNonce > 0 && (
              <div
                key={`rescan-${rescanNonce}`}
                className={styles.ledgerRescanBeam}
                aria-hidden="true"
              />
            )}

            {/* Header Metadata */}
            <div className={styles.ledgerPassHead}>
              <div className={styles.ledgerDept}>{t(model.receiptDeptKey)}</div>
              <div className={styles.ledgerMetaInline}>
                <span>{model.activeDays}D</span>
                <span aria-hidden="true">·</span>
                <span>{model.totalRequests.toLocaleString(i18n.language)}</span>
                {model.peakConcurrency > 1 && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span className={styles.ledgerMetaAccent}>
                      {t('wrapped_story.ledger_lanes_val', { peak: model.peakConcurrency })}
                    </span>
                  </>
                )}
              </div>
            </div>

            {/* Monumental Hero Band (replaces SaaS 2x2 boxes) */}
            <div className={styles.ledgerHeroBand}>
              <div className={styles.ledgerHeroPrimary}>
                <span className={styles.ledgerMicroLabel}>{t('wrapped_story.receipt_tokens')}</span>
                <div className={styles.ledgerHeroNumRow}>
                  <strong className={styles.ledgerHeroNum}>
                    {formatCompactTokens(model.totalTokens, i18n.language)}
                  </strong>
                  <span className={styles.ledgerHeroUnit}>Token</span>
                </div>
              </div>

              {hasCacheRead && (
                <div className={styles.ledgerHeroCache}>
                  <span className={styles.ledgerMicroLabel}>
                    {t('wrapped_story.ledger_cache_saved_tokens')}
                  </span>
                  <div className={styles.ledgerCacheNumRow}>
                    <strong className={styles.ledgerCachePct}>{cacheHitPct.toFixed(1)}%</strong>
                    <span className={styles.ledgerCacheTokens}>
                      {formatCompactTokens(model.cacheReadTokens, i18n.language)}
                    </span>
                  </div>
                </div>
              )}
            </div>

            {/* Full-width Luminous Cache-Leverage Silk Ribbon */}
            {hasCacheRead && (
              <div className={styles.ledgerEnergyRibbonWrap}>
                <div className={styles.ledgerEnergyTrack} aria-hidden="true">
                  <div
                    className={styles.ledgerEnergyCached}
                    style={{ width: `${Math.max(4, cacheHitPct)}%` }}
                  />
                </div>
                <div className={styles.ledgerEnergyLegend}>
                  <span>
                    {t('wrapped_story.ledger_cache_bar_label')} · {cacheHitPct.toFixed(1)}%
                  </span>
                  <span>
                    {model.longestStreakDays >= 2
                      ? t('wrapped_story.ledger_streak_sub', { days: model.longestStreakDays })
                      : t('wrapped_story.ledger_models_sub', { count: model.distinctModels })}
                  </span>
                </div>
              </div>
            )}

            <hr className={styles.ledgerDivider} />

            {/* Top 3 Models + Real Brand Icons */}
            <div className={styles.ledgerSection}>
              <div className={styles.ledgerSectionHead}>
                <span>
                  {topModels.length >= 3
                    ? t('wrapped_story.ledger_top_models')
                    : t('wrapped_story.ledger_top_models').replace(/\s*Top\s*3/i, '')}{' '}
                  · {t('wrapped_story.ledger_models_sub', { count: model.distinctModels })}
                </span>
                <span>{t('wrapped_story.ledger_share_col')}</span>
              </div>
              <div className={styles.ledgerModelList}>
                {topModels.map((m, idx) => {
                  const isCallLeader =
                    model.hasCallVsTokenInversion &&
                    model.callLeader?.name === m.name &&
                    idx > 0;
                  const barWidth = Math.max(6, Math.min(100, m.share_pct));
                  return (
                    <div key={m.name} className={styles.ledgerModelItem}>
                      <div className={styles.ledgerModelRow}>
                        <span className={styles.ledgerRank}>0{idx + 1}</span>
                        {m.brand.iconUrl && (
                          <img
                            src={m.brand.iconUrl}
                            alt=""
                            className={styles.ledgerBrandIcon}
                            aria-hidden="true"
                          />
                        )}
                        <span className={styles.ledgerModelName} title={m.name}>
                          {m.name}
                        </span>
                        {isCallLeader && (
                          <span className={styles.ledgerCallTag}>
                            {t('wrapped_story.guess_calls_leader_tag')}
                          </span>
                        )}
                        <span className={styles.ledgerModelPct}>{m.share_pct.toFixed(1)}%</span>
                      </div>
                      <div className={styles.ledgerBarTrack} aria-hidden="true">
                        <div
                          className={styles.ledgerBarFill}
                          style={{ width: `${barWidth}%`, backgroundColor: m.colorHex }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>

            {/* Primary Clients Strip */}
            {topClients.length > 0 && (
              <div className={styles.ledgerClientsRow}>
                <span className={styles.ledgerClientsLabel}>
                  {t('wrapped_story.ledger_top_clients')}
                </span>
                <div className={styles.ledgerClientsList}>
                  {topClients.map((client) => (
                    <span
                      key={`${client.category}-${client.label}`}
                      className={styles.ledgerClientChip}
                    >
                      {client.brand.iconUrl && (
                        <img
                          src={client.brand.iconUrl}
                          alt=""
                          className={styles.ledgerClientIcon}
                          aria-hidden="true"
                        />
                      )}
                      <span>{client.label}</span>
                      <span className={styles.ledgerClientPct}>{Math.round(client.sharePct)}%</span>
                    </span>
                  ))}
                </div>
              </div>
            )}

            {/* Dramatic Opt-in List-Price vs Cache-Blocked Reversal Vault */}
            {showPricing && model.pricingAvailable && model.estimatedCostUsd !== null && (
              <div className={styles.ledgerPricingVault} data-ledger-pricing="true">
                {hasCacheSavingUsd ? (
                  <>
                    <div className={styles.ledgerPricingRowMuted}>
                      <span>{t('wrapped_story.ledger_no_cache_orig')}</span>
                      <span className={styles.ledgerStrikeVal}>
                        ${displayOrig.toLocaleString('en-US')}
                      </span>
                    </div>
                    <div className={styles.ledgerSavingHeroRow}>
                      <span className={styles.ledgerSavingLabelWrap}>
                        <span>{t('wrapped_story.ledger_cache_blocked')}</span>
                        <span className={styles.ledgerSavedPctPill}>
                          {t('wrapped_story.ledger_saved_pct_pill', {
                            pct: savedPct.toFixed(1),
                          })}
                        </span>
                      </span>
                      <strong className={styles.ledgerSavingHeroVal}>
                        -${displaySaving.toLocaleString('en-US')}
                      </strong>
                    </div>
                    <div className={styles.ledgerPricingRowFinal}>
                      <span>{t('wrapped_story.ledger_after_cache_est')}</span>
                      <strong className={styles.ledgerPricingVal}>
                        ${displayCost.toLocaleString('en-US')}
                      </strong>
                    </div>
                  </>
                ) : (
                  <div className={styles.ledgerPricingRowFinal}>
                    <span>{t('wrapped_story.receipt_public_est')}</span>
                    <strong className={styles.ledgerPricingVal}>
                      ${displayCost.toLocaleString('en-US')}
                    </strong>
                  </div>
                )}
                <div className={styles.ledgerPricingNote}>
                  {t('wrapped_story.receipt_not_bill_note', { pct: model.pricingCoveragePct })}
                </div>
              </div>
            )}

            {/* Perforated Aerospace Waist with Inward Semi-Circle Notches */}
            <div className={styles.ledgerPerforation} aria-hidden="true">
              <span className={styles.ledgerNotchLeft} />
              <span className={styles.ledgerPerfLine} />
              <span className={styles.ledgerNotchRight} />
            </div>

            {/* Etched Stub Footer */}
            <div className={styles.ledgerStub}>
              <div className={styles.ledgerStubTop}>
                {primaryRoleTitle && (
                  <span className={styles.ledgerRoleSeal}>
                    <RoleEmblem
                      roleId={model.primaryRole.id}
                      material="titanium"
                      size={15}
                      variant="mini"
                    />
                    <span>{primaryRoleTitle}</span>
                  </span>
                )}
                <span className={styles.ledgerBarcode} aria-hidden="true" />
              </div>
              <p className={styles.ledgerPunchline}>
                {t(model.receiptStampKey, {
                  peak: model.peakConcurrency,
                  models: model.distinctModels,
                })}
              </p>
            </div>
          </article>
        </div>

        {/* Minimal Action Row */}
        <div className={styles.ledgerActions}>
          {model.pricingAvailable && (
            <button
              type="button"
              className={styles.ledgerGhostBtn}
              data-ledger-toggle-price="true"
              onClick={(e) => {
                e.stopPropagation();
                burstRef.current = 1.0;
                setRescanNonce((n) => n + 1);
                onTogglePricing();
              }}
            >
              {showPricing
                ? t('wrapped_story.receipt_hide_price')
                : t('wrapped_story.receipt_reveal_price')}
            </button>
          )}
          <button
            type="button"
            className={styles.ledgerPrimaryBtn}
            data-ledger-save="true"
            onClick={(e) => {
              e.stopPropagation();
              onTearAndSave(cardHostRef.current);
            }}
          >
            {torn
              ? t('wrapped_story.receipt_saved_done')
              : t('wrapped_story.ledger_save_cta')}
          </button>
        </div>
      </div>
    </section>
  );
}

/* ============================================================================
 * ACT 07 · SILK-WOVEN CREST & IDENTITY DOSSIER
 * One-bloodline sequel to Acts 01-06:
 * Left 3D braided silk-ribbon crest (morphs live across primary/sub roles)
 * + 60fps optical dashed lead-line + Right borderless identity dossier.
 * ========================================================================== */

export interface IdentityStageSceneProps {
  model: AfterEnterModel;
  material: KeycapMaterialId;
  activeRoleId: AfterEnterRoleId;
  customTitle: string;
  peakCircadianBand: { bucket: number; label: string } | null;
  highlightedBand: number | null;
  arenaRef: RefObject<HTMLDivElement | null>;
  tetherRef: RefObject<((anchor: { x: number; y: number; color: string } | null) => void) | null>;
  reducedMotion: boolean;
  onSelectRole: (roleId: AfterEnterRoleId) => void;
  onHoverCrest: (hovered: boolean) => void;
  onSelectMaterial: (mat: KeycapMaterialId) => void;
  onChangeCustomTitle: (val: string) => void;
  onHighlightBand: (bucket: number | null) => void;
  onPlaySignature: () => void;
}

const CIRCADIAN_LABELS = ['00', '03', '06', '09', '12', '15', '18', '21'] as const;

export function IdentityStageScene({
  model,
  material,
  activeRoleId,
  customTitle,
  peakCircadianBand,
  highlightedBand,
  arenaRef,
  tetherRef,
  reducedMotion,
  onSelectRole,
  onHoverCrest,
  onSelectMaterial,
  onChangeCustomTitle,
  onHighlightBand,
  onPlaySignature,
}: IdentityStageSceneProps) {
  const { t, i18n } = useTranslation();
  const stageRef = useRef<HTMLElement | null>(null);
  const dossierHeadRef = useRef<HTMLDivElement | null>(null);
  const tetherLineRef = useRef<SVGPolylineElement | null>(null);
  const tetherDotRef = useRef<SVGCircleElement | null>(null);
  const tetherPulseRef = useRef<SVGCircleElement | null>(null);

  const allRoles = useMemo(
    () => [model.primaryRole, ...model.subRoles],
    [model.primaryRole, model.subRoles]
  );
  const activeRole =
    allRoles.find((r) => r.id === activeRoleId) ?? model.primaryRole;
  const activeRoleKeys = getRoleI18nKeys(activeRole.id);
  const isViewingPrimary = activeRole.id === model.primaryRole.id;

  const cachePctLabel = `${(model.cacheHitRatio * 100).toFixed(1)}%`;
  const totalTokensLabel = formatCompactTokens(model.totalTokens, i18n.language);
  const cachedTokensLabel = formatCompactTokens(model.cacheReadTokens, i18n.language);
  const top3SharePct = model.ticketCandidates.reduce((sum, item) => sum + item.model.share_pct, 0);
  const engravedLabel = customTitle.trim() || `${model.year} · CPAMP`;

  // Role-focused evidence: spotlights the exact data proof behind the currently previewed crest
  const activeRoleProof: { primary: string; secondary: string } = (() => {
    switch (activeRole.id) {
      case 'polyphonic_conductor':
        return {
          primary: t('wrapped_story.proof_parallel_primary', { peak: model.peakConcurrency }),
          secondary: t('wrapped_story.proof_tokens_secondary', { tokens: totalTokensLabel }),
        };
      case 'echo_alchemist':
        return {
          primary: t('wrapped_story.proof_cache_primary', { cache: cachePctLabel }),
          secondary: t('wrapped_story.proof_cache_secondary', { cached: cachedTokensLabel }),
        };
      case 'model_curator':
        return {
          primary: t('wrapped_story.proof_curator_primary', { models: model.distinctModels }),
          secondary:
            top3SharePct > 0
              ? t('wrapped_story.proof_curator_top3', { pct: top3SharePct.toFixed(1) })
              : t('wrapped_story.proof_days_secondary', { days: model.activeDays }),
        };
      case 'scroll_architect':
        return {
          primary: t('wrapped_story.proof_scroll_primary'),
          secondary: t('wrapped_story.proof_tokens_secondary', { tokens: totalTokensLabel }),
        };
      case 'night_navigator':
        return {
          primary: t('wrapped_story.proof_night_primary'),
          secondary: t('wrapped_story.proof_days_secondary', { days: model.activeDays }),
        };
      case 'marathon_producer':
        return {
          primary: t('wrapped_story.proof_streak_primary', { days: model.longestStreakDays }),
          secondary: t('wrapped_story.proof_days_secondary', { days: model.activeDays }),
        };
      case 'soloist':
        return {
          primary: t('wrapped_story.proof_soloist_primary', { model: model.topModel?.name ?? '—' }),
          secondary: t('wrapped_story.proof_tokens_secondary', { tokens: totalTokensLabel }),
        };
      case 'opening_guest':
      default:
        return {
          primary: t('wrapped_story.proof_days_secondary', { days: model.activeDays }),
          secondary: t('wrapped_story.proof_tokens_secondary', { tokens: totalTokensLabel }),
        };
    }
  })();

  const circadianSlots = useMemo(() => {
    const byBucket = new Map(model.signatureSlots.map((s) => [s.bucket, s.intensity]));
    return CIRCADIAN_LABELS.map((label, bucket) => ({
      bucket,
      label,
      intensity: byBucket.get(bucket) ?? 0.14,
      isPeak: peakCircadianBand?.bucket === bucket,
    }));
  }, [model.signatureSlots, peakCircadianBand?.bucket]);

  // 60fps imperative SVG optical lead-line linking rightmost 3D silk star-node -> right dossier hairline
  useEffect(() => {
    tetherRef.current = (anchor) => {
      const line = tetherLineRef.current;
      const dot = tetherDotRef.current;
      const pulse = tetherPulseRef.current;
      const stage = stageRef.current;
      const target = dossierHeadRef.current;
      if (!line || !dot || !stage || !target || !anchor) {
        if (line) line.style.opacity = '0';
        if (dot) dot.style.opacity = '0';
        if (pulse) pulse.style.opacity = '0';
        return;
      }
      const stageRect = stage.getBoundingClientRect();
      // Hide horizontal tether on narrow stacked mobile viewports
      if (stageRect.width < 820) {
        line.style.opacity = '0';
        dot.style.opacity = '0';
        if (pulse) pulse.style.opacity = '0';
        return;
      }
      const targetRect = target.getBoundingClientRect();
      const x1 = anchor.x - stageRect.left;
      const y1 = anchor.y - stageRect.top;
      const x2 = targetRect.left - stageRect.left - 14;
      const y2 = targetRect.top - stageRect.top + 24;
      if (x2 <= x1 + 24) {
        line.style.opacity = '0';
        dot.style.opacity = '0';
        if (pulse) pulse.style.opacity = '0';
        return;
      }
      const bendX = x1 + (x2 - x1) * 0.42;
      line.setAttribute(
        'points',
        `${x1.toFixed(1)},${y1.toFixed(1)} ${bendX.toFixed(1)},${y2.toFixed(1)} ${x2.toFixed(1)},${y2.toFixed(1)}`
      );
      line.setAttribute('stroke', anchor.color);
      line.style.opacity = '0.58';

      dot.setAttribute('cx', x2.toFixed(1));
      dot.setAttribute('cy', y2.toFixed(1));
      dot.setAttribute('fill', anchor.color);
      dot.style.opacity = '0.94';

      if (pulse) {
        pulse.setAttribute('cx', x2.toFixed(1));
        pulse.setAttribute('cy', y2.toFixed(1));
        pulse.setAttribute('stroke', anchor.color);
        pulse.style.opacity = '0.62';
      }
    };
    return () => {
      tetherRef.current = null;
    };
  }, [tetherRef]);

  return (
    <section
      ref={stageRef}
      className={styles.identityStage}
      data-material={material}
      data-role-id={activeRole.id}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      aria-label={t('wrapped_story.scene_07_name')}
    >
      {/* 60fps imperative optical lead-line (same signature language as Acts 03 & 04) */}
      <svg className={styles.crestTetherSvg} aria-hidden="true">
        <polyline
          ref={tetherLineRef}
          className={styles.crestTetherLine}
          fill="none"
          strokeWidth="1.15"
          strokeDasharray="3 3"
        />
        <circle ref={tetherPulseRef} className={styles.crestTetherPulse} r="6.5" fill="none" strokeWidth="1" />
        <circle ref={tetherDotRef} className={styles.crestTetherDot} r="2.8" />
      </svg>

      <div className={styles.crestWorkspace}>
        {/* Left (Desktop) / Top (Mobile): Frameless 3D Silk-Woven Crest Arena */}
        <div
          ref={arenaRef}
          className={styles.crestArena}
          data-identity-sanctuary="true"
          role="button"
          tabIndex={0}
          aria-label={t('wrapped_story.play_signature')}
          onPointerEnter={() => onHoverCrest(true)}
          onPointerLeave={() => onHoverCrest(false)}
          onClick={(e) => {
            e.stopPropagation();
            onPlaySignature();
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              e.stopPropagation();
              onPlaySignature();
            }
          }}
        >
          <span className={styles.crestEngravedTag} data-engraved-plate="true">
            {engravedLabel}
          </span>
        </div>

        {/* Right (Desktop) / Bottom (Mobile): Borderless Editorial Identity Dossier */}
        <div className={styles.crestDossier} data-crest-dossier="true">
          <div ref={dossierHeadRef} className={styles.crestDossierHead}>
            <span className={styles.identityKicker}>
              <ActBrandKickerPrefix />
              07 · {t('wrapped_story.scene_07_name')}
              {!isViewingPrimary ? ` · ${t('wrapped_story.identity_sub_preview')}` : ''}
            </span>
            <h1 className={styles.crestRoleTitle}>{t(activeRoleKeys.titleKey)}</h1>
            <span className={styles.identityRoleEn}>{activeRole.enSubtitle}</span>
            <p className={styles.crestTagline}>
              {t(activeRoleKeys.taglineKey, {
                peak: model.peakConcurrency,
                models: model.distinctModels,
                cache: cachePctLabel,
              })}
            </p>
          </div>

          {/* Role-Focused Proof Line (updates dynamically when switching sub-roles) */}
          <div className={styles.crestProofLine} data-role-proof={activeRole.id}>
            <strong className={styles.crestProofHero}>{activeRoleProof.primary}</strong>
            <span className={styles.crestProofItem}>{activeRoleProof.secondary}</span>
          </div>

          {/* Interactive Role Silk Re-Weave Switcher (Primary + Sub-Roles) */}
          {allRoles.length > 1 && (
            <div className={styles.crestRoleSwitcher} role="tablist" aria-label={t('wrapped_story.scene_07_name')}>
              {allRoles.map((role, idx) => {
                const isAct = activeRole.id === role.id;
                return (
                  <button
                    key={role.id}
                    type="button"
                    role="tab"
                    aria-selected={isAct}
                    className={styles.crestRoleChip}
                    data-role-chip={role.id}
                    data-active={isAct ? 'true' : 'false'}
                    onClick={(e) => {
                      e.stopPropagation();
                      onSelectRole(role.id);
                    }}
                  >
                    <RoleEmblem roleId={role.id} material={material} size={14} variant="mini" />
                    <span>{t(getRoleI18nKeys(role.id).titleKey)}</span>
                    {idx === 0 && (
                      <span className={styles.crestPrimaryTag}>
                        {t('wrapped_story.identity_primary_tag')}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          )}

          {/* Minimal 24h Circadian Optical Needle Ruler (echoing Act 04 Spires) */}
          <div className={styles.crestRhythmBlock}>
            <div className={styles.crestRhythmMeta}>
              <span className={styles.crestRhythmLabel}>
                {t('wrapped_story.identity_rhythm_label')}
              </span>
              {peakCircadianBand && (
                <span className={styles.crestRhythmPeak}>
                  {t('wrapped_story.identity_rhythm_peak', { band: peakCircadianBand.label })}
                </span>
              )}
            </div>
            <div
              className={styles.crestNeedleRow}
              onPointerLeave={() => onHighlightBand(null)}
            >
              {circadianSlots.map((slot) => {
                const hPx = Math.max(6, Math.round(slot.intensity * 26));
                const isActive = highlightedBand === slot.bucket;
                return (
                  <button
                    key={slot.bucket}
                    type="button"
                    className={styles.crestNeedleBtn}
                    data-peak={slot.isPeak ? 'true' : 'false'}
                    data-active={isActive ? 'true' : 'false'}
                    aria-label={`${slot.label}:00`}
                    onPointerEnter={() => onHighlightBand(slot.bucket)}
                    onClick={(e) => {
                      e.stopPropagation();
                      onHighlightBand(slot.bucket);
                      onPlaySignature();
                    }}
                  >
                    <span className={styles.crestNeedleStemWrap} aria-hidden="true">
                      <span
                        className={styles.crestNeedleStem}
                        style={{ height: `${hPx}px` }}
                      />
                    </span>
                    <span className={styles.crestNeedleHour}>{slot.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Single Lightweight Customization Row */}
          <div className={styles.crestControls}>
            <div
              className={styles.identityMatGroup}
              role="radiogroup"
              aria-label={t('wrapped_story.scene_07_name')}
            >
              {(
                [
                  ['titanium', 'wrapped_story.mat_titanium'],
                  ['amber', 'wrapped_story.mat_amber'],
                  ['prism', 'wrapped_story.mat_prism'],
                ] as const
              ).map(([mat, key]) => (
                <button
                  key={mat}
                  type="button"
                  role="radio"
                  aria-checked={material === mat}
                  className={styles.identityMatPill}
                  data-mat={mat}
                  data-active={material === mat ? 'true' : 'false'}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectMaterial(mat);
                  }}
                >
                  <span className={styles.identityMatDot} data-mat={mat} aria-hidden="true" />
                  <span>{t(key)}</span>
                </button>
              ))}
            </div>

            <div className={styles.crestActionRow}>
              <input
                type="text"
                className={styles.identityEngraveInput}
                maxLength={24}
                value={customTitle}
                placeholder={t('wrapped_story.engrave_placeholder')}
                onClick={(e) => e.stopPropagation()}
                onChange={(e) => onChangeCustomTitle(e.target.value)}
              />
              <button
                type="button"
                className={styles.identitySigBtn}
                data-play-signature="true"
                onClick={(e) => {
                  e.stopPropagation();
                  onPlaySignature();
                }}
              >
                <span aria-hidden="true">♪</span>
                <span>{t('wrapped_story.play_signature')}</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}

// ============================================================================
// ACT 08 · FINALE: OBSIDIAN SHARE STUDIO (Black Card 16:9 / 2:3 + 8s Video + Zoom Lightbox)
// ============================================================================
export type FinaleMediaMode = PassLayoutKind | 'reel';

export interface FinaleShareStageSceneProps {
  model: AfterEnterModel;
  shareOptions: PublicShareOptions;
  selectedRoleId: AfterEnterRoleId;
  keycapMaterial: KeycapMaterialId;
  reducedMotion: boolean;
  paused?: boolean;
  arrivedFromIdentity?: boolean;
  includeTokens: boolean;
  includeModels: boolean;
  includePricing: boolean;
  includeDates: boolean;
  includeSignature: boolean;
  includeMemoryNote: boolean;
  hasMemoryNote: boolean;
  reelSupported: boolean;
  reelRecording: boolean;
  reelProgress: number;
  reelMessage: string | null;
  onSelectRole: (roleId: AfterEnterRoleId) => void;
  onSelectMaterial: (mat: KeycapMaterialId) => void;
  onToggleTokens: () => void;
  onToggleModels: () => void;
  onTogglePricing: () => void;
  onToggleDates: () => void;
  onToggleSignature: () => void;
  onToggleMemoryNote: () => void;
  onRecordReel: (
    canvas: HTMLCanvasElement | null,
    iconMap: Map<string, HTMLImageElement>
  ) => void;
  onCancelReel: () => void;
  onLightboxChange?: (open: boolean) => void;
  onReelActiveChange?: (active: boolean) => void;
  onReelEpochChange?: (epochMs: number | null) => void;
  getReelTimeSec?: (nowMs: number, epochMs: number) => number;
  onReplay: () => void;
}

export function FinaleShareStageScene({
  model,
  shareOptions,
  selectedRoleId,
  keycapMaterial,
  reducedMotion,
  paused = false,
  arrivedFromIdentity = false,
  includeTokens,
  includeModels,
  includePricing,
  includeDates,
  includeSignature,
  includeMemoryNote,
  hasMemoryNote,
  reelSupported,
  reelRecording,
  reelProgress,
  reelMessage,
  onSelectRole,
  onSelectMaterial,
  onToggleTokens,
  onToggleModels,
  onTogglePricing,
  onToggleDates,
  onToggleSignature,
  onToggleMemoryNote,
  onRecordReel,
  onCancelReel,
  onLightboxChange,
  onReelActiveChange,
  onReelEpochChange,
  getReelTimeSec,
  onReplay,
}: FinaleShareStageSceneProps) {
  const { t } = useTranslation();
  const [mediaMode, setMediaMode] = useState<FinaleMediaMode>('landscape');
  const [handoffSettled, setHandoffSettled] = useState(!arrivedFromIdentity || reducedMotion);
  const [lightboxOpen, setLightboxOpen] = useState(false);

  // Release the arrival handoff delay once the entrance finishes so format switches never wait 580ms
  useEffect(() => {
    if (!arrivedFromIdentity || reducedMotion) return;
    const timer = window.setTimeout(() => setHandoffSettled(true), 1250);
    return () => window.clearTimeout(timer);
  }, [arrivedFromIdentity, reducedMotion]);
  const earnedRoles = useMemo(
    () => [model.primaryRole, ...model.subRoles],
    [model.primaryRole, model.subRoles]
  );
  const [copyStatus, setCopyStatus] = useState<'idle' | 'copied' | 'downloaded'>('idle');
  const [iconRev, setIconRev] = useState(0);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const lightboxCanvasRef = useRef<HTMLCanvasElement | null>(null);
  const iconMapRef = useRef<Map<string, HTMLImageElement>>(new Map());
  const copyTimerRef = useRef<number | null>(null);
  const reelEpochRef = useRef<number>(0);
  const reelPausedSecRef = useRef<number | null>(null);
  const getReelTimeRef = useRef(getReelTimeSec);

  useEffect(() => {
    getReelTimeRef.current = getReelTimeSec;
  }, [getReelTimeSec]);

  useEffect(() => {
    onReelActiveChange?.(mediaMode === 'reel');
    return () => {
      onReelActiveChange?.(false);
    };
  }, [mediaMode, onReelActiveChange]);

  useEffect(() => {
    if (mediaMode !== 'reel' || reelRecording || reducedMotion) {
      reelPausedSecRef.current = null;
      onReelEpochChange?.(null);
      return;
    }
    if (paused) {
      if (reelEpochRef.current > 0) {
        const now = performance.now();
        reelPausedSecRef.current =
          getReelTimeRef.current?.(now, reelEpochRef.current) ??
          Math.max(0, (now - reelEpochRef.current) / 1000) % REEL_DURATION_SEC;
      }
      onReelEpochChange?.(null);
      return;
    }
    if (reelPausedSecRef.current !== null) {
      reelEpochRef.current = performance.now() - reelPausedSecRef.current * 1000;
      reelPausedSecRef.current = null;
    } else if (reelEpochRef.current <= 0) {
      reelEpochRef.current = performance.now();
    }
    onReelEpochChange?.(reelEpochRef.current);
  }, [mediaMode, onReelEpochChange, paused, reducedMotion, reelRecording]);

  useEffect(() => () => onReelEpochChange?.(null), [onReelEpochChange]);

  const openLightbox = useCallback(() => {
    setLightboxOpen(true);
    onLightboxChange?.(true);
  }, [onLightboxChange]);

  const closeLightbox = useCallback(() => {
    setLightboxOpen(false);
    onLightboxChange?.(false);
  }, [onLightboxChange]);

  useEffect(() => {
    return () => {
      onLightboxChange?.(false);
    };
  }, [onLightboxChange]);

  // Close zoom lightbox on Escape without leaking to story navigation
  useEffect(() => {
    if (!lightboxOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        closeLightbox();
      }
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [closeLightbox, lightboxOpen]);

  // Preload SVG brand icons once per model so both Obsidian Pass & 8s Video render crisp logos
  useEffect(() => {
    let active = true;
    void preloadPassBrandIcons(model).then((map) => {
      if (!active) return;
      iconMapRef.current = map;
      setIconRev((r) => r + 1);
    });
    return () => {
      active = false;
    };
  }, [model]);

  // Live WYSIWYG rendering for Card modes (landscape/portrait) and 60fps looping 8s Video mode
  useEffect(() => {
    const mainCanvas = canvasRef.current;
    const zoomCanvas = lightboxOpen ? lightboxCanvasRef.current : null;
    if (!mainCanvas && !zoomCanvas) return;

    if (mediaMode !== 'reel') {
      if (mainCanvas) {
        renderObsidianPassCanvas(mainCanvas, model, shareOptions, mediaMode, iconMapRef.current);
      }
      if (zoomCanvas) {
        renderObsidianPassCanvas(zoomCanvas, model, shareOptions, mediaMode, iconMapRef.current);
      }
      return;
    }

    // While actively recording, recordHighlightReelVideo drives the recording canvas
    if (reelRecording) {
      if (zoomCanvas && mainCanvas) {
        zoomCanvas.width = REEL_WIDTH;
        zoomCanvas.height = REEL_HEIGHT;
        const zCtx = zoomCanvas.getContext('2d');
        if (zCtx) {
          let mirrorRaf = 0;
          const mirror = () => {
            zCtx.drawImage(mainCanvas, 0, 0, REEL_WIDTH, REEL_HEIGHT);
            mirrorRaf = window.requestAnimationFrame(mirror);
          };
          mirrorRaf = window.requestAnimationFrame(mirror);
          return () => window.cancelAnimationFrame(mirrorRaf);
        }
      }
      return;
    }

    // Render only the active visible canvas (Lightbox full 720x1280 OR inline 540x960 Retina 1.6x)
    // to eliminate redundant fill-rate and lock steady 60fps.
    const activeCanvas = zoomCanvas ?? mainCanvas;
    if (!activeCanvas) return;
    const renderScale = zoomCanvas ? 1 : 0.75;
    const targetW = Math.round(REEL_WIDTH * renderScale);
    const targetH = Math.round(REEL_HEIGHT * renderScale);
    if (activeCanvas.width !== targetW || activeCanvas.height !== targetH) {
      activeCanvas.width = targetW;
      activeCanvas.height = targetH;
    }
    const ctx = activeCanvas.getContext('2d', { alpha: false });
    if (!ctx) return;

    const drawScaled = (tSec: number) => {
      ctx.setTransform(renderScale, 0, 0, renderScale, 0, 0);
      renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, tSec, model, shareOptions, iconMapRef.current);
    };

    if (reducedMotion) {
      drawScaled(7.2);
      return;
    }

    warmHighlightReelCaches(model, shareOptions);
    if (paused) {
      const frozenSec =
        reelPausedSecRef.current ??
        (reelEpochRef.current > 0
          ? getReelTimeRef.current?.(performance.now(), reelEpochRef.current) ??
            Math.max(0, (performance.now() - reelEpochRef.current) / 1000) % REEL_DURATION_SEC
          : 0);
      drawScaled(frozenSec);
      return;
    }

    if (reelEpochRef.current <= 0) {
      reelEpochRef.current = performance.now();
    }

    let rafId = 0;
    const loop = (now: number) => {
      const epoch = reelEpochRef.current;
      const loopSec =
        getReelTimeRef.current?.(now, epoch) ?? Math.max(0, (now - epoch) / 1000) % REEL_DURATION_SEC;
      drawScaled(loopSec);
      rafId = window.requestAnimationFrame(loop);
    };
    rafId = window.requestAnimationFrame(loop);
    return () => window.cancelAnimationFrame(rafId);
  }, [iconRev, lightboxOpen, mediaMode, model, paused, reducedMotion, reelRecording, shareOptions]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const filename = `cpamp-${model.year}-obsidian-pass-${mediaMode === 'portrait' ? 'portrait' : 'landscape'}.png`;

  const handleCopy = useCallback(async () => {
    const canvas = canvasRef.current;
    if (!canvas || mediaMode === 'reel') return;
    const outcome = await copyCanvasPngToClipboard(canvas, filename);
    if (outcome === 'copied' || outcome === 'downloaded') {
      setCopyStatus(outcome);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => {
        setCopyStatus('idle');
        copyTimerRef.current = null;
      }, 2400);
    }
  }, [filename, mediaMode]);

  const handleDownload = useCallback(() => {
    const canvas = canvasRef.current;
    if (!canvas || mediaMode === 'reel') return;
    downloadCanvasPng(canvas, filename);
  }, [filename, mediaMode]);

  const handleSwitchMode = useCallback(
    (next: FinaleMediaMode) => {
      setHandoffSettled(true);
      if (next !== 'reel' && reelRecording) {
        onCancelReel();
      }
      if (next === 'reel') {
        reelPausedSecRef.current = null;
        reelEpochRef.current = performance.now();
      }
      setMediaMode(next);
    },
    [onCancelReel, reelRecording]
  );

  const privacyChips: Array<{
    id: string;
    label: string;
    active: boolean;
    onClick: () => void;
    visible?: boolean;
  }> = [
    {
      id: 'models',
      label: t('wrapped_story.finale_toggle_models'),
      active: includeModels,
      onClick: onToggleModels,
    },
    {
      id: 'tokens',
      label: t('wrapped_story.finale_toggle_tokens'),
      active: includeTokens,
      onClick: onToggleTokens,
    },
    {
      id: 'pricing',
      label: t('wrapped_story.finale_toggle_pricing'),
      active: includePricing,
      onClick: onTogglePricing,
      visible: model.pricingAvailable && model.estimatedCostUsd !== null,
    },
    {
      id: 'dates',
      label: t('wrapped_story.finale_toggle_dates'),
      active: includeDates,
      onClick: onToggleDates,
      visible: Boolean(model.peakDayDate),
    },
    {
      id: 'signature',
      label: t('wrapped_story.finale_toggle_signature'),
      active: includeSignature,
      onClick: onToggleSignature,
    },
    {
      id: 'note',
      label: t('wrapped_story.finale_toggle_note'),
      active: includeMemoryNote,
      onClick: onToggleMemoryNote,
      visible: hasMemoryNote,
    },
  ];

  const isReel = mediaMode === 'reel';

  return (
    <section
      className={styles.finaleStage}
      data-story-scene="after_enter"
      data-entry-handoff={
        arrivedFromIdentity && !reducedMotion && !handoffSettled ? 'from-identity' : 'direct'
      }
      data-pass-layout={mediaMode}
      data-material={keycapMaterial}
      data-role-id={selectedRoleId}
    >
      <div className={styles.finaleSplit}>
        {/* Left: Interactive Click-to-Zoom Obsidian Pass / 8s Highlight Video Showcase */}
        <div className={styles.finaleShowcase} data-finale-preview="true">
          <button
            type="button"
            className={styles.finaleCardFrame}
            data-finale-card-frame="true"
            data-layout={mediaMode}
            aria-label={t('wrapped_story.finale_zoom_hint')}
            onClick={(e) => {
              e.stopPropagation();
              openLightbox();
            }}
          >
            <canvas
              ref={canvasRef}
              className={styles.finaleCanvas}
              aria-label={
                isReel
                  ? t('wrapped_story.finale_preview_reel_aria', { year: model.year })
                  : t('wrapped_story.finale_preview_card_aria', { year: model.year })
              }
            />
            <span className={styles.finaleZoomHint} aria-hidden="true">
              ⤢ {t('wrapped_story.finale_zoom_hint')}
            </span>
          </button>
        </div>

        {/* Right: Unified Share Studio Workbench (Format + Badge + Material + Privacy + Export) */}
        <div className={styles.finaleWorkbench} onClick={(e) => e.stopPropagation()}>
          <div className={styles.finaleHeader}>
            <span className={styles.finaleKicker}>
              08 · {t('wrapped_story.scene_08_name')}
            </span>
            <h1 className={styles.finaleTitle}>
              {t('wrapped_story.finale_studio_title')}
            </h1>
            <p className={styles.finaleSub}>
              {isReel
                ? t('wrapped_story.finale_studio_sub_reel')
                : t('wrapped_story.finale_studio_sub_card')}
            </p>
          </div>

          {/* Unified Format Switcher: 16:9 Card | 2:3 Card | 8s Video */}
          <div className={styles.finaleRow}>
            <span className={styles.finaleFieldLabel}>
              {t('wrapped_story.finale_field_format')}
            </span>
            <div
              className={styles.finaleSegmented}
              role="group"
              aria-label={t('wrapped_story.finale_format_aria')}
            >
              <button
                type="button"
                className={styles.finaleSegBtn}
                data-pass-layout-btn="landscape"
                data-active={mediaMode === 'landscape'}
                onClick={() => handleSwitchMode('landscape')}
              >
                {t('wrapped_story.finale_format_landscape')}
              </button>
              <button
                type="button"
                className={styles.finaleSegBtn}
                data-pass-layout-btn="portrait"
                data-active={mediaMode === 'portrait'}
                onClick={() => handleSwitchMode('portrait')}
              >
                {t('wrapped_story.finale_format_portrait')}
              </button>
              <button
                type="button"
                className={styles.finaleSegBtn}
                data-pass-layout-btn="reel"
                data-active={mediaMode === 'reel'}
                onClick={() => handleSwitchMode('reel')}
              >
                ▶ {t('wrapped_story.finale_format_reel')}
              </button>
            </div>
          </div>

          {earnedRoles.length > 1 && (
            <div className={styles.finaleRow}>
              <span className={styles.finaleFieldLabel}>
                {t('wrapped_story.finale_field_badge')}
              </span>
              <div
                className={styles.finaleBadgeGrid}
                role="group"
                aria-label={t('wrapped_story.finale_badge_aria')}
              >
                {earnedRoles.map((role) => {
                  const isActive = role.id === selectedRoleId;
                  const roleKeys = getRoleI18nKeys(role.id);
                  return (
                    <button
                      key={role.id}
                      type="button"
                      className={styles.finaleBadgeBtn}
                      data-finale-role-btn={role.id}
                      data-active={isActive}
                      aria-pressed={isActive}
                      onClick={() => onSelectRole(role.id)}
                    >
                      <span>{t(roleKeys.titleKey)}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          <div className={styles.finaleRow}>
            <span className={styles.finaleFieldLabel}>
              {t('wrapped_story.finale_field_finish')}
            </span>
            <div className={styles.identityMaterials}>
              {(
                [
                  ['titanium', 'wrapped_story.mat_titanium'],
                  ['amber', 'wrapped_story.mat_amber'],
                  ['prism', 'wrapped_story.mat_prism'],
                ] as const
              ).map(([mat, key]) => (
                <button
                  key={mat}
                  type="button"
                  className={styles.identityMatPill}
                  data-material-btn={mat}
                  data-active={keycapMaterial === mat}
                  onClick={() => onSelectMaterial(mat)}
                >
                  <span className={styles.identityMatDot} data-mat={mat} aria-hidden="true" />
                  <span>{t(key)}</span>
                </button>
              ))}
            </div>
          </div>

          {/* Live Privacy Allowlist Toggles */}
          <div className={styles.finalePrivacySection}>
            <div className={styles.finalePrivacyHead}>
              <span className={styles.finaleFieldLabel}>
                {t('wrapped_story.finale_field_privacy')}
              </span>
              <span className={styles.finalePrivacyHint}>
                {t('wrapped_story.finale_privacy_hint')}
              </span>
            </div>
            <div className={styles.finalePrivacyGrid}>
              {privacyChips
                .filter((c) => c.visible !== false)
                .map((chip) => (
                  <button
                    key={chip.id}
                    type="button"
                    className={styles.finaleToggleChip}
                    data-share-toggle={chip.id}
                    data-active={chip.active}
                    aria-pressed={chip.active}
                    onClick={chip.onClick}
                  >
                    <span className={styles.finaleToggleCheck} aria-hidden="true">
                      {chip.active ? '✓' : '+'}
                    </span>
                    <span>{chip.label}</span>
                  </button>
                ))}
            </div>
          </div>

          {/* Primary Actions: Card Copy/PNG OR Inline 8s Video Recorder */}
          {isReel ? (
            <div className={styles.finaleReelActionBox}>
              <button
                type="button"
                className={styles.finaleCopyBtn}
                data-finale-record-reel="true"
                disabled={!reelSupported && !reelRecording}
                onClick={() => onRecordReel(canvasRef.current, iconMapRef.current)}
              >
                {reelRecording
                  ? t('wrapped_story.reel_recording_pct', {
                      pct: Math.round(reelProgress * 100),
                    })
                  : t('wrapped_story.reel_export_cta')}
              </button>
              {reelRecording && (
                <div className={styles.finaleReelProgressTrack} aria-hidden="true">
                  <div
                    className={styles.finaleReelProgressFill}
                    style={{ width: `${Math.round(reelProgress * 100)}%` }}
                  />
                </div>
              )}
              {reelMessage && <p className={styles.finaleReelStatus}>{reelMessage}</p>}
            </div>
          ) : (
            <div className={styles.finalePrimaryActions}>
              <button
                type="button"
                className={styles.finaleCopyBtn}
                data-finale-copy="true"
                onClick={() => void handleCopy()}
              >
                {copyStatus === 'copied'
                  ? t('wrapped_story.finale_copy_done')
                  : copyStatus === 'downloaded'
                    ? t('wrapped_story.finale_copy_downloaded')
                    : t('wrapped_story.finale_copy_cta')}
              </button>
              <button
                type="button"
                className={styles.finaleDownloadBtn}
                data-finale-download="true"
                onClick={handleDownload}
              >
                ↓ {t('wrapped_story.finale_download_png')}
              </button>
            </div>
          )}

          {/* Secondary Action: Replay */}
          <div className={styles.finaleSecondaryActions}>
            <button
              type="button"
              className={styles.finaleGhostBtn}
              data-finale-replay="true"
              onClick={onReplay}
            >
              ↻ {t('wrapped_story.finale_replay_story')}
            </button>
          </div>
        </div>
      </div>

      {/* Full-Viewport Enlarged Lightbox Preview (Click Card / Video to Zoom) */}
      {lightboxOpen && (
        <div
          className={styles.finaleLightbox}
          role="dialog"
          aria-modal="true"
          data-finale-lightbox="true"
          aria-label={t('wrapped_story.finale_zoom_hint')}
          onClick={(e) => {
            e.stopPropagation();
            if (e.target === e.currentTarget) closeLightbox();
          }}
        >
          <div className={styles.finaleLightboxStage} data-layout={mediaMode}>
            <canvas ref={lightboxCanvasRef} className={styles.finaleLightboxCanvas} />
          </div>
          <div className={styles.finaleLightboxBar} onClick={(e) => e.stopPropagation()}>
            {isReel ? (
              <button
                type="button"
                className={styles.finaleCopyBtn}
                disabled={!reelSupported && !reelRecording}
                onClick={() => onRecordReel(canvasRef.current, iconMapRef.current)}
              >
                {reelRecording
                  ? t('wrapped_story.reel_recording_pct', {
                      pct: Math.round(reelProgress * 100),
                    })
                  : t('wrapped_story.reel_export_cta')}
              </button>
            ) : (
              <>
                <button
                  type="button"
                  className={styles.finaleCopyBtn}
                  onClick={() => void handleCopy()}
                >
                  {copyStatus === 'copied'
                    ? t('wrapped_story.finale_lightbox_copied')
                    : t('wrapped_story.finale_lightbox_copy')}
                </button>
                <button
                  type="button"
                  className={styles.finaleDownloadBtn}
                  onClick={handleDownload}
                >
                  ↓ {t('wrapped_story.finale_lightbox_download')}
                </button>
              </>
            )}
            <button
              type="button"
              className={styles.finaleLightboxCloseBtn}
              data-finale-lightbox-close="true"
              onClick={closeLightbox}
            >
              ✕ {t('wrapped_story.finale_lightbox_close')}
            </button>
          </div>
        </div>
      )}
    </section>
  );
}
