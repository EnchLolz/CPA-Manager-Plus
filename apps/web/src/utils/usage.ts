import i18n from '@/i18n';
import { maskApiKey } from './format';
import { normalizeAuthIndex } from './authIndex';
import { parseTimestampMs } from './timestamp';
import { normalizeAnalyticsModel } from './analyticsModel';
import { sha256Hex } from './apiKeyHash';

export { normalizeAuthIndex };
export { normalizeAnalyticsModel } from './analyticsModel';

export interface ModelPriceContextTier {
  thresholdTokens: number;
  prompt: number;
  completion: number;
  cache: number;
  cacheRead?: number;
  cacheCreation?: number;
  promptConfigured?: boolean;
  completionConfigured?: boolean;
  cacheConfigured?: boolean;
  cacheReadConfigured?: boolean;
  cacheCreationConfigured?: boolean;
}

export interface ModelPriceServiceTier {
  mode: string;
  serviceTier: string;
  prompt: number;
  completion: number;
  cache: number;
  cacheRead?: number;
  cacheCreation?: number;
  promptConfigured?: boolean;
  completionConfigured?: boolean;
  cacheConfigured?: boolean;
  cacheReadConfigured?: boolean;
  cacheCreationConfigured?: boolean;
}

export interface ModelPrice {
  prompt: number;
  completion: number;
  cache: number;
  cacheRead?: number;
  cacheCreation?: number;
  promptConfigured?: boolean;
  completionConfigured?: boolean;
  cacheReadConfigured?: boolean;
  cacheCreationConfigured?: boolean;
  source?: string;
  sourceModelId?: string;
  associationMode?: 'auto' | 'pinned' | 'manual';
  rawJson?: string;
  contextTiers?: ModelPriceContextTier[];
  serviceTiers?: ModelPriceServiceTier[];
  updatedAtMs?: number;
  syncedAtMs?: number;
}

export interface UsageTokens {
  input_tokens?: number;
  output_tokens?: number;
  reasoning_tokens?: number;
  cached_tokens?: number;
  cache_tokens?: number;
  cache_read_tokens?: number;
  cache_read_input_tokens?: number;
  cacheReadInputTokens?: number;
  cache_creation_tokens?: number;
  cache_creation_input_tokens?: number;
  cacheCreationInputTokens?: number;
  cache_write_tokens?: number;
  cacheWriteTokens?: number;
  cache_write_input_tokens?: number;
  cacheWriteInputTokens?: number;
  total_tokens?: number;
  cache_input_mode?: CacheInputMode | string;
  cacheInputMode?: CacheInputMode | string;
}

export type CacheInputMode =
  | 'included_in_input'
  | 'separate_from_input'
  | 'read_included_creation_separate';

export interface UsageResponseHeaderQuotaWindow {
  used_percent?: number;
  reset_at_ms?: number;
  reset_after_seconds?: number;
  window_minutes?: number;
}

export interface UsageResponseHeaderMetadata {
  quota?: {
    plan_type?: string;
    active_limit?: string;
    rate_limit_reached_type?: string;
    summary_window_kind?: string;
    summary_window_source?: string;
    reached_window_kind?: string;
    reached_window_source?: string;
    primary?: UsageResponseHeaderQuotaWindow;
    secondary?: UsageResponseHeaderQuotaWindow;
    recover_at_ms?: number;
    used_percent?: number;
  };
  errors?: {
    kind?: string;
    code?: string;
    authorization_error?: string;
    ide_error_code?: string;
    ide_root_error_code?: string;
    retry_after_seconds?: number;
    retry_after_recover_at_ms?: number;
    rate_limit_bypass?: string;
    should_retry?: boolean;
  };
  trace?: {
    primary_trace_id?: string;
    openai_request_id?: string;
    request_id?: string;
    oneapi_request_id?: string;
    cf_ray?: string;
    eagle_id?: string;
    cloud_ai_companion_trace_id?: string;
    client_request_id?: string;
    zeabur_request_id?: string;
    traceparent?: string;
  };
  routing?: {
    openai_proxy_wasm?: string;
    models_etag?: string;
    new_api_version?: string;
    server?: string;
    via?: string;
    cf_cache_status?: string;
    site_cache_status?: string;
    served_by?: string;
    mife_upstream_status?: string;
  };
  response?: {
    content_type?: string;
    content_length?: number;
    content_disposition?: string;
    server_timing?: string;
  };
  providers?: {
    antigravity_trace_id?: string;
    antigravity_server_timing?: string;
    mife_upstream_status?: string;
    oneapi_request_id?: string;
    cloudflare_ray?: string;
    cloudflare_cache_status?: string;
  };
  rate_limit?: {
    requests?: { limit?: number; remaining?: number };
    tokens?: { limit?: number; remaining?: number };
  };
  data_policy?: {
    retention_mode?: string;
    zero_retention?: boolean;
  };
  provider_usage?: {
    provider?: string;
    kind?: string;
    state?: string;
    code?: string;
    model?: string;
    unit?: string;
    actual?: number;
    limit?: number;
    remaining?: number;
    overage?: number;
    window_kind?: string;
    observed_at_ms?: number;
    recover_at_ms?: number;
    recover_at_estimated?: boolean;
    source?: string;
  };
}

export interface UsageDetail {
  timestamp: string;
  source: string;
  source_hash?: string;
  sourceHash?: string;
  auth_index: string | number | null;
  api_key_hash?: string;
  apiKeyHash?: string;
  account_snapshot?: string;
  accountSnapshot?: string;
  auth_label_snapshot?: string;
  authLabelSnapshot?: string;
  auth_file_snapshot?: string;
  authFileSnapshot?: string;
  auth_provider_snapshot?: string;
  authProviderSnapshot?: string;
  auth_account_id_snapshot?: string;
  authAccountIdSnapshot?: string;
  auth_project_id_snapshot?: string;
  authProjectIdSnapshot?: string;
  auth_snapshot_at_ms?: number;
  authSnapshotAtMs?: number;
  auth_type?: string;
  authType?: string;
  client_ip?: string;
  clientIp?: string;
  x_forwarded_for?: string;
  xForwardedFor?: string;
  user_agent?: string;
  userAgent?: string;
  reasoning_effort?: string;
  reasoningEffort?: string;
  service_tier?: string;
  serviceTier?: string;
  request_service_tier?: string;
  requestServiceTier?: string;
  response_service_tier?: string;
  responseServiceTier?: string;
  cache_input_mode?: CacheInputMode | string;
  cacheInputMode?: CacheInputMode | string;
  accounting_version?: number;
  token_breakdown?: Record<string, unknown>;
  raw_json?: string;
  rawJson?: string;
  executor_type?: string;
  executorType?: string;
  provider?: string;
  analytics_model?: string;
  analyticsModel?: string;
  requested_model?: string;
  requestedModel?: string;
  resolved_model?: string;
  resolvedModel?: string;
  response_model?: string;
  responseModel?: string;
  session_id?: string;
  sessionId?: string;
  parent_session_id?: string;
  parentSessionId?: string;
  access_token_sha256?: string;
  accessTokenSha256?: string;
  generate?: boolean;
  stream?: boolean;
  latency_ms?: number;
  ttft_ms?: number;
  tokens: UsageTokens;
  failed: boolean;
  fail_status_code?: number | null;
  failStatusCode?: number | null;
  fail_summary?: string;
  failSummary?: string;
  client_category?: string;
  clientCategory?: string;
  fail_code?: string;
  failCode?: string;
  response_metadata?: UsageResponseHeaderMetadata;
  responseMetadata?: UsageResponseHeaderMetadata;
  header_quota_recover_at_ms?: number | null;
  headerQuotaRecoverAtMs?: number | null;
  header_quota_used_percent?: number | null;
  headerQuotaUsedPercent?: number | null;
  header_quota_plan_type?: string;
  headerQuotaPlanType?: string;
  header_error_kind?: string;
  headerErrorKind?: string;
  header_error_code?: string;
  headerErrorCode?: string;
  header_trace_id?: string;
  headerTraceId?: string;
  fail_body?: string;
  failBody?: string;
  __modelName?: string;
  __requestedModel?: string;
  __resolvedModel?: string;
  __responseModel?: string;
  __timestampMs?: number;
}

export interface UsageDetailWithEndpoint extends UsageDetail {
  __endpoint: string;
  __endpointMethod?: string;
  __endpointPath?: string;
  __timestampMs: number;
}

export interface DurationFormatOptions {
  maxUnits?: number;
  invalidText?: string;
  secondDecimals?: number | 'auto';
  locale?: string;
}

const TOKENS_PER_PRICE_UNIT = 1_000_000;
const MODEL_PRICE_STORAGE_KEY = 'cli-proxy-model-prices-v2';
const USAGE_ENDPOINT_METHOD_REGEX = /^(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD)\s+(\S+)/i;
export const USAGE_SOURCE_PREFIX_KEY = 'k:';
export const USAGE_SOURCE_PREFIX_HASH = 'h:';
export const USAGE_SOURCE_PREFIX_MASKED = 'm:';
export const USAGE_SOURCE_PREFIX_TEXT = 't:';
const CANONICAL_HASHED_SOURCE_REGEX = /^h:[0-9a-fA-F]{64}$/;
const FNV_KEY_SOURCE_REGEX = /^k:[0-9a-fA-F]{16}$/;
const KEY_LIKE_TOKEN_REGEX =
  /(sk-proj-[A-Za-z0-9-_]{6,}|sk-ant-[A-Za-z0-9-_]{6,}|sk-[A-Za-z0-9-_]{6,}|sess-[A-Za-z0-9-_]{6,}|ghp_[A-Za-z0-9]{6,}|github_pat_[A-Za-z0-9_]{20,}|AIza[0-9A-Za-z-_]{8,}|hf_[A-Za-z0-9]{6,}|pk_[A-Za-z0-9]{6,}|rk_[A-Za-z0-9]{6,})/;
const MASKED_TOKEN_HINT_REGEX = /^[^\s]{1,24}(\*{2,}|\.{3})[^\s]{1,24}$/;
const BACKEND_MASKED_SOURCE_REGEX = /^m:(\*{4}|[^\s/\\]{4}\.\.\.[^\s/\\]{4})$/;

const keyFingerprintCache = new Map<string, string>();
const usageDetailsCache = new WeakMap<object, UsageDetail[]>();
const usageDetailsWithEndpointCache = new WeakMap<object, UsageDetailWithEndpoint[]>();
const CACHE_READ_TOKEN_KEYS = [
  'cache_read_tokens',
  'cacheReadTokens',
  'cache_read_input_tokens',
  'cacheReadInputTokens',
] as const;
const CACHE_CREATION_TOKEN_KEYS = [
  'cache_creation_tokens',
  'cacheCreationTokens',
  'cache_creation_input_tokens',
  'cacheCreationInputTokens',
  'cache_write_tokens',
  'cacheWriteTokens',
  'cache_write_input_tokens',
  'cacheWriteInputTokens',
] as const;

const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value);

const toFiniteNumber = (value: unknown): number => {
  const numberValue = typeof value === 'number' ? value : Number(value);
  return Number.isFinite(numberValue) ? numberValue : 0;
};

const readFirstTokenNumber = (record: Record<string, unknown>, keys: readonly string[]): number => {
  for (const key of keys) {
    const value = toFiniteNumber(record[key]);
    if (value !== 0) return value;
  }
  return 0;
};

const toPositiveNumber = (value: unknown): number | undefined => {
  const numberValue = toFiniteNumber(value);
  return numberValue > 0 ? numberValue : undefined;
};

const toOptionalNumber = (value: unknown): number | undefined => {
  if (value === null || value === undefined || (typeof value === 'string' && value.trim() === '')) {
    return undefined;
  }
  const numberValue = toFiniteNumber(value);
  return Number.isFinite(numberValue) ? numberValue : undefined;
};

const readDetailString = (value: unknown): string | undefined => {
  if (value === null || value === undefined) return undefined;
  const text = String(value).trim();
  return text || undefined;
};

const readResponseHeaderMetadata = (value: unknown): UsageResponseHeaderMetadata | undefined =>
  isRecord(value) ? (value as UsageResponseHeaderMetadata) : undefined;

const normalizedModelSlug = (modelName: string): string => {
  const normalized = String(modelName ?? '')
    .trim()
    .toLowerCase();
  const separator = normalized.lastIndexOf('/');
  return separator >= 0 ? normalized.slice(separator + 1) : normalized;
};

const isModelFamily = (modelName: string, family: string): boolean => {
  const slug = normalizedModelSlug(modelName);
  return slug === family || slug.startsWith(`${family}-`);
};

const isGpt56Model = (modelName: string): boolean => isModelFamily(modelName, 'gpt-5.6');

const isGeminiModelSlug = (modelName: string): boolean => {
  const slug = normalizedModelSlug(modelName);
  return slug.startsWith('gemini') || slug.includes('gemini-');
};

const supportsLongContextPremium = (modelName: string): boolean => {
  const slug = normalizedModelSlug(modelName);
  if (isGpt56Model(slug)) return true;
  if (slug === 'gpt-5.5' || slug.startsWith('gpt-5.5-20')) return true;
  return (
    slug === 'gpt-5.4' ||
    slug.startsWith('gpt-5.4-20') ||
    slug === 'gpt-5.4-pro' ||
    slug.startsWith('gpt-5.4-pro-20')
  );
};

const isConfiguredPriceValue = (value: unknown, configured?: boolean): boolean => {
  if (configured === true) {
    if (value === undefined) return true;
    const parsed = Number(value);
    return Number.isFinite(parsed) && parsed >= 0;
  }
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed > 0;
};

type EffectiveModelPrice = ModelPrice & {
  tierCacheConfigured?: boolean;
};

const lookupModelPrice = (
  modelPrices: Record<string, ModelPrice>,
  modelName: string
): ModelPrice | undefined => {
  const key = modelName.trim();
  if (!key || !Object.prototype.hasOwnProperty.call(modelPrices, key)) {
    return undefined;
  }
  return modelPrices[key];
};

const getOfficialGpt56Price = (modelName: string): ModelPrice | undefined => {
  if (isModelFamily(modelName, 'gpt-5.6-sol')) {
    return {
      prompt: 5,
      completion: 30,
      cache: 0.5,
      cacheRead: 0.5,
      cacheCreation: 6.25,
      promptConfigured: true,
      completionConfigured: true,
      cacheReadConfigured: true,
      cacheCreationConfigured: true,
    };
  }
  if (isModelFamily(modelName, 'gpt-5.6-terra')) {
    return {
      prompt: 2.5,
      completion: 15,
      cache: 0.25,
      cacheRead: 0.25,
      cacheCreation: 3.125,
      promptConfigured: true,
      completionConfigured: true,
      cacheReadConfigured: true,
      cacheCreationConfigured: true,
    };
  }
  if (isModelFamily(modelName, 'gpt-5.6-luna')) {
    return {
      prompt: 1,
      completion: 6,
      cache: 0.1,
      cacheRead: 0.1,
      cacheCreation: 1.25,
      promptConfigured: true,
      completionConfigured: true,
      cacheReadConfigured: true,
      cacheCreationConfigured: true,
    };
  }
  return undefined;
};

export function getServiceTierMultiplier(modelName: string, serviceTier?: string): number {
  const tier = String(serviceTier ?? '')
    .trim()
    .toLowerCase();
  if (tier === 'flex' || tier === 'batch') return 0.5;
  if (tier !== 'priority' && tier !== 'fast') return 1;

  const normalizedModel = String(modelName ?? '')
    .trim()
    .toLowerCase();
  // OpenAI Priority pricing currently publishes tier multipliers for these
  // model families. Keep this as a compatibility layer until model prices can
  // be represented per tier, such as standard, priority, flex, and batch.
  if (isModelFamily(normalizedModel, 'gpt-5.6')) return 2;
  if (isModelFamily(normalizedModel, 'gpt-5.5')) return 2.5;
  if (isModelFamily(normalizedModel, 'gpt-5.4-mini')) return 2;
  if (isModelFamily(normalizedModel, 'gpt-5.4')) return 2;
  if (isModelFamily(normalizedModel, 'gpt-5.3-codex')) return 2;
  return 1;
}

export const compatibleCachedTokens = (
  cachedTokens: unknown,
  cacheTokens: unknown,
  cacheReadTokens: unknown,
  cacheCreationTokens: unknown
): number => {
  const cached = Math.max(
    Math.max(toFiniteNumber(cachedTokens), 0),
    Math.max(toFiniteNumber(cacheTokens), 0)
  );
  if (cached <= 0) return 0;
  const fineGrained =
    Math.max(toFiniteNumber(cacheReadTokens), 0) + Math.max(toFiniteNumber(cacheCreationTokens), 0);
  return Math.max(cached - fineGrained, 0);
};

export interface CacheInputContext {
  explicitMode?: unknown;
  executorType?: unknown;
  provider?: unknown;
  providerSnapshot?: unknown;
  authType?: unknown;
  resolvedModel?: unknown;
  requestedModel?: unknown;
  displayModel?: unknown;
}

const normalizeCacheIdentity = (value: unknown): string =>
  String(value ?? '')
    .trim()
    .toLowerCase();

const classifyExecutorCacheInputMode = (value: unknown): CacheInputMode | undefined => {
  const executor = normalizeCacheIdentity(value);
  if (!executor) return undefined;
  if (executor === 'devinexecutor') return 'read_included_creation_separate';
  if (executor.includes('claude')) return 'separate_from_input';
  if (
    [
      'openaicompat',
      'openai_compat',
      'openai-compat',
      'openai',
      'codex',
      'gemini',
      'aistudio',
      'ai_studio',
      'ai-studio',
      'antigravity',
      'xai',
      'kimi',
    ].some((marker) => executor.includes(marker))
  ) {
    return 'included_in_input';
  }
  return undefined;
};

const classifyProviderCacheInputMode = (value: unknown): CacheInputMode | undefined => {
  const provider = normalizeCacheIdentity(value);
  if (!provider) return undefined;
  if (provider === 'devin' || provider.startsWith('devin/')) {
    return 'read_included_creation_separate';
  }
  if (provider.includes('anthropic') || provider.includes('claude')) {
    return 'separate_from_input';
  }
  if (
    [
      'openai',
      'codex',
      'gemini',
      'vertex',
      'aistudio',
      'ai_studio',
      'ai-studio',
      'interaction',
      'antigravity',
      'xai',
      'kimi',
      'moonshot',
    ].some((marker) => provider.includes(marker))
  ) {
    return 'included_in_input';
  }
  return undefined;
};

const classifyModelCacheInputMode = (value: unknown): CacheInputMode | undefined => {
  const model = normalizeCacheIdentity(value);
  if (!model) return undefined;
  if (model === 'devin' || model.startsWith('devin/')) {
    return 'read_included_creation_separate';
  }
  if (model.includes('anthropic') || model.includes('claude')) {
    return 'separate_from_input';
  }
  if (
    [
      'gpt-',
      'openai',
      'codex',
      'gemini',
      'vertex',
      'aistudio',
      'antigravity',
      'grok',
      'xai',
      'kimi',
      'moonshot',
    ].some((marker) => model.includes(marker))
  ) {
    return 'included_in_input';
  }
  return undefined;
};

export const inferCacheInputMode = (
  context: CacheInputContext,
  cacheReadTokens: number,
  cacheCreationTokens: number
): CacheInputMode => {
  const strongMode = classifyStrongCacheInputMode(context);
  if (strongMode) return strongMode;
  for (const provider of [context.provider, context.providerSnapshot, context.authType]) {
    const providerMode = classifyProviderCacheInputMode(provider);
    if (providerMode) return providerMode;
  }
  for (const model of [context.resolvedModel, context.requestedModel, context.displayModel]) {
    const modelMode = classifyModelCacheInputMode(model);
    if (modelMode) return modelMode;
  }
  return cacheReadTokens > 0 || cacheCreationTokens > 0
    ? 'separate_from_input'
    : 'included_in_input';
};

const normalizeCacheInputMode = (value: unknown): CacheInputMode | undefined => {
  const mode = normalizeCacheIdentity(value);
  if (
    mode === 'included_in_input' ||
    mode === 'separate_from_input' ||
    mode === 'read_included_creation_separate'
  ) {
    return mode;
  }
  return undefined;
};

/** Mirrors Go `classifyStrongCacheInputMode`: explicit mode or executor classification only. */
const classifyStrongCacheInputMode = (context: CacheInputContext): CacheInputMode | undefined => {
  const explicitMode = normalizeCacheInputMode(context.explicitMode);
  if (explicitMode) return explicitMode;
  return classifyExecutorCacheInputMode(context.executorType);
};

const classifyCacheInputMode = (context: CacheInputContext): CacheInputMode | undefined => {
  const strongMode = classifyStrongCacheInputMode(context);
  if (strongMode) return strongMode;
  for (const provider of [context.provider, context.providerSnapshot, context.authType]) {
    const providerMode = classifyProviderCacheInputMode(provider);
    if (providerMode) return providerMode;
  }
  for (const model of [context.resolvedModel, context.requestedModel, context.displayModel]) {
    const modelMode = classifyModelCacheInputMode(model);
    if (modelMode) return modelMode;
  }
  return undefined;
};

const CANONICAL_TOKEN_ACCOUNTING_SCHEMA_VERSION = 2;
const MAX_CANONICAL_JSON_INTEGER = Number.MAX_SAFE_INTEGER;
const CANONICAL_TOKEN_ACCOUNTING_QUALITY_COMPLETE = 'complete';
const IMPORTED_CACHE_ACCOUNTING_FORMAT = 'cpamp_usage_export';

interface CanonicalTokenInputBreakdown {
  totalTokens: number;
  uncachedTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
}

interface CanonicalTokenOutputBreakdown {
  totalTokens: number;
  nonReasoningTokens: number;
  reasoningTokens: number;
}

interface CanonicalTokenBreakdown {
  totalTokens: number;
  input: CanonicalTokenInputBreakdown;
  output: CanonicalTokenOutputBreakdown;
}

/** Mirrors Go `canonicalJSONInt`: a JSON integer only, safe non-negative and within 2^53-1. */
const canonicalJSONInt = (record: Record<string, unknown>, key: string): number | undefined => {
  const value = record[key];
  if (typeof value !== 'number' || !Number.isSafeInteger(value)) return undefined;
  if (value < 0 || value > MAX_CANONICAL_JSON_INTEGER) return undefined;
  return Object.is(value, -0) ? 0 : value;
};

const parseCanonicalBreakdownRecord = (
  record: Record<string, unknown>
): CanonicalTokenBreakdown | undefined => {
  if (canonicalJSONInt(record, 'accounting_version') !== CANONICAL_TOKEN_ACCOUNTING_SCHEMA_VERSION) {
    return undefined;
  }
  const breakdownRecord = isRecord(record.token_breakdown) ? record.token_breakdown : null;
  if (!breakdownRecord) return undefined;
  if (
    canonicalJSONInt(breakdownRecord, 'schema_version') !==
    CANONICAL_TOKEN_ACCOUNTING_SCHEMA_VERSION
  ) {
    return undefined;
  }
  const quality = breakdownRecord.quality;
  if (typeof quality !== 'string' || quality.trim() !== CANONICAL_TOKEN_ACCOUNTING_QUALITY_COMPLETE) {
    return undefined;
  }
  const unclassified = canonicalJSONInt(breakdownRecord, 'unclassified_tokens');
  if (unclassified !== 0) return undefined;
  const total = canonicalJSONInt(breakdownRecord, 'total_tokens');
  if (total === undefined) return undefined;
  const inputRecord = isRecord(breakdownRecord.input) ? breakdownRecord.input : null;
  const outputRecord = isRecord(breakdownRecord.output) ? breakdownRecord.output : null;
  if (!inputRecord || !outputRecord) return undefined;

  const inputTotal = canonicalJSONInt(inputRecord, 'total_tokens');
  const uncached = canonicalJSONInt(inputRecord, 'uncached_tokens');
  const cacheRead = canonicalJSONInt(inputRecord, 'cache_read_tokens');
  const cacheWrite = canonicalJSONInt(inputRecord, 'cache_write_tokens');
  const outputTotal = canonicalJSONInt(outputRecord, 'total_tokens');
  const nonReasoning = canonicalJSONInt(outputRecord, 'non_reasoning_tokens');
  const reasoning = canonicalJSONInt(outputRecord, 'reasoning_tokens');
  if (
    inputTotal === undefined ||
    uncached === undefined ||
    cacheRead === undefined ||
    cacheWrite === undefined ||
    outputTotal === undefined ||
    nonReasoning === undefined ||
    reasoning === undefined
  ) {
    return undefined;
  }
  if (
    inputTotal !== uncached + cacheRead + cacheWrite ||
    outputTotal !== nonReasoning + reasoning ||
    total !== inputTotal + outputTotal
  ) {
    return undefined;
  }
  return {
    totalTokens: total,
    input: {
      totalTokens: inputTotal,
      uncachedTokens: uncached,
      cacheReadTokens: cacheRead,
      cacheWriteTokens: cacheWrite,
    },
    output: {
      totalTokens: outputTotal,
      nonReasoningTokens: nonReasoning,
      reasoningTokens: reasoning,
    },
  };
};

const canonicalTokenBreakdownFromRaw = (
  raw: unknown,
  depth = 0
): CanonicalTokenBreakdown | undefined => {
  if (depth > 1) return undefined;
  let record: Record<string, unknown> | null = null;
  if (isRecord(raw)) {
    record = raw;
  } else if (typeof raw === 'string' && raw.trim() !== '') {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (isRecord(parsed)) record = parsed;
    } catch {
      return undefined;
    }
  }
  if (!record) return undefined;
  const direct = parseCanonicalBreakdownRecord(record);
  if (direct) return direct;
  if (isRecord(record.detail)) {
    const detailBreakdown = parseCanonicalBreakdownRecord(record.detail);
    if (detailBreakdown) return detailBreakdown;
    const detailNestedRaw = record.detail.raw_json ?? record.detail.rawJson;
    if (typeof detailNestedRaw === 'string' && detailNestedRaw.trim() !== '') {
      const fromDetailNested = canonicalTokenBreakdownFromRaw(detailNestedRaw, depth + 1);
      if (fromDetailNested) return fromDetailNested;
    }
  }
  const nestedRaw = record.raw_json ?? record.rawJson;
  if (typeof nestedRaw === 'string' && nestedRaw.trim() !== '') {
    return canonicalTokenBreakdownFromRaw(nestedRaw, depth + 1);
  }
  return undefined;
};

interface CacheAccountingResult {
  mode: CacheInputMode;
  legacyRead: number;
  cacheReadTokens: number;
  cacheCreationTokens: number;
  totalInputTokens: number;
  uncachedInputTokens: number;
}

const normalizeCacheAccountingForMode = (
  mode: CacheInputMode,
  inputTokens: number,
  cachedTokens: unknown,
  cacheTokens: unknown,
  cacheReadTokens: number,
  cacheCreationTokens: number
): CacheAccountingResult => {
  const legacyRead = compatibleCachedTokens(
    cachedTokens,
    cacheTokens,
    cacheReadTokens,
    cacheCreationTokens
  );
  const read = legacyRead + cacheReadTokens;
  let totalInputTokens = inputTokens;
  let uncachedInputTokens = Math.max(inputTokens - read - cacheCreationTokens, 0);
  if (mode === 'separate_from_input') {
    totalInputTokens = inputTokens + read + cacheCreationTokens;
    uncachedInputTokens = inputTokens;
  } else if (mode === 'read_included_creation_separate') {
    totalInputTokens = inputTokens + cacheCreationTokens;
    uncachedInputTokens = Math.max(inputTokens - read, 0);
  }
  return {
    mode,
    legacyRead,
    cacheReadTokens,
    cacheCreationTokens,
    totalInputTokens,
    uncachedInputTokens,
  };
};

/** Mirrors Go `canonicalCacheAccounting`: reconcile raw tokens against a canonical v2 breakdown. */
const canonicalCacheAccounting = (
  breakdown: CanonicalTokenBreakdown,
  inputTokens: number,
  outputTokens: number,
  reasoningTokens: number,
  totalTokens: number,
  cachedTokens: unknown,
  cacheTokens: unknown,
  cacheReadTokens: number,
  cacheCreationTokens: number
): CacheAccountingResult | undefined => {
  const rawCached = toFiniteNumber(cachedTokens);
  const rawCache = toFiniteNumber(cacheTokens);
  if (
    inputTokens < 0 ||
    outputTokens < 0 ||
    reasoningTokens < 0 ||
    totalTokens < 0 ||
    rawCached < 0 ||
    rawCache < 0 ||
    cacheReadTokens < 0 ||
    cacheCreationTokens < 0
  ) {
    return undefined;
  }
  if (
    totalTokens !== breakdown.totalTokens ||
    reasoningTokens !== breakdown.output.reasoningTokens ||
    (outputTokens !== breakdown.output.totalTokens &&
      outputTokens !== breakdown.output.nonReasoningTokens)
  ) {
    return undefined;
  }
  if (
    cacheReadTokens !== breakdown.input.cacheReadTokens ||
    cacheCreationTokens !== breakdown.input.cacheWriteTokens
  ) {
    return undefined;
  }
  if (
    compatibleCachedTokens(cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens) !== 0
  ) {
    return undefined;
  }
  if (breakdown.input.cacheReadTokens === 0 && breakdown.input.cacheWriteTokens === 0) {
    return undefined;
  }

  let mode: CacheInputMode;
  if (inputTokens === breakdown.input.totalTokens) {
    mode = 'included_in_input';
  } else if (
    breakdown.input.cacheReadTokens > 0 &&
    breakdown.input.cacheWriteTokens > 0 &&
    inputTokens === breakdown.input.uncachedTokens + breakdown.input.cacheReadTokens
  ) {
    mode = 'read_included_creation_separate';
  } else if (inputTokens === breakdown.input.uncachedTokens) {
    mode = 'separate_from_input';
  } else {
    return undefined;
  }
  const accounting = normalizeCacheAccountingForMode(
    mode,
    inputTokens,
    cachedTokens,
    cacheTokens,
    cacheReadTokens,
    cacheCreationTokens
  );
  if (
    accounting.uncachedInputTokens !== breakdown.input.uncachedTokens ||
    accounting.totalInputTokens !== breakdown.input.totalTokens ||
    accounting.cacheReadTokens !== breakdown.input.cacheReadTokens ||
    accounting.cacheCreationTokens !== breakdown.input.cacheWriteTokens
  ) {
    return undefined;
  }
  return accounting;
};

const importedDerivedCacheInputModeFromRaw = (
  raw: unknown,
  depth = 0
): CacheInputMode | undefined => {
  if (depth > 1) return undefined;
  let record: Record<string, unknown> | null = null;
  if (isRecord(raw)) {
    record = raw;
  } else if (typeof raw === 'string' && raw.trim() !== '') {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (isRecord(parsed)) record = parsed;
    } catch {
      return undefined;
    }
  }
  if (!record) return undefined;
  const extractDirectImportedDerivedMode = (
    target: Record<string, unknown>
  ): CacheInputMode | undefined => {
    if (target.format !== IMPORTED_CACHE_ACCOUNTING_FORMAT) return undefined;
    return normalizeCacheInputMode(
      target.derived_cache_input_mode ?? target.derivedCacheInputMode
    );
  };
  const directMode = extractDirectImportedDerivedMode(record);
  if (directMode) return directMode;
  if (isRecord(record.detail)) {
    const detailMode = extractDirectImportedDerivedMode(record.detail);
    if (detailMode) return detailMode;
    const detailNestedRaw = record.detail.raw_json ?? record.detail.rawJson;
    if (typeof detailNestedRaw === 'string' && detailNestedRaw.trim() !== '') {
      const fromDetailNested = importedDerivedCacheInputModeFromRaw(detailNestedRaw, depth + 1);
      if (fromDetailNested) return fromDetailNested;
    }
  }
  const nestedRaw = record.raw_json ?? record.rawJson;
  if (typeof nestedRaw === 'string' && nestedRaw.trim() !== '') {
    return importedDerivedCacheInputModeFromRaw(nestedRaw, depth + 1);
  }
  return undefined;
};

const explicitCacheInputModeFromRaw = (raw: unknown, depth = 0): CacheInputMode | undefined => {
  if (depth > 1) return undefined;
  let record: Record<string, unknown> | null = null;
  if (isRecord(raw)) {
    record = raw;
  } else if (typeof raw === 'string' && raw.trim() !== '') {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (isRecord(parsed)) record = parsed;
    } catch {
      return undefined;
    }
  }
  if (!record) return undefined;
  const extractDirectMode = (target: Record<string, unknown>): CacheInputMode | undefined => {
    for (const parentKey of ['tokens', 'usage'] as const) {
      const nested = target[parentKey];
      if (isRecord(nested)) {
        const nestedMode = normalizeCacheInputMode(
          nested.cache_input_mode ?? nested.cacheInputMode
        );
        if (nestedMode) return nestedMode;
      }
    }
    return normalizeCacheInputMode(target.cache_input_mode ?? target.cacheInputMode);
  };
  const directMode = extractDirectMode(record);
  if (directMode) return directMode;
  if (isRecord(record.detail)) {
    const detailMode = extractDirectMode(record.detail);
    if (detailMode) return detailMode;
    const detailNestedRaw = record.detail.raw_json ?? record.detail.rawJson;
    if (typeof detailNestedRaw === 'string' && detailNestedRaw.trim() !== '') {
      const fromDetailNested = explicitCacheInputModeFromRaw(detailNestedRaw, depth + 1);
      if (fromDetailNested) return fromDetailNested;
    }
  }
  const nestedRaw = record.raw_json ?? record.rawJson;
  if (typeof nestedRaw === 'string' && nestedRaw.trim() !== '') {
    return explicitCacheInputModeFromRaw(nestedRaw, depth + 1);
  }
  return undefined;
};

export const normalizeCacheAccounting = (input: {
  context: CacheInputContext;
  inputTokens: unknown;
  cachedTokens: unknown;
  cacheTokens: unknown;
  cacheReadTokens: unknown;
  cacheCreationTokens: unknown;
  outputTokens?: unknown;
  reasoningTokens?: unknown;
  totalTokens?: unknown;
  raw?: unknown;
}): CacheAccountingResult => {
  const rawInput = Math.max(toFiniteNumber(input.inputTokens), 0);
  const rawRead = Math.max(toFiniteNumber(input.cacheReadTokens), 0);
  const creation = Math.max(toFiniteNumber(input.cacheCreationTokens), 0);
  const effectiveExplicitMode =
    normalizeCacheInputMode(input.context.explicitMode) ??
    explicitCacheInputModeFromRaw(input.raw);
  const effectiveContext: CacheInputContext =
    effectiveExplicitMode !== undefined && effectiveExplicitMode !== input.context.explicitMode
      ? { ...input.context, explicitMode: effectiveExplicitMode }
      : input.context;
  const mode = inferCacheInputMode(effectiveContext, rawRead, creation);
  const fallback = normalizeCacheAccountingForMode(
    mode,
    rawInput,
    input.cachedTokens,
    input.cacheTokens,
    rawRead,
    creation
  );

  // 1. Strong authority (explicit cache_input_mode or recognized executor type) wins
  // outright, matching Go `NormalizeCacheAccountingWithRawJSON`.
  if (classifyStrongCacheInputMode(effectiveContext)) {
    return fallback;
  }

  // 2. Canonical v2 token_breakdown corroboration overrides weak labels (provider/model).
  // Without an explicit total there is no raw evidence to correlate, matching Go.
  const breakdown = canonicalTokenBreakdownFromRaw(input.raw);
  if (breakdown) {
    const canonical = canonicalCacheAccounting(
      breakdown,
      toFiniteNumber(input.inputTokens),
      toFiniteNumber(input.outputTokens),
      toFiniteNumber(input.reasoningTokens),
      toFiniteNumber(input.totalTokens),
      input.cachedTokens,
      input.cacheTokens,
      toFiniteNumber(input.cacheReadTokens),
      toFiniteNumber(input.cacheCreationTokens)
    );
    if (canonical) return canonical;
  }

  // 3. A sanitized cpamp_usage_export carries its derived mode explicitly. Only use it
  // when no known identity classification exists, matching Go.
  if (!classifyCacheInputMode(effectiveContext)) {
    const derivedMode = importedDerivedCacheInputModeFromRaw(input.raw);
    if (derivedMode) {
      return normalizeCacheAccountingForMode(
        derivedMode,
        rawInput,
        input.cachedTokens,
        input.cacheTokens,
        rawRead,
        creation
      );
    }
  }

  return fallback;
};

export const isReasoningSeparateFromOutput = (context: CacheInputContext): boolean => {
  const normalizeText = (value: unknown): string =>
    typeof value === 'string' ? value.trim().toLowerCase() : '';
  for (const modelValue of [context.resolvedModel, context.requestedModel, context.displayModel]) {
    const model = normalizeText(modelValue);
    if (!model) continue;
    if (model.includes('gemini')) return true;
    if (
      model.includes('claude') ||
      model.includes('anthropic') ||
      model.includes('gpt-') ||
      model.includes('openai') ||
      model.includes('o1') ||
      model.includes('o3') ||
      model.includes('o4') ||
      model.includes('codex')
    ) {
      return false;
    }
  }
  for (const fieldValue of [
    context.executorType,
    context.provider,
    context.providerSnapshot,
    context.authType,
  ]) {
    const field = normalizeText(fieldValue);
    if (!field) continue;
    if (
      field.includes('gemini') ||
      field.includes('aistudio') ||
      field.includes('ai_studio') ||
      field.includes('ai-studio')
    ) {
      return true;
    }
  }
  return false;
};

export type CacheHitMetricsInput = {
  modelName?: string;
  inputTokens: unknown;
  cachedTokens: unknown;
  cacheReadTokens: unknown;
  cacheCreationTokens: unknown;
};

export const getCacheHitTotals = ({
  inputTokens,
  cachedTokens,
  cacheReadTokens,
}: CacheHitMetricsInput): { hitTokens: number; inputTokens: number } => {
  const input = Math.max(toFiniteNumber(inputTokens), 0);
  const cached = Math.max(toFiniteNumber(cachedTokens), 0);
  const cacheRead = Math.max(toFiniteNumber(cacheReadTokens), 0);
  return {
    hitTokens: cached + cacheRead,
    inputTokens: input,
  };
};

export const calculateCacheHitRate = (input: CacheHitMetricsInput): number => {
  const totals = getCacheHitTotals(input);
  return calculateCacheHitRateFromTotals(totals.hitTokens, totals.inputTokens);
};

export const calculateCacheHitRateFromTotals = (
  hitTokens: unknown,
  inputTokens: unknown
): number => {
  const normalizedInput = Math.max(toFiniteNumber(inputTokens), 0);
  if (normalizedInput <= 0) return 0;
  return Math.min(1, Math.max(toFiniteNumber(hitTokens), 0) / normalizedInput);
};

const getApisRecord = (usageData: unknown): Record<string, unknown> | null => {
  const usageRecord = isRecord(usageData) ? usageData : null;
  const apisRaw = usageRecord ? usageRecord.apis : null;
  return isRecord(apisRaw) ? apisRaw : null;
};

const fnv1a64Hex = (value: string): string => {
  const cached = keyFingerprintCache.get(value);
  if (cached) return cached;

  const FNV_OFFSET_BASIS = 0xcbf29ce484222325n;
  const FNV_PRIME = 0x100000001b3n;

  let hash = FNV_OFFSET_BASIS;
  for (let i = 0; i < value.length; i += 1) {
    hash ^= BigInt(value.charCodeAt(i));
    hash = (hash * FNV_PRIME) & 0xffffffffffffffffn;
  }

  const hex = hash.toString(16).padStart(16, '0');
  keyFingerprintCache.set(value, hex);
  return hex;
};

const looksLikeRawSecret = (text: string): boolean => {
  if (!text || /\s/.test(text)) return false;

  const lower = text.toLowerCase();
  if (lower.endsWith('.json')) return false;
  if (lower.startsWith('http://') || lower.startsWith('https://')) return false;
  if (/[\\/]/.test(text)) return false;
  if (KEY_LIKE_TOKEN_REGEX.test(text)) return true;
  if (text.length >= 32 && text.length <= 512) return true;
  if (text.length >= 16 && text.length < 32 && /^[A-Za-z0-9._=-]+$/.test(text)) {
    return /[A-Za-z]/.test(text) && /\d/.test(text);
  }
  return false;
};

const extractRawSecretFromText = (text: string): string | null => {
  if (!text) return null;
  if (looksLikeRawSecret(text)) return text;

  const keyLikeMatch = text.match(KEY_LIKE_TOKEN_REGEX);
  if (keyLikeMatch?.[0]) return keyLikeMatch[0];

  const queryMatch = text.match(
    /(?:[?&])(api[-_]?key|key|token|access_token|authorization)=([^&#\s]+)/i
  );
  const queryValue = queryMatch?.[2];
  if (queryValue && looksLikeRawSecret(queryValue)) return queryValue;

  const headerMatch = text.match(
    /(api[-_]?key|key|token|access[-_]?token|authorization)\s*[:=]\s*([A-Za-z0-9._=-]+)/i
  );
  const headerValue = headerMatch?.[2];
  if (headerValue && looksLikeRawSecret(headerValue)) return headerValue;

  const bearerMatch = text.match(/\bBearer\s+([A-Za-z0-9._=-]{6,})/i);
  const bearerValue = bearerMatch?.[1];
  return bearerValue && looksLikeRawSecret(bearerValue) ? bearerValue : null;
};

export function maskUsageSecretSource(secret: string): string {
  const trimmed = String(secret || '').trim();
  if (!trimmed) return '';

  if (trimmed.length <= 8) return '****';
  return `${trimmed.slice(0, 4)}...${trimmed.slice(-4)}`;
}

export function isOpaqueUsageSourceId(value: unknown): boolean {
  if (typeof value !== 'string') return false;
  const trimmed = value.trim();
  if (!trimmed) return false;
  if (CANONICAL_HASHED_SOURCE_REGEX.test(trimmed)) return true;
  if (FNV_KEY_SOURCE_REGEX.test(trimmed)) return true;
  if (
    trimmed.startsWith(USAGE_SOURCE_PREFIX_MASKED) &&
    trimmed.length > USAGE_SOURCE_PREFIX_MASKED.length
  ) {
    return true;
  }
  return false;
}

export function normalizeUsageSourceId(
  value: unknown,
  masker: (val: string) => string = maskApiKey
): string {
  const raw =
    typeof value === 'string' ? value : value === null || value === undefined ? '' : String(value);
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (CANONICAL_HASHED_SOURCE_REGEX.test(trimmed)) {
    return `${USAGE_SOURCE_PREFIX_HASH}${trimmed.slice(USAGE_SOURCE_PREFIX_HASH.length).toLowerCase()}`;
  }
  if (trimmed.startsWith(USAGE_SOURCE_PREFIX_KEY)) return trimmed;
  if (trimmed.startsWith(USAGE_SOURCE_PREFIX_MASKED)) {
    if (BACKEND_MASKED_SOURCE_REGEX.test(trimmed)) return trimmed;
    const maskedValue = trimmed.slice(USAGE_SOURCE_PREFIX_MASKED.length).trim();
    const extracted = extractRawSecretFromText(maskedValue) || extractRawSecretFromText(trimmed);
    return extracted ? `${USAGE_SOURCE_PREFIX_KEY}${fnv1a64Hex(extracted)}` : trimmed;
  }
  if (trimmed.startsWith(USAGE_SOURCE_PREFIX_TEXT)) {
    const textSource = trimmed.slice(USAGE_SOURCE_PREFIX_TEXT.length).trim();
    const extracted = extractRawSecretFromText(textSource);
    return extracted ? `${USAGE_SOURCE_PREFIX_KEY}${fnv1a64Hex(extracted)}` : trimmed;
  }

  const extracted = extractRawSecretFromText(trimmed);
  if (extracted) return `${USAGE_SOURCE_PREFIX_KEY}${fnv1a64Hex(extracted)}`;
  if (MASKED_TOKEN_HINT_REGEX.test(trimmed)) {
    return `${USAGE_SOURCE_PREFIX_MASKED}${masker(trimmed)}`;
  }
  return `${USAGE_SOURCE_PREFIX_TEXT}${trimmed}`;
}

export function buildCandidateUsageSourceIds(input: {
  apiKey?: string;
  prefix?: string;
}): string[] {
  const result: string[] = [];
  const prefix = input.prefix?.trim();
  if (prefix) result.push(`${USAGE_SOURCE_PREFIX_TEXT}${prefix}`);

  const apiKey = input.apiKey?.trim();
  if (apiKey) {
    result.push(normalizeUsageSourceId(apiKey));
    const hashed = sha256Hex(apiKey);
    if (hashed) {
      result.push(`${USAGE_SOURCE_PREFIX_HASH}${hashed.toLowerCase()}`);
    }
    result.push(`${USAGE_SOURCE_PREFIX_MASKED}${maskUsageSecretSource(apiKey)}`);
    result.push(`${USAGE_SOURCE_PREFIX_MASKED}${maskApiKey(apiKey)}`);
    result.push(`${USAGE_SOURCE_PREFIX_TEXT}${maskApiKey(apiKey)}`);
  }

  return Array.from(new Set(result.filter(Boolean)));
}

export function extractLatencyMs(detail: unknown): number | null {
  const record = isRecord(detail) ? detail : null;
  const rawValue = record?.latency_ms ?? record?.latencyMs;
  if (
    rawValue === null ||
    rawValue === undefined ||
    (typeof rawValue === 'string' && rawValue.trim() === '')
  ) {
    return null;
  }

  const parsed = Number(rawValue);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : null;
}

export function extractTTFTMs(detail: unknown): number | null {
  const record = isRecord(detail) ? detail : null;
  const rawValue =
    record?.ttft_ms ??
    record?.ttftMs ??
    record?.time_to_first_token_ms ??
    record?.timeToFirstTokenMs;
  if (
    rawValue === null ||
    rawValue === undefined ||
    (typeof rawValue === 'string' && rawValue.trim() === '')
  ) {
    return null;
  }

  const parsed = Number(rawValue);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : null;
}

const readTokens = (detail: Record<string, unknown>, modelName: string): UsageTokens => {
  const tokensRaw = isRecord(detail.tokens) ? detail.tokens : {};
  const cacheReadTokens = readFirstTokenNumber(tokensRaw, CACHE_READ_TOKEN_KEYS);
  const cacheCreationTokens = readFirstTokenNumber(tokensRaw, CACHE_CREATION_TOKEN_KEYS);
  const reasoningTokens = toFiniteNumber(tokensRaw.reasoning_tokens ?? tokensRaw.reasoningTokens);
  const explicitTotalTokens = toFiniteNumber(tokensRaw.total_tokens ?? tokensRaw.totalTokens);
  const context: CacheInputContext = {
    explicitMode: explicitCacheInputModeFromRaw(detail),
    executorType: detail.executor_type ?? detail.executorType,
    provider: detail.provider ?? detail.type ?? detail.auth_type ?? detail.authType,
    providerSnapshot: detail.auth_provider_snapshot ?? detail.authProviderSnapshot,
    authType: detail.auth_type ?? detail.authType,
    resolvedModel: detail.resolved_model ?? detail.resolvedModel,
    requestedModel: detail.requested_model ?? detail.requestedModel ?? detail.alias,
    displayModel: modelName,
  };
  const accounting = normalizeCacheAccounting({
    context,
    inputTokens: tokensRaw.input_tokens ?? tokensRaw.inputTokens,
    cachedTokens: tokensRaw.cached_tokens ?? tokensRaw.cachedTokens,
    cacheTokens: tokensRaw.cache_tokens ?? tokensRaw.cacheTokens,
    cacheReadTokens,
    cacheCreationTokens,
    outputTokens: tokensRaw.output_tokens ?? tokensRaw.outputTokens,
    reasoningTokens,
    totalTokens: tokensRaw.total_tokens ?? tokensRaw.totalTokens,
    raw: detail,
  });
  const inputTokens = accounting.totalInputTokens;
  const outputTokens = toFiniteNumber(tokensRaw.output_tokens ?? tokensRaw.outputTokens);
  const totalTokens =
    explicitTotalTokens > 0
      ? explicitTotalTokens
      : inputTokens + outputTokens + (isReasoningSeparateFromOutput(context) ? reasoningTokens : 0);
  return {
    input_tokens: inputTokens,
    output_tokens: outputTokens,
    reasoning_tokens: reasoningTokens,
    cached_tokens: accounting.legacyRead,
    cache_tokens: accounting.legacyRead,
    cache_read_tokens: cacheReadTokens,
    cache_creation_tokens: cacheCreationTokens,
    total_tokens: totalTokens,
  };
};

const normalizeSourceWithCache = (sourceCache: Map<string, string>, value: unknown): string => {
  const raw =
    typeof value === 'string' ? value : value === null || value === undefined ? '' : String(value);
  const trimmed = raw.trim();
  if (!trimmed) return '';

  const cached = sourceCache.get(trimmed);
  if (cached !== undefined) return cached;

  const normalized = normalizeUsageSourceId(trimmed);
  sourceCache.set(trimmed, normalized);
  return normalized;
};

export function collectUsageDetails(usageData: unknown): UsageDetail[] {
  const cacheKey = isRecord(usageData) ? (usageData as object) : null;
  if (cacheKey) {
    const cached = usageDetailsCache.get(cacheKey);
    if (cached) return cached;
  }

  const apis = getApisRecord(usageData);
  if (!apis) return [];

  const details: UsageDetail[] = [];
  const sourceCache = new Map<string, string>();

  Object.values(apis).forEach((apiEntry) => {
    if (!isRecord(apiEntry)) return;
    const models = isRecord(apiEntry.models) ? apiEntry.models : null;
    if (!models) return;

    Object.entries(models).forEach(([modelName, modelEntry]) => {
      if (!isRecord(modelEntry)) return;
      const modelDetails = Array.isArray(modelEntry.details) ? modelEntry.details : [];

      modelDetails.forEach((detailRaw) => {
        if (!isRecord(detailRaw) || typeof detailRaw.timestamp !== 'string') return;
        const timestamp = detailRaw.timestamp;
        const timestampMs = parseTimestampMs(timestamp);
        const latencyMs = extractLatencyMs(detailRaw);
        const ttftMs = extractTTFTMs(detailRaw);
        const failRaw = isRecord(detailRaw.fail) ? detailRaw.fail : {};
        const requestedModel =
          readDetailString(
            detailRaw.requested_model ?? detailRaw.requestedModel ?? detailRaw.alias
          ) || modelName;
        const analyticsModel = normalizeAnalyticsModel(requestedModel);
        details.push({
          timestamp,
          source: normalizeSourceWithCache(sourceCache, detailRaw.source),
          auth_index: (detailRaw.auth_index ??
            detailRaw.authIndex ??
            detailRaw.AuthIndex ??
            null) as UsageDetail['auth_index'],
          api_key_hash: readDetailString(detailRaw.api_key_hash ?? detailRaw.apiKeyHash),
          account_snapshot: readDetailString(
            detailRaw.account_snapshot ?? detailRaw.accountSnapshot
          ),
          auth_label_snapshot: readDetailString(
            detailRaw.auth_label_snapshot ?? detailRaw.authLabelSnapshot
          ),
          auth_file_snapshot: readDetailString(
            detailRaw.auth_file_snapshot ?? detailRaw.authFileSnapshot
          ),
          auth_provider_snapshot: readDetailString(
            detailRaw.auth_provider_snapshot ?? detailRaw.authProviderSnapshot
          ),
          auth_account_id_snapshot: readDetailString(
            detailRaw.auth_account_id_snapshot ?? detailRaw.authAccountIdSnapshot
          ),
          auth_project_id_snapshot: readDetailString(
            detailRaw.auth_project_id_snapshot ?? detailRaw.authProjectIdSnapshot
          ),
          auth_snapshot_at_ms: toPositiveNumber(
            detailRaw.auth_snapshot_at_ms ?? detailRaw.authSnapshotAtMs
          ),
          auth_type: readDetailString(detailRaw.auth_type ?? detailRaw.authType),
          reasoning_effort: readDetailString(
            detailRaw.reasoning_effort ?? detailRaw.reasoningEffort
          ),
          service_tier: readDetailString(detailRaw.service_tier ?? detailRaw.serviceTier),
          executor_type: readDetailString(detailRaw.executor_type ?? detailRaw.executorType),
          provider: readDetailString(
            detailRaw.provider ?? detailRaw.type ?? detailRaw.auth_type ?? detailRaw.authType
          ),
          analytics_model: analyticsModel,
          requested_model: requestedModel,
          resolved_model: readDetailString(detailRaw.resolved_model ?? detailRaw.resolvedModel),
          latency_ms: latencyMs ?? undefined,
          ttft_ms: ttftMs ?? undefined,
          request_service_tier: readDetailString(
            detailRaw.request_service_tier ?? detailRaw.requestServiceTier
          ),
          response_service_tier: readDetailString(
            detailRaw.response_service_tier ?? detailRaw.responseServiceTier
          ),
          cache_input_mode: readDetailString(
            detailRaw.cache_input_mode ?? detailRaw.cacheInputMode
          ),
          tokens: readTokens(detailRaw, modelName),
          failed: detailRaw.failed === true,
          fail_status_code:
            toOptionalNumber(
              detailRaw.fail_status_code ??
                detailRaw.failStatusCode ??
                failRaw.status_code ??
                failRaw.statusCode
            ) ?? null,
          fail_summary: readDetailString(detailRaw.fail_summary ?? detailRaw.failSummary),
          client_category: readDetailString(
            detailRaw.client_category ?? detailRaw.clientCategory
          ),
          fail_code: readDetailString(detailRaw.fail_code ?? detailRaw.failCode),
          response_metadata: readResponseHeaderMetadata(
            detailRaw.response_metadata ?? detailRaw.responseMetadata
          ),
          header_quota_recover_at_ms:
            toOptionalNumber(
              detailRaw.header_quota_recover_at_ms ?? detailRaw.headerQuotaRecoverAtMs
            ) ?? null,
          header_quota_used_percent:
            toOptionalNumber(
              detailRaw.header_quota_used_percent ?? detailRaw.headerQuotaUsedPercent
            ) ?? null,
          header_quota_plan_type: readDetailString(
            detailRaw.header_quota_plan_type ?? detailRaw.headerQuotaPlanType
          ),
          header_error_kind: readDetailString(
            detailRaw.header_error_kind ?? detailRaw.headerErrorKind
          ),
          header_error_code: readDetailString(
            detailRaw.header_error_code ?? detailRaw.headerErrorCode
          ),
          header_trace_id: readDetailString(detailRaw.header_trace_id ?? detailRaw.headerTraceId),
          fail_body: readDetailString(detailRaw.fail_body ?? detailRaw.failBody ?? failRaw.body),
          __modelName: analyticsModel,
          __requestedModel: requestedModel,
          __resolvedModel: readDetailString(detailRaw.resolved_model ?? detailRaw.resolvedModel),
          __timestampMs: Number.isNaN(timestampMs) ? 0 : timestampMs,
        });
      });
    });
  });

  if (cacheKey) usageDetailsCache.set(cacheKey, details);
  return details;
}

export function collectUsageDetailsWithEndpoint(usageData: unknown): UsageDetailWithEndpoint[] {
  const cacheKey = isRecord(usageData) ? (usageData as object) : null;
  if (cacheKey) {
    const cached = usageDetailsWithEndpointCache.get(cacheKey);
    if (cached) return cached;
  }

  const apis = getApisRecord(usageData);
  if (!apis) return [];

  const details: UsageDetailWithEndpoint[] = [];
  const sourceCache = new Map<string, string>();

  Object.entries(apis).forEach(([endpoint, apiEntry]) => {
    if (!isRecord(apiEntry)) return;
    const models = isRecord(apiEntry.models) ? apiEntry.models : null;
    if (!models) return;

    const endpointMatch = endpoint.match(USAGE_ENDPOINT_METHOD_REGEX);
    const endpointMethod = endpointMatch?.[1]?.toUpperCase();
    const endpointPath = endpointMatch?.[2];

    Object.entries(models).forEach(([modelName, modelEntry]) => {
      if (!isRecord(modelEntry)) return;
      const modelDetails = Array.isArray(modelEntry.details) ? modelEntry.details : [];

      modelDetails.forEach((detailRaw) => {
        if (!isRecord(detailRaw) || typeof detailRaw.timestamp !== 'string') return;
        const timestamp = detailRaw.timestamp;
        const timestampMs = parseTimestampMs(timestamp);
        const latencyMs = extractLatencyMs(detailRaw);
        const ttftMs = extractTTFTMs(detailRaw);
        const failRaw = isRecord(detailRaw.fail) ? detailRaw.fail : {};
        const requestedModel =
          readDetailString(
            detailRaw.requested_model ?? detailRaw.requestedModel ?? detailRaw.alias
          ) || modelName;
        const analyticsModel = normalizeAnalyticsModel(requestedModel);
        details.push({
          timestamp,
          source: normalizeSourceWithCache(sourceCache, detailRaw.source),
          auth_index: (detailRaw.auth_index ??
            detailRaw.authIndex ??
            detailRaw.AuthIndex ??
            null) as UsageDetail['auth_index'],
          api_key_hash: readDetailString(detailRaw.api_key_hash ?? detailRaw.apiKeyHash),
          account_snapshot: readDetailString(
            detailRaw.account_snapshot ?? detailRaw.accountSnapshot
          ),
          auth_label_snapshot: readDetailString(
            detailRaw.auth_label_snapshot ?? detailRaw.authLabelSnapshot
          ),
          auth_file_snapshot: readDetailString(
            detailRaw.auth_file_snapshot ?? detailRaw.authFileSnapshot
          ),
          auth_provider_snapshot: readDetailString(
            detailRaw.auth_provider_snapshot ?? detailRaw.authProviderSnapshot
          ),
          auth_account_id_snapshot: readDetailString(
            detailRaw.auth_account_id_snapshot ?? detailRaw.authAccountIdSnapshot
          ),
          auth_project_id_snapshot: readDetailString(
            detailRaw.auth_project_id_snapshot ?? detailRaw.authProjectIdSnapshot
          ),
          auth_snapshot_at_ms: toPositiveNumber(
            detailRaw.auth_snapshot_at_ms ?? detailRaw.authSnapshotAtMs
          ),
          auth_type: readDetailString(detailRaw.auth_type ?? detailRaw.authType),
          reasoning_effort: readDetailString(
            detailRaw.reasoning_effort ?? detailRaw.reasoningEffort
          ),
          service_tier: readDetailString(detailRaw.service_tier ?? detailRaw.serviceTier),
          executor_type: readDetailString(detailRaw.executor_type ?? detailRaw.executorType),
          provider: readDetailString(
            detailRaw.provider ?? detailRaw.type ?? detailRaw.auth_type ?? detailRaw.authType
          ),
          analytics_model: analyticsModel,
          requested_model: requestedModel,
          resolved_model: readDetailString(detailRaw.resolved_model ?? detailRaw.resolvedModel),
          request_service_tier: readDetailString(
            detailRaw.request_service_tier ?? detailRaw.requestServiceTier
          ),
          response_service_tier: readDetailString(
            detailRaw.response_service_tier ?? detailRaw.responseServiceTier
          ),
          cache_input_mode: readDetailString(
            detailRaw.cache_input_mode ?? detailRaw.cacheInputMode
          ),
          latency_ms: latencyMs ?? undefined,
          ttft_ms: ttftMs ?? undefined,
          tokens: readTokens(detailRaw, modelName),
          failed: detailRaw.failed === true,
          fail_status_code:
            toOptionalNumber(
              detailRaw.fail_status_code ??
                detailRaw.failStatusCode ??
                failRaw.status_code ??
                failRaw.statusCode
            ) ?? null,
          fail_summary: readDetailString(detailRaw.fail_summary ?? detailRaw.failSummary),
          client_category: readDetailString(
            detailRaw.client_category ?? detailRaw.clientCategory
          ),
          fail_code: readDetailString(detailRaw.fail_code ?? detailRaw.failCode),
          response_metadata: readResponseHeaderMetadata(
            detailRaw.response_metadata ?? detailRaw.responseMetadata
          ),
          header_quota_recover_at_ms:
            toOptionalNumber(
              detailRaw.header_quota_recover_at_ms ?? detailRaw.headerQuotaRecoverAtMs
            ) ?? null,
          header_quota_used_percent:
            toOptionalNumber(
              detailRaw.header_quota_used_percent ?? detailRaw.headerQuotaUsedPercent
            ) ?? null,
          header_quota_plan_type: readDetailString(
            detailRaw.header_quota_plan_type ?? detailRaw.headerQuotaPlanType
          ),
          header_error_kind: readDetailString(
            detailRaw.header_error_kind ?? detailRaw.headerErrorKind
          ),
          header_error_code: readDetailString(
            detailRaw.header_error_code ?? detailRaw.headerErrorCode
          ),
          header_trace_id: readDetailString(detailRaw.header_trace_id ?? detailRaw.headerTraceId),
          fail_body: readDetailString(detailRaw.fail_body ?? detailRaw.failBody ?? failRaw.body),
          response_model: readDetailString(detailRaw.response_model ?? detailRaw.responseModel),
          session_id: readDetailString(detailRaw.session_id ?? detailRaw.sessionId),
          parent_session_id: readDetailString(detailRaw.parent_session_id ?? detailRaw.parentSessionId),
          access_token_sha256: readDetailString(detailRaw.access_token_sha256 ?? detailRaw.accessTokenSHA256 ?? detailRaw.accessTokenSha256),
          generate: typeof detailRaw.generate === 'boolean' ? detailRaw.generate : undefined,
          stream: typeof detailRaw.stream === 'boolean' ? detailRaw.stream : undefined,
          __modelName: analyticsModel,
          __requestedModel: requestedModel,
          __resolvedModel: readDetailString(detailRaw.resolved_model ?? detailRaw.resolvedModel),
          __responseModel: readDetailString(detailRaw.response_model ?? detailRaw.responseModel),
          __endpoint: endpoint,
          __endpointMethod: endpointMethod,
          __endpointPath: endpointPath,
          __timestampMs: Number.isNaN(timestampMs) ? 0 : timestampMs,
        });
      });
    });
  });

  if (cacheKey) usageDetailsWithEndpointCache.set(cacheKey, details);
  return details;
}

export function extractTotalTokens(detail: unknown): number {
  const record = isRecord(detail) ? detail : null;
  const tokens = record && isRecord(record.tokens) ? record.tokens : {};
  const explicitTotal = toFiniteNumber(tokens.total_tokens ?? tokens.totalTokens);
  if (explicitTotal > 0) return explicitTotal;

  const cacheReadTokens = Math.max(readFirstTokenNumber(tokens, CACHE_READ_TOKEN_KEYS), 0);
  const cacheCreationTokens = Math.max(readFirstTokenNumber(tokens, CACHE_CREATION_TOKEN_KEYS), 0);
  const outputTokens = Math.max(toFiniteNumber(tokens.output_tokens ?? tokens.outputTokens), 0);
  const reasoningTokens = Math.max(
    toFiniteNumber(tokens.reasoning_tokens ?? tokens.reasoningTokens),
    0
  );
  const context: CacheInputContext = {
    explicitMode: explicitCacheInputModeFromRaw(record),
    executorType: record?.executor_type ?? record?.executorType,
    provider: record?.provider ?? record?.type ?? record?.auth_type ?? record?.authType,
    providerSnapshot: record?.auth_provider_snapshot ?? record?.authProviderSnapshot,
    authType: record?.auth_type ?? record?.authType,
    resolvedModel: record?.resolved_model ?? record?.resolvedModel ?? record?.__resolvedModel,
    requestedModel:
      record?.requested_model ??
      record?.requestedModel ??
      record?.__requestedModel ??
      record?.alias,
    displayModel: record?.__modelName ?? record?.model,
  };
  const accounting = normalizeCacheAccounting({
    context,
    inputTokens: tokens.input_tokens ?? tokens.inputTokens,
    cachedTokens: tokens.cached_tokens ?? tokens.cachedTokens,
    cacheTokens: tokens.cache_tokens ?? tokens.cacheTokens,
    cacheReadTokens,
    cacheCreationTokens,
    outputTokens,
    reasoningTokens,
    totalTokens: tokens.total_tokens ?? tokens.totalTokens,
    raw: record,
  });

  return (
    accounting.totalInputTokens +
    outputTokens +
    (isReasoningSeparateFromOutput(context) ? reasoningTokens : 0)
  );
}

export type CostPricingStatus =
  | 'complete'
  | 'configured_zero'
  | 'estimated_fallback'
  | 'partial'
  | 'unpriced';

export type CostFallbackReason =
  | 'cache_read_legacy_cache_fallback'
  | 'cache_read_prompt_ratio_fallback'
  | 'cache_creation_prompt_fallback'
  | 'gpt56_official_fallback'
  | 'gpt56_cache_read_prompt_ratio_fallback'
  | 'gpt56_cache_creation_prompt_ratio_fallback';

export type CostMissingComponent =
  | 'model'
  | 'prompt'
  | 'completion'
  | 'cache'
  | 'cache_read'
  | 'cache_creation';

export interface CostEvaluation {
  cost: number;
  matched: boolean;
  complete: boolean;
  status: CostPricingStatus;
  fallbackReasons: CostFallbackReason[];
  missingComponents: CostMissingComponent[];
}

export type CostCalculationDetail = Pick<
  UsageDetail,
  | 'tokens'
  | '__modelName'
  | '__requestedModel'
  | '__resolvedModel'
  | 'service_tier'
  | 'serviceTier'
  | 'request_service_tier'
  | 'requestServiceTier'
  | 'response_service_tier'
  | 'responseServiceTier'
  | 'executor_type'
  | 'executorType'
  | 'provider'
  | 'auth_provider_snapshot'
  | 'authProviderSnapshot'
  | 'auth_type'
  | 'authType'
>;

const FALLBACK_MASK_CACHE_READ_LEGACY = 1 << 0;
const FALLBACK_MASK_CACHE_READ_PROMPT_RATIO = 1 << 1;
const FALLBACK_MASK_CACHE_CREATION_PROMPT = 1 << 2;
const FALLBACK_MASK_GPT56_OFFICIAL = 1 << 3;
const FALLBACK_MASK_GPT56_CACHE_READ_RATIO = 1 << 4;
const FALLBACK_MASK_GPT56_CACHE_CREATION_RATIO = 1 << 5;

const MISSING_MASK_PROMPT = 1 << 0;
const MISSING_MASK_COMPLETION = 1 << 1;
const MISSING_MASK_CACHE = 1 << 2;
const MISSING_MASK_CACHE_READ = 1 << 3;
const MISSING_MASK_CACHE_CREATION = 1 << 4;

function decodeCostFallbackReasons(mask: number): CostFallbackReason[] {
  if (mask === 0) return [];
  const reasons: CostFallbackReason[] = [];
  if (mask & FALLBACK_MASK_CACHE_READ_LEGACY) reasons.push('cache_read_legacy_cache_fallback');
  if (mask & FALLBACK_MASK_CACHE_READ_PROMPT_RATIO) {
    reasons.push('cache_read_prompt_ratio_fallback');
  }
  if (mask & FALLBACK_MASK_CACHE_CREATION_PROMPT) reasons.push('cache_creation_prompt_fallback');
  if (mask & FALLBACK_MASK_GPT56_OFFICIAL) reasons.push('gpt56_official_fallback');
  if (mask & FALLBACK_MASK_GPT56_CACHE_READ_RATIO) {
    reasons.push('gpt56_cache_read_prompt_ratio_fallback');
  }
  if (mask & FALLBACK_MASK_GPT56_CACHE_CREATION_RATIO) {
    reasons.push('gpt56_cache_creation_prompt_ratio_fallback');
  }
  return reasons;
}

function decodeCostMissingComponents(mask: number): CostMissingComponent[] {
  if (mask === 0) return [];
  const missing: CostMissingComponent[] = [];
  if (mask & MISSING_MASK_PROMPT) missing.push('prompt');
  if (mask & MISSING_MASK_COMPLETION) missing.push('completion');
  if (mask & MISSING_MASK_CACHE) missing.push('cache');
  if (mask & MISSING_MASK_CACHE_READ) missing.push('cache_read');
  if (mask & MISSING_MASK_CACHE_CREATION) missing.push('cache_creation');
  return missing;
}

export function evaluateCost(
  detail: CostCalculationDetail,
  modelPrices: Record<string, ModelPrice>
): CostEvaluation {
  const resolvedModel = (detail.__resolvedModel || '').trim();
  const analyticsModel = (detail.__modelName || '').trim();
  const requestedModel = (detail.__requestedModel || analyticsModel).trim();
  const resolvedPrice = lookupModelPrice(modelPrices, resolvedModel);
  const analyticsPrice = lookupModelPrice(modelPrices, analyticsModel);
  const requestedPrice = lookupModelPrice(modelPrices, requestedModel);
  const behaviorModel = resolvedModel || analyticsModel || requestedModel;
  const officialCandidatePrice =
    getOfficialGpt56Price(resolvedModel) ||
    getOfficialGpt56Price(analyticsModel) ||
    getOfficialGpt56Price(requestedModel);
  const configuredPrice = resolvedPrice || analyticsPrice || requestedPrice;
  const usedOfficialFallback = !configuredPrice && Boolean(officialCandidatePrice);
  const basePrice = configuredPrice ?? officialCandidatePrice;
  if (!basePrice) {
    return {
      cost: 0,
      matched: false,
      complete: false,
      status: 'unpriced',
      fallbackReasons: [],
      missingComponents: ['model'],
    };
  }

  const identity = [
    detail.executor_type,
    detail.executorType,
    detail.provider,
    detail.auth_provider_snapshot,
    detail.authProviderSnapshot,
    detail.auth_type,
    detail.authType,
  ]
    .filter(Boolean)
    .join(' ')
    .toLowerCase();
  const serviceTier = identity.includes('codex')
    ? detail.request_service_tier ||
      detail.requestServiceTier ||
      detail.service_tier ||
      detail.serviceTier ||
      detail.response_service_tier ||
      detail.responseServiceTier
    : detail.response_service_tier ||
      detail.responseServiceTier ||
      detail.service_tier ||
      detail.serviceTier ||
      detail.request_service_tier ||
      detail.requestServiceTier;

  const inputTokens = Math.max(toFiniteNumber(detail.tokens.input_tokens), 0);
  const completionTokens = Math.max(toFiniteNumber(detail.tokens.output_tokens), 0);
  const reasoningTokens = Math.max(toFiniteNumber(detail.tokens.reasoning_tokens), 0);
  // Match Go pricing.CostForModel* (`isGeminiModel(behaviorModel)`): aggregate
  // rollups key on billing/display model without schema changes for auth_type,
  // so billing separate reasoning strictly on behaviorModel keeps Web event rows
  // and Go aggregations/rollups/reconcile identical for custom aliases.
  const billableReasoningTokens = isGeminiModelSlug(behaviorModel) ? reasoningTokens : 0;
  const cachedTokens = Math.max(
    Math.max(toFiniteNumber(detail.tokens.cached_tokens), 0),
    Math.max(toFiniteNumber(detail.tokens.cache_tokens), 0)
  );
  const cacheReadTokens = Math.max(toFiniteNumber(detail.tokens.cache_read_tokens), 0);
  const cacheCreationTokens = Math.max(toFiniteNumber(detail.tokens.cache_creation_tokens), 0);
  const hasContextPricing = Boolean(basePrice.contextTiers?.length);
  const contextTier = selectContextTierPrice(basePrice, inputTokens);
  const longContext =
    !hasContextPricing && supportsLongContextPremium(behaviorModel) && inputTokens > 272_000;
  const normalizedServiceTier = String(serviceTier ?? '')
    .trim()
    .toLowerCase();
  const longContextOverridesServiceTier =
    longContext && (normalizedServiceTier === 'priority' || normalizedServiceTier === 'fast');
  const serviceTierPrice =
    !contextTier && !longContextOverridesServiceTier
      ? selectServiceTierPrice(basePrice, serviceTier)
      : undefined;
  const price: EffectiveModelPrice = contextTier
    ? applyContextTierPrice(basePrice, contextTier)
    : serviceTierPrice
      ? applyServiceTierPrice(basePrice, serviceTierPrice)
      : basePrice;

  const gpt56 = isGpt56Model(behaviorModel);
  const officialBehaviorFallback = getOfficialGpt56Price(behaviorModel);

  let promptPrice = 0;
  let hasPrompt = false;
  let promptFallback = 0;
  if (isConfiguredPriceValue(price.prompt, price.promptConfigured)) {
    promptPrice = Number(price.prompt) || 0;
    hasPrompt = true;
    if (usedOfficialFallback) {
      promptFallback = FALLBACK_MASK_GPT56_OFFICIAL;
    }
  } else if (gpt56 && officialBehaviorFallback) {
    promptPrice = officialBehaviorFallback.prompt;
    hasPrompt = true;
    promptFallback = FALLBACK_MASK_GPT56_OFFICIAL;
  }

  let completionPrice = 0;
  let hasCompletion = false;
  let completionFallback = 0;
  if (isConfiguredPriceValue(price.completion, price.completionConfigured)) {
    completionPrice = Number(price.completion) || 0;
    hasCompletion = true;
    if (usedOfficialFallback) {
      completionFallback = FALLBACK_MASK_GPT56_OFFICIAL;
    }
  } else if (gpt56 && officialBehaviorFallback) {
    completionPrice = officialBehaviorFallback.completion;
    hasCompletion = true;
    completionFallback = FALLBACK_MASK_GPT56_OFFICIAL;
  }

  let cachePrice = 0;
  let hasCache = false;
  let cacheFallback = 0;
  if (isConfiguredPriceValue(price.cache, price.tierCacheConfigured)) {
    cachePrice = Number(price.cache) || 0;
    hasCache = true;
    if (usedOfficialFallback) {
      cacheFallback = FALLBACK_MASK_GPT56_OFFICIAL;
    }
  } else if (usedOfficialFallback && officialBehaviorFallback) {
    cachePrice = officialBehaviorFallback.cache;
    hasCache = true;
    cacheFallback = FALLBACK_MASK_GPT56_OFFICIAL;
  }

  let cacheReadPrice = 0;
  let hasCacheRead = false;
  let cacheReadFallback = 0;
  if (isConfiguredPriceValue(price.cacheRead, price.cacheReadConfigured)) {
    cacheReadPrice = price.cacheRead === undefined ? 0 : Number(price.cacheRead);
    hasCacheRead = true;
    if (usedOfficialFallback) {
      cacheReadFallback = FALLBACK_MASK_GPT56_OFFICIAL;
    }
  } else if (gpt56 && officialBehaviorFallback) {
    if (hasPrompt) {
      cacheReadPrice = promptPrice * 0.1;
      hasCacheRead = true;
      cacheReadFallback = FALLBACK_MASK_GPT56_CACHE_READ_RATIO | promptFallback;
    }
  } else if (hasCache) {
    cacheReadPrice = cachePrice;
    hasCacheRead = true;
    cacheReadFallback = FALLBACK_MASK_CACHE_READ_LEGACY | cacheFallback;
  } else if (hasPrompt) {
    cacheReadPrice = promptPrice * 0.1;
    hasCacheRead = true;
    cacheReadFallback = FALLBACK_MASK_CACHE_READ_PROMPT_RATIO | promptFallback;
  }

  let cacheCreationPrice = 0;
  let hasCacheCreation = false;
  let cacheCreationFallback = 0;
  if (isConfiguredPriceValue(price.cacheCreation, price.cacheCreationConfigured)) {
    cacheCreationPrice = price.cacheCreation === undefined ? 0 : Number(price.cacheCreation);
    hasCacheCreation = true;
    if (usedOfficialFallback) {
      cacheCreationFallback = FALLBACK_MASK_GPT56_OFFICIAL;
    }
  } else if (gpt56 && officialBehaviorFallback) {
    if (hasPrompt) {
      cacheCreationPrice = promptPrice * 1.25;
      hasCacheCreation = true;
      cacheCreationFallback = FALLBACK_MASK_GPT56_CACHE_CREATION_RATIO | promptFallback;
    }
  } else if (hasPrompt) {
    cacheCreationPrice = promptPrice;
    hasCacheCreation = true;
    cacheCreationFallback = FALLBACK_MASK_CACHE_CREATION_PROMPT | promptFallback;
  }

  const readTokens = cachedTokens + cacheReadTokens;
  const promptTokens = Math.max(inputTokens - readTokens - cacheCreationTokens, 0);
  const billableOutputTokens = completionTokens + billableReasoningTokens;
  const inputMultiplier = longContext ? 2 : 1;
  const outputMultiplier = longContext ? 1.5 : 1;
  const multiplier =
    longContextOverridesServiceTier || contextTier || serviceTierPrice
      ? 1
      : getServiceTierMultiplier(behaviorModel, serviceTier);

  let consumed = 0;
  let covered = 0;
  let fallbackMask = 0;
  let missingMask = 0;
  let rawCost = 0;

  if (promptTokens > 0) {
    consumed++;
    if (hasPrompt) {
      covered++;
      rawCost += (promptTokens / TOKENS_PER_PRICE_UNIT) * promptPrice * inputMultiplier;
      fallbackMask |= promptFallback;
    } else {
      missingMask |= MISSING_MASK_PROMPT;
    }
  }
  if (cachedTokens > 0) {
    consumed++;
    if (hasCache) {
      covered++;
      rawCost += (cachedTokens / TOKENS_PER_PRICE_UNIT) * cachePrice * inputMultiplier;
      fallbackMask |= cacheFallback;
    } else {
      missingMask |= MISSING_MASK_CACHE;
    }
  }
  if (cacheReadTokens > 0) {
    consumed++;
    if (hasCacheRead) {
      covered++;
      rawCost += (cacheReadTokens / TOKENS_PER_PRICE_UNIT) * cacheReadPrice * inputMultiplier;
      fallbackMask |= cacheReadFallback;
    } else {
      missingMask |= MISSING_MASK_CACHE_READ;
    }
  }
  if (cacheCreationTokens > 0) {
    consumed++;
    if (hasCacheCreation) {
      covered++;
      rawCost +=
        (cacheCreationTokens / TOKENS_PER_PRICE_UNIT) * cacheCreationPrice * inputMultiplier;
      fallbackMask |= cacheCreationFallback;
    } else {
      missingMask |= MISSING_MASK_CACHE_CREATION;
    }
  }
  if (billableOutputTokens > 0) {
    consumed++;
    if (hasCompletion) {
      covered++;
      rawCost +=
        (billableOutputTokens / TOKENS_PER_PRICE_UNIT) * completionPrice * outputMultiplier;
      fallbackMask |= completionFallback;
    } else {
      missingMask |= MISSING_MASK_COMPLETION;
    }
  }

  const total = rawCost * multiplier;
  const fallbackReasons = decodeCostFallbackReasons(fallbackMask);
  const missingComponents = decodeCostMissingComponents(missingMask);
  if (!Number.isFinite(total) || total < 0) {
    return {
      cost: 0,
      matched: true,
      complete: false,
      status: 'unpriced',
      fallbackReasons,
      missingComponents,
    };
  }
  const cost = total > 0 ? total : 0;

  if (consumed === 0) {
    const anyRate = hasPrompt || hasCompletion || hasCache || hasCacheRead || hasCacheCreation;
    return {
      cost: 0,
      matched: true,
      complete: anyRate,
      status: anyRate ? 'complete' : 'unpriced',
      fallbackReasons,
      missingComponents,
    };
  }
  if (covered === 0) {
    return {
      cost: 0,
      matched: true,
      complete: false,
      status: 'unpriced',
      fallbackReasons,
      missingComponents,
    };
  }
  if (covered < consumed) {
    return {
      cost,
      matched: true,
      complete: false,
      status: 'partial',
      fallbackReasons,
      missingComponents,
    };
  }
  const status: CostPricingStatus =
    fallbackMask !== 0 ? 'estimated_fallback' : cost === 0 ? 'configured_zero' : 'complete';
  return {
    cost,
    matched: true,
    complete: true,
    status,
    fallbackReasons,
    missingComponents,
  };
}

export function calculateCost(
  detail: CostCalculationDetail,
  modelPrices: Record<string, ModelPrice>
): number {
  return evaluateCost(detail, modelPrices).cost;
}

function selectContextTierPrice(
  price: ModelPrice,
  inputTokens: number
): ModelPriceContextTier | undefined {
  return (price.contextTiers ?? []).reduce<ModelPriceContextTier | undefined>(
    (selected, candidate) =>
      inputTokens > candidate.thresholdTokens &&
      (!selected || candidate.thresholdTokens > selected.thresholdTokens)
        ? candidate
        : selected,
    undefined
  );
}

function applyContextTierPrice(
  price: EffectiveModelPrice,
  tier: ModelPriceContextTier
): EffectiveModelPrice {
  return {
    ...price,
    prompt: tier.promptConfigured ? tier.prompt : price.prompt,
    completion: tier.completionConfigured ? tier.completion : price.completion,
    cache: tier.cacheConfigured ? tier.cache : price.cache,
    cacheRead: tier.cacheReadConfigured ? tier.cacheRead : price.cacheRead,
    cacheCreation: tier.cacheCreationConfigured ? tier.cacheCreation : price.cacheCreation,
    promptConfigured: tier.promptConfigured ? true : price.promptConfigured,
    completionConfigured: tier.completionConfigured ? true : price.completionConfigured,
    tierCacheConfigured: tier.cacheConfigured ? true : price.tierCacheConfigured,
    cacheReadConfigured: tier.cacheReadConfigured ? true : price.cacheReadConfigured,
    cacheCreationConfigured: tier.cacheCreationConfigured ? true : price.cacheCreationConfigured,
  };
}

function selectServiceTierPrice(
  price: ModelPrice,
  serviceTier: string | undefined
): ModelPriceServiceTier | undefined {
  const normalized = String(serviceTier ?? '')
    .trim()
    .toLowerCase();
  if (!normalized) return undefined;
  return (price.serviceTiers ?? []).find(
    (tier) => normalized === tier.mode || normalized === tier.serviceTier
  );
}

function applyServiceTierPrice(
  price: EffectiveModelPrice,
  tier: ModelPriceServiceTier
): EffectiveModelPrice {
  return {
    ...price,
    prompt: tier.promptConfigured ? tier.prompt : price.prompt,
    completion: tier.completionConfigured ? tier.completion : price.completion,
    cache: tier.cacheConfigured ? tier.cache : price.cache,
    cacheRead: tier.cacheReadConfigured ? tier.cacheRead : price.cacheRead,
    cacheCreation: tier.cacheCreationConfigured ? tier.cacheCreation : price.cacheCreation,
    promptConfigured: tier.promptConfigured ? true : price.promptConfigured,
    completionConfigured: tier.completionConfigured ? true : price.completionConfigured,
    tierCacheConfigured: tier.cacheConfigured ? true : price.tierCacheConfigured,
    cacheReadConfigured: tier.cacheReadConfigured ? true : price.cacheReadConfigured,
    cacheCreationConfigured: tier.cacheCreationConfigured ? true : price.cacheCreationConfigured,
  };
}

function normalizeContextTiers(value: unknown): ModelPriceContextTier[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const tiers: ModelPriceContextTier[] = [];
  const thresholds = new Set<number>();
  for (const item of value) {
    if (!isRecord(item)) return undefined;
    const thresholdTokens = Number(item.thresholdTokens);
    if (
      !Number.isSafeInteger(thresholdTokens) ||
      thresholdTokens <= 0 ||
      thresholds.has(thresholdTokens)
    ) {
      return undefined;
    }
    const prompt = toFiniteNumber(item.prompt);
    const completion = toFiniteNumber(item.completion);
    const cache = toFiniteNumber(item.cache);
    const cacheRead = toFiniteNumber(item.cacheRead);
    const cacheCreation = toFiniteNumber(item.cacheCreation);
    if ([prompt, completion, cache, cacheRead, cacheCreation].some((rate) => rate < 0)) {
      return undefined;
    }
    thresholds.add(thresholdTokens);
    tiers.push({
      thresholdTokens,
      prompt,
      completion,
      cache,
      cacheRead,
      cacheCreation,
      promptConfigured: item.promptConfigured === true,
      completionConfigured: item.completionConfigured === true,
      cacheConfigured: item.cacheConfigured === true,
      cacheReadConfigured: item.cacheReadConfigured === true,
      cacheCreationConfigured: item.cacheCreationConfigured === true,
    });
  }
  return tiers.sort((left, right) => left.thresholdTokens - right.thresholdTokens);
}

function normalizeServiceTiers(value: unknown): ModelPriceServiceTier[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const tiers: ModelPriceServiceTier[] = [];
  const identifiers = new Set<string>();
  for (const item of value) {
    if (!isRecord(item)) return undefined;
    const mode = typeof item.mode === 'string' ? item.mode.trim().toLowerCase() : '';
    const serviceTier =
      typeof item.serviceTier === 'string' ? item.serviceTier.trim().toLowerCase() : '';
    if (!mode || !serviceTier || identifiers.has(mode) || identifiers.has(serviceTier)) {
      return undefined;
    }
    const prompt = toFiniteNumber(item.prompt);
    const completion = toFiniteNumber(item.completion);
    const cache = toFiniteNumber(item.cache);
    const cacheRead = toFiniteNumber(item.cacheRead);
    const cacheCreation = toFiniteNumber(item.cacheCreation);
    if ([prompt, completion, cache, cacheRead, cacheCreation].some((rate) => rate < 0)) {
      return undefined;
    }
    const promptConfigured = item.promptConfigured === true;
    const completionConfigured = item.completionConfigured === true;
    const cacheConfigured = item.cacheConfigured === true;
    const cacheReadConfigured = item.cacheReadConfigured === true;
    const cacheCreationConfigured = item.cacheCreationConfigured === true;
    if (
      !promptConfigured &&
      !completionConfigured &&
      !cacheConfigured &&
      !cacheReadConfigured &&
      !cacheCreationConfigured
    ) {
      return undefined;
    }
    identifiers.add(mode);
    identifiers.add(serviceTier);
    tiers.push({
      mode,
      serviceTier,
      prompt,
      completion,
      cache,
      cacheRead,
      cacheCreation,
      promptConfigured,
      completionConfigured,
      cacheConfigured,
      cacheReadConfigured,
      cacheCreationConfigured,
    });
  }
  return tiers.sort(
    (left, right) =>
      left.mode.localeCompare(right.mode) || left.serviceTier.localeCompare(right.serviceTier)
  );
}

function normalizeStoredModelPrices(parsed: unknown): Record<string, ModelPrice> {
  if (!isRecord(parsed)) return {};

  const normalized: Record<string, ModelPrice> = {};
  Object.entries(parsed).forEach(([model, price]) => {
    if (!model || !isRecord(price)) return;

    const prompt = toFiniteNumber(price.prompt);
    const completion = toFiniteNumber(price.completion);
    const cacheRaw = Number(price.cache);
    const cache = Number.isFinite(cacheRaw) && cacheRaw >= 0 ? cacheRaw : prompt;
    const cacheReadRaw = Number(price.cacheRead);
    const cacheRead = Number.isFinite(cacheReadRaw) && cacheReadRaw >= 0 ? cacheReadRaw : 0;
    const cacheCreationRaw = Number(price.cacheCreation);
    const cacheCreation =
      Number.isFinite(cacheCreationRaw) && cacheCreationRaw >= 0 ? cacheCreationRaw : 0;

    if (prompt < 0 || completion < 0 || cache < 0 || cacheRead < 0 || cacheCreation < 0) return;
    normalized[model] = {
      prompt,
      completion,
      cache,
      cacheRead,
      cacheCreation,
      promptConfigured: price.promptConfigured === true,
      completionConfigured: price.completionConfigured === true,
      cacheReadConfigured: price.cacheReadConfigured === true,
      cacheCreationConfigured: price.cacheCreationConfigured === true,
      source: readDetailString(price.source),
      sourceModelId: readDetailString(price.sourceModelId),
      rawJson: readDetailString(price.rawJson),
      contextTiers: normalizeContextTiers(price.contextTiers),
      serviceTiers: normalizeServiceTiers(price.serviceTiers),
      updatedAtMs: toPositiveNumber(price.updatedAtMs),
      syncedAtMs: toPositiveNumber(price.syncedAtMs),
    };
  });

  return normalized;
}

export function loadModelPrices(): Record<string, ModelPrice> {
  try {
    if (typeof localStorage === 'undefined') return {};
    const raw = localStorage.getItem(MODEL_PRICE_STORAGE_KEY);
    if (!raw) return {};
    return normalizeStoredModelPrices(JSON.parse(raw));
  } catch {
    return {};
  }
}

export function saveModelPrices(prices: Record<string, ModelPrice>): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.setItem(MODEL_PRICE_STORAGE_KEY, JSON.stringify(prices));
  } catch {
    // Ignore storage failures; pricing is an optional browser-side aid.
  }
}

export function clearModelPrices(): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.removeItem(MODEL_PRICE_STORAGE_KEY);
  } catch {
    // Ignore storage failures; pricing is optional fallback data.
  }
}

// Legacy (unscoped) prices are migration input only. A failed save must not land
// there, otherwise another connection would read it as legacy data and backfill
// it with that connection's gateway. Failed saves are held in memory for this
// session only: the scope key contains the management key, so persisting it would
// store a secret in localStorage.
const modelPriceFallbackByScope = new Map<string, Record<string, ModelPrice>>();

export function loadModelPriceFallback(scopeKey: string): Record<string, ModelPrice> {
  if (!scopeKey) return {};
  return modelPriceFallbackByScope.get(scopeKey) ?? {};
}

export function saveModelPriceFallback(scopeKey: string, prices: Record<string, ModelPrice>): void {
  if (!scopeKey) return;
  modelPriceFallbackByScope.set(scopeKey, prices);
}

export function clearModelPriceFallback(scopeKey: string): void {
  if (!scopeKey) return;
  modelPriceFallbackByScope.delete(scopeKey);
}

/** Drops every in-memory failed-save fallback (tests and connection teardown). */
export function resetModelPriceFallbacks(): void {
  modelPriceFallbackByScope.clear();
}

const COMPACT_NUMBER_UNITS = [
  { threshold: 1_000_000_000_000_000, suffix: 'P' },
  { threshold: 1_000_000_000_000, suffix: 'T' },
  { threshold: 1_000_000_000, suffix: 'B' },
  { threshold: 1_000_000, suffix: 'M' },
  { threshold: 1_000, suffix: 'K' },
];

export function formatCompactNumber(value: number): string {
  const num = Number(value);
  if (!Number.isFinite(num)) return '0';

  const abs = Math.abs(num);
  if (abs === 0) return '0';
  const unit = COMPACT_NUMBER_UNITS.find((item) => abs >= item.threshold);

  if (unit) {
    const formatted = (num / unit.threshold).toFixed(1);
    const nextUnit = COMPACT_NUMBER_UNITS[COMPACT_NUMBER_UNITS.indexOf(unit) - 1];
    if (nextUnit && Math.abs(Number(formatted)) >= 1000) {
      return `${(num / nextUnit.threshold).toFixed(1)}${nextUnit.suffix}`;
    }
    return `${formatted}${unit.suffix}`;
  }

  return abs >= 1 ? num.toFixed(0) : num.toFixed(2);
}

export const UNAVAILABLE_COST_DISPLAY = '—';

export function formatUsd(value: number, fractionDigits = 2): string {
  const num = Number(value);
  const digits = Number.isInteger(fractionDigits) ? Math.max(0, Math.min(6, fractionDigits)) : 2;
  if (!Number.isFinite(num)) return `$${(0).toFixed(digits)}`;

  const fixed = num.toFixed(digits);
  const parts = Number(fixed).toLocaleString(undefined, {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  });
  return `$${parts}`;
}

export function formatCostMetricValue(
  value: number,
  pricingUnavailable = false,
  fractionDigits = 2
): string {
  if (pricingUnavailable) return UNAVAILABLE_COST_DISPLAY;
  return formatUsd(value, fractionDigits);
}

export function formatCompactUsd(value: number): string {
  const num = Number(value);
  if (!Number.isFinite(num)) return '$0.00';

  const rounded = Number(num.toFixed(2));
  const roundedAbs = Math.abs(rounded);
  if (roundedAbs < 1_000) return formatUsd(num);

  const unit = COMPACT_NUMBER_UNITS.find((item) => roundedAbs >= item.threshold);
  if (!unit) return formatUsd(num);

  const formatted = (num / unit.threshold).toFixed(2);
  const nextUnit = COMPACT_NUMBER_UNITS[COMPACT_NUMBER_UNITS.indexOf(unit) - 1];
  if (nextUnit && Math.abs(Number(formatted)) >= 1000) {
    return `${formatUsd(num / nextUnit.threshold)}${nextUnit.suffix}`;
  }
  return `${formatUsd(num / unit.threshold)}${unit.suffix}`;
}

const resolveDurationLocale = (locale?: string): string | undefined =>
  locale?.trim() || i18n.resolvedLanguage || i18n.language || undefined;

const formatDurationNumber = (
  value: number,
  locale: string | undefined,
  options: Intl.NumberFormatOptions = {}
): string => {
  try {
    return new Intl.NumberFormat(locale, {
      useGrouping: false,
      ...options,
    }).format(value);
  } catch {
    return String(value);
  }
};

const getDurationUnitLabel = (unit: 'd' | 'h' | 'm' | 's' | 'ms'): string =>
  i18n.t(`usage_stats.duration_unit_${unit}`, { defaultValue: unit });

const formatDurationPart = (
  value: number,
  unit: 'd' | 'h' | 'm' | 's' | 'ms',
  locale: string | undefined,
  options: Intl.NumberFormatOptions = {}
): string => `${formatDurationNumber(value, locale, options)}${getDurationUnitLabel(unit)}`;

const normalizeDurationMaxUnits = (value: number | undefined): number => {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed <= 0) return 2;
  return Math.min(Math.floor(parsed), 4);
};

const resolveSecondDecimalPlaces = (
  seconds: number,
  secondDecimals: number | 'auto' | undefined
): number => {
  if (secondDecimals === 'auto' || secondDecimals === undefined) return seconds < 10 ? 2 : 1;

  const parsed = Math.floor(Number(secondDecimals));
  if (!Number.isFinite(parsed) || parsed < 0) return seconds < 10 ? 2 : 1;
  return Math.min(parsed, 3);
};

export function formatDurationMs(
  value: number | null | undefined,
  options: DurationFormatOptions = {}
): string {
  const invalidText = options.invalidText ?? '--';
  if (value === null || value === undefined) return invalidText;

  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed < 0) return invalidText;

  const locale = resolveDurationLocale(options.locale);
  if (parsed < 1000) return formatDurationPart(Math.round(parsed), 'ms', locale);

  const seconds = parsed / 1000;
  if (seconds < 60) {
    const secondDecimalPlaces = resolveSecondDecimalPlaces(seconds, options.secondDecimals);
    return formatDurationPart(seconds, 's', locale, {
      minimumFractionDigits: 0,
      maximumFractionDigits: secondDecimalPlaces,
    });
  }

  const totalSeconds = Math.floor(seconds);
  let remainingSeconds = totalSeconds;
  const days = Math.floor(remainingSeconds / 86_400);
  remainingSeconds -= days * 86_400;
  const hours = Math.floor(remainingSeconds / 3_600);
  remainingSeconds -= hours * 3_600;
  const minutes = Math.floor(remainingSeconds / 60);
  remainingSeconds -= minutes * 60;

  const parts = [
    { unit: 'd' as const, value: days },
    { unit: 'h' as const, value: hours },
    { unit: 'm' as const, value: minutes },
    { unit: 's' as const, value: remainingSeconds },
  ].filter((part) => part.value > 0);

  if (!parts.length) return formatDurationPart(0, 's', locale);

  return parts
    .slice(0, normalizeDurationMaxUnits(options.maxUnits))
    .map((part, index) =>
      formatDurationPart(part.value, part.unit, locale, {
        minimumIntegerDigits: index > 0 && (part.unit === 'm' || part.unit === 's') ? 2 : 1,
        maximumFractionDigits: 0,
      })
    )
    .join(' ');
}
