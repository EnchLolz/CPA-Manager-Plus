import type { ReactNode } from 'react';
import type { WrappedHonorGlyph } from '../model/honors';
import styles from '../WrappedPage.module.scss';

export interface HonorMedallionGlyphProps {
  honorId: string;
  glyph?: WrappedHonorGlyph;
  size?: 'sm' | 'lg';
}

interface MedallionFrameProps {
  accent: string;
  size: 'sm' | 'lg';
  children: ReactNode;
}

/**
 * Shared jewel-cut medallion coin shell: translucent tinted backdrop,
 * fine hairline rim, and subtle upper specular arc — zero SVG gradient IDs
 * so multiple medallions never collide in DOM.
 */
function MedallionFrame({ accent, size, children }: MedallionFrameProps) {
  return (
    <svg
      viewBox="0 0 40 40"
      className={size === 'lg' ? styles.medallionSvgLg : styles.medallionSvg}
      aria-hidden="true"
    >
      {/* Tinted enamel backing */}
      <circle cx="20" cy="20" r="18.2" fill={accent} fillOpacity="0.11" />
      <circle
        cx="20"
        cy="20"
        r="18.2"
        fill="none"
        stroke={accent}
        strokeOpacity="0.34"
        strokeWidth="1.1"
      />
      {/* Delicate inner bezel */}
      <circle
        cx="20"
        cy="20"
        r="15.2"
        fill="none"
        stroke={accent}
        strokeOpacity="0.18"
        strokeWidth="0.75"
      />
      {/* Subtle top-left glass specular crescent */}
      <path
        d="M9.5 13.2A12.4 12.4 0 0 1 25.4 8.6"
        fill="none"
        stroke={accent}
        strokeOpacity="0.45"
        strokeWidth="1.15"
        strokeLinecap="round"
      />
      {children}
    </svg>
  );
}

/**
 * 14 bespoke horological & jewel-cut SVG emblems (1-to-1 per annual honor).
 * Built exclusively on CPAMP wrapped theme tokens so every motif stays vivid
 * on both Daylight Glass Light and Obsidian Dark themes.
 */
export function HonorMedallionGlyph({
  honorId,
  glyph = 'prism',
  size = 'sm',
}: HonorMedallionGlyphProps) {
  switch (honorId) {
    /* 1. 十亿用量达成 — 蓝青切割八面钻石 */
    case 'token_billionaire':
      return (
        <MedallionFrame accent="var(--wrapped-prism-core)" size={size}>
          <g className={styles.glyphFloatSoft}>
            {/* Left & right crown facets */}
            <polygon
              points="20,7.5 29.5,16.5 20,31.5 10.5,16.5"
              fill="var(--wrapped-prism-core)"
              fillOpacity="0.18"
              stroke="var(--wrapped-prism-core)"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
            {/* Bright cyan left highlight facet */}
            <polygon
              points="20,7.5 10.5,16.5 20,18.2"
              fill="var(--wrapped-prism-cyan)"
              fillOpacity="0.42"
            />
            {/* Inner kite facet */}
            <polygon
              points="20,12.2 24.4,16.8 20,25.6 15.6,16.8"
              fill="var(--wrapped-prism-core)"
              fillOpacity="0.26"
              stroke="var(--wrapped-prism-cyan)"
              strokeWidth="1.1"
              strokeLinejoin="round"
            />
            <line
              x1="10.5"
              y1="16.5"
              x2="29.5"
              y2="16.5"
              stroke="var(--wrapped-prism-core)"
              strokeOpacity="0.65"
              strokeWidth="1.1"
            />
          </g>
          {/* Crown star glint */}
          <path
            d="M28.5 9.2v3.6M26.7 11h3.6"
            stroke="var(--wrapped-prism-amber)"
            strokeWidth="1.4"
            strokeLinecap="round"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 2. 省钱小能手 — 翡翠双弧缓存回流 + 棱晶币芯 */
    case 'cache_actuary':
      return (
        <MedallionFrame accent="var(--wrapped-prism-emerald)" size={size}>
          {/* Dual recycling arcs */}
          <g className={styles.glyphSpinSlow}>
            <path
              d="M11.6 18.2A8.8 8.8 0 0 1 26.8 13.8"
              fill="none"
              stroke="var(--wrapped-prism-emerald)"
              strokeWidth="1.8"
              strokeLinecap="round"
            />
            <path
              d="M24.6 11.4l2.7 2.6-3.4.9"
              fill="none"
              stroke="var(--wrapped-prism-emerald)"
              strokeWidth="1.6"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            <path
              d="M28.4 21.8A8.8 8.8 0 0 1 13.2 26.2"
              fill="none"
              stroke="var(--wrapped-prism-cyan)"
              strokeWidth="1.8"
              strokeLinecap="round"
            />
            <path
              d="M15.4 28.6l-2.7-2.6 3.4-.9"
              fill="none"
              stroke="var(--wrapped-prism-cyan)"
              strokeWidth="1.6"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </g>
          {/* Center emerald core gem */}
          <polygon
            points="20,14.6 24.8,20 20,25.4 15.2,20"
            fill="var(--wrapped-prism-emerald)"
            fillOpacity="0.28"
            stroke="var(--wrapped-prism-emerald)"
            strokeWidth="1.4"
            strokeLinejoin="round"
          />
          <circle
            cx="20"
            cy="20"
            r="2"
            fill="var(--wrapped-prism-amber)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 3. 全勤打卡王 — 翡翠精密表盘 + 旋转指针 */
    case 'chronometer_keeper':
      return (
        <MedallionFrame accent="var(--wrapped-prism-emerald)" size={size}>
          {/* Cardinal horological ticks */}
          <path
            d="M20 8.5v2.2M20 29.3v2.2M8.5 20h2.2M29.3 20h2.2"
            stroke="var(--wrapped-prism-emerald)"
            strokeWidth="1.6"
            strokeLinecap="round"
          />
          <circle
            cx="20"
            cy="20"
            r="10.8"
            fill="var(--wrapped-prism-emerald)"
            fillOpacity="0.12"
            stroke="var(--wrapped-prism-emerald)"
            strokeWidth="1.35"
            strokeDasharray="16 5"
            className={styles.glyphDashFlow}
          />
          <g className={styles.glyphSpinSlow}>
            <line
              x1="20"
              y1="20"
              x2="20"
              y2="12.8"
              stroke="var(--wrapped-prism-core)"
              strokeWidth="1.9"
              strokeLinecap="round"
            />
            <line
              x1="20"
              y1="20"
              x2="25.8"
              y2="23"
              stroke="var(--wrapped-prism-emerald)"
              strokeWidth="1.6"
              strokeLinecap="round"
            />
          </g>
          <circle
            cx="20"
            cy="20"
            r="2.4"
            fill="var(--wrapped-prism-amber)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 4. 多线路达人 — 蓝青三路汇流拓扑徽章 */
    case 'multi_route_conductor':
      return (
        <MedallionFrame accent="var(--wrapped-prism-cyan)" size={size}>
          {/* Smooth branching conduits */}
          <path
            d="M11.8 14.5C15.8 14.5 16.5 20 20 20M11.8 25.5C15.8 25.5 16.5 20 20 20M20 20h8.4"
            fill="none"
            stroke="var(--wrapped-prism-core)"
            strokeWidth="1.7"
            strokeLinecap="round"
            pathLength={100}
            className={styles.glyphPulseDraw}
          />
          <path
            d="M20 20C23.4 20 24.4 13.8 28.2 13.8M20 20C23.4 20 24.4 26.2 28.2 26.2"
            fill="none"
            stroke="var(--wrapped-prism-cyan)"
            strokeWidth="1.5"
            strokeLinecap="round"
          />
          {/* Satellite route nodes */}
          <circle cx="11.4" cy="14.5" r="2.5" fill="var(--wrapped-prism-violet)" />
          <circle cx="11.4" cy="25.5" r="2.5" fill="var(--wrapped-prism-emerald)" />
          <circle cx="28.4" cy="13.8" r="2.3" fill="var(--wrapped-prism-cyan)" />
          <circle cx="28.4" cy="20" r="2.5" fill="var(--wrapped-prism-core)" />
          <circle cx="28.4" cy="26.2" r="2.3" fill="var(--wrapped-prism-amber)" />
          {/* Central router hub */}
          <circle
            cx="20"
            cy="20"
            r="3.8"
            fill="var(--wrapped-bg-elevated)"
            stroke="var(--wrapped-prism-core)"
            strokeWidth="1.8"
          />
          <circle
            cx="20"
            cy="20"
            r="1.5"
            fill="var(--wrapped-prism-cyan)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 5. 夜猫子选手 — 紫金弦月星图 */
    case 'night_observer':
      return (
        <MedallionFrame accent="var(--wrapped-prism-violet)" size={size}>
          <circle
            cx="20"
            cy="20"
            r="12"
            fill="none"
            stroke="var(--wrapped-prism-violet)"
            strokeOpacity="0.3"
            strokeWidth="1"
            strokeDasharray="2.5 3.5"
            className={styles.glyphDashFlow}
          />
          <path
            d="M23.2 10.6a9.6 9.6 0 1 0 5.4 16.8A7.6 7.6 0 1 1 23.2 10.6Z"
            fill="var(--wrapped-prism-violet)"
            fillOpacity="0.32"
            stroke="var(--wrapped-prism-violet)"
            strokeWidth="1.6"
            strokeLinejoin="round"
            className={styles.glyphFloatSoft}
          />
          {/* 4-point north star */}
          <path
            d="M27.4 11.2l.9 2.4 2.4.9-2.4.9-.9 2.4-.9-2.4-2.4-.9 2.4-.9Z"
            fill="var(--wrapped-prism-amber)"
            className={styles.glyphTwinkle}
          />
          <circle cx="24" cy="18.6" r="1.2" fill="var(--wrapped-prism-cyan)" />
        </MedallionFrame>
      );

    /* 6. 高并发玩家 — 玫红/琥珀三联脉冲电弧 */
    case 'peak_burst_pilot':
      return (
        <MedallionFrame accent="var(--wrapped-prism-rose)" size={size}>
          {/* Three layered burst bars */}
          <rect x="10.2" y="21.5" width="4.4" height="8" rx="1.5" fill="var(--wrapped-prism-amber)" fillOpacity="0.38" stroke="var(--wrapped-prism-amber)" strokeWidth="1.2" />
          <rect x="17.8" y="13" width="4.4" height="16.5" rx="1.5" fill="var(--wrapped-prism-rose)" fillOpacity="0.34" stroke="var(--wrapped-prism-rose)" strokeWidth="1.35" className={styles.glyphFloatSoft} />
          <rect x="25.4" y="17.5" width="4.4" height="12" rx="1.5" fill="var(--wrapped-prism-core)" fillOpacity="0.34" stroke="var(--wrapped-prism-core)" strokeWidth="1.2" />
          {/* High-voltage crest bolt */}
          <path
            d="M21 8.8l-3.4 4.8h2.6l-1.2 4.2 3.8-5.2h-2.6Z"
            fill="var(--wrapped-prism-amber)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 7. 长文阅读者 — 晶青层叠玻璃书页 + 光束书签 */
    case 'long_context_diver':
      return (
        <MedallionFrame accent="var(--wrapped-prism-cyan)" size={size}>
          <g className={styles.glyphFloatSoft}>
            {/* Bottom stacked sheet */}
            <path
              d="M10.8 24.4L20 29.6l9.2-5.2"
              fill="none"
              stroke="var(--wrapped-prism-core)"
              strokeOpacity="0.55"
              strokeWidth="1.55"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            {/* Middle sheet */}
            <path
              d="M10.8 20L20 25.2l9.2-5.2"
              fill="none"
              stroke="var(--wrapped-prism-cyan)"
              strokeWidth="1.65"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            {/* Top glass page */}
            <polygon
              points="20,10.2 29.2,15.4 20,20.6 10.8,15.4"
              fill="var(--wrapped-prism-cyan)"
              fillOpacity="0.26"
              stroke="var(--wrapped-prism-core)"
              strokeWidth="1.55"
              strokeLinejoin="round"
            />
          </g>
          {/* Reading glint dot */}
          <circle
            cx="20"
            cy="15.4"
            r="2"
            fill="var(--wrapped-prism-core)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 8. 深度思考派 — 紫青六角晶格 + 同心思维火种 */
    case 'deep_thinker':
      return (
        <MedallionFrame accent="var(--wrapped-prism-violet)" size={size}>
          {/* Hexagonal neural crystal */}
          <polygon
            points="20,8.8 29.5,14.4 29.5,25.6 20,31.2 10.5,25.6 10.5,14.4"
            fill="var(--wrapped-prism-violet)"
            fillOpacity="0.16"
            stroke="var(--wrapped-prism-violet)"
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          {/* Rotating inner contemplation ring */}
          <circle
            cx="20"
            cy="20"
            r="6.2"
            fill="none"
            stroke="var(--wrapped-prism-cyan)"
            strokeWidth="1.45"
            strokeDasharray="4.5 3"
            className={styles.glyphSpinSlow}
          />
          {/* Inner 4-point spark */}
          <path
            d="M20 14.4l1.5 4.1 4.1 1.5-4.1 1.5-1.5 4.1-1.5-4.1-4.1-1.5 4.1-1.5Z"
            fill="var(--wrapped-prism-violet)"
            fillOpacity="0.85"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 9. 模型尝鲜家 — 四向星际罗盘双色指针 */
    case 'model_nomad':
      return (
        <MedallionFrame accent="var(--wrapped-prism-core)" size={size}>
          <circle
            cx="20"
            cy="20"
            r="11.2"
            fill="none"
            stroke="var(--wrapped-prism-core)"
            strokeOpacity="0.32"
            strokeWidth="1.1"
          />
          <g className={styles.glyphSpinSlow}>
            {/* North-east bright cyan half needle */}
            <polygon
              points="20,8.2 23.2,16.8 31.8,20 23.2,23.2 20,31.8 16.8,23.2 8.2,20 16.8,16.8"
              fill="var(--wrapped-prism-core)"
              fillOpacity="0.2"
              stroke="var(--wrapped-prism-core)"
              strokeWidth="1.35"
              strokeLinejoin="round"
            />
            <polygon
              points="20,8.2 22.8,20 20,20"
              fill="var(--wrapped-prism-cyan)"
              fillOpacity="0.72"
            />
            <polygon
              points="20,31.8 17.2,20 20,20"
              fill="var(--wrapped-prism-violet)"
              fillOpacity="0.65"
            />
          </g>
          <circle
            cx="20"
            cy="20"
            r="2.4"
            fill="var(--wrapped-bg-elevated)"
            stroke="var(--wrapped-prism-amber)"
            strokeWidth="1.5"
          />
        </MedallionFrame>
      );

    /* 10. 周末也在线 — 暖琥珀晨曦太阳徽章 */
    case 'weekend_builder':
      return (
        <MedallionFrame accent="var(--wrapped-prism-amber)" size={size}>
          <g className={styles.glyphSpinSlow}>
            <path
              d="M20 8.2v3M20 28.8v3M8.2 20h3M28.8 20h3M11.7 11.7l2.1 2.1M26.2 26.2l2.1 2.1M28.3 11.7l-2.1 2.1M13.8 26.2l-2.1 2.1"
              stroke="var(--wrapped-prism-amber)"
              strokeWidth="1.75"
              strokeLinecap="round"
            />
          </g>
          <circle
            cx="20"
            cy="20"
            r="6.2"
            fill="var(--wrapped-prism-amber)"
            fillOpacity="0.28"
            stroke="var(--wrapped-prism-amber)"
            strokeWidth="1.65"
          />
          <circle
            cx="20"
            cy="20"
            r="2.3"
            fill="var(--wrapped-prism-rose)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );

    /* 11. 稳如泰山 — 翡翠双层御盾 + 校准对勾 */
    case 'steady_gateway':
      return (
        <MedallionFrame accent="var(--wrapped-prism-emerald)" size={size}>
          <path
            d="M20 8.8l9.4 3.8v7.2c0 6.1-3.9 10.3-9.4 12.2-5.5-1.9-9.4-6.1-9.4-12.2v-7.2L20 8.8Z"
            fill="var(--wrapped-prism-emerald)"
            fillOpacity="0.2"
            stroke="var(--wrapped-prism-emerald)"
            strokeWidth="1.6"
            strokeLinejoin="round"
          />
          <path
            d="M20 11.6l6.8 2.8v5.2c0 4.5-2.8 7.6-6.8 9-4-1.4-6.8-4.5-6.8-9v-5.2L20 11.6Z"
            fill="none"
            stroke="var(--wrapped-prism-cyan)"
            strokeOpacity="0.55"
            strokeWidth="1"
            strokeLinejoin="round"
          />
          <path
            d="M15.4 20.2l3.1 3.1 6.3-6.4"
            fill="none"
            stroke="var(--wrapped-prism-emerald)"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            pathLength={100}
            className={styles.glyphPulseDraw}
          />
        </MedallionFrame>
      );

    /* 12. 极速输出 — 玫红/蓝 270° 极速表盘 */
    case 'precision_sprinter':
      return (
        <MedallionFrame accent="var(--wrapped-prism-rose)" size={size}>
          {/* Base speedometer arc */}
          <path
            d="M11.6 26.8A10.8 10.8 0 1 1 28.4 26.8"
            fill="none"
            stroke="var(--wrapped-prism-core)"
            strokeOpacity="0.4"
            strokeWidth="2.1"
            strokeLinecap="round"
          />
          {/* High-RPM redline arc */}
          <path
            d="M22.8 9.6A10.8 10.8 0 0 1 28.4 26.8"
            fill="none"
            stroke="var(--wrapped-prism-rose)"
            strokeWidth="2.2"
            strokeLinecap="round"
            pathLength={100}
            className={styles.glyphPulseDraw}
          />
          {/* Needle pointing to redline */}
          <line
            x1="20"
            y1="21.5"
            x2="26.4"
            y2="14.6"
            stroke="var(--wrapped-prism-rose)"
            strokeWidth="2"
            strokeLinecap="round"
            className={styles.glyphFloatSoft}
          />
          <circle cx="20" cy="21.5" r="2.4" fill="var(--wrapped-prism-core)" />
          {/* Speed horizon line */}
          <line
            x1="14.8"
            y1="27.2"
            x2="25.2"
            y2="27.2"
            stroke="var(--wrapped-prism-cyan)"
            strokeWidth="1.5"
            strokeLinecap="round"
          />
        </MedallionFrame>
      );

    /* 13. 高频重度用户 — 琥珀/蓝三叶涡轮引擎 */
    case 'high_throughput_engine':
      return (
        <MedallionFrame accent="var(--wrapped-prism-amber)" size={size}>
          <g className={styles.glyphSpinSlow}>
            {/* Three sculpted turbine blades */}
            <path
              d="M20 17.2C20 11.4 24.4 9.2 26.8 11.2c1.8 1.5.4 5.2-4.6 7.4"
              fill="var(--wrapped-prism-amber)"
              fillOpacity="0.34"
              stroke="var(--wrapped-prism-amber)"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
            <path
              d="M22.4 21.4C27.4 24.3 27.1 29.2 24.2 30.3c-2.2.8-4.7-2.3-4.1-7.7"
              fill="var(--wrapped-prism-core)"
              fillOpacity="0.3"
              stroke="var(--wrapped-prism-core)"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
            <path
              d="M17.6 21.4C12.6 24.3 9.2 21.6 9.8 18.6c.4-2.3 4.3-2.9 8.7.2"
              fill="var(--wrapped-prism-rose)"
              fillOpacity="0.28"
              stroke="var(--wrapped-prism-rose)"
              strokeWidth="1.5"
              strokeLinejoin="round"
            />
          </g>
          <circle
            cx="20"
            cy="20"
            r="3.2"
            fill="var(--wrapped-bg-elevated)"
            stroke="var(--wrapped-prism-amber)"
            strokeWidth="1.7"
          />
          <circle cx="20" cy="20" r="1.2" fill="var(--wrapped-prism-amber)" />
        </MedallionFrame>
      );

    /* 14. 年度同行者 — 蓝翠双轨纪念环 + 温润星徽 */
    case 'gateway_chronicler':
    default: {
      const accent =
        glyph === 'shield' || glyph === 'orbit' || glyph === 'loop'
          ? 'var(--wrapped-prism-emerald)'
          : glyph === 'compass'
            ? 'var(--wrapped-prism-violet)'
            : glyph === 'pulse'
              ? 'var(--wrapped-prism-rose)'
              : glyph === 'conduit'
                ? 'var(--wrapped-prism-amber)'
                : 'var(--wrapped-prism-core)';
      return (
        <MedallionFrame accent={accent} size={size}>
          <circle
            cx="20"
            cy="20"
            r="10.6"
            fill="none"
            stroke="var(--wrapped-prism-core)"
            strokeWidth="1.4"
            strokeDasharray="10 4"
            className={styles.glyphDashFlow}
          />
          <path
            d="M20 11.4l2.4 6.2 6.2 2.4-6.2 2.4-2.4 6.2-2.4-6.2-6.2-2.4 6.2-2.4Z"
            fill={accent}
            fillOpacity="0.28"
            stroke={accent}
            strokeWidth="1.45"
            strokeLinejoin="round"
            className={styles.glyphFloatSoft}
          />
          <circle
            cx="20"
            cy="20"
            r="2"
            fill="var(--wrapped-prism-amber)"
            className={styles.glyphTwinkle}
          />
        </MedallionFrame>
      );
    }
  }
}
