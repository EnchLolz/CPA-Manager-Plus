import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { AppFooter } from '@/components/common/AppFooter';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useRequestMonitoringAvailability } from '@/hooks/useRequestMonitoringAvailability';
import type { AnalyticsWrappedMode } from '@/services/api/usageService';
import type { SharePosterTheme } from '@/shared/sharing/types';
import { useThemeStore, useVisualEffectsStore } from '@/stores';
import { AstrolabeAct } from './components/AstrolabeAct';
import { AtelierAct } from './components/AtelierAct';
import { CacheLeverageAct } from './components/CacheLeverageAct';
import { ChapterRail } from './components/ChapterRail';
import { DynastiesAct } from './components/DynastiesAct';
import { FlightRecorderAct } from './components/FlightRecorderAct';
import { MonographCover } from './components/MonographCover';
import { MonographHeader } from './components/MonographHeader';
import { TopographyAct } from './components/TopographyAct';
import { useDampedChapterPager } from './hooks/useDampedChapterPager';
import { resolveBrowserTimeZone, useWrappedData } from './hooks/useWrappedData';
import { evaluateWrappedHonors } from './model/honors';
import { resolveWrappedPalette } from './model/palette';
import { MONOGRAPH_CHAPTERS, type MonographChapterId } from './model/scenes';
import styles from './WrappedPage.module.scss';
function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
      : false
  );

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const media = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = (event: MediaQueryListEvent) => setReduced(event.matches);
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  return reduced;
}

export function WrappedPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const [initialOriginFrom] = useState<string | undefined>(
    () => (location.state as { from?: string } | null)?.from
  );
  const [searchParams, setSearchParams] = useSearchParams();
  const resolvedAppTheme = useThemeStore((state) => state.resolvedTheme);
  const visualEffectsMode = useVisualEffectsStore((state) => state.mode);
  const prefersReducedMotion = usePrefersReducedMotion();
  const { available: canOpenAnalytics } = useRequestMonitoringAvailability();

  const currentYear = new Date().getFullYear();
  const initialMode: AnalyticsWrappedMode =
    searchParams.get('mode') === 'trailing_365d' ? 'trailing_365d' : 'calendar_year';
  const parsedYear = Number.parseInt(searchParams.get('year') ?? '', 10);
  const initialYear =
    Number.isFinite(parsedYear) && parsedYear >= 2020 && parsedYear <= currentYear + 1
      ? parsedYear
      : currentYear;
  const initialScopeKey = searchParams.get('key') ?? '';

  const [mode, setMode] = useState<AnalyticsWrappedMode>(initialMode);
  const [year, setYear] = useState<number>(initialYear);
  const [scopeKind, setScopeKind] = useState<'instance' | 'api_key'>(
    initialScopeKey ? 'api_key' : 'instance'
  );
  const [apiKeyHash, setApiKeyHash] = useState<string>(initialScopeKey);
  const [pageTheme, setPageTheme] = useState<SharePosterTheme>(
    resolvedAppTheme === 'light' ? 'light' : 'dark'
  );
  const [selectedHonorId, setSelectedHonorId] = useState<string>('');

  const timezone = useMemo(() => resolveBrowserTimeZone(), []);
  const reducedMotion = prefersReducedMotion || visualEffectsMode === 'reduced';
  const reducedEffects = visualEffectsMode === 'reduced';

  const {
    summary,
    highlights,
    summaryLoading,
    summaryRefreshing,
    summaryTransitioning,
    highlightsLoading,
    summaryError,
    highlightsError,
    apiKeyAliases,
    selectedApiKeyHash,
    refresh,
    refreshHighlights,
  } = useWrappedData({
    mode,
    year,
    timezone,
    scopeKind,
    apiKeyHash,
  });

  useHeaderRefresh(refresh);

  const availableYears = useMemo(() => {
    const years = new Set<number>(summary?.available_years ?? []);
    years.add(year);
    years.add(currentYear);
    return Array.from(years).sort((a, b) => b - a);
  }, [currentYear, summary?.available_years, year]);

  const palette = useMemo(() => resolveWrappedPalette(pageTheme), [pageTheme]);

  const honors = useMemo(() => {
    if (!summary) return [];
    return evaluateWrappedHonors(summary, highlights);
  }, [highlights, summary]);

  // Keep user's selected honor pinned by stable honor.id across Phase 2 highlight updates.
  const effectiveHonorId = useMemo(() => {
    if (honors.length === 0) return '';
    if (selectedHonorId && honors.some((h) => h.id === selectedHonorId)) {
      return selectedHonorId;
    }
    return honors[0].id;
  }, [honors, selectedHonorId]);

  const syncSearchParams = useCallback(
    (nextMode: AnalyticsWrappedMode, nextYear: number, nextKey: string) => {
      const next = new URLSearchParams();
      if (nextMode === 'trailing_365d') {
        next.set('mode', 'trailing_365d');
      } else {
        next.set('year', String(nextYear));
      }
      if (nextKey) {
        next.set('key', nextKey);
      }
      setSearchParams(next, { replace: true, state: location.state });
    },
    [location.state, setSearchParams]
  );

  const handleRangeChange = useCallback(
    (nextMode: AnalyticsWrappedMode, nextYear: number) => {
      setMode(nextMode);
      setYear(nextYear);
      syncSearchParams(nextMode, nextYear, scopeKind === 'api_key' ? apiKeyHash : '');
    },
    [apiKeyHash, scopeKind, syncSearchParams]
  );

  const handleScopeChange = useCallback(
    (nextScopeKind: 'instance' | 'api_key', nextKeyHash: string) => {
      setScopeKind(nextScopeKind);
      setApiKeyHash(nextKeyHash);
      syncSearchParams(mode, year, nextScopeKind === 'api_key' ? nextKeyHash : '');
    },
    [mode, syncSearchParams, year]
  );

  const resolvedBackTarget = useMemo(() => {
    const from = (location.state as { from?: string } | null)?.from ?? initialOriginFrom;
    if (from === '/dashboard' || from === '/usage-analytics') {
      return from;
    }
    return canOpenAnalytics ? '/usage-analytics' : '/dashboard';
  }, [canOpenAnalytics, initialOriginFrom, location.state]);

  const backLabel =
    resolvedBackTarget === '/dashboard'
      ? t('nav.dashboard')
      : t('wrapped.back_to_analytics');

  const handleBack = useCallback(() => {
    navigate(resolvedBackTarget);
  }, [navigate, resolvedBackTarget]);

  const hasUsage = Boolean(summary && summary.totals.requests > 0);
  const { scrollToChapter } = useDampedChapterPager({
    enabled: hasUsage,
    reducedMotion,
  });
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const sections = Array.from(document.querySelectorAll<HTMLElement>('section[id^="act-"]'));
    if (sections.length === 0) return;
    if (reducedMotion || typeof IntersectionObserver === 'undefined') {
      sections.forEach((sec) => sec.setAttribute('data-revealed', 'true'));
      return;
    }
    sections.forEach((sec) => {
      if (sec.id === 'act-cover') {
        sec.setAttribute('data-revealed', 'true');
      } else if (!sec.getAttribute('data-revealed')) {
        const rect = sec.getBoundingClientRect();
        if (rect.top < window.innerHeight * 0.96) {
          sec.setAttribute('data-revealed', 'true');
        } else {
          sec.setAttribute('data-revealed', 'false');
        }
      }
    });
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            entry.target.setAttribute('data-revealed', 'true');
            observer.unobserve(entry.target);
          }
        }
      },
      { rootMargin: '0px 0px -6% 0px', threshold: 0.04 }
    );
    sections.forEach((sec) => {
      if (sec.getAttribute('data-revealed') !== 'true') {
        observer.observe(sec);
      }
    });
    return () => observer.disconnect();
  }, [reducedMotion, summary]);
  const yearLabel = mode === 'trailing_365d' ? '365D' : String(year);
  const isBusy = summaryLoading || summaryRefreshing || summaryTransitioning;

  const renderNextChapterCue = (nextId: MonographChapterId) => {
    const next = MONOGRAPH_CHAPTERS.find((ch) => ch.id === nextId);
    if (!next) return null;
    const label = `${next.code} · ${t(next.labelKey)}`;
    return (
      <div className={styles.chapterNextWrap}>
        <button
          type="button"
          className={styles.chapterNextCue}
          onClick={() => scrollToChapter(next.id)}
          aria-label={label}
        >
          <span className={styles.chapterNextCode}>{next.code}</span>
          <span>{t(next.labelKey)}</span>
          <span className={styles.chapterNextArrow} aria-hidden="true">
            ↓
          </span>
        </button>
      </div>
    );
  };
  return (
    <div
      className={styles.monographRoot}
      data-wrapped-theme={pageTheme}
      data-reduced-effects={reducedEffects ? 'true' : 'false'}
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
    >
      <div className={styles.auroraStage} aria-hidden="true">
        <div className={styles.auroraOrbA} />
        <div className={styles.auroraOrbB} />
        <div className={styles.auroraOrbC} />
      </div>
      <div className={styles.bgGrid} aria-hidden="true" />
      <MonographHeader
        yearLabel={yearLabel}
        mode={mode}
        year={year}
        availableYears={availableYears}
        fallbackScopeLabel={
          summary?.snapshot.scope_kind === 'api_key' ? summary.snapshot.scope_label : undefined
        }
        scopeKind={scopeKind}
        selectedApiKeyHash={selectedApiKeyHash}
        apiKeyAliases={apiKeyAliases}
        theme={pageTheme}
        isBusy={isBusy}
        hasSummary={hasUsage}
        reducedMotion={reducedMotion}
        backLabel={backLabel}
        onBack={handleBack}
        onRangeChange={handleRangeChange}
        onScopeChange={handleScopeChange}
        onToggleTheme={() => setPageTheme((prev) => (prev === 'dark' ? 'light' : 'dark'))}
        onRefresh={refresh}
        onOpenStory={() => {
          const qs = searchParams.toString();
          navigate(qs ? `/annual-story?${qs}` : '/annual-story', {
            state: { from: qs ? `/annual-review?${qs}` : '/annual-review' },
          });
        }}
        onJumpToAtelier={() => scrollToChapter('act-atelier')}
      />

      {hasUsage ? (
        <ChapterRail onSelectChapter={scrollToChapter} reducedMotion={reducedMotion} />
      ) : null}
      <main className={styles.mainStage}>
        {summaryError && summary ? (
          <div className={styles.inlineBanner} role="alert">
            <span>{t('wrapped.refresh_failed_keep_snapshot', { error: summaryError })}</span>
            <button type="button" className={styles.ctrlBtn} onClick={refresh}>
              {t('common.retry')}
            </button>
          </div>
        ) : null}

        {summaryLoading ? (
          <div className={styles.stateStage} role="status" aria-live="polite">
            <div className={styles.skeletonCard}>
              <div className={styles.skeletonBar} style={{ width: '28%' }} />
              <div className={styles.skeletonHero} />
              <div className={styles.skeletonBar} style={{ width: '64%' }} />
              <div className={styles.skeletonGrid}>
                <div className={styles.skeletonCell} />
                <div className={styles.skeletonCell} />
                <div className={styles.skeletonCell} />
                <div className={styles.skeletonCell} />
              </div>
              <div className={styles.coverCoverageNote}>{t('wrapped.loading_snapshot')}</div>
            </div>
          </div>
        ) : summaryError && !summary ? (
          <div className={styles.stateStage}>
            <EmptyState
              variant="canvas"
              title={t('wrapped.load_error_title')}
              description={summaryError}
              action={
                <Button type="button" variant="primary" size="sm" onClick={refresh}>
                  {t('common.retry')}
                </Button>
              }
            />
          </div>
        ) : !summary || !hasUsage ? (
          <div className={styles.stateStage}>
            <EmptyState
              variant="canvas"
              title={t('wrapped.empty_title')}
              description={t('wrapped.empty_desc')}
              action={
                <Button type="button" variant="secondary" size="sm" onClick={handleBack}>
                  {backLabel}
                </Button>
              }
            />
          </div>
        ) : (
          <>
            <MonographCover
              summary={summary}
              palette={palette}
              theme={pageTheme}
              reducedMotion={reducedMotion}
              onBeginReading={() => scrollToChapter('act-topo')}
            />

            <TopographyAct
              summary={summary}
              palette={palette}
              reducedMotion={reducedMotion}
              nextCue={renderNextChapterCue('act-astrolabe')}
            />

            <AstrolabeAct
              summary={summary}
              palette={palette}
              reducedMotion={reducedMotion}
              nextCue={renderNextChapterCue('act-dynasties')}
            />

            <DynastiesAct
              summary={summary}
              palette={palette}
              reducedMotion={reducedMotion}
              nextCue={renderNextChapterCue('act-leverage')}
            />

            <CacheLeverageAct
              summary={summary}
              palette={palette}
              reducedMotion={reducedMotion}
              nextCue={renderNextChapterCue('act-recorder')}
            />

            <FlightRecorderAct
              summary={summary}
              highlights={highlights}
              highlightsLoading={highlightsLoading}
              highlightsError={highlightsError}
              reducedMotion={reducedMotion}
              onRetryHighlights={refreshHighlights}
              nextCue={renderNextChapterCue('act-atelier')}
            />
            <AtelierAct
              summary={summary}
              highlights={highlights}
              highlightsLoading={highlightsLoading}
              honors={honors}
              selectedHonorId={effectiveHonorId}
              pageTheme={pageTheme}
              reducedMotion={reducedMotion}
              onSelectHonor={setSelectedHonorId}
            />
          </>
        )}
      </main>

      <div className={styles.footerSlot}>
        <AppFooter />
      </div>
    </div>
  );
}

export default WrappedPage;
