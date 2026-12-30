import type { AfterEnterModel, AfterEnterSceneId, KeycapMaterialId } from './storyModel';
import { formatCompactTokens } from '../model/scenes';

export type ExportArtifactKind = 'keycap_card' | 'receipt' | 'concert_poster' | 'scene_snapshot';

export interface PublicShareOptions {
  /** True = public allowlist mode (no raw dates/models/costs unless individually opted in) */
  includeTokens: boolean;
  includeModels: boolean;
  includeDates: boolean;
  includePricing: boolean;
  includeMemoryNote: boolean;
  customTitle: string;
  memoryNote: string;
  keycapMaterial: KeycapMaterialId;
  roleTitle: string;
  roleTagline: string;
  subRoleTitles: string[];
  receiptDept: string;
  receiptPunchline: string;
  language: string;
}

export interface ProjectedShareData {
  year: number;
  roleTitle: string;
  roleEnSubtitle: string;
  roleTagline: string;
  accentHex: string;
  secondaryHex: string;
  subRoleTitles: string[];
  customTitle: string;
  keycapMaterial: KeycapMaterialId;
  publicMetricLine: string | null;
  models: Array<{ name: string; sharePct: number }>;
  specialDateText: string | null;
  memoryNote: string | null;
  pricingText: string | null;
  cachePctText: string | null;
  peakConcurrency: number;
  activeDays: number;
  distinctModels: number;
  receiptDept: string;
  receiptPunchline: string;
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

  return {
    year: model.year,
    roleTitle: opts.roleTitle,
    roleEnSubtitle: model.primaryRole.enSubtitle,
    roleTagline: opts.roleTagline,
    accentHex: model.primaryRole.accentHex,
    secondaryHex: model.primaryRole.secondaryHex,
    subRoleTitles: opts.subRoleTitles.slice(0, 2),
    customTitle: opts.customTitle.trim().slice(0, 24),
    keycapMaterial: opts.keycapMaterial,
    publicMetricLine: opts.includeTokens
      ? isZh
        ? `${model.activeDays} 个活跃日 · ${tokensText} Token`
        : `${model.activeDays} active days · ${tokensText} tokens`
      : null,
    models: opts.includeModels
      ? model.models.slice(0, 3).map((m) => ({ name: m.name, sharePct: m.share_pct }))
      : [],
    specialDateText:
      opts.includeDates && model.peakDayDate
        ? model.peakDayDate
        : null,
    memoryNote: opts.includeMemoryNote && opts.memoryNote.trim() ? opts.memoryNote.trim().slice(0, 80) : null,
    pricingText:
      opts.includePricing && model.pricingAvailable && model.estimatedCostUsd !== null
        ? `$${Math.round(model.estimatedCostUsd).toLocaleString('en-US')}`
        : null,
    cachePctText:
      opts.includeTokens && model.cacheHitRatio > 0
        ? `${(model.cacheHitRatio * 100).toFixed(1)}%`
        : null,
    peakConcurrency: model.peakConcurrency,
    activeDays: model.activeDays,
    distinctModels: model.distinctModels,
    receiptDept: opts.receiptDept,
    receiptPunchline: opts.receiptPunchline,
  };
}

function sampleReturnGlyphPoint(t: number, jitterSeed: number): [number, number] {
  const jx = Math.sin(jitterSeed * 12.9898) * 0.5 * 1.15;
  const jz = Math.cos(jitterSeed * 78.233) * 0.5 * 1.15;
  if (t < 0.44) {
    const u = t / 0.44;
    return [4.1 + jx * 0.85, -4.4 + u * 6.8 + jz * 0.4];
  }
  if (t < 0.84) {
    const u = (t - 0.44) / 0.4;
    return [4.1 - u * 8.6 + jx * 0.4, 2.4 + jz * 0.85];
  }
  const u = (t - 0.84) / 0.16;
  const wing = jitterSeed % 2 === 0 ? -1 : 1;
  return [-4.5 + u * 2.1 + jx * 0.3, 2.4 + wing * (0.4 + u * 1.7) + jz * 0.3];
}

function drawKeycapIllustration(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  w: number,
  h: number,
  data: ProjectedShareData,
  model: AfterEnterModel
): void {
  ctx.save();

  const accent =
    data.keycapMaterial === 'amber'
      ? '#fbbf24'
      : data.keycapMaterial === 'prism'
        ? '#a78bfa'
        : data.accentHex;

  // Ambient halo behind collectible keycap
  const halo = ctx.createRadialGradient(cx, cy, w * 0.08, cx, cy, w * 0.92);
  halo.addColorStop(0, `${accent}55`);
  halo.addColorStop(0.55, `${data.secondaryHex}22`);
  halo.addColorStop(1, 'transparent');
  ctx.fillStyle = halo;
  ctx.beginPath();
  ctx.arc(cx, cy, w * 0.92, 0, Math.PI * 2);
  ctx.fill();

  // Isometric extruded base
  ctx.fillStyle = '#040812';
  ctx.beginPath();
  ctx.roundRect(cx - w / 2 - 12, cy - h / 2 + 46, w + 24, h + 12, 48);
  ctx.fill();

  // Side bevel housing
  const sideGrad = ctx.createLinearGradient(cx - w / 2, cy - h / 2, cx + w / 2, cy + h / 2 + 42);
  if (data.keycapMaterial === 'amber') {
    sideGrad.addColorStop(0, '#92400e');
    sideGrad.addColorStop(1, '#451a03');
  } else if (data.keycapMaterial === 'prism') {
    sideGrad.addColorStop(0, '#312e81');
    sideGrad.addColorStop(0.5, '#0e7490');
    sideGrad.addColorStop(1, '#4c1d95');
  } else {
    sideGrad.addColorStop(0, '#334155');
    sideGrad.addColorStop(1, '#0f172a');
  }
  ctx.fillStyle = sideGrad;
  ctx.strokeStyle = `${accent}aa`;
  ctx.lineWidth = 3;
  ctx.beginPath();
  ctx.roundRect(cx - w / 2, cy - h / 2 + 20, w, h, 42);
  ctx.fill();
  ctx.stroke();

  // Top translucent resin face
  const topGrad = ctx.createLinearGradient(cx - w / 2, cy - h / 2 - 16, cx + w / 2, cy + h / 2 - 16);
  if (data.keycapMaterial === 'amber') {
    topGrad.addColorStop(0, 'rgba(251, 191, 36, 0.42)');
    topGrad.addColorStop(0.5, 'rgba(180, 83, 9, 0.34)');
    topGrad.addColorStop(1, 'rgba(30, 20, 10, 0.9)');
  } else if (data.keycapMaterial === 'prism') {
    topGrad.addColorStop(0, 'rgba(56, 189, 248, 0.42)');
    topGrad.addColorStop(0.45, 'rgba(167, 139, 250, 0.36)');
    topGrad.addColorStop(1, 'rgba(15, 23, 42, 0.88)');
  } else {
    topGrad.addColorStop(0, 'rgba(148, 163, 184, 0.32)');
    topGrad.addColorStop(0.5, 'rgba(30, 41, 59, 0.72)');
    topGrad.addColorStop(1, 'rgba(10, 18, 34, 0.94)');
  }
  ctx.fillStyle = topGrad;
  ctx.beginPath();
  ctx.roundRect(cx - w / 2 + 22, cy - h / 2 - 8, w - 44, h - 22, 34);
  ctx.fill();

  // Internal luminous fiber veins derived from quantized signature slots (public-safe!)
  ctx.save();
  ctx.beginPath();
  ctx.roundRect(cx - w / 2 + 26, cy - h / 2 - 4, w - 52, h - 30, 30);
  ctx.clip();

  const slots = model.signatureSlots;
  for (let i = 0; i < 24; i += 1) {
    const s = slots[i % Math.max(1, slots.length)];
    const intensity = s?.intensity ?? 0.5;
    const x1 = cx - w * 0.44 + (i / 23) * w * 0.88;
    const y1 = cy + h * 0.38;
    const x2 = cx + Math.cos(i * 0.85) * w * 0.28;
    const y2 = cy - h * (0.1 + intensity * 0.28);
    ctx.strokeStyle = i % 3 === 0 ? accent : i % 3 === 1 ? data.secondaryHex : '#e2e8f0';
    ctx.globalAlpha = 0.25 + intensity * 0.5;
    ctx.lineWidth = 2.2;
    ctx.beginPath();
    ctx.moveTo(x1, y1);
    ctx.quadraticCurveTo(cx, cy + 12, x2, y2);
    ctx.stroke();
  }

  // Diagonal holographic sheen
  const sheen = ctx.createLinearGradient(cx - w / 2, cy - h / 2, cx + w / 2, cy + h / 2);
  sheen.addColorStop(0.25, 'transparent');
  sheen.addColorStop(0.48, 'rgba(255,255,255,0.22)');
  sheen.addColorStop(0.55, 'transparent');
  ctx.fillStyle = sheen;
  ctx.globalAlpha = 1;
  ctx.fillRect(cx - w / 2, cy - h / 2, w, h);
  ctx.restore();

  // Outer specular border
  ctx.strokeStyle = 'rgba(255, 255, 255, 0.42)';
  ctx.lineWidth = 2.5;
  ctx.beginPath();
  ctx.roundRect(cx - w / 2 + 22, cy - h / 2 - 8, w - 44, h - 22, 34);
  ctx.stroke();

  // Crisp glowing "↵" emblem centered inside keycap
  ctx.fillStyle = '#ffffff';
  ctx.shadowColor = accent;
  ctx.shadowBlur = 28;
  ctx.font = '600 132px ui-monospace, SFMono-Regular, Menlo, monospace';
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.fillText('↵', cx, cy - 12);
  ctx.shadowBlur = 0;

  // Side tick marks representing quantized active-day cadence
  ctx.fillStyle = `${accent}bb`;
  const tickCount = Math.min(20, Math.max(6, Math.round(data.activeDays / 4)));
  for (let i = 0; i < tickCount; i += 1) {
    const tx = cx - w * 0.36 + (i / Math.max(1, tickCount - 1)) * w * 0.72;
    ctx.fillRect(tx - 2, cy + h / 2 - 14, 4, 14);
  }

  ctx.restore();
}

export function renderKeycapCardCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  const data = projectPublicShare(model, opts);
  const W = 1080;
  const H = 1440;
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  // Deep cinema obsidian-cobalt gradient
  const bg = ctx.createLinearGradient(0, 0, W, H);
  bg.addColorStop(0, '#050914');
  bg.addColorStop(0.5, '#0b152a');
  bg.addColorStop(1, '#050811');
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, W, H);

  // Subtle architectural framing border
  ctx.strokeStyle = 'rgba(255, 255, 255, 0.1)';
  ctx.lineWidth = 2;
  ctx.strokeRect(46, 46, W - 92, H - 92);

  // Header metadata
  ctx.fillStyle = 'rgba(226, 232, 240, 0.72)';
  ctx.font = '600 24px ui-monospace, SFMono-Regular, monospace';
  ctx.textAlign = 'left';
  ctx.fillText('AFTER ENTER', 86, 114);
  ctx.textAlign = 'right';
  ctx.fillText(`${data.year}`, W - 86, 114);

  // Monumental holographic collectible keycap (~55% visual anchor)
  drawKeycapIllustration(ctx, W / 2, 540, 660, 390, data, model);

  // Role title & English subtitle (legible even at 180px thumbnail!)
  ctx.textAlign = 'center';
  ctx.fillStyle = '#f8fafc';
  ctx.font = '700 84px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
  ctx.fillText(data.roleTitle, W / 2, 955);

  ctx.fillStyle = data.accentHex;
  ctx.font = '600 26px ui-monospace, SFMono-Regular, monospace';
  ctx.fillText(data.roleEnSubtitle, W / 2, 1012);

  // Tagline
  ctx.fillStyle = 'rgba(226, 232, 240, 0.88)';
  ctx.font = '400 32px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
  ctx.fillText(data.roleTagline, W / 2, 1088);

  // Optional custom title or memory note
  if (data.customTitle) {
    ctx.fillStyle = '#fde68a';
    ctx.font = '500 30px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(`《${data.customTitle}》`, W / 2, 1152);
  } else if (data.publicMetricLine) {
    ctx.fillStyle = 'rgba(148, 163, 184, 0.92)';
    ctx.font = '500 28px ui-monospace, SFMono-Regular, monospace';
    ctx.fillText(data.publicMetricLine, W / 2, 1152);
  }

  // Sub-badges
  if (data.subRoleTitles.length > 0) {
    ctx.fillStyle = 'rgba(203, 213, 225, 0.78)';
    ctx.font = '500 24px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(data.subRoleTitles.join('  ·  '), W / 2, 1222);
  }

  if (data.memoryNote) {
    ctx.fillStyle = 'rgba(226, 232, 240, 0.72)';
    ctx.font = 'italic 24px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
    ctx.fillText(`“${data.memoryNote}”`, W / 2, 1278);
  }

  // Footer colophon
  ctx.fillStyle = 'rgba(148, 163, 184, 0.56)';
  ctx.font = '500 22px ui-monospace, SFMono-Regular, monospace';
  ctx.fillText(`CPAMP  /  ${data.year}  ↵`, W / 2, H - 84);
}

export function renderReceiptCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  const data = projectPublicShare(model, opts);
  const W = 900;
  const H = 1360;
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  // Dark tabletop spotlight background
  ctx.fillStyle = '#0e1116';
  ctx.fillRect(0, 0, W, H);

  // Cream thermal paper slip with serrated edges
  const px = 110;
  const py = 74;
  const pw = W - 220;
  const ph = H - 148;

  ctx.save();
  ctx.fillStyle = '#f6f2e8';
  ctx.shadowColor = 'rgba(0,0,0,0.45)';
  ctx.shadowBlur = 42;
  ctx.beginPath();
  ctx.moveTo(px, py);
  const teeth = 28;
  const toothW = pw / teeth;
  for (let i = 0; i < teeth; i += 1) {
    ctx.lineTo(px + (i + 0.5) * toothW, py + 10);
    ctx.lineTo(px + (i + 1) * toothW, py);
  }
  ctx.lineTo(px + pw, py + ph);
  for (let i = teeth; i > 0; i -= 1) {
    ctx.lineTo(px + (i - 0.5) * toothW, py + ph - 10);
    ctx.lineTo(px + (i - 1) * toothW, py + ph);
  }
  ctx.closePath();
  ctx.fill();
  ctx.restore();

  const ink = '#17191c';
  const muted = '#525864';
  const left = px + 56;
  const right = px + pw - 56;
  let y = py + 94;

  ctx.textAlign = 'center';
  ctx.fillStyle = ink;
  ctx.font = '700 34px "PingFang SC", ui-monospace, monospace';
  ctx.fillText(data.receiptDept, W / 2, y);
  y += 42;
  ctx.fillStyle = muted;
  ctx.font = '500 22px ui-monospace, SFMono-Regular, monospace';
  ctx.fillText(`AFTER ENTER · ${data.year} RECEIPT`, W / 2, y);
  y += 40;

  const dash = () => {
    ctx.strokeStyle = 'rgba(23, 25, 28, 0.25)';
    ctx.setLineDash([7, 7]);
    ctx.lineWidth = 2;
    ctx.beginPath();
    ctx.moveTo(left, y);
    ctx.lineTo(right, y);
    ctx.stroke();
    ctx.setLineDash([]);
    y += 42;
  };

  dash();

  const row = (label: string, val: string, bold = false) => {
    ctx.font = `${bold ? 700 : 500} 24px ui-monospace, "PingFang SC", monospace`;
    ctx.fillStyle = bold ? ink : muted;
    ctx.textAlign = 'left';
    ctx.fillText(label, left, y);
    ctx.fillStyle = ink;
    ctx.textAlign = 'right';
    ctx.fillText(val, right, y);
    y += 46;
  };

  row('年度角色', data.roleTitle, true);
  if (data.publicMetricLine) {
    row('累计规模', formatCompactTokens(model.totalTokens, opts.language));
    row('活跃营业日', `${data.activeDays} 天`);
    row('接待模型', `${data.distinctModels} 种`);
  } else {
    row('公开模式', '仅展示脱敏印象');
  }
  if (data.cachePctText) {
    row('输入缓存读取占比', data.cachePctText, true);
  }
  if (data.peakConcurrency > 1) {
    row('同刻最高在途', `${data.peakConcurrency} 条`);
  }

  if (data.models.length > 0) {
    y += 10;
    dash();
    ctx.textAlign = 'left';
    ctx.fillStyle = muted;
    ctx.font = '600 20px ui-monospace, monospace';
    ctx.fillText('TOP MODELS · TOKEN SHARE', left, y);
    y += 40;
    data.models.forEach((m, idx) => {
      const shortName = m.name.length > 26 ? `${m.name.slice(0, 25)}…` : m.name;
      row(`0${idx + 1}  ${shortName}`, `${m.sharePct.toFixed(1)}%`);
    });
  }

  if (data.pricingText) {
    y += 6;
    dash();
    row('公开价估算（非实际账单）', data.pricingText, true);
  }

  y += 12;
  dash();

  // Stamp box
  ctx.strokeStyle = '#047857';
  ctx.lineWidth = 3;
  ctx.strokeRect(W / 2 - 190, y, 380, 74);
  ctx.fillStyle = '#047857';
  ctx.textAlign = 'center';
  ctx.font = '700 26px "PingFang SC", ui-monospace, monospace';
  ctx.fillText(data.roleTitle, W / 2, y + 46);
  y += 116;

  // Witty closing line
  ctx.fillStyle = ink;
  ctx.font = '600 24px "PingFang SC", sans-serif';
  ctx.fillText(data.receiptPunchline, W / 2, y);
  y += 52;

  // Purely decorative non-reversible barcode stripes
  const barX0 = W / 2 - 200;
  ctx.fillStyle = ink;
  for (let i = 0; i < 48; i += 1) {
    const bw = (i * 7 + 3) % 4 === 0 ? 6 : 3;
    ctx.fillRect(barX0 + i * 8.4, y, bw, 62);
  }
}

export function renderConcertPosterCanvas(
  canvas: HTMLCanvasElement,
  model: AfterEnterModel,
  opts: PublicShareOptions
): void {
  const data = projectPublicShare(model, opts);
  const W = 1080;
  const H = 1440;
  canvas.width = W;
  canvas.height = H;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  // Festival poster deep night sky + sunrise horizon glow
  const bg = ctx.createLinearGradient(0, 0, 0, H);
  bg.addColorStop(0, '#060a16');
  bg.addColorStop(0.58, '#0c1c38');
  bg.addColorStop(1, '#1a1026');
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, W, H);

  const glow = ctx.createRadialGradient(W * 0.5, H * 0.48, 30, W * 0.5, H * 0.48, 520);
  glow.addColorStop(0, `${data.accentHex}44`);
  glow.addColorStop(0.6, `${data.secondaryHex}1a`);
  glow.addColorStop(1, 'transparent');
  ctx.fillStyle = glow;
  ctx.fillRect(0, 0, W, H);

  // Top giant title
  ctx.textAlign = 'left';
  ctx.fillStyle = '#f8fafc';
  ctx.font = '800 104px "PingFang SC", "Noto Sans SC", system-ui, sans-serif';
  ctx.fillText('回车之后', 84, 178);
  ctx.fillStyle = data.accentHex;
  ctx.font = '600 32px ui-monospace, SFMono-Regular, monospace';
  ctx.fillText(`${data.year} LIVE  ·  AFTER ENTER`, 88, 232);

  // Center luminous "↵" City built from quantized active-day towers
  const towers = model.cityTowers;
  const count = Math.max(18, Math.min(64, towers.length || 24));
  ctx.save();
  for (let i = 0; i < count; i += 1) {
    const t = i / Math.max(1, count - 1);
    const tw = towers[Math.floor(t * Math.max(1, towers.length))];
    const [gx, gz] = sampleReturnGlyphPoint(t, i + 1);
    const sx = W * 0.52 + gx * 56;
    const sy = H * 0.54 + gz * 44;
    const bh = 36 + (tw?.heightNorm ?? 0.5) * 145;
    const col = tw?.colorHex ?? data.accentHex;
    const g = ctx.createLinearGradient(sx, sy - bh, sx, sy);
    g.addColorStop(0, col);
    g.addColorStop(1, `${col}22`);
    ctx.fillStyle = g;
    ctx.fillRect(sx - 9, sy - bh, 18, bh);
    ctx.fillStyle = '#ffffff';
    ctx.fillRect(sx - 9, sy - bh, 18, 3);
  }
  ctx.restore();

  // Bottom festival lineup & role
  ctx.textAlign = 'left';
  ctx.fillStyle = 'rgba(226, 232, 240, 0.65)';
  ctx.font = '600 22px ui-monospace, monospace';
  ctx.fillText('ANNUAL PERSONA', 86, 1080);
  ctx.fillStyle = '#ffffff';
  ctx.font = '700 66px "PingFang SC", sans-serif';
  ctx.fillText(data.roleTitle, 84, 1156);

  ctx.fillStyle = 'rgba(226, 232, 240, 0.86)';
  ctx.font = '400 30px "PingFang SC", sans-serif';
  ctx.fillText(
    data.publicMetricLine ?? data.roleTagline,
    86,
    1222
  );

  if (data.models.length > 0) {
    ctx.fillStyle = data.accentHex;
    ctx.font = '500 24px ui-monospace, monospace';
    ctx.fillText(`LINEUP · ${data.models.map((m) => m.name).join(' / ')}`, 86, 1280);
  }

  ctx.fillStyle = 'rgba(148, 163, 184, 0.6)';
  ctx.font = '500 22px ui-monospace, monospace';
  ctx.fillText(`CPAMP · ${data.year} ↵`, 86, H - 72);
}

export function renderArtifactToCanvas(
  canvas: HTMLCanvasElement,
  kind: ExportArtifactKind,
  model: AfterEnterModel,
  opts: PublicShareOptions,
  _sceneId: AfterEnterSceneId
): void {
  if (kind === 'receipt') {
    renderReceiptCanvas(canvas, model, opts);
  } else if (kind === 'concert_poster') {
    renderConcertPosterCanvas(canvas, model, opts);
  } else {
    renderKeycapCardCanvas(canvas, model, opts);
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
