import * as THREE from 'three';

/**
 * CPAMP Native 6-Color Dark Prism Shader Suite:
 * Core Blue #60a5fa | Cyan #22d3ee | Emerald #34d399
 * Violet    #a78bfa | Amber #fbbf24 | Rose    #f472b6
 *
 * Every shader supports continuous uOpacity / uLayerAlpha cross-fading so scenes
 * transition smoothly with zero boolean visibility pops.
 */

/**
 * Seamless 360° CPAMP 3-color Silk Aureole Corona (Act 00 / 07 / 08).
 */
export function createAureoleDiscMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uCollapse: { value: 0 },
      uColorA: { value: new THREE.Color(0x60a5fa) },
      uColorB: { value: new THREE.Color(0x22d3ee) },
      uColorC: { value: new THREE.Color(0xa78bfa) },
      uRimColor: { value: new THREE.Color(0xfbbf24) },
      uAudioBass: { value: 0 },
      uAudioHigh: { value: 0 },
      uOpacity: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform float uCollapse;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform vec3 uColorC;
      uniform vec3 uRimColor;
      uniform float uAudioBass;
      uniform float uAudioHigh;
      uniform float uOpacity;

      varying vec2 vUv;

      float hash21(vec2 p) {
        p = fract(p * vec2(123.34, 456.21));
        p += dot(p, p + 45.32);
        return fract(p.x * p.y);
      }

      float noise(vec2 p) {
        vec2 i = floor(p);
        vec2 f = fract(p);
        f = f * f * (3.0 - 2.0 * f);
        float a = hash21(i);
        float b = hash21(i + vec2(1.0, 0.0));
        float c = hash21(i + vec2(0.0, 1.0));
        float d = hash21(i + vec2(1.0, 1.0));
        return mix(mix(a, b, f.x), mix(c, d, f.x), f.y);
      }

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        if (r > 1.0) discard;

        float targetRing = mix(0.42, 0.14, uCollapse * uCollapse);
        float angle = atan(p.y, p.x);

        float swirl1 = angle + uTime * 0.34 + 2.2 / (r + 0.38);
        float swirl2 = angle - uTime * 0.21 + 3.6 / (r + 0.44);
        vec2 sc1 = vec2(cos(swirl1), sin(swirl1)) * (2.4 + r * 3.6) + vec2(uTime * 0.16, -uTime * 0.12);
        vec2 sc2 = vec2(cos(swirl2), sin(swirl2)) * (4.1 + r * 4.8) + vec2(-uTime * 0.19, uTime * 0.14);
        float silk1 = noise(sc1);
        float silk2 = noise(sc2);
        float filaments = pow(clamp(silk1 * 0.6 + silk2 * 0.46, 0.0, 1.0), 1.8);

        float ringWave = sin((r - targetRing) * 44.0 - uTime * 1.9) * 0.5 + 0.5;
        float fineThreads = pow(ringWave, 5.2) * smoothstep(targetRing - 0.01, targetRing + 0.055, r) * (1.0 - smoothstep(targetRing + 0.15, 0.92, r));

        float dRing = r - targetRing;
        float photonRing = exp(-pow(dRing / mix(0.018, 0.036, uCollapse), 2.0));
        float innerShadow = smoothstep(targetRing - 0.04, targetRing + 0.01, r);
        float coronaEnvelope = innerShadow * pow(clamp(1.0 - smoothstep(targetRing, 0.97, r), 0.0, 1.0), 1.75);

        float hueWave = 0.5 + 0.5 * cos(angle * 2.0 - uTime * 0.28 + r * 2.2);
        float radialMix = clamp((r - targetRing) / max(0.12, 0.92 - targetRing), 0.0, 1.0);
        vec3 baseTint = mix(mix(uColorA, uColorB, hueWave), uColorC, smoothstep(0.18, 0.88, radialMix));
        float crescent = 0.72 + 0.28 * cos(angle - 0.8 + uTime * 0.15);

        vec3 col = baseTint * coronaEnvelope * (0.26 + filaments * 0.74) * crescent;
        col += mix(uColorB, uRimColor, 0.52) * fineThreads * (0.4 + uAudioHigh * 0.45);
        col += mix(baseTint, uRimColor, 0.58) * photonRing * (0.72 + uAudioBass * 0.3 + uCollapse * 0.65);

        float alpha = (coronaEnvelope * (0.22 + filaments * 0.52) + photonRing * 0.74 + fineThreads * 0.3);
        alpha *= (1.0 - smoothstep(0.86, 1.0, r)) * uOpacity;
        if (alpha <= 0.002) discard;

        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.92));
      }
    `,
  });
}

/**
 * Luminous orbital track shader (Act 03 model duel rings & Act 07/08 8-band circadian tracks).
 * Supports beat-locked spotlight boost (uSpotlight) when auditioning a model or playing signature.
 */
export function createOrbitalArcMaterial(
  colorHex: number,
  arcSpan: number,
  phase: number,
  speed: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: new THREE.Color(colorHex) },
      uHotColor: { value: new THREE.Color(0xfffbeb) },
      uArcSpan: { value: arcSpan },
      uPhase: { value: phase },
      uSpeed: { value: speed },
      uOpacity: { value: 0.76 },
      uLayerAlpha: { value: 1.0 },
      uPulse: { value: 0 },
      uSpotlight: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColor;
      uniform vec3 uHotColor;
      uniform float uArcSpan;
      uniform float uPhase;
      uniform float uSpeed;
      uniform float uOpacity;
      uniform float uLayerAlpha;
      uniform float uPulse;
      uniform float uSpotlight;

      varying vec2 vUv;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        float pos = fract(vUv.x - uTime * uSpeed + uPhase);
        float inArc = smoothstep(0.0, 0.06, pos) * (1.0 - smoothstep(uArcSpan * 0.86, uArcSpan, pos));
        float leadTip = exp(-pow((pos - uArcSpan * 0.86) * 28.0, 2.0));
        float track = 0.1 + uSpotlight * 0.36;

        float intensity = track + inArc * (0.52 + uPulse * 0.38 + uSpotlight * 0.55) + leadTip * (0.68 + uPulse * 0.32 + uSpotlight * 0.5);
        vec3 col = mix(uColor, uHotColor, clamp(leadTip * 0.58 + inArc * 0.14 + uSpotlight * 0.35, 0.0, 0.92));
        float alpha = clamp(intensity * uOpacity * uLayerAlpha, 0.0, 0.92);
        if (alpha <= 0.002) discard;

        gl_FragColor = vec4(col * (0.82 + uPulse * 0.24 + uSpotlight * 0.5), alpha);
      }
    `,
  });
}

/**
 * Concentric Orbital Resonance Tuner Track (Act 03 · Scheme B).
 * Shares Act 01/02's pure additive silk-glass language on a 3D tilted plane:
 * - Multi-layer inner-dissolving silk orbit band + triple-filament crest
 * - Orbiting luminous star-core planet with trailing silk comet wake
 * - Hover lock-on flare + winner outer 72-tick astronomical crown
 * - Dual radial + orbital sonic resonance pulse on solo / 3-orbit ensemble chord
 */
export function createOrbitalTunerTrackMaterial(
  colorHex: number,
  accentHex: number,
  phaseOffset: number,
  planeHalfExtent: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: new THREE.Color(colorHex) },
      uAccent: { value: new THREE.Color(accentHex) },
      uPhase: { value: phaseOffset },
      uHalfExtent: { value: planeHalfExtent },
      uRadius: { value: 2.2 },
      uBandWidth: { value: 0.26 },
      uNodeAngle: { value: phaseOffset },
      uNodeDir: { value: 1.0 },
      uOpacity: { value: 0 },
      uHover: { value: 0 },
      uFocus: { value: 1 },
      uWinner: { value: 0 },
      uSoloWave: { value: 0 },
      uAudioBass: { value: 0 },
    },
    vertexShader: /* glsl */ `
      uniform float uHalfExtent;
      varying vec2 vWorldXY;
      void main() {
        vWorldXY = (uv * 2.0 - 1.0) * uHalfExtent;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uTime;
      uniform vec3 uColor;
      uniform vec3 uAccent;
      uniform float uPhase;
      uniform float uHalfExtent;
      uniform float uRadius;
      uniform float uBandWidth;
      uniform float uNodeAngle;
      uniform float uNodeDir;
      uniform float uOpacity;
      uniform float uHover;
      uniform float uFocus;
      uniform float uWinner;
      uniform float uSoloWave;
      uniform float uAudioBass;
      varying vec2 vWorldXY;

      float gaussian(float x) {
        return exp(-x * x);
      }

      void main() {
        if (uOpacity <= 0.002) discard;

        float r = length(vWorldXY);
        if (r > uHalfExtent * 0.992) discard;
        float px = max(fwidth(r), 0.008);
        float ang = atan(vWorldXY.y, vWorldXY.x);
        float quadFade = 1.0 - smoothstep(uHalfExtent * 0.84, uHalfExtent * 0.985, r);

        // 1. Multi-layer additive silk orbit ribbon (inner melts into obsidian, outer crisp triple-filament)
        float innerR = max(0.32, uRadius - uBandWidth);
        float u = clamp((r - innerR) / max(0.001, uRadius - innerR), 0.0, 1.0);
        float inBand = smoothstep(innerR - px * 2.0, innerR + uBandWidth * 0.34, r)
                     * (1.0 - smoothstep(uRadius - px * 1.15, uRadius + px * 1.15, r));

        float silkFlow = 0.72 + 0.16 * sin(ang * 2.0 - uTime * 0.45 + uPhase)
                              + 0.12 * sin(ang * 3.0 + uTime * 0.32 - uPhase * 1.3);
        float veil = pow(u, 1.42) * (0.20 + uHover * 0.12 + uWinner * 0.10) * silkFlow;
        float midSheet = pow(smoothstep(0.28, 0.98, u), 1.95) * (0.16 + uHover * 0.10 + uWinner * 0.09);
        float outerLumen = pow(smoothstep(0.62, 1.0, u), 2.35) * (0.20 + uHover * 0.12 + uWinner * 0.10);

        float crestW = max(px * 1.6, 0.018);
        float crestMain = gaussian((r - uRadius) / crestW) * (0.58 + uHover * 0.34 + uWinner * 0.22);
        float crestEcho = gaussian((r - (uRadius - uBandWidth * 0.22)) / (crestW * 1.65)) * (0.22 + uHover * 0.12 + uWinner * 0.08);
        float crestInner = gaussian((r - (uRadius - uBandWidth * 0.46)) / (crestW * 2.2)) * (0.10 + uWinner * 0.07);

        // Soft outer atmospheric mist strictly decaying before next orbit
        float dOut = max(0.0, r - uRadius);
        float outerMist = exp(-dOut / (0.14 + uHover * 0.06 + uWinner * 0.09))
                        * smoothstep(uRadius - 0.03, uRadius + 0.02, r)
                        * (0.13 + uHover * 0.12 + uWinner * 0.12);

        // 2. Orbiting star-core planet + directional silk comet wake along the track
        vec2 nodePos = vec2(cos(uNodeAngle), sin(uNodeAngle)) * uRadius;
        float dNode = length(vWorldXY - nodePos);
        float dAngSigned = mod((uNodeAngle - ang) * uNodeDir + 6.2831853, 6.2831853);
        float cometTail = exp(-dAngSigned * (2.2 - uHover * 0.55)) * smoothstep(6.28, 6.18, dAngSigned);
        float tailBand = gaussian((r - uRadius) / max(px * 2.4, 0.032)) * cometTail * (0.52 + uHover * 0.36 + uWinner * 0.24);

        float nodeSize = 0.11 + uHover * 0.045 + uWinner * 0.035;
        float nodePin = exp(-pow(dNode / (nodeSize * 0.42), 2.0)) * (1.15 + uHover * 0.45 + uWinner * 0.32 + uAudioBass * 0.14);
        float nodeHalo = exp(-dNode / (nodeSize * 2.25)) * (0.34 + uHover * 0.24 + uWinner * 0.18);
        // Subtle 4-point diamond diffraction glint around the locked/winner star-core
        vec2 dn = vWorldXY - nodePos;
        float cA = cos(-uNodeAngle);
        float sA = sin(-uNodeAngle);
        vec2 rn = vec2(dn.x * cA - dn.y * sA, dn.x * sA + dn.y * cA);
        float spikeA = exp(-abs(rn.y) / max(px * 1.8, 0.015)) * exp(-abs(rn.x) / (nodeSize * 3.8));
        float spikeB = exp(-abs(rn.x) / max(px * 1.8, 0.015)) * exp(-abs(rn.y) / (nodeSize * 3.8));
        float nodeCross = (spikeA + spikeB) * (0.14 + uHover * 0.38 + uWinner * 0.32);

        // 3. Winner reveal precision astronomical crown (outer hairline + 72 rotating star-dial ticks)
        float crownR = uRadius + 0.24;
        float crownArc = gaussian((r - crownR) / max(px * 1.65, 0.015)) * uWinner * 0.42;
        float tickWave = smoothstep(0.68, 0.95, cos((ang - uTime * 0.12) * 72.0));
        float crownTicks = gaussian((r - (uRadius + 0.36)) / max(px * 2.3, 0.024)) * tickWave * uWinner * 0.34;

        // 4. Dual sonic resonance pulse (radial wave + orbital ring flash racing from the planet)
        float waveP = clamp(uSoloWave, 0.0, 1.0);
        float waveVis = step(0.001, waveP) * (1.0 - step(0.999, waveP));
        float waveR = uRadius + (1.0 - pow(1.0 - waveP, 2.2)) * 0.72;
        float radialWave = gaussian((r - waveR) / max(px * 2.4, 0.032))
                         * pow(1.0 - waveP, 1.45) * sin(waveP * 3.1415926) * 0.85 * waveVis;
        float angDist = abs(atan(sin(ang - uNodeAngle), cos(ang - uNodeAngle)));
        float arcWaveDist = abs(angDist - waveP * 3.1415926);
        float orbitWave = gaussian((r - uRadius) / max(px * 2.6, 0.036))
                        * gaussian(arcWaveDist / 0.28) * sin(waveP * 3.1415926) * 0.95 * waveVis;

        vec3 richTone = uColor * 1.10;
        vec3 highlightTone = mix(uColor, vec3(0.94, 0.98, 1.0), 0.42);
        vec3 crownTone = mix(uColor, uAccent, 0.50);

        vec3 col = vec3(0.0);
        col += richTone * (veil + midSheet) * inBand;
        col += mix(uColor, highlightTone, 0.36) * outerLumen * inBand;
        col += highlightTone * (crestMain + crestEcho + crestInner + tailBand);
        col += mix(uColor, vec3(0.90, 0.96, 1.0), 0.20) * outerMist;
        col += mix(uColor, vec3(0.98, 0.99, 1.0), 0.68) * (nodePin + nodeCross);
        col += mix(uColor, highlightTone, 0.32) * nodeHalo;
        col += mix(crownTone, vec3(1.0, 0.97, 0.90), 0.22) * (crownArc + crownTicks);
        col += mix(uColor, vec3(0.96, 0.99, 1.0), 0.42) * (radialWave + orbitWave);

        col *= uFocus * quadFade * uOpacity;
        float outAlpha = clamp(max(col.r, max(col.g, col.b)), 0.0, 0.96);
        if (outAlpha <= 0.002) discard;
        gl_FragColor = vec4(col, outAlpha);
      }
    `,
  });
}

/**
 * Machined dark-obsidian optical glass triangular prism (Direction 1: Prism Routing).
 * Zero flat pastel fill, zero crude wireframe — relies on deep dark glass absorption,
 * razor-sharp bevel Fresnel highlights, and an internal diagonal caustic refraction band.
 */
export function createMachinedGlassPrismMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: true,
    side: THREE.FrontSide,
    uniforms: {
      uTime: { value: 0 },
      uSurge: { value: 0 },
      uColorA: { value: new THREE.Color(0x60a5fa) },
      uColorB: { value: new THREE.Color(0x22d3ee) },
      uColorC: { value: new THREE.Color(0xa78bfa) },
      uRimColor: { value: new THREE.Color(0xfbbf24) },
      uAudioBass: { value: 0 },
      uAudioHigh: { value: 0 },
      uOpacity: { value: 0.96 },
    },
    vertexShader: /* glsl */ `
      varying vec3 vNormalW;
      varying vec3 vWorldPos;
      varying vec3 vLocalPos;
      void main() {
        vLocalPos = position;
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        vNormalW = normalize(mat3(modelMatrix) * normal);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform float uSurge;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform vec3 uColorC;
      uniform vec3 uRimColor;
      uniform float uAudioBass;
      uniform float uAudioHigh;
      uniform float uOpacity;

      varying vec3 vNormalW;
      varying vec3 vWorldPos;
      varying vec3 vLocalPos;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec3 n = normalize(vNormalW);
        vec3 viewDir = normalize(cameraPosition - vWorldPos);
        float ndotv = clamp(abs(dot(n, viewDir)), 0.0, 1.0);

        // Tight optical glass Fresnel — keeps interior deep obsidian while lighting chamfered bevels
        float fresnel = pow(1.0 - ndotv, 2.8);
        float edgeSharp = pow(1.0 - ndotv, 5.5);

        vec3 lKey = normalize(vec3(-0.78, 0.54, 0.42));
        vec3 lRim = normalize(vec3(0.82, -0.18, 0.54));
        float specKey = pow(clamp(dot(n, normalize(lKey + viewDir)), 0.0, 1.0), 86.0);
        float specRim = pow(clamp(dot(n, normalize(lRim + viewDir)), 0.0, 1.0), 42.0);
        float faceGrad = clamp(dot(n, lKey) * 0.5 + 0.5, 0.0, 1.0);

        // Subtle chromatic dispersion across beveled edges (left cyan/blue -> right violet/amber)
        float disp = clamp(0.5 + n.x * 0.65 + n.y * 0.25 + sin(uTime * 0.35) * 0.05, 0.0, 1.0);
        vec3 edgeTint = disp < 0.5
          ? mix(uColorB, uColorA, disp * 2.0)
          : mix(uColorC, uRimColor, (disp - 0.5) * 2.0);

        // Narrow internal refracted optical beam band (keeps prism body dark smoked obsidian)
        float beamLine = abs(vLocalPos.y - (0.03 - vLocalPos.x * 0.05));
        float beamSpread = mix(0.055, 0.18, clamp((vLocalPos.x + 0.6) / 1.2, 0.0, 1.0));
        float internalBeam = exp(-pow(beamLine / beamSpread, 2.0)) * smoothstep(-0.85, 0.75, vLocalPos.x);
        vec3 internalSpectrum = mix(
          vec3(0.92, 0.98, 1.0),
          mix(uColorB, uColorC, clamp(0.5 + vLocalPos.y * 2.2, 0.0, 1.0)),
          smoothstep(-0.15, 0.55, vLocalPos.x)
        );

        vec3 obsidianBase = mix(vec3(0.008, 0.012, 0.024), vec3(0.02, 0.032, 0.06), faceGrad * 0.55);
        vec3 col = obsidianBase;
        col += internalSpectrum * internalBeam * (0.36 + uAudioHigh * 0.18 + uSurge * 0.6);
        col += edgeTint * fresnel * (0.72 + uAudioBass * 0.2 + uSurge * 0.4);
        col += vec3(0.96, 0.99, 1.0) * edgeSharp * 0.68;
        col += vec3(0.98, 0.99, 1.0) * specKey * 0.78;
        col += edgeTint * specRim * 0.36;

        float alpha = clamp(uOpacity * (0.82 + fresnel * 0.18), 0.0, 0.96);
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Precision optical laser filament with razor-sharp Gaussian core and restrained halo.
 * Eliminates blown-out flashlight blobs at prism entry/exit points.
 */
export function createPrecisionLaserMaterial(
  colorHex: number,
  baseOpacity: number,
  direction: 'in' | 'out'
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: new THREE.Color(colorHex) },
      uOpacity: { value: baseOpacity },
      uLayerAlpha: { value: 1.0 },
      uSurge: { value: 0 },
      uAudio: { value: 0 },
      uDir: { value: direction === 'in' ? 1.0 : -1.0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColor;
      uniform float uOpacity;
      uniform float uLayerAlpha;
      uniform float uSurge;
      uniform float uAudio;
      uniform float uDir;
      varying vec2 vUv;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        float dy = abs(vUv.y - 0.5) * 2.0;
        // Ultra-tight laser core + subtle optical scatter halo
        float core = exp(-dy * dy * 58.0);
        float halo = pow(max(0.0, 1.0 - dy), 4.0) * 0.24;

        // Clean taper: incoming beam sharpens into prism (x=1); outgoing rays taper cleanly into space (x=1)
        float along = uDir > 0.0
          ? smoothstep(0.0, 0.24, vUv.x) * (1.0 - smoothstep(0.92, 1.0, vUv.x))
          : smoothstep(0.0, 0.08, vUv.x) * (1.0 - smoothstep(0.55, 1.0, vUv.x));

        // Gentle traveling photon pulse along the optical ray
        float packet = 0.86 + 0.14 * sin(vUv.x * 14.0 - uTime * 3.8);
        vec3 col = mix(uColor, vec3(0.98, 0.99, 1.0), core * 0.62) * packet * (1.0 + uSurge * 0.85 + uAudio * 0.28);
        float alpha = (core + halo) * along * uOpacity * uLayerAlpha;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.88));
      }
    `,
  });
}

/**
 * Razor-sharp optical light beam (Act 00 dispersion fan, Act 04 sundial spotlight, Act 06 attribution bars).
 */
export function createPrismBeamMaterial(colorHex: number, baseOpacity: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: new THREE.Color(colorHex) },
      uOpacity: { value: baseOpacity },
      uLayerAlpha: { value: 1.0 },
      uSurge: { value: 0 },
      uAudio: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColor;
      uniform float uOpacity;
      uniform float uLayerAlpha;
      uniform float uSurge;
      uniform float uAudio;
      varying vec2 vUv;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        float dy = abs(vUv.y - 0.5) * 2.0;
        float core = exp(-dy * dy * 20.0);
        float halo = pow(max(0.0, 1.0 - dy), 2.8) * 0.36;
        float along = smoothstep(0.0, 0.14, vUv.x) * (1.0 - smoothstep(0.76, 1.0, vUv.x));

        float pulse = 0.84 + 0.16 * sin(vUv.x * 16.0 - uTime * 4.8);
        vec3 col = mix(uColor, vec3(1.0, 0.99, 0.96), core * 0.58) * pulse * (1.0 + uSurge * 1.05 + uAudio * 0.32);
        float alpha = (core + halo) * along * uOpacity * uLayerAlpha * (1.0 + uSurge * 0.55);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.88));
      }
    `,
  });
}

/**
 * Act 02: Act-01-Unified Optical Silk-Glass Donut Sector Shader.
 * Mirrors FirstLightLiquidCanvas's exact optical grammar:
 * - Pure AdditiveBlending over deep obsidian space (zero muddy/powdery gray wash)
 * - Inner edge dissolves smoothly to 0 alpha into deep space (no closed wireframe box)
 * - Soft layered silk outer crest filament + gently phased inner silk echo + slow starlight shimmer
 * - Flat straight radial cut ends with angle-clipped outer mist (zero cross-gap color bleed)
 */
export function createAttributionArcMaterial(
  colorHex: number,
  dispersionHex: number,
  startAngle: number,
  arcSpan: number,
  innerR = 2.98,
  outerR = 3.34
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uColorA: { value: new THREE.Color(colorHex) },
      uColorB: { value: new THREE.Color(dispersionHex) },
      uRimColor: { value: new THREE.Color(0xf0f9ff) },
      uStartAngle: { value: startAngle },
      uArcSpan: { value: arcSpan },
      uInnerR: { value: innerR },
      uOuterR: { value: outerR },
      uFocus: { value: 1.0 },
      uActive: { value: 0.0 },
      uLayerAlpha: { value: 1.0 },
      uAudioBass: { value: 0.0 },
      uReveal: { value: 1.0 },
      uBurstGlow: { value: 0.0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vLocal;
      void main() {
        vLocal = position.xy;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform vec3 uRimColor;
      uniform float uStartAngle;
      uniform float uArcSpan;
      uniform float uInnerR;
      uniform float uOuterR;
      uniform float uFocus;
      uniform float uActive;
      uniform float uLayerAlpha;
      uniform float uAudioBass;
      uniform float uReveal;
      uniform float uBurstGlow;
      varying vec2 vLocal;

      void main() {
        if (uLayerAlpha <= 0.002 || uReveal <= 0.002 || uArcSpan <= 0.002) discard;

        vec2 p = vLocal;
        float r = length(p);
        // Generous discard bound well past the smooth-zero halo radius so no outer arc cutoff is ever visible
        if (r < uInnerR - 0.12 || r > uOuterR + 0.52) discard;

        float curSpan = max(0.0001, uArcSpan * uReveal);
        float halfSpan = curSpan * 0.5;
        float mid = uStartAngle + halfSpan;
        float ang = atan(p.y, p.x);
        float dAng = atan(sin(ang - mid), cos(ang - mid));
        float dEdge = (halfSpan - abs(dAng)) * r;

        // Branch-cut-free world-space pixel size on the flat XY plane
        float px = max(
          max(length(vec2(dFdx(p.x), dFdy(p.x))), length(vec2(dFdx(p.y), dFdy(p.y)))),
          0.004
        );

        // Straight radial cut mask applies ONLY to the silk ribbon body, never chopping outer atmospheric glow
        float maskAng = smoothstep(-px * 1.15, px * 1.15, dEdge);

        float bandW = max(0.001, uOuterR - uInnerR);
        float u = clamp((r - uInnerR) / bandW, 0.0, 1.0);
        float insideOut = smoothstep(-px * 1.1, px * 1.1, uOuterR - r);
        float insideBand = smoothstep(0.0, 0.06, u) * insideOut;

        // 1. Full 3-sheet silk-glass volume matching silk3 richness, with balanced short-arc gain
        float innerDissolve = smoothstep(0.0, 0.35, u) * pow(u, 0.78);
        float silkWaveA = 0.5 + 0.5 * sin(ang * 3.0 - uTime * 0.42 + uStartAngle);
        float silkWaveB = 0.5 + 0.5 * cos(ang * 5.0 + uTime * 0.28 - uStartAngle * 1.4);
        float centerLamp = 0.54 + 0.24 * cos(clamp(dAng / max(halfSpan, 0.18), -1.0, 1.0) * 1.5707963);
        float pool = mix(centerLamp, 0.54 + 0.32 * silkWaveA + 0.14 * silkWaveB, smoothstep(0.32, 1.4, uArcSpan));

        float midSheet = insideBand
          * smoothstep(0.18, 0.78, u)
          * exp(-max(0.0, uOuterR - r) / max(0.15, bandW * 0.48))
          * (0.16 + 0.14 * silkWaveB);
        float innerEcho = exp(-max(0.0, uInnerR - r) / 0.11)
          * smoothstep(uInnerR - 0.12, uInnerR + 0.08, r)
          * smoothstep(uOuterR, uInnerR + 0.08, r)
          * (0.062 + uActive * 0.02);
        float veil = insideBand * innerDissolve * (0.22 + 0.22 * pool) * (1.0 + uActive * 0.06) + midSheet + innerEcho;
        float outerLumen = insideBand
          * exp(-max(0.0, uOuterR - r) / max(0.095, bandW * 0.34))
          * (0.23 + uActive * 0.08);

        // 2. Three phased Act-01-style silk crest filaments (zero bright radial side walls)
        float crestW = max(px * 1.6, 0.016);
        float crestMain = exp(-pow((r - uOuterR) / crestW, 2.0)) * (0.76 + uActive * 0.18 + uBurstGlow * 0.22);

        float echoOffset = bandW * 0.17 + sin(ang * 4.5 - uTime * 0.36 + uStartAngle) * 0.014;
        float echoR = uOuterR - echoOffset;
        float crestEcho = insideBand * exp(-pow((r - echoR) / max(px * 1.8, 0.02), 2.0)) * (0.28 + uActive * 0.09);

        float deepEchoR = uOuterR - bandW * 0.36 + cos(ang * 3.0 + uTime * 0.24 - uStartAngle) * 0.018;
        float crestDeep = insideBand * exp(-pow((r - deepEchoR) / max(px * 2.1, 0.024), 2.0)) * (0.14 + uActive * 0.06);

        // Slow 6.5s travelling starlight shimmer gliding along the outer silk ridge (matches Act 01 pulseU)
        float pulseAng = mod(-uTime * 0.96, 6.2831853);
        float dPulse = abs(atan(sin(ang - pulseAng), cos(ang - pulseAng)));
        float crestShimmer = exp(-pow(dPulse / 0.26, 2.0)) * crestMain * (0.54 + uActive * 0.18);

        // Leading unfurl spark while Act 01->02 ring sweeps in
        float leadDist = max(0.0, (halfSpan - dAng) * r);
        float leadSpark = insideBand
          * exp(-pow(leadDist / max(0.12, px * 14.0), 2.0))
          * smoothstep(1.0, 0.93, uReveal)
          * 0.68;

        // 3. True Euclidean outer-crest optical aura — guaranteed 0 before outer ticks, ZERO straight-cut lampshade
        float clampedDAng = clamp(dAng, -halfSpan, halfSpan);
        float nearestAng = mid + clampedDAng;
        vec2 nearestOuterPt = vec2(cos(nearestAng), sin(nearestAng)) * uOuterR;
        float distToCrest = length(p - nearestOuterPt);
        float outsideOnly = smoothstep(uOuterR - 0.015, uOuterR + 0.025, r);
        float softCrestMist = exp(-distToCrest * distToCrest / 0.0095)
          * smoothstep(0.24, 0.0, distToCrest)
          * outsideOnly
          * (0.18 + uActive * 0.1);

        // Act-01 peak-style soft circular nebula centered gently on the focused arc's outer midpoint
        vec2 peakPt = vec2(cos(mid), sin(mid)) * (uOuterR + 0.015);
        float peakDist = length(p - peakPt);
        float peakNebula = uActive
          * exp(-peakDist * peakDist / 0.042)
          * smoothstep(0.36, 0.02, peakDist)
          * smoothstep(uOuterR - 0.04, uOuterR + 0.04, r)
          * 0.22;

        // Clean Act-01 optical color ramp: obsidian -> saturated CPAMP Prism hue -> crisp icy-white ridge hairline
        vec3 pureHue = mix(uColorA, uColorB, clamp(0.28 + u * 0.48 + pool * 0.18, 0.0, 1.0));
        vec3 crestTint = mix(uColorB, uRimColor, 0.42 + uActive * 0.08);

        vec3 bodyCol = pureHue * (veil + outerLumen + uAudioBass * 0.05 * insideBand * innerDissolve);
        bodyCol += crestTint * crestMain * 0.82;
        bodyCol += mix(uColorA, uColorB, 0.72) * crestEcho * 0.72;
        bodyCol += mix(uColorA, uColorB, 0.45) * crestDeep * 0.62;
        bodyCol += mix(uColorB, uRimColor, 0.78) * crestShimmer;
        bodyCol += uRimColor * leadSpark;

        vec3 haloCol = mix(uColorA, uColorB, 0.65) * (softCrestMist + peakNebula);

        float focusScale = clamp(uFocus, 0.24, 1.06);
        vec3 col = (bodyCol * maskAng + haloCol) * focusScale * uLayerAlpha;

        // Highlight shoulder keeps short active amber/cyan/violet slices saturated without dimming total volume
        col = col / (1.0 + max(col.r, max(col.g, col.b)) * (0.22 + uActive * 0.08));

        float energy = max(col.r, max(col.g, col.b));
        if (energy <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(energy * 1.12, 0.0, 0.92));
      }
    `,
  });
}

/**
 * Act 02: Free-floating optical stardust particle shader echoing Act 01's living mountain stardust.
 * Each particle carries its own CPAMP segment color, size, and live per-frame alpha.
 */
export function createRingStardustMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uLayerAlpha: { value: 1.0 },
      uPixelRatio: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      attribute vec3 aColor;
      attribute float aSize;
      attribute float aAlpha;
      uniform float uPixelRatio;
      varying vec3 vColor;
      varying float vAlpha;

      void main() {
        vColor = aColor;
        vAlpha = aAlpha;
        vec4 mvPos = modelViewMatrix * vec4(position, 1.0);
        float distScale = 12.2 / max(2.0, -mvPos.z);
        gl_PointSize = clamp(aSize * distScale * uPixelRatio, 1.4, 11.0);
        gl_Position = projectionMatrix * mvPos;
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uLayerAlpha;
      varying vec3 vColor;
      varying float vAlpha;

      void main() {
        float a = vAlpha * uLayerAlpha;
        if (a <= 0.002) discard;
        vec2 p = gl_PointCoord * 2.0 - 1.0;
        float r2 = dot(p, p);
        if (r2 > 1.0) discard;

        // Act-01 style pinpoint star core + delicate optical halo
        float core = exp(-r2 * 7.2);
        float halo = exp(-r2 * 2.4) * 0.42;
        vec3 col = mix(vColor, vec3(0.96, 0.99, 1.0), core * 0.58) * (core + halo);
        float outA = clamp((core + halo) * a, 0.0, 0.95);
        if (outA <= 0.002) discard;
        gl_FragColor = vec4(col * a, outA);
      }
    `,
  });
}

/**
 * Optical Light-Needle Shader for Act 01 (Real Annual Calendar Days) & Act 04 (Real 24h Peak-Day Clock).
 * Supports chronological reveal (uReveal), selected-hour lock highlight (uSelected), and smooth uLayerAlpha.
 */
export function createLightNeedleMaterial(colorHex: number, isPeak: boolean): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uIsPeak: { value: isPeak ? 1.0 : 0.0 },
      uSelected: { value: 0.0 },
      uAudioBass: { value: 0.0 },
      uLayerAlpha: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      varying float vLocalY;
      void main() {
        vLocalY = position.y + 0.5;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uIsPeak;
      uniform float uSelected;
      uniform float uAudioBass;
      uniform float uLayerAlpha;
      varying float vLocalY;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        float rootFade = smoothstep(0.0, 0.22, vLocalY);
        float tipHot = smoothstep(0.76, 1.0, vLocalY);
        vec3 base = mix(uColor, vec3(0.985, 0.749, 0.141), uSelected * 0.65);
        vec3 col = mix(base, vec3(1.0, 0.99, 0.95), tipHot * (0.45 + uIsPeak * 0.35 + uSelected * 0.4));
        col *= (0.76 + uIsPeak * 0.35 + uSelected * 0.65 + uAudioBass * 0.22);
        float alpha = rootFade * (0.36 + 0.64 * pow(vLocalY, 1.15)) * uLayerAlpha;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.95));
      }
    `,
  });
}

/**
 * Quiet obsidian cosmic mirror horizon plane with concentric transition pulse rings.
 */
export function createCosmicHorizonMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uAccent: { value: new THREE.Color(0x60a5fa) },
      uAudioBass: { value: 0 },
      uWaveRadius: { value: 0 },
      uWaveStrength: { value: 0 },
      uOpacity: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      varying vec3 vWorldPos;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uAccent;
      uniform float uAudioBass;
      uniform float uWaveRadius;
      uniform float uWaveStrength;
      uniform float uOpacity;

      varying vec3 vWorldPos;

      void main() {
        if (uOpacity <= 0.002) discard;
        float dist = length(vWorldPos.xz);
        float radialFade = 1.0 - smoothstep(3.0, 26.0, dist);
        if (radialFade <= 0.002) discard;

        float pool = exp(-dist * dist * 0.024) * (0.1 + uAudioBass * 0.06);
        float pulseDist = abs(dist - uWaveRadius);
        float pulseRing = exp(-pulseDist * pulseDist * 0.65) * uWaveStrength;
        float secondaryRing = exp(-pow(dist - (uWaveRadius - 1.15), 2.0) * 1.1) * uWaveStrength * 0.35;
        float horizonHalo = exp(-pow(dist - 9.8, 2.0) * 3.5) * 0.055 * (0.8 + 0.2 * sin(uTime * 1.1));

        vec3 col = uAccent * (pool + horizonHalo);
        col += mix(uAccent, vec3(0.96, 0.98, 1.0), 0.55) * (pulseRing * 0.92 + secondaryRing * 0.65);

        float alpha = radialFade * (pool * 0.72 + horizonHalo + pulseRing * 0.65 + secondaryRing * 0.35) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.85));
      }
    `,
  });
}

/**
 * Curved 3D silk-glass comet filament shader for Act 05 concurrency peak.
 * Obsidian silk craft: crisp incandescent inner core, delicate model/amber sheath,
 * smooth sanctuary fade near the center numeral, and uFocus hover isolation.
 */
export function createCometRibbonMaterial(
  color: THREE.Color,
  activeAtPeak: boolean,
  seed: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    side: THREE.DoubleSide,
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: color.clone() },
      uHotColor: { value: new THREE.Color(activeAtPeak ? 0x7dd3fc : 0x60a5fa) },
      uBloom: { value: 0 },
      uAudio: { value: 0 },
      uActive: { value: activeAtPeak ? 1.0 : 0.0 },
      uFocus: { value: 1.0 },
      uSeed: { value: seed },
      uProgress: { value: 1.0 },
      uLayerAlpha: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      varying vec3 vNormalW;
      varying vec3 vWorldPos;
      void main() {
        vUv = uv;
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        vNormalW = normalize(mat3(modelMatrix) * normal);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColor;
      uniform vec3 uHotColor;
      uniform float uBloom;
      uniform float uAudio;
      uniform float uActive;
      uniform float uFocus;
      uniform float uSeed;
      uniform float uProgress;
      uniform float uLayerAlpha;

      varying vec2 vUv;
      varying vec3 vNormalW;
      varying vec3 vWorldPos;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        float t = vUv.x;
        float headPos = clamp(uProgress, 0.04, 1.0);
        if (t > headPos) discard;

        float normT = t / headPos;
        float rootFade = smoothstep(0.0, 0.22, normT);
        // Taper smoothly to zero at tip so no tube cross-section edge ever shows
        float tipTaper = 1.0 - smoothstep(0.84, 1.0, normT);
        float headGlow = smoothstep(0.68, 0.94, normT) * tipTaper;

        // Travelling luminous silk packets flowing outward along the filament
        float waveA = sin(normT * 22.0 - uTime * (4.4 + uActive * 2.2) + uSeed * 15.0) * 0.5 + 0.5;
        float waveB = sin(normT * 9.0 - uTime * 2.1 + uSeed * 7.0) * 0.5 + 0.5;
        float silkFlow = 0.58 + 0.28 * pow(waveA, 2.4) + 0.14 * waveB;

        vec3 viewDir = normalize(cameraPosition - vWorldPos);
        float ndotv = clamp(abs(dot(normalize(vNormalW), viewDir)), 0.0, 1.0);
        float innerThread = pow(ndotv, 1.85);
        float silkSheath = pow(ndotv, 0.68);

        // Preserve saturated CPAMP theme blue instead of washing out into pure white
        vec3 baseTint = uColor * (0.82 + 0.34 * silkFlow);
        vec3 col = mix(baseTint, uHotColor, clamp(innerThread * 0.38 + headGlow * (0.34 + uActive * 0.14), 0.0, 0.58));
        col *= (0.70 + uBloom * 0.20 + uAudio * 0.26) * mix(0.45, 1.18, clamp(uFocus, 0.0, 1.35) / 1.35);

        float bodyEnv = (0.28 + 0.72 * pow(normT, 0.72)) * (0.38 * silkSheath + 0.62 * innerThread);
        float alpha = rootFade * tipTaper * bodyEnv * mix(0.24, 0.80, uActive) * clamp(uFocus, 0.16, 1.35) * uLayerAlpha;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.88));
      }
    `,
  });
}

/**
 * Inward-converging 3D warp silk streak shader for Act 05 pre-drop buildup.
 * Produces crisp golden & ice-white light filaments rushing from the outer cosmos into the singularity.
 */
export function createWarpConvergeMaterial(colorHex: number, seed: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    side: THREE.DoubleSide,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uTime: { value: 0 },
      uSeed: { value: seed },
      uOpacity: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      varying vec3 vNormalW;
      varying vec3 vWorldPos;
      void main() {
        vUv = uv;
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        vNormalW = normalize(mat3(modelMatrix) * normal);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uTime;
      uniform float uSeed;
      uniform float uOpacity;
      varying vec2 vUv;
      varying vec3 vNormalW;
      varying vec3 vWorldPos;

      void main() {
        if (uOpacity <= 0.002) discard;
        // vUv.x = 0 at outer cosmos, 1 near center singularity
        float head = fract(uTime * (0.95 + uSeed * 0.55) + uSeed * 3.7);
        float distBehind = head - vUv.x;
        float tailLen = 0.36 + uSeed * 0.18;
        float streak = smoothstep(tailLen, 0.0, distBehind) * step(0.0, distBehind);
        float tip = smoothstep(0.07, 0.0, distBehind) * step(0.0, distBehind);
        // Let streaks stream cleanly into the singularity core before fading at the exact heart
        float centerFade = 1.0 - smoothstep(0.955, 1.0, vUv.x);
        float outerFade = smoothstep(0.0, 0.10, vUv.x);

        vec3 viewDir = normalize(cameraPosition - vWorldPos);
        float core = pow(clamp(abs(dot(normalize(vNormalW), viewDir)), 0.0, 1.0), 1.2);
        // Keep converging & ejecta streaks rich CPAMP theme blue (luminous cyan-sky tip, never washed white)
        vec3 col = mix(uColor, vec3(0.49, 0.83, 0.99), clamp(tip * 0.58 + core * 0.24, 0.0, 0.64));
        float alpha = (streak * 0.84 + tip * 0.56) * (0.38 + 0.62 * core) * centerFade * outerFade * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.85));
      }
    `,
  });
}

/**
 * Restrained jewel-like Fresnel star core for Act 05 (leaves crisp contrast for centered numeral).
 */
export function createSupernovaCoreMaterial(bloomColorHex = 0xfbbf24): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uBloom: { value: 0 },
      uAudio: { value: 0 },
      uLayerAlpha: { value: 1.0 },
      uInnerColor: { value: new THREE.Color(0xf0f9ff) },
      uOuterColor: { value: new THREE.Color(0x2563eb) },
      uGoldColor: { value: new THREE.Color(bloomColorHex) },
    },
    vertexShader: /* glsl */ `
      varying vec3 vNormalW;
      varying vec3 vWorldPos;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        vNormalW = normalize(mat3(modelMatrix) * normal);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform float uBloom;
      uniform float uAudio;
      uniform float uLayerAlpha;
      uniform vec3 uInnerColor;
      uniform vec3 uOuterColor;
      uniform vec3 uGoldColor;

      varying vec3 vNormalW;
      varying vec3 vWorldPos;

      void main() {
        if (uLayerAlpha <= 0.002) discard;
        vec3 viewDir = normalize(cameraPosition - vWorldPos);
        float ndotv = clamp(abs(dot(normalize(vNormalW), viewDir)), 0.0, 1.0);
        float core = pow(ndotv, 2.2);
        float corona = pow(1.0 - ndotv, 2.6);
        float shimmer = 0.90 + 0.10 * sin(uTime * 6.0 + ndotv * 7.0);
        vec3 haloTint = mix(uOuterColor, uGoldColor, uBloom);
        vec3 col = mix(haloTint, uInnerColor, core * 0.72) * shimmer * (0.58 + uAudio * 0.32);
        float alpha = clamp((core * 0.42 + corona * 0.28) * (0.34 + 0.36 * uBloom) * uLayerAlpha, 0.0, 0.46);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Crisp 4-point optical anamorphic star-flare flashed at the exact Act 05 singularity drop.
 * Replaces flat concentric rings with pure obsidian-cosmos camera lens glint that dissolves cleanly.
 */
export function createSingularityFlashMaterial(colorHex = 0x38bdf8): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uOpacity: { value: 0 },
      uSpread: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uOpacity;
      uniform float uSpread;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        float edge = 1.0 - smoothstep(0.72, 1.0, r);
        if (edge <= 0.001) discard;

        // Cinema-grade wide anamorphic blue flare + crisp cross-rays + intense white-sapphire core ignition
        float hRay = exp(-abs(p.y) * (24.0 + uSpread * 22.0)) * exp(-abs(p.x) * (1.15 + uSpread * 1.1));
        float vRay = exp(-abs(p.x) * (36.0 + uSpread * 26.0)) * exp(-abs(p.y) * (2.6 + uSpread * 1.7));
        float diagA = exp(-abs(p.x + p.y) * 24.0) * exp(-r * 3.4) * 0.48;
        float diagB = exp(-abs(p.x - p.y) * 24.0) * exp(-r * 3.4) * 0.48;
        float corePin = exp(-r * r * (13.0 + uSpread * 12.0));
        float softHalo = exp(-r * (3.6 + uSpread * 2.0)) * 0.42;

        float intensity = (hRay * 1.15 + vRay * 0.65 + diagA + diagB + corePin * 1.2 + softHalo) * edge;
        vec3 col = mix(uColor, vec3(0.92, 0.98, 1.0), clamp(corePin * 0.85 + hRay * 0.48, 0.0, 0.95));
        float alpha = clamp(intensity * uOpacity, 0.0, 0.98);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * 3D-tilted ultra-fine silk equatorial shockwave shader for Act 05 climax drop.
 * Expands in true 3D orbital planes (not flat camera-facing bullseyes) with gossamer
 * filament shimmer and clean radial falloff for visceral full-screen impact.
 */
export function create3DSilkWaveMaterial(colorHex: number, seed: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uOpacity: { value: 0 },
      uTime: { value: 0 },
      uSeed: { value: seed },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uOpacity;
      uniform float uTime;
      uniform float uSeed;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        if (r > 0.99 || r < 0.42) discard;

        float angle = atan(p.y, p.x);
        float aa = max(fwidth(r), 0.003);

        // High-energy razor-fine silk crest + twin inner harmonic threads + crisp luminous wake
        float crest = smoothstep(0.014 + aa, 0.0, abs(r - 0.91));
        float echo = smoothstep(0.008 + aa, 0.0, abs(r - 0.855)) * 0.56;
        float echo2 = smoothstep(0.006 + aa, 0.0, abs(r - 0.815)) * 0.24;
        float veil = exp(-pow((r - 0.885) * 15.0, 2.0)) * smoothstep(0.935, 0.875, r) * 0.34;

        // Organic silk sheen variation around the 3D ellipse so it reads like woven light
        float sheen = 0.64 + 0.36 * pow(0.5 + 0.5 * sin(angle * 3.0 + uSeed * 6.28 + uTime * 2.8), 1.5);
        float sparkle = pow(0.5 + 0.5 * sin(angle * 23.0 - uTime * 6.0 + uSeed * 11.0), 5.0) * 0.45;

        float raw = (crest * (1.15 + sparkle) + echo + echo2 + veil) * sheen;
        vec3 col = mix(uColor, vec3(0.90, 0.97, 1.0), clamp(crest * 0.68 + sparkle * 0.55, 0.0, 0.88));
        float alpha = clamp(raw * uOpacity, 0.0, 0.92);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Iridescent silk-edge gravitational shockwave ring fired on Act 05 climax drop.
 */
export function createShockwaveRingMaterial(colorHex: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uOpacity: { value: 0 },
      uTime: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uOpacity;
      uniform float uTime;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        float aa = max(fwidth(r), 0.004);
        float fineEdge = smoothstep(0.014 + aa, 0.0, abs(r - 0.90)) * 0.78;
        float innerSilk = smoothstep(0.012 + aa, 0.0, abs(r - 0.855)) * 0.28;
        float nebulaWake = exp(-pow((r - 0.83) * 13.0, 2.0)) * smoothstep(0.94, 0.86, r) * 0.38;
        float angle = atan(p.y, p.x);
        float shimmer = 0.88 + 0.12 * sin(angle * 5.0 + uTime * 3.0);
        vec3 col = mix(uColor, vec3(0.96, 0.98, 1.0), fineEdge * 0.55) * shimmer;
        float alpha = (fineEdge + innerSilk + nebulaWake) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.82));
      }
    `,
  });
}

/**
 * Crisp 4-point diamond micro-star spark shader for comet tips.
 */
export function createSoftSparkMaterial(
  colorHex: number,
  pointSize: number,
  baseOpacity: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uSize: { value: pointSize },
      uOpacity: { value: baseOpacity },
      uPulse: { value: 0 },
    },
    vertexShader: /* glsl */ `
      attribute float aScale;
      uniform float uSize;
      uniform float uPulse;
      varying float vScale;

      void main() {
        vScale = aScale;
        vec4 mvPos = modelViewMatrix * vec4(position, 1.0);
        float distScale = 210.0 / max(1.0, -mvPos.z);
        gl_PointSize = clamp(uSize * aScale * (1.0 + uPulse * 0.36) * distScale, 2.0, 26.0);
        gl_Position = projectionMatrix * mvPos;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColor;
      uniform float uOpacity;
      varying float vScale;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 c = gl_PointCoord - 0.5;
        float d = length(c) * 2.0;
        if (d > 1.0) discard;
        float core = exp(-d * d * 18.0);
        float crossX = exp(-abs(c.y) * 26.0) * exp(-abs(c.x) * 6.5) * 0.52;
        float crossY = exp(-abs(c.x) * 26.0) * exp(-abs(c.y) * 6.5) * 0.52;
        float halo = pow(1.0 - d, 3.0) * 0.34;
        float star = core + crossX + crossY + halo;
        vec3 col = mix(uColor, vec3(1.0, 0.99, 0.95), clamp(core * 0.85 + (crossX + crossY) * 0.45, 0.0, 1.0));
        float alpha = star * uOpacity * clamp(0.65 + vScale * 0.35, 0.4, 1.15);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 1.0));
      }
    `,
  });
}

/**
 * Continuous 2200-star CPAMP 6-color jewel starfield with smooth warp-drift pulse
 * during act transitions.
 */
export function createWarpStarfieldMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uWarp: { value: 0 },
      uAudioHigh: { value: 0 },
      uOpacity: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      attribute vec3 aColor;
      attribute float aScale;
      attribute float aPhase;

      uniform float uTime;
      uniform float uWarp;
      uniform float uAudioHigh;

      varying vec3 vColor;
      varying float vTwinkle;

      void main() {
        vColor = aColor;
        vTwinkle = 0.55 + 0.45 * sin(uTime * 1.3 + aPhase) + uAudioHigh * 0.24;
        vec3 pos = position;
        pos.z = mod(pos.z + uWarp * 16.0 + 30.0, 60.0) - 30.0;
        vec4 mvPos = modelViewMatrix * vec4(pos, 1.0);
        float distScale = 185.0 / max(2.0, -mvPos.z);
        gl_PointSize = clamp((0.11 + aScale * 0.14) * (1.0 + uWarp * 0.85) * distScale, 1.3, 10.0);
        gl_Position = projectionMatrix * mvPos;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uWarp;
      uniform float uOpacity;
      varying vec3 vColor;
      varying float vTwinkle;

      void main() {
        vec2 c = gl_PointCoord - 0.5;
        float d = length(c) * 2.0;
        if (d > 1.0) discard;
        float core = exp(-d * d * 8.0);
        float halo = pow(1.0 - d, 2.5) * 0.42;
        vec3 col = mix(vColor, vec3(1.0, 0.99, 0.98), core * 0.52);
        float alpha = (core + halo) * vTwinkle * (0.58 + uWarp * 0.28) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, clamp(alpha, 0.0, 0.92));
      }
    `,
  });
}

/**
 * Volumetric Dark Theater Spotlight & Atmospheric Stage Wash shader.
 * Renders zero-banding theatrical overhead light cones & soft haze behind the
 * live typographic/data cast in Direction A (00, 02, 04, 05).
 */
export function createTheaterWashMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    depthTest: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uOpacity: { value: 0 },
      uColorA: { value: new THREE.Color(0x60a5fa) },
      uColorB: { value: new THREE.Color(0x22d3ee) },
      uSpotX: { value: 0.5 },
      uSpotY: { value: 0.5 },
      uConeMode: { value: 0.0 }, // 0=wide wash (02), 1=overhead follow-spot cone (04), 2=horizontal ensemble bar (05), 3=sculpted proscenium cone + burst (00)
      uBurst: { value: 0.0 },
      uAudio: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = vec4(position.xy * 2.0, 0.0, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform float uOpacity;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform float uSpotX;
      uniform float uSpotY;
      uniform float uConeMode;
      uniform float uBurst;
      uniform float uAudio;
      varying vec2 vUv;

      float hash21(vec2 p) {
        p = fract(p * vec2(123.34, 456.21));
        p += dot(p, p + 45.32);
        return fract(p.x * p.y);
      }

      void main() {
        if (uOpacity <= 0.002) discard;

        vec2 p = vUv;
        float breathe = 1.0 + sin(uTime * 0.65) * 0.06 + uAudio * 0.22;

        // Mode 0: Wide architectural theater haze (Act 00 cast glow / Act 02 context wash)
        vec2 dA = vec2((p.x - uSpotX) * 1.15, (p.y - uSpotY) * 1.55);
        float poolA = exp(-dot(dA, dA) * 3.8);
        vec2 dB = vec2((p.x - (1.0 - uSpotX * 0.45)) * 1.35, (p.y - (0.34 + sin(uTime * 0.22) * 0.05)) * 1.8);
        float poolB = exp(-dot(dB, dB) * 5.2);
        // Subtle overhead theatrical beam curtains
        float curtain = exp(-pow((p.x - (0.5 + sin(uTime * 0.18) * 0.16)) * 2.6, 2.0))
          * smoothstep(0.08, 0.96, p.y) * 0.42;
        vec3 mode0Col = uColorA * (poolA * 0.22 + curtain * 0.18) + uColorB * (poolB * 0.14);

        // Mode 1: Sculpted obsidian overhead Amber spotlight shaft tracking active hour (Act 04)
        float downDist = clamp(1.02 - p.y, 0.0, 1.0);
        float coneHalfWidth = 0.014 + downDist * 0.105;
        float dxCone = abs(p.x - uSpotX);
        float coneBeam = exp(-pow(dxCone / max(0.014, coneHalfWidth), 2.0) * 2.1)
          * smoothstep(0.16, 0.62, p.y)
          * (1.0 - smoothstep(0.9, 1.0, p.y) * 0.45);
        float floorGlow = exp(-pow((p.x - uSpotX) * 5.4, 2.0))
          * exp(-pow((p.y - 0.42) * 6.0, 2.0)) * 0.64;
        vec3 mode1Col = uColorA * (coneBeam * 0.11 + floorGlow * 0.12)
          + uColorB * exp(-pow((p.y - 0.44) * 5.2, 2.0)) * 0.018;

        // Mode 2: Crisp obsidian stage horizon + razor vertical conductor shaft at peak (Act 05)
        float band = exp(-pow((p.y - 0.48) * 4.6, 2.0)) * (0.35 + 0.65 * exp(-pow((p.x - uSpotX) * 3.0, 2.0)));
        float conductor = exp(-pow((p.x - uSpotX) * 14.0, 2.0)) * smoothstep(0.18, 0.84, p.y) * 0.42;
        vec3 mode2Col = uColorA * (band * 0.055) + uColorB * (conductor * 0.16);

        // Mode 3: CPAMP wide soft obsidian dome wash + radial nebula + sapphire-cyan scatter ring (Act 00)
        float down3 = clamp(1.06 - p.y, 0.0, 1.0);
        float canopyHalf = mix(0.17 + down3 * 0.30, 0.22 + down3 * 0.38, uBurst);
        float dx3 = abs(p.x - uSpotX);
        // Soft overhead proscenium dome (fades gently before cutting through the lower half)
        float topDome = exp(-pow(dx3 / max(0.10, canopyHalf * 0.92), 2.0) * 1.45)
          * smoothstep(0.28, 0.95, p.y)
          * (1.0 - smoothstep(0.96, 1.0, p.y) * 0.22);
        float wideWash = exp(-pow(dx3 / max(0.16, canopyHalf * 1.45), 2.0) * 1.35)
          * smoothstep(0.14, 0.86, p.y);
        // Quiet atmospheric radial halo behind the center sanctuary
        vec2 auraDelta = vec2((p.x - 0.5) * 1.18, (p.y - 0.52) * 1.42);
        float centerAura = exp(-dot(auraDelta, auraDelta) * 3.4);
        // Subtle expanding CPAMP sapphire-cyan ring glow on click (never blows out bloom)
        vec2 cDelta = vec2((p.x - 0.5) * 1.55, (p.y - 0.5) * 1.1);
        float rDist = length(cDelta);
        float burstRing = exp(-pow((rDist - (0.12 + uBurst * 0.56)) * 13.0, 2.0)) * uBurst * (1.0 - uBurst * 0.52);
        float coneDim = 1.0 - uBurst * 0.36;
        vec3 mode3Col = uColorA * (topDome * 0.044 * coneDim + burstRing * 0.18)
          + uColorB * (wideWash * 0.018 * coneDim + burstRing * 0.22);

        float w1 = clamp(1.0 - abs(uConeMode - 1.0), 0.0, 1.0);
        float w2 = clamp(1.0 - abs(uConeMode - 2.0), 0.0, 1.0);
        float w3 = clamp(1.0 - abs(uConeMode - 3.0), 0.0, 1.0);
        float w0 = clamp(1.0 - w1 - w2 - w3, 0.0, 1.0);

        vec3 col = (mode0Col * w0 + mode1Col * w1 + mode2Col * w2 + mode3Col * w3) * breathe;
        // Subtle film dither prevents 8-bit gradient banding on dark monitors
        float dither = (hash21(gl_FragCoord.xy + fract(uTime)) - 0.5) * (1.2 / 255.0);
        col = max(vec3(0.0), col + dither);
        float alpha = clamp(uOpacity, 0.0, 1.0);
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}

/**
 * Act 01 -> Act 02 Continuity Singularity Core Shader.
 * Renders the migrating First-Light star point with a sharp diamond-cross
 * anamorphic diffraction flare as it spirals into center, compresses, and detonates.
 */
export function createSingularityCoreMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    depthTest: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uOpacity: { value: 0 },
      uCharge: { value: 0 }, // 0 = traveling comet, 1 = compressed singularity peak
      uColorA: { value: new THREE.Color(0x93c5fd) },
      uColorB: { value: new THREE.Color(0xfbbf24) },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uTime;
      uniform float uOpacity;
      uniform float uCharge;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        if (r > 1.0) discard;

        // Jewel-sharp pinpoint core + velvety optical corona
        float core = exp(-r * r * mix(28.0, 16.0, uCharge));
        float halo = exp(-r * 5.2) * (0.36 + uCharge * 0.34);

        // Crisp 4-point diamond diffraction cross rotating gently during compression
        float ang = uTime * (1.0 + uCharge * 3.2);
        float c = cos(ang);
        float s = sin(ang);
        vec2 rp = vec2(p.x * c - p.y * s, p.x * s + p.y * c);
        float spikeH = exp(-abs(rp.y) * 34.0) * exp(-abs(rp.x) * (4.8 - uCharge * 1.8));
        float spikeV = exp(-abs(rp.x) * 34.0) * exp(-abs(rp.y) * (4.8 - uCharge * 1.8));
        float crossFlare = (spikeH + spikeV) * (0.34 + uCharge * 0.48);

        // Wide horizontal cinema anamorphic lens blade during singularity peak
        float anamorphic = exp(-abs(p.y) * 54.0) * exp(-abs(p.x) * 1.55) * smoothstep(0.25, 0.95, uCharge) * 0.68;

        vec3 tint = mix(uColorB, uColorA, 0.45 + 0.55 * smoothstep(0.0, 0.7, uCharge));
        vec3 col = mix(tint, vec3(0.95, 0.98, 1.0), clamp(core * 0.72 + crossFlare * 0.4 + anamorphic * 0.5, 0.0, 0.92));
        float edgeMask = 1.0 - smoothstep(0.84, 1.0, r);
        float alpha = clamp((core * 0.92 + halo + crossFlare) * edgeMask + anamorphic * (1.0 - smoothstep(0.88, 1.0, abs(p.x))), 0.0, 0.92) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Act 04 (Scheme 1): 3D Silk Horizon Optical Axis Shader.
 * Pure AdditiveBlending baseline beneath the 24 vertical luminous spires:
 * razor-fine silk horizon filament, 24 graduated optical ticks, sweeping active-hour
 * spotlight pool, obsidian mirror sheen below the line, and click shockwave ripple.
 */
export function createHorizonAxisMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uOpacity: { value: 0 },
      uActiveU: { value: 0.5 }, // normalized [0..1] x position of active hour along the 24 spires
      uPeakU: { value: 0.5 },   // normalized [0..1] x position of peak hour
      uHoverActive: { value: 0 },
      uPulseWave: { value: 0 },
      uAudioBass: { value: 0 },
      uColorBlue: { value: new THREE.Color(0x60a5fa) },
      uColorCyan: { value: new THREE.Color(0x22d3ee) },
      uColorAmber: { value: new THREE.Color(0xfbbf24) },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uTime;
      uniform float uOpacity;
      uniform float uActiveU;
      uniform float uPeakU;
      uniform float uHoverActive;
      uniform float uPulseWave;
      uniform float uAudioBass;
      uniform vec3 uColorBlue;
      uniform vec3 uColorCyan;
      uniform vec3 uColorAmber;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        // Horizontal span maps [0.06, 0.94] -> hour 0..23
        float u = vUv.x;
        float y = (vUv.y - 0.5) * 2.0; // -1 below horizon, 0 on horizon line, +1 above

        float edgeX = smoothstep(0.0, 0.055, u) * (1.0 - smoothstep(0.945, 1.0, u));
        float edgeY = 1.0 - smoothstep(0.76, 1.0, abs(y));

        // 1. Primary silk horizon baseline at y = 0
        float flow = 0.86 + 0.14 * sin(u * 14.0 - uTime * 1.4);
        float coreLine = exp(-pow(y / 0.026, 2.0)) * 0.72 * flow;
        float softHalo = exp(-pow(y / 0.15, 2.0)) * 0.16;
        // Subtle dark-glass reflection mist below horizon (y < 0)
        float mirrorFloor = smoothstep(0.04, -0.06, y) * exp(-abs(y) * 2.8) * 0.09;

        // 2. 24 precision optical ticks along [0.06, 0.94]
        float normU = (u - 0.06) / 0.88;
        float inSpan = step(0.0, normU) * step(normU, 1.0);
        float hourCoord = normU * 23.0;
        float tickDist = abs(fract(hourCoord + 0.5) - 0.5);
        float tickMask = smoothstep(0.09, 0.02, tickDist) * inSpan;
        float tickY = smoothstep(-0.22, -0.05, y) * (1.0 - smoothstep(0.02, 0.09, y));
        float minorTick = tickMask * tickY * 0.36;

        // 3. Sweeping active-hour luminous spotlight on the horizon
        float activeU = 0.06 + uActiveU * 0.88;
        float dAct = abs(u - activeU);
        float activePool = exp(-pow(dAct / 0.072, 2.0)) * exp(-pow(y / 0.14, 2.0)) * (0.48 + uHoverActive * 0.32);
        float activeNode = exp(-pow(dAct / 0.014, 2.0)) * exp(-pow(y / 0.055, 2.0)) * 0.96;

        // 4. Permanent quiet amber anchor at peak hour
        float peakU = 0.06 + uPeakU * 0.88;
        float peakMark = exp(-pow(abs(u - peakU) / 0.022, 2.0)) * exp(-pow(y / 0.09, 2.0)) * 0.44;

        // 5. Outward horizontal sonic shockwave along horizon when locking an hour
        float pulseWave = 0.0;
        if (uPulseWave > 0.001 && uPulseWave < 0.999) {
          float waveDist = abs(dAct - uPulseWave * 0.52);
          float fade = sin(uPulseWave * 3.1415926) * (1.0 - uPulseWave * 0.35);
          pulseWave = exp(-pow(waveDist / 0.024, 2.0)) * exp(-pow(y / 0.09, 2.0)) * fade * 0.78;
        }

        vec3 baseTint = mix(uColorBlue, uColorCyan, 0.42 + 0.25 * u);
        vec3 col = baseTint * (coreLine * 0.78 + softHalo + mirrorFloor + minorTick);
        col += mix(uColorCyan, vec3(0.96, 0.98, 1.0), 0.6) * (coreLine * 0.26);
        col += mix(uColorAmber, vec3(1.0, 0.96, 0.86), 0.36) * (activePool + activeNode + peakMark + pulseWave);

        float alpha = clamp(
          (coreLine + softHalo + mirrorFloor + minorTick + activePool + activeNode + peakMark + pulseWave)
          * edgeX * edgeY * (1.0 + uAudioBass * 0.14),
          0.0,
          0.95
        ) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Act 04 (Scheme 1): 3D Vertical Silk-Glass Luminous Spire Shader.
 * Each of the 24 hours rises vertically from the silk horizon as a tapered
 * laser-fine filament terminating in a star-core orb (+ diamond flare when active),
 * with an optional soft obsidian mirror reflection below the horizon (uReflection = 1).
 */
export function createSundialNeedleMaterial(colorHex: number, accentHex: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uTime: { value: 0 },
      uOpacity: { value: 0 },
      uActive: { value: 0 },     // 1 when hovered or locked selected hour
      uPeak: { value: 0 },       // 1 when this hour is the day's peak hour
      uIntensity: { value: 0.5 }, // normalized 0..1 volume for this hour
      uFocus: { value: 1 },      // dimming factor for non-active spires
      uPulseWave: { value: 0 },
      uReflection: { value: 0 }, // 1 for soft inverted obsidian mirror reflection below horizon
      uColorA: { value: new THREE.Color(colorHex) },
      uColorB: { value: new THREE.Color(accentHex) },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uTime;
      uniform float uOpacity;
      uniform float uActive;
      uniform float uPeak;
      uniform float uIntensity;
      uniform float uFocus;
      uniform float uPulseWave;
      uniform float uReflection;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002) discard;
        // x in [-1, 1] across width, y in [0, 1] from horizon root to outer star tip
        float x = vUv.x * 2.0 - 1.0;
        float y = vUv.y;

        // Soft edge envelope guarantees zero rectangular quad clipping at any glow level
        float edgeFade = (1.0 - smoothstep(0.56, 0.98, abs(x)))
          * smoothstep(0.0, 0.05, y)
          * (1.0 - smoothstep(0.88, 0.99, y));

        // Laser-fine tapered silk spire from horizon root y=0.02 to star tip y=0.78
        float tipY = 0.78;
        float alongMask = smoothstep(0.01, 0.11, y) * (1.0 - smoothstep(tipY, 0.89, y));
        float widthScale = mix(0.16, 0.075, y) * (1.0 + uActive * 0.34 + uPeak * 0.15) * (1.0 + uReflection * 0.52);
        float coreBeam = exp(-pow(x / max(0.022, widthScale * 0.32), 2.0)) * alongMask;
        float silkHalo = exp(-pow(x / max(0.075, widthScale * 1.48), 2.0)) * alongMask * 0.44;

        // Traveling luminous silk pulse along active or peak spires
        float shimmer = 0.86 + 0.14 * sin(y * 10.0 - uTime * (2.0 + uActive * 2.4 + uPeak * 1.2));

        // Glowing star-core orb at spire tip (suppressed in mirror reflection)
        vec2 dp = vec2(x * 1.65, (y - tipY) * 2.9);
        float tipDist = length(dp);
        float tipSize = mix(0.12, 0.21, uIntensity) * (1.0 + uActive * 0.38 + uPeak * 0.16);
        float tipCore = exp(-pow(tipDist / max(0.04, tipSize * 0.42), 2.0)) * (1.0 - uReflection * 0.84);
        float tipHalo = exp(-tipDist / max(0.07, tipSize * 1.35)) * 0.46 * (1.0 - uReflection * 0.74);

        // Crisp 4-point astronomical diamond flare on active or peak upper spire
        float flareStrength = clamp(uActive * 0.96 + uPeak * 0.40, 0.0, 1.05) * (1.0 - uReflection);
        float fX = exp(-abs(dp.y) * 22.0) * exp(-abs(dp.x) * 4.2);
        float fY = exp(-abs(dp.x) * 22.0) * exp(-abs(dp.y) * 4.2);
        float flare = (fX + fY) * flareStrength * 0.58;

        // Click resonance flash rising along the locked spire
        float waveBoost = 0.0;
        if (uPulseWave > 0.001 && uPulseWave < 0.999) {
          float w = exp(-pow((y - uPulseWave) / 0.15, 2.0)) * sin(uPulseWave * 3.1415926);
          waveBoost = w * exp(-x * x * 9.0) * 0.74 * (1.0 - uReflection * 0.65);
        }

        // Reflection fades smoothly into deep obsidian glass as it descends away from horizon
        float reflAtten = mix(1.0, (1.0 - smoothstep(0.04, 0.85, y)) * 0.42, uReflection);

        vec3 baseTint = mix(uColorA, uColorB, clamp(y * 0.68 + uActive * 0.38 + uPeak * 0.25, 0.0, 1.0));
        float whiteHot = clamp((coreBeam * (0.48 + uActive * 0.34) + tipCore * 0.86 + flare * 0.5 + waveBoost * 0.4) * (1.0 - uReflection * 0.6), 0.0, 0.94);
        vec3 col = mix(baseTint, vec3(0.98, 0.99, 1.0), whiteHot);

        float energy = (coreBeam * (0.76 + uIntensity * 0.44) + silkHalo + tipCore * 0.96 + tipHalo * (0.42 + uIntensity * 0.42) + flare + waveBoost) * shimmer * reflAtten;
        float alpha = clamp(energy * uFocus * edgeFade, 0.0, 0.96) * uOpacity;
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col, alpha);
      }
    `,
  });
}

/**
 * Luminous circular bokeh-orb particle shader matching Act 01's signature rising
 * stardust & firefly ember aesthetic (crisp circular disc core + soft optical bloom).
 */
export function createBokehOrbMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uLayerAlpha: { value: 1.0 },
      uPixelRatio: { value: 1.0 },
    },
    vertexShader: /* glsl */ `
      attribute vec3 aColor;
      attribute float aSize;
      attribute float aAlpha;
      uniform float uPixelRatio;
      varying vec3 vColor;
      varying float vAlpha;

      void main() {
        vColor = aColor;
        vAlpha = aAlpha;
        vec4 mvPos = modelViewMatrix * vec4(position, 1.0);
        float distScale = 12.6 / max(2.0, -mvPos.z);
        gl_PointSize = clamp(aSize * distScale * uPixelRatio, 2.2, 22.0);
        gl_Position = projectionMatrix * mvPos;
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform float uLayerAlpha;
      varying vec3 vColor;
      varying float vAlpha;

      void main() {
        float a = vAlpha * uLayerAlpha;
        if (a <= 0.002) discard;
        vec2 p = gl_PointCoord * 2.0 - 1.0;
        float r = length(p);
        if (r > 1.0) discard;

        // Crisp circular bokeh disc + luminous outer halo (Act 01 FirstLightLiquidCanvas aesthetic)
        float disc = 1.0 - smoothstep(0.30, 0.56, r);
        float halo = exp(-r * r * 3.2) * 0.44;
        vec3 col = mix(vColor, vec3(0.97, 0.99, 1.0), disc * 0.34);
        float outA = clamp((disc * 0.78 + halo) * a, 0.0, 0.94);
        if (outA <= 0.002) discard;
        gl_FragColor = vec4(col * outA, outA);
      }
    `,
  });
}

/**
 * Act 07 / 08 Circadian Silk-Comet Orbit Shader.
 * Replaces solid spheres & thin wireframes with gossamer additive silk filaments,
 * directional comet wakes, 4-point diamond star-cores, and 360-degree forge draw-in.
 */
export function createCircadianSilkOrbitMaterial(
  colorHex: number,
  accentHex: number,
  seed: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uColor: { value: new THREE.Color(colorHex) },
      uAccent: { value: new THREE.Color(accentHex) },
      uTime: { value: 0 },
      uSeed: { value: seed },
      uNodeAngle: { value: 0 },
      uNodeDir: { value: 1 },
      uReveal: { value: 1 },
      uSpotlight: { value: 0 },
      uForgeFlash: { value: 0 },
      uLayerAlpha: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform vec3 uColor;
      uniform vec3 uAccent;
      uniform float uTime;
      uniform float uSeed;
      uniform float uNodeAngle;
      uniform float uNodeDir;
      uniform float uReveal;
      uniform float uSpotlight;
      uniform float uForgeFlash;
      uniform float uLayerAlpha;
      varying vec2 vUv;

      void main() {
        if (uLayerAlpha <= 0.002 || uReveal <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        float ringR = 0.78;
        float dist = abs(r - ringR);
        if (dist > 0.22 || r > 0.995) discard;

        float angle = atan(p.y, p.x);
        float tau = 6.283185307;

        // Progressive 360-deg forging draw-in with luminous leading spark
        float relArc = fract((angle - uSeed * tau) / tau);
        float revMask = smoothstep(relArc - 0.035, relArc + 0.012, uReveal);
        if (revMask <= 0.002) discard;
        float forgeTip = exp(-pow((relArc - uReveal) * 26.0, 2.0)) * step(uReveal, 0.985) * 1.45;

        // Razor-fine silk filament + delicate chromatic halo
        float core = exp(-pow(dist / (0.0068 + uSpotlight * 0.0038 + uForgeFlash * 0.005), 2.0));
        float silkHalo = exp(-pow(dist / (0.032 + uSpotlight * 0.018), 2.0)) * 0.34;
        float flow = 0.72 + 0.28 * sin(angle * 3.0 - uTime * (1.2 + uSeed * 0.6) * uNodeDir + uSeed * 6.28);

        // Directional comet wake & 4-point diamond star-core orbiting cleanly along the silk track
        float backDelta = fract(((uNodeAngle - angle) * uNodeDir) / tau);
        float wake = exp(-backDelta * (6.2 - uSpotlight * 1.8)) * smoothstep(0.0, 0.012, backDelta);

        vec2 nodePos = vec2(cos(uNodeAngle), sin(uNodeAngle)) * ringR;
        vec2 dn = p - nodePos;
        float nd = length(dn);
        float starCore = exp(-nd * nd * 1250.0) * (1.25 + uSpotlight * 0.85);
        float starGlow = exp(-nd * 22.0) * (0.48 + uSpotlight * 0.42);
        // Tangential & radial 4-point micro star-flare
        vec2 radAxis = vec2(cos(uNodeAngle), sin(uNodeAngle));
        vec2 tanAxis = vec2(-radAxis.y, radAxis.x);
        float aRad = abs(dot(dn, radAxis));
        float aTan = abs(dot(dn, tanAxis));
        float starSpike =
          (exp(-aRad * 125.0) * exp(-aTan * 18.0) + exp(-aTan * 140.0) * exp(-aRad * 26.0)) *
          (0.68 + uSpotlight * 0.85 + uForgeFlash * 0.5);

        float edgeFade = 1.0 - smoothstep(0.92, 0.995, r);
        float baseTrack = (core * 0.86 + silkHalo) * (0.42 + flow * 0.34 + wake * 0.75 + uSpotlight * 0.55 + uForgeFlash * 0.65);
        float tipBoost = core * forgeTip * 1.3;
        float energy = (baseTrack + tipBoost + starCore + starGlow + starSpike) * revMask * edgeFade;

        vec3 silkCol = mix(uColor, uAccent, clamp(wake * 0.65 + uSpotlight * 0.35 + 0.18 * sin(angle * 2.0 + uTime), 0.0, 1.0));
        vec3 col = mix(silkCol, vec3(0.95, 0.98, 1.0), clamp(starCore * 0.78 + starSpike * 0.42 + tipBoost * 0.65 + uForgeFlash * 0.32, 0.0, 0.95));
        float alpha = clamp(energy * uLayerAlpha, 0.0, 0.96);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}

/**
 * Act 07 / 08 Silk-Woven Crest Ribbon Shader.
 * Directly extends the luminous AdditiveBlending optical silk language of
 * Acts 01-05: white-hot filament core, saturated CPAMP theme-blue/amber/prism
 * silk feather, twin orbiting comet pearls, audio-signature harmonic surge,
 * and continuous 06 -> 07 silk-weaving reveal.
 */
export function createSilkCrestRibbonMaterial(
  primaryHex: number,
  accentHex: number,
  coreHex: number,
  strandIndex: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uPrimary: { value: new THREE.Color(primaryHex) },
      uAccent: { value: new THREE.Color(accentHex) },
      uCore: { value: new THREE.Color(coreHex) },
      uTime: { value: 0 },
      uStrand: { value: strandIndex },
      uWeave: { value: 1 },
      uPulsePos: { value: -1 },
      uPulseStrength: { value: 0 },
      uHover: { value: 0 },
      uOpacity: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      varying float vDepth;
      void main() {
        vUv = uv;
        vec4 mvPos = modelViewMatrix * vec4(position, 1.0);
        vDepth = clamp((-mvPos.z - 6.0) / 8.0, 0.0, 1.0);
        gl_Position = projectionMatrix * mvPos;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uPrimary;
      uniform vec3 uAccent;
      uniform vec3 uCore;
      uniform float uTime;
      uniform float uStrand;
      uniform float uWeave;
      uniform float uPulsePos;
      uniform float uPulseStrength;
      uniform float uHover;
      uniform float uOpacity;
      varying vec2 vUv;
      varying float vDepth;

      float ringDist(float a, float b) {
        float d = abs(fract(a) - fract(b));
        return min(d, 1.0 - d);
      }

      void main() {
        if (uOpacity <= 0.002 || uWeave <= 0.002) discard;

        // Progressive silk-weaving reveal during 06 -> 07 transition
        float weaveMask = 1.0 - smoothstep(uWeave - 0.06, uWeave + 0.015, vUv.x);
        if (weaveMask <= 0.002) discard;
        float weaveHead = (uWeave < 0.995)
          ? exp(-pow((vUv.x - uWeave) / 0.045, 2.0)) * 1.35
          : 0.0;

        float d = abs(vUv.y * 2.0 - 1.0);
        float isPrimary = step(uStrand, 0.5);
        float coreW = mix(0.16, 0.12, isPrimary);
        float silkW = mix(0.46, 0.52, isPrimary);

        // White-hot optical filament spine + saturated liquid silk aura
        float spine = exp(-pow(d / coreW, 2.0));
        float silk = exp(-pow(d / silkW, 2.0));
        float halo = exp(-pow(d / 0.90, 2.0)) * 0.22;
        float edgeFade = 1.0 - smoothstep(0.76, 1.0, d);

        // Twin luminous comet pearls cruising continuously along the woven knot
        float c1Pos = fract(uTime * (0.095 + uStrand * 0.022) + uStrand * 0.33);
        float c2Pos = fract(c1Pos + 0.5);
        float dc1 = ringDist(vUv.x, c1Pos);
        float dc2 = ringDist(vUv.x, c2Pos);
        float comet1 = exp(-pow(dc1 / 0.042, 2.0)) * 1.15;
        float comet2 = exp(-pow(dc2 / 0.055, 2.0)) * 0.72;

        // Traveling harmonic resonance surge (audio signature / click / role morph)
        float dp = ringDist(vUv.x, uPulsePos);
        float pulseWave = uPulseStrength * exp(-pow(dp / 0.065, 2.0)) * 1.65;

        // Subtle longitudinal silk shimmer so braided intersections feel alive
        float shimmer = 0.84 + 0.16 * sin(vUv.x * 37.6991 - uTime * 1.6 + uStrand * 2.1);

        // Depth cue: foreground silk loops slightly crisper than rear loops
        float depthWeight = mix(1.08, 0.62, vDepth);

        float strandScale = mix(0.58, 1.0, isPrimary);
        float energy = (spine * 0.92 + silk * 0.58 + halo) * strandScale * shimmer * depthWeight;
        energy *= (1.0 + comet1 + comet2 + pulseWave + weaveHead + uHover * 0.24);
        energy *= edgeFade * weaveMask;

        float gradMix = 0.5 + 0.5 * sin(vUv.x * 12.5663 + uTime * 0.35 + uStrand * 1.7);
        vec3 baseCol = mix(uPrimary, uAccent, gradMix * 0.72 + (1.0 - isPrimary) * 0.22);
        float hotMix = clamp(spine * 0.62 + (comet1 + comet2) * 0.32 + pulseWave * 0.45 + weaveHead * 0.55, 0.0, 0.95);
        vec3 col = mix(baseCol, uCore, hotMix);

        float alpha = clamp(energy * uOpacity, 0.0, 0.98);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}

/**
 * Crisp 4-point diamond star-core flare anchoring the Silk-Woven Crest focal nodes
 * (matches the optical star-flares of Acts 01, 03, and 04).
 */
export function createSilkCrestFlareMaterial(
  primaryHex: number,
  coreHex: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uPrimary: { value: new THREE.Color(primaryHex) },
      uCore: { value: new THREE.Color(coreHex) },
      uPulse: { value: 0 },
      uOpacity: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uPrimary;
      uniform vec3 uCore;
      uniform float uPulse;
      uniform float uOpacity;
      varying vec2 vUv;
      void main() {
        if (uOpacity <= 0.002) discard;
        vec2 p = vUv * 2.0 - 1.0;
        float r = length(p);
        if (r > 1.0) discard;
        float core = exp(-r * r * 36.0);
        float halo = exp(-r * r * 6.5) * 0.42;
        float crossH = exp(-abs(p.y) * 26.0) * exp(-abs(p.x) * 3.8);
        float crossV = exp(-abs(p.x) * 26.0) * exp(-abs(p.y) * 3.8);
        float flare = (core * 1.25 + halo + (crossH + crossV) * (0.48 + uPulse * 0.35)) * (1.0 - smoothstep(0.75, 1.0, r));
        vec3 col = mix(uPrimary, uCore, clamp(core * 0.85 + (crossH + crossV) * 0.35, 0.0, 1.0));
        float alpha = clamp(flare * uOpacity * (1.0 + uPulse * 0.45), 0.0, 1.0);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}

/**
 * Quiet optical collimation laser beam for the Act 06 -> 07 transition.
 * Shoots smoothly inward from outer dark space to focus dead-center, holds
 * while the obsidian crystal condenses, then powers down cleanly (zero explosion).
 */
export function createCollimationLaserMaterial(primaryHex: number, accentHex: number): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uPrimary: { value: new THREE.Color(primaryHex) },
      uAccent: { value: new THREE.Color(accentHex) },
      uHead: { value: 0 }, // 0..1 inward front along beam (0=outer origin, 1=center crystal)
      uTail: { value: 0 }, // 0..1 retracting tail
      uIntensity: { value: 0.8 },
      uOpacity: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform vec3 uPrimary;
      uniform vec3 uAccent;
      uniform float uHead;
      uniform float uTail;
      uniform float uIntensity;
      uniform float uOpacity;
      varying vec2 vUv;

      void main() {
        if (uOpacity <= 0.002 || uHead <= uTail + 0.004) discard;
        // vUv.y: 0 at outer origin -> 1 at center crystal focus; vUv.x: 0..1 across beam width
        float x = abs(vUv.x * 2.0 - 1.0);
        float core = exp(-x * x * 135.0);
        float halo = exp(-x * x * 14.0) * 0.24;
        float edgeMask = 1.0 - smoothstep(0.75, 1.0, x);

        float headMask = 1.0 - smoothstep(uHead - 0.06, uHead + 0.008, vUv.y);
        float tailMask = smoothstep(uTail - 0.01, uTail + 0.14, vUv.y);
        float segMask = headMask * tailMask;
        if (segMask <= 0.002) discard;

        // Bright optical leading needle tip & focal lock glow near center
        float tipSpark = exp(-pow((vUv.y - uHead) * 28.0, 2.0)) * step(uHead, 0.995) * 1.15;
        float centerFocus = smoothstep(0.65, 1.0, vUv.y) * 0.52;
        float energy = (core * (0.95 + tipSpark + centerFocus) + halo * (0.65 + centerFocus)) * segMask * edgeMask * uIntensity;

        vec3 col = mix(uPrimary, uAccent, clamp(vUv.y * 0.72 + tipSpark * 0.5, 0.0, 1.0));
        col = mix(col, vec3(0.96, 0.99, 1.0), clamp(core * 0.68 + tipSpark * 0.55, 0.0, 0.94));
        float alpha = clamp(energy * uOpacity, 0.0, 0.92);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}

/**
 * Horizontal 3D Silk Acoustic Standing-Wave String passing behind the Act 07 Crystal Monolith.
 * Encodes the user's 8 circadian 3-hour shares along the horizontal axis and ripples
 * organically when the personal sound signature plays or a circadian needle is hovered.
 */
export function createHarmonicSilkRibbonMaterial(
  primaryHex: number,
  accentHex: number,
  tertiaryHex: number
): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    side: THREE.DoubleSide,
    blending: THREE.AdditiveBlending,
    uniforms: {
      uPrimary: { value: new THREE.Color(primaryHex) },
      uAccent: { value: new THREE.Color(accentHex) },
      uTertiary: { value: new THREE.Color(tertiaryHex) },
      uTime: { value: 0 },
      uBandsA: { value: new THREE.Vector4(0.3, 0.3, 0.5, 0.9) },
      uBandsB: { value: new THREE.Vector4(0.6, 0.5, 0.4, 0.3) },
      uHoverBand: { value: -1 },
      uResonance: { value: 0 },
      uReveal: { value: 1 },
      uOpacity: { value: 0 },
    },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() {
        vUv = uv;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }
    `,
    fragmentShader: /* glsl */ `
      precision highp float;
      uniform vec3 uPrimary;
      uniform vec3 uAccent;
      uniform vec3 uTertiary;
      uniform float uTime;
      uniform vec4 uBandsA;
      uniform vec4 uBandsB;
      uniform float uHoverBand;
      uniform float uResonance;
      uniform float uReveal;
      uniform float uOpacity;
      varying vec2 vUv;

      float sampleCircadian(float u) {
        float x = clamp(u, 0.0, 1.0) * 7.0;
        float w = 0.0;
        float s = 0.0;
        for (int i = 0; i < 8; i++) {
          float fi = float(i);
          float d = x - fi;
          float g = exp(-d * d * 2.1);
          float v = i == 0 ? uBandsA.x
                  : i == 1 ? uBandsA.y
                  : i == 2 ? uBandsA.z
                  : i == 3 ? uBandsA.w
                  : i == 4 ? uBandsB.x
                  : i == 5 ? uBandsB.y
                  : i == 6 ? uBandsB.z
                  : uBandsB.w;
          w += v * g;
          s += g;
        }
        return w / max(s, 0.001);
      }

      void main() {
        if (uOpacity <= 0.002 || uReveal <= 0.002) discard;

        // Horizontal reveal spreading gently outward from center
        float halfSpan = abs(vUv.x - 0.5) * 2.0;
        float revMask = 1.0 - smoothstep(uReveal - 0.08, uReveal + 0.02, halfSpan);
        if (revMask <= 0.002) discard;

        // Soft taper at left & right ends + subtle dip right behind the central emblem so center stays serene
        float endFade = smoothstep(0.0, 0.14, vUv.x) * smoothstep(1.0, 0.86, vUv.x);
        float centerCalm = 0.42 + 0.58 * smoothstep(0.06, 0.24, abs(vUv.x - 0.5));

        float bandEnergy = sampleCircadian(vUv.x);
        float hoverBoost = 0.0;
        if (uHoverBand >= 0.0) {
          float hx = (uHoverBand + 0.5) / 8.0;
          hoverBoost = exp(-pow((vUv.x - hx) * 11.5, 2.0));
        }

        float y = vUv.y * 2.0 - 1.0;
        float ampBase = (0.06 + bandEnergy * 0.24 + hoverBoost * 0.14) * (1.0 + uResonance * 1.15);

        // Three delicate layered silk harmonic standing-wave strings
        float w1 = sin(vUv.x * 25.1327 - uTime * (1.35 + uResonance * 2.8)) * ampBase
                 + sin(vUv.x * 50.2654 + uTime * 2.1) * ampBase * 0.22;
        float w2 = sin(vUv.x * 18.8495 + uTime * (1.05 + uResonance * 2.2) + 1.4) * ampBase * 0.78;
        float w3 = cos(vUv.x * 31.4159 - uTime * (0.9 + uResonance * 2.5) + 2.6) * ampBase * 0.55;

        float s1 = exp(-pow((y - w1) / (0.012 + uResonance * 0.008), 2.0));
        float h1 = exp(-pow((y - w1) / 0.065, 2.0)) * 0.22;
        float s2 = exp(-pow((y - w2) / 0.011, 2.0)) * 0.62;
        float s3 = exp(-pow((y - w3) / 0.010, 2.0)) * 0.44;
        // Whisper-thin central baseline axis
        float axisLine = exp(-pow(y / 0.007, 2.0)) * 0.18;

        // Traveling harmonic pulse beads during sound signature playback
        float pulsePos = fract(uTime * 0.62);
        float pulseGlow = (exp(-pow((vUv.x - (0.5 + pulsePos * 0.5)) * 18.0, 2.0)) + exp(-pow((vUv.x - (0.5 - pulsePos * 0.5)) * 18.0, 2.0))) * uResonance * 0.85;

        float energy = (s1 + h1 + s2 + s3 + axisLine) * (0.62 + bandEnergy * 0.52 + hoverBoost * 0.85 + pulseGlow + uResonance * 0.55);
        energy *= endFade * centerCalm * revMask;

        vec3 silkCol = mix(uPrimary, uAccent, clamp(vUv.x * 0.5 + bandEnergy * 0.45 + hoverBoost * 0.4, 0.0, 1.0));
        silkCol = mix(silkCol, uTertiary, clamp(s2 * 0.45 + pulseGlow * 0.4, 0.0, 0.55));
        vec3 col = mix(silkCol, vec3(0.96, 0.99, 1.0), clamp(s1 * 0.42 + hoverBoost * 0.45 + pulseGlow * 0.5, 0.0, 0.88));
        float alpha = clamp(energy * uOpacity, 0.0, 0.92);
        if (alpha <= 0.002) discard;
        gl_FragColor = vec4(col * alpha, alpha);
      }
    `,
  });
}





