import type { TFunction } from 'i18next';
import { pluginsApi, type AuthFilesApiRequestScope } from '@/services/api';
import type { AuthFileItem, GenericQuotaState } from '@/types';
import {
  mergeGenericQuotaObservation,
  normalizeAuthIndex,
  normalizeRetainedGenericQuotaGroups,
  normalizeRetainedGenericQuotaSummary,
  parseGenericQuotaResponse,
  type GenericQuotaPayloadData,
} from '@/utils/quota';
import {
  areGenericQuotaBindingsEqual,
  doesGenericQuotaStateMatchBinding,
  getScopedGenericQuotaState,
  resolveGenericQuotaBinding,
  resolveGenericQuotaPluginInstanceRevision,
  type GenericQuotaSourceBinding,
} from '@/utils/quota/credentialScope';
import {
  buildQuotaFailureState,
  getScopedQuotaState,
  type QuotaConfig,
  type QuotaFetchContext,
} from './quotaConfigs';
import {
  captureQuotaCacheGeneration,
  commitIfQuotaCacheCurrent,
  isQuotaCacheGenerationCurrent,
} from '@/stores/useQuotaStore';

export type QuotaUpdater<T> = T | ((previous: T) => T);
export type QuotaSetter<T> = (updater: QuotaUpdater<Record<string, T>>) => void;

const quotaRefreshGenerations = new Map<string, number>();

export const invalidateGenericQuotaRefresh = (storeKey: string): void => {
  const requestKey = `generic:${storeKey}`;
  quotaRefreshGenerations.set(requestKey, (quotaRefreshGenerations.get(requestKey) ?? 0) + 1);
};

export type QuotaRefreshResult<TState, TData> =
  | {
      status: 'success';
      data: TData;
      state: TState;
    }
  | {
      status: 'error';
      data: null;
      state: TState;
      error: string;
      errorStatus?: number;
    };

export const refreshQuotaWithConfig = async <TState, TData>({
  config,
  file,
  setQuota,
  t,
  isCurrent,
  requestScope,
  currentState,
}: {
  config: QuotaConfig<TState, TData>;
  file: AuthFileItem;
  setQuota: QuotaSetter<TState>;
  t: TFunction;
  isCurrent: () => boolean;
  requestScope?: AuthFilesApiRequestScope;
  currentState?: TState;
}): Promise<QuotaRefreshResult<TState, TData> | null> => {
  const storeKey = config.getStoreKey?.(file) ?? file.name;
  const requestKey = `${config.type}:${storeKey}`;
  const cacheGeneration = captureQuotaCacheGeneration();
  if (!isCurrent()) return null;
  const generation = (quotaRefreshGenerations.get(requestKey) ?? 0) + 1;
  quotaRefreshGenerations.set(requestKey, generation);
  const isSharedGenerationCurrent = () => quotaRefreshGenerations.get(requestKey) === generation;
  const isRefreshCurrent = () =>
    isCurrent() &&
    isSharedGenerationCurrent() &&
    isQuotaCacheGenerationCurrent(cacheGeneration);
  const commitIfRefreshCurrent = (commit: () => void) =>
    isRefreshCurrent() &&
    commitIfQuotaCacheCurrent(cacheGeneration, commit);

  // A cached quota remains the active evidence while it is being refreshed.
  // Fresh credentials still get the config-owned loading state, while an
  // existing credential keeps its previous data visible until success/failure.
  if (!currentState) {
    const loadingCommitted = commitIfRefreshCurrent(() => {
      setQuota((previous) => ({
        ...previous,
        [storeKey]: config.buildLoadingState(file),
      }));
    });
    if (!loadingCommitted) return null;
  }

  try {
    const context: QuotaFetchContext = {
      isCurrent: isRefreshCurrent,
    };
    const data = await config.fetchQuota(file, t, requestScope);
    if (!isRefreshCurrent()) return null;
    let state = config.buildSuccessState(data, file, currentState);
    const committed = commitIfRefreshCurrent(() => {
      setQuota((previous) => {
        const previousState = getScopedQuotaState(config, previous, file) ?? currentState;
        state = config.buildSuccessState(data, file, previousState);
        return {
          ...previous,
          [storeKey]: state,
        };
      });
    });
    if (!committed) return null;
    if (config.enrichState && isRefreshCurrent()) {
      const publishedState = state;
      // Publish quota immediately; optional subscription metadata must not delay it.
      void config
        .enrichState(file, publishedState, requestScope, context)
        .then((enrichedState) => {
          if (enrichedState === publishedState) return;
          commitIfRefreshCurrent(() => {
            setQuota((previous) => {
              if (previous[storeKey] !== publishedState) return previous;
              return { ...previous, [storeKey]: enrichedState };
            });
          });
        })
        .catch(() => {
          // Keep the successful snapshot on optional metadata failures.
        });
    }
    return { status: 'success', data, state };
  } catch (error: unknown) {
    if (!isRefreshCurrent()) return null;
    const message = error instanceof Error ? error.message : t('common.unknown_error');
    const rawStatus =
      typeof error === 'object' && error !== null && 'status' in error
        ? Number((error as { status?: unknown }).status)
        : undefined;
    const errorStatus = Number.isFinite(rawStatus) ? rawStatus : undefined;
    let state: TState | undefined;
    const committed = commitIfRefreshCurrent(() => {
      setQuota((previous) => {
        const previousState = getScopedQuotaState(config, previous, file) ?? currentState;
        state = buildQuotaFailureState(
          config,
          message,
          errorStatus,
          file,
          previousState,
          undefined,
          error
        );
        const retryAtMs = (error as { retryAtMs?: unknown } | null)?.retryAtMs;
        if (typeof retryAtMs === 'number' && Number.isFinite(retryAtMs)) {
          state = { ...state, retryAtMs };
        }
        return {
          ...previous,
          [storeKey]: state,
        };
      });
    });
    return committed && state
      ? { status: 'error', data: null, state, error: message, errorStatus }
      : null;
  }
};

export const refreshGenericPluginQuota = async ({
  file,
  pluginId,
  provider,
  setQuota,
  t,
  isCurrent,
  requestScope,
  currentState,
  resolveCurrentBinding,
}: {
  file: AuthFileItem;
  pluginId: string;
  provider: string;
  setQuota: QuotaSetter<GenericQuotaState>;
  t: TFunction;
  isCurrent: () => boolean;
  requestScope?: AuthFilesApiRequestScope;
  currentState?: GenericQuotaState;
  resolveCurrentBinding?: () => GenericQuotaSourceBinding | null;
}): Promise<QuotaRefreshResult<GenericQuotaState, GenericQuotaPayloadData> | null> => {
  const capturedBinding = resolveGenericQuotaBinding(file);
  const trimmedPluginId = pluginId.trim();
  if (!capturedBinding || !trimmedPluginId || capturedBinding.pluginId !== trimmedPluginId) {
    return null;
  }

  const storeKey = capturedBinding.authFileKey;
  const requestKey = `generic:${storeKey}`;
  const cacheGeneration = captureQuotaCacheGeneration();
  const isBindingCurrent = (): boolean => {
    if (resolveCurrentBinding) {
      if (!areGenericQuotaBindingsEqual(capturedBinding, resolveCurrentBinding())) {
        return false;
      }
    }
    const liveRevision = resolveGenericQuotaPluginInstanceRevision(capturedBinding.pluginId);
    if ((liveRevision ?? '') !== (capturedBinding.pluginInstanceRevision ?? '')) {
      return false;
    }
    return true;
  };
  if (!isCurrent() || !isBindingCurrent()) return null;

  const generation = (quotaRefreshGenerations.get(requestKey) ?? 0) + 1;
  quotaRefreshGenerations.set(requestKey, generation);
  const isSharedGenerationCurrent = () => quotaRefreshGenerations.get(requestKey) === generation;
  const isRefreshCurrent = () =>
    isCurrent() &&
    isSharedGenerationCurrent() &&
    isQuotaCacheGenerationCurrent(cacheGeneration) &&
    isBindingCurrent();
  const commitIfRefreshCurrent = (commit: () => void) =>
    isRefreshCurrent() && commitIfQuotaCacheCurrent(cacheGeneration, commit);

  const matchedCurrentState = doesGenericQuotaStateMatchBinding(currentState, capturedBinding)
    ? currentState
    : undefined;

  const commitFailure = (
    message: string,
    errorStatus?: number
  ): QuotaRefreshResult<GenericQuotaState, GenericQuotaPayloadData> | null => {
    const failedAtMs = Math.trunc(Date.now());
    let state: GenericQuotaState | undefined;
    const committed = commitIfRefreshCurrent(() => {
      setQuota((previous) => {
        const previousState =
          getScopedGenericQuotaState(previous, file, { expectedBinding: capturedBinding }) ??
          matchedCurrentState;
        state = {
          ...(previousState
            ? {
                subscription: previousState.subscription ?? null,
                ...(previousState.subscriptionObservedAtMs !== undefined
                  ? { subscriptionObservedAtMs: previousState.subscriptionObservedAtMs }
                  : {}),
                summary: normalizeRetainedGenericQuotaSummary(
                  previousState.summary,
                  previousState.fetchedAtMs
                ),
                groups: normalizeRetainedGenericQuotaGroups(
                  previousState.groups,
                  previousState.fetchedAtMs,
                  previousState.serverTimeOffsetMs
                ),
                serverTimeOffsetMs: previousState.serverTimeOffsetMs ?? null,
                ...(previousState.fetchedAtMs !== undefined
                  ? { fetchedAtMs: previousState.fetchedAtMs }
                  : {}),
                ...(previousState.lastObservationAtMs !== undefined
                  ? { lastObservationAtMs: previousState.lastObservationAtMs }
                  : {}),
              }
            : {
                subscription: null,
                summary: [],
                groups: [],
                serverTimeOffsetMs: null,
              }),
          authFileKey: capturedBinding.authFileKey,
          authFileName: capturedBinding.authFileName,
          authIndex: capturedBinding.authIndex,
          authFileIdentityVerified: capturedBinding.authFileIdentityVerified,
          status: 'error',
          pluginId: capturedBinding.pluginId,
          provider: capturedBinding.provider,
          credentialProvider: capturedBinding.credentialProvider,
          ...(capturedBinding.pluginInstanceRevision
            ? { pluginInstanceRevision: capturedBinding.pluginInstanceRevision }
            : {}),
          quotaInventoryObserved: false,
          latestPersistableObservationAtMs: null,
          latestPersistableWindowKeys: [],
          error: message,
          errorStatus,
          failedAtMs,
        };
        return {
          ...previous,
          [storeKey]: state,
        };
      });
    });
    return committed && state
      ? { status: 'error', data: null, state, error: message, errorStatus }
      : null;
  };

  const authIndex = normalizeAuthIndex(file['auth_index'] ?? file.authIndex);
  if (!authIndex) {
    return commitFailure(t('accounts.quota_missing_auth_index'));
  }

  if (!matchedCurrentState) {
    const loadingCommitted = commitIfRefreshCurrent(() => {
      setQuota((previous) => ({
        ...previous,
        [storeKey]: {
          authFileKey: capturedBinding.authFileKey,
          authFileName: capturedBinding.authFileName,
          authIndex: capturedBinding.authIndex,
          authFileIdentityVerified: capturedBinding.authFileIdentityVerified,
          status: 'loading',
          pluginId: capturedBinding.pluginId,
          provider: capturedBinding.provider,
          credentialProvider: capturedBinding.credentialProvider,
          ...(capturedBinding.pluginInstanceRevision
            ? { pluginInstanceRevision: capturedBinding.pluginInstanceRevision }
            : {}),
          summary: [],
          groups: [],
          quotaInventoryObserved: false,
          latestPersistableObservationAtMs: null,
          latestPersistableWindowKeys: [],
        },
      }));
    });
    if (!loadingCommitted) return null;
  }

  try {
    const raw = await pluginsApi.fetchQuota(capturedBinding.pluginId, authIndex, requestScope);
    if (!isRefreshCurrent()) return null;
    const parsed = parseGenericQuotaResponse(raw, {
      pluginId: capturedBinding.pluginId,
      provider: provider || capturedBinding.provider,
    });
    if (!parsed.ok) {
      return commitFailure(t('accounts.quota_plugin_empty_response'));
    }
    const observedAtMs = Math.trunc(Date.now());
    let state: GenericQuotaState | undefined;
    const committed = commitIfRefreshCurrent(() => {
      setQuota((previous) => {
        const previousState =
          getScopedGenericQuotaState(previous, file, { expectedBinding: capturedBinding }) ??
          matchedCurrentState;
        state = mergeGenericQuotaObservation({
          previousState,
          binding: capturedBinding,
          parseResult: parsed,
          observedAtMs,
        });
        return {
          ...previous,
          [storeKey]: state,
        };
      });
    });
    return committed && state ? { status: 'success', data: parsed.data, state } : null;
  } catch (error: unknown) {
    if (!isRefreshCurrent()) return null;
    const message =
      error instanceof Error && error.message.trim()
        ? error.message.trim()
        : t('common.unknown_error');
    const rawStatus =
      typeof error === 'object' && error !== null && 'status' in error
        ? Number(error.status)
        : undefined;
    const errorStatus = Number.isFinite(rawStatus) ? rawStatus : undefined;
    return commitFailure(message, errorStatus);
  }
};
