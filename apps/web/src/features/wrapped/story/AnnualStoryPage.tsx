import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { useVisualEffectsStore } from '@/stores';
import { resolveBrowserTimeZone } from '../hooks/useWrappedData';
import { AfterEnterStage, FIRST_LIGHT_HANDOFF_MS, type ScaleLensId } from './AfterEnterStage';
import {
  ContextScaleScene,
  EnsemblePolyphonyScene,
  FinaleShareStageScene,
  FirstLightStageScene,
  GuessLeadStageScene,
  IdentityStageScene,
  ObsidianLedgerScene,
  OvertureCastScene,
  PeakDayStageScene,
} from './TheaterScenes';
import type { PublicShareOptions } from './afterEnterExport';
import {
  isReelRecordingSupported,
  recordHighlightReelVideo,
  triggerBlobDownload,
} from './afterEnterReel';
import { AfterEnterScoreEngine, type AudioEnergy, type AudioMode } from './afterEnterScore';
import {
  AFTER_ENTER_SCENES,
  buildAfterEnterModel,
  getRoleI18nKeys,
  type AfterEnterRoleId,
  type AfterEnterSceneId,
  type KeycapMaterialId,
} from './storyModel';
import { useStorySnapshot } from './useStorySnapshot';
import styles from './AnnualStoryPage.module.scss';

type ScaleLens = ScaleLensId;



export default function AnnualStoryPage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const visualEffectsMode = useVisualEffectsStore((s) => s.mode);

  const [prefersReduced, setPrefersReduced] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
      : false
  );
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = (e: MediaQueryListEvent) => setPrefersReduced(e.matches);
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, []);
  const reducedMotion = prefersReduced || visualEffectsMode === 'reduced';

  // Scope & year from query params
  const currentYear = new Date().getFullYear();
  const parsedYear = Number.parseInt(searchParams.get('year') ?? '', 10);
  const year = Number.isFinite(parsedYear) && parsedYear >= 2000 && parsedYear <= 2100 ? parsedYear : currentYear;
  const apiKeyHash = (searchParams.get('key') ?? '').trim();
  const scopeKind: 'instance' | 'api_key' = apiKeyHash ? 'api_key' : 'instance';
  const timezone = useMemo(() => resolveBrowserTimeZone(), []);

  const { snapshot, loading, error, refresh } = useStorySnapshot({
    year,
    timezone,
    scopeKind,
    apiKeyHash,
    enabled: true,
  });

  const model = useMemo(() => {
    if (!snapshot?.summary) return null;
    return buildAfterEnterModel(snapshot.snapshot_id, snapshot.summary, snapshot.highlights ?? null);
  }, [snapshot]);

  // Director Playback State
  const [sceneIndex, setSceneIndex] = useState(0);
  const [autoPlay, setAutoPlay] = useState(true);
  const [isPaused, setIsPaused] = useState(false);
  const [audioMode, setAudioMode] = useState<AudioMode>('full');
  const [keycapPress, setKeycapPress] = useState(0);
  const [scaleLens, setScaleLens] = useState<ScaleLens>('total');
  const [scalePreviewLens, setScalePreviewLens] = useState<ScaleLens | null>(null);
  const [firstLightReplayNonce, setFirstLightReplayNonce] = useState(0);
  const [firstLightExitStartedAt, setFirstLightExitStartedAt] = useState<number | null>(null);
  const [isFirstLightInteracting, setIsFirstLightInteracting] = useState(false);
  const firstLightPeakRef = useRef<{ x: number; y: number } | null>(null);
  const scaleRingHitRef = useRef<((x: number, y: number) => ScaleLens | null) | null>(null);

  // Interactive Beat States (reset cleanly when snapshot_id changes!)
  const [guessedModel, setGuessedModel] = useState<string | null>(null);
  const [guessHoverModel, setGuessHoverModel] = useState<string | null>(null);
  const [soloModelName, setSoloModelName] = useState<string | null>(null);
  const [soloPulseNonce, setSoloPulseNonce] = useState(0);
  const [guessEnsembleNonce, setGuessEnsembleNonce] = useState(0);
  const guessHitRef = useRef<((x: number, y: number) => string | null) | null>(null);
  const guessArenaRef = useRef<HTMLDivElement | null>(null);
  const guessTetherRef = useRef<((anchor: { x: number; y: number; color: string } | null) => void) | null>(null);
  const lastHoverAuditionRef = useRef<{ name: string | null; at: number }>({ name: null, at: 0 });
  const [userSelectedDayHour, setUserSelectedDayHour] = useState<number | null>(null);
  const [hoveredDayHour, setHoveredDayHour] = useState<number | null>(null);
  const [sundialPulseNonce, setSundialPulseNonce] = useState(0);
  const sundialArenaRef = useRef<HTMLDivElement | null>(null);
  const sundialHitRef = useRef<((x: number, y: number) => number | null) | null>(null);
  const sundialAnchorRef = useRef<
    ((payload: {
      tip: { x: number; y: number; color: string } | null;
      cardinals: Array<{ hour: number; x: number; y: number }>;
    } | null) => void) | null
  >(null);
  const lastSundialChimeRef = useRef<{ hour: number | null; at: number }>({ hour: null, at: 0 });
  const [showMemoryInput, setShowMemoryInput] = useState(false);
  const [memoryNote, setMemoryNote] = useState('');
  const [climaxEntryNonce, setClimaxEntryNonce] = useState(0);
  const [bloomedNonce, setBloomedNonce] = useState(-1);
  const climaxBloomed = bloomedNonce === climaxEntryNonce && climaxEntryNonce > 0;
  const [slowMo, setSlowMo] = useState(false);
  const [polyphonyHoverModel, setPolyphonyHoverModel] = useState<string | null>(null);
  const [showReceiptPricing, setShowReceiptPricing] = useState(false);
  const [receiptTorn, setReceiptTorn] = useState(false);
  const [keycapMaterial, setKeycapMaterial] = useState<KeycapMaterialId>('titanium');
  const [customTitle, setCustomTitle] = useState('');
  const [signaturePlayNonce, setSignaturePlayNonce] = useState(0);
  const [highlightedCircadianBand, setHighlightedCircadianBand] = useState<number | null>(null);
  const [identityRoleOverride, setIdentityRoleOverride] = useState<AfterEnterRoleId | null>(null);
  const [identityHovered, setIdentityHovered] = useState(false);
  const identityArenaRef = useRef<HTMLDivElement | null>(null);
  const identityTetherRef = useRef<
    ((anchor: { x: number; y: number; color: string } | null) => void) | null
  >(null);
  const [orbitAngles, setOrbitAngles] = useState({ yaw: 0, pitch: 0 });

  // Act 08 Unified Share Studio State (Sensitive dates & pricing off by default)
  const [finaleLightboxOpen, setFinaleLightboxOpen] = useState(false);
  const [finaleReelActive, setFinaleReelActive] = useState(false);
  const [finaleFromIdentity, setFinaleFromIdentity] = useState(false);
  const [stageReady, setStageReady] = useState(false);
  const [revealedFromLoading, setRevealedFromLoading] = useState(false);
  const loadingStartMsRef = useRef<number | null>(null);

  const handleStageFirstFrame = useCallback(() => {
    setStageReady(true);
  }, []);

  useEffect(() => {
    if (loading && !model) {
      if (loadingStartMsRef.current === null) {
        loadingStartMsRef.current = performance.now();
      }
      setStageReady(false);
      setRevealedFromLoading(false);
      return;
    }
    if (model && model.hasData && loadingStartMsRef.current !== null) {
      const elapsed = performance.now() - loadingStartMsRef.current;
      loadingStartMsRef.current = null;
      if (elapsed >= 120) {
        setRevealedFromLoading(true);
      }
    }
  }, [loading, model]);
  const [includeTokens, setIncludeTokens] = useState(true);
  const [includeModels, setIncludeModels] = useState(true);
  const [includeDates, setIncludeDates] = useState(false);
  const [includePricing, setIncludePricing] = useState(false);
  const [includeSignature, setIncludeSignature] = useState(true);
  const [includeMemoryNote, setIncludeMemoryNote] = useState(true);
  const [reelRecording, setReelRecording] = useState(false);
  const [reelProgress, setReelProgress] = useState(0);
  const [reelMessage, setReelMessage] = useState<string | null>(null);
  const reelSupported = useMemo(() => isReelRecordingSupported(), []);
  const reelAbortRef = useRef<AbortController | null>(null);

  const scoreRef = useRef<AfterEnterScoreEngine | null>(null);
  const dragRef = useRef<{ active: boolean; x: number; y: number }>({ active: false, x: 0, y: 0 });
  const touchSwipeRef = useRef<{ x: number; y: number } | null>(null);
  const climaxNonceRef = useRef(0);
  const climaxBloomedNonceRef = useRef(-1);
  const startTimerRef = useRef<number | null>(null);
  const firstLightExitTimerRef = useRef<number | null>(null);
  const replayTimerRef = useRef<number | null>(null);

  const currentScene: AfterEnterSceneId = AFTER_ENTER_SCENES[sceneIndex]?.id ?? 'overture';
  const selectedDayHour = userSelectedDayHour ?? model?.peakDayHourPeak ?? 0;

  const resetInteractiveForScope = useCallback(() => {
    if (startTimerRef.current !== null) {
      window.clearTimeout(startTimerRef.current);
      startTimerRef.current = null;
    }
    if (firstLightExitTimerRef.current !== null) {
      window.clearTimeout(firstLightExitTimerRef.current);
      firstLightExitTimerRef.current = null;
    }
    if (replayTimerRef.current !== null) {
      window.clearTimeout(replayTimerRef.current);
      replayTimerRef.current = null;
    }
    setSceneIndex(0);
    setKeycapPress(0);
    setFirstLightExitStartedAt(null);
    setScaleLens('total');
    setScalePreviewLens(null);
    setGuessedModel(null);
    setGuessHoverModel(null);
    setSoloModelName(null);
    setSoloPulseNonce(0);
    setGuessEnsembleNonce(0);
    setSignaturePlayNonce(0);
    setHighlightedCircadianBand(null);
    setIdentityRoleOverride(null);
    setIdentityHovered(false);
    setUserSelectedDayHour(null);
    setHoveredDayHour(null);
    setSundialPulseNonce(0);
    setShowMemoryInput(false);
    setMemoryNote('');
    climaxBloomedNonceRef.current = -1;
    setClimaxEntryNonce(0);
    setBloomedNonce(-1);
    setSlowMo(false);
    setPolyphonyHoverModel(null);
    setShowReceiptPricing(false);
    setReceiptTorn(false);
    setCustomTitle('');
    reelAbortRef.current?.abort();
    reelAbortRef.current = null;
    setReelRecording(false);
    setReelProgress(0);
    setReelMessage(null);
    setFinaleLightboxOpen(false);
    setIncludeTokens(true);
    setIncludeModels(true);
    setIncludeDates(false);
    setIncludePricing(false);
    setIncludeSignature(true);
    setIncludeMemoryNote(true);
  }, []);

  // Instantiate & cleanly dispose audio engine
  useEffect(() => {
    const engine = new AfterEnterScoreEngine();
    scoreRef.current = engine;
    engine.setOnClimaxDrop(() => {
      climaxBloomedNonceRef.current = climaxNonceRef.current;
      setBloomedNonce(climaxNonceRef.current);
    });

    const onVisibility = () => {
      if (document.hidden) {
        engine.pause();
        setIsPaused(true);
      }
    };
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      document.removeEventListener('visibilitychange', onVisibility);
      if (startTimerRef.current !== null) window.clearTimeout(startTimerRef.current);
      if (replayTimerRef.current !== null) window.clearTimeout(replayTimerRef.current);
      reelAbortRef.current?.abort();
      reelAbortRef.current = null;
      engine.dispose();
      scoreRef.current = null;
    };
  }, []);

  useEffect(() => {
    if (model && scoreRef.current) {
      scoreRef.current.setSignature(model.signatureSlots);
    }
  }, [model]);

  useEffect(() => {
    scoreRef.current?.setAudioMode(audioMode);
  }, [audioMode]);

  useEffect(() => {
    scoreRef.current?.setSlowMo(slowMo);
  }, [slowMo]);

  // Sync audio movement + Act 05 climax bloom fallback timer (also works when muted!)
  useEffect(() => {
    scoreRef.current?.setMovement(currentScene);
    if (currentScene === 'polyphony') {
      const nextNonce = climaxNonceRef.current + 1;
      climaxNonceRef.current = nextNonce;
      const startTimer = window.setTimeout(() => {
        setClimaxEntryNonce(nextNonce);
      }, 0);
      // Let Opus's sample-accurate Web Audio clock trigger the visual drop when playing;
      // this fallback timer only fires if muted / reduced-motion / audio clock didn't fire first.
      const dropTimer = window.setTimeout(
        () => {
          if (climaxBloomedNonceRef.current === nextNonce) return;
          climaxBloomedNonceRef.current = nextNonce;
          setBloomedNonce(nextNonce);
          scoreRef.current?.triggerClimaxDropNow();
        },
        reducedMotion ? 300 : 1520
      );
      return () => {
        window.clearTimeout(startTimer);
        window.clearTimeout(dropTimer);
      };
    }
    if (currentScene === 'identity') {
      scoreRef.current?.playLaserEtch();
    }
    if (currentScene === 'after_enter') {
      const tUp = window.setTimeout(() => scoreRef.current?.playKeycapUp(), 1400);
      return () => window.clearTimeout(tUp);
    }
    return undefined;
  }, [currentScene, reducedMotion]);

  const beginFirstLightHandoff = useCallback((nextIdx: number) => {
    if (firstLightExitTimerRef.current !== null) return;
    setFirstLightExitStartedAt(performance.now());
    firstLightExitTimerRef.current = window.setTimeout(() => {
      firstLightExitTimerRef.current = null;
      setFirstLightExitStartedAt(null);
      setSceneIndex(nextIdx);
    }, FIRST_LIGHT_HANDOFF_MS);
  }, []);

  // Auto-advance director clock aligned to musical bar downbeats (pauses in modal, typing, or manual pause)
  useEffect(() => {
    if (!model?.hasData || !autoPlay || isPaused || finaleLightboxOpen || showMemoryInput) return;
    if (sceneIndex === 0 || sceneIndex >= AFTER_ENTER_SCENES.length - 1) return;
    // Pause auto-advance on guess scene until user picks or skips manually
    if (currentScene === 'guess_lead' && (
      guessHoverModel !== null || (!guessedModel && (model?.ticketCandidates.length ?? 0) > 1)
    )) return;
    // Gently hold auto-advance while user is actively scrubbing/inspecting Act 01 or Act 02
    if (currentScene === 'first_light' && isFirstLightInteracting) return;
    if (currentScene === 'scale' && (scalePreviewLens !== null || scaleLens !== 'total')) return;

    const timing = AFTER_ENTER_SCENES[sceneIndex];
    const ms = Math.max(4000, Math.round(timing.durationSec * 1000));
    const id = window.setTimeout(() => {
      const nextIdx = Math.min(AFTER_ENTER_SCENES.length - 1, sceneIndex + 1);
      if (currentScene === 'first_light' && AFTER_ENTER_SCENES[nextIdx]?.id === 'scale' && !reducedMotion) {
        beginFirstLightHandoff(nextIdx);
        return;
      }
      setFinaleFromIdentity(
        currentScene === 'identity' && AFTER_ENTER_SCENES[nextIdx]?.id === 'after_enter' && !reducedMotion
      );
      setSceneIndex(nextIdx);
    }, ms);
    return () => window.clearTimeout(id);
  }, [
    autoPlay,
    beginFirstLightHandoff,
    currentScene,
    finaleLightboxOpen,
    guessHoverModel,
    guessedModel,
    isFirstLightInteracting,
    isPaused,
    model?.hasData,
    model?.ticketCandidates.length,
    reducedMotion,
    scaleLens,
    scalePreviewLens,
    sceneIndex,
    showMemoryInput,
  ]);

  const sampleAudioEnergy = useCallback((out: AudioEnergy): AudioEnergy => {
    if (scoreRef.current) return scoreRef.current.sampleEnergy(out);
    out.bass = 0;
    out.mid = 0;
    out.high = 0;
    out.overall = 0;
    out.active = false;
    return out;
  }, []);

  const stageOverlayRef = useRef<HTMLElement>(null);

  const handleStartConcert = useCallback(() => {
    if (!model?.hasData || startTimerRef.current !== null) return;
    scoreRef.current?.unlockAndStart('first_light');
    scoreRef.current?.playKeycapDown();
    setIsPaused(false);
    setIsFirstLightInteracting(false);
    if (reducedMotion) {
      setSceneIndex(1);
      return;
    }
    setKeycapPress(1);
    startTimerRef.current = window.setTimeout(() => {
      startTimerRef.current = null;
      setSceneIndex(1);
      setKeycapPress(0);
      setFirstLightReplayNonce((n) => n + 1);
    }, 620);
  }, [model, reducedMotion]);

  const goToScene = useCallback(
    (idx: number) => {
      const clamped = Math.max(0, Math.min(AFTER_ENTER_SCENES.length - 1, idx));
      if (currentScene === 'overture' && clamped === 1 && !reducedMotion) {
        handleStartConcert();
        return;
      }
      const isFirstLightHandoff = currentScene === 'first_light' && AFTER_ENTER_SCENES[clamped]?.id === 'scale' && !reducedMotion;
      if (isFirstLightHandoff && firstLightExitTimerRef.current !== null) return;
      if (startTimerRef.current !== null) {
        window.clearTimeout(startTimerRef.current);
        startTimerRef.current = null;
        setKeycapPress(0);
      }
      if (firstLightExitTimerRef.current !== null) {
        window.clearTimeout(firstLightExitTimerRef.current);
        firstLightExitTimerRef.current = null;
        setFirstLightExitStartedAt(null);
      }
      setIsFirstLightInteracting(false);
      setScalePreviewLens(null);
      setGuessHoverModel(null);
      setHoveredDayHour(null);
      if (clamped > 0) {
        scoreRef.current?.unlockAndStart(AFTER_ENTER_SCENES[clamped].id);
      }
      if (isFirstLightHandoff) {
        beginFirstLightHandoff(clamped);
        return;
      }
      const nextSceneId = AFTER_ENTER_SCENES[clamped]?.id;
      setFinaleFromIdentity(currentScene === 'identity' && nextSceneId === 'after_enter' && !reducedMotion);
      setSceneIndex(clamped);
    },
    [beginFirstLightHandoff, currentScene, handleStartConcert, reducedMotion]
  );

  const cycleAudioMode = useCallback(() => {
    setAudioMode((prev) => (prev === 'full' ? 'sfx' : prev === 'sfx' ? 'mute' : 'full'));
  }, []);

  const togglePause = useCallback(() => {
    setIsPaused((prev) => {
      const next = !prev;
      if (next) scoreRef.current?.pause();
      else scoreRef.current?.resume();
      return next;
    });
  }, []);

  // Global keyboard shortcuts (never hijack text inputs)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      if (finaleLightboxOpen) {
        return;
      }
      if (e.key === 'Enter' && sceneIndex === 0 && model?.hasData) {
        e.preventDefault();
        handleStartConcert();
      } else if (e.key === 'ArrowRight') {
        e.preventDefault();
        goToScene(sceneIndex + 1);
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault();
        goToScene(sceneIndex - 1);
      } else if (e.key === ' ') {
        e.preventDefault();
        if (sceneIndex === 0 && model?.hasData) handleStartConcert();
        else togglePause();
      } else if (e.key.toLowerCase() === 'm') {
        e.preventDefault();
        cycleAudioMode();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [cycleAudioMode, finaleLightboxOpen, goToScene, handleStartConcert, model?.hasData, sceneIndex, togglePause]);

  // Share options & live preview rendering
  const shareOptions = useMemo<PublicShareOptions | null>(() => {
    if (!model) return null;
    const earnedRoles = [model.primaryRole, ...model.subRoles];
    const activeRole =
      (identityRoleOverride
        ? earnedRoles.find((r) => r.id === identityRoleOverride)
        : undefined) ?? model.primaryRole;
    const roleKeys = getRoleI18nKeys(activeRole.id);
    return {
      includeTokens,
      includeModels,
      includeDates,
      includePricing,
      includeSignature,
      includeMemoryNote,
      customTitle,
      memoryNote,
      keycapMaterial,
      roleId: activeRole.id,
      roleTitle: t(roleKeys.titleKey),
      roleTagline: t(roleKeys.taglineKey, {
        peak: model.peakConcurrency,
        models: model.distinctModels,
        cache: `${(model.cacheHitRatio * 100).toFixed(1)}%`,
      }),
      subRoleTitles: earnedRoles
        .filter((r) => r.id !== activeRole.id)
        .map((r) => t(getRoleI18nKeys(r.id).titleKey)),
      receiptDept: t(model.receiptDeptKey),
      receiptPunchline: t(model.receiptStampKey, {
        peak: model.peakConcurrency,
        models: model.distinctModels,
      }),
      language: i18n.language,
    };
  }, [
    customTitle,
    i18n.language,
    identityRoleOverride,
    includeDates,
    includeMemoryNote,
    includeModels,
    includePricing,
    includeSignature,
    includeTokens,
    keycapMaterial,
    memoryNote,
    model,
    t,
  ]);

  const handleCancelReel = useCallback(() => {
    reelAbortRef.current?.abort();
    reelAbortRef.current = null;
    setReelRecording(false);
    setReelProgress(0);
    setReelMessage(null);
  }, []);

  const handleReelEpochChange = useCallback(
    (epochMs: number | null) => {
      if (epochMs !== null && !isPaused && audioMode !== 'mute') {
        scoreRef.current?.unlockAndStart('after_enter');
      }
      scoreRef.current?.setReelPreview(epochMs);
    },
    [audioMode, isPaused]
  );

  const getReelTimeSec = useCallback((nowMs: number, epochMs: number) => {
    return (
      scoreRef.current?.reelTime(nowMs, epochMs) ??
      Math.max(0, (nowMs - epochMs) / 1000) % 8
    );
  }, []);

  const handleRecordReel = useCallback(
    async (
      previewCanvas: HTMLCanvasElement | null,
      iconMap: Map<string, HTMLImageElement>
    ) => {
      if (!model || !shareOptions) return;
      if (reelRecording) {
        reelAbortRef.current?.abort();
        reelAbortRef.current = null;
        setReelRecording(false);
        setReelProgress(0);
        setReelMessage(t('wrapped_story.reel_cancelled'));
        return;
      }

      const controller = new AbortController();
      reelAbortRef.current = controller;
      setReelRecording(true);
      setReelProgress(0);
      setReelMessage(null);

      // Pause stage score during reel export so soundtrack doesn't double-play
      const wasPlaying = !isPaused;
      if (wasPlaying) {
        scoreRef.current?.pause();
      }

      try {
        const res = await recordHighlightReelVideo({
          model,
          opts: shareOptions,
          previewCanvas,
          iconMap,
          mutePlayback: audioMode !== 'full',
          signal: controller.signal,
          onProgress: (p) => setReelProgress(p),
        });
        const suffix =
          includeTokens || includeModels || includeDates || includePricing || includeMemoryNote
            ? 'custom'
            : 'public';
        const filename = `cpamp-${model.year}-highlight-8s-${suffix}.${res.extension}`;
        triggerBlobDownload(res.blob, filename);
        setReelMessage(
          t('wrapped_story.reel_done', {
            format: res.extension.toUpperCase(),
            kb: Math.max(1, Math.round(res.blob.size / 1024)),
          })
        );
      } catch (err) {
        const code = err instanceof Error ? err.message : '';
        if (code === 'reel_aborted') {
          setReelMessage(t('wrapped_story.reel_cancelled'));
        } else {
          setReelMessage(t('wrapped_story.reel_unsupported'));
        }
      } finally {
        reelAbortRef.current = null;
        setReelRecording(false);
        if (wasPlaying && !document.hidden) {
          scoreRef.current?.resume();
        }
      }
    },
    [
      audioMode,
      includeDates,
      includeMemoryNote,
      includeModels,
      includePricing,
      includeTokens,
      isPaused,
      model,
      reelRecording,
      shareOptions,
      t,
    ]
  );

  const handleBackToReport = useCallback(() => {
    const qs = searchParams.toString();
    navigate(qs ? `/annual-review?${qs}` : '/annual-review');
  }, [navigate, searchParams]);

  const handleYearChange = useCallback(
    (nextYear: number) => {
      resetInteractiveForScope();
      const next = new URLSearchParams(searchParams);
      next.set('year', String(nextYear));
      setSearchParams(next, { replace: true });
    },
    [resetInteractiveForScope, searchParams, setSearchParams]
  );

  // Orbit drag handlers for Act 00 & Act 07 keycap inspection
  const onStagePointerDown = useCallback((e: React.PointerEvent) => {
    dragRef.current = { active: true, x: e.clientX, y: e.clientY };
  }, []);
  const onStagePointerMove = useCallback((e: React.PointerEvent) => {
    if (!dragRef.current.active) return;
    const dx = e.clientX - dragRef.current.x;
    const dy = e.clientY - dragRef.current.y;
    dragRef.current = { active: true, x: e.clientX, y: e.clientY };
    setOrbitAngles((prev) => ({
      yaw: prev.yaw + dx * 0.009,
      pitch: Math.max(-0.55, Math.min(0.65, prev.pitch + dy * 0.007)),
    }));
  }, []);
  const onStagePointerUp = useCallback(() => {
    dragRef.current.active = false;
  }, []);

  const onStageTouchStart = useCallback((e: React.TouchEvent) => {
    if (finaleLightboxOpen || currentScene === 'identity' || e.touches.length !== 1) return;
    const touch = e.touches[0];
    touchSwipeRef.current = { x: touch.clientX, y: touch.clientY };
  }, [currentScene, finaleLightboxOpen]);

  const onStageTouchEnd = useCallback((e: React.TouchEvent) => {
    const start = touchSwipeRef.current;
    touchSwipeRef.current = null;
    if (!start || finaleLightboxOpen || e.changedTouches.length !== 1) return;
    const touch = e.changedTouches[0];
    const dx = touch.clientX - start.x;
    const dy = touch.clientY - start.y;
    if (Math.abs(dx) >= 56 && Math.abs(dx) > Math.abs(dy) * 1.4) {
      if (dx < 0) goToScene(sceneIndex + 1);
      else goToScene(sceneIndex - 1);
    }
  }, [finaleLightboxOpen, goToScene, sceneIndex]);

  // Derived Act 02 lens metric + live real-proportion attribution sentence
  // Peak 3-hour circadian band for Act 07 8-track ring explanation
  const peakCircadianBand = useMemo(() => {
    if (!model || model.signatureSlots.length === 0) return null;
    const top = [...model.signatureSlots].sort((a, b) => b.intensity - a.intensity)[0];
    if (!top || top.intensity <= 0) return null;
    const startH = String(top.bucket * 3).padStart(2, '0');
    const endH = String(top.bucket * 3 + 3).padStart(2, '0');
    return { bucket: top.bucket, label: `${startH}:00–${endH}:00` };
  }, [model]);

  const availableYears = snapshot?.summary?.available_years?.length
    ? snapshot.summary.available_years
    : [year];

  const primaryRoleKeys = model ? getRoleI18nKeys(model.primaryRole.id) : null;

  return (
    <div
      className={styles.concertRoot}
      data-story-scene={currentScene}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      onPointerDown={
        currentScene === 'identity' || currentScene === 'overture' || currentScene === 'polyphony'
          ? onStagePointerDown
          : undefined
      }
      onPointerMove={
        currentScene === 'identity' || currentScene === 'overture' || currentScene === 'polyphony'
          ? onStagePointerMove
          : undefined
      }
      onPointerUp={onStagePointerUp}
      onPointerCancel={onStagePointerUp}
      onTouchStart={onStageTouchStart}
      onTouchEnd={onStageTouchEnd}
    >
      {/* Unified Single-Stage 3D Three.js World (with automatic Canvas2D fallback) */}
      {model && (
        <AfterEnterStage
          model={model}
          scene={currentScene}
          keycapPress={keycapPress}
          scaleLens={scaleLens}
          scalePreviewLens={scalePreviewLens}
          scaleRingHitRef={scaleRingHitRef}
          firstLightExitStartedAt={firstLightExitStartedAt}
          firstLightPeakRef={firstLightPeakRef}
          guessedModel={guessedModel}
          guessHoverModel={guessHoverModel}
          guessFocusModel={soloModelName ?? model.topModel?.name ?? null}
          guessHitRef={guessHitRef}
          guessArenaRef={guessArenaRef}
          guessTetherRef={guessTetherRef}
          soloModelName={soloModelName}
          soloPulseNonce={soloPulseNonce}
          guessEnsembleNonce={guessEnsembleNonce}
          selectedDayHour={selectedDayHour}
          hoveredDayHour={hoveredDayHour}
          sundialPulseNonce={sundialPulseNonce}
          sundialArenaRef={sundialArenaRef}
          sundialHitRef={sundialHitRef}
          sundialAnchorRef={sundialAnchorRef}
          receiptPricingRevealed={showReceiptPricing}
          identityArenaRef={identityArenaRef}
          identityRole={identityRoleOverride ?? model.primaryRole.id}
          identityHovered={identityHovered}
          identityTetherRef={identityTetherRef}
          highlightedCircadianBand={highlightedCircadianBand}
          signaturePlayNonce={signaturePlayNonce}
          sampleAudioEnergy={sampleAudioEnergy}
          climaxBloomed={climaxBloomed}
          climaxEntryNonce={climaxEntryNonce}
          polyphonyHoverModel={polyphonyHoverModel}
          slowMo={slowMo}
          keycapMaterial={keycapMaterial}
          orbitAngles={orbitAngles}
          reducedMotion={reducedMotion}
          suspended={finaleLightboxOpen || (currentScene === 'after_enter' && finaleReelActive)}
          onFirstFrameReady={handleStageFirstFrame}
          className={`${styles.stageCanvas} ${
            stageReady ? styles.stageCanvasReady : ''
          } ${
            currentScene === 'identity' ? styles.stageCanvasInteractive : ''
          }`}
        />
      )}
      <div className={styles.stageScrim} aria-hidden="true" />
      <div className={styles.grainLayer} aria-hidden="true" />

      {/* Top Cinema Progress & Quiet Controls (progress track height reserved during loading to keep stage center 0px-locked) */}
      <header className={styles.topBar}>
        {(loading || (model && model.hasData)) && (
          <nav
            className={styles.progressTrack}
            data-chrome-hidden={loading && !model ? 'true' : 'false'}
            aria-label={t('wrapped_story.progress_aria')}
            aria-hidden={loading && !model ? true : undefined}
          >
            {AFTER_ENTER_SCENES.map((sc) => {
              const state =
                sc.index < sceneIndex ? 'done' : sc.index === sceneIndex ? 'active' : 'upcoming';
              return (
                <button
                  key={sc.id}
                  type="button"
                  className={styles.progressSeg}
                  data-state={state}
                  tabIndex={loading && !model ? -1 : undefined}
                  aria-label={`${String(sc.index).padStart(2, '0')} · ${t(sc.titleKey)}`}
                  aria-current={state === 'active' ? 'step' : undefined}
                  onClick={() => goToScene(sc.index)}
                />
              );
            })}
          </nav>
        )}

        <div className={styles.topControls}>
          <div className={styles.topLeft}>
            <button type="button" className={styles.quietBtn} onClick={() => navigate(-1)}>
              ← {t('wrapped_story.back')}
            </button>
            <span className={styles.scopeTitle}>
              {year} · {model?.isInstanceScope ? t('wrapped_story.scope_instance') : model?.scopeLabel || t('wrapped_story.scope_instance')}
            </span>
          </div>

          <div className={styles.topRight}>
            {model && model.hasData && (
              <>
                <button
                  type="button"
                  className={styles.audioChip}
                  data-active={audioMode !== 'mute' ? 'true' : 'false'}
                  onClick={cycleAudioMode}
                >
                  {audioMode === 'full'
                    ? t('wrapped_story.audio_full')
                    : audioMode === 'sfx'
                      ? t('wrapped_story.audio_sfx')
                      : t('wrapped_story.audio_mute')}
                </button>
                {sceneIndex > 0 && sceneIndex < AFTER_ENTER_SCENES.length - 1 && (
                  <button type="button" className={styles.quietBtn} onClick={togglePause}>
                    {isPaused ? t('wrapped_story.resume') : t('wrapped_story.pause')}
                  </button>
                )}
                <button
                  type="button"
                  className={styles.quietBtn}
                  onClick={() => setAutoPlay((v) => !v)}
                >
                  {autoPlay ? t('wrapped_story.mode_auto') : t('wrapped_story.mode_manual')}
                </button>
              </>
            )}
            <button type="button" className={styles.quietBtn} onClick={handleBackToReport}>
              {t('wrapped_story.open_report')}
            </button>
          </div>
        </div>
      </header>

      {/* Error / Empty States (Loading lives inside the unified Act 00 Overture stage below for 0px anchor continuity) */}

      {!loading && error && (
        <main className={styles.centerState} role="alert">
          <span className={styles.kicker}>AFTER ENTER</span>
          <h1 className={styles.heroStatement}>{t('wrapped_story.error_title')}</h1>
          <p className={styles.subStatement}>{error}</p>
          <div className={styles.finaleDock}>
            <button type="button" className={styles.enterPrimaryBtn} onClick={refresh}>
              {t('wrapped_story.retry')}
            </button>
            <button type="button" className={styles.ghostBtn} onClick={handleBackToReport}>
              {t('wrapped_story.open_report')}
            </button>
          </div>
        </main>
      )}

      {!loading && !error && model && !model.hasData && (
        <main className={styles.centerState}>
          <span className={styles.kicker}>AFTER ENTER · {year}</span>
          <h1 className={styles.heroStatement}>{t('wrapped_story.empty_title')}</h1>
          <p className={styles.subStatement}>{t('wrapped_story.empty_desc', { year })}</p>
          <div className={styles.scopeBar}>
            <select
              className={styles.scopeSelect}
              value={year}
              aria-label={t('wrapped_story.select_year')}
              onChange={(e) => handleYearChange(Number(e.target.value))}
            >
              {availableYears.map((y) => (
                <option key={y} value={y}>
                  {y}
                </option>
              ))}
            </select>
            <button type="button" className={styles.ghostBtn} onClick={handleBackToReport}>
              {t('wrapped_story.open_report')}
            </button>
          </div>
        </main>
      )}

      {/* MAIN 9-ACT PERFORMANCE STAGE (mounted continuously across Loading -> Act 00 so the hex core stays 0px-locked) */}
      {((loading && !model) || (model && model.hasData)) && (
        <main
          ref={stageOverlayRef}
          className={styles.stageOverlay}
          data-lightbox-open={finaleLightboxOpen ? 'true' : undefined}
        >
          {/* ACT 00 · OVERTURE — Seamless Pre-Ignition Loading Compass -> Zero-Gravity Constellation */}
          {((loading && !model) || currentScene === 'overture') && (
            <OvertureCastScene
              model={model}
              year={year}
              loading={loading && !model}
              stageReady={stageReady}
              revealedFromLoading={revealedFromLoading}
              isLaunching={keycapPress > 0}
              reducedMotion={reducedMotion}
              onStart={handleStartConcert}
            />
          )}

          {/* ACT 01 · FIRST LIGHT (60fps Full-Bleed Liquid Aurora Silk & Magnetic Stardust) */}
          {model && model.hasData && currentScene === 'first_light' && (
            <FirstLightStageScene
              model={model}
              replayNonce={firstLightReplayNonce}
              reducedMotion={reducedMotion}
              exiting={firstLightExitStartedAt !== null}
              handoffPeakRef={firstLightPeakRef}
              onInteractingChange={setIsFirstLightInteracting}
            />
          )}

          {/* ACT 02 · MONUMENTAL SCALE (interactive silk-light attribution ring) */}
          {model && model.hasData && currentScene === 'scale' && (
            <ContextScaleScene
              model={model}
              scaleLens={scaleLens}
              previewLens={scalePreviewLens}
              hitTestRing={(x, y) => scaleRingHitRef.current?.(x, y) ?? null}
              reducedMotion={reducedMotion}
              onSelectLens={(nextLens) => {
                setScaleLens(nextLens);
                setIsPaused(true);
                scoreRef.current?.playKeycapUp();
              }}
              onPreviewLensChange={setScalePreviewLens}
            />
          )}

          {/* ACT 03 · GUESS THE LEAD (Scheme B: 3D Tilted Concentric Orbital Resonance Tuner) */}
          {model && model.hasData && currentScene === 'guess_lead' && (
            <GuessLeadStageScene
              model={model}
              guessedModel={guessedModel}
              hoveredModel={guessHoverModel}
              soloModelName={soloModelName}
              reducedMotion={reducedMotion}
              arenaRef={guessArenaRef}
              tetherRef={guessTetherRef}
              hitTestOrb={(x, y) => guessHitRef.current?.(x, y) ?? null}
              onHoverModel={(nextName) => {
                setGuessHoverModel(nextName);
                if (!nextName) {
                  lastHoverAuditionRef.current.name = null;
                  return;
                }
                const nowMs = performance.now();
                if (
                  lastHoverAuditionRef.current.name !== nextName &&
                  nowMs - lastHoverAuditionRef.current.at > 180
                ) {
                  const cand = model.ticketCandidates.find((c) => c.model.name === nextName);
                  if (cand) {
                    lastHoverAuditionRef.current = { name: nextName, at: nowMs };
                    scoreRef.current?.playModelHoverHint(cand.instrumentIndex);
                  }
                }
              }}
              onInteractCandidate={(modelName, instrumentIndex) => {
                if (!guessedModel && model.guessMode !== 'solo') {
                  setGuessedModel(modelName);
                  setSoloModelName(model.topModel?.name ?? modelName);
                  scoreRef.current?.playTicketPunch();
                } else {
                  setSoloModelName(modelName);
                  setSoloPulseNonce((n) => n + 1);
                  scoreRef.current?.playModelSolo(instrumentIndex);
                }
              }}
              onPlayEnsemble={() => {
                setSoloModelName(model.topModel?.name ?? null);
                setGuessEnsembleNonce((n) => n + 1);
                const ordered = [...model.ticketCandidates]
                  .slice(0, 3)
                  .sort((a, b) =>
                    a.isWinner !== b.isWinner ? (a.isWinner ? -1 : 1) : b.model.share_pct - a.model.share_pct
                  )
                  .map((c) => c.instrumentIndex);
                scoreRef.current?.playModelEnsemble(ordered);
              }}
            />
          )}

          {/* ACT 04 · REMEMBER THE DAY — Scheme A: 3D 24-Hour Silk Sundial */}
          {model && model.hasData && currentScene === 'remember_day' && (
            <PeakDayStageScene
              model={model}
              selectedHour={selectedDayHour}
              hoveredHour={hoveredDayHour}
              memoryNote={memoryNote}
              showMemoryInput={showMemoryInput}
              arenaRef={sundialArenaRef}
              anchorRef={sundialAnchorRef}
              hitTestSundial={(x, y) => sundialHitRef.current?.(x, y) ?? null}
              onHoverHour={(hour) => {
                setHoveredDayHour(hour);
                if (hour !== null) {
                  const now = performance.now();
                  if (
                    lastSundialChimeRef.current.hour !== hour &&
                    now - lastSundialChimeRef.current.at > 140
                  ) {
                    lastSundialChimeRef.current = { hour, at: now };
                    scoreRef.current?.playModelHoverHint(hour % 3);
                  }
                } else {
                  lastSundialChimeRef.current.hour = null;
                }
              }}
              onSelectHour={(hour) => {
                setUserSelectedDayHour(hour);
                setSundialPulseNonce((n) => n + 1);
                scoreRef.current?.playKeycapUp();
              }}
              onChangeMemoryNote={setMemoryNote}
              onToggleMemoryInput={setShowMemoryInput}
            />
          )}

          {/* ACT 05 · POLYPHONY CLIMAX — 3-Stage Obsidian Silk Singularity Supernova */}
          {model && model.hasData && currentScene === 'polyphony' && (
            <EnsemblePolyphonyScene
              model={model}
              climaxBloomed={climaxBloomed}
              climaxEntryNonce={climaxEntryNonce}
              slowMo={slowMo}
              reducedMotion={reducedMotion}
              hoveredModel={polyphonyHoverModel}
              onHoverModel={(name) => {
                setPolyphonyHoverModel(name);
                if (name) {
                  scoreRef.current?.playModelHoverHint(0);
                }
              }}
              onReplaySlow={() => {
                setSlowMo(true);
                const nextNonce = climaxNonceRef.current + 1;
                climaxNonceRef.current = nextNonce;
                climaxBloomedNonceRef.current = -1;
                setClimaxEntryNonce(nextNonce);
                if (replayTimerRef.current !== null) window.clearTimeout(replayTimerRef.current);
                replayTimerRef.current = window.setTimeout(() => {
                  replayTimerRef.current = null;
                  if (climaxBloomedNonceRef.current === nextNonce) return;
                  climaxBloomedNonceRef.current = nextNonce;
                  setBloomedNonce(nextNonce);
                  scoreRef.current?.triggerClimaxDropNow();
                }, 2600);
              }}
              onNormalSpeed={() => setSlowMo(false)}
            />
          )}

          {/* ACT 06 · OBSIDIAN OPTICAL LEDGER */}
          {model && model.hasData && currentScene === 'receipt' && (
            <ObsidianLedgerScene
              model={model}
              primaryRoleTitle={primaryRoleKeys ? t(primaryRoleKeys.titleKey) : ''}
              showPricing={showReceiptPricing}
              torn={receiptTorn}
              reducedMotion={reducedMotion}
              onTogglePricing={() => {
                setShowReceiptPricing((prev) => !prev);
                scoreRef.current?.playPrinterTick();
              }}
              onTearAndSave={() => {
                setReceiptTorn(true);
                scoreRef.current?.playPaperTear();
                goToScene(AFTER_ENTER_SCENES.length - 1);
              }}
            />
          )}

          {/* ACT 07 · SILK-WOVEN CREST & IDENTITY DOSSIER */}
          {model && model.hasData && currentScene === 'identity' && primaryRoleKeys && (
            <IdentityStageScene
              model={model}
              material={keycapMaterial}
              activeRoleId={identityRoleOverride ?? model.primaryRole.id}
              customTitle={customTitle}
              peakCircadianBand={peakCircadianBand}
              highlightedBand={highlightedCircadianBand}
              arenaRef={identityArenaRef}
              tetherRef={identityTetherRef}
              reducedMotion={reducedMotion}
              onSelectRole={(roleId) => {
                setIdentityRoleOverride(roleId);
                setSignaturePlayNonce((n) => n + 1);
                scoreRef.current?.playLaserEtch();
              }}
              onHoverCrest={setIdentityHovered}
              onSelectMaterial={(mat) => {
                setKeycapMaterial(mat);
                scoreRef.current?.playLaserEtch();
              }}
              onChangeCustomTitle={setCustomTitle}
              onHighlightBand={setHighlightedCircadianBand}
              onPlaySignature={() => {
                setSignaturePlayNonce((n) => n + 1);
                scoreRef.current?.playPersonalSignatureNow();
              }}
            />
          )}

          {/* ACT 08 · AFTER ENTER FINALE — WYSIWYG OBSIDIAN SHARE PASS WORKBENCH */}
          {model && model.hasData && currentScene === 'after_enter' && shareOptions && (
            <FinaleShareStageScene
              model={model}
              shareOptions={shareOptions}
              selectedRoleId={identityRoleOverride ?? model.primaryRole.id}
              keycapMaterial={keycapMaterial}
              reducedMotion={reducedMotion}
              paused={isPaused}
              arrivedFromIdentity={finaleFromIdentity}
              includeTokens={includeTokens}
              includeModels={includeModels}
              includePricing={includePricing}
              includeDates={includeDates}
              includeSignature={includeSignature}
              includeMemoryNote={includeMemoryNote}
              hasMemoryNote={Boolean(memoryNote.trim())}
              reelSupported={reelSupported}
              reelRecording={reelRecording}
              reelProgress={reelProgress}
              reelMessage={reelMessage}
              onSelectRole={(roleId) => {
                setIdentityRoleOverride(roleId === model.primaryRole.id ? null : roleId);
                scoreRef.current?.playLaserEtch();
              }}
              onSelectMaterial={(mat) => {
                setKeycapMaterial(mat);
                scoreRef.current?.playLaserEtch();
              }}
              onToggleTokens={() => setIncludeTokens((v) => !v)}
              onToggleModels={() => setIncludeModels((v) => !v)}
              onTogglePricing={() => setIncludePricing((v) => !v)}
              onToggleDates={() => setIncludeDates((v) => !v)}
              onToggleSignature={() => setIncludeSignature((v) => !v)}
              onToggleMemoryNote={() => setIncludeMemoryNote((v) => !v)}
              onRecordReel={(canvas, iconMap) => void handleRecordReel(canvas, iconMap)}
              onCancelReel={handleCancelReel}
              onLightboxChange={setFinaleLightboxOpen}
              onReelActiveChange={setFinaleReelActive}
              onReelEpochChange={handleReelEpochChange}
              getReelTimeSec={getReelTimeSec}
              onReplay={() => {
                handleCancelReel();
                setGuessedModel(null);
                setIdentityRoleOverride(null);
                setBloomedNonce(-1);
                goToScene(0);
              }}
            />
          )}
        </main>
      )}

      {/* Bottom Transport Rail (height reserved during loading so Act 00 hex core stays 0px-locked) */}
      {(loading || (model && model.hasData)) && (
        <footer
          className={styles.bottomBar}
          data-chrome-hidden={loading && !model ? 'true' : 'false'}
          aria-hidden={loading && !model ? true : undefined}
        >
          <button
            type="button"
            className={styles.quietBtn}
            tabIndex={loading && !model ? -1 : undefined}
            disabled={(loading && !model) || sceneIndex === 0}
            onClick={() => goToScene(sceneIndex - 1)}
          >
            ← {t('wrapped_story.prev_act')}
          </button>

          <span className={styles.stepCounter}>
            {String(sceneIndex).padStart(2, '0')} / {String(AFTER_ENTER_SCENES.length - 1).padStart(2, '0')}
          </span>

          <div className={styles.topRight}>
            {sceneIndex < AFTER_ENTER_SCENES.length - 1 && (
              <button
                type="button"
                className={styles.quietBtn}
                tabIndex={loading && !model ? -1 : undefined}
                disabled={loading && !model}
                onClick={() => goToScene(sceneIndex + 1)}
              >
                {t('wrapped_story.next_act')} →
              </button>
            )}
          </div>
        </footer>
      )}

    </div>
  );
}
