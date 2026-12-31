import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router-dom';
import {
  MetricSummaryGrid,
  type MetricSummaryCardProps,
} from '@/components/common/MetricSummaryCard';
import { PageControlBar } from '@/components/common/PageControlBar';
import { LocalizedPaginationFooter } from '@/components/common/LocalizedPaginationFooter';
import { WorkspaceListPanel } from '@/components/common/WorkspaceListPanel';
import { SplashScreen } from '@/components/common/SplashScreen';
import { useDatabaseMaintenance } from '@/components/common/useDatabaseMaintenance';
import {
  DRAWER_WIDTH,
  DrawerActionFooter,
  DrawerBodyShell,
  DrawerCopyableMeta,
  DrawerIdentityHeader,
  DrawerStatusPill,
  DrawerViewport,
  useDrawerSubViewEscape,
  type DrawerStatusTone,
} from '@/components/common/WorkspaceDrawer';
import { Button } from '@/components/ui/Button';
import { Drawer } from '@/components/ui/Drawer';
import { EmptyState } from '@/components/ui/EmptyState';
import { Modal } from '@/components/ui/Modal';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { Select } from '@/components/ui/Select';
import { WorkspaceTableSkeleton } from '@/components/ui/Skeleton';
import {
  IconCheck,
  IconChevronRight,
  IconCircleHelp,
  IconClock,
  IconCopy,
  IconEye,
  IconEyeOff,
  IconPlus,
  IconRefreshCw,
  IconSearch,
  IconTrash2,
  IconTriangleAlert,
  IconX,
} from '@/components/ui/icons';
import { useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { useIsRouteActive } from '@/router/routeActivity';
import { normalizeHistoricalBackfillPercent } from '@/services/api/historicalBackfill';
import {
  isCredentialHistoryUpgradeWaiting,
  type CredentialHistoryDisplayMode,
} from '@/services/api/credentialHistory';
import {
  getUsageServiceErrorCode,
  usageServiceApi,
  type UsageArchivePreview,
  type UsageArchiveRunSummary,
  type UsageArchiveStatusSummary,
  type UsageMaintenanceStatus,
  type UsageServiceStatus,
} from '@/services/api/usageService';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import { invalidateUsageAnalyticsCaches } from '@/services/cache/swrInvalidation';
import { useAuthStore, useNotificationStore } from '@/stores';
import {
  usePluginCatalogStore,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import { useThemeStore } from '@/stores/useThemeStore';
import { copyToClipboard } from '@/utils/clipboard';
import { formatDateTime, formatFileSize } from '@/utils/format';
import {
  CredentialHistoryPanel,
  type CredentialHistoryConfirmOptions,
} from './components/CredentialHistoryPanel';
import { CredentialHistoryToolbar } from './components/CredentialHistoryToolbar';
import {
  buildHistoryFilterTabs,
  buildHistoryProviderOptions,
  filterHistoryItemsByScope,
  sortCredentialHistoryItems,
  type HistoryFilterGroup,
} from './components/credentialHistoryModel';
import { useCredentialHistory } from './hooks/useCredentialHistory';
import { UsageMaintenanceCreateDrawerContent } from './UsageMaintenanceCreateDrawerContent';
import { UsageMaintenanceDiagnosticsSection } from './UsageMaintenanceDiagnosticsSection';
import {
  UsageMaintenanceDeleteConfirmationView,
  UsageMaintenanceRunDrawerContent,
} from './UsageMaintenanceRunDrawerContent';
import { UsageMaintenanceTransferSection } from './UsageMaintenanceTransferSection';
import {
  actionRequiresMigrationReady,
  archiveHistoryFilterStatus,
  resumeExpectedStage,
  filterArchiveRunsByQuery,
  getArchiveRunAction,
  getArchiveRunPresentationStage,
  isArchiveRunActiveStatus,
  isArchiveRunCancellable,
  parseUsageMaintenanceTab,
  pickFreshestArchiveStatus,
  recommendRetentionDays,
  resolveArchiveProgressPresentation,
  resolveRawEventRange,
  resolveRetentionCutoff,
  sumStatusCounts,
  toLocalDateTimeValue,
  type ArchiveHistoryFilter,
  type ArchiveHistorySource,
  type MaintenanceIntent,
  type RetentionSelection,
  type UsageMaintenanceTab,
} from './usageMaintenanceModel';
import {
  ARCHIVE_STATUS_FILTERS,
  PAGE_SIZE_OPTIONS,
  readUsageMaintenanceUiState,
  writeUsageMaintenanceUiState,
} from './usageMaintenanceUiState';
import styles from './UsageMaintenancePage.module.scss';

function extractHttpStatus(error: unknown): number | undefined {
  if (!error || typeof error !== 'object') return undefined;
  const errObj = error as { status?: unknown; response?: { status?: unknown } };
  if (typeof errObj.status === 'number') return errObj.status;
  if (typeof errObj.response?.status === 'number') return errObj.response.status;
  return undefined;
}

function getRunStatusToneClass(status: string): string {
  if (status === 'completed' || status === 'verified' || status === 'archived') {
    return styles.statusSuccess;
  }
  if (status === 'failed') return styles.statusDanger;
  if (status === 'cancelled') return styles.statusNeutral;
  if (status === 'archiving' || status === 'verifying' || status === 'deleting') {
    return styles.statusWarning;
  }
  return styles.statusNeutral;
}

export function UsageMaintenancePage() {
  const connectionScope = useAuthStore(
    (state) => `${state.sessionMode}:${state.apiBase}:${state.managementKey ? 'auth' : 'anon'}`
  );
  const { managerServiceBase } = usePanelFeatureAvailability();
  return <UsageMaintenancePageContent key={`${connectionScope}:${managerServiceBase}`} />;
}

function resolveUsageRunDrawerTone(status: string): DrawerStatusTone {
  if (status === 'completed' || status === 'verified' || status === 'archived') {
    return 'success';
  }
  if (status === 'failed') return 'danger';
  if (status === 'cancelled') return 'neutral';
  if (status === 'archiving' || status === 'verifying' || status === 'deleting') {
    return 'warning';
  }
  return 'info';
}

function UsageMaintenanceSubViewEscape({
  createConfirmStep,
  createWorking,
  onBackCreateConfirm,
  deleteStepOpen,
  deleteWorking,
  onBackDeleteConfirm,
}: {
  createConfirmStep: boolean;
  createWorking: boolean;
  onBackCreateConfirm: () => void;
  deleteStepOpen: boolean;
  deleteWorking: boolean;
  onBackDeleteConfirm: () => void;
}) {
  useDrawerSubViewEscape(createConfirmStep, onBackCreateConfirm, createWorking);
  useDrawerSubViewEscape(deleteStepOpen, onBackDeleteConfirm, deleteWorking);
  return null;
}

function UsageMaintenancePageContent() {
  const { t, i18n } = useTranslation();
  const isRouteActive = useIsRouteActive();
  const [searchParams, setSearchParams] = useSearchParams();
  const sessionMode = useAuthStore((state) => state.sessionMode);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const hideConfirmation = useNotificationStore((state) => state.hideConfirmation);
  const featureAvailability = usePanelFeatureAvailability();
  const maintenanceContext = useDatabaseMaintenance();
  const managerBase = featureAvailability.managerServiceBase;

  const activeTab = parseUsageMaintenanceTab(searchParams.get('tab'));
  const isAccountLinksTab = activeTab === 'account-links';
  const selectedRunId = isAccountLinksTab ? null : searchParams.get('run');
  const activeTabRef = useRef<UsageMaintenanceTab>(activeTab);
  activeTabRef.current = activeTab;
  const [documentVisible, setDocumentVisible] = useState(
    () => typeof document === 'undefined' || document.visibilityState !== 'hidden'
  );
  useEffect(() => {
    if (typeof document === 'undefined') return;
    const updateVisibility = () => setDocumentVisible(document.visibilityState !== 'hidden');
    document.addEventListener('visibilitychange', updateVisibility);
    return () => document.removeEventListener('visibilitychange', updateVisibility);
  }, []);

  const [accountDisplayMode, setAccountDisplayMode] =
    useState<CredentialHistoryDisplayMode>('masked');
  const [historySearchQuery, setHistorySearchQuery] = useState('');
  const [historyProviderFilter, setHistoryProviderFilter] = useState('all');
  const [historyFilterGroup, setHistoryFilterGroup] = useState<HistoryFilterGroup>('all');
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const pluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const plugins = usePluginCatalogStore((state) => state.plugins);
  const manifestsByPluginId = usePluginCatalogStore((state) => state.manifestsByPluginId);
  const historyPluginCatalog = useMemo<PluginCatalogSelectorState>(
    () => ({ pluginsEnabled, plugins, manifestsByPluginId }),
    [manifestsByPluginId, plugins, pluginsEnabled]
  );

  const credentialHistoryEnabled =
    !__PANEL_LITE__ &&
    !featureAvailability.checking &&
    connectionStatus === 'connected' &&
    featureAvailability.managerServiceAvailable === true &&
    Boolean(managerBase) &&
    Boolean(managementKey);
  const credentialHistory = useCredentialHistory({
    enabled: credentialHistoryEnabled,
    serviceBase: managerBase,
    managementKey,
    active: isRouteActive && documentVisible,
    displayMode: accountDisplayMode,
    onNotify: showNotification,
    t,
  });
  const accountLinksUnavailable = !credentialHistoryEnabled || credentialHistory.unavailable;
  const refreshCredentialHistory = credentialHistory.refresh;
  const prevActiveTabRef = useRef<UsageMaintenanceTab>(activeTab);
  useEffect(() => {
    const becameAccountLinks =
      prevActiveTabRef.current !== 'account-links' && activeTab === 'account-links';
    prevActiveTabRef.current = activeTab;
    if (becameAccountLinks && !accountLinksUnavailable && isRouteActive && documentVisible) {
      void refreshCredentialHistory();
    }
  }, [
    accountLinksUnavailable,
    activeTab,
    documentVisible,
    isRouteActive,
    refreshCredentialHistory,
  ]);
  const sortedHistoryItems = useMemo(
    () =>
      accountLinksUnavailable
        ? []
        : sortCredentialHistoryItems(credentialHistory.status?.items ?? []),
    [accountLinksUnavailable, credentialHistory.status?.items]
  );
  const historyProviderOptions = useMemo(
    () =>
      buildHistoryProviderOptions({
        items: sortedHistoryItems,
        providerFilter: historyProviderFilter,
        resolvedTheme,
        locale: i18n.language,
        pluginCatalog: historyPluginCatalog,
        apiBase,
        t,
      }),
    [
      apiBase,
      historyPluginCatalog,
      historyProviderFilter,
      i18n.language,
      resolvedTheme,
      sortedHistoryItems,
      t,
    ]
  );
  const scopedHistoryItems = useMemo(
    () =>
      filterHistoryItemsByScope({
        items: sortedHistoryItems,
        providerFilter: historyProviderFilter,
        searchQuery: historySearchQuery,
        displayMode: accountDisplayMode,
      }),
    [accountDisplayMode, historyProviderFilter, historySearchQuery, sortedHistoryItems]
  );
  const historyFilterTabs = useMemo(
    () =>
      buildHistoryFilterTabs({
        items: sortedHistoryItems,
        scopedItems: scopedHistoryItems,
        filterGroup: historyFilterGroup,
        t,
      }),
    [historyFilterGroup, scopedHistoryItems, sortedHistoryItems, t]
  );
  const resetHistoryFilters = useCallback(() => {
    setHistorySearchQuery('');
    setHistoryProviderFilter('all');
    setHistoryFilterGroup('all');
  }, []);
  const needsReviewCount = useMemo(() => {
    if (accountLinksUnavailable) return 0;
    const items = credentialHistory.status?.items;
    if (!items || items.length === 0) return 0;
    let count = 0;
    for (const item of items) {
      if (item.state === 'needs_review') count += 1;
    }
    return count;
  }, [accountLinksUnavailable, credentialHistory.status?.items]);
  const formatTimestamp = useCallback(
    (value?: number) => (value ? formatDateTime(new Date(value), i18n.language) : '—'),
    [i18n.language]
  );

  // Archive history filters & cursor pagination
  const initialUiState = useMemo(() => readUsageMaintenanceUiState(), []);
  const [statusFilter, setStatusFilter] = useState<ArchiveHistoryFilter>(
    initialUiState.statusFilter
  );
  const [sourceFilter, setSourceFilter] = useState<ArchiveHistorySource>(
    initialUiState.sourceFilter
  );
  const [searchQuery, setSearchQuery] = useState('');
  const [pageSize, setPageSize] = useState<number>(initialUiState.pageSize);
  const [currentCursor, setCurrentCursor] = useState<string | undefined>(undefined);
  const [cursorStack, setCursorStack] = useState<string[]>([]);

  useEffect(() => {
    writeUsageMaintenanceUiState({ pageSize, statusFilter, sourceFilter });
  }, [pageSize, sourceFilter, statusFilter]);

  const swrScopeKey = buildSwrScopeKey([apiBase, managerBase, managementKey]);
  const swrQueryKey = useMemo(
    () =>
      [
        'usage-maintenance',
        {
          pageSize,
          statusFilter,
          sourceFilter,
          currentCursor: currentCursor ?? '',
        },
      ] as const,
    [currentCursor, pageSize, sourceFilter, statusFilter]
  );

  interface UsageMaintenanceCachePayload {
    maintenance: UsageMaintenanceStatus;
    runs: UsageArchiveRunSummary[];
    runsTotal: number;
    statusCounts?: Record<string, number>;
    nextCursor?: string;
    serviceStatus: UsageServiceStatus | null;
  }

  const [initialCacheSnapshot] = useState(() =>
    managerBase && managementKey
      ? readSwrSnapshot<UsageMaintenanceCachePayload>(swrScopeKey, swrQueryKey)
      : null
  );

  const [maintenance, setMaintenance] = useState<UsageMaintenanceStatus | null>(
    () => initialCacheSnapshot?.data.maintenance ?? null
  );
  const [serviceStatus, setServiceStatus] = useState<UsageServiceStatus | null>(
    () => initialCacheSnapshot?.data.serviceStatus ?? null
  );
  const [runs, setRuns] = useState<UsageArchiveRunSummary[]>(
    () => initialCacheSnapshot?.data.runs ?? []
  );
  const [runsTotal, setRunsTotal] = useState(() => initialCacheSnapshot?.data.runsTotal ?? 0);
  const [statusCounts, setStatusCounts] = useState<Record<string, number> | undefined>(
    () => initialCacheSnapshot?.data.statusCounts
  );
  const [nextCursor, setNextCursor] = useState<string | undefined>(
    () => initialCacheSnapshot?.data.nextCursor
  );
  const [loaded, setLoaded] = useState(() => Boolean(initialCacheSnapshot));
  const [loading, setLoading] = useState(() =>
    Boolean(
      !initialCacheSnapshot &&
      !featureAvailability.checking &&
      featureAvailability.managerServiceAvailable &&
      !isAccountLinksTab
    )
  );
  const [refreshing, setRefreshing] = useState(false);
  const [unsupported, setUnsupported] = useState(false);
  const [loadError, setLoadError] = useState('');
  const prevSwrScopeKeyRef = useRef(swrScopeKey);
  const swrQueryKeyRef = useRef(swrQueryKey);
  useLayoutEffect(() => {
    swrQueryKeyRef.current = swrQueryKey;
  }, [swrQueryKey]);
  useLayoutEffect(() => {
    if (prevSwrScopeKeyRef.current === swrScopeKey) {
      return;
    }
    prevSwrScopeKeyRef.current = swrScopeKey;
    requestSeqRef.current += 1;
    const nextSnapshot =
      managerBase && managementKey
        ? readSwrSnapshot<UsageMaintenanceCachePayload>(swrScopeKey, swrQueryKeyRef.current)
        : null;
    if (nextSnapshot) {
      setMaintenance(nextSnapshot.data.maintenance);
      setServiceStatus(nextSnapshot.data.serviceStatus);
      setRuns(nextSnapshot.data.runs);
      setRunsTotal(nextSnapshot.data.runsTotal);
      setStatusCounts(nextSnapshot.data.statusCounts);
      setNextCursor(nextSnapshot.data.nextCursor);
      setLoaded(true);
      setLoading(false);
    } else {
      setMaintenance(null);
      setServiceStatus(null);
      setRuns([]);
      setRunsTotal(0);
      setStatusCounts(undefined);
      setNextCursor(undefined);
      setLoaded(false);
      setLoading(
        Boolean(
          !featureAvailability.checking &&
          featureAvailability.managerServiceAvailable &&
          activeTabRef.current !== 'account-links'
        )
      );
    }
    setUnsupported(false);
    setLoadError('');
    setRefreshing(false);
  }, [
    featureAvailability.checking,
    featureAvailability.managerServiceAvailable,
    managementKey,
    managerBase,
    swrScopeKey,
  ]);

  // Create archive drawer state
  const [createDrawerOpen, setCreateDrawerOpen] = useState(false);
  const [createConfirmStep, setCreateConfirmStep] = useState(false);
  const [createIntent, setCreateIntent] = useState<MaintenanceIntent>('archive');
  const [retentionSelection, setRetentionSelection] = useState<RetentionSelection>(30);
  const [referenceNowMS, setReferenceNowMS] = useState(() => Date.now());
  const [customCutoff, setCustomCutoff] = useState(() =>
    toLocalDateTimeValue(Date.now() - 30 * 24 * 60 * 60 * 1000)
  );
  const [preview, setPreview] = useState<UsageArchivePreview | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [previewRefreshToken, setPreviewRefreshToken] = useState(0);
  const [createWorking, setCreateWorking] = useState(false);
  const createAbortRef = useRef<AbortController | null>(null);
  const previewAbortRef = useRef<AbortController | null>(null);
  // Run actions, detail drawer, delete & cancel confirmations
  const [actingRunId, setActingRunId] = useState('');
  const [detailStatus, setDetailStatus] = useState<UsageArchiveStatusSummary | null>(null);
  const [operationArchive, setOperationArchive] = useState<UsageArchiveStatusSummary | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');
  const [deleteTargetRun, setDeleteTargetRun] = useState<UsageArchiveRunSummary | null>(null);
  const [deleteAcknowledged, setDeleteAcknowledged] = useState(false);
  const [cancelTargetRun, setCancelTargetRun] = useState<UsageArchiveRunSummary | null>(null);
  const [postDeleteNoticeVisible, setPostDeleteNoticeVisible] = useState(false);

  const mountedRef = useRef(true);
  const requestSeqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      createAbortRef.current?.abort();
      previewAbortRef.current?.abort();
    };
  }, []);

  type AccountLinksConfirmationOptions = CredentialHistoryConfirmOptions & {
    onCancel?: () => void;
  };

  const accountLinksConnectionKey = `${sessionMode}\u001f${apiBase}\u001f${managerBase}\u001f${managementKey}\u001f${connectionStatus}`;
  const isRouteActiveRef = useRef(isRouteActive);
  const managerBaseRef = useRef(managerBase);
  const accountLinksUnavailableRef = useRef(accountLinksUnavailable);
  const accountLinksConnectionKeyRef = useRef(accountLinksConnectionKey);
  isRouteActiveRef.current = isRouteActive;
  managerBaseRef.current = managerBase;
  accountLinksUnavailableRef.current = accountLinksUnavailable;
  accountLinksConnectionKeyRef.current = accountLinksConnectionKey;

  const accountLinksConfirmGenerationRef = useRef(0);
  const ownedAccountLinksConfirmationRef = useRef<AccountLinksConfirmationOptions | null>(null);

  const closeOwnedAccountLinksConfirmation = useCallback(() => {
    accountLinksConfirmGenerationRef.current += 1;
    const owned = ownedAccountLinksConfirmationRef.current;
    ownedAccountLinksConfirmationRef.current = null;
    if (!owned) return;
    const current = useNotificationStore.getState().confirmation;
    if (current.isOpen && current.options === owned) {
      hideConfirmation();
    }
  }, [hideConfirmation]);

  const handleShowAccountLinksConfirmation = useCallback(
    (options: CredentialHistoryConfirmOptions) => {
      if (
        !mountedRef.current ||
        !isRouteActiveRef.current ||
        activeTabRef.current !== 'account-links' ||
        accountLinksUnavailableRef.current
      ) {
        return;
      }

      const generation = ++accountLinksConfirmGenerationRef.current;
      const expectedConnectionKey = accountLinksConnectionKeyRef.current;
      let settled = false;

      const wrappedOptions: AccountLinksConfirmationOptions = {
        ...options,
        onCancel: () => {
          if (ownedAccountLinksConfirmationRef.current === wrappedOptions) {
            ownedAccountLinksConfirmationRef.current = null;
          }
          if (accountLinksConfirmGenerationRef.current === generation) {
            accountLinksConfirmGenerationRef.current += 1;
          }
        },
        onConfirm: async () => {
          if (settled) return;
          const liveAuth = useAuthStore.getState();
          const liveConnectionKey = `${liveAuth.sessionMode}\u001f${liveAuth.apiBase}\u001f${managerBaseRef.current}\u001f${liveAuth.managementKey}\u001f${liveAuth.connectionStatus}`;
          if (
            !mountedRef.current ||
            !isRouteActiveRef.current ||
            activeTabRef.current !== 'account-links' ||
            accountLinksUnavailableRef.current ||
            accountLinksConfirmGenerationRef.current !== generation ||
            accountLinksConnectionKeyRef.current !== expectedConnectionKey ||
            liveConnectionKey !== expectedConnectionKey ||
            ownedAccountLinksConfirmationRef.current !== wrappedOptions ||
            useNotificationStore.getState().confirmation.options !== wrappedOptions
          ) {
            return;
          }
          settled = true;
          accountLinksConfirmGenerationRef.current += 1;
          try {
            await options.onConfirm();
          } finally {
            if (ownedAccountLinksConfirmationRef.current === wrappedOptions) {
              ownedAccountLinksConfirmationRef.current = null;
            }
          }
        },
      };

      ownedAccountLinksConfirmationRef.current = wrappedOptions;
      showConfirmation(wrappedOptions);
      if (useNotificationStore.getState().confirmation.options !== wrappedOptions) {
        if (ownedAccountLinksConfirmationRef.current === wrappedOptions) {
          ownedAccountLinksConfirmationRef.current = null;
        }
        if (accountLinksConfirmGenerationRef.current === generation) {
          accountLinksConfirmGenerationRef.current += 1;
        }
      }
    },
    [showConfirmation]
  );

  useLayoutEffect(() => {
    return () => {
      closeOwnedAccountLinksConfirmation();
    };
  }, [closeOwnedAccountLinksConfirmation]);

  const prevAccountLinksConfirmContextRef = useRef({
    isAccountLinksTab,
    isRouteActive,
    connectionKey: accountLinksConnectionKey,
    unavailable: accountLinksUnavailable,
  });
  useLayoutEffect(() => {
    const prev = prevAccountLinksConfirmContextRef.current;
    prevAccountLinksConfirmContextRef.current = {
      isAccountLinksTab,
      isRouteActive,
      connectionKey: accountLinksConnectionKey,
      unavailable: accountLinksUnavailable,
    };
    const leftTab = prev.isAccountLinksTab && !isAccountLinksTab;
    const deactivatedRoute = prev.isRouteActive && !isRouteActive;
    const connectionChanged = prev.connectionKey !== accountLinksConnectionKey;
    const becameUnavailable = !prev.unavailable && accountLinksUnavailable;
    if (leftTab || deactivatedRoute || connectionChanged || becameUnavailable) {
      closeOwnedAccountLinksConfirmation();
      if (accountDisplayMode === 'full') {
        setAccountDisplayMode('masked');
        setHistorySearchQuery('');
      }
    }
  }, [
    accountDisplayMode,
    accountLinksConnectionKey,
    accountLinksUnavailable,
    closeOwnedAccountLinksConfirmation,
    isAccountLinksTab,
    isRouteActive,
  ]);

  const resolveApiError = useCallback(
    (error: unknown, fallbackKey = 'usage_service_errors.request_failed') => {
      const code = getUsageServiceErrorCode(error);
      const status = extractHttpStatus(error);
      if (code === 'request_failed' || status === 500) {
        return t('usage_maintenance.error_server_internal');
      }
      if (code) {
        return t(`usage_service_errors.${code}`, {
          defaultValue: t(fallbackKey, { defaultValue: 'Request failed.' }),
        });
      }
      if (error instanceof Error && error.message) return error.message;
      return t(fallbackKey, { defaultValue: 'Request failed.' });
    },
    [t]
  );

  const loadWorkspace = useCallback(
    async (isBackground = false) => {
      if (!managerBase || !managementKey) return;
      if (
        !mountedRef.current ||
        !isRouteActiveRef.current ||
        activeTabRef.current === 'account-links'
      ) {
        if (isBackground) {
          requestSeqRef.current += 1;
          invalidateSwr('usage-maintenance', swrScopeKey);
          if (mountedRef.current) {
            setLoading(false);
            setRefreshing(false);
          }
        }
        return;
      }
      const reqId = ++requestSeqRef.current;
      const cached = readSwrSnapshot<UsageMaintenanceCachePayload>(swrScopeKey, swrQueryKey);
      if (!isBackground && cached) {
        setUnsupported(false);
        setMaintenance(cached.data.maintenance);
        setRuns(cached.data.runs);
        setRunsTotal(cached.data.runsTotal);
        setStatusCounts(cached.data.statusCounts);
        setNextCursor(cached.data.nextCursor);
        if (cached.data.serviceStatus) setServiceStatus(cached.data.serviceStatus);
        setLoaded(true);
        if (!cached.isStale) {
          setLoadError('');
          setLoading(false);
          setRefreshing(false);
          return;
        }
      }
      if (isBackground) {
        invalidateSwr('usage-maintenance', swrScopeKey);
        setRefreshing(true);
      } else if (cached) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setLoadError('');
      const swrWriteToken = captureSwrWriteToken(swrScopeKey, swrQueryKey);

      try {
        const [maintRes, listRes, statusRes] = await trackSwrActivity(
          Promise.all([
            usageServiceApi.getMaintenanceStatus(managerBase, managementKey),
            usageServiceApi.listArchives(managerBase, managementKey, {
              limit: pageSize,
              status: archiveHistoryFilterStatus(statusFilter),
              mode: sourceFilter === 'all' ? undefined : sourceFilter,
              ...(currentCursor ? { cursor: currentCursor } : {}),
            }),
            usageServiceApi.getStatus(managerBase, managementKey).catch(() => null),
          ])
        );
        if (!mountedRef.current || reqId !== requestSeqRef.current) return;
        setUnsupported(false);
        setMaintenance(maintRes);
        setRuns(listRes.runs);
        setRunsTotal(listRes.total);
        setStatusCounts(listRes.status_counts);
        setNextCursor(listRes.next_cursor);
        if (statusRes) setServiceStatus(statusRes);
        setLoaded(true);
        writeSwrSnapshot<UsageMaintenanceCachePayload>(
          swrScopeKey,
          swrQueryKey,
          {
            maintenance: maintRes,
            runs: listRes.runs,
            runsTotal: listRes.total,
            statusCounts: listRes.status_counts,
            nextCursor: listRes.next_cursor,
            serviceStatus: statusRes ?? null,
          },
          swrWriteToken
        );
      } catch (err) {
        if (!mountedRef.current || reqId !== requestSeqRef.current) return;
        if (extractHttpStatus(err) === 404) {
          setUnsupported(true);
        } else {
          setLoadError(resolveApiError(err));
        }
        setLoaded(true);
      } finally {
        if (mountedRef.current && reqId === requestSeqRef.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [
      currentCursor,
      managementKey,
      managerBase,
      pageSize,
      resolveApiError,
      sourceFilter,
      statusFilter,
      swrQueryKey,
      swrScopeKey,
    ]
  );

  useEffect(() => {
    if (
      !isRouteActive ||
      isAccountLinksTab ||
      featureAvailability.checking ||
      !featureAvailability.managerServiceAvailable
    ) {
      return;
    }
    void loadWorkspace(false);
  }, [
    featureAvailability.checking,
    featureAvailability.managerServiceAvailable,
    isAccountLinksTab,
    isRouteActive,
    loadWorkspace,
  ]);

  const wasBackfillBlocked = useRef(false);
  const manualStatusReads = useRef(0);

  const refreshWorkspace = async () => {
    manualStatusReads.current++;
    let nextStatus: UsageServiceStatus | null | void;
    try {
      nextStatus = await maintenanceContext.refresh();
      if (
        nextStatus &&
        (!nextStatus.historicalBackfill || nextStatus.historicalBackfill.status === 'completed')
      ) {
        wasBackfillBlocked.current = false;
      }
    } finally {
      manualStatusReads.current--;
    }
    await loadWorkspace(true);
    return nextStatus !== null;
  };

  useHeaderRefresh(
    async () => {
      if (isAccountLinksTab) {
        if (!accountLinksUnavailable) {
          await refreshCredentialHistory();
        }
        return;
      }
      if (!(await refreshWorkspace())) throw new Error(t('usage_service_errors.request_failed'));
    },
    !featureAvailability.checking &&
      featureAvailability.managerServiceAvailable &&
      (!isAccountLinksTab || !accountLinksUnavailable)
  );

  const refreshRunDetail = useCallback(
    async (runId: string) => {
      if (
        !managerBase ||
        !managementKey ||
        !runId ||
        !mountedRef.current ||
        !isRouteActiveRef.current ||
        activeTabRef.current === 'account-links'
      ) {
        return;
      }
      setDetailLoading(true);
      setDetailError('');
      try {
        const res = await usageServiceApi.getArchiveStatus(managerBase, managementKey, runId);
        if (!mountedRef.current) return;
        setDetailStatus((prev) => pickFreshestArchiveStatus(res, prev));
      } catch (err) {
        if (!mountedRef.current) return;
        const message = resolveApiError(err);
        setDetailError(message);
        showNotification(message, 'error');
      } finally {
        if (mountedRef.current) setDetailLoading(false);
      }
    },
    [managementKey, managerBase, resolveApiError, showNotification]
  );

  useEffect(() => {
    if (!selectedRunId) {
      setDetailStatus(null);
      setDetailError('');
      return;
    }
    if (!isRouteActive) return;
    void refreshRunDetail(selectedRunId);
  }, [isRouteActive, refreshRunDetail, selectedRunId]);

  const activeBackgroundRun = useMemo(
    () =>
      pickFreshestArchiveStatus(
        maintenance?.active_run && isArchiveRunActiveStatus(maintenance.active_run.status)
          ? { run: maintenance.active_run, segments: [] }
          : null,
        operationArchive?.run && isArchiveRunActiveStatus(operationArchive.run.status)
          ? operationArchive
          : null
      )?.run ?? null,
    [maintenance?.active_run, operationArchive]
  );

  const shouldPollActive = Boolean(
    isRouteActive &&
    !isAccountLinksTab &&
    (maintenance?.active_lock ||
      activeBackgroundRun ||
      (selectedRunId && detailStatus && isArchiveRunActiveStatus(detailStatus.run.status)))
  );

  useEffect(() => {
    if (!shouldPollActive) return;
    const timer = window.setInterval(() => {
      if (selectedRunId) void refreshRunDetail(selectedRunId);
      void loadWorkspace(true);
    }, 2000);
    return () => window.clearInterval(timer);
  }, [loadWorkspace, refreshRunDetail, selectedRunId, shouldPollActive]);

  const setActiveTab = (tab: UsageMaintenanceTab) => {
    activeTabRef.current = tab;
    if (activeTab === 'account-links' && tab !== 'account-links') {
      closeOwnedAccountLinksConfirmation();
    }
    if (tab !== 'archives') {
      setDeleteTargetRun(null);
      setDeleteAcknowledged(false);
    }
    if (tab === 'account-links') {
      previewAbortRef.current?.abort();
      setCreateDrawerOpen(false);
      setCreateConfirmStep(false);
      setCancelTargetRun(null);
    }
    setSearchParams((prev: URLSearchParams) => {
      const next = new URLSearchParams(prev);
      if (tab === 'archives') {
        next.delete('tab');
        if (activeTab === 'account-links') {
          next.delete('run');
        }
      } else {
        next.set('tab', tab);
        next.delete('run');
      }
      return next;
    });
  };

  const openRunDetail = (runId: string) => {
    setDeleteTargetRun(null);
    setDeleteAcknowledged(false);
    setCreateDrawerOpen(false);
    setCreateConfirmStep(false);
    setSearchParams((prev: URLSearchParams) => {
      const next = new URLSearchParams(prev);
      next.set('run', runId);
      return next;
    });
  };

  const closeRunDrawer = () => {
    setDeleteTargetRun(null);
    setDeleteAcknowledged(false);
    setSearchParams((prev: URLSearchParams) => {
      const next = new URLSearchParams(prev);
      next.delete('run');
      return next;
    });
  };

  const rawRange = useMemo(
    () =>
      maintenance
        ? resolveRawEventRange(maintenance)
        : ({ kind: 'empty' } as ReturnType<typeof resolveRawEventRange>),
    [maintenance]
  );

  const recommendedDays = useMemo(() => {
    if (!maintenance) return null;
    return recommendRetentionDays(rawRange, referenceNowMS);
  }, [maintenance, rawRange, referenceNowMS]);

  const resolvedCutoffMS = resolveRetentionCutoff(retentionSelection, customCutoff, referenceNowMS);
  const hasActiveMutex =
    Boolean(maintenance?.active_run && isArchiveRunActiveStatus(maintenance.active_run.status)) ||
    Boolean(maintenance?.active_lock);
  const archiveReadinessBlocked = Boolean(maintenance && !maintenance.readiness.migration_ready);
  // A successful scoped poll is authoritative, even when it omits backfill metadata.
  const historicalBackfill = (maintenanceContext.status ?? serviceStatus)?.historicalBackfill;
  const archiveBackfillBlocked = Boolean(
    maintenanceContext.archiveBlockedByConflict ||
    (historicalBackfill && historicalBackfill.status !== 'completed')
  );
  const backfillFailed = historicalBackfill?.status === 'failed';
  const backfillNotice = backfillFailed
    ? t('usage_maintenance.historical_backfill_failed_notice')
    : archiveBackfillBlocked && historicalBackfill && historicalBackfill.status !== 'completed'
      ? t('usage_maintenance.historical_backfill_pending_progress', {
          copied: Number.isFinite(historicalBackfill.copiedEvents)
            ? historicalBackfill.copiedEvents.toLocaleString(i18n.language)
            : '—',
          total: Number.isFinite(historicalBackfill.totalEvents)
            ? historicalBackfill.totalEvents.toLocaleString(i18n.language)
            : '—',
          percent: normalizeHistoricalBackfillPercent(historicalBackfill).toLocaleString(
            i18n.language,
            { maximumFractionDigits: 1 }
          ),
        })
      : archiveBackfillBlocked
        ? t('usage_service_errors.historical_backfill_pending')
        : '';

  useEffect(() => {
    if (!isRouteActive || isAccountLinksTab) return;
    const wasBlocked = wasBackfillBlocked.current;
    wasBackfillBlocked.current = archiveBackfillBlocked;
    if (wasBlocked && !archiveBackfillBlocked && manualStatusReads.current === 0)
      void loadWorkspace(true);
  }, [archiveBackfillBlocked, isAccountLinksTab, isRouteActive, loadWorkspace]);

  // Auto-preview whenever Create Drawer is open and cutoff changes
  useEffect(() => {
    if (archiveBackfillBlocked) {
      setCreateConfirmStep(false);
      setPreview(null);
      setPreviewError(null);
      setPreviewLoading(false);
      return;
    }
    if (
      isAccountLinksTab ||
      !createDrawerOpen ||
      createConfirmStep ||
      createWorking ||
      !loaded ||
      unsupported ||
      !managerBase ||
      !managementKey
    ) {
      return;
    }

    previewAbortRef.current?.abort();
    previewAbortRef.current = null;
    setPreview(null);
    setPreviewError(null);

    if (!resolvedCutoffMS) {
      setPreviewLoading(false);
      setPreviewError(t('usage_maintenance.invalid_cutoff'));
      return;
    }

    const controller = new AbortController();
    previewAbortRef.current = controller;
    setPreviewLoading(true);

    const runPreview = async () => {
      try {
        const res = await usageServiceApi.previewArchive(
          managerBase,
          managementKey,
          resolvedCutoffMS,
          controller.signal
        );
        if (!mountedRef.current || controller.signal.aborted) return;
        setPreview(res);
      } catch (err) {
        if (!mountedRef.current || controller.signal.aborted) return;
        const message = resolveApiError(err);
        setPreviewError(message);
        showNotification(message, 'error');
      } finally {
        if (mountedRef.current && previewAbortRef.current === controller) {
          previewAbortRef.current = null;
          setPreviewLoading(false);
        }
      }
    };

    let timer: ReturnType<typeof setTimeout> | undefined;
    if (retentionSelection === 'custom' && previewRefreshToken === 0) {
      timer = setTimeout(() => void runPreview(), 250);
    } else {
      void runPreview();
    }

    return () => {
      if (timer) clearTimeout(timer);
      controller.abort();
      if (previewAbortRef.current === controller) previewAbortRef.current = null;
    };
  }, [
    createConfirmStep,
    createDrawerOpen,
    createWorking,
    archiveBackfillBlocked,
    isAccountLinksTab,
    loaded,
    managementKey,
    managerBase,
    previewRefreshToken,
    resolveApiError,
    resolvedCutoffMS,
    retentionSelection,
    showNotification,
    t,
    unsupported,
  ]);

  const openCreateDrawer = () => {
    if (archiveBackfillBlocked) return;
    setReferenceNowMS(Date.now());
    setCreateConfirmStep(false);
    setPreview(null);
    setPreviewError(null);
    setCreateDrawerOpen(true);
  };

  const closeCreateDrawer = () => {
    previewAbortRef.current?.abort();
    setCreateDrawerOpen(false);
    setCreateConfirmStep(false);
  };

  const handleStopGuidedCreate = () => {
    createAbortRef.current?.abort();
    createAbortRef.current = null;
    setCreateWorking(false);
    showNotification(
      t('usage_maintenance.archive_prepare_cancelled', {
        defaultValue:
          'The request was stopped. If an archive task was created, it remains recoverable in history.',
      }),
      'warning'
    );
    invalidateUsageAnalyticsCaches();
    void loadWorkspace(true);
  };

  const handleExecuteCreateArchive = async () => {
    if (
      !managerBase ||
      !managementKey ||
      createWorking ||
      hasActiveMutex ||
      archiveReadinessBlocked ||
      archiveBackfillBlocked ||
      !preview ||
      preview.event_count <= 0 ||
      previewLoading ||
      previewError
    ) {
      return;
    }
    const cutoff = preview.cutoff_timestamp_ms;
    if (!cutoff) {
      showNotification(t('usage_maintenance.invalid_cutoff'), 'warning');
      return;
    }

    createAbortRef.current?.abort();
    const controller = new AbortController();
    createAbortRef.current = controller;
    setCreateWorking(true);

    try {
      const created = await usageServiceApi.createArchive(
        managerBase,
        managementKey,
        cutoff,
        controller.signal
      );
      if (!mountedRef.current || controller.signal.aborted) return;

      const runId = created.run.id;
      let latest: UsageArchiveStatusSummary = created;
      setOperationArchive(latest);
      setDetailStatus(latest);
      setCreateDrawerOpen(false);
      setCreateConfirmStep(false);
      if (activeTabRef.current !== 'account-links') {
        openRunDetail(runId);
      }

      if (latest.run.status === 'previewed') {
        latest = await usageServiceApi.resumeArchive(
          managerBase,
          managementKey,
          runId,
          true,
          controller.signal,
          'archiving'
        );
        if (!mountedRef.current || controller.signal.aborted) return;
        setOperationArchive(latest);
        setDetailStatus((prev) => pickFreshestArchiveStatus(latest, prev));
      }

      if (latest.run.status === 'archived' || latest.run.status === 'verifying') {
        latest = await usageServiceApi.verifyArchive(
          managerBase,
          managementKey,
          runId,
          true,
          controller.signal
        );
        if (!mountedRef.current || controller.signal.aborted) return;
        setOperationArchive(latest);
        setDetailStatus((prev) => pickFreshestArchiveStatus(latest, prev));
      }

      setPreview(null);
      showNotification(
        t('usage_maintenance.archive_prepare_success', {
          defaultValue: t('usage_maintenance.create_success'),
        }),
        'success'
      );
      invalidateUsageAnalyticsCaches();
      await loadWorkspace(true);
    } catch (err) {
      if (!mountedRef.current || controller.signal.aborted) return;
      showNotification(resolveApiError(err), 'error');
      if (getUsageServiceErrorCode(err) === 'historical_backfill_pending') {
        void maintenanceContext.refresh({ archiveConflict: true });
      }
      invalidateUsageAnalyticsCaches();
      await loadWorkspace(true);
    } finally {
      if (createAbortRef.current === controller) createAbortRef.current = null;
      if (mountedRef.current) {
        setCreateWorking(false);
        setOperationArchive(null);
      }
    }
  };

  const executeRunAction = async (
    run: UsageArchiveRunSummary,
    action: 'verify' | 'delete' | 'resume' | 'cancel'
  ) => {
    if (
      !managerBase ||
      !managementKey ||
      actingRunId ||
      (archiveBackfillBlocked && action !== 'cancel')
    )
      return;
    const expectedStage = action === 'resume' ? resumeExpectedStage(run) : null;
    if (action === 'resume' && !expectedStage) {
      showNotification(t('usage_maintenance.archive_response_invalid'), 'error');
      return;
    }
    setActingRunId(run.id);
    if (action === 'delete') setPostDeleteNoticeVisible(false);
    try {
      let updated: UsageArchiveStatusSummary | null = null;
      if (action === 'verify') {
        updated = await usageServiceApi.verifyArchive(managerBase, managementKey, run.id, true);
        showNotification(t('usage_maintenance.verify_success'), 'success');
      } else if (action === 'delete') {
        updated = await usageServiceApi.deleteArchive(managerBase, managementKey, run.id, true);
        showNotification(t('usage_maintenance.delete_success'), 'success');
        if (updated?.run.status === 'completed') {
          setPostDeleteNoticeVisible(true);
        }
      } else if (action === 'resume') {
        updated = await usageServiceApi.resumeArchive(
          managerBase,
          managementKey,
          run.id,
          true,
          undefined,
          expectedStage ?? undefined
        );
        showNotification(t('usage_maintenance.resume_success'), 'success');
      } else {
        updated = await usageServiceApi.cancelArchive(managerBase, managementKey, run.id);
        showNotification(t('usage_maintenance.cancel_success'), 'success');
      }
      if (updated) {
        setOperationArchive(updated);
        if (selectedRunId === run.id) {
          setDetailStatus((prev) => pickFreshestArchiveStatus(updated, prev));
        }
      }
      const mutatesUsageRows =
        action === 'delete' ||
        action === 'cancel' ||
        (action === 'resume' && expectedStage === 'deleting');
      if (mutatesUsageRows) {
        invalidateUsageAnalyticsCaches();
      }
      await loadWorkspace(true);
    } catch (err) {
      if (
        action === 'delete' ||
        action === 'cancel' ||
        (action === 'resume' && expectedStage === 'deleting')
      ) {
        invalidateUsageAnalyticsCaches();
      }
      if (!mountedRef.current) return;
      showNotification(resolveApiError(err), 'error');
      if (getUsageServiceErrorCode(err) === 'historical_backfill_pending') {
        void maintenanceContext.refresh({ archiveConflict: true });
      }
    } finally {
      if (mountedRef.current) {
        setActingRunId('');
        setOperationArchive(null);
      }
    }
  };

  const openDeleteConfirmation = (run: UsageArchiveRunSummary) => {
    setDeleteAcknowledged(false);
    setDeleteTargetRun(run);
    setSearchParams((prev: URLSearchParams) => {
      const next = new URLSearchParams(prev);
      next.set('run', run.id);
      return next;
    });
  };

  const handleConfirmDeleteRun = async () => {
    if (!deleteTargetRun || !deleteAcknowledged || archiveBackfillBlocked) return;
    const target = deleteTargetRun;
    setDeleteTargetRun(null);
    setDeleteAcknowledged(false);
    await executeRunAction(target, 'delete');
  };

  const handleConfirmCancelRun = async () => {
    if (!cancelTargetRun) return;
    const target = cancelTargetRun;
    setCancelTargetRun(null);
    await executeRunAction(target, 'cancel');
  };

  const handleCopyText = async (text: string, message: string) => {
    const copied = await copyToClipboard(text);
    if (copied) {
      showNotification(message, 'success');
      return;
    }
    showNotification(t('notification.copy_failed', { defaultValue: 'Copy failed' }), 'error');
  };

  const filteredRuns = useMemo(
    () => filterArchiveRunsByQuery(runs, searchQuery),
    [runs, searchQuery]
  );

  const currentPage = cursorStack.length + 1;
  const totalFromCounts = sumStatusCounts(statusCounts);
  const totalCount =
    statusFilter === 'all'
      ? (totalFromCounts ?? runsTotal ?? runs.length)
      : (statusCounts?.[statusFilter] ?? runsTotal);
  const totalPages = nextCursor ? currentPage + 1 : currentPage;
  const startItem = filteredRuns.length === 0 ? 0 : (currentPage - 1) * pageSize + 1;
  const endItem = (currentPage - 1) * pageSize + filteredRuns.length;

  const handleCursorPageChange = (nextPage: number) => {
    if (nextPage > currentPage && nextCursor) {
      setCursorStack((prev) => [...prev, currentCursor ?? '']);
      setCurrentCursor(nextCursor);
    } else if (nextPage < currentPage && cursorStack.length > 0) {
      const previous = cursorStack[cursorStack.length - 1];
      setCursorStack((prev) => prev.slice(0, -1));
      setCurrentCursor(previous || undefined);
    }
  };

  if (featureAvailability.checking) {
    return <SplashScreen variant="content" />;
  }

  if (!featureAvailability.managerServiceAvailable) {
    return (
      <div className={styles.page} data-testid="usage-maintenance-unsupported">
        <section className={styles.panel}>
          <EmptyState
            variant="canvas"
            title={t('usage_maintenance.title')}
            description={t('usage_maintenance.unsupported')}
            action={
              <Link to="/system" className="btn btn-primary btn-sm">
                {t('nav.system_config', { defaultValue: 'System Config' })}
              </Link>
            }
          />
        </section>
      </div>
    );
  }

  const storageTotalBytes =
    maintenance?.storage?.total_bytes ?? serviceStatus?.database?.totalBytes ?? 0;
  const reclaimableBytes = maintenance?.storage?.reclaimable_bytes ?? 0;

  const summaryCards: MetricSummaryCardProps[] = [
    {
      label: t('usage_maintenance.raw_events'),
      value: maintenance ? maintenance.raw_event_count.toLocaleString(i18n.language) : '—',
      icon: 'calls',
      accent: 'blue',
      meta: t('usage_maintenance.workspace_archived_subset', {
        count: maintenance
          ? maintenance.raw_archived_event_count.toLocaleString(i18n.language)
          : '—',
      }),
    },
    {
      label: t('usage_maintenance.deleted_events'),
      value: maintenance ? maintenance.raw_deleted_event_count.toLocaleString(i18n.language) : '—',
      icon: 'delete',
      accent: 'amber',
      meta: t('usage_maintenance.workspace_deleted_hint'),
    },
    {
      label: t('usage_maintenance.sqlite_total'),
      value: storageTotalBytes > 0 ? formatFileSize(storageTotalBytes) : '—',
      icon: 'model',
      accent: 'indigo',
      meta: t('usage_maintenance.sqlite_total_hint'),
    },
    {
      label: t('usage_maintenance.reclaimable'),
      value: maintenance ? formatFileSize(reclaimableBytes) : '—',
      icon: 'cache',
      accent: 'teal',
      meta:
        reclaimableBytes > 0
          ? t('usage_maintenance.sqlite_reclaimable_hint', {
              size: formatFileSize(reclaimableBytes),
            })
          : t('usage_maintenance.advanced_sqlite_note_short', {
              defaultValue: 'Offline compaction reclaims free pages',
            }),
    },
  ];

  const accountLinksTitle = t('monitoring.credential_history.title');
  const mainTabs: SegmentedTabItem<UsageMaintenanceTab>[] = [
    { id: 'archives', label: t('usage_maintenance.archive_management') },
    { id: 'transfer', label: t('usage_maintenance.workspace_transfer') },
    {
      id: 'account-links',
      label: (
        <span className={styles.tabLabelWithBadge}>
          <span>{accountLinksTitle}</span>
          {needsReviewCount > 0 ? (
            <span
              className={styles.tabCountBadge}
              data-testid="usage-maintenance-account-links-badge"
            >
              {needsReviewCount.toLocaleString(i18n.language)}
            </span>
          ) : null}
        </span>
      ),
      ariaLabel: needsReviewCount > 0 ? `${accountLinksTitle} (${needsReviewCount})` : undefined,
    },
    { id: 'diagnostics', label: t('usage_maintenance.diagnostics_title') },
  ];

  const sourceTabs: SegmentedTabItem<ArchiveHistorySource>[] = [
    { id: 'all', label: t('usage_maintenance.source_all') },
    { id: 'manual', label: t('usage_maintenance.run_mode_manual') },
    { id: 'retention', label: t('usage_maintenance.run_mode_retention') },
  ];

  const statusOptions = ARCHIVE_STATUS_FILTERS.map((status) => {
    const baseLabel =
      status === 'all'
        ? t('usage_maintenance.history_filter_all')
        : t(`usage_maintenance.run_status_${status}`, { defaultValue: status });
    const countLabel =
      statusCounts !== undefined
        ? ` (${status === 'all' ? (totalFromCounts ?? 0) : (statusCounts[status] ?? 0)})`
        : '';
    return {
      value: status,
      label: `${baseLabel}${countLabel}`,
    };
  });

  const getResumeLabelKey = (run: UsageArchiveRunSummary) => {
    const stage = run.status === 'failed' ? run.resume_status : run.status;
    if (stage === 'verifying') return 'usage_maintenance.action_resume_verify';
    if (stage === 'deleting') return 'usage_maintenance.action_resume_delete';
    return 'usage_maintenance.action_resume';
  };

  const renderRunActions = (run: UsageArchiveRunSummary, includeDetails = true) => {
    const primaryAction = getArchiveRunAction(run.status);
    const cancellable = isArchiveRunCancellable(run);
    const rowBusy = actingRunId === run.id;
    const deleteBlocked =
      primaryAction === 'delete' && !maintenance?.readiness.archive_delete_enabled;
    const migrationBlocked =
      primaryAction !== null &&
      archiveReadinessBlocked &&
      actionRequiresMigrationReady(run, primaryAction);

    return (
      <div className={styles.rowActions}>
        {primaryAction === 'verify' ? (
          <Button
            variant="secondary"
            size="xs"
            loading={rowBusy}
            disabled={Boolean(actingRunId) || migrationBlocked || archiveBackfillBlocked}
            title={migrationBlocked ? t('usage_maintenance.archive_readiness_pending') : undefined}
            onClick={() => void executeRunAction(run, 'verify')}
          >
            {t('usage_maintenance.guided_step_verify')}
          </Button>
        ) : null}
        {primaryAction === 'delete' ? (
          <Button
            variant="danger"
            size="xs"
            loading={rowBusy}
            disabled={Boolean(actingRunId) || deleteBlocked || archiveBackfillBlocked}
            title={deleteBlocked ? t('usage_maintenance.delete_disabled') : undefined}
            onClick={() => openDeleteConfirmation(run)}
          >
            <IconTrash2 size={14} aria-hidden="true" />
            <span>{t('usage_maintenance.guided_step_delete')}</span>
          </Button>
        ) : null}
        {primaryAction === 'resume' ? (
          <Button
            variant="secondary"
            size="xs"
            loading={rowBusy}
            disabled={Boolean(actingRunId) || migrationBlocked || archiveBackfillBlocked}
            title={migrationBlocked ? t('usage_maintenance.archive_readiness_pending') : undefined}
            onClick={() => void executeRunAction(run, 'resume')}
          >
            {t(getResumeLabelKey(run))}
          </Button>
        ) : null}
        {cancellable ? (
          <Button
            variant="ghost"
            size="xs"
            loading={rowBusy}
            disabled={Boolean(actingRunId)}
            onClick={() => setCancelTargetRun(run)}
          >
            {t('common.cancel')}
          </Button>
        ) : null}
        {includeDetails ? (
          <Button variant="ghost" size="xs" onClick={() => openRunDetail(run.id)}>
            {t('usage_maintenance.details')}
          </Button>
        ) : null}
      </div>
    );
  };

  const pendingContinuationRun = [maintenance?.active_run, ...runs].find(
    (run): run is UsageArchiveRunSummary =>
      Boolean(run && run.status !== 'verified' && getArchiveRunAction(run.status))
  );

  const freshestDetail = pickFreshestArchiveStatus(
    detailStatus?.run.id === selectedRunId ? detailStatus : null,
    operationArchive?.run.id === selectedRunId ? operationArchive : null
  );

  const showFloatingProgress = Boolean(
    !isAccountLinksTab &&
    activeBackgroundRun &&
    (!selectedRunId || selectedRunId !== activeBackgroundRun.id)
  );
  const activeRunProgress = activeBackgroundRun
    ? resolveArchiveProgressPresentation(activeBackgroundRun)
    : null;

  const deleteBlocked = !maintenance?.readiness.archive_delete_enabled;
  const accountLinksRefreshDisabled =
    accountLinksUnavailable ||
    credentialHistory.loading ||
    credentialHistory.pendingAction !== null;
  const accountLinksRescanDisabled =
    accountLinksUnavailable ||
    credentialHistory.loading ||
    credentialHistory.pendingAction !== null ||
    credentialHistory.status?.state === 'scanning' ||
    credentialHistory.status?.state === 'idle' ||
    isCredentialHistoryUpgradeWaiting(credentialHistory.status);
  const accountLinksInitialLoading =
    !accountLinksUnavailable &&
    credentialHistory.loading &&
    !credentialHistory.status &&
    !credentialHistory.loadError;
  const accountDisplayHint = t(
    accountDisplayMode === 'masked'
      ? 'monitoring.credential_history.display_show_full_hint'
      : 'monitoring.credential_history.display_show_masked_hint'
  );
  const AccountDisplayIcon = accountDisplayMode === 'masked' ? IconEyeOff : IconEye;

  return (
    <div className={styles.page} data-testid="usage-maintenance-page">
      <PageControlBar
        ariaLabel={t('usage_maintenance.title')}
        leading={
          <div className={styles.leadingRow}>
            <SegmentedTabs<UsageMaintenanceTab>
              activeTab={activeTab}
              onChange={setActiveTab}
              items={mainTabs}
              ariaLabel={t('usage_maintenance.title')}
              idBase="usage-maintenance-tabs"
            />
            {!isAccountLinksTab && !unsupported && maintenance?.active_lock ? (
              <span className={`${styles.statusPill} ${styles.statusWarning}`}>
                <span className={styles.statusDot} aria-hidden="true" />
                <span>
                  {t('usage_maintenance.diagnostics_lock_title')}:{' '}
                  {maintenance.active_lock.operation}
                </span>
              </span>
            ) : !isAccountLinksTab && !unsupported && archiveReadinessBlocked ? (
              <span className={`${styles.statusPill} ${styles.statusWarning}`}>
                <span className={styles.statusDot} aria-hidden="true" />
                <span>{t('usage_maintenance.migration_status_pending')}</span>
              </span>
            ) : null}
          </div>
        }
        actions={
          isAccountLinksTab ? (
            <div className={styles.controlBarActions}>
              <Button
                variant="secondary"
                size="sm"
                className={
                  accountDisplayMode === 'full' ? styles.accountDisplayModeButtonActive : ''
                }
                disabled={accountLinksUnavailable || !credentialHistory.status}
                aria-pressed={accountDisplayMode === 'full'}
                title={accountDisplayHint}
                aria-label={accountDisplayHint}
                onClick={() => {
                  if (accountDisplayMode === 'full') setHistorySearchQuery('');
                  setAccountDisplayMode(accountDisplayMode === 'masked' ? 'full' : 'masked');
                }}
                data-testid="usage-maintenance-account-links-display-toggle"
              >
                <AccountDisplayIcon size={15} aria-hidden="true" />
                <span>
                  {t(
                    accountDisplayMode === 'masked'
                      ? 'monitoring.credential_history.display_masked'
                      : 'monitoring.credential_history.display_full'
                  )}
                </span>
              </Button>
              <Button
                variant="secondary"
                size="sm"
                loading={credentialHistory.loading && credentialHistory.pendingAction === null}
                disabled={accountLinksRefreshDisabled}
                onClick={() => void refreshCredentialHistory()}
                data-testid="usage-maintenance-refresh-btn"
              >
                <IconRefreshCw size={15} aria-hidden="true" />
                <span>{t('common.refresh')}</span>
              </Button>
              <Button
                variant="secondary"
                size="sm"
                loading={credentialHistory.pendingAction?.kind === 'rescan'}
                disabled={accountLinksRescanDisabled}
                onClick={() => void credentialHistory.rescan()}
                data-testid="usage-maintenance-account-links-rescan-btn"
              >
                <span>{t('monitoring.credential_history.action_rescan')}</span>
              </Button>
            </div>
          ) : (
            <div className={styles.controlBarActions}>
              <Button
                variant="secondary"
                size="sm"
                loading={refreshing || loading}
                onClick={() => void refreshWorkspace()}
                data-testid="usage-maintenance-refresh-btn"
              >
                <IconRefreshCw size={15} aria-hidden="true" />
                <span>{t('common.refresh')}</span>
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={loading || createWorking || archiveBackfillBlocked || unsupported}
                onClick={openCreateDrawer}
                data-testid="usage-maintenance-open-create-btn"
              >
                <IconPlus size={15} aria-hidden="true" />
                <span>{t('usage_maintenance.new_archive')}</span>
              </Button>
            </div>
          )
        }
        toolbar={
          activeTab === 'archives' && !unsupported ? (
            <div className={styles.controlToolbar}>
              <div className={styles.searchWrap}>
                <input
                  type="search"
                  className={styles.searchInput}
                  placeholder={t('usage_maintenance.search_runs_placeholder', {
                    defaultValue: 'Search run ID or status…',
                  })}
                  value={searchQuery}
                  onChange={(event) => setSearchQuery(event.target.value)}
                  aria-label={t('usage_maintenance.search_runs_placeholder', {
                    defaultValue: 'Search run ID or status…',
                  })}
                  data-testid="usage-maintenance-search-input"
                />
                {searchQuery ? (
                  <button
                    type="button"
                    className={styles.searchClearBtn}
                    onClick={() => setSearchQuery('')}
                    aria-label={t('common.clear', { defaultValue: 'Clear' })}
                  >
                    <IconX size={12} />
                  </button>
                ) : (
                  <IconSearch size={14} className={styles.searchIcon} aria-hidden="true" />
                )}
              </div>
              <SegmentedTabs<ArchiveHistorySource>
                variant="joined"
                responsiveFullWidth={false}
                activeTab={sourceFilter}
                onChange={(next) => {
                  setSourceFilter(next);
                  setCurrentCursor(undefined);
                  setCursorStack([]);
                }}
                items={sourceTabs}
                ariaLabel={t('usage_maintenance.source_filter')}
                idBase="usage-maintenance-source-tabs"
              />
              <div className={styles.statusSelectWrap}>
                <Select
                  size="sm"
                  value={statusFilter}
                  options={statusOptions}
                  onChange={(value) => {
                    setStatusFilter(value as ArchiveHistoryFilter);
                    setCurrentCursor(undefined);
                    setCursorStack([]);
                  }}
                  ariaLabel={t('usage_maintenance.status_title')}
                />
              </div>
            </div>
          ) : isAccountLinksTab && !accountLinksUnavailable ? (
            <CredentialHistoryToolbar
              searchQuery={historySearchQuery}
              onSearchChange={setHistorySearchQuery}
              providerFilter={historyProviderFilter}
              providerOptions={historyProviderOptions}
              onProviderChange={setHistoryProviderFilter}
              filterGroup={historyFilterGroup}
              filterTabs={historyFilterTabs}
              onFilterGroupChange={setHistoryFilterGroup}
              disabled={accountLinksInitialLoading}
              t={t}
            />
          ) : undefined
        }
      />

      {!isAccountLinksTab && !unsupported && backfillNotice ? (
        <div
          className={`${styles.alertBanner} ${backfillFailed ? styles.alertDanger : styles.alertWarn}`}
          role={backfillFailed ? 'alert' : undefined}
        >
          {backfillNotice}
        </div>
      ) : null}

      {!isAccountLinksTab && !unsupported && (loadError || maintenanceContext.error) ? (
        <div className={`${styles.alertBanner} ${styles.alertDanger}`} role="alert">
          <span>{loadError || maintenanceContext.error}</span>
          <Button variant="secondary" size="xs" onClick={() => void refreshWorkspace()}>
            {t('common.refresh')}
          </Button>
        </div>
      ) : null}

      {!isAccountLinksTab && !unsupported ? (
        <MetricSummaryGrid cards={summaryCards} columns={4} />
      ) : null}

      {!isAccountLinksTab && !unsupported && postDeleteNoticeVisible ? (
        <div
          className={`${styles.alertBanner} ${styles.alertInfo}`}
          role="status"
          data-testid="usage-post-delete-notice"
        >
          <div className={styles.alertStack}>
            <strong className={styles.alertHeading}>
              <IconCheck size={15} aria-hidden="true" />
              <span>{t('usage_maintenance.cleanup_complete_title')}</span>
            </strong>
            <span>
              {reclaimableBytes > 0
                ? t('usage_maintenance.cleanup_complete_reclaimable', {
                    size: formatFileSize(reclaimableBytes),
                  })
                : t('usage_maintenance.cleanup_complete_no_reclaimable')}
            </span>
          </div>
          <div className={styles.rowActions}>
            <Button size="xs" variant="secondary" onClick={() => setActiveTab('diagnostics')}>
              {t('usage_maintenance.cleanup_complete_open_advanced')}
            </Button>
            <Button size="xs" variant="ghost" onClick={() => setPostDeleteNoticeVisible(false)}>
              {t('common.close')}
            </Button>
          </div>
        </div>
      ) : null}

      {!isAccountLinksTab &&
      !unsupported &&
      !postDeleteNoticeVisible &&
      reclaimableBytes > 50 * 1024 * 1024 &&
      storageTotalBytes > 0 ? (
        <div
          className={`${styles.alertBanner} ${styles.alertInfo}`}
          data-testid="usage-maintenance-reclaim-banner"
        >
          <span>
            {t('usage_maintenance.reclaim_estimated_benefit', {
              total: formatFileSize(storageTotalBytes),
              compacted: formatFileSize(Math.max(0, storageTotalBytes - reclaimableBytes)),
            })}
          </span>
          <Button size="xs" variant="secondary" onClick={() => setActiveTab('diagnostics')}>
            {t('usage_maintenance.offline_reclaim')}
          </Button>
        </div>
      ) : null}

      {!isAccountLinksTab && unsupported ? (
        <section className={styles.panel} data-testid="usage-maintenance-api-unsupported">
          <EmptyState
            variant="canvas"
            title={t('usage_maintenance.title')}
            description={t('usage_maintenance.unsupported')}
            action={
              <Link to="/system" className="btn btn-primary btn-sm">
                {t('nav.system_config', { defaultValue: 'System Config' })}
              </Link>
            }
          />
        </section>
      ) : null}

      {activeTab === 'archives' && !unsupported ? (
        <>
          {pendingContinuationRun && selectedRunId !== pendingContinuationRun.id ? (
            <div
              className={`${styles.alertBanner} ${
                pendingContinuationRun.status === 'failed' || pendingContinuationRun.has_error
                  ? styles.alertDanger
                  : styles.alertWarn
              }`}
              data-testid="usage-maintenance-continuation-banner"
            >
              <div className={styles.alertHeading}>
                {pendingContinuationRun.status === 'failed' || pendingContinuationRun.has_error ? (
                  <IconTriangleAlert size={15} aria-hidden="true" />
                ) : (
                  <IconClock size={15} aria-hidden="true" />
                )}
                <span>
                  {t(`usage_maintenance.run_status_${pendingContinuationRun.status}`, {
                    defaultValue: pendingContinuationRun.status,
                  })}{' '}
                  · #{pendingContinuationRun.id.slice(0, 8)} ·{' '}
                  {formatTimestamp(pendingContinuationRun.created_at_ms)}
                </span>
              </div>
              <Button
                size="xs"
                variant={
                  pendingContinuationRun.status === 'failed' || pendingContinuationRun.has_error
                    ? 'danger'
                    : 'secondary'
                }
                onClick={() => openRunDetail(pendingContinuationRun.id)}
              >
                {t('usage_maintenance.workspace_continue_record')}
              </Button>
            </div>
          ) : null}

          <WorkspaceListPanel
            testId="usage-maintenance-runs-card"
            summary={t('usage_maintenance.archive_records')}
            hint={t('usage_maintenance.workspace_cleanup_hint')}
            loading={!loaded && loading}
            loadingFallback={
              <WorkspaceTableSkeleton
                rows={6}
                columns={5}
                testId="usage-maintenance-loading-skeleton"
                label={t('common.loading')}
              />
            }
            empty={loaded && filteredRuns.length === 0}
            emptyFallback={
              <EmptyState
                variant="canvas"
                title={
                  runs.length > 0
                    ? t('usage_maintenance.no_matching_runs', {
                        defaultValue: 'No matching archive records found',
                      })
                    : t('usage_maintenance.no_archive_records')
                }
                description={t('usage_maintenance.workspace_cleanup_hint')}
                action={
                  runs.length > 0 ? (
                    <Button variant="secondary" size="sm" onClick={() => setSearchQuery('')}>
                      {t('common.clear', { defaultValue: 'Clear filter' })}
                    </Button>
                  ) : (
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={loading || createWorking || archiveBackfillBlocked}
                      onClick={openCreateDrawer}
                    >
                      <IconPlus size={14} aria-hidden="true" />
                      <span>{t('usage_maintenance.new_archive')}</span>
                    </Button>
                  )
                }
              />
            }
            footer={
              <LocalizedPaginationFooter
                variant="flush"
                showPageJump={false}
                className={styles.paginationFooterSlot}
                currentPage={currentPage}
                totalPages={totalPages}
                totalCount={totalCount}
                startItem={startItem}
                endItem={endItem}
                disabled={!loaded || loading}
                infoText={
                  totalCount > 0
                    ? `${startItem}-${endItem} / ${totalCount}`
                    : t('usage_maintenance.records_on_page', { count: filteredRuns.length })
                }
                pageSize={pageSize}
                pageSizeOptions={PAGE_SIZE_OPTIONS}
                prevLabel={t('usage_maintenance.pagination_prev')}
                nextLabel={t('usage_maintenance.pagination_next')}
                onPageChange={handleCursorPageChange}
                onPageSizeChange={(nextSize) => {
                  setPageSize(nextSize);
                  setCurrentCursor(undefined);
                  setCursorStack([]);
                }}
              />
            }
          >
            {filteredRuns.length > 0 ? (
              <>
                <div className={styles.tableWrap}>
                  <table className={styles.table}>
                    <thead>
                      <tr>
                        <th>{t('usage_maintenance.created_at')}</th>
                        <th>{t('usage_maintenance.technical_mode')}</th>
                        <th>
                          <span className={styles.thWithHelp}>
                            <span>{t('usage_maintenance.cutoff_short')}</span>
                            <span
                              className={styles.helpIcon}
                              title={t('usage_maintenance.resolved_cutoff_hint')}
                              aria-label={t('usage_maintenance.resolved_cutoff_hint')}
                            >
                              <IconCircleHelp size={13} />
                            </span>
                          </span>
                        </th>
                        <th>{t('usage_maintenance.workspace_record_count')}</th>
                        <th>{t('usage_maintenance.progress_title')}</th>
                        <th>{t('usage_maintenance.technical_status')}</th>
                        <th className={styles.actionsCol}>
                          {t('usage_maintenance.record_actions')}
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredRuns.map((run) => {
                        const progress = resolveArchiveProgressPresentation(run);
                        const stage = getArchiveRunPresentationStage(run);
                        const barWidth =
                          progress && progress.percent === null
                            ? undefined
                            : progress?.percent !== undefined && progress?.percent !== null
                              ? `${progress.percent}%`
                              : run.status === 'completed' ||
                                  run.status === 'verified' ||
                                  run.status === 'archived'
                                ? '100%'
                                : run.event_count > 0 && run.archived_event_count > 0
                                  ? `${Math.min(
                                      100,
                                      Math.round((run.archived_event_count / run.event_count) * 100)
                                    )}%`
                                  : '0%';
                        const fillToneClass =
                          run.status === 'completed' || run.status === 'verified'
                            ? styles.progressFillSuccess
                            : run.status === 'failed' || run.status === 'cancelled'
                              ? styles.progressFillDanger
                              : '';
                        return (
                          <tr
                            key={run.id}
                            data-testid={`usage-maintenance-run-row-${run.id}`}
                            className={styles.clickableRow}
                            onClick={(event) => {
                              const target = event.target as HTMLElement | null;
                              if (
                                typeof target?.closest === 'function' &&
                                target.closest('button, a, input')
                              ) {
                                return;
                              }
                              openRunDetail(run.id);
                            }}
                          >
                            <td>
                              <div className={styles.identityCell}>
                                <button
                                  type="button"
                                  className={styles.runIdBtn}
                                  title={run.id}
                                  onClick={() => openRunDetail(run.id)}
                                >
                                  {formatTimestamp(run.created_at_ms)}
                                </button>
                                <span className={styles.identitySubRow} title={run.id}>
                                  <span>#{run.id.slice(0, 8)}</span>
                                  <button
                                    type="button"
                                    className={styles.iconActionBtn}
                                    title={`${t('common.copy')} ID`}
                                    aria-label={`${t('common.copy')} ${run.id}`}
                                    onClick={(event) => {
                                      event.stopPropagation();
                                      void handleCopyText(
                                        run.id,
                                        t('usage_maintenance.run_id_copied', {
                                          defaultValue: 'Task ID copied to clipboard',
                                        })
                                      );
                                    }}
                                  >
                                    <IconCopy size={11} />
                                  </button>
                                </span>
                              </div>
                            </td>
                            <td>
                              <span className={styles.modeChip}>
                                {t(`usage_maintenance.run_mode_${run.mode}`, {
                                  defaultValue: run.mode,
                                })}
                              </span>
                            </td>
                            <td className={styles.mono}>
                              {formatTimestamp(run.cutoff_timestamp_ms)}
                            </td>
                            <td>
                              <div className={styles.identityCell}>
                                <strong className={styles.mono}>
                                  {run.event_count.toLocaleString(i18n.language)}{' '}
                                  {t('usage_maintenance.events_suffix')}
                                </strong>
                                {run.deleted_event_count >= run.event_count &&
                                run.event_count > 0 ? (
                                  <span
                                    className={`${styles.semanticMeta} ${styles.semanticMetaSuccess}`}
                                  >
                                    {t('usage_maintenance.meta_cleaned_all')}
                                  </span>
                                ) : run.deleted_event_count === 0 ? (
                                  <span className={styles.semanticMeta}>
                                    {t('usage_maintenance.meta_archived_only')}
                                  </span>
                                ) : (
                                  <span
                                    className={`${styles.semanticMeta} ${styles.semanticMetaWarning}`}
                                  >
                                    {t('usage_maintenance.meta_partially_cleaned', {
                                      deleted: run.deleted_event_count.toLocaleString(
                                        i18n.language
                                      ),
                                      total: run.event_count.toLocaleString(i18n.language),
                                    })}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td>
                              <div className={styles.progressBlock}>
                                <div className={styles.progressTrack}>
                                  <div
                                    className={`${styles.progressFill} ${fillToneClass} ${
                                      progress && progress.percent === null
                                        ? styles.progressFillIndeterminate
                                        : ''
                                    }`}
                                    style={barWidth !== undefined ? { width: barWidth } : undefined}
                                  />
                                </div>
                                <span className={styles.progressLabel}>
                                  {progress
                                    ? t(progress.labelKey)
                                    : `${run.archived_event_count.toLocaleString()} / ${run.event_count.toLocaleString()}`}
                                </span>
                              </div>
                            </td>
                            <td>
                              <div className={styles.statusStack}>
                                <span
                                  className={`${styles.statusPill} ${getRunStatusToneClass(run.status)}`}
                                  title={stage}
                                >
                                  <span className={styles.statusDot} aria-hidden="true" />
                                  {t(`usage_maintenance.run_status_${run.status}`, {
                                    defaultValue: run.status,
                                  })}
                                </span>
                                {run.status === 'verified' || run.status === 'completed' ? (
                                  <span className={styles.statusSub}>
                                    {t(
                                      run.status === 'verified'
                                        ? 'usage_maintenance.online_retained'
                                        : 'usage_maintenance.archive_retained'
                                    )}
                                  </span>
                                ) : null}
                              </div>
                            </td>
                            <td className={styles.actionsCol}>{renderRunActions(run)}</td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>

                <div className={styles.mobileCardList}>
                  {filteredRuns.map((run) => (
                    <div key={run.id} className={styles.mobileRunRow}>
                      <div className={styles.mobileRunHeader}>
                        <button
                          type="button"
                          className={styles.runIdBtn}
                          onClick={() => openRunDetail(run.id)}
                        >
                          {formatTimestamp(run.created_at_ms)} · #{run.id.slice(0, 8)}
                        </button>
                        <span
                          className={`${styles.statusPill} ${getRunStatusToneClass(run.status)}`}
                        >
                          <span className={styles.statusDot} aria-hidden="true" />
                          {t(`usage_maintenance.run_status_${run.status}`, {
                            defaultValue: run.status,
                          })}
                        </span>
                      </div>
                      <div className={styles.mobileRunMeta}>
                        <span>{formatTimestamp(run.cutoff_timestamp_ms)}</span>
                        <span>
                          {run.archived_event_count.toLocaleString()} /{' '}
                          {run.event_count.toLocaleString()}
                        </span>
                      </div>
                      {renderRunActions(run)}
                    </div>
                  ))}
                </div>
              </>
            ) : null}
          </WorkspaceListPanel>
        </>
      ) : null}

      {activeTab === 'transfer' && !unsupported ? (
        <UsageMaintenanceTransferSection
          managerBase={managerBase}
          managementKey={managementKey}
          onUsageChanged={() => {
            invalidateUsageAnalyticsCaches();
            void loadWorkspace(true);
          }}
        />
      ) : null}

      {isAccountLinksTab ? (
        <CredentialHistoryPanel
          status={credentialHistory.status}
          loading={credentialHistory.loading}
          loadError={credentialHistory.loadError}
          actionError={credentialHistory.actionError}
          pendingAction={credentialHistory.pendingAction}
          unavailable={accountLinksUnavailable}
          displayMode={accountDisplayMode}
          showToolbar={false}
          searchQuery={historySearchQuery}
          onSearchQueryChange={setHistorySearchQuery}
          providerFilter={historyProviderFilter}
          onProviderFilterChange={setHistoryProviderFilter}
          filterGroup={historyFilterGroup}
          onFilterGroupChange={setHistoryFilterGroup}
          onResetFilters={resetHistoryFilters}
          locale={i18n.language}
          t={t}
          onRefresh={credentialHistory.refresh}
          onConfirm={credentialHistory.confirm}
          onRevoke={credentialHistory.revoke}
          onRestore={credentialHistory.restore}
          onShowConfirmation={handleShowAccountLinksConfirmation}
        />
      ) : null}

      {activeTab === 'diagnostics' && !unsupported ? (
        <UsageMaintenanceDiagnosticsSection
          maintenance={maintenance}
          serviceStatus={serviceStatus}
          onOpenRun={openRunDetail}
          onCopyText={(text, message) => void handleCopyText(text, message)}
        />
      ) : null}

      <UsageMaintenanceSubViewEscape
        createConfirmStep={
          isRouteActive && !isAccountLinksTab && createConfirmStep && createDrawerOpen
        }
        createWorking={createWorking}
        onBackCreateConfirm={() => setCreateConfirmStep(false)}
        deleteStepOpen={
          isRouteActive && !isAccountLinksTab && Boolean(selectedRunId && deleteTargetRun)
        }
        deleteWorking={Boolean(actingRunId)}
        onBackDeleteConfirm={() => {
          setDeleteTargetRun(null);
          setDeleteAcknowledged(false);
        }}
      />

      <Drawer
        open={createDrawerOpen && isRouteActive && !isAccountLinksTab}
        onClose={closeCreateDrawer}
        width={DRAWER_WIDTH.MD}
        title={
          <DrawerIdentityHeader
            icon={<IconPlus size={18} />}
            iconBoxed
            title={
              createConfirmStep
                ? t('usage_maintenance.archive_prepare_confirm_title')
                : t('usage_maintenance.new_archive')
            }
            metaItems={[
              <DrawerStatusPill key="step" tone={createConfirmStep ? 'warning' : 'info'}>
                {createConfirmStep ? '2 / 2' : '1 / 2'}
              </DrawerStatusPill>,
              <span key="intent">
                {createIntent === 'cleanup'
                  ? t('usage_maintenance.intent_cleanup', { defaultValue: '归档并清理' })
                  : t('usage_maintenance.intent_archive', { defaultValue: '仅生成归档' })}
              </span>,
            ]}
          />
        }
        footer={
          createConfirmStep ? (
            <DrawerActionFooter
              left={
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={createWorking}
                  onClick={() => setCreateConfirmStep(false)}
                >
                  {t('common.back')}
                </Button>
              }
              right={
                <Button
                  variant="primary"
                  size="sm"
                  loading={createWorking}
                  disabled={
                    hasActiveMutex ||
                    archiveReadinessBlocked ||
                    archiveBackfillBlocked ||
                    !preview ||
                    preview.event_count <= 0 ||
                    previewLoading ||
                    Boolean(previewError)
                  }
                  onClick={() => void handleExecuteCreateArchive()}
                  data-testid="usage-maintenance-create-confirm-btn"
                >
                  {t('usage_maintenance.archive_prepare_confirm_button')}
                </Button>
              }
            />
          ) : (
            <DrawerActionFooter
              left={
                createWorking ? (
                  <Button variant="secondary" size="sm" onClick={handleStopGuidedCreate}>
                    {t('usage_maintenance.archive_prepare_stop')}
                  </Button>
                ) : undefined
              }
              right={
                <>
                  <Button variant="secondary" size="sm" onClick={closeCreateDrawer}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={
                      createWorking ||
                      !preview ||
                      preview.event_count <= 0 ||
                      previewLoading ||
                      Boolean(previewError) ||
                      hasActiveMutex ||
                      archiveReadinessBlocked ||
                      archiveBackfillBlocked
                    }
                    onClick={() => setCreateConfirmStep(true)}
                    data-testid="usage-maintenance-create-btn"
                  >
                    {t('common.next')}
                  </Button>
                </>
              }
            />
          )
        }
      >
        <DrawerBodyShell>
          <DrawerViewport>
            {maintenance ? (
              <UsageMaintenanceCreateDrawerContent
                maintenance={maintenance}
                intent={createIntent}
                retentionSelection={retentionSelection}
                customCutoff={customCutoff}
                referenceNowMS={referenceNowMS}
                resolvedCutoffMS={resolvedCutoffMS}
                recommendedDays={recommendedDays}
                rawRange={rawRange}
                preview={preview}
                previewLoading={previewLoading}
                previewError={previewError}
                working={createWorking}
                hasActiveMutex={hasActiveMutex}
                archiveReadinessBlocked={archiveReadinessBlocked}
                backfillNotice={backfillNotice}
                backfillFailed={backfillFailed}
                confirmStep={createConfirmStep}
                onChangeIntent={setCreateIntent}
                onSelectRetention={(next) => {
                  setReferenceNowMS(Date.now());
                  setRetentionSelection(next);
                }}
                onChangeCustomCutoff={(value) => {
                  setReferenceNowMS(Date.now());
                  setCustomCutoff(value);
                }}
                onRetryPreview={() => setPreviewRefreshToken((value) => value + 1)}
                onViewHistory={closeCreateDrawer}
              />
            ) : (
              <SplashScreen variant="content" />
            )}
          </DrawerViewport>
        </DrawerBodyShell>
      </Drawer>

      <Drawer
        open={Boolean(selectedRunId) && isRouteActive && !isAccountLinksTab}
        onClose={closeRunDrawer}
        width={DRAWER_WIDTH.MD}
        title={
          <DrawerIdentityHeader
            icon={deleteTargetRun ? <IconTrash2 size={18} /> : <IconClock size={18} />}
            iconBoxed
            title={
              deleteTargetRun
                ? t('usage_maintenance.delete_confirm_title')
                : t('usage_maintenance.run_detail_title', {
                    defaultValue: selectedRunId
                      ? t('usage_maintenance.archive_task_label', { runId: selectedRunId })
                      : undefined,
                  })
            }
            metaItems={[
              freshestDetail ? (
                <DrawerStatusPill
                  key="run-status"
                  tone={resolveUsageRunDrawerTone(freshestDetail.run.status)}
                  dot
                >
                  {t(`usage_maintenance.run_status_${freshestDetail.run.status}`, {
                    defaultValue: freshestDetail.run.status,
                  })}
                </DrawerStatusPill>
              ) : null,
              selectedRunId ? (
                <DrawerCopyableMeta
                  key="run-id"
                  onCopy={() =>
                    void handleCopyText(
                      selectedRunId,
                      t('usage_maintenance.run_id_copied', {
                        defaultValue: 'Task ID copied to clipboard',
                      })
                    )
                  }
                  title={`${t('common.copy')} ID`}
                >
                  {selectedRunId}
                </DrawerCopyableMeta>
              ) : null,
            ]}
          />
        }
        footer={
          deleteTargetRun ? (
            <DrawerActionFooter
              left={
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    setDeleteTargetRun(null);
                    setDeleteAcknowledged(false);
                  }}
                >
                  {t('common.back')}
                </Button>
              }
              right={
                <Button
                  variant="danger"
                  size="sm"
                  loading={actingRunId === deleteTargetRun.id}
                  disabled={
                    deleteBlocked ||
                    !deleteAcknowledged ||
                    Boolean(actingRunId) ||
                    archiveBackfillBlocked
                  }
                  onClick={() => void handleConfirmDeleteRun()}
                  data-testid="usage-maintenance-confirm-delete-btn"
                >
                  {t('usage_maintenance.delete_confirm_button', {
                    count: Math.max(
                      0,
                      deleteTargetRun.event_count - deleteTargetRun.deleted_event_count
                    ).toLocaleString(i18n.language),
                  })}
                </Button>
              }
            />
          ) : freshestDetail ? (
            <DrawerActionFooter
              left={
                <Button
                  variant="secondary"
                  size="sm"
                  loading={detailLoading}
                  onClick={() => {
                    if (selectedRunId) void refreshRunDetail(selectedRunId);
                  }}
                >
                  <IconRefreshCw size={14} aria-hidden="true" />
                  <span>{t('common.refresh')}</span>
                </Button>
              }
              right={
                <>
                  {renderRunActions(freshestDetail.run, false)}
                  <Button variant="secondary" size="sm" onClick={closeRunDrawer}>
                    {isArchiveRunActiveStatus(freshestDetail.run.status)
                      ? t('usage_maintenance.minimize')
                      : freshestDetail.run.status === 'completed' ||
                          freshestDetail.run.status === 'verified' ||
                          freshestDetail.run.status === 'cancelled'
                        ? t('usage_maintenance.done')
                        : t('common.close')}
                  </Button>
                </>
              }
            />
          ) : (
            <DrawerActionFooter
              right={
                <Button variant="secondary" size="sm" onClick={closeRunDrawer}>
                  {t('common.close')}
                </Button>
              }
            />
          )
        }
      >
        <DrawerBodyShell>
          <DrawerViewport>
            {deleteTargetRun ? (
              <>
                {backfillNotice ? (
                  <div
                    className={`${styles.alertBanner} ${backfillFailed ? styles.alertDanger : styles.alertWarn}`}
                    role={backfillFailed ? 'alert' : undefined}
                  >
                    {backfillNotice}
                  </div>
                ) : null}
                <UsageMaintenanceDeleteConfirmationView
                  run={deleteTargetRun}
                  deletionEnabled={Boolean(maintenance?.readiness.archive_delete_enabled)}
                  acknowledged={deleteAcknowledged}
                  onToggleAcknowledged={setDeleteAcknowledged}
                />
              </>
            ) : detailLoading && !freshestDetail ? (
              <SplashScreen variant="content" />
            ) : detailError && !freshestDetail ? (
              <EmptyState
                variant="inline"
                title={t('usage_maintenance.archive_response_invalid')}
                description={detailError}
              />
            ) : freshestDetail ? (
              <UsageMaintenanceRunDrawerContent
                archive={freshestDetail}
                maintenance={maintenance}
                intent={createIntent}
                working={actingRunId === freshestDetail.run.id || createWorking}
                actionError={detailError || null}
                statusToneClass={getRunStatusToneClass}
                renderActions={(run) => renderRunActions(run, false)}
                onCopyText={(text, message) => void handleCopyText(text, message)}
              />
            ) : null}
          </DrawerViewport>
        </DrawerBodyShell>
      </Drawer>

      <Modal
        open={Boolean(cancelTargetRun) && isRouteActive && !isAccountLinksTab}
        title={t('usage_maintenance.cancel_confirm_title')}
        onClose={() => setCancelTargetRun(null)}
        footer={
          <div className={styles.rowActions}>
            <Button variant="secondary" size="sm" onClick={() => setCancelTargetRun(null)}>
              {t('common.back')}
            </Button>
            <Button
              variant="danger"
              size="sm"
              loading={Boolean(cancelTargetRun && actingRunId === cancelTargetRun.id)}
              onClick={() => void handleConfirmCancelRun()}
              data-testid="usage-maintenance-confirm-cancel-btn"
            >
              {t('usage_maintenance.cancel_confirm_button')}
            </Button>
          </div>
        }
      >
        <div className={styles.modalBody}>
          <p>{t('usage_maintenance.cancel_confirm_message')}</p>
        </div>
      </Modal>

      {showFloatingProgress && activeBackgroundRun ? (
        <button
          type="button"
          className={styles.floatingProgress}
          onClick={() => openRunDetail(activeBackgroundRun.id)}
          title={t('usage_maintenance.view_active_progress')}
          data-testid="usage-maintenance-floating-progress"
        >
          <span className={styles.floatingProgressDot} aria-hidden="true" />
          <span className={styles.floatingProgressContent}>
            <span>
              {activeRunProgress
                ? t(activeRunProgress.labelKey)
                : t(`usage_maintenance.run_status_${activeBackgroundRun.status}`, {
                    defaultValue: activeBackgroundRun.status,
                  })}
            </span>
            {activeRunProgress?.percent !== null && activeRunProgress?.percent !== undefined ? (
              <span className={styles.mono}>{activeRunProgress.percent.toFixed(1)}%</span>
            ) : null}
          </span>
          <IconChevronRight size={14} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}
