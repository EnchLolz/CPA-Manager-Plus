import type { ResolvedTheme } from '@/types';

/**
 * Health is about every provider at once, so it uses neither provider's color.
 * Ramps run from quiet to loud and pass the ordinal checks on each background.
 */
export const HEALTH_COLORS: Record<
  ResolvedTheme,
  { accent: string; bad: string; ramp: string[]; badRamp: string[]; calm: string; empty: string }
> = {
  dark: {
    accent: '#2fb5a0',
    bad: '#ff4766',
    ramp: ['#0f4a43', '#156b60', '#1d8d7f', '#33b5a2', '#7be0cf'],
    badRamp: ['#7a1d33', '#a32440', '#d13050', '#ff5571', '#ffa3b1'],
    calm: '#3a3a3a',
    empty: '#171717',
  },
  light: {
    accent: '#008a7a',
    bad: '#cf1f48',
    ramp: ['#7ac0b4', '#4fa698', '#2b8c7e', '#126c5f', '#084b43'],
    badRamp: ['#e697a9', '#dc7089', '#cd4465', '#ab1539', '#6d0a23'],
    calm: '#cfcfcf',
    empty: '#f1f1f1',
  },
};
