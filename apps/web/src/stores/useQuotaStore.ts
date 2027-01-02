/**
 * Quota cache that survives route switches.
 */

import { create } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';
import type {
  AntigravityQuotaState,
  ClaudeQuotaState,
  CodexQuotaState,
  CredentialScopedQuotaState,
  GenericQuotaState,
  KimiQuotaState,
  XaiQuotaState,
} from '@/types';
import { obfuscatedStorage } from '@/services/storage/secureStorage';
import { STORAGE_KEY_QUOTA_CACHE } from '@/utils/constants';
import { stripTrustedAntigravityActionUrls } from '@/utils/antigravityErrorLinks';

type QuotaUpdater<T> = T | ((prev: T) => T);

interface QuotaStoreState {
  cacheScope: string;
  cacheGeneration: number;
  antigravityQuota: Record<string, AntigravityQuotaState>;
  claudeQuota: Record<string, ClaudeQuotaState>;
  codexQuota: Record<string, CodexQuotaState>;
  kimiQuota: Record<string, KimiQuotaState>;
  xaiQuota: Record<string, XaiQuotaState>;
  genericQuota: Record<string, GenericQuotaState>;
  setAntigravityQuota: (updater: QuotaUpdater<Record<string, AntigravityQuotaState>>) => void;
  setClaudeQuota: (updater: QuotaUpdater<Record<string, ClaudeQuotaState>>) => void;
  setCodexQuota: (updater: QuotaUpdater<Record<string, CodexQuotaState>>) => void;
  setKimiQuota: (updater: QuotaUpdater<Record<string, KimiQuotaState>>) => void;
  setXaiQuota: (updater: QuotaUpdater<Record<string, XaiQuotaState>>) => void;
  setGenericQuota: (updater: QuotaUpdater<Record<string, GenericQuotaState>>) => void;
  activateQuotaCacheScope: (scope: string) => void;
  clearQuotaCache: () => void;
}

const resolveUpdater = <T>(updater: QuotaUpdater<T>, prev: T): T => {
  if (typeof updater === 'function') {
    return (updater as (value: T) => T)(prev);
  }
  return updater;
};

const emptyQuotaState = {
  antigravityQuota: {},
  claudeQuota: {},
  codexQuota: {},
  kimiQuota: {},
  xaiQuota: {},
  genericQuota: {},
};

type PersistableQuotaState = CredentialScopedQuotaState & {
  status?: string;
  observedFromUsageHeaders?: boolean;
};

const isPersistableQuotaState = (
  item: PersistableQuotaState | undefined
): item is PersistableQuotaState & { authFileKey: string } =>
  Boolean(
    item?.authFileKey?.trim() &&
      item.authFileIdentityVerified === true &&
      (item.status === 'success' || item.status === 'error')
  );

const filterPersistableQuotaStates = <TState extends PersistableQuotaState>(
  quota: Record<string, TState> | undefined
): Record<string, TState> => {
  if (!quota) return {};

  return Object.fromEntries(
    Object.values(quota)
      .filter(isPersistableQuotaState)
      .map((item) => [item.authFileKey, item])
  );
};

const quotaStateForScope = (cacheScope: string, cacheGeneration: number) => ({
  cacheScope,
  cacheGeneration,
  ...emptyQuotaState,
});

const normalizePersistedCodexQuotaState = (
  item: CodexQuotaState & { authFileKey: string }
): CodexQuotaState & { authFileKey: string } => {
  const rawLimit = (
    item as unknown as {
      spendControlIndividualLimit?: unknown;
    }
  ).spendControlIndividualLimit;
  if (typeof rawLimit !== 'number' && typeof rawLimit !== 'string') return item;

  const limit = String(rawLimit).trim();
  if (!limit || !Number.isFinite(Number(limit))) {
    return { ...item, spendControlIndividualLimit: null };
  }

  return {
    ...item,
    spendControlIndividualLimit: {
      source: null,
      unit: null,
      limit,
      used: null,
      remaining: null,
      usedPercent: null,
      remainingPercent: null,
      resetAfterSeconds: null,
      resetAtMs: null,
    },
  };
};

const normalizePersistedAntigravityQuotaState = (
  item: AntigravityQuotaState & { authFileKey: string }
): AntigravityQuotaState & { authFileKey: string } => {
  const sanitizedError =
    typeof item.error === 'string' ? stripTrustedAntigravityActionUrls(item.error) : item.error;
  if (!('validation' in item) && sanitizedError === item.error) {
    return item;
  }
  const rest = { ...item };
  delete rest.validation;
  if (typeof sanitizedError === 'string') {
    rest.error = sanitizedError;
  }
  return rest;
};

const filterPersistableAntigravityQuota = (
  quota: Record<string, AntigravityQuotaState> | undefined
): Record<string, AntigravityQuotaState> => {
  if (!quota) return {};

  return Object.fromEntries(
    Object.values(quota)
      .filter((item): item is AntigravityQuotaState & { authFileKey: string } =>
        isPersistableQuotaState(item)
      )
      .map((item) => [item.authFileKey, normalizePersistedAntigravityQuotaState(item)])
  );
};

const filterPersistableCodexQuota = (
  quota: Record<string, CodexQuotaState> | undefined
): Record<string, CodexQuotaState> => {
  if (!quota) return {};

  return Object.fromEntries(
    Object.values(quota)
      .filter(
        (item): item is CodexQuotaState & { authFileKey: string } =>
          isPersistableQuotaState(item) &&
          (item.status !== 'success' || item.observedFromUsageHeaders !== true)
      )
      .map((item) => {
        const normalized = normalizePersistedCodexQuotaState(item);
        return [normalized.authFileKey, normalized];
      })
  );
};

const isValidPersistedFraction = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 1;

const normalizePersistedGenericQuotaState = (
  item: GenericQuotaState & { authFileKey: string; pluginId: string; provider: string }
): GenericQuotaState & { authFileKey: string } => {
  const sanitizedGroups = Array.isArray(item.groups)
    ? item.groups
        .map((group) => ({
          ...group,
          buckets: Array.isArray(group.buckets)
            ? group.buckets.filter((bucket) => isValidPersistedFraction(bucket?.remainingFraction))
            : [],
        }))
        .filter((group) => group.buckets.length > 0)
    : [];
  const sanitizedSummary = Array.isArray(item.summary)
    ? item.summary.filter(
        (metric) => typeof metric?.value === 'number' && Number.isFinite(metric.value)
      )
    : [];
  const rest = { ...item };
  delete rest.latestPersistableWindowKeys;
  delete rest.latestPersistableObservationAtMs;
  return {
    ...rest,
    pluginId: item.pluginId.trim(),
    provider: item.provider.trim(),
    groups: sanitizedGroups,
    summary: sanitizedSummary,
    quotaInventoryObserved: false,
  };
};

const filterPersistableGenericQuota = (
  quota: Record<string, GenericQuotaState> | undefined
): Record<string, GenericQuotaState> => {
  if (!quota) return {};

  return Object.fromEntries(
    Object.values(quota)
      .filter(
        (
          item
        ): item is GenericQuotaState & { authFileKey: string; pluginId: string; provider: string } =>
          isPersistableQuotaState(item) &&
          typeof item.pluginId === 'string' &&
          item.pluginId.trim().length > 0 &&
          typeof item.provider === 'string' &&
          item.provider.trim().length > 0
      )
      .map((item) => normalizePersistedGenericQuotaState(item))
      .filter(
        (normalized) =>
          normalized.status !== 'success' ||
          normalized.groups.length > 0 ||
          normalized.summary.length > 0 ||
          Boolean(normalized.subscription)
      )
      .map((normalized) => [normalized.authFileKey, normalized])
  );
};

export const useQuotaStore = create<QuotaStoreState>()(
  persist(
    (set) => ({
      cacheScope: '',
      cacheGeneration: 0,
      ...emptyQuotaState,
      setAntigravityQuota: (updater) =>
        set((state) => ({
          antigravityQuota: resolveUpdater(updater, state.antigravityQuota),
        })),
      setClaudeQuota: (updater) =>
        set((state) => ({
          claudeQuota: resolveUpdater(updater, state.claudeQuota),
        })),
      setCodexQuota: (updater) =>
        set((state) => ({
          codexQuota: resolveUpdater(updater, state.codexQuota),
        })),
      setKimiQuota: (updater) =>
        set((state) => ({
          kimiQuota: resolveUpdater(updater, state.kimiQuota),
        })),
      setXaiQuota: (updater) =>
        set((state) => ({
          xaiQuota: resolveUpdater(updater, state.xaiQuota),
        })),
      setGenericQuota: (updater) =>
        set((state) => ({
          genericQuota: resolveUpdater(updater, state.genericQuota),
        })),
      activateQuotaCacheScope: (scope) =>
        set((state) => {
          const nextScope = scope.trim();
          if (state.cacheScope === nextScope) return state;
          return quotaStateForScope(nextScope, state.cacheGeneration + 1);
        }),
      clearQuotaCache: () => set((state) => quotaStateForScope('', state.cacheGeneration + 1)),
    }),
    {
      name: STORAGE_KEY_QUOTA_CACHE,
      storage: createJSONStorage(() => ({
        getItem: (name) => {
          if (typeof localStorage === 'undefined') return null;
          const data = obfuscatedStorage.getItem<Partial<QuotaStoreState>>(name);
          return data ? JSON.stringify(data) : null;
        },
        setItem: (name, value) => {
          if (typeof localStorage === 'undefined') return;
          obfuscatedStorage.setItem(name, JSON.parse(value));
        },
        removeItem: (name) => {
          if (typeof localStorage === 'undefined') return;
          obfuscatedStorage.removeItem(name);
        },
      })),
      partialize: (state) => ({
        cacheScope: state.cacheScope,
        antigravityQuota: filterPersistableAntigravityQuota(state.antigravityQuota),
        claudeQuota: filterPersistableQuotaStates(state.claudeQuota),
        codexQuota: filterPersistableCodexQuota(state.codexQuota),
        kimiQuota: filterPersistableQuotaStates(state.kimiQuota),
        xaiQuota: filterPersistableQuotaStates(state.xaiQuota),
        genericQuota: filterPersistableGenericQuota(state.genericQuota),
      }),
      merge: (persistedState, currentState) => {
        const persisted = persistedState as Partial<QuotaStoreState> | undefined;
        return {
          ...currentState,
          cacheScope: typeof persisted?.cacheScope === 'string' ? persisted.cacheScope : '',
          antigravityQuota: filterPersistableAntigravityQuota(persisted?.antigravityQuota),
          claudeQuota: filterPersistableQuotaStates(persisted?.claudeQuota),
          codexQuota: filterPersistableCodexQuota(persisted?.codexQuota),
          kimiQuota: filterPersistableQuotaStates(persisted?.kimiQuota),
          xaiQuota: filterPersistableQuotaStates(persisted?.xaiQuota),
          genericQuota: filterPersistableGenericQuota(persisted?.genericQuota),
        };
      },
    }
  )
);

export const captureQuotaCacheGeneration = (): number => useQuotaStore.getState().cacheGeneration;

export const isQuotaCacheGenerationCurrent = (generation: number): boolean =>
  useQuotaStore.getState().cacheGeneration === generation;

export const commitIfQuotaCacheCurrent = (generation: number, commit: () => void): boolean => {
  if (useQuotaStore.getState().cacheGeneration !== generation) return false;
  commit();
  return true;
};
