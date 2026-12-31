import type { PanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';

export const ANNUAL_STORY_FEATURED_YEAR = 2026;
export const ANNUAL_STORY_PATH = __PANEL_LITE__
  ? ''
  : `/annual-story?year=${ANNUAL_STORY_FEATURED_YEAR}`;

const BANNER_SEEN_STORAGE_PREFIX = 'cpamp_annual_story_banner_seen_';

function getStorage(): Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      return window.localStorage;
    }
  } catch {
    // Ignore restricted storage environments.
  }
  try {
    if (typeof localStorage !== 'undefined') {
      return localStorage;
    }
  } catch {
    // Ignore restricted storage environments.
  }
  return null;
}

export function getAnnualStoryBannerStorageKey(year = ANNUAL_STORY_FEATURED_YEAR): string {
  return `${BANNER_SEEN_STORAGE_PREFIX}${year}`;
}

/**
 * Seasonal discovery banner appears only in December (month 11) and January (month 0).
 */
export function isAnnualStoryBannerSeason(now: Date = new Date()): boolean {
  const month = now.getMonth();
  return month === 11 || month === 0;
}

export function isAnnualStoryBannerDismissed(year = ANNUAL_STORY_FEATURED_YEAR): boolean {
  const storage = getStorage();
  if (!storage) return false;
  try {
    return storage.getItem(getAnnualStoryBannerStorageKey(year)) === '1';
  } catch {
    return false;
  }
}

export function markAnnualStoryBannerSeen(year = ANNUAL_STORY_FEATURED_YEAR): void {
  const storage = getStorage();
  if (!storage) return;
  try {
    storage.setItem(getAnnualStoryBannerStorageKey(year), '1');
  } catch {
    // Ignore quota / private mode failures.
  }
}

export function isAnnualStoryAvailable(
  availability: Pick<
    PanelFeatureAvailability,
    'requestMonitoringAvailable' | 'managerServiceAvailable' | 'reason'
  >
): boolean {
  return (
    availability.requestMonitoringAvailable ||
    availability.managerServiceAvailable ||
    availability.reason === 'monitoring_disabled'
  );
}
