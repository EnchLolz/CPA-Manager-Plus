import type { TFunction } from 'i18next';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import type { SharePosterDossierData } from '@/shared/sharing/types';
import { type EvaluatedWrappedHonor } from './honors';

export type MonographChapterId =
  | 'act-cover'
  | 'act-topo'
  | 'act-astrolabe'
  | 'act-dynasties'
  | 'act-leverage'
  | 'act-recorder'
  | 'act-atelier';

export interface MonographChapterDescriptor {
  id: MonographChapterId;
  code: string;
  labelKey: string;
}

export const MONOGRAPH_CHAPTERS: MonographChapterDescriptor[] = [
  { id: 'act-cover', code: '00', labelKey: 'wrapped.chapter_cover' },
  { id: 'act-topo', code: '01', labelKey: 'wrapped.chapter_topography' },
  { id: 'act-astrolabe', code: '02', labelKey: 'wrapped.chapter_astrolabe' },
  { id: 'act-dynasties', code: '03', labelKey: 'wrapped.chapter_dynasties' },
  { id: 'act-leverage', code: '04', labelKey: 'wrapped.chapter_leverage' },
  { id: 'act-recorder', code: '05', labelKey: 'wrapped.chapter_recorder' },
  { id: 'act-atelier', code: '06', labelKey: 'wrapped.chapter_atelier' },
];

export function formatCompactTokens(value: number, language: string): string {
  if (!Number.isFinite(value) || value <= 0) return '0';
  const isZh = language.startsWith('zh');
  if (isZh) {
    if (value >= 1e12) return `${(value / 1e12).toFixed(value >= 1e13 ? 1 : 2)} 万亿`;
    if (value >= 1e8) return `${(value / 1e8).toFixed(value >= 1e9 ? 1 : 2)} 亿`;
    if (value >= 1e4) return `${(value / 1e4).toFixed(value >= 1e6 ? 0 : 1)} 万`;
    return Math.round(value).toLocaleString();
  }
  if (value >= 1e12) return `${(value / 1e12).toFixed(2)}T`;
  if (value >= 1e9) return `${(value / 1e9).toFixed(2)}B`;
  if (value >= 1e6) return `${(value / 1e6).toFixed(1)}M`;
  if (value >= 1e3) return `${(value / 1e3).toFixed(1)}K`;
  return Math.round(value).toLocaleString();
}

export function formatCompactRequests(value: number, language: string): string {
  if (!Number.isFinite(value) || value <= 0) return '0';
  const isZh = language.startsWith('zh');
  if (isZh) {
    if (value >= 1e8) return `${(value / 1e8).toFixed(value >= 1e9 ? 1 : 2)}亿`;
    if (value >= 1e4) return `${(value / 1e4).toFixed(value >= 1e6 ? 0 : 1)}万`;
    return Math.round(value).toLocaleString(language);
  }
  if (value >= 1e9) return `${(value / 1e9).toFixed(2)}B`;
  if (value >= 1e6) return `${(value / 1e6).toFixed(1)}M`;
  if (value >= 1e4) return `${(value / 1e3).toFixed(1)}K`;
  return Math.round(value).toLocaleString(language);
}

export function formatCompactCount(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '0';
  return Math.round(value).toLocaleString();
}

export function formatEstimatedUsd(value: number | null): string | null {
  if (value === null || !Number.isFinite(value)) return null;
  const sign = value < 0 ? '-' : '';
  const abs = Math.abs(value);
  if (abs >= 1000) {
    return `${sign}$${Math.round(abs).toLocaleString()}`;
  }
  return `${sign}$${abs.toFixed(abs >= 10 ? 1 : 2)}`;
}

/**
 * Floors coverage/pricing percentages so partial coverage (e.g. 99.97% or
 * 321,296 / 321,366) is NEVER rounded up to a misleading "100%".
 */
export function formatFloorPercent(ratio: number | null | undefined, decimals = 2): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio) || ratio <= 0) {
    return '0%';
  }
  if (ratio >= 1) {
    return '100%';
  }
  const pct = ratio * 100;
  const factor = Math.pow(10, decimals);
  const maxPartial = (100 * factor - 1) / factor;
  const floored = Math.min(maxPartial, Math.floor(pct * factor) / factor);
  if (decimals === 0 || Number.isInteger(floored)) {
    return `${Math.min(99, Math.floor(floored))}%`;
  }
  return `${floored.toFixed(decimals).replace(/\.?0+$/, '')}%`;
}

export function formatCacheHitPercent(ratio: number | null | undefined): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio) || ratio <= 0) {
    return '0.0%';
  }
  return `${(Math.min(1, ratio) * 100).toFixed(1)}%`;
}

export interface ReconciledCostLeverage {
  available: boolean;
  unavailableReason: 'unpriced' | 'zero_cost' | null;
  hasPositiveSaving: boolean;
  actualExact: number | null;
  savingExact: number | null;
  uncachedExact: number | null;
  actualText: string | null;
  savingText: string | null;
  uncachedText: string | null;
  paidPct: number;
  savedPct: number;
  efficiencyMultiple: number | null;
}

export function formatUsdAtPrecision(value: number, decimals: number): string {
  const sign = value < 0 ? '-' : '';
  const abs = Math.abs(value);
  if (decimals === 0) {
    return `${sign}$${Math.round(abs).toLocaleString('en-US')}`;
  }
  return `${sign}$${abs.toLocaleString('en-US', {
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  })}`;
}

/**
 * Reconciles uncached counterfactual = actual + net saving using a single shared
 * decimal precision derived from uncachedExact so rounded display figures always
 * satisfy `uncached - actual = saving` across $10/$1,000 boundaries, while strictly
 * distinguishing genuinely unpriced windows from $0-priced catalog entries.
 */
export function computeReconciledCostLeverage(
  summary: AnalyticsWrappedSummaryResponse
): ReconciledCostLeverage {
  const actual = summary.totals.estimated_cost_usd;
  const rawSaving = summary.totals.estimated_cache_net_saving_usd;
  const pricingUnavailable =
    summary.pricing_truth.pricing_unavailable ||
    summary.pricing_truth.priced_requests <= 0 ||
    actual === null ||
    !Number.isFinite(actual);

  if (pricingUnavailable) {
    return {
      available: false,
      unavailableReason: 'unpriced',
      hasPositiveSaving: false,
      actualExact: null,
      savingExact: null,
      uncachedExact: null,
      actualText: null,
      savingText: null,
      uncachedText: null,
      paidPct: 100,
      savedPct: 0,
      efficiencyMultiple: null,
    };
  }

  if (rawSaving === null || !Number.isFinite(rawSaving)) {
    return {
      available: false,
      unavailableReason: 'unpriced',
      hasPositiveSaving: false,
      actualExact: actual,
      savingExact: null,
      uncachedExact: null,
      actualText: formatUsdAtPrecision(actual, 2),
      savingText: null,
      uncachedText: null,
      paidPct: 100,
      savedPct: 0,
      efficiencyMultiple: null,
    };
  }

  const saving = Math.max(0, rawSaving);
  const uncachedExact = actual + saving;

  if (uncachedExact <= 0) {
    return {
      available: false,
      unavailableReason: 'zero_cost',
      hasPositiveSaving: false,
      actualExact: actual,
      savingExact: saving,
      uncachedExact: 0,
      actualText: formatUsdAtPrecision(0, 2),
      savingText: formatUsdAtPrecision(0, 2),
      uncachedText: formatUsdAtPrecision(0, 2),
      paidPct: 100,
      savedPct: 0,
      efficiencyMultiple: null,
    };
  }

  const decimals = uncachedExact >= 1000 ? 0 : uncachedExact >= 10 ? 1 : 2;
  const scale = 10 ** decimals;
  const actualRounded = Math.round(actual * scale) / scale;
  const savingRounded = Math.round(saving * scale) / scale;
  const uncachedRounded = Math.round((actualRounded + savingRounded) * scale) / scale;

  const paidPct = Math.max(0, Math.min(100, (actual / uncachedExact) * 100));
  const savedPct = Math.max(0, 100 - paidPct);
  const efficiencyMultiple = actual > 0 ? uncachedExact / actual : null;

  return {
    available: true,
    unavailableReason: null,
    hasPositiveSaving: saving > 0,
    actualExact: actual,
    savingExact: saving,
    uncachedExact,
    actualText: formatUsdAtPrecision(actualRounded, decimals),
    savingText: formatUsdAtPrecision(savingRounded, decimals),
    uncachedText: formatUsdAtPrecision(uncachedRounded, decimals),
    paidPct,
    savedPct,
    efficiencyMultiple,
  };
}

export function formatDurationMs(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms <= 0) return '—';
  if (ms >= 59_500) {
    const totalSecs = Math.round(ms / 1000);
    const mins = Math.floor(totalSecs / 60);
    const secs = totalSecs % 60;
    return `${mins}m ${secs}s`;
  }
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(1)}s`;
  }
  return `${Math.round(ms)}ms`;
}
export function formatHourLabel(hour: number): string {
  const safe = ((Math.floor(hour) % 24) + 24) % 24;
  return `${String(safe).padStart(2, '0')}:00`;
}

export function formatTimestampInTimezone(ms: number | null | undefined, timezone: string): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms <= 0) return '—';
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: timezone || 'UTC',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).formatToParts(new Date(ms));
    const map = new Map(parts.map((p) => [p.type, p.value]));
    return `${map.get('year')}-${map.get('month')}-${map.get('day')} ${map.get('hour')}:${map.get('minute')}`;
  } catch {
    return new Date(ms).toISOString().slice(0, 16).replace('T', ' ');
  }
}

export function resolveCoverageSummaryText(
  summary: AnalyticsWrappedSummaryResponse,
  t: TFunction
): string {
  const parts: string[] = [];
  if (summary.coverage.source === 'cube') {
    parts.push(
      t(summary.coverage.cube_ready ? 'wrapped.coverage_cube_complete' : 'wrapped.coverage_cube_pending')
    );
  } else {
    parts.push(t('wrapped.coverage_raw_fallback'));
  }
  if (summary.coverage.is_partial_year) {
    parts.push(t('wrapped.coverage_partial_window', { days: summary.coverage.window_days }));
  }
  if (summary.coverage.incomplete) {
    parts.push(t('wrapped.coverage_incomplete_days'));
  }
  if (summary.coverage.pre_cube_deleted_history) {
    parts.push(t('wrapped.coverage_pre_cube_deleted'));
  }
  if (summary.coverage.limitations?.includes('partial_hour_history_unavailable')) {
    parts.push(t('wrapped.coverage_partial_hour_unavailable'));
  }
  if (summary.coverage.limitations?.includes('raw_events_pruned_by_retention')) {
    parts.push(t('wrapped.coverage_raw_history_unavailable'));
  }
  return parts.join(' · ');
}

export function formatWrappedHighlightsRetention(
  coverage: AnalyticsWrappedHighlightsResponse['coverage'],
  t: TFunction
): string {
  const retained = formatCompactCount(coverage.retained_requests);
  return coverage.fact_requests === null
    ? t('wrapped.highlights_retention_scoped', { retained })
    : t('wrapped.highlights_retention_notice', {
        retained,
        total: formatCompactCount(coverage.fact_requests),
      });
}

export function resolveHighlightsCoverageRatio(
  highlights: AnalyticsWrappedHighlightsResponse | null,
  summaryTotalRequests: number
): number | null {
  if (!highlights) return null;
  const denom = highlights.coverage.fact_requests ?? summaryTotalRequests;
  if (!denom || denom <= 0) return null;
  const sampled = highlights.concurrency?.sampled_requests ?? highlights.coverage.retained_requests;
  return Math.max(0, Math.min(1, sampled / denom));
}

export function buildPosterDossierData(
  summary: AnalyticsWrappedSummaryResponse,
  highlights: AnalyticsWrappedHighlightsResponse | null,
  selectedHonor: EvaluatedWrappedHonor,
  highlightsPending: boolean,
  t: TFunction,
  language: string
): SharePosterDossierData {
  const instanceLabel = t('wrapped.scope_instance');
  const scopeDisplay =
    summary.snapshot.scope_kind === 'instance' ? instanceLabel : summary.snapshot.scope_label;

  const pricedPctText = formatFloorPercent(summary.pricing_truth.priced_ratio, 2);
  const pricingBasisLabel = summary.pricing_truth.pricing_unavailable
    ? t('wrapped.pricing_unavailable_short')
    : t('wrapped.pricing_basis_short_exact', { pct: pricedPctText });

  const yearLabel =
    summary.snapshot.mode === 'trailing_365d'
      ? '365D'
      : String(summary.snapshot.year || new Date(summary.snapshot.to_ms).getUTCFullYear());

  const genDate = new Date(summary.snapshot.generated_at_ms).toISOString().slice(0, 10);
  const topClient = highlights?.clients?.[0];
  const lever = computeReconciledCostLeverage(summary);
  const top5 = summary.models.slice(0, 5);
  const top5Share = top5.reduce((acc, item) => acc + item.share_pct, 0);
  const otherModelsSharePct = Math.max(0, 100 - top5Share);
  const topLeader = summary.models[0];

  const cacheHitText = formatCacheHitPercent(summary.totals.cache_hit_ratio);

  return {
    yearLabel,
    editionBadgeText: t('wrapped.poster_edition_badge', { year: yearLabel }),
    titleLabel: t('wrapped.poster_header_title'),
    plateHeaderTitle: t('wrapped.poster_plate_header', { year: yearLabel }),
    specimenHeaderTitle: t('wrapped.poster_specimen_header', { year: yearLabel }),
    brandName: 'CPA Manager Plus',
    brandDomain: 'CPA Manager Plus',
    windowDays: summary.coverage.window_days,
    fromDate: summary.snapshot.from_date,
    toDate: summary.snapshot.to_date,
    timezone: summary.snapshot.timezone,
    scopeKind: summary.snapshot.scope_kind,
    scopeLabel: scopeDisplay,
    instanceScopeLabel: instanceLabel,
    redactedScopeLabel: t('wrapped.poster_scope_redacted'),
    coverageLabel: resolveCoverageSummaryText(summary, t),
    pricingBasisLabel,
    generatedDate: genDate,
    honor: {
      id: selectedHonor.id,
      title: t(`wrapped.honor_${selectedHonor.id}_title`),
      subtitle: t(`wrapped.honor_${selectedHonor.id}_desc`, selectedHonor.metricParams),
      tier: selectedHonor.tier,
      badgeLabel:
        selectedHonor.tier === 'earned'
          ? t('wrapped.honor_tier_earned')
          : t('wrapped.honor_tier_near', { pct: Math.round(selectedHonor.progress * 100) }),
    },
    sealPrefixLabel: t('wrapped.poster_seal_prefix'),
    totalTokensText: formatCompactTokens(summary.totals.total_tokens, language),
    totalTokensUnitLabel: t('wrapped.metric_total_tokens'),
    requestsText: formatCompactCount(summary.totals.requests),
    requestsLabel: t('wrapped.metric_total_requests'),
    activeDaysText: t('wrapped.active_days_short', { count: summary.totals.active_days }),
    activeDaysLabel: t('wrapped.metric_active_days'),
    activeDaysBadgeText: t('wrapped.poster_active_days_badge', {
      days: summary.totals.active_days,
    }),
    streakText: t('wrapped.streak_compact', { days: summary.totals.longest_streak_days }),
    successRateText: `${summary.totals.success_rate_pct.toFixed(1)}%`,
    successRateInlineText: t('wrapped.success_rate_inline', {
      rate: summary.totals.success_rate_pct.toFixed(1),
    }),
    successRateLabel: t('wrapped.metric_success_rate'),
    cacheHitText,
    cacheHitLabel: t('wrapped.metric_cache_hit'),
    cacheCachedBadgeText: t('wrapped.poster_cached_badge', { pct: cacheHitText }),
    cacheReadSubText: t('wrapped.poster_cache_read_sub', {
      tokens: formatCompactTokens(summary.totals.cache_read_tokens, language),
    }),
    estimatedCostText: lever.available ? lever.actualText : null,
    estimatedCostLabel: t('wrapped.metric_est_cost_short'),
    estimatedCostSubText:
      lever.available && lever.actualText
        ? t('wrapped.poster_est_cost_sub', { cost: lever.actualText })
        : null,
    estimatedCacheSavingText: lever.available && lever.hasPositiveSaving ? lever.savingText : null,
    estimatedCacheSavingLabel: t('wrapped.metric_est_cache_saving_short'),
    topLeaderLabel: t('wrapped.poster_top_leader'),
    topLeaderName: topLeader?.name ?? '—',
    topLeaderSubText: topLeader
      ? t('wrapped.poster_share_sub', { pct: topLeader.share_pct.toFixed(1) })
      : '—',
    gatewayLabel: t('wrapped.metric_gateway_channels'),
    gatewaySummaryText: t('wrapped.providers_credentials_compact', {
      providers: summary.gateway_shield.distinct_providers,
      credentials: summary.gateway_shield.distinct_credentials,
    }),
    peakConcurrencyText: highlights?.concurrency
      ? t('wrapped.concurrency_peak_compact', { peak: highlights.concurrency.peak })
      : null,
    peakConcurrencyLabel: t('wrapped.metric_peak_concurrency'),
    topClientText: topClient
      ? `${topClient.category} (${Math.round(topClient.share_pct)}%)`
      : null,
    topClientLabel: t('wrapped.metric_top_client'),
    highlightsPending,
    highlightsPendingText: t('wrapped.highlights_scanning_short'),
    modelsCountText: t('wrapped.models_count', { count: summary.models.length }),
    otherModelsLabel: t('wrapped.other_models_short'),
    otherModelsSharePct,
    redactedHintLabel: t('wrapped.poster_cost_redacted_note'),
    provenanceScopePrefix: t('wrapped.provenance_scope'),
    provenanceCoveragePrefix: t('wrapped.provenance_coverage'),
    provenancePricingPrefix: t('wrapped.provenance_pricing'),
    chronometerCells: summary.hourly_activity.map(([dayIdx, hour, modelIdx, tokens]) => ({
      dayIdx,
      hour,
      modelIdx,
      tokens,
    })),
    dailySeries: summary.daily_series.map((pt) => ({
      dayIdx: pt.day_idx,
      date: pt.date,
      tokens: pt.tokens,
      dominantModelIdx: pt.dominant_model_idx,
    })),
    topModels: top5.map((m, idx) => ({
      name: m.name,
      tokens: m.tokens,
      sharePct: m.share_pct,
      colorIndex: idx,
    })),
  };
}
