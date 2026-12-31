import {
  getSelectableApiKeyHash,
  isActiveSelectValue,
  normalizeLowerSelectValue,
} from './filters';
import { resolveCredentialMetadata } from './cubePivot';
import type {
  UsageAnalyticsFiltersState,
  UsageCredentialDisplayContext,
  UsageServerAnomaly,
  UsageTimelinePoint,
} from './types';

export type MonitoringDetailUrlFilters = Partial<
  Pick<
    UsageAnalyticsFiltersState,
    | 'model'
    | 'apiKeyHash'
    | 'apiKeyHashes'
    | 'apiKeyId'
    | 'provider'
    | 'authFile'
    | 'status'
    | 'searchQuery'
    | 'minLatencyMs'
    | 'cacheStatus'
  >
> & {
  tab?: 'realtime' | 'accounts' | 'apiKeys';
  account?: string;
  channel?: string;
  authIndex?: string;
  clientCategory?: string;
  failCode?: string;
  projectId?: string;
  requestType?: string;
};

const NO_MATCHING_API_KEY_ID_SENTINEL = '__no_matching_api_key_id__';

/**
 * Resolve the active `credential` toolbar filter (a credential dimension value
 * such as `auth-idx-1`, a credential label, or an auth file name) into the
 * structured monitoring deep-link parameters that `/monitoring` understands:
 * `auth_index`, `auth_file`, and `account`.
 *
 * Only fields that are derived from the credential itself are returned; a
 * missing resolution yields an empty object so the caller can keep its
 * existing base filters (e.g. `searchQuery`) untouched.
 */
export const resolveCredentialDrillFilters = (
  credential: string | undefined,
  context?: UsageCredentialDisplayContext
): MonitoringDetailUrlFilters => {
  const trimmed = String(credential ?? '').trim();
  if (!trimmed || trimmed.toLowerCase() === 'all') return {};
  const resolved = resolveCredentialMetadata(trimmed, context);
  const result: MonitoringDetailUrlFilters = {};
  if (resolved.authIndex) {
    result.authIndex = resolved.authIndex;
  }
  if (resolved.authFile) {
    result.authFile = resolved.authFile;
  }
  if (!resolved.authIndex && !resolved.authFile && resolved.account) {
    result.account = resolved.account;
  }
  if (!resolved.authIndex && !resolved.authFile && !resolved.account) {
    // No structured identity could be derived: fall back to a free-text
    // search term so the credential constraint is still carried, but let the
    // caller decide how to combine it with an existing search query.
    result.searchQuery = trimmed;
  }
  return result;
};

const CREDENTIAL_RESOLVED_KEYS: ReadonlyArray<keyof MonitoringDetailUrlFilters> = [
  'authIndex',
  'authFile',
  'account',
  'searchQuery',
];

/**
 * Merge credential-derived drilldown filters into a base filter set without
 * clobbering an unrelated active `searchQuery`. When both the base and the
 * credential resolution only carry a `searchQuery`, combine them with a
 * space (monitoring's search matches every term) instead of dropping one.
 */
export const applyCredentialDrillFilters = (
  base: MonitoringDetailUrlFilters,
  credential: string | undefined,
  context?: UsageCredentialDisplayContext
): MonitoringDetailUrlFilters => {
  const resolved = resolveCredentialDrillFilters(credential, context);
  const next: MonitoringDetailUrlFilters = { ...base };
  let resolvedSearch = '';
  for (const key of CREDENTIAL_RESOLVED_KEYS) {
    if (key === 'searchQuery') {
      resolvedSearch = String(resolved.searchQuery ?? '').trim();
      continue;
    }
    const value = resolved[key];
    if (typeof value === 'string' && value.trim()) {
      (next as Record<string, unknown>)[key] = value;
    }
  }
  if (resolvedSearch) {
    const baseSearch = String(base.searchQuery ?? '').trim();
    if (!baseSearch) {
      next.searchQuery = resolvedSearch;
    } else if (baseSearch.toLowerCase().includes(resolvedSearch.toLowerCase())) {
      next.searchQuery = baseSearch;
    } else {
      next.searchQuery = `${baseSearch} ${resolvedSearch}`;
    }
  }
  return next;
};

const hasSentinelApiKeyScope = (filters: MonitoringDetailUrlFilters): boolean => {
  if (filters.apiKeyHash === NO_MATCHING_API_KEY_ID_SENTINEL) return true;
  return (
    Array.isArray(filters.apiKeyHashes) &&
    filters.apiKeyHashes.some((hash) => hash === NO_MATCHING_API_KEY_ID_SENTINEL)
  );
};

export const canDrillToMonitoring = (filters: MonitoringDetailUrlFilters): boolean => {
  if (hasSentinelApiKeyScope(filters)) {
    return false;
  }
  if (filters.provider !== undefined && filters.provider.trim() === '') {
    return false;
  }
  return true;
};

export const buildMonitoringDetailUrl = (
  point:
    | UsageTimelinePoint
    | Pick<UsageServerAnomaly, 'bucketMs' | 'bucketEndMs'>
    | null
    | undefined,
  filters: MonitoringDetailUrlFilters
): string => {
  const params = new URLSearchParams();
  if (point) {
    params.set('from_ms', String(point.bucketMs));
    params.set('to_ms', String(point.bucketEndMs));
  } else {
    params.set('source', 'usage-analytics');
  }
  if (filters.tab) {
    params.set('tab', filters.tab);
  }
  const model = filters.model ?? 'all';
  const rawApiKeyId = String(filters.apiKeyId ?? '').trim();
  const hasSentinelHash = hasSentinelApiKeyScope(filters);
  const nonSentinelHashes = Array.isArray(filters.apiKeyHashes)
    ? filters.apiKeyHashes.filter((hash) => Boolean(hash) && hash !== NO_MATCHING_API_KEY_ID_SENTINEL)
    : [];
  const hasMultiHashScope = !hasSentinelHash && nonSentinelHashes.length > 0;
  const apiKeyHash = hasSentinelHash
    ? NO_MATCHING_API_KEY_ID_SENTINEL
    : getSelectableApiKeyHash(filters.apiKeyHash);
  const provider = filters.provider ?? 'all';
  const authFile = filters.authFile ?? 'all';
  const searchQuery = filters.searchQuery ?? '';
  const minLatencyMs = filters.minLatencyMs ?? 'all';
  const cacheStatus = filters.cacheStatus ?? 'all';
  if (isActiveSelectValue(model)) {
    params.set('model', model.trim());
  }
  if (rawApiKeyId && hasMultiHashScope) {
    params.set('apiKeyId', rawApiKeyId);
  } else if (hasMultiHashScope) {
    nonSentinelHashes.forEach((hash) => params.append('api_key_hashes', hash));
  } else if (apiKeyHash) {
    params.append(hasSentinelHash ? 'api_key_hash' : 'api_key_hashes', apiKeyHash);
  }
  if (isActiveSelectValue(provider)) {
    params.set('provider', normalizeLowerSelectValue(provider));
  }
  if (isActiveSelectValue(filters.account)) {
    params.set('account', filters.account!.trim());
  }
  if (isActiveSelectValue(filters.channel)) {
    params.set('channel', filters.channel!.trim());
  }
  if (isActiveSelectValue(authFile)) {
    params.set('auth_file', authFile.trim());
  }
  if (isActiveSelectValue(filters.authIndex)) {
    params.set('auth_index', filters.authIndex!.trim());
  }
  if (isActiveSelectValue(filters.clientCategory)) {
    params.set('client_category', filters.clientCategory!.trim());
  }
  if (isActiveSelectValue(filters.failCode)) {
    params.set('fail_code', filters.failCode!.trim());
  }
  if (isActiveSelectValue(filters.projectId)) {
    params.set('project_id', filters.projectId!.trim());
  }
  if (isActiveSelectValue(filters.requestType)) {
    params.set('request_type', filters.requestType!.trim());
  }
  if (filters.status && filters.status !== 'all') {
    params.set('status', filters.status);
  }
  if (searchQuery.trim()) {
    params.set('search', searchQuery.trim());
  }
  if (minLatencyMs !== 'all') {
    params.set('min_latency_ms', minLatencyMs);
  }
  if (cacheStatus !== 'all') {
    params.set('cache_status', cacheStatus);
  }
  return `/monitoring?${params.toString()}`;
};
