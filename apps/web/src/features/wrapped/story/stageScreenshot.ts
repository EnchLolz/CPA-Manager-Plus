/**
 * WYSIWYG live stage screenshot compositor for 《回车之后 · AFTER ENTER》.
 *
 * Composites:
 *  1. Solid obsidian backdrop (`#03050a` / computed root background)
 *  2. Live Three.js WebGL EffectComposer frame (rendered synchronously right before drawImage)
 *  3. Any live 2D `<canvas>` inside `stageOverlay` (e.g. Act 01 `FirstLightLiquidCanvas`)
 *  4. Exact frozen-frame DOM + inline SVG + inlined `<img>` overlay via XHTML `<foreignObject>`
 *     positioned at the exact live `stageOverlay` viewport rect so 3D WebGL and DOM align to 0.0px.
 *
 * Excludes `<header>` and `<footer>` playback chrome so the saved PNG is a pure, full-bleed still.
 */

export interface CaptureLiveStoryStageOptions {
  rootEl: HTMLElement;
  overlayEl: HTMLElement;
  scrimEl?: HTMLElement | null;
  captureWebgl?: (() => HTMLCanvasElement | null) | null;
  maxDpr?: number;
}

function collectAccessibleCssText(): string {
  const chunks: string[] = [];
  for (const sheet of Array.from(document.styleSheets)) {
    try {
      const rules = sheet.cssRules;
      if (!rules) continue;
      for (const rule of Array.from(rules)) {
        const text = rule.cssText;
        // Skip @import to avoid external fetches inside SVG foreignObject
        if (text && !text.startsWith('@import')) {
          chunks.push(text);
        }
      }
    } catch {
      // Cross-origin stylesheet — skip safely
    }
  }
  return chunks.join('\n');
}

function collectResolvedCssVars(elements: Array<Element | null | undefined>): string {
  const vars = new Map<string, string>();
  for (const el of elements) {
    if (!el) continue;
    const cs = window.getComputedStyle(el);
    for (let i = 0; i < cs.length; i += 1) {
      const prop = cs[i];
      if (prop.startsWith('--')) {
        const val = cs.getPropertyValue(prop).trim();
        if (val) vars.set(prop, val);
      }
    }
  }
  const parts: string[] = [];
  for (const [k, v] of vars) {
    parts.push(`${k}:${v}`);
  }
  return parts.join(';');
}

function inlineImageToDataUrl(img: HTMLImageElement): string | null {
  const src = img.getAttribute('src') || img.currentSrc || img.src;
  if (!src) return null;
  if (src.startsWith('data:')) return src;
  if (!img.complete || img.naturalWidth === 0 || img.naturalHeight === 0) return null;

  try {
    const rect = img.getBoundingClientRect();
    const targetW = Math.max(64, Math.round((rect.width || img.naturalWidth) * 2));
    const targetH = Math.max(64, Math.round((rect.height || img.naturalHeight) * 2));
    const c = document.createElement('canvas');
    c.width = targetW;
    c.height = targetH;
    const ctx = c.getContext('2d');
    if (!ctx) return null;
    ctx.drawImage(img, 0, 0, targetW, targetH);
    return c.toDataURL('image/png');
  } catch {
    return null;
  }
}

interface GradientTextOverlayItem {
  text: string;
  rect: DOMRect;
  fontWeight: string;
  fontSize: string;
  fontFamily: string;
  letterSpacing: string;
  opacity: number;
  stops: string[];
}

function extractGradientColorStops(backgroundImage: string): string[] {
  const matches = backgroundImage.match(/rgba?\([^)]+\)|#[0-9a-fA-F]{3,8}/g);
  if (matches && matches.length >= 2) return matches;
  return ['#f8fafc', '#dbeafe', '#93c5fd'];
}

function syncClonedSubtreeForSnapshot(
  origRoot: HTMLElement,
  cloneRoot: HTMLElement
): GradientTextOverlayItem[] {
  const origEls: Element[] = [origRoot, ...Array.from(origRoot.querySelectorAll('*'))];
  const cloneEls: Element[] = [cloneRoot, ...Array.from(cloneRoot.querySelectorAll('*'))];
  const count = Math.min(origEls.length, cloneEls.length);
  const gradientTexts: GradientTextOverlayItem[] = [];

  for (let i = 0; i < count; i += 1) {
    const orig = origEls[i];
    const clone = cloneEls[i];

    if (orig instanceof HTMLCanvasElement && clone instanceof HTMLElement) {
      // 2D canvases inside stageOverlay are composited directly at full DPR
      clone.style.visibility = 'hidden';
      continue;
    }

    if (orig instanceof HTMLImageElement && clone instanceof HTMLImageElement) {
      const dataUrl = inlineImageToDataUrl(orig);
      if (dataUrl) {
        clone.setAttribute('src', dataUrl);
        clone.removeAttribute('srcset');
      }
    } else if (orig instanceof HTMLInputElement && clone instanceof HTMLInputElement) {
      clone.setAttribute('value', orig.value);
      if (orig.checked) clone.setAttribute('checked', 'checked');
      else clone.removeAttribute('checked');
    } else if (orig instanceof HTMLTextAreaElement && clone instanceof HTMLTextAreaElement) {
      clone.textContent = orig.value;
    }

    if (clone instanceof HTMLElement || clone instanceof SVGElement) {
      const cs = window.getComputedStyle(orig);
      const hasAnim = cs.animationName && cs.animationName !== 'none';
      const hasTrans = cs.transitionDuration && cs.transitionDuration !== '0s';
      if (hasAnim || hasTrans) {
        clone.style.animation = 'none';
        clone.style.transition = 'none';
        clone.style.opacity = cs.opacity;
        if (cs.transform && cs.transform !== 'none') {
          clone.style.transform = cs.transform;
        }
        if (cs.filter && cs.filter !== 'none') {
          clone.style.filter = cs.filter;
        }
        if (cs.clipPath && cs.clipPath !== 'none') {
          clone.style.clipPath = cs.clipPath;
        }
      }

      // Chromium SVG <foreignObject> drops `background-clip: text` with transparent color;
      // capture those leaf hero headings directly on Canvas 2D with their real linear gradient.
      const bgClip =
        cs.backgroundClip ||
        (cs as unknown as { webkitBackgroundClip?: string }).webkitBackgroundClip ||
        '';
      if (
        orig instanceof HTMLElement &&
        clone instanceof HTMLElement &&
        bgClip.includes('text') &&
        orig.childElementCount === 0
      ) {
        const text = (orig.textContent || '').trim();
        const rect = orig.getBoundingClientRect();
        const opacity = Number(cs.opacity);
        if (text && rect.width > 0 && rect.height > 0 && opacity > 0.01) {
          gradientTexts.push({
            text,
            rect,
            fontWeight: cs.fontWeight || '700',
            fontSize: cs.fontSize || '64px',
            fontFamily: cs.fontFamily || 'system-ui, sans-serif',
            letterSpacing: cs.letterSpacing || '0px',
            opacity,
            stops: extractGradientColorStops(cs.backgroundImage || ''),
          });
          clone.style.visibility = 'hidden';
        }
      }
    }
  }

  return gradientTexts;
}

function drawGradientTextOverlays(
  ctx: CanvasRenderingContext2D,
  items: GradientTextOverlayItem[],
  rootRect: DOMRect,
  dpr: number
): void {
  for (const item of items) {
    const x = (item.rect.left - rootRect.left + item.rect.width * 0.5) * dpr;
    const top = (item.rect.top - rootRect.top) * dpr;
    const h = item.rect.height * dpr;
    const fontSizePx = (Number.parseFloat(item.fontSize) || 64) * dpr;

    ctx.save();
    ctx.globalAlpha = item.opacity;
    ctx.font = `${item.fontWeight} ${fontSizePx}px ${item.fontFamily}`;
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    const ctxWithSpacing = ctx as CanvasRenderingContext2D & { letterSpacing?: string };
    if (typeof ctxWithSpacing.letterSpacing === 'string' && item.letterSpacing !== 'normal') {
      const ls = Number.parseFloat(item.letterSpacing);
      if (Number.isFinite(ls)) {
        ctxWithSpacing.letterSpacing = `${ls * dpr}px`;
      }
    }
    const grad = ctx.createLinearGradient(0, top, 0, top + h);
    const n = Math.max(2, item.stops.length);
    item.stops.forEach((c, idx) => {
      grad.addColorStop(idx / (n - 1), c);
    });
    ctx.fillStyle = grad;
    ctx.fillText(item.text, x, top + h * 0.52);
    ctx.restore();
  }
}

function loadSvgMarkupAsImage(svgMarkup: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.decoding = 'async';
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error('Failed to rasterize stage overlay SVG'));
    img.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svgMarkup)}`;
  });
}

function drawForeignLayerToCanvas(
  ctx: CanvasRenderingContext2D,
  width: number,
  height: number,
  outW: number,
  outH: number,
  bodyHtml: HTMLElement,
  cssText: string
): Promise<void> {
  const serializer = new XMLSerializer();
  const serializedBody = serializer.serializeToString(bodyHtml);
  const safeCss = cssText.replace(/<\/style/gi, '<\\/style');
  const svgMarkup =
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}">` +
    `<defs><style type="text/css"><![CDATA[${safeCss}]]></style></defs>` +
    `<foreignObject x="0" y="0" width="100%" height="100%">${serializedBody}</foreignObject>` +
    `</svg>`;

  return loadSvgMarkupAsImage(svgMarkup).then((img) => {
    ctx.drawImage(img, 0, 0, outW, outH);
  });
}

export async function captureLiveStoryStage(
  options: CaptureLiveStoryStageOptions
): Promise<HTMLCanvasElement> {
  const { rootEl, overlayEl, scrimEl, captureWebgl, maxDpr = 2 } = options;
  const rootRect = rootEl.getBoundingClientRect();
  const width = Math.max(1, Math.round(rootRect.width));
  const height = Math.max(1, Math.round(rootRect.height));
  const dpr = Math.min(maxDpr, Math.max(1, window.devicePixelRatio || 1));
  const outW = Math.round(width * dpr);
  const outH = Math.round(height * dpr);

  const outCanvas = document.createElement('canvas');
  outCanvas.width = outW;
  outCanvas.height = outH;
  const ctx = outCanvas.getContext('2d');
  if (!ctx) {
    throw new Error('2D canvas context unavailable');
  }

  // 1. Solid obsidian backdrop matching live root background
  const rootCs = window.getComputedStyle(rootEl);
  ctx.fillStyle = rootCs.backgroundColor || '#03050a';
  ctx.fillRect(0, 0, outW, outH);

  // 2. Live Three.js WebGL stage (synchronously rendered so framebuffer is populated)
  const glCanvas =
    captureWebgl?.() ?? rootEl.querySelector<HTMLCanvasElement>('[class*="stageCanvas"] canvas');
  if (glCanvas && glCanvas.width > 0 && glCanvas.height > 0) {
    const glRect = glCanvas.getBoundingClientRect();
    const dx = (glRect.left - rootRect.left) * dpr;
    const dy = (glRect.top - rootRect.top) * dpr;
    const dw = Math.max(1, glRect.width) * dpr;
    const dh = Math.max(1, glRect.height) * dpr;
    ctx.drawImage(glCanvas, dx, dy, dw, dh);
  }

  // 3. Any live 2D canvases inside stageOverlay (e.g. Act 01 FirstLightLiquidCanvas)
  const overlayCanvases = Array.from(overlayEl.querySelectorAll('canvas'));
  let drewOverlayCanvas = false;
  for (const c of overlayCanvases) {
    if (c.width === 0 || c.height === 0) continue;
    const cCs = window.getComputedStyle(c);
    if (cCs.display === 'none' || cCs.visibility === 'hidden' || Number(cCs.opacity) === 0) continue;
    const cRect = c.getBoundingClientRect();
    if (cRect.width <= 0 || cRect.height <= 0) continue;
    ctx.save();
    ctx.globalAlpha = Number(cCs.opacity) || 1;
    ctx.drawImage(
      c,
      (cRect.left - rootRect.left) * dpr,
      (cRect.top - rootRect.top) * dpr,
      cRect.width * dpr,
      cRect.height * dpr
    );
    ctx.restore();
    drewOverlayCanvas = true;
  }

  // 4. Frozen-frame DOM + inline SVG + inlined <img> overlay via XHTML foreignObject
  const cssText = collectAccessibleCssText();
  const cssVars = collectResolvedCssVars([document.documentElement, document.body, rootEl]);

  const wrapper = document.createElementNS('http://www.w3.org/1999/xhtml', 'div') as HTMLDivElement;
  wrapper.setAttribute('xmlns', 'http://www.w3.org/1999/xhtml');
  wrapper.className = rootEl.className;
  const sceneAttr = rootEl.getAttribute('data-story-scene');
  if (sceneAttr) wrapper.setAttribute('data-story-scene', sceneAttr);
  const themeAttr = document.documentElement.getAttribute('data-theme');
  if (themeAttr) wrapper.setAttribute('data-theme', themeAttr);
  wrapper.setAttribute(
    'style',
    `${cssVars};position:relative;width:${width}px;height:${height}px;min-height:${height}px;max-height:${height}px;overflow:hidden;background:transparent;font-family:${rootCs.fontFamily};color:${rootCs.color};`
  );

  // Include ambient stageScrim behind stageOverlay when no full-bleed 2D canvas already covers it
  if (scrimEl && !drewOverlayCanvas) {
    const scrimCs = window.getComputedStyle(scrimEl);
    const scrimClone = document.createElementNS('http://www.w3.org/1999/xhtml', 'div') as HTMLDivElement;
    scrimClone.setAttribute(
      'style',
      `position:absolute;inset:0;pointer-events:none;background:${scrimCs.backgroundImage};opacity:${scrimCs.opacity};`
    );
    wrapper.appendChild(scrimClone);
  }

  // Clone stageOverlay positioned at its exact live viewport rect for 0.0px WebGL alignment
  const overlayRect = overlayEl.getBoundingClientRect();
  const overlayCs = window.getComputedStyle(overlayEl);
  const overlayClone = overlayEl.cloneNode(true) as HTMLElement;
  const gradientTexts = syncClonedSubtreeForSnapshot(overlayEl, overlayClone);
  overlayClone.style.position = 'absolute';
  overlayClone.style.left = `${overlayRect.left - rootRect.left}px`;
  overlayClone.style.top = `${overlayRect.top - rootRect.top}px`;
  overlayClone.style.width = `${overlayRect.width}px`;
  overlayClone.style.height = `${overlayRect.height}px`;
  overlayClone.style.margin = '0';
  overlayClone.style.padding = overlayCs.padding;
  overlayClone.style.boxSizing = 'border-box';
  wrapper.appendChild(overlayClone);

  await drawForeignLayerToCanvas(ctx, width, height, outW, outH, wrapper, cssText);
  drawGradientTextOverlays(ctx, gradientTexts, rootRect, dpr);
  return outCanvas;
}

export interface CaptureFocusedElementOptions {
  rootEl: HTMLElement;
  targetEl: HTMLElement;
  captureWebgl?: (() => HTMLCanvasElement | null) | null;
  paddingPx?: number;
  maxDpr?: number;
}

/**
 * Captures a single in-stage card/artifact (e.g. Act 06 Optical Ledger receipt)
 * composited cleanly over its matching WebGL backdrop crop with balanced obsidian margin.
 */
export async function captureFocusedElement(
  options: CaptureFocusedElementOptions
): Promise<HTMLCanvasElement> {
  const { rootEl, targetEl, captureWebgl, paddingPx = 40, maxDpr = 2 } = options;
  const targetRect = targetEl.getBoundingClientRect();
  const width = Math.max(1, Math.round(targetRect.width + paddingPx * 2));
  const height = Math.max(1, Math.round(targetRect.height + paddingPx * 2));
  const dpr = Math.min(maxDpr, Math.max(1, window.devicePixelRatio || 1));
  const outW = Math.round(width * dpr);
  const outH = Math.round(height * dpr);

  const outCanvas = document.createElement('canvas');
  outCanvas.width = outW;
  outCanvas.height = outH;
  const ctx = outCanvas.getContext('2d');
  if (!ctx) {
    throw new Error('2D canvas context unavailable');
  }

  const rootCs = window.getComputedStyle(rootEl);
  ctx.fillStyle = rootCs.backgroundColor || '#03050a';
  ctx.fillRect(0, 0, outW, outH);

  // Crop the live Three.js backdrop aligned directly behind the focused card
  const glCanvas =
    captureWebgl?.() ?? rootEl.querySelector<HTMLCanvasElement>('[class*="stageCanvas"] canvas');
  if (glCanvas && glCanvas.width > 0 && glCanvas.height > 0) {
    const glRect = glCanvas.getBoundingClientRect();
    if (glRect.width > 0 && glRect.height > 0) {
      const originX = targetRect.left - paddingPx;
      const originY = targetRect.top - paddingPx;
      const dx = (glRect.left - originX) * dpr;
      const dy = (glRect.top - originY) * dpr;
      ctx.drawImage(glCanvas, dx, dy, glRect.width * dpr, glRect.height * dpr);
    }
  }

  const cssText = collectAccessibleCssText();
  const cssVars = collectResolvedCssVars([document.documentElement, document.body, rootEl]);

  const wrapper = document.createElementNS('http://www.w3.org/1999/xhtml', 'div') as HTMLDivElement;
  wrapper.setAttribute('xmlns', 'http://www.w3.org/1999/xhtml');
  wrapper.className = rootEl.className;
  const sceneAttr = rootEl.getAttribute('data-story-scene');
  if (sceneAttr) wrapper.setAttribute('data-story-scene', sceneAttr);
  const themeAttr = document.documentElement.getAttribute('data-theme');
  if (themeAttr) wrapper.setAttribute('data-theme', themeAttr);
  wrapper.setAttribute(
    'style',
    `${cssVars};position:relative;width:${width}px;height:${height}px;min-height:${height}px;max-height:${height}px;overflow:hidden;background:transparent;font-family:${rootCs.fontFamily};color:${rootCs.color};`
  );

  // Clone target element with exact computed dimensions centered inside paddingPx
  const targetClone = targetEl.cloneNode(true) as HTMLElement;
  const gradientTexts = syncClonedSubtreeForSnapshot(targetEl, targetClone);
  targetClone.style.position = 'absolute';
  targetClone.style.left = `${paddingPx}px`;
  targetClone.style.top = `${paddingPx}px`;
  targetClone.style.width = `${targetRect.width}px`;
  targetClone.style.height = `${targetRect.height}px`;
  targetClone.style.margin = '0';
  wrapper.appendChild(targetClone);

  await drawForeignLayerToCanvas(ctx, width, height, outW, outH, wrapper, cssText);

  // Composite any inner 2D canvases (e.g. Optical Ledger rising bokeh canvas) softly on top
  const innerCanvases = Array.from(targetEl.querySelectorAll('canvas'));
  for (const c of innerCanvases) {
    if (c.width === 0 || c.height === 0) continue;
    const cCs = window.getComputedStyle(c);
    if (cCs.display === 'none' || cCs.visibility === 'hidden' || Number(cCs.opacity) === 0) continue;
    const cRect = c.getBoundingClientRect();
    if (cRect.width <= 0 || cRect.height <= 0) continue;
    ctx.save();
    ctx.globalAlpha = Number(cCs.opacity) || 1;
    ctx.globalCompositeOperation = 'lighter';
    ctx.drawImage(
      c,
      (cRect.left - targetRect.left + paddingPx) * dpr,
      (cRect.top - targetRect.top + paddingPx) * dpr,
      cRect.width * dpr,
      cRect.height * dpr
    );
    ctx.restore();
  }

  const fakeOriginRect = new DOMRect(
    targetRect.left - paddingPx,
    targetRect.top - paddingPx,
    width,
    height
  );
  drawGradientTextOverlays(ctx, gradientTexts, fakeOriginRect, dpr);
  return outCanvas;
}
