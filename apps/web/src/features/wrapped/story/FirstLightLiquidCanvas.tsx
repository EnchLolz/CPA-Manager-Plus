import { useEffect, useRef, type RefObject } from 'react';
import type { FirstLightTimelineLayout } from './firstLightTimeline';

export interface FirstLightLiquidCanvasProps {
  timeline: FirstLightTimelineLayout;
  hoveredDate: string | null;
  replayNonce: number;
  reducedMotion: boolean;
  exiting?: boolean;
  handoffPeakRef?: RefObject<{ x: number; y: number } | null>;
  className?: string;
}

interface LiquidParticle {
  u: number;
  x: number;
  y: number;
  vx: number;
  vy: number;
  homeYFrac: number;
  radius: number;
  alpha: number;
  phase: number;
  speed: number;
  isAmber: boolean;
  isFirst: boolean;
  isRising: boolean;
  awakened: number;
}

interface CometSample {
  x: number;
  y: number;
  amber: number;
}

function clamp(v: number, lo: number, hi: number): number {
  return v < lo ? lo : v > hi ? hi : v;
}

function lerp(a: number, b: number, t: number): number {
  return a + (b - a) * t;
}

function smoothstep(edge0: number, edge1: number, x: number): number {
  if (edge0 === edge1) return x < edge0 ? 0 : 1;
  const t = clamp((x - edge0) / (edge1 - edge0), 0, 1);
  return t * t * (3 - 2 * t);
}

/**
 * Act 01 · 60fps Full-Bleed Liquid Aurora Silk & Magnetic Stardust Particle Engine.
 * Renders across 100vw with organic tapered mountain shoulders and feathered horizon fade
 * so the luminous ridge dissolves seamlessly into the night cosmos without hard side edges,
 * while data coordinates stay pixel-aligned to the bottom timeline anchors.
 */
export function FirstLightLiquidCanvas({
  timeline,
  hoveredDate,
  replayNonce,
  reducedMotion,
  exiting = false,
  handoffPeakRef,
  className,
}: FirstLightLiquidCanvasProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const hoveredDateRef = useRef<string | null>(hoveredDate);
  const exitingRef = useRef<boolean>(exiting);
  useEffect(() => {
    hoveredDateRef.current = hoveredDate;
  }, [hoveredDate]);
  useEffect(() => {
    exitingRef.current = exiting;
  }, [exiting]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    const needles = timeline.needles;
    if (needles.length === 0) return;

    const firstN = timeline.firstNeedle ?? needles[0];
    const peakN = timeline.peakNeedle ?? needles[0];
    const minXPct = timeline.horizonStartPct;
    const maxXPct = Math.max(minXPct + 0.01, timeline.horizonEndPct);
    const spanXPct = maxXPct - minXPct;
    const toU = (xPct: number) =>
      timeline.isSingleDay ? 0.5 : clamp((xPct - minXPct) / spanXPct, 0, 1);
    const firstU = toU(firstN.xPct);
    const peakU = toU(peakN.xPct);

    // Precompute smooth terrain height samples (0..1) along u in [0, 1] with natural quiet valleys
    const SAMPLES = 180;
    const EDGE_EXTEND = 0.18;
    const heightField = new Float32Array(SAMPLES + 1);
    const needlePts = needles.map((n) => ({
      u: toU(n.xPct),
      h: n.heightPct / 100,
    }));

    const sampleFieldH = (u: number): number => {
      if (needlePts.length === 1) {
        return needlePts[0].h * Math.exp(-Math.pow((u - 0.5) * 16, 2));
      }
      const rightIdx = needlePts.findIndex((p) => p.u >= u);
      if (rightIdx === -1) return needlePts[needlePts.length - 1].h;
      if (rightIdx === 0) return needlePts[0].h;
      const l = needlePts[rightIdx - 1];
      const r = needlePts[rightIdx];
      const span = Math.max(0.0001, r.u - l.u);
      const localT = (u - l.u) / span;
      const smooth = 0.5 - 0.5 * Math.cos(localT * Math.PI);
      let h = lerp(l.h, r.h, smooth);
      if (span > 0.038) {
        const valley = Math.sin(localT * Math.PI) * Math.min(0.84, (span - 0.03) * 12);
        h *= Math.max(0.12, 1 - valley);
      }
      return h;
    };

    for (let i = 0; i <= SAMPLES; i++) {
      heightField[i] = sampleFieldH(i / SAMPLES);
    }

    // Organic tapered mountain foothills beyond u=0 and u=1 so both sides dissolve gently into night
    const fastFieldH = (u: number): number => {
      if (timeline.isSingleDay) {
        return needlePts[0].h * Math.exp(-Math.pow((u - 0.5) * 14, 2));
      }
      if (u < 0) {
        const d = -u / 0.068;
        return heightField[0] * Math.exp(-d * d);
      }
      if (u > 1) {
        const d = (u - 1) / 0.068;
        return heightField[SAMPLES] * Math.exp(-d * d);
      }
      const f = u * SAMPLES;
      const idx = Math.floor(f);
      const next = Math.min(SAMPLES, idx + 1);
      return lerp(heightField[idx], heightField[next], f - idx);
    };

    // Smooth Gaussian edge alpha for particles drifting beyond [0, 1]
    const edgeMistFade = (u: number): number => {
      if (timeline.isSingleDay) return 1;
      if (u < 0) {
        const d = -u / 0.072;
        return Math.exp(-d * d);
      }
      if (u > 1) {
        const d = (u - 1) / 0.072;
        return Math.exp(-d * d);
      }
      return 1;
    };

    // Deterministic PRNG for zero-flicker organic stardust distribution
    let seed = 20261104;
    const rand = () => {
      seed = (seed * 1664525 + 1013904223) >>> 0;
      return seed / 4294967296;
    };

    const PARTICLE_COUNT = 1140;
    const particles: LiquidParticle[] = [];
    for (let i = 0; i < PARTICLE_COUNT; i++) {
      const isRising = i < 160;
      const isPeakEmber = i < 72 && !timeline.isSingleDay;
      const isFirstCluster = i >= 72 && i < 130;
      const isShoulderMist = !timeline.isSingleDay && i >= PARTICLE_COUNT - 110;
      let u: number;
      if (isPeakEmber) {
        u = clamp(peakU + (rand() - 0.5) * 0.075, 0.01, 0.99);
      } else if (isFirstCluster) {
        // Allow gentle mist spillover past the left edge of first day (no hard wall)
        u = firstU + (rand() - 0.5) * 0.07;
      } else if (timeline.isSingleDay) {
        u = clamp(0.5 + (rand() - 0.5) * 0.16, 0, 1);
      } else if (isShoulderMist) {
        const onLeft = i % 2 === 0;
        const offset = Math.pow(rand(), 1.45) * EDGE_EXTEND;
        u = onLeft ? -offset : 1 + offset;
      } else {
        u = rand();
      }

      const peakNear = !timeline.isSingleDay && Math.abs(u - peakU) < 0.036;
      const firstNear = Math.abs(u - firstU) < 0.028;
      particles.push({
        u,
        x: 0,
        y: 0,
        vx: 0,
        vy: 0,
        homeYFrac: isRising ? 0.45 + rand() * 0.55 : Math.pow(rand(), 0.55),
        radius: isPeakEmber
          ? 1.1 + rand() * 1.9
          : isFirstCluster
            ? 0.95 + rand() * 1.65
            : isShoulderMist
              ? 0.55 + rand() * 1.05
              : 0.65 + rand() * 1.35,
        alpha: isRising
          ? 0.45 + rand() * 0.45
          : isShoulderMist
            ? 0.22 + rand() * 0.42
            : 0.24 + rand() * 0.58,
        phase: rand() * Math.PI * 2,
        speed: 0.35 + rand() * 0.95,
        isAmber: isPeakEmber || (peakNear && rand() > 0.28),
        isFirst: isFirstCluster || (firstNear && rand() > 0.45),
        isRising,
        awakened: reducedMotion ? 1 : 0,
      });
    }

    const cometTrail: CometSample[] = [];
    const MAX_TRAIL = 54;

    let cssW = 0;
    let cssH = 0;
    let fieldW = 0;
    let dpr = 1;
    let initializedPositions = false;

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      const parentRect = canvas.parentElement?.getBoundingClientRect();
      cssW = Math.max(1, rect.width);
      cssH = Math.max(1, rect.height);
      fieldW = Math.max(1, parentRect ? parentRect.width : cssW);
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.round(cssW * dpr);
      canvas.height = Math.round(cssH * dpr);
    };
    resize();

    const ro = new ResizeObserver(resize);
    ro.observe(canvas);
    if (canvas.parentElement) ro.observe(canvas.parentElement);

    let rafId = 0;
    const startMs = performance.now();
    let prevMs = startMs;
    let smoothHoverX: number | null = null;
    let smoothHoverStrength = 0;
    let exitStartMs: number | null = null;

    const renderFrame = (nowMs: number) => {
      const dt = Math.min(0.05, Math.max(0.001, (nowMs - prevMs) / 1000));
      prevMs = nowMs;
      const t = reducedMotion ? 10.0 : (nowMs - startMs) / 1000;

      if (exitingRef.current && !reducedMotion) {
        if (exitStartMs === null) exitStartMs = nowMs;
      } else {
        exitStartMs = null;
      }
      const exitP = exitStartMs !== null ? clamp((nowMs - exitStartMs) / 510, 0, 1) : 0;
      const exitEase = exitP * exitP;
      const ribbonExitFade = 1 - smoothstep(0, 0.85, exitP);

      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, cssW, cssH);

      // Align data range [minXPct..maxXPct] cleanly to centered parent .firstLightCinemaField
      const fieldLeft = (cssW - fieldW) * 0.5;
      const leftX = fieldLeft + (minXPct / 100) * fieldW;
      const rightX = fieldLeft + (maxXPct / 100) * fieldW;
      const spanW = Math.max(1, rightX - leftX);
      const horizonY = cssH * 0.72;
      const maxPeakH = cssH * 0.54;
      const reflectH = cssH - horizonY;

      const uToX = (u: number) => (timeline.isSingleDay ? cssW * 0.5 : leftX + u * spanW);
      const firstX = uToX(firstU);
      const peakX = uToX(peakU);
      if (handoffPeakRef && (exitStartMs === null || handoffPeakRef.current === null)) {
        const rect = canvas.getBoundingClientRect();
        handoffPeakRef.current = {
          x: rect.left + peakX,
          y: rect.top + horizonY - fastFieldH(peakU) * maxPeakH,
        };
      }

      // Slow, velvety 5.0s choreography:
      // [0.00 .. 1.05s] Luminous comet falls in arc from center core -> First Light horizon
      // [1.05 .. 2.15s] Breathless pause: ONLY First Light nebula & ripples glow
      // [2.15 .. 4.75s] Comet glides along mountain spline awakening silk ribbons & particles
      // [4.75s+]        Alive breathing silk waves + slow 6.2s crest wave + magnetic hover swirl
      const sweepRaw = clamp((t - 2.15) / 2.6, 0, 1);
      const sweepEase = sweepRaw * sweepRaw * (3 - 2 * sweepRaw);
      const sweepU = reducedMotion
        ? 1.24
        : sweepRaw <= 0
          ? t >= 1.02
            ? 0.02
            : -0.05
          : sweepEase * 1.22;

      const pulseU = t > 4.9 ? (((t - 4.9) % 6.2) / 6.2) * 1.48 - 0.24 : -0.45;

      // Resolve active hovered needle for magnetic attraction only once the mountain sweep has completed
      const activeDate = !exitingRef.current && (reducedMotion || sweepU >= 0.98) ? hoveredDateRef.current : null;
      const activeNeedle = activeDate ? needles.find((n) => n.date === activeDate) ?? null : null;
      const targetHoverX = activeNeedle ? fieldLeft + (activeNeedle.xPct / 100) * fieldW : null;
      const targetHoverY = activeNeedle
        ? horizonY - (activeNeedle.heightPct / 100) * maxPeakH
        : horizonY;
      if (targetHoverX !== null) {
        smoothHoverX = smoothHoverX === null ? targetHoverX : lerp(smoothHoverX, targetHoverX, Math.min(1, dt * 16));
        smoothHoverStrength = lerp(smoothHoverStrength, 1, Math.min(1, dt * 12));
      } else {
        smoothHoverStrength = lerp(smoothHoverStrength, 0, Math.min(1, dt * 8));
        if (smoothHoverStrength < 0.01) smoothHoverX = null;
      }

      if (!initializedPositions) {
        initializedPositions = true;
        for (const p of particles) {
          p.x = uToX(p.u);
          p.y = horizonY - fastFieldH(p.u) * maxPeakH * p.homeYFrac * (reducedMotion ? 1 : 0.08);
        }
      }

      ctx.save();
      ctx.globalCompositeOperation = 'lighter';

      // -------------------------------------------------------------------
      // 0. ACT 00 -> ACT 01 INHERITED CENTER STAR-CORE & ANAMORPHIC BLADE
      // -------------------------------------------------------------------
      if (!reducedMotion && t < 0.72 && exitP === 0) {
        const coreX = cssW * 0.5;
        const coreY = cssH * 0.34;
        const bladeEnv = Math.sin(clamp(t / 0.58, 0, 1) * Math.PI);
        const bladeHalfW = lerp(46, Math.min(440, cssW * 0.38), clamp(t / 0.34, 0, 1));

        // Wide velvety horizontal anamorphic lens blade announcing the diving star
        const bladeGrad = ctx.createLinearGradient(coreX - bladeHalfW, coreY, coreX + bladeHalfW, coreY);
        bladeGrad.addColorStop(0, 'rgba(59, 130, 246, 0)');
        bladeGrad.addColorStop(0.28, `rgba(147, 197, 253, ${0.28 * bladeEnv})`);
        bladeGrad.addColorStop(0.5, `rgba(240, 249, 255, ${0.78 * bladeEnv})`);
        bladeGrad.addColorStop(0.72, `rgba(147, 197, 253, ${0.28 * bladeEnv})`);
        bladeGrad.addColorStop(1, 'rgba(59, 130, 246, 0)');
        ctx.fillStyle = bladeGrad;
        ctx.fillRect(coreX - bladeHalfW, coreY - 1.1, bladeHalfW * 2, 2.2);

        // Contracting gravitational halo (anticipation before dive!)
        const ringP = clamp(t / 0.38, 0, 1);
        if (ringP < 1) {
          const rCur = lerp(64, 8, ringP * ringP);
          ctx.strokeStyle = `rgba(147, 197, 253, ${(1 - ringP) * 0.42})`;
          ctx.lineWidth = 1.15;
          ctx.beginPath();
          ctx.arc(coreX, coreY, rCur, 0, Math.PI * 2);
          ctx.stroke();
        }
      }

      // -------------------------------------------------------------------
      // 1. FEATHERED INFINITE HORIZON RAIL & FIRST-LIGHT RIPPLES + FLARE
      // -------------------------------------------------------------------
      const railReveal = (reducedMotion ? 1 : smoothstep(1.9, 4.5, t)) * ribbonExitFade;
      if (railReveal > 0.004) {
        const railOvershoot = Math.max(120, fieldW * 0.22);
        const targetStart = Math.max(0, leftX - railOvershoot);
        const targetEnd = Math.min(cssW, rightX + railOvershoot);
        const railStart = lerp(firstX - 36, targetStart, railReveal);
        const railEnd = lerp(firstX + 36, targetEnd, railReveal);
        const railSpan = Math.max(1, railEnd - railStart);
        const railGrad = ctx.createLinearGradient(railStart, horizonY, railEnd, horizonY);
        railGrad.addColorStop(0, 'rgba(96, 165, 250, 0)');
        railGrad.addColorStop(0.14, 'rgba(96, 165, 250, 0.14)');
        railGrad.addColorStop(0.28, 'rgba(147, 197, 253, 0.36)');
        railGrad.addColorStop(0.5, 'rgba(219, 234, 254, 0.5)');
        railGrad.addColorStop(0.72, 'rgba(147, 197, 253, 0.36)');
        railGrad.addColorStop(0.86, 'rgba(96, 165, 250, 0.14)');
        railGrad.addColorStop(1, 'rgba(96, 165, 250, 0)');
        ctx.fillStyle = railGrad;
        ctx.fillRect(railStart, horizonY - 0.5, railSpan, 1.15);
      }

      // First Light gentle volumetric glow, vertical dawn pillar & triple concentric ripples
      const impactAge = t - 1.04;
      if (impactAge >= 0 && ribbonExitFade > 0.01) {
        const firstGlowAlpha = (reducedMotion ? 0.5 : smoothstep(0, 0.9, impactAge) * 0.56) * ribbonExitFade;
        const firstBeaconH = fastFieldH(firstU) * maxPeakH;

        const nebulaR = Math.max(108, firstBeaconH * 1.2);
        const nebGrad = ctx.createRadialGradient(
          firstX,
          horizonY - firstBeaconH * 0.35,
          2,
          firstX,
          horizonY - firstBeaconH * 0.35,
          nebulaR
        );
        nebGrad.addColorStop(0, `rgba(235, 246, 255, ${0.4 * firstGlowAlpha})`);
        nebGrad.addColorStop(0.32, `rgba(147, 197, 253, ${0.18 * firstGlowAlpha})`);
        nebGrad.addColorStop(0.7, `rgba(37, 128, 255, ${0.05 * firstGlowAlpha})`);
        nebGrad.addColorStop(1, 'rgba(10, 94, 255, 0)');
        ctx.fillStyle = nebGrad;
        ctx.beginPath();
        ctx.arc(firstX, horizonY - firstBeaconH * 0.35, nebulaR, 0, Math.PI * 2);
        ctx.fill();

        // Thin horizontal anamorphic lens flare blade on ignition
        const flareEnv = reducedMotion
          ? 0.24
          : impactAge < 1.6
            ? Math.sin(clamp(impactAge / 1.6, 0, 1) * Math.PI) * 0.86 + 0.24
            : 0.24;
        const flareHalfW = lerp(42, Math.min(260, fieldW * 0.26), clamp(impactAge / 0.85, 0, 1));
        const flGrad = ctx.createLinearGradient(firstX - flareHalfW, horizonY, firstX + flareHalfW, horizonY);
        flGrad.addColorStop(0, 'rgba(96, 165, 250, 0)');
        flGrad.addColorStop(0.36, `rgba(191, 219, 254, ${0.32 * flareEnv})`);
        flGrad.addColorStop(0.5, `rgba(255, 255, 255, ${0.84 * flareEnv})`);
        flGrad.addColorStop(0.64, `rgba(191, 219, 254, ${0.32 * flareEnv})`);
        flGrad.addColorStop(1, 'rgba(96, 165, 250, 0)');
        ctx.fillStyle = flGrad;
        ctx.fillRect(firstX - flareHalfW, horizonY - 1, flareHalfW * 2, 2);

        // Gossamer vertical dawn light pillar rising softly on First Light ignition
        if (!reducedMotion && impactAge < 2.2) {
          const pillarEnv = Math.sin(clamp(impactAge / 2.2, 0, 1) * Math.PI);
          const pillarH = lerp(24, cssH * 0.62, 1 - Math.pow(1 - clamp(impactAge / 0.85, 0, 1), 3));
          const pBeamGrad = ctx.createLinearGradient(firstX, horizonY, firstX, horizonY - pillarH);
          pBeamGrad.addColorStop(0, `rgba(224, 242, 254, ${0.42 * pillarEnv * ribbonExitFade})`);
          pBeamGrad.addColorStop(0.32, `rgba(147, 197, 253, ${0.18 * pillarEnv * ribbonExitFade})`);
          pBeamGrad.addColorStop(1, 'rgba(59, 130, 246, 0)');
          ctx.fillStyle = pBeamGrad;
          ctx.fillRect(firstX - 18, horizonY - pillarH, 36, pillarH);
        }

        // Three slow elliptical obsidian-water ripples expanding on impact
        if (!reducedMotion && impactAge < 2.8) {
          for (let rIdx = 0; rIdx < 3; rIdx++) {
            const localA = (impactAge - rIdx * 0.28) / 2.15;
            if (localA <= 0 || localA >= 1) continue;
            const e = 1 - Math.pow(1 - localA, 3);
            const rx = 14 + e * (135 + rIdx * 28);
            const ry = 4 + e * (26 + rIdx * 6);
            ctx.strokeStyle = `rgba(191, 219, 254, ${(1 - localA) * (0.44 - rIdx * 0.09) * ribbonExitFade})`;
            ctx.lineWidth = Math.max(0.75, 1.3 - rIdx * 0.22);
            ctx.beginPath();
            ctx.ellipse(firstX, horizonY, rx, ry, 0, 0, Math.PI * 2);
            ctx.stroke();
          }
        }
      }

      // Sole molten amber-gold radial nebula around Peak Day once comet passes it
      const peakUnlock = (reducedMotion ? 1 : smoothstep(peakU - 0.04, peakU + 0.06, sweepU)) * ribbonExitFade;
      if (!timeline.isSingleDay && peakUnlock > 0.005) {
        const peakH = fastFieldH(peakU) * maxPeakH;
        const glowR = Math.max(115, peakH * 0.76);
        const pGrad = ctx.createRadialGradient(
          peakX,
          horizonY - peakH * 0.56,
          2,
          peakX,
          horizonY - peakH * 0.56,
          glowR
        );
        pGrad.addColorStop(0, `rgba(254, 243, 199, ${0.34 * peakUnlock})`);
        pGrad.addColorStop(0.28, `rgba(251, 191, 36, ${0.18 * peakUnlock})`);
        pGrad.addColorStop(0.68, `rgba(245, 158, 11, ${0.045 * peakUnlock})`);
        pGrad.addColorStop(1, 'rgba(245, 158, 11, 0)');
        ctx.fillStyle = pGrad;
        ctx.beginPath();
        ctx.arc(peakX, horizonY - peakH * 0.56, glowR, 0, Math.PI * 2);
        ctx.fill();
      }

      // -------------------------------------------------------------------
      // 2. LAYERED SILK AURORA RIBBONS WITH ORGANIC TAPERED SHOULDERS
      // -------------------------------------------------------------------
      const drawSilkRibbons = (isMirror: boolean) => {
        if (timeline.isSingleDay) return;
        const layers = [
          { scale: 1.04, freq: 5.5, speed: 0.42, phase: 0.0, topRgb: '10, 94, 255', alpha: 0.16, strokeAlpha: 0.24 },
          { scale: 0.96, freq: 7.2, speed: -0.34, phase: 1.8, topRgb: '59, 130, 246', alpha: 0.18, strokeAlpha: 0.34 },
          { scale: 1.0, freq: 4.1, speed: 0.26, phase: 3.1, topRgb: '147, 197, 253', alpha: 0.14, strokeAlpha: 0.56 },
        ];

        const uStart = -EDGE_EXTEND;
        const maxVisibleU = clamp(sweepU, 0, 1 + EDGE_EXTEND);
        if (maxVisibleU <= 0.01) return;
        const totalUSpan = maxVisibleU - uStart;
        const steps = Math.max(24, Math.floor(totalUSpan * 145));
        if (ribbonExitFade <= 0.01) return;
        const mirrorScale = isMirror ? -0.38 : 1.0;
        const alphaMult = (isMirror ? 0.38 : 1.0) * ribbonExitFade;

        // Left shoulder awakens gently with First Light; right shoulder awakens as comet finishes
        const leftShoulderWake = reducedMotion ? 1 : smoothstep(1.05, 2.3, t);

        for (const layer of layers) {
          ctx.beginPath();
          ctx.moveTo(uToX(uStart), horizonY);
          for (let i = 0; i <= steps; i++) {
            const u = uStart + (i / steps) * totalUSpan;
            const x = uToX(u);
            const envReveal = u < 0 ? leftShoulderWake : smoothstep(sweepU + 0.01, sweepU - 0.08, u);
            const wave =
              Math.sin(u * Math.PI * layer.freq - t * layer.speed + layer.phase) * 0.055 +
              Math.cos(u * Math.PI * (layer.freq * 1.6) + t * layer.speed * 0.7) * 0.025;
            const baseH = fastFieldH(u);
            const h = baseH * layer.scale * (1 + wave) * maxPeakH * envReveal;
            const y = horizonY - h * mirrorScale;
            ctx.lineTo(x, y);
          }
          ctx.lineTo(uToX(maxVisibleU), horizonY);
          ctx.closePath();

          const fillGrad = ctx.createLinearGradient(
            0,
            isMirror ? horizonY + reflectH * 0.85 : horizonY - maxPeakH,
            0,
            horizonY
          );
          fillGrad.addColorStop(0, `rgba(${layer.topRgb}, ${layer.alpha * alphaMult})`);
          fillGrad.addColorStop(0.62, `rgba(${layer.topRgb}, ${layer.alpha * 0.35 * alphaMult})`);
          fillGrad.addColorStop(1, `rgba(${layer.topRgb}, 0)`);
          ctx.fillStyle = fillGrad;
          ctx.fill();

          // Upper silk crest filament (fades cleanly to 0 alpha at both outer shoulders)
          if (!isMirror) {
            ctx.beginPath();
            for (let i = 0; i <= steps; i++) {
              const u = uStart + (i / steps) * totalUSpan;
              const x = uToX(u);
              const envReveal = u < 0 ? leftShoulderWake : smoothstep(sweepU + 0.01, sweepU - 0.08, u);
              const wave =
                Math.sin(u * Math.PI * layer.freq - t * layer.speed + layer.phase) * 0.055 +
                Math.cos(u * Math.PI * (layer.freq * 1.6) + t * layer.speed * 0.7) * 0.025;
              const h = fastFieldH(u) * layer.scale * (1 + wave) * maxPeakH * envReveal;
              const y = horizonY - h;
              if (i === 0) ctx.moveTo(x, y);
              else ctx.lineTo(x, y);
            }
            const xStart = uToX(-EDGE_EXTEND);
            const xEnd = uToX(1 + EDGE_EXTEND);
            const mapStop = (u: number) => clamp((u + EDGE_EXTEND) / (1 + 2 * EDGE_EXTEND), 0, 1);
            const strokeGrad = ctx.createLinearGradient(xStart, horizonY, xEnd, horizonY);
            strokeGrad.addColorStop(0, 'rgba(147, 197, 253, 0)');
            strokeGrad.addColorStop(mapStop(-0.04), `rgba(191, 219, 254, ${layer.strokeAlpha * 0.45})`);
            strokeGrad.addColorStop(mapStop(0.0), `rgba(219, 234, 254, ${layer.strokeAlpha})`);
            strokeGrad.addColorStop(mapStop(clamp(peakU - 0.07, 0.05, 0.9)), `rgba(${layer.topRgb}, ${layer.strokeAlpha})`);
            strokeGrad.addColorStop(mapStop(clamp(peakU, 0.06, 0.94)), `rgba(251, 191, 36, ${layer.strokeAlpha * 1.25})`);
            strokeGrad.addColorStop(mapStop(clamp(peakU + 0.07, 0.08, 0.96)), `rgba(${layer.topRgb}, ${layer.strokeAlpha})`);
            strokeGrad.addColorStop(mapStop(1.0), `rgba(191, 219, 254, ${layer.strokeAlpha * 0.8})`);
            strokeGrad.addColorStop(mapStop(1.05), `rgba(147, 197, 253, ${layer.strokeAlpha * 0.35})`);
            strokeGrad.addColorStop(1, 'rgba(147, 197, 253, 0)');
            ctx.strokeStyle = strokeGrad;
            ctx.lineWidth = layer.scale === 1.0 ? 1.5 : 1.0;
            ctx.stroke();
          }
        }

        // Travelling slow starlight crest shimmer (sky side only)
        if (!isMirror && pulseU > -0.18 && pulseU < 1.18) {
          const pStart = clamp(pulseU - 0.09, -EDGE_EXTEND, maxVisibleU);
          const pEnd = clamp(pulseU + 0.09, -EDGE_EXTEND, maxVisibleU);
          if (pEnd > pStart + 0.005) {
            ctx.beginPath();
            const segs = 28;
            for (let i = 0; i <= segs; i++) {
              const u = lerp(pStart, pEnd, i / segs);
              const x = uToX(u);
              const wave = Math.sin(u * Math.PI * 4.1 - t * 0.26 + 3.1) * 0.055;
              const h = fastFieldH(u) * (1 + wave) * maxPeakH;
              const y = horizonY - h;
              if (i === 0) ctx.moveTo(x, y);
              else ctx.lineTo(x, y);
            }
            const pGrad = ctx.createLinearGradient(uToX(pStart), horizonY, uToX(pEnd), horizonY);
            pGrad.addColorStop(0, 'rgba(147, 197, 253, 0)');
            pGrad.addColorStop(0.5, 'rgba(255, 255, 255, 0.88)');
            pGrad.addColorStop(1, 'rgba(147, 197, 253, 0)');
            ctx.strokeStyle = pGrad;
            ctx.lineWidth = 2.3;
            ctx.stroke();
          }
        }
      };

      drawSilkRibbons(false);
      drawSilkRibbons(true);

      // -------------------------------------------------------------------
      // 3. 1,140 SPRING-PHYSICS LUMINOUS STARDUST PARTICLES + MAGNETIC HOVER
      // -------------------------------------------------------------------
      const magRadius = 118;
      for (let i = 0; i < particles.length; i++) {
        const p = particles[i];
        const targetAwake = reducedMotion
          ? 1
          : p.isFirst || p.u < 0
            ? smoothstep(1.0, 2.0, t)
            : smoothstep(p.u - 0.02, p.u + 0.06, sweepU);

        // Soft upward burst the moment the comet wakes them
        if (targetAwake > 0.15 && p.awakened <= 0.15 && !reducedMotion) {
          p.vy -= 18 + (p.isAmber ? 22 : 12) * p.homeYFrac;
        }
        p.awakened = lerp(p.awakened, targetAwake, Math.min(1, dt * 6));
        if (p.awakened < 0.01) continue;

        const baseX = uToX(p.u);
        const ridgeH = fastFieldH(p.u) * maxPeakH;
        const harmonic =
          Math.sin(t * p.speed + p.phase) * (p.isRising ? 14 : 6.5) +
          Math.cos(t * 0.45 + p.u * 11) * 4;

        let targetX = baseX + Math.sin(t * 0.55 + p.phase) * (p.isRising ? 10 : 4.5);
        let targetY: number;

        if (p.isRising) {
          const riseCycle = ((t * (0.14 + (p.speed % 0.12)) + p.phase) % 1 + 1) % 1;
          const headroom = Math.max(24, horizonY - ridgeH * 0.6 - 14);
          const maxRise = Math.min(p.isAmber ? 116 : 82, headroom);
          targetY = horizonY - ridgeH * 0.55 - riseCycle * maxRise;
        } else {
          targetY = horizonY - ridgeH * p.homeYFrac * p.awakened + harmonic;
        }

        // Magnetic swirl toward hovered day's glowing summit
        let magBoost = 0;
        if (smoothHoverX !== null && smoothHoverStrength > 0.02 && !p.isRising) {
          const dx = smoothHoverX - p.x;
          const dy = targetHoverY - p.y;
          const dist = Math.hypot(dx, dy);
          if (dist < magRadius) {
            const pull = (1 - dist / magRadius) * smoothHoverStrength;
            magBoost = pull;
            const angle = Math.atan2(dy, dx);
            targetX = lerp(targetX, smoothHoverX + Math.cos(angle + 1.15) * (12 + dist * 0.22), pull * 0.72);
            targetY = lerp(targetY, targetHoverY + Math.sin(angle + 1.15) * (12 + dist * 0.22), pull * 0.72);
          }
        }

        // Act 01 -> Act 02 exit lift: stardust breaks free and spirals inward toward screen center
        if (exitP > 0) {
          const vortexCx = cssW * 0.5;
          const vortexCy = cssH * 0.42;
          const dx = vortexCx - p.x;
          const dy = vortexCy - p.y;
          const ang = Math.atan2(dy, dx);
          const dist = Math.hypot(dx, dy);
          const swirlAngle = ang + 0.62 * (1 - exitP * 0.4);
          const pullR = dist * Math.max(0.06, 1 - exitEase * 0.92);
          targetX = vortexCx - Math.cos(swirlAngle) * pullR;
          targetY = vortexCy - Math.sin(swirlAngle) * pullR;
        }

        // Critically damped spring integration
        const stiffness = exitP > 0 ? 18 + exitP * 14 : 7.5 + magBoost * 10;
        const damping = exitP > 0 ? 0.78 : 0.84;
        p.vx = (p.vx + (targetX - p.x) * stiffness * dt) * damping;
        p.vy = (p.vy + (targetY - p.y) * stiffness * dt) * damping;
        p.x += p.vx * dt * 6;
        p.y += p.vy * dt * 6;

        // Pulse boost when slow starlight wave passes
        const pulseProx = Math.exp(-Math.pow((p.u - pulseU) * 14, 2));
        const hoverDim =
          smoothHoverX !== null
            ? lerp(1, magBoost > 0.05 ? 1.35 : 0.44, smoothHoverStrength)
            : 1;

        let alpha = p.alpha * p.awakened * hoverDim * edgeMistFade(p.u) * (1 + pulseProx * 0.7 + magBoost * 0.5);
        if (p.isRising) {
          const riseCycle = ((t * (0.14 + (p.speed % 0.12)) + p.phase) % 1 + 1) % 1;
          alpha *= Math.sin(riseCycle * Math.PI);
        }
        alpha = clamp(alpha, 0, 0.96);
        if (alpha < 0.015) continue;

        const r = p.radius * (1 + pulseProx * 0.45 + magBoost * 0.4);
        if (p.isAmber) {
          ctx.fillStyle = `rgba(251, 191, 36, ${alpha})`;
        } else if (p.isFirst || pulseProx > 0.45 || magBoost > 0.4) {
          ctx.fillStyle = `rgba(232, 244, 255, ${alpha})`;
        } else {
          ctx.fillStyle = `rgba(116, 178, 255, ${alpha})`;
        }
        ctx.beginPath();
        ctx.arc(p.x, p.y, r, 0, Math.PI * 2);
        ctx.fill();

        // Subtle mirror reflection dot below horizon for prominent upper particles
        if (!p.isRising && i % 3 === 0 && p.y < horizonY) {
          const refY = horizonY + (horizonY - p.y) * 0.36;
          if (refY < cssH - 4) {
            const refAlpha = alpha * 0.22 * (1 - (refY - horizonY) / Math.max(1, reflectH));
            if (refAlpha > 0.01) {
              ctx.fillStyle = p.isAmber
                ? `rgba(251, 191, 36, ${refAlpha})`
                : `rgba(116, 178, 255, ${refAlpha})`;
              ctx.beginPath();
              ctx.arc(p.x, refY, r * 1.15, 0, Math.PI * 2);
              ctx.fill();
            }
          }
        }
      }

      // -------------------------------------------------------------------
      // 4. LUMINOUS FALLING & SWEEPING COMET WITH SILK RIBBON TAIL
      // -------------------------------------------------------------------
      if (!reducedMotion && t < 5.15 && exitP === 0) {
        let cx = firstX;
        let cy = horizonY;
        let amber = 0;
        let headAlpha = 1;

        if (t < 0.26) {
          // Inherited center star-core holds briefly & pulses before diving to 11月4日
          const hp = clamp(t / 0.26, 0, 1);
          cx = cssW * 0.5;
          cy = cssH * 0.34;
          headAlpha = 0.72 + Math.sin(hp * Math.PI) * 0.28;
        } else if (t < 1.1) {
          // Sweeping calligraphic S-dive from center core straight down to First Light
          const diveRaw = clamp((t - 0.26) / 0.84, 0, 1);
          const e = diveRaw * diveRaw * (3 - 2 * diveRaw);
          cx = lerp(cssW * 0.5, firstX, e) + Math.sin(e * Math.PI) * (cssW * 0.06);
          cy = lerp(cssH * 0.34, horizonY, e) - Math.sin(e * Math.PI) * 76;
          headAlpha = 1;
        } else if (t < 2.15) {
          const holdT = (t - 1.05) / 1.1;
          const firstH = fastFieldH(firstU) * maxPeakH;
          cx = firstX;
          cy = lerp(horizonY, horizonY - firstH, 1 - Math.pow(1 - clamp(holdT * 1.35, 0, 1), 3));
          headAlpha = 0.88 + 0.12 * Math.sin(holdT * Math.PI * 2);
        } else {
          const uClamped = clamp(sweepU, 0, 1 + EDGE_EXTEND * 0.55);
          cx = uToX(uClamped);
          cy = horizonY - fastFieldH(uClamped) * maxPeakH;
          amber = !timeline.isSingleDay ? Math.exp(-Math.pow((uClamped - peakU) * 14, 2)) : 0;
          headAlpha = clamp((5.15 - t) / 0.55, 0, 1);
        }

        cometTrail.unshift({ x: cx, y: cy, amber });
        if (cometTrail.length > MAX_TRAIL) cometTrail.pop();

        for (let i = 1; i < cometTrail.length; i++) {
          const a = cometTrail[i - 1];
          const b = cometTrail[i];
          const frac = 1 - i / cometTrail.length;
          const segAlpha = Math.pow(frac, 1.8) * 0.72 * headAlpha;
          ctx.strokeStyle =
            a.amber > 0.45
              ? `rgba(254, 215, 102, ${segAlpha})`
              : `rgba(186, 224, 255, ${segAlpha})`;
          ctx.lineWidth = Math.max(0.6, frac * 4.2);
          ctx.lineCap = 'round';
          ctx.beginPath();
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(b.x, b.y);
          ctx.stroke();
        }

        const cGrad = ctx.createRadialGradient(cx, cy, 0.5, cx, cy, 24);
        cGrad.addColorStop(0, `rgba(255, 255, 255, ${headAlpha})`);
        cGrad.addColorStop(
          0.35,
          amber > 0.45 ? `rgba(251, 191, 36, ${0.72 * headAlpha})` : `rgba(147, 197, 253, ${0.72 * headAlpha})`
        );
        cGrad.addColorStop(1, 'rgba(37, 128, 255, 0)');
        ctx.fillStyle = cGrad;
        ctx.beginPath();
        ctx.arc(cx, cy, 24, 0, Math.PI * 2);
        ctx.fill();
      }

      // -------------------------------------------------------------------
      // 5. MAGNETIC OPTICAL LASER BEAM + SUMMIT FOCUS HALO ON HOVER
      // -------------------------------------------------------------------
      if (smoothHoverX !== null && smoothHoverStrength > 0.02 && activeNeedle) {
        const isAmber = activeNeedle.isPeak && !timeline.isSingleDay;
        const hx = smoothHoverX;
        const hy = targetHoverY;

        const beamGrad = ctx.createLinearGradient(hx, 0, hx, cssH);
        if (isAmber) {
          beamGrad.addColorStop(0, 'rgba(251, 191, 36, 0)');
          beamGrad.addColorStop(0.28, `rgba(251, 191, 36, ${0.58 * smoothHoverStrength})`);
          beamGrad.addColorStop(0.72, `rgba(254, 243, 199, ${0.86 * smoothHoverStrength})`);
          beamGrad.addColorStop(1, 'rgba(245, 158, 11, 0)');
        } else {
          beamGrad.addColorStop(0, 'rgba(147, 197, 253, 0)');
          beamGrad.addColorStop(0.28, `rgba(147, 197, 253, ${0.58 * smoothHoverStrength})`);
          beamGrad.addColorStop(0.72, `rgba(235, 246, 255, ${0.86 * smoothHoverStrength})`);
          beamGrad.addColorStop(1, 'rgba(59, 130, 246, 0)');
        }
        ctx.fillStyle = beamGrad;
        ctx.fillRect(hx - 0.5, 0, 1.2, cssH);

        for (const [sy, rad] of [
          [hy, 18],
          [horizonY, 12],
        ] as const) {
          const sGrad = ctx.createRadialGradient(hx, sy, 0.5, hx, sy, rad);
          sGrad.addColorStop(0, `rgba(255, 255, 255, ${0.95 * smoothHoverStrength})`);
          sGrad.addColorStop(
            0.36,
            isAmber
              ? `rgba(251, 191, 36, ${0.66 * smoothHoverStrength})`
              : `rgba(147, 197, 253, ${0.66 * smoothHoverStrength})`
          );
          sGrad.addColorStop(1, 'rgba(37, 128, 255, 0)');
          ctx.fillStyle = sGrad;
          ctx.beginPath();
          ctx.arc(hx, sy, rad, 0, Math.PI * 2);
          ctx.fill();
        }
      }

      ctx.restore();
      rafId = window.requestAnimationFrame(renderFrame);
    };

    rafId = window.requestAnimationFrame(renderFrame);
    return () => {
      window.cancelAnimationFrame(rafId);
      ro.disconnect();
      if (handoffPeakRef) handoffPeakRef.current = null;
    };
  }, [handoffPeakRef, reducedMotion, replayNonce, timeline]);

  return     <canvas
      ref={canvasRef}
      data-first-light-canvas="true"
      className={className}
      aria-hidden="true"
    />;
}
