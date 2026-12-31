import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  readString,
  useMonitoringAnalytics,
  useMonitoringAnalyticsClients,
  useMonitoringAnalyticsCube,
  useMonitoringAnalyticsTelemetry,
} from '@/entities/monitoring';
import type { RequestMonitoringUnavailableReason } from '@/hooks/useRequestMonitoringAvailability';
import { useDebounce } from '@/hooks/useDebounce';
import { useIsRouteActive } from '@/router/routeActivity';
import type {
  AnalyticsClientsResponse,
  AnalyticsCubeCompareMode,
  AnalyticsCubeResponse,
  AnalyticsTelemetryDimension,
  AnalyticsTelemetryResponse,
  AnalyticsTpsMode,
  MonitoringAnalyticsCoverage,
  MonitoringAnalyticsFilterOptions,
} from '@/services/api/usageService';
import {
  buildUsageHeatmap,
  buildUsageHeatmapCellDateOptions,
  buildUsageHeatmapCellDetail,
  buildUsageHeatmapHighlights,
  buildUsageHeatmapRangeContext,
  buildUsageSummary,
} from '../model/adapters';
import {
  INVALID_API_KEY_SENTINEL,
  computeEntityRankings,
  computeHeadlineMetrics,
  computeKeyModelComposition,
  computeSankeyFlow,
  computeTokenAnatomy,
  computeTrendSeries,
  extractFacetOptions,
  filterCubeRows,
  hasActiveCubeDimensionFilters,
  type CubeEntityRankings,
  type CubeFacetOptions,
  type CubeHeadlineMetrics,
  type CubeInteractiveFilters,
  type CubeTokenAnatomy,
  type CubeTrendResult,
  type KeyModelCompositionResult,
  type SankeyFlowResult,
} from '../model/cubePivot';
import {
  USAGE_ANALYTICS_DEFAULT_FILTERS,
  buildUsageAnalyticsClientsServerFilters,
  buildUsageAnalyticsCubeServerFilters,
  buildUsageAnalyticsFilters,
  buildUsageAnalyticsInclude,
  buildUsageAnalyticsTelemetryFilters,
  getSelectableApiKeyHash,
  getUsagePresentationRangeScopeKey,
  getUsageRangeBounds,
  isActiveSelectValue,
  normalizeLowerSelectValue,
  resolveUsageGranularity,
} from '../model/filters';
import type {
  UsageAnalyticsFiltersState,
  UsageAnalyticsRangeBounds,
  UsageAnalyticsResolvedGranularity,
  UsageAnalyticsTab,
  UsageApiKeyDisplayMap,
  UsageCredentialDisplayContext,
  UsageCubeGroupBy,
  UsageCubeMetricKey,
  UsageHeatmapCellDetail,
  UsageHeatmapCellSelection,
  UsageHeatmapDateOption,
  UsageHeatmapHighlights,
  UsageHeatmapMetricKey,
  UsageHeatmapPoint,
  UsageHeatmapRangeContext,
  UsageHeatmapScaleMode,
  UsageInsightsFocusHint,
  UsagePerformanceView,
  UsageSelectedFilterKey,
  UsageSummaryMetrics,
  UsageTokenAnatomyScope,
} from '../model/types';
import {
  USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE,
  buildUsageAnalyticsSearchParams,
  buildUsageAnalyticsUiStateFromSearchParams,
  readUsageAnalyticsUiState,
  writeUsageAnalyticsUiState,
  type UsageAnalyticsDisplayState,
  type UsageKeyComparisonView,
} from '../model/urlState';
import { useUsageAnalyticsMeta } from './useUsageAnalyticsMeta';
const USAGE_SEARCH_DEBOUNCE_MS = 280;
const USAGE_HEATMAP_ALL_DATES_KEY = 'all';

const getBrowserTimeZone = () => {
  if (typeof Intl === 'undefined') return '';
  return Intl.DateTimeFormat().resolvedOptions().timeZone || '';
};

const toggleSelectFilter = (current: string, value: string): string => {
  const trimmedValue = value.trim();
  if (!trimmedValue) return current;
  return current.trim().toLowerCase() === trimmedValue.toLowerCase() ? 'all' : trimmedValue;
};
const EMPTY_CUBE_DIMS: AnalyticsCubeResponse['dims'] = {
  models: [],
  providers: [],
  api_keys: [],
  credentials: [],
};

export interface UseUsageAnalyticsOptions {
  language?: string;
  totalLabel?: string;
  otherLabel?: string;
}

export interface UseUsageAnalyticsReturn {
  activeTab: UsageAnalyticsTab;
  setActiveTab: (tab: UsageAnalyticsTab) => void;
  focusHint: UsageInsightsFocusHint;
  clearFocusHint: () => void;
  filters: UsageAnalyticsFiltersState;
  setFilters: (patch: Partial<UsageAnalyticsFiltersState>) => void;
  resetFilters: () => void;
  clearFilter: (key: UsageSelectedFilterKey) => void;
  toggleFilterDimension: (
    key: 'model' | 'provider' | 'apiKeyHash' | 'credential' | 'clientCategory',
    value: string
  ) => void;
  metric: UsageCubeMetricKey;
  effectiveMetric: UsageCubeMetricKey;
  setMetric: (metric: UsageCubeMetricKey) => void;
  groupBy: UsageCubeGroupBy;
  setGroupBy: (groupBy: UsageCubeGroupBy) => void;
  compare: boolean;
  setCompare: (compare: boolean) => void;
  anatomyScope: UsageTokenAnatomyScope;
  setAnatomyScope: (scope: UsageTokenAnatomyScope) => void;
  keyComparisonView: UsageKeyComparisonView;
  setKeyComparisonView: (view: UsageKeyComparisonView) => void;
  heatmapMetric: UsageHeatmapMetricKey;
  setHeatmapMetric: (metric: UsageHeatmapMetricKey) => void;
  heatmapScaleMode: UsageHeatmapScaleMode;
  setHeatmapScaleMode: (mode: UsageHeatmapScaleMode) => void;
  advancedOpen: boolean;
  setAdvancedOpen: (open: boolean) => void;
  tpsMode: AnalyticsTpsMode;
  setTpsMode: (mode: AnalyticsTpsMode) => void;
  perfDimension: AnalyticsTelemetryDimension;
  setPerfDimension: (dimension: AnalyticsTelemetryDimension) => void;
  perfView: UsagePerformanceView;
  setPerfView: (view: UsagePerformanceView) => void;
  bounds: UsageAnalyticsRangeBounds | null;
  resolvedGranularity: UsageAnalyticsResolvedGranularity;
  browserTimeZone: string;
  loading: boolean;
  isTransitioning: boolean;
  cubeDataStale: boolean;
  telemetryDataStale: boolean;
  heatmapDataStale: boolean;
  activeDataStale: boolean;
  analyticsSecurityScopeKey: string;
  clientsLoading: boolean;
  telemetryLoading: boolean;
  apiKeyResolutionFailed: boolean;
  error: string;
  clientsError: string;
  telemetryError: string;
  enabled: boolean;
  unavailableReason: RequestMonitoringUnavailableReason | '';
  lastRefreshedAt: Date | null;
  refresh: () => void;
  apiKeyDisplayMap: UsageApiKeyDisplayMap;
  credentialDisplayContext: UsageCredentialDisplayContext;
  authFiles: string[];
  coverage: MonitoringAnalyticsCoverage | null;
  pricingUnavailable: boolean;
  comparisonPricingUnavailable: boolean;
  isCubeFiltered: boolean;
  isCubeDimensionFiltered: boolean;
  cube: AnalyticsCubeResponse | null;
  cubeCompareMode: AnalyticsCubeCompareMode;
  cubeSource: 'cube' | 'raw' | null;
  cubeCoarsened: boolean;
  cubeResolvedGranularity: 'hour' | 'day' | 'week';
  cubeFirstStoredMs: number | null;
  filteredCubeRows: number[][];
  headlineMetrics: CubeHeadlineMetrics;
  tokenAnatomy: CubeTokenAnatomy;
  trendSeries: CubeTrendResult;
  latencyTrendSeries: CubeTrendResult;
  rankings: CubeEntityRankings;
  keyModelComposition: KeyModelCompositionResult;
  sankeyFlow: SankeyFlowResult;
  facetOptions: CubeFacetOptions;
  clientsData: AnalyticsClientsResponse | null;
  telemetryData: AnalyticsTelemetryResponse | null;
  summary: UsageSummaryMetrics;
  heatmap: UsageHeatmapPoint[];
  heatmapLoaded: boolean;
  heatmapFirstStoredMs: number | null;
  heatmapRangeContext: UsageHeatmapRangeContext;
  heatmapDateOptions: UsageHeatmapDateOption[];
  selectedHeatmapDateKey: string;
  selectHeatmapDate: (key: string) => void;
  heatmapDateLoading: boolean;
  heatmapDateLoaded: boolean;
  heatmapDateError: string;
  heatmapDateCoverage: MonitoringAnalyticsCoverage | null;
  heatmapDetailPricingUnavailable: boolean;
  selectedHeatmapCell: UsageHeatmapCellSelection | null;
  selectHeatmapCell: (cell: UsageHeatmapCellSelection | null) => void;
  heatmapDetail: UsageHeatmapCellDetail | null;
  heatmapHighlights: UsageHeatmapHighlights;
  filterOptions?: MonitoringAnalyticsFilterOptions;
}

export function useUsageAnalytics(
  options: UseUsageAnalyticsOptions = {}
): UseUsageAnalyticsReturn {
  const { language, totalLabel, otherLabel } = options;
  const isRouteActive = useIsRouteActive();
  const [searchParams, setSearchParams] = useSearchParams();
  const currentSearch = searchParams.toString();
  const lastActiveSearchRef = useRef(currentSearch);
  if (isRouteActive) {
    lastActiveSearchRef.current = currentSearch;
  }
  const effectiveSearch = isRouteActive ? currentSearch : lastActiveSearchRef.current;
  const effectiveSearchParams = useMemo(
    () => new URLSearchParams(effectiveSearch),
    [effectiveSearch]
  );
  const initialMountNowRef = useRef<number>(Date.now());
  const initialUiState = useMemo(
    () =>
      buildUsageAnalyticsUiStateFromSearchParams(
        new URLSearchParams(currentSearch),
        readUsageAnalyticsUiState(initialMountNowRef.current),
        initialMountNowRef.current
      ),
    // Initialize state once from initial URL/storage snapshot.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    []
  );

  const [activeTabState, setActiveTabState] = useState<UsageAnalyticsTab>(
    () => initialUiState.activeTab
  );
  const [focusHint, setFocusHint] = useState<UsageInsightsFocusHint>(
    () => initialUiState.focusHint ?? null
  );
  const [filters, setFiltersState] = useState<UsageAnalyticsFiltersState>(
    () => initialUiState.filters
  );
  const [displayState, setDisplayState] = useState<UsageAnalyticsDisplayState>(
    () => initialUiState.display ?? USAGE_ANALYTICS_DEFAULT_DISPLAY_STATE
  );
  const [selectedHeatmapDateKey, setSelectedHeatmapDateKey] = useState<string>(
    USAGE_HEATMAP_ALL_DATES_KEY
  );
  const [selectedHeatmapCell, setSelectedHeatmapCell] =
    useState<UsageHeatmapCellSelection | null>(null);
  const [clockNowMs, setClockNowMs] = useState(() => Date.now());
  const [refreshNonce, setRefreshNonce] = useState(0);
  const handledRefreshNonceRef = useRef(0);
  const wasRouteActiveRef = useRef(isRouteActive);
  const isReactivating = !wasRouteActiveRef.current && isRouteActive;
  const routePaused = !isRouteActive || isReactivating;
  const browserTimeZone = useMemo(() => getBrowserTimeZone(), []);
  const pendingWrittenSearchRef = useRef<Set<string>>(new Set());
  const lastSeenSearchRef = useRef(currentSearch);
  const skipNextUrlWriteRef = useRef(false);
  const filtersRef = useRef(filters);
  filtersRef.current = filters;
  const displayRef = useRef(displayState);
  displayRef.current = displayState;

  const {
    apiKeyAliases,
    apiKeyAliasesLoaded,
    apiKeyAliasesError,
    loadApiKeyAliases,
    loadMonitoringMeta,
    monitoringMetaError,
    authFiles,
    apiKeyDisplayMap,
    credentialDisplayContext,
  } = useUsageAnalyticsMeta(language);

  const apiKeyIdParam = effectiveSearchParams.get('apiKeyId')?.trim() || '';
  const [appliedApiKeyId, setAppliedApiKeyId] = useState('');
  const [failedApiKeyId, setFailedApiKeyId] = useState('');
  const apiKeyResolutionPending = Boolean(apiKeyIdParam && appliedApiKeyId !== apiKeyIdParam);
  const apiKeyResolutionFailed = Boolean(apiKeyIdParam && failedApiKeyId === apiKeyIdParam);
  const awaitingApiKeyIdResolution = apiKeyResolutionPending && !apiKeyResolutionFailed;
  const apiKeyResolutionSettled = !apiKeyResolutionPending || apiKeyResolutionFailed;

  const applyFiltersState = useCallback((next: UsageAnalyticsFiltersState) => {
    filtersRef.current = next;
    setFiltersState(next);
  }, []);

  const updateDisplayState = useCallback((patch: Partial<UsageAnalyticsDisplayState>) => {
    const next = { ...displayRef.current, ...patch };
    displayRef.current = next;
    setDisplayState(next);
    writeUsageAnalyticsUiState({ display: patch });
  }, []);

  useEffect(() => {
    if (!isRouteActive) return;
    if (lastSeenSearchRef.current === currentSearch) return;
    lastSeenSearchRef.current = currentSearch;
    if (pendingWrittenSearchRef.current.has(currentSearch)) {
      pendingWrittenSearchRef.current.delete(currentSearch);
      return;
    }
    skipNextUrlWriteRef.current = true;
    const now = Date.now();
    const fallback = {
      activeTab: activeTabState,
      filters: currentSearch ? filtersRef.current : { ...USAGE_ANALYTICS_DEFAULT_FILTERS, apiKeyId: '' },
      display: displayRef.current,
    };
    const parsedParams = new URLSearchParams(currentSearch);
    const hasApiKeyIdInUrl = Boolean(parsedParams.get('apiKeyId')?.trim());
    const parsed = buildUsageAnalyticsUiStateFromSearchParams(
      parsedParams,
      fallback,
      now
    );
    applyFiltersState({
      ...parsed.filters,
      apiKeyHash:
        hasApiKeyIdInUrl && parsed.filters.apiKeyHash === INVALID_API_KEY_SENTINEL
          ? INVALID_API_KEY_SENTINEL
          : getSelectableApiKeyHash(parsed.filters.apiKeyHash) || 'all',
    });
    setActiveTabState(parsed.activeTab);
    setFocusHint(parsed.focusHint ?? null);
    setDisplayState(parsed.display);
    displayRef.current = parsed.display;
  }, [activeTabState, applyFiltersState, currentSearch, isRouteActive]);

  useEffect(() => {
    if (!isRouteActive) return;
    const skipWrite = skipNextUrlWriteRef.current;
    skipNextUrlWriteRef.current = false;
    if (skipWrite || !apiKeyResolutionSettled) return;
    const nextState = { activeTab: activeTabState, filters, display: displayState };
    const nextParams = buildUsageAnalyticsSearchParams(nextState);
    const nextSearch = nextParams.toString();
    if (nextSearch === currentSearch) {
      return;
    }
    pendingWrittenSearchRef.current.add(nextSearch);
    if (pendingWrittenSearchRef.current.size > 16) {
      const oldest = pendingWrittenSearchRef.current.values().next().value;
      if (oldest !== undefined) pendingWrittenSearchRef.current.delete(oldest);
    }
    setSearchParams(nextParams, { replace: true });
  }, [
    activeTabState,
    apiKeyResolutionSettled,
    currentSearch,
    displayState,
    filters,
    isRouteActive,
    setSearchParams,
  ]);

  useEffect(() => {
    if (!isRouteActive) return;
    if (!apiKeyIdParam) {
      setAppliedApiKeyId('');
      setFailedApiKeyId('');
      const current = filtersRef.current;
      const hasStickySentinel =
        current.apiKeyHash === INVALID_API_KEY_SENTINEL ||
        Boolean(current.apiKeyHashes?.includes(INVALID_API_KEY_SENTINEL));
      if (current.apiKeyId || hasStickySentinel) {
        applyFiltersState({
          ...current,
          apiKeyId: '',
          apiKeyHashes: undefined,
          apiKeyHash: hasStickySentinel ? 'all' : current.apiKeyHash,
        });
      }
      return;
    }
    if (appliedApiKeyId === apiKeyIdParam) {
      setFailedApiKeyId('');
      const current = filtersRef.current;
      const missingResolvedHashes =
        current.apiKeyId === apiKeyIdParam &&
        !(Array.isArray(current.apiKeyHashes) && current.apiKeyHashes.length > 0);
      if (!missingResolvedHashes) {
        return;
      }
    }
    const aliasList = Array.isArray(apiKeyAliases) ? apiKeyAliases : [];
    const aliasesReady = apiKeyAliasesLoaded === true || aliasList.length > 0;
    const hasExplicitTab = Boolean(effectiveSearchParams.get('tab')?.trim());
    if (!aliasesReady) {
      if (apiKeyAliasesError !== true) return;
      setFailedApiKeyId(apiKeyIdParam);
      const current = filtersRef.current;
      if (
        current.apiKeyId !== apiKeyIdParam ||
        current.apiKeyHash !== INVALID_API_KEY_SENTINEL
      ) {
        applyFiltersState({
          ...current,
          apiKeyHash: INVALID_API_KEY_SENTINEL,
          apiKeyHashes: [INVALID_API_KEY_SENTINEL],
          apiKeyId: apiKeyIdParam,
        });
      }
      if (!hasExplicitTab) {
        setActiveTabState('insights');
        setFocusHint('apiKeys');
      }
      setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
      setSelectedHeatmapCell(null);
      return;
    }

    setFailedApiKeyId('');
    const matchingEntries = aliasList.filter(
      (entry) => readString(entry.apiKeyId) === apiKeyIdParam && Boolean(readString(entry.apiKeyHash))
    );
    const matchingHashes = Array.from(
      new Set(
        matchingEntries
          .map((entry) => getSelectableApiKeyHash(entry.apiKeyHash))
          .filter((hash): hash is string => Boolean(hash))
      )
    );
    setAppliedApiKeyId(apiKeyIdParam);
    if (matchingHashes.length === 0) {
      applyFiltersState({
        ...filtersRef.current,
        apiKeyHash: INVALID_API_KEY_SENTINEL,
        apiKeyHashes: [INVALID_API_KEY_SENTINEL],
        apiKeyId: apiKeyIdParam,
      });
      if (!hasExplicitTab) {
        setActiveTabState('insights');
        setFocusHint('apiKeys');
      }
      setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
      setSelectedHeatmapCell(null);
      return;
    }
    const lifecycleRank = (lifecycle?: string) =>
      lifecycle === 'active'
        ? 0
        : lifecycle &&
            lifecycle !== 'rotated' &&
            lifecycle !== 'superseded' &&
            lifecycle !== 'missing'
          ? 1
          : lifecycle === 'missing'
            ? 2
            : lifecycle === 'rotated'
              ? 3
              : 4;
    const preferredEntry = [...matchingEntries].sort(
      (left, right) =>
        lifecycleRank(left.lifecycle) - lifecycleRank(right.lifecycle) ||
        (right.updatedAtMs ?? 0) - (left.updatedAtMs ?? 0)
    )[0];
    const primaryHash =
      getSelectableApiKeyHash(preferredEntry?.apiKeyHash) || matchingHashes[0] || 'all';
    applyFiltersState({
      ...filtersRef.current,
      apiKeyHash: primaryHash,
      apiKeyHashes: matchingHashes,
      apiKeyId: apiKeyIdParam,
    });
    if (!hasExplicitTab) {
      setActiveTabState('insights');
      setFocusHint('apiKeys');
    }
    setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
    setSelectedHeatmapCell(null);
  }, [
    apiKeyAliases,
    apiKeyAliasesError,
    apiKeyAliasesLoaded,
    apiKeyIdParam,
    appliedApiKeyId,
    applyFiltersState,
    effectiveSearchParams,
    isRouteActive,
  ]);

  const setActiveTab = useCallback((tab: UsageAnalyticsTab) => {
    setActiveTabState(tab);
    setFocusHint(null);
    writeUsageAnalyticsUiState({ activeTab: tab });
  }, []);

  const clearFocusHint = useCallback(() => {
    setFocusHint(null);
  }, []);

  const setMetric = useCallback(
    (metric: UsageCubeMetricKey) => {
      updateDisplayState({ metric });
    },
    [updateDisplayState]
  );

  const setGroupBy = useCallback(
    (groupBy: UsageCubeGroupBy) => {
      updateDisplayState({ groupBy });
    },
    [updateDisplayState]
  );

  const setCompare = useCallback(
    (compare: boolean) => {
      updateDisplayState({ compare });
    },
    [updateDisplayState]
  );

  const setAnatomyScope = useCallback(
    (anatomyScope: UsageTokenAnatomyScope) => {
      updateDisplayState({ anatomyScope });
    },
    [updateDisplayState]
  );

  const setKeyComparisonView = useCallback(
    (keyComparisonView: UsageKeyComparisonView) => {
      updateDisplayState({ keyComparisonView });
    },
    [updateDisplayState]
  );

  const setHeatmapMetric = useCallback(
    (heatmapMetric: UsageHeatmapMetricKey) => {
      updateDisplayState({ heatmapMetric });
    },
    [updateDisplayState]
  );

  const setHeatmapScaleMode = useCallback(
    (heatmapScaleMode: UsageHeatmapScaleMode) => {
      updateDisplayState({ heatmapScaleMode });
    },
    [updateDisplayState]
  );

  const setAdvancedOpen = useCallback(
    (advancedOpen: boolean) => {
      updateDisplayState({ advancedOpen });
    },
    [updateDisplayState]
  );

  const setTpsMode = useCallback(
    (tpsMode: AnalyticsTpsMode) => {
      updateDisplayState({ tpsMode });
    },
    [updateDisplayState]
  );

  const setPerfDimension = useCallback(
    (perfDimension: AnalyticsTelemetryDimension) => {
      updateDisplayState({ perfDimension });
    },
    [updateDisplayState]
  );

  const setPerfView = useCallback(
    (perfView: UsagePerformanceView) => {
      updateDisplayState({ perfView });
    },
    [updateDisplayState]
  );

  const debouncedSearchQuery = useDebounce(
    filters.searchQuery.trim(),
    USAGE_SEARCH_DEBOUNCE_MS
  );
  const bounds = useMemo(() => getUsageRangeBounds(filters, clockNowMs), [clockNowMs, filters]);
  const presentationRangeScopeKey = getUsagePresentationRangeScopeKey(filters, bounds);
  const resolvedGranularity = useMemo(
    () => resolveUsageGranularity(filters, clockNowMs),
    [clockNowMs, filters]
  );
  const isSentinelBlocked = useMemo(
    () =>
      filters.apiKeyHash === INVALID_API_KEY_SENTINEL ||
      Boolean(filters.apiKeyHashes?.includes(INVALID_API_KEY_SENTINEL)),
    [filters.apiKeyHash, filters.apiKeyHashes]
  );

  const cubeServerFilters = useMemo(
    () => buildUsageAnalyticsCubeServerFilters(filters),
    [filters]
  );
  const clientsServerFilters = useMemo(
    () => buildUsageAnalyticsClientsServerFilters(filters, credentialDisplayContext),
    [credentialDisplayContext, filters]
  );
  const telemetryServerFilters = useMemo(
    () => buildUsageAnalyticsTelemetryFilters(filters, credentialDisplayContext),
    [credentialDisplayContext, filters]
  );
  const canFetchAnalytics =
    !awaitingApiKeyIdResolution && !apiKeyResolutionFailed && !isSentinelBlocked && bounds !== null;
  const analyticsSecurityScopeKey = JSON.stringify([
    filters.apiKeyId ?? '',
    filters.apiKeyHash,
    filters.apiKeyHashes ?? [],
  ]);
  // Only hard-purge cached analytics data across explicit apiKeyId / unmatched-sentinel
  // boundaries; interactive multi-key filter toggles stay within the same admin scope and
  // transition smoothly via keepPreviousData without blanking the page to skeletons.
  const querySecurityScopeKey = JSON.stringify([
    filters.apiKeyId ?? '',
    isSentinelBlocked ? INVALID_API_KEY_SENTINEL : '',
  ]);
  const requestedCubeCompareMode: AnalyticsCubeCompareMode | undefined =
    filters.timeRange === 'today'
      ? 'same_time_previous_day'
      : filters.timeRange === 'this_week'
        ? 'same_time_previous_week'
        : undefined;

  const cubeScopeKey = useMemo(
    () =>
      JSON.stringify({
        endpoint: 'cube',
        presentationRangeScopeKey,
        granularity: filters.granularity,
        compareMode: requestedCubeCompareMode ?? 'previous_span',
        timezone: browserTimeZone,
        filters: cubeServerFilters,
      }),
    [
      browserTimeZone,
      cubeServerFilters,
      filters.granularity,
      presentationRangeScopeKey,
      requestedCubeCompareMode,
    ]
  );

  const cubeQuery = useMonitoringAnalyticsCube({
    fromMs: canFetchAnalytics ? bounds?.fromMs : undefined,
    toMs: canFetchAnalytics ? bounds?.toMs : undefined,
    timezone: browserTimeZone,
    granularity: filters.granularity,
    compareMode: requestedCubeCompareMode,
    includeComparison: true,
    filters: cubeServerFilters,
    dataScopeKey: cubeScopeKey,
    enabled: canFetchAnalytics,
    paused: routePaused || activeTabState !== 'insights',
    keepPreviousData: true,
    securityScopeKey: querySecurityScopeKey,
    allowWhenDisabled: true,
  });

  const clientsScopeKey = useMemo(
    () =>
      JSON.stringify({
        endpoint: 'clients',
        presentationRangeScopeKey,
        filters: clientsServerFilters,
      }),
    [clientsServerFilters, presentationRangeScopeKey]
  );

  const clientsQuery = useMonitoringAnalyticsClients({
    fromMs: canFetchAnalytics ? bounds?.fromMs : undefined,
    toMs: canFetchAnalytics ? bounds?.toMs : undefined,
    filters: clientsServerFilters,
    dataScopeKey: clientsScopeKey,
    enabled: canFetchAnalytics,
    paused: routePaused || activeTabState !== 'insights',
    keepPreviousData: true,
    securityScopeKey: querySecurityScopeKey,
    allowWhenDisabled: true,
  });

  const telemetryScopeKey = useMemo(
    () =>
      JSON.stringify({
        endpoint: 'telemetry',
        presentationRangeScopeKey,
        granularity: filters.granularity,
        timezone: browserTimeZone,
        tpsMode: displayState.tpsMode,
        dimension: displayState.perfDimension,
        searchQuery: debouncedSearchQuery,
        filters: telemetryServerFilters,
      }),
    [
      browserTimeZone,
      debouncedSearchQuery,
      displayState.perfDimension,
      displayState.tpsMode,
      filters.granularity,
      presentationRangeScopeKey,
      telemetryServerFilters,
    ]
  );

  const telemetryQuery = useMonitoringAnalyticsTelemetry({
    fromMs: canFetchAnalytics ? bounds?.fromMs : undefined,
    toMs: canFetchAnalytics ? bounds?.toMs : undefined,
    timezone: browserTimeZone,
    granularity: filters.granularity,
    tpsMode: displayState.tpsMode,
    dimension: displayState.perfDimension,
    searchQuery: debouncedSearchQuery,
    filters: telemetryServerFilters,
    dataScopeKey: telemetryScopeKey,
    enabled: canFetchAnalytics,
    paused: routePaused || activeTabState !== 'performance',
    keepPreviousData: true,
    securityScopeKey: querySecurityScopeKey,
    allowWhenDisabled: true,
  });
  const heatmapRangeContext = useMemo(
    () => buildUsageHeatmapRangeContext(bounds, language || 'en-US', browserTimeZone),
    [bounds, browserTimeZone, language]
  );
  const heatmapDateOptions = useMemo(
    () => buildUsageHeatmapCellDateOptions(heatmapRangeContext, selectedHeatmapCell),
    [heatmapRangeContext, selectedHeatmapCell]
  );
  const selectedHeatmapDate = useMemo<UsageHeatmapDateOption | null>(
    () =>
      selectedHeatmapDateKey === USAGE_HEATMAP_ALL_DATES_KEY
        ? null
        : (heatmapDateOptions.find((option) => option.key === selectedHeatmapDateKey) ?? null),
    [heatmapDateOptions, selectedHeatmapDateKey]
  );
  const activeHeatmapDateKey = selectedHeatmapDate
    ? selectedHeatmapDateKey
    : USAGE_HEATMAP_ALL_DATES_KEY;

  const heatmapFilters = useMemo(
    () =>
      buildUsageAnalyticsFilters({
        ...filters,
        apiKeyHash: getSelectableApiKeyHash(filters.apiKeyHash) || 'all',
      }),
    [filters]
  );
  const heatmapInclude = useMemo(
    () => buildUsageAnalyticsInclude('rhythm', resolvedGranularity),
    [resolvedGranularity]
  );
  const heatmapDataScopeKey = useMemo(
    () =>
      JSON.stringify({
        activeTab: 'rhythm',
        presentationRangeScopeKey,
        filters: heatmapFilters,
        granularity: resolvedGranularity,
        searchQuery: debouncedSearchQuery,
      }),
    [debouncedSearchQuery, heatmapFilters, presentationRangeScopeKey, resolvedGranularity]
  );
  const heatmapQuery = useMonitoringAnalytics({
    fromMs: canFetchAnalytics && activeTabState === 'rhythm' ? bounds?.fromMs : undefined,
    toMs: canFetchAnalytics && activeTabState === 'rhythm' ? bounds?.toMs : undefined,
    nowMs: clockNowMs,
    dataScopeKey: heatmapDataScopeKey,
    searchQuery: debouncedSearchQuery,
    filters: heatmapFilters,
    include: heatmapInclude,
    throttleMs: 0,
    allowWhenDisabled: true,
    paused: routePaused || activeTabState !== 'rhythm',
    keepPreviousData: true,
    securityScopeKey: querySecurityScopeKey,
  });

  const heatmapDateInclude = useMemo(
    () => ({
      granularity: 'hour' as const,
      heatmap: true,
    }),
    []
  );
  const heatmapDateDataScopeKey = useMemo(
    () =>
      JSON.stringify({
        date: selectedHeatmapDate
          ? {
              fromMs: selectedHeatmapDate.fromMs,
              key: selectedHeatmapDate.key,
              toMs: selectedHeatmapDate.toMs,
            }
          : null,
        filters: heatmapFilters,
        searchQuery: debouncedSearchQuery,
      }),
    [debouncedSearchQuery, heatmapFilters, selectedHeatmapDate]
  );
  const heatmapDateQuery = useMonitoringAnalytics({
    fromMs:
      canFetchAnalytics && activeTabState === 'rhythm' ? selectedHeatmapDate?.fromMs : undefined,
    toMs:
      canFetchAnalytics && activeTabState === 'rhythm' ? selectedHeatmapDate?.toMs : undefined,
    nowMs: clockNowMs,
    dataScopeKey: heatmapDateDataScopeKey,
    searchQuery: debouncedSearchQuery,
    filters: heatmapFilters,
    include: heatmapDateInclude,
    throttleMs: 0,
    allowWhenDisabled: true,
    paused: routePaused || activeTabState !== 'rhythm',
    securityScopeKey: querySecurityScopeKey,
  });

  const cubeData = !canFetchAnalytics ? null : cubeQuery.data;
  const clientsData: AnalyticsClientsResponse | null = !canFetchAnalytics
    ? null
    : clientsQuery.data;
  const telemetryData: AnalyticsTelemetryResponse | null = !canFetchAnalytics
    ? null
    : telemetryQuery.data;

  // Keep the last settled API key filter aligned with retained cubeData during in-flight
  // multi-key switches so switching from key A to key B does not flash false zeros before
  // the new server-scoped cube response lands.
  const settledCubeApiKeyRef = useRef<{
    apiKeyHash: string;
    apiKeyHashes?: string[];
  }>({
    apiKeyHash: filters.apiKeyHash,
    apiKeyHashes: filters.apiKeyHashes,
  });
  if (!cubeQuery.dataStale || !cubeData) {
    settledCubeApiKeyRef.current = {
      apiKeyHash: filters.apiKeyHash,
      apiKeyHashes: filters.apiKeyHashes,
    };
  }
  const effectiveCubeApiKeyHash =
    cubeQuery.dataStale && cubeData
      ? settledCubeApiKeyRef.current.apiKeyHash
      : filters.apiKeyHash;
  const effectiveCubeApiKeyHashes =
    cubeQuery.dataStale && cubeData
      ? settledCubeApiKeyRef.current.apiKeyHashes
      : filters.apiKeyHashes;

  const activeCubeFilters = useMemo<CubeInteractiveFilters>(
    () => ({
      model: filters.model,
      provider: filters.provider,
      apiKeyHash: effectiveCubeApiKeyHash,
      apiKeyHashes: effectiveCubeApiKeyHashes,
      credential: filters.credential,
      status: filters.status,
      searchQuery: debouncedSearchQuery,
    }),
    [
      debouncedSearchQuery,
      effectiveCubeApiKeyHash,
      effectiveCubeApiKeyHashes,
      filters.credential,
      filters.model,
      filters.provider,
      filters.status,
    ]
  );
  const isCubeFiltered = useMemo(
    () =>
      hasActiveCubeDimensionFilters(activeCubeFilters) ||
      isActiveSelectValue(filters.clientCategory) ||
      isActiveSelectValue(filters.authFile) ||
      filters.minLatencyMs !== 'all' ||
      filters.cacheStatus !== 'all',
    [
      activeCubeFilters,
      filters.authFile,
      filters.cacheStatus,
      filters.clientCategory,
      filters.minLatencyMs,
    ]
  );
  const isCubeDimensionFiltered = useMemo(
    () => hasActiveCubeDimensionFilters(activeCubeFilters),
    [activeCubeFilters]
  );

  const filteredCubeRows = useMemo(
    () =>
      !canFetchAnalytics
        ? []
        : filterCubeRows(cubeData, activeCubeFilters, apiKeyDisplayMap, credentialDisplayContext),
    [activeCubeFilters, apiKeyDisplayMap, canFetchAnalytics, credentialDisplayContext, cubeData]
  );

  const headlineMetrics = useMemo(
    () =>
      computeHeadlineMetrics(
        filteredCubeRows,
        cubeData?.pricing,
        cubeData?.comparison,
        isCubeDimensionFiltered
      ),
    [cubeData?.comparison, cubeData?.pricing, filteredCubeRows, isCubeDimensionFiltered]
  );

  const cubeSettled = Boolean(cubeData && !cubeQuery.loading && !cubeQuery.dataStale);
  const effectiveMetric: UsageCubeMetricKey =
    cubeSettled &&
    (headlineMetrics.pricingUnavailable || headlineMetrics.pricedCalls === 0) &&
    displayState.metric === 'cost'
      ? 'tokens'
      : displayState.metric;

  const tokenAnatomy = useMemo(() => computeTokenAnatomy(filteredCubeRows), [filteredCubeRows]);

  const trendComparisonPricingUnavailable = Boolean(
    cubeData?.comparison &&
      (cubeData.comparison.pricing?.pricing_unavailable ||
        cubeData.comparison.metrics?.cost_usd?.kind === 'unavailable' ||
        ((cubeData.comparison.pricing?.total_requests ?? 0) > 0 &&
          (cubeData.comparison.pricing?.priced_requests ?? 0) === 0))
  );

  const trendSeries = useMemo(
    () =>
      computeTrendSeries(
        filteredCubeRows,
        cubeData?.dims ?? EMPTY_CUBE_DIMS,
        effectiveMetric,
        displayState.groupBy,
        6,
        displayState.compare &&
          !(effectiveMetric === 'cost' && trendComparisonPricingUnavailable)
          ? cubeData?.comparison?.series
          : null,
        {
          granularity: cubeData?.window.granularity ?? resolvedGranularity,
          windowFromMs: cubeData?.window.from_ms ?? bounds?.fromMs,
          windowToMs: cubeData?.window.to_ms ?? bounds?.toMs,
          timezone: cubeData?.window.timezone || browserTimeZone || undefined,
          isFiltered: isCubeDimensionFiltered,
          apiKeyDisplayMap,
          credentialDisplayContext,
          totalLabel,
          otherLabel,
        }
      ),
    [
      apiKeyDisplayMap,
      bounds?.fromMs,
      browserTimeZone,
      bounds?.toMs,
      credentialDisplayContext,
      cubeData?.comparison?.series,
      cubeData?.dims,
      cubeData?.window.from_ms,
      cubeData?.window.granularity,
      cubeData?.window.to_ms,
      cubeData?.window.timezone,
      displayState.compare,
      displayState.groupBy,
      effectiveMetric,
      filteredCubeRows,
      isCubeDimensionFiltered,
      otherLabel,
      resolvedGranularity,
      totalLabel,
      trendComparisonPricingUnavailable,
    ]
  );

  const latencyTrendSeries = useMemo(
    () =>
      computeTrendSeries(
        filteredCubeRows,
        cubeData?.dims ?? EMPTY_CUBE_DIMS,
        'latency',
        displayState.groupBy,
        6,
        displayState.compare ? cubeData?.comparison?.series : null,
        {
          granularity: cubeData?.window.granularity ?? resolvedGranularity,
          windowFromMs: cubeData?.window.from_ms ?? bounds?.fromMs,
          windowToMs: cubeData?.window.to_ms ?? bounds?.toMs,
          timezone: cubeData?.window.timezone || browserTimeZone || undefined,
          isFiltered: isCubeDimensionFiltered,
          apiKeyDisplayMap,
          credentialDisplayContext,
          totalLabel,
          otherLabel,
        }
      ),
    [
      apiKeyDisplayMap,
      bounds?.fromMs,
      browserTimeZone,
      bounds?.toMs,
      credentialDisplayContext,
      cubeData?.comparison?.series,
      cubeData?.dims,
      cubeData?.window.from_ms,
      cubeData?.window.granularity,
      cubeData?.window.to_ms,
      cubeData?.window.timezone,
      displayState.compare,
      displayState.groupBy,
      filteredCubeRows,
      isCubeDimensionFiltered,
      otherLabel,
      resolvedGranularity,
      totalLabel,
    ]
  );

  const rankings = useMemo(
    () =>
      computeEntityRankings(
        filteredCubeRows,
        cubeData?.dims ?? EMPTY_CUBE_DIMS,
        apiKeyDisplayMap,
        credentialDisplayContext
      ),
    [apiKeyDisplayMap, credentialDisplayContext, cubeData?.dims, filteredCubeRows]
  );

  const keyModelComposition = useMemo(
    () =>
      computeKeyModelComposition(
        filteredCubeRows,
        cubeData?.dims ?? EMPTY_CUBE_DIMS,
        8,
        6,
        apiKeyDisplayMap,
        otherLabel,
        headlineMetrics.pricingUnavailable
      ),
    [
      apiKeyDisplayMap,
      cubeData?.dims,
      filteredCubeRows,
      headlineMetrics.pricingUnavailable,
      otherLabel,
    ]
  );

  const sankeyFlow = useMemo(
    () =>
      computeSankeyFlow(
        filteredCubeRows,
        cubeData?.dims ?? EMPTY_CUBE_DIMS,
        effectiveMetric,
        8,
        apiKeyDisplayMap,
        otherLabel
      ),
    [apiKeyDisplayMap, cubeData?.dims, effectiveMetric, filteredCubeRows, otherLabel]
  );

  const facetOptions = useMemo(
    () => extractFacetOptions(cubeData, apiKeyDisplayMap, credentialDisplayContext),
    [apiKeyDisplayMap, credentialDisplayContext, cubeData]
  );

  // Rhythm / Heatmap adaption
  const heatmapResponseData = !canFetchAnalytics ? null : heatmapQuery.data;
  const summary = useMemo(
    () => buildUsageSummary(heatmapResponseData?.summary),
    [heatmapResponseData?.summary]
  );

  const heatmapDateData =
    !canFetchAnalytics || heatmapDateQuery.dataStale ? null : heatmapDateQuery.data;
  const heatmapFirstStoredMs = useMemo(() => {
    const candidate = selectedHeatmapDate
      ? heatmapDateData?.first_stored_ms ?? heatmapResponseData?.first_stored_ms
      : heatmapResponseData?.first_stored_ms;
    return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > 0
      ? candidate
      : null;
  }, [heatmapDateData?.first_stored_ms, heatmapResponseData?.first_stored_ms, selectedHeatmapDate]);
  const heatmapPoints = useMemo<UsageHeatmapPoint[]>(
    () =>
      heatmapResponseData?.heatmap && heatmapResponseData.heatmap.length > 0
        ? buildUsageHeatmap(heatmapResponseData.heatmap, apiKeyDisplayMap, {
            rangeContext: heatmapRangeContext,
            firstStoredMs: heatmapFirstStoredMs,
          })
        : [],
    [apiKeyDisplayMap, heatmapFirstStoredMs, heatmapRangeContext, heatmapResponseData?.heatmap]
  );
  const heatmapDatePoints = useMemo<UsageHeatmapPoint[]>(
    () => buildUsageHeatmap(heatmapDateData?.heatmap ?? [], apiKeyDisplayMap),
    [apiKeyDisplayMap, heatmapDateData?.heatmap]
  );
  const heatmapDateRefreshing = Boolean(
    selectedHeatmapDate &&
      (heatmapDateQuery.loading ||
        heatmapDateQuery.dataStale ||
        (!heatmapDateQuery.data && !heatmapDateQuery.error))
  );
  const heatmapDetail = useMemo(() => {
    const source = selectedHeatmapDate
      ? heatmapDateRefreshing
        ? []
        : heatmapDatePoints
      : heatmapPoints;
    return buildUsageHeatmapCellDetail(
      source,
      selectedHeatmapCell,
      displayState.heatmapMetric
    );
  }, [
    displayState.heatmapMetric,
    heatmapDatePoints,
    heatmapDateRefreshing,
    heatmapPoints,
    selectedHeatmapCell,
    selectedHeatmapDate,
  ]);
  const heatmapHighlights = useMemo(
    () => buildUsageHeatmapHighlights(heatmapPoints),
    [heatmapPoints]
  );

  const heatmapPricingUnavailable = Boolean(
    heatmapResponseData?.coverage?.pricing_unavailable
  );
  const heatmapDateCoverage = selectedHeatmapDate ? (heatmapDateData?.coverage ?? null) : null;
  const heatmapDetailPricingUnavailable = selectedHeatmapDate
    ? Boolean(heatmapDateCoverage?.pricing_unavailable)
    : heatmapPricingUnavailable;

  const setFilters = useCallback(
    (patch: Partial<UsageAnalyticsFiltersState>) => {
      const current = filtersRef.current;
      const isSentinelReselect =
        patch.apiKeyHash === INVALID_API_KEY_SENTINEL && patch.apiKeyHashes === undefined;
      const shouldClearApiKeyGroup =
        (patch.apiKeyHash !== undefined || patch.apiKeyHashes !== undefined) &&
        !isSentinelReselect;
      if (shouldClearApiKeyGroup) {
        setAppliedApiKeyId(apiKeyIdParam);
        setFailedApiKeyId('');
      }
      let next: UsageAnalyticsFiltersState;
      if (isSentinelReselect) {
        if (current.apiKeyId) {
          next = {
            ...current,
            ...patch,
            apiKeyHash: current.apiKeyHash,
            apiKeyHashes: current.apiKeyHashes,
            apiKeyId: current.apiKeyId,
          };
        } else {
          next = {
            ...current,
            ...patch,
            apiKeyHash: 'all',
            apiKeyHashes: undefined,
            apiKeyId: undefined,
          };
        }
      } else {
        next = {
          ...current,
          ...patch,
          ...(shouldClearApiKeyGroup
            ? { apiKeyHashes: patch.apiKeyHashes, apiKeyId: undefined }
            : {}),
          ...(patch.apiKeyHash === undefined
            ? {}
            : { apiKeyHash: getSelectableApiKeyHash(patch.apiKeyHash) || 'all' }),
        };
      }
      applyFiltersState(next);
      writeUsageAnalyticsUiState({ activeTab: activeTabState, filters: next });
      if (!isSentinelReselect) {
        setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
        setSelectedHeatmapCell(null);
      }
    },
    [activeTabState, apiKeyIdParam, applyFiltersState]
  );

  const resetFilters = useCallback(() => {
    setAppliedApiKeyId(apiKeyIdParam);
    setFailedApiKeyId('');
    setFocusHint(null);
    applyFiltersState(USAGE_ANALYTICS_DEFAULT_FILTERS);
    writeUsageAnalyticsUiState({
      activeTab: activeTabState,
      filters: { ...USAGE_ANALYTICS_DEFAULT_FILTERS, apiKeyHashes: undefined, apiKeyId: undefined },
    });
    setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
    setSelectedHeatmapCell(null);
  }, [activeTabState, apiKeyIdParam, applyFiltersState]);

  const clearFilter = useCallback(
    (key: UsageSelectedFilterKey) => {
      if (key === 'apiKeyHash') {
        setAppliedApiKeyId(apiKeyIdParam);
        setFailedApiKeyId('');
      }
      const next: UsageAnalyticsFiltersState = {
        ...filtersRef.current,
        [key]: 'all',
        ...(key === 'apiKeyHash' ? { apiKeyHashes: undefined, apiKeyId: undefined } : {}),
      };
      applyFiltersState(next);
      writeUsageAnalyticsUiState({ activeTab: activeTabState, filters: next });
      setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
      setSelectedHeatmapCell(null);
    },
    [activeTabState, apiKeyIdParam, applyFiltersState]
  );

  const toggleFilterDimension = useCallback(
    (
      key: 'model' | 'provider' | 'apiKeyHash' | 'credential' | 'clientCategory',
      value: string
    ) => {
      const current = filtersRef.current;
      if (key === 'apiKeyHash') {
        const selectable = getSelectableApiKeyHash(value);
        if (!selectable) return;
        const nextHash = (current.apiKeyHashes?.length ?? 0) > 1
          ? selectable
          : toggleSelectFilter(current.apiKeyHash, selectable);
        setFilters({ apiKeyHash: nextHash });
        return;
      }
      if (key === 'provider') {
        const normalized = value.trim() ? normalizeLowerSelectValue(value) : '';
        if (!normalized) return;
        setFilters({
          provider: toggleSelectFilter(normalizeLowerSelectValue(current.provider), normalized),
        });
        return;
      }
      const trimmed = value.trim();
      if (!trimmed) return;
      setFilters({
        [key]: toggleSelectFilter(current[key], trimmed),
      } as Partial<UsageAnalyticsFiltersState>);
    },
    [setFilters]
  );

  const selectHeatmapCell = useCallback((cell: UsageHeatmapCellSelection | null) => {
    setSelectedHeatmapCell(cell);
    setSelectedHeatmapDateKey(USAGE_HEATMAP_ALL_DATES_KEY);
  }, []);

  const selectHeatmapDate = useCallback((key: string) => {
    setSelectedHeatmapDateKey(key || USAGE_HEATMAP_ALL_DATES_KEY);
  }, []);

  const refresh = useCallback(() => {
    setClockNowMs(Date.now());
    setRefreshNonce((prev) => prev + 1);
    void loadApiKeyAliases();
    void loadMonitoringMeta();
  }, [loadApiKeyAliases, loadMonitoringMeta]);

  useEffect(() => {
    if (!isRouteActive || isReactivating) {
      return;
    }
    if (refreshNonce === 0 || refreshNonce === handledRefreshNonceRef.current) {
      return;
    }
    handledRefreshNonceRef.current = refreshNonce;
    if (activeTabState === 'insights') {
      void cubeQuery.refresh({ force: true });
      void clientsQuery.refresh({ force: true });
    } else if (activeTabState === 'performance') {
      void telemetryQuery.refresh({ force: true });
    } else if (activeTabState === 'rhythm') {
      void heatmapQuery.refresh({ force: true });
      if (selectedHeatmapDate) {
        void heatmapDateQuery.refresh({ force: true });
      }
    }
  }, [
    activeTabState,
    clientsQuery,
    cubeQuery,
    heatmapDateQuery,
    heatmapQuery,
    isReactivating,
    isRouteActive,
    refreshNonce,
    selectedHeatmapDate,
    telemetryQuery,
  ]);

  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;
  useEffect(() => {
    const wasActive = wasRouteActiveRef.current;
    wasRouteActiveRef.current = isRouteActive;
    if (!wasActive && isRouteActive) {
      refreshRef.current();
    }
  }, [isRouteActive]);

  const activeQuery =
    activeTabState === 'rhythm'
      ? heatmapQuery
      : activeTabState === 'performance'
        ? telemetryQuery
        : cubeQuery;
  const cubeDataStale = canFetchAnalytics ? cubeQuery.dataStale : false;
  const telemetryDataStale = canFetchAnalytics ? telemetryQuery.dataStale : false;
  const heatmapDataStale = canFetchAnalytics ? heatmapQuery.dataStale : false;
  const activeDataStale =
    activeTabState === 'insights'
      ? cubeDataStale
      : activeTabState === 'performance'
        ? telemetryDataStale
        : heatmapDataStale;
  const isTransitioning =
    activeTabState === 'insights'
      ? cubeQuery.isTransitioning
      : activeTabState === 'performance'
        ? telemetryQuery.isTransitioning
        : heatmapQuery.isTransitioning;
  const cubeCompareMode: AnalyticsCubeCompareMode =
    cubeData?.comparison?.compare_mode ?? 'previous_span';
  const activeCoverage =
    activeTabState === 'rhythm'
      ? (heatmapResponseData?.coverage ?? null)
      : activeTabState === 'performance'
        ? (telemetryData?.coverage.analytics_coverage ??
          (!cubeQuery.dataStale ? cubeData?.coverage : null) ??
          null)
        : (cubeData?.coverage ??
            (!telemetryQuery.dataStale ? telemetryData?.coverage.analytics_coverage : null) ??
            null);
  const pricingUnavailable =
    activeTabState === 'rhythm'
      ? heatmapPricingUnavailable
      : headlineMetrics.pricingUnavailable;
  const comparisonPricingUnavailable =
    activeTabState === 'rhythm'
      ? Boolean(heatmapResponseData?.coverage?.comparison_pricing_unavailable)
      : trendComparisonPricingUnavailable;

  return {
    activeTab: activeTabState,
    setActiveTab,
    focusHint,
    clearFocusHint,
    filters,
    setFilters,
    resetFilters,
    clearFilter,
    toggleFilterDimension,
    metric: displayState.metric,
    effectiveMetric,
    setMetric,
    groupBy: displayState.groupBy,
    setGroupBy,
    compare: displayState.compare,
    setCompare,
    anatomyScope: displayState.anatomyScope,
    setAnatomyScope,
    keyComparisonView: displayState.keyComparisonView,
    setKeyComparisonView,
    heatmapMetric: displayState.heatmapMetric,
    setHeatmapMetric,
    heatmapScaleMode: displayState.heatmapScaleMode,
    setHeatmapScaleMode,
    advancedOpen: displayState.advancedOpen,
    setAdvancedOpen,
    tpsMode: displayState.tpsMode,
    setTpsMode,
    perfDimension: displayState.perfDimension,
    setPerfDimension,
    perfView: displayState.perfView,
    setPerfView,
    bounds,
    resolvedGranularity,
    browserTimeZone,
    loading:
      activeTabState === 'performance'
        ? cubeQuery.loading || telemetryQuery.loading
        : activeQuery.loading,
    isTransitioning,
    cubeDataStale,
    telemetryDataStale,
    heatmapDataStale,
    activeDataStale,
    analyticsSecurityScopeKey,
    clientsLoading: clientsQuery.loading,
    telemetryLoading: telemetryQuery.loading,
    apiKeyResolutionFailed,
    error:
      (activeTabState === 'rhythm'
        ? heatmapQuery.error
        : activeTabState === 'insights'
          ? cubeQuery.error
          : '') || monitoringMetaError,
    clientsError: clientsQuery.error,
    telemetryError: telemetryQuery.error,
    enabled: activeQuery.enabled,
    unavailableReason:
      activeTabState === 'performance'
        ? cubeQuery.unavailableReason || telemetryQuery.unavailableReason
        : activeQuery.unavailableReason,
    lastRefreshedAt:
      activeTabState === 'performance'
        ? (telemetryQuery.lastRefreshedAt ?? cubeQuery.lastRefreshedAt)
        : activeQuery.lastRefreshedAt,
    refresh,
    apiKeyDisplayMap,
    credentialDisplayContext,
    authFiles,
    coverage: activeCoverage,
    pricingUnavailable,
    comparisonPricingUnavailable,
    isCubeFiltered,
    isCubeDimensionFiltered,
    cube: cubeData,
    cubeCompareMode,
    cubeSource: cubeData?.source ?? null,
    cubeCoarsened: Boolean(cubeData?.window.coarsened),
    cubeResolvedGranularity: cubeData?.window.granularity ?? resolvedGranularity,
    cubeFirstStoredMs: cubeData?.window.first_stored_ms ?? null,
    filteredCubeRows,
    headlineMetrics,
    tokenAnatomy,
    trendSeries,
    latencyTrendSeries,
    rankings,
    keyModelComposition,
    sankeyFlow,
    facetOptions,
    summary,
    clientsData,
    telemetryData,
    heatmap: heatmapPoints,
    heatmapLoaded: Boolean(heatmapResponseData),
    heatmapFirstStoredMs,
    heatmapRangeContext,
    heatmapDateOptions,
    selectedHeatmapDateKey: activeHeatmapDateKey,
    selectHeatmapDate,
    heatmapDateLoading: heatmapDateRefreshing,
    heatmapDateLoaded: Boolean(heatmapDateData),
    heatmapDateError: selectedHeatmapDate ? heatmapDateQuery.error : '',
    heatmapDateCoverage,
    heatmapDetailPricingUnavailable,
    selectedHeatmapCell,
    selectHeatmapCell,
    heatmapDetail,
    heatmapHighlights,
    filterOptions: heatmapResponseData?.filter_options,
  };
}
