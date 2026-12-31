import type { AfterEnterModel, AfterEnterRoleId, AfterEnterSceneId, KeycapMaterialId } from './storyModel';
import { formatCompactTokens } from '../model/scenes';
import { buildSilkCrestTopology } from './silkCrestGeometry';
import { resolveClientBrand, resolveModelBrand } from './storyBrandIcons';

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
  for (const m of model.models.slice(0, 3)) {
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

function formatDateShort(iso: string, isZh: boolean): string {
  const m = iso.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return iso;
  const month = Number(m[2]);
  const day = Number(m[3]);
  return isZh ? `${month}月${day}日` : `${m[2]}/${m[3]}`;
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
  const isZh = opts.language.toLowerCase().startsWith('zh');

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
              label: isZh ? '全年累计 TOKEN' : 'ANNUAL TOKENS',
              value: data.totalTokensText,
              sub: isZh
                ? `${data.activeDays} 活跃日 · ${(data.totalRequests / 10000).toFixed(1)}万调用`
                : `${data.activeDays}d · ${data.totalRequests.toLocaleString('en-US')} reqs`,
              accent: true,
            },
            {
              label: isZh ? '输入缓存复用' : 'CACHE REUSE',
              value: data.cachePctText ?? '—',
              sub: data.cachedTokensText
                ? isZh
                  ? `免重算 ${data.cachedTokensText}`
                  : `${data.cachedTokensText} reused`
                : isZh
                  ? `连续 ${data.longestStreakDays} 天`
                  : `${data.longestStreakDays}d streak`,
            },
            {
              label: isZh ? '瞬时并发峰值' : 'PEAK CONCURRENCY',
              value: isZh ? `${data.peakConcurrency} 路` : `${data.peakConcurrency}×`,
              sub: isZh ? `横跨 ${data.distinctModels} 种模型` : `${data.distinctModels} models`,
            },
            {
              label: data.specialDateText
                ? isZh
                  ? `巅峰单日 · ${formatDateShort(data.specialDateText, true)}`
                  : `PEAK · ${formatDateShort(data.specialDateText, false)}`
                : isZh
                  ? '巅峰单日'
                  : 'PEAK DAY',
              value: data.peakDayTokensText ?? `${data.activeDays}d`,
              sub: data.peakVsRatioText
                ? isZh
                  ? `活跃日均值 ${data.peakVsRatioText}`
                  : `${data.peakVsRatioText} active avg`
                : isZh
                  ? `最长连续 ${data.longestStreakDays} 天`
                  : `${data.longestStreakDays}d streak`,
            },
          ]
        : [
            {
              label: isZh ? '活跃营业日' : 'ACTIVE DAYS',
              value: isZh ? `${data.activeDays} 天` : `${data.activeDays}d`,
              sub: isZh ? `最长连续 ${data.longestStreakDays} 天` : `${data.longestStreakDays}d streak`,
              accent: true,
            },
            {
              label: isZh ? '瞬时并发峰值' : 'PEAK CONCURRENCY',
              value: isZh ? `${data.peakConcurrency} 路` : `${data.peakConcurrency}×`,
              sub: isZh ? '同时在途请求' : 'in-flight peak',
            },
            {
              label: isZh ? '调用模型谱系' : 'DISTINCT MODELS',
              value: isZh ? `${data.distinctModels} 种` : `${data.distinctModels}`,
              sub: isZh ? '年度协作阵容' : 'model lineup',
            },
            {
              label: data.specialDateText
                ? isZh
                  ? `高光日期`
                  : 'PEAK DATE'
                : isZh
                  ? '最活跃时段'
                  : 'PEAK WINDOW',
              value: data.specialDateText
                ? formatDateShort(data.specialDateText, isZh)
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
      ctx.fillText(isZh ? 'TOP MODELS · 主力模型阵容' : 'TOP MODELS · LINEUP', rx, cy);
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
          const tagText = isZh ? '调用 #1' : 'CALLS #1';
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
        ctx.fillText(isZh ? '无缓存原价' : 'WITHOUT CACHE', rx + 24, cy + 30);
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
          isZh
            ? `缓存替你挡掉${data.savedPctText ? ` · 省 ${data.savedPctText}` : ''}`
            : `CACHE SAVED${data.savedPctText ? ` · ${data.savedPctText}` : ''}`,
          rx + rw * 0.5,
          cy + 30
        );
        ctx.font = '700 32px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.cacheSavingText, rx + rw * 0.5, cy + 66);

        // Right net estimate
        ctx.textAlign = 'right';
        ctx.fillStyle = 'rgba(226, 232, 240, 0.74)';
        ctx.font = '500 15px "PingFang SC", ui-monospace, sans-serif';
        ctx.fillText(isZh ? '公开价估算' : 'LIST-PRICE EST.', rx + rw - 24, cy + 30);
        ctx.fillStyle = '#f8fafc';
        ctx.font = '700 26px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(data.pricingText, rx + rw - 24, cy + 64);
      } else {
        ctx.textAlign = 'left';
        ctx.fillStyle = 'rgba(226, 232, 240, 0.8)';
        ctx.font = '500 18px "PingFang SC", sans-serif';
        ctx.fillText(isZh ? '按公开价估算（非实际账单）' : 'List-Price Estimate (Not Actual Bill)', rx + 24, cy + 52);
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
      isZh
        ? `24H 节律脉冲 · 最活跃 ${data.peakCircadianLabel}`
        : `24H RHYTHM · PEAK ${data.peakCircadianLabel}`,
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
      ctx.fillText(isZh ? '主力入口' : 'PRIMARY CLIENT', clientBoxX, bottomStripY);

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
            label: isZh ? '全年累计 TOKEN' : 'ANNUAL TOKENS',
            value: data.totalTokensText,
            sub: isZh
              ? `${data.activeDays} 活跃日 · ${(data.totalRequests / 10000).toFixed(1)}万调用`
              : `${data.activeDays}d · ${data.totalRequests.toLocaleString('en-US')} reqs`,
            accent: true,
          },
          {
            label: isZh ? '输入缓存复用' : 'CACHE REUSE',
            value: data.cachePctText ?? '—',
            sub: data.cachedTokensText
              ? isZh
                ? `免重算 ${data.cachedTokensText}`
                : `${data.cachedTokensText} reused`
              : `${data.longestStreakDays}d streak`,
          },
          {
            label: isZh ? '瞬时并发峰值' : 'PEAK CONCURRENCY',
            value: isZh ? `${data.peakConcurrency} 路` : `${data.peakConcurrency}×`,
            sub: isZh ? `横跨 ${data.distinctModels} 种模型` : `${data.distinctModels} models`,
          },
          {
            label: data.specialDateText
              ? isZh
                ? `巅峰单日 · ${formatDateShort(data.specialDateText, true)}`
                : `PEAK · ${formatDateShort(data.specialDateText, false)}`
              : isZh
                ? '巅峰单日'
                : 'PEAK DAY',
            value: data.peakDayTokensText ?? `${data.activeDays}d`,
            sub: data.peakVsRatioText
              ? isZh
                ? `活跃日均值 ${data.peakVsRatioText}`
                : `${data.peakVsRatioText} active avg`
              : `${data.longestStreakDays}d streak`,
          },
        ]
      : [
          {
            label: isZh ? '活跃营业日' : 'ACTIVE DAYS',
            value: isZh ? `${data.activeDays} 天` : `${data.activeDays}d`,
            sub: isZh ? `最长连续 ${data.longestStreakDays} 天` : `${data.longestStreakDays}d streak`,
            accent: true,
          },
          {
            label: isZh ? '瞬时并发峰值' : 'PEAK CONCURRENCY',
            value: isZh ? `${data.peakConcurrency} 路` : `${data.peakConcurrency}×`,
            sub: isZh ? '同时在途请求' : 'in-flight peak',
          },
          {
            label: isZh ? '调用模型谱系' : 'DISTINCT MODELS',
            value: isZh ? `${data.distinctModels} 种` : `${data.distinctModels}`,
            sub: isZh ? '年度协作阵容' : 'model lineup',
          },
          {
            label: data.specialDateText
              ? isZh
                ? '高光日期'
                : 'PEAK DATE'
              : isZh
                ? '最活跃时段'
                : 'PEAK WINDOW',
            value: data.specialDateText
              ? formatDateShort(data.specialDateText, isZh)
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
    ctx.fillText(isZh ? 'TOP MODELS · 主力模型阵容' : 'TOP MODELS · LINEUP', px, cy);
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
        const tagText = isZh ? '调用 #1' : 'CALLS #1';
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
      ctx.fillText(isZh ? '无缓存原价' : 'NO CACHE', px + 22, cy + 27);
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
        isZh
          ? `缓存省下${data.savedPctText ? ` (${data.savedPctText})` : ''}`
          : `SAVED${data.savedPctText ? ` (${data.savedPctText})` : ''}`,
        W * 0.5,
        cy + 27
      );
      ctx.font = '700 28px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.cacheSavingText, W * 0.5, cy + 59);

      ctx.textAlign = 'right';
      ctx.fillStyle = 'rgba(226, 232, 240, 0.74)';
      ctx.font = '500 14px "PingFang SC", ui-monospace, sans-serif';
      ctx.fillText(isZh ? '公开价估算' : 'EST. NET', px + pw - 22, cy + 27);
      ctx.fillStyle = '#f8fafc';
      ctx.font = '700 23px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(data.pricingText, px + pw - 22, cy + 58);
    } else {
      ctx.textAlign = 'left';
      ctx.fillStyle = 'rgba(226, 232, 240, 0.8)';
      ctx.font = '500 17px "PingFang SC", sans-serif';
      ctx.fillText(isZh ? '公开价估算（非实际账单）' : 'List-Price Estimate', px + 22, cy + 47);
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
    isZh
      ? `24H 节律脉冲 · 最活跃 ${data.peakCircadianLabel}`
      : `24H RHYTHM · PEAK ${data.peakCircadianLabel}`,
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
    ctx.fillText(isZh ? '主力入口' : 'PRIMARY CLIENT', cX, rhythmY);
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

export function renderArtifactToCanvas(
  canvas: HTMLCanvasElement,
  kind: ExportArtifactKind,
  model: AfterEnterModel,
  opts: PublicShareOptions,
  _sceneId: AfterEnterSceneId
): void {
  if (kind === 'concert_poster') {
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
