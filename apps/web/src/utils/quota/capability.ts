/**
 * Unified credential quota capability resolver.
 *
 * Native providers use their existing provider-specific quota fetchers.
 * Plugin-backed providers are enabled strictly by CPA v8 authoritative
 * credential capability metadata (`supports_quota` + `quota_plugin_id`).
 * Plugin IDs are never inferred or invented on the client.
 */

export const NATIVE_QUOTA_PROVIDERS = [
  'codex',
  'claude',
  'antigravity',
  'kimi',
  'xai',
] as const;

export type NativeQuotaProvider = (typeof NATIVE_QUOTA_PROVIDERS)[number];

const NATIVE_QUOTA_PROVIDER_MAP: Record<string, true> = {
  codex: true,
  claude: true,
  antigravity: true,
  kimi: true,
  xai: true,
};

export const QUOTA_SNAPSHOT_PROVIDER_PATTERN = /^[a-z0-9][a-z0-9.-]{0,63}$/;

const RESERVED_QUOTA_SNAPSHOT_PROVIDERS: Record<string, true> = {
  summary: true,
  generic: true,
  unknown: true,
  all: true,
};

export interface CredentialQuotaCapabilityFields {
  provider?: string | null;
  type?: string | null;
  runtimeOnly?: boolean | string | null;
  runtime_only?: boolean | string | null;
  supportsQuota?: boolean | null;
  supports_quota?: boolean | null;
  quotaProvider?: string | null;
  quota_provider?: string | null;
  quotaPluginId?: string | null;
  quota_plugin_id?: string | null;
}

export interface CredentialQuotaCapabilityTarget extends CredentialQuotaCapabilityFields {
  raw?: CredentialQuotaCapabilityFields | null;
}

export type CredentialQuotaCapability =
  | {
      supported: false;
      mode: 'none';
    }
  | {
      supported: true;
      mode: 'native';
      provider: NativeQuotaProvider;
    }
  | {
      supported: true;
      mode: 'plugin';
      provider: string;
      pluginId: string;
      quotaProvider: string;
    };

const readBooleanFlag = (value: unknown): boolean => {
  if (typeof value === 'boolean') return value;
  if (typeof value === 'string') return value.trim().toLowerCase() === 'true';
  return false;
};

export const normalizeQuotaProviderKey = (value: unknown): string => {
  if (typeof value !== 'string') return '';
  const normalized = value.trim().toLowerCase().replace(/_/g, '-');
  if (normalized === 'x-ai' || normalized === 'grok') return 'xai';
  return normalized;
};

export const isNativeQuotaProvider = (
  value: string | null | undefined
): value is NativeQuotaProvider =>
  NATIVE_QUOTA_PROVIDER_MAP[normalizeQuotaProviderKey(value)] === true;

export const isValidQuotaSnapshotProvider = (provider: string | null | undefined): boolean => {
  const normalized = normalizeQuotaProviderKey(provider);
  if (!normalized) return false;
  if (RESERVED_QUOTA_SNAPSHOT_PROVIDERS[normalized] === true) return false;
  return QUOTA_SNAPSHOT_PROVIDER_PATTERN.test(normalized);
};

export const resolveCredentialQuotaCapability = (
  target: CredentialQuotaCapabilityTarget | null | undefined
): CredentialQuotaCapability => {
  if (!target) {
    return { supported: false, mode: 'none' };
  }

  const isRuntimeOnly =
    readBooleanFlag(target.runtimeOnly ?? target.runtime_only) ||
    readBooleanFlag(target.raw?.runtimeOnly ?? target.raw?.runtime_only);
  if (isRuntimeOnly) {
    return { supported: false, mode: 'none' };
  }

  const normalizedProvider = normalizeQuotaProviderKey(
    target.provider ?? target.type ?? target.raw?.provider ?? target.raw?.type
  );

  if (NATIVE_QUOTA_PROVIDER_MAP[normalizedProvider] === true) {
    return {
      supported: true,
      mode: 'native',
      provider: normalizedProvider as NativeQuotaProvider,
    };
  }

  const supportsQuota =
    (target.supportsQuota ??
      target.supports_quota ??
      target.raw?.supportsQuota ??
      target.raw?.supports_quota) === true;

  const rawPluginId =
    target.quotaPluginId ??
    target.quota_plugin_id ??
    target.raw?.quotaPluginId ??
    target.raw?.quota_plugin_id;
  const trimmedPluginId = typeof rawPluginId === 'string' ? rawPluginId.trim() : '';

  if (!supportsQuota || !trimmedPluginId) {
    return { supported: false, mode: 'none' };
  }

  const trimmedQuotaProvider = normalizeQuotaProviderKey(
    target.quotaProvider ??
      target.quota_provider ??
      target.raw?.quotaProvider ??
      target.raw?.quota_provider
  );

  const resolvedProvider = normalizedProvider || trimmedQuotaProvider || 'unknown';

  return {
    supported: true,
    mode: 'plugin',
    provider: resolvedProvider,
    pluginId: trimmedPluginId,
    quotaProvider: trimmedQuotaProvider || resolvedProvider,
  };
};

export const isCredentialQuotaSupported = (
  target: CredentialQuotaCapabilityTarget | null | undefined
): boolean => resolveCredentialQuotaCapability(target).supported;
