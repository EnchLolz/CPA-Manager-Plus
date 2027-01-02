import i18n from '@/i18n';
import { create } from 'zustand';
import {
  getPluginServerOwnedProviders,
  hasDeclaredExtensionManifestRoute,
  pluginsApi,
} from '@/services/api/plugins';
import type {
  ConnectionStatus,
  PluginExtensionManifest,
  PluginListEntry,
  PluginListResponse,
} from '@/types';
import { registerGenericQuotaPluginCatalogReader } from '@/utils/quota/credentialScope';
import { normalizeApiBase } from '@/utils/connection';
import { getErrorMessage, isRecord } from '@/utils/helpers';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import {
  getPluginTitle,
  isValidPluginId,
  resolveOwnedPluginDocumentURL,
  resolveOwnedPluginImageURL,
} from '@/utils/pluginAssets';
import {
  comparePluginIdsAscii,
  comparePluginPriority,
  isReservedBuiltInProvider,
  normalizeProviderSlug,
} from '@/utils/providerKeys';
import { useAuthStore } from './useAuthStore';
import { notifyPluginHostBridgeCleanup } from '@/features/plugins/pluginHostBridgeCleanup';

export const PLUGIN_CATALOG_STALE_TTL_MS = 30_000;

export type PluginManifestLoadState = 'idle' | 'loading' | 'ready' | 'absent' | 'error';
export type PluginCatalogStatus = 'idle' | 'loading' | 'loaded' | 'error' | 'revoked';
export type PluginCatalogRefreshOutcome =
  | 'ok'
  | 'revoked'
  | 'unavailable'
  | 'failed'
  | 'superseded';

export interface PluginProviderOwnership {
  ownerByProvider: Map<string, PluginListEntry>;
  claimantsByProvider: Map<string, PluginListEntry[]>;
}

export interface EffectivePluginOAuthEntryOwner {
  plugin: PluginListEntry;
  entryIdentifier: string;
}

export interface PluginProviderBrand {
  provider: string;
  pluginId: string;
  displayName: string;
  logoUrl: string;
  plugin: PluginListEntry;
  manifest?: PluginExtensionManifest;
}

export const getPluginInstanceKey = (
  plugin: Pick<PluginListEntry, 'id' | 'runtimeGeneration' | 'artifactSha256'>
): string =>
  `${plugin.id}\0${typeof plugin.runtimeGeneration === 'number' ? plugin.runtimeGeneration : ''}\0${plugin.artifactSha256 ?? ''}`;

export type PluginOAuthReauthTarget =
  | {
      kind: 'unique';
      oauthProvider: string;
      pluginId: string;
      pluginInstanceKey: string;
    }
  | {
      kind: 'ambiguous';
      pluginIds: string[];
      oauthProviders?: string[];
    };

export interface AccountDetailPluginTab {
  fullTabId: string;
  pluginId: string;
  tabId: string;
  label: string;
  entryUrl: string;
  order: number;
  plugin: PluginListEntry;
  manifest: PluginExtensionManifest;
}

export interface PluginCatalogSelectorState {
  pluginsEnabled: boolean;
  plugins: PluginListEntry[];
  manifestsByPluginId: Record<string, PluginExtensionManifest>;
}

export interface PluginCatalogState extends PluginCatalogSelectorState {
  scopeKey: string;
  status: PluginCatalogStatus;
  catalogRevision: number;
  pluginsDir: string | null;
  listUnavailable?: PluginListResponse['unavailable'];
  manifestStatesByPluginId: Record<string, PluginManifestLoadState>;
  loading: boolean;
  loaded: boolean;
  manifestsSettled: boolean;
  error: string | null;
  errorStatus: number | null;
  lastFetchedAt: number | null;
  ensureLoaded: (options?: { force?: boolean; listResponse?: PluginListResponse }) => Promise<void>;
  refreshCatalogCoalesced: () => Promise<PluginCatalogRefreshOutcome>;
  invalidate: () => void;
  clearCatalog: () => void;
  reset: () => void;
}

interface CachedManifestMeta {
  runtimeGeneration: number;
  artifactSha256: string;
  manifest: PluginExtensionManifest;
}

const FORBIDDEN_KEYS: ReadonlySet<string> = new Set([
  '__proto__',
  'constructor',
  'prototype',
]);

const PLUGIN_DETAIL_TAB_ID_PATTERN =
  /^plugin:([A-Za-z0-9][A-Za-z0-9._-]{0,127}):([a-z0-9][a-z0-9-]{0,47})$/;

const hashSecretSynchronous = (secret: string): string => {
  if (!secret) return 'empty';
  let fnv = 0x811c9dc5;
  let djb = 5381;
  for (let index = 0; index < secret.length; index += 1) {
    const code = secret.charCodeAt(index);
    fnv ^= code;
    fnv = Math.imul(fnv, 0x01000193);
    djb = ((djb << 5) + djb) ^ code;
  }
  return `${(fnv >>> 0).toString(16).padStart(8, '0')}${(djb >>> 0).toString(16).padStart(8, '0')}`;
};

export function buildPluginCatalogScopeKey(
  connectionStatus: ConnectionStatus | string,
  apiBase: string,
  managementKey: string,
  supportsPlugin: boolean
): string {
  const status = typeof connectionStatus === 'string' ? connectionStatus.trim() : '';
  const normalizedBase = normalizeApiBase(typeof apiBase === 'string' ? apiBase : '');
  const keyDigest = hashSecretSynchronous(typeof managementKey === 'string' ? managementKey : '');
  return `${status}|${supportsPlugin ? '1' : '0'}|${normalizedBase}|${keyDigest}`;
}

export function pickLocalizedText(
  value: string | Record<string, string> | undefined,
  locale: string,
  fallback = ''
): string {
  if (typeof value === 'string') {
    return value.trim() || fallback;
  }
  if (!isRecord(value)) {
    return fallback;
  }
  const entries: Array<[string, string]> = [];
  const exactLookup = new Map<string, string>();
  const lowerLookup = new Map<string, string>();
  for (const [key, rawText] of Object.entries(value)) {
    if (FORBIDDEN_KEYS.has(key) || typeof rawText !== 'string') {
      continue;
    }
    const trimmedText = rawText.trim();
    if (!trimmedText) continue;
    const normalizedKey = key.trim().replace(/_/g, '-');
    if (!normalizedKey) continue;
    entries.push([normalizedKey, trimmedText]);
    if (!exactLookup.has(normalizedKey)) exactLookup.set(normalizedKey, trimmedText);
    const lowerKey = normalizedKey.toLowerCase();
    if (!lowerLookup.has(lowerKey)) lowerLookup.set(lowerKey, trimmedText);
  }
  if (entries.length === 0) {
    return fallback;
  }

  const normalizedLocale = (locale || '').trim().replace(/_/g, '-');
  if (normalizedLocale) {
    const exactMatch =
      exactLookup.get(normalizedLocale) ?? lowerLookup.get(normalizedLocale.toLowerCase());
    if (exactMatch) return exactMatch;

    const parts = normalizedLocale.toLowerCase().split('-').filter(Boolean);
    const baseLang = parts[0];
    if (baseLang) {
      if (baseLang === 'zh') {
        const subtag = parts[1];
        const zhCandidates =
          subtag === 'tw' || subtag === 'hk' || subtag === 'mo' || subtag === 'hant'
            ? ['zh-tw', 'zh-hant', 'zh-hk', 'zh']
            : ['zh-cn', 'zh-hans', 'zh-sg', 'zh'];
        for (const candidate of zhCandidates) {
          const hit = lowerLookup.get(candidate);
          if (hit) return hit;
        }
      } else {
        const baseMatch = lowerLookup.get(baseLang);
        if (baseMatch) return baseMatch;
        const prefix = `${baseLang}-`;
        for (const [entryKey, entryVal] of entries) {
          if (entryKey.toLowerCase().startsWith(prefix)) {
            return entryVal;
          }
        }
      }
    }
  }

  const enMatch = lowerLookup.get('en');
  if (enMatch) return enMatch;
  for (const [entryKey, entryVal] of entries) {
    if (entryKey.toLowerCase().startsWith('en-')) {
      return entryVal;
    }
  }

  if (fallback) return fallback;
  return entries[0][1];
}

export function selectEffectivePlugins(plugins: readonly PluginListEntry[]): PluginListEntry[] {
  return plugins
    .filter(
      (plugin): plugin is PluginListEntry =>
        Boolean(plugin) &&
        isValidPluginId(plugin.id) &&
        plugin.effectiveEnabled !== false &&
        plugin.fused !== true
    )
    .slice()
    .sort(comparePluginPriority);
}

export function getDeclaredPluginOAuthIdentifiers(plugin: PluginListEntry): string[] {
  if (!plugin || !plugin.supportsOAuth) return [];
  const rawCandidates: Array<string | undefined> = [
    ...(plugin.oauthProviders ?? []),
    plugin.oauthProvider,
    ...(plugin.oauthProviderEntries?.map((entry) => entry.identifier) ?? []),
  ];
  const seen = new Set<string>();
  const declared: string[] = [];
  for (const candidate of rawCandidates) {
    const normalized = normalizeProviderSlug(candidate);
    if (!normalized || isReservedBuiltInProvider(normalized) || seen.has(normalized)) {
      continue;
    }
    seen.add(normalized);
    declared.push(normalized);
  }
  const hasOmittedOAuthDeclaration =
    !plugin.oauthProviderExplicitlyEmpty &&
    plugin.oauthProvider === undefined &&
    plugin.oauthProviders === undefined &&
    plugin.oauthProviderEntries === undefined;
  if (declared.length === 0 && hasOmittedOAuthDeclaration) {
    const fallbackId = normalizeProviderSlug(plugin.id);
    if (fallbackId && !isReservedBuiltInProvider(fallbackId)) {
      declared.push(fallbackId);
    }
  }
  return declared;
}

export function resolveEffectivePluginOAuthEntryOwners(
  plugins: readonly PluginListEntry[]
): Map<string, EffectivePluginOAuthEntryOwner> {
  const owners = new Map<string, EffectivePluginOAuthEntryOwner>();
  for (const plugin of selectEffectivePlugins(plugins)) {
    if (!plugin.supportsOAuth) continue;
    for (const entryIdentifier of getDeclaredPluginOAuthIdentifiers(plugin)) {
      if (!owners.has(entryIdentifier)) {
        owners.set(entryIdentifier, { plugin, entryIdentifier });
      }
    }
  }
  return owners;
}

export function computePluginProviderOwnership(
  plugins: readonly PluginListEntry[]
): PluginProviderOwnership {
  const ownerByProvider = new Map<string, PluginListEntry>();
  const claimantsByProvider = new Map<string, PluginListEntry[]>();

  const active = selectEffectivePlugins(plugins);

  for (const plugin of active) {
    const ownedSlugs = getPluginServerOwnedProviders(plugin);
    for (const slug of ownedSlugs) {
      if (isReservedBuiltInProvider(slug)) continue;
      let claimants = claimantsByProvider.get(slug);
      if (!claimants) {
        claimants = [];
        claimantsByProvider.set(slug, claimants);
      }
      claimants.push(plugin);
      if (!ownerByProvider.has(slug)) {
        ownerByProvider.set(slug, plugin);
      }
    }
  }

  return { ownerByProvider, claimantsByProvider };
}

const extractLocaleNames = (
  locales: Record<string, { name?: string; description?: string }> | undefined
): Record<string, string> | undefined => {
  if (!locales) return undefined;
  const names: Record<string, string> = Object.create(null);
  let count = 0;
  for (const [lang, entry] of Object.entries(locales)) {
    if (FORBIDDEN_KEYS.has(lang)) continue;
    const trimmed = typeof entry?.name === 'string' ? entry.name.trim() : '';
    if (!trimmed) continue;
    names[lang] = trimmed;
    count += 1;
  }
  return count > 0 ? names : undefined;
};

export function resolvePluginProviderBrand(
  state: PluginCatalogSelectorState,
  rawProvider: string,
  resolvedTheme: 'light' | 'dark' | 'white' | string,
  locale: string,
  apiBase: string
): PluginProviderBrand | null {
  if (!state.pluginsEnabled || isReservedBuiltInProvider(rawProvider)) {
    return null;
  }
  const slug = normalizeProviderSlug(rawProvider);
  if (!slug) return null;

  const { ownerByProvider } = computePluginProviderOwnership(state.plugins);
  const owner = ownerByProvider.get(slug);
  if (!owner) return null;

  const manifest = state.manifestsByPluginId[owner.id];
  const providerMeta = manifest?.providers?.[slug];
  const matchingEntry = owner.oauthProviderEntries?.find(
    (entry) => normalizeProviderSlug(entry.identifier) === slug
  );

  const providerLocaleName = pickLocalizedText(extractLocaleNames(providerMeta?.locales), locale);
  const providerStaticName = typeof providerMeta?.name === 'string' ? providerMeta.name.trim() : '';
  const entryDisplayName =
    typeof matchingEntry?.name === 'string'
      ? decodePlainHtmlEntities(matchingEntry.name).trim()
      : '';
  const manifestLocaleName = pickLocalizedText(extractLocaleNames(manifest?.locales), locale);
  const fallbackPluginTitle = decodePlainHtmlEntities(getPluginTitle(owner)).trim() || owner.id;

  const displayName =
    providerLocaleName ||
    providerStaticName ||
    entryDisplayName ||
    manifestLocaleName ||
    fallbackPluginTitle;

  const logoCandidates =
    resolvedTheme === 'dark'
      ? [
          providerMeta?.logoDark,
          matchingEntry?.logoDark,
          providerMeta?.logo,
          matchingEntry?.logo,
          owner.logo,
          owner.metadata?.logo,
        ]
      : [providerMeta?.logo, matchingEntry?.logo, owner.logo, owner.metadata?.logo];

  let logoUrl = '';
  for (const candidate of logoCandidates) {
    if (typeof candidate !== 'string' || !candidate.trim()) continue;
    const resolved = resolveOwnedPluginImageURL(owner.id, candidate, apiBase);
    if (resolved) {
      logoUrl = resolved;
      break;
    }
  }

  return {
    provider: slug,
    pluginId: owner.id,
    displayName,
    logoUrl,
    plugin: owner,
    ...(manifest ? { manifest } : {}),
  };
}

export function resolvePluginOAuthReauthTarget(
  state: PluginCatalogSelectorState,
  rawProvider: string
): PluginOAuthReauthTarget | null {
  if (!state.pluginsEnabled || isReservedBuiltInProvider(rawProvider)) {
    return null;
  }
  const slug = normalizeProviderSlug(rawProvider);
  if (!slug) return null;

  const { ownerByProvider, claimantsByProvider } = computePluginProviderOwnership(state.plugins);
  const claimants = claimantsByProvider.get(slug) ?? [];
  if (claimants.length > 1) {
    return {
      kind: 'ambiguous',
      pluginIds: claimants.map((plugin) => plugin.id),
    };
  }

  const owner = ownerByProvider.get(slug);
  if (!owner || !owner.supportsOAuth) {
    return null;
  }

  const oauthEntryOwners = resolveEffectivePluginOAuthEntryOwners(state.plugins);
  const validIds = getDeclaredPluginOAuthIdentifiers(owner).filter(
    (id) => oauthEntryOwners.get(id)?.plugin.id === owner.id
  );
  if (validIds.length === 0) {
    return null;
  }
  if (validIds.includes(slug)) {
    return {
      kind: 'unique',
      oauthProvider: slug,
      pluginId: owner.id,
      pluginInstanceKey: getPluginInstanceKey(owner),
    };
  }
  if (validIds.length === 1) {
    return {
      kind: 'unique',
      oauthProvider: validIds[0],
      pluginId: owner.id,
      pluginInstanceKey: getPluginInstanceKey(owner),
    };
  }
  return {
    kind: 'ambiguous',
    pluginIds: [owner.id],
    oauthProviders: validIds,
  };
}

export function resolveAccountDetailPluginTabs(
  state: PluginCatalogSelectorState,
  account: { provider: string; quotaProvider?: string; quotaPluginId?: string },
  locale: string,
  apiBase: string
): AccountDetailPluginTab[] {
  if (!state.pluginsEnabled || isReservedBuiltInProvider(account.provider)) {
    return [];
  }
  const accountProvider = normalizeProviderSlug(account.provider);
  const rawQuotaProvider = normalizeProviderSlug(account.quotaProvider);
  const quotaProvider =
    rawQuotaProvider && !isReservedBuiltInProvider(rawQuotaProvider) ? rawQuotaProvider : '';
  const quotaPluginId =
    typeof account.quotaPluginId === 'string' ? account.quotaPluginId.trim() : '';

  const { ownerByProvider } = computePluginProviderOwnership(state.plugins);
  let owner = accountProvider ? ownerByProvider.get(accountProvider) : undefined;
  if (!owner && quotaProvider && quotaPluginId) {
    const quotaOwner = ownerByProvider.get(quotaProvider);
    if (quotaOwner && quotaOwner.id === quotaPluginId) {
      owner = quotaOwner;
    }
  }
  if (!owner || !owner.effectiveEnabled || owner.fused === true) {
    return [];
  }

  const manifest = state.manifestsByPluginId[owner.id];
  if (!manifest?.drawerTabs?.length) {
    return [];
  }

  const allowQuotaProviderMatch = Boolean(quotaProvider) && (!quotaPluginId || quotaPluginId === owner.id);
  const resolved: AccountDetailPluginTab[] = [];
  for (const tab of manifest.drawerTabs) {
    const matchesAccount =
      (Boolean(accountProvider) && tab.providers.includes(accountProvider)) ||
      (allowQuotaProviderMatch && tab.providers.includes(quotaProvider));
    if (!matchesAccount) continue;
    const entryUrl = resolveOwnedPluginDocumentURL(owner.id, tab.entry, apiBase);
    if (!entryUrl) continue;
    resolved.push({
      fullTabId: `plugin:${owner.id}:${tab.id}`,
      pluginId: owner.id,
      tabId: tab.id,
      label: pickLocalizedText(tab.label, locale, tab.id),
      entryUrl,
      order: tab.order,
      plugin: owner,
      manifest,
    });
  }

  resolved.sort((a, b) => {
    const orderDiff = a.order - b.order;
    if (orderDiff !== 0) return orderDiff;
    return comparePluginIdsAscii(a.tabId, b.tabId);
  });
  return resolved.slice(0, 3);
}

export function parsePluginDetailTabId(raw: string): { pluginId: string; tabId: string } | null {
  if (typeof raw !== 'string') return null;
  const match = PLUGIN_DETAIL_TAB_ID_PATTERN.exec(raw);
  if (!match) return null;
  const [, pluginId, tabId] = match;
  if (!isValidPluginId(pluginId)) return null;
  return { pluginId, tabId };
}

const readActiveAuthScope = () => {
  const auth = typeof useAuthStore?.getState === 'function' ? useAuthStore.getState() : undefined;
  const active = auth?.connectionStatus === 'connected' && auth?.supportsPlugin === true;
  const scopeKey = active
    ? buildPluginCatalogScopeKey(
        auth.connectionStatus,
        auth.apiBase,
        auth.managementKey,
        auth.supportsPlugin
      )
    : '';
  return {
    active,
    scopeKey,
    apiBase: auth?.apiBase ?? '',
    managementKey: auth?.managementKey ?? '',
  };
};

let storeEpoch = 0;
let activeAbortController: AbortController | null = null;
let inFlightFetch: {
  scopeKey: string;
  epoch: number;
  promise: Promise<void>;
} | null = null;
let inFlightCoalescedRefresh: {
  scopeKey: string;
  epoch: number;
  promise: Promise<PluginCatalogRefreshOutcome>;
} | null = null;
const manifestMetaCache = new Map<string, CachedManifestMeta>();

const getErrorHttpStatus = (err: unknown): number | null => {
  if (!err || typeof err !== 'object') return null;
  if ('status' in err && typeof err.status === 'number' && Number.isFinite(err.status)) {
    return err.status;
  }
  if ('response' in err && err.response && typeof err.response === 'object' && 'status' in err.response) {
    const nested = err.response.status;
    if (typeof nested === 'number' && Number.isFinite(nested)) return nested;
  }
  return null;
};

type EmptyCatalogFields = Omit<
  PluginCatalogState,
  | 'catalogRevision'
  | 'ensureLoaded'
  | 'refreshCatalogCoalesced'
  | 'invalidate'
  | 'clearCatalog'
  | 'reset'
>;

const emptyCatalogFields = (scopeKey = ''): EmptyCatalogFields => ({
  scopeKey,
  status: 'idle',
  pluginsEnabled: false,
  pluginsDir: null,
  listUnavailable: undefined,
  plugins: [],
  manifestsByPluginId: {},
  manifestStatesByPluginId: {},
  loading: false,
  loaded: false,
  manifestsSettled: false,
  error: null,
  errorStatus: null,
  lastFetchedAt: null,
});

const abortInFlightRequests = () => {
  storeEpoch += 1;
  inFlightFetch = null;
  inFlightCoalescedRefresh = null;
  if (activeAbortController) {
    activeAbortController.abort();
    activeAbortController = null;
  }
};

const cancelActiveRequests = () => {
  abortInFlightRequests();
  manifestMetaCache.clear();
  notifyPluginHostBridgeCleanup();
};

export const usePluginCatalogStore = create<PluginCatalogState>((set, get) => ({
  ...emptyCatalogFields(readActiveAuthScope().scopeKey),
  catalogRevision: 0,

  invalidate: () => {
    abortInFlightRequests();
    set((prev) => ({
      loaded: false,
      lastFetchedAt: null,
      status: 'idle',
      loading: false,
      manifestsSettled: true,
      catalogRevision: prev.catalogRevision + 1,
    }));
  },

  clearCatalog: () => {
    cancelActiveRequests();
    set((prev) => ({
      ...emptyCatalogFields(''),
      catalogRevision: prev.catalogRevision + 1,
    }));
  },

  reset: () => {
    cancelActiveRequests();
    set((prev) => ({
      ...emptyCatalogFields(readActiveAuthScope().scopeKey),
      catalogRevision: prev.catalogRevision + 1,
    }));
  },
  refreshCatalogCoalesced: async () => {
    if (get().status === 'revoked') {
      return 'revoked';
    }
    const authScope = readActiveAuthScope();
    if (!authScope.active) {
      return 'unavailable';
    }
    const { scopeKey } = authScope;
    if (
      inFlightCoalescedRefresh &&
      inFlightCoalescedRefresh.scopeKey === scopeKey &&
      inFlightCoalescedRefresh.epoch === storeEpoch
    ) {
      return inFlightCoalescedRefresh.promise;
    }

    const loadPromise = get().ensureLoaded({ force: true });
    const refreshEpoch = storeEpoch;

    let refreshPromise: Promise<PluginCatalogRefreshOutcome> | null = null;
    refreshPromise = (async (): Promise<PluginCatalogRefreshOutcome> => {
      try {
        await loadPromise;

        const liveState = get();
        const liveAuth = readActiveAuthScope();
        if (liveState.status === 'revoked') {
          return 'revoked';
        }
        if (
          !liveAuth.active ||
          liveAuth.scopeKey !== scopeKey ||
          liveState.scopeKey !== scopeKey
        ) {
          return 'superseded';
        }
        if (storeEpoch !== refreshEpoch) {
          return 'superseded';
        }
        if (liveState.status === 'error') {
          return 'failed';
        }
        if (!liveState.pluginsEnabled || liveState.status !== 'loaded') {
          return 'unavailable';
        }
        return 'ok';
      } finally {
        if (refreshPromise && inFlightCoalescedRefresh?.promise === refreshPromise) {
          inFlightCoalescedRefresh = null;
        }
      }
    })();

    inFlightCoalescedRefresh = {
      scopeKey,
      epoch: refreshEpoch,
      promise: refreshPromise,
    };
    return refreshPromise;
  },

  ensureLoaded: async (options) => {
    const preloadedListResponse = options?.listResponse;
    const force = options?.force === true || Boolean(preloadedListResponse);
    const authScope = readActiveAuthScope();
    if (!authScope.active) {
      const current = get();
      notifyPluginHostBridgeCleanup();
      if (
        current.scopeKey !== '' ||
        current.status !== 'idle' ||
        current.loaded ||
        current.loading ||
        current.pluginsEnabled ||
        current.pluginsDir !== null ||
        current.plugins.length > 0 ||
        Object.keys(current.manifestsByPluginId).length > 0 ||
        Object.keys(current.manifestStatesByPluginId).length > 0 ||
        current.error !== null
      ) {
        cancelActiveRequests();
        set((prev) => ({
          ...emptyCatalogFields(''),
          catalogRevision: prev.catalogRevision + 1,
        }));
      }
      return;
    }

    const { scopeKey } = authScope;
    if (get().scopeKey !== scopeKey) {
      cancelActiveRequests();
      set((prev) => ({
        ...emptyCatalogFields(scopeKey),
        catalogRevision: prev.catalogRevision + 1,
      }));
    }

    if (!force) {
      if (inFlightFetch && inFlightFetch.scopeKey === scopeKey && inFlightFetch.epoch === storeEpoch) {
        return inFlightFetch.promise;
      }
      const state = get();
      if (
        state.loaded &&
        state.lastFetchedAt !== null &&
        Date.now() - state.lastFetchedAt < PLUGIN_CATALOG_STALE_TTL_MS
      ) {
        return;
      }
    } else {
      abortInFlightRequests();
    }

    const requestEpoch = storeEpoch;
    const requestScopeKey = scopeKey;
    const apiScope = {
      apiBase: authScope.apiBase,
      managementKey: authScope.managementKey,
    };
    const controller = new AbortController();
    activeAbortController = controller;

    const isStale = () =>
      storeEpoch !== requestEpoch ||
      get().scopeKey !== requestScopeKey ||
      controller.signal.aborted;

    const revokeImmediately = (httpStatus: number) => {
      if (isStale()) return;
      storeEpoch += 1;
      if (activeAbortController === controller) {
        activeAbortController = null;
      }
      if (
        inFlightFetch &&
        inFlightFetch.epoch === requestEpoch &&
        inFlightFetch.scopeKey === requestScopeKey
      ) {
        inFlightFetch = null;
      }
      inFlightCoalescedRefresh = null;
      manifestMetaCache.clear();
      notifyPluginHostBridgeCleanup();
      controller.abort();
      set((prev) => ({
        ...emptyCatalogFields(requestScopeKey),
        status: 'revoked',
        manifestsSettled: true,
        error: i18n.t('plugin_management.catalog_access_revoked', {
          status: httpStatus,
          defaultValue: `Plugin catalog access revoked (${httpStatus})`,
        }),
        errorStatus: httpStatus,
        catalogRevision: prev.catalogRevision + 1,
      }));
    };
    const runCycle = async (
      allowGenerationRetry: boolean,
      preloadedList?: PluginListResponse
    ): Promise<void> => {
      const listResponse =
        preloadedList ?? (await pluginsApi.list(apiScope, { signal: controller.signal }));
      if (isStale()) return;

      const nextManifests: Record<string, PluginExtensionManifest> = {};
      const nextStates: Record<string, PluginManifestLoadState> = {};
      const toFetch: PluginListEntry[] = [];

      const activePluginIds = new Set<string>();
      for (const plugin of listResponse.plugins) {
        activePluginIds.add(plugin.id);
        const gen = plugin.runtimeGeneration;
        if (
          !listResponse.pluginsEnabled ||
          !plugin.effectiveEnabled ||
          plugin.fused === true ||
          typeof gen !== 'number' ||
          !hasDeclaredExtensionManifestRoute(plugin)
        ) {
          manifestMetaCache.delete(plugin.id);
          nextStates[plugin.id] = 'absent';
          continue;
        }
        const sha = (plugin.artifactSha256 ?? '').trim().toLowerCase();
        const cached = manifestMetaCache.get(plugin.id);
        if (
          cached &&
          cached.runtimeGeneration === gen &&
          cached.artifactSha256 === sha
        ) {
          nextManifests[plugin.id] = cached.manifest;
          nextStates[plugin.id] = 'ready';
          continue;
        }
        if (cached && sha.length > 0 && cached.artifactSha256 === sha) {
          nextManifests[plugin.id] = cached.manifest;
        } else {
          manifestMetaCache.delete(plugin.id);
        }
        nextStates[plugin.id] = 'loading';
        toFetch.push(plugin);
      }

      for (const cachedId of Array.from(manifestMetaCache.keys())) {
        if (!activePluginIds.has(cachedId)) {
          manifestMetaCache.delete(cachedId);
        }
      }

      if (toFetch.length === 0) {
        if (isStale()) return;
        set((prev) => ({
          scopeKey: requestScopeKey,
          status: 'loaded',
          pluginsEnabled: listResponse.pluginsEnabled,
          pluginsDir: listResponse.pluginsDir,
          plugins: listResponse.plugins,
          listUnavailable: listResponse.unavailable,
          manifestsByPluginId: { ...nextManifests },
          manifestStatesByPluginId: { ...nextStates },
          loading: false,
          loaded: true,
          manifestsSettled: true,
          error: null,
          errorStatus: null,
          lastFetchedAt: Date.now(),
          catalogRevision: prev.catalogRevision + 1,
        }));
        return;
      }

      set((prev) => ({
        scopeKey: requestScopeKey,
        status: 'loading',
        pluginsEnabled: listResponse.pluginsEnabled,
        pluginsDir: listResponse.pluginsDir,
        plugins: listResponse.plugins,
        listUnavailable: listResponse.unavailable,
        manifestsByPluginId: { ...nextManifests },
        manifestStatesByPluginId: { ...nextStates },
        loading: true,
        manifestsSettled: false,
        error: null,
        errorStatus: null,
        catalogRevision: prev.catalogRevision + 1,
      }));
      const results = await Promise.all(
        toFetch.map(async (plugin) => {
          const result = await pluginsApi.getExtensionManifest(plugin, {
            signal: controller.signal,
            requestScope: apiScope,
          });
          if (result.status === 'unauthorized') {
            revokeImmediately(result.httpStatus);
          }
          return { plugin, result };
        })
      );

      if (isStale()) return;

      const unauthorizedEntry = results.find((entry) => entry.result.status === 'unauthorized');
      if (unauthorizedEntry && unauthorizedEntry.result.status === 'unauthorized') {
        revokeImmediately(unauthorizedEntry.result.httpStatus);
        return;
      }

      const settledManifests: Record<string, PluginExtensionManifest> = { ...nextManifests };
      const settledStates: Record<string, PluginManifestLoadState> = { ...nextStates };
      const mismatchedIds: string[] = [];
      for (const { plugin, result } of results) {
        if (result.status === 'generation_mismatch') {
          mismatchedIds.push(plugin.id);
        } else if (result.status === 'ok') {
          settledManifests[plugin.id] = result.manifest;
          settledStates[plugin.id] = 'ready';
          if (typeof plugin.runtimeGeneration === 'number') {
            manifestMetaCache.set(plugin.id, {
              runtimeGeneration: plugin.runtimeGeneration,
              artifactSha256: (plugin.artifactSha256 ?? '').trim().toLowerCase(),
              manifest: result.manifest,
            });
          }
        } else if (result.status === 'absent') {
          delete settledManifests[plugin.id];
          settledStates[plugin.id] = 'absent';
          manifestMetaCache.delete(plugin.id);
        } else {
          delete settledManifests[plugin.id];
          settledStates[plugin.id] = 'error';
          manifestMetaCache.delete(plugin.id);
        }
      }

      if (mismatchedIds.length > 0 && allowGenerationRetry) {
        for (const id of mismatchedIds) {
          const cached = manifestMetaCache.get(id);
          const mismatchedPlugin = listResponse.plugins.find((candidate) => candidate.id === id);
          if (!cached || !mismatchedPlugin || cached.runtimeGeneration === mismatchedPlugin.runtimeGeneration) {
            manifestMetaCache.delete(id);
          }
        }
        await runCycle(false);
        return;
      }

      for (const id of mismatchedIds) {
        delete settledManifests[id];
        settledStates[id] = 'error';
        manifestMetaCache.delete(id);
      }

      if (isStale()) return;
      set((prev) => ({
        scopeKey: requestScopeKey,
        status: 'loaded',
        pluginsEnabled: listResponse.pluginsEnabled,
        pluginsDir: listResponse.pluginsDir,
        plugins: listResponse.plugins,
        listUnavailable: listResponse.unavailable,
        manifestsByPluginId: { ...settledManifests },
        manifestStatesByPluginId: { ...settledStates },
        loading: false,
        loaded: true,
        manifestsSettled: true,
        error: null,
        errorStatus: null,
        lastFetchedAt: Date.now(),
        catalogRevision: prev.catalogRevision + 1,
      }));
    };

    set({
      status: 'loading',
      loading: true,
      manifestsSettled: false,
      error: null,
      errorStatus: null,
    });

    const promise = (async () => {
      try {
        await runCycle(true, preloadedListResponse);
      } catch (err: unknown) {
        if (isStale()) return;
        const errorStatus = getErrorHttpStatus(err);
        const message = getErrorMessage(err, 'Failed to load plugins');
        if (errorStatus === 401 || errorStatus === 403 || errorStatus === 404) {
          inFlightCoalescedRefresh = null;
          manifestMetaCache.clear();
          notifyPluginHostBridgeCleanup();
          set((prev) => ({
            ...emptyCatalogFields(requestScopeKey),
            status: 'revoked',
            manifestsSettled: true,
            error: message,
            errorStatus,
            catalogRevision: prev.catalogRevision + 1,
          }));
          return;
        }
        set((prev) => ({
          status: 'error',
          loading: false,
          manifestsSettled: true,
          error: message,
          errorStatus,
          catalogRevision: prev.catalogRevision + 1,
        }));
      } finally {
        if (
          inFlightFetch &&
          inFlightFetch.epoch === requestEpoch &&
          inFlightFetch.scopeKey === requestScopeKey
        ) {
          inFlightFetch = null;
        }
        if (activeAbortController === controller) {
          activeAbortController = null;
        }
      }
    })();

    inFlightFetch = {
      scopeKey: requestScopeKey,
      epoch: requestEpoch,
      promise,
    };

    return promise;
  },
}));

declare global {
  interface Window {
    __cpampPluginCatalogSubscriptionsCleanup?: () => void;
  }
}

let cleanupCatalogSubscriptions: (() => void) | null = null;

export function teardownPluginCatalogSubscriptions(): void {
  if (cleanupCatalogSubscriptions) {
    const localCleanup = cleanupCatalogSubscriptions;
    cleanupCatalogSubscriptions = null;
    localCleanup();
  }
  if (typeof window !== 'undefined' && typeof window.__cpampPluginCatalogSubscriptionsCleanup === 'function') {
    const globalCleanup = window.__cpampPluginCatalogSubscriptionsCleanup;
    try {
      delete window.__cpampPluginCatalogSubscriptionsCleanup;
    } catch {
      // Ignore read-only global window stubs in tests.
    }
    globalCleanup();
  }
}

export function initPluginCatalogSubscriptions(): () => void {
  teardownPluginCatalogSubscriptions();

  const unsubscribers: Array<() => void> = [];

  if (typeof useAuthStore?.subscribe === 'function') {
    const unsubscribeAuth = useAuthStore.subscribe((auth) => {
      const active = auth.connectionStatus === 'connected' && auth.supportsPlugin === true;
      const nextScopeKey = active
        ? buildPluginCatalogScopeKey(
            auth.connectionStatus,
            auth.apiBase,
            auth.managementKey,
            auth.supportsPlugin
          )
        : '';
      const current = usePluginCatalogStore.getState();
      if (nextScopeKey !== current.scopeKey) {
        cancelActiveRequests();
        usePluginCatalogStore.setState((prev) => ({
          ...emptyCatalogFields(nextScopeKey),
          catalogRevision: prev.catalogRevision + 1,
        }));
      }
    });
    if (typeof unsubscribeAuth === 'function') {
      unsubscribers.push(unsubscribeAuth);
    }
  }

  if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
    const targetWindow = window;
    const onUnauthorized = () => {
      cancelActiveRequests();
      usePluginCatalogStore.setState((prev) => ({
        ...emptyCatalogFields(''),
        status: 'revoked',
        manifestsSettled: true,
        catalogRevision: prev.catalogRevision + 1,
      }));
    };
    const onPluginResourcesRefresh = () => {
      const store = usePluginCatalogStore.getState();
      store.invalidate();
      if (readActiveAuthScope().active) {
        void store.ensureLoaded({ force: true });
      }
    };
    targetWindow.addEventListener('unauthorized', onUnauthorized);
    targetWindow.addEventListener('plugin-resources-refresh', onPluginResourcesRefresh);
    unsubscribers.push(() => {
      targetWindow.removeEventListener?.('unauthorized', onUnauthorized);
      targetWindow.removeEventListener?.('plugin-resources-refresh', onPluginResourcesRefresh);
    });
  }

  let disposed = false;
  const cleanup = () => {
    if (disposed) return;
    disposed = true;
    for (const unsubscribe of unsubscribers) {
      unsubscribe();
    }
    unsubscribers.length = 0;
    if (cleanupCatalogSubscriptions === cleanup) {
      cleanupCatalogSubscriptions = null;
    }
    if (typeof window !== 'undefined' && window.__cpampPluginCatalogSubscriptionsCleanup === cleanup) {
      try {
        delete window.__cpampPluginCatalogSubscriptionsCleanup;
      } catch {
        // Ignore read-only global window stubs in tests.
      }
    }
  };

  cleanupCatalogSubscriptions = cleanup;
  if (typeof window !== 'undefined') {
    try {
      window.__cpampPluginCatalogSubscriptionsCleanup = cleanup;
    } catch {
      // Ignore read-only global window stubs in tests.
    }
  }
  return cleanup;
}

registerGenericQuotaPluginCatalogReader(() => usePluginCatalogStore.getState());
initPluginCatalogSubscriptions();

if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    teardownPluginCatalogSubscriptions();
  });
}
