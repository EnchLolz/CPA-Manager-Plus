import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import {
  copyDossierPosterToClipboard,
  downloadDossierPoster,
  POSTER_DIMENSIONS,
  renderDossierPosterToCanvas,
} from '@/shared/sharing/dossierPoster';
import type {
  SharePosterLayout,
  SharePosterTheme,
  ShareRedactionPreset,
} from '@/shared/sharing/types';
import type { EvaluatedWrappedHonor } from '../model/honors';
import { resolveWrappedPalette } from '../model/palette';
import { buildPosterDossierData } from '../model/scenes';
import styles from '../WrappedPage.module.scss';
import { HonorMedallionGlyph } from './HonorMedallionGlyph';

export interface AtelierActProps {
  summary: AnalyticsWrappedSummaryResponse;
  highlights: AnalyticsWrappedHighlightsResponse | null;
  highlightsLoading: boolean;
  honors: EvaluatedWrappedHonor[];
  selectedHonorId: string;
  pageTheme: SharePosterTheme;
  reducedMotion?: boolean;
  onSelectHonor: (id: string) => void;
}

function clearPosterTilt(frame: HTMLDivElement | null, glare: HTMLDivElement | null) {
  frame?.style.removeProperty('--poster-tilt');
  glare?.style.removeProperty('opacity');
}

export function AtelierAct({
  summary,
  highlights,
  highlightsLoading,
  honors,
  selectedHonorId,
  pageTheme,
  reducedMotion = false,
  onSelectHonor,
}: AtelierActProps) {
  const { t, i18n } = useTranslation();
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const tiltRef = useRef<HTMLDivElement | null>(null);
  const glareRef = useRef<HTMLDivElement | null>(null);
  const [layout, setLayout] = useState<SharePosterLayout>('monograph');
  const [posterTheme, setPosterTheme] = useState<SharePosterTheme>(pageTheme);
  const [userChoseTheme, setUserChoseTheme] = useState(false);
  const [preset, setPreset] = useState<ShareRedactionPreset>('minimal');
  const [exporting, setExporting] = useState(false);
  const [feedback, setFeedback] = useState<string>('');
  const [posterSwapPulse, setPosterSwapPulse] = useState(0);
  // Follow page theme until the user explicitly picks an independent poster stock.
  useEffect(() => {
    if (!userChoseTheme) {
      setPosterTheme(pageTheme);
    }
  }, [pageTheme, userChoseTheme]);

  const activeHonor = useMemo(
    () => honors.find((h) => h.id === selectedHonorId) ?? honors[0],
    [honors, selectedHonorId]
  );

  const posterPalette = useMemo(() => resolveWrappedPalette(posterTheme), [posterTheme]);

  const posterData = useMemo(() => {
    if (!activeHonor) return null;
    return buildPosterDossierData(
      summary,
      highlights,
      activeHonor,
      highlightsLoading,
      t,
      i18n.language
    );
  }, [activeHonor, highlights, highlightsLoading, i18n.language, summary, t]);

  useEffect(() => {
    if (reducedMotion) clearPosterTilt(tiltRef.current, glareRef.current);
  }, [reducedMotion]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || !posterData) return;
    renderDossierPosterToCanvas(canvas, posterData, {
      layout,
      theme: posterTheme,
      preset,
      palette: posterPalette,
    });
    setPosterSwapPulse((v) => v + 1);
  }, [layout, posterData, posterPalette, posterTheme, preset]);
  const handleDownload = async () => {
    const canvas = canvasRef.current;
    if (!canvas || !posterData) return;
    setExporting(true);
    setFeedback('');
    try {
      const filename = `cpamp-${posterData.yearLabel.toLowerCase()}-${layout}-${posterTheme}-${preset}.png`;
      await downloadDossierPoster(canvas, filename);
      setFeedback(t('wrapped.poster_download_done'));
    } catch {
      setFeedback(t('wrapped.poster_export_failed'));
    } finally {
      setExporting(false);
    }
  };

  const handleCopy = async () => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    setExporting(true);
    setFeedback('');
    try {
      const ok = await copyDossierPosterToClipboard(canvas);
      setFeedback(ok ? t('wrapped.poster_copied') : t('wrapped.poster_copy_unsupported'));
    } catch {
      setFeedback(t('wrapped.poster_copy_unsupported'));
    } finally {
      setExporting(false);
    }
  };

  const dim = POSTER_DIMENSIONS[layout];
  const earnedCount = honors.filter((h) => h.tier === 'earned').length;

  const activeTemplateDescKey =
    layout === 'monograph'
      ? 'wrapped.poster_tpl_monograph_desc'
      : layout === 'plate'
        ? 'wrapped.poster_tpl_plate_desc'
        : 'wrapped.poster_tpl_specimen_desc';

  return (
    <section
      id="act-atelier"
      className={`${styles.chapter} ${styles.chapterLast} ${styles.chapterAtelier}`}
      aria-labelledby="act-atelier-title"
    >
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>06 · {t('wrapped.act06_kicker')}</div>
          <h2 id="act-atelier-title" className={styles.actTitle}>
            {t('wrapped.act06_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act06_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {t('wrapped.honors_earned_stamp', { count: earnedCount })}
          <br />
          {t('wrapped.poster_formats_stamp')}
        </div>
      </div>

      {/* Unified single-screen split studio: honors + poster options on the left, live preview on the right */}
      <div className={styles.atelierGrid}>
        <div className={styles.atelierControls}>
          {/* 1. Honors selector with live spotlight */}
          <div className={styles.ctrlGroup}>
            <div className={styles.ctrlGroupHeader}>
              <span className={styles.ctrlGroupTitle}>{t('wrapped.honors_list_label')}</span>
              <span className={styles.ctrlGroupCount}>
                {t('wrapped.honors_earned_stamp', { count: earnedCount })}
              </span>
            </div>

            <div className={styles.honorChipGrid} role="group" aria-label={t('wrapped.honors_list_label')}>
              {honors.map((honor) => {
                const isSelected = activeHonor?.id === honor.id;
                return (
                  <button
                    key={honor.id}
                    type="button"
                    className={`${styles.honorChip} ${isSelected ? styles.honorChipActive : ''}`}
                    aria-pressed={isSelected}
                    onClick={() => onSelectHonor(honor.id)}
                  >
                    <HonorMedallionGlyph honorId={honor.id} glyph={honor.glyph} size="sm" />
                    <span className={styles.honorChipBody}>
                      <span className={styles.honorChipTitle}>{t(`wrapped.honor_${honor.id}_title`)}</span>
                      {honor.tier === 'near' ? (
                        <span className={styles.honorChipNear}>
                          {t('wrapped.honor_tier_near', { pct: Math.round(honor.progress * 100) })}
                        </span>
                      ) : null}
                    </span>
                  </button>
                );
              })}
            </div>

            {activeHonor ? (
              <div className={styles.honorSpotlight} aria-live="polite">
                <HonorMedallionGlyph
                  honorId={activeHonor.id}
                  glyph={activeHonor.glyph}
                  size="lg"
                />
                <div className={styles.honorSpotlightContent}>
                  <div className={styles.honorSpotlightHead}>
                    <span className={styles.honorSpotlightTitle}>
                      {t(`wrapped.honor_${activeHonor.id}_title`)}
                    </span>
                    <span
                      className={`${styles.medallionTier} ${
                        activeHonor.tier === 'near' ? styles.medallionTierNear : ''
                      }`}
                    >
                      {activeHonor.tier === 'earned'
                        ? t('wrapped.honor_tier_earned')
                        : t('wrapped.honor_tier_near', { pct: Math.round(activeHonor.progress * 100) })}
                    </span>
                  </div>
                  <p className={styles.honorSpotlightDesc}>
                    {t(`wrapped.honor_${activeHonor.id}_desc`, activeHonor.metricParams)}
                  </p>
                </div>
              </div>
            ) : null}
          </div>

          {/* 2. Compact layout / theme / privacy controls */}
          <div className={`${styles.ctrlGroup} ${styles.ctrlGroupStack}`}>
            <div className={styles.ctrlRow}>
              <div className={styles.ctrlGroupTitle}>{t('wrapped.atelier_template_title')}</div>
              <div className={styles.segRow3} role="group" aria-label={t('wrapped.atelier_template_title')}>
                {(
                  [
                    ['monograph', 'wrapped.poster_tpl_monograph_short', '2:3'],
                    ['plate', 'wrapped.poster_tpl_plate_short', '16:9'],
                    ['specimen', 'wrapped.poster_tpl_specimen_short', '1:1'],
                  ] as const
                ).map(([tplKey, titleKey, ratio]) => (
                  <button
                    key={tplKey}
                    type="button"
                    className={`${styles.segPill} ${layout === tplKey ? styles.segOptActive : ''}`}
                    aria-pressed={layout === tplKey}
                    onClick={() => setLayout(tplKey)}
                  >
                    <span className={styles.segPillTitle}>{t(titleKey)}</span>
                    <span className={styles.segPillMeta}>{ratio}</span>
                  </button>
                ))}
              </div>
              <div className={styles.ctrlHint}>{t(activeTemplateDescKey)}</div>
            </div>

            <div className={styles.ctrlRow}>
              <div className={styles.ctrlGroupTitle}>{t('wrapped.atelier_paper_title')}</div>
              <div className={styles.segRow} role="group" aria-label={t('wrapped.atelier_paper_title')}>
                <button
                  type="button"
                  className={`${styles.segPill} ${posterTheme === 'light' ? styles.segOptActive : ''}`}
                  aria-pressed={posterTheme === 'light'}
                  onClick={() => {
                    setUserChoseTheme(true);
                    setPosterTheme('light');
                  }}
                >
                  <span className={styles.segPillTitle}>{t('wrapped.theme_light_label')}</span>
                </button>
                <button
                  type="button"
                  className={`${styles.segPill} ${posterTheme === 'dark' ? styles.segOptActive : ''}`}
                  aria-pressed={posterTheme === 'dark'}
                  onClick={() => {
                    setUserChoseTheme(true);
                    setPosterTheme('dark');
                  }}
                >
                  <span className={styles.segPillTitle}>{t('wrapped.theme_dark_label')}</span>
                </button>
              </div>
            </div>

            <div className={styles.ctrlRow}>
              <div className={styles.ctrlGroupTitle}>{t('wrapped.atelier_preset_title')}</div>
              <div className={styles.segRow3} role="group" aria-label={t('wrapped.atelier_preset_title')}>
                {(
                  [
                    ['minimal', 'wrapped.preset_minimal_short'],
                    ['standard', 'wrapped.preset_standard'],
                    ['full', 'wrapped.preset_full'],
                  ] as const
                ).map(([presetKey, titleKey]) => (
                  <button
                    key={presetKey}
                    type="button"
                    className={`${styles.segPill} ${preset === presetKey ? styles.segOptActive : ''}`}
                    aria-pressed={preset === presetKey}
                    onClick={() => setPreset(presetKey)}
                  >
                    <span className={styles.segPillTitle}>{t(titleKey)}</span>
                  </button>
                ))}
              </div>
              <div className={styles.ctrlHint}>{t(`wrapped.preset_${preset}_desc`)}</div>
            </div>
          </div>

          {/* 3. Export actions always visible alongside preview */}
          <div className={styles.exportActions}>
            <button
              type="button"
              className={`${styles.exportBtn} ${styles.exportBtnPrimary}`}
              disabled={exporting || !posterData}
              onClick={() => void handleDownload()}
            >
              {t('wrapped.poster_download_png')}
            </button>
            <button
              type="button"
              className={styles.exportBtn}
              disabled={exporting || !posterData}
              onClick={() => void handleCopy()}
            >
              {t('wrapped.poster_copy_png')}
            </button>
          </div>
          {feedback ? (
            <div className={styles.exportFeedback} role="status" aria-live="polite">
              {feedback}
            </div>
          ) : null}
        </div>

        <div className={styles.posterStage}>
          <div
            ref={tiltRef}
            className={styles.posterTiltFrame}
            data-pulse={posterSwapPulse % 2}
            onPointerMove={
              reducedMotion
                ? undefined
                : (e) => {
                    if (e.pointerType === 'touch') return;
                    const frame = tiltRef.current;
                    if (!frame) return;
                    const rect = e.currentTarget.getBoundingClientRect();
                    if (rect.width <= 0 || rect.height <= 0) return;
                    const px = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width));
                    const py = Math.max(0, Math.min(1, (e.clientY - rect.top) / rect.height));
                    const rotY = (px - 0.5) * 8;
                    const rotX = (0.5 - py) * 8;
                    frame.style.setProperty('--poster-tilt', `rotateX(${rotX.toFixed(2)}deg) rotateY(${rotY.toFixed(2)}deg) scale(1.012)`);
                    if (glareRef.current) {
                      glareRef.current.style.opacity = '1';
                      glareRef.current.style.background = `radial-gradient(circle at ${(px * 100).toFixed(1)}% ${(py * 100).toFixed(1)}%, var(--wrapped-shimmer) 0%, transparent 58%)`;
                    }
                  }
            }
            onPointerLeave={() => clearPosterTilt(tiltRef.current, glareRef.current)}
            onPointerCancel={() => clearPosterTilt(tiltRef.current, glareRef.current)}
          >
            <canvas
              ref={canvasRef}
              className={styles.posterCanvas}
              aria-label={t('wrapped.poster_preview_aria')}
            />
            <div ref={glareRef} className={styles.posterGlare} aria-hidden="true" />
          </div>
          <div className={styles.posterSpecNote}>
            {dim.width}×{dim.height} PNG ·{' '}
            {posterTheme === 'dark' ? t('wrapped.theme_dark_label') : t('wrapped.theme_light_label')}{' '}
            · {t(`wrapped.preset_${preset}`)}
            {preset === 'full' && highlightsLoading
              ? ` · ${t('wrapped.highlights_scanning_short')}`
              : ''}
          </div>
        </div>
      </div>
    </section>
  );
}
