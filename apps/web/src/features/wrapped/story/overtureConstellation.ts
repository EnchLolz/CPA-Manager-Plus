import { formatCompactTokens } from '../model/scenes';
import type { AfterEnterModel } from './storyModel';
import {
  collectFloatingBrandMedallions,
  resolveModelBrand,
  type BrandAccent,
  type FloatingBrandMedallion,
} from './storyBrandIcons';

export type ShardTier = 'front' | 'mid' | 'back';
export type MetricGlyphKind = 'tokens' | 'calendar' | 'burst' | 'cache' | 'requests';
export type DriftVariant = 'a' | 'b' | 'c';

export interface OrbitSlotSpec {
  xPct: number;
  yPct: number;
  zPx: number;
  tier: ShardTier;
  drift: DriftVariant;
  floatSec: number;
  floatDelaySec: number;
}

export interface MedallionSlotSpec extends OrbitSlotSpec {
  iconSizePx: number;
  depthOpacity: number;
}

export interface HighlightShard extends OrbitSlotSpec {
  id: string;
  primary: string;
  label: string;
  localHint: string;
  accent: BrandAccent;
  isMono?: boolean;
  iconUrl?: string | null;
  glyph?: MetricGlyphKind;
  scatterX: number;
  scatterY: number;
  scatterZ: number;
  scatterRot: number;
}

export interface PositionedMedallion extends FloatingBrandMedallion, MedallionSlotSpec {
  scatterX: number;
  scatterY: number;
  scatterZ: number;
  scatterRot: number;
}

export const SHARD_SLOTS: readonly OrbitSlotSpec[] = [
  // Organic asymmetric zero-gravity constellation with distinct slow drift periods & safe bottom clearance
  // 0: Hero crown (Model #1)
  { xPct: 47.5, yPct: 10.5, zPx: 76, tier: 'front', drift: 'a', floatSec: 11.4, floatDelaySec: -1.6 },
  // 1: Upper-left (Total Tokens)
  { xPct: 14.5, yPct: 18.5, zPx: 62, tier: 'front', drift: 'b', floatSec: 13.8, floatDelaySec: -5.1 },
  // 2: Upper-right (Peak Day)
  { xPct: 83.5, yPct: 15.5, zPx: 68, tier: 'front', drift: 'c', floatSec: 12.2, floatDelaySec: -8.4 },
  // 3: Left wing (Peak Concurrency)
  { xPct: 10.5, yPct: 47, zPx: 72, tier: 'front', drift: 'c', floatSec: 10.8, floatDelaySec: -3.4 },
  // 4: Right wing (Cache Reuse)
  { xPct: 88.5, yPct: 53, zPx: 66, tier: 'front', drift: 'a', floatSec: 14.6, floatDelaySec: -9.2 },
  // 5: Lower-left (Model #2)
  { xPct: 17.5, yPct: 78.5, zPx: 54, tier: 'front', drift: 'b', floatSec: 15.2, floatDelaySec: -6.8 },
  // 6: Lower-right (Model #3)
  { xPct: 83.5, yPct: 81.5, zPx: 58, tier: 'front', drift: 'a', floatSec: 12.9, floatDelaySec: -2.9 },
  // 7: Bottom anchor (Requests · Active Days) — room below for smooth in-place detail reveal
  { xPct: 52.5, yPct: 87.5, zPx: 44, tier: 'front', drift: 'c', floatSec: 16.0, floatDelaySec: -10.4 },
];

export const MEDALLION_SLOTS: readonly MedallionSlotSpec[] = [
  // Integer icon sizing + independent slow zero-gravity drift keeps every icon & caption Retina-sharp
  { xPct: 27.5, yPct: 22.5, zPx: 0, tier: 'mid', drift: 'c', iconSizePx: 23, depthOpacity: 0.86, floatSec: 12.6, floatDelaySec: -4.2 },
  { xPct: 68.5, yPct: 20.5, zPx: 0, tier: 'mid', drift: 'b', iconSizePx: 26, depthOpacity: 0.96, floatSec: 14.2, floatDelaySec: -7.5 },
  { xPct: 23.5, yPct: 54.5, zPx: 0, tier: 'mid', drift: 'a', iconSizePx: 26, depthOpacity: 0.96, floatSec: 15.4, floatDelaySec: -11.3 },
  { xPct: 75.5, yPct: 44.5, zPx: 0, tier: 'mid', drift: 'c', iconSizePx: 23, depthOpacity: 0.84, floatSec: 11.8, floatDelaySec: -6.7 },
  { xPct: 36, yPct: 80.5, zPx: 0, tier: 'mid', drift: 'b', iconSizePx: 25, depthOpacity: 0.92, floatSec: 13.4, floatDelaySec: -1.8 },
  { xPct: 68.5, yPct: 78, zPx: 0, tier: 'mid', drift: 'a', iconSizePx: 24, depthOpacity: 0.88, floatSec: 14.8, floatDelaySec: -8.1 },
];

// Balanced slot subsets ensure sparse snapshots distribute evenly around the Hex Core instead of piling at the top
const SHARD_SLOT_INDICES_BY_COUNT: Record<number, readonly number[]> = {
  1: [0],
  2: [1, 6],
  3: [0, 5, 6],
  4: [1, 2, 5, 6],
  5: [0, 3, 4, 5, 6],
  6: [0, 1, 2, 5, 6, 7],
  7: [0, 1, 2, 3, 4, 5, 6],
  8: [0, 1, 2, 3, 4, 5, 6, 7],
};

const MEDALLION_SLOT_INDICES_BY_COUNT: Record<number, readonly number[]> = {
  1: [1],
  2: [0, 5],
  3: [1, 2, 5],
  4: [0, 1, 4, 5],
  5: [0, 1, 2, 3, 5],
  6: [0, 1, 2, 3, 4, 5],
};

export function pickBalancedShardSlots(count: number): OrbitSlotSpec[] {
  const clamped = Math.max(0, Math.min(SHARD_SLOTS.length, count));
  if (clamped === 0) return [];
  const indices = SHARD_SLOT_INDICES_BY_COUNT[clamped] ?? SHARD_SLOT_INDICES_BY_COUNT[SHARD_SLOTS.length];
  return indices.map((i) => SHARD_SLOTS[i]);
}

export function pickBalancedMedallionSlots(count: number): MedallionSlotSpec[] {
  const clamped = Math.max(0, Math.min(MEDALLION_SLOTS.length, count));
  if (clamped === 0) return [];
  const indices = MEDALLION_SLOT_INDICES_BY_COUNT[clamped] ?? MEDALLION_SLOT_INDICES_BY_COUNT[MEDALLION_SLOTS.length];
  return indices.map((i) => MEDALLION_SLOTS[i]);
}

export function computeScatter(slot: OrbitSlotSpec) {
  const dx = slot.xPct - 50;
  const dy = slot.yPct - 50;
  const len = Math.hypot(dx, dy) || 1;
  const nx = dx / len;
  const ny = dy / len;
  // Serene weightless exhale outward on 00 -> 01 transition (no violent fling or spin)
  const spread = slot.tier === 'front' ? 38 : 24;
  return {
    scatterX: Math.round(nx * spread),
    scatterY: Math.round(ny * spread * 0.8),
    scatterZ: 0,
    scatterRot: 0,
  };
}

export interface OvertureTranslateFn {
  (key: string, params?: Record<string, string | number>): string;
}

export interface BuildOvertureContext {
  lang: string;
  t: OvertureTranslateFn;
  formatMonthDay: (dateStr: string, lang: string) => string;
  getDayPeriodKey: (hour: number) => 'dawn' | 'morning' | 'afternoon' | 'night';
}

type RawShardItem = Omit<HighlightShard, keyof OrbitSlotSpec | 'scatterX' | 'scatterY' | 'scatterZ' | 'scatterRot'>;

function buildModelShard(
  m: AfterEnterModel['models'][number],
  accent: BrandAccent,
  lang: string,
  t: OvertureTranslateFn,
  activeDaysLabel: string
): RawShardItem {
  const brand = resolveModelBrand(m.name);
  const callsStr = `${m.calls.toLocaleString(lang)} ${t('wrapped_story.calls_unit')}`;
  if (m.tokens > 0) {
    const shareStr = m.share_pct >= 0.1 ? `${m.share_pct.toFixed(1)}%` : '<0.1%';
    return {
      id: `model-${m.name}`,
      primary: m.name,
      label: `${shareStr} · ${formatCompactTokens(m.tokens, lang)}`,
      localHint: callsStr,
      accent,
      isMono: true,
      iconUrl: brand.iconUrl,
    };
  }
  return {
    id: `model-${m.name}`,
    primary: m.name,
    label: callsStr,
    localHint: activeDaysLabel,
    accent,
    isMono: true,
    iconUrl: brand.iconUrl,
  };
}

export function buildOvertureShards(model: AfterEnterModel, ctx: BuildOvertureContext): HighlightShard[] {
  const { lang, t, formatMonthDay, getDayPeriodKey } = ctx;
  const raw: RawShardItem[] = [];
  const activeDaysLabel =
    model.activeDays > 0 ? t('wrapped_story.overture_shard_active_days', { days: model.activeDays }) : '';

  // 1. Primary curated highlights (for rich annual snapshots this yields all 8 canonical shards)
  const m0 = model.models[0];
  if (m0) {
    raw.push(buildModelShard(m0, 'cyan', lang, t, activeDaysLabel));
  }

  if (model.totalTokens > 0) {
    const modelsCount = model.distinctModels || model.models.length;
    const hintParts = [
      modelsCount > 0 ? `${modelsCount} ${t('wrapped_story.overture_hint_models')}` : '',
      activeDaysLabel,
    ].filter(Boolean);
    raw.push({
      id: 'total-tokens',
      primary: formatCompactTokens(model.totalTokens, lang),
      label: t('wrapped_story.overture_shard_tokens'),
      localHint: hintParts.join(' · '),
      accent: 'blue',
      glyph: 'tokens',
    });
  }

  const peakDayCalls = model.peakDayClues?.calls ?? 0;
  if (model.peakDayDate && (model.peakDayTokens > 0 || peakDayCalls > 0)) {
    const peakDateStr = formatMonthDay(model.peakDayDate, lang);
    const peakHourStr = `${String(model.peakDayHourPeak).padStart(2, '0')}:00`;
    const isSingleDay = model.activeDays <= 1;
    const dayTag = isSingleDay
      ? t('wrapped_story.overture_shard_single_day')
      : t('wrapped_story.scale_peak_day');
    const peakLabel =
      model.peakDayTokens > 0
        ? `${formatCompactTokens(model.peakDayTokens, lang)} · ${dayTag}`
        : isSingleDay
          ? dayTag
          : `${peakDayCalls.toLocaleString(lang)} ${t('wrapped_story.calls_unit')} · ${dayTag}`;
    const peakHint =
      peakDayCalls > 0 && model.peakDayTokens > 0
        ? `${peakHourStr} · ${peakDayCalls.toLocaleString(lang)} ${t('wrapped_story.calls_unit')}`
        : t('wrapped_story.overture_hint_peak_hour', { hour: peakHourStr });
    raw.push({
      id: 'peak-day',
      primary: peakDateStr,
      label: peakLabel,
      localHint: peakHint,
      accent: 'amber',
      glyph: 'calendar',
    });
  }

  if (model.peakConcurrency > 1) {
    raw.push({
      id: 'peak-concurrency',
      primary: t('wrapped_story.overture_shard_concurrency_unit', {
        peak: model.peakConcurrency.toLocaleString(lang),
      }),
      label: t('wrapped_story.overture_shard_concurrency_label'),
      localHint: t('wrapped_story.ensemble_peak_tag', { peak: model.peakConcurrency }),
      accent: 'rose',
      glyph: 'burst',
    });
  }

  const cacheShareOfTotal = model.totalTokens > 0 ? model.cacheReadTokens / model.totalTokens : 0;
  if (cacheShareOfTotal > 0.01) {
    const cachePct = `${(cacheShareOfTotal * 100).toFixed(1)}%`;
    raw.push({
      id: 'cache-reuse',
      primary: cachePct,
      label: t('wrapped_story.overture_shard_cache'),
      localHint: t('wrapped_story.overture_hint_cache_saved', {
        tokens: formatCompactTokens(model.cacheReadTokens, lang),
      }),
      accent: 'emerald',
      glyph: 'cache',
    });
  }

  const m1 = model.models[1];
  if (m1) {
    raw.push(buildModelShard(m1, 'violet', lang, t, activeDaysLabel));
  }

  const m2 = model.models[2];
  if (m2) {
    raw.push(buildModelShard(m2, 'cyan', lang, t, activeDaysLabel));
  }

  if (model.totalRequests > 0) {
    const requestsLabel = activeDaysLabel
      ? `${t('wrapped_story.overture_shard_calls')} · ${activeDaysLabel}`
      : t('wrapped_story.overture_shard_calls');
    let requestsHint = '';
    if (model.isPartialCoverage && model.firstDate) {
      requestsHint = t('wrapped_story.partial_coverage_note', {
        date: formatMonthDay(model.firstDate, lang),
      });
    } else if (model.activeDays > 1) {
      const dailyAvg = Math.round(model.totalRequests / model.activeDays);
      requestsHint = t('wrapped_story.overture_hint_daily_avg', {
        count: dailyAvg.toLocaleString(lang),
      });
    } else if ((model.distinctModels || model.models.length) > 0) {
      requestsHint = `${model.distinctModels || model.models.length} ${t('wrapped_story.overture_hint_models')}`;
    }
    raw.push({
      id: 'requests-days',
      primary: model.totalRequests.toLocaleString(lang),
      label: requestsLabel,
      localHint: requestsHint,
      accent: 'blue',
      glyph: 'requests',
    });
  }

  // 2. Real-dimension fallbacks when sparse snapshots have fewer than 6 highlights (never fabricates zero values)
  const fallbackTarget = 6;
  if (raw.length < fallbackTarget && model.longestStreakDays >= 2) {
    raw.push({
      id: 'longest-streak',
      primary: t('wrapped_story.overture_shard_streak_unit', { days: model.longestStreakDays }),
      label: t('wrapped_story.overture_shard_streak_label'),
      localHint: activeDaysLabel,
      accent: 'amber',
      glyph: 'calendar',
    });
  }

  if (raw.length < fallbackTarget && Array.isArray(model.hourlyTotals) && model.hourlyTotals.length === 24) {
    let bestHour = -1;
    let bestVal = 0;
    for (let h = 0; h < 24; h += 1) {
      if (model.hourlyTotals[h] > bestVal) {
        bestVal = model.hourlyTotals[h];
        bestHour = h;
      }
    }
    if (bestHour >= 0) {
      const periodKey = getDayPeriodKey(bestHour);
      raw.push({
        id: 'favorite-hour',
        primary: `${String(bestHour).padStart(2, '0')}:00`,
        label: t('wrapped_story.overture_shard_peak_hour_label'),
        localHint: t(`wrapped_story.period_${periodKey}`),
        accent: 'cyan',
        glyph: 'requests',
      });
    }
  }

  if (raw.length < fallbackTarget && model.reasoningTokens > 0 && model.totalTokens > 0) {
    const pct = ((model.reasoningTokens / model.totalTokens) * 100).toFixed(1);
    raw.push({
      id: 'reasoning-tokens',
      primary: formatCompactTokens(model.reasoningTokens, lang),
      label: t('wrapped_story.overture_shard_reasoning_label'),
      localHint: t('wrapped_story.overture_hint_share', { pct }),
      accent: 'violet',
      glyph: 'tokens',
    });
  }

  if (raw.length < fallbackTarget && model.regularOutputTokens > 0 && model.totalTokens > 0) {
    const pct = ((model.regularOutputTokens / model.totalTokens) * 100).toFixed(1);
    raw.push({
      id: 'output-tokens',
      primary: formatCompactTokens(model.regularOutputTokens, lang),
      label: t('wrapped_story.overture_shard_output_label'),
      localHint: t('wrapped_story.overture_hint_share', { pct }),
      accent: 'emerald',
      glyph: 'tokens',
    });
  }

  if (raw.length < fallbackTarget && model.distinctModels >= 2) {
    raw.push({
      id: 'distinct-models',
      primary: `${model.distinctModels} ${t('wrapped_story.overture_hint_models')}`,
      label: t('wrapped_story.overture_shard_models_label'),
      localHint: m0 ? m0.name : '',
      accent: 'blue',
      glyph: 'tokens',
    });
  }

  const trimmed = raw.slice(0, SHARD_SLOTS.length);
  const slots = pickBalancedShardSlots(trimmed.length);
  return trimmed.map((item, idx) => {
    const slot = slots[idx];
    const scatter = computeScatter(slot);
    return {
      ...item,
      ...slot,
      ...scatter,
    };
  });
}

export function buildOvertureMedallions(
  model: AfterEnterModel,
  lang: string,
  t: OvertureTranslateFn
): PositionedMedallion[] {
  const raw = collectFloatingBrandMedallions(
    model,
    (tokens) => formatCompactTokens(tokens, lang),
    t('wrapped_story.calls_unit'),
    t('wrapped_story.remember_clue_client'),
    MEDALLION_SLOTS.length
  );
  const slots = pickBalancedMedallionSlots(raw.length);
  return raw.map((item, idx) => {
    const slot = slots[idx];
    const scatter = computeScatter(slot);
    return {
      ...item,
      ...slot,
      ...scatter,
    };
  });
}
