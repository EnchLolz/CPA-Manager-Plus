import type { EffectivePluginOAuthEntryOwner } from '@/stores/usePluginCatalogStore';
import type { PluginConfigField, PluginListEntry } from '@/types';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import { isReservedBuiltInProvider, normalizeProviderSlug } from '@/utils/providerKeys';
export type PluginStatusTone = 'success' | 'warning' | 'muted';

export interface PluginStatusDisplay {
  key:
    | 'effective'
    | 'global_disabled'
    | 'disabled'
    | 'not_registered'
    | 'not_configured'
    | 'inactive';
  labelKey: string;
  tone: PluginStatusTone;
}

export interface PluginOAuthEntryDisplay {
  identifier: string;
  name: string;
  href: string;
}

export interface PluginDisplay {
  title: string;
  subtitleParts: string[];
  versionLabel: string;
  author: string;
  status: PluginStatusDisplay;
  menuCount: number;
  primaryMenuLabel: string;
  primaryMenuDescription: string;
  configFieldCount: number;
  description: string;
  oauthEntries: PluginOAuthEntryDisplay[];
}

interface PluginDisplayOptions {
  pluginsEnabled?: boolean;
  oauthEntryOwners?: ReadonlyMap<string, EffectivePluginOAuthEntryOwner>;
}
export const OAUTH_PROVIDER_HASH_PREFIX = '#oauth-provider-';

export const formatPluginVersion = (version: string) => {
  const trimmed = version.trim();
  if (!trimmed) return '';
  return /^v/i.test(trimmed) ? trimmed : `v${trimmed}`;
};

export const getPluginStatusDisplay = (
  plugin: PluginListEntry,
  options: PluginDisplayOptions = {}
): PluginStatusDisplay => {
  const pluginsEnabled = options.pluginsEnabled ?? true;

  if (plugin.effectiveEnabled) {
    return {
      key: 'effective',
      labelKey: 'plugin_management.status_effective',
      tone: 'success',
    };
  }
  if (!pluginsEnabled && plugin.enabled) {
    return {
      key: 'global_disabled',
      labelKey: 'plugin_management.status_global_disabled',
      tone: 'warning',
    };
  }
  if (!plugin.enabled) {
    return {
      key: 'disabled',
      labelKey: 'plugin_management.status_disabled',
      tone: 'muted',
    };
  }
  if (!plugin.registered) {
    return {
      key: 'not_registered',
      labelKey: 'plugin_management.not_registered',
      tone: 'warning',
    };
  }
  if (!plugin.configured) {
    return {
      key: 'not_configured',
      labelKey: 'plugin_management.not_configured',
      tone: 'muted',
    };
  }
  return {
    key: 'inactive',
    labelKey: 'plugin_management.status_inactive',
    tone: 'warning',
  };
};

export const buildPluginOAuthDeepLink = (identifier: string): string => {
  const trimmed = normalizeProviderSlug(identifier);
  if (!trimmed) return '/oauth';
  return `/oauth#oauth-provider-${encodeURIComponent(trimmed)}`;
};

const collectPluginOAuthEntries = (
  plugin: PluginListEntry,
  options: PluginDisplayOptions = {}
): PluginOAuthEntryDisplay[] => {
  if (
    !plugin.supportsOAuth ||
    !plugin.effectiveEnabled ||
    plugin.fused === true ||
    options.pluginsEnabled === false
  ) {
    return [];
  }

  const entryMetadata = new Map<string, { name?: string }>();
  for (const entry of plugin.oauthProviderEntries ?? []) {
    const identifier = normalizeProviderSlug(entry.identifier);
    if (!identifier) continue;
    const rawName = typeof entry.name === 'string' ? decodePlainHtmlEntities(entry.name).trim() : '';
    const existing = entryMetadata.get(identifier);
    if (!existing || (!existing.name && rawName)) {
      entryMetadata.set(identifier, { ...(rawName ? { name: rawName } : {}) });
    }
  }

  const identifiers: string[] = [];
  const pushIdentifier = (raw: string | undefined) => {
    const identifier = typeof raw === 'string' ? normalizeProviderSlug(raw) : '';
    if (!identifier || isReservedBuiltInProvider(identifier) || identifiers.includes(identifier)) {
      return;
    }
    if (
      options.oauthEntryOwners &&
      options.oauthEntryOwners.get(identifier)?.plugin.id !== plugin.id
    ) {
      return;
    }
    identifiers.push(identifier);
  };
  for (const entry of plugin.oauthProviderEntries ?? []) {
    pushIdentifier(entry.identifier);
  }
  for (const provider of plugin.oauthProviders ?? []) {
    pushIdentifier(provider);
  }
  pushIdentifier(plugin.oauthProvider);

  const hasOmittedOAuthDeclaration =
    !plugin.oauthProviderExplicitlyEmpty &&
    plugin.oauthProvider === undefined &&
    plugin.oauthProviders === undefined &&
    plugin.oauthProviderEntries === undefined;
  if (identifiers.length === 0 && hasOmittedOAuthDeclaration) {
    pushIdentifier(plugin.id);
  }

  const fallbackName = decodePlainHtmlEntities(plugin.id).trim() || plugin.id;
  return identifiers.map((identifier) => ({
    identifier,
    name: entryMetadata.get(identifier)?.name || fallbackName,
    href: buildPluginOAuthDeepLink(identifier),
  }));
};
export const buildPluginDisplay = (
  plugin: PluginListEntry,
  options: PluginDisplayOptions = {}
): PluginDisplay => {
  const meta = plugin.metadata;
  const title = decodePlainHtmlEntities(meta?.name ?? '').trim() || decodePlainHtmlEntities(plugin.id).trim() || plugin.id;
  const versionLabel = formatPluginVersion(meta?.version ?? '');
  const author = decodePlainHtmlEntities(meta?.author ?? '').trim();
  const primaryMenu = plugin.menus.find((menu) => menu.menu.trim() || menu.path.trim());
  const primaryMenuLabel =
    decodePlainHtmlEntities(primaryMenu?.menu ?? '').trim() ||
    decodePlainHtmlEntities(primaryMenu?.path ?? '').trim();
  const primaryMenuDescription = decodePlainHtmlEntities(primaryMenu?.description ?? '').trim();
  const rawMetadataDescription = (meta as { description?: unknown } | null)?.description;
  const description =
    decodePlainHtmlEntities(
      typeof rawMetadataDescription === 'string' ? rawMetadataDescription : ''
    ).trim() || primaryMenuDescription;

  return {
    title,
    subtitleParts: [decodePlainHtmlEntities(plugin.id).trim() || plugin.id, versionLabel, author].filter(Boolean),
    versionLabel,
    author,
    status: getPluginStatusDisplay(plugin, options),
    menuCount: plugin.menus.length,
    primaryMenuLabel,
    primaryMenuDescription,
    configFieldCount: plugin.configFields.length,
    description,
    oauthEntries: collectPluginOAuthEntries(plugin, options),
  };
};

const SECRET_FIELD_PATTERN =
  /(?:^|[_-])(secret|token|password|passwd|pwd|api[_-]?key|access[_-]?key|private[_-]?key|auth[_-]?key|signing[_-]?key|client[_-]?key|encryption[_-]?key|cookie|jwt|bearer|credential|passphrase|authorization|dsn)(?:$|[_-])/i;

const NON_SECRET_SUFFIX_PATTERN =
  /_(url|uri|endpoint|header|headers|name|type|ttl|limit|count|timeout|interval|path|mode|format|prefix|id)$/i;

export const isLikelySecretFieldName = (fieldName: string): boolean => {
  const normalized = fieldName.trim();
  if (!normalized) return false;
  if (SECRET_FIELD_PATTERN.test(normalized)) {
    return !NON_SECRET_SUFFIX_PATTERN.test(normalized);
  }
  return false;
};

export const toConfigFieldDisplayText = (value: string): string => decodePlainHtmlEntities(value).trim();

export const isStringArrayValue = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((item) => typeof item === 'string');

const parseJsonValue = (raw: string): { ok: true; value: unknown } | { ok: false } => {
  try {
    return { ok: true, value: JSON.parse(raw) };
  } catch {
    return { ok: false };
  }
};

const deepJsonEqual = (left: unknown, right: unknown): boolean => {
  if (Object.is(left, right)) return true;
  if (left === null || right === null || typeof left !== 'object' || typeof right !== 'object') {
    return false;
  }
  if (Array.isArray(left) || Array.isArray(right)) {
    if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) {
      return false;
    }
    return left.every((item, index) => deepJsonEqual(item, right[index]));
  }
  const leftRecord = left as Record<string, unknown>;
  const rightRecord = right as Record<string, unknown>;
  const leftKeys = Object.keys(leftRecord);
  const rightKeys = Object.keys(rightRecord);
  if (leftKeys.length !== rightKeys.length) return false;
  return leftKeys.every(
    (key) =>
      Object.prototype.hasOwnProperty.call(rightRecord, key) &&
      deepJsonEqual(leftRecord[key], rightRecord[key])
  );
};

// Decides whether an array config field can safely use the string-array editor.
// Anchors eligibility to the non-empty initial/default array value so clearing a
// numeric/object array to [] never switches it into the string-array editor.
export const canUseStringArrayEditor = (
  draftValue: string,
  defaultValue: unknown,
  initialDraftValue?: string
): boolean => {
  if (defaultValue !== undefined && defaultValue !== null && !isStringArrayValue(defaultValue)) {
    return false;
  }

  if (typeof initialDraftValue === 'string') {
    const trimmedInitial = initialDraftValue.trim();
    if (trimmedInitial) {
      const parsedInitial = parseJsonValue(trimmedInitial);
      if (!parsedInitial.ok || !isStringArrayValue(parsedInitial.value)) {
        return false;
      }
    }
  }

  const trimmed = draftValue.trim();
  if (!trimmed) {
    return true;
  }
  const parsedCurrent = parseJsonValue(trimmed);
  return parsedCurrent.ok && isStringArrayValue(parsedCurrent.value);
};

export const arePluginFieldValuesEqual = (
  field: Pick<PluginConfigField, 'type'>,
  left: unknown,
  right: unknown
): boolean => {
  if (Object.is(left, right)) return true;
  const fieldType = field.type.trim().toLowerCase();
  if (fieldType === 'boolean') {
    return Boolean(left) === Boolean(right);
  }
  if (fieldType === 'array' || fieldType === 'object') {
    const leftText = typeof left === 'string' ? left.trim() : '';
    const rightText = typeof right === 'string' ? right.trim() : '';
    if (leftText === rightText) return true;
    if (!leftText || !rightText) return false;
    const parsedLeft = parseJsonValue(leftText);
    const parsedRight = parseJsonValue(rightText);
    if (!parsedLeft.ok || !parsedRight.ok) {
      return false;
    }
    return deepJsonEqual(parsedLeft.value, parsedRight.value);
  }
  return left === right;
};
