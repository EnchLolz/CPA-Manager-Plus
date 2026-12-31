import type { AfterEnterRoleId } from './storyModel';

export interface SilkCrestPoint3 {
  x: number;
  y: number;
  z: number;
}

export interface SilkCrestTopology {
  /** 3 braided 3D silk strands (each length = samples + 1, closed loop) */
  strands: [SilkCrestPoint3[], SilkCrestPoint3[], SilkCrestPoint3[]];
  /** 4 focal intersection / crest star-node coordinates */
  nodes: SilkCrestPoint3[];
  /** Angular symmetry harmonic for subtle breathing & audio pulse */
  symmetry: number;
}

function evalRoleCorePoint(role: AfterEnterRoleId, u: number): SilkCrestPoint3 {
  const a = u * Math.PI * 2;
  switch (role) {
    case 'polyphonic_conductor': {
      // 01 · 并行指挥家: Sleek, sharpened 4-ray astronomical star-compass silk knot
      const petal = Math.pow(0.5 + 0.5 * Math.cos(4 * a), 1.65);
      const r = 0.26 + 0.74 * petal;
      const x = r * Math.cos(a);
      const y = r * Math.sin(a);
      const z = 0.22 * Math.sin(4 * a) + 0.08 * Math.cos(2 * a);
      return { x, y, z };
    }
    case 'echo_alchemist': {
      // 02 · 回声炼金师: Iconic horizontal figure-8 (∞) Möbius echo resonance loop
      const x = 1.04 * Math.sin(a);
      const y = 0.56 * Math.sin(2 * a) + 0.08 * Math.sin(4 * a);
      const z = 0.24 * Math.cos(a) * Math.sin(2 * a) + 0.12 * Math.cos(2 * a);
      return { x, y, z };
    }
    case 'model_curator': {
      // 03 · 模型策展人: Iconic 3-fold intertwined Trefoil silk knot
      const x = 0.44 * Math.sin(a) + 0.56 * Math.sin(2 * a);
      const y = 0.44 * Math.cos(a) - 0.56 * Math.cos(2 * a);
      const z = 0.26 * Math.sin(3 * a);
      return { x, y, z };
    }
    case 'scroll_architect': {
      // 04 · 长卷建筑师: Architectural vertical twin-helix infinity scroll
      const x = 0.52 * Math.sin(2 * a) + 0.16 * Math.sin(4 * a);
      const y = 0.96 * Math.cos(a);
      const z = 0.24 * Math.cos(2 * a);
      return { x, y, z };
    }
    case 'night_navigator': {
      // 05 · 夜航领队: Sculpted astronomical crescent moon sweep
      // First half traces the wide outer lunar rim; second half traces the inner crescent curve
      if (u < 0.5) {
        const s = u * 2; // 0..1
        const theta = -Math.PI * 0.68 + s * Math.PI * 1.36;
        return {
          x: 0.92 * Math.cos(theta) - 0.08,
          y: 0.92 * Math.sin(theta),
          z: 0.18 * Math.sin(s * Math.PI),
        };
      }
      const s = (u - 0.5) * 2; // 0..1 returning from top horn to bottom horn
      const theta = Math.PI * 0.68 - s * Math.PI * 1.36;
      const arch = Math.sin(s * Math.PI);
      return {
        x: 0.92 * Math.cos(theta) - 0.08 - arch * 0.68,
        y: 0.92 * Math.sin(theta) * (1 - arch * 0.08),
        z: -0.18 * arch,
      };
    }
    case 'marathon_producer': {
      // 06 · 长跑制作人: Precision 8-beat continuous harmonic pulse ring
      const r = 0.78 + 0.20 * Math.cos(8 * a);
      const x = r * Math.cos(a);
      const y = r * Math.sin(a);
      const z = 0.16 * Math.sin(4 * a);
      return { x, y, z };
    }
    case 'soloist': {
      // 07 · 独奏家: Pure tilted celestial solitaire orbit with crisp harmonic node
      const r = 0.88 + 0.10 * Math.cos(2 * a);
      const x = r * Math.cos(a);
      const y = r * Math.sin(a) * 0.92;
      const z = 0.28 * Math.sin(a + Math.PI * 0.25);
      return { x, y, z };
    }
    case 'opening_guest':
    default: {
      // 08 · 开场嘉宾: Crisp 4-point diamond astroid dawn star
      const ca = Math.cos(a);
      const sa = Math.sin(a);
      const x = 0.86 * ca * ca * ca + 0.22 * ca;
      const y = 0.86 * sa * sa * sa + 0.22 * sa;
      const z = 0.18 * Math.sin(2 * a);
      return { x, y, z };
    }
  }
}

function getRoleSymmetry(role: AfterEnterRoleId): number {
  switch (role) {
    case 'polyphonic_conductor':
      return 4;
    case 'echo_alchemist':
      return 2;
    case 'model_curator':
      return 3;
    case 'scroll_architect':
      return 2;
    case 'night_navigator':
      return 2;
    case 'marathon_producer':
      return 8;
    case 'soloist':
      return 1;
    case 'opening_guest':
    default:
      return 4;
  }
}

function getRoleNodeParams(role: AfterEnterRoleId): [number, number, number, number] {
  switch (role) {
    case 'polyphonic_conductor':
      return [0.0, 0.25, 0.5, 0.75];
    case 'echo_alchemist':
      return [0.125, 0.375, 0.625, 0.875];
    case 'model_curator':
      return [0.08, 0.415, 0.75, 0.25];
    case 'scroll_architect':
      return [0.0, 0.25, 0.5, 0.75];
    case 'night_navigator':
      return [0.0, 0.25, 0.5, 0.75];
    case 'marathon_producer':
      return [0.0, 0.25, 0.5, 0.75];
    case 'soloist':
      return [0.0, 0.25, 0.5, 0.75];
    case 'opening_guest':
    default:
      return [0.0, 0.25, 0.5, 0.75];
  }
}

/**
 * Generates 3 braided luminous silk strands + 4 focal star-node coordinates
 * for any of the 8 CPAMP annual story roles, normalized to radius ~1.0.
 */
export function buildSilkCrestTopology(
  role: AfterEnterRoleId,
  samples = 180
): SilkCrestTopology {
  const sym = getRoleSymmetry(role);
  const s0: SilkCrestPoint3[] = [];
  const s1: SilkCrestPoint3[] = [];
  const s2: SilkCrestPoint3[] = [];

  for (let i = 0; i <= samples; i++) {
    const u = i / samples;
    const base = evalRoleCorePoint(role, u);
    const prev = evalRoleCorePoint(role, (u - 0.004 + 1) % 1);
    const next = evalRoleCorePoint(role, (u + 0.004) % 1);

    let tx = next.x - prev.x;
    let ty = next.y - prev.y;
    let tz = next.z - prev.z;
    const tLen = Math.hypot(tx, ty, tz) || 1;
    tx /= tLen;
    ty /= tLen;
    tz /= tLen;

    // Orthonormal ribbon frame around tangent (n = cross(t, up), b = cross(t, n))
    let nx = -ty;
    let ny = tx;
    let nz = 0;
    const nLen = Math.hypot(nx, ny, nz);
    if (nLen < 1e-4) {
      nx = 1;
      ny = 0;
      nz = 0;
    } else {
      nx /= nLen;
      ny /= nLen;
    }
    const bx = ty * nz - tz * ny;
    const by = tz * nx - tx * nz;
    const bz = tx * ny - ty * nx;

    // Companion harmonic silk filaments gently braided around primary core
    const braidA = u * Math.PI * 2 * Math.max(2, sym) + 0.5;
    const braidB = -u * Math.PI * 2 * Math.max(3, sym + 1) + 2.1;
    const amp1 = role === 'soloist' ? 0.14 : 0.082;
    const amp2 = role === 'soloist' ? 0.095 : 0.068;

    s0.push(base);
    s1.push({
      x: base.x + (nx * Math.cos(braidA) + bx * Math.sin(braidA)) * amp1,
      y: base.y + (ny * Math.cos(braidA) + by * Math.sin(braidA)) * amp1,
      z: base.z + (nz * Math.cos(braidA) + bz * Math.sin(braidA)) * amp1,
    });
    s2.push({
      x: base.x + (nx * Math.cos(braidB) + bx * Math.sin(braidB)) * amp2,
      y: base.y + (ny * Math.cos(braidB) + by * Math.sin(braidB)) * amp2,
      z: base.z + (nz * Math.cos(braidB) + bz * Math.sin(braidB)) * amp2,
    });
  }

  const nodeUs = getRoleNodeParams(role);
  const nodes: SilkCrestPoint3[] = nodeUs.map((u) => evalRoleCorePoint(role, u));

  return {
    strands: [s0, s1, s2],
    nodes,
    symmetry: sym,
  };
}

/**
 * Generates Act 06's vertical obsidian ledger perimeter rectangle as 3 silk strands
 * so Act 06 -> 07 smoothly unwinds the ledger border into the 3D Silk-Woven Crest.
 */
export function buildLedgerPerimeterStart(samples = 180): [SilkCrestPoint3[], SilkCrestPoint3[], SilkCrestPoint3[]] {
  const halfW = 0.82;
  const halfH = 1.24;
  const evalRect = (u: number, inset: number): SilkCrestPoint3 => {
    const w = halfW - inset;
    const h = halfH - inset;
    const p = ((u % 1) + 1) % 1;
    const seg = p * 4;
    if (seg < 1) {
      return { x: -w + seg * 2 * w, y: h, z: 0 };
    }
    if (seg < 2) {
      return { x: w, y: h - (seg - 1) * 2 * h, z: 0 };
    }
    if (seg < 3) {
      return { x: w - (seg - 2) * 2 * w, y: -h, z: 0 };
    }
    return { x: -w, y: -h + (seg - 3) * 2 * h, z: 0 };
  };

  const s0: SilkCrestPoint3[] = [];
  const s1: SilkCrestPoint3[] = [];
  const s2: SilkCrestPoint3[] = [];
  for (let i = 0; i <= samples; i++) {
    const u = i / samples;
    s0.push(evalRect(u, 0));
    s1.push(evalRect((u + 0.14) % 1, 0.05));
    s2.push(evalRect((u + 0.28) % 1, 0.1));
  }
  return [s0, s1, s2];
}
