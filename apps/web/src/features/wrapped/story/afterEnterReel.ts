import { renderHighlightReelBuffer, scheduleHighlightReelScore } from './afterEnterScore';
import {
  drawSilkCrestOnCanvas,
  projectPublicShare,
  type ProjectedShareData,
  type PublicShareOptions,
} from './afterEnterExport';
import type { AfterEnterModel, AfterEnterRoleId, KeycapMaterialId } from './storyModel';

export const REEL_DURATION_SEC = 8.0;
export const REEL_WIDTH = 720;
export const REEL_HEIGHT = 1280;

export interface ReelCodecChoice {
  mimeType: string;
  extension: 'mp4' | 'webm';
}

export interface RecordedReelResult {
  blob: Blob;
  mimeType: string;
  extension: 'mp4' | 'webm';
  durationMs: number;
  hasAudio: boolean;
}

const PREFERRED_MIME_TYPES: readonly ReelCodecChoice[] = [
  { mimeType: 'video/mp4;codecs=avc1.42E01E,mp4a.40.2', extension: 'mp4' },
  { mimeType: 'video/mp4', extension: 'mp4' },
  { mimeType: 'video/webm;codecs=vp9,opus', extension: 'webm' },
  { mimeType: 'video/webm;codecs=vp8,opus', extension: 'webm' },
  { mimeType: 'video/webm;codecs=vp9', extension: 'webm' },
  { mimeType: 'video/webm', extension: 'webm' },
];

export function pickReelCodec(): ReelCodecChoice | null {
  if (typeof window === 'undefined' || typeof MediaRecorder === 'undefined') {
    return null;
  }
  const canCheck = typeof MediaRecorder.isTypeSupported === 'function';
  for (const choice of PREFERRED_MIME_TYPES) {
    if (!canCheck || MediaRecorder.isTypeSupported(choice.mimeType)) {
      return choice;
    }
  }
  return { mimeType: '', extension: 'webm' };
}

export function isReelRecordingSupported(): boolean {
  if (typeof window === 'undefined' || typeof HTMLCanvasElement === 'undefined') {
    return false;
  }
  const hasCapture = typeof HTMLCanvasElement.prototype.captureStream === 'function';
  return hasCapture && pickReelCodec() !== null;
}

// ============================================================================
// Math & Easing Helpers
// ============================================================================

function clamp01(v: number): number {
  return v <= 0 ? 0 : v >= 1 ? 1 : v;
}

function easeOutCubic(t: number): number {
  const c = clamp01(t);
  return 1 - (1 - c) * (1 - c) * (1 - c);
}

function easeOutQuart(t: number): number {
  const c = clamp01(t);
  const inv = 1 - c;
  return 1 - inv * inv * inv * inv;
}

function easeOutExpo(t: number): number {
  const c = clamp01(t);
  return c >= 1 ? 1 : 1 - Math.pow(2, -10 * c);
}

function easeInOutCubic(t: number): number {
  const c = clamp01(t);
  return c < 0.5 ? 4 * c * c * c : 1 - Math.pow(-2 * c + 2, 3) / 2;
}

function easeOutBack(t: number): number {
  const c = clamp01(t);
  const c1 = 1.70158;
  const c3 = c1 + 1;
  return 1 + c3 * Math.pow(c - 1, 3) + c1 * Math.pow(c - 1, 2);
}

function lerp(a: number, b: number, t: number): number {
  return a + (b - a) * t;
}

function fract(x: number): number {
  return x - Math.floor(x);
}

// ============================================================================
// Palette & Pre-baked Sprite / Crest Caches (Zero Per-Frame Gradient Thrash)
// ============================================================================

interface ReelPalette {
  primary: string;
  secondary: string;
  core: string;
  accentSprite: 'blue' | 'amber' | 'violet';
  glow: (a: number) => string;
  sec: (a: number) => string;
}

function getReelPalette(mat: KeycapMaterialId): ReelPalette {
  if (mat === 'amber') {
    return {
      primary: '#f59e0b',
      secondary: '#fcd34d',
      core: '#fffbeb',
      accentSprite: 'amber',
      glow: (a) => `rgba(245, 158, 11, ${a})`,
      sec: (a) => `rgba(252, 211, 77, ${a})`,
    };
  }
  if (mat === 'prism') {
    return {
      primary: '#8b5cf6',
      secondary: '#38bdf8',
      core: '#ecfeff',
      accentSprite: 'violet',
      glow: (a) => `rgba(139, 92, 246, ${a})`,
      sec: (a) => `rgba(56, 189, 248, ${a})`,
    };
  }
  return {
    primary: '#3b82f6',
    secondary: '#38bdf8',
    core: '#eef7ff',
    accentSprite: 'blue',
    glow: (a) => `rgba(59, 130, 246, ${a})`,
    sec: (a) => `rgba(56, 189, 248, ${a})`,
  };
}

type SpriteKey = 'cyan' | 'blue' | 'violet' | 'amber' | 'white' | 'rose';

interface SpriteBank {
  orb: Record<SpriteKey, HTMLCanvasElement>;
  star: Record<SpriteKey, HTMLCanvasElement>;
  nebula: Record<'blue' | 'amber' | 'violet', HTMLCanvasElement>;
}

let cachedSpriteBank: SpriteBank | null = null;

function createOffscreenCanvas(w: number, h: number): HTMLCanvasElement | null {
  if (typeof document === 'undefined') return null;
  const c = document.createElement('canvas');
  c.width = w;
  c.height = h;
  return c;
}

function bakeOrbSprite(core: string, mid: string, outer: string): HTMLCanvasElement {
  const size = 64;
  const c = document.createElement('canvas');
  c.width = size;
  c.height = size;
  const gCtx = c.getContext('2d');
  if (gCtx) {
    const half = size * 0.5;
    const g = gCtx.createRadialGradient(half, half, 0, half, half, half);
    g.addColorStop(0, core);
    g.addColorStop(0.28, mid);
    g.addColorStop(0.65, outer);
    g.addColorStop(1, 'rgba(0,0,0,0)');
    gCtx.fillStyle = g;
    gCtx.fillRect(0, 0, size, size);
  }
  return c;
}

function bakeStarSprite(core: string, mid: string, outer: string): HTMLCanvasElement {
  const size = 128;
  const c = document.createElement('canvas');
  c.width = size;
  c.height = size;
  const gCtx = c.getContext('2d');
  if (gCtx) {
    const half = size * 0.5;
    const g = gCtx.createRadialGradient(half, half, 0, half, half, half);
    g.addColorStop(0, core);
    g.addColorStop(0.16, mid);
    g.addColorStop(0.5, outer);
    g.addColorStop(1, 'rgba(0,0,0,0)');
    gCtx.fillStyle = g;
    gCtx.fillRect(0, 0, size, size);

    // Anamorphic horizontal & vertical tapered optical blades
    const hGrad = gCtx.createLinearGradient(0, half, size, half);
    hGrad.addColorStop(0, 'rgba(0,0,0,0)');
    hGrad.addColorStop(0.38, mid);
    hGrad.addColorStop(0.5, core);
    hGrad.addColorStop(0.62, mid);
    hGrad.addColorStop(1, 'rgba(0,0,0,0)');
    gCtx.fillStyle = hGrad;
    gCtx.fillRect(2, half - 1.4, size - 4, 2.8);

    const vGrad = gCtx.createLinearGradient(half, 10, half, size - 10);
    vGrad.addColorStop(0, 'rgba(0,0,0,0)');
    vGrad.addColorStop(0.4, mid);
    vGrad.addColorStop(0.5, core);
    vGrad.addColorStop(0.6, mid);
    vGrad.addColorStop(1, 'rgba(0,0,0,0)');
    gCtx.fillStyle = vGrad;
    gCtx.fillRect(half - 1.1, 10, 2.2, size - 20);
  }
  return c;
}

function bakeNebulaSprite(c0: string, c1: string, c2: string): HTMLCanvasElement {
  const size = 256;
  const c = document.createElement('canvas');
  c.width = size;
  c.height = size;
  const gCtx = c.getContext('2d');
  if (gCtx) {
    const half = size * 0.5;
    const g = gCtx.createRadialGradient(half, half, 4, half, half, half);
    g.addColorStop(0, c0);
    g.addColorStop(0.42, c1);
    g.addColorStop(0.75, c2);
    g.addColorStop(1, 'rgba(0,0,0,0)');
    gCtx.fillStyle = g;
    gCtx.fillRect(0, 0, size, size);
  }
  return c;
}

function getSpriteBank(): SpriteBank | null {
  if (typeof document === 'undefined') return null;
  if (cachedSpriteBank) return cachedSpriteBank;
  cachedSpriteBank = {
    orb: {
      cyan: bakeOrbSprite('#ffffff', 'rgba(56, 189, 248, 0.92)', 'rgba(14, 165, 233, 0.22)'),
      blue: bakeOrbSprite('#eef7ff', 'rgba(59, 130, 246, 0.9)', 'rgba(37, 99, 235, 0.2)'),
      violet: bakeOrbSprite('#f5f3ff', 'rgba(167, 139, 250, 0.9)', 'rgba(124, 58, 237, 0.22)'),
      amber: bakeOrbSprite('#fffbeb', 'rgba(251, 191, 36, 0.95)', 'rgba(245, 158, 11, 0.24)'),
      white: bakeOrbSprite('#ffffff', 'rgba(224, 242, 254, 0.85)', 'rgba(148, 163, 184, 0.16)'),
      rose: bakeOrbSprite('#fff1f2', 'rgba(251, 113, 133, 0.9)', 'rgba(225, 29, 72, 0.2)'),
    },
    star: {
      cyan: bakeStarSprite('#ffffff', 'rgba(125, 211, 252, 0.88)', 'rgba(56, 189, 248, 0.22)'),
      blue: bakeStarSprite('#ffffff', 'rgba(96, 165, 250, 0.9)', 'rgba(37, 99, 235, 0.22)'),
      violet: bakeStarSprite('#ffffff', 'rgba(196, 181, 253, 0.88)', 'rgba(139, 92, 246, 0.22)'),
      amber: bakeStarSprite('#fffbeb', 'rgba(252, 211, 77, 0.94)', 'rgba(245, 158, 11, 0.24)'),
      white: bakeStarSprite('#ffffff', 'rgba(224, 242, 254, 0.85)', 'rgba(148, 163, 184, 0.18)'),
      rose: bakeStarSprite('#fff1f2', 'rgba(253, 164, 175, 0.88)', 'rgba(244, 63, 94, 0.22)'),
    },
    nebula: {
      blue: bakeNebulaSprite('rgba(56, 189, 248, 0.34)', 'rgba(37, 99, 235, 0.18)', 'rgba(15, 23, 42, 0.05)'),
      amber: bakeNebulaSprite('rgba(251, 191, 36, 0.32)', 'rgba(245, 158, 11, 0.16)', 'rgba(69, 26, 3, 0.05)'),
      violet: bakeNebulaSprite('rgba(167, 139, 250, 0.34)', 'rgba(124, 58, 237, 0.18)', 'rgba(46, 16, 101, 0.05)'),
    },
  };
  return cachedSpriteBank;
}

const crestCache = new Map<string, HTMLCanvasElement>();

function getBakedCrestCanvas(roleId: AfterEnterRoleId, material: KeycapMaterialId): HTMLCanvasElement | null {
  if (typeof document === 'undefined') return null;
  const key = `${roleId}:${material}`;
  const hit = crestCache.get(key);
  if (hit) return hit;

  const size = 520;
  const c = createOffscreenCanvas(size, size);
  if (!c) return null;
  const cCtx = c.getContext('2d');
  if (!cCtx) return null;
  drawSilkCrestOnCanvas(cCtx, size * 0.5, size * 0.5, 204, roleId, material);

  if (crestCache.size > 16) {
    const firstKey = crestCache.keys().next().value;
    if (firstKey) crestCache.delete(firstKey);
  }
  crestCache.set(key, c);
  return c;
}

// ============================================================================
// Deterministic 3D Starfield & Prepared Model Cache (Zero Per-Frame Allocations)
// ============================================================================

interface StarParticle {
  x: number; // -1..1 normalized from center
  y: number; // -1..1
  z: number; // 0.15..1 depth (higher = closer)
  speed: number;
  size: number;
  phase: number;
  sprite: SpriteKey;
  bokeh: boolean;
}

const STAR_COUNT = 135;
const STAR_FIELD: readonly StarParticle[] = Array.from({ length: STAR_COUNT }, (_, i) => {
  const rx = fract(Math.sin(i * 127.1 + 311.7) * 43758.5453) * 2 - 1;
  const ry = fract(Math.sin(i * 269.5 + 183.3) * 43758.5453) * 2 - 1;
  const rz = 0.18 + fract(Math.sin(i * 419.2 + 73.1) * 43758.5453) * 0.82;
  const bokeh = i % 11 === 0;
  const paletteCycle: SpriteKey[] = ['white', 'cyan', 'blue', 'cyan', 'white', 'violet'];
  return {
    x: rx,
    y: ry,
    z: rz,
    speed: 0.03 + rz * 0.08,
    size: bokeh ? 16 + (i % 4) * 7 : 3 + rz * 5.2,
    phase: i * 1.37,
    sprite: bokeh ? (i % 22 === 0 ? 'amber' : 'cyan') : paletteCycle[i % paletteCycle.length],
    bokeh,
  };
});

interface PreparedReelCache {
  model: AfterEnterModel;
  optsKey: string;
  data: ProjectedShareData;
  smoothCurve: number[]; // 64 smoothed ridge heights 0..1
  peakSampleIdx: number;
  hourlyNorm: number[]; // 24 normalized heights 0..1
}

let lastPrepared: PreparedReelCache | null = null;

function buildOptsCacheKey(opts: PublicShareOptions): string {
  return [
    opts.includeTokens ? 1 : 0,
    opts.includeModels ? 1 : 0,
    opts.includeDates ? 1 : 0,
    opts.includePricing ? 1 : 0,
    opts.includeMemoryNote ? 1 : 0,
    opts.keycapMaterial,
    opts.roleId ?? '',
    opts.roleTitle,
    opts.customTitle,
    opts.memoryNote,
    opts.language,
  ].join('|');
}

function getPreparedReelData(model: AfterEnterModel, opts: PublicShareOptions): PreparedReelCache {
  const optsKey = buildOptsCacheKey(opts);
  if (lastPrepared && lastPrepared.model === model && lastPrepared.optsKey === optsKey) {
    return lastPrepared;
  }

  const data = projectPublicShare(model, opts);

  // Build 64 smoothed mountain values from real active-day towers using gaussian-weighted kernel
  const raw =
    model.cityTowers.length > 0
      ? model.cityTowers.map((pt) => clamp01(pt.heightNorm))
      : Array.from({ length: 32 }, (_, i) => (i === 21 ? 1 : 0.18 + 0.25 * Math.abs(Math.sin(i * 0.4))));
  const samples = 64;
  const sampled = new Array<number>(samples);
  for (let i = 0; i < samples; i += 1) {
    const pos = (i / (samples - 1)) * (raw.length - 1);
    const lo = Math.floor(pos);
    const hi = Math.min(raw.length - 1, lo + 1);
    sampled[i] = lerp(raw[lo], raw[hi], pos - lo);
  }
  // Gentle 1-pass smoothing so the ridge flows like luminous silk while preserving true peaks
  const smoothCurve = new Array<number>(samples);
  let peakVal = -1;
  let peakSampleIdx = Math.floor(samples * 0.65);
  for (let i = 0; i < samples; i += 1) {
    const prev = sampled[Math.max(0, i - 1)];
    const cur = sampled[i];
    const next = sampled[Math.min(samples - 1, i + 1)];
    const v = clamp01(cur * 0.64 + (prev + next) * 0.18);
    smoothCurve[i] = v;
    if (v > peakVal) {
      peakVal = v;
      peakSampleIdx = i;
    }
  }

  const hourlyRaw =
    model.peakDayHourly.length === 24
      ? model.peakDayHourly
      : Array.from({ length: 24 }, (_, i) => (i === 13 ? 10 : 2));
  const maxHour = Math.max(1, ...hourlyRaw);
  const hourlyNorm = hourlyRaw.map((v) => clamp01(v / maxHour));

  lastPrepared = {
    model,
    optsKey,
    data,
    smoothCurve,
    peakSampleIdx,
    hourlyNorm,
  };
  return lastPrepared;
}

// ============================================================================
// Fast Zero-GC Sprite & Geometry Drawing Primitives
// ============================================================================

function drawGlowOrb(
  ctx: CanvasRenderingContext2D,
  sprites: SpriteBank | null,
  key: SpriteKey,
  x: number,
  y: number,
  radius: number,
  alpha: number
): void {
  if (alpha <= 0.01 || radius <= 0.5) return;
  if (sprites) {
    ctx.globalAlpha = clamp01(alpha);
    ctx.drawImage(sprites.orb[key], x - radius, y - radius, radius * 2, radius * 2);
    return;
  }
  ctx.fillStyle = key === 'amber' ? `rgba(251, 191, 36, ${alpha})` : `rgba(56, 189, 248, ${alpha})`;
  ctx.beginPath();
  ctx.arc(x, y, radius * 0.4, 0, Math.PI * 2);
  ctx.fill();
}

function drawOpticalStar(
  ctx: CanvasRenderingContext2D,
  sprites: SpriteBank | null,
  key: SpriteKey,
  x: number,
  y: number,
  radius: number,
  alpha: number
): void {
  if (alpha <= 0.01 || radius <= 1) return;
  if (sprites) {
    ctx.globalAlpha = clamp01(alpha);
    ctx.drawImage(sprites.star[key], x - radius, y - radius, radius * 2, radius * 2);
    return;
  }
  ctx.fillStyle = `rgba(238, 247, 255, ${alpha})`;
  ctx.beginPath();
  ctx.arc(x, y, radius * 0.25, 0, Math.PI * 2);
  ctx.fill();
}

function drawAnamorphicFlash(
  ctx: CanvasRenderingContext2D,
  w: number,
  cy: number,
  intensity: number,
  colorMid: string,
  colorCore = 'rgba(240, 249, 255, 1)'
): void {
  if (intensity <= 0.015) return;
  ctx.save();
  ctx.globalCompositeOperation = 'lighter';
  const beamH = 10 + intensity * 44;
  const g = ctx.createLinearGradient(0, cy, w, cy);
  g.addColorStop(0, 'rgba(0,0,0,0)');
  g.addColorStop(0.22, colorMid);
  g.addColorStop(0.5, colorCore);
  g.addColorStop(0.78, colorMid);
  g.addColorStop(1, 'rgba(0,0,0,0)');

  ctx.globalAlpha = intensity * 0.34;
  ctx.fillStyle = g;
  ctx.fillRect(0, cy - beamH * 0.5, w, beamH);

  ctx.globalAlpha = intensity * 0.88;
  ctx.fillRect(0, cy - 2.2, w, 4.4);
  ctx.restore();
}

function traceSmoothCurve(
  ctx: CanvasRenderingContext2D,
  xs: number[],
  ys: number[],
  count: number
): void {
  if (count < 2) return;
  ctx.moveTo(xs[0], ys[0]);
  if (count === 2) {
    ctx.lineTo(xs[1], ys[1]);
    return;
  }
  for (let i = 0; i < count - 1; i += 1) {
    const xMid = (xs[i] + xs[i + 1]) * 0.5;
    const yMid = (ys[i] + ys[i + 1]) * 0.5;
    ctx.quadraticCurveTo(xs[i], ys[i], xMid, yMid);
  }
  ctx.lineTo(xs[count - 1], ys[count - 1]);
}

function fitEllipsis(ctx: CanvasRenderingContext2D, text: string, maxW: number): string {
  if (ctx.measureText(text).width <= maxW) return text;
  let cut = text.length;
  while (cut > 3 && ctx.measureText(`${text.slice(0, cut)}…`).width > maxW) {
    cut -= 1;
  }
  return `${text.slice(0, cut)}…`;
}

function formatDateBadge(iso: string, isZh: boolean): string {
  const m = iso.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return iso;
  return isZh ? `${Number(m[2])}月${Number(m[3])}日` : `${m[2]}/${m[3]}`;
}

function drawMicroBarcode(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  width: number,
  height: number,
  color: string
): void {
  ctx.save();
  ctx.fillStyle = color;
  const bars = 38;
  const step = width / bars;
  for (let i = 0; i < bars; i += 1) {
    const mod = (i * 11 + 5) % 7;
    const bw = mod === 0 ? step * 0.62 : mod % 2 === 0 ? step * 0.36 : step * 0.2;
    ctx.globalAlpha = mod === 0 ? 0.65 : 0.32;
    ctx.fillRect(x + i * step, y, bw, height);
  }
  ctx.restore();
}

/**
 * Computes transition warp energy (0..1) near the 120 BPM cut points (1.50, 3.00, 4.50, 6.00s)
 * so stars stretch into hyper-warp trails and optical lens flares bridge every act seamlessly.
 */
function computeCutWarp(t: number): number {
  const cuts = [1.5, 3.0, 4.5, 6.0];
  let best = 0;
  for (let i = 0; i < cuts.length; i += 1) {
    const d = Math.abs(t - cuts[i]);
    if (d < 0.22) {
      const w = 1 - d / 0.22;
      if (w > best) best = w;
    }
  }
  return best * best;
}

// ============================================================================
// Cinematic Obsidian Cosmos (Volumetric Nebula + 3D Parallax Hyper-Warp Stars)
// ============================================================================

function paintCinematicCosmos(
  ctx: CanvasRenderingContext2D,
  sprites: SpriteBank | null,
  w: number,
  h: number,
  t: number,
  beatPulse: number,
  warp: number,
  nebulaKey: 'blue' | 'amber' | 'violet',
  inwardPull: number // 0..1 during Beat 4 singularity implosion
): void {
  // Pure obsidian base
  ctx.fillStyle = '#03050a';
  ctx.fillRect(0, 0, w, h);

  const cx = w * 0.5;
  const cy = h * 0.48;

  // Dual drifting volumetric silk nebula clouds (pre-baked sprites -> <0.1ms!)
  if (sprites) {
    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    const nebMain = sprites.nebula[nebulaKey];
    const nebAccent = sprites.nebula[nebulaKey === 'blue' ? 'violet' : 'blue'];

    const nx1 = cx + Math.sin(t * 0.55) * 95;
    const ny1 = cy - 90 + Math.cos(t * 0.42) * 70;
    const nr1 = 440 + beatPulse * 48 + warp * 90;
    ctx.globalAlpha = 0.52 + beatPulse * 0.14 + warp * 0.16;
    ctx.drawImage(nebMain, nx1 - nr1, ny1 - nr1, nr1 * 2, nr1 * 2);

    const nx2 = cx - Math.cos(t * 0.48) * 140;
    const ny2 = cy + 210 + Math.sin(t * 0.6) * 80;
    const nr2 = 380 + beatPulse * 30;
    ctx.globalAlpha = 0.34 + beatPulse * 0.1;
    ctx.drawImage(nebAccent, nx2 - nr2, ny2 - nr2, nr2 * 2, nr2 * 2);
    ctx.restore();
  }

  // 135 3D-parallax stars with radial hyper-warp streaking during transitions
  ctx.save();
  ctx.globalCompositeOperation = 'lighter';
  const zoomFactor = 1 + warp * 0.38 - inwardPull * 0.28;

  for (let i = 0; i < STAR_COUNT; i += 1) {
    const s = STAR_FIELD[i];
    // Continuous forward/upward drift with smooth wrap
    let syNorm = s.y - t * s.speed * 0.42;
    syNorm = ((syNorm + 1) % 2 + 2) % 2 - 1;
    const sxNorm = s.x + Math.sin(t * 0.7 + s.phase) * 0.025 * s.z;

    const px = cx + sxNorm * cx * 1.08 * zoomFactor;
    const py = cy + syNorm * cy * 1.08 * zoomFactor;
    if (px < -40 || px > w + 40 || py < -40 || py > h + 40) continue;

    const twinkle = 0.58 + 0.42 * Math.sin(t * (2.6 + s.z * 2.4) + s.phase);
    const alpha = (s.bokeh ? 0.24 : 0.66) * twinkle * (0.65 + s.z * 0.45) * (1 + beatPulse * 0.22);

    if (warp > 0.08 || inwardPull > 0.08) {
      // Stretch stars into cinematic warp streaks radiating from optical center
      const dx = px - cx;
      const dy = py - cy;
      const streak = (warp * 0.22 + inwardPull * 0.16) * (0.5 + s.z);
      const tx = px - dx * streak;
      const ty = py - dy * streak;
      ctx.globalAlpha = clamp01(alpha * 0.85);
      ctx.strokeStyle = s.sprite === 'amber' ? '#fcd34d' : s.sprite === 'violet' ? '#c4b5fd' : '#bae6fd';
      ctx.lineWidth = s.bokeh ? 2.4 : 1.3;
      ctx.beginPath();
      ctx.moveTo(tx, ty);
      ctx.lineTo(px, py);
      ctx.stroke();
    } else {
      const r = s.size * (0.85 + beatPulse * 0.14);
      drawGlowOrb(ctx, sprites, s.sprite, px, py, r, alpha);
    }
  }
  ctx.restore();
}

function paintCinemaHUD(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  t: number,
  year: number,
  accentHex: string
): void {
  // Subtle cinematic edge vignette for focus depth
  const topShade = ctx.createLinearGradient(0, 0, 0, 120);
  topShade.addColorStop(0, 'rgba(3, 5, 10, 0.72)');
  topShade.addColorStop(1, 'rgba(3, 5, 10, 0)');
  ctx.fillStyle = topShade;
  ctx.fillRect(0, 0, w, 120);

  const botShade = ctx.createLinearGradient(0, h - 100, 0, h);
  botShade.addColorStop(0, 'rgba(3, 5, 10, 0)');
  botShade.addColorStop(1, 'rgba(3, 5, 10, 0.82)');
  ctx.fillStyle = botShade;
  ctx.fillRect(0, h - 100, w, 100);

  // Header brand + live cinema timecode
  ctx.save();
  ctx.textBaseline = 'alphabetic';
  ctx.fillStyle = 'rgba(226, 232, 240, 0.74)';
  ctx.font = '600 14px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.textAlign = 'left';
  ctx.fillText('CPAMP · ANNUAL STORY', 40, 50);

  const secInt = Math.floor(t);
  const cs = Math.floor((t - secInt) * 100);
  const tc = `00:0${secInt}.${String(cs).padStart(2, '0')} · ${year}`;
  const tcWidth = ctx.measureText(tc).width;

  // Live pulse indicator dot placed cleanly to the left of measured timecode
  ctx.fillStyle = accentHex;
  ctx.beginPath();
  ctx.arc(w - 40 - tcWidth - 14, 45, 3.5, 0, Math.PI * 2);
  ctx.fill();

  ctx.textAlign = 'right';
  ctx.fillStyle = 'rgba(203, 213, 225, 0.72)';
  ctx.fillText(tc, w - 40, 50);

  // 5-beat segmented cinema progress bar at bottom
  const segBoundaries = [0, 1.5, 3.0, 4.5, 6.0, 8.0];
  const barX = 40;
  const barW = w - 80;
  const gap = 8;
  const barY = h - 26;
  for (let i = 0; i < 5; i += 1) {
    const tStart = segBoundaries[i];
    const tEnd = segBoundaries[i + 1];
    const sx = barX + (tStart / REEL_DURATION_SEC) * barW + (i > 0 ? gap * 0.5 : 0);
    const ex = barX + (tEnd / REEL_DURATION_SEC) * barW - (i < 4 ? gap * 0.5 : 0);
    const sw = Math.max(8, ex - sx);
    const segP = clamp01((t - tStart) / (tEnd - tStart));

    ctx.fillStyle = 'rgba(255, 255, 255, 0.12)';
    ctx.fillRect(sx, barY, sw, 2.5);
    if (segP > 0) {
      ctx.fillStyle = i === 4 ? accentHex : '#38bdf8';
      ctx.fillRect(sx, barY, sw * segP, 2.5);
    }
  }
  ctx.restore();
}

// ============================================================================
// Main Frame Renderer (60fps Cinema Engine — 5 Seamless 120 BPM Movements)
// ============================================================================

/**
 * Renders a single deterministic frame of the 8-second 120 BPM Highlight Reel.
 * Architecture:
 *   - Pre-baked offscreen glow sprites & 3D silk crest cache (locked 60fps, <3ms/frame).
 *   - Strict 120 BPM 16-beat rhythmic pulse + seamless hyper-warp anamorphic transitions.
 *   - Beat 1 (0.00-1.50s): Act 01 — 3D Star-Horizon + Multi-layer Silk Mountain + Comet Embers
 *   - Beat 2 (1.50-3.00s): Act 02/03 — 3D Gyroscope Triple Silk Orbits + Glassmorphic Model Cards
 *   - Beat 3 (3.00-4.50s): Act 04 — 24H Volumetric Silk Spires + Liquid Mirror + Peak God-Ray
 *   - Beat 4 (4.50-6.00s): Act 05 — Singularity Implosion -> Camera-Shake Chromatic Supernova Burst
 *   - Beat 5 (6.00-8.00s): Act 06/07/08 — Metallic Obsidian Pass + Animated Rim Beam + 3D Silk Crest
 */
/**
 * Pre-warms offscreen glow sprites & the active 3D silk crest bitmap so frame 0 plays
 * at a locked 60fps without cold-bake stutter.
 */
export function warmHighlightReelCaches(
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  getSpriteBank();
  const prep = getPreparedReelData(model, opts);
  getBakedCrestCanvas(prep.data.roleId, prep.data.keycapMaterial);
}

export function renderHighlightReelFrame(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  tSec: number,
  model: AfterEnterModel,
  opts: PublicShareOptions,
  iconMap?: Map<string, HTMLImageElement>
): void {
  const t = Math.max(0, Math.min(REEL_DURATION_SEC, tSec));
  const prep = getPreparedReelData(model, opts);
  const { data, smoothCurve, peakSampleIdx, hourlyNorm } = prep;
  const sprites = getSpriteBank();
  const isZh = opts.language.toLowerCase().startsWith('zh');
  const userPal = getReelPalette(data.keycapMaterial);

  // Strict 120 BPM pulse (beat every 0.50s)
  const beatPhase = (t * 2) % 1;
  const beatPulse = Math.exp(-beatPhase * 5.2);
  const warp = computeCutWarp(t);

  // Singularity inward gravity during 4.50..4.78s
  const inwardPull = t >= 4.5 && t < 4.78 ? easeInOutCubic((t - 4.5) / 0.28) : 0;

  // Dynamic nebula mood across 5 acts
  const nebulaKey: 'blue' | 'amber' | 'violet' =
    t >= 6.0 ? userPal.accentSprite : t >= 3.0 && t < 4.5 ? 'amber' : t >= 1.5 && t < 3.0 ? 'violet' : 'blue';

  paintCinematicCosmos(ctx, sprites, w, h, t, beatPulse, warp, nebulaKey, inwardPull);

  const cx = w * 0.5;

  // ===========================================================================
  // BEAT 1 (0.00 - 1.50s): ACT 01 — 3D HORIZON + SILK AURORA MOUNTAIN + COMET
  // ===========================================================================
  if (t < 1.5) {
    const p = clamp01(t / 1.5);
    const drawP = easeOutQuart(clamp01(t / 1.1));
    const exitWarp = easeInOutCubic(clamp01((t - 1.24) / 0.26));
    const fadeOut = 1 - clamp01((t - 1.32) / 0.18);

    ctx.save();
    ctx.globalAlpha = fadeOut;

    // Cinematic camera dolly-in zoom
    const camScale = 1 + p * 0.06 + exitWarp * 0.26;
    ctx.translate(cx, h * 0.56);
    ctx.scale(camScale, camScale);
    ctx.translate(-cx, -h * 0.56);

    const horizonY = h * 0.72;
    const ridgeH = 295;
    const leftX = 36;
    const spanW = w - 72;

    // 1. 3D Perspective Celestial Floor Grid below horizon
    ctx.save();
    ctx.strokeStyle = 'rgba(56, 189, 248, 0.12)';
    ctx.lineWidth = 1;
    // Perspective horizontal latitude lines
    for (let row = 1; row <= 6; row += 1) {
      const f = row / 6;
      const y = horizonY + Math.pow(f, 1.75) * 260;
      ctx.globalAlpha = (1 - f * 0.7) * 0.42 * fadeOut;
      ctx.beginPath();
      ctx.moveTo(0, y);
      ctx.lineTo(w, y);
      ctx.stroke();
    }
    // Perspective radial meridians converging toward horizon vanishing point
    for (let col = -5; col <= 5; col += 1) {
      ctx.globalAlpha = 0.22 * fadeOut;
      ctx.beginPath();
      ctx.moveTo(cx + col * 52, horizonY);
      ctx.lineTo(cx + col * 185, horizonY + 260);
      ctx.stroke();
    }
    ctx.restore();

    // Pre-compute smoothed screen coordinates
    const n = smoothCurve.length;
    const xs = new Array<number>(n);
    const ysMain = new Array<number>(n);
    const ysBack = new Array<number>(n);
    const ysFront = new Array<number>(n);
    for (let i = 0; i < n; i += 1) {
      const frac = i / (n - 1);
      const v = smoothCurve[i];
      const breathe = Math.sin(t * 2.4 + frac * 6.5) * 5;
      xs[i] = leftX + frac * spanW;
      ysMain[i] = horizonY - Math.pow(v, 0.76) * ridgeH - Math.sin(frac * Math.PI) * 28 + breathe;
      ysBack[i] = horizonY - Math.pow(v, 0.68) * (ridgeH * 0.68) - 42 + Math.cos(t * 1.9 + frac * 5) * 6;
      ysFront[i] = horizonY - Math.pow(v, 0.9) * (ridgeH * 0.42) + 8 + Math.sin(t * 3.1 + frac * 8) * 4;
    }

    const visibleCount = Math.max(2, Math.floor(n * drawP));

    // 2. Distant translucent violet-blue background ridge
    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    ctx.strokeStyle = 'rgba(139, 92, 246, 0.34)';
    ctx.lineWidth = 2.2;
    ctx.beginPath();
    traceSmoothCurve(ctx, xs, ysBack, visibleCount);
    ctx.stroke();
    ctx.restore();

    // 3. Luminous silk aurora curtain under main mountain
    const curtain = ctx.createLinearGradient(0, horizonY - ridgeH - 20, 0, horizonY + 24);
    curtain.addColorStop(0, 'rgba(56, 189, 248, 0.42)');
    curtain.addColorStop(0.45, 'rgba(59, 130, 246, 0.16)');
    curtain.addColorStop(0.85, 'rgba(139, 92, 246, 0.06)');
    curtain.addColorStop(1, 'rgba(3, 5, 10, 0)');
    ctx.fillStyle = curtain;
    ctx.beginPath();
    ctx.moveTo(xs[0], horizonY);
    traceSmoothCurve(ctx, xs, ysMain, visibleCount);
    ctx.lineTo(xs[visibleCount - 1], horizonY);
    ctx.closePath();
    ctx.fill();

    // 4. Multi-pass additive silk ridge ribbon (3-layer bloom, zero shadowBlur!)
    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    const passes: ReadonlyArray<readonly [number, string]> = [
      [18, 'rgba(37, 99, 235, 0.22)'],
      [7, 'rgba(56, 189, 248, 0.56)'],
      [2.2, 'rgba(240, 249, 255, 0.98)'],
    ];
    for (const [lw, col] of passes) {
      ctx.strokeStyle = col;
      ctx.lineWidth = lw;
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
      ctx.beginPath();
      traceSmoothCurve(ctx, xs, ysMain, visibleCount);
      ctx.stroke();
    }

    // Foreground harmonic silk filament
    ctx.strokeStyle = 'rgba(56, 189, 248, 0.42)';
    ctx.lineWidth = 1.4;
    ctx.beginPath();
    traceSmoothCurve(ctx, xs, ysFront, visibleCount);
    ctx.stroke();

    // Mirror reflection of main mountain on obsidian floor
    ctx.save();
    ctx.translate(0, horizonY * 2);
    ctx.scale(1, -0.34);
    ctx.globalAlpha = 0.28 * fadeOut;
    ctx.strokeStyle = 'rgba(56, 189, 248, 0.8)';
    ctx.lineWidth = 3.5;
    ctx.beginPath();
    traceSmoothCurve(ctx, xs, ysMain, visibleCount);
    ctx.stroke();
    ctx.restore();

    // Glowing horizon laser baseline
    const hLine = ctx.createLinearGradient(leftX, 0, leftX + spanW, 0);
    hLine.addColorStop(0, 'rgba(56, 189, 248, 0)');
    hLine.addColorStop(0.5, 'rgba(125, 211, 252, 0.72)');
    hLine.addColorStop(1, 'rgba(56, 189, 248, 0)');
    ctx.strokeStyle = hLine;
    ctx.lineWidth = 1.6;
    ctx.beginPath();
    ctx.moveTo(leftX, horizonY);
    ctx.lineTo(leftX + spanW, horizonY);
    ctx.stroke();

    // Travelling comet star-core + 20 luminous trailing ember motes
    const tipX = xs[visibleCount - 1];
    const tipY = ysMain[visibleCount - 1];
    for (let e = 1; e <= 18; e += 1) {
      const idx = Math.max(0, visibleCount - 1 - e);
      const fracE = 1 - e / 19;
      const ex = xs[idx] + Math.sin(t * 9 + e * 1.7) * (1 - fracE) * 14;
      const ey = ysMain[idx] - (1 - fracE) * 28 + Math.cos(t * 7 + e) * 6;
      drawGlowOrb(ctx, sprites, e % 3 === 0 ? 'white' : 'cyan', ex, ey, 4 + fracE * 11, fracE * 0.75 * fadeOut);
    }
    drawOpticalStar(ctx, sprites, 'cyan', tipX, tipY, 54 + beatPulse * 14, 0.96 * fadeOut);

    // Peak summit golden beacon + soft feathered celestial light spire (zero hard box edges)
    if (visibleCount > peakSampleIdx) {
      const pkX = xs[peakSampleIdx];
      const pkY = ysMain[peakSampleIdx];
      const pkRise = easeOutCubic(clamp01((t - 0.62) / 0.42));
      const spireGrad = ctx.createLinearGradient(pkX, pkY - 240, pkX, horizonY);
      spireGrad.addColorStop(0, 'rgba(251, 191, 36, 0)');
      spireGrad.addColorStop(0.62, `rgba(252, 211, 77, ${0.52 * pkRise})`);
      spireGrad.addColorStop(1, 'rgba(245, 158, 11, 0)');
      ctx.strokeStyle = spireGrad;
      ctx.lineWidth = 3.2;
      ctx.beginPath();
      ctx.moveTo(pkX, pkY - 240);
      ctx.lineTo(pkX, horizonY);
      ctx.stroke();
      drawGlowOrb(ctx, sprites, 'amber', pkX, pkY - 56, 56 * pkRise, 0.36 * pkRise * fadeOut);
      drawOpticalStar(ctx, sprites, 'amber', pkX, pkY, (44 + beatPulse * 16) * pkRise, 0.98 * pkRise * fadeOut);
    }
    ctx.restore();

    // 5. Cinema Opening Title Typography (tracking-in + light sweep)
    const titleP = easeOutQuart(clamp01(t / 0.5));
    ctx.save();
    ctx.globalAlpha = titleP * fadeOut;
    ctx.textAlign = 'center';

    // Kicker pill with micro hairline wings
    const ky = h * 0.21;
    ctx.fillStyle = '#38bdf8';
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(isZh ? '01 · 第一盏灯' : '01 · FIRST LIGHT', cx, ky);
    ctx.strokeStyle = 'rgba(56, 189, 248, 0.35)';
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(cx - 140, ky - 5);
    ctx.lineTo(cx - 76, ky - 5);
    ctx.moveTo(cx + 76, ky - 5);
    ctx.lineTo(cx + 140, ky - 5);
    ctx.stroke();

    // Main title with subtle upward arrival
    const titleY = h * 0.285 + (1 - titleP) * 20;
    const titleGrad = ctx.createLinearGradient(cx - 170, titleY - 50, cx + 170, titleY + 12);
    titleGrad.addColorStop(0, '#e0f2fe');
    titleGrad.addColorStop(0.5, '#ffffff');
    titleGrad.addColorStop(1, '#7dd3fc');
    ctx.fillStyle = titleGrad;
    ctx.font = '800 68px system-ui, -apple-system, sans-serif';
    ctx.fillText(isZh ? '回车之后' : 'AFTER ENTER', cx, titleY);

    ctx.fillStyle = 'rgba(203, 213, 225, 0.84)';
    ctx.font = '500 21px system-ui, -apple-system, sans-serif';
    ctx.fillText(
      isZh
        ? `${data.activeDays} 个活跃日 · 每一道光都被记录`
        : `${data.activeDays} active days · every spark recorded`,
      cx,
      h * 0.34
    );

    // Sweeping optical light blade across opening title
    const sweepP = clamp01((t - 0.12) / 0.72);
    if (sweepP > 0 && sweepP < 1) {
      drawAnamorphicFlash(ctx, w, titleY - 22, Math.sin(sweepP * Math.PI) * 0.55, 'rgba(56, 189, 248, 0.7)');
    }
    ctx.restore();

    ctx.restore();
  }

  // ===========================================================================
  // BEAT 2 (1.50 - 3.00s): ACT 02/03 — 3D GYROSCOPE ORBITS + GLASS MODEL CARDS
  // ===========================================================================
  if (t >= 1.5 && t < 3.0) {
    const localT = t - 1.5; // 0..1.50
    const enterP = easeOutExpo(clamp01(localT / 0.42));
    const splitP = easeInOutCubic(clamp01((localT - 0.3) / 0.52));
    const exitWarp = easeInOutCubic(clamp01((localT - 1.26) / 0.24));
    const fadeIn = clamp01(localT / 0.12);
    const fadeOut = 1 - clamp01((localT - 1.32) / 0.18);
    const alphaAll = fadeIn * fadeOut;

    const ringCy = h * 0.41;

    ctx.save();
    ctx.globalAlpha = alphaAll;

    // Gentle camera push-in
    const camScale = 0.94 + 0.06 * enterP + exitWarp * 0.22;
    ctx.translate(cx, ringCy);
    ctx.scale(camScale, camScale);
    ctx.translate(-cx, -ringCy);

    // Kicker
    ctx.textAlign = 'center';
    ctx.fillStyle = splitP < 0.42 ? '#38bdf8' : '#a78bfa';
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(
      splitP < 0.42
        ? isZh
          ? '02 · 年度规模'
          : '02 · ANNUAL SCALE'
        : isZh
          ? '03 · 主力阵营'
          : '03 · TOP ORBITS',
      cx,
      128
    );

    // Outer astronomical compass ring rotating steadily
    ctx.save();
    ctx.translate(cx, ringCy);
    ctx.rotate(localT * 0.22);
    ctx.strokeStyle = 'rgba(148, 163, 184, 0.16)';
    ctx.lineWidth = 1.2;
    ctx.setLineDash([3, 11]);
    ctx.beginPath();
    ctx.arc(0, 0, 266 * enterP, 0, Math.PI * 2);
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.restore();

    // 3D Multi-Axis Gyroscope Silk Orbits with energy arcs & comet tails
    const orbits: ReadonlyArray<{
      r: number;
      tilt: number;
      flat: number;
      col: string;
      glow: string;
      sprite: SpriteKey;
      speed: number;
      phase: number;
    }> = [
      { r: 238, tilt: -0.34 * splitP, flat: 1 - 0.36 * splitP, col: '#38bdf8', glow: 'rgba(56, 189, 248, 0.34)', sprite: 'cyan', speed: 2.1, phase: 0.3 },
      { r: 192, tilt: 0.42 * splitP, flat: 1 - 0.42 * splitP, col: '#a78bfa', glow: 'rgba(167, 139, 250, 0.32)', sprite: 'violet', speed: -2.6, phase: 2.2 },
      { r: 148, tilt: -0.16 * splitP, flat: 1 - 0.26 * splitP, col: '#fb7185', glow: 'rgba(251, 113, 133, 0.30)', sprite: 'rose', speed: 3.2, phase: 4.1 },
    ];

    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    for (let i = 0; i < orbits.length; i += 1) {
      const ob = orbits[i];
      const rad = lerp(196, ob.r, splitP) * (0.35 + 0.65 * enterP) * (1 + beatPulse * 0.025);
      const rx = rad;
      const ry = rad * ob.flat;

      ctx.save();
      ctx.translate(cx, ringCy);
      ctx.rotate(ob.tilt);

      // Soft outer silk bloom
      ctx.strokeStyle = ob.glow;
      ctx.lineWidth = i === 0 ? 11 : 7.5;
      ctx.beginPath();
      ctx.ellipse(0, 0, rx, ry, 0, 0, Math.PI * 2);
      ctx.stroke();

      // Core razor filament
      ctx.strokeStyle = ob.col;
      ctx.lineWidth = i === 0 ? 2.3 : 1.7;
      ctx.beginPath();
      ctx.ellipse(0, 0, rx, ry, 0, 0, Math.PI * 2);
      ctx.stroke();

      // Bright high-energy comet arc sweeping around each orbit
      const headAng = ob.phase + localT * ob.speed;
      ctx.strokeStyle = '#ffffff';
      ctx.lineWidth = i === 0 ? 3.2 : 2.4;
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.ellipse(0, 0, rx, ry, 0, headAng - 0.52, headAng);
      ctx.stroke();

      // Comet optical starflare at head
      const hx = Math.cos(headAng) * rx;
      const hy = Math.sin(headAng) * ry;
      drawOpticalStar(ctx, sprites, ob.sprite, hx, hy, (i === 0 ? 38 : 28) + beatPulse * 8, 0.95 * alphaAll);
      ctx.restore();
    }
    ctx.restore();

    // Central Obsidian Sanctuary Sphere behind metric
    const coreR = (108 + beatPulse * 8) * enterP;
    const coreGrad = ctx.createRadialGradient(cx, ringCy - 18, 8, cx, ringCy, coreR);
    coreGrad.addColorStop(0, 'rgba(30, 58, 138, 0.58)');
    coreGrad.addColorStop(0.68, 'rgba(6, 12, 28, 0.88)');
    coreGrad.addColorStop(1, 'rgba(56, 189, 248, 0.24)');
    ctx.fillStyle = coreGrad;
    ctx.beginPath();
    ctx.arc(cx, ringCy, coreR, 0, Math.PI * 2);
    ctx.fill();
    ctx.strokeStyle = 'rgba(125, 211, 252, 0.34)';
    ctx.lineWidth = 1.2;
    ctx.stroke();

    // Center hero metric (honors includeTokens allowlist)
    const heroNum = data.totalTokensText
      ? data.totalTokensText
      : isZh
        ? `${data.activeDays} 天`
        : `${data.activeDays}d`;
    ctx.textAlign = 'center';
    ctx.fillStyle = '#ffffff';
    ctx.font = '800 52px system-ui, -apple-system, sans-serif';
    ctx.fillText(heroNum, cx, ringCy + 6);

    // Emerald Cache Pill inside/below core
    const heroSub = data.totalTokensText
      ? isZh
        ? `缓存免重算 ${data.cachePctText ?? '—'}`
        : `Cache reuse ${data.cachePctText ?? '—'}`
      : isZh
        ? `${data.distinctModels} 种模型`
        : `${data.distinctModels} models`;
    ctx.fillStyle = data.totalTokensText ? '#34d399' : '#bae6fd';
    ctx.font = '600 17px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(heroSub, cx, ringCy + 42);

    // Lower Glassmorphic Model Cards (staggered slide-in; STRICT allowlist)
    if (data.models.length > 0) {
      const startY = h * 0.655;
      const cardX = 52;
      const cardW = w - 104;
      const cardH = 74;
      const cardColors: ReadonlyArray<{ hex: string; sprite: SpriteKey; tint: string }> = [
        { hex: '#38bdf8', sprite: 'cyan', tint: 'rgba(56, 189, 248, 0.14)' },
        { hex: '#a78bfa', sprite: 'violet', tint: 'rgba(167, 139, 250, 0.13)' },
        { hex: '#fb7185', sprite: 'rose', tint: 'rgba(251, 113, 133, 0.12)' },
      ];

      data.models.slice(0, 3).forEach((m, idx) => {
        const cardP = easeOutQuart(clamp01((localT - 0.18 - idx * 0.12) / 0.42));
        if (cardP <= 0.01) return;
        const cc = cardColors[idx] ?? cardColors[0];
        const slideY = (1 - cardP) * 34;
        const y = startY + idx * 88 + slideY;

        ctx.save();
        ctx.globalAlpha = cardP * alphaAll;

        // Obsidian frosted glass card body
        const bgGrad = ctx.createLinearGradient(cardX, y, cardX + cardW, y + cardH);
        bgGrad.addColorStop(0, 'rgba(15, 23, 42, 0.78)');
        bgGrad.addColorStop(1, 'rgba(6, 10, 22, 0.88)');
        ctx.fillStyle = bgGrad;
        ctx.beginPath();
        ctx.roundRect(cardX, y, cardW, cardH, 14);
        ctx.fill();

        // Top specular rim + subtle outer border
        ctx.strokeStyle = 'rgba(255, 255, 255, 0.12)';
        ctx.lineWidth = 1;
        ctx.stroke();

        // Left glowing accent edge bar
        ctx.fillStyle = cc.hex;
        ctx.beginPath();
        ctx.roundRect(cardX + 1, y + 12, 3.5, cardH - 24, 2);
        ctx.fill();

        // Rank badge
        ctx.fillStyle = cc.hex;
        ctx.font = '700 15px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.textAlign = 'left';
        ctx.fillText(`0${idx + 1}`, cardX + 20, y + 34);

        // Brand SVG icon
        let nameX = cardX + 54;
        const iconImg = m.iconUrl && iconMap ? iconMap.get(m.iconUrl) : undefined;
        if (iconImg && iconImg.complete && iconImg.naturalWidth > 0) {
          ctx.drawImage(iconImg, nameX, y + 16, 24, 24);
          nameX += 34;
        }

        // Model name
        ctx.fillStyle = '#f8fafc';
        ctx.font = '600 20px system-ui, -apple-system, sans-serif';
        ctx.fillText(fitEllipsis(ctx, m.name, cardW - (nameX - cardX) - 104), nameX, y + 35);

        // Share %
        ctx.textAlign = 'right';
        ctx.fillStyle = '#ffffff';
        ctx.font = '700 21px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(`${m.sharePct.toFixed(1)}%`, cardX + cardW - 20, y + 35);

        // Silk animated progress bar + glowing head spark
        const barLeft = cardX + 20;
        const barFullW = cardW - 40;
        const barY = y + 54;
        const fillW = Math.max(26, (barFullW * Math.min(100, m.sharePct) * cardP) / 100);
        ctx.fillStyle = 'rgba(255, 255, 255, 0.08)';
        ctx.beginPath();
        ctx.roundRect(barLeft, barY, barFullW, 4.5, 999);
        ctx.fill();

        const progGrad = ctx.createLinearGradient(barLeft, 0, barLeft + fillW, 0);
        progGrad.addColorStop(0, cc.tint);
        progGrad.addColorStop(0.65, cc.hex);
        progGrad.addColorStop(1, '#ffffff');
        ctx.fillStyle = progGrad;
        ctx.beginPath();
        ctx.roundRect(barLeft, barY, fillW, 4.5, 999);
        ctx.fill();

        ctx.save();
        ctx.globalCompositeOperation = 'lighter';
        drawGlowOrb(ctx, sprites, cc.sprite, barLeft + fillW, barY + 2.2, 14, 0.9 * cardP * alphaAll);
        ctx.restore();

        ctx.restore();
      });
    } else {
      // Public-redacted summary pill (no model names exposed)
      ctx.fillStyle = 'rgba(15, 23, 42, 0.72)';
      ctx.strokeStyle = 'rgba(125, 211, 252, 0.25)';
      ctx.lineWidth = 1.2;
      ctx.beginPath();
      ctx.roundRect(96, h * 0.71, w - 192, 68, 16);
      ctx.fill();
      ctx.stroke();

      ctx.fillStyle = 'rgba(226, 232, 240, 0.88)';
      ctx.font = '600 20px system-ui, -apple-system, sans-serif';
      ctx.textAlign = 'center';
      ctx.fillText(
        isZh
          ? `${data.activeDays} 个活跃日 · 横跨 ${data.distinctModels} 种模型`
          : `${data.activeDays} active days · ${data.distinctModels} models`,
        cx,
        h * 0.71 + 41
      );
    }

    ctx.restore();
  }

  // ===========================================================================
  // BEAT 3 (3.00 - 4.50s): ACT 04 — 24H VOLUMETRIC SILK SPIRES & MIRROR GOD-RAY
  // ===========================================================================
  if (t >= 3.0 && t < 4.5) {
    const localT = t - 3.0; // 0..1.50
    const enterP = easeOutQuart(clamp01(localT / 0.54));
    const fadeIn = clamp01(localT / 0.12);
    const fadeOut = 1 - clamp01((localT - 1.32) / 0.18);
    const alphaAll = fadeIn * fadeOut;

    const horizonY = h * 0.67;
    const leftX = 48;
    const spanW = w - 96;
    const maxH = 350;
    const peakHour = model.peakDayHourPeak;

    ctx.save();
    ctx.globalAlpha = alphaAll;

    // Header
    ctx.textAlign = 'center';
    ctx.fillStyle = '#fbbf24';
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(isZh ? '04 · 那一天' : '04 · THAT DAY', cx, 146);

    const dayHeadline = data.specialDateText
      ? formatDateBadge(data.specialDateText, isZh)
      : isZh
        ? '最燃的一天'
        : 'THE PEAK DAY';
    const titleGrad = ctx.createLinearGradient(cx - 180, 175, cx + 180, 232);
    titleGrad.addColorStop(0, '#fffbeb');
    titleGrad.addColorStop(0.5, '#ffffff');
    titleGrad.addColorStop(1, '#fcd34d');
    ctx.fillStyle = titleGrad;
    ctx.font = '800 58px system-ui, -apple-system, sans-serif';
    ctx.fillText(dayHeadline, cx, 218);

    const daySub =
      data.peakDayTokensText && data.peakVsRatioText
        ? isZh
          ? `${data.peakDayTokensText} Token · 活跃日均值 ${data.peakVsRatioText}`
          : `${data.peakDayTokensText} Tokens · ${data.peakVsRatioText} avg day`
        : data.peakVsRatioText
          ? isZh
            ? `单日强度达活跃日均值 ${data.peakVsRatioText}`
            : `${data.peakVsRatioText} active day average`
          : isZh
            ? '24 小时极光棱柱天际线'
            : '24-hour silk prism horizon';
    ctx.fillStyle = 'rgba(226, 232, 240, 0.84)';
    ctx.font = '500 20px system-ui, -apple-system, sans-serif';
    ctx.fillText(daySub, cx, 260);

    // Liquid obsidian mirror floor ripples below horizon
    ctx.save();
    for (let r = 1; r <= 7; r += 1) {
      const f = r / 7;
      const ry = horizonY + Math.pow(f, 1.65) * 190;
      const rippleShift = Math.sin(localT * 3.5 + r * 1.1) * 18;
      ctx.globalAlpha = (1 - f) * 0.22 * alphaAll;
      ctx.strokeStyle = '#38bdf8';
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(leftX + rippleShift, ry);
      ctx.lineTo(leftX + spanW + rippleShift, ry);
      ctx.stroke();
    }
    ctx.restore();

    // Sweeping vertical scanner light curtain across 24 hours
    const scanFrac = clamp01((localT - 0.1) / 1.15);
    const scanX = leftX + scanFrac * spanW;

    ctx.save();
    ctx.globalCompositeOperation = 'lighter';

    if (scanFrac > 0 && scanFrac < 1) {
      const scGrad = ctx.createLinearGradient(scanX - 50, 0, scanX + 20, 0);
      scGrad.addColorStop(0, 'rgba(56, 189, 248, 0)');
      scGrad.addColorStop(0.75, 'rgba(56, 189, 248, 0.16)');
      scGrad.addColorStop(1, 'rgba(224, 242, 254, 0)');
      ctx.fillStyle = scGrad;
      ctx.fillRect(scanX - 50, horizonY - maxH - 40, 70, maxH + 160);
    }

    // Peak hour volumetric golden God-Ray soaring to the top of the frame
    const peakX = leftX + (peakHour / 23) * spanW;
    const peakGodRay = ctx.createLinearGradient(peakX, 270, peakX, horizonY);
    peakGodRay.addColorStop(0, 'rgba(251, 191, 36, 0)');
    peakGodRay.addColorStop(0.55, `rgba(251, 191, 36, ${(0.18 + beatPulse * 0.08) * enterP})`);
    peakGodRay.addColorStop(1, 'rgba(245, 158, 11, 0.04)');
    ctx.fillStyle = peakGodRay;
    ctx.beginPath();
    ctx.moveTo(peakX - 42, 270);
    ctx.lineTo(peakX + 42, 270);
    ctx.lineTo(peakX + 14, horizonY);
    ctx.lineTo(peakX - 14, horizonY);
    ctx.closePath();
    ctx.fill();

    // 24 Volumetric Silk Prisms + Obsidian Reflections
    for (let hr = 0; hr < 24; hr += 1) {
      const frac = hr / 23;
      const sx = leftX + frac * spanW;
      const norm = hourlyNorm[hr];
      const isPeak = hr === peakHour;
      const stagger = easeOutBack(clamp01((localT - frac * 0.28) / 0.52));
      const scanBoost = Math.exp(-Math.pow((frac - scanFrac) * 9, 2)) * 0.18;
      const spireH = Math.max(16, Math.pow(norm, 0.72) * maxH * (1 + scanBoost + (isPeak ? beatPulse * 0.05 : 0))) * stagger;
      const reflH = spireH * 0.42;

      // Soft outer prism glow column
      const prismW = isPeak ? 16 : 9;
      ctx.fillStyle = isPeak ? 'rgba(251, 191, 36, 0.24)' : 'rgba(56, 189, 248, 0.14)';
      ctx.fillRect(sx - prismW * 0.5, horizonY - spireH, prismW, spireH);

      // Core razor filament upward
      const gUp = ctx.createLinearGradient(sx, horizonY - spireH, sx, horizonY);
      if (isPeak) {
        gUp.addColorStop(0, '#ffffff');
        gUp.addColorStop(0.22, '#fcd34d');
        gUp.addColorStop(0.75, 'rgba(245, 158, 11, 0.72)');
        gUp.addColorStop(1, 'rgba(245, 158, 11, 0.15)');
      } else {
        gUp.addColorStop(0, '#f0f9ff');
        gUp.addColorStop(0.25, '#38bdf8');
        gUp.addColorStop(0.8, 'rgba(59, 130, 246, 0.46)');
        gUp.addColorStop(1, 'rgba(59, 130, 246, 0.08)');
      }
      ctx.strokeStyle = gUp;
      ctx.lineWidth = isPeak ? 5 : 2.6;
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.moveTo(sx, horizonY);
      ctx.lineTo(sx, horizonY - spireH);
      ctx.stroke();

      // Liquid mirror reflection downward
      const gDown = ctx.createLinearGradient(sx, horizonY, sx, horizonY + reflH);
      gDown.addColorStop(0, isPeak ? 'rgba(251, 191, 36, 0.48)' : 'rgba(56, 189, 248, 0.28)');
      gDown.addColorStop(1, 'rgba(0, 0, 0, 0)');
      ctx.strokeStyle = gDown;
      ctx.lineWidth = isPeak ? 4 : 2;
      ctx.beginPath();
      ctx.moveTo(sx, horizonY);
      ctx.lineTo(sx, horizonY + reflH);
      ctx.stroke();

      // Summit star flare
      if (isPeak && spireH > 24) {
        drawOpticalStar(ctx, sprites, 'amber', sx, horizonY - spireH, 54 + beatPulse * 14, 0.98 * alphaAll);
      } else if (norm > 0.3 || scanBoost > 0.06) {
        drawGlowOrb(ctx, sprites, 'cyan', sx, horizonY - spireH, 12 + scanBoost * 24, (0.65 + scanBoost) * alphaAll);
      }
    }

    // Horizon glowing cyan blade
    const hBlade = ctx.createLinearGradient(leftX - 20, 0, leftX + spanW + 20, 0);
    hBlade.addColorStop(0, 'rgba(56, 189, 248, 0)');
    hBlade.addColorStop(0.5, 'rgba(186, 230, 253, 0.85)');
    hBlade.addColorStop(1, 'rgba(56, 189, 248, 0)');
    ctx.strokeStyle = hBlade;
    ctx.lineWidth = 2;
    ctx.beginPath();
    ctx.moveTo(leftX - 20, horizonY);
    ctx.lineTo(leftX + spanW + 20, horizonY);
    ctx.stroke();
    ctx.restore();

    // Floating Peak Hour Stamp Badge positioned cleanly above golden star summit
    const peakTagP = easeOutCubic(clamp01((localT - 0.34) / 0.32));
    if (peakTagP > 0.01) {
      const peakBadgeX = Math.max(120, Math.min(w - 120, peakX));
      const peakBadgeY = horizonY - maxH - 96;
      ctx.save();
      ctx.globalAlpha = peakTagP * alphaAll;
      // Whisper-thin vertical leader tick down toward summit star
      ctx.strokeStyle = 'rgba(252, 211, 77, 0.48)';
      ctx.lineWidth = 1.2;
      ctx.beginPath();
      ctx.moveTo(peakX, peakBadgeY + 18);
      ctx.lineTo(peakX, horizonY - maxH - 44);
      ctx.stroke();

      ctx.fillStyle = 'rgba(18, 14, 6, 0.84)';
      ctx.strokeStyle = 'rgba(252, 211, 77, 0.65)';
      ctx.lineWidth = 1.3;
      ctx.beginPath();
      ctx.roundRect(peakBadgeX - 76, peakBadgeY - 18, 152, 34, 999);
      ctx.fill();
      ctx.stroke();
      ctx.fillStyle = '#fef3c7';
      ctx.font = '700 14px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.textAlign = 'center';
      ctx.fillText(`PEAK · ${String(peakHour).padStart(2, '0')}:00`, peakBadgeX, peakBadgeY + 4);
      ctx.restore();
    }

    // Horizon cardinal hour stamps
    ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
    ctx.font = '600 14px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.textAlign = 'center';
    for (const hr of [0, 6, 12, 18, 23]) {
      const sx = leftX + (hr / 23) * spanW;
      ctx.fillText(`${String(hr).padStart(2, '0')}:00`, sx, horizonY + 178);
    }

    ctx.restore();
  }

  // ===========================================================================
  // BEAT 4 (4.50 - 6.00s): ACT 05 — SINGULARITY IMPLOSION -> SUPERNOVA BURST
  // ===========================================================================
  if (t >= 4.5 && t < 6.0) {
    const localT = t - 4.5; // 0..1.50
    const dropAt = 0.28; // Detonates at 4.78s -> tSec=4.8 is inside full burst showing peakConcurrency!
    const cy = h * 0.47;
    const fadeIn = clamp01(localT / 0.08);
    const fadeOut = 1 - clamp01((localT - 1.32) / 0.18);
    const alphaAll = fadeIn * fadeOut;

    const rayCount = Math.min(40, Math.max(24, data.peakConcurrency));

    ctx.save();
    ctx.globalAlpha = alphaAll;

    if (localT < dropAt) {
      // Stage 1: Gravitational Implosion (Camera Zoom In + 36 Silk Accretion Filaments)
      const cp = easeInOutCubic(localT / dropAt);
      const zoomIn = 1 + cp * 0.16;
      ctx.translate(cx, cy);
      ctx.scale(zoomIn, zoomIn);
      ctx.translate(-cx, -cy);

      ctx.save();
      ctx.globalCompositeOperation = 'lighter';
      for (let i = 0; i < rayCount; i += 1) {
        const ang = (i / rayCount) * Math.PI * 2 + cp * 0.65;
        const outerR = (1 - cp * 0.88) * 480 + 24;
        const innerR = Math.max(6, outerR - 180 * (1 - cp * 0.45));
        const x1 = cx + Math.cos(ang) * outerR;
        const y1 = cy + Math.sin(ang) * outerR;
        const x2 = cx + Math.cos(ang) * innerR;
        const y2 = cy + Math.sin(ang) * innerR;
        ctx.strokeStyle = i % 2 === 0 ? 'rgba(56, 189, 248, 0.78)' : 'rgba(59, 130, 246, 0.62)';
        ctx.lineWidth = i % 3 === 0 ? 3 : 1.8;
        ctx.beginPath();
        ctx.moveTo(x1, y1);
        ctx.lineTo(x2, y2);
        ctx.stroke();
      }

      // Compressing singularity halo
      drawOpticalStar(ctx, sprites, 'cyan', cx, cy, 44 + cp * 88, 0.98 * alphaAll);
      ctx.restore();
    } else {
      // Stage 2: Supernova Detonation (Camera Shake + Anamorphic Blade + Chromatic Split + 4D Shockwaves)
      const bp = clamp01((localT - dropAt) / 1.22);
      const eject = easeOutExpo(clamp01(bp / 0.62));
      const flash = Math.exp(-bp * 6.2);

      // Damped impact camera shake
      const shakeAmp = Math.exp(-bp * 11) * 14;
      const shakeX = Math.sin(bp * 85) * shakeAmp;
      const shakeY = Math.cos(bp * 98) * shakeAmp * 0.7;
      ctx.translate(shakeX, shakeY);

      ctx.save();
      ctx.globalCompositeOperation = 'lighter';

      // Four 3D tilted silk gravitational shockwaves
      const waves = [
        { delay: 0.0, rot: -0.34, flat: 0.36, col: 'rgba(125, 211, 252, 0.88)', lw: 4.2 },
        { delay: 0.05, rot: 0.54, flat: 0.31, col: 'rgba(59, 130, 246, 0.78)', lw: 3.4 },
        { delay: 0.11, rot: -1.08, flat: 0.28, col: 'rgba(167, 139, 250, 0.68)', lw: 2.8 },
        { delay: 0.17, rot: 0.12, flat: 0.58, col: 'rgba(224, 242, 254, 0.52)', lw: 2.0 },
      ];
      for (const wv of waves) {
        const wp = clamp01((bp - wv.delay) / 0.74);
        if (wp <= 0) continue;
        const r = easeOutQuart(wp) * 620;
        const wa = (1 - wp) * (1 - wp * 0.35);
        ctx.save();
        ctx.translate(cx, cy);
        ctx.rotate(wv.rot);
        ctx.globalAlpha = wa * alphaAll;
        ctx.strokeStyle = wv.col;
        ctx.lineWidth = wv.lw * (1 - wp * 0.55);
        ctx.beginPath();
        ctx.ellipse(0, 0, r, r * wv.flat, 0, 0, Math.PI * 2);
        ctx.stroke();
        ctx.restore();
      }

      // 36+ high-velocity liquid theme-blue supernova rays
      for (let i = 0; i < rayCount; i += 1) {
        const ang = (i / rayCount) * Math.PI * 2 + bp * 0.14;
        const speedMul = 0.7 + (i % 5) * 0.22;
        const len = (190 + (i % 4) * 85) * eject * speedMul;
        const startR = 36 + eject * 48 * speedMul;
        const x1 = cx + Math.cos(ang) * startR;
        const y1 = cy + Math.sin(ang) * startR;
        const x2 = cx + Math.cos(ang) * (startR + len);
        const y2 = cy + Math.sin(ang) * (startR + len);

        ctx.globalAlpha = (1 - bp * 0.45) * alphaAll;
        ctx.strokeStyle = i % 4 === 0 ? '#e0f2fe' : i % 2 === 0 ? '#38bdf8' : '#3b82f6';
        ctx.lineWidth = i % 3 === 0 ? 3.4 : 1.9;
        ctx.lineCap = 'round';
        ctx.beginPath();
        ctx.moveTo(x1, y1);
        ctx.lineTo(x2, y2);
        ctx.stroke();

        // Flying ejecta spark at tip of alternating rays
        if (i % 2 === 0) {
          drawGlowOrb(ctx, sprites, i % 4 === 0 ? 'white' : 'cyan', x2, y2, 10 + (1 - bp) * 10, (1 - bp * 0.6) * alphaAll);
        }
      }

      // Instantaneous full-width anamorphic sapphire lens flare on impact
      if (flash > 0.02) {
        drawAnamorphicFlash(ctx, w, cy, flash, 'rgba(56, 189, 248, 0.92)');
        drawOpticalStar(ctx, sprites, 'white', cx, cy, 180 * flash, flash * 0.9 * alphaAll);
      }
      ctx.restore();

      // Soft obsidian reading vignette behind monumental concurrency numeral
      const halo = ctx.createRadialGradient(cx, cy, 24, cx, cy, 248);
      halo.addColorStop(0, 'rgba(3, 5, 10, 0.8)');
      halo.addColorStop(0.56, 'rgba(3, 5, 10, 0.46)');
      halo.addColorStop(1, 'rgba(3, 5, 10, 0)');
      ctx.fillStyle = halo;
      ctx.beginPath();
      ctx.arc(cx, cy, 248, 0, Math.PI * 2);
      ctx.fill();

      // Monumental Concurrency Numeral with Chromatic Aberration Split on impact
      const numPop = easeOutBack(clamp01((localT - dropAt) / 0.28));
      const countVal = Math.max(1, Math.round(1 + (data.peakConcurrency - 1) * clamp01((localT - dropAt) / 0.22)));
      const numStr = String(countVal);
      const chromaShift = Math.exp(-bp * 9) * 9;

      ctx.save();
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';

      ctx.fillStyle = '#38bdf8';
      ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(isZh ? '05 · 同时发生' : '05 · PEAK CONCURRENCY', cx, cy - 126);

      ctx.save();
      ctx.translate(cx, cy + 4);
      const numScale = 0.72 + 0.28 * numPop + beatPulse * 0.03;
      ctx.scale(numScale, numScale);
      ctx.font = '800 144px system-ui, -apple-system, sans-serif';

      if (chromaShift > 0.5) {
        ctx.globalCompositeOperation = 'lighter';
        ctx.fillStyle = 'rgba(56, 189, 248, 0.55)';
        ctx.fillText(numStr, -chromaShift, 0);
        ctx.fillStyle = 'rgba(244, 63, 94, 0.45)';
        ctx.fillText(numStr, chromaShift, 0);
        ctx.globalCompositeOperation = 'source-over';
      }

      const numGrad = ctx.createLinearGradient(0, -64, 0, 64);
      numGrad.addColorStop(0, '#ffffff');
      numGrad.addColorStop(0.55, '#e0f2fe');
      numGrad.addColorStop(1, '#7dd3fc');
      ctx.fillStyle = numGrad;
      ctx.fillText(numStr, 0, 0);
      ctx.restore();

      ctx.fillStyle = 'rgba(224, 242, 254, 0.92)';
      ctx.font = '600 22px system-ui, -apple-system, sans-serif';
      ctx.fillText(
        isZh ? '条请求在同一瞬间同时在途' : 'requests in flight simultaneously',
        cx,
        cy + 104
      );
      ctx.restore();
    }

    ctx.restore();
  }

  // ===========================================================================
  // BEAT 5 (6.00 - 8.00s): ACT 06/07/08 — METALLIC OBSIDIAN PASS & 3D SILK CREST
  // ===========================================================================
  if (t >= 6.0) {
    const localT = t - 6.0; // 0..2.00
    const enter = easeOutExpo(clamp01(localT / 0.52));
    const cardAlpha = clamp01(localT / 0.18);
    const padX = 32;
    const cardTop = 74;
    const cardW = w - padX * 2;
    const cardH = h - 122;

    ctx.save();
    ctx.globalAlpha = cardAlpha;

    // Subtle 3D reveal scale settling smoothly
    const cardScale = 0.92 + 0.08 * enter;
    ctx.translate(cx, h * 0.5);
    ctx.scale(cardScale, cardScale);
    ctx.translate(-cx, -h * 0.5);

    // 1. Brushed Obsidian Metallic Card Body + Diagonal Specular Sheen
    ctx.save();
    const cardBg = ctx.createLinearGradient(padX, cardTop, padX + cardW, cardTop + cardH);
    cardBg.addColorStop(0, 'rgba(13, 20, 38, 0.86)');
    cardBg.addColorStop(0.45, 'rgba(5, 8, 18, 0.92)');
    cardBg.addColorStop(1, 'rgba(11, 18, 34, 0.88)');
    ctx.fillStyle = cardBg;
    ctx.beginPath();
    ctx.roundRect(padX, cardTop, cardW, cardH, 26);
    ctx.fill();

    // Clip inside pass for diagonal moving glass sheen
    ctx.save();
    ctx.clip();
    const sheenP = clamp01((localT - 0.15) / 1.45);
    const sheenX = lerp(padX - 240, padX + cardW + 240, sheenP);
    const sheenGrad = ctx.createLinearGradient(sheenX - 110, cardTop, sheenX + 110, cardTop + 420);
    sheenGrad.addColorStop(0, 'rgba(255, 255, 255, 0)');
    sheenGrad.addColorStop(0.5, 'rgba(255, 255, 255, 0.065)');
    sheenGrad.addColorStop(1, 'rgba(255, 255, 255, 0)');
    ctx.fillStyle = sheenGrad;
    ctx.fillRect(padX, cardTop, cardW, cardH);
    ctx.restore();

    // Outer metallic hairline border with animated rim highlight
    const rimAng = localT * 1.4;
    const rx1 = cx + Math.cos(rimAng) * cardW * 0.65;
    const ry1 = h * 0.5 + Math.sin(rimAng) * cardH * 0.55;
    const rx2 = cx - Math.cos(rimAng) * cardW * 0.65;
    const ry2 = h * 0.5 - Math.sin(rimAng) * cardH * 0.55;
    const borderGrad = ctx.createLinearGradient(rx1, ry1, rx2, ry2);
    borderGrad.addColorStop(0, userPal.secondary);
    borderGrad.addColorStop(0.32, 'rgba(255, 255, 255, 0.14)');
    borderGrad.addColorStop(0.68, 'rgba(255, 255, 255, 0.08)');
    borderGrad.addColorStop(1, userPal.primary);
    ctx.strokeStyle = borderGrad;
    ctx.lineWidth = 1.8;
    ctx.beginPath();
    ctx.roundRect(padX, cardTop, cardW, cardH, 26);
    ctx.stroke();

    // Top emitter laser bar pulsing with 120 BPM
    const barW = 210 + beatPulse * 34;
    const barGrad = ctx.createLinearGradient(cx - barW * 0.5, 0, cx + barW * 0.5, 0);
    barGrad.addColorStop(0, 'rgba(0,0,0,0)');
    barGrad.addColorStop(0.5, userPal.secondary);
    barGrad.addColorStop(1, 'rgba(0,0,0,0)');
    ctx.fillStyle = barGrad;
    ctx.fillRect(cx - barW * 0.5, cardTop, barW, 3);
    ctx.restore();

    // 2. Pre-baked 3D Silk-Woven Role Crest with live breathing + dynamic orbital halo (<0.2ms!)
    const crestCy = 354;
    ctx.save();
    ctx.translate(cx, crestCy);
    const crestScale = (0.78 + 0.22 * enter) * (1 + beatPulse * 0.024);
    ctx.scale(crestScale, crestScale);

    // Dynamic counter-rotating astronomical dashed ring around baked crest
    ctx.save();
    ctx.rotate(-localT * 0.35);
    ctx.strokeStyle = userPal.sec(0.28);
    ctx.lineWidth = 1.3;
    ctx.setLineDash([4, 14]);
    ctx.beginPath();
    ctx.arc(0, 0, 198, 0, Math.PI * 2);
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.restore();

    // Orbiting highlight spark along crest bezel
    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    const orbAng = localT * 1.8 - Math.PI * 0.5;
    drawOpticalStar(ctx, sprites, userPal.accentSprite, Math.cos(orbAng) * 198, Math.sin(orbAng) * 198, 28, 0.9 * cardAlpha);
    ctx.restore();

    // Gentle living float on pre-baked 520x520 high-res silk crest
    const baked = getBakedCrestCanvas(data.roleId, data.keycapMaterial);
    if (baked) {
      ctx.rotate(Math.sin(localT * 1.1) * 0.045);
      const drawSize = 444;
      ctx.drawImage(baked, -drawSize * 0.5, -drawSize * 0.5, drawSize, drawSize);
    } else {
      // Fallback for non-DOM Vitest canvas mock
      drawSilkCrestOnCanvas(ctx, 0, 0, 174, data.roleId, data.keycapMaterial);
    }
    ctx.restore();

    // 3. Identity Typography
    ctx.save();
    ctx.textAlign = 'center';

    const sigText = data.customTitle ? data.customTitle.toUpperCase() : `${data.year} · CPAMP`;
    ctx.fillStyle = 'rgba(203, 213, 225, 0.66)';
    ctx.font = '600 14px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(`— ${sigText} —`, cx, 592);

    const roleGrad = ctx.createLinearGradient(cx - 180, 618, cx + 180, 672);
    roleGrad.addColorStop(0, '#ffffff');
    roleGrad.addColorStop(0.55, '#f8fafc');
    roleGrad.addColorStop(1, userPal.secondary);
    ctx.fillStyle = roleGrad;
    ctx.font = '800 56px system-ui, -apple-system, sans-serif';
    ctx.fillText(data.roleTitle, cx, 662);

    ctx.fillStyle = userPal.secondary;
    ctx.font = '600 15px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(data.roleEnSubtitle, cx, 696);

    ctx.fillStyle = 'rgba(226, 232, 240, 0.84)';
    ctx.font = '400 19px system-ui, -apple-system, sans-serif';
    ctx.fillText(fitEllipsis(ctx, data.roleTagline, cardW - 72), cx, 740);

    if (data.subRoleTitles.length > 0) {
      ctx.fillStyle = 'rgba(148, 163, 184, 0.78)';
      ctx.font = '500 16px system-ui, -apple-system, sans-serif';
      ctx.fillText(data.subRoleTitles.join('  ·  '), cx, 778);
    }

    // Subtle divider hairline
    const divGrad = ctx.createLinearGradient(padX + 32, 0, padX + cardW - 32, 0);
    divGrad.addColorStop(0, 'rgba(255,255,255,0)');
    divGrad.addColorStop(0.5, 'rgba(255,255,255,0.16)');
    divGrad.addColorStop(1, 'rgba(255,255,255,0)');
    ctx.strokeStyle = divGrad;
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(padX + 32, 814);
    ctx.lineTo(padX + cardW - 32, 814);
    ctx.stroke();

    // 4. Staggered 3-Column Metrics Strip
    const statItems: Array<{ label: string; value: string; accent?: string }> = [
      {
        label: data.totalTokensText ? (isZh ? '全年 TOKEN' : 'TOKENS') : isZh ? '活跃天数' : 'ACTIVE DAYS',
        value: data.totalTokensText ?? (isZh ? `${data.activeDays} 天` : `${data.activeDays}d`),
      },
      {
        label: isZh ? '输入缓存复用' : 'CACHE REUSE',
        value: data.cachePctText ?? `${data.distinctModels}`,
        accent: '#34d399',
      },
      {
        label: isZh ? '瞬时并发峰值' : 'PEAK IN-FLIGHT',
        value: isZh ? `${data.peakConcurrency} 路` : `${data.peakConcurrency}×`,
        accent: userPal.secondary,
      },
    ];
    const colW = (cardW - 64) / 3;
    statItems.forEach((item, idx) => {
      const sp = easeOutCubic(clamp01((localT - 0.16 - idx * 0.1) / 0.34));
      const sx = padX + 32 + colW * (idx + 0.5);
      const yOff = (1 - sp) * 14;
      ctx.save();
      ctx.globalAlpha = sp * cardAlpha;
      ctx.fillStyle = 'rgba(148, 163, 184, 0.72)';
      ctx.font = '600 13px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.fillText(item.label, sx, 858 + yOff);
      ctx.fillStyle = item.accent ?? '#ffffff';
      ctx.font = '800 34px system-ui, -apple-system, sans-serif';
      ctx.fillText(item.value, sx, 904 + yOff);
      ctx.restore();
    });

    // 5. Optional Cache Savings Vault / #1 Model Glass Pill
    const badgeP = easeOutCubic(clamp01((localT - 0.36) / 0.36));
    if (badgeP > 0.01) {
      ctx.save();
      ctx.globalAlpha = badgeP * cardAlpha;
      if (data.cacheSavingText && data.pricingText) {
        ctx.fillStyle = 'rgba(16, 185, 129, 0.12)';
        ctx.strokeStyle = 'rgba(52, 211, 153, 0.42)';
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(padX + 34, 944, cardW - 68, 76, 16);
        ctx.fill();
        ctx.stroke();

        ctx.fillStyle = '#34d399';
        ctx.font = '700 26px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(
          isZh ? `缓存省下 -${data.cacheSavingText}` : `Cache saved -${data.cacheSavingText}`,
          cx,
          980
        );
        ctx.fillStyle = 'rgba(203, 213, 225, 0.78)';
        ctx.font = '500 15px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillText(
          isZh ? `公开价估算 ${data.pricingText}` : `Public est. ${data.pricingText}`,
          cx,
          1008
        );
      } else if (data.models.length > 0) {
        const lead = data.models[0];
        ctx.fillStyle = 'rgba(255, 255, 255, 0.05)';
        ctx.strokeStyle = userPal.sec(0.28);
        ctx.lineWidth = 1.2;
        ctx.beginPath();
        ctx.roundRect(padX + 46, 954, cardW - 92, 56, 999);
        ctx.fill();
        ctx.stroke();

        const leadIcon = lead.iconUrl && iconMap ? iconMap.get(lead.iconUrl) : undefined;
        const labelStr = fitEllipsis(ctx, `#1  ${lead.name}  ·  ${lead.sharePct.toFixed(1)}%`, cardW - 150);
        ctx.font = '600 18px system-ui, -apple-system, sans-serif';
        const txtW = ctx.measureText(labelStr).width;
        if (leadIcon && leadIcon.complete && leadIcon.naturalWidth > 0) {
          const totalW = txtW + 30;
          ctx.drawImage(leadIcon, cx - totalW * 0.5, 971, 22, 22);
          ctx.textAlign = 'left';
          ctx.fillStyle = '#f1f5f9';
          ctx.fillText(labelStr, cx - totalW * 0.5 + 30, 989);
        } else {
          ctx.fillStyle = '#f1f5f9';
          ctx.fillText(labelStr, cx, 989);
        }
      }
      ctx.restore();
    }

    // Optional Memory Note
    if (data.memoryNote) {
      ctx.fillStyle = 'rgba(203, 213, 225, 0.78)';
      ctx.font = 'italic 18px system-ui, -apple-system, sans-serif';
      ctx.textAlign = 'center';
      ctx.fillText(fitEllipsis(ctx, `“${data.memoryNote}”`, cardW - 76), cx, 1068);
    }

    // Colophon + Metallic Barcode
    ctx.textAlign = 'left';
    ctx.fillStyle = 'rgba(148, 163, 184, 0.68)';
    ctx.font = '500 14px ui-monospace, SFMono-Regular, Menlo, monospace';
    ctx.fillText(`cpamp · ${data.year} annual obsidian pass`, padX + 34, cardTop + cardH - 34);
    drawMicroBarcode(ctx, padX + cardW - 188, cardTop + cardH - 52, 154, 22, userPal.secondary);

    ctx.restore();
    ctx.restore();
  }

  // Seamless Anamorphic Optical Flash bridging every act boundary (1.50 / 3.00 / 4.50 / 6.00s)
  if (warp > 0.04) {
    drawAnamorphicFlash(
      ctx,
      w,
      h * 0.48,
      warp * 0.92,
      t >= 5.7 ? userPal.glow(0.85) : 'rgba(56, 189, 248, 0.85)'
    );
  }

  // Global Cinema HUD (Header Timecode + Segmented Progress Bar)
  paintCinemaHUD(ctx, w, h, t, data.year, userPal.secondary);
}

/**
 * Records an 8-second real-time 60fps 120 BPM Highlight Reel (video + Web Audio soundtrack)
 * locally in the browser using Canvas.captureStream(60) + MediaRecorder.
 */
export async function recordHighlightReelVideo(params: {
  model: AfterEnterModel;
  opts: PublicShareOptions;
  previewCanvas?: HTMLCanvasElement | null;
  iconMap?: Map<string, HTMLImageElement>;
  mutePlayback?: boolean;
  signal?: AbortSignal;
  onProgress?: (progress01: number) => void;
}): Promise<RecordedReelResult> {
  const {
    model,
    opts,
    previewCanvas,
    iconMap,
    mutePlayback = false,
    signal,
    onProgress,
  } = params;
  const codec = pickReelCodec();
  if (!codec) {
    throw new Error('reel_unsupported');
  }

  const canvas = previewCanvas ?? document.createElement('canvas');
  canvas.width = REEL_WIDTH;
  canvas.height = REEL_HEIGHT;
  const ctx = canvas.getContext('2d');
  if (!ctx) {
    throw new Error('reel_canvas_unavailable');
  }

  // Pre-warm sprite bank & silk crest cache before frame 0 so recording has zero cold-frame stutter
  getSpriteBank();
  const prep = getPreparedReelData(model, opts);
  getBakedCrestCanvas(prep.data.roleId, prep.data.keycapMaterial);

  // Paint frame 0 before capturing stream so first frame is never blank
  renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, 0, model, opts, iconMap);

  const captureFn = (canvas as HTMLCanvasElement & {
    captureStream?: (fps?: number) => MediaStream;
  }).captureStream;
  if (typeof captureFn !== 'function') {
    throw new Error('reel_unsupported');
  }

  const videoStream = captureFn.call(canvas, 60);
  const combinedTracks: MediaStreamTrack[] = [...videoStream.getVideoTracks()];

  // Pre-render the shared 8s studio master offline and lock canvas capture to the audio clock
  let audioCtx: AudioContext | null = null;
  let audioStart = 0;
  let hasAudio = false;
  try {
    const AudioCtor =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (AudioCtor) {
      audioCtx = new AudioCtor();
      if (audioCtx.state === 'suspended') {
        await audioCtx.resume().catch(() => {});
      }
      const pcm =
        typeof OfflineAudioContext === 'undefined'
          ? null
          : await renderHighlightReelBuffer(audioCtx.sampleRate, model.signatureSlots, 'full');
      if (signal?.aborted) {
        combinedTracks.forEach((tr) => tr.stop());
        void audioCtx.close().catch(() => {});
        throw new Error('reel_aborted');
      }
      const streamDest = audioCtx.createMediaStreamDestination();
      const splitter = audioCtx.createGain();
      splitter.gain.value = 1;
      splitter.connect(streamDest);
      if (!mutePlayback) {
        splitter.connect(audioCtx.destination);
      }
      const tracks = streamDest.stream.getAudioTracks();
      if (!tracks.length) throw new Error('reel_audio_unavailable');
      audioStart = audioCtx.currentTime + 0.04;
      if (pcm) {
        const src = audioCtx.createBufferSource();
        src.buffer = pcm;
        src.connect(splitter);
        src.start(audioStart);
      } else {
        scheduleHighlightReelScore(audioCtx, splitter, model.signatureSlots, 0.04);
      }
      combinedTracks.push(...tracks);
      hasAudio = true;
    }
  } catch (err) {
    if (err instanceof Error && err.message === 'reel_aborted') throw err;
    const failed = audioCtx;
    audioCtx = null;
    if (failed) void failed.close().catch(() => {});
    hasAudio = false;
  }

  const combinedStream = new MediaStream(combinedTracks);
  const recorderOptions: MediaRecorderOptions = {
    videoBitsPerSecond: 6_500_000,
    ...(codec.mimeType ? { mimeType: codec.mimeType } : {}),
  };

  let recorder: MediaRecorder;
  try {
    recorder = new MediaRecorder(combinedStream, recorderOptions);
  } catch {
    recorder = new MediaRecorder(combinedStream);
  }

  const chunks: BlobPart[] = [];
  recorder.ondataavailable = (ev) => {
    if (ev.data && ev.data.size > 0) {
      chunks.push(ev.data);
    }
  };

  return await new Promise<RecordedReelResult>((resolve, reject) => {
    let rafId = 0;
    let finished = false;
    const startMs = performance.now();

    const cleanup = () => {
      if (rafId) {
        window.cancelAnimationFrame(rafId);
        rafId = 0;
      }
      combinedTracks.forEach((tr) => tr.stop());
      if (audioCtx) {
        const c = audioCtx;
        audioCtx = null;
        void c.close().catch(() => {});
      }
    };

    const onAbort = () => {
      if (finished) return;
      finished = true;
      try {
        if (recorder.state !== 'inactive') recorder.stop();
      } catch {
        // ignore
      }
      cleanup();
      reject(new Error('reel_aborted'));
    };

    if (signal) {
      if (signal.aborted) {
        onAbort();
        return;
      }
      signal.addEventListener('abort', onAbort, { once: true });
    }

    recorder.onerror = () => {
      if (finished) return;
      finished = true;
      signal?.removeEventListener('abort', onAbort);
      cleanup();
      reject(new Error('reel_record_failed'));
    };

    recorder.onstop = () => {
      if (finished) return;
      finished = true;
      signal?.removeEventListener('abort', onAbort);
      const elapsedMs = Math.round(performance.now() - startMs);
      const finalMime = recorder.mimeType || codec.mimeType || 'video/webm';
      const finalExt: 'mp4' | 'webm' = finalMime.includes('mp4') ? 'mp4' : 'webm';
      cleanup();
      onProgress?.(1);
      resolve({
        blob: new Blob(chunks, { type: finalMime }),
        mimeType: finalMime,
        extension: finalExt,
        durationMs: elapsedMs,
        hasAudio,
      });
    };

    recorder.start(250);

    const tick = (now: number) => {
      if (finished) return;
      const elapsedSec = audioCtx ? audioCtx.currentTime - audioStart : Math.max(0, (now - startMs) / 1000);
      const clamped = Math.max(0, Math.min(REEL_DURATION_SEC, elapsedSec));
      renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, clamped, model, opts, iconMap);
      onProgress?.(clamped / REEL_DURATION_SEC);

      if (elapsedSec >= REEL_DURATION_SEC) {
        try {
          if (recorder.state !== 'inactive') recorder.stop();
        } catch {
          onAbort();
        }
        return;
      }
      rafId = window.requestAnimationFrame(tick);
    };

    rafId = window.requestAnimationFrame(tick);
  });
}

export function triggerBlobDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 4000);
}
