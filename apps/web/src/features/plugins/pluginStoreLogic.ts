import type { PluginListEntry, PluginStoreEntry } from '@/types';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import {
  classifyPluginStoreOrigin,
  getPluginRepositorySlug,
  isCpampPluginStoreSource,
  isDefaultPluginStoreSource,
  type PluginStoreOriginTrust,
} from './pluginResources';

/**
 * Store shelves, in fixed display order.
 *  1. `cpamp-official`    — CPAMP Plugins Store entries published under cpamp-hq.
 *  2. `cpa-official`      — CLIProxyAPI default store (router-for-me or any other repo).
 *  3. `cpamp-community`   — CPAMP Plugins Store entries from third-party repositories.
 *  4. `custom`            — everything from another configured source.
 */
export type StoreShelf = 'cpamp-official' | 'cpa-official' | 'cpamp-community' | 'custom';

export const STORE_SHELF_ORDER: readonly StoreShelf[] = [
  'cpamp-official',
  'cpa-official',
  'cpamp-community',
  'custom',
];

export type StoreAdaptationFilter = 'all' | 'adapted' | 'native';

export type StoreSourceFilter = 'all' | 'cpamp' | 'official' | 'custom';

export interface StorePluginFilterOptions {
  query?: string;
  statusFilter?: 'all' | 'installed' | 'notInstalled' | 'updates';
  sourceFilter?: StoreSourceFilter;
  adaptationFilter?: StoreAdaptationFilter;
  installedPluginsById?: ReadonlyMap<string, PluginListEntry>;
}

export interface StoreShelfGroup {
  shelf: StoreShelf;
  plugins: PluginStoreEntry[];
}

export type StoreEntryInstallConflict =
  | {
      kind: 'different-source';
      installedSourceId: string;
    }
  | {
      kind: 'different-plugin';
      installedAuthor: string;
      installedName: string;
      installedRepository: string;
    };

const normalizeRepositoryPair = (repository: string): string => {
  const slug = getPluginRepositorySlug(decodePlainHtmlEntities(repository)).trim().toLowerCase();
  if (!slug) return '';
  const parts = slug.split('/').filter(Boolean);
  return parts.length === 2 ? `${parts[0]}/${parts[1]}` : '';
};

export const buildInstalledPluginsMap = (
  plugins: readonly PluginListEntry[]
): ReadonlyMap<string, PluginListEntry> => {
  const map = new Map<string, PluginListEntry>();
  for (const plugin of plugins) {
    if (plugin.id) map.set(plugin.id, plugin);
  }
  return map;
};

/**
 * Detects when a store entry marked `installed: true` by CPA actually collides
 * with a different locally installed plugin that shares the same `id`:
 *  1. CPA reports `installSourceStatus === 'different'` (installed from another store source).
 *  2. For non-`matched` entries (`assumed`, `unknown`, or legacy CPA without provenance),
 *     compare against the locally registered plugin metadata (repository first, then author).
 */
export const resolveStoreEntryInstallConflict = (
  entry: PluginStoreEntry,
  installedPluginsById?: ReadonlyMap<string, PluginListEntry>
): StoreEntryInstallConflict | null => {
  if (!entry.installed) return null;

  const sourceStatus = (entry.installSourceStatus ?? '').trim().toLowerCase();
  if (sourceStatus === 'different') {
    return {
      kind: 'different-source',
      installedSourceId: decodePlainHtmlEntities(entry.installedSourceId ?? '').trim(),
    };
  }
  if (sourceStatus === 'matched') {
    return null;
  }

  const localPlugin = installedPluginsById?.get(entry.id);
  const localMeta = localPlugin?.metadata;
  if (!localMeta) return null;

  const localRepo = normalizeRepositoryPair(localMeta.githubRepository);
  const entryRepo = normalizeRepositoryPair(entry.repository);
  const hasRepoComparison = Boolean(localRepo && entryRepo);
  if (hasRepoComparison && localRepo === entryRepo) {
    return null;
  }

  const localAuthor = decodePlainHtmlEntities(localMeta.author).trim().toLowerCase();
  const localAuthorCompact = localAuthor.replace(/[\s_-]+/g, '');

  const candidateAuthors = new Set<string>();
  const addCandidate = (raw: string) => {
    const normalized = decodePlainHtmlEntities(raw).trim().toLowerCase();
    if (!normalized) return;
    candidateAuthors.add(normalized);
    const compact = normalized.replace(/[\s_-]+/g, '');
    if (compact) candidateAuthors.add(compact);
  };
  addCandidate(entry.author);
  addCandidate(entryRepo.split('/')[0] ?? '');

  const hasAuthorComparison = Boolean(localAuthor && candidateAuthors.size > 0);
  const authorMatches =
    hasAuthorComparison &&
    (candidateAuthors.has(localAuthor) ||
      (localAuthorCompact !== '' && candidateAuthors.has(localAuthorCompact)));
  if (authorMatches) {
    return null;
  }

  if (!hasRepoComparison && !hasAuthorComparison) {
    return null;
  }

  return {
    kind: 'different-plugin',
    installedAuthor: decodePlainHtmlEntities(localMeta.author).trim(),
    installedName: decodePlainHtmlEntities(localMeta.name).trim(),
    installedRepository: localRepo,
  };
};

export const isStoreEntryEffectiveInstalled = (
  entry: PluginStoreEntry,
  conflict: StoreEntryInstallConflict | null
): boolean => entry.installed && conflict === null;

export const isStoreEntryEffectiveUpdate = (
  entry: PluginStoreEntry,
  conflict: StoreEntryInstallConflict | null
): boolean => entry.installed && conflict === null && entry.updateAvailable;

const SHELF_BY_TRUST: Record<PluginStoreOriginTrust, StoreShelf> = {
  cpamp: 'cpamp-official',
  official: 'cpa-official',
  'official-source': 'cpa-official',
  'cpamp-community': 'cpamp-community',
  'third-party': 'custom',
};

export const getStorePluginShelf = (entry: PluginStoreEntry): StoreShelf =>
  SHELF_BY_TRUST[classifyPluginStoreOrigin(entry)];

export const sortStorePluginsByShelf = (entries: readonly PluginStoreEntry[]): PluginStoreEntry[] => {
  const rank = (entry: PluginStoreEntry) => STORE_SHELF_ORDER.indexOf(getStorePluginShelf(entry));
  return [...entries]
    .map((entry, index) => ({ entry, index }))
    .sort((left, right) => {
      const byShelf = rank(left.entry) - rank(right.entry);
      return byShelf !== 0 ? byShelf : left.index - right.index;
    })
    .map(({ entry }) => entry);
};

export const groupStorePluginsByShelf = (
  entries: readonly PluginStoreEntry[]
): StoreShelfGroup[] =>
  STORE_SHELF_ORDER.map((shelf) => ({
    shelf,
    plugins: entries.filter((entry) => getStorePluginShelf(entry) === shelf),
  })).filter((group) => group.plugins.length > 0);

export const countStoreShelves = (entries: readonly PluginStoreEntry[]): number =>
  STORE_SHELF_ORDER.filter((shelf) => entries.some((entry) => getStorePluginShelf(entry) === shelf))
    .length;

export const matchesStoreSourceFilter = (
  entry: PluginStoreEntry,
  sourceFilter: StoreSourceFilter
): boolean => {
  switch (sourceFilter) {
    case 'all':
      return true;
    case 'cpamp':
      return isCpampPluginStoreSource(entry) || classifyPluginStoreOrigin(entry) === 'cpamp';
    case 'official':
      return (
        !isCpampPluginStoreSource(entry) && isDefaultPluginStoreSource(entry)
      );
    case 'custom':
      return (
        !isCpampPluginStoreSource(entry) && !isDefaultPluginStoreSource(entry)
      );
    default:
      return true;
  }
};

export const matchesStoreAdaptationFilter = (entry: PluginStoreEntry, filter: StoreAdaptationFilter): boolean => {
  switch (filter) {
    case 'all':
      return true;
    case 'adapted':
      return entry.cpampAdaptation?.tier === 'native' || entry.cpampAdaptation?.tier === 'compatible';
    case 'native':
      return entry.cpampAdaptation?.tier === 'native';
    default:
      return true;
  }
};

export const matchesStoreStatusFilter = (
  entry: PluginStoreEntry,
  statusFilter: StorePluginFilterOptions['statusFilter'],
  conflict: StoreEntryInstallConflict | null = null
): boolean => {
  const effectiveInstalled = isStoreEntryEffectiveInstalled(entry, conflict);
  switch (statusFilter) {
    case 'installed':
      return effectiveInstalled;
    case 'notInstalled':
      return !effectiveInstalled;
    case 'updates':
      return isStoreEntryEffectiveUpdate(entry, conflict);
    default:
      return true;
  }
};

export const matchesStoreQuery = (entry: PluginStoreEntry, query: string): boolean => {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  const haystack = [
    entry.id,
    entry.name,
    entry.description,
    entry.author,
    entry.repository,
    entry.license,
    entry.sourceId,
    entry.sourceName,
    entry.sourceUrl,
    ...entry.tags,
  ]
    .filter(Boolean)
    .join(' ')
    .toLowerCase();
  return haystack.includes(needle);
};

export const filterStorePlugins = (
  entries: readonly PluginStoreEntry[],
  options: StorePluginFilterOptions = {}
): PluginStoreEntry[] => {
  const {
    query = '',
    statusFilter = 'all',
    sourceFilter = 'all',
    adaptationFilter = 'all',
    installedPluginsById,
  } = options;
  return entries.filter((entry) => {
    const conflict = resolveStoreEntryInstallConflict(entry, installedPluginsById);
    return (
      matchesStoreStatusFilter(entry, statusFilter, conflict) &&
      matchesStoreSourceFilter(entry, sourceFilter) &&
      matchesStoreAdaptationFilter(entry, adaptationFilter) &&
      matchesStoreQuery(entry, query)
    );
  });
};

/**
 * Maps the authoritative CPAMP adaptation capability identifiers to compact
 * display chips. Unknown identifiers are dropped so a registry cannot inject
 * arbitrary text into the card.
 */
export const CPAMP_NATIVE_CAPABILITY_CHIPS: readonly string[] = [
  'native-kit',
  'host-bridge-v1',
  'drawer-tabs',
  'oauth-grid',
] as const;
