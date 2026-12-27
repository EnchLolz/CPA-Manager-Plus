import { useMemo, useState, type ReactNode } from 'react';
import type { TFunction } from 'i18next';
import { PaginationFooter } from '@/components/common/PaginationFooter';
import { WorkspaceListPanel } from '@/components/common/WorkspaceListPanel';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { WorkspaceTableSkeleton } from '@/components/ui/Skeleton';
import {
  IconBan,
  IconChevronDown,
  IconChevronRight,
  IconInfo,
  IconKey,
  IconTriangleAlert,
} from '@/components/ui/icons';
import { formatLocalizedText, type LocalizedText } from '@/i18n/localizedText';
import {
  canConfirmCredentialHistoryItem,
  canRestoreCredentialHistoryItem,
  canRevokeCredentialHistoryItem,
  isCredentialHistoryConflictLocked,
  resolveCredentialHistoryItemStateTone,
  resolveCredentialHistoryReasonKey,
  resolveCredentialHistoryStateKey,
  resolveCredentialHistoryWaitingReason,
  type CredentialHistoryBadgeTone,
  type CredentialHistoryDisplayMode,
  type CredentialHistoryItem,
  type CredentialHistoryStatus,
} from '@/services/api/credentialHistory';
import { useAuthStore } from '@/stores/useAuthStore';
import {
  usePluginCatalogStore,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import { useThemeStore } from '@/stores/useThemeStore';
import { formatDateTime, formatNumber } from '@/utils/format';
import { formatCompactNumber } from '@/utils/usage';
import type { CredentialHistoryPendingAction } from '../hooks/useCredentialHistory';
import {
  buildHistoryFilterTabs,
  buildHistoryProviderOptions,
  filterHistoryItemsByScope,
  isHistoryLinkedState,
  resolveHistoryItemFilterGroup,
  resolveHistoryItemIdentity,
  resolveHistoryProviderDisplay,
  sanitizeHistoryMetric,
  sortCredentialHistoryItems,
  type HistoryFilterGroup,
} from './credentialHistoryModel';
import { CredentialHistoryToolbar } from './CredentialHistoryToolbar';
import styles from './CredentialHistoryPanel.module.scss';

type HistoryActionKind = 'confirm' | 'revoke' | 'restore';

const DEFAULT_PAGE_SIZE = 20;
const PAGE_SIZE_OPTIONS = [10, 20, 50] as const;

export type CredentialHistoryConfirmOptions = {
  title: string;
  message: ReactNode;
  confirmText: string;
  cancelText: string;
  variant: 'primary' | 'danger' | 'secondary';
  onConfirm: () => void | Promise<void>;
};

export type CredentialHistoryPanelProps = {
  status: CredentialHistoryStatus | null;
  loading: boolean;
  loadError: LocalizedText | null;
  actionError: LocalizedText | null;
  pendingAction: CredentialHistoryPendingAction | null;
  unavailable?: boolean;
  displayMode?: CredentialHistoryDisplayMode;
  showToolbar?: boolean;
  searchQuery?: string;
  onSearchQueryChange?: (next: string) => void;
  providerFilter?: string;
  onProviderFilterChange?: (next: string) => void;
  filterGroup?: HistoryFilterGroup;
  onFilterGroupChange?: (next: HistoryFilterGroup) => void;
  onResetFilters?: () => void;
  locale: string;
  t: TFunction;
  onRefresh: () => void | Promise<void>;
  onConfirm: (item: CredentialHistoryItem) => void | Promise<boolean>;
  onRevoke: (item: CredentialHistoryItem) => void | Promise<boolean>;
  onRestore: (item: CredentialHistoryItem) => void | Promise<boolean>;
  onShowConfirmation: (options: CredentialHistoryConfirmOptions) => void;
};

const toneClassName = (tone: CredentialHistoryBadgeTone): string => {
  switch (tone) {
    case 'success':
      return 'is-success';
    case 'warning':
      return 'is-warning';
    case 'danger':
      return 'is-danger';
    case 'info':
      return 'is-info';
    default:
      return '';
  }
};

const formatTimestampRange = (firstMs: number, lastMs: number, locale: string): string => {
  const validFirst = Number.isFinite(firstMs) && firstMs > 0;
  const validLast = Number.isFinite(lastMs) && lastMs > 0;
  if (!validFirst && !validLast) return '—';
  if (validFirst && !validLast) return formatDateTime(new Date(firstMs), locale);
  if (!validFirst && validLast) return formatDateTime(new Date(lastMs), locale);

  const [startMs, endMs] = firstMs <= lastMs ? [firstMs, lastMs] : [lastMs, firstMs];
  const startDate = new Date(startMs);
  const endDate = new Date(endMs);
  if (startMs === endMs) return formatDateTime(startDate, locale);

  const sameLocalDay =
    startDate.getFullYear() === endDate.getFullYear() &&
    startDate.getMonth() === endDate.getMonth() &&
    startDate.getDate() === endDate.getDate();

  if (sameLocalDay) {
    const resolvedLocale = locale?.trim() || undefined;
    const endTime = endDate.toLocaleTimeString(resolvedLocale, {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
    return `${formatDateTime(startDate, locale)} — ${endTime}`;
  }

  return `${formatDateTime(startDate, locale)} — ${formatDateTime(endDate, locale)}`;
};

const formatCombinedTimestampRange = (item: CredentialHistoryItem, locale: string): string => {
  const timestamps = [item.oldFirstMs, item.oldLastMs, item.newFirstMs, item.newLastMs].filter(
    (ms) => Number.isFinite(ms) && ms > 0
  );
  if (timestamps.length === 0) return '—';
  return formatTimestampRange(Math.min(...timestamps), Math.max(...timestamps), locale);
};

type HistoryErrorNoticeProps = {
  tone: 'warning' | 'danger';
  testId: string;
  retryTestId: string;
  message: string;
  retryLabel: string;
  disabled: boolean;
  onRetry: () => void;
};

function HistoryErrorNotice({
  tone,
  testId,
  retryTestId,
  message,
  retryLabel,
  disabled,
  onRetry,
}: HistoryErrorNoticeProps) {
  return (
    <div
      className={`${styles.statusNotice} ${
        tone === 'danger' ? styles.statusNoticeDanger : styles.statusNoticeWarning
      }`}
      role="alert"
      data-testid={testId}
    >
      <span className={styles.statusNoticeLead}>
        <IconTriangleAlert size={14} className={styles.noticeIcon} aria-hidden="true" />
        <span className={styles.statusNoticeText}>{message}</span>
      </span>
      <Button
        type="button"
        variant="secondary"
        size="xs"
        disabled={disabled}
        onClick={onRetry}
        data-testid={retryTestId}
      >
        {retryLabel}
      </Button>
    </div>
  );
}

type HistorySegmentRowProps = {
  label: string;
  indexText: string;
  callsLabel: string;
  tokensLabel: string;
  callsText: string;
  tokens: number;
  tokensCompact: string;
  tokensExact: string;
  windowText: string;
  isTotal?: boolean;
};

function HistorySegmentRow({
  label,
  indexText,
  callsLabel,
  tokensLabel,
  callsText,
  tokens,
  tokensCompact,
  tokensExact,
  windowText,
  isTotal = false,
}: HistorySegmentRowProps) {
  return (
    <div className={isTotal ? `${styles.segmentRow} ${styles.segmentRowTotal}` : styles.segmentRow}>
      <span className={isTotal ? styles.segmentNameTotal : styles.segmentName}>{label}</span>
      <span
        className={isTotal ? styles.segmentMergedLabel : styles.segmentIndex}
        title={isTotal ? undefined : indexText}
      >
        {indexText}
      </span>
      <span
        className={
          isTotal ? `${styles.segmentMetric} ${styles.segmentMetricTotal}` : styles.segmentMetric
        }
      >
        <span className={styles.mobileSegmentLabel}>{callsLabel}</span>
        {isTotal ? <strong>{callsText}</strong> : <span>{callsText}</span>}
      </span>
      <span
        className={
          isTotal ? `${styles.segmentMetric} ${styles.segmentMetricTotal}` : styles.segmentMetric
        }
        title={tokensExact}
      >
        <span className={styles.mobileSegmentLabel}>{tokensLabel}</span>
        <span className={styles.segmentTokensValue}>
          {isTotal ? <strong>{tokensCompact}</strong> : <span>{tokensCompact}</span>}
          {tokens >= 1_000 ? <span className={styles.exactTokenNote}>{tokensExact}</span> : null}
        </span>
      </span>
      <span className={styles.segmentWindow}>{windowText}</span>
    </div>
  );
}

export function CredentialHistoryPanel({
  status,
  loading,
  loadError,
  actionError,
  pendingAction,
  unavailable = false,
  displayMode = 'masked',
  showToolbar = true,
  searchQuery: controlledSearchQuery,
  onSearchQueryChange,
  providerFilter: controlledProviderFilter,
  onProviderFilterChange,
  filterGroup: controlledFilterGroup,
  onFilterGroupChange,
  onResetFilters,
  locale,
  t,
  onRefresh,
  onConfirm,
  onRevoke,
  onRestore,
  onShowConfirmation,
}: CredentialHistoryPanelProps) {
  const [expandedRowIds, setExpandedRowIds] = useState<Record<string, true>>({});
  const [internalFilterGroup, setInternalFilterGroup] = useState<HistoryFilterGroup>('all');
  const [internalProviderFilter, setInternalProviderFilter] = useState<string>('all');
  const [internalSearchQuery, setInternalSearchQuery] = useState<string>('');
  const [pageSize, setPageSize] = useState<number>(DEFAULT_PAGE_SIZE);
  const [currentPage, setCurrentPage] = useState<number>(1);

  const filterGroup = controlledFilterGroup ?? internalFilterGroup;
  const providerFilter = controlledProviderFilter ?? internalProviderFilter;
  const searchQuery = controlledSearchQuery ?? internalSearchQuery;

  const filtersKey = JSON.stringify([filterGroup, providerFilter, searchQuery]);
  const [previousFiltersKey, setPreviousFiltersKey] = useState(filtersKey);
  if (previousFiltersKey !== filtersKey) {
    setPreviousFiltersKey(filtersKey);
    setCurrentPage(1);
  }

  const setFilterGroup = (next: HistoryFilterGroup) => {
    if (onFilterGroupChange) {
      onFilterGroupChange(next);
    } else {
      setInternalFilterGroup(next);
    }
    setCurrentPage(1);
  };

  const setProviderFilter = (next: string) => {
    if (onProviderFilterChange) {
      onProviderFilterChange(next);
    } else {
      setInternalProviderFilter(next);
    }
    setCurrentPage(1);
  };

  const setSearchQuery = (next: string) => {
    if (onSearchQueryChange) {
      onSearchQueryChange(next);
    } else {
      setInternalSearchQuery(next);
    }
    setCurrentPage(1);
  };

  const resolvedTheme = useThemeStore((state) => state.resolvedTheme);
  const apiBase = useAuthStore((state) => state.apiBase);
  const pluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const plugins = usePluginCatalogStore((state) => state.plugins);
  const manifestsByPluginId = usePluginCatalogStore((state) => state.manifestsByPluginId);

  const pluginCatalog = useMemo<PluginCatalogSelectorState>(
    () => ({ pluginsEnabled, plugins, manifestsByPluginId }),
    [manifestsByPluginId, plugins, pluginsEnabled]
  );

  const items = useMemo(
    () => (unavailable ? [] : sortCredentialHistoryItems(status?.items ?? [])),
    [status?.items, unavailable]
  );

  const providerOptions = useMemo(
    () =>
      buildHistoryProviderOptions({
        items,
        providerFilter,
        resolvedTheme,
        locale,
        pluginCatalog,
        apiBase,
        t,
      }),
    [apiBase, items, locale, pluginCatalog, providerFilter, resolvedTheme, t]
  );

  const scopedItems = useMemo(
    () =>
      filterHistoryItemsByScope({
        items,
        providerFilter,
        searchQuery,
        displayMode,
      }),
    [displayMode, items, providerFilter, searchQuery]
  );

  const filterTabs = useMemo(
    () =>
      buildHistoryFilterTabs({
        items,
        scopedItems,
        filterGroup,
        t,
      }),
    [filterGroup, items, scopedItems, t]
  );

  const filteredItems = useMemo(() => {
    if (filterGroup === 'all') return scopedItems;
    return scopedItems.filter((item) => resolveHistoryItemFilterGroup(item) === filterGroup);
  }, [filterGroup, scopedItems]);

  const totalCount = filteredItems.length;
  const totalPages = Math.max(1, Math.ceil(totalCount / pageSize));
  const safeCurrentPage = Math.min(Math.max(1, currentPage), totalPages);
  const startIndex = (safeCurrentPage - 1) * pageSize;
  const paginatedItems = useMemo(
    () => filteredItems.slice(startIndex, startIndex + pageSize),
    [filteredItems, pageSize, startIndex]
  );
  const startItem = totalCount === 0 ? 0 : startIndex + 1;
  const endItem = totalCount === 0 ? 0 : Math.min(startIndex + pageSize, totalCount);

  if (currentPage !== safeCurrentPage) {
    setCurrentPage(safeCurrentPage);
  }

  const isMutating = pendingAction !== null;
  const isInitialLoading = !unavailable && loading && !status && !loadError;
  const isLoadErrorOnly = !unavailable && Boolean(loadError && !status);
  const isIdleEmpty =
    !unavailable &&
    !isInitialLoading &&
    !isLoadErrorOnly &&
    status?.state === 'idle' &&
    items.length === 0;
  const isEmptyTrue =
    !unavailable && !isInitialLoading && !isLoadErrorOnly && !isIdleEmpty && items.length === 0;
  const isEmptyFiltered =
    !unavailable &&
    !isInitialLoading &&
    !isLoadErrorOnly &&
    items.length > 0 &&
    filteredItems.length === 0;

  const resetFilters = () => {
    if (onResetFilters) {
      onResetFilters();
    } else {
      setInternalFilterGroup('all');
      setInternalProviderFilter('all');
      setInternalSearchQuery('');
    }
    setCurrentPage(1);
  };

  const toggleRow = (id: string) => {
    setExpandedRowIds((prev) => {
      if (prev[id]) {
        const next = { ...prev };
        delete next[id];
        return next;
      }
      return { ...prev, [id]: true };
    });
  };

  const buildDialogMessage = (bodyKey: string, item: CredentialHistoryItem): ReactNode => {
    const providerDisplay = resolveHistoryProviderDisplay(
      item.provider,
      resolvedTheme,
      locale,
      pluginCatalog,
      apiBase
    );
    const identity = resolveHistoryItemIdentity(item, 'masked');
    return (
      <div className={styles.dialogBody}>
        <p className={styles.dialogPrompt}>{t(bodyKey)}</p>
        <dl className={styles.dialogTarget}>
          <div className={styles.dialogTargetRow}>
            <dt className={styles.dialogTargetLabel}>
              {t('monitoring.credential_history.detail_provider')}
            </dt>
            <dd className={styles.dialogTargetValue}>{providerDisplay.label}</dd>
          </div>
          <div className={styles.dialogTargetRow}>
            <dt className={styles.dialogTargetLabel}>
              {t('monitoring.credential_history.detail_account')}
            </dt>
            <dd className={`${styles.dialogTargetValue} ${styles.monoValue}`}>
              {identity.account || '—'}
            </dd>
          </div>
          <div className={styles.dialogTargetRow}>
            <dt className={styles.dialogTargetLabel}>
              {t('monitoring.credential_history.segment_index_header')}
            </dt>
            <dd className={`${styles.dialogTargetValue} ${styles.monoValue}`}>
              {identity.oldIndex || '—'} → {identity.newIndex || '—'}
            </dd>
          </div>
        </dl>
        <p className={styles.dialogScopeNote}>
          {t('monitoring.credential_history.dialog_scope_note')}
        </p>
      </div>
    );
  };

  const openActionDialog = (kind: HistoryActionKind, item: CredentialHistoryItem) => {
    const allowed =
      kind === 'confirm'
        ? canConfirmCredentialHistoryItem(item)
        : kind === 'revoke'
          ? canRevokeCredentialHistoryItem(item)
          : canRestoreCredentialHistoryItem(item);
    if (!allowed) return;
    const handler = kind === 'confirm' ? onConfirm : kind === 'revoke' ? onRevoke : onRestore;
    onShowConfirmation({
      title: t(`monitoring.credential_history.dialog_${kind}_title`),
      message: buildDialogMessage(`monitoring.credential_history.dialog_${kind}_body`, item),
      confirmText: t(`monitoring.credential_history.dialog_${kind}_submit`),
      cancelText: t('monitoring.credential_history.action_cancel'),
      variant: kind === 'revoke' ? 'danger' : 'primary',
      onConfirm: () => {
        void handler(item);
      },
    });
  };

  const waitingReason = resolveCredentialHistoryWaitingReason(status);
  const scanSummary = status?.summary;
  const deferredAwaitingUsageCount = useMemo(
    () =>
      items.filter((item) => item.state === 'deferred' && item.reason === 'awaiting_new_usage')
        .length,
    [items]
  );

  const scopeSummaryText = useMemo(() => {
    if (waitingReason === 'awaiting_new_usage') {
      const waitingCount =
        scanSummary && scanSummary.waitingUsageFiles > 0
          ? scanSummary.waitingUsageFiles
          : deferredAwaitingUsageCount;
      if (scanSummary && scanSummary.totalFiles > 0 && waitingCount > 0) {
        return t('monitoring.credential_history.waiting_new_usage_with_total_summary', {
          total: scanSummary.totalFiles,
          waiting: waitingCount,
        });
      }
      if (waitingCount > 0) {
        return t('monitoring.credential_history.waiting_new_usage_summary', {
          count: waitingCount,
        });
      }
    }
    if (status?.state === 'complete' && scanSummary && scanSummary.totalFiles > 0) {
      return t('monitoring.credential_history.complete_with_total_summary', {
        total: scanSummary.totalFiles,
      });
    }
    return t('monitoring.credential_history.scope_note');
  }, [deferredAwaitingUsageCount, scanSummary, status?.state, t, waitingReason]);

  const scanningNoticeText = useMemo(() => {
    if (scanSummary && scanSummary.totalFiles > 0) {
      return t('monitoring.credential_history.scanning_progress_summary', {
        completed: scanSummary.completedFiles + scanSummary.waitingUsageFiles,
        total: scanSummary.totalFiles,
      });
    }
    if (scanSummary?.discovering) {
      return t('monitoring.credential_history.scanning_discovering_summary');
    }
    return t('monitoring.credential_history.scanning_summary');
  }, [scanSummary, t]);

  const upgradeWaitingNoticeText = useMemo(() => {
    if (waitingReason !== 'upgrade_verification') {
      return t('monitoring.credential_history.waiting_unspecified_summary');
    }
    if (status?.gateReason === 'backfill_incomplete') {
      return t('monitoring.credential_history.waiting_backfill_summary');
    }
    if (status?.gateReason === 'upgrade_incomplete') {
      return t('monitoring.credential_history.waiting_upgrade_summary');
    }
    return t('monitoring.credential_history.waiting_summary');
  }, [status?.gateReason, t, waitingReason]);

  const runNotice =
    status?.state === 'failed'
      ? {
          className: `${styles.statusNotice} ${styles.statusNoticeDanger}`,
          testId: 'credential-history-run-failed',
          live: undefined as 'polite' | undefined,
          text: t('monitoring.credential_history.failed_summary'),
          isAlert: true,
        }
      : status?.state === 'scanning'
        ? {
            className: `${styles.statusNotice} ${styles.statusNoticeInfo}`,
            testId: 'credential-history-run-status',
            live: 'polite' as const,
            text: scanningNoticeText,
            isAlert: false,
          }
        : status?.state === 'waiting' && waitingReason !== 'awaiting_new_usage'
          ? {
              className: `${styles.statusNotice} ${styles.statusNoticeInfo}`,
              testId: 'credential-history-run-status',
              live: 'polite' as const,
              text: upgradeWaitingNoticeText,
              isAlert: false,
            }
          : null;
  const paginationInfoText =
    totalCount > 0
      ? t('monitoring.pagination_info', {
          current: safeCurrentPage,
          total: totalPages,
          start: startItem,
          end: endItem,
          count: totalCount,
        })
      : '';

  const pageSizeLabel = t('monitoring.page_size_label');

  if (unavailable) {
    return (
      <WorkspaceListPanel
        as="section"
        showHeader={false}
        className={styles.panel}
        testId="credential-history-panel"
        empty
        emptyFallback={
          <div className={styles.emptyWrap} data-testid="credential-history-unavailable">
            <EmptyState
              variant="canvas"
              title={t('monitoring.credential_history.unavailable_title')}
              description={t('monitoring.credential_history.unavailable_description')}
            />
          </div>
        }
      >
        {null}
      </WorkspaceListPanel>
    );
  }

  return (
    <WorkspaceListPanel
      as="section"
      showHeader={false}
      className={styles.panel}
      testId="credential-history-panel"
      loading={isInitialLoading}
      loadingFallback={
        <WorkspaceTableSkeleton
          rows={6}
          columns={5}
          testId="credential-history-loading-skeleton"
          label={t('common.loading')}
        />
      }
      empty={isEmptyTrue || isIdleEmpty || isEmptyFiltered}
      emptyFallback={
        isEmptyFiltered ? (
          <div className={styles.emptyWrap} data-testid="credential-history-filter-empty">
            <EmptyState
              variant="canvas"
              title={t('monitoring.credential_history.filter_empty_title')}
              description={t('monitoring.credential_history.filter_empty_description')}
              action={
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  onClick={resetFilters}
                  data-testid="credential-history-filter-reset"
                >
                  {t('monitoring.credential_history.filter_empty_action')}
                </Button>
              }
            />
          </div>
        ) : isIdleEmpty ? (
          <div className={styles.emptyWrap} data-testid="credential-history-idle-empty">
            <EmptyState
              variant="canvas"
              title={t('monitoring.credential_history.idle_empty_title')}
              description={t('monitoring.credential_history.idle_empty_description')}
            />
          </div>
        ) : (
          <div className={styles.emptyWrap} data-testid="credential-history-empty">
            <EmptyState
              variant="canvas"
              title={t('monitoring.credential_history.empty_title')}
              description={t('monitoring.credential_history.empty_description')}
            />
          </div>
        )
      }
      banner={
        <>
          {showToolbar ? (
            <div className={styles.panelToolbar}>
              <CredentialHistoryToolbar
                searchQuery={searchQuery}
                onSearchChange={setSearchQuery}
                providerFilter={providerFilter}
                providerOptions={providerOptions}
                onProviderChange={setProviderFilter}
                filterGroup={filterGroup}
                filterTabs={filterTabs}
                onFilterGroupChange={setFilterGroup}
                disabled={isInitialLoading}
                t={t}
              />
              <p className={styles.scopeNote} data-testid="credential-history-scope-note">
                <IconInfo size={13} className={styles.scopeNoteIcon} aria-hidden="true" />
                <span>{scopeSummaryText}</span>
              </p>
            </div>
          ) : (
            <div className={styles.scopeBar} data-testid="credential-history-scope-note">
              <IconInfo size={13} className={styles.scopeNoteIcon} aria-hidden="true" />
              <span>{scopeSummaryText}</span>
            </div>
          )}

          {actionError ? (
            <HistoryErrorNotice
              tone="warning"
              testId="credential-history-action-error"
              retryTestId="credential-history-action-retry"
              message={formatLocalizedText(actionError, t)}
              retryLabel={t('monitoring.credential_history.action_retry')}
              disabled={loading || isMutating}
              onRetry={() => void onRefresh()}
            />
          ) : null}

          {loadError ? (
            <HistoryErrorNotice
              tone="danger"
              testId="credential-history-load-error"
              retryTestId="credential-history-load-retry"
              message={formatLocalizedText(loadError, t)}
              retryLabel={t('monitoring.credential_history.action_retry')}
              disabled={loading || isMutating}
              onRetry={() => void onRefresh()}
            />
          ) : null}

          {runNotice ? (
            <div
              className={runNotice.className}
              role={runNotice.isAlert ? 'alert' : 'status'}
              aria-live={runNotice.live}
              data-testid={runNotice.testId}
            >
              <span className={styles.statusNoticeLead}>
                {runNotice.isAlert ? (
                  <IconTriangleAlert size={14} className={styles.noticeIcon} aria-hidden="true" />
                ) : (
                  <IconInfo size={14} className={styles.noticeIcon} aria-hidden="true" />
                )}
                <span className={styles.statusNoticeText}>{runNotice.text}</span>
              </span>
            </div>
          ) : null}
        </>
      }
      footer={
        <PaginationFooter
          variant="flush"
          showPageJump={false}
          className={styles.paginationFooterSlot}
          currentPage={safeCurrentPage}
          totalPages={totalPages}
          infoText={paginationInfoText}
          pageSize={pageSize}
          pageSizeOptions={PAGE_SIZE_OPTIONS}
          pageSizeLabel={pageSizeLabel}
          pageSizeTitle={pageSizeLabel}
          pageSizeAriaLabel={pageSizeLabel}
          formatPageSizeOption={(size) => t('monitoring.page_size_option', { count: size })}
          prevLabel={t('monitoring.pagination_prev')}
          nextLabel={t('monitoring.pagination_next')}
          disabled={isInitialLoading}
          onPageChange={(nextPage) => setCurrentPage(nextPage)}
          onPageSizeChange={(nextSize) => {
            setPageSize(nextSize);
            setCurrentPage(1);
          }}
          testIds={{
            root: 'credential-history-pagination',
            info: 'credential-history-pagination-info',
            prev: 'credential-history-pagination-prev',
            next: 'credential-history-pagination-next',
          }}
        />
      }
    >
      {paginatedItems.length > 0 ? (
        <div className={styles.tableSurface} data-testid="credential-history-list">
          <div className={styles.tableHeader}>
            <span>{t('monitoring.credential_history.col_account')}</span>
            <span>{t('monitoring.credential_history.col_status')}</span>
            <span className={styles.alignRight}>
              {t('monitoring.credential_history.col_calls')}
            </span>
            <span className={styles.alignRight}>
              {t('monitoring.credential_history.col_tokens')}
            </span>
            <span className={styles.alignRight}>
              {t('monitoring.credential_history.col_action')}
            </span>
          </div>

          {paginatedItems.map((item) => {
            const rowExpanded = Boolean(expandedRowIds[item.id]);
            const detailId = `credential-history-detail-${item.id}`;
            const itemTone = resolveCredentialHistoryItemStateTone(item.state);
            const linked = isHistoryLinkedState(item.state);
            const conflictLocked = isCredentialHistoryConflictLocked(item);
            const isRoutineDeferred =
              item.state === 'deferred' && item.reason === 'awaiting_new_usage';
            const rowPending = pendingAction?.id === item.id;
            const reasonLabel = t(resolveCredentialHistoryReasonKey(item.reason));
            const providerDisplay = resolveHistoryProviderDisplay(
              item.provider,
              resolvedTheme,
              locale,
              pluginCatalog,
              apiBase
            );
            const identity = resolveHistoryItemIdentity(item, displayMode);

            const oldCalls = sanitizeHistoryMetric(item.oldCalls);
            const newCalls = sanitizeHistoryMetric(item.newCalls);
            const totalCalls = oldCalls + newCalls;
            const oldTokens = sanitizeHistoryMetric(item.oldTokens);
            const newTokens = sanitizeHistoryMetric(item.newTokens);
            const totalTokens = oldTokens + newTokens;

            const oldCallsText = formatNumber(oldCalls, locale);
            const newCallsText = formatNumber(newCalls, locale);
            const totalCallsText = formatNumber(totalCalls, locale);

            const oldTokensCompact = formatCompactNumber(oldTokens);
            const newTokensCompact = formatCompactNumber(newTokens);
            const totalTokensCompact = formatCompactNumber(totalTokens);

            const oldTokensExact = formatNumber(oldTokens, locale);
            const newTokensExact = formatNumber(newTokens, locale);
            const totalTokensExact = formatNumber(totalTokens, locale);

            const linkedTokensTitle = t(
              'monitoring.credential_history.row_tokens_linked_breakdown',
              {
                oldTokens: oldTokensExact,
                newTokens: newTokensExact,
              }
            );
            const unlinkedLegacyTokensTitle = t(
              'monitoring.credential_history.row_unlinked_legacy_value',
              { value: oldTokensExact }
            );
            const unlinkedCurrentTokensTitle = t(
              'monitoring.credential_history.row_unlinked_current_value',
              { value: newTokensExact }
            );

            const actionButtons: Array<{
              kind: HistoryActionKind;
              variant: 'primary' | 'secondary';
            }> = [];
            if (canConfirmCredentialHistoryItem(item)) {
              actionButtons.push({ kind: 'confirm', variant: 'primary' });
            }
            if (canRevokeCredentialHistoryItem(item)) {
              actionButtons.push({ kind: 'revoke', variant: 'secondary' });
            }
            if (canRestoreCredentialHistoryItem(item)) {
              actionButtons.push({ kind: 'restore', variant: 'secondary' });
            }
            const hasAction = conflictLocked || actionButtons.length > 0;
            const callsColLabel = t('monitoring.credential_history.col_calls');
            const tokensColLabel = t('monitoring.credential_history.col_tokens');
            const segmentIndexHeaderLabel = t('monitoring.credential_history.segment_index_header');

            return (
              <div
                key={item.id}
                className={rowExpanded ? `${styles.row} ${styles.rowExpanded}` : styles.row}
                data-testid={`credential-history-row-${item.id}`}
                data-state={item.state}
              >
                <div className={styles.rowMain}>
                  <div className={styles.colAccount}>
                    <button
                      type="button"
                      className={styles.rowExpandButton}
                      aria-expanded={rowExpanded}
                      aria-controls={detailId}
                      aria-label={t(
                        rowExpanded
                          ? 'monitoring.credential_history.action_row_collapse'
                          : 'monitoring.credential_history.action_row_expand'
                      )}
                      onClick={() => toggleRow(item.id)}
                      data-testid={`credential-history-expand-${item.id}`}
                    >
                      {rowExpanded ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />}
                    </button>

                    <span
                      className={
                        providerDisplay.icon
                          ? styles.providerIconSlot
                          : `${styles.providerIconSlot} ${styles.providerIconFallback}`
                      }
                      aria-hidden="true"
                    >
                      {providerDisplay.icon ? (
                        <img src={providerDisplay.icon} alt="" className={styles.providerIcon} />
                      ) : (
                        <IconKey size={13} />
                      )}
                    </span>

                    <div className={styles.identityStack}>
                      <div className={styles.identityPrimaryLine}>
                        <span
                          className={
                            identity.isAccountMasked
                              ? styles.accountName
                              : `${styles.accountName} ${styles.fullAccountName}`
                          }
                          title={identity.account || undefined}
                        >
                          {identity.account || '—'}
                        </span>
                        <span className={styles.identitySeparator} aria-hidden="true">
                          ·
                        </span>
                        <span className={styles.providerName}>{providerDisplay.label}</span>
                      </div>
                      <div
                        className={styles.indexPath}
                        title={`${identity.oldIndex || '—'} → ${identity.newIndex || '—'}`}
                      >
                        <span className={styles.indexToken}>{identity.oldIndex || '—'}</span>
                        <span className={styles.indexArrow} aria-hidden="true">
                          →
                        </span>
                        <span className={styles.indexToken}>{identity.newIndex || '—'}</span>
                      </div>
                    </div>
                  </div>

                  <div className={styles.colStatus}>
                    <span
                      className={`status-pill ${toneClassName(itemTone)} ${styles.stateBadge}`}
                      title={isRoutineDeferred ? reasonLabel : undefined}
                    >
                      <span
                        className={`status-dot ${toneClassName(itemTone)}`}
                        aria-hidden="true"
                      />
                      {t(
                        isRoutineDeferred
                          ? 'monitoring.credential_history.state_awaiting_usage'
                          : resolveCredentialHistoryStateKey(item.state)
                      )}
                    </span>
                    {!isRoutineDeferred ? (
                      <span className={styles.reasonSummary} title={reasonLabel}>
                        {reasonLabel}
                      </span>
                    ) : null}
                  </div>

                  <div className={styles.colCalls}>
                    <span className={styles.mobileMetricLabel}>{callsColLabel}</span>
                    {linked ? (
                      <>
                        <span className={styles.metricPrimaryLine}>
                          <span className={styles.metricPrefix}>
                            {t('monitoring.credential_history.segment_total')}
                          </span>
                          <strong className={styles.metricValue}>{totalCallsText}</strong>
                        </span>
                        <span className={styles.metricBreakdown}>
                          {t('monitoring.credential_history.row_calls_linked_breakdown', {
                            oldCalls: oldCallsText,
                            newCalls: newCallsText,
                          })}
                        </span>
                      </>
                    ) : (
                      <>
                        <span className={styles.metricUnlinked}>
                          {t('monitoring.credential_history.row_unlinked_legacy_value', {
                            value: oldCallsText,
                          })}
                        </span>
                        <span className={styles.metricBreakdown}>
                          {t('monitoring.credential_history.row_unlinked_current_value', {
                            value: newCallsText,
                          })}
                        </span>
                      </>
                    )}
                  </div>

                  <div className={styles.colTokens}>
                    <span className={styles.mobileMetricLabel}>{tokensColLabel}</span>
                    {linked ? (
                      <>
                        <strong className={styles.metricValue} title={totalTokensExact}>
                          {totalTokensCompact}
                        </strong>
                        <span className={styles.metricBreakdown} title={linkedTokensTitle}>
                          {t('monitoring.credential_history.row_tokens_linked_breakdown', {
                            oldTokens: oldTokensCompact,
                            newTokens: newTokensCompact,
                          })}
                        </span>
                      </>
                    ) : (
                      <>
                        <span className={styles.metricUnlinked} title={unlinkedLegacyTokensTitle}>
                          {t('monitoring.credential_history.row_unlinked_legacy_value', {
                            value: oldTokensCompact,
                          })}
                        </span>
                        <span className={styles.metricBreakdown} title={unlinkedCurrentTokensTitle}>
                          {t('monitoring.credential_history.row_unlinked_current_value', {
                            value: newTokensCompact,
                          })}
                        </span>
                      </>
                    )}
                  </div>

                  <div
                    className={
                      hasAction ? styles.colAction : `${styles.colAction} ${styles.colActionEmpty}`
                    }
                  >
                    {conflictLocked ? (
                      <span
                        className={styles.lockedNote}
                        data-testid={`credential-history-locked-${item.id}`}
                      >
                        <IconBan size={13} aria-hidden="true" />
                        <span>{t('monitoring.credential_history.conflict_locked')}</span>
                      </span>
                    ) : null}
                    {actionButtons.map(({ kind, variant }) => (
                      <Button
                        key={kind}
                        type="button"
                        variant={variant}
                        size="xs"
                        loading={rowPending && pendingAction?.kind === kind}
                        disabled={isMutating}
                        onClick={() => openActionDialog(kind, item)}
                        data-testid={`credential-history-${kind}-${item.id}`}
                      >
                        {t(`monitoring.credential_history.action_${kind}`)}
                      </Button>
                    ))}
                    {!hasAction ? (
                      <span className={styles.actionPlaceholder} aria-hidden="true">
                        —
                      </span>
                    ) : null}
                  </div>
                </div>

                {rowExpanded ? (
                  <div
                    id={detailId}
                    className={styles.rowDetail}
                    data-testid={`credential-history-detail-${item.id}`}
                  >
                    <div className={styles.segmentTable}>
                      <div className={styles.segmentHeaderRow}>
                        <span>{t('monitoring.credential_history.segment_header')}</span>
                        <span>{segmentIndexHeaderLabel}</span>
                        <span className={styles.alignRight}>{callsColLabel}</span>
                        <span className={styles.alignRight}>{tokensColLabel}</span>
                        <span className={styles.segmentWindowHeader}>
                          {t('monitoring.credential_history.segment_window_header')}
                        </span>
                      </div>

                      <HistorySegmentRow
                        label={t('monitoring.credential_history.segment_legacy')}
                        indexText={identity.oldIndex || '—'}
                        callsLabel={callsColLabel}
                        tokensLabel={tokensColLabel}
                        callsText={oldCallsText}
                        tokens={oldTokens}
                        tokensCompact={oldTokensCompact}
                        tokensExact={oldTokensExact}
                        windowText={formatTimestampRange(item.oldFirstMs, item.oldLastMs, locale)}
                      />

                      <HistorySegmentRow
                        label={t('monitoring.credential_history.segment_current')}
                        indexText={identity.newIndex || '—'}
                        callsLabel={callsColLabel}
                        tokensLabel={tokensColLabel}
                        callsText={newCallsText}
                        tokens={newTokens}
                        tokensCompact={newTokensCompact}
                        tokensExact={newTokensExact}
                        windowText={formatTimestampRange(item.newFirstMs, item.newLastMs, locale)}
                      />

                      {linked ? (
                        <HistorySegmentRow
                          label={t('monitoring.credential_history.segment_total')}
                          indexText={t('monitoring.credential_history.segment_merged_label')}
                          callsLabel={callsColLabel}
                          tokensLabel={tokensColLabel}
                          callsText={totalCallsText}
                          tokens={totalTokens}
                          tokensCompact={totalTokensCompact}
                          tokensExact={totalTokensExact}
                          windowText={formatCombinedTimestampRange(item, locale)}
                          isTotal
                        />
                      ) : null}
                    </div>

                    {conflictLocked || !linked ? (
                      <div className={styles.detailFooter}>
                        {conflictLocked ? (
                          <div className={styles.conflictHint}>
                            <IconBan size={13} aria-hidden="true" />
                            <span>{t('monitoring.credential_history.conflict_detail_hint')}</span>
                          </div>
                        ) : isRoutineDeferred ? (
                          <div className={styles.unlinkedHint}>
                            {t('monitoring.credential_history.deferred_detail_hint')}
                          </div>
                        ) : (
                          <div className={styles.unlinkedHint}>
                            {t('monitoring.credential_history.unlinked_detail_hint')}
                          </div>
                        )}
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      ) : null}
    </WorkspaceListPanel>
  );
}
