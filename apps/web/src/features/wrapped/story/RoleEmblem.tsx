import { useId } from 'react';
import type { AfterEnterRoleId, KeycapMaterialId } from './storyModel';
import { getRoleEmblemPalette } from './roleEmblemCanvas';

export interface RoleEmblemProps {
  roleId: AfterEnterRoleId;
  material?: KeycapMaterialId;
  size?: number;
  variant?: 'hero' | 'mini';
  /** Omit outer circular bezel/plate so the optical sigil floats weightlessly inside Act 07's 3D 60-tick dial. */
  frameless?: boolean;
  className?: string;
}

/**
 * Eight bespoke Obsidian-Silk optical emblems — one unique geometric crest per Annual Role.
 * Designed to pair seamlessly with the 3D circadian halo in Act 07 and laser-etched onto Act 08 share cards.
 */
export function RoleEmblem({
  roleId,
  material = 'titanium',
  size = 128,
  variant = 'hero',
  frameless = false,
  className,
}: RoleEmblemProps) {
  const uid = useId().replace(/:/g, '');
  const pal = getRoleEmblemPalette(material);
  const gradMain = `re-main-${uid}`;
  const gradRadial = `re-rad-${uid}`;
  const filterGlow = `re-glow-${uid}`;
  const isMini = variant === 'mini';
  const showPlate = !isMini && !frameless;

  const ticks = !showPlate
    ? []
    : Array.from({ length: 36 }, (_, idx) => {
        const ang = (idx / 36) * Math.PI * 2 - Math.PI / 2;
        const major = idx % 9 === 0;
        const mid = idx % 3 === 0;
        const r0 = major ? 50.5 : mid ? 52 : 53;
        const r1 = 55.5;
        return {
          x1: 60 + Math.cos(ang) * r0,
          y1: 60 + Math.sin(ang) * r0,
          x2: 60 + Math.cos(ang) * r1,
          y2: 60 + Math.sin(ang) * r1,
          opacity: major ? 0.85 : mid ? 0.44 : 0.2,
          width: major ? 1.3 : 0.75,
        };
      });

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 120 120"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={gradMain} x1="16" y1="12" x2="104" y2="108" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor={pal.highlight} />
          <stop offset="46%" stopColor={pal.primary} />
          <stop offset="100%" stopColor={pal.secondary} />
        </linearGradient>
        <radialGradient id={gradRadial} cx="50%" cy="46%" r="54%">
          <stop offset="0%" stopColor={pal.primary} stopOpacity={isMini ? 0.28 : 0.22} />
          <stop offset="62%" stopColor={pal.secondary} stopOpacity={0.07} />
          <stop offset="100%" stopColor={pal.secondary} stopOpacity={0} />
        </radialGradient>
        {!isMini && (
          <filter id={filterGlow} x="-30%" y="-30%" width="160%" height="160%">
            <feGaussianBlur stdDeviation="2.4" result="blur" />
            <feMerge>
              <feMergeNode in="blur" />
              <feMergeNode in="SourceGraphic" />
            </feMerge>
          </filter>
        )}
      </defs>

      {/* Medallion Obsidian Plate & Bezel (omitted when frameless inside Act 07's 3D 60-tick dial) */}
      {showPlate ? (
        <g>
          <circle cx="60" cy="60" r="56" fill={pal.plateFill} stroke={pal.plateStroke} strokeWidth="0.9" />
          <circle cx="60" cy="60" r="54" fill={`url(#${gradRadial})`} />
          <circle cx="60" cy="60" r="46.5" stroke={`url(#${gradMain})`} strokeWidth="0.7" strokeOpacity="0.45" />
          {ticks.map((tk, i) => (
            <line
              key={i}
              x1={tk.x1}
              y1={tk.y1}
              x2={tk.x2}
              y2={tk.y2}
              stroke={pal.highlight}
              strokeOpacity={tk.opacity}
              strokeWidth={tk.width}
              strokeLinecap="round"
            />
          ))}
          {/* Cardinal diamond pips */}
          <polygon points="60,2 62.4,5 60,8 57.6,5" fill={pal.highlight} fillOpacity="0.9" />
          <polygon points="60,112 62.4,115 60,118 57.6,115" fill={pal.primary} fillOpacity="0.7" />
          <polygon points="2,60 5,57.6 8,60 5,62.4" fill={pal.primary} fillOpacity="0.7" />
          <polygon points="112,60 115,57.6 118,60 115,62.4" fill={pal.primary} fillOpacity="0.7" />
        </g>
      ) : (
        !isMini && <circle cx="60" cy="60" r="52" fill={`url(#${gradRadial})`} />
      )}

      {/* Bespoke Role Optical Sigil */}
      <g filter={isMini ? undefined : `url(#${filterGlow})`}>
        {roleId === 'polyphonic_conductor' && (
          <g>
            {/* Outer split resonance arcs */}
            <path
              d="M 27 42 A 37 37 0 0 1 93 42"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.2 : 1.5}
              strokeLinecap="round"
              strokeOpacity="0.78"
            />
            <path
              d="M 93 78 A 37 37 0 0 1 27 78"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.2 : 1.5}
              strokeLinecap="round"
              strokeOpacity="0.78"
            />
            {/* 8 staggered radial polyphonic light beams */}
            {[0, 45, 90, 135, 180, 225, 270, 315].map((deg, idx) => {
              const rad = (deg * Math.PI) / 180;
              const major = idx % 2 === 0;
              const rIn = major ? 12 : 15;
              const rOut = major ? 39 : 29;
              return (
                <g key={deg}>
                  <line
                    x1={60 + Math.cos(rad) * rIn}
                    y1={60 + Math.sin(rad) * rIn}
                    x2={60 + Math.cos(rad) * rOut}
                    y2={60 + Math.sin(rad) * rOut}
                    stroke={major ? pal.highlight : pal.primary}
                    strokeWidth={isMini ? (major ? 4.4 : 3.0) : major ? 2.1 : 1.35}
                    strokeLinecap="round"
                  />
                  <circle
                    cx={60 + Math.cos(rad) * (rOut + 2.6)}
                    cy={60 + Math.sin(rad) * (rOut + 2.6)}
                    r={isMini ? (major ? 3.2 : 2.1) : major ? 2.1 : 1.4}
                    fill={major ? pal.highlight : pal.secondary}
                  />
                </g>
              );
            })}
            {/* Central harmonic diamond singularity */}
            <polygon
              points="60,49 71,60 60,71 49,60"
              fill={pal.plateFill}
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.8 : 1.9}
            />
            <circle cx="60" cy="60" r={isMini ? 4.8 : 3.6} fill={pal.highlight} />
          </g>
        )}

        {roleId === 'echo_alchemist' && (
          <g>
            {/* Outer & inner nested refraction diamonds (cache echo loop) */}
            <polygon
              points="60,18 96,60 60,102 24,60"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.8 : 1.8}
              fill="none"
            />
            <polygon
              points="60,31 84,60 60,89 36,60"
              stroke={pal.primary}
              strokeWidth={isMini ? 3.2 : 1.45}
              strokeOpacity="0.82"
              fill="none"
            />
            {/* Twin infinity-echo silk rings */}
            <ellipse
              cx="60"
              cy="60"
              rx="35"
              ry="15"
              transform="rotate(-24 60 60)"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.2 : 1.55}
            />
            <ellipse
              cx="60"
              cy="60"
              rx="35"
              ry="15"
              transform="rotate(24 60 60)"
              stroke={pal.secondary}
              strokeWidth={isMini ? 2.8 : 1.3}
              strokeOpacity="0.85"
            />
            <circle cx="60" cy="60" r={isMini ? 6.2 : 4.6} fill={pal.highlight} />
          </g>
        )}

        {roleId === 'model_curator' && (
          <g>
            {/* 3 tilted planetary model orbits */}
            <ellipse
              cx="60"
              cy="60"
              rx="38"
              ry="15"
              transform="rotate(-28 60 60)"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.6 : 1.75}
            />
            <ellipse
              cx="60"
              cy="60"
              rx="38"
              ry="15"
              transform="rotate(32 60 60)"
              stroke={pal.primary}
              strokeWidth={isMini ? 3.2 : 1.55}
              strokeOpacity="0.88"
            />
            <ellipse
              cx="60"
              cy="60"
              rx="36"
              ry="14"
              transform="rotate(90 60 60)"
              stroke={pal.secondary}
              strokeWidth={isMini ? 3.0 : 1.35}
              strokeOpacity="0.72"
            />
            {/* 3 orbital companion stars */}
            <circle cx="91" cy="43" r={isMini ? 5.2 : 3.6} fill={pal.highlight} />
            <circle cx="29" cy="76" r={isMini ? 4.8 : 3.2} fill={pal.primary} />
            <circle cx="60" cy="24" r={isMini ? 4.8 : 3.2} fill={pal.secondary} />
            {/* Central curator compass star */}
            <polygon
              points="60,50 63.5,56.5 70,60 63.5,63.5 60,70 56.5,63.5 50,60 56.5,56.5"
              fill={pal.highlight}
            />
          </g>
        )}

        {roleId === 'scroll_architect' && (
          <g>
            {/* Vertical light-spine */}
            <line
              x1="60"
              y1="20"
              x2="60"
              y2="100"
              stroke={pal.highlight}
              strokeWidth={isMini ? 3.6 : 1.65}
              strokeLinecap="round"
            />
            {/* 3 layered architectural perspective scroll planes */}
            <polygon
              points="34,36 60,24 86,36 60,48"
              stroke={pal.highlight}
              strokeWidth={isMini ? 3.6 : 1.75}
              fill={pal.primary}
              fillOpacity="0.14"
            />
            <polygon
              points="26,56 60,42 94,56 60,70"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.8 : 1.85}
              fill={pal.primary}
              fillOpacity="0.18"
            />
            <polygon
              points="22,78 60,64 98,78 60,92"
              stroke={pal.secondary}
              strokeWidth={isMini ? 3.6 : 1.65}
              fill={pal.secondary}
              fillOpacity="0.14"
            />
            <circle cx="60" cy="20" r={isMini ? 4.6 : 3.2} fill={pal.highlight} />
          </g>
        )}

        {roleId === 'night_navigator' && (
          <g>
            {/* Polar latitude arc */}
            <circle
              cx="60"
              cy="60"
              r="36"
              stroke={pal.secondary}
              strokeWidth={isMini ? 2.6 : 1.15}
              strokeDasharray="3 5"
              strokeOpacity="0.72"
            />
            {/* Sculpted crescent moon */}
            <path
              d="M 74 28 A 33 33 0 1 0 88 79 A 26 26 0 1 1 74 28 Z"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.8 : 1.9}
              fill={pal.primary}
              fillOpacity="0.18"
              strokeLinejoin="round"
            />
            {/* Offset Polaris 4-point guiding star */}
            <polygon
              points="79,31 82.4,41.6 93,45 82.4,48.4 79,59 75.6,48.4 65,45 75.6,41.6"
              fill={pal.highlight}
            />
          </g>
        )}

        {roleId === 'marathon_producer' && (
          <g>
            {/* 12 continuous endurance chain nodes around an unbroken silk orbit */}
            <circle
              cx="60"
              cy="60"
              r="34"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.6 : 1.75}
            />
            <path
              d="M 35 37 A 34 34 0 0 1 92 49"
              stroke={pal.highlight}
              strokeWidth={isMini ? 5.2 : 3.0}
              strokeLinecap="round"
            />
            {Array.from({ length: 12 }, (_, idx) => {
              const ang = (idx / 12) * Math.PI * 2 - Math.PI / 2;
              const bright = idx <= 4;
              return (
                <circle
                  key={idx}
                  cx={60 + Math.cos(ang) * 34}
                  cy={60 + Math.sin(ang) * 34}
                  r={isMini ? (bright ? 3.4 : 2.3) : bright ? 2.6 : 1.7}
                  fill={bright ? pal.highlight : pal.primary}
                />
              );
            })}
            {/* Inner pulse waveform */}
            <polyline
              points="36,60 47,60 53,46 61,74 68,53 74,60 84,60"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 4.2 : 2.1}
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </g>
        )}

        {roleId === 'soloist' && (
          <g>
            {/* Twin symmetric acoustic ripples */}
            <path
              d="M 35 36 A 33 33 0 0 0 35 84"
              stroke={pal.secondary}
              strokeWidth={isMini ? 3.2 : 1.45}
              strokeLinecap="round"
              strokeOpacity="0.72"
            />
            <path
              d="M 85 36 A 33 33 0 0 1 85 84"
              stroke={pal.secondary}
              strokeWidth={isMini ? 3.2 : 1.45}
              strokeLinecap="round"
              strokeOpacity="0.72"
            />
            <path
              d="M 43 44 A 22 22 0 0 0 43 76"
              stroke={pal.primary}
              strokeWidth={isMini ? 3.2 : 1.5}
              strokeLinecap="round"
            />
            <path
              d="M 77 44 A 22 22 0 0 1 77 76"
              stroke={pal.primary}
              strokeWidth={isMini ? 3.2 : 1.5}
              strokeLinecap="round"
            />
            {/* Single radiant central soloist light-blade */}
            <polygon
              points="60,16 65,60 60,104 55,60"
              fill={`url(#${gradMain})`}
            />
            <polygon
              points="60,46 72,60 60,74 48,60"
              fill={pal.highlight}
              fillOpacity="0.95"
            />
          </g>
        )}

        {roleId === 'opening_guest' && (
          <g>
            {/* Horizon dawn line */}
            <line
              x1="20"
              y1="80"
              x2="100"
              y2="80"
              stroke={`url(#${gradMain})`}
              strokeWidth={isMini ? 3.6 : 1.75}
              strokeLinecap="round"
            />
            {/* Twin rising dawn halo arcs */}
            <path
              d="M 28 80 A 32 32 0 0 1 92 80"
              stroke={pal.primary}
              strokeWidth={isMini ? 3.2 : 1.45}
              strokeOpacity="0.78"
            />
            <path
              d="M 40 80 A 20 20 0 0 1 80 80"
              stroke={pal.secondary}
              strokeWidth={isMini ? 2.8 : 1.25}
              strokeOpacity="0.65"
            />
            {/* First-light 4-point dawn star */}
            <polygon
              points="60,22 65.5,48.5 92,54 65.5,59.5 60,86 54.5,59.5 28,54 54.5,48.5"
              fill={`url(#${gradMain})`}
            />
            <circle cx="60" cy="54" r={isMini ? 5.2 : 3.8} fill={pal.highlight} />
          </g>
        )}
      </g>
    </svg>
  );
}

