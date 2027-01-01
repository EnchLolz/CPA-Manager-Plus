import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';

export type WrappedHonorGlyph =
  | 'prism'
  | 'orbit'
  | 'compass'
  | 'loop'
  | 'conduit'
  | 'pulse'
  | 'spectrum'
  | 'shield';

export interface EvaluatedWrappedHonor {
  id: string;
  tier: 'earned' | 'near';
  glyph: WrappedHonorGlyph;
  progress: number;
  metricParams: Record<string, string | number>;
}

interface HonorRule {
  id: string;
  glyph: WrappedHonorGlyph;
  evaluate: (
    summary: AnalyticsWrappedSummaryResponse,
    highlights: AnalyticsWrappedHighlightsResponse | null
  ) => { earned: boolean; progress: number; params: Record<string, string | number> } | null;
}

const HONOR_RULES: HonorRule[] = [
  {
    id: 'chronometer_keeper',
    glyph: 'orbit',
    evaluate: (s) => {
      const streak = s.totals.longest_streak_days;
      if (streak <= 0) return null;
      return {
        earned: streak >= 60,
        progress: Math.min(1, streak / 60),
        params: { days: streak },
      };
    },
  },
  {
    id: 'token_billionaire',
    glyph: 'prism',
    evaluate: (s) => {
      const tokens = s.totals.total_tokens;
      if (tokens <= 0) return null;
      const billions = Number((tokens / 1_000_000_000).toFixed(2));
      const yi = Number((tokens / 100_000_000).toFixed(tokens >= 1_000_000_000 ? 1 : 2));
      return {
        earned: tokens >= 1_000_000_000,
        progress: Math.min(1, tokens / 1_000_000_000),
        params: { billions, yi },
      };
    },
  },
  {
    id: 'cache_actuary',
    glyph: 'loop',
    evaluate: (s) => {
      const hitPct = Math.round(s.totals.cache_hit_ratio * 100);
      if (s.totals.cache_read_tokens <= 0) return null;
      return {
        earned: s.totals.cache_hit_ratio >= 0.55 && s.totals.requests >= 100,
        progress: Math.min(1, s.totals.cache_hit_ratio / 0.55),
        params: { pct: hitPct },
      };
    },
  },
  {
    id: 'multi_route_conductor',
    glyph: 'conduit',
    evaluate: (s) => {
      const providers = s.gateway_shield.distinct_providers;
      const credentials = s.gateway_shield.distinct_credentials;
      if (providers <= 0) return null;
      return {
        earned: providers >= 3 || credentials >= 6,
        progress: Math.min(1, Math.max(providers / 3, credentials / 6)),
        params: { providers, credentials },
      };
    },
  },
  {
    id: 'night_observer',
    glyph: 'compass',
    evaluate: (s) => {
      const pct = Math.round(s.totals.night_share_pct);
      if (s.totals.requests < 50) return null;
      return {
        earned: s.totals.night_share_pct >= 22,
        progress: Math.min(1, s.totals.night_share_pct / 22),
        params: { pct },
      };
    },
  },
  {
    id: 'peak_burst_pilot',
    glyph: 'pulse',
    evaluate: (_s, hl) => {
      const peak = hl?.concurrency?.peak ?? 0;
      if (peak <= 0) return null;
      return {
        earned: peak >= 12,
        progress: Math.min(1, peak / 12),
        params: { peak },
      };
    },
  },
  {
    id: 'long_context_diver',
    glyph: 'spectrum',
    evaluate: (s) => {
      const pct = Math.round(s.totals.long_context_ratio * 100);
      if (s.totals.long_context_input_tokens <= 0) return null;
      return {
        earned: s.totals.long_context_ratio >= 0.15,
        progress: Math.min(1, s.totals.long_context_ratio / 0.15),
        params: { pct },
      };
    },
  },
  {
    id: 'deep_thinker',
    glyph: 'prism',
    evaluate: (s, hl) => {
      const effortPct = hl?.effort?.top_effort_share_pct ?? 0;
      if (hl?.effort && hl.effort.observed_requests >= 20) {
        return {
          earned: effortPct >= 45,
          progress: Math.min(1, effortPct / 45),
          params: { pct: Math.round(effortPct) },
        };
      }
      const totalOut = s.totals.regular_output_tokens + s.totals.reasoning_tokens;
      if (totalOut <= 0 || s.totals.reasoning_tokens <= 0) return null;
      const reasonPct = Math.round((s.totals.reasoning_tokens / totalOut) * 100);
      return {
        earned: reasonPct >= 35,
        progress: Math.min(1, reasonPct / 35),
        params: { pct: reasonPct },
      };
    },
  },
  {
    id: 'model_nomad',
    glyph: 'spectrum',
    evaluate: (s) => {
      const count = s.models.length;
      if (count <= 1) return null;
      return {
        earned: count >= 6 && s.reigns.length >= 2,
        progress: Math.min(1, count / 6),
        params: { count, eras: Math.max(1, s.reigns.length) },
      };
    },
  },
  {
    id: 'weekend_builder',
    glyph: 'orbit',
    evaluate: (s) => {
      const pct = Math.round(s.totals.weekend_share_pct);
      if (s.totals.requests < 50) return null;
      return {
        earned: s.totals.weekend_share_pct >= 32,
        progress: Math.min(1, s.totals.weekend_share_pct / 32),
        params: { pct },
      };
    },
  },
  {
    id: 'steady_gateway',
    glyph: 'shield',
    evaluate: (s) => {
      if (s.totals.requests < 200) return null;
      const rate = Number(s.totals.success_rate_pct.toFixed(1));
      return {
        earned: s.totals.success_rate_pct >= 98.5,
        progress: Math.min(1, s.totals.success_rate_pct / 98.5),
        params: { rate },
      };
    },
  },
  {
    id: 'precision_sprinter',
    glyph: 'pulse',
    evaluate: (s) => {
      const tps = s.totals.avg_stream_tps;
      if (tps === null || !Number.isFinite(tps) || tps <= 0) return null;
      return {
        earned: tps >= 75,
        progress: Math.min(1, tps / 75),
        params: { tps: Math.round(tps) },
      };
    },
  },
  {
    id: 'high_throughput_engine',
    glyph: 'conduit',
    evaluate: (s) => {
      const reqs = s.totals.requests;
      if (reqs <= 0) return null;
      return {
        earned: reqs >= 10_000,
        progress: Math.min(1, reqs / 10_000),
        params: { count: Math.round(reqs).toLocaleString('en-US') },
      };
    },
  },
];

/**
 * Evaluates CPAMP engineering honors strictly distinguishing earned milestones
 * from approaching ("near") progress badges so unachieved thresholds are never
 * presented as formal awards.
 */
export function evaluateWrappedHonors(
  summary: AnalyticsWrappedSummaryResponse,
  highlights: AnalyticsWrappedHighlightsResponse | null
): EvaluatedWrappedHonor[] {
  const earned: EvaluatedWrappedHonor[] = [];
  let bestNear: EvaluatedWrappedHonor | null = null;

  for (const rule of HONOR_RULES) {
    const res = rule.evaluate(summary, highlights);
    if (!res) continue;
    if (res.earned) {
      earned.push({
        id: rule.id,
        tier: 'earned',
        glyph: rule.glyph,
        progress: 1,
        metricParams: res.params,
      });
    } else if (!bestNear || res.progress > bestNear.progress) {
      bestNear = {
        id: rule.id,
        tier: 'near',
        glyph: rule.glyph,
        progress: res.progress,
        metricParams: res.params,
      };
    }
  }

  if (earned.length > 0) {
    return earned;
  }
  if (bestNear && bestNear.progress >= 0.4) {
    return [bestNear];
  }
  return [
    {
      id: 'gateway_chronicler',
      tier: 'earned',
      glyph: 'prism',
      progress: 1,
      metricParams: { days: summary.totals.active_days },
    },
  ];
}
