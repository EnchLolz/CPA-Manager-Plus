import type { ResolvedTheme } from '@/types';
import type { UsageRange } from '../model/usageModel';

// Canvas text cannot read CSS variables; these match personal.scss.
export const CHART_CHROME: Record<
  ResolvedTheme,
  { text: string; grid: string; line: string; page: string }
> = {
  dark: { text: '#858585', grid: 'rgba(255,255,255,0.09)', line: '#a8a8a8', page: '#000000' },
  light: { text: '#707070', grid: 'rgba(0,0,0,0.08)', line: '#525252', page: '#ffffff' },
};

export const axisBucket = (bucketMs: number, range: UsageRange, locale: string): string => {
  const date = new Date(bucketMs);
  return range === '24h'
    ? date.toLocaleTimeString(locale, { hour: 'numeric' })
    : date.toLocaleDateString(locale, { month: 'short', day: 'numeric' });
};

/** Tooltips are built as nodes, so names from requests are never read as HTML. */
export const el = (className: string, text = ''): HTMLDivElement => {
  const node = document.createElement('div');
  node.className = className;
  node.textContent = text;
  return node;
};
