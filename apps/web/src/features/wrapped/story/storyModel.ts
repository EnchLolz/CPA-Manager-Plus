import type {
  AnalyticsWrappedDailyPoint,
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedModelSummary,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';

export type AfterEnterSceneId =
  | 'overture'
  | 'first_light'
  | 'scale'
  | 'guess_lead'
  | 'remember_day'
  | 'polyphony'
  | 'receipt'
  | 'identity'
  | 'after_enter';

export interface SceneTiming {
  id: AfterEnterSceneId;
  index: number;
  durationSec: number;
  bpm: number;
  titleKey: string;
}

// BPM and bar-aligned durations mirror MOVEMENTS in afterEnterScore.ts so auto-advance lands on musical bar downbeats.
export const AFTER_ENTER_SCENES: readonly SceneTiming[] = [
  { id: 'overture', index: 0, durationSec: 0, bpm: 80, titleKey: 'wrapped_story.scene_00_name' },
  { id: 'first_light', index: 1, durationSec: 18.5, bpm: 84, titleKey: 'wrapped_story.scene_01_name' },
  { id: 'scale', index: 2, durationSec: 19.59, bpm: 98, titleKey: 'wrapped_story.scene_02_name' },
  { id: 'guess_lead', index: 3, durationSec: 16.55, bpm: 116, titleKey: 'wrapped_story.scene_03_name' },
  { id: 'remember_day', index: 4, durationSec: 15.79, bpm: 76, titleKey: 'wrapped_story.scene_04_name' },
  { id: 'polyphony', index: 5, durationSec: 15.48, bpm: 124, titleKey: 'wrapped_story.scene_05_name' },
  { id: 'receipt', index: 6, durationSec: 13.33, bpm: 108, titleKey: 'wrapped_story.scene_06_name' },
  { id: 'identity', index: 7, durationSec: 16.36, bpm: 88, titleKey: 'wrapped_story.scene_07_name' },
  { id: 'after_enter', index: 8, durationSec: 12.63, bpm: 76, titleKey: 'wrapped_story.scene_08_name' },
] as const;

export type KeycapMaterialId = 'titanium' | 'amber' | 'prism';

export type AfterEnterRoleId =
  | 'polyphonic_conductor'
  | 'echo_alchemist'
  | 'model_curator'
  | 'scroll_architect'
  | 'night_navigator'
  | 'marathon_producer'
  | 'soloist'
  | 'opening_guest';

export interface RoleDefinition {
  id: AfterEnterRoleId;
  enSubtitle: string;
  accentHex: string;
  secondaryHex: string;
  score: number;
  evidenceMetric: string;
}

export interface CityTowerPoint {
  date: string;
  dayIndex: number;
  tokens: number;
  calls: number;
  heightNorm: number; // smooth log-normalized 0.14..1.0
  dominantModelIdx: number;
  dominantModelName: string;
  colorHex: string;
  isPeak: boolean;
}

export interface TicketCandidate {
  model: AnalyticsWrappedModelSummary;
  rankIndex: number; // 0 = token leader, 1..2 = rivals
  isWinner: boolean;
  isCallHeavyDecoy: boolean;
  colorHex: string;
  instrumentIndex: number; // 0 = crystal piano/bell, 1 = warm pluck, 2 = velvet brass
}

export interface BurstTrackItem {
  offsetMs: number;
  durationMs: number;
  ttftMs: number;
  lane: number;
  model: string;
  colorHex: string;
  outputTokens: number;
  failed: boolean;
  continuesBefore: boolean;
  continuesAfter: boolean;
  activeAtPeak: boolean;
}

export interface SignatureSlot {
  bucket: number; // 0..7 (each 3 hours: 00-03, ..., 21-24)
  intensity: number; // 0..1 normalized
  noteDegree: number; // scale degree index 0..7
  chordDensity: 0 | 1 | 2; // 0=rest, 1=single note, 2=dyad
  timbreIndex: number; // 0..2 mapped from top models
}

export interface AfterEnterModel {
  snapshotId: string;
  year: number;
  timezone: string;
  isInstanceScope: boolean;
  scopeLabel: string;
  hasData: boolean;
  isPartialYear: boolean;
  isPartialCoverage: boolean;
  firstDate: string | null;
  lastDate: string | null;
  activeDays: number;
  longestStreakDays: number;
  totalTokens: number;
  totalRequests: number;
  distinctModels: number;
  cacheReadTokens: number;
  cacheHitRatio: number; // 0..1 (input cache read ratio)
  regularOutputTokens: number;
  reasoningTokens: number;
  longContextRatio: number;
  avgDailyTokens: number;
  peakDayDate: string | null;
  peakDayTokens: number;
  peakDaySharePct: number;
  peakVsOtherActiveRatio: number | null;
  peakDayHourly: number[]; // 24 hours (only populated when true peak-day hourly rows exist)
  hasPeakDayHourly: boolean;
  peakDayHourlyBasis: 'tokens' | 'calls' | null;
  peakDayHourPeak: number;
  peakDayDominantModel: string;
  peakDayClues: {
    topClientLabel: string;
    peakWindowLabel: string;
    topModels: string[];
    calls: number;
  } | null;
  hourlyTotals: number[]; // 24 hours across year
  nightSharePct: number;
  weekendSharePct: number;
  // City architecture (only real active days, never faking empty months)
  cityTowers: CityTowerPoint[];
  // Models, Clients & Guess stage
  models: AnalyticsWrappedModelSummary[];
  topModel: AnalyticsWrappedModelSummary | null;
  topClients: Array<{
    category: string;
    label: string;
    calls: number;
    tokens: number;
    sharePct: number;
  }>;
  ticketCandidates: TicketCandidate[];
  guessMode: 'trio' | 'duel' | 'solo' | 'time_fallback';
  hasCallVsTokenInversion: boolean;
  callLeader: AnalyticsWrappedModelSummary | null;
  // Concurrency burst
  peakConcurrency: number;
  peakConcurrencyAtMs: number;
  burstWindowStartMs: number;
  burstWindowEndMs: number;
  burstStartedCount: number;
  burstOverlappingCount: number;
  burstSampled: boolean;
  burstTruncated: boolean;
  burstTracks: BurstTrackItem[];
  burstLaneCount: number;
  // Pricing & Receipt
  pricingAvailable: boolean;
  pricingCoveragePct: number;
  estimatedCostUsd: number | null;
  estimatedCacheSavingUsd: number | null;
  unpricedRequests: number;
  receiptDeptKey: string;
  receiptStampKey: string;
  // Role Engine
  primaryRole: RoleDefinition;
  subRoles: RoleDefinition[];
  allQualifiedRoles: RoleDefinition[];
  // Personal 24h Signature
  signatureSlots: SignatureSlot[];
  // Raw coverage note
  rawTruncatedByRetention: boolean;
  incompleteDaysCount: number;
}

export const STAGE_MODEL_COLORS = [
  '#38bdf8', // electric cyan-blue
  '#a78bfa', // prism violet
  '#fb7185', // coral rose
  '#fbbf24', // sunrise amber
  '#34d399', // emerald glow
  '#60a5fa', // cobalt blue
  '#94a3b8', // titanium slate
] as const;

export function getModelColor(index: number): string {
  return STAGE_MODEL_COLORS[((index % STAGE_MODEL_COLORS.length) + STAGE_MODEL_COLORS.length) % STAGE_MODEL_COLORS.length];
}

export function getRoleI18nKeys(roleId: AfterEnterRoleId): { titleKey: string; taglineKey: string } {
  return {
    titleKey: `wrapped_story.role_${roleId}_title`,
    taglineKey: `wrapped_story.role_${roleId}_tagline`,
  };
}

export function packBurstLanes(
  traces: NonNullable<AnalyticsWrappedHighlightsResponse['peak_minute_burst']>['traces'],
  modelColorMap: Map<string, string>
): { items: BurstTrackItem[]; laneCount: number } {
  const sorted = [...traces].sort((a, b) => a.offset_ms - b.offset_ms || b.duration_ms - a.duration_ms);
  const laneEnds: number[] = [];
  const items: BurstTrackItem[] = [];

  for (const tr of sorted) {
    const start = Math.max(0, tr.offset_ms);
    const dur = Math.max(80, tr.duration_ms);
    const end = start + dur;
    let lane = laneEnds.findIndex((laneEnd) => laneEnd <= start + 40);
    if (lane === -1) {
      lane = laneEnds.length;
      laneEnds.push(end);
    } else {
      laneEnds[lane] = end;
    }
    const colorHex = modelColorMap.get(tr.model) ?? getModelColor(lane);
    items.push({
      offsetMs: start,
      durationMs: dur,
      ttftMs: tr.continues_before ? 0 : Math.max(0, Math.min(tr.ttft_ms, dur)),
      lane,
      model: tr.model,
      colorHex,
      outputTokens: tr.output_tokens,
      failed: tr.failed,
      continuesBefore: Boolean(tr.continues_before),
      continuesAfter: Boolean(tr.continues_after),
      activeAtPeak: Boolean(tr.active_at_peak),
    });
  }

  return { items, laneCount: Math.max(1, laneEnds.length) };
}

function computeModelEntropy(models: AnalyticsWrappedModelSummary[]): number {
  const meaningful = models.filter((m) => m.tokens > 0);
  if (meaningful.length <= 1) return 0;
  const total = meaningful.reduce((acc, m) => acc + m.tokens, 0);
  if (total <= 0) return 0;
  let entropy = 0;
  for (const m of meaningful) {
    const p = m.tokens / total;
    if (p > 0) entropy -= p * Math.log2(p);
  }
  return entropy / Math.log2(meaningful.length);
}

function buildSignatureSlots(
  hourlyTokens: number[],
  hourlyCalls: number[],
  topModelCount: number
): SignatureSlot[] {
  const raw: number[] = [];
  for (let b = 0; b < 8; b += 1) {
    let sum = 0;
    for (let h = b * 3; h < b * 3 + 3; h += 1) {
      sum += (hourlyTokens[h] ?? 0) > 0 ? (hourlyTokens[h] ?? 0) : (hourlyCalls[h] ?? 0);
    }
    raw.push(sum);
  }
  const peak = Math.max(1, ...raw);
  const total = raw.reduce((a, b) => a + b, 0);

  return raw.map((val, bucket) => {
    const intensity = total > 0 ? Math.min(1, val / peak) : 0;
    const prev = raw[(bucket + 7) % 8] ?? 0;
    const smooth = (prev * 0.25 + val * 0.75) / peak;
    const noteDegree = Math.min(7, Math.max(0, Math.round(smooth * 7)));
    const chordDensity: 0 | 1 | 2 = intensity < 0.08 ? 0 : intensity > 0.62 ? 2 : 1;
    const timbreIndex = topModelCount > 0 ? (bucket + (intensity > 0.5 ? 0 : 1)) % Math.min(3, topModelCount) : 0;
    return {
      bucket,
      intensity,
      noteDegree,
      chordDensity,
      timbreIndex,
    };
  });
}

function buildRoles(params: {
  activeDays: number;
  longestStreakDays: number;
  totalTokens: number;
  totalRequests: number;
  peakConcurrency: number;
  burstOverlappingCount: number;
  cacheHitRatio: number;
  cacheReadTokens: number;
  distinctModels: number;
  models: AnalyticsWrappedModelSummary[];
  longContextRatio: number;
  nightSharePct: number;
}): {
  primaryRole: RoleDefinition;
  subRoles: RoleDefinition[];
  allQualifiedRoles: RoleDefinition[];
} {
  const {
    activeDays,
    longestStreakDays,
    totalTokens,
    totalRequests,
    peakConcurrency,
    burstOverlappingCount,
    cacheHitRatio,
    cacheReadTokens,
    distinctModels,
    models,
    longContextRatio,
    nightSharePct,
  } = params;

  const candidates: RoleDefinition[] = [];
  const meaningfulModels = models.filter((m) => m.share_pct >= 1.5 || m.calls >= 20);
  const topSharePct = models[0]?.share_pct ?? 0;
  const entropy = computeModelEntropy(models);

  // 1. Polyphonic Conductor (并行指挥家)
  if (peakConcurrency >= 8 && totalRequests >= 20) {
    const overlapBonus = burstOverlappingCount >= 20 ? 14 : 6;
    const score = 62 + Math.min(28, Math.log2(peakConcurrency) * 6.2) + overlapBonus;
    candidates.push({
      id: 'polyphonic_conductor',
      enSubtitle: 'POLYPHONIC CONDUCTOR',
      accentHex: '#38bdf8',
      secondaryHex: '#a78bfa',
      score,
      evidenceMetric: `${peakConcurrency}`,
    });
  }

  // 2. Echo Alchemist (回声炼金师)
  if (cacheHitRatio >= 0.7 && cacheReadTokens >= 500_000) {
    const score = 58 + Math.min(32, (cacheHitRatio - 0.5) * 72);
    candidates.push({
      id: 'echo_alchemist',
      enSubtitle: 'ECHO ALCHEMIST',
      accentHex: '#34d399',
      secondaryHex: '#38bdf8',
      score,
      evidenceMetric: `${(cacheHitRatio * 100).toFixed(1)}%`,
    });
  }

  // 3. Model Curator (模型策展人)
  if (distinctModels >= 5 && meaningfulModels.length >= 3 && topSharePct < 78) {
    const score = 56 + Math.min(22, Math.log2(distinctModels) * 4.5) + entropy * 18;
    candidates.push({
      id: 'model_curator',
      enSubtitle: 'MODEL CURATOR',
      accentHex: '#fb7185',
      secondaryHex: '#fbbf24',
      score,
      evidenceMetric: `${distinctModels}`,
    });
  }

  // 4. Scroll Architect (长卷建筑师)
  if (longContextRatio >= 0.25 && totalRequests >= 30) {
    const score = 54 + Math.min(34, longContextRatio * 55);
    candidates.push({
      id: 'scroll_architect',
      enSubtitle: 'SCROLL ARCHITECT',
      accentHex: '#fbbf24',
      secondaryHex: '#38bdf8',
      score,
      evidenceMetric: `${(longContextRatio * 100).toFixed(0)}%`,
    });
  }

  // 5. Night Navigator (夜航领队)
  if (nightSharePct >= 22 && activeDays >= 5) {
    const score = 55 + Math.min(35, nightSharePct * 0.9);
    candidates.push({
      id: 'night_navigator',
      enSubtitle: 'NIGHT NAVIGATOR',
      accentHex: '#818cf8',
      secondaryHex: '#38bdf8',
      score,
      evidenceMetric: `${nightSharePct.toFixed(0)}%`,
    });
  }

  // 6. Marathon Producer (长跑制作人)
  if (longestStreakDays >= 14 || (activeDays >= 10 && longestStreakDays >= Math.max(7, activeDays * 0.6))) {
    const score = 52 + Math.min(30, longestStreakDays * 0.85);
    candidates.push({
      id: 'marathon_producer',
      enSubtitle: 'MARATHON PRODUCER',
      accentHex: '#60a5fa',
      secondaryHex: '#34d399',
      score,
      evidenceMetric: `${longestStreakDays}D`,
    });
  }

  // 7. Soloist (独奏家)
  if (models.length >= 1 && topSharePct >= 75 && totalTokens > 0) {
    const score = 54 + Math.min(32, (topSharePct - 60) * 0.9);
    candidates.push({
      id: 'soloist',
      enSubtitle: 'SOLOIST',
      accentHex: '#e2e8f0',
      secondaryHex: '#60a5fa',
      score,
      evidenceMetric: `${topSharePct.toFixed(0)}%`,
    });
  }

  // Sort deterministically by score descending, then canonical role order
  const order: AfterEnterRoleId[] = [
    'polyphonic_conductor',
    'echo_alchemist',
    'model_curator',
    'scroll_architect',
    'night_navigator',
    'marathon_producer',
    'soloist',
    'opening_guest',
  ];
  candidates.sort((a, b) => b.score - a.score || order.indexOf(a.id) - order.indexOf(b.id));

  if (candidates.length === 0) {
    const guest: RoleDefinition = {
      id: 'opening_guest',
      enSubtitle: 'OPENING GUEST',
      accentHex: '#fbbf24',
      secondaryHex: '#38bdf8',
      score: 40,
      evidenceMetric: `${Math.max(1, activeDays)}D`,
    };
    return {
      primaryRole: guest,
      subRoles: [],
      allQualifiedRoles: [guest],
    };
  }

  return {
    primaryRole: candidates[0],
    subRoles: candidates.slice(1, 3),
    allQualifiedRoles: candidates,
  };
}

export function buildAfterEnterModel(
  snapshotId: string,
  summary: AnalyticsWrappedSummaryResponse,
  highlights: AnalyticsWrappedHighlightsResponse | null
): AfterEnterModel {
  const { snapshot, totals, coverage } = summary;
  const models = summary.models ?? [];
  const daily = summary.daily_series ?? [];
  const activeDaily = daily.filter((d) => d.tokens > 0 || d.calls > 0);
  const hasData = totals.requests > 0 || totals.total_tokens > 0 || activeDaily.length > 0;

  const modelColorMap = new Map<string, string>();
  models.forEach((m, idx) => modelColorMap.set(m.name, getModelColor(idx)));

  const firstDate = activeDaily[0]?.date ?? null;
  const lastDate = activeDaily[activeDaily.length - 1]?.date ?? null;
  const activeDays = totals.active_days || activeDaily.length;
  const peakDayDate = totals.peak_day_date || null;
  const peakDayTokens = totals.peak_day_tokens || 0;
  const avgDailyTokens = activeDays > 0 ? totals.total_tokens / activeDays : 0;

  // Honest peak vs other active days ratio: (total - peak) / (activeDays - 1)
  let peakVsOtherActiveRatio: number | null = null;
  if (activeDays >= 2 && peakDayTokens > 0 && totals.total_tokens > peakDayTokens) {
    const otherMean = (totals.total_tokens - peakDayTokens) / (activeDays - 1);
    if (otherMean > 0) {
      peakVsOtherActiveRatio = Math.round((peakDayTokens / otherMean) * 10) / 10;
    }
  }
  const peakDaySharePct =
    totals.total_tokens > 0 && peakDayTokens > 0
      ? Math.round((peakDayTokens / totals.total_tokens) * 1000) / 10
      : 0;

  // Build City Towers ONLY from real active days (log-smoothed height so peak doesn't crush peers)
  const maxDayLog = Math.max(
    1,
    ...activeDaily.map((d) => Math.log10(Math.max(10, d.tokens > 0 ? d.tokens : d.calls * 100)))
  );
  const minDayLog = Math.min(
    maxDayLog,
    ...activeDaily.map((d) => Math.log10(Math.max(10, d.tokens > 0 ? d.tokens : d.calls * 100)))
  );
  const logSpan = Math.max(0.25, maxDayLog - minDayLog);

  const cityTowers: CityTowerPoint[] = activeDaily.map((d: AnalyticsWrappedDailyPoint) => {
    const v = Math.log10(Math.max(10, d.tokens > 0 ? d.tokens : d.calls * 100));
    const norm = 0.18 + ((v - minDayLog) / logSpan) * 0.82;
    const mIdx = Math.max(0, d.dominant_model_idx ?? 0);
    return {
      date: d.date,
      dayIndex: d.day_idx,
      tokens: d.tokens,
      calls: d.calls,
      heightNorm: Math.min(1, Math.max(0.18, norm)),
      dominantModelIdx: mIdx,
      dominantModelName: models[mIdx]?.name ?? models[0]?.name ?? '',
      colorHex: getModelColor(mIdx),
      isPeak: Boolean(peakDayDate && d.date === peakDayDate),
    };
  });

  // Extract peak day's true 24-hour slice from backend hourly_activity tuples:
  // [day_idx, hour, model_idx, tokens, calls] (wrapped.go:1058)
  const peakDayEntry = peakDayDate ? activeDaily.find((d) => d.date === peakDayDate) : undefined;
  const peakDayIdx = peakDayEntry?.day_idx ?? -1;
  const peakDayHourlyTokens = new Array<number>(24).fill(0);
  const peakDayHourlyCalls = new Array<number>(24).fill(0);
  let hasPeakDayTokens = false;
  let hasPeakDayCalls = false;
  if (peakDayIdx >= 0 && Array.isArray(summary.hourly_activity)) {
    for (const tuple of summary.hourly_activity) {
      const [dayIdx, hour, , tokens = 0, calls = 0] = tuple;
      if (dayIdx === peakDayIdx && hour >= 0 && hour < 24) {
        if (tokens > 0) {
          peakDayHourlyTokens[hour] += tokens;
          hasPeakDayTokens = true;
        }
        if (calls > 0) {
          peakDayHourlyCalls[hour] += calls;
          hasPeakDayCalls = true;
        }
      }
    }
  }
  const hasPeakDayHourly = hasPeakDayTokens || hasPeakDayCalls;
  const peakDayHourlyBasis: 'tokens' | 'calls' | null = hasPeakDayTokens
    ? 'tokens'
    : hasPeakDayCalls
      ? 'calls'
      : null;
  const peakDayHourly = hasPeakDayTokens
    ? peakDayHourlyTokens
    : hasPeakDayCalls
      ? peakDayHourlyCalls
      : new Array<number>(24).fill(0);
  const hourlyTotals =
    Array.isArray(summary.hourly_tokens) && summary.hourly_tokens.length === 24
      ? summary.hourly_tokens
      : Array.isArray(summary.hourly_distribution) && summary.hourly_distribution.length === 24
        ? summary.hourly_distribution
        : new Array<number>(24).fill(0);
  let peakDayHourPeak = totals.peak_hour ?? 0;
  if (hasPeakDayHourly) {
    let maxHourVal = 0;
    for (let h = 0; h < 24; h += 1) {
      if (peakDayHourly[h] > maxHourVal) {
        maxHourVal = peakDayHourly[h];
        peakDayHourPeak = h;
      }
    }
  }
  const peakDayTower = cityTowers.find((t) => t.isPeak);
  const peakDayDominantModel = peakDayTower?.dominantModelName || models[0]?.name || '';

  const formatClientLabel = (raw?: string): string => {
    const key = (raw ?? '').trim().toLowerCase();
    if (!key || key === 'other' || key === 'unknown') return '';
    const map: Record<string, string> = {
      codex_cli: 'Codex CLI',
      codex: 'Codex',
      claude_code: 'Claude Code',
      claude_code_cli: 'Claude Code',
      gemini_cli: 'Gemini CLI',
      opencode: 'OpenCode',
      omp: 'OMP',
      cursor: 'Cursor',
      cherry_studio: 'Cherry Studio',
      open_webui: 'Open WebUI',
      cline: 'Cline',
      roo_code: 'Roo Code',
      aider: 'Aider',
      windsurf: 'Windsurf',
      vscode: 'VS Code',
      python_sdk: 'Python SDK',
      node_sdk: 'Node.js SDK',
      go_sdk: 'Go SDK',
      curl: 'cURL',
    };
    if (map[key]) return map[key];
    return raw!
      .trim()
      .split(/[_\s-]+/)
      .filter(Boolean)
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join(' ');
  };

  const rawClues = highlights?.peak_day_clues ?? null;
  const padH = (h: number) => `${String(Math.max(0, Math.min(24, h))).padStart(2, '0')}:00`;
  const computedPeakWindowStart = (() => {
    let bestStart = peakDayHourPeak;
    let bestSum = -1;
    for (let h = 0; h < 24; h += 1) {
      const s = (peakDayHourly[h] ?? 0) + (h + 1 < 24 ? (peakDayHourly[h + 1] ?? 0) : 0);
      if (s > bestSum) {
        bestSum = s;
        bestStart = h;
      }
    }
    return bestStart;
  })();
  const topClients = (highlights?.clients ?? [])
    .filter((c) => c.category && c.category !== 'other' && c.category !== 'unknown' && c.calls > 0)
    .slice(0, 6)
    .map((c) => ({
      category: c.category,
      label: formatClientLabel(c.category) || c.category,
      calls: c.calls,
      tokens: c.total_tokens,
      sharePct: c.share_pct,
    }));
  const fallbackClientRaw = topClients[0]?.category;
  const peakDayClues =
    peakDayDate
      ? {
          topClientLabel: formatClientLabel(rawClues?.top_client || fallbackClientRaw),
          peakWindowLabel: rawClues
            ? `${padH(rawClues.peak_window_start)}–${padH(rawClues.peak_window_end)}`
            : `${padH(computedPeakWindowStart)}–${padH(Math.min(24, computedPeakWindowStart + 2))}`,
          topModels:
            rawClues?.top_models && rawClues.top_models.length > 0
              ? rawClues.top_models.slice(0, 2)
              : peakDayDominantModel
                ? [peakDayDominantModel]
                : [],
          calls: rawClues?.calls ?? peakDayEntry?.calls ?? 0,
        }
      : null;

  // Guess stage: select up to 3 genuine rivals (Token #1 + highest-call decoy + #2/#3)
  const topModel = models[0] ?? null;
  const sortedByCalls = [...models].sort((a, b) => b.calls - a.calls || b.tokens - a.tokens);
  const callLeader = sortedByCalls[0] ?? null;
  const hasCallVsTokenInversion = Boolean(
    topModel && callLeader && callLeader.name !== topModel.name && callLeader.calls > topModel.calls
  );

  const pickedModels: AnalyticsWrappedModelSummary[] = [];
  if (topModel) pickedModels.push(topModel);
  if (hasCallVsTokenInversion && callLeader) {
    pickedModels.push(callLeader);
  }
  for (const m of models) {
    if (pickedModels.length >= 3) break;
    if (!pickedModels.some((x) => x.name === m.name)) {
      pickedModels.push(m);
    }
  }

  // Deterministic non-spoiler display order for the 3 floating tickets
  const rawTickets: TicketCandidate[] = pickedModels.map((m, idx) => ({
    model: m,
    rankIndex: idx,
    isWinner: Boolean(topModel && m.name === topModel.name),
    isCallHeavyDecoy: Boolean(hasCallVsTokenInversion && callLeader && m.name === callLeader.name),
    colorHex: modelColorMap.get(m.name) ?? getModelColor(idx),
    instrumentIndex: idx % 3,
  }));
  // Keep the same order on replay without always revealing the winner in the same slot.
  const slotSeed = (snapshot.year ?? 0) * 31 + totals.requests * 7 + totals.total_tokens % 997;
  const winnerSlot = rawTickets.length > 0 ? slotSeed % rawTickets.length : 0;
  const ticketCandidates = rawTickets.map((_, index) =>
    rawTickets[(index - winnerSlot + rawTickets.length) % rawTickets.length]
  );

  const guessMode: AfterEnterModel['guessMode'] =
    ticketCandidates.length >= 3
      ? 'trio'
      : ticketCandidates.length === 2
        ? 'duel'
        : ticketCandidates.length === 1
          ? 'solo'
          : 'time_fallback';

  // Peak concurrency burst
  const burst = highlights?.peak_minute_burst ?? null;
  const peakConcurrency = burst?.peak_count ?? highlights?.concurrency?.peak ?? 0;
  const peakConcurrencyAtMs = burst?.peak_at_ms ?? highlights?.concurrency?.peak_at_ms ?? 0;
  const packed = burst?.traces?.length
    ? packBurstLanes(burst.traces, modelColorMap)
    : { items: [], laneCount: 1 };

  // Pricing coverage
  const pricingTruth = summary.pricing_truth;
  const pricingAvailable =
    !pricingTruth?.pricing_unavailable &&
    totals.estimated_cost_usd !== null &&
    totals.estimated_cost_usd !== undefined &&
    (pricingTruth?.priced_requests ?? 0) > 0;
  const pricingCoveragePct =
    pricingTruth && pricingTruth.total_requests > 0
      ? Math.round((pricingTruth.priced_requests / pricingTruth.total_requests) * 1000) / 10
      : 0;

  // Honest receipt department title & witty closing line
  const receiptDeptKey =
    totals.night_share_pct >= 25
      ? 'wrapped_story.receipt_dept_night'
      : peakConcurrency >= 10
        ? 'wrapped_story.receipt_dept_parallel'
        : models.length >= 8
          ? 'wrapped_story.receipt_dept_tasting'
          : 'wrapped_story.receipt_dept_allday';

  const receiptStampKey =
    peakConcurrency >= 12
      ? 'wrapped_story.receipt_punch_parallel'
      : totals.cache_hit_ratio >= 0.8
        ? 'wrapped_story.receipt_punch_cache'
        : models.length >= 10
          ? 'wrapped_story.receipt_punch_models'
          : 'wrapped_story.receipt_punch_default';

  const rolePack = buildRoles({
    activeDays,
    longestStreakDays: totals.longest_streak_days,
    totalTokens: totals.total_tokens,
    totalRequests: totals.requests,
    peakConcurrency,
    burstOverlappingCount: burst?.window_overlapping_count ?? burst?.total_in_window ?? 0,
    cacheHitRatio: totals.cache_hit_ratio,
    cacheReadTokens: totals.cache_read_tokens,
    distinctModels: models.length,
    models,
    longContextRatio: totals.long_context_ratio,
    nightSharePct: totals.night_share_pct,
  });

  const signatureSlots = buildSignatureSlots(
    summary.hourly_tokens ?? [],
    summary.hourly_distribution ?? [],
    models.length
  );

  const isInstanceScope = snapshot.scope_kind !== 'api_key';
  const scopeLabel = isInstanceScope ? '' : snapshot.scope_label;

  return {
    snapshotId,
    year: snapshot.year ?? new Date().getFullYear(),
    timezone: snapshot.timezone,
    isInstanceScope,
    scopeLabel,
    hasData,
    isPartialYear: Boolean(coverage.is_partial_year),
    isPartialCoverage: Boolean(
      coverage.incomplete || (firstDate && !firstDate.endsWith('-01-01') && activeDays < 300)
    ),
    firstDate,
    lastDate,
    activeDays,
    longestStreakDays: totals.longest_streak_days,
    totalTokens: totals.total_tokens,
    totalRequests: totals.requests,
    distinctModels: models.length,
    cacheReadTokens: totals.cache_read_tokens,
    cacheHitRatio: totals.cache_hit_ratio,
    regularOutputTokens: totals.regular_output_tokens,
    reasoningTokens: totals.reasoning_tokens,
    longContextRatio: totals.long_context_ratio,
    avgDailyTokens,
    peakDayDate,
    peakDayTokens,
    peakDaySharePct,
    peakVsOtherActiveRatio,
    peakDayHourly,
    hasPeakDayHourly,
    peakDayHourlyBasis,
    peakDayHourPeak,
    peakDayDominantModel,
    peakDayClues,
    hourlyTotals,
    nightSharePct: totals.night_share_pct,
    weekendSharePct: totals.weekend_share_pct,
    cityTowers,
    models,
    topModel,
    topClients,
    ticketCandidates,
    guessMode,
    hasCallVsTokenInversion,
    callLeader,
    peakConcurrency,
    peakConcurrencyAtMs,
    burstWindowStartMs: burst?.window_start_ms ?? 0,
    burstWindowEndMs: burst?.window_end_ms ?? 0,
    burstStartedCount: burst?.window_started_count ?? burst?.total_in_window ?? 0,
    burstOverlappingCount: burst?.window_overlapping_count ?? burst?.total_in_window ?? 0,
    burstSampled: Boolean(burst?.sampled),
    burstTruncated: Boolean(burst?.truncated_by_work_limit || highlights?.coverage?.truncated_by_work_limit),
    burstTracks: packed.items,
    burstLaneCount: packed.laneCount,
    pricingAvailable,
    pricingCoveragePct,
    estimatedCostUsd: totals.estimated_cost_usd ?? null,
    estimatedCacheSavingUsd: totals.estimated_cache_net_saving_usd ?? null,
    unpricedRequests: pricingTruth?.unpriced_requests ?? 0,
    receiptDeptKey,
    receiptStampKey,
    primaryRole: rolePack.primaryRole,
    subRoles: rolePack.subRoles,
    allQualifiedRoles: rolePack.allQualifiedRoles,
    signatureSlots,
    rawTruncatedByRetention: Boolean(highlights?.coverage?.is_truncated_by_retention),
    incompleteDaysCount: coverage.incomplete_days?.length ?? 0,
  };
}
