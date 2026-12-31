/**
 * 《回车之后 · AFTER ENTER》 - original score and studio mix engine.
 *
 * Leitmotif (D minor, 8 bars, pickup on the 5th):
 *   A | D— C A— | ·F G A B♭ A G | C— B♭ G— | F E F A— |
 *       D— F E D C | D—— C B♭ | A— B♭ G C | A G E D— ·A
 * Its opening cell (5 → 1 → ♭7 → 5) recurs in every movement; in `identity`
 * the same diatonic steps are mapped to D major so the theme returns radiant.
 *
 * Signal flow (identical for the live engine and the exported highlight reel):
 *   voices → per-section gain → channel strip (level, sidechain duck, sends)
 *     → music bus (tape saturation) ─┐
 *     → stereo hall (HPF 180 Hz → 22 ms pre-delay → velvet-noise hall IR
 *       with early reflections and air absorption → 7.2 kHz LPF) ─┤
 *     → tempo-synced ping-pong tape delay ─┤
 *   foley bus ─────────────────────────────┤
 *   master: 28 Hz rumble HPF → low shelf → mud dip → 10 kHz air shelf
 *     → glue compressor → limiter (-6 dB, knee 12, 6:1) → trim → -0.6 dBFS ceiling
 */
import type { AfterEnterSceneId, SignatureSlot } from './storyModel';
import {
  getOrCreateAcousticSampleBank,
  makeRng,
  midiToHz,
  pickZone,
  warmAcousticSampleBank,
  type AcousticSampleBank,
  type SampleZone,
} from './acousticSamples';

export type AudioMode = 'full' | 'sfx' | 'mute';

export interface AudioEnergy {
  bass: number;
  mid: number;
  high: number;
  overall: number;
  active: boolean;
}

// ---------------------------------------------------------------------------
// Harmony & leitmotif
// ---------------------------------------------------------------------------

type ScaleMode = 'minor' | 'major';

const SCALE_STEPS: Record<ScaleMode, readonly number[]> = {
  minor: [0, 2, 3, 5, 7, 8, 10],
  major: [0, 2, 4, 5, 7, 9, 11],
};
const D4 = 62;

/** Diatonic step (0 = D4) → MIDI note in D minor or D major. */
function stepToMidi(step: number, mode: ScaleMode, alt = 0): number {
  const octave = Math.floor(step / 7);
  return D4 + octave * 12 + SCALE_STEPS[mode][step - octave * 7] + alt;
}

/** [beat, length in beats, diatonic step (0 = D4), velocity, chromatic alteration] */
type NoteEvent = readonly [number, number, number, number, number?];
type Phrase = readonly NoteEvent[];
/** [beat, length in beats, MIDI note, velocity] */
type MidiEvent = readonly [number, number, number, number];

interface Chord {
  bass: number;
  notes: readonly number[];
  /** Beat inside the bar where the chord starts. */
  at: number;
}
type Progression = readonly (readonly Chord[])[];

function chord(bass: number, notes: readonly number[], at = 0): Chord {
  return { bass, notes, at };
}

function chordAt(chords: readonly Chord[], beat: number): Chord {
  let current = chords[0];
  for (const c of chords) if (c.at <= beat) current = c;
  return current;
}

const THEME: readonly Phrase[] = [
  [[0, 1.5, 7, 0.82], [1.5, 0.5, 6, 0.6], [2, 2, 4, 0.7]],
  [[0.5, 0.5, 2, 0.5], [1, 0.5, 3, 0.56], [1.5, 0.5, 4, 0.62], [2, 1, 5, 0.74], [3, 0.5, 4, 0.6], [3.5, 0.5, 3, 0.58]],
  [[0, 1.5, 6, 0.8], [1.5, 0.5, 5, 0.6], [2, 2, 3, 0.66]],
  [[0, 1, 2, 0.6], [1, 0.5, 1, 0.52], [1.5, 0.5, 2, 0.58], [2, 2, 4, 0.72]],
  [[0, 1.5, 7, 0.86], [1.5, 0.5, 9, 0.8], [2, 1, 8, 0.74], [3, 0.5, 7, 0.64], [3.5, 0.5, 6, 0.6]],
  [[0, 2, 7, 0.8], [2, 1, 6, 0.66], [3, 1, 5, 0.62]],
  [[0, 1.5, 4, 0.7], [1.5, 0.5, 5, 0.6], [2, 1, 3, 0.62], [3, 1, 6, 0.74]],
  [[0, 1, 4, 0.66], [1, 0.5, 3, 0.56], [1.5, 0.5, 1, 0.52], [2, 1.5, 0, 0.6], [3.5, 0.5, 4, 0.55]],
];
/** Drop bar 4 over Am11: E D E A instead of F E F A. */
const THEME_DROP_BAR4: Phrase = [[0, 1, 1, 0.62], [1, 0.5, 0, 0.52], [1.5, 0.5, 1, 0.58], [2, 2, 4, 0.74]];
/** Nocturne cadence over A7: the phrase hangs on the leading tone C♯. */
const THEME_NOCTURNE_BAR8: Phrase = [[0, 1, 4, 0.6], [1, 0.5, 3, 0.5], [1.5, 0.5, 1, 0.48], [2, 2, 0, 0.5, -1]];

const OVERTURE_FRAGMENTS: readonly Phrase[] = [
  [[0.5, 1, 4, 0.42], [1.5, 2.5, 7, 0.5]],
  [[0, 1.5, 6, 0.44], [2, 2, 4, 0.4]],
  [[1, 1, 2, 0.4], [2, 1, 1, 0.36], [3, 1, 0, 0.4]],
  [[2.5, 1.5, 4, 0.32]],
];

/** Playful marimba hook (guess_lead) built from the theme cell, syncopated. */
const GUESS_HOOK: readonly Phrase[] = [
  [[0, 0.5, 6, 0.7], [0.5, 0.5, 9, 0.8], [1.5, 0.5, 8, 0.66], [2, 0.75, 6, 0.7], [3, 0.5, 4, 0.6], [3.5, 0.5, 6, 0.62]],
  [[0.5, 0.5, 8, 0.66], [1, 0.5, 7, 0.7], [1.5, 1, 8, 0.72], [3, 0.5, 7, 0.58], [3.5, 0.5, 4, 0.56]],
  [[0, 0.75, 3, 0.66], [1, 0.5, 4, 0.62], [1.5, 0.5, 3, 0.56], [2, 1, 1, 0.64], [3.5, 0.5, 3, 0.56]],
  [[0, 0.5, 6, 0.66], [0.5, 0.5, 8, 0.7], [1, 1, 7, 0.68], [2, 1.5, 9, 0.76], [3.5, 0.5, 7, 0.58]],
];

const AFTER_MELODY: readonly Phrase[] = [
  [[0, 1.5, 7, 0.6], [1.5, 0.5, 6, 0.5], [2, 2, 4, 0.55]],
  [[0.5, 0.5, 2, 0.42], [1, 0.5, 3, 0.46], [1.5, 0.5, 4, 0.5], [2, 2, 5, 0.55]],
  [[0, 1, 4, 0.46], [1, 3, 7, 0.5]],
];

/** Solo cello counter-melody for the nocturne. */
const CELLO_COUNTER: readonly (readonly MidiEvent[])[] = [
  [[0, 2, 53, 0.5], [2, 2, 57, 0.55]],
  [[0, 3, 58, 0.58], [3, 1, 57, 0.5]],
  [[0, 2, 53, 0.52], [2, 1, 52, 0.48], [3, 1, 53, 0.5]],
  [[0, 2, 50, 0.5], [2, 2, 49, 0.55]],
  [[0, 1, 50, 0.48], [1, 1, 53, 0.52], [2, 2, 57, 0.58]],
  [[0, 2, 55, 0.55], [2, 2, 58, 0.6]],
  [[0, 3, 57, 0.58], [3, 1, 55, 0.5]],
  [[0, 2, 52, 0.52], [2, 2, 49, 0.5]],
];

const OVERTURE_CHORDS: Progression = [
  [chord(38, [53, 57, 60, 64])],
  [chord(34, [53, 57, 62, 65])],
  [chord(38, [53, 57, 60, 64])],
  [chord(34, [50, 57, 60, 65])],
];
const FIRST_LIGHT_CHORDS: Progression = [
  [chord(38, [57, 62, 65, 69])], // Dm
  [chord(34, [57, 62, 65, 69])], // B♭maj7
  [chord(36, [57, 60, 64, 67])], // C6
  [chord(38, [53, 57, 60, 64])], // Dm9
];
const SCALE_CHORDS: Progression = [
  [chord(38, [57, 62, 65, 69])], // Dm
  [chord(41, [57, 60, 65, 69])], // F
  [chord(36, [55, 60, 64, 67])], // C
  [chord(34, [53, 58, 62, 65])], // B♭
];
const SCALE_OSTINATO: readonly (readonly number[])[] = [
  [50, 57, 62, 65],
  [53, 57, 60, 65],
  [48, 55, 60, 64],
  [46, 53, 58, 62],
];
const GUESS_CHORDS: Progression = [
  [chord(41, [57, 60, 64, 65])], // Fmaj7
  [chord(43, [55, 59, 62, 64])], // G6
  [chord(40, [52, 55, 59, 62])], // Em7
  [chord(45, [55, 60, 64, 67]), chord(38, [53, 57, 60, 65], 2)], // Am7 | Dm7
];
const REMEMBER_CHORDS: Progression = [
  [chord(34, [41, 50, 57])], // B♭maj7
  [chord(31, [38, 46, 57])], // Gm9
  [chord(38, [45, 53, 64])], // Dm9
  [chord(33, [40, 50, 55]), chord(33, [40, 49, 55], 2)], // Asus4 | A7
];
const POLY_CHORDS: Progression = [
  [chord(38, [53, 57, 60, 64, 69])], // Dm9
  [chord(34, [53, 57, 60, 62, 69])], // B♭maj9
  [chord(36, [55, 57, 62, 64, 67])], // C6/9
  [chord(33, [55, 60, 62, 64, 67])], // Am11
];
const RECEIPT_CHORDS: Progression = [
  [chord(38, [53, 57, 60, 64])], // Dm9
  [chord(43, [53, 59, 64, 69])], // G13
  [chord(36, [52, 55, 59, 62])], // Cmaj9
  [chord(33, [49, 55, 60, 64])], // A7♯9
];
const RECEIPT_WALK: readonly (readonly number[])[] = [
  [38, 41, 45, 44],
  [43, 47, 50, 49],
  [36, 40, 43, 44],
  [33, 37, 40, 39],
];
const RECEIPT_LICK: readonly (readonly MidiEvent[])[] = [
  [[0, 0.9, 69, 0.5], [1.6, 0.4, 74, 0.56], [2, 1.4, 72, 0.5], [3.6, 0.4, 69, 0.44]],
  [],
  [[0, 0.9, 67, 0.48], [1.6, 0.4, 72, 0.52], [2, 1.4, 71, 0.5], [3.6, 0.4, 67, 0.42]],
  [],
];
const IDENTITY_CHORDS: Progression = [
  [chord(38, [57, 61, 64, 66])], // Dmaj9
  [chord(35, [57, 61, 62, 66])], // Bm9
  [chord(31, [57, 59, 62, 66])], // Gmaj9
  [chord(33, [55, 59, 62, 66])], // A13sus4
];
const AFTER_CHORDS: Progression = [
  [chord(38, [50, 57, 64, 66])], // Dadd9
  [chord(38, [55, 59, 62, 66])], // Gmaj7/D
  [chord(38, [50, 57, 64, 66])], // Dadd9
  [chord(38, [45, 50, 54, 57, 61, 64, 69, 76])], // Dmaj9, rolled
];

const PHRASE_ARC = [0.9, 1, 1.07, 0.94];
const SCALE_OST_PATTERN = [0, 2, 1, 3, 2, 1, 3, 2, 0, 2, 1, 3, 2, 3, 1, 2];
const SCALE_OST_VEL = [0.62, 0.38, 0.48, 0.38];
const SCALE_BASS: readonly (readonly [number, number, number, number])[] = [
  [0, 1.4, 0, 0.8],
  [1.5, 0.4, 0, 0.6],
  [2.5, 0.4, 12, 0.62],
  [3, 0.9, 0, 0.72],
];
const GUESS_BASS: readonly (readonly [number, number, number, number])[] = [
  [0, 0.5, 0, 0.78],
  [0.75, 0.25, 12, 0.56],
  [1.5, 0.5, 0, 0.66],
  [2.5, 0.25, 7, 0.56],
  [3, 0.5, 12, 0.62],
  [3.5, 0.25, 0, 0.58],
];
const GUESS_RHODES_HITS: readonly (readonly [number, number, number])[] = [
  [0, 0.9, 0.55],
  [1.5, 0.4, 0.44],
  [2.75, 0.6, 0.5],
];
const BROKEN_PATTERN = [0, 1, 2, 3, 2, 1, 2, 3];

interface MovementSpec {
  bpm: number;
  /** Hall return level. */
  space: number;
  /** Room-tone level. */
  air: number;
}

const MOVEMENTS: Record<AfterEnterSceneId, MovementSpec> = {
  overture: { bpm: 80, space: 0.9, air: 0.07 },
  first_light: { bpm: 84, space: 0.85, air: 0.05 },
  scale: { bpm: 98, space: 0.7, air: 0.02 },
  guess_lead: { bpm: 116, space: 0.55, air: 0.015 },
  remember_day: { bpm: 76, space: 0.85, air: 0.06 },
  polyphony: { bpm: 124, space: 0.7, air: 0 },
  receipt: { bpm: 108, space: 0.45, air: 0.035 },
  identity: { bpm: 88, space: 0.9, air: 0.02 },
  after_enter: { bpm: 76, space: 0.95, air: 0.065 },
};

/** Seconds from entering `polyphony` to the drop; matches the stage's bloom timer. */
const CLIMAX_DROP_DELAY_SEC = 3.2;
/** Seconds from the slow-motion replay request to its drop; matches the stage. */
const CLIMAX_REPLAY_DELAY_SEC = 2.4;
const CLIMAX_BREATH_SEC = 0.5;

function defaultSignature(): SignatureSlot[] {
  return Array.from({ length: 8 }, (_, i) => ({
    bucket: i,
    intensity: i % 2 === 0 ? 0.7 : 0.45,
    noteDegree: [0, 2, 4, 3, 5, 4, 6, 7][i],
    chordDensity: 1 as const,
    timbreIndex: i % 3,
  }));
}

// ---------------------------------------------------------------------------
// Studio mixer
// ---------------------------------------------------------------------------

type StripId =
  | 'piano'
  | 'keys'
  | 'strings'
  | 'cello'
  | 'synth'
  | 'lead'
  | 'bass'
  | 'drums'
  | 'perc'
  | 'fx'
  | 'ui'
  | 'foley';

interface StripSpec {
  level: number;
  rev: number;
  dly: number;
  /** Gain floor while the sidechain pump is engaged; undefined = not ducked. */
  duckFloor?: number;
  group: 'music' | 'foley';
  /** Sustained voices fade out when a movement ends; percussive tails ring on. */
  sustained: boolean;
}

const STRIPS: Record<StripId, StripSpec> = {
  piano: { level: 0.9, rev: 0.34, dly: 0, group: 'music', sustained: false },
  keys: { level: 0.75, rev: 0.28, dly: 0.16, group: 'music', sustained: false },
  strings: { level: 0.62, rev: 0.42, dly: 0, duckFloor: 0.45, group: 'music', sustained: true },
  cello: { level: 0.72, rev: 0.32, dly: 0, group: 'music', sustained: true },
  synth: { level: 0.42, rev: 0.26, dly: 0, duckFloor: 0.28, group: 'music', sustained: true },
  lead: { level: 0.44, rev: 0.24, dly: 0.24, group: 'music', sustained: true },
  bass: { level: 0.8, rev: 0, dly: 0, duckFloor: 0.3, group: 'music', sustained: true },
  drums: { level: 0.82, rev: 0.06, dly: 0, group: 'music', sustained: false },
  perc: { level: 0.55, rev: 0.12, dly: 0, group: 'music', sustained: false },
  fx: { level: 0.7, rev: 0.22, dly: 0, group: 'music', sustained: true },
  ui: { level: 0.8, rev: 0.3, dly: 0.16, group: 'foley', sustained: false },
  foley: { level: 0.95, rev: 0.07, dly: 0, group: 'foley', sustained: false },
};
const STRIP_IDS = Object.keys(STRIPS) as StripId[];

/** Post-limiter trim; peaks sit around -1.5 dBFS before the safety ceiling. */
const MASTER_TRIM = 0.84;

/**
 * Lexicon-style stereo hall: decorrelated early reflections (7-85 ms) feeding a
 * velvet-noise tail whose low/mid/high bands decay at 2.8 s / 2.3 s / 1.0 s
 * (air absorption), with a build-up onset and a 140 Hz high-pass.
 */
function createHallImpulse(ctx: BaseAudioContext, durSec = 3.0): AudioBuffer {
  const sr = ctx.sampleRate;
  const len = Math.floor(sr * durSec);
  const buf = ctx.createBuffer(2, len, sr);
  const rng = makeRng(731);
  const aLow = Math.exp((-2 * Math.PI * 450) / sr);
  const aHigh = Math.exp((-2 * Math.PI * 4200) / sr);
  const aHp = Math.exp((-2 * Math.PI * 140) / sr);
  const kLow = Math.exp(-6.91 / (2.8 * sr));
  const kMid = Math.exp(-6.91 / (2.3 * sr));
  const kHigh = Math.exp(-6.91 / (1.0 * sr));
  const grid = sr / 2400;
  let energy = 0;
  for (let ch = 0; ch < 2; ch += 1) {
    const data = buf.getChannelData(ch);
    for (let k = 0; k * grid < len; k += 1) {
      const pos = Math.floor(k * grid + rng() * grid);
      if (pos < len) data[pos] = rng() < 0.5 ? -1 : 1;
    }
    let lpLow = 0;
    let lpHigh = 0;
    let eLow = 1;
    let eMid = 1;
    let eHigh = 1;
    const onsetTau = 0.05 * sr;
    for (let i = 0; i < len; i += 1) {
      const x = data[i];
      lpLow = lpLow * aLow + x * (1 - aLow);
      lpHigh = lpHigh * aHigh + x * (1 - aHigh);
      const onset = 1 - Math.exp(-i / onsetTau);
      data[i] = (lpLow * eLow * 2.2 + (lpHigh - lpLow) * eMid + (x - lpHigh) * eHigh * 0.32) * onset * 0.4;
      eLow *= kLow;
      eMid *= kMid;
      eHigh *= kHigh;
    }
    for (let r = 0; r < 12; r += 1) {
      const at = Math.floor((0.007 + Math.pow(r / 11, 1.3) * 0.078 + rng() * 0.004) * sr);
      const amp = 0.5 * (1 - r / 14) * (rng() < 0.5 ? -1 : 1);
      for (let j = 0; j < 4 && at + j < len; j += 1) data[at + j] += amp * [0.35, 0.3, 0.2, 0.1][j];
    }
    let hpState = 0;
    const fadeStart = len - Math.floor(0.3 * sr);
    for (let i = 0; i < len; i += 1) {
      hpState = hpState * aHp + data[i] * (1 - aHp);
      let s = data[i] - hpState;
      if (i > fadeStart) s *= (len - i) / (len - fadeStart);
      data[i] = s;
      energy += s * s;
    }
  }
  // Unit energy per channel: predictable wet level on every browser.
  const scale = 1 / Math.sqrt(energy / 2);
  for (let ch = 0; ch < 2; ch += 1) {
    const data = buf.getChannelData(ch);
    for (let i = 0; i < len; i += 1) data[i] *= scale;
  }
  return buf;
}

/** Asymmetric tanh tape curve: unity slope at zero, gentle even + odd harmonics. */
function createTapeCurve(drive = 1.8, bias = 0.1): Float32Array<ArrayBuffer> {
  const n = 2048;
  const curve = new Float32Array(new ArrayBuffer(n * 4));
  const offset = Math.tanh(drive * bias);
  const slope = drive * (1 - offset * offset);
  for (let i = 0; i < n; i += 1) {
    const x = (i / (n - 1)) * 2 - 1;
    curve[i] = (Math.tanh(drive * (x + bias)) - offset) / slope;
  }
  return curve;
}

/** Transparent below 0.8, soft knee into a 0.93 (-0.6 dBFS) ceiling. */
function createCeilingCurve(): Float32Array<ArrayBuffer> {
  const n = 4096;
  const curve = new Float32Array(new ArrayBuffer(n * 4));
  const knee = 0.8;
  const ceiling = 0.93;
  for (let i = 0; i < n; i += 1) {
    const x = (i / (n - 1)) * 2 - 1;
    const a = Math.abs(x);
    const y = a <= knee ? a : knee + (ceiling - knee) * Math.tanh((a - knee) / (ceiling - knee));
    curve[i] = Math.sign(x) * y;
  }
  return curve;
}

class StudioMixer {
  readonly ctx: BaseAudioContext;
  readonly reel: boolean;
  readonly output: GainNode;
  readonly noise: AudioBuffer;
  private readonly inputs: Record<StripId, GainNode>;
  private readonly ducks: Array<{ param: AudioParam; floor: number }> = [];
  private readonly musicGates: GainNode[] = [];
  private readonly foleyGates: GainNode[] = [];
  private readonly revReturn: GainNode;
  private readonly dlyReturn: GainNode;
  private readonly dlyL: DelayNode;
  private readonly dlyR: DelayNode;
  private readonly musicDuck: GainNode;
  private readonly airGain: GainNode;
  private airSource: AudioBufferSourceNode | null = null;
  private spaceLevel = 0.8;
  private readonly echoLevel = 0.55;

  constructor(ctx: BaseAudioContext, destination: AudioNode, reel = false) {
    this.reel = reel;
    this.ctx = ctx;
    const gain = (value = 1) => {
      const node = ctx.createGain();
      node.gain.value = value;
      return node;
    };
    const filter = (type: BiquadFilterType, freq: number, q = 0.707, gainDb = 0) => {
      const node = ctx.createBiquadFilter();
      node.type = type;
      node.frequency.value = freq;
      node.Q.value = q;
      node.gain.value = gainDb;
      return node;
    };
    const compressor = (threshold: number, knee: number, ratio: number, attack: number, release: number) => {
      const node = ctx.createDynamicsCompressor();
      node.threshold.value = threshold;
      node.knee.value = knee;
      node.ratio.value = ratio;
      node.attack.value = attack;
      node.release.value = release;
      return node;
    };
    const chain = (...nodes: AudioNode[]) => {
      for (let i = 0; i < nodes.length - 1; i += 1) nodes[i].connect(nodes[i + 1]);
    };

    const noise = ctx.createBuffer(1, Math.floor(ctx.sampleRate * 2), ctx.sampleRate);
    const noiseData = noise.getChannelData(0);
    const rng = makeRng(99);
    for (let i = 0; i < noiseData.length; i += 1) noiseData[i] = rng() * 2 - 1;
    this.noise = noise;

    // Master bus
    const masterIn = gain();
    const ceiling = ctx.createWaveShaper();
    ceiling.curve = createCeilingCurve();
    ceiling.oversample = 'none';
    this.output = gain(MASTER_TRIM);
    chain(
      masterIn,
      filter('highpass', 28, 0.7),
      filter('lowshelf', 105, 0.7, 1.5),
      filter('peaking', 320, 0.9, -1.5),
      filter('highshelf', 10000, 0.7, 2.5),
      compressor(-20, 10, 1.6, 0.025, 0.28),
      compressor(-6, 12, 6, 0.002, 0.14),
      this.output,
      ceiling,
      destination
    );

    // Hall reverb
    const reverbIn = gain();
    const preDelay = ctx.createDelay(0.1);
    preDelay.delayTime.value = 0.022;
    const convolver = ctx.createConvolver();
    convolver.normalize = false;
    convolver.buffer = createHallImpulse(ctx);
    this.revReturn = gain(this.spaceLevel);
    chain(reverbIn, filter('highpass', 180, 0.6), preDelay, convolver, filter('lowpass', 7200, 0.5), this.revReturn, masterIn);

    // Ping-pong tape delay (mono in → L → R → L ... with darkening repeats)
    const delayIn = gain();
    delayIn.channelCount = 1;
    delayIn.channelCountMode = 'explicit';
    this.dlyL = ctx.createDelay(2);
    this.dlyR = ctx.createDelay(2);
    const feedback = gain(0.4);
    const merger = ctx.createChannelMerger(2);
    this.dlyReturn = gain(this.echoLevel);
    chain(delayIn, filter('highpass', 300, 0.6), filter('lowpass', 3400, 0.6), this.dlyL, this.dlyR, filter('lowpass', 2600, 0.5), feedback, this.dlyL);
    this.dlyL.connect(merger, 0, 0);
    this.dlyR.connect(merger, 0, 1);
    chain(merger, this.dlyReturn, masterIn);

    // Music bus with tape saturation; foley bus stays clean.
    const musicDry = gain();
    const musicRev = gain();
    const musicDly = gain();
    const tape = ctx.createWaveShaper();
    tape.curve = createTapeCurve();
    tape.oversample = '4x';
    this.musicDuck = gain();
    const gates = [gain(0), gain(0), gain(0), gain(0), gain(0), gain(0)];
    this.musicGates.push(gates[0], gates[1], gates[2]);
    this.foleyGates.push(gates[3], gates[4], gates[5]);
    chain(musicDry, gain(0.6), tape, gain(1 / 0.6), this.musicDuck, gates[0], masterIn);
    chain(musicRev, gates[1], reverbIn);
    chain(musicDly, gates[2], delayIn);
    const foleyDry = gain();
    const foleyRev = gain();
    const foleyDly = gain();
    chain(foleyDry, gates[3], masterIn);
    chain(foleyRev, gates[4], reverbIn);
    chain(foleyDly, gates[5], delayIn);

    this.airGain = gain(0);
    this.airGain.connect(musicDry);

    const inputs = {} as Record<StripId, GainNode>;
    for (const id of STRIP_IDS) {
      const spec = STRIPS[id];
      const input = gain();
      let node: AudioNode = input;
      if (spec.duckFloor !== undefined) {
        const duck = gain();
        input.connect(duck);
        this.ducks.push({ param: duck.gain, floor: spec.duckFloor });
        node = duck;
      }
      const out = gain(spec.level);
      node.connect(out);
      const music = spec.group === 'music';
      out.connect(music ? musicDry : foleyDry);
      if (spec.rev > 0) chain(out, gain(spec.rev), music ? musicRev : foleyRev);
      if (spec.dly > 0) chain(out, gain(spec.dly), music ? musicDly : foleyDly);
      inputs[id] = input;
    }
    this.inputs = inputs;
  }

  input(id: StripId): AudioNode {
    return this.inputs[id];
  }

  setMode(mode: AudioMode, at: number, immediate = false): void {
    const apply = (gates: GainNode[], value: number) => {
      for (const g of gates) {
        g.gain.cancelScheduledValues(at);
        if (immediate) g.gain.setValueAtTime(value, at);
        else g.gain.setTargetAtTime(value, at, 0.06);
      }
    };
    apply(this.musicGates, mode === 'full' ? 1 : 0);
    apply(this.foleyGates, mode === 'mute' ? 0 : 1);
  }

  /** Dotted-eighth ping-pong echoes locked to the movement tempo. */
  setTempo(beatSec: number, at: number): void {
    const time = Math.min(1.9, beatSec * 0.75);
    for (const d of [this.dlyL, this.dlyR]) {
      if (this.reel) d.delayTime.setValueAtTime(time, at);
      else d.delayTime.setTargetAtTime(time, at, 0.12);
    }
  }

  setSpace(level: number, at: number): void {
    this.spaceLevel = level;
    this.revReturn.gain.cancelScheduledValues(at);
    this.revReturn.gain.setTargetAtTime(level, at, 0.4);
  }

  setAir(level: number, at: number, buffer: AudioBuffer): void {
    if (!this.airSource && level > 0) {
      const src = this.ctx.createBufferSource();
      src.buffer = buffer;
      src.loop = true;
      src.connect(this.airGain);
      src.start(at);
      this.airSource = src;
    }
    this.airGain.gain.setTargetAtTime(level, at, 0.8);
  }

  /** Sidechain pump: ducked strips dip on each kick and breathe back over the beat. */
  pump(t: number, beatSec: number): void {
    for (const { param, floor } of this.ducks) {
      if (this.reel) {
        param.setTargetAtTime(floor, t, 0.004);
      } else {
        param.setValueAtTime(1, t);
        param.linearRampToValueAtTime(floor, t + 0.012);
      }
      param.setTargetAtTime(1, t + 0.045, beatSec * 0.22);
    }
  }

  /** True dead air: hall and echo returns close for the breath before a drop. */
  breath(from: number, to: number): void {
    for (const [node, level] of [
      [this.revReturn, this.spaceLevel],
      [this.dlyReturn, this.echoLevel],
    ] as const) {
      node.gain.setTargetAtTime(0, from, 0.015);
      node.gain.setValueAtTime(0, to - 0.004);
      node.gain.linearRampToValueAtTime(level, to);
    }
  }

  /** Clears pump/breath automation when a section ends early. */
  resetAutomation(now: number): void {
    for (const { param } of this.ducks) {
      param.cancelScheduledValues(now);
      param.setTargetAtTime(1, now, 0.04);
    }
    for (const [node, level] of [
      [this.revReturn, this.spaceLevel],
      [this.dlyReturn, this.echoLevel],
    ] as const) {
      node.gain.cancelScheduledValues(now);
      node.gain.setTargetAtTime(level, now, 0.05);
    }
  }

  /** Lets an interactive solo speak over the score. */
  duckMusic(t: number, dur: number): void {
    const g = this.musicDuck.gain;
    g.cancelScheduledValues(t);
    g.setTargetAtTime(0.42, t, 0.05);
    g.setTargetAtTime(1, t + dur, 0.35);
  }
}

// ---------------------------------------------------------------------------
// Band: instruments + arrangement
// ---------------------------------------------------------------------------

interface Voice {
  sources: AudioScheduledSourceNode[];
  start: number;
  end: number;
}

interface VoiceOptions {
  pan?: number;
  attack?: number;
  release?: number;
  /** Low-pass cutoff in Hz. */
  tone?: number;
  toneEnd?: number;
  cents?: number;
  gain?: number;
}

interface BarClock {
  t: number;
  beat: number;
  bar: number;
  rng: () => number;
}

interface PhraseOptions {
  stepShift?: number;
  velScale?: number;
  /** Seconds the melody lands after the beat (rubato "speaking" delay). */
  delay?: number;
  /** Random micro-timing range in seconds (±). */
  human?: number;
  warp?: (beat: number) => number;
}

type NoteFn = (midi: number, t: number, dur: number, vel: number) => void;

const clamp = (x: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, x));

class Band {
  readonly ctx: BaseAudioContext;
  readonly mix: StudioMixer;
  readonly bank: AcousticSampleBank;
  signature: SignatureSlot[] = [];
  private voices: Voice[] = [];
  private section = new Map<StripId, GainNode>();
  private retired: Array<{ nodes: GainNode[]; at: number }> = [];

  constructor(ctx: BaseAudioContext, mix: StudioMixer, bank: AcousticSampleBank) {
    this.ctx = ctx;
    this.mix = mix;
    this.bank = bank;
  }

  // ---- Section & voice lifecycle ----

  private route(strip: StripId): AudioNode {
    let node = this.section.get(strip);
    if (!node) {
      node = this.ctx.createGain();
      node.connect(this.mix.input(strip));
      this.section.set(strip, node);
    }
    return node;
  }

  private finishVoice(node: AudioNode, strip: StripId, end: number): void {
    const out = this.route(strip);
    if (!this.mix.reel) {
      node.connect(out);
      return;
    }
    const tail = this.ctx.createGain();
    tail.gain.setValueAtTime(1, end - 0.008);
    tail.gain.linearRampToValueAtTime(0, end);
    node.connect(tail);
    tail.connect(out);
  }

  private track(sources: AudioScheduledSourceNode[], start: number, end: number): void {
    this.voices.push({ sources, start, end });
  }

  /** Ends the current section: future notes are cancelled, sustained layers fade. */
  endSection(now: number): void {
    for (const v of this.voices) {
      if (v.start <= now + 0.005) continue;
      for (const s of v.sources) {
        try {
          s.stop(v.start);
        } catch {
          // Already stopped.
        }
      }
    }
    this.voices = this.voices.filter((v) => v.start <= now + 0.005);
    const nodes: GainNode[] = [];
    for (const [strip, node] of this.section) {
      if (STRIPS[strip].sustained) node.gain.setTargetAtTime(0, now, 0.15);
      nodes.push(node);
    }
    // Pedalled piano tails ring for up to ~7 s; disconnect only after they are inaudible.
    this.retired.push({ nodes, at: now + 9 });
    this.section = new Map();
    this.mix.resetAutomation(now);
  }

  prune(now: number): void {
    this.voices = this.voices.filter((v) => v.end > now);
    this.retired = this.retired.filter((r) => {
      if (r.at > now) return true;
      for (const n of r.nodes) n.disconnect();
      return false;
    });
  }

  // ---- Instruments ----

  private osc(type: OscillatorType, freq: number, t: number, end: number): OscillatorNode {
    const o = this.ctx.createOscillator();
    o.type = type;
    o.frequency.value = freq;
    o.start(t);
    o.stop(end);
    return o;
  }

  private sampled(
    zones: readonly SampleZone[],
    midi: number,
    t: number,
    dur: number,
    vel: number,
    strip: StripId,
    o: VoiceOptions = {}
  ): void {
    const ctx = this.ctx;
    const zone = pickZone(zones, midi);
    const src = ctx.createBufferSource();
    src.buffer = zone.buffer;
    src.playbackRate.value = Math.pow(2, (midi - zone.rootMidi + (o.cents ?? 0) / 100) / 12);
    if (zone.loopEnd > 0) {
      src.loop = true;
      src.loopStart = zone.loopStart;
      src.loopEnd = zone.loopEnd;
    }
    let node: AudioNode = src;
    if (o.tone) {
      const f = ctx.createBiquadFilter();
      f.type = 'lowpass';
      f.frequency.value = o.tone;
      if (o.toneEnd !== undefined) {
        f.frequency.setValueAtTime(o.tone, t);
        f.frequency.exponentialRampToValueAtTime(o.toneEnd, t + dur);
      }
      f.Q.value = 0.5;
      node.connect(f);
      node = f;
    }
    const env = ctx.createGain();
    const attack = o.attack ?? 0.002;
    const release = o.release ?? 0.3;
    const off = t + Math.max(dur, attack);
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime((o.gain ?? 1) * Math.pow(vel, 1.5), t + attack);
    env.gain.setTargetAtTime(0, off, release / 3);
    node.connect(env);
    node = env;
    if (o.pan) {
      const p = ctx.createStereoPanner();
      p.pan.value = clamp(o.pan, -1, 1);
      node.connect(p);
      node = p;
    }
    const end = off + release * 2.2;
    this.finishVoice(node, strip, end);
    src.start(t);
    src.stop(end);
    this.track([src], t, end);
  }

  private piano(
    midi: number,
    t: number,
    dur: number,
    vel: number,
    o: { strip?: StripId; pedal?: boolean; muted?: boolean; intimate?: boolean } = {}
  ): void {
    const tone = o.muted ? 1500 + vel * 900 : 800 + vel * vel * 6800 + Math.max(0, midi - 48) * 40;
    this.sampled(this.bank.feltPiano, midi, t, dur, vel, o.strip ?? 'piano', {
      tone,
      pan: clamp((midi - 62) / 44, -0.4, 0.4),
      release: o.muted ? 0.07 : o.pedal ? 0.9 : 0.32,
    });
    if (o.intimate) this.hit(this.bank.pianoMechanism, t - 0.004, 0.22 * vel, o.strip ?? 'piano', { rate: 0.9 + (midi % 7) * 0.03 });
  }

  private bowed(
    midi: number,
    t: number,
    dur: number,
    vel: number,
    o: { strip?: StripId; attack?: number; release?: number; pan?: number } = {}
  ): void {
    const low = midi < 57;
    this.sampled(low ? this.bank.cello : this.bank.strings, midi, t, dur, vel, o.strip ?? (low ? 'cello' : 'strings'), {
      attack: o.attack ?? 0.25,
      release: o.release ?? 0.6,
      tone: 3800 + vel * 2800,
      pan: o.pan,
    });
  }

  private choir(midi: number, t: number, dur: number, vel: number): void {
    this.sampled(this.bank.choir, midi, t, dur, vel, 'strings', { attack: 0.8, release: 1.4, tone: 3600 });
  }

  private hit(buffer: AudioBuffer, t: number, vel: number, strip: StripId, o: { rate?: number; pan?: number; tone?: number } = {}): void {
    const ctx = this.ctx;
    const src = ctx.createBufferSource();
    src.buffer = buffer;
    const rate = o.rate ?? 1;
    src.playbackRate.value = rate;
    let node: AudioNode = src;
    if (o.tone) {
      const f = ctx.createBiquadFilter();
      f.type = 'lowpass';
      f.frequency.value = o.tone;
      node.connect(f);
      node = f;
    }
    const g = ctx.createGain();
    g.gain.value = vel;
    if (this.mix.reel) {
      const onset = Math.max(0, t);
      g.gain.setValueAtTime(0, onset);
      g.gain.linearRampToValueAtTime(vel, onset + 0.0008);
    }
    node.connect(g);
    node = g;
    if (o.pan) {
      const p = ctx.createStereoPanner();
      p.pan.value = clamp(o.pan, -1, 1);
      node.connect(p);
      node = p;
    }
    node.connect(this.route(strip));
    const start = Math.max(0, t);
    src.start(start);
    this.track([src], start, start + buffer.duration / rate);
  }

  /** Moog-style bass: saw + sine through a 24 dB low-pass with a plucky envelope. */
  private synthBass(midi: number, t: number, dur: number, vel: number, pluck = 0.5): void {
    const ctx = this.ctx;
    const f = midiToHz(midi);
    const end = t + dur + 0.25;
    const lp1 = ctx.createBiquadFilter();
    const lp2 = ctx.createBiquadFilter();
    lp1.type = 'lowpass';
    lp2.type = 'lowpass';
    lp1.Q.value = 1.1;
    lp2.Q.value = 0.5;
    const peakCut = 260 + pluck * 1500;
    lp1.frequency.setValueAtTime(peakCut, t);
    lp1.frequency.setTargetAtTime(170 + f, t + 0.005, 0.09);
    lp2.frequency.value = 1800;
    const env = ctx.createGain();
    const peak = Math.pow(vel, 1.4) * 0.55;
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(peak, t + 0.006);
    env.gain.setTargetAtTime(peak * 0.75, t + 0.01, 0.2);
    env.gain.setTargetAtTime(0, t + dur, 0.035);
    const saw = this.osc('sawtooth', f, t, end);
    const sine = this.osc('sine', f, t, end);
    const sawGain = ctx.createGain();
    sawGain.gain.value = 0.55;
    saw.connect(sawGain);
    sawGain.connect(lp1);
    lp1.connect(lp2);
    lp2.connect(env);
    sine.connect(env);
    this.finishVoice(env, 'bass', end);
    this.track([saw, sine], t, end);
  }

  private sub(midi: number, t: number, dur: number, vel: number): void {
    const ctx = this.ctx;
    const end = t + dur + 0.2;
    const o = this.osc('sine', midiToHz(midi), t, end);
    const env = ctx.createGain();
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(vel * 0.6, t + 0.01);
    env.gain.setTargetAtTime(0, t + dur, 0.05);
    o.connect(env);
    this.finishVoice(env, 'bass', end);
    this.track([o], t, end);
  }

  /** Wide, warm detuned-saw pad (brass/strings hybrid) for the drop. */
  private supersaw(notes: readonly number[], t: number, dur: number, vel: number): void {
    const ctx = this.ctx;
    const end = t + dur + 0.7;
    const merger = ctx.createChannelMerger(2);
    const left = ctx.createGain();
    const right = ctx.createGain();
    left.connect(merger, 0, 0);
    right.connect(merger, 0, 1);
    const lp = ctx.createBiquadFilter();
    lp.type = 'lowpass';
    lp.Q.value = 0.6;
    lp.frequency.setValueAtTime(700, t);
    lp.frequency.exponentialRampToValueAtTime(3600, t + 0.16);
    lp.frequency.setTargetAtTime(2300, t + 0.2, 0.5);
    const env = ctx.createGain();
    const peak = Math.pow(vel, 1.5);
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(peak, t + 0.02);
    env.gain.setTargetAtTime(0, t + dur, 0.14);
    merger.connect(lp);
    lp.connect(env);
    this.finishVoice(env, 'synth', end);
    const sources: OscillatorNode[] = [];
    const level = 0.9 / (notes.length * 3);
    const spread: readonly (readonly [number, number])[] = [
      [-13, -1],
      [0, 0],
      [13, 1],
    ];
    for (const m of notes) {
      for (const [cents, side] of spread) {
        const o = this.osc('sawtooth', midiToHz(m), t, end);
        o.detune.value = cents + (m % 3) - 1;
        const g = ctx.createGain();
        g.gain.value = level;
        o.connect(g);
        if (side <= 0) g.connect(left);
        if (side >= 0) g.connect(right);
        sources.push(o);
      }
    }
    this.track(sources, t, end);
  }

  /** Soaring octave lead: detuned saw pair + sub-octave triangle, delayed vibrato. */
  private lead(midi: number, t: number, dur: number, vel: number): void {
    const ctx = this.ctx;
    const end = t + dur + 0.45;
    const f = midiToHz(midi);
    const lp = ctx.createBiquadFilter();
    lp.type = 'lowpass';
    lp.Q.value = 0.7;
    lp.frequency.setValueAtTime(5200, t);
    lp.frequency.setTargetAtTime(3000, t, 0.15);
    const env = ctx.createGain();
    const peak = Math.pow(vel, 1.5) * 0.5;
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(peak, t + 0.012);
    env.gain.setTargetAtTime(0, t + dur, 0.09);
    lp.connect(env);
    this.finishVoice(env, 'lead', end);
    const lfo = this.osc('sine', 5.4, t, end);
    const depth = ctx.createGain();
    depth.gain.setValueAtTime(0, t);
    depth.gain.setValueAtTime(0, t + 0.18);
    depth.gain.linearRampToValueAtTime(13, t + 0.55);
    lfo.connect(depth);
    const parts: readonly (readonly [OscillatorType, number, number, number, number])[] = [
      ['sawtooth', 1, -6, 0.35, -0.35],
      ['sawtooth', 1, 6, 0.35, 0.35],
      ['triangle', 0.5, 0, 0.42, 0],
    ];
    const sources: OscillatorNode[] = [lfo];
    for (const [type, mult, cents, level, pan] of parts) {
      const o = this.osc(type, f * mult, t, end);
      o.detune.value = cents;
      depth.connect(o.detune);
      const g = ctx.createGain();
      g.gain.value = level;
      const p = ctx.createStereoPanner();
      p.pan.value = pan;
      o.connect(g);
      g.connect(p);
      p.connect(lp);
      sources.push(o);
    }
    this.track(sources, t, end);
  }

  /** Resonant filtered analog arp note for the climax build. */
  private arp(midi: number, t: number, dur: number, vel: number, cutoff: number): void {
    const ctx = this.ctx;
    const end = t + dur + 0.25;
    const o = this.osc('sawtooth', midiToHz(midi), t, end);
    const lp = ctx.createBiquadFilter();
    lp.type = 'lowpass';
    lp.Q.value = 3.2;
    lp.frequency.value = cutoff;
    const env = ctx.createGain();
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(Math.pow(vel, 1.5) * 0.32, t + 0.004);
    env.gain.setTargetAtTime(0, t + 0.01, Math.max(0.03, dur * 0.5));
    o.connect(lp);
    lp.connect(env);
    this.finishVoice(env, 'synth', end);
    this.track([o], t, end);
  }

  /** Orchestral string tremolo with a rising filter, cut dead at `t + dur`. */
  private tremolo(notes: readonly number[], t: number, dur: number, v0: number, v1: number, rate: number): void {
    const ctx = this.ctx;
    const end = t + dur;
    const sum = ctx.createGain();
    const trem = ctx.createGain();
    trem.gain.value = 0.55;
    const lfo = this.osc('sine', rate, t, end);
    const lfoDepth = ctx.createGain();
    lfoDepth.gain.value = 0.45;
    lfo.connect(lfoDepth);
    lfoDepth.connect(trem.gain);
    const lp = ctx.createBiquadFilter();
    lp.type = 'lowpass';
    lp.frequency.setValueAtTime(800, t);
    lp.frequency.exponentialRampToValueAtTime(5200, end);
    const env = ctx.createGain();
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(v0, t + 0.15);
    env.gain.linearRampToValueAtTime(v1, end - 0.02);
    env.gain.linearRampToValueAtTime(0, end);
    sum.connect(trem);
    trem.connect(lp);
    lp.connect(env);
    env.connect(this.route('strings'));
    const sources: AudioScheduledSourceNode[] = [lfo];
    for (const m of notes) {
      const zone = pickZone(m < 57 ? this.bank.cello : this.bank.strings, m);
      const src = ctx.createBufferSource();
      src.buffer = zone.buffer;
      src.loop = true;
      src.loopStart = zone.loopStart;
      src.loopEnd = zone.loopEnd;
      src.playbackRate.value = Math.pow(2, (m - zone.rootMidi) / 12);
      const g = ctx.createGain();
      g.gain.value = 0.5;
      src.connect(g);
      g.connect(sum);
      src.start(t);
      src.stop(end + 0.01);
      sources.push(src);
    }
    this.track(sources, t, end);
  }

  private riser(t: number, dur: number, vel: number): void {
    const ctx = this.ctx;
    const end = t + dur;
    const src = ctx.createBufferSource();
    src.buffer = this.mix.noise;
    src.loop = true;
    const bp = ctx.createBiquadFilter();
    bp.type = 'bandpass';
    bp.Q.value = 1.6;
    bp.frequency.setValueAtTime(350, t);
    bp.frequency.exponentialRampToValueAtTime(7000, end);
    const env = ctx.createGain();
    env.gain.setValueAtTime(0.0001, t);
    env.gain.exponentialRampToValueAtTime(vel, end - 0.02);
    env.gain.linearRampToValueAtTime(0, end);
    src.connect(bp);
    bp.connect(env);
    env.connect(this.route('fx'));
    src.start(t);
    src.stop(end + 0.01);
    this.track([src], t, end);
  }

  /** Reversed crash swelling into `endAt`, trimmed so it never starts before `earliest`. */
  private reverseSwell(endAt: number, earliest: number, vel: number): void {
    const buffer = this.bank.reverseCrash;
    const ideal = endAt - buffer.duration;
    const start = Math.max(ideal, earliest);
    const src = this.ctx.createBufferSource();
    src.buffer = buffer;
    const g = this.ctx.createGain();
    g.gain.value = vel;
    if (this.mix.reel) {
      const len = endAt - start;
      g.gain.setValueAtTime(0, start);
      g.gain.linearRampToValueAtTime(vel * 0.16, start + len * 0.35);
      g.gain.linearRampToValueAtTime(vel, endAt - 0.006);
      g.gain.linearRampToValueAtTime(0, endAt);
    }
    src.connect(g);
    g.connect(this.route('fx'));
    src.start(start, start - ideal);
    src.stop(endAt);
    this.track([src], start, endAt);
  }

  private rhodesChord(notes: readonly number[], t: number, dur: number, vel: number): void {
    const ctx = this.ctx;
    const end = t + dur + 1;
    const panner = ctx.createStereoPanner();
    const lfo = this.osc('sine', 4.6, t, end);
    const depth = ctx.createGain();
    depth.gain.value = 0.32;
    lfo.connect(depth);
    depth.connect(panner.pan);
    panner.connect(this.route('keys'));
    const sources: AudioScheduledSourceNode[] = [lfo];
    notes.forEach((m, i) => {
      const zone = pickZone(this.bank.rhodes, m);
      const src = ctx.createBufferSource();
      src.buffer = zone.buffer;
      src.playbackRate.value = Math.pow(2, (m - zone.rootMidi) / 12);
      const env = ctx.createGain();
      const start = t + i * 0.007;
      env.gain.setValueAtTime(Math.pow(vel, 1.5) * 0.55, start);
      env.gain.setTargetAtTime(0, start + dur, 0.12);
      src.connect(env);
      env.connect(panner);
      src.start(start);
      src.stop(end);
      sources.push(src);
    });
    this.track(sources, t, end);
  }

  // ---- Shared musical gestures ----

  private playPhrase(phrase: Phrase, c: BarClock, mode: ScaleMode, play: NoteFn, o: PhraseOptions = {}): void {
    const human = o.human ?? 0.01;
    for (const [beat, len, step, vel, alt] of phrase) {
      const b = o.warp ? o.warp(beat) : beat;
      const t = c.t + b * c.beat + (o.delay ?? 0) + (c.rng() * 2 - 1) * human;
      play(stepToMidi(step + (o.stepShift ?? 0), mode, alt ?? 0), Math.max(c.t, t), len * c.beat, vel * (o.velScale ?? 1));
    }
  }

  private brokenChord(chords: readonly Chord[], c: BarClock, vel: number, tones: (ch: Chord) => readonly number[], o: { warp?: (b: number) => number; intimate?: boolean } = {}): void {
    for (let k = 0; k < 8; k += 1) {
      const beat = k / 2;
      const set = tones(chordAt(chords, beat));
      const b = o.warp ? o.warp(beat) : beat;
      const t = c.t + b * c.beat + (c.rng() * 2 - 1) * 0.008;
      this.piano(set[BROKEN_PATTERN[k] % set.length], t, 2 * c.beat, vel * (k === 0 ? 1 : k % 2 === 0 ? 0.8 : 0.7), {
        pedal: true,
        intimate: o.intimate,
      });
    }
  }

  /** The listener's personal 8-slot activity signature, in tune with the current mode. */
  signatureBloom(t: number, step: number, mode: ScaleMode, strip: StripId, velScale = 1): void {
    const slots = this.signature.length === 8 ? this.signature : defaultSignature();
    const timbres = [this.bank.celesta, this.bank.harp, this.bank.marimba];
    const reel = this.mix.reel;
    const hold = step * (reel ? 1.08 : 3);
    const release = reel ? (mode === 'minor' ? 0.17 : 0.32) : 0.7;
    slots.forEach((slot, idx) => {
      if (slot.chordDensity === 0) return;
      const time = t + idx * step;
      const degree = clamp(Math.round(slot.noteDegree), 0, 7);
      const densityGain = reel && slot.chordDensity === 2 ? 0.82 : 1;
      const vel = (0.32 + clamp(slot.intensity, 0, 1) * 0.4) * velScale * densityGain;
      const zones = reel && mode === 'major' ? this.bank.celesta : timbres[Math.abs(slot.timbreIndex) % 3];
      const pan = (idx / 7) * 1.2 - 0.6;
      this.sampled(zones, stepToMidi(7 + degree, mode), time, hold, vel, strip, { pan, release });
      if (slot.chordDensity === 2) {
        this.sampled(zones, stepToMidi(5 + degree, mode), time + 0.012, hold, vel * 0.7, strip, {
          pan: -pan * 0.5,
          release,
        });
      }
    });
  }

  dropImpact(t: number, beat: number): void {
    const reel = this.mix.reel;
    this.hit(this.bank.kickDrop, t, reel ? 0.64 : 1, 'drums');
    this.hit(this.bank.subBoom, t, reel ? 0.24 : 0.8, 'fx');
    this.hit(this.bank.crash, t, reel ? 0.29 : 0.62, 'fx');
    this.mix.pump(t, beat);
    this.signatureBloom(t + 0.06, beat / 4, 'minor', 'keys', reel ? 0.42 : 0.95);
  }

  /** Tremolo + analog arp + accelerating snare + riser → dead-air breath before `dropAt`. */
  climaxBuild(start: number, breathAt: number, dropAt: number): void {
    const len = breathAt - start;
    const beat = 60 / MOVEMENTS.polyphony.bpm;
    if (len > 0.3) {
      this.tremolo([50, 57, 60, 64, 65, 69], start, len, 0.22, 0.62, 4 / beat);
      this.riser(start, len, 0.42);
      this.reverseSwell(breathAt, start, 0.5);
      this.sub(26, start, len, 0.32);
      const tones = [62, 65, 69, 72, 74, 72, 69, 65];
      let i = 0;
      for (let t = start; t < breathAt - 0.03; t += beat / 4, i += 1) {
        const p = (t - start) / len;
        this.arp(tones[i % 8] + (p > 0.55 ? 12 : 0), t, beat / 4, 0.4 + p * 0.35, 450 * Math.pow(13, p));
      }
      for (let t = start; t < breathAt - 0.05; ) {
        const p = (t - start) / len;
        this.hit(this.bank.kickDeep, t, 0.42 + p * 0.38, 'drums');
        t += p < 0.5 ? beat : beat / 2;
      }
      const rollStart = start + len * 0.35;
      for (let t = rollStart; t < breathAt - 0.015; ) {
        const p = (t - rollStart) / (breathAt - rollStart);
        this.hit(this.bank.snare, t, 0.16 + 0.5 * p, 'drums', { tone: 2600 + 6000 * p, pan: (p - 0.5) * 0.3 });
        t += beat / 2 - (beat / 2 - beat / 8) * p;
      }
    }
    this.mix.breath(breathAt, dropAt);
    if (dropAt - breathAt > 0.2) this.hit(this.bank.keycapUp, breathAt + (dropAt - breathAt) * 0.55, 0.28, 'fx');
  }

  // ---- Movements ----

  renderBar(scene: AfterEnterSceneId, bar: number, t: number, beat: number): void {
    const c: BarClock = { t, beat, bar, rng: makeRng(bar * 9973 + scene.length * 131 + 7) };
    switch (scene) {
      case 'overture':
        this.renderOverture(c);
        break;
      case 'first_light':
        this.renderFirstLight(c);
        break;
      case 'scale':
        this.renderScale(c);
        break;
      case 'guess_lead':
        this.renderGuess(c);
        break;
      case 'remember_day':
        this.renderRemember(c);
        break;
      case 'polyphony':
        this.renderDrop(c);
        break;
      case 'receipt':
        this.renderReceipt(c);
        break;
      case 'identity':
        this.renderIdentity(c);
        break;
      case 'after_enter':
        this.renderAfterEnter(c);
        break;
    }
  }

  private renderOverture(c: BarClock): void {
    const ch = OVERTURE_CHORDS[c.bar % 4][0];
    const B = c.beat;
    this.piano(ch.bass, c.t + 0.01, 4 * B, 0.34, { pedal: true, intimate: true });
    this.piano(ch.bass + 7, c.t + 0.05, 4 * B, 0.24, { pedal: true });
    this.playPhrase(OVERTURE_FRAGMENTS[c.bar % 4], c, 'minor', (m, t, d, v) => this.piano(m, t, d, v, { pedal: true, intimate: true }), {
      human: 0.016,
      delay: 0.012,
    });
    if (c.bar % 2 === 0) {
      this.bowed(ch.bass + 12, c.t, 8 * B, 0.3, { attack: 1.8, release: 2.4 });
      this.bowed(ch.notes[1], c.t + 0.3, 8 * B, 0.2, { attack: 2.2, release: 2.4 });
      this.bowed(ch.notes[3], c.t + 0.6, 8 * B, 0.16, { attack: 2.4, release: 2.4 });
    }
  }

  private renderFirstLight(c: BarClock): void {
    const chords = FIRST_LIGHT_CHORDS[c.bar % 4];
    const ch = chords[0];
    const B = c.beat;
    const arc = PHRASE_ARC[c.bar % 4];
    this.bowed(ch.bass + 12, c.t, 4 * B + 0.15, 0.5 * arc, { strip: 'cello', attack: 0.2, release: 0.9 });
    if (c.bar >= 1) {
      ch.notes.forEach((n, i) => this.bowed(n, c.t + i * 0.04, 4 * B + 0.2, 0.24, { attack: 0.9, release: 1.4 }));
    }
    this.brokenChord(chords, c, 0.32, (x) => [x.bass, x.bass + 7, x.notes[0], x.notes[1]]);
    this.playPhrase(THEME[c.bar % 8], c, 'minor', (m, t, d, v) => this.piano(m, t, d, v * arc, { pedal: true }), {
      human: 0.014,
      delay: 0.012,
    });
    if (c.bar >= 2) {
      [0.5, 1.5, 2.5, 3.5].forEach((b, k) => {
        const note = ch.notes[(k * 2 + c.bar) % ch.notes.length] + 24;
        this.sampled(k % 2 === 0 ? this.bank.celesta : this.bank.harp, note, c.t + b * B, B, 0.2, 'keys', {
          pan: k % 2 === 0 ? 0.45 : -0.45,
          release: 0.8,
        });
      });
    }
  }

  private renderScale(c: BarClock): void {
    const ch = SCALE_CHORDS[c.bar % 4][0];
    const tones = SCALE_OSTINATO[c.bar % 4];
    const B = c.beat;
    const arc = PHRASE_ARC[c.bar % 4];
    const lift = 0.85 + 0.15 * Math.min(1, c.bar / 4);
    for (let s = 0; s < 16; s += 1) {
      const t = c.t + (s / 4) * B + (c.rng() * 2 - 1) * 0.004;
      const vel = SCALE_OST_VEL[s % 4] * lift;
      const m = tones[SCALE_OST_PATTERN[s]];
      this.piano(m, t, B * 0.3, vel * 0.82, { strip: 'keys', muted: true });
      this.sampled(this.bank.marimba, m + 12, t, 0.2, vel * 0.42, 'keys', { pan: s % 2 === 0 ? -0.3 : 0.3 });
    }
    for (const [b, d, iv, v] of SCALE_BASS) this.synthBass(ch.bass + iv, c.t + b * B, d * B, v, 0.45);
    this.bowed(ch.bass + 12, c.t, 4 * B + 0.1, 0.38, { attack: 0.4, release: 0.8 });
    ch.notes.forEach((n) => this.bowed(n, c.t, 4 * B + 0.2, 0.22 * arc, { attack: 0.5, release: 1 }));
    this.playPhrase(THEME[c.bar % 8], c, 'minor', (m, t, d, v) => this.bowed(m, t, d + 0.08, v * 0.85 * arc, { attack: 0.07, release: 0.35 }), {
      human: 0.008,
    });
    if (c.bar >= 2) {
      this.hit(this.bank.kickDeep, c.t, 0.85, 'drums');
      this.hit(this.bank.kickDeep, c.t + 2.5 * B, 0.68, 'drums');
      if (c.bar % 4 === 3) this.hit(this.bank.kickDeep, c.t + 3.75 * B, 0.5, 'drums');
      this.hit(this.bank.rim, c.t + B, 0.5, 'drums', { pan: 0.12 });
      this.hit(this.bank.rim, c.t + 3 * B, 0.5, 'drums', { pan: 0.12 });
      for (let s = 0; s < 16; s += 1) {
        this.hit(this.bank.shaker, c.t + (s / 4) * B + (c.rng() - 0.5) * 0.006, s % 2 === 1 ? 0.34 : 0.2, 'perc', { pan: -0.35 });
      }
    }
    if (c.bar >= 4) {
      for (let k = 0; k < 4; k += 1) this.hit(this.bank.hatClosed, c.t + (k + 0.5) * B, 0.28, 'perc', { pan: 0.3 });
    }
  }

  private renderGuess(c: BarClock): void {
    const chords = GUESS_CHORDS[c.bar % 4];
    const B = c.beat;
    chords.forEach((ch, idx) => {
      const segLen = (chords[idx + 1]?.at ?? 4) - ch.at;
      for (const [b, d, v] of GUESS_RHODES_HITS) {
        if (b < segLen) this.rhodesChord(ch.notes, c.t + (ch.at + b) * B, d * B, v);
      }
      for (const [b, d, iv, v] of GUESS_BASS) {
        if (b < segLen) this.synthBass(ch.bass + iv, c.t + (ch.at + b) * B, d * B, v, 0.8);
      }
    });
    const hook = GUESS_HOOK[c.bar % 4];
    this.playPhrase(hook, c, 'minor', (m, t, d, v) => this.sampled(this.bank.marimba, m, t, d, v, 'keys', { pan: 0.15 }), { human: 0.004 });
    if (c.bar % 8 >= 4) {
      this.playPhrase(hook, c, 'minor', (m, t, d, v) => this.sampled(this.bank.celesta, m + 12, t, d, v * 0.42, 'keys', { pan: -0.25 }), {
        human: 0.004,
      });
    }
    this.hit(this.bank.kickDeep, c.t, 0.85, 'drums');
    this.hit(this.bank.kickDeep, c.t + 2.5 * B, 0.7, 'drums');
    if (c.bar % 2 === 1) this.hit(this.bank.kickDeep, c.t + 1.75 * B, 0.48, 'drums');
    this.hit(this.bank.rim, c.t + B, 0.55, 'drums', { pan: 0.1 });
    this.hit(this.bank.rim, c.t + 3 * B, 0.55, 'drums', { pan: 0.1 });
    if (c.bar % 8 >= 4) this.hit(this.bank.clap, c.t + 3 * B, 0.34, 'drums');
    const hatVel = [0.34, 0.16, 0.26, 0.16];
    for (let s = 0; s < 16; s += 1) {
      if (s === 14 && c.bar % 2 === 1) continue;
      this.hit(this.bank.hatClosed, c.t + (s / 4) * B + (c.rng() - 0.5) * 0.004, hatVel[s % 4], 'perc', { pan: 0.28 });
    }
    if (c.bar % 2 === 1) this.hit(this.bank.hatOpen, c.t + 3.5 * B, 0.22, 'perc', { pan: 0.28 });
  }

  private renderRemember(c: BarClock): void {
    const chords = REMEMBER_CHORDS[c.bar % 4];
    const arc = PHRASE_ARC[c.bar % 4];
    const warp = (b: number) => b + 0.12 * Math.sin((Math.PI * b) / 4);
    this.brokenChord(chords, c, 0.36 * arc, (x) => [x.bass, ...x.notes], { warp, intimate: true });
    const phrase = c.bar % 8 === 7 ? THEME_NOCTURNE_BAR8 : THEME[c.bar % 8];
    this.playPhrase(phrase, c, 'minor', (m, t, d, v) => this.piano(m, t, d, v * 0.92 * arc, { pedal: true, intimate: true }), {
      warp,
      delay: 0.016,
      human: 0.012,
    });
    for (const [b, d, m, v] of CELLO_COUNTER[c.bar % 8]) {
      this.bowed(m, c.t + warp(b) * c.beat, d * c.beat + 0.1, v, { strip: 'cello', attack: 0.22, release: 0.8 });
    }
  }

  private renderDrop(c: BarClock): void {
    const ch = POLY_CHORDS[c.bar % 4][0];
    const B = c.beat;
    if (c.bar === 0) this.dropImpact(c.t, B);
    else if (c.bar % 4 === 0) this.hit(this.bank.crash, c.t, 0.45, 'fx');
    for (let k = 0; k < 4; k += 1) {
      if (!(c.bar === 0 && k === 0)) this.hit(this.bank.kickDrop, c.t + k * B, k === 0 ? 0.95 : 0.85, 'drums');
      if (k > 0 || c.bar > 0) this.mix.pump(c.t + k * B, B);
      this.hit(this.bank.hatClosed, c.t + (k + 0.5) * B, 0.36, 'perc', { pan: 0.3 });
      this.synthBass(ch.bass, c.t + (k + 0.5) * B, 0.42 * B, 0.6, 0.7);
    }
    for (const k of [1, 3]) {
      this.hit(this.bank.clap, c.t + k * B, 0.6, 'drums');
      this.hit(this.bank.snare, c.t + k * B, 0.4, 'drums');
    }
    if (c.bar % 2 === 1) this.hit(this.bank.hatOpen, c.t + 3.5 * B, 0.3, 'perc', { pan: -0.3 });
    for (let s = 0; s < 16; s += 1) this.hit(this.bank.shaker, c.t + (s / 4) * B, s % 2 === 1 ? 0.24 : 0.14, 'perc', { pan: -0.4 });
    if (c.bar % 4 === 3) {
      for (let s = 12; s < 16; s += 1) this.hit(this.bank.snare, c.t + (s / 4) * B, 0.22 + (s - 12) * 0.1, 'drums', { tone: 6000 });
    }
    this.sub(ch.bass - 12, c.t, 4 * B, 0.85);
    this.supersaw(ch.notes, c.t, 4 * B, 0.62);
    ch.notes.slice(-3).forEach((n) => this.bowed(n + 12, c.t, 4 * B, 0.4, { attack: 0.08, release: 0.5 }));
    const phrase = c.bar % 8 === 3 ? THEME_DROP_BAR4 : THEME[c.bar % 8];
    this.playPhrase(phrase, c, 'minor', (m, t, d, v) => {
      this.lead(m + 12, t, d, v);
      this.bowed(m + 12, t, d + 0.05, v * 0.5, { attack: 0.05, release: 0.4 });
    }, { human: 0.003 });
  }

  private renderReceipt(c: BarClock): void {
    const ch = RECEIPT_CHORDS[c.bar % 4][0];
    const next = RECEIPT_CHORDS[(c.bar + 1) % 4][0];
    const B = c.beat;
    const jitter = () => (c.rng() * 2 - 1) * 0.008;
    RECEIPT_WALK[c.bar % 4].forEach((m, k) => {
      this.sampled(this.bank.uprightBass, m, c.t + k * B + jitter(), 0.95 * B, k === 0 ? 0.78 : 0.66, 'bass', { release: 0.12 });
    });
    const ride: readonly (readonly [number, number])[] = [
      [0, 0.5],
      [1, 0.46],
      [1.6, 0.3],
      [2, 0.5],
      [3, 0.46],
      [3.6, 0.3],
    ];
    for (const [b, v] of ride) this.hit(this.bank.ride, c.t + b * B + jitter(), v, 'perc', { pan: 0.35 });
    for (const b of [1, 3]) {
      this.hit(this.bank.hatClosed, c.t + b * B, 0.22, 'perc', { pan: 0.25, tone: 7000 });
      this.hit(this.bank.brushTap, c.t + b * B + jitter(), 0.42, 'drums', { pan: -0.1 });
    }
    for (const b of [0, 2]) this.hit(this.bank.brushSwish, c.t + b * B, 0.3, 'drums', { pan: -0.15 });
    for (let k = 0; k < 4; k += 1) this.hit(this.bank.kickSoft, c.t + k * B, 0.22, 'drums');
    this.rhodesChord(ch.notes, c.t + jitter(), 0.55 * B, 0.5);
    this.rhodesChord(ch.notes, c.t + 1.6 * B + jitter(), 0.35 * B, 0.42);
    if (c.bar % 2 === 1) this.rhodesChord(next.notes, c.t + 3.6 * B + jitter(), 0.5 * B, 0.4);
    for (const [b, d, m, v] of RECEIPT_LICK[c.bar % 4]) {
      this.sampled(this.bank.rhodes, m, c.t + b * B + jitter(), d * B, v, 'keys', { pan: 0.2 });
    }
    for (const b of [2.6, 3.8]) this.hit(this.bank.printerTick, c.t + b * B, 0.3, 'perc', { pan: 0.5, rate: 0.97 + c.rng() * 0.06 });
  }

  private renderIdentity(c: BarClock): void {
    const ch = IDENTITY_CHORDS[c.bar % 4][0];
    const B = c.beat;
    const arc = PHRASE_ARC[c.bar % 4];
    this.bowed(ch.bass + 12, c.t, 4 * B + 0.15, 0.55, { strip: 'cello', attack: 0.25, release: 1 });
    ch.notes.forEach((n, i) => this.bowed(n, c.t + i * 0.03, 4 * B + 0.25, 0.26 * arc, { attack: 0.7, release: 1.4 }));
    this.choir(ch.notes[1], c.t, 4 * B + 0.3, 0.32);
    this.choir(ch.notes[3], c.t + 0.1, 4 * B + 0.3, 0.28);
    this.playPhrase(THEME[c.bar % 8], c, 'major', (m, t, d, v) => {
      this.bowed(m, t, d + 0.1, v * 0.9 * arc, { attack: 0.09, release: 0.5 });
      this.bowed(m - 12, t + 0.008, d + 0.1, v * 0.5 * arc, { attack: 0.1, release: 0.5 });
    }, { human: 0.008 });
    for (let k = 0; k < 8; k += 1) {
      const m = ch.notes[BROKEN_PATTERN[k]] + 12;
      this.piano(m, c.t + (k / 2) * B + (c.rng() * 2 - 1) * 0.008, 2 * B, k === 0 ? 0.3 : 0.22, { pedal: true });
    }
    if (c.bar % 4 === 0) {
      ch.notes.forEach((n, i) => this.sampled(this.bank.harp, n + 12, c.t + i * 0.05, 2 * B, 0.3, 'keys', { pan: -0.3 + i * 0.2 }));
    }
    if (c.bar % 2 === 1 && c.bar % 4 !== 3) {
      [2, 2.5, 3, 3.5].forEach((b, k) => {
        this.sampled(this.bank.celesta, ch.notes[k] + 24, c.t + b * B, B, 0.18, 'keys', { pan: 0.4 - k * 0.25, release: 0.8 });
      });
    }
    this.hit(this.bank.kickSoft, c.t, 0.5, 'drums');
    this.hit(this.bank.kickSoft, c.t + 2 * B, 0.38, 'drums');
    if (c.bar % 4 === 3) this.signatureBloom(c.t + 2 * B, B / 4, 'major', 'keys', 0.9);
  }

  private renderAfterEnter(c: BarClock): void {
    if (c.bar > 3) return;
    const ch = AFTER_CHORDS[c.bar][0];
    const B = c.beat;
    if (c.bar === 3) {
      this.piano(ch.bass, c.t, 9 * B, 0.36, { pedal: true, intimate: true });
      ch.notes.forEach((n, i) => this.piano(n, c.t + 0.04 + i * 0.075, 9 * B, 0.42 - i * 0.022, { pedal: true }));
      return;
    }
    if (c.bar <= 1) {
      const vel = c.bar === 0 ? 0.26 : 0.17;
      ch.notes.forEach((n) => this.bowed(n, c.t, 4 * B + 0.4, vel, { attack: 1.1, release: 2.2 }));
      if (c.bar === 0) this.bowed(ch.bass + 12, c.t, 8 * B, 0.36, { strip: 'cello', attack: 0.6, release: 2 });
    }
    const lhBeats = c.bar === 2 ? [0, 2] : [0, 1, 2, 3];
    const lh = [ch.bass, ch.bass + 7, ch.notes[1], ch.bass + 7];
    lhBeats.forEach((b, k) => this.piano(lh[k % lh.length], c.t + b * B + (c.rng() * 2 - 1) * 0.01, 2 * B, k === 0 ? 0.3 : 0.22, { pedal: true, intimate: true }));
    this.playPhrase(AFTER_MELODY[c.bar], c, 'major', (m, t, d, v) => this.piano(m, t, d, v, { pedal: true, intimate: true }), {
      delay: 0.018,
      human: 0.014,
    });
    if (c.bar === 0) {
      this.sampled(this.bank.celesta, 81, c.t + 2 * B, 2 * B, 0.14, 'keys', { pan: 0.35, release: 1 });
      this.sampled(this.bank.celesta, 90, c.t + 2.5 * B, 2 * B, 0.12, 'keys', { pan: -0.35, release: 1 });
    }
  }

  // ---- Interactive cues ----

  keycap(down: boolean, t: number): void {
    this.hit(down ? this.bank.keycapDown : this.bank.keycapUp, t, down ? 0.9 : 0.8, 'foley', { rate: 0.985 + Math.random() * 0.03 });
  }

  private playInstrumentNote(kind: number, midi: number, time: number, dur: number, vel: number, pan = 0): void {
    if (kind === 0) this.piano(midi, time, dur * 1.6, vel, { strip: 'ui', pedal: true });
    else if (kind === 1) this.sampled(this.bank.rhodes, midi, time, dur * 1.4, vel, 'ui', { release: 0.5, pan });
    else if (kind === 2) this.sampled(this.bank.marimba, midi, time, dur, vel, 'ui', { pan });
    else if (kind === 3) this.sampled(this.bank.celesta, midi, time, dur * 1.6, vel * 0.85, 'ui', { release: 0.8, pan });
    else this.sampled(this.bank.cello, midi, time, dur * 1.1, vel, 'ui', { attack: 0.06, release: 0.45, tone: 4800, pan });
  }

  modelHoverNote(instrumentIndex: number, t: number, mode: ScaleMode): void {
    const kind = ((Math.trunc(instrumentIndex) % 5) + 5) % 5;
    const anchorSteps = [4, 7, 9, 11, 0];
    const midi = stepToMidi(anchorSteps[kind] ?? 4, mode);
    this.playInstrumentNote(kind, midi, t, 0.28, 0.36);
  }

  modelSolo(instrumentIndex: number, t: number, mode: ScaleMode): void {
    const kind = ((Math.trunc(instrumentIndex) % 5) + 5) % 5;
    const beat = 0.21;
    const contours: readonly (readonly number[])[] = [
      [4, 7, 6, 4, 9],
      [4, 7, 8, 6, 7],
      [7, 9, 11, 9, 14],
      [11, 14, 13, 11, 16],
      [-3, 0, -1, -3, 2],
    ];
    const lengths = [1, 1, 1, 2, 3];
    let at = 0;
    contours[kind].forEach((step, i) => {
      const midi = stepToMidi(step, mode);
      const time = t + at * beat;
      const dur = lengths[i] * beat;
      const vel = i === 0 || i === 4 ? 0.7 : 0.58;
      this.playInstrumentNote(kind, midi, time, dur, vel);
      at += lengths[i];
    });
    this.mix.duckMusic(t, at * beat + 0.4);
  }

  modelEnsemble(instrumentIndices: readonly number[], t: number, mode: ScaleMode): void {
    const voices = instrumentIndices.slice(0, 3);
    if (voices.length === 0) return;
    const chordSteps = [0, 4, 7];
    const resolveSteps = [7, 9, 11];
    const pans = [-0.28, 0, 0.28];
    voices.forEach((inst, idx) => {
      const kind = ((Math.trunc(inst) % 5) + 5) % 5;
      const tEntry = t + idx * 0.22;
      const pan = pans[idx] ?? 0;
      this.playInstrumentNote(kind, stepToMidi(chordSteps[idx] ?? 4, mode), tEntry, 0.55, 0.56, pan);
      this.playInstrumentNote(kind, stepToMidi(resolveSteps[idx] ?? 7, mode), t + 0.72 + idx * 0.06, 0.85, 0.52, pan);
    });
    this.sampled(this.bank.celesta, stepToMidi(14, mode), t + 0.82, 0.75, 0.34, 'ui', { release: 0.9 });
    this.mix.duckMusic(t, 1.8);
  }

  ticketPunch(t: number): void {
    this.hit(this.bank.ticketPunch, t, 0.85, 'foley');
    this.sampled(this.bank.celesta, 81, t + 0.04, 0.3, 0.42, 'ui', { pan: -0.2, release: 0.6 });
    this.sampled(this.bank.celesta, 86, t + 0.12, 0.5, 0.48, 'ui', { pan: 0.2, release: 0.8 });
  }

  printerTick(t: number): void {
    this.hit(this.bank.printerTick, t, 0.55, 'foley', { rate: 0.96 + Math.random() * 0.08, pan: 0.15 });
  }

  paperTear(t: number): void {
    this.hit(this.bank.paperTear, t, 0.8, 'foley');
  }

  laserEtch(t: number): void {
    this.hit(this.bank.glassShimmer, t, 0.55, 'ui');
  }

  // ---- 8-second highlight reel: 3 + 3 + 3 + 3 + 4, 120 BPM ----

  private reelInhale(t: number, impact: number): void {
    const len = impact - t;
    this.reverseSwell(impact, t, 0.26);
    this.riser(t, len, 0.17);
    for (const [m, pan] of [[64, -0.28], [69, 0.28]] as const) {
      this.sampled(this.bank.strings, m, t, len - 0.012, 0.32, 'strings', {
        attack: 0.045,
        release: 0.21,
        pan,
        tone: 5600,
        toneEnd: 820,
      });
    }
    // Two registers fold into A; C# points to the D at impact.
    for (const [at, m, cutoff] of [
      [0, 76, 4400],
      [0.0625, 61, 3100],
      [0.125, 73, 2100],
      [0.175, 64, 1450],
      [0.218, 69, 950],
    ] as const) {
      this.arp(m, t + at, 0.055, 0.32, cutoff);
    }
    const pull = this.osc('sine', midiToHz(33), t, impact);
    pull.frequency.setValueAtTime(midiToHz(33), t);
    pull.frequency.exponentialRampToValueAtTime(midiToHz(37), impact - 0.012);
    const env = this.ctx.createGain();
    env.gain.setValueAtTime(0, t);
    env.gain.linearRampToValueAtTime(0.026, t + 0.075);
    env.gain.linearRampToValueAtTime(0.115, impact - 0.036);
    env.gain.linearRampToValueAtTime(0, impact - 0.004);
    pull.connect(env);
    env.connect(this.route('bass'));
    this.track([pull], t, impact);
    this.hit(this.bank.glassShimmer, impact - 0.092, 0.075, 'fx', { pan: 0.16 });
  }

  renderReel(t0: number, foleyOnly = false): void {
    const T = (seconds: number) => t0 + seconds;
    const B = 0.5;
    const impact = T(4.78);
    // No random detune: live, offline and exported attacks should agree.
    this.hit(this.bank.keycapDown, t0, 0.48, 'foley');
    this.hit(this.bank.keycapUp, impact - 0.042, 0.19, 'foley', { rate: 1.06 });
    this.hit(this.bank.keycapUp, T(7.55), 0.23, 'foley', { rate: 0.96 });
    if (foleyOnly) return;

    const bell = (m: number, s: number, v: number, pan: number, hold = 0.24) =>
      this.sampled(this.bank.celesta, m, T(s), hold, v, 'keys', { pan, release: 0.48 });
    const bow = (m: number, s: number, off: number, v: number, pan = 0, attack = 0.14, release = 0.48) =>
      this.bowed(m, T(s), off - s, v, { pan, attack, release });

    // Pickup and afterglow, not four new downbeat crashes.
    for (const [cut, m, air, pan] of [
      [1.5, 69, 0.105, -0.26],
      [3, 74, 0.13, 0.28],
      [4.5, 81, 0.15, -0.15],
      [6, 86, 0.085, 0.2],
    ] as const) {
      this.reverseSwell(T(cut), T(cut - 0.24), air);
      if (cut < 6) this.hit(this.bank.brushSwish, T(cut - 0.19), air * 0.65, 'perc', { pan });
      if (cut === 1.5) this.piano(m, T(cut - 0.1875), 0.54, 0.49, { pedal: true });
      else bell(m, cut - 0.1875, cut === 6 ? 0.22 : 0.18, pan, 0.55);
    }

    // I. The common D/A pair is a single bow across the first edit.
    this.piano(38, T(0.04), 1.08, 0.39, { pedal: true });
    this.piano(45, T(0.095), 1.14, 0.29, { pedal: true });
    bow(50, 0.055, 1.69, 0.39, -0.08, 0.22, 0.55);
    bow(62, 0.14, 2.24, 0.27, -0.22, 0.36);
    bow(65, 0.22, 1.92, 0.23, 0.25, 0.41);
    bow(69, 0.27, 1.99, 0.22, 0.1, 0.38);
    bow(64, 0.49, 1.12, 0.18, -0.1, 0.21, 0.36);
    this.piano(69, T(0.125), 0.29, 0.46, { pedal: true, intimate: true });
    this.piano(74, T(0.5), 0.48, 0.62, { pedal: true });
    bell(86, 0.75, 0.23, 0.36, 0.53);
    this.piano(72, T(1), 0.25, 0.45, { pedal: true });
    this.piano(53, T(1.375), 0.12, 0.26, { muted: true, strip: 'keys' });

    // II. The 16th-note engine dovetails into the scanner rather than stopping at 3.
    bow(46, 1.45, 2.33, 0.33, -0.12);
    bow(57, 1.38, 3.32, 0.25, 0.18, 0.25);
    bow(48, 2.42, 3.79, 0.32, -0.12);
    bow(64, 2.43, 2.95, 0.24, 0.24, 0.14, 0.33);
    bow(67, 2.52, 3.72, 0.22, -0.26);
    this.synthBass(46, T(1.5), 0.57, 0.53, 0.34);
    this.synthBass(46, T(2.25), 0.16, 0.36, 0.4);
    this.synthBass(48, T(2.5), 0.54, 0.48, 0.42);
    for (const [s, v] of [
      [1.5, 0.47],
      [2.5, 0.43],
      [3, 0.46],
      [4, 0.39],
    ] as const) {
      this.hit(this.bank.kickDeep, T(s), v, 'drums');
    }
    this.hit(this.bank.rim, T(2), 0.28, 'drums', { pan: 0.12 });
    const orbit = [46, 53, 57, 62];
    const scan = [48, 55, 57, 64];
    const lift = [48, 55, 58, 62];
    for (let k = 0; k < 16; k += 1) {
      const s = 1.5 + (k * B) / 4;
      const tones = k < 8 ? orbit : k < 12 ? scan : lift;
      const v = SCALE_OST_VEL[k % 4] * (k < 12 ? 0.61 : 0.46 - 0.085 * (k - 12));
      this.piano(tones[SCALE_OST_PATTERN[k]], T(s), 0.104, v, { muted: true, strip: 'keys' });
      this.hit(this.bank.shaker, T(s), v * (k % 2 ? 0.58 : 0.3), 'perc', { pan: -0.32 });
      if (k % 4 === 2) this.hit(this.bank.hatClosed, T(s), 0.13, 'perc', { pan: 0.32 });
    }
    for (const [s, m, pan] of [
      [1.68, 65, -0.36],
      [1.8, 69, 0],
      [1.92, 74, 0.36],
    ] as const) {
      this.sampled(this.bank.marimba, m, T(s), 0.18, 0.32, 'keys', { pan, release: 0.27 });
    }
    const theme: readonly MidiEvent[] = [
      [1.75, 0.23, 65, 0.39],
      [2, 0.23, 67, 0.42],
      [2.25, 0.23, 69, 0.45],
      [2.5, 0.24, 70, 0.49],
      [2.75, 0.24, 69, 0.42],
      [3, 0.44, 67, 0.4],
    ];
    for (const [s, d, m, v] of theme) {
      bow(m, s, s + d, v, 0.08, 0.055, 0.29);
      this.piano(m, T(s), d, v * 0.72);
    }

    // III. C pedal, Gm9 upper structure, then A7sus4. No dead-air automation.
    this.synthBass(36, T(3.125), 0.57, 0.42, 0.32);
    bow(58, 2.96, 3.82, 0.3, -0.18);
    bow(65, 3.04, 3.86, 0.28, 0.21);
    bow(62, 3.08, 4.42, 0.26, -0.12, 0.15, 0.22);
    this.piano(74, T(3.375), 0.51, 0.38, { pedal: true });
    bell(86, 3.5, 0.31, 0.26, 0.48);
    this.hit(this.bank.glassShimmer, T(3.34), 0.08, 'fx', { pan: -0.17 });
    this.riser(T(3.1), 1.4, 0.13);
    this.tremolo([57, 62, 67], T(3.36), 1.21, 0.075, 0.21, 8);
    const climb = [55, 58, 62, 65, 69, 74, 77, 81, 69, 74, 76, 79];
    climb.forEach((m, i) => this.arp(m, T(3 + (i * B) / 4), 0.088, 0.28 + 0.014 * i, 680 + i * 320));
    for (const [i, s] of [3.5, 3.75, 4, 4.125, 4.25, 4.34375, 4.40625].entries()) {
      this.hit(this.bank.snare, T(s), 0.09 + 0.021 * i, 'drums', { tone: 2200 + 630 * i });
    }
    bow(45, 3.94, 4.57, 0.38, -0.09, 0.095, 0.28);
    bow(64, 3.94, 5.07, 0.26, 0.22, 0.12, 0.42);
    bow(69, 4.06, 5.34, 0.25, -0.19, 0.16);
    bow(67, 4.02, 4.61, 0.25, 0.08, 0.12, 0.24);
    this.piano(61, T(4.5), 0.135, 0.31, { muted: true });
    this.reelInhale(T(4.5), impact);

    // IV. Only one downstroke. Let the kick/boom speak before adding sustained lows.
    this.dropImpact(impact, B);
    this.sub(26, T(4.91), 0.24, 0.3);
    this.synthBass(38, T(5), 0.16, 0.43, 0.54);
    this.hit(this.bank.hatClosed, T(5), 0.17, 'perc', { pan: 0.26 });
    this.hit(this.bank.kickSoft, T(5.25), 0.42, 'drums');
    this.mix.pump(T(5.25), B);
    this.hit(this.bank.clap, T(5.25), 0.21, 'drums');
    this.hit(this.bank.shaker, T(5.375), 0.11, 'perc', { pan: -0.25 });
    this.hit(this.bank.brushSwish, T(5.5), 0.085, 'perc', { pan: 0.22 });
    this.synthBass(34, T(5.27), 0.235, 0.42, 0.32);
    this.synthBass(36, T(5.625), 0.205, 0.32, 0.2);
    this.supersaw([53, 57, 60, 64, 69], impact, 0.39, 0.49);
    this.supersaw([53, 57, 60, 62], T(5.25), 0.26, 0.4);
    this.supersaw([55, 57, 62, 64], T(5.625), 0.25, 0.33);
    bow(50, 4.78, 5.14, 0.35, -0.15, 0.06, 0.32);
    bow(65, 4.78, 5.45, 0.34, 0.23, 0.06, 0.26);
    bow(72, 4.78, 5.53, 0.29, -0.21, 0.065, 0.26);
    bow(74, 4.79, 6.35, 0.3, 0.24, 0.085);
    bow(76, 5.63, 6.51, 0.24, -0.2, 0.11);
    for (const [s, d, m, v] of [
      [4.78, 0.39, 86, 0.65],
      [5.25, 0.21, 84, 0.51],
      [5.5, 0.32, 81, 0.54],
    ] as const) {
      this.lead(m, T(s), d, v);
      bow(m - 12, s, s + d + 0.045, v * 0.47, 0.08, 0.045, 0.3);
    }
    bow(81, 5.49, 6.64, 0.33, -0.24, 0.09, 0.58);

    // V. Let D, A and E stay still; walk the inner voices up to F# and C#.
    this.piano(38, T(6), 0.93, 0.46, { pedal: true });
    AFTER_CHORDS[3][0].notes.forEach((m, i) => {
      this.piano(m, T(6.025 + i * 0.049), 0.88 - i * 0.035, 0.38 - i * 0.016, { pedal: true });
    });
    bow(50, 5.98, 7.13, 0.38, -0.09, 0.145, 0.58);
    bow(57, 6, 7.11, 0.26, 0.21, 0.21, 0.51);
    bow(61, 6.045, 6.99, 0.21, -0.22, 0.23, 0.46);
    bow(66, 6.015, 7.08, 0.29, 0.16, 0.19, 0.5);
    this.choir(62, T(5.96), 0.94, 0.2);
    this.choir(69, T(6.035), 0.94, 0.18);
    bell(78, 6.16, 0.22, -0.33);
    bell(81, 6.26, 0.21, 0);
    bell(86, 6.36, 0.23, 0.33, 0.42);
    this.signatureBloom(T(6.5), B / 4, 'major', 'keys', 0.32);
    this.piano(69, T(6.75), 0.36, 0.26, { pedal: true });
    this.piano(74, T(7), 0.28, 0.31, { pedal: true });
  }
}

// ---------------------------------------------------------------------------
// Public API
// ---------------------------------------------------------------------------

const REEL_SECONDS = 8;
type ReelSound = Exclude<AudioMode, 'mute'>;

function placeReel(
  ctx: BaseAudioContext,
  destination: AudioNode,
  signatureSlots: SignatureSlot[],
  startOffsetSec: number,
  bank: AcousticSampleBank,
  mode: ReelSound
): void {
  const mix = new StudioMixer(ctx, destination, true);
  const band = new Band(ctx, mix, bank);
  band.signature = signatureSlots;
  const now = ctx.currentTime;
  const t0 = now + startOffsetSec;
  mix.setMode(mode, now, true);
  mix.setTempo(0.5, now);
  mix.setSpace(0.78, now);
  band.renderReel(t0, mode === 'sfx');
  const gain = mix.output.gain;
  gain.setValueAtTime(0, t0);
  gain.linearRampToValueAtTime(MASTER_TRIM, t0 + 0.004);
  gain.setValueAtTime(MASTER_TRIM, t0 + 7.65);
  // Sample a half-cosine with linear segments; exact zero, no exponential to zero.
  for (let i = 1; i <= 24; i += 1) {
    const x = i / 24;
    gain.linearRampToValueAtTime(
      i === 24 ? 0 : MASTER_TRIM * (0.5 + 0.5 * Math.cos(Math.PI * x)),
      t0 + (i === 24 ? 7.99 : 7.65 + 0.34 * x)
    );
  }
}

/** One 120 BPM reel. Pass offset 0 for an exactly eight-second offline context. */
export function scheduleHighlightReelScore(
  ctx: BaseAudioContext,
  destination: AudioNode,
  signatureSlots: SignatureSlot[],
  startOffsetSec = 0.05
): void {
  const bank = getOrCreateAcousticSampleBank(ctx);
  warmAcousticSampleBank(ctx, Number.POSITIVE_INFINITY);
  placeReel(ctx, destination, signatureSlots, startOffsetSec, bank, 'full');
}

/** Shared master for capture and preview. No AudioContext or DOM required to import. */
export async function renderHighlightReelBuffer(
  sampleRate: number,
  signatureSlots: SignatureSlot[],
  mode: ReelSound = 'full',
  sharedBank?: AcousticSampleBank
): Promise<AudioBuffer> {
  const offline = new OfflineAudioContext(2, Math.round(sampleRate * REEL_SECONDS), sampleRate);
  const bank = sharedBank ?? getOrCreateAcousticSampleBank(offline);
  placeReel(offline, offline.destination, signatureSlots, 0, bank, mode);
  return offline.startRendering();
}

function reelOutputTime(ctx: AudioContext, nowMs: number): number {
  const stamp = ctx.getOutputTimestamp?.();
  if (stamp?.performanceTime && stamp.contextTime !== undefined) {
    return stamp.contextTime + (nowMs - stamp.performanceTime) / 1000;
  }
  return (
    ctx.currentTime -
    (ctx.baseLatency || 0) -
    (ctx.outputLatency || 0) +
    (nowMs - performance.now()) / 1000
  );
}

export class AfterEnterScoreEngine {
  private ctx: AudioContext | null = null;
  private mixer: StudioMixer | null = null;
  private analyser: AnalyserNode | null = null;
  private fftBins: Uint8Array<ArrayBuffer> | null = null;
  private band: Band | null = null;

  private audioMode: AudioMode = 'full';
  private scene: AfterEnterSceneId = 'overture';
  private signatureSlots: SignatureSlot[] = [];
  private isPlaying = false;
  private isPaused = false;
  private isSlowMo = false;

  private timerId: number | null = null;
  private warmTimerId: number | null = null;
  private dropTimerId: number | null = null;
  private nextBarTime = 0;
  private barIndex = 0;
  /** Absolute context time of the planned/fired climax drop; 0 = none. */
  private dropAt = 0;
  private dropFired = false;
  private onClimaxDropCallback: (() => void) | null = null;
  private stageGate: GainNode | null = null;
  private reelEpochMs: number | null = null;
  private reelGeneration = 0;
  private reelCache: Partial<Record<ReelSound, Promise<AudioBuffer>>> = {};
  private reelVoice: { source: AudioBufferSourceNode; gate: GainNode; origin: number } | null = null;
  private suspendTimer: number | null = null;

  /** The exact performance.now() epoch owned by the canvas, or null on exit. */
  public setReelPreview(epochMs: number | null): void {
    if (this.reelEpochMs === epochMs) return;
    const wasActive = this.reelEpochMs !== null;
    this.reelEpochMs = epochMs;
    if (this.scene !== 'after_enter' || !this.ctx || !this.isPlaying) return;
    if (epochMs !== null) {
      if (!wasActive) {
        this.stopTimer();
        this.band?.endSection(this.ctx.currentTime);
        this.stageGate?.gain.setTargetAtTime(0, this.ctx.currentTime, 0.009);
      }
      this.syncReel();
    } else {
      this.stopReelVoice();
      this.enterMovement('after_enter');
    }
  }

  /** Use the sound device as the long-running clock once a loop has joined. */
  public reelTime(nowMs: number, epochMs: number): number {
    const ctx = this.ctx;
    const voice = this.reelVoice;
    const elapsed =
      voice && ctx?.state === 'running' && epochMs === this.reelEpochMs
        ? reelOutputTime(ctx, nowMs) - voice.origin
        : (nowMs - epochMs) / 1000;
    return Math.max(0, elapsed) % REEL_SECONDS;
  }

  private stopReelVoice(): void {
    ++this.reelGeneration;
    const voice = this.reelVoice;
    this.reelVoice = null;
    if (!voice) return;
    const { source, gate } = voice;
    const ctx = source.context;
    const now = ctx.currentTime;
    gate.gain.cancelScheduledValues(now);
    if (ctx.state !== 'running') {
      gate.gain.setValueAtTime(0, now);
      source.stop(now);
      source.disconnect();
      gate.disconnect();
      return;
    }
    gate.gain.setTargetAtTime(0, now, 0.004);
    source.stop(now + 0.048);
  }

  private syncReel(): void {
    this.stopReelVoice();
    const generation = this.reelGeneration;
    const ctx = this.ctx;
    const analyser = this.analyser;
    const epoch = this.reelEpochMs;
    const mode = this.audioMode;
    if (
      !ctx ||
      !analyser ||
      !this.band ||
      epoch === null ||
      this.scene !== 'after_enter' ||
      !this.isPlaying ||
      this.isPaused ||
      mode === 'mute' ||
      ctx.state !== 'running' ||
      typeof OfflineAudioContext === 'undefined'
    ) {
      return;
    }
    const pending = (this.reelCache[mode] ??= renderHighlightReelBuffer(
      ctx.sampleRate,
      this.signatureSlots,
      mode,
      this.band.bank
    ));
    void pending.then(
      (buffer) => {
        if (generation !== this.reelGeneration || ctx !== this.ctx || ctx.state !== 'running') return;
        const source = ctx.createBufferSource();
        source.buffer = buffer;
        source.loop = true;
        source.loopStart = 0;
        source.loopEnd = buffer.duration;
        const gate = ctx.createGain();
        gate.gain.value = 0;
        source.connect(gate);
        gate.connect(analyser);
        source.onended = () => {
          source.disconnect();
          gate.disconnect();
        };
        // A slow first bake joins the visible phase. Never reset the visual epoch on completion.
        const nowMs = performance.now();
        const audible = reelOutputTime(ctx, nowMs);
        const when = ctx.currentTime + 0.012;
        const origin = audible - (nowMs - epoch) / 1000;
        const offset = (((when - origin) % buffer.duration) + buffer.duration) % buffer.duration;
        gate.gain.setTargetAtTime(1, when, 0.006);
        source.start(when, offset);
        this.reelVoice = { source, gate, origin };
      },
      () => {
        // Optional preview stays visual-only. Do not poison subsequent user attempts.
        if (this.reelCache[mode] === pending) delete this.reelCache[mode];
      }
    );
  }

  private readonly onReelContextState = (): void => {
    if (this.reelEpochMs !== null) this.syncReel();
  };

  private cancelPendingSuspend(): void {
    if (this.suspendTimer === null) return;
    window.clearTimeout(this.suspendTimer);
    this.suspendTimer = null;
  }

  public setSignature(slots: SignatureSlot[]): void {
    if (this.signatureSlots === slots) return;
    this.signatureSlots = slots;
    if (this.band) this.band.signature = slots;
    this.reelCache = {};
    if (this.reelEpochMs !== null) this.syncReel();
  }

  public setOnClimaxDrop(cb: (() => void) | null): void {
    this.onClimaxDropCallback = cb;
  }

  public unlockAndStart(scene: AfterEnterSceneId): boolean {
    if (typeof window === 'undefined') return false;
    // Legacy Safari exposes the same constructor under a vendor prefix.
    const legacyCtor = 'webkitAudioContext' in window ? (window.webkitAudioContext as typeof AudioContext) : undefined;
    const AudioCtor = window.AudioContext ?? legacyCtor;
    if (!AudioCtor) return false;

    try {
      if (!this.ctx) {
        const ctx = new AudioCtor();
        const analyser = ctx.createAnalyser();
        analyser.fftSize = 256;
        analyser.smoothingTimeConstant = 0.78;
        analyser.connect(ctx.destination);
        const stageGate = ctx.createGain();
        stageGate.connect(analyser);
        const mixer = new StudioMixer(ctx, stageGate);
        this.stageGate = stageGate;
        ctx.addEventListener('statechange', this.onReelContextState);
        const bank = getOrCreateAcousticSampleBank(ctx);
        warmAcousticSampleBank(ctx, 24);
        const band = new Band(ctx, mixer, bank);
        band.signature = this.signatureSlots;
        this.ctx = ctx;
        this.mixer = mixer;
        this.analyser = analyser;
        this.fftBins = new Uint8Array(new ArrayBuffer(analyser.frequencyBinCount));
        this.band = band;
        this.warmInBackground();
      }
      this.cancelPendingSuspend();
      if (this.ctx.state === 'suspended') {
        void this.ctx.resume();
      }
      this.applyMode();
      const wasPlaying = this.isPlaying;
      this.isPlaying = true;
      this.isPaused = false;
      if (!wasPlaying || scene !== this.scene) this.enterMovement(scene);
      else if (this.reelEpochMs !== null) this.syncReel();
      this.startScheduler();
      return true;
    } catch {
      return false;
    }
  }

  public setAudioMode(mode: AudioMode): void {
    if (mode === this.audioMode) return;
    this.audioMode = mode;
    this.applyMode();
    if (this.reelEpochMs !== null) this.syncReel();
  }

  public setSlowMo(enabled: boolean): void {
    if (this.isSlowMo === enabled) return;
    this.isSlowMo = enabled;
    if (enabled && this.scene === 'polyphony' && this.ctx && this.band && this.isPlaying) {
      const now = this.ctx.currentTime;
      this.band.endSection(now);
      this.planClimax(now, now + CLIMAX_REPLAY_DELAY_SEC);
    }
  }

  public setMovement(scene: AfterEnterSceneId): void {
    if (this.scene === scene) return;
    if (this.ctx && this.isPlaying) this.enterMovement(scene);
    else this.scene = scene;
  }

  public triggerClimaxDropNow(): void {
    if (!this.ctx || !this.band || this.audioMode === 'mute') return;
    const now = this.ctx.currentTime;
    if (this.scene === 'polyphony' && this.isPlaying) {
      const delta = this.dropAt - now;
      if (this.dropAt > 0 && delta > -0.5 && delta < 0.3) {
        // The scheduled drop is landing right now: just keep visuals in sync.
        if (!this.dropFired) {
          this.dropFired = true;
          this.clearDropTimer();
          this.onClimaxDropCallback?.();
        }
        return;
      }
      this.band.endSection(now);
      this.dropAt = now + 0.03;
      this.dropFired = true;
      this.clearDropTimer();
      this.nextBarTime = this.dropAt;
      this.barIndex = 0;
      this.schedulerTick();
    } else if (this.audioMode === 'full') {
      this.band.dropImpact(now + 0.02, 60 / MOVEMENTS.polyphony.bpm);
    }
    this.onClimaxDropCallback?.();
  }

  public pause(): void {
    if (this.isPaused) return;
    this.isPaused = true;
    this.stopTimer();
    this.clearDropTimer();
    this.stopReelVoice();
    const ctx = this.ctx;
    if (!ctx || ctx.state !== 'running') return;
    if (this.reelEpochMs === null) {
      void ctx.suspend();
      return;
    }
    this.suspendTimer = window.setTimeout(() => {
      this.suspendTimer = null;
      if (this.isPaused && this.ctx === ctx && ctx.state === 'running') void ctx.suspend();
    }, 60);
  }

  public resume(): void {
    if (!this.isPlaying) return;
    this.cancelPendingSuspend();
    this.isPaused = false;
    if (this.ctx?.state === 'suspended') void this.ctx.resume();
    if (this.dropAt > 0 && !this.dropFired) this.armDropTimer();
    if (this.reelEpochMs !== null) this.syncReel();
    this.startScheduler();
  }

  public dispose(): void {
    this.cancelPendingSuspend();
    this.reelEpochMs = null;
    this.stopReelVoice();
    this.reelCache = {};
    this.isPlaying = false;
    this.isPaused = false;
    this.stopTimer();
    this.clearDropTimer();
    if (this.warmTimerId !== null) {
      window.clearTimeout(this.warmTimerId);
      this.warmTimerId = null;
    }
    if (this.ctx) {
      const c = this.ctx;
      c.removeEventListener('statechange', this.onReelContextState);
      this.stageGate?.gain.setTargetAtTime(0, c.currentTime, 0.004);
      this.stageGate = null;
      this.ctx = null;
      this.mixer = null;
      this.analyser = null;
      this.fftBins = null;
      this.band = null;
      const close = () => {
        void c.close().catch(() => {});
      };
      if (c.state === 'running') window.setTimeout(close, 65);
      else close();
    }
  }

  /**
   * Zero-allocation read-only FFT energy sampler (bass / mid / high / overall)
   * from the live master output so the 3D stage breathes with the score.
   */
  public sampleEnergy(out: AudioEnergy): AudioEnergy {
    if (
      !this.analyser ||
      !this.fftBins ||
      !this.ctx ||
      this.ctx.state !== 'running' ||
      !this.isPlaying ||
      this.isPaused ||
      this.audioMode === 'mute'
    ) {
      out.bass = 0;
      out.mid = 0;
      out.high = 0;
      out.overall = 0;
      out.active = false;
      return out;
    }

    this.analyser.getByteFrequencyData(this.fftBins);
    const bins = this.fftBins;
    const n = bins.length;
    if (n < 32) {
      out.bass = 0;
      out.mid = 0;
      out.high = 0;
      out.overall = 0;
      out.active = false;
      return out;
    }

    let bassSum = 0;
    for (let i = 1; i <= 5; i += 1) bassSum += bins[i];
    let midSum = 0;
    for (let i = 6; i <= 24; i += 1) midSum += bins[i];
    let highSum = 0;
    const highEnd = Math.min(n - 1, 68);
    for (let i = 25; i <= highEnd; i += 1) highSum += bins[i];

    const bass = Math.min(1, Math.pow(bassSum / (5 * 255), 1.15));
    const mid = Math.min(1, Math.pow(midSum / (19 * 255), 1.15));
    const high = Math.min(1, Math.pow(highSum / (Math.max(1, highEnd - 24) * 255), 1.1));
    out.bass = bass;
    out.mid = mid;
    out.high = high;
    out.overall = bass * 0.46 + mid * 0.34 + high * 0.2;
    out.active = true;
    return out;
  }

  // ---- Interactive Foley & Solos ----

  public playKeycapDown(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.keycap(true, this.ctx.currentTime);
  }

  public playKeycapUp(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.keycap(false, this.ctx.currentTime);
  }

  public playTicketPunch(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.ticketPunch(this.ctx.currentTime);
  }

  public playModelHoverHint(instrumentIndex: number): void {
    if (this.audioMode === 'mute' || !this.ctx || !this.band || this.ctx.state !== 'running') return;
    this.band.modelHoverNote(instrumentIndex, this.ctx.currentTime + 0.005, this.sceneMode());
  }

  public playModelSolo(instrumentIndex: number): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.modelSolo(instrumentIndex, this.ctx.currentTime + 0.01, this.sceneMode());
  }

  public playModelEnsemble(instrumentIndices: readonly number[]): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.modelEnsemble(instrumentIndices, this.ctx.currentTime + 0.01, this.sceneMode());
  }

  public playPrinterTick(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.printerTick(this.ctx.currentTime);
  }

  public playPaperTear(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.paperTear(this.ctx.currentTime);
  }

  public playLaserEtch(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.laserEtch(this.ctx.currentTime);
  }

  public playPersonalSignatureNow(): void {
    if (!this.ensureContextForSfx() || !this.ctx || !this.band) return;
    this.band.signatureBloom(this.ctx.currentTime + 0.02, 0.16, this.sceneMode(), 'ui');
  }

  // ---- Internal scheduler ----

  private sceneMode(): ScaleMode {
    return this.scene === 'identity' || this.scene === 'after_enter' ? 'major' : 'minor';
  }

  private ensureContextForSfx(): boolean {
    if (this.audioMode === 'mute' || this.isPaused || this.reelEpochMs !== null) return false;
    if (!this.ctx) {
      return this.unlockAndStart(this.scene);
    }
    if (this.ctx.state === 'suspended') {
      void this.ctx.resume();
    }
    return true;
  }

  private applyMode(): void {
    if (!this.ctx || !this.mixer) return;
    this.mixer.setMode(this.audioMode, this.ctx.currentTime);
  }

  private beatSec(): number {
    const bpm = MOVEMENTS[this.scene].bpm;
    return 60 / (this.isSlowMo && this.scene === 'polyphony' ? bpm * 0.5 : bpm);
  }

  private enterMovement(scene: AfterEnterSceneId): void {
    this.scene = scene;
    if (!this.ctx || !this.mixer || !this.band) return;
    const now = this.ctx.currentTime;
    if (scene !== 'after_enter' && this.reelEpochMs !== null) {
      this.reelEpochMs = null;
      this.stopReelVoice();
    }
    this.stageGate?.gain.setTargetAtTime(this.reelEpochMs === null ? 1 : 0, now, 0.009);
    const spec = MOVEMENTS[scene];
    this.band.endSection(now);
    this.clearDropTimer();
    this.mixer.setTempo(this.beatSec(), now);
    this.mixer.setSpace(spec.space, now);
    this.mixer.setAir(spec.air, now, this.band.bank.roomAir);
    this.barIndex = 0;
    this.dropAt = 0;
    this.dropFired = false;
    if (scene === 'polyphony') this.planClimax(now, now + CLIMAX_DROP_DELAY_SEC);
    else this.nextBarTime = now + 0.06;
    if (this.reelEpochMs !== null) {
      this.stopTimer();
      this.syncReel();
    } else if (this.isPlaying && !this.isPaused && this.timerId === null) {
      this.startScheduler();
    }
  }

  /** Build → breath → drop at `dropAt`; drop bars start on the drop. */
  private planClimax(now: number, dropAt: number): void {
    if (!this.band) return;
    if (this.audioMode === 'full') this.band.climaxBuild(now + 0.06, dropAt - CLIMAX_BREATH_SEC, dropAt);
    this.dropAt = dropAt;
    this.dropFired = false;
    this.nextBarTime = dropAt;
    this.barIndex = 0;
    this.armDropTimer();
  }

  private armDropTimer(): void {
    if (!this.ctx) return;
    this.clearDropTimer();
    const delayMs = Math.max(0, (this.dropAt - this.ctx.currentTime) * 1000);
    this.dropTimerId = window.setTimeout(() => {
      this.dropTimerId = null;
      if (this.dropFired) return;
      this.dropFired = true;
      this.onClimaxDropCallback?.();
    }, delayMs);
  }

  private clearDropTimer(): void {
    if (this.dropTimerId !== null) {
      window.clearTimeout(this.dropTimerId);
      this.dropTimerId = null;
    }
  }

  private warmInBackground(): void {
    const step = () => {
      this.warmTimerId = null;
      if (!this.ctx) return;
      if (!warmAcousticSampleBank(this.ctx, 8)) this.warmTimerId = window.setTimeout(step, 40);
    };
    this.warmTimerId = window.setTimeout(step, 60);
  }

  private startScheduler(): void {
    if (!this.ctx) return;
    this.stopTimer();
    if (this.reelEpochMs !== null) return;
    this.timerId = window.setInterval(() => this.schedulerTick(), 50);
    this.schedulerTick();
  }

  private stopTimer(): void {
    if (this.timerId !== null) {
      window.clearInterval(this.timerId);
      this.timerId = null;
    }
  }

  private schedulerTick(): void {
    if (!this.ctx || !this.band || !this.isPlaying || this.isPaused) return;
    const now = this.ctx.currentTime;
    this.band.prune(now);
    while (this.nextBarTime < now + 0.35) {
      const beat = this.beatSec();
      if (this.audioMode === 'full' && this.nextBarTime > now - 0.05) {
        this.band.renderBar(this.scene, this.barIndex, Math.max(this.nextBarTime, now + 0.005), beat);
      }
      this.nextBarTime += beat * 4;
      this.barIndex += 1;
    }
  }
}
