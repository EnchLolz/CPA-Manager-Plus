import { getDataPalette, readThemeToken } from '@/utils/dataPalette';
import type { SharePosterPalette, SharePosterTheme } from '@/shared/sharing/types';

function readScopedWrappedTokens(
  theme: SharePosterTheme
): (token: string, fallback: string) => string {
  if (typeof window === 'undefined' || typeof document === 'undefined' || !document.documentElement) {
    return (token: string, fallback: string) => readThemeToken(token, fallback, theme);
  }
  const existing = document.querySelector<HTMLElement>(`[data-wrapped-theme="${theme}"]`);
  if (existing) {
    const styles = window.getComputedStyle(existing);
    return (token: string, fallback: string) => {
      const val = styles.getPropertyValue(token).trim();
      return val || readThemeToken(token, fallback, theme);
    };
  }
  const probe = document.createElement('span');
  probe.setAttribute('data-wrapped-theme', theme);
  probe.style.display = 'none';
  document.documentElement.appendChild(probe);
  const computed = window.getComputedStyle(probe);
  const snapshot = new Map<string, string>();
  const keys = [
    '--wrapped-bg-canvas',
    '--wrapped-bg-elevated',
    '--wrapped-bg-subtle',
    '--wrapped-bg-provenance',
    '--wrapped-border-hairline',
    '--wrapped-border-strong',
    '--wrapped-ink-primary',
    '--wrapped-ink-secondary',
    '--wrapped-ink-muted',
    '--wrapped-ink-core',
    '--wrapped-ink-emerald',
    '--wrapped-ink-amber',
    '--wrapped-prism-core',
    '--wrapped-prism-cyan',
    '--wrapped-prism-emerald',
    '--wrapped-prism-amber',
    '--wrapped-prism-violet',
    '--wrapped-prism-rose',
    '--wrapped-prism-slate',
    '--wrapped-grid-line',
    '--wrapped-glow-soft',
    '--wrapped-glow-emerald',
    '--wrapped-watermark',
  ];
  for (const key of keys) {
    const val = computed.getPropertyValue(key).trim();
    if (val) snapshot.set(key, val);
  }
  probe.remove();
  return (token: string, fallback: string) =>
    snapshot.get(token) || readThemeToken(token, fallback, theme);
}

/**
 * Resolves the Annual Compute Monograph palette strictly from governed CSS custom
 * properties in themes.scss + dataPalette.ts so no raw colour literals appear in
 * Wrapped TypeScript or SCSS modules.
 */
export function resolveWrappedPalette(theme: SharePosterTheme): SharePosterPalette {
  const base = getDataPalette(theme);
  const read = readScopedWrappedTokens(theme);

  const prismCore = read('--wrapped-prism-core', base.blue);
  const prismViolet = read('--wrapped-prism-violet', base.violet);
  const prismEmerald = read('--wrapped-prism-emerald', base.emerald);
  const prismAmber = read('--wrapped-prism-amber', base.amber);
  const prismRose = read('--wrapped-prism-rose', base.pink);
  const prismCyan = read('--wrapped-prism-cyan', base.cyan);
  const prismSlate = read('--wrapped-prism-slate', base.slate);

  return {
    bgCanvas: read('--wrapped-bg-canvas', base.surface.cellBorder),
    bgElevated: read('--wrapped-bg-elevated', base.surface.tooltipBackground),
    bgSubtle: read('--wrapped-bg-subtle', base.surface.barBackground),
    bgProvenance: read('--wrapped-bg-provenance', base.surface.barBackground),
    borderHairline: read('--wrapped-border-hairline', base.surface.axisLine),
    borderStrong: read('--wrapped-border-strong', prismCore),
    inkPrimary: read('--wrapped-ink-primary', base.surface.tooltipText),
    inkSecondary: read('--wrapped-ink-secondary', base.surface.axisLabel),
    inkMuted: read('--wrapped-ink-muted', base.slateMuted),
    inkCore: read('--wrapped-ink-core', base.surface.tooltipText),
    inkEmerald: read('--wrapped-ink-emerald', base.surface.tooltipText),
    inkAmber: read('--wrapped-ink-amber', base.surface.tooltipText),
    prismCore,
    prismCyan,
    prismEmerald,
    prismAmber,
    prismViolet,
    prismRose,
    prismSlate,
    gridLine: read('--wrapped-grid-line', base.surface.splitLine),
    glowSoft: read('--wrapped-glow-soft', base.surface.barBackground),
    glowEmerald: read('--wrapped-glow-emerald', base.surface.barBackground),
    watermark: read('--wrapped-watermark', base.surface.splitLine),
    // Fixed 7-slot CPAMP brand spectrum matching backend daily_series[].by_model[0..6]
    // (CPAMP Blue -> Crystal Cyan -> Violet -> Emerald -> Amber -> Coral/Rose -> Slate Other).
    modelSeries: [
      prismCore,
      prismCyan,
      prismViolet,
      prismEmerald,
      prismAmber,
      prismRose,
      prismSlate,
    ],
  };
}
