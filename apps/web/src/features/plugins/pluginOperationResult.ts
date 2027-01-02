import type {
  PluginDeleteResult,
  PluginListResponse,
  PluginStoreInstallResult,
  PluginStoreResponse,
} from '@/types';
import {
  buildInstalledPluginsMap,
  findExactSnapshotStoreEntry,
  isPinnedPluginVersionTag,
  operationSourceUrl,
  repositoryMatchesSnapshot,
  resolveStoreEntryProvenance,
  trustMatchesSnapshot,
  type PluginOperationSnapshot,
} from './pluginStoreLogic';
import { isPluginStoreInstallSettled, pluginVersionMatches } from './pluginPolling';

export type OperationState =
  | 'submitted'
  | 'restart'
  | 'verified'
  | 'partial'
  | 'unknown'
  | 'rejected';

export interface PluginOperationResult {
  id: string;
  targetVersion: string;
  state: OperationState;
  reason?: string;
  fields?: string[];
  runtime?: PluginListResponse;
  catalogRevision?: number;
  cleared?: boolean;
}

export function checkInstallReceipt(s: PluginOperationSnapshot, r?: PluginStoreInstallResult) {
  if (!r) return ['response'];
  const issues = new Set(r.unavailable);
  if (r.status !== 'installed') issues.add('status');
  if (r.id !== s.pluginId) issues.add('id');
  if (!r.sourceId || r.sourceId !== s.sourceId) issues.add('sourceId');
  if (s.sourceUrl && r.sourceUrl !== s.sourceUrl) issues.add('sourceUrl');
  if (
    typeof r.installType !== 'string' ||
    !r.installType ||
    r.installType.toLowerCase() !== s.installType
  )
    issues.add('installType');
  if (
    typeof r.version !== 'string' ||
    !isPinnedPluginVersionTag(r.version) ||
    (s.targetVersion && !pluginVersionMatches(s.targetVersion, r.version))
  )
    issues.add('version');
  if (!r.path) issues.add('path');
  if (typeof r.restartRequired !== 'boolean') issues.add('restartRequired');
  if (typeof r.pluginsEnabled !== 'boolean') issues.add('pluginsEnabled');
  return [...issues];
}

export function checkDeleteReceipt(s: PluginOperationSnapshot, r?: PluginDeleteResult) {
  if (!r) return ['response'];
  const issues = new Set(r.unavailable);
  if (r.status !== 'deleted') issues.add('status');
  if (r.id !== s.pluginId) issues.add('id');
  if (r.path !== s.installedPath) issues.add('path');
  if (r.fileDeleted !== Boolean(s.installedPath)) issues.add('fileDeleted');
  if (typeof s.configuredBefore !== 'boolean' || r.configuredRemoved !== s.configuredBefore)
    issues.add('configuredRemoved');
  if (typeof r.restartRequired !== 'boolean') issues.add('restartRequired');
  if (!s.installedPath && !s.configuredBefore) issues.add('response');
  return [...issues];
}

export function verifiedRuntime(
  s: PluginOperationSnapshot,
  receipt: PluginStoreInstallResult,
  list: PluginListResponse,
  store: PluginStoreResponse
): boolean {
  if (
    list.unavailable?.length ||
    store.unavailable?.length ||
    !list.pluginsEnabled ||
    !store.pluginsEnabled ||
    !receipt.pluginsEnabled
  )
    return false;
  const local = list.plugins.filter((p) => p.id === s.pluginId);
  const p = local[0];
  const entry = findExactSnapshotStoreEntry(s, store);
  if (
    local.length !== 1 ||
    !p.registered ||
    !p.enabled ||
    !p.effectiveEnabled ||
    !p.configured ||
    p.unavailable?.length ||
    !p.metadata?.version ||
    !entry ||
    !isPluginStoreInstallSettled(entry, receipt.version) ||
    !repositoryMatchesSnapshot(entry, s) ||
    !trustMatchesSnapshot(entry, s, store) ||
    entry.installType.toLowerCase() !== s.installType ||
    (receipt.sourceUrl && operationSourceUrl(entry, store) !== receipt.sourceUrl) ||
    p.path !== receipt.path ||
    (entry.path && entry.path !== receipt.path) ||
    !pluginVersionMatches(p.metadata.version, receipt.version)
  )
    return false;

  // A known runtime must have reloaded. The old binary hash is NOT a target digest.
  if (
    s.runtimeGeneration !== undefined &&
    (p.runtimeGeneration === undefined || p.runtimeGeneration === s.runtimeGeneration)
  )
    return false;
  if (s.artifactSha256 && !p.artifactSha256) return false;
  return (
    resolveStoreEntryProvenance(entry, store.plugins, {
      installedPluginsById: buildInstalledPluginsMap(list.plugins),
      sources: store.sources,
      sourceErrors: store.sourceErrors,
    }).status === 'matched'
  );
}

// Only a change from the pre-write observation proves any progress without a usable receipt.
export function observedChange(
  s: PluginOperationSnapshot,
  list?: PluginListResponse,
  stage: 'install' | 'delete' | 'delete_save_failed' = 'install'
) {
  if (!list || list.unavailable?.length) return false;
  const rows = list.plugins.filter((item) => item.id === s.pluginId);
  if (rows.length > 1 || rows[0]?.unavailable?.length) return false;
  const p = rows[0];
  if (stage !== 'install') {
    // A failed save can leave only the in-memory configuration removed.
    const fileGone = s.installedPath && !p?.path;
    const configGone = stage === 'delete' && s.configuredBefore && !p?.configured;
    return Boolean(fileGone || configGone);
  }
  if (!p) return false;
  if (s.action !== 'update') return Boolean(p.path || p.configured || p.registered);
  return Boolean(
    // Other installed versions may have been selected. A new path alone
    // cannot tie a change to this update.
    p.registered &&
    p.metadata?.version &&
    s.installedVersion &&
    !pluginVersionMatches(p.metadata.version, s.installedVersion) &&
    pluginVersionMatches(p.metadata.version, s.targetVersion)
  );
}
