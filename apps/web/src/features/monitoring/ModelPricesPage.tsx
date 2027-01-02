import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { PageControlBar } from '@/components/common/PageControlBar';
import { usePageTransitionLayer } from '@/components/common/PageTransitionLayer';
import { LocalizedPaginationFooter } from '@/components/common/LocalizedPaginationFooter';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { WorkspaceTableSkeleton } from '@/components/ui/Skeleton';
import {
  IconPencil,
  IconPlus,
  IconRefreshCw,
  IconSlidersHorizontal,
  IconSearch,
  IconTrash2,
  IconX,
} from '@/components/ui/icons';
import { useClientPagination } from '@/hooks/list';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { useIsRouteActive } from '@/router/routeActivity';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type ModelPriceSyncCandidate,
  type ModelPriceSyncResponse,
  type ModelPriceUsageSummaryResponse,
} from '@/services/api/usageService';
import { useAuthStore, useNotificationStore } from '@/stores';
import { useUsageData } from '@/entities/monitoring';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import {
  resolveAcknowledgedPendingModelsAfterSync,
  useModelPriceAttention,
} from '@/features/model-price-attention';
import { resolveModelPriceSyncNotification } from '@/features/monitoring/model/modelPriceSyncFeedback';
import {
  applyCandidatePrice,
  buildModelPriceRows,
  buildModelPriceSummary,
  buildPriceFromDraft,
  buildSyncPriceModelsFromSummary,
  createEmptyContextTierDraft,
  createEmptyPriceDraft,
  createEmptyServiceTierDraft,
  createPriceDraft,
  filterModelPriceRows,
  formatContextThreshold,
  formatConfiguredPriceUnit,
  formatPriceUnit,
  formatServiceTierRule,
  getModelPriceCandidateIdentity,
  groupModelPriceCandidatesBySource,
  resolveContextTierDisplayPrice,
  resolveServiceTierDisplayPrice,
  validatePriceDraft,
  type ContextTierDraft,
  type ModelPriceFilter,
  type PriceDraft,
  type ServiceTierDraft,
} from '@/features/monitoring/model/modelPricesPageModel';
import {
  MODEL_PRICE_DEFAULT_PAGE_SIZE,
  MODEL_PRICE_PAGE_SIZE_OPTIONS,
  normalizeModelPricePageSize,
  readModelPricesPageUiState,
  writeModelPricesPageUiState,
  type ModelPricesPageUiState,
} from './modelPricesPageUiState';
import type { ModelPrice } from '@/utils/usage';
import { ModelPriceAssociationModal } from './ModelPriceAssociationModal';
import styles from './ModelPricesPage.module.scss';

const FILTERS: ModelPriceFilter[] = ['all', 'missing', 'candidates', 'saved'];
const MODEL_PRICE_SUMMARY_SWR_QUERY_KEY = ['model-price-usage-summary'] as const;
const USAGE_SUMMARY_COLD_GATE_TIMEOUT_MS = 1_200;
const resolveModelPriceMutationError = (
  error: unknown,
  t: (key: string, options?: Record<string, unknown>) => string,
  mode: 'save' | 'sync'
): string => {
  const code = getUsageServiceErrorCode(error);
  if (code === 'model_price_structure_locked_by_usage_archive') {
    return t('model_prices.structure_locked_by_usage_archive');
  }
  if (code === 'model_price_association_conflict') {
    return t('model_prices.association_conflict');
  }
  if (code === 'model_price_candidate_stale') {
    return t('model_prices.association_candidate_stale');
  }
  if (mode === 'save') {
    if (code) {
      return t(`usage_service_errors.${code}`, {
        defaultValue: t('usage_service_errors.request_failed'),
      });
    }
    if (error instanceof Error && error.message) {
      return error.message;
    }
    return t('usage_service_errors.request_failed');
  }

  if (code && code !== 'request_failed' && code !== 'model_price_sync_failed') {
    const detail = t(`usage_service_errors.${code}`, {
      defaultValue: t('usage_service_errors.request_failed'),
    });
    return `${t('usage_stats.model_price_sync_failed')}: ${detail}`;
  }

  const rawMessage =
    error instanceof Error && error.message
      ? error.message
      : typeof error === 'string' && error
        ? error
        : t('common.unknown_error');
  const detail =
    rawMessage === 'model_price_sync_requires_usage_service'
      ? t('usage_stats.model_price_sync_requires_usage_service')
      : rawMessage;
  return `${t('usage_stats.model_price_sync_failed')}: ${detail}`;
};

export function ModelPricesPage() {
  const { t } = useTranslation();
  const { showNotification } = useNotificationStore();
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const featureAvailability = usePanelFeatureAvailability();
  const {
    modelPrices,
    modelPricesLoaded,
    modelPricesLoading,
    modelPricesScopeKey,
    reloadModelPrices,
    setModelPrices,
    updateModelPriceAssociation,
    syncModelPrices,
    usageServiceAvailable,
  } = useUsageData({ loadUsageEvents: false });
  const modelPriceServiceBase = featureAvailability.modelPricesAvailable
    ? featureAvailability.managerServiceBase
    : '';
  const summaryScopeKey = useMemo(
    () => JSON.stringify([apiBase, managementKey, modelPriceServiceBase]),
    [apiBase, managementKey, modelPriceServiceBase]
  );
  const summarySwrScopeKey = useMemo(
    () => buildSwrScopeKey([summaryScopeKey]),
    [summaryScopeKey]
  );
  const initialSummarySnapshot = modelPriceServiceBase
    ? readSwrSnapshot<ModelPriceUsageSummaryResponse>(
        summarySwrScopeKey,
        MODEL_PRICE_SUMMARY_SWR_QUERY_KEY
      )
    : null;
  const [usageSummary, setUsageSummary] = useState<ModelPriceUsageSummaryResponse | null>(
    () => initialSummarySnapshot?.data ?? null
  );
  const [usageSummaryLoaded, setUsageSummaryLoaded] = useState(() =>
    Boolean(initialSummarySnapshot)
  );
  const [usageSummaryLoading, setUsageSummaryLoading] = useState(
    () => Boolean(modelPriceServiceBase) && !initialSummarySnapshot
  );
  const [summaryRefreshNonce, setSummaryRefreshNonce] = useState(0);
  const isRouteActive = useIsRouteActive();
  const pageTransitionLayer = usePageTransitionLayer();
  const isCurrentLayer =
    (pageTransitionLayer
      ? (pageTransitionLayer.isCurrentLayer ?? pageTransitionLayer.status === 'current')
      : true) && isRouteActive;
  const usageSummaryLoadedRef = useRef(Boolean(initialSummarySnapshot));
  const summaryColdGateDoneRef = useRef(Boolean(initialSummarySnapshot));
  const [searchParams] = useSearchParams();
  const queryFilter = searchParams.get('filter');
  const validQueryFilter =
    queryFilter && FILTERS.includes(queryFilter as ModelPriceFilter)
      ? (queryFilter as ModelPriceFilter)
      : null;
  const lastAppliedQueryFilterRef = useRef<ModelPriceFilter | null>(validQueryFilter);
  const persistedUiStateBaselineRef = useRef<ModelPricesPageUiState>(readModelPricesPageUiState());
  const filterOverriddenByUrlRef = useRef<boolean>(Boolean(validQueryFilter));
  const hasUserMutatedUiStateRef = useRef<boolean>(false);
  const [search, setSearch] = useState(() => persistedUiStateBaselineRef.current.search);
  const [filter, setFilter] = useState<ModelPriceFilter>(
    () => validQueryFilter ?? persistedUiStateBaselineRef.current.filter
  );
  const [persistedPageSize, setPersistedPageSize] = useState<number>(
    () => persistedUiStateBaselineRef.current.pageSize
  );
  const [syncing, setSyncing] = useState(false);
  const [saving, setSaving] = useState(false);
  const saveInFlightRef = useRef(false);
  const syncInFlightRef = useRef(false);
  const syncTokenRef = useRef(0);
  // Bumped whenever the price scope changes: a price action that was started for
  // the previous connection must not touch this page's draft/candidates/notices.
  const pageActionTokenRef = useRef(0);
  const [syncResult, setSyncResult] = useState<ModelPriceSyncResponse | null>(null);
  const [selectedCandidates, setSelectedCandidates] = useState<Record<string, string>>({});
  const [draft, setDraft] = useState<PriceDraft>(() => createEmptyPriceDraft());
  const [manualEditorOpen, setManualEditorOpen] = useState(false);
  const [association, setAssociation] = useState<{ model: string; scope: string } | null>(null);
  const [associationLookupNonce, setAssociationLookupNonce] = useState(0);
  const associationPrice = association && modelPrices[association.model];
  const priceBaselineReady = modelPricesLoaded && !modelPricesLoading;
  const summaryScopeRef = useRef(summaryScopeKey);

  const attention = useModelPriceAttention();
  const attentionCheck = attention.check;
  const pendingModelSet = useMemo(
    () => new Set(attention.pendingModels),
    [attention.pendingModels]
  );
  const syncModels = useMemo(
    () => buildSyncPriceModelsFromSummary(usageSummary, modelPrices, attention.runtimeModels),
    [attention.runtimeModels, modelPrices, usageSummary]
  );

  const candidateSets = useMemo(() => syncResult?.candidates ?? [], [syncResult?.candidates]);
  const rows = useMemo(
    () => buildModelPriceRows(usageSummary, modelPrices, candidateSets, attention.runtimeModels),
    [attention.runtimeModels, candidateSets, modelPrices, usageSummary]
  );
  const summary = useMemo(() => buildModelPriceSummary(rows), [rows]);
  const visibleRows = useMemo(
    () => filterModelPriceRows(rows, filter, search),
    [filter, rows, search]
  );

  const filterCounts = useMemo<Record<ModelPriceFilter, number>>(
    () => ({
      all: summary.total,
      missing: summary.missing,
      candidates: summary.candidates,
      saved: summary.saved,
    }),
    [summary]
  );
  const handlePageSizeChange = useCallback((nextPageSize: number) => {
    hasUserMutatedUiStateRef.current = true;
    setPersistedPageSize(normalizeModelPricePageSize(nextPageSize));
  }, []);

  const {
    page: currentPage,
    setPage,
    pageSize,
    setPageSize,
    totalPages,
    startItem: paginationStartItem,
    endItem: paginationEndItem,
    pageItems: paginatedRows,
  } = useClientPagination(visibleRows, {
    initialPageSize: MODEL_PRICE_DEFAULT_PAGE_SIZE,
    pageSize: persistedPageSize,
    onPageSizeChange: handlePageSizeChange,
    resetDeps: [modelPricesScopeKey, search, filter],
  });

  const filterTabItems = useMemo<ReadonlyArray<SegmentedTabItem<ModelPriceFilter>>>(
    () =>
      FILTERS.map((item) => ({
        id: item,
        label: (
          <span className={styles.filterTabLabel}>
            <span>{t(`model_prices.filter_${item}`)}</span>
            <strong className={styles.filterCount}>{filterCounts[item]}</strong>
          </span>
        ),
      })),
    [filterCounts, t]
  );

  const statusPillToneClass = !usageServiceAvailable
    ? styles.statusPillWarning
    : !modelPricesLoaded && modelPricesLoading
      ? styles.statusPillWarning
      : !modelPricesLoaded && Boolean(modelPriceServiceBase)
        ? styles.statusPillDanger
        : styles.statusPillSuccess;

  useEffect(() => {
    if (filterOverriddenByUrlRef.current && !hasUserMutatedUiStateRef.current) {
      return;
    }
    const nextState: ModelPricesPageUiState = {
      search,
      filter: filterOverriddenByUrlRef.current
        ? persistedUiStateBaselineRef.current.filter
        : filter,
      pageSize: persistedPageSize,
    };
    persistedUiStateBaselineRef.current = nextState;
    writeModelPricesPageUiState(nextState);
  }, [filter, persistedPageSize, search]);

  useEffect(() => {
    if (validQueryFilter !== lastAppliedQueryFilterRef.current) {
      lastAppliedQueryFilterRef.current = validQueryFilter;
      if (validQueryFilter) {
        filterOverriddenByUrlRef.current = true;
        setFilter(validQueryFilter);
      }
    }
  }, [validQueryFilter]);

  useLayoutEffect(() => {
    if (summaryScopeRef.current === summaryScopeKey) {
      return;
    }
    summaryScopeRef.current = summaryScopeKey;
    if (!modelPriceServiceBase) {
      setUsageSummary(null);
      usageSummaryLoadedRef.current = false;
      summaryColdGateDoneRef.current = true;
      setUsageSummaryLoaded(false);
      setUsageSummaryLoading(false);
      return;
    }
    const cachedSummary = readSwrSnapshot<ModelPriceUsageSummaryResponse>(
      summarySwrScopeKey,
      MODEL_PRICE_SUMMARY_SWR_QUERY_KEY
    );
    if (cachedSummary) {
      setUsageSummary(cachedSummary.data);
      usageSummaryLoadedRef.current = true;
      summaryColdGateDoneRef.current = true;
      setUsageSummaryLoaded(true);
      setUsageSummaryLoading(false);
    } else {
      // Another connection must not show this scope's usage summary.
      setUsageSummary(null);
      usageSummaryLoadedRef.current = false;
      summaryColdGateDoneRef.current = false;
      setUsageSummaryLoaded(false);
      setUsageSummaryLoading(true);
    }
  }, [modelPriceServiceBase, summaryScopeKey, summarySwrScopeKey]);

  useEffect(() => {
    const controller = new AbortController();
    if (!modelPriceServiceBase) {
      return () => controller.abort();
    }

    const cachedSummary = readSwrSnapshot<ModelPriceUsageSummaryResponse>(
      summarySwrScopeKey,
      MODEL_PRICE_SUMMARY_SWR_QUERY_KEY
    );
    if (cachedSummary && !cachedSummary.isStale) {
      setUsageSummary(cachedSummary.data);
      usageSummaryLoadedRef.current = true;
      summaryColdGateDoneRef.current = true;
      setUsageSummaryLoaded(true);
      setUsageSummaryLoading(false);
      return () => controller.abort();
    }

    const shouldGateColdLoad =
      !cachedSummary && !usageSummaryLoadedRef.current && !summaryColdGateDoneRef.current;
    if (shouldGateColdLoad) {
      setUsageSummaryLoading(true);
    }
    const fallbackTimer = shouldGateColdLoad
      ? globalThis.setTimeout(() => {
          if (!controller.signal.aborted) {
            summaryColdGateDoneRef.current = true;
            setUsageSummaryLoading(false);
          }
        }, USAGE_SUMMARY_COLD_GATE_TIMEOUT_MS)
      : undefined;

    const swrWriteToken = captureSwrWriteToken(
      summarySwrScopeKey,
      MODEL_PRICE_SUMMARY_SWR_QUERY_KEY
    );
    void trackSwrActivity(
      usageServiceApi.getModelPriceUsageSummary(
        modelPriceServiceBase,
        managementKey,
        controller.signal
      )
    )
      .then((response) => {
        if (fallbackTimer !== undefined) {
          globalThis.clearTimeout(fallbackTimer);
        }
        if (!controller.signal.aborted) {
          writeSwrSnapshot(
            summarySwrScopeKey,
            MODEL_PRICE_SUMMARY_SWR_QUERY_KEY,
            response,
            swrWriteToken
          );
          setUsageSummary(response);
          summaryColdGateDoneRef.current = true;
          setUsageSummaryLoaded(true);
          setUsageSummaryLoading(false);
        }
      })
      .catch(() => {
        if (fallbackTimer !== undefined) {
          globalThis.clearTimeout(fallbackTimer);
        }
        if (!controller.signal.aborted) {
          // Older Manager Server versions do not expose this lightweight endpoint.
          // Keep saved prices visible without falling back to the large /usage payload.
          if (!usageSummaryLoadedRef.current) setUsageSummary(null);
          summaryColdGateDoneRef.current = true;
          setUsageSummaryLoading(false);
        }
      });

    return () => {
      if (fallbackTimer !== undefined) {
        globalThis.clearTimeout(fallbackTimer);
      }
      controller.abort();
    };
  }, [managementKey, modelPriceServiceBase, summaryRefreshNonce, summaryScopeKey, summarySwrScopeKey]);

  // A price save built from another connection's draft must never be posted, and
  // an in-flight sync of the previous connection must not report into this one.
  useEffect(() => {
    syncTokenRef.current += 1;
    pageActionTokenRef.current += 1;
    saveInFlightRef.current = false;
    syncInFlightRef.current = false;
    setSaving(false);
    setSyncing(false);
    setDraft(createEmptyPriceDraft());
    setManualEditorOpen(false);
    setAssociation(null);
    setSelectedCandidates({});
    setSyncResult(null);
  }, [modelPricesScopeKey]);

  const handleRefresh = useCallback(async () => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    invalidateSwr('model-price-usage-summary', summarySwrScopeKey);
    setSummaryRefreshNonce((current) => current + 1);
    void Promise.resolve(attentionCheck({ force: true })).catch(() => {});
    await reloadModelPrices?.();
  }, [attentionCheck, reloadModelPrices, summarySwrScopeKey]);

  useHeaderRefresh(handleRefresh, isCurrentLayer);

  const wasRouteActiveRef = useRef(isRouteActive);
  useEffect(() => {
    const wasActive = wasRouteActiveRef.current;
    wasRouteActiveRef.current = isRouteActive;
    if (!isRouteActive) setAssociation(null);
    if (!wasActive && isRouteActive) {
      if (saveInFlightRef.current || syncInFlightRef.current) return;
      if (modelPriceServiceBase) {
        invalidateSwr('model-price-usage-summary', summarySwrScopeKey);
        setSummaryRefreshNonce((current) => current + 1);
      }
      void reloadModelPrices?.({ silent: true });
    }
  }, [isRouteActive, modelPriceServiceBase, reloadModelPrices, summarySwrScopeKey]);

  const handleSync = async () => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current) return;
    const token = syncTokenRef.current + 1;
    syncTokenRef.current = token;
    syncInFlightRef.current = true;
    setSyncing(true);
    const pendingSnapshot = attention.capturePendingSnapshot();
    try {
      const result = await syncModelPrices(syncModels, { includeRuntimeModels: true });
      // A superseded sync (another connection or a newer price operation) must
      // not refill this page's candidates.
      if (!result || syncTokenRef.current !== token) return;
      setSyncResult(result);
      const notification = resolveModelPriceSyncNotification({ result, syncModels, t });
      showNotification(notification.message, notification.type);
      const acknowledgedSnapshot = resolveAcknowledgedPendingModelsAfterSync({
        pendingSnapshot,
        syncModels,
        runtimeModelDiscoveryError: result.runtimeModelDiscoveryError,
      });
      if (acknowledgedSnapshot.models.length > 0) {
        void Promise.resolve(attention.acknowledgeSnapshot(acknowledgedSnapshot)).catch(() => {});
      } else if (!result.runtimeModelDiscoveryError) {
        void Promise.resolve(attention.check({ force: true })).catch(() => {});
      }
    } catch (error: unknown) {
      if (syncTokenRef.current !== token) return;
      showNotification(resolveModelPriceMutationError(error, t, 'sync'), 'error');
    } finally {
      if (syncTokenRef.current === token) {
        syncInFlightRef.current = false;
        setSyncing(false);
      }
    }
  };

  const handleConfirmCandidate = async (model: string, candidate: ModelPriceSyncCandidate) => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current) return;
    const actionToken = pageActionTokenRef.current;
    saveInFlightRef.current = true;
    setSaving(true);
    try {
      await setModelPrices(applyCandidatePrice(modelPrices, model, candidate));
      if (pageActionTokenRef.current !== actionToken) return;
      setSyncResult((previous) =>
        previous
          ? {
              ...previous,
              candidates: previous.candidates?.filter((set) => set.model !== model),
              unmatched: previous.unmatched?.filter((item) => item !== model),
            }
          : previous
      );
      showNotification(t('model_prices.candidate_confirmed'), 'success');
      void Promise.resolve(attention.check({ force: true })).catch(() => {});
    } catch (error: unknown) {
      if (pageActionTokenRef.current !== actionToken) return;
      if (getUsageServiceErrorCode(error) === 'model_price_association_conflict') {
        void reloadModelPrices?.({ silent: true });
      }
      showNotification(resolveModelPriceMutationError(error, t, 'save'), 'error');
    } finally {
      if (pageActionTokenRef.current === actionToken) {
        saveInFlightRef.current = false;
        setSaving(false);
      }
    }
  };

  const handleSaveAssociation = async (model: string, price: ModelPrice, expected: ModelPrice) => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current || !isCurrentLayer) return;
    const actionToken = pageActionTokenRef.current;
    saveInFlightRef.current = true;
    setSaving(true);
    try {
      await updateModelPriceAssociation(model, price, expected);
      if (pageActionTokenRef.current !== actionToken) return;
      setAssociation(null);
      showNotification(t('usage_stats.model_price_saved'), 'success');
    } catch (error: unknown) {
      if (pageActionTokenRef.current !== actionToken) return;
      const code = getUsageServiceErrorCode(error);
      if (code === 'model_price_association_conflict') {
        setAssociation(null);
        void reloadModelPrices?.({ silent: true });
      } else if (code === 'model_price_candidate_stale') {
        setAssociationLookupNonce((n) => n + 1);
      }
      showNotification(resolveModelPriceMutationError(error, t, 'save'), 'error');
    } finally {
      if (pageActionTokenRef.current === actionToken) {
        saveInFlightRef.current = false;
        setSaving(false);
      }
    }
  };

  const handleSaveDraft = async () => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current) return;
    const validationError = validatePriceDraft(draft);
    if (validationError) {
      showNotification(t(`model_prices.rule_error_${validationError}`), 'warning');
      return;
    }
    const model = draft.model.trim();
    const price = buildPriceFromDraft(draft);
    if (!model || !price) {
      showNotification(t('usage_stats.model_price_model_required'), 'warning');
      return;
    }
    const actionToken = pageActionTokenRef.current;
    saveInFlightRef.current = true;
    setSaving(true);
    try {
      await setModelPrices({
        ...modelPrices,
        [model]: {
          ...price,
        },
      });
      if (pageActionTokenRef.current !== actionToken) return;
      setDraft(createEmptyPriceDraft());
      setManualEditorOpen(false);
      showNotification(t('usage_stats.model_price_saved'), 'success');
      void Promise.resolve(attention.check({ force: true })).catch(() => {});
    } catch (error: unknown) {
      if (pageActionTokenRef.current !== actionToken) return;
      if (getUsageServiceErrorCode(error) === 'model_price_association_conflict') {
        void reloadModelPrices?.({ silent: true });
      }
      showNotification(resolveModelPriceMutationError(error, t, 'save'), 'error');
    } finally {
      if (pageActionTokenRef.current === actionToken) {
        saveInFlightRef.current = false;
        setSaving(false);
      }
    }
  };

  const handleDelete = async (model: string) => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current) return;
    const next = { ...modelPrices };
    delete next[model];
    const actionToken = pageActionTokenRef.current;
    saveInFlightRef.current = true;
    setSaving(true);
    try {
      await setModelPrices(next);
      if (pageActionTokenRef.current !== actionToken) return;
      if (draft.model === model) {
        setDraft(createEmptyPriceDraft());
        setManualEditorOpen(false);
      }
      void Promise.resolve(attention.check({ force: true })).catch(() => {});
    } catch (error: unknown) {
      if (pageActionTokenRef.current !== actionToken) return;
      if (getUsageServiceErrorCode(error) === 'model_price_association_conflict') {
        void reloadModelPrices?.({ silent: true });
      }
      showNotification(resolveModelPriceMutationError(error, t, 'save'), 'error');
    } finally {
      if (pageActionTokenRef.current === actionToken) {
        saveInFlightRef.current = false;
        setSaving(false);
      }
    }
  };

  const setDraftField = (
    field: 'model' | 'prompt' | 'completion' | 'cache' | 'cacheRead' | 'cacheCreation',
    value: string
  ) => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({ ...previous, [field]: value }));
  };

  const addContextTierRule = () => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      contextTiers: [...previous.contextTiers, createEmptyContextTierDraft()],
    }));
  };

  const updateContextTierRule = (
    index: number,
    field: keyof ContextTierDraft,
    value: string
  ) => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      contextTiers: previous.contextTiers.map((tier, tierIndex) =>
        tierIndex === index ? { ...tier, [field]: value } : tier
      ),
    }));
  };

  const removeContextTierRule = (index: number) => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      contextTiers: previous.contextTiers.filter((_tier, tierIndex) => tierIndex !== index),
    }));
  };

  const addServiceTierRule = () => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      serviceTiers: [...previous.serviceTiers, createEmptyServiceTierDraft()],
    }));
  };

  const updateServiceTierRule = (
    index: number,
    field: keyof ServiceTierDraft,
    value: string
  ) => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      serviceTiers: previous.serviceTiers.map((tier, tierIndex) =>
        tierIndex === index ? { ...tier, [field]: value } : tier
      ),
    }));
  };

  const removeServiceTierRule = (index: number) => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft((previous) => ({
      ...previous,
      serviceTiers: previous.serviceTiers.filter((_tier, tierIndex) => tierIndex !== index),
    }));
  };
  const openManualEditor = (model = '', price = modelPrices[model]) => {
    if (!priceBaselineReady || saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft(createPriceDraft(model, price));
    setManualEditorOpen(true);
  };

  const closeManualEditor = () => {
    if (saveInFlightRef.current || syncInFlightRef.current) return;
    setDraft(createEmptyPriceDraft());
    setManualEditorOpen(false);
  };

  return (
    <div className={styles.page}>
      <PageControlBar
        ariaLabel={t('common.action')}
        leading={
          <>
            <span className={`${styles.statusPill} ${statusPillToneClass}`}>
              <span className={styles.statusDot} aria-hidden="true" />
              <span>
                {usageServiceAvailable
                  ? t('model_prices.usage_service_ready')
                  : t('model_prices.usage_service_required')}
              </span>
            </span>
            <span className={styles.metaPill}>
              {t('model_prices.sync_model_count', { count: syncModels.length })}
            </span>
          </>
        }
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              disabled={modelPricesLoading || saving || syncing}
              onClick={() => void handleRefresh()}
            >
              <IconRefreshCw size={15} />
              {t('common.refresh')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={!priceBaselineReady || saving || syncing}
              onClick={() => openManualEditor()}
              className={styles.toolbarButton}
            >
              {t('model_prices.add_manual')}
            </Button>
            <Button
              size="sm"
              onClick={() => void handleSync()}
              loading={syncing}
              disabled={!priceBaselineReady || saving}
              data-testid="sync-prices-button"
            >
              <span>{t('usage_stats.model_price_sync')}</span>
              {attention.pendingCount > 0 ? (
                <span className={styles.syncButtonBadge} data-testid="sync-pending-badge">
                  {attention.pendingCount}
                </span>
              ) : null}
            </Button>
          </>
        }
        toolbar={
          <div className={styles.panelToolbar}>
            <div className={styles.searchWrap}>
              <Input
                className={styles.compactInput}
                value={search}
                onChange={(event) => {
                  hasUserMutatedUiStateRef.current = true;
                  setSearch(event.target.value);
                  setPage(1);
                }}
                placeholder={t('model_prices.search_placeholder')}
                rightElement={
                  search ? (
                    <button
                      type="button"
                      className={styles.searchClear}
                      onClick={() => {
                        hasUserMutatedUiStateRef.current = true;
                        setSearch('');
                        setPage(1);
                      }}
                      title={t('common.clear', { defaultValue: 'Clear' })}
                    >
                      <IconX size={15} />
                    </button>
                  ) : (
                    <IconSearch size={16} className={styles.searchIcon} />
                  )
                }
              />
            </div>
            <SegmentedTabs<ModelPriceFilter>
              items={filterTabItems}
              activeTab={filter}
              allowReselect
              onChange={(nextFilter) => {
                const wasUrlOverridden = filterOverriddenByUrlRef.current;
                if (!wasUrlOverridden && nextFilter === filter) {
                  return;
                }
                filterOverriddenByUrlRef.current = false;
                hasUserMutatedUiStateRef.current = true;
                if (wasUrlOverridden && nextFilter === filter) {
                  const nextState: ModelPricesPageUiState = {
                    search,
                    filter: nextFilter,
                    pageSize: persistedPageSize,
                  };
                  persistedUiStateBaselineRef.current = nextState;
                  writeModelPricesPageUiState(nextState);
                }
                setFilter(nextFilter);
                setPage(1);
              }}
              ariaLabel={t('model_prices.summary')}
              idBase="model-prices-filter"
              variant="joined"
              responsiveFullWidth={false}
              className={styles.filterTabs}
            />
          </div>
        }
      />

      <section className={styles.pricePanel}>
        {syncResult?.sourceResults?.length ? (
          <div className={styles.sourceResults}>
            {syncResult.sourceResults.map((result) => (
              <span
                key={result.source}
                className={result.error ? styles.sourceResultError : undefined}
                title={result.error || undefined}
              >
                <strong>{result.source}</strong>
                {result.error
                  ? t('model_prices.source_result_failed')
                  : t('model_prices.source_result_ok', {
                      models: result.models,
                      skipped: result.skipped,
                    })}
              </span>
            ))}
          </div>
        ) : null}

        {manualEditorOpen ? (
          <div className={styles.compactEditor}>
            <Input
              label={t('usage_stats.model_name')}
              className={styles.compactInput}
              value={draft.model}
              disabled={saving || syncing}
              onChange={(event) => setDraftField('model', event.target.value)}
              placeholder="gpt-5.5"
            />
            <Input
              label={`${t('usage_stats.model_price_prompt')} ($/1M)`}
              className={styles.compactInput}
              type="number"
              value={draft.prompt}
              disabled={saving || syncing}
              onChange={(event) => setDraftField('prompt', event.target.value)}
              placeholder="0.0000"
              step="0.0001"
            />
            <Input
              label={`${t('usage_stats.model_price_completion')} ($/1M)`}
              className={styles.compactInput}
              type="number"
              value={draft.completion}
              disabled={saving || syncing}
              onChange={(event) => setDraftField('completion', event.target.value)}
              placeholder="0.0000"
              step="0.0001"
            />
            <div style={{ display: 'grid', gap: 8 }}>
              <Input
                label={`${t('usage_stats.model_price_cache')} ($/1M)`}
                className={styles.compactInput}
                type="number"
                value={draft.cache}
                disabled={saving || syncing}
                onChange={(event) => setDraftField('cache', event.target.value)}
                placeholder="0.0000"
                step="0.0001"
              />
              <Input
                label={`${t('usage_stats.model_price_cache_read')} ($/1M)`}
                className={styles.compactInput}
                type="number"
                value={draft.cacheRead}
                disabled={saving || syncing}
                onChange={(event) => setDraftField('cacheRead', event.target.value)}
                placeholder={t('model_prices.optional_price_placeholder')}
                step="0.0001"
              />
              <Input
                label={`${t('usage_stats.model_price_cache_creation')} ($/1M)`}
                className={styles.compactInput}
                type="number"
                value={draft.cacheCreation}
                disabled={saving || syncing}
                onChange={(event) => setDraftField('cacheCreation', event.target.value)}
                placeholder={t('model_prices.optional_price_placeholder')}
                step="0.0001"
              />
            </div>
            <div className={styles.compactEditorActions}>
              <Button
                size="sm"
                variant="ghost"
                iconOnly
                aria-label={t('common.cancel')}
                disabled={saving || syncing}
                onClick={closeManualEditor}
              >
                <IconX size={14} />
              </Button>
              <Button
                size="sm"
                onClick={() => void handleSaveDraft()}
                loading={saving}
                disabled={!priceBaselineReady || syncing}
              >
                {t('common.save')}
              </Button>
            </div>
            <div className={styles.pricingRulesEditor}>
              <div className={styles.ruleSection}>
                <div className={styles.ruleSectionHeader}>
                  <div>
                    <strong>{t('model_prices.context_rules')}</strong>
                    <span>{t('model_prices.context_rules_hint')}</span>
                  </div>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={saving || syncing}
                    onClick={addContextTierRule}
                  >
                    <IconPlus size={14} />
                    {t('model_prices.add_context_rule')}
                  </Button>
                </div>
                {draft.contextTiers.length > 0 ? (
                  <div className={styles.ruleList}>
                    {draft.contextTiers.map((tier, index) => (
                      <div key={`context-${index}`} className={styles.contextRuleRow}>
                        <Input
                          label={t('model_prices.threshold_tokens')}
                          className={styles.compactInput}
                          type="number"
                          value={tier.thresholdTokens}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'thresholdTokens', event.target.value)
                          }
                          placeholder="128000"
                          step="1"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_prompt')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.prompt}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'prompt', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_completion')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.completion}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'completion', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cache}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'cache', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache_read')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cacheRead}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'cacheRead', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache_creation')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cacheCreation}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateContextTierRule(index, 'cacheCreation', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <button
                          type="button"
                          className={styles.ruleDeleteButton}
                          disabled={saving || syncing}
                          onClick={() => removeContextTierRule(index)}
                          aria-label={t('common.delete')}
                          title={t('common.delete')}
                        >
                          <IconTrash2 size={14} />
                        </button>
                      </div>
                    ))}
                  </div>
                ) : (
                  <div className={styles.ruleEmpty}>{t('model_prices.no_pricing_rules')}</div>
                )}
              </div>

              <div className={styles.ruleSection}>
                <div className={styles.ruleSectionHeader}>
                  <div>
                    <strong>{t('model_prices.service_tier_rules')}</strong>
                    <span>{t('model_prices.service_tier_rules_hint')}</span>
                  </div>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={saving || syncing}
                    onClick={addServiceTierRule}
                  >
                    <IconPlus size={14} />
                    {t('model_prices.add_service_rule')}
                  </Button>
                </div>
                {draft.serviceTiers.length > 0 ? (
                  <div className={styles.ruleList}>
                    {draft.serviceTiers.map((tier, index) => (
                      <div key={`service-${index}`} className={styles.serviceRuleRow}>
                        <Input
                          label={t('model_prices.service_mode')}
                          className={styles.compactInput}
                          value={tier.mode}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'mode', event.target.value)
                          }
                          placeholder="fast"
                        />
                        <Input
                          label={t('model_prices.service_tier')}
                          className={styles.compactInput}
                          value={tier.serviceTier}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'serviceTier', event.target.value)
                          }
                          placeholder="priority"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_prompt')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.prompt}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'prompt', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_completion')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.completion}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'completion', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cache}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'cache', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache_read')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cacheRead}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'cacheRead', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <Input
                          label={`${t('usage_stats.model_price_cache_creation')} ($/1M)`}
                          className={styles.compactInput}
                          type="number"
                          value={tier.cacheCreation}
                          disabled={saving || syncing}
                          onChange={(event) =>
                            updateServiceTierRule(index, 'cacheCreation', event.target.value)
                          }
                          placeholder={t('model_prices.inherit_price_placeholder')}
                          step="0.0001"
                        />
                        <button
                          type="button"
                          className={styles.ruleDeleteButton}
                          disabled={saving || syncing}
                          onClick={() => removeServiceTierRule(index)}
                          aria-label={t('common.delete')}
                          title={t('common.delete')}
                        >
                          <IconTrash2 size={14} />
                        </button>
                      </div>
                    ))}
                  </div>
                ) : (
                  <div className={styles.ruleEmpty}>{t('model_prices.no_pricing_rules')}</div>
                )}
              </div>
            </div>
          </div>
        ) : null}

        {(!modelPricesLoaded && modelPricesLoading) ||
        (modelPricesLoaded &&
          Boolean(modelPriceServiceBase) &&
          !usageSummaryLoaded &&
          usageSummaryLoading) ? (
          <WorkspaceTableSkeleton
            rows={12}
            columns={6}
            testId="model-prices-loading-skeleton"
            label={t('common.loading')}
          />
        ) : (
          <>
            {!modelPricesLoaded && Boolean(modelPriceServiceBase) ? (
              <div className={styles.sourceResults} role="alert" data-testid="model-prices-load-failed">
                <span className={styles.sourceResultError}>
                  {t('usage_service_errors.request_failed')}
                </span>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => void reloadModelPrices?.()}
                >
                  {t('common.refresh')}
                </Button>
              </div>
            ) : null}
            {visibleRows.length === 0 ? (
              <EmptyState variant="canvas" title={t('model_prices.empty')} />
            ) : (
              <>
                <div className={styles.tableWrap}>
                  <table className={styles.priceTable}>
              <thead>
                <tr>
                  <th>{t('usage_stats.model_name')}</th>
                  <th>{t('model_prices.calls')}</th>
                  <th>{t('usage_stats.model_price_prompt')}</th>
                  <th>{t('usage_stats.model_price_completion')}</th>
                  <th>{t('usage_stats.model_price_cache')}</th>
                  <th>{t('usage_stats.model_price_cache_read')}</th>
                  <th>{t('usage_stats.model_price_cache_creation')}</th>
                  <th>{t('model_prices.pricing_rules')}</th>
                  <th>{t('model_prices.source')}</th>
                  <th>{t('common.action')}</th>
                </tr>
              </thead>
              <tbody>
                {paginatedRows.map((row) => {
                  const candidates =
                    candidateSets.find((candidateSet) => candidateSet.model === row.model)
                      ?.candidates ?? [];
                  const candidateGroups = groupModelPriceCandidatesBySource(candidates);
                  const requestedCandidateIdentity = selectedCandidates[row.model] || '';
                  const selectedCandidate =
                    candidates.find(
                      (candidate) =>
                        getModelPriceCandidateIdentity(candidate) === requestedCandidateIdentity
                    ) ??
                    candidates[0];
                  const selectedCandidateIdentity = selectedCandidate
                    ? getModelPriceCandidateIdentity(selectedCandidate)
                    : '';
                  const contextTiers = row.price?.contextTiers ?? [];
                  const serviceTiers = row.price?.serviceTiers ?? [];

                  return (
                    <tr key={row.model}>
                      <td className={styles.modelCell}>
                        <div className={styles.modelContent}>
                          <strong>
                            {row.model}
                            {pendingModelSet.has(row.model) ? (
                              <span
                                className={styles.pendingBadge}
                                data-testid={`pending-badge-${row.model}`}
                              >
                                {t('model_prices.pending_sync_badge')}
                              </span>
                            ) : null}
                          </strong>
                          {!row.hasPrice && candidates.length > 0 ? (
                            <span>{t('model_prices.needs_confirmation')}</span>
                          ) : !row.hasPrice ? (
                            <span>{t('model_prices.no_price')}</span>
                          ) : null}
                        </div>
                      </td>
                      <td>{row.calls}</td>
                      <td>
                        {row.price
                          ? formatConfiguredPriceUnit(row.price.prompt, row.price.promptConfigured)
                          : '--'}
                      </td>
                      <td>
                        {row.price
                          ? formatConfiguredPriceUnit(
                              row.price.completion,
                              row.price.completionConfigured
                            )
                          : '--'}
                      </td>
                      <td>{row.price ? formatConfiguredPriceUnit(row.price.cache) : '--'}</td>
                      <td>
                        {row.price
                          ? formatConfiguredPriceUnit(
                              row.price.cacheRead,
                              row.price.cacheReadConfigured
                            )
                          : '--'}
                      </td>
                      <td>
                        {row.price
                          ? formatConfiguredPriceUnit(
                              row.price.cacheCreation,
                              row.price.cacheCreationConfigured
                            )
                          : '--'}
                      </td>
                      <td className={styles.tierCell}>
                        {contextTiers.length > 0 || serviceTiers.length > 0 ? (
                          <div className={styles.tierList}>
                            {contextTiers.map((tier) => {
                              const effectivePrice = resolveContextTierDisplayPrice(
                                row.price,
                                tier
                              );
                              return (
                                <span
                                  key={tier.thresholdTokens}
                                  className={styles.tierBadge}
                                  title={`${t('usage_stats.model_price_prompt')}: ${formatPriceUnit(effectivePrice.prompt)} · ${t('usage_stats.model_price_completion')}: ${formatPriceUnit(effectivePrice.completion)}`}
                                >
                                  <strong>{`>${formatContextThreshold(tier.thresholdTokens)}`}</strong>
                                  <small>
                                    {formatPriceUnit(effectivePrice.prompt)} /{' '}
                                    {formatPriceUnit(effectivePrice.completion)}
                                  </small>
                                </span>
                              );
                            })}
                            {serviceTiers.map((tier) => {
                              const effectivePrice = resolveServiceTierDisplayPrice(
                                row.price,
                                tier
                              );
                              return (
                                <span
                                  key={`${tier.mode}:${tier.serviceTier}`}
                                  className={styles.tierBadge}
                                  title={`${t('usage_stats.model_price_prompt')}: ${formatPriceUnit(effectivePrice.prompt)} · ${t('usage_stats.model_price_completion')}: ${formatPriceUnit(effectivePrice.completion)}`}
                                >
                                  <strong>{formatServiceTierRule(tier)}</strong>
                                  <small>
                                    {formatPriceUnit(effectivePrice.prompt)} /{' '}
                                    {formatPriceUnit(effectivePrice.completion)}
                                  </small>
                                </span>
                              );
                            })}
                          </div>
                        ) : (
                          <span className={styles.sourcePlaceholder}>--</span>
                        )}
                      </td>
                      <td className={styles.sourceCell}>
                        {row.price ? (
                          <div className={styles.sourceContent}>
                            <span className={styles.sourceBadge}>
                              {row.price.source || 'manual'}
                              {row.price.associationMode === 'pinned' ? ` · ${t('model_prices.association_pinned')}` : ''}
                            </span>
                            {row.price.sourceModelId ? (
                              <small>{row.price.sourceModelId}</small>
                            ) : null}
                          </div>
                        ) : selectedCandidate ? (
                          <div className={styles.sourceContent}>
                            <span className={styles.sourceBadge}>
                              {selectedCandidate.price.source || 'sync'}
                            </span>
                            <small>{selectedCandidate.sourceModelId}</small>
                          </div>
                        ) : (
                          <span className={styles.sourcePlaceholder}>--</span>
                        )}
                      </td>
                      <td
                        className={`${styles.actionsCell} ${
                          !row.hasPrice && candidates.length > 0 ? styles.candidateActionsCell : ''
                        }`}
                      >
                        <div className={styles.rowActions}>
                          {row.hasPrice ? (
                            <>
                              {modelPriceServiceBase && (
                                <button
                                  type="button"
                                  className={styles.iconAction}
                                  title={t('model_prices.reassociate')}
                                  aria-label={t('model_prices.reassociate')}
                                  disabled={!priceBaselineReady || saving || syncing}
                                  onClick={() => {
                                    if (!saveInFlightRef.current && !syncInFlightRef.current) {
                                      setAssociation({ model: row.model, scope: summaryScopeKey });
                                    }
                                  }}
                                >
                                  <IconSlidersHorizontal size={14} />
                                </button>
                              )}
                              <button
                                type="button"
                                className={styles.iconAction}
                                title={t('common.edit')}
                                aria-label={t('common.edit')}
                                disabled={!priceBaselineReady || saving || syncing}
                                onClick={() => openManualEditor(row.model, row.price)}
                              >
                                <IconPencil size={14} />
                              </button>
                              <button
                                type="button"
                                className={styles.iconAction}
                                title={t('common.delete')}
                                aria-label={t('common.delete')}
                                disabled={!priceBaselineReady || saving || syncing}
                                onClick={() => void handleDelete(row.model)}
                              >
                                <IconTrash2 size={14} />
                              </button>
                            </>
                          ) : candidates.length > 0 && selectedCandidate ? (
                            <div className={styles.candidateControl}>
                              <select
                                value={selectedCandidateIdentity}
                                onChange={(event) =>
                                  setSelectedCandidates((previous) => ({
                                    ...previous,
                                    [row.model]: event.target.value,
                                  }))
                                }
                                aria-label={t('model_prices.candidate_select')}
                              >
                                {candidateGroups.map((group) => (
                                  <optgroup key={group.source} label={group.source}>
                                    {group.candidates.map((candidate) => {
                                      const identity = getModelPriceCandidateIdentity(candidate);
                                      return (
                                        <option key={identity} value={identity}>
                                          {`${candidate.sourceModelId} · ${Math.round(candidate.score * 100)}%`}
                                        </option>
                                      );
                                    })}
                                  </optgroup>
                                ))}
                              </select>
                              <button
                                type="button"
                                className={styles.confirmButton}
                                disabled={!priceBaselineReady || saving || syncing}
                                onClick={() =>
                                  void handleConfirmCandidate(row.model, selectedCandidate)
                                }
                              >
                                <span>{t('model_prices.confirm_candidate')}</span>
                              </button>
                            </div>
                          ) : (
                            <button
                              type="button"
                              className={styles.confirmButton}
                              disabled={!priceBaselineReady || saving || syncing}
                              onClick={() => openManualEditor(row.model)}
                            >
                              <span>{t('model_prices.add_manual')}</span>
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
                </div>
                <LocalizedPaginationFooter
                  variant="inset"
                  currentPage={currentPage}
                  totalPages={totalPages}
                  totalCount={visibleRows.length}
                  startItem={paginationStartItem}
                  endItem={paginationEndItem}
                  pageSize={pageSize}
                  pageSizeOptions={MODEL_PRICE_PAGE_SIZE_OPTIONS}
                  onPageChange={setPage}
                  onPageSizeChange={setPageSize}
                />
              </>
            )}
          </>
        )}

        {syncResult?.unmatched?.length ? (
          <div className={styles.unmatchedBlock}>
            <strong>{t('model_prices.unmatched_title')}</strong>
            <span>{syncResult.unmatched.join(', ')}</span>
          </div>
        ) : null}
      </section>
      {isCurrentLayer && modelPriceServiceBase && association?.scope === summaryScopeKey && associationPrice && (
        <ModelPriceAssociationModal
          key={association.model}
          base={modelPriceServiceBase}
          managementKey={managementKey}
          model={association.model}
          price={associationPrice}
          busy={saving || syncing || !priceBaselineReady}
          lookupNonce={associationLookupNonce}
          onClose={() => { if (!saveInFlightRef.current) setAssociation(null); }}
          onSave={(price) => void handleSaveAssociation(association.model, price, associationPrice)}
        />
      )}
    </div>
  );
}
