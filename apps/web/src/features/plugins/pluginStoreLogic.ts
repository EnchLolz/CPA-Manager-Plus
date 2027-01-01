import type {
  PluginListEntry,
  PluginListResponse,
  PluginStoreEntry,
  PluginStoreResponse,
  PluginStoreSource,
  PluginStoreSourceError,
} from '@/types';
import { decodePlainHtmlEntities } from '@/utils/plainHtmlEntities';
import {
  classifyPluginStoreOrigin,
  getPluginRepositorySlug,
  isCpampPluginStoreSource,
  isDefaultPluginStoreSource,
  isTrustedOfficialStorePlugin,
  type PluginStoreOriginTrust,
} from './pluginResources';
import { pluginVersionMatches } from './pluginPolling';
import { supportsPluginVersionSelection } from './pluginReleaseVersions';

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
  sources?: readonly PluginStoreSource[];
  sourceErrors?: readonly PluginStoreSourceError[];
  provenanceByEntryKey?: ReadonlyMap<string, StoreEntryProvenanceResolution>;
}

export interface StoreShelfGroup {
  shelf: StoreShelf;
  plugins: PluginStoreEntry[];
}

export type PluginProvenanceStatus =
  | 'not_installed'
  | 'matched'
  | 'conflict'
  | 'unknown'
  | 'assumed';

export type PluginProvenanceReasonCode =
  | 'matched_unique_source'
  | 'multiple_matched_sources'
  | 'source_fields_contradictory'
  | 'different_source'
  | 'different_plugin'
  | 'repository_mismatch'
  | 'subpath_mismatch'
  | 'original_source_unreachable'
  | 'original_source_missing'
  | 'unknown_source'
  | 'legacy_cpa_missing_provenance'
  | 'assumed_source_only'
  | 'manual_local_install'
  | 'disabled_cannot_preserve_state'
  | 'auth_required_unconfigured'
  | 'target_version_unresolvable';

export interface PluginAllowedActions {
  install: boolean;
  update: boolean;
  reinstall: boolean;
  uninstall: boolean;
  manage: boolean;
}

export interface PluginActionBlockReasons {
  update?: PluginProvenanceReasonCode;
  reinstall?: PluginProvenanceReasonCode;
  uninstall?: PluginProvenanceReasonCode;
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
    }
  | {
      kind: 'multiple-matched';
      matchedSourceIds: string[];
    }
  | {
      kind: 'source-contradiction';
      installedSourceId: string;
    }
  | {
      kind: 'repository-mismatch';
      installedRepository: string;
      entryRepository: string;
      subpathOnly: boolean;
    };

export interface ResolvePluginProvenanceInput {
  pluginId: string;
  installedPlugin?: PluginListEntry | null;
  storeEntries: readonly PluginStoreEntry[];
  sources?: readonly PluginStoreSource[];
  sourceErrors?: readonly PluginStoreSourceError[];
}

export interface PluginInstallProvenanceResolution {
  pluginId: string;
  status: PluginProvenanceStatus;
  selectedEntry: PluginStoreEntry | null;
  selectedStoreId: string | null;
  assumedEntry: PluginStoreEntry | null;
  installedSourceId: string;
  originalSourceError: PluginStoreSourceError | null;
  allowedActions: PluginAllowedActions;
  actionBlockReasons: PluginActionBlockReasons;
  reasons: PluginProvenanceReasonCode[];
  conflict: StoreEntryInstallConflict | null;
}

export interface StoreEntryProvenanceResolution {
  entryKey: string;
  pluginId: string;
  status: PluginProvenanceStatus;
  selectedEntry: PluginStoreEntry | null;
  selectedStoreId: string | null;
  installedSourceId: string;
  originalSourceError: PluginStoreSourceError | null;
  allowedActions: PluginAllowedActions;
  actionBlockReasons: PluginActionBlockReasons;
  reasons: PluginProvenanceReasonCode[];
  conflict: StoreEntryInstallConflict | null;
}

export interface StorePluginStats {
  total: number;
  installed: number;
  notInstalled: number;
  updates: number;
}

export type PluginOperationKind = 'install' | 'update' | 'reinstall' | 'delete';

export interface PluginOperationSnapshot {
  action: PluginOperationKind;
  scopeKey: string;
  pluginId: string;
  storeId: string;
  sourceId: string;
  sourceUrl: string;
  repositoryIdentity: string;
  rawRepository: string;
  trustTier: PluginStoreOriginTrust;
  isTrustedOfficial: boolean;
  authRequired: boolean;
  authConfigured: boolean;
  installType: string;
  installedVersion: string;
  installedPath: string;
  targetVersion: string;
  pinTargetVersion: boolean;
  enabledBefore: boolean | null;
  configuredBefore?: boolean;
  previewInvalid?: boolean;
  runtimeGeneration?: number;
  artifactSha256?: string;
  provenanceStatus: PluginProvenanceStatus;
}

export interface LocalPluginDeleteSnapshot {
  scopeKey: string;
  pluginId: string;
  installedPath: string;
  installedVersion: string;
  runtimeGeneration?: number;
  artifactSha256?: string;
}

export interface PluginMutationLockState {
  activeToken: number | null;
  nextToken: number;
}

export type SnapshotValidationFailureCode =
  | 'scope_changed'
  | 'provenance_changed'
  | 'target_missing'
  | 'repository_changed'
  | 'install_type_changed'
  | 'target_version_changed'
  | 'target_version_unresolvable'
  | 'trust_changed'
  | 'auth_required_unconfigured'
  | 'install_state_changed'
  | 'disabled_cannot_preserve_state'
  | 'runtime_identity_changed'
  | 'delete_incomplete';

export type SnapshotValidationResult =
  | {
      valid: true;
      entry: PluginStoreEntry;
      installedPlugin: PluginListEntry | null;
    }
  | {
      valid: false;
      reason: SnapshotValidationFailureCode;
    };

export const getStoreEntryKey = (
  entry: Pick<PluginStoreEntry, 'storeId' | 'sourceId' | 'id'>
): string => entry.storeId || [entry.sourceId, entry.id].filter(Boolean).join('/') || entry.id;

const GITHUB_HOSTS: Readonly<Record<string, true>> = {
  'github.com': true,
  'www.github.com': true,
};

interface ParsedRepositoryIdentity {
  host: string;
  owner: string;
  repo: string;
  subpath: string[];
  identity: string;
  displayPath: string;
}

/**
 * CPA strips a leading `v`/`V` when resolving pinned version tags (`plugin_store.go`).
 * A bare `"v"` or `"V"` collapses to empty and silently installs latest instead of the
 * confirmed tag, so reject it as a pinned version.
 */
export const isPinnedPluginVersionTag = (version: string): boolean => {
  const trimmed = version.trim();
  if (!trimmed) return false;
  return trimmed.replace(/^v/i, '').trim().length > 0;
};

const parseRepositoryIdentity = (rawRepository: string): ParsedRepositoryIdentity | null => {
  const decoded = decodePlainHtmlEntities(rawRepository).trim();
  if (
    !decoded ||
    /\s/.test(decoded) ||
    decoded.includes('\\') ||
    decoded.includes('?') ||
    decoded.includes('#') ||
    decoded.includes('%') ||
    decoded.includes('..')
  ) {
    return null;
  }

  let host = 'github.com';
  let pathText = decoded;

  if (/^https?:\/\//i.test(decoded)) {
    const schemeMatch = /^https?:\/\/([^/]+)(\/.*)?$/i.exec(decoded);
    if (!schemeMatch) return null;
    const rawPathPart = schemeMatch[2] ?? '';
    if (rawPathPart.split('/').some((segment) => segment === '.' || segment === '..')) {
      return null;
    }
    let parsed: URL;
    try {
      parsed = new URL(decoded);
    } catch {
      return null;
    }
    if (
      (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') ||
      parsed.username !== '' ||
      parsed.password !== '' ||
      parsed.port !== '' ||
      parsed.search !== '' ||
      parsed.hash !== ''
    ) {
      return null;
    }
    const rawHost = parsed.hostname.toLowerCase();
    host = GITHUB_HOSTS[rawHost] ? 'github.com' : rawHost;
    pathText = parsed.pathname.replace(/^\/+/, '');
  } else {
    if (decoded.startsWith('/')) return null;
    const parts = decoded.replace(/\/+$/, '').split('/');
    if (parts.length >= 3 && GITHUB_HOSTS[parts[0].toLowerCase()]) {
      host = 'github.com';
      pathText = parts.slice(1).join('/');
    } else if (parts.length >= 3 && parts[0].includes('.')) {
      host = parts[0].toLowerCase();
      pathText = parts.slice(1).join('/');
    } else {
      pathText = decoded;
    }
  }

  const trimmedPath = pathText.replace(/\/+$/, '');
  if (!trimmedPath) return null;

  const rawSegments = trimmedPath.split('/');
  if (rawSegments.length < 2) return null;
  if (rawSegments.some((segment) => !segment || segment === '.' || segment === '..')) {
    return null;
  }

  const owner = rawSegments[0].trim();
  const repo = rawSegments[1].trim().replace(/\.git$/i, '').trim();
  if (!owner || !repo) return null;

  // Preserve exact case in direct subproject paths (GitHub/Git paths are case-sensitive).
  const subpath = rawSegments.slice(2).map((segment) => segment.trim());
  const normalizedOwner = owner.toLowerCase();
  const normalizedRepo = repo.toLowerCase();
  const identityParts = [host, normalizedOwner, normalizedRepo, ...subpath];
  const displayParts =
    host === 'github.com'
      ? [owner, repo, ...subpath]
      : [host, owner, repo, ...subpath];

  return {
    host,
    owner: normalizedOwner,
    repo: normalizedRepo,
    subpath,
    identity: identityParts.join('/'),
    displayPath: displayParts.join('/'),
  };
};

/**
 * Normalizes a repository URL or bare slug for identity comparison while
 * preserving direct subproject paths (for example
 * `xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus`).
 * Handles URL vs bare slug, `www.github.com`, case differences, trailing `/`
 * and `.git` suffixes without collapsing distinct subprojects into one identity.
 */
export const normalizePluginRepositoryIdentity = (repository: string): string =>
  parseRepositoryIdentity(repository)?.identity ?? '';

/**
 * Returns a clean human-readable repository path that preserves direct
 * subproject paths (falling back to the 2-segment slug when unparseable).
 */
export const getPluginRepositoryDisplayPath = (repository: string): string => {
  const parsed = parseRepositoryIdentity(repository);
  if (parsed) return parsed.displayPath;
  return getPluginRepositorySlug(decodePlainHtmlEntities(repository));
};

/**
 * Returns the confirmation token required by the third-party install gate,
 * preserving direct subproject paths so distinct subprojects in one monorepo
 * never collapse into the same confirmation token.
 */
export const getPluginConfirmTokenForEntry = (entry: PluginStoreEntry): string =>
  getPluginRepositoryDisplayPath(entry.repository) || entry.id;

const getRepositoryRootKey = (repository: string): string => {
  const parsed = parseRepositoryIdentity(repository);
  if (!parsed) return '';
  return `${parsed.host}/${parsed.owner}/${parsed.repo}`;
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

const normalizeProvenanceStatus = (status: string | undefined): string =>
  (status ?? '').trim().toLowerCase();

const normalizeSourceId = (sourceId: string | undefined): string =>
  decodePlainHtmlEntities(sourceId ?? '').trim();

const findSourceError = (
  sourceId: string,
  sourceErrors?: readonly PluginStoreSourceError[]
): PluginStoreSourceError | null => {
  const target = normalizeSourceId(sourceId);
  if (!target || !sourceErrors?.length) return null;
  return (
    sourceErrors.find((item) => normalizeSourceId(item.sourceId) === target) ?? null
  );
};

const checkMetadataConflict = (
  entry: PluginStoreEntry,
  localPlugin: PluginListEntry | null | undefined,
  options: { requireAuthorFallback: boolean }
): StoreEntryInstallConflict | null => {
  const localMeta = localPlugin?.metadata;
  if (!localMeta) return null;

  const localRepoIdentity = normalizePluginRepositoryIdentity(localMeta.githubRepository);
  const entryRepoIdentity = normalizePluginRepositoryIdentity(entry.repository);
  const hasRepoComparison = Boolean(localRepoIdentity && entryRepoIdentity);

  if (hasRepoComparison) {
    if (localRepoIdentity === entryRepoIdentity) {
      return null;
    }
    const subpathOnly =
      getRepositoryRootKey(localMeta.githubRepository) !== '' &&
      getRepositoryRootKey(localMeta.githubRepository) === getRepositoryRootKey(entry.repository);
    return {
      kind: 'repository-mismatch',
      installedRepository: getPluginRepositoryDisplayPath(localMeta.githubRepository),
      entryRepository: getPluginRepositoryDisplayPath(entry.repository),
      subpathOnly,
    };
  }

  if (!options.requireAuthorFallback) {
    return null;
  }

  const localAuthor = decodePlainHtmlEntities(localMeta.author).trim().toLowerCase();
  const localAuthorCompact = localAuthor.replace(/[\s_-]+/g, '');
  const entryParsed = parseRepositoryIdentity(entry.repository);

  const candidateAuthors = new Set<string>();
  const addCandidate = (raw: string) => {
    const normalized = decodePlainHtmlEntities(raw).trim().toLowerCase();
    if (!normalized) return;
    candidateAuthors.add(normalized);
    const compact = normalized.replace(/[\s_-]+/g, '');
    if (compact) candidateAuthors.add(compact);
  };
  addCandidate(entry.author);
  if (entryParsed?.owner) {
    addCandidate(entryParsed.owner);
  }

  const hasAuthorComparison = Boolean(localAuthor && candidateAuthors.size > 0);
  if (!hasAuthorComparison) {
    return null;
  }

  const authorMatches =
    candidateAuthors.has(localAuthor) ||
    (localAuthorCompact !== '' && candidateAuthors.has(localAuthorCompact));
  if (authorMatches) {
    return null;
  }

  return {
    kind: 'different-plugin',
    installedAuthor: decodePlainHtmlEntities(localMeta.author).trim(),
    installedName: decodePlainHtmlEntities(localMeta.name).trim(),
    installedRepository: getPluginRepositoryDisplayPath(localMeta.githubRepository),
  };
};

const isPluginEnabledForWrite = (
  installedPlugin: PluginListEntry | null | undefined,
  entry: PluginStoreEntry
): boolean => {
  if (
    installedPlugin &&
    (installedPlugin.enabled !== true || installedPlugin.unavailable?.includes('enabled'))
  ) {
    return false;
  }
  if (entry.enabled !== true) {
    return false;
  }
  return Boolean(installedPlugin || entry.installed);
};


/**
 * Resolves authoritative installation provenance for a single plugin ID across
 * all store candidates, local runtime metadata, and source errors.
 *
 * Shared by both Installed Plugins (`PluginsPage`) and Plugin Store
 * (`PluginStorePage`) so display, filtering, menu availability, and final
 * mutation targets always derive from one decision.
 */
export const resolvePluginInstallProvenance = (
  input: ResolvePluginProvenanceInput
): PluginInstallProvenanceResolution => {
  const { pluginId, installedPlugin = null, storeEntries, sourceErrors = [] } = input;
  const candidates = storeEntries.filter((entry) => entry.id === pluginId);
  const hasLocalInstall =
    Boolean(installedPlugin) ||
    candidates.some((entry) => entry.installed || entry.configured || entry.registered);

  if (!hasLocalInstall) {
    return {
      pluginId,
      status: 'not_installed',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: candidates.length > 0,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: false,
      },
      actionBlockReasons: {},
      reasons: [],
      conflict: null,
    };
  }

  const installedSourceIds = new Set<string>();
  for (const candidate of candidates) {
    const reportedSourceId = normalizeSourceId(candidate.installedSourceId);
    if (reportedSourceId) installedSourceIds.add(reportedSourceId);
  }
  const uniqueInstalledSourceId =
    installedSourceIds.size === 1 ? Array.from(installedSourceIds)[0] : '';

  const matchedCandidates = candidates.filter(
    (entry) => normalizeProvenanceStatus(entry.installSourceStatus) === 'matched'
  );
  const differentCandidates = candidates.filter(
    (entry) => normalizeProvenanceStatus(entry.installSourceStatus) === 'different'
  );
  const assumedCandidates = candidates.filter(
    (entry) => normalizeProvenanceStatus(entry.installSourceStatus) === 'assumed'
  );
  const unknownCandidates = candidates.filter(
    (entry) => normalizeProvenanceStatus(entry.installSourceStatus) === 'unknown'
  );
  const missingProvenanceCandidates = candidates.filter(
    (entry) =>
      (entry.installed || entry.configured || entry.registered) &&
      !normalizeProvenanceStatus(entry.installSourceStatus)
  );

  // 1. Multiple matched entries -> ambiguous provenance, block unsafe replacement.
  if (matchedCandidates.length > 1) {
    return {
      pluginId,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: uniqueInstalledSourceId,
      originalSourceError: findSourceError(uniqueInstalledSourceId, sourceErrors),
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'multiple_matched_sources',
        reinstall: 'multiple_matched_sources',
      },
      reasons: ['multiple_matched_sources'],
      conflict: {
        kind: 'multiple-matched',
        matchedSourceIds: matchedCandidates.map((entry) => normalizeSourceId(entry.sourceId)),
      },
    };
  }

  // 2. Contradictory installed_source_id across candidates -> block.
  if (installedSourceIds.size > 1) {
    return {
      pluginId,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'source_fields_contradictory',
        reinstall: 'source_fields_contradictory',
      },
      reasons: ['source_fields_contradictory'],
      conflict: {
        kind: 'source-contradiction',
        installedSourceId: Array.from(installedSourceIds).join(', '),
      },
    };
  }

  // 3. Unique matched candidate -> verify internal consistency and repository identity.
  if (matchedCandidates.length === 1) {
    const candidate = matchedCandidates[0];
    const candidateSourceId = normalizeSourceId(candidate.sourceId);
    const candidateInstalledSourceId = normalizeSourceId(candidate.installedSourceId);
    const siblingSameSourceConflict = candidates.some(
      (sibling) =>
        sibling !== candidate &&
        normalizeSourceId(sibling.sourceId) === candidateSourceId &&
        normalizeProvenanceStatus(sibling.installSourceStatus) !== 'matched'
    );

    if (
      !candidateSourceId ||
      (candidateInstalledSourceId && candidateInstalledSourceId !== candidateSourceId) ||
      (uniqueInstalledSourceId && uniqueInstalledSourceId !== candidateSourceId) ||
      siblingSameSourceConflict
    ) {
      return {
        pluginId,
        status: 'conflict',
        selectedEntry: null,
        selectedStoreId: null,
        assumedEntry: null,
        installedSourceId: uniqueInstalledSourceId || candidateInstalledSourceId,
        originalSourceError: findSourceError(
          uniqueInstalledSourceId || candidateInstalledSourceId,
          sourceErrors
        ),
        allowedActions: {
          install: false,
          update: false,
          reinstall: false,
          uninstall: true,
          manage: true,
        },
        actionBlockReasons: {
          update: 'source_fields_contradictory',
          reinstall: 'source_fields_contradictory',
        },
        reasons: ['source_fields_contradictory'],
        conflict: {
          kind: 'source-contradiction',
          installedSourceId: uniqueInstalledSourceId || candidateInstalledSourceId,
        },
      };
    }

    // Check repository identity mismatch (including direct subproject paths).
    // Self-reported metadata cannot prove provenance on its own, but a concrete
    // repository contradiction blocks automatic replacement.
    const repoConflict = checkMetadataConflict(candidate, installedPlugin, {
      requireAuthorFallback: false,
    });
    if (repoConflict && repoConflict.kind === 'repository-mismatch') {
      const reasonCode: PluginProvenanceReasonCode = repoConflict.subpathOnly
        ? 'subpath_mismatch'
        : 'repository_mismatch';
      return {
        pluginId,
        status: 'conflict',
        selectedEntry: null,
        selectedStoreId: null,
        assumedEntry: null,
        installedSourceId: candidateSourceId,
        originalSourceError: null,
        allowedActions: {
          install: false,
          update: false,
          reinstall: false,
          uninstall: true,
          manage: true,
        },
        actionBlockReasons: {
          update: reasonCode,
          reinstall: reasonCode,
        },
        reasons: [reasonCode],
        conflict: repoConflict,
      };
    }

    const enabledForWrite = isPluginEnabledForWrite(installedPlugin, candidate);
    const missingAuth = Boolean(candidate.authRequired && !candidate.authConfigured);
    const hasPinnedCatalogVersion = isPinnedPluginVersionTag(candidate.version);
    const updateVersionOk =
      hasPinnedCatalogVersion || supportsPluginVersionSelection(candidate.installType);

    const actionBlockReasons: PluginActionBlockReasons = {};
    let allowUpdate = false;
    let allowReinstall = false;

    if (!enabledForWrite) {
      actionBlockReasons.update = 'disabled_cannot_preserve_state';
      actionBlockReasons.reinstall = 'disabled_cannot_preserve_state';
    } else if (missingAuth) {
      if (candidate.updateAvailable) {
        actionBlockReasons.update = 'auth_required_unconfigured';
      }
      actionBlockReasons.reinstall = 'auth_required_unconfigured';
    } else {
      if (candidate.updateAvailable) {
        if (updateVersionOk) {
          allowUpdate = true;
        } else {
          actionBlockReasons.update = 'target_version_unresolvable';
        }
      }
      if (hasPinnedCatalogVersion) {
        allowReinstall = true;
      } else {
        actionBlockReasons.reinstall = 'target_version_unresolvable';
      }
    }

    const reasons: PluginProvenanceReasonCode[] = ['matched_unique_source'];
    if (!enabledForWrite) {
      reasons.push('disabled_cannot_preserve_state');
    } else if (missingAuth) {
      reasons.push('auth_required_unconfigured');
    } else if (!hasPinnedCatalogVersion) {
      reasons.push('target_version_unresolvable');
    }

    return {
      pluginId,
      status: 'matched',
      selectedEntry: candidate,
      selectedStoreId: getStoreEntryKey(candidate),
      assumedEntry: null,
      installedSourceId: candidateSourceId,
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: allowUpdate,
        reinstall: allowReinstall,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons,
      reasons,
      conflict: null,
    };
  }

  // 4. No matched candidate exists. Check if original source is known from
  // `installedSourceId` (e.g. only `different` candidates remain or original source failed).
  if (uniqueInstalledSourceId) {
    const originalSourceError = findSourceError(uniqueInstalledSourceId, sourceErrors);
    const sameSourceEntry = candidates.find(
      (entry) => normalizeSourceId(entry.sourceId) === uniqueInstalledSourceId
    );
    if (sameSourceEntry) {
      // A candidate claims the same sourceId as installedSourceId yet is not `matched`.
      return {
        pluginId,
        status: 'conflict',
        selectedEntry: null,
        selectedStoreId: null,
        assumedEntry: null,
        installedSourceId: uniqueInstalledSourceId,
        originalSourceError,
        allowedActions: {
          install: false,
          update: false,
          reinstall: false,
          uninstall: true,
          manage: true,
        },
        actionBlockReasons: {
          update: 'source_fields_contradictory',
          reinstall: 'source_fields_contradictory',
        },
        reasons: ['source_fields_contradictory'],
        conflict: {
          kind: 'source-contradiction',
          installedSourceId: uniqueInstalledSourceId,
        },
      };
    }

    const reasons: PluginProvenanceReasonCode[] = [];
    if (originalSourceError) {
      reasons.push('original_source_unreachable');
    } else {
      reasons.push('original_source_missing');
    }
    if (differentCandidates.length > 0) {
      reasons.push('different_source');
    }
    const primaryReason = reasons[0];
    return {
      pluginId,
      status: originalSourceError ? 'unknown' : 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: uniqueInstalledSourceId,
      originalSourceError,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: primaryReason,
        reinstall: primaryReason,
      },
      reasons,
      conflict:
        differentCandidates.length > 0
          ? { kind: 'different-source', installedSourceId: uniqueInstalledSourceId }
          : null,
    };
  }

  // 5. Only `different` candidates remain (without an installedSourceId string).
  if (differentCandidates.length > 0) {
    return {
      pluginId,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'different_source',
        reinstall: 'different_source',
      },
      reasons: ['different_source'],
      conflict: { kind: 'different-source', installedSourceId: '' },
    };
  }

  // 6. Assumed candidate(s): check for metadata contradiction first, and never forge `matched`.
  if (assumedCandidates.length > 0 && candidates.length === assumedCandidates.length) {
    if (assumedCandidates.length > 1) {
      return {
        pluginId,
        status: 'unknown',
        selectedEntry: null,
        selectedStoreId: null,
        assumedEntry: null,
        installedSourceId: '',
        originalSourceError: null,
        allowedActions: {
          install: false,
          update: false,
          reinstall: false,
          uninstall: true,
          manage: true,
        },
        actionBlockReasons: {
          update: 'assumed_source_only',
          reinstall: 'assumed_source_only',
        },
        reasons: ['assumed_source_only'],
        conflict: null,
      };
    }
    const assumedEntry = assumedCandidates[0];
    const metadataConflict = checkMetadataConflict(assumedEntry, installedPlugin, {
      requireAuthorFallback: true,
    });
    if (metadataConflict) {
      const reasonCode: PluginProvenanceReasonCode =
        metadataConflict.kind === 'repository-mismatch'
          ? metadataConflict.subpathOnly
            ? 'subpath_mismatch'
            : 'repository_mismatch'
          : 'different_plugin';
      return {
        pluginId,
        status: 'conflict',
        selectedEntry: null,
        selectedStoreId: null,
        assumedEntry: null,
        installedSourceId: '',
        originalSourceError: null,
        allowedActions: {
          install: false,
          update: false,
          reinstall: false,
          uninstall: true,
          manage: true,
        },
        actionBlockReasons: {
          update: reasonCode,
          reinstall: reasonCode,
        },
        reasons: [reasonCode],
        conflict: metadataConflict,
      };
    }

    return {
      pluginId,
      status: 'assumed',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'assumed_source_only',
        reinstall: 'assumed_source_only',
      },
      reasons: ['assumed_source_only'],
      conflict: null,
    };
  }

  // 7. Unknown provenance explicitly reported by CPA.
  if (unknownCandidates.length > 0) {
    return {
      pluginId,
      status: 'unknown',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'unknown_source',
        reinstall: 'unknown_source',
      },
      reasons: ['unknown_source'],
      conflict: null,
    };
  }

  // 8. Legacy CPA without `install_source_status`.
  if (missingProvenanceCandidates.length > 0) {
    return {
      pluginId,
      status: 'unknown',
      selectedEntry: null,
      selectedStoreId: null,
      assumedEntry: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: true,
        manage: true,
      },
      actionBlockReasons: {
        update: 'legacy_cpa_missing_provenance',
        reinstall: 'legacy_cpa_missing_provenance',
      },
      reasons: ['legacy_cpa_missing_provenance'],
      conflict: null,
    };
  }

  // 9. Local manual install or original source removed/delisted with no visible candidates.
  // Never attribute unrelated store source outages when installedSourceId is unknown.
  const fallbackReason: PluginProvenanceReasonCode =
    candidates.length === 0 ? 'manual_local_install' : 'unknown_source';
  return {
    pluginId,
    status: 'unknown',
    selectedEntry: null,
    selectedStoreId: null,
    assumedEntry: null,
    installedSourceId: '',
    originalSourceError: null,
    allowedActions: {
      install: false,
      update: false,
      reinstall: false,
      uninstall: true,
      manage: true,
    },
    actionBlockReasons: {
      update: fallbackReason,
      reinstall: fallbackReason,
    },
    reasons: [fallbackReason],
    conflict: null,
  };
};

export interface BuildPluginProvenanceMapOptions {
  installedPluginsById?: ReadonlyMap<string, PluginListEntry>;
  sources?: readonly PluginStoreSource[];
  sourceErrors?: readonly PluginStoreSourceError[];
}

/**
 * Resolves provenance for one specific store card given the plugin-level
 * resolution and local installed metadata.
 */
export const resolveStoreEntryProvenance = (
  entry: PluginStoreEntry,
  allStoreEntries: readonly PluginStoreEntry[],
  options: BuildPluginProvenanceMapOptions = {}
): StoreEntryProvenanceResolution => {
  const entryKey = getStoreEntryKey(entry);
  const localPlugin = options.installedPluginsById?.get(entry.id) ?? null;
  const pluginResolution = resolvePluginInstallProvenance({
    pluginId: entry.id,
    installedPlugin: localPlugin,
    storeEntries: allStoreEntries,
    sources: options.sources,
    sourceErrors: options.sourceErrors,
  });

  if (pluginResolution.status === 'not_installed') {
    return {
      entryKey,
      pluginId: entry.id,
      status: 'not_installed',
      selectedEntry: null,
      selectedStoreId: null,
      installedSourceId: '',
      originalSourceError: null,
      allowedActions: {
        install: true,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: false,
      },
      actionBlockReasons: {},
      reasons: [],
      conflict: null,
    };
  }

  if (pluginResolution.status === 'matched') {
    if (pluginResolution.selectedStoreId === entryKey) {
      return {
        entryKey,
        pluginId: entry.id,
        status: 'matched',
        selectedEntry: entry,
        selectedStoreId: entryKey,
        installedSourceId: pluginResolution.installedSourceId,
        originalSourceError: null,
        allowedActions: { ...pluginResolution.allowedActions },
        actionBlockReasons: { ...pluginResolution.actionBlockReasons },
        reasons: [...pluginResolution.reasons],
        conflict: null,
      };
    }

    // Another store card is the confirmed matched source for this installed ID.
    return {
      entryKey,
      pluginId: entry.id,
      status: 'conflict',
      selectedEntry: pluginResolution.selectedEntry,
      selectedStoreId: pluginResolution.selectedStoreId,
      installedSourceId: pluginResolution.installedSourceId,
      originalSourceError: null,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: true,
      },
      actionBlockReasons: {
        update: 'different_source',
        reinstall: 'different_source',
        uninstall: 'different_source',
      },
      reasons: ['different_source'],
      conflict: {
        kind: 'different-source',
        installedSourceId: pluginResolution.installedSourceId,
      },
    };
  }

  if (pluginResolution.status === 'conflict') {
    const entryStatus = normalizeProvenanceStatus(entry.installSourceStatus);
    const conflict: StoreEntryInstallConflict =
      entryStatus === 'different'
        ? {
            kind: 'different-source',
            installedSourceId:
              normalizeSourceId(entry.installedSourceId) || pluginResolution.installedSourceId,
          }
        : pluginResolution.conflict ?? {
            kind: 'different-source',
            installedSourceId: pluginResolution.installedSourceId,
          };
    return {
      entryKey,
      pluginId: entry.id,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      installedSourceId: pluginResolution.installedSourceId,
      originalSourceError: pluginResolution.originalSourceError,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: true,
      },
      actionBlockReasons: {
        update: pluginResolution.actionBlockReasons.update ?? 'different_source',
        reinstall: pluginResolution.actionBlockReasons.reinstall ?? 'different_source',
        uninstall: pluginResolution.actionBlockReasons.reinstall ?? 'different_source',
      },
      reasons: [...pluginResolution.reasons],
      conflict,
    };
  }

  // Plugin-level provenance is `unknown` or `assumed`. Check whether this
  // specific card directly contradicts the locally installed plugin metadata
  // (e.g. different repository, different direct subproject path, or different
  // author) so conflicting cards surface as ID conflicts rather than assumed.
  const entryStatus = normalizeProvenanceStatus(entry.installSourceStatus);
  if (entryStatus === 'different') {
    const installedSourceId =
      normalizeSourceId(entry.installedSourceId) || pluginResolution.installedSourceId;
    return {
      entryKey,
      pluginId: entry.id,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      installedSourceId,
      originalSourceError: pluginResolution.originalSourceError,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: true,
      },
      actionBlockReasons: {
        update: 'different_source',
        reinstall: 'different_source',
        uninstall: 'different_source',
      },
      reasons: Array.from(
        new Set<PluginProvenanceReasonCode>(['different_source', ...pluginResolution.reasons])
      ),
      conflict: {
        kind: 'different-source',
        installedSourceId,
      },
    };
  }

  const cardMetadataConflict = checkMetadataConflict(entry, localPlugin, {
    requireAuthorFallback: true,
  });
  if (cardMetadataConflict) {
    const reasonCode: PluginProvenanceReasonCode =
      cardMetadataConflict.kind === 'repository-mismatch'
        ? cardMetadataConflict.subpathOnly
          ? 'subpath_mismatch'
          : 'repository_mismatch'
        : 'different_plugin';
    return {
      entryKey,
      pluginId: entry.id,
      status: 'conflict',
      selectedEntry: null,
      selectedStoreId: null,
      installedSourceId: pluginResolution.installedSourceId,
      originalSourceError: pluginResolution.originalSourceError,
      allowedActions: {
        install: false,
        update: false,
        reinstall: false,
        uninstall: false,
        manage: true,
      },
      actionBlockReasons: {
        update: reasonCode,
        reinstall: reasonCode,
        uninstall: reasonCode,
      },
      reasons: [reasonCode],
      conflict: cardMetadataConflict,
    };
  }

  // Unverified (`unknown` or `assumed`) — never downgrade to fresh `not_installed`,
  // never forge `matched`, and never allow store-card destructive actions.
  const blockReason = pluginResolution.reasons[0] ?? 'unknown_source';
  return {
    entryKey,
    pluginId: entry.id,
    status: pluginResolution.status,
    selectedEntry: null,
    selectedStoreId: null,
    installedSourceId: pluginResolution.installedSourceId,
    originalSourceError: pluginResolution.originalSourceError,
    allowedActions: {
      install: false,
      update: false,
      reinstall: false,
      uninstall: false,
      manage: true,
    },
    actionBlockReasons: {
      update: blockReason,
      reinstall: blockReason,
      uninstall: blockReason,
    },
    reasons: [...pluginResolution.reasons],
    conflict: null,
  };
};

/**
 * Computes per-card provenance resolutions for the entire store list in O(N)
 * by grouping candidates by `id` once.
 */
export const buildPluginProvenanceMap = (
  entries: readonly PluginStoreEntry[],
  options: BuildPluginProvenanceMapOptions = {}
): ReadonlyMap<string, StoreEntryProvenanceResolution> => {
  const byId = new Map<string, PluginStoreEntry[]>();
  for (const entry of entries) {
    const group = byId.get(entry.id);
    if (group) group.push(entry);
    else byId.set(entry.id, [entry]);
  }
  const map = new Map<string, StoreEntryProvenanceResolution>();
  for (const entry of entries) {
    const siblings = byId.get(entry.id) ?? [entry];
    map.set(getStoreEntryKey(entry), resolveStoreEntryProvenance(entry, siblings, options));
  }
  return map;
};

// Resolve only evidence for the selected source. Never substitute a display
// name or default registry URL for an address omitted by an older CPA.
export function operationSourceUrl(
  entry: PluginStoreEntry,
  store?: Pick<PluginStoreResponse, 'sources' | 'sourceErrors'>
): string | null {
  const id = normalizeSourceId(entry.sourceId);
  const sources = store?.sources?.filter((source) => normalizeSourceId(source.id) === id) ?? [];
  const urls = new Set(
    [entry.sourceUrl.trim(), ...sources.map((source) => source.url.trim())].filter(Boolean)
  );
  if (
    !id ||
    urls.size > 1 ||
    sources.some((source) => source.unavailable?.length) ||
    store?.sourceErrors?.some(
      (error) =>
        normalizeSourceId(error.sourceId) === id || (!error.sourceId && urls.has(error.sourceUrl))
    )
  )
    return null;
  return [...urls][0] ?? '';
}

const incompleteSlot = (store: PluginStoreResponse, id: string) =>
  store.unavailable?.length ||
  store.plugins.some((item) => item.id === id && item.unavailable?.length);

/**
 * Captures an immutable snapshot of the user-confirmed target so any drift
 * before submission (source, repo, installType, version, install state,
 * disabled state, runtime identity, or connection scope) invalidates the
 * confirmation before any write executes.
 */
export const createPluginOperationSnapshot = (params: {
  action: PluginOperationKind;
  scopeKey: string;
  entry: PluginStoreEntry;
  store?: PluginStoreResponse | null;
  installedPlugin?: PluginListEntry | null;
  targetVersion: string;
  pinTargetVersion?: boolean;
  provenanceStatus: PluginProvenanceStatus;
}): PluginOperationSnapshot => {
  const {
    action,
    scopeKey,
    entry,
    installedPlugin = null,
    targetVersion,
    pinTargetVersion = action === 'update' || action === 'reinstall',
    provenanceStatus,
  } = params;

  const sourceUrl = operationSourceUrl(entry, params.store ?? undefined);
  const installedVersion =
    installedPlugin?.metadata?.version?.trim() || entry.installedVersion.trim();
  const installedPath = installedPlugin?.path?.trim() || entry.path.trim();
  const enabledBefore =
    action === 'install' ? null : isPluginEnabledForWrite(installedPlugin, entry);

  return {
    action,
    scopeKey,
    pluginId: entry.id,
    storeId: getStoreEntryKey(entry),
    sourceId: normalizeSourceId(entry.sourceId),
    sourceUrl: action === 'delete' ? entry.sourceUrl.trim() : (sourceUrl ?? ''),
    previewInvalid: Boolean(
      sourceUrl === null ||
      entry.unavailable?.some((key) => key !== 'path' || action === 'reinstall') ||
      params.store?.unavailable?.includes('plugins') ||
      (action === 'reinstall' &&
        (installedPlugin?.unavailable?.length ||
          (params.store && incompleteSlot(params.store, entry.id))))
    ),
    repositoryIdentity: normalizePluginRepositoryIdentity(entry.repository),
    rawRepository: decodePlainHtmlEntities(entry.repository).trim(),
    trustTier: classifyPluginStoreOrigin(entry),
    isTrustedOfficial: isTrustedOfficialStorePlugin(entry),
    authRequired: Boolean(entry.authRequired),
    authConfigured: Boolean(entry.authConfigured),
    installType: entry.installType.trim().toLowerCase(),
    installedVersion,
    installedPath,
    targetVersion: targetVersion.trim(),
    pinTargetVersion,
    enabledBefore,
    configuredBefore: installedPlugin?.configured,
    runtimeGeneration: installedPlugin?.runtimeGeneration,
    artifactSha256: installedPlugin?.artifactSha256,
    provenanceStatus,
  };
};

export const createLocalPluginDeleteSnapshot = (
  scopeKey: string,
  plugin: PluginListEntry
): LocalPluginDeleteSnapshot => ({
  scopeKey,
  pluginId: plugin.id,
  installedPath: plugin.path.trim(),
  installedVersion: plugin.metadata?.version?.trim() ?? '',
  runtimeGeneration: plugin.runtimeGeneration,
  artifactSha256: plugin.artifactSha256,
});

const versionIdentityMatches = (expected: string, live: string): boolean => {
  const a = expected.trim();
  const b = live.trim();
  if (!a && !b) return true;
  if (!a || !b) return false;
  return pluginVersionMatches(b, a);
};

export const validateLocalPluginDeleteSnapshot = (
  snapshot: LocalPluginDeleteSnapshot,
  freshPlugins: PluginListResponse,
  currentScopeKey: string
): { valid: true; plugin: PluginListEntry } | { valid: false; reason: SnapshotValidationFailureCode } => {
  if (snapshot.scopeKey !== currentScopeKey) {
    return { valid: false, reason: 'scope_changed' };
  }
  const freshPlugin = freshPlugins.plugins.find((item) => item.id === snapshot.pluginId) ?? null;
  if (!freshPlugin) {
    return { valid: false, reason: 'install_state_changed' };
  }
  // Compare observed absence as state (e.g. empty config-only path '' acquiring a file path).
  if (freshPlugin.path.trim() !== snapshot.installedPath) {
    return { valid: false, reason: 'install_state_changed' };
  }
  const liveVersion = freshPlugin.metadata?.version?.trim() ?? '';
  if (!versionIdentityMatches(snapshot.installedVersion, liveVersion)) {
    return { valid: false, reason: 'install_state_changed' };
  }
  if (freshPlugin.runtimeGeneration !== snapshot.runtimeGeneration) {
    return { valid: false, reason: 'runtime_identity_changed' };
  }
  if ((freshPlugin.artifactSha256 ?? '') !== (snapshot.artifactSha256 ?? '')) {
    return { valid: false, reason: 'runtime_identity_changed' };
  }
  return { valid: true, plugin: freshPlugin };
};

export const findExactSnapshotStoreEntry = (
  snapshot: PluginOperationSnapshot,
  freshStore: PluginStoreResponse
): PluginStoreEntry | null => {
  const candidates = freshStore.plugins.filter(
    (item) =>
      item.id === snapshot.pluginId && normalizeSourceId(item.sourceId) === snapshot.sourceId
  );
  return candidates.length === 1 && getStoreEntryKey(candidates[0]) === snapshot.storeId
    ? candidates[0]
    : null;
};

export const repositoryMatchesSnapshot = (
  entry: PluginStoreEntry,
  snapshot: PluginOperationSnapshot
): boolean => {
  const currentRepoIdentity = normalizePluginRepositoryIdentity(entry.repository);
  const currentRawRepo = decodePlainHtmlEntities(entry.repository).trim();
  if (snapshot.repositoryIdentity && currentRepoIdentity) {
    return currentRepoIdentity === snapshot.repositoryIdentity;
  }
  return currentRawRepo === snapshot.rawRepository;
};

export const trustMatchesSnapshot = (
  entry: PluginStoreEntry,
  snapshot: PluginOperationSnapshot,
  store?: PluginStoreResponse
): boolean => {
  if (isTrustedOfficialStorePlugin(entry) !== snapshot.isTrustedOfficial) {
    return false;
  }
  if (classifyPluginStoreOrigin(entry) !== snapshot.trustTier) {
    return false;
  }
  const url =
    snapshot.action === 'delete' ? entry.sourceUrl.trim() : operationSourceUrl(entry, store);
  if (
    entry.authRequired !== snapshot.authRequired ||
    (entry.authRequired && entry.authConfigured !== snapshot.authConfigured) ||
    url !== snapshot.sourceUrl
  ) {
    return false;
  }
  if (snapshot.isTrustedOfficial) {
    if (decodePlainHtmlEntities(entry.repository).trim() !== snapshot.rawRepository) {
      return false;
    }
  }
  return true;
};

/**
 * Re-verifies live plugin + store snapshots right before executing a write.
 * Returns `{ valid: false, reason }` if any critical fact drifted after
 * confirmation was opened.
 */
export const validatePluginOperationSnapshot = (
  snapshot: PluginOperationSnapshot,
  freshPlugins: PluginListResponse | null,
  freshStore: PluginStoreResponse,
  currentScopeKey: string
): SnapshotValidationResult => {
  if (snapshot.scopeKey !== currentScopeKey) {
    return { valid: false, reason: 'scope_changed' };
  }

  const targetEntry = findExactSnapshotStoreEntry(snapshot, freshStore);
  if (!targetEntry) {
    return { valid: false, reason: 'target_missing' };
  }

  if (!repositoryMatchesSnapshot(targetEntry, snapshot)) {
    return { valid: false, reason: 'repository_changed' };
  }

  if (targetEntry.installType.trim().toLowerCase() !== snapshot.installType) {
    return { valid: false, reason: 'install_type_changed' };
  }

  if (snapshot.action !== 'delete' && targetEntry.authRequired && !targetEntry.authConfigured) {
    return { valid: false, reason: 'auth_required_unconfigured' };
  }

  if (!trustMatchesSnapshot(targetEntry, snapshot, freshStore)) {
    return { valid: false, reason: 'trust_changed' };
  }

  if (
    (snapshot.action === 'update' ||
      snapshot.action === 'reinstall' ||
      snapshot.pinTargetVersion) &&
    !isPinnedPluginVersionTag(snapshot.targetVersion)
  ) {
    return { valid: false, reason: 'target_version_unresolvable' };
  }

  if (
    !freshPlugins ||
    (snapshot.action !== 'delete' &&
      (snapshot.previewInvalid ||
        targetEntry.unavailable?.some((key) => key !== 'path') ||
        freshPlugins.plugins.some(
          (item) => item.id === snapshot.pluginId && item.unavailable?.includes('response')
        ))) ||
    freshPlugins.unavailable?.includes('plugins') ||
    freshStore.unavailable?.includes('plugins') ||
    freshPlugins.plugins.filter((item) => item.id === snapshot.pluginId).length > 1 ||
    targetEntry.unavailable?.some((key) =>
      ['installed', 'sourceId', 'repository', 'installType', 'response'].includes(key)
    )
  ) {
    return { valid: false, reason: 'install_state_changed' };
  }

  const installedPlugin =
    freshPlugins.plugins.find((item) => item.id === snapshot.pluginId) ?? null;
  const installedMap = buildInstalledPluginsMap(freshPlugins.plugins);
  const entryResolution = resolveStoreEntryProvenance(targetEntry, freshStore.plugins, {
    installedPluginsById: installedMap,
    sources: freshStore.sources,
    sourceErrors: freshStore.sourceErrors,
  });

  if (snapshot.action === 'install') {
    if (
      entryResolution.status !== 'not_installed' ||
      installedPlugin ||
      freshStore.plugins.some(
        (item) =>
          item.id === snapshot.pluginId &&
          (item.path || item.installedVersion || item.installedSourceId || item.installSourceStatus)
      )
    ) {
      return { valid: false, reason: 'install_state_changed' };
    }
    if (
      snapshot.pinTargetVersion &&
      snapshot.targetVersion &&
      !supportsPluginVersionSelection(targetEntry.installType) &&
      (!targetEntry.version.trim() ||
        !pluginVersionMatches(targetEntry.version, snapshot.targetVersion))
    ) {
      return { valid: false, reason: 'target_version_changed' };
    }
    return { valid: true, entry: targetEntry, installedPlugin };
  }

  // For update / reinstall / store-card delete, provenance MUST still be uniquely `matched`
  // on the exact confirmed store card.
  if (entryResolution.status !== 'matched') {
    return { valid: false, reason: 'provenance_changed' };
  }

  if (!installedPlugin) {
    return { valid: false, reason: 'install_state_changed' };
  }

  // Confirm local installed slot identity (version, path, runtimeGeneration, artifactSha256),
  // including empty -> populated transitions, did not change after confirmation opened.
  const liveInstalledVersion =
    installedPlugin.metadata?.version?.trim() || targetEntry.installedVersion.trim();
  if (!versionIdentityMatches(snapshot.installedVersion, liveInstalledVersion)) {
    return { valid: false, reason: 'install_state_changed' };
  }

  const liveInstalledPath = installedPlugin.path.trim() || targetEntry.path.trim();
  if (liveInstalledPath !== snapshot.installedPath) {
    return { valid: false, reason: 'install_state_changed' };
  }

  if (installedPlugin.runtimeGeneration !== snapshot.runtimeGeneration) {
    return { valid: false, reason: 'runtime_identity_changed' };
  }

  if ((installedPlugin.artifactSha256 ?? '') !== (snapshot.artifactSha256 ?? '')) {
    return { valid: false, reason: 'runtime_identity_changed' };
  }

  if (snapshot.action === 'delete') {
    return { valid: true, entry: targetEntry, installedPlugin };
  }

  if (
    snapshot.action === 'reinstall' &&
    (incompleteSlot(freshStore, snapshot.pluginId) ||
      freshPlugins.unavailable?.length ||
      installedPlugin.unavailable?.length ||
      (!snapshot.installedPath && !snapshot.configuredBefore) ||
      installedPlugin.configured !== snapshot.configuredBefore ||
      (Boolean(installedPlugin.path) && !targetEntry.installed) ||
      (!targetEntry.installed && !targetEntry.configured && !targetEntry.registered) ||
      installedPlugin.path !== snapshot.installedPath ||
      (targetEntry.path && installedPlugin.path !== targetEntry.path))
  )
    return { valid: false, reason: 'install_state_changed' };

  const liveEnabled = isPluginEnabledForWrite(installedPlugin, targetEntry);
  if (!liveEnabled) {
    return { valid: false, reason: 'disabled_cannot_preserve_state' };
  }

  if (
    snapshot.pinTargetVersion &&
    snapshot.action === 'reinstall' &&
    (!targetEntry.version.trim() ||
      !pluginVersionMatches(targetEntry.version, snapshot.targetVersion))
  ) {
    return { valid: false, reason: 'target_version_changed' };
  }

  if (
    snapshot.action === 'update' &&
    !supportsPluginVersionSelection(targetEntry.installType) &&
    (!targetEntry.version.trim() ||
      !pluginVersionMatches(targetEntry.version, snapshot.targetVersion))
  ) {
    return { valid: false, reason: 'target_version_changed' };
  }

  return { valid: true, entry: targetEntry, installedPlugin };
};

/**
 * Post-delete verification for clean reinstall: confirms the local plugin slot
 * is actually empty (no leftover multi-version file/config) and verifies the
 * exact pre-confirmed target `(storeId, sourceId, repository, trust, auth,
 * installType, version)` still exists without ever re-selecting another source by ID.
 */
export const validatePostDeleteReinstallTarget = (
  snapshot: PluginOperationSnapshot,
  freshPlugins: PluginListResponse,
  freshStore: PluginStoreResponse,
  currentScopeKey: string
): SnapshotValidationResult => {
  if (snapshot.scopeKey !== currentScopeKey) {
    return { valid: false, reason: 'scope_changed' };
  }

  if (freshPlugins.unavailable?.length || incompleteSlot(freshStore, snapshot.pluginId)) {
    return { valid: false, reason: 'delete_incomplete' };
  }
  if (
    freshPlugins.plugins.some((item) => item.id === snapshot.pluginId) ||
    freshStore.plugins.some(
      (item) =>
        item.id === snapshot.pluginId &&
        (item.installed ||
          item.configured ||
          item.registered ||
          item.enabled ||
          item.effectiveEnabled ||
          item.installedVersion?.trim() ||
          item.installedSourceId?.trim() ||
          item.installSourceStatus?.trim() ||
          item.path?.trim())
    )
  ) {
    return { valid: false, reason: 'delete_incomplete' };
  }

  const targetEntry = findExactSnapshotStoreEntry(snapshot, freshStore);
  if (!targetEntry) {
    return { valid: false, reason: 'target_missing' };
  }

  if (!repositoryMatchesSnapshot(targetEntry, snapshot)) {
    return { valid: false, reason: 'repository_changed' };
  }

  if (targetEntry.installType.trim().toLowerCase() !== snapshot.installType) {
    return { valid: false, reason: 'install_type_changed' };
  }

  if (targetEntry.authRequired && !targetEntry.authConfigured) {
    return { valid: false, reason: 'auth_required_unconfigured' };
  }

  if (!trustMatchesSnapshot(targetEntry, snapshot, freshStore)) {
    return { valid: false, reason: 'trust_changed' };
  }

  if (
    !isPinnedPluginVersionTag(snapshot.targetVersion) ||
    !targetEntry.version.trim() ||
    !pluginVersionMatches(targetEntry.version, snapshot.targetVersion)
  ) {
    return { valid: false, reason: 'target_version_changed' };
  }

  return { valid: true, entry: targetEntry, installedPlugin: null };
};

/**
 * Detects when a store entry conflicts with the locally installed plugin
 * sharing the same `id`. Uses the unified provenance resolver so all callers
 * share identical conflict semantics.
 */
export const resolveStoreEntryInstallConflict = (
  entry: PluginStoreEntry,
  installedPluginsById?: ReadonlyMap<string, PluginListEntry>,
  allStoreEntries?: readonly PluginStoreEntry[],
  sourceErrors?: readonly PluginStoreSourceError[]
): StoreEntryInstallConflict | null => {
  if (!entry.installed && !installedPluginsById?.has(entry.id)) return null;
  const resolution = resolveStoreEntryProvenance(
    entry,
    allStoreEntries ?? [entry],
    {
      installedPluginsById,
      sourceErrors,
    }
  );
  return resolution.status === 'conflict' ? resolution.conflict : null;
};

export const isStoreEntryEffectiveInstalled = (
  entry: PluginStoreEntry,
  conflictOrResolution: StoreEntryInstallConflict | StoreEntryProvenanceResolution | null
): boolean => {
  if (conflictOrResolution && 'status' in conflictOrResolution) {
    return conflictOrResolution.status === 'matched';
  }
  if (!entry.installed || conflictOrResolution !== null) return false;
  return normalizeProvenanceStatus(entry.installSourceStatus) === 'matched';
};

export const isStoreEntryEffectiveUpdate = (
  entry: PluginStoreEntry,
  conflictOrResolution: StoreEntryInstallConflict | StoreEntryProvenanceResolution | null
): boolean =>
  isStoreEntryEffectiveInstalled(entry, conflictOrResolution) && entry.updateAvailable;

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
  resolutionOrConflict: StoreEntryProvenanceResolution | StoreEntryInstallConflict | null = null
): boolean => {
  if (resolutionOrConflict && 'status' in resolutionOrConflict) {
    switch (statusFilter) {
      case 'installed':
        return resolutionOrConflict.status === 'matched';
      case 'notInstalled':
        return resolutionOrConflict.status === 'not_installed';
      case 'updates':
        return (
          resolutionOrConflict.status === 'matched' &&
          entry.updateAvailable &&
          resolutionOrConflict.allowedActions.update
        );
      default:
        return true;
    }
  }

  const effectiveInstalled = isStoreEntryEffectiveInstalled(entry, resolutionOrConflict);
  switch (statusFilter) {
    case 'installed':
      return effectiveInstalled;
    case 'notInstalled':
      return !entry.installed && resolutionOrConflict === null;
    case 'updates':
      return isStoreEntryEffectiveUpdate(entry, resolutionOrConflict);
    default:
      return true;
  }
};

export const computeStorePluginStats = (
  entries: readonly PluginStoreEntry[],
  provenanceByEntryKey: ReadonlyMap<string, StoreEntryProvenanceResolution>
): StorePluginStats => {
  let installed = 0;
  let notInstalled = 0;
  let updates = 0;
  for (const entry of entries) {
    const resolution = provenanceByEntryKey.get(getStoreEntryKey(entry)) ?? null;
    if (matchesStoreStatusFilter(entry, 'installed', resolution)) {
      installed += 1;
    }
    if (matchesStoreStatusFilter(entry, 'notInstalled', resolution)) {
      notInstalled += 1;
    }
    if (matchesStoreStatusFilter(entry, 'updates', resolution)) {
      updates += 1;
    }
  }
  return {
    total: entries.length,
    installed,
    notInstalled,
    updates,
  };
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
    sources,
    sourceErrors,
    provenanceByEntryKey,
  } = options;
  const provenanceMap =
    provenanceByEntryKey ??
    buildPluginProvenanceMap(entries, {
      installedPluginsById,
      sources,
      sourceErrors,
    });
  return entries.filter((entry) => {
    const resolution = provenanceMap.get(getStoreEntryKey(entry)) ?? null;
    return (
      matchesStoreStatusFilter(entry, statusFilter, resolution) &&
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

type TranslateFn = (key: string, options?: Record<string, unknown>) => string;

export const resolveStoreSourceDisplayLabel = (
  entry: Pick<PluginStoreEntry, 'sourceId' | 'sourceName' | 'sourceUrl' | 'isCpamp'>,
  t: TranslateFn,
  sources?: readonly PluginStoreSource[]
): string => {
  if (isCpampPluginStoreSource(entry)) {
    return t('plugin_store.cpamp_source_name');
  }
  if (isDefaultPluginStoreSource(entry)) {
    return t('plugin_store.cli_proxy_api_source');
  }
  const decodedName = decodePlainHtmlEntities(entry.sourceName).trim();
  if (decodedName) return decodedName;
  const sourceId = normalizeSourceId(entry.sourceId);
  if (sourceId && sources?.length) {
    const matched = sources.find((source) => normalizeSourceId(source.id) === sourceId);
    if (matched) {
      if (isCpampPluginStoreSource({ isCpamp: matched.isCpamp, sourceUrl: matched.url })) {
        return t('plugin_store.cpamp_source_name');
      }
      if (
        isDefaultPluginStoreSource({
          sourceId: matched.id,
          sourceName: matched.name,
          sourceUrl: matched.url,
        })
      ) {
        return t('plugin_store.cli_proxy_api_source');
      }
      const matchedName = decodePlainHtmlEntities(matched.name).trim();
      if (matchedName) return matchedName;
    }
  }
  return sourceId || entry.sourceUrl || t('plugin_store.unknown_source');
};

export const resolveSourceIdDisplayLabel = (
  sourceId: string,
  t: TranslateFn,
  sources?: readonly PluginStoreSource[],
  sourceErrors?: readonly PluginStoreSourceError[]
): string => {
  const normalized = normalizeSourceId(sourceId);
  if (!normalized) return t('plugin_store.unknown_source');
  const source = sources?.find((item) => normalizeSourceId(item.id) === normalized);
  if (source) {
    return resolveStoreSourceDisplayLabel(
      {
        sourceId: source.id,
        sourceName: source.name,
        sourceUrl: source.url,
        isCpamp: source.isCpamp,
      },
      t
    );
  }
  const sourceError = sourceErrors?.find((item) => normalizeSourceId(item.sourceId) === normalized);
  if (sourceError) {
    return resolveStoreSourceDisplayLabel(
      {
        sourceId: sourceError.sourceId,
        sourceName: sourceError.sourceName,
        sourceUrl: sourceError.sourceUrl,
        isCpamp: sourceError.isCpamp,
      },
      t
    );
  }
  if (normalized.toLowerCase() === 'official') {
    return t('plugin_store.cli_proxy_api_source');
  }
  return normalized;
};

export const formatProvenanceReasonMessage = (
  resolution: Pick<
    PluginInstallProvenanceResolution | StoreEntryProvenanceResolution,
    'status' | 'reasons' | 'actionBlockReasons' | 'conflict' | 'installedSourceId' | 'originalSourceError'
  >,
  t: TranslateFn,
  options?: {
    action?: 'update' | 'reinstall' | 'uninstall';
    sources?: readonly PluginStoreSource[];
    sourceErrors?: readonly PluginStoreSourceError[];
  }
): string => {
  const reason =
    (options?.action ? resolution.actionBlockReasons[options.action] : undefined) ??
    resolution.reasons[0];
  const sourceLabel = resolveSourceIdDisplayLabel(
    resolution.installedSourceId,
    t,
    options?.sources,
    options?.sourceErrors
  );

  switch (reason) {
    case 'disabled_cannot_preserve_state':
      return t('plugin_store.provenance_disabled_cannot_preserve');
    case 'auth_required_unconfigured':
      return t('plugin_store.provenance_auth_required');
    case 'target_version_unresolvable':
      return t('plugin_store.provenance_version_unresolvable');
    case 'multiple_matched_sources':
      return t('plugin_store.provenance_multiple_matched');
    case 'source_fields_contradictory':
      return t('plugin_store.provenance_source_contradictory');
    case 'subpath_mismatch':
      return t('plugin_store.provenance_subpath_mismatch', {
        installed:
          resolution.conflict?.kind === 'repository-mismatch'
            ? resolution.conflict.installedRepository
            : t('plugin_store.id_conflict_unknown_local'),
      });
    case 'repository_mismatch':
      return t('plugin_store.provenance_repository_mismatch', {
        installed:
          resolution.conflict?.kind === 'repository-mismatch'
            ? resolution.conflict.installedRepository
            : t('plugin_store.id_conflict_unknown_local'),
      });
    case 'different_plugin':
      return t('plugin_store.id_conflict_different_plugin_hint', {
        installed:
          resolution.conflict?.kind === 'different-plugin'
            ? resolution.conflict.installedAuthor ||
              resolution.conflict.installedRepository ||
              resolution.conflict.installedName ||
              t('plugin_store.id_conflict_unknown_local')
            : t('plugin_store.id_conflict_unknown_local'),
      });
    case 'original_source_unreachable':
      return t('plugin_store.provenance_original_source_unreachable', {
        source: sourceLabel,
      });
    case 'original_source_missing':
      return t('plugin_store.provenance_original_source_missing', {
        source: sourceLabel,
      });
    case 'different_source':
      return t('plugin_store.id_conflict_different_source_hint', {
        source: sourceLabel,
      });
    case 'assumed_source_only':
      return t('plugin_store.provenance_assumed_hint');
    case 'legacy_cpa_missing_provenance':
      return t('plugin_store.provenance_legacy_missing_hint');
    case 'manual_local_install':
      return t('plugin_store.provenance_manual_install_hint');
    case 'unknown_source':
    default:
      return t('plugin_store.provenance_unknown_hint');
  }
};

export const formatSnapshotValidationMessage = (
  reason: SnapshotValidationFailureCode,
  t: TranslateFn
): string => {
  switch (reason) {
    case 'scope_changed':
      return t('plugin_store.stale_confirm_scope_changed');
    case 'disabled_cannot_preserve_state':
      return t('plugin_store.provenance_disabled_cannot_preserve');
    case 'auth_required_unconfigured':
      return t('plugin_store.provenance_auth_required');
    case 'trust_changed':
      return t('plugin_store.stale_confirm_trust_changed');
    case 'target_version_unresolvable':
      return t('plugin_store.provenance_version_unresolvable');
    case 'delete_incomplete':
      return t('plugin_store.reinstall_post_delete_incomplete_generic');
    case 'repository_changed':
    case 'install_type_changed':
    case 'target_version_changed':
    case 'target_missing':
      return t('plugin_store.stale_confirm_target_changed');
    case 'provenance_changed':
    case 'install_state_changed':
    case 'runtime_identity_changed':
    default:
      return t('plugin_store.stale_confirm_provenance_changed');
  }
};

const TERMINAL_CPA_INSTALL_ERROR_CODES: Record<string, true> = {
  invalid_request: true,
  plugin_id_required: true,
  invalid_plugin_id: true,
  plugins_disabled: true,
  plugin_directory_invalid: true,
  plugin_store_source_invalid: true,
  plugin_store_source_not_found: true,
  plugin_store_registry_failed: true,
  plugin_not_found: true,
  plugin_store_source_required: true,
  plugin_store_installed_source_unknown: true,
  plugin_store_source_conflict: true,
  plugin_manifest_invalid: true,
  // plugin_install_failed can follow removal of the previous Windows binary.
  plugin_store_rate_limited: true,
};

const readPayloadErrorCode = (payload: unknown): string => {
  if (!payload || typeof payload !== 'object' || !('error' in payload)) return '';
  return typeof payload.error === 'string' ? payload.error.trim() : '';
};

/**
 * Returns true ONLY when an install failure carries a recognized structured
 * CPA pre-write error code (so an immediate empty `/plugins`
 * read can safely report definitive absence).
 *
 * Transport timeouts (no status), Manager reverse-proxy 502s, external 504s,
 * status-only gateway errors, and post-binary-write CPA 500s
 * (`plugin_manifest_failed`, `config_unavailable`, `config_update_failed`,
 * `config_save_failed`) all return false so callers keep the outcome unknown
 * or partial rather than asserting nothing landed.
 */
export const isTerminalCpaInstallRejection = (error: unknown): boolean => {
  if (!error || typeof error !== 'object' || !('status' in error)) return false;
  if (typeof error.status !== 'number' || error.status < 400 || error.status >= 600) {
    return false;
  }
  const dataCode = 'data' in error ? readPayloadErrorCode(error.data) : '';
  const detailsCode = 'details' in error ? readPayloadErrorCode(error.details) : '';
  const code = dataCode || detailsCode;
  if (!code) return false;
  return Object.prototype.hasOwnProperty.call(TERMINAL_CPA_INSTALL_ERROR_CODES, code);
};
