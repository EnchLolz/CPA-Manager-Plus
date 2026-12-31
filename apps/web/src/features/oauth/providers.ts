import type { BuiltInOAuthProvider } from '@/services/api';
import type {
  PluginExtensionManifest,
  PluginExtensionProviderMeta,
  PluginListEntry,
} from '@/types';
import {
  getDeclaredPluginOAuthIdentifiers,
  pickLocalizedText,
  resolveEffectivePluginOAuthEntryOwners,
  selectEffectivePlugins,
} from '@/stores/usePluginCatalogStore';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import { getPluginTitle, isValidPluginId, resolveOwnedPluginImageURL } from '@/utils/pluginAssets';
import {
  RESERVED_BUILTIN_PROVIDER_KEYS,
  comparePluginIdsAscii,
  comparePluginPriority,
  isReservedBuiltInProvider,
  normalizeProviderSlug,
} from '@/utils/providerKeys';
import iconCodex from '@/assets/icons/codex.svg';
import iconClaude from '@/assets/icons/claude.svg';
import iconAntigravity from '@/assets/icons/antigravity.svg';
import iconKimiLight from '@/assets/icons/kimi-light.svg';
import iconKimiDark from '@/assets/icons/kimi-dark.svg';
import iconGrok from '@/assets/icons/grok.svg';
import iconGrokDark from '@/assets/icons/grok-dark.svg';
import iconDevin from '@/assets/icons/devin.svg';
import iconDevinDark from '@/assets/icons/devin-dark.svg';
import iconMeta from '@/assets/icons/meta.svg';

export type ThemedIcon = string | { light: string; dark: string };
export type OAuthFlowKind = 'browser' | 'device';

export interface BuiltInOAuthProviderCard {
  kind: 'builtin';
  id: BuiltInOAuthProvider;
  label: string | { key: string };
  titleKey: string;
  hintKey: string;
  urlLabelKey: string;
  icon: ThemedIcon;
  flow: OAuthFlowKind;
  domain?: string;
  supportsCallback: boolean;
}

export interface PluginOAuthProviderCard {
  kind: 'plugin';
  id: string;
  pluginId: string;
  credentialProvider?: string;
  credentialProviders?: string[];
  title: string;
  icon: string;
  iconDark?: string;
  flow: OAuthFlowKind;
  supportsCallback: boolean;
  region?: string;
  description?: string;
  callbackHint?: string;
  callbackPlaceholder?: string;
}

export type OAuthProviderCard = BuiltInOAuthProviderCard | PluginOAuthProviderCard;

export const BUILT_IN_OAUTH_PROVIDERS: BuiltInOAuthProviderCard[] = [
  {
    kind: 'builtin',
    id: 'codex',
    label: 'Codex',
    titleKey: 'auth_login.codex_oauth_title',
    hintKey: 'auth_login.codex_oauth_hint',
    urlLabelKey: 'auth_login.codex_oauth_url_label',
    icon: iconCodex,
    flow: 'browser',
    supportsCallback: true,
  },
  {
    kind: 'builtin',
    id: 'anthropic',
    label: 'Claude',
    titleKey: 'auth_login.anthropic_oauth_title',
    hintKey: 'auth_login.anthropic_oauth_hint',
    urlLabelKey: 'auth_login.anthropic_oauth_url_label',
    icon: iconClaude,
    flow: 'browser',
    supportsCallback: true,
  },
  {
    kind: 'builtin',
    id: 'antigravity',
    label: 'Antigravity',
    titleKey: 'auth_login.antigravity_oauth_title',
    hintKey: 'auth_login.antigravity_oauth_hint',
    urlLabelKey: 'auth_login.antigravity_oauth_url_label',
    icon: iconAntigravity,
    flow: 'browser',
    supportsCallback: true,
  },
  {
    kind: 'builtin',
    id: 'kimi',
    label: { key: 'auth_login.kimi_oauth_name' },
    titleKey: 'auth_login.kimi_oauth_title',
    hintKey: 'auth_login.kimi_oauth_hint',
    urlLabelKey: 'auth_login.kimi_oauth_url_label',
    icon: { light: iconKimiLight, dark: iconKimiDark },
    flow: 'device',
    domain: 'kimi.com',
    supportsCallback: false,
  },
  {
    kind: 'builtin',
    id: 'kimi-ai',
    label: { key: 'auth_login.kimi_ai_oauth_name' },
    titleKey: 'auth_login.kimi_ai_oauth_title',
    hintKey: 'auth_login.kimi_ai_oauth_hint',
    urlLabelKey: 'auth_login.kimi_ai_oauth_url_label',
    icon: { light: iconKimiLight, dark: iconKimiDark },
    flow: 'device',
    domain: 'kimi.ai',
    supportsCallback: false,
  },
  {
    kind: 'builtin',
    id: 'xai',
    label: 'xAI',
    titleKey: 'auth_login.xai_oauth_title',
    hintKey: 'auth_login.xai_oauth_hint',
    urlLabelKey: 'auth_login.xai_oauth_url_label',
    icon: { light: iconGrok, dark: iconGrokDark },
    flow: 'browser',
    supportsCallback: true,
  },
  {
    kind: 'builtin',
    id: 'devin',
    label: 'Devin',
    titleKey: 'auth_login.devin_oauth_title',
    hintKey: 'auth_login.devin_oauth_hint',
    urlLabelKey: 'auth_login.devin_oauth_url_label',
    icon: { light: iconDevin, dark: iconDevinDark },
    flow: 'browser',
    supportsCallback: true,
  },
  {
    kind: 'builtin',
    id: 'meta',
    label: 'Muse (Meta)',
    titleKey: 'auth_login.meta_oauth_title',
    hintKey: 'auth_login.meta_oauth_hint',
    urlLabelKey: 'auth_login.meta_oauth_url_label',
    icon: iconMeta,
    flow: 'device',
    supportsCallback: false,
  },
];

export const BUILT_IN_OAUTH_PROVIDER_MAP: Record<string, true> = Object.fromEntries(
  BUILT_IN_OAUTH_PROVIDERS.map((provider) => [provider.id, true])
);

export const resolveThemedIcon = (icon: ThemedIcon, theme: 'light' | 'dark'): string =>
  typeof icon === 'string' ? icon : icon[theme];

export const getBuiltInProviderI18nKey = (provider: string, suffix: string): string =>
  `auth_login.${provider.replace(/-/g, '_')}_${suffix}`;

const normalizeSafePluginProvider = (value: unknown): string => {
  const normalized = normalizeProviderSlug(value);
  if (
    !normalized ||
    RESERVED_BUILTIN_PROVIDER_KEYS.has(normalized) ||
    isReservedBuiltInProvider(normalized)
  ) {
    return '';
  }
  return normalized;
};

const dedupeSafePluginProviders = (values: Array<string | undefined | null>): string[] => {
  const seen = new Set<string>();
  const result: string[] = [];
  values.forEach((value) => {
    const normalized = normalizeSafePluginProvider(value);
    if (!normalized || seen.has(normalized)) return;
    seen.add(normalized);
    result.push(normalized);
  });
  return result;
};

const pickSanitizedLocalizedText = (
  value: unknown,
  locale: string,
  maxLength: number
): string => {
  const resolved = pickLocalizedText(
    value as string | Record<string, string> | undefined,
    locale
  );
  return resolved.trim().slice(0, maxLength);
};

const resolveProviderDisplayName = (
  providerMeta: PluginExtensionProviderMeta | undefined,
  locale: string
): string => {
  if (!providerMeta) return '';
  if (providerMeta.locales) {
    const localized: Record<string, string> = {};
    let hasLocalized = false;
    for (const [key, entry] of Object.entries(providerMeta.locales)) {
      if (typeof entry?.name === 'string' && entry.name.trim()) {
        localized[key] = entry.name.trim();
        hasLocalized = true;
      }
    }
    if (hasLocalized) {
      const resolved = pickSanitizedLocalizedText(localized, locale, 64);
      if (resolved) return resolved;
    }
  }
  const staticName = typeof providerMeta.name === 'string' ? providerMeta.name.trim() : '';
  return staticName.slice(0, 64);
};

export const buildPluginOAuthProviderCards = (
  plugins: PluginListEntry[],
  apiBase: string,
  manifestsByPluginId: Record<string, PluginExtensionManifest> = {},
  locale = 'en'
): PluginOAuthProviderCard[] => {
  const activePlugins = selectEffectivePlugins(plugins)
    .filter((plugin) => plugin.supportsOAuth && isValidPluginId(plugin.id))
    .slice()
    .sort((a, b) => comparePluginPriority(a, b) || comparePluginIdsAscii(a.id, b.id));
  const oauthEntryOwners = resolveEffectivePluginOAuthEntryOwners(activePlugins);

  const cards: PluginOAuthProviderCard[] = [];
  for (const plugin of activePlugins) {
    const survivingDeclared = getDeclaredPluginOAuthIdentifiers(plugin).filter(
      (id) =>
        Boolean(normalizeSafePluginProvider(id)) &&
        oauthEntryOwners.get(id)?.plugin.id === plugin.id
    );
    if (survivingDeclared.length === 0) continue;

    const pluginTitle = decodePlainHtmlEntities(getPluginTitle(plugin)).trim() || plugin.id;
    const pluginLogo = plugin.logo || plugin.metadata?.logo || '';
    const isMultiEntry = survivingDeclared.length > 1;
    const safePluginIdFallback = normalizeSafePluginProvider(plugin.id);
    const explicitPluginCredentialProviders = dedupeSafePluginProviders(
      plugin.credentialProviders ?? []
    );
    const explicitPluginCredentialProvider =
      normalizeSafePluginProvider(plugin.credentialProvider) ||
      normalizeSafePluginProvider(plugin.metadata?.credentialProvider) ||
      explicitPluginCredentialProviders[0] ||
      '';
    const safeQuotaProvider = normalizeSafePluginProvider(plugin.quotaProvider);
    const rawPrimaryOAuthProvider = normalizeSafePluginProvider(plugin.oauthProvider);
    const primaryOAuthProvider =
      rawPrimaryOAuthProvider && survivingDeclared.includes(rawPrimaryOAuthProvider)
        ? rawPrimaryOAuthProvider
        : survivingDeclared[0];
    const manifest = manifestsByPluginId[plugin.id];

    for (const normalizedId of survivingDeclared) {
      const entry = plugin.oauthProviderEntries?.find(
        (item) => normalizeProviderSlug(item.identifier) === normalizedId
      );
      const providerMeta = manifest?.providers?.[normalizedId];
      const oauthMeta = providerMeta?.oauth;
      const rawLogo = entry?.logo?.trim() || providerMeta?.logo?.trim() || pluginLogo;
      const rawLogoDark =
        entry?.logoDark?.trim() || providerMeta?.logoDark?.trim() || rawLogo;
      const resolvedIcon = rawLogo ? resolveOwnedPluginImageURL(plugin.id, rawLogo, apiBase) : '';
      const resolvedIconDark = rawLogoDark
        ? resolveOwnedPluginImageURL(plugin.id, rawLogoDark, apiBase)
        : '';
      const explicitEntryCredentialProvider = normalizeSafePluginProvider(
        entry?.credentialProvider
      );
      const credentialProvider =
        explicitEntryCredentialProvider ||
        explicitPluginCredentialProvider ||
        (isMultiEntry
          ? primaryOAuthProvider || safePluginIdFallback || normalizedId
          : normalizedId);
      const credentialProviders = explicitEntryCredentialProvider
        ? dedupeSafePluginProviders([explicitEntryCredentialProvider, normalizedId])
        : dedupeSafePluginProviders([
            credentialProvider,
            ...explicitPluginCredentialProviders,
            ...(isMultiEntry ? [primaryOAuthProvider, safePluginIdFallback] : []),
            normalizedId,
            safeQuotaProvider,
          ]);

      const title =
        resolveProviderDisplayName(providerMeta, locale) ||
        (entry?.name ? decodePlainHtmlEntities(entry.name).trim().slice(0, 64) : '') ||
        pluginTitle;

      const rawFlow = oauthMeta?.flow === 'device' || oauthMeta?.flow === 'browser'
        ? oauthMeta.flow
        : entry?.flow === 'device' || entry?.flow === 'browser'
          ? entry.flow
          : 'browser';
      const supportsCallbackRaw =
        typeof oauthMeta?.supportsCallback === 'boolean'
          ? oauthMeta.supportsCallback
          : typeof entry?.supportsCallback === 'boolean'
            ? entry.supportsCallback
            : true;
      const regionRaw =
        typeof oauthMeta?.region === 'string'
          ? oauthMeta.region
          : typeof entry?.region === 'string'
            ? entry.region
            : '';
      const descriptionRaw = oauthMeta?.description ?? entry?.description;
      const callbackHintRaw = oauthMeta?.callbackHint ?? entry?.callbackHint;
      const callbackPlaceholderRaw = oauthMeta?.callbackPlaceholder ?? entry?.callbackPlaceholder;
      const description = pickSanitizedLocalizedText(descriptionRaw, locale, 240);
      const callbackHint = pickSanitizedLocalizedText(callbackHintRaw, locale, 240);
      const callbackPlaceholder = pickSanitizedLocalizedText(callbackPlaceholderRaw, locale, 160);
      const region = regionRaw.trim().slice(0, 48);

      cards.push({
        kind: 'plugin',
        id: normalizedId,
        pluginId: plugin.id,
        credentialProvider,
        credentialProviders,
        title,
        icon: resolvedIcon,
        ...(resolvedIconDark ? { iconDark: resolvedIconDark } : {}),
        flow: rawFlow,
        supportsCallback: supportsCallbackRaw,
        ...(region ? { region } : {}),
        ...(description ? { description } : {}),
        ...(callbackHint ? { callbackHint } : {}),
        ...(callbackPlaceholder ? { callbackPlaceholder } : {}),
      });
    }
  }

  return cards;
};

export const resolveCredentialProviderForEntry = (
  card: OAuthProviderCard | PluginOAuthProviderCard | undefined,
  entryId: string
): string => {
  const normalizedEntryId = normalizeProviderSlug(entryId);
  if (card?.kind !== 'plugin') {
    return normalizedEntryId || normalizeProviderSlug(card?.id) || '';
  }
  const explicit = normalizeSafePluginProvider(card.credentialProvider);
  if (explicit) return explicit;
  return (
    normalizeSafePluginProvider(entryId) ||
    normalizeSafePluginProvider(card.id) ||
    normalizeSafePluginProvider(card.pluginId) ||
    ''
  );
};
export const resolveCredentialProvidersForEntry = (
  card: OAuthProviderCard | PluginOAuthProviderCard | undefined,
  entryId: string
): string[] => {
  const primary = resolveCredentialProviderForEntry(card, entryId);
  if (card?.kind !== 'plugin') {
    return primary ? [primary] : [];
  }
  return dedupeSafePluginProviders([primary, ...(card.credentialProviders ?? []), entryId]);
};

export { normalizeProviderSlug };
