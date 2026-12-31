import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import {
  IconChevronLeft,
  IconMoon,
  IconRefreshCw,
  IconSun,
} from '@/components/ui/icons';
import type { AnalyticsWrappedMode, ApiKeyAlias } from '@/services/api/usageService';
import type { SharePosterTheme } from '@/shared/sharing/types';
import cpampSymbolColor from '@/assets/brand/cpamp-symbol-color.svg';
import styles from '../WrappedPage.module.scss';

export interface MonographHeaderProps {
  yearLabel: string;
  mode: AnalyticsWrappedMode;
  year: number;
  availableYears: number[];
  scopeKind: 'instance' | 'api_key';
  selectedApiKeyHash: string;
  fallbackScopeLabel?: string;
  apiKeyAliases: ApiKeyAlias[];
  theme: SharePosterTheme;
  isBusy: boolean;
  hasSummary: boolean;
  reducedMotion?: boolean;
  backLabel: string;
  onBack: () => void;
  onRangeChange: (mode: AnalyticsWrappedMode, year: number) => void;
  onScopeChange: (scopeKind: 'instance' | 'api_key', apiKeyHash: string) => void;
  onToggleTheme: () => void;
  onRefresh: () => void;
  onOpenStory: () => void;
  onJumpToAtelier: () => void;
}

export function MonographHeader({
  yearLabel,
  mode,
  year,
  availableYears,
  scopeKind,
  selectedApiKeyHash,
  fallbackScopeLabel,
  apiKeyAliases,
  theme,
  isBusy,
  hasSummary,
  reducedMotion = false,
  backLabel,
  onBack,
  onRangeChange,
  onScopeChange,
  onToggleTheme,
  onRefresh,
  onOpenStory,
  onJumpToAtelier,
}: MonographHeaderProps) {
  const { t } = useTranslation();
  const progressRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const bar = progressRef.current;
    if (!bar || !hasSummary || typeof window === 'undefined') return;
    let rafId = 0;
    const update = () => {
      rafId = 0;
      const doc = document.documentElement;
      const scrollable = Math.max(1, doc.scrollHeight - window.innerHeight);
      const ratio = Math.max(0, Math.min(1, window.scrollY / scrollable));
      bar.style.transform = `scaleX(${ratio.toFixed(4)})`;
    };
    const schedule = () => {
      if (rafId) return;
      if (reducedMotion) {
        update();
        return;
      }
      rafId = window.requestAnimationFrame(update);
    };
    update();
    window.addEventListener('scroll', schedule, { passive: true });
    window.addEventListener('resize', schedule, { passive: true });
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      window.removeEventListener('scroll', schedule);
      window.removeEventListener('resize', schedule);
    };
  }, [hasSummary, reducedMotion]);

  const rangeValue = mode === 'trailing_365d' ? 'trailing_365d' : `year:${year}`;
  const scopeValue =
    scopeKind === 'api_key' && selectedApiKeyHash ? `key:${selectedApiKeyHash}` : 'instance';
  const needsFallbackKeyOption =
    scopeKind === 'api_key' &&
    Boolean(selectedApiKeyHash) &&
    !apiKeyAliases.some((alias) => alias.apiKeyHash === selectedApiKeyHash);
  const fallbackOptionLabel =
    fallbackScopeLabel ||
    (selectedApiKeyHash ? `key-${selectedApiKeyHash.slice(-4)}` : '');

  return (
    <header className={styles.masthead}>
      <div className={styles.mastheadLeft}>
        <button
          type="button"
          className={styles.ctrlBtn}
          onClick={onBack}
          aria-label={backLabel}
          title={backLabel}
        >
          <IconChevronLeft size={14} />
          <span>{t('wrapped.back_short')}</span>
        </button>

        <div className={styles.brandMark} aria-hidden="true">
          <img
            src={cpampSymbolColor}
            alt=""
            width={18}
            height={20}
            className={styles.brandLogoImg}
          />
        </div>

        <div className={styles.brandTitle}>
          <span className={styles.brandPrimary}>CPAMP · {yearLabel}</span>
          <span className={styles.brandSubtitle}>{t('wrapped.monograph_subtitle')}</span>
        </div>
      </div>

      <div className={styles.mastheadControls}>
        <select
          className={styles.ctrlSelect}
          aria-label={t('wrapped.range_selector_label')}
          value={rangeValue}
          onChange={(e) => {
            const val = e.target.value;
            if (val === 'trailing_365d') {
              onRangeChange('trailing_365d', year);
            } else if (val.startsWith('year:')) {
              const parsed = Number.parseInt(val.slice(5), 10);
              if (Number.isFinite(parsed)) {
                onRangeChange('calendar_year', parsed);
              }
            }
          }}
        >
          {availableYears.map((yr) => (
            <option key={yr} value={`year:${yr}`}>
              {t('wrapped.range_year_option', { year: yr })}
            </option>
          ))}
          <option value="trailing_365d">{t('wrapped.range_trailing_365d')}</option>
        </select>

        <select
          className={styles.ctrlSelect}
          aria-label={t('wrapped.scope_selector_label')}
          value={scopeValue}
          onChange={(e) => {
            const val = e.target.value;
            if (val === 'instance') {
              onScopeChange('instance', '');
            } else if (val.startsWith('key:')) {
              onScopeChange('api_key', val.slice(4));
            }
          }}
        >
          <option value="instance">{t('wrapped.scope_instance')}</option>
          {needsFallbackKeyOption ? (
            <option value={`key:${selectedApiKeyHash}`}>{fallbackOptionLabel}</option>
          ) : null}
          {apiKeyAliases.map((alias) => (
            <option key={alias.apiKeyHash} value={`key:${alias.apiKeyHash}`}>
              {alias.alias || alias.apiKeyHash.slice(0, 8)}
            </option>
          ))}
        </select>

        <button
          type="button"
          className={styles.ctrlBtn}
          onClick={onToggleTheme}
          aria-label={
            theme === 'dark' ? t('wrapped.theme_switch_light') : t('wrapped.theme_switch_dark')
          }
          title={
            theme === 'dark' ? t('wrapped.theme_switch_light') : t('wrapped.theme_switch_dark')
          }
        >
          {theme === 'dark' ? <IconSun size={14} /> : <IconMoon size={14} />}
          <span>
            {theme === 'dark' ? t('wrapped.theme_light_short') : t('wrapped.theme_dark_short')}
          </span>
        </button>

        <button
          type="button"
          className={styles.ctrlBtn}
          onClick={onRefresh}
          disabled={isBusy}
          aria-label={t('common.refresh')}
          title={t('common.refresh')}
        >
          <IconRefreshCw size={14} className={isBusy ? styles.spinIcon : undefined} />
        </button>

        {hasSummary ? (
          <>
            <button
              type="button"
              className={styles.ctrlBtn}
              onClick={onOpenStory}
            >
              <span>▶ {t('wrapped.story.entry_btn')}</span>
            </button>
            <button
              type="button"
              className={`${styles.ctrlBtn} ${styles.ctrlBtnPrimary}`}
              onClick={onJumpToAtelier}
            >
              {t('wrapped.poster_atelier_short')}
            </button>
          </>
        ) : null}
      </div>
      {hasSummary ? (
        <div className={styles.readProgressTrack} aria-hidden="true">
          <div ref={progressRef} className={styles.readProgressFill} />
        </div>
      ) : null}
    </header>
  );
}
