import {
  getDiscoveryCompleteness,
  type ModelDiscoveryCompleteness,
} from '@/services/api/models';
import type { ModelInfo } from '@/utils/models';
import type { ModelEntry } from './types';

export interface MissingConfiguredModel {
  id: string;
  entryIndex: number;
  key: string;
  name: string;
  alias: string;
}

export interface ModelDiscoveryDiffAvailabilityInput {
  modelsLoaded: boolean;
  fetching: boolean;
  error?: string;
  discoveredModels: readonly ModelInfo[];
  completeness?: ModelDiscoveryCompleteness;
  multiCredentialBlocked?: boolean;
}

export const defaultNormalizeModelName = (name: string): string => String(name ?? '').trim();

/**
 * Missing-model detection and removal is only permitted after a successful,
 * non-empty upstream `/models` response with no active error, no in-flight fetch,
 * no known pagination truncation (`partial`), and no multi-credential ambiguity.
 */
export const canDetectMissingModels = ({
  modelsLoaded,
  fetching,
  error,
  discoveredModels,
  completeness,
  multiCredentialBlocked = false,
}: ModelDiscoveryDiffAvailabilityInput): boolean => {
  if (!modelsLoaded || fetching || Boolean(error?.trim()) || discoveredModels.length === 0) {
    return false;
  }
  if (multiCredentialBlocked) {
    return false;
  }
  const resolvedCompleteness = completeness ?? getDiscoveryCompleteness(discoveredModels);
  if (resolvedCompleteness === 'partial') {
    return false;
  }
  return true;
};

/**
 * Returns every configured model entry (preserving entry-level granularity so
 * duplicate names with distinct aliases are individually selectable and counted)
 * whose normalized name is absent from the current upstream `/models` response.
 */
export const findMissingConfiguredModels = ({
  modelEntries,
  discoveredModels,
  modelsLoaded,
  fetching,
  error,
  completeness,
  multiCredentialBlocked = false,
  normalizeName = defaultNormalizeModelName,
}: ModelDiscoveryDiffAvailabilityInput & {
  modelEntries: readonly ModelEntry[];
  normalizeName?: (name: string) => string;
}): MissingConfiguredModel[] => {
  if (
    !canDetectMissingModels({
      modelsLoaded,
      fetching,
      error,
      discoveredModels,
      completeness,
      multiCredentialBlocked,
    })
  ) {
    return [];
  }

  const upstreamKeys = new Set<string>();
  discoveredModels.forEach((model) => {
    const normalized = normalizeName(model.name);
    if (normalized) {
      upstreamKeys.add(normalized.toLowerCase());
    }
  });

  if (upstreamKeys.size === 0) {
    return [];
  }

  const missing: MissingConfiguredModel[] = [];

  modelEntries.forEach((entry, entryIndex) => {
    const normalized = normalizeName(entry.name);
    if (!normalized) return;
    const key = normalized.toLowerCase();
    if (upstreamKeys.has(key)) return;
    missing.push({
      id: `entry:${entryIndex}`,
      entryIndex,
      key,
      name: normalized,
      alias: entry.alias?.trim() ?? '',
    });
  });

  return missing;
};

/**
 * Removes only the selected configured model entries by their exact index,
 * preserving all remaining entries (including aliases, modalities, forceMapping,
 * and thinking settings) intact.
 */
export const removeConfiguredModelsByIndexes = ({
  modelEntries,
  indexesToRemove,
}: {
  modelEntries: readonly ModelEntry[];
  indexesToRemove: ReadonlySet<number>;
}): { nextEntries: ModelEntry[]; removedCount: number } => {
  if (indexesToRemove.size === 0) {
    return {
      nextEntries: [...modelEntries],
      removedCount: 0,
    };
  }

  let removedCount = 0;
  const remaining: ModelEntry[] = [];

  modelEntries.forEach((entry, index) => {
    if (indexesToRemove.has(index)) {
      removedCount += 1;
      return;
    }
    remaining.push(entry);
  });

  if (removedCount === 0) {
    return {
      nextEntries: [...modelEntries],
      removedCount: 0,
    };
  }

  return {
    nextEntries: remaining.length > 0 ? remaining : [{ name: '', alias: '' }],
    removedCount,
  };
};
