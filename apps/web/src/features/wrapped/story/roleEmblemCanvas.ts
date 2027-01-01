import type { AfterEnterRoleId, KeycapMaterialId } from './storyModel';

export interface RoleEmblemPalette {
  primary: string;
  secondary: string;
  highlight: string;
  glow: string;
  plateFill: string;
  plateStroke: string;
}

export function getRoleEmblemPalette(material: KeycapMaterialId): RoleEmblemPalette {
  if (material === 'amber') {
    return {
      primary: '#fbbf24',
      secondary: '#f97316',
      highlight: '#fef3c7',
      glow: 'rgba(251, 191, 36, 0.48)',
      plateFill: 'rgba(14, 10, 5, 0.78)',
      plateStroke: 'rgba(251, 191, 36, 0.48)',
    };
  }
  if (material === 'prism') {
    return {
      primary: '#c084fc',
      secondary: '#22d3ee',
      highlight: '#f5f3ff',
      glow: 'rgba(192, 132, 252, 0.52)',
      plateFill: 'rgba(9, 7, 22, 0.78)',
      plateStroke: 'rgba(192, 132, 252, 0.52)',
    };
  }
  return {
    primary: '#60a5fa',
    secondary: '#38bdf8',
    highlight: '#f0f9ff',
    glow: 'rgba(56, 189, 248, 0.44)',
    plateFill: 'rgba(5, 9, 17, 0.78)',
    plateStroke: 'rgba(96, 165, 250, 0.46)',
  };
}

/**
 * 2D Canvas renderer for the exact same 8 bespoke Obsidian-Silk role emblems
 * (used by Act 08 Obsidian Share Card PNG export so screen and exported PNG match 1-to-1).
 */
export function drawRoleEmblemCanvas(
  ctx: CanvasRenderingContext2D,
  roleId: AfterEnterRoleId,
  cx: number,
  cy: number,
  radius: number,
  material: KeycapMaterialId,
  withFrame = true
): void {
  const pal = getRoleEmblemPalette(material);
  const s = radius / 56;

  ctx.save();
  ctx.translate(cx, cy);
  ctx.scale(s, s);

  const mainGrad = ctx.createLinearGradient(-44, -48, 44, 48);
  mainGrad.addColorStop(0, pal.highlight);
  mainGrad.addColorStop(0.46, pal.primary);
  mainGrad.addColorStop(1, pal.secondary);

  if (withFrame) {
    ctx.beginPath();
    ctx.arc(0, 0, 56, 0, Math.PI * 2);
    ctx.fillStyle = pal.plateFill;
    ctx.fill();
    ctx.lineWidth = 1.0;
    ctx.strokeStyle = pal.plateStroke;
    ctx.stroke();

    const radGrad = ctx.createRadialGradient(0, -4, 2, 0, 0, 54);
    radGrad.addColorStop(0, pal.glow);
    radGrad.addColorStop(1, 'rgba(0,0,0,0)');
    ctx.beginPath();
    ctx.arc(0, 0, 54, 0, Math.PI * 2);
    ctx.fillStyle = radGrad;
    ctx.fill();

    ctx.beginPath();
    ctx.arc(0, 0, 46.5, 0, Math.PI * 2);
    ctx.strokeStyle = mainGrad;
    ctx.globalAlpha = 0.45;
    ctx.lineWidth = 0.85;
    ctx.stroke();
    ctx.globalAlpha = 1;

    for (let idx = 0; idx < 36; idx += 1) {
      const ang = (idx / 36) * Math.PI * 2 - Math.PI / 2;
      const major = idx % 9 === 0;
      const mid = idx % 3 === 0;
      const r0 = major ? 50.5 : mid ? 52 : 53;
      ctx.beginPath();
      ctx.moveTo(Math.cos(ang) * r0, Math.sin(ang) * r0);
      ctx.lineTo(Math.cos(ang) * 55.5, Math.sin(ang) * 55.5);
      ctx.strokeStyle = pal.highlight;
      ctx.globalAlpha = major ? 0.85 : mid ? 0.44 : 0.2;
      ctx.lineWidth = major ? 1.3 : 0.75;
      ctx.stroke();
    }
    ctx.globalAlpha = 1;
  }

  ctx.shadowColor = pal.glow;
  ctx.shadowBlur = 12 * s;
  ctx.lineCap = 'round';
  ctx.lineJoin = 'round';

  if (roleId === 'polyphonic_conductor') {
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.65;
    ctx.beginPath();
    ctx.arc(0, 0, 37, -Math.PI * 0.84, -Math.PI * 0.16);
    ctx.stroke();
    ctx.beginPath();
    ctx.arc(0, 0, 37, Math.PI * 0.16, Math.PI * 0.84);
    ctx.stroke();

    for (let idx = 0; idx < 8; idx += 1) {
      const rad = (idx * Math.PI) / 4;
      const major = idx % 2 === 0;
      const rIn = major ? 12 : 15;
      const rOut = major ? 39 : 29;
      ctx.strokeStyle = major ? pal.highlight : pal.primary;
      ctx.lineWidth = major ? 2.2 : 1.4;
      ctx.beginPath();
      ctx.moveTo(Math.cos(rad) * rIn, Math.sin(rad) * rIn);
      ctx.lineTo(Math.cos(rad) * rOut, Math.sin(rad) * rOut);
      ctx.stroke();

      ctx.fillStyle = major ? pal.highlight : pal.secondary;
      ctx.beginPath();
      ctx.arc(Math.cos(rad) * (rOut + 2.6), Math.sin(rad) * (rOut + 2.6), major ? 2.1 : 1.4, 0, Math.PI * 2);
      ctx.fill();
    }

    ctx.beginPath();
    ctx.moveTo(0, -11);
    ctx.lineTo(11, 0);
    ctx.lineTo(0, 11);
    ctx.lineTo(-11, 0);
    ctx.closePath();
    ctx.fillStyle = pal.plateFill;
    ctx.fill();
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.9;
    ctx.stroke();

    ctx.beginPath();
    ctx.arc(0, 0, 3.6, 0, Math.PI * 2);
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else if (roleId === 'echo_alchemist') {
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.8;
    ctx.beginPath();
    ctx.moveTo(0, -42);
    ctx.lineTo(36, 0);
    ctx.lineTo(0, 42);
    ctx.lineTo(-36, 0);
    ctx.closePath();
    ctx.stroke();

    ctx.strokeStyle = pal.primary;
    ctx.lineWidth = 1.45;
    ctx.beginPath();
    ctx.moveTo(0, -29);
    ctx.lineTo(24, 0);
    ctx.lineTo(0, 29);
    ctx.lineTo(-24, 0);
    ctx.closePath();
    ctx.stroke();

    for (const rot of [-0.42, 0.42]) {
      ctx.save();
      ctx.rotate(rot);
      ctx.beginPath();
      ctx.ellipse(0, 0, 35, 15, 0, 0, Math.PI * 2);
      ctx.strokeStyle = rot < 0 ? mainGrad : pal.secondary;
      ctx.lineWidth = 1.5;
      ctx.stroke();
      ctx.restore();
    }
    ctx.beginPath();
    ctx.arc(0, 0, 4.6, 0, Math.PI * 2);
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else if (roleId === 'model_curator') {
    for (const [rot, col, w] of [
      [-0.49, mainGrad, 1.8],
      [0.56, pal.primary, 1.55],
      [Math.PI / 2, pal.secondary, 1.35],
    ] as const) {
      ctx.save();
      ctx.rotate(rot);
      ctx.beginPath();
      ctx.ellipse(0, 0, 37, 14.5, 0, 0, Math.PI * 2);
      ctx.strokeStyle = col;
      ctx.lineWidth = w;
      ctx.stroke();
      ctx.restore();
    }
    for (const [px, py, r, col] of [
      [31, -17, 3.6, pal.highlight],
      [-31, 16, 3.2, pal.primary],
      [0, -36, 3.2, pal.secondary],
    ] as const) {
      ctx.beginPath();
      ctx.arc(px, py, r, 0, Math.PI * 2);
      ctx.fillStyle = col;
      ctx.fill();
    }
    ctx.beginPath();
    ctx.moveTo(0, -10);
    ctx.lineTo(3.5, -3.5);
    ctx.lineTo(10, 0);
    ctx.lineTo(3.5, 3.5);
    ctx.lineTo(0, 10);
    ctx.lineTo(-3.5, 3.5);
    ctx.lineTo(-10, 0);
    ctx.lineTo(-3.5, -3.5);
    ctx.closePath();
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else if (roleId === 'scroll_architect') {
    ctx.strokeStyle = pal.highlight;
    ctx.lineWidth = 1.65;
    ctx.beginPath();
    ctx.moveTo(0, -40);
    ctx.lineTo(0, 40);
    ctx.stroke();

    const planes: Array<[number, number, number, string | CanvasGradient]> = [
      [26, -24, 12, pal.highlight],
      [34, -4, 14, mainGrad],
      [38, 18, 14, pal.secondary],
    ];
    for (const [hw, yMid, hh, stroke] of planes) {
      ctx.beginPath();
      ctx.moveTo(-hw, yMid);
      ctx.lineTo(0, yMid - hh);
      ctx.lineTo(hw, yMid);
      ctx.lineTo(0, yMid + hh);
      ctx.closePath();
      ctx.fillStyle = pal.glow;
      ctx.globalAlpha = 0.32;
      ctx.fill();
      ctx.globalAlpha = 1;
      ctx.strokeStyle = stroke;
      ctx.lineWidth = 1.75;
      ctx.stroke();
    }
    ctx.beginPath();
    ctx.arc(0, -40, 3.2, 0, Math.PI * 2);
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else if (roleId === 'night_navigator') {
    ctx.save();
    ctx.setLineDash([3, 5]);
    ctx.beginPath();
    ctx.arc(0, 0, 36, 0, Math.PI * 2);
    ctx.strokeStyle = pal.secondary;
    ctx.lineWidth = 1.15;
    ctx.stroke();
    ctx.restore();

    ctx.beginPath();
    ctx.arc(-2, 2, 30, 0.55, Math.PI * 1.62, false);
    ctx.arc(10, -6, 23, Math.PI * 1.56, 0.48, true);
    ctx.closePath();
    ctx.fillStyle = pal.glow;
    ctx.globalAlpha = 0.35;
    ctx.fill();
    ctx.globalAlpha = 1;
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.9;
    ctx.stroke();

    ctx.beginPath();
    ctx.moveTo(19, -29);
    ctx.lineTo(22.4, -18.4);
    ctx.lineTo(33, -15);
    ctx.lineTo(22.4, -11.6);
    ctx.lineTo(19, -1);
    ctx.lineTo(15.6, -11.6);
    ctx.lineTo(5, -15);
    ctx.lineTo(15.6, -18.4);
    ctx.closePath();
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else if (roleId === 'marathon_producer') {
    ctx.beginPath();
    ctx.arc(0, 0, 34, 0, Math.PI * 2);
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.75;
    ctx.stroke();

    ctx.beginPath();
    ctx.arc(0, 0, 34, -Math.PI * 0.72, -Math.PI * 0.1);
    ctx.strokeStyle = pal.highlight;
    ctx.lineWidth = 3.0;
    ctx.stroke();

    for (let idx = 0; idx < 12; idx += 1) {
      const ang = (idx / 12) * Math.PI * 2 - Math.PI / 2;
      ctx.beginPath();
      ctx.arc(Math.cos(ang) * 34, Math.sin(ang) * 34, idx <= 4 ? 2.6 : 1.7, 0, Math.PI * 2);
      ctx.fillStyle = idx <= 4 ? pal.highlight : pal.primary;
      ctx.fill();
    }

    ctx.beginPath();
    ctx.moveTo(-24, 0);
    ctx.lineTo(-13, 0);
    ctx.lineTo(-7, -14);
    ctx.lineTo(1, 14);
    ctx.lineTo(8, -7);
    ctx.lineTo(14, 0);
    ctx.lineTo(24, 0);
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 2.1;
    ctx.stroke();
  } else if (roleId === 'soloist') {
    for (const [r, a, col] of [
      [33, 0.75, pal.secondary],
      [22, 0.9, pal.primary],
    ] as const) {
      ctx.strokeStyle = col;
      ctx.globalAlpha = a;
      ctx.lineWidth = 1.5;
      ctx.beginPath();
      ctx.arc(0, 0, r, Math.PI * 0.72, Math.PI * 1.28);
      ctx.stroke();
      ctx.beginPath();
      ctx.arc(0, 0, r, -Math.PI * 0.28, Math.PI * 0.28);
      ctx.stroke();
    }
    ctx.globalAlpha = 1;

    ctx.beginPath();
    ctx.moveTo(0, -44);
    ctx.lineTo(5, 0);
    ctx.lineTo(0, 44);
    ctx.lineTo(-5, 0);
    ctx.closePath();
    ctx.fillStyle = mainGrad;
    ctx.fill();

    ctx.beginPath();
    ctx.moveTo(0, -14);
    ctx.lineTo(12, 0);
    ctx.lineTo(0, 14);
    ctx.lineTo(-12, 0);
    ctx.closePath();
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  } else {
    ctx.strokeStyle = mainGrad;
    ctx.lineWidth = 1.75;
    ctx.beginPath();
    ctx.moveTo(-40, 20);
    ctx.lineTo(40, 20);
    ctx.stroke();

    ctx.strokeStyle = pal.primary;
    ctx.lineWidth = 1.45;
    ctx.beginPath();
    ctx.arc(0, 20, 32, Math.PI, 0);
    ctx.stroke();

    ctx.beginPath();
    ctx.moveTo(0, -38);
    ctx.lineTo(5.5, -11.5);
    ctx.lineTo(32, -6);
    ctx.lineTo(5.5, -0.5);
    ctx.lineTo(0, 26);
    ctx.lineTo(-5.5, -0.5);
    ctx.lineTo(-32, -6);
    ctx.lineTo(-5.5, -11.5);
    ctx.closePath();
    ctx.fillStyle = mainGrad;
    ctx.fill();

    ctx.beginPath();
    ctx.arc(0, -6, 3.8, 0, Math.PI * 2);
    ctx.fillStyle = pal.highlight;
    ctx.fill();
  }

  ctx.restore();
}
