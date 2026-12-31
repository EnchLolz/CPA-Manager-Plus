import type { PluginListEntry, PluginMenu, PluginStoreEntry } from '@/types';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import {
  getPluginTitle,
  isOwnedPluginDocumentPath,
  isSupportedPluginResourcePath,
  PLUGIN_RESOURCE_PATH_PREFIX,
  resolvePluginAssetURL,
} from '@/utils/pluginAssets';

export {
  getPluginTitle,
  isSupportedPluginResourcePath,
  PLUGIN_RESOURCE_PATH_PREFIX,
  resolvePluginAssetURL,
};

export const PLUGIN_RESOURCES_REFRESH_EVENT = 'plugin-resources-refresh';
export const PLUGIN_RESOURCES_SETTLE_REFRESH_DELAY_MS = 1600;

let pendingDelayedNotifyTimer: ReturnType<typeof setTimeout> | null = null;

export const notifyPluginResourcesChanged = (options?: { delayMs?: number }) => {
  const dispatch = () => window.dispatchEvent(new Event(PLUGIN_RESOURCES_REFRESH_EVENT));
  const delayMs = options?.delayMs ?? 0;
  if (delayMs > 0) {
    if (pendingDelayedNotifyTimer !== null) {
      globalThis.clearTimeout(pendingDelayedNotifyTimer);
    }
    pendingDelayedNotifyTimer = globalThis.setTimeout(() => {
      pendingDelayedNotifyTimer = null;
      dispatch();
    }, delayMs);
    return;
  }
  dispatch();
};

// Plugin management stays reachable whenever the deployment can serve plugins,
// including while the global switch is off. That page is where the switch lives,
// and its disabled state renders an explicit "the global switch is off" notice,
// so hiding the entry would leave an administrator with no way back on besides
// editing config by hand. Only the plugin's own menus depend on the switch.
export const isPluginManagementNavVisible = ({
  supportsPlugin,
}: {
  supportsPlugin: boolean;
}) => supportsPlugin;

export const isPluginResourceNavVisible = ({
  supportsPlugin,
  pluginsEnabled,
}: {
  supportsPlugin: boolean;
  pluginsEnabled?: boolean | null;
}) => supportsPlugin && pluginsEnabled === true;

export interface PluginResourceEntry {
  pluginID: string;
  pluginTitle: string;
  pluginLogo: string;
  menuIndex: number;
  menu: PluginMenu;
  label: string;
  description: string;
  route: string;
}

export const buildPluginResourceRoute = (pluginID: string, menuIndex: number) =>
  `/plugin-pages/${encodeURIComponent(pluginID)}/${menuIndex}`;

export const buildRepositoryURL = (repository: string) => {
  const trimmed = repository.trim();
  if (!trimmed) return '';
  if (/^https?:\/\//i.test(trimmed)) return trimmed;
  return `https://github.com/${trimmed.replace(/^\/+/, '')}`;
};

export const OFFICIAL_PLUGIN_REPO_PREFIX = 'https://github.com/router-for-me/';
export const DEFAULT_PLUGIN_STORE_SOURCE_ID = 'official';
export const DEFAULT_PLUGIN_STORE_SOURCE_URL =
  'https://raw.githubusercontent.com/router-for-me/CLIProxyAPI-Plugins-Store/main/registry.json';
export const DEFAULT_PLUGIN_STORE_SOURCE_URLS: readonly string[] = [
  DEFAULT_PLUGIN_STORE_SOURCE_URL,
];

export const CPAMP_PLUGIN_STORE_OWNER = 'cpamp-hq';
export const CPAMP_PLUGIN_STORE_SOURCE_NAME = 'CPAMP Plugins Store';
export const CPAMP_PLUGIN_STORE_SOURCE_URL =
  'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json';
export const CPAMP_PLUGIN_STORE_SOURCE_URLS: readonly string[] = [
  CPAMP_PLUGIN_STORE_SOURCE_URL,
  'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
  'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/community.json',
];
export const CPAMP_PLUGIN_STORE_ADAPTED_INDEX_URL =
  'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/adapted.json';

export type PluginStoreOriginTrust =
  | 'cpamp'
  | 'official'
  | 'cpamp-community'
  | 'official-source'
  | 'third-party';

export const normalizePluginStoreSourceURL = (url: unknown): string => {
  if (typeof url !== 'string') return '';
  const trimmed = url.trim();
  if (!trimmed) return '';
  // 1:1 client mirror of the backend `sameExactHTTPSURL` parser: an exact
  // `https://{host}{path}` URL with no port, userinfo, query, fragment,
  // backslash, percent-encoding, traversal, or trailing slash.
  if (
    /\s/.test(trimmed) ||
    trimmed.includes('\\') ||
    trimmed.includes('?') ||
    trimmed.includes('#') ||
    trimmed.includes('%') ||
    trimmed.includes('..') ||
    trimmed.includes('/./') ||
    trimmed.endsWith('/')
  ) {
    return '';
  }
  const authorityMatch = /^https:\/\/([^/?#@:\\]+)(\/.*)$/i.exec(trimmed);
  if (!authorityMatch) return '';
  const rawPath = authorityMatch[2];
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return '';
  }
  if (
    parsed.protocol !== 'https:' ||
    parsed.port !== '' ||
    parsed.username !== '' ||
    parsed.password !== '' ||
    parsed.search !== '' ||
    parsed.hash !== ''
  ) {
    return '';
  }
  // `new URL()` collapses dot segments; demand the raw path survive verbatim.
  if (parsed.pathname !== rawPath) return '';
  return `https://${parsed.hostname.toLowerCase()}${parsed.pathname}`;
};

export const isCpampPluginStoreSource = (
  sourceOrEntry: Pick<PluginStoreEntry, 'isCpamp' | 'sourceUrl'> &
    Partial<Pick<PluginStoreEntry, 'sourceName' | 'sourceId'>>
): boolean => {
  // Trust an explicit backend classification first: a backend `false` must
  // never be overridden by the client URL heuristic.
  if (typeof sourceOrEntry.isCpamp === 'boolean') return sourceOrEntry.isCpamp;
  const normalized = normalizePluginStoreSourceURL(sourceOrEntry.sourceUrl);
  return Boolean(normalized) && CPAMP_PLUGIN_STORE_SOURCE_URLS.includes(normalized);
};

export const isDefaultPluginStoreSource = (
  entry: Pick<PluginStoreEntry, 'sourceId' | 'sourceName'> &
    Partial<Pick<PluginStoreEntry, 'sourceUrl'>>
): boolean => {
  if ((entry.sourceId ?? '').trim().toLowerCase() !== DEFAULT_PLUGIN_STORE_SOURCE_ID) {
    return false;
  }
  if (entry.sourceUrl === undefined || entry.sourceUrl === null) {
    return true;
  }
  if (typeof entry.sourceUrl !== 'string') {
    return false;
  }
  const rawSourceUrl = entry.sourceUrl.trim();
  if (!rawSourceUrl) {
    return true;
  }
  const normalized = normalizePluginStoreSourceURL(rawSourceUrl);
  return Boolean(normalized) && DEFAULT_PLUGIN_STORE_SOURCE_URLS.includes(normalized);
};

export const getPluginRepositorySlug = (repository: string): string => {
  const trimmed = repository.trim();
  if (!trimmed) return '';
  const withoutHost = /^https?:\/\/[^/]+\/(.+)$/i.exec(trimmed)?.[1] ?? trimmed;
  const segments = withoutHost.split('/');
  const owner = (segments[0] ?? '').trim();
  if (!owner) return '';
  if (segments.length === 1) return owner;
  const repo = (segments[1] ?? '').trim().replace(/\.git$/i, '').trim();
  if (!repo) return '';
  return `${owner}/${repo}`;
};

const GITHUB_OWNER_PATTERN = /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$/;
const GITHUB_REPO_PATTERN = /^[A-Za-z0-9._-]{1,100}$/;
const STRICT_GITHUB_REPOSITORY_PREFIX = 'https://github.com/';

export const isValidGitHubRepositoryOwnerAndRepo = (owner: string, repo: string): boolean =>
  GITHUB_OWNER_PATTERN.test(owner) &&
  GITHUB_REPO_PATTERN.test(repo) &&
  repo !== '.' &&
  repo !== '..' &&
  !repo.includes('..');

/**
 * 1:1 client mirror of the backend `CanonicalGitHubRepository` parser
 * (`internal/service/pluginstore/classify.go`): an explicit
 * `https://github.com/{owner}/{repo}` URL, with no port, userinfo, query,
 * fragment, backslash, traversal, percent-encoding, or trailing slash, and no
 * `.git` suffix. The owner is matched case-insensitively against `owner`.
 */
const isStrictGitHubRepository = (repository: string, owner: string): boolean => {
  if (typeof repository !== 'string') return false;
  const trimmed = repository.trim();
  if (
    !trimmed ||
    trimmed.includes('\\') ||
    trimmed.includes('..') ||
    trimmed.includes('?') ||
    trimmed.includes('#') ||
    trimmed.includes('%') ||
    trimmed.toLowerCase().indexOf(STRICT_GITHUB_REPOSITORY_PREFIX) !== 0
  ) {
    return false;
  }
  const path = trimmed.slice(STRICT_GITHUB_REPOSITORY_PREFIX.length);
  if (!path || path.startsWith('/') || path.endsWith('/')) {
    return false;
  }
  const segments = path.split('/');
  if (segments.length !== 2 || !segments[0] || !segments[1]) {
    return false;
  }
  const [rawOwner, rawRepo] = segments;
  if (!GITHUB_OWNER_PATTERN.test(rawOwner)) {
    return false;
  }
  if (rawOwner.toLowerCase() !== owner) {
    return false;
  }
  if (
    rawRepo.toLowerCase().endsWith('.git') ||
    !isValidGitHubRepositoryOwnerAndRepo(rawOwner, rawRepo)
  ) {
    return false;
  }
  return true;
};

export const isOfficialRepository = (repository: string): boolean => {
  if (typeof repository !== 'string') return false;
  const trimmed = repository.trim();
  if (!trimmed) return false;
  // Existing official classification accepts bare `router-for-me/<repo>` slugs.
  if (!/^https?:\/\//i.test(trimmed)) {
    if (
      /\s/.test(trimmed) ||
      trimmed.includes('\\') ||
      trimmed.includes('?') ||
      trimmed.includes('#') ||
      trimmed.includes('%') ||
      trimmed.includes('..') ||
      trimmed.startsWith('/') ||
      trimmed.endsWith('/')
    ) {
      return false;
    }
    const segments = trimmed.split('/');
    if (segments.length !== 2) return false;
    const [rawOwner, rawRepo] = segments;
    if (!rawOwner || !rawRepo) return false;
    if (rawOwner.toLowerCase() !== 'router-for-me') return false;
    if (
      rawRepo === '.' ||
      rawRepo === '..' ||
      rawRepo.toLowerCase().endsWith('.git') ||
      !GITHUB_REPO_PATTERN.test(rawRepo)
    ) {
      return false;
    }
    return true;
  }
  return isStrictGitHubRepository(trimmed, 'router-for-me');
};

export const isCpampRepository = (repository: string): boolean => {
  if (typeof repository !== 'string') return false;
  const trimmed = repository.trim();
  // Only an explicit `https://github.com/cpamp-hq/<repo>` URL qualifies.
  if (!/^https:\/\//i.test(trimmed)) return false;
  return isStrictGitHubRepository(trimmed, CPAMP_PLUGIN_STORE_OWNER);
};

export const classifyPluginStoreOrigin = (entry: PluginStoreEntry): PluginStoreOriginTrust => {
  const cpampSource = isCpampPluginStoreSource(entry);
  // Trust an explicit backend classification first: a backend `false` must
  // never be overridden by the looser client-side URL heuristic.
  const cpampRepo =
    typeof entry.isCpampRepository === 'boolean'
      ? entry.isCpampRepository
      : isCpampRepository(entry.repository);
  // A recognized CPAMP Plugins Store source always owns the trust decision,
  // even when the entry also happens to carry the default source id.
  if (cpampSource) {
    return cpampRepo ? 'cpamp' : 'cpamp-community';
  }
  const officialSource = isDefaultPluginStoreSource(entry);
  const officialRepo = isOfficialRepository(entry.repository);
  if (officialSource) {
    return officialRepo ? 'official' : 'official-source';
  }
  return 'third-party';
};

export const isTrustedOfficialStorePlugin = (entry: PluginStoreEntry): boolean => {
  const trust = classifyPluginStoreOrigin(entry);
  return trust === 'cpamp' || trust === 'official';
};

export const isOfficialPlugin = (entry: PluginStoreEntry): boolean =>
  isDefaultPluginStoreSource(entry) && isOfficialRepository(entry.repository);

export const getPluginConfirmToken = (entry: PluginStoreEntry): string =>
  getPluginRepositorySlug(entry.repository) || entry.id;

export const collectPluginResourceEntries = (
  plugins: PluginListEntry[]
): PluginResourceEntry[] =>
  plugins.flatMap((plugin) => {
    if (!plugin.effectiveEnabled || plugin.fused === true) return [];

    const pluginTitle = decodePlainHtmlEntities(getPluginTitle(plugin)).trim() || plugin.id;
    const pluginLogo = plugin.logo || plugin.metadata?.logo || '';

    return plugin.menus
      .map((menu, menuIndex): PluginResourceEntry | null => {
        const path = menu.path.trim();
        if (!isOwnedPluginDocumentPath(plugin.id, path)) return null;

        const menuLabel = decodePlainHtmlEntities(menu.menu).trim();
        const menuDescription = decodePlainHtmlEntities(menu.description).trim();
        return {
          pluginID: plugin.id,
          pluginTitle,
          pluginLogo,
          menuIndex,
          menu: { ...menu, path },
          label: menuLabel || pluginTitle,
          description: menuDescription || pluginTitle,
          route: buildPluginResourceRoute(plugin.id, menuIndex),
        };
      })
      .filter((entry): entry is PluginResourceEntry => Boolean(entry));
  });
