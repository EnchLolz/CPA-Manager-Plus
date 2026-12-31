import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import * as THREE from 'three';
import { EffectComposer } from 'three/examples/jsm/postprocessing/EffectComposer.js';
import { RenderPass } from 'three/examples/jsm/postprocessing/RenderPass.js';
import { UnrealBloomPass } from 'three/examples/jsm/postprocessing/UnrealBloomPass.js';
import { OutputPass } from 'three/examples/jsm/postprocessing/OutputPass.js';
import type { AudioEnergy } from './afterEnterScore';
import {
  createAttributionArcMaterial,
  createBokehOrbMaterial,
  createCometRibbonMaterial,
  createCosmicHorizonMaterial,
  createMachinedGlassPrismMaterial,
  createOrbitalTunerTrackMaterial,
  createOrbitalArcMaterial,
  createPrecisionLaserMaterial,
  create3DSilkWaveMaterial,
  createRingStardustMaterial,
  createSilkCrestFlareMaterial,
  createSilkCrestRibbonMaterial,
  createSingularityCoreMaterial,
  createSingularityFlashMaterial,
  createHorizonAxisMaterial,
  createSoftSparkMaterial,
  createSundialNeedleMaterial,
  createSupernovaCoreMaterial,
  createTheaterWashMaterial,
  createWarpConvergeMaterial,
  createWarpStarfieldMaterial,
} from './afterEnterShaders';
import {
  buildLedgerPerimeterStart,
  buildSilkCrestTopology,
  type SilkCrestPoint3,
} from './silkCrestGeometry';
import type {
  AfterEnterModel,
  AfterEnterRoleId,
  AfterEnterSceneId,
  KeycapMaterialId,
} from './storyModel';

export type ScaleLensId = 'total' | 'cache' | 'input' | 'output' | 'reasoning';
export type VisualDirectionId = 'prism' | 'orbital' | 'signal';

export interface AfterEnterStageProps {
  model: AfterEnterModel;
  scene: AfterEnterSceneId;
  /** Overarching visual direction: Optical Prism | Precision Orbit | Live Signal */
  visualDirection?: VisualDirectionId;
  /** 0..1 trigger progress during Act 00 start */
  keycapPress: number;
  /** A preview changes illumination only; only a committed lens changes the ring geometry. */
  scaleLens?: ScaleLensId;
  scalePreviewLens?: ScaleLensId | null;
  scaleRingHitRef?: RefObject<((x: number, y: number) => ScaleLensId | null) | null>;
  firstLightExitStartedAt?: number | null;
  firstLightPeakRef?: RefObject<{ x: number; y: number } | null>;
  /** Act 03: non-null once user clicks an orbit or model row to reveal real model shares */
  guessedModel?: string | null;
  /** Act 03: hovered candidate model (synced between 3D tilted orbits and index rows) */
  guessHoverModel?: string | null;
  /** Act 03: currently inspected/focused model after reveal */
  guessFocusModel?: string | null;
  /** Act 03: raycast hit-tester for direct hover/click on the 3D tilted orbits */
  guessHitRef?: RefObject<((x: number, y: number) => string | null) | null>;
  /** Act 03: open left orrery arena DOM rect so the 3D orbital tuner aligns cleanly */
  guessArenaRef?: RefObject<HTMLDivElement | null>;
  /** Act 03: 60fps imperative callback updating the optical lead-line from hovered 3D planet */
  guessTetherRef?: RefObject<((anchor: { x: number; y: number; color: string } | null) => void) | null>;
  /** Act 03: name of model currently auditioned via solo button */
  soloModelName?: string | null;
  /** Act 03: incremented each time user clicks a model solo button */
  soloPulseNonce?: number;
  /** Act 03: incremented when user clicks the 3-orbit ensemble resonance chord button */
  guessEnsembleNonce?: number;
  /** Act 04: selected hour 0..23 on peak day — locks 3D 24h silk sundial needle */
  selectedDayHour?: number;
  /** Act 04: hovered hour 0..23 (synced between 3D 24h sundial and right scrubber) */
  hoveredDayHour?: number | null;
  /** Act 04: incremented on hour click to emit radial golden resonance ripple */
  sundialPulseNonce?: number;
  /** Act 04: left/top sundial arena DOM rect so the 3D 24h silk sundial aligns cleanly */
  sundialArenaRef?: RefObject<HTMLDivElement | null>;
  /** Act 04: 3D tilted-plane raycast hit-tester returning hovered hour 0..23 or null */
  sundialHitRef?: RefObject<((x: number, y: number) => number | null) | null>;
  /** Act 04: 60fps imperative screen-space projection for active needle tip tether + 4 cardinals */
  sundialAnchorRef?: RefObject<
    ((payload: {
      tip: { x: number; y: number; color: string } | null;
      cardinals: Array<{ hour: number; x: number; y: number }>;
    } | null) => void) | null
  >;
  /** Act 06: true when user reveals public pricing estimate on receipt */
  receiptPricingRevealed?: boolean;
  /** Act 07: open arena DOM rect so the 3D Silk-Woven Crest aligns cleanly in the left/top stage */
  identityArenaRef?: RefObject<HTMLDivElement | null>;
  /** Act 07: active role topology being woven in 3D (primary or hovered/selected secondary role) */
  identityRole?: AfterEnterRoleId;
  /** Act 07: true while user hovers the 3D silk crest arena */
  identityHovered?: boolean;
  /** Act 07: 60fps imperative screen-space projection for the optical lead-line from the rightmost star-node */
  identityTetherRef?: RefObject<((anchor: { x: number; y: number; color: string } | null) => void) | null>;
  /** Act 07: optional hovered/selected circadian 3-hour band (0..7) spotlighted in 3D */
  highlightedCircadianBand?: number | null;
  /** Act 07: incremented when user replays the 8-band circadian audio signature */
  signaturePlayNonce?: number;
  /** Zero-allocation audio FFT energy sampler from Opus score engine */
  sampleAudioEnergy?: (out: AudioEnergy) => AudioEnergy;
  /** True when Act 05 climax drop has exploded into the 3D Comet Supernova */
  climaxBloomed: boolean;
  /** Act 05: incremented on each entry or replay to reset the inward warp buildup cleanly */
  climaxEntryNonce?: number;
  /** Act 05: optional hovered model filter highlighting its matching 3D silk streams */
  polyphonyHoverModel?: string | null;
  /** True while user holds slow-motion on Act 05 */
  slowMo: boolean;
  /** Active collectible finish in Act 07 / 08 */
  keycapMaterial: KeycapMaterialId;
  /** Drag yaw/pitch in radians when inspecting the centerpiece in Act 00 / 07 */
  orbitAngles: { yaw: number; pitch: number };
  /** Respect reduced-motion preference */
  reducedMotion: boolean;
  /** Pause WebGL/Canvas2D background loop when foreground video/lightbox owns the GPU */
  suspended?: boolean;
  /** Fired once right after the first painted frame so the page can fade WebGL in without a blank flash */
  onFirstFrameReady?: () => void;
  /** Synchronous frame capture hook (renders current composer frame on demand without preserveDrawingBuffer overhead) */
  captureWebglRef?: RefObject<(() => HTMLCanvasElement | null) | null>;
  className?: string;
}

/**
 * CPAMP Native 6-Color Dark Prism Palette (mirrored from styles/themes.scss).
 */
const CPAMP_PRISM = {
  blue: 0x60a5fa,
  cyan: 0x22d3ee,
  emerald: 0x34d399,
  violet: 0xa78bfa,
  amber: 0xfbbf24,
  rose: 0xf472b6,
} as const;

const CPAMP_SPECTRUM_HEX = [
  CPAMP_PRISM.blue,
  CPAMP_PRISM.cyan,
  CPAMP_PRISM.emerald,
  CPAMP_PRISM.violet,
  CPAMP_PRISM.amber,
  CPAMP_PRISM.rose,
] as const;

interface SceneCameraTarget {
  pos: [number, number, number];
  look: [number, number, number];
  fov: number;
  bgHex: number;
  fogHex: number;
  fogDensity: number;
  bloomStrength: number;
}

export const FIRST_LIGHT_HANDOFF_MS = 560;
const SCALE_RING_REVEAL_S = 0.0;
const SCALE_RING_INNER = 2.88;
const SCALE_RING_OUTER = 3.36;

const SCENE_RIGS: Record<AfterEnterSceneId, SceneCameraTarget> = {
  overture: {
    pos: [0, 0.05, 10.6],
    look: [0, -0.04, 0],
    fov: 40,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.016,
    bloomStrength: 0.22,
  },
  first_light: {
    pos: [0, 0.62, 10.6],
    look: [0, -0.58, 0],
    fov: 40,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.014,
    bloomStrength: 0.34,
  },
  scale: {
    pos: [0, 0.14, 10.65],
    look: [0, 0.14, -0.8],
    fov: 42,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.014,
    bloomStrength: 0.24,
  },
  guess_lead: {
    pos: [0, 0.14, 10.65],
    look: [0, 0.14, -0.8],
    fov: 42,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.014,
    bloomStrength: 0.24,
  },
  remember_day: {
    pos: [0, 0.14, 10.65],
    look: [0, 0.14, -0.8],
    fov: 42,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.014,
    bloomStrength: 0.24,
  },
  polyphony: {
    pos: [0, 0.45, 12.8],
    look: [0, 0, -2.0],
    fov: 48,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.016,
    bloomStrength: 0.28,
  },
  receipt: {
    pos: [0, 0.16, 11.4],
    look: [0, 0.04, -0.6],
    fov: 42,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.014,
    bloomStrength: 0.24,
  },
  identity: {
    pos: [0, 0.32, 12.6],
    look: [0, 0.18, 0],
    fov: 39,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.016,
    bloomStrength: 0.26,
  },
  after_enter: {
    pos: [0, 0.32, 12.6],
    look: [0, 0.18, 0],
    fov: 39,
    bgHex: 0x03050a,
    fogHex: 0x03050a,
    fogDensity: 0.016,
    bloomStrength: 0.26,
  },
};

function getCenterpiecePalette(mat: KeycapMaterialId) {
  if (mat === 'amber') {
    return {
      colorA: CPAMP_PRISM.amber,
      colorB: CPAMP_PRISM.rose,
      colorC: CPAMP_PRISM.violet,
      rim: 0xfffbeb,
    };
  }
  if (mat === 'titanium') {
    return {
      colorA: CPAMP_PRISM.blue,
      colorB: CPAMP_PRISM.cyan,
      colorC: CPAMP_PRISM.emerald,
      rim: 0xf8fafc,
    };
  }
  return {
    colorA: CPAMP_PRISM.blue,
    colorB: CPAMP_PRISM.cyan,
    colorC: CPAMP_PRISM.violet,
    rim: CPAMP_PRISM.amber,
  };
}

function hash01(i: number, salt: number): number {
  const s = Math.sin(i * 127.1 + salt * 311.7) * 43758.5453123;
  return s - Math.floor(s);
}

/** Computes visual arc angles for the 4 real Token categories (preserving dominance while keeping small slices legible). */
function computeTokenArcLayout(model: AfterEnterModel): Array<{
  id: ScaleLensId | 'other';
  colorHex: number;
  startAngle: number;
  arcAngle: number;
  midAngle: number;
}> {
  const total = Math.max(1, model.totalTokens);
  const rawCache = Math.max(0, model.cacheReadTokens);
  const rawOutput = Math.max(0, model.regularOutputTokens);
  const rawReason = Math.max(0, model.reasoningTokens);
  const rawOther = Math.max(0, total - rawCache - rawOutput - rawReason);

  // Counter-clockwise from 12 o'clock: cache fills the main sweep while top reads left->right as
  // input (amber) -> output (cyan) -> reasoning (violet), matching the center lens pills 1-to-1.
  const items: Array<{ id: ScaleLensId | 'other'; colorHex: number; val: number }> = [
    { id: 'cache', colorHex: CPAMP_PRISM.blue, val: rawCache },
    { id: 'reasoning', colorHex: CPAMP_PRISM.violet, val: rawReason },
    { id: 'output', colorHex: CPAMP_PRISM.cyan, val: rawOutput },
    { id: 'input', colorHex: CPAMP_PRISM.amber, val: rawOther },
  ];

  // Tight minimum sliver (2.8%) keeps 0.3% slices legible while preserving clear visual contrast against 6.4%
  const activeCount = items.filter((it) => it.val > 0).length;
  const MIN_FRAC = activeCount > 0 ? 0.028 : 0.25;
  const rawSum = items.reduce((acc, it) => acc + it.val, 0) || 1;
  const weights = items.map((it) => (it.val > 0 ? Math.max(MIN_FRAC, it.val / rawSum) : 0));
  const weightSum = weights.reduce((a, b) => a + b, 0) || 1;

  const GAP = 0.042; // clean straight radial gap between flat silk-glass donut segments
  const activeSegs = weights.filter((w) => w > 0).length;
  const usableCircle = Math.max(0.5, Math.PI * 2 - activeSegs * GAP);

  let cursor = Math.PI * 0.5; // start cleanly at 12 o'clock
  return items.map((it, idx) => {
    const frac = weights[idx] / weightSum;
    const arc = frac > 0 ? usableCircle * frac : 0;
    const startAngle = cursor;
    const midAngle = startAngle + arc * 0.5;
    if (arc > 0) cursor += arc + GAP;
    return {
      id: it.id,
      colorHex: it.colorHex,
      startAngle,
      arcAngle: arc,
      midAngle,
    };
  });
}

/**
 * Clean 2D Canvas fallback when WebGL is unavailable.
 */
function render2DFallback(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  t: number,
  scene: AfterEnterSceneId,
  scaleLens: ScaleLensId
) {
  ctx.clearRect(0, 0, w, h);
  const bg = ctx.createRadialGradient(w * 0.5, h * 0.45, 20, w * 0.5, h * 0.5, Math.max(w, h) * 0.8);
  bg.addColorStop(0, scene === 'remember_day' ? '#1c1209' : scene === 'guess_lead' ? '#03050a' : '#081020');
  bg.addColorStop(1, '#040710');
  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, w, h);

  const cx = w * 0.5;
  const cy = h * 0.5;
  const r = Math.min(w, h) * 0.24;
  ctx.strokeStyle =
    scaleLens === 'cache'
      ? '#60a5fa'
      : scaleLens === 'reasoning'
        ? '#a78bfa'
        : scaleLens === 'output'
          ? '#22d3ee'
          : scaleLens === 'input'
            ? '#fbbf24'
            : '#60a5fa';
  ctx.lineWidth = 2.5;
  ctx.globalAlpha = 0.55;
  ctx.beginPath();
  ctx.arc(cx, cy, r, t * 0.15, t * 0.15 + Math.PI * 1.4);
  ctx.stroke();
  ctx.globalAlpha = 1;
}

export function AfterEnterStage(props: AfterEnterStageProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const propsRef = useRef<AfterEnterStageProps>(props);

  useLayoutEffect(() => {
    propsRef.current = props;
  });

  useEffect(() => {
    const host = containerRef.current;
    if (!host) return;

    const mount2DFallback = () => {
      const canvas = document.createElement('canvas');
      canvas.style.width = '100%';
      canvas.style.height = '100%';
      canvas.style.display = 'block';
      host.innerHTML = '';
      host.appendChild(canvas);
      const ctx = canvas.getContext('2d');
      if (!ctx) return () => {};
      let raf = 0;
      let notified2d = false;
      const start = performance.now();
      const draw = (now: number) => {
        raf = window.requestAnimationFrame(draw);
        const cur = propsRef.current;
        if (cur.suspended) return;
        const w = canvas.clientWidth || window.innerWidth;
        const h = canvas.clientHeight || window.innerHeight;
        if (canvas.width !== w || canvas.height !== h) {
          canvas.width = w;
          canvas.height = h;
        }
        render2DFallback(ctx, w, h, (now - start) / 1000, cur.scene, cur.scalePreviewLens ?? cur.scaleLens ?? 'total');
        if (!notified2d) {
          notified2d = true;
          cur.onFirstFrameReady?.();
        }
      };
      raf = window.requestAnimationFrame(draw);
      return () => {
        window.cancelAnimationFrame(raf);
        if (canvas.parentNode === host) host.removeChild(canvas);
      };
    };

    let renderer: THREE.WebGLRenderer | null = null;
    try {
      renderer = new THREE.WebGLRenderer({
        antialias: true,
        alpha: false,
        powerPreference: 'high-performance',
        preserveDrawingBuffer: true,
      });
    } catch {
      return mount2DFallback();
    }

    const gl = renderer.getContext();
    if (!gl) {
      renderer.dispose();
      return mount2DFallback();
    }

    const width = Math.max(1, host.clientWidth || window.innerWidth);
    const height = Math.max(1, host.clientHeight || window.innerHeight);
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    renderer.setPixelRatio(dpr);
    renderer.setSize(width, height, false);
    renderer.toneMapping = THREE.ACESFilmicToneMapping;
    renderer.toneMappingExposure = 1.04;
    renderer.domElement.style.width = '100%';
    renderer.domElement.style.height = '100%';
    renderer.domElement.style.display = 'block';
    host.innerHTML = '';
    host.appendChild(renderer.domElement);

    const scene3d = new THREE.Scene();
    scene3d.background = new THREE.Color(SCENE_RIGS.overture.bgHex);
    const fog = new THREE.FogExp2(SCENE_RIGS.overture.fogHex, SCENE_RIGS.overture.fogDensity);
    scene3d.fog = fog;

    const camera = new THREE.PerspectiveCamera(SCENE_RIGS.overture.fov, width / height, 0.1, 140);
    camera.position.set(...SCENE_RIGS.overture.pos);
    const currentLook = new THREE.Vector3(...SCENE_RIGS.overture.look);
    camera.lookAt(currentLook);

    const disposables: Array<{ dispose: () => void }> = [];
    const track = <T extends { dispose: () => void }>(res: T): T => {
      disposables.push(res);
      return res;
    };

    let composer: EffectComposer | null = null;
    let bloomPass: UnrealBloomPass | null = null;
    try {
      // Enable 4x hardware MSAA on the EffectComposer target in WebGL2 so curved
      // 3D rings & optical hairlines stay laser-smooth without jagged stair-stepping.
      let composerTarget: THREE.WebGLRenderTarget | undefined;
      if (renderer.capabilities.isWebGL2) {
        composerTarget = track(
          new THREE.WebGLRenderTarget(
            Math.max(1, Math.round(width * dpr)),
            Math.max(1, Math.round(height * dpr)),
            {
              type: THREE.HalfFloatType,
              samples: 4,
            }
          )
        );
      }
      composer = new EffectComposer(renderer, composerTarget);
      composer.setPixelRatio(dpr);
      composer.setSize(width, height);
      composer.addPass(new RenderPass(scene3d, camera));
      bloomPass = new UnrealBloomPass(
        new THREE.Vector2(width, height),
        SCENE_RIGS.overture.bloomStrength,
        0.5,
        0.52
      );
      composer.addPass(bloomPass);
      composer.addPass(new OutputPass());
    } catch {
      composer = null;
      bloomPass = null;
    }

    const initModel = propsRef.current.model;

    // =========================================================================
    // AMBIENT CONTINUOUS COSMOS: CPAMP 6-COLOR WARP STARFIELD + MIRROR HORIZON
    // =========================================================================
    const starCount = 2200;
    const starPos = new Float32Array(starCount * 3);
    const starCol = new Float32Array(starCount * 3);
    const starScale = new Float32Array(starCount);
    const starPhase = new Float32Array(starCount);
    const starTmpCol = new THREE.Color();

    for (let i = 0; i < starCount; i++) {
      const r = 9 + hash01(i, 1) * 44;
      const theta = hash01(i, 2) * Math.PI * 2;
      const phi = Math.acos(2 * hash01(i, 3) - 1);
      starPos[i * 3] = r * Math.sin(phi) * Math.cos(theta);
      starPos[i * 3 + 1] = r * Math.cos(phi) * 0.65 + 1.2;
      starPos[i * 3 + 2] = (hash01(i, 8) - 0.5) * 60;
      starScale[i] = 0.4 + hash01(i, 5) * 1.2;
      starPhase[i] = hash01(i, 6) * Math.PI * 2;

      const pick = hash01(i, 4);
      if (pick < 0.42) {
        starTmpCol.setHex(0xe2e8f0);
      } else {
        const hex = CPAMP_SPECTRUM_HEX[Math.floor(hash01(i, 9) * CPAMP_SPECTRUM_HEX.length)];
        starTmpCol.setHex(hex).lerp(new THREE.Color(0xffffff), 0.34);
      }
      starCol[i * 3] = starTmpCol.r;
      starCol[i * 3 + 1] = starTmpCol.g;
      starCol[i * 3 + 2] = starTmpCol.b;
    }

    const starGeo = track(new THREE.BufferGeometry());
    starGeo.setAttribute('position', new THREE.BufferAttribute(starPos, 3));
    starGeo.setAttribute('aColor', new THREE.BufferAttribute(starCol, 3));
    starGeo.setAttribute('aScale', new THREE.BufferAttribute(starScale, 1));
    starGeo.setAttribute('aPhase', new THREE.BufferAttribute(starPhase, 1));
    const starMat = track(createWarpStarfieldMaterial());
    const stars = new THREE.Points(starGeo, starMat);
    scene3d.add(stars);

    // Direction A volumetric dark theater spotlight & atmospheric wash
    const theaterWashGeo = track(new THREE.PlaneGeometry(1, 1));
    const theaterWashMat = track(createTheaterWashMaterial());
    const theaterWashMesh = new THREE.Mesh(theaterWashGeo, theaterWashMat);
    theaterWashMesh.frustumCulled = false;
    theaterWashMesh.renderOrder = -10;
    scene3d.add(theaterWashMesh);

    const horizonGeo = track(new THREE.PlaneGeometry(58, 58, 1, 1));
    const horizonMat = track(createCosmicHorizonMaterial());
    const horizonMesh = new THREE.Mesh(horizonGeo, horizonMat);
    horizonMesh.rotation.x = -Math.PI / 2;
    horizonMesh.position.y = -3.1;
    scene3d.add(horizonMesh);

    // =========================================================================
    // ACT 00 · OVERTURE — MINIMAL CELESTIAL COMPASS (Bookend to Act 07/08 Crest)
    // Restrained outer 72-tick compass + whisper-thin inner dashed hairline ring
    // =========================================================================
    const overtureAstrolabeGroup = new THREE.Group();
    scene3d.add(overtureAstrolabeGroup);

    // Subtle 72-tick astronomical compass ring framing Act 00 constellation
    const ovCompassVerts: number[] = [];
    for (let i = 0; i < 72; i += 1) {
      const a = (i / 72) * Math.PI * 2;
      const major = i % 6 === 0;
      const r0 = 4.02;
      const r1 = major ? 4.18 : 4.08;
      ovCompassVerts.push(Math.cos(a) * r0, Math.sin(a) * r0, -0.45, Math.cos(a) * r1, Math.sin(a) * r1, -0.45);
    }
    const ovCompassGeo = track(new THREE.BufferGeometry());
    ovCompassGeo.setAttribute('position', new THREE.Float32BufferAttribute(ovCompassVerts, 3));
    const ovCompassMat = track(
      new THREE.LineBasicMaterial({
        color: 0x93c5fd,
        transparent: true,
        opacity: 0.18,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const ovCompassTicks = new THREE.LineSegments(ovCompassGeo, ovCompassMat);
    overtureAstrolabeGroup.add(ovCompassTicks);

    // Whisper-thin outer celestial hairline circle
    const ovRingPts: THREE.Vector3[] = [];
    for (let i = 0; i <= 96; i += 1) {
      const a = (i / 96) * Math.PI * 2;
      ovRingPts.push(new THREE.Vector3(Math.cos(a) * 4.02, Math.sin(a) * 4.02, -0.45));
    }
    const ovHairRingGeo = track(new THREE.BufferGeometry().setFromPoints(ovRingPts));
    const ovHairRingMat = track(
      new THREE.LineBasicMaterial({
        color: 0x60a5fa,
        transparent: true,
        opacity: 0.12,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    overtureAstrolabeGroup.add(new THREE.Line(ovHairRingGeo, ovHairRingMat));

    // Ultra-subtle inner dashed hairline ring seated cleanly in the quiet gap between title & medallions
    const ovInnerDashVerts: number[] = [];
    const innerDashCount = 48;
    const innerR = 2.08;
    for (let i = 0; i < innerDashCount; i += 1) {
      const a0 = (i / innerDashCount) * Math.PI * 2;
      const a1 = ((i + 0.42) / innerDashCount) * Math.PI * 2;
      ovInnerDashVerts.push(
        Math.cos(a0) * innerR,
        Math.sin(a0) * innerR,
        -0.45,
        Math.cos(a1) * innerR,
        Math.sin(a1) * innerR,
        -0.45
      );
    }
    const ovInnerDashGeo = track(new THREE.BufferGeometry());
    ovInnerDashGeo.setAttribute('position', new THREE.Float32BufferAttribute(ovInnerDashVerts, 3));
    const ovInnerDashMat = track(
      new THREE.LineBasicMaterial({
        color: 0x93c5fd,
        transparent: true,
        opacity: 0.09,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const ovInnerDashRing = new THREE.LineSegments(ovInnerDashGeo, ovInnerDashMat);
    overtureAstrolabeGroup.add(ovInnerDashRing);

    // Convergence star-core that ignites as the Act 00 compass collapses into Act 01's exact opening star (50vw, 34vh)
    const ovConvSparkGeo = track(new THREE.PlaneGeometry(0.68, 0.68));
    const ovConvSparkMat = track(createSilkCrestFlareMaterial(0x7dd3fc, 0xf8fafc));
    ovConvSparkMat.uniforms.uOpacity.value = 0;
    const ovConvSpark = new THREE.Mesh(ovConvSparkGeo, ovConvSparkMat);
    ovConvSpark.visible = false;
    scene3d.add(ovConvSpark);
    const ovRayTarget = new THREE.Vector3();
    const ovRayDir = new THREE.Vector3();

    // =========================================================================
    // ACT 00 / 07 / 08: THREE PURE VISUAL DIRECTIONS (NO COMPETING OVERLAYS!)
    //   1. prism   — Machined Dark-Obsidian Equilateral Prism + 6 Sharp CPAMP Lasers
    //   2. orbital — Swiss Astronomical Armillary Dial + 4 Hairline Satellite Orbits
    //   3. signal  — 6-Channel Live Precision Oscilloscope + Sweeping Playhead
    // =========================================================================
    const coreGroup = new THREE.Group();
    scene3d.add(coreGroup);

    // --- DIRECTION 1: OPTICAL PRISM (Machined dark glass triangle + precision lasers) ---
    const prismDirGroup = new THREE.Group();
    coreGroup.add(prismDirGroup);

    const triShape = new THREE.Shape();
    const triR = 1.04;
    const triVerts = [
      new THREE.Vector2(0, triR),
      new THREE.Vector2(-triR * 0.866, -triR * 0.5),
      new THREE.Vector2(triR * 0.866, -triR * 0.5),
    ];
    const cornerR = 0.085;
    for (let i = 0; i < 3; i++) {
      const prev = triVerts[(i + 2) % 3];
      const curr = triVerts[i];
      const next = triVerts[(i + 1) % 3];
      const d1 = new THREE.Vector2().subVectors(prev, curr).normalize();
      const d2 = new THREE.Vector2().subVectors(next, curr).normalize();
      const p1 = new THREE.Vector2().copy(curr).addScaledVector(d1, cornerR);
      const p2 = new THREE.Vector2().copy(curr).addScaledVector(d2, cornerR);
      if (i === 0) triShape.moveTo(p1.x, p1.y);
      else triShape.lineTo(p1.x, p1.y);
      triShape.quadraticCurveTo(curr.x, curr.y, p2.x, p2.y);
    }
    triShape.closePath();

    const prismGeo = track(
      new THREE.ExtrudeGeometry(triShape, {
        depth: 0.86,
        bevelEnabled: true,
        bevelThickness: 0.048,
        bevelSize: 0.048,
        bevelSegments: 5,
        curveSegments: 16,
      })
    );
    prismGeo.center();
    prismGeo.computeVertexNormals();
    const prismMat = track(createMachinedGlassPrismMaterial());
    const prismMesh = new THREE.Mesh(prismGeo, prismMat);
    prismMesh.renderOrder = 30;
    prismDirGroup.add(prismMesh);

    // Act 00 Precision Laser Beam & 6-Color CPAMP Dispersion Fan (NO blown-out blob!)
    const fanGroup = new THREE.Group();
    prismDirGroup.add(fanGroup);

    const inBeamGeo = track(new THREE.PlaneGeometry(7.2, 0.14));
    const inBeamMat = track(createPrecisionLaserMaterial(0xe0f2fe, 0.72, 'in'));
    const inBeam = new THREE.Mesh(inBeamGeo, inBeamMat);
    inBeam.position.set(-3.92, -0.26, -0.05);
    inBeam.rotation.z = 0.09;
    fanGroup.add(inBeam);

    const spectralRays: Array<{ mat: THREE.ShaderMaterial }> = [];
    const rayAngles = [0.165, 0.095, 0.025, -0.045, -0.115, -0.185];
    CPAMP_SPECTRUM_HEX.forEach((hex, idx) => {
      const rayGeo = track(new THREE.PlaneGeometry(7.6, 0.125));
      const rayMat = track(createPrecisionLaserMaterial(hex, 0.68, 'out'));
      const rayMesh = new THREE.Mesh(rayGeo, rayMat);
      const ang = rayAngles[idx];
      const originX = 0.36;
      const originY = 0.04 - idx * 0.022;
      rayMesh.position.set(
        originX + Math.cos(ang) * 3.8,
        originY + Math.sin(ang) * 3.8,
        -0.08 + idx * 0.015
      );
      rayMesh.rotation.z = ang;
      fanGroup.add(rayMesh);
      spectralRays.push({ mat: rayMat });
    });

    // --- DIRECTION 2: PRECISION ORBITAL OBSERVATORY (Swiss hairline dial, ZERO solid blocks) ---
    const orbitalDirGroup = new THREE.Group();
    coreGroup.add(orbitalDirGroup);

    const obsOuterGeo = track(new THREE.TorusGeometry(1.26, 0.0055, 8, 128));
    const obsOuterMat = track(
      new THREE.MeshBasicMaterial({
        color: 0x94a3b8,
        transparent: true,
        opacity: 0.45,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const obsOuterRing = new THREE.Mesh(obsOuterGeo, obsOuterMat);
    orbitalDirGroup.add(obsOuterRing);

    const obsInnerDialGeo = track(new THREE.TorusGeometry(1.18, 0.0035, 8, 128));
    const obsInnerDialMat = track(
      new THREE.MeshBasicMaterial({
        color: CPAMP_PRISM.blue,
        transparent: true,
        opacity: 0.28,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const obsInnerDialMesh = new THREE.Mesh(obsInnerDialGeo, obsInnerDialMat);
    orbitalDirGroup.add(obsInnerDialMesh);

    // 60 Precision radial ticks (12 monthly major + 48 fine minor)
    const tickVerts: number[] = [];
    for (let i = 0; i < 60; i++) {
      const a = (i / 60) * Math.PI * 2;
      const isMajor = i % 5 === 0;
      const r0 = 1.26;
      const r1 = isMajor ? 1.37 : 1.31;
      tickVerts.push(Math.cos(a) * r0, Math.sin(a) * r0, 0, Math.cos(a) * r1, Math.sin(a) * r1, 0);
    }
    const obsTicksGeo = track(new THREE.BufferGeometry());
    obsTicksGeo.setAttribute('position', new THREE.Float32BufferAttribute(tickVerts, 3));
    const obsTicksMat = track(
      new THREE.LineBasicMaterial({
        color: 0xcbd5e1,
        transparent: true,
        opacity: 0.42,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const obsTicksLines = new THREE.LineSegments(obsTicksGeo, obsTicksMat);
    orbitalDirGroup.add(obsTicksLines);

    // Crosshair axes kept separate so Act 07 renders a single pristine 60-tick dial without visual clutter
    const crosshairVerts = [
      -1.68, 0, 0, -1.42, 0, 0,
      1.42, 0, 0, 1.68, 0, 0,
      0, -1.52, 0, 0, -1.4, 0,
      0, 1.4, 0, 0, 1.52, 0,
    ];
    const obsCrosshairGeo = track(new THREE.BufferGeometry());
    obsCrosshairGeo.setAttribute('position', new THREE.Float32BufferAttribute(crosshairVerts, 3));
    const obsCrosshairLines = new THREE.LineSegments(obsCrosshairGeo, obsTicksMat);
    orbitalDirGroup.add(obsCrosshairLines);

    // 4 Nested tilted hairline CPAMP orbits + satellite beads
    const obsSatGeo = track(new THREE.SphereGeometry(0.036, 12, 12));
    const obsOrbits: Array<{
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      sat: THREE.Mesh;
      satMat: THREE.MeshBasicMaterial;
      radius: number;
      speed: number;
      phase: number;
    }> = [];
    const obsSpecs = [
      { r: 1.06, hex: CPAMP_PRISM.blue, span: 0.42, speed: 0.14, rx: 0.42, ry: 0.25 },
      { r: 0.85, hex: CPAMP_PRISM.cyan, span: 0.36, speed: -0.18, rx: -0.52, ry: 0.65 },
      { r: 0.64, hex: CPAMP_PRISM.emerald, span: 0.48, speed: 0.22, rx: 0.32, ry: -0.55 },
      { r: 0.44, hex: CPAMP_PRISM.violet, span: 0.34, speed: -0.26, rx: -0.28, ry: -0.32 },
    ];
    obsSpecs.forEach((sp, idx) => {
      const geo = track(new THREE.TorusGeometry(sp.r, 0.0068, 8, 108));
      const mat = track(createOrbitalArcMaterial(sp.hex, sp.span, idx * 0.27, sp.speed));
      const mesh = new THREE.Mesh(geo, mat);
      mesh.rotation.set(sp.rx, sp.ry, idx * 0.4);
      orbitalDirGroup.add(mesh);

      const satMat = track(
        new THREE.MeshBasicMaterial({
          color: sp.hex,
          transparent: true,
          opacity: 0.9,
          blending: THREE.AdditiveBlending,
          depthWrite: false,
        })
      );
      const sat = new THREE.Mesh(obsSatGeo, satMat);
      orbitalDirGroup.add(sat);
      obsOrbits.push({
        mesh,
        mat,
        sat,
        satMat,
        radius: sp.r,
        speed: sp.speed,
        phase: idx * 1.6,
      });
    });

    // Quiet central star singularity
    const obsStarGeo = track(new THREE.SphereGeometry(0.058, 16, 16));
    const obsStarMat = track(
      new THREE.MeshBasicMaterial({
        color: 0xf8fafc,
        transparent: true,
        opacity: 0.95,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    orbitalDirGroup.add(new THREE.Mesh(obsStarGeo, obsStarMat));

    const obsHaloGeo = track(new THREE.SphereGeometry(0.19, 24, 24));
    const obsHaloMat = track(createSupernovaCoreMaterial());
    const obsHalo = new THREE.Mesh(obsHaloGeo, obsHaloMat);
    orbitalDirGroup.add(obsHalo);

    // --- DIRECTION 3: LIVE PRECISION OSCILLOSCOPE (6-channel CPAMP telemetry waveforms) ---
    const signalDirGroup = new THREE.Group();
    coreGroup.add(signalDirGroup);

    const SIG_W = 11.4;
    const SIG_SEGS = 148;
    // Hardware graticule: zero baseline + ±0.74 reference hairlines + 13 vertical division ticks
    const gratVerts: number[] = [
      -SIG_W * 0.5, 0, -0.1, SIG_W * 0.5, 0, -0.1,
      -SIG_W * 0.5, 0.72, -0.1, SIG_W * 0.5, 0.72, -0.1,
      -SIG_W * 0.5, -0.72, -0.1, SIG_W * 0.5, -0.72, -0.1,
    ];
    for (let i = 0; i <= 12; i++) {
      const gx = -SIG_W * 0.5 + (i / 12) * SIG_W;
      const tickH = i % 3 === 0 ? 0.14 : 0.06;
      gratVerts.push(gx, -tickH, -0.1, gx, tickH, -0.1);
    }
    const gratGeo = track(new THREE.BufferGeometry());
    gratGeo.setAttribute('position', new THREE.Float32BufferAttribute(gratVerts, 3));
    const gratMat = track(
      new THREE.LineBasicMaterial({
        color: 0x64748b,
        transparent: true,
        opacity: 0.24,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    signalDirGroup.add(new THREE.LineSegments(gratGeo, gratMat));

    // Precompute real annual monthly envelope (12 normalized points) to shape the live signal
    const annualEnv = new Float32Array(SIG_SEGS + 1);
    const srcTowers = initModel.cityTowers;
    for (let i = 0; i <= SIG_SEGS; i++) {
      const u = i / SIG_SEGS;
      const edgeEnv = Math.sin(u * Math.PI);
      const tIdx = srcTowers.length > 0 ? Math.min(srcTowers.length - 1, Math.floor(u * srcTowers.length)) : 0;
      const dataMag = srcTowers.length > 0 ? 0.34 + Math.min(1, srcTowers[tIdx].heightNorm) * 0.66 : 0.55;
      annualEnv[i] = Math.pow(edgeEnv, 0.68) * dataMag;
    }
    // Smooth the annual envelope into silky analog oscilloscope flow
    for (let pass = 0; pass < 4; pass++) {
      for (let i = 1; i < SIG_SEGS; i++) {
        annualEnv[i] = annualEnv[i - 1] * 0.25 + annualEnv[i] * 0.5 + annualEnv[i + 1] * 0.25;
      }
    }

    const sigWaveDotGeo = track(new THREE.SphereGeometry(0.038, 12, 12));
    const signalChannels: Array<{
      line: THREE.Line;
      positions: Float32Array;
      mat: THREE.LineBasicMaterial;
      dot: THREE.Mesh;
      dotMat: THREE.MeshBasicMaterial;
      freq: number;
      speed: number;
      phase: number;
      amp: number;
      yOff: number;
    }> = [];

    CPAMP_SPECTRUM_HEX.forEach((hex, idx) => {
      const positions = new Float32Array((SIG_SEGS + 1) * 3);
      for (let i = 0; i <= SIG_SEGS; i++) {
        positions[i * 3] = -SIG_W * 0.5 + (i / SIG_SEGS) * SIG_W;
        positions[i * 3 + 1] = 0;
        positions[i * 3 + 2] = (idx - 2.5) * 0.04;
      }
      const geo = track(new THREE.BufferGeometry());
      geo.setAttribute('position', new THREE.BufferAttribute(positions, 3));
      const mat = track(
        new THREE.LineBasicMaterial({
          color: hex,
          transparent: true,
          opacity: idx === 1 || idx === 2 || idx === 4 ? 0.88 : 0.72,
          blending: THREE.AdditiveBlending,
          depthWrite: false,
        })
      );
      const line = new THREE.Line(geo, mat);
      signalDirGroup.add(line);

      const dotMat = track(
        new THREE.MeshBasicMaterial({
          color: hex,
          transparent: true,
          opacity: 0.95,
          blending: THREE.AdditiveBlending,
          depthWrite: false,
        })
      );
      const dot = new THREE.Mesh(sigWaveDotGeo, dotMat);
      signalDirGroup.add(dot);

      signalChannels.push({
        line,
        positions,
        mat,
        dot,
        dotMat,
        freq: 2.1 + idx * 0.65,
        speed: 1.05 + idx * 0.24,
        phase: idx * 1.15,
        amp: 0.32 + (idx % 3) * 0.14,
        yOff: (idx - 2.5) * 0.14,
      });
    });

    // Sweeping vertical playhead hairline
    const playheadGeo = track(new THREE.BufferGeometry());
    playheadGeo.setAttribute('position', new THREE.Float32BufferAttribute([0, -0.84, 0.14, 0, 0.84, 0.14], 3));
    const playheadMat = track(
      new THREE.LineBasicMaterial({
        color: 0xe0f2fe,
        transparent: true,
        opacity: 0.55,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const playheadLine = new THREE.Line(playheadGeo, playheadMat);
    signalDirGroup.add(playheadLine);

    // Act 02 Signal-Mode 4-Channel Attribution Lanes (replaces Ring when visualDirection === 'signal')
    const signalAttrGroup = new THREE.Group();
    scene3d.add(signalAttrGroup);
    const attrSigLanes: Array<{
      id: ScaleLensId | 'other';
      line: THREE.Line;
      positions: Float32Array;
      mat: THREE.LineBasicMaterial;
      shareWeight: number;
      baseY: number;
      focusSmooth: number;
    }> = [];
    const totalTokSafe = Math.max(1, initModel.totalTokens);
    const laneDefs: Array<{ id: ScaleLensId | 'other'; hex: number; val: number; baseY: number }> = [
      { id: 'cache', hex: CPAMP_PRISM.emerald, val: initModel.cacheReadTokens, baseY: 1.55 },
      { id: 'output', hex: CPAMP_PRISM.cyan, val: initModel.regularOutputTokens, baseY: 0.55 },
      { id: 'reasoning', hex: CPAMP_PRISM.violet, val: initModel.reasoningTokens, baseY: -0.55 },
      {
        id: 'other',
        hex: CPAMP_PRISM.amber,
        val: Math.max(0, totalTokSafe - initModel.cacheReadTokens - initModel.regularOutputTokens - initModel.reasoningTokens),
        baseY: -1.55,
      },
    ];
    laneDefs.forEach((ld) => {
      const positions = new Float32Array((SIG_SEGS + 1) * 3);
      const geo = track(new THREE.BufferGeometry());
      geo.setAttribute('position', new THREE.BufferAttribute(positions, 3));
      const mat = track(
        new THREE.LineBasicMaterial({
          color: ld.hex,
          transparent: true,
          opacity: 0.85,
          blending: THREE.AdditiveBlending,
          depthWrite: false,
        })
      );
      const line = new THREE.Line(geo, mat);
      signalAttrGroup.add(line);
      attrSigLanes.push({
        id: ld.id,
        line,
        positions,
        mat,
        shareWeight: Math.max(0.14, Math.sqrt(Math.max(0, ld.val) / totalTokSafe)),
        baseY: ld.baseY,
        focusSmooth: 1.0,
      });
    });

    // Act 07 / 08: Atmospheric Bokeh Stardust Field encircling the Sculpted Crystal Relic
    const circadianGroup = new THREE.Group();
    coreGroup.add(circadianGroup);

    // =========================================================================
    // ACT 07 / 08 (SILK-WOVEN CREST): ONE-BLOODLINE 3D BRAIDED SILK RIBBON KNOT
    // Unwinds from Act 06's obsidian ledger perimeter and weaves into the user's
    // role-specific 3D silk knot (morphs smoothly when switching sub-roles).
    // =========================================================================
    const CREST_SAMPLES = 180;
    const CREST_SCALE = 1.48;
    const crestGroup = new THREE.Group();
    coreGroup.add(crestGroup);

    const ledgerStartStrands = buildLedgerPerimeterStart(CREST_SAMPLES);
    let currentCrestRole: AfterEnterRoleId = propsRef.current.identityRole ?? initModel.primaryRole.id;
    let targetCrestTopo = buildSilkCrestTopology(currentCrestRole, CREST_SAMPLES);
    let crestMorphAge = 10;

    // Live morphed centerline points per strand + live focal star-node positions
    const liveCrestStrands: SilkCrestPoint3[][] = targetCrestTopo.strands.map((pts) =>
      pts.map((p) => ({ x: p.x * CREST_SCALE, y: p.y * CREST_SCALE, z: p.z * CREST_SCALE }))
    );
    const liveCrestNodes: SilkCrestPoint3[] = targetCrestTopo.nodes.map((p) => ({
      x: p.x * CREST_SCALE,
      y: p.y * CREST_SCALE,
      z: p.z * CREST_SCALE,
    }));

    const buildCrestRibbonGeo = (samples: number) => {
      const vertCount = (samples + 1) * 2;
      const pos = new Float32Array(vertCount * 3);
      const uvs = new Float32Array(vertCount * 2);
      const indices: number[] = [];
      for (let i = 0; i <= samples; i++) {
        const u = i / samples;
        uvs[i * 4] = u;
        uvs[i * 4 + 1] = 0;
        uvs[i * 4 + 2] = u;
        uvs[i * 4 + 3] = 1;
        if (i < samples) {
          const a = i * 2;
          const b = a + 1;
          const c = a + 2;
          const d = a + 3;
          indices.push(a, b, c, b, d, c);
        }
      }
      const g = new THREE.BufferGeometry();
      g.setAttribute('position', new THREE.BufferAttribute(pos, 3));
      g.setAttribute('uv', new THREE.BufferAttribute(uvs, 2));
      g.setIndex(indices);
      return g;
    };

    const crestRibbons = [0, 1, 2].map((sIdx) => {
      const geo = track(buildCrestRibbonGeo(CREST_SAMPLES));
      const mat = track(createSilkCrestRibbonMaterial(0x3b82f6, 0x38bdf8, 0xeef7ff, sIdx));
      const mesh = new THREE.Mesh(geo, mat);
      mesh.frustumCulled = false;
      mesh.renderOrder = sIdx === 0 ? 4 : 3;
      crestGroup.add(mesh);
      return {
        geo,
        posAttr: geo.getAttribute('position') as THREE.BufferAttribute,
        mat,
        mesh,
        halfWidth: sIdx === 0 ? 0.145 : sIdx === 1 ? 0.088 : 0.068,
      };
    });

    // 4 Crisp 4-point diamond star-core flares riding the knot's focal intersections
    const crestFlareGeo = track(new THREE.PlaneGeometry(0.68, 0.68));
    const crestFlares = [0, 1, 2, 3].map(() => {
      const mat = track(createSilkCrestFlareMaterial(0x60a5fa, 0xf8fafc));
      const mesh = new THREE.Mesh(crestFlareGeo, mat);
      mesh.renderOrder = 5;
      crestGroup.add(mesh);
      return { mesh, mat };
    });

    // Subtle central luminous star-heart anchoring the center of every woven silk crest
    const crestCenterFlareMat = track(createSilkCrestFlareMaterial(0x60a5fa, 0xf8fafc));
    const crestCenterFlare = new THREE.Mesh(crestFlareGeo, crestCenterFlareMat);
    crestCenterFlare.position.set(0, 0, 0.04);
    crestCenterFlare.renderOrder = 5;
    crestGroup.add(crestCenterFlare);

    // Whisper-thin 60-tick astronomical optical ring framing the 3D silk knot
    const crestCompassVerts: number[] = [];
    for (let i = 0; i < 60; i++) {
      const a = (i / 60) * Math.PI * 2;
      const isMajor = i % 5 === 0;
      const r0 = 2.12;
      const r1 = isMajor ? 2.24 : 2.17;
      crestCompassVerts.push(Math.cos(a) * r0, Math.sin(a) * r0, -0.32, Math.cos(a) * r1, Math.sin(a) * r1, -0.32);
    }
    const crestCompassGeo = track(new THREE.BufferGeometry());
    crestCompassGeo.setAttribute('position', new THREE.Float32BufferAttribute(crestCompassVerts, 3));
    const crestCompassMat = track(
      new THREE.LineBasicMaterial({
        color: 0x93c5fd,
        transparent: true,
        opacity: 0.24,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const crestCompassTicks = new THREE.LineSegments(crestCompassGeo, crestCompassMat);
    crestGroup.add(crestCompassTicks);

    const crestHairRingGeo = track(new THREE.TorusGeometry(2.12, 0.0045, 6, 128));
    const crestHairRingMat = track(
      new THREE.MeshBasicMaterial({
        color: 0x60a5fa,
        transparent: true,
        opacity: 0.16,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const crestHairRing = new THREE.Mesh(crestHairRingGeo, crestHairRingMat);
    crestHairRing.position.z = -0.32;
    crestGroup.add(crestHairRing);

    const crestTan = new THREE.Vector3();
    const crestSide = new THREE.Vector3();
    const crestCamLocal = new THREE.Vector3();
    const crestNodeWorld = new THREE.Vector3();
    const crestProjVec = new THREE.Vector3();
    let crestHoverSmooth = 0;
    let crestPulseAge = 99;

    // Act 07 / 08: Soft floating bokeh orbs encircling the 3D circadian halo (tinted live by material)
    const IDENTITY_BOKEH_COUNT = 124;
    const identityBokehPosArr = new Float32Array(IDENTITY_BOKEH_COUNT * 3);
    const identityBokehColArr = new Float32Array(IDENTITY_BOKEH_COUNT * 3);
    const identityBokehSizeArr = new Float32Array(IDENTITY_BOKEH_COUNT);
    const identityBokehAlphaArr = new Float32Array(IDENTITY_BOKEH_COUNT);
    const identityBokehMeta: Array<{
      angle: number;
      radius: number;
      yBase: number;
      zBase: number;
      orbitSpeed: number;
      riseSpeed: number;
      phase: number;
      baseAlpha: number;
      paletteSlot: 0 | 1 | 2;
    }> = [];
    for (let i = 0; i < IDENTITY_BOKEH_COUNT; i++) {
      const angle = hash01(i, 901) * Math.PI * 2;
      const radius = 1.65 + hash01(i, 902) * 2.15;
      const yBase = (hash01(i, 903) - 0.5) * 3.1;
      const zBase = (hash01(i, 904) - 0.5) * 1.9;
      const paletteSlot: 0 | 1 | 2 = i % 5 === 0 ? 2 : i % 2 === 0 ? 0 : 1;
      identityBokehMeta.push({
        angle,
        radius,
        yBase,
        zBase,
        orbitSpeed: (i % 2 === 0 ? 1 : -1) * (0.04 + hash01(i, 905) * 0.08),
        riseSpeed: 0.04 + hash01(i, 906) * 0.09,
        phase: hash01(i, 907) * Math.PI * 2,
        baseAlpha: 0.16 + hash01(i, 908) * 0.42,
        paletteSlot,
      });
      identityBokehPosArr[i * 3] = Math.cos(angle) * radius;
      identityBokehPosArr[i * 3 + 1] = yBase;
      identityBokehPosArr[i * 3 + 2] = zBase;
      identityBokehSizeArr[i] = 2.0 + Math.pow(hash01(i, 909), 1.8) * 6.5;
      identityBokehAlphaArr[i] = 0;
    }
    const identityBokehGeo = track(new THREE.BufferGeometry());
    identityBokehGeo.setAttribute('position', new THREE.BufferAttribute(identityBokehPosArr, 3));
    identityBokehGeo.setAttribute('aColor', new THREE.BufferAttribute(identityBokehColArr, 3));
    identityBokehGeo.setAttribute('aSize', new THREE.BufferAttribute(identityBokehSizeArr, 1));
    identityBokehGeo.setAttribute('aAlpha', new THREE.BufferAttribute(identityBokehAlphaArr, 1));
    const identityBokehMat = track(createBokehOrbMaterial());
    const identityBokehPts = new THREE.Points(identityBokehGeo, identityBokehMat);
    circadianGroup.add(identityBokehPts);

    const identityProjVec = new THREE.Vector3();
    const identityUnprojA = new THREE.Vector3();
    const identityUnprojB = new THREE.Vector3();
    const matTintA = new THREE.Color();
    const matTintB = new THREE.Color();
    const matTintC = new THREE.Color();
    const matTickCol = new THREE.Color();
    const IDENTITY_MAT_PALETTES: Record<
      KeycapMaterialId,
      { ringA: number; ringB: number; ringC: number; dial: number; ticks: number }
    > = {
      titanium: { ringA: 0x60a5fa, ringB: 0x38bdf8, ringC: 0xe2e8f0, dial: 0x60a5fa, ticks: 0xcbd5e1 },
      amber: { ringA: 0xfbbf24, ringB: 0xf59e0b, ringC: 0xfef3c7, dial: 0xfbbf24, ticks: 0xfde68a },
      prism: { ringA: 0xc084fc, ringB: 0x22d3ee, ringC: 0x34d399, dial: 0xc084fc, ticks: 0xe9d5ff },
    };

    // =========================================================================
    // ACT 02 (SCALE): LIVE 3D PROPORTIONAL TOKEN RING + ACT 01->02 SINGULARITY BURST
    // =========================================================================
    const SCALE_RING_Y = 0.14;
    const SCALE_RING_Z = -0.8;

    const attributionGroup = new THREE.Group();
    attributionGroup.position.set(0, SCALE_RING_Y, SCALE_RING_Z);
    scene3d.add(attributionGroup);

    // 72-tick precision optical observatory dial cleanly framing the outer perimeter (no competing rails)
    const TICK_COUNT = 72;
    const tickPositions = new Float32Array(TICK_COUNT * 2 * 3);
    for (let i = 0; i < TICK_COUNT; i++) {
      const a = (i / TICK_COUNT) * Math.PI * 2;
      const isMajor = i % 6 === 0;
      const r0 = isMajor ? 3.74 : 3.78;
      const r1 = isMajor ? 3.9 : 3.84;
      const base = i * 6;
      tickPositions[base] = Math.cos(a) * r0;
      tickPositions[base + 1] = Math.sin(a) * r0;
      tickPositions[base + 2] = 0;
      tickPositions[base + 3] = Math.cos(a) * r1;
      tickPositions[base + 4] = Math.sin(a) * r1;
      tickPositions[base + 5] = 0;
    }
    const attrDialGeo = track(new THREE.BufferGeometry());
    attrDialGeo.setAttribute('position', new THREE.BufferAttribute(tickPositions, 3));
    const attrDialMat = track(
      new THREE.LineBasicMaterial({
        color: 0x7dd3fc,
        transparent: true,
        opacity: 0,
        blending: THREE.AdditiveBlending,
        depthWrite: false,
      })
    );
    const attrDialTicks = new THREE.LineSegments(attrDialGeo, attrDialMat);
    attributionGroup.add(attrDialTicks);

    const attrSectorPlaneGeo = track(new THREE.PlaneGeometry(9.2, 9.2));
    const attrLayout = computeTokenArcLayout(initModel);
    const attrArcs: Array<{
      id: ScaleLensId | 'other';
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      startAngle: number;
      arcAngle: number;
      midAngle: number;
      colorHex: number;
      focusSmooth: number;
      activeSmooth: number;
      innerRSmooth: number;
      outerRSmooth: number;
      revealDelay: number;
      revealSmooth: number;
    }> = [];

    attrLayout.forEach((seg, idx) => {
      if (seg.arcAngle <= 0.005) return;
      const innerColorHex =
        seg.id === 'cache'
          ? 0x2563eb
          : seg.id === 'input'
            ? 0xf59e0b
            : seg.id === 'reasoning'
              ? 0x8b5cf6
              : 0x06b6d4;
      const outerColorHex =
        seg.id === 'cache'
          ? CPAMP_PRISM.blue
          : seg.id === 'input'
            ? CPAMP_PRISM.amber
            : seg.id === 'reasoning'
              ? CPAMP_PRISM.violet
              : CPAMP_PRISM.cyan;

      const mat = track(
        createAttributionArcMaterial(innerColorHex, outerColorHex, seg.startAngle, seg.arcAngle, SCALE_RING_INNER, SCALE_RING_OUTER)
      );
      const mesh = new THREE.Mesh(attrSectorPlaneGeo, mat);
      mesh.renderOrder = 1;
      attributionGroup.add(mesh);

      attrArcs.push({
        id: seg.id,
        mesh,
        mat,
        startAngle: seg.startAngle,
        arcAngle: seg.arcAngle,
        midAngle: seg.midAngle,
        colorHex: outerColorHex,
        focusSmooth: 1.0,
        activeSmooth: 0.0,
        innerRSmooth: SCALE_RING_INNER,
        outerRSmooth: SCALE_RING_OUTER,
        revealDelay: idx * 0.075,
        revealSmooth: 1.0,
      });
    });

    const ringRaycaster = new THREE.Raycaster();
    const pointerNdc = new THREE.Vector2();
    const inverseRingTransform = new THREE.Matrix4();
    const localRay = new THREE.Ray();
    const ringPlane = new THREE.Plane(new THREE.Vector3(0, 0, 1), 0);
    const localHit = new THREE.Vector3();
    const captureWebglRef = propsRef.current.captureWebglRef;
    if (captureWebglRef) {
      captureWebglRef.current = () => {
        if (!renderer) return null;
        if (composer) {
          composer.render();
        } else {
          renderer.render(scene3d, camera);
        }
        return renderer.domElement;
      };
    }

    const ringHitRef = propsRef.current.scaleRingHitRef;
    if (ringHitRef) {
      ringHitRef.current = (clientX, clientY) => {
        if (propsRef.current.scene !== 'scale' || !attributionGroup.visible || attrAlpha < 0.3) return null;
        const rect = host.getBoundingClientRect();
        pointerNdc.set(((clientX - rect.left) / rect.width) * 2 - 1, 1 - ((clientY - rect.top) / rect.height) * 2);
        ringRaycaster.setFromCamera(pointerNdc, camera);
        inverseRingTransform.copy(attributionGroup.matrixWorld).invert();
        localRay.copy(ringRaycaster.ray).applyMatrix4(inverseRingTransform);
        if (!localRay.intersectPlane(ringPlane, localHit)) return null;
        const radius = Math.hypot(localHit.x, localHit.y);
        const angle = Math.atan2(localHit.y, localHit.x);
        for (const arc of attrArcs) {
          if (arc.id === 'other' || arc.revealSmooth <= 0.02) continue;
          if (radius < arc.innerRSmooth - 0.14 || radius > arc.outerRSmooth + 0.18) continue;
          const offset = THREE.MathUtils.euclideanModulo(angle - arc.startAngle, Math.PI * 2);
          const span = arc.arcAngle * arc.revealSmooth;
          if (offset <= span || offset >= Math.PI * 2 - 0.018 || offset <= span + 0.018) return arc.id;
        }
        return null;
      };
    }

    // Free-floating optical stardust particles inside/around the silk-glass ring (Act 01 visual continuity)
    const RING_DUST_TOTAL = 620;
    const totalArcSpan = Math.max(0.01, attrArcs.reduce((acc, a) => acc + a.arcAngle, 0));
    const ringDustMeta: Array<{
      arcIdx: number;
      angFrac: number;
      radFrac: number;
      isOuterMist: boolean;
      phase: number;
      speed: number;
      baseAlpha: number;
    }> = [];

    const dustPositionsList: number[] = [];
    const dustColorsList: number[] = [];
    const dustSizesList: number[] = [];
    const dustAlphasList: number[] = [];
    const dustColTmp = new THREE.Color();
    const dustIceCol = new THREE.Color(0xf0f9ff);

    attrArcs.forEach((arc, arcIdx) => {
      const share = arc.arcAngle / totalArcSpan;
      const count = Math.max(26, Math.round(RING_DUST_TOTAL * share));
      for (let j = 0; j < count; j++) {
        const seed = arcIdx * 1009 + j;
        const isOuterMist = hash01(seed, 71) > 0.86;
        // Keep a clean margin inside each segment's straight cut ends so black gaps stay crisp
        const angFrac = 0.04 + hash01(seed, 72) * 0.92;
        const radFrac = isOuterMist
          ? 1.01 + hash01(seed, 73) * 0.24
          : 0.16 + Math.pow(hash01(seed, 73), 0.72) * 0.82;
        const phase = hash01(seed, 74) * Math.PI * 2;
        const speed = 0.45 + hash01(seed, 75) * 1.15;
        const isBrightStar = hash01(seed, 76) > 0.84;
        const size = isOuterMist
          ? 1.1 + hash01(seed, 77) * 1.5
          : isBrightStar
            ? 2.2 + hash01(seed, 77) * 1.9
            : 1.0 + hash01(seed, 77) * 1.6;
        const baseAlpha = isOuterMist
          ? 0.2 + hash01(seed, 78) * 0.3
          : isBrightStar
            ? 0.56 + hash01(seed, 78) * 0.36
            : 0.24 + hash01(seed, 78) * 0.42;

        dustColTmp.setHex(arc.colorHex);
        if (isBrightStar) dustColTmp.lerp(dustIceCol, 0.42);

        const ang = arc.startAngle + angFrac * arc.arcAngle;
        const rInit = arc.innerRSmooth + radFrac * (arc.outerRSmooth - arc.innerRSmooth);
        dustPositionsList.push(Math.cos(ang) * rInit, Math.sin(ang) * rInit, (hash01(seed, 79) - 0.5) * 0.06);
        dustColorsList.push(dustColTmp.r, dustColTmp.g, dustColTmp.b);
        dustSizesList.push(size);
        dustAlphasList.push(baseAlpha);
        ringDustMeta.push({ arcIdx, angFrac, radFrac, isOuterMist, phase, speed, baseAlpha });
      }
    });

    const ringDustPosArr = new Float32Array(dustPositionsList);
    const ringDustAlphaArr = new Float32Array(dustAlphasList);
    const ringDustGeo = track(new THREE.BufferGeometry());
    ringDustGeo.setAttribute('position', new THREE.BufferAttribute(ringDustPosArr, 3));
    ringDustGeo.setAttribute('aColor', new THREE.BufferAttribute(new Float32Array(dustColorsList), 3));
    ringDustGeo.setAttribute('aSize', new THREE.BufferAttribute(new Float32Array(dustSizesList), 1));
    ringDustGeo.setAttribute('aAlpha', new THREE.BufferAttribute(ringDustAlphaArr, 1));
    const ringDustMat = track(createRingStardustMaterial());
    const ringDustPts = new THREE.Points(ringDustGeo, ringDustMat);
    ringDustPts.renderOrder = 2;
    attributionGroup.add(ringDustPts);

    // The same light travels from the Act 01 summit and opens the Act 02 ring.
    const scaleIntroGroup = new THREE.Group();
    scaleIntroGroup.position.z = SCALE_RING_Z;
    scaleIntroGroup.visible = false;
    scene3d.add(scaleIntroGroup);

    const scaleCoreMat = track(createSingularityCoreMaterial());
    const scaleCoreMesh = new THREE.Mesh(track(new THREE.PlaneGeometry(3.2, 2.2)), scaleCoreMat);
    scaleIntroGroup.add(scaleCoreMesh);
    const handoffProjection = new THREE.Vector3();
    const handoffOrigin = new THREE.Vector3();


    // =========================================================================
    // ACT 03 (GUESS THE LEAD · SCHEME B): 3D TILTED CONCENTRIC ORBITAL TUNER
    // Morphs directly from Act 02's silk ring into 3 tilted concentric silk orbits
    // with orbiting star-core planets, hover lock-on braking, and gravity re-sort.
    // =========================================================================
    const duelGroup = new THREE.Group();
    duelGroup.position.set(0, SCALE_RING_Y, SCALE_RING_Z);
    scene3d.add(duelGroup);

    const TUNER_HALF_EXTENT = 3.85;
    const duelTrackGeo = track(new THREE.PlaneGeometry(TUNER_HALF_EXTENT * 2, TUNER_HALF_EXTENT * 2));

    const candidates = initModel.ticketCandidates.slice(0, 3);
    const sortedByShare = [...candidates].sort((a, b) =>
      a.isWinner !== b.isWinner ? (a.isWinner ? -1 : 1) : b.model.share_pct - a.model.share_pct
    );
    const rankByName = new Map<string, number>();
    sortedByShare.forEach((cand, rIdx) => rankByName.set(cand.model.name, rIdx));

    const blindRadii = candidates.length === 1 ? [2.28] : candidates.length === 2 ? [2.50, 1.62] : [2.58, 1.95, 1.32];
    const revealedRadii = candidates.length === 1 ? [2.38] : candidates.length === 2 ? [2.58, 1.62] : [2.62, 1.96, 1.32];
    const orbitSpeeds = [0.34, -0.27, 0.43];
    const initAngles = [0.58, 2.74, 4.78];

    const duelOrbs: Array<{
      name: string;
      isWinner: boolean;
      sharePct: number;
      rankIdx: number;
      colorHex: number;
      colorCss: string;
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      blindRadius: number;
      revealedRadius: number;
      radiusSmooth: number;
      bandSmooth: number;
      nodeAngle: number;
      orbitSpeed: number;
      hoverSmooth: number;
      opacity: number;
      winnerSmooth: number;
      focusSmooth: number;
      pulseAge: number;
    }> = [];

    candidates.forEach((cand, idx) => {
      const hex = new THREE.Color(cand.colorHex).getHex();
      const mat = track(createOrbitalTunerTrackMaterial(hex, CPAMP_PRISM.amber, idx * 2.094, TUNER_HALF_EXTENT));
      const speed = orbitSpeeds[idx] ?? 0.34;
      mat.uniforms.uNodeDir.value = speed >= 0 ? 1.0 : -1.0;
      const mesh = new THREE.Mesh(duelTrackGeo, mat);
      mesh.position.z = (2 - idx) * 0.015;
      mesh.renderOrder = 1;
      duelGroup.add(mesh);

      const rankIdx = rankByName.get(cand.model.name) ?? idx;
      duelOrbs.push({
        name: cand.model.name,
        isWinner: cand.isWinner,
        sharePct: cand.model.share_pct,
        rankIdx,
        colorHex: hex,
        colorCss: cand.colorHex,
        mesh,
        mat,
        blindRadius: blindRadii[idx] ?? 1.88,
        revealedRadius: revealedRadii[rankIdx] ?? 1.86,
        radiusSmooth: blindRadii[0] ?? 2.52,
        bandSmooth: 0.28,
        nodeAngle: initAngles[idx] ?? idx * 2.1,
        orbitSpeed: speed,
        hoverSmooth: 0,
        opacity: 0,
        winnerSmooth: 0,
        focusSmooth: 1,
        pulseAge: 99,
      });
    });

    // Living orbital stardust gliding along each tilted Act 03 silk track
    const DUST_PER_ORB = 74;
    const duelDustTotal = Math.max(1, duelOrbs.length * DUST_PER_ORB);
    const duelDustMeta: Array<{
      orbIdx: number;
      baseAng: number;
      radialJitter: number;
      drift: number;
      phase: number;
      speed: number;
      baseAlpha: number;
      zOff: number;
    }> = [];
    const duelDustPosArr = new Float32Array(duelDustTotal * 3);
    const duelDustColorArr = new Float32Array(duelDustTotal * 3);
    const duelDustSizeArr = new Float32Array(duelDustTotal);
    const duelDustAlphaArr = new Float32Array(duelDustTotal);
    const duelDustColTmp = new THREE.Color();
    const duelDustWhite = new THREE.Color(0xf8fafc);

    for (let oi = 0; oi < duelOrbs.length; oi++) {
      const orb = duelOrbs[oi];
      for (let j = 0; j < DUST_PER_ORB; j++) {
        const idx = oi * DUST_PER_ORB + j;
        const s0 = hash01(idx, 80);
        const s1 = hash01(idx, 81);
        const s2 = hash01(idx, 82);
        const s3 = hash01(idx, 83);
        duelDustMeta.push({
          orbIdx: oi,
          baseAng: s0 * Math.PI * 2,
          radialJitter: (s1 - 0.62) * 0.42,
          drift: (s2 - 0.5) * 0.24,
          phase: s3 * Math.PI * 2,
          speed: 0.22 + s2 * 0.46,
          baseAlpha: 0.24 + s1 * 0.54,
          zOff: (s3 - 0.5) * 0.14,
        });
        duelDustColTmp.setHex(orb.colorHex).lerp(duelDustWhite, 0.36 + s2 * 0.52);
        duelDustColorArr[idx * 3] = duelDustColTmp.r;
        duelDustColorArr[idx * 3 + 1] = duelDustColTmp.g;
        duelDustColorArr[idx * 3 + 2] = duelDustColTmp.b;
        duelDustSizeArr[idx] = 2.6 + Math.pow(s1, 2.0) * 5.0;
      }
    }
    const duelDustGeo = track(new THREE.BufferGeometry());
    const duelDustPosAttr = new THREE.BufferAttribute(duelDustPosArr, 3);
    const duelDustAlphaAttr = new THREE.BufferAttribute(duelDustAlphaArr, 1);
    duelDustGeo.setAttribute('position', duelDustPosAttr);
    duelDustGeo.setAttribute('aColor', new THREE.BufferAttribute(duelDustColorArr, 3));
    duelDustGeo.setAttribute('aSize', new THREE.BufferAttribute(duelDustSizeArr, 1));
    duelDustGeo.setAttribute('aAlpha', duelDustAlphaAttr);
    const duelDustMat = track(createRingStardustMaterial());
    const duelDustPts = new THREE.Points(duelDustGeo, duelDustMat);
    duelDustPts.frustumCulled = false;
    duelDustPts.renderOrder = 2;
    duelGroup.add(duelDustPts);

    const duelProjVec = new THREE.Vector3();
    const duelUnprojA = new THREE.Vector3();
    const duelUnprojB = new THREE.Vector3();
    const duelNodeWorld = new THREE.Vector3();
    const guessHitRef = propsRef.current.guessHitRef;
    if (guessHitRef) {
      guessHitRef.current = (clientX, clientY) => {
        if (propsRef.current.scene !== 'guess_lead' || !duelGroup.visible || duelAlpha < 0.25) return null;
        const rect = host.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0) return null;
        pointerNdc.set(((clientX - rect.left) / rect.width) * 2 - 1, 1 - ((clientY - rect.top) / rect.height) * 2);
        ringRaycaster.setFromCamera(pointerNdc, camera);
        inverseRingTransform.copy(duelGroup.matrixWorld).invert();
        localRay.copy(ringRaycaster.ray).applyMatrix4(inverseRingTransform);
        if (!localRay.intersectPlane(ringPlane, localHit)) return null;
        const hitR = Math.hypot(localHit.x, localHit.y);
        let bestName: string | null = null;
        let bestScore = Infinity;
        for (const orb of duelOrbs) {
          if (orb.opacity < 0.16) continue;
          const nx = Math.cos(orb.nodeAngle) * orb.radiusSmooth;
          const ny = Math.sin(orb.nodeAngle) * orb.radiusSmooth;
          const dNode = Math.hypot(localHit.x - nx, localHit.y - ny);
          const dRing = Math.abs(hitR - orb.radiusSmooth);
          const score = Math.min(dNode * 0.65, dRing);
          const maxTol = Math.max(0.32, orb.bandSmooth * 1.12);
          if (score <= maxTol && score < bestScore) {
            bestScore = score;
            bestName = orb.name;
          }
        }
        return bestName;
      };
    }

    // =========================================================================
    // ACT 04 (REMEMBER THE DAY · SCHEME 1): 3D 24-HOUR LUMINOUS HORIZON SPIRES
    // Uncoils Act 03's rings into 24 vertical silk light-blades + obsidian mirror
    // reflections along a glowing horizon axis on the right half of the stage.
    // =========================================================================
    const HORIZON_SPAN = 6.2;
    const HORIZON_HALF = HORIZON_SPAN * 0.5;
    const sundialGroup = new THREE.Group();
    sundialGroup.position.set(1.5, -0.42, SCALE_RING_Z);
    sundialGroup.visible = false;
    scene3d.add(sundialGroup);

    // 7.045 * 0.88 = 6.20, aligning UV [0.06, 0.94] pixel-exact to hour 0..23 [-3.10, +3.10]
    const horizonAxisGeo = track(new THREE.PlaneGeometry(HORIZON_SPAN / 0.88, 1.35));
    const sundialDiscMat = track(createHorizonAxisMaterial());
    const sundialDisc = new THREE.Mesh(horizonAxisGeo, sundialDiscMat);
    sundialGroup.add(sundialDisc);

    // 24 vertical silk spires rising above the horizon + soft inverted mirror reflections below
    const sundialNeedleGeo = track(new THREE.PlaneGeometry(0.56, 1.0));
    interface SundialSpireItem {
      pivot: THREE.Group;
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      reflMesh: THREE.Mesh;
      reflMat: THREE.ShaderMaterial;
      hour: number;
      xPos: number;
      norm: number;
      baseLen: number;
      lenSmooth: number;
      activeSmooth: number;
      focusSmooth: number;
      isPeak: boolean;
      colorCss: string;
    }

    const sundialNeedles: SundialSpireItem[] = [];
    const maxPeakDayH = Math.max(1, ...initModel.peakDayHourly);
    const peakHourIdx = Math.max(0, Math.min(23, initModel.peakDayHourPeak));
    sundialDiscMat.uniforms.uPeakU.value = peakHourIdx / 23;

    for (let hour = 0; hour < 24; hour++) {
      const uFrac = hour / 23;
      const xPos = -HORIZON_HALF + uFrac * HORIZON_SPAN;
      const val = initModel.hasPeakDayHourly ? initModel.peakDayHourly[hour] ?? 0 : 0;
      const norm = val > 0 ? Math.pow(val / maxPeakDayH, 0.72) : 0;
      const isPeak = initModel.hasPeakDayHourly && hour === peakHourIdx && val > 0;
      const baseLen = val > 0 ? 0.54 + norm * 2.52 : 0.24;
      const colorA = isPeak ? CPAMP_PRISM.amber : val > 0 ? CPAMP_PRISM.blue : 0x3b4d71;
      const colorB = isPeak ? 0xfef3c7 : norm > 0.55 ? CPAMP_PRISM.amber : CPAMP_PRISM.cyan;
      const colorCss = isPeak ? '#fbbf24' : norm > 0.55 ? '#f59e0b' : '#60a5fa';

      const pivot = new THREE.Group();
      pivot.position.set(xPos, 0, 0.02 + (isPeak ? 0.08 : norm * 0.04));
      sundialGroup.add(pivot);

      const mat = track(createSundialNeedleMaterial(colorA, colorB));
      mat.uniforms.uPeak.value = isPeak ? 1 : 0;
      mat.uniforms.uIntensity.value = norm;
      mat.uniforms.uReflection.value = 0;

      const mesh = new THREE.Mesh(sundialNeedleGeo, mat);
      mesh.position.y = baseLen * 0.5;
      mesh.scale.y = baseLen;
      pivot.add(mesh);

      const reflMat = track(createSundialNeedleMaterial(colorA, colorB));
      reflMat.uniforms.uPeak.value = isPeak ? 1 : 0;
      reflMat.uniforms.uIntensity.value = norm;
      reflMat.uniforms.uReflection.value = 1;

      const reflMesh = new THREE.Mesh(sundialNeedleGeo, reflMat);
      reflMesh.rotation.z = Math.PI;
      reflMesh.position.y = -baseLen * 0.18;
      reflMesh.scale.y = baseLen * 0.36;
      pivot.add(reflMesh);

      sundialNeedles.push({
        pivot,
        mesh,
        mat,
        reflMesh,
        reflMat,
        hour,
        xPos,
        norm,
        baseLen,
        lenSmooth: baseLen,
        activeSmooth: isPeak ? 1 : 0,
        focusSmooth: isPeak ? 1.15 : 0.68,
        isPeak,
        colorCss,
      });
    }

    // Rising optical stardust motes floating gently across the luminous 24h spire skyline
    const SUNDIAL_DUST_COUNT = 120;
    const sundialDustPosArr = new Float32Array(SUNDIAL_DUST_COUNT * 3);
    const sundialDustColorArr = new Float32Array(SUNDIAL_DUST_COUNT * 3);
    const sundialDustSizeArr = new Float32Array(SUNDIAL_DUST_COUNT);
    const sundialDustAlphaArr = new Float32Array(SUNDIAL_DUST_COUNT);
    const sundialDustMeta: Array<{
      baseX: number;
      baseY: number;
      zOff: number;
      riseSpeed: number;
      phase: number;
      baseAlpha: number;
    }> = [];
    const tmpSunDustCol = new THREE.Color();
    for (let i = 0; i < SUNDIAL_DUST_COUNT; i++) {
      const baseX = (hash01(i, 701) - 0.5) * (HORIZON_SPAN + 0.6);
      const baseY = hash01(i, 702) * 3.1;
      const zOff = (hash01(i, 703) - 0.5) * 0.28;
      const riseSpeed = 0.06 + hash01(i, 704) * 0.14;
      const phase = hash01(i, 705) * Math.PI * 2;
      const baseAlpha = 0.18 + hash01(i, 706) * 0.42;
      sundialDustMeta.push({ baseX, baseY, zOff, riseSpeed, phase, baseAlpha });
      tmpSunDustCol.setHex(i % 3 === 0 ? CPAMP_PRISM.amber : i % 2 === 0 ? CPAMP_PRISM.cyan : CPAMP_PRISM.blue);
      sundialDustColorArr[i * 3] = tmpSunDustCol.r;
      sundialDustColorArr[i * 3 + 1] = tmpSunDustCol.g;
      sundialDustColorArr[i * 3 + 2] = tmpSunDustCol.b;
      sundialDustSizeArr[i] = 1.5 + hash01(i, 707) * 2.5;
      sundialDustAlphaArr[i] = baseAlpha;
    }
    const sundialDustGeo = track(new THREE.BufferGeometry());
    const sundialDustPosAttr = new THREE.BufferAttribute(sundialDustPosArr, 3);
    const sundialDustAlphaAttr = new THREE.BufferAttribute(sundialDustAlphaArr, 1);
    sundialDustGeo.setAttribute('position', sundialDustPosAttr);
    sundialDustGeo.setAttribute('aColor', new THREE.BufferAttribute(sundialDustColorArr, 3));
    sundialDustGeo.setAttribute('aSize', new THREE.BufferAttribute(sundialDustSizeArr, 1));
    sundialDustGeo.setAttribute('aAlpha', sundialDustAlphaAttr);
    const sundialDustMat = track(createRingStardustMaterial());
    const sundialDustPts = new THREE.Points(sundialDustGeo, sundialDustMat);
    sundialGroup.add(sundialDustPts);

    // 3D tilted-plane raycast hit-testing for direct hover/click on any of the 24 vertical spires
    const sundialRaycaster = new THREE.Raycaster();
    const sundialPointerNdc = new THREE.Vector2();
    const sundialPlane = new THREE.Plane();
    const sundialPlaneNormal = new THREE.Vector3();
    const sundialPlanePoint = new THREE.Vector3();
    const sundialHitWorld = new THREE.Vector3();
    const sundialHitLocal = new THREE.Vector3();
    const sundialProjVec = new THREE.Vector3();
    const sundialUnprojA = new THREE.Vector3();
    const sundialUnprojB = new THREE.Vector3();
    const sundialCardVec = new THREE.Vector3();

    const sundialHitRef = propsRef.current.sundialHitRef;
    if (sundialHitRef) {
      sundialHitRef.current = (clientX, clientY) => {
        if (!sundialGroup.visible || sundialAlpha < 0.16) return null;
        const rect = host.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0) return null;
        sundialPointerNdc.x = ((clientX - rect.left) / rect.width) * 2 - 1;
        sundialPointerNdc.y = -((clientY - rect.top) / rect.height) * 2 + 1;
        sundialGroup.updateMatrixWorld();
        sundialPlaneNormal.set(0, 0, 1).transformDirection(sundialGroup.matrixWorld).normalize();
        sundialPlanePoint.set(0, 0, 0).applyMatrix4(sundialGroup.matrixWorld);
        sundialPlane.setFromNormalAndCoplanarPoint(sundialPlaneNormal, sundialPlanePoint);
        sundialRaycaster.setFromCamera(sundialPointerNdc, camera);
        if (!sundialRaycaster.ray.intersectPlane(sundialPlane, sundialHitWorld)) return null;
        sundialHitLocal.copy(sundialHitWorld);
        sundialGroup.worldToLocal(sundialHitLocal);
        if (
          sundialHitLocal.x < -HORIZON_HALF - 0.38 ||
          sundialHitLocal.x > HORIZON_HALF + 0.38 ||
          sundialHitLocal.y < -0.75 ||
          sundialHitLocal.y > 3.45
        ) {
          return null;
        }
        const frac = (sundialHitLocal.x + HORIZON_HALF) / HORIZON_SPAN;
        return THREE.MathUtils.clamp(Math.round(frac * 23), 0, 23);
      };
    }

    // ACT 04 -> ACT 05 ORGANIC SPARK-TO-COLLAPSE-RAY POOL
    // Glowing star-points detach from the dissolving 24H spire tips, fan gently into 3D space,
    // and smoothly stretch by velocity into tapered radial collapse rays converging into (0, 0, 0).
    const sundialReleaseGroup = new THREE.Group();
    sundialReleaseGroup.visible = false;
    scene3d.add(sundialReleaseGroup);

    const releaseTailGeo = track(new THREE.CylinderGeometry(0.002, 0.016, 1.0, 6, 1, true));
    releaseTailGeo.translate(0, 0.5, 0); // y = 0 at leading spark head, y = 1 at feathered vanishing tail
    const releaseHeadGeo = track(new THREE.PlaneGeometry(0.56, 0.56));
    const releaseUpAxis = new THREE.Vector3(0, 1, 0);
    const releasePosTmp = new THREE.Vector3();
    const releaseTanTmp = new THREE.Vector3();

    const SUNDIAL_RELEASE_COUNT = 18;
    const sundialReleases: Array<{
      p0: THREE.Vector3;
      pMid: THREE.Vector3;
      stagger: number;
      baseScale: number;
      head: THREE.Mesh;
      headMat: THREE.ShaderMaterial;
      tail: THREE.Mesh;
      tailMat: THREE.ShaderMaterial;
    }> = [];

    for (let i = 0; i < SUNDIAL_RELEASE_COUNT; i++) {
      const isWarm = i === 0;
      const rayHex = isWarm ? 0x93c5fd : i % 3 === 0 ? 0x38bdf8 : i % 3 === 1 ? 0x3b82f6 : 0x60a5fa;
      const headMat = track(
        createSilkCrestFlareMaterial(isWarm ? 0xfde68a : rayHex, 0xf8fafc)
      );
      headMat.uniforms.uOpacity.value = 0;
      const head = new THREE.Mesh(releaseHeadGeo, headMat);
      head.renderOrder = 3;
      sundialReleaseGroup.add(head);

      const tailMat = track(
        new THREE.ShaderMaterial({
          transparent: true,
          depthWrite: false,
          side: THREE.DoubleSide,
          blending: THREE.AdditiveBlending,
          uniforms: {
            uColor: { value: new THREE.Color(rayHex) },
            uOpacity: { value: 0 },
          },
          vertexShader: `
            varying vec2 vUv;
            void main() {
              vUv = uv;
              gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
            }
          `,
          fragmentShader: `
            uniform vec3 uColor;
            uniform float uOpacity;
            varying vec2 vUv;
            void main() {
              // vUv.y = 0 at leading spark head, 1 at trailing tail tip
              float along = pow(clamp(1.0 - vUv.y, 0.0, 1.0), 1.85);
              float hot = pow(clamp(1.0 - vUv.y, 0.0, 1.0), 5.0);
              vec3 col = mix(uColor, vec3(0.95, 0.98, 1.0), hot * 0.85);
              gl_FragColor = vec4(col, along * uOpacity);
            }
          `,
        })
      );
      const tail = new THREE.Mesh(releaseTailGeo, tailMat);
      tail.renderOrder = 2;
      sundialReleaseGroup.add(tail);

      sundialReleases.push({
        p0: new THREE.Vector3(),
        pMid: new THREE.Vector3(),
        stagger: (i / SUNDIAL_RELEASE_COUNT) * 0.16,
        baseScale: isWarm ? 1.18 : 0.72 + hash01(i, 71) * 0.34,
        head,
        headMat,
        tail,
        tailMat,
      });
    }

    // =========================================================================
    // ACT 05 (POLYPHONY): 3-STAGE OBSIDIAN SILK SINGULARITY SUPERNOVA
    // Stage 1: Inward warp convergence -> Stage 2: Shockwave burst -> Stage 3: Living 3D silk crown
    // =========================================================================
    const burstGroup = new THREE.Group();
    scene3d.add(burstGroup);

    const supernovaCoreGeo = track(new THREE.SphereGeometry(0.76, 32, 32));
    const supernovaCoreMat = track(createSupernovaCoreMaterial(0x38bdf8));
    const supernovaCore = new THREE.Mesh(supernovaCoreGeo, supernovaCoreMat);
    burstGroup.add(supernovaCore);

    // Stage 1: 42 curved inward-rushing theme-blue & ice-white warp streaks flowing straight INTO the core
    const warpStreakGroup = new THREE.Group();
    burstGroup.add(warpStreakGroup);
    const warpStreaks: Array<{ mat: THREE.ShaderMaterial }> = [];
    const WARP_STREAK_COUNT = 42;
    for (let i = 0; i < WARP_STREAK_COUNT; i++) {
      const goldenAng = i * 2.399963229728653;
      const phi = Math.acos(1 - (2 * (i + 0.5)) / WARP_STREAK_COUNT);
      const dir = new THREE.Vector3(
        Math.sin(phi) * Math.cos(goldenAng),
        Math.cos(phi) * 0.72,
        Math.sin(phi) * Math.sin(goldenAng)
      ).normalize();
      const tang = new THREE.Vector3(-dir.z, 0.22, dir.x).normalize();
      const bend = (i % 2 === 0 ? 1 : -1) * (0.42 + hash01(i, 61) * 0.72);
      const outerR = 8.4 + hash01(i, 62) * 3.8;
      const wp0 = dir.clone().multiplyScalar(outerR);
      const wp1 = dir.clone().multiplyScalar(outerR * 0.54).addScaledVector(tang, bend * 0.62);
      const wp2 = dir.clone().multiplyScalar(1.65).addScaledVector(tang, bend * 0.26);
      const wp3 = dir.clone().multiplyScalar(0.02);
      const wCurve = new THREE.CatmullRomCurve3([wp0, wp1, wp2, wp3]);
      const wGeo = track(new THREE.TubeGeometry(wCurve, 24, i % 3 === 0 ? 0.020 : 0.014, 5, false));
      const wHex = i % 3 === 0 ? 0x38bdf8 : i % 3 === 1 ? 0x3b82f6 : 0x2563eb;
      const wMat = track(createWarpConvergeMaterial(wHex, hash01(i, 63)));
      warpStreakGroup.add(new THREE.Mesh(wGeo, wMat));
      warpStreaks.push({ mat: wMat });
    }

    // Stage 2: High-impact anamorphic ignition flare + tri-axial 3D silk shockwaves + 32 light-speed ejecta rays
    const flashGeo = track(new THREE.PlaneGeometry(14.0, 7.2));
    const flashMat = track(createSingularityFlashMaterial(0x38bdf8));
    const flashMesh = new THREE.Mesh(flashGeo, flashMat);
    flashMesh.visible = false;
    flashMesh.renderOrder = 4;
    burstGroup.add(flashMesh);

    const silkWaveGeo = track(new THREE.PlaneGeometry(2.2, 2.2));
    const silkWaves: Array<{
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      delay: number;
      dur: number;
      maxScale: number;
      rot: [number, number, number];
    }> = [];
    (
      [
        { hex: 0x38bdf8, delay: 0.0, dur: 1.38, maxScale: 14.8, rot: [-1.14, 0.24, 0.16], seed: 0.15 },
        { hex: 0x60a5fa, delay: 0.09, dur: 1.50, maxScale: 13.6, rot: [0.88, -0.62, -0.34], seed: 0.68 },
        { hex: 0x2563eb, delay: 0.19, dur: 1.62, maxScale: 16.2, rot: [0.34, 1.02, 0.52], seed: 0.41 },
      ] as const
    ).forEach((spec) => {
      const mat = track(create3DSilkWaveMaterial(spec.hex, spec.seed));
      const mesh = new THREE.Mesh(silkWaveGeo, mat);
      mesh.rotation.set(spec.rot[0], spec.rot[1], spec.rot[2]);
      mesh.visible = false;
      mesh.renderOrder = 3;
      burstGroup.add(mesh);
      silkWaves.push({
        mesh,
        mat,
        delay: spec.delay,
        dur: spec.dur,
        maxScale: spec.maxScale,
        rot: [spec.rot[0], spec.rot[1], spec.rot[2]],
      });
    });

    // 32 transient light-speed radial shock rays that blast out past the screen edges at t=0..0.68s
    const speedRayGroup = new THREE.Group();
    burstGroup.add(speedRayGroup);
    const speedRays: Array<{ mesh: THREE.Mesh; mat: THREE.ShaderMaterial; delay: number; speed: number }> = [];
    const SPEED_RAY_COUNT = 32;
    for (let i = 0; i < SPEED_RAY_COUNT; i++) {
      const ang = i * 2.399963229728653 + 0.4;
      const phi = Math.acos(1 - (2 * (i + 0.5)) / SPEED_RAY_COUNT);
      const rDir = new THREE.Vector3(
        Math.sin(phi) * Math.cos(ang) * 1.32,
        Math.cos(phi) * 0.84,
        Math.min(0.45, Math.sin(phi) * Math.sin(ang) * 0.48)
      ).normalize();
      const rayCurve = new THREE.LineCurve3(
        rDir.clone().multiplyScalar(0.18),
        rDir.clone().multiplyScalar(11.5 + hash01(i, 81) * 4.5)
      );
      const rayGeo = track(new THREE.TubeGeometry(rayCurve, 8, i % 3 === 0 ? 0.018 : 0.011, 4, false));
      const rayHex = i % 3 === 0 ? 0xe0f2fe : i % 2 === 0 ? 0x38bdf8 : 0x60a5fa;
      const rayMat = track(createWarpConvergeMaterial(rayHex, hash01(i, 82)));
      const rayMesh = new THREE.Mesh(rayGeo, rayMat);
      rayMesh.visible = false;
      speedRayGroup.add(rayMesh);
      speedRays.push({
        mesh: rayMesh,
        mat: rayMat,
        delay: hash01(i, 83) * 0.08,
        speed: 1.55 + hash01(i, 84) * 0.65,
      });
    }

    interface BurstCometItem {
      mesh: THREE.Mesh;
      mat: THREE.ShaderMaterial;
      headSprite: THREE.Points;
      headMat: THREE.ShaderMaterial;
      curve: THREE.CatmullRomCurve3;
      activeAtPeak: boolean;
      modelName: string;
      focusSmooth: number;
      delay: number;
    }

    const burstComets: BurstCometItem[] = [];
    const traces = initModel.burstTracks.slice(0, 72);
    const isSerialOnly = initModel.peakConcurrency <= 1;
    const burstCount = isSerialOnly ? 10 : Math.max(24, Math.min(72, traces.length || initModel.peakConcurrency));
    const themeRoyalSilk = new THREE.Color(0x2563eb);
    const themeCyanSilk = new THREE.Color(0x38bdf8);
    const themeAzureSilk = new THREE.Color(0x3b82f6);

    // Distribute activeAtPeak streams on their own uniform 360° Fibonacci sphere
    // so chronological sorting in burstTracks never clusters golden ribbons in one hemisphere.
    const activeFlags = Array.from({ length: burstCount }, (_, i) => {
      const tr = traces[i];
      return isSerialOnly ? i === 0 : tr ? tr.activeAtPeak : i < Math.max(8, initModel.peakConcurrency);
    });
    const activeTotal = Math.max(1, activeFlags.filter(Boolean).length);
    const contextTotal = Math.max(1, burstCount - activeTotal);
    let activeOrdinal = 0;
    let contextOrdinal = 0;

    for (let i = 0; i < burstCount; i++) {
      const trace = traces[i];
      const activeAtPeak = activeFlags[i];
      const slotIdx = activeAtPeak ? activeOrdinal++ : contextOrdinal++;
      const slotTotal = activeAtPeak ? activeTotal : contextTotal;
      const goldenAngle = (slotIdx + (activeAtPeak ? 0 : 0.5)) * 2.399963229728653;
      const phi = Math.acos(1 - (2 * (slotIdx + 0.5)) / slotTotal);
      // Wide cinematic starburst spread — keep z restrained so no filament pokes into the camera lens
      const dir = new THREE.Vector3(
        Math.sin(phi) * Math.cos(goldenAngle) * 1.24,
        Math.cos(phi) * 0.76,
        Math.min(0.46, Math.sin(phi) * Math.sin(goldenAngle) * 0.54)
      ).normalize();

      const len = activeAtPeak ? 5.2 + hash01(i, 11) * 3.2 : 3.0 + hash01(i, 12) * 2.0;
      const tangent = new THREE.Vector3(-dir.z, 0.24, dir.x).normalize();
      const bitangent = new THREE.Vector3().crossVectors(dir, tangent).normalize();
      const swirl = (activeAtPeak ? 1.05 : 1.38) * (i % 2 === 0 ? 1 : -1);

      // Start outside the soft r=0.58 center numeral sanctuary
      const p0 = dir.clone().multiplyScalar(0.58);
      const p1 = dir.clone().multiplyScalar(len * 0.34).addScaledVector(tangent, swirl * 0.52);
      const p2 = dir
        .clone()
        .multiplyScalar(len * 0.72)
        .addScaledVector(tangent, swirl * 0.86)
        .addScaledVector(bitangent, swirl * 0.34);
      const p3 = dir.clone().multiplyScalar(len).addScaledVector(tangent, swirl * 0.42);

      const curve = new THREE.CatmullRomCurve3([p0, p1, p2, p3]);
      const tubeGeo = track(new THREE.TubeGeometry(curve, 28, activeAtPeak ? 0.021 : 0.012, 6, false));

      // Saturated CPAMP theme-blue silk palette (electric royal blue -> sky cyan)
      const blueBase = i % 3 === 0 ? themeCyanSilk : i % 3 === 1 ? themeAzureSilk : themeRoyalSilk;
      const ribbonCol = activeAtPeak
        ? blueBase.clone().lerp(themeCyanSilk, hash01(i, 19) * 0.32)
        : new THREE.Color(0x1d4ed8).lerp(themeRoyalSilk, 0.45);

      const mat = track(createCometRibbonMaterial(ribbonCol, activeAtPeak, hash01(i, 17)));
      const mesh = new THREE.Mesh(tubeGeo, mat);
      mesh.visible = false;
      burstGroup.add(mesh);

      const headGeo = track(new THREE.BufferGeometry());
      headGeo.setAttribute('position', new THREE.BufferAttribute(new Float32Array([p3.x, p3.y, p3.z]), 3));
      headGeo.setAttribute('aScale', new THREE.BufferAttribute(new Float32Array([activeAtPeak ? 1.05 : 0.62]), 1));
      const headMat = track(
        createSoftSparkMaterial(ribbonCol.getHex(), activeAtPeak ? 0.52 : 0.32, activeAtPeak ? 0.82 : 0.36)
      );
      const headSprite = new THREE.Points(headGeo, headMat);
      headSprite.visible = false;
      burstGroup.add(headSprite);

      burstComets.push({
        mesh,
        mat,
        headSprite,
        headMat,
        curve,
        activeAtPeak,
        modelName: trace?.model ?? '',
        focusSmooth: 1.0,
        delay: (i % 14) * 0.024,
      });
    }

    // Stage 2–3: 320 crisp 3D diamond micro-stardust sparks exploding in a spherical shock-shell
    const BURST_DUST_COUNT = 320;
    const burstDustDirs: Array<{
      dx: number;
      dy: number;
      dz: number;
      rShell: number;
      rMax: number;
      isShell: boolean;
      phase: number;
      speed: number;
      baseAlpha: number;
    }> = [];
    const burstDustPosArr = new Float32Array(BURST_DUST_COUNT * 3);
    const burstDustColArr = new Float32Array(BURST_DUST_COUNT * 3);
    const burstDustSizeArr = new Float32Array(BURST_DUST_COUNT);
    const burstDustAlphaArr = new Float32Array(BURST_DUST_COUNT);
    const burstDustTmpCol = new THREE.Color();
    for (let i = 0; i < BURST_DUST_COUNT; i++) {
      const ang = i * 2.399963229728653;
      const phi = Math.acos(1 - (2 * (i + 0.5)) / BURST_DUST_COUNT);
      const isShell = i < 140;
      const dx = Math.sin(phi) * Math.cos(ang) * (isShell ? 1.28 : 1.22);
      const dy = Math.cos(phi) * (isShell ? 0.86 : 0.80);
      const dz = Math.min(0.55, Math.sin(phi) * Math.sin(ang) * 0.68);
      const rShell = 0.25 + hash01(i, 74) * 0.35;
      const rMax = isShell ? 4.8 + hash01(i, 75) * 4.6 : 2.6 + hash01(i, 75) * 5.6;
      burstDustDirs.push({
        dx,
        dy,
        dz,
        rShell,
        rMax,
        isShell,
        phase: hash01(i, 76) * Math.PI * 2,
        speed: 0.75 + hash01(i, 77) * 1.65,
        baseAlpha: isShell ? 0.52 + hash01(i, 78) * 0.44 : 0.26 + hash01(i, 78) * 0.50,
      });
      burstDustPosArr[i * 3] = dx * rShell;
      burstDustPosArr[i * 3 + 1] = dy * rShell;
      burstDustPosArr[i * 3 + 2] = dz * rShell;
      burstDustTmpCol.setHex(i % 4 === 0 ? 0xe0f2fe : i % 2 === 0 ? 0x38bdf8 : 0x60a5fa);
      burstDustColArr[i * 3] = burstDustTmpCol.r;
      burstDustColArr[i * 3 + 1] = burstDustTmpCol.g;
      burstDustColArr[i * 3 + 2] = burstDustTmpCol.b;
      burstDustSizeArr[i] = isShell ? 2.2 + hash01(i, 79) * 3.8 : 1.5 + hash01(i, 79) * 3.6;
      burstDustAlphaArr[i] = 0;
    }
    const burstDustGeo = track(new THREE.BufferGeometry());
    const burstDustPosAttr = new THREE.BufferAttribute(burstDustPosArr, 3);
    const burstDustAlphaAttr = new THREE.BufferAttribute(burstDustAlphaArr, 1);
    burstDustGeo.setAttribute('position', burstDustPosAttr);
    burstDustGeo.setAttribute('aColor', new THREE.BufferAttribute(burstDustColArr, 3));
    burstDustGeo.setAttribute('aSize', new THREE.BufferAttribute(burstDustSizeArr, 1));
    burstDustGeo.setAttribute('aAlpha', burstDustAlphaAttr);
    const burstDustMat = track(createRingStardustMaterial());
    const burstDustPts = new THREE.Points(burstDustGeo, burstDustMat);
    burstGroup.add(burstDustPts);

    // =========================================================================
    // ACT 06 (RECEIPT): ACT-01 SIGNATURE RISING BOKEH ORBS & EMBER FIELD
    // Softly glowing multi-scale sapphire, ice-white, and emerald/amber bokeh
    // particles ascending gently around the steady black-titanium pass silhouette
    // with zero distracting geometric lines and zero card wobble.
    // =========================================================================
    const receiptGroup = new THREE.Group();
    receiptGroup.position.set(0, 0.04, -0.8);
    scene3d.add(receiptGroup);

    const RECEIPT_DUST_COUNT = 220;
    const receiptDustPosArr = new Float32Array(RECEIPT_DUST_COUNT * 3);
    const receiptDustColArr = new Float32Array(RECEIPT_DUST_COUNT * 3);
    const receiptDustSizeArr = new Float32Array(RECEIPT_DUST_COUNT);
    const receiptDustAlphaArr = new Float32Array(RECEIPT_DUST_COUNT);
    const receiptDustMeta: Array<{
      baseX: number;
      baseY: number;
      baseZ: number;
      speed: number;
      phase: number;
      swayAmp: number;
      baseAlpha: number;
      kind: 'blue' | 'white' | 'emerald' | 'amber';
    }> = [];
    const rDustCol = new THREE.Color();
    for (let i = 0; i < RECEIPT_DUST_COUNT; i++) {
      // Cluster 65% of bokeh orbs softly framing the pass halo (left/right/top/bottom aura),
      // and scatter 35% gently across the wider dark cosmos so there is no hard wall.
      const isHaloOrb = i < Math.floor(RECEIPT_DUST_COUNT * 0.65);
      let baseX: number;
      let baseY: number;
      if (isHaloOrb) {
        const side = i % 2 === 0 ? -1 : 1;
        // Soft Gaussian-like proximity right outside the vertical pass edge (x = 1.85..3.8)
        baseX = side * (1.72 + Math.pow(hash01(i, 92), 1.35) * 2.45);
        baseY = (hash01(i, 93) - 0.52) * 5.8;
      } else {
        baseX = (hash01(i, 92) - 0.5) * 11.8;
        baseY = (hash01(i, 93) - 0.5) * 6.6;
      }
      const baseZ = -2.2 + hash01(i, 94) * 2.8;
      const roll = hash01(i, 99);
      const kind: 'blue' | 'white' | 'emerald' | 'amber' =
        roll < 0.14 ? 'amber' : roll < 0.38 ? 'emerald' : roll < 0.56 ? 'white' : 'blue';
      const sizeRoll = hash01(i, 98);
      // Multi-scale Act-01 bokeh orbs: mostly fine 2–4px specks plus dreamy 5–9px bokeh circles
      const orbSize =
        sizeRoll > 0.84
          ? 5.2 + hash01(i, 100) * 4.2
          : 1.9 + sizeRoll * 3.1;

      receiptDustMeta.push({
        baseX,
        baseY,
        baseZ,
        speed: 0.14 + hash01(i, 95) * 0.32,
        phase: hash01(i, 96) * Math.PI * 2,
        swayAmp: 0.08 + hash01(i, 101) * 0.18,
        baseAlpha: isHaloOrb ? 0.30 + hash01(i, 97) * 0.48 : 0.18 + hash01(i, 97) * 0.34,
        kind,
      });
      receiptDustPosArr[i * 3] = baseX;
      receiptDustPosArr[i * 3 + 1] = baseY;
      receiptDustPosArr[i * 3 + 2] = baseZ;
      rDustCol.setHex(
        kind === 'amber'
          ? 0xfbbf24
          : kind === 'emerald'
            ? 0x34d399
            : kind === 'white'
              ? 0xe8f4ff
              : 0x74b2ff
      );
      receiptDustColArr[i * 3] = rDustCol.r;
      receiptDustColArr[i * 3 + 1] = rDustCol.g;
      receiptDustColArr[i * 3 + 2] = rDustCol.b;
      receiptDustSizeArr[i] = orbSize;
      receiptDustAlphaArr[i] = 0;
    }
    const receiptDustGeo = track(new THREE.BufferGeometry());
    receiptDustGeo.setAttribute('position', new THREE.BufferAttribute(receiptDustPosArr, 3));
    receiptDustGeo.setAttribute('aColor', new THREE.BufferAttribute(receiptDustColArr, 3));
    receiptDustGeo.setAttribute('aSize', new THREE.BufferAttribute(receiptDustSizeArr, 1));
    receiptDustGeo.setAttribute('aAlpha', new THREE.BufferAttribute(receiptDustAlphaArr, 1));
    const receiptDustMat = track(createBokehOrbMaterial());
    const receiptDustPts = new THREE.Points(receiptDustGeo, receiptDustMat);
    receiptGroup.add(receiptDustPts);

    // =========================================================================
    // CONTINUOUS CROSS-FADE & LIVE DATA-ATTRIBUTION ANIMATION LOOP
    // =========================================================================
    let rafId = 0;
    let lastTime = performance.now();
    let elapsed = 0;
    let firstFrameNotified = false;
    let smoothedYaw = 0;
    let smoothedPitch = 0;
    let collapseProgress = 0;
    let burstAge = 0;
    let prevBloomed = false;
    let prevScene: AfterEnterSceneId = propsRef.current.scene;
    const initScene = propsRef.current.scene;
    let prevLens: ScaleLensId = propsRef.current.scaleLens ?? 'total';
    let prevSoloNonce = propsRef.current.soloPulseNonce ?? 0;
    let prevEnsembleNonce = propsRef.current.guessEnsembleNonce ?? 0;
    let prevSigNonce = propsRef.current.signaturePlayNonce ?? 0;
    let prevMaterial: KeycapMaterialId = propsRef.current.keycapMaterial;
    let prevRevealed = Boolean(propsRef.current.guessedModel);
    let prevKeycapPress = 0;
    let lensWaveAge = 99;
    let sigCascadeAge = 99;
    let identityForgeAge = initScene === 'identity' ? 10 : 99;
    let identityReforgeAge = 99;
    let warpPulse = 0;

    const isTheaterScene = (sc: AfterEnterSceneId) =>
      sc === 'overture' ||
      sc === 'first_light' ||
      sc === 'scale' ||
      sc === 'guess_lead' ||
      sc === 'remember_day' ||
      sc === 'polyphony';

    // Continuous per-layer alphas (ZERO boolean pops!)
    const initDir: VisualDirectionId = propsRef.current.visualDirection ?? 'orbital';
    let theaterWashAlpha = isTheaterScene(initScene) ? 1 : 0;
    let starOpacity =
      initScene === 'overture' || initScene === 'first_light'
        ? 0.36
        : isTheaterScene(initScene)
          ? 0.14
          : 0.85;
    let spotX = 0.5;
    let spotY = 0.52;
    let coneMode =
      initScene === 'overture' || initScene === 'first_light'
        ? 3
        : initScene === 'remember_day'
          ? 1
          : initScene === 'polyphony'
            ? 2
            : 0;
    const initColorA =
      initScene === 'overture' || initScene === 'first_light'
        ? 0x3b82f6
        : initScene === 'remember_day'
          ? CPAMP_PRISM.amber
          : CPAMP_PRISM.blue;
    const initColorB =
      initScene === 'overture' || initScene === 'first_light'
        ? 0x0a5eff
        : initScene === 'remember_day'
          ? CPAMP_PRISM.blue
          : CPAMP_PRISM.cyan;
    const theaterColorA = new THREE.Color(initColorA);
    const theaterColorB = new THREE.Color(initColorB);
    const targetTheaterA = new THREE.Color(initColorA);
    const targetTheaterB = new THREE.Color(initColorB);

    // Pre-seed theater wash uniforms before frame 1 so loading -> Act 00 never sweeps across Mode 1/2 spotlights
    theaterWashMat.uniforms.uConeMode.value = coneMode;
    theaterWashMat.uniforms.uOpacity.value = theaterWashAlpha;
    (theaterWashMat.uniforms.uColorA.value as THREE.Color).copy(theaterColorA);
    (theaterWashMat.uniforms.uColorB.value as THREE.Color).copy(theaterColorB);
    theaterWashMat.uniforms.uSpotX.value = spotX;
    theaterWashMat.uniforms.uSpotY.value = spotY;
    theaterWashMesh.visible = theaterWashAlpha > 0.004;

    let overtureAstrolabeAlpha = initScene === 'overture' ? 1 : 0;
    let ovLaunchStartMs = -1;
    let ovFirstLightHandoffAge = 10;
    let coreAlpha = initScene === 'identity' || initScene === 'after_enter' ? 1 : 0;
    let prismDirAlpha = initDir === 'prism' ? 1 : 0;
    let orbitalDirAlpha = initDir === 'orbital' ? 1 : 0;
    let signalDirAlpha = initDir === 'signal' ? 1 : 0;
    let fanAlpha = 0;
    let circadianAlpha = initScene === 'identity' || initScene === 'after_enter' ? 1 : 0;
    let attrAlpha = 0;
    let signalAttrAlpha = 0;

    let scaleIntroStartMs = initScene === 'scale' ? performance.now() : -1;
    let scaleFromFirstLight = false;
    let duelIntroStartMs = initScene === 'guess_lead' ? performance.now() : -1;
    let duelFromScale = false;
    let duelOriginX = 0;
    let duelOriginY = SCALE_RING_Y;
    let duelOriginScale = 0.84;
    let sundialIntroStartMs = initScene === 'remember_day' ? performance.now() : -1;
    let sundialCollapseFromDay = false;
    let sundialCollapseAge = 10;
    let duelAlpha = initScene === 'guess_lead' ? 1 : 0;
    let sundialAlpha = initScene === 'remember_day' ? 1 : 0;
    let prevSundialPulseNonce = propsRef.current.sundialPulseNonce ?? 0;
    let sundialPulseAge = 10;
    let prevClimaxEntryNonce = propsRef.current.climaxEntryNonce ?? 0;
    let warpConvergeAge = 0;
    let burstAlpha = initScene === 'polyphony' ? 1 : 0;
    let receiptAlpha = initScene === 'receipt' ? 1 : initScene === 'after_enter' ? 0.48 : 0;
    let finaleSealAge = 10;
    let finaleDockFromIdentity = false;
    let dockStartX = 0;
    let dockStartY = 0;
    let dockStartScale = 1;
    let dockStartRotX = 0;
    let dockStartRotY = 0;
    let dockStartRotZ = 0;
    let horizonAlpha = 0;
    let attrRotZ = 0;
    let smoothedHourU = (propsRef.current.selectedDayHour ?? initModel.peakDayHourPeak) / 23;

    const rawAudio: AudioEnergy = { bass: 0, mid: 0, high: 0, overall: 0, active: false };
    const smoothAudio: AudioEnergy = { bass: 0, mid: 0, high: 0, overall: 0, active: false };

    const targetBg = new THREE.Color();
    const targetFog = new THREE.Color();
    const targetCamPos = new THREE.Vector3();
    const targetLookVec = new THREE.Vector3();
    const tmpColA = new THREE.Color();
    const tmpColB = new THREE.Color();
    const tmpColC = new THREE.Color();
    const tmpRim = new THREE.Color();
    const tmpAccent = new THREE.Color(CPAMP_PRISM.blue);
    const headPt = new THREE.Vector3();
    const selectedWashColor = new THREE.Color();

    const animate = (now: number) => {
      rafId = window.requestAnimationFrame(animate);
      const cur = propsRef.current;
      if (cur.suspended) {
        lastTime = now;
        return;
      }
      const rawDt = Math.min(0.05, Math.max(0.001, (now - lastTime) / 1000));
      lastTime = now;
      const motionScale = cur.reducedMotion ? 0.15 : cur.slowMo ? 0.18 : 1.0;
      const dt = rawDt * motionScale;
      elapsed += dt;

      if (cur.sampleAudioEnergy && !cur.reducedMotion) {
        cur.sampleAudioEnergy(rawAudio);
        const atk = 1 - Math.exp(-16 * rawDt);
        const rel = 1 - Math.exp(-5.5 * rawDt);
        smoothAudio.bass += (rawAudio.bass - smoothAudio.bass) * (rawAudio.bass > smoothAudio.bass ? atk : rel);
        smoothAudio.mid += (rawAudio.mid - smoothAudio.mid) * (rawAudio.mid > smoothAudio.mid ? atk : rel);
        smoothAudio.high += (rawAudio.high - smoothAudio.high) * (rawAudio.high > smoothAudio.high ? atk : rel);
        smoothAudio.overall += (rawAudio.overall - smoothAudio.overall) * (rawAudio.overall > smoothAudio.overall ? atk : rel);
        smoothAudio.active = rawAudio.active;
      } else {
        smoothAudio.bass *= 0.88;
        smoothAudio.mid *= 0.88;
        smoothAudio.high *= 0.88;
        smoothAudio.overall *= 0.88;
        smoothAudio.active = false;
      }

      // Scene transition triggers
      if (prevScene !== cur.scene) {
        if (cur.scene === 'scale') {
          scaleIntroStartMs = performance.now();
          scaleFromFirstLight = prevScene === 'first_light' && !cur.reducedMotion;
          attrRotZ = 0;
        } else {
          scaleFromFirstLight = false;
        }
        if (cur.scene === 'guess_lead') {
          duelIntroStartMs = performance.now();
          duelFromScale = prevScene === 'scale' && !cur.reducedMotion;
          if (duelFromScale) {
            duelOriginX = attributionGroup.position.x;
            duelOriginY = attributionGroup.position.y;
            duelOriginScale = attributionGroup.scale.x > 0.1 ? attributionGroup.scale.x : 0.84;
            duelGroup.position.set(duelOriginX, duelOriginY, SCALE_RING_Z);
            duelGroup.rotation.set(0, 0, 0);
            duelGroup.scale.setScalar(duelOriginScale);
            duelAlpha = 1;
            attrAlpha = 1;
          }
        } else {
          duelFromScale = false;
        }
        if (cur.scene === 'remember_day') {
          sundialIntroStartMs = performance.now();
          sundialPulseAge = 0;
          sundialCollapseFromDay = false;
          sundialCollapseAge = 10;
        }
        if (cur.scene === 'polyphony') {
          if (prevScene === 'remember_day' && !cur.reducedMotion) {
            sundialCollapseFromDay = true;
            sundialCollapseAge = 0;
            sundialAlpha = 1;
            // Snapshot exact 3D world tip coordinates of the top active pillars so luminous star-points detach cleanly
            sundialGroup.updateMatrixWorld(true);
            const ranked = [...sundialNeedles]
              .sort((a, b) => (a.isPeak === b.isPeak ? b.norm - a.norm : a.isPeak ? -1 : 1))
              .slice(0, SUNDIAL_RELEASE_COUNT);
            ranked.forEach((sn, idx) => {
              const rel = sundialReleases[idx];
              if (!rel) return;
              const tipH = Math.max(0.28, sn.lenSmooth || sn.baseLen);
              rel.p0.set(0, tipH, 0);
              sn.pivot.localToWorld(rel.p0);
              // Curved inward gravity control point: immediate sweep toward (0, 0, 0) with gentle 3D spiral depth (zero hover)
              const goldenAng = idx * 2.399963229728653 + 0.45;
              const curveBend = 0.55 + hash01(idx, 73) * 0.95;
              rel.pMid.set(
                rel.p0.x * 0.48 + Math.cos(goldenAng) * curveBend,
                rel.p0.y * 0.48 + Math.sin(goldenAng) * curveBend * 0.7,
                rel.p0.z * 0.5 + (hash01(idx, 74) - 0.5) * 2.2
              );
              rel.stagger = (idx / SUNDIAL_RELEASE_COUNT) * 0.08;
            });
          } else {
            sundialCollapseFromDay = false;
            sundialCollapseAge = 10;
          }
        } else {
          sundialCollapseFromDay = false;
          sundialCollapseAge = 10;
        }
        if (!cur.reducedMotion) {
          const isCalmHandoff =
            (prevScene === 'overture' && cur.scene === 'first_light') ||
            (prevScene === 'first_light' && cur.scene === 'scale') ||
            (prevScene === 'scale' && cur.scene === 'guess_lead') ||
            (prevScene === 'guess_lead' && cur.scene === 'remember_day') ||
            (prevScene === 'remember_day' && cur.scene === 'polyphony') ||
            (prevScene === 'identity' && cur.scene === 'after_enter');
          if (!isCalmHandoff) {
            warpPulse = Math.min(0.85, warpPulse + 0.48);
            lensWaveAge = 0;
          }
          if (cur.scene === 'first_light' && prevScene === 'overture') {
            ovFirstLightHandoffAge = 0;
            ovLaunchStartMs = -1;
          }
          if (cur.scene === 'identity') {
            sigCascadeAge = 0;
            identityForgeAge = 0;
            identityReforgeAge = 99;
            crestPulseAge = 0.25;
            // Seed silk strands along Act 06's obsidian ledger perimeter so they unwind & weave smoothly
            for (let s = 0; s < 3; s++) {
              const src = ledgerStartStrands[s];
              const dst = liveCrestStrands[s];
              for (let i = 0; i <= CREST_SAMPLES; i++) {
                dst[i].x = src[i].x * 1.15 + 1.55;
                dst[i].y = src[i].y * 1.15;
                dst[i].z = src[i].z;
              }
            }
          } else if (cur.scene === 'after_enter') {
            if (prevScene === 'identity') {
              finaleDockFromIdentity = true;
              finaleSealAge = 0;
              crestPulseAge = 99;
              dockStartX = coreGroup.position.x;
              dockStartY = coreGroup.position.y;
              dockStartScale = coreGroup.scale.x || 1;
              dockStartRotX = crestGroup.rotation.x;
              dockStartRotY = crestGroup.rotation.y;
              dockStartRotZ = crestGroup.rotation.z;
              coreAlpha = 1;
            } else {
              finaleDockFromIdentity = false;
              finaleSealAge = 10;
              coreAlpha = 0;
            }
          } else {
            finaleDockFromIdentity = false;
          }
        } else if (cur.scene === 'identity') {
          identityForgeAge = 10;
          finaleDockFromIdentity = false;
        } else if (cur.scene === 'after_enter') {
          finaleDockFromIdentity = false;
          finaleSealAge = 10;
        }
        prevScene = cur.scene;
      }

      if (prevMaterial !== cur.keycapMaterial) {
        prevMaterial = cur.keycapMaterial;
        if (cur.scene === 'identity' && !cur.reducedMotion && identityForgeAge > 0.55) {
          identityReforgeAge = 0;
          crestPulseAge = 0;
        }
      }

      const nextCrestRole: AfterEnterRoleId = cur.identityRole ?? cur.model.primaryRole.id;
      if (nextCrestRole !== currentCrestRole) {
        currentCrestRole = nextCrestRole;
        targetCrestTopo = buildSilkCrestTopology(currentCrestRole, CREST_SAMPLES);
        crestMorphAge = 0;
        crestPulseAge = 0;
      }

      const activeLens: ScaleLensId = cur.scaleLens ?? 'total';
      if (prevLens !== activeLens) {
        prevLens = activeLens;
        if (!cur.reducedMotion) lensWaveAge = 0;
      }

      // Act 03 solo / reveal pulse triggers
      const isDuelRevealed = Boolean(cur.guessedModel) || cur.model.guessMode === 'solo';
      if (isDuelRevealed && !prevRevealed) {
        prevRevealed = true;
        duelOrbs.forEach((orb) => {
          if (orb.isWinner) orb.pulseAge = 0;
        });
      } else if (!isDuelRevealed) {
        prevRevealed = false;
      }
      if ((cur.soloPulseNonce ?? 0) !== prevSoloNonce) {
        prevSoloNonce = cur.soloPulseNonce ?? 0;
        duelOrbs.forEach((orb) => {
          if (orb.name === cur.soloModelName) orb.pulseAge = 0;
        });
      }
      if ((cur.guessEnsembleNonce ?? 0) !== prevEnsembleNonce) {
        prevEnsembleNonce = cur.guessEnsembleNonce ?? 0;
        duelOrbs.forEach((orb) => {
          orb.pulseAge = -orb.rankIdx * 0.22;
        });
      }

      // Act 04 sundial lock sonic ripple trigger
      if ((cur.sundialPulseNonce ?? 0) !== prevSundialPulseNonce) {
        prevSundialPulseNonce = cur.sundialPulseNonce ?? 0;
        sundialPulseAge = 0;
      }

      // Act 05 climax entry / slow-mo replay reset
      if ((cur.climaxEntryNonce ?? 0) !== prevClimaxEntryNonce) {
        prevClimaxEntryNonce = cur.climaxEntryNonce ?? 0;
        warpConvergeAge = 0;
        burstAge = 0;
        prevBloomed = false;
        burstComets.forEach((bc) => {
          bc.mat.uniforms.uProgress.value = 0.04;
        });
      }

      // Act 07 signature replay harmonic silk pulse trigger
      if ((cur.signaturePlayNonce ?? 0) !== prevSigNonce) {
        prevSigNonce = cur.signaturePlayNonce ?? 0;
        sigCascadeAge = 0;
        crestPulseAge = 0;
      }
      crestMorphAge += rawDt;
      crestPulseAge += rawDt;
      finaleSealAge += rawDt;

      // Subtle serene forward breath the instant user clicks Enter on Act 00 (zero jarring shockwave flash)
      if (cur.scene === 'overture' && cur.keycapPress > 0.01 && prevKeycapPress <= 0.01) {
        if (!cur.reducedMotion) {
          warpPulse = Math.max(warpPulse, 0.24);
        }
      }
      prevKeycapPress = cur.scene === 'overture' ? cur.keycapPress : 0;

      if (lensWaveAge < 3.0) lensWaveAge += rawDt;
      if (sigCascadeAge < 5.0) sigCascadeAge += rawDt;
      if (identityForgeAge < 6.0) identityForgeAge += rawDt;
      if (identityReforgeAge < 4.0) identityReforgeAge += rawDt;
      warpPulse *= Math.exp(-2.4 * rawDt);

      const targetCollapse = cur.scene === 'overture' ? cur.keycapPress : 0;
      if (cur.scene === 'overture' && targetCollapse > 0.5) {
        if (ovLaunchStartMs < 0) ovLaunchStartMs = now;
      } else {
        ovLaunchStartMs = -1;
      }
      if (ovFirstLightHandoffAge < 2.0) ovFirstLightHandoffAge += rawDt;
      collapseProgress +=
        (targetCollapse - collapseProgress) * (cur.reducedMotion ? 0.5 : 1 - Math.exp(-7.2 * rawDt));

      const rig = SCENE_RIGS[cur.scene];
      const camDamp = cur.reducedMotion ? 0.45 : 1 - Math.exp(-3.2 * rawDt);
      const fadeDamp = cur.reducedMotion ? 0.55 : 1 - Math.exp(-4.4 * rawDt);
      const dragDamp = cur.reducedMotion ? 0.5 : 1 - Math.exp(-8.5 * rawDt);
      smoothedYaw += (cur.orbitAngles.yaw - smoothedYaw) * dragDamp;
      smoothedPitch += (cur.orbitAngles.pitch - smoothedPitch) * dragDamp;

      targetBg.setHex(rig.bgHex);
      targetFog.setHex(rig.fogHex);
      (scene3d.background as THREE.Color).lerp(targetBg, camDamp);
      fog.color.lerp(targetFog, camDamp);
      fog.density += (rig.fogDensity - fog.density) * camDamp;

      const scaleIntroAge =
        cur.scene === 'scale'
          ? cur.reducedMotion
            ? 10.0
            : scaleIntroStartMs > 0
              ? Math.max(0, (now - scaleIntroStartMs) / 1000)
              : 10.0
          : 0;
      const detonationSpike =
        cur.scene === 'polyphony' && cur.climaxBloomed && !cur.reducedMotion && burstAge < 1.05
          ? Math.exp(-burstAge * 4.8)
          : 0;
      const buildupPull =
        cur.scene === 'polyphony' && !cur.climaxBloomed && !cur.reducedMotion
          ? THREE.MathUtils.clamp(warpConvergeAge / 1.48, 0, 1)
          : 0;

      // Act 07 quiet silk-weaving assembly & sound-signature resonance (zero explosive spike)
      const prismAssemble =
        cur.scene === 'identity' && !cur.reducedMotion
          ? THREE.MathUtils.smoothstep(identityForgeAge, 0.12, 0.95)
          : 1;
      const soundResonance =
        cur.scene === 'identity' && !cur.reducedMotion && sigCascadeAge < 2.6
          ? Math.sin(Math.min(1, sigCascadeAge / 0.16) * (Math.PI * 0.5)) * Math.exp(-sigCascadeAge * 1.25)
          : 0;
      const quietBloomLift =
        cur.scene === 'identity' && !cur.reducedMotion
          ? Math.sin(Math.min(1, identityForgeAge / 1.25) * Math.PI) * 0.08 + soundResonance * 0.12
          : 0;

      const sealRippleLift =
        cur.scene === 'after_enter' && !cur.reducedMotion && finaleSealAge >= 0.34 && finaleSealAge < 0.95
          ? Math.sin(((finaleSealAge - 0.34) / 0.61) * Math.PI) * 0.28
          : 0;

      if (bloomPass) {
        const extraClimax =
          cur.scene === 'polyphony' && cur.climaxBloomed ? 0.08 + detonationSpike * 0.92 : 0;
        const extraCollapse = cur.scene === 'overture' ? collapseProgress * 0.03 : 0;
        const extraAudio = smoothAudio.bass * 0.06;
        const targetStrength = cur.reducedMotion
          ? Math.min(0.28, rig.bloomStrength)
          : rig.bloomStrength + extraClimax + quietBloomLift + sealRippleLift + extraCollapse + extraAudio;
        const bloomDamp = detonationSpike > 0.2 ? Math.min(1, rawDt * 18) : camDamp;
        bloomPass.strength += (targetStrength - bloomPass.strength) * bloomDamp;
      }

      // Smooth cinematic camera glide + Act 05 dolly-zoom implosion & concussion recoil
      targetCamPos.set(...rig.pos);
      targetLookVec.set(...rig.look);
      let targetFov = rig.fov;
      if (!cur.reducedMotion) {
        if (cur.scene === 'overture') {
          const cEase = collapseProgress * collapseProgress;
          targetCamPos.x += Math.sin(elapsed * 0.2) * 0.14 * (1 - cEase);
          targetCamPos.y += Math.cos(elapsed * 0.17) * 0.07 * (1 - cEase);
          // Smooth continuous glide straight into first_light's z=9.9 (zero lunge-and-rebound)
          targetCamPos.z = THREE.MathUtils.lerp(targetCamPos.z, 10.0, cEase);
          targetFov = rig.fov;
        } else if (cur.scene === 'first_light') {
          if (cur.firstLightExitStartedAt != null) {
            const flExitRaw = THREE.MathUtils.clamp((now - cur.firstLightExitStartedAt) / FIRST_LIGHT_HANDOFF_MS, 0, 1);
            const flExitEase =
              flExitRaw < 0.5
                ? 4 * flExitRaw * flExitRaw * flExitRaw
                : 1 - Math.pow(-2 * flExitRaw + 2, 3) / 2;
            const scaleRig = SCENE_RIGS.scale;
            targetCamPos.set(
              THREE.MathUtils.lerp(rig.pos[0], scaleRig.pos[0], flExitEase),
              THREE.MathUtils.lerp(rig.pos[1], scaleRig.pos[1], flExitEase),
              THREE.MathUtils.lerp(rig.pos[2], scaleRig.pos[2], flExitEase)
            );
            targetLookVec.set(
              THREE.MathUtils.lerp(rig.look[0], scaleRig.look[0], flExitEase),
              THREE.MathUtils.lerp(rig.look[1], scaleRig.look[1], flExitEase),
              THREE.MathUtils.lerp(rig.look[2], scaleRig.look[2], flExitEase)
            );
            targetFov = THREE.MathUtils.lerp(rig.fov, scaleRig.fov, flExitEase);
          } else {
            targetCamPos.x += Math.sin(elapsed * 0.14) * 0.2;
            targetCamPos.y += Math.cos(elapsed * 0.12) * 0.06;
          }
        } else if (cur.scene === 'polyphony') {
          if (cur.climaxBloomed) {
            const a = elapsed * 0.2 + smoothedYaw * 0.85;
            const recoilPush = burstAge < 1.2 ? Math.sin(Math.min(1, burstAge / 0.11) * (Math.PI * 0.5)) * Math.exp(-burstAge * 3.2) * 1.85 : 0;
            const r = 11.4 + recoilPush - smoothAudio.bass * 0.36;
            // Damped high-frequency concussion micro-shake on exact drop impact (0..0.42s)
            const shakeEnv = burstAge < 0.44 ? Math.exp(-burstAge * 8.8) * 0.18 : 0;
            const shakeX = Math.sin(burstAge * 68.0) * shakeEnv;
            const shakeY = Math.cos(burstAge * 54.0 + 1.1) * shakeEnv * 0.78;
            targetCamPos.set(
              Math.sin(a) * r + shakeX,
              0.95 + Math.sin(a * 0.65) * 0.55 + smoothedPitch * 1.6 + shakeY,
              Math.cos(a) * r
            );
            targetLookVec.set(shakeX * 0.35, -0.1 + shakeY * 0.35, 0);
            // Dolly-zoom FOV punch: snaps wide open on detonation, breathes smoothly back
            targetFov = rig.fov + detonationSpike * 13.5;
          } else {
            // Calm, steady pre-drop approach (saves the big kinetic contrast for the detonation)
            targetCamPos.set(
              Math.sin(elapsed * 0.65) * 0.32,
              0.35 + Math.cos(elapsed * 0.55) * 0.22,
              THREE.MathUtils.lerp(13.4, 11.2, buildupPull)
            );
            targetLookVec.set(0, 0, 0);
          }
        } else if (cur.scene === 'identity') {
          // 06 -> 07 Quiet darkroom macro glide: calm slow focus-in (zero concussion or snap-out)
          const macroGlide = 1 - Math.pow(1 - Math.min(1, identityForgeAge / 1.4), 3);
          targetCamPos.z += (1 - macroGlide) * 1.15;
          targetCamPos.x += Math.sin(elapsed * 0.22) * 0.08 + smoothedYaw * 0.28;
          targetCamPos.y += Math.cos(elapsed * 0.18) * 0.05 - smoothedPitch * 0.16;
          targetFov = rig.fov + (1 - macroGlide) * 2.4;
        } else if (cur.scene === 'after_enter') {
          // Hold camera dead-steady while the Act 07 3D crest docks squarely onto the Act 08 Black Card slot
          if (!finaleDockFromIdentity || finaleSealAge > 0.95) {
            targetCamPos.x += Math.sin(elapsed * 0.16) * 0.1;
          }
        }
      }
      const isFlExiting = cur.scene === 'first_light' && cur.firstLightExitStartedAt != null && !cur.reducedMotion;
      const posDamp = detonationSpike > 0.25 ? Math.min(1, rawDt * 14) : isFlExiting ? Math.min(1, rawDt * 12) : camDamp;
      camera.position.lerp(targetCamPos, posDamp);
      currentLook.lerp(targetLookVec, posDamp);
      camera.lookAt(currentLook);
      if (Math.abs(camera.fov - targetFov) > 0.04) {
        const fovDamp = detonationSpike > 0.2 ? Math.min(1, rawDt * 16) : camDamp;
        camera.fov += (targetFov - camera.fov) * fovDamp;
        camera.updateProjectionMatrix();
      }

      const activeDir: VisualDirectionId = cur.visualDirection ?? 'orbital';
      const dirDamp = cur.reducedMotion ? 0.65 : 1 - Math.exp(-6.2 * rawDt);
      prismDirAlpha += ((activeDir === 'prism' ? 1 : 0) - prismDirAlpha) * dirDamp;
      orbitalDirAlpha += ((activeDir === 'orbital' ? 1 : 0) - orbitalDirAlpha) * dirDamp;
      signalDirAlpha += ((activeDir === 'signal' ? 1 : 0) - signalDirAlpha) * dirDamp;

      const inTheater = isTheaterScene(cur.scene);
      theaterWashAlpha += ((inTheater ? 1 : 0) - theaterWashAlpha) * fadeDamp;
      const targetStarOpacity =
        cur.scene === 'overture'
          ? THREE.MathUtils.lerp(0.36, 0.44, collapseProgress)
          : cur.scene === 'first_light' ||
              cur.scene === 'scale' ||
              cur.scene === 'guess_lead' ||
              cur.scene === 'remember_day' ||
              cur.scene === 'polyphony' ||
              cur.scene === 'receipt'
            ? 0.34
            : inTheater
              ? 0.13
              : 0.78;
      starOpacity += (targetStarOpacity - starOpacity) * fadeDamp;

      // Continuous per-layer cross-fade alphas:
      // Act 07 -> 08 Phase 1 (0.00-0.60s): 3D Silk Crest stays 100% solid while shrinking & gliding directly into Act 08's exact card slot.
      // Phase 2 (0.62-0.86s): Card blooms outward from the landed crest and 3D crest cross-dissolves seamlessly to 2D canvas.
      const isCrestDocking =
        cur.scene === 'after_enter' && finaleDockFromIdentity && !cur.reducedMotion && finaleSealAge < 0.88;
      if (isCrestDocking) {
        coreAlpha = finaleSealAge <= 0.62 ? 1 : 1 - THREE.MathUtils.smoothstep(finaleSealAge, 0.62, 0.86);
      } else {
        const targetCoreAlpha = cur.scene === 'identity' ? 1 : 0;
        coreAlpha += (targetCoreAlpha - coreAlpha) * fadeDamp;
      }
      fanAlpha += (0 - fanAlpha) * fadeDamp;
      circadianAlpha += ((cur.scene === 'identity' ? 1 : 0) - circadianAlpha) * fadeDamp;
      const duelIntroAge = cur.reducedMotion || duelIntroStartMs < 0 ? 10 : Math.max(0, (now - duelIntroStartMs) / 1000);
      const duelMorphRaw = duelFromScale ? THREE.MathUtils.clamp(duelIntroAge / 0.88, 0, 1) : 1;
      const duelMorphEase =
        duelMorphRaw < 0.5
          ? 4 * duelMorphRaw * duelMorphRaw * duelMorphRaw
          : 1 - Math.pow(-2 * duelMorphRaw + 2, 3) / 2;
      const isScaleToDuelMorph = cur.scene === 'guess_lead' && duelFromScale && !cur.reducedMotion && duelIntroAge < 0.34;
      const scaleRingReady = cur.scene === 'scale' && (cur.reducedMotion || scaleIntroAge >= SCALE_RING_REVEAL_S);
      if (cur.scene === 'scale' && scaleFromFirstLight) {
        attrAlpha = 1;
      } else if (isScaleToDuelMorph) {
        attrAlpha = 1 - THREE.MathUtils.smoothstep(duelIntroAge, 0.04, 0.28);
      } else {
        attrAlpha += ((scaleRingReady ? 1 : 0) - attrAlpha) * (scaleRingReady ? 1 - Math.exp(-6.5 * rawDt) : fadeDamp);
      }
      signalAttrAlpha += (0 - signalAttrAlpha) * fadeDamp;
      if (cur.scene === 'guess_lead' && duelFromScale && duelIntroAge < 0.4) {
        duelAlpha = 1;
      } else {
        duelAlpha += ((cur.scene === 'guess_lead' ? 1 : 0) - duelAlpha) * fadeDamp;
      }
      const isSundialReleasing =
        cur.scene === 'polyphony' && sundialCollapseFromDay && !cur.reducedMotion && sundialCollapseAge < 0.86;
      if (isSundialReleasing) {
        sundialCollapseAge += rawDt;
      }
      const isSundialDissolving = isSundialReleasing && sundialCollapseAge < 0.20;
      if (isSundialDissolving) {
        sundialAlpha = 1 - THREE.MathUtils.smoothstep(sundialCollapseAge, 0, 0.19);
      } else if (cur.scene === 'polyphony' && sundialCollapseFromDay) {
        sundialAlpha = 0;
      } else {
        sundialAlpha += ((cur.scene === 'remember_day' ? 1 : 0) - sundialAlpha) * fadeDamp;
      }
      burstAlpha += ((cur.scene === 'polyphony' ? 1 : 0) - burstAlpha) * fadeDamp;
      const targetBokehAlpha = cur.scene === 'receipt' ? 1 : cur.scene === 'after_enter' ? 0.72 : 0;
      receiptAlpha += (targetBokehAlpha - receiptAlpha) * fadeDamp;
      horizonAlpha += (0 - horizonAlpha) * fadeDamp;

      // Direction A Volumetric Dark Theater Spotlight targets (strict CPAMP 6-color semantics)
      let targetSpotX = 0.5;
      let targetSpotY = 0.54;
      let targetConeMode = 0;
      if (
        cur.scene === 'overture' ||
        cur.scene === 'first_light' ||
        cur.scene === 'scale' ||
        cur.scene === 'guess_lead' ||
        cur.scene === 'remember_day'
      ) {
        targetSpotX = 0.5 + Math.sin(elapsed * 0.16) * 0.03;
        targetSpotY = cur.scene === 'overture' ? 0.52 : 0.72;
        targetConeMode = 3;
        targetTheaterA.setHex(0x3b82f6);
        targetTheaterB.setHex(0x0a5eff);
        if (cur.scene === 'scale') {
          const tint = attrArcs.find((arc) => arc.id === activeLens);
          if (tint) targetTheaterA.lerp(selectedWashColor.setHex(tint.colorHex), 0.1);
        } else if (cur.scene === 'guess_lead' && isDuelRevealed) {
          const winnerOrb = duelOrbs.find((o) => o.isWinner);
          if (winnerOrb) targetTheaterA.lerp(selectedWashColor.setHex(winnerOrb.colorHex), 0.1);
        } else if (cur.scene === 'remember_day') {
          targetTheaterA.lerp(selectedWashColor.setHex(CPAMP_PRISM.amber), 0.24);
        }
      } else if (cur.scene === 'polyphony') {
        targetSpotX = 0.5;
        targetSpotY = 0.50;
        targetConeMode = 3;
        targetTheaterA.setHex(cur.climaxBloomed ? 0x38bdf8 : 0x2563eb);
        targetTheaterB.setHex(0x1d4ed8);
      } else if (cur.scene === 'receipt') {
        targetSpotX = 0.5;
        targetSpotY = 0.44;
        targetConeMode = 3;
        targetTheaterA.setHex(cur.receiptPricingRevealed ? 0x34d399 : 0x38bdf8);
        targetTheaterB.setHex(0x0a5eff);
      }

      const spotDamp = cur.reducedMotion ? 0.65 : 1 - Math.exp(-5.4 * rawDt);
      spotX += (targetSpotX - spotX) * spotDamp;
      spotY += (targetSpotY - spotY) * spotDamp;
      // Snap across non-adjacent discrete spotlight modes so jumps never flash intermediate Mode 1/2 beams
      if (Math.abs(targetConeMode - coneMode) > 1.05 || theaterWashAlpha < 0.05) {
        coneMode = targetConeMode;
      } else {
        coneMode += (targetConeMode - coneMode) * spotDamp;
      }
      theaterColorA.lerp(targetTheaterA, spotDamp);
      theaterColorB.lerp(targetTheaterB, spotDamp);

      theaterWashMesh.visible = theaterWashAlpha > 0.004;
      if (theaterWashMesh.visible) {
        theaterWashMat.uniforms.uTime.value = elapsed;
        theaterWashMat.uniforms.uOpacity.value = theaterWashAlpha;
        (theaterWashMat.uniforms.uColorA.value as THREE.Color).copy(theaterColorA);
        (theaterWashMat.uniforms.uColorB.value as THREE.Color).copy(theaterColorB);
        theaterWashMat.uniforms.uSpotX.value = spotX;
        theaterWashMat.uniforms.uSpotY.value = spotY;
        theaterWashMat.uniforms.uConeMode.value = coneMode;
        theaterWashMat.uniforms.uBurst.value = detonationSpike * 0.85;
        theaterWashMat.uniforms.uAudio.value = smoothAudio.overall;
      }

      // Ambient accent tint
      tmpAccent.setHex(
        cur.scene === 'remember_day'
          ? CPAMP_PRISM.amber
          : cur.scene === 'receipt' || (cur.scene === 'scale' && activeLens === 'cache')
            ? CPAMP_PRISM.emerald
            : cur.scene === 'guess_lead' || (cur.scene === 'scale' && activeLens === 'reasoning')
              ? CPAMP_PRISM.violet
              : cur.scene === 'polyphony'
                ? 0x38bdf8
                : CPAMP_PRISM.blue
      );

      // Update Warp Starfield + Horizon (spike starfield warp on Act 05 detonation!)
      starMat.uniforms.uTime.value = elapsed;
      starMat.uniforms.uWarp.value = Math.max(warpPulse, detonationSpike * 1.15);
      starMat.uniforms.uAudioHigh.value = smoothAudio.high;
      starMat.uniforms.uOpacity.value = starOpacity;
      stars.rotation.y = elapsed * 0.01 + smoothedYaw * 0.05;

      horizonMesh.visible = horizonAlpha > 0.004;
      if (horizonMesh.visible) {
        horizonMat.uniforms.uTime.value = elapsed;
        horizonMat.uniforms.uAudioBass.value = smoothAudio.bass;
        horizonMat.uniforms.uOpacity.value = horizonAlpha;
        (horizonMat.uniforms.uAccent.value as THREE.Color).lerp(tmpAccent, camDamp);
        if (lensWaveAge < 2.1) {
          horizonMat.uniforms.uWaveRadius.value = lensWaveAge * 13.0;
          horizonMat.uniforms.uWaveStrength.value = Math.max(0, 1 - lensWaveAge / 2.1);
        } else {
          horizonMat.uniforms.uWaveStrength.value = 0;
        }
      }

      // ACT 00 -> ACT 01 SEAMLESS CELESTIAL COMPASS COLLAPSE INTO OPENING STAR POINT (50vw, 34vh)
      const isOvLaunching = cur.scene === 'overture' && ovLaunchStartMs >= 0 && !cur.reducedMotion;
      const isOvHandoff = cur.scene === 'first_light' && ovFirstLightHandoffAge < 0.22 && !cur.reducedMotion;
      const ovDockRaw = isOvLaunching ? THREE.MathUtils.clamp((now - ovLaunchStartMs) / 600, 0, 1) : 0;
      // Smooth cubic ease-in-out for glide + steeper quintic shrink so the ring collapses squarely onto the star point
      const ovGlideEase =
        ovDockRaw < 0.5
          ? 4 * ovDockRaw * ovDockRaw * ovDockRaw
          : 1 - Math.pow(-2 * ovDockRaw + 2, 3) / 2;
      const ovShrinkEase = Math.pow(ovDockRaw, 1.85);

      const targetAstrolabeAlpha = cur.scene === 'overture' ? 1 : 0;
      if (isOvLaunching) {
        overtureAstrolabeAlpha = 1;
      } else if (isOvHandoff) {
        overtureAstrolabeAlpha = 0;
      } else {
        overtureAstrolabeAlpha += (targetAstrolabeAlpha - overtureAstrolabeAlpha) * fadeDamp;
      }

      // Compute exact 3D world point on plane z = -0.35 projecting to Act 01's real opening star pixel
      // (FirstLightLiquidCanvas coreX = 50vw, coreY = canvas.top + canvas.height * 0.34)
      const needsOpeningStarPos = isOvLaunching || isOvHandoff;
      if (needsOpeningStarPos) {
        const hostRect = host.getBoundingClientRect();
        let targetScreenY = hostRect.top + hostRect.height * 0.6;
        const flCanvas = document.querySelector<HTMLElement>('[data-first-light-canvas="true"]');
        if (flCanvas) {
          const r = flCanvas.getBoundingClientRect();
          if (r.height > 1) {
            targetScreenY = r.top + r.height * 0.34;
          }
        } else {
          const stageMain = document.querySelector<HTMLElement>('main');
          const vw = window.innerWidth;
          const vh = window.innerHeight;
          const isNarrow = vw <= 640;
          const mainRect = stageMain
            ? stageMain.getBoundingClientRect()
            : { top: 68, bottom: vh - 56 };
          const mainStyle = stageMain ? window.getComputedStyle(stageMain) : null;
          const mainPadTop = mainStyle ? parseFloat(mainStyle.paddingTop) || 12 : 12;
          const mainPadBot = mainStyle ? parseFloat(mainStyle.paddingBottom) || 16 : 16;
          const contentTop = mainRect.top + mainPadTop;
          const contentBot = mainRect.bottom - mainPadBot;
          const contentH = Math.max(1, contentBot - contentTop);
          const contentCenterY = (contentTop + contentBot) * 0.5;
          // .firstLightStage: height: min(86dvh, 720px); min-height: 480px (narrow <= 640px: height: 100%)
          // Vertically centered inside .stageOverlay flex container on all viewports
          const flStageH = isNarrow
            ? contentH
            : Math.max(480, Math.min(vh * 0.86, 720));
          const flStageBot = contentCenterY + flStageH * 0.5;
          const flPadBot = isNarrow ? 8 : Math.min(14, Math.max(6, vh * 0.015));
          const axisTotal = 38; // .firstLightAxis height: 36px + margin-top: 2px
          const fieldH = isNarrow ? 224 : Math.min(360, Math.max(250, vh * 0.41));
          const canvasBottom = flStageBot - flPadBot - axisTotal;
          targetScreenY = canvasBottom - fieldH * 0.66;
        }
        const targetNdcY =
          hostRect.height > 0 ? 1 - ((targetScreenY - hostRect.top) / hostRect.height) * 2 : -0.2;
        camera.updateMatrixWorld();
        ovRayDir.set(0, targetNdcY, 0.5).unproject(camera).sub(camera.position);
        const rayT = (-0.35 - camera.position.z) / (Math.abs(ovRayDir.z) < 1e-5 ? -1 : ovRayDir.z);
        ovRayTarget.copy(camera.position).addScaledVector(ovRayDir, rayT);
      }

      overtureAstrolabeGroup.visible = overtureAstrolabeAlpha > 0.004 && !isOvHandoff;
      if (overtureAstrolabeGroup.visible) {
        const restScale = camera.aspect < 0.78 ? 0.56 : 0.86;
        const restY = camera.aspect < 0.78 ? 1.12 : 0.02;
        const astroScale = isOvLaunching
          ? THREE.MathUtils.lerp(restScale, 0.012, ovShrinkEase)
          : restScale * (1 + smoothAudio.bass * 0.018);
        const posX = isOvLaunching ? THREE.MathUtils.lerp(0, ovRayTarget.x, ovGlideEase) : 0;
        const posY = isOvLaunching ? THREE.MathUtils.lerp(restY, ovRayTarget.y, ovGlideEase) : restY;

        overtureAstrolabeGroup.scale.setScalar(astroScale);
        overtureAstrolabeGroup.position.set(posX, posY, -0.35);
        overtureAstrolabeGroup.rotation.set(
          smoothedPitch * 0.16 * (1 - ovGlideEase),
          smoothedYaw * 0.22 * (1 - ovGlideEase),
          0
        );

        const spinBoost = ovShrinkEase * 2.2;
        ovCompassTicks.rotation.z = cur.reducedMotion ? 0 : -elapsed * 0.032 - spinBoost * 0.65;
        ovInnerDashRing.rotation.z = cur.reducedMotion ? 0 : elapsed * 0.045 + spinBoost * 0.85;

        // Brighten slightly as ring concentrates energy, then dissolve cleanly into the opening star core
        const ringFocusBoost = isOvLaunching ? 1 + Math.sin(ovDockRaw * Math.PI) * 0.95 : 1;
        const ringEndFade = isOvLaunching ? 1 - THREE.MathUtils.smoothstep(ovDockRaw, 0.84, 1.0) : 1;
        const a = overtureAstrolabeAlpha * ringEndFade;
        ovCompassMat.opacity = 0.18 * ringFocusBoost * a;
        ovHairRingMat.opacity = 0.11 * ringFocusBoost * a;
        ovInnerDashMat.opacity = 0.095 * ringFocusBoost * a;
      }

      // Converged star-core at (50vw, 34vh): ignites as the compass shrinks down and hands off cleanly to Act 01
      if (isOvLaunching && ovDockRaw > 0.28) {
        const sparkIn = THREE.MathUtils.smoothstep(ovDockRaw, 0.28, 0.96);
        const restY = camera.aspect < 0.78 ? 1.12 : 0.02;
        ovConvSpark.visible = true;
        ovConvSpark.position.set(
          THREE.MathUtils.lerp(0, ovRayTarget.x, ovGlideEase),
          THREE.MathUtils.lerp(restY, ovRayTarget.y, ovGlideEase),
          -0.32
        );
        ovConvSpark.lookAt(camera.position);
        ovConvSpark.scale.setScalar(THREE.MathUtils.lerp(0.28, 1.05, sparkIn));
        ovConvSparkMat.uniforms.uOpacity.value = sparkIn * 0.95;
        ovConvSparkMat.uniforms.uPulse.value = 0.65 + sparkIn * 0.55;
      } else if (isOvHandoff) {
        const handoffFade = 1 - THREE.MathUtils.smoothstep(ovFirstLightHandoffAge, 0.02, 0.2);
        ovConvSpark.visible = handoffFade > 0.01;
        ovConvSpark.position.set(ovRayTarget.x, ovRayTarget.y, -0.32);
        ovConvSpark.lookAt(camera.position);
        ovConvSpark.scale.setScalar(THREE.MathUtils.lerp(1.05, 0.72, 1 - handoffFade));
        ovConvSparkMat.uniforms.uOpacity.value = handoffFade * 0.92;
        ovConvSparkMat.uniforms.uPulse.value = 1.0;
      } else {
        ovConvSpark.visible = false;
      }

      // -----------------------------------------------------------------------
      // ACT 00 / 07 / 08: THREE PURE VISUAL DIRECTIONS (SAFE-ZONE BOUNDED)
      // -----------------------------------------------------------------------
      coreGroup.visible = coreAlpha > 0.004;
      if (coreGroup.visible) {
        const pal = getCenterpiecePalette(cur.scene === 'overture' ? 'prism' : cur.keycapMaterial);
        tmpColA.setHex(pal.colorA);
        tmpColB.setHex(pal.colorB);
        tmpColC.setHex(pal.colorC);
        tmpRim.setHex(pal.rim);

        const idMatSpec = IDENTITY_MAT_PALETTES[cur.keycapMaterial] ?? IDENTITY_MAT_PALETTES.titanium;
        matTintA.setHex(idMatSpec.ringA);
        matTintB.setHex(idMatSpec.ringB);
        matTintC.setHex(idMatSpec.ringC);
        matTickCol.setHex(idMatSpec.ticks);

        let targetCoreX = 0;
        let targetCoreY =
          cur.scene === 'after_enter'
            ? -0.08 + Math.sin(elapsed * 0.85) * 0.03
            : cur.scene === 'identity'
              ? 0.06 + Math.sin(elapsed * 0.9) * 0.025
              : -0.04 + Math.sin(elapsed * 0.95) * 0.03;
        let baseScale =
          cur.scene === 'after_enter'
            ? 0.62
            : cur.scene === 'identity'
              ? 0.68
              : 0.96 * (1 + collapseProgress * 0.12);

        // Project Act 07 .crestArena or Act 08 Black Card crest slot into z=0 world space for pixel-exact 07 -> 08 docking
        if (cur.scene === 'identity' && cur.identityArenaRef?.current) {
          const hostRect = host.getBoundingClientRect();
          const arenaRect = cur.identityArenaRef.current.getBoundingClientRect();
          if (hostRect.width > 0 && hostRect.height > 0 && arenaRect.width > 40 && arenaRect.height > 40) {
            camera.updateMatrixWorld();
            identityProjVec.set(0, 0, 0).project(camera);
            const ndcZ = identityProjVec.z;
            const leftNdc = ((arenaRect.left - hostRect.left) / hostRect.width) * 2 - 1;
            const rightNdc = ((arenaRect.right - hostRect.left) / hostRect.width) * 2 - 1;
            const topNdc = 1 - ((arenaRect.top - hostRect.top) / hostRect.height) * 2;
            const botNdc = 1 - ((arenaRect.bottom - hostRect.top) / hostRect.height) * 2;
            identityUnprojA.set(leftNdc, topNdc, ndcZ).unproject(camera);
            identityUnprojB.set(rightNdc, botNdc, ndcZ).unproject(camera);
            targetCoreX = (identityUnprojA.x + identityUnprojB.x) * 0.5;
            targetCoreY =
              (identityUnprojA.y + identityUnprojB.y) * 0.5 +
              (cur.reducedMotion ? 0 : Math.sin(elapsed * 0.8) * 0.025);
            const arenaWorldH = Math.max(1.2, identityUnprojA.y - identityUnprojB.y);
            const arenaWorldW = Math.max(1.2, identityUnprojB.x - identityUnprojA.x);
            const isNarrowArena = camera.aspect < 0.78;
            baseScale = THREE.MathUtils.clamp(
              Math.min(arenaWorldW, arenaWorldH) / (isNarrowArena ? 4.9 : 4.75),
              0.46,
              1.02
            );
          }
        } else if (cur.scene === 'after_enter' && isCrestDocking) {
          const cardEl = document.querySelector<HTMLElement>('[data-finale-card-frame="true"]');
          const hostRect = host.getBoundingClientRect();
          if (cardEl && hostRect.width > 0 && hostRect.height > 0) {
            const cardRect = cardEl.getBoundingClientRect();
            const isPortraitPass = cardEl.dataset.layout === 'portrait';
            // Exact normalized coordinates matching afterEnterExport.ts:
            // Landscape 1920x1080: leftCx=438, crestCy=376, outerRadius=224 (knotScale=224*0.72)
            // Portrait  1200x1800: cx=600,     crestCy=306, outerRadius=170 (knotScale=170*0.72)
            const slotScreenX = cardRect.left + cardRect.width * (isPortraitPass ? 0.5 : 438 / 1920);
            const slotScreenY = cardRect.top + cardRect.height * (isPortraitPass ? 306 / 1800 : 376 / 1080);
            const slotOuterDiamPx = isPortraitPass
              ? cardRect.width * (340 / 1200)
              : cardRect.height * (448 / 1080);
            camera.updateMatrixWorld();
            identityProjVec.set(0, 0, 0).project(camera);
            const ndcZ = identityProjVec.z;
            const cxNdc = ((slotScreenX - hostRect.left) / hostRect.width) * 2 - 1;
            const topEdgeNdc = 1 - ((slotScreenY - slotOuterDiamPx * 0.5 - hostRect.top) / hostRect.height) * 2;
            const botEdgeNdc = 1 - ((slotScreenY + slotOuterDiamPx * 0.5 - hostRect.top) / hostRect.height) * 2;
            identityUnprojA.set(cxNdc, topEdgeNdc, ndcZ).unproject(camera);
            identityUnprojB.set(cxNdc, botEdgeNdc, ndcZ).unproject(camera);
            targetCoreX = identityUnprojA.x;
            targetCoreY = (identityUnprojA.y + identityUnprojB.y) * 0.5;
            const slotWorldOuterDiam = Math.max(0.5, identityUnprojA.y - identityUnprojB.y);
            // 2D knot diameter = slotWorldOuterDiam * 0.72; 3D knot diameter = 2 * CREST_SCALE (2.96)
            baseScale = THREE.MathUtils.clamp((slotWorldOuterDiam * 0.72) / (2 * CREST_SCALE), 0.14, 0.76);
          }
        }

        if (isCrestDocking) {
          // Exact deterministic cubic ease from Act 07 pose -> Act 08 card slot over 0.00-0.60s, then pinned cleanly
          const rawDock = Math.min(1, Math.max(0, finaleSealAge / 0.6));
          const dockT =
            rawDock < 0.5
              ? 4 * rawDock * rawDock * rawDock
              : 1 - Math.pow(-2 * rawDock + 2, 3) / 2;
          coreGroup.position.x = THREE.MathUtils.lerp(dockStartX, targetCoreX, dockT);
          coreGroup.position.y = THREE.MathUtils.lerp(dockStartY, targetCoreY, dockT);
          coreGroup.scale.setScalar(THREE.MathUtils.lerp(dockStartScale, baseScale, dockT));
        } else {
          coreGroup.position.x += (targetCoreX - coreGroup.position.x) * camDamp;
          coreGroup.position.y += (targetCoreY + (1 - coreAlpha) * 0.18 - coreGroup.position.y) * camDamp;
          const targetCoreScale = baseScale * (0.92 + 0.08 * coreAlpha) * (1 + smoothAudio.bass * 0.02);
          const curScale = coreGroup.scale.x || targetCoreScale;
          coreGroup.scale.setScalar(curScale + (targetCoreScale - curScale) * camDamp);
        }

        // ACT 07 / 08: 3D Silk-Woven Crest (Braided Luminous Silk Ribbons + 4 Diamond Star-Cores)
        const isRelicScene = cur.scene === 'identity' || cur.scene === 'after_enter';
        crestGroup.visible = isRelicScene && coreAlpha > 0.004;
        if (crestGroup.visible) {
          crestHoverSmooth += ((cur.identityHovered ? 1 : 0) - crestHoverSmooth) * (1 - Math.exp(-7 * rawDt));
          const weaveProgress =
            cur.scene === 'identity' && !cur.reducedMotion
              ? THREE.MathUtils.smoothstep(identityForgeAge, 0.0, 1.05)
              : 1;
          const morphDamp = cur.reducedMotion ? 0.55 : 1 - Math.exp(-(crestMorphAge < 1.2 ? 5.6 : 4.2) * rawDt);
          const breathe = cur.reducedMotion ? 1 : 1 + Math.sin(elapsed * 1.15) * 0.022 + soundResonance * 0.055;

          // Gentle face-on 3D sculptural sway; during Act 07 -> 08 docking, smoothly flatten exact starting rotation to 0°
          if (isCrestDocking) {
            const rawDock = Math.min(1, Math.max(0, finaleSealAge / 0.58));
            const flatEase = 1 - Math.pow(1 - rawDock, 3);
            crestGroup.rotation.set(
              dockStartRotX * (1 - flatEase),
              dockStartRotY * (1 - flatEase),
              dockStartRotZ * (1 - flatEase)
            );
          } else {
            crestGroup.rotation.set(
              (cur.reducedMotion ? 0.08 : 0.08 + Math.sin(elapsed * 0.36) * 0.08) - smoothedPitch * 0.24,
              (cur.reducedMotion ? 0.14 : Math.sin(elapsed * 0.42) * 0.26) + smoothedYaw * 0.38,
              cur.reducedMotion ? 0 : Math.sin(elapsed * 0.28) * 0.035
            );
          }
          crestGroup.updateMatrixWorld();

          // Compute camera direction in crestGroup local space so ribbon strip stays always face-on
          crestCamLocal.copy(camera.position);
          crestGroup.worldToLocal(crestCamLocal).normalize();

          const pulseActive = !cur.reducedMotion && crestPulseAge >= 0 && crestPulseAge < 1.65;
          const pulsePos = pulseActive ? (crestPulseAge / 1.45) % 1 : -1;
          const pulseStrength = pulseActive
            ? Math.sin(Math.min(1, crestPulseAge / 1.65) * Math.PI) * 1.15
            : Math.max(0, soundResonance * 0.75);

          // Morph each braided strand smoothly toward targetCrestTopo and extrude smooth face-on silk ribbon
          for (let s = 0; s < 3; s++) {
            const livePts = liveCrestStrands[s];
            const tgtPts = targetCrestTopo.strands[s];
            const rb = crestRibbons[s];
            const posArr = rb.posAttr.array as Float32Array;
            const hw = rb.halfWidth * (1 + crestHoverSmooth * 0.12 + pulseStrength * 0.14);

            for (let i = 0; i <= CREST_SAMPLES; i++) {
              const lp = livePts[i];
              const tp = tgtPts[i];
              const waveMod =
                cur.reducedMotion
                  ? 0
                  : Math.sin((i / CREST_SAMPLES) * Math.PI * 2 * targetCrestTopo.symmetry - elapsed * 1.4 + s) *
                    (0.025 + soundResonance * 0.065);
              const tx = tp.x * CREST_SCALE * (breathe + waveMod);
              const ty = tp.y * CREST_SCALE * (breathe + waveMod);
              const tz = tp.z * CREST_SCALE * (breathe + waveMod * 0.5);
              lp.x += (tx - lp.x) * morphDamp;
              lp.y += (ty - lp.y) * morphDamp;
              lp.z += (tz - lp.z) * morphDamp;
            }

            for (let i = 0; i <= CREST_SAMPLES; i++) {
              const prev = livePts[i === 0 ? CREST_SAMPLES - 1 : i - 1];
              const curr = livePts[i];
              const next = livePts[i === CREST_SAMPLES ? 1 : i + 1];
              crestTan.set(next.x - prev.x, next.y - prev.y, next.z - prev.z);
              if (crestTan.lengthSq() < 1e-8) crestTan.set(1, 0, 0);
              else crestTan.normalize();
              crestSide.crossVectors(crestTan, crestCamLocal);
              if (crestSide.lengthSq() < 1e-6) crestSide.set(0, 1, 0);
              else crestSide.normalize();

              const vIdx = i * 6;
              posArr[vIdx] = curr.x - crestSide.x * hw;
              posArr[vIdx + 1] = curr.y - crestSide.y * hw;
              posArr[vIdx + 2] = curr.z - crestSide.z * hw;
              posArr[vIdx + 3] = curr.x + crestSide.x * hw;
              posArr[vIdx + 4] = curr.y + crestSide.y * hw;
              posArr[vIdx + 5] = curr.z + crestSide.z * hw;
            }
            rb.posAttr.needsUpdate = true;

            (rb.mat.uniforms.uPrimary.value as THREE.Color).lerp(s === 0 ? matTintA : matTintB, camDamp * 1.9);
            (rb.mat.uniforms.uAccent.value as THREE.Color).lerp(s === 2 ? matTintC : matTintB, camDamp * 1.9);
            (rb.mat.uniforms.uCore.value as THREE.Color).lerp(matTickCol, camDamp * 1.9);
            rb.mat.uniforms.uTime.value = elapsed;
            rb.mat.uniforms.uWeave.value = weaveProgress;
            rb.mat.uniforms.uPulsePos.value = pulsePos;
            rb.mat.uniforms.uPulseStrength.value = pulseStrength;
            rb.mat.uniforms.uHover.value = crestHoverSmooth;
            rb.mat.uniforms.uOpacity.value = coreAlpha * (s === 0 ? 0.96 : s === 1 ? 0.72 : 0.56);
          }

          // Update 4 focal diamond star-core flares & track rightmost screen-space anchor for optical tether
          let bestScreenX = -Infinity;
          let tetherAnchor: { x: number; y: number; color: string } | null = null;
          const hostRect = cur.scene === 'identity' ? host.getBoundingClientRect() : null;
          const activeColorHex = `#${matTintA.getHexString()}`;

          for (let n = 0; n < 4; n++) {
            const ln = liveCrestNodes[n];
            const tn = targetCrestTopo.nodes[n] ?? targetCrestTopo.nodes[0];
            ln.x += (tn.x * CREST_SCALE * breathe - ln.x) * morphDamp;
            ln.y += (tn.y * CREST_SCALE * breathe - ln.y) * morphDamp;
            ln.z += (tn.z * CREST_SCALE * breathe - ln.z) * morphDamp;

            const fl = crestFlares[n];
            fl.mesh.position.set(ln.x, ln.y, ln.z);
            fl.mesh.lookAt(camera.position);
            const nodeScale = 0.85 + 0.25 * Math.sin(elapsed * 2.1 + n * 1.57) + pulseStrength * 0.28 + crestHoverSmooth * 0.14;
            fl.mesh.scale.setScalar(nodeScale);
            (fl.mat.uniforms.uPrimary.value as THREE.Color).lerp(matTintA, camDamp * 1.9);
            (fl.mat.uniforms.uCore.value as THREE.Color).lerp(matTickCol, camDamp * 1.9);
            fl.mat.uniforms.uPulse.value = pulseStrength + crestHoverSmooth * 0.45;
            fl.mat.uniforms.uOpacity.value = coreAlpha * weaveProgress * 0.92;

            if (hostRect && hostRect.width > 0 && hostRect.height > 0 && cur.identityTetherRef?.current) {
              crestNodeWorld.set(ln.x, ln.y, ln.z).applyMatrix4(crestGroup.matrixWorld);
              crestProjVec.copy(crestNodeWorld).project(camera);
              const sx = (crestProjVec.x * 0.5 + 0.5) * hostRect.width;
              const sy = (-crestProjVec.y * 0.5 + 0.5) * hostRect.height;
              if (sx > bestScreenX) {
                bestScreenX = sx;
                tetherAnchor = { x: sx, y: sy, color: activeColorHex };
              }
            }
          }

          if (cur.scene === 'identity' && cur.identityTetherRef?.current) {
            cur.identityTetherRef.current(weaveProgress > 0.65 ? tetherAnchor : null);
          }

          // Subtle luminous central star-heart breathing in sync with the 4 perimeter nodes
          crestCenterFlare.lookAt(camera.position);
          const centerBreath = cur.reducedMotion ? 0.56 : 0.52 + 0.14 * Math.sin(elapsed * 2.1);
          crestCenterFlare.scale.setScalar(centerBreath + pulseStrength * 0.24 + crestHoverSmooth * 0.12);
          (crestCenterFlareMat.uniforms.uPrimary.value as THREE.Color).lerp(matTintA, camDamp * 1.9);
          (crestCenterFlareMat.uniforms.uCore.value as THREE.Color).lerp(matTickCol, camDamp * 1.9);
          crestCenterFlareMat.uniforms.uPulse.value = 0.22 + pulseStrength * 0.8 + crestHoverSmooth * 0.35;
          crestCenterFlareMat.uniforms.uOpacity.value = coreAlpha * weaveProgress * 0.72;

          // Whisper-thin 60-tick compass halo rotating calmly behind the silk crest
          crestCompassTicks.rotation.z = elapsed * 0.032;
          crestCompassMat.color.lerp(matTickCol, camDamp * 1.6);
          crestCompassMat.opacity = (0.18 + crestHoverSmooth * 0.10) * coreAlpha * weaveProgress;
          crestHairRingMat.color.lerp(matTintA, camDamp * 1.6);
          crestHairRingMat.opacity = (0.12 + pulseStrength * 0.12) * coreAlpha * weaveProgress;
        } else if (cur.identityTetherRef?.current) {
          cur.identityTetherRef.current(null);
        }

        // 1. DIRECTION: OPTICAL PRISM (Overture only — Acts 07/08 own the pure 3D Silk-Woven Crest)
        const pAlpha = (cur.scene === 'identity' || cur.scene === 'after_enter' ? 0 : coreAlpha) * prismDirAlpha;
        prismDirGroup.visible = pAlpha > 0.004;
        if (prismDirGroup.visible) {
          (prismMat.uniforms.uColorA.value as THREE.Color).lerp(tmpColA, camDamp);
          (prismMat.uniforms.uColorB.value as THREE.Color).lerp(tmpColB, camDamp);
          (prismMat.uniforms.uColorC.value as THREE.Color).lerp(tmpColC, camDamp);
          (prismMat.uniforms.uRimColor.value as THREE.Color).lerp(tmpRim, camDamp);
          prismMat.uniforms.uTime.value = elapsed;
          prismMat.uniforms.uSurge.value = collapseProgress;
          prismMat.uniforms.uAudioBass.value = smoothAudio.bass;
          prismMat.uniforms.uAudioHigh.value = smoothAudio.high;
          prismMat.uniforms.uOpacity.value = 0.96 * pAlpha;

          if (cur.scene === 'overture') {
            prismMesh.rotation.set(
              0.14 + smoothedPitch * 0.35,
              0.38 + Math.sin(elapsed * 0.42) * 0.14 + smoothedYaw * 0.55 + collapseProgress * 1.4,
              -0.04
            );
          } else {
            prismMesh.rotation.set(
              0.16 + smoothedPitch * 0.45,
              elapsed * 0.28 + smoothedYaw,
              -0.05
            );
          }

          const laserAlpha = pAlpha * fanAlpha;
          fanGroup.visible = laserAlpha > 0.004;
          if (fanGroup.visible) {
            inBeamMat.uniforms.uTime.value = elapsed;
            inBeamMat.uniforms.uSurge.value = collapseProgress;
            inBeamMat.uniforms.uAudio.value = smoothAudio.overall;
            inBeamMat.uniforms.uLayerAlpha.value = laserAlpha;
            spectralRays.forEach((sr, idx) => {
              sr.mat.uniforms.uTime.value = elapsed + idx * 0.18;
              sr.mat.uniforms.uSurge.value = collapseProgress;
              sr.mat.uniforms.uAudio.value = smoothAudio.high + smoothAudio.mid * 0.4;
              sr.mat.uniforms.uLayerAlpha.value = laserAlpha;
            });
          }
        }

        // 2. DIRECTION: PRECISION ORBITAL OBSERVATORY (disabled on Act 07/08 so the Sculpted Crystal Relic owns the stage)
        const oAlpha = (cur.scene === 'identity' || cur.scene === 'after_enter' ? 0 : coreAlpha) * orbitalDirAlpha;
        orbitalDirGroup.visible = oAlpha > 0.004;
        if (orbitalDirGroup.visible) {
          orbitalDirGroup.rotation.set(
            0.18 + smoothedPitch * 0.42 + Math.sin(elapsed * 0.28) * 0.04,
            smoothedYaw * 0.55 + Math.cos(elapsed * 0.22) * 0.06,
            0
          );
          obsOuterRing.rotation.z = elapsed * 0.025;
          obsTicksLines.rotation.z = 0;
          obsInnerDialMesh.visible = true;
          obsCrosshairLines.visible = true;
          obsOuterMat.color.lerp(matTintA, camDamp * 1.5);
          obsInnerDialMat.color.lerp(matTintB, camDamp * 1.5);
          obsTicksMat.color.lerp(matTickCol, camDamp * 1.5);
          obsOuterMat.opacity = 0.46 * oAlpha;
          obsInnerDialMat.opacity = 0.28 * oAlpha;
          obsTicksMat.opacity = 0.42 * oAlpha;
          obsStarMat.opacity = 0.94 * oAlpha;
          obsHaloMat.uniforms.uTime.value = elapsed;
          obsHaloMat.uniforms.uLayerAlpha.value = 0.62 * oAlpha;
          obsHaloMat.uniforms.uAudio.value = smoothAudio.bass;
          obsHaloMat.uniforms.uBloom.value = 0.28 + collapseProgress * 0.55;
          obsOrbits.forEach((ob, idx) => {
            ob.mesh.visible = true;
            ob.sat.visible = true;
            ob.mesh.rotation.z += dt * (idx % 2 === 0 ? 0.06 : -0.055);
            ob.mat.uniforms.uTime.value = elapsed;
            ob.mat.uniforms.uLayerAlpha.value = oAlpha * 0.92;
            ob.mat.uniforms.uPulse.value = smoothAudio.mid * 0.55 + collapseProgress * 0.7;
            const a = elapsed * ob.speed * 3.8 + ob.phase;
            ob.sat.position
              .set(Math.cos(a) * ob.radius, Math.sin(a) * ob.radius, 0)
              .applyEuler(ob.mesh.rotation);
            ob.satMat.opacity = 0.9 * oAlpha;
          });
        }

        // 3. DIRECTION: LIVE PRECISION OSCILLOSCOPE (Overture only)
        const sAlpha = (cur.scene === 'identity' || cur.scene === 'after_enter' ? 0 : coreAlpha) * signalDirAlpha;
        signalDirGroup.visible = sAlpha > 0.004;
        if (signalDirGroup.visible) {
          signalDirGroup.rotation.set(smoothedPitch * 0.14, smoothedYaw * 0.16, 0);
          gratMat.opacity = 0.24 * sAlpha;
          playheadMat.opacity = 0.52 * sAlpha;

          const scanU = (elapsed * 0.16) % 1;
          const scanX = -SIG_W * 0.5 + scanU * SIG_W;
          playheadLine.position.x = scanX;
          const scanIdx = Math.min(SIG_SEGS, Math.max(0, Math.round(scanU * SIG_SEGS)));
          const activeBeatPos = sigCascadeAge / 0.34;

          signalChannels.forEach((ch, idx) => {
            const arr = ch.positions;
            const beatBoost =
              cur.scene !== 'overture' && sigCascadeAge < 3.6
                ? Math.exp(-Math.pow((activeBeatPos - idx) * 1.4, 2)) * 0.55
                : 0;
            const dynamicAmp =
              ch.amp * (0.78 + smoothAudio.mid * 0.42 + collapseProgress * 0.5 + beatBoost);

            for (let i = 0; i <= SIG_SEGS; i++) {
              const u = i / SIG_SEGS;
              const env = annualEnv[i];
              const w1 = Math.sin(u * Math.PI * 2 * ch.freq - elapsed * ch.speed + ch.phase);
              const w2 = Math.sin(u * Math.PI * 2 * (ch.freq * 2.15) + elapsed * (ch.speed * 0.72) - ch.phase) * 0.35;
              const scanGlow = Math.exp(-Math.pow((u - scanU) * 14.0, 2)) * 0.16;
              arr[i * 3 + 1] = ch.yOff + (w1 + w2) * dynamicAmp * env * (1 + scanGlow);
            }
            (ch.line.geometry.attributes.position as THREE.BufferAttribute).needsUpdate = true;
            ch.mat.opacity = ((idx === 1 || idx === 2 || idx === 4 ? 0.9 : 0.74) + beatBoost * 0.3) * sAlpha;

            ch.dot.position.set(scanX, arr[scanIdx * 3 + 1], arr[scanIdx * 3 + 2] + 0.08);
            ch.dot.scale.setScalar((0.85 + smoothAudio.high * 0.5 + beatBoost) * sAlpha);
            ch.dotMat.opacity = 0.95 * sAlpha;
          });
        }

        // Act 07 / 08: Quiet Deep-Space Bokeh Stardust framing the Sculpted Obsidian Crystal Relic
        const cOrbAlpha = circadianAlpha * (1 - signalDirAlpha * 0.88);
        circadianGroup.visible = cOrbAlpha > 0.004;
        if (circadianGroup.visible) {
          circadianGroup.rotation.set(smoothedPitch * 0.14, smoothedYaw * 0.18, 0);

          identityBokehMat.uniforms.uPixelRatio.value = renderer.getPixelRatio();
          identityBokehMat.uniforms.uLayerAlpha.value = cOrbAlpha * (0.35 + 0.65 * prismAssemble);
          const idPosAttr = identityBokehGeo.getAttribute('position') as THREE.BufferAttribute;
          const idColAttr = identityBokehGeo.getAttribute('aColor') as THREE.BufferAttribute;
          const idAlphaAttr = identityBokehGeo.getAttribute('aAlpha') as THREE.BufferAttribute;
          for (let i = 0; i < identityBokehMeta.length; i++) {
            const bm = identityBokehMeta[i];
            const ang = bm.angle + (cur.reducedMotion ? 0 : elapsed * bm.orbitSpeed * 0.65);
            const ySpan = 3.8;
            const yFlow = cur.reducedMotion
              ? bm.yBase
              : ((((bm.yBase + ySpan * 0.5 + elapsed * bm.riseSpeed * 0.72) % ySpan) + ySpan) % ySpan) - ySpan * 0.5;
            identityBokehPosArr[i * 3] = Math.cos(ang) * (bm.radius * 1.18);
            identityBokehPosArr[i * 3 + 1] = yFlow;
            identityBokehPosArr[i * 3 + 2] = bm.zBase - 0.55;
            const cSrc = bm.paletteSlot === 0 ? matTintA : bm.paletteSlot === 1 ? matTintB : matTintC;
            identityBokehColArr[i * 3] = cSrc.r;
            identityBokehColArr[i * 3 + 1] = cSrc.g;
            identityBokehColArr[i * 3 + 2] = cSrc.b;
            const edgeFade = 1 - Math.abs(yFlow) / (ySpan * 0.56);
            const twinkle = cur.reducedMotion ? 0.75 : 0.45 + 0.55 * Math.sin(elapsed * 1.2 + bm.phase);
            identityBokehAlphaArr[i] =
              Math.min(0.85, bm.baseAlpha * 0.72 * Math.max(0, edgeFade) * twinkle * (1 + soundResonance * 0.55));
          }
          idPosAttr.needsUpdate = true;
          idColAttr.needsUpdate = true;
          idAlphaAttr.needsUpdate = true;
        }
      }

      // -----------------------------------------------------------------------
      // ACT 01 -> ACT 02: the summit light settles at the ring center, then opens one soft wave.
      // -----------------------------------------------------------------------
      // ACT 01 -> ACT 02 CALLIGRAPHIC STAR PEN:
      // 1) Act 01 peak star glides cleanly to Act 02 ring's exact 12 o'clock circumference start point
      // 2) On Act 02 entry, the star sweeps 360° around the ring drawing the entire silk ring behind its tip
      // -----------------------------------------------------------------------
      const ringCamDistNow = Math.max(4, camera.position.z - SCALE_RING_Z);
      const ringVisHNow = 2 * ringCamDistNow * Math.tan(THREE.MathUtils.degToRad(camera.fov * 0.5));
      const ringVisWNow = ringVisHNow * Math.max(0.42, camera.aspect);
      const isPortraitRingNow = camera.aspect < 0.78;
      const baseRingYNow = isPortraitRingNow ? SCALE_RING_Y + 0.82 : SCALE_RING_Y;
      const responsiveRingScaleNow = isPortraitRingNow
        ? Math.min(0.9, (ringVisWNow * 0.455) / 3.92)
        : Math.min(0.9, (ringVisWNow * 0.42) / 3.92, (ringVisHNow * 0.378) / 3.92);
      const penWorldRadius = ((SCALE_RING_INNER + SCALE_RING_OUTER) * 0.5) * responsiveRingScaleNow;

      const SCALE_DRAW_DURATION = 0.96;
      const scaleDrawRaw =
        cur.scene === 'scale' && !cur.reducedMotion
          ? THREE.MathUtils.clamp(scaleIntroAge / SCALE_DRAW_DURATION, 0, 1)
          : 1;
      const scaleDrawEase =
        scaleDrawRaw < 0.5
          ? 4 * scaleDrawRaw * scaleDrawRaw * scaleDrawRaw
          : 1 - Math.pow(-2 * scaleDrawRaw + 2, 3) / 2;
      const scalePenAngle = Math.PI * 0.5 + scaleDrawEase * Math.PI * 2;

      const departureAge =
        cur.scene === 'first_light' && cur.firstLightExitStartedAt != null
          ? THREE.MathUtils.clamp((now - cur.firstLightExitStartedAt) / FIRST_LIGHT_HANDOFF_MS, 0, 1)
          : null;
      const isDrawingScaleRing = cur.scene === 'scale' && scaleIntroAge < SCALE_DRAW_DURATION + 0.14;
      scaleIntroGroup.visible = !cur.reducedMotion && (departureAge !== null || isDrawingScaleRing);
      if (scaleIntroGroup.visible) {
        scaleIntroGroup.position.set(0, baseRingYNow, SCALE_RING_Z);
        const start12Y = penWorldRadius;
        if (departureAge !== null && cur.firstLightPeakRef?.current) {
          const peak = cur.firstLightPeakRef.current;
          const rect = host.getBoundingClientRect();
          camera.updateMatrixWorld();
          handoffProjection.copy(scaleIntroGroup.position).project(camera);
          handoffOrigin
            .set(
              ((peak.x - rect.left) / rect.width) * 2 - 1,
              1 - ((peak.y - rect.top) / rect.height) * 2,
              handoffProjection.z
            )
            .unproject(camera)
            .sub(scaleIntroGroup.position);
          const flyEase =
            departureAge < 0.5
              ? 4 * departureAge * departureAge * departureAge
              : 1 - Math.pow(-2 * departureAge + 2, 3) / 2;
          scaleCoreMesh.position.set(
            THREE.MathUtils.lerp(handoffOrigin.x, 0, flyEase),
            THREE.MathUtils.lerp(handoffOrigin.y, start12Y, flyEase) + Math.sin(departureAge * Math.PI) * 0.24,
            0.08
          );
          const lift = THREE.MathUtils.smoothstep(departureAge, 0, 0.14);
          scaleCoreMesh.visible = true;
          scaleCoreMesh.scale.setScalar(0.34 + Math.sin(departureAge * Math.PI) * 0.12);
          scaleCoreMat.uniforms.uTime.value = elapsed;
          scaleCoreMat.uniforms.uOpacity.value = lift * 0.92;
          scaleCoreMat.uniforms.uCharge.value = 0.24 + flyEase * 0.16;
        } else {
          // Sweep around the exact circumference drawing the silk ring in real time
          const worldPenAngle = scalePenAngle + attrRotZ;
          scaleCoreMesh.position.set(
            Math.cos(worldPenAngle) * penWorldRadius,
            Math.sin(worldPenAngle) * penWorldRadius,
            0.08
          );
          const endFade = 1 - THREE.MathUtils.smoothstep(scaleDrawRaw, 0.86, 1.0);
          scaleCoreMesh.visible = endFade > 0.01;
          scaleCoreMesh.scale.setScalar(0.36 * (0.72 + 0.28 * endFade));
          scaleCoreMat.uniforms.uTime.value = elapsed;
          scaleCoreMat.uniforms.uOpacity.value = endFade * 0.92;
          scaleCoreMat.uniforms.uCharge.value = 0.36;
        }
      }

      // -----------------------------------------------------------------------
      // ACT 02 (SIGNAL DIRECTION): 4-CHANNEL LIVE TOKEN ATTRIBUTION LANES
      // -----------------------------------------------------------------------
      signalAttrGroup.visible = signalAttrAlpha > 0.004;
      if (signalAttrGroup.visible) {
        attrSigLanes.forEach((lane, idx) => {
          const isAll = activeLens === 'total';
          const isSel = lane.id === activeLens;
          const targetFocus = isAll ? 0.9 : isSel ? 1.25 : 0.16;
          lane.focusSmooth += (targetFocus - lane.focusSmooth) * camDamp;
          const arr = lane.positions;
          const amp = (0.24 + lane.shareWeight * 0.58) * lane.focusSmooth * (1 + smoothAudio.bass * 0.25);
          for (let i = 0; i <= SIG_SEGS; i++) {
            const u = i / SIG_SEGS;
            const x = -SIG_W * 0.54 + u * SIG_W * 1.08;
            const env = Math.pow(Math.sin(u * Math.PI), 0.55);
            const yWave =
              Math.sin(u * Math.PI * 2 * (2.6 + idx * 0.9) - elapsed * (1.2 + idx * 0.35)) * amp * env +
              Math.sin(u * Math.PI * 2 * (6.0 + idx) + elapsed * 1.6) * amp * 0.22 * env;
            arr[i * 3] = x;
            arr[i * 3 + 1] = (isSel ? 0.0 : lane.baseY) + yWave;
            arr[i * 3 + 2] = isSel ? 0.35 : -0.2;
          }
          (lane.line.geometry.attributes.position as THREE.BufferAttribute).needsUpdate = true;
          lane.mat.opacity = Math.min(0.95, lane.focusSmooth * 0.82) * signalAttrAlpha;
        });
      }

      // -----------------------------------------------------------------------
      // ACT 02: LIVE 3D PROPORTIONAL TOKEN RING (DRAWN 360° BY THE ACT 01 STAR PEN)
      // -----------------------------------------------------------------------
      attributionGroup.visible = attrAlpha > 0.004;
      if (attributionGroup.visible) {
        const unfoldAge = cur.reducedMotion ? 10 : Math.max(0, scaleIntroAge - SCALE_RING_REVEAL_S);
        const burstSurge = (1 - scaleDrawEase) * 0.22;
        const previewLens = cur.scalePreviewLens;
        const displayLens = previewLens ?? activeLens;
        const lensDamp = cur.reducedMotion ? 1 : 1 - Math.exp(-6.5 * rawDt);

        // Hold ring steady at 12 o'clock while the star pen draws it; gently orbit once drawn.
        let targetRotZ = attrRotZ;
        if (activeLens === 'total' && previewLens == null && !cur.reducedMotion && scaleDrawRaw >= 1) {
          targetRotZ += (dt * 0.045) / lensDamp;
        }
        if (activeLens !== 'total') {
          const sel = attrArcs.find((a) => a.id === activeLens);
          if (sel) {
            targetRotZ = Math.PI * 0.5 - sel.midAngle;
          }
        }
        let dRot = targetRotZ - attrRotZ;
        while (dRot > Math.PI) dRot -= Math.PI * 2;
        while (dRot < -Math.PI) dRot += Math.PI * 2;
        attrRotZ += dRot * lensDamp;

        const responsiveRingScale = responsiveRingScaleNow;
        const baseRingY = baseRingYNow;

        if (isScaleToDuelMorph) {
          // Stay locked onto duelGroup's live position/tilt/scale as Act 02 dissolves into Act 03's fissioning orbits
          attributionGroup.position.copy(duelGroup.position);
          attributionGroup.rotation.set(duelGroup.rotation.x, duelGroup.rotation.y, attrRotZ + duelGroup.rotation.z);
          attributionGroup.scale.setScalar(duelGroup.scale.x);
        } else {
          attributionGroup.position.set(0, baseRingY, SCALE_RING_Z);
          attributionGroup.rotation.set(0, 0, attrRotZ);
          attributionGroup.scale.setScalar(responsiveRingScale);
        }

        attrDialTicks.rotation.z = cur.reducedMotion ? 0 : -elapsed * 0.022;
        attrDialMat.opacity = attrAlpha * 0.25 * THREE.MathUtils.smoothstep(unfoldAge, 0.25, 0.96);

        attrArcs.forEach((arc) => {
          const isAll = displayLens === 'total';
          const isSelected = arc.id === activeLens;
          const isLit = arc.id === displayLens;
          const targetFocus = isAll ? 0.98 : isLit ? 1.05 : 0.46;
          const targetActive = isLit ? (isSelected ? 1 : 0.56) : 0;
          // Float the active silk ribbon cleanly outward at nearly constant thickness instead of thickening into a wedge
          const targetInnerR = SCALE_RING_INNER + (isSelected ? 0.065 : 0);
          const targetOuterR = SCALE_RING_OUTER + (isSelected ? 0.085 : 0);

          arc.focusSmooth += (targetFocus - arc.focusSmooth) * lensDamp;
          arc.activeSmooth += (targetActive - arc.activeSmooth) * lensDamp;
          arc.innerRSmooth += (targetInnerR - arc.innerRSmooth) * lensDamp;
          arc.outerRSmooth += (targetOuterR - arc.outerRSmooth) * lensDamp;

          // Lock every segment's growth frontier directly to the live star-pen angle (0° lag, 1 continuous 360° stroke!)
          const arcReveal =
            cur.reducedMotion || cur.scene !== 'scale'
              ? 1.0
              : THREE.MathUtils.clamp((scalePenAngle - arc.startAngle) / Math.max(0.008, arc.arcAngle), 0, 1);
          arc.revealSmooth = arcReveal;
          const burstVal = burstSurge * (isAll || isSelected ? 1.0 : 0.25);

          arc.mat.uniforms.uTime.value = elapsed;
          arc.mat.uniforms.uInnerR.value = arc.innerRSmooth;
          arc.mat.uniforms.uOuterR.value = arc.outerRSmooth;
          arc.mat.uniforms.uFocus.value = arc.focusSmooth;
          arc.mat.uniforms.uActive.value = arc.activeSmooth;
          arc.mat.uniforms.uLayerAlpha.value = attrAlpha;
          arc.mat.uniforms.uAudioBass.value = smoothAudio.bass;
          arc.mat.uniforms.uReveal.value = arcReveal;
          arc.mat.uniforms.uBurstGlow.value = burstVal;
        });

        // Update living stardust particles organically with each segment's live expansion & reveal
        ringDustMat.uniforms.uLayerAlpha.value = attrAlpha;
        ringDustMat.uniforms.uPixelRatio.value = Math.min(window.devicePixelRatio || 1, 2);
        const dustPosAttr = ringDustGeo.getAttribute('position') as THREE.BufferAttribute;
        const dustAlphaAttr = ringDustGeo.getAttribute('aAlpha') as THREE.BufferAttribute;
        const pulseAngNow = ((-elapsed * 0.96) % (Math.PI * 2) + Math.PI * 2) % (Math.PI * 2);

        for (let i = 0; i < ringDustMeta.length; i++) {
          const dm = ringDustMeta[i];
          const arc = attrArcs[dm.arcIdx];
          if (!arc) continue;
          const bandW = arc.outerRSmooth - arc.innerRSmooth;
          const driftAng = cur.reducedMotion ? 0 : Math.sin(elapsed * dm.speed * 0.45 + dm.phase) * 0.012;
          const gatherAng = (0.5 - dm.angFrac) * arc.activeSmooth * 0.14;
          const clampedFrac = THREE.MathUtils.clamp(dm.angFrac + driftAng + gatherAng, 0.03, 0.97);
          const ang = arc.startAngle + clampedFrac * arc.arcAngle;
          const driftR = cur.reducedMotion ? 0 : Math.cos(elapsed * dm.speed * 0.65 + dm.phase) * (dm.isOuterMist ? 0.05 : 0.028);
          const gatherR = (dm.isOuterMist ? 0.04 : 0.08 * (0.78 - dm.radFrac)) * arc.activeSmooth;
          const r = arc.innerRSmooth + (dm.radFrac + gatherR) * bandW + driftR;

          ringDustPosArr[i * 3] = Math.cos(ang) * r;
          ringDustPosArr[i * 3 + 1] = Math.sin(ang) * r;

          const revealed = clampedFrac <= arc.revealSmooth ? 1.0 : 0.0;
          const twinkle = cur.reducedMotion ? 0.85 : 0.56 + 0.44 * Math.sin(elapsed * (1.2 + dm.speed) + dm.phase);
          const dPulse = Math.abs(Math.atan2(Math.sin(ang - pulseAngNow), Math.cos(ang - pulseAngNow)));
          const shimmerBoost = 1.0 + Math.exp(-Math.pow(dPulse / 0.28, 2)) * 0.65;
          const focusDust = THREE.MathUtils.clamp(arc.focusSmooth, 0.2, 1.15);
          ringDustAlphaArr[i] = dm.baseAlpha * twinkle * shimmerBoost * focusDust * revealed * (1 + arc.activeSmooth * 0.32);
        }
        dustPosAttr.needsUpdate = true;
        dustAlphaAttr.needsUpdate = true;
      }

      // -----------------------------------------------------------------------
      // ACT 03 (SCHEME B): 3D TILTED CONCENTRIC ORBITAL RESONANCE TUNER
      // -----------------------------------------------------------------------
      duelGroup.visible = duelAlpha > 0.004;
      if (duelGroup.visible) {
        const orbDamp = cur.reducedMotion ? 1 : 1 - Math.exp(-5.8 * rawDt);
        const isNarrow = camera.aspect < 0.78;
        const hostRect = host.getBoundingClientRect();

        // Project DOM .guessArena into z = SCALE_RING_Z world space so the tilted orrery sits cleanly
        let arenaCenterX = isNarrow ? 0 : -1.45;
        let arenaCenterY = isNarrow ? 1.5 : 0.14;
        let arenaWidth = isNarrow ? 4.4 : 5.6;
        let arenaHeight = isNarrow ? 2.4 : 4.5;

        const arenaEl = cur.guessArenaRef?.current;
        if (arenaEl && hostRect.width > 0 && hostRect.height > 0) {
          const arenaRect = arenaEl.getBoundingClientRect();
          if (arenaRect.width > 40 && arenaRect.height > 40) {
            camera.updateMatrixWorld();
            duelProjVec.set(0, 0, SCALE_RING_Z).project(camera);
            const ndcZ = duelProjVec.z;
            const leftNdc = ((arenaRect.left - hostRect.left) / hostRect.width) * 2 - 1;
            const rightNdc = ((arenaRect.right - hostRect.left) / hostRect.width) * 2 - 1;
            const topNdc = 1 - ((arenaRect.top - hostRect.top) / hostRect.height) * 2;
            const botNdc = 1 - ((arenaRect.bottom - hostRect.top) / hostRect.height) * 2;
            duelUnprojA.set(leftNdc, topNdc, ndcZ).unproject(camera);
            duelUnprojB.set(rightNdc, botNdc, ndcZ).unproject(camera);
            arenaCenterX = (duelUnprojA.x + duelUnprojB.x) * 0.5;
            arenaCenterY = (duelUnprojA.y + duelUnprojB.y) * 0.5;
            arenaWidth = Math.max(1.4, duelUnprojB.x - duelUnprojA.x);
            arenaHeight = Math.max(1.2, duelUnprojA.y - duelUnprojB.y);
          }
        }

        const fissionP = cur.reducedMotion
          ? 1
          : duelFromScale
            ? THREE.MathUtils.smoothstep(duelIntroAge, 0.14, 0.96)
            : THREE.MathUtils.smoothstep(duelIntroAge, 0, 0.92);
        const hoverName = cur.guessHoverModel ?? null;
        const focusName = isDuelRevealed ? (cur.guessFocusModel ?? null) : null;
        const activeTargetName = hoverName ?? focusName;

        // Fit outermost orbit + winner 72-tick crown comfortably inside arena with breathing room
        const outerExtent = 3.08;
        const maxScaleX = (arenaWidth * (isNarrow ? 0.48 : 0.46)) / outerExtent;
        const maxScaleY = (arenaHeight * (isNarrow ? 0.54 : 0.50)) / (outerExtent * 0.82);
        const targetGroupScale = THREE.MathUtils.clamp(Math.min(maxScaleX, maxScaleY), 0.36, 1.06);

        const targetTiltX = (isNarrow ? -0.50 : -0.58) + (hoverName ? 0.08 : 0) + (cur.reducedMotion ? 0 : Math.sin(elapsed * 0.35) * 0.02);
        const targetTiltY = (isNarrow ? 0.06 : 0.16) + (cur.reducedMotion ? 0 : Math.cos(elapsed * 0.28) * 0.03);
        const targetTiltZ = isNarrow ? -0.10 : -0.22;

        if (duelFromScale && !cur.reducedMotion && duelIntroAge < 0.92) {
          // Seamless Act 02 -> Act 03 morph: glide from Act 02's center & flat 0° tilt straight into Act 03's tilted left arena
          duelGroup.position.set(
            THREE.MathUtils.lerp(duelOriginX, arenaCenterX, duelMorphEase),
            THREE.MathUtils.lerp(duelOriginY, arenaCenterY, duelMorphEase),
            SCALE_RING_Z
          );
          duelGroup.rotation.set(
            THREE.MathUtils.lerp(0, targetTiltX, duelMorphEase),
            THREE.MathUtils.lerp(0, targetTiltY, duelMorphEase),
            THREE.MathUtils.lerp(0, targetTiltZ, duelMorphEase)
          );
          duelGroup.scale.setScalar(THREE.MathUtils.lerp(duelOriginScale, targetGroupScale, duelMorphEase));
        } else if (duelIntroAge < 0.05 && !cur.reducedMotion) {
          duelGroup.position.set(arenaCenterX, arenaCenterY, SCALE_RING_Z);
          duelGroup.rotation.set(-0.34, 0.08, -0.12);
          duelGroup.scale.setScalar(targetGroupScale * 0.96);
        } else {
          duelGroup.position.x += (arenaCenterX - duelGroup.position.x) * orbDamp;
          duelGroup.position.y += (arenaCenterY - duelGroup.position.y) * orbDamp;
          duelGroup.rotation.x += (targetTiltX - duelGroup.rotation.x) * orbDamp;
          duelGroup.rotation.y += (targetTiltY - duelGroup.rotation.y) * orbDamp;
          duelGroup.rotation.z += (targetTiltZ - duelGroup.rotation.z) * orbDamp;
          const nextScale = duelGroup.scale.x + (targetGroupScale - duelGroup.scale.x) * orbDamp;
          duelGroup.scale.setScalar(nextScale);
        }

        // Start all 3 orbits unified at Act 02's exact mid-ring radius so one ring visibly fissions into three
        const fissionOriginR = duelFromScale ? (SCALE_RING_INNER + SCALE_RING_OUTER) * 0.5 : (blindRadii[0] ?? 2.52);
        let hoveredAnchor: { x: number; y: number; color: string } | null = null;

        duelOrbs.forEach((orb, idx) => {
          if (orb.pulseAge < 2.2) orb.pulseAge += rawDt;

          const isHovered = hoverName === orb.name;
          const isInspected = activeTargetName === orb.name;
          const isWinnerRevealed = isDuelRevealed && orb.isWinner;

          // Smoothly split from one Act 02 ring -> 3 blind orbits -> gravity re-sorted revealed orbits
          const desiredR = isDuelRevealed ? orb.revealedRadius : orb.blindRadius;
          const targetR = THREE.MathUtils.lerp(fissionOriginR, desiredR, fissionP);
          const targetBand = isDuelRevealed
            ? activeTargetName
              ? isInspected
                ? orb.isWinner
                  ? 0.40
                  : 0.34
                : orb.isWinner
                  ? 0.28
                  : 0.20
              : orb.isWinner
                ? 0.40
                : 0.22
            : isHovered
              ? 0.34
              : 0.25;

          orb.radiusSmooth += (targetR - orb.radiusSmooth) * orbDamp;
          orb.bandSmooth += (targetBand - orb.bandSmooth) * orbDamp;

          // Single clear focal orbit: when another rank is inspected, even the winner crown dims politely
          const targetHover = isHovered ? 1 : 0;
          const targetWinner = isWinnerRevealed
            ? activeTargetName && !isInspected
              ? 0.28
              : 1
            : 0;
          const targetFocus = isDuelRevealed
            ? activeTargetName
              ? isInspected
                ? 1.24
                : orb.isWinner
                  ? 0.42
                  : 0.32
              : orb.isWinner
                ? 1.14
                : 0.56
            : hoverName
              ? isHovered
                ? 1.22
                : 0.38
              : 0.94;

          orb.hoverSmooth += (targetHover - orb.hoverSmooth) * orbDamp;
          orb.winnerSmooth += (targetWinner - orb.winnerSmooth) * orbDamp;
          orb.focusSmooth += (targetFocus - orb.focusSmooth) * orbDamp;

          if (!cur.reducedMotion) {
            const brake = Math.max(0.03, 1 - orb.hoverSmooth * 0.97);
            const otherSlow = hoverName && !isHovered ? 0.42 : 1.0;
            orb.nodeAngle += orb.orbitSpeed * brake * otherSlow * dt;
          }

          const soloWaveP = !cur.reducedMotion && orb.pulseAge >= 0 && orb.pulseAge < 1.35 ? orb.pulseAge / 1.35 : 0;
          const arrive = cur.reducedMotion ? 1 : THREE.MathUtils.smoothstep(duelIntroAge - idx * 0.06, 0, 0.52);
          orb.opacity = duelAlpha * arrive;

          orb.mat.uniforms.uTime.value = cur.reducedMotion ? 0 : elapsed;
          orb.mat.uniforms.uRadius.value = orb.radiusSmooth;
          orb.mat.uniforms.uBandWidth.value = orb.bandSmooth;
          orb.mat.uniforms.uNodeAngle.value = orb.nodeAngle;
          orb.mat.uniforms.uOpacity.value = orb.opacity;
          orb.mat.uniforms.uHover.value = orb.hoverSmooth;
          orb.mat.uniforms.uFocus.value = orb.focusSmooth;
          orb.mat.uniforms.uWinner.value = orb.winnerSmooth;
          orb.mat.uniforms.uSoloWave.value = soloWaveP;
          orb.mat.uniforms.uAudioBass.value = smoothAudio.bass;

          if (isHovered && !isNarrow && hostRect.width > 0 && hostRect.height > 0) {
            duelGroup.updateMatrixWorld();
            duelNodeWorld
              .set(Math.cos(orb.nodeAngle) * orb.radiusSmooth, Math.sin(orb.nodeAngle) * orb.radiusSmooth, orb.mesh.position.z)
              .applyMatrix4(duelGroup.matrixWorld)
              .project(camera);
            hoveredAnchor = {
              x: hostRect.left + (duelNodeWorld.x * 0.5 + 0.5) * hostRect.width,
              y: hostRect.top + (-duelNodeWorld.y * 0.5 + 0.5) * hostRect.height,
              color: orb.colorCss,
            };
          }
        });

        cur.guessTetherRef?.current?.(hoveredAnchor);

        // Update living orbital stardust streaming along all 3 tilted silk tracks
        duelDustMat.uniforms.uPixelRatio.value = renderer.getPixelRatio();
        duelDustMat.uniforms.uLayerAlpha.value = duelAlpha;
        for (let i = 0; i < duelDustMeta.length; i++) {
          const dm = duelDustMeta[i];
          const orb = duelOrbs[dm.orbIdx];
          if (!orb) continue;
          const speedMod = 1 - orb.hoverSmooth * 0.72;
          const ang = dm.baseAng + (cur.reducedMotion ? 0 : elapsed * (dm.drift + orb.orbitSpeed * 0.25) * speedMod);
          const pulseSurge =
            !cur.reducedMotion && orb.pulseAge >= 0 && orb.pulseAge < 1.25
              ? Math.sin((orb.pulseAge / 1.25) * Math.PI) * 0.22
              : 0;
          const rLocal = orb.radiusSmooth + dm.radialJitter * (orb.bandSmooth * 2.2) + pulseSurge;
          duelDustPosArr[i * 3] = Math.cos(ang) * rLocal;
          duelDustPosArr[i * 3 + 1] = Math.sin(ang) * rLocal;
          duelDustPosArr[i * 3 + 2] = dm.zOff;

          const twinkle = cur.reducedMotion ? 0.84 : 0.52 + 0.48 * Math.sin(elapsed * (1.2 + dm.speed) + dm.phase);
          duelDustAlphaArr[i] =
            dm.baseAlpha *
            twinkle *
            THREE.MathUtils.clamp(orb.focusSmooth, 0.26, 1.2) *
            (1 + orb.hoverSmooth * 0.55 + orb.winnerSmooth * 0.38 + pulseSurge * 2.4);
        }
        duelDustPosAttr.needsUpdate = true;
        duelDustAlphaAttr.needsUpdate = true;
      } else {
        cur.guessTetherRef?.current?.(null);
      }

      // -----------------------------------------------------------------------
      // ACT 04 (SCHEME 1): RIGHT-ANCHORED 3D 24-HOUR LUMINOUS HORIZON SPIRES
      // -----------------------------------------------------------------------
      sundialGroup.visible = sundialAlpha > 0.004;
      if (sundialGroup.visible) {
        const sunDamp = cur.reducedMotion ? 0.45 : 1 - Math.exp(-8.0 * rawDt);
        const sundialIntroAge =
          cur.reducedMotion || sundialIntroStartMs < 0 ? 10 : Math.max(0, (now - sundialIntroStartMs) / 1000);
        if (sundialPulseAge < 2.0) sundialPulseAge += rawDt;

        const hostRect = host.getBoundingClientRect();
        const isNarrow = hostRect.width > 0 && hostRect.width < 760;

        let arenaCenterX = isNarrow ? 0 : 1.72;
        let arenaCenterY = isNarrow ? 0.58 : -0.1;
        let arenaWidth = isNarrow ? 5.6 : 6.6;
        let arenaHeight = isNarrow ? 3.4 : 5.4;

        const sArenaEl = cur.sundialArenaRef?.current;
        if (sArenaEl && hostRect.width > 0 && hostRect.height > 0) {
          const arenaRect = sArenaEl.getBoundingClientRect();
          if (arenaRect.width > 40 && arenaRect.height > 40) {
            camera.updateMatrixWorld();
            sundialProjVec.set(0, 0, SCALE_RING_Z).project(camera);
            const ndcZ = sundialProjVec.z;
            const leftNdc = ((arenaRect.left - hostRect.left) / hostRect.width) * 2 - 1;
            const rightNdc = ((arenaRect.right - hostRect.left) / hostRect.width) * 2 - 1;
            const topNdc = 1 - ((arenaRect.top - hostRect.top) / hostRect.height) * 2;
            const botNdc = 1 - ((arenaRect.bottom - hostRect.top) / hostRect.height) * 2;
            sundialUnprojA.set(leftNdc, topNdc, ndcZ).unproject(camera);
            sundialUnprojB.set(rightNdc, botNdc, ndcZ).unproject(camera);
            arenaCenterX = (sundialUnprojA.x + sundialUnprojB.x) * 0.5;
            arenaCenterY = (sundialUnprojA.y + sundialUnprojB.y) * 0.5;
            arenaWidth = Math.max(1.4, sundialUnprojB.x - sundialUnprojA.x);
            arenaHeight = Math.max(1.2, sundialUnprojA.y - sundialUnprojB.y);
          }
        }

        const selHour = Math.max(0, Math.min(23, cur.selectedDayHour ?? cur.model.peakDayHourPeak));
        const hovHour = cur.hoveredDayHour !== null && cur.hoveredDayHour !== undefined
          ? Math.max(0, Math.min(23, cur.hoveredDayHour))
          : null;
        const activeHour = hovHour ?? selHour;

        const targetHourU = activeHour / 23;
        smoothedHourU += (targetHourU - smoothedHourU) * sunDamp;

        // Place horizon baseline at ~24% above bottom of arena so tall vertical spires
        // soar into the upper 74% while obsidian reflections shimmer below.
        const targetHorizonY = arenaCenterY - arenaHeight * (isNarrow ? 0.24 : 0.27);
        const maxScaleX = (arenaWidth * (isNarrow ? 0.92 : 0.94)) / (HORIZON_SPAN + 0.65);
        const maxScaleY = (arenaHeight * (isNarrow ? 0.72 : 0.74)) / 3.42;
        const targetScale = THREE.MathUtils.clamp(Math.min(maxScaleX, maxScaleY), 0.36, 1.18);

        // Subtle architectural 3D perspective facing the viewer (breaks the circular motif!)
        const targetRotX = (isNarrow ? 0.05 : 0.09) + (cur.reducedMotion ? 0 : Math.sin(elapsed * 0.3) * 0.014);
        const targetRotY = (isNarrow ? 0 : -0.18) + (cur.reducedMotion ? 0 : Math.cos(elapsed * 0.24) * 0.022);
        const targetRotZ = 0;

        if (!isSundialDissolving) {
          if (sundialIntroAge < 0.05 && !cur.reducedMotion) {
            sundialGroup.position.set(arenaCenterX, targetHorizonY, SCALE_RING_Z);
            sundialGroup.rotation.set(0.24, -0.34, 0);
            sundialGroup.scale.setScalar(targetScale * 0.94);
          } else {
            sundialGroup.position.x += (arenaCenterX - sundialGroup.position.x) * sunDamp;
            sundialGroup.position.y += (targetHorizonY - sundialGroup.position.y) * sunDamp;
            sundialGroup.rotation.x += (targetRotX - sundialGroup.rotation.x) * sunDamp;
            sundialGroup.rotation.y += (targetRotY - sundialGroup.rotation.y) * sunDamp;
            sundialGroup.rotation.z += (targetRotZ - sundialGroup.rotation.z) * sunDamp;
            const nextS = sundialGroup.scale.x + (targetScale - sundialGroup.scale.x) * sunDamp;
            sundialGroup.scale.setScalar(nextS);
          }
        }

        if (isSundialDissolving) {
          // ACT 04 -> ACT 05: Pillars rapidly melt down upright as sparks immediately launch into collapse rays
          const dissolve = THREE.MathUtils.smoothstep(sundialCollapseAge, 0, 0.19);
          const fade = 1 - dissolve;
          const baseFade = 1 - THREE.MathUtils.smoothstep(sundialCollapseAge, 0, 0.12);
          sundialDiscMat.uniforms.uTime.value = elapsed;
          sundialDiscMat.uniforms.uOpacity.value = baseFade * 0.65;
          sundialDustMat.uniforms.uPixelRatio.value = renderer.getPixelRatio();
          sundialDustMat.uniforms.uLayerAlpha.value = baseFade * 0.45;
          cur.sundialAnchorRef?.current?.(null);

          sundialNeedles.forEach((sn) => {
            const z0 = 0.02 + (sn.isPeak ? 0.08 : sn.norm * 0.04);
            sn.pivot.position.set(sn.xPos, 0, z0);
            sn.pivot.rotation.set(0, 0, 0);
            const curLen = Math.max(0.06, sn.lenSmooth * THREE.MathUtils.lerp(1.0, 0.22, dissolve));
            sn.mesh.scale.set(1, curLen, 1);
            sn.mesh.position.y = curLen * 0.5;
            sn.mat.uniforms.uTime.value = elapsed;
            sn.mat.uniforms.uOpacity.value = fade * 0.85;
            sn.mat.uniforms.uPulseWave.value = 0;
            sn.reflMat.uniforms.uOpacity.value = baseFade * 0.35;
          });
        } else {
          const pulseP = !cur.reducedMotion && sundialPulseAge >= 0 && sundialPulseAge < 1.25 ? sundialPulseAge / 1.25 : 0;
          sundialDiscMat.uniforms.uTime.value = cur.reducedMotion ? 0 : elapsed;
          sundialDiscMat.uniforms.uOpacity.value = sundialAlpha;
          sundialDiscMat.uniforms.uActiveU.value = smoothedHourU;
          sundialDiscMat.uniforms.uHoverActive.value = hovHour !== null ? 1.0 : 0.35;
          sundialDiscMat.uniforms.uPulseWave.value = pulseP;
          sundialDiscMat.uniforms.uAudioBass.value = smoothAudio.bass;

          let activeTipAnchor: { x: number; y: number; color: string } | null = null;
          sundialGroup.updateMatrixWorld();

          sundialNeedles.forEach((sn) => {
            const z0 = 0.02 + (sn.isPeak ? 0.08 : sn.norm * 0.04);
            sn.pivot.position.set(sn.xPos, 0, z0);
            sn.pivot.rotation.set(0, 0, 0);
            sn.mesh.scale.x = 1;

            const isAct = sn.hour === activeHour;
            const targetAct = isAct ? 1 : 0;
            sn.activeSmooth += (targetAct - sn.activeSmooth) * sunDamp;

            const targetFocus = isAct
              ? 1.26
              : sn.isPeak
                ? hovHour !== null
                  ? 0.56
                  : 0.84
                : sn.norm > 0
                  ? 0.46 + sn.norm * 0.30
                  : 0.24;
            sn.focusSmooth += (targetFocus - sn.focusSmooth) * sunDamp;

            // Sweep-unfold from left (00:00) to right (23:00) on scene entry
            const bloom = cur.reducedMotion
              ? 1
              : THREE.MathUtils.smoothstep(sundialIntroAge - (sn.hour / 24) * 0.46, 0, 0.38);
            const targetLen = sn.baseLen * (isAct ? 1.12 : 1.0) * (0.12 + 0.88 * bloom);
            sn.lenSmooth += (targetLen - sn.lenSmooth) * sunDamp;

            sn.mesh.scale.y = sn.lenSmooth;
            sn.mesh.position.y = sn.lenSmooth * 0.5;

            const reflLen = Math.max(0.14, sn.lenSmooth * 0.35);
            sn.reflMesh.scale.y = reflLen;
            sn.reflMesh.position.y = -reflLen * 0.5;

            sn.mat.uniforms.uTime.value = cur.reducedMotion ? 0 : elapsed;
            sn.mat.uniforms.uOpacity.value = sundialAlpha * bloom;
            sn.mat.uniforms.uActive.value = sn.activeSmooth;
            sn.mat.uniforms.uFocus.value = sn.focusSmooth;
            sn.mat.uniforms.uPulseWave.value = isAct ? pulseP : 0;

            sn.reflMat.uniforms.uTime.value = cur.reducedMotion ? 0 : elapsed;
            sn.reflMat.uniforms.uOpacity.value = sundialAlpha * bloom;
            sn.reflMat.uniforms.uActive.value = sn.activeSmooth;
            sn.reflMat.uniforms.uFocus.value = sn.focusSmooth;
            sn.reflMat.uniforms.uPulseWave.value = isAct ? pulseP : 0;

            if (isAct && hostRect.width > 0 && hostRect.height > 0) {
              sundialCardVec
                .set(sn.xPos, sn.lenSmooth * 0.78, sn.pivot.position.z)
                .applyMatrix4(sundialGroup.matrixWorld)
                .project(camera);
              activeTipAnchor = {
                x: hostRect.left + (sundialCardVec.x * 0.5 + 0.5) * hostRect.width,
                y: hostRect.top + (-sundialCardVec.y * 0.5 + 0.5) * hostRect.height,
                color: sn.colorCss,
              };
            }
          });

          // Project 5 precision horizon timestamps (00 / 06 / 12 / 18 / 23) cleanly below the silk baseline
          const cardinals: Array<{ hour: number; x: number; y: number }> = [];
          if (hostRect.width > 0 && hostRect.height > 0) {
            for (const h of [0, 6, 12, 18, 23]) {
              const xH = -HORIZON_HALF + (h / 23) * HORIZON_SPAN;
              sundialCardVec
                .set(xH, -0.44, 0.04)
                .applyMatrix4(sundialGroup.matrixWorld)
                .project(camera);
              cardinals.push({
                hour: h,
                x: hostRect.left + (sundialCardVec.x * 0.5 + 0.5) * hostRect.width,
                y: hostRect.top + (-sundialCardVec.y * 0.5 + 0.5) * hostRect.height,
              });
            }
          }
          cur.sundialAnchorRef?.current?.({ tip: activeTipAnchor, cardinals });

          // Animate gentle rising ambient stardust across the luminous 24h skyline
          sundialDustMat.uniforms.uPixelRatio.value = renderer.getPixelRatio();
          sundialDustMat.uniforms.uLayerAlpha.value = sundialAlpha;
        }
        for (let i = 0; i < sundialDustMeta.length; i++) {
          const dm = sundialDustMeta[i];
          const yCycle = cur.reducedMotion ? dm.baseY : (dm.baseY + elapsed * dm.riseSpeed) % 3.2;
          sundialDustPosArr[i * 3] = dm.baseX + (cur.reducedMotion ? 0 : Math.sin(elapsed * 0.55 + dm.phase) * 0.08);
          sundialDustPosArr[i * 3 + 1] = yCycle - 0.1;
          sundialDustPosArr[i * 3 + 2] = dm.zOff;
          const heightFade = THREE.MathUtils.smoothstep(yCycle, 0, 0.4) * (1 - THREE.MathUtils.smoothstep(yCycle, 2.4, 3.2));
          const twinkle = cur.reducedMotion ? 0.8 : 0.48 + 0.52 * Math.sin(elapsed * 1.4 + dm.phase);
          sundialDustAlphaArr[i] = dm.baseAlpha * twinkle * heightFade;
        }
        sundialDustPosAttr.needsUpdate = true;
        sundialDustAlphaAttr.needsUpdate = true;
      } else {
        cur.sundialAnchorRef?.current?.(null);
      }

      // ACT 04 -> ACT 05 STAGE B: Detached glowing star-points fan into 3D space and smoothly
      // stretch by velocity into tapered radial collapse rays plunging straight into (0, 0, 0)
      sundialReleaseGroup.visible = isSundialReleasing;
      if (isSundialReleasing) {
        for (let i = 0; i < sundialReleases.length; i++) {
          const rel = sundialReleases[i];
          const localAge = sundialCollapseAge - rel.stagger;
          if (localAge < 0 || localAge > 0.74) {
            rel.head.visible = false;
            rel.tail.visible = false;
            continue;
          }
          const tNorm = THREE.MathUtils.clamp(localAge / 0.70, 0, 1);
          // Immediate continuous inward plunge (zero linger/pause), moving in lockstep with native warpStreaks
          const u = Math.pow(tNorm, 1.45);
          const inv = 1 - u;

          // Quadratic Bezier B(u) from P0 -> P_mid -> (0, 0, 0)
          releasePosTmp.set(
            inv * inv * rel.p0.x + 2 * inv * u * rel.pMid.x,
            inv * inv * rel.p0.y + 2 * inv * u * rel.pMid.y,
            inv * inv * rel.p0.z + 2 * inv * u * rel.pMid.z
          );
          // Analytical tangent B'(u) pointing forward along motion toward (0, 0, 0)
          releaseTanTmp.set(
            2 * inv * (rel.pMid.x - rel.p0.x) - 2 * u * rel.pMid.x,
            2 * inv * (rel.pMid.y - rel.p0.y) - 2 * u * rel.pMid.y,
            2 * inv * (rel.pMid.z - rel.p0.z) - 2 * u * rel.pMid.z
          );
          const speed = releaseTanTmp.length();

          const enterFade = THREE.MathUtils.smoothstep(tNorm, 0, 0.06);
          const coreAbsorbFade = 1 - THREE.MathUtils.smoothstep(tNorm, 0.78, 1.0);
          const alpha = enterFade * coreAbsorbFade;

          // Smooth immediate stretch from detached glowing tip into a sleek collapse ray
          const stretchMix = THREE.MathUtils.smoothstep(tNorm, 0.03, 0.42);
          rel.head.visible = alpha > 0.01;
          rel.head.position.copy(releasePosTmp);
          rel.head.lookAt(camera.position);
          const headScale = rel.baseScale * THREE.MathUtils.lerp(0.86, 0.30, stretchMix);
          rel.head.scale.setScalar(headScale);
          rel.headMat.uniforms.uOpacity.value = alpha * THREE.MathUtils.lerp(0.95, 0.76, stretchMix);
          rel.headMat.uniforms.uPulse.value = 0.7 + (1 - stretchMix) * 0.38;

          // Trailing collapse ray stretches immediately along inward velocity vector into (0, 0, 0)
          const tailLen = stretchMix * Math.min(2.75, 0.52 + speed * 0.28) * (1 - THREE.MathUtils.smoothstep(tNorm, 0.82, 1.0));
          rel.tail.visible = tailLen > 0.03 && alpha > 0.01;
          if (rel.tail.visible) {
            rel.tail.position.copy(releasePosTmp);
            releaseTanTmp.normalize().negate();
            rel.tail.quaternion.setFromUnitVectors(releaseUpAxis, releaseTanTmp);
            rel.tail.scale.set(THREE.MathUtils.lerp(0.65, 1.15, stretchMix), tailLen, THREE.MathUtils.lerp(0.65, 1.15, stretchMix));
            rel.tailMat.uniforms.uOpacity.value = alpha * stretchMix * 0.92;
          }
        }
      }

      // -----------------------------------------------------------------------
      // ACT 05: 3-STAGE OBSIDIAN SILK SINGULARITY SUPERNOVA
      // -----------------------------------------------------------------------
      burstGroup.visible = burstAlpha > 0.004;
      if (burstGroup.visible) {
        if (cur.climaxBloomed && !prevBloomed) {
          burstAge = 0;
        } else if (!cur.climaxBloomed) {
          burstAge = 0;
          warpConvergeAge += dt;
        }
        prevBloomed = cur.climaxBloomed;
        if (cur.climaxBloomed) burstAge += dt;

        const bloomVal = cur.climaxBloomed ? 1.0 : 0.0;
        burstGroup.rotation.y += dt * (cur.climaxBloomed ? 0.12 : 0.28);
        burstGroup.scale.setScalar(0.88 + 0.12 * burstAlpha);

        // Stage 1: calm theme-blue silk streaks flowing smoothly into the charging core in lockstep with detached pillar rays
        const warpFadeIn = THREE.MathUtils.smoothstep(warpConvergeAge, 0.04, 0.28);
        const warpVisibleAlpha = cur.reducedMotion
          ? 0
          : cur.climaxBloomed
            ? Math.max(0, 1 - burstAge / 0.26) * burstAlpha
            : warpFadeIn * burstAlpha;
        warpStreakGroup.visible = warpVisibleAlpha > 0.005;
        if (warpStreakGroup.visible) {
          warpStreaks.forEach((ws) => {
            ws.mat.uniforms.uTime.value = elapsed * 1.15;
            ws.mat.uniforms.uOpacity.value = warpVisibleAlpha * 0.86;
          });
        }

        const chargePulse = cur.climaxBloomed ? 0 : buildupPull * 0.16;
        const coreScale = cur.climaxBloomed
          ? (0.64 + detonationSpike * 0.58) + smoothAudio.bass * 0.16
          : (0.36 + chargePulse) + smoothAudio.bass * 0.16;
        supernovaCoreMat.uniforms.uTime.value = elapsed;
        supernovaCoreMat.uniforms.uBloom.value += (bloomVal - (supernovaCoreMat.uniforms.uBloom.value as number)) * camDamp;
        supernovaCoreMat.uniforms.uAudio.value = smoothAudio.bass + chargePulse * 1.4 + detonationSpike * 1.8;
        supernovaCoreMat.uniforms.uLayerAlpha.value = burstAlpha;
        supernovaCore.scale.setScalar(coreScale);

        // Stage 2: High-impact wide anamorphic star-flare ignition (peaks at 0.04s, dissolves by 0.72s)
        if (cur.climaxBloomed && !cur.reducedMotion && burstAge >= 0 && burstAge < 0.72) {
          const norm = burstAge / 0.72;
          const rise = THREE.MathUtils.smoothstep(burstAge, 0, 0.036);
          const fall = Math.pow(1 - norm, 2.0);
          flashMesh.visible = true;
          flashMesh.lookAt(camera.position);
          flashMesh.scale.setScalar(0.95 + (1 - Math.pow(1 - norm, 3.2)) * 1.35);
          flashMat.uniforms.uOpacity.value = rise * fall * 1.0 * burstAlpha;
          flashMat.uniforms.uSpread.value = norm;
        } else {
          flashMesh.visible = false;
        }

        // Stage 2: Tri-axial 3D-tilted razor silk shockwaves sweeping across the full viewport
        silkWaves.forEach((sw, idx) => {
          const waveT = burstAge - sw.delay;
          if (cur.climaxBloomed && !cur.reducedMotion && waveT > 0 && waveT < sw.dur) {
            const norm = waveT / sw.dur;
            const ease = 1 - Math.pow(1 - norm, 3.6);
            sw.mesh.visible = true;
            sw.mesh.rotation.set(
              sw.rot[0] + norm * (idx === 0 ? 0.16 : idx === 1 ? -0.14 : 0.12),
              sw.rot[1] + norm * (idx === 0 ? 0.24 : idx === 1 ? -0.20 : 0.18),
              sw.rot[2]
            );
            sw.mesh.scale.setScalar(0.38 + ease * sw.maxScale);
            sw.mat.uniforms.uOpacity.value = Math.pow(1 - norm, 1.35) * 0.90 * burstAlpha;
            sw.mat.uniforms.uTime.value = elapsed;
          } else {
            sw.mesh.visible = false;
          }
        });

        // Stage 2: 32 light-speed radial shock rays blasting past the screen edges (t=0..0.68s)
        const raysActive = cur.climaxBloomed && !cur.reducedMotion && burstAge >= 0 && burstAge < 0.76;
        speedRayGroup.visible = raysActive;
        if (raysActive) {
          speedRays.forEach((sr) => {
            const rt = burstAge - sr.delay;
            if (rt > 0 && rt < 0.64) {
              const rn = rt / 0.64;
              sr.mesh.visible = true;
              sr.mat.uniforms.uTime.value = rt * sr.speed;
              sr.mat.uniforms.uOpacity.value = Math.sin(rn * Math.PI) * Math.pow(1 - rn, 0.85) * 0.95 * burstAlpha;
            } else {
              sr.mesh.visible = false;
            }
          });
        }

        const hoverFilter = cur.polyphonyHoverModel ?? null;
        const focusDamp = cur.reducedMotion ? 0.5 : 1 - Math.exp(-9.0 * rawDt);
        burstComets.forEach((bc) => {
          if (!cur.climaxBloomed) {
            // Keep all outward starburst tubes completely hidden during Stage 1 convergence
            // so zero stub cylinders protrude from the singularity sphere.
            bc.mesh.visible = false;
            bc.headSprite.visible = false;
            bc.mat.uniforms.uProgress.value = 0.04;
            bc.mat.uniforms.uLayerAlpha.value = 0;
            bc.headMat.uniforms.uOpacity.value = 0;
            return;
          }

          bc.mesh.visible = true;
          bc.headSprite.visible = true;

          let targetProgress = 1.0;
          if (!cur.reducedMotion) {
            const localT = Math.max(0, burstAge - bc.delay * 0.72);
            targetProgress = Math.min(1.0, 0.04 + (1 - Math.pow(1 - Math.min(1, localT / 0.96), 3.6)) * 0.96);
          }
          const curProg = bc.mat.uniforms.uProgress.value as number;
          const nextProg = curProg + (targetProgress - curProg) * (cur.reducedMotion ? 0.45 : 0.18);

          const matchesHover = hoverFilter && bc.modelName === hoverFilter;
          const targetFocus = hoverFilter ? (matchesHover ? 1.32 : 0.22) : 1.0;
          bc.focusSmooth += (targetFocus - bc.focusSmooth) * focusDamp;

          bc.mat.uniforms.uProgress.value = nextProg;
          bc.mat.uniforms.uTime.value = elapsed;
          bc.mat.uniforms.uBloom.value = bloomVal;
          bc.mat.uniforms.uAudio.value = smoothAudio.overall;
          bc.mat.uniforms.uFocus.value = bc.focusSmooth;
          bc.mat.uniforms.uLayerAlpha.value = burstAlpha;

          bc.curve.getPoint(Math.max(0.05, Math.min(1.0, nextProg)), headPt);
          const posAttr = bc.headSprite.geometry.attributes.position as THREE.BufferAttribute;
          posAttr.setXYZ(0, headPt.x, headPt.y, headPt.z);
          posAttr.needsUpdate = true;
          bc.headMat.uniforms.uPulse.value = smoothAudio.high + (matchesHover ? 0.35 : 0);
          bc.headMat.uniforms.uOpacity.value =
            (bc.activeAtPeak ? 0.86 : 0.32) *
            burstAlpha *
            THREE.MathUtils.clamp(bc.focusSmooth, 0.18, 1.3);
        });

        // Stage 2-3: 3D spherical diamond stardust shock-shell bursting outward & settling into living cosmos
        burstDustMat.uniforms.uPixelRatio.value = renderer.getPixelRatio();
        burstDustMat.uniforms.uLayerAlpha.value = burstAlpha;
        const shellEase = cur.climaxBloomed
          ? cur.reducedMotion
            ? 1
            : 1 - Math.pow(1 - Math.min(1, burstAge / 1.05), 4)
          : 0;
        const ambientEase = cur.climaxBloomed
          ? cur.reducedMotion
            ? 1
            : 1 - Math.pow(1 - Math.min(1, burstAge / 1.55), 3)
          : 0;
        const shellSurgeBoost =
          cur.climaxBloomed && !cur.reducedMotion && burstAge < 1.15
            ? 1.0 + Math.pow(1 - burstAge / 1.15, 2) * 0.55
            : 1.0;
        for (let i = 0; i < burstDustDirs.length; i++) {
          const bd = burstDustDirs[i];
          const easeP = bd.isShell ? shellEase : ambientEase;
          const rCur = THREE.MathUtils.lerp(bd.rShell, bd.rMax, easeP);
          const drift = cur.reducedMotion ? 0 : Math.sin(elapsed * 0.42 + bd.phase) * 0.16;
          burstDustPosArr[i * 3] = bd.dx * (rCur + drift);
          burstDustPosArr[i * 3 + 1] = bd.dy * (rCur + drift * 0.7);
          burstDustPosArr[i * 3 + 2] = bd.dz * (rCur + drift);
          const twinkle = cur.reducedMotion ? 0.82 : 0.48 + 0.52 * Math.sin(elapsed * (1.2 + bd.speed) + bd.phase);
          const boost = bd.isShell ? shellSurgeBoost : 1.0;
          burstDustAlphaArr[i] = cur.climaxBloomed ? Math.min(1.0, bd.baseAlpha * twinkle * 0.90 * boost) : 0;
        }
        burstDustPosAttr.needsUpdate = true;
        burstDustAlphaAttr.needsUpdate = true;
      }

      // -----------------------------------------------------------------------
      // ACT 06: STEADY STUDIO BACKLIGHT & ACT-01 RISING BOKEH ORBS
      // -----------------------------------------------------------------------
      receiptGroup.visible = receiptAlpha > 0.004;
      if (receiptGroup.visible) {
        receiptGroup.rotation.set(0, 0, 0);

        receiptDustMat.uniforms.uLayerAlpha.value = receiptAlpha * 0.92;
        receiptDustMat.uniforms.uPixelRatio.value = Math.min(window.devicePixelRatio || 1, 2);
        const rPosAttr = receiptDustGeo.getAttribute('position') as THREE.BufferAttribute;
        const rAlphaAttr = receiptDustGeo.getAttribute('aAlpha') as THREE.BufferAttribute;
        const pricingOn = Boolean(cur.receiptPricingRevealed);
        for (let i = 0; i < receiptDustMeta.length; i++) {
          const dm = receiptDustMeta[i];
          const yLoop = cur.reducedMotion
            ? dm.baseY
            : ((((dm.baseY + elapsed * dm.speed + 3.4) % 6.8) + 6.8) % 6.8) - 3.4;
          receiptDustPosArr[i * 3] =
            dm.baseX + (cur.reducedMotion ? 0 : Math.sin(elapsed * 0.52 + dm.phase) * dm.swayAmp);
          receiptDustPosArr[i * 3 + 1] = yLoop;
          const edgeFade = 1 - Math.pow(Math.abs(yLoop) / 3.45, 2);
          const twinkle = cur.reducedMotion
            ? 0.82
            : 0.55 + 0.45 * Math.sin(elapsed * 1.45 + dm.phase);
          let colorGain = 0.86;
          if (dm.kind === 'emerald') colorGain = pricingOn ? 1.24 : 0.72;
          else if (dm.kind === 'amber') colorGain = pricingOn ? 1.12 : 0.42;
          else if (dm.kind === 'white') colorGain = 0.92;
          else colorGain = pricingOn ? 0.72 : 1.04;
          receiptDustAlphaArr[i] = dm.baseAlpha * Math.max(0, edgeFade) * twinkle * colorGain;
        }
        rPosAttr.needsUpdate = true;
        rAlphaAttr.needsUpdate = true;
      }

      if (composer) {
        composer.render();
      } else {
        renderer!.render(scene3d, camera);
      }
      if (!firstFrameNotified) {
        firstFrameNotified = true;
        propsRef.current.onFirstFrameReady?.();
      }
    };

    rafId = window.requestAnimationFrame(animate);

    const handleResize = () => {
      if (!host || !renderer) return;
      const nw = Math.max(1, host.clientWidth || window.innerWidth);
      const nh = Math.max(1, host.clientHeight || window.innerHeight);
      camera.aspect = nw / nh;
      camera.updateProjectionMatrix();
      renderer.setSize(nw, nh, false);
      if (composer) {
        composer.setSize(nw, nh);
      }
    };

    window.addEventListener('resize', handleResize);
    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(handleResize) : null;
    ro?.observe(host);

    return () => {
      window.cancelAnimationFrame(rafId);
      window.removeEventListener('resize', handleResize);
      ro?.disconnect();
      if (captureWebglRef) captureWebglRef.current = null;
      if (ringHitRef) ringHitRef.current = null;
      if (guessHitRef) guessHitRef.current = null;
      if (sundialHitRef) sundialHitRef.current = null;
      disposables.forEach((d) => d.dispose());
      composer?.dispose();
      renderer?.dispose();
      if (renderer?.domElement.parentNode === host) {
        host.removeChild(renderer.domElement);
      }
    };
  }, [props.model.snapshotId]);

  return <div ref={containerRef} className={props.className} aria-hidden="true" />;
}
