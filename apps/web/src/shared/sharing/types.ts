export type SharePosterTheme = 'dark' | 'light';
export type SharePosterLayout = 'monograph' | 'plate' | 'specimen';
export type ShareRedactionPreset = 'minimal' | 'standard' | 'full';

export interface SharePosterPalette {
  bgCanvas: string;
  bgElevated: string;
  bgSubtle: string;
  bgProvenance: string;
  borderHairline: string;
  borderStrong: string;
  inkPrimary: string;
  inkSecondary: string;
  inkMuted: string;
  inkCore: string;
  inkEmerald: string;
  inkAmber: string;
  prismCore: string;
  prismCyan: string;
  prismEmerald: string;
  prismAmber: string;
  prismViolet: string;
  prismRose: string;
  prismSlate: string;
  gridLine: string;
  glowSoft: string;
  glowEmerald: string;
  watermark: string;
  modelSeries: string[];
}

export interface SharePosterHonor {
  id: string;
  title: string;
  subtitle: string;
  tier: 'earned' | 'near';
  badgeLabel: string;
}

export interface SharePosterChronometerRing {
  dayIdx: number;
  hour: number;
  modelIdx: number;
  tokens: number;
}

export interface SharePosterDailyPoint {
  dayIdx: number;
  date: string;
  tokens: number;
  dominantModelIdx: number;
}

export interface SharePosterModelRow {
  name: string;
  tokens: number;
  sharePct: number;
  colorIndex: number;
}

export interface SharePosterDossierData {
  yearLabel: string;
  editionBadgeText: string;
  titleLabel: string;
  plateHeaderTitle: string;
  specimenHeaderTitle: string;
  brandName: string;
  brandDomain: string;
  windowDays: number;
  fromDate: string;
  toDate: string;
  timezone: string;
  scopeKind: 'instance' | 'api_key';
  scopeLabel: string;
  instanceScopeLabel: string;
  redactedScopeLabel: string;
  coverageLabel: string;
  pricingBasisLabel: string;
  generatedDate: string;
  honor: SharePosterHonor;
  sealPrefixLabel: string;
  totalTokensText: string;
  totalTokensUnitLabel: string;
  requestsText: string;
  requestsLabel: string;
  activeDaysText: string;
  activeDaysLabel: string;
  activeDaysBadgeText: string;
  streakText: string;
  successRateText: string;
  successRateInlineText: string;
  successRateLabel: string;
  cacheHitText: string;
  cacheHitLabel: string;
  cacheCachedBadgeText: string;
  cacheReadSubText: string;
  estimatedCostText: string | null;
  estimatedCostLabel: string;
  estimatedCostSubText: string | null;
  estimatedCacheSavingText: string | null;
  estimatedCacheSavingLabel: string;
  topLeaderLabel: string;
  topLeaderName: string;
  topLeaderSubText: string;
  gatewayLabel: string;
  gatewaySummaryText: string;
  peakConcurrencyText: string | null;
  peakConcurrencyLabel: string;
  topClientText: string | null;
  topClientLabel: string;
  highlightsPending: boolean;
  highlightsPendingText: string;
  modelsCountText: string;
  otherModelsLabel: string;
  otherModelsSharePct: number;
  redactedHintLabel: string;
  provenanceScopePrefix: string;
  provenanceCoveragePrefix: string;
  provenancePricingPrefix: string;
  chronometerCells: SharePosterChronometerRing[];
  dailySeries: SharePosterDailyPoint[];
  topModels: SharePosterModelRow[];
}

export interface SharePosterRenderOptions {
  layout: SharePosterLayout;
  theme: SharePosterTheme;
  preset: ShareRedactionPreset;
  palette: SharePosterPalette;
}
