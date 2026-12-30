import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import i18n from '@/i18n';
import { useNotificationStore } from '@/stores/useNotificationStore';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import {
  usageServiceApi,
  type ApiKeyAlias,
  type ApiKeyAliasesResponse,
  type ModelPricesResponse,
  type ModelPriceSyncOptions,
  type ModelPriceSyncResponse,
  type UsageExportResponse,
  type UsageImportResponse,
  type UsageImportSession,
} from '@/services/api/usageService';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  getSwrEntrySnapshot,
  invalidateSwr,
  isSwrScopeActive,
  isSwrWriteTokenValid,
  readSwrSnapshot,
  subscribeSwrEntry,
  trackSwrActivity,
  writeSwrSnapshot,
  type SwrWriteToken,
} from '@/services/cache/swrCache';
import { useAuthStore } from '@/stores';
import {
  clearModelPriceFallback,
  clearModelPrices,
  loadModelPriceFallback,
  loadModelPrices,
  saveModelPriceFallback,
  type ModelPrice,
} from '@/utils/usage';
import {
  cancelUsageImportFile,
  uploadUsageImportFile,
  type UsageImportProgress,
} from '@/services/usageImportSession';
const MODEL_PRICES_SWR_QUERY_KEY = ['model-prices'] as const;
const API_KEY_ALIASES_SWR_QUERY_KEY = ['api-key-aliases'] as const;

interface ModelPricesSwrSnapshot {
  prices: Record<string, ModelPrice>;
  revision?: string;
  revisionKnown: boolean;
}

type StoredModelPricesSwrData = ModelPricesSwrSnapshot | Record<string, ModelPrice>;

function isModelPricesSwrSnapshot(value: unknown): value is ModelPricesSwrSnapshot {
  return (
    typeof value === 'object' &&
    value !== null &&
    'prices' in value &&
    typeof (value as ModelPricesSwrSnapshot).prices === 'object' &&
    (value as ModelPricesSwrSnapshot).prices !== null &&
    'revisionKnown' in value &&
    typeof (value as ModelPricesSwrSnapshot).revisionKnown === 'boolean'
  );
}

function normalizeModelPricesSwrSnapshot(
  raw: StoredModelPricesSwrData | undefined | null
): ModelPricesSwrSnapshot | null {
  if (!raw || typeof raw !== 'object') return null;
  if (isModelPricesSwrSnapshot(raw)) {
    return raw;
  }
  return {
    prices: raw as Record<string, ModelPrice>,
    revision: undefined,
    revisionKnown: false,
  };
}

function makeModelPricesSwrSnapshot(
  prices: Record<string, ModelPrice>,
  revision?: string,
  revisionKnown = true
): ModelPricesSwrSnapshot {
  return { prices, revision, revisionKnown };
}

// Module-level per-scope write authority so saves, syncs, and legacy migrations
// execute strictly in order across all mounted/keep-alive routes for the same
// connection scope, reloads join an in-flight migration instead of superseding
// it, and remounted editors see pending remote writes before mutating.
interface ScopePriceMutationTail {
  ownerId: symbol;
  tail: Promise<void>;
}

interface ScopeActiveMutationState {
  count: number;
  committed: boolean;
}

const scopePriceMutationTails = new Map<string, ScopePriceMutationTail>();
const scopeActiveMutationStates = new Map<string, ScopeActiveMutationState>();
const scopeMutationListeners = new Map<string, Set<(committed: boolean) => void>>();
const scopeInFlightMigration = new Map<string, Promise<ModelPricesSwrSnapshot | null>>();

function getScopeActiveMutationCount(scope: string): number {
  return scopeActiveMutationStates.get(scope)?.count ?? 0;
}

function invalidateScopedPriceCaches(modelPricesSwrScopeKey: string): void {
  // Scope model-prices invalidation to the originating connection so a late
  // commit for connection A never marks an unrelated active connection B unloaded.
  invalidateSwr('model-prices', modelPricesSwrScopeKey);
  invalidateSwr('model-price-usage-summary');
  invalidateSwr('dashboard-summary');
  invalidateSwr('monitoring-analytics');
}

function isPricesEntryInvalidated(swrScopeKey: string): boolean {
  const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
    swrScopeKey,
    MODEL_PRICES_SWR_QUERY_KEY
  );
  return Boolean(entry.hasData && entry.invalidatedAt >= (entry.updatedAt ?? 0));
}

function notifyScopeMutationListeners(scope: string, committed: boolean): void {
  const listeners = scopeMutationListeners.get(scope);
  if (!listeners || listeners.size === 0) return;
  for (const listener of Array.from(listeners)) {
    listener(committed);
  }
}

function subscribeScopeMutationState(
  scope: string,
  listener: (committed: boolean) => void
): () => void {
  let listeners = scopeMutationListeners.get(scope);
  if (!listeners) {
    listeners = new Set();
    scopeMutationListeners.set(scope, listeners);
  }
  listeners.add(listener);
  return () => {
    const current = scopeMutationListeners.get(scope);
    if (!current) return;
    current.delete(listener);
    if (current.size === 0) {
      scopeMutationListeners.delete(scope);
    }
  };
}


export interface UsagePayload {
  total_requests?: number;
  success_count?: number;
  failure_count?: number;
  total_tokens?: number;
  apis?: Record<string, unknown>;
  [key: string]: unknown;
}

export interface UseUsageDataReturn {
  usage: UsagePayload | null;
  loading: boolean;
  error: string;
  lastRefreshedAt: Date | null;
  modelPrices: Record<string, ModelPrice>;
  /** True once the current connection scope has a successful price snapshot. */
  modelPricesLoaded: boolean;
  /** Identity of the scope the price state belongs to. */
  modelPricesScopeKey: string;
  /** True while the price read for the current scope is in flight. */
  modelPricesLoading: boolean;
  /** Re-reads prices for the current scope without dropping the snapshot. */
  reloadModelPrices: (options?: {
    silent?: boolean;
    onlyIfInvalidated?: boolean;
  }) => Promise<void>;
  apiKeyAliases: ApiKeyAlias[];
  apiKeyAliasesLoaded?: boolean;
  apiKeyAliasesError?: boolean;
  usageServiceAvailable: boolean;
  setModelPrices: (prices: Record<string, ModelPrice>) => Promise<void>;
  updateModelPriceAssociation: (
    model: string,
    price: ModelPrice,
    expectedPrice: ModelPrice
  ) => Promise<void>;
  loadApiKeyAliases: () => Promise<void>;
  /**
   * Runs a price sync for the current scope. Resolves `null` when another scope
   * or a newer price operation superseded it, so callers never publish a stale
   * candidate set.
   */
  syncModelPrices: (
    models?: string[],
    options?: ModelPriceSyncOptions
  ) => Promise<ModelPriceSyncResponse | null>;
  exportUsage: () => Promise<UsageExportResponse>;
  importUsage: (file: File, options?: UsageImportOptions) => Promise<UsageImportResponse>;
  cancelUsageImport: (sessionId: string, file?: File) => Promise<UsageImportSession | null>;
  loadUsage: () => Promise<void>;
}

export interface UsageImportOptions {
  signal?: AbortSignal;
  onProgress?: (progress: UsageImportProgress) => void;
}

export interface UseUsageDataOptions {
  loadUsageEvents?: boolean;
  paused?: boolean;
}

export function useUsageData({
  loadUsageEvents = true,
  paused = false,
}: UseUsageDataOptions = {}): UseUsageDataReturn {
  const managementKey = useAuthStore((state) => state.managementKey);
  const apiBase = useAuthStore((state) => state.apiBase);
  const featureAvailability = usePanelFeatureAvailability();
  const [usage, setUsage] = useState<UsagePayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [lastRefreshedAt, setLastRefreshedAt] = useState<Date | null>(null);
  const managerServiceAvailable = featureAvailability.managerServiceAvailable;
  const availabilityChecking = featureAvailability.checking;
  const modelPriceServiceBase = featureAvailability.modelPricesAvailable
    ? featureAvailability.managerServiceBase
    : '';
  const usageEventsServiceBase = featureAvailability.requestMonitoringAvailable
    ? featureAvailability.managerServiceBase
    : '';
  // Prices are read, migrated and written back per connection scope. A single
  // generation covers all three so a late response from another scope can
  // never publish into the current one.
  const modelPricesScopeKey = useMemo(
    () => JSON.stringify([apiBase, managementKey, modelPriceServiceBase]),
    [apiBase, managementKey, modelPriceServiceBase]
  );
  const swrScopeKey = useMemo(
    () => buildSwrScopeKey([modelPricesScopeKey]),
    [modelPricesScopeKey]
  );
  const isUnmigratedEmptySnapshot = useCallback(
    (prices: Record<string, ModelPrice>) =>
      Boolean(modelPriceServiceBase) &&
      Object.keys(prices).length === 0 &&
      (scopeInFlightMigration.has(modelPricesScopeKey) || Object.keys(loadModelPrices()).length > 0),
    [modelPriceServiceBase, modelPricesScopeKey]
  );
  const rawInitialPricesSnapshot = !availabilityChecking
    ? readSwrSnapshot<StoredModelPricesSwrData>(swrScopeKey, MODEL_PRICES_SWR_QUERY_KEY)
    : null;
  const normalizedInitialPricesSnapshot = normalizeModelPricesSwrSnapshot(
    rawInitialPricesSnapshot?.data
  );
  const initialPricesInvalidated =
    !availabilityChecking && isPricesEntryInvalidated(swrScopeKey);
  const initialPricesSnapshot =
    rawInitialPricesSnapshot &&
    normalizedInitialPricesSnapshot &&
    !isUnmigratedEmptySnapshot(normalizedInitialPricesSnapshot.prices)
      ? {
          data: normalizedInitialPricesSnapshot,
          updatedAt: rawInitialPricesSnapshot.updatedAt,
          isStale: rawInitialPricesSnapshot.isStale,
        }
      : null;
  const initialPricesBaselineValid =
    Boolean(initialPricesSnapshot) &&
    !initialPricesInvalidated &&
    (!modelPriceServiceBase || Boolean(initialPricesSnapshot?.data.revisionKnown));
  const initialAliasesSnapshot = !availabilityChecking
    ? readSwrSnapshot<ApiKeyAlias[]>(swrScopeKey, API_KEY_ALIASES_SWR_QUERY_KEY)
    : null;
  const [modelPrices, setModelPricesState] = useState<Record<string, ModelPrice>>(
    () => initialPricesSnapshot?.data.prices ?? {}
  );
  const [modelPricesLoaded, setModelPricesLoaded] = useState(() => initialPricesBaselineValid);
  const [apiKeyAliases, setApiKeyAliases] = useState<ApiKeyAlias[]>(
    () => initialAliasesSnapshot?.data ?? []
  );
  const [apiKeyAliasesLoaded, setApiKeyAliasesLoaded] = useState(() =>
    Boolean(initialAliasesSnapshot)
  );
  const [apiKeyAliasesError, setApiKeyAliasesError] = useState(false);
  const [usageServiceAvailable, setUsageServiceAvailable] = useState(false);
  const requestIdRef = useRef(0);
  const aliasRequestIdRef = useRef(0);
  const aliasScopeKey = JSON.stringify([
    apiBase,
    availabilityChecking,
    managementKey,
    modelPriceServiceBase,
  ]);
  const modelPricesScopeRef = useRef(modelPricesScopeKey);
  const prevPricesScopeRef = useRef(modelPricesScopeKey);
  const prevAliasesScopeRef = useRef(aliasScopeKey);
  const modelPricesRequestIdRef = useRef(0);
  const lastConfirmedPriceRequestIdRef = useRef(0);
  const modelPricesLoadedRef = useRef(initialPricesBaselineValid);
  const modelPricesRef = useRef<Record<string, ModelPrice>>(
    initialPricesSnapshot?.data.prices ?? {}
  );
  const confirmedModelPricesRef = useRef<Record<string, ModelPrice>>(
    initialPricesSnapshot?.data.prices ?? {}
  );
  const modelPricesRevisionRef = useRef<string | undefined>(
    initialPricesBaselineValid ? initialPricesSnapshot?.data.revision : undefined
  );
  const modelPricesBaselineVerifiedRef = useRef<boolean>(
    initialPricesBaselineValid
      ? !modelPriceServiceBase || Boolean(initialPricesSnapshot?.data.revisionKnown)
      : false
  );
  const lastAppliedSharedSnapshotRef = useRef<{
    hasData: boolean;
    data: ModelPricesSwrSnapshot | undefined;
    updatedAt: number | null;
  }>({
    hasData: initialPricesBaselineValid,
    data: initialPricesBaselineValid ? initialPricesSnapshot?.data : undefined,
    updatedAt: initialPricesBaselineValid ? (initialPricesSnapshot?.updatedAt ?? null) : null,
  });
  const instanceIdRef = useRef<symbol>(Symbol('useUsageData'));
  const activePriceMutationsByScopeRef = useRef<Map<string, number>>(new Map());
  const priceInvalidatedRef = useRef(initialPricesInvalidated);
  // The mount effect always starts a price read when uncached or invalidated.
  const [modelPricesLoading, setModelPricesLoading] = useState(
    () => !paused && !initialPricesBaselineValid
  );
  const [remoteScopeMutationPending, setRemoteScopeMutationPending] = useState(
    () =>
      getScopeActiveMutationCount(modelPricesScopeKey) >
      (activePriceMutationsByScopeRef.current.get(modelPricesScopeKey) ?? 0)
  );
  const prevRemotePendingRef = useRef(remoteScopeMutationPending);

  const beginPriceMutation = useCallback((scope: string) => {
    const counts = activePriceMutationsByScopeRef.current;
    counts.set(scope, (counts.get(scope) ?? 0) + 1);
    const existing = scopeActiveMutationStates.get(scope);
    if (existing) {
      existing.count += 1;
    } else {
      scopeActiveMutationStates.set(scope, { count: 1, committed: false });
    }
    notifyScopeMutationListeners(scope, false);
  }, []);

  const endPriceMutation = useCallback((scope: string, committed: boolean) => {
    const counts = activePriceMutationsByScopeRef.current;
    const nextLocal = (counts.get(scope) ?? 0) - 1;
    if (nextLocal <= 0) {
      counts.delete(scope);
    } else {
      counts.set(scope, nextLocal);
    }
    const state = scopeActiveMutationStates.get(scope);
    let settledWithCommit = false;
    if (state) {
      if (committed) {
        state.committed = true;
      }
      state.count -= 1;
      if (state.count <= 0) {
        settledWithCommit = state.committed;
        scopeActiveMutationStates.delete(scope);
      }
    }
    notifyScopeMutationListeners(scope, settledWithCommit);
  }, []);

  const recordAppliedSharedSnapshot = useCallback(
    (requestSwrScopeKey: string, fallbackData?: ModelPricesSwrSnapshot) => {
      const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
        requestSwrScopeKey,
        MODEL_PRICES_SWR_QUERY_KEY
      );
      const normalized = normalizeModelPricesSwrSnapshot(entry.data);
      if (entry.hasData && normalized !== null && entry.invalidatedAt < (entry.updatedAt ?? 0)) {
        lastAppliedSharedSnapshotRef.current = {
          hasData: true,
          data: normalized,
          updatedAt: entry.updatedAt,
        };
      } else if (fallbackData !== undefined) {
        lastAppliedSharedSnapshotRef.current = {
          hasData: false,
          data: fallbackData,
          updatedAt: null,
        };
      }
    },
    []
  );

  const applySharedPricesSnapshot = useCallback(
    (snapshot: ModelPricesSwrSnapshot, requestScope: string, updatedAt: number | null = null) => {
      if (modelPricesScopeRef.current !== requestScope) return;
      if ((activePriceMutationsByScopeRef.current.get(requestScope) ?? 0) > 0) return;
      if (isUnmigratedEmptySnapshot(snapshot.prices)) return;
      const verifiedBaseline = !modelPriceServiceBase || snapshot.revisionKnown;
      priceInvalidatedRef.current = false;
      lastAppliedSharedSnapshotRef.current = {
        hasData: true,
        data: snapshot,
        updatedAt,
      };
      const changed =
        modelPricesLoadedRef.current !== verifiedBaseline ||
        modelPricesRef.current !== snapshot.prices ||
        modelPricesRevisionRef.current !== snapshot.revision ||
        modelPricesBaselineVerifiedRef.current !== verifiedBaseline;
      if (!changed) {
        if (verifiedBaseline) {
          setModelPricesLoading(false);
        }
        return;
      }
      // Invalidate any earlier read-only fetch for this scope when adopting a
      // verified shared snapshot written by another route.
      if (verifiedBaseline) {
        const nextRequestId = modelPricesRequestIdRef.current + 1;
        modelPricesRequestIdRef.current = nextRequestId;
        lastConfirmedPriceRequestIdRef.current = nextRequestId;
      }
      modelPricesLoadedRef.current = verifiedBaseline;
      confirmedModelPricesRef.current = snapshot.prices;
      modelPricesRef.current = snapshot.prices;
      modelPricesRevisionRef.current = verifiedBaseline ? snapshot.revision : undefined;
      modelPricesBaselineVerifiedRef.current = verifiedBaseline;
      setModelPricesLoaded(verifiedBaseline);
      setModelPricesState(snapshot.prices);
      if (verifiedBaseline) {
        setModelPricesLoading(false);
      }
    },
    [isUnmigratedEmptySnapshot, modelPriceServiceBase]
  );

  const reconcileSharedPricesAfterFailedMutation = useCallback(
    (requestScope: string) => {
      if (availabilityChecking) return;
      if (modelPricesScopeRef.current !== requestScope) return;
      if ((activePriceMutationsByScopeRef.current.get(requestScope) ?? 0) > 0) return;
      const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
        buildSwrScopeKey([requestScope]),
        MODEL_PRICES_SWR_QUERY_KEY
      );
      const lastApplied = lastAppliedSharedSnapshotRef.current;
      const normalized = normalizeModelPricesSwrSnapshot(entry.data);
      if (entry.hasData && normalized !== null) {
        if (entry.invalidatedAt >= (entry.updatedAt ?? 0)) {
          priceInvalidatedRef.current = true;
          return;
        }
        if (
          entry.updatedAt !== lastApplied.updatedAt ||
          normalized.prices !== lastApplied.data?.prices ||
          normalized.revision !== lastApplied.data?.revision
        ) {
          applySharedPricesSnapshot(normalized, requestScope, entry.updatedAt);
        }
        return;
      }
      if (lastApplied.hasData && modelPricesLoadedRef.current) {
        priceInvalidatedRef.current = true;
      }
    },
    [applySharedPricesSnapshot, availabilityChecking]
  );

  // Another connection's prices must not survive a scope switch, and any
  // in-flight read/migration/write for the old scope becomes stale.
  useLayoutEffect(() => {
    modelPricesScopeRef.current = modelPricesScopeKey;
    if (prevPricesScopeRef.current !== modelPricesScopeKey) {
      prevPricesScopeRef.current = modelPricesScopeKey;
      modelPricesRequestIdRef.current += 1;
      lastConfirmedPriceRequestIdRef.current = 0;
      const nextInvalidated = !availabilityChecking && isPricesEntryInvalidated(swrScopeKey);
      priceInvalidatedRef.current = nextInvalidated;
      const rawSnapshot = !availabilityChecking
        ? readSwrSnapshot<StoredModelPricesSwrData>(swrScopeKey, MODEL_PRICES_SWR_QUERY_KEY)
        : null;
      const normalizedSnapshot = normalizeModelPricesSwrSnapshot(rawSnapshot?.data);
      const snapshot =
        rawSnapshot &&
        normalizedSnapshot &&
        !isUnmigratedEmptySnapshot(normalizedSnapshot.prices)
          ? {
              data: normalizedSnapshot,
              updatedAt: rawSnapshot.updatedAt,
            }
          : null;
      const snapshotBaselineValid =
        Boolean(snapshot) &&
        !nextInvalidated &&
        (!modelPriceServiceBase || Boolean(snapshot?.data.revisionKnown));
      if (snapshotBaselineValid && snapshot) {
        modelPricesLoadedRef.current = true;
        setModelPricesLoaded(true);
        confirmedModelPricesRef.current = snapshot.data.prices;
        modelPricesRef.current = snapshot.data.prices;
        modelPricesRevisionRef.current = snapshot.data.revision;
        modelPricesBaselineVerifiedRef.current = true;
        lastAppliedSharedSnapshotRef.current = {
          hasData: true,
          data: snapshot.data,
          updatedAt: snapshot.updatedAt,
        };
        setModelPricesState(snapshot.data.prices);
        setModelPricesLoading(false);
      } else {
        modelPricesLoadedRef.current = false;
        setModelPricesLoaded(false);
        confirmedModelPricesRef.current = snapshot?.data.prices ?? {};
        modelPricesRef.current = snapshot?.data.prices ?? {};
        modelPricesRevisionRef.current = undefined;
        modelPricesBaselineVerifiedRef.current = false;
        lastAppliedSharedSnapshotRef.current = {
          hasData: false,
          data: undefined,
          updatedAt: null,
        };
        setModelPricesState(snapshot?.data.prices ?? {});
        setModelPricesLoading(!paused);
      }
    }
    const nextRemotePending =
      getScopeActiveMutationCount(modelPricesScopeKey) >
      (activePriceMutationsByScopeRef.current.get(modelPricesScopeKey) ?? 0);
    prevRemotePendingRef.current = nextRemotePending;
    setRemoteScopeMutationPending(nextRemotePending);
    return () => {
      modelPricesRequestIdRef.current += 1;
    };
    // Intentionally keyed on modelPricesScopeKey; swrScopeKey derives 1:1 from it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [modelPricesScopeKey]);

  // Another connection's aliases must not survive a scope switch.
  useLayoutEffect(() => {
    if (prevAliasesScopeRef.current !== aliasScopeKey) {
      prevAliasesScopeRef.current = aliasScopeKey;
      aliasRequestIdRef.current += 1;
      const snapshot = !availabilityChecking
        ? readSwrSnapshot<ApiKeyAlias[]>(swrScopeKey, API_KEY_ALIASES_SWR_QUERY_KEY)
        : null;
      if (snapshot) {
        setApiKeyAliases(snapshot.data);
        setApiKeyAliasesError(false);
        setApiKeyAliasesLoaded(true);
      } else {
        setApiKeyAliases([]);
        setApiKeyAliasesLoaded(false);
        setApiKeyAliasesError(false);
      }
    }
    return () => {
      aliasRequestIdRef.current += 1;
    };
    // Intentionally keyed on aliasScopeKey; swrScopeKey derives from modelPricesScopeKey.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [aliasScopeKey]);

  const getModelPricesFromApi = useCallback(async (): Promise<ModelPricesResponse> => {
    if (!modelPriceServiceBase) {
      return { prices: {} };
    }
    return trackSwrActivity(usageServiceApi.getModelPrices(modelPriceServiceBase, managementKey));
  }, [managementKey, modelPriceServiceBase]);

  const getApiKeyAliasesFromApi = useCallback(async (): Promise<ApiKeyAliasesResponse> => {
    if (!modelPriceServiceBase) {
      return { items: [] };
    }
    return trackSwrActivity(usageServiceApi.getApiKeyAliases(modelPriceServiceBase, managementKey));
  }, [managementKey, modelPriceServiceBase]);

  const saveModelPricesToApi = useCallback(
    async (
      prices: Record<string, ModelPrice>,
      expectedRevision?: string
    ): Promise<ModelPricesResponse> => {
      if (!modelPriceServiceBase) {
        throw new Error('model_price_api_unavailable');
      }
      return usageServiceApi.saveModelPrices(
        modelPriceServiceBase,
        prices,
        managementKey,
        expectedRevision
      );
    },
    [managementKey, modelPriceServiceBase]
  );

  const updateModelPriceAssociationToApi = useCallback(
    async (
      model: string,
      price: ModelPrice,
      expectedPrice: ModelPrice
    ): Promise<ModelPricesResponse> => {
      if (!modelPriceServiceBase) {
        throw new Error('model_price_api_unavailable');
      }
      return usageServiceApi.updateModelPriceAssociation(
        modelPriceServiceBase,
        model,
        price,
        expectedPrice,
        managementKey
      );
    },
    [managementKey, modelPriceServiceBase]
  );

  const syncModelPricesFromApi = useCallback(
    async (
      models?: string[],
      options?: ModelPriceSyncOptions
    ): Promise<ModelPriceSyncResponse> => {
      if (!modelPriceServiceBase) {
        throw new Error('model_price_sync_requires_usage_service');
      }
      return usageServiceApi.syncModelPrices(modelPriceServiceBase, managementKey, models, options);
    },
    [managementKey, modelPriceServiceBase]
  );

  const exportUsageFromApi = useCallback(async (): Promise<UsageExportResponse> => {
    if (!usageEventsServiceBase) {
      throw new Error('usage_import_export_requires_usage_service');
    }
    return usageServiceApi.exportUsage(usageEventsServiceBase, managementKey);
  }, [managementKey, usageEventsServiceBase]);

  const importUsageToApi = useCallback(
    async (file: File, options?: UsageImportOptions): Promise<UsageImportResponse> => {
      if (!usageEventsServiceBase) {
        throw new Error('usage_import_export_requires_usage_service');
      }
      return uploadUsageImportFile({
        base: usageEventsServiceBase,
        managementKey,
        file,
        signal: options?.signal,
        onProgress: options?.onProgress,
      });
    },
    [managementKey, usageEventsServiceBase]
  );

  const cancelUsageImportOnApi = useCallback(
    async (sessionId: string, file?: File): Promise<UsageImportSession | null> => {
      if (!usageEventsServiceBase) {
        throw new Error('usage_import_export_requires_usage_service');
      }
      return cancelUsageImportFile({
        base: usageEventsServiceBase,
        managementKey,
        sessionId,
        file,
      });
    },
    [managementKey, usageEventsServiceBase]
  );

  const loadModelPricesFromStorage = useCallback(
    async (options: { silent?: boolean } = {}) => {
      if (availabilityChecking) return;
      if (modelPricesScopeRef.current !== modelPricesScopeKey) return;
      const requestScope = modelPricesScopeKey;
      const requestSwrScopeKey = buildSwrScopeKey([requestScope]);
      const hasServiceBase = Boolean(modelPriceServiceBase);

      // Join an in-flight migration for this scope instead of advancing the local
      // request generation and superseding the pending migration PUT.
      const existingMigration = hasServiceBase ? scopeInFlightMigration.get(requestScope) : null;
      if (existingMigration) {
        if (!options.silent) {
          setModelPricesLoading(true);
        }
        try {
          const migratedSnapshot = await existingMigration;
          if (modelPricesScopeRef.current !== requestScope) return;
          if (migratedSnapshot) {
            const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
              requestSwrScopeKey,
              MODEL_PRICES_SWR_QUERY_KEY
            );
            applySharedPricesSnapshot(migratedSnapshot, requestScope, entry.updatedAt);
          }
        } finally {
          if (modelPricesScopeRef.current === requestScope) {
            setModelPricesLoading(false);
          }
        }
        return;
      }

      const requestId = modelPricesRequestIdRef.current + 1;
      modelPricesRequestIdRef.current = requestId;
      const isCurrentRequest = () =>
        modelPricesRequestIdRef.current === requestId && modelPricesScopeRef.current === requestScope;
      const publish = (
        prices: Record<string, ModelPrice>,
        writeToken?: SwrWriteToken,
        revision?: string
      ): boolean => {
        if (writeToken && !isSwrWriteTokenValid(writeToken)) {
          return false;
        }
        const snapshot = makeModelPricesSwrSnapshot(prices, revision, true);
        if (hasServiceBase || !availabilityChecking) {
          const wrote = writeSwrSnapshot(
            requestSwrScopeKey,
            MODEL_PRICES_SWR_QUERY_KEY,
            snapshot,
            writeToken
          );
          if (writeToken && !wrote) {
            return false;
          }
        }
        priceInvalidatedRef.current = false;
        modelPricesLoadedRef.current = true;
        setModelPricesLoaded(true);
        lastConfirmedPriceRequestIdRef.current = requestId;
        confirmedModelPricesRef.current = prices;
        modelPricesRef.current = prices;
        modelPricesRevisionRef.current = revision;
        modelPricesBaselineVerifiedRef.current = true;
        recordAppliedSharedSnapshot(requestSwrScopeKey, snapshot);
        setModelPricesState(prices);
        return true;
      };
      const legacyPrices = loadModelPrices();
      if (!options.silent) {
        setModelPricesLoading(true);
      }
      try {
        if (!hasServiceBase) {
          // Standalone mode persists per-scope model prices strictly in localStorage;
          // never drop them as an "authoritative empty" remote response.
          const scopedFallback = loadModelPriceFallback(requestScope);
          if (Object.keys(scopedFallback).length > 0) {
            publish(scopedFallback);
            clearModelPrices();
            return;
          }
          if (Object.keys(legacyPrices).length > 0) {
            saveModelPriceFallback(requestScope, legacyPrices);
            clearModelPrices();
            publish(legacyPrices);
            return;
          }
          publish({});
          return;
        }
        const swrWriteToken = captureSwrWriteToken(
          requestSwrScopeKey,
          MODEL_PRICES_SWR_QUERY_KEY
        );
        const response = await getModelPricesFromApi();
        if (!isCurrentRequest()) return;
        const apiPrices = response.prices ?? {};
        const tokenValid = isSwrWriteTokenValid(swrWriteToken);
        if (!tokenValid) {
          const currentEntry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
            requestSwrScopeKey,
            MODEL_PRICES_SWR_QUERY_KEY
          );
          const normalizedCurrent = normalizeModelPricesSwrSnapshot(currentEntry.data);
          const sharedEmptyPrefetchBeforeMigration =
            Object.keys(apiPrices).length === 0 &&
            Object.keys(legacyPrices).length > 0 &&
            currentEntry.hasData &&
            normalizedCurrent !== null &&
            currentEntry.invalidatedAt < (currentEntry.updatedAt ?? 0) &&
            Object.keys(normalizedCurrent.prices).length === 0;
          if (!sharedEmptyPrefetchBeforeMigration) {
            return;
          }
        }
        if (Object.keys(apiPrices).length > 0) {
          if (!publish(apiPrices, swrWriteToken, response.revision)) return;
          clearModelPrices();
          clearModelPriceFallback(requestScope);
          return;
        }
        if (Object.keys(legacyPrices).length > 0) {
          const pendingMigration = scopeInFlightMigration.get(requestScope);
          if (pendingMigration) {
            const migratedSnapshot = await pendingMigration;
            if (migratedSnapshot && modelPricesScopeRef.current === requestScope) {
              const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
                requestSwrScopeKey,
                MODEL_PRICES_SWR_QUERY_KEY
              );
              applySharedPricesSnapshot(migratedSnapshot, requestScope, entry.updatedAt);
            }
            return;
          }
          if ((activePriceMutationsByScopeRef.current.get(requestScope) ?? 0) > 0) {
            return;
          }
          beginPriceMutation(requestScope);
          const previousTailEntry = scopePriceMutationTails.get(requestScope) ?? null;
          let release!: () => void;
          const currentTail = new Promise<void>((resolve) => {
            release = resolve;
          });
          const currentTailEntry: ScopePriceMutationTail = {
            ownerId: instanceIdRef.current,
            tail: currentTail,
          };
          scopePriceMutationTails.set(requestScope, currentTailEntry);
          let resolveMigration!: (value: ModelPricesSwrSnapshot | null) => void;
          const migrationPromise = new Promise<ModelPricesSwrSnapshot | null>((resolve) => {
            resolveMigration = resolve;
          });
          scopeInFlightMigration.set(requestScope, migrationPromise);
          let migrationSucceeded = false;
          let crossEpochCommit = false;
          let publishedMigration: ModelPricesSwrSnapshot | null = null;
          try {
            if (previousTailEntry) {
              await previousTailEntry.tail;
            }
            if (!isSwrScopeActive(swrWriteToken)) return;
            // Re-check after waiting on any earlier scope write: only a newer write
            // (invalidating this read's token) or cleared legacy storage supersedes migration;
            // an older pre-read cache entry must not defeat a fresh empty server read.
            const latestLegacy = loadModelPrices();
            const latestEntry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
              requestSwrScopeKey,
              MODEL_PRICES_SWR_QUERY_KEY
            );
            const normalizedLatest = normalizeModelPricesSwrSnapshot(latestEntry.data);
            const hasNewerConfirmedNonEmptyPrices =
              !isSwrWriteTokenValid(swrWriteToken) &&
              latestEntry.hasData &&
              normalizedLatest !== null &&
              latestEntry.invalidatedAt < (latestEntry.updatedAt ?? 0) &&
              Object.keys(normalizedLatest.prices).length > 0;
            if (Object.keys(latestLegacy).length === 0 || hasNewerConfirmedNonEmptyPrices) {
              if (hasNewerConfirmedNonEmptyPrices && normalizedLatest) {
                publishedMigration = normalizedLatest;
              }
              return;
            }
            const migrated = await saveModelPricesToApi(latestLegacy, response.revision);
            // Server persistence succeeded for this scope: commit shared cache,
            // legacy cleanup, and analytics invalidation even if the initiating
            // route unmounted, unless the session/scope cache was globally reset.
            const migratedPrices = migrated.prices ?? latestLegacy;
            const migratedSnapshot = makeModelPricesSwrSnapshot(
              migratedPrices,
              migrated.revision,
              true
            );
            migrationSucceeded = true;
            clearModelPrices();
            clearModelPriceFallback(requestScope);
            if (isSwrScopeActive(swrWriteToken)) {
              publishedMigration = migratedSnapshot;
              invalidateScopedPriceCaches(requestSwrScopeKey);
              writeSwrSnapshot(
                requestSwrScopeKey,
                MODEL_PRICES_SWR_QUERY_KEY,
                migratedSnapshot
              );
            } else {
              // Defer cross-epoch invalidation until after migration promise cleanup
              // so reloading listeners do not rejoin the settling promise.
              crossEpochCommit = true;
            }
            if (isCurrentRequest() && isSwrScopeActive(swrWriteToken)) {
              priceInvalidatedRef.current = false;
              modelPricesLoadedRef.current = true;
              setModelPricesLoaded(true);
              lastConfirmedPriceRequestIdRef.current = requestId;
              confirmedModelPricesRef.current = migratedPrices;
              modelPricesRef.current = migratedPrices;
              modelPricesRevisionRef.current = migrated.revision;
              modelPricesBaselineVerifiedRef.current = true;
              recordAppliedSharedSnapshot(requestSwrScopeKey, migratedSnapshot);
              setModelPricesState(migratedPrices);
            }
          } finally {
            if (scopeInFlightMigration.get(requestScope) === migrationPromise) {
              scopeInFlightMigration.delete(requestScope);
            }
            resolveMigration(publishedMigration);
            release();
            if (scopePriceMutationTails.get(requestScope) === currentTailEntry) {
              scopePriceMutationTails.delete(requestScope);
            }
            if (crossEpochCommit) {
              // Fence same-connection cached/in-flight reads without leaking old-epoch data.
              invalidateScopedPriceCaches(requestSwrScopeKey);
            }
            endPriceMutation(requestScope, migrationSucceeded);
            if (!migrationSucceeded) {
              reconcileSharedPricesAfterFailedMutation(requestScope);
            }
          }
          return;
        }
        // A successful empty result is authoritative for this scope: local edits
        // left by a failed save must neither override it nor be pushed to the
        // gateway, so they are dropped here.
        if (!publish({}, swrWriteToken, response.revision)) return;
        clearModelPriceFallback(requestScope);
      } catch {
        if (!isCurrentRequest()) return;
        // If the shared snapshot is explicitly invalidated, keep replacement writes
        // disabled until an authoritative read succeeds.
        if (hasServiceBase && isPricesEntryInvalidated(requestSwrScopeKey)) {
          modelPricesLoadedRef.current = false;
          setModelPricesLoaded(false);
          return;
        }
        // A same-scope failure keeps the last successful snapshot; only scopes
        // that never loaded fall back to local prices.
        if (!modelPricesLoadedRef.current) {
          const scopedFallback = loadModelPriceFallback(requestScope);
          const fallbackPrices =
            Object.keys(scopedFallback).length > 0 ? scopedFallback : legacyPrices;
          confirmedModelPricesRef.current = fallbackPrices;
          modelPricesRef.current = fallbackPrices;
          setModelPricesState(fallbackPrices);
        }
      } finally {
        if (isCurrentRequest()) setModelPricesLoading(false);
      }
    },
    [
      applySharedPricesSnapshot,
      availabilityChecking,
      beginPriceMutation,
      endPriceMutation,
      getModelPricesFromApi,
      modelPriceServiceBase,
      modelPricesScopeKey,
      reconcileSharedPricesAfterFailedMutation,
      recordAppliedSharedSnapshot,
      saveModelPricesToApi,
    ]
  );

  const reloadModelPrices = useCallback(
    async (options?: { silent?: boolean; onlyIfInvalidated?: boolean }) => {
      if (options?.onlyIfInvalidated) {
        if (!availabilityChecking) {
          const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
            swrScopeKey,
            MODEL_PRICES_SWR_QUERY_KEY
          );
          const normalized = normalizeModelPricesSwrSnapshot(entry.data);
          if (
            entry.hasData &&
            normalized !== null &&
            entry.invalidatedAt < (entry.updatedAt ?? 0) &&
            !isUnmigratedEmptySnapshot(normalized.prices) &&
            (!modelPriceServiceBase || normalized.revisionKnown)
          ) {
            applySharedPricesSnapshot(normalized, modelPricesScopeKey, entry.updatedAt);
            return;
          }
        }
        if (!priceInvalidatedRef.current && modelPricesLoadedRef.current) {
          return;
        }
      }
      await loadModelPricesFromStorage({ silent: options?.silent });
    },
    [
      applySharedPricesSnapshot,
      availabilityChecking,
      isUnmigratedEmptySnapshot,
      loadModelPricesFromStorage,
      modelPriceServiceBase,
      modelPricesScopeKey,
      swrScopeKey,
    ]
  );

  const loadApiKeyAliases = useCallback(async () => {
    if (availabilityChecking) {
      return;
    }
    const requestId = aliasRequestIdRef.current + 1;
    aliasRequestIdRef.current = requestId;
    const requestSwrScopeKey = swrScopeKey;
    const swrWriteToken = captureSwrWriteToken(
      requestSwrScopeKey,
      API_KEY_ALIASES_SWR_QUERY_KEY
    );
    try {
      const response = await getApiKeyAliasesFromApi();
      if (aliasRequestIdRef.current !== requestId) return;
      const items = Array.isArray(response.items) ? response.items : [];
      writeSwrSnapshot(requestSwrScopeKey, API_KEY_ALIASES_SWR_QUERY_KEY, items, swrWriteToken);
      setApiKeyAliases(items);
      setApiKeyAliasesError(false);
      setApiKeyAliasesLoaded(true);
    } catch {
      if (aliasRequestIdRef.current !== requestId) return;
      setApiKeyAliasesError(true);
      setApiKeyAliasesLoaded(false);
      useNotificationStore
        .getState()
        .showNotification(i18n.t('notification.refresh_failed'), 'error');
    }
  }, [availabilityChecking, getApiKeyAliasesFromApi, swrScopeKey]);

  const loadUsage = useCallback(async () => {
    const requestId = requestIdRef.current + 1;
    requestIdRef.current = requestId;
    if (!loadUsageEvents) {
      setUsageServiceAvailable(false);
      setUsage(null);
      setLastRefreshedAt(null);
      setLoading(false);
      setError('');
      return;
    }

    setLoading(true);
    setError('');

    try {
      if (!usageEventsServiceBase) {
        setUsageServiceAvailable(false);
        setUsage(null);
        setLastRefreshedAt(null);
        return;
      }
      setUsageServiceAvailable(true);
      const payload = await usageServiceApi.getUsage(usageEventsServiceBase, managementKey);
      if (requestIdRef.current !== requestId) return;
      setUsage(payload ?? null);
      setLastRefreshedAt(new Date());
    } catch (err) {
      if (requestIdRef.current !== requestId) return;
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (requestIdRef.current === requestId) {
        setLoading(false);
      }
    }
  }, [loadUsageEvents, managementKey, usageEventsServiceBase]);

  // Keep all mounted/keep-alive consumers within the same scope aligned when
  // another route saves or syncs model prices into the shared SWR cache.
  useEffect(() => {
    if (availabilityChecking) {
      return;
    }
    const syncFromEntry = (fromNotification: boolean) => {
      const entry = getSwrEntrySnapshot<StoredModelPricesSwrData>(
        swrScopeKey,
        MODEL_PRICES_SWR_QUERY_KEY
      );
      const normalized = normalizeModelPricesSwrSnapshot(entry.data);
      if (entry.hasData && normalized !== null) {
        if (entry.invalidatedAt >= (entry.updatedAt ?? 0)) {
          priceInvalidatedRef.current = true;
          if ((activePriceMutationsByScopeRef.current.get(modelPricesScopeKey) ?? 0) === 0) {
            modelPricesLoadedRef.current = false;
            modelPricesBaselineVerifiedRef.current = false;
            setModelPricesLoaded(false);
          }
          return;
        }
        applySharedPricesSnapshot(normalized, modelPricesScopeKey, entry.updatedAt);
        return;
      }
      if (fromNotification && modelPricesLoadedRef.current) {
        priceInvalidatedRef.current = true;
      }
    };
    const syncRemoteMutationState = (committed: boolean) => {
      const wasRemotePending = prevRemotePendingRef.current;
      const nextRemotePending =
        getScopeActiveMutationCount(modelPricesScopeKey) >
        (activePriceMutationsByScopeRef.current.get(modelPricesScopeKey) ?? 0);
      prevRemotePendingRef.current = nextRemotePending;
      setRemoteScopeMutationPending(nextRemotePending);
      // Only reconcile after a confirmed server write completes; never re-trigger
      // automatic reloads/migrations when a peer mutation failed.
      if (committed && wasRemotePending && !nextRemotePending && !paused) {
        const expectedScope = modelPricesScopeKey;
        const expectedSwrScopeKey = swrScopeKey;
        queueMicrotask(() => {
          if (modelPricesScopeRef.current !== expectedScope) return;
          if ((activePriceMutationsByScopeRef.current.get(expectedScope) ?? 0) > 0) return;
          if (
            isPricesEntryInvalidated(expectedSwrScopeKey) ||
            !modelPricesLoadedRef.current
          ) {
            void loadModelPricesFromStorage({ silent: false });
          }
        });
      }
    };
    const unsubscribeSwr = subscribeSwrEntry(swrScopeKey, MODEL_PRICES_SWR_QUERY_KEY, () => {
      syncFromEntry(true);
    });
    const unsubscribeMutations = subscribeScopeMutationState(
      modelPricesScopeKey,
      syncRemoteMutationState
    );
    syncFromEntry(false);
    syncRemoteMutationState(false);
    return () => {
      unsubscribeSwr();
      unsubscribeMutations();
    };
  }, [
    applySharedPricesSnapshot,
    availabilityChecking,
    loadModelPricesFromStorage,
    modelPricesScopeKey,
    paused,
    swrScopeKey,
  ]);

  useEffect(() => {
    if (paused) {
      return;
    }
    const rawPricesSnapshot = !availabilityChecking
      ? readSwrSnapshot<StoredModelPricesSwrData>(swrScopeKey, MODEL_PRICES_SWR_QUERY_KEY)
      : null;
    const normalizedPricesSnapshot = normalizeModelPricesSwrSnapshot(rawPricesSnapshot?.data);
    const pricesInvalidated = !availabilityChecking && isPricesEntryInvalidated(swrScopeKey);
    const pricesSnapshot =
      rawPricesSnapshot &&
      normalizedPricesSnapshot &&
      !isUnmigratedEmptySnapshot(normalizedPricesSnapshot.prices)
        ? {
            data: normalizedPricesSnapshot,
            updatedAt: rawPricesSnapshot.updatedAt,
            isStale: rawPricesSnapshot.isStale,
          }
        : null;
    const canReuseFreshPricesSnapshot =
      Boolean(pricesSnapshot) &&
      !pricesSnapshot!.isStale &&
      !pricesInvalidated &&
      (!modelPriceServiceBase || pricesSnapshot!.data.revisionKnown);
    if (canReuseFreshPricesSnapshot && pricesSnapshot) {
      applySharedPricesSnapshot(pricesSnapshot.data, modelPricesScopeKey, pricesSnapshot.updatedAt);
    } else {
      void loadModelPricesFromStorage({
        silent: Boolean(pricesSnapshot) && !pricesInvalidated,
      });
    }
    const aliasesSnapshot = !availabilityChecking
      ? readSwrSnapshot<ApiKeyAlias[]>(swrScopeKey, API_KEY_ALIASES_SWR_QUERY_KEY)
      : null;
    if (aliasesSnapshot && !aliasesSnapshot.isStale) {
      setApiKeyAliases(aliasesSnapshot.data);
      setApiKeyAliasesError(false);
      setApiKeyAliasesLoaded(true);
    } else {
      void loadApiKeyAliases();
    }
    void loadUsage();
  }, [
    apiBase,
    applySharedPricesSnapshot,
    availabilityChecking,
    isUnmigratedEmptySnapshot,
    loadApiKeyAliases,
    loadModelPricesFromStorage,
    loadUsage,
    modelPriceServiceBase,
    modelPricesScopeKey,
    paused,
    swrScopeKey,
  ]);

  const setModelPrices = useCallback(
    async (prices: Record<string, ModelPrice>) => {
      // The callback may be captured by a previous connection. Never bump the
      // current generation or write to the gateway for a scope that is gone.
      if (modelPricesScopeRef.current !== modelPricesScopeKey) return;
      const requestScope = modelPricesScopeKey;
      const requestSwrScopeKey = buildSwrScopeKey([requestScope]);
      if (Boolean(modelPriceServiceBase) && isPricesEntryInvalidated(requestSwrScopeKey)) {
        throw new Error('model_prices_baseline_stale');
      }
      const enqueuedWriteToken = captureSwrWriteToken(
        requestSwrScopeKey,
        MODEL_PRICES_SWR_QUERY_KEY
      );
      const previousTailEntry = scopePriceMutationTails.get(requestScope) ?? null;
      const waitedOnForeignMutation = Boolean(
        previousTailEntry && previousTailEntry.ownerId !== instanceIdRef.current
      );
      beginPriceMutation(requestScope);
      let release!: () => void;
      const currentTail = new Promise<void>((resolve) => {
        release = resolve;
      });
      const currentTailEntry: ScopePriceMutationTail = {
        ownerId: instanceIdRef.current,
        tail: currentTail,
      };
      scopePriceMutationTails.set(requestScope, currentTailEntry);
      let saveSucceeded = false;
      try {
        if (previousTailEntry) {
          await previousTailEntry.tail;
        }
        if (modelPricesScopeRef.current !== requestScope) return;
        // Reject a stale full-map replacement built before a foreign scope write
        // (e.g. a sync started by an unmounted route) settled and updated the baseline.
        if (
          (Boolean(modelPriceServiceBase) && isPricesEntryInvalidated(requestSwrScopeKey)) ||
          (waitedOnForeignMutation && !isSwrWriteTokenValid(enqueuedWriteToken))
        ) {
          throw new Error('model_prices_baseline_stale');
        }
        const requestId = modelPricesRequestIdRef.current + 1;
        modelPricesRequestIdRef.current = requestId;
        const hasServiceBase = Boolean(modelPriceServiceBase);
        const isCurrentRequest = () =>
          modelPricesRequestIdRef.current === requestId &&
          modelPricesScopeRef.current === requestScope;
        if (!hasServiceBase) {
          saveSucceeded = true;
          priceInvalidatedRef.current = false;
          modelPricesLoadedRef.current = true;
          setModelPricesLoaded(true);
          lastConfirmedPriceRequestIdRef.current = requestId;
          confirmedModelPricesRef.current = prices;
          modelPricesRef.current = prices;
          modelPricesRevisionRef.current = undefined;
          modelPricesBaselineVerifiedRef.current = true;
          setModelPricesState(prices);
          clearModelPrices();
          saveModelPriceFallback(requestScope, prices);
          setModelPricesLoading(false);
          const localSnapshot = makeModelPricesSwrSnapshot(prices, undefined, true);
          if (isSwrScopeActive(enqueuedWriteToken)) {
            invalidateScopedPriceCaches(requestSwrScopeKey);
            if (!availabilityChecking) {
              writeSwrSnapshot(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY, localSnapshot);
            }
          }
          recordAppliedSharedSnapshot(requestSwrScopeKey, localSnapshot);
          return;
        }
        if (modelPricesLoadedRef.current && !modelPricesBaselineVerifiedRef.current) {
          throw new Error('model_price_association_conflict');
        }
        const submittedRevision = modelPricesRevisionRef.current;
        if (isCurrentRequest()) {
          modelPricesRef.current = prices;
          setModelPricesState(prices);
        }
        try {
          const response = await saveModelPricesToApi(prices, submittedRevision);
          const savedPrices = response.prices ?? prices;
          const savedSnapshot = makeModelPricesSwrSnapshot(savedPrices, response.revision, true);
          saveSucceeded = true;
          clearModelPrices();
          clearModelPriceFallback(requestScope);
          if (isSwrScopeActive(enqueuedWriteToken)) {
            invalidateScopedPriceCaches(requestSwrScopeKey);
            writeSwrSnapshot(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY, savedSnapshot);
          } else {
            // Fence same-connection cached/in-flight reads without leaking old-epoch data.
            invalidateScopedPriceCaches(requestSwrScopeKey);
          }
          if (modelPricesScopeRef.current !== requestScope) return;
          if (requestId > lastConfirmedPriceRequestIdRef.current) {
            lastConfirmedPriceRequestIdRef.current = requestId;
            confirmedModelPricesRef.current = savedPrices;
            modelPricesRevisionRef.current = response.revision;
            modelPricesBaselineVerifiedRef.current = true;
          }
          if (!isCurrentRequest()) return;
          priceInvalidatedRef.current = false;
          modelPricesLoadedRef.current = true;
          setModelPricesLoaded(true);
          modelPricesRef.current = savedPrices;
          setModelPricesState(savedPrices);
          recordAppliedSharedSnapshot(requestSwrScopeKey, savedSnapshot);
        } catch (err) {
          if (isCurrentRequest()) {
            const baseline = confirmedModelPricesRef.current;
            modelPricesRef.current = baseline;
            setModelPricesState(baseline);
          }
          throw err;
        } finally {
          if (isCurrentRequest()) setModelPricesLoading(false);
        }
      } finally {
        release();
        if (scopePriceMutationTails.get(requestScope) === currentTailEntry) {
          scopePriceMutationTails.delete(requestScope);
        }
        endPriceMutation(requestScope, saveSucceeded);
        if (!saveSucceeded) {
          reconcileSharedPricesAfterFailedMutation(requestScope);
        }
      }
    },
    [
      availabilityChecking,
      beginPriceMutation,
      endPriceMutation,
      modelPriceServiceBase,
      modelPricesScopeKey,
      reconcileSharedPricesAfterFailedMutation,
      recordAppliedSharedSnapshot,
      saveModelPricesToApi,
    ]
  );

  const updateModelPriceAssociation = useCallback(
    async (model: string, price: ModelPrice, expectedPrice: ModelPrice) => {
      if (modelPricesScopeRef.current !== modelPricesScopeKey) return;
      const requestScope = modelPricesScopeKey;
      const requestSwrScopeKey = buildSwrScopeKey([requestScope]);
      const sessionToken = captureSwrWriteToken(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY);
      beginPriceMutation(requestScope);
      const previousTailEntry = scopePriceMutationTails.get(requestScope) ?? null;
      let release!: () => void;
      const currentTail = new Promise<void>((resolve) => {
        release = resolve;
      });
      const currentTailEntry: ScopePriceMutationTail = {
        ownerId: instanceIdRef.current,
        tail: currentTail,
      };
      scopePriceMutationTails.set(requestScope, currentTailEntry);
      let saveSucceeded = false;
      let requestId = 0;
      const isCurrentRequest = () =>
        requestId > 0 &&
        modelPricesRequestIdRef.current === requestId &&
        modelPricesScopeRef.current === requestScope;
      try {
        if (previousTailEntry) {
          await previousTailEntry.tail;
        }
        if (modelPricesScopeRef.current !== requestScope) return;
        requestId = modelPricesRequestIdRef.current + 1;
        modelPricesRequestIdRef.current = requestId;
        const response = await updateModelPriceAssociationToApi(model, price, expectedPrice);
        const savedPrices = response.prices ?? { ...confirmedModelPricesRef.current, [model]: price };
        const savedSnapshot = makeModelPricesSwrSnapshot(savedPrices, response.revision, true);
        saveSucceeded = true;
        clearModelPrices();
        clearModelPriceFallback(requestScope);
        if (isSwrScopeActive(sessionToken)) {
          invalidateScopedPriceCaches(requestSwrScopeKey);
          writeSwrSnapshot(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY, savedSnapshot);
        } else {
          invalidateScopedPriceCaches(requestSwrScopeKey);
        }
        if (modelPricesScopeRef.current !== requestScope) return;
        if (requestId > lastConfirmedPriceRequestIdRef.current) {
          lastConfirmedPriceRequestIdRef.current = requestId;
          confirmedModelPricesRef.current = savedPrices;
          modelPricesRevisionRef.current = response.revision;
          modelPricesBaselineVerifiedRef.current = true;
        }
        if (!isCurrentRequest()) return;
        priceInvalidatedRef.current = false;
        modelPricesLoadedRef.current = true;
        setModelPricesLoaded(true);
        modelPricesRef.current = savedPrices;
        setModelPricesState(savedPrices);
        recordAppliedSharedSnapshot(requestSwrScopeKey, savedSnapshot);
      } finally {
        release();
        if (scopePriceMutationTails.get(requestScope) === currentTailEntry) {
          scopePriceMutationTails.delete(requestScope);
        }
        endPriceMutation(requestScope, saveSucceeded);
        if (isCurrentRequest()) setModelPricesLoading(false);
        if (!saveSucceeded) {
          reconcileSharedPricesAfterFailedMutation(requestScope);
        }
      }
    },
    [
      beginPriceMutation,
      endPriceMutation,
      modelPricesScopeKey,
      reconcileSharedPricesAfterFailedMutation,
      recordAppliedSharedSnapshot,
      updateModelPriceAssociationToApi,
    ]
  );

  const syncModelPrices = useCallback(
    async (models?: string[], options?: ModelPriceSyncOptions) => {
      if (modelPricesScopeRef.current !== modelPricesScopeKey) return null;
      const requestScope = modelPricesScopeKey;
      const requestSwrScopeKey = buildSwrScopeKey([requestScope]);
      const sessionToken = captureSwrWriteToken(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY);
      beginPriceMutation(requestScope);
      const previousTailEntry = scopePriceMutationTails.get(requestScope) ?? null;
      let release!: () => void;
      const currentTail = new Promise<void>((resolve) => {
        release = resolve;
      });
      const currentTailEntry: ScopePriceMutationTail = {
        ownerId: instanceIdRef.current,
        tail: currentTail,
      };
      scopePriceMutationTails.set(requestScope, currentTailEntry);
      let syncSucceeded = false;
      let requestId = 0;
      const isCurrentRequest = () =>
        requestId > 0 &&
        modelPricesRequestIdRef.current === requestId &&
        modelPricesScopeRef.current === requestScope;
      try {
        if (previousTailEntry) {
          await previousTailEntry.tail;
        }
        if (modelPricesScopeRef.current !== requestScope) return null;
        requestId = modelPricesRequestIdRef.current + 1;
        modelPricesRequestIdRef.current = requestId;
        const response = await syncModelPricesFromApi(models, options);
        const syncedPrices = response.prices ?? {};
        const syncedSnapshot = makeModelPricesSwrSnapshot(syncedPrices, response.revision, true);
        syncSucceeded = true;
        clearModelPrices();
        clearModelPriceFallback(requestScope);
        // Publish successful server sync to the shared scope cache even if the
        // initiating route unmounted, unless the session/scope cache was reset.
        if (isSwrScopeActive(sessionToken)) {
          invalidateScopedPriceCaches(requestSwrScopeKey);
          writeSwrSnapshot(requestSwrScopeKey, MODEL_PRICES_SWR_QUERY_KEY, syncedSnapshot);
        } else {
          // Fence same-connection cached/in-flight reads without leaking old-epoch data.
          invalidateScopedPriceCaches(requestSwrScopeKey);
        }
        // A superseded sync must not hand its candidates to the caller: they
        // belong to the previous scope and would be saved to the current one.
        if (!isCurrentRequest()) return null;
        priceInvalidatedRef.current = false;
        modelPricesLoadedRef.current = true;
        setModelPricesLoaded(true);
        lastConfirmedPriceRequestIdRef.current = requestId;
        confirmedModelPricesRef.current = syncedPrices;
        modelPricesRef.current = syncedPrices;
        modelPricesRevisionRef.current = response.revision;
        modelPricesBaselineVerifiedRef.current = true;
        setModelPricesState(syncedPrices);
        recordAppliedSharedSnapshot(requestSwrScopeKey, syncedSnapshot);
        return response;
      } finally {
        release();
        if (scopePriceMutationTails.get(requestScope) === currentTailEntry) {
          scopePriceMutationTails.delete(requestScope);
        }
        endPriceMutation(requestScope, syncSucceeded);
        if (isCurrentRequest()) setModelPricesLoading(false);
        if (!syncSucceeded) {
          reconcileSharedPricesAfterFailedMutation(requestScope);
        }
      }
    },
    [
      beginPriceMutation,
      endPriceMutation,
      modelPricesScopeKey,
      reconcileSharedPricesAfterFailedMutation,
      recordAppliedSharedSnapshot,
      syncModelPricesFromApi,
    ]
  );

  return {
    usage,
    loading,
    error,
    lastRefreshedAt,
    modelPrices,
    modelPricesLoaded,
    modelPricesLoading: modelPricesLoading || remoteScopeMutationPending,
    modelPricesScopeKey,
    reloadModelPrices,
    apiKeyAliases,
    apiKeyAliasesLoaded,
    apiKeyAliasesError,
    usageServiceAvailable: managerServiceAvailable || usageServiceAvailable,
    setModelPrices,
    updateModelPriceAssociation,
    loadApiKeyAliases,
    syncModelPrices,
    exportUsage: exportUsageFromApi,
    importUsage: importUsageToApi,
    cancelUsageImport: cancelUsageImportOnApi,
    loadUsage,
  };
}
