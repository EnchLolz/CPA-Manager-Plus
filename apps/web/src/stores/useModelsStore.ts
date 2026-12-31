/**
 * 模型列表状态管理（带缓存）
 */

import { create } from 'zustand';
import { apiKeysApi } from '@/services/api/apiKeys';
import { modelsApi } from '@/services/api/models';
import { CACHE_EXPIRY_MS } from '@/utils/constants';
import { normalizeApiBase } from '@/utils/connection';
import type { AuthSessionMode, ConnectionStatus } from '@/types';
import type { ModelInfo } from '@/utils/models';
import { useAuthStore } from './useAuthStore';
import { useConfigStore } from './useConfigStore';

export interface ModelsCache {
  data: ModelInfo[];
  timestamp: number;
  apiBase: string;
  apiKey: string;
  managementKey: string;
  stale?: boolean;
}

export interface ModelsFailureSnapshot {
  error: unknown;
  hadCache: boolean;
  sessionMode: AuthSessionMode | '';
}

export type ModelRefreshOutcome =
  | { status: 'ok'; models: ModelInfo[] }
  | { status: 'skipped' }
  | { status: 'aborted' }
  | { status: 'failed'; error: unknown };

export type ModelSyncNotificationOutcome =
  | { kind: 'readback'; outcome: ModelRefreshOutcome }
  | { kind: 'post_error'; error: unknown };

interface ModelsState {
  models: ModelInfo[];
  loading: boolean;
  error: string | null;
  cache: ModelsCache | null;
  syncing: boolean;
  forcePending: boolean;
  lastFailure: ModelsFailureSnapshot | null;
  pendingSyncOpen: boolean;
  sessionEpoch: number;

  fetchModels: (
    apiBase: string,
    apiKey?: string,
    forceRefresh?: boolean,
    managementKey?: string
  ) => Promise<ModelInfo[]>;
  clearCache: () => void;
  isCacheValid: (apiBase: string, apiKey?: string, managementKey?: string) => boolean;

  setSessionRouteActive: (active: boolean, credential?: string) => void;
  notifyRuntimeConsumerMounted: (mounted: boolean) => void;
  getSessionAutoState: (credential?: string) => {
    scope: string | null;
    epoch: number;
    initialReadStarted: boolean;
    autoKeys: string | null;
  };
  consumePendingSyncOpen: () => boolean;
  readSessionModels: (options?: {
    credential?: string;
    keysHint?: string;
  }) => Promise<ModelRefreshOutcome>;
  requestSessionModelRefresh: (options?: {
    credential?: string;
  }) => Promise<ModelRefreshOutcome>;
  syncUpstreamModels: (options?: {
    credential?: string;
    onNotify?: (result: ModelSyncNotificationOutcome) => void;
  }) => Promise<void>;
}

type AuthSnapshot = {
  connectionStatus: ConnectionStatus;
  isAuthenticated: boolean;
  apiBase: string;
  sessionMode: AuthSessionMode | '';
  managementKey: string;
};

type ModelsReadScope = Pick<ModelsCache, 'apiBase' | 'apiKey' | 'managementKey'>;
type ReadResult = Extract<ModelRefreshOutcome, { status: 'ok' | 'failed' }>;
type PreparedRead =
  | { status: 'skipped' }
  | { status: 'lookup_failed'; error: unknown; managementKey?: string }
  | { status: 'cached'; cache: ModelsCache }
  | { status: 'read'; scope: ModelsReadScope; result: ReadResult };

type SessionForceIntent = {
  promise: Promise<ModelRefreshOutcome>;
  readScope?: ModelsReadScope;
  hasDirectWaiter: boolean;
  run: () => void;
  cancelIfUnsent: () => void;
  complete: (outcome: ModelRefreshOutcome) => void;
};

type ActiveModelSession = {
  epoch: number;
  scope: string;
  apiBase: string;
  sessionMode: AuthSessionMode | '';
  managementKey: string;
  credential: string | undefined;
  authSnapshot: AuthSnapshot;
  routeActive: boolean;
  initialReadStarted: boolean;
  modelReadDispatched: boolean;
  autoKeys: string | null;
  syncPhase: 'post' | 'readback' | null;
  force: SessionForceIntent | null;
};

export const normalizeModelKeys = (keys: unknown): string[] =>
  Array.isArray(keys) ? keys.map((key) => String(key ?? '').trim()).filter(Boolean) : [];

const isModelBridge = (apiBase: string) => /\/api\/v2\/cpamp$/i.test(normalizeApiBase(apiBase));

const getReadScope = (apiBase: string, apiKey?: string, managementKey?: string): ModelsReadScope => {
  const admin = managementKey?.trim() || '';
  // modelsApi sends the explicit admin Authorization on the bridge, not the CPA client key.
  return {
    apiBase,
    managementKey: admin,
    apiKey: admin && isModelBridge(apiBase) ? '' : apiKey?.trim() || '',
  };
};

const matchesReadScope = (expected: ModelsReadScope, actual?: ModelsReadScope | null): boolean =>
  actual?.apiBase === expected.apiBase &&
  (actual.apiKey || '') === expected.apiKey &&
  (actual.managementKey || '') === expected.managementKey;

const getModelKeyHint = () => JSON.stringify(normalizeModelKeys(useConfigStore.getState().config?.apiKeys));
const isUsableKey = (key: string) => Boolean(key) && !key.includes('…') && !key.includes('***');

const getModelManagementKey = (session: ActiveModelSession) =>
  session.sessionMode === 'manager_embedded' && isModelBridge(session.apiBase)
    ? (session.managementKey || session.credential)?.trim()
    : undefined;

async function fetchRead(scope: ModelsReadScope, apiKey = scope.apiKey): Promise<ReadResult> {
  try {
    const headers: Record<string, string> = scope.managementKey
      ? { Authorization: `Bearer ${scope.managementKey}` }
      : {};
    const models = await modelsApi.fetchModels(scope.apiBase, apiKey || undefined, headers);
    return { status: 'ok', models };
  } catch (error: unknown) {
    return { status: 'failed', error };
  }
}

function readValue(result: ModelRefreshOutcome): ModelInfo[] {
  if (result.status === 'failed') throw result.error;
  return result.status === 'ok' ? result.models : [];
}

let requestGeneration = 0;
let sessionEpochCounter = 0;
let activeSession: ActiveModelSession | null = null;
let authSubscribed = false;
let lastObservedAuth: AuthSnapshot | null = null;
let mountedRuntimeConsumers = 0;

const readAuthSnapshot = (): AuthSnapshot | null => {
  if (typeof useAuthStore?.getState !== 'function') return null;
  const state = useAuthStore.getState();
  if (!state) return null;
  return {
    connectionStatus: state.connectionStatus,
    isAuthenticated: Boolean(state.isAuthenticated),
    apiBase: state.apiBase || '',
    sessionMode: state.sessionMode || '',
    managementKey: state.managementKey || '',
  };
};

const authSnapshotsEqual = (a: AuthSnapshot, b: AuthSnapshot): boolean =>
  a.connectionStatus === b.connectionStatus &&
  a.isAuthenticated === b.isAuthenticated &&
  a.apiBase === b.apiBase &&
  a.sessionMode === b.sessionMode &&
  a.managementKey === b.managementKey;

const computeSessionScope = (auth: AuthSnapshot | null, credential?: string): string | null =>
  auth && auth.connectionStatus === 'connected' && auth.apiBase
    ? JSON.stringify([
        auth.apiBase,
        auth.sessionMode,
        auth.managementKey,
        credential || auth.managementKey,
        auth.isAuthenticated,
      ])
    : null;

export const useModelsStore = create<ModelsState>((set, get) => {
  const invalidateActiveSession = (clearStoreData: boolean) => {
    sessionEpochCounter += 1;
    const nextEpoch = sessionEpochCounter;
    const previous = activeSession;
    activeSession = null;
    previous?.force?.complete({ status: 'aborted' });
    requestGeneration += 1;
    if (clearStoreData || previous) {
      set({
        cache: null,
        models: [],
        loading: false,
        error: null,
        syncing: false,
        forcePending: false,
        lastFailure: null,
        pendingSyncOpen: false,
        sessionEpoch: nextEpoch,
      });
    } else {
      set({ sessionEpoch: nextEpoch });
    }
  };

  const ensureAuthSubscription = () => {
    if (authSubscribed || typeof useAuthStore?.subscribe !== 'function') return;
    authSubscribed = true;
    lastObservedAuth = readAuthSnapshot();
    useAuthStore.subscribe(() => {
      const next = readAuthSnapshot();
      const prev = lastObservedAuth;
      lastObservedAuth = next;
      if (prev && next && authSnapshotsEqual(prev, next)) {
        return;
      }
      const wasConnected = Boolean(prev && prev.connectionStatus === 'connected' && prev.apiBase);
      const currentCache = get().cache;
      const mismatchedPreseed = Boolean(
        currentCache && (!next || next.connectionStatus !== 'connected' || currentCache.apiBase !== next.apiBase)
      );
      invalidateActiveSession(wasConnected || mismatchedPreseed);
    });
  };

  const ensureActiveSession = (credential?: string): ActiveModelSession | null => {
    ensureAuthSubscription();
    const auth = readAuthSnapshot();
    lastObservedAuth = auth;
    const effectiveCredential = credential || activeSession?.credential || undefined;
    const resolvedCredential = credential !== undefined ? credential || undefined : effectiveCredential;
    const scope = computeSessionScope(auth, resolvedCredential);
    if (!auth || !scope) {
      if (activeSession) {
        invalidateActiveSession(true);
      }
      return null;
    }
    if (activeSession) {
      if (activeSession.scope === scope && authSnapshotsEqual(activeSession.authSnapshot, auth)) {
        if (credential !== undefined) {
          activeSession.credential = credential || undefined;
        }
        return activeSession;
      }
      invalidateActiveSession(true);
    }
    const nextEpoch = ++sessionEpochCounter;
    const currentCache = get().cache;
    const clearMismatchedCache = Boolean(currentCache && currentCache.apiBase !== auth.apiBase);
    activeSession = {
      epoch: nextEpoch,
      scope,
      apiBase: auth.apiBase,
      sessionMode: auth.sessionMode,
      managementKey: auth.managementKey,
      credential: resolvedCredential,
      authSnapshot: auth,
      routeActive: mountedRuntimeConsumers > 0,
      initialReadStarted: false,
      modelReadDispatched: false,
      autoKeys: null,
      syncPhase: null,
      force: null,
    };
    if (clearMismatchedCache) {
      requestGeneration += 1;
      set({
        cache: null,
        models: [],
        loading: false,
        error: null,
        lastFailure: null,
        sessionEpoch: nextEpoch,
      });
    } else if (get().sessionEpoch !== nextEpoch) {
      set({ sessionEpoch: nextEpoch });
    }
    return activeSession;
  };

  const validCache = (scope: ModelsReadScope): ModelsCache | null => {
    const { cache } = get();
    if (!cache || cache.stale || !matchesReadScope(scope, cache)) return null;
    return Date.now() - cache.timestamp < CACHE_EXPIRY_MS ? cache : null;
  };

  const startRead = (scope: ModelsReadScope) => {
    set({
      loading: true,
      error: null,
      lastFailure: null,
      ...(matchesReadScope(scope, get().cache) ? {} : { models: [], cache: null }),
    });
  };

  const publishRead = (scope: ModelsReadScope, result: ReadResult, session?: ActiveModelSession) => {
    if (result.status === 'ok') {
      set({
        models: result.models,
        loading: false,
        error: null,
        lastFailure: null,
        cache: { ...scope, data: result.models, timestamp: Date.now(), stale: false },
      });
    } else {
      const { error } = result;
      const { cache } = get();
      set({
        error: error instanceof Error
          ? error.message
          : typeof error === 'string' ? error : 'Failed to fetch models',
        loading: false,
        ...(session ? {
          cache: cache ? { ...cache, stale: true } : null,
          lastFailure: { error, hadCache: Boolean(cache), sessionMode: session.sessionMode },
        } : {}),
      });
    }
  };

  const publishCacheHit = (cache: ModelsCache) => {
    set({ models: cache.data, error: null, lastFailure: null, loading: false });
  };

  const settleSessionRead = (session: ActiveModelSession, read: PreparedRead): ModelRefreshOutcome => {
    if (read.status === 'read') {
      publishRead(read.scope, read.result, session);
      return read.result;
    }
    if (read.status === 'lookup_failed') {
      const { error, managementKey } = read;
      const { cache } = get();
      const retainedCache =
        cache &&
        cache.apiBase === session.apiBase &&
        (cache.managementKey || '') === (managementKey || '')
          ? cache
          : null;
      set({
        ...(retainedCache
          ? { models: retainedCache.data, cache: { ...retainedCache, stale: true } }
          : { models: [], cache: null }),
        error:
          error instanceof Error
            ? error.message
            : typeof error === 'string'
              ? error
              : 'Failed to fetch models',
        loading: false,
        lastFailure: {
          error,
          hadCache: Boolean(retainedCache),
          sessionMode: session.sessionMode,
        },
      });
      return { status: 'failed', error };
    }
    if (read.status === 'cached') {
      publishCacheHit(read.cache);
      return { status: 'ok', models: read.cache.data };
    }
    set({ models: [], cache: null, error: null, lastFailure: null, loading: false });
    return read;
  };

  const readSession = async (
    session: ActiveModelSession,
    generation: number,
    forceRefresh: boolean,
    onDispatch?: (scope: ModelsReadScope) => void
  ): Promise<PreparedRead | undefined> => {
    const managementKey = getModelManagementKey(session);
    let firstKey = normalizeModelKeys(useConfigStore.getState().config?.apiKeys).find(isUsableKey);
    let lookupError: unknown;
    let lookupFailed = false;
    if (!firstKey && !managementKey) {
      try {
        const list = await apiKeysApi.list();
        if (Array.isArray(list)) {
          firstKey = list.map((item) => {
            if (typeof item === 'string') return item.trim();
            if (item && typeof item === 'object' && 'api-key' in item) {
              return String(item['api-key'] ?? '').trim();
            }
            return '';
          }).find(isUsableKey);
        }
      } catch (error: unknown) {
        lookupFailed = true;
        lookupError = error;
      }
    }
    // The generation was reserved before resolving credentials. A superseded
    // lookup cannot clear the snapshot, claim loading, or issue a GET.
    if (generation !== requestGeneration) return undefined;
    if (!firstKey && !managementKey) {
      return lookupFailed
        ? { status: 'lookup_failed', error: lookupError, managementKey }
        : { status: 'skipped' };
    }

    const scope = getReadScope(session.apiBase, firstKey, managementKey);
    const cache = !forceRefresh && validCache(scope);
    if (cache) {
      session.modelReadDispatched = true;
      return { status: 'cached', cache };
    }

    session.modelReadDispatched = true;
    onDispatch?.(scope);
    startRead(scope);
    return { status: 'read', scope, result: await fetchRead(scope, firstKey) };
  };

  const startForce = (session: ActiveModelSession, waitForPost = false): SessionForceIntent => {
    if (session.force) return session.force;

    requestGeneration += 1;
    // Promise.withResolvers is not in the web target's ES2020 lib.
    let resolveIntent!: (outcome: ModelRefreshOutcome) => void;
    const promise = new Promise<ModelRefreshOutcome>((resolve) => {
      resolveIntent = resolve;
    });
    type Attempt = { keys: string; generation: number; read?: PreparedRead };
    let attempt: Attempt | undefined;
    const created: SessionForceIntent = {
      promise,
      hasDirectWaiter: false,
      cancelIfUnsent: () => {
        if (
          !mountedRuntimeConsumers &&
          !created.hasDirectWaiter &&
          !created.readScope &&
          !session.syncPhase
        ) {
          created.complete({ status: 'aborted' });
        }
      },
      complete: (outcome) => {
        if (session.force !== created) return;
        unsubscribe();
        session.force = null;
        if (session === activeSession) {
          if (outcome.status === 'aborted') requestGeneration += 1;
          set({ loading: false, forcePending: false });
        }
        resolveIntent(outcome);
      },
      run: () => {
        if (session !== activeSession || session.force !== created) return;
        if (useConfigStore.getState().loading) {
          // A pending key lookup has no request to reuse across a config refresh.
          if (attempt && !created.readScope) {
            attempt = undefined;
            requestGeneration += 1;
          }
          return;
        }
        // A cold POST reserves the first read. A refresh superseded by POST
        // waits for its result, while a new warm header refresh can still run.
        if (
          session.syncPhase === 'post' &&
          (waitForPost ||
            !mountedRuntimeConsumers ||
            !session.modelReadDispatched ||
            (attempt && attempt.generation !== requestGeneration))
        ) return;
        const keys = getModelKeyHint();
        if (attempt?.keys === keys && attempt.generation === requestGeneration) {
          if (attempt.read) {
            if (session.routeActive) session.autoKeys = keys;
            created.complete(settleSessionRead(session, attempt.read));
          }
          return;
        }

        const next: Attempt = { keys, generation: ++requestGeneration };
        attempt = next;
        created.readScope = undefined;
        session.initialReadStarted = true;
        void readSession(session, next.generation, true, (scope) => {
          created.readScope = scope;
        }).then((read) => {
          if (attempt !== next || next.generation !== requestGeneration) return;
          next.read = read;
          created.run();
        });
      },
    };
    const unsubscribe = useConfigStore.subscribe(created.run);
    session.force = created;
    set({ forcePending: true, loading: false });
    return created;
  };

  return {
    models: [],
    loading: false,
    error: null,
    cache: null,
    syncing: false,
    forcePending: false,
    lastFailure: null,
    pendingSyncOpen: false,
    sessionEpoch: 0,

    fetchModels: async (apiBase, apiKey, forceRefresh = false, managementKey) => {
      ensureAuthSubscription();
      const scope = getReadScope(apiBase, apiKey, managementKey);
      const cache = !forceRefresh && validCache(scope);
      const session = activeSession;
      if (session?.syncPhase || session?.force) {
        const inFlightScope = session.force?.readScope;
        const sessionAdmin = getModelManagementKey(session);
        const sameTarget = session.apiBase === apiBase && scope.managementKey === (sessionAdmin || '');
        const canJoin = inFlightScope && !useConfigStore.getState().loading
          ? matchesReadScope(scope, inFlightScope)
          : sameTarget;
        if (cache && !(canJoin && inFlightScope)) return cache.data;
        if (canJoin) {
          const intent = startForce(session, true);
          intent.hasDirectWaiter = true;
          intent.run();
          const outcome = await intent.promise;
          if (session !== activeSession) return [];
          if (intent.readScope ? !matchesReadScope(scope, intent.readScope) : outcome.status !== 'failed') {
            return [];
          }
          return readValue(outcome);
        }
        // An independent request must not take publication ownership from the session.
        const result = await fetchRead(scope, apiKey?.trim());
        return session === activeSession ? readValue(result) : [];
      }

      const matchesSession = Boolean(
        session &&
          session.apiBase === apiBase &&
          scope.managementKey === (getModelManagementKey(session) || '')
      );
      const generation = ++requestGeneration;
      if (cache) {
        if (matchesSession && session) session.modelReadDispatched = true;
        publishCacheHit(cache);
        return cache.data;
      }
      if (matchesSession && session) session.modelReadDispatched = true;
      startRead(scope);
      const result = await fetchRead(scope, apiKey?.trim());
      if (generation !== requestGeneration) return [];
      publishRead(scope, result);
      return readValue(result);
    },

    clearCache: () => {
      invalidateActiveSession(true);
    },

    isCacheValid: (apiBase, apiKey, managementKey) =>
      validCache(getReadScope(apiBase, apiKey, managementKey)) !== null,

    setSessionRouteActive: (active, credential) => {
      const session = ensureActiveSession(credential);
      if (!session) return;
      session.routeActive = active;
      if (!active) session.autoKeys = null;
    },

    notifyRuntimeConsumerMounted: (mounted) => {
      if (mounted) {
        mountedRuntimeConsumers += 1;
        return;
      }
      mountedRuntimeConsumers = Math.max(0, mountedRuntimeConsumers - 1);
      if (mountedRuntimeConsumers > 0) return;
      void Promise.resolve().then(() => {
        if (mountedRuntimeConsumers > 0 || !activeSession) return;
        activeSession.routeActive = false;
        activeSession.autoKeys = null;
        activeSession.force?.cancelIfUnsent();
      });
    },

    getSessionAutoState: (credential) => {
      const session = ensureActiveSession(credential);
      if (!session) {
        return {
          scope: null,
          epoch: get().sessionEpoch,
          initialReadStarted: false,
          autoKeys: null,
        };
      }
      return {
        scope: session.scope,
        epoch: session.epoch,
        initialReadStarted: session.initialReadStarted,
        autoKeys: session.autoKeys,
      };
    },

    consumePendingSyncOpen: () => {
      if (!get().pendingSyncOpen) return false;
      set({ pendingSyncOpen: false });
      return true;
    },

    readSessionModels: async (options) => {
      const session = ensureActiveSession(options?.credential);
      if (!session) return { status: 'aborted' };
      if (session.force || session.syncPhase) return { status: 'aborted' };
      const generation = ++requestGeneration;
      session.initialReadStarted = true;
      if (session.routeActive) session.autoKeys = options?.keysHint ?? getModelKeyHint();
      const read = await readSession(session, generation, false);
      return read && generation === requestGeneration
        ? settleSessionRead(session, read)
        : { status: 'aborted' };
    },

    requestSessionModelRefresh: (options) => {
      const session = ensureActiveSession(options?.credential);
      if (!session) return Promise.resolve({ status: 'aborted' });
      const intent = startForce(session);
      intent.run();
      return intent.promise;
    },

    syncUpstreamModels: async (options) => {
      const credential = options?.credential;
      const session = ensureActiveSession(credential);
      const managerCredential = credential || session?.managementKey || '';
      if (!session || !managerCredential || session.syncPhase) return;
      session.syncPhase = 'post';
      session.autoKeys = null;
      requestGeneration += 1;
      set({ syncing: true, loading: false });
      try {
        await modelsApi.refreshUpstreamModels(session.apiBase, managerCredential);
        if (session !== activeSession) return;
        session.syncPhase = 'readback';
        requestGeneration += 1;
        const { cache } = get();
        if (cache) set({ cache: { ...cache, stale: true } });
        const intent = startForce(session);
        intent.run();
        const outcome = await intent.promise;
        if (session !== activeSession || outcome.status === 'aborted' ||
          (outcome.status === 'ok' && get().cache?.data !== outcome.models)) return;
        set({ pendingSyncOpen: true });
        options?.onNotify?.({ kind: 'readback', outcome });
      } catch (error: unknown) {
        if (session !== activeSession) return;
        options?.onNotify?.({ kind: 'post_error', error });
      } finally {
        if (session === activeSession) {
          session.syncPhase = null;
          session.force?.cancelIfUnsent();
          session.force?.run();
          set({ syncing: false });
        }
      }
    },
  };
});
