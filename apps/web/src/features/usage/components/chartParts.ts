import type { UsageRange } from '../model/usageModel';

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
