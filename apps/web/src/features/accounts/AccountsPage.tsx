import { AccountComparison } from './components/AccountComparison';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type {
  MouseEvent as ReactMouseEvent,
  ReactNode,
  SetStateAction,
} from 'react';
import { createPortal } from 'react-dom';
import { useLocation, useNavigate, type BlockerFunction } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { FloatingActionDock } from '@/components/common/FloatingActionDock';
import { LocalizedPaginationFooter } from '@/components/common/LocalizedPaginationFooter';
import { PageControlBar } from '@/components/common/PageControlBar';
import { WorkspaceListPanel } from '@/components/common/WorkspaceListPanel';
import { ErrorActionLink } from '@/components/common/ErrorActionLink';
import {
  DRAWER_WIDTH,
  DrawerActionFooter,
  DrawerBodyShell,
  DrawerCopyableMeta,
  DrawerIdentityHeader,
  DrawerNotice,
  DrawerStatusPill,
  DrawerTabBar,
  DrawerTabPanel,
  DrawerViewport,
  type DrawerStatusTone,
  type DrawerTabItem,
} from '@/components/common/WorkspaceDrawer';
import { Button } from '@/components/ui/Button';
import { Drawer } from '@/components/ui/Drawer';
import { DropdownMenu, type DropdownMenuItem } from '@/components/ui/DropdownMenu';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { LoadingSpinner } from '@/components/ui/LoadingSpinner';
import { Modal } from '@/components/ui/Modal';
import { Select } from '@/components/ui/Select';
import { MultiSelect } from '@/components/ui/MultiSelect';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import {
  MetricSummaryGridSkeleton,
  WorkspaceCardsSkeleton,
  WorkspaceTableSkeleton,
} from '@/components/ui/Skeleton';
import { SortControl } from '@/components/ui/SortControl';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import {
  IconCheck,
  IconBinary,
  IconDollarSign,
  IconSend,
  IconChartLine,
  IconDownload,
  IconEye,
  IconEyeOff,
  IconFileText,
  IconKey,
  IconMoreVertical,
  IconModelCluster,
  IconPin,
  IconPlus,
  IconRefreshCw,
  IconRotateCcw,
  IconSearch,
  IconSettings,
  IconShield,
  IconSlidersHorizontal,
  IconTrash2,
  IconTrendingUp,
  IconX,
} from '@/components/ui/icons';
import {
  ANTIGRAVITY_CONFIG,
  CLAUDE_CONFIG,
  CODEX_CONFIG,
  CODEX_SUMMARY_CONFIG,
  KIMI_CONFIG,
  XAI_CONFIG,
  buildObservedCodexQuotaState,
  buildQuotaFailureState,
  invalidateGenericQuotaRefresh,
  refreshQuotaWithConfig,
  refreshGenericPluginQuota,
  type QuotaConfig,
  type QuotaRefreshResult,
  type QuotaSetter,
} from '@/components/quota';
import {
  getScopedQuotaState,
} from '@/components/quota/quotaConfigs';
import {
  useClientPagination,
  useHeaderRefresh,
  useInterval,
  useMediaQuery,
  usePersistedViewMode,
} from '@/hooks';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { useUnsavedChangesGuard } from '@/hooks/useUnsavedChangesGuard';
import { useIsRouteActive } from '@/router/routeActivity';
import {
  getAuthFileIcon,
  parseExcludedModelsText,
} from '@/features/authFiles/constants';
import {
  useAuthFilesData,
  type AuthFilesCredentialMutation,
} from '@/features/authFiles/hooks/useAuthFilesData';
import { useAuthFilesOauth } from '@/features/authFiles/hooks/useAuthFilesOauth';
import {
  getAuthFileModelsTargetKey,
  useAuthFilesModels,
} from '@/features/authFiles/hooks/useAuthFilesModels';
import { useAuthFileConfigurationEditor } from '@/features/authFiles/hooks/useAuthFileConfigurationEditor';
import {
  createCredentialInspectionSnapshotScopeKey,
  useCredentialInspectionSnapshot,
} from '@/features/accounts/hooks/useCredentialInspectionSnapshot';
import { useAccountsWorkspaceRefresh } from '@/features/accounts/hooks/useAccountsWorkspaceRefresh';
import { useHeaderSnapshotsLoader } from '@/features/monitoring/hooks/useHeaderSnapshotsLoader';
import { CredentialHealthInspectionWorkspace } from '@/features/monitoring/components/CredentialHealthInspectionWorkspace';
import { AuthJsonPasteModal } from '@/features/authFiles/components/AuthJsonPasteModal';
import { OAuthExcludedCard } from '@/features/authFiles/components/OAuthExcludedCard';
import {
  OAuthExcludedEditorModal,
  OAuthModelAliasEditorModal,
} from '@/features/authFiles/components/OAuthEditorModals';
import { OAuthModelAliasCard } from '@/features/authFiles/components/OAuthModelAliasCard';
import { CodexReauthDialog } from '@/features/oauth/CodexReauthDialog';
import {
  CodexReauthReconciliationError,
  createCodexReauthTargetFromAuthFile,
  type CodexReauthTarget,
} from '@/features/oauth/codexReauthModel';
import { SiwcStatusBadge } from '@/components/ui/SiwcStatusBadge';
import {
  getSiwcBindingStatus,
  readSiwcExpiresAtForDisplay,
  supportsSiwcBinding,
} from '@/entities/accounts/siwcBinding';
import { runCredentialVisibilityRetry } from '@/features/accounts/model/accountCredentialVisibilityRetry';
import {
  ACCOUNT_CODEX_STATUS_FILTERS,
  buildAccountInspectionBySelectionKey,
  buildAccountMetrics,
  buildAccountRows,
  filterSuppressedAccountInspectionResults,
  findAccountRowForInspectionTarget,
  filterAccountRows,
  getAccountAvailabilityBoundaryAtMs,
  getHandledAccountInspectionResultKeys,
  getPlanOptionLabel,
  getPlanOptionValues,
  getPlanOptions,
  getProviderOptions,
  hasAuthFileVerifiedAutomaticRefreshProvenance,
  isAccountCodexStatusFilter,
  normalizeAccountProvider,
  readAuthFileAvailabilityRefreshBoundaryAtMs,
  readAuthFileCredentialRefreshAtMs,
  readAuthFileUnverifiedAdoptedReplacementAtMs,
  readAuthFileVerifiedAuthAtMs,
  readAuthFileUpdatedAtMs,
  sortAccountRows,
  type AccountQuotaBand,
  type AccountRow,
  type AccountRowSort,
  type AccountStatusFilter,
} from '@/features/accounts/model/accountRows';
import {
  buildInspectionCodexQuotaState,
  getEffectiveAccountInspectionAction,
  getAccountCredentialEvidenceCutoffs,
  getCodexQuotaEvidenceAtMs,
  isEvidenceOlderThan,
  isKnownHealthyCodexQuota,
  mergeConfirmedReauthCodexQuotaStates,
  reconcileCodexQuotaEvidence,
  stripSupersededAccountInspectionStatus,
  type AccountCredentialEvidenceBoundary,
} from '@/features/accounts/model/accountCredentialEvidence';
import {
  CODEX_COOLDOWN_OWNER,
  canReconcileCodexCooldownFromQuota,
  classifyCodexCooldownIdentity,
  getCodexCooldownTarget,
  hasBlockingCodexCooldownDiagnostics,
  hasSameCodexCredentialIdentity,
  readCodexGatewayCooldown,
  reconcileCodexCooldown,
  shouldReloadAfterCooldown,
  type CodexCooldownOutcome,
  type CodexCooldownTarget,
} from '@/features/accounts/model/codexCooldownSync';
import {
  CLAUDE_COOLDOWN_OWNER,
  classifyClaudeCooldownIdentity,
  getClaudeCooldownTarget,
  hasBlockingClaudeCooldownDiagnostics,
  hasBlockingClaudeCredentialStatus,
  hasSameClaudeCredentialIdentity,
  isKnownHealthyClaudeQuota,
  reconcileClaudeCooldown,
  type ClaudeCooldownOutcome,
  type ClaudeCooldownTarget,
} from '@/features/accounts/model/claudeCooldownSync';
import {
  getProxyCooldownClearAvailability,
  readProxyCooldownState,
} from '@/features/accounts/model/proxyCooldown';
import { isResourceNotFoundError, readHttpStatus } from '@/services/api/v8Fallback';
import {
  loadAccountCredentialEvidenceBoundaryState,
  saveAccountCredentialEvidenceBoundaryState,
} from '@/features/accounts/model/accountCredentialEvidenceStorage';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import {
  acknowledgeAccountCredentialMutationMarkers,
  createAccountCredentialMutationBaseline,
  hasAccountCredentialMutationEvidence,
  listAccountCredentialMutationMarkers,
  resolveAccountCredentialMutationFiles,
  type AccountCredentialMutationMarker,
} from '@/features/accounts/model/accountCredentialMutationMarker';
import {
  acknowledgePendingAccountDirectReauths,
  createAccountDirectReauthBaseline,
  listPendingAccountDirectReauths,
  reconcileAccountDirectReauth,
  recordPendingAccountDirectReauth,
  type AccountDirectReauthBaseline,
  type AccountDirectReauthReconciliation,
  type PendingAccountDirectReauth,
} from '@/features/accounts/model/accountDirectReauth';
import { buildAccountRecommendations } from '@/features/accounts/model/quotaRecommendations';
import {
  buildAccountListItem,
  buildRecommendationBySelectionKey,
  type AccountListHealthStatusKey,
} from '@/features/accounts/model/accountListPresentation';
import {
  buildAccountHistoryByRowKey,
  buildAccountHistoryTargetBatches,
  buildAccountHistoryTargetEntries,
  partitionAccountHistoryTargetBatches,
  retainAccountHistoryRowKeys,
  type AccountHistoryTargetEntry,
} from '@/features/accounts/model/accountHistoryRows';
import { mapWithConcurrency } from '@/features/accounts/model/asyncPool';
import { accountWindowUsageBatches } from '@/features/accounts/model/accountWindowUsageBatches';
import {
  buildAccountWindowUsageByKey,
  buildAccountWindowUsageTargetEntries,
  filterAccountWindowUsageByTargetRanges,
  type AccountWindowUsageTargetEntry,
} from '@/features/accounts/model/accountWindowUsageRows';
import {
  buildAccountQuotaDisplayWindows,
  createTranslateQuotaWindowLabel,
  type AccountQuotaDisplayWindow,
} from '@/features/accounts/model/accountQuotaDisplayWindows';
import {
  buildAccountQuotaWindowDefinitions,
  type AccountQuotaWindowDefinition,
} from '@/features/accounts/model/accountQuotaWindowDefinitions';
import { ProviderStatusBar } from '@/components/providers/ProviderStatusBar';
import { statusBarDataFromRecentRequests } from '@/utils/recentRequests';
import {
  buildAccountQuotaSnapshotQueryAccounts,
  buildAccountQuotaSnapshotWriteEntries,
  buildGenericQuotaSnapshotWriteEntriesForRow,
  extractPlanTypeFromQuotaSnapshots,
  filterPersistedAccountQuotaSnapshotsForRow,
  getConfirmedApiQueryQuotaSnapshotAtMs,
  mergeCodexResetCreditsFromQuotaSnapshots,
  mergeAccountQuotaSnapshotWindows,
  resolveGenericQuotaSnapshotLabel,
  resolveGenericQuotaSnapshotObservation,
} from '@/features/accounts/model/accountQuotaSnapshots';
import {
  ACCOUNT_OVERVIEW_ACTIVITY_RANGE_MS,
  buildAccountDetailViewModel,
  buildOverviewRecentStatus,
} from '@/features/accounts/model/accountDetailViewModel';
import { ClaudeQuotaReset } from '@/features/accounts/components/ClaudeQuotaReset';
import { hasClaudeResetPending } from '@/services/api/claudeQuotaReset';
import { getClaudeResetsRemaining } from '@/utils/quota/claudeReset';
import {
  buildAccountModelRuleDiff,
  buildAccountModelRuleProjection,
  getAccountModelExclusionPriority,
  type AccountModelRuleProjection,
} from '@/features/accounts/model/accountModelRules';
import {
  ACCOUNT_SORT_DEFAULT_DIRECTIONS,
  ACCOUNT_SORT_FIELD_OPTIONS,
  DETAIL_EVENTS_LIMIT,
  DETAIL_EVENTS_RANGE_MS,
  PAGE_SIZE_OPTIONS,
  formatHistoryNumber,
  formatHistorySuccessRate,
  getAccountHistoryTitle,
  formatPercent,
  formatQuotaRemainingPercentDisplay,
  formatQuotaRemainingPercentParts,
  formatQuotaResetDisplay,
  formatQuotaResetRelative,
  formatQuotaResetTooltipParams,
  getAccountQuotaLifecycleBarOverride,
  getAccountSortFieldOption,
  getProviderLabel,
  getQuotaWindowReadableLabel,
  parsePriorityValue,
  resolveWindowDurationSeconds,
  selectAccountQuotaMainListWindows,
  registerActivePluginProviderLabelResolver,
  toAuthFileCodexInspectionSnapshot,
  type AccountDetailActiveTab,
  type AccountSortFieldValue,
  type AccountQuotaLifecycleBarOverride,
  type AccountsView,
  type DetailTab,
} from '@/features/accounts/model/accountsPagePresentation';
import {
  buildAccountSubscriptionPresentation,
  resolveAccountListSubscriptionQuota,
} from '@/features/accounts/model/accountSubscriptionPresentation';
import {
  requiresConfirmedQuotaLifecycle,
  resolveAccountQuotaWindowUsageAndForecast,
} from '@/features/accounts/model/accountQuotaWindowUsagePresentation';
import {
  formatCompactNumber,
  formatCompactUsd,
  formatUsd,
  UNAVAILABLE_COST_DISPLAY,
} from '@/utils/usage';
import { formatDateTime } from '@/utils/format';
import { resolveCredentialIdentity } from '@/utils/authFileCredentialIdentity';
import {
  getAuthFileCodexInspectionKeyForFile,
  getAuthFileCodexInspectionKeyForIdentity,
  getAuthFileNameFromSelectionKey,
  getAuthFileCodexStatus,
  getAuthFilePatchTarget,
  getAuthFileSelectionKey,
  getAuthFileCredentialStatusCodes,
  getAuthFileScopedCodexQuota,
  getFreshAuthFileCodexStatusSources,
  hasActiveCodexInspectionAuthenticationFailure,
  hasPartialSharedAuthFileSelection,
  sanitizeSupersededAuthQuotaState,
  sanitizeSupersededAuthHeaderSnapshot,
  isObservedCodexAuthenticationError,
} from '@/features/authFiles/model/credentialStatus';
import {
  buildUsageValueRowFromMonitoringSummary,
  buildUsageValueRowsFromRecent,
  type UsageValueRow,
} from '@/features/accounts/model/usageValueRows';
import {
  buildOAuthRulePreviewRows,
  getOAuthRulePreviewProviders,
  partitionOAuthRulePreviewRows,
} from '@/features/accounts/model/oauthRulePreview';
import { resolveAccountReauthAction } from '@/features/accounts/model/accountReauth';
import {
  beginAccountOAuthReauthSession,
  buildAccountOAuthReauthPath,
  readCompletedAccountReauthResultKeys,
  recordCompletedAccountReauthSession,
} from '@/features/accounts/model/accountReauthSession';
import { beginAccountQuotaRequest } from '@/features/accounts/model/accountQuotaRequestGate';
import {
  buildAccountOperationalItemsByRowKey,
  getAccountOperationalItemIdentityKey,
} from '@/features/accounts/model/accountOperationalScope';
import {
  getAccountRequestCredentialEvidence,
  isAccountQuotaRefreshEvidenceSuperseded,
  isAccountInspectionStatusEvidenceCurrent,
  isAccountRequestCredentialEvidenceCurrent,
  resolveAccountAuthenticationProblemEvidence,
  resolveAccountRequestHealthEvidence,
  type AccountRequestEvidenceInput,
} from '@/features/accounts/model/accountHealthEvidence';
import {
  DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE,
  readAccountsWorkspaceUiState,
  writeAccountsWorkspaceUiState,
  type AccountOperationalFilter,
  type AccountsLayoutMode,
  type AccountsOauthViewMode,
  type AccountsWorkspaceUiState,
} from '@/features/accounts/model/accountsWorkspaceUiState';
import { applyAccountPinnedOrder } from '@/features/accounts/model/accountPinnedRows';
import {
  readAccountsWorkspaceUrlState,
  writeAccountsWorkspaceUrlSearch,
  type AccountsWorkspaceUrlState,
} from '@/features/accounts/model/accountsWorkspaceUrlState';
import {
  AccountConfigurationTab,
  AccountDiagnosticsTab,
  AccountLatestRequest,
  AccountMetricsGrid,
  AccountModelsTab,
  AccountOverviewTab,
  AccountProviderTabs,
  AccountQuotaTab,
  AccountsBatchDeletePreview,
  CodexResetCreditModal,
  type CodexResetCreditModalNotice,
  type CodexResetUnknownOutcomeStatus,
} from '@/features/accounts/components';
import { AccountPluginTab } from '@/features/accounts/components/accountDetail';
import {
  accountQuotaSnapshotApi,
  authFilesApi,
  consumeCodexRateLimitResetCredit,
  createCodexRedeemRequestId,
  monitoringAnalyticsApi,
  usageServiceApi,
  type AccountActionCandidate,
  type AccountQuotaSnapshotObservationInput,
  type AccountQuotaSnapshotWriteEntry,
  type AccountQuotaSnapshotWindow,
  type ConsumeCodexResetCreditResult,
  type MonitoringAnalyticsAccountStatRow,
  type MonitoringAnalyticsEventRow,
  type MonitoringAnalyticsRecentFailure,
  type MonitoringAnalyticsSummary,
  type MonitoringAccountHistoryItem,
  type MonitoringAccountHistoryResponse,
  type MonitoringAccountWindowUsageItem,
  type QuotaCooldownInfo,
  type UsageHeaderSnapshot,
  type UsageHeaderSnapshotsResponse,
  type ApiClientRequestScope,
} from '@/services/api';
import type {
  AuthFileItem,
  CodexConsumableResetCredit,
  CodexQuotaState,
  CodexResetConsumeStatePhase,
  CodexResetCreditSelectionBlockReason,
  CodexResetCreditSelectionMode,
  CodexResetUnknownReconciliationResult,
  CodexResetUnknownReconciliationStatus,
  XaiQuotaState,
} from '@/types';
import {
  acquireCodexResetCreditLocks,
  buildCodexResetCreditLockKey,
  buildCodexResetCreditLockKeys,
  clearCodexResetPendingIntent,
  createCodexResetTransactionId,
  fetchCodexResetCredits,
  formatCodexResetCreditShortId,
  getCodexResetPendingIntent,
  hasCodexResetCreditsAccountMismatch,
  hasCodexResetPendingIntentForCredential,
  isCodexChatgptAccountIdInvalid,
  isCodexResetCreditLockActive,
  isCredentialQuotaSupported,
  isNativeQuotaProvider,
  resolveCredentialQuotaCapability,
  mergeCodexResetCreditsEvidence,
  parseCodexResetCreditTimestampMs,
  reconcileCodexResetUnknownOutcome,
  recordCodexResetCreditAudit,
  recordCodexResetPendingIntent,
  resolveCodexChatgptAccountId,
  resolveCodexResetCreditsObservationCount,
  selectCodexResetCreditForConsumption,
  updateCodexResetPendingIntent,
  type CodexResetAuditCooldownStatus,
  type CodexResetAuditGatewayStatus,
  type CodexResetCreditLockAcquireResult,
  type CodexResetCreditLockHandle,
  type CodexResetCreditsData,
  type CodexResetCreditsMergeInput,
  type CodexResetObservedCreditStatus,
  type CodexResetPendingIntentStatus,
} from '@/utils/quota';
import type { AuthJsonInputType } from '@/features/authFiles/sessionAuthConverter';
import {
  maskQuotaAccountText,
  type QuotaAccountDisplayMode,
} from '@/components/quota/quotaDisplay';
import {
  captureQuotaCacheGeneration,
  commitIfQuotaCacheCurrent,
  publishAccountCredentialMutationRevision,
  useAuthStore,
  useNotificationStore,
  usePinnedAccountsStore,
  usePluginCatalogStore,
  useQuotaStore,
  useThemeStore,
} from '@/stores';
import { isQuotaCacheGenerationCurrent } from '@/stores/useQuotaStore';
import {
  getPluginInstanceKey,
  parsePluginDetailTabId,
  resolveAccountDetailPluginTabs,
  resolvePluginProviderBrand,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import { useUsageHeaderSnapshotStore } from '@/stores/useUsageHeaderSnapshotStore';
import { normalizeAuthIndex } from '@/utils/authIndex';
import { isReservedBuiltInProvider } from '@/utils/providerKeys';
import { copyToClipboard } from '@/utils/clipboard';
import {
  buildUsageHeaderSnapshotLookup,
  getHeaderSnapshotErrorCode,
  getHeaderSnapshotErrorKind,
  getHighConfidenceUsageHeaderSnapshotForAuthFile,
  hasUsageHeaderQuotaSignal,
  isUsageHeaderQuotaSnapshotExpired,
} from '@/utils/usageHeaderSnapshots';
import {
  areGenericQuotaBindingsEqual,
  buildQuotaCredentialIdentity,
  getCredentialScopedQuotaState,
  getGenericQuotaBindingSignature,
  getQuotaCredentialStoreKey,
  getScopedGenericQuotaState,
  resolveGenericQuotaBinding,
} from '@/utils/quota/credentialScope';
import {
  buildProviderCredentialTaskPlan,
  runProviderCredentialTaskPlan,
} from '@/utils/quota/providerRefreshScheduler';
import { createCodexInspectionConnectionFingerprint } from '@/features/monitoring/codexInspection';
import type {
  CredentialHealthInspectionMode,
  CredentialInspectionSnapshot,
  CredentialInspectionTarget,
} from '@/features/monitoring/model/credentialInspectionSnapshot';
import { getServerCredentialMutationSyncKey } from '@/features/monitoring/model/credentialInspectionSnapshot';
import { resolveAntigravityActionLink } from '@/utils/antigravityErrorLinks';
import styles from './AccountsPage.module.scss';

const renderAccountDetailTrigger = ({
  isSelectionMode,
  className,
  title,
  ariaLabel,
  kind,
  onOpen,
  children,
}: {
  isSelectionMode: boolean;
  className: string;
  title: string;
  ariaLabel: string;
  kind: 'history' | 'quota';
  onOpen: () => void;
  children: ReactNode;
}) =>
  isSelectionMode ? (
    <div className={className} title={title} data-account-detail-region={kind}>
      {children}
    </div>
  ) : (
    <button
      type="button"
      className={`${className} ${styles.accountCardDetailTrigger}`}
      title={title}
      aria-label={ariaLabel}
      data-account-detail-region={kind}
      data-account-detail-trigger={kind}
      onClick={(event) => {
        event.stopPropagation();
        onOpen();
      }}
    >
      {children}
    </button>
  );

const MAX_CONCURRENT_QUOTA_REFRESHES_PER_PROVIDER = 1;
const MAX_CONCURRENT_QUOTA_REFRESH_PROVIDERS = 3;
const MAX_CONCURRENT_ACCOUNT_HISTORY_REQUESTS = 2;

// Keep measurements for a window in the same read. Publish only after all
// batches finish, so changing pages cannot mix two different as-of times.
const loadWindowUsage = async (
  base: string,
  key: string | undefined,
  entries: AccountWindowUsageTargetEntry[],
  signal: AbortSignal
) => {
  const items: MonitoringAccountWindowUsageItem[] = [];
  for (const windows of accountWindowUsageBatches(entries)) {
    if (signal.aborted) return [];
    const response = await monitoringAnalyticsApi.getAccountWindowUsage(
      base, key, { windows }, signal
    );
    items.push(...(response.items ?? []));
  }
  return items;
};

const PASSIVE_ACCOUNTS_EVIDENCE_REFRESH_MS = 60_000;
const CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX = 'unique-file-name\u0000';
const ACCOUNT_HISTORY_SWR_PREFIX = 'accounts-history-map';

type ScopedAccountHistory = {
  item: MonitoringAccountHistoryItem;
  identitySignature: string;
};

type AccountHistorySwrEntries = Array<[string, ScopedAccountHistory]>;
const CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX = 'source-file\u0000';
const CREDENTIAL_EVIDENCE_PROVIDER_BOUNDARY_PREFIX = 'provider\u0000';
const ANTIGRAVITY_MULTI_WINDOW_PLAN_TYPES = new Set(['pro', 'ultra', 'ultra-lite']);
const ANTIGRAVITY_MAIN_LIST_QUOTA_WINDOW_LIMIT = 5;

type AccountQuotaRefreshMode = 'summary' | 'detail';

const getAccountQuotaRefreshKey = (row: AccountRow): string =>
  `${row.provider}:${getQuotaCredentialStoreKey(row.raw)}`;

const getQuotaWindowScopeIdentity = (
  providerWindowId: string,
  modelScope: AccountQuotaWindowDefinition['modelScope']
): string => {
  const normalizedModels = (modelScope.models ?? [])
    .map((model) => model.trim().toLowerCase())
    .filter(Boolean)
    .sort();
  return [
    providerWindowId.trim(),
    modelScope.kind.trim().toLowerCase(),
    modelScope.key?.trim().toLowerCase() ?? '',
    ...normalizedModels,
  ].join('\u0000');
};

const getMainListQuotaWindowLimit = (
  layoutMode: AccountsLayoutMode,
  row: AccountRow
): number => {
  if (row.provider === ANTIGRAVITY_CONFIG.type) {
    if (layoutMode === 'table') return ANTIGRAVITY_MAIN_LIST_QUOTA_WINDOW_LIMIT;
    return ANTIGRAVITY_MULTI_WINDOW_PLAN_TYPES.has(row.canonicalPlanType ?? '')
      ? ANTIGRAVITY_MAIN_LIST_QUOTA_WINDOW_LIMIT
      : 2;
  }
  return layoutMode === 'table' ? 4 : 2;
};

const getCardQuotaWindowGroups = (
  row: AccountRow,
  windows: AccountQuotaDisplayWindow[]
): Array<{ key: string; windows: AccountQuotaDisplayWindow[] }> => {
  if (row.provider !== ANTIGRAVITY_CONFIG.type) return [{ key: 'all', windows }];

  const grouped = new Map<string, AccountQuotaDisplayWindow[]>();
  windows.forEach((window) => {
    const key = window.groupLabel?.trim() || window.modelScope?.key || window.key;
    const group = grouped.get(key) ?? [];
    group.push(window);
    grouped.set(key, group);
  });

  return [...grouped.entries()].map(([key, groupWindows]) => ({
    key,
    windows: groupWindows
      .map((window, index) => ({ window, index }))
      .sort((left, right) => {
        const durationDiff =
          resolveWindowDurationSeconds(left.window) - resolveWindowDurationSeconds(right.window);
        return durationDiff !== 0 ? durationDiff : left.index - right.index;
      })
      .map(({ window }) => window),
  }));
};

type AccountQuotaRefreshOutcome =
  | {
      status: 'success';
      rateLimited?: boolean;
      cooldownSyncFailed?: boolean;
      cooldownSyncProvider?: 'codex' | 'claude';
    }
  | { status: 'error'; error: string; errorStatus?: number }
  | { status: 'skipped'; reason: 'provider_rate_limit' }
  | { status: 'ignored' };

type AccountHistoryLoadOutcome = { status: 'success' } | { status: 'error'; error: string };

type CodexResetCreditRequestEntry = {
  promise: Promise<CodexResetCreditsData | null>;
  isCurrent: () => boolean;
  quotaGenerationAtStart: number;
};

const toAccountQuotaRefreshOutcome = <TState, TData>(
  result: QuotaRefreshResult<TState, TData> | null
): AccountQuotaRefreshOutcome => {
  if (!result) return { status: 'ignored' };
  if (result.status === 'success') {
    const rawData = typeof result.data === 'object' && result.data !== null
      ? (result.data as Record<string, unknown>)
      : null;
    const isRateLimited =
      Boolean(rawData?.rateLimited) ||
      Boolean((rawData?.billingSummary as Record<string, unknown> | undefined)?.rateLimited);
    return {
      status: 'success',
      ...(isRateLimited ? { rateLimited: true } : {}),
    };
  }
  return { status: 'error', error: result.error, errorStatus: result.errorStatus };
};

interface CodexCredentialEvidenceInvalidation {
  file: AuthFileItem;
  invalidatedAtMs: number;
}

interface AccountDirectReauthReconciliationBatch {
  files: AuthFileItem[];
  reconciliations: Map<string, AccountDirectReauthReconciliation>;
}

interface AccountCredentialEvidenceBoundarySessionState {
  scopeKey: string;
  evidence: Map<string, AccountCredentialEvidenceBoundary>;
  status: Map<string, AccountCredentialEvidenceBoundary>;
}

const EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY: AccountCredentialEvidenceBoundary = {
  localAtMs: 0,
  inspectionAtMs: 0,
  inspectionBaselinePending: false,
  headerAtMs: 0,
  headerBaselinePending: false,
  actionAtMs: 0,
  actionBaselinePending: false,
  authenticationActionAtMs: 0,
  authenticationActionBaselinePending: false,
  quotaActionAtMs: 0,
  quotaActionBaselinePending: false,
  cooldownAtMs: 0,
  cooldownBaselinePending: false,
  fallbackInspectionAtMs: 0,
  fallbackInspectionBaselinePending: false,
  fallbackHeaderAtMs: 0,
  fallbackHeaderBaselinePending: false,
  fallbackActionAtMs: 0,
  fallbackActionBaselinePending: false,
  fallbackCooldownAtMs: 0,
  fallbackCooldownBaselinePending: false,
  authenticationAtMs: 0,
  rawStatusAtMs: 0,
  rawStatusMessages: [],
  rawStatusCodes: [],
};

const mirrorAccountCredentialEvidenceBoundaryToFallback = (
  boundary: AccountCredentialEvidenceBoundary
): AccountCredentialEvidenceBoundary => ({
  ...boundary,
  fallbackInspectionAtMs: Math.max(boundary.fallbackInspectionAtMs, boundary.inspectionAtMs),
  fallbackInspectionBaselinePending:
    boundary.fallbackInspectionBaselinePending === true ||
    boundary.inspectionBaselinePending === true,
  fallbackHeaderAtMs: Math.max(boundary.fallbackHeaderAtMs, boundary.headerAtMs),
  fallbackHeaderBaselinePending:
    boundary.fallbackHeaderBaselinePending === true || boundary.headerBaselinePending === true,
  fallbackActionAtMs: Math.max(boundary.fallbackActionAtMs, boundary.actionAtMs),
  fallbackActionBaselinePending:
    boundary.fallbackActionBaselinePending === true || boundary.actionBaselinePending === true,
  fallbackCooldownAtMs: Math.max(boundary.fallbackCooldownAtMs, boundary.cooldownAtMs),
  fallbackCooldownBaselinePending:
    boundary.fallbackCooldownBaselinePending === true || boundary.cooldownBaselinePending === true,
  authenticationAtMs: boundary.authenticationAtMs,
  rawStatusAtMs: boundary.rawStatusAtMs,
  rawStatusMessages: boundary.rawStatusMessages,
  rawStatusCodes: boundary.rawStatusCodes,
});

const toFallbackAccountCredentialEvidenceBoundary = (
  boundary: AccountCredentialEvidenceBoundary
): AccountCredentialEvidenceBoundary => ({
  ...EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
  localAtMs: boundary.localAtMs,
  fallbackInspectionAtMs: Math.max(boundary.fallbackInspectionAtMs, boundary.inspectionAtMs),
  fallbackInspectionBaselinePending:
    boundary.fallbackInspectionBaselinePending === true ||
    boundary.inspectionBaselinePending === true,
  fallbackHeaderAtMs: Math.max(boundary.fallbackHeaderAtMs, boundary.headerAtMs),
  fallbackHeaderBaselinePending:
    boundary.fallbackHeaderBaselinePending === true || boundary.headerBaselinePending === true,
  fallbackActionAtMs: Math.max(boundary.fallbackActionAtMs, boundary.actionAtMs),
  fallbackActionBaselinePending:
    boundary.fallbackActionBaselinePending === true || boundary.actionBaselinePending === true,
  fallbackCooldownAtMs: Math.max(boundary.fallbackCooldownAtMs, boundary.cooldownAtMs),
  fallbackCooldownBaselinePending:
    boundary.fallbackCooldownBaselinePending === true || boundary.cooldownBaselinePending === true,
  authenticationAtMs: boundary.authenticationAtMs,
  rawStatusAtMs: boundary.rawStatusAtMs,
  rawStatusMessages: boundary.rawStatusMessages,
  rawStatusCodes: boundary.rawStatusCodes,
});

const getCredentialEvidenceUniqueFileNameBoundaryKey = (fileName: string): string =>
  `${CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX}${fileName}`;

const getCredentialEvidenceSourceFileBoundaryKey = (fileName: string): string =>
  `${CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX}${fileName}`;

const getCredentialEvidenceProviderBoundaryKey = (provider: string): string =>
  `${CREDENTIAL_EVIDENCE_PROVIDER_BOUNDARY_PREFIX}${provider}`;

const clearCredentialSpecificFallbackEvidence = (
  boundary: AccountCredentialEvidenceBoundary
): AccountCredentialEvidenceBoundary => ({
  ...boundary,
  authenticationAtMs: 0,
  rawStatusAtMs: 0,
  rawStatusMessages: [],
  rawStatusCodes: [],
});

const keepAuthenticationRecoveryBoundary = (
  boundary: AccountCredentialEvidenceBoundary
): AccountCredentialEvidenceBoundary => ({
  ...boundary,
  inspectionAtMs: 0,
  inspectionBaselinePending: false,
  headerAtMs: 0,
  headerBaselinePending: false,
  fallbackInspectionAtMs: 0,
  fallbackInspectionBaselinePending: false,
  fallbackHeaderAtMs: 0,
  fallbackHeaderBaselinePending: false,
});

const recordObservedExternalReplacementBoundaries = (
  current: Map<string, AccountCredentialEvidenceBoundary>,
  files: readonly AuthFileItem[]
): Map<string, AccountCredentialEvidenceBoundary> => {
  let next: Map<string, AccountCredentialEvidenceBoundary> | null = null;
  files.forEach((file) => {
    // Check refresh provenance independently of transient disabled/unavailable/cooldown
    // states so viewing a renewed credential during cooldown or disable never persists
    // its renewal-stamped adopted_at as a permanent grant replacement.
    if (hasAuthFileVerifiedAutomaticRefreshProvenance(file)) return;
    const observedReplacementAtMs = readAuthFileUnverifiedAdoptedReplacementAtMs(file);
    if (observedReplacementAtMs <= 0) return;
    const key = getAuthFileSelectionKey(file);
    const existing = current.get(key);
    const existingAvailabilityAtMs = existing?.availabilityAtMs ?? 0;
    if (existingAvailabilityAtMs >= observedReplacementAtMs) return;
    if (!next) next = new Map(current);
    next.set(key, {
      ...(existing ?? EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY),
      availabilityAtMs: observedReplacementAtMs,
    });
  });
  return next ?? current;
};

const releaseObservedRawStatusBoundaries = (
  current: Map<string, AccountCredentialEvidenceBoundary>,
  files: readonly AuthFileItem[]
): Map<string, AccountCredentialEvidenceBoundary> => {
  let next: Map<string, AccountCredentialEvidenceBoundary> | null = null;
  current.forEach((boundary, key) => {
    const boundaryRawStatusMessages = boundary.rawStatusMessages ?? [];
    const boundaryRawStatusCodes = boundary.rawStatusCodes ?? [];
    const uniqueFileNameFallback = key.startsWith(
      CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX
    );
    if (
      boundaryRawStatusMessages.length === 0 &&
      boundaryRawStatusCodes.length === 0 &&
      (!uniqueFileNameFallback ||
        (boundary.authenticationAtMs === 0 && boundary.rawStatusAtMs === 0))
    ) {
      return;
    }
    let matchingFiles: readonly AuthFileItem[];
    if (key.startsWith(CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX)) {
      const fileName = key.slice(CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX.length);
      matchingFiles = files.filter((file) => file.name === fileName);
    } else if (key.startsWith(CREDENTIAL_EVIDENCE_PROVIDER_BOUNDARY_PREFIX)) {
      const provider = key.slice(CREDENTIAL_EVIDENCE_PROVIDER_BOUNDARY_PREFIX.length);
      matchingFiles = files.filter((file) => normalizeAccountProvider(file) === provider);
    } else if (uniqueFileNameFallback) {
      const fileName = key.slice(CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX.length);
      matchingFiles = files.filter((file) => file.name === fileName);
    } else {
      matchingFiles = files.filter((file) => getAuthFileSelectionKey(file) === key);
    }
    const hasCredentialSpecificFallbackEvidence =
      boundary.authenticationAtMs > 0 ||
      boundary.rawStatusAtMs > 0 ||
      boundaryRawStatusMessages.length > 0 ||
      boundaryRawStatusCodes.length > 0;
    if (matchingFiles.length === 0) {
      if (!uniqueFileNameFallback || !hasCredentialSpecificFallbackEvidence) return;
      if (!next) next = new Map(current);
      next.set(key, clearCredentialSpecificFallbackEvidence(boundary));
      return;
    }
    const sharedUniqueFileNameFallback = uniqueFileNameFallback && matchingFiles.length > 1;
    const boundaryForRelease = sharedUniqueFileNameFallback
      ? clearCredentialSpecificFallbackEvidence(boundary)
      : boundary;
    const shouldReleaseCredentialSpecificFallback =
      sharedUniqueFileNameFallback &&
      (boundaryForRelease.authenticationAtMs !== boundary.authenticationAtMs ||
        boundaryForRelease.rawStatusAtMs !== boundary.rawStatusAtMs ||
        boundaryForRelease.rawStatusMessages.length !== boundaryRawStatusMessages.length ||
        boundaryForRelease.rawStatusCodes.length !== boundaryRawStatusCodes.length);
    if (
      boundaryRawStatusMessages.length === 0 &&
      boundaryRawStatusCodes.length === 0 &&
      !shouldReleaseCredentialSpecificFallback
    ) {
      return;
    }
    const currentMessages = new Set(matchingFiles.map(readAccountRawStatusMessage).filter(Boolean));
    const currentStatusCodes = new Set(
      matchingFiles.flatMap((file) => getAuthFileCredentialStatusCodes(file))
    );
    const remainingMessages = sharedUniqueFileNameFallback
      ? []
      : boundaryRawStatusMessages.filter((message) => currentMessages.has(message));
    const remainingStatusCodes = sharedUniqueFileNameFallback
      ? []
      : boundaryRawStatusCodes.filter((statusCode) => currentStatusCodes.has(statusCode));
    if (
      !shouldReleaseCredentialSpecificFallback &&
      remainingMessages.length === boundaryRawStatusMessages.length &&
      remainingStatusCodes.length === boundaryRawStatusCodes.length
    ) {
      return;
    }
    if (!next) next = new Map(current);
    next.set(key, {
      ...boundaryForRelease,
      rawStatusAtMs:
        remainingMessages.length > 0 || remainingStatusCodes.length > 0
          ? boundaryForRelease.rawStatusAtMs
          : 0,
      rawStatusMessages: remainingMessages,
      rawStatusCodes: remainingStatusCodes,
    });
  });
  return next ?? current;
};

const pruneCodexQuotaStatesForCredentialMutation = (
  current: Record<string, CodexQuotaState>,
  {
    affectedFileNames,
    invalidatedStoreKeys = new Set<string>(),
    preservedFiles = [],
    preserveEvidenceAfterMs = 0,
  }: {
    affectedFileNames: ReadonlySet<string>;
    invalidatedStoreKeys?: ReadonlySet<string>;
    preservedFiles?: readonly AuthFileItem[];
    preserveEvidenceAfterMs?: number;
  }
): Record<string, CodexQuotaState> => {
  let changed = false;
  const next = { ...current };
  Object.entries(current).forEach(([key, state]) => {
    if (
      preserveEvidenceAfterMs > 0 &&
      (getCodexQuotaEvidenceAtMs(state) ?? 0) > preserveEvidenceAfterMs
    ) {
      return;
    }
    if (invalidatedStoreKeys.has(key)) {
      delete next[key];
      changed = true;
      return;
    }
    const stateFileName = state.authFileName?.trim() ?? '';
    if (!affectedFileNames.has(key) && !affectedFileNames.has(stateFileName)) return;
    if (preservedFiles.some((file) => getAuthFileScopedCodexQuota(file, state) === state)) return;
    delete next[key];
    changed = true;
  });
  return changed ? next : current;
};

const getBaselineCodexQuotaStoreKey = (baseline: AccountDirectReauthBaseline): string =>
  getQuotaCredentialStoreKey({
    name: baseline.target.fileName ?? '',
    type: 'codex',
    provider: baseline.target.provider ?? 'codex',
    id: baseline.target.runtimeId ?? undefined,
    authIndex: baseline.target.authIndex ?? null,
    account_id: baseline.target.accountId ?? undefined,
    accountSnapshot: baseline.target.accountSnapshot ?? undefined,
    account: baseline.target.account,
  });

const migrateConfirmedReauthCodexQuotaState = (
  current: Record<string, CodexQuotaState>,
  {
    baseline,
    confirmedFile,
    inventoryFiles,
    authenticationAtMs,
  }: {
    baseline: AccountDirectReauthBaseline;
    confirmedFile: AuthFileItem;
    inventoryFiles: readonly AuthFileItem[];
    authenticationAtMs: number;
  }
): Record<string, CodexQuotaState> => {
  const oldStoreKey = getBaselineCodexQuotaStoreKey(baseline);
  const newStoreKey = getQuotaCredentialStoreKey(confirmedFile);
  if (!oldStoreKey || oldStoreKey === newStoreKey || authenticationAtMs <= 0) return current;

  // If the old exact key is still owned by a different post-OAuth credential,
  // the state cannot be attributed safely to the confirmed credential.
  if (
    inventoryFiles.some(
      (file) =>
        getQuotaCredentialStoreKey(file) === oldStoreKey &&
        getQuotaCredentialStoreKey(file) !== newStoreKey
    )
  ) {
    return current;
  }

  const oldEntries = Object.entries(current).filter(
    ([, state]) => state.authFileKey?.trim() === oldStoreKey
  );
  if (oldEntries.length === 0) return current;

  const sourceEntry = [...oldEntries].sort(([leftKey, leftState], [rightKey, rightState]) => {
    const leftAtMs = getCodexQuotaEvidenceAtMs(leftState) ?? 0;
    const rightAtMs = getCodexQuotaEvidenceAtMs(rightState) ?? 0;
    return (
      rightAtMs - leftAtMs ||
      Number(rightKey === oldStoreKey) - Number(leftKey === oldStoreKey) ||
      rightState.windows.length - leftState.windows.length
    );
  })[0];
  if (!sourceEntry) return current;
  const [, sourceState] = sourceEntry;
  const existingNewState = current[newStoreKey];
  const mergedState = mergeConfirmedReauthCodexQuotaStates(
    sourceState,
    existingNewState?.authFileKey?.trim() === newStoreKey ? existingNewState : undefined,
    authenticationAtMs
  );
  if (!mergedState) return current;
  const migratedState: CodexQuotaState = {
    ...mergedState,
    ...buildQuotaCredentialIdentity(confirmedFile),
  };

  const next = { ...current };
  oldEntries.forEach(([key]) => {
    if (key !== newStoreKey) delete next[key];
  });
  next[newStoreKey] = migratedState;
  return next;
};

const pruneCredentialQuotaStatesForProviderMutation = <
  TState extends {
    authFileName?: string;
    authFileKey?: string;
    fetchedAtMs?: number;
    failedAtMs?: number;
  },
>(
  current: Record<string, TState>,
  targetFiles: readonly AuthFileItem[],
  getStoreKey: (file: AuthFileItem) => string,
  preserveEvidenceAfterMs = 0,
  preservedFiles: readonly AuthFileItem[] = []
): Record<string, TState> => {
  const storeKeys = new Set(targetFiles.map(getStoreKey));
  const fileNames = new Set(targetFiles.map((file) => file.name));
  let changed = false;
  const next = { ...current };
  Object.entries(current).forEach(([key, state]) => {
    const evidenceAtMs = Math.max(state.fetchedAtMs ?? 0, state.failedAtMs ?? 0);
    if (preserveEvidenceAfterMs > 0 && evidenceAtMs > preserveEvidenceAfterMs) return;
    const stateFileName = state.authFileName?.trim() ?? '';
    const stateFileKey = state.authFileKey?.trim() ?? '';
    if (
      !storeKeys.has(key) &&
      (!stateFileKey || !storeKeys.has(stateFileKey)) &&
      (!stateFileName || !fileNames.has(stateFileName))
    ) {
      return;
    }
    if (
      preservedFiles.some((file) => {
        const preservedStoreKey = getStoreKey(file);
        return key === preservedStoreKey || stateFileKey === preservedStoreKey;
      })
    ) {
      return;
    }
    delete next[key];
    changed = true;
  });
  return changed ? next : current;
};

const mergeAccountCredentialEvidenceBoundaries = (
  ...boundaries: Array<AccountCredentialEvidenceBoundary | undefined>
): AccountCredentialEvidenceBoundary => {
  const rawStatusMessages = new Set<string>();
  const rawStatusCodes = new Set<number>();
  let localAtMs = 0;
  let inspectionAtMs = 0;
  let inspectionBaselinePending = false;
  let headerAtMs = 0;
  let headerBaselinePending = false;
  let actionAtMs = 0;
  let actionBaselinePending = false;
  let authenticationActionAtMs = 0;
  let authenticationActionBaselinePending = false;
  let quotaActionAtMs = 0;
  let quotaActionBaselinePending = false;
  let cooldownAtMs = 0;
  let cooldownBaselinePending = false;
  let fallbackInspectionAtMs = 0;
  let fallbackInspectionBaselinePending = false;
  let fallbackHeaderAtMs = 0;
  let fallbackHeaderBaselinePending = false;
  let fallbackActionAtMs = 0;
  let fallbackActionBaselinePending = false;
  let fallbackCooldownAtMs = 0;
  let fallbackCooldownBaselinePending = false;
  let authenticationAtMs = 0;
  let availabilityAtMs = 0;
  let rawStatusAtMs = 0;
  boundaries.forEach((boundary) => {
    if (!boundary) return;
    localAtMs = Math.max(localAtMs, boundary.localAtMs);
    inspectionAtMs = Math.max(inspectionAtMs, boundary.inspectionAtMs);
    inspectionBaselinePending =
      inspectionBaselinePending || boundary.inspectionBaselinePending === true;
    headerAtMs = Math.max(headerAtMs, boundary.headerAtMs);
    headerBaselinePending = headerBaselinePending || boundary.headerBaselinePending === true;
    actionAtMs = Math.max(actionAtMs, boundary.actionAtMs);
    actionBaselinePending = actionBaselinePending || boundary.actionBaselinePending === true;
    authenticationActionAtMs = Math.max(
      authenticationActionAtMs,
      boundary.authenticationActionAtMs
    );
    authenticationActionBaselinePending =
      authenticationActionBaselinePending || boundary.authenticationActionBaselinePending === true;
    quotaActionAtMs = Math.max(quotaActionAtMs, boundary.quotaActionAtMs);
    quotaActionBaselinePending =
      quotaActionBaselinePending || boundary.quotaActionBaselinePending === true;
    cooldownAtMs = Math.max(cooldownAtMs, boundary.cooldownAtMs);
    cooldownBaselinePending = cooldownBaselinePending || boundary.cooldownBaselinePending === true;
    fallbackInspectionAtMs = Math.max(fallbackInspectionAtMs, boundary.fallbackInspectionAtMs);
    fallbackInspectionBaselinePending =
      fallbackInspectionBaselinePending || boundary.fallbackInspectionBaselinePending === true;
    fallbackHeaderAtMs = Math.max(fallbackHeaderAtMs, boundary.fallbackHeaderAtMs);
    fallbackHeaderBaselinePending =
      fallbackHeaderBaselinePending || boundary.fallbackHeaderBaselinePending === true;
    fallbackActionAtMs = Math.max(fallbackActionAtMs, boundary.fallbackActionAtMs);
    fallbackActionBaselinePending =
      fallbackActionBaselinePending || boundary.fallbackActionBaselinePending === true;
    fallbackCooldownAtMs = Math.max(fallbackCooldownAtMs, boundary.fallbackCooldownAtMs);
    fallbackCooldownBaselinePending =
      fallbackCooldownBaselinePending || boundary.fallbackCooldownBaselinePending === true;
    authenticationAtMs = Math.max(authenticationAtMs, boundary.authenticationAtMs ?? 0);
    availabilityAtMs = Math.max(availabilityAtMs, boundary.availabilityAtMs ?? 0);
    rawStatusAtMs = Math.max(rawStatusAtMs, boundary.rawStatusAtMs);
    (boundary.rawStatusMessages ?? []).forEach((message) => rawStatusMessages.add(message));
    (boundary.rawStatusCodes ?? []).forEach((statusCode) => rawStatusCodes.add(statusCode));
  });
  if (
    localAtMs === 0 &&
    inspectionAtMs === 0 &&
    headerAtMs === 0 &&
    actionAtMs === 0 &&
    authenticationActionAtMs === 0 &&
    quotaActionAtMs === 0 &&
    cooldownAtMs === 0 &&
    fallbackInspectionAtMs === 0 &&
    fallbackHeaderAtMs === 0 &&
    fallbackActionAtMs === 0 &&
    fallbackCooldownAtMs === 0 &&
    authenticationAtMs === 0 &&
    availabilityAtMs === 0 &&
    rawStatusAtMs === 0 &&
    rawStatusMessages.size === 0 &&
    rawStatusCodes.size === 0
  ) {
    return EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY;
  }
  return {
    localAtMs,
    inspectionAtMs,
    inspectionBaselinePending,
    headerAtMs,
    headerBaselinePending,
    actionAtMs,
    actionBaselinePending,
    authenticationActionAtMs,
    authenticationActionBaselinePending,
    quotaActionAtMs,
    quotaActionBaselinePending,
    cooldownAtMs,
    cooldownBaselinePending,
    fallbackInspectionAtMs,
    fallbackInspectionBaselinePending,
    fallbackHeaderAtMs,
    fallbackHeaderBaselinePending,
    fallbackActionAtMs,
    fallbackActionBaselinePending,
    fallbackCooldownAtMs,
    fallbackCooldownBaselinePending,
    authenticationAtMs,
    ...(availabilityAtMs > 0 ? { availabilityAtMs } : {}),
    rawStatusAtMs,
    rawStatusMessages: Array.from(rawStatusMessages),
    rawStatusCodes: Array.from(rawStatusCodes),
  };
};

const upsertAccountCredentialEvidenceBoundaries = (
  current: ReadonlyMap<string, AccountCredentialEvidenceBoundary>,
  entries: Iterable<readonly [string, AccountCredentialEvidenceBoundary]>
): Map<string, AccountCredentialEvidenceBoundary> => {
  const next = new Map(current);
  for (const [key, boundary] of entries) {
    next.set(key, mergeAccountCredentialEvidenceBoundaries(next.get(key), boundary));
  }
  return next;
};

type AccountCredentialEvidenceBaselineSource = 'inspection' | 'header' | 'action' | 'cooldown';

interface AccountCredentialEvidenceBaselineIndex {
  exactBySelectionKey: ReadonlyMap<string, number>;
  anyByFileName: ReadonlyMap<string, number>;
  fallbackByFileName: ReadonlyMap<string, number>;
  defaultAtMs: number;
}

interface AccountCredentialEvidenceTimestampItem {
  fileName: string;
  identityKey: string;
  atMs: number;
}

const updateCredentialEvidenceTimestamp = (
  target: Map<string, number>,
  key: string,
  value: number
): void => {
  const normalizedKey = key.trim();
  if (!normalizedKey || !Number.isFinite(value) || value <= 0) return;
  target.set(normalizedKey, Math.max(target.get(normalizedKey) ?? 0, value));
};

const buildAccountCredentialEvidenceBaselineIndex = (
  files: readonly AuthFileItem[],
  items: readonly AccountCredentialEvidenceTimestampItem[],
  defaultAtMs = 0
): AccountCredentialEvidenceBaselineIndex => {
  const byIdentity = new Map<string, number>();
  const anyByFileName = new Map<string, number>();
  const fallbackByFileName = new Map<string, number>();
  items.forEach((item) => {
    const fileName = item.fileName.trim();
    if (!fileName) return;
    updateCredentialEvidenceTimestamp(byIdentity, item.identityKey, item.atMs);
    updateCredentialEvidenceTimestamp(anyByFileName, fileName, item.atMs);
    if (item.identityKey === getAuthFileCodexInspectionKeyForIdentity({ fileName })) {
      updateCredentialEvidenceTimestamp(fallbackByFileName, fileName, item.atMs);
    }
  });
  const exactBySelectionKey = new Map<string, number>();
  files.forEach((file) => {
    const atMs = byIdentity.get(getAuthFileCodexInspectionKeyForFile(file)) ?? 0;
    updateCredentialEvidenceTimestamp(exactBySelectionKey, getAuthFileSelectionKey(file), atMs);
  });
  return {
    exactBySelectionKey,
    anyByFileName,
    fallbackByFileName,
    defaultAtMs: Number.isFinite(defaultAtMs) && defaultAtMs > 0 ? Math.trunc(defaultAtMs) : 0,
  };
};

const resolveAccountCredentialEvidenceBaseline = (
  key: string,
  index: AccountCredentialEvidenceBaselineIndex
): { atMs: number; fallbackAtMs: number } => {
  if (key.startsWith(CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX)) {
    const fileName = key.slice(CREDENTIAL_EVIDENCE_SOURCE_FILE_BOUNDARY_PREFIX.length);
    return {
      atMs: Math.max(index.defaultAtMs, index.anyByFileName.get(fileName) ?? 0),
      fallbackAtMs: Math.max(index.defaultAtMs, index.fallbackByFileName.get(fileName) ?? 0),
    };
  }
  if (key.startsWith(CREDENTIAL_EVIDENCE_PROVIDER_BOUNDARY_PREFIX)) {
    return { atMs: index.defaultAtMs, fallbackAtMs: index.defaultAtMs };
  }
  if (key.startsWith(CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX)) {
    const fileName = key.slice(CREDENTIAL_EVIDENCE_UNIQUE_FILE_NAME_BOUNDARY_PREFIX.length);
    return {
      atMs: index.defaultAtMs,
      fallbackAtMs: Math.max(index.defaultAtMs, index.fallbackByFileName.get(fileName) ?? 0),
    };
  }
  const fileName = getAuthFileNameFromSelectionKey(key).trim();
  return {
    atMs: Math.max(index.defaultAtMs, index.exactBySelectionKey.get(key) ?? 0),
    fallbackAtMs: Math.max(index.defaultAtMs, index.fallbackByFileName.get(fileName) ?? 0),
  };
};

const ACCOUNT_CREDENTIAL_EVIDENCE_BASELINE_FIELDS = {
  inspection: {
    atMs: 'inspectionAtMs',
    pending: 'inspectionBaselinePending',
    fallbackAtMs: 'fallbackInspectionAtMs',
    fallbackPending: 'fallbackInspectionBaselinePending',
  },
  header: {
    atMs: 'headerAtMs',
    pending: 'headerBaselinePending',
    fallbackAtMs: 'fallbackHeaderAtMs',
    fallbackPending: 'fallbackHeaderBaselinePending',
  },
  action: {
    atMs: 'actionAtMs',
    pending: 'actionBaselinePending',
    fallbackAtMs: 'fallbackActionAtMs',
    fallbackPending: 'fallbackActionBaselinePending',
  },
  cooldown: {
    atMs: 'cooldownAtMs',
    pending: 'cooldownBaselinePending',
    fallbackAtMs: 'fallbackCooldownAtMs',
    fallbackPending: 'fallbackCooldownBaselinePending',
  },
} as const;

const capturePendingAccountCredentialEvidenceBaseline = (
  current: Map<string, AccountCredentialEvidenceBoundary>,
  source: AccountCredentialEvidenceBaselineSource,
  index: AccountCredentialEvidenceBaselineIndex
): Map<string, AccountCredentialEvidenceBoundary> => {
  const fields = ACCOUNT_CREDENTIAL_EVIDENCE_BASELINE_FIELDS[source];
  let next: Map<string, AccountCredentialEvidenceBoundary> | null = null;
  current.forEach((boundary, key) => {
    if (boundary[fields.pending] !== true && boundary[fields.fallbackPending] !== true) return;

    const baseline = resolveAccountCredentialEvidenceBaseline(key, index);
    const updated = { ...boundary };
    if (boundary[fields.pending] === true) {
      updated[fields.atMs] = Math.max(updated[fields.atMs], baseline.atMs);
      updated[fields.pending] = false;
    }
    if (boundary[fields.fallbackPending] === true) {
      updated[fields.fallbackAtMs] = Math.max(updated[fields.fallbackAtMs], baseline.fallbackAtMs);
      updated[fields.fallbackPending] = false;
    }
    if (!next) next = new Map(current);
    next.set(key, updated);
  });
  return next ?? current;
};

const readAccountRawStatusMessage = (file: AuthFileItem): string => {
  const value = file.statusMessage ?? file['status_message'];
  return typeof value === 'string' ? value.trim() : '';
};

const buildProviderCredentialMutationBoundary = (
  createdAtMs: number
): AccountCredentialEvidenceBoundary => ({
  ...EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
  localAtMs: createdAtMs,
  inspectionAtMs: createdAtMs,
  headerAtMs: createdAtMs,
  actionAtMs: createdAtMs,
  authenticationActionAtMs: createdAtMs,
  quotaActionAtMs: createdAtMs,
  cooldownAtMs: createdAtMs,
  fallbackInspectionAtMs: createdAtMs,
  fallbackHeaderAtMs: createdAtMs,
  fallbackActionAtMs: createdAtMs,
  fallbackCooldownAtMs: createdAtMs,
});

const buildCredentialMutationRawStatusBoundary = (
  file: AuthFileItem,
  createdAtMs: number
): AccountCredentialEvidenceBoundary | null => {
  const updatedAtMs = readAuthFileUpdatedAtMs(file);
  const rawStatusMessage = readAccountRawStatusMessage(file);
  const rawStatusCodes = getAuthFileCredentialStatusCodes(file);
  if (
    updatedAtMs === null ||
    updatedAtMs > createdAtMs ||
    (!rawStatusMessage && rawStatusCodes.length === 0)
  ) {
    return null;
  }
  return {
    ...EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
    localAtMs: createdAtMs,
    rawStatusAtMs: createdAtMs,
    rawStatusMessages: rawStatusMessage ? [rawStatusMessage] : [],
    rawStatusCodes,
  };
};

const getCredentialEvidenceBoundaryForFile = (
  file: AuthFileItem,
  boundaries: ReadonlyMap<string, AccountCredentialEvidenceBoundary>,
  fileNameCounts: ReadonlyMap<string, number>
): AccountCredentialEvidenceBoundary =>
  mergeAccountCredentialEvidenceBoundaries(
    boundaries.get(getAuthFileSelectionKey(file)),
    boundaries.get(getCredentialEvidenceProviderBoundaryKey(normalizeAccountProvider(file))),
    boundaries.get(getCredentialEvidenceSourceFileBoundaryKey(file.name)),
    fileNameCounts.get(file.name) === 1
      ? boundaries.get(getCredentialEvidenceUniqueFileNameBoundaryKey(file.name))
      : undefined
  );

const readAccountsSearchFromHash = (hash: string): string => {
  const queryIndex = hash.indexOf('?');
  return queryIndex >= 0 ? hash.slice(queryIndex) : '';
};

const isConfigurationDetailTab = (tab: AccountDetailActiveTab): boolean =>
  tab === 'config' || tab === 'models';

const getHealthStatusClass = (status: AccountListHealthStatusKey) => {
  switch (status) {
    case 'available':
      return styles.badgeGood;
    case 'five_hour_cooldown':
    case 'weekly_cooldown':
    case 'monthly_cooldown':
    case 'limited':
    case 'partial':
      return styles.badgeWarn;
    case 'five_hour_exhausted':
    case 'weekly_exhausted':
    case 'monthly_exhausted':
    case 'exception':
    case 'reauth':
      return styles.badgeBad;
    case 'disabled':
      return styles.badgeMuted;
    default:
      return styles.badgeNeutral;
  }
};

const getHealthStatusTone = (status: AccountListHealthStatusKey): DrawerStatusTone => {
  switch (status) {
    case 'available':
      return 'success';
    case 'five_hour_cooldown':
    case 'weekly_cooldown':
    case 'monthly_cooldown':
    case 'limited':
    case 'partial':
      return 'warning';
    case 'five_hour_exhausted':
    case 'weekly_exhausted':
    case 'monthly_exhausted':
    case 'exception':
    case 'reauth':
      return 'danger';
    default:
      return 'neutral';
  }
};

const getWindowRemainingBarClass = (remainingPercent: number | null) => {
  if (remainingPercent === null) return styles.quotaBarNeutral;
  if (remainingPercent <= 0) return styles.quotaBarBad;
  if (remainingPercent < 20) return styles.quotaBarWarn;
  return styles.quotaBarGood;
};

const getFallbackWindowBarClass = (
  lifecycleBarOverride: AccountQuotaLifecycleBarOverride,
  remainingPercent: number | null
) => {
  if (lifecycleBarOverride === 'bad') return styles.quotaBarBad;
  if (lifecycleBarOverride === 'neutral') return styles.quotaBarNeutral;
  return getWindowRemainingBarClass(remainingPercent);
};

const CODEX_RESET_LOCK_KEEPALIVE_INTERVAL_MS = 20_000;

const mapReconcileStatusToPendingIntentStatus = (
  status: CodexResetUnknownReconciliationStatus
): CodexResetPendingIntentStatus => {
  switch (status) {
    case 'still_available_unverified':
      return 'still_available_unverified';
    case 'target_redeeming':
      return 'target_redeeming';
    default:
      return 'outcome_unknown';
  }
};

const resolveObservedCreditStatusForPendingIntent = (
  reconciliation: CodexResetUnknownReconciliationResult,
  liveResult: Pick<CodexResetCreditsData, 'error' | 'isRealtime' | 'creditsObserved'> | null
): CodexResetObservedCreditStatus => {
  if (reconciliation.status === 'still_available_unverified') return 'available';
  if (reconciliation.status === 'target_redeeming') return 'redeeming';
  if (reconciliation.status === 'target_redeemed') return 'redeemed';
  if (reconciliation.status === 'target_no_longer_available') return 'missing';
  const obsStatus = reconciliation.targetObservation?.status?.trim().toLowerCase();
  if (obsStatus === 'available') return 'available';
  if (obsStatus === 'redeeming') return 'redeeming';
  if (obsStatus === 'redeemed') return 'redeemed';
  if (
    !reconciliation.targetObservation &&
    liveResult &&
    !liveResult.error &&
    liveResult.isRealtime === true &&
    liveResult.creditsObserved
  ) {
    return 'missing';
  }
  return 'unknown';
};

const applyPendingIntentReconciliationToStorage = (params: {
  lockKey: string;
  pendingIntentTransactionId: string;
  reconciliation: CodexResetUnknownReconciliationResult;
  liveResult: Pick<CodexResetCreditsData, 'error' | 'isRealtime' | 'creditsObserved'> | null;
  nowMs: number;
}): void => {
  const { lockKey, pendingIntentTransactionId, reconciliation, liveResult, nowMs } = params;
  if (reconciliation.isTerminal) {
    clearCodexResetPendingIntent(lockKey, pendingIntentTransactionId);
    return;
  }
  const obsExpiresAtMs = reconciliation.targetObservation?.expiresAt
    ? parseCodexResetCreditTimestampMs(reconciliation.targetObservation.expiresAt)
    : null;
  updateCodexResetPendingIntent(lockKey, pendingIntentTransactionId, {
    status: mapReconcileStatusToPendingIntentStatus(reconciliation.status),
    lastCheckedAtMs: nowMs,
    lastObservedCreditStatus: resolveObservedCreditStatusForPendingIntent(
      reconciliation,
      liveResult
    ),
    ...(obsExpiresAtMs !== null ? { expiresAtMs: obsExpiresAtMs } : {}),
    updatedAtMs: nowMs,
  });
};

interface ActiveCodexResetTransaction {
  transactionId: string;
  pendingIntentTransactionId: string;
  row: AccountRow;
  storeKey: string;
  requestKey: string;
  lockKey: string;
  displayName: string;
  expectedAccountId: string | null;
  authIndex: string;
  connectionFingerprint: string;
  requestScope: ApiClientRequestScope;
  cacheGeneration: number;
  verificationQuotaGeneration: number;
  lockHandle: CodexResetCreditLockHandle;
  phase: Exclude<CodexResetConsumeStatePhase, 'idle' | 'verifying'>;
  availableCount: number | null;
  candidates: CodexConsumableResetCredit[];
  selectedCreditId: string | null;
  targetExpiresAtMs: number | null;
  selectionMode: CodexResetCreditSelectionMode;
  redeemRequestId: string | null;
  isListTruncated: boolean;
  refreshing: boolean;
  notice: CodexResetCreditModalNotice | null;
  unknownOutcomeStatus: CodexResetUnknownOutcomeStatus | null;
  unknownOutcomeTargetCreditId: string | null;
  unknownOutcomeRedeemRequestId: string | null;
  unknownOutcomeReason: string | null;
}

export function AccountsPage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const isRouteActive = useIsRouteActive();
  const showNotification = useNotificationStore((state) => state.showNotification);
  const showConfirmation = useNotificationStore((state) => state.showConfirmation);
  const hideConfirmation = useNotificationStore((state) => state.hideConfirmation);
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const serverVersion = useAuthStore((state) => state.serverVersion);
  const supportsPlugin = useAuthStore((state) => state.supportsPlugin);
  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const pluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const catalogPlugins = usePluginCatalogStore((state) => state.plugins);
  const catalogManifests = usePluginCatalogStore((state) => state.manifestsByPluginId);
  const catalogStatus = usePluginCatalogStore((state) => state.status);
  const catalogLoading = usePluginCatalogStore((state) => state.loading);
  const catalogLoaded = usePluginCatalogStore((state) => state.loaded);
  const catalogError = usePluginCatalogStore((state) => state.error);
  const catalogManifestsSettled = usePluginCatalogStore((state) => state.manifestsSettled);
  const ensurePluginCatalogLoaded = usePluginCatalogStore((state) => state.ensureLoaded);
  const pluginCatalog = useMemo<PluginCatalogSelectorState>(
    () => ({
      pluginsEnabled,
      plugins: catalogPlugins,
      manifestsByPluginId: catalogManifests,
    }),
    [catalogManifests, catalogPlugins, pluginsEnabled]
  );
  const computePluginCatalogPending = useCallback(
    (
      connStatus: string,
      pluginSupported: boolean,
      state: {
        status: string;
        loading: boolean;
        loaded: boolean;
        error: string | null;
        manifestsSettled: boolean;
      }
    ): boolean => {
      if (connStatus === 'connecting') return true;
      if (connStatus !== 'connected' || !pluginSupported) return false;
      if (
        state.status === 'error' ||
        state.status === 'revoked' ||
        (!state.loading && Boolean(state.error))
      ) {
        return false;
      }
      return (
        state.status === 'loading' ||
        (state.status === 'idle' && !state.loaded && !state.error) ||
        (state.loaded && !state.manifestsSettled)
      );
    },
    []
  );
  const pluginCatalogPending = computePluginCatalogPending(
    connectionStatus,
    supportsPlugin === true,
    {
      status: catalogStatus,
      loading: catalogLoading,
      loaded: catalogLoaded,
      error: catalogError,
      manifestsSettled: catalogManifestsSettled,
    }
  );
  const activeLocale = i18n.resolvedLanguage || i18n.language || 'en';
  const apiBaseRef = useRef(apiBase);
  apiBaseRef.current = apiBase;
  const connectionStatusRef = useRef(connectionStatus);
  connectionStatusRef.current = connectionStatus;
  const supportsPluginRef = useRef(supportsPlugin);
  supportsPluginRef.current = supportsPlugin;
  const activeLocaleRef = useRef(activeLocale);
  activeLocaleRef.current = activeLocale;
  const locationRef = useRef(location);
  locationRef.current = location;
  const resolveProviderBrand = useCallback(
    (provider: string) =>
      isReservedBuiltInProvider(provider)
        ? null
        : resolvePluginProviderBrand(pluginCatalog, provider, resolvedTheme, activeLocale, apiBase),
    [activeLocale, apiBase, pluginCatalog, resolvedTheme]
  );
  const featureAvailability = usePanelFeatureAvailability();
  const [initialWorkspaceUiState] = useState<AccountsWorkspaceUiState>(() =>
    readAccountsWorkspaceUiState()
  );
  const [initialWorkspaceUrlState] = useState<AccountsWorkspaceUrlState>(() =>
    readAccountsWorkspaceUrlState(location.search, initialWorkspaceUiState)
  );
  const modelsLoadKeyRef = useRef('');
  const modelRulesLoadKeyRef = useRef('');
  const settledModelProjectionRef = useRef<{
    scopeKey: string;
    projection: AccountModelRuleProjection;
    count: number | undefined;
  } | null>(null);
  const connectionFingerprint = useMemo(
    () => createCodexInspectionConnectionFingerprint(apiBase, managementKey) ?? '',
    [apiBase, managementKey]
  );
  const connectionFingerprintRef = useRef(connectionFingerprint);
  connectionFingerprintRef.current = connectionFingerprint;
  const authFilesRequestScope = useMemo(
    () => ({ apiBase, managementKey }),
    [apiBase, managementKey]
  );
  const managerStorageAvailable =
    !featureAvailability.checking &&
    Boolean(featureAvailability.managerServiceBase) &&
    Boolean(managementKey);
  const managerConnectionFingerprint = useMemo(
    () =>
      createCodexInspectionConnectionFingerprint(
        featureAvailability.managerServiceBase ?? '',
        managementKey
      ),
    [featureAvailability.managerServiceBase, managementKey]
  );
  const requestHistoryAvailable =
    managerStorageAvailable && featureAvailability.requestMonitoringAvailable;
  const credentialMutationHandlerRef = useRef<(mutation: AuthFilesCredentialMutation) => void>(
    () => undefined
  );
  const handleCredentialMutation = useCallback((mutation: AuthFilesCredentialMutation) => {
    credentialMutationHandlerRef.current(mutation);
  }, []);

  const {
    files,
    selectedFiles,
    selectionCount,
    loading,
    initialLoading,
    hasLoaded,
    error,
    uploading,
    authJsonPasteSaving,
    deleting,
    credentialRefreshing = {},
    batchFieldsUpdating,
    fileInputRef,
    loadFiles,
    handleUploadClick,
    handleFileChange,
    savePastedAuthJson,
    handleDelete,
    handleDownload,
    handleCredentialRefresh,
    toggleSelect,
    selectAllVisible,
    invertVisibleSelection,
    deselectAll,
    batchDownload,
    batchSetStatus,
    batchPatchFields,
    batchDelete,
    reconcileAuthFileSource,
  } = useAuthFilesData({
    connectionFingerprint,
    requestScope: authFilesRequestScope,
    onCredentialMutation: handleCredentialMutation,
  });

  const [oauthViewMode, setOauthViewMode] = useState<AccountsOauthViewMode>(
    () => initialWorkspaceUiState.oauthViewMode
  );
  const oauthState = useAuthFilesOauth({
    viewMode: oauthViewMode,
    files,
    connectionKey: connectionFingerprint,
    requestScope: authFilesRequestScope,
  });
  const {
    modelsLoading,
    modelsRefreshing,
    modelsLoaded,
    modelsList,
    modelDefinitions,
    modelDefinitionsLoading,
    modelDefinitionsError,
    modelsFileName,
    modelsFileType,
    modelsTargetKey,
    modelsError,
    showModels,
    refreshModels,
    invalidateModels,
  } = useAuthFilesModels({
    connectionKey: connectionFingerprint,
    requestScope: authFilesRequestScope,
  });
  const antigravityQuota = useQuotaStore((state) => state.antigravityQuota);
  const claudeQuota = useQuotaStore((state) => state.claudeQuota);
  const codexQuota = useQuotaStore((state) => state.codexQuota);
  const kimiQuota = useQuotaStore((state) => state.kimiQuota);
  const xaiQuota = useQuotaStore((state) => state.xaiQuota);
  const genericQuota = useQuotaStore((state) => state.genericQuota);
  const baseQuotaStores = useMemo(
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
  const [activeView, setActiveView] = useState<AccountsView>(
    () => initialWorkspaceUrlState.view
  );
  const [documentVisible, setDocumentVisible] = useState(
    () => typeof document === 'undefined' || document.visibilityState !== 'hidden'
  );
  const previousDocumentVisibleRef = useRef(documentVisible);
  const previousRouteActiveRef = useRef(isRouteActive);
  const lastPassiveRefreshAtRef = useRef<number | null>(null);
  const [healthMode, setHealthMode] = useState<CredentialHealthInspectionMode>(
    () => initialWorkspaceUrlState.healthMode
  );
  const headerSnapshotRequestGenerationRef = useRef(0);
  const {
    snapshot: inspectionSnapshot,
    results: inspectionResults,
    loading: inspectionLoading,
    refresh: loadInspectionSummary,
    applySnapshot: applyInspectionSnapshot,
    invalidatePendingRefresh: invalidateInspectionSummaryRequest,
  } = useCredentialInspectionSnapshot({
    connectionFingerprint,
    checking: featureAvailability.checking,
    serverAvailable: featureAvailability.serverCodexInspectionAvailable,
    managerServiceBase: featureAvailability.managerServiceBase ?? '',
    managementKey,
  });
  const inspectionSnapshotRef = useRef(inspectionSnapshot);
  inspectionSnapshotRef.current = inspectionSnapshot;
  const inspectionResultsRef = useRef(inspectionResults);
  inspectionResultsRef.current = inspectionResults;
  const [quotaRefreshing, setQuotaRefreshing] = useState(false);
  const [manualQuotaRefreshingKeys, setManualQuotaRefreshingKeys] = useState<ReadonlySet<string>>(
    () => new Set()
  );
  const [historyRefreshing, setHistoryRefreshing] = useState(false);
  const [accountHistoryRefreshRevision, setAccountHistoryRefreshRevision] = useState(0);
  const [accountHistoryAutoRefreshRevision, setAccountHistoryAutoRefreshRevision] = useState(0);
  const [accountHistoryManualRefreshRevision, setAccountHistoryManualRefreshRevision] = useState(0);
  const [accountQuotaRefreshRevision, setAccountQuotaRefreshRevision] = useState(0);
  const [listWindowUsageRefreshRevision, setListWindowUsageRefreshRevision] = useState(0);
  const [suppressedInspectionResultKeys, setSuppressedInspectionResultKeys] = useState<Set<string>>(
    () => readCompletedAccountReauthResultKeys(connectionFingerprint)
  );
  const [statusUpdating, setStatusUpdating] = useState(false);
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(
    () => initialWorkspaceUrlState.account
  );
  const [isSelectionMode, setIsSelectionMode] = useState(false);
  const [detailTab, setDetailTab] = useState<AccountDetailActiveTab>(
    () => initialWorkspaceUrlState.detailTab
  );
  const [quotaDetailSnapshotDowngradeRevision, setQuotaDetailSnapshotDowngradeRevision] =
    useState(0);
  const [providerFilter, setProviderFilter] = useState(
    () => initialWorkspaceUrlState.providerFilter
  );
  const [statusFilter, setStatusFilter] = useState<AccountStatusFilter>(
    () => initialWorkspaceUrlState.statusFilter
  );
  const [planFilter, setPlanFilter] = useState(() => initialWorkspaceUrlState.planFilter);
  const [quotaBandFilter, setQuotaBandFilter] = useState<AccountQuotaBand>(
    () => initialWorkspaceUrlState.quotaBandFilter
  );
  const [operationalFilter, setOperationalFilter] = useState<AccountOperationalFilter>(
    () => initialWorkspaceUrlState.operationalFilter
  );
  const effectiveOperationalFilter =
    !managerStorageAvailable &&
    (operationalFilter === 'cooldown' || operationalFilter === 'automation')
      ? 'all'
      : operationalFilter;
  const [search, setSearch] = useState(() => initialWorkspaceUrlState.search);
  const [accountSort, setAccountSort] = useState<AccountRowSort>(
    () => initialWorkspaceUrlState.accountSort
  );
  const [isMobileFiltersOpen, setIsMobileFiltersOpen] = useState(false);
  const [batchPriorityOpen, setBatchPriorityOpen] = useState(false);
  const [batchPriorityValue, setBatchPriorityValue] = useState('');
  const [editingPriorityState, setEditingPriorityState] = useState<{
    rowKey: string;
    value: string;
  } | null>(null);
  const [inlinePrioritySaving, setInlinePrioritySaving] = useState(false);
  const inlinePriorityCancelledRef = useRef(false);
  const inlinePrioritySavingRef = useRef(false);
  const inlinePriorityInputRef = useRef<HTMLInputElement | null>(null);
  const [editingNoteState, setEditingNoteState] = useState<{
    rowKey: string;
    value: string;
  } | null>(null);
  const [inlineNoteSaving, setInlineNoteSaving] = useState(false);
  const inlineNoteCancelledRef = useRef(false);
  const inlineNoteSavingRef = useRef(false);
  const inlineNoteInputRef = useRef<HTMLInputElement | null>(null);

  // Focus/select only when editing starts or changes rows, not when the draft value changes.
  const editingPriorityRowKey = editingPriorityState?.rowKey ?? null;
  const editingNoteRowKey = editingNoteState?.rowKey ?? null;

  useEffect(() => {
    if (!editingPriorityRowKey) return;
    const input = inlinePriorityInputRef.current;
    input?.focus();
    input?.select();
  }, [editingPriorityRowKey]);

  useEffect(() => {
    if (!editingNoteRowKey) return;
    const input = inlineNoteInputRef.current;
    input?.focus();
    input?.select();
  }, [editingNoteRowKey]);

  const [storedPageSize, setStoredPageSize] = useState(
    () => initialWorkspaceUrlState.pageSize
  );
  const [comparisonOpen, setComparisonOpen] = useState(false);
  const [usageRows, setUsageRows] = useState<UsageValueRow[]>([]);
  const accountHistorySwrScopeKey = buildSwrScopeKey([
    apiBase,
    featureAvailability.managerServiceBase,
    managementKey,
    connectionFingerprint,
  ]);
  const accountHistorySwrQueryKey = useMemo(
    () => [ACCOUNT_HISTORY_SWR_PREFIX, featureAvailability.managerServiceBase ?? ''] as const,
    [featureAvailability.managerServiceBase]
  );
  const canUseAccountHistorySwrCache = Boolean(
    featureAvailability.requestMonitoringAvailable &&
      featureAvailability.managerServiceBase &&
      managementKey &&
      connectionFingerprint
  );
  const accountHistorySwrScopeKeyRef = useRef(
    canUseAccountHistorySwrCache ? accountHistorySwrScopeKey : ''
  );
  const [accountHistoryByRowKey, setAccountHistoryByRowKey] = useState<
    Map<string, ScopedAccountHistory>
  >(() => {
    if (!canUseAccountHistorySwrCache) return new Map();
    const snapshot = readSwrSnapshot<AccountHistorySwrEntries>(
      accountHistorySwrScopeKey,
      accountHistorySwrQueryKey
    );
    return snapshot?.data?.length ? new Map(snapshot.data) : new Map();
  });
  const accountHistoryByRowKeyRef = useRef(accountHistoryByRowKey);
  const [accountHistoryLoading, setAccountHistoryLoading] = useState(false);
  const [accountHistoryErrorsByRowKey, setAccountHistoryErrorsByRowKey] = useState<
    Map<string, string>
  >(() => new Map());
  const [accountWindowUsageByKey, setAccountWindowUsageByKey] = useState<
    Map<string, MonitoringAccountWindowUsageItem>
  >(() => new Map());
  const [listWindowUsageState, setListWindowUsageState] = useState<{
    identityByRowKey: Map<string, string>;
    asOfMsByRowKey: Map<string, number>;
    usageByRowKey: Map<string, Map<string, MonitoringAccountWindowUsageItem>>;
  } | null>(null);
  const [accountWindowUsageQueryContext, setAccountWindowUsageQueryContext] = useState<{
    rowKey: string;
    identitySignature: string;
    asOfMs: number;
  } | null>(null);
  const [accountWindowUsageError, setAccountWindowUsageError] = useState('');
  const [quotaSnapshotWindowsByRowKey, setQuotaSnapshotWindowsByRowKey] = useState<
    Map<string, AccountQuotaSnapshotWindow[]>
  >(() => new Map());
  const [quotaSnapshotDegradedRowKeys, setQuotaSnapshotDegradedRowKeys] = useState<
    ReadonlySet<string>
  >(() => new Set());
  const [resettingQuotaKeys, setResettingQuotaKeys] = useState<ReadonlySet<string>>(
    () => new Set()
  );
  const [clearingCodexCooldownKeys, setClearingCodexCooldownKeys] = useState<ReadonlySet<string>>(
    () => new Set()
  );
  const [clearingClaudeCooldownKeys, setClearingClaudeCooldownKeys] = useState<ReadonlySet<string>>(
    () => new Set()
  );
  const [clearingProxyCooldownKeys, setClearingProxyCooldownKeys] = useState<ReadonlySet<string>>(
    () => new Set()
  );
  const [cooldownLockTick, setCooldownLockTick] = useState(0);
  const [accountActionCandidates, setAccountActionCandidates] = useState<AccountActionCandidate[]>(
    []
  );
  const [accountActionCandidatesLoading, setAccountActionCandidatesLoading] = useState(false);
  const [accountActionCandidatesError, setAccountActionCandidatesError] = useState('');
  const [oauthPreviewModel, setOauthPreviewModel] = useState('');
  const [oauthPreviewProvider, setOauthPreviewProvider] = useState('');
  const [oauthDirectExpanded, setOauthDirectExpanded] = useState(false);
  const [oauthExcludedEditorProvider, setOauthExcludedEditorProvider] = useState<string | null>(
    () =>
      initialWorkspaceUrlState.editor === 'excluded'
        ? initialWorkspaceUrlState.editorProvider
        : null
  );
  const [oauthModelAliasEditorProvider, setOauthModelAliasEditorProvider] = useState<string | null>(
    () =>
      initialWorkspaceUrlState.editor === 'alias'
        ? initialWorkspaceUrlState.editorProvider
        : null
  );
  const oauthEditorConnectionFingerprintRef = useRef(connectionFingerprint);
  const [authJsonPasteOpen, setAuthJsonPasteOpen] = useState(false);
  const [codexReauthTarget, setCodexReauthTarget] = useState<CodexReauthTarget | null>(null);
  const codexReauthBaselineRef = useRef<AccountDirectReauthBaseline | null>(null);
  const inspectionCodexReauthBaselineRef = useRef<{
    scopeKey: string;
    target: CodexReauthTarget;
    baseline: AccountDirectReauthBaseline;
  } | null>(null);
  const [detailEventsRowKey, setDetailEventsRowKey] = useState<string | null>(null);
  const [detailEvents, setDetailEvents] = useState<MonitoringAnalyticsEventRow[]>([]);
  const [detailEventsSummary, setDetailEventsSummary] = useState<MonitoringAnalyticsSummary | null>(
    null
  );
  const [detailEventsRecentFailure, setDetailEventsRecentFailure] =
    useState<MonitoringAnalyticsRecentFailure | null>(null);
  const [detailEventsTotalCount, setDetailEventsTotalCount] = useState(0);
  const [detailEventsHasMore, setDetailEventsHasMore] = useState(false);
  const [detailEventsNextBeforeMs, setDetailEventsNextBeforeMs] = useState<number | null>(null);
  const [detailEventsNextBeforeId, setDetailEventsNextBeforeId] = useState<number | null>(null);
  const [detailEventsLoading, setDetailEventsLoading] = useState(false);
  const [detailEventsRefreshing, setDetailEventsRefreshing] = useState(false);
  const [detailEventsAppending, setDetailEventsAppending] = useState(false);
  const [detailEventsError, setDetailEventsError] = useState('');
  const [quotaCooldowns, setQuotaCooldowns] = useState<Map<string, QuotaCooldownInfo>>(
    () => new Map()
  );
  const credentialEvidenceScopeKey = useMemo(
    () =>
      createCredentialInspectionSnapshotScopeKey(
        connectionFingerprint,
        featureAvailability.managerServiceBase ?? '',
        managementKey
      ),
    [connectionFingerprint, featureAvailability.managerServiceBase, managementKey]
  );
  const activeCredentialEvidenceScopeKeyRef = useRef(credentialEvidenceScopeKey);
  const passiveAccountsRefreshIdRef = useRef(0);
  if (activeCredentialEvidenceScopeKeyRef.current !== credentialEvidenceScopeKey) {
    passiveAccountsRefreshIdRef.current += 1;
  }
  activeCredentialEvidenceScopeKeyRef.current = credentialEvidenceScopeKey;
  const [credentialEvidenceBoundarySessionState, setCredentialEvidenceBoundarySessionState] =
    useState<AccountCredentialEvidenceBoundarySessionState>(() => ({
      scopeKey: credentialEvidenceScopeKey,
      ...loadAccountCredentialEvidenceBoundaryState(credentialEvidenceScopeKey),
    }));
  const credentialEvidenceBoundaries = useMemo(
    () =>
      credentialEvidenceBoundarySessionState.scopeKey === credentialEvidenceScopeKey
        ? credentialEvidenceBoundarySessionState.evidence
        : new Map<string, AccountCredentialEvidenceBoundary>(),
    [credentialEvidenceBoundarySessionState, credentialEvidenceScopeKey]
  );
  const credentialStatusBoundaries = useMemo(
    () =>
      credentialEvidenceBoundarySessionState.scopeKey === credentialEvidenceScopeKey
        ? credentialEvidenceBoundarySessionState.status
        : new Map<string, AccountCredentialEvidenceBoundary>(),
    [credentialEvidenceBoundarySessionState, credentialEvidenceScopeKey]
  );
  const setCredentialEvidenceBoundaries = useCallback(
    (update: SetStateAction<Map<string, AccountCredentialEvidenceBoundary>>) => {
      setCredentialEvidenceBoundarySessionState((current) => {
        const active =
          current.scopeKey === credentialEvidenceScopeKey
            ? current
            : {
                scopeKey: credentialEvidenceScopeKey,
                ...loadAccountCredentialEvidenceBoundaryState(credentialEvidenceScopeKey),
              };
        const evidence = typeof update === 'function' ? update(active.evidence) : update;
        return evidence === active.evidence && active === current
          ? current
          : { ...active, evidence };
      });
    },
    [credentialEvidenceScopeKey]
  );
  const setCredentialStatusBoundaries = useCallback(
    (update: SetStateAction<Map<string, AccountCredentialEvidenceBoundary>>) => {
      setCredentialEvidenceBoundarySessionState((current) => {
        const active =
          current.scopeKey === credentialEvidenceScopeKey
            ? current
            : {
                scopeKey: credentialEvidenceScopeKey,
                ...loadAccountCredentialEvidenceBoundaryState(credentialEvidenceScopeKey),
              };
        const status = typeof update === 'function' ? update(active.status) : update;
        return status === active.status && active === current ? current : { ...active, status };
      });
    },
    [credentialEvidenceScopeKey]
  );
  const headerSnapshotLoadKey = useMemo(() => {
    return JSON.stringify({
      connectionFingerprint,
      managerConnectionFingerprint,
      requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
    });
  }, [
    connectionFingerprint,
    featureAvailability.requestMonitoringAvailable,
    managerConnectionFingerprint,
  ]);
  const headerSnapshots = useUsageHeaderSnapshotStore((state) => state.items);
  const headerSnapshotGeneratedAtMs = useUsageHeaderSnapshotStore((state) => state.generatedAtMs);
  const headerSnapshotsLoadedAtMs = useUsageHeaderSnapshotStore((state) => state.loadedAtMs);
  const [headerSnapshotLoadedKey, setHeaderSnapshotLoadedKey] = useState('');
  const headerSnapshotLoadKeyRef = useRef(headerSnapshotLoadKey);
  headerSnapshotLoadKeyRef.current = headerSnapshotLoadKey;
  const [accountDisplayMode, setAccountDisplayMode] = useState<QuotaAccountDisplayMode>(
    () => initialWorkspaceUrlState.accountDisplayMode
  );
  const [storedLayoutMode, setStoredLayoutMode] = useState<AccountsLayoutMode>(
    () => initialWorkspaceUrlState.layoutMode
  );
  const isCompactScreen = useMediaQuery('(max-width: 1024px)');
  const {
    mode: layoutMode,
    effectiveMode: effectiveLayoutMode,
    setMode: setLayoutMode,
    switcherHidden: viewSwitcherHidden,
  } = usePersistedViewMode<AccountsLayoutMode>({
    defaultMode: 'table',
    validModes: ['table', 'grid'],
    compactFallbackMode: 'grid',
    isCompact: isCompactScreen,
    value: storedLayoutMode,
    onChange: setStoredLayoutMode,
  });
  const [copiedIdentityKey, setCopiedIdentityKey] = useState<string | null>(null);
  const pinnedKeys = usePinnedAccountsStore((state) => state.pinnedKeys);
  const togglePinnedAccount = usePinnedAccountsStore((state) => state.togglePinned);
  const detailEventsRequestIdRef = useRef(0);
  const detailEventsAutoLoadKeyRef = useRef<string | null>(null);
  const quotaCooldownRequestIdRef = useRef(0);
  const accountHistoryAutoAbortRef = useRef<AbortController | null>(null);
  const accountHistoryTargetAbortRef = useRef<AbortController | null>(null);
  const accountHistoryRequestVersionsRef = useRef<Map<string, symbol>>(new Map());
  const accountHistoryPendingRequestsRef = useRef<Set<symbol>>(new Set());
  const accountHistoryAutoLoadKeyRef = useRef<string | null>(null);
  const accountHistoryAutoRequestContextKeyRef = useRef<string | null>(null);
  const accountWindowUsageReqIdRef = useRef(0);
  const accountWindowUsageAbortRef = useRef<AbortController | null>(null);
  const accountWindowUsageLoadRef = useRef<{
    scope: string;
    header: string;
    poll: number;
    pendingRefresh: boolean;
  } | null>(null);
  const [windowUsageCatchUpRevision, setWindowUsageCatchUpRevision] = useState(0);
  const isQuotaDetailDrawerOpenRef = useRef(false);
  const selectedDetailRowKeyRef = useRef<string | null>(null);
  isQuotaDetailDrawerOpenRef.current = detailTab === 'quota' && Boolean(selectedRowKey);
  selectedDetailRowKeyRef.current = selectedRowKey;
  const listWindowUsageReqIdRef = useRef(0);
  const listWindowUsageAbortRef = useRef<AbortController | null>(null);
  const listWindowUsageAutoLoadKeyRef = useRef<string | null>(null);
  const listCodexSnapshotReadyKeyRef = useRef<string | null>(null);
  const listCodexSnapshotReqIdRef = useRef(0);
  const listCodexSnapshotAbortRef = useRef<AbortController | null>(null);
  const quotaSnapshotConnectionGenRef = useRef(0);
  const quotaSnapshotSyncTokenRef = useRef(0);
  const quotaSnapshotInFlightRef = useRef<
    Map<
      string,
      {
        connectionGen: number;
        startToken: number;
        signature: string;
        includePreviousPeriodEvidence: boolean;
        batchAbortController: AbortController;
        batchEntries: Array<{ waiters: Set<symbol> }>;
        waiters: Set<symbol>;
        promise: Promise<{
          windows?: AccountQuotaSnapshotWindow[];
          hasItem: boolean;
          degraded: boolean;
        } | null>;
      }
    >
  >(new Map());
  const lastCommittedQuotaSnapshotRef = useRef<
    Map<
      string,
      {
        token: number;
        windows?: AccountQuotaSnapshotWindow[];
        hasWindows: boolean;
        degraded: boolean;
      }
    >
  >(new Map());
  const quotaSnapshotLastWrittenSigRef = useRef<Map<string, string>>(new Map());
  const quotaRefreshBatchRef = useRef<{
    connectionFingerprint: string;
    generation: number;
    promise: Promise<void>;
  } | null>(null);
  const quotaRefreshGenerationRef = useRef(0);
  const manualQuotaRefreshingKeysRef = useRef<Set<string>>(new Set());
  const accountHistoryRefreshRequestIdRef = useRef(0);
  const accountHistoryRefreshPromiseRef = useRef<{
    key: string;
    promise: Promise<void>;
  } | null>(null);
  const usageValuesRequestIdRef = useRef(0);
  const usageValuesAutoLoadKeyRef = useRef<string | null>(null);
  const accountActionCandidatesReqIdRef = useRef(0);
  const accountActionCandidatesRef = useRef<AccountActionCandidate[]>([]);
  const quotaCooldownsRef = useRef<Map<string, QuotaCooldownInfo>>(new Map());
  const accountActionCandidatesLoadedRef = useRef(false);
  const quotaCooldownsLoadedRef = useRef(false);
  const consumedCredentialMutationMarkerIdsRef = useRef<Set<string>>(new Set());
  const credentialMutationMarkerAttemptsRef = useRef<Map<string, string>>(new Map());
  const credentialMutationMarkerExhaustedRef = useRef<Map<string, string>>(new Map());
  const credentialMutationMarkerSynchronizationsRef = useRef<Map<string, Promise<boolean>>>(
    new Map()
  );
  const isMountedRef = useRef(true);
  const directReauthSynchronizationsRef = useRef<Map<string, Promise<boolean>>>(new Map());
  const synchronizePendingAccountDirectReauthsRef = useRef<
    (options?: { reload?: boolean }) => Promise<boolean>
  >(async () => false);
  const synchronizedInspectionMutationKeysRef = useRef<Set<string>>(new Set());
  const synchronizingInspectionMutationsRef = useRef<Map<string, Promise<boolean>>>(new Map());
  const pendingInspectionMutationSnapshotsRef = useRef<Map<string, CredentialInspectionSnapshot>>(
    new Map()
  );
  const capturePendingInspectionEvidenceBaselineRef = useRef<
    (snapshot: CredentialInspectionSnapshot) => void
  >(() => undefined);
  const capturePendingHeaderEvidenceBaselineRef = useRef<
    (response: UsageHeaderSnapshotsResponse) => void
  >(() => undefined);
  const capturePendingActionEvidenceBaselineRef = useRef<
    (items: readonly AccountActionCandidate[]) => void
  >(() => undefined);
  const capturePendingCooldownEvidenceBaselineRef = useRef<
    (items: readonly QuotaCooldownInfo[]) => void
  >(() => undefined);
  const invalidateProviderCredentialEvidenceRef = useRef<
    (
      provider: string,
      createdAtMs: number,
      options?: {
        credentialFiles?: readonly AuthFileItem[];
        inventoryFiles?: readonly AuthFileItem[];
        supersedeRequests?: boolean;
        scope?: 'provider' | 'credential';
        matchProviders?: readonly string[];
      }
    ) => AuthFileItem[]
  >(() => []);
  const lastWorkspaceNavigationRef = useRef<string | null>(null);
  // Searches this page wrote itself, in order, until the router reports them back.
  const pendingWorkspaceSearchesRef = useRef<string[]>([]);
  const syncingWorkspaceLocationRef = useRef(false);
  // The pathname this page was mounted on. A manual address-bar edit moves the
  // router off this route, and writing the workspace search back afterwards
  // would restore the accounts URL and strand the legacy redirect.
  const accountsRoutePathnameRef = useRef(location.pathname);
  const workspaceLocationPhaseRef = useRef<'initial' | 'active' | 'parked'>('initial');
  const lastAppliedLocationSearchRef = useRef<string | null>(null);
  const currentHashHistoryStateRef = useRef<unknown>(
    typeof window === 'undefined' ? null : window.history?.state
  );
  const pendingExternalHashNavigationRef = useRef('');
  const filesRef = useRef(files);
  filesRef.current = files;
  const quotaRequestVersionsRef = useRef<Map<string, number>>(new Map());
  const genericBindingSignaturesRef = useRef<Map<string, string>>(new Map());

  useEffect(() => {
    const previous = genericBindingSignaturesRef.current;
    const next = new Map<string, string>();
    files.forEach((file) => {
      const storeKey = getQuotaCredentialStoreKey(file);
      const binding = resolveGenericQuotaBinding(file);
      const signature = getGenericQuotaBindingSignature(binding);
      if (signature) {
        next.set(storeKey, signature);
      }
      const prevSignature = previous.get(storeKey);
      if (prevSignature !== undefined && prevSignature !== signature) {
        beginAccountQuotaRequest(quotaRequestVersionsRef.current, `generic:${storeKey}`);
        invalidateGenericQuotaRefresh(storeKey);
      }
    });
    previous.forEach((_, storeKey) => {
      if (!next.has(storeKey)) {
        beginAccountQuotaRequest(quotaRequestVersionsRef.current, `generic:${storeKey}`);
        invalidateGenericQuotaRefresh(storeKey);
      }
    });
    genericBindingSignaturesRef.current = next;
  }, [catalogPlugins, files]);
  const resettingQuotaKeysRef = useRef<Map<string, string>>(new Map());
  const activeCodexResetLocksRef = useRef<Map<string, CodexResetCreditLockHandle>>(new Map());
  const activeCodexResetTxRef = useRef<ActiveCodexResetTransaction | null>(null);
  const clearingCodexCooldownKeysRef = useRef<Set<string>>(new Set());
  const clearingClaudeCooldownKeysRef = useRef<Set<string>>(new Set());
  const clearingProxyCooldownKeysRef = useRef<Set<string>>(new Set());
  const connectionEpochRef = useRef(0);
  const cooldownScopeGenerationRef = useRef(0);
  const cooldownContextRef = useRef({
    managerServiceBase: featureAvailability.managerServiceBase,
    managementKey,
    connectionFingerprint,
  });
  cooldownContextRef.current = {
    managerServiceBase: featureAvailability.managerServiceBase,
    managementKey,
    connectionFingerprint,
  };
  const [codexResetModalState, setCodexResetModalState] =
    useState<ActiveCodexResetTransaction | null>(null);
  const codexResetCreditDetailRequestsRef = useRef<
    Map<string, CodexResetCreditRequestEntry>
  >(new Map());
  const identityCopyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const detailDrawerBodyRef = useRef<HTMLDivElement | null>(null);
  const detailAnchorRef = useRef<string | null>(null);
  const [detailAnchor, setDetailAnchor] = useState<{ id: string; timestamp: number } | null>(null);
  const selectedRowKeyRef = useRef(selectedRowKey);
  const headerSnapshotContextRef = useRef({
    managerServiceBase: featureAvailability.managerServiceBase,
    managementKey,
    connectionFingerprint,
    checking: featureAvailability.checking,
    requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
  });

  useEffect(() => {
    if (connectionStatus === 'connected' && supportsPlugin) {
      void ensurePluginCatalogLoaded();
    }
  }, [connectionStatus, ensurePluginCatalogLoaded, supportsPlugin]);

  useEffect(() => {
    return registerActivePluginProviderLabelResolver(
      (provider) => resolveProviderBrand(provider)?.displayName ?? null
    );
  }, [resolveProviderBrand]);

  useEffect(() => {
    isMountedRef.current = true;
    const activeLocks = activeCodexResetLocksRef.current;
    const resettingKeys = resettingQuotaKeysRef.current;
    const clearingKeys = clearingCodexCooldownKeysRef.current;
    const clearingClaudeKeys = clearingClaudeCooldownKeysRef.current;
    const clearingProxyKeys = clearingProxyCooldownKeysRef.current;
    return () => {
      isMountedRef.current = false;
      cooldownScopeGenerationRef.current += 1;
      activeLocks.forEach((handle) => {
        handle.release();
      });
      activeLocks.clear();
      activeCodexResetTxRef.current = null;
      resettingKeys.clear();
      clearingKeys.clear();
      clearingClaudeKeys.clear();
      clearingProxyKeys.clear();
    };
  }, []);

  useEffect(() => {
    if (!isRouteActive || typeof window === 'undefined') return undefined;
    const bump = () => setCooldownLockTick((current) => current + 1);
    const handleStorage = (event: StorageEvent) => {
      if (event.key === null || event.key.startsWith('cpamp:codex-reset')) {
        bump();
      }
    };
    window.addEventListener('storage', handleStorage);
    window.addEventListener('focus', bump);
    return () => {
      window.removeEventListener('storage', handleStorage);
      window.removeEventListener('focus', bump);
    };
  }, [isRouteActive]);

  useLayoutEffect(() => {
    const previousConnectionFingerprint = oauthEditorConnectionFingerprintRef.current;
    oauthEditorConnectionFingerprintRef.current = connectionFingerprint;
    if (previousConnectionFingerprint === connectionFingerprint) return;
    connectionEpochRef.current += 1;
    cooldownScopeGenerationRef.current += 1;
    setOauthExcludedEditorProvider(null);
    setOauthModelAliasEditorProvider(null);
    setAuthJsonPasteOpen(false);
    setCodexReauthTarget(null);
    codexReauthBaselineRef.current = null;
    inspectionCodexReauthBaselineRef.current = null;
    credentialMutationMarkerAttemptsRef.current.clear();
    credentialMutationMarkerExhaustedRef.current.clear();
    quotaRefreshGenerationRef.current += 1;
    quotaRefreshBatchRef.current = null;
    manualQuotaRefreshingKeysRef.current.clear();
    setManualQuotaRefreshingKeys(new Set());
    activeCodexResetLocksRef.current.forEach((handle) => {
      handle.release();
    });
    activeCodexResetLocksRef.current.clear();
    activeCodexResetTxRef.current = null;
    setCodexResetModalState(null);
    resettingQuotaKeysRef.current.clear();
    setResettingQuotaKeys(new Set());
    clearingCodexCooldownKeysRef.current.clear();
    setClearingCodexCooldownKeys(new Set());
    clearingClaudeCooldownKeysRef.current.clear();
    setClearingClaudeCooldownKeys(new Set());
    clearingProxyCooldownKeysRef.current.clear();
    setClearingProxyCooldownKeys(new Set());
    hideConfirmation();
    codexResetCreditDetailRequestsRef.current.clear();
    quotaRequestVersionsRef.current.forEach((version, key) => {
      quotaRequestVersionsRef.current.set(key, version + 1);
    });
    setQuotaRefreshing(false);
  }, [connectionFingerprint, hideConfirmation]);

  useLayoutEffect(() => {
    cooldownScopeGenerationRef.current += 1;
  }, [featureAvailability.managerServiceBase, managementKey]);

  useLayoutEffect(() => {
    setCredentialEvidenceBoundarySessionState((current) =>
      current.scopeKey === credentialEvidenceScopeKey
        ? current
        : {
            scopeKey: credentialEvidenceScopeKey,
            ...loadAccountCredentialEvidenceBoundaryState(credentialEvidenceScopeKey),
          }
    );
  }, [credentialEvidenceScopeKey]);

  useLayoutEffect(() => {
    if (
      !credentialEvidenceScopeKey ||
      credentialEvidenceBoundarySessionState.scopeKey !== credentialEvidenceScopeKey
    ) {
      return;
    }
    saveAccountCredentialEvidenceBoundaryState(credentialEvidenceScopeKey, {
      evidence: credentialEvidenceBoundarySessionState.evidence,
      status: credentialEvidenceBoundarySessionState.status,
    });
  }, [credentialEvidenceBoundarySessionState, credentialEvidenceScopeKey]);

  useLayoutEffect(() => {
    if (
      featureAvailability.checking ||
      managerStorageAvailable ||
      (operationalFilter !== 'cooldown' && operationalFilter !== 'automation')
    ) {
      return;
    }
    setOperationalFilter('all');
  }, [featureAvailability.checking, managerStorageAvailable, operationalFilter]);

  const loadQuotaCooldowns = useCallback(
    async (options: { throwOnError?: boolean } = {}) => {
      const requestId = quotaCooldownRequestIdRef.current + 1;
      quotaCooldownRequestIdRef.current = requestId;
      if (!featureAvailability.managerServiceBase) {
        quotaCooldownsRef.current = new Map();
        setQuotaCooldowns((current) => (current.size === 0 ? current : new Map()));
        return;
      }

      try {
        const items = await usageServiceApi.getActiveQuotaCooldowns(
          featureAvailability.managerServiceBase,
          managementKey
        );
        if (quotaCooldownRequestIdRef.current !== requestId) {
          if (options.throwOnError) throw new Error(t('notification.load_failed'));
          return;
        }
        quotaCooldownsLoadedRef.current = true;
        capturePendingCooldownEvidenceBaselineRef.current(items);
        const next = new Map<string, QuotaCooldownInfo>();
        for (const item of items) {
          if (!item.authFileName) continue;
          const key = getAuthFileCodexInspectionKeyForIdentity({
            fileName: item.authFileName,
            provider: item.provider,
            authIndex: item.authIndex ?? null,
            accountSnapshot: item.accountSnapshot,
          });
          const existing = next.get(key);
          if (!existing || (item.recoverAtMs ?? 0) > (existing.recoverAtMs ?? 0)) {
            next.set(key, item);
          }
        }
        quotaCooldownsRef.current = next;
        setQuotaCooldowns(next);
      } catch (error) {
        // Cooldown badges are a derived hint; keep the last known state on transient failures.
        if (options.throwOnError) throw error;
      }
    },
    [featureAvailability.managerServiceBase, managementKey, t]
  );

  const loadSharedHeaderSnapshots = useHeaderSnapshotsLoader({
    serviceBase:
      !featureAvailability.checking && featureAvailability.requestMonitoringAvailable
        ? featureAvailability.managerServiceBase
        : '',
    managementKey,
    requestGenerationRef: headerSnapshotRequestGenerationRef,
    onResponse: (response) => capturePendingHeaderEvidenceBaselineRef.current(response),
  });
  const loadHeaderSnapshots = useCallback(async () => {
    if (featureAvailability.checking) return;
    try {
      await loadSharedHeaderSnapshots();
    } finally {
      if (headerSnapshotLoadKeyRef.current === headerSnapshotLoadKey) {
        setHeaderSnapshotLoadedKey(headerSnapshotLoadKey);
      }
    }
  }, [featureAvailability.checking, headerSnapshotLoadKey, loadSharedHeaderSnapshots]);

  const loadAccountActionCandidates = useCallback(
    async (options: { throwOnError?: boolean } = {}) => {
      const requestId = accountActionCandidatesReqIdRef.current + 1;
      accountActionCandidatesReqIdRef.current = requestId;

      if (featureAvailability.checking || !featureAvailability.managerServiceBase) {
        accountActionCandidatesRef.current = [];
        setAccountActionCandidates([]);
        setAccountActionCandidatesLoading(false);
        setAccountActionCandidatesError('');
        return;
      }

      setAccountActionCandidatesLoading(true);
      setAccountActionCandidatesError('');
      try {
        const response = await usageServiceApi.listAccountActionCandidates(
          featureAvailability.managerServiceBase,
          managementKey,
          'pending',
          500
        );
        if (accountActionCandidatesReqIdRef.current !== requestId) {
          if (options.throwOnError) throw new Error(t('notification.load_failed'));
          return;
        }
        const items = response.items ?? [];
        accountActionCandidatesLoadedRef.current = true;
        capturePendingActionEvidenceBaselineRef.current(items);
        accountActionCandidatesRef.current = items;
        setAccountActionCandidates(items);
      } catch (err: unknown) {
        if (accountActionCandidatesReqIdRef.current !== requestId) {
          if (options.throwOnError) throw err;
          return;
        }
        setAccountActionCandidatesError(
          err instanceof Error ? err.message : t('notification.load_failed')
        );
        if (options.throwOnError) throw err;
      } finally {
        if (accountActionCandidatesReqIdRef.current === requestId) {
          setAccountActionCandidatesLoading(false);
        }
      }
    },
    [featureAvailability.checking, featureAvailability.managerServiceBase, managementKey, t]
  );

  const reloadInspectionCredentialArtifacts = useCallback(
    async (
      options: {
        requireSuccessfulReload?: boolean;
        loadCredentialsLast?: boolean;
      } = {}
    ): Promise<AuthFileItem[] | undefined> => {
      const credentialReloadOptions = options.requireSuccessfulReload
        ? { throwOnError: true }
        : undefined;
      const operationalReloads = [
        loadQuotaCooldowns({ throwOnError: options.requireSuccessfulReload }),
        loadAccountActionCandidates({ throwOnError: options.requireSuccessfulReload }),
      ];
      if (options.loadCredentialsLast) {
        await Promise.all(operationalReloads);
        return loadFiles(credentialReloadOptions);
      }
      const [reloadedFiles] = await Promise.all([
        loadFiles(credentialReloadOptions),
        ...operationalReloads,
      ]);
      return reloadedFiles;
    },
    [loadAccountActionCandidates, loadFiles, loadQuotaCooldowns]
  );

  const synchronizeExternalCredentialMutationMarkers = useCallback(
    async (options: { force?: boolean } = {}) => {
      const force = options.force === true;
      const synchronizationScopeKey = credentialEvidenceScopeKey;
      const markers = listAccountCredentialMutationMarkers(connectionFingerprint).filter(
        (marker) => {
          if (consumedCredentialMutationMarkerIdsRef.current.has(marker.id)) return false;
          if (force) return true;
          const currentEvidence = JSON.stringify(
            createAccountCredentialMutationBaseline(files, marker.provider, marker.providers)
          );
          const exhaustedEvidence = credentialMutationMarkerExhaustedRef.current.get(marker.id);
          return exhaustedEvidence !== `${synchronizationScopeKey}\u001e${currentEvidence}`;
        }
      );
      if (markers.length === 0) return false;
      const pendingSynchronization =
        credentialMutationMarkerSynchronizationsRef.current.get(synchronizationScopeKey);
      if (pendingSynchronization) return pendingSynchronization;

      const synchronization = (async () => {
        try {
          const markersByProvider = new Map<string, AccountCredentialMutationMarker[]>();
          markers.forEach((marker) => {
            const providerMarkers = markersByProvider.get(marker.provider) ?? [];
            providerMarkers.push(marker);
            markersByProvider.set(marker.provider, providerMarkers);
          });

          const retry = await runCredentialVisibilityRetry<AuthFileItem[]>({
            load: async () => {
              const reloadedFiles = await reloadInspectionCredentialArtifacts({
                requireSuccessfulReload: true,
                loadCredentialsLast: true,
              });
              if (!reloadedFiles) throw new Error(t('notification.refresh_failed'));
              return reloadedFiles;
            },
            isUnconfirmed: (reloadedFiles) =>
              markers.some(
                (marker) => !hasAccountCredentialMutationEvidence(marker, reloadedFiles)
              ),
            isActive: () =>
              isMountedRef.current &&
              activeCredentialEvidenceScopeKeyRef.current === synchronizationScopeKey,
          });
          if (
            retry.cancelled ||
            activeCredentialEvidenceScopeKeyRef.current !== synchronizationScopeKey ||
            !retry.value
          ) {
            return false;
          }
          const reloadedFiles = retry.value;
          const consumedIds: string[] = [];
          markersByProvider.forEach((providerMarkers, provider) => {
            const evidencedMarkers = providerMarkers.filter((marker) =>
              hasAccountCredentialMutationEvidence(marker, reloadedFiles)
            );
            providerMarkers
              .filter((marker) => !evidencedMarkers.includes(marker))
              .forEach((marker) => {
                const observedEvidence = JSON.stringify(
                  createAccountCredentialMutationBaseline(
                    reloadedFiles,
                    marker.provider,
                    marker.providers
                  )
                );
                credentialMutationMarkerAttemptsRef.current.set(marker.id, observedEvidence);
                if (retry.exhausted) {
                  credentialMutationMarkerExhaustedRef.current.set(
                    marker.id,
                    `${synchronizationScopeKey}\u001e${observedEvidence}`
                  );
                }
              });
            const sortedEvidencedMarkers = [...evidencedMarkers].sort(
              (left, right) =>
                left.createdAtMs - right.createdAtMs || left.id.localeCompare(right.id)
            );
            if (sortedEvidencedMarkers.length === 0) return;
            const affectedProviders = new Set<string>();
            sortedEvidencedMarkers.forEach((marker) => {
              const markerProviderSet = new Set(marker.providers ?? [provider]);
              const markerFiles = marker.requireObservedMutation
                ? resolveAccountCredentialMutationFiles(marker, reloadedFiles)
                : reloadedFiles.filter((file) => markerProviderSet.has(normalizeAccountProvider(file)));
              const affectedFilesBySelectionKey = new Map<string, AuthFileItem>();
              markerFiles.forEach((file) => {
                affectedFilesBySelectionKey.set(getAuthFileSelectionKey(file), file);
              });
              const targetFiles = invalidateProviderCredentialEvidenceRef.current(
                provider,
                marker.createdAtMs,
                {
                  credentialFiles: Array.from(affectedFilesBySelectionKey.values()),
                  inventoryFiles: reloadedFiles,
                  supersedeRequests: false,
                  scope: marker.requireObservedMutation ? 'credential' : 'provider',
                  matchProviders: marker.providers,
                }
              );
              if (targetFiles.length === 0) return;
              consumedIds.push(marker.id);
              credentialMutationMarkerAttemptsRef.current.delete(marker.id);
              credentialMutationMarkerExhaustedRef.current.delete(marker.id);
              affectedProviders.add(provider);
              targetFiles.forEach((file) => {
                const fileProvider = normalizeAccountProvider(file);
                if (fileProvider) affectedProviders.add(fileProvider);
              });
            });
            affectedProviders.forEach((affectedProvider) => {
              publishAccountCredentialMutationRevision({
                connectionFingerprint,
                provider: affectedProvider,
                kind: 'oauth',
              });
            });
          });
          if (consumedIds.length === 0) return false;
          consumedIds.forEach((id) => consumedCredentialMutationMarkerIdsRef.current.add(id));
          acknowledgeAccountCredentialMutationMarkers(consumedIds);
          return true;
        } catch {
          // Keep the marker for a future explicit refresh when auth-files is unavailable.
          return false;
        } finally {
          credentialMutationMarkerSynchronizationsRef.current.delete(synchronizationScopeKey);
        }
      })();
      credentialMutationMarkerSynchronizationsRef.current.set(
        synchronizationScopeKey,
        synchronization
      );
      return synchronization;
    },
    [
      connectionFingerprint,
      credentialEvidenceScopeKey,
      files,
      reloadInspectionCredentialArtifacts,
      t,
    ]
  );

  const getInspectionCredentialMutationScopedKey = useCallback(
    (
      snapshot: CredentialInspectionSnapshot | null | undefined,
      requireLatestCompletedRun: boolean
    ) => {
      if (!snapshot) return null;
      const mutationKey = getServerCredentialMutationSyncKey(snapshot, {
        requireLatestCompletedRun,
      });
      if (!mutationKey) return null;
      return [credentialEvidenceScopeKey, mutationKey].join('\u001e');
    },
    [credentialEvidenceScopeKey]
  );

  const synchronizeInspectionCredentialMutations = useCallback(
    async (
      snapshot: CredentialInspectionSnapshot | null | undefined,
      requireLatestCompletedRun: boolean,
      onAttemptReload?: () => void
    ) => {
      const synchronizationScopeKey = credentialEvidenceScopeKey;
      if (activeCredentialEvidenceScopeKeyRef.current !== synchronizationScopeKey) return false;
      const scopedKey = getInspectionCredentialMutationScopedKey(
        snapshot,
        requireLatestCompletedRun
      );
      if (!scopedKey) {
        return false;
      }
      if (!requireLatestCompletedRun && snapshot) {
        pendingInspectionMutationSnapshotsRef.current.set(scopedKey, snapshot);
      }
      if (synchronizedInspectionMutationKeysRef.current.has(scopedKey)) {
        pendingInspectionMutationSnapshotsRef.current.delete(scopedKey);
        return false;
      }
      const pending = synchronizingInspectionMutationsRef.current.get(scopedKey);
      if (pending) {
        onAttemptReload?.();
        return pending;
      }

      const coveredPendingSnapshots = new Map(pendingInspectionMutationSnapshotsRef.current);
      onAttemptReload?.();
      const synchronization = (async () => {
        try {
          await reloadInspectionCredentialArtifacts({ requireSuccessfulReload: true });
          if (activeCredentialEvidenceScopeKeyRef.current !== synchronizationScopeKey) {
            return false;
          }
          synchronizedInspectionMutationKeysRef.current.add(scopedKey);
          coveredPendingSnapshots.forEach((pendingSnapshot, pendingKey) => {
            if (pendingInspectionMutationSnapshotsRef.current.get(pendingKey) !== pendingSnapshot) {
              return;
            }
            synchronizedInspectionMutationKeysRef.current.add(pendingKey);
            pendingInspectionMutationSnapshotsRef.current.delete(pendingKey);
          });
          return true;
        } catch {
          return false;
        } finally {
          synchronizingInspectionMutationsRef.current.delete(scopedKey);
        }
      })();
      synchronizingInspectionMutationsRef.current.set(scopedKey, synchronization);
      return synchronization;
    },
    [
      credentialEvidenceScopeKey,
      getInspectionCredentialMutationScopedKey,
      reloadInspectionCredentialArtifacts,
    ]
  );

  const retryPendingInspectionCredentialMutations = useCallback(
    async (onAttemptReload?: () => void) => {
      const pendingSnapshot = Array.from(
        pendingInspectionMutationSnapshotsRef.current.entries()
      ).find(([key]) => key.startsWith(`${credentialEvidenceScopeKey}\u001e`))?.[1];
      if (!pendingSnapshot) return false;
      return synchronizeInspectionCredentialMutations(pendingSnapshot, false, onAttemptReload);
    },
    [credentialEvidenceScopeKey, synchronizeInspectionCredentialMutations]
  );

  const synchronizeInspectionSummaryAndMutations = useCallback(async () => {
    const refreshScopeKey = credentialEvidenceScopeKey;
    const snapshot = await loadInspectionSummary();
    if (activeCredentialEvidenceScopeKeyRef.current !== refreshScopeKey) {
      return { attemptedCredentialReload: false };
    }
    if (snapshot) capturePendingInspectionEvidenceBaselineRef.current(snapshot);
    let attemptedCredentialReload = false;
    const markCredentialReloadAttempted = () => {
      attemptedCredentialReload = true;
    };
    const synchronizedLatest = await synchronizeInspectionCredentialMutations(
      snapshot,
      true,
      markCredentialReloadAttempted
    );
    if (!synchronizedLatest) {
      await retryPendingInspectionCredentialMutations(markCredentialReloadAttempted);
    }
    return { attemptedCredentialReload };
  }, [
    credentialEvidenceScopeKey,
    loadInspectionSummary,
    retryPendingInspectionCredentialMutations,
    synchronizeInspectionCredentialMutations,
  ]);

  const loadInspectionSummaryAndSynchronize = useCallback(async () => {
    await synchronizeInspectionSummaryAndMutations();
  }, [synchronizeInspectionSummaryAndMutations]);

  useLayoutEffect(() => {
    const prev = headerSnapshotContextRef.current;
    const connectionScopeChanged =
      prev.managerServiceBase !== featureAvailability.managerServiceBase ||
      prev.managementKey !== managementKey ||
      prev.connectionFingerprint !== connectionFingerprint;
    const monitoringCapabilityChanged =
      prev.requestMonitoringAvailable !== featureAvailability.requestMonitoringAvailable;
    const checkingChanged = prev.checking !== featureAvailability.checking;
    if (!connectionScopeChanged && !monitoringCapabilityChanged && !checkingChanged) {
      return;
    }
    headerSnapshotContextRef.current = {
      managerServiceBase: featureAvailability.managerServiceBase,
      managementKey,
      connectionFingerprint,
      checking: featureAvailability.checking,
      requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
    };
    // A checking-only transition invalidates in-flight history requests, but
    // must not discard the last verified history or quota-window presentation.
    // Actual connection/capability changes still clear the scoped snapshots.
    if (!connectionScopeChanged && !monitoringCapabilityChanged) {
      accountHistoryAutoAbortRef.current?.abort();
      accountHistoryAutoAbortRef.current = null;
      accountHistoryTargetAbortRef.current?.abort();
      accountHistoryTargetAbortRef.current = null;
      accountHistoryRefreshRequestIdRef.current += 1;
      accountHistoryRefreshPromiseRef.current = null;
      accountHistoryAutoLoadKeyRef.current = null;
      accountHistoryAutoRequestContextKeyRef.current = null;
      setHistoryRefreshing(false);
      return;
    }
    const prevAccountHistorySwrScopeKey = accountHistorySwrScopeKeyRef.current;
    accountHistorySwrScopeKeyRef.current = canUseAccountHistorySwrCache
      ? accountHistorySwrScopeKey
      : '';
    if (prevAccountHistorySwrScopeKey) {
      invalidateSwr(ACCOUNT_HISTORY_SWR_PREFIX, prevAccountHistorySwrScopeKey);
    }
    quotaCooldownRequestIdRef.current += 1;
    accountHistoryAutoAbortRef.current?.abort();
    accountHistoryAutoAbortRef.current = null;
    accountHistoryTargetAbortRef.current?.abort();
    accountHistoryTargetAbortRef.current = null;
    accountHistoryRefreshRequestIdRef.current += 1;
    accountHistoryRefreshPromiseRef.current = null;
    accountHistoryRequestVersionsRef.current.clear();
    accountHistoryPendingRequestsRef.current.clear();
    accountHistoryAutoLoadKeyRef.current = null;
    accountHistoryAutoRequestContextKeyRef.current = null;
    accountActionCandidatesReqIdRef.current += 1;
    accountActionCandidatesLoadedRef.current = false;
    quotaCooldownsLoadedRef.current = false;
    if (connectionScopeChanged) {
      synchronizedInspectionMutationKeysRef.current.clear();
      synchronizingInspectionMutationsRef.current.clear();
      pendingInspectionMutationSnapshotsRef.current.clear();
      directReauthSynchronizationsRef.current.clear();
    }
    accountWindowUsageReqIdRef.current += 1;
    accountWindowUsageAbortRef.current?.abort();
    accountWindowUsageAbortRef.current = null;
    listWindowUsageReqIdRef.current += 1;
    listWindowUsageAbortRef.current?.abort();
    listWindowUsageAbortRef.current = null;
    quotaSnapshotConnectionGenRef.current += 1;
    quotaSnapshotInFlightRef.current.forEach((entry) => {
      entry.batchAbortController.abort();
    });
    quotaSnapshotInFlightRef.current.clear();
    lastCommittedQuotaSnapshotRef.current.clear();
    quotaSnapshotLastWrittenSigRef.current.clear();
    accountActionCandidatesRef.current = [];
    accountWindowUsageLoadRef.current = null;
    listWindowUsageAutoLoadKeyRef.current = null;
    listCodexSnapshotReadyKeyRef.current = null;
    listCodexSnapshotReqIdRef.current += 1;
    listCodexSnapshotAbortRef.current?.abort();
    listCodexSnapshotAbortRef.current = null;
    usageValuesRequestIdRef.current += 1;
    usageValuesAutoLoadKeyRef.current = null;
    detailEventsRequestIdRef.current += 1;
    detailEventsAutoLoadKeyRef.current = null;
    quotaCooldownsRef.current = new Map();
    setQuotaCooldowns(new Map());
    setAccountActionCandidates([]);
    setHeaderSnapshotLoadedKey('');
    accountHistoryByRowKeyRef.current = new Map();
    setAccountHistoryByRowKey((current) => (current.size === 0 ? current : new Map()));
    setAccountHistoryLoading(false);
    setAccountHistoryErrorsByRowKey((current) => (current.size === 0 ? current : new Map()));
    setHistoryRefreshing(false);
    setQuotaSnapshotWindowsByRowKey((current) => (current.size === 0 ? current : new Map()));
    setQuotaSnapshotDegradedRowKeys((current) => (current.size === 0 ? current : new Set()));
    setAccountWindowUsageByKey((current) => (current.size === 0 ? current : new Map()));
    setAccountWindowUsageQueryContext(null);
    setListWindowUsageState(null);
    setAccountWindowUsageError('');
    setUsageRows([]);
    setDetailEventsRowKey(null);
    setDetailEvents([]);
    setDetailEventsSummary(null);
    setDetailEventsRecentFailure(null);
    setDetailEventsTotalCount(0);
    setDetailEventsHasMore(false);
    setDetailEventsNextBeforeMs(null);
    setDetailEventsNextBeforeId(null);
    setDetailEventsLoading(false);
    setDetailEventsRefreshing(false);
    setDetailEventsAppending(false);
    setDetailEventsError('');
    setSuppressedInspectionResultKeys(readCompletedAccountReauthResultKeys(connectionFingerprint));
  }, [
    accountHistorySwrScopeKey,
    canUseAccountHistorySwrCache,
    connectionFingerprint,
    featureAvailability.checking,
    featureAvailability.managerServiceBase,
    featureAvailability.requestMonitoringAvailable,
    managementKey,
  ]);

  useEffect(
    () => () => {
      accountHistoryAutoAbortRef.current?.abort();
      accountHistoryTargetAbortRef.current?.abort();
      accountWindowUsageAbortRef.current?.abort();
      listWindowUsageAbortRef.current?.abort();
      listCodexSnapshotAbortRef.current?.abort();
      quotaSnapshotConnectionGenRef.current += 1;
      quotaSnapshotInFlightRef.current.forEach((entry) => {
        entry.batchAbortController.abort();
      });
      quotaSnapshotInFlightRef.current.clear();
      quotaSnapshotLastWrittenSigRef.current.clear();
    },
    []
  );

  const loadOauthExcluded = oauthState.loadExcluded;
  const loadOauthModelAlias = oauthState.loadModelAlias;
  const refreshOauthWorkspace = useCallback(async () => {
    await Promise.all([loadOauthExcluded(), loadOauthModelAlias()]);
  }, [loadOauthExcluded, loadOauthModelAlias]);
  const refreshAccountsWorkspace = useCallback(async () => {
    const refreshScopeKey = credentialEvidenceScopeKey;
    const synchronizedDirectReauth = await synchronizePendingAccountDirectReauthsRef.current();
    if (activeCredentialEvidenceScopeKeyRef.current !== refreshScopeKey) return;
    const synchronizedExternalArtifacts = await synchronizeExternalCredentialMutationMarkers({
      force: true,
    });
    if (activeCredentialEvidenceScopeKeyRef.current !== refreshScopeKey) return;
    const snapshot = await loadInspectionSummary();
    if (activeCredentialEvidenceScopeKeyRef.current !== refreshScopeKey) return;
    if (snapshot) capturePendingInspectionEvidenceBaselineRef.current(snapshot);
    const synchronizedInspectionArtifacts = await synchronizeInspectionCredentialMutations(
      snapshot,
      true
    );
    const synchronizedPendingArtifacts = synchronizedInspectionArtifacts
      ? false
      : await retryPendingInspectionCredentialMutations();
    if (activeCredentialEvidenceScopeKeyRef.current !== refreshScopeKey) return;
    await Promise.all([
      synchronizedInspectionArtifacts || synchronizedPendingArtifacts
        ? Promise.resolve()
        : synchronizedDirectReauth || synchronizedExternalArtifacts
          ? Promise.resolve()
          : loadFiles({ force: true }),
      loadHeaderSnapshots(),
    ]);
    if (activeCredentialEvidenceScopeKeyRef.current === refreshScopeKey) {
      if (canUseAccountHistorySwrCache) {
        invalidateSwr(ACCOUNT_HISTORY_SWR_PREFIX, accountHistorySwrScopeKey);
      }
      setAccountHistoryManualRefreshRevision((current) => current + 1);
      setAccountHistoryAutoRefreshRevision((current) => current + 1);
    }
  }, [
    accountHistorySwrScopeKey,
    canUseAccountHistorySwrCache,
    credentialEvidenceScopeKey,
    loadFiles,
    loadHeaderSnapshots,
    loadInspectionSummary,
    retryPendingInspectionCredentialMutations,
    synchronizeExternalCredentialMutationMarkers,
    synchronizeInspectionCredentialMutations,
  ]);
  const refreshActiveWorkspace = useAccountsWorkspaceRefresh(activeView, {
    refreshAccounts: refreshAccountsWorkspace,
    refreshHealth: loadInspectionSummaryAndSynchronize,
    refreshOauth: refreshOauthWorkspace,
  });

  const canLoadHeaderSnapshots =
    activeView === 'accounts' &&
    !featureAvailability.checking &&
    featureAvailability.requestMonitoringAvailable &&
    Boolean(featureAvailability.managerServiceBase);
  const canLoadInspectionSummary =
    activeView === 'accounts' &&
    managerStorageAvailable &&
    featureAvailability.serverCodexInspectionAvailable;
  const canPassivelyRefreshAuthFiles =
    activeView === 'accounts' &&
    connectionStatus === 'connected' &&
    Boolean(connectionFingerprint) &&
    Boolean(apiBase.trim()) &&
    Boolean(managementKey.trim());
  const canPassivelyRefreshAccounts =
    canLoadHeaderSnapshots || canLoadInspectionSummary || canPassivelyRefreshAuthFiles;
  const canPassivelyRefreshAuthFilesRef = useRef(canPassivelyRefreshAuthFiles);
  canPassivelyRefreshAuthFilesRef.current = canPassivelyRefreshAuthFiles;
  const refreshPassiveAccountsEvidence = useCallback(async () => {
    lastPassiveRefreshAtRef.current = Date.now();
    const refreshScopeKey = credentialEvidenceScopeKey;
    const refreshId = ++passiveAccountsRefreshIdRef.current;
    const isCurrentPassiveRefresh = () =>
      activeCredentialEvidenceScopeKeyRef.current === refreshScopeKey &&
      passiveAccountsRefreshIdRef.current === refreshId;
    const headerRefresh = canLoadHeaderSnapshots ? loadHeaderSnapshots() : Promise.resolve();
    const inspectionResult = canLoadInspectionSummary
      ? await synchronizeInspectionSummaryAndMutations().catch(() => ({
          attemptedCredentialReload: false,
        }))
      : { attemptedCredentialReload: false };
    const authFilesRefresh =
      canPassivelyRefreshAuthFilesRef.current &&
      !inspectionResult.attemptedCredentialReload &&
      isCurrentPassiveRefresh()
        ? loadFiles({ silent: true })
        : Promise.resolve();
    await Promise.all([headerRefresh, authFilesRefresh]);
    if (!isCurrentPassiveRefresh()) return;
    if (canLoadHeaderSnapshots || canLoadInspectionSummary) {
      setAccountHistoryAutoRefreshRevision((current) => current + 1);
    }
  }, [
    canLoadHeaderSnapshots,
    canLoadInspectionSummary,
    credentialEvidenceScopeKey,
    loadFiles,
    loadHeaderSnapshots,
    synchronizeInspectionSummaryAndMutations,
  ]);

  useHeaderRefresh(refreshActiveWorkspace);

  useEffect(() => {
    void loadFiles();
  }, [connectionFingerprint, loadFiles]);

  useEffect(() => {
    if (!connectionFingerprint || loading || error) return;
    void synchronizePendingAccountDirectReauthsRef.current({ reload: false });
  }, [connectionFingerprint, error, files, loading]);

  useEffect(() => {
    if (!connectionFingerprint || loading || error) return;
    void synchronizeExternalCredentialMutationMarkers();
  }, [connectionFingerprint, error, files, loading, synchronizeExternalCredentialMutationMarkers]);

  useEffect(() => {
    if (loading || error) return;
    setCredentialEvidenceBoundaries((current) =>
      recordObservedExternalReplacementBoundaries(
        releaseObservedRawStatusBoundaries(current, files),
        files
      )
    );
    setCredentialStatusBoundaries((current) => releaseObservedRawStatusBoundaries(current, files));
  }, [error, files, loading, setCredentialEvidenceBoundaries, setCredentialStatusBoundaries]);

  useEffect(() => {
    if (activeView === 'accounts') return;
    void refreshActiveWorkspace();
  }, [activeView, connectionFingerprint, refreshActiveWorkspace]);

  useEffect(() => {
    if (typeof document === 'undefined') return;
    const updateVisibility = () => setDocumentVisible(document.visibilityState !== 'hidden');
    document.addEventListener('visibilitychange', updateVisibility);
    return () => document.removeEventListener('visibilitychange', updateVisibility);
  }, []);

  useEffect(() => {
    const regainedVisibility = documentVisible && !previousDocumentVisibleRef.current;
    previousDocumentVisibleRef.current = documentVisible;
    if (
      !isRouteActive ||
      !regainedVisibility ||
      activeView !== 'accounts' ||
      !canPassivelyRefreshAccounts
    ) {
      return;
    }
    void refreshPassiveAccountsEvidence();
  }, [
    activeView,
    canPassivelyRefreshAccounts,
    documentVisible,
    isRouteActive,
    refreshPassiveAccountsEvidence,
  ]);

  useEffect(() => {
    const regainedRouteActivity = isRouteActive && !previousRouteActiveRef.current;
    previousRouteActiveRef.current = isRouteActive;
    if (!isRouteActive) return;
    const now = Date.now();
    if (lastPassiveRefreshAtRef.current === null) {
      lastPassiveRefreshAtRef.current = now;
      return;
    }
    if (
      !regainedRouteActivity ||
      !documentVisible ||
      activeView !== 'accounts' ||
      !canPassivelyRefreshAccounts
    ) {
      return;
    }
    if (now - lastPassiveRefreshAtRef.current < PASSIVE_ACCOUNTS_EVIDENCE_REFRESH_MS) {
      return;
    }
    void refreshPassiveAccountsEvidence();
  }, [
    activeView,
    canPassivelyRefreshAccounts,
    documentVisible,
    isRouteActive,
    refreshPassiveAccountsEvidence,
  ]);

  useInterval(
    () => {
      void refreshPassiveAccountsEvidence();
    },
    isRouteActive && activeView === 'accounts' && documentVisible && canPassivelyRefreshAccounts
      ? PASSIVE_ACCOUNTS_EVIDENCE_REFRESH_MS
      : null
  );

  useEffect(() => {
    if (!canPassivelyRefreshAccounts) {
      passiveAccountsRefreshIdRef.current += 1;
    }
    return () => {
      passiveAccountsRefreshIdRef.current += 1;
    };
  }, [canPassivelyRefreshAccounts]);

  useEffect(
    () => () => {
      if (identityCopyTimerRef.current !== null) {
        clearTimeout(identityCopyTimerRef.current);
      }
    },
    []
  );

  const handleSavePastedAuthJson = useCallback(
    async (type: AuthJsonInputType, fileName: string, jsonText: string) => {
      const saveConnectionFingerprint = connectionFingerprint;
      await savePastedAuthJson(type, fileName, jsonText);
      if (oauthEditorConnectionFingerprintRef.current !== saveConnectionFingerprint) return;
      setAuthJsonPasteOpen(false);
    },
    [connectionFingerprint, savePastedAuthJson]
  );

  const credentialFileNameCounts = useMemo(
    () =>
      files.reduce((counts, file) => {
        counts.set(file.name, (counts.get(file.name) ?? 0) + 1);
        return counts;
      }, new Map<string, number>()),
    [files]
  );

  const buildCurrentCredentialEvidenceBoundary = useCallback(
    ({
      targetFiles,
      inventoryFiles = files,
      fallbackFileNames = [],
      sourceFileNames = [],
      localAtMs = Date.now(),
      authenticationAtMs = 0,
      actionCandidateItems,
      quotaCooldownItems,
    }: {
      targetFiles: AuthFileItem[];
      inventoryFiles?: readonly AuthFileItem[];
      fallbackFileNames?: string[];
      sourceFileNames?: string[];
      localAtMs?: number;
      authenticationAtMs?: number;
      actionCandidateItems?: readonly AccountActionCandidate[];
      quotaCooldownItems?: Iterable<QuotaCooldownInfo>;
    }): AccountCredentialEvidenceBoundary => {
      const currentInspectionSnapshot = inspectionSnapshotRef.current;
      const currentInspectionResults = currentInspectionSnapshot?.results ?? [];
      const inventoryFileNameCounts = inventoryFiles.reduce((counts, file) => {
        counts.set(file.name, (counts.get(file.name) ?? 0) + 1);
        return counts;
      }, new Map<string, number>());
      const currentInspectionBySelectionKey = buildAccountInspectionBySelectionKey(
        [...inventoryFiles],
        currentInspectionResults
      );
      const currentHeaderLookup = buildUsageHeaderSnapshotLookup(headerSnapshots);
      const fallbackNames = new Set(fallbackFileNames.map((name) => name.trim()).filter(Boolean));
      const sourceNames = new Set(sourceFileNames.map((name) => name.trim()).filter(Boolean));
      const targetIdentityKeys = new Set(targetFiles.map(getAuthFileCodexInspectionKeyForFile));
      const uniqueTargetFileNames = new Set(
        targetFiles
          .filter((file) => inventoryFileNameCounts.get(file.name) === 1)
          .map((file) => file.name)
      );
      const getFilenameOnlyIdentityKey = (fileName: string) =>
        getAuthFileCodexInspectionKeyForIdentity({ fileName });
      let inspectionAtMs = 0;
      let headerAtMs = 0;
      let actionAtMs = 0;
      let authenticationActionAtMs = 0;
      let quotaActionAtMs = 0;
      let cooldownAtMs = 0;
      let rawStatusAtMs = 0;
      const rawStatusMessages = new Set<string>();
      const rawStatusCodes = new Set<number>();
      const currentActionCandidates = actionCandidateItems ?? accountActionCandidatesRef.current;
      const currentQuotaCooldowns = quotaCooldownItems ?? quotaCooldownsRef.current.values();

      targetFiles.forEach((file) => {
        const inspection = currentInspectionBySelectionKey.get(getAuthFileSelectionKey(file));
        inspectionAtMs = Math.max(inspectionAtMs, inspection?.createdAtMs ?? 0);
        const headerSnapshot = getHighConfidenceUsageHeaderSnapshotForAuthFile(
          currentHeaderLookup,
          file
        );
        headerAtMs = Math.max(headerAtMs, headerSnapshot?.timestamp_ms ?? 0);
        const rawStatusMessage = readAccountRawStatusMessage(file);
        if (rawStatusMessage) rawStatusMessages.add(rawStatusMessage);
        getAuthFileCredentialStatusCodes(file).forEach((statusCode) =>
          rawStatusCodes.add(statusCode)
        );
        rawStatusAtMs = Math.max(rawStatusAtMs, readAuthFileUpdatedAtMs(file) ?? 0);
      });

      if (fallbackNames.size > 0 || sourceNames.size > 0) {
        currentInspectionResults.forEach((result) => {
          const fileName = result.fileName.trim();
          const identityKey = getAuthFileCodexInspectionKeyForIdentity({
            fileName,
            runtimeId: result.runtimeId,
            provider: result.provider,
            authIndex: result.authIndex,
            accountId: result.accountId,
            accountSnapshot: result.accountSnapshot,
          });
          if (
            !sourceNames.has(fileName) &&
            (!fallbackNames.has(fileName) || identityKey !== getFilenameOnlyIdentityKey(fileName))
          ) {
            return;
          }
          inspectionAtMs = Math.max(inspectionAtMs, result.createdAtMs);
        });
        headerSnapshots.forEach((snapshot) => {
          const fileName = snapshot.auth_file_snapshot?.trim() ?? '';
          const authIndex =
            snapshot.auth_index === null || snapshot.auth_index === undefined
              ? ''
              : String(snapshot.auth_index).trim();
          if (!sourceNames.has(fileName) && (!fallbackNames.has(fileName) || authIndex)) return;
          headerAtMs = Math.max(headerAtMs, snapshot.timestamp_ms);
        });
        inventoryFiles.forEach((file) => {
          const isUniqueFallbackFile =
            fallbackNames.has(file.name) && inventoryFileNameCounts.get(file.name) === 1;
          if (!sourceNames.has(file.name) && !isUniqueFallbackFile) return;
          const rawStatusMessage = readAccountRawStatusMessage(file);
          if (rawStatusMessage) rawStatusMessages.add(rawStatusMessage);
          getAuthFileCredentialStatusCodes(file).forEach((statusCode) =>
            rawStatusCodes.add(statusCode)
          );
          rawStatusAtMs = Math.max(rawStatusAtMs, readAuthFileUpdatedAtMs(file) ?? 0);
        });
      }

      currentActionCandidates.forEach((candidate) => {
        const fileName = candidate.authFileName.trim();
        const identityKey = getAccountOperationalItemIdentityKey(candidate);
        const matchesTarget =
          targetIdentityKeys.has(identityKey) ||
          (uniqueTargetFileNames.has(fileName) &&
            identityKey === getFilenameOnlyIdentityKey(fileName));
        const matchesFallback =
          fallbackNames.has(fileName) && identityKey === getFilenameOnlyIdentityKey(fileName);
        if (!sourceNames.has(fileName) && !matchesTarget && !matchesFallback) return;
        const candidateAtMs = Math.max(
          candidate.updatedAtMs,
          candidate.lastSeenAtMs,
          candidate.createdAtMs
        );
        actionAtMs = Math.max(actionAtMs, candidateAtMs);
        const actionType = candidate.actionType.trim().toLowerCase();
        if (actionType === 'reauth' || actionType === 'delete') {
          authenticationActionAtMs = Math.max(authenticationActionAtMs, candidateAtMs);
        } else if (actionType === 'disable' || actionType === 'enable') {
          quotaActionAtMs = Math.max(quotaActionAtMs, candidateAtMs);
        }
      });
      for (const cooldown of currentQuotaCooldowns) {
        const fileName = cooldown.authFileName.trim();
        const identityKey = getAccountOperationalItemIdentityKey(cooldown);
        const matchesTarget =
          targetIdentityKeys.has(identityKey) ||
          (uniqueTargetFileNames.has(fileName) &&
            identityKey === getFilenameOnlyIdentityKey(fileName));
        const matchesFallback =
          fallbackNames.has(fileName) && identityKey === getFilenameOnlyIdentityKey(fileName);
        if (!sourceNames.has(fileName) && !matchesTarget && !matchesFallback) continue;
        cooldownAtMs = Math.max(
          cooldownAtMs,
          cooldown.disabledAtMs ?? 0,
          cooldown.createdAtMs ?? 0
        );
      }

      return {
        localAtMs,
        inspectionAtMs,
        inspectionBaselinePending: currentInspectionSnapshot === null,
        headerAtMs,
        headerBaselinePending:
          !featureAvailability.checking &&
          featureAvailability.requestMonitoringAvailable &&
          Boolean(featureAvailability.managerServiceBase) &&
          headerSnapshotsLoadedAtMs <= 0,
        actionAtMs,
        actionBaselinePending: managerStorageAvailable && !accountActionCandidatesLoadedRef.current,
        authenticationActionAtMs,
        authenticationActionBaselinePending: false,
        quotaActionAtMs,
        quotaActionBaselinePending: false,
        cooldownAtMs,
        cooldownBaselinePending: managerStorageAvailable && !quotaCooldownsLoadedRef.current,
        fallbackInspectionAtMs: 0,
        fallbackHeaderAtMs: 0,
        fallbackActionAtMs: 0,
        fallbackCooldownAtMs: 0,
        authenticationAtMs,
        rawStatusAtMs,
        rawStatusMessages: Array.from(rawStatusMessages),
        rawStatusCodes: Array.from(rawStatusCodes),
      };
    },
    [
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      files,
      headerSnapshots,
      headerSnapshotsLoadedAtMs,
      managerStorageAvailable,
    ]
  );

  const invalidateCodexCredentialEvidenceForSourceFiles = useCallback(
    (fileNames: string[]): void => {
      const names = new Set(fileNames.map((name) => name.trim()).filter(Boolean));
      if (names.size === 0) return;
      headerSnapshotRequestGenerationRef.current += 1;
      invalidateInspectionSummaryRequest();
      quotaCooldownRequestIdRef.current += 1;
      accountActionCandidatesReqIdRef.current += 1;
      setAccountActionCandidatesLoading(false);
      const matchedFiles = files.filter((file) => names.has(file.name));
      const invalidatedAtMs = Date.now();
      const boundaryEntries: Array<readonly [string, AccountCredentialEvidenceBoundary]> = [
        ...Array.from(
          names,
          (name) =>
            [
              getCredentialEvidenceSourceFileBoundaryKey(name),
              mirrorAccountCredentialEvidenceBoundaryToFallback(
                buildCurrentCredentialEvidenceBoundary({
                  targetFiles: [],
                  sourceFileNames: [name],
                  localAtMs: invalidatedAtMs,
                })
              ),
            ] as const
        ),
        ...matchedFiles.map(
          (file) =>
            [
              getAuthFileSelectionKey(file),
              buildCurrentCredentialEvidenceBoundary({
                targetFiles: [file],
                localAtMs: invalidatedAtMs,
              }),
            ] as const
        ),
      ];
      setCredentialEvidenceBoundaries((current) =>
        upsertAccountCredentialEvidenceBoundaries(current, boundaryEntries)
      );

      const requestKeys = new Set<string>();
      matchedFiles.forEach((file) => {
        if (normalizeAccountProvider(file) !== CODEX_CONFIG.type) return;
        requestKeys.add(CODEX_CONFIG.getStoreKey?.(file) ?? file.name);
        requestKeys.add(file.name);
      });
      requestKeys.forEach((key) => {
        beginAccountQuotaRequest(quotaRequestVersionsRef.current, `${CODEX_CONFIG.type}:${key}`);
      });
      setCodexQuota((current) => {
        let changed = false;
        const next = { ...current };
        Object.entries(current).forEach(([key, state]) => {
          const scopedName = state.authFileName?.trim() ?? '';
          if (!names.has(key) && (!scopedName || !names.has(scopedName)) && !requestKeys.has(key)) {
            return;
          }
          delete next[key];
          changed = true;
        });
        return changed ? next : current;
      });
    },
    [
      buildCurrentCredentialEvidenceBoundary,
      files,
      invalidateInspectionSummaryRequest,
      setCredentialEvidenceBoundaries,
      setCodexQuota,
    ]
  );

  const invalidateCodexCredentialEvidenceForSelectionKeys = useCallback(
    (selectionKeys: string[]): void => {
      const keys = new Set(selectionKeys.filter((key) => key.length > 0));
      if (keys.size === 0) return;
      headerSnapshotRequestGenerationRef.current += 1;
      invalidateInspectionSummaryRequest();
      quotaCooldownRequestIdRef.current += 1;
      accountActionCandidatesReqIdRef.current += 1;
      setAccountActionCandidatesLoading(false);
      const matchedFiles = files.filter((file) => keys.has(getAuthFileSelectionKey(file)));
      const invalidatedAtMs = Date.now();
      const relevantFileNames = new Set(
        Array.from(keys, getAuthFileNameFromSelectionKey)
          .map((name) => name.trim())
          .filter(Boolean)
      );
      matchedFiles.forEach((file) => relevantFileNames.add(file.name));
      const fallbackBoundariesByFileName = new Map(
        Array.from(relevantFileNames, (fileName) => [
          fileName,
          toFallbackAccountCredentialEvidenceBoundary(
            buildCurrentCredentialEvidenceBoundary({
              targetFiles: [],
              fallbackFileNames: [fileName],
              localAtMs: invalidatedAtMs,
            })
          ),
        ])
      );
      const exactBoundariesBySelectionKey = new Map<string, AccountCredentialEvidenceBoundary>();
      const replacementBoundariesByFileName = new Map<string, AccountCredentialEvidenceBoundary>();
      matchedFiles.forEach((file) => {
        const replacementBoundary = mergeAccountCredentialEvidenceBoundaries(
          buildCurrentCredentialEvidenceBoundary({
            targetFiles: [file],
            localAtMs: invalidatedAtMs,
          }),
          fallbackBoundariesByFileName.get(file.name)
        );
        exactBoundariesBySelectionKey.set(getAuthFileSelectionKey(file), replacementBoundary);
        replacementBoundariesByFileName.set(
          file.name,
          mergeAccountCredentialEvidenceBoundaries(
            replacementBoundariesByFileName.get(file.name),
            replacementBoundary
          )
        );
      });
      setCredentialEvidenceBoundaries((current) =>
        upsertAccountCredentialEvidenceBoundaries(
          current,
          Array.from(keys, (key) => {
            const fileName = getAuthFileNameFromSelectionKey(key).trim();
            return [
              key,
              exactBoundariesBySelectionKey.get(key) ??
                replacementBoundariesByFileName.get(fileName) ??
                fallbackBoundariesByFileName.get(fileName) ??
                EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
            ] as const;
          })
        )
      );

      const invalidatedSelectionKeys = new Set(
        matchedFiles.map((file) => getAuthFileSelectionKey(file))
      );
      const invalidatedStoreKeys = new Set(
        matchedFiles.map((file) => CODEX_CONFIG.getStoreKey?.(file) ?? file.name)
      );
      const preservedFiles = files.filter(
        (file) =>
          relevantFileNames.has(file.name) &&
          !invalidatedSelectionKeys.has(getAuthFileSelectionKey(file))
      );
      invalidatedStoreKeys.forEach((storeKey) => {
        beginAccountQuotaRequest(
          quotaRequestVersionsRef.current,
          `${CODEX_CONFIG.type}:${storeKey}`
        );
      });
      setCodexQuota((current) =>
        pruneCodexQuotaStatesForCredentialMutation(current, {
          affectedFileNames: relevantFileNames,
          invalidatedStoreKeys,
          preservedFiles,
        })
      );
    },
    [
      buildCurrentCredentialEvidenceBoundary,
      files,
      invalidateInspectionSummaryRequest,
      setCredentialEvidenceBoundaries,
      setCodexQuota,
    ]
  );

  const invalidateCodexCredentialStatusForSelectionKeys = useCallback(
    (
      selectionKeys: string[],
      options: {
        supersedeActionEvidence?: boolean;
        supersedeAuthenticationActionEvidence?: boolean;
        supersedeQuotaActionEvidence?: boolean;
        supersedeCooldownEvidence?: boolean;
      } = {}
    ): void => {
      const keys = new Set(selectionKeys.filter((key) => key.length > 0));
      if (keys.size === 0) return;
      invalidateInspectionSummaryRequest();
      if (
        options.supersedeActionEvidence ||
        options.supersedeAuthenticationActionEvidence ||
        options.supersedeQuotaActionEvidence
      ) {
        accountActionCandidatesReqIdRef.current += 1;
        setAccountActionCandidatesLoading(false);
      }
      if (options.supersedeCooldownEvidence) {
        quotaCooldownRequestIdRef.current += 1;
      }
      const invalidatedAtMs = Date.now();
      const matchedFiles = files.filter((file) => keys.has(getAuthFileSelectionKey(file)));
      const statusBoundariesBySelectionKey = new Map(
        matchedFiles.map((file) => {
          const currentBoundary = buildCurrentCredentialEvidenceBoundary({
            targetFiles: [file],
            localAtMs: invalidatedAtMs,
          });
          return [
            getAuthFileSelectionKey(file),
            {
              ...currentBoundary,
              headerAtMs: 0,
              headerBaselinePending: false,
              actionAtMs: options.supersedeActionEvidence ? currentBoundary.actionAtMs : 0,
              actionBaselinePending:
                options.supersedeActionEvidence === true &&
                currentBoundary.actionBaselinePending === true,
              authenticationActionAtMs: options.supersedeAuthenticationActionEvidence
                ? currentBoundary.authenticationActionAtMs
                : 0,
              authenticationActionBaselinePending:
                options.supersedeAuthenticationActionEvidence === true &&
                currentBoundary.actionBaselinePending === true,
              quotaActionAtMs: options.supersedeQuotaActionEvidence
                ? currentBoundary.quotaActionAtMs
                : 0,
              quotaActionBaselinePending:
                options.supersedeQuotaActionEvidence === true &&
                currentBoundary.actionBaselinePending === true,
              cooldownAtMs: options.supersedeCooldownEvidence ? currentBoundary.cooldownAtMs : 0,
              cooldownBaselinePending:
                options.supersedeCooldownEvidence === true &&
                currentBoundary.cooldownBaselinePending === true,
              fallbackInspectionAtMs: 0,
              fallbackInspectionBaselinePending: false,
              fallbackHeaderAtMs: 0,
              fallbackHeaderBaselinePending: false,
              fallbackActionAtMs: 0,
              fallbackActionBaselinePending: false,
              fallbackCooldownAtMs: 0,
              fallbackCooldownBaselinePending: false,
            },
          ] as const;
        })
      );
      setCredentialStatusBoundaries((current) => {
        const next = new Map(current);
        keys.forEach((key) => {
          const statusBoundary =
            statusBoundariesBySelectionKey.get(key) ?? EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY;
          next.set(key, {
            ...mergeAccountCredentialEvidenceBoundaries(current.get(key), statusBoundary),
            rawStatusAtMs: statusBoundary.rawStatusAtMs,
            rawStatusMessages: statusBoundary.rawStatusMessages,
            rawStatusCodes: statusBoundary.rawStatusCodes,
          });
        });
        return next;
      });
    },
    [
      buildCurrentCredentialEvidenceBoundary,
      files,
      invalidateInspectionSummaryRequest,
      setCredentialStatusBoundaries,
    ]
  );

  const invalidateProviderCredentialEvidence = useCallback(
    (
      provider: string,
      createdAtMs: number,
      options: {
        credentialFiles?: readonly AuthFileItem[];
        inventoryFiles?: readonly AuthFileItem[];
        supersedeRequests?: boolean;
        scope?: 'provider' | 'credential';
        matchProviders?: readonly string[];
      } = {}
    ): AuthFileItem[] => {
      const normalizedProvider = provider.trim().toLowerCase().replace(/_/g, '-');
      if (!normalizedProvider) return [];
      const allowedProviders = new Set(
        [normalizedProvider, ...(options.matchProviders ?? [])]
          .map((item) => item.trim().toLowerCase().replace(/_/g, '-'))
          .filter(Boolean)
      );
      const scope = options.scope ?? 'provider';
      const credentialFiles = options.credentialFiles ?? files;
      const inventoryFiles = options.inventoryFiles ?? files;
      const supersedeRequests = options.supersedeRequests !== false;
      const targetFiles =
        scope === 'credential' && !options.credentialFiles
          ? []
          : credentialFiles.filter((file) => allowedProviders.has(normalizeAccountProvider(file)));
      if (targetFiles.length === 0) return [];
      const targetSelectionKeys = new Set(targetFiles.map((file) => getAuthFileSelectionKey(file)));
      const preservedFiles =
        scope === 'credential'
          ? inventoryFiles.filter(
              (file) =>
                allowedProviders.has(normalizeAccountProvider(file)) &&
                !targetSelectionKeys.has(getAuthFileSelectionKey(file))
            )
          : [];
      const providerBoundary = buildProviderCredentialMutationBoundary(createdAtMs);
      const rawStatusBoundaryEntries = targetFiles.flatMap((file) => {
        const boundary = buildCredentialMutationRawStatusBoundary(file, createdAtMs);
        return boundary ? ([[getAuthFileSelectionKey(file), boundary]] as const) : [];
      });
      const credentialBoundaryEntries =
        scope === 'credential'
          ? targetFiles.map((file) => [getAuthFileSelectionKey(file), providerBoundary] as const)
          : [];
      const boundaryEntries: Array<readonly [string, AccountCredentialEvidenceBoundary]> = [
        ...(scope === 'provider'
          ? Array.from(allowedProviders).map(
              (allowedProvider) =>
                [
                  getCredentialEvidenceProviderBoundaryKey(allowedProvider),
                  providerBoundary,
                ] as const
            )
          : credentialBoundaryEntries),
        ...rawStatusBoundaryEntries,
      ];
      setCredentialEvidenceBoundaries((current) =>
        upsertAccountCredentialEvidenceBoundaries(current, boundaryEntries)
      );

      if (supersedeRequests && scope === 'provider') {
        headerSnapshotRequestGenerationRef.current += 1;
        invalidateInspectionSummaryRequest();
        accountActionCandidatesReqIdRef.current += 1;
        quotaCooldownRequestIdRef.current += 1;
        setAccountActionCandidatesLoading(false);
      }

      if (normalizedProvider === CODEX_CONFIG.type) {
        const affectedFileNames = new Set(targetFiles.map((file) => file.name));
        const invalidatedStoreKeys = new Set(
          targetFiles.map((file) => CODEX_CONFIG.getStoreKey?.(file) ?? file.name)
        );
        if (supersedeRequests) {
          invalidatedStoreKeys.forEach((storeKey) => {
            beginAccountQuotaRequest(
              quotaRequestVersionsRef.current,
              `${CODEX_CONFIG.type}:${storeKey}`
            );
          });
        }
        setCodexQuota((current) =>
          pruneCodexQuotaStatesForCredentialMutation(current, {
            affectedFileNames,
            invalidatedStoreKeys,
            preservedFiles,
            preserveEvidenceAfterMs: createdAtMs,
          })
        );
        return targetFiles;
      }

      const prune = <
        TState extends {
          authFileName?: string;
          authFileKey?: string;
          fetchedAtMs?: number;
          failedAtMs?: number;
        },
        TData,
      >(
        config: QuotaConfig<TState, TData>,
        setQuota: QuotaSetter<TState>
      ) => {
        if (supersedeRequests) {
          targetFiles.forEach((file) => {
            const storeKey = config.getStoreKey?.(file) ?? file.name;
            beginAccountQuotaRequest(quotaRequestVersionsRef.current, `${config.type}:${storeKey}`);
          });
        }
        setQuota((current) =>
          pruneCredentialQuotaStatesForProviderMutation(
            current,
            targetFiles,
            (file) => config.getStoreKey?.(file) ?? file.name,
            createdAtMs,
            preservedFiles
          )
        );
      };
      switch (normalizedProvider) {
        case CLAUDE_CONFIG.type:
          prune(CLAUDE_CONFIG, setClaudeQuota);
          break;
        case ANTIGRAVITY_CONFIG.type:
          prune(ANTIGRAVITY_CONFIG, setAntigravityQuota);
          break;
        case KIMI_CONFIG.type:
          prune(KIMI_CONFIG, setKimiQuota);
          break;
        case XAI_CONFIG.type:
          prune(XAI_CONFIG, setXaiQuota);
          break;
        default:
          targetFiles.forEach((file) => {
            beginAccountQuotaRequest(
              quotaRequestVersionsRef.current,
              `generic:${getQuotaCredentialStoreKey(file)}`
            );
          });
          setGenericQuota((current) =>
            pruneCredentialQuotaStatesForProviderMutation(
              current,
              targetFiles,
              (file) => getQuotaCredentialStoreKey(file),
              createdAtMs,
              preservedFiles
            )
          );
          break;
      }
      return targetFiles;
    },
    [
      files,
      invalidateInspectionSummaryRequest,
      setAntigravityQuota,
      setClaudeQuota,
      setCredentialEvidenceBoundaries,
      setCodexQuota,
      setGenericQuota,
      setKimiQuota,
      setXaiQuota,
    ]
  );
  invalidateProviderCredentialEvidenceRef.current = invalidateProviderCredentialEvidence;

  const capturePendingInspectionEvidenceBaseline = useCallback(
    (snapshot: CredentialInspectionSnapshot): void => {
      const index = buildAccountCredentialEvidenceBaselineIndex(
        files,
        snapshot.results.map((result) => ({
          fileName: result.fileName,
          identityKey: getAuthFileCodexInspectionKeyForIdentity({
            fileName: result.fileName,
            runtimeId: result.runtimeId,
            provider: result.provider,
            authIndex: result.authIndex,
            accountId: result.accountId,
            accountSnapshot: result.accountSnapshot,
          }),
          atMs: result.createdAtMs,
        })),
        snapshot.completedAtMs
      );
      const capture = (current: Map<string, AccountCredentialEvidenceBoundary>) =>
        capturePendingAccountCredentialEvidenceBaseline(current, 'inspection', index);
      setCredentialEvidenceBoundaries(capture);
      setCredentialStatusBoundaries(capture);
    },
    [files, setCredentialEvidenceBoundaries, setCredentialStatusBoundaries]
  );
  capturePendingInspectionEvidenceBaselineRef.current = capturePendingInspectionEvidenceBaseline;

  const capturePendingHeaderEvidenceBaseline = useCallback(
    (response: UsageHeaderSnapshotsResponse): void => {
      const baseIndex = buildAccountCredentialEvidenceBaselineIndex(
        files,
        response.items.map((item) => {
          const fileName = item.auth_file_snapshot?.trim() ?? '';
          return {
            fileName,
            identityKey: getAuthFileCodexInspectionKeyForIdentity({
              fileName,
              provider: item.auth_provider_snapshot,
              authIndex: item.auth_index,
              accountSnapshot: item.account_snapshot,
            }),
            atMs: item.timestamp_ms,
          };
        }),
        Math.max(response.generated_at_ms, response.to_ms)
      );
      const exactBySelectionKey = new Map(baseIndex.exactBySelectionKey);
      const lookup = buildUsageHeaderSnapshotLookup(response.items);
      files.forEach((file) => {
        const item = getHighConfidenceUsageHeaderSnapshotForAuthFile(lookup, file);
        if (!item) return;
        updateCredentialEvidenceTimestamp(
          exactBySelectionKey,
          getAuthFileSelectionKey(file),
          item.timestamp_ms
        );
      });
      const index = { ...baseIndex, exactBySelectionKey };
      const capture = (current: Map<string, AccountCredentialEvidenceBoundary>) =>
        capturePendingAccountCredentialEvidenceBaseline(current, 'header', index);
      setCredentialEvidenceBoundaries(capture);
      setCredentialStatusBoundaries(capture);
    },
    [files, setCredentialEvidenceBoundaries, setCredentialStatusBoundaries]
  );
  capturePendingHeaderEvidenceBaselineRef.current = capturePendingHeaderEvidenceBaseline;

  const capturePendingActionEvidenceBaseline = useCallback(
    (items: readonly AccountActionCandidate[]): void => {
      const toTimestampItems = (source: readonly AccountActionCandidate[]) =>
        source.map((item) => ({
          fileName: item.authFileName,
          identityKey: getAccountOperationalItemIdentityKey(item),
          atMs: Math.max(item.updatedAtMs, item.lastSeenAtMs, item.createdAtMs),
        }));
      const index = buildAccountCredentialEvidenceBaselineIndex(files, toTimestampItems(items));
      const authenticationIndex = buildAccountCredentialEvidenceBaselineIndex(
        files,
        toTimestampItems(
          items.filter((item) =>
            ['reauth', 'delete'].includes(item.actionType.trim().toLowerCase())
          )
        )
      );
      const quotaIndex = buildAccountCredentialEvidenceBaselineIndex(
        files,
        toTimestampItems(
          items.filter((item) =>
            ['disable', 'enable'].includes(item.actionType.trim().toLowerCase())
          )
        )
      );
      const capture = (current: Map<string, AccountCredentialEvidenceBoundary>) =>
        capturePendingAccountCredentialEvidenceBaseline(current, 'action', index);
      setCredentialEvidenceBoundaries(capture);
      setCredentialStatusBoundaries((current) => {
        const captured = capture(current);
        let next: Map<string, AccountCredentialEvidenceBoundary> | null = null;
        captured.forEach((boundary, key) => {
          if (
            boundary.authenticationActionBaselinePending !== true &&
            boundary.quotaActionBaselinePending !== true
          ) {
            return;
          }
          const updated = { ...boundary };
          if (boundary.authenticationActionBaselinePending === true) {
            const baseline = resolveAccountCredentialEvidenceBaseline(key, authenticationIndex);
            updated.authenticationActionAtMs = Math.max(
              updated.authenticationActionAtMs,
              baseline.atMs,
              baseline.fallbackAtMs
            );
            updated.authenticationActionBaselinePending = false;
          }
          if (boundary.quotaActionBaselinePending === true) {
            const baseline = resolveAccountCredentialEvidenceBaseline(key, quotaIndex);
            updated.quotaActionAtMs = Math.max(
              updated.quotaActionAtMs,
              baseline.atMs,
              baseline.fallbackAtMs
            );
            updated.quotaActionBaselinePending = false;
          }
          if (!next) next = new Map(captured);
          next.set(key, updated);
        });
        return next ?? captured;
      });
    },
    [files, setCredentialEvidenceBoundaries, setCredentialStatusBoundaries]
  );
  capturePendingActionEvidenceBaselineRef.current = capturePendingActionEvidenceBaseline;

  const capturePendingCooldownEvidenceBaseline = useCallback(
    (items: readonly QuotaCooldownInfo[]): void => {
      const index = buildAccountCredentialEvidenceBaselineIndex(
        files,
        items.map((item) => ({
          fileName: item.authFileName,
          identityKey: getAccountOperationalItemIdentityKey(item),
          atMs: Math.max(item.disabledAtMs ?? 0, item.createdAtMs ?? 0),
        }))
      );
      const capture = (current: Map<string, AccountCredentialEvidenceBoundary>) =>
        capturePendingAccountCredentialEvidenceBaseline(current, 'cooldown', index);
      setCredentialEvidenceBoundaries(capture);
      setCredentialStatusBoundaries(capture);
    },
    [files, setCredentialEvidenceBoundaries, setCredentialStatusBoundaries]
  );
  capturePendingCooldownEvidenceBaselineRef.current = capturePendingCooldownEvidenceBaseline;

  useLayoutEffect(() => {
    if (inspectionSnapshot) capturePendingInspectionEvidenceBaseline(inspectionSnapshot);
  }, [capturePendingInspectionEvidenceBaseline, inspectionSnapshot]);

  credentialMutationHandlerRef.current = (mutation) => {
    if (mutation.kind === 'source-files-changed') {
      invalidateCodexCredentialEvidenceForSourceFiles(mutation.fileNames);
      return;
    }
    if (mutation.kind === 'credential-refreshed') {
      invalidateCodexCredentialEvidenceForSelectionKeys(mutation.selectionKeys);
      publishAccountCredentialMutationRevision({
        connectionFingerprint,
        provider: 'codex',
        kind: 'credential',
        credentialIdentity: mutation.selectionKeys[0],
      });
      return;
    }
    invalidateCodexCredentialStatusForSelectionKeys(mutation.selectionKeys);
  };

  const invalidateCodexCredentialEvidenceForMatchedFile = useCallback(
    (
      baseline: AccountDirectReauthBaseline,
      matchedFile: AuthFileItem,
      inventoryFiles: readonly AuthFileItem[],
      options: { authenticationAtMs?: number; invalidatedAtMs?: number } = {}
    ): CodexCredentialEvidenceInvalidation => {
      headerSnapshotRequestGenerationRef.current += 1;
      invalidateInspectionSummaryRequest();
      quotaCooldownRequestIdRef.current += 1;
      accountActionCandidatesReqIdRef.current += 1;
      setAccountActionCandidatesLoading(false);
      const selectionKey = getAuthFileSelectionKey(matchedFile);
      const boundaryKeys = [
        selectionKey,
        getCredentialEvidenceUniqueFileNameBoundaryKey(matchedFile.name),
      ];
      const invalidatedAtMs = options.invalidatedAtMs ?? Date.now();
      const authenticationAtMs = options.authenticationAtMs ?? 0;
      const canUseCredentialAuthenticationFallback =
        inventoryFiles.filter((file) => file.name === matchedFile.name).length === 1;
      const selectionBoundary = keepAuthenticationRecoveryBoundary(
        buildCurrentCredentialEvidenceBoundary({
          targetFiles: [matchedFile],
          inventoryFiles,
          localAtMs: invalidatedAtMs,
          authenticationAtMs,
        })
      );
      const uniqueFileNameEvidence = buildCurrentCredentialEvidenceBoundary({
        targetFiles: [],
        inventoryFiles,
        fallbackFileNames: [matchedFile.name],
        localAtMs: invalidatedAtMs,
        authenticationAtMs: canUseCredentialAuthenticationFallback ? authenticationAtMs : 0,
      });
      const uniqueFileNameBoundary =
        toFallbackAccountCredentialEvidenceBoundary(uniqueFileNameEvidence);
      setCredentialEvidenceBoundaries((current) =>
        upsertAccountCredentialEvidenceBoundaries(current, [
          [boundaryKeys[0], selectionBoundary],
          [boundaryKeys[1], uniqueFileNameBoundary],
        ])
      );

      const storeKey = CODEX_CONFIG.getStoreKey?.(matchedFile) ?? matchedFile.name;
      const previousStoreKey = getBaselineCodexQuotaStoreKey(baseline);
      new Set([previousStoreKey, storeKey]).forEach((key) => {
        if (key) {
          beginAccountQuotaRequest(quotaRequestVersionsRef.current, `${CODEX_CONFIG.type}:${key}`);
        }
      });
      const preservedFiles = inventoryFiles.filter((file) => file.name === matchedFile.name);
      setCodexQuota((current) => {
        const migrated = migrateConfirmedReauthCodexQuotaState(current, {
          baseline,
          confirmedFile: matchedFile,
          inventoryFiles,
          authenticationAtMs,
        });
        const sanitized = Object.entries(migrated).reduce<Record<string, CodexQuotaState>>(
          (next, [key, state]) => {
            if (
              authenticationAtMs <= 0 ||
              getAuthFileScopedCodexQuota(matchedFile, state) !== state
            ) {
              next[key] = state;
              return next;
            }
            next[key] =
              sanitizeSupersededAuthQuotaState(state, authenticationAtMs, {
                allowUnknownFailureTimestamp: true,
              }) ?? state;
            return next;
          },
          {}
        );
        return pruneCodexQuotaStatesForCredentialMutation(sanitized, {
          affectedFileNames: new Set([matchedFile.name]),
          preservedFiles,
        });
      });
      return { file: matchedFile, invalidatedAtMs };
    },
    [
      buildCurrentCredentialEvidenceBoundary,
      invalidateInspectionSummaryRequest,
      setCredentialEvidenceBoundaries,
      setCodexQuota,
    ]
  );

  const captureReloadedCodexOperationalEvidence = useCallback(
    (
      invalidation: CodexCredentialEvidenceInvalidation | null,
      inventoryFiles: readonly AuthFileItem[] = files
    ): void => {
      if (!invalidation) return;
      const { file, invalidatedAtMs } = invalidation;
      const actionCandidateItems = accountActionCandidatesRef.current;
      const quotaCooldownItems = Array.from(quotaCooldownsRef.current.values());
      const exactEvidence = buildCurrentCredentialEvidenceBoundary({
        targetFiles: [file],
        inventoryFiles,
        localAtMs: invalidatedAtMs,
        actionCandidateItems,
        quotaCooldownItems,
      });
      const fallbackEvidence = buildCurrentCredentialEvidenceBoundary({
        targetFiles: [],
        inventoryFiles,
        fallbackFileNames: [file.name],
        localAtMs: invalidatedAtMs,
        actionCandidateItems,
        quotaCooldownItems,
      });
      const exactBoundary: AccountCredentialEvidenceBoundary = {
        ...EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
        actionAtMs: exactEvidence.actionAtMs,
        cooldownAtMs: exactEvidence.cooldownAtMs,
      };
      const fallbackBoundary: AccountCredentialEvidenceBoundary = {
        ...EMPTY_ACCOUNT_CREDENTIAL_EVIDENCE_BOUNDARY,
        fallbackActionAtMs: fallbackEvidence.actionAtMs,
        fallbackCooldownAtMs: fallbackEvidence.cooldownAtMs,
      };
      setCredentialEvidenceBoundaries((current) =>
        upsertAccountCredentialEvidenceBoundaries(current, [
          [getAuthFileSelectionKey(file), exactBoundary],
          [getCredentialEvidenceUniqueFileNameBoundaryKey(file.name), fallbackBoundary],
        ])
      );
    },
    [buildCurrentCredentialEvidenceBoundary, files, setCredentialEvidenceBoundaries]
  );

  const completeConfirmedAccountDirectReauth = useCallback(
    (
      baseline: AccountDirectReauthBaseline,
      confirmedFile: AuthFileItem,
      inventoryFiles: readonly AuthFileItem[],
      pendingId?: string
    ): void => {
      const completedAtMs = Date.now();
      if (baseline.resultKeys.length > 0) {
        recordCompletedAccountReauthSession({
          connectionFingerprint,
          oauthProvider: 'codex',
          resultKeys: baseline.resultKeys,
          completedAtMs,
        });
        setSuppressedInspectionResultKeys((current) => {
          const next = new Set(current);
          baseline.resultKeys.forEach((key) => next.add(key));
          return next;
        });
      }
      if (pendingId) acknowledgePendingAccountDirectReauths([pendingId]);
      const invalidation = invalidateCodexCredentialEvidenceForMatchedFile(
        baseline,
        confirmedFile,
        inventoryFiles,
        { authenticationAtMs: completedAtMs, invalidatedAtMs: completedAtMs }
      );
      captureReloadedCodexOperationalEvidence(invalidation, inventoryFiles);
      publishAccountCredentialMutationRevision({
        connectionFingerprint,
        provider: 'codex',
        kind: 'reauth',
        credentialIdentity: getAuthFileSelectionKey(confirmedFile),
      });
    },
    [
      captureReloadedCodexOperationalEvidence,
      connectionFingerprint,
      invalidateCodexCredentialEvidenceForMatchedFile,
    ]
  );

  const reconcilePendingAccountDirectReauthsWithRetry = useCallback(
    async (
      pendingItems: readonly PendingAccountDirectReauth[],
      options: { reload?: boolean } = {}
    ): Promise<AccountDirectReauthReconciliationBatch | null> => {
      if (pendingItems.length === 0) return { files, reconciliations: new Map() };
      const synchronizationScopeKey = credentialEvidenceScopeKey;
      let firstAttempt = true;
      const retry = await runCredentialVisibilityRetry<AuthFileItem[]>({
        load: async () => {
          const loadedFiles =
            firstAttempt && options.reload === false
              ? files
              : firstAttempt
                ? await reloadInspectionCredentialArtifacts({ requireSuccessfulReload: true })
                : await loadFiles({ throwOnError: true });
          firstAttempt = false;
          if (!loadedFiles) throw new Error(t('notification.refresh_failed'));
          return loadedFiles;
        },
        isUnconfirmed: (loadedFiles) =>
          pendingItems.some(
            (pending) =>
              Boolean(pending.target.accountId) &&
              reconcileAccountDirectReauth(pending, loadedFiles).status === 'unconfirmed'
          ),
        isActive: () =>
          isMountedRef.current &&
          activeCredentialEvidenceScopeKeyRef.current === synchronizationScopeKey,
      });
      if (
        retry.cancelled ||
        !isMountedRef.current ||
        activeCredentialEvidenceScopeKeyRef.current !== synchronizationScopeKey
      ) {
        return null;
      }
      if (retry.error) {
        throw retry.error;
      }
      const reconciliations = new Map<string, AccountDirectReauthReconciliation>();
      pendingItems.forEach((pending) => {
        reconciliations.set(
          pending.id,
          retry.value
            ? reconcileAccountDirectReauth(pending, retry.value)
            : { status: 'unconfirmed' }
        );
      });
      return { files: retry.value ?? files, reconciliations };
    },
    [credentialEvidenceScopeKey, files, loadFiles, reloadInspectionCredentialArtifacts, t]
  );

  const synchronizePendingAccountDirectReauths = useCallback(
    async (options: { reload?: boolean } = {}): Promise<boolean> => {
      const pendingItems = listPendingAccountDirectReauths(connectionFingerprint);
      if (pendingItems.length === 0) return false;
      const synchronizationScopeKey = credentialEvidenceScopeKey;
      const existing = directReauthSynchronizationsRef.current.get(synchronizationScopeKey);
      if (existing) return existing;

      const synchronization = (async () => {
        try {
          const reconciliationBatch = await reconcilePendingAccountDirectReauthsWithRetry(
            pendingItems,
            options
          );
          if (!reconciliationBatch) return false;

          let synchronized = false;
          pendingItems.forEach((pending) => {
            const reconciliation = reconciliationBatch.reconciliations.get(pending.id) ?? {
              status: 'unconfirmed',
            };
            if (reconciliation.status === 'confirmed') {
              completeConfirmedAccountDirectReauth(
                pending,
                reconciliation.file,
                reconciliationBatch.files,
                pending.id
              );
              synchronized = true;
              return;
            }
            if (
              reconciliation.status === 'identity-changed' ||
              reconciliation.status === 'ambiguous'
            ) {
              acknowledgePendingAccountDirectReauths([pending.id]);
              showNotification(
                t(
                  reconciliation.status === 'identity-changed'
                    ? 'codex_reauth.identity_changed'
                    : 'codex_reauth.identity_ambiguous'
                ),
                'warning'
              );
            }
          });
          return synchronized;
        } catch {
          return false;
        } finally {
          directReauthSynchronizationsRef.current.delete(synchronizationScopeKey);
        }
      })();
      directReauthSynchronizationsRef.current.set(synchronizationScopeKey, synchronization);
      return synchronization;
    },
    [
      completeConfirmedAccountDirectReauth,
      connectionFingerprint,
      credentialEvidenceScopeKey,
      reconcilePendingAccountDirectReauthsWithRetry,
      showNotification,
      t,
    ]
  );
  synchronizePendingAccountDirectReauthsRef.current = synchronizePendingAccountDirectReauths;

  const handleCodexReauthSuccess = useCallback(async () => {
    const baseline = codexReauthBaselineRef.current;
    if (!baseline) throw new Error(t('notification.refresh_failed'));
    const pending = recordPendingAccountDirectReauth({ connectionFingerprint, baseline });
    if (!pending) throw new Error(t('notification.refresh_failed'));
    const reconciliationBatch = await reconcilePendingAccountDirectReauthsWithRetry([pending], {
      reload: true,
    });
    if (!reconciliationBatch) return;
    const reconciliation =
      reconciliationBatch.reconciliations.get(pending.id) ?? ({ status: 'unconfirmed' } as const);
    if (reconciliation.status === 'confirmed') {
      completeConfirmedAccountDirectReauth(
        pending,
        reconciliation.file,
        reconciliationBatch.files,
        pending.id
      );
      return;
    }
    if (reconciliation.status !== 'unconfirmed') {
      acknowledgePendingAccountDirectReauths([pending.id]);
    }
    const code =
      reconciliation.status === 'identity-changed'
        ? 'identity_changed'
        : reconciliation.status === 'ambiguous'
          ? 'identity_ambiguous'
          : 'identity_unconfirmed';
    throw new CodexReauthReconciliationError(code, t(`codex_reauth.${code}`));
  }, [
    completeConfirmedAccountDirectReauth,
    connectionFingerprint,
    reconcilePendingAccountDirectReauthsWithRetry,
    t,
  ]);


  const accountHistoryIdentityByRowKey = useMemo(
    () =>
      new Map(
        files.map((file) => [
          getAuthFileSelectionKey(file),
          JSON.stringify(resolveCredentialIdentity(file)),
        ])
      ),
    [files]
  );
  const verifiedAccountHistoryByRowKey = useMemo(() => {
    const current = new Map<string, MonitoringAccountHistoryItem>();
    accountHistoryByRowKey.forEach((scoped, selectionKey) => {
      if (scoped.identitySignature === accountHistoryIdentityByRowKey.get(selectionKey)) {
        current.set(selectionKey, scoped.item);
      }
    });
    return current;
  }, [accountHistoryByRowKey, accountHistoryIdentityByRowKey]);
  const requestEvidenceBySelectionKey = useMemo(() => {
    const evidenceMap = new Map<string, AccountRequestEvidenceInput>();
    verifiedAccountHistoryByRowKey.forEach((history, selectionKey) => {
      evidenceMap.set(selectionKey, {
        latestRequest: history.latest_request ?? null,
        recentRequests: history.recent_requests ?? [],
      });
    });
    return evidenceMap;
  }, [verifiedAccountHistoryByRowKey]);
  const headerSnapshotLookup = useMemo(
    () => buildUsageHeaderSnapshotLookup(headerSnapshots),
    [headerSnapshots]
  );
  const credentialEvidenceBoundariesBySelectionKey = useMemo(() => {
    const boundaries = new Map<string, AccountCredentialEvidenceBoundary>();
    files.forEach((file) => {
      boundaries.set(
        getAuthFileSelectionKey(file),
        getCredentialEvidenceBoundaryForFile(
          file,
          credentialEvidenceBoundaries,
          credentialFileNameCounts
        )
      );
    });
    return boundaries;
  }, [credentialEvidenceBoundaries, credentialFileNameCounts, files]);
  const effectiveInspectionResults = useMemo(
    () =>
      filterSuppressedAccountInspectionResults(inspectionResults, suppressedInspectionResultKeys),
    [inspectionResults, suppressedInspectionResultKeys]
  );
  const accountInspectionBySelectionKey = useMemo(
    () =>
      buildAccountInspectionBySelectionKey(
        files,
        effectiveInspectionResults,
        credentialEvidenceBoundariesBySelectionKey
      ),
    [credentialEvidenceBoundariesBySelectionKey, effectiveInspectionResults, files]
  );
  const getActiveCodexQuota = useCallback(
    (file: AuthFileItem): CodexQuotaState | undefined => {
      if (normalizeAccountProvider(file) !== CODEX_CONFIG.type) return undefined;
      const storeKey = CODEX_CONFIG.getStoreKey?.(file) ?? file.name;
      return (
        getAuthFileScopedCodexQuota(file, codexQuota[storeKey]) ??
        getAuthFileScopedCodexQuota(file, codexQuota[file.name])
      );
    },
    [codexQuota]
  );
  const getCredentialEvidenceBoundary = useCallback(
    (file: AuthFileItem): AccountCredentialEvidenceBoundary =>
      getCredentialEvidenceBoundaryForFile(
        file,
        credentialEvidenceBoundaries,
        credentialFileNameCounts
      ),
    [credentialEvidenceBoundaries, credentialFileNameCounts]
  );
  const getFreshCodexHeaderSnapshot = useCallback(
    (file: AuthFileItem): UsageHeaderSnapshot | undefined => {
      const headerSnapshot = getHighConfidenceUsageHeaderSnapshotForAuthFile(
        headerSnapshotLookup,
        file
      );
      if (isUsageHeaderQuotaSnapshotExpired(headerSnapshot, headerSnapshotGeneratedAtMs)) {
        return undefined;
      }
      const evidenceBoundary = getCredentialEvidenceBoundary(file);
      const usesFileNameFallback =
        normalizeAuthIndex(file['auth_index'] ?? file.authIndex) === null;
      if (
        evidenceBoundary.headerBaselinePending === true ||
        (usesFileNameFallback && evidenceBoundary.fallbackHeaderBaselinePending === true)
      ) {
        return undefined;
      }
      const headerBoundaryAtMs = Math.max(
        evidenceBoundary.headerAtMs,
        usesFileNameFallback ? evidenceBoundary.fallbackHeaderAtMs : 0
      );
      if (!headerSnapshot || headerSnapshot.timestamp_ms <= headerBoundaryAtMs) {
        return undefined;
      }
      const credentialRefreshAtMs = readAuthFileCredentialRefreshAtMs(file) ?? 0;
      if (
        credentialRefreshAtMs > 0 &&
        headerSnapshot.timestamp_ms <= credentialRefreshAtMs &&
        isObservedCodexAuthenticationError(
          getHeaderSnapshotErrorKind(headerSnapshot),
          getHeaderSnapshotErrorCode(headerSnapshot)
        )
      ) {
        return sanitizeSupersededAuthHeaderSnapshot(headerSnapshot, credentialRefreshAtMs);
      }
      return headerSnapshot;
    },
    [getCredentialEvidenceBoundary, headerSnapshotGeneratedAtMs, headerSnapshotLookup]
  );
  const getLatestPositiveRequestAtMs = useCallback(
    (file: AuthFileItem): number | null => {
      const selectionKey = getAuthFileSelectionKey(file);
      const requestEvidence = resolveAccountRequestHealthEvidence(
        requestEvidenceBySelectionKey.get(selectionKey)
      );
      const requestCredentialEvidence = getAccountRequestCredentialEvidence(requestEvidence);
      if (requestCredentialEvidence?.direction !== 'positive') return null;
      if (requestCredentialEvidence.kind === 'success') {
        const availabilityBoundaryAtMs = getAccountAvailabilityBoundaryAtMs(
          file,
          getCredentialEvidenceBoundary(file),
          credentialStatusBoundaries.get(selectionKey)
        );
        if (requestCredentialEvidence.request.timestamp_ms <= availabilityBoundaryAtMs) {
          return null;
        }
      }
      return requestCredentialEvidence.request.timestamp_ms;
    },
    [credentialStatusBoundaries, getCredentialEvidenceBoundary, requestEvidenceBySelectionKey]
  );
  const filteredQuotaSnapshotWindowsByRowKey = useMemo(() => {
    void catalogPlugins;
    if (quotaSnapshotWindowsByRowKey.size === 0) return quotaSnapshotWindowsByRowKey;
    const fileBySelectionKey = new Map<string, AuthFileItem>();
    files.forEach((file) => {
      fileBySelectionKey.set(getAuthFileSelectionKey(file), file);
    });
    const next = new Map<string, AccountQuotaSnapshotWindow[]>();
    quotaSnapshotWindowsByRowKey.forEach((windows, rowKey) => {
      const file = fileBySelectionKey.get(rowKey);
      if (!file) {
        next.set(rowKey, windows);
        return;
      }
      const capability = resolveCredentialQuotaCapability(file);
      const provider =
        (capability.supported ? capability.provider : '') ||
        (typeof file.provider === 'string' && file.provider.trim()) ||
        (typeof file.type === 'string' && file.type.trim()) ||
        '';
      next.set(
        rowKey,
        filterPersistedAccountQuotaSnapshotsForRow({ provider, raw: file }, windows)
      );
    });
    return next;
  }, [catalogPlugins, files, quotaSnapshotWindowsByRowKey]);
  const persistedQuotaAuthAtMsByRowKeyRef = useRef<Map<string, number>>(new Map());
  const persistedQuotaAuthAtMsByRowKey = useMemo(() => {
    const prev = persistedQuotaAuthAtMsByRowKeyRef.current;
    const next = new Map<string, number>();
    filteredQuotaSnapshotWindowsByRowKey.forEach((windows, rowKey) => {
      const confirmedAtMs = getConfirmedApiQueryQuotaSnapshotAtMs(windows);
      if (confirmedAtMs > 0) {
        next.set(rowKey, confirmedAtMs);
      }
    });
    if (next.size === prev.size) {
      let same = true;
      for (const [key, value] of next.entries()) {
        if (prev.get(key) !== value) {
          same = false;
          break;
        }
      }
      if (same) {
        return prev;
      }
    }
    persistedQuotaAuthAtMsByRowKeyRef.current = next;
    return next;
  }, [filteredQuotaSnapshotWindowsByRowKey]);
  const getDatedAuthProofAtMs = useCallback(
    (file: AuthFileItem): number =>
      Math.max(
        persistedQuotaAuthAtMsByRowKey.get(getAuthFileSelectionKey(file)) ?? 0,
        readAuthFileVerifiedAuthAtMs(file) ?? 0
      ),
    [persistedQuotaAuthAtMsByRowKey]
  );
  const getEffectiveCodexHeaderSnapshot = useCallback(
    (file: AuthFileItem): UsageHeaderSnapshot | undefined => {
      const selectionKey = getAuthFileSelectionKey(file);
      const authenticationBoundaryAtMs = Math.max(
        getCredentialEvidenceBoundary(file).authenticationAtMs,
        credentialStatusBoundaries.get(selectionKey)?.authenticationAtMs ?? 0
      );
      const baseAuthenticationAtMs = Math.max(
        getAccountCredentialEvidenceCutoffs({
          providerQuota: getActiveCodexQuota(file),
          inspection: accountInspectionBySelectionKey.get(selectionKey),
          authenticationBoundaryAtMs,
          credentialRefreshAtMs: readAuthFileCredentialRefreshAtMs(file) ?? 0,
        }).authenticationAtMs,
        getLatestPositiveRequestAtMs(file) ?? 0
      );
      const baseSnapshot = sanitizeSupersededAuthHeaderSnapshot(
        getFreshCodexHeaderSnapshot(file),
        baseAuthenticationAtMs > 0 ? baseAuthenticationAtMs : undefined
      );
      if (!baseSnapshot) return undefined;
      const datedAuthProofAtMs = getDatedAuthProofAtMs(file);
      const effectiveDatedAuthProofAtMs =
        datedAuthProofAtMs > 0 &&
        (authenticationBoundaryAtMs <= 0 || datedAuthProofAtMs > authenticationBoundaryAtMs)
          ? datedAuthProofAtMs
          : 0;
      if (
        effectiveDatedAuthProofAtMs > 0 &&
        baseSnapshot.timestamp_ms <= effectiveDatedAuthProofAtMs &&
        (Boolean(baseSnapshot.response_metadata?.errors?.authorization_error?.trim()) ||
          isObservedCodexAuthenticationError(
            getHeaderSnapshotErrorKind(baseSnapshot),
            getHeaderSnapshotErrorCode(baseSnapshot)
          ))
      ) {
        return undefined;
      }
      return baseSnapshot;
    },
    [
      accountInspectionBySelectionKey,
      credentialStatusBoundaries,
      getActiveCodexQuota,
      getCredentialEvidenceBoundary,
      getDatedAuthProofAtMs,
      getFreshCodexHeaderSnapshot,
      getLatestPositiveRequestAtMs,
    ]
  );
  const getDisplayCodexHeaderSnapshot = useCallback(
    (file: AuthFileItem): UsageHeaderSnapshot | undefined => {
      const activeQuota = getActiveCodexQuota(file);
      return getFreshAuthFileCodexStatusSources(
        file,
        activeQuota,
        undefined,
        getEffectiveCodexHeaderSnapshot(file),
        getLatestPositiveRequestAtMs(file),
        headerSnapshotGeneratedAtMs
      ).headerSnapshot;
    },
    [
      getActiveCodexQuota,
      getEffectiveCodexHeaderSnapshot,
      getLatestPositiveRequestAtMs,
      headerSnapshotGeneratedAtMs,
    ]
  );
  const getFreshCodexHeaderQuota = useCallback(
    (file: AuthFileItem): CodexQuotaState | undefined =>
      buildObservedCodexQuotaState(
        file,
        getDisplayCodexHeaderSnapshot(file),
        t,
        headerSnapshotGeneratedAtMs
      ),
    [getDisplayCodexHeaderSnapshot, headerSnapshotGeneratedAtMs, t]
  );
  const getDisplayCodexQuota = useCallback(
    (file: AuthFileItem): CodexQuotaState | undefined => {
      if (normalizeAccountProvider(file) !== CODEX_CONFIG.type) return undefined;
      const selectionKey = getAuthFileSelectionKey(file);
      const headerQuota = getFreshCodexHeaderQuota(file);
      const inspection = accountInspectionBySelectionKey.get(selectionKey);
      const inspectionQuota = buildInspectionCodexQuotaState(
        file,
        inspection
          ? stripSupersededAccountInspectionStatus(
              inspection,
              credentialStatusBoundaries.get(selectionKey)?.inspectionAtMs ?? 0
            )
          : undefined
      );
      const boundary = getCredentialEvidenceBoundary(file);
      const authenticationBoundaryAtMs = Math.max(
        boundary.authenticationAtMs,
        credentialStatusBoundaries.get(selectionKey)?.authenticationAtMs ?? 0
      );
      const providerQuota = getActiveCodexQuota(file);
      const credentialRefreshAtMs = readAuthFileCredentialRefreshAtMs(file) ?? 0;
      const datedAuthProofAtMs = getDatedAuthProofAtMs(file);
      const reconciled = reconcileCodexQuotaEvidence({
        providerQuota,
        headerQuota,
        inspectionQuota,
        authenticationBoundaryAtMs,
        credentialRefreshAtMs,
        datedAuthProofAtMs,
      });
      return (
        reconciled ??
        (boundary.localAtMs > 0 ||
        boundary.inspectionAtMs > 0 ||
        boundary.headerAtMs > 0 ||
        authenticationBoundaryAtMs > 0 ||
        (providerQuota?.status === 'error' &&
          (credentialRefreshAtMs > 0 || datedAuthProofAtMs > 0))
          ? { status: 'idle', windows: [] }
          : undefined)
      );
    },
    [
      accountInspectionBySelectionKey,
      credentialStatusBoundaries,
      getActiveCodexQuota,
      getCredentialEvidenceBoundary,
      getFreshCodexHeaderQuota,
      getDatedAuthProofAtMs,
    ]
  );
  const getDisplayCodexResetEvidenceQuota = useCallback(
    (row: AccountRow): CodexQuotaState | undefined =>
      mergeCodexResetCreditsFromQuotaSnapshots(
        getDisplayCodexQuota(row.raw),
        quotaSnapshotWindowsByRowKey.get(row.selectionKey) ?? []
      ),
    [getDisplayCodexQuota, quotaSnapshotWindowsByRowKey]
  );
  const getQuotaSnapshotObservation = useCallback(
    (row: AccountRow): AccountQuotaSnapshotObservationInput | undefined => {
      let fetchedAtMs: number | undefined;
      let inventoryMode: AccountQuotaSnapshotObservationInput['inventory_mode'] = 'complete';
      let inventoryScopeKey: string | undefined;
      switch (row.provider) {
        case CODEX_CONFIG.type: {
          const state = getActiveCodexQuota(row.raw);
          if (
            state?.status === 'success' &&
            (getCodexQuotaEvidenceAtMs(state) ?? 0) >
              getCredentialEvidenceBoundary(row.raw).localAtMs &&
            (state.quotaInventoryObserved === true || state.windows.length > 0)
          ) {
            fetchedAtMs = state.fetchedAtMs;
            if (state.quotaInventoryObserved !== true) inventoryMode = 'partial';
            break;
          }
          break;
        }
        case CLAUDE_CONFIG.type: {
          const state = getCredentialScopedQuotaState(baseQuotaStores.claudeQuota, row.raw);
          if (
            state?.status === 'success' &&
            (state.quotaInventoryObserved === true || state.windows.length > 0)
          ) {
            fetchedAtMs = state.fetchedAtMs;
            if (state.quotaInventoryObserved !== true) inventoryMode = 'partial';
          }
          break;
        }
        case ANTIGRAVITY_CONFIG.type: {
          const state = getCredentialScopedQuotaState(baseQuotaStores.antigravityQuota, row.raw);
          if (
            state?.status === 'success' &&
            (state.quotaInventoryObserved === true || state.groups.length > 0)
          ) {
            fetchedAtMs = state.fetchedAtMs;
            if (state.quotaInventoryObserved !== true) inventoryMode = 'partial';
          }
          break;
        }
        case KIMI_CONFIG.type: {
          const state = getCredentialScopedQuotaState(baseQuotaStores.kimiQuota, row.raw);
          if (
            state?.status === 'success' &&
            (state.quotaInventoryObserved === true || state.rows.length > 0)
          ) {
            fetchedAtMs = state.fetchedAtMs;
            if (state.quotaInventoryObserved !== true) inventoryMode = 'partial';
          }
          break;
        }
        case XAI_CONFIG.type: {
          const state = getCredentialScopedQuotaState(baseQuotaStores.xaiQuota, row.raw);
          if (state?.status === 'success' && state.billing && !state.billing.officialApiHealth) {
            fetchedAtMs = state.fetchedAtMs;
            if (state.billing.partial !== false) inventoryMode = 'partial';
          }
          break;
        }
        default: {
          const state = getScopedGenericQuotaState(baseQuotaStores.genericQuota ?? {}, row.raw);
          return resolveGenericQuotaSnapshotObservation(row, state);
        }
      }
      if (typeof fetchedAtMs !== 'number' || !Number.isFinite(fetchedAtMs) || fetchedAtMs <= 0) {
        return undefined;
      }
      return {
        source: 'api_query',
        source_observation_id: `accounts-provider-query:${Math.trunc(fetchedAtMs)}`,
        observed_at_ms: Math.trunc(fetchedAtMs),
        inventory_scope_key:
          inventoryScopeKey ??
          (row.provider === CODEX_CONFIG.type
            ? 'codex:rate-limits'
            : `${row.provider}:quota-windows`),
        inventory_mode: inventoryMode,
      };
    },
    [baseQuotaStores, getActiveCodexQuota, getCredentialEvidenceBoundary]
  );
  const getCodexHeaderQuotaSnapshotObservation = useCallback(
    (row: AccountRow): AccountQuotaSnapshotObservationInput | undefined => {
      if (row.provider !== CODEX_CONFIG.type) return undefined;
      const activeQuota = getActiveCodexQuota(row.raw);
      if (
        activeQuota?.status === 'error' &&
        activeQuota.errorStatus === 401 &&
        (getCodexQuotaEvidenceAtMs(activeQuota) ?? 0) >
          getCredentialEvidenceBoundary(row.raw).localAtMs
      ) {
        return undefined;
      }
      const headerSnapshot = getDisplayCodexHeaderSnapshot(row.raw);
      if (
        !headerSnapshot ||
        !hasUsageHeaderQuotaSignal(headerSnapshot) ||
        !Number.isFinite(headerSnapshot.timestamp_ms) ||
        headerSnapshot.timestamp_ms <= 0
      ) {
        return undefined;
      }
      if (
        activeQuota?.status === 'success' &&
        activeQuota.quotaInventoryObserved === true &&
        typeof activeQuota.fetchedAtMs === 'number' &&
        Number.isFinite(activeQuota.fetchedAtMs) &&
        headerSnapshot.timestamp_ms <= activeQuota.fetchedAtMs
      ) {
        return undefined;
      }
      return {
        source: 'response_header',
        source_observation_id: headerSnapshot.event_hash,
        observed_at_ms: Math.trunc(headerSnapshot.timestamp_ms),
        inventory_scope_key: 'codex:rate-limits',
        inventory_mode: 'partial',
      };
    },
    [getActiveCodexQuota, getCredentialEvidenceBoundary, getDisplayCodexHeaderSnapshot]
  );
  const freshAccountInspectionBySelectionKey = useMemo(() => {
    const fresh = new Map(accountInspectionBySelectionKey);
    files.forEach((file) => {
      const selectionKey = getAuthFileSelectionKey(file);
      const inspection = fresh.get(selectionKey);
      if (!inspection) return;
      if (
        inspection.createdAtMs <=
        (credentialStatusBoundaries.get(selectionKey)?.inspectionAtMs ?? 0)
      ) {
        fresh.delete(selectionKey);
        return;
      }
      const providerQuota = getActiveCodexQuota(file);
      const headerQuota = getFreshCodexHeaderQuota(file);
      const isAuthFailureInspection = hasActiveCodexInspectionAuthenticationFailure(inspection);
      const observedAvailabilityBoundaryAtMs = Math.max(
        readAuthFileAvailabilityRefreshBoundaryAtMs(file),
        getCredentialEvidenceBoundary(file).availabilityAtMs ?? 0,
        credentialStatusBoundaries.get(selectionKey)?.availabilityAtMs ?? 0
      );
      const cutoffs = getAccountCredentialEvidenceCutoffs({
        providerQuota,
        headerQuota,
        credentialRefreshAtMs: isAuthFailureInspection
          ? (readAuthFileCredentialRefreshAtMs(file) ?? 0)
          : observedAvailabilityBoundaryAtMs,
      });
      const provider401AtMs =
        providerQuota?.status === 'error' && providerQuota.errorStatus === 401
          ? getCodexQuotaEvidenceAtMs(providerQuota)
          : null;
      const authenticationBoundaryAtMs = Math.max(
        getCredentialEvidenceBoundary(file).authenticationAtMs,
        credentialStatusBoundaries.get(selectionKey)?.authenticationAtMs ?? 0
      );
      const datedAuthProofAtMs = getDatedAuthProofAtMs(file);
      const datedAuthInspectionCutoffAtMs =
        isAuthFailureInspection &&
        datedAuthProofAtMs > 0 &&
        (authenticationBoundaryAtMs <= 0 || datedAuthProofAtMs > authenticationBoundaryAtMs)
          ? datedAuthProofAtMs
          : 0;
      if (
        Math.max(
          cutoffs.authenticationAtMs,
          provider401AtMs ?? 0,
          datedAuthInspectionCutoffAtMs
        ) >= inspection.createdAtMs
      ) {
        fresh.delete(selectionKey);
      }
    });
    return fresh;
  }, [
    accountInspectionBySelectionKey,
    credentialStatusBoundaries,
    files,
    getActiveCodexQuota,
    getCredentialEvidenceBoundary,
    getFreshCodexHeaderQuota,
    getDatedAuthProofAtMs,
  ]);
  const accountQuotaOverrides = useMemo(() => {
    const codexQuotaBySelectionKey = new Map<string, CodexQuotaState>();
    const codexHeaderSnapshotBySelectionKey = new Map<string, UsageHeaderSnapshot>();
    files.forEach((file) => {
      const selectionKey = getAuthFileSelectionKey(file);
      const headerSnapshot = getDisplayCodexHeaderSnapshot(file);
      if (headerSnapshot) {
        codexHeaderSnapshotBySelectionKey.set(selectionKey, headerSnapshot);
      }
      const quota = getDisplayCodexQuota(file);
      if (quota) {
        codexQuotaBySelectionKey.set(selectionKey, quota);
      }
    });
    return {
      codexQuotaBySelectionKey,
      codexHeaderSnapshotBySelectionKey,
      claudeQuotaSnapshotsBySelectionKey: filteredQuotaSnapshotWindowsByRowKey,
      quotaSnapshotsBySelectionKey: filteredQuotaSnapshotWindowsByRowKey,
    };
  }, [
    files,
    filteredQuotaSnapshotWindowsByRowKey,
    getDisplayCodexHeaderSnapshot,
    getDisplayCodexQuota,
  ]);

  const rows = useMemo(() => {
    void catalogPlugins;
    return buildAccountRows(
      files,
      baseQuotaStores,
      effectiveInspectionResults,
      accountQuotaOverrides,
      freshAccountInspectionBySelectionKey,
      credentialEvidenceBoundariesBySelectionKey,
      credentialStatusBoundaries
    );
  }, [
    accountQuotaOverrides,
    baseQuotaStores,
    catalogPlugins,
    files,
    credentialEvidenceBoundariesBySelectionKey,
    credentialStatusBoundaries,
    effectiveInspectionResults,
    freshAccountInspectionBySelectionKey,
  ]);
  const codexStatusBySelectionKey = useMemo(() => {
    const statusMap = new Map<string, ReturnType<typeof getAuthFileCodexStatus>>();
    rows.forEach((row) => {
      if (row.provider !== CODEX_CONFIG.type && row.provider !== XAI_CONFIG.type) return;
      const rawActiveQuota =
        row.provider === CODEX_CONFIG.type ? getActiveCodexQuota(row.raw) : undefined;
      const effectiveHeaderSnapshot = getDisplayCodexHeaderSnapshot(row.raw);
      const newerSuccessfulRequestAtMs = getLatestPositiveRequestAtMs(row.raw);
      const requestHealthEvidence = resolveAccountRequestHealthEvidence(
        requestEvidenceBySelectionKey.get(row.selectionKey)
      );
      const sources = getFreshAuthFileCodexStatusSources(
        row.raw,
        rawActiveQuota,
        isAccountInspectionStatusEvidenceCurrent(row, requestHealthEvidence)
          ? toAuthFileCodexInspectionSnapshot(row)
          : undefined,
        effectiveHeaderSnapshot,
        newerSuccessfulRequestAtMs,
        headerSnapshotGeneratedAtMs
      );
      const statusQuota =
        row.provider === CODEX_CONFIG.type ? getDisplayCodexQuota(row.raw) : undefined;
      statusMap.set(
        row.selectionKey,
        getAuthFileCodexStatus(
          row.raw,
          statusQuota,
          sources.inspection,
          sources.headerSnapshot,
          headerSnapshotGeneratedAtMs,
          {
            ignoreRawStatusCode: row.rawCredentialStatusSuperseded,
            effectiveDisabled: row.disabled,
          }
        )
      );
    });
    return statusMap;
  }, [
    getActiveCodexQuota,
    getDisplayCodexQuota,
    getDisplayCodexHeaderSnapshot,
    getLatestPositiveRequestAtMs,
    headerSnapshotGeneratedAtMs,
    requestEvidenceBySelectionKey,
    rows,
  ]);
  const actionCandidatesByRowKey = useMemo(() => {
    const itemsByRowKey = buildAccountOperationalItemsByRowKey(
      rows,
      accountActionCandidates.filter((candidate) => candidate.status === 'pending')
    );
    rows.forEach((row) => {
      const evidenceBoundary = getCredentialEvidenceBoundary(row.raw);
      const statusBoundary = credentialStatusBoundaries.get(row.selectionKey);
      const cutoffs = getAccountCredentialEvidenceCutoffs({
        providerQuota:
          row.provider === CODEX_CONFIG.type ? getActiveCodexQuota(row.raw) : undefined,
        headerQuota:
          row.provider === CODEX_CONFIG.type ? getFreshCodexHeaderQuota(row.raw) : undefined,
        inspection: row.inspection,
        authenticationBoundaryAtMs: Math.max(
          evidenceBoundary.authenticationAtMs,
          statusBoundary?.authenticationAtMs ?? 0
        ),
        credentialRefreshAtMs: readAuthFileCredentialRefreshAtMs(row.raw) ?? 0,
        datedAuthProofAtMs: getDatedAuthProofAtMs(row.raw),
      });
      const effectiveInspectionAction = getEffectiveAccountInspectionAction(row.inspection);
      const executedInspectionAction = row.inspection?.executedAction?.trim().toLowerCase() ?? '';
      const inspectionAction = executedInspectionAction || effectiveInspectionAction;
      const authenticationInspectionActionAtMs =
        row.inspection && (inspectionAction === 'reauth' || inspectionAction === 'delete')
          ? row.inspection.createdAtMs
          : 0;
      const quotaInspectionActionAtMs =
        row.inspection && (inspectionAction === 'disable' || inspectionAction === 'enable')
          ? row.inspection.createdAtMs
          : 0;
      itemsByRowKey.set(
        row.selectionKey,
        (itemsByRowKey.get(row.selectionKey) ?? []).filter((candidate) => {
          const candidateUsesFileNameFallback =
            getAccountOperationalItemIdentityKey(candidate) ===
            getAuthFileCodexInspectionKeyForIdentity({ fileName: candidate.authFileName });
          const fallbackActionAtMs = candidateUsesFileNameFallback
            ? evidenceBoundary.fallbackActionAtMs
            : 0;
          if (
            evidenceBoundary.actionBaselinePending === true ||
            statusBoundary?.actionBaselinePending === true ||
            (candidateUsesFileNameFallback &&
              (evidenceBoundary.fallbackActionBaselinePending === true ||
                statusBoundary?.fallbackActionBaselinePending === true))
          ) {
            return false;
          }
          const actionType = candidate.actionType.trim().toLowerCase();
          const isCredentialStateAction =
            actionType === 'reauth' ||
            actionType === 'delete' ||
            actionType === 'disable' ||
            actionType === 'enable';
          const authenticationAction = actionType === 'reauth' || actionType === 'delete';
          const quotaAction = actionType === 'disable' || actionType === 'enable';
          if (
            (authenticationAction &&
              statusBoundary?.authenticationActionBaselinePending === true) ||
            (quotaAction && statusBoundary?.quotaActionBaselinePending === true)
          ) {
            return false;
          }
          const statusActionAtMs = authenticationAction
            ? (statusBoundary?.authenticationActionAtMs ?? 0)
            : quotaAction
              ? (statusBoundary?.quotaActionAtMs ?? 0)
              : 0;
          let evidenceCutoffAtMs = 0;
          if (actionType === 'reauth' || actionType === 'delete') {
            evidenceCutoffAtMs = Math.max(
              cutoffs.authenticationAtMs,
              authenticationInspectionActionAtMs
            );
          } else if (actionType === 'disable' || actionType === 'enable') {
            evidenceCutoffAtMs = Math.max(cutoffs.healthyQuotaAtMs, quotaInspectionActionAtMs);
          }
          const cutoffAtMs = Math.max(
            evidenceCutoffAtMs,
            evidenceBoundary.actionAtMs,
            fallbackActionAtMs,
            isCredentialStateAction ? (statusBoundary?.actionAtMs ?? 0) : 0,
            statusActionAtMs
          );
          return !isEvidenceOlderThan(
            Math.max(candidate.updatedAtMs, candidate.lastSeenAtMs, candidate.createdAtMs),
            cutoffAtMs
          );
        })
      );
    });
    return itemsByRowKey;
  }, [
    accountActionCandidates,
    credentialStatusBoundaries,
    getActiveCodexQuota,
    getCredentialEvidenceBoundary,
    getFreshCodexHeaderQuota,
    getDatedAuthProofAtMs,
    rows,
  ]);
  const quotaCooldownsByRowKey = useMemo(() => {
    const itemsByRowKey = buildAccountOperationalItemsByRowKey(
      rows.filter(
        (row) =>
          row.provider === CODEX_CONFIG.type ||
          row.provider === CLAUDE_CONFIG.type ||
          row.provider === XAI_CONFIG.type
      ),
      Array.from(quotaCooldowns.values())
    );
    rows.forEach((row) => {
      const evidenceBoundary = getCredentialEvidenceBoundary(row.raw);
      const statusBoundary = credentialStatusBoundaries.get(row.selectionKey);
      const cutoffs = getAccountCredentialEvidenceCutoffs({
        providerQuota:
          row.provider === CODEX_CONFIG.type ? getActiveCodexQuota(row.raw) : undefined,
        headerQuota:
          row.provider === CODEX_CONFIG.type ? getFreshCodexHeaderQuota(row.raw) : undefined,
        inspection: row.inspection,
        authenticationBoundaryAtMs: Math.max(
          evidenceBoundary.authenticationAtMs,
          statusBoundary?.authenticationAtMs ?? 0
        ),
        credentialRefreshAtMs: readAuthFileCredentialRefreshAtMs(row.raw) ?? 0,
      });
      itemsByRowKey.set(
        row.selectionKey,
        (itemsByRowKey.get(row.selectionKey) ?? []).filter((cooldown) => {
          if (
            row.provider === CODEX_CONFIG.type &&
            classifyCodexCooldownIdentity(row.raw, cooldown) === 'conflicting'
          ) {
            return false;
          }
          if (
            row.provider === CLAUDE_CONFIG.type &&
            (cooldown.owner !== CLAUDE_COOLDOWN_OWNER ||
              cooldown.provider !== CLAUDE_CONFIG.type ||
              classifyClaudeCooldownIdentity(row.raw, cooldown) !== 'matching')
          ) {
            return false;
          }
          const cooldownUsesFileNameFallback =
            getAccountOperationalItemIdentityKey(cooldown) ===
            getAuthFileCodexInspectionKeyForIdentity({ fileName: cooldown.authFileName });
          if (
            evidenceBoundary.cooldownBaselinePending === true ||
            statusBoundary?.cooldownBaselinePending === true ||
            (cooldownUsesFileNameFallback &&
              (evidenceBoundary.fallbackCooldownBaselinePending === true ||
                statusBoundary?.fallbackCooldownBaselinePending === true))
          ) {
            return false;
          }
          return !isEvidenceOlderThan(
            Math.max(cooldown.disabledAtMs ?? 0, cooldown.createdAtMs ?? 0),
            Math.max(
              (row.provider === CODEX_CONFIG.type && cooldown.owner === CODEX_COOLDOWN_OWNER) ||
              (row.provider === CLAUDE_CONFIG.type && cooldown.owner === CLAUDE_COOLDOWN_OWNER)
                ? 0
                : cutoffs.healthyQuotaAtMs,
              evidenceBoundary.cooldownAtMs,
              cooldownUsesFileNameFallback ? evidenceBoundary.fallbackCooldownAtMs : 0,
              statusBoundary?.cooldownAtMs ?? 0
            )
          );
        })
      );
    });
    return itemsByRowKey;
  }, [
    credentialStatusBoundaries,
    getActiveCodexQuota,
    getCredentialEvidenceBoundary,
    getFreshCodexHeaderQuota,
    quotaCooldowns,
    rows,
  ]);
  const metrics = useMemo(
    () =>
      buildAccountMetrics(rows, {
        pendingActionsByRowKey: actionCandidatesByRowKey,
        quotaCooldownsByRowKey,
        requestEvidenceBySelectionKey,
      }),
    [actionCandidatesByRowKey, quotaCooldownsByRowKey, requestEvidenceBySelectionKey, rows]
  );
  const providerOptions = useMemo(() => getProviderOptions(rows), [rows]);
  const planOptions = useMemo(() => getPlanOptions(rows, t), [rows, t]);
  const planFilterValues = useMemo(
    () => getPlanOptionValues(rows, planFilter, t),
    [planFilter, rows, t]
  );
  const effectivePlanOptions = useMemo(() => {
    if (planFilterValues.length === 0) {
      return planOptions;
    }

    const knownValues = new Set(planOptions.map((option) => option.value));
    const missingOptions = planFilterValues
      .filter((value) => !knownValues.has(value))
      .map((value) => ({
        value,
        label: getPlanOptionLabel(rows, value, t),
      }));

    return missingOptions.length === 0 ? planOptions : [...planOptions, ...missingOptions];
  }, [planFilterValues, planOptions, rows, t]);
  const recommendations = useMemo(
    () => buildAccountRecommendations(rows, requestEvidenceBySelectionKey),
    [requestEvidenceBySelectionKey, rows]
  );
  const recommendationBySelectionKey = useMemo(
    () => buildRecommendationBySelectionKey(recommendations),
    [recommendations]
  );
  const baseFilteredRows = useMemo(
    () =>
      filterAccountRows(rows, {
        provider: providerFilter,
        status: statusFilter,
        plan: planFilterValues,
        quotaBand: quotaBandFilter,
        search,
        codexStatusBySelectionKey,
        pendingActionsByRowKey: actionCandidatesByRowKey,
        quotaCooldownsByRowKey,
        requestEvidenceBySelectionKey,
      }),
    [
      actionCandidatesByRowKey,
      codexStatusBySelectionKey,
      planFilterValues,
      providerFilter,
      quotaCooldownsByRowKey,
      quotaBandFilter,
      requestEvidenceBySelectionKey,
      rows,
      search,
      statusFilter,
    ]
  );
  const filteredRows = useMemo(() => {
    const operationalRows = baseFilteredRows.filter((row) => {
      if (effectiveOperationalFilter === 'all') return true;
      if (effectiveOperationalFilter === 'reauth') {
        const recommendation = recommendationBySelectionKey.get(row.selectionKey);
        const codexStatus = codexStatusBySelectionKey.get(row.selectionKey);
        const requestEvidence = resolveAccountRequestHealthEvidence(
          requestEvidenceBySelectionKey.get(row.selectionKey)
        );
        const requestCredentialEvidence = isAccountRequestCredentialEvidenceCurrent(
          row,
          requestEvidence
        )
          ? getAccountRequestCredentialEvidence(requestEvidence)
          : null;
        const authenticationProblem = resolveAccountAuthenticationProblemEvidence(
          row,
          requestEvidence
        );
        return (
          recommendation?.action === 'reauth' ||
          authenticationProblem !== null ||
          (codexStatus?.needsReauth === true && requestCredentialEvidence?.direction !== 'positive')
        );
      }
      if (effectiveOperationalFilter === 'cooldown') {
        return (quotaCooldownsByRowKey.get(row.selectionKey)?.length ?? 0) > 0;
      }
      if (effectiveOperationalFilter === 'automation') {
        return (actionCandidatesByRowKey.get(row.selectionKey)?.length ?? 0) > 0;
      }
      return (
        recommendationBySelectionKey.get(row.selectionKey)?.reasonKey ===
        'accounts.recommend_reason_recovered'
      );
    });
    return applyAccountPinnedOrder(
      sortAccountRows(operationalRows, accountSort, requestEvidenceBySelectionKey),
      pinnedKeys
    );
  }, [
    accountSort,
    actionCandidatesByRowKey,
    baseFilteredRows,
    codexStatusBySelectionKey,
    effectiveOperationalFilter,
    pinnedKeys,
    quotaCooldownsByRowKey,
    recommendationBySelectionKey,
    requestEvidenceBySelectionKey,
  ]);

  const {
    page: currentPage,
    setPage,
    pageSize,
    setPageSize,
    totalPages,
    startItem: paginationStartItem,
    endItem: paginationEndItem,
    pageItems: pageRows,
  } = useClientPagination(filteredRows, {
    pageSize: storedPageSize,
    onPageSizeChange: setStoredPageSize,
    resetDeps: [
      operationalFilter,
      planFilter,
      providerFilter,
      quotaBandFilter,
      search,
      statusFilter,
    ],
  });
  const pageAuthFiles = useMemo(() => pageRows.map((row) => row.raw), [pageRows]);
  const filteredAuthFiles = useMemo(() => filteredRows.map((row) => row.raw), [filteredRows]);
  const selectablePageRows = useMemo(() => pageRows.filter((row) => !row.runtimeOnly), [pageRows]);
  const selectableFilteredRows = useMemo(
    () => filteredRows.filter((row) => !row.runtimeOnly),
    [filteredRows]
  );
  const selectedRows = useMemo(
    () => rows.filter((row) => selectedFiles.has(row.selectionKey)),
    [rows, selectedFiles]
  );
  const selectedTargetFiles = useMemo(
    () => selectedRows.filter((row) => !row.runtimeOnly).map((row) => row.raw),
    [selectedRows]
  );
  const selectedFileNames = useMemo(
    () => Array.from(new Set(selectedTargetFiles.map((file) => file.name))),
    [selectedTargetFiles]
  );
  const selectedHasPartialSharedAuthFile = useMemo(
    () => hasPartialSharedAuthFileSelection(files, selectedFiles),
    [files, selectedFiles]
  );
  const selectedCodexRows = useMemo(
    () => selectedRows.filter((row) => !row.runtimeOnly && row.provider === CODEX_CONFIG.type),
    [selectedRows]
  );
  const selectedRow = useMemo(
    () => rows.find((row) => row.selectionKey === selectedRowKey) ?? null,
    [rows, selectedRowKey]
  );
  const rowsRef = useRef(rows);
  rowsRef.current = rows;
  const selectedRowRef = useRef(selectedRow);
  selectedRowRef.current = selectedRow;
  const selectedPluginTabs = useMemo(() => {
    if (!selectedRow) return [];
    return resolveAccountDetailPluginTabs(
      pluginCatalog,
      {
        provider: selectedRow.provider,
        quotaProvider: selectedRow.quotaProvider,
        quotaPluginId: selectedRow.quotaPluginId,
      },
      activeLocale,
      apiBase
    );
  }, [activeLocale, apiBase, pluginCatalog, selectedRow]);
  const lastAutoDegradeAttemptKeyRef = useRef<string | null>(null);
  const suppressedAutoDegradeWhileDirtyKeyRef = useRef<string | null>(null);
  const autoDegradeInFlightKeyRef = useRef<string | null>(null);
  const accountHistoryTargets = useMemo(() => buildAccountHistoryTargetEntries(rows), [rows]);
  const selectedRowIdentitySignature = selectedRow
    ? (accountHistoryIdentityByRowKey.get(selectedRow.selectionKey) ?? '')
    : '';
  const accountHistoryAutoContextKey = useMemo(
    () =>
      JSON.stringify({
        checking: featureAvailability.checking,
        connectionFingerprint,
        managerServiceBase: featureAvailability.managerServiceBase,
        managementKey,
        managerConnectionFingerprint,
        manualRefreshRevision: accountHistoryManualRefreshRevision,
        requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
        targets: accountHistoryTargets.map((entry) => entry.target),
      }),
    [
      accountHistoryManualRefreshRevision,
      accountHistoryTargets,
      connectionFingerprint,
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      managerConnectionFingerprint,
      managementKey,
    ]
  );
  const accountHistoryAutoLoadKey = `${accountHistoryAutoContextKey}\u0000${accountHistoryAutoRefreshRevision}`;
  const usageValuesAutoLoadKey = useMemo(
    () =>
      JSON.stringify({
        checking: featureAvailability.checking,
        connectionFingerprint,
        historyRevision: accountHistoryRefreshRevision,
        managerConnectionFingerprint,
        requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
        selectedRowKey: selectedRow?.selectionKey ?? selectedRowKey,
        selectedProvider: selectedRow ? normalizeAccountProvider(selectedRow.raw) : '',
      }),
    [
      accountHistoryRefreshRevision,
      connectionFingerprint,
      featureAvailability.checking,
      featureAvailability.requestMonitoringAvailable,
      managerConnectionFingerprint,
      selectedRow,
      selectedRowKey,
    ]
  );
  const detailEventsAutoLoadKey = useMemo(
    () =>
      JSON.stringify({
        checking: featureAvailability.checking,
        connectionFingerprint,
        managerConnectionFingerprint,
        requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
        selectedRowKey: selectedRow?.selectionKey ?? selectedRowKey,
        selectedProvider: selectedRow ? normalizeAccountProvider(selectedRow.raw) : '',
      }),
    [
      connectionFingerprint,
      featureAvailability.checking,
      featureAvailability.requestMonitoringAvailable,
      managerConnectionFingerprint,
      selectedRow,
      selectedRowKey,
    ]
  );
  const selectedSourceMemberCount = useMemo(() => {
    const fileName = selectedRow?.fileName.trim();
    if (!fileName) return 0;
    return files.filter((file) => String(file.name ?? '').trim() === fileName).length;
  }, [files, selectedRow?.fileName]);
  const disableControls = connectionStatus !== 'connected';
  const selectedModelsTargetKey = selectedRow ? getAuthFileModelsTargetKey(selectedRow.raw) : '';
  const selectedModelsScopeKey =
    selectedModelsTargetKey && activeView === 'accounts'
      ? `${connectionFingerprint}\u0000${selectedModelsTargetKey}`
      : '';
  const [savedModelsScope, setSavedModelsScope] = useState('');
  const handleConfigurationSaved = useCallback(() => {
    // Wait for the reconciliation render before deciding which target to reload.
    setSavedModelsScope(selectedModelsScopeKey);
  }, [selectedModelsScopeKey]);
  const configurationEditor = useAuthFileConfigurationEditor({
    file: selectedRow && !selectedRow.runtimeOnly ? selectedRow.raw : null,
    enabled: activeView === 'accounts' && Boolean(selectedRow),
    disableControls,
    sourceMemberCount: selectedSourceMemberCount,
    connectionKey: connectionFingerprint,
    requestScope: authFilesRequestScope,
    reconcileSource: reconcileAuthFileSource,
    onSaved: handleConfigurationSaved,
  });
  const configurationDirty = configurationEditor.dirty;
  const configurationReload = configurationEditor.reload;
  const configurationDirtyRef = useRef(configurationDirty);
  configurationDirtyRef.current = configurationDirty;
  useEffect(() => {
    if (!configurationDirty) {
      suppressedAutoDegradeWhileDirtyKeyRef.current = null;
    }
  }, [configurationDirty]);
  const configurationSaving = configurationEditor.state?.saving === true;
  const handleAccountModelsRefresh = useCallback(async () => {
    if (!selectedRow) return;
    await Promise.all([
      refreshModels(selectedRow.raw),
      loadOauthExcluded(),
      loadOauthModelAlias(),
      ...(!configurationDirty && !configurationSaving && !selectedRow.runtimeOnly
        ? [configurationReload()]
        : []),
    ]);
  }, [
    configurationDirty,
    configurationReload,
    configurationSaving,
    loadOauthExcluded,
    loadOauthModelAlias,
    refreshModels,
    selectedRow,
  ]);
  const shouldBlockConfigurationNavigation = useCallback<BlockerFunction>(
    ({ currentLocation, nextLocation }) => {
      if (!configurationEditor.dirty && !configurationSaving) return false;
      if (currentLocation.pathname !== nextLocation.pathname) return true;

      const current = readAccountsWorkspaceUrlState(
        currentLocation.search,
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      const next = readAccountsWorkspaceUrlState(
        nextLocation.search,
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      return !(
        current.view === 'accounts' &&
        next.view === 'accounts' &&
        Boolean(current.account) &&
        current.account === next.account &&
        isConfigurationDetailTab(current.detailTab) &&
        isConfigurationDetailTab(next.detailTab)
      );
    },
    [configurationEditor.dirty, configurationSaving]
  );
  const handleRouterNavigationConfirm = useCallback((): boolean => {
    if (configurationSaving) {
      showNotification(t('accounts.config_save_in_progress'), 'info');
      return false;
    }
    configurationEditor.reset();
    return true;
  }, [configurationEditor, configurationSaving, showNotification, t]);
  const { allowNextNavigation, allowNavigationTo, blocker: unsavedChangesBlocker } =
    useUnsavedChangesGuard({
      // Only a page with unsaved edits registers a router blocker: registering
      // one at all makes react-router warn on every manual address-bar edit.
      enabled:
        (configurationEditor.dirty || configurationSaving) &&
        activeView === 'accounts' &&
        (detailTab === 'config' || detailTab === 'models'),
      shouldBlock: shouldBlockConfigurationNavigation,
      onConfirmNavigation: handleRouterNavigationConfirm,
      dialog: {
        title: t('common.unsaved_changes_title'),
        message: t('common.unsaved_changes_message'),
        confirmText: t('common.leave'),
        cancelText: t('common.stay'),
        variant: 'danger',
      },
    });
  const discardConfigurationRequestRef = useRef<Promise<boolean> | null>(null);
  const confirmConfigurationDiscard = useCallback(
    (resetDraftOnConfirm = true): Promise<boolean> => {
      if (configurationEditor.state?.saving) {
        showNotification(t('accounts.config_save_in_progress'), 'info');
        return Promise.resolve(false);
      }
      if (!configurationEditor.dirty) return Promise.resolve(true);
      if (discardConfigurationRequestRef.current) {
        return Promise.resolve(false);
      }

      const request = new Promise<boolean>((resolve) => {
        showConfirmation({
          title: t('common.unsaved_changes_title'),
          message: t('common.unsaved_changes_message'),
          confirmText: t('common.leave'),
          cancelText: t('common.stay'),
          variant: 'danger',
          onConfirm: () => {
            if (resetDraftOnConfirm) configurationEditor.reset();
            resolve(true);
          },
          onCancel: () => resolve(false),
        });
      });
      discardConfigurationRequestRef.current = request;
      void request.finally(() => {
        if (discardConfigurationRequestRef.current === request) {
          discardConfigurationRequestRef.current = null;
        }
      });
      return request;
    },
    [configurationEditor, showConfirmation, showNotification, t]
  );
  const handleAccountDelete = useCallback(
    async (item: AuthFileItem) => {
      const initialConnectionFingerprint = connectionFingerprintRef.current;
      const initialApiBase = apiBaseRef.current;
      const targetKey = getAuthFileSelectionKey(item);
      const hadRowBefore = rowsRef.current.some((row) => row.selectionKey === targetKey);
      const deletesOpenCredential = targetKey === selectedRowKeyRef.current;
      if (deletesOpenCredential && !(await confirmConfigurationDiscard(false))) return;
      if (deletesOpenCredential) {
        if (!isMountedRef.current) return;
        if (
          connectionFingerprintRef.current !== initialConnectionFingerprint ||
          apiBaseRef.current !== initialApiBase
        ) {
          return;
        }
        const liveRow = rowsRef.current.find((row) => row.selectionKey === targetKey);
        if (hadRowBefore && !liveRow) return;
        handleDelete(liveRow?.raw ?? item);
        return;
      }
      handleDelete(item);
    },
    [confirmConfigurationDiscard, handleDelete]
  );
  const handleReauthAccount = useCallback(
    async (
      file: AuthFileItem,
      options?: {
        sourcePluginId?: string;
        sourcePluginInstanceKey?: string;
        expectedSelectionKey?: string;
      }
    ) => {
      const initialConnectionFingerprint = connectionFingerprintRef.current;
      const initialApiBase = apiBaseRef.current;
      const targetSelectionKey = options?.expectedSelectionKey ?? getAuthFileSelectionKey(file);
      const hadRowBefore = rowsRef.current.some(
        (row) => row.selectionKey === targetSelectionKey
      );
      const action = resolveAccountReauthAction(file, pluginCatalog);
      if (
        options?.sourcePluginId &&
        action.kind === 'navigate' &&
        (action.pluginId !== options.sourcePluginId ||
          (options.sourcePluginInstanceKey &&
            action.pluginInstanceKey !== options.sourcePluginInstanceKey))
      ) {
        return;
      }
      if (action.kind === 'codex-dialog') {
        const target = createCodexReauthTargetFromAuthFile(file);
        const targetIdentityKey = getAuthFileCodexInspectionKeyForFile(file);
        const baseline = createAccountDirectReauthBaseline({
          target,
          file,
          files,
          resultKeys: getHandledAccountInspectionResultKeys(
            inspectionResults,
            targetIdentityKey,
            file.name,
            files
          ),
        });
        if (!baseline) {
          showNotification(t('notification.refresh_failed'), 'error');
          return;
        }
        codexReauthBaselineRef.current = baseline;
        setCodexReauthTarget(target);
        return;
      }
      if (action.kind === 'navigate' || action.kind === 'navigate-ambiguous') {
        const hadDirtyConfiguration = configurationEditor.dirty;
        if (!(await confirmConfigurationDiscard())) return;
        if (!isMountedRef.current) return;
        if (
          connectionFingerprintRef.current !== initialConnectionFingerprint ||
          apiBaseRef.current !== initialApiBase
        ) {
          return;
        }
        const liveTargetRow = rowsRef.current.find(
          (row) => row.selectionKey === targetSelectionKey
        );
        if (hadRowBefore && !liveTargetRow) return;
        if (
          options?.expectedSelectionKey &&
          selectedRowKeyRef.current !== options.expectedSelectionKey
        ) {
          return;
        }
        const liveFile = liveTargetRow?.raw ?? file;
        const liveCatalogState = usePluginCatalogStore.getState();
        const livePluginCatalog: PluginCatalogSelectorState = {
          pluginsEnabled: liveCatalogState.pluginsEnabled,
          plugins: liveCatalogState.plugins,
          manifestsByPluginId: liveCatalogState.manifestsByPluginId,
        };
        if (options?.sourcePluginId) {
          const liveRowContext = liveTargetRow ?? selectedRowRef.current;
          if (
            !liveRowContext ||
            liveRowContext.selectionKey !== targetSelectionKey ||
            liveRowContext.runtimeOnly
          ) {
            return;
          }
          const owningPluginStillValid = resolveAccountDetailPluginTabs(
            livePluginCatalog,
            {
              provider: liveRowContext.provider,
              quotaProvider: liveRowContext.quotaProvider,
              quotaPluginId: liveRowContext.quotaPluginId,
            },
            activeLocaleRef.current,
            apiBaseRef.current
          ).some(
            (item) =>
              item.pluginId === options.sourcePluginId &&
              (!options.sourcePluginInstanceKey ||
                getPluginInstanceKey(item.plugin) === options.sourcePluginInstanceKey)
          );
          if (!owningPluginStillValid) return;
        }
        const liveAction = resolveAccountReauthAction(liveFile, livePluginCatalog);
        if (action.kind === 'navigate') {
          if (
            liveAction.kind !== 'navigate' ||
            liveAction.oauthProvider !== action.oauthProvider ||
            liveAction.pluginId !== action.pluginId ||
            liveAction.pluginInstanceKey !== action.pluginInstanceKey
          ) {
            if (liveAction.kind === 'unsupported') {
              showNotification(
                t('accounts.reauth_unsupported', {
                  defaultValue: '该 Provider 暂不支持从凭证工作区重新认证：{{provider}}',
                  provider: liveAction.provider,
                }),
                'info'
              );
            }
            return;
          }
          if (hadDirtyConfiguration) {
            allowNextNavigation();
          }
          const liveFiles = filesRef.current;
          const liveInspectionResults = inspectionResultsRef.current;
          const targetIdentityKey = getAuthFileCodexInspectionKeyForFile(liveFile);
          const handledResultKeys = getHandledAccountInspectionResultKeys(
            liveInspectionResults,
            targetIdentityKey,
            liveFile.name,
            liveFiles
          );
          const sessionId = beginAccountOAuthReauthSession({
            connectionFingerprint: connectionFingerprintRef.current,
            oauthProvider: liveAction.oauthProvider,
            resultKeys: handledResultKeys,
          });
          navigate(
            sessionId
              ? buildAccountOAuthReauthPath(liveAction.oauthProvider, sessionId)
              : liveAction.path
          );
          return;
        }
        if (
          liveAction.kind !== 'navigate-ambiguous' ||
          liveAction.pluginId !== action.pluginId
        ) {
          return;
        }
        if (hadDirtyConfiguration) {
          allowNextNavigation();
        }
        showNotification(
          t('accounts.reauth_select_oauth_entry', {
            defaultValue: '该 Provider 存在多个 OAuth 登录入口，请在 OAuth 页面手动选择认证方式',
          }),
          'info'
        );
        navigate(liveAction.path);
        return;
      }
      showNotification(
        t('accounts.reauth_unsupported', {
          defaultValue: '该 Provider 暂不支持从凭证工作区重新认证：{{provider}}',
          provider: action.provider,
        }),
        'info'
      );
    },
    [
      allowNextNavigation,
      configurationEditor.dirty,
      confirmConfigurationDiscard,
      files,
      inspectionResults,
      navigate,
      pluginCatalog,
      showNotification,
      t,
    ]
  );
  const hasSelectedAccountDetail = activeView === 'accounts' && Boolean(selectedRowKey);
  const needsInspectionSummary = canLoadInspectionSummary;
  const needsQuotaCooldowns =
    managerStorageAvailable &&
    activeView === 'accounts' &&
    (effectiveOperationalFilter === 'cooldown' ||
      (hasSelectedAccountDetail && (detailTab === 'overview' || detailTab === 'quota')));
  const needsActionCandidates =
    managerStorageAvailable &&
    activeView === 'accounts' &&
    (effectiveOperationalFilter === 'automation' ||
      (hasSelectedAccountDetail && (detailTab === 'overview' || detailTab === 'diagnostics')));
  const needsHeaderSnapshots =
    canLoadHeaderSnapshots && headerSnapshotLoadedKey !== headerSnapshotLoadKey;

  useEffect(() => {
    if (
      !needsQuotaCooldowns ||
      credentialMutationMarkerSynchronizationsRef.current.has(credentialEvidenceScopeKey)
    ) {
      return;
    }
    void loadQuotaCooldowns();
  }, [credentialEvidenceScopeKey, loadQuotaCooldowns, needsQuotaCooldowns]);

  useEffect(() => {
    if (
      !needsActionCandidates ||
      credentialMutationMarkerSynchronizationsRef.current.has(credentialEvidenceScopeKey)
    ) {
      return;
    }
    void loadAccountActionCandidates();
  }, [credentialEvidenceScopeKey, loadAccountActionCandidates, needsActionCandidates]);

  useEffect(() => {
    if (!needsHeaderSnapshots) return;
    void loadHeaderSnapshots();
  }, [loadHeaderSnapshots, needsHeaderSnapshots]);

  useEffect(() => {
    if (!needsInspectionSummary) return;
    void loadInspectionSummaryAndSynchronize();
  }, [loadInspectionSummaryAndSynchronize, needsInspectionSummary]);

  useEffect(() => {
    if (activeView !== 'accounts' || !selectedRow) {
      modelsLoadKeyRef.current = '';
      return;
    }

    if (modelsLoadKeyRef.current === selectedModelsScopeKey) return;
    modelsLoadKeyRef.current = selectedModelsScopeKey;
    if (detailTab === 'models') {
      void showModels(selectedRow.raw);
    } else {
      void showModels(selectedRow.raw, { silent: true });
    }
  }, [activeView, detailTab, selectedModelsScopeKey, selectedRow, showModels]);

  useEffect(() => {
    if (!savedModelsScope) return;
    setSavedModelsScope('');
    if (!selectedRow || savedModelsScope !== selectedModelsScopeKey) return;
    invalidateModels(selectedRow.raw);
    void refreshModels(selectedRow.raw, { silent: true });
  }, [invalidateModels, refreshModels, savedModelsScope, selectedModelsScopeKey, selectedRow]);

  useEffect(() => {
    if (activeView !== 'accounts' || !selectedRow) {
      modelRulesLoadKeyRef.current = '';
      return;
    }

    const loadKey = `${connectionFingerprint}\u0000models`;
    if (modelRulesLoadKeyRef.current === loadKey) return;
    modelRulesLoadKeyRef.current = loadKey;
    void Promise.all([loadOauthExcluded(), loadOauthModelAlias()]);
  }, [
    activeView,
    connectionFingerprint,
    loadOauthExcluded,
    loadOauthModelAlias,
    selectedRow,
  ]);

  const selectedModelsTargetMatches = Boolean(
    selectedModelsTargetKey && modelsTargetKey === selectedModelsTargetKey
  );
  const selectedModelExclusionPriority = useMemo(
    () => getAccountModelExclusionPriority(serverVersion),
    [serverVersion]
  );
  const selectedModelPreview = useMemo(() => {
    if (!selectedRow || !selectedModelsTargetMatches) return null;
    return buildAccountModelRuleProjection({
      provider: modelsFileType || selectedRow.provider,
      runtimeModels: modelsList,
      modelDefinitions,
      credentialRules: parseExcludedModelsText(
        configurationEditor.draft?.excludedModelsText ?? ''
      ),
      globalRules: oauthState.excludedError === 'ready' ? oauthState.excluded : {},
      globalRulesKnown: oauthState.excludedError === 'ready',
      credentialRulesShared: configurationEditor.sharedSourceReadOnly,
      credentialPrefix: configurationEditor.state?.originalDraft?.prefix ?? '',
      exclusionPriority: selectedModelExclusionPriority,
    });
  }, [
    configurationEditor.draft?.excludedModelsText,
    configurationEditor.sharedSourceReadOnly,
    configurationEditor.state?.originalDraft?.prefix,
    modelDefinitions,
    modelsFileType,
    modelsList,
    oauthState.excluded,
    oauthState.excludedError,
    selectedModelExclusionPriority,
    selectedModelsTargetMatches,
    selectedRow,
  ]);
  const modelInputsPending = Boolean(
    !selectedModelsTargetMatches ||
      modelsLoading ||
      modelsRefreshing ||
      modelDefinitionsLoading ||
      oauthState.excludedError === 'loading' ||
      (!selectedRow?.runtimeOnly &&
        (!configurationEditor.state || configurationEditor.state.loading))
  );
  const previousModels =
    settledModelProjectionRef.current?.scopeKey === selectedModelsScopeKey
      ? settledModelProjectionRef.current
      : null;
  const liveModelsCount = selectedModelPreview?.rows.length;
  const canConfirmEmptyModels =
    modelsLoaded &&
    modelsError === null &&
    modelDefinitionsError !== 'failed' &&
    oauthState.excludedError !== 'error' &&
    (selectedRow?.runtimeOnly ||
      Boolean(configurationEditor.state?.record && !configurationEditor.state.error));
  const settledModelsCount =
    liveModelsCount !== 0 || canConfirmEmptyModels ? liveModelsCount : undefined;
  const selectedModelsTabCount = modelInputsPending ? previousModels?.count : settledModelsCount;

  useEffect(() => {
    if (!selectedModelsScopeKey) {
      settledModelProjectionRef.current = null;
    } else if (!modelInputsPending && selectedModelPreview) {
      settledModelProjectionRef.current = {
        scopeKey: selectedModelsScopeKey,
        projection: selectedModelPreview,
        count: settledModelsCount,
      };
    }
  }, [modelInputsPending, selectedModelPreview, selectedModelsScopeKey, settledModelsCount]);

  const handleAccountCardClick = useCallback(
    (row: AccountRow) => {
      if (isSelectionMode) {
        if (!row.runtimeOnly) {
          toggleSelect(row.selectionKey);
        }
      }
    },
    [isSelectionMode, toggleSelect]
  );
  const cancelSelectionMode = useCallback(() => {
    deselectAll();
    setIsSelectionMode(false);
  }, [deselectAll]);
  const getDisplayText = useCallback(
    (value: string) => (accountDisplayMode === 'full' ? value : maskQuotaAccountText(value)),
    [accountDisplayMode]
  );
  const getDisplayAccount = useCallback(
    (row: AccountRow) => getDisplayText(row.accountLabel),
    [getDisplayText]
  );
  const getDisplayFileName = useCallback(
    (fileName: string) => getDisplayText(fileName),
    [getDisplayText]
  );
  const translateQuotaWindowLabel = useMemo(
    () => createTranslateQuotaWindowLabel(t),
    [t]
  );
  const buildQuotaDisplayWindows = useCallback(
    (row: AccountRow): AccountQuotaDisplayWindow[] => {
      void catalogPlugins;
      return buildAccountQuotaDisplayWindows(row, {
        stores: baseQuotaStores,
        getDisplayCodexQuota,
        translateQuotaWindowLabel,
        t,
        locale: i18n.language,
      });
    },
    [
      baseQuotaStores,
      catalogPlugins,
      getDisplayCodexQuota,
      i18n.language,
      t,
      translateQuotaWindowLabel,
    ]
  );
  const buildCodexSnapshotDefinitions = useCallback(
    (row: AccountRow, quota: CodexQuotaState | undefined): AccountQuotaWindowDefinition[] =>
      buildAccountQuotaWindowDefinitions(
        buildAccountQuotaDisplayWindows(row, {
          stores: baseQuotaStores,
          getDisplayCodexQuota: () => quota,
          translateQuotaWindowLabel,
          t,
        })
      ).filter((definition) => definition.provider === CODEX_CONFIG.type),
    [baseQuotaStores, t, translateQuotaWindowLabel]
  );
  const quotaDisplayWindowsByRowKey = useMemo(() => {
    const result = new Map<string, AccountQuotaDisplayWindow[]>();
    pageRows.forEach((row) => {
      result.set(row.selectionKey, buildQuotaDisplayWindows(row));
    });
    if (selectedRow && !result.has(selectedRow.selectionKey)) {
      result.set(selectedRow.selectionKey, buildQuotaDisplayWindows(selectedRow));
    }
    return result;
  }, [buildQuotaDisplayWindows, pageRows, selectedRow]);
  const quotaWindowDefinitionsByRowKey = useMemo(() => {
    const result = new Map<string, AccountQuotaWindowDefinition[]>();
    quotaDisplayWindowsByRowKey.forEach((windows, rowKey) => {
      result.set(rowKey, buildAccountQuotaWindowDefinitions(windows));
    });
    return result;
  }, [quotaDisplayWindowsByRowKey]);
  const mergeQuotaSnapshotWindowsForRow = useCallback(
    (
      provider: string | undefined,
      definitions: AccountQuotaWindowDefinition[],
      snapshots: AccountQuotaSnapshotWindow[],
      snapshotUnavailable = false
    ): AccountQuotaWindowDefinition[] =>
      mergeAccountQuotaSnapshotWindows(definitions, snapshots, {
        provider,
        locale: i18n.language,
        snapshotUnavailable,
        getLabel: (snapshot) => {
          if (provider === 'claude') {
            if (snapshot.provider_window_id === 'extra-usage') {
              return t('claude_quota.extra_usage_label');
            }
            if (
              snapshot.provider_window_id === 'five-hour' &&
              (snapshot.model_scope_kind?.trim().toLowerCase() || 'all') === 'all'
            ) {
              return t('claude_quota.five_hour');
            }
            if (
              snapshot.provider_window_id === 'seven-day' &&
              (snapshot.model_scope_kind?.trim().toLowerCase() || 'all') === 'all'
            ) {
              return t('claude_quota.seven_day');
            }
          }
          if (
            snapshot.provider_window_id.startsWith('generic:') ||
            (Boolean(provider) && !isNativeQuotaProvider(provider))
          ) {
            return resolveGenericQuotaSnapshotLabel(snapshot, t('accounts.col_quota'));
          }
          const kind = snapshot.window_kind;
          if (kind === 'rolling_24h') {
            return t('accounts.detail_snapshot_window_rolling_24h');
          }
          if (kind === 'five_hour') return t('accounts.detail_snapshot_window_five_hour');
          if (kind === 'daily') return t('accounts.detail_snapshot_window_daily');
          if (kind === 'weekly') return t('accounts.detail_snapshot_window_weekly');
          if (kind === 'monthly') return t('accounts.detail_snapshot_window_monthly');
          return snapshot.provider_window_id;
        },
      }),
    [i18n.language, t]
  );
  const effectiveQuotaWindowDefinitionsByRowKey = useMemo(() => {
    void catalogPlugins;
    const rowByKey = new Map<string, AccountRow>();
    pageRows.forEach((row) => {
      rowByKey.set(row.selectionKey, row);
    });
    if (selectedRow) {
      rowByKey.set(selectedRow.selectionKey, selectedRow);
    }
    const result = new Map<string, AccountQuotaWindowDefinition[]>();
    quotaWindowDefinitionsByRowKey.forEach((definitions, rowKey) => {
      const targetRow = rowByKey.get(rowKey);
      const provider = targetRow?.provider;
      const snapshotWindows = filteredQuotaSnapshotWindowsByRowKey.get(rowKey) ?? [];
      const isDegraded = quotaSnapshotDegradedRowKeys.has(rowKey);
      const shouldMarkSnapshotUnavailable =
        isDegraded && (requiresConfirmedQuotaLifecycle(provider) || snapshotWindows.length > 0);
      const merged = mergeQuotaSnapshotWindowsForRow(
        provider,
        definitions,
        snapshotWindows,
        shouldMarkSnapshotUnavailable
      );
      result.set(
        rowKey,
        shouldMarkSnapshotUnavailable
          ? merged.map((definition) => ({ ...definition, snapshotUnavailable: true }))
          : merged
      );
    });
    return result;
  }, [
    catalogPlugins,
    filteredQuotaSnapshotWindowsByRowKey,
    mergeQuotaSnapshotWindowsForRow,
    pageRows,
    quotaSnapshotDegradedRowKeys,
    quotaWindowDefinitionsByRowKey,
    selectedRow,
  ]);
  const accountWindowUsageTargets = useMemo(() => {
    if (!selectedRow) return [];
    const windowsByRowKey = new Map<string, AccountQuotaWindowDefinition[]>();
    windowsByRowKey.set(
      selectedRow.selectionKey,
      effectiveQuotaWindowDefinitionsByRowKey.get(selectedRow.selectionKey) ??
        buildAccountQuotaWindowDefinitions(buildQuotaDisplayWindows(selectedRow))
    );
    const asOfMs =
      accountWindowUsageQueryContext?.rowKey === selectedRow.selectionKey &&
      accountWindowUsageQueryContext?.identitySignature === selectedRowIdentitySignature
        ? accountWindowUsageQueryContext.asOfMs
        : undefined;
    return buildAccountWindowUsageTargetEntries([selectedRow], windowsByRowKey, asOfMs);
  }, [
    accountWindowUsageQueryContext,
    buildQuotaDisplayWindows,
    effectiveQuotaWindowDefinitionsByRowKey,
    selectedRow,
    selectedRowIdentitySignature,
  ]);
  const matchingAccountWindowUsageByKey = useMemo(
    () =>
      accountWindowUsageQueryContext?.identitySignature === selectedRowIdentitySignature
        ? filterAccountWindowUsageByTargetRanges(accountWindowUsageTargets, accountWindowUsageByKey)
        : new Map<string, MonitoringAccountWindowUsageItem>(),
    [
      accountWindowUsageByKey,
      accountWindowUsageQueryContext,
      accountWindowUsageTargets,
      selectedRowIdentitySignature,
    ]
  );
  const selectedHeaderSnapshotRevision = useMemo(() => {
    if (selectedRow?.provider !== CODEX_CONFIG.type) return '';
    const snapshot = getEffectiveCodexHeaderSnapshot(selectedRow.raw);
    return snapshot ? `${snapshot.event_hash}\u0000${snapshot.timestamp_ms}` : '';
  }, [getEffectiveCodexHeaderSnapshot, selectedRow]);
  const accountWindowUsageScope = JSON.stringify({
    checking: featureAvailability.checking,
    headerSnapshotLoadKey,
    selectedRowKey,
    provider: selectedRow?.provider,
    selectedRowIdentitySignature,
    credentialRevision: selectedRow
      ? getCredentialEvidenceBoundary(selectedRow.raw).localAtMs
      : null,
    historyRevision: accountHistoryRefreshRevision,
    quotaRevision: accountQuotaRefreshRevision,
    workspaceRevision: accountHistoryManualRefreshRevision,
  });
  const selectEffectiveListDefinitions = useCallback(
    (
      row: AccountRow,
      liveDisplayWindows: AccountQuotaDisplayWindow[],
      allLiveDefinitions: AccountQuotaWindowDefinition[],
      fallbackLocalListDefinitions: AccountQuotaWindowDefinition[],
      effectiveDefinitions: AccountQuotaWindowDefinition[] | undefined
    ): AccountQuotaWindowDefinition[] => {
      if (!effectiveDefinitions || effectiveDefinitions.length === 0) {
        return fallbackLocalListDefinitions;
      }
      const activeEffectiveDefinitions = effectiveDefinitions.filter(
        (definition) =>
          definition.availability !== 'pending_absent' && definition.availability !== 'inactive'
      );
      const candidateDefinitions =
        activeEffectiveDefinitions.length > 0 ? activeEffectiveDefinitions : effectiveDefinitions;
      const mergedByKey = new Map<string, AccountQuotaDisplayWindow>();
      const consumedKeys = new Set<string>();
      for (const definition of candidateDefinitions) {
        mergedByKey.set(definition.display.key, {
          ...definition.display,
          resetAtMs: definition.cycleEndMs ?? definition.display.resetAtMs,
        });
      }
      const orderedWindows: AccountQuotaDisplayWindow[] = [];
      for (const liveWindow of liveDisplayWindows) {
        const mergedWindow = mergedByKey.get(liveWindow.key);
        if (mergedWindow) {
          orderedWindows.push(mergedWindow);
          consumedKeys.add(liveWindow.key);
        }
      }
      for (const definition of candidateDefinitions) {
        if (consumedKeys.has(definition.display.key)) continue;
        const mergedWindow = mergedByKey.get(definition.display.key);
        if (mergedWindow) {
          orderedWindows.push(mergedWindow);
        }
      }
      const mainListWindows = selectAccountQuotaMainListWindows(
        row,
        orderedWindows,
        getMainListQuotaWindowLimit(effectiveLayoutMode, row)
      );
      const matched: AccountQuotaWindowDefinition[] = [];
      const seenDefinitions = new Set<AccountQuotaWindowDefinition>();
      for (const selectedWindow of mainListWindows) {
        const selectedScopeIdentity = selectedWindow.modelScope
          ? getQuotaWindowScopeIdentity(selectedWindow.key, selectedWindow.modelScope)
          : null;
        const resolved =
          candidateDefinitions.find(
            (definition) =>
              definition.key === selectedWindow.key || definition.display?.key === selectedWindow.key
          ) ??
          (selectedScopeIdentity
            ? candidateDefinitions.find(
                (definition) =>
                  getQuotaWindowScopeIdentity(definition.providerWindowId, definition.modelScope) ===
                  selectedScopeIdentity
              )
            : candidateDefinitions.find(
                (definition) => definition.providerWindowId === selectedWindow.key
              )) ??
          allLiveDefinitions.find(
            (definition) =>
              definition.key === selectedWindow.key || definition.display?.key === selectedWindow.key
          );
        if (resolved && !seenDefinitions.has(resolved)) {
          seenDefinitions.add(resolved);
          matched.push(resolved);
        }
      }
      return matched.length > 0 ? matched : fallbackLocalListDefinitions;
    },
    [effectiveLayoutMode]
  );
  const localListQuotaWindowsByRowKey = useMemo(() => {
    const result = new Map<string, AccountQuotaWindowDefinition[]>();
    for (const row of pageRows) {
      const quotaWindows =
        quotaDisplayWindowsByRowKey.get(row.selectionKey) ??
        buildQuotaDisplayWindows(row);
      const mainListWindows = selectAccountQuotaMainListWindows(
        row,
        quotaWindows,
        getMainListQuotaWindowLimit(effectiveLayoutMode, row)
      );
      const existingDefinitions = quotaWindowDefinitionsByRowKey.get(row.selectionKey);
      let definitions: AccountQuotaWindowDefinition[];
      if (existingDefinitions && existingDefinitions.length > 0) {
        const selectedKeys = new Set(mainListWindows.map((w) => w.key));
        definitions = existingDefinitions.filter(
          (d) => selectedKeys.has(d.display?.key) || selectedKeys.has(d.key)
        );
      } else {
        definitions = buildAccountQuotaWindowDefinitions(mainListWindows);
      }
      result.set(row.selectionKey, definitions);
    }
    return result;
  }, [
    buildQuotaDisplayWindows,
    effectiveLayoutMode,
    pageRows,
    quotaDisplayWindowsByRowKey,
    quotaWindowDefinitionsByRowKey,
  ]);
  const shouldSyncListQuotaSnapshots = useCallback(
    (row: AccountRow): boolean =>
      requiresConfirmedQuotaLifecycle(row.provider) ||
      row.provider === CODEX_CONFIG.type ||
      (!isNativeQuotaProvider(row.provider) && isCredentialQuotaSupported(row)),
    []
  );
  const listQuotaWindowsByRowKey = useMemo(() => {
    const result = new Map<string, AccountQuotaWindowDefinition[]>();
    for (const row of pageRows) {
      const localListDefinitions = localListQuotaWindowsByRowKey.get(row.selectionKey) ?? [];
      const allLiveDefinitions =
        quotaWindowDefinitionsByRowKey.get(row.selectionKey) ?? localListDefinitions;
      const liveDisplayWindows =
        quotaDisplayWindowsByRowKey.get(row.selectionKey) ??
        allLiveDefinitions.map((definition) => definition.display);
      // Claude, Antigravity, Codex, and quota-capable generic plugin list rows
      // consume the same merged snapshot lifecycle as the detail quota tab so
      // persisted plugin descriptions, idle Codex boundary suppression, and
      // current-cycle usage stay consistent on initial list load and reload.
      if (shouldSyncListQuotaSnapshots(row)) {
        result.set(
          row.selectionKey,
          selectEffectiveListDefinitions(
            row,
            liveDisplayWindows,
            allLiveDefinitions,
            localListDefinitions,
            effectiveQuotaWindowDefinitionsByRowKey.get(row.selectionKey)
          )
        );
      } else {
        result.set(row.selectionKey, localListDefinitions);
      }
    }
    return result;
  }, [
    effectiveQuotaWindowDefinitionsByRowKey,
    localListQuotaWindowsByRowKey,
    pageRows,
    quotaDisplayWindowsByRowKey,
    quotaWindowDefinitionsByRowKey,
    selectEffectiveListDefinitions,
    shouldSyncListQuotaSnapshots,
  ]);
  const currentPageRowKeySet = useMemo(
    () => new Set(pageRows.map((row) => row.selectionKey)),
    [pageRows]
  );
  const currentPageRowKeySetRef = useRef<Set<string>>(currentPageRowKeySet);
  currentPageRowKeySetRef.current = currentPageRowKeySet;
  // The auth index can stay unchanged while the credential account changes.
  // Only reuse a window-usage snapshot for the exact identity it queried.
  const listWindowUsageIdentityByRowKey = useMemo(
    () =>
      new Map(
        buildAccountHistoryTargetEntries(pageRows).map((entry) => [
          entry.rowKey,
          JSON.stringify(entry.target),
        ])
      ),
    [pageRows]
  );
  const listWindowUsageTargets = useMemo(() => {
    if (pageRows.length === 0) return [];
    return pageRows.flatMap((row) => {
      const asOfMs = listWindowUsageState?.asOfMsByRowKey.get(row.selectionKey);
      return buildAccountWindowUsageTargetEntries([row], listQuotaWindowsByRowKey, asOfMs);
    });
  }, [listQuotaWindowsByRowKey, listWindowUsageState, pageRows]);
  const matchingListWindowUsageByKey = useMemo(() => {
    if (!listWindowUsageState) {
      return new Map<string, MonitoringAccountWindowUsageItem>();
    }
    const flattenedUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>();
    listWindowUsageState.usageByRowKey.forEach((rowMap, rowKey) => {
      if (!currentPageRowKeySet.has(rowKey)) return;
      rowMap.forEach((item, requestKey) => {
        flattenedUsageByKey.set(requestKey, item);
      });
    });
    return filterAccountWindowUsageByTargetRanges(
      listWindowUsageTargets.filter(
        (entry) =>
          listWindowUsageState.asOfMsByRowKey.has(entry.rowKey) &&
          listWindowUsageState.identityByRowKey.get(entry.rowKey) ===
            listWindowUsageIdentityByRowKey.get(entry.rowKey)
      ),
      flattenedUsageByKey
    );
  }, [
    currentPageRowKeySet,
    listWindowUsageIdentityByRowKey,
    listWindowUsageState,
    listWindowUsageTargets,
  ]);
  const nonCodexPageRows = useMemo(
    () => pageRows.filter((row) => row.provider !== CODEX_CONFIG.type),
    [pageRows]
  );
  const codexPageRows = useMemo(
    () => pageRows.filter((row) => row.provider === CODEX_CONFIG.type),
    [pageRows]
  );
  const buildListScopeDefinitionsSignature = useCallback(
    (rows: AccountRow[]) =>
      JSON.stringify(
        rows.map((row) => {
          const definitions = localListQuotaWindowsByRowKey.get(row.selectionKey) ?? [];
          const tracksListSnapshots = shouldSyncListQuotaSnapshots(row);
          const fullDefinitions = tracksListSnapshots
            ? (quotaWindowDefinitionsByRowKey.get(row.selectionKey) ?? definitions)
            : null;
          return {
            rowKey: row.selectionKey,
            ...(tracksListSnapshots
              ? { layoutLimit: getMainListQuotaWindowLimit(effectiveLayoutMode, row) }
              : {}),
            definitions: definitions.map((def) => ({
              key: def.key,
              providerWindowId: def.providerWindowId,
              windowMode: def.windowMode,
              modelScope: def.modelScope,
              boundaryAccuracy: def.boundaryAccuracy,
              cycleStartMs: def.cycleStartMs,
              cycleEndMs: def.cycleEndMs,
              durationSeconds: def.durationSeconds,
              stale: def.stale,
              availability: def.availability,
              // Track usedPercent (and generic bucket description) without observedAtMs
              // so batch quota refreshes persist value updates without N+1 sync bursts.
              ...(tracksListSnapshots
                ? {
                    usedPercent: def.usedPercent,
                    description: def.display.description,
                  }
                : {}),
            })),
            // Track full local definitions (e.g. hidden weekly buckets on compact
            // cards) so non-visible quota counter changes still persist snapshots.
            ...(fullDefinitions
              ? {
                  lifecycleDefinitions: fullDefinitions.map((def) => ({
                    key: def.key,
                    providerWindowId: def.providerWindowId,
                    modelScope: def.modelScope,
                    cycleStartMs: def.cycleStartMs,
                    cycleEndMs: def.cycleEndMs,
                    usedPercent: def.usedPercent,
                    description: def.display.description,
                  })),
                }
              : {}),
          };
        })
      ),
    [
      effectiveLayoutMode,
      localListQuotaWindowsByRowKey,
      quotaWindowDefinitionsByRowKey,
      shouldSyncListQuotaSnapshots,
    ]
  );
  const buildListScopeAutoLoadKey = useCallback(
    (scopeRows: AccountRow[]) => {
      if (scopeRows.length === 0) return '';
      const sortedRows = [...scopeRows].sort((a, b) =>
        a.selectionKey.localeCompare(b.selectionKey)
      );
      const contextKey = JSON.stringify({
        checking: featureAvailability.checking,
        managerConnectionFingerprint,
        requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
        scopeKeys: sortedRows.map((r) => r.selectionKey),
        identitySignature: JSON.stringify(
          sortedRows.map((r) => [
            r.selectionKey,
            listWindowUsageIdentityByRowKey.get(r.selectionKey) ?? '',
          ])
        ),
        definitionsSignature: buildListScopeDefinitionsSignature(sortedRows),
      });
      return `${contextKey}\u0000${accountHistoryAutoRefreshRevision}\u0000${listWindowUsageRefreshRevision}`;
    },
    [
      accountHistoryAutoRefreshRevision,
      buildListScopeDefinitionsSignature,
      featureAvailability.checking,
      featureAvailability.requestMonitoringAvailable,
      listWindowUsageIdentityByRowKey,
      listWindowUsageRefreshRevision,
      managerConnectionFingerprint,
    ]
  );
  const nonCodexListAutoLoadKey = useMemo(
    () => buildListScopeAutoLoadKey(nonCodexPageRows),
    [buildListScopeAutoLoadKey, nonCodexPageRows]
  );
  const codexListAutoLoadKey = useMemo(
    () => buildListScopeAutoLoadKey(codexPageRows),
    [buildListScopeAutoLoadKey, codexPageRows]
  );
  const accountDisplayHint = t(
    accountDisplayMode === 'masked'
      ? 'accounts.show_full_credentials_hint'
      : 'accounts.show_masked_credentials_hint'
  );
  const AccountDisplayIcon = accountDisplayMode === 'masked' ? IconEyeOff : IconEye;
  const oauthPreviewProviders = useMemo(
    () =>
      getOAuthRulePreviewProviders({
        providers: providerOptions,
        excluded: oauthState.excluded,
        aliases: oauthState.modelAlias,
      }),
    [oauthState.excluded, oauthState.modelAlias, providerOptions]
  );
  const oauthPreviewProviderOptions = useMemo(
    () => [
      { value: '', label: t('accounts.oauth_preview_provider_all') },
      ...oauthPreviewProviders.map((provider) => ({
        value: provider,
        label: getProviderLabel(provider, t, { pluginBrand: resolveProviderBrand(provider) }),
      })),
    ],
    [oauthPreviewProviders, resolveProviderBrand, t]
  );
  const oauthPreviewRows = useMemo(
    () =>
      buildOAuthRulePreviewRows({
        providers: providerOptions,
        excluded: oauthState.excluded,
        aliases: oauthState.modelAlias,
        inputModel: oauthPreviewModel,
      }),
    [oauthPreviewModel, oauthState.excluded, oauthState.modelAlias, providerOptions]
  );
  const { affectedRows: oauthAffectedPreviewRows, directRows: oauthDirectPreviewRows } = useMemo(
    () => partitionOAuthRulePreviewRows(oauthPreviewRows, oauthPreviewProvider),
    [oauthPreviewProvider, oauthPreviewRows]
  );

  useEffect(() => {
    writeAccountsWorkspaceUiState({
      search,
      providerFilter,
      statusFilter,
      planFilter,
      quotaBandFilter,
      operationalFilter,
      accountSort,
      pageSize,
      accountDisplayMode,
      layoutMode,
      oauthViewMode,
    });
  }, [
    accountDisplayMode,
    accountSort,
    layoutMode,
    oauthViewMode,
    operationalFilter,
    pageSize,
    planFilter,
    providerFilter,
    quotaBandFilter,
    search,
    statusFilter,
  ]);

  const workspaceUrlState = useMemo(
    () => ({
      search,
      providerFilter,
      statusFilter,
      planFilter,
      quotaBandFilter,
      operationalFilter,
      accountSort,
      pageSize,
      accountDisplayMode,
      layoutMode,
      oauthViewMode,
      view: activeView,
      healthMode,
      account: selectedRowKey,
      detailTab,
      editor:
        oauthExcludedEditorProvider !== null
          ? ('excluded' as const)
          : oauthModelAliasEditorProvider !== null
            ? ('alias' as const)
            : null,
      editorProvider: oauthExcludedEditorProvider ?? oauthModelAliasEditorProvider ?? '',
    }),
    [
      accountDisplayMode,
      accountSort,
      activeView,
      detailTab,
      healthMode,
      layoutMode,
      oauthExcludedEditorProvider,
      oauthModelAliasEditorProvider,
      oauthViewMode,
      operationalFilter,
      pageSize,
      planFilter,
      providerFilter,
      quotaBandFilter,
      search,
      selectedRowKey,
      statusFilter,
    ]
  );
  const workspaceUrlStateRef = useRef(workspaceUrlState);
  workspaceUrlStateRef.current = workspaceUrlState;

  const openAccountDetail = useCallback(
    async (
      row: AccountRow,
      tab: AccountDetailActiveTab = 'overview',
      anchor?: string,
      options?: { expectedSourcePluginId?: string }
    ): Promise<boolean> => {
      const initialConnectionFingerprint = connectionFingerprintRef.current;
      const initialApiBase = apiBaseRef.current;
      const hadRowBefore = rowsRef.current.some(
        (item) => item.selectionKey === row.selectionKey
      );
      const readLiveCatalogSelector = (): PluginCatalogSelectorState => {
        const state = usePluginCatalogStore.getState();
        return {
          pluginsEnabled: state.pluginsEnabled,
          plugins: state.plugins,
          manifestsByPluginId: state.manifestsByPluginId,
        };
      };
      if (options?.expectedSourcePluginId) {
        if (selectedRowKeyRef.current !== row.selectionKey) return false;
        const initialOwns = resolveAccountDetailPluginTabs(
          readLiveCatalogSelector(),
          {
            provider: row.provider,
            quotaProvider: row.quotaProvider,
            quotaPluginId: row.quotaPluginId,
          },
          activeLocaleRef.current,
          apiBaseRef.current
        ).some((item) => item.pluginId === options.expectedSourcePluginId);
        if (!initialOwns) return false;
      }

      let resolvedTab: AccountDetailActiveTab = tab;
      if (parsePluginDetailTabId(resolvedTab)) {
        const targetPluginTabs = resolveAccountDetailPluginTabs(
          pluginCatalog,
          {
            provider: row.provider,
            quotaProvider: row.quotaProvider,
            quotaPluginId: row.quotaPluginId,
          },
          activeLocale,
          apiBase
        );
        const targetOwnsTab = targetPluginTabs.some((item) => item.fullTabId === resolvedTab);
        const switchingAccount = selectedRowKey !== null && row.selectionKey !== selectedRowKey;
        if (!targetOwnsTab && (switchingAccount || !pluginCatalogPending)) {
          resolvedTab = 'overview';
        }
      }

      const preservesConfigurationDraft =
        row.selectionKey === selectedRowKey &&
        (detailTab === 'config' || detailTab === 'models') &&
        (resolvedTab === 'config' || resolvedTab === 'models');
      const hadDirtyConfiguration = configurationEditor.dirty;
      if (!preservesConfigurationDraft) {
        if (!(await confirmConfigurationDiscard())) return false;
        if (!isMountedRef.current) return false;
        if (
          connectionFingerprintRef.current !== initialConnectionFingerprint ||
          apiBaseRef.current !== initialApiBase
        ) {
          return false;
        }
      }

      const liveRow = rowsRef.current.find((item) => item.selectionKey === row.selectionKey);
      if (!preservesConfigurationDraft && hadRowBefore && !liveRow) return false;
      const targetRow = liveRow ?? row;
      const liveCatalogState = usePluginCatalogStore.getState();
      const liveCatalog: PluginCatalogSelectorState = {
        pluginsEnabled: liveCatalogState.pluginsEnabled,
        plugins: liveCatalogState.plugins,
        manifestsByPluginId: liveCatalogState.manifestsByPluginId,
      };

      if (!preservesConfigurationDraft && options?.expectedSourcePluginId) {
        if (selectedRowKeyRef.current !== targetRow.selectionKey) return false;
        const stillOwns = resolveAccountDetailPluginTabs(
          liveCatalog,
          {
            provider: targetRow.provider,
            quotaProvider: targetRow.quotaProvider,
            quotaPluginId: targetRow.quotaPluginId,
          },
          activeLocaleRef.current,
          apiBaseRef.current
        ).some((item) => item.pluginId === options.expectedSourcePluginId);
        if (!stillOwns) return false;
      }

      if (!preservesConfigurationDraft && parsePluginDetailTabId(resolvedTab)) {
        const livePending = computePluginCatalogPending(
          connectionStatusRef.current,
          supportsPluginRef.current === true,
          liveCatalogState
        );
        const livePluginTabs = resolveAccountDetailPluginTabs(
          liveCatalog,
          {
            provider: targetRow.provider,
            quotaProvider: targetRow.quotaProvider,
            quotaPluginId: targetRow.quotaPluginId,
          },
          activeLocaleRef.current,
          apiBaseRef.current
        );
        const liveOwnsTab = livePluginTabs.some((item) => item.fullTabId === resolvedTab);
        const switchingAccount =
          selectedRowKeyRef.current !== null && targetRow.selectionKey !== selectedRowKeyRef.current;
        if (!liveOwnsTab && (switchingAccount || !livePending)) {
          resolvedTab = 'overview';
        }
      }

      if (
        hadDirtyConfiguration &&
        (!preservesConfigurationDraft ||
          targetRow.selectionKey !== selectedRowKey ||
          resolvedTab !== detailTab)
      ) {
        allowNextNavigation();
      }

      if (anchor) {
        detailAnchorRef.current = anchor;
        setDetailAnchor({ id: anchor, timestamp: Date.now() });
      } else {
        detailAnchorRef.current = null;
        setDetailAnchor(null);
      }

      const liveLocation = locationRef.current;
      const searchValue = writeAccountsWorkspaceUrlSearch(
        liveLocation.search,
        {
          ...workspaceUrlStateRef.current,
          view: 'accounts',
          account: targetRow.selectionKey,
          detailTab: resolvedTab,
        },
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      setSelectedRowKey(targetRow.selectionKey);
      setDetailTab(resolvedTab);
      if (searchValue !== liveLocation.search) {
        lastWorkspaceNavigationRef.current = searchValue;
        pendingWorkspaceSearchesRef.current.push(searchValue);
        navigate({ pathname: liveLocation.pathname, search: searchValue }, { replace: true });
      }
      return true;
    },
    [
      activeLocale,
      allowNextNavigation,
      apiBase,
      computePluginCatalogPending,
      configurationEditor.dirty,
      confirmConfigurationDiscard,
      detailTab,
      navigate,
      pluginCatalog,
      pluginCatalogPending,
      selectedRowKey,
    ]
  );

  useEffect(() => {
    if (!selectedRow) {
      lastAutoDegradeAttemptKeyRef.current = null;
      return;
    }
    if (!parsePluginDetailTabId(detailTab)) {
      lastAutoDegradeAttemptKeyRef.current = null;
      return;
    }
    if (pluginCatalogPending) return;
    if (selectedPluginTabs.some((item) => item.fullTabId === detailTab)) {
      lastAutoDegradeAttemptKeyRef.current = null;
      return;
    }
    const attemptKey = `${selectedRow.selectionKey}:${detailTab}`;
    if (
      lastAutoDegradeAttemptKeyRef.current === attemptKey ||
      suppressedAutoDegradeWhileDirtyKeyRef.current === attemptKey ||
      autoDegradeInFlightKeyRef.current === attemptKey
    ) {
      return;
    }
    autoDegradeInFlightKeyRef.current = attemptKey;
    let cancelled = false;
    void openAccountDetail(selectedRow, 'overview')
      .then((committed) => {
        if (cancelled) return;
        if (committed) {
          lastAutoDegradeAttemptKeyRef.current = attemptKey;
          suppressedAutoDegradeWhileDirtyKeyRef.current = null;
        } else if (configurationDirtyRef.current) {
          suppressedAutoDegradeWhileDirtyKeyRef.current = attemptKey;
        }
      })
      .finally(() => {
        if (autoDegradeInFlightKeyRef.current === attemptKey) {
          autoDegradeInFlightKeyRef.current = null;
        }
      });
    return () => {
      cancelled = true;
      if (autoDegradeInFlightKeyRef.current === attemptKey) {
        autoDegradeInFlightKeyRef.current = null;
      }
    };
  }, [
    configurationDirty,
    detailTab,
    openAccountDetail,
    pluginCatalogPending,
    selectedPluginTabs,
    selectedRow,
  ]);

  const closeAccountDetail = useCallback(() => {
    detailAnchorRef.current = null;
    setDetailAnchor(null);
    setSelectedRowKey(null);
    setDetailTab('overview');
    const searchValue = writeAccountsWorkspaceUrlSearch(
      location.search,
      { ...workspaceUrlState, account: null, detailTab: 'overview' },
      DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
    );
    lastWorkspaceNavigationRef.current = searchValue;
    pendingWorkspaceSearchesRef.current.push(searchValue);
    allowNextNavigation();
    navigate({ pathname: location.pathname, search: searchValue }, { replace: true });
  }, [allowNextNavigation, location.pathname, location.search, navigate, workspaceUrlState]);

  const applyWorkspaceUrlState = useCallback(
    (searchValue: string, fallback: AccountsWorkspaceUiState) => {
      const next = readAccountsWorkspaceUrlState(searchValue, fallback);
      const requestedView = new URLSearchParams(searchValue).get('view');
      syncingWorkspaceLocationRef.current = !requestedView || requestedView === next.view;
      lastWorkspaceNavigationRef.current = null;
      setActiveView(next.view);
      setHealthMode(next.healthMode);
      setSearch(next.search);
      setProviderFilter(next.providerFilter);
      setStatusFilter(next.statusFilter);
      setPlanFilter(next.planFilter);
      setQuotaBandFilter(next.quotaBandFilter);
      setOperationalFilter(next.operationalFilter);
      setAccountSort(next.accountSort);
      setPageSize(next.pageSize);
      setAccountDisplayMode(next.accountDisplayMode);
      setLayoutMode(next.layoutMode);
      setSelectedRowKey(next.account);
      setDetailTab(next.detailTab);
      setOauthExcludedEditorProvider(next.editor === 'excluded' ? next.editorProvider : null);
      setOauthModelAliasEditorProvider(next.editor === 'alias' ? next.editorProvider : null);
    },
    [setLayoutMode, setPageSize]
  );

  useEffect(() => {
    const pendingSearches = pendingWorkspaceSearchesRef.current;
    if (!isRouteActive) {
      // A parked route no longer owns any outstanding URL writes.
      pendingSearches.length = 0;
      workspaceLocationPhaseRef.current = 'parked';
      return;
    }
    const phase = workspaceLocationPhaseRef.current;
    workspaceLocationPhaseRef.current = 'active';
    const echoIndex = pendingSearches.indexOf(location.search);
    if (echoIndex >= 0) {
      // A URL this page wrote from its own state. The state may already be newer
      // (fast typing), so re-applying this older URL would drop the latest input.
      pendingSearches.splice(0, echoIndex + 1);
      lastAppliedLocationSearchRef.current = location.search;
      return;
    }
    pendingSearches.length = 0;
    if (lastAppliedLocationSearchRef.current === location.search) return;

    lastAppliedLocationSearchRef.current = location.search;
    let fallback = DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE;
    if (phase === 'initial') {
      fallback = initialWorkspaceUiState;
    } else if (phase === 'parked' && !location.search) {
      // On sidebar return, let the list write its URL without reapplying filters
      // (which resets pagination). Only transient views need to be closed.
      const current = workspaceUrlStateRef.current;
      if (current.view === 'accounts' && !current.account && !current.editor) {
        lastWorkspaceNavigationRef.current = null;
        syncingWorkspaceLocationRef.current = false;
        return;
      }
      fallback = current;
    }
    applyWorkspaceUrlState(location.search, fallback);
  }, [applyWorkspaceUrlState, initialWorkspaceUiState, isRouteActive, location.search]);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    currentHashHistoryStateRef.current = window.history?.state;
  }, [location.hash, location.pathname, location.search]);

  useEffect(() => {
    // Write URL state back only while this page still owns the route.
    if (!isRouteActive || location.pathname !== accountsRoutePathnameRef.current) return;
    if (syncingWorkspaceLocationRef.current) {
      syncingWorkspaceLocationRef.current = false;
      return;
    }
    const nextSearch = writeAccountsWorkspaceUrlSearch(
      location.search,
      workspaceUrlState,
      DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
    );
    if (nextSearch === location.search) {
      lastWorkspaceNavigationRef.current = null;
      return;
    }
    if (lastWorkspaceNavigationRef.current === nextSearch) return;
    lastWorkspaceNavigationRef.current = nextSearch;
    pendingWorkspaceSearchesRef.current.push(nextSearch);
    navigate({ pathname: location.pathname, search: nextSearch }, { replace: true });
  }, [isRouteActive, location.pathname, location.search, navigate, workspaceUrlState]);

  useEffect(() => {
    if (!isRouteActive || typeof window === 'undefined') return undefined;
    const syncWorkspaceFromHash = () => {
      if (configurationEditor.dirty || configurationEditor.state?.saving) return;
      applyWorkspaceUrlState(
        readAccountsSearchFromHash(window.location.hash),
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
    };
    window.addEventListener('hashchange', syncWorkspaceFromHash);
    return () => window.removeEventListener('hashchange', syncWorkspaceFromHash);
  }, [
    applyWorkspaceUrlState,
    configurationEditor.dirty,
    configurationEditor.state?.saving,
    isRouteActive,
  ]);

  useEffect(() => {
    if (
      !isRouteActive ||
      typeof window === 'undefined' ||
      !window.history ||
      typeof window.history.replaceState !== 'function'
    ) {
      return undefined;
    }

    const interceptExternalHashNavigation = (event: Event) => {
      const historyState = window.history.state as { idx?: unknown } | null;
      if (typeof historyState?.idx === 'number') return;

      const targetHash = window.location.hash;
      const currentHash = `#${location.pathname}${location.search}${location.hash || ''}`;
      if (!targetHash || targetHash === currentHash) return;

      event.stopImmediatePropagation();
      window.history.replaceState(currentHashHistoryStateRef.current, '', currentHash);

      const target = targetHash.startsWith('#') ? targetHash.slice(1) || '/' : targetHash;
      if (pendingExternalHashNavigationRef.current) return;
      pendingExternalHashNavigationRef.current = target;
      const finish = () => {
        if (pendingExternalHashNavigationRef.current === target) {
          pendingExternalHashNavigationRef.current = '';
        }
      };
      const navigateToTarget = () => {
        allowNavigationTo(target);
        navigate(target, { replace: true });
      };

      if (!configurationEditor.dirty && !configurationSaving) {
        navigateToTarget();
        finish();
        return;
      }

      void confirmConfigurationDiscard()
        .then((allowed) => {
          if (allowed) navigateToTarget();
        })
        .finally(finish);
    };

    window.addEventListener('popstate', interceptExternalHashNavigation, true);
    window.addEventListener('hashchange', interceptExternalHashNavigation, true);
    return () => {
      window.removeEventListener('popstate', interceptExternalHashNavigation, true);
      window.removeEventListener('hashchange', interceptExternalHashNavigation, true);
    };
  }, [
    allowNavigationTo,
    configurationEditor.dirty,
    configurationSaving,
    confirmConfigurationDiscard,
    isRouteActive,
    location.hash,
    location.pathname,
    location.search,
    navigate,
  ]);

  const changeActiveView = useCallback(
    async (view: AccountsView) => {
      const initialConnectionFingerprint = connectionFingerprintRef.current;
      const initialApiBase = apiBaseRef.current;
      const hadDirtyConfiguration = configurationEditor.dirty;
      if (!(await confirmConfigurationDiscard())) return;
      if (!isMountedRef.current) return;
      if (
        connectionFingerprintRef.current !== initialConnectionFingerprint ||
        apiBaseRef.current !== initialApiBase
      ) {
        return;
      }
      const liveLocation = locationRef.current;
      setActiveView(view);
      const searchValue = writeAccountsWorkspaceUrlSearch(
        liveLocation.search,
        { ...workspaceUrlStateRef.current, view },
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      lastWorkspaceNavigationRef.current = searchValue;
      pendingWorkspaceSearchesRef.current.push(searchValue);
      if (hadDirtyConfiguration) allowNextNavigation();
      navigate(
        {
          pathname: liveLocation.pathname,
          search: searchValue,
        },
        { replace: false }
      );
    },
    [allowNextNavigation, configurationEditor.dirty, confirmConfigurationDiscard, navigate]
  );

  const changeHealthMode = useCallback(
    (mode: CredentialHealthInspectionMode) => {
      setHealthMode(mode);
      const searchValue = writeAccountsWorkspaceUrlSearch(
        location.search,
        { ...workspaceUrlState, healthMode: mode },
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      lastWorkspaceNavigationRef.current = searchValue;
      pendingWorkspaceSearchesRef.current.push(searchValue);
      navigate({ pathname: location.pathname, search: searchValue }, { replace: true });
    },
    [location.pathname, location.search, navigate, workspaceUrlState]
  );

  const handleInspectionCodexReauthStart = useCallback(
    (target: CodexReauthTarget): boolean => {
      const targetIdentityKey = getAuthFileCodexInspectionKeyForIdentity({
        fileName: target.fileName ?? '',
        runtimeId: target.runtimeId,
        provider: target.provider,
        authIndex: target.authIndex ?? null,
        accountId: target.accountId,
        accountSnapshot: target.accountSnapshot,
      });
      const targetFile = files.find(
        (file) => getAuthFileCodexInspectionKeyForFile(file) === targetIdentityKey
      );
      if (!targetFile) {
        inspectionCodexReauthBaselineRef.current = null;
        showNotification(t('notification.refresh_failed'), 'error');
        return false;
      }
      const baseline = createAccountDirectReauthBaseline({
        target,
        file: targetFile,
        files,
        resultKeys: getHandledAccountInspectionResultKeys(
          inspectionResults,
          targetIdentityKey,
          target.fileName ?? '',
          files
        ),
      });
      if (!baseline) {
        inspectionCodexReauthBaselineRef.current = null;
        showNotification(t('notification.refresh_failed'), 'error');
        return false;
      }
      inspectionCodexReauthBaselineRef.current = {
        scopeKey: credentialEvidenceScopeKey,
        target,
        baseline,
      };
      return true;
    },
    [credentialEvidenceScopeKey, files, inspectionResults, showNotification, t]
  );

  const handleInspectionCredentialsChanged = useCallback(
    async (target?: CodexReauthTarget | null, snapshot?: CredentialInspectionSnapshot | null) => {
      const callbackScopeKey = credentialEvidenceScopeKey;
      if (activeCredentialEvidenceScopeKeyRef.current !== callbackScopeKey) return;
      if (target) {
        const captured = inspectionCodexReauthBaselineRef.current;
        if (!captured || captured.scopeKey !== callbackScopeKey || captured.target !== target) {
          throw new Error(t('notification.refresh_failed'));
        }
        inspectionCodexReauthBaselineRef.current = null;
        const pending = recordPendingAccountDirectReauth({
          connectionFingerprint,
          baseline: captured.baseline,
        });
        if (!pending) throw new Error(t('notification.refresh_failed'));
        const reconciliationBatch = await reconcilePendingAccountDirectReauthsWithRetry([pending], {
          reload: true,
        });
        if (!reconciliationBatch) return;
        const reconciliation =
          reconciliationBatch.reconciliations.get(pending.id) ??
          ({ status: 'unconfirmed' } as const);
        if (reconciliation.status === 'confirmed') {
          completeConfirmedAccountDirectReauth(
            pending,
            reconciliation.file,
            reconciliationBatch.files,
            pending.id
          );
          return;
        }
        if (reconciliation.status !== 'unconfirmed') {
          acknowledgePendingAccountDirectReauths([pending.id]);
        }
        const code =
          reconciliation.status === 'identity-changed'
            ? 'identity_changed'
            : reconciliation.status === 'ambiguous'
              ? 'identity_ambiguous'
              : 'identity_unconfirmed';
        throw new CodexReauthReconciliationError(code, t(`codex_reauth.${code}`));
        return;
      }
      if (snapshot) {
        const scopedKey = getInspectionCredentialMutationScopedKey(snapshot, false);
        if (!scopedKey) return;
        const synchronized = await synchronizeInspectionCredentialMutations(snapshot, false);
        if (activeCredentialEvidenceScopeKeyRef.current !== callbackScopeKey) return;
        if (synchronized || synchronizedInspectionMutationKeysRef.current.has(scopedKey)) return;
        if (pendingInspectionMutationSnapshotsRef.current.has(scopedKey)) {
          throw new Error(t('notification.refresh_failed'));
        }
        return;
      }
      await reloadInspectionCredentialArtifacts({ requireSuccessfulReload: true });
    },
    [
      completeConfirmedAccountDirectReauth,
      connectionFingerprint,
      credentialEvidenceScopeKey,
      getInspectionCredentialMutationScopedKey,
      reloadInspectionCredentialArtifacts,
      reconcilePendingAccountDirectReauthsWithRetry,
      synchronizeInspectionCredentialMutations,
      t,
    ]
  );

  const handleInspectionSnapshotChange = useCallback(
    (snapshot: CredentialInspectionSnapshot) => {
      if (activeCredentialEvidenceScopeKeyRef.current !== credentialEvidenceScopeKey) return;
      capturePendingInspectionEvidenceBaselineRef.current(snapshot);
      const currentSnapshot = inspectionSnapshotRef.current;
      if (!currentSnapshot || snapshot.completedAtMs >= currentSnapshot.completedAtMs) {
        inspectionSnapshotRef.current = snapshot;
      }
      applyInspectionSnapshot(snapshot);
      void synchronizeInspectionCredentialMutations(snapshot, true);
    },
    [applyInspectionSnapshot, credentialEvidenceScopeKey, synchronizeInspectionCredentialMutations]
  );

  const handleOpenInspectionCredential = useCallback(
    async (target: CredentialInspectionTarget) => {
      const initialConnectionFingerprint = connectionFingerprintRef.current;
      const initialApiBase = apiBaseRef.current;
      const targetRow = findAccountRowForInspectionTarget(rowsRef.current, target);
      if (!targetRow) {
        showNotification(t('accounts.inspection_credential_not_found'), 'warning');
        return;
      }
      const hadDirtyConfiguration = configurationEditor.dirty;
      if (!(await confirmConfigurationDiscard())) return;
      if (!isMountedRef.current) return;
      if (
        connectionFingerprintRef.current !== initialConnectionFingerprint ||
        apiBaseRef.current !== initialApiBase
      ) {
        return;
      }
      const liveTargetRow = findAccountRowForInspectionTarget(rowsRef.current, target);
      if (!liveTargetRow) {
        showNotification(t('accounts.inspection_credential_not_found'), 'warning');
        return;
      }

      const liveLocation = locationRef.current;
      setActiveView('accounts');
      setSelectedRowKey(liveTargetRow.selectionKey);
      setDetailTab('diagnostics');
      const searchValue = writeAccountsWorkspaceUrlSearch(
        liveLocation.search,
        {
          ...workspaceUrlStateRef.current,
          view: 'accounts',
          account: liveTargetRow.selectionKey,
          detailTab: 'diagnostics',
        },
        DEFAULT_ACCOUNTS_WORKSPACE_UI_STATE
      );
      lastWorkspaceNavigationRef.current = searchValue;
      pendingWorkspaceSearchesRef.current.push(searchValue);
      if (hadDirtyConfiguration) allowNextNavigation();
      navigate({ pathname: liveLocation.pathname, search: searchValue }, { replace: false });
    },
    [allowNextNavigation, configurationEditor.dirty, confirmConfigurationDiscard, navigate, showNotification, t]
  );

  useEffect(() => {
    if (!selectedRowKey) {
      setDetailTab('overview');
    }
  }, [selectedRowKey]);

  useLayoutEffect(() => {
    selectedRowKeyRef.current = selectedRowKey;
    accountHistoryTargetAbortRef.current?.abort();
    accountHistoryTargetAbortRef.current = null;
    accountHistoryRefreshRequestIdRef.current += 1;
    accountHistoryRefreshPromiseRef.current = null;
    setHistoryRefreshing(false);
    usageValuesRequestIdRef.current += 1;
    usageValuesAutoLoadKeyRef.current = null;
    accountWindowUsageLoadRef.current = null;
    setAccountWindowUsageQueryContext(null);
    detailEventsRequestIdRef.current += 1;
    detailEventsAutoLoadKeyRef.current = null;
    setDetailEventsLoading(false);
    setDetailEventsAppending(false);
  }, [selectedRowKey]);

  const loadCodexResetCreditDetails = useCallback(
    (row: AccountRow): Promise<CodexResetCreditsData | null> => {
      const storeKey = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const existing = codexResetCreditDetailRequestsRef.current.get(storeKey);
      if (existing?.isCurrent()) return existing.promise;
      if (existing) {
        codexResetCreditDetailRequestsRef.current.delete(storeKey);
      }

      const cacheGeneration = captureQuotaCacheGeneration();
      const quotaGenerationAtStart = quotaRequestVersionsRef.current.get(
        `${CODEX_CONFIG.type}:${storeKey}`
      ) ?? 0;
      const requestGate = beginAccountQuotaRequest(
        quotaRequestVersionsRef.current,
        `${CODEX_CONFIG.type}:reset-credits:${storeKey}`
      );
      const capturedConnectionFingerprint = connectionFingerprint;
      const capturedRequestScope = authFilesRequestScope;
      const expectedAccountId = resolveCodexChatgptAccountId(row.raw);
      const lockKey = buildCodexResetCreditLockKey({
        connectionFingerprint: capturedConnectionFingerprint,
        accountId: expectedAccountId,
        storeKey,
      });
      const isCurrentRequest = () =>
        requestGate() &&
        oauthEditorConnectionFingerprintRef.current === capturedConnectionFingerprint &&
        captureQuotaCacheGeneration() === cacheGeneration;

      const requestPromise: Promise<CodexResetCreditsData | null> = (async () => {
        try {
          const data = await fetchCodexResetCredits(row.raw, t, capturedRequestScope);
          const pendingIntent = getCodexResetPendingIntent(lockKey);
          if (pendingIntent) {
            const reconciliation = reconcileCodexResetUnknownOutcome({
              targetCreditId: pendingIntent.creditId,
              targetExpiresAtMs: pendingIntent.expiresAtMs,
              expectedAccountId,
              liveResult: data,
            });
            applyPendingIntentReconciliationToStorage({
              lockKey,
              pendingIntentTransactionId: pendingIntent.transactionId,
              reconciliation,
              liveResult: data,
              nowMs: Date.now(),
            });
          }
          if (!isCurrentRequest()) {
            return null;
          }
          if (!data.error && hasCodexResetCreditsAccountMismatch(data, expectedAccountId)) {
            return data;
          }
          const guardStillActive = Boolean(getCodexResetPendingIntent(lockKey));
          const committed = commitIfQuotaCacheCurrent(cacheGeneration, () => {
            setCodexQuota((prev) => {
              const active = getScopedQuotaState(CODEX_CONFIG, prev, row.raw);
              if (data.error) {
                if (!active) return prev;
                return {
                  ...prev,
                  [storeKey]: {
                    ...active,
                    rateLimitResetCreditsError: data.error,
                    resetCreditsDetailStale: true,
                  },
                };
              }
              const base =
                active ?? {
                  status: 'success',
                  windows: [],
                  ...buildQuotaCredentialIdentity(row.raw),
                };
              const merged = mergeCodexResetCreditsEvidence(
                base,
                {
                  rateLimitResetCreditsAvailableCount: resolveCodexResetCreditsObservationCount(
                    data.availableCount,
                    data.credits,
                    data.creditsObserved
                  ),
                  resetCreditsCountSource: 'dedicated',
                  rateLimitResetCredits: data.credits,
                  rateLimitResetCreditsError: null,
                  resetCreditsEvidenceAtMs: data.resetCreditsEvidenceAtMs,
                  resetCreditsCountEvidenceAtMs: data.resetCreditsCountEvidenceAtMs,
                  resetCreditsDetailEvidenceAtMs: data.resetCreditsDetailEvidenceAtMs,
                  observedAtMs: data.observedAtMs,
                },
                { isFullDetailObservation: data.creditsObserved }
              );
              return {
                ...prev,
                [storeKey]: {
                  ...base,
                  ...merged,
                  ...(guardStillActive ? { resetCreditsDetailStale: true } : {}),
                },
              };
            });
          });
          return committed ? data : null;
        } catch (err: unknown) {
          if (!isCurrentRequest()) {
            return null;
          }
          const message = err instanceof Error ? err.message : t('common.unknown_error');
          const committed = commitIfQuotaCacheCurrent(cacheGeneration, () => {
            setCodexQuota((prev) => {
              const active = getScopedQuotaState(CODEX_CONFIG, prev, row.raw);
              if (!active) return prev;
              return {
                ...prev,
                [storeKey]: {
                  ...active,
                  rateLimitResetCreditsError: message,
                  resetCreditsDetailStale: true,
                },
              };
            });
          });
          return committed
            ? { availableCount: null, credits: [], creditsObserved: false, error: message }
            : null;
        }
      })();

      const entry: CodexResetCreditRequestEntry = {
        promise: requestPromise,
        isCurrent: isCurrentRequest,
        quotaGenerationAtStart,
      };
      codexResetCreditDetailRequestsRef.current.set(storeKey, entry);
      void requestPromise.finally(() => {
        if (codexResetCreditDetailRequestsRef.current.get(storeKey) === entry) {
          codexResetCreditDetailRequestsRef.current.delete(storeKey);
        }
      });
      return requestPromise;
    },
    [authFilesRequestScope, connectionFingerprint, setCodexQuota, t]
  );

  useLayoutEffect(() => {
    if (detailDrawerBodyRef.current) {
      if (detailAnchorRef.current) {
        return;
      }
      detailDrawerBodyRef.current.scrollTop = 0;
    }
  }, [detailTab, selectedRowKey]);

  useEffect(() => {
    if (!detailAnchor || !selectedRowKey) return;
    if (detailTab !== 'quota') return;
    if (selectedRow?.provider === CODEX_CONFIG.type && detailAnchor.id === 'reset-records') {
      const storeKey = CODEX_CONFIG.getStoreKey?.(selectedRow.raw) ?? selectedRow.fileName;
      const lockKey = buildCodexResetCreditLockKey({
        connectionFingerprint,
        accountId: resolveCodexChatgptAccountId(selectedRow.raw),
        storeKey,
      });
      if (!getCodexResetPendingIntent(lockKey)) {
        void loadCodexResetCreditDetails(selectedRow);
      }
    }
    let cancelled = false;
    let attempts = 0;

    const tryScroll = () => {
      if (cancelled) return;
      const container = detailDrawerBodyRef.current;
      if (!container) {
        if (++attempts < 10) {
          setTimeout(tryScroll, 40);
        }
        return;
      }
      const target = container.querySelector<HTMLElement>(
        '[data-account-quota-reset-records="true"], [data-quota-evidence-panel="reset"], #quota-reset-records'
      );
      if (target) {
        target.scrollIntoView({ behavior: 'smooth', block: 'start' });
        detailAnchorRef.current = null;
        setDetailAnchor(null);
      } else if (++attempts < 10) {
        setTimeout(tryScroll, 40);
      } else {
        container.scrollTo({ top: container.scrollHeight, behavior: 'smooth' });
        detailAnchorRef.current = null;
        setDetailAnchor(null);
      }
    };

    const timer = setTimeout(tryScroll, 40);

    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [
    connectionFingerprint,
    detailAnchor,
    detailTab,
    loadCodexResetCreditDetails,
    selectedRow,
    selectedRowKey,
  ]);

  useEffect(() => {
    if (loading || error || !selectedRowKey || selectedRow) return;
    setSelectedRowKey(null);
    setDetailTab('overview');
  }, [error, loading, selectedRow, selectedRowKey]);

  // Shared bounded quota-snapshot coordinator (write -> query -> state merge)
  // reused by the detail quota tab and Claude list rows. Respects the Manager
  // Server batch caps (400 write entries/mutations, 200 queried accounts),
  // coalesces concurrent same-signature requests per row with ref-counted
  // cancellation so aborting one caller never cancels another, and commits only
  // by completion token so a slower request cannot clobber a newer commit.
  const synchronizeAccountQuotaSnapshots = useCallback(
    async (
      rows: AccountRow[],
      controller: AbortController,
      isCurrentRequest: () => boolean,
      options: { includePreviousPeriodEvidence?: boolean; allowUpgrade?: boolean } = {}
    ): Promise<{
      windowsByRowKey: Map<string, AccountQuotaSnapshotWindow[]>;
      degradedRowKeys: Set<string>;
    } | null> => {
      const includePreviousPeriodEvidence = options.includePreviousPeriodEvidence !== false;
      const allowUpgrade = options.allowUpgrade !== false;
      const MAX_WRITE_ENTRIES = 400;
      const MAX_WRITE_MUTATIONS = 400;
      const MAX_QUERY_ACCOUNTS = 200;
      if (rows.length === 0) {
        return { windowsByRowKey: new Map(), degradedRowKeys: new Set() };
      }

      const connectionGen = quotaSnapshotConnectionGenRef.current;
      const waiterToken = Symbol('quota-snapshot-waiter');
      const isBatchConnectionCurrent = () =>
        quotaSnapshotConnectionGenRef.current === connectionGen;
      const uniqueRowsByKey = new Map<string, AccountRow>();
      rows.forEach((row) => {
        if (!uniqueRowsByKey.has(row.selectionKey)) {
          uniqueRowsByKey.set(row.selectionKey, row);
        }
      });
      const uniqueRows = Array.from(uniqueRowsByKey.values());

      const rowWriteEntriesByKey = new Map<string, AccountQuotaSnapshotWriteEntry[]>();
      for (const row of uniqueRows) {
        const localDefinitions = quotaWindowDefinitionsByRowKey.get(row.selectionKey) ?? [];
        if (row.provider === CODEX_CONFIG.type) {
          const entries: AccountQuotaSnapshotWriteEntry[] = [];
          const activeQuota = getActiveCodexQuota(row.raw);
          const apiObservation = getQuotaSnapshotObservation(row);
          if (apiObservation) {
            const apiDefinitions = buildCodexSnapshotDefinitions(row, activeQuota);
            entries.push(
              ...buildAccountQuotaSnapshotWriteEntries(
                [row],
                new Map([[row.selectionKey, apiDefinitions]]),
                {
                  getCodexQuota: () => activeQuota,
                  getObservation: () => apiObservation,
                }
              )
            );
          }
          const headerObservation = getCodexHeaderQuotaSnapshotObservation(row);
          if (headerObservation) {
            const headerQuota = buildObservedCodexQuotaState(
              row.raw,
              getEffectiveCodexHeaderSnapshot(row.raw),
              t,
              headerSnapshotGeneratedAtMs
            );
            const headerDefinitions = buildCodexSnapshotDefinitions(row, headerQuota);
            entries.push(
              ...buildAccountQuotaSnapshotWriteEntries(
                [row],
                new Map([[row.selectionKey, headerDefinitions]]),
                {
                  getCodexQuota: () => headerQuota,
                  getObservation: () => headerObservation,
                }
              )
            );
          }
          rowWriteEntriesByKey.set(row.selectionKey, entries);
        } else {
          rowWriteEntriesByKey.set(
            row.selectionKey,
            buildAccountQuotaSnapshotWriteEntries(
              [row],
              new Map([[row.selectionKey, localDefinitions]]),
              {
                getGenericQuota: (targetRow) =>
                  getScopedGenericQuotaState(baseQuotaStores.genericQuota ?? {}, targetRow.raw),
                getObservation: getQuotaSnapshotObservation,
              }
            )
          );
        }
      }

      const queryAccounts = buildAccountQuotaSnapshotQueryAccounts(uniqueRows);
      const queryAccountByRowKey = new Map(
        queryAccounts.map((account) => [account.row_key, account] as const)
      );
      type RowOutcome = {
        windows?: AccountQuotaSnapshotWindow[];
        hasItem: boolean;
        degraded: boolean;
      } | null;
      type InFlightEntry = {
        connectionGen: number;
        startToken: number;
        signature: string;
        includePreviousPeriodEvidence: boolean;
        batchAbortController: AbortController;
        batchEntries: Array<{ waiters: Set<symbol> }>;
        waiters: Set<symbol>;
        promise: Promise<RowOutcome>;
      };

      const joinedEntries: Array<{ rowKey: string; entry: InFlightEntry }> = [];
      const newRows: AccountRow[] = [];
      const newRowEntries = new Map<
        string,
        { entry: InFlightEntry; resolve: (outcome: RowOutcome) => void }
      >();
      const batchAbortController = new AbortController();
      const batchEntries: Array<{ waiters: Set<symbol> }> = [];

      const rowWriteSigByKey = new Map<string, string>();
      for (const row of uniqueRows) {
        const rowKey = row.selectionKey;
        const writeEntries = rowWriteEntriesByKey.get(rowKey) ?? [];
        const writeSig = writeEntries.length > 0 ? JSON.stringify(writeEntries) : '';
        if (writeSig) {
          rowWriteSigByKey.set(rowKey, writeSig);
        }
        const signature = JSON.stringify({
          writeEntries,
          queryAccount: queryAccountByRowKey.get(rowKey) ?? null,
        });
        const existing = quotaSnapshotInFlightRef.current.get(rowKey);
        if (
          existing &&
          existing.connectionGen === connectionGen &&
          existing.signature === signature &&
          !existing.batchAbortController.signal.aborted
        ) {
          existing.waiters.add(waiterToken);
          joinedEntries.push({ rowKey, entry: existing });
          continue;
        }
        const startToken = quotaSnapshotSyncTokenRef.current + 1;
        quotaSnapshotSyncTokenRef.current = startToken;
        let resolveOutcome!: (outcome: RowOutcome) => void;
        const promise = new Promise<RowOutcome>((resolve) => {
          resolveOutcome = resolve;
        });
        const entry: InFlightEntry = {
          connectionGen,
          startToken,
          signature,
          includePreviousPeriodEvidence,
          batchAbortController,
          batchEntries,
          waiters: new Set([waiterToken]),
          promise,
        };
        batchEntries.push(entry);
        quotaSnapshotInFlightRef.current.set(rowKey, entry);
        newRows.push(row);
        newRowEntries.set(rowKey, { entry, resolve: resolveOutcome });
        joinedEntries.push({ rowKey, entry });
      }

      const releaseWaiter = () => {
        const seenBatches = new Set<AbortController>();
        joinedEntries.forEach(({ entry }) => {
          entry.waiters.delete(waiterToken);
          if (
            !seenBatches.has(entry.batchAbortController) &&
            entry.batchEntries.every((candidate) => candidate.waiters.size === 0)
          ) {
            seenBatches.add(entry.batchAbortController);
            entry.batchAbortController.abort();
          }
        });
      };
      if (controller.signal.aborted) {
        releaseWaiter();
        return null;
      }
      controller.signal.addEventListener('abort', releaseWaiter, { once: true });

      if (newRows.length > 0) {
        void (async () => {
          const batchSignal = batchAbortController.signal;
          const isBatchActive = () => isBatchConnectionCurrent() && !batchSignal.aborted;
          const rowsNeedingWrite = newRows.filter((row) => {
            const writeSig = rowWriteSigByKey.get(row.selectionKey);
            if (!writeSig) return false;
            return quotaSnapshotLastWrittenSigRef.current.get(row.selectionKey) !== writeSig;
          });
          const expectedWriteEntriesByRowKey = new Map<string, number>();
          const succeededWriteEntriesByRowKey = new Map<string, number>();
          const rowHasWriteWindows = new Set<string>();
          newRows.forEach((row) => {
            const entries = rowWriteEntriesByKey.get(row.selectionKey) ?? [];
            if (entries.some((entry) => entry.windows.length > 0)) {
              rowHasWriteWindows.add(row.selectionKey);
            }
          });
          const failedWriteRowKeys = new Set<string>();
          const outcomes = new Map<string, Exclude<RowOutcome, null>>();

          try {
            if (rowsNeedingWrite.length > 0) {
              let batch: AccountQuotaSnapshotWriteEntry[] = [];
              let batchMutations = 0;
              const flushWriteBatch = async () => {
                if (batch.length === 0) return;
                const currentBatch = batch;
                batch = [];
                batchMutations = 0;
                try {
                  await accountQuotaSnapshotApi.write(
                    featureAvailability.managerServiceBase,
                    managementKey,
                    currentBatch,
                    batchSignal
                  );
                  if (!isBatchActive()) return;
                  currentBatch.forEach((entry) => {
                    if (!entry.row_key) return;
                    succeededWriteEntriesByRowKey.set(
                      entry.row_key,
                      (succeededWriteEntriesByRowKey.get(entry.row_key) ?? 0) + 1
                    );
                  });
                } catch {
                  if (!isBatchActive()) return;
                  currentBatch.forEach((entry) => {
                    if (entry.row_key) {
                      failedWriteRowKeys.add(entry.row_key);
                    }
                  });
                  // Snapshot persistence is additive. A write failure must not
                  // block reading previously persisted lifecycle evidence.
                }
              };
              for (const row of rowsNeedingWrite) {
                const rowEntries = rowWriteEntriesByKey.get(row.selectionKey) ?? [];
                if (rowEntries.length === 0) continue;
                expectedWriteEntriesByRowKey.set(row.selectionKey, rowEntries.length);
                const rowMutations = rowEntries.reduce(
                  (sum, entry) =>
                    sum + Math.max(1, entry.windows.length + (entry.removed_windows?.length ?? 0)),
                  0
                );
                if (
                  batch.length > 0 &&
                  rowEntries.length <= MAX_WRITE_ENTRIES &&
                  rowMutations <= MAX_WRITE_MUTATIONS &&
                  (batch.length + rowEntries.length > MAX_WRITE_ENTRIES ||
                    batchMutations + rowMutations > MAX_WRITE_MUTATIONS)
                ) {
                  await flushWriteBatch();
                  if (!isBatchActive()) return;
                }
                for (const entry of rowEntries) {
                  const entryMutations = Math.max(
                    1,
                    entry.windows.length + (entry.removed_windows?.length ?? 0)
                  );
                  if (
                    batch.length > 0 &&
                    (batch.length >= MAX_WRITE_ENTRIES ||
                      batchMutations + entryMutations > MAX_WRITE_MUTATIONS)
                  ) {
                    await flushWriteBatch();
                    if (!isBatchActive()) return;
                  }
                  batch.push(entry);
                  batchMutations += entryMutations;
                }
              }
              await flushWriteBatch();
              if (!isBatchActive()) return;
              rowsNeedingWrite.forEach((row) => {
                const rowKey = row.selectionKey;
                const writeSig = rowWriteSigByKey.get(rowKey);
                const expected = expectedWriteEntriesByRowKey.get(rowKey) ?? 0;
                const succeeded = succeededWriteEntriesByRowKey.get(rowKey) ?? 0;
                if (writeSig && expected > 0 && succeeded === expected && !failedWriteRowKeys.has(rowKey)) {
                  quotaSnapshotLastWrittenSigRef.current.set(rowKey, writeSig);
                } else {
                  quotaSnapshotLastWrittenSigRef.current.delete(rowKey);
                }
              });
            }

            const batchQueryAccounts = newRows
              .map((row) => queryAccountByRowKey.get(row.selectionKey))
              .filter(
                (account): account is NonNullable<typeof account> => account !== undefined
              );
            for (let offset = 0; offset < batchQueryAccounts.length; offset += MAX_QUERY_ACCOUNTS) {
              const batch = batchQueryAccounts.slice(offset, offset + MAX_QUERY_ACCOUNTS);
              try {
                const queryOptions = includePreviousPeriodEvidence
                  ? { includeInactive: true }
                  : { includeInactive: true, includePreviousPeriodEvidence: false };
                const snapshotResponse = await accountQuotaSnapshotApi.query(
                  featureAvailability.managerServiceBase,
                  managementKey,
                  batch,
                  queryOptions,
                  batchSignal
                );
                if (!isBatchActive()) return;
                for (const account of batch) {
                  const item = snapshotResponse.items.find(
                    (candidate) => candidate.row_key === account.row_key
                  );
                  if (item) {
                    if (item.windows.length === 0 && rowHasWriteWindows.has(account.row_key)) {
                      quotaSnapshotLastWrittenSigRef.current.delete(account.row_key);
                    }
                    outcomes.set(account.row_key, {
                      windows: item.windows,
                      hasItem: true,
                      degraded: failedWriteRowKeys.has(account.row_key),
                    });
                  } else {
                    if (rowHasWriteWindows.has(account.row_key)) {
                      quotaSnapshotLastWrittenSigRef.current.delete(account.row_key);
                    }
                    // Missing row item preserves any cached evidence while
                    // preventing unverified extrapolation from reopening.
                    outcomes.set(account.row_key, {
                      hasItem: false,
                      degraded: true,
                    });
                  }
                }
              } catch {
                if (!isBatchActive()) return;
                batch.forEach((account) => {
                  outcomes.set(account.row_key, {
                    hasItem: false,
                    degraded: true,
                  });
                });
                // Older Manager Server versions or transient query failures must
                // not block the existing usage query path.
              }
            }

            if (!isBatchActive()) return;

            // Rows that had no query account still propagate write failures.
            newRows.forEach((row) => {
              if (!outcomes.has(row.selectionKey) && failedWriteRowKeys.has(row.selectionKey)) {
                outcomes.set(row.selectionKey, {
                  hasItem: false,
                  degraded: true,
                });
              }
            });

            const windowsToCommit = new Map<string, AccountQuotaSnapshotWindow[]>();
            const degradedDelta = new Map<string, boolean>();
            const resolvedOutcomes = new Map<string, RowOutcome>();

            let downgradedSelectedDetailRow = false;
            newRowEntries.forEach(({ entry }, rowKey) => {
              const outcome = outcomes.get(rowKey);
              if (!outcome) {
                resolvedOutcomes.set(rowKey, null);
                return;
              }
              const prevCommitted = lastCommittedQuotaSnapshotRef.current.get(rowKey);
              if (entry.startToken >= (prevCommitted?.token ?? 0)) {
                const resolvedWindows = outcome.hasItem
                  ? outcome.windows
                  : prevCommitted?.windows;
                const hasWindows = outcome.hasItem || Boolean(prevCommitted?.hasWindows);
                lastCommittedQuotaSnapshotRef.current.set(rowKey, {
                  token: entry.startToken,
                  windows: resolvedWindows,
                  hasWindows,
                  degraded: outcome.degraded,
                });
                if (outcome.hasItem && resolvedWindows) {
                  windowsToCommit.set(rowKey, resolvedWindows);
                  if (
                    !includePreviousPeriodEvidence &&
                    rowKey === selectedDetailRowKeyRef.current
                  ) {
                    accountWindowUsageLoadRef.current = null;
                    downgradedSelectedDetailRow = true;
                  }
                }
                degradedDelta.set(rowKey, outcome.degraded);
                resolvedOutcomes.set(rowKey, {
                  windows: resolvedWindows,
                  hasItem: hasWindows,
                  degraded: outcome.degraded,
                });
              } else if (prevCommitted) {
                // A newer sync already committed; return the winning snapshot so
                // callers do not drop back to stale initial definitions.
                resolvedOutcomes.set(rowKey, {
                  windows: prevCommitted.windows,
                  hasItem: prevCommitted.hasWindows,
                  degraded: prevCommitted.degraded,
                });
              } else {
                resolvedOutcomes.set(rowKey, outcome);
              }
            });

            if (windowsToCommit.size > 0) {
              setQuotaSnapshotWindowsByRowKey((current) => {
                let changed = false;
                const next = new Map(current);
                windowsToCommit.forEach((windows, rowKey) => {
                  const existing = current.get(rowKey);
                  if (existing && JSON.stringify(existing) === JSON.stringify(windows)) {
                    return;
                  }
                  changed = true;
                  next.set(rowKey, windows);
                });
                return changed ? next : current;
              });
            }
            if (downgradedSelectedDetailRow) {
              setQuotaDetailSnapshotDowngradeRevision((rev) => rev + 1);
            }
            if (degradedDelta.size > 0) {
              setQuotaSnapshotDegradedRowKeys((current) => {
                let changed = false;
                const next = new Set(current);
                degradedDelta.forEach((shouldDegrade, rowKey) => {
                  if (shouldDegrade !== current.has(rowKey)) {
                    changed = true;
                  }
                  if (shouldDegrade) next.add(rowKey);
                  else next.delete(rowKey);
                });
                return changed ? next : current;
              });
            }

            newRowEntries.forEach(({ entry, resolve }, rowKey) => {
              if (quotaSnapshotInFlightRef.current.get(rowKey) === entry) {
                quotaSnapshotInFlightRef.current.delete(rowKey);
              }
              resolve(resolvedOutcomes.get(rowKey) ?? null);
            });
          } finally {
            newRowEntries.forEach(({ entry, resolve }, rowKey) => {
              if (quotaSnapshotInFlightRef.current.get(rowKey) === entry) {
                quotaSnapshotInFlightRef.current.delete(rowKey);
              }
              resolve(null);
            });
          }
        })();
      }

      try {
        const settled = await Promise.all(
          joinedEntries.map(async ({ rowKey, entry }) => ({
            rowKey,
            outcome: await entry.promise,
          }))
        );
        if (!isCurrentRequest() || !isBatchConnectionCurrent()) {
          return null;
        }
        const windowsByRowKey = new Map<string, AccountQuotaSnapshotWindow[]>();
        const degradedRowKeys = new Set<string>();
        settled.forEach(({ rowKey, outcome }) => {
          if (!outcome) return;
          if (outcome.hasItem && outcome.windows) {
            windowsByRowKey.set(rowKey, outcome.windows);
          }
          if (outcome.degraded) {
            degradedRowKeys.add(rowKey);
          }
        });
        if (includePreviousPeriodEvidence && allowUpgrade) {
          const rowsNeedingPreviousPeriod = uniqueRows.filter((row) =>
            joinedEntries.some(
              ({ rowKey, entry }) =>
                rowKey === row.selectionKey && !entry.includePreviousPeriodEvidence
            )
          );
          if (rowsNeedingPreviousPeriod.length > 0) {
            const upgraded = await synchronizeAccountQuotaSnapshots(
              rowsNeedingPreviousPeriod,
              controller,
              isCurrentRequest,
              { includePreviousPeriodEvidence: true, allowUpgrade: false }
            );
            if (!upgraded || !isCurrentRequest() || !isBatchConnectionCurrent()) {
              return null;
            }
            upgraded.windowsByRowKey.forEach((windows, rowKey) => {
              windowsByRowKey.set(rowKey, windows);
            });
            rowsNeedingPreviousPeriod.forEach((row) => {
              if (upgraded.degradedRowKeys.has(row.selectionKey)) {
                degradedRowKeys.add(row.selectionKey);
              } else {
                degradedRowKeys.delete(row.selectionKey);
              }
            });
          }
        }
        return { windowsByRowKey, degradedRowKeys };
      } finally {
        controller.signal.removeEventListener('abort', releaseWaiter);
        releaseWaiter();
      }
    },
    [
      baseQuotaStores.genericQuota,
      buildCodexSnapshotDefinitions,
      featureAvailability.managerServiceBase,
      getActiveCodexQuota,
      getCodexHeaderQuotaSnapshotObservation,
      getEffectiveCodexHeaderSnapshot,
      getQuotaSnapshotObservation,
      headerSnapshotGeneratedAtMs,
      managementKey,
      quotaWindowDefinitionsByRowKey,
      t,
    ]
  );

  const loadAccountWindowUsage = useCallback(async () => {
    const requestId = accountWindowUsageReqIdRef.current + 1;
    accountWindowUsageReqIdRef.current = requestId;
    accountWindowUsageAbortRef.current?.abort();
    accountWindowUsageAbortRef.current = null;

    // A capability re-check only invalidates in-flight requests; it must not
    // discard the last verified windows or the snapshot write they carry.
    if (featureAvailability.checking) return;
    if (!managerStorageAvailable || !selectedRow) {
      setAccountWindowUsageByKey(new Map());
      setAccountWindowUsageQueryContext(null);
      setAccountWindowUsageError('');
      return;
    }

    const controller = new AbortController();
    accountWindowUsageAbortRef.current = controller;
    const queryAsOfMs = Date.now();
    const initialDefinitions =
      effectiveQuotaWindowDefinitionsByRowKey.get(selectedRow.selectionKey) ??
      buildAccountQuotaWindowDefinitions(buildQuotaDisplayWindows(selectedRow));
    let entries = buildAccountWindowUsageTargetEntries(
      [selectedRow],
      new Map([[selectedRow.selectionKey, initialDefinitions]]),
      queryAsOfMs
    );
    const isCurrentRequest = () =>
      accountWindowUsageReqIdRef.current === requestId && !controller.signal.aborted;
    setAccountWindowUsageError('');
    try {
      const localDefinitions = quotaWindowDefinitionsByRowKey.get(selectedRow.selectionKey) ?? [];
      const snapshotSync = await synchronizeAccountQuotaSnapshots(
        [selectedRow],
        controller,
        isCurrentRequest
      );
      if (!isCurrentRequest()) return;
      const rawSnapshotWindows = snapshotSync?.windowsByRowKey.get(selectedRow.selectionKey);
      if (rawSnapshotWindows) {
        const snapshotWindows = filterPersistedAccountQuotaSnapshotsForRow(
          selectedRow,
          rawSnapshotWindows
        );
        const mergedDefinitions = mergeQuotaSnapshotWindowsForRow(
          selectedRow.provider,
          localDefinitions,
          snapshotWindows,
          snapshotSync?.degradedRowKeys.has(selectedRow.selectionKey) ?? false
        );
        entries = buildAccountWindowUsageTargetEntries(
          [selectedRow],
          new Map([[selectedRow.selectionKey, mergedDefinitions]]),
          queryAsOfMs
        );
      }
      if (!featureAvailability.requestMonitoringAvailable) {
        if (!isCurrentRequest()) return;
        setAccountWindowUsageByKey(new Map());
        setAccountWindowUsageQueryContext(null);
        setAccountWindowUsageError('');
        return;
      }
      if (entries.length === 0) {
        if (!isCurrentRequest()) return;
        setAccountWindowUsageByKey(new Map());
        return;
      }
      const items = await loadWindowUsage(
        featureAvailability.managerServiceBase,
        managementKey,
        entries,
        controller.signal
      );
      if (!isCurrentRequest()) return;
      setAccountWindowUsageQueryContext({
        rowKey: selectedRow.selectionKey,
        identitySignature: selectedRowIdentitySignature,
        asOfMs: queryAsOfMs,
      });
      setAccountWindowUsageByKey(buildAccountWindowUsageByKey(entries, items));
    } catch (err: unknown) {
      if (!isCurrentRequest()) return;
      setAccountWindowUsageError(
        err instanceof Error ? err.message : t('notification.load_failed')
      );
    } finally {
      if (isCurrentRequest() && accountWindowUsageAbortRef.current === controller) {
        accountWindowUsageAbortRef.current = null;
        if (accountWindowUsageLoadRef.current?.pendingRefresh) {
          setWindowUsageCatchUpRevision((current) => current + 1);
        }
      }
    }
  }, [
    buildQuotaDisplayWindows,
    effectiveQuotaWindowDefinitionsByRowKey,
    featureAvailability.checking,
    featureAvailability.managerServiceBase,
    featureAvailability.requestMonitoringAvailable,
    managementKey,
    managerStorageAvailable,
    mergeQuotaSnapshotWindowsForRow,
    quotaWindowDefinitionsByRowKey,
    selectedRow,
    selectedRowIdentitySignature,
    synchronizeAccountQuotaSnapshots,
    t,
  ]);

  const loadUsageValues = useCallback(async () => {
    if (!selectedRow) return;
    const requestId = usageValuesRequestIdRef.current + 1;
    usageValuesRequestIdRef.current = requestId;
    const commitRows = (rows: UsageValueRow[]) => {
      if (usageValuesRequestIdRef.current !== requestId) return;
      setUsageRows(rows);
    };
    const fallback = () => {
      commitRows(buildUsageValueRowsFromRecent([selectedRow]));
    };

    if (
      featureAvailability.checking ||
      !featureAvailability.requestMonitoringAvailable ||
      !featureAvailability.managerServiceBase ||
      !managementKey
    ) {
      fallback();
      return;
    }

    try {
      const toMs = Date.now();
      const authIndex = selectedRow.authIndex ? String(selectedRow.authIndex) : '';
      const provider = selectedRow.provider?.trim();
      const response = await monitoringAnalyticsApi.getAnalytics(
        featureAvailability.managerServiceBase,
        managementKey,
        {
          from_ms: toMs - ACCOUNT_OVERVIEW_ACTIVITY_RANGE_MS,
          to_ms: toMs,
          now_ms: toMs,
          filters: {
            auth_files: [selectedRow.fileName],
            ...(authIndex ? { auth_indices: [authIndex] } : {}),
            ...(provider && provider !== 'unknown' ? { providers: [provider] } : {}),
          },
          include: {
            summary: true,
            account_stats: true,
          },
        }
      );
      const stats: MonitoringAnalyticsAccountStatRow[] = response.account_stats ?? [];
      const monitoringRow = buildUsageValueRowFromMonitoringSummary(
        selectedRow,
        response.summary,
        stats
      );
      commitRows([monitoringRow]);
    } catch {
      fallback();
    }
  }, [
    featureAvailability.checking,
    featureAvailability.managerServiceBase,
    featureAvailability.requestMonitoringAvailable,
    managementKey,
    selectedRow,
  ]);

  useEffect(() => {
    if (activeView !== 'accounts' || detailTab !== 'overview' || !selectedRowKey) return;
    if (usageValuesAutoLoadKeyRef.current === usageValuesAutoLoadKey) return;
    usageValuesAutoLoadKeyRef.current = usageValuesAutoLoadKey;
    void loadUsageValues();
  }, [activeView, detailTab, loadUsageValues, selectedRowKey, usageValuesAutoLoadKey]);

  const loadAccountHistory = useCallback(
    async (
      targetEntries?: AccountHistoryTargetEntry[]
    ): Promise<Map<string, AccountHistoryLoadOutcome>> => {
      const entries = targetEntries ?? accountHistoryTargets;
      const mergeResult = targetEntries !== undefined;
      const controllerRef = mergeResult ? accountHistoryTargetAbortRef : accountHistoryAutoAbortRef;
      const managerServiceBase = featureAvailability.managerServiceBase;
      const capturedSwrScopeKey = accountHistorySwrScopeKey;
      const capturedSwrQueryKey = accountHistorySwrQueryKey;
      const capturedCanUseSwrCache = canUseAccountHistorySwrCache;
      const outcomes = new Map<string, AccountHistoryLoadOutcome>();
      if (!mergeResult) {
        const activeRowKeys = new Set(entries.map((entry) => entry.rowKey));
        accountHistoryRequestVersionsRef.current = retainAccountHistoryRowKeys(
          accountHistoryRequestVersionsRef.current,
          activeRowKeys
        );
        const retainedHistory = retainAccountHistoryRowKeys(
          accountHistoryByRowKeyRef.current,
          activeRowKeys
        );
        accountHistoryByRowKeyRef.current = retainedHistory;
        setAccountHistoryByRowKey((current) => retainAccountHistoryRowKeys(current, activeRowKeys));
        setAccountHistoryErrorsByRowKey((current) =>
          retainAccountHistoryRowKeys(current, activeRowKeys)
        );
      }
      if (
        !mergeResult &&
        controllerRef.current &&
        accountHistoryAutoRequestContextKeyRef.current === accountHistoryAutoContextKey
      ) {
        return outcomes;
      }
      controllerRef.current?.abort();
      controllerRef.current = null;
      if (!mergeResult) {
        accountHistoryAutoRequestContextKeyRef.current = null;
      }

      if (
        featureAvailability.checking ||
        !featureAvailability.requestMonitoringAvailable ||
        !managerServiceBase ||
        !managementKey ||
        entries.length === 0
      ) {
        // A temporary monitoring capability check must not blank already loaded
        // history. Connection changes are cleared by the connection-scope effect.
        if (!mergeResult && entries.length === 0) {
          accountHistoryByRowKeyRef.current = new Map();
          setAccountHistoryByRowKey((current) => (current.size === 0 ? current : new Map()));
        }
        setAccountHistoryLoading(accountHistoryPendingRequestsRef.current.size > 0);
        setAccountHistoryErrorsByRowKey((current) => {
          if (!mergeResult) return current.size === 0 ? current : new Map();
          const next = new Map(current);
          entries.forEach((entry) => next.delete(entry.rowKey));
          return next.size === current.size ? current : next;
        });
        return outcomes;
      }

      const controller = new AbortController();
      controllerRef.current = controller;
      if (!mergeResult) {
        accountHistoryAutoRequestContextKeyRef.current = accountHistoryAutoContextKey;
      }
      const requestToken = Symbol('account-history-request');
      accountHistoryPendingRequestsRef.current.add(requestToken);
      const requestVersions = new Map<string, symbol>();
      entries.forEach((entry) => {
        const version = Symbol(entry.rowKey);
        accountHistoryRequestVersionsRef.current.set(entry.rowKey, version);
        requestVersions.set(entry.rowKey, version);
      });
      setAccountHistoryLoading(true);
      setAccountHistoryErrorsByRowKey((current) => {
        const next = new Map(current);
        entries.forEach((entry) => next.delete(entry.rowKey));
        return next.size === current.size ? current : next;
      });
      const swrWriteToken = capturedCanUseSwrCache
        ? captureSwrWriteToken(capturedSwrScopeKey, capturedSwrQueryKey)
        : undefined;
      try {
        const priorityRowKeys = (() => {
          const detailKey = selectedDetailRowKeyRef.current;
          if (!detailKey || currentPageRowKeySetRef.current.has(detailKey)) {
            return currentPageRowKeySetRef.current;
          }
          const combined = new Set(currentPageRowKeySetRef.current);
          combined.add(detailKey);
          return combined;
        })();
        const { visibleBatches, backgroundBatches } = mergeResult
          ? {
              visibleBatches: buildAccountHistoryTargetBatches(entries),
              backgroundBatches: [] as AccountHistoryTargetEntry[][],
            }
          : partitionAccountHistoryTargetBatches(entries, priorityRowKeys);
        const commitBatchOutcome = (
          batch: AccountHistoryTargetEntry[],
          response: MonitoringAccountHistoryResponse | null,
          error: string
        ) => {
          if (controller.signal.aborted) return;
          const batchHistory = response
            ? buildAccountHistoryByRowKey(batch, response.items, response.generated_at_ms)
            : null;
          const currentHistory = accountHistoryByRowKeyRef.current;
          const nextHistory = new Map(currentHistory);
          let historyChanged = false;
          batch.forEach((entry) => {
            const requestVersion = requestVersions.get(entry.rowKey);
            if (accountHistoryRequestVersionsRef.current.get(entry.rowKey) !== requestVersion) {
              return;
            }
            if (!batchHistory) {
              outcomes.set(entry.rowKey, { status: 'error', error });
              return;
            }
            outcomes.set(entry.rowKey, { status: 'success' });
            const nextItem = batchHistory.get(entry.rowKey);
            if (nextItem) {
              nextHistory.set(entry.rowKey, {
                item: nextItem,
                identitySignature: accountHistoryIdentityByRowKey.get(entry.rowKey) ?? '',
              });
              historyChanged = true;
            } else if (nextHistory.delete(entry.rowKey)) {
              historyChanged = true;
            }
          });
          if (historyChanged) {
            accountHistoryByRowKeyRef.current = nextHistory;
            setAccountHistoryByRowKey(nextHistory);
          }
          setAccountHistoryErrorsByRowKey((current) => {
            let changed = false;
            const next = new Map(current);
            batch.forEach((entry) => {
              const requestVersion = requestVersions.get(entry.rowKey);
              if (accountHistoryRequestVersionsRef.current.get(entry.rowKey) !== requestVersion) {
                return;
              }
              if (!batchHistory) {
                if (next.get(entry.rowKey) !== error) {
                  next.set(entry.rowKey, error);
                  changed = true;
                }
              } else if (next.delete(entry.rowKey)) {
                changed = true;
              }
            });
            return changed ? next : current;
          });
        };
        const runBatches = async (targetBatches: AccountHistoryTargetEntry[][]) => {
          if (targetBatches.length === 0 || controller.signal.aborted) return;
          await mapWithConcurrency(
            targetBatches,
            MAX_CONCURRENT_ACCOUNT_HISTORY_REQUESTS,
            async (batch) => {
              try {
                const response = await monitoringAnalyticsApi.getAccountHistory(
                  managerServiceBase,
                  managementKey,
                  {
                    accounts: batch.map((entry) => entry.target),
                  },
                  controller.signal
                );
                commitBatchOutcome(batch, response, '');
              } catch (err: unknown) {
                if (controller.signal.aborted) throw err;
                const error =
                  err instanceof Error && err.message ? err.message : t('notification.load_failed');
                commitBatchOutcome(batch, null, error);
              }
            }
          );
        };
        await runBatches(visibleBatches);
        await runBatches(backgroundBatches);
        if (controller.signal.aborted) return outcomes;
        const merged = accountHistoryByRowKeyRef.current;
        if (
          capturedCanUseSwrCache &&
          merged.size > 0 &&
          isMountedRef.current &&
          accountHistorySwrScopeKeyRef.current === capturedSwrScopeKey
        ) {
          writeSwrSnapshot<AccountHistorySwrEntries>(
            capturedSwrScopeKey,
            capturedSwrQueryKey,
            Array.from(merged.entries()),
            swrWriteToken
          );
        }
        return outcomes;
      } catch (err: unknown) {
        const requestWasAborted = controller.signal.aborted;
        if (!requestWasAborted) controller.abort();
        if (requestWasAborted) return outcomes;
        const message =
          err instanceof Error && err.message ? err.message : t('notification.load_failed');
        entries.forEach((entry) => {
          const requestVersion = requestVersions.get(entry.rowKey);
          if (accountHistoryRequestVersionsRef.current.get(entry.rowKey) === requestVersion) {
            outcomes.set(entry.rowKey, { status: 'error', error: message });
          }
        });
        setAccountHistoryErrorsByRowKey((current) => {
          const next = new Map(current);
          entries.forEach((entry) => {
            const requestVersion = requestVersions.get(entry.rowKey);
            if (accountHistoryRequestVersionsRef.current.get(entry.rowKey) === requestVersion) {
              next.set(entry.rowKey, message);
            }
          });
          return next;
        });
        return outcomes;
      } finally {
        if (controllerRef.current === controller) {
          controllerRef.current = null;
          if (!mergeResult) {
            accountHistoryAutoRequestContextKeyRef.current = null;
          }
        }
        accountHistoryPendingRequestsRef.current.delete(requestToken);
        setAccountHistoryLoading(accountHistoryPendingRequestsRef.current.size > 0);
      }
    },
    [
      accountHistoryAutoContextKey,
      accountHistoryIdentityByRowKey,
      accountHistorySwrQueryKey,
      accountHistorySwrScopeKey,
      accountHistoryTargets,
      canUseAccountHistorySwrCache,
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      managementKey,
      t,
    ]
  );

  useEffect(() => {
    if (activeView !== 'accounts') {
      accountHistoryAutoLoadKeyRef.current = null;
      accountHistoryAutoAbortRef.current?.abort();
      accountHistoryAutoAbortRef.current = null;
      accountHistoryAutoRequestContextKeyRef.current = null;
      return;
    }
    if (accountHistoryAutoLoadKeyRef.current === accountHistoryAutoLoadKey) return;
    accountHistoryAutoLoadKeyRef.current = accountHistoryAutoLoadKey;
    void loadAccountHistory();
  }, [accountHistoryAutoLoadKey, activeView, loadAccountHistory]);

  const loadDetailEvents = useCallback(
    async (
      row: AccountRow,
      options: { append?: boolean; beforeMs?: number | null; beforeId?: number | null } = {}
    ) => {
      const append = options.append === true;
      const requestId = detailEventsRequestIdRef.current + 1;
      detailEventsRequestIdRef.current = requestId;
      const shouldCommit = () => detailEventsRequestIdRef.current === requestId;

      setDetailEventsRowKey(row.selectionKey);
      if (!append) {
        setDetailEvents([]);
        setDetailEventsSummary(null);
        setDetailEventsRecentFailure(null);
        setDetailEventsTotalCount(0);
        setDetailEventsHasMore(false);
        setDetailEventsNextBeforeMs(null);
        setDetailEventsNextBeforeId(null);
      }
      setDetailEventsError('');

      if (
        featureAvailability.checking ||
        !featureAvailability.requestMonitoringAvailable ||
        !featureAvailability.managerServiceBase ||
        !managementKey
      ) {
        setDetailEventsLoading(false);
        return;
      }

      if (append) setDetailEventsAppending(true);
      else setDetailEventsLoading(true);
      try {
        const toMs = Date.now();
        const authIndex = row.authIndex ? String(row.authIndex) : '';
        const provider = row.provider?.trim();
        const response = await monitoringAnalyticsApi.getAnalytics(
          featureAvailability.managerServiceBase,
          managementKey,
          {
            from_ms: toMs - DETAIL_EVENTS_RANGE_MS,
            to_ms: toMs,
            now_ms: toMs,
            filters: {
              auth_files: [row.fileName],
              ...(authIndex ? { auth_indices: [authIndex] } : {}),
              ...(provider && provider !== 'unknown' ? { providers: [provider] } : {}),
            },
            include: {
              summary: true,
              summary_profile: 'compact',
              summary_percentiles: true,
              recent_failures: 1,
              events_page: {
                limit: DETAIL_EVENTS_LIMIT,
                before_ms: options.beforeMs ?? null,
                before_id: options.beforeId ?? null,
              },
              granularity: 'day',
            },
          }
        );
        if (!shouldCommit()) return;
        const eventsPage = response.events;
        const nextItems = eventsPage?.items ?? [];
        setDetailEvents((current) => (append ? [...current, ...nextItems] : nextItems));
        setDetailEventsSummary((current) => response.summary ?? (append ? current : null));
        setDetailEventsRecentFailure(
          (current) => response.recent_failures?.[0] ?? (append ? current : null)
        );
        setDetailEventsTotalCount(
          (current) =>
            eventsPage?.total_count ?? (append ? current + nextItems.length : nextItems.length)
        );
        setDetailEventsHasMore(eventsPage?.has_more === true);
        setDetailEventsNextBeforeMs(
          typeof eventsPage?.next_before_ms === 'number' && eventsPage.next_before_ms > 0
            ? eventsPage.next_before_ms
            : null
        );
        setDetailEventsNextBeforeId(
          typeof eventsPage?.next_before_id === 'number' && eventsPage.next_before_id > 0
            ? eventsPage.next_before_id
            : null
        );
      } catch (err: unknown) {
        if (!shouldCommit()) return;
        setDetailEventsError(err instanceof Error ? err.message : t('notification.load_failed'));
      } finally {
        if (shouldCommit()) {
          if (append) setDetailEventsAppending(false);
          else setDetailEventsLoading(false);
        }
      }
    },
    [
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      managementKey,
      t,
    ]
  );

  const refreshDetailEvents = useCallback(
    async (row: AccountRow) => {
      setDetailEventsRefreshing(true);
      try {
        await loadDetailEvents(row);
      } finally {
        setDetailEventsRefreshing(false);
      }
    },
    [loadDetailEvents]
  );

  useEffect(() => {
    if (detailTab !== 'diagnostics' || !selectedRow) return;
    if (detailEventsAutoLoadKeyRef.current === detailEventsAutoLoadKey) return;
    detailEventsAutoLoadKeyRef.current = detailEventsAutoLoadKey;
    void loadDetailEvents(selectedRow);
  }, [detailEventsAutoLoadKey, detailTab, loadDetailEvents, selectedRow]);

  const readCodexCooldowns = useCallback(
    (managerServiceBase: string, currentManagementKey: string) =>
      managerServiceBase
        ? usageServiceApi.getActiveQuotaCooldowns(managerServiceBase, currentManagementKey)
        : Promise.resolve<QuotaCooldownInfo[]>([]),
    []
  );

  const getCooldownLockKeys = useCallback(
    (row: AccountRow, capturedConnectionFingerprint = connectionFingerprint): string[] =>
      buildCodexResetCreditLockKeys({
        connectionFingerprint: capturedConnectionFingerprint,
        accountId: resolveCodexChatgptAccountId(row.raw),
        storeKey: CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName,
      }),
    [connectionFingerprint]
  );

  const hasBlockedCooldownTransaction = useCallback(
    (
      row: AccountRow,
      authIndex: string | null,
      capturedConnectionFingerprint = connectionFingerprint
    ): boolean => {
      const storeKey = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const requestKey = `${CODEX_CONFIG.type}:${storeKey}`;
      if (resettingQuotaKeysRef.current.has(requestKey)) {
        return true;
      }
      const lockKeys = getCooldownLockKeys(row, capturedConnectionFingerprint);
      if (
        lockKeys.some(
          (key) => isCodexResetCreditLockActive(key) || Boolean(getCodexResetPendingIntent(key))
        )
      ) {
        return true;
      }
      return hasCodexResetPendingIntentForCredential(capturedConnectionFingerprint, authIndex);
    },
    [connectionFingerprint, getCooldownLockKeys]
  );
  // The confirmation modal can outlive the render that opened it; read the
  // latest busy flags and reset-transaction state when it is confirmed instead
  // of trusting the closure captured at modal-open time.
  const proxyCooldownConfirmLatestRef = useRef({
    disableControls,
    configurationSaving,
    statusUpdating,
    batchFieldsUpdating,
    connectionFingerprint,
    hasBlockedCooldownTransaction,
    rows,
  });
  proxyCooldownConfirmLatestRef.current = {
    disableControls,
    configurationSaving,
    statusUpdating,
    batchFieldsUpdating,
    connectionFingerprint,
    hasBlockedCooldownTransaction,
    rows,
  };

  const readCodexCooldownBaseline = useCallback(
    async (row: AccountRow): Promise<CodexCooldownTarget | null> => {
      const authIndex = normalizeAuthIndex(row.authIndex);
      if (
        row.provider !== CODEX_CONFIG.type ||
        row.runtimeOnly ||
        !authIndex ||
        classifyCodexCooldownIdentity(row.raw, null) !== 'matching'
      ) {
        return null;
      }
      const { managerServiceBase, managementKey: currentManagementKey } =
        cooldownContextRef.current;
      const hasCachedCooldown =
        readCodexGatewayCooldown(row.raw).quota ||
        row.raw.disabled === true ||
        Array.from(quotaCooldownsRef.current.values()).some(
          (cooldown) =>
            cooldown.owner === CODEX_COOLDOWN_OWNER &&
            cooldown.provider === CODEX_CONFIG.type &&
            cooldown.authFileName === row.fileName &&
            normalizeAuthIndex(cooldown.authIndex) === authIndex
        );
      if (!hasCachedCooldown && (quotaCooldownsLoadedRef.current || !managerServiceBase)) {
        return null;
      }
      const [liveFiles, liveCooldowns] = await Promise.all([
        authFilesApi.list(authFilesRequestScope).then((res) => res?.files ?? []),
        readCodexCooldowns(managerServiceBase, currentManagementKey),
      ]);
      const matches = liveFiles.filter(
        (file) => resolveCredentialIdentity(file).authIndex === authIndex
      );
      if (matches.length !== 1 || !hasSameCodexCredentialIdentity(row.raw, matches[0])) {
        return null;
      }
      return getCodexCooldownTarget(matches[0], liveCooldowns);
    },
    [authFilesRequestScope, readCodexCooldowns]
  );

  const reloadCooldownState = useCallback(
    async (options: { files?: boolean; cooldowns?: boolean; silent?: boolean }): Promise<boolean> => {
      const tasks: Array<Promise<unknown>> = [];
      if (options.files) {
        tasks.push(loadFiles({ silent: options.silent ?? true, throwOnError: true }));
      }
      if (options.cooldowns) {
        tasks.push(loadQuotaCooldowns({ throwOnError: true }));
      }
      if (tasks.length === 0) return true;
      const results = await Promise.allSettled(tasks);
      return results.every((result) => result.status === 'fulfilled');
    },
    [loadFiles, loadQuotaCooldowns]
  );

  const syncCodexCooldown = useCallback(
    async (params: {
      row: AccountRow;
      target: CodexCooldownTarget;
      capturedConnectionFingerprint: string;
      capturedConnectionEpoch: number;
      capturedScopeGeneration: number;
      skipReload?: boolean;
      extraIsCurrent?: () => boolean;
    }): Promise<{ outcome: CodexCooldownOutcome; reloadSucceeded: boolean }> => {
      const {
        row,
        target,
        capturedConnectionFingerprint,
        capturedConnectionEpoch,
        capturedScopeGeneration,
        skipReload = false,
        extraIsCurrent,
      } = params;
      const { managerServiceBase: capturedManagerServiceBase, managementKey: capturedManagementKey } =
        cooldownContextRef.current;
      const capturedRequestScope = authFilesRequestScope;
      const isScopeCurrent = () => {
        const current = cooldownContextRef.current;
        return (
          isMountedRef.current &&
          connectionEpochRef.current === capturedConnectionEpoch &&
          cooldownScopeGenerationRef.current === capturedScopeGeneration &&
          current.connectionFingerprint === capturedConnectionFingerprint &&
          current.managerServiceBase === capturedManagerServiceBase &&
          current.managementKey === capturedManagementKey &&
          (extraIsCurrent ? extraIsCurrent() : true)
        );
      };
      const isCurrent = () =>
        isScopeCurrent() &&
        !hasBlockedCooldownTransaction(row, target.authIndex, capturedConnectionFingerprint);

      const outcome = await reconcileCodexCooldown({
        target,
        isCurrent,
        readInventory: () =>
          authFilesApi.list(capturedRequestScope).then((res) => (Array.isArray(res?.files) ? res.files : [])),
        readCooldowns: () => readCodexCooldowns(capturedManagerServiceBase, capturedManagementKey),
        resetGateway: async (authIndex) => {
          const response = await authFilesApi.resetQuota(authIndex, capturedRequestScope);
          return response?.status === 'ok';
        },
        recoverManager: async (record) => {
          if (!capturedManagerServiceBase) return false;
          const response = await usageServiceApi.recoverQuotaCooldown(
            capturedManagerServiceBase,
            capturedManagementKey,
            {
              authFileName: record.authFileName,
              authIndex: target.authIndex,
              provider: 'codex',
              mode: 'conditional',
              cooldownId: record.cooldownId,
              updatedAtMs: record.updatedAtMs,
              ...(target.accountId ? { expectedAccountId: target.accountId } : {}),
              ...(target.accountSnapshot
                ? { expectedAccountSnapshot: target.accountSnapshot }
                : {}),
            }
          );
          return response?.recovered === true;
        },
      });

      let reloadSucceeded = true;
      if (!skipReload && shouldReloadAfterCooldown(outcome) && isScopeCurrent()) {
        reloadSucceeded = await reloadCooldownState({
          files: outcome.gateway !== 'not_attempted' || outcome.manager !== 'not_attempted',
          cooldowns:
            Boolean(capturedManagerServiceBase) && outcome.manager !== 'not_attempted',
          silent: true,
        });
      }
      return { outcome, reloadSucceeded };
    },
    [authFilesRequestScope, hasBlockedCooldownTransaction, readCodexCooldowns, reloadCooldownState]
  );

  const clearCodexCooldown = useCallback(
    (row: AccountRow) => {
      if (row.provider !== CODEX_CONFIG.type || row.runtimeOnly) return;
      const authIndex = normalizeAuthIndex(row.authIndex);
      const storeKey = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const requestKey = `${CODEX_CONFIG.type}:${storeKey}`;
      if (
        clearingCodexCooldownKeysRef.current.has(requestKey) ||
        disableControls ||
        configurationSaving ||
        statusUpdating ||
        batchFieldsUpdating
      ) {
        return;
      }
      const rawName = row.accountLabel || row.fileName;
      const displayName = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
      if (hasBlockedCooldownTransaction(row, authIndex)) {
        showNotification(
          t('codex_quota.cooldown_clear_blocked_reset', { name: displayName }),
          'warning'
        );
        return;
      }

      showConfirmation({
        title: t('codex_quota.cooldown_clear_confirm_title'),
        message: t('codex_quota.cooldown_clear_confirm_message', { name: displayName }),
        confirmText: t('codex_quota.cooldown_clear_button'),
        cancelText: t('common.cancel'),
        onConfirm: () => {
          if (clearingCodexCooldownKeysRef.current.has(requestKey)) return;
          if (hasBlockedCooldownTransaction(row, authIndex)) {
            showNotification(
              t('codex_quota.cooldown_clear_blocked_reset', { name: displayName }),
              'warning'
            );
            return;
          }

          const capturedConnectionFingerprint = connectionFingerprint;
          const capturedConnectionEpoch = connectionEpochRef.current;
          const capturedScopeGeneration = cooldownScopeGenerationRef.current;
          const capturedRequestScope = authFilesRequestScope;
          const {
            managerServiceBase: capturedManagerServiceBase,
            managementKey: capturedManagementKey,
          } = cooldownContextRef.current;
          const isClearContextCurrent = () => {
            const current = cooldownContextRef.current;
            return (
              isMountedRef.current &&
              connectionEpochRef.current === capturedConnectionEpoch &&
              cooldownScopeGenerationRef.current === capturedScopeGeneration &&
              current.connectionFingerprint === capturedConnectionFingerprint &&
              current.managerServiceBase === capturedManagerServiceBase &&
              current.managementKey === capturedManagementKey
            );
          };

          clearingCodexCooldownKeysRef.current.add(requestKey);
          setClearingCodexCooldownKeys((prev) => new Set(prev).add(requestKey));

          void (async () => {
            try {
              if (!authIndex) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              const [liveFiles, liveCooldowns] = await Promise.all([
                authFilesApi
                  .list(capturedRequestScope)
                  .then((res) => (Array.isArray(res?.files) ? res.files : [])),
                readCodexCooldowns(capturedManagerServiceBase, capturedManagementKey),
              ]);
              if (!isClearContextCurrent()) return;
              if (hasBlockedCooldownTransaction(row, authIndex, capturedConnectionFingerprint)) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_reset', { name: displayName }),
                  'warning'
                );
                return;
              }

              const matchingFiles = liveFiles.filter(
                (file) => resolveCredentialIdentity(file).authIndex === authIndex
              );
              if (
                matchingFiles.length !== 1 ||
                !hasSameCodexCredentialIdentity(row.raw, matchingFiles[0])
              ) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              const liveFile = matchingFiles[0];
              const matchingManagerCooldowns = liveCooldowns.filter(
                (cooldown) =>
                  cooldown.owner === CODEX_COOLDOWN_OWNER &&
                  cooldown.provider === CODEX_CONFIG.type &&
                  cooldown.authFileName === liveFile.name &&
                  normalizeAuthIndex(cooldown.authIndex) === authIndex
              );
              const gatewayInfo = readCodexGatewayCooldown(liveFile);
              if (matchingManagerCooldowns.some((cooldown) => cooldown.earlyRecoveryBlocked)) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_pre_disabled', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (
                matchingManagerCooldowns.length > 1 ||
                classifyCodexCooldownIdentity(liveFile, matchingManagerCooldowns[0] ?? null) !==
                  'matching'
              ) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (
                gatewayInfo.blocked ||
                (liveFile.disabled === true && matchingManagerCooldowns.length === 0)
              ) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_status', { name: displayName }),
                  'warning'
                );
                return;
              }
              const baselineTarget = getCodexCooldownTarget(liveFile, liveCooldowns);
              if (!baselineTarget) {
                await reloadCooldownState({
                  files: true,
                  cooldowns: Boolean(capturedManagerServiceBase),
                  silent: true,
                });
                if (isClearContextCurrent()) {
                  showNotification(
                    t('codex_quota.cooldown_clear_no_longer_active', { name: displayName }),
                    'info'
                  );
                }
                return;
              }

              const refreshStartedAtMs = Date.now();
              const quotaResult = await refreshQuotaWithConfig({
                config: CODEX_SUMMARY_CONFIG,
                file: liveFile,
                setQuota: setCodexQuota,
                t,
                isCurrent: beginAccountQuotaRequest(
                  quotaRequestVersionsRef.current,
                  `${CODEX_CONFIG.type}:${storeKey}`
                ),
                requestScope: capturedRequestScope,
                currentState: getScopedQuotaState(CODEX_CONFIG, baseQuotaStores.codexQuota, liveFile),
              });
              if (!isClearContextCurrent()) return;
              if (!quotaResult || quotaResult.status !== 'success') {
                const errorMessage =
                  quotaResult?.status === 'error'
                    ? quotaResult.error
                    : t('common.unknown_error');
                showNotification(
                  t('codex_quota.cooldown_clear_failed', {
                    name: displayName,
                    message: errorMessage,
                  }),
                  'error'
                );
                return;
              }

              const rowWithLiveQuota: AccountRow = {
                ...row,
                raw: liveFile,
                quota: {
                  ...row.quota,
                  status: 'ok',
                  fetchedAtMs: quotaResult.state.fetchedAtMs ?? row.quota.fetchedAtMs,
                  observedAtMs: quotaResult.state.observedAtMs ?? row.quota.observedAtMs,
                  failedAtMs: undefined,
                  errorStatus: undefined,
                  error: undefined,
                },
              };
              if (
                hasBlockingCodexCooldownDiagnostics(
                  rowWithLiveQuota,
                  requestEvidenceBySelectionKey.get(row.selectionKey),
                  getFreshCodexHeaderSnapshot(liveFile),
                  refreshStartedAtMs
                )
              ) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_status', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (
                !canReconcileCodexCooldownFromQuota(
                  quotaResult.state,
                  quotaResult.data.mainRateLimitHealthy
                )
              ) {
                showNotification(
                  t('codex_quota.cooldown_clear_still_exhausted', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (hasBlockedCooldownTransaction(row, authIndex, capturedConnectionFingerprint)) {
                showNotification(
                  t('codex_quota.cooldown_clear_blocked_reset', { name: displayName }),
                  'warning'
                );
                return;
              }

              const { outcome, reloadSucceeded } = await syncCodexCooldown({
                row: rowWithLiveQuota,
                target: baselineTarget,
                capturedConnectionFingerprint,
                capturedConnectionEpoch,
                capturedScopeGeneration,
              });
              if (!isClearContextCurrent()) return;

              if (outcome.status === 'complete_success') {
                invalidateCodexCredentialStatusForSelectionKeys([row.selectionKey], {
                  supersedeAuthenticationActionEvidence: true,
                  supersedeQuotaActionEvidence: true,
                  supersedeCooldownEvidence: true,
                });
                setListWindowUsageRefreshRevision((current) => current + 1);
                if (selectedRowKeyRef.current === row.selectionKey) {
                  setAccountQuotaRefreshRevision((current) => current + 1);
                }
                showNotification(
                  reloadSucceeded
                    ? t('codex_quota.cooldown_clear_success', { name: displayName })
                    : t('codex_quota.cooldown_clear_failed', {
                        name: displayName,
                        message: t('notification.refresh_failed'),
                      }),
                  reloadSucceeded ? 'success' : 'warning'
                );
                return;
              }

              if (outcome.status === 'stale_cancelled') {
                await reloadCooldownState({
                  files: true,
                  cooldowns: Boolean(capturedManagerServiceBase),
                  silent: true,
                });
                if (isClearContextCurrent()) {
                  showNotification(
                    t('codex_quota.cooldown_clear_no_longer_active', { name: displayName }),
                    'warning'
                  );
                }
                return;
              }

              showNotification(
                t('codex_quota.cooldown_clear_failed', {
                  name: displayName,
                  message: t('common.unknown_error'),
                }),
                'error'
              );
            } catch (err: unknown) {
              if (!isClearContextCurrent()) return;
              const message = err instanceof Error ? err.message : t('common.unknown_error');
              showNotification(
                t('codex_quota.cooldown_clear_failed', { name: displayName, message }),
                'error'
              );
            } finally {
              if (
                isMountedRef.current &&
                connectionEpochRef.current === capturedConnectionEpoch
              ) {
                clearingCodexCooldownKeysRef.current.delete(requestKey);
                setClearingCodexCooldownKeys((prev) => {
                  if (!prev.has(requestKey)) return prev;
                  const next = new Set(prev);
                  next.delete(requestKey);
                  return next;
                });
              }
            }
          })();
        },
      });
    },
    [
      accountDisplayMode,
      authFilesRequestScope,
      baseQuotaStores.codexQuota,
      batchFieldsUpdating,
      configurationSaving,
      connectionFingerprint,
      disableControls,
      getFreshCodexHeaderSnapshot,
      hasBlockedCooldownTransaction,
      invalidateCodexCredentialStatusForSelectionKeys,
      readCodexCooldowns,
      reloadCooldownState,
      requestEvidenceBySelectionKey,
      setCodexQuota,
      showConfirmation,
      showNotification,
      statusUpdating,
      syncCodexCooldown,
      t,
    ]
  );

  const readClaudeCooldownBaseline = useCallback(
    async (row: AccountRow): Promise<ClaudeCooldownTarget | null> => {
      const authIndex = normalizeAuthIndex(row.authIndex);
      if (
        row.provider !== CLAUDE_CONFIG.type ||
        row.runtimeOnly ||
        !authIndex ||
        hasBlockingClaudeCredentialStatus(row.raw)
      ) {
        return null;
      }
      const { managerServiceBase, managementKey: currentManagementKey } =
        cooldownContextRef.current;
      const hasCachedCooldown =
        row.raw.disabled === true ||
        Array.from(quotaCooldownsRef.current.values()).some(
          (cooldown) =>
            cooldown.owner === CLAUDE_COOLDOWN_OWNER &&
            cooldown.provider === CLAUDE_CONFIG.type &&
            cooldown.authFileName === row.fileName &&
            normalizeAuthIndex(cooldown.authIndex) === authIndex
        );
      if (!hasCachedCooldown && (quotaCooldownsLoadedRef.current || !managerServiceBase)) {
        return null;
      }
      if (!managerServiceBase) return null;
      const [liveFiles, liveCooldowns] = await Promise.all([
        authFilesApi.list(authFilesRequestScope).then((res) => (Array.isArray(res?.files) ? res.files : [])),
        readCodexCooldowns(managerServiceBase, currentManagementKey),
      ]);
      const matches = liveFiles.filter(
        (file) => resolveCredentialIdentity(file).authIndex === authIndex
      );
      if (matches.length !== 1 || !hasSameClaudeCredentialIdentity(row.raw, matches[0])) {
        return null;
      }
      return getClaudeCooldownTarget(matches[0], liveCooldowns);
    },
    [authFilesRequestScope, readCodexCooldowns]
  );

  const syncClaudeCooldown = useCallback(
    async (params: {
      target: ClaudeCooldownTarget;
      capturedConnectionFingerprint: string;
      capturedConnectionEpoch: number;
      capturedScopeGeneration: number;
      skipReload?: boolean;
      extraIsCurrent?: () => boolean;
    }): Promise<{ outcome: ClaudeCooldownOutcome; reloadSucceeded: boolean }> => {
      const {
        target,
        capturedConnectionFingerprint,
        capturedConnectionEpoch,
        capturedScopeGeneration,
        skipReload = false,
        extraIsCurrent,
      } = params;
      const { managerServiceBase: capturedManagerServiceBase, managementKey: capturedManagementKey } =
        cooldownContextRef.current;
      const capturedRequestScope = authFilesRequestScope;
      const isScopeCurrent = () => {
        const current = cooldownContextRef.current;
        return (
          isMountedRef.current &&
          connectionEpochRef.current === capturedConnectionEpoch &&
          cooldownScopeGenerationRef.current === capturedScopeGeneration &&
          current.connectionFingerprint === capturedConnectionFingerprint &&
          current.managerServiceBase === capturedManagerServiceBase &&
          current.managementKey === capturedManagementKey &&
          (extraIsCurrent ? extraIsCurrent() : true)
        );
      };

      const outcome = await reconcileClaudeCooldown({
        target,
        isCurrent: isScopeCurrent,
        readInventory: () =>
          authFilesApi.list(capturedRequestScope).then((res) => (Array.isArray(res?.files) ? res.files : [])),
        readCooldowns: () => readCodexCooldowns(capturedManagerServiceBase, capturedManagementKey),
        recoverManager: async (record) => {
          if (
            !capturedManagerServiceBase ||
            typeof record.cooldownId !== 'number' ||
            typeof record.updatedAtMs !== 'number'
          ) {
            return { recovered: false, reason: 'stale_generation' };
          }
          const response = await usageServiceApi.recoverQuotaCooldown(
            capturedManagerServiceBase,
            capturedManagementKey,
            {
              authFileName: record.authFileName,
              authIndex: target.authIndex,
              provider: 'claude',
              mode: 'conditional',
              cooldownId: record.cooldownId,
              updatedAtMs: record.updatedAtMs,
              ...(target.accountSnapshot
                ? { expectedAccountSnapshot: target.accountSnapshot }
                : {}),
            }
          );
          return {
            recovered: response?.recovered === true,
            ...(response?.reason ? { reason: response.reason } : {}),
          };
        },
      });

      let reloadSucceeded = true;
      if (!skipReload && outcome.manager !== 'not_attempted' && isScopeCurrent()) {
        reloadSucceeded = await reloadCooldownState({
          files: outcome.status === 'complete_success',
          cooldowns: Boolean(capturedManagerServiceBase),
          silent: true,
        });
      }
      return { outcome, reloadSucceeded };
    },
    [authFilesRequestScope, readCodexCooldowns, reloadCooldownState]
  );

  const clearClaudeCooldown = useCallback(
    (row: AccountRow) => {
      if (row.provider !== CLAUDE_CONFIG.type || row.runtimeOnly) return;
      const authIndex = normalizeAuthIndex(row.authIndex);
      const storeKey = CLAUDE_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const requestKey = `${CLAUDE_CONFIG.type}:${storeKey}`;
      if (
        clearingClaudeCooldownKeysRef.current.has(requestKey) ||
        disableControls ||
        configurationSaving ||
        statusUpdating ||
        batchFieldsUpdating
      ) {
        return;
      }
      const rawName = row.accountLabel || row.fileName;
      const displayName = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);

      showConfirmation({
        title: t('claude_quota.cooldown_clear_confirm_title'),
        message: t('claude_quota.cooldown_clear_confirm_message', { name: displayName }),
        confirmText: t('claude_quota.cooldown_clear_button'),
        cancelText: t('common.cancel'),
        onConfirm: () => {
          if (clearingClaudeCooldownKeysRef.current.has(requestKey)) return;
          const {
            managerServiceBase: capturedManagerServiceBase,
            managementKey: capturedManagementKey,
            connectionFingerprint: capturedConnectionFingerprint,
          } = cooldownContextRef.current;
          const capturedConnectionEpoch = connectionEpochRef.current;
          const capturedScopeGeneration = cooldownScopeGenerationRef.current;
          const capturedRequestScope = authFilesRequestScope;
          const isClearContextCurrent = () => {
            const current = cooldownContextRef.current;
            return (
              isMountedRef.current &&
              connectionEpochRef.current === capturedConnectionEpoch &&
              cooldownScopeGenerationRef.current === capturedScopeGeneration &&
              current.connectionFingerprint === capturedConnectionFingerprint &&
              current.managerServiceBase === capturedManagerServiceBase &&
              current.managementKey === capturedManagementKey
            );
          };

          clearingClaudeCooldownKeysRef.current.add(requestKey);
          setClearingClaudeCooldownKeys((prev) => new Set(prev).add(requestKey));
          void (async () => {
            try {
              if (!authIndex || !capturedManagerServiceBase) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              const [liveFiles, liveCooldowns] = await Promise.all([
                authFilesApi
                  .list(capturedRequestScope)
                  .then((res) => (Array.isArray(res?.files) ? res.files : [])),
                readCodexCooldowns(capturedManagerServiceBase, capturedManagementKey),
              ]);
              if (!isClearContextCurrent()) return;

              const matchedFiles = liveFiles.filter(
                (file) => resolveCredentialIdentity(file).authIndex === authIndex
              );
              if (
                matchedFiles.length !== 1 ||
                !hasSameClaudeCredentialIdentity(row.raw, matchedFiles[0])
              ) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              const liveFile = matchedFiles[0];
              const matchingManagerCooldowns = liveCooldowns.filter(
                (cooldown) =>
                  cooldown.owner === CLAUDE_COOLDOWN_OWNER &&
                  cooldown.provider === CLAUDE_CONFIG.type &&
                  cooldown.authFileName === liveFile.name &&
                  normalizeAuthIndex(cooldown.authIndex) === authIndex
              );
              if (matchingManagerCooldowns.some((cooldown) => cooldown.earlyRecoveryBlocked)) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_pre_disabled', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (
                matchingManagerCooldowns.length > 1 ||
                (matchingManagerCooldowns.length === 1 &&
                  classifyClaudeCooldownIdentity(liveFile, matchingManagerCooldowns[0]) !==
                    'matching')
              ) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_identity', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (hasBlockingClaudeCredentialStatus(liveFile)) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_status', { name: displayName }),
                  'warning'
                );
                return;
              }
              const baselineTarget = getClaudeCooldownTarget(liveFile, liveCooldowns);
              if (!baselineTarget) {
                await reloadCooldownState({
                  files: true,
                  cooldowns: true,
                  silent: true,
                });
                if (isClearContextCurrent()) {
                  showNotification(
                    t('claude_quota.cooldown_clear_no_longer_active', { name: displayName }),
                    'warning'
                  );
                }
                return;
              }

              const refreshStartedAtMs = Date.now();
              const isClaudeQuotaRequestCurrent = beginAccountQuotaRequest(
                quotaRequestVersionsRef.current,
                `${CLAUDE_CONFIG.type}:${storeKey}`
              );
              const quotaResult = await refreshQuotaWithConfig({
                config: CLAUDE_CONFIG,
                file: liveFile,
                setQuota: setClaudeQuota,
                t,
                isCurrent: isClaudeQuotaRequestCurrent,
                requestScope: capturedRequestScope,
                currentState: getScopedQuotaState(CLAUDE_CONFIG, baseQuotaStores.claudeQuota, liveFile),
              });
              if (!isClearContextCurrent() || !isClaudeQuotaRequestCurrent()) return;
              if (!quotaResult || quotaResult.status !== 'success') {
                showNotification(
                  t('claude_quota.cooldown_clear_failed', {
                    name: displayName,
                    message:
                      quotaResult?.status === 'error'
                        ? quotaResult.error
                        : t('common.unknown_error'),
                  }),
                  'error'
                );
                return;
              }

              const rowWithLiveQuota: AccountRow = {
                ...row,
                raw: liveFile,
                quota: {
                  ...row.quota,
                  status: 'ok',
                  fetchedAtMs: quotaResult.state.fetchedAtMs ?? row.quota.fetchedAtMs,
                  failedAtMs: undefined,
                  errorStatus: undefined,
                  error: undefined,
                },
              };
              if (
                hasBlockingClaudeCooldownDiagnostics(
                  rowWithLiveQuota,
                  requestEvidenceBySelectionKey.get(row.selectionKey),
                  refreshStartedAtMs
                )
              ) {
                showNotification(
                  t('claude_quota.cooldown_clear_blocked_status', { name: displayName }),
                  'warning'
                );
                return;
              }
              if (!isKnownHealthyClaudeQuota(quotaResult.state)) {
                showNotification(
                  t('claude_quota.cooldown_clear_still_exhausted', { name: displayName }),
                  'warning'
                );
                return;
              }

              const { outcome, reloadSucceeded } = await syncClaudeCooldown({
                target: baselineTarget,
                capturedConnectionFingerprint,
                capturedConnectionEpoch,
                capturedScopeGeneration,
              });
              if (!isClearContextCurrent()) return;

              if (outcome.status === 'complete_success') {
                setListWindowUsageRefreshRevision((current) => current + 1);
                if (selectedRowKeyRef.current === row.selectionKey) {
                  setAccountQuotaRefreshRevision((current) => current + 1);
                }
                showNotification(
                  reloadSucceeded
                    ? t('claude_quota.cooldown_clear_success', { name: displayName })
                    : t('claude_quota.quota_refreshed_still_paused', { name: displayName }),
                  reloadSucceeded ? 'success' : 'warning'
                );
                return;
              }

              if (outcome.status === 'stale_cancelled') {
                await reloadCooldownState({
                  files: true,
                  cooldowns: true,
                  silent: true,
                });
                if (isClearContextCurrent()) {
                  const reason = outcome.reason ?? '';
                  const messageKey =
                    reason === 'early_recovery_blocked' || reason === 'pre_disabled'
                      ? 'claude_quota.cooldown_clear_blocked_pre_disabled'
                      : reason === 'identity_mismatch' ||
                          reason === 'identity_conflict' ||
                          reason === 'missing_identity'
                        ? 'claude_quota.cooldown_clear_blocked_identity'
                        : reason === 'still_exhausted' || reason === 'quota_exhausted'
                          ? 'claude_quota.cooldown_clear_still_exhausted'
                          : reason === 'status_blocked' || reason === 'credential_failure'
                            ? 'claude_quota.cooldown_clear_blocked_status'
                            : 'claude_quota.cooldown_clear_no_longer_active';
                  showNotification(t(messageKey, { name: displayName }), 'warning');
                }
                return;
              }

              showNotification(
                t('claude_quota.cooldown_clear_failed', {
                  name: displayName,
                  message: t('common.unknown_error'),
                }),
                'error'
              );
            } catch (err: unknown) {
              if (!isClearContextCurrent()) return;
              const message = err instanceof Error ? err.message : t('common.unknown_error');
              showNotification(
                t('claude_quota.cooldown_clear_failed', { name: displayName, message }),
                'error'
              );
            } finally {
              if (
                isMountedRef.current &&
                connectionEpochRef.current === capturedConnectionEpoch
              ) {
                clearingClaudeCooldownKeysRef.current.delete(requestKey);
                setClearingClaudeCooldownKeys((prev) => {
                  if (!prev.has(requestKey)) return prev;
                  const next = new Set(prev);
                  next.delete(requestKey);
                  return next;
                });
              }
            }
          })();
        },
      });
    },
    [
      accountDisplayMode,
      authFilesRequestScope,
      baseQuotaStores.claudeQuota,
      batchFieldsUpdating,
      configurationSaving,
      disableControls,
      readCodexCooldowns,
      reloadCooldownState,
      requestEvidenceBySelectionKey,
      setClaudeQuota,
      showConfirmation,
      showNotification,
      statusUpdating,
      syncClaudeCooldown,
      t,
    ]
  );

  const clearProxyCooldown = useCallback(
    (row: AccountRow) => {
      if (row.runtimeOnly) return;
      const rawName = row.accountLabel || row.fileName;
      const displayName = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
      const authIndex = normalizeAuthIndex(row.authIndex);
      if (!authIndex) {
        showNotification(
          t('accounts.proxy_cooldown_clear_blocked_missing_identity', { name: displayName }),
          'warning'
        );
        return;
      }
      const requestKey = `${row.provider}:${authIndex}`;
      if (
        clearingProxyCooldownKeysRef.current.has(requestKey) ||
        disableControls ||
        configurationSaving ||
        statusUpdating ||
        batchFieldsUpdating
      ) {
        return;
      }
      const availability = getProxyCooldownClearAvailability(row.raw, {
        runtimeOnly: row.runtimeOnly,
        disabled: row.disabled,
      });
      if (!availability.visible) {
        const messageKey =
          availability.blockedReason === 'disabled'
            ? 'accounts.proxy_cooldown_clear_blocked_disabled'
            : availability.blockedReason === 'auth_or_policy_failure'
              ? 'accounts.proxy_cooldown_clear_blocked_auth'
              : 'accounts.proxy_cooldown_clear_no_longer_active';
        showNotification(
          t(messageKey, {
            name: displayName,
            defaultValue:
              availability.blockedReason === 'disabled'
                ? 'Credential {{name}} is explicitly disabled; enable it manually instead of clearing a proxy cooldown.'
                : availability.blockedReason === 'auth_or_policy_failure'
                  ? 'Credential {{name}} has an authentication or policy error; clearing a proxy cooldown will not resolve it.'
                  : 'No active proxy cooldown remains for {{name}}',
          }),
          availability.blockedReason === 'not_active' ? 'info' : 'warning'
        );
        return;
      }
      if (hasBlockedCooldownTransaction(row, authIndex)) {
        showNotification(
          t('codex_quota.cooldown_clear_blocked_reset', { name: displayName }),
          'warning'
        );
        return;
      }

      // Capture modal-open connection identity BEFORE showing confirmation so a
      // server/owner switch while the modal is open invalidates onConfirm.
      const openedConnectionEpoch = connectionEpochRef.current;
      const openedScopeGeneration = cooldownScopeGenerationRef.current;
      const openedConnectionFingerprint = connectionFingerprint;
      const openedRequestScope = authFilesRequestScope;
      const {
        managerServiceBase: openedManagerServiceBase,
        managementKey: openedManagementKey,
      } = cooldownContextRef.current;
      const isOpenedContextCurrent = () => {
        const current = cooldownContextRef.current;
        return (
          isMountedRef.current &&
          connectionEpochRef.current === openedConnectionEpoch &&
          cooldownScopeGenerationRef.current === openedScopeGeneration &&
          current.connectionFingerprint === openedConnectionFingerprint &&
          current.managerServiceBase === openedManagerServiceBase &&
          current.managementKey === openedManagementKey
        );
      };

      showConfirmation({
        title: t('accounts.proxy_cooldown_clear_confirm_title'),
        message: t('accounts.proxy_cooldown_clear_confirm_message', { name: displayName }),
        confirmText: t('accounts.proxy_cooldown_clear_button'),
        cancelText: t('common.cancel'),
        onConfirm: () => {
          if (!isOpenedContextCurrent()) return;
          if (clearingProxyCooldownKeysRef.current.has(requestKey)) return;
          const latest = proxyCooldownConfirmLatestRef.current;
          if (
            latest.disableControls ||
            latest.configurationSaving ||
            latest.statusUpdating ||
            latest.batchFieldsUpdating ||
            latest.hasBlockedCooldownTransaction(row, authIndex, latest.connectionFingerprint)
          ) {
            return;
          }

          clearingProxyCooldownKeysRef.current.add(requestKey);
          setClearingProxyCooldownKeys((prev) => new Set(prev).add(requestKey));

          void (async () => {
            try {
              const liveFiles = await authFilesApi
                .list(openedRequestScope, { v8Only: true })
                .then((res) => (Array.isArray(res?.files) ? res.files : []));
              if (!isOpenedContextCurrent()) return;

              // Fail closed if more than one live credential shares this auth_index.
              const authIndexFiles = liveFiles.filter(
                (file) =>
                  normalizeAuthIndex(file.authIndex ?? file['auth_index']) === authIndex
              );
              if (authIndexFiles.length > 1) {
                showNotification(
                  t('accounts.proxy_cooldown_clear_blocked_ambiguous_identity', {
                    name: displayName,
                  }),
                  'warning'
                );
                return;
              }
              const expectedProvider = String(row.provider ?? '').trim().toLowerCase();
              const expectedAccount = row.raw.email ?? row.raw.account;
              const expectedAccountId = row.raw.account_id ?? row.raw.accountId;
              // Always verify file name, provider and account identity — never
              // skip these checks for a single same-auth_index match.
              const matchedLive = authIndexFiles.filter((file) => {
                if (file.name !== row.fileName) return false;
                if (expectedProvider && normalizeAccountProvider(file) !== expectedProvider) {
                  return false;
                }
                if (expectedAccount) {
                  const fileAccount = file.email ?? file.account;
                  if (fileAccount !== expectedAccount) return false;
                }
                if (expectedAccountId) {
                  const fileAccountId = file.account_id ?? file.accountId;
                  if (fileAccountId !== expectedAccountId) return false;
                }
                return true;
              });
              if (matchedLive.length !== 1) {
                showNotification(
                  t('accounts.proxy_cooldown_clear_blocked_missing_identity', {
                    name: displayName,
                  }),
                  'warning'
                );
                return;
              }
              const liveFile = matchedLive[0];
              const liveAvailability = getProxyCooldownClearAvailability(liveFile, {
                disabled: liveFile.disabled === true,
              });
              if (!liveAvailability.visible) {
                if (liveAvailability.blockedReason === 'not_active') {
                  await reloadCooldownState({
                    files: true,
                    cooldowns: Boolean(openedManagerServiceBase),
                    silent: true,
                  }).catch(() => undefined);
                  if (isOpenedContextCurrent()) {
                    showNotification(
                      t('accounts.proxy_cooldown_clear_no_longer_active', { name: displayName }),
                      'info'
                    );
                  }
                  return;
                }
                // Disabled/auth failure means the cached cooldown state is stale:
                // refresh so the obsolete UI clears immediately.
                await reloadCooldownState({
                  files: true,
                  cooldowns: Boolean(openedManagerServiceBase),
                  silent: true,
                }).catch(() => undefined);
                if (!isOpenedContextCurrent()) return;
                showNotification(
                  t(
                    liveAvailability.blockedReason === 'disabled'
                      ? 'accounts.proxy_cooldown_clear_blocked_disabled'
                      : liveAvailability.blockedReason === 'runtime_only'
                        ? 'accounts.proxy_cooldown_clear_blocked_missing_identity'
                        : 'accounts.proxy_cooldown_clear_blocked_auth',
                    { name: displayName }
                  ),
                  'warning'
                );
                return;
              }

              // Final live eligibility check immediately before dispatch: read the
              // latest busy flags and effective rendered row state (including any
              // intervening inspection-disabled state) via refs.
              const finalLatest = proxyCooldownConfirmLatestRef.current;
              if (
                finalLatest.disableControls ||
                finalLatest.configurationSaving ||
                finalLatest.statusUpdating ||
                finalLatest.batchFieldsUpdating ||
                finalLatest.hasBlockedCooldownTransaction(
                  row,
                  authIndex,
                  finalLatest.connectionFingerprint
                )
              ) {
                return;
              }
              const latestRow = finalLatest.rows.find(
                (candidate) =>
                  candidate.fileName === row.fileName &&
                  normalizeAuthIndex(candidate.authIndex) === authIndex
              );
              if (!latestRow) {
                showNotification(
                  t('accounts.proxy_cooldown_clear_blocked_missing_identity', {
                    name: displayName,
                  }),
                  'warning'
                );
                return;
              }
              const liveRuntimeOnly = Boolean(liveFile.runtime_only ?? liveFile.runtimeOnly);
              if (latestRow.runtimeOnly || liveRuntimeOnly || latestRow.disabled) {
                await reloadCooldownState({
                  files: true,
                  cooldowns: Boolean(openedManagerServiceBase),
                  silent: true,
                }).catch(() => undefined);
                if (!isOpenedContextCurrent()) return;
                showNotification(
                  t(
                    latestRow.disabled
                      ? 'accounts.proxy_cooldown_clear_blocked_disabled'
                      : 'accounts.proxy_cooldown_clear_blocked_missing_identity',
                    { name: displayName }
                  ),
                  'warning'
                );
                return;
              }
              const latestAvailability = getProxyCooldownClearAvailability(liveFile, {
                disabled: latestRow.disabled,
                runtimeOnly: latestRow.runtimeOnly || liveRuntimeOnly,
              });
              if (!latestAvailability.visible) {
                await reloadCooldownState({
                  files: true,
                  cooldowns: Boolean(openedManagerServiceBase),
                  silent: true,
                }).catch(() => undefined);
                if (!isOpenedContextCurrent()) return;
                showNotification(
                  t(
                    latestAvailability.blockedReason === 'disabled'
                      ? 'accounts.proxy_cooldown_clear_blocked_disabled'
                      : latestAvailability.blockedReason === 'auth_or_policy_failure'
                        ? 'accounts.proxy_cooldown_clear_blocked_auth'
                        : 'accounts.proxy_cooldown_clear_no_longer_active',
                    { name: displayName }
                  ),
                  latestAvailability.blockedReason === 'not_active' ? 'info' : 'warning'
                );
                return;
              }

              await authFilesApi.resetQuota(authIndex, openedRequestScope);
              if (!isOpenedContextCurrent()) return;

              const reloadSucceeded = await reloadCooldownState({
                files: true,
                cooldowns: Boolean(openedManagerServiceBase),
                silent: true,
              });
              if (!isOpenedContextCurrent()) return;

              showNotification(
                reloadSucceeded
                  ? t('accounts.proxy_cooldown_clear_success', { name: displayName })
                  : t('accounts.proxy_cooldown_clear_failed', {
                      name: displayName,
                      message: t('notification.refresh_failed'),
                    }),
                reloadSucceeded ? 'success' : 'warning'
              );
            } catch (err: unknown) {
              if (!isOpenedContextCurrent()) return;
              const status = readHttpStatus(err);
              if (status === 404) {
                if (isResourceNotFoundError(err)) {
                  // CPA v8 returns 404 {"error":"auth not found"} when the
                  // credential was deleted/rotated concurrently. Refresh the
                  // inventory and surface a failure, not an unsupported backend.
                  await reloadCooldownState({
                    files: true,
                    cooldowns: Boolean(openedManagerServiceBase),
                    silent: true,
                  }).catch(() => undefined);
                  if (!isOpenedContextCurrent()) return;
                  showNotification(
                    t('accounts.proxy_cooldown_clear_failed', {
                      name: displayName,
                      message:
                        err instanceof Error ? err.message : t('common.unknown_error'),
                    }),
                    'error'
                  );
                  return;
                }
              }
              if (status === 405 || status === 501 || status === 404) {
                showNotification(
                  t('accounts.proxy_cooldown_clear_unsupported', { name: displayName }),
                  'error'
                );
                return;
              }
              const message = err instanceof Error ? err.message : t('common.unknown_error');
              showNotification(
                t('accounts.proxy_cooldown_clear_failed', { name: displayName, message }),
                'error'
              );
            } finally {
              if (
                isMountedRef.current &&
                connectionEpochRef.current === openedConnectionEpoch
              ) {
                clearingProxyCooldownKeysRef.current.delete(requestKey);
                setClearingProxyCooldownKeys((prev) => {
                  if (!prev.has(requestKey)) return prev;
                  const next = new Set(prev);
                  next.delete(requestKey);
                  return next;
                });
              }
            }
          })();
        },
      });
    },
    [
      accountDisplayMode,
      authFilesRequestScope,
      batchFieldsUpdating,
      configurationSaving,
      connectionFingerprint,
      disableControls,
      hasBlockedCooldownTransaction,
      reloadCooldownState,
      showConfirmation,
      showNotification,
      statusUpdating,
      t,
    ]
  );

  const refreshQuotaForRow = useCallback(
    async (
      row: AccountRow,
      mode: AccountQuotaRefreshMode = 'summary',
      options: {
        batchCooldown?: { reloadFiles: boolean; reloadCooldowns: boolean };
        reconcileClaudeCooldown?: boolean;
      } = {}
    ): Promise<AccountQuotaRefreshOutcome> => {
      const capability = resolveCredentialQuotaCapability(row);
      if (!capability.supported) return { status: 'ignored' };
      const refreshWithConfig = <TState, TData>(
        config: QuotaConfig<TState, TData>,
        setQuota: QuotaSetter<TState>,
        currentState?: TState
      ) => {
        const storeKey = config.getStoreKey?.(row.raw) ?? row.fileName;
        return refreshQuotaWithConfig({
          config,
          file: row.raw,
          setQuota,
          t,
          isCurrent: beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${config.type}:${storeKey}`
          ),
          requestScope: authFilesRequestScope,
          currentState,
        });
      };
      switch (row.provider) {
        case CODEX_CONFIG.type: {
          // Any ordinary Codex quota refresh supersedes a standalone reset-credit
          // read for the same credential. Keep the request generations separate
          // so a summary refresh cannot make an older dedicated response look
          // current, while still forcing a fresh dedicated read before mutation.
          const key = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
          const refreshStartedAtMs = Date.now();
          const cacheGenerationAtStart = captureQuotaCacheGeneration();
          const capturedConnectionFingerprint = connectionFingerprint;
          const capturedConnectionEpoch = connectionEpochRef.current;
          const capturedScopeGeneration = cooldownScopeGenerationRef.current;
          const expectedAccountId = resolveCodexChatgptAccountId(row.raw);
          const authIndex = normalizeAuthIndex(row.authIndex);
          const lockKey = buildCodexResetCreditLockKey({
            connectionFingerprint: capturedConnectionFingerprint,
            accountId: expectedAccountId,
            storeKey: key,
          });
          const resetLockedAtStart = hasBlockedCooldownTransaction(
            row,
            authIndex,
            capturedConnectionFingerprint
          );
          let cooldownBaseline: CodexCooldownTarget | null = null;
          if (!resetLockedAtStart) {
            try {
              cooldownBaseline = await readCodexCooldownBaseline(row);
            } catch {
              cooldownBaseline = null;
            }
          }
          beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CODEX_CONFIG.type}:reset-credits:${key}`
          );
          codexResetCreditDetailRequestsRef.current.delete(key);
          const config = mode === 'detail' ? CODEX_CONFIG : CODEX_SUMMARY_CONFIG;
          const result = await refreshWithConfig(
            config,
            setCodexQuota,
            getScopedQuotaState(CODEX_CONFIG, baseQuotaStores.codexQuota, row.raw)
          );
          const outcome = toAccountQuotaRefreshOutcome(result);
          if (!result || result.status !== 'success') return outcome;
          const pendingIntent = getCodexResetPendingIntent(lockKey);
          if (pendingIntent && mode === 'detail') {
            const liveReconcileResult = {
              availableCount: result.data.rateLimitResetCreditsAvailableCount,
              credits: result.data.rateLimitResetCredits,
              rawCredits: result.data.rateLimitResetCreditsRaw,
              payloadAccountId: result.data.rateLimitResetCreditsPayloadAccountId,
              creditsObserved: result.data.rateLimitResetCreditsObserved === true,
              isRealtime: result.data.rateLimitResetCreditsIsRealtime === true,
              error: result.data.rateLimitResetCreditsError,
            };
            const reconciliation = reconcileCodexResetUnknownOutcome({
              targetCreditId: pendingIntent.creditId,
              targetExpiresAtMs: pendingIntent.expiresAtMs,
              expectedAccountId,
              liveResult: liveReconcileResult,
            });
            applyPendingIntentReconciliationToStorage({
              lockKey,
              pendingIntentTransactionId: pendingIntent.transactionId,
              reconciliation,
              liveResult: liveReconcileResult,
              nowMs: Date.now(),
            });
            if (!reconciliation.isTerminal) {
              commitIfQuotaCacheCurrent(cacheGenerationAtStart, () => {
                setCodexQuota((prev) => {
                  const current = getScopedQuotaState(CODEX_CONFIG, prev, row.raw);
                  if (!current) return prev;
                  return {
                    ...prev,
                    [key]: {
                      ...current,
                      resetCreditsDetailStale: true,
                      ...(result.data.rateLimitResetCreditsError !== undefined
                        ? { rateLimitResetCreditsError: result.data.rateLimitResetCreditsError }
                        : {}),
                    },
                  };
                });
              });
            }
          }
          const refreshedQuota = result.state;
          const healthyQuota = isKnownHealthyCodexQuota(refreshedQuota);
          const reconcilableHealthyQuota = canReconcileCodexCooldownFromQuota(
            refreshedQuota,
            result.data.mainRateLimitHealthy
          );
          const stillBlockedByReset =
            resetLockedAtStart ||
            hasBlockedCooldownTransaction(row, authIndex, capturedConnectionFingerprint);
          const rowWithRefreshedQuota: AccountRow = {
            ...row,
            quota: {
              ...row.quota,
              status: 'ok',
              fetchedAtMs: refreshedQuota.fetchedAtMs ?? row.quota.fetchedAtMs,
              observedAtMs: refreshedQuota.observedAtMs ?? row.quota.observedAtMs,
              failedAtMs: undefined,
              errorStatus: undefined,
              error: undefined,
            },
          };
          let cooldownSyncResult: {
            outcome: CodexCooldownOutcome;
            reloadSucceeded: boolean;
          } | null = null;
          if (
            cooldownBaseline &&
            reconcilableHealthyQuota &&
            !stillBlockedByReset &&
            !hasBlockingCodexCooldownDiagnostics(
              rowWithRefreshedQuota,
              requestEvidenceBySelectionKey.get(row.selectionKey),
              getFreshCodexHeaderSnapshot(row.raw),
              refreshStartedAtMs
            )
          ) {
            cooldownSyncResult = await syncCodexCooldown({
              row: rowWithRefreshedQuota,
              target: cooldownBaseline,
              capturedConnectionFingerprint,
              capturedConnectionEpoch,
              capturedScopeGeneration,
              skipReload: options.batchCooldown !== undefined,
            });
            if (
              options.batchCooldown &&
              shouldReloadAfterCooldown(cooldownSyncResult.outcome)
            ) {
              options.batchCooldown.reloadFiles = true;
              if (
                cooldownContextRef.current.managerServiceBase &&
                cooldownSyncResult.outcome.manager !== 'not_attempted'
              ) {
                options.batchCooldown.reloadCooldowns = true;
              }
            }
          }
          const cooldownActiveOrFailed = Boolean(
            cooldownBaseline &&
              (!cooldownSyncResult || cooldownSyncResult.outcome.status !== 'complete_success')
          );
          const stillHasPendingIntent = Boolean(getCodexResetPendingIntent(lockKey));
          invalidateCodexCredentialStatusForSelectionKeys([row.selectionKey], {
            supersedeAuthenticationActionEvidence: true,
            supersedeQuotaActionEvidence:
              healthyQuota && !stillHasPendingIntent && !stillBlockedByReset,
            supersedeCooldownEvidence:
              healthyQuota &&
              !stillHasPendingIntent &&
              !stillBlockedByReset &&
              !cooldownActiveOrFailed,
          });
          const cooldownSyncFailed = Boolean(
            cooldownSyncResult &&
              (cooldownSyncResult.outcome.status === 'failed' ||
                cooldownSyncResult.outcome.status === 'partial_success' ||
                !cooldownSyncResult.reloadSucceeded)
          );
          return cooldownSyncFailed && outcome.status === 'success'
            ? { ...outcome, cooldownSyncFailed: true }
            : outcome;
        }
        case CLAUDE_CONFIG.type: {
          const shouldReconcileClaudeCooldown = options.reconcileClaudeCooldown !== false;
          const refreshStartedAtMs = Date.now();
          const capturedConnectionFingerprint = connectionFingerprint;
          const capturedConnectionEpoch = connectionEpochRef.current;
          const capturedScopeGeneration = cooldownScopeGenerationRef.current;
          const cooldownBaseline = shouldReconcileClaudeCooldown
            ? await readClaudeCooldownBaseline(row).catch(() => null)
            : null;
          const claudeStoreKey = CLAUDE_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
          const isClaudeQuotaRequestCurrent = beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CLAUDE_CONFIG.type}:${claudeStoreKey}`
          );
          const result = await refreshQuotaWithConfig({
            config: CLAUDE_CONFIG,
            file: row.raw,
            setQuota: setClaudeQuota,
            t,
            isCurrent: isClaudeQuotaRequestCurrent,
            requestScope: authFilesRequestScope,
            currentState: getScopedQuotaState(CLAUDE_CONFIG, baseQuotaStores.claudeQuota, row.raw),
          });
          const outcome = toAccountQuotaRefreshOutcome(result);
          if (
            !result ||
            result.status !== 'success' ||
            !shouldReconcileClaudeCooldown ||
            !isClaudeQuotaRequestCurrent()
          ) {
            return outcome;
          }
          const rowWithRefreshedQuota: AccountRow = {
            ...row,
            quota: {
              ...row.quota,
              status: 'ok',
              fetchedAtMs: result.state.fetchedAtMs ?? row.quota.fetchedAtMs,
              failedAtMs: undefined,
              errorStatus: undefined,
              error: undefined,
            },
          };
          if (
            cooldownBaseline &&
            isKnownHealthyClaudeQuota(result.state) &&
            !hasBlockingClaudeCooldownDiagnostics(
              rowWithRefreshedQuota,
              requestEvidenceBySelectionKey.get(row.selectionKey),
              refreshStartedAtMs
            )
          ) {
            const cooldownSyncResult = await syncClaudeCooldown({
              target: cooldownBaseline,
              capturedConnectionFingerprint,
              capturedConnectionEpoch,
              capturedScopeGeneration,
              skipReload: options.batchCooldown !== undefined,
            });
            if (options.batchCooldown && cooldownSyncResult.outcome.manager !== 'not_attempted') {
              options.batchCooldown.reloadFiles = true;
              if (featureAvailability.managerServiceBase) {
                options.batchCooldown.reloadCooldowns = true;
              }
            }
            const cooldownSyncFailed =
              cooldownSyncResult.outcome.status !== 'complete_success' ||
              !cooldownSyncResult.reloadSucceeded;
            return cooldownSyncFailed && outcome.status === 'success'
              ? { ...outcome, cooldownSyncFailed: true, cooldownSyncProvider: 'claude' }
              : outcome;
          }
          return outcome;
        }
        case ANTIGRAVITY_CONFIG.type:
          return toAccountQuotaRefreshOutcome(
            await refreshWithConfig(
              ANTIGRAVITY_CONFIG,
              setAntigravityQuota,
              getScopedQuotaState(ANTIGRAVITY_CONFIG, baseQuotaStores.antigravityQuota, row.raw)
            )
          );
        case KIMI_CONFIG.type:
          return toAccountQuotaRefreshOutcome(
            await refreshWithConfig(
              KIMI_CONFIG,
              setKimiQuota,
              getScopedQuotaState(KIMI_CONFIG, baseQuotaStores.kimiQuota, row.raw)
            )
          );
        case XAI_CONFIG.type:
          return toAccountQuotaRefreshOutcome(
            await refreshWithConfig<XaiQuotaState, NonNullable<XaiQuotaState['billing']>>(
              XAI_CONFIG,
              setXaiQuota,
              getScopedQuotaState(XAI_CONFIG, baseQuotaStores.xaiQuota, row.raw)
            )
          );
        default: {
          if (capability.mode !== 'plugin') {
            return { status: 'ignored' };
          }
          const capturedBinding = resolveGenericQuotaBinding(row.raw);
          if (!capturedBinding || capturedBinding.pluginId !== capability.pluginId) {
            return { status: 'ignored' };
          }
          const storeKey = capturedBinding.authFileKey;
          const capturedCacheGeneration = captureQuotaCacheGeneration();
          const isRequestCurrent = beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `generic:${storeKey}`
          );
          const resolveCurrentBinding = () => {
            const liveFile = filesRef.current.find(
              (candidate) => getQuotaCredentialStoreKey(candidate) === storeKey
            );
            return liveFile ? resolveGenericQuotaBinding(liveFile) : null;
          };
          const result = await refreshGenericPluginQuota({
            file: row.raw,
            pluginId: capturedBinding.pluginId,
            provider: capturedBinding.provider,
            setQuota: setGenericQuota,
            t,
            isCurrent: isRequestCurrent,
            requestScope: authFilesRequestScope,
            currentState: getScopedGenericQuotaState(baseQuotaStores.genericQuota ?? {}, row.raw, {
              expectedBinding: capturedBinding,
            }),
            resolveCurrentBinding,
          });
          if (
            result?.status === 'success' &&
            managerStorageAvailable &&
            featureAvailability.managerServiceBase &&
            managementKey &&
            isRequestCurrent() &&
            isQuotaCacheGenerationCurrent(capturedCacheGeneration) &&
            areGenericQuotaBindingsEqual(capturedBinding, resolveCurrentBinding())
          ) {
            const writeEntries = buildGenericQuotaSnapshotWriteEntriesForRow({
              row,
              state: result.state,
              binding: capturedBinding,
              locale: i18n.language,
              t,
            });
            if (writeEntries.length > 0) {
              void accountQuotaSnapshotApi
                .write(featureAvailability.managerServiceBase, managementKey, writeEntries)
                .catch(() => undefined);
            }
          }
          return toAccountQuotaRefreshOutcome(result);
        }
      }
    },
    [
      authFilesRequestScope,
      baseQuotaStores,
      connectionFingerprint,
      featureAvailability.managerServiceBase,
      getFreshCodexHeaderSnapshot,
      hasBlockedCooldownTransaction,
      i18n.language,
      invalidateCodexCredentialStatusForSelectionKeys,
      managementKey,
      managerStorageAvailable,
      readCodexCooldownBaseline,
      readClaudeCooldownBaseline,
      requestEvidenceBySelectionKey,
      setAntigravityQuota,
      setClaudeQuota,
      setCodexQuota,
      setGenericQuota,
      setKimiQuota,
      setXaiQuota,
      syncCodexCooldown,
      syncClaudeCooldown,
      t,
    ]
  );

  const refreshQuotaRows = useCallback(
    (targets: AccountRow[]): Promise<void> => {
      const currentBatch = quotaRefreshBatchRef.current;
      if (currentBatch?.connectionFingerprint === connectionFingerprint) {
        return currentBatch.promise;
      }
      const refreshable = targets.filter((row) => isCredentialQuotaSupported(row));
      if (refreshable.length === 0) {
        showNotification(t('accounts.no_refreshable_accounts'), 'warning');
        return Promise.resolve();
      }
      const taskPlan = buildProviderCredentialTaskPlan(refreshable, {
        getProviderKey: (row) => row.provider,
        getCredentialKey: (row) => getQuotaCredentialStoreKey(row.raw),
      });
      const generation = quotaRefreshGenerationRef.current;
      const isCurrentBatch = () =>
        quotaRefreshGenerationRef.current === generation &&
        oauthEditorConnectionFingerprintRef.current === connectionFingerprint;
      const batchPromise = (async () => {
        setQuotaRefreshing(true);
        const blockedProviders = new Set<string>();
        const batchCooldown = { reloadFiles: false, reloadCooldowns: false };
        let selectedDetailSucceeded = false;
        try {
          const results = await runProviderCredentialTaskPlan<AccountRow, AccountQuotaRefreshOutcome>(
            taskPlan,
            {
              perProviderConcurrency: MAX_CONCURRENT_QUOTA_REFRESHES_PER_PROVIDER,
              maxConcurrentProviders: MAX_CONCURRENT_QUOTA_REFRESH_PROVIDERS,
            },
            async ({ item, providerKey }): Promise<AccountQuotaRefreshOutcome> => {
              if (!isCurrentBatch()) {
                return { status: 'ignored' };
              }
              if (blockedProviders.has(providerKey)) {
                return { status: 'skipped', reason: 'provider_rate_limit' };
              }
              const outcome = await refreshQuotaForRow(item, 'summary', { batchCooldown });
              if (outcome.status === 'success' && selectedRowKeyRef.current === item.selectionKey) {
                selectedDetailSucceeded = true;
              }
              if (outcome.status === 'error' && outcome.errorStatus === 429) {
                blockedProviders.add(providerKey);
              }
              if (outcome.status === 'success' && outcome.rateLimited === true) {
                blockedProviders.add(providerKey);
              }
              return outcome;
            }
          );
          if (!isCurrentBatch()) return;
          let batchCooldownReloadFailed = false;
          if (batchCooldown.reloadFiles || batchCooldown.reloadCooldowns) {
            batchCooldownReloadFailed = !(await reloadCooldownState({
              files: batchCooldown.reloadFiles,
              cooldowns: batchCooldown.reloadCooldowns,
              silent: true,
            }));
            if (!isCurrentBatch()) return;
          }
          const currentResults = results.filter((result) => result.status !== 'ignored');
          if (currentResults.length === 0) return;

          const successCount = currentResults.filter(
            (result) => result.status === 'success'
          ).length;
          const rateLimitedSuccessCount = currentResults.filter(
            (result) => result.status === 'success' && result.rateLimited === true
          ).length;
          const cooldownSyncFailedCount = currentResults.filter(
            (result) => result.status === 'success' && result.cooldownSyncFailed === true
          ).length;
          const rateLimitSkippedCount = currentResults.filter(
            (result) => result.status === 'skipped' && result.reason === 'provider_rate_limit'
          ).length;
          const firstError = currentResults.find(
            (result): result is Extract<AccountQuotaRefreshOutcome, { status: 'error' }> =>
              result.status === 'error'
          );
          const totalCount = taskPlan.length;

          if (successCount > 0) {
            setListWindowUsageRefreshRevision((current) => current + 1);
          }
          if (selectedDetailSucceeded) {
            setAccountQuotaRefreshRevision((current) => current + 1);
          }
          if (
            taskPlan.length === 1 &&
            currentResults.length === 1 &&
            rateLimitSkippedCount === 0 &&
            rateLimitedSuccessCount === 0
          ) {
            const account = taskPlan[0]?.item;
            if (!account) return;
            const rawName = account.accountLabel || account.fileName;
            const name = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
            if (firstError?.status === 'error') {
              showNotification(
                t('accounts.quota_refresh_failed', { name, message: firstError.error }),
                'error'
              );
            } else if (cooldownSyncFailedCount > 0 || batchCooldownReloadFailed) {
              const singleResult = currentResults[0];
              const isClaudeSyncWarning =
                account.provider === CLAUDE_CONFIG.type ||
                (singleResult?.status === 'success' &&
                  singleResult.cooldownSyncProvider === 'claude');
              showNotification(
                isClaudeSyncWarning
                  ? t('claude_quota.quota_refreshed_still_paused', { name })
                  : t('codex_quota.cooldown_clear_failed', {
                      name,
                      message: t('notification.refresh_failed'),
                    }),
                'warning'
              );
            } else {
              showNotification(t('accounts.quota_refresh_success', { name }), 'success');
            }
            return;
          }

          if (firstError?.status === 'error') {
            showNotification(
              t('accounts.quota_refresh_result_with_error', {
                success: successCount,
                total: totalCount,
                message: firstError.error,
              }),
              successCount === 0 ? 'error' : 'warning'
            );
          } else if (
            rateLimitedSuccessCount > 0 ||
            rateLimitSkippedCount > 0 ||
            cooldownSyncFailedCount > 0 ||
            batchCooldownReloadFailed
          ) {
            showNotification(
              t('accounts.quota_refresh_result', {
                success: successCount,
                total: totalCount,
              }),
              'warning'
            );
          } else {
            showNotification(
              t('accounts.quota_refresh_result', {
                success: successCount,
                total: totalCount,
              }),
              'success'
            );
          }

          if (rateLimitSkippedCount > 0) {
            showNotification(
              t('accounts.quota_refresh_rate_limited_skipped', {
                count: rateLimitSkippedCount,
                defaultValue: `因 Provider 请求频率限制，已跳过 ${rateLimitSkippedCount} 个凭证`,
              }),
              'warning'
            );
          } else if (rateLimitedSuccessCount > 0) {
            showNotification(
              t('accounts.quota_refresh_partial_rate_limited'),
              'warning'
            );
          }
        } finally {
          if (
            quotaRefreshBatchRef.current?.generation === generation &&
            quotaRefreshBatchRef.current.connectionFingerprint === connectionFingerprint
          ) {
            quotaRefreshBatchRef.current = null;
            setQuotaRefreshing(false);
          }
        }
      })();
      quotaRefreshBatchRef.current = { connectionFingerprint, generation, promise: batchPromise };
      return batchPromise;
    },
    [
      accountDisplayMode,
      connectionFingerprint,
      refreshQuotaForRow,
      reloadCooldownState,
      showNotification,
      t,
    ]
  );

  const refreshAccountQuota = useCallback(
    async (row: AccountRow, mode: AccountQuotaRefreshMode = 'summary'): Promise<void> => {
      if (!isCredentialQuotaSupported(row)) return;
      const refreshKey = getAccountQuotaRefreshKey(row);
      if (manualQuotaRefreshingKeysRef.current.has(refreshKey)) return;

      manualQuotaRefreshingKeysRef.current.add(refreshKey);
      setManualQuotaRefreshingKeys((current) => {
        const next = new Set(current);
        next.add(refreshKey);
        return next;
      });

      const generation = quotaRefreshGenerationRef.current;
      const isCurrentContext = () =>
        quotaRefreshGenerationRef.current === generation &&
        oauthEditorConnectionFingerprintRef.current === connectionFingerprint;

      try {
        const result = await refreshQuotaForRow(row, mode);
        if (!isCurrentContext() || result.status === 'ignored') return;

        const rawName = row.accountLabel || row.fileName;
        const name = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
        if (result.status === 'error') {
          showNotification(
            t('accounts.quota_refresh_failed', { name, message: result.error }),
            'error'
          );
        } else if (result.status === 'success') {
          const isRateLimited = result.rateLimited === true;
          if (result.cooldownSyncFailed === true) {
            showNotification(
              result.cooldownSyncProvider === 'claude'
                ? t('claude_quota.quota_refreshed_still_paused', { name })
                : t('codex_quota.cooldown_clear_failed', {
                    name,
                    message: t('notification.refresh_failed'),
                  }),
              'warning'
            );
          } else {
            showNotification(
              isRateLimited
                ? t('accounts.quota_refresh_partial_rate_limited', { name })
                : t('accounts.quota_refresh_success', { name }),
              isRateLimited ? 'warning' : 'success'
            );
          }
          setListWindowUsageRefreshRevision((current) => current + 1);
          if (selectedRowKeyRef.current === row.selectionKey) {
            setAccountQuotaRefreshRevision((current) => current + 1);
          }
        }
      } finally {
        if (isCurrentContext()) {
          manualQuotaRefreshingKeysRef.current.delete(refreshKey);
          setManualQuotaRefreshingKeys((current) => {
            if (!current.has(refreshKey)) return current;
            const next = new Set(current);
            next.delete(refreshKey);
            return next;
          });
        }
      }
    },
    [accountDisplayMode, connectionFingerprint, refreshQuotaForRow, showNotification, t]
  );

  const isManualQuotaRefreshing = (row: AccountRow): boolean =>
    manualQuotaRefreshingKeys.has(getAccountQuotaRefreshKey(row));

  const refreshAccountHistory = useCallback(
    (row: AccountRow): Promise<void> => {
      if (!requestHistoryAvailable) return Promise.resolve();
      const refreshKey = JSON.stringify({
        checking: featureAvailability.checking,
        connectionFingerprint,
        managerConnectionFingerprint,
        requestMonitoringAvailable: featureAvailability.requestMonitoringAvailable,
        rowKey: row.selectionKey,
      });
      const currentRefresh = accountHistoryRefreshPromiseRef.current;
      if (currentRefresh?.key === refreshKey) {
        return currentRefresh.promise;
      }
      const requestId = accountHistoryRefreshRequestIdRef.current + 1;
      accountHistoryRefreshRequestIdRef.current = requestId;
      const refreshPromise = (async () => {
        const isCurrentContext = () => {
          const context = headerSnapshotContextRef.current;
          return (
            accountHistoryRefreshRequestIdRef.current === requestId &&
            context.managerServiceBase === featureAvailability.managerServiceBase &&
            context.managementKey === managementKey &&
            context.connectionFingerprint === connectionFingerprint &&
            context.checking === featureAvailability.checking &&
            context.requestMonitoringAvailable === featureAvailability.requestMonitoringAvailable &&
            selectedRowKeyRef.current === row.selectionKey
          );
        };
        setHistoryRefreshing(true);
        try {
          if (canUseAccountHistorySwrCache) {
            invalidateSwr(ACCOUNT_HISTORY_SWR_PREFIX, accountHistorySwrScopeKey);
          }
          const outcomes = await loadAccountHistory(buildAccountHistoryTargetEntries([row]));
          if (!isCurrentContext()) return;
          if (row.provider === CODEX_CONFIG.type) {
            await loadHeaderSnapshots();
            if (!isCurrentContext()) return;
          }
          setAccountHistoryRefreshRevision((current) => current + 1);
          const outcome = outcomes.get(row.selectionKey);
          if (!outcome) return;
          if (outcome.status === 'error') {
            showNotification(
              t('accounts.history_refresh_failed', { message: outcome.error }),
              'error'
            );
          } else {
            showNotification(t('accounts.history_refresh_success'), 'success');
          }
        } finally {
          if (accountHistoryRefreshRequestIdRef.current === requestId) {
            accountHistoryRefreshPromiseRef.current = null;
            setHistoryRefreshing(false);
          }
        }
      })();
      accountHistoryRefreshPromiseRef.current = { key: refreshKey, promise: refreshPromise };
      return refreshPromise;
    },
    [
      accountHistorySwrScopeKey,
      canUseAccountHistorySwrCache,
      connectionFingerprint,
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      loadAccountHistory,
      loadHeaderSnapshots,
      managementKey,
      managerConnectionFingerprint,
      requestHistoryAvailable,
      showNotification,
      t,
    ]
  );

  useEffect(() => {
    if (activeView !== 'accounts' || detailTab !== 'quota' || !selectedRowKey || !selectedRow) {
      const hadInFlightRequest = Boolean(accountWindowUsageAbortRef.current);
      accountWindowUsageAbortRef.current?.abort();
      accountWindowUsageAbortRef.current = null;
      if (hadInFlightRequest || !selectedRow || !selectedRowKey) {
        accountWindowUsageLoadRef.current = null;
      }
      return;
    }
    if (
      canLoadHeaderSnapshots &&
      selectedRow?.provider === CODEX_CONFIG.type &&
      headerSnapshotLoadedKey !== headerSnapshotLoadKey
    ) {
      return;
    }
    const last = accountWindowUsageLoadRef.current;
    if (last?.scope === accountWindowUsageScope) {
      if (
        last.header === selectedHeaderSnapshotRevision &&
        last.poll === accountHistoryAutoRefreshRevision
      ) {
        return;
      }
      // A poll can update usage without changing headers. Coalesce both signals
      // until the active read settles, keeping its original revisions intact.
      if (accountWindowUsageAbortRef.current) {
        last.pendingRefresh = true;
        return;
      }
    }
    accountWindowUsageLoadRef.current = {
      scope: accountWindowUsageScope,
      header: selectedHeaderSnapshotRevision,
      poll: accountHistoryAutoRefreshRevision,
      pendingRefresh: false,
    };
    void loadAccountWindowUsage();
  }, [
    accountHistoryAutoRefreshRevision,
    accountWindowUsageScope,
    selectedHeaderSnapshotRevision,
    windowUsageCatchUpRevision,
    activeView,
    canLoadHeaderSnapshots,
    detailTab,
    headerSnapshotLoadKey,
    headerSnapshotLoadedKey,
    loadAccountWindowUsage,
    quotaDetailSnapshotDowngradeRevision,
    selectedRow,
    selectedRowKey,
  ]);

  const runScopedListWindowUsage = useCallback(
    async (
      scopeRows: AccountRow[],
      reqIdRef: { current: number },
      abortRef: { current: AbortController | null }
    ) => {
      const requestId = reqIdRef.current + 1;
      reqIdRef.current = requestId;
      abortRef.current?.abort();
      abortRef.current = null;

      // Same as the detail loader: checking is a re-check, not a scope change,
      // and `managerStorageAvailable` is false during it.
      if (featureAvailability.checking) return;
      if (!managerStorageAvailable || pageRows.length === 0 || scopeRows.length === 0) {
        if (!managerStorageAvailable || pageRows.length === 0) {
          setListWindowUsageState(null);
        }
        return;
      }

      const controller = new AbortController();
      abortRef.current = controller;
      const isCurrentRequest = () => reqIdRef.current === requestId && !controller.signal.aborted;
      const commitScopedUsage = (
        queryTargets: ReturnType<typeof buildAccountWindowUsageTargetEntries>,
        responseItems: MonitoringAccountWindowUsageItem[],
        queryAsOfMs: number
      ) => {
        const usageByRequestKey = buildAccountWindowUsageByKey(queryTargets, responseItems);
        const nextUsageByRowKey = new Map<string, Map<string, MonitoringAccountWindowUsageItem>>();
        for (const entry of queryTargets) {
          const matched = usageByRequestKey.get(entry.requestKey);
          if (!matched) continue;
          let rowMap = nextUsageByRowKey.get(entry.rowKey);
          if (!rowMap) {
            rowMap = new Map();
            nextUsageByRowKey.set(entry.rowKey, rowMap);
          }
          rowMap.set(entry.requestKey, matched);
        }

        setListWindowUsageState((prev) => {
          const identityByRowKey = prev
            ? new Map(prev.identityByRowKey)
            : new Map<string, string>();
          const asOfMsByRowKey = prev ? new Map(prev.asOfMsByRowKey) : new Map<string, number>();
          const usageByRowKey = prev
            ? new Map(prev.usageByRowKey)
            : new Map<string, Map<string, MonitoringAccountWindowUsageItem>>();
          const livePageKeySet = currentPageRowKeySetRef.current;
          for (const row of scopeRows) {
            if (!livePageKeySet.has(row.selectionKey)) {
              identityByRowKey.delete(row.selectionKey);
              asOfMsByRowKey.delete(row.selectionKey);
              usageByRowKey.delete(row.selectionKey);
              continue;
            }
            const identity = listWindowUsageIdentityByRowKey.get(row.selectionKey);
            if (identity !== undefined) {
              identityByRowKey.set(row.selectionKey, identity);
            } else {
              identityByRowKey.delete(row.selectionKey);
            }
            asOfMsByRowKey.set(row.selectionKey, queryAsOfMs);
            const rowUsage = nextUsageByRowKey.get(row.selectionKey);
            if (rowUsage && rowUsage.size > 0) {
              usageByRowKey.set(row.selectionKey, rowUsage);
            } else {
              usageByRowKey.delete(row.selectionKey);
            }
          }
          return {
            identityByRowKey,
            asOfMsByRowKey,
            usageByRowKey,
          };
        });
      };

      try {
        // Reuse the detail quota-snapshot coordination for Claude, Antigravity,
        // Codex, and quota-capable generic plugin list rows, keeping request
        // volume bounded to the visible page and disjoint provider scopes.
        const listSnapshotSyncRows = scopeRows.filter((row) => shouldSyncListQuotaSnapshots(row));
        const effectiveListDefinitionsByRowKey = new Map(listQuotaWindowsByRowKey);
        if (listSnapshotSyncRows.length > 0) {
          const activeQuotaDetailRowKey = isQuotaDetailDrawerOpenRef.current
            ? selectedDetailRowKeyRef.current
            : null;
          const detailListRows = activeQuotaDetailRowKey
            ? listSnapshotSyncRows.filter((row) => row.selectionKey === activeQuotaDetailRowKey)
            : [];
          const lightListRows = activeQuotaDetailRowKey
            ? listSnapshotSyncRows.filter((row) => row.selectionKey !== activeQuotaDetailRowKey)
            : listSnapshotSyncRows;
          let snapshotSync: {
            windowsByRowKey: Map<string, AccountQuotaSnapshotWindow[]>;
            degradedRowKeys: Set<string>;
          } | null = null;
          if (detailListRows.length > 0 && lightListRows.length > 0) {
            const [lightSync, detailSync] = await Promise.all([
              synchronizeAccountQuotaSnapshots(lightListRows, controller, isCurrentRequest, {
                includePreviousPeriodEvidence: false,
              }),
              synchronizeAccountQuotaSnapshots(detailListRows, controller, isCurrentRequest, {
                includePreviousPeriodEvidence: true,
              }),
            ]);
            if (!isCurrentRequest()) return;
            if (lightSync || detailSync) {
              const windowsByRowKey = new Map<string, AccountQuotaSnapshotWindow[]>();
              const degradedRowKeys = new Set<string>();
              lightSync?.windowsByRowKey.forEach((windows, key) => windowsByRowKey.set(key, windows));
              detailSync?.windowsByRowKey.forEach((windows, key) => windowsByRowKey.set(key, windows));
              lightSync?.degradedRowKeys.forEach((key) => degradedRowKeys.add(key));
              detailSync?.degradedRowKeys.forEach((key) => degradedRowKeys.add(key));
              snapshotSync = { windowsByRowKey, degradedRowKeys };
            }
          } else {
            snapshotSync = await synchronizeAccountQuotaSnapshots(
              listSnapshotSyncRows,
              controller,
              isCurrentRequest,
              { includePreviousPeriodEvidence: detailListRows.length > 0 }
            );
          }
          if (!isCurrentRequest()) return;
          if (snapshotSync) {
            for (const row of listSnapshotSyncRows) {
              const localDefinitions = quotaWindowDefinitionsByRowKey.get(row.selectionKey) ?? [];
              const localListDefinitions =
                localListQuotaWindowsByRowKey.get(row.selectionKey) ?? [];
              const liveDisplayWindows =
                quotaDisplayWindowsByRowKey.get(row.selectionKey) ??
                localDefinitions.map((definition) => definition.display);
              const rawSnapshotWindows = snapshotSync.windowsByRowKey.get(row.selectionKey);
              const snapshotWindows = rawSnapshotWindows
                ? filterPersistedAccountQuotaSnapshotsForRow(row, rawSnapshotWindows)
                : (filteredQuotaSnapshotWindowsByRowKey.get(row.selectionKey) ?? []);
              const isDegraded = snapshotSync.degradedRowKeys.has(row.selectionKey);
              const shouldMarkSnapshotUnavailable =
                isDegraded &&
                (requiresConfirmedQuotaLifecycle(row.provider) || snapshotWindows.length > 0);
              const merged = mergeQuotaSnapshotWindowsForRow(
                row.provider,
                localDefinitions,
                snapshotWindows,
                shouldMarkSnapshotUnavailable
              );
              const effectiveDefinitions = shouldMarkSnapshotUnavailable
                ? merged.map((definition) => ({ ...definition, snapshotUnavailable: true }))
                : merged;
              effectiveListDefinitionsByRowKey.set(
                row.selectionKey,
                selectEffectiveListDefinitions(
                  row,
                  liveDisplayWindows,
                  localDefinitions,
                  localListDefinitions,
                  effectiveDefinitions
                )
              );
            }
          }
        }

        if (!featureAvailability.requestMonitoringAvailable) {
          if (!isCurrentRequest()) return;
          setListWindowUsageState(null);
          return;
        }

        const queryAsOfMs = Date.now();
        const queryTargets = buildAccountWindowUsageTargetEntries(
          scopeRows,
          effectiveListDefinitionsByRowKey,
          queryAsOfMs
        );
        if (queryTargets.length === 0) {
          if (!isCurrentRequest()) return;
          commitScopedUsage([], [], queryAsOfMs);
          return;
        }

        const items = await loadWindowUsage(
          featureAvailability.managerServiceBase,
          managementKey,
          queryTargets,
          controller.signal
        );
        if (!isCurrentRequest()) return;
        commitScopedUsage(queryTargets, items, queryAsOfMs);
      } catch {
        // Keep the last successful usage while this refresh fails. The existing
        // target-range and identity filters still reject changed credentials or
        // quota cycles, so stale scope data cannot resurface.
      } finally {
        if (reqIdRef.current === requestId && abortRef.current === controller) {
          abortRef.current = null;
        }
      }
    },
    [
      featureAvailability.checking,
      featureAvailability.managerServiceBase,
      featureAvailability.requestMonitoringAvailable,
      listQuotaWindowsByRowKey,
      listWindowUsageIdentityByRowKey,
      localListQuotaWindowsByRowKey,
      managementKey,
      managerStorageAvailable,
      mergeQuotaSnapshotWindowsForRow,
      filteredQuotaSnapshotWindowsByRowKey,
      pageRows.length,
      quotaDisplayWindowsByRowKey,
      quotaWindowDefinitionsByRowKey,
      selectEffectiveListDefinitions,
      shouldSyncListQuotaSnapshots,
      synchronizeAccountQuotaSnapshots,
    ]
  );

  useEffect(() => {
    if (activeView !== 'accounts') {
      listWindowUsageAutoLoadKeyRef.current = null;
      listWindowUsageReqIdRef.current += 1;
      listWindowUsageAbortRef.current?.abort();
      listWindowUsageAbortRef.current = null;
      listCodexSnapshotReadyKeyRef.current = null;
      listCodexSnapshotReqIdRef.current += 1;
      listCodexSnapshotAbortRef.current?.abort();
      listCodexSnapshotAbortRef.current = null;
      return;
    }
    if (!managerStorageAvailable || pageRows.length === 0) {
      listWindowUsageAutoLoadKeyRef.current = null;
      listWindowUsageReqIdRef.current += 1;
      listWindowUsageAbortRef.current?.abort();
      listWindowUsageAbortRef.current = null;
      listCodexSnapshotReadyKeyRef.current = null;
      listCodexSnapshotReqIdRef.current += 1;
      listCodexSnapshotAbortRef.current?.abort();
      listCodexSnapshotAbortRef.current = null;
      if (!featureAvailability.checking) {
        setListWindowUsageState(null);
      }
      return;
    }
    setListWindowUsageState((prev) => {
      if (!prev) return prev;
      let hasOffPageKey = false;
      prev.identityByRowKey.forEach((_value, key) => {
        if (!currentPageRowKeySet.has(key)) hasOffPageKey = true;
      });
      if (!hasOffPageKey) {
        prev.asOfMsByRowKey.forEach((_value, key) => {
          if (!currentPageRowKeySet.has(key)) hasOffPageKey = true;
        });
      }
      if (!hasOffPageKey) {
        prev.usageByRowKey.forEach((_value, key) => {
          if (!currentPageRowKeySet.has(key)) hasOffPageKey = true;
        });
      }
      if (!hasOffPageKey) return prev;
      const identityByRowKey = new Map<string, string>();
      const asOfMsByRowKey = new Map<string, number>();
      const usageByRowKey = new Map<string, Map<string, MonitoringAccountWindowUsageItem>>();
      prev.identityByRowKey.forEach((value, key) => {
        if (currentPageRowKeySet.has(key)) identityByRowKey.set(key, value);
      });
      prev.asOfMsByRowKey.forEach((value, key) => {
        if (currentPageRowKeySet.has(key)) asOfMsByRowKey.set(key, value);
      });
      prev.usageByRowKey.forEach((value, key) => {
        if (currentPageRowKeySet.has(key)) usageByRowKey.set(key, value);
      });
      return { identityByRowKey, asOfMsByRowKey, usageByRowKey };
    });

    if (nonCodexPageRows.length === 0) {
      listWindowUsageAutoLoadKeyRef.current = null;
      listWindowUsageReqIdRef.current += 1;
      listWindowUsageAbortRef.current?.abort();
      listWindowUsageAbortRef.current = null;
    }
    if (codexPageRows.length === 0) {
      listCodexSnapshotReadyKeyRef.current = null;
      listCodexSnapshotReqIdRef.current += 1;
      listCodexSnapshotAbortRef.current?.abort();
      listCodexSnapshotAbortRef.current = null;
    }

    if (loading || quotaRefreshing) return;

    if (
      nonCodexPageRows.length > 0 &&
      listWindowUsageAutoLoadKeyRef.current !== nonCodexListAutoLoadKey
    ) {
      listWindowUsageAutoLoadKeyRef.current = nonCodexListAutoLoadKey;
      void runScopedListWindowUsage(
        nonCodexPageRows,
        listWindowUsageReqIdRef,
        listWindowUsageAbortRef
      );
    }

    const codexHeaderSnapshotsReady =
      !canLoadHeaderSnapshots || headerSnapshotLoadedKey === headerSnapshotLoadKey;
    if (
      codexPageRows.length > 0 &&
      codexHeaderSnapshotsReady &&
      listCodexSnapshotReadyKeyRef.current !== codexListAutoLoadKey
    ) {
      listCodexSnapshotReadyKeyRef.current = codexListAutoLoadKey;
      void runScopedListWindowUsage(
        codexPageRows,
        listCodexSnapshotReqIdRef,
        listCodexSnapshotAbortRef
      );
    }
  }, [
    activeView,
    canLoadHeaderSnapshots,
    codexListAutoLoadKey,
    codexPageRows,
    currentPageRowKeySet,
    featureAvailability.checking,
    headerSnapshotLoadKey,
    headerSnapshotLoadedKey,
    loading,
    managerStorageAvailable,
    nonCodexListAutoLoadKey,
    nonCodexPageRows,
    pageRows.length,
    quotaRefreshing,
    runScopedListWindowUsage,
  ]);
  const hasPendingCodexResetIntent = useCallback(
    (row: AccountRow | null): boolean => {
      if (!row || row.provider !== CODEX_CONFIG.type || row.runtimeOnly) return false;
      if (normalizeAuthIndex(row.raw['auth_index'] ?? row.raw.authIndex) === null) return false;
      const storeKey = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const lockKey = buildCodexResetCreditLockKey({
        connectionFingerprint,
        accountId: resolveCodexChatgptAccountId(row.raw),
        storeKey,
      });
      return Boolean(getCodexResetPendingIntent(lockKey));
    },
    [connectionFingerprint]
  );

  const canResetCodexQuota = useCallback(
    (row: AccountRow) => {
      if (row.provider !== CODEX_CONFIG.type || row.runtimeOnly) return false;
      if (normalizeAuthIndex(row.raw['auth_index'] ?? row.raw.authIndex) === null) return false;
      if (hasPendingCodexResetIntent(row)) return true;
      const evidence = getDisplayCodexResetEvidenceQuota(row);
      return (
        (evidence?.rateLimitResetCreditsAvailableCount ?? 0) > 0 ||
        (evidence?.rateLimitResetCredits?.length ?? 0) > 0
      );
    },
    [getDisplayCodexResetEvidenceQuota, hasPendingCodexResetIntent]
  );

  const commitCodexResetCreditsEvidence = useCallback(
    (
      rawFile: AuthFileItem,
      storeKey: string,
      cacheGeneration: number,
      fresh: CodexResetCreditsData,
      verifiedCount: number
    ) => {
      const expectedAccountId = resolveCodexChatgptAccountId(rawFile);
      if (hasCodexResetCreditsAccountMismatch(fresh, expectedAccountId)) {
        return;
      }
      commitIfQuotaCacheCurrent(cacheGeneration, () => {
        setCodexQuota((prev) => {
          const current = getScopedQuotaState(CODEX_CONFIG, prev, rawFile);
          const baseState: CodexQuotaState = current ?? {
            status: 'success',
            windows: [],
            ...buildQuotaCredentialIdentity(rawFile),
          };
          const incoming: CodexResetCreditsMergeInput = {
            rateLimitResetCreditsAvailableCount: verifiedCount,
            resetCreditsCountSource: 'dedicated',
            rateLimitResetCredits: fresh.credits,
            rateLimitResetCreditsError: null,
            resetCreditsEvidenceAtMs: fresh.resetCreditsEvidenceAtMs,
            resetCreditsCountEvidenceAtMs: fresh.resetCreditsCountEvidenceAtMs,
            resetCreditsDetailEvidenceAtMs: fresh.creditsObserved
              ? (fresh.resetCreditsDetailEvidenceAtMs ?? fresh.observedAtMs ?? Date.now())
              : null,
            observedAtMs: fresh.observedAtMs,
          };
          const merged = mergeCodexResetCreditsEvidence(baseState, incoming, {
            isFullDetailObservation: fresh.creditsObserved,
          });
          return {
            ...prev,
            [storeKey]: {
              ...baseState,
              rateLimitResetCreditsAvailableCount: merged.rateLimitResetCreditsAvailableCount,
              resetCreditsCountSource: merged.resetCreditsCountSource,
              rateLimitResetCredits: merged.rateLimitResetCredits,
              rateLimitResetCreditsError: merged.rateLimitResetCreditsError,
              resetCreditsEvidenceAtMs: merged.resetCreditsEvidenceAtMs,
              resetCreditsCountEvidenceAtMs: merged.resetCreditsCountEvidenceAtMs,
              resetCreditsDetailEvidenceAtMs: merged.resetCreditsDetailEvidenceAtMs,
              resetCreditsDetailStale: merged.resetCreditsDetailStale,
            },
          };
        });
      });
    },
    [setCodexQuota]
  );

  const markCodexResetCreditsDetailStale = useCallback(
    (
      rawFile: AuthFileItem,
      storeKey: string,
      cacheGeneration: number,
      errorMessage?: string | null
    ) => {
      commitIfQuotaCacheCurrent(cacheGeneration, () => {
        setCodexQuota((prev) => {
          const current = getScopedQuotaState(CODEX_CONFIG, prev, rawFile);
          if (!current) return prev;
          return {
            ...prev,
            [storeKey]: {
              ...current,
              resetCreditsDetailStale: true,
              ...(errorMessage !== undefined
                ? { rateLimitResetCreditsError: errorMessage }
                : {}),
            },
          };
        });
      });
    },
    [setCodexQuota]
  );

  const isCodexResetContextCurrent = useCallback(
    (targetConnectionFingerprint: string, targetCacheGeneration: number): boolean =>
      isMountedRef.current &&
      oauthEditorConnectionFingerprintRef.current === targetConnectionFingerprint &&
      captureQuotaCacheGeneration() === targetCacheGeneration,
    []
  );

  const releaseCodexResetTransaction = useCallback(
    (params: {
      transactionId: string;
      requestKey: string;
      lockKey: string;
      lockHandle: CodexResetCreditLockHandle;
    }) => {
      const ownsActiveLock =
        activeCodexResetLocksRef.current.get(params.lockKey) === params.lockHandle;
      params.lockHandle.release();
      if (ownsActiveLock) {
        activeCodexResetLocksRef.current.delete(params.lockKey);
      }
      if (resettingQuotaKeysRef.current.get(params.requestKey) === params.transactionId) {
        resettingQuotaKeysRef.current.delete(params.requestKey);
        if (isMountedRef.current) {
          setResettingQuotaKeys((prev) => {
            if (!prev.has(params.requestKey)) return prev;
            const next = new Set(prev);
            next.delete(params.requestKey);
            return next;
          });
        }
      }
      if (activeCodexResetTxRef.current?.transactionId === params.transactionId) {
        activeCodexResetTxRef.current = null;
        if (isMountedRef.current) {
          setCodexResetModalState(null);
        }
      }
    },
    []
  );

  const activeCodexResetModalTxId = codexResetModalState?.transactionId ?? null;
  const activeCodexResetModalPhase = codexResetModalState?.phase ?? null;

  useEffect(() => {
    if (
      activeCodexResetModalTxId === null ||
      (activeCodexResetModalPhase !== 'confirming' &&
        activeCodexResetModalPhase !== 'outcome_unknown')
    ) {
      return undefined;
    }
    const intervalId = setInterval(() => {
      const currentTx = activeCodexResetTxRef.current;
      if (!currentTx || currentTx.transactionId !== activeCodexResetModalTxId) {
        return;
      }
      if (currentTx.phase !== 'confirming' && currentTx.phase !== 'outcome_unknown') {
        return;
      }
      if (!currentTx.lockHandle.renew()) {
        releaseCodexResetTransaction(currentTx);
        recordCodexResetCreditAudit({
          accountLabel: currentTx.displayName,
          accountId: currentTx.expectedAccountId,
          authIndex: currentTx.authIndex,
          creditId: currentTx.unknownOutcomeTargetCreditId ?? currentTx.selectedCreditId,
          redeemRequestId:
            currentTx.unknownOutcomeRedeemRequestId ?? currentTx.redeemRequestId,
          selectionMode: currentTx.selectionMode,
          outcome: 'lock_busy',
          detail: 'lock lease lost during modal keepalive',
        });
        if (
          isCodexResetContextCurrent(currentTx.connectionFingerprint, currentTx.cacheGeneration)
        ) {
          showNotification(
            t('codex_quota.reset_in_progress_busy', { name: currentTx.displayName }),
            'warning'
          );
        }
      }
    }, CODEX_RESET_LOCK_KEEPALIVE_INTERVAL_MS);
    return () => {
      clearInterval(intervalId);
    };
  }, [
    activeCodexResetModalPhase,
    activeCodexResetModalTxId,
    isCodexResetContextCurrent,
    releaseCodexResetTransaction,
    showNotification,
    t,
  ]);

  const updateCodexResetTransaction = useCallback(
    (
      transactionId: string,
      updater: (current: ActiveCodexResetTransaction) => ActiveCodexResetTransaction
    ): ActiveCodexResetTransaction | null => {
      const current = activeCodexResetTxRef.current;
      if (!current || current.transactionId !== transactionId) {
        return null;
      }
      const next = updater(current);
      activeCodexResetTxRef.current = next;
      if (isMountedRef.current) {
        setCodexResetModalState(next);
      }
      return next;
    },
    []
  );

  const notifyCodexResetSelectionBlocked = useCallback(
    (
      reason: CodexResetCreditSelectionBlockReason | undefined,
      displayName: string,
      verifiedCount: number | null
    ) => {
      switch (reason) {
        case 'count_only_no_details':
          showNotification(
            t('codex_quota.reset_blocked_count_only', { name: displayName }),
            'error'
          );
          return;
        case 'all_credits_expired':
          showNotification(
            t('codex_quota.reset_blocked_all_expired', { name: displayName }),
            'error'
          );
          return;
        case 'account_mismatch':
          showNotification(
            t('codex_quota.reset_blocked_account_mismatch', { name: displayName }),
            'error'
          );
          return;
        case 'invalid_credit_payload':
        case 'invalid_payload':
        case 'not_realtime':
          showNotification(
            t('codex_quota.reset_blocked_invalid_payload', { name: displayName }),
            'error'
          );
          return;
        case 'incomplete_credit_details':
          showNotification(
            t('codex_quota.reset_blocked_incomplete_details', { name: displayName }),
            'error'
          );
          return;
        case 'no_valid_credits':
        default:
          if (verifiedCount !== null && verifiedCount <= 0) {
            showNotification(t('codex_quota.reset_no_credits', { name: displayName }), 'info');
          } else {
            showNotification(
              t('codex_quota.reset_blocked_no_valid_credits', { name: displayName }),
              'error'
            );
          }
      }
    },
    [showNotification, t]
  );

  const resolveLiveCredentialForCodexReset = useCallback(
    (tx: ActiveCodexResetTransaction): AuthFileItem | null => {
      const liveFile = filesRef.current.find(
        (file) => getAuthFileSelectionKey(file) === tx.row.selectionKey
      );
      if (!liveFile || liveFile.runtimeOnly) {
        return null;
      }
      const liveAuthIndex = normalizeAuthIndex(liveFile['auth_index'] ?? liveFile.authIndex);
      if (!liveAuthIndex || liveAuthIndex !== tx.authIndex) {
        return null;
      }
      const liveStoreKey = CODEX_CONFIG.getStoreKey?.(liveFile) ?? liveFile.name;
      if (liveStoreKey !== tx.storeKey) {
        return null;
      }
      if (isCodexChatgptAccountIdInvalid(liveFile)) {
        return null;
      }
      const liveAccountId = resolveCodexChatgptAccountId(liveFile);
      if (liveAccountId !== tx.expectedAccountId) {
        return null;
      }
      return liveFile;
    },
    []
  );

  const notifyCodexResetTerminalUnknown = useCallback(
    (
      status: CodexResetUnknownReconciliationStatus,
      displayName: string,
      creditId: string
    ) => {
      const shortId = formatCodexResetCreditShortId(creditId);
      if (status === 'target_redeemed') {
        showNotification(
          t('codex_quota.reset_unknown_target_redeemed', {
            name: displayName,
            creditId: shortId,
          }),
          'warning'
        );
        return;
      }
      if (status === 'target_expired') {
        showNotification(
          t('codex_quota.reset_unknown_target_expired', {
            name: displayName,
            creditId: shortId,
          }),
          'warning'
        );
        return;
      }
      showNotification(
        t('codex_quota.reset_unknown_target_changed', {
          name: displayName,
          creditId: shortId,
        }),
        'warning'
      );
    },
    [showNotification, t]
  );

  const notifyCodexResetNonTerminalUnknown = useCallback(
    (
      status: CodexResetUnknownReconciliationStatus,
      displayName: string,
      creditId: string
    ) => {
      const shortId = formatCodexResetCreditShortId(creditId);
      if (status === 'still_available_unverified') {
        showNotification(
          t('codex_quota.reset_unknown_still_available_warning', {
            name: displayName,
            creditId: shortId,
          }),
          'warning'
        );
        return;
      }
      if (status === 'target_redeeming') {
        showNotification(
          t('codex_quota.reset_unknown_target_redeeming', {
            name: displayName,
            creditId: shortId,
          }),
          'warning'
        );
        return;
      }
      showNotification(t('codex_quota.reset_unknown_unresolved', { name: displayName }), 'warning');
    },
    [showNotification, t]
  );

  const reconcileCodexResetUnknownStatus = useCallback(
    async (params: {
      tx: ActiveCodexResetTransaction;
      pendingIntentTransactionId: string;
      liveFile: AuthFileItem;
      targetCreditId: string;
      targetExpiresAtMs: number | null;
      redeemRequestId: string;
      selectionMode: CodexResetCreditSelectionMode;
      selectedWasEarliest: boolean;
      consumeErrorMessage?: string | null;
      fromManualVerify: boolean;
    }) => {
      const {
        tx,
        pendingIntentTransactionId,
        liveFile,
        targetCreditId,
        targetExpiresAtMs,
        redeemRequestId,
        selectionMode,
        selectedWasEarliest,
        consumeErrorMessage,
        fromManualVerify,
      } = params;

      let liveCheck: CodexResetCreditsData | null = null;
      try {
        liveCheck = await fetchCodexResetCredits(liveFile, t, tx.requestScope);
      } catch (err: unknown) {
        liveCheck = {
          availableCount: null,
          credits: [],
          rawCredits: [],
          payloadAccountId: null,
          creditsObserved: false,
          isRealtime: false,
          error: err instanceof Error ? err.message : t('common.unknown_error'),
        };
      }

      const checkedAtMs = Date.now();
      const reconciliation = reconcileCodexResetUnknownOutcome({
        targetCreditId,
        targetExpiresAtMs,
        expectedAccountId: tx.expectedAccountId,
        liveResult: liveCheck,
        nowMs: checkedAtMs,
      });

      // Always update or clear persisted pending intent BEFORE checking UI mount / context currency.
      applyPendingIntentReconciliationToStorage({
        lockKey: tx.lockKey,
        pendingIntentTransactionId,
        reconciliation,
        liveResult: liveCheck,
        nowMs: checkedAtMs,
      });

      const uiContextCurrent =
        isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) &&
        activeCodexResetTxRef.current?.transactionId === tx.transactionId;

      const liveAccountMatched =
        Boolean(liveCheck) &&
        !hasCodexResetCreditsAccountMismatch(liveCheck!, tx.expectedAccountId);
      if (uiContextCurrent && liveCheck && !liveCheck.error && liveAccountMatched) {
        const observedCount = resolveCodexResetCreditsObservationCount(
          liveCheck.availableCount,
          liveCheck.credits,
          liveCheck.creditsObserved
        );
        if (observedCount !== null) {
          beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
          );
          codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
          commitCodexResetCreditsEvidence(
            liveFile,
            tx.storeKey,
            tx.cacheGeneration,
            liveCheck,
            observedCount
          );
        }
      }

      if (reconciliation.isTerminal) {
        if (uiContextCurrent) {
          // Read-only quota refresh so display converges without auto-clearing cooldowns.
          try {
            const refreshedData = await CODEX_SUMMARY_CONFIG.fetchQuota(
              liveFile,
              t,
              tx.requestScope
            );
            if (
              isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) &&
              activeCodexResetTxRef.current?.transactionId === tx.transactionId
            ) {
              commitIfQuotaCacheCurrent(tx.cacheGeneration, () => {
                setCodexQuota((prev) => {
                  const currentState = getScopedQuotaState(CODEX_CONFIG, prev, liveFile);
                  const nextState = CODEX_SUMMARY_CONFIG.buildSuccessState(
                    refreshedData,
                    liveFile,
                    currentState
                  );
                  return {
                    ...prev,
                    [tx.storeKey]: nextState,
                  };
                });
              });
            }
          } catch {
            // Keep live credit state already committed above.
          }
        }
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: targetCreditId,
          redeemRequestId,
          selectionMode,
          selectedWasEarliest,
          outcome: 'outcome_unknown',
          reconciliationStatus: reconciliation.status,
          gatewayResetStatus: 'not_attempted',
          managerCooldownStatus: 'not_attempted',
          detail: consumeErrorMessage ?? null,
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          notifyCodexResetTerminalUnknown(reconciliation.status, tx.displayName, targetCreditId);
        }
        return;
      }

      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: targetCreditId,
        redeemRequestId,
        selectionMode,
        selectedWasEarliest,
        outcome: 'outcome_unknown',
        reconciliationStatus: reconciliation.status,
        gatewayResetStatus: 'not_attempted',
        managerCooldownStatus: 'not_attempted',
        detail: liveCheck?.error ?? consumeErrorMessage ?? null,
      });

      if (!uiContextCurrent) {
        releaseCodexResetTransaction(tx);
        return;
      }

      // Non-terminal outcome: keep detail stale and keep modal in outcome_unknown.
      markCodexResetCreditsDetailStale(
        liveFile,
        tx.storeKey,
        tx.cacheGeneration,
        liveCheck?.error ?? consumeErrorMessage ?? null
      );

      const nextUnknownStatus: CodexResetUnknownOutcomeStatus =
        reconciliation.status === 'still_available_unverified' ||
        reconciliation.status === 'target_redeeming'
          ? reconciliation.status
          : 'unresolved_unknown';
      const nextTargetExpiresAtMs = reconciliation.targetObservation?.expiresAt
        ? (parseCodexResetCreditTimestampMs(reconciliation.targetObservation.expiresAt) ??
          targetExpiresAtMs)
        : targetExpiresAtMs;
      const nextIsTruncated =
        reconciliation.availableCount !== null &&
        reconciliation.availableCount > reconciliation.candidates.length;

      let notice: CodexResetCreditModalNotice | null = null;
      if (fromManualVerify) {
        if (nextUnknownStatus === 'still_available_unverified') {
          notice = { kind: 'verify_still_available' };
        } else if (nextUnknownStatus === 'target_redeeming') {
          notice = { kind: 'verify_target_redeeming' };
        } else {
          notice = {
            kind: 'verify_still_unknown',
            message: liveCheck?.error ?? undefined,
          };
        }
      }

      updateCodexResetTransaction(tx.transactionId, (current) => ({
        ...current,
        phase: 'outcome_unknown',
        refreshing: false,
        availableCount: reconciliation.availableCount,
        candidates: reconciliation.candidates,
        targetExpiresAtMs: nextTargetExpiresAtMs,
        isListTruncated: nextIsTruncated,
        unknownOutcomeStatus: nextUnknownStatus,
        unknownOutcomeTargetCreditId: targetCreditId,
        unknownOutcomeRedeemRequestId: redeemRequestId,
        unknownOutcomeReason: consumeErrorMessage ?? liveCheck?.error ?? null,
        notice,
      }));
      if (
        !fromManualVerify &&
        isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)
      ) {
        notifyCodexResetNonTerminalUnknown(reconciliation.status, tx.displayName, targetCreditId);
      }
    },
    [
      commitCodexResetCreditsEvidence,
      isCodexResetContextCurrent,
      markCodexResetCreditsDetailStale,
      notifyCodexResetNonTerminalUnknown,
      notifyCodexResetTerminalUnknown,
      releaseCodexResetTransaction,
      setCodexQuota,
      t,
      updateCodexResetTransaction,
    ]
  );

  const resetCodexQuotaForRow = useCallback(
    (row: AccountRow, preferredCreditId?: string) => {
      if (!canResetCodexQuota(row)) return;
      const displayName = getDisplayAccount(row);
      const authIndex = normalizeAuthIndex(
        row.raw['auth_index'] ?? row.raw.authIndex ?? row.authIndex
      );
      if (!authIndex) return;

      if (isCodexChatgptAccountIdInvalid(row.raw)) {
        const message = t('codex_quota.invalid_account_id');
        recordCodexResetCreditAudit({
          accountLabel: displayName,
          accountId: null,
          authIndex,
          outcome: 'account_mismatch',
          detail: message,
        });
        showNotification(
          t('codex_quota.reset_verify_failed', { name: displayName, message }),
          'error'
        );
        return;
      }

      const expectedAccountId = resolveCodexChatgptAccountId(row.raw);
      const storeKey = CODEX_CONFIG.getStoreKey?.(row.raw) ?? row.fileName;
      const requestKey = `${CODEX_CONFIG.type}:${storeKey}`;
      if (
        resettingQuotaKeysRef.current.has(requestKey) ||
        clearingCodexCooldownKeysRef.current.has(requestKey)
      ) {
        return;
      }

      const capturedConnectionFingerprint = connectionFingerprint;
      const capturedRequestScope = authFilesRequestScope;
      const cacheGeneration = captureQuotaCacheGeneration();
      const transactionId = createCodexResetTransactionId();
      const lockKeys = buildCodexResetCreditLockKeys({
        connectionFingerprint: capturedConnectionFingerprint,
        accountId: expectedAccountId,
        storeKey,
      });
      const lockKey = lockKeys[0];
      const normalizedPreferredCreditId =
        typeof preferredCreditId === 'string' && preferredCreditId.trim()
          ? preferredCreditId.trim()
          : null;

      resettingQuotaKeysRef.current.set(requestKey, transactionId);
      setResettingQuotaKeys((prev) => new Set(prev).add(requestKey));

      const clearSyncReservationIfOwned = () => {
        if (resettingQuotaKeysRef.current.get(requestKey) === transactionId) {
          resettingQuotaKeysRef.current.delete(requestKey);
          if (isMountedRef.current) {
            setResettingQuotaKeys((prev) => {
              if (!prev.has(requestKey)) return prev;
              const next = new Set(prev);
              next.delete(requestKey);
              return next;
            });
          }
        }
      };

      const runVerifyTransaction = async () => {
        let lockResult: CodexResetCreditLockAcquireResult;
        try {
          lockResult = await acquireCodexResetCreditLocks(lockKeys);
        } catch (err: unknown) {
          clearSyncReservationIfOwned();
          if (isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
            const message = err instanceof Error ? err.message : t('common.unknown_error');
            showNotification(
              t('codex_quota.reset_verify_failed', { name: displayName, message }),
              'error'
            );
          }
          return;
        }

        if (!lockResult.acquired) {
          clearSyncReservationIfOwned();
          if (isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
            recordCodexResetCreditAudit({
              accountLabel: displayName,
              accountId: expectedAccountId,
              authIndex,
              outcome: 'lock_busy',
              detail: lockResult.reason,
            });
            showNotification(
              t('codex_quota.reset_in_progress_busy', { name: displayName }),
              'warning'
            );
          }
          return;
        }

        const lockHandle = lockResult.handle;
        if (
          !isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration) ||
          resettingQuotaKeysRef.current.get(requestKey) !== transactionId
        ) {
          lockHandle.release();
          clearSyncReservationIfOwned();
          return;
        }

        activeCodexResetLocksRef.current.set(lockKey, lockHandle);

        const endResetTransaction = () => {
          releaseCodexResetTransaction({
            transactionId,
            requestKey,
            lockKey,
            lockHandle,
          });
        };

        const activePendingIntent = getCodexResetPendingIntent(lockKey);
        if (activePendingIntent) {
          // Active unresolved pending intent: run live read-only reconciliation
          // against the guarded (creditId, redeemRequestId) BEFORE clearing the guard
          // or allowing any other card selection / new UUID.
          beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CODEX_CONFIG.type}:reset-credits:${storeKey}`
          );
          codexResetCreditDetailRequestsRef.current.delete(storeKey);

          let liveGuardCheck: CodexResetCreditsData;
          try {
            liveGuardCheck = await fetchCodexResetCredits(row.raw, t, capturedRequestScope);
          } catch (err: unknown) {
            liveGuardCheck = {
              availableCount: null,
              credits: [],
              rawCredits: [],
              payloadAccountId: null,
              creditsObserved: false,
              isRealtime: false,
              error: err instanceof Error ? err.message : t('common.unknown_error'),
            };
          }

          const checkedAtMs = Date.now();
          const reconciliation = reconcileCodexResetUnknownOutcome({
            targetCreditId: activePendingIntent.creditId,
            targetExpiresAtMs: activePendingIntent.expiresAtMs,
            expectedAccountId,
            liveResult: liveGuardCheck,
            nowMs: checkedAtMs,
          });
          // Persist or clear BEFORE checking UI context currency.
          applyPendingIntentReconciliationToStorage({
            lockKey,
            pendingIntentTransactionId: activePendingIntent.transactionId,
            reconciliation,
            liveResult: liveGuardCheck,
            nowMs: checkedAtMs,
          });

          if (!isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
            endResetTransaction();
            return;
          }

          const liveGuardFile = filesRef.current.find(
            (file) => getAuthFileSelectionKey(file) === row.selectionKey
          );
          const liveGuardAuthIndex = liveGuardFile
            ? normalizeAuthIndex(liveGuardFile['auth_index'] ?? liveGuardFile.authIndex)
            : null;
          const liveGuardStoreKey = liveGuardFile
            ? (CODEX_CONFIG.getStoreKey?.(liveGuardFile) ?? liveGuardFile.name)
            : null;
          const liveGuardAccountId =
            liveGuardFile && !isCodexChatgptAccountIdInvalid(liveGuardFile)
              ? resolveCodexChatgptAccountId(liveGuardFile)
              : null;
          if (
            !liveGuardFile ||
            liveGuardFile.runtimeOnly ||
            liveGuardAuthIndex !== authIndex ||
            liveGuardStoreKey !== storeKey ||
            isCodexChatgptAccountIdInvalid(liveGuardFile) ||
            liveGuardAccountId !== expectedAccountId
          ) {
            endResetTransaction();
            recordCodexResetCreditAudit({
              accountLabel: displayName,
              accountId: expectedAccountId,
              authIndex,
              creditId: activePendingIntent.creditId,
              redeemRequestId: activePendingIntent.redeemRequestId,
              outcome: 'account_mismatch',
              detail: 'credential identity changed during pending-intent reconciliation',
            });
            showNotification(
              t('codex_quota.reset_blocked_credential_changed', { name: displayName }),
              'error'
            );
            return;
          }

          if (!lockHandle.renew()) {
            endResetTransaction();
            recordCodexResetCreditAudit({
              accountLabel: displayName,
              accountId: expectedAccountId,
              authIndex,
              creditId: activePendingIntent.creditId,
              redeemRequestId: activePendingIntent.redeemRequestId,
              outcome: 'lock_busy',
              detail: 'lock lease lost during pending-intent reconciliation',
            });
            showNotification(
              t('codex_quota.reset_in_progress_busy', { name: displayName }),
              'warning'
            );
            return;
          }

          const guardAccountMatched = !hasCodexResetCreditsAccountMismatch(
            liveGuardCheck,
            expectedAccountId
          );
          if (!liveGuardCheck.error && guardAccountMatched) {
            const observedCount = resolveCodexResetCreditsObservationCount(
              liveGuardCheck.availableCount,
              liveGuardCheck.credits,
              liveGuardCheck.creditsObserved
            );
            if (observedCount !== null) {
              commitCodexResetCreditsEvidence(
                liveGuardFile,
                storeKey,
                cacheGeneration,
                liveGuardCheck,
                observedCount
              );
            }
          }

          if (reconciliation.isTerminal) {
            try {
              const refreshedData = await CODEX_SUMMARY_CONFIG.fetchQuota(
                liveGuardFile,
                t,
                capturedRequestScope
              );
              if (isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
                commitIfQuotaCacheCurrent(cacheGeneration, () => {
                  setCodexQuota((prev) => {
                    const currentState = getScopedQuotaState(CODEX_CONFIG, prev, liveGuardFile);
                    const nextState = CODEX_SUMMARY_CONFIG.buildSuccessState(
                      refreshedData,
                      liveGuardFile,
                      currentState
                    );
                    return {
                      ...prev,
                      [storeKey]: nextState,
                    };
                  });
                });
              }
            } catch {
              // Keep live credit evidence already committed above without auto-clearing cooldowns.
            }
            endResetTransaction();
            recordCodexResetCreditAudit({
              accountLabel: displayName,
              accountId: expectedAccountId,
              authIndex,
              creditId: activePendingIntent.creditId,
              redeemRequestId: activePendingIntent.redeemRequestId,
              outcome: 'outcome_unknown',
              reconciliationStatus: reconciliation.status,
              gatewayResetStatus: 'not_attempted',
              managerCooldownStatus: 'not_attempted',
            });
            if (isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
              notifyCodexResetTerminalUnknown(
                reconciliation.status,
                displayName,
                activePendingIntent.creditId
              );
            }
            return;
          }

          // Non-terminal pending intent: keep guard intact, block consuming any other card,
          // and open the outcome_unknown modal locked to the preserved (creditId, redeemRequestId).
          markCodexResetCreditsDetailStale(
            liveGuardFile,
            storeKey,
            cacheGeneration,
            liveGuardCheck.error ?? null
          );
          const previousModalTx = activeCodexResetTxRef.current;
          if (previousModalTx && previousModalTx.transactionId !== transactionId) {
            if (
              previousModalTx.refreshing ||
              previousModalTx.phase === 'revalidating' ||
              previousModalTx.phase === 'consuming' ||
              previousModalTx.phase === 'reconciling' ||
              previousModalTx.phase === 'outcome_unknown'
            ) {
              endResetTransaction();
              return;
            }
            releaseCodexResetTransaction(previousModalTx);
          }

          const nextUnknownStatus: CodexResetUnknownOutcomeStatus =
            reconciliation.status === 'still_available_unverified' ||
            reconciliation.status === 'target_redeeming'
              ? reconciliation.status
              : 'unresolved_unknown';
          const nextTargetExpiresAtMs = reconciliation.targetObservation?.expiresAt
            ? (parseCodexResetCreditTimestampMs(reconciliation.targetObservation.expiresAt) ??
              activePendingIntent.expiresAtMs)
            : activePendingIntent.expiresAtMs;

          const unknownTx: ActiveCodexResetTransaction = {
            transactionId,
            pendingIntentTransactionId: activePendingIntent.transactionId,
            row,
            storeKey,
            requestKey,
            lockKey,
            displayName,
            expectedAccountId,
            authIndex,
            connectionFingerprint: capturedConnectionFingerprint,
            requestScope: capturedRequestScope,
            cacheGeneration,
            verificationQuotaGeneration: quotaRequestVersionsRef.current.get(requestKey) ?? 0,
            lockHandle,
            phase: 'outcome_unknown',
            availableCount: reconciliation.availableCount,
            candidates: reconciliation.candidates,
            selectedCreditId: activePendingIntent.creditId,
            targetExpiresAtMs: nextTargetExpiresAtMs,
            selectionMode: 'auto_fefo',
            redeemRequestId: activePendingIntent.redeemRequestId,
            isListTruncated:
              reconciliation.availableCount !== null &&
              reconciliation.availableCount > reconciliation.candidates.length,
            refreshing: false,
            notice: null,
            unknownOutcomeStatus: nextUnknownStatus,
            unknownOutcomeTargetCreditId: activePendingIntent.creditId,
            unknownOutcomeRedeemRequestId: activePendingIntent.redeemRequestId,
            unknownOutcomeReason: liveGuardCheck.error ?? null,
          };
          activeCodexResetTxRef.current = unknownTx;
          setCodexResetModalState(unknownTx);
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            creditId: activePendingIntent.creditId,
            redeemRequestId: activePendingIntent.redeemRequestId,
            outcome: 'outcome_unknown',
            reconciliationStatus: reconciliation.status,
            gatewayResetStatus: 'not_attempted',
            managerCooldownStatus: 'not_attempted',
            detail: liveGuardCheck.error ?? null,
          });
          notifyCodexResetNonTerminalUnknown(
            reconciliation.status,
            displayName,
            activePendingIntent.creditId
          );
          return;
        }

        // Reuse a pending dedicated read only if no ordinary quota refresh has
        // started since it was issued. A newer ordinary generation requires a
        // fresh dedicated read before any reset confirmation can be shown.
        const inFlight = codexResetCreditDetailRequestsRef.current.get(storeKey);
        const quotaGeneration = quotaRequestVersionsRef.current.get(requestKey) ?? 0;
        if (inFlight?.isCurrent() && inFlight.quotaGenerationAtStart !== quotaGeneration) {
          beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CODEX_CONFIG.type}:reset-credits:${storeKey}`
          );
          codexResetCreditDetailRequestsRef.current.delete(storeKey);
        }

        let fresh: CodexResetCreditsData | null;
        try {
          fresh = await loadCodexResetCreditDetails(row);
        } catch (err: unknown) {
          endResetTransaction();
          if (!isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
            return;
          }
          const message = err instanceof Error ? err.message : t('common.unknown_error');
          const status =
            typeof err === 'object' && err !== null && 'status' in err
              ? Number(err.status)
              : undefined;
          commitIfQuotaCacheCurrent(cacheGeneration, () => {
            setCodexQuota((prev) => ({
              ...prev,
              [storeKey]: buildQuotaFailureState(
                CODEX_CONFIG,
                message,
                Number.isFinite(status) ? status : undefined,
                row.raw,
                getScopedQuotaState(CODEX_CONFIG, prev, row.raw)
              ),
            }));
          });
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            outcome: 'verify_failed',
            detail: message,
          });
          showNotification(
            t('codex_quota.reset_verify_failed', { name: displayName, message }),
            'error'
          );
          return;
        }

        if (!fresh || !isCodexResetContextCurrent(capturedConnectionFingerprint, cacheGeneration)) {
          endResetTransaction();
          return;
        }

        if (!lockHandle.renew()) {
          endResetTransaction();
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            creditId: normalizedPreferredCreditId,
            outcome: 'lock_busy',
            detail: 'lock lease lost during initial verification',
          });
          showNotification(
            t('codex_quota.reset_in_progress_busy', { name: displayName }),
            'warning'
          );
          return;
        }

        if (fresh.error) {
          endResetTransaction();
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            outcome: 'verify_failed',
            detail: fresh.error,
          });
          showNotification(
            t('codex_quota.reset_verify_failed', {
              name: displayName,
              message: fresh.error,
            }),
            'error'
          );
          return;
        }

        const verifiedCount = resolveCodexResetCreditsObservationCount(
          fresh.availableCount,
          fresh.credits,
          fresh.creditsObserved
        );
        if (verifiedCount === null) {
          endResetTransaction();
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            outcome: 'invalid_payload',
          });
          showNotification(
            t('codex_quota.reset_verify_failed', {
              name: displayName,
              message: t('codex_quota.reset_credits_invalid_payload'),
            }),
            'error'
          );
          return;
        }

        if (hasCodexResetCreditsAccountMismatch(fresh, expectedAccountId)) {
          endResetTransaction();
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            outcome: 'account_mismatch',
            detail: `payloadAccountId=${fresh.payloadAccountId?.trim() || 'credit_account_mismatch'}`,
          });
          showNotification(
            t('codex_quota.reset_blocked_account_mismatch', { name: displayName }),
            'error'
          );
          return;
        }

        const verificationQuotaGeneration =
          quotaRequestVersionsRef.current.get(requestKey) ?? 0;
        commitCodexResetCreditsEvidence(row.raw, storeKey, cacheGeneration, fresh, verifiedCount);

        const selection = selectCodexResetCreditForConsumption({
          isRealtime: fresh.isRealtime !== false,
          creditsObserved: fresh.creditsObserved,
          availableCount: verifiedCount,
          credits: fresh.credits,
          rawCredits: fresh.rawCredits,
          payloadAccountId: fresh.payloadAccountId,
          expectedAccountId,
          preferredCreditId: normalizedPreferredCreditId,
          allowIncompleteList: true,
        });

        if (!selection.ok || !selection.selectedCredit) {
          endResetTransaction();
          recordCodexResetCreditAudit({
            accountLabel: displayName,
            accountId: expectedAccountId,
            authIndex,
            creditId: normalizedPreferredCreditId,
            outcome: selection.reason ?? 'no_valid_credits',
          });
          notifyCodexResetSelectionBlocked(selection.reason, displayName, verifiedCount);
          return;
        }

        // Release any unconfirmed idle prior modal for a different row so locks never leak;
        // never overwrite a refreshing, in-flight, or outcome_unknown modal.
        const previousModalTx = activeCodexResetTxRef.current;
        if (previousModalTx && previousModalTx.transactionId !== transactionId) {
          if (
            previousModalTx.refreshing ||
            previousModalTx.phase === 'revalidating' ||
            previousModalTx.phase === 'consuming' ||
            previousModalTx.phase === 'reconciling' ||
            previousModalTx.phase === 'outcome_unknown'
          ) {
            endResetTransaction();
            return;
          }
          releaseCodexResetTransaction(previousModalTx);
        }

        const preferredUnavailable = Boolean(
          normalizedPreferredCreditId && !selection.requestedCreditFound
        );
        const notice: CodexResetCreditModalNotice | null = preferredUnavailable
          ? { kind: 'preferred_unavailable', creditId: normalizedPreferredCreditId! }
          : null;

        const nextTx: ActiveCodexResetTransaction = {
          transactionId,
          pendingIntentTransactionId: transactionId,
          row,
          storeKey,
          requestKey,
          lockKey,
          displayName,
          expectedAccountId,
          authIndex,
          connectionFingerprint: capturedConnectionFingerprint,
          requestScope: capturedRequestScope,
          cacheGeneration,
          verificationQuotaGeneration,
          lockHandle,
          phase: 'confirming',
          availableCount: selection.availableCount,
          candidates: selection.candidates,
          // Require explicit user selection when the clicked credit vanished/expired.
          selectedCreditId: preferredUnavailable ? null : selection.selectedCredit.id,
          targetExpiresAtMs: preferredUnavailable ? null : selection.selectedCredit.expiresAtMs,
          selectionMode: preferredUnavailable ? 'manual' : selection.selectionMode,
          redeemRequestId: createCodexRedeemRequestId(),
          isListTruncated: selection.isListTruncated,
          refreshing: false,
          notice,
          unknownOutcomeStatus: null,
          unknownOutcomeTargetCreditId: null,
          unknownOutcomeRedeemRequestId: null,
          unknownOutcomeReason: null,
        };
        activeCodexResetTxRef.current = nextTx;
        setCodexResetModalState(nextTx);
      };

      void runVerifyTransaction();
    },
    [
      authFilesRequestScope,
      canResetCodexQuota,
      commitCodexResetCreditsEvidence,
      connectionFingerprint,
      getDisplayAccount,
      isCodexResetContextCurrent,
      loadCodexResetCreditDetails,
      markCodexResetCreditsDetailStale,
      notifyCodexResetNonTerminalUnknown,
      notifyCodexResetSelectionBlocked,
      notifyCodexResetTerminalUnknown,
      releaseCodexResetTransaction,
      setCodexQuota,
      showNotification,
      t,
    ]
  );

  const handleCodexResetSelectCredit = useCallback(
    (creditId: string) => {
      const tx = activeCodexResetTxRef.current;
      if (!tx || tx.phase !== 'confirming' || tx.refreshing) return;
      const selectedCandidate = tx.candidates.find((candidate) => candidate.id === creditId);
      if (!selectedCandidate) return;
      if (creditId === tx.selectedCreditId) return;

      updateCodexResetTransaction(tx.transactionId, (current) => ({
        ...current,
        selectedCreditId: creditId,
        targetExpiresAtMs: selectedCandidate.expiresAtMs,
        selectionMode: 'manual',
        // Changing the target credit before confirmation starts a distinct consume intent.
        redeemRequestId: createCodexRedeemRequestId(),
      }));
    },
    [updateCodexResetTransaction]
  );

  const handleCodexResetModalClose = useCallback(() => {
    const tx = activeCodexResetTxRef.current;
    if (!tx) return;
    if (
      tx.refreshing ||
      tx.phase === 'revalidating' ||
      tx.phase === 'consuming' ||
      tx.phase === 'reconciling'
    ) {
      return;
    }
    if (tx.phase === 'confirming') {
      const earliest = tx.candidates[0] ?? null;
      const selected = tx.candidates.find((c) => c.id === tx.selectedCreditId) ?? null;
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: tx.selectedCreditId,
        redeemRequestId: tx.redeemRequestId,
        selectionMode: tx.selectionMode,
        selectedWasEarliest:
          earliest && selected ? selected.expiresAtMs <= earliest.expiresAtMs : null,
        outcome: 'cancelled',
      });
    }
    releaseCodexResetTransaction(tx);
  }, [releaseCodexResetTransaction]);

  const handleCodexResetRefreshDetails = useCallback(() => {
    const tx = activeCodexResetTxRef.current;
    if (!tx || tx.phase !== 'confirming' || tx.refreshing) return;
    if (!isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
      releaseCodexResetTransaction(tx);
      return;
    }

    const liveFile = resolveLiveCredentialForCodexReset(tx);
    if (!liveFile) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: tx.selectedCreditId,
        redeemRequestId: tx.redeemRequestId,
        outcome: 'account_mismatch',
        detail: 'credential identity changed before refresh',
      });
      showNotification(
        t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
        'error'
      );
      return;
    }

    if (!tx.lockHandle.renew()) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: tx.selectedCreditId,
        redeemRequestId: tx.redeemRequestId,
        selectionMode: tx.selectionMode,
        outcome: 'lock_busy',
        detail: 'lock lease lost before refresh',
      });
      showNotification(
        t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
        'warning'
      );
      return;
    }
    updateCodexResetTransaction(tx.transactionId, (current) => ({
      ...current,
      refreshing: true,
      notice: null,
    }));

    const runRefresh = async () => {
      let fresh: CodexResetCreditsData;
      try {
        fresh = await fetchCodexResetCredits(liveFile, t, tx.requestScope);
      } catch (err: unknown) {
        const latestTxOnErr = activeCodexResetTxRef.current;
        if (
          !latestTxOnErr ||
          latestTxOnErr.transactionId !== tx.transactionId ||
          !isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)
        ) {
          releaseCodexResetTransaction(tx);
          return;
        }
        const message = err instanceof Error ? err.message : t('common.unknown_error');
        updateCodexResetTransaction(tx.transactionId, (current) => ({
          ...current,
          refreshing: false,
          notice: { kind: 'refresh_failed', message },
        }));
        return;
      }

      const latestTx = activeCodexResetTxRef.current;
      if (
        !latestTx ||
        latestTx.transactionId !== tx.transactionId ||
        !isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)
      ) {
        releaseCodexResetTransaction(tx);
        return;
      }

      const postRefreshLiveFile = resolveLiveCredentialForCodexReset(tx);
      if (!postRefreshLiveFile) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: latestTx.selectedCreditId,
          redeemRequestId: latestTx.redeemRequestId,
          outcome: 'account_mismatch',
          detail: 'credential identity changed during refresh',
        });
        showNotification(
          t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
          'error'
        );
        return;
      }

      if (!tx.lockHandle.renew()) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: latestTx.selectedCreditId,
          redeemRequestId: latestTx.redeemRequestId,
          selectionMode: latestTx.selectionMode,
          outcome: 'lock_busy',
          detail: 'lock lease lost after refresh',
        });
        showNotification(
          t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
          'warning'
        );
        return;
      }

      if (fresh.error) {
        updateCodexResetTransaction(tx.transactionId, (current) => ({
          ...current,
          refreshing: false,
          notice: { kind: 'refresh_failed', message: fresh.error! },
        }));
        return;
      }

      const verifiedCount = resolveCodexResetCreditsObservationCount(
        fresh.availableCount,
        fresh.credits,
        fresh.creditsObserved
      );
      if (verifiedCount === null) {
        updateCodexResetTransaction(tx.transactionId, (current) => ({
          ...current,
          refreshing: false,
          notice: {
            kind: 'refresh_failed',
            message: t('codex_quota.reset_credits_invalid_payload'),
          },
        }));
        return;
      }

      if (hasCodexResetCreditsAccountMismatch(fresh, tx.expectedAccountId)) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: latestTx.selectedCreditId,
          redeemRequestId: latestTx.redeemRequestId,
          outcome: 'account_mismatch',
        });
        showNotification(
          t('codex_quota.reset_blocked_account_mismatch', { name: tx.displayName }),
          'error'
        );
        return;
      }

      beginAccountQuotaRequest(
        quotaRequestVersionsRef.current,
        `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
      );
      codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
      commitCodexResetCreditsEvidence(
        postRefreshLiveFile,
        tx.storeKey,
        tx.cacheGeneration,
        fresh,
        verifiedCount
      );

      const prevSelectedId = latestTx.selectedCreditId;
      const selection = selectCodexResetCreditForConsumption({
        isRealtime: fresh.isRealtime !== false,
        creditsObserved: fresh.creditsObserved,
        availableCount: verifiedCount,
        credits: fresh.credits,
        rawCredits: fresh.rawCredits,
        payloadAccountId: fresh.payloadAccountId,
        expectedAccountId: tx.expectedAccountId,
        preferredCreditId: prevSelectedId,
        allowIncompleteList: true,
      });

      if (!selection.ok || !selection.selectedCredit) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: prevSelectedId,
          redeemRequestId: latestTx.redeemRequestId,
          outcome: selection.reason ?? 'no_valid_credits',
        });
        notifyCodexResetSelectionBlocked(selection.reason, tx.displayName, verifiedCount);
        return;
      }

      const keptSameSelection =
        prevSelectedId !== null && selection.selectedCredit.id === prevSelectedId;
      const previouslySelectedVanished = prevSelectedId !== null && !keptSameSelection;
      const refreshedNotice: CodexResetCreditModalNotice | null = previouslySelectedVanished
        ? { kind: 'preferred_unavailable', creditId: prevSelectedId }
        : null;

      updateCodexResetTransaction(tx.transactionId, (current) => ({
        ...current,
        verificationQuotaGeneration: quotaRequestVersionsRef.current.get(tx.requestKey) ?? 0,
        availableCount: selection.availableCount,
        candidates: selection.candidates,
        // Never silently switch cards when a previously selected credit vanishes.
        selectedCreditId: previouslySelectedVanished ? null : selection.selectedCredit!.id,
        targetExpiresAtMs: previouslySelectedVanished ? null : selection.selectedCredit!.expiresAtMs,
        selectionMode: keptSameSelection
          ? current.selectionMode
          : previouslySelectedVanished
            ? 'manual'
            : 'auto_fefo',
        // Never regenerate redeemRequestId on status refresh when the same card remains selected.
        redeemRequestId: keptSameSelection
          ? current.redeemRequestId
          : createCodexRedeemRequestId(),
        isListTruncated: selection.isListTruncated,
        refreshing: false,
        notice: refreshedNotice,
      }));
    };

    void runRefresh();
  }, [
    commitCodexResetCreditsEvidence,
    isCodexResetContextCurrent,
    notifyCodexResetSelectionBlocked,
    releaseCodexResetTransaction,
    resolveLiveCredentialForCodexReset,
    showNotification,
    t,
    updateCodexResetTransaction,
  ]);

  const handleCodexResetVerifyLiveStatus = useCallback(() => {
    const tx = activeCodexResetTxRef.current;
    if (!tx || tx.phase !== 'outcome_unknown' || tx.refreshing) return;
    const targetCreditId = tx.unknownOutcomeTargetCreditId ?? tx.selectedCreditId;
    const redeemRequestId = tx.unknownOutcomeRedeemRequestId ?? tx.redeemRequestId;
    if (!targetCreditId || !redeemRequestId) {
      releaseCodexResetTransaction(tx);
      return;
    }
    if (!isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
      releaseCodexResetTransaction(tx);
      return;
    }
    const liveFile = resolveLiveCredentialForCodexReset(tx);
    if (!liveFile) {
      releaseCodexResetTransaction(tx);
      showNotification(
        t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
        'error'
      );
      return;
    }

    if (!tx.lockHandle.renew()) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: targetCreditId,
        redeemRequestId,
        selectionMode: tx.selectionMode,
        outcome: 'lock_busy',
        detail: 'lock lease lost before live status verify',
      });
      showNotification(
        t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
        'warning'
      );
      return;
    }
    updateCodexResetTransaction(tx.transactionId, (current) => ({
      ...current,
      refreshing: true,
      notice: null,
    }));

    const earliest = tx.candidates[0] ?? null;
    const selected = tx.candidates.find((c) => c.id === targetCreditId) ?? null;
    void reconcileCodexResetUnknownStatus({
      tx,
      pendingIntentTransactionId: tx.pendingIntentTransactionId,
      liveFile,
      targetCreditId,
      targetExpiresAtMs: tx.targetExpiresAtMs,
      redeemRequestId,
      selectionMode: tx.selectionMode,
      selectedWasEarliest:
        earliest && selected ? selected.expiresAtMs <= earliest.expiresAtMs : true,
      consumeErrorMessage: tx.unknownOutcomeReason,
      fromManualVerify: true,
    });
  }, [
    isCodexResetContextCurrent,
    reconcileCodexResetUnknownStatus,
    releaseCodexResetTransaction,
    resolveLiveCredentialForCodexReset,
    showNotification,
    t,
    updateCodexResetTransaction,
  ]);

  const executeCodexResetConsumeAndSettle = useCallback(
    async (params: {
      tx: ActiveCodexResetTransaction;
      revalidatedLiveFile: AuthFileItem;
      confirmedCreditId: string;
      fixedRedeemRequestId: string;
      targetExpiresAtMs: number | null;
      fixedSelectionMode: CodexResetCreditSelectionMode;
      fixedSelectedWasEarliest: boolean;
      preservePendingIntentOnRejection?: boolean;
    }) => {
      const {
        tx,
        revalidatedLiveFile,
        confirmedCreditId,
        fixedRedeemRequestId,
        targetExpiresAtMs,
        fixedSelectionMode,
        fixedSelectedWasEarliest,
        preservePendingIntentOnRejection = false,
      } = params;
      // Phase 4: Verify lease renewal right before POST /consume; fail closed if lost.
      if (!tx.lockHandle.renew()) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'lock_busy',
          detail: 'lock lease lost before consume',
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          showNotification(
            t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
            'warning'
          );
        }
        return;
      }

      updateCodexResetTransaction(tx.transactionId, (current) => ({
        ...current,
        phase: 'consuming',
        refreshing: false,
        pendingIntentTransactionId: tx.transactionId,
        notice: null,
      }));

      // Write-ahead persistence immediately BEFORE POST /consume so another tab,
      // connection switch, unmount, or reload preserves the exact (creditId, redeemRequestId).
      const existingIntentForRetry = preservePendingIntentOnRejection
        ? getCodexResetPendingIntent(tx.lockKey)
        : null;
      const preservedCreatedAtMs =
        existingIntentForRetry &&
        existingIntentForRetry.creditId === confirmedCreditId &&
        existingIntentForRetry.redeemRequestId === fixedRedeemRequestId
          ? existingIntentForRetry.createdAtMs
          : undefined;
      recordCodexResetPendingIntent({
        lockKey: tx.lockKey,
        transactionId: tx.transactionId,
        ownerId: tx.lockHandle.ownerId,
        creditId: confirmedCreditId,
        redeemRequestId: fixedRedeemRequestId,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        expiresAtMs: targetExpiresAtMs,
        status: 'in_flight',
        ...(preservedCreatedAtMs !== undefined ? { createdAtMs: preservedCreatedAtMs } : {}),
      });

      let consumeResult: ConsumeCodexResetCreditResult;
      try {
        consumeResult = await consumeCodexRateLimitResetCredit({
          file: revalidatedLiveFile,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          t,
          requestScope: tx.requestScope,
        });
      } catch (err: unknown) {
        const message = err instanceof Error ? err.message : t('common.unknown_error');
        if (preservePendingIntentOnRejection) {
          const restoredAtMs = Date.now();
          updateCodexResetPendingIntent(tx.lockKey, tx.transactionId, {
            status: 'still_available_unverified',
            updatedAtMs: restoredAtMs,
            lastCheckedAtMs: restoredAtMs,
            lastObservedCreditStatus: 'available',
          });
        } else {
          clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
        }
        const contextIsCurrent = isCodexResetContextCurrent(
          tx.connectionFingerprint,
          tx.cacheGeneration
        );
        if (
          preservePendingIntentOnRejection &&
          contextIsCurrent &&
          activeCodexResetTxRef.current?.transactionId === tx.transactionId &&
          tx.lockHandle.renew()
        ) {
          updateCodexResetTransaction(tx.transactionId, (current) => ({
            ...current,
            phase: 'outcome_unknown',
            refreshing: false,
            unknownOutcomeStatus: 'still_available_unverified',
            unknownOutcomeTargetCreditId: confirmedCreditId,
            unknownOutcomeRedeemRequestId: fixedRedeemRequestId,
            unknownOutcomeReason: message,
            notice: null,
          }));
        } else {
          releaseCodexResetTransaction(tx);
        }
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'rejected',
          detail: message,
        });
        if (contextIsCurrent) {
          showNotification(
            t('codex_quota.reset_failed', { name: tx.displayName, message }),
            'error'
          );
        }
        return;
      }

      // Phase 5: Reconciling response outcome (POST already completed; renew best-effort).
      void tx.lockHandle.renew();
      if (
        isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) &&
        activeCodexResetTxRef.current?.transactionId === tx.transactionId
      ) {
        updateCodexResetTransaction(tx.transactionId, (current) => ({
          ...current,
          phase: 'reconciling',
        }));
      }

      if (consumeResult.outcome === 'outcome_unknown') {
        updateCodexResetPendingIntent(tx.lockKey, tx.transactionId, {
          status: 'outcome_unknown',
          updatedAtMs: Date.now(),
        });
        await reconcileCodexResetUnknownStatus({
          tx,
          pendingIntentTransactionId: tx.transactionId,
          liveFile: revalidatedLiveFile,
          targetCreditId: confirmedCreditId,
          targetExpiresAtMs,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          consumeErrorMessage: consumeResult.errorMessage ?? null,
          fromManualVerify: false,
        });
        return;
      }

      if (consumeResult.outcome === 'nothing_to_reset') {
        clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'nothing_to_reset',
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          showNotification(
            t('codex_quota.reset_nothing_to_reset', { name: tx.displayName }),
            'warning'
          );
        }
        return;
      }

      if (consumeResult.outcome === 'no_credit') {
        clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
        // Never blindly force availableCount to 0 or wipe other valid cards!
        let remainingCount: number | null = null;
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          markCodexResetCreditsDetailStale(revalidatedLiveFile, tx.storeKey, tx.cacheGeneration);
          try {
            const afterNoCredit = await fetchCodexResetCredits(
              revalidatedLiveFile,
              t,
              tx.requestScope
            );
            if (
              isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) &&
              !afterNoCredit.error &&
              !hasCodexResetCreditsAccountMismatch(afterNoCredit, tx.expectedAccountId)
            ) {
              remainingCount = resolveCodexResetCreditsObservationCount(
                afterNoCredit.availableCount,
                afterNoCredit.credits,
                afterNoCredit.creditsObserved
              );
              if (remainingCount !== null) {
                beginAccountQuotaRequest(
                  quotaRequestVersionsRef.current,
                  `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
                );
                codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
                commitCodexResetCreditsEvidence(
                  revalidatedLiveFile,
                  tx.storeKey,
                  tx.cacheGeneration,
                  afterNoCredit,
                  remainingCount
                );
                setQuotaSnapshotWindowsByRowKey((current) => {
                  const windows = current.get(tx.row.selectionKey);
                  if (!windows) return current;
                  const next = new Map(current);
                  next.set(
                    tx.row.selectionKey,
                    windows.map((window) => ({
                      ...window,
                      reset_credits_available: remainingCount ?? undefined,
                      reset_credits: undefined,
                    }))
                  );
                  return next;
                });
              }
            }
          } catch {
            // Keep detail marked stale without falsely forcing count to 0.
          }
        }

        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'no_credit',
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          if (remainingCount !== null && remainingCount > 0) {
            showNotification(
              t('codex_quota.reset_selected_credit_no_longer_available', {
                name: tx.displayName,
                count: remainingCount,
              }),
              'warning'
            );
          } else {
            showNotification(t('codex_quota.reset_no_credits', { name: tx.displayName }), 'error');
          }
        }
        return;
      }

      if (consumeResult.outcome === 'unsupported_credit_id') {
        const message =
          consumeResult.errorMessage ?? t('codex_quota.reset_unsupported_credit_id', { name: tx.displayName });
        if (preservePendingIntentOnRejection) {
          const restoredAtMs = Date.now();
          updateCodexResetPendingIntent(tx.lockKey, tx.transactionId, {
            status: 'still_available_unverified',
            updatedAtMs: restoredAtMs,
            lastCheckedAtMs: restoredAtMs,
            lastObservedCreditStatus: 'available',
          });
        } else {
          clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
        }
        const contextIsCurrent = isCodexResetContextCurrent(
          tx.connectionFingerprint,
          tx.cacheGeneration
        );
        if (
          preservePendingIntentOnRejection &&
          contextIsCurrent &&
          activeCodexResetTxRef.current?.transactionId === tx.transactionId &&
          tx.lockHandle.renew()
        ) {
          updateCodexResetTransaction(tx.transactionId, (current) => ({
            ...current,
            phase: 'outcome_unknown',
            refreshing: false,
            unknownOutcomeStatus: 'still_available_unverified',
            unknownOutcomeTargetCreditId: confirmedCreditId,
            unknownOutcomeRedeemRequestId: fixedRedeemRequestId,
            unknownOutcomeReason: message,
            notice: null,
          }));
        } else {
          releaseCodexResetTransaction(tx);
        }
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'unsupported_credit_id',
          detail: consumeResult.errorMessage ?? null,
        });
        if (contextIsCurrent) {
          showNotification(
            t('codex_quota.reset_unsupported_credit_id', { name: tx.displayName }),
            'error'
          );
        }
        return;
      }

      if (consumeResult.outcome === 'rejected') {
        const message = consumeResult.errorMessage || t('common.unknown_error');
        if (preservePendingIntentOnRejection) {
          const restoredAtMs = Date.now();
          updateCodexResetPendingIntent(tx.lockKey, tx.transactionId, {
            status: 'still_available_unverified',
            updatedAtMs: restoredAtMs,
            lastCheckedAtMs: restoredAtMs,
            lastObservedCreditStatus: 'available',
          });
        } else {
          clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
        }
        const contextIsCurrent = isCodexResetContextCurrent(
          tx.connectionFingerprint,
          tx.cacheGeneration
        );
        if (
          preservePendingIntentOnRejection &&
          contextIsCurrent &&
          activeCodexResetTxRef.current?.transactionId === tx.transactionId &&
          tx.lockHandle.renew()
        ) {
          updateCodexResetTransaction(tx.transactionId, (current) => ({
            ...current,
            phase: 'outcome_unknown',
            refreshing: false,
            unknownOutcomeStatus: 'still_available_unverified',
            unknownOutcomeTargetCreditId: confirmedCreditId,
            unknownOutcomeRedeemRequestId: fixedRedeemRequestId,
            unknownOutcomeReason: message,
            notice: null,
          }));
        } else {
          releaseCodexResetTransaction(tx);
        }
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'rejected',
          detail: message,
        });
        if (contextIsCurrent) {
          showNotification(
            t('codex_quota.reset_failed', { name: tx.displayName, message }),
            'error'
          );
        }
        return;
      }

      // Explicit success: 'reset' or 'already_redeemed'.
      clearCodexResetPendingIntent(tx.lockKey, tx.transactionId);
      if (
        !isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) ||
        activeCodexResetTxRef.current?.transactionId !== tx.transactionId
      ) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          consumedCreditId: consumeResult.consumedCreditId ?? null,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: consumeResult.outcome,
          gatewayResetStatus: 'not_attempted',
          managerCooldownStatus: 'not_attempted',
          detail: 'context changed while consume was in flight',
        });
        return;
      }

      const postMutationIsCurrent = beginAccountQuotaRequest(
        quotaRequestVersionsRef.current,
        tx.requestKey
      );
      // Clear the pre-reset cached reset-credit count and detail list immediately so
      // the UI cannot keep offering the consumed card until the refreshed quota lands.
      commitIfQuotaCacheCurrent(tx.cacheGeneration, () => {
        setCodexQuota((prev) => {
          const current = getScopedQuotaState(CODEX_CONFIG, prev, revalidatedLiveFile);
          const baseState: CodexQuotaState = current ?? {
            status: 'success',
            windows: [],
            ...buildQuotaCredentialIdentity(revalidatedLiveFile),
          };
          const nowMs = Date.now();
          return {
            ...prev,
            [tx.storeKey]: {
              ...baseState,
              rateLimitResetCreditsAvailableCount: null,
              resetCreditsCountSource: 'summary',
              rateLimitResetCredits: [],
              rateLimitResetCreditsError: null,
              resetCreditsEvidenceAtMs: nowMs,
              resetCreditsCountEvidenceAtMs: null,
              resetCreditsDetailEvidenceAtMs: null,
              resetCreditsDetailStale: true,
            },
          };
        });
      });
      // A consumed credit invalidates any pre-mutation dedicated reads.
      beginAccountQuotaRequest(
        quotaRequestVersionsRef.current,
        `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
      );
      codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
      setQuotaSnapshotWindowsByRowKey((current) => {
        const windows = current.get(tx.row.selectionKey);
        if (!windows) return current;
        const next = new Map(current);
        next.set(
          tx.row.selectionKey,
          windows.map((window) => ({
            ...window,
            reset_credits_available: undefined,
            reset_credits: undefined,
          }))
        );
        return next;
      });
      // Flow: reset credit succeeds -> one-shot quota verification ->
      // recover a CPAMP-owned disable (if any) -> sync CPA runtime cooldown.
      const wasDisabled = revalidatedLiveFile.disabled === true;
      let gatewaySyncSuccess = !tx.authIndex && !wasDisabled;
      let credentialRecoverySuccess = !wasDisabled;
      let gatewayResetStatus: CodexResetAuditGatewayStatus = 'not_attempted';
      let managerCooldownStatus: CodexResetAuditCooldownStatus = 'not_attempted';

      if (tx.authIndex && !wasDisabled) {
        try {
          await authFilesApi.resetQuota(tx.authIndex, tx.requestScope);
          gatewaySyncSuccess = true;
          gatewayResetStatus = 'succeeded';
        } catch (resetErr) {
          console.warn(
            '[Accounts] Failed to reset gateway cooldown quota after consuming reset credit:',
            resetErr
          );
          gatewaySyncSuccess = false;
          gatewayResetStatus = 'failed';
        }
      }

      const isPostMutationVerificationCurrent = () =>
        postMutationIsCurrent() &&
        isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration);

      let quotaRefreshSuccess = false;
      let quotaHealthy = false;
      // Pin the cooldown generation before starting the healthy quota
      // observation. Never replace this token with a later list refresh.
      let recoveryGeneration: { cooldownId: number; updatedAtMs: number } | null = null;
      if (
        wasDisabled &&
        tx.authIndex &&
        featureAvailability.managerServiceBase &&
        managementKey
      ) {
        try {
          const cooldowns = await usageServiceApi.getActiveQuotaCooldowns(
            featureAvailability.managerServiceBase,
            managementKey
          );
          const matches = cooldowns.filter(
            (cooldown) =>
              cooldown.authFileName === revalidatedLiveFile.name &&
              cooldown.authIndex === tx.authIndex &&
              cooldown.provider === 'codex' &&
              cooldown.owner === 'cpamp_usage_429'
          );
          const cooldown = matches.length === 1 ? matches[0] : null;
          if (
            cooldown &&
            Number.isSafeInteger(cooldown.cooldownId) &&
            Number.isSafeInteger(cooldown.updatedAtMs) &&
            cooldown.cooldownId! > 0 &&
            cooldown.updatedAtMs! > 0
          ) {
            recoveryGeneration = {
              cooldownId: cooldown.cooldownId!,
              updatedAtMs: cooldown.updatedAtMs!,
            };
          }
        } catch (error) {
          console.warn('[Accounts] Failed to pin quota cooldown recovery generation:', error);
        }
      }

      try {
        const data = await CODEX_CONFIG.fetchQuota(revalidatedLiveFile, t, tx.requestScope);
        const healthState = CODEX_CONFIG.buildSuccessState(data, revalidatedLiveFile);
        quotaHealthy =
          data.windows.some(
            (window) =>
              typeof window.usedPercent === 'number' && Number.isFinite(window.usedPercent)
          ) && isKnownHealthyCodexQuota(healthState);
        if (isPostMutationVerificationCurrent()) {
          commitIfQuotaCacheCurrent(tx.cacheGeneration, () => {
            setCodexQuota((prev) => {
              const currentState = getScopedQuotaState(CODEX_CONFIG, prev, revalidatedLiveFile);
              const nextState = CODEX_CONFIG.buildSuccessState(
                data,
                revalidatedLiveFile,
                currentState
              );
              return {
                ...prev,
                [tx.storeKey]: nextState,
              };
            });
          });
        }
        quotaRefreshSuccess = isPostMutationVerificationCurrent();
        if (!quotaRefreshSuccess) quotaHealthy = false;
      } catch (refreshErr) {
        console.warn(
          '[Accounts] Failed to refresh quota after consuming reset credit:',
          refreshErr
        );
        quotaRefreshSuccess = false;
      }

      if (
        wasDisabled &&
        quotaRefreshSuccess &&
        quotaHealthy &&
        tx.authIndex &&
        recoveryGeneration &&
        featureAvailability.managerServiceBase &&
        managementKey &&
        isPostMutationVerificationCurrent()
      ) {
        try {
          const recovery = await usageServiceApi.recoverQuotaCooldown(
            featureAvailability.managerServiceBase,
            managementKey,
            {
              authFileName: revalidatedLiveFile.name,
              authIndex: tx.authIndex,
              provider: 'codex',
              ...recoveryGeneration,
            }
          );
          credentialRecoverySuccess = recovery.recovered === true;
          managerCooldownStatus = credentialRecoverySuccess ? 'succeeded' : 'failed';
          if (credentialRecoverySuccess) {
            try {
              await authFilesApi.resetQuota(tx.authIndex, tx.requestScope);
              gatewaySyncSuccess = true;
              gatewayResetStatus = 'succeeded';
            } catch (resetErr) {
              console.warn(
                '[Accounts] Failed to reset gateway cooldown after recovering CPAMP quota disable:',
                resetErr
              );
              gatewaySyncSuccess = false;
              gatewayResetStatus = 'failed';
            }
            if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
              await Promise.allSettled([loadFiles(), loadQuotaCooldowns()]);
            }
          }
        } catch (recoverErr) {
          console.warn(
            '[Accounts] Failed to recover CPAMP-owned quota cooldown after consuming reset credit:',
            recoverErr
          );
          credentialRecoverySuccess = false;
          managerCooldownStatus = 'failed';
        }
      } else if (wasDisabled) {
        managerCooldownStatus = 'skipped';
        gatewayResetStatus = 'skipped';
      }

      releaseCodexResetTransaction(tx);

      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: confirmedCreditId,
        consumedCreditId: consumeResult.consumedCreditId ?? null,
        redeemRequestId: fixedRedeemRequestId,
        selectionMode: fixedSelectionMode,
        selectedWasEarliest: fixedSelectedWasEarliest,
        outcome: consumeResult.outcome,
        gatewayResetStatus,
        managerCooldownStatus,
        detail: consumeResult.consumedCreditMismatch
          ? `consumedCreditMismatch requested=${confirmedCreditId} actual=${consumeResult.consumedCreditId ?? 'unknown'}`
          : null,
      });

      if (!isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
        return;
      }

      invalidateCodexCredentialStatusForSelectionKeys([tx.row.selectionKey], {
        supersedeAuthenticationActionEvidence: true,
        supersedeQuotaActionEvidence: quotaRefreshSuccess,
        supersedeCooldownEvidence: wasDisabled
          ? credentialRecoverySuccess
          : gatewaySyncSuccess,
      });

      if (consumeResult.consumedCreditMismatch) {
        showNotification(
          t('codex_quota.reset_credit_mismatch_warning', {
            name: tx.displayName,
            requestedId: formatCodexResetCreditShortId(confirmedCreditId),
            actualId: formatCodexResetCreditShortId(consumeResult.consumedCreditId),
          }),
          'warning'
        );
      } else if (gatewaySyncSuccess && quotaRefreshSuccess && credentialRecoverySuccess) {
        showNotification(t('codex_quota.reset_success', { name: tx.displayName }), 'success');
      } else if (!gatewaySyncSuccess && credentialRecoverySuccess) {
        showNotification(
          t('codex_quota.reset_gateway_failed', {
            name: tx.displayName,
            defaultValue: `${tx.displayName} 已完成重置，但同步网关冷却失败，请稍后重试或手动刷新网关。`,
          }),
          'warning'
        );
      } else {
        showNotification(
          t('codex_quota.reset_partial_success', { name: tx.displayName }),
          'warning'
        );
      }
    },
    [
      commitCodexResetCreditsEvidence,
      featureAvailability.managerServiceBase,
      invalidateCodexCredentialStatusForSelectionKeys,
      isCodexResetContextCurrent,
      loadFiles,
      loadQuotaCooldowns,
      managementKey,
      markCodexResetCreditsDetailStale,
      reconcileCodexResetUnknownStatus,
      releaseCodexResetTransaction,
      setCodexQuota,
      showNotification,
      t,
      updateCodexResetTransaction,
    ]
  );

  const handleCodexResetRetrySameIntent = useCallback(() => {
    const tx = activeCodexResetTxRef.current;
    if (
      !tx ||
      tx.phase !== 'outcome_unknown' ||
      tx.refreshing ||
      tx.unknownOutcomeStatus !== 'still_available_unverified' ||
      !tx.unknownOutcomeTargetCreditId ||
      !tx.unknownOutcomeRedeemRequestId
    ) {
      return;
    }

    const targetCreditId = tx.unknownOutcomeTargetCreditId;
    const fixedRedeemRequestId = tx.unknownOutcomeRedeemRequestId;
    const fixedSelectionMode = tx.selectionMode;
    const earliest = tx.candidates[0] ?? null;
    const selected = tx.candidates.find((candidate) => candidate.id === targetCreditId) ?? null;
    const fixedSelectedWasEarliest =
      earliest && selected ? selected.expiresAtMs <= earliest.expiresAtMs : true;

    if (!isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
      releaseCodexResetTransaction(tx);
      return;
    }
    const liveFile = resolveLiveCredentialForCodexReset(tx);
    if (!liveFile) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: targetCreditId,
        redeemRequestId: fixedRedeemRequestId,
        selectionMode: fixedSelectionMode,
        selectedWasEarliest: fixedSelectedWasEarliest,
        outcome: 'account_mismatch',
        detail: 'credential identity changed before explicit same-intent retry',
      });
      showNotification(
        t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
        'error'
      );
      return;
    }

    if (!tx.lockHandle.renew()) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: targetCreditId,
        redeemRequestId: fixedRedeemRequestId,
        selectionMode: fixedSelectionMode,
        selectedWasEarliest: fixedSelectedWasEarliest,
        outcome: 'lock_busy',
        detail: 'lock lease lost before explicit same-intent retry',
      });
      showNotification(
        t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
        'warning'
      );
      return;
    }

    updateCodexResetTransaction(tx.transactionId, (current) => ({
      ...current,
      phase: 'revalidating',
      refreshing: false,
      notice: null,
    }));

    const runSameIntentRetry = async () => {
      let liveReval: CodexResetCreditsData;
      try {
        liveReval = await fetchCodexResetCredits(liveFile, t, tx.requestScope);
      } catch (err: unknown) {
        liveReval = {
          availableCount: null,
          credits: [],
          rawCredits: [],
          payloadAccountId: null,
          creditsObserved: false,
          isRealtime: false,
          error: err instanceof Error ? err.message : t('common.unknown_error'),
        };
      }

      const checkedAtMs = Date.now();
      const reconciliation = reconcileCodexResetUnknownOutcome({
        targetCreditId,
        targetExpiresAtMs: tx.targetExpiresAtMs,
        expectedAccountId: tx.expectedAccountId,
        liveResult: liveReval,
        nowMs: checkedAtMs,
      });
      applyPendingIntentReconciliationToStorage({
        lockKey: tx.lockKey,
        pendingIntentTransactionId: tx.pendingIntentTransactionId,
        reconciliation,
        liveResult: liveReval,
        nowMs: checkedAtMs,
      });

      if (
        !isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) ||
        activeCodexResetTxRef.current?.transactionId !== tx.transactionId
      ) {
        releaseCodexResetTransaction(tx);
        return;
      }

      const revalidatedLiveFile = resolveLiveCredentialForCodexReset(tx);
      if (!revalidatedLiveFile) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: targetCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'account_mismatch',
          detail: 'credential identity changed during explicit same-intent retry revalidation',
        });
        showNotification(
          t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
          'error'
        );
        return;
      }

      const liveAccountMatched = !hasCodexResetCreditsAccountMismatch(
        liveReval,
        tx.expectedAccountId
      );
      if (!liveReval.error && liveAccountMatched) {
        const observedCount = resolveCodexResetCreditsObservationCount(
          liveReval.availableCount,
          liveReval.credits,
          liveReval.creditsObserved
        );
        if (observedCount !== null) {
          beginAccountQuotaRequest(
            quotaRequestVersionsRef.current,
            `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
          );
          codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
          commitCodexResetCreditsEvidence(
            revalidatedLiveFile,
            tx.storeKey,
            tx.cacheGeneration,
            liveReval,
            observedCount
          );
        }
      }

      if (reconciliation.isTerminal) {
        try {
          const refreshedData = await CODEX_SUMMARY_CONFIG.fetchQuota(
            revalidatedLiveFile,
            t,
            tx.requestScope
          );
          if (
            isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) &&
            activeCodexResetTxRef.current?.transactionId === tx.transactionId
          ) {
            commitIfQuotaCacheCurrent(tx.cacheGeneration, () => {
              setCodexQuota((prev) => {
                const currentState = getScopedQuotaState(
                  CODEX_CONFIG,
                  prev,
                  revalidatedLiveFile
                );
                const nextState = CODEX_SUMMARY_CONFIG.buildSuccessState(
                  refreshedData,
                  revalidatedLiveFile,
                  currentState
                );
                return {
                  ...prev,
                  [tx.storeKey]: nextState,
                };
              });
            });
          }
        } catch {
          // Keep live credit state committed above without auto-clearing cooldowns.
        }
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: targetCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'outcome_unknown',
          reconciliationStatus: reconciliation.status,
          gatewayResetStatus: 'not_attempted',
          managerCooldownStatus: 'not_attempted',
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          notifyCodexResetTerminalUnknown(reconciliation.status, tx.displayName, targetCreditId);
        }
        return;
      }

      if (reconciliation.status !== 'still_available_unverified') {
        markCodexResetCreditsDetailStale(
          revalidatedLiveFile,
          tx.storeKey,
          tx.cacheGeneration,
          liveReval.error ?? null
        );
        const nextUnknownStatus: CodexResetUnknownOutcomeStatus =
          reconciliation.status === 'target_redeeming'
            ? 'target_redeeming'
            : 'unresolved_unknown';
        updateCodexResetTransaction(tx.transactionId, (current) => ({
          ...current,
          phase: 'outcome_unknown',
          refreshing: false,
          availableCount: reconciliation.availableCount,
          candidates: reconciliation.candidates,
          isListTruncated:
            reconciliation.availableCount !== null &&
            reconciliation.availableCount > reconciliation.candidates.length,
          unknownOutcomeStatus: nextUnknownStatus,
          notice:
            nextUnknownStatus === 'target_redeeming'
              ? { kind: 'verify_target_redeeming' }
              : { kind: 'verify_still_unknown', message: liveReval.error ?? undefined },
        }));
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: targetCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'outcome_unknown',
          reconciliationStatus: reconciliation.status,
          gatewayResetStatus: 'not_attempted',
          managerCooldownStatus: 'not_attempted',
          detail: liveReval.error ?? null,
        });
        notifyCodexResetNonTerminalUnknown(reconciliation.status, tx.displayName, targetCreditId);
        return;
      }

      const nextTargetExpiresAtMs = reconciliation.targetObservation?.expiresAt
        ? (parseCodexResetCreditTimestampMs(reconciliation.targetObservation.expiresAt) ??
          tx.targetExpiresAtMs)
        : tx.targetExpiresAtMs;

      await executeCodexResetConsumeAndSettle({
        tx,
        revalidatedLiveFile,
        confirmedCreditId: targetCreditId,
        fixedRedeemRequestId,
        targetExpiresAtMs: nextTargetExpiresAtMs,
        fixedSelectionMode,
        fixedSelectedWasEarliest,
        preservePendingIntentOnRejection: true,
      });
    };

    void runSameIntentRetry();
  }, [
    commitCodexResetCreditsEvidence,
    executeCodexResetConsumeAndSettle,
    isCodexResetContextCurrent,
    markCodexResetCreditsDetailStale,
    notifyCodexResetNonTerminalUnknown,
    notifyCodexResetTerminalUnknown,
    releaseCodexResetTransaction,
    resolveLiveCredentialForCodexReset,
    setCodexQuota,
    showNotification,
    t,
    updateCodexResetTransaction,
  ]);

  const handleCodexResetConfirm = useCallback(() => {
    const tx = activeCodexResetTxRef.current;
    if (
      !tx ||
      tx.phase !== 'confirming' ||
      tx.refreshing ||
      !tx.selectedCreditId ||
      !tx.redeemRequestId
    ) {
      return;
    }

    const confirmedCreditId = tx.selectedCreditId;
    const fixedRedeemRequestId = tx.redeemRequestId;
    const fixedSelectionMode = tx.selectionMode;
    const earliestBeforeConfirm = tx.candidates[0] ?? null;
    const selectedBeforeConfirm =
      tx.candidates.find((candidate) => candidate.id === confirmedCreditId) ?? null;
    const fixedSelectedWasEarliest =
      earliestBeforeConfirm && selectedBeforeConfirm
        ? selectedBeforeConfirm.expiresAtMs <= earliestBeforeConfirm.expiresAtMs
        : true;

    if (!tx.lockHandle.renew()) {
      releaseCodexResetTransaction(tx);
      recordCodexResetCreditAudit({
        accountLabel: tx.displayName,
        accountId: tx.expectedAccountId,
        authIndex: tx.authIndex,
        creditId: confirmedCreditId,
        redeemRequestId: fixedRedeemRequestId,
        selectionMode: fixedSelectionMode,
        selectedWasEarliest: fixedSelectedWasEarliest,
        outcome: 'lock_busy',
        detail: 'lock lease lost before revalidation',
      });
      if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
        showNotification(
          t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
          'warning'
        );
      }
      return;
    }
    updateCodexResetTransaction(tx.transactionId, (current) => ({
      ...current,
      phase: 'revalidating',
      notice: null,
    }));

    const runConfirmedReset = async () => {
      // Phase 3: Revalidating local context, live credential identity, and live upstream card.
      if (!isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
        releaseCodexResetTransaction(tx);
        return;
      }

      if (
        (quotaRequestVersionsRef.current.get(tx.requestKey) ?? 0) !==
        tx.verificationQuotaGeneration
      ) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'verify_failed',
          detail: 'quota generation superseded before consume',
        });
        showNotification(
          t('codex_quota.reset_verify_failed', {
            name: tx.displayName,
            message: t('codex_quota.reset_credits_invalid_payload'),
          }),
          'error'
        );
        return;
      }

      const liveFile = resolveLiveCredentialForCodexReset(tx);
      if (!liveFile) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'account_mismatch',
          detail: 'credential identity changed before consume',
        });
        showNotification(
          t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
          'error'
        );
        return;
      }

      let liveReval: CodexResetCreditsData;
      try {
        liveReval = await fetchCodexResetCredits(liveFile, t, tx.requestScope);
      } catch (err: unknown) {
        releaseCodexResetTransaction(tx);
        const message = err instanceof Error ? err.message : t('common.unknown_error');
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'verify_failed',
          detail: message,
        });
        if (isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration)) {
          showNotification(
            t('codex_quota.reset_verify_failed', { name: tx.displayName, message }),
            'error'
          );
        }
        return;
      }

      if (
        !isCodexResetContextCurrent(tx.connectionFingerprint, tx.cacheGeneration) ||
        activeCodexResetTxRef.current?.transactionId !== tx.transactionId
      ) {
        releaseCodexResetTransaction(tx);
        return;
      }

      if (
        (quotaRequestVersionsRef.current.get(tx.requestKey) ?? 0) !==
        tx.verificationQuotaGeneration
      ) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'verify_failed',
          detail: 'quota generation superseded during revalidation',
        });
        showNotification(
          t('codex_quota.reset_verify_failed', {
            name: tx.displayName,
            message: t('codex_quota.reset_credits_invalid_payload'),
          }),
          'error'
        );
        return;
      }

      const revalidatedLiveFile = resolveLiveCredentialForCodexReset(tx);
      if (!revalidatedLiveFile) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'account_mismatch',
          detail: 'credential identity changed during revalidation',
        });
        showNotification(
          t('codex_quota.reset_blocked_credential_changed', { name: tx.displayName }),
          'error'
        );
        return;
      }

      if (liveReval.error) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'verify_failed',
          detail: liveReval.error,
        });
        showNotification(
          t('codex_quota.reset_verify_failed', {
            name: tx.displayName,
            message: liveReval.error,
          }),
          'error'
        );
        return;
      }

      const liveRevalCount = resolveCodexResetCreditsObservationCount(
        liveReval.availableCount,
        liveReval.credits,
        liveReval.creditsObserved
      );
      if (liveRevalCount === null) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'invalid_payload',
        });
        showNotification(
          t('codex_quota.reset_verify_failed', {
            name: tx.displayName,
            message: t('codex_quota.reset_credits_invalid_payload'),
          }),
          'error'
        );
        return;
      }

      if (hasCodexResetCreditsAccountMismatch(liveReval, tx.expectedAccountId)) {
        releaseCodexResetTransaction(tx);
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: 'account_mismatch',
        });
        showNotification(
          t('codex_quota.reset_blocked_account_mismatch', { name: tx.displayName }),
          'error'
        );
        return;
      }

      beginAccountQuotaRequest(
        quotaRequestVersionsRef.current,
        `${CODEX_CONFIG.type}:reset-credits:${tx.storeKey}`
      );
      codexResetCreditDetailRequestsRef.current.delete(tx.storeKey);
      commitCodexResetCreditsEvidence(
        revalidatedLiveFile,
        tx.storeKey,
        tx.cacheGeneration,
        liveReval,
        liveRevalCount
      );

      const revalSelection = selectCodexResetCreditForConsumption({
        isRealtime: liveReval.isRealtime !== false,
        creditsObserved: liveReval.creditsObserved,
        availableCount: liveRevalCount,
        credits: liveReval.credits,
        rawCredits: liveReval.rawCredits,
        payloadAccountId: liveReval.payloadAccountId,
        expectedAccountId: tx.expectedAccountId,
        requiredCreditId: confirmedCreditId,
        allowIncompleteList: true,
      });

      if (!revalSelection.ok || !revalSelection.selectedCredit) {
        recordCodexResetCreditAudit({
          accountLabel: tx.displayName,
          accountId: tx.expectedAccountId,
          authIndex: tx.authIndex,
          creditId: confirmedCreditId,
          redeemRequestId: fixedRedeemRequestId,
          selectionMode: fixedSelectionMode,
          selectedWasEarliest: fixedSelectedWasEarliest,
          outcome: revalSelection.reason ?? 'selected_credit_unavailable',
        });

        // Never silently switch to another card: require explicit user selection or close.
        if (
          revalSelection.reason === 'selected_credit_unavailable' &&
          revalSelection.candidates.length > 0
        ) {
          if (!tx.lockHandle.renew()) {
            releaseCodexResetTransaction(tx);
            recordCodexResetCreditAudit({
              accountLabel: tx.displayName,
              accountId: tx.expectedAccountId,
              authIndex: tx.authIndex,
              creditId: confirmedCreditId,
              redeemRequestId: fixedRedeemRequestId,
              selectionMode: fixedSelectionMode,
              selectedWasEarliest: fixedSelectedWasEarliest,
              outcome: 'lock_busy',
              detail: 'lock lease lost after revalidation invalidated target',
            });
            showNotification(
              t('codex_quota.reset_in_progress_busy', { name: tx.displayName }),
              'warning'
            );
            return;
          }
          updateCodexResetTransaction(tx.transactionId, (current) => ({
            ...current,
            phase: 'confirming',
            availableCount: revalSelection.availableCount,
            candidates: revalSelection.candidates,
            selectedCreditId: null,
            targetExpiresAtMs: null,
            selectionMode: 'manual',
            redeemRequestId: createCodexRedeemRequestId(),
            isListTruncated: revalSelection.isListTruncated,
            refreshing: false,
            notice: { kind: 'revalidation_invalidated', creditId: confirmedCreditId },
          }));
          showNotification(
            t('codex_quota.reset_selected_credit_invalidated', { name: tx.displayName }),
            'warning'
          );
          return;
        }

        releaseCodexResetTransaction(tx);
        notifyCodexResetSelectionBlocked(
          revalSelection.reason,
          tx.displayName,
          liveRevalCount
        );
        return;
      }

      await executeCodexResetConsumeAndSettle({
        tx,
        revalidatedLiveFile,
        confirmedCreditId,
        fixedRedeemRequestId,
        targetExpiresAtMs: revalSelection.selectedCredit.expiresAtMs,
        fixedSelectionMode,
        fixedSelectedWasEarliest,
        preservePendingIntentOnRejection: false,
      });
    };

    void runConfirmedReset();
  }, [
    commitCodexResetCreditsEvidence,
    executeCodexResetConsumeAndSettle,
    isCodexResetContextCurrent,
    notifyCodexResetSelectionBlocked,
    releaseCodexResetTransaction,
    resolveLiveCredentialForCodexReset,
    showNotification,
    t,
    updateCodexResetTransaction,
  ]);

  const handleBatchStatus = useCallback(
    async (enabled: boolean, targets = selectedRows) => {
      const patchTargets = targets
        .filter((row) => !row.runtimeOnly)
        .map((row) => getAuthFilePatchTarget(row.raw));
      if (patchTargets.length === 0) return;
      setStatusUpdating(true);
      try {
        await batchSetStatus(patchTargets, enabled);
        if (patchTargets.length > 1) await loadFiles();
        deselectAll();
      } finally {
        setStatusUpdating(false);
      }
    },
    [batchSetStatus, deselectAll, loadFiles, selectedRows]
  );

  const patchPriorityRows = useCallback(
    async (targets: AccountRow[], priority: number) => {
      const patchTargets = targets
        .filter((row) => !row.runtimeOnly)
        .map((row) => getAuthFilePatchTarget(row.raw));
      return await batchPatchFields(patchTargets, { priority });
    },
    [batchPatchFields]
  );

  const startInlinePriorityEdit = useCallback((row: AccountRow) => {
    if (row.runtimeOnly) return;
    inlinePriorityCancelledRef.current = false;
    inlinePrioritySavingRef.current = false;
    setInlinePrioritySaving(false);
    setEditingPriorityState({
      rowKey: row.selectionKey,
      value: String(row.priority ?? 0),
    });
  }, []);

  const cancelInlinePriorityEdit = useCallback(() => {
    inlinePriorityCancelledRef.current = true;
    setEditingPriorityState(null);
    setInlinePrioritySaving(false);
  }, []);

  const handleInlinePriorityBlur = useCallback(
    async (row: AccountRow, rawValue: string) => {
      if (inlinePriorityCancelledRef.current) {
        inlinePriorityCancelledRef.current = false;
        return;
      }
      if (inlinePrioritySavingRef.current) {
        return;
      }

      const trimmed = rawValue.trim();
      const currentPriority = row.priority ?? 0;

      const parsed = parsePriorityValue(trimmed);
      if (parsed === null) {
        showNotification(t('accounts.priority_invalid'), 'error');
        setEditingPriorityState(null);
        return;
      }

      if (parsed === currentPriority) {
        setEditingPriorityState(null);
        return;
      }

      inlinePrioritySavingRef.current = true;
      setInlinePrioritySaving(true);
      try {
        const result = await patchPriorityRows([row], parsed);
        if (result && result.failed > 0) {
          showNotification(
            t('accounts.priority_update_failed', { defaultValue: '更新优先级失败' }),
            'error'
          );
        }
      } catch (error) {
        showNotification(
          error instanceof Error
            ? error.message
            : t('accounts.priority_update_failed', { defaultValue: '更新优先级失败' }),
          'error'
        );
      } finally {
        inlinePrioritySavingRef.current = false;
        setInlinePrioritySaving(false);
        setEditingPriorityState(null);
      }
    },
    [patchPriorityRows, showNotification, t]
  );

  const patchNoteRows = useCallback(
    async (targets: AccountRow[], note: string) => {
      const patchTargets = targets
        .filter((row) => !row.runtimeOnly)
        .map((row) => getAuthFilePatchTarget(row.raw));
      return await batchPatchFields(patchTargets, { note });
    },
    [batchPatchFields]
  );

  const startInlineNoteEdit = useCallback((row: AccountRow) => {
    if (row.runtimeOnly) return;
    inlineNoteCancelledRef.current = false;
    inlineNoteSavingRef.current = false;
    setInlineNoteSaving(false);
    setEditingNoteState({
      rowKey: row.selectionKey,
      value: row.note?.trim() ?? '',
    });
  }, []);

  const cancelInlineNoteEdit = useCallback(() => {
    inlineNoteCancelledRef.current = true;
    setEditingNoteState(null);
    setInlineNoteSaving(false);
  }, []);

  const handleInlineNoteBlur = useCallback(
    async (row: AccountRow, rawValue: string) => {
      if (inlineNoteCancelledRef.current) {
        inlineNoteCancelledRef.current = false;
        return;
      }
      if (inlineNoteSavingRef.current) {
        return;
      }

      const trimmed = rawValue.trim();
      const currentNote = row.note?.trim() ?? '';

      if (trimmed === currentNote) {
        setEditingNoteState(null);
        return;
      }

      inlineNoteSavingRef.current = true;
      setInlineNoteSaving(true);
      try {
        const result = await patchNoteRows([row], trimmed);
        if (result && result.failed > 0) {
          showNotification(
            t('accounts.note_update_failed', { defaultValue: '更新备注失败' }),
            'error'
          );
        }
      } catch (error) {
        showNotification(
          error instanceof Error
            ? error.message
            : t('accounts.note_update_failed', { defaultValue: '更新备注失败' }),
          'error'
        );
      } finally {
        inlineNoteSavingRef.current = false;
        setInlineNoteSaving(false);
        setEditingNoteState(null);
      }
    },
    [patchNoteRows, showNotification, t]
  );

  const handleBatchPrioritySave = useCallback(async () => {
    const priority = parsePriorityValue(batchPriorityValue);
    if (priority === null) {
      showNotification(t('accounts.priority_invalid'), 'error');
      return;
    }
    await patchPriorityRows(selectedRows, priority);
    setBatchPriorityOpen(false);
    setBatchPriorityValue('');
    setIsSelectionMode(false);
  }, [batchPriorityValue, patchPriorityRows, selectedRows, showNotification, t]);

  const patchWebsocketsRows = useCallback(
    async (targets: AccountRow[], websockets: boolean) => {
      const patchTargets = targets
        .filter((row) => !row.runtimeOnly && row.provider === CODEX_CONFIG.type)
        .map((row) => getAuthFilePatchTarget(row.raw));
      if (patchTargets.length === 0) {
        showNotification(t('accounts.no_codex_accounts_selected'), 'info');
        return;
      }
      await batchPatchFields(patchTargets, { websockets });
    },
    [batchPatchFields, showNotification, t]
  );

  const copyTextWithNotification = useCallback(
    async (text: string) => {
      const copied = await copyToClipboard(text);
      showNotification(
        copied
          ? t('notification.link_copied', { defaultValue: 'Copied to clipboard' })
          : t('notification.copy_failed', { defaultValue: 'Copy failed' }),
        copied ? 'success' : 'error'
      );
    },
    [showNotification, t]
  );

  const handleCopyIdentityText = useCallback(
    async (event: ReactMouseEvent<HTMLButtonElement>, text: string, feedbackKey: string) => {
      event.stopPropagation();
      const value = text.trim();
      if (!value) return;

      const copied = await copyToClipboard(value);
      if (!copied) {
        showNotification(t('notification.copy_failed', { defaultValue: 'Copy failed' }), 'error');
        return;
      }

      setCopiedIdentityKey(feedbackKey);
      if (identityCopyTimerRef.current !== null) {
        clearTimeout(identityCopyTimerRef.current);
      }
      identityCopyTimerRef.current = setTimeout(() => {
        setCopiedIdentityKey((current) => (current === feedbackKey ? null : current));
        identityCopyTimerRef.current = null;
      }, 1800);
    },
    [showNotification, t]
  );

  const handleTogglePinnedRow = useCallback(
    (event: ReactMouseEvent<HTMLButtonElement>, row: AccountRow) => {
      event.stopPropagation();
      const pinning = !pinnedKeys.includes(row.selectionKey);
      togglePinnedAccount(row.selectionKey);
      if (pinning && currentPage > 1) {
        showNotification(t('accounts.pin_moved_to_top'), 'success');
      }
    },
    [currentPage, pinnedKeys, showNotification, t, togglePinnedAccount]
  );

  const renderPinButton = (row: AccountRow) => {
    // Selection mode owns the card corner and card clicks; pins return when it ends.
    if (isSelectionMode) return null;
    const pinned = pinnedKeys.includes(row.selectionKey);
    const label = t(pinned ? 'accounts.unpin_account' : 'accounts.pin_account', {
      name: row.accountLabel,
    });
    return (
      <button
        type="button"
        className={`${styles.accountPinButton} ${pinned ? styles.accountPinButtonActive : ''}`}
        aria-pressed={pinned}
        aria-label={label}
        title={label}
        onClick={(event) => handleTogglePinnedRow(event, row)}
      >
        <IconPin size={13} fill={pinned ? 'currentColor' : 'none'} />
      </button>
    );
  };

  const openOauthExcludedEditor = useCallback(
    (provider?: string) => {
      const providerValue = (provider || (providerFilter !== 'all' ? providerFilter : '')).trim();
      setOauthExcludedEditorProvider(providerValue);
    },
    [providerFilter]
  );
  const openOauthModelAliasEditor = useCallback(
    (provider?: string) => {
      const providerValue = (provider || (providerFilter !== 'all' ? providerFilter : '')).trim();
      setOauthModelAliasEditorProvider(providerValue);
    },
    [providerFilter]
  );

  const reloadOauthRules = useCallback(async () => {
    await Promise.all([loadOauthExcluded(), loadOauthModelAlias()]);
  }, [loadOauthExcluded, loadOauthModelAlias]);

  const handlePluginRefreshAccount = useCallback(
    async (selectionKey: string) => {
      if (selectedRowKeyRef.current !== selectionKey) return;
      const targetRow =
        rowsRef.current.find((item) => item.selectionKey === selectionKey) ?? selectedRowRef.current;
      if (!targetRow || targetRow.selectionKey !== selectionKey) return;
      if (isCredentialQuotaSupported(targetRow)) {
        await Promise.all([loadFiles({ silent: true }), refreshAccountQuota(targetRow, 'detail')]);
      } else {
        await loadFiles({ silent: true });
      }
    },
    [loadFiles, refreshAccountQuota]
  );

  const handlePluginOpenNativeTab = useCallback(
    (nextTab: DetailTab, sourcePluginId?: string) => {
      const currentSelected = selectedRowRef.current;
      if (!currentSelected) return;
      void openAccountDetail(currentSelected, nextTab, undefined, {
        expectedSourcePluginId: sourcePluginId,
      });
    },
    [openAccountDetail]
  );

  const handlePluginStartReauth = useCallback(
    async (
      targetRow: AccountRow,
      sourcePluginId: string,
      sourcePluginInstanceKey?: string
    ) => {
      if (selectedRowKeyRef.current !== targetRow.selectionKey) return;
      if (targetRow.runtimeOnly) {
        showNotification(
          t('accounts.runtime_only_reauth_unavailable', {
            defaultValue: '运行时凭证暂不支持重新认证',
          }),
          'warning'
        );
        return;
      }
      const liveCatalogState = usePluginCatalogStore.getState();
      const livePluginCatalog: PluginCatalogSelectorState = {
        pluginsEnabled: liveCatalogState.pluginsEnabled,
        plugins: liveCatalogState.plugins,
        manifestsByPluginId: liveCatalogState.manifestsByPluginId,
      };
      const owningPluginTab = resolveAccountDetailPluginTabs(
        livePluginCatalog,
        {
          provider: targetRow.provider,
          quotaProvider: targetRow.quotaProvider,
          quotaPluginId: targetRow.quotaPluginId,
        },
        activeLocaleRef.current,
        apiBaseRef.current
      ).find(
        (item) =>
          item.pluginId === sourcePluginId &&
          (!sourcePluginInstanceKey ||
            getPluginInstanceKey(item.plugin) === sourcePluginInstanceKey)
      );
      if (!owningPluginTab) return;
      await handleReauthAccount(targetRow.raw, {
        sourcePluginId,
        sourcePluginInstanceKey:
          sourcePluginInstanceKey ?? getPluginInstanceKey(owningPluginTab.plugin),
        expectedSelectionKey: targetRow.selectionKey,
      });
    },
    [handleReauthAccount, showNotification, t]
  );

  const handlePluginNotify = useCallback(
    (tone: 'info' | 'success' | 'warning' | 'error', message: string) => {
      showNotification(message, tone);
    },
    [showNotification]
  );

  const selectedAccountSortOption = getAccountSortFieldOption(accountSort.key);
  const selectedAccountSortLabel = t(selectedAccountSortOption.labelKey);
  const selectedStatusFilterLabel =
    statusFilter === 'all'
      ? t('accounts.status_all')
      : isAccountCodexStatusFilter(statusFilter)
        ? t(`auth_files.codex_status_filter_${statusFilter}`)
        : statusFilter === 'unconfirmed'
          ? t('accounts.metric_unconfirmed')
          : t(`accounts.status_${statusFilter}`);
  const selectedPlanFilterLabel =
    planFilterValues.length === 0
      ? t('accounts.plan_all')
      : planFilterValues.map((value) => getPlanOptionLabel(rows, value, t)).join(', ');
  const selectedQuotaFilterLabel =
    quotaBandFilter === 'all' ? t('accounts.quota_all') : t(`accounts.quota_${quotaBandFilter}`);
  const selectedOperationalFilterLabel = t(`accounts.operational_${effectiveOperationalFilter}`);
  const activeMobileFilterCount = [
    statusFilter !== 'all',
    effectiveOperationalFilter !== 'all',
    planFilterValues.length > 0,
    quotaBandFilter !== 'all',
    accountSort.key !== 'default',
  ].filter(Boolean).length;
  const mobileFilterSummary =
    activeMobileFilterCount === 0
      ? t('accounts.mobile_filters_default')
      : [
          statusFilter !== 'all' ? selectedStatusFilterLabel : null,
          effectiveOperationalFilter !== 'all' ? selectedOperationalFilterLabel : null,
          planFilterValues.length > 0 ? selectedPlanFilterLabel : null,
          quotaBandFilter !== 'all' ? selectedQuotaFilterLabel : null,
          accountSort.key !== 'default' ? selectedAccountSortLabel : null,
        ]
          .filter(Boolean)
          .join(' · ');

  const closeMobileFilters = () => {
    setIsMobileFiltersOpen(false);
  };

  const resetAccountFilters = () => {
    setStatusFilter('all');
    setOperationalFilter('all');
    setPlanFilter([]);
    setQuotaBandFilter('all');
    setAccountSort({ key: 'default', direction: 'desc' });
    setPage(1);
  };

  const clearAllAccountFilters = () => {
    setProviderFilter('all');
    setSearch('');
    resetAccountFilters();
  };

  const commitAccountSortField = (value: AccountSortFieldValue) => {
    setAccountSort((prev) => {
      if (value === 'default') {
        return { key: 'default', direction: 'desc' };
      }
      return {
        key: value,
        direction: prev.key === value ? prev.direction : ACCOUNT_SORT_DEFAULT_DIRECTIONS[value],
      };
    });
    setPage(1);
  };

  const handleAccountSortDirectionToggle = () => {
    setAccountSort((prev) => {
      if (prev.key === 'default') return prev;
      return {
        key: prev.key,
        direction: prev.direction === 'asc' ? 'desc' : 'asc',
      };
    });
    setPage(1);
  };

  const renderViewTabs = () => {
    const tabs: Array<SegmentedTabItem<AccountsView> & { badge?: number }> = [
      { id: 'accounts', label: t('accounts.tab_accounts') },
      {
        id: 'health',
        label: t('accounts.tab_health'),
        badge: metrics.needsInspectionAction,
      },
      { id: 'oauth', label: t('accounts.tab_oauth') },
    ];
    return (
      <SegmentedTabs
        items={tabs.map((tab) => ({
          id: tab.id,
          label: (
            <span className={styles.tabLabel}>
              <span>{tab.label}</span>
              {tab.badge ? <small className={styles.tabBadge}>{tab.badge}</small> : null}
            </span>
          ),
        }))}
        activeTab={activeView}
        onChange={changeActiveView}
        ariaLabel={t('accounts.tabs_label')}
        idBase="accounts-tab"
        className={styles.tabs}
      />
    );
  };

  const accountSortOptions = useMemo(
    () =>
      ACCOUNT_SORT_FIELD_OPTIONS.map((option) => ({
        value: option.value,
        label: t(option.labelKey),
      })),
    [t]
  );

  const renderAccountSortControls = (mobile = false) => {
    const directionLabel =
      accountSort.direction === 'asc'
        ? t('accounts.sort_ascending')
        : t('accounts.sort_descending');

    return (
      <SortControl<AccountSortFieldValue>
        options={accountSortOptions}
        value={accountSort.key}
        direction={accountSort.direction}
        onChangeValue={commitAccountSortField}
        onToggleDirection={handleAccountSortDirectionToggle}
        ariaLabel={`${t('accounts.sort_label')}: ${selectedAccountSortLabel}`}
        directionLabel={directionLabel}
        directionDisabled={accountSort.key === 'default'}
        fullWidth={mobile}
        dropdownDirection={mobile ? 'up' : 'down'}
      />
    );
  };

  const renderAccountFilterFields = () => (
    <>
      <div className={styles.filterField}>
        <Select
          value={statusFilter}
          options={[
            { value: 'all', label: t('accounts.status_all') },
            { value: 'available', label: t('accounts.status_available') },
            { value: 'enabled', label: t('accounts.status_enabled') },
            { value: 'unconfirmed', label: t('accounts.metric_unconfirmed') },
            { value: 'low', label: t('accounts.status_low') },
            { value: 'exhausted', label: t('accounts.status_exhausted') },
            { value: 'disabled', label: t('accounts.status_disabled') },
            { value: 'problem', label: t('accounts.status_problem') },
            { value: 'inspection', label: t('accounts.status_inspection') },
            ...ACCOUNT_CODEX_STATUS_FILTERS.map((value) => ({
              value,
              label: t(`auth_files.codex_status_filter_${value}`),
            })),
          ]}
          onChange={(value) => setStatusFilter(value as AccountStatusFilter)}
          ariaLabel={t('accounts.status_filter')}
          triggerClassName={styles.toolbarSelectTrigger}
        />
      </div>
      <div className={styles.filterField}>
        <Select
          value={effectiveOperationalFilter}
          options={[
            { value: 'all', label: t('accounts.operational_all') },
            { value: 'reauth', label: t('accounts.operational_reauth') },
            ...(managerStorageAvailable
              ? [
                  { value: 'cooldown', label: t('accounts.operational_cooldown') },
                  { value: 'automation', label: t('accounts.operational_automation') },
                ]
              : []),
            { value: 'recovered', label: t('accounts.operational_recovered') },
          ]}
          onChange={(value) => setOperationalFilter(value as AccountOperationalFilter)}
          ariaLabel={t('accounts.operational_filter')}
          triggerClassName={styles.toolbarSelectTrigger}
        />
      </div>
      <div className={styles.filterField}>
        <MultiSelect
          values={planFilterValues}
          options={effectivePlanOptions}
          onChange={setPlanFilter}
          allLabel={t('accounts.plan_all')}
          clearLabel={t('accounts.plan_filter_clear')}
          ariaLabel={t('accounts.plan_filter')}
          triggerClassName={styles.toolbarSelectTrigger}
        />
      </div>
      <div className={styles.filterField}>
        <Select
          value={quotaBandFilter}
          options={[
            { value: 'all', label: t('accounts.quota_all') },
            { value: 'ge50', label: t('accounts.quota_ge50') },
            { value: 'between20and50', label: t('accounts.quota_between20and50') },
            { value: 'lt20', label: t('accounts.quota_lt20') },
            { value: 'spent', label: t('accounts.quota_spent') },
          ]}
          onChange={(value) => setQuotaBandFilter(value as AccountQuotaBand)}
          ariaLabel={t('accounts.quota_filter')}
          triggerClassName={styles.toolbarSelectTrigger}
        />
      </div>
    </>
  );

  const renderSelectionControls = () => (
    <div className={styles.selectionControls}>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => selectAllVisible(pageAuthFiles)}
        disabled={selectablePageRows.length === 0}
      >
        {t('auth_files.batch_select_page')}
      </Button>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => selectAllVisible(filteredAuthFiles)}
        disabled={selectableFilteredRows.length === 0}
      >
        {t('auth_files.batch_select_filtered')}
      </Button>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => invertVisibleSelection(pageAuthFiles)}
        disabled={selectablePageRows.length === 0}
      >
        {t('auth_files.batch_invert_page')}
      </Button>
      <Button
        variant="secondary"
        size="sm"
        onClick={cancelSelectionMode}
        disabled={!isSelectionMode && selectionCount === 0}
      >
        <IconX size={15} />
        {t('auth_files.batch_deselect')}
      </Button>
    </div>
  );


  const renderToolbar = () => (
    <>
      <AccountProviderTabs
        rows={rows}
        value={providerFilter}
        onChange={setProviderFilter}
        resolvedTheme={resolvedTheme}
        pluginCatalog={pluginCatalog}
        apiBase={apiBase}
      />
      <section className={styles.toolbar}>
        <div className={styles.searchField}>
          <Input
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder={t('accounts.search_placeholder')}
            rightElement={<IconSearch size={16} />}
            aria-label={t('accounts.search_label')}
            className={styles.toolbarSearchInput}
          />
        </div>
        <div className={styles.mobileToolbarActions}>
          <Button
            variant="secondary"
            size="sm"
            className={styles.mobileFilterButton}
            onClick={() => {
              setIsMobileFiltersOpen(true);
            }}
            aria-label={t('accounts.mobile_filters_button')}
          >
            <IconSlidersHorizontal size={15} />
            {t('accounts.mobile_filters_button')}
            {activeMobileFilterCount > 0 ? (
              <span className={styles.mobileFilterCount}>{activeMobileFilterCount}</span>
            ) : null}
          </Button>
          <span className={styles.mobileFilterSummary} title={mobileFilterSummary}>
            {mobileFilterSummary}
          </span>
        </div>
        {renderAccountFilterFields()}
        <div className={styles.toolbarRightActions}>
          {renderAccountSortControls()}
        </div>
      </section>
    </>
  );

  const renderAccountDisplayToggle = () => (
    <Button
      variant="secondary"
      size="sm"
      className={[
        styles.accountDisplayButton,
        accountDisplayMode === 'full' ? styles.accountDisplayButtonActive : '',
      ]
        .filter(Boolean)
        .join(' ')}
      onClick={() => setAccountDisplayMode((mode) => (mode === 'masked' ? 'full' : 'masked'))}
      title={accountDisplayHint}
      aria-label={accountDisplayHint}
    >
      <AccountDisplayIcon size={15} />
      {t(
        accountDisplayMode === 'masked'
          ? 'accounts.account_display_masked'
          : 'accounts.account_display_full'
      )}
    </Button>
  );

  const renderMobileFilterPanel = () => {
    if (!isRouteActive || !isMobileFiltersOpen || typeof document === 'undefined') return null;

    return createPortal(
      <div className={styles.mobileFilterLayer}>
        <button
          type="button"
          className={styles.mobileFilterBackdrop}
          aria-label={t('common.close')}
          onClick={closeMobileFilters}
        />
        <section
          className={styles.mobileFilterPanel}
          role="dialog"
          aria-modal="true"
          aria-labelledby="accounts-mobile-filter-title"
        >
          <header className={styles.mobileFilterHeader}>
            <div>
              <h2 id="accounts-mobile-filter-title">{t('accounts.mobile_filters_title')}</h2>
              <span>{mobileFilterSummary}</span>
            </div>
            <Button
              variant="ghost"
              size="sm"
              iconOnly
              onClick={closeMobileFilters}
              aria-label={t('common.close')}
            >
              <IconX size={17} />
            </Button>
          </header>
          <div className={styles.mobileFilterBody}>
            <div className={styles.mobileFilterDisplayMode}>
              {renderAccountDisplayToggle()}
            </div>
            {renderAccountFilterFields()}
            <div className={styles.mobileSortField}>{renderAccountSortControls(true)}</div>
          </div>
          <footer className={styles.mobileFilterFooter}>
            <Button variant="secondary" size="sm" onClick={resetAccountFilters}>
              {t('common.reset')}
            </Button>
            <Button variant="primary" size="sm" onClick={closeMobileFilters}>
              {t('common.confirm')}
            </Button>
          </footer>
        </section>
      </div>,
      document.body
    );
  };


  const renderFloatingBatchActions = () => {
    if (selectionCount === 0) return null;
    const selectedProviderSummary = Array.from(
      selectedRows.reduce((summary, row) => {
        summary.set(row.provider, (summary.get(row.provider) ?? 0) + 1);
        return summary;
      }, new Map<string, number>())
    )
      .sort((left, right) => right[1] - left[1])
      .map(([provider, count]) => `${getProviderLabel(provider, t, { pluginBrand: resolveProviderBrand(provider) })} × ${count}`)
      .join(', ');
    const deletePreviewNames = selectedFileNames.slice(0, 6);
    const moreItems: DropdownMenuItem[] = [
      {
        key: 'download',
        label: t('auth_files.batch_download'),
        icon: <IconDownload size={15} />,
        onClick: () => void batchDownload(selectedFileNames),
        disabled: disableControls || selectedFileNames.length === 0,
      },
      {
        key: 'websockets-enable',
        label: t('auth_files.batch_websockets_enable'),
        icon: <IconSettings size={15} />,
        onClick: () => void patchWebsocketsRows(selectedRows, true),
        disabled: disableControls || selectedCodexRows.length === 0 || batchFieldsUpdating,
      },
      {
        key: 'websockets-disable',
        label: t('auth_files.batch_websockets_disable'),
        icon: <IconSettings size={15} />,
        onClick: () => void patchWebsocketsRows(selectedRows, false),
        disabled: disableControls || selectedCodexRows.length === 0 || batchFieldsUpdating,
      },
      { key: 'batch-more-divider', type: 'divider' },
      {
        key: 'restore-default',
        label: t('accounts.restore_default_priority'),
        icon: <IconRefreshCw size={15} />,
        onClick: () => {
          void patchPriorityRows(selectedRows, 0).then(() => setIsSelectionMode(false));
        },
        disabled: disableControls || batchFieldsUpdating,
      },
      { key: 'danger-divider', type: 'divider' },
      {
        key: 'delete',
        label: t('common.delete'),
        icon: <IconTrash2 size={15} />,
        onClick: () => {
          if (selectedHasPartialSharedAuthFile) return;
          batchDelete(selectedTargetFiles, {
            title: t('auth_files.batch_delete_title'),
            confirmText: t('common.delete'),
            message: (
              <AccountsBatchDeletePreview
                summary={t('accounts.batch_delete_preview_summary', {
                  rows: selectionCount,
                  files: selectedFileNames.length,
                })}
                warning={t('accounts.batch_delete_preview_file_scope')}
                providers={
                  selectedProviderSummary
                    ? t('accounts.batch_delete_preview_providers', {
                        providers: selectedProviderSummary,
                      })
                    : undefined
                }
                fileNames={deletePreviewNames.map(getDisplayFileName)}
                moreLabel={
                  selectedFileNames.length > deletePreviewNames.length
                    ? t('accounts.batch_delete_preview_more', {
                        count: selectedFileNames.length - deletePreviewNames.length,
                      })
                    : undefined
                }
              />
            ),
          });
        },
        disabled:
          disableControls || selectedFileNames.length === 0 || selectedHasPartialSharedAuthFile,
        tone: 'danger',
      },
    ];

    return (
      <FloatingActionDock
        open={selectionCount > 0}
        variant="bar"
        ariaLabel={t('accounts.selected_count', { count: selectionCount })}
        leading={
          <span className={styles.floatingBatchCount}>
            {t('accounts.selected_count', { count: selectionCount })}
          </span>
        }
      >
        <Button
          variant="secondary"
          size="sm"
          onClick={() => refreshQuotaRows(selectedRows)}
          disabled={disableControls || quotaRefreshing || selectedRows.length === 0}
          loading={quotaRefreshing}
          title={t('accounts.refresh_quota')}
        >
          {!quotaRefreshing ? <IconRefreshCw size={15} /> : null}
          {t('accounts.refresh_quota')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          onClick={() => handleBatchStatus(true)}
          disabled={disableControls || statusUpdating}
          title={t('accounts.enable')}
        >
          <IconCheck size={15} />
          {t('accounts.enable')}
        </Button>
        <Button
          variant="danger"
          size="sm"
          onClick={() => handleBatchStatus(false)}
          disabled={disableControls || statusUpdating}
          title={t('accounts.disable')}
        >
          <IconX size={15} />
          {t('accounts.disable')}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          disabled={disableControls || selectedRows.length === 0 || batchFieldsUpdating}
          onClick={() => {
            setBatchPriorityValue('');
            setBatchPriorityOpen(true);
          }}
          title={t('accounts.set_priority')}
        >
          {t('accounts.set_priority')}
        </Button>
        <DropdownMenu
          items={moreItems}
          ariaLabel={t('accounts.batch_more')}
          triggerLabel={t('accounts.batch_more')}
          triggerIcon={<IconMoreVertical size={16} />}
          triggerClassName={styles.floatingBatchMore}
        />
      </FloatingActionDock>
    );
  };

  const renderClaudeQuotaReset = (
    row: AccountRow,
    resetCount: number | null,
    hasPendingRecovery: boolean
  ) => {
    if (row.provider !== CLAUDE_CONFIG.type) return null;
    const claudeCooldownTarget = getClaudeCooldownTarget(
      row.raw,
      Array.from(quotaCooldowns.values())
    );
    const allowResetOnOwnedCooldown = Boolean(
      claudeCooldownTarget &&
        (quotaCooldownsByRowKey
          .get(row.selectionKey)
          ?.some(
            (item) =>
              item.owner === CLAUDE_COOLDOWN_OWNER && !item.earlyRecoveryBlocked
          ) ??
          false)
    );
    const allowNewReset = !row.disabled || allowResetOnOwnedCooldown;
    return (
      <ClaudeQuotaReset
        key={`${connectionFingerprint}:${row.selectionKey}`}
        file={row.raw}
        displayName={getDisplayAccount(row)}
        connectionKey={connectionFingerprint}
        requestScope={authFilesRequestScope}
        actionClassName={styles.quotaResetAction}
        // A stored recovery stays actionable on a disabled or exhausted credential so that its
        // verification or gateway sync can finish. New resets are also allowed when disabled only
        // due to a verified, non-pre-disabled CPAMP-owned Claude cooldown.
        allowNewReset={allowNewReset}
        disabled={
          disableControls ||
          configurationSaving ||
          row.runtimeOnly ||
          (!hasPendingRecovery && (!allowNewReset || resetCount === null || resetCount <= 0))
        }
        onQuotaChanged={async (context) => {
          const resetCompleted =
            context?.result === 'reset' || context?.result === 'already_used';
          // Reload credentials and cooldowns too, so the list and detail show synced state.
          // Only attempt conditional early recovery after a completed reset + healthy refresh.
          const [quota, files, cooldowns] = await Promise.allSettled([
            refreshQuotaForRow(row, 'detail', {
              reconcileClaudeCooldown: resetCompleted,
            }),
            loadFiles({ silent: true, throwOnError: true }),
            managerStorageAvailable
              ? loadQuotaCooldowns({ throwOnError: true })
              : Promise.resolve(),
          ]);
          const quotaValue = quota.status === 'fulfilled' ? quota.value : null;
          const quotaRefreshed = quotaValue?.status === 'success';
          if (quotaRefreshed) {
            if (quotaValue.cooldownSyncFailed === true) {
              showNotification(
                t('claude_quota.quota_refreshed_still_paused', {
                  name: getDisplayAccount(row),
                }),
                'warning'
              );
            }
            setListWindowUsageRefreshRevision((current) => current + 1);
            if (selectedRowKeyRef.current === row.selectionKey) {
              setAccountQuotaRefreshRevision((current) => current + 1);
            }
          }
          if (!quotaRefreshed || files.status !== 'fulfilled' || cooldowns.status !== 'fulfilled') {
            throw new Error('refresh_failed');
          }
        }}
      />
    );
  };

  const renderRowActions = (
    row: AccountRow,
    needsReauth = false,
    hideSideActions = false,
    isGridCard = false
  ) => {
    const reauthButton = needsReauth ? (
      <Button
        variant="secondary"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonRefresh}`}
        onClick={() => void handleReauthAccount(row.raw)}
        disabled={disableControls || row.runtimeOnly}
        title={t('accounts.recommend_action_reauth')}
        aria-label={t('accounts.recommend_action_reauth')}
      >
        <IconShield size={15} />
      </Button>
    ) : null;

    const refreshButton = isCredentialQuotaSupported(row) ? (
      <Button
        variant="secondary"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonRefresh}`}
        onClick={() => void refreshAccountQuota(row)}
        disabled={
          disableControls || quotaRefreshing || isManualQuotaRefreshing(row) || row.runtimeOnly
        }
        loading={isManualQuotaRefreshing(row)}
        title={t('accounts.refresh_quota')}
        aria-label={t('accounts.refresh_quota')}
      >
        {!isManualQuotaRefreshing(row) ? <IconRefreshCw size={15} /> : null}
      </Button>
    ) : null;

    const settingsButton = (
      <Button
        variant="secondary"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonSettings}`}
        onClick={() => void openAccountDetail(row, 'config')}
        disabled={row.runtimeOnly}
        title={t('accounts.detail_tab_config')}
        aria-label={t('accounts.detail_tab_config')}
      >
        <IconSettings size={15} />
      </Button>
    );

    const modelsButton = (
      <Button
        variant="secondary"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonModels}`}
        onClick={() => void openAccountDetail(row, 'models')}
        disabled={row.runtimeOnly && row.provider !== 'aistudio'}
        title={t('auth_files.models_button')}
        aria-label={t('auth_files.models_button')}
      >
        <IconModelCluster size={15} />
      </Button>
    );

    const downloadButton = (
      <Button
        variant="secondary"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonDownload}`}
        onClick={() => void handleDownload(row.fileName)}
        disabled={row.runtimeOnly}
        title={t('auth_files.download_button')}
        aria-label={t('auth_files.download_button')}
      >
        <IconDownload size={15} />
      </Button>
    );

    const deleteButton = (
      <Button
        variant="danger"
        size="sm"
        iconOnly
        className={`${styles.accountIconButton} ${styles.accountIconButtonDelete}`}
        onClick={() => void handleAccountDelete(row.raw)}
        disabled={disableControls || row.runtimeOnly || deleting === row.fileName}
        title={t('auth_files.delete_button')}
        aria-label={t('auth_files.delete_button')}
      >
        {deleting === row.fileName ? <LoadingSpinner size={14} /> : <IconTrash2 size={15} />}
      </Button>
    );

    const detailButton = (
      <Button
        variant="ghost"
        size="xs"
        className={styles.rowDetailButton}
        onClick={() => void openAccountDetail(row)}
        title={t('accounts.open_detail', { name: row.fileName })}
        aria-label={t('accounts.open_detail', { name: row.fileName })}
      >
        {t('accounts.open_detail_short')}
      </Button>
    );

    if (isGridCard) {
      return (
        <div className={styles.accountGridCardActions} onClick={(event) => event.stopPropagation()}>
          <div className={styles.accountGridCardSecondaryActions}>
            {reauthButton}
            {deleteButton}
            {downloadButton}
          </div>
          <div className={styles.accountGridCardPrimaryActions}>
            {refreshButton}
            {modelsButton}
            {settingsButton}
            {detailButton}
          </div>
        </div>
      );
    }

    return (
      <div className={styles.rowActions} onClick={(event) => event.stopPropagation()}>
        <div className={styles.accountQuickActionsGrid}>
          {reauthButton}
          {refreshButton}
          {settingsButton}
          {modelsButton}
          {downloadButton}
          {deleteButton}
        </div>
        {!hideSideActions ? (
          <>
            <span className={styles.accountActionsDivider} aria-hidden="true" />
            <div className={styles.accountSideActions}>
              <div className={styles.accountStatusSwitch}>
                <ToggleSwitch
                  size="sm"
                  checked={!row.disabled}
                  onChange={(enabled) => void handleBatchStatus(enabled, [row])}
                  disabled={disableControls || statusUpdating || row.runtimeOnly}
                  ariaLabel={t('auth_files.status_toggle_label')}
                />
              </div>
              {detailButton}
            </div>
          </>
        ) : null}
      </div>
    );
  };


  const renderAccountEmptyState = () => {
    if (rows.length === 0) {
      return (
        <EmptyState
          variant="inline"
          title={t('accounts.empty_no_credentials_title')}
          description={t('accounts.empty_no_credentials_desc')}
          action={
            <>
              <Button
                variant="primary"
                size="sm"
                onClick={handleUploadClick}
                disabled={disableControls || uploading}
                loading={uploading}
              >
                {!uploading ? <IconPlus size={15} /> : null}
                {t('auth_files.upload_button')}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setAuthJsonPasteOpen(true)}
                disabled={disableControls || authJsonPasteSaving}
                loading={authJsonPasteSaving}
              >
                {!authJsonPasteSaving ? <IconFileText size={15} /> : null}
                {t('auth_files.paste_button')}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setActiveView('oauth')}
                disabled={disableControls}
              >
                {t('accounts.view_oauth')}
              </Button>
            </>
          }
        />
      );
    }

    const hasActiveFilters =
      providerFilter !== 'all' ||
      statusFilter !== 'all' ||
      effectiveOperationalFilter !== 'all' ||
      planFilterValues.length > 0 ||
      quotaBandFilter !== 'all' ||
      search.trim().length > 0;

    return (
      <EmptyState
        variant="inline"
        title={t('accounts.empty_title')}
        description={t('accounts.empty_desc')}
        action={
          <>
            {hasActiveFilters ? (
              <Button
                variant="secondary"
                size="sm"
                onClick={clearAllAccountFilters}
              >
                {t('accounts.clear_filters')}
              </Button>
            ) : null}
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void refreshAccountsWorkspace()}
            >
              <IconRefreshCw size={15} />
              {t('common.refresh')}
            </Button>
          </>
        }
      />
    );
  };

  const renderSingleQuotaWindowCard = (
    row: AccountRow,
    window: AccountQuotaDisplayWindow,
    windowIndex: number,
    resetCreditsCount: number | null,
    hasResetCredits: boolean,
    quotaLifecycleBarOverride: AccountQuotaLifecycleBarOverride,
    extraMeta?: React.ReactNode,
    quotaDefinition?: AccountQuotaWindowDefinition
  ) => {
    const windowRemaining = window.remainingPercent;
    const resetLabel = window.resetLabel && window.resetLabel !== '-' ? window.resetLabel : '';
    const resetDisplayLabel = formatQuotaResetDisplay(window.resetAtMs, resetLabel, i18n.language);
    const relativeReset = formatQuotaResetRelative(window.resetAtMs, resetLabel, i18n.language);
    const readableLabel = getQuotaWindowReadableLabel(window, t);
    const metricAmountLabel = window.amountLabel?.trim() || '';
    const isMetricOnly = windowRemaining === null && Boolean(metricAmountLabel);

    if (isMetricOnly) {
      const metricCardTitle = [
        `${readableLabel}: ${metricAmountLabel}`,
        window.description || '',
        resetDisplayLabel && resetDisplayLabel !== '-'
          ? `${t('accounts.col_reset')}: ${resetDisplayLabel}`
          : '',
      ]
        .filter(Boolean)
        .join('. ');

      return (
        <span
          key={window.key}
          className={`${styles.quotaWindowCard} ${styles.quotaWindowCardMetric}`}
          data-account-quota-window={window.key}
          data-account-quota-metric="true"
          title={metricCardTitle}
        >
          <span className={styles.quotaWindowHeader}>
            <span className={styles.quotaWindowLabel} title={readableLabel}>
              {readableLabel}
            </span>
            <span className={styles.quotaWindowMeta}>
              <strong className={styles.quotaWindowMetricValue}>{metricAmountLabel}</strong>
              {extraMeta}
            </span>
          </span>
          {window.description ? (
            <span className={styles.quotaWindowDescription} title={window.description}>
              {window.description}
            </span>
          ) : null}
        </span>
      );
    }

    const windowWidth = Math.max(0, Math.min(100, windowRemaining ?? 0));
    const barClass = getFallbackWindowBarClass(quotaLifecycleBarOverride, windowRemaining);
    const windowUsageData = resolveAccountQuotaWindowUsageAndForecast(
      row,
      quotaDefinition
        ? {
            ...quotaDefinition.display,
            key: quotaDefinition.key,
            providerWindowId: quotaDefinition.providerWindowId,
            windowMode: quotaDefinition.windowMode,
            modelScope: quotaDefinition.modelScope,
            observedAtMs: quotaDefinition.observedAtMs,
            quotaProgressObservedAtMs: quotaDefinition.quotaProgressObservedAtMs,
            remainingPercent: quotaDefinition.remainingPercent ?? window.remainingPercent,
            usedPercent: quotaDefinition.usedPercent,
            cycleStartMs: quotaDefinition.cycleStartMs,
            cycleEndMs: quotaDefinition.cycleEndMs,
            availability: quotaDefinition.availability,
            stale: quotaDefinition.stale,
            currentCycle: quotaDefinition.currentCycle,
            previousCycle: quotaDefinition.previousCycle,
            accountingCycle: quotaDefinition.accountingCycle,
            forecastSegment: quotaDefinition.forecastSegment,
            snapshotUnavailable: quotaDefinition.snapshotUnavailable,
          }
        : window,
      matchingListWindowUsageByKey
    );
    const hasActualTokens =
      windowUsageData.hasTrustedCurrentActual &&
      windowUsageData.currentTokens !== null;
    const hasActualCost =
      windowUsageData.hasTrustedCurrentActual &&
      windowUsageData.currentCost !== null;
    const hasActualPartialCost =
      windowUsageData.hasTrustedCurrentActual &&
      !hasActualCost &&
      windowUsageData.currentUsage?.pricingPartial === true &&
      windowUsageData.currentUsage?.pricingUnavailable !== true;
    const hasActual = hasActualCost || hasActualTokens;

    const hasForecastTokens = windowUsageData.forecastTokens !== null;
    const hasForecastCost = windowUsageData.forecastCost !== null;
    const hasForecast = hasForecastCost || hasForecastTokens;

    const actualCostDisplay = hasActualCost
      ? formatCompactUsd(windowUsageData.currentCost!)
      : hasActualPartialCost
        ? `≈${formatCompactUsd(windowUsageData.currentUsage!.totalCost)}`
        : UNAVAILABLE_COST_DISPLAY;
    const actualTokensDisplay = hasActualTokens
      ? formatCompactNumber(windowUsageData.currentTokens!)
      : null;
    const actualPricingNote =
      hasActual && !hasActualCost
        ? hasActualPartialCost
          ? t('monitoring.cost_status_partial')
          : t('usage_analytics.pricing_unavailable_short')
        : '';

    const forecastCostDisplay = hasForecastCost
      ? formatCompactUsd(windowUsageData.forecastCost!)
      : UNAVAILABLE_COST_DISPLAY;
    const forecastTokensDisplay = hasForecastTokens
      ? formatCompactNumber(windowUsageData.forecastTokens!)
      : null;
    const forecastPricingNote =
      hasForecast && !hasForecastCost ? t('usage_analytics.pricing_unavailable_short') : '';

    const monitoringForecastActive =
      managerStorageAvailable && featureAvailability.requestMonitoringAvailable;
    const effectiveUsedPercent = quotaDefinition?.usedPercent ?? window.usedPercent;
    const showDegradedForecast =
      monitoringForecastActive &&
      !hasForecast &&
      (windowUsageData.forecastState === 'recalibrating' ||
        (windowUsageData.forecastState === 'insufficient_evidence' &&
          (hasActual ||
            quotaDefinition?.snapshotUnavailable === true ||
            (requiresConfirmedQuotaLifecycle(row.provider) &&
              typeof effectiveUsedPercent === 'number' &&
              effectiveUsedPercent > 0))));
    const degradedForecastDetail = !showDegradedForecast
      ? null
      : windowUsageData.forecastState === 'recalibrating'
        ? t('accounts.detail_forecast_state_recalibrating')
        : t('accounts.detail_forecast_state_insufficient_evidence');
    const percentText = windowRemaining !== null ? formatPercent(windowRemaining) : '-';
    const remainingParts = formatQuotaRemainingPercentParts(percentText, i18n.language);
    const remainingText = formatQuotaRemainingPercentDisplay(percentText, i18n.language);
    const tokensUnit = t('accounts.history_tokens', { defaultValue: 'tokens' });
    const actualTitleSummary = hasActual
      ? `${t('accounts.quota_used_short')} ${actualCostDisplay}${
          actualTokensDisplay ? ` (${actualTokensDisplay} ${tokensUnit})` : ''
        }`
      : '';
    const forecastTitleSummary = hasForecast
      ? `${t('accounts.quota_forecast_short')} ${forecastCostDisplay}${
          forecastTokensDisplay ? ` (${forecastTokensDisplay} ${tokensUnit})` : ''
        }`
      : '';
    const cardTitle = [
      `${readableLabel}: ${remainingText}${relativeReset ? ` | ${relativeReset}` : ''}`,
      window.description || '',
      actualTitleSummary,
      actualPricingNote,
      forecastTitleSummary,
      forecastPricingNote && forecastPricingNote !== actualPricingNote ? forecastPricingNote : '',
      quotaDefinition?.accountingCycle?.complete === false || windowUsageData.currentUsage?.coverageIncomplete
        ? t('accounts.detail_forecast_incomplete')
        : '',
      quotaDefinition?.accountingCycle?.refillCount
        ? t('accounts.detail_quota_refill_count', { refills: quotaDefinition.accountingCycle.refillCount })
        : '',
      hasForecast && windowUsageData.forecastObservedAtMs
        ? t('accounts.detail_forecast_observed', {
            time: formatDateTime(new Date(windowUsageData.forecastObservedAtMs), i18n.language),
          })
        : '',
      !hasForecast && degradedForecastDetail
        ? `${t('accounts.quota_forecast_short')}: ${degradedForecastDetail}`
        : '',
      resetDisplayLabel && resetDisplayLabel !== '-'
        ? `${t('accounts.col_reset')}: ${resetDisplayLabel}`
        : '',
    ]
      .filter(Boolean)
      .join('. ');

    return (
      <span
        key={window.key}
        className={styles.quotaWindowCard}
        data-account-quota-window={window.key}
        data-quota-forecast-state={windowUsageData.forecastState}
        title={cardTitle}
      >
        <span className={styles.quotaWindowHeader}>
          <span className={styles.quotaWindowLabel} title={readableLabel}>
            {readableLabel}
          </span>
          <span className={styles.quotaWindowMeta}>
            {hasResetCredits && windowIndex === 0 ? (
              <>
                <span
                  className={styles.quotaWindowResetCredits}
                  data-account-reset-credits={row.selectionKey}
                >
                  <span
                    className={styles.quotaWindowResetCreditsIcon}
                    aria-hidden="true"
                  >
                    <IconRotateCcw size={11} strokeWidth={2.4} />
                  </span>
                  <strong className={styles.quotaWindowResetCreditsCount}>
                    {resetCreditsCount}
                  </strong>
                </span>
                <span className={styles.quotaWindowSep} aria-hidden="true" />
              </>
            ) : null}
            <strong className={styles.quotaWindowPercent}>
              {remainingParts ? (
                <>
                  <span className={styles.quotaWindowPercentPrefix}>
                    {remainingParts.prefix}
                  </span>
                  <span className={styles.quotaWindowPercentValue}>
                    {remainingParts.percent}
                  </span>
                </>
              ) : (
                percentText
              )}
            </strong>
            {extraMeta}
          </span>
        </span>
        <span className={styles.quotaTrack} aria-hidden="true">
          <span
            className={`${styles.quotaBar} ${barClass}`}
            style={{ width: `${windowWidth}%` }}
          />
        </span>
        <span className={styles.quotaWindowUsageLine}>
          {hasActual ? (
            <span
              className={styles.quotaUsageGroup}
              title={[
                `${t('accounts.quota_used_short')}: ${actualCostDisplay}${
                  actualTokensDisplay ? ` (${actualTokensDisplay} ${tokensUnit})` : ''
                }`,
                actualPricingNote,
              ]
                .filter(Boolean)
                .join('. ')}
            >
              <span
                className={styles.quotaUsageIcon}
                aria-label={t('accounts.quota_used_short')}
              >
                <IconChartLine size={10} />
              </span>
              <span className={styles.quotaWindowCost}>
                {actualCostDisplay}
              </span>
              {actualTokensDisplay ? (
                <>
                  <span className={styles.quotaWindowSlash} aria-hidden="true">
                    /
                  </span>
                  <span className={styles.quotaWindowTokenCompact}>
                    {actualTokensDisplay}
                  </span>
                </>
              ) : null}
            </span>
          ) : !hasForecast && window.source === 'generic' && window.description ? (
            <span className={styles.quotaWindowDescription} title={window.description}>
              {window.description}
            </span>
          ) : (
            <span className={styles.quotaSlotEmpty} aria-hidden="true" />
          )}
          {hasForecast ? (
            <span
              className={styles.quotaForecastGroup}
              title={cardTitle}
            >
              <span
                className={styles.quotaForecastIcon}
                aria-label={t('accounts.quota_forecast_short')}
              >
                <IconTrendingUp size={10} />
              </span>
              <span className={styles.quotaWindowCostPredicted}>
                {forecastCostDisplay}
              </span>
              {forecastTokensDisplay ? (
                <>
                  <span className={styles.quotaWindowSlash} aria-hidden="true">
                    /
                  </span>
                  <span className={styles.quotaWindowTokenPredictedCompact}>
                    {forecastTokensDisplay}
                  </span>
                </>
              ) : null}
            </span>
          ) : showDegradedForecast && windowUsageData.forecastState === 'recalibrating' &&
            quotaDefinition?.forecastSegment ? (
            <span className={styles.quotaForecastLabel} title={degradedForecastDetail ?? undefined}>
              {t('accounts.quota_forecast_state_recalibrating')}
            </span>
          ) : (
            <span className={styles.quotaSlotEmpty} aria-hidden="true" />
          )}
          {relativeReset ? (
            <span
              className={styles.quotaWindowResetTime}
              title={
                resetDisplayLabel && resetDisplayLabel !== '-'
                  ? `${t('accounts.col_reset')}: ${resetDisplayLabel}`
                  : undefined
              }
            >
              {relativeReset}
            </span>
          ) : null}
        </span>
      </span>
    );
  };

  const resolveAccountRowContext = (row: AccountRow) => {
    const recommendation = recommendationBySelectionKey.get(row.selectionKey) ?? null;
    const accountHistory = verifiedAccountHistoryByRowKey.get(row.selectionKey) ?? null;
    const liveQuotaWindows =
      quotaDisplayWindowsByRowKey.get(row.selectionKey) ?? buildQuotaDisplayWindows(row);
    const effectiveDefinitions = effectiveQuotaWindowDefinitionsByRowKey.get(row.selectionKey);
    const activeEffectiveDefinitions = effectiveDefinitions?.filter(
      (definition) =>
        definition.availability !== 'pending_absent' && definition.availability !== 'inactive'
    );
    const preferredDefinitions =
      activeEffectiveDefinitions && activeEffectiveDefinitions.length > 0
        ? activeEffectiveDefinitions
        : effectiveDefinitions;
    const quotaWindows = (() => {
      if (!preferredDefinitions || preferredDefinitions.length === 0) {
        return liveQuotaWindows;
      }
      const mergedByKey = new Map<string, AccountQuotaDisplayWindow>();
      const consumedKeys = new Set<string>();
      for (const definition of preferredDefinitions) {
        const hasQuotaProgress =
          (typeof definition.usedPercent === 'number' && Number.isFinite(definition.usedPercent)) ||
          (typeof definition.remainingPercent === 'number' &&
            Number.isFinite(definition.remainingPercent));
        const mergedWindow: AccountQuotaDisplayWindow = {
          ...definition.display,
          resetAtMs: definition.cycleEndMs ?? definition.display.resetAtMs,
          observationSource:
            (hasQuotaProgress ? definition.fieldSources?.quota?.source : undefined) ??
            definition.observationSource ??
            definition.display.observationSource,
          observedAtMs: definition.observedAtMs ?? definition.display.observedAtMs,
          quotaObservedAtMs:
            (hasQuotaProgress ? definition.fieldSources?.quota?.observed_at_ms : undefined) ??
            definition.display.quotaObservedAtMs,
          quotaProgressObservedAtMs:
            definition.quotaProgressObservedAtMs ?? definition.display.quotaProgressObservedAtMs,
          stale: definition.stale,
          availability: definition.availability,
        };
        mergedByKey.set(definition.display.key, mergedWindow);
      }
      const orderedWindows: AccountQuotaDisplayWindow[] = [];
      for (const liveWindow of liveQuotaWindows) {
        const mergedWindow = mergedByKey.get(liveWindow.key);
        if (mergedWindow) {
          orderedWindows.push(mergedWindow);
          consumedKeys.add(liveWindow.key);
        }
      }
      for (const definition of preferredDefinitions) {
        if (consumedKeys.has(definition.display.key)) continue;
        const mergedWindow = mergedByKey.get(definition.display.key);
        if (mergedWindow) {
          orderedWindows.push(mergedWindow);
        }
      }
      return orderedWindows;
    })();
    const quotaLifecycleBarOverride = getAccountQuotaLifecycleBarOverride(row.quota.status);
    const mainListWindows = selectAccountQuotaMainListWindows(
      row,
      quotaWindows,
      getMainListQuotaWindowLimit(effectiveLayoutMode, row)
    );
    const cachedListDefinitions = listQuotaWindowsByRowKey.get(row.selectionKey);
    const listDefinitions =
      cachedListDefinitions && cachedListDefinitions.length > 0
        ? cachedListDefinitions
        : effectiveDefinitions && effectiveDefinitions.length > 0
          ? effectiveDefinitions
          : buildAccountQuotaWindowDefinitions(mainListWindows);
    const findQuotaDefinition = (
      targetRow: AccountRow,
      window: AccountQuotaDisplayWindow
    ): AccountQuotaWindowDefinition | undefined => {
      const targetListDefinitions = listQuotaWindowsByRowKey.get(targetRow.selectionKey);
      const definitions =
        targetRow.selectionKey === row.selectionKey
          ? listDefinitions
          : targetListDefinitions && targetListDefinitions.length > 0
            ? targetListDefinitions
            : effectiveQuotaWindowDefinitionsByRowKey.get(targetRow.selectionKey);
      const windowScopeIdentity = window.modelScope
        ? getQuotaWindowScopeIdentity(window.key, window.modelScope)
        : null;
      return (
        definitions?.find(
          (definition) => definition.key === window.key || definition.display?.key === window.key
        ) ??
        (windowScopeIdentity
          ? definitions?.find(
              (definition) =>
                getQuotaWindowScopeIdentity(definition.providerWindowId, definition.modelScope) ===
                windowScopeIdentity
            )
          : definitions?.find((definition) => definition.providerWindowId === window.key))
      );
    };
    const quotaCooldown = quotaCooldownsByRowKey.get(row.selectionKey)?.[0] ?? null;
    const codexStatus = codexStatusBySelectionKey.get(row.selectionKey) ?? null;
    const rowRequestEvidence = requestEvidenceBySelectionKey.get(row.selectionKey);
    const item = buildAccountListItem(row, {
      t,
      recommendation,
      quotaCooldown,
      codexStatus,
      quotaWindows,
      requestEvidence: rowRequestEvidence,
    });
    const displayCodexQuota =
      row.provider === CODEX_CONFIG.type ? getDisplayCodexQuota(row.raw) : undefined;
    const genericQuotaState = !isNativeQuotaProvider(row.provider)
      ? getScopedGenericQuotaState(baseQuotaStores.genericQuota ?? {}, row.raw)
      : undefined;
    const snapshotPlanType = !isNativeQuotaProvider(row.provider)
      ? extractPlanTypeFromQuotaSnapshots(
          filteredQuotaSnapshotWindowsByRowKey.get(row.selectionKey)
        )
      : null;
    const subscriptionPresentation = buildAccountSubscriptionPresentation({
      row,
      codexQuota: resolveAccountListSubscriptionQuota({
        provider: row.provider,
        displayCodexQuota,
      }),
      genericQuota: genericQuotaState,
      snapshotPlanType,
    });
    const codexQuotaState =
      row.provider === CODEX_CONFIG.type ? getActiveCodexQuota(row.raw) : undefined;
    const codexResetCreditsCount =
      codexQuotaState?.rateLimitResetCreditsAvailableCount ??
      codexQuotaState?.rateLimitResetCredits?.length ??
      null;
    const hasCodexResetCredits =
      row.provider === CODEX_CONFIG.type &&
      codexResetCreditsCount !== null &&
      codexResetCreditsCount > 0;
    const resetCreditsCount =
      row.provider === CLAUDE_CONFIG.type
        ? getClaudeResetsRemaining(
            getCredentialScopedQuotaState(baseQuotaStores.claudeQuota, row.raw)?.resetStatus
          )
        : codexResetCreditsCount;
    const hasResetCredits =
      hasCodexResetCredits || (row.provider === CLAUDE_CONFIG.type && (resetCreditsCount ?? 0) > 0);
    const providerBrand = resolveProviderBrand(row.provider);
    const providerIcon = getAuthFileIcon(row.provider, resolvedTheme) ?? (providerBrand?.logoUrl || null);
    const siwcSupported = supportsSiwcBinding(row.raw);
    const siwcStatus = siwcSupported ? getSiwcBindingStatus(row.raw) : null;
    const siwcExpiresAt = siwcSupported ? readSiwcExpiresAtForDisplay(row.raw) : undefined;
    const siwcExpiresFormatted = siwcExpiresAt
      ? (() => {
          const formatted = formatDateTime(siwcExpiresAt, i18n.language);
          return formatted === 'Invalid Date' ? siwcExpiresAt : formatted;
        })()
      : undefined;
    const siwcExpiresTitle = siwcExpiresFormatted
      ? t('siwc.expires', { date: siwcExpiresFormatted })
      : undefined;
    const quotaSuperseded = isAccountQuotaRefreshEvidenceSuperseded(
      row,
      resolveAccountRequestHealthEvidence(rowRequestEvidence)
    );
    const quotaActionLink =
      row.quota.status === 'error' && !quotaSuperseded
        ? resolveAntigravityActionLink({
            validation: row.quota.validation,
            errorText: row.quota.error,
            provider: row.provider,
          })
        : null;
    const quotaErrorSummary =
      row.quota.status === 'error' &&
      !quotaSuperseded &&
      (row.quota.validation || quotaActionLink)
        ? row.quota.error ||
          t('antigravity_quota.verify_account', { defaultValue: '请验证账号以继续。' })
        : '';
    const quotaEmptyLabel =
      quotaErrorSummary ||
      (quotaWindows.length > 0
        ? t('accounts.quota_details_only')
        : t('accounts.quota_source_none'));
    const quotaWindowTitle =
      mainListWindows
        .map((window) => {
          const label = getQuotaWindowReadableLabel(window, t);
          const valueText =
            window.remainingPercent !== null
              ? formatPercent(window.remainingPercent)
              : window.amountLabel || '-';
          return `${label}: ${valueText}`;
        })
        .join('\n') || quotaEmptyLabel;
    const healthTitle = t(
      item.health.tooltipKey,
      formatQuotaResetTooltipParams(
        item.health.tooltipParams,
        item.health.resetAtMs,
        i18n.language,
        item.health.cooldown?.recoverAtMs
      )
    );
    const accountHistoryError = accountHistoryErrorsByRowKey.get(row.selectionKey) ?? '';
    const requestEvidence = resolveAccountRequestHealthEvidence(
      requestEvidenceBySelectionKey.get(row.selectionKey)
    );
    const overviewRecentStatus = buildOverviewRecentStatus(
      row,
      null,
      requestEvidence
    );
    const recentStatusData = statusBarDataFromRecentRequests(overviewRecentStatus.recentRequests);
    const hasRecentRequests = recentStatusData.totalSuccess + recentStatusData.totalFailure > 0;

    return {
      recommendation,
      accountHistory,
      quotaWindows,
      quotaLifecycleBarOverride,
      mainListWindows,
      findQuotaDefinition,
      quotaCooldown,
      codexStatus,
      item,
      codexQuotaState,
      subscriptionPresentation,
      codexResetCreditsCount,
      hasCodexResetCredits,
      resetCreditsCount,
      hasResetCredits,
      providerIcon,
      siwcStatus,
      siwcExpiresTitle,
      quotaEmptyLabel,
      quotaWindowTitle,
      quotaActionLink,
      quotaErrorSummary,
      healthTitle,
      accountHistoryError,
      overviewRecentStatus,
      recentStatusData,
      hasRecentRequests,
    };
  };

  const renderAccountHistory = (
    row: AccountRow,
    ctx: ReturnType<typeof resolveAccountRowContext>,
    card = false
  ) => {
    const { accountHistory, accountHistoryError } = ctx;
    const matched = accountHistory?.matched === true;
    const recentRequestCount = row.usage.success + row.usage.failure;
    const title = getAccountHistoryTitle(
      t,
      accountHistory,
      accountHistoryLoading,
      accountHistoryError,
      i18n.language
    );
    const footnote = accountHistoryError
      ? recentRequestCount > 0
        ? t('accounts.history_recent_fallback')
        : t('accounts.history_unavailable')
      : accountHistoryLoading && !accountHistory
        ? t('accounts.history_loading')
        : accountHistory?.sync_status === 'pending'
          ? t('accounts.history_syncing')
          : null;
    const requests = matched
      ? accountHistory.total_requests
      : recentRequestCount > 0
        ? recentRequestCount
        : null;
    const metrics = [
      {
        key: 'requests',
        icon: <IconSend size={13} />,
        className: styles.accountHistoryMetricRequests,
        value: requests !== null ? formatCompactNumber(requests) : '-',
        exact: requests !== null ? formatHistoryNumber(requests, i18n.language) : '-',
      },
      {
        key: 'tokens',
        icon: <IconBinary size={13} />,
        className: styles.accountHistoryMetricTokens,
        value: matched ? formatCompactNumber(accountHistory.total_tokens) : '-',
        exact: matched ? formatHistoryNumber(accountHistory.total_tokens, i18n.language) : '-',
      },
      {
        key: 'cost',
        icon: <IconDollarSign size={13} />,
        className: styles.accountHistoryMetricCost,
        value: matched && accountHistory.total_cost !== null ? formatCompactUsd(accountHistory.total_cost) : '-',
        exact: matched && accountHistory.total_cost !== null ? formatUsd(accountHistory.total_cost) : '-',
      },
      {
        key: 'success',
        icon: <IconCheck size={13} />,
        className: styles.accountHistoryMetricSuccess,
        value: matched
          ? formatHistorySuccessRate(accountHistory.success_rate)
          : formatPercent(row.usage.successRate, 1),
        exact: matched
          ? formatHistorySuccessRate(accountHistory.success_rate, 2)
          : formatPercent(row.usage.successRate, 2),
      },
    ];

    return renderAccountDetailTrigger({
      isSelectionMode,
      className: card ? styles.accountGridCardHistory : styles.accountCardEvidence,
      title,
      ariaLabel: `${t('accounts.list_header_historical_usage')}: ${title}. ${t(
        'accounts.open_detail',
        { name: row.fileName }
      )}: ${t('accounts.detail_tab_quota')}`,
      kind: 'history',
      onOpen: () => void openAccountDetail(row, 'quota'),
      children: (
        <>
          {card ? (
            <span className={styles.accountGridCardHistoryTitle}>
              {t('accounts.list_header_historical_usage')}
            </span>
          ) : null}
          <span className={styles.accountHistoryGrid}>
            {metrics.map((metric) => (
              <span
                key={metric.key}
                className={`${styles.accountHistoryMetric} ${metric.className}`}
                aria-label={`${t(`accounts.history_${metric.key}`)}: ${metric.exact}`}
              >
                <span className={styles.accountHistoryIcon} aria-hidden="true">{metric.icon}</span>
                {card ? (
                  <span className={styles.accountHistoryMetricLabel}>
                    {t(`accounts.history_${metric.key}`)}
                  </span>
                ) : null}
                <strong>{metric.value}</strong>
              </span>
            ))}
          </span>
          {footnote ? <span className={styles.accountHistoryFootnote}>{footnote}</span> : null}
        </>
      ),
    });
  };

  const renderAccountCards = (rowsToRender = pageRows, paged = true) => {
    const hasSelection = selectionCount > 0;
    const refreshTargets = hasSelection ? selectedRows : pageRows;
    const showSelectionControls = isSelectionMode || hasSelection;

    return (
      <WorkspaceListPanel<AccountsLayoutMode>
        showHeader={paged && (rows.length > 0 || initialLoading)}
        headerClassName={
          !isSelectionMode && !hasSelection ? styles.accountsHeaderIdle : undefined
        }
        selectionActive={hasSelection || isSelectionMode}
        summary={t('accounts.selected_count', { count: selectionCount })}
        hint={
          isSelectionMode || hasSelection
            ? t('accounts.selection_mode_hint')
            : t('accounts.batch_hint')
        }
        headerActions={
          <>
            {!isSelectionMode && !hasSelection ? (
              <Button
                variant="secondary"
                size="sm"
                className={styles.selectionModeButton}
                onClick={() => setIsSelectionMode(true)}
                disabled={rowsToRender.length === 0}
                aria-pressed={isSelectionMode}
              >
                <IconCheck size={15} />
                {t('accounts.selection_mode_enter')}
              </Button>
            ) : null}
            {showSelectionControls ? renderSelectionControls() : null}
            <div className={styles.batchDisplayToggle}>{renderAccountDisplayToggle()}</div>
            {!hasSelection && !isSelectionMode ? (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => refreshQuotaRows(refreshTargets)}
                disabled={disableControls || quotaRefreshing || refreshTargets.length === 0}
                loading={quotaRefreshing}
                title={t('accounts.refresh_quota')}
              >
                {!quotaRefreshing ? <IconRefreshCw size={15} /> : null}
                {t('accounts.refresh_quota')}
              </Button>
            ) : null}
          </>
        }
        viewMode={{
          idBase: 'accounts-view-mode',
          value: effectiveLayoutMode,
          onChange: setLayoutMode,
          tableId: 'table',
          cardsId: 'grid',
          tableLabel: t('accounts.view_mode_table'),
          cardsLabel: t('accounts.view_mode_grid'),
          ariaLabel: t('accounts.view_mode_switcher', { defaultValue: '视图模式' }),
          hidden: viewSwitcherHidden,
        }}
        loading={initialLoading && !hasLoaded}
        loadingFallback={
          effectiveLayoutMode === 'grid' ? (
            <WorkspaceCardsSkeleton count={6} columns={3} testId="accounts-list-skeleton" />
          ) : (
            <WorkspaceTableSkeleton rows={8} columns={6} testId="accounts-list-skeleton" />
          )
        }
        empty={!initialLoading && rowsToRender.length === 0}
        emptyFallback={renderAccountEmptyState()}
        footer={
          paged && filteredRows.length > 0 ? (
            <LocalizedPaginationFooter
              currentPage={currentPage}
              totalPages={totalPages}
              totalCount={filteredRows.length}
              startItem={paginationStartItem}
              endItem={paginationEndItem}
              pageSize={pageSize}
              pageSizeOptions={PAGE_SIZE_OPTIONS.map((option) => Number(option.value))}
              compactLabels
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
            />
          ) : null
        }
      >
        {effectiveLayoutMode === 'grid' ? (
          <div className={styles.accountGridList}>
            {rowsToRender.map((row) => {
              const ctx = resolveAccountRowContext(row);
              const quotaWindowGroups = getCardQuotaWindowGroups(row, ctx.mainListWindows);
              return (
                <article
                  key={row.selectionKey}
                  data-account-card={row.selectionKey}
                  aria-selected={selectedFiles.has(row.selectionKey)}
                  className={[
                    styles.accountGridCard,
                    row.disabled ? styles.accountGridCardDisabled : '',
                    selectedRowKey === row.selectionKey ? styles.accountCardSelected : '',
                    selectedFiles.has(row.selectionKey) ? styles.accountCardBulkSelected : '',
                    isSelectionMode ? styles.accountCardSelectionMode : '',
                  ]
                    .filter(Boolean)
                    .join(' ')}
                  onClick={
                    isSelectionMode
                      ? () => handleAccountCardClick(row)
                      : () => void openAccountDetail(row, 'overview')
                  }
                >
                  <div className={styles.accountGridCardHeader}>
                    <div className={styles.accountGridCardIdentity}>
                      {isSelectionMode ? (
                        <div
                          className={styles.accountGridCardCheckbox}
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            checked={selectedFiles.has(row.selectionKey)}
                            disabled={row.runtimeOnly}
                            onChange={() => toggleSelect(row.selectionKey)}
                            aria-label={t('accounts.select_account', { name: row.accountLabel })}
                          />
                        </div>
                      ) : null}
                      <div className={styles.accountProviderLogo} aria-hidden="true">
                        {ctx.providerIcon ? (
                          <img src={ctx.providerIcon} alt="" />
                        ) : (
                          <IconKey size={20} className={styles.accountProviderFallback} />
                        )}
                      </div>
                      <div className={styles.accountIdentityText}>
                        <div className={styles.accountIdentityCopyLine}>
                          <button
                            type="button"
                            className={styles.accountIdentityCopyTarget}
                            title={row.accountLabel}
                            aria-label={`${t('common.copy')} ${row.accountLabel}`}
                            onClick={(event) =>
                              void handleCopyIdentityText(
                                event,
                                row.accountLabel,
                                `${row.selectionKey}:account`
                              )
                            }
                          >
                            <strong className={styles.accountIdentityTitle}>
                              {getDisplayAccount(row)}
                            </strong>
                          </button>
                          {renderPinButton(row)}
                          {copiedIdentityKey === `${row.selectionKey}:account` ? (
                            <span className={styles.accountIdentityCopyHint}>
                              {t('accounts.copy_feedback_copied')}
                            </span>
                          ) : null}
                        </div>
                        <div className={styles.accountIdentityCopyLine}>
                          <button
                            type="button"
                            className={styles.accountIdentityCopyTarget}
                            title={row.fileName}
                            aria-label={`${t('common.copy')} ${row.fileName}`}
                            onClick={(event) =>
                              void handleCopyIdentityText(
                                event,
                                row.fileName,
                                `${row.selectionKey}:file`
                              )
                            }
                          >
                            <span className={styles.accountCardFile}>
                              {getDisplayFileName(row.fileName)}
                            </span>
                          </button>
                          {copiedIdentityKey === `${row.selectionKey}:file` ? (
                            <span className={styles.accountIdentityCopyHint}>
                              {t('accounts.copy_feedback_copied')}
                            </span>
                          ) : null}
                        </div>
                      </div>
                    </div>

                    <div
                      className={styles.accountGridCardHeaderRight}
                      onClick={(e) => e.stopPropagation()}
                    >
                      <span
                        className={`${styles.badge} ${getHealthStatusClass(ctx.item.health.status)}`}
                        title={ctx.healthTitle}
                      >
                        {t(ctx.item.health.labelKey)}
                      </span>
                      <ToggleSwitch
                        size="sm"
                        checked={!row.disabled}
                        onChange={(enabled) => void handleBatchStatus(enabled, [row])}
                        disabled={disableControls || statusUpdating || row.runtimeOnly}
                        ariaLabel={t('auth_files.status_toggle_label')}
                      />
                    </div>
                  </div>

                  <div className={styles.accountGridCardMetaSection}>
                    <div className={styles.accountGridCardMetaRow}>
                      <div className={styles.accountGridCardMetaBadges}>
                      {(() => {
                        const remainingDays = ctx.subscriptionPresentation.remainingDays;
                        const remainingDaysClass =
                          remainingDays !== null
                            ? remainingDays <= 3
                              ? styles.accountPlanBadgeDaysDanger
                              : remainingDays <= 7
                                ? styles.accountPlanBadgeDaysWarning
                                : styles.accountPlanBadgeDaysNormal
                            : '';
                        return ctx.subscriptionPresentation.planPresentation?.shortLabel &&
                          ctx.subscriptionPresentation.planPresentation.shortLabel !== '-' ? (
                          <span
                            className={styles.accountPlanBadge}
                            title={ctx.subscriptionPresentation.planPresentation?.fullLabel}
                          >
                            {ctx.subscriptionPresentation.planPresentation.shortLabel}
                            {remainingDays !== null ? (
                              <>
                                <span className={styles.accountPlanBadgeSep} aria-hidden="true">
                                  ·{' '}
                                </span>
                                <span className={remainingDaysClass}>
                                  {t('accounts.list_plan_remaining_days', {
                                    days: remainingDays,
                                    defaultValue: `${remainingDays} 天`,
                                  })}
                                </span>
                              </>
                            ) : null}
                          </span>
                        ) : remainingDays !== null ? (
                          <span
                            className={`${styles.accountPlanBadge} ${remainingDaysClass}`}
                            title={t('accounts.list_plan_remaining_days_tooltip', {
                              days: remainingDays,
                              defaultValue: `剩余 ${remainingDays} 天`,
                            })}
                          >
                            {t('accounts.list_plan_remaining_days', {
                              days: remainingDays,
                              defaultValue: `${remainingDays} 天`,
                            })}
                          </span>
                        ) : null;
                      })()}
                      {ctx.hasResetCredits && ctx.resetCreditsCount !== null ? (
                        <span
                          role="button"
                          tabIndex={0}
                          className={styles.accountResetCreditsButton}
                          data-account-reset-credits={row.selectionKey}
                          data-detail-anchor="reset-records"
                          onClick={(e) => {
                            e.stopPropagation();
                            e.preventDefault();
                            void openAccountDetail(row, 'quota', 'reset-records');
                          }}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.stopPropagation();
                              e.preventDefault();
                              void openAccountDetail(row, 'quota', 'reset-records');
                            }
                          }}
                          aria-label={`${t('accounts.detail_quota_reset_records', {
                            defaultValue: '重置记录',
                          })}: ${ctx.resetCreditsCount}`}
                        >
                          <span
                            className={styles.accountResetCreditsIcon}
                            aria-hidden="true"
                          >
                            <IconRotateCcw size={11} strokeWidth={2.4} />
                          </span>
                          <strong className={styles.accountResetCreditsCount}>
                            {ctx.resetCreditsCount}
                          </strong>
                          <span className={styles.accountResetCreditsLabel}>
                            {t('accounts.quota_reset_credits_unit', {
                              defaultValue: '次重置',
                            })}
                          </span>
                        </span>
                      ) : null}
                      {ctx.siwcStatus ? (
                        <SiwcStatusBadge
                          status={ctx.siwcStatus}
                          showPrefix
                          title={ctx.siwcExpiresTitle}
                        />
                      ) : null}
                      {editingPriorityState?.rowKey === row.selectionKey ? (
                        <input
                          ref={inlinePriorityInputRef}
                          type="text"
                          inputMode="numeric"
                          pattern="[0-9\-]*"
                          data-account-priority-input={row.selectionKey}
                          className={styles.accountPriorityInput}
                          value={editingPriorityState.value}
                          aria-label={t('accounts.priority_edit', { defaultValue: '编辑优先级' })}
                          disabled={inlinePrioritySaving}
                          onClick={(e) => e.stopPropagation()}
                          onDoubleClick={(e) => e.stopPropagation()}
                          onChange={(e) =>
                            setEditingPriorityState((prev) =>
                              prev ? { ...prev, value: e.target.value } : null
                            )
                          }
                          onKeyDown={(e) => {
                            e.stopPropagation();
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              e.currentTarget.blur();
                            } else if (e.key === 'Escape') {
                              e.preventDefault();
                              cancelInlinePriorityEdit();
                            }
                          }}
                          onBlur={(e) => {
                            void handleInlinePriorityBlur(row, e.currentTarget.value);
                          }}
                        />
                      ) : (
                        <button
                          type="button"
                          data-account-priority-trigger={row.selectionKey}
                          className={`${styles.accountPriorityButton} ${
                            ctx.item.identity.priorityIsNegative
                              ? styles.accountPriorityMetaDanger
                              : styles.accountPriorityMeta
                          }`}
                          title={
                            row.runtimeOnly
                              ? t('accounts.col_priority')
                              : `${t('accounts.col_priority')} ${ctx.item.identity.priority} (${t('accounts.priority_edit', { defaultValue: '编辑优先级' })})`
                          }
                          aria-label={`${t('accounts.col_priority')} ${ctx.item.identity.priority}`}
                          disabled={row.runtimeOnly}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!row.runtimeOnly) {
                              startInlinePriorityEdit(row);
                            }
                          }}
                        >
                          {t('accounts.col_priority')} {ctx.item.identity.priority}
                        </button>
                      )}
                    </div>
                  </div>

                  {editingNoteState?.rowKey === row.selectionKey ? (
                    <div
                      className={styles.accountGridCardNoteEditRow}
                      onClick={(e) => e.stopPropagation()}
                    >
                      <IconFileText size={12} className={styles.accountGridCardNoteIcon} />
                      <input
                        ref={inlineNoteInputRef}
                        type="text"
                        data-account-note-input={row.selectionKey}
                        className={styles.accountGridCardNoteInput}
                        value={editingNoteState.value}
                        placeholder={t('accounts.note_placeholder_empty', { defaultValue: '备注' })}
                        aria-label={t('accounts.note_edit', { defaultValue: '编辑备注' })}
                        disabled={inlineNoteSaving}
                        onClick={(e) => e.stopPropagation()}
                        onDoubleClick={(e) => e.stopPropagation()}
                        onChange={(e) =>
                          setEditingNoteState((prev) =>
                            prev ? { ...prev, value: e.target.value } : null
                          )
                        }
                        onKeyDown={(e) => {
                          e.stopPropagation();
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            e.currentTarget.blur();
                          } else if (e.key === 'Escape') {
                            e.preventDefault();
                            cancelInlineNoteEdit();
                          }
                        }}
                        onBlur={(e) => {
                          void handleInlineNoteBlur(row, e.currentTarget.value);
                        }}
                      />
                    </div>
                  ) : row.runtimeOnly ? (
                    <div
                      className={`${styles.accountGridCardNoteRow} ${styles.accountGridCardNoteReadOnly} ${
                        !row.note?.trim() ? styles.accountGridCardNoteRowEmpty : ''
                      }`}
                      title={
                        row.note?.trim()
                          ? `${t('auth_files.note_label')}: ${row.note.trim()}`
                          : undefined
                      }
                    >
                      <IconFileText size={12} className={styles.accountGridCardNoteIcon} />
                      <span
                        className={`${styles.accountGridCardNoteText} ${
                          !row.note?.trim() ? styles.accountGridCardNotePlaceholder : ''
                        }`}
                      >
                        {row.note?.trim() || t('accounts.note_placeholder_empty', { defaultValue: '备注' })}
                      </span>
                    </div>
                  ) : (
                    <div
                      role="button"
                      tabIndex={0}
                      data-account-note-trigger={row.selectionKey}
                      className={`${styles.accountGridCardNoteRow} ${
                        !row.note?.trim() ? styles.accountGridCardNoteRowEmpty : ''
                      }`}
                      title={
                        row.note?.trim()
                          ? `${t('auth_files.note_label')}: ${row.note.trim()} (${t('accounts.note_edit', { defaultValue: '编辑备注' })})`
                          : `${t('accounts.note_edit', { defaultValue: '编辑备注' })}`
                      }
                      onClick={(e) => {
                        e.stopPropagation();
                        startInlineNoteEdit(row);
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.stopPropagation();
                          e.preventDefault();
                          startInlineNoteEdit(row);
                        }
                      }}
                    >
                      <IconFileText size={12} className={styles.accountGridCardNoteIcon} />
                      <span
                        className={`${styles.accountGridCardNoteText} ${
                          !row.note?.trim() ? styles.accountGridCardNotePlaceholder : ''
                        }`}
                      >
                        {row.note?.trim() || t('accounts.note_placeholder_empty', { defaultValue: '备注' })}
                      </span>
                    </div>
                  )}
                </div>

                  {renderAccountHistory(row, ctx, true)}

                  <div
                    className={styles.accountGridCardRecentStatus}
                    data-account-grid-recent-status={row.selectionKey}
                    title={
                      ctx.overviewRecentStatus.actionLink
                        ? undefined
                        : `${t('accounts.detail_overview_recent_status_title')} (${t('accounts.open_detail', { name: row.fileName })}: ${t('accounts.detail_overview_recent_status_title')})`
                    }
                    role={
                      !isSelectionMode && !ctx.overviewRecentStatus.actionLink
                        ? 'button'
                        : undefined
                    }
                    tabIndex={
                      !isSelectionMode && !ctx.overviewRecentStatus.actionLink ? 0 : undefined
                    }
                    onClick={
                      !isSelectionMode && !ctx.overviewRecentStatus.actionLink
                        ? (e) => {
                            e.stopPropagation();
                            void openAccountDetail(row, 'overview');
                          }
                        : undefined
                    }
                    onKeyDown={
                      !isSelectionMode && !ctx.overviewRecentStatus.actionLink
                        ? (e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              e.stopPropagation();
                              void openAccountDetail(row, 'overview');
                            }
                          }
                        : undefined
                    }
                  >
                    <div
                      className={styles.accountGridCardRegionTrigger}
                      title={
                        ctx.overviewRecentStatus.actionLink
                          ? `${t('accounts.detail_overview_recent_status_title')} (${t('accounts.open_detail', { name: row.fileName })}: ${t('accounts.detail_overview_recent_status_title')})`
                          : undefined
                      }
                      role={
                        !isSelectionMode && ctx.overviewRecentStatus.actionLink
                          ? 'button'
                          : undefined
                      }
                      tabIndex={
                        !isSelectionMode && ctx.overviewRecentStatus.actionLink ? 0 : undefined
                      }
                      onClick={
                        !isSelectionMode && ctx.overviewRecentStatus.actionLink
                          ? (e) => {
                              e.stopPropagation();
                              void openAccountDetail(row, 'overview');
                            }
                          : undefined
                      }
                      onKeyDown={
                        !isSelectionMode && ctx.overviewRecentStatus.actionLink
                          ? (e) => {
                              if (e.key === 'Enter' || e.key === ' ') {
                                e.preventDefault();
                                e.stopPropagation();
                                void openAccountDetail(row, 'overview');
                              }
                            }
                          : undefined
                      }
                    >
                      <div className={styles.accountGridCardRecentStatusHeader}>
                        <div className={styles.accountGridCardRecentStatusTitleGroup}>
                          <span className={styles.accountGridCardRecentStatusTitle}>
                            {t('accounts.detail_overview_recent_status_title')}
                          </span>
                        </div>
                        <div className={styles.accountGridCardRecentStatusMetrics}>
                          <span
                            className={styles.accountGridCardRecentStatusPillSuccess}
                            title={`${t('accounts.detail_overview_recent_status_success')}: ${ctx.overviewRecentStatus.success}`}
                          >
                            <span className={styles.metricDot} />
                            <strong>{ctx.overviewRecentStatus.success}</strong>
                          </span>
                          <span
                            className={`${styles.accountGridCardRecentStatusPillFailure} ${
                              ctx.overviewRecentStatus.failure > 0 ? styles.hasFailure : ''
                            }`}
                            title={`${t('accounts.detail_overview_recent_status_failure')}: ${ctx.overviewRecentStatus.failure}`}
                          >
                            <span className={styles.metricDot} />
                            <strong>{ctx.overviewRecentStatus.failure}</strong>
                          </span>
                        </div>
                      </div>

                      <div className={styles.accountGridCardRecentStatusBar}>
                        <ProviderStatusBar statusData={ctx.recentStatusData} styles={styles} />
                      </div>
                    </div>

                    {ctx.overviewRecentStatus.statusMessage || ctx.overviewRecentStatus.actionLink ? (
                      <div
                        className={styles.accountGridCardRecentStatusMessage}
                        data-overview-recent-status-message="true"
                        title={ctx.overviewRecentStatus.statusMessage || undefined}
                      >
                        <span className={styles.accountGridCardRecentStatusMessageLabel}>
                          {t('accounts.detail_overview_recent_status_message')}
                        </span>
                        {ctx.overviewRecentStatus.statusMessage ? (
                          <p className={styles.accountGridCardRecentStatusMessageText}>
                            {ctx.overviewRecentStatus.statusMessage}
                          </p>
                        ) : null}
                        {ctx.overviewRecentStatus.actionLink ? (
                          <div className={styles.accountGridCardStatusAction}>
                            <ErrorActionLink
                              link={ctx.overviewRecentStatus.actionLink}
                              variant="inline"
                            />
                          </div>
                        ) : null}
                      </div>
                    ) : null}
                  </div>

                  <div
                    className={styles.accountGridCardQuota}
                    data-account-quota-validation={
                      ctx.quotaActionLink || ctx.quotaErrorSummary ? 'true' : undefined
                    }
                    title={ctx.quotaActionLink ? undefined : ctx.quotaWindowTitle}
                    role={!isSelectionMode && !ctx.quotaActionLink ? 'button' : undefined}
                    tabIndex={!isSelectionMode && !ctx.quotaActionLink ? 0 : undefined}
                    onClick={
                      !isSelectionMode && !ctx.quotaActionLink
                        ? (e) => {
                            e.stopPropagation();
                            void openAccountDetail(row, 'quota');
                          }
                        : undefined
                    }
                    onKeyDown={
                      !isSelectionMode && !ctx.quotaActionLink
                        ? (e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              e.stopPropagation();
                              void openAccountDetail(row, 'quota');
                            }
                          }
                        : undefined
                    }
                  >
                    <div
                      className={styles.accountGridCardRegionTrigger}
                      title={ctx.quotaActionLink ? ctx.quotaWindowTitle : undefined}
                      role={!isSelectionMode && ctx.quotaActionLink ? 'button' : undefined}
                      tabIndex={!isSelectionMode && ctx.quotaActionLink ? 0 : undefined}
                      onClick={
                        !isSelectionMode && ctx.quotaActionLink
                          ? (e) => {
                              e.stopPropagation();
                              void openAccountDetail(row, 'quota');
                            }
                          : undefined
                      }
                      onKeyDown={
                        !isSelectionMode && ctx.quotaActionLink
                          ? (e) => {
                              if (e.key === 'Enter' || e.key === ' ') {
                                e.preventDefault();
                                e.stopPropagation();
                                void openAccountDetail(row, 'quota');
                              }
                            }
                          : undefined
                      }
                    >
                      {ctx.mainListWindows.length > 0 ? (
                        <div className={styles.accountGridCardQuotaList}>
                          {row.provider === ANTIGRAVITY_CONFIG.type
                            ? quotaWindowGroups.map((group) => (
                                <div
                                  key={group.key}
                                  className={styles.accountGridCardQuotaGroup}
                                  data-account-quota-group={group.key}
                                >
                                  {group.windows.map((window, idx) =>
                                    renderSingleQuotaWindowCard(
                                      row,
                                      window,
                                      idx,
                                      null,
                                      false,
                                      ctx.quotaLifecycleBarOverride,
                                      undefined,
                                      ctx.findQuotaDefinition(row, window)
                                    )
                                  )}
                                </div>
                              ))
                            : ctx.mainListWindows.map((window, idx) =>
                                renderSingleQuotaWindowCard(
                                  row,
                                  window,
                                  idx,
                                  null,
                                  false,
                                  ctx.quotaLifecycleBarOverride,
                                  undefined,
                                  ctx.findQuotaDefinition(row, window)
                                )
                              )}
                          {ctx.quotaErrorSummary ? (
                            <span className={styles.quotaValidationErrorText}>
                              {ctx.quotaErrorSummary}
                            </span>
                          ) : null}
                        </div>
                      ) : ctx.quotaActionLink || ctx.quotaErrorSummary ? (
                        <span className={styles.quotaValidationErrorText}>
                          {ctx.quotaErrorSummary || ctx.quotaEmptyLabel}
                        </span>
                      ) : (
                        <span className={styles.quotaEmptyState} data-account-quota-empty="true">
                          {ctx.quotaEmptyLabel}
                        </span>
                      )}
                    </div>
                    {ctx.quotaActionLink ? (
                      <div className={styles.quotaValidationError}>
                        <ErrorActionLink link={ctx.quotaActionLink} variant="inline" />
                      </div>
                    ) : null}
                  </div>

                  <div
                    className={styles.accountGridCardFooter}
                    onClick={(e) => e.stopPropagation()}
                  >
                    {renderRowActions(row, ctx.item.health.status === 'reauth', true, true)}
                  </div>
                </article>
              );
            })}
          </div>
        ) : (
          <div className={styles.tableScroller}>
            <div className={styles.accountCardList}>
              <div className={styles.accountCardHeader} data-account-list-header="true">
                <span>{t('accounts.list_header_credential')}</span>
                <span>{t('accounts.list_header_plan')}</span>
                <span>{t('accounts.list_header_availability')}</span>
                <span>{t('accounts.list_header_recent_requests')}</span>
                <span>{t('accounts.list_header_historical_usage')}</span>
                <span>{t('accounts.list_header_quota')}</span>
                <span>{t('accounts.list_header_actions')}</span>
              </div>
            {rowsToRender.map((row) => {
              const ctx = resolveAccountRowContext(row);
              return (
                <article
                  key={row.selectionKey}
                  data-account-card={row.selectionKey}
                  aria-selected={selectedFiles.has(row.selectionKey)}
                  className={[
                    styles.accountCard,
                    selectedRowKey === row.selectionKey ? styles.accountCardSelected : '',
                    selectedFiles.has(row.selectionKey) ? styles.accountCardBulkSelected : '',
                    isSelectionMode ? styles.accountCardSelectionMode : '',
                  ]
                    .filter(Boolean)
                    .join(' ')}
                  onClick={isSelectionMode ? () => handleAccountCardClick(row) : undefined}
                >
                  <div className={styles.accountCardIdentity}>
                    <div className={styles.accountProviderLogo} aria-hidden="true">
                      {ctx.providerIcon ? (
                        <img src={ctx.providerIcon} alt="" />
                      ) : (
                        <IconKey size={20} className={styles.accountProviderFallback} />
                      )}
                    </div>
                    <div className={styles.accountIdentityText}>
                      <div className={styles.accountIdentityCopyLine}>
                        <button
                          type="button"
                          className={styles.accountIdentityCopyTarget}
                          title={row.accountLabel}
                          aria-label={`${t('common.copy')} ${row.accountLabel}`}
                          onClick={(event) =>
                            void handleCopyIdentityText(
                              event,
                              row.accountLabel,
                              `${row.selectionKey}:account`
                            )
                          }
                        >
                          <strong className={styles.accountIdentityTitle}>
                            {getDisplayAccount(row)}
                          </strong>
                        </button>
                        {renderPinButton(row)}
                        {copiedIdentityKey === `${row.selectionKey}:account` ? (
                          <span className={styles.accountIdentityCopyHint}>
                            {t('accounts.copy_feedback_copied')}
                          </span>
                        ) : null}
                      </div>
                      <div className={styles.accountIdentityCopyLine}>
                        <button
                          type="button"
                          className={styles.accountIdentityCopyTarget}
                          title={row.fileName}
                          aria-label={`${t('common.copy')} ${row.fileName}`}
                          onClick={(event) =>
                            void handleCopyIdentityText(
                              event,
                              row.fileName,
                              `${row.selectionKey}:file`
                            )
                          }
                        >
                          <span className={styles.accountCardFile}>
                            {getDisplayFileName(row.fileName)}
                          </span>
                        </button>
                        {copiedIdentityKey === `${row.selectionKey}:file` ? (
                          <span className={styles.accountIdentityCopyHint}>
                            {t('accounts.copy_feedback_copied')}
                          </span>
                        ) : null}
                      </div>
                      {ctx.siwcStatus ? (
                        <div className={styles.accountIdentityBadgeRow}>
                          <SiwcStatusBadge
                            status={ctx.siwcStatus}
                            showPrefix
                            title={ctx.siwcExpiresTitle}
                          />
                        </div>
                      ) : null}
                    </div>
                  </div>

                  <div className={styles.accountCardPlan}>
                    <span
                      className={styles.accountPlanName}
                      title={ctx.subscriptionPresentation.planPresentation?.fullLabel}
                    >
                      {ctx.subscriptionPresentation.planPresentation?.shortLabel ?? '-'}
                    </span>
                    {ctx.subscriptionPresentation.remainingDays !== null ? (
                      <span
                        className={styles.accountPlanRemaining}
                        title={t('accounts.list_plan_remaining_days_tooltip', {
                          days: ctx.subscriptionPresentation.remainingDays,
                          defaultValue: `剩余 ${ctx.subscriptionPresentation.remainingDays} 天`,
                        })}
                      >
                        {t('accounts.list_plan_remaining_days', {
                          days: ctx.subscriptionPresentation.remainingDays,
                          defaultValue: `${ctx.subscriptionPresentation.remainingDays} 天`,
                        })}
                      </span>
                    ) : null}
                  </div>

                  <div className={styles.accountCardHealth}>
                    <div className={styles.accountCardLine}>
                      <span
                        className={`${styles.badge} ${getHealthStatusClass(ctx.item.health.status)}`}
                        title={ctx.healthTitle}
                      >
                        {t(ctx.item.health.labelKey)}
                      </span>
                    </div>
                    <div className={styles.accountHealthMetaRow}>
                      {editingPriorityState?.rowKey === row.selectionKey ? (
                        <input
                          ref={inlinePriorityInputRef}
                          type="text"
                          inputMode="numeric"
                          pattern="[0-9\-]*"
                          data-account-priority-input={row.selectionKey}
                          className={styles.accountPriorityInput}
                          value={editingPriorityState.value}
                          aria-label={t('accounts.priority_edit', { defaultValue: '编辑优先级' })}
                          disabled={inlinePrioritySaving}
                          onClick={(e) => e.stopPropagation()}
                          onDoubleClick={(e) => e.stopPropagation()}
                          onChange={(e) =>
                            setEditingPriorityState((prev) =>
                              prev ? { ...prev, value: e.target.value } : null
                            )
                          }
                          onKeyDown={(e) => {
                            e.stopPropagation();
                            if (e.key === 'Enter') {
                              e.preventDefault();
                              e.currentTarget.blur();
                            } else if (e.key === 'Escape') {
                              e.preventDefault();
                              cancelInlinePriorityEdit();
                            }
                          }}
                          onBlur={(e) => {
                            void handleInlinePriorityBlur(row, e.currentTarget.value);
                          }}
                        />
                      ) : (
                        <button
                          type="button"
                          data-account-priority-trigger={row.selectionKey}
                          className={`${styles.accountPriorityButton} ${
                            ctx.item.identity.priorityIsNegative
                              ? styles.accountPriorityMetaDanger
                              : styles.accountPriorityMeta
                          }`}
                          title={
                            row.runtimeOnly
                              ? t('accounts.col_priority')
                              : `${t('accounts.col_priority')} ${ctx.item.identity.priority} (${t('accounts.priority_edit', { defaultValue: '编辑优先级' })})`
                          }
                          aria-label={`${t('accounts.col_priority')} ${ctx.item.identity.priority}`}
                          disabled={row.runtimeOnly}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!row.runtimeOnly) {
                              startInlinePriorityEdit(row);
                            }
                          }}
                        >
                          {t('accounts.col_priority')} {ctx.item.identity.priority}
                        </button>
                      )}
                    </div>
                  </div>

                  <div className={styles.accountCardLatestRequest}>
                    <AccountLatestRequest
                      latestRequest={ctx.accountHistory?.latest_request}
                      recentRequests={ctx.accountHistory?.recent_requests}
                      loading={accountHistoryLoading && !ctx.accountHistory}
                      unavailable={Boolean(ctx.accountHistoryError) && !ctx.accountHistory}
                      locale={i18n.language}
                      provider={row.provider}
                      onCopy={copyTextWithNotification}
                    />
                  </div>

                  {renderAccountHistory(row, ctx)}

                  {(() => {
                    const resetCreditsAriaSuffix =
                      ctx.hasResetCredits && ctx.resetCreditsCount !== null
                        ? `. ${t('accounts.detail_quota_reset_records', { defaultValue: '重置记录' })}: ${ctx.resetCreditsCount}`
                        : '';
                    const quotaAriaLabel = `${t('accounts.list_header_quota')}: ${ctx.quotaWindowTitle}${resetCreditsAriaSuffix}. ${t(
                      'accounts.open_detail',
                      { name: row.fileName }
                    )}: ${t('accounts.detail_tab_quota')}`;
                    if (ctx.quotaActionLink || ctx.quotaErrorSummary) {
                      return (
                        <div
                          className={`${styles.accountCardBusiness} ${styles.quotaValidationListWrap}`}
                          data-account-quota-validation="true"
                        >
                          {renderAccountDetailTrigger({
                            isSelectionMode,
                            className: styles.quotaValidationTrigger,
                            title: ctx.quotaWindowTitle,
                            ariaLabel: quotaAriaLabel,
                            kind: 'quota',
                            onOpen: () => void openAccountDetail(row, 'quota'),
                            children:
                              ctx.mainListWindows.length > 0 ? (
                                <span className={styles.quotaValidationTriggerStack}>
                                  <span
                                    className={styles.quotaWindowGrid}
                                    title={ctx.quotaWindowTitle}
                                  >
                                    {ctx.mainListWindows.map((window, windowIndex) =>
                                      renderSingleQuotaWindowCard(
                                        row,
                                        window,
                                        windowIndex,
                                        ctx.resetCreditsCount,
                                        ctx.hasResetCredits,
                                        ctx.quotaLifecycleBarOverride,
                                        undefined,
                                        ctx.findQuotaDefinition(row, window)
                                      )
                                    )}
                                  </span>
                                  {ctx.quotaErrorSummary ? (
                                    <span className={styles.quotaValidationErrorText}>
                                      {ctx.quotaErrorSummary}
                                    </span>
                                  ) : null}
                                </span>
                              ) : (
                                <span className={styles.quotaValidationErrorText}>
                                  {ctx.quotaErrorSummary || ctx.quotaEmptyLabel}
                                </span>
                              ),
                          })}
                          {ctx.quotaActionLink ? (
                            <ErrorActionLink link={ctx.quotaActionLink} variant="inline" />
                          ) : null}
                        </div>
                      );
                    }
                    return renderAccountDetailTrigger({
                      isSelectionMode,
                      className: styles.accountCardBusiness,
                      title: ctx.quotaWindowTitle,
                      ariaLabel: quotaAriaLabel,
                      kind: 'quota',
                      onOpen: () => void openAccountDetail(row, 'quota'),
                      children: (
                        <span className={styles.quotaWindowGrid} title={ctx.quotaWindowTitle}>
                          {ctx.mainListWindows.length > 0 ? (
                            ctx.mainListWindows.map((window, windowIndex) =>
                              renderSingleQuotaWindowCard(
                                row,
                                window,
                                windowIndex,
                                ctx.resetCreditsCount,
                                ctx.hasResetCredits,
                                ctx.quotaLifecycleBarOverride,
                                undefined,
                                ctx.findQuotaDefinition(row, window)
                              )
                            )
                          ) : (
                            <span className={styles.quotaEmptyState} data-account-quota-empty="true">
                              {ctx.quotaEmptyLabel}
                            </span>
                          )}
                        </span>
                      ),
                    });
                  })()}

                  <div className={styles.accountCardRecommendation}>
                    {renderRowActions(row, ctx.item.health.status === 'reauth')}
                  </div>
                </article>
              );
            })}
            </div>
          </div>
        )}
      </WorkspaceListPanel>
    );
  };

  const renderDetailDrawer = () => {
    if (!selectedRow) {
      return (
        <Drawer
          open={false}
          onClose={() => setSelectedRowKey(null)}
          width={DRAWER_WIDTH.LG}
          className={styles.accountDetailDrawer}
        />
      );
    }

    const selectedProviderBrand = resolveProviderBrand(selectedRow.provider);
    const providerIcon =
      getAuthFileIcon(selectedRow.provider, resolvedTheme) ??
      (selectedProviderBrand?.logoUrl || null);
    const visualSurface = providerIcon ? 'bare' : 'boxed';
    const valueRow =
      usageRows.find((row) => row.row?.selectionKey === selectedRow.selectionKey) ??
      usageRows.find((row) => !row.row && row.fileName === selectedRow.fileName);
    const selectedQuotaWindows = (
      effectiveQuotaWindowDefinitionsByRowKey.get(selectedRow.selectionKey) ??
      buildAccountQuotaWindowDefinitions(buildQuotaDisplayWindows(selectedRow))
    ).map((definition) => ({
      ...definition.display,
      providerWindowId: definition.providerWindowId,
      resetAtMs: definition.cycleEndMs ?? definition.display.resetAtMs,
      resetAccuracy:
        definition.boundaryAccuracy === 'exact'
          ? ('exact' as const)
          : definition.boundaryAccuracy === 'derived' || definition.boundaryAccuracy === 'estimated'
            ? ('estimated' as const)
            : ('unknown' as const),
      fromMs: definition.cycleStartMs,
      toMs: definition.cycleEndMs,
      observationSource:
        ((typeof definition.usedPercent === 'number' && Number.isFinite(definition.usedPercent)) ||
        (typeof definition.remainingPercent === 'number' &&
          Number.isFinite(definition.remainingPercent))
          ? definition.fieldSources?.quota?.source
          : undefined) ?? definition.observationSource,
      observedAtMs: definition.observedAtMs,
      quotaObservedAtMs:
        ((typeof definition.usedPercent === 'number' && Number.isFinite(definition.usedPercent)) ||
        (typeof definition.remainingPercent === 'number' &&
          Number.isFinite(definition.remainingPercent))
          ? definition.fieldSources?.quota?.observed_at_ms
          : undefined) ?? definition.display.quotaObservedAtMs,
      quotaProgressObservedAtMs:
        definition.quotaProgressObservedAtMs ?? definition.display.quotaProgressObservedAtMs,
      windowMode: definition.windowMode,
      cycleStartMs: definition.cycleStartMs,
      cycleEndMs: definition.cycleEndMs,
      limitWindowSeconds: definition.durationSeconds,
      modelScope: definition.modelScope,
      boundaryAccuracy: definition.boundaryAccuracy,
      stale: definition.stale,
      logicalWindowId: definition.logicalWindowId,
      activationGeneration: definition.activationGeneration,
      availability: definition.availability,
      relationshipKind: definition.relationshipKind,
      containerProviderWindowId: definition.containerProviderWindowId,
      firstSeenAtMs: definition.firstSeenAtMs,
      lastSeenAtMs: definition.lastSeenAtMs,
      missingSinceMs: definition.missingSinceMs,
      deactivatedAtMs: definition.deactivatedAtMs,
      currentCycle: definition.currentCycle,
      previousCycle: definition.previousCycle,
      accountingCycle: definition.accountingCycle,
      forecastSegment: definition.forecastSegment,
      snapshotUnavailable: definition.snapshotUnavailable,
    }));
    const selectedQuotaCooldown = quotaCooldownsByRowKey.get(selectedRow.selectionKey)?.[0] ?? null;
    const selectedCodexQuota =
      selectedRow.provider === CODEX_CONFIG.type
        ? getDisplayCodexResetEvidenceQuota(selectedRow)
        : undefined;
    const selectedCodexStoreKey =
      selectedRow.provider === CODEX_CONFIG.type
        ? `${CODEX_CONFIG.type}:${CODEX_CONFIG.getStoreKey?.(selectedRow.raw) ?? selectedRow.fileName}`
        : '';
    const resettingSelectedQuota =
      Boolean(selectedCodexStoreKey) && resettingQuotaKeys.has(selectedCodexStoreKey);
    const isSelectedClaude = selectedRow.provider === CLAUDE_CONFIG.type;
    const selectedClaudeResetStatus = isSelectedClaude
      ? (getCredentialScopedQuotaState(baseQuotaStores.claudeQuota, selectedRow.raw)?.resetStatus ??
        null)
      : null;
    const selectedClaudeResetCount = getClaudeResetsRemaining(selectedClaudeResetStatus);
    const selectedClaudeResetPending =
      isSelectedClaude &&
      hasClaudeResetPending(connectionFingerprint, getQuotaCredentialStoreKey(selectedRow.raw));
    const clearingSelectedCooldown =
      Boolean(selectedCodexStoreKey) && clearingCodexCooldownKeys.has(selectedCodexStoreKey);
    const selectedClaudeStoreKey =
      selectedRow.provider === CLAUDE_CONFIG.type
        ? `${CLAUDE_CONFIG.type}:${CLAUDE_CONFIG.getStoreKey?.(selectedRow.raw) ?? selectedRow.fileName}`
        : '';
    const clearingSelectedClaudeCooldown =
      Boolean(selectedClaudeStoreKey) && clearingClaudeCooldownKeys.has(selectedClaudeStoreKey);
    const selectedGatewayInfo =
      selectedRow.provider === CODEX_CONFIG.type
        ? readCodexGatewayCooldown(selectedRow.raw)
        : null;
    const selectedGatewayCooldownRecoverAtMs = (() => {
      const raw = selectedRow.raw.next_retry_after ?? selectedRow.raw.nextRetryAfter;
      const readScalar = (): number | undefined => {
        if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) {
          return raw < 1e12 ? raw * 1000 : raw;
        }
        if (typeof raw === 'string' && raw.trim()) {
          const numeric = Number(raw.trim());
          if (Number.isFinite(numeric) && numeric > 0) {
            return numeric < 1e12 ? numeric * 1000 : numeric;
          }
          const parsed = Date.parse(raw.trim());
          if (Number.isFinite(parsed) && parsed > 0) return parsed;
        }
        return undefined;
      };
      // Authoritative CPA v8 structured state: never bypass readProxyCooldownState
      // (which excludes auth failures and explicitly expired remaining_seconds).
      if (Array.isArray(selectedRow.raw.cooldowns)) {
        return (
          readProxyCooldownState(selectedRow.raw, Date.now(), { blockPaymentRequired: false })
            .recoverAtMs ?? undefined
        );
      }
      return (
        readScalar() ??
        readProxyCooldownState(selectedRow.raw, Date.now(), { blockPaymentRequired: false })
          .recoverAtMs ??
        undefined
      );
    })();
    const selectedGatewayCooldown = selectedGatewayInfo?.quota
      ? { recoverAtMs: selectedGatewayCooldownRecoverAtMs }
      : undefined;
    const selectedProxyCooldownKey = (() => {
      const authIndex = normalizeAuthIndex(selectedRow.authIndex);
      return authIndex ? `${selectedRow.provider}:${authIndex}` : null;
    })();
    const clearingSelectedProxyCooldown =
      selectedProxyCooldownKey !== null && clearingProxyCooldownKeys.has(selectedProxyCooldownKey);
    // Codex credentials are governed by the unified Codex cooldown workflow
    // (#quota-cooldown). Do not render a second generic proxy-cooldown card or
    // action for them, to avoid duplicate cards and disjoint mutation locks.
    const isCodexCredentialGovernedByCodexWorkflow =
      selectedRow.provider === CODEX_CONFIG.type;
    const selectedProxyCooldownState = readProxyCooldownState(selectedRow.raw);
    const selectedProxyCooldownAvailability = isCodexCredentialGovernedByCodexWorkflow
      ? { visible: false as const }
      : getProxyCooldownClearAvailability(selectedRow.raw, {
          runtimeOnly: selectedRow.runtimeOnly,
          disabled: selectedRow.disabled,
        });
    const selectedProxyCooldownClear = selectedProxyCooldownAvailability.visible
      ? {
          onClick: () => clearProxyCooldown(selectedRow),
          loading: clearingSelectedProxyCooldown,
          disabled:
            clearingSelectedProxyCooldown ||
            disableControls ||
            configurationSaving ||
            statusUpdating ||
            batchFieldsUpdating,
        }
      : undefined;
    const selectedClearCooldown = (() => {
      if (selectedRow.provider === CLAUDE_CONFIG.type) {
        if (selectedRow.runtimeOnly) return undefined;
        const authIndex = normalizeAuthIndex(selectedRow.authIndex);
        const matchingManagerCooldowns = authIndex
          ? Array.from(quotaCooldowns.values()).filter(
              (cooldown) =>
                cooldown.owner === CLAUDE_COOLDOWN_OWNER &&
                cooldown.provider === CLAUDE_CONFIG.type &&
                cooldown.authFileName === selectedRow.fileName &&
                normalizeAuthIndex(cooldown.authIndex) === authIndex
            )
          : [];
        if (matchingManagerCooldowns.length === 0) return undefined;
        const rawName = selectedRow.accountLabel || selectedRow.fileName;
        const displayName = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
        let disabledReason: string | undefined;
        if (matchingManagerCooldowns.some((cooldown) => cooldown.earlyRecoveryBlocked)) {
          disabledReason = t('claude_quota.cooldown_clear_blocked_pre_disabled', {
            name: displayName,
          });
        } else if (
          matchingManagerCooldowns.length > 1 ||
          classifyClaudeCooldownIdentity(selectedRow.raw, matchingManagerCooldowns[0] ?? null) !==
            'matching'
        ) {
          disabledReason = t('claude_quota.cooldown_clear_blocked_identity', { name: displayName });
        } else if (
          hasBlockingClaudeCredentialStatus(selectedRow.raw) ||
          hasBlockingClaudeCooldownDiagnostics(
            selectedRow,
            requestEvidenceBySelectionKey.get(selectedRow.selectionKey)
          )
        ) {
          disabledReason = t('claude_quota.cooldown_clear_blocked_status', { name: displayName });
        }
        const disabled =
          Boolean(disabledReason) ||
          clearingSelectedClaudeCooldown ||
          disableControls ||
          configurationSaving ||
          statusUpdating ||
          batchFieldsUpdating;
        return {
          onClick: () => clearClaudeCooldown(selectedRow),
          loading: clearingSelectedClaudeCooldown,
          disabled,
          disabledReason,
        };
      }
      if (selectedRow.provider !== CODEX_CONFIG.type || selectedRow.runtimeOnly) return undefined;
      const authIndex = normalizeAuthIndex(selectedRow.authIndex);
      const matchingManagerCooldowns = authIndex
        ? Array.from(quotaCooldowns.values()).filter(
            (cooldown) =>
              cooldown.owner === CODEX_COOLDOWN_OWNER &&
              cooldown.provider === CODEX_CONFIG.type &&
              cooldown.authFileName === selectedRow.fileName &&
              normalizeAuthIndex(cooldown.authIndex) === authIndex
          )
        : [];
      const hasAnyCooldown = Boolean(
        selectedQuotaCooldown || selectedGatewayCooldown || matchingManagerCooldowns.length > 0
      );
      if (!hasAnyCooldown) return undefined;
      void cooldownLockTick;
      const rawName = selectedRow.accountLabel || selectedRow.fileName;
      const displayName = accountDisplayMode === 'full' ? rawName : maskQuotaAccountText(rawName);
      const hasBlockedReset =
        resettingSelectedQuota || hasBlockedCooldownTransaction(selectedRow, authIndex);
      let disabledReason: string | undefined;
      if (hasBlockedReset) {
        disabledReason = t('codex_quota.cooldown_clear_blocked_reset', { name: displayName });
      } else if (matchingManagerCooldowns.some((cooldown) => cooldown.earlyRecoveryBlocked)) {
        disabledReason = t('codex_quota.cooldown_clear_blocked_pre_disabled', {
          name: displayName,
        });
      } else if (
        matchingManagerCooldowns.length > 1 ||
        classifyCodexCooldownIdentity(selectedRow.raw, matchingManagerCooldowns[0] ?? null) !==
          'matching'
      ) {
        disabledReason = t('codex_quota.cooldown_clear_blocked_identity', { name: displayName });
      } else if (
        selectedGatewayInfo?.blocked ||
        (selectedRow.raw.disabled === true && matchingManagerCooldowns.length === 0) ||
        hasBlockingCodexCooldownDiagnostics(
          selectedRow,
          requestEvidenceBySelectionKey.get(selectedRow.selectionKey),
          getFreshCodexHeaderSnapshot(selectedRow.raw)
        )
      ) {
        disabledReason = t('codex_quota.cooldown_clear_blocked_status', { name: displayName });
      }
      const disabled =
        Boolean(disabledReason) ||
        clearingSelectedCooldown ||
        disableControls ||
        configurationSaving ||
        statusUpdating ||
        batchFieldsUpdating;
      return {
        onClick: () => clearCodexCooldown(selectedRow),
        loading: clearingSelectedCooldown,
        disabled,
        disabledReason,
      };
    })();
    const selectedCodexStatus = codexStatusBySelectionKey.get(selectedRow.selectionKey) ?? null;
    const hasMatchingDetailEvents = detailEventsRowKey === selectedRow.selectionKey;
    const rowEvents = hasMatchingDetailEvents ? detailEvents : [];
    const rowEventsSummary = hasMatchingDetailEvents ? detailEventsSummary : null;
    const rowEventsRecentFailure = hasMatchingDetailEvents ? detailEventsRecentFailure : null;
    const rowEventsTotalCount = hasMatchingDetailEvents ? detailEventsTotalCount : 0;
    const detailView = buildAccountDetailViewModel(selectedRow, {
      t,
      recommendation: recommendationBySelectionKey.get(selectedRow.selectionKey) ?? null,
      quotaCooldown: selectedQuotaCooldown,
      codexStatus: selectedCodexStatus,
      quotaWindows: selectedQuotaWindows,
      windowUsageByKey: matchingAccountWindowUsageByKey,
      actionCandidates: accountActionCandidates,
      matchedActionCandidates: actionCandidatesByRowKey.get(selectedRow.selectionKey) ?? [],
      history: verifiedAccountHistoryByRowKey.get(selectedRow.selectionKey) ?? null,
      valueRow,
      codexQuota: selectedCodexQuota,
      xaiQuota:
        selectedRow.provider === XAI_CONFIG.type
          ? getCredentialScopedQuotaState(xaiQuota, selectedRow.raw)
          : undefined,
      genericQuota: !isNativeQuotaProvider(selectedRow.provider)
        ? getScopedGenericQuotaState(baseQuotaStores.genericQuota ?? {}, selectedRow.raw)
        : undefined,
      snapshotPlanType: !isNativeQuotaProvider(selectedRow.provider)
        ? extractPlanTypeFromQuotaSnapshots(
            filteredQuotaSnapshotWindowsByRowKey.get(selectedRow.selectionKey)
          )
        : null,
      diagnosticsSummary: rowEventsSummary,
      diagnosticsRecentFailure: rowEventsRecentFailure,
      diagnosticsEvents: rowEvents,
      diagnosticsTotalCount: rowEventsTotalCount,
    });
    const eventsUnavailable =
      !featureAvailability.requestMonitoringAvailable ||
      !featureAvailability.managerServiceBase ||
      !managementKey;
    const modelsTargetMatches = selectedModelsTargetMatches;
    const modelRuleDiff = buildAccountModelRuleDiff(
      configurationEditor.state?.originalDraft?.excludedModelsText ?? '',
      configurationEditor.draft?.excludedModelsText ?? ''
    );
    const isModelsDirty =
      modelRuleDiff.added.length > 0 ||
      modelRuleDiff.removed.length > 0 ||
      (configurationEditor.dirty && detailTab === 'models');
    const detailTabs: DrawerTabItem<AccountDetailActiveTab>[] = [
      {
        id: 'overview',
        label: t('accounts.detail_tab_overview'),
        tabDomId: 'accounts-detail-tab-overview',
        panelId: 'accounts-detail-tab-panel',
      },
      {
        id: 'quota',
        label: t('accounts.detail_tab_quota'),
        tabDomId: 'accounts-detail-tab-quota',
        panelId: 'accounts-detail-tab-panel',
      },
      {
        id: 'config',
        label: t('accounts.detail_tab_config'),
        dirty: configurationEditor.dirty,
        tabDomId: 'accounts-detail-tab-config',
        panelId: 'accounts-detail-tab-panel',
      },
      {
        id: 'models',
        label: t('accounts.detail_tab_models'),
        count: selectedModelsTabCount,
        dirty: isModelsDirty,
        tabDomId: 'accounts-detail-tab-models',
        panelId: 'accounts-detail-tab-panel',
      },
      {
        id: 'diagnostics',
        label: t('accounts.detail_tab_diagnostics'),
        tabDomId: 'accounts-detail-tab-diagnostics',
        panelId: 'accounts-detail-tab-panel',
      },
      ...selectedPluginTabs.map((pluginTab) => ({
        id: pluginTab.fullTabId as AccountDetailActiveTab,
        label: pluginTab.label,
        panelId: 'accounts-detail-tab-panel',
        testId: `accounts-detail-plugin-tab-${pluginTab.pluginId}-${pluginTab.tabId}`,
      })),
    ];

    const renderActiveDetail = () => {
      if (parsePluginDetailTabId(detailTab)) {
        if (!isRouteActive) {
          return null;
        }
        const matchedPluginTab = selectedPluginTabs.find((tab) => tab.fullTabId === detailTab);
        if (matchedPluginTab) {
          return (
            <AccountPluginTab
              key={`${matchedPluginTab.pluginId}:${matchedPluginTab.tabId}:${selectedRow.selectionKey}`}
              tab={matchedPluginTab}
              row={selectedRow}
              apiBase={apiBase}
              onRefreshAccount={handlePluginRefreshAccount}
              onOpenNativeTab={(nextTab) =>
                handlePluginOpenNativeTab(nextTab, matchedPluginTab.pluginId)
              }
              onStartReauth={(targetRow: AccountRow) =>
                void handlePluginStartReauth(
                  targetRow,
                  matchedPluginTab.pluginId,
                  getPluginInstanceKey(matchedPluginTab.plugin)
                )
              }
              onNotify={handlePluginNotify}
            />
          );
        }
        if (pluginCatalogPending) {
          return (
            <div className={styles.loadingPanel} data-accounts-plugin-tab-pending="true">
              <LoadingSpinner />
            </div>
          );
        }
      }
      if (detailTab === 'quota') {
        return (
          <AccountQuotaTab
            detailView={detailView}
            windowUsageError={accountWindowUsageError}
            historyAvailable={requestHistoryAvailable}
            historyRefreshing={historyRefreshing}
            claudeResetControl={renderClaudeQuotaReset(
              selectedRow,
              selectedClaudeResetCount,
              selectedClaudeResetPending
            )}
            claudeResetStatus={selectedClaudeResetStatus}
            onRefreshHistory={() => void refreshAccountHistory(selectedRow)}
            onResetQuota={(preferredCreditId) => resetCodexQuotaForRow(selectedRow, preferredCreditId)}
            resetQuotaDisabled={
              !canResetCodexQuota(selectedRow) ||
              resettingSelectedQuota ||
              clearingSelectedCooldown ||
              configurationSaving
            }
            hasPendingResetIntent={
              isSelectedClaude
                ? selectedClaudeResetPending
                : hasPendingCodexResetIntent(selectedRow)
            }
            gatewayCooldown={selectedGatewayCooldown}
            clearCooldown={selectedClearCooldown}
            proxyCooldown={
              selectedProxyCooldownAvailability.visible && selectedProxyCooldownState.active
                ? { recoverAtMs: selectedProxyCooldownState.recoverAtMs ?? undefined }
                : undefined
            }
            clearProxyCooldown={selectedProxyCooldownClear}
          />
        );
      }
      if (detailTab === 'config') {
        return (
          <AccountConfigurationTab
            row={selectedRow}
            disableControls={disableControls}
            editor={configurationEditor}
            onCopyText={copyTextWithNotification}
            hideInlineActions
          />
        );
      }
      if (detailTab === 'models') {
        return (
          <AccountModelsTab
            key={`${selectedRow.selectionKey}:models`}
            row={selectedRow}
            disableControls={disableControls || modelInputsPending}
            pendingProjection={modelInputsPending ? previousModels?.projection : undefined}
            fileName={getDisplayFileName(
              modelsTargetMatches ? modelsFileName || selectedRow.fileName : selectedRow.fileName
            )}
            fileType={
              modelsTargetMatches ? modelsFileType || selectedRow.provider : selectedRow.provider
            }
            loading={modelInputsPending}
            refreshing={modelsTargetMatches ? modelsRefreshing : false}
            error={modelsTargetMatches ? modelsError : null}
            models={modelsTargetMatches ? modelsList : []}
            modelDefinitions={modelsTargetMatches ? modelDefinitions : []}
            modelDefinitionsLoading={modelsTargetMatches ? modelDefinitionsLoading : true}
            modelDefinitionsError={modelsTargetMatches ? modelDefinitionsError : null}
            globalExcluded={oauthState.excluded}
            globalExcludedState={oauthState.excludedError}
            aliases={oauthState.modelAlias}
            editor={configurationEditor}
            onRefresh={() => void handleAccountModelsRefresh()}
            onManageGlobalRules={() => void changeActiveView('oauth')}
            onOpenAdvancedRules={() => void openAccountDetail(selectedRow, 'config')}
            onCopyText={copyTextWithNotification}
            hideInlineActions
          />
        );
      }
      if (detailTab === 'diagnostics') {
        return (
          <AccountDiagnosticsTab
            row={selectedRow}
            detailView={detailView}
            inspectionLoading={inspectionLoading}
            candidatesLoading={accountActionCandidatesLoading}
            candidatesError={accountActionCandidatesError}
            events={rowEvents}
            eventsTotalCount={rowEventsTotalCount}
            eventsHasMore={detailEventsHasMore}
            eventsLoading={detailEventsLoading}
            eventsRefreshing={detailEventsRefreshing}
            eventsAppending={detailEventsAppending}
            eventsError={detailEventsError}
            eventsUnavailable={eventsUnavailable}
            nextBeforeMs={detailEventsNextBeforeMs}
            nextBeforeId={detailEventsNextBeforeId}
            onRefreshEvents={() => void refreshDetailEvents(selectedRow)}
            onLoadMoreEvents={(beforeMs, beforeId) =>
              void loadDetailEvents(selectedRow, {
                append: true,
                beforeMs,
                beforeId,
              })
            }
          />
        );
      }
      return (
        <AccountOverviewTab
          detailView={detailView}
          getHealthStatusClass={getHealthStatusClass}
          onSelectTab={(tab) => void openAccountDetail(selectedRow, tab)}
        />
      );
    };
    const selectedCredentialRefreshing =
      credentialRefreshing[getAuthFileSelectionKey(selectedRow.raw)] === true;
    const selectedQuotaRefreshing = isManualQuotaRefreshing(selectedRow);
    const canRefreshSelectedQuota = isCredentialQuotaSupported(selectedRow);
    const needsReauth = detailView.health.status === 'reauth';
    const isConfigurationEditable =
      !selectedRow.runtimeOnly && !configurationEditor.sharedSourceReadOnly;
    const isActiveTabEditable =
      detailTab === 'config'
        ? isConfigurationEditable
        : detailTab === 'models'
          ? isConfigurationEditable && !selectedRow.disabled
          : false;
    const showConfigFooterActions =
      isActiveTabEditable || (configurationEditor.dirty && isConfigurationEditable);
    const healthTooltipParams = formatQuotaResetTooltipParams(
      detailView.health.tooltipParams,
      detailView.health.resetAtMs,
      i18n.language,
      detailView.quota.cooldown?.recoverAtMs
    );
    const identityExtraMeta = [
      selectedRow.authIndex ? `#${selectedRow.authIndex}` : '',
      selectedRow.projectId || '',
    ]
      .filter(Boolean)
      .join(' · ');
    const statusToggleDisabled =
      disableControls ||
      configurationEditor.dirty ||
      configurationSaving ||
      statusUpdating ||
      selectedRow.runtimeOnly;

    const drawerMoreItems: DropdownMenuItem[] = [
      {
        key: 'models',
        label: t('auth_files.models_button'),
        icon: <IconModelCluster size={15} />,
        onClick: () => {
          void openAccountDetail(selectedRow, 'models');
        },
        disabled: selectedRow.runtimeOnly && selectedRow.provider !== 'aistudio',
      },
      ...(selectedRow.provider === CODEX_CONFIG.type && !selectedRow.runtimeOnly
        ? [
            {
              key: 'refresh-credential',
              label: t('auth_files.credential_refresh_button'),
              icon: <IconRefreshCw size={15} />,
              onClick: () => {
                void handleCredentialRefresh(selectedRow.raw);
              },
              disabled: disableControls || configurationSaving || selectedCredentialRefreshing,
            } satisfies DropdownMenuItem,
          ]
        : []),
      {
        key: 'download',
        label: t('auth_files.download_button'),
        icon: <IconDownload size={15} />,
        onClick: () => void handleDownload(selectedRow.fileName),
        disabled: selectedRow.runtimeOnly,
      },
      ...(canResetCodexQuota(selectedRow)
        ? [
            {
              key: 'reset-codex-quota',
              label: t('codex_quota.reset_action_button'),
              icon: <IconRefreshCw size={15} />,
              onClick: () => resetCodexQuotaForRow(selectedRow),
              disabled: configurationSaving || resettingSelectedQuota || clearingSelectedCooldown,
            } satisfies DropdownMenuItem,
          ]
        : []),
      ...(selectedProxyCooldownClear
        ? ([
            { key: 'drawer-proxy-cooldown-divider', type: 'divider' },
            {
              key: 'clear-proxy-cooldown',
              label: t('accounts.proxy_cooldown_clear_button'),
              icon: <IconRefreshCw size={15} />,
              onClick: selectedProxyCooldownClear.onClick,
              disabled: selectedProxyCooldownClear.disabled || selectedProxyCooldownClear.loading,
            },
          ] satisfies DropdownMenuItem[])
        : []),
      { key: 'drawer-danger-divider', type: 'divider' },
      {
        key: 'delete',
        label: t('auth_files.delete_button'),
        icon: <IconTrash2 size={15} />,
        onClick: () => void handleAccountDelete(selectedRow.raw),
        disabled:
          disableControls ||
          configurationSaving ||
          selectedRow.runtimeOnly ||
          deleting === selectedRow.fileName,
        tone: 'danger',
      },
    ];

    return (
      <Drawer
        key={selectedRow.selectionKey}
        open={isRouteActive}
        onClose={closeAccountDetail}
        onBeforeClose={confirmConfigurationDiscard}
        closeDisabled={configurationSaving}
        width={DRAWER_WIDTH.LG}
        className={styles.accountDetailDrawer}
        bodyRef={detailDrawerBodyRef}
        title={
          <DrawerIdentityHeader
            icon={providerIcon ? <img src={providerIcon} alt="" /> : <IconKey size={22} />}
            iconBoxed={!providerIcon}
            iconDataAttributes={{
              'data-account-provider-icon': selectedRow.provider,
              'data-provider-icon-surface': visualSurface,
            }}
            title={getDisplayAccount(selectedRow)}
            titleText={selectedRow.accountLabel}
            metaItems={[
              getProviderLabel(selectedRow.provider, t, { pluginBrand: selectedProviderBrand }),
              detailView.identity.planPresentation?.shortLabel ? (
                <span key="plan" title={detailView.identity.planPresentation.fullLabel}>
                  {detailView.identity.planPresentation.shortLabel}
                </span>
              ) : null,
              <DrawerStatusPill
                key="status"
                tone={getHealthStatusTone(detailView.health.status)}
                dot
                title={t(detailView.health.tooltipKey, healthTooltipParams)}
              >
                {t(detailView.health.labelKey)}
              </DrawerStatusPill>,
              <DrawerCopyableMeta
                key="file"
                onCopy={() => copyTextWithNotification(selectedRow.fileName)}
                title={t('common.copy', { defaultValue: '点击复制' })}
                ariaLabel={`${t('common.copy', { defaultValue: '点击复制' })} ${getDisplayFileName(selectedRow.fileName)}`}
              >
                {getDisplayFileName(selectedRow.fileName)}
              </DrawerCopyableMeta>,
              identityExtraMeta || null,
              configurationEditor.dirty ? (
                <DrawerStatusPill key="dirty" tone="warning">
                  {t('accounts.config_unsaved')}
                </DrawerStatusPill>
              ) : null,
            ]}
          />
        }
        footer={
          <DrawerActionFooter
            left={
              <>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => handleBatchStatus(selectedRow.disabled, [selectedRow])}
                  disabled={statusToggleDisabled}
                  title={
                    configurationEditor.dirty
                      ? t('ai_providers.drawer_toggle_disabled_dirty', {
                          defaultValue: '存在未保存修改，请先保存或重置配置',
                        })
                      : undefined
                  }
                >
                  {selectedRow.disabled ? t('accounts.enable') : t('accounts.disable')}
                </Button>
                <div className={styles.drawerMoreMenu}>
                  <DropdownMenu
                    items={drawerMoreItems}
                    ariaLabel={t('accounts.drawer_more_actions')}
                    triggerTitle={t('accounts.drawer_more_actions')}
                    triggerLabel={t('accounts.batch_more')}
                    triggerIcon={<IconMoreVertical size={16} />}
                    triggerClassName={styles.drawerMoreActions}
                  />
                </div>
              </>
            }
            right={
              showConfigFooterActions ? (
                <>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={configurationEditor.reset}
                    disabled={!configurationEditor.dirty || configurationSaving}
                  >
                    {t('common.reset')}
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    onClick={() => void configurationEditor.save()}
                    loading={configurationSaving}
                    disabled={
                      !configurationEditor.canSave ||
                      (detailTab === 'models' && (selectedRow.disabled || modelInputsPending))
                    }
                  >
                    {t('common.save')}
                  </Button>
                </>
              ) : (
                <>
                  {canRefreshSelectedQuota ? (
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void refreshAccountQuota(selectedRow, 'detail')}
                      loading={quotaRefreshing || selectedQuotaRefreshing}
                      disabled={
                        disableControls || selectedQuotaRefreshing || selectedRow.runtimeOnly
                      }
                    >
                      {!quotaRefreshing && !selectedQuotaRefreshing ? (
                        <IconRefreshCw size={15} />
                      ) : null}
                      {t('accounts.refresh_quota')}
                    </Button>
                  ) : null}
                  {needsReauth ? (
                    <Button
                      variant="primary"
                      size="sm"
                      onClick={() => void handleReauthAccount(selectedRow.raw)}
                      disabled={disableControls || configurationSaving || selectedRow.runtimeOnly}
                    >
                      <IconShield size={15} />
                      {t('accounts.recommend_action_reauth')}
                    </Button>
                  ) : detailTab === 'overview' && isConfigurationEditable ? (
                    <Button
                      variant="primary"
                      size="sm"
                      onClick={() => void openAccountDetail(selectedRow, 'config')}
                      disabled={disableControls}
                    >
                      {t('ai_providers.drawer_edit_config_btn', { defaultValue: '编辑配置' })}
                    </Button>
                  ) : null}
                </>
              )
            }
          />
        }
      >
        <DrawerBodyShell
          dataAttributes={{ 'data-detail-tab': detailTab }}
          tabs={
            <DrawerTabBar<AccountDetailActiveTab>
              items={detailTabs}
              activeTab={detailTab}
              onChange={(nextTab) => void openAccountDetail(selectedRow, nextTab)}
              ariaLabel={t('accounts.detail_tablist_label')}
              idBase="accounts-detail"
              scrollContainerRef={detailDrawerBodyRef}
            />
          }
        >
          <DrawerViewport>
            {selectedRow.disabled ? (
              <DrawerNotice
                tone="danger"
                title={t('accounts.detail_disabled_notice_title', { defaultValue: '账号已禁用' })}
                action={
                  <Button
                    variant="secondary"
                    size="xs"
                    onClick={() => handleBatchStatus(true, [selectedRow])}
                    disabled={statusToggleDisabled}
                  >
                    {t('accounts.enable')}
                  </Button>
                }
              >
                {t('accounts.detail_disabled_notice_desc', {
                  defaultValue:
                    '此账号当前不接收业务请求，但仍可刷新额度和维护配置。点击底部“启用”按钮可恢复请求路由。',
                })}
              </DrawerNotice>
            ) : null}
            <DrawerTabPanel
              id="accounts-detail-tab-panel"
              labelledBy={`accounts-detail-tab-${detailTab}`}
            >
              {renderActiveDetail()}
            </DrawerTabPanel>
          </DrawerViewport>
        </DrawerBodyShell>
      </Drawer>
    );
  };

  const renderAccountsOverview = () => (
    <>
      {hasLoaded ? (
        <AccountMetricsGrid metrics={metrics} />
      ) : initialLoading ? (
        <section className={styles.metricsSection} aria-label={t('accounts.metrics_label')}>
          <MetricSummaryGridSkeleton
            count={6}
            columns={6}
            className={styles.metricsGrid}
            testId="accounts-metrics-skeleton"
          />
        </section>
      ) : null}
      {error ? <div className={styles.errorBox}>{error}</div> : null}
      {initialLoading || hasLoaded ? renderAccountCards() : null}
      {renderDetailDrawer()}
    </>
  );

  const renderHealthView = () => (
    <CredentialHealthInspectionWorkspace
      mode={healthMode}
      onModeChange={changeHealthMode}
      onSnapshotChange={handleInspectionSnapshotChange}
      onCredentialsChanged={handleInspectionCredentialsChanged}
      onCodexReauthStart={handleInspectionCodexReauthStart}
      onOpenCredential={handleOpenInspectionCredential}
    />
  );

  const renderOAuthPreviewRow = (row: (typeof oauthPreviewRows)[number]) => {
    const catalogLabel = row.catalogModels.length
      ? row.catalogModels
          .map((model) => (model.displayName ? `${model.id} (${model.displayName})` : model.id))
          .join(' · ')
      : t('accounts.oauth_preview_catalog_hidden');

    return (
      <div
        key={row.provider}
        className={styles.previewRow}
        data-oauth-preview-provider={row.provider}
        data-oauth-preview-status={row.effectiveStatus}
      >
        <div className={styles.previewRowHeader}>
          <strong>{getProviderLabel(row.provider, t, { pluginBrand: resolveProviderBrand(row.provider) })}</strong>
          <span className={styles.previewStatus}>
            {t(`accounts.oauth_preview_status_${row.effectiveStatus}`)}
          </span>
        </div>
        <dl className={styles.previewDetails}>
          <div>
            <dt>{t('accounts.oauth_preview_route_label')}</dt>
            <dd>
              {row.inputModel || '-'} → {row.upstreamModel || '-'}
            </dd>
          </div>
          <div>
            <dt>{t('accounts.oauth_preview_catalog_label')}</dt>
            <dd>{catalogLabel}</dd>
          </div>
          <div>
            <dt>{t('accounts.oauth_preview_response_label')}</dt>
            <dd>
              {row.responseModel || '-'} ·{' '}
              {t(
                row.forceMapping
                  ? 'accounts.oauth_preview_response_forced'
                  : 'accounts.oauth_preview_response_passthrough'
              )}
            </dd>
          </div>
        </dl>
        <small>
          {t(row.explanationKey, {
            model: row.upstreamModel || '-',
            pattern: row.matchedExclude || '-',
          })}
        </small>
      </div>
    );
  };

  const renderOAuthView = () => (
    <section className={styles.oauthGrid}>
      <div className={styles.oauthCardStack}>
        <OAuthExcludedCard
          disableControls={disableControls}
          loadState={oauthState.excludedError}
          excluded={oauthState.excluded}
          hasLoaded={oauthState.excludedLoaded}
          onRetry={loadOauthExcluded}
          onAdd={() => openOauthExcludedEditor()}
          onEdit={openOauthExcludedEditor}
          onDelete={oauthState.deleteExcluded}
        />
        <OAuthModelAliasCard
          disableControls={disableControls}
          viewMode={oauthViewMode}
          onViewModeChange={setOauthViewMode}
          onAdd={() => openOauthModelAliasEditor()}
          onEditProvider={openOauthModelAliasEditor}
          onDeleteProvider={oauthState.deleteModelAlias}
          loadState={oauthState.modelAliasError}
          modelAlias={oauthState.modelAlias}
          hasLoaded={oauthState.modelAliasLoaded}
          onRetry={loadOauthModelAlias}
          allProviderModels={oauthState.allProviderModels}
          onUpdate={oauthState.handleMappingUpdate}
          onDeleteLink={oauthState.handleDeleteLink}
          onToggleFork={oauthState.handleToggleFork}
          onRenameAlias={oauthState.handleRenameAlias}
          onDeleteAlias={oauthState.handleDeleteAlias}
        />
      </div>
      <aside className={styles.rulePanel}>
        <div className={styles.previewPanelHeader}>
          <h2>{t('accounts.oauth_preview_title')}</h2>
          <p className={styles.previewScope}>{t('accounts.oauth_preview_scope')}</p>
        </div>
        <div className={styles.previewControls}>
          <Input
            label={t('accounts.oauth_preview_input_label')}
            value={oauthPreviewModel}
            onChange={(event) => {
              setOauthPreviewModel(event.target.value);
              setOauthDirectExpanded(false);
            }}
            placeholder={t('accounts.oauth_preview_placeholder')}
            aria-label={t('accounts.oauth_preview_input_label')}
          />
          <div className={styles.previewProviderFilter}>
            <label id="oauth-preview-provider-label">
              {t('accounts.oauth_preview_provider_label')}
            </label>
            <Select
              id="oauth-preview-provider"
              value={oauthPreviewProvider}
              options={oauthPreviewProviderOptions}
              onChange={(value) => {
                setOauthPreviewProvider(value);
                setOauthDirectExpanded(false);
              }}
              ariaLabelledBy="oauth-preview-provider-label"
            />
          </div>
        </div>
        <div className={styles.previewList}>
          {oauthPreviewRows.length === 0 ? (
            <p className={styles.previewEmpty}>{t('accounts.oauth_preview_empty')}</p>
          ) : oauthAffectedPreviewRows.length === 0 && oauthDirectPreviewRows.length === 0 ? (
            <p className={styles.previewEmpty}>{t('accounts.oauth_preview_provider_empty')}</p>
          ) : (
            <>
              {oauthAffectedPreviewRows.map(renderOAuthPreviewRow)}
              {!oauthPreviewProvider && oauthDirectPreviewRows.length > 0 ? (
                <button
                  type="button"
                  className={styles.previewDirectSummary}
                  data-oauth-preview-direct-summary={oauthDirectPreviewRows.length}
                  aria-expanded={oauthDirectExpanded}
                  onClick={() => setOauthDirectExpanded((current) => !current)}
                >
                  <span>
                    {t('accounts.oauth_preview_direct_summary', {
                      count: oauthDirectPreviewRows.length,
                    })}
                  </span>
                  <span>
                    {t(
                      oauthDirectExpanded
                        ? 'accounts.oauth_preview_direct_collapse'
                        : 'accounts.oauth_preview_direct_expand'
                    )}
                  </span>
                </button>
              ) : null}
              {oauthPreviewProvider || oauthDirectExpanded
                ? oauthDirectPreviewRows.map(renderOAuthPreviewRow)
                : null}
            </>
          )}
        </div>
      </aside>
    </section>
  );

  const renderPageActions = () => (
    <div className={styles.headerActions}>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => void refreshActiveWorkspace()}
        disabled={loading}
      >
        <IconRefreshCw size={15} />
        {t('common.refresh')}
      </Button>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => setAuthJsonPasteOpen(true)}
        disabled={disableControls || authJsonPasteSaving}
        loading={authJsonPasteSaving}
      >
        {!authJsonPasteSaving ? <IconFileText size={15} /> : null}
        {t('auth_files.paste_button')}
      </Button>
      <Button
        variant="primary"
        size="sm"
        onClick={handleUploadClick}
        disabled={disableControls || uploading}
        loading={uploading}
      >
        {!uploading ? <IconPlus size={15} /> : null}
        {t('auth_files.upload_button')}
      </Button>
      <input
        ref={fileInputRef}
        type="file"
        accept=".json,application/json"
        multiple
        hidden
        onChange={(event) => void handleFileChange(event)}
      />
    </div>
  );

  const renderActiveView = () => {
    if (activeView === 'health') return renderHealthView();
    if (activeView === 'oauth') return renderOAuthView();
    return renderAccountsOverview();
  };

  return (
    <div className={styles.container} lang={i18n.language}>
      {unsavedChangesBlocker}
      <PageControlBar
        topRowClassName={styles.controlsTopRow}
        actionsClassName={styles.controlsActions}
        leading={renderViewTabs()}
        actions={
          <>
            {managerStorageAvailable && (
              <Button variant="secondary" size="sm" onClick={() => setComparisonOpen(true)}>
                Compare account value
              </Button>
            )}
            {renderPageActions()}
          </>
        }
        toolbar={activeView === 'accounts' ? renderToolbar() : null}
      />
      {renderActiveView()}
      {renderMobileFilterPanel()}
      {renderFloatingBatchActions()}
      {comparisonOpen && <AccountComparison rows={rows} base={featureAvailability.managerServiceBase} managementKey={managementKey} onClose={() => setComparisonOpen(false)} />}
      <AuthJsonPasteModal
        open={authJsonPasteOpen}
        saving={authJsonPasteSaving}
        disabled={disableControls}
        onClose={() => {
          if (!authJsonPasteSaving) setAuthJsonPasteOpen(false);
        }}
        onSave={handleSavePastedAuthJson}
      />
      <OAuthExcludedEditorModal
        open={oauthExcludedEditorProvider !== null}
        provider={oauthExcludedEditorProvider ?? ''}
        files={files}
        excluded={oauthState.excluded}
        modelAlias={oauthState.modelAlias}
        requestScope={authFilesRequestScope}
        disabled={disableControls}
        unsupported={oauthState.excludedError === 'unsupported'}
        onClose={() => setOauthExcludedEditorProvider(null)}
        onSaved={reloadOauthRules}
      />
      <OAuthModelAliasEditorModal
        open={oauthModelAliasEditorProvider !== null}
        provider={oauthModelAliasEditorProvider ?? ''}
        files={files}
        excluded={oauthState.excluded}
        modelAlias={oauthState.modelAlias}
        requestScope={authFilesRequestScope}
        disabled={disableControls}
        unsupported={oauthState.modelAliasError === 'unsupported'}
        onClose={() => setOauthModelAliasEditorProvider(null)}
        onSaved={reloadOauthRules}
      />
      <Modal
        open={batchPriorityOpen && isRouteActive}
        onClose={() => {
          if (!batchFieldsUpdating) setBatchPriorityOpen(false);
        }}
        closeDisabled={batchFieldsUpdating}
        title={t('accounts.batch_priority_title')}
        width={420}
        footer={
          <div className={styles.batchPriorityFooter}>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => setBatchPriorityOpen(false)}
              disabled={batchFieldsUpdating}
            >
              {t('common.cancel')}
            </Button>
            <Button
              size="sm"
              onClick={() => void handleBatchPrioritySave()}
              disabled={disableControls || selectedRows.length === 0 || batchFieldsUpdating}
              loading={batchFieldsUpdating}
            >
              {t('common.confirm')}
            </Button>
          </div>
        }
      >
        <div className={styles.batchPriorityModal}>
          <Input
            label={t('accounts.priority_label')}
            placeholder={t('accounts.priority_placeholder')}
            hint={t('accounts.priority_hint')}
            value={batchPriorityValue}
            onChange={(event) => setBatchPriorityValue(event.target.value)}
            disabled={disableControls || batchFieldsUpdating}
            inputMode="numeric"
            autoFocus
            onKeyDown={(event) => {
              if (event.key !== 'Enter' || disableControls || batchFieldsUpdating) return;
              void handleBatchPrioritySave();
            }}
          />
        </div>
      </Modal>
      <CodexReauthDialog
        open={Boolean(codexReauthTarget)}
        target={codexReauthTarget}
        requestScope={authFilesRequestScope}
        onClose={() => {
          codexReauthBaselineRef.current = null;
          setCodexReauthTarget(null);
        }}
        onSuccess={handleCodexReauthSuccess}
      />
      <CodexResetCreditModal
        open={codexResetModalState !== null && isRouteActive}
        phase={codexResetModalState?.phase ?? 'confirming'}
        accountName={codexResetModalState?.displayName ?? ''}
        availableCount={codexResetModalState?.availableCount ?? null}
        candidates={codexResetModalState?.candidates ?? []}
        selectedCreditId={codexResetModalState?.selectedCreditId ?? null}
        redeemRequestId={codexResetModalState?.redeemRequestId ?? null}
        isListTruncated={codexResetModalState?.isListTruncated ?? false}
        refreshing={codexResetModalState?.refreshing ?? false}
        notice={codexResetModalState?.notice ?? null}
        unknownOutcomeStatus={codexResetModalState?.unknownOutcomeStatus ?? null}
        unknownOutcomeTargetCreditId={codexResetModalState?.unknownOutcomeTargetCreditId ?? null}
        unknownOutcomeRedeemRequestId={codexResetModalState?.unknownOutcomeRedeemRequestId ?? null}
        unknownOutcomeReason={codexResetModalState?.unknownOutcomeReason ?? null}
        onSelectCredit={handleCodexResetSelectCredit}
        onRefreshDetails={handleCodexResetRefreshDetails}
        onConfirm={handleCodexResetConfirm}
        onVerifyLiveStatus={handleCodexResetVerifyLiveStatus}
        onRetrySameIntent={handleCodexResetRetrySameIntent}
        onClose={handleCodexResetModalClose}
      />
    </div>
  );
}
