import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { authFilesApi, type AuthFilesApiRequestScope } from '@/services/api';
import { useNotificationStore } from '@/stores';
import type { AuthFileItem } from '@/types';
import { normalizeProviderKey, type AuthFileModelItem } from '@/features/authFiles/constants';
import {
  getAuthFilePatchTarget,
  getAuthFileSelectionKey,
} from '@/features/authFiles/model/credentialStatus';
import { getHttpStatusCode } from '@/features/authFiles/oauthAliasValidation';

type ModelsError = 'unsupported' | 'failed' | null;
type ModelDefinitionsError = 'unsupported' | 'failed' | null;

const getErrorMessage = (error: unknown): string =>
  error instanceof Error ? error.message.trim() : '';

const isUnsupportedEndpointError = (error: unknown, includeBadRequest = false): boolean => {
  const status = getHttpStatusCode(error);
  if (status === 404 || status === 405 || (includeBadRequest && status === 400)) return true;
  return /(?:404|405|not found|unsupported|unknown channel)/i.test(getErrorMessage(error));
};

export type ShowModelsOptions = {
  silent?: boolean;
};

export type UseAuthFilesModelsResult = {
  modelsModalOpen: boolean;
  modelsLoading: boolean;
  modelsRefreshing: boolean;
  modelsLoaded: boolean;
  modelsList: AuthFileModelItem[];
  modelDefinitions: AuthFileModelItem[];
  modelDefinitionsLoading: boolean;
  modelDefinitionsError: ModelDefinitionsError;
  modelsFileName: string;
  modelsFileType: string;
  modelsTargetKey: string;
  modelsError: ModelsError;
  showModels: (item: AuthFileItem, options?: ShowModelsOptions) => Promise<void>;
  refreshModels: (item?: AuthFileItem, options?: ShowModelsOptions) => Promise<void>;
  invalidateModels: (item: AuthFileItem) => void;
  closeModelsModal: () => void;
};

export type UseAuthFilesModelsOptions = {
  connectionKey?: string | null;
  requestScope?: AuthFilesApiRequestScope;
};

type CurrentModelsTarget = {
  connectionKey: string;
  item: AuthFileItem;
};

const getModelsSelector = (item: AuthFileItem) => getAuthFilePatchTarget(item).runtimeId || item.name;
const getModelsProvider = (item: AuthFileItem) =>
  normalizeProviderKey(String(item.type ?? item.provider ?? ''));

export const getAuthFileModelsTargetKey = (item: AuthFileItem): string =>
  JSON.stringify([getAuthFileSelectionKey(item), getModelsProvider(item), getModelsSelector(item)]);

const getScopedModelsKey = (connectionKey: string, item: AuthFileItem) =>
  `${connectionKey}\u0000${getAuthFileModelsTargetKey(item)}`;

const getScopedDefinitionsKey = (connectionKey: string, channel: string): string =>
  `${connectionKey}\u0000${channel}`;

export function useAuthFilesModels(
  options: UseAuthFilesModelsOptions = {}
): UseAuthFilesModelsResult {
  const { t } = useTranslation();
  const showNotification = useNotificationStore((state) => state.showNotification);
  const normalizedConnectionKey = String(options.connectionKey ?? '');
  const requestScope = options.requestScope;
  const connectionKeyRef = useRef(normalizedConnectionKey);

  const [modelsModalOpen, setModelsModalOpen] = useState(false);
  const [modelsLoading, setModelsLoading] = useState(false);
  const [modelsRefreshing, setModelsRefreshing] = useState(false);
  const [modelsLoaded, setModelsLoaded] = useState(false);
  const [modelsList, setModelsList] = useState<AuthFileModelItem[]>([]);
  const [modelDefinitions, setModelDefinitions] = useState<AuthFileModelItem[]>([]);
  const [modelDefinitionsLoading, setModelDefinitionsLoading] = useState(false);
  const [modelDefinitionsError, setModelDefinitionsError] = useState<ModelDefinitionsError>(null);
  const [modelsFileName, setModelsFileName] = useState('');
  const [modelsFileType, setModelsFileType] = useState('');
  const [modelsTargetKey, setModelsTargetKey] = useState('');
  const [modelsConnectionKey, setModelsConnectionKey] = useState(normalizedConnectionKey);
  const [modelsError, setModelsError] = useState<ModelsError>(null);
  const modelsCacheRef = useRef<Map<string, AuthFileModelItem[]>>(new Map());
  const modelDefinitionsCacheRef = useRef<Map<string, AuthFileModelItem[]>>(new Map());
  const staleModelsRef = useRef<Set<string>>(new Set());
  const requestIdRef = useRef(0);
  const currentItemRef = useRef<CurrentModelsTarget | null>(null);

  useEffect(() => {
    let cancelled = false;
    connectionKeyRef.current = normalizedConnectionKey;
    const resetRequestId = ++requestIdRef.current;
    currentItemRef.current = null;
    queueMicrotask(() => {
      if (cancelled || requestIdRef.current !== resetRequestId) return;
      setModelsModalOpen(false);
      setModelsLoading(false);
      setModelsRefreshing(false);
      setModelsLoaded(false);
      setModelsList([]);
      setModelDefinitions([]);
      setModelDefinitionsLoading(false);
      setModelDefinitionsError(null);
      setModelsFileName('');
      setModelsFileType('');
      setModelsTargetKey('');
      setModelsConnectionKey(normalizedConnectionKey);
      setModelsError(null);
    });
    return () => {
      cancelled = true;
    };
  }, [normalizedConnectionKey]);

  const closeModelsModal = useCallback(() => {
    setModelsModalOpen(false);
  }, []);

  const loadModels = useCallback(
    async (item: AuthFileItem, force: boolean, options?: ShowModelsOptions) => {
      const requestId = requestIdRef.current + 1;
      requestIdRef.current = requestId;
      const requestConnectionKey = normalizedConnectionKey;
      const cacheKey = getScopedModelsKey(requestConnectionKey, item);
      const selector = getModelsSelector(item);
      const provider = getModelsProvider(item);
      // CPA runtime identifies Gemini OAuth credentials as `gemini-cli`, while
      // the static model-definition endpoint exposes that catalog as `gemini`.
      const definitionsChannel = provider === 'gemini-cli' ? 'gemini' : provider;
      const definitionsCacheKey = definitionsChannel
        ? getScopedDefinitionsKey(requestConnectionKey, definitionsChannel)
        : '';
      currentItemRef.current = { connectionKey: requestConnectionKey, item };
      setModelsConnectionKey(requestConnectionKey);
      setModelsTargetKey(getAuthFileModelsTargetKey(item));
      setModelsFileName(item.name);
      setModelsFileType(provider);
      setModelsError(null);
      const silent = options?.silent === true;
      setModelsModalOpen(!silent);
      setModelsRefreshing(force);

      const cachedModels = modelsCacheRef.current.get(cacheKey);
      const cachedDefinitions = definitionsChannel
        ? modelDefinitionsCacheRef.current.get(definitionsCacheKey)
        : [];
      const shouldLoadModels = force || staleModelsRef.current.has(cacheKey) || !cachedModels;
      const shouldLoadDefinitions = Boolean(definitionsChannel) && (force || !cachedDefinitions);

      setModelsList(cachedModels ?? []);
      setModelsLoaded(cachedModels !== undefined);
      setModelDefinitions(cachedDefinitions ?? []);

      setModelsLoading(shouldLoadModels);
      setModelDefinitionsLoading(shouldLoadDefinitions);
      setModelDefinitionsError(null);

      const modelsPromise = shouldLoadModels
        ? requestScope
          ? authFilesApi.getModelsForAuthFile(selector, requestScope)
          : authFilesApi.getModelsForAuthFile(selector)
        : Promise.resolve(cachedModels ?? []);
      const definitionsPromise = shouldLoadDefinitions
        ? requestScope
          ? authFilesApi.getModelDefinitions(definitionsChannel, requestScope)
          : authFilesApi.getModelDefinitions(definitionsChannel)
        : Promise.resolve(cachedDefinitions ?? []);

      const [modelsResult, definitionsResult] = await Promise.allSettled([
        modelsPromise,
        definitionsPromise,
      ]);
      if (requestIdRef.current !== requestId || connectionKeyRef.current !== requestConnectionKey) {
        return;
      }

      let modelsRequestSucceeded = false;
      if (modelsResult.status === 'fulfilled') {
        modelsRequestSucceeded = true;
        modelsCacheRef.current.set(cacheKey, modelsResult.value);
        staleModelsRef.current.delete(cacheKey);
        setModelsList(modelsResult.value);
        setModelsLoaded(true);
      } else {
        const errorMessage = getErrorMessage(modelsResult.reason);
        if (isUnsupportedEndpointError(modelsResult.reason)) {
          setModelsError('unsupported');
        } else {
          setModelsError('failed');
          if (!silent) {
            showNotification(
              `${t('notification.load_failed')}: ${errorMessage || t('common.unknown_error')}`,
              'error'
            );
          }
        }
      }

      if (definitionsResult.status === 'fulfilled') {
        if (definitionsChannel) {
          modelDefinitionsCacheRef.current.set(definitionsCacheKey, definitionsResult.value);
        }
        setModelDefinitions(definitionsResult.value);
      } else {
        setModelDefinitionsError(
          isUnsupportedEndpointError(definitionsResult.reason, true) ? 'unsupported' : 'failed'
        );
      }

      if (force && modelsRequestSucceeded && !silent) {
        if (
          definitionsResult.status === 'rejected' &&
          !isUnsupportedEndpointError(definitionsResult.reason, true)
        ) {
          const errorMessage = getErrorMessage(definitionsResult.reason);
          showNotification(
            t('auth_files.models_refresh_partial', {
              message: errorMessage || t('common.unknown_error'),
            }),
            'warning'
          );
        } else {
          showNotification(t('auth_files.models_refresh_success'), 'success');
        }
      }

      setModelsLoading(false);
      setModelsRefreshing(false);
      setModelDefinitionsLoading(false);
    },
    [normalizedConnectionKey, requestScope, showNotification, t]
  );

  const showModels = useCallback(
    async (item: AuthFileItem, options?: ShowModelsOptions) => {
      await loadModels(item, false, options);
    },
    [loadModels]
  );

  const refreshModels = useCallback(
    async (item?: AuthFileItem, options?: ShowModelsOptions) => {
      const currentTarget = currentItemRef.current;
      const target =
        item ??
        (currentTarget?.connectionKey === normalizedConnectionKey ? currentTarget.item : null);
      if (!target) return;
      await loadModels(target, true, options);
    },
    [loadModels, normalizedConnectionKey]
  );

  const invalidateModels = useCallback(
    (item: AuthFileItem) => {
      staleModelsRef.current.add(getScopedModelsKey(normalizedConnectionKey, item));
    },
    [normalizedConnectionKey]
  );

  const hasCurrentConnection = modelsConnectionKey === normalizedConnectionKey;

  return {
    modelsModalOpen: hasCurrentConnection && modelsModalOpen,
    modelsLoading: hasCurrentConnection && modelsLoading,
    modelsRefreshing: hasCurrentConnection && modelsRefreshing,
    modelsLoaded: hasCurrentConnection && modelsLoaded,
    modelsList: hasCurrentConnection ? modelsList : [],
    modelDefinitions: hasCurrentConnection ? modelDefinitions : [],
    modelDefinitionsLoading: hasCurrentConnection && modelDefinitionsLoading,
    modelDefinitionsError: hasCurrentConnection ? modelDefinitionsError : null,
    modelsFileName: hasCurrentConnection ? modelsFileName : '',
    modelsFileType: hasCurrentConnection ? modelsFileType : '',
    modelsTargetKey: hasCurrentConnection ? modelsTargetKey : '',
    modelsError: hasCurrentConnection ? modelsError : null,
    showModels,
    refreshModels,
    invalidateModels,
    closeModelsModal,
  };
}
