import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ANNUAL_STORY_FEATURED_YEAR,
  ANNUAL_STORY_PATH,
  getAnnualStoryBannerStorageKey,
  isAnnualStoryAvailable,
  isAnnualStoryBannerDismissed,
  isAnnualStoryBannerSeason,
  markAnnualStoryBannerSeen,
} from './annualStoryPolicy';

function createMemoryStorage(): Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> {
  const map = new Map<string, string>();
  return {
    getItem: (key) => (map.has(key) ? map.get(key)! : null),
    setItem: (key, value) => {
      map.set(key, String(value));
    },
    removeItem: (key) => {
      map.delete(key);
    },
  };
}

describe('annualStoryPolicy', () => {
  beforeEach(() => {
    vi.stubGlobal('localStorage', createMemoryStorage());
  });

  afterEach(() => {
    localStorage.removeItem(getAnnualStoryBannerStorageKey(ANNUAL_STORY_FEATURED_YEAR));
    vi.unstubAllGlobals();
  });

  it('targets 2026 annual story path', () => {
    expect(ANNUAL_STORY_FEATURED_YEAR).toBe(2026);
    expect(ANNUAL_STORY_PATH).toBe('/annual-story?year=2026');
  });

  it('only enables the seasonal discovery banner in December and January', () => {
    expect(isAnnualStoryBannerSeason(new Date(2026, 10, 30, 23, 59))).toBe(false); // Nov 30
    expect(isAnnualStoryBannerSeason(new Date(2026, 11, 1, 0, 0))).toBe(true); // Dec 1
    expect(isAnnualStoryBannerSeason(new Date(2026, 11, 31, 23, 59))).toBe(true); // Dec 31
    expect(isAnnualStoryBannerSeason(new Date(2027, 0, 1, 0, 0))).toBe(true); // Jan 1
    expect(isAnnualStoryBannerSeason(new Date(2027, 0, 31, 23, 59))).toBe(true); // Jan 31
    expect(isAnnualStoryBannerSeason(new Date(2027, 1, 1, 0, 0))).toBe(false); // Feb 1
    expect(isAnnualStoryBannerSeason(new Date(2026, 5, 15, 12, 0))).toBe(false); // Jun 15
  });

  it('persists dismissal per featured year', () => {
    expect(isAnnualStoryBannerDismissed(ANNUAL_STORY_FEATURED_YEAR)).toBe(false);
    markAnnualStoryBannerSeen(ANNUAL_STORY_FEATURED_YEAR);
    expect(isAnnualStoryBannerDismissed(ANNUAL_STORY_FEATURED_YEAR)).toBe(true);
  });

  it('matches manager/monitoring availability contract', () => {
    expect(
      isAnnualStoryAvailable({
        requestMonitoringAvailable: true,
        managerServiceAvailable: false,
        reason: '',
      })
    ).toBe(true);
    expect(
      isAnnualStoryAvailable({
        requestMonitoringAvailable: false,
        managerServiceAvailable: true,
        reason: '',
      })
    ).toBe(true);
    expect(
      isAnnualStoryAvailable({
        requestMonitoringAvailable: false,
        managerServiceAvailable: false,
        reason: 'monitoring_disabled',
      })
    ).toBe(true);
    expect(
      isAnnualStoryAvailable({
        requestMonitoringAvailable: false,
        managerServiceAvailable: false,
        reason: '',
      })
    ).toBe(false);
  });
});
