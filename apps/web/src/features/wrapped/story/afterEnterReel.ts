import { formatCompactTokens } from '../model/scenes';
import { scheduleHighlightReelScore } from './afterEnterScore';
import { projectPublicShare, type ProjectedShareData, type PublicShareOptions } from './afterEnterExport';
import type { AfterEnterModel } from './storyModel';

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

function clamp01(v: number): number {
  return Math.max(0, Math.min(1, v));
}

function easeOutCubic(t: number): number {
  const c = clamp01(t);
  return 1 - Math.pow(1 - c, 3);
}

function easeOutQuart(t: number): number {
  const c = clamp01(t);
  return 1 - Math.pow(1 - c, 4);
}

function drawKeycapCardHero(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  w: number,
  h: number,
  data: ProjectedShareData,
  model: AfterEnterModel,
  pressAmt: number,
  shimmerPhase: number
): void {
  const accent =
    data.keycapMaterial === 'amber'
      ? '#fbbf24'
      : data.keycapMaterial === 'prism'
        ? '#a78bfa'
        : data.accentHex;
  const shellStart =
    data.keycapMaterial === 'amber'
      ? '#92400e'
      : data.keycapMaterial === 'prism'
        ? '#1d4ed8'
        : '#1e293b';
  const shellEnd =
    data.keycapMaterial === 'amber'
      ? '#451a03'
      : data.keycapMaterial === 'prism'
        ? '#312e81'
        : '#090f1c';

  ctx.save();
  ctx.translate(cx, cy + pressAmt * 18);

  // Under-keycap volumetric aura
  const auraR = w * (0.68 + pressAmt * 0.42);
  const aura = ctx.createRadialGradient(0, 0, 12, 0, 0, auraR);
  aura.addColorStop(0, `${accent}${pressAmt > 0.3 ? 'aa' : '55'}`);
  aura.addColorStop(1, 'transparent');
  ctx.fillStyle = aura;
  ctx.beginPath();
  ctx.arc(0, 0, auraR, 0, Math.PI * 2);
  ctx.fill();

  // Housing drop shadow
  ctx.fillStyle = 'rgba(2, 6, 23, 0.85)';
  ctx.beginPath();
  ctx.roundRect(-w / 2, -h / 2 + 22 - pressAmt * 10, w, h, 36);
  ctx.fill();

  // Outer sculpted shell
  const grad = ctx.createLinearGradient(-w / 2, -h / 2, w / 2, h / 2);
  grad.addColorStop(0, shellStart);
  grad.addColorStop(1, shellEnd);
  ctx.fillStyle = grad;
  ctx.strokeStyle = `${accent}dd`;
  ctx.lineWidth = 3;
  ctx.beginPath();
  ctx.roundRect(-w / 2, -h / 2, w, h, 32);
  ctx.fill();
  ctx.stroke();

  // Inner luminous chamber
  const inset = 22;
  ctx.save();
  ctx.beginPath();
  ctx.roundRect(-w / 2 + inset, -h / 2 + inset - 6, w - inset * 2, h - inset * 2 - 8, 22);
  ctx.clip();

  const innerGrad = ctx.createLinearGradient(-w / 2, -h / 2, w / 2, h / 2);
  innerGrad.addColorStop(0, 'rgba(255,255,255,0.22)');
  innerGrad.addColorStop(0.5, 'rgba(255,255,255,0.04)');
  innerGrad.addColorStop(1, `${accent}44`);
  ctx.fillStyle = innerGrad;
  ctx.fillRect(-w / 2, -h / 2, w, h);

  // Embedded miniature fiber strands
  const strandCount = Math.min(18, Math.max(8, model.peakConcurrency));
  for (let i = 0; i < strandCount; i += 1) {
    const t = i / Math.max(1, strandCount - 1);
    const sx = (t - 0.5) * (w - 84);
    ctx.strokeStyle = i % 2 === 0 ? 'rgba(248,250,252,0.42)' : `${accent}99`;
    ctx.lineWidth = 1.6;
    ctx.beginPath();
    ctx.moveTo(sx, h * 0.42);
    ctx.quadraticCurveTo(sx * 0.25, 0, sx * 0.6, -h * 0.42);
    ctx.stroke();
  }

  // Sweeping studio specular glint
  const glintX = (shimmerPhase - 0.5) * w * 1.6;
  const glint = ctx.createLinearGradient(glintX - 90, -h / 2, glintX + 90, h / 2);
  glint.addColorStop(0, 'rgba(255,255,255,0)');
  glint.addColorStop(0.5, 'rgba(255,255,255,0.26)');
  glint.addColorStop(1, 'rgba(255,255,255,0)');
  ctx.fillStyle = glint;
  ctx.fillRect(-w / 2, -h / 2, w, h);
  ctx.restore();

  // Active-day skirt notches
  const notches = Math.min(12, Math.max(5, Math.ceil(data.activeDays / 5)));
  ctx.fillStyle = `${accent}dd`;
  for (let i = 0; i < notches; i += 1) {
    const nx = ((i / Math.max(1, notches - 1)) - 0.5) * (w - 110);
    ctx.fillRect(nx - 2.5, h / 2 - 20, 5, 11);
  }

  // Luminous ↵ glyph
  ctx.fillStyle = '#ffffff';
  ctx.shadowColor = accent;
  ctx.shadowBlur = 22;
  ctx.font = `700 ${Math.round(h * 0.36)}px ui-monospace, SFMono-Regular, monospace`;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.fillText('↵', 0, -4);
  ctx.shadowBlur = 0;

  ctx.restore();
}

/**
 * Renders a single deterministic frame of the 8-second 120 BPM Highlight Reel.
 * Pure Canvas2D so it works both for live preview and MediaRecorder capture
 * without depending on WebGL readPixels or GPU stalls.
 */
export function renderHighlightReelFrame(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  tSec: number,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  const t = Math.max(0, Math.min(REEL_DURATION_SEC, tSec));
  const data = projectPublicShare(model, opts);
  const accent =
    data.keycapMaterial === 'amber'
      ? '#fbbf24'
      : data.keycapMaterial === 'prism'
        ? '#a78bfa'
        : data.accentHex;

  // Base cinema backdrop with smooth mood transitions
  const bg = ctx.createRadialGradient(w * 0.5, h * 0.44, 24, w * 0.5, h * 0.5, h * 0.78);
  if (t < 1.5) {
    bg.addColorStop(0, '#0f203d');
    bg.addColorStop(1, '#040812');
  } else if (t < 3.5) {
    bg.addColorStop(0, '#13254a');
    bg.addColorStop(1, '#050a16');
  } else if (t < 5.05) {
    bg.addColorStop(0, '#1c103b');
    bg.addColorStop(1, '#04030c');
  } else if (t < 6.45) {
    bg.addColorStop(0, '#2a164f');
    bg.addColorStop(1, '#050611');
  } else {
    bg.addColorStop(0, '#122240');
    bg.addColorStop(1, '#040812');
  }
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, w, h);

  // Subtle ambient starfield
  ctx.fillStyle = 'rgba(186, 230, 253, 0.45)';
  for (let i = 0; i < 42; i += 1) {
    const sx = ((Math.sin(i * 19.31) * 0.5 + 0.5) * w + t * 8) % w;
    const sy = ((Math.cos(i * 43.17) * 0.5 + 0.5) * h + t * (i % 3 === 0 ? 12 : 4)) % h;
    const r = i % 5 === 0 ? 2 : 1.1;
    ctx.fillRect(sx, sy, r, r);
  }

  // Top frame header (always clean & balanced)
  ctx.fillStyle = 'rgba(203, 213, 225, 0.65)';
  ctx.font = '600 18px ui-monospace, SFMono-Regular, monospace';
  ctx.textAlign = 'left';
  ctx.textBaseline = 'alphabetic';
  ctx.fillText('AFTER ENTER', 48, 66);
  ctx.textAlign = 'right';
  ctx.fillText(`${data.year}`, w - 48, 66);

  // --- BEAT 1 (0.00 - 1.50s): Enter Keycap Press + Glass Shard Shatter ---
  if (t < 1.5) {
    const pressProgress = clamp01((t - 0.18) / 0.82);
    const pressEase = easeOutCubic(pressProgress);
    const zoom = 1 + easeOutQuart(clamp01((t - 0.72) / 0.78)) * 0.55;
    const fadeOut = 1 - clamp01((t - 1.2) / 0.3);

    ctx.save();
    ctx.globalAlpha = fadeOut;
    ctx.translate(w / 2, h * 0.48);
    ctx.scale(zoom, zoom);
    ctx.translate(-w / 2, -h * 0.48);

    // Expanding warm-white ring wave
    if (pressProgress > 0.05) {
      ctx.strokeStyle = `rgba(186, 230, 253, ${(1 - pressProgress) * 0.75})`;
      ctx.lineWidth = 3;
      ctx.beginPath();
      ctx.arc(w / 2, h * 0.48, 120 + pressEase * 320, 0, Math.PI * 2);
      ctx.stroke();

      // Radial glass shatter shards
      for (let i = 0; i < 24; i += 1) {
        const ang = (i / 24) * Math.PI * 2;
        const dist = 120 + pressEase * (160 + (i % 4) * 75);
        const sx = w / 2 + Math.cos(ang) * dist;
        const sy = h * 0.48 + Math.sin(ang) * dist * 0.78;
        ctx.save();
        ctx.translate(sx, sy);
        ctx.rotate(ang + pressEase * 2.2);
        ctx.fillStyle = i % 2 === 0 ? 'rgba(186, 230, 253, 0.78)' : `${accent}cc`;
        ctx.fillRect(-10, -4, 20, 8);
        ctx.restore();
      }
    }

    drawKeycapCardHero(ctx, w / 2, h * 0.48, 430, 248, data, model, pressEase, t * 0.6);

    ctx.textAlign = 'center';
    ctx.fillStyle = '#f8fafc';
    ctx.font = '700 44px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText('回车之后', w / 2, h * 0.72);
    ctx.fillStyle = 'rgba(203, 213, 225, 0.78)';
    ctx.font = '500 20px ui-monospace, SFMono-Regular, monospace';
    ctx.fillText(`${data.year} · YOUR YEAR IN AI`, w / 2, h * 0.765);
    ctx.restore();
  }
  // --- BEAT 2 (1.50 - 3.50s): Fly Through Luminous Active-Day City ---
  else if (t < 3.5) {
    const p = clamp01((t - 1.5) / 2.0);
    const beatPulse = 1 + Math.max(0, Math.sin(t * Math.PI * 4)) * 0.08;
    const towers = model.cityTowers;
    const count = Math.max(12, Math.min(54, towers.length || 24));
    const horizonY = h * 0.74;
    const spanW = w * 0.84;
    const startX = (w - spanW) / 2;
    const barW = Math.max(6, Math.min(18, spanW / count - 3));

    ctx.save();
    ctx.globalAlpha = clamp01(p * 4) * (1 - clamp01((p - 0.86) / 0.14));

    // Luminous horizon line
    const hGlow = ctx.createLinearGradient(0, horizonY - 140, 0, horizonY + 80);
    hGlow.addColorStop(0, 'transparent');
    hGlow.addColorStop(0.65, `${accent}33`);
    hGlow.addColorStop(1, 'transparent');
    ctx.fillStyle = hGlow;
    ctx.fillRect(0, horizonY - 140, w, 220);

    for (let i = 0; i < count; i += 1) {
      const tw = towers[Math.floor((i / count) * Math.max(1, towers.length))];
      const x = startX + (count === 1 ? spanW / 2 : (i / (count - 1)) * spanW);
      const rise = easeOutCubic(clamp01((p * 1.4 - (i / count) * 0.35)));
      const colH = (tw?.heightNorm ?? 0.5) * 420 * rise * beatPulse;
      const col = tw?.colorHex ?? '#38bdf8';

      ctx.fillStyle = col;
      ctx.globalAlpha = (tw?.isPeak ? 0.96 : 0.7) * clamp01(p * 4);
      ctx.beginPath();
      ctx.roundRect(x - barW / 2, horizonY - colH, barW, colH, 3);
      ctx.fill();

      // Subtle mirror reflection below horizon
      ctx.globalAlpha = 0.16;
      ctx.fillRect(x - barW / 2, horizonY + 4, barW, colH * 0.28);
    }

    ctx.globalAlpha = clamp01((p - 0.08) * 3.5);
    ctx.textAlign = 'center';
    if (opts.includeTokens) {
      ctx.fillStyle = '#f8fafc';
      ctx.font = '800 92px ui-monospace, "PingFang SC", sans-serif';
      ctx.fillText(formatCompactTokens(model.totalTokens, opts.language), w / 2, h * 0.28);
      ctx.fillStyle = 'rgba(203, 213, 225, 0.85)';
      ctx.font = '500 24px "PingFang SC", system-ui, sans-serif';
      ctx.fillText(`${data.activeDays} 个活跃日  ·  ${data.distinctModels} 种模型`, w / 2, h * 0.335);
    } else {
      ctx.fillStyle = '#f8fafc';
      ctx.font = '700 62px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
      ctx.fillText('点亮的城市', w / 2, h * 0.28);
      ctx.fillStyle = 'rgba(203, 213, 225, 0.8)';
      ctx.font = '500 22px ui-monospace, SFMono-Regular, monospace';
      ctx.fillText(`${data.year} · LIGHTS AFTER ENTER`, w / 2, h * 0.33);
    }
    ctx.restore();
  }
  // --- BEAT 3 (3.50 - 6.35s): Fiber Tunnel -> 0.45s Breath -> FULL-FREQ DROP FLOWER ---
  else if (t < 6.35) {
    const cx = w / 2;
    const cy = h * 0.48;
    const tracks = model.burstTracks;
    const count = Math.min(56, Math.max(24, tracks.length || model.peakConcurrency || 28));

    if (t < 4.6) {
      // Accelerating hyperspace fibers
      const p = clamp01((t - 3.5) / 1.1);
      for (let i = 0; i < count; i += 1) {
        const tr = tracks[i % Math.max(1, tracks.length)];
        const ang = (i / count) * Math.PI * 2 + p * 0.4;
        const speed = 1 + (i % 5) * 0.25;
        const r0 = 26 + ((p * speed * 1.4 + i * 0.13) % 1) * 320;
        const r1 = r0 + 80 + p * 160;
        ctx.strokeStyle = tr?.colorHex ?? '#22d3ee';
        ctx.globalAlpha = tr?.activeAtPeak ? 0.92 : 0.45;
        ctx.lineWidth = tr?.activeAtPeak ? 3 : 1.5;
        ctx.beginPath();
        ctx.moveTo(cx + Math.cos(ang) * r0, cy + Math.sin(ang) * r0);
        ctx.lineTo(cx + Math.cos(ang) * r1, cy + Math.sin(ang) * r1);
        ctx.stroke();
      }
      ctx.globalAlpha = 1;
    } else if (t < 5.05) {
      // 0.45s dramatic silence breath — converging tension dot
      const bp = clamp01((t - 4.6) / 0.45);
      const r = 110 * (1 - bp * 0.85);
      ctx.strokeStyle = `rgba(251, 191, 36, ${0.4 + bp * 0.6})`;
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.arc(cx, cy, r, 0, Math.PI * 2);
      ctx.stroke();

      ctx.fillStyle = '#ffffff';
      ctx.shadowColor = '#fbbf24';
      ctx.shadowBlur = 24;
      ctx.beginPath();
      ctx.arc(cx, cy, 4 + bp * 5, 0, Math.PI * 2);
      ctx.fill();
      ctx.shadowBlur = 0;
    } else {
      // FULL-FREQUENCY DROP — Explosive 3D-style Light Flower!
      const dp = clamp01((t - 5.05) / 1.3);
      const bloom = easeOutQuart(clamp01((t - 5.05) / 0.52));
      const flash = 1 - clamp01((t - 5.05) / 0.24);

      if (flash > 0) {
        ctx.fillStyle = `rgba(255, 255, 255, ${flash * 0.28})`;
        ctx.fillRect(0, 0, w, h);
      }

      for (let i = 0; i < count; i += 1) {
        const tr = tracks[i % Math.max(1, tracks.length)];
        const ang = (i / count) * Math.PI * 2 + dp * 0.18;
        const maxLen = tr?.activeAtPeak ? 320 + (i % 5) * 34 : 210 + (i % 4) * 28;
        const r0 = 42 * bloom;
        const r1 = r0 + maxLen * bloom;
        ctx.strokeStyle = tr?.activeAtPeak ? '#fbbf24' : tr?.colorHex ?? '#38bdf8';
        ctx.globalAlpha = tr?.activeAtPeak ? 0.92 : 0.48;
        ctx.lineWidth = tr?.activeAtPeak ? 3.2 : 1.6;
        ctx.beginPath();
        ctx.moveTo(cx + Math.cos(ang) * r0, cy + Math.sin(ang) * r0);
        ctx.lineTo(cx + Math.cos(ang) * r1, cy + Math.sin(ang) * r1);
        ctx.stroke();

        // Luminous tip photon
        ctx.fillStyle = '#ffffff';
        ctx.beginPath();
        ctx.arc(cx + Math.cos(ang) * r1, cy + Math.sin(ang) * r1, tr?.activeAtPeak ? 4 : 2.2, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.globalAlpha = 1;

      // Monumental peak concurrency number breaking through
      ctx.save();
      const numScale = 1.35 - bloom * 0.35;
      ctx.translate(cx, cy);
      ctx.scale(numScale, numScale);
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';
      ctx.fillStyle = '#ffffff';
      ctx.shadowColor = 'rgba(56, 189, 248, 0.8)';
      ctx.shadowBlur = 32;
      ctx.font = '800 164px ui-monospace, SFMono-Regular, monospace';
      ctx.fillText(
        data.peakConcurrency > 1 ? String(data.peakConcurrency) : '↵',
        0,
        0
      );
      ctx.shadowBlur = 0;
      ctx.restore();

      ctx.textAlign = 'center';
      ctx.fillStyle = 'rgba(248, 250, 252, 0.9)';
      ctx.font = '500 22px "PingFang SC", system-ui, sans-serif';
      ctx.fillText(
        data.peakConcurrency > 1
          ? `${data.peakConcurrency} 条请求同时在途`
          : '属于你的这一年',
        cx,
        h * 0.78
      );
    }
  }
  // --- BEAT 4 (6.35 - 8.00s): Resolve into Collectible Keycap + Role Identity ---
  else {
    const p = clamp01((t - 6.35) / 1.65);
    const settle = easeOutQuart(clamp01(p * 1.45));

    ctx.save();
    ctx.globalAlpha = settle;

    // Subtle aerial ↵ constellation ring behind keycap
    ctx.strokeStyle = `${accent}55`;
    ctx.lineWidth = 2;
    ctx.beginPath();
    ctx.arc(w / 2, h * 0.42, 240 + (1 - settle) * 60, 0, Math.PI * 2);
    ctx.stroke();

    drawKeycapCardHero(
      ctx,
      w / 2,
      h * 0.41,
      460 * (0.9 + settle * 0.1),
      268 * (0.9 + settle * 0.1),
      data,
      model,
      0,
      p
    );

    ctx.textAlign = 'center';
    ctx.fillStyle = '#f8fafc';
    ctx.font = '700 62px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(data.roleTitle, w / 2, h * 0.67);

    ctx.fillStyle = accent;
    ctx.font = '600 20px ui-monospace, SFMono-Regular, monospace';
    ctx.fillText(data.roleEnSubtitle, w / 2, h * 0.712);

    ctx.fillStyle = 'rgba(226, 232, 240, 0.88)';
    ctx.font = '400 22px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(data.roleTagline, w / 2, h * 0.765);

    if (data.customTitle) {
      ctx.fillStyle = '#fde68a';
      ctx.font = '500 22px "PingFang SC", system-ui, sans-serif';
      ctx.fillText(`《${data.customTitle}》`, w / 2, h * 0.815);
    } else if (data.publicMetricLine) {
      ctx.fillStyle = 'rgba(148, 163, 184, 0.92)';
      ctx.font = '500 20px ui-monospace, SFMono-Regular, monospace';
      ctx.fillText(data.publicMetricLine, w / 2, h * 0.815);
    }

    ctx.fillStyle = 'rgba(148, 163, 184, 0.58)';
    ctx.font = '500 18px ui-monospace, SFMono-Regular, monospace';
    ctx.fillText(`CPAMP  /  ${data.year}  ↵`, w / 2, h - 56);
    ctx.restore();
  }

  // Bottom ultra-thin timecode bar
  ctx.fillStyle = 'rgba(255, 255, 255, 0.14)';
  ctx.fillRect(48, h - 28, w - 96, 3);
  ctx.fillStyle = accent;
  ctx.fillRect(48, h - 28, (w - 96) * (t / REEL_DURATION_SEC), 3);
}

/**
 * Records a real-time 8-second 120 BPM Highlight Reel video with synchronized
 * Web Audio score via MediaRecorder. Supports live preview on an optional canvas
 * and clean cancellation via AbortSignal.
 */
export async function recordHighlightReelVideo(params: {
  model: AfterEnterModel;
  opts: PublicShareOptions;
  previewCanvas?: HTMLCanvasElement | null;
  mutePlayback?: boolean;
  signal?: AbortSignal;
  onProgress?: (progress01: number) => void;
}): Promise<RecordedReelResult> {
  const { model, opts, previewCanvas, mutePlayback = false, signal, onProgress } = params;
  const codec = pickReelCodec();
  if (!codec || typeof HTMLCanvasElement.prototype.captureStream !== 'function') {
    throw new Error('reel_not_supported');
  }

  const canvas = previewCanvas ?? document.createElement('canvas');
  canvas.width = REEL_WIDTH;
  canvas.height = REEL_HEIGHT;
  const ctx = canvas.getContext('2d');
  if (!ctx) {
    throw new Error('canvas_context_unavailable');
  }

  // Render initial frame before starting MediaRecorder
  renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, 0, model, opts);

  const videoStream = canvas.captureStream(30);
  const combinedTracks: MediaStreamTrack[] = [...videoStream.getVideoTracks()];

  // Attach synchronized 8s 120 BPM Web Audio track if AudioContext is available
  let audioCtx: AudioContext | null = null;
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
      const streamDest = audioCtx.createMediaStreamDestination();
      const splitter = audioCtx.createGain();
      splitter.gain.value = 1;
      splitter.connect(streamDest);
      if (!mutePlayback) {
        splitter.connect(audioCtx.destination);
      }
      scheduleHighlightReelScore(audioCtx, splitter, model.signatureSlots, 0.04);
      const audioTracks = streamDest.stream.getAudioTracks();
      if (audioTracks.length > 0) {
        combinedTracks.push(...audioTracks);
        hasAudio = true;
      }
    }
  } catch {
    // Gracefully continue with video-only stream if audio capture is unavailable
    hasAudio = false;
  }

  const combinedStream = new MediaStream(combinedTracks);
  const recorderOptions: MediaRecorderOptions = {
    videoBitsPerSecond: 3_600_000,
    ...(codec.mimeType ? { mimeType: codec.mimeType } : {}),
  };

  let recorder: MediaRecorder;
  try {
    recorder = new MediaRecorder(combinedStream, recorderOptions);
  } catch {
    // Fallback without explicit mimeType if codec+audio combo was rejected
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
      const elapsedSec = (now - startMs) / 1000;
      const clamped = Math.min(REEL_DURATION_SEC, elapsedSec);
      renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, clamped, model, opts);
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
  document.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 4000);
}
