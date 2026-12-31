import type { ResolvedTheme } from '@/types';

/**
 * One color per provider, everywhere it appears. The pairs are checked for
 * color-blind separation and contrast on the page background of each theme.
 */
const COLORS: Record<ResolvedTheme, Record<string, string>> = {
  dark: { claude: '#d97757', codex: '#7b84ee' },
  light: { claude: '#c8613f', codex: '#5b61d6' },
};
const OTHER: Record<ResolvedTheme, string> = { dark: '#8a8a8a', light: '#8a8a8a' };

export const providerColor = (provider: string, theme: ResolvedTheme): string =>
  COLORS[theme][provider] ?? OTHER[theme];
