import { downloadBlob } from '@/utils/download';
import type {
  SharePosterDossierData,
  SharePosterLayout,
  SharePosterPalette,
  SharePosterRenderOptions,
} from './types';

export const POSTER_DIMENSIONS: Record<SharePosterLayout, { width: number; height: number }> = {
  monograph: { width: 1600, height: 2400 },
  plate: { width: 2600, height: 1500 },
  specimen: { width: 2000, height: 2000 },
};

const FONT_MONO =
  '"SF Mono", "JetBrains Mono", ui-monospace, Menlo, Monaco, Consolas, monospace';
const FONT_SANS =
  '-apple-system, BlinkMacSystemFont, "SF Pro Display", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Segoe UI", Roboto, sans-serif';
const FONT_SERIF =
  '"Iowan Old Style", "New York", "Songti SC", Georgia, "Noto Serif SC", serif';

function modelColor(palette: SharePosterPalette, idx: number): string {
  const list = palette.modelSeries;
  if (list.length === 0) return palette.prismCore;
  return list[Math.abs(idx) % list.length];
}

function truncateText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string {
  if (maxWidth <= 0 || ctx.measureText(text).width <= maxWidth) return text;
  const ellipsis = '…';
  let end = text.length;
  while (end > 1 && ctx.measureText(text.slice(0, end) + ellipsis).width > maxWidth) {
    end--;
  }
  return text.slice(0, end) + ellipsis;
}

function drawPaperBackdrop(
  ctx: CanvasRenderingContext2D,
  width: number,
  height: number,
  palette: SharePosterPalette
) {
  ctx.fillStyle = palette.bgCanvas;
  ctx.fillRect(0, 0, width, height);

  const g1 = ctx.createRadialGradient(
    width * 0.22,
    height * 0.16,
    40,
    width * 0.22,
    height * 0.16,
    width * 0.65
  );
  g1.addColorStop(0, palette.glowSoft);
  g1.addColorStop(1, 'transparent');
  ctx.fillStyle = g1;
  ctx.fillRect(0, 0, width, height);

  const g2 = ctx.createRadialGradient(
    width * 0.82,
    height * 0.78,
    40,
    width * 0.82,
    height * 0.78,
    width * 0.55
  );
  g2.addColorStop(0, palette.glowEmerald);
  g2.addColorStop(1, 'transparent');
  ctx.fillStyle = g2;
  ctx.fillRect(0, 0, width, height);

  // Outer engraved monograph frame & registration marks
  const m = 64;
  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = 2;
  ctx.strokeRect(m, m, width - m * 2, height - m * 2);

  ctx.fillStyle = palette.inkMuted;
  ctx.font = `600 22px ${FONT_MONO}`;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  [
    [m, m],
    [width - m, m],
    [m, height - m],
    [width - m, height - m],
  ].forEach(([rx, ry]) => {
    ctx.fillText('+', rx, ry);
  });
}

function drawAstrolabe(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  outerR: number,
  data: SharePosterDossierData,
  palette: SharePosterPalette
) {
  const innerR = outerR * 0.34;
  ctx.save();

  ctx.beginPath();
  ctx.arc(cx, cy, outerR + outerR * 0.05, 0, Math.PI * 2);
  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = Math.max(1.2, outerR * 0.005);
  ctx.stroke();

  ctx.beginPath();
  ctx.arc(cx, cy, innerR, 0, Math.PI * 2);
  ctx.strokeStyle = palette.borderHairline;
  ctx.stroke();

  for (let i = 0; i < 60; i++) {
    const a = (i / 60) * Math.PI * 2 - Math.PI / 2;
    const major = i % 5 === 0;
    const r1 = outerR + outerR * (major ? 0.01 : 0.025);
    const r2 = outerR + outerR * 0.05;
    ctx.beginPath();
    ctx.moveTo(cx + Math.cos(a) * r1, cy + Math.sin(a) * r1);
    ctx.lineTo(cx + Math.cos(a) * r2, cy + Math.sin(a) * r2);
    ctx.strokeStyle = major ? palette.borderStrong : palette.borderHairline;
    ctx.lineWidth = major ? 2.2 : 1.1;
    ctx.stroke();
  }

  const cells = data.chronometerCells;
  if (cells.length > 0) {
    let minDay = cells[0].dayIdx;
    let maxDay = cells[0].dayIdx;
    let maxTok = 1;
    for (const c of cells) {
      if (c.dayIdx < minDay) minDay = c.dayIdx;
      if (c.dayIdx > maxDay) maxDay = c.dayIdx;
      if (c.tokens > maxTok) maxTok = c.tokens;
    }
    const daySpan = Math.max(1, maxDay - minDay + 1);
    const hourArc = (Math.PI * 2) / 24;
    const lw = Math.max(2.5, Math.min(9, ((outerR - innerR) / daySpan) * 0.8));

    for (const cell of cells) {
      const r =
        innerR +
        6 +
        ((cell.dayIdx - minDay + 0.5) / daySpan) * (outerR - innerR - 12);
      const a0 = cell.hour * hourArc - Math.PI / 2 + 0.018;
      const a1 = (cell.hour + 1) * hourArc - Math.PI / 2 - 0.018;
      ctx.beginPath();
      ctx.arc(cx, cy, r, a0, a1);
      ctx.strokeStyle = modelColor(palette, cell.modelIdx);
      ctx.globalAlpha = 0.25 + Math.pow(cell.tokens / maxTok, 0.42) * 0.72;
      ctx.lineWidth = lw;
      ctx.stroke();
    }
    ctx.globalAlpha = 1;
  }

  ctx.font = `600 ${Math.round(outerR * 0.068)}px ${FONT_MONO}`;
  ctx.fillStyle = palette.inkSecondary;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  const lr = outerR + outerR * 0.12;
  const cardinals: Array<[string, number]> = [
    ['00:00', -Math.PI / 2],
    ['06:00', 0],
    ['12:00', Math.PI / 2],
    ['18:00', Math.PI],
  ];
  for (const [txt, a] of cardinals) {
    const rx = Math.abs(Math.cos(a)) > 0.5 ? lr + outerR * 0.05 : lr;
    ctx.fillText(txt, cx + Math.cos(a) * rx, cy + Math.sin(a) * lr);
  }

  ctx.restore();
}

function drawMiniTopography(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  data: SharePosterDossierData,
  palette: SharePosterPalette
) {
  const daily = data.dailySeries;
  if (daily.length === 0) return;

  let minDay = daily[0].dayIdx;
  let maxDay = daily[0].dayIdx;
  let maxT = 1;
  for (const d of daily) {
    if (d.dayIdx < minDay) minDay = d.dayIdx;
    if (d.dayIdx > maxDay) maxDay = d.dayIdx;
    if (d.tokens > maxT) maxT = d.tokens;
  }
  const byDay = new Map(daily.map((d) => [d.dayIdx, d]));
  const span = Math.max(1, maxDay - minDay);
  const pts: Array<{ x: number; y: number; color: string; tokens: number }> = [];
  for (let day = minDay; day <= maxDay; day++) {
    const item = byDay.get(day);
    const tok = item?.tokens ?? 0;
    pts.push({
      x: x + (minDay === maxDay ? w / 2 : ((day - minDay) / span) * w),
      y: y + h - (tok / maxT) * (h - 16),
      color: item ? modelColor(palette, Math.max(0, item.dominantModelIdx)) : palette.borderHairline,
      tokens: tok,
    });
  }

  ctx.save();
  // Baseline hairline
  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  ctx.moveTo(x, y + h);
  ctx.lineTo(x + w, y + h);
  ctx.stroke();

  if (pts.length === 1) {
    ctx.strokeStyle = pts[0].color;
    ctx.lineWidth = 8;
    ctx.beginPath();
    ctx.moveTo(pts[0].x, y + h);
    ctx.lineTo(pts[0].x, pts[0].y);
    ctx.stroke();
    ctx.restore();
    return;
  }

  const grad = ctx.createLinearGradient(0, y, 0, y + h);
  grad.addColorStop(0, palette.glowSoft);
  grad.addColorStop(1, 'transparent');
  ctx.beginPath();
  ctx.moveTo(pts[0].x, y + h);
  pts.forEach((p, i) => {
    if (i === 0) ctx.lineTo(p.x, p.y);
    else {
      const prev = pts[i - 1];
      const mx = (prev.x + p.x) / 2;
      ctx.bezierCurveTo(mx, prev.y, mx, p.y, p.x, p.y);
    }
  });
  ctx.lineTo(pts[pts.length - 1].x, y + h);
  ctx.closePath();
  ctx.fillStyle = grad;
  ctx.fill();

  for (let i = 1; i < pts.length; i++) {
    const a = pts[i - 1];
    const b = pts[i];
    const mx = (a.x + b.x) / 2;
    ctx.beginPath();
    ctx.moveTo(a.x, a.y);
    ctx.bezierCurveTo(mx, a.y, mx, b.y, b.x, b.y);
    ctx.strokeStyle = b.tokens > 0 ? b.color : a.color;
    ctx.lineWidth = b.tokens === 0 && a.tokens === 0 ? 1.5 : 4;
    ctx.stroke();
  }
  ctx.restore();
}

function resolvePosterScopeDisplay(
  data: SharePosterDossierData,
  preset: SharePosterRenderOptions['preset']
): string {
  if (preset === 'minimal') {
    return data.scopeKind === 'api_key' ? data.redactedScopeLabel : data.instanceScopeLabel;
  }
  return data.scopeLabel;
}

function drawProvenanceFooter(
  ctx: CanvasRenderingContext2D,
  width: number,
  height: number,
  data: SharePosterDossierData,
  options: SharePosterRenderOptions
) {
  const { palette, preset } = options;
  const m = 64;
  const fy = height - m - 110;
  const rightAreaW = 320;
  const maxTextW = width - m * 2 - 88 - rightAreaW;

  ctx.save();
  ctx.fillStyle = palette.bgProvenance;
  ctx.fillRect(m + 2, fy, width - m * 2 - 4, 108);
  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  ctx.moveTo(m, fy);
  ctx.lineTo(width - m, fy);
  ctx.stroke();

  const scopeText = resolvePosterScopeDisplay(data, preset);
  const pricingLine =
    preset === 'minimal' ? data.redactedHintLabel : data.pricingBasisLabel;

  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `500 22px ${FONT_MONO}`;
  ctx.fillText(
    truncateText(
      ctx,
      `${data.provenanceScopePrefix}: ${scopeText}  |  ${data.fromDate} ~ ${data.toDate} (${data.timezone})`,
      maxTextW
    ),
    m + 44,
    fy + 36
  );

  ctx.fillStyle = palette.inkMuted;
  ctx.font = `500 20px ${FONT_SANS}`;
  ctx.fillText(
    truncateText(
      ctx,
      `${data.provenancePricingPrefix}: ${pricingLine}  ·  ${data.provenanceCoveragePrefix}: ${data.coverageLabel}`,
      maxTextW
    ),
    m + 44,
    fy + 74
  );

  ctx.textAlign = 'right';
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `600 21px ${FONT_MONO}`;
  ctx.fillText(`${data.brandDomain} · ${data.generatedDate}`, width - m - 44, fy + 55);
  ctx.restore();
}

function drawMonographCover(
  ctx: CanvasRenderingContext2D,
  data: SharePosterDossierData,
  options: SharePosterRenderOptions
) {
  const { width: W, height: H } = POSTER_DIMENSIONS.monograph;
  const { palette, preset } = options;
  const m = 64;
  const costShown = preset !== 'minimal' && Boolean(data.estimatedCacheSavingText);

  drawPaperBackdrop(ctx, W, H, palette);

  // Masthead
  ctx.fillStyle = palette.inkCore;
  ctx.font = `600 25px ${FONT_MONO}`;
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.fillText(
    truncateText(ctx, `${data.brandName.toUpperCase()} · ${data.titleLabel}`, W - m * 2 - 360),
    m + 48,
    m + 72
  );
  ctx.fillStyle = palette.inkMuted;
  ctx.textAlign = 'right';
  ctx.fillText(data.editionBadgeText, W - m - 48, m + 72);

  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  ctx.moveTo(m + 48, m + 108);
  ctx.lineTo(W - m - 48, m + 108);
  ctx.stroke();

  // Giant subtle serif year watermark
  ctx.fillStyle = palette.watermark;
  ctx.font = `700 320px ${FONT_SERIF}`;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.fillText(data.yearLabel, W / 2, m + 360);

  // Centerpiece Astrolabe
  drawAstrolabe(ctx, W / 2, m + 650, 390, data, palette);

  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 66px ${FONT_SANS}`;
  ctx.textAlign = 'center';
  ctx.fillText(truncateText(ctx, data.totalTokensText, 240), W / 2, m + 640);
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `600 22px ${FONT_MONO}`;
  ctx.fillText(truncateText(ctx, data.totalTokensUnitLabel.toUpperCase(), 230), W / 2, m + 694);

  // Honor Seal Headline
  ctx.fillStyle = palette.inkAmber;
  ctx.font = `600 25px ${FONT_MONO}`;
  ctx.fillText(
    truncateText(
      ctx,
      `${data.sealPrefixLabel} · ${data.honor.badgeLabel}`,
      W - m * 2 - 120
    ),
    W / 2,
    m + 1188
  );
  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 72px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.honor.title, W - m * 2 - 120), W / 2, m + 1268);
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `400 28px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.honor.subtitle, W - m * 2 - 120), W / 2, m + 1336);

  // Mini Topography Band
  drawMiniTopography(ctx, m + 64, m + 1408, W - m * 2 - 128, 220, data, palette);

  // 4-Column Hairline Spec Strip
  const specY = m + 1696;
  ctx.strokeStyle = palette.borderHairline;
  ctx.beginPath();
  ctx.moveTo(m + 48, specY);
  ctx.lineTo(W - m - 48, specY);
  ctx.stroke();

  const specs: Array<[string, string, string, boolean]> = [
    [data.requestsLabel, data.requestsText, data.successRateInlineText, false],
    [data.cacheHitLabel, data.cacheHitText, data.cacheReadSubText, true],
    [data.activeDaysLabel, data.activeDaysText, data.streakText, false],
    costShown && data.estimatedCacheSavingText
      ? [
          data.estimatedCacheSavingLabel,
          data.estimatedCacheSavingText,
          data.estimatedCostSubText ?? data.pricingBasisLabel,
          true,
        ]
      : [data.topLeaderLabel, data.topLeaderName, data.topLeaderSubText, false],
  ];

  const colW = (W - m * 2 - 96) / 4;
  specs.forEach(([k, v, sub, highlight], i) => {
    const sx = m + 48 + i * colW;
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';
    ctx.fillStyle = palette.inkMuted;
    ctx.font = `600 20px ${FONT_MONO}`;
    ctx.fillText(truncateText(ctx, k.toUpperCase(), colW - 24), sx, specY + 46);

    ctx.fillStyle = highlight ? palette.inkEmerald : palette.inkPrimary;
    const valSize = v.length > 13 ? 28 : 42;
    ctx.font = `700 ${valSize}px ${FONT_SANS}`;
    ctx.fillText(truncateText(ctx, v, colW - 24), sx, specY + 106);

    ctx.fillStyle = palette.inkSecondary;
    ctx.font = `400 21px ${FONT_SANS}`;
    ctx.fillText(truncateText(ctx, sub, colW - 24), sx, specY + 150);
  });

  // Full-width Model Spectrum Ribbon (with backing track for tail models)
  const barY = specY + 210;
  const barW = W - m * 2 - 96;
  ctx.fillStyle = palette.bgSubtle;
  ctx.fillRect(m + 48, barY, barW, 16);

  let bx = m + 48;
  data.topModels.forEach((mod, i) => {
    const segW = Math.max(6, (mod.sharePct / 100) * barW);
    ctx.fillStyle = modelColor(palette, i);
    ctx.fillRect(bx, barY, Math.max(2, Math.min(segW - 3, m + 48 + barW - bx)), 16);
    bx += segW;
  });
  if (data.otherModelsSharePct > 0.2 && bx < m + 48 + barW) {
    ctx.fillStyle = palette.prismSlate;
    ctx.fillRect(bx, barY, Math.max(2, m + 48 + barW - bx), 16);
  }

  ctx.textAlign = 'left';
  ctx.font = `500 21px ${FONT_MONO}`;
  ctx.fillStyle = palette.inkSecondary;
  const topParts = data.topModels
    .slice(0, 3)
    .map((mod) => `${mod.name} (${mod.sharePct.toFixed(1)}%)`);
  if (data.otherModelsSharePct >= 0.5) {
    topParts.push(`${data.otherModelsLabel} (${data.otherModelsSharePct.toFixed(1)}%)`);
  }
  ctx.fillText(truncateText(ctx, topParts.join('   ·   '), barW), m + 48, barY + 52);

  drawProvenanceFooter(ctx, W, H, data, options);
}

function drawFlightRecorderPlate(
  ctx: CanvasRenderingContext2D,
  data: SharePosterDossierData,
  options: SharePosterRenderOptions
) {
  const { width: W, height: H } = POSTER_DIMENSIONS.plate;
  const { palette, preset } = options;
  const m = 64;
  const costShown = preset !== 'minimal';
  const clientShown = preset === 'full';

  drawPaperBackdrop(ctx, W, H, palette);

  // Header strip
  ctx.fillStyle = palette.inkCore;
  ctx.font = `600 25px ${FONT_MONO}`;
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.fillText(truncateText(ctx, data.plateHeaderTitle, W - m * 2 - 520), m + 48, m + 64);

  ctx.fillStyle = palette.inkMuted;
  ctx.textAlign = 'right';
  ctx.fillText(`${data.fromDate} ~ ${data.toDate} (${data.timezone})`, W - m - 48, m + 64);

  ctx.strokeStyle = palette.borderHairline;
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  ctx.moveTo(m + 48, m + 98);
  ctx.lineTo(W - m - 48, m + 98);
  ctx.stroke();

  // Left Column: Astrolabe
  drawAstrolabe(ctx, m + 460, m + 610, 360, data, palette);
  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 56px ${FONT_SANS}`;
  ctx.textAlign = 'center';
  ctx.fillText(truncateText(ctx, data.totalTokensText, 220), m + 460, m + 600);
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `600 20px ${FONT_MONO}`;
  ctx.fillText(truncateText(ctx, data.totalTokensUnitLabel.toUpperCase(), 210), m + 460, m + 648);

  // Vertical divider
  ctx.strokeStyle = palette.borderHairline;
  ctx.beginPath();
  ctx.moveTo(m + 920, m + 126);
  ctx.lineTo(m + 920, H - m - 140);
  ctx.stroke();

  // Right Column: Honor + Mini Topography + 2-Column Technical Ledger
  const rx = m + 976;
  const rw = W - m - 48 - rx;

  ctx.textAlign = 'left';
  ctx.fillStyle = palette.inkAmber;
  ctx.font = `600 23px ${FONT_MONO}`;
  ctx.fillText(
    truncateText(ctx, `${data.sealPrefixLabel} · ${data.honor.badgeLabel}`, rw),
    rx,
    m + 164
  );
  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 62px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.honor.title, rw), rx, m + 236);
  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `400 25px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.honor.subtitle, rw), rx, m + 292);

  drawMiniTopography(ctx, rx, m + 336, rw, 236, data, palette);

  const rows: Array<[string, string, boolean]> = [
    [data.requestsLabel, data.requestsText, false],
    [data.successRateLabel, data.successRateText, false],
    [data.cacheHitLabel, data.cacheHitText, true],
    [data.activeDaysLabel, `${data.activeDaysText} · ${data.streakText}`, false],
    [data.gatewayLabel, data.gatewaySummaryText, false],
    [data.topLeaderLabel, `${data.topLeaderName} (${data.topLeaderSubText})`, false],
  ];
  if (costShown && data.estimatedCostText) {
    rows.push([data.estimatedCostLabel, data.estimatedCostText, false]);
  }
  if (costShown && data.estimatedCacheSavingText) {
    rows.push([data.estimatedCacheSavingLabel, data.estimatedCacheSavingText, true]);
  }
  if (clientShown) {
    rows.push([
      data.peakConcurrencyLabel,
      data.peakConcurrencyText ?? (data.highlightsPending ? data.highlightsPendingText : '—'),
      false,
    ]);
    rows.push([
      data.topClientLabel,
      data.topClientText ?? (data.highlightsPending ? data.highlightsPendingText : '—'),
      false,
    ]);
  }

  const tableY = m + 632;
  const col2W = (rw - 48) / 2;
  rows.slice(0, 10).forEach(([k, v, isEmerald], idx) => {
    const col = idx % 2;
    const row = Math.floor(idx / 2);
    const sx = rx + col * (col2W + 48);
    const sy = tableY + row * 94;

    ctx.strokeStyle = palette.borderHairline;
    ctx.beginPath();
    ctx.moveTo(sx, sy + 72);
    ctx.lineTo(sx + col2W, sy + 72);
    ctx.stroke();

    ctx.fillStyle = palette.inkMuted;
    ctx.font = `600 18px ${FONT_MONO}`;
    ctx.fillText(truncateText(ctx, k.toUpperCase(), col2W), sx, sy + 18);

    ctx.fillStyle = isEmerald ? palette.inkEmerald : palette.inkPrimary;
    const valSize = v.length > 26 ? 24 : 30;
    ctx.font = `700 ${valSize}px ${FONT_SANS}`;
    ctx.fillText(truncateText(ctx, v, col2W), sx, sy + 52);
  });

  drawProvenanceFooter(ctx, W, H, data, options);
}

function drawGallerySpecimen(
  ctx: CanvasRenderingContext2D,
  data: SharePosterDossierData,
  options: SharePosterRenderOptions
) {
  const { width: W, height: H } = POSTER_DIMENSIONS.specimen;
  const { palette, preset } = options;
  const m = 64;
  const costShown = preset !== 'minimal' && Boolean(data.estimatedCacheSavingText);

  drawPaperBackdrop(ctx, W, H, palette);

  ctx.fillStyle = palette.inkMuted;
  ctx.font = `600 24px ${FONT_MONO}`;
  ctx.textAlign = 'left';
  ctx.textBaseline = 'middle';
  ctx.fillText(truncateText(ctx, data.specimenHeaderTitle, W / 2 - m), m + 56, m + 72);
  ctx.textAlign = 'right';
  ctx.fillText(truncateText(ctx, data.activeDaysBadgeText, W / 2 - m), W - m - 56, m + 72);

  // Monumental centered Astrolabe
  drawAstrolabe(ctx, W / 2, H * 0.43, 520, data, palette);

  ctx.textAlign = 'center';
  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 84px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.totalTokensText, 320), W / 2, H * 0.422);
  ctx.fillStyle = palette.inkEmerald;
  ctx.font = `600 27px ${FONT_MONO}`;
  ctx.fillText(truncateText(ctx, data.cacheCachedBadgeText, 320), W / 2, H * 0.474);

  ctx.fillStyle = palette.inkAmber;
  ctx.font = `600 25px ${FONT_MONO}`;
  ctx.fillText(
    truncateText(ctx, `${data.sealPrefixLabel} · ${data.honor.badgeLabel}`, W - m * 2 - 120),
    W / 2,
    H * 0.775
  );
  ctx.fillStyle = palette.inkPrimary;
  ctx.font = `700 70px ${FONT_SANS}`;
  ctx.fillText(truncateText(ctx, data.honor.title, W - m * 2 - 120), W / 2, H * 0.822);

  ctx.fillStyle = palette.inkSecondary;
  ctx.font = `500 25px ${FONT_MONO}`;
  const subParts = [
    `${data.requestsText} ${data.requestsLabel}`,
    costShown && data.estimatedCacheSavingText
      ? `${data.estimatedCacheSavingLabel} ${data.estimatedCacheSavingText}`
      : data.streakText,
    data.modelsCountText,
  ];
  ctx.fillText(truncateText(ctx, subParts.join('  ·  '), W - m * 2 - 120), W / 2, H * 0.865);

  drawProvenanceFooter(ctx, W, H, data, options);
}

/**
 * Renders the CPAMP Annual Compute Monograph collectible poster directly onto
 * the supplied HTMLCanvasElement. Drawing directly to canvas avoids blob: <img>
 * previews and stays strictly compliant with Full Web CSP (img-src 'self' data:).
 */
export function renderDossierPosterToCanvas(
  canvas: HTMLCanvasElement,
  data: SharePosterDossierData,
  options: SharePosterRenderOptions
): void {
  const dim = POSTER_DIMENSIONS[options.layout];
  if (canvas.width !== dim.width) canvas.width = dim.width;
  if (canvas.height !== dim.height) canvas.height = dim.height;

  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  ctx.clearRect(0, 0, dim.width, dim.height);

  if (options.layout === 'plate') {
    drawFlightRecorderPlate(ctx, data, options);
  } else if (options.layout === 'specimen') {
    drawGallerySpecimen(ctx, data, options);
  } else {
    drawMonographCover(ctx, data, options);
  }
}

export async function canvasToPngBlob(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob((blob) => {
      if (blob) {
        resolve(blob);
      } else {
        reject(new Error('Failed to encode PNG poster blob'));
      }
    }, 'image/png');
  });
}

export async function downloadDossierPoster(
  canvas: HTMLCanvasElement,
  filename: string
): Promise<void> {
  const blob = await canvasToPngBlob(canvas);
  downloadBlob({ filename, blob });
}

export async function copyDossierPosterToClipboard(canvas: HTMLCanvasElement): Promise<boolean> {
  if (
    typeof navigator === 'undefined' ||
    !navigator.clipboard ||
    typeof navigator.clipboard.write !== 'function' ||
    typeof ClipboardItem === 'undefined'
  ) {
    return false;
  }
  const blob = await canvasToPngBlob(canvas);
  await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
  return true;
}
