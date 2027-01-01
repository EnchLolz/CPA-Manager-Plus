import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { CPAMP_SYMBOL_COLOR_PNG_URL } from '@/assets/brand';
import { IconX } from '@/components/ui/icons';
import {
  ANNUAL_STORY_FEATURED_YEAR,
  ANNUAL_STORY_PATH,
  isAnnualStoryBannerDismissed,
  isAnnualStoryBannerSeason,
  markAnnualStoryBannerSeen,
} from './annualStoryPolicy';
import styles from './AnnualStoryEntry.module.scss';

export function AnnualStoryTopbarButton({ from }: { from?: string }) {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const label = t('wrapped.story_topbar_label', { year: ANNUAL_STORY_FEATURED_YEAR });
  const tooltip = t('wrapped.story_entry_tooltip', { year: ANNUAL_STORY_FEATURED_YEAR });

  return (
    <button
      type="button"
      className={styles.topbarBtn}
      data-testid="topbar-annual-story-entry"
      onClick={() => navigate(ANNUAL_STORY_PATH, from ? { state: { from } } : undefined)}
      title={tooltip}
      aria-label={tooltip}
    >
      <img src={CPAMP_SYMBOL_COLOR_PNG_URL} alt="" className={styles.topbarEmblem} aria-hidden="true" />
      <span className={styles.topbarLabel}>{label}</span>
      <span className={styles.topbarSparkDot} aria-hidden="true" />
    </button>
  );
}

export function AnnualStorySeasonBanner({
  enabled,
  hasData,
  now,
}: {
  enabled: boolean;
  hasData: boolean;
  now?: Date;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [dismissed, setDismissed] = useState(() =>
    isAnnualStoryBannerDismissed(ANNUAL_STORY_FEATURED_YEAR)
  );

  if (!enabled || !hasData || dismissed || !isAnnualStoryBannerSeason(now)) {
    return null;
  }

  const handleOpen = () => {
    markAnnualStoryBannerSeen(ANNUAL_STORY_FEATURED_YEAR);
    setDismissed(true);
    navigate(ANNUAL_STORY_PATH, { state: { from: '/dashboard' } });
  };

  const handleDismiss = () => {
    markAnnualStoryBannerSeen(ANNUAL_STORY_FEATURED_YEAR);
    setDismissed(true);
  };

  return (
    <section
      className={styles.seasonBanner}
      data-testid="dashboard-annual-story-banner"
      aria-label={t('wrapped.story_banner_title', { year: ANNUAL_STORY_FEATURED_YEAR })}
    >
      <div className={styles.bannerLead}>
        <span className={styles.bannerEmblemWrap} aria-hidden="true">
          <img src={CPAMP_SYMBOL_COLOR_PNG_URL} alt="" className={styles.bannerEmblem} />
        </span>
        <div className={styles.bannerCopy}>
          <div className={styles.bannerTitleRow}>
            <span className={styles.bannerTag}>CPAMP · {ANNUAL_STORY_FEATURED_YEAR}</span>
            <span className={styles.bannerTitle}>
              {t('wrapped.story_banner_title', { year: ANNUAL_STORY_FEATURED_YEAR })}
            </span>
          </div>
          <p className={styles.bannerSubtitle}>
            {t('wrapped.story_banner_subtitle', { year: ANNUAL_STORY_FEATURED_YEAR })}
          </p>
        </div>
      </div>

      <div className={styles.bannerActions}>
        <button
          type="button"
          className={styles.bannerCta}
          data-testid="dashboard-annual-story-banner-open"
          onClick={handleOpen}
        >
          <span>{t('wrapped.story_banner_cta')}</span>
          <span aria-hidden="true">→</span>
        </button>
        <button
          type="button"
          className={styles.bannerDismiss}
          data-testid="dashboard-annual-story-banner-dismiss"
          onClick={handleDismiss}
          title={t('common.close')}
          aria-label={t('common.close')}
        >
          <IconX size={15} />
        </button>
      </div>
    </section>
  );
}
