/**
 * Hi-fi procedural sample bank for《回车之后 · AFTER ENTER》.
 *
 * Every instrument is rendered lazily, once per BaseAudioContext (live or
 * offline), into PCM AudioBuffers - zero network or binary assets. Creating the
 * bank is instant; `warmAcousticSampleBank` renders the rest in small
 * priority-ordered slices so the main thread never stalls. All tonal instruments are
 * multi-zone so no note is ever transposed by more than ~4 semitones:
 *
 *   - Felt upright piano: additive inharmonic partials (f_n = n·f0·√(1+B·n²)),
 *     two-stage coupled-string decay, wool-felt hammer spectrum, strike-position
 *     comb, soundboard modes, felt thump and a decorrelated stereo image.
 *   - Rhodes tine piano, rosewood marimba, celesta, concert harp, upright
 *     pizzicato bass: modal / additive synthesis with frequency-dependent decay.
 *   - Solo cello, chamber string section and formant choir: band-limited
 *     wavetable ensembles with body formants, delayed vibrato, pitch drift,
 *     bow/breath noise and seamless equal-power crossfaded sustain loops.
 *   - Layered drum kit, jazz brushes, ride, cymbals and cinematic impacts.
 *   - Close-miked foley: PBT keycap thock/clack, ticket punch, thermal printer,
 *     paper tear, glass/laser shimmer, felt-piano mechanism and room air.
 */

export interface SampleZone {
  /** Rendered on first access, then cached. */
  readonly buffer: AudioBuffer;
  /** MIDI note the buffer was rendered at. */
  readonly rootMidi: number;
  /** Sustain loop in seconds; loopEnd === 0 means one-shot. */
  readonly loopStart: number;
  readonly loopEnd: number;
}

export interface AcousticSampleBank {
  readonly feltPiano: readonly SampleZone[];
  readonly rhodes: readonly SampleZone[];
  readonly marimba: readonly SampleZone[];
  readonly celesta: readonly SampleZone[];
  readonly harp: readonly SampleZone[];
  readonly uprightBass: readonly SampleZone[];
  readonly cello: readonly SampleZone[];
  readonly strings: readonly SampleZone[];
  readonly choir: readonly SampleZone[];

  readonly kickDeep: AudioBuffer;
  readonly kickDrop: AudioBuffer;
  readonly kickSoft: AudioBuffer;
  readonly snare: AudioBuffer;
  readonly clap: AudioBuffer;
  readonly rim: AudioBuffer;
  readonly hatClosed: AudioBuffer;
  readonly hatOpen: AudioBuffer;
  readonly shaker: AudioBuffer;
  readonly ride: AudioBuffer;
  readonly brushTap: AudioBuffer;
  readonly brushSwish: AudioBuffer;
  readonly crash: AudioBuffer;
  readonly reverseCrash: AudioBuffer;
  readonly subBoom: AudioBuffer;

  readonly keycapDown: AudioBuffer;
  readonly keycapUp: AudioBuffer;
  readonly ticketPunch: AudioBuffer;
  readonly printerTick: AudioBuffer;
  readonly paperTear: AudioBuffer;
  readonly glassShimmer: AudioBuffer;
  readonly pianoMechanism: AudioBuffer;
  /** Seamlessly loopable warm room tone (loop the whole buffer). */
  readonly roomAir: AudioBuffer;
}

const TAU = Math.PI * 2;
const TABLE_SIZE = 2048;
/**
 * Render-rate caps. Tonal content is band-limited well below these Nyquist
 * limits, so resampling images land above the audible band while synthesis
 * stays fast enough for a single main-thread pass.
 */
const TONAL_RATE_CAP = 32000;
const ENSEMBLE_RATE_CAP = 24000;
const AIR_RATE_CAP = 22050;
/** Partials are dropped once they fall below this absolute level (≈ -76 dBFS after normalization). */
const PARTIAL_FLOOR = 3e-4;

export function midiToHz(midi: number): number {
  return 440 * Math.pow(2, (midi - 69) / 12);
}

/** Picks the zone whose root is closest to the requested note. */
export function pickZone(zones: readonly SampleZone[], midi: number): SampleZone {
  let best = zones[0];
  let bestDist = Math.abs(midi - best.rootMidi);
  for (let i = 1; i < zones.length; i += 1) {
    const d = Math.abs(midi - zones[i].rootMidi);
    if (d < bestDist) {
      best = zones[i];
      bestDist = d;
    }
  }
  return best;
}

export function makeRng(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// ---------------------------------------------------------------------------
// Low-level DSP helpers (offline, operate on plain Float32Arrays)
// ---------------------------------------------------------------------------

/**
 * Adds an exponentially decaying sine partial using a complex-rotation
 * recursive oscillator (2 mul-add pairs per sample) and stops once the partial
 * falls below -100 dB relative to its start.
 */
function addPartial(
  out: Float32Array,
  sr: number,
  freq: number,
  amp: number,
  decay: number,
  start = 0
): void {
  if (amp < PARTIAL_FLOOR || freq <= 0 || freq >= sr * 0.45) return;
  const w = (TAU * freq) / sr;
  const r = Math.exp(-decay / sr);
  const c = r * Math.cos(w);
  const s = r * Math.sin(w);
  let re = amp;
  let im = 0;
  const life = decay > 0 ? Math.ceil((Math.log(amp / PARTIAL_FLOOR) * sr) / decay) : out.length;
  const end = Math.min(out.length, start + life);
  for (let i = start; i < end; i += 1) {
    out[i] += im;
    const nre = re * c - im * s;
    im = re * s + im * c;
    re = nre;
  }
}

type BiquadKind = 'lowpass' | 'highpass' | 'bandpass';

/** RBJ cookbook biquad, processed in place. */
function biquad(data: Float32Array, sr: number, kind: BiquadKind, freq: number, q: number): void {
  const w0 = (TAU * Math.min(freq, sr * 0.45)) / sr;
  const cosw = Math.cos(w0);
  const alpha = Math.sin(w0) / (2 * q);
  let b0: number;
  let b1: number;
  let b2: number;
  if (kind === 'lowpass') {
    b0 = (1 - cosw) / 2;
    b1 = 1 - cosw;
    b2 = b0;
  } else if (kind === 'highpass') {
    b0 = (1 + cosw) / 2;
    b1 = -(1 + cosw);
    b2 = b0;
  } else {
    b0 = alpha;
    b1 = 0;
    b2 = -alpha;
  }
  const a0 = 1 + alpha;
  const a1 = -2 * cosw;
  const a2 = 1 - alpha;
  const nb0 = b0 / a0;
  const nb1 = b1 / a0;
  const nb2 = b2 / a0;
  const na1 = a1 / a0;
  const na2 = a2 / a0;
  let x1 = 0;
  let x2 = 0;
  let y1 = 0;
  let y2 = 0;
  for (let i = 0; i < data.length; i += 1) {
    const x = data[i];
    const y = nb0 * x + nb1 * x1 + nb2 * x2 - na1 * y1 - na2 * y2;
    x2 = x1;
    x1 = x;
    y2 = y1;
    y1 = y;
    data[i] = y;
  }
}

function whiteNoise(len: number, rng: () => number): Float32Array {
  const out = new Float32Array(len);
  for (let i = 0; i < len; i += 1) out[i] = rng() * 2 - 1;
  return out;
}

function fadeEdges(data: Float32Array, sr: number, inSec: number, outSec: number): void {
  const nIn = Math.min(data.length, Math.floor(inSec * sr));
  for (let i = 0; i < nIn; i += 1) data[i] *= i / nIn;
  const nOut = Math.min(data.length, Math.floor(outSec * sr));
  for (let i = 0; i < nOut; i += 1) {
    const k = data.length - 1 - i;
    data[k] *= 0.5 - 0.5 * Math.cos((Math.PI * i) / nOut);
  }
}

function peakOf(...chs: Float32Array[]): number {
  let peak = 1e-6;
  for (const ch of chs) {
    for (let i = 0; i < ch.length; i += 1) {
      const a = Math.abs(ch[i]);
      if (a > peak) peak = a;
    }
  }
  return peak;
}

function scaleAll(target: number, ...chs: Float32Array[]): void {
  const k = target / peakOf(...chs);
  for (const ch of chs) {
    for (let i = 0; i < ch.length; i += 1) ch[i] *= k;
  }
}

function toBuffer(
  ctx: BaseAudioContext,
  sr: number,
  channels: Float32Array[],
  normalizeTo: number
): AudioBuffer {
  if (normalizeTo > 0) scaleAll(normalizeTo, ...channels);
  const buf = ctx.createBuffer(channels.length, channels[0].length, sr);
  channels.forEach((ch, idx) => buf.getChannelData(idx).set(ch));
  return buf;
}

/** Equal-power loop crossfade baked into the region preceding loopEnd. */
function bakeLoop(data: Float32Array, loopStartIdx: number, xfade: number): void {
  const end = data.length;
  for (let i = 0; i < xfade; i += 1) {
    const th = ((i + 0.5) / xfade) * (Math.PI / 2);
    const a = end - xfade + i;
    const b = loopStartIdx - xfade + i;
    data[a] = data[a] * Math.cos(th) + data[b] * Math.sin(th);
  }
}

// ---------------------------------------------------------------------------
// Felt upright piano
// ---------------------------------------------------------------------------

function renderFeltPiano(ctx: BaseAudioContext, midi: number, durSec: number, seed: number): AudioBuffer {
  const sr = Math.min(ctx.sampleRate, TONAL_RATE_CAP);
  const len = Math.floor(sr * durSec);
  const rng = makeRng(seed);
  const a = new Float32Array(len);
  const b = new Float32Array(len);
  const f0 = midiToHz(midi);

  const inharm = 0.00012 * Math.pow(2, (midi - 38) / 14);
  const feltCut = 620 + f0 * 2.1;
  const t60 = 11 * Math.pow(2, -(midi - 33) / 15);
  const d1 = 6.91 / t60;
  const detune = Math.pow(2, 0.7 / 1200) - 1;
  const maxHz = Math.min(6500, sr * 0.42);

  for (let n = 1; n < 90; n += 1) {
    const fn = n * f0 * Math.sqrt(1 + inharm * n * n);
    if (fn > maxHz) break;
    const hammer = 1 / (1 + Math.pow(fn / feltCut, 3));
    const strike = 0.28 + 0.72 * Math.abs(Math.sin((Math.PI * n) / 7.3));
    const amp = (hammer * strike) / Math.pow(n, 0.85);
    const decay = d1 * (1 + 0.32 * (n - 1)) + 2.6 * Math.pow(fn / 1500, 2);
    if (n <= 5) {
      // Coupled unison strings: fast "prompt" sound + slow "aftersound" with gentle beating.
      addPartial(a, sr, fn * (1 + detune), amp * 0.56, decay * 1.35);
      addPartial(b, sr, fn * (1 - detune), amp * 0.44, decay * 0.34);
    } else {
      addPartial(n % 2 === 0 ? a : b, sr, fn, amp, decay);
    }
  }

  // Soundboard / cabinet modes excited by the hammer.
  const boardModes: Array<[number, number, number]> = [
    [96, 0.05, 16],
    [188, 0.04, 20],
    [305, 0.035, 26],
    [462, 0.028, 32],
    [690, 0.02, 40],
    [1040, 0.012, 55],
  ];
  const vel = Math.min(1, 0.55 + f0 / 900);
  boardModes.forEach(([f, g, d], i) => addPartial(i % 2 === 0 ? a : b, sr, f, g * vel, d));

  // Wool-felt hammer thump: soft low-passed knock, no click.
  const thumpLen = Math.floor(sr * 0.05);
  const thump = whiteNoise(thumpLen, rng);
  biquad(thump, sr, 'lowpass', 420 + f0 * 0.6, 0.7);
  for (let i = 0; i < thumpLen; i += 1) {
    const t = i / sr;
    const env = Math.exp(-t / 0.009);
    const knock = Math.sin(TAU * 72 * t) * Math.exp(-t / 0.018) * 0.06;
    const s = thump[i] * env * 0.22 + knock;
    a[i] += s;
    b[i] += s * 0.92;
  }

  const attack = Math.floor(sr * (midi < 50 ? 0.0045 : 0.0028));
  const outL = new Float32Array(len);
  const outR = new Float32Array(len);
  for (let i = 0; i < len; i += 1) {
    const env = i < attack ? Math.sin((i / attack) * (Math.PI / 2)) : 1;
    outL[i] = (a[i] + b[i] * 0.58) * env;
    outR[i] = (a[i] * 0.58 + b[i]) * env;
  }
  fadeEdges(outL, sr, 0, 0.3);
  fadeEdges(outR, sr, 0, 0.3);
  return toBuffer(ctx, sr, [outL, outR], 0.8);
}

// ---------------------------------------------------------------------------
// Mono modal / additive instruments
// ---------------------------------------------------------------------------

interface ModeSpec {
  ratio: number;
  amp: number;
  decay: number;
}

function renderModal(
  ctx: BaseAudioContext,
  midi: number,
  durSec: number,
  modes: ModeSpec[],
  strike: { noiseAmp: number; noiseCut: number; noiseTau: number; attackSec: number },
  seed: number,
  shaper?: (x: number) => number
): AudioBuffer {
  const sr = Math.min(ctx.sampleRate, TONAL_RATE_CAP);
  const len = Math.floor(sr * durSec);
  const out = new Float32Array(len);
  const f0 = midiToHz(midi);
  modes.forEach((m) => addPartial(out, sr, f0 * m.ratio, m.amp, m.decay));
  if (strike.noiseAmp > 0) {
    const nLen = Math.min(len, Math.floor(sr * strike.noiseTau * 7));
    const nz = whiteNoise(nLen, makeRng(seed));
    biquad(nz, sr, 'lowpass', strike.noiseCut, 0.7);
    for (let i = 0; i < nLen; i += 1) out[i] += nz[i] * strike.noiseAmp * Math.exp(-i / sr / strike.noiseTau);
  }
  if (shaper) {
    for (let i = 0; i < len; i += 1) out[i] = shaper(out[i]);
    biquad(out, sr, 'highpass', 20, 0.7);
  }
  fadeEdges(out, sr, strike.attackSec, Math.min(0.25, durSec * 0.2));
  return toBuffer(ctx, sr, [out], 0.85);
}

function renderRhodes(ctx: BaseAudioContext, midi: number, seed: number): AudioBuffer {
  const t60 = 5.2 * Math.pow(2, -(midi - 50) / 18);
  const d = 6.91 / t60;
  const modes: ModeSpec[] = [
    { ratio: 1, amp: 1, decay: d },
    { ratio: 1.0016, amp: 0.25, decay: d * 0.7 },
    { ratio: 2, amp: 0.2, decay: d * 2.4 },
    { ratio: 3, amp: 0.05, decay: d * 4 },
    { ratio: 2, amp: 0.22, decay: 22 },
    { ratio: 5.6, amp: 0.1 * Math.max(0.35, 1 - (midi - 50) / 40), decay: 16 },
    { ratio: 8.9, amp: 0.035, decay: 30 },
  ];
  // Electromagnetic pickup asymmetry adds warm even harmonics.
  const shaper = (x: number) => x + 0.22 * x * x - 0.06 * x * x * x;
  return renderModal(ctx, midi, 3.2, modes, { noiseAmp: 0.03, noiseCut: 1800, noiseTau: 0.003, attackSec: 0.002 }, seed, shaper);
}

function renderMarimba(ctx: BaseAudioContext, midi: number, seed: number): AudioBuffer {
  const d = 3.4 * Math.pow(2, (midi - 57) / 20);
  const modes: ModeSpec[] = [
    { ratio: 1, amp: 1, decay: d },
    { ratio: 3.93, amp: 0.28, decay: d * 3.2 },
    { ratio: 9.24, amp: 0.06, decay: d * 7 },
    { ratio: 2.0, amp: 0.04, decay: d * 1.6 },
  ];
  return renderModal(ctx, midi, 1.5, modes, { noiseAmp: 0.12, noiseCut: 2600, noiseTau: 0.0025, attackSec: 0.0012 }, seed);
}

function renderCelesta(ctx: BaseAudioContext, midi: number, seed: number): AudioBuffer {
  const modes: ModeSpec[] = [
    { ratio: 1, amp: 1, decay: 2.1 },
    { ratio: 2, amp: 0.13, decay: 4.5 },
    { ratio: 3, amp: 0.04, decay: 8 },
    { ratio: 2.76, amp: 0.05, decay: 10 },
    { ratio: 5.4, amp: 0.025, decay: 18 },
  ];
  return renderModal(ctx, midi, 2.4, modes, { noiseAmp: 0.05, noiseCut: 3000, noiseTau: 0.002, attackSec: 0.0015 }, seed);
}

function renderHarp(ctx: BaseAudioContext, midi: number, seed: number): AudioBuffer {
  const f0 = midiToHz(midi);
  const t60 = 4.2 * Math.pow(2, -(midi - 62) / 20);
  const d1 = 6.91 / t60;
  const modes: ModeSpec[] = [];
  for (let n = 1; n <= 18; n += 1) {
    const fn = f0 * n;
    if (fn > 8000) break;
    modes.push({
      ratio: n,
      amp: Math.abs(Math.sin(Math.PI * n * 0.14)) / Math.pow(n, 1.15),
      decay: d1 * (1 + 0.28 * (n - 1)) + 3 * Math.pow(fn / 3000, 2),
    });
  }
  return renderModal(ctx, midi, 2.6, modes, { noiseAmp: 0.04, noiseCut: 3500, noiseTau: 0.002, attackSec: 0.001 }, seed);
}

function renderUprightBass(ctx: BaseAudioContext, midi: number, seed: number): AudioBuffer {
  const f0 = midiToHz(midi);
  const d1 = 6.91 / 2.3;
  const modes: ModeSpec[] = [];
  for (let n = 1; n <= 26; n += 1) {
    const fn = f0 * n;
    if (fn > 4200) break;
    modes.push({
      ratio: n,
      amp: (Math.abs(Math.sin(Math.PI * n * 0.19)) / n) / (1 + Math.pow(fn / 850, 2)),
      decay: d1 * (1 + 0.36 * (n - 1)) + 4 * Math.pow(fn / 1200, 2),
    });
  }
  // Fixed wooden body resonances (absolute Hz → ratio).
  modes.push({ ratio: 98 / f0, amp: 0.05, decay: 14 });
  modes.push({ ratio: 172 / f0, amp: 0.035, decay: 18 });
  return renderModal(ctx, midi, 2.4, modes, { noiseAmp: 0.1, noiseCut: 700, noiseTau: 0.006, attackSec: 0.003 }, seed);
}

// ---------------------------------------------------------------------------
// Wavetable ensembles: cello, string section, choir
// ---------------------------------------------------------------------------

interface Formant {
  f: number;
  bw: number;
  g: number;
}

interface EnsembleSpec {
  voices: number;
  detuneCents: number;
  vibHz: number;
  vibCents: number;
  vibDelay: number;
  vibRise: number;
  attack: number;
  formants: Formant[];
  floor: number;
  tilt: number;
  cutoff: number;
  breath: number;
  breathHz: number;
  width: number;
  scoopCents: number;
  driftCents: number;
  durSec: number;
  loopStartSec: number;
  xfadeSec: number;
}

function buildWavetable(f0: number, sr: number, spec: EnsembleSpec, rng: () => number): Float32Array {
  const table = new Float32Array(TABLE_SIZE + 1);
  const limitHz = Math.min(spec.cutoff * 1.7, sr * 0.42);
  const maxH = Math.min(TABLE_SIZE / 2 - 1, Math.floor(limitHz / f0));
  for (let h = 1; h <= maxH; h += 1) {
    const fh = h * f0;
    let formant = spec.floor;
    for (const fm of spec.formants) {
      const x = (fh - fm.f) / fm.bw;
      formant += fm.g / (1 + x * x);
    }
    const amp = (formant * Math.pow(h, -spec.tilt)) / (1 + Math.pow(fh / spec.cutoff, 6));
    if (amp < 1e-4) continue;
    const w = (TAU * h) / TABLE_SIZE;
    const c = Math.cos(w);
    const s = Math.sin(w);
    const ph = rng() * TAU;
    let re = Math.cos(ph) * amp;
    let im = Math.sin(ph) * amp;
    for (let i = 0; i < TABLE_SIZE; i += 1) {
      table[i] += im;
      const nre = re * c - im * s;
      im = re * s + im * c;
      re = nre;
    }
  }
  const pk = peakOf(table);
  for (let i = 0; i < TABLE_SIZE; i += 1) table[i] /= pk;
  table[TABLE_SIZE] = table[0];
  return table;
}

function renderEnsemble(ctx: BaseAudioContext, midi: number, spec: EnsembleSpec, seed: number): AudioBuffer {
  const sr = Math.min(ctx.sampleRate, ENSEMBLE_RATE_CAP);
  const len = Math.floor(sr * spec.durSec);
  const rng = makeRng(seed);
  const f0 = midiToHz(midi);
  const outL = new Float32Array(len);
  const outR = new Float32Array(len);
  const tableCount = Math.min(2, spec.voices);
  const tables = Array.from({ length: tableCount }, () => buildWavetable(f0, sr, spec, rng));
  const driftStep = Math.floor(sr * 0.16);
  const centsToRatio = Math.LN2 / 1200;

  for (let v = 0; v < spec.voices; v += 1) {
    const spread = spec.voices === 1 ? 0 : (v / (spec.voices - 1)) * 2 - 1;
    const detune = spread * spec.detuneCents + (rng() - 0.5) * 3;
    const pan = spread * spec.width;
    const gL = Math.cos(((pan + 1) * Math.PI) / 4);
    const gR = Math.sin(((pan + 1) * Math.PI) / 4);
    const table = tables[v % tableCount];
    const baseInc = (f0 * Math.pow(2, detune / 1200) * TABLE_SIZE) / sr;
    const vibW = (TAU * spec.vibHz * (0.92 + rng() * 0.16)) / sr;
    const vc = Math.cos(vibW);
    const vs = Math.sin(vibW);
    const vph = rng() * TAU;
    let lre = Math.cos(vph);
    let lim = Math.sin(vph);
    const startOffset = Math.floor(rng() * 0.022 * sr);
    const attackTau = spec.attack * (0.85 + rng() * 0.3);
    let ph = rng() * TABLE_SIZE;
    let driftCur = 0;
    let driftDelta = 0;
    let pressCur = 1;
    let pressDelta = 0;
    // Recursive exponentials (scoop glide and bow attack) avoid per-sample Math.exp.
    let scoop = spec.scoopCents;
    const scoopMul = Math.exp(-1 / (0.07 * sr));
    let attackRemain = 1;
    const attackMul = Math.exp(-1 / (attackTau * sr));
    const vibDelayIdx = Math.floor(spec.vibDelay * sr);
    const vibRiseInv = 1 / (spec.vibRise * sr);

    for (let i = 0; i < len; i += 1) {
      if (i % driftStep === 0) {
        const nextDrift = (rng() - 0.5) * 2 * spec.driftCents;
        driftDelta = (nextDrift - driftCur) / driftStep;
        const nextPress = 0.9 + rng() * 0.2;
        pressDelta = (nextPress - pressCur) / driftStep;
      }
      driftCur += driftDelta;
      pressCur += pressDelta;
      const nre = lre * vc - lim * vs;
      lim = lre * vs + lim * vc;
      lre = nre;
      if (i < startOffset) continue;
      const vibAmt = i <= vibDelayIdx ? 0 : Math.min(1, (i - vibDelayIdx) * vibRiseInv);
      const cents = spec.vibCents * vibAmt * lim + driftCur + scoop;
      scoop *= scoopMul;
      ph += baseInc * (1 + cents * centsToRatio);
      if (ph >= TABLE_SIZE) ph -= TABLE_SIZE;
      const idx = ph | 0;
      const frac = ph - idx;
      const smp = table[idx] + (table[idx + 1] - table[idx]) * frac;
      const env = (1 - attackRemain) * pressCur;
      attackRemain *= attackMul;
      outL[i] += smp * env * gL;
      outR[i] += smp * env * gR;
    }
  }

  if (spec.breath > 0) {
    const nz = whiteNoise(len, rng);
    biquad(nz, sr, 'bandpass', spec.breathHz, 0.9);
    biquad(nz, sr, 'lowpass', spec.cutoff, 0.7);
    for (let i = 0; i < len; i += 1) {
      const t = i / sr;
      const env = spec.breath * (Math.exp(-t / 0.09) * 2.2 + 0.35) * (1 - Math.exp(-t / 0.01));
      outL[i] += nz[i] * env;
      outR[i] += nz[Math.max(0, i - 11)] * env;
    }
  }

  const loopStartIdx = Math.floor(spec.loopStartSec * sr);
  const xfade = Math.floor(spec.xfadeSec * sr);
  bakeLoop(outL, loopStartIdx, xfade);
  bakeLoop(outR, loopStartIdx, xfade);
  return toBuffer(ctx, sr, [outL, outR], 0.82);
}

const CELLO_SPEC: EnsembleSpec = {
  voices: 2,
  detuneCents: 2.5,
  vibHz: 5.3,
  vibCents: 15,
  vibDelay: 0.28,
  vibRise: 0.45,
  attack: 0.075,
  formants: [
    { f: 220, bw: 90, g: 1.0 },
    { f: 540, bw: 160, g: 0.9 },
    { f: 1200, bw: 380, g: 0.5 },
    { f: 2800, bw: 900, g: 0.16 },
  ],
  floor: 0.1,
  tilt: 0.82,
  cutoff: 4800,
  breath: 0.035,
  breathHz: 2200,
  width: 0.22,
  scoopCents: -14,
  driftCents: 3,
  durSec: 2.3,
  loopStartSec: 1.1,
  xfadeSec: 0.35,
};

const STRINGS_SPEC: EnsembleSpec = {
  voices: 5,
  detuneCents: 7,
  vibHz: 5.5,
  vibCents: 11,
  vibDelay: 0.18,
  vibRise: 0.5,
  attack: 0.15,
  formants: [
    { f: 280, bw: 110, g: 0.8 },
    { f: 500, bw: 180, g: 1.0 },
    { f: 1200, bw: 420, g: 0.55 },
    { f: 2600, bw: 900, g: 0.42 },
  ],
  floor: 0.12,
  tilt: 0.95,
  cutoff: 5600,
  breath: 0.02,
  breathHz: 3200,
  width: 0.8,
  scoopCents: -6,
  driftCents: 4,
  durSec: 2.2,
  loopStartSec: 1.0,
  xfadeSec: 0.32,
};

const CHOIR_SPEC: EnsembleSpec = {
  voices: 4,
  detuneCents: 10,
  vibHz: 4.6,
  vibCents: 8,
  vibDelay: 0.35,
  vibRise: 0.6,
  attack: 0.32,
  formants: [
    { f: 650, bw: 110, g: 1.0 },
    { f: 1080, bw: 140, g: 0.72 },
    { f: 2550, bw: 220, g: 0.32 },
    { f: 3300, bw: 280, g: 0.16 },
  ],
  floor: 0.03,
  tilt: 1.2,
  cutoff: 4200,
  breath: 0.025,
  breathHz: 1100,
  width: 0.85,
  scoopCents: 0,
  driftCents: 5,
  durSec: 2.8,
  loopStartSec: 1.4,
  xfadeSec: 0.4,
};

// ---------------------------------------------------------------------------
// Drums & percussion
// ---------------------------------------------------------------------------

interface KickSpec {
  fStart: number;
  fEnd: number;
  pitchTau: number;
  ampTau: number;
  click: number;
  sat: number;
  durSec: number;
  sub: number;
}

function renderKick(ctx: BaseAudioContext, spec: KickSpec, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * spec.durSec);
  const out = new Float32Array(len);
  const nz = whiteNoise(Math.floor(sr * 0.01), makeRng(seed));
  biquad(nz, sr, 'highpass', 2500, 0.7);
  let phase = 0;
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    const f = spec.fEnd + (spec.fStart - spec.fEnd) * Math.exp(-t / spec.pitchTau);
    phase += (TAU * f) / sr;
    const ampEnv = t < 0.0015 ? t / 0.0015 : Math.exp(-(t - 0.0015) / spec.ampTau);
    const body = Math.sin(phase) * ampEnv;
    const sub = Math.sin(phase * 0.5) * Math.exp(-t / (spec.ampTau * 1.4)) * spec.sub * (1 - Math.exp(-t / 0.01));
    let click = 0;
    if (i < nz.length) click += nz[i] * Math.exp(-t / 0.0011) * spec.click;
    click += Math.sin(TAU * 1650 * t) * Math.exp(-t / 0.0035) * spec.click * 0.35;
    out[i] = Math.tanh(spec.sat * (body + sub + click)) / Math.tanh(spec.sat);
  }
  fadeEdges(out, sr, 0, 0.04);
  return toBuffer(ctx, sr, [out], 0.95);
}

function renderSnare(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.45);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'highpass', 1100, 0.7);
  biquad(nz, sr, 'lowpass', 9500, 0.7);
  const out = new Float32Array(len);
  let ph1 = 0;
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    ph1 += (TAU * (176 + 30 * Math.exp(-t / 0.02))) / sr;
    const tone = Math.sin(ph1) * Math.exp(-t / 0.055) * 0.55 + Math.sin(TAU * 332 * t) * Math.exp(-t / 0.035) * 0.25;
    const wires = nz[i] * Math.exp(-t / 0.1) * 0.62;
    const snap = nz[i] * Math.exp(-t / 0.004) * 0.5;
    out[i] = Math.tanh(1.3 * (tone + wires + snap));
  }
  fadeEdges(out, sr, 0.0005, 0.05);
  return toBuffer(ctx, sr, [out], 0.9);
}

function renderClap(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.38);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'bandpass', 1250, 1.1);
  biquad(nz, sr, 'highpass', 600, 0.7);
  const out = new Float32Array(len);
  const bursts = [0, 0.009, 0.019];
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    let env = 0;
    for (const b of bursts) if (t >= b) env += Math.exp(-(t - b) / 0.0035);
    if (t >= 0.028) env += Math.exp(-(t - 0.028) / 0.085) * 1.1;
    out[i] = nz[i] * env;
  }
  fadeEdges(out, sr, 0.0003, 0.05);
  return toBuffer(ctx, sr, [out], 0.85);
}

function renderRim(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.16);
  const out = new Float32Array(len);
  addPartial(out, sr, 510, 0.6, 42);
  addPartial(out, sr, 1180, 0.36, 70);
  addPartial(out, sr, 1870, 0.22, 95);
  addPartial(out, sr, 3050, 0.1, 150);
  const nz = whiteNoise(Math.floor(sr * 0.006), makeRng(seed));
  biquad(nz, sr, 'highpass', 2000, 0.7);
  for (let i = 0; i < nz.length; i += 1) out[i] += nz[i] * Math.exp(-i / sr / 0.0009) * 0.6;
  fadeEdges(out, sr, 0.0002, 0.03);
  return toBuffer(ctx, sr, [out], 0.85);
}

function metallic(len: number, sr: number, freqs: number[]): Float32Array {
  const out = new Float32Array(len);
  for (const f of freqs) {
    const inc = f / sr;
    let ph = 0;
    for (let i = 0; i < len; i += 1) {
      ph += inc;
      if (ph >= 1) ph -= 1;
      out[i] += ph < 0.5 ? 0.16 : -0.16;
    }
  }
  return out;
}

const HAT_FREQS = [205.3, 304.4, 369.6, 522.7, 540.0, 800.0].map((f) => f * 1.7);

function renderHat(ctx: BaseAudioContext, tau: number, durSec: number, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * durSec);
  const metal = metallic(len, sr, HAT_FREQS);
  const nz = whiteNoise(len, makeRng(seed));
  for (let i = 0; i < len; i += 1) metal[i] = metal[i] * 0.6 + nz[i] * 0.4;
  biquad(metal, sr, 'highpass', 6800, 0.7);
  biquad(metal, sr, 'highpass', 6800, 0.7);
  biquad(metal, sr, 'lowpass', 13500, 0.7);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    metal[i] *= (t < 0.0008 ? t / 0.0008 : 1) * Math.exp(-t / tau);
  }
  fadeEdges(metal, sr, 0, Math.min(0.06, durSec * 0.3));
  return toBuffer(ctx, sr, [metal], 0.8);
}

function renderShaker(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.13);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'bandpass', 6400, 0.9);
  biquad(nz, sr, 'lowpass', 11000, 0.7);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    const g1 = (1 - Math.exp(-t / 0.006)) * Math.exp(-t / 0.03);
    const g2 = t > 0.024 ? Math.exp(-(t - 0.024) / 0.022) * 0.45 : 0;
    nz[i] *= g1 + g2;
  }
  fadeEdges(nz, sr, 0, 0.02);
  return toBuffer(ctx, sr, [nz], 0.75);
}

function renderRide(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 1.7);
  const metal = metallic(len, sr, [312, 467, 589, 731, 853, 1027, 1265].map((f) => f * 2.3));
  const nz = whiteNoise(len, makeRng(seed));
  for (let i = 0; i < len; i += 1) metal[i] = metal[i] * 0.5 + nz[i] * 0.35;
  biquad(metal, sr, 'bandpass', 6200, 0.6);
  biquad(metal, sr, 'lowpass', 11000, 0.7);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    metal[i] *= Math.exp(-t / 0.55) * (0.55 + 0.45 * Math.exp(-t / 0.04));
  }
  addPartial(metal, sr, 762, 0.05, 2.6);
  addPartial(metal, sr, 1134, 0.035, 3.4);
  const tick = whiteNoise(Math.floor(sr * 0.004), makeRng(seed + 1));
  biquad(tick, sr, 'highpass', 4000, 0.7);
  for (let i = 0; i < tick.length; i += 1) metal[i] += tick[i] * Math.exp(-i / sr / 0.0007) * 0.5;
  fadeEdges(metal, sr, 0, 0.2);
  return toBuffer(ctx, sr, [metal], 0.75);
}

function renderBrushTap(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.26);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'bandpass', 3400, 0.6);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    nz[i] = nz[i] * (1 - Math.exp(-t / 0.002)) * Math.exp(-t / 0.055) + Math.sin(TAU * 195 * t) * Math.exp(-t / 0.045) * 0.18;
  }
  fadeEdges(nz, sr, 0, 0.04);
  return toBuffer(ctx, sr, [nz], 0.8);
}

function renderBrushSwish(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.55);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'bandpass', 4200, 0.55);
  biquad(nz, sr, 'lowpass', 9000, 0.7);
  for (let i = 0; i < len; i += 1) {
    const p = i / len;
    const swirl = 0.8 + 0.2 * Math.sin(TAU * 7 * p);
    nz[i] *= Math.pow(Math.sin(Math.PI * Math.pow(p, 0.7)), 1.4) * swirl;
  }
  return toBuffer(ctx, sr, [nz], 0.7);
}

function renderCrash(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 2.0);
  const chs = [0, 1].map((ch) => {
    const metal = metallic(len, sr, [340, 503, 611, 789, 917, 1381].map((f) => f * (2.1 + ch * 0.07)));
    const nz = whiteNoise(len, makeRng(seed + ch * 101));
    for (let i = 0; i < len; i += 1) metal[i] = metal[i] * 0.45 + nz[i] * 0.55;
    biquad(metal, sr, 'highpass', 520, 0.7);
    biquad(metal, sr, 'lowpass', 11500, 0.7);
    for (let i = 0; i < len; i += 1) {
      const t = i / sr;
      metal[i] *= (t < 0.002 ? t / 0.002 : 1) * Math.exp(-t / 0.85) * (0.7 + 0.3 * Math.exp(-t / 0.08));
    }
    fadeEdges(metal, sr, 0, 0.3);
    return metal;
  });
  return toBuffer(ctx, sr, chs, 0.8);
}

function reverseOf(ctx: BaseAudioContext, buf: AudioBuffer, durSec: number): AudioBuffer {
  const sr = buf.sampleRate;
  const len = Math.min(buf.length, Math.floor(durSec * sr));
  const chs: Float32Array[] = [];
  for (let c = 0; c < buf.numberOfChannels; c += 1) {
    const src = buf.getChannelData(c);
    const out = new Float32Array(len);
    for (let i = 0; i < len; i += 1) out[i] = src[len - 1 - i];
    fadeEdges(out, sr, 0.12, 0.004);
    chs.push(out);
  }
  return toBuffer(ctx, sr, chs, 0.8);
}

function renderSubBoom(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 1.8);
  const out = new Float32Array(len);
  const nz = whiteNoise(Math.floor(sr * 0.08), makeRng(seed));
  biquad(nz, sr, 'lowpass', 900, 0.7);
  let ph = 0;
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    ph += (TAU * (34 + 40 * Math.exp(-t / 0.35))) / sr;
    const env = (1 - Math.exp(-t / 0.004)) * Math.exp(-t / 0.7);
    let s = Math.sin(ph) * env;
    if (i < nz.length) s += nz[i] * Math.exp(-t / 0.018) * 0.5;
    out[i] = Math.tanh(1.6 * s);
  }
  fadeEdges(out, sr, 0, 0.2);
  return toBuffer(ctx, sr, [out], 0.95);
}

// ---------------------------------------------------------------------------
// Foley
// ---------------------------------------------------------------------------

function renderKeycap(ctx: BaseAudioContext, isDown: boolean, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * (isDown ? 0.24 : 0.14));
  const rng = makeRng(seed);
  const body = new Float32Array(len);
  const start = Math.floor(sr * (isDown ? 0.0016 : 0.0006));
  if (isDown) {
    // Lubed PBT bottom-out: deep case/plate "thock" + desk thud, very little spring ping.
    addPartial(body, sr, 298, 0.55, 34, start);
    addPartial(body, sr, 452, 0.42, 48, start);
    addPartial(body, sr, 706, 0.24, 80, start);
    addPartial(body, sr, 1420, 0.1, 160, start);
    addPartial(body, sr, 92, 0.32, 26, start);
    addPartial(body, sr, 3380, 0.008, 22, start);
  } else {
    // Stem top-out "clack": brighter, quicker.
    addPartial(body, sr, 410, 0.22, 52, start);
    addPartial(body, sr, 880, 0.3, 85, start);
    addPartial(body, sr, 1650, 0.22, 125, start);
    addPartial(body, sr, 2620, 0.1, 190, start);
  }
  const cav = whiteNoise(Math.floor(sr * 0.04), rng);
  biquad(cav, sr, 'bandpass', isDown ? 1100 : 2100, 2.6);
  const tick = whiteNoise(Math.floor(sr * 0.006), rng);
  biquad(tick, sr, 'highpass', 3000, 0.7);
  const outL = new Float32Array(len);
  const outR = new Float32Array(len);
  const tickTau = isDown ? 0.0007 : 0.0006;
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    let s = body[i];
    if (i < cav.length && i >= start) s += cav[i] * Math.exp(-(t - start / sr) / 0.01) * (isDown ? 0.28 : 0.22);
    if (i < tick.length) s += tick[i] * Math.exp(-t / tickTau) * (isDown ? 0.32 : 0.36);
    outL[i] = s;
  }
  // Tiny inter-channel delay (≈0.15 ms) for a natural close stereo image.
  const d = Math.max(1, Math.floor(sr * 0.00015));
  for (let i = 0; i < len; i += 1) outR[i] = (i >= d ? outL[i - d] : 0) * 0.96;
  fadeEdges(outL, sr, 0, 0.03);
  fadeEdges(outR, sr, 0, 0.03);
  return toBuffer(ctx, sr, [outL, outR], isDown ? 0.9 : 0.75);
}

function renderTicketPunch(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.32);
  const rng = makeRng(seed);
  const out = new Float32Array(len);
  addPartial(out, sr, 140, 0.4, 45);
  addPartial(out, sr, 2350, 0.07, 16);
  addPartial(out, sr, 3720, 0.04, 24);
  const snap = whiteNoise(len, rng);
  biquad(snap, sr, 'highpass', 2800, 0.7);
  const second = Math.floor(sr * 0.018);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    let env = Math.exp(-t / 0.003) * 0.6;
    if (i >= second) env += Math.exp(-(i - second) / sr / 0.0025) * 0.35;
    out[i] += snap[i] * env;
  }
  fadeEdges(out, sr, 0.0002, 0.05);
  return toBuffer(ctx, sr, [out], 0.85);
}

function renderPrinterTick(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.05);
  const out = new Float32Array(len);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'highpass', 3500, 0.7);
  [0, 0.006, 0.012].forEach((at, k) => {
    const s0 = Math.floor(at * sr);
    const g = 1 - k * 0.28;
    addPartial(out, sr, 2240, 0.25 * g, 260, s0);
    addPartial(out, sr, 3870, 0.1 * g, 420, s0);
    for (let i = s0; i < Math.min(len, s0 + Math.floor(sr * 0.003)); i += 1) {
      out[i] += nz[i] * Math.exp(-(i - s0) / sr / 0.0005) * 0.5 * g;
    }
  });
  fadeEdges(out, sr, 0, 0.01);
  return toBuffer(ctx, sr, [out], 0.7);
}

function renderPaperTear(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.46);
  const rng = makeRng(seed);
  const crack = new Float32Array(len);
  // Fibre micro-crackle: an impulse train whose density follows the rip speed.
  let pos = 0;
  while (pos < len) {
    const p = pos / len;
    const density = 380 + 1500 * Math.sin(Math.PI * Math.min(1, p * 1.25));
    pos += Math.max(1, Math.floor((sr / density) * (0.3 + rng() * 1.4)));
    if (pos < len) crack[pos] += (rng() * 2 - 1) * (0.5 + rng() * 0.5);
  }
  const fibre = new Float32Array(crack);
  biquad(crack, sr, 'bandpass', 2900, 0.8);
  biquad(fibre, sr, 'bandpass', 950, 1.1);
  const hiss = whiteNoise(len, rng);
  biquad(hiss, sr, 'bandpass', 4200, 0.7);
  const outL = new Float32Array(len);
  const outR = new Float32Array(len);
  for (let i = 0; i < len; i += 1) {
    const p = i / len;
    const env = Math.sin(Math.min(1, p / 0.08) * (Math.PI / 2)) * Math.pow(1 - p, 1.2);
    const s = (crack[i] * 1.3 + fibre[i] * 0.9 + hiss[i] * 0.08) * env;
    outL[i] = s * (1 - p * 0.6);
    outR[i] = s * (0.4 + p * 0.6);
  }
  return toBuffer(ctx, sr, [outL, outR], 0.75);
}

function renderGlassShimmer(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.95);
  const rng = makeRng(seed);
  const outL = new Float32Array(len);
  const outR = new Float32Array(len);
  const ratios = [1, 2.32, 4.25, 6.63];
  const amps = [0.5, 0.25, 0.12, 0.06];
  const phases = ratios.map(() => 0);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    const f0 = 1320 * (1 + 0.5 * (1 - Math.exp(-t / 0.35)));
    const env = (1 - Math.exp(-t / 0.035)) * Math.exp(-t / 0.32);
    let s = 0;
    for (let k = 0; k < ratios.length; k += 1) {
      phases[k] += (TAU * f0 * ratios[k]) / sr;
      s += Math.sin(phases[k]) * amps[k] * Math.exp(-t * k * 1.5);
    }
    outL[i] = s * env;
    outR[i] = s * env;
  }
  // Sparkling glass grains scattered across the stereo field.
  for (let g = 0; g < 18; g += 1) {
    const at = Math.floor(rng() * len * 0.8);
    const freq = 4000 + rng() * 5000;
    const amp = 0.08 * (1 - at / len);
    const pan = rng();
    addPartial(outL, sr, freq, amp * (1 - pan), 40, at);
    addPartial(outR, sr, freq, amp * pan, 40, at);
  }
  fadeEdges(outL, sr, 0.002, 0.1);
  fadeEdges(outR, sr, 0.002, 0.1);
  return toBuffer(ctx, sr, [outL, outR], 0.7);
}

function renderPianoMechanism(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * 0.09);
  const nz = whiteNoise(len, makeRng(seed));
  biquad(nz, sr, 'lowpass', 1400, 0.7);
  for (let i = 0; i < len; i += 1) {
    const t = i / sr;
    nz[i] = nz[i] * (1 - Math.exp(-t / 0.002)) * Math.exp(-t / 0.008) + Math.sin(TAU * 142 * t) * Math.exp(-t / 0.014) * 0.35;
  }
  fadeEdges(nz, sr, 0, 0.02);
  return toBuffer(ctx, sr, [nz], 0.8);
}

function renderRoomAir(ctx: BaseAudioContext, seed: number): AudioBuffer {
  const sr = Math.min(ctx.sampleRate, AIR_RATE_CAP);
  const len = Math.floor(sr * 3.0);
  const xfade = Math.floor(sr * 0.5);
  const rng = makeRng(seed);
  const chs = [0, 1].map(() => {
    // Paul Kellet pink noise → warm low-passed room tone.
    const out = new Float32Array(len);
    let b0 = 0;
    let b1 = 0;
    let b2 = 0;
    for (let i = 0; i < len; i += 1) {
      const w = rng() * 2 - 1;
      b0 = 0.99765 * b0 + w * 0.099046;
      b1 = 0.963 * b1 + w * 0.2965164;
      b2 = 0.57 * b2 + w * 1.0526913;
      out[i] = (b0 + b1 + b2 + w * 0.1848) * 0.12;
    }
    biquad(out, sr, 'lowpass', 1900, 0.6);
    biquad(out, sr, 'highpass', 70, 0.7);
    // Sparse, soft vinyl dust ticks (no hiss).
    const ticks = new Float32Array(len);
    for (let k = 0; k < 7; k += 1) {
      const at = Math.floor(rng() * (len - 64));
      ticks[at] = (rng() * 2 - 1) * 0.6;
    }
    biquad(ticks, sr, 'bandpass', 2400, 1.4);
    for (let i = 0; i < len; i += 1) out[i] += ticks[i];
    bakeLoop(out, xfade, xfade);
    return out;
  });
  return toBuffer(ctx, sr, chs, 0.5);
}

// ---------------------------------------------------------------------------
// Bank assembly: lazily rendered, cached per BaseAudioContext
// ---------------------------------------------------------------------------

class LazyZone implements SampleZone {
  readonly rootMidi: number;
  readonly loopStart: number;
  readonly loopEnd: number;
  private readonly render: () => AudioBuffer;
  private rendered: AudioBuffer | null = null;

  constructor(rootMidi: number, loopStart: number, loopEnd: number, render: () => AudioBuffer) {
    this.rootMidi = rootMidi;
    this.loopStart = loopStart;
    this.loopEnd = loopEnd;
    this.render = render;
  }

  get buffer(): AudioBuffer {
    if (!this.rendered) this.rendered = this.render();
    return this.rendered;
  }
}

interface BankEntry {
  bank: AcousticSampleBank;
  /** Render thunks in playback-priority order (first needed first). */
  warmers: Array<() => void>;
  next: number;
}

function once<T>(make: () => T): () => T {
  let value: T | undefined;
  return () => {
    if (value === undefined) value = make();
    return value;
  };
}

function buildBank(ctx: BaseAudioContext): BankEntry {
  const modalZones = (roots: number[], seed: number, render: (c: BaseAudioContext, m: number, s: number) => AudioBuffer) =>
    roots.map((m, i) => new LazyZone(m, 0, 0, () => render(ctx, m, seed + i * 31)));
  const ensembleZones = (roots: number[], spec: EnsembleSpec, seed: number) => {
    const sr = Math.min(ctx.sampleRate, ENSEMBLE_RATE_CAP);
    const loopStart = Math.floor(spec.loopStartSec * sr) / sr;
    const loopEnd = Math.floor(spec.durSec * sr) / sr;
    return roots.map((m, i) => new LazyZone(m, loopStart, loopEnd, () => renderEnsemble(ctx, m, spec, seed + i * 31)));
  };

  // Piano zones every 5–7 semitones: no note is ever transposed more than 3.5 semitones.
  const pianoDurations: Record<number, number> = { 33: 4.2, 38: 4.6, 45: 4.4, 50: 4.2, 57: 3.8, 62: 3.4, 69: 3.0, 74: 2.6, 81: 2.2 };
  const feltPiano = Object.entries(pianoDurations).map(([key, dur]) => {
    const m = Number(key);
    return new LazyZone(m, 0, 0, () => renderFeltPiano(ctx, m, dur, 1100 + m));
  });
  const rhodes = modalZones([50, 57, 64, 71, 78], 2100, renderRhodes);
  const marimba = modalZones([57, 64, 71, 78, 85], 2200, renderMarimba);
  const celesta = modalZones([69, 76, 83, 90], 2300, renderCelesta);
  const harp = modalZones([60, 67, 74, 81, 88], 2400, renderHarp);
  const uprightBass = modalZones([31, 38, 45, 52], 2500, renderUprightBass);
  const cello = ensembleZones([38, 45, 52, 59, 66], CELLO_SPEC, 2600);
  const strings = ensembleZones([50, 57, 64, 71, 78, 85], STRINGS_SPEC, 2700);
  const choir = ensembleZones([50, 57, 64, 71], CHOIR_SPEC, 2800);

  const keycapDown = once(() => renderKeycap(ctx, true, 3001));
  const keycapUp = once(() => renderKeycap(ctx, false, 3002));
  const pianoMechanism = once(() => renderPianoMechanism(ctx, 3003));
  const roomAir = once(() => renderRoomAir(ctx, 3004));
  const kickDeep = once(() =>
    renderKick(ctx, { fStart: 150, fEnd: 47, pitchTau: 0.032, ampTau: 0.26, click: 0.35, sat: 1.5, durSec: 0.6, sub: 0.1 }, 3010)
  );
  const kickDrop = once(() =>
    renderKick(ctx, { fStart: 175, fEnd: 44, pitchTau: 0.04, ampTau: 0.34, click: 0.55, sat: 2.0, durSec: 0.75, sub: 0.18 }, 3011)
  );
  const kickSoft = once(() =>
    renderKick(ctx, { fStart: 92, fEnd: 50, pitchTau: 0.028, ampTau: 0.13, click: 0.06, sat: 1.1, durSec: 0.4, sub: 0 }, 3012)
  );
  const snare = once(() => renderSnare(ctx, 3013));
  const clap = once(() => renderClap(ctx, 3014));
  const rim = once(() => renderRim(ctx, 3015));
  const hatClosed = once(() => renderHat(ctx, 0.024, 0.14, 3016));
  const hatOpen = once(() => renderHat(ctx, 0.24, 0.7, 3017));
  const shaker = once(() => renderShaker(ctx, 3018));
  const ride = once(() => renderRide(ctx, 3019));
  const brushTap = once(() => renderBrushTap(ctx, 3020));
  const brushSwish = once(() => renderBrushSwish(ctx, 3021));
  const crash = once(() => renderCrash(ctx, 3022));
  const reverseCrash = once(() => reverseOf(ctx, crash(), 1.6));
  const subBoom = once(() => renderSubBoom(ctx, 3023));
  const ticketPunch = once(() => renderTicketPunch(ctx, 3030));
  const printerTick = once(() => renderPrinterTick(ctx, 3031));
  const paperTear = once(() => renderPaperTear(ctx, 3032));
  const glassShimmer = once(() => renderGlassShimmer(ctx, 3033));

  const touchZones = (zones: readonly SampleZone[], order: number[]) => order.map((idx) => () => void zones[idx].buffer);
  const warmers: Array<() => void> = [
    keycapDown,
    keycapUp,
    ...touchZones(feltPiano, [5, 6, 4, 7, 3, 2, 1, 8, 0]),
    ...touchZones(cello, [1, 2, 0, 3, 4]),
    ...touchZones(celesta, [1, 2, 0, 3]),
    ...touchZones(harp, [2, 1, 3, 0, 4]),
    ...touchZones(strings, [2, 3, 1, 4, 0, 5]),
    pianoMechanism,
    roomAir,
    ...touchZones(marimba, [1, 2, 0, 3, 4]),
    kickDeep,
    rim,
    shaker,
    hatClosed,
    hatOpen,
    snare,
    clap,
    ...touchZones(rhodes, [1, 2, 0, 3, 4]),
    ...touchZones(uprightBass, [1, 0, 2, 3]),
    ride,
    brushTap,
    brushSwish,
    kickSoft,
    kickDrop,
    crash,
    reverseCrash,
    subBoom,
    ...touchZones(choir, [1, 2, 0, 3]),
    ticketPunch,
    printerTick,
    paperTear,
    glassShimmer,
  ];

  const bank: AcousticSampleBank = {
    feltPiano,
    rhodes,
    marimba,
    celesta,
    harp,
    uprightBass,
    cello,
    strings,
    choir,
    get kickDeep() {
      return kickDeep();
    },
    get kickDrop() {
      return kickDrop();
    },
    get kickSoft() {
      return kickSoft();
    },
    get snare() {
      return snare();
    },
    get clap() {
      return clap();
    },
    get rim() {
      return rim();
    },
    get hatClosed() {
      return hatClosed();
    },
    get hatOpen() {
      return hatOpen();
    },
    get shaker() {
      return shaker();
    },
    get ride() {
      return ride();
    },
    get brushTap() {
      return brushTap();
    },
    get brushSwish() {
      return brushSwish();
    },
    get crash() {
      return crash();
    },
    get reverseCrash() {
      return reverseCrash();
    },
    get subBoom() {
      return subBoom();
    },
    get keycapDown() {
      return keycapDown();
    },
    get keycapUp() {
      return keycapUp();
    },
    get ticketPunch() {
      return ticketPunch();
    },
    get printerTick() {
      return printerTick();
    },
    get paperTear() {
      return paperTear();
    },
    get glassShimmer() {
      return glassShimmer();
    },
    get pianoMechanism() {
      return pianoMechanism();
    },
    get roomAir() {
      return roomAir();
    },
  };
  return { bank, warmers, next: 0 };
}

const bankCache = new WeakMap<BaseAudioContext, BankEntry>();

function bankEntry(ctx: BaseAudioContext): BankEntry {
  let entry = bankCache.get(ctx);
  if (!entry) {
    entry = buildBank(ctx);
    bankCache.set(ctx, entry);
  }
  return entry;
}

/**
 * Returns the context's sample bank. Creation is instant: every instrument
 * renders on first use (or earlier via warmAcousticSampleBank) and is cached.
 */
export function getOrCreateAcousticSampleBank(ctx: BaseAudioContext): AcousticSampleBank {
  return bankEntry(ctx).bank;
}

/**
 * Renders pending instruments in playback-priority order until `budgetMs`
 * elapses (each step is a single zone or one-shot, ≤ ~12 ms). Returns true once
 * the whole bank is rendered. Call repeatedly from idle slices to keep the main
 * thread responsive, or with Infinity before scheduling an export.
 */
export function warmAcousticSampleBank(ctx: BaseAudioContext, budgetMs: number): boolean {
  const entry = bankEntry(ctx);
  const started = performance.now();
  while (entry.next < entry.warmers.length) {
    entry.warmers[entry.next]();
    entry.next += 1;
    if (performance.now() - started >= budgetMs) break;
  }
  return entry.next >= entry.warmers.length;
}
