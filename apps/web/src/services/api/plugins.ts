import {
  apiClient,
  createScopedApiRequestConfig,
  createScopedV8ApiRequestConfig,
  type ApiClientRequestScope,
  type ScopedApiRequestConfig,
} from './client';
import {
  isOmittedV8ConfigLeafError,
  isSafeV8FallbackError,
  normalizeV8FallbackErrorPayload,
  readErrorEtag,
  readResponseEtag,
  v8FirstDelete,
  v8FirstGet,
  v8FirstPatch,
  v8FirstPost,
  v8FirstPut,
  withV8RequestConfig,
} from './v8Fallback';
import type {
  PluginAdaptationTier,
  PluginCPAMPAdaptation,
  PluginConfigField,
  PluginConfigObject,
  PluginDeleteResult,
  PluginExtensionDrawerTab,
  PluginExtensionManifest,
  PluginExtensionManifestFetchResult,
  PluginExtensionOAuthMeta,
  PluginExtensionProviderMeta,
  PluginExtensionUiConfig,
  PluginListEntry,
  PluginListResponse,
  PluginLocaleEntry,
  PluginManagementRoute,
  PluginMetadata,
  PluginMenu,
  PluginStoreEntry,
  PluginOAuthProviderEntry,
  PluginStoreInstallResult,
  PluginStorePlatform,
  PluginStoreResponse,
  PluginStoreSource,
  PluginStoreSourceError,
  PluginStoreSourceStatus,
} from '@/types';
import { assertPanelManagementTarget } from '@/panel/managementTarget';
import { computeV8ApiUrl } from '@/utils/connection';
import { isRedirectResponse, shouldSendSameOriginEdgeAuthCookies } from '@/utils/edgeAuthCookies';
import { isValidHeaderCredentialValue } from '@/utils/headerCredential';
import { isRecord } from '@/utils/helpers';
import { sanitizePlainPluginText } from '@/utils/plainHtmlEntities';
import {
  isOwnedPluginDocumentPath,
  isOwnedPluginImageSource,
  isValidPluginId,
} from '@/utils/pluginAssets';
import { isReservedBuiltInProvider, normalizeProviderSlug } from '@/utils/providerKeys';

const MAX_PLUGIN_MANIFEST_BYTES = 65536;
const PLUGIN_MANIFEST_TIMEOUT_MS = 3000;
const MAX_PLUGIN_MANIFEST_JSON_DEPTH = 12;
const MAX_PLUGIN_MANIFEST_JSON_KEYS = 512;
const MAX_PLUGIN_MANIFEST_JSON_NODES = 2048;
const MAX_PLUGIN_DRAWER_TABS = 3;
const MAX_LOCALE_ENTRIES = 32;

const STORE_LOGO_TOKEN_PATTERN = /^[0-9a-f]{32}$/;
const MAX_STORE_LOGO_BYTES = 256 * 1024;
const STORE_LOGO_ALLOWED_MIME_TYPES: Readonly<Record<string, true>> = {
  'image/png': true,
  'image/jpeg': true,
  'image/webp': true,
  'image/gif': true,
  'image/x-icon': true,
  'image/vnd.microsoft.icon': true,
  'image/svg+xml': true,
};
const STORE_LOGO_BASE64_CHUNK_SIZE = 0x8000;

const LOCALE_TAG_PATTERN = /^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]{2,8}){0,2}$/;
const DRAWER_TAB_ID_PATTERN = /^[a-z0-9][a-z0-9-]{0,47}$/;
const SHA256_HEADER_VALUE_PATTERN = /^[0-9a-fA-F]{64}$/;
const FORBIDDEN_OBJECT_KEYS: ReadonlySet<string> = new Set([
  '__proto__',
  'constructor',
  'prototype',
]);

const asString = (value: unknown): string => {
  if (value === undefined || value === null) return '';
  return String(value);
};

// Display defaults must never stand in for evidence used to authorize a write.
const wireEvidence = (
  source: Record<string, unknown>,
  booleans: string[],
  strings: string[] = [],
  unavailable: string[] = [],
  optional: string[] = []
) => {
  if (source.error || source.success === false) unavailable.push('response');
  for (const key of [...booleans, ...strings, ...optional]) {
    const snake = key.replace(/[A-Z]/g, (letter) => '_' + letter.toLowerCase());
    const value = source[snake] ?? source[key];
    if (optional.includes(key) && source[snake] === undefined && source[key] === undefined) continue;
    if (
      typeof value !== (booleans.includes(key) ? 'boolean' : 'string') ||
      (snake in source && key in source && source[snake] !== source[key])
    ) {
      unavailable.push(key);
    }
  }
  return unavailable.length ? { unavailable } : {};
};

const listEvidence = (
  source: Record<string, unknown>,
  plugins: (PluginListEntry | PluginStoreEntry)[]
) => {
  const complete =
    !source.error &&
    source.success !== false &&
    Array.isArray(source.plugins) &&
    plugins.length === source.plugins.length &&
    plugins.every((item) => !item.unavailable?.includes('id'));
  return wireEvidence(source, ['pluginsEnabled'], [], complete ? [] : ['plugins']);
};

const asBoolean = (value: unknown): boolean => value === true;

const hasOwn = (source: object, key: string): boolean =>
  Object.prototype.hasOwnProperty.call(source, key);

const isSafeLocaleTag = (key: string): boolean =>
  Boolean(key) && !FORBIDDEN_OBJECT_KEYS.has(key) && LOCALE_TAG_PATTERN.test(key);

const normalizeLocaleEntriesMap = (value: unknown): Record<string, PluginLocaleEntry> | undefined => {
  if (!isRecord(value)) return undefined;
  const out = Object.create(null) as Record<string, PluginLocaleEntry>;
  let count = 0;
  for (const [key, rawEntry] of Object.entries(value)) {
    if (count >= MAX_LOCALE_ENTRIES) break;
    if (!isSafeLocaleTag(key) || !isRecord(rawEntry)) continue;
    const name = sanitizePlainPluginText(rawEntry.name, 64);
    const description = sanitizePlainPluginText(rawEntry.description, 240);
    if (!name && !description) continue;
    out[key] = {
      ...(name ? { name } : {}),
      ...(description ? { description } : {}),
    };
    count += 1;
  }
  return count > 0 ? out : undefined;
};

const sanitizeTextOrLocaleMap = (
  value: unknown,
  maxLength: number
): string | Record<string, string> | undefined => {
  if (typeof value === 'string') {
    const cleaned = sanitizePlainPluginText(value, maxLength);
    return cleaned || undefined;
  }
  if (!isRecord(value)) return undefined;
  const out = Object.create(null) as Record<string, string>;
  let count = 0;
  for (const [key, rawText] of Object.entries(value)) {
    if (count >= MAX_LOCALE_ENTRIES) break;
    if (!isSafeLocaleTag(key)) continue;
    const cleaned = sanitizePlainPluginText(rawText, maxLength);
    if (!cleaned) continue;
    out[key] = cleaned;
    count += 1;
  }
  return count > 0 ? out : undefined;
};

const normalizePluginOAuthProvider = (value: unknown): string | undefined => {
  const provider = normalizeProviderSlug(value);
  return provider || undefined;
};

const normalizePluginOAuthProviders = (value: unknown): string[] => {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  const providers: string[] = [];
  value.forEach((item) => {
    const provider = normalizePluginOAuthProvider(item);
    if (!provider || seen.has(provider)) return;
    seen.add(provider);
    providers.push(provider);
  });
  return providers;
};

const normalizePluginOAuthProviderEntries = (value: unknown): PluginOAuthProviderEntry[] => {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  const entries: PluginOAuthProviderEntry[] = [];
  value.forEach((item) => {
    if (!isRecord(item)) return;
    const identifier = normalizePluginOAuthProvider(item.identifier ?? item.provider ?? item.id);
    if (!identifier || seen.has(identifier)) return;
    seen.add(identifier);
    const name = asString(item.name ?? item.title).trim();
    const logo = asString(item.logo).trim();
    const rawLogoDark = item.logo_dark ?? item.logoDark;
    const logoDark = typeof rawLogoDark === 'string' ? rawLogoDark.trim() : '';
    const credentialProvider = normalizePluginOAuthProvider(
      item.credential_provider ?? item.credentialProvider
    );
    const rawFlow = typeof item.flow === 'string' ? item.flow.trim().toLowerCase() : '';
    const flow: 'browser' | 'device' | undefined =
      rawFlow === 'browser' || rawFlow === 'device' ? rawFlow : undefined;
    const rawSupportsCallback = item.supports_callback ?? item.supportsCallback;
    const supportsCallback =
      typeof rawSupportsCallback === 'boolean' ? rawSupportsCallback : undefined;
    const region = sanitizePlainPluginText(item.region, 32);
    const description = sanitizePlainPluginText(item.description, 240);
    const callbackHint = sanitizePlainPluginText(item.callback_hint ?? item.callbackHint, 240);
    const callbackPlaceholder = sanitizePlainPluginText(
      item.callback_placeholder ?? item.callbackPlaceholder,
      240
    );
    entries.push({
      identifier,
      ...(name ? { name } : {}),
      ...(logo ? { logo } : {}),
      ...(logoDark ? { logoDark } : {}),
      ...(credentialProvider ? { credentialProvider } : {}),
      ...(flow ? { flow } : {}),
      ...(supportsCallback !== undefined ? { supportsCallback } : {}),
      ...(region ? { region } : {}),
      ...(description ? { description } : {}),
      ...(callbackHint ? { callbackHint } : {}),
      ...(callbackPlaceholder ? { callbackPlaceholder } : {}),
    });
  });
  return entries;
};

const normalizeManagementRoutes = (value: unknown): PluginManagementRoute[] | undefined => {
  if (!Array.isArray(value)) return undefined;
  const routes: PluginManagementRoute[] = [];
  for (const item of value) {
    if (!isRecord(item)) continue;
    const method = typeof item.method === 'string' ? item.method.trim().toUpperCase() : '';
    const path = typeof item.path === 'string' ? item.path.trim() : '';
    if (!method || !path) continue;
    routes.push({ method, path });
  }
  return routes;
};

const normalizeConfigField = (value: unknown): PluginConfigField | null => {
  if (!isRecord(value)) return null;
  const name = asString(value.name).trim();
  if (!name) return null;
  const enumValues = Array.isArray(value.enum_values)
    ? value.enum_values.map((item) => asString(item).trim()).filter(Boolean)
    : Array.isArray(value.enumValues)
      ? value.enumValues.map((item) => asString(item).trim()).filter(Boolean)
      : [];

  return {
    name,
    type: asString(value.type).trim() || 'string',
    enumValues,
    description: asString(value.description).trim(),
    defaultValue: value.default,
  };
};

const normalizeConfigFields = (value: unknown): PluginConfigField[] =>
  Array.isArray(value)
    ? value
        .map((item) => normalizeConfigField(item))
        .filter((field): field is PluginConfigField => Boolean(field))
    : [];

const normalizeMetadata = (value: unknown): PluginMetadata | null => {
  if (!isRecord(value)) return null;
  const name = asString(value.name).trim();
  const version = asString(value.version).trim();
  const author = asString(value.author).trim();
  const githubRepository = asString(value.github_repository ?? value.githubRepository).trim();
  const logo = asString(value.logo).trim();
  const configFields = normalizeConfigFields(value.config_fields ?? value.configFields);
  const credentialProvider = normalizePluginOAuthProvider(
    value.credential_provider ?? value.credentialProvider
  );

  if (
    !name &&
    !version &&
    !author &&
    !githubRepository &&
    !logo &&
    !credentialProvider &&
    configFields.length === 0
  ) {
    return null;
  }

  return {
    name,
    version,
    author,
    githubRepository,
    logo,
    configFields,
    ...(credentialProvider ? { credentialProvider } : {}),
  };
};

const normalizeMenu = (value: unknown): PluginMenu | null => {
  if (!isRecord(value)) return null;
  const path = asString(value.path).trim();
  const menu = asString(value.menu).trim();
  if (!path && !menu) return null;
  return {
    path,
    menu,
    description: asString(value.description).trim(),
  };
};

const normalizeMenus = (value: unknown): PluginMenu[] =>
  Array.isArray(value)
    ? value.map((item) => normalizeMenu(item)).filter((menu): menu is PluginMenu => Boolean(menu))
    : [];

const normalizePluginEntry = (value: unknown): PluginListEntry | null => {
  if (!isRecord(value)) return null;
  const id = asString(value.id).trim();
  if (!id) return null;

  const metadata = normalizeMetadata(value.metadata);
  const configFields = normalizeConfigFields(value.config_fields ?? value.configFields);
  const supportsOAuth = asBoolean(value.supports_oauth ?? value.supportsOAuth);
  const oauthProvider = normalizePluginOAuthProvider(value.oauth_provider ?? value.oauthProvider);
  const oauthProviders = normalizePluginOAuthProviders(
    value.oauth_providers ?? value.oauthProviders
  );
  const oauthProviderEntries = normalizePluginOAuthProviderEntries(
    value.oauth_provider_entries ?? value.oauthProviderEntries
  );
  const credentialProviders = normalizePluginOAuthProviders(
    value.credential_providers ?? value.credentialProviders
  );
  const credentialProvider =
    normalizePluginOAuthProvider(value.credential_provider ?? value.credentialProvider) ??
    metadata?.credentialProvider ??
    credentialProviders[0];
  const quotaProvider = normalizePluginOAuthProvider(value.quota_provider ?? value.quotaProvider);
  const hasExplicitOAuthProvider =
    hasOwn(value, 'oauth_provider') ||
    hasOwn(value, 'oauthProvider') ||
    hasOwn(value, 'oauth_providers') ||
    hasOwn(value, 'oauthProviders') ||
    hasOwn(value, 'oauth_provider_entries') ||
    hasOwn(value, 'oauthProviderEntries');
  const legacyOAuthProvider =
    supportsOAuth && !hasExplicitOAuthProvider ? normalizePluginOAuthProvider(id) : undefined;
  const resolvedOAuthProvider =
    oauthProvider ?? oauthProviders[0] ?? oauthProviderEntries[0]?.identifier ?? legacyOAuthProvider;
  const oauthProviderExplicitlyEmpty =
    hasExplicitOAuthProvider &&
    !resolvedOAuthProvider &&
    oauthProviders.length === 0 &&
    oauthProviderEntries.length === 0;

  const rawRuntimeGeneration = value.runtime_generation ?? value.runtimeGeneration;
  const runtimeGeneration =
    typeof rawRuntimeGeneration === 'number' &&
    Number.isSafeInteger(rawRuntimeGeneration) &&
    rawRuntimeGeneration > 0
      ? rawRuntimeGeneration
      : undefined;
  const rawArtifactSha256 = value.artifact_sha256 ?? value.artifactSha256;
  const trimmedArtifactSha256 = typeof rawArtifactSha256 === 'string' ? rawArtifactSha256.trim() : '';
  const artifactSha256 = SHA256_HEADER_VALUE_PATTERN.test(trimmedArtifactSha256)
    ? trimmedArtifactSha256
    : undefined;
  const fused = typeof value.fused === 'boolean' ? value.fused : undefined;
  const priority =
    typeof value.priority === 'number' && Number.isFinite(value.priority)
      ? value.priority
      : undefined;
  const managementRoutes = normalizeManagementRoutes(
    value.management_routes ?? value.managementRoutes
  );

  return {
    id,
    oauthProvider: resolvedOAuthProvider,
    ...(oauthProviders.length > 0 ? { oauthProviders } : {}),
    ...(oauthProviderEntries.length > 0 ? { oauthProviderEntries } : {}),
    ...(oauthProviderExplicitlyEmpty ? { oauthProviderExplicitlyEmpty: true } : {}),
    ...(credentialProvider ? { credentialProvider } : {}),
    ...(credentialProviders.length > 0 ? { credentialProviders } : {}),
    ...(quotaProvider ? { quotaProvider } : {}),
    ...wireEvidence(
      value,
      ['configured', 'registered', 'enabled', 'effectiveEnabled'],
      ['id', 'path'],
      isRecord(value.metadata) &&
        value.metadata.version !== undefined &&
        typeof value.metadata.version !== 'string'
        ? ['version']
        : []
    ),
    path: asString(value.path).trim(),
    configured: asBoolean(value.configured),
    registered: asBoolean(value.registered),
    enabled: value.enabled !== false,
    effectiveEnabled: asBoolean(value.effective_enabled ?? value.effectiveEnabled),
    supportsOAuth,
    logo: asString(value.logo || metadata?.logo).trim(),
    configFields: configFields.length > 0 ? configFields : (metadata?.configFields ?? []),
    menus: normalizeMenus(value.menus),
    metadata,
    ...(runtimeGeneration !== undefined ? { runtimeGeneration } : {}),
    ...(artifactSha256 ? { artifactSha256 } : {}),
    ...(fused !== undefined ? { fused } : {}),
    ...(priority !== undefined ? { priority } : {}),
    ...(managementRoutes !== undefined ? { managementRoutes } : {}),
  };
};

export const normalizePluginList = (value: unknown): PluginListResponse => {
  const source = isRecord(value) ? value : {};
  const plugins = Array.isArray(source.plugins)
    ? source.plugins
        .map((item) => normalizePluginEntry(item))
        .filter((plugin): plugin is PluginListEntry => Boolean(plugin))
    : [];

  return {
    ...listEvidence(source, plugins),
    pluginsEnabled: asBoolean(source.plugins_enabled ?? source.pluginsEnabled),
    pluginsDir: asString(source.plugins_dir ?? source.pluginsDir).trim() || 'plugins',
    plugins,
  };
};

export const hasDeclaredExtensionManifestRoute = (plugin: PluginListEntry): boolean => {
  if (
    !plugin ||
    !plugin.effectiveEnabled ||
    plugin.fused === true ||
    !isValidPluginId(plugin.id) ||
    typeof plugin.runtimeGeneration !== 'number' ||
    !Number.isSafeInteger(plugin.runtimeGeneration) ||
    plugin.runtimeGeneration <= 0 ||
    !Array.isArray(plugin.managementRoutes)
  ) {
    return false;
  }
  const expectedPath = `/v0/management/cpamp-ext/${plugin.id}/manifest`;
  return plugin.managementRoutes.some((route) => {
    if (!route || typeof route.method !== 'string' || typeof route.path !== 'string') {
      return false;
    }
    return route.method === 'GET' && route.path === expectedPath;
  });
};

export const getPluginServerOwnedProviders = (plugin: PluginListEntry): string[] => {
  if (!plugin) return [];
  const candidates: Array<string | undefined> = [
    plugin.oauthProvider,
    ...(plugin.oauthProviders ?? []),
    ...(plugin.oauthProviderEntries?.map((entry) => entry.identifier) ?? []),
    plugin.quotaProvider,
    plugin.credentialProvider,
    ...(plugin.credentialProviders ?? []),
  ];
  const seen = new Set<string>();
  const result: string[] = [];
  for (const raw of candidates) {
    const slug = normalizeProviderSlug(raw);
    if (!slug || isReservedBuiltInProvider(slug) || seen.has(slug)) continue;
    seen.add(slug);
    result.push(slug);
  }
  return result;
};

const safeParseBoundedManifestJson = (rawJsonText: string): Record<string, unknown> | null => {
  if (typeof rawJsonText !== 'string' || !rawJsonText.trim()) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(rawJsonText, (key, val) =>
      key && FORBIDDEN_OBJECT_KEYS.has(key) ? undefined : val
    );
  } catch {
    return null;
  }
  if (!isRecord(parsed)) return null;

  let totalKeys = 0;
  let totalNodes = 0;
  const stack: Array<{ node: unknown; depth: number }> = [{ node: parsed, depth: 1 }];
  while (stack.length > 0) {
    const current = stack.pop()!;
    totalNodes += 1;
    if (totalNodes > MAX_PLUGIN_MANIFEST_JSON_NODES) return null;
    if (current.depth > MAX_PLUGIN_MANIFEST_JSON_DEPTH) return null;
    const { node } = current;
    if (Array.isArray(node)) {
      for (let index = 0; index < node.length; index += 1) {
        const item = node[index];
        if (item !== null && typeof item === 'object') {
          stack.push({ node: item, depth: current.depth + 1 });
        } else {
          totalNodes += 1;
          if (totalNodes > MAX_PLUGIN_MANIFEST_JSON_NODES) return null;
        }
      }
    } else if (isRecord(node)) {
      const keys = Object.keys(node);
      totalKeys += keys.length;
      if (totalKeys > MAX_PLUGIN_MANIFEST_JSON_KEYS) return null;
      for (const key of keys) {
        if (FORBIDDEN_OBJECT_KEYS.has(key)) return null;
        const child = node[key];
        if (child !== null && typeof child === 'object') {
          stack.push({ node: child, depth: current.depth + 1 });
        }
      }
    }
  }
  return parsed;
};

const sanitizeManifestUi = (rawUi: unknown): PluginExtensionUiConfig | undefined => {
  if (!isRecord(rawUi)) return undefined;
  const nativeKit = typeof rawUi.nativeKit === 'boolean' ? rawUi.nativeKit : undefined;
  const shell: 'full-bleed' | 'contained' | undefined =
    rawUi.shell === 'full-bleed' || rawUi.shell === 'contained' ? rawUi.shell : undefined;
  if (nativeKit === undefined && shell === undefined) return undefined;
  return {
    ...(nativeKit !== undefined ? { nativeKit } : {}),
    ...(shell !== undefined ? { shell } : {}),
  };
};

const sanitizeManifestProviderMeta = (
  pluginId: string,
  rawMeta: Record<string, unknown>
): PluginExtensionProviderMeta => {
  const name = sanitizePlainPluginText(rawMeta.name, 64);
  const locales = normalizeLocaleEntriesMap(rawMeta.locales);
  const logo =
    typeof rawMeta.logo === 'string' && isOwnedPluginImageSource(pluginId, rawMeta.logo)
      ? rawMeta.logo.trim()
      : '';
  const logoDark =
    typeof rawMeta.logoDark === 'string' && isOwnedPluginImageSource(pluginId, rawMeta.logoDark)
      ? rawMeta.logoDark.trim()
      : '';

  let oauth: PluginExtensionOAuthMeta | undefined;
  if (isRecord(rawMeta.oauth)) {
    const rawOAuth = rawMeta.oauth;
    const flow: 'browser' | 'device' | undefined =
      rawOAuth.flow === 'browser' || rawOAuth.flow === 'device' ? rawOAuth.flow : undefined;
    const region = sanitizePlainPluginText(rawOAuth.region, 32);
    const supportsCallback =
      typeof rawOAuth.supportsCallback === 'boolean' ? rawOAuth.supportsCallback : undefined;
    const description = sanitizeTextOrLocaleMap(rawOAuth.description, 240);
    const callbackHint = sanitizeTextOrLocaleMap(rawOAuth.callbackHint, 240);
    const callbackPlaceholder = sanitizeTextOrLocaleMap(rawOAuth.callbackPlaceholder, 240);
    if (
      flow !== undefined ||
      region ||
      supportsCallback !== undefined ||
      description !== undefined ||
      callbackHint !== undefined ||
      callbackPlaceholder !== undefined
    ) {
      oauth = {
        ...(flow !== undefined ? { flow } : {}),
        ...(region ? { region } : {}),
        ...(supportsCallback !== undefined ? { supportsCallback } : {}),
        ...(description !== undefined ? { description } : {}),
        ...(callbackHint !== undefined ? { callbackHint } : {}),
        ...(callbackPlaceholder !== undefined ? { callbackPlaceholder } : {}),
      };
    }
  }

  return {
    ...(name ? { name } : {}),
    ...(locales ? { locales } : {}),
    ...(logo ? { logo } : {}),
    ...(logoDark ? { logoDark } : {}),
    ...(oauth ? { oauth } : {}),
  };
};

export const parsePluginExtensionManifest = (
  plugin: PluginListEntry,
  rawJsonText: string
): PluginExtensionManifest | null => {
  if (!plugin || !isValidPluginId(plugin.id)) return null;
  const parsed = safeParseBoundedManifestJson(rawJsonText);
  if (!parsed || parsed.schemaVersion !== 1) return null;

  const ownedProviders = getPluginServerOwnedProviders(plugin);
  const ownedSet = new Set(ownedProviders);

  const ui = sanitizeManifestUi(parsed.ui);
  const locales = normalizeLocaleEntriesMap(parsed.locales);

  let providers: Record<string, PluginExtensionProviderMeta> | undefined;
  if (isRecord(parsed.providers)) {
    const sanitizedProviders = Object.create(null) as Record<string, PluginExtensionProviderMeta>;
    for (const [rawKey, rawMeta] of Object.entries(parsed.providers)) {
      if (!isRecord(rawMeta)) continue;
      const slug = normalizeProviderSlug(rawKey);
      if (!slug || !ownedSet.has(slug) || isReservedBuiltInProvider(slug)) continue;
      if (hasOwn(sanitizedProviders, slug) && rawKey !== slug) continue;
      sanitizedProviders[slug] = sanitizeManifestProviderMeta(plugin.id, rawMeta);
    }
    if (Object.keys(sanitizedProviders).length > 0) {
      providers = sanitizedProviders;
    }
  }

  let drawerTabs: PluginExtensionDrawerTab[] | undefined;
  if (Array.isArray(parsed.drawerTabs)) {
    const seenTabIds = new Set<string>();
    const acceptedTabs: PluginExtensionDrawerTab[] = [];
    for (const rawTab of parsed.drawerTabs) {
      if (acceptedTabs.length >= MAX_PLUGIN_DRAWER_TABS) break;
      if (!isRecord(rawTab)) continue;
      if (rawTab.target !== 'account-detail') continue;
      const id = typeof rawTab.id === 'string' ? rawTab.id.trim() : '';
      if (!id || !DRAWER_TAB_ID_PATTERN.test(id) || seenTabIds.has(id)) continue;
      const entry = typeof rawTab.entry === 'string' ? rawTab.entry.trim() : '';
      if (!isOwnedPluginDocumentPath(plugin.id, entry)) continue;

      let tabProviders: string[];
      if (
        rawTab.providers === undefined ||
        rawTab.providers === null ||
        (Array.isArray(rawTab.providers) && rawTab.providers.length === 0)
      ) {
        tabProviders = [...ownedProviders];
      } else if (Array.isArray(rawTab.providers)) {
        const seenTabProviders = new Set<string>();
        tabProviders = [];
        for (const candidate of rawTab.providers) {
          const slug = normalizeProviderSlug(candidate);
          if (
            !slug ||
            !ownedSet.has(slug) ||
            isReservedBuiltInProvider(slug) ||
            seenTabProviders.has(slug)
          ) {
            continue;
          }
          seenTabProviders.add(slug);
          tabProviders.push(slug);
        }
      } else {
        continue;
      }
      if (tabProviders.length === 0) continue;

      const label = sanitizeTextOrLocaleMap(rawTab.label, 32);
      if (!label) continue;

      const order =
        typeof rawTab.order === 'number' && Number.isFinite(rawTab.order) ? rawTab.order : 0;

      seenTabIds.add(id);
      acceptedTabs.push({
        id,
        target: 'account-detail',
        providers: tabProviders,
        label,
        entry,
        order,
      });
    }
    if (acceptedTabs.length > 0) {
      drawerTabs = acceptedTabs;
    }
  }

  return {
    schemaVersion: 1,
    ...(ui ? { ui } : {}),
    ...(locales ? { locales } : {}),
    ...(providers ? { providers } : {}),
    ...(drawerTabs ? { drawerTabs } : {}),
  };
};

const parseValidNonNegativeContentLength = (
  headerValue: string | null | undefined
): number | null => {
  if (typeof headerValue !== 'string') return null;
  const trimmed = headerValue.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed < 0) return null;
  return parsed;
};

const readBoundedManifestText = async (
  response: Response,
  maxBytes: number
): Promise<string | null> => {
  const contentLength = parseValidNonNegativeContentLength(
    response.headers?.get?.('content-length')
  );
  if (contentLength !== null && contentLength > maxBytes) {
    void response.body?.cancel?.().catch(() => {});
    return null;
  }
  const body = response.body;
  if (body && typeof body.getReader === 'function') {
    const reader = body.getReader();
    const chunks: Uint8Array[] = [];
    let totalBytes = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value) continue;
        const rawChunk: unknown = value;
        let chunk: Uint8Array;
        if (rawChunk instanceof Uint8Array) {
          chunk = rawChunk;
        } else if (ArrayBuffer.isView(rawChunk)) {
          chunk = new Uint8Array(rawChunk.buffer, rawChunk.byteOffset, rawChunk.byteLength);
        } else if (rawChunk instanceof ArrayBuffer) {
          chunk = new Uint8Array(rawChunk);
        } else {
          await reader.cancel().catch(() => {});
          return null;
        }
        totalBytes += chunk.byteLength;
        if (totalBytes > maxBytes) {
          await reader.cancel().catch(() => {});
          return null;
        }
        chunks.push(chunk);
      }
    } finally {
      try {
        reader.releaseLock?.();
      } catch {
        // Ignore if reader was already released or cancelled.
      }
    }
    const merged = new Uint8Array(totalBytes);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    return new TextDecoder('utf-8', { fatal: false }).decode(merged);
  }

  if (contentLength === null) {
    void response.body?.cancel?.().catch(() => {});
    return null;
  }

  if (typeof response.arrayBuffer === 'function') {
    const buffer = await response.arrayBuffer();
    if (buffer.byteLength > maxBytes) return null;
    const text = new TextDecoder('utf-8', { fatal: false }).decode(new Uint8Array(buffer));
    if (new TextEncoder().encode(text).byteLength > maxBytes) return null;
    return text;
  }

  if (typeof response.text === 'function') {
    const text = await response.text();
    if (new TextEncoder().encode(text).byteLength > maxBytes) return null;
    return text;
  }

  return null;
};

const normalizePluginConfig = (value: unknown): PluginConfigObject =>
  isRecord(value) ? { ...value } : {};

export const normalizePluginDeleteResult = (value: unknown): PluginDeleteResult => {
  const source = isRecord(value) ? value : {};
  return {
    ...wireEvidence(
      source,
      ['fileDeleted', 'configuredRemoved', 'restartRequired'],
      ['status', 'id', 'path']
    ),
    status: asString(source.status).trim(),
    id: asString(source.id).trim(),
    path: asString(source.path).trim(),
    fileDeleted: asBoolean(source.file_deleted ?? source.fileDeleted),
    configuredRemoved: asBoolean(source.configured_removed ?? source.configuredRemoved),
    restartRequired: asBoolean(source.restart_required ?? source.restartRequired),
  };
};

const CPAMP_ADAPTATION_TIERS: Record<string, PluginAdaptationTier> = {
  native: 'native',
  compatible: 'compatible',
};
const MAX_CPAMP_ADAPTATION_CAPABILITIES = 32;
const MAX_CPAMP_ADAPTATION_CAPABILITY_LENGTH = 48;

const normalizeCpampAdaptation = (value: unknown): PluginCPAMPAdaptation | undefined => {
  if (!isRecord(value)) return undefined;
  const rawTier = asString(value.tier).trim();
  const tier = CPAMP_ADAPTATION_TIERS[rawTier];
  if (!tier) return undefined;
  const capabilities: string[] = [];
  const seen = new Set<string>();
  if (Array.isArray(value.capabilities)) {
    for (const item of value.capabilities) {
      if (capabilities.length >= MAX_CPAMP_ADAPTATION_CAPABILITIES) break;
      if (typeof item !== 'string') continue;
      const capability = item
        .trim()
        .slice(0, MAX_CPAMP_ADAPTATION_CAPABILITY_LENGTH);
      if (!capability || seen.has(capability)) continue;
      seen.add(capability);
      capabilities.push(capability);
    }
  }
  const notes = sanitizePlainPluginText(value.notes, 240);
  return {
    tier,
    capabilities,
    verifiedVersion: asString(value.verified_version ?? value.verifiedVersion).trim(),
    minCpampVersion: asString(value.min_cpamp_version ?? value.minCpampVersion).trim(),
    minCpaVersion: asString(value.min_cpa_version ?? value.minCpaVersion).trim(),
    verifiedAt: asString(value.verified_at ?? value.verifiedAt).trim(),
    ...(notes ? { notes } : {}),
  };
};

export const normalizePluginStoreSourceStatus = (
  value: unknown
): PluginStoreSourceStatus | null => {
  if (!isRecord(value)) return null;
  const rawMode = asString(value.mode).trim().toLowerCase();
  if (!rawMode) return null;
  const reason = asString(value.reason).trim();
  return {
    mode: rawMode,
    managed: asBoolean(value.managed),
    editable: asBoolean(value.editable),
    preference: asBoolean(value.preference),
    configured: asBoolean(value.configured),
    sourceUrl: asString(value.source_url ?? value.sourceUrl).trim(),
    sourceName: asString(value.source_name ?? value.sourceName).trim(),
    ...(reason ? { reason } : {}),
  };
};

const normalizeStoreEntry = (value: unknown): PluginStoreEntry | null => {
  if (!isRecord(value)) return null;
  const id = asString(value.id).trim();
  if (!id) return null;

  const cpampAdaptation = normalizeCpampAdaptation(
    value.cpamp_adaptation ?? value.cpampAdaptation
  );

  const tags = Array.isArray(value.tags)
    ? value.tags.map((item) => asString(item).trim()).filter(Boolean)
    : [];
  const platforms = Array.isArray(value.platforms)
    ? (value.platforms
        .map((item): PluginStorePlatform | null => {
          if (!isRecord(item)) return null;
          const goos = asString(item.goos).trim();
          const goarch = asString(item.goarch).trim();
          return goos || goarch ? { goos, goarch } : null;
        })
        .filter(Boolean) as PluginStorePlatform[])
    : [];
  const locales = normalizeLocaleEntriesMap(value.locales);
  const installedSourceId = asString(
    value.installed_source_id ?? value.installedSourceId
  ).trim();
  const installSourceStatus = asString(
    value.install_source_status ?? value.installSourceStatus
  )
    .trim()
    .toLowerCase();
  const rawLogoToken = asString(value.logo_token ?? value.logoToken)
    .trim()
    .toLowerCase();

  return {
    storeId: asString(value.store_id ?? value.storeId).trim(),
    sourceId: asString(value.source_id ?? value.sourceId).trim(),
    sourceName: asString(value.source_name ?? value.sourceName).trim(),
    sourceUrl: asString(value.source_url ?? value.sourceUrl).trim(),
    id,
    name: asString(value.name).trim(),
    description: asString(value.description).trim(),
    author: asString(value.author).trim(),
    version: asString(value.version).trim(),
    repository: asString(value.repository).trim(),
    installType: asString(value.install_type ?? value.installType).trim(),
    authRequired: asBoolean(value.auth_required ?? value.authRequired),
    authConfigured: asBoolean(value.auth_configured ?? value.authConfigured),
    platforms,
    logo: asString(value.logo).trim(),
    ...(STORE_LOGO_TOKEN_PATTERN.test(rawLogoToken) ? { logoToken: rawLogoToken } : {}),
    homepage: asString(value.homepage).trim(),
    license: asString(value.license).trim(),
    tags,
    ...(locales ? { locales } : {}),
    ...(value.is_cpamp !== undefined || value.isCpamp !== undefined
      ? { isCpamp: asBoolean(value.is_cpamp ?? value.isCpamp) }
      : {}),
    ...(value.is_cpamp_repository !== undefined || value.isCpampRepository !== undefined
      ? { isCpampRepository: asBoolean(value.is_cpamp_repository ?? value.isCpampRepository) }
      : {}),
    ...(cpampAdaptation ? { cpampAdaptation } : {}),
    ...wireEvidence(
      value,
      ['installed', 'configured', 'registered', 'enabled', 'effectiveEnabled'],
      ['id', 'path', 'sourceId', 'installType', 'repository'],
      [],
      ['storeId', 'version', 'sourceUrl', 'installedVersion', 'installedSourceId', 'installSourceStatus']
    ),
    installed: asBoolean(value.installed),
    installedVersion: asString(value.installed_version ?? value.installedVersion).trim(),
    ...(installedSourceId ? { installedSourceId } : {}),
    ...(installSourceStatus ? { installSourceStatus } : {}),
    path: asString(value.path).trim(),
    configured: asBoolean(value.configured),
    registered: asBoolean(value.registered),
    enabled: asBoolean(value.enabled),
    effectiveEnabled: asBoolean(value.effective_enabled ?? value.effectiveEnabled),
    updateAvailable: asBoolean(value.update_available ?? value.updateAvailable),
  };
};

const normalizeStoreSource = (value: unknown): PluginStoreSource | null => {
  if (!isRecord(value)) return null;
  const id = asString(value.id).trim();
  const url = asString(value.url).trim();
  if (!id && !url) return null;
  return {
    id,
    name: asString(value.name).trim(),
    url,
    ...wireEvidence(value, [], [], [], ['id', 'url']),
    ...(value.is_cpamp !== undefined || value.isCpamp !== undefined
      ? { isCpamp: asBoolean(value.is_cpamp ?? value.isCpamp) }
      : {}),
  };
};

const normalizeStoreSources = (value: unknown): PluginStoreSource[] =>
  Array.isArray(value)
    ? value
        .map((item) => normalizeStoreSource(item))
        .filter((source): source is PluginStoreSource => Boolean(source))
    : [];

const normalizeStoreSourceError = (value: unknown): PluginStoreSourceError | null => {
  if (!isRecord(value)) return null;
  const message = asString(value.message).trim();
  const sourceId = asString(value.source_id ?? value.sourceId).trim();
  const sourceUrl = asString(value.source_url ?? value.sourceUrl).trim();
  if (!message && !sourceId && !sourceUrl) return null;
  return {
    sourceId,
    sourceName: asString(value.source_name ?? value.sourceName).trim(),
    sourceUrl,
    message,
    ...(value.is_cpamp !== undefined || value.isCpamp !== undefined
      ? { isCpamp: asBoolean(value.is_cpamp ?? value.isCpamp) }
      : {}),
  };
};

const normalizeStoreSourceErrors = (value: unknown): PluginStoreSourceError[] =>
  Array.isArray(value)
    ? value
        .map((item) => normalizeStoreSourceError(item))
        .filter((sourceError): sourceError is PluginStoreSourceError => Boolean(sourceError))
    : [];

export const normalizePluginStoreList = (value: unknown): PluginStoreResponse => {
  const source = isRecord(value) ? value : {};
  const plugins = Array.isArray(source.plugins)
    ? source.plugins
        .map((item) => normalizeStoreEntry(item))
        .filter((plugin): plugin is PluginStoreEntry => Boolean(plugin))
    : [];

  return {
    ...listEvidence(source, plugins),
    pluginsEnabled: asBoolean(source.plugins_enabled ?? source.pluginsEnabled),
    pluginsDir: asString(source.plugins_dir ?? source.pluginsDir).trim() || 'plugins',
    sources: normalizeStoreSources(source.sources),
    sourceErrors: normalizeStoreSourceErrors(source.source_errors ?? source.sourceErrors),
    plugins,
  };
};

export const normalizePluginStoreInstallResult = (value: unknown): PluginStoreInstallResult => {
  const source = isRecord(value) ? value : {};
  return {
    ...wireEvidence(
      source,
      ['pluginsEnabled', 'restartRequired'],
      ['status', 'id', 'sourceId', 'installType', 'version', 'path'],
      [],
      ['sourceUrl']
    ),
    status: asString(source.status).trim(),
    sourceId: asString(source.source_id ?? source.sourceId).trim(),
    sourceName: asString(source.source_name ?? source.sourceName).trim(),
    sourceUrl: asString(source.source_url ?? source.sourceUrl).trim(),
    id: asString(source.id).trim(),
    version: asString(source.version).trim(),
    installType: asString(source.install_type ?? source.installType).trim(),
    path: asString(source.path).trim(),
    pluginsEnabled: asBoolean(source.plugins_enabled ?? source.pluginsEnabled),
    restartRequired: asBoolean(source.restart_required ?? source.restartRequired),
  };
};

export interface PluginStoreInstallOptions {
  sourceId?: string;
  version?: string;
  requestScope?: ApiClientRequestScope;
}

const resolveRequestScope = (
  requestScope?: ApiClientRequestScope
): ApiClientRequestScope | undefined =>
  requestScope ??
  (typeof apiClient.getConnectionScope === 'function'
    ? apiClient.getConnectionScope()
    : undefined);

const readPluginConfigForNullPatchV8 = async (
  v8ConfigPath: string,
  requestScope?: ApiClientRequestScope
): Promise<{ supported: true; current: PluginConfigObject; etag?: string } | { supported: false }> => {
  const v8Config = requestScope
    ? createScopedV8ApiRequestConfig(requestScope)
    : withV8RequestConfig();
  try {
    if (typeof apiClient.getRaw === 'function') {
      const response = await apiClient.getRaw<unknown>(v8ConfigPath, v8Config);
      return {
        supported: true,
        current: normalizePluginConfig(response.data),
        etag: readResponseEtag(response.headers),
      };
    }
    const data = await apiClient.get<unknown>(v8ConfigPath, v8Config);
    return {
      supported: true,
      current: normalizePluginConfig(data),
    };
  } catch (error) {
    await normalizeV8FallbackErrorPayload(error);
    if (isOmittedV8ConfigLeafError(error)) {
      return {
        supported: true,
        current: {},
        etag: readErrorEtag(error),
      };
    }
    if (isSafeV8FallbackError(error, { isConfigLeaf: true })) {
      return { supported: false };
    }
    throw error;
  }
};

export const pluginsApi = {
  async list(
    requestScope?: ApiClientRequestScope,
    options?: { signal?: AbortSignal }
  ): Promise<PluginListResponse> {
    const scope = resolveRequestScope(requestScope);
    const baseConfig = scope ? createScopedApiRequestConfig(scope) : undefined;
    const config = options?.signal
      ? { ...(baseConfig ?? {}), signal: options.signal }
      : baseConfig;
    const data = await v8FirstGet('/plugins', '/plugins', config);
    return normalizePluginList(data);
  },

  updateEnabled: (id: string, enabled: boolean, requestScope?: ApiClientRequestScope) => {
    const encodedId = encodeURIComponent(id);
    const scope = resolveRequestScope(requestScope);
    return v8FirstPatch(
      `/config/plugins/configs/${encodedId}`,
      `/plugins/${encodedId}/enabled`,
      { enabled },
      { enabled },
      scope ? createScopedApiRequestConfig(scope) : undefined,
      { isConfigLeaf: true }
    );
  },

  async deletePlugin(
    id: string,
    requestScope?: ApiClientRequestScope
  ): Promise<PluginDeleteResult> {
    const encodedId = encodeURIComponent(id);
    const scope = resolveRequestScope(requestScope);
    const data = await v8FirstDelete(
      `/plugins/${encodedId}`,
      `/plugins/${encodedId}`,
      scope ? createScopedApiRequestConfig(scope) : undefined
    );
    return normalizePluginDeleteResult(data);
  },

  async getConfig(id: string, requestScope?: ApiClientRequestScope): Promise<PluginConfigObject> {
    const encodedId = encodeURIComponent(id);
    const scope = resolveRequestScope(requestScope);
    const data = await v8FirstGet(
      `/config/plugins/configs/${encodedId}`,
      `/plugins/${encodedId}/config`,
      scope ? createScopedApiRequestConfig(scope) : undefined,
      { isConfigLeaf: true, omittedConfigLeafValue: {} }
    );
    return normalizePluginConfig(data);
  },

  putConfig: (id: string, config: PluginConfigObject, requestScope?: ApiClientRequestScope) => {
    const encodedId = encodeURIComponent(id);
    const scope = resolveRequestScope(requestScope);
    return v8FirstPut(
      `/config/plugins/configs/${encodedId}`,
      `/plugins/${encodedId}/config`,
      config,
      config,
      scope ? createScopedApiRequestConfig(scope) : undefined,
      { isConfigLeaf: true }
    );
  },

  async patchConfig(
    id: string,
    patch: PluginConfigObject,
    requestScope?: ApiClientRequestScope
  ) {
    const encodedId = encodeURIComponent(id);
    const v8ConfigPath = `/config/plugins/configs/${encodedId}`;
    const v0ConfigPath = `/plugins/${encodedId}/config`;
    const scope = resolveRequestScope(requestScope);
    const hasNullRemoval = Object.values(patch).some((value) => value === null);

    if (!hasNullRemoval) {
      return v8FirstPatch(
        v8ConfigPath,
        v0ConfigPath,
        patch,
        patch,
        scope ? createScopedApiRequestConfig(scope) : undefined,
        { isConfigLeaf: true }
      );
    }

    // CPA ConfigV8 PATCH retains null literals, whereas v0 PATCH removes null keys.
    const state = await readPluginConfigForNullPatchV8(v8ConfigPath, scope);
    if (!state.supported) {
      return scope
        ? apiClient.patch(v0ConfigPath, patch, createScopedApiRequestConfig(scope))
        : apiClient.patch(v0ConfigPath, patch);
    }

    const nextConfig: PluginConfigObject = { ...state.current };
    for (const [key, value] of Object.entries(patch)) {
      if (value === null || value === undefined) {
        delete nextConfig[key];
      } else {
        nextConfig[key] = value;
      }
    }

    const basePutConfig = scope
      ? createScopedV8ApiRequestConfig(scope)
      : withV8RequestConfig();
    const putConfig: ScopedApiRequestConfig = state.etag
      ? {
          ...basePutConfig,
          headers: {
            ...(basePutConfig.headers ?? {}),
            'If-Match': state.etag,
          },
        }
      : basePutConfig;
    return apiClient.put(v8ConfigPath, nextConfig, putConfig);
  },

  async fetchQuota(
    pluginId: string,
    authIndex: string,
    requestScope?: ApiClientRequestScope
  ): Promise<unknown> {
    const trimmedPluginId = pluginId.trim();
    const trimmedAuthIndex = authIndex.trim();
    const scope = resolveRequestScope(requestScope);
    const config: ScopedApiRequestConfig = scope
      ? createScopedV8ApiRequestConfig(scope)
      : { cpampV8Namespace: true };
    return apiClient.post(
      `/plugins/${encodeURIComponent(trimmedPluginId)}/quota`,
      { auth_index: trimmedAuthIndex },
      config
    );
  },

  async getExtensionManifest(
    plugin: PluginListEntry,
    options?: { signal?: AbortSignal; requestScope?: ApiClientRequestScope }
  ): Promise<PluginExtensionManifestFetchResult> {
    if (!hasDeclaredExtensionManifestRoute(plugin)) {
      return { status: 'absent' };
    }

    const scope =
      options?.requestScope ??
      (typeof apiClient.getConnectionScope === 'function'
        ? apiClient.getConnectionScope()
        : { apiBase: '', managementKey: '' });
    const v8Base = options?.requestScope
      ? computeV8ApiUrl(options.requestScope.apiBase)
      : String(scope.apiBase ?? '')
          .trim()
          .replace(/\/+$/, '')
          .replace(/\/v0\/management$/i, '/v8/management');
    const resourcePath = `/plugin-routes/${plugin.id}/cpamp-ext/${plugin.id}/manifest`;

    try {
      assertPanelManagementTarget(v8Base, resourcePath);
    } catch {
      return { status: 'error' };
    }

    const managementKey = typeof scope.managementKey === 'string' ? scope.managementKey : '';
    if (managementKey && !isValidHeaderCredentialValue(managementKey)) {
      return { status: 'error' };
    }

    const externalSignal = options?.signal;
    if (externalSignal?.aborted) {
      return { status: 'error' };
    }

    const controller = new AbortController();
    const onExternalAbort = () => controller.abort(externalSignal?.reason);
    externalSignal?.addEventListener('abort', onExternalAbort, { once: true });
    const timer = setTimeout(() => controller.abort(), PLUGIN_MANIFEST_TIMEOUT_MS);

    try {
      const headers: Record<string, string> = {
        Accept: 'application/json',
        'X-CPA-Plugin-Generation': String(plugin.runtimeGeneration),
      };
      if (plugin.artifactSha256 && SHA256_HEADER_VALUE_PATTERN.test(plugin.artifactSha256)) {
        headers['X-CPA-Plugin-SHA256'] = plugin.artifactSha256;
      }
      if (managementKey) {
        headers.Authorization = `Bearer ${managementKey}`;
      }

      const credentials: RequestCredentials = shouldSendSameOriginEdgeAuthCookies(
        resourcePath,
        v8Base
      )
        ? 'same-origin'
        : 'omit';

      const response = await fetch(`${v8Base}${resourcePath}`, {
        method: 'GET',
        headers,
        credentials,
        redirect: 'error',
        cache: 'no-store',
        signal: controller.signal,
      });

      if (isRedirectResponse(response)) {
        void response.body?.cancel?.().catch(() => {});
        return { status: 'error' };
      }

      if (response.status === 401 || response.status === 403) {
        void response.body?.cancel?.().catch(() => {});
        return { status: 'unauthorized', httpStatus: response.status };
      }

      if (response.status === 404 || response.status === 405) {
        void response.body?.cancel?.().catch(() => {});
        return { status: 'absent' };
      }

      const rawContentType = (response.headers?.get?.('content-type') ?? '').trim().toLowerCase();
      const mediaType = rawContentType.split(';')[0]?.trim() ?? '';
      const isJsonContentType = mediaType === 'application/json';

      if (response.status === 409) {
        if (!isJsonContentType) {
          void response.body?.cancel?.().catch(() => {});
          return { status: 'error' };
        }
        const bodyText = await readBoundedManifestText(response, MAX_PLUGIN_MANIFEST_BYTES);
        if (!bodyText) return { status: 'error' };
        const payload = safeParseBoundedManifestJson(bodyText);
        const code =
          typeof payload?.error === 'string'
            ? payload.error
            : typeof payload?.code === 'string'
              ? payload.code
              : '';
        return code === 'plugin_generation_mismatch' || code === 'plugin_artifact_mismatch'
          ? { status: 'generation_mismatch' }
          : { status: 'error' };
      }

      if (!response.ok || !isJsonContentType) {
        void response.body?.cancel?.().catch(() => {});
        return { status: 'error' };
      }

      const bodyText = await readBoundedManifestText(response, MAX_PLUGIN_MANIFEST_BYTES);
      if (bodyText === null) return { status: 'error' };
      const manifest = parsePluginExtensionManifest(plugin, bodyText);
      return manifest ? { status: 'ok', manifest } : { status: 'error' };
    } catch {
      return { status: 'error' };
    } finally {
      clearTimeout(timer);
      externalSignal?.removeEventListener('abort', onExternalAbort);
    }
  },
};

const MAX_STORE_SOURCE_ERROR_PAYLOAD_BYTES = 16 * 1024;

/**
 * Parses a bounded structured JSON error body (`{ code, field, message,
 * error }`) from a non-2xx store source response, mirroring the attachment
 * shape used by `client.ts` so callers can read `details.message` and the
 * machine `code` uniformly.
 */
const parseBoundedStoreSourceErrorBody = async (
  response: Response
): Promise<Record<string, unknown> | null> => {
  try {
    const text = await readBoundedManifestText(response, MAX_STORE_SOURCE_ERROR_PAYLOAD_BYTES);
    if (text === null) return null;
    const trimmed = text.trim();
    if (!trimmed.startsWith('{')) return null;
    const parsed: unknown = JSON.parse(trimmed);
    return isRecord(parsed) ? parsed : null;
  } catch {
    void response.body?.cancel?.().catch(() => {});
    return null;
  }
};

const bytesToBase64 = (bytes: Uint8Array): string => {
  let binary = '';
  for (let offset = 0; offset < bytes.length; offset += STORE_LOGO_BASE64_CHUNK_SIZE) {
    const chunk = bytes.subarray(offset, offset + STORE_LOGO_BASE64_CHUNK_SIZE);
    binary += String.fromCharCode.apply(null, Array.from(chunk));
  }
  return btoa(binary);
};

const readBoundedStoreLogoBytes = async (
  response: Response,
  maxBytes: number
): Promise<Uint8Array | null> => {
  const contentLength = parseValidNonNegativeContentLength(
    response.headers?.get?.('content-length')
  );
  if (contentLength !== null && contentLength > maxBytes) {
    void response.body?.cancel?.().catch(() => {});
    return null;
  }
  const body = response.body;
  if (body && typeof body.getReader === 'function') {
    const reader = body.getReader();
    const chunks: Uint8Array[] = [];
    let totalBytes = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value) continue;
        const rawChunk: unknown = value;
        let chunk: Uint8Array;
        if (rawChunk instanceof Uint8Array) {
          chunk = rawChunk;
        } else if (ArrayBuffer.isView(rawChunk)) {
          chunk = new Uint8Array(rawChunk.buffer, rawChunk.byteOffset, rawChunk.byteLength);
        } else if (rawChunk instanceof ArrayBuffer) {
          chunk = new Uint8Array(rawChunk);
        } else {
          await reader.cancel().catch(() => {});
          return null;
        }
        totalBytes += chunk.byteLength;
        if (totalBytes > maxBytes) {
          await reader.cancel().catch(() => {});
          return null;
        }
        chunks.push(chunk);
      }
    } finally {
      try {
        reader.releaseLock?.();
      } catch {
        // Ignore if reader was already released or cancelled.
      }
    }
    if (totalBytes === 0) return null;
    const merged = new Uint8Array(totalBytes);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    return merged;
  }

  if (typeof response.arrayBuffer === 'function') {
    const buffer = await response.arrayBuffer();
    if (buffer.byteLength === 0 || buffer.byteLength > maxBytes) return null;
    return new Uint8Array(buffer);
  }

  void response.body?.cancel?.().catch(() => {});
  return null;
};

async function buildCpampSourceError(response: Response): Promise<Error> {
  const body = await parseBoundedStoreSourceErrorBody(response);
  const rawMessage = typeof body?.message === 'string' ? body.message.trim() : '';
  const rawCode =
    typeof body?.code === 'string'
      ? body.code.trim()
      : typeof body?.error === 'string'
        ? body.error.trim()
        : '';
  const field = typeof body?.field === 'string' ? body.field.trim() : '';
  const message =
    rawMessage || rawCode || `Plugin store source update failed with status ${response.status}`;
  const details = body ? { ...body, ...(field ? { field } : {}) } : undefined;
  return Object.assign(new Error(message), {
    status: response.status,
    ...(rawCode ? { code: rawCode } : {}),
    ...(details ? { details } : {}),
  });
}

export const pluginStoreApi = {
  async list(requestScope?: ApiClientRequestScope): Promise<PluginStoreResponse> {
    const scope = resolveRequestScope(requestScope);
    const data = await v8FirstGet(
      '/plugins/store',
      '/plugin-store',
      scope ? createScopedApiRequestConfig(scope) : undefined
    );
    return normalizePluginStoreList(data);
  },

  /** Canonical Full Web control URL derived strictly from `apiBase`. Panel Lite's
   * direct CPA scope (`https://cpa/...`) never ends in `/api/v2/cpamp`, and an
   * `external_panel` session must never reach the Full Web endpoint, so callers
   * skip the network request entirely unless both conditions hold. */
  resolveCpampSourceStatusUrl(
    requestScope?: ApiClientRequestScope,
    sessionMode: string = ''
  ): string {
    if (sessionMode !== 'manager_embedded') {
      return '';
    }
    const scope = resolveRequestScope(requestScope);
    const apiBase = String(scope?.apiBase ?? '')
      .trim()
      .replace(/\/+$/, '');
    if (!apiBase || !/\/api\/v2\/cpamp$/i.test(apiBase)) {
      return '';
    }
    return `${apiBase.replace(/\/cpamp$/i, '')}/plugins/store-source`;
  },

  async getCpampSourceStatus(
    requestScope?: ApiClientRequestScope,
    options?: { sessionMode?: string }
  ): Promise<PluginStoreSourceStatus | null> {
    const sessionMode = options?.sessionMode ?? '';
    if (sessionMode !== 'manager_embedded') return null;
    const endpoint = pluginStoreApi.resolveCpampSourceStatusUrl(requestScope, sessionMode);
    if (!endpoint) return null;
    const scope = resolveRequestScope(requestScope);
    const managementKey = typeof scope?.managementKey === 'string' ? scope.managementKey : '';
    if (managementKey && !isValidHeaderCredentialValue(managementKey)) {
      return null;
    }
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (managementKey) headers.Authorization = `Bearer ${managementKey}`;
    try {
      const response = await fetch(endpoint, {
        method: 'GET',
        headers,
        credentials: 'same-origin',
        cache: 'no-store',
        redirect: 'error',
      });
      if (isRedirectResponse(response)) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      if (response.status === 404 || response.status === 405) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      if (!response.ok) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      const payload = (await response.json()) as unknown;
      return normalizePluginStoreSourceStatus(payload);
    } catch {
      return null;
    }
  },

  /** Canonical Full Web store-logo URL derived strictly from `apiBase` and a
   * 32-hex token. Only `manager_embedded` sessions may reach the Full Web
   * endpoint; Panel Lite's direct CPA scope and every other session mode
   * resolve to an empty string so callers skip the network request. */
  resolveStoreLogoUrl(
    token: string,
    requestScope?: ApiClientRequestScope,
    sessionMode: string = ''
  ): string {
    if (sessionMode !== 'manager_embedded') {
      return '';
    }
    const normalized = typeof token === 'string' ? token.trim() : '';
    if (!STORE_LOGO_TOKEN_PATTERN.test(normalized)) {
      return '';
    }
    const scope = resolveRequestScope(requestScope);
    const apiBase = String(scope?.apiBase ?? '')
      .trim()
      .replace(/\/+$/, '');
    if (!apiBase || !/\/api\/v2\/cpamp$/i.test(apiBase)) {
      return '';
    }
    return `${apiBase.replace(/\/cpamp$/i, '')}/plugins/store-logo/${normalized}`;
  },

  async fetchStoreLogoDataUrl(
    token: string,
    requestScope?: ApiClientRequestScope,
    options?: { sessionMode?: string; signal?: AbortSignal }
  ): Promise<string | null> {
    const sessionMode = options?.sessionMode ?? '';
    const endpoint = pluginStoreApi.resolveStoreLogoUrl(token, requestScope, sessionMode);
    if (!endpoint) return null;
    const scope = resolveRequestScope(requestScope);
    const managementKey = typeof scope?.managementKey === 'string' ? scope.managementKey : '';
    if (!managementKey || !isValidHeaderCredentialValue(managementKey)) {
      return null;
    }
    const headers: Record<string, string> = {
      Accept: 'image/*',
      Authorization: `Bearer ${managementKey}`,
    };
    try {
      const response = await fetch(endpoint, {
        method: 'GET',
        headers,
        credentials: 'same-origin',
        cache: 'default',
        redirect: 'error',
        signal: options?.signal,
      });
      if (isRedirectResponse(response)) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      if (!response.ok) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      const rawContentType = (response.headers?.get?.('content-type') ?? '').trim().toLowerCase();
      const mime = rawContentType.split(';')[0]?.trim() ?? '';
      if (!STORE_LOGO_ALLOWED_MIME_TYPES[mime]) {
        void response.body?.cancel?.().catch(() => {});
        return null;
      }
      const bytes = await readBoundedStoreLogoBytes(response, MAX_STORE_LOGO_BYTES);
      if (!bytes || bytes.byteLength === 0) {
        return null;
      }
      return `data:${mime};base64,${bytesToBase64(bytes)}`;
    } catch {
      return null;
    }
  },

  async setCpampSourceEnabled(
    enabled: boolean,
    requestScope?: ApiClientRequestScope,
    options?: { sessionMode?: string }
  ): Promise<PluginStoreSourceStatus> {
    const sessionMode = options?.sessionMode ?? '';
    if (sessionMode !== 'manager_embedded') {
      throw new Error('CPAMP store source control is only available in manager_embedded sessions');
    }
    const endpoint = pluginStoreApi.resolveCpampSourceStatusUrl(requestScope, sessionMode);
    if (!endpoint) {
      throw new Error('CPAMP store source endpoint is unavailable for this request scope');
    }
    const scope = resolveRequestScope(requestScope);
    const managementKey = typeof scope?.managementKey === 'string' ? scope.managementKey : '';
    if (managementKey && !isValidHeaderCredentialValue(managementKey)) {
      throw new Error('Invalid management credential');
    }
    const headers: Record<string, string> = {
      Accept: 'application/json',
      'Content-Type': 'application/json',
    };
    if (managementKey) headers.Authorization = `Bearer ${managementKey}`;
    const response = await fetch(endpoint, {
      method: 'PUT',
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      body: JSON.stringify({ enabled: enabled === true }),
    });
    if (isRedirectResponse(response)) {
      void response.body?.cancel?.().catch(() => {});
      throw new Error('Redirect refused');
    }
    if (!response.ok) {
      throw await buildCpampSourceError(response);
    }
    const payload = (await response.json()) as unknown;
    const status = normalizePluginStoreSourceStatus(payload);
    if (!status) {
      throw new Error('Plugin store source update returned an invalid status payload');
    }
    return status;
  },

  async install(
    id: string,
    options: PluginStoreInstallOptions = {}
  ): Promise<PluginStoreInstallResult> {
    const sourceId = options?.sourceId?.trim();
    const version = options?.version?.trim();
    const params: Record<string, string> = {};
    if (sourceId) params.source = sourceId;
    if (version) params.version = version;
    const encodedId = encodeURIComponent(id);
    const scope = resolveRequestScope(options?.requestScope);
    const scopedConfig = scope ? createScopedApiRequestConfig(scope) : undefined;
    const data = await v8FirstPost(
      `/plugins/store/${encodedId}/install`,
      `/plugin-store/${encodedId}/install`,
      version ? { version } : undefined,
      {
        ...(scopedConfig ?? {}),
        params: Object.keys(params).length > 0 ? params : undefined,
      }
    );
    return normalizePluginStoreInstallResult(data);
  },
};
