import {
  useCallback,
  useDeferredValue,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import {
  buildRealtimeMonitorRows,
  getRangeBounds,
  type MonitoringAccountRow,
  type MonitoringCustomTimeRange,
  type MonitoringStatusTone,
  type MonitoringTimeRange,
  useMonitoringData,
} from '@/features/monitoring/hooks/useMonitoringData';
import {
  DEFAULT_ACCOUNT_SORT,
  ACCOUNT_OVERVIEW_CARD_PAGE_SIZE_OPTIONS,
  ACCOUNT_OVERVIEW_TABLE_PAGE_SIZE_OPTIONS,
  buildEmptyMonitoringStatusData,
  buildMonitoringAccountAuthStateMap,
  buildMonitoringAccountStatusDataMap,
  normalizeAccountOverviewPageSize,
  resolveMonitoringStatusRangeBounds,
  shouldClampAccountOverviewPage,
  shouldResetAccountOverviewPage,
  sortAccountRows,
  readAccountOverviewUiState,
  resolveMonitoringAccountFocusAction,
  writeAccountOverviewUiState,
  type AccountDisplayMode,
  type AccountOverviewPageResetState,
  type AccountSortKey,
  type AccountSortState,
  type MonitoringAccountOverviewMode,
} from '@/features/monitoring/accountOverviewState';
import {
  buildMonitoringAccountQuotaTargetsByRowId,
  matchesMonitoringQuotaProviderMutation,
  type MonitoringAccountQuotaTarget,
} from '@/features/monitoring/accountOverviewQuotaTargets';
import {
  AccountExpandedDetails,
  AccountOverviewCard,
} from '@/features/monitoring/components/AccountOverviewCard';
import {
  AccountOverviewPanel,
  AccountOverviewPanelActions,
} from '@/features/monitoring/components/AccountOverviewPanel';
import {
  ApiKeySummaryPanel,
  ApiKeySummaryPanelActions,
} from '@/features/monitoring/components/ApiKeySummaryPanel';
import { MonitoringDataPanel } from '@/features/monitoring/components/MonitoringDataPanel';
import { MonitoringActionBar } from '@/features/monitoring/components/MonitoringActionBar';
import { MonitoringDatabaseMaintenanceHint } from '@/features/monitoring/components/MonitoringDatabaseMaintenanceHint';
import { MonitoringFiltersPanel } from '@/features/monitoring/components/MonitoringFiltersPanel';
import { UsageImportProgressModal } from '@/features/monitoring/components/UsageImportProgressModal';
import { UsageCoverageWarning } from '@/components/usage/UsageCoverageWarning';
import {
  formatDateTimeLocalInput,
  getLocalDayStartMs,
  parseDateTimeLocalInput,
  type UsageTimeRangeBounds,
  type UsageVisibleTimeRange,
} from '@/components/usage/timeRangePresets';
import { PageControlBar } from '@/components/common/PageControlBar';
import { usePageTransitionLayer } from '@/components/common/PageTransitionLayer';
import { useIsRouteActive } from '@/router/routeActivity';
import {
  isDatabaseMaintenanceExecutionActive,
  useDatabaseMaintenance,
} from '@/components/common/useDatabaseMaintenance';
import { EmptyState } from '@/components/ui/EmptyState';
import { WorkspaceTableSkeleton } from '@/components/ui/Skeleton';
import {
  MonitoringStatusHeader,
  MonitoringStatusSummary,
} from '@/features/monitoring/components/MonitoringStatusHeader';
import { MonitoringSummarySection } from '@/features/monitoring/components/MonitoringSummarySection';
import type { MonitoringTab } from '@/features/monitoring/components/MonitoringTabsBar';
import {
  RealtimeEventsPanel,
  RealtimeEventsPanelActions,
} from '@/features/monitoring/components/RealtimeEventsPanel';
import { type AccountQuotaState } from '@/features/monitoring/components/accountOverviewPresentation';
import {
  ANTIGRAVITY_CONFIG,
  CLAUDE_CONFIG,
  CODEX_CONFIG,
  KIMI_CONFIG,
  XAI_CONFIG,
  invalidateGenericQuotaRefresh,
  refreshQuotaWithConfig,
  refreshGenericPluginQuota,
  type QuotaConfig,
  type QuotaRefreshResult,
  type QuotaSetter,
} from '@/components/quota';
import {
  buildAccountOptions,
  buildAccountOverviewColumns,
  buildAccountSortOptions,
  buildApiKeyOptionsFromRows,
  buildApiKeyOverviewColumns,
  buildAuthFilesByAuthIndex,
  buildAccountQuotaErrorEntry,
  buildAccountQuotaEntryFromProviderState,
  buildAccountQuotaRefreshFailureEntry,
  buildCachedAccountQuotaEntry,
  buildObservedCodexAccountQuotaEntry,
  buildChannelOptionsFromValues,
  buildMonitoringInitialStateFromQuery,
  buildModelOptionsFromValues,
  buildPaginationState,
  buildPrimarySummaryCards,
  buildProviderOptionsFromValues,
  buildRealtimeLogRows,
  buildSecondarySummaryCards,
  buildStatusOptions,
  formatAccountOverviewScopeText,
  isUsageImportFile,
  mergeSharedAccountQuotaState,
  mergeObservedAccountQuotaState,
  parseMonitoringDrilldownScope,
  updateMonitoringAccountQuotaStateByRowId,
  type FocusSnapshot,
  type MonitoringProviderQuotaState,
  type MonitoringQuotaStores,
  type StatusFilter,
} from '@/features/monitoring/model/monitoringCenterPageModel';
import { resolveMonitoringDimensionCounts } from '@/features/monitoring/model/monitoringAnalyticsModel';
import { useUsageData } from '@/entities/monitoring';
import { useHeaderSnapshotsLoader } from '@/features/monitoring/hooks/useHeaderSnapshotsLoader';
import {
  isUsageImportCancelledError,
  isUsageImportPausedError,
  type UsageImportProgress,
} from '@/services/usageImportSession';
import {
  normalizeMonitoringApiKeyHashes,
  readMonitoringCenterUiState,
  writeMonitoringCenterUiState,
  type MonitoringCenterUiState,
  type MonitoringDataTab,
} from '@/features/monitoring/monitoringCenterUiState';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useInterval } from '@/hooks/useInterval';
import { useRequestMonitoringAvailability } from '@/hooks/useRequestMonitoringAvailability';
import { useRequestMonitoringSwitch } from '@/hooks/useRequestMonitoringSwitch';
import { configurationText as workspaceText } from '@/i18n/configurationWorkspace';
import { isFileLogsAvailable } from '@/features/logs/logFeatureAvailability';
import { useAuthStore, useConfigStore, useNotificationStore, useQuotaStore } from '@/stores';
import { usePluginCatalogStore } from '@/stores/usePluginCatalogStore';
import { useUsageHeaderSnapshotStore } from '@/stores/useUsageHeaderSnapshotStore';
import { useAccountCredentialMutationRevisionStore } from '@/stores/useAccountCredentialMutationRevisionStore';
import { createCodexInspectionConnectionFingerprint } from '@/features/monitoring/codexInspection';
import type { StatusBarData } from '@/utils/recentRequests';
import { downloadBlob } from '@/utils/download';
import { sha256Hex } from '@/utils/apiKeyHash';
import { formatCompactNumber } from '@/utils/usage';
import {
  buildProviderCredentialTaskPlan,
  createKeyedSerialTaskQueue,
  runProviderCredentialTaskPlan,
} from '@/utils/quota/providerRefreshScheduler';
import {
  buildUsageHeaderSnapshotLookup,
  filterFreshUsageHeaderQuotaSnapshots,
  getHighConfidenceUsageHeaderSnapshotForAuthFile,
} from '@/utils/usageHeaderSnapshots';
import {
  getCredentialScopedQuotaState,
  getGenericQuotaBindingSignature,
  getQuotaCredentialStoreKey,
  getScopedGenericQuotaState,
  resolveGenericQuotaBinding,
} from '@/utils/quota/credentialScope';
import { buildSourceInfoMap, buildSourceProviderStateMap } from '@/utils/sourceResolver';
import styles from './MonitoringCenterPage.module.scss';

export { AccountExpandedDetails, AccountOverviewCard };

const MAX_CONCURRENT_ACCOUNT_QUOTA_PROVIDERS = 3;
const MAX_CONCURRENT_ACCOUNT_QUOTA_REQUESTS_PER_PROVIDER = 1;
const DATABASE_MAINTENANCE_LONG_RANGE_MS = 7 * 24 * 60 * 60 * 1000;
const CREDENTIAL_MUTATION_COVERAGE_RETRY_DELAYS_MS = [0, 1_000, 2_000, 4_000, 8_000] as const;

type MonitoringQuotaRefreshResult = {
  status: 'success' | 'error';
  state: MonitoringProviderQuotaState;
  error?: string;
};

const EMPTY_STATUS_BAR_DATA: StatusBarData = {
  blocks: [],
  blockDetails: [],
  successRate: 100,
  totalSuccess: 0,
  totalFailure: 0,
};

const shortLabel = (t: TFunction, shortKey: string, fallbackKey: string) => {
  const fallback = t(fallbackKey);
  const label = t(shortKey, { defaultValue: fallback });
  return label === shortKey ? fallback : label;
};

type PersistedMonitoringUiField = keyof MonitoringCenterUiState;

const MONITORING_DATA_TAB_SET = new Set<string>(['realtime', 'accounts', 'apiKeys']);

const resolveMonitoringUrlOverrides = (search: string): Set<PersistedMonitoringUiField> => {
  const overridden = new Set<PersistedMonitoringUiField>();
  const params = new URLSearchParams(search);
  const { range, isAnalyticsDrilldown } = parseMonitoringDrilldownScope(params);
  const tab = params.get('tab')?.trim();
  const model = params.get('model')?.trim();
  const hasApiKeyHashesParam = params.has('api_key_hashes');
  const apiKeyHash = (params.get('api_key_hash') ?? params.get('apiKey'))?.trim();
  const apiKeyId = params.get('apiKeyId')?.trim();
  const status = params.get('status')?.trim();
  const provider = params.get('provider')?.trim();
  const account = params.get('account')?.trim();
  const channel = params.get('channel')?.trim();
  const searchQuery = params.get('search')?.trim();
  const headerTraceId = params.get('header_trace_id')?.trim();
  const hasStructuredScopeFilter = Boolean(
    params.get('auth_file')?.trim() ||
    params.get('auth_index')?.trim() ||
    params.get('client_category')?.trim() ||
    params.get('fail_code')?.trim() ||
    params.get('project_id')?.trim() ||
    params.get('request_type')?.trim() ||
    params.get('min_latency_ms')?.trim() ||
    params.get('cache_status')?.trim() ||
    headerTraceId
  );

  if (
    (tab && MONITORING_DATA_TAB_SET.has(tab)) ||
    isAnalyticsDrilldown ||
    model ||
    hasApiKeyHashesParam ||
    apiKeyHash ||
    apiKeyId ||
    status ||
    provider ||
    account ||
    channel ||
    searchQuery ||
    hasStructuredScopeFilter
  ) {
    overridden.add('activeDataTab');
  }
  if (range) {
    overridden.add('timeRange');
    overridden.add('customStartInput');
    overridden.add('customEndInput');
  }
  // A drilldown clears omitted filters too. Those temporary defaults belong to
  // the link until the user explicitly edits the corresponding field.
  if (isAnalyticsDrilldown || account) overridden.add('selectedAccount');
  if (isAnalyticsDrilldown || model) overridden.add('selectedModel');
  if (isAnalyticsDrilldown || provider) overridden.add('selectedProvider');
  if (isAnalyticsDrilldown || channel) overridden.add('selectedChannel');
  if (isAnalyticsDrilldown || hasApiKeyHashesParam || apiKeyHash || apiKeyId) {
    overridden.add('selectedApiKeyHash');
    overridden.add('selectedApiKeyHashes');
  }
  if (isAnalyticsDrilldown || status === 'success' || status === 'failed' || status === 'all') {
    overridden.add('selectedStatus');
  }
  if (isAnalyticsDrilldown || searchQuery) overridden.add('searchInput');
  if (isAnalyticsDrilldown || headerTraceId) overridden.add('selectedHeaderTraceId');
  return overridden;
};

const parseMonitoringDrilldownFilters = (search: string) => {
  const params = new URLSearchParams(search);
  const minLatencyMs = Number(params.get('min_latency_ms'));
  return {
    authFile: params.get('auth_file')?.trim() || '',
    authIndex: params.get('auth_index')?.trim() || '',
    clientCategory: params.get('client_category')?.trim() || '',
    failCode: params.get('fail_code')?.trim() || '',
    projectId: params.get('project_id')?.trim() || '',
    requestType: params.get('request_type')?.trim() || '',
    minLatencyMs: Number.isFinite(minLatencyMs) && minLatencyMs > 0 ? minLatencyMs : undefined,
    cacheStatus: params.get('cache_status')?.trim() || '',
  };
};

export function MonitoringCenterPage() {
  const { t, i18n } = useTranslation();
  const {
    status: managerStatus,
    bannerCollapsed: maintenanceBannerCollapsed = false,
    canControl: canControlMaintenance = false,
    actionPending: maintenanceActionPending = false,
    setBannerCollapsed: setMaintenanceBannerCollapsed,
    runMaintenance,
  } = useDatabaseMaintenance();
  const location = useLocation();
  const navigate = useNavigate();
  const config = useConfigStore((state) => state.config);
  const fetchConfig = useConfigStore((state) => state.fetchConfig);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const quotaRequestScope = useMemo(() => ({ apiBase, managementKey }), [apiBase, managementKey]);
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const requestMonitoringAvailability = useRequestMonitoringAvailability();
  const requestMonitoringSwitch = useRequestMonitoringSwitch();
  const connectionFingerprint = useMemo(
    () => createCodexInspectionConnectionFingerprint(apiBase, managementKey),
    [apiBase, managementKey]
  );
  const credentialMutationRevisions = useAccountCredentialMutationRevisionStore(
    (state) => state.events
  );
  const accountQuotaContextKey = useMemo(
    () =>
      JSON.stringify({
        apiBase,
        managementKey,
        serviceBase: requestMonitoringAvailability.serviceBase,
      }),
    [apiBase, managementKey, requestMonitoringAvailability.serviceBase]
  );
  const isRouteActive = useIsRouteActive();
  const pageTransitionLayer = usePageTransitionLayer();
  const isCurrentLayer =
    (pageTransitionLayer
      ? (pageTransitionLayer.isCurrentLayer ?? pageTransitionLayer.status === 'current')
      : true) && isRouteActive;
  const initialAccountOverviewUiState = useRef(readAccountOverviewUiState());
  const persistedUiStateBaselineRef = useRef<MonitoringCenterUiState>(readMonitoringCenterUiState());
  const urlOverriddenFieldsRef = useRef<Set<PersistedMonitoringUiField>>(
    resolveMonitoringUrlOverrides(location.search)
  );
  const hasUserMutatedMonitoringUiRef = useRef(false);
  const initialMonitoringCenterUiState = useRef(
    buildMonitoringInitialStateFromQuery(location.search, persistedUiStateBaselineRef.current)
  );
  const lastAppliedSearchRef = useRef(location.search);
  const initialMonitoringDrilldownFilters = useRef(
    parseMonitoringDrilldownFilters(location.search)
  );
  const [timeRange, setTimeRange] = useState<MonitoringTimeRange>(
    initialMonitoringCenterUiState.current.timeRange
  );
  const databaseMaintenance = managerStatus?.databaseMaintenance;
  const maintenanceExecution = databaseMaintenance?.execution;
  const maintenanceActive = isDatabaseMaintenanceExecutionActive(maintenanceExecution);
  const monitoringMaintenanceWarning =
    databaseMaintenance?.performanceDegraded === true &&
    !maintenanceActive &&
    maintenanceBannerCollapsed;
  const [customStartInput, setCustomStartInput] = useState(
    () =>
      initialMonitoringCenterUiState.current.customStartInput ||
      formatDateTimeLocalInput(getLocalDayStartMs(Date.now()))
  );
  const [customEndInput, setCustomEndInput] = useState(
    () => initialMonitoringCenterUiState.current.customEndInput || formatDateTimeLocalInput(Date.now())
  );
  const [searchInput, setSearchInput] = useState(
    () => initialMonitoringCenterUiState.current.searchInput
  );
  const [autoRefreshMs, setAutoRefreshMs] = useState(
    () => initialMonitoringCenterUiState.current.autoRefreshMs
  );
  const [documentVisible, setDocumentVisible] = useState(
    () => typeof document === 'undefined' || document.visibilityState !== 'hidden'
  );
  const headerSnapshots = useUsageHeaderSnapshotStore((state) => state.items);
  const headerSnapshotGeneratedAtMs = useUsageHeaderSnapshotStore((state) => state.generatedAtMs);
  const antigravityQuota = useQuotaStore((state) => state.antigravityQuota);
  const claudeQuota = useQuotaStore((state) => state.claudeQuota);
  const codexQuota = useQuotaStore((state) => state.codexQuota);
  const kimiQuota = useQuotaStore((state) => state.kimiQuota);
  const xaiQuota = useQuotaStore((state) => state.xaiQuota);
  const genericQuota = useQuotaStore((state) => state.genericQuota);
  const sharedQuotaStores = useMemo<MonitoringQuotaStores>(
    () => ({
      antigravityQuota,
      claudeQuota,
      codexQuota,
      kimiQuota,
      xaiQuota,
      genericQuota,
    }),
    [antigravityQuota, claudeQuota, codexQuota, kimiQuota, xaiQuota, genericQuota]
  );
  const setAntigravityQuota = useQuotaStore((state) => state.setAntigravityQuota);
  const setClaudeQuota = useQuotaStore((state) => state.setClaudeQuota);
  const setCodexQuota = useQuotaStore((state) => state.setCodexQuota);
  const setKimiQuota = useQuotaStore((state) => state.setKimiQuota);
  const setXaiQuota = useQuotaStore((state) => state.setXaiQuota);
  const setGenericQuota = useQuotaStore((state) => state.setGenericQuota);
  const [selectedAccount, setSelectedAccount] = useState(
    () => initialMonitoringCenterUiState.current.selectedAccount
  );
  const [selectedProvider, setSelectedProvider] = useState(
    () => initialMonitoringCenterUiState.current.selectedProvider
  );
  const [selectedModel, setSelectedModel] = useState(
    () => initialMonitoringCenterUiState.current.selectedModel
  );
  const [selectedChannel, setSelectedChannel] = useState(
    () => initialMonitoringCenterUiState.current.selectedChannel
  );
  const [selectedApiKeyHash, setSelectedApiKeyHash] = useState(
    () => initialMonitoringCenterUiState.current.selectedApiKeyHash
  );
  const [selectedApiKeyHashes, setSelectedApiKeyHashes] = useState<string[]>(
    () => initialMonitoringCenterUiState.current.selectedApiKeyHashes ?? []
  );
  const [selectedHeaderTraceId, setSelectedHeaderTraceId] = useState(
    () => initialMonitoringCenterUiState.current.selectedHeaderTraceId
  );
  const [selectedStatus, setSelectedStatus] = useState<StatusFilter>(
    () => initialMonitoringCenterUiState.current.selectedStatus
  );
  const [drilldownAuthFile, setDrilldownAuthFile] = useState(
    () => initialMonitoringDrilldownFilters.current.authFile
  );
  const [drilldownAuthIndex, setDrilldownAuthIndex] = useState(
    () => initialMonitoringDrilldownFilters.current.authIndex
  );
  const [drilldownClientCategory, setDrilldownClientCategory] = useState(
    () => initialMonitoringDrilldownFilters.current.clientCategory
  );
  const [drilldownFailCode, setDrilldownFailCode] = useState(
    () => initialMonitoringDrilldownFilters.current.failCode
  );
  const [drilldownProjectId, setDrilldownProjectId] = useState(
    () => initialMonitoringDrilldownFilters.current.projectId
  );
  const [drilldownRequestType, setDrilldownRequestType] = useState(
    () => initialMonitoringDrilldownFilters.current.requestType
  );
  const [drilldownMinLatencyMs, setDrilldownMinLatencyMs] = useState(
    () => initialMonitoringDrilldownFilters.current.minLatencyMs
  );
  const [drilldownCacheStatus, setDrilldownCacheStatus] = useState(
    () => initialMonitoringDrilldownFilters.current.cacheStatus
  );
  const [expandedAccounts, setExpandedAccounts] = useState<Record<string, boolean>>({});
  const [expandedApiKeys, setExpandedApiKeys] = useState<Record<string, boolean>>({});
  const [focusedAccountId, setFocusedAccountId] = useState<string | null>(null);
  const [usageExporting, setUsageExporting] = useState(false);
  const [usageImporting, setUsageImporting] = useState(false);
  const [usageImportCancelling, setUsageImportCancelling] = useState(false);
  const [usageImportTask, setUsageImportTask] = useState<{
    file: File;
    progress: UsageImportProgress;
  } | null>(null);
  const [accountQuotaStatesByRowId, setAccountQuotaStatesByRowId] = useState<
    Record<string, AccountQuotaState>
  >({});
  const [activeDataTab, setActiveDataTab] = useState<MonitoringDataTab>(
    initialMonitoringCenterUiState.current.activeDataTab
  );
  const [accountOverviewMode, setAccountOverviewMode] = useState<MonitoringAccountOverviewMode>(
    initialAccountOverviewUiState.current.mode
  );
  const [accountDisplayMode, setAccountDisplayMode] = useState<AccountDisplayMode>(
    initialAccountOverviewUiState.current.accountDisplayMode
  );
  const [accountSort, setAccountSort] = useState<AccountSortState>(
    initialAccountOverviewUiState.current.sort
  );
  const [accountPageByMode, setAccountPageByMode] = useState(() => ({
    table: 1,
    card: initialAccountOverviewUiState.current.cardPagination.page,
  }));
  const [accountPageSizeByMode, setAccountPageSizeByMode] = useState(() => ({
    table: initialAccountOverviewUiState.current.tablePageSize,
    card: initialAccountOverviewUiState.current.cardPagination.pageSize,
  }));
  const [apiKeyPage, setApiKeyPage] = useState(1);
  const [apiKeyPageSize, setApiKeyPageSize] = useState<number>(
    initialMonitoringCenterUiState.current.apiKeyPageSize
  );
  const [realtimePage, setRealtimePage] = useState(1);
  const [realtimePageSize, setRealtimePageSize] = useState(
    initialMonitoringCenterUiState.current.realtimePageSize
  );
  const focusSnapshotRef = useRef<FocusSnapshot | null>(null);
  const previousAccountPageResetStateRef = useRef<AccountOverviewPageResetState | null>(null);
  const accountQuotaStatesByRowIdRef = useRef<Record<string, AccountQuotaState>>({});
  const accountQuotaRequestIdsByRowIdRef = useRef<Record<string, number>>({});
  const accountQuotaMutationRevisionsByRowIdRef = useRef<Record<string, number>>({});
  const accountQuotaContextGenerationRef = useRef(0);
  const accountQuotaContextKeyRef = useRef(accountQuotaContextKey);
  const [accountQuotaRefreshQueue] = useState(() => createKeyedSerialTaskQueue());
  const requestedCredentialMutationRevisionsRef = useRef<Record<string, number>>({});
  const coveredCredentialMutationRevisionsRef = useRef<Record<string, number>>({});
  const queuedCredentialMutationProvidersRef = useRef<Set<string>>(new Set());
  const credentialMutationRefreshPromiseRef = useRef<Promise<void> | null>(null);
  const credentialMutationRefreshGenerationRef = useRef(0);
  const [credentialMutationRefreshKick, setCredentialMutationRefreshKick] = useState(0);
  const [pendingCredentialMutationProviders, setPendingCredentialMutationProviders] = useState<
    string[]
  >([]);
  const usageImportInputRef = useRef<HTMLInputElement | null>(null);
  const usageImportAbortRef = useRef<AbortController | null>(null);
  const usageImportCancelPendingRef = useRef(false);
  const usageImportRunIDRef = useRef(0);
  const deferredSearch = useDeferredValue(searchInput);
  const deferredSearchApiKeyHash = useMemo(() => sha256Hex(deferredSearch), [deferredSearch]);
  const accountPage =
    accountOverviewMode === 'card' ? accountPageByMode.card : accountPageByMode.table;
  const accountPageSize =
    accountOverviewMode === 'card' ? accountPageSizeByMode.card : accountPageSizeByMode.table;
  const customStartMs = useMemo(
    () => parseDateTimeLocalInput(customStartInput),
    [customStartInput]
  );
  const customEndMs = useMemo(() => parseDateTimeLocalInput(customEndInput), [customEndInput]);
  const customTimeRange = useMemo<MonitoringCustomTimeRange | null>(() => {
    if (
      timeRange !== 'custom' ||
      customStartMs === null ||
      customEndMs === null ||
      customStartMs >= customEndMs
    ) {
      return null;
    }
    return {
      startMs: customStartMs,
      endMs: customEndMs,
    };
  }, [customEndMs, customStartMs, timeRange]);
  const monitoringMaintenanceLongRange = useMemo(() => {
    if (timeRange === 'this_month') return true;
    if (timeRange !== 'this_week' && timeRange !== 'custom') return false;
    const nowMs = Date.now();
    const bounds = getRangeBounds(timeRange, nowMs, customTimeRange);
    return Boolean(bounds && bounds.endMs - bounds.startMs >= DATABASE_MAINTENANCE_LONG_RANGE_MS);
  }, [customTimeRange, timeRange]);

  const {
    loading: usageLoading,
    error: usageError,
    modelPrices,
    reloadModelPrices,
    apiKeyAliases,
    apiKeyAliasesLoaded,
    apiKeyAliasesError,
    loadApiKeyAliases,
    exportUsage,
    importUsage,
    cancelUsageImport,
  } = useUsageData({ loadUsageEvents: false });

  const apiKeyIdParam = useMemo(
    () => new URLSearchParams(location.search).get('apiKeyId')?.trim() || '',
    [location.search]
  );
  const [appliedApiKeyId, setAppliedApiKeyId] = useState('');
  const [scopedApiKeySelection, setScopedApiKeySelection] = useState<{
    apiKeyId: string;
    primaryHash: string;
    hashes: string[];
  } | null>(null);

  const markPersistedMonitoringFieldsMutated = useCallback(
    (...fields: PersistedMonitoringUiField[]) => {
      hasUserMutatedMonitoringUiRef.current = true;
      for (const field of fields) {
        urlOverriddenFieldsRef.current.delete(field);
      }
    },
    []
  );

  const stripQueryParams = useCallback(
    (...keys: string[]) => {
      const params = new URLSearchParams(location.search);
      let changed = false;
      for (const key of keys) {
        if (!params.has(key)) continue;
        params.delete(key);
        changed = true;
      }
      if (!changed) return;
      const nextQuery = params.toString();
      const nextSearch = nextQuery ? `?${nextQuery}` : '';
      lastAppliedSearchRef.current = nextSearch;
      navigate({ pathname: location.pathname, search: nextSearch }, { replace: true });
    },
    [location.pathname, location.search, navigate]
  );

  const replaceApiKeyHashesQueryParam = useCallback(
    (hashes: readonly string[]) => {
      const params = new URLSearchParams(location.search);
      const before = params.toString();
      params.delete('apiKeyId');
      params.delete('api_key_hash');
      params.delete('apiKey');
      params.delete('api_key_hashes');
      hashes.forEach((hash) => params.append('api_key_hashes', hash));
      const nextQuery = params.toString();
      if (nextQuery === before) return;
      const nextSearch = nextQuery ? `?${nextQuery}` : '';
      lastAppliedSearchRef.current = nextSearch;
      navigate({ pathname: location.pathname, search: nextSearch }, { replace: true });
    },
    [location.pathname, location.search, navigate]
  );

  const applyMonitoringUrlState = useCallback((search: string) => {
    const nextUiState = buildMonitoringInitialStateFromQuery(
      search,
      persistedUiStateBaselineRef.current
    );
    const nextDrilldown = parseMonitoringDrilldownFilters(search);
    urlOverriddenFieldsRef.current = resolveMonitoringUrlOverrides(search);
    hasUserMutatedMonitoringUiRef.current = false;
    focusSnapshotRef.current = null;
    setFocusedAccountId(null);
    setTimeRange(nextUiState.timeRange);
    setCustomStartInput(
      nextUiState.customStartInput || formatDateTimeLocalInput(getLocalDayStartMs(Date.now()))
    );
    setCustomEndInput(nextUiState.customEndInput || formatDateTimeLocalInput(Date.now()));
    setSearchInput(nextUiState.searchInput);
    setSelectedAccount(nextUiState.selectedAccount);
    setSelectedProvider(nextUiState.selectedProvider);
    setSelectedModel(nextUiState.selectedModel);
    setSelectedChannel(nextUiState.selectedChannel);
    setAppliedApiKeyId('');
    setScopedApiKeySelection(null);
    setSelectedApiKeyHash(nextUiState.selectedApiKeyHash);
    setSelectedApiKeyHashes(nextUiState.selectedApiKeyHashes ?? []);
    setSelectedHeaderTraceId(nextUiState.selectedHeaderTraceId);
    setSelectedStatus(nextUiState.selectedStatus);
    setActiveDataTab(nextUiState.activeDataTab);
    setDrilldownAuthFile(nextDrilldown.authFile);
    setDrilldownAuthIndex(nextDrilldown.authIndex);
    setDrilldownClientCategory(nextDrilldown.clientCategory);
    setDrilldownFailCode(nextDrilldown.failCode);
    setDrilldownProjectId(nextDrilldown.projectId);
    setDrilldownRequestType(nextDrilldown.requestType);
    setDrilldownMinLatencyMs(nextDrilldown.minLatencyMs);
    setDrilldownCacheStatus(nextDrilldown.cacheStatus);
    setRealtimePage(1);
  }, []);

  useEffect(() => {
    if (!isRouteActive || location.search === lastAppliedSearchRef.current) {
      return;
    }
    lastAppliedSearchRef.current = location.search;
    applyMonitoringUrlState(location.search);
  }, [applyMonitoringUrlState, isRouteActive, location.search]);

  useEffect(() => {
    if (!apiKeyIdParam) {
      setAppliedApiKeyId('');
      setScopedApiKeySelection(null);
      return;
    }
    if (appliedApiKeyId === apiKeyIdParam) return;
    const aliasList = Array.isArray(apiKeyAliases) ? apiKeyAliases : [];
    const aliasesReady = apiKeyAliasesLoaded === true || aliasList.length > 0;
    if (!aliasesReady) return;

    const matchingEntries = aliasList.filter(
      (entry) => entry.apiKeyId?.trim() === apiKeyIdParam && Boolean(entry.apiKeyHash?.trim())
    );
    const matchingHashes = Array.from(
      new Set(
        matchingEntries
          .map((entry) => entry.apiKeyHash?.trim().toLowerCase() || '')
          .filter((hash) => Boolean(hash) && hash !== 'all' && hash !== '__no_matching_api_key_id__')
      )
    );
    const explicitTabParam = new URLSearchParams(location.search).get('tab')?.trim() || '';
    const hasExplicitTab = MONITORING_DATA_TAB_SET.has(explicitTabParam);
    setAppliedApiKeyId(apiKeyIdParam);
    if (matchingHashes.length === 0) {
      const unmatchedHash = '__no_matching_api_key_id__';
      urlOverriddenFieldsRef.current.add('selectedApiKeyHash');
      if (!hasExplicitTab) {
        urlOverriddenFieldsRef.current.add('activeDataTab');
        setActiveDataTab('realtime');
      }
      setScopedApiKeySelection({
        apiKeyId: apiKeyIdParam,
        primaryHash: unmatchedHash,
        hashes: [unmatchedHash],
      });
      setSelectedApiKeyHashes([]);
      setSelectedApiKeyHash(unmatchedHash);
      setRealtimePage(1);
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
    const preferredCandidate = preferredEntry?.apiKeyHash?.trim().toLowerCase() || '';
    const targetHash =
      preferredCandidate &&
      preferredCandidate !== 'all' &&
      preferredCandidate !== '__no_matching_api_key_id__'
        ? preferredCandidate
        : matchingHashes[0];
    urlOverriddenFieldsRef.current.add('selectedApiKeyHash');
    if (!hasExplicitTab) {
      urlOverriddenFieldsRef.current.add('activeDataTab');
      setActiveDataTab('realtime');
    }
    setScopedApiKeySelection({
      apiKeyId: apiKeyIdParam,
      primaryHash: targetHash,
      hashes: matchingHashes.length > 0 ? matchingHashes : [targetHash],
    });
    setSelectedApiKeyHashes([]);
    setSelectedApiKeyHash(targetHash);
    setRealtimePage(1);
  }, [apiKeyAliases, apiKeyAliasesLoaded, apiKeyIdParam, appliedApiKeyId, location.search]);

  const apiKeyIdResolutionFailed =
    Boolean(apiKeyIdParam) &&
    appliedApiKeyId !== apiKeyIdParam &&
    apiKeyAliasesError === true;
  const awaitingApiKeyIdResolution =
    Boolean(apiKeyIdParam) &&
    appliedApiKeyId !== apiKeyIdParam &&
    apiKeyAliasesError !== true;
  const activeScopedApiKeyHashes =
    scopedApiKeySelection && selectedApiKeyHash === scopedApiKeySelection.primaryHash
      ? scopedApiKeySelection.hashes
      : selectedApiKeyHashes.length > 0
        ? selectedApiKeyHashes
        : undefined;

  const monitoringScopeFilters = useMemo(
    () => ({
      account: selectedAccount,
      provider: selectedProvider,
      authFile: drilldownAuthFile || undefined,
      authIndex: drilldownAuthIndex || undefined,
      clientCategory: drilldownClientCategory || undefined,
      failCode: drilldownFailCode || undefined,
      projectId: drilldownProjectId || undefined,
      requestType: drilldownRequestType || undefined,
      minLatencyMs: drilldownMinLatencyMs,
      cacheStatus: drilldownCacheStatus || undefined,
      model: selectedModel,
      channel: selectedChannel,
      apiKeyHash: selectedApiKeyHash,
      apiKeyHashes: activeScopedApiKeyHashes,
      headerTraceId: selectedHeaderTraceId,
      status: selectedStatus,
    }),
    [
      activeScopedApiKeyHashes,
      drilldownAuthFile,
      drilldownAuthIndex,
      drilldownCacheStatus,
      drilldownClientCategory,
      drilldownFailCode,
      drilldownMinLatencyMs,
      drilldownProjectId,
      drilldownRequestType,
      selectedAccount,
      selectedApiKeyHash,
      selectedChannel,
      selectedHeaderTraceId,
      selectedModel,
      selectedProvider,
      selectedStatus,
    ]
  );

  const isMonitoringActive =
    isCurrentLayer && documentVisible && connectionStatus === 'connected';
  const {
    loading: monitoringLoading,
    error: monitoringError,
    authFiles,
    summary: monitoringSummary,
    accountRows: monitoringAccountRows,
    apiKeyRows: monitoringApiKeyRows,
    coverage: monitoringCoverage,
    apiKeyDisplayMap: monitoringApiKeyDisplayMap,
    filterOptions: monitoringFilterOptions,
    filteredRows,
    eventsHasMore,
    eventsLoadingMore,
    eventsRetentionLimited,
    eventsTotalCount,
    eventsLoadedCount,
    lastRefreshedAt: monitoringLastRefreshedAt,
    isTransitioningScope: monitoringScopeTransitioning,
    analyticsInvalidated: monitoringAnalyticsInvalidated,
    analyticsError: monitoringAnalyticsError,
    hasPresentationSnapshot: hasMonitoringPresentationSnapshot,
    refreshMeta,
    refreshInvalidatedAnalytics,
    loadMoreEvents,
  } = useMonitoringData({
    config,
    connectionScopeKey: connectionFingerprint,
    modelPrices,
    apiKeyAliases,
    timeRange,
    customTimeRange,
    searchQuery: deferredSearch,
    searchApiKeyHash: deferredSearchApiKeyHash,
    scopeFilters: monitoringScopeFilters,
    activeDataTab,
    language: i18n.language,
    suspendAnalytics: awaitingApiKeyIdResolution || apiKeyIdResolutionFailed,
    paused: !isMonitoringActive,
  });

  const loadHeaderSnapshots = useHeaderSnapshotsLoader({
    serviceBase: requestMonitoringAvailability.serviceBase,
    managementKey,
  });

  useEffect(() => {
    if (!isCurrentLayer || connectionStatus !== 'connected' || config !== null) {
      return;
    }
    if (typeof fetchConfig !== 'function') {
      return;
    }
    fetchConfig().catch(() => {
      // ignore transient config load failure; monitoring data still renders
    });
  }, [config, connectionFingerprint, connectionStatus, fetchConfig, isCurrentLayer]);

  useLayoutEffect(() => {
    if (accountQuotaContextKeyRef.current === accountQuotaContextKey) return;
    accountQuotaContextKeyRef.current = accountQuotaContextKey;
    accountQuotaContextGenerationRef.current += 1;
    accountQuotaRequestIdsByRowIdRef.current = {};
    accountQuotaMutationRevisionsByRowIdRef.current = {};
    accountQuotaStatesByRowIdRef.current = {};
    credentialMutationRefreshGenerationRef.current += 1;
    credentialMutationRefreshPromiseRef.current = null;
    requestedCredentialMutationRevisionsRef.current = {};
    coveredCredentialMutationRevisionsRef.current = {};
    queuedCredentialMutationProvidersRef.current.clear();
    setCredentialMutationRefreshKick(0);
    setAccountQuotaStatesByRowId((current) => (Object.keys(current).length === 0 ? current : {}));
    setPendingCredentialMutationProviders([]);
  }, [accountQuotaContextKey]);

  useEffect(
    () => () => {
      accountQuotaContextGenerationRef.current += 1;
      accountQuotaRequestIdsByRowIdRef.current = {};
      credentialMutationRefreshGenerationRef.current += 1;
      credentialMutationRefreshPromiseRef.current = null;
    },
    []
  );

  const lastAutoRefreshAtRef = useRef<number | null>(null);
  const previousCurrentLayerRef = useRef(isCurrentLayer);
  const previousMonitoringActiveRef = useRef(isMonitoringActive);

  const refreshAll = useCallback(
    async (options?: { includeModelPrices?: boolean }) => {
      const includeModelPrices = options?.includeModelPrices ?? true;
      lastAutoRefreshAtRef.current = Date.now();
      const [, metaPayload] = await Promise.all([
        loadApiKeyAliases(),
        refreshMeta(false),
        loadHeaderSnapshots(),
        ...(includeModelPrices ? [reloadModelPrices?.({ silent: true }) ?? Promise.resolve()] : []),
      ]);
      if (!metaPayload?.authFilesLoaded) return;
      const hasUncoveredRevision = Object.entries(
        requestedCredentialMutationRevisionsRef.current
      ).some(
        ([key, revision]) => revision > (coveredCredentialMutationRevisionsRef.current[key] ?? 0)
      );
      if (hasUncoveredRevision && !credentialMutationRefreshPromiseRef.current) {
        setCredentialMutationRefreshKick((current) => current + 1);
      }
    },
    [loadApiKeyAliases, loadHeaderSnapshots, refreshMeta, reloadModelPrices]
  );

  const handleManualRefreshAll = useCallback(async () => {
    await refreshAll({ includeModelPrices: true });
  }, [refreshAll]);

  useEffect(() => {
    if (!isCurrentLayer || !connectionFingerprint) return;
    let hasNewRevision = false;
    Object.entries(credentialMutationRevisions).forEach(([key, event]) => {
      if (event.connectionFingerprint !== connectionFingerprint) return;
      if ((requestedCredentialMutationRevisionsRef.current[key] ?? 0) >= event.revision) return;
      requestedCredentialMutationRevisionsRef.current[key] = event.revision;
      queuedCredentialMutationProvidersRef.current.add(event.provider);
      hasNewRevision = true;
    });
    const hasUncoveredRevision = Object.entries(
      requestedCredentialMutationRevisionsRef.current
    ).some(
      ([key, revision]) => revision > (coveredCredentialMutationRevisionsRef.current[key] ?? 0)
    );
    if (
      (!hasNewRevision && !(credentialMutationRefreshKick > 0 && hasUncoveredRevision)) ||
      credentialMutationRefreshPromiseRef.current
    ) {
      return;
    }

    credentialMutationRefreshGenerationRef.current += 1;
    const refreshGeneration = credentialMutationRefreshGenerationRef.current;
    const requestedAtStart = { ...requestedCredentialMutationRevisionsRef.current };

    const coverRevisions = (snapshot: Record<string, number>) => {
      Object.entries(snapshot).forEach(([key, revision]) => {
        coveredCredentialMutationRevisionsRef.current[key] = Math.max(
          coveredCredentialMutationRevisionsRef.current[key] ?? 0,
          revision
        );
      });
    };
    const generationAlive = () =>
      credentialMutationRefreshGenerationRef.current === refreshGeneration;
    const hasNewerRequestedRevision = () =>
      Object.entries(requestedCredentialMutationRevisionsRef.current).some(
        ([key, revision]) =>
          revision > (coveredCredentialMutationRevisionsRef.current[key] ?? 0) &&
          revision > (requestedAtStart[key] ?? 0)
      );
    const consumeProvidersForQuota = () => {
      const providers = Array.from(queuedCredentialMutationProvidersRef.current);
      queuedCredentialMutationProvidersRef.current.clear();
      setCredentialMutationRefreshKick(0);
      setPendingCredentialMutationProviders(providers);
    };

    const refresh = Promise.resolve()
      .then(() => refreshMeta(false))
      .then((payload) => {
        if (!generationAlive()) return;
        if (!payload?.authFilesLoaded) return;
        coverRevisions(requestedAtStart);
      })
      .finally(() => {
        if (!generationAlive()) return;
        credentialMutationRefreshPromiseRef.current = null;
        if (hasNewerRequestedRevision()) {
          setCredentialMutationRefreshKick((current) => current + 1);
          return;
        }
        const fullyCovered = !Object.entries(requestedCredentialMutationRevisionsRef.current).some(
          ([key, revision]) => revision > (coveredCredentialMutationRevisionsRef.current[key] ?? 0)
        );
        if (fullyCovered) {
          consumeProvidersForQuota();
          return;
        }
        // Coverage failed for the current revisions. Attempt a bounded retry
        // before leaving them stranded. Each retry is a real metadata reload.
        let retryIndex = 0;
        const attemptRetry = () => {
          if (!generationAlive()) return;
          if (retryIndex >= CREDENTIAL_MUTATION_COVERAGE_RETRY_DELAYS_MS.length) {
            // Exhausted: leave revisions uncovered and providers queued so a
            // later mutation, page re-entry, or explicit refresh can recover.
            setCredentialMutationRefreshKick(0);
            return;
          }
          const delayMs = CREDENTIAL_MUTATION_COVERAGE_RETRY_DELAYS_MS[retryIndex];
          retryIndex += 1;
          const runRetry = () => {
            if (!generationAlive()) return;
            if (hasNewerRequestedRevision()) {
              setCredentialMutationRefreshKick((current) => current + 1);
              return;
            }
            const retryRequestedAtStart = {
              ...requestedCredentialMutationRevisionsRef.current,
            };
            credentialMutationRefreshPromiseRef.current = Promise.resolve()
              .then(() => refreshMeta(false))
              .then((payload) => {
                if (!generationAlive()) return;
                if (!payload?.authFilesLoaded) return;
                coverRevisions(retryRequestedAtStart);
              })
              .finally(() => {
                if (!generationAlive()) return;
                credentialMutationRefreshPromiseRef.current = null;
                if (hasNewerRequestedRevision()) {
                  setCredentialMutationRefreshKick((current) => current + 1);
                  return;
                }
                const nowCovered = !Object.entries(
                  requestedCredentialMutationRevisionsRef.current
                ).some(
                  ([key, revision]) =>
                    revision > (coveredCredentialMutationRevisionsRef.current[key] ?? 0)
                );
                if (nowCovered) {
                  consumeProvidersForQuota();
                  return;
                }
                attemptRetry();
              });
          };
          if (delayMs <= 0) {
            runRetry();
          } else {
            setTimeout(runRetry, delayMs);
            // A timer may wake after the generation changes; runRetry fences it
            // before it can issue a metadata request or change state.
          }
        };
        attemptRetry();
      });
    credentialMutationRefreshPromiseRef.current = refresh;
  }, [
    connectionFingerprint,
    credentialMutationRefreshKick,
    credentialMutationRevisions,
    isCurrentLayer,
    refreshMeta,
  ]);

  const setCurrentAccountPage = useCallback(
    (page: number) => {
      setAccountPageByMode((previous) => ({
        ...previous,
        [accountOverviewMode]: page,
      }));
    },
    [accountOverviewMode]
  );

  const resetCurrentAccountPage = useCallback(() => {
    setCurrentAccountPage(1);
  }, [setCurrentAccountPage]);

  useHeaderRefresh(handleManualRefreshAll, isCurrentLayer);
  useEffect(() => {
    if (typeof document === 'undefined') return;
    const updateVisibility = () => setDocumentVisible(document.visibilityState !== 'hidden');
    document.addEventListener('visibilitychange', updateVisibility);
    return () => document.removeEventListener('visibilitychange', updateVisibility);
  }, []);
  useInterval(
    () => {
      void refreshAll({ includeModelPrices: false }).catch(() => {});
    },
    isCurrentLayer &&
      documentVisible &&
      connectionStatus === 'connected' &&
      Number(autoRefreshMs) > 0
      ? Number(autoRefreshMs)
      : null
  );
  useEffect(() => {
    const becameCurrentLayer = isCurrentLayer && !previousCurrentLayerRef.current;
    const becameMonitoringActive =
      isMonitoringActive && !previousMonitoringActiveRef.current;
    previousCurrentLayerRef.current = isCurrentLayer;
    previousMonitoringActiveRef.current = isMonitoringActive;
    if (!isMonitoringActive) return;
    const now = Date.now();
    if (lastAutoRefreshAtRef.current === null) {
      lastAutoRefreshAtRef.current = now;
      return;
    }
    const refreshIntervalMs = Number(autoRefreshMs);
    if (
      becameCurrentLayer &&
      refreshIntervalMs > 0 &&
      now - lastAutoRefreshAtRef.current >= refreshIntervalMs
    ) {
      lastAutoRefreshAtRef.current = now;
      void Promise.all([
        refreshAll({ includeModelPrices: false }),
        reloadModelPrices?.({ silent: true, onlyIfInvalidated: true }) ?? Promise.resolve(),
      ]).catch(() => {});
      return;
    }
    if (becameMonitoringActive) {
      void Promise.all([
        refreshInvalidatedAnalytics(),
        reloadModelPrices?.({ silent: true, onlyIfInvalidated: true }) ?? Promise.resolve(),
      ]).catch(() => {});
    }
  }, [
    autoRefreshMs,
    isCurrentLayer,
    isMonitoringActive,
    refreshAll,
    refreshInvalidatedAnalytics,
    reloadModelPrices,
  ]);

  useEffect(() => {
    if (!isCurrentLayer || !requestMonitoringAvailability.serviceBase) return;
    void loadHeaderSnapshots();
  }, [isCurrentLayer, loadHeaderSnapshots, requestMonitoringAvailability.serviceBase]);

  const monitoringUnavailable =
    !requestMonitoringAvailability.checking && !requestMonitoringAvailability.available;
  const usageTransferAvailable = requestMonitoringAvailability.available;
  const monitoringUnavailableTitle =
    requestMonitoringAvailability.reason === 'monitoring_disabled'
      ? t('monitoring.request_monitoring_disabled_title')
      : t('monitoring.request_monitoring_unavailable_title');
  const monitoringUnavailableBody =
    requestMonitoringAvailability.reason === 'monitoring_disabled'
      ? t('monitoring.request_monitoring_disabled_body')
      : requestMonitoringAvailability.reason === 'service_unavailable'
        ? t('monitoring.request_monitoring_service_unavailable_body')
        : t('monitoring.request_monitoring_not_configured_body');
  const monitoringBlockingLoading =
    monitoringLoading && (!monitoringScopeTransitioning || !hasMonitoringPresentationSnapshot);
  // A disabled collector is a switch, not a missing page: offer to start it
  // here instead of sending the user to another workspace.
  const monitoringDisabledAction =
    requestMonitoringAvailability.reason === 'monitoring_disabled' ? (
      <button
        type="button"
        className={styles.actionButtonPrimary}
        data-testid="monitoring-enable-request-monitoring"
        disabled={requestMonitoringSwitch.saving}
        onClick={() => void requestMonitoringSwitch.setEnabled(true)}
      >
        {requestMonitoringSwitch.saving
          ? workspaceText('requestMonitoringSaving')
          : workspaceText('requestMonitoringEnable')}
      </button>
    ) : undefined;
  useEffect(() => {
    if (!requestMonitoringSwitch.failed) return;
    showNotification(workspaceText('requestMonitoringFailed'), 'error');
  }, [requestMonitoringSwitch.failed, showNotification]);
  const overallLoading =
    usageLoading || monitoringBlockingLoading || requestMonitoringAvailability.checking;
  const apiKeyDeepLinkError = apiKeyIdResolutionFailed
    ? t('monitoring.api_key_directory_unavailable', {
        defaultValue: 'Failed to resolve Client API Key filter. Refresh to retry.',
      })
    : '';
  const combinedError = monitoringUnavailable
    ? monitoringError
    : [apiKeyDeepLinkError, usageError, monitoringError].filter(Boolean).join('；');
  const rawHasPrices = Object.keys(modelPrices).length > 0;
  const pricingUnavailable = Boolean(monitoringCoverage?.pricing_unavailable);

  useEffect(() => {
    accountQuotaStatesByRowIdRef.current = accountQuotaStatesByRowId;
  }, [accountQuotaStatesByRowId]);

  useEffect(() => {
    writeAccountOverviewUiState({
      mode: accountOverviewMode,
      accountDisplayMode,
      sort: accountSort,
      tablePageSize: accountPageSizeByMode.table,
      cardPagination: {
        page: accountPageByMode.card,
        pageSize: accountPageSizeByMode.card,
      },
    });
  }, [
    accountDisplayMode,
    accountOverviewMode,
    accountPageByMode.card,
    accountPageSizeByMode.card,
    accountPageSizeByMode.table,
    accountSort,
  ]);

  useEffect(() => {
    if (awaitingApiKeyIdResolution) return;
    if (urlOverriddenFieldsRef.current.size > 0 && !hasUserMutatedMonitoringUiRef.current) {
      return;
    }

    const overridden = urlOverriddenFieldsRef.current;
    const baseline = persistedUiStateBaselineRef.current;
    const nextSelectedApiKeyHashes = overridden.has('selectedApiKeyHashes')
      ? baseline.selectedApiKeyHashes
      : selectedApiKeyHashes.length > 0
        ? selectedApiKeyHashes
        : undefined;
    const nextState: MonitoringCenterUiState = {
      activeDataTab: overridden.has('activeDataTab') ? baseline.activeDataTab : activeDataTab,
      timeRange: overridden.has('timeRange') ? baseline.timeRange : timeRange,
      customStartInput: overridden.has('customStartInput')
        ? baseline.customStartInput
        : customStartInput,
      customEndInput: overridden.has('customEndInput') ? baseline.customEndInput : customEndInput,
      searchInput: overridden.has('searchInput') ? baseline.searchInput : searchInput,
      autoRefreshMs: overridden.has('autoRefreshMs') ? baseline.autoRefreshMs : autoRefreshMs,
      selectedAccount: overridden.has('selectedAccount')
        ? baseline.selectedAccount
        : selectedAccount,
      selectedProvider: overridden.has('selectedProvider')
        ? baseline.selectedProvider
        : selectedProvider,
      selectedModel: overridden.has('selectedModel') ? baseline.selectedModel : selectedModel,
      selectedChannel: overridden.has('selectedChannel')
        ? baseline.selectedChannel
        : selectedChannel,
      selectedApiKeyHash: overridden.has('selectedApiKeyHash')
        ? baseline.selectedApiKeyHash
        : selectedApiKeyHash === '__no_matching_api_key_id__'
          ? 'all'
          : selectedApiKeyHash,
      ...(nextSelectedApiKeyHashes && nextSelectedApiKeyHashes.length > 0
        ? { selectedApiKeyHashes: nextSelectedApiKeyHashes }
        : {}),
      selectedHeaderTraceId: overridden.has('selectedHeaderTraceId')
        ? baseline.selectedHeaderTraceId
        : selectedHeaderTraceId,
      selectedStatus: overridden.has('selectedStatus') ? baseline.selectedStatus : selectedStatus,
      apiKeyPageSize: overridden.has('apiKeyPageSize') ? baseline.apiKeyPageSize : apiKeyPageSize,
      realtimePageSize: overridden.has('realtimePageSize')
        ? baseline.realtimePageSize
        : realtimePageSize,
    };
    persistedUiStateBaselineRef.current = nextState;
    writeMonitoringCenterUiState(nextState);
  }, [
    activeDataTab,
    apiKeyPageSize,
    autoRefreshMs,
    awaitingApiKeyIdResolution,
    customEndInput,
    customStartInput,
    realtimePageSize,
    searchInput,
    selectedAccount,
    selectedApiKeyHash,
    selectedApiKeyHashes,
    selectedChannel,
    selectedHeaderTraceId,
    selectedModel,
    selectedProvider,
    selectedStatus,
    timeRange,
  ]);

  const providerOptions = useMemo(
    () => buildProviderOptionsFromValues(monitoringFilterOptions.providers, selectedProvider, t),
    [monitoringFilterOptions.providers, selectedProvider, t]
  );

  const accountOptions = useMemo(
    () =>
      buildAccountOptions(
        monitoringFilterOptions.accountRows,
        selectedAccount,
        t,
        accountDisplayMode
      ),
    [accountDisplayMode, monitoringFilterOptions.accountRows, selectedAccount, t]
  );

  const modelOptions = useMemo(
    () => buildModelOptionsFromValues(monitoringFilterOptions.models, selectedModel, t),
    [monitoringFilterOptions.models, selectedModel, t]
  );

  const channelOptions = useMemo(
    () => buildChannelOptionsFromValues(monitoringFilterOptions.channels, selectedChannel, t),
    [monitoringFilterOptions.channels, selectedChannel, t]
  );

  const apiKeyOptions = useMemo(
    () =>
      buildApiKeyOptionsFromRows(
        monitoringFilterOptions.apiKeyRows,
        selectedApiKeyHash,
        t,
        monitoringApiKeyDisplayMap,
        scopedApiKeySelection?.apiKeyId || apiKeyIdParam,
        activeScopedApiKeyHashes
      ),
    [
      activeScopedApiKeyHashes,
      apiKeyIdParam,
      monitoringApiKeyDisplayMap,
      monitoringFilterOptions.apiKeyRows,
      scopedApiKeySelection?.apiKeyId,
      selectedApiKeyHash,
      t,
    ]
  );

  const statusOptions = useMemo(() => buildStatusOptions(t), [t]);

  const authFilesByAuthIndex = useMemo(() => buildAuthFilesByAuthIndex(authFiles), [authFiles]);
  const accountSourceProviderStateBySourceKey = useMemo(
    () =>
      buildSourceProviderStateMap(
        buildSourceInfoMap({
          geminiApiKeys: config?.geminiApiKeys || [],
          interactionsApiKeys: config?.interactionsApiKeys || [],
          claudeApiKeys: config?.claudeApiKeys || [],
          codexApiKeys: config?.codexApiKeys || [],
          xaiApiKeys: config?.xaiApiKeys || [],
          metaApiKeys: config?.metaApiKeys || [],
          vertexApiKeys: config?.vertexApiKeys || [],
          openaiCompatibility: config?.openaiCompatibility || [],
        })
      ),
    [config]
  );

  const scopedRows = filteredRows;
  const scopedStatsRows = useMemo(
    () => scopedRows.filter((row) => row.statsIncluded),
    [scopedRows]
  );
  const accountStatusNowMs = monitoringLastRefreshedAt?.getTime() ?? Date.now();
  const accountStatusBounds = useMemo(
    () => {
      const bounds = getRangeBounds(timeRange, accountStatusNowMs, customTimeRange);
      if (!bounds || timeRange !== 'yesterday') return bounds;
      return { ...bounds, endMs: bounds.endMs - 1 };
    },
    [accountStatusNowMs, customTimeRange, timeRange]
  );
  const accountOverviewScopeText = useMemo(
    () => formatAccountOverviewScopeText(accountStatusBounds, i18n.language, t),
    [accountStatusBounds, i18n.language, t]
  );

  const scopedSummary = monitoringSummary;
  // Keep server-derived aggregate costs aligned with the displayed snapshot while an
  // invalidated pre-pricing summary (totalCost === 0 on billable calls) is revalidating,
  // without hiding client-recomputed realtime row costs or masking a failed revalidation.
  const waitingForPricedAggregate = Boolean(
    rawHasPrices &&
      monitoringAnalyticsInvalidated &&
      !monitoringAnalyticsError &&
      scopedSummary.totalCalls > 0 &&
      scopedSummary.totalCost === 0
  );
  const hasPrices = rawHasPrices && !waitingForPricedAggregate;
  const accountRows = monitoringAccountRows;
  const apiKeyRows = monitoringApiKeyRows;
  const { accountCount, apiKeyCount } = useMemo(
    () =>
      resolveMonitoringDimensionCounts({
        activeDataTab,
        accountRowCount: accountRows.length,
        apiKeyRowCount: apiKeyRows.length,
        accountSelectorCount:
          monitoringFilterOptions.accountCount ?? monitoringFilterOptions.accountRows.length,
        apiKeySelectorCount:
          monitoringFilterOptions.apiKeyCount ?? monitoringFilterOptions.apiKeyRows.length,
      }),
    [
      accountRows.length,
      activeDataTab,
      apiKeyRows.length,
      monitoringFilterOptions.accountCount,
      monitoringFilterOptions.accountRows.length,
      monitoringFilterOptions.apiKeyCount,
      monitoringFilterOptions.apiKeyRows.length,
    ]
  );
  const accountStatusDataByRowId = useMemo(
    () => buildMonitoringAccountStatusDataMap(scopedRows, accountStatusBounds, accountRows),
    [accountRows, accountStatusBounds, scopedRows]
  );
  const emptyAccountStatusData = useMemo(() => {
    const resolvedBounds = resolveMonitoringStatusRangeBounds(scopedRows, accountStatusBounds);
    return resolvedBounds ? buildEmptyMonitoringStatusData(resolvedBounds) : EMPTY_STATUS_BAR_DATA;
  }, [accountStatusBounds, scopedRows]);
  const accountAuthStateByRowId = useMemo(
    () =>
      buildMonitoringAccountAuthStateMap(
        accountRows,
        authFilesByAuthIndex,
        accountSourceProviderStateBySourceKey
      ),
    [accountRows, accountSourceProviderStateBySourceKey, authFilesByAuthIndex]
  );
  const effectiveAccountSort = useMemo(
    () =>
      pricingUnavailable && accountSort.key === 'totalCost'
        ? DEFAULT_ACCOUNT_SORT
        : accountSort,
    [accountSort, pricingUnavailable]
  );
  const sortedAccountRows = useMemo(
    () => sortAccountRows(accountRows, effectiveAccountSort, { pricingUnavailable }),
    [accountRows, effectiveAccountSort, pricingUnavailable]
  );
  const groupedRealtimeRows = useMemo(
    () => buildRealtimeMonitorRows(scopedStatsRows),
    [scopedStatsRows]
  );
  const realtimeLogRows = useMemo(() => buildRealtimeLogRows(scopedRows), [scopedRows]);
  const accountPagination = useMemo(
    () => buildPaginationState(sortedAccountRows, accountPage, accountPageSize),
    [accountPage, accountPageSize, sortedAccountRows]
  );
  const apiKeyPagination = useMemo(
    () => buildPaginationState(apiKeyRows, apiKeyPage, apiKeyPageSize),
    [apiKeyPage, apiKeyPageSize, apiKeyRows]
  );
  const realtimePagination = useMemo(
    () => buildPaginationState(realtimeLogRows, realtimePage, realtimePageSize),
    [realtimeLogRows, realtimePage, realtimePageSize]
  );
  const accountPageResetState = useMemo<AccountOverviewPageResetState>(
    () => ({
      customEndInput,
      customStartInput,
      deferredSearch,
      selectedAccount,
      selectedApiKeyHash,
      selectedApiKeyHashes,
      selectedChannel,
      selectedHeaderTraceId,
      selectedModel,
      selectedProvider,
      selectedStatus,
      timeRange,
    }),
    [
      customEndInput,
      customStartInput,
      deferredSearch,
      selectedAccount,
      selectedApiKeyHash,
      selectedApiKeyHashes,
      selectedChannel,
      selectedHeaderTraceId,
      selectedModel,
      selectedProvider,
      selectedStatus,
      timeRange,
    ]
  );

  useEffect(() => {
    if (
      shouldResetAccountOverviewPage(
        previousAccountPageResetStateRef.current,
        accountPageResetState
      )
    ) {
      if (monitoringScopeTransitioning && hasMonitoringPresentationSnapshot) {
        return;
      }
      resetCurrentAccountPage();
      setApiKeyPage(1);
      setRealtimePage(1);
    }

    previousAccountPageResetStateRef.current = accountPageResetState;
  }, [
    accountPageResetState,
    hasMonitoringPresentationSnapshot,
    monitoringScopeTransitioning,
    resetCurrentAccountPage,
  ]);

  useEffect(() => {
    if (
      !shouldClampAccountOverviewPage(overallLoading, accountPage, accountPagination.currentPage)
    ) {
      return;
    }

    setCurrentAccountPage(accountPagination.currentPage);
  }, [accountPage, accountPagination.currentPage, overallLoading, setCurrentAccountPage]);

  const catalogPlugins = usePluginCatalogStore((state) => state.plugins);
  const accountQuotaTargetsByRowId = useMemo(() => {
    void catalogPlugins;
    return buildMonitoringAccountQuotaTargetsByRowId(accountRows, accountAuthStateByRowId);
  }, [accountAuthStateByRowId, accountRows, catalogPlugins]);
  const accountQuotaTargetsByRowIdRef = useRef(accountQuotaTargetsByRowId);
  accountQuotaTargetsByRowIdRef.current = accountQuotaTargetsByRowId;
  const genericBindingSignaturesRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    const previous = genericBindingSignaturesRef.current;
    const next = new Map<string, string>();
    accountQuotaTargetsByRowId.forEach((targets) => {
      targets.forEach((target) => {
        if (target.provider !== 'generic') return;
        const storeKey = getQuotaCredentialStoreKey(target.file);
        const signature = getGenericQuotaBindingSignature(resolveGenericQuotaBinding(target.file));
        if (signature) {
          next.set(storeKey, signature);
        }
        const prevSignature = previous.get(storeKey);
        if (prevSignature !== undefined && prevSignature !== signature) {
          invalidateGenericQuotaRefresh(storeKey);
        }
      });
    });
    previous.forEach((_, storeKey) => {
      if (!next.has(storeKey)) {
        invalidateGenericQuotaRefresh(storeKey);
      }
    });
    genericBindingSignaturesRef.current = next;
  }, [accountQuotaTargetsByRowId, catalogPlugins]);
  const headerSnapshotLookup = useMemo(
    () =>
      buildUsageHeaderSnapshotLookup(
        filterFreshUsageHeaderQuotaSnapshots(headerSnapshots, headerSnapshotGeneratedAtMs)
      ),
    [headerSnapshotGeneratedAtMs, headerSnapshots]
  );
  const scopedFailureCount = scopedSummary.failureCalls;
  const accountQuotaStatesByRowIdWithObservedHeaders = useMemo(() => {
    let changed = false;
    const nextStates: Record<string, AccountQuotaState> = {};
    const rowIds = new Set([
      ...accountQuotaTargetsByRowId.keys(),
      ...Object.keys(accountQuotaStatesByRowId),
    ]);
    rowIds.forEach((rowId) => {
      const state = accountQuotaStatesByRowId[rowId];
      const targets = accountQuotaTargetsByRowId.get(rowId) ?? [];
      const sharedEntries = targets
        .map((target) => buildCachedAccountQuotaEntry(target, sharedQuotaStores, t))
        .filter((entry): entry is NonNullable<typeof entry> => Boolean(entry));
      const stateWithSharedQuota = mergeSharedAccountQuotaState(state, targets, sharedEntries);
      const observedEntries = targets
        .map((target) =>
          buildObservedCodexAccountQuotaEntry(
            target,
            getHighConfidenceUsageHeaderSnapshotForAuthFile(headerSnapshotLookup, target.file),
            t
          )
        )
        .filter((entry): entry is NonNullable<typeof entry> => Boolean(entry));
      const nextState = mergeObservedAccountQuotaState(
        stateWithSharedQuota,
        targets,
        observedEntries
      );
      if (nextState) nextStates[rowId] = nextState;
      changed = changed || nextState !== state;
    });
    return changed ? nextStates : accountQuotaStatesByRowId;
  }, [
    accountQuotaStatesByRowId,
    accountQuotaTargetsByRowId,
    headerSnapshotLookup,
    sharedQuotaStores,
    t,
  ]);

  const hasSearchFilter = Boolean(deferredSearch.trim());
  const hasScopeFilter =
    selectedAccount !== 'all' ||
    selectedProvider !== 'all' ||
    selectedModel !== 'all' ||
    selectedChannel !== 'all' ||
    selectedApiKeyHash !== 'all' ||
    selectedApiKeyHashes.length > 0 ||
    selectedHeaderTraceId !== 'all' ||
    selectedStatus !== 'all' ||
    Boolean(drilldownAuthFile) ||
    Boolean(drilldownAuthIndex) ||
    Boolean(drilldownClientCategory) ||
    Boolean(drilldownFailCode) ||
    Boolean(drilldownProjectId) ||
    Boolean(drilldownRequestType) ||
    Boolean(drilldownMinLatencyMs) ||
    Boolean(drilldownCacheStatus);
  const hasActiveDataFilter = hasSearchFilter || hasScopeFilter;
  const failedGroupCount = groupedRealtimeRows.filter((row) => row.failureCalls > 0).length;
  const failedOnlyActive = selectedStatus === 'failed';
  const hasMonitoringDisplayData =
    scopedSummary.totalCalls > 0 ||
    accountRows.length > 0 ||
    apiKeyRows.length > 0 ||
    filteredRows.length > 0;
  const connectionTone: MonitoringStatusTone =
    connectionStatus === 'connected' ? 'good' : connectionStatus === 'connecting' ? 'warn' : 'bad';
  const connectionLabel =
    connectionStatus === 'connected'
      ? t('common.connected_status')
      : connectionStatus === 'connecting'
        ? t('common.connecting_status')
        : connectionStatus === 'error'
          ? t('common.error')
          : t('common.disconnected_status');

  const accountOverviewColumns = useMemo(
    () => buildAccountOverviewColumns(t, pricingUnavailable),
    [pricingUnavailable, t]
  );

  const apiKeyOverviewColumns = useMemo(() => buildApiKeyOverviewColumns(t), [t]);

  const accountSortOptions = useMemo(
    () => buildAccountSortOptions(accountOverviewColumns, t),
    [accountOverviewColumns, t]
  );

  const accountPageSizeOptions =
    accountOverviewMode === 'card'
      ? ACCOUNT_OVERVIEW_CARD_PAGE_SIZE_OPTIONS
      : ACCOUNT_OVERVIEW_TABLE_PAGE_SIZE_OPTIONS;

  const primarySummaryCards = useMemo(
    () =>
      buildPrimarySummaryCards({
        summary: scopedSummary,
        accountCount,
        failedGroupCount,
        hasPrices,
        pricingUnavailable,
        locale: i18n.language,
        t,
      }),
    [accountCount, failedGroupCount, hasPrices, i18n.language, pricingUnavailable, scopedSummary, t]
  );

  const secondarySummaryCards = useMemo(
    () => buildSecondarySummaryCards(scopedSummary, i18n.language, t),
    [i18n.language, scopedSummary, t]
  );

  const dataTabs = useMemo<MonitoringTab<MonitoringDataTab>[]>(() => {
    const totalCalls = scopedSummary.totalCalls;
    const failureCount = scopedFailureCount;
    const realtimeHasFailure = failureCount > 0;
    const realtimeBadge = realtimeHasFailure ? failureCount : formatCompactNumber(totalCalls);
    return [
      {
        id: 'realtime',
        label: shortLabel(t, 'monitoring.data_tab_realtime_short', 'monitoring.data_tab_realtime'),
        fullLabel: t('monitoring.data_tab_realtime'),
        icon: 'realtime',
        badge: realtimeBadge,
        badgeTone: realtimeHasFailure ? 'failure' : 'default',
        badgeTitle: t('monitoring.data_tab_realtime_badge_title', {
          failed: failureCount,
          total: totalCalls,
        }),
      },
      {
        id: 'accounts',
        label: shortLabel(t, 'monitoring.data_tab_accounts_short', 'monitoring.data_tab_accounts'),
        fullLabel: t('monitoring.data_tab_accounts'),
        icon: 'accounts',
        badge: accountCount,
        badgeTitle: t('monitoring.data_tab_accounts_badge_title', { count: accountCount }),
      },
      {
        id: 'apiKeys',
        label: shortLabel(t, 'monitoring.data_tab_api_keys_short', 'monitoring.data_tab_api_keys'),
        fullLabel: t('monitoring.data_tab_api_keys'),
        icon: 'apiKeys',
        badge: apiKeyCount,
        badgeTitle: t('monitoring.data_tab_api_keys_badge_title', { count: apiKeyCount }),
      },
    ];
  }, [accountCount, apiKeyCount, scopedFailureCount, scopedSummary.totalCalls, t]);

  const handleDataTabChange = useCallback(
    (tab: MonitoringDataTab) => {
      markPersistedMonitoringFieldsMutated('activeDataTab');
      setActiveDataTab(tab);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const restoreFocusSnapshot = useCallback(() => {
    const snapshot = focusSnapshotRef.current;
    focusSnapshotRef.current = null;
    setFocusedAccountId(null);
    markPersistedMonitoringFieldsMutated('selectedAccount');

    if (!snapshot) {
      setSelectedAccount('all');
      return;
    }

    setSearchInput(snapshot.searchInput);
    setSelectedAccount(snapshot.selectedAccount);
    setSelectedProvider(snapshot.selectedProvider);
    setSelectedModel(snapshot.selectedModel);
    setSelectedChannel(snapshot.selectedChannel);
    setSelectedApiKeyHash(snapshot.selectedApiKeyHash);
    setSelectedApiKeyHashes(snapshot.selectedApiKeyHashes ?? []);
    setSelectedHeaderTraceId(snapshot.selectedHeaderTraceId);
    setSelectedStatus(snapshot.selectedStatus);
  }, [markPersistedMonitoringFieldsMutated]);

  const handleApiKeyHashesChange = useCallback(
    (values: string[]) => {
      const nextHashes = normalizeMonitoringApiKeyHashes(values);
      markPersistedMonitoringFieldsMutated('selectedApiKeyHash', 'selectedApiKeyHashes');
      setScopedApiKeySelection(null);
      setAppliedApiKeyId(apiKeyIdParam);
      replaceApiKeyHashesQueryParam(nextHashes);
      setSelectedApiKeyHashes(nextHashes);
      setSelectedApiKeyHash(nextHashes[0] || 'all');
    },
    [apiKeyIdParam, markPersistedMonitoringFieldsMutated, replaceApiKeyHashesQueryParam]
  );

  const handleApiKeyFilterChange = useCallback(
    (value: string) => {
      if (value === '__no_matching_api_key_id__') {
        if (scopedApiKeySelection?.primaryHash === '__no_matching_api_key_id__') {
          return;
        }
        markPersistedMonitoringFieldsMutated('selectedApiKeyHash', 'selectedApiKeyHashes');
        setScopedApiKeySelection(null);
        setAppliedApiKeyId(apiKeyIdParam);
        stripQueryParams('apiKeyId', 'api_key_hashes', 'apiKey');
        setSelectedApiKeyHashes([]);
        setSelectedApiKeyHash('all');
        return;
      }
      markPersistedMonitoringFieldsMutated('selectedApiKeyHash', 'selectedApiKeyHashes');
      setScopedApiKeySelection(null);
      setAppliedApiKeyId(apiKeyIdParam);
      stripQueryParams('apiKeyId', 'api_key_hashes', 'apiKey');
      setSelectedApiKeyHashes([]);
      setSelectedApiKeyHash(value);
    },
    [
      apiKeyIdParam,
      markPersistedMonitoringFieldsMutated,
      scopedApiKeySelection?.primaryHash,
      stripQueryParams,
    ]
  );

  const drilldownQueryParamKeys = useMemo(
    () => [
      'apiKeyId',
      'api_key_hash',
      'api_key_hashes',
      'apiKey',
      'status',
      'model',
      'provider',
      'account',
      'channel',
      'search',
      'header_trace_id',
      'auth_file',
      'auth_index',
      'client_category',
      'fail_code',
      'project_id',
      'request_type',
      'min_latency_ms',
      'cache_status',
      'from_ms',
      'to_ms',
    ],
    []
  );

  const clearFilters = useCallback(() => {
    focusSnapshotRef.current = null;
    setFocusedAccountId(null);
    markPersistedMonitoringFieldsMutated(
      'searchInput',
      'selectedAccount',
      'selectedProvider',
      'selectedModel',
      'selectedChannel',
      'selectedApiKeyHash',
      'selectedApiKeyHashes',
      'selectedHeaderTraceId',
      'selectedStatus'
    );
    setScopedApiKeySelection(null);
    setAppliedApiKeyId(apiKeyIdParam);
    stripQueryParams(...drilldownQueryParamKeys);
    setSearchInput('');
    setSelectedAccount('all');
    setSelectedProvider('all');
    setSelectedModel('all');
    setSelectedChannel('all');
    setSelectedApiKeyHash('all');
    setSelectedApiKeyHashes([]);
    setSelectedHeaderTraceId('all');
    setSelectedStatus('all');
    setDrilldownAuthFile('');
    setDrilldownAuthIndex('');
    setDrilldownClientCategory('');
    setDrilldownFailCode('');
    setDrilldownProjectId('');
    setDrilldownRequestType('');
    setDrilldownMinLatencyMs(undefined);
    setDrilldownCacheStatus('');
  }, [
    apiKeyIdParam,
    drilldownQueryParamKeys,
    markPersistedMonitoringFieldsMutated,
    stripQueryParams,
  ]);

  const renderMonitoringEmptyState = () => {
    if (overallLoading && !hasMonitoringDisplayData) {
      return (
        <WorkspaceTableSkeleton
          rows={17}
          columns={6}
          testId="monitoring-loading-skeleton"
          label={t('common.loading')}
        />
      );
    }

    return (
      <EmptyState
        variant="canvas"
        title={hasActiveDataFilter ? t('monitoring.no_filtered_data') : t('monitoring.no_data')}
        footer={
          !hasActiveDataFilter ? (
            <details className={styles.emptyStateDetails}>
              <summary className={styles.emptyStateSummary}>
                {t('monitoring.empty_diagnostics_link')}
              </summary>
              <span className={styles.emptyStateBody}>{t('monitoring.empty_diagnostics_body')}</span>
            </details>
          ) : null
        }
      />
    );
  };

  const handleTimeRangeChange = useCallback(
    (range: UsageVisibleTimeRange) => {
      markPersistedMonitoringFieldsMutated('timeRange');
      setTimeRange(range);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleCustomRangeApply = useCallback(
    (range: UsageTimeRangeBounds) => {
      markPersistedMonitoringFieldsMutated('timeRange', 'customStartInput', 'customEndInput');
      setCustomStartInput(formatDateTimeLocalInput(range.startMs));
      setCustomEndInput(formatDateTimeLocalInput(range.endMs));
      setTimeRange('custom');
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const toggleFailedOnly = useCallback(() => {
    markPersistedMonitoringFieldsMutated('selectedStatus');
    setSelectedStatus((previous) => (previous === 'failed' ? 'all' : 'failed'));
  }, [markPersistedMonitoringFieldsMutated]);

  const toggleApiKeyExpanded = useCallback((apiKeyId: string) => {
    setExpandedApiKeys((previous) => ({
      ...previous,
      [apiKeyId]: !previous[apiKeyId],
    }));
  }, []);

  const commitAccountQuotaState = useCallback((rowId: string, state: AccountQuotaState) => {
    accountQuotaStatesByRowIdRef.current = updateMonitoringAccountQuotaStateByRowId(
      accountQuotaStatesByRowIdRef.current,
      rowId,
      state
    );
    setAccountQuotaStatesByRowId((previous) => {
      const next = updateMonitoringAccountQuotaStateByRowId(previous, rowId, state);
      accountQuotaStatesByRowIdRef.current = next;
      return next;
    });
  }, []);

  const refreshQuotaForTarget = useCallback(
    async (
      target: MonitoringAccountQuotaTarget,
      isCurrent: () => boolean
    ): Promise<MonitoringQuotaRefreshResult | null> => {
      const run = async <TState, TData>(
        config: QuotaConfig<TState, TData>,
        setQuota: QuotaSetter<TState>,
        currentState: TState | undefined
      ): Promise<MonitoringQuotaRefreshResult | null> => {
        const result: QuotaRefreshResult<TState, TData> | null = await refreshQuotaWithConfig({
          config,
          file: target.file,
          setQuota,
          t,
          isCurrent,
          requestScope: quotaRequestScope,
          currentState,
        });
        if (!result) return null;
        return result.status === 'error'
          ? {
              status: 'error',
              state: result.state as MonitoringProviderQuotaState,
              error: result.error,
            }
          : {
              status: 'success',
              state: result.state as MonitoringProviderQuotaState,
            };
      };

      switch (target.provider) {
        case 'antigravity':
          return run(
            ANTIGRAVITY_CONFIG,
            setAntigravityQuota,
            getCredentialScopedQuotaState(sharedQuotaStores.antigravityQuota, target.file)
          );
        case 'claude':
          return run(
            CLAUDE_CONFIG,
            setClaudeQuota,
            getCredentialScopedQuotaState(sharedQuotaStores.claudeQuota, target.file)
          );
        case 'codex':
          return run(
            CODEX_CONFIG,
            setCodexQuota,
            getCredentialScopedQuotaState(sharedQuotaStores.codexQuota, target.file)
          );
        case 'kimi':
          return run(
            KIMI_CONFIG,
            setKimiQuota,
            getCredentialScopedQuotaState(sharedQuotaStores.kimiQuota, target.file)
          );
        case 'xai':
          return run(
            XAI_CONFIG,
            setXaiQuota,
            getCredentialScopedQuotaState(sharedQuotaStores.xaiQuota, target.file)
          );
        case 'generic': {
          if (!target.pluginId) return null;
          const capturedBinding = resolveGenericQuotaBinding(target.file);
          if (!capturedBinding || capturedBinding.pluginId !== target.pluginId) return null;
          const storeKey = capturedBinding.authFileKey;
          const resolveCurrentBinding = () => {
            for (const rowTargets of accountQuotaTargetsByRowIdRef.current.values()) {
              const liveTarget = rowTargets.find(
                (candidate) =>
                  candidate.provider === 'generic' &&
                  getQuotaCredentialStoreKey(candidate.file) === storeKey
              );
              if (liveTarget) {
                return resolveGenericQuotaBinding(liveTarget.file);
              }
            }
            return null;
          };
          const result = await refreshGenericPluginQuota({
            file: target.file,
            pluginId: capturedBinding.pluginId,
            provider: capturedBinding.provider,
            setQuota: setGenericQuota,
            t,
            isCurrent,
            requestScope: quotaRequestScope,
            currentState: getScopedGenericQuotaState(
              sharedQuotaStores.genericQuota ?? {},
              target.file,
              { expectedBinding: capturedBinding }
            ),
            resolveCurrentBinding,
          });
          if (!result) return null;
          return result.status === 'error'
            ? {
                status: 'error',
                state: result.state,
                error: result.error,
              }
            : {
                status: 'success',
                state: result.state,
              };
        }
      }
    },
    [
      quotaRequestScope,
      sharedQuotaStores,
      setAntigravityQuota,
      setClaudeQuota,
      setCodexQuota,
      setKimiQuota,
      setXaiQuota,
      setGenericQuota,
      t,
    ]
  );

  const loadAccountQuota = useCallback(
    (rowId: string, force: boolean = false): Promise<void> => {
      const currentState = accountQuotaStatesByRowIdRef.current[rowId];
      const targets = accountQuotaTargetsByRowId.get(rowId) ?? [];
      const targetKey = targets.map((target) => target.key).join('|');
      const mutationRevision = accountQuotaMutationRevisionsByRowIdRef.current[rowId] ?? 0;
      const requestKey = `${accountQuotaContextKey}\u0000${rowId}\u0000${targetKey}\u0000${mutationRevision}`;
      if (accountQuotaRefreshQueue.isPending(requestKey)) {
        return accountQuotaRefreshQueue.run(requestKey, async () => undefined);
      }
      const cachedEntries = targets
        .map((target) => buildCachedAccountQuotaEntry(target, sharedQuotaStores, t))
        .filter((entry): entry is NonNullable<typeof entry> => Boolean(entry));
      const previousEntriesByKey = new Map(cachedEntries.map((entry) => [entry.key, entry]));
      if (currentState?.targetKey === targetKey) {
        currentState.entries.forEach((entry) => previousEntriesByKey.set(entry.key, entry));
      }
      const previousEntries = Array.from(previousEntriesByKey.values());
      const observedEntries = targets
        .map((target) =>
          buildObservedCodexAccountQuotaEntry(
            target,
            getHighConfidenceUsageHeaderSnapshotForAuthFile(headerSnapshotLookup, target.file),
            t
          )
        )
        .filter((entry): entry is NonNullable<typeof entry> => Boolean(entry));
      if (currentState?.status === 'loading' && currentState.targetKey === targetKey) {
        return Promise.resolve();
      }
      if (
        !force &&
        currentState &&
        currentState.status !== 'idle' &&
        currentState.targetKey === targetKey
      ) {
        return Promise.resolve();
      }

      const contextGeneration = accountQuotaContextGenerationRef.current;
      const requestId = (accountQuotaRequestIdsByRowIdRef.current[rowId] ?? 0) + 1;
      accountQuotaRequestIdsByRowIdRef.current[rowId] = requestId;
      const isCurrentRequest = () =>
        accountQuotaContextGenerationRef.current === contextGeneration &&
        accountQuotaRequestIdsByRowIdRef.current[rowId] === requestId;

      commitAccountQuotaState(rowId, {
        status: 'loading',
        targetKey,
        entries: previousEntries.length > 0 ? previousEntries : observedEntries,
        lastRefreshedAt: currentState?.lastRefreshedAt,
      });

      return accountQuotaRefreshQueue.run(requestKey, async () => {
        if (!isCurrentRequest()) return;
        if (targets.length === 0) {
          commitAccountQuotaState(rowId, {
            status: 'success',
            targetKey,
            entries: [],
            lastRefreshedAt: Date.now(),
          });
          return;
        }
        const taskPlan = buildProviderCredentialTaskPlan(targets, {
          getProviderKey: (target) => target.provider,
          getCredentialKey: (target) => getQuotaCredentialStoreKey(target.file),
        });
        const settled = await runProviderCredentialTaskPlan(
          taskPlan,
          {
            perProviderConcurrency: MAX_CONCURRENT_ACCOUNT_QUOTA_REQUESTS_PER_PROVIDER,
            maxConcurrentProviders: MAX_CONCURRENT_ACCOUNT_QUOTA_PROVIDERS,
          },
          async ({ item: target }) => {
            try {
              return {
                target,
                result: {
                  status: 'fulfilled' as const,
                  value: await refreshQuotaForTarget(target, isCurrentRequest),
                },
              };
            } catch (reason: unknown) {
              return {
                target,
                result: {
                  status: 'rejected' as const,
                  reason,
                },
              };
            }
          }
        );
        if (!isCurrentRequest()) return;
        if (settled.some(({ result }) => result.status === 'fulfilled' && result.value === null)) {
          // A mid-flight binding/revision invalidation discarded the refresh result;
          // settle out of 'loading' so the row is not stranded and can be retried.
          setAccountQuotaStatesByRowId((prev) => {
            const existing = prev[rowId];
            if (!existing || existing.status !== 'loading' || existing.targetKey !== targetKey) {
              return prev;
            }
            const next = { ...prev };
            delete next[rowId];
            accountQuotaStatesByRowIdRef.current = next;
            return next;
          });
          return;
        }

        const hasFailure = settled.some(
          ({ result }) =>
            result.status === 'rejected' ||
            (result.status === 'fulfilled' && result.value?.status === 'error')
        );
        const completedAtMs = Date.now();
        const entries = settled.map(({ result, target: fallback }) => {
          if (result.status === 'fulfilled') {
            const refreshResult = result.value;
            if (!refreshResult) {
              return (
                previousEntriesByKey.get(fallback.key) ??
                buildAccountQuotaErrorEntry(fallback, t('common.unknown_error'), t)
              );
            }
            const providerEntry = buildAccountQuotaEntryFromProviderState(
              fallback,
              refreshResult.state,
              t
            );
            if (refreshResult.status === 'success') {
              return (
                providerEntry ??
                previousEntriesByKey.get(fallback.key) ??
                buildAccountQuotaErrorEntry(fallback, t('common.unknown_error'), t)
              );
            }
            const observedEntry = buildObservedCodexAccountQuotaEntry(
              fallback,
              getHighConfidenceUsageHeaderSnapshotForAuthFile(headerSnapshotLookup, fallback.file),
              t
            );
            return buildAccountQuotaRefreshFailureEntry(
              fallback,
              refreshResult.error || t('common.unknown_error'),
              t,
              previousEntriesByKey.get(fallback.key) ?? providerEntry ?? undefined,
              observedEntry,
              completedAtMs
            );
          }

          const error =
            result.reason instanceof Error
              ? result.reason.message
              : String(result.reason || t('common.unknown_error'));
          const observedEntry = buildObservedCodexAccountQuotaEntry(
            fallback,
            getHighConfidenceUsageHeaderSnapshotForAuthFile(headerSnapshotLookup, fallback.file),
            t
          );
          return buildAccountQuotaRefreshFailureEntry(
            fallback,
            error,
            t,
            previousEntriesByKey.get(fallback.key),
            observedEntry,
            completedAtMs
          );
        });

        const hasSuccess = entries.some((entry) => !entry.error);
        const firstError = entries.find((entry) => entry.error)?.error;
        commitAccountQuotaState(rowId, {
          status: hasFailure ? 'error' : hasSuccess ? 'success' : 'error',
          targetKey,
          entries,
          error: hasFailure ? firstError || t('common.unknown_error') : '',
          failedAtMs: hasFailure ? completedAtMs : undefined,
          lastRefreshedAt: hasFailure ? currentState?.lastRefreshedAt : completedAtMs,
        });
      });
    },
    [
      accountQuotaContextKey,
      accountQuotaRefreshQueue,
      accountQuotaTargetsByRowId,
      commitAccountQuotaState,
      headerSnapshotLookup,
      refreshQuotaForTarget,
      sharedQuotaStores,
      t,
    ]
  );

  useEffect(() => {
    if (pendingCredentialMutationProviders.length === 0) return;
    const providers = new Set(pendingCredentialMutationProviders);
    const affectedRowIds = new Set<string>();
    accountQuotaTargetsByRowId.forEach((targets, rowId) => {
      if (targets.some((target) => matchesMonitoringQuotaProviderMutation(target, providers))) {
        affectedRowIds.add(rowId);
      }
    });
    Object.entries(accountQuotaStatesByRowIdRef.current).forEach(([rowId, state]) => {
      if (state.entries.some((entry) => matchesMonitoringQuotaProviderMutation(entry, providers))) {
        affectedRowIds.add(rowId);
      }
    });

    const previousStates = accountQuotaStatesByRowIdRef.current;
    const nextStates = { ...previousStates };
    affectedRowIds.forEach((rowId) => {
      delete nextStates[rowId];
      accountQuotaRequestIdsByRowIdRef.current[rowId] =
        (accountQuotaRequestIdsByRowIdRef.current[rowId] ?? 0) + 1;
      accountQuotaMutationRevisionsByRowIdRef.current[rowId] =
        (accountQuotaMutationRevisionsByRowIdRef.current[rowId] ?? 0) + 1;
    });
    accountQuotaStatesByRowIdRef.current = nextStates;
    setAccountQuotaStatesByRowId(nextStates);
    setPendingCredentialMutationProviders([]);

    affectedRowIds.forEach((rowId) => {
      if (previousStates[rowId] || expandedAccounts[rowId] || focusedAccountId === rowId) {
        void loadAccountQuota(rowId, true);
      }
    });
  }, [
    accountQuotaTargetsByRowId,
    expandedAccounts,
    focusedAccountId,
    loadAccountQuota,
    pendingCredentialMutationProviders,
  ]);

  const toggleAccountExpanded = useCallback((accountId: string) => {
    setExpandedAccounts((previous) => ({
      ...previous,
      [accountId]: !previous[accountId],
    }));
  }, []);

  const focusAccount = useCallback(
    (row: MonitoringAccountRow) => {
      const action = resolveMonitoringAccountFocusAction(focusedAccountId, row);
      if (action.type === 'restore') {
        restoreFocusSnapshot();
        return;
      }

      if (!focusSnapshotRef.current) {
        focusSnapshotRef.current = {
          searchInput,
          selectedAccount,
          selectedProvider,
          selectedModel,
          selectedChannel,
          selectedApiKeyHash,
          ...(selectedApiKeyHashes.length > 0 ? { selectedApiKeyHashes } : {}),
          selectedHeaderTraceId,
          selectedStatus,
        };
      }

      markPersistedMonitoringFieldsMutated('selectedAccount');
      setFocusedAccountId(action.rowId);
      setSelectedAccount(action.filterValue);
    },
    [
      focusedAccountId,
      markPersistedMonitoringFieldsMutated,
      restoreFocusSnapshot,
      searchInput,
      selectedAccount,
      selectedApiKeyHash,
      selectedApiKeyHashes,
      selectedChannel,
      selectedHeaderTraceId,
      selectedModel,
      selectedProvider,
      selectedStatus,
    ]
  );

  const handleAccountFilterChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('selectedAccount');
      setSelectedAccount(value);

      if (focusedAccountId) {
        focusSnapshotRef.current = null;
        setFocusedAccountId(null);
      }
    },
    [focusedAccountId, markPersistedMonitoringFieldsMutated]
  );

  const handleAutoRefreshChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('autoRefreshMs');
      setAutoRefreshMs(value);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleProviderChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('selectedProvider');
      setSelectedProvider(value);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleModelChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('selectedModel');
      setSelectedModel(value);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleChannelChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('selectedChannel');
      setSelectedChannel(value);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleStatusChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('selectedStatus');
      setSelectedStatus(value as StatusFilter);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleSearchChange = useCallback(
    (value: string) => {
      markPersistedMonitoringFieldsMutated('searchInput');
      setSearchInput(value);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleAccountPageSizeChange = useCallback(
    (pageSize: number) => {
      setAccountPageSizeByMode((previous) => ({
        ...previous,
        [accountOverviewMode]: normalizeAccountOverviewPageSize(pageSize, accountOverviewMode),
      }));
      resetCurrentAccountPage();
    },
    [accountOverviewMode, resetCurrentAccountPage]
  );

  const handleApiKeyPageSizeChange = useCallback(
    (pageSize: number) => {
      markPersistedMonitoringFieldsMutated('apiKeyPageSize');
      setApiKeyPageSize(normalizeAccountOverviewPageSize(pageSize, 'table'));
      setApiKeyPage(1);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleRealtimePageSizeChange = useCallback(
    (pageSize: number) => {
      markPersistedMonitoringFieldsMutated('realtimePageSize');
      setRealtimePageSize(pageSize);
      setRealtimePage(1);
    },
    [markPersistedMonitoringFieldsMutated]
  );

  const handleAccountSortKeyChange = useCallback(
    (key: AccountSortKey) => {
      if (pricingUnavailable && key === 'totalCost') return;
      resetCurrentAccountPage();
      setAccountSort((previous) =>
        previous.key === key
          ? previous
          : {
              key,
              direction: 'desc',
            }
      );
    },
    [pricingUnavailable, resetCurrentAccountPage]
  );

  const handleAccountSort = useCallback(
    (key: AccountSortKey) => {
      if (pricingUnavailable && key === 'totalCost') return;
      resetCurrentAccountPage();
      setAccountSort((previous) =>
        previous.key === key
          ? {
              key,
              direction: previous.direction === 'desc' ? 'asc' : 'desc',
            }
          : {
              key,
              direction: 'desc',
            }
      );
    },
    [pricingUnavailable, resetCurrentAccountPage]
  );

  const dataPanelActions = useMemo(() => {
    if (activeDataTab === 'accounts') {
      return (
        <AccountOverviewPanelActions
          mode={accountOverviewMode}
          accountDisplayMode={accountDisplayMode}
          accountSort={effectiveAccountSort}
          accountSortOptions={accountSortOptions}
          t={t}
          onAccountSortKeyChange={handleAccountSortKeyChange}
          onModeChange={setAccountOverviewMode}
          onAccountDisplayModeChange={setAccountDisplayMode}
        />
      );
    }

    if (activeDataTab === 'apiKeys') {
      return <ApiKeySummaryPanelActions rowCount={apiKeyRows.length} t={t} />;
    }

    return (
      <RealtimeEventsPanelActions
        rowCount={realtimeLogRows.length}
        scopedFailureCount={scopedFailureCount}
        failedOnlyActive={failedOnlyActive}
        accountDisplayMode={accountDisplayMode}
        t={t}
        onToggleFailedOnly={toggleFailedOnly}
        onAccountDisplayModeChange={setAccountDisplayMode}
      />
    );
  }, [
    accountOverviewMode,
    accountDisplayMode,
    effectiveAccountSort,
    accountSortOptions,
    activeDataTab,
    apiKeyRows.length,
    failedOnlyActive,
    handleAccountSortKeyChange,
    realtimeLogRows.length,
    scopedFailureCount,
    t,
    toggleFailedOnly,
  ]);

  const handleAccountPageChange = useCallback(
    (page: number) => {
      setCurrentAccountPage(page);
    },
    [setCurrentAccountPage]
  );

  const handleApiKeyPageChange = useCallback((page: number) => {
    setApiKeyPage(page);
  }, []);

  const resolveUsageTransferError = useCallback(
    (error: unknown) => {
      const rawMessage =
        error instanceof Error ? error.message : String(error || t('common.unknown_error'));
      return rawMessage === 'usage_import_export_requires_usage_service'
        ? t('usage_stats.import_export_requires_usage_service')
        : rawMessage;
    },
    [t]
  );

  const handleUsageExport = useCallback(async () => {
    setUsageExporting(true);
    try {
      const response = await exportUsage();
      const timestamp = new Date().toISOString().replace(/[:.]/g, '-');
      downloadBlob({
        filename: response.filename || `usage-events-${timestamp}.jsonl`,
        blob: response.blob,
      });
      showNotification(t('usage_stats.export_success'), 'success');
    } catch (error: unknown) {
      const message = resolveUsageTransferError(error);
      showNotification(
        `${t('notification.download_failed')}${message ? `: ${message}` : ''}`,
        'error'
      );
    } finally {
      setUsageExporting(false);
    }
  }, [exportUsage, resolveUsageTransferError, showNotification, t]);

  const runUsageImport = useCallback(
    async (file: File) => {
      const runID = usageImportRunIDRef.current + 1;
      usageImportRunIDRef.current = runID;
      const controller = new AbortController();
      usageImportAbortRef.current = controller;
      setUsageImporting(true);
      setUsageImportTask((current) => ({
        file,
        progress:
          current?.file === file
            ? { ...current.progress, phase: 'preparing', error: undefined }
            : {
                sessionId: '',
                filename: file.name,
                phase: 'preparing',
                uploadedBytes: 0,
                totalBytes: file.size,
                percent: 0,
              },
      }));
      try {
        const result = await importUsage(file, {
          signal: controller.signal,
          onProgress: (progress) => {
            if (usageImportRunIDRef.current !== runID) return;
            setUsageImportTask({ file, progress });
          },
        });
        if (usageImportRunIDRef.current !== runID) return;
        const unsupported = result.unsupported ?? 0;
        showNotification(
          `${t('usage_stats.import_success', {
            added: result.added ?? 0,
            skipped: result.skipped ?? 0,
            total: result.total ?? 0,
            failed: result.failed ?? 0,
          })}${unsupported > 0 ? `, ${t('usage_stats.import_unsupported', { count: unsupported })}` : ''}`,
          (result.failed ?? 0) > 0 || unsupported > 0 ? 'warning' : 'success'
        );
        if (result.format?.startsWith('legacy') || (result.warnings ?? []).length > 0) {
          showNotification(t('usage_stats.import_legacy_warning'), 'warning');
        }
        await refreshAll();
        if (usageImportRunIDRef.current === runID) {
          setUsageImportTask(null);
        }
      } catch (error: unknown) {
        if (usageImportRunIDRef.current !== runID) return;
        if (isUsageImportPausedError(error)) {
          setUsageImportTask((current) =>
            current?.file === file
              ? { ...current, progress: { ...current.progress, phase: 'paused', error: undefined } }
              : current
          );
          return;
        }
        if (isUsageImportCancelledError(error)) {
          setUsageImportTask((current) =>
            current?.file === file
              ? {
                  ...current,
                  progress: { ...current.progress, phase: 'cancelled', error: undefined },
                }
              : current
          );
          showNotification(t('usage_stats.import_cancelled'), 'success');
          return;
        }
        const message = resolveUsageTransferError(error);
        setUsageImportTask((current) =>
          current?.file === file
            ? { ...current, progress: { ...current.progress, phase: 'failed', error: message } }
            : current
        );
        showNotification(
          `${t('notification.upload_failed')}${message ? `: ${message}` : ''}`,
          'error'
        );
      } finally {
        if (usageImportRunIDRef.current === runID) {
          usageImportAbortRef.current = null;
          setUsageImporting(false);
        }
      }
    },
    [importUsage, refreshAll, resolveUsageTransferError, showNotification, t]
  );

  const handleUsageImportPause = useCallback(() => {
    usageImportAbortRef.current?.abort();
  }, []);

  const handleUsageImportResume = useCallback(() => {
    if (!usageImportTask || usageImporting) return;
    void runUsageImport(usageImportTask.file);
  }, [runUsageImport, usageImportTask, usageImporting]);

  const handleUsageImportCancel = useCallback(async () => {
    const task = usageImportTask;
    if (!task || usageImportCancelPendingRef.current) return;
    usageImportCancelPendingRef.current = true;
    const runID = usageImportRunIDRef.current + 1;
    usageImportRunIDRef.current = runID;
    usageImportAbortRef.current?.abort();
    usageImportAbortRef.current = null;
    setUsageImporting(true);
    setUsageImportCancelling(true);
    let closeTask = false;
    try {
      if (task.progress.sessionId) {
        const cancelled = await cancelUsageImport(task.progress.sessionId, task.file);
        if (cancelled?.status === 'completed') {
          showNotification(
            t('usage_stats.import_completed_before_cancel', {
              added: cancelled.result?.added ?? 0,
              skipped: cancelled.result?.skipped ?? 0,
            }),
            'warning'
          );
          await refreshAll();
          closeTask = true;
        } else if (cancelled?.status === 'cancelled') {
          const uploadedBytes = cancelled.received_bytes;
          const totalBytes = cancelled.size_bytes || task.progress.totalBytes;
          setUsageImportTask((current) =>
            current?.file === task.file
              ? {
                  ...current,
                  progress: {
                    sessionId: cancelled.id,
                    filename: cancelled.filename || task.file.name,
                    phase: 'cancelled',
                    status: cancelled.status,
                    uploadedBytes,
                    totalBytes,
                    percent:
                      totalBytes > 0
                        ? uploadedBytes >= totalBytes
                          ? 100
                          : Math.max(0, Math.floor((uploadedBytes / totalBytes) * 100))
                        : 0,
                    retryable: cancelled.retryable,
                    result: cancelled.result,
                  },
                }
              : current
          );
          showNotification(t('usage_stats.import_cancelled'), 'success');
        } else {
          showNotification(t('usage_stats.import_cancelled'), 'success');
          closeTask = true;
        }
      } else {
        showNotification(t('usage_stats.import_cancelled'), 'success');
        closeTask = true;
      }
    } catch (error: unknown) {
      const message = resolveUsageTransferError(error);
      setUsageImportTask((current) =>
        current?.file === task.file
          ? { ...current, progress: { ...current.progress, phase: 'paused', error: message } }
          : current
      );
      showNotification(
        `${t('usage_stats.import_cancel_failed')}${message ? `: ${message}` : ''}`,
        'error'
      );
    } finally {
      usageImportCancelPendingRef.current = false;
      if (usageImportRunIDRef.current === runID) {
        setUsageImporting(false);
        setUsageImportCancelling(false);
        if (closeTask) {
          setUsageImportTask(null);
        }
      }
    }
  }, [
    cancelUsageImport,
    refreshAll,
    resolveUsageTransferError,
    showNotification,
    t,
    usageImportTask,
  ]);

  const handleUsageImportModalClose = useCallback(() => {
    if (!usageImporting && !usageImportCancelling) {
      setUsageImportTask(null);
    }
  }, [usageImportCancelling, usageImporting]);

  useEffect(
    () => () => {
      usageImportRunIDRef.current += 1;
      usageImportAbortRef.current?.abort();
    },
    []
  );

  const handleUsageImportClick = useCallback(() => {
    if (!requestMonitoringAvailability.available) {
      showNotification(t('usage_stats.import_export_requires_usage_service'), 'warning');
      return;
    }
    usageImportInputRef.current?.click();
  }, [requestMonitoringAvailability.available, showNotification, t]);

  const handleUsageImportChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      const file = event.target.files?.[0];
      event.target.value = '';
      if (!file) return;

      if (!isUsageImportFile(file)) {
        showNotification(t('usage_stats.import_invalid'), 'error');
        return;
      }
      showConfirmation({
        title: t('usage_stats.import_confirm_title'),
        message: t('usage_stats.import_confirm_body', { name: file.name }),
        confirmText: t('usage_stats.import'),
        variant: 'primary',
        onConfirm: () => runUsageImport(file),
      });
    },
    [runUsageImport, showConfirmation, showNotification, t]
  );

  if (monitoringUnavailable) {
    return (
      <div className={styles.page}>
        <MonitoringStatusHeader
          showLoadingOverlay={false}
          monitoringUnavailable={monitoringUnavailable}
          monitoringUnavailableTitle={monitoringUnavailableTitle}
          monitoringUnavailableBody={monitoringUnavailableBody}
          monitoringUnavailableAction={monitoringDisabledAction}
          t={t}
        />
      </div>
    );
  }

  return (
    <div className={styles.page}>
      <MonitoringStatusHeader
        showLoadingOverlay={false}
        monitoringUnavailable={monitoringUnavailable}
        monitoringUnavailableTitle={monitoringUnavailableTitle}
        monitoringUnavailableBody={monitoringUnavailableBody}
        monitoringUnavailableAction={monitoringDisabledAction}
        t={t}
      />

      <MonitoringDatabaseMaintenanceHint
        performanceDegraded={monitoringMaintenanceWarning}
        longRange={monitoringMaintenanceLongRange}
        bannerCollapsed={maintenanceBannerCollapsed}
        maintenanceActive={maintenanceActive}
        canStart={Boolean(canControlMaintenance && maintenanceExecution?.canStart)}
        actionPending={maintenanceActionPending}
        subscribeGapWarning={Boolean(maintenanceExecution?.subscribeGapWarning)}
        onStart={() => {
          void runMaintenance?.({
            acknowledgeSubscribeGap: Boolean(maintenanceExecution?.subscribeGapWarning),
          }).then((next) => {
            if (!isDatabaseMaintenanceExecutionActive(next?.execution)) {
              setMaintenanceBannerCollapsed?.(false);
            }
          });
        }}
        onShowDetails={() => setMaintenanceBannerCollapsed?.(false)}
      />

      <PageControlBar
        ariaLabel={t('common.action')}
        topRowClassName={styles.controlBarTopRow}
        leadingClassName={styles.controlBarLeading}
        actionsClassName={styles.controlBarActions}
        toolbarClassName={styles.controlBarToolbar}
        leading={
          <MonitoringStatusSummary
            connectionTone={connectionTone}
            connectionLabel={connectionLabel}
            lastRefreshedAt={monitoringLastRefreshedAt}
            locale={i18n.language}
            scopedFailureCount={scopedFailureCount}
            totalCalls={scopedSummary.totalCalls}
            t={t}
          />
        }
        actions={
          <MonitoringActionBar
            usageTransferAvailable={usageTransferAvailable}
            usageExporting={usageExporting}
            usageImporting={usageImporting}
            loggingToFile={isFileLogsAvailable(config)}
            modelPricesAvailable={requestMonitoringAvailability.modelPricesAvailable}
            usageImportInputRef={usageImportInputRef}
            t={t}
            onUsageExport={handleUsageExport}
            onUsageImportClick={handleUsageImportClick}
            onUsageImportChange={handleUsageImportChange}
          />
        }
        toolbar={
          <MonitoringFiltersPanel
            timeRange={timeRange}
            customRange={customTimeRange}
            autoRefreshMs={autoRefreshMs}
            selectedAccount={selectedAccount}
            selectedProvider={selectedProvider}
            selectedModel={selectedModel}
            selectedChannel={selectedChannel}
            selectedApiKeyHash={selectedApiKeyHash}
            selectedApiKeyHashes={activeScopedApiKeyHashes}
            selectedStatus={selectedStatus}
            searchInput={searchInput}
            accountOptions={accountOptions}
            providerOptions={providerOptions}
            modelOptions={modelOptions}
            channelOptions={channelOptions}
            apiKeyOptions={apiKeyOptions}
            statusOptions={statusOptions}
            combinedError={combinedError}
            usageStatisticsEnabled={config === null ? true : Boolean(config.usageStatisticsEnabled)}
            overallLoading={overallLoading}
            activeDrilldownFilters={[
              ...(drilldownAuthIndex
                ? [
                    {
                      key: 'auth_index',
                      label: t('monitoring.drilldown_chip.auth_index'),
                      value: drilldownAuthIndex,
                      onClear: () => {
                        setDrilldownAuthIndex('');
                        stripQueryParams('auth_index');
                      },
                    },
                  ]
                : []),
              ...(drilldownAuthFile
                ? [
                    {
                      key: 'auth_file',
                      label: t('monitoring.drilldown_chip.auth_file'),
                      value: drilldownAuthFile,
                      onClear: () => {
                        setDrilldownAuthFile('');
                        stripQueryParams('auth_file');
                      },
                    },
                  ]
                : []),
              ...(drilldownClientCategory
                ? [
                    {
                      key: 'client_category',
                      label: t('monitoring.drilldown_chip.client_category'),
                      value: drilldownClientCategory,
                      onClear: () => {
                        setDrilldownClientCategory('');
                        stripQueryParams('client_category');
                      },
                    },
                  ]
                : []),
              ...(drilldownFailCode
                ? [
                    {
                      key: 'fail_code',
                      label: t('monitoring.drilldown_chip.fail_code'),
                      value: drilldownFailCode,
                      onClear: () => {
                        setDrilldownFailCode('');
                        stripQueryParams('fail_code');
                      },
                    },
                  ]
                : []),
              ...(drilldownProjectId
                ? [
                    {
                      key: 'project_id',
                      label: t('monitoring.drilldown_chip.project_id'),
                      value: drilldownProjectId,
                      onClear: () => {
                        setDrilldownProjectId('');
                        stripQueryParams('project_id');
                      },
                    },
                  ]
                : []),
              ...(drilldownRequestType
                ? [
                    {
                      key: 'request_type',
                      label: t('monitoring.drilldown_chip.request_type'),
                      value: drilldownRequestType,
                      onClear: () => {
                        setDrilldownRequestType('');
                        stripQueryParams('request_type');
                      },
                    },
                  ]
                : []),
              ...(drilldownMinLatencyMs
                ? [
                    {
                      key: 'min_latency_ms',
                      label: t('monitoring.drilldown_chip.min_latency_ms'),
                      value: String(drilldownMinLatencyMs),
                      onClear: () => {
                        setDrilldownMinLatencyMs(undefined);
                        stripQueryParams('min_latency_ms');
                      },
                    },
                  ]
                : []),
              ...(drilldownCacheStatus
                ? [
                    {
                      key: 'cache_status',
                      label: t('monitoring.drilldown_chip.cache_status'),
                      value: drilldownCacheStatus,
                      onClear: () => {
                        setDrilldownCacheStatus('');
                        stripQueryParams('cache_status');
                      },
                    },
                  ]
                : []),
            ]}
            t={t}
            onTimeRangeChange={handleTimeRangeChange}
            onCustomRangeApply={handleCustomRangeApply}
            onAutoRefreshChange={handleAutoRefreshChange}
            onRefreshAll={handleManualRefreshAll}
            onAccountFilterChange={handleAccountFilterChange}
            onProviderChange={handleProviderChange}
            onModelChange={handleModelChange}
            onChannelChange={handleChannelChange}
            onApiKeyChange={handleApiKeyFilterChange}
            onApiKeyHashesChange={handleApiKeyHashesChange}
            onStatusChange={handleStatusChange}
            onSearchChange={handleSearchChange}
            onClearFilters={clearFilters}
          />
        }
      />

      <UsageCoverageWarning
        coverage={monitoringCoverage}
        storageKey="monitoring.coverage_warning_dismissed"
        t={t}
      />

      <MonitoringSummarySection
        primaryCards={primarySummaryCards}
        secondaryCards={secondarySummaryCards}
      />

      <MonitoringDataPanel
        tabs={dataTabs}
        activeTab={activeDataTab}
        onTabChange={handleDataTabChange}
        ariaLabel={t('monitoring.data_tabs_aria_label')}
        actions={dataPanelActions}
        renderContent={(tab) => {
          if (tab === 'accounts') {
            return (
              <AccountOverviewPanel
                embedded
                mode={accountOverviewMode}
                accountDisplayMode={accountDisplayMode}
                columns={accountOverviewColumns}
                rows={sortedAccountRows}
                pagination={accountPagination}
                accountSort={effectiveAccountSort}
                accountSortOptions={accountSortOptions}
                expandedAccounts={expandedAccounts}
                focusedAccountId={focusedAccountId}
                accountAuthStateByRowId={accountAuthStateByRowId}
                accountStatusDataByRowId={accountStatusDataByRowId}
                emptyAccountStatusData={emptyAccountStatusData}
                accountQuotaStatesByRowId={accountQuotaStatesByRowIdWithObservedHeaders}
                accountPageSize={accountPageSize}
                accountPageSizeOptions={accountPageSizeOptions}
                accountOverviewScopeText={accountOverviewScopeText}
                hasPrices={hasPrices}
                pricingUnavailable={pricingUnavailable}
                locale={i18n.language}
                emptyState={renderMonitoringEmptyState()}
                t={t}
                onAccountSortKeyChange={handleAccountSortKeyChange}
                onModeChange={setAccountOverviewMode}
                onAccountDisplayModeChange={setAccountDisplayMode}
                onAccountSort={handleAccountSort}
                onLoadAccountQuota={loadAccountQuota}
                onToggleExpanded={toggleAccountExpanded}
                onFocusAccount={focusAccount}
                onPageChange={handleAccountPageChange}
                onPageSizeChange={handleAccountPageSizeChange}
              />
            );
          }

          if (tab === 'apiKeys') {
            return (
              <ApiKeySummaryPanel
                embedded
                rows={apiKeyRows}
                columns={apiKeyOverviewColumns}
                pagination={apiKeyPagination}
                expandedApiKeys={expandedApiKeys}
                hasPrices={hasPrices}
                pricingUnavailable={pricingUnavailable}
                locale={i18n.language}
                pageSize={apiKeyPageSize}
                pageSizeOptions={ACCOUNT_OVERVIEW_TABLE_PAGE_SIZE_OPTIONS}
                emptyState={renderMonitoringEmptyState()}
                t={t}
                onToggleApiKey={toggleApiKeyExpanded}
                onPageChange={handleApiKeyPageChange}
                onPageSizeChange={handleApiKeyPageSizeChange}
              />
            );
          }

          return (
            <RealtimeEventsPanel
              embedded
              rows={realtimeLogRows}
              pagination={realtimePagination}
              pageSize={realtimePageSize}
              scopedFailureCount={scopedFailureCount}
              failedOnlyActive={failedOnlyActive}
              eventsHasMore={eventsHasMore}
              eventsLoadingMore={eventsLoadingMore}
              eventsRetentionLimited={eventsRetentionLimited}
              eventsTotalCount={eventsTotalCount}
              eventsLoadedCount={eventsLoadedCount}
              overallLoading={overallLoading}
              hasPrices={rawHasPrices}
              pricingUnavailable={pricingUnavailable}
              accountDisplayMode={accountDisplayMode}
              locale={i18n.language}
              emptyState={renderMonitoringEmptyState()}
              t={t}
              onToggleFailedOnly={toggleFailedOnly}
              onAccountDisplayModeChange={setAccountDisplayMode}
              onPageChange={setRealtimePage}
              onPageSizeChange={handleRealtimePageSizeChange}
              onLoadMoreEvents={loadMoreEvents}
            />
          );
        }}
      />

      <UsageImportProgressModal
        open={Boolean(usageImportTask) && isCurrentLayer}
        progress={usageImportTask?.progress ?? null}
        busy={usageImportCancelling}
        onPause={handleUsageImportPause}
        onResume={handleUsageImportResume}
        onCancel={() => void handleUsageImportCancel()}
        onClose={handleUsageImportModalClose}
      />
    </div>
  );
}
