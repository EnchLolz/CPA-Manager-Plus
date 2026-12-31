import {
  STAGE_MODEL_COLORS,
  type AfterEnterModel,
  type AfterEnterRoleId,
  type AfterEnterSceneId,
  type KeycapMaterialId,
} from './storyModel';
import i18n from '@/i18n';
import { formatCompactRequests, formatCompactTokens } from '../model/scenes';
import { buildSilkCrestTopology } from './silkCrestGeometry';
import { cpampSymbolColor, resolveClientBrand, resolveModelBrand } from './storyBrandIcons';

export type ExportArtifactKind = 'keycap_card' | 'receipt' | 'concert_poster' | 'scene_snapshot';
export type PassLayoutKind = 'landscape' | 'portrait';

export interface PublicShareOptions {
  /** True = public allowlist mode (no raw dates/models/costs unless individually opted in) */
  includeTokens: boolean;
  includeModels: boolean;
  includeDates: boolean;
  includePricing: boolean;
  includeMemoryNote: boolean;
  /** Optional: toggle showing custom engraved signature (defaults true if omitted) */
  includeSignature?: boolean;
  customTitle: string;
  memoryNote: string;
  keycapMaterial: KeycapMaterialId;
  /** Optional chosen earned badge id (defaults to model.primaryRole.id) */
  roleId?: AfterEnterRoleId;
  roleTitle: string;
  roleTagline: string;
  subRoleTitles: string[];
  receiptDept: string;
  receiptPunchline: string;
  language: string;
}

export interface ProjectedShareData {
  year: number;
  roleId: AfterEnterRoleId;
  roleTitle: string;
  roleEnSubtitle: string;
  roleTagline: string;
  accentHex: string;
  secondaryHex: string;
  subRoleTitles: string[];
  customTitle: string;
  keycapMaterial: KeycapMaterialId;
  publicMetricLine: string | null;
  totalTokensText: string | null;
  cachedTokensText: string | null;
  peakDayTokensText: string | null;
  peakVsRatioText: string | null;
  models: Array<{
    name: string;
    sharePct: number;
    calls: number;
    isCallLeader: boolean;
    iconUrl: string | null;
  }>;
  topClient: { label: string; sharePct: number; iconUrl: string | null } | null;
  specialDateText: string | null;
  memoryNote: string | null;
  pricingText: string | null;
  noCacheCostText: string | null;
  cacheSavingText: string | null;
  savedPctText: string | null;
  cachePctText: string | null;
  peakConcurrency: number;
  activeDays: number;
  longestStreakDays: number;
  totalRequests: number;
  distinctModels: number;
  circadianIntensities: number[];
  peakCircadianBucket: number;
  peakCircadianLabel: string;
  receiptDept: string;
  receiptPunchline: string;
}

const CIRCADIAN_WINDOW_LABELS = [
  '00:00–03:00',
  '03:00–06:00',
  '06:00–09:00',
  '09:00–12:00',
  '12:00–15:00',
  '15:00–18:00',
  '18:00–21:00',
  '21:00–24:00',
] as const;

interface MaterialTheme {
  primary: string;
  secondary: string;
  core: string;
  glowRgba: (alpha: number) => string;
  secondaryRgba: (alpha: number) => string;
  bezelRgba: (alpha: number) => string;
}

function getMaterialTheme(mat: KeycapMaterialId): MaterialTheme {
  if (mat === 'amber') {
    return {
      primary: '#f59e0b',
      secondary: '#fcd34d',
      core: '#fffbeb',
      glowRgba: (a) => `rgba(245, 158, 11, ${a})`,
      secondaryRgba: (a) => `rgba(252, 211, 77, ${a})`,
      bezelRgba: (a) => `rgba(253, 230, 138, ${a})`,
    };
  }
  if (mat === 'prism') {
    return {
      primary: '#8b5cf6',
      secondary: '#38bdf8',
      core: '#ecfeff',
      glowRgba: (a) => `rgba(139, 92, 246, ${a})`,
      secondaryRgba: (a) => `rgba(56, 189, 248, ${a})`,
      bezelRgba: (a) => `rgba(221, 214, 254, ${a})`,
    };
  }
  return {
    primary: '#3b82f6',
    secondary: '#38bdf8',
    core: '#eef7ff',
    glowRgba: (a) => `rgba(59, 130, 246, ${a})`,
    secondaryRgba: (a) => `rgba(56, 189, 248, ${a})`,
    bezelRgba: (a) => `rgba(191, 219, 254, ${a})`,
  };
}

/**
 * Pure allowlist projection: public exports NEVER read or mask disallowed fields;
 * they construct a clean record containing ONLY explicitly allowed fields.
 */
export function projectPublicShare(
  model: AfterEnterModel,
  opts: PublicShareOptions
): ProjectedShareData {
  const isZh = opts.language.toLowerCase().startsWith('zh');
  const tokensText = formatCompactTokens(model.totalTokens, opts.language);
  const cachedText = formatCompactTokens(model.cacheReadTokens, opts.language);
  const peakDayText =
    model.peakDayTokens > 0 ? formatCompactTokens(model.peakDayTokens, opts.language) : null;
  const allowSig = opts.includeSignature !== false;

  const callLeaderName =
    model.hasCallVsTokenInversion && model.callLeader ? model.callLeader.name : null;

  const primaryClient = model.topClients.find((c, idx) => idx === 0 || c.sharePct >= 0.5) ?? null;
  const topClientBrand = primaryClient
    ? resolveClientBrand(primaryClient.category, primaryClient.label)
    : null;

  const intensities = Array.from({ length: 8 }, (_, b) => {
    const slot = model.signatureSlots.find((s) => s.bucket === b);
    return slot ? slot.intensity : 0.12;
  });
  let peakBucket = 0;
  for (let i = 1; i < intensities.length; i += 1) {
    if (intensities[i] > intensities[peakBucket]) peakBucket = i;
  }

  const showPricing =
    opts.includePricing && model.pricingAvailable && model.estimatedCostUsd !== null;
  const costUsd = showPricing ? model.estimatedCostUsd! : null;
  const savingUsd =
    showPricing && model.estimatedCacheSavingUsd !== null && model.estimatedCacheSavingUsd > 0
      ? model.estimatedCacheSavingUsd
      : null;
  const noCacheUsd = costUsd !== null && savingUsd !== null ? costUsd + savingUsd : null;
  const savedPct =
    noCacheUsd !== null && noCacheUsd > 0 && savingUsd !== null
      ? Math.round((savingUsd / noCacheUsd) * 1000) / 10
      : null;

  const earnedRoles = [model.primaryRole, ...model.subRoles];
  const selectedRole =
    (opts.roleId ? earnedRoles.find((r) => r.id === opts.roleId) : undefined) ??
    model.primaryRole;

  return {
    year: model.year,
    roleId: selectedRole.id,
    roleTitle: opts.roleTitle,
    roleEnSubtitle: selectedRole.enSubtitle,
    roleTagline: opts.roleTagline,
    accentHex: selectedRole.accentHex,
    secondaryHex: selectedRole.secondaryHex,
    subRoleTitles: opts.subRoleTitles.slice(0, 2),
    customTitle: allowSig ? opts.customTitle.trim().slice(0, 24) : '',
    keycapMaterial: opts.keycapMaterial,
    publicMetricLine: opts.includeTokens
      ? isZh
        ? `${model.activeDays} 个活跃日 · ${tokensText} Token`
        : `${model.activeDays} active days · ${tokensText} tokens`
      : null,
    totalTokensText: opts.includeTokens ? tokensText : null,
    cachedTokensText: opts.includeTokens && model.cacheReadTokens > 0 ? cachedText : null,
    peakDayTokensText: opts.includeTokens ? peakDayText : null,
    peakVsRatioText:
      model.peakVsOtherActiveRatio !== null ? `${model.peakVsOtherActiveRatio}×` : null,
    models: opts.includeModels
      ? model.models.slice(0, 3).map((m) => ({
          name: m.name,
          sharePct: m.share_pct,
          calls: m.calls,
          isCallLeader: Boolean(callLeaderName && m.name === callLeaderName),
          iconUrl: resolveModelBrand(m.name).iconUrl ?? null,
        }))
      : [],
    topClient:
      primaryClient && topClientBrand
        ? {
            label: primaryClient.label,
            sharePct: primaryClient.sharePct,
            iconUrl: topClientBrand.iconUrl ?? null,
          }
        : null,
    specialDateText: opts.includeDates && model.peakDayDate ? model.peakDayDate : null,
    memoryNote:
      opts.includeMemoryNote && opts.memoryNote.trim() ? opts.memoryNote.trim().slice(0, 80) : null,
    pricingText: costUsd !== null ? `$${Math.round(costUsd).toLocaleString('en-US')}` : null,
    noCacheCostText:
      noCacheUsd !== null ? `$${Math.round(noCacheUsd).toLocaleString('en-US')}` : null,
    cacheSavingText:
      savingUsd !== null ? `-$${Math.round(savingUsd).toLocaleString('en-US')}` : null,
    savedPctText: savedPct !== null ? `${savedPct.toFixed(1)}%` : null,
    cachePctText:
      opts.includeTokens && model.cacheHitRatio > 0
        ? `${(model.cacheHitRatio * 100).toFixed(1)}%`
        : null,
    peakConcurrency: model.peakConcurrency,
    activeDays: model.activeDays,
    longestStreakDays: model.longestStreakDays,
    totalRequests: model.totalRequests,
    distinctModels: model.distinctModels,
    circadianIntensities: intensities,
    peakCircadianBucket: peakBucket,
    peakCircadianLabel: CIRCADIAN_WINDOW_LABELS[peakBucket] ?? '09:00–12:00',
    receiptDept: opts.receiptDept,
    receiptPunchline: opts.receiptPunchline,
  };
}

// ============================================================================
// Brand Icon Preloader (so exported PNGs include crisp real model/client SVGs)
// ============================================================================
const brandIconCache = new Map<string, HTMLImageElement>();

function loadImageOnce(url: string): Promise<HTMLImageElement | null> {
  const existing = brandIconCache.get(url);
  if (existing && existing.complete && existing.naturalWidth > 0) {
    return Promise.resolve(existing);
  }
  if (typeof Image === 'undefined') return Promise.resolve(null);
  return new Promise((resolve) => {
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => {
      brandIconCache.set(url, img);
      resolve(img);
    };
    img.onerror = () => resolve(null);
    img.src = url;
  });
}

export async function preloadPassBrandIcons(
  model: AfterEnterModel
): Promise<Map<string, HTMLImageElement>> {
  const urls = new Set<string>();
  if (cpampSymbolColor) urls.add(cpampSymbolColor);
  for (const m of model.models.slice(0, 5)) {
    const u = resolveModelBrand(m.name).iconUrl;
    if (u) urls.add(u);
  }
  for (const c of model.topClients.slice(0, 2)) {
    const u = resolveClientBrand(c.category, c.label).iconUrl;
    if (u) urls.add(u);
  }
  const map = new Map<string, HTMLImageElement>();
  await Promise.all(
    Array.from(urls).map(async (u) => {
      const img = await loadImageOnce(u);
      if (img) map.set(u, img);
    })
  );
  return map;
}

function getCachedIcon(
  url: string | null,
  iconMap?: Map<string, HTMLImageElement>
): HTMLImageElement | null {
  if (!url) return null;
  const fromMap = iconMap?.get(url);
  if (fromMap && fromMap.complete && fromMap.naturalWidth > 0) return fromMap;
  const fromGlobal = brandIconCache.get(url);
  if (fromGlobal && fromGlobal.complete && fromGlobal.naturalWidth > 0) return fromGlobal;
  return null;
}

// ============================================================================
// High-DPI 3D Silk-Woven Role Crest Renderer (100% same geometry as Act 07 WebGL)
// ============================================================================
function projectCrestPoint(
  p: { x: number; y: number; z: number },
  cx: number,
  cy: number,
  scale: number
): { x: number; y: number; depth: number } {
  // Subtle sculptural 3D tilt matching Act 07 WebGL rest pose
  const ry = 0.16;
  const rx = 0.08;
  const cosY = Math.cos(ry);
  const sinY = Math.sin(ry);
  const x1 = p.x * cosY + p.z * sinY;
  const z1 = -p.x * sinY + p.z * cosY;
  const cosX = Math.cos(rx);
  const sinX = Math.sin(rx);
  const y2 = p.y * cosX - z1 * sinX;
  const z2 = p.y * sinX + z1 * cosX;
  const persp = 1 / (1 - z2 * 0.12);
  return {
    x: cx + x1 * scale * persp,
    y: cy - y2 * scale * persp,
    depth: z2,
  };
}

function drawDiamondFlare(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  size: number,
  theme: MaterialTheme,
  alpha = 0.92
): void {
  ctx.save();
  ctx.globalCompositeOperation = 'lighter';
  ctx.globalAlpha = alpha;

  // Soft radial star halo
  const halo = ctx.createRadialGradient(x, y, 0, x, y, size);
  halo.addColorStop(0, theme.core);
  halo.addColorStop(0.24, theme.secondaryRgba(0.75));
  halo.addColorStop(0.55, theme.glowRgba(0.22));
  halo.addColorStop(1, 'rgba(0,0,0,0)');
  ctx.fillStyle = halo;
  ctx.beginPath();
  ctx.arc(x, y, size, 0, Math.PI * 2);
  ctx.fill();

  // Crisp 4-point optical diffraction spikes
  ctx.strokeStyle = theme.core;
  ctx.lineWidth = Math.max(1.2, size * 0.055);
  ctx.beginPath();
  ctx.moveTo(x - size * 0.85, y);
  ctx.lineTo(x + size * 0.85, y);
  ctx.moveTo(x, y - size * 0.85);
  ctx.lineTo(x, y + size * 0.85);
  ctx.stroke();

  ctx.restore();
}

export function drawSilkCrestOnCanvas(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  outerRadius: number,
  roleId: AfterEnterRoleId,
  material: KeycapMaterialId
): void {
  const theme = getMaterialTheme(material);
  const topo = buildSilkCrestTopology(roleId, 160);
  const knotScale = outerRadius * 0.72;

  ctx.save();

  // 1. Subtle deep obsidian studio nebula glow behind crest
  const aura = ctx.createRadialGradient(cx, cy, outerRadius * 0.06, cx, cy, outerRadius * 1.18);
  aura.addColorStop(0, theme.glowRgba(0.22));
  aura.addColorStop(0.45, theme.secondaryRgba(0.08));
  aura.addColorStop(1, 'rgba(3, 5, 10, 0)');
  ctx.fillStyle = aura;
  ctx.beginPath();
  ctx.arc(cx, cy, outerRadius * 1.18, 0, Math.PI * 2);
  ctx.fill();

  // 2. Whisper-thin 60-tick astronomical optical compass dial
  ctx.save();
  ctx.strokeStyle = theme.glowRgba(0.22);
  ctx.lineWidth = Math.max(1, outerRadius * 0.0045);
  ctx.beginPath();
  ctx.arc(cx, cy, outerRadius, 0, Math.PI * 2);
  ctx.stroke();

  for (let i = 0; i < 60; i += 1) {
    const a = (i / 60) * Math.PI * 2;
    const isMajor = i % 5 === 0;
    const r0 = outerRadius;
    const r1 = outerRadius * (isMajor ? 1.055 : 1.024);
    ctx.strokeStyle = isMajor ? theme.bezelRgba(0.42) : theme.bezelRgba(0.18);
    ctx.lineWidth = isMajor ? Math.max(1.2, outerRadius * 0.006) : Math.max(0.8, outerRadius * 0.0035);
    ctx.beginPath();
    ctx.moveTo(cx + Math.cos(a) * r0, cy + Math.sin(a) * r0);
    ctx.lineTo(cx + Math.cos(a) * r1, cy + Math.sin(a) * r1);
    ctx.stroke();
  }
  ctx.restore();

  // 3. Soft Act-01 / Act-06 signature bokeh motes orbiting gently in background
  ctx.save();
  ctx.globalCompositeOperation = 'lighter';
  for (let i = 0; i < 18; i += 1) {
    const ang = i * 2.39996 + 0.4;
    const dist = outerRadius * (0.45 + ((i * 37) % 100) / 145);
    const bx = cx + Math.cos(ang) * dist;
    const by = cy + Math.sin(ang) * dist;
    const br = outerRadius * (0.012 + ((i * 19) % 10) * 0.0022);
    const bg = ctx.createRadialGradient(bx, by, 0, bx, by, br * 2.2);
    bg.addColorStop(0, i % 3 === 0 ? theme.core : theme.secondary);
    bg.addColorStop(0.5, theme.glowRgba(0.32));
    bg.addColorStop(1, 'rgba(0,0,0,0)');
    ctx.globalAlpha = 0.28 + ((i * 13) % 10) * 0.035;
    ctx.fillStyle = bg;
    ctx.beginPath();
    ctx.arc(bx, by, br * 2.2, 0, Math.PI * 2);
    ctx.fill();
  }
  ctx.restore();

  // 4. Three braided luminous silk strands rendered with additive multi-pass bloom
  ctx.save();
  ctx.globalCompositeOperation = 'lighter';
  ctx.lineCap = 'round';
  ctx.lineJoin = 'round';

  const strandConfigs = [
    { idx: 2, widthScale: 0.48, alphaScale: 0.52 },
    { idx: 1, widthScale: 0.68, alphaScale: 0.68 },
    { idx: 0, widthScale: 1.0, alphaScale: 1.0 },
  ];

  for (const cfg of strandConfigs) {
    const pts = topo.strands[cfg.idx].map((p) => projectCrestPoint(p, cx, cy, knotScale));
    const tracePath = () => {
      ctx.beginPath();
      for (let i = 0; i < pts.length; i += 1) {
        if (i === 0) ctx.moveTo(pts[i].x, pts[i].y);
        else ctx.lineTo(pts[i].x, pts[i].y);
      }
      ctx.closePath();
    };

    // Pass A: Wide electric silk aura
    tracePath();
    ctx.strokeStyle = theme.glowRgba(0.24 * cfg.alphaScale);
    ctx.lineWidth = Math.max(4, outerRadius * 0.088 * cfg.widthScale);
    ctx.stroke();

    // Pass B: Luminous cyan/gold mid-silk body
    tracePath();
    ctx.strokeStyle = theme.secondaryRgba(0.56 * cfg.alphaScale);
    ctx.lineWidth = Math.max(2, outerRadius * 0.034 * cfg.widthScale);
    ctx.stroke();

    // Pass C: Razor-crisp incandescent core filament
    tracePath();
    ctx.strokeStyle = theme.core;
    ctx.globalAlpha = 0.88 * cfg.alphaScale;
    ctx.lineWidth = Math.max(1, outerRadius * 0.011 * cfg.widthScale);
    ctx.stroke();
    ctx.globalAlpha = 1;
  }
  ctx.restore();

  // 5. Four focal diamond star-flares + subtle central star-heart
  for (const node of topo.nodes) {
    const pn = projectCrestPoint(node, cx, cy, knotScale);
    drawDiamondFlare(ctx, pn.x, pn.y, outerRadius * 0.145, theme, 0.9);
  }
  drawDiamondFlare(ctx, cx, cy, outerRadius * 0.088, theme, 0.68);

  ctx.restore();
}

// ============================================================================
// Shared Obsidian Backdrop & Precision Utilities
// ============================================================================
function paintObsidianCardBackdrop(
  ctx: CanvasRenderingContext2D,
  W: number,
  H: number,
  theme: MaterialTheme
): void {
  // Deep #03050a obsidian canvas
  const bg = ctx.createLinearGradient(0, 0, W, H);
  bg.addColorStop(0, '#040711');
  bg.addColorStop(0.52, '#03050a');
  bg.addColorStop(1, '#050914');
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, W, H);

  // Subtle volumetric corner studio light
  const cornerGlow = ctx.createRadialGradient(W * 0.22, H * 0.36, 40, W * 0.22, H * 0.36, W * 0.62);
  cornerGlow.addColorStop(0, theme.glowRgba(0.11));
  cornerGlow.addColorStop(0.55, theme.secondaryRgba(0.035));
  cornerGlow.addColorStop(1, 'rgba(3, 5, 10, 0)');
  ctx.fillStyle = cornerGlow;
  ctx.fillRect(0, 0, W, H);

  // Subtle floating micro-stardust across the whole obsidian sheet
  ctx.save();
  for (let i = 0; i < 64; i += 1) {
    const sx = ((i * 271 + 43) % 997) / 997 * W;
    const sy = ((i * 419 + 97) % 991) / 991 * H;
    const sr = 0.8 + ((i * 17) % 10) * 0.16;
    ctx.fillStyle = i % 3 === 0 ? theme.core : theme.secondary;
    ctx.globalAlpha = 0.14 + ((i * 29) % 10) * 0.032;
    ctx.beginPath();
    ctx.arc(sx, sy, sr, 0, Math.PI * 2);
    ctx.fill();
  }
  ctx.restore();

  // Outer titanium hairline frame
  const pad = Math.round(Math.min(W, H) * 0.032);
  ctx.save();
  ctx.strokeStyle = theme.bezelRgba(0.16);
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  ctx.roundRect(pad, pad, W - pad * 2, H - pad * 2, 22);
  ctx.stroke();

  // Top laser emitter accent bar
  const barW = Math.round(W * 0.26);
  const barGrad = ctx.createLinearGradient(W * 0.5 - barW * 0.5, 0, W * 0.5 + barW * 0.5, 0);
  barGrad.addColorStop(0, 'rgba(0,0,0,0)');
  barGrad.addColorStop(0.5, theme.secondary);
  barGrad.addColorStop(1, 'rgba(0,0,0,0)');
  ctx.fillStyle = barGrad;
  ctx.fillRect(W * 0.5 - barW * 0.5, pad, barW, 2.5);
  ctx.restore();
}

function drawPrecisionBarcode(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  width: number,
  height: number,
  color: string
): void {
  ctx.save();
  ctx.fillStyle = color;
  const count = 42;
  const step = width / count;
  for (let i = 0; i < count; i += 1) {
    const mod = (i * 11 + 5) % 7;
    const bw = mod === 0 ? step * 0.62 : mod % 2 === 0 ? step * 0.36 : step * 0.22;
    ctx.globalAlpha = mod === 0 ? 0.62 : 0.34;
    ctx.fillRect(x + i * step, y, bw, height);
  }
  ctx.restore();
}

function fitTextEllipsis(
  ctx: CanvasRenderingContext2D,
  text: string,
  maxWidth: number
): string {
  if (ctx.measureText(text).width <= maxWidth) return text;
  let cut = text.length;
  while (cut > 3 && ctx.measureText(`${text.slice(0, cut)}…`).width > maxWidth) {
    cut -= 1;
  }
  return `${text.slice(0, cut)}…`;
}

function formatDateShort(iso: string, lang: string | boolean): string {
  const m = iso.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return iso;
  const month = Number(m[2]);
  const day = Number(m[3]);
  if (typeof lang === 'boolean') {
    return lang ? `${month}月${day}日` : `${m[2]}/${m[3]}`;
  }
  const low = lang.toLowerCase();
  if (low.startsWith('zh')) return `${month}月${day}日`;
  if (low.startsWith('ru')) return `${m[3]}.${m[2]}`;
  return `${m[2]}/${m[3]}`;
}

function drawCircadianMicroRuler(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  width: number,
  height: number,
  intensities: number[],
  peakBucket: number,
  theme: MaterialTheme
): void {
  ctx.save();
  const labels = ['00', '03', '06', '09', '12', '15', '18', '21'];
  const colW = width / 8;
  const baseY = y + height - 20;

  // Baseline hairline
  ctx.strokeStyle = 'rgba(255, 255, 255, 0.12)';
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(x, baseY);
  ctx.lineTo(x + width, baseY);
  ctx.stroke();

  for (let i = 0; i < 8; i += 1) {
    const cx = x + colW * (i + 0.5);
    const val = intensities[i] ?? 0.12;
    const isPeak = i === peakBucket;
    const h = Math.max(8, val * (height - 28));
    const g = ctx.createLinearGradient(cx, baseY - h, cx, baseY);
    if (isPeak) {
      g.addColorStop(0, theme.core);
      g.addColorStop(0.45, theme.secondary);
      g.addColorStop(1, theme.glowRgba(0.25));
    } else {
      g.addColorStop(0, theme.bezelRgba(0.72));
      g.addColorStop(1, theme.glowRgba(0.12));
    }
    ctx.fillStyle = g;
    const bw = isPeak ? 4 : 2.5;
    ctx.fillRect(cx - bw * 0.5, baseY - h, bw, h);

    if (isPeak) {
      ctx.fillStyle = theme.core;
      ctx.beginPath();
      ctx.arc(cx, baseY - h, 3, 0, Math.PI * 2);
      ctx.fill();
    }

    ctx.font = `${isPeak ? 600 : 500} 15px ui-monospace, SFMono-Regular, Menlo, monospace`;
    ctx.fillStyle = isPeak ? '#f8fafc' : 'rgba(148, 163, 184, 0.64)';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    ctx.fillText(labels[i], cx, baseY + 6);
  }
  ctx.restore();
}

// ============================================================================
// Flagship Renderer: Annual Obsidian Pass (Landscape 1920x1080 / Portrait 1080x1620)
// ============================================================================
export function renderObsidianPassCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions,
  layout: PassLayoutKind = 'landscape',
  iconMap?: Map<string, HTMLImageElement>
): void {
  const data = projectPublicShare(model, opts);
  const theme = getMaterialTheme(data.keycapMaterial);
  const t = i18n.getFixedT(opts.language);
  const callsCompact = formatCompactRequests(data.totalRequests, opts.language);

  if (layout === 'landscape') {
    const W = 1920;
    const H = 1080;
    canvas.width = W;
    canvas.height = H;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    paintObsidianCardBackdrop(ctx, W, H, theme);

    // -------------------------------------------------------------------------
    // LEFT PAVILION: 3D Silk-Woven Role Crest + Identity Title + Etched Nameplate
    // -------------------------------------------------------------------------
    const leftCx = 438;
    const crestCy = 376;
    drawSilkCrestOnCanvas(ctx, leftCx, crestCy, 224, data.roleId, data.keycapMaterial);

    // Frameless etched signature below crest (— 2026 · CPAMP —)
    const sigText = data.customTitle || `${data.year} · CPAMP`;
    ctx.save();
    ctx.font = '500 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(226, 232, 240, 0.72)';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    const sigW = ctx.measureText(sigText).width;
    ctx.fillText(sigText, leftCx, 650);
    ctx.strokeStyle = theme.bezelRgba(0.32);
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.moveTo(leftCx - sigW * 0.5 - 48, 650);
    ctx.lineTo(leftCx - sigW * 0.5 - 16, 650);
    ctx.moveTo(leftCx + sigW * 0.5 + 16, 650);
    ctx.lineTo(leftCx + sigW * 0.5 + 48, 650);
    ctx.stroke();
    ctx.restore();

    // Primary Role Title & English Subtitle
    ctx.save();
    ctx.textAlign = 'center';
    ctx.textBaseline = 'alphabetic';
    ctx.fillStyle = '#f8fafc';
    ctx.font = '700 66px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(data.roleTitle, leftCx, 742);

    ctx.fillStyle = theme.secondary;
    ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(data.roleEnSubtitle, leftCx, 780);

    // Role tagline (wrapped cleanly up to 2 lines if needed)
    ctx.fillStyle = 'rgba(203, 213, 225, 0.82)';
    ctx.font = '400 22px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(fitTextEllipsis(ctx, data.roleTagline, 640), leftCx, 834);

    // Sub-role badges
    if (data.subRoleTitles.length > 0) {
      const subText = data.subRoleTitles.join('   ·   ');
      ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
      ctx.font = '500 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillText(subText, leftCx, 886);
    }

    // Optional memory note quote at bottom-left
    if (data.memoryNote) {
      ctx.fillStyle = theme.bezelRgba(0.76);
      ctx.font = 'italic 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillText(fitTextEllipsis(ctx, `“${data.memoryNote}”`, 640), leftCx, 944);
    }
    ctx.restore();

    // Vertical luminous hairline divider between left crest & right dossier
    const divX = 816;
    const divGrad = ctx.createLinearGradient(divX, 92, divX, H - 92);
    divGrad.addColorStop(0, 'rgba(255,255,255,0)');
    divGrad.addColorStop(0.2, theme.bezelRgba(0.24));
    divGrad.addColorStop(0.8, theme.bezelRgba(0.24));
    divGrad.addColorStop(1, 'rgba(255,255,255,0)');
    ctx.fillStyle = divGrad;
    ctx.fillRect(divX, 92, 1.5, H - 184);

    // -------------------------------------------------------------------------
    // RIGHT DOSSIER: Hardcore Stats + Brand-Icon Arsenal + Circadian + Pricing
    // -------------------------------------------------------------------------
    const rx = 876;
    const rw = W - rx - 82;
    let cy = 114;

    // Top serial header
    ctx.save();
    ctx.fillStyle = theme.secondary;
    ctx.beginPath();
    ctx.arc(rx + 6, cy - 6, 5, 0, Math.PI * 2);
    ctx.fill();
    ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(226, 232, 240, 0.86)';
    ctx.textAlign = 'left';
    ctx.fillText(`CPAMP · ${data.year} ANNUAL OBSIDIAN PASS`, rx + 22, cy);
    ctx.textAlign = 'right';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.62)';
    ctx.fillText(
      `NO.${data.year}-${String(data.activeDays).padStart(3, '0')}D`,
      rx + rw,
      cy
    );
    ctx.restore();

    cy += 24;
    ctx.fillStyle = 'rgba(255,255,255,0.09)';
    ctx.fillRect(rx, cy, rw, 1);
    cy += 40;

    // 4-Column Architectural Stat Strip (gracefully adapts when includeTokens is off)
    const stats: Array<{ label: string; value: string; sub: string; accent?: boolean }> =
      data.totalTokensText
        ? [
            {
              label: t('wrapped_story.pass_metric_tokens'),
              value: data.totalTokensText,
              sub: t('wrapped_story.pass_metric_tokens_sub', {
                calls: callsCompact,
                days: data.activeDays,
              }),
              accent: true,
            },
            {
              label: t('wrapped_story.pass_metric_cache'),
              value: data.cachePctText ?? '—',
              sub: data.cachedTokensText
                ? t('wrapped_story.pass_metric_cache_saved', { tokens: data.cachedTokensText })
                : t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
            },
            {
              label: t('wrapped_story.pass_metric_concurrency'),
              value: t('wrapped_story.pass_metric_concurrency_val', { peak: data.peakConcurrency }),
              sub: t('wrapped_story.pass_metric_concurrency_models', { count: data.distinctModels }),
            },
            {
              label: data.specialDateText
                ? `${t('wrapped_story.pass_metric_peak_day')} · ${formatDateShort(data.specialDateText, opts.language)}`
                : t('wrapped_story.pass_metric_peak_day'),
              value:
                data.peakDayTokensText ??
                t('wrapped_story.pass_metric_days_val', { days: data.activeDays }),
              sub: data.peakVsRatioText
                ? t('wrapped_story.pass_metric_peak_ratio', {
                    ratio: data.peakVsRatioText.replace(/×/g, ''),
                  })
                : t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
            },
          ]
        : [
            {
              label: t('wrapped_story.pass_metric_active_days'),
              value: t('wrapped_story.pass_metric_days_val', { days: data.activeDays }),
              sub: t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
              accent: true,
            },
            {
              label: t('wrapped_story.pass_metric_concurrency'),
              value: t('wrapped_story.pass_metric_concurrency_val', { peak: data.peakConcurrency }),
              sub: t('wrapped_story.pass_metric_concurrency_inflight'),
            },
            {
              label: t('wrapped_story.pass_metric_models'),
              value: t('wrapped_story.pass_metric_models_val', { count: data.distinctModels }),
              sub: t('wrapped_story.pass_metric_models_sub'),
            },
            {
              label: data.specialDateText
                ? t('wrapped_story.pass_metric_peak_day')
                : t('wrapped_story.pass_rhythm_plain'),
              value: data.specialDateText
                ? formatDateShort(data.specialDateText, opts.language)
                : data.peakCircadianLabel.slice(0, 5),
              sub: data.peakCircadianLabel,
            },
          ];

    const colW = rw / 4;
    stats.forEach((st, idx) => {
      const sx = rx + idx * colW;
      if (idx > 0) {
        ctx.fillStyle = 'rgba(255,255,255,0.08)';
        ctx.fillRect(sx - 12, cy - 12, 1, 108);
      }
      ctx.save();
      ctx.textAlign = 'left';
      ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
      ctx.font = '600 15px ui-monospace, "PingFang SC", monospace';
      ctx.fillText(st.label, sx, cy + 4);

      ctx.fillStyle = st.accent ? '#ffffff' : '#e2e8f0';
      ctx.font = '700 44px ui-monospace, "PingFang SC", monospace';
      ctx.fillText(fitTextEllipsis(ctx, st.value, colW - 22), sx, cy + 60);

      ctx.fillStyle = st.accent ? theme.secondary : 'rgba(148, 163, 184, 0.74)';
      ctx.font = '500 16px "PingFang SC", ui-monospace, sans-serif';
      ctx.fillText(fitTextEllipsis(ctx, st.sub, colW - 22), sx, cy + 90);
      ctx.restore();
    });

    cy += 132;
    ctx.fillStyle = 'rgba(255,255,255,0.09)';
    ctx.fillRect(rx, cy, rw, 1);
    cy += 34;

    // Top 3 Models Arsenal (only when includeModels is ON)
    if (data.models.length > 0) {
      ctx.save();
      ctx.textAlign = 'left';
      ctx.fillStyle = 'rgba(148, 163, 184, 0.68)';
      ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(t('wrapped_story.pass_top_models_head'), rx, cy);
      ctx.restore();
      cy += 32;

      const barColors = [theme.secondary, '#a78bfa', '#f59e0b'];
      data.models.forEach((m, idx) => {
        const rowY = cy + idx * 66;
        const barCol = barColors[idx] ?? theme.primary;
        const iconImg = getCachedIcon(m.iconUrl, iconMap);

        ctx.save();
        // Rank stamp
        ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = idx === 0 ? theme.secondary : 'rgba(148, 163, 184, 0.62)';
        ctx.textAlign = 'left';
        ctx.fillText(`0${idx + 1}`, rx, rowY + 4);

        let nameX = rx + 42;
        if (iconImg) {
          ctx.drawImage(iconImg, nameX, rowY - 17, 24, 24);
          nameX += 34;
        }

        // Model name
        ctx.fillStyle = '#f1f5f9';
        ctx.font = '600 22px ui-monospace, SFMono-Regular, Menlo, monospace';
        const maxNameW = rw - (nameX - rx) - (m.isCallLeader ? 240 : 120);
        const fittedName = fitTextEllipsis(ctx, m.name, maxNameW);
        ctx.fillText(fittedName, nameX, rowY + 4);

        // Call-leader inversion pill
        if (m.isCallLeader) {
          const nw = ctx.measureText(fittedName).width;
          const tagText = t('wrapped_story.pass_calls_leader_badge');
          const tagX = nameX + nw + 14;
          ctx.font = '600 14px "PingFang SC", ui-monospace, sans-serif';
          const tw = ctx.measureText(tagText).width + 20;
          ctx.fillStyle = 'rgba(245, 158, 11, 0.16)';
          ctx.strokeStyle = 'rgba(245, 158, 11, 0.52)';
          ctx.lineWidth = 1.2;
          ctx.beginPath();
          ctx.roundRect(tagX, rowY - 16, tw, 24, 12);
          ctx.fill();
          ctx.stroke();
          ctx.fillStyle = '#fbbf24';
          ctx.textAlign = 'center';
          ctx.fillText(tagText, tagX + tw * 0.5, rowY + 1);
        }

        // Share percentage right-aligned
        ctx.textAlign = 'right';
        ctx.fillStyle = idx === 0 ? '#ffffff' : 'rgba(226, 232, 240, 0.84)';
        ctx.font = '700 22px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(`${m.sharePct.toFixed(1)}%`, rx + rw, rowY + 4);

        // Luminous silk share bar
        const trackY = rowY + 20;
        ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
        ctx.beginPath();
        ctx.roundRect(rx, trackY, rw, 5, 3);
        ctx.fill();

        const fillW = Math.max(24, (Math.min(100, m.sharePct) / 100) * rw);
        const bgBar = ctx.createLinearGradient(rx, trackY, rx + fillW, trackY);
        bgBar.addColorStop(0, barCol);
        bgBar.addColorStop(1, theme.core);
        ctx.fillStyle = bgBar;
        ctx.beginPath();
        ctx.roundRect(rx, trackY, fillW, 5, 3);
        ctx.fill();
        ctx.restore();
      });

      cy += data.models.length * 66 + 22;
    }

    // Optional Cache-Savings Emerald Vault (when includePricing is ON)
    if (data.pricingText) {
      const boxH = 88;
      ctx.save();
      const vGrad = ctx.createLinearGradient(rx, cy, rx + rw, cy + boxH);
      vGrad.addColorStop(0, 'rgba(16, 185, 129, 0.14)');
      vGrad.addColorStop(1, 'rgba(59, 130, 246, 0.07)');
      ctx.fillStyle = vGrad;
      ctx.strokeStyle = 'rgba(16, 185, 129, 0.42)';
      ctx.lineWidth = 1.4;
      ctx.beginPath();
      ctx.roundRect(rx, cy, rw, boxH, 12);
      ctx.fill();
      ctx.stroke();

      if (data.cacheSavingText && data.noCacheCostText) {
        // 3-column pricing reversal strip: No-Cache ~~$128,587~~ | Cache Saved -$109,789 | Est. Net $18,799
        ctx.textAlign = 'left';
        ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
        ctx.font = '500 15px "PingFang SC", ui-monospace, sans-serif';
        ctx.fillText(t('wrapped_story.pass_price_no_cache'), rx + 24, cy + 30);
        ctx.fillStyle = 'rgba(148, 163, 184, 0.88)';
        ctx.font = '600 26px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.noCacheCostText, rx + 24, cy + 64);
        const sw = ctx.measureText(data.noCacheCostText).width;
        ctx.strokeStyle = 'rgba(244, 63, 94, 0.76)';
        ctx.lineWidth = 2;
        ctx.beginPath();
        ctx.moveTo(rx + 22, cy + 56);
        ctx.lineTo(rx + 26 + sw, cy + 56);
        ctx.stroke();

        // Center hero saving
        ctx.textAlign = 'center';
        ctx.fillStyle = '#34d399';
        ctx.font = '600 15px "PingFang SC", ui-monospace, sans-serif';
        ctx.fillText(
          data.savedPctText
            ? t('wrapped_story.pass_price_saved', { pct: data.savedPctText.replace(/%$/, '') })
            : t('wrapped_story.pass_metric_cache'),
          rx + rw * 0.5,
          cy + 30
        );
        ctx.font = '700 32px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.cacheSavingText, rx + rw * 0.5, cy + 66);

        // Right net estimate
        ctx.textAlign = 'right';
        ctx.fillStyle = 'rgba(226, 232, 240, 0.74)';
        ctx.font = '500 15px "PingFang SC", ui-monospace, sans-serif';
        ctx.fillText(t('wrapped_story.pass_price_est'), rx + rw - 24, cy + 30);
        ctx.fillStyle = '#f8fafc';
        ctx.font = '700 26px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.pricingText, rx + rw - 24, cy + 64);
      } else {
        ctx.textAlign = 'left';
        ctx.fillStyle = 'rgba(226, 232, 240, 0.8)';
        ctx.font = '500 18px "PingFang SC", sans-serif';
        ctx.fillText(t('wrapped_story.pass_price_est_only'), rx + 24, cy + 52);
        ctx.textAlign = 'right';
        ctx.fillStyle = '#34d399';
        ctx.font = '700 30px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.pricingText, rx + rw - 24, cy + 54);
      }
      ctx.restore();
      cy += boxH + 26;
    }

    // Bottom Strip: 24h Rhythm Micro-Ruler (left) + Primary Client Pill (right)
    const bottomStripY = Math.max(cy + 4, H - 248);
    ctx.save();
    ctx.textAlign = 'left';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.66)';
    ctx.font = '600 14px ui-monospace, "PingFang SC", monospace';
    ctx.fillText(
      t('wrapped_story.pass_rhythm_peak', { band: data.peakCircadianLabel }),
      rx,
      bottomStripY
    );
    drawCircadianMicroRuler(
      ctx,
      rx,
      bottomStripY + 12,
      540,
      78,
      data.circadianIntensities,
      data.peakCircadianBucket,
      theme
    );

    if (data.topClient) {
      const clientBoxX = rx + 580;
      const clientBoxW = rw - 580;
      ctx.fillStyle = 'rgba(148, 163, 184, 0.66)';
      ctx.font = '600 14px ui-monospace, "PingFang SC", monospace';
      ctx.fillText(t('wrapped_story.pass_primary_client'), clientBoxX, bottomStripY);

      const pillY = bottomStripY + 24;
      ctx.fillStyle = 'rgba(255, 255, 255, 0.04)';
      ctx.strokeStyle = theme.bezelRgba(0.22);
      ctx.lineWidth = 1.2;
      ctx.beginPath();
      ctx.roundRect(clientBoxX, pillY, clientBoxW, 52, 26);
      ctx.fill();
      ctx.stroke();

      let cxClient = clientBoxX + 22;
      const cImg = getCachedIcon(data.topClient.iconUrl, iconMap);
      if (cImg) {
        ctx.drawImage(cImg, cxClient, pillY + 13, 26, 26);
        cxClient += 36;
      }
      ctx.fillStyle = '#f1f5f9';
      ctx.font = '600 20px "PingFang SC", ui-monospace, sans-serif';
      ctx.textAlign = 'left';
      ctx.fillText(
        fitTextEllipsis(ctx, data.topClient.label, clientBoxW - (cxClient - clientBoxX) - 76),
        cxClient,
        pillY + 33
      );
      ctx.textAlign = 'right';
      ctx.fillStyle = theme.secondary;
      ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(`${Math.round(data.topClient.sharePct)}%`, clientBoxX + clientBoxW - 22, pillY + 33);
    }
    ctx.restore();

    // Bottom Colophon + Precision Barcode
    const footY = H - 84;
    ctx.fillStyle = 'rgba(255,255,255,0.08)';
    ctx.fillRect(rx, footY - 28, rw, 1);

    ctx.save();
    ctx.textAlign = 'left';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.62)';
    ctx.font = '500 16px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(`cpamp · ${data.year} annual wrapped`, rx, footY + 6);
    drawPrecisionBarcode(ctx, rx + rw - 240, footY - 12, 240, 26, theme.bezelRgba(0.75));
    ctx.restore();
    return;
  }

  // ===========================================================================
  // PORTRAIT LAYOUT (1080 × 1620 — Vertical Collector's Obsidian Pass)
  // ===========================================================================
  const W = 1080;
  const H = 1620;
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  paintObsidianCardBackdrop(ctx, W, H, theme);

  const px = 78;
  const pw = W - px * 2;

  // Header
  ctx.save();
  ctx.fillStyle = theme.secondary;
  ctx.beginPath();
  ctx.arc(px + 6, 94, 5, 0, Math.PI * 2);
  ctx.fill();
  ctx.font = '600 17px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillStyle = 'rgba(226, 232, 240, 0.84)';
  ctx.textAlign = 'left';
  ctx.fillText(`CPAMP · ${data.year} OBSIDIAN PASS`, px + 22, 100);
  ctx.textAlign = 'right';
  ctx.fillStyle = 'rgba(148, 163, 184, 0.62)';
  ctx.fillText(`NO.${data.year}-${String(data.activeDays).padStart(3, '0')}D`, px + pw, 100);
  ctx.restore();

  // Monumental 3D Silk-Woven Crest centered at top
  drawSilkCrestOnCanvas(ctx, W * 0.5, 306, 170, data.roleId, data.keycapMaterial);

  // Frameless etched signature
  const sigText = data.customTitle || `${data.year} · CPAMP`;
  ctx.save();
  ctx.font = '500 16px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillStyle = 'rgba(226, 232, 240, 0.72)';
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  const sigW = ctx.measureText(sigText).width;
  ctx.fillText(sigText, W * 0.5, 518);
  ctx.strokeStyle = theme.bezelRgba(0.32);
  ctx.lineWidth = 1.2;
  ctx.beginPath();
  ctx.moveTo(W * 0.5 - sigW * 0.5 - 42, 518);
  ctx.lineTo(W * 0.5 - sigW * 0.5 - 14, 518);
  ctx.moveTo(W * 0.5 + sigW * 0.5 + 14, 518);
  ctx.lineTo(W * 0.5 + sigW * 0.5 + 42, 518);
  ctx.stroke();
  ctx.restore();

  // Role Title + Subtitle + Tagline
  ctx.save();
  ctx.textAlign = 'center';
  ctx.fillStyle = '#f8fafc';
  ctx.font = '700 62px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
  ctx.fillText(data.roleTitle, W * 0.5, 594);

  ctx.fillStyle = theme.secondary;
  ctx.font = '600 17px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillText(data.roleEnSubtitle, W * 0.5, 628);

  ctx.fillStyle = 'rgba(203, 213, 225, 0.82)';
  ctx.font = '400 21px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
  ctx.fillText(fitTextEllipsis(ctx, data.roleTagline, pw - 20), W * 0.5, 670);

  if (data.subRoleTitles.length > 0) {
    ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
    ctx.font = '500 18px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(data.subRoleTitles.join('   ·   '), W * 0.5, 708);
  }
  ctx.restore();

  let cy = 740;
  ctx.fillStyle = 'rgba(255,255,255,0.09)';
  ctx.fillRect(px, cy, pw, 1);
  cy += 28;

  // 2×2 Architectural Stats
  const pStats: Array<{ label: string; value: string; sub: string; accent?: boolean }> =
    data.totalTokensText
      ? [
          {
            label: t('wrapped_story.pass_metric_tokens'),
            value: data.totalTokensText,
            sub: t('wrapped_story.pass_metric_tokens_sub', {
              calls: callsCompact,
              days: data.activeDays,
            }),
            accent: true,
          },
          {
            label: t('wrapped_story.pass_metric_cache'),
            value: data.cachePctText ?? '—',
            sub: data.cachedTokensText
              ? t('wrapped_story.pass_metric_cache_saved', { tokens: data.cachedTokensText })
              : t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
          },
          {
            label: t('wrapped_story.pass_metric_concurrency'),
            value: t('wrapped_story.pass_metric_concurrency_val', { peak: data.peakConcurrency }),
            sub: t('wrapped_story.pass_metric_concurrency_models', { count: data.distinctModels }),
          },
          {
            label: data.specialDateText
              ? `${t('wrapped_story.pass_metric_peak_day')} · ${formatDateShort(data.specialDateText, opts.language)}`
              : t('wrapped_story.pass_metric_peak_day'),
            value:
              data.peakDayTokensText ??
              t('wrapped_story.pass_metric_days_val', { days: data.activeDays }),
            sub: data.peakVsRatioText
              ? t('wrapped_story.pass_metric_peak_ratio', {
                  ratio: data.peakVsRatioText.replace(/×/g, ''),
                })
              : t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
          },
        ]
      : [
          {
            label: t('wrapped_story.pass_metric_active_days'),
            value: t('wrapped_story.pass_metric_days_val', { days: data.activeDays }),
            sub: t('wrapped_story.pass_metric_streak_sub', { days: data.longestStreakDays }),
            accent: true,
          },
          {
            label: t('wrapped_story.pass_metric_concurrency'),
            value: t('wrapped_story.pass_metric_concurrency_val', { peak: data.peakConcurrency }),
            sub: t('wrapped_story.pass_metric_concurrency_inflight'),
          },
          {
            label: t('wrapped_story.pass_metric_models'),
            value: t('wrapped_story.pass_metric_models_val', { count: data.distinctModels }),
            sub: t('wrapped_story.pass_metric_models_sub'),
          },
          {
            label: data.specialDateText
              ? t('wrapped_story.pass_metric_peak_day')
              : t('wrapped_story.pass_rhythm_plain'),
            value: data.specialDateText
              ? formatDateShort(data.specialDateText, opts.language)
              : data.peakCircadianLabel.slice(0, 5),
            sub: data.peakCircadianLabel,
          },
        ];

  const halfW = pw / 2;
  pStats.forEach((st, idx) => {
    const col = idx % 2;
    const row = Math.floor(idx / 2);
    const sx = px + col * halfW + (col === 1 ? 26 : 0);
    const sy = cy + row * 98;
    if (col === 1) {
      ctx.fillStyle = 'rgba(255,255,255,0.08)';
      ctx.fillRect(px + halfW, sy - 4, 1, 78);
    }
    ctx.save();
    ctx.textAlign = 'left';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
    ctx.font = '600 14px ui-monospace, "PingFang SC", monospace';
    ctx.fillText(st.label, sx, sy + 8);
    ctx.fillStyle = st.accent ? '#ffffff' : '#e2e8f0';
    ctx.font = '700 40px ui-monospace, "PingFang SC", monospace';
    ctx.fillText(fitTextEllipsis(ctx, st.value, halfW - 32), sx, sy + 52);
    ctx.fillStyle = st.accent ? theme.secondary : 'rgba(148, 163, 184, 0.72)';
    ctx.font = '500 15px "PingFang SC", ui-monospace, sans-serif';
    ctx.fillText(fitTextEllipsis(ctx, st.sub, halfW - 32), sx, sy + 78);
    ctx.restore();
  });

  cy += 206;
  ctx.fillStyle = 'rgba(255,255,255,0.09)';
  ctx.fillRect(px, cy, pw, 1);
  cy += 28;

  // Top 3 Models (when includeModels ON)
  if (data.models.length > 0) {
    ctx.save();
    ctx.textAlign = 'left';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.68)';
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(t('wrapped_story.pass_top_models_head'), px, cy);
    ctx.restore();
    cy += 32;

    const barColors = [theme.secondary, '#a78bfa', '#f59e0b'];
    data.models.forEach((m, idx) => {
      const rowY = cy + idx * 54;
      const barCol = barColors[idx] ?? theme.primary;
      const iconImg = getCachedIcon(m.iconUrl, iconMap);

      ctx.save();
      ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillStyle = idx === 0 ? theme.secondary : 'rgba(148, 163, 184, 0.62)';
      ctx.textAlign = 'left';
      ctx.fillText(`0${idx + 1}`, px, rowY + 4);

      let nameX = px + 42;
      if (iconImg) {
        ctx.drawImage(iconImg, nameX, rowY - 16, 22, 22);
        nameX += 32;
      }
      ctx.fillStyle = '#f1f5f9';
      ctx.font = '600 21px ui-monospace, SFMono-Regular, Menlo, monospace';
      const maxNameW = pw - (nameX - px) - (m.isCallLeader ? 220 : 110);
      const fitted = fitTextEllipsis(ctx, m.name, maxNameW);
      ctx.fillText(fitted, nameX, rowY + 4);

      if (m.isCallLeader) {
        const nw = ctx.measureText(fitted).width;
        const tagText = t('wrapped_story.pass_calls_leader_badge');
        const tagX = nameX + nw + 12;
        ctx.font = '600 13px "PingFang SC", ui-monospace, sans-serif';
        const tw = ctx.measureText(tagText).width + 18;
        ctx.fillStyle = 'rgba(245, 158, 11, 0.16)';
        ctx.strokeStyle = 'rgba(245, 158, 11, 0.52)';
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(tagX, rowY - 15, tw, 22, 11);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = '#fbbf24';
        ctx.textAlign = 'center';
        ctx.fillText(tagText, tagX + tw * 0.5, rowY);
      }

      ctx.textAlign = 'right';
      ctx.fillStyle = idx === 0 ? '#ffffff' : 'rgba(226, 232, 240, 0.84)';
      ctx.font = '700 21px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(`${m.sharePct.toFixed(1)}%`, px + pw, rowY + 4);

      const trackY = rowY + 18;
      ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
      ctx.beginPath();
      ctx.roundRect(px, trackY, pw, 4.5, 2.5);
      ctx.fill();

      const fillW = Math.max(20, (Math.min(100, m.sharePct) / 100) * pw);
      const bgBar = ctx.createLinearGradient(px, trackY, px + fillW, trackY);
      bgBar.addColorStop(0, barCol);
      bgBar.addColorStop(1, theme.core);
      ctx.fillStyle = bgBar;
      ctx.beginPath();
      ctx.roundRect(px, trackY, fillW, 4.5, 2.5);
      ctx.fill();
      ctx.restore();
    });
    cy += data.models.length * 54 + 20;
  }

  // Optional Pricing Reversal Vault
  if (data.pricingText) {
    const boxH = 78;
    ctx.save();
    const vGrad = ctx.createLinearGradient(px, cy, px + pw, cy + boxH);
    vGrad.addColorStop(0, 'rgba(16, 185, 129, 0.14)');
    vGrad.addColorStop(1, 'rgba(59, 130, 246, 0.07)');
    ctx.fillStyle = vGrad;
    ctx.strokeStyle = 'rgba(16, 185, 129, 0.42)';
    ctx.lineWidth = 1.4;
    ctx.beginPath();
    ctx.roundRect(px, cy, pw, boxH, 12);
    ctx.fill();
    ctx.stroke();

    if (data.cacheSavingText && data.noCacheCostText) {
      ctx.textAlign = 'left';
      ctx.fillStyle = 'rgba(148, 163, 184, 0.8)';
      ctx.font = '500 14px "PingFang SC", ui-monospace, sans-serif';
      ctx.fillText(t('wrapped_story.pass_price_no_cache'), px + 22, cy + 27);
      ctx.font = '600 23px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.noCacheCostText, px + 22, cy + 58);
      const sw = ctx.measureText(data.noCacheCostText).width;
      ctx.strokeStyle = 'rgba(244, 63, 94, 0.76)';
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.moveTo(px + 20, cy + 50);
      ctx.lineTo(px + 24 + sw, cy + 50);
      ctx.stroke();

      ctx.textAlign = 'center';
      ctx.fillStyle = '#34d399';
      ctx.font = '600 14px "PingFang SC", ui-monospace, sans-serif';
      ctx.fillText(
        data.savedPctText
          ? t('wrapped_story.pass_price_saved_compact', {
              pct: data.savedPctText.replace(/%$/, ''),
            })
          : t('wrapped_story.pass_metric_cache'),
        W * 0.5,
        cy + 27
      );
      ctx.font = '700 28px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.cacheSavingText, W * 0.5, cy + 59);

      ctx.textAlign = 'right';
      ctx.fillStyle = 'rgba(226, 232, 240, 0.74)';
      ctx.font = '500 14px "PingFang SC", ui-monospace, sans-serif';
      ctx.fillText(t('wrapped_story.pass_price_est'), px + pw - 22, cy + 27);
      ctx.fillStyle = '#f8fafc';
      ctx.font = '700 23px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.pricingText, px + pw - 22, cy + 58);
    } else {
      ctx.textAlign = 'left';
      ctx.fillStyle = 'rgba(226, 232, 240, 0.8)';
      ctx.font = '500 17px "PingFang SC", sans-serif';
      ctx.fillText(t('wrapped_story.pass_price_est_only'), px + 22, cy + 47);
      ctx.textAlign = 'right';
      ctx.fillStyle = '#34d399';
      ctx.font = '700 26px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.pricingText, px + pw - 22, cy + 49);
    }
    ctx.restore();
    cy += boxH + 22;
  }

  // Circadian Rhythm + Client Pill (clamped safely above bottom colophon)
  const rhythmY = Math.min(Math.max(cy + 10, H - 278), H - 246);
  ctx.save();
  ctx.textAlign = 'left';
  ctx.fillStyle = 'rgba(148, 163, 184, 0.66)';
  ctx.font = '600 14px ui-monospace, "PingFang SC", monospace';
  ctx.fillText(
    t('wrapped_story.pass_rhythm_peak', { band: data.peakCircadianLabel }),
    px,
    rhythmY
  );
  drawCircadianMicroRuler(
    ctx,
    px,
    rhythmY + 12,
    510,
    76,
    data.circadianIntensities,
    data.peakCircadianBucket,
    theme
  );

  if (data.topClient) {
    const cX = px + 545;
    const cW = pw - 545;
    ctx.fillStyle = 'rgba(148, 163, 184, 0.66)';
    ctx.font = '600 14px ui-monospace, "PingFang SC", monospace';
    ctx.fillText(t('wrapped_story.pass_primary_client'), cX, rhythmY);
    const pillY = rhythmY + 24;
    ctx.fillStyle = 'rgba(255, 255, 255, 0.04)';
    ctx.strokeStyle = theme.bezelRgba(0.22);
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.roundRect(cX, pillY, cW, 50, 25);
    ctx.fill();
    ctx.stroke();

    let tx = cX + 18;
    const cImg = getCachedIcon(data.topClient.iconUrl, iconMap);
    if (cImg) {
      ctx.drawImage(cImg, tx, pillY + 13, 24, 24);
      tx += 32;
    }
    ctx.fillStyle = '#f1f5f9';
    ctx.font = '600 18px "PingFang SC", ui-monospace, sans-serif';
    ctx.textAlign = 'left';
    ctx.fillText(fitTextEllipsis(ctx, data.topClient.label, cW - (tx - cX) - 64), tx, pillY + 32);
    ctx.textAlign = 'right';
    ctx.fillStyle = theme.secondary;
    ctx.font = '600 17px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(`${Math.round(data.topClient.sharePct)}%`, cX + cW - 18, pillY + 32);
  }
  ctx.restore();

  if (data.memoryNote) {
    ctx.save();
    ctx.textAlign = 'center';
    ctx.fillStyle = theme.bezelRgba(0.76);
    ctx.font = 'italic 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(fitTextEllipsis(ctx, `“${data.memoryNote}”`, pw), W * 0.5, H - 134);
    ctx.restore();
  }

  // Footer Colophon
  const footY = H - 76;
  ctx.fillStyle = 'rgba(255,255,255,0.08)';
  ctx.fillRect(px, footY - 26, pw, 1);
  ctx.save();
  ctx.textAlign = 'left';
  ctx.fillStyle = 'rgba(148, 163, 184, 0.62)';
  ctx.font = '500 15px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillText(`cpamp · ${data.year} annual wrapped`, px, footY + 6);
  drawPrecisionBarcode(ctx, px + pw - 220, footY - 12, 220, 24, theme.bezelRgba(0.75));
  ctx.restore();
}

// ============================================================================
// Backwards-Compatible Entrypoints (upgraded to Obsidian Black-Titanium DNA)
// ============================================================================
export function renderKeycapCardCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  renderObsidianPassCanvas(canvas, model, opts, 'portrait');
}

export function renderReceiptCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  renderObsidianPassCanvas(canvas, model, opts, 'portrait');
}

export function renderConcertPosterCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  renderObsidianPassCanvas(canvas, model, opts, 'landscape');
}

// ============================================================================
// Bespoke Per-Act Cinema Still Renderer (Acts 00–07, 1920x1080 Obsidian Silk-Light)
// ============================================================================

function drawCpampHexMark(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  radius: number,
  theme: MaterialTheme,
  iconMap?: Map<string, HTMLImageElement>
): void {
  const brandImg = getCachedIcon(cpampSymbolColor, iconMap);
  if (brandImg) {
    const h = radius * 2;
    const w = h * (brandImg.naturalWidth / Math.max(1, brandImg.naturalHeight));
    ctx.save();
    ctx.drawImage(brandImg, cx - w * 0.5, cy - h * 0.5, w, h);
    ctx.restore();
    return;
  }
  // Crisp vector hex fallback (e.g. headless test canvas without decoded SVG image)
  ctx.save();
  ctx.strokeStyle = theme.secondary;
  ctx.lineWidth = Math.max(1.5, radius * 0.14);
  ctx.beginPath();
  for (let i = 0; i < 6; i += 1) {
    const a = -Math.PI * 0.5 + (i * Math.PI) / 3;
    const x = cx + Math.cos(a) * radius * 0.92;
    const y = cy + Math.sin(a) * radius * 0.92;
    if (i === 0) ctx.moveTo(x, y);
    else ctx.lineTo(x, y);
  }
  ctx.closePath();
  ctx.stroke();
  ctx.fillStyle = theme.core;
  ctx.beginPath();
  ctx.arc(cx, cy, radius * 0.24, 0, Math.PI * 2);
  ctx.fill();
  ctx.restore();
}

function drawActEditorialHeader(
  ctx: CanvasRenderingContext2D,
  W: number,
  actIdx: number,
  actTitle: string,
  theme: MaterialTheme,
  iconMap?: Map<string, HTMLImageElement>,
  accentColor?: string
): void {
  const padX = 96;
  const topY = 82;
  ctx.save();
  drawCpampHexMark(ctx, padX + 12, topY + 2, 12, theme, iconMap);
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillStyle = 'rgba(226, 232, 240, 0.86)';
  ctx.fillText('CPAMP', padX + 34, topY + 2);

  ctx.fillStyle = 'rgba(148, 163, 184, 0.45)';
  ctx.fillText('·', padX + 104, topY + 2);

  ctx.fillStyle = accentColor || theme.secondary;
  ctx.fillText(`${String(actIdx).padStart(2, '0')} · ${actTitle}`, padX + 124, topY + 2);

  ctx.textAlign = 'right';
  ctx.fillStyle = 'rgba(148, 163, 184, 0.56)';
  ctx.font = '500 16px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillText(`ACT ${String(actIdx).padStart(2, '0')} / 08`, W - padX, topY + 2);
  ctx.restore();
}

function drawActBrandColophonFooter(
  ctx: CanvasRenderingContext2D,
  W: number,
  H: number,
  year: number,
  scopeLabel: string,
  theme: MaterialTheme,
  iconMap?: Map<string, HTMLImageElement>
): void {
  const padX = 96;
  const footY = H - 72;
  ctx.save();
  ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
  ctx.fillRect(padX, footY - 28, W - padX * 2, 1);

  drawCpampHexMark(ctx, padX + 11, footY + 3, 11, theme, iconMap);

  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.font = '600 16px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillStyle = 'rgba(241, 245, 249, 0.88)';
  ctx.fillText('CPAMP', padX + 32, footY + 3);

  ctx.font = '500 15px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.fillStyle = 'rgba(148, 163, 184, 0.62)';
  ctx.fillText(`·  AFTER ENTER  ·  ${year}  ·  ${scopeLabel}`, padX + 102, footY + 3);

  drawPrecisionBarcode(ctx, W - padX - 210, footY - 10, 210, 22, theme.bezelRgba(0.72));
  ctx.restore();
}

function drawCelestialCompass(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  radius: number,
  theme: MaterialTheme
): void {
  ctx.save();
  // Ambient aura
  const aura = ctx.createRadialGradient(cx, cy, 0, cx, cy, radius * 1.45);
  aura.addColorStop(0, theme.glowRgba(0.2));
  aura.addColorStop(0.55, theme.secondaryRgba(0.06));
  aura.addColorStop(1, 'rgba(0,0,0,0)');
  ctx.fillStyle = aura;
  ctx.beginPath();
  ctx.arc(cx, cy, radius * 1.45, 0, Math.PI * 2);
  ctx.fill();

  // Outer faint ring
  ctx.strokeStyle = theme.bezelRgba(0.18);
  ctx.lineWidth = 1.2;
  ctx.beginPath();
  ctx.arc(cx, cy, radius, 0, Math.PI * 2);
  ctx.stroke();

  // 72 precision ticks
  for (let i = 0; i < 72; i += 1) {
    const a = (i / 72) * Math.PI * 2 - Math.PI * 0.5;
    const isCardinal = i % 18 === 0;
    const isMajor = i % 6 === 0;
    const len = isCardinal ? 14 : isMajor ? 9 : 5;
    const r0 = radius - len;
    ctx.strokeStyle = isCardinal
      ? theme.secondaryRgba(0.78)
      : isMajor
        ? theme.bezelRgba(0.42)
        : theme.bezelRgba(0.18);
    ctx.lineWidth = isCardinal ? 1.8 : 1;
    ctx.beginPath();
    ctx.moveTo(cx + Math.cos(a) * r0, cy + Math.sin(a) * r0);
    ctx.lineTo(cx + Math.cos(a) * radius, cy + Math.sin(a) * radius);
    ctx.stroke();
  }

  // Inner dashed ring
  ctx.strokeStyle = theme.secondaryRgba(0.26);
  ctx.lineWidth = 1.1;
  ctx.setLineDash([4, 7]);
  ctx.beginPath();
  ctx.arc(cx, cy, radius * 0.72, 0, Math.PI * 2);
  ctx.stroke();
  ctx.setLineDash([]);
  ctx.restore();
}

function drawRoundedIconChip(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  size: number,
  iconUrl: string | null,
  fallbackColor: string,
  iconMap?: Map<string, HTMLImageElement>
): void {
  const img = getCachedIcon(iconUrl, iconMap);
  if (img) {
    ctx.save();
    ctx.drawImage(img, x, y, size, size);
    ctx.restore();
    return;
  }
  ctx.save();
  ctx.fillStyle = fallbackColor;
  ctx.beginPath();
  ctx.arc(x + size * 0.5, y + size * 0.5, size * 0.32, 0, Math.PI * 2);
  ctx.fill();
  ctx.restore();
}

function formatActClock(ms: number, isZh: boolean): string {
  if (!ms || !Number.isFinite(ms)) return isZh ? '峰值时刻' : 'PEAK MOMENT';
  const d = new Date(ms);
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  const ss = String(d.getSeconds()).padStart(2, '0');
  return `${hh}:${mm}:${ss}`;
}

export function renderSceneShareCardCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  sceneId: AfterEnterSceneId,
  opts: PublicShareOptions,
  iconMap?: Map<string, HTMLImageElement>
): void {
  if (sceneId === 'after_enter') {
    renderObsidianPassCanvas(canvas, model, opts, 'landscape', iconMap);
    return;
  }

  const data = projectPublicShare(model, opts);
  const theme = getMaterialTheme(data.keycapMaterial);
  const isZh = opts.language.toLowerCase().startsWith('zh');
  const W = 1920;
  const H = 1080;

  if (canvas.width !== W) canvas.width = W;
  if (canvas.height !== H) canvas.height = H;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  paintObsidianCardBackdrop(ctx, W, H, theme);

  const actNamesZh: Record<AfterEnterSceneId, string> = {
    overture: '开场',
    first_light: '第一盏灯',
    scale: '年度规模',
    guess_lead: '年度主角',
    remember_day: '那一天',
    polyphony: '同时发生',
    receipt: '年度小票',
    identity: '年度信物',
    after_enter: '回车之后',
  };
  const actNamesEn: Record<AfterEnterSceneId, string> = {
    overture: 'OVERTURE',
    first_light: 'FIRST LIGHT',
    scale: 'ANNUAL SCALE',
    guess_lead: 'THE LEAD',
    remember_day: 'THAT DAY',
    polyphony: 'SIMULTANEOUS',
    receipt: 'OPTICAL LEDGER',
    identity: 'ANNUAL CREST',
    after_enter: 'AFTER ENTER',
  };
  const actTitle = isZh ? actNamesZh[sceneId] : actNamesEn[sceneId];
  const scopeLabel = model.isInstanceScope
    ? isZh
      ? '全部汇总'
      : 'INSTANCE'
    : model.scopeLabel || (isZh ? '全部汇总' : 'INSTANCE');

  if (sceneId === 'overture') {
    drawActEditorialHeader(ctx, W, 0, actTitle, theme, iconMap);
    const cx = W * 0.5;
    const cy = H * 0.49;
    drawCelestialCompass(ctx, cx, cy, 240, theme);
    drawCpampHexMark(ctx, cx, cy - 20, 62, theme, iconMap);

    ctx.save();
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.font = '600 22px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(241, 245, 249, 0.92)';
    ctx.fillText(`— ${data.year} · CPAMP —`, cx, cy + 72);

    ctx.font = '700 44px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(isZh ? '回车之后' : 'AFTER ENTER', cx, cy + 134);

    ctx.font = '500 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
    ctx.fillText(
      isZh ? '这一年你与模型共同点亮的每一刻' : 'Every luminous moment co-authored with your models',
      cx,
      cy + 182
    );

    // 4 floating borderless constellation shards
    const shards: Array<{ x: number; y: number; value: string; label: string; align: CanvasTextAlign }> = [
      {
        x: 240,
        y: 340,
        value: `${data.activeDays}${isZh ? ' 天' : ' d'}`,
        label: isZh ? '点亮天数' : 'ACTIVE DAYS',
        align: 'left',
      },
      {
        x: W - 240,
        y: 340,
        value: data.totalTokensText || `${data.totalRequests.toLocaleString()}`,
        label: data.totalTokensText
          ? isZh
            ? '年度吞吐'
            : 'TOTAL TOKENS'
          : isZh
            ? '年度调用'
            : 'TOTAL CALLS',
        align: 'right',
      },
      {
        x: 240,
        y: 670,
        value: `${data.peakConcurrency}×`,
        label: isZh ? '峰值并发' : 'PEAK CONCURRENCY',
        align: 'left',
      },
      {
        x: W - 240,
        y: 670,
        value: data.roleTitle,
        label: isZh ? '年度信物' : 'ANNUAL IDENTITY',
        align: 'right',
      },
    ];
    for (const s of shards) {
      ctx.textAlign = s.align;
      ctx.font = '700 40px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = '#f8fafc';
      ctx.fillText(fitTextEllipsis(ctx, s.value, 380), s.x, s.y);
      ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillStyle = theme.secondaryRgba(0.75);
      ctx.fillText(s.label, s.x, s.y + 38);
    }

    // Bare floating brand icons along bottom arc if models allowed
    if (data.models.length > 0) {
      const icons = data.models.slice(0, 3);
      const startX = cx - ((icons.length - 1) * 56) * 0.5;
      icons.forEach((m, idx) => {
        drawRoundedIconChip(
          ctx,
          startX + idx * 56 - 16,
          cy + 224,
          32,
          m.iconUrl,
          STAGE_MODEL_COLORS[idx % STAGE_MODEL_COLORS.length],
          iconMap
        );
      });
    }
    ctx.restore();
  } else if (sceneId === 'first_light') {
    drawActEditorialHeader(ctx, W, 1, actTitle, theme, iconMap, '#38bdf8');
    const heroText =
      opts.includeDates && model.firstDate
        ? formatDateShort(model.firstDate, isZh)
        : `${data.year}`;

    ctx.save();
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.font = '700 84px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(heroText, W * 0.5, 224);

    ctx.font = '500 24px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(203, 213, 225, 0.84)';
    ctx.fillText(
      isZh
        ? `${data.activeDays} 个活跃日  ·  最长连续 ${data.longestStreakDays} 天  ·  ${data.distinctModels} 款模型同行`
        : `${data.activeDays} active days  ·  ${data.longestStreakDays}-day streak  ·  ${data.distinctModels} models`,
      W * 0.5,
      298
    );

    // 365-day silk star-mountain + mirror reflection
    const chartLeft = 140;
    const chartRight = W - 140;
    const chartW = chartRight - chartLeft;
    const baseY = 696;
    const maxRise = 260;

    // Build smooth 72-bucket profile from real cityTowers
    const bins = new Array<number>(72).fill(0);
    let peakBin = 0;
    let peakBinVal = 0;
    for (const pt of model.cityTowers) {
      const idx = Math.min(71, Math.max(0, Math.floor((pt.dayIndex / 366) * 72)));
      bins[idx] = Math.max(bins[idx], pt.heightNorm);
      if (pt.isPeak || bins[idx] > peakBinVal) {
        if (bins[idx] >= peakBinVal) {
          peakBinVal = bins[idx];
          peakBin = idx;
        }
      }
    }

    // Horizon line
    ctx.strokeStyle = 'rgba(148, 163, 184, 0.22)';
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.moveTo(chartLeft, baseY);
    ctx.lineTo(chartRight, baseY);
    ctx.stroke();

    // Smooth ridge polygon + glow stroke
    const pts = bins.map((v, i) => ({
      x: chartLeft + (i / 71) * chartW,
      y: baseY - Math.max(4, v * maxRise),
    }));

    const fillGrad = ctx.createLinearGradient(0, baseY - maxRise, 0, baseY);
    fillGrad.addColorStop(0, 'rgba(56, 189, 248, 0.42)');
    fillGrad.addColorStop(0.65, 'rgba(59, 130, 246, 0.14)');
    fillGrad.addColorStop(1, 'rgba(59, 130, 246, 0)');

    ctx.beginPath();
    ctx.moveTo(pts[0].x, baseY);
    for (let i = 0; i < pts.length; i += 1) {
      const p = pts[i];
      if (i === 0) ctx.lineTo(p.x, p.y);
      else {
        const prev = pts[i - 1];
        const mx = (prev.x + p.x) * 0.5;
        ctx.quadraticCurveTo(prev.x, prev.y, mx, (prev.y + p.y) * 0.5);
      }
    }
    ctx.lineTo(pts[pts.length - 1].x, pts[pts.length - 1].y);
    ctx.lineTo(pts[pts.length - 1].x, baseY);
    ctx.closePath();
    ctx.fillStyle = fillGrad;
    ctx.fill();

    // Upper luminous silk ridge
    const lineGrad = ctx.createLinearGradient(chartLeft, 0, chartRight, 0);
    lineGrad.addColorStop(0, '#3b82f6');
    lineGrad.addColorStop(0.5, '#38bdf8');
    lineGrad.addColorStop(1, '#fbbf24');
    ctx.strokeStyle = lineGrad;
    ctx.lineWidth = 3;
    ctx.beginPath();
    pts.forEach((p, i) => {
      if (i === 0) ctx.moveTo(p.x, p.y);
      else {
        const prev = pts[i - 1];
        ctx.quadraticCurveTo(prev.x, prev.y, (prev.x + p.x) * 0.5, (prev.y + p.y) * 0.5);
      }
    });
    ctx.stroke();

    // Mirror reflection below horizon
    const reflGrad = ctx.createLinearGradient(0, baseY, 0, baseY + 120);
    reflGrad.addColorStop(0, 'rgba(56, 189, 248, 0.16)');
    reflGrad.addColorStop(1, 'rgba(56, 189, 248, 0)');
    ctx.beginPath();
    ctx.moveTo(pts[0].x, baseY);
    pts.forEach((p) => {
      const dy = (baseY - p.y) * 0.42;
      ctx.lineTo(p.x, baseY + dy);
    });
    ctx.lineTo(pts[pts.length - 1].x, baseY);
    ctx.closePath();
    ctx.fillStyle = reflGrad;
    ctx.fill();

    // Peak star beacon
    const peakPt = pts[peakBin] || pts[pts.length - 1];
    drawDiamondFlare(ctx, peakPt.x, peakPt.y, 44, {
      ...theme,
      primary: '#f59e0b',
      secondary: '#fcd34d',
      core: '#fffbeb',
      glowRgba: (a) => `rgba(245, 158, 11, ${a})`,
      secondaryRgba: (a) => `rgba(252, 211, 77, ${a})`,
      bezelRgba: (a) => `rgba(253, 230, 138, ${a})`,
    });

    // Month axis markers
    ctx.font = '500 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.55)';
    const months = ['JAN', 'MAR', 'MAY', 'JUL', 'SEP', 'NOV', 'DEC'];
    months.forEach((mLabel, i) => {
      const mx = chartLeft + (i / (months.length - 1)) * chartW;
      ctx.textAlign = i === 0 ? 'left' : i === months.length - 1 ? 'right' : 'center';
      ctx.fillText(mLabel, mx, baseY + 132);
    });
    ctx.restore();
  } else if (sceneId === 'scale') {
    drawActEditorialHeader(ctx, W, 2, actTitle, theme, iconMap, '#38bdf8');
    const cx = W * 0.5;
    const cy = 485;
    const R = 250;

    drawCelestialCompass(ctx, cx, cy, R + 42, theme);

    // Segmented silk attribution ring
    const total = Math.max(1, model.totalTokens);
    const segs = [
      { ratio: model.cacheReadTokens / total, color: '#34d399', label: isZh ? '缓存命中' : 'CACHE' },
      { ratio: model.regularOutputTokens / total, color: '#38bdf8', label: isZh ? '常规输出' : 'OUTPUT' },
      { ratio: model.reasoningTokens / total, color: '#a78bfa', label: isZh ? '深度思考' : 'REASONING' },
      {
        ratio: Math.max(
          0.02,
          (total - model.cacheReadTokens - model.regularOutputTokens - model.reasoningTokens) / total
        ),
        color: '#fbbf24',
        label: isZh ? '直接输入' : 'INPUT',
      },
    ];
    let angle = -Math.PI * 0.5;
    ctx.save();
    for (const s of segs) {
      const span = Math.max(0.06, s.ratio * Math.PI * 2 - 0.04);
      ctx.strokeStyle = s.color;
      ctx.lineWidth = 16;
      ctx.lineCap = 'round';
      ctx.shadowColor = s.color;
      ctx.shadowBlur = 18;
      ctx.beginPath();
      ctx.arc(cx, cy, R, angle, angle + span);
      ctx.stroke();
      angle += s.ratio * Math.PI * 2;
    }
    ctx.shadowBlur = 0;

    // Center hero metric
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    const centerVal = data.totalTokensText || `${data.totalRequests.toLocaleString()}`;
    const centerSub = data.totalTokensText
      ? isZh
        ? '年度总 Token 吞吐'
        : 'ANNUAL TOTAL TOKENS'
      : isZh
        ? '年度总请求次数'
        : 'ANNUAL REQUESTS';
    ctx.font = '700 72px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(centerVal, cx, cy - 16);
    ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.8)';
    ctx.fillText(centerSub, cx, cy + 44);

    if (data.cachePctText) {
      ctx.font = '600 22px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = '#34d399';
      ctx.fillText(
        isZh ? `缓存命中率 ${data.cachePctText}` : `Cache Hit ${data.cachePctText}`,
        cx,
        cy + 88
      );
    }

    // Bottom 4-column telemetry row
    const stats = [
      {
        label: isZh ? '活跃天数' : 'ACTIVE DAYS',
        value: `${data.activeDays}${isZh ? ' 天' : ' d'}`,
        color: '#38bdf8',
      },
      {
        label: isZh ? '累计请求' : 'REQUESTS',
        value: data.totalRequests.toLocaleString(),
        color: '#a78bfa',
      },
      {
        label: isZh ? '缓存命中率' : 'CACHE HIT',
        value: data.cachePctText || `${Math.round(model.cacheHitRatio * 100)}%`,
        color: '#34d399',
      },
      {
        label: isZh ? '调用模型' : 'MODELS',
        value: `${data.distinctModels}`,
        color: '#fbbf24',
      },
    ];
    const rowY = 865;
    const colW = (W - 280) / 4;
    stats.forEach((st, i) => {
      const sx = 140 + colW * (i + 0.5);
      ctx.font = '700 34px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = '#f8fafc';
      ctx.fillText(st.value, sx, rowY);
      ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillStyle = st.color;
      ctx.fillText(st.label, sx, rowY + 34);
    });
    ctx.restore();
  } else if (sceneId === 'guess_lead') {
    drawActEditorialHeader(ctx, W, 3, actTitle, theme, iconMap, '#a78bfa');

    // Left: 3D tilted triple-orbit gyroscope
    const cx = 560;
    const cy = 530;
    ctx.save();
    const orbitSpecs = [
      { rx: 290, ry: 112, rot: -0.34, color: STAGE_MODEL_COLORS[0] },
      { rx: 235, ry: 96, rot: 0.28, color: STAGE_MODEL_COLORS[1] },
      { rx: 175, ry: 74, rot: -0.82, color: STAGE_MODEL_COLORS[2] },
    ];
    orbitSpecs.forEach((orb, idx) => {
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(orb.rot);
      ctx.strokeStyle = orb.color;
      ctx.globalAlpha = idx === 0 ? 0.78 : 0.48;
      ctx.lineWidth = idx === 0 ? 2.6 : 1.8;
      ctx.beginPath();
      ctx.ellipse(0, 0, orb.rx, orb.ry, 0, 0, Math.PI * 2);
      ctx.stroke();
      // Orbiting star node
      const a = 0.55 + idx * 1.95;
      const nx = Math.cos(a) * orb.rx;
      const ny = Math.sin(a) * orb.ry;
      ctx.globalAlpha = 1;
      ctx.fillStyle = '#ffffff';
      ctx.shadowColor = orb.color;
      ctx.shadowBlur = 18;
      ctx.beginPath();
      ctx.arc(nx, ny, idx === 0 ? 7 : 5, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    });
    drawDiamondFlare(ctx, cx, cy, 42, theme, 0.9);
    ctx.restore();

    // Right: Top 3 Model Roster (respecting includeModels allowlist)
    const rightX = 980;
    const rightW = W - rightX - 110;
    ctx.save();
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';
    ctx.font = '700 44px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(
      data.models.length > 0
        ? isZh
          ? '这一年的主角阵容'
          : 'THE LEAD CAST'
        : isZh
          ? `${data.distinctModels} 款模型协奏`
          : `${data.distinctModels} MODELS IN ENSEMBLE`,
      rightX,
      250
    );

    if (data.models.length > 0) {
      data.models.slice(0, 3).forEach((m, idx) => {
        const cardY = 345 + idx * 172;
        const cardH = 140;
        const accent = STAGE_MODEL_COLORS[idx % STAGE_MODEL_COLORS.length];

        ctx.fillStyle = 'rgba(15, 23, 42, 0.56)';
        ctx.strokeStyle = idx === 0 ? 'rgba(56, 189, 248, 0.45)' : 'rgba(255, 255, 255, 0.1)';
        ctx.lineWidth = idx === 0 ? 1.6 : 1;
        ctx.beginPath();
        ctx.roundRect(rightX, cardY, rightW, cardH, 18);
        ctx.fill();
        ctx.stroke();

        drawRoundedIconChip(ctx, rightX + 26, cardY + 34, 42, m.iconUrl, accent, iconMap);

        ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = accent;
        ctx.fillText(`RANK 0${idx + 1}`, rightX + 86, cardY + 38);

        ctx.font = '700 28px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
        ctx.fillStyle = '#f8fafc';
        ctx.fillText(fitTextEllipsis(ctx, m.name, rightW - 220), rightX + 86, cardY + 74);

        ctx.textAlign = 'right';
        ctx.font = '700 32px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = '#f8fafc';
        ctx.fillText(`${Math.round(m.sharePct)}%`, rightX + rightW - 28, cardY + 62);
        ctx.textAlign = 'left';

        // Share bar
        const barX = rightX + 86;
        const barW = rightW - 116;
        const barY = cardY + 108;
        ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
        ctx.beginPath();
        ctx.roundRect(barX, barY, barW, 6, 3);
        ctx.fill();
        ctx.fillStyle = accent;
        ctx.beginPath();
        ctx.roundRect(barX, barY, Math.max(12, barW * (Math.min(100, m.sharePct) / 100)), 6, 3);
        ctx.fill();
      });
    } else {
      ctx.font = '500 24px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = 'rgba(203, 213, 225, 0.8)';
      ctx.fillText(
        isZh
          ? '模型明细已按隐私设置隐藏，保留年度协奏轮廓。'
          : 'Model names omitted per privacy allowlist.',
        rightX,
        355
      );
      ctx.font = '700 56px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = theme.secondary;
      ctx.fillText(`${data.distinctModels} ${isZh ? '款模型' : 'Models'}`, rightX, 465);
    }
    ctx.restore();
  } else if (sceneId === 'remember_day') {
    drawActEditorialHeader(ctx, W, 4, actTitle, theme, iconMap, '#fbbf24');
    const heroDay =
      opts.includeDates && model.peakDayDate
        ? formatDateShort(model.peakDayDate, isZh)
        : isZh
          ? '年度峰值日'
          : 'PEAK DAY';

    ctx.save();
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.font = '700 80px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(heroDay, W * 0.5, 220);

    const subParts: string[] = [];
    if (data.peakDayTokensText) {
      subParts.push(isZh ? `单日 ${data.peakDayTokensText}` : `${data.peakDayTokensText} tokens`);
    }
    if (data.peakVsRatioText) {
      subParts.push(isZh ? `日均 ${data.peakVsRatioText}` : `${data.peakVsRatioText} daily avg`);
    }
    subParts.push(
      isZh
        ? `最热时段 ${String(model.peakDayHourPeak).padStart(2, '0')}:00`
        : `Peak hour ${String(model.peakDayHourPeak).padStart(2, '0')}:00`
    );
    ctx.font = '500 24px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(253, 230, 138, 0.85)';
    ctx.fillText(subParts.join('  ·  '), W * 0.5, 294);

    // 24H vertical silk spires + mirror reflection
    const hours =
      model.hasPeakDayHourly && model.peakDayHourly.length === 24
        ? model.peakDayHourly
        : model.hourlyTotals.length === 24
          ? model.hourlyTotals
          : new Array<number>(24).fill(1);
    const maxH = Math.max(1, ...hours);
    const left = 180;
    const right = W - 180;
    const step = (right - left) / 23;
    const baseY = 716;
    const maxSpire = 290;

    ctx.strokeStyle = 'rgba(253, 230, 138, 0.2)';
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.moveTo(left - 24, baseY);
    ctx.lineTo(right + 24, baseY);
    ctx.stroke();

    hours.forEach((val, h) => {
      const x = left + h * step;
      const norm = val / maxH;
      const spireH = Math.max(12, norm * maxSpire);
      const isPeakH = h === model.peakDayHourPeak;

      const grad = ctx.createLinearGradient(x, baseY - spireH, x, baseY);
      if (isPeakH) {
        grad.addColorStop(0, '#fffbeb');
        grad.addColorStop(0.35, '#fbbf24');
        grad.addColorStop(1, 'rgba(245, 158, 11, 0.14)');
      } else {
        grad.addColorStop(0, '#38bdf8');
        grad.addColorStop(0.55, 'rgba(59, 130, 246, 0.45)');
        grad.addColorStop(1, 'rgba(59, 130, 246, 0.06)');
      }
      ctx.fillStyle = grad;
      const bw = isPeakH ? 12 : 6;
      ctx.beginPath();
      ctx.roundRect(x - bw * 0.5, baseY - spireH, bw, spireH, bw * 0.5);
      ctx.fill();

      // Soft mirror reflection
      const reflH = spireH * 0.36;
      const rGrad = ctx.createLinearGradient(x, baseY, x, baseY + reflH);
      rGrad.addColorStop(0, isPeakH ? 'rgba(251, 191, 36, 0.26)' : 'rgba(56, 189, 248, 0.16)');
      rGrad.addColorStop(1, 'rgba(0, 0, 0, 0)');
      ctx.fillStyle = rGrad;
      ctx.fillRect(x - bw * 0.4, baseY + 2, bw * 0.8, reflH);

      if (isPeakH) {
        drawDiamondFlare(ctx, x, baseY - spireH, 42, {
          ...theme,
          primary: '#f59e0b',
          secondary: '#fcd34d',
          core: '#fffbeb',
          glowRgba: (a) => `rgba(245, 158, 11, ${a})`,
          secondaryRgba: (a) => `rgba(252, 211, 77, ${a})`,
          bezelRgba: (a) => `rgba(253, 230, 138, ${a})`,
        });
      }

      if (h % 3 === 0 || h === 23) {
        ctx.font = `${isPeakH ? 600 : 500} 15px ui-monospace, SFMono-Regular, Menlo, monospace`;
        ctx.fillStyle = isPeakH ? '#fde68a' : 'rgba(148, 163, 184, 0.55)';
        ctx.fillText(String(h).padStart(2, '0'), x, baseY + 124);
      }
    });
    ctx.restore();
  } else if (sceneId === 'polyphony') {
    const peakClock = formatActClock(model.peakConcurrencyAtMs, isZh);
    drawActEditorialHeader(ctx, W, 5, `${actTitle} · ${peakClock}`, theme, iconMap, '#38bdf8');

    const cx = W * 0.5;
    const cy = 505;
    ctx.save();
    // Theme-blue tri-axial 3D singularity ellipses
    const rings = [
      { rx: 380, ry: 120, rot: -0.26, color: '#3b82f6', alpha: 0.62 },
      { rx: 330, ry: 108, rot: 0.34, color: '#38bdf8', alpha: 0.72 },
      { rx: 280, ry: 95, rot: -0.94, color: '#93c5fd', alpha: 0.5 },
    ];
    for (const r of rings) {
      ctx.save();
      ctx.translate(cx, cy);
      ctx.rotate(r.rot);
      ctx.strokeStyle = r.color;
      ctx.globalAlpha = r.alpha;
      ctx.lineWidth = 2.4;
      ctx.beginPath();
      ctx.ellipse(0, 0, r.rx, r.ry, 0, 0, Math.PI * 2);
      ctx.stroke();
      ctx.restore();
    }

    // Horizontal sapphire anamorphic flare blade
    const blade = ctx.createLinearGradient(cx - 560, cy, cx + 560, cy);
    blade.addColorStop(0, 'rgba(56, 189, 248, 0)');
    blade.addColorStop(0.32, 'rgba(59, 130, 246, 0.22)');
    blade.addColorStop(0.5, 'rgba(224, 242, 254, 0.85)');
    blade.addColorStop(0.68, 'rgba(59, 130, 246, 0.22)');
    blade.addColorStop(1, 'rgba(56, 189, 248, 0)');
    ctx.fillStyle = blade;
    ctx.fillRect(cx - 560, cy - 2.5, 1120, 5);

    // Core bloom behind numeral
    const halo = ctx.createRadialGradient(cx, cy, 0, cx, cy, 240);
    halo.addColorStop(0, 'rgba(56, 189, 248, 0.36)');
    halo.addColorStop(0.5, 'rgba(59, 130, 246, 0.14)');
    halo.addColorStop(1, 'rgba(3, 5, 10, 0)');
    ctx.fillStyle = halo;
    ctx.beginPath();
    ctx.arc(cx, cy, 240, 0, Math.PI * 2);
    ctx.fill();

    // Giant concurrency peak numeral
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.font = '700 176px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = '#f8fafc';
    ctx.shadowColor = 'rgba(56, 189, 248, 0.6)';
    ctx.shadowBlur = 32;
    ctx.fillText(`${data.peakConcurrency}`, cx, cy - 10);
    ctx.shadowBlur = 0;

    ctx.font = '600 26px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(226, 232, 240, 0.9)';
    ctx.fillText(
      isZh
        ? `${data.peakConcurrency} 个请求在同一秒并肩奔跑`
        : `${data.peakConcurrency} requests running in unison`,
      cx,
      cy + 124
    );

    ctx.font = '500 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
    ctx.fillText(
      isZh
        ? `${data.distinctModels} 款模型  ·  ${data.totalRequests.toLocaleString()} 次全年请求  ·  ${data.activeDays} 个活跃日`
        : `${data.distinctModels} models  ·  ${data.totalRequests.toLocaleString()} requests  ·  ${data.activeDays} active days`,
      cx,
      850
    );
    ctx.restore();
  } else if (sceneId === 'receipt') {
    drawActEditorialHeader(ctx, W, 6, actTitle, theme, iconMap, '#34d399');

    // Centered Holographic Obsidian Optical Ledger Card
    const cardW = 1120;
    const cardH = 740;
    const cardX = (W - cardW) * 0.5;
    const cardY = 166;
    ctx.save();
    ctx.fillStyle = 'rgba(10, 16, 30, 0.88)';
    ctx.strokeStyle = 'rgba(148, 163, 184, 0.24)';
    ctx.lineWidth = 1.5;
    ctx.beginPath();
    ctx.roundRect(cardX, cardY, cardW, cardH, 24);
    ctx.fill();
    ctx.stroke();

    // Top laser emitter bar
    const topBar = ctx.createLinearGradient(cardX + 180, cardY, cardX + cardW - 180, cardY);
    topBar.addColorStop(0, 'rgba(56, 189, 248, 0)');
    topBar.addColorStop(0.5, '#38bdf8');
    topBar.addColorStop(1, 'rgba(56, 189, 248, 0)');
    ctx.fillStyle = topBar;
    ctx.fillRect(cardX + 180, cardY, cardW - 360, 3);

    const innerX = cardX + 64;
    const innerR = cardX + cardW - 64;

    // Header inside ledger
    drawCpampHexMark(ctx, innerX + 14, cardY + 56, 14, theme, iconMap);
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';
    ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = '#38bdf8';
    ctx.fillText(`CPAMP OPTICAL LEDGER · ${data.year}`, innerX + 38, cardY + 56);

    ctx.textAlign = 'right';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
    ctx.fillText(data.receiptDept, innerR, cardY + 56);

    ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
    ctx.fillRect(innerX, cardY + 94, cardW - 128, 1);

    // Primary Ledger Rows
    const rows: Array<{ label: string; value: string; accent?: string }> = [
      {
        label: isZh ? '年度活跃' : 'ACTIVE DAYS',
        value: `${data.activeDays}${isZh ? ' 天' : ' days'} · ${data.totalRequests.toLocaleString()} ${isZh ? '次调用' : 'calls'}`,
      },
      {
        label: isZh ? '峰值并发' : 'PEAK CONCURRENCY',
        value: `${data.peakConcurrency}×`,
        accent: '#38bdf8',
      },
    ];
    if (data.totalTokensText) {
      rows.push({
        label: isZh ? '年度吞吐' : 'TOTAL TOKENS',
        value: data.totalTokensText,
        accent: '#f8fafc',
      });
    }
    if (data.cachePctText) {
      rows.push({
        label: isZh ? '缓存命中率' : 'CACHE EFFICIENCY',
        value: data.cachePctText,
        accent: '#34d399',
      });
    }
    if (data.pricingText) {
      rows.push({
        label: isZh ? '估算费用' : 'ESTIMATED COST',
        value: data.cacheSavingText
          ? `${data.pricingText} (${isZh ? '缓存省下' : 'saved'} ${data.cacheSavingText})`
          : data.pricingText,
        accent: '#fbbf24',
      });
    }

    rows.forEach((row, idx) => {
      const ry = cardY + 148 + idx * 62;
      ctx.textAlign = 'left';
      ctx.font = '500 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = 'rgba(148, 163, 184, 0.85)';
      ctx.fillText(row.label, innerX, ry);

      ctx.textAlign = 'right';
      ctx.font = '700 24px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillStyle = row.accent || '#f8fafc';
      ctx.fillText(row.value, innerR, ry);
    });

    // Top models section if allowed
    const modTopY = cardY + 480;
    ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
    ctx.fillRect(innerX, modTopY - 22, cardW - 128, 1);

    if (data.models.length > 0) {
      const colW = (cardW - 128) / Math.min(3, data.models.length);
      data.models.slice(0, 3).forEach((m, i) => {
        const mx = innerX + i * colW;
        drawRoundedIconChip(
          ctx,
          mx,
          modTopY + 6,
          28,
          m.iconUrl,
          STAGE_MODEL_COLORS[i % STAGE_MODEL_COLORS.length],
          iconMap
        );
        ctx.textAlign = 'left';
        ctx.font = '600 18px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
        ctx.fillStyle = '#f8fafc';
        ctx.fillText(fitTextEllipsis(ctx, m.name, colW - 44), mx + 38, modTopY + 16);
        ctx.font = '500 15px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = STAGE_MODEL_COLORS[i % STAGE_MODEL_COLORS.length];
        ctx.fillText(`${Math.round(m.sharePct)}%`, mx + 38, modTopY + 42);
      });
    } else {
      ctx.textAlign = 'left';
      ctx.font = '600 20px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillStyle = '#e2e8f0';
      ctx.fillText(`${data.roleTitle}  ·  ${data.receiptPunchline}`, innerX, modTopY + 24);
    }

    // Ledger bottom role stamp & barcode
    ctx.textAlign = 'left';
    ctx.font = '700 28px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(data.roleTitle, innerX, cardY + cardH - 86);
    ctx.font = '500 17px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
    ctx.fillText(fitTextEllipsis(ctx, data.receiptPunchline, 640), innerX, cardY + cardH - 48);
    drawPrecisionBarcode(ctx, innerR - 220, cardY + cardH - 86, 220, 42, 'rgba(191, 219, 254, 0.76)');
    ctx.restore();
  } else {
    // Act 07 · Identity — Left 3D Silk-Woven Crest + Right Editorial Dossier
    drawActEditorialHeader(ctx, W, 7, actTitle, theme, iconMap);

    const leftCx = 520;
    const crestCy = 528;
    drawCelestialCompass(ctx, leftCx, crestCy, 256, theme);
    drawSilkCrestOnCanvas(ctx, leftCx, crestCy, 226, data.roleId, data.keycapMaterial);

    const rightX = 910;
    const rightW = W - rightX - 110;
    ctx.save();
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';

    ctx.font = '600 18px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = theme.secondary;
    ctx.fillText(data.roleEnSubtitle.toUpperCase(), rightX, 272);

    ctx.font = '700 66px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = '#f8fafc';
    ctx.fillText(fitTextEllipsis(ctx, data.roleTitle, rightW), rightX, 344);

    ctx.font = '500 26px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillStyle = 'rgba(203, 213, 225, 0.88)';
    ctx.fillText(fitTextEllipsis(ctx, data.roleTagline, rightW), rightX, 418);

    // Circadian 8-band rhythm ruler
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
    ctx.fillText(
      isZh
        ? `24H 创作节律 · 最活跃 ${data.peakCircadianLabel}`
        : `24H RHYTHM · PEAK ${data.peakCircadianLabel}`,
      rightX,
      504
    );
    drawCircadianMicroRuler(
      ctx,
      rightX,
      528,
      rightW,
      126,
      data.circadianIntensities,
      data.peakCircadianBucket,
      theme
    );

    // Sub-role pills & optional custom signature
    if (data.subRoleTitles.length > 0) {
      let px = rightX;
      const py = 708;
      ctx.font = '600 17px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      for (const title of data.subRoleTitles.slice(0, 3)) {
        const tw = ctx.measureText(title).width + 32;
        if (px + tw > rightX + rightW) break;
        ctx.fillStyle = 'rgba(15, 23, 42, 0.7)';
        ctx.strokeStyle = theme.bezelRgba(0.28);
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(px, py - 20, tw, 40, 20);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = 'rgba(226, 232, 240, 0.9)';
        ctx.fillText(title, px + 16, py + 1);
        px += tw + 12;
      }
    }

    if (data.customTitle) {
      ctx.font = '600 22px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillStyle = theme.bezelRgba(0.84);
      ctx.fillText(fitTextEllipsis(ctx, `— ${data.customTitle}`, rightW), rightX, 788);
    }
    ctx.restore();
  }

  drawActBrandColophonFooter(ctx, W, H, data.year, scopeLabel, theme, iconMap);
}

export function renderArtifactToCanvas(
  canvas: HTMLCanvasElement,
  kind: ExportArtifactKind,
  model: AfterEnterModel,
  opts: PublicShareOptions,
  sceneId: AfterEnterSceneId
): void {
  if (kind === 'scene_snapshot') {
    renderSceneShareCardCanvas(canvas, model, sceneId, opts);
  } else if (kind === 'concert_poster') {
    renderObsidianPassCanvas(canvas, model, opts, 'landscape');
  } else {
    renderObsidianPassCanvas(canvas, model, opts, 'portrait');
  }
}

export function downloadCanvasPng(canvas: HTMLCanvasElement, filename: string): void {
  canvas.toBlob((blob) => {
    if (!blob) return;
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1500);
  }, 'image/png');
}

export async function copyCanvasPngToClipboard(
  canvas: HTMLCanvasElement,
  fallbackFilename: string
): Promise<'copied' | 'downloaded' | 'failed'> {
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'));
  if (!blob) return 'failed';

  if (
    typeof navigator !== 'undefined' &&
    navigator.clipboard &&
    typeof navigator.clipboard.write === 'function' &&
    typeof ClipboardItem !== 'undefined'
  ) {
    try {
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
      return 'copied';
    } catch {
      // Fall back to direct download if browser blocks clipboard write
    }
  }

  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = fallbackFilename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1500);
  return 'downloaded';
}
