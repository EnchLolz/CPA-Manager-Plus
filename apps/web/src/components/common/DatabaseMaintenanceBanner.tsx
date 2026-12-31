import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useInRouterContext, useLocation } from 'react-router-dom';
import { Button } from '@/components/ui/Button';
import { IconChevronDown, IconChevronUp, IconX } from '@/components/ui/icons';
import { isHistoricalBackfillActive, normalizeHistoricalBackfillPercent } from '@/services/api/historicalBackfill';
import { formatFileSize } from '@/utils/format';
import { DatabaseMaintenanceOfflineSteps } from './DatabaseMaintenanceOfflineSteps';
import {
  formatMaintenanceCount,
  getDatabaseMaintenanceProgressPercent,
  isDatabaseMaintenanceExecutionActive,
  normalizeMaintenanceCount,
  resolveDatabaseMaintenanceErrorLabel,
  resolveDatabaseMaintenanceReasonLabel,
  shouldSuppressMaintenanceBannerForRoute,
  useDatabaseMaintenance,
} from './useDatabaseMaintenance';
import styles from './DatabaseMaintenanceBanner.module.scss';

function DatabaseMaintenanceBannerBody({
  pathname,
  hash,
}: {
  pathname: string;
  hash: string;
}) {
  const { t, i18n } = useTranslation();
  const {
    status,
    actionPending = false,
    actionError = '',
    actionErrorCode = '',
    bannerCollapsed = false,
    canControl = false,
    setBannerCollapsed,
    runMaintenance,
    cancelMaintenance,
  } = useDatabaseMaintenance();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [confirmingGap, setConfirmingGap] = useState(false);
  const backfillTitleId = useId();
  const progressTitleId = useId();

  const maintenance = status?.databaseMaintenance;
  const execution = maintenance?.execution;
  const backfill = status?.historicalBackfill;
  const showBackfill = Boolean(backfill && backfill.status !== 'completed');
  const percent = normalizeHistoricalBackfillPercent(backfill);
  const progressText = backfill
    ? t('database_maintenance.backfill_progress', {
        copied: formatMaintenanceCount(backfill.copiedEvents, i18n.language),
        total: formatMaintenanceCount(backfill.totalEvents, i18n.language),
        percent: percent.toLocaleString(i18n.language, { maximumFractionDigits: 1 }),
      })
    : '';

  const suppressedByRoute = shouldSuppressMaintenanceBannerForRoute(maintenance, pathname, hash);
  const isActive = isDatabaseMaintenanceExecutionActive(execution);
  const showModernMaintenance = Boolean(
    maintenance &&
      execution &&
      !suppressedByRoute &&
      (isActive || (maintenance.required && !bannerCollapsed))
  );
  const showLegacyMaintenance = Boolean(
    maintenance?.required && !execution && !suppressedByRoute && !bannerCollapsed
  );
  if (!showModernMaintenance && !showLegacyMaintenance && !showBackfill) return null;

  const deferredIndexCount = normalizeMaintenanceCount(maintenance?.deferredIndexes);
  const offlineJobCount = normalizeMaintenanceCount(maintenance?.offlineJobs);
  const onlineEligibleCount = execution
    ? normalizeMaintenanceCount(execution.onlineEligibleCount)
    : deferredIndexCount;
  const offlineOnlyCount = execution
    ? normalizeMaintenanceCount(execution.offlineOnlyCount)
    : offlineJobCount;
  const deferredIndexes = t('database_maintenance.query_index_count', {
    count: deferredIndexCount,
    formattedCount: formatMaintenanceCount(deferredIndexCount, i18n.language),
  });
  const offlineJobs = t('database_maintenance.offline_job_count', {
    count: offlineJobCount,
    formattedCount: formatMaintenanceCount(offlineJobCount, i18n.language),
  });
  const onlineIndexesLabel = t('database_maintenance.query_index_count', {
    count: onlineEligibleCount,
    formattedCount: formatMaintenanceCount(onlineEligibleCount, i18n.language),
  });
  const offlineItemsLabel = t('database_maintenance.offline_job_count', {
    count: offlineOnlyCount,
    formattedCount: formatMaintenanceCount(offlineOnlyCount, i18n.language),
  });
  const legacySummary =
    deferredIndexCount > 0 && offlineJobCount > 0
      ? t('database_maintenance.summary_both', { indexes: deferredIndexes, jobs: offlineJobs })
      : deferredIndexCount > 0
        ? t('database_maintenance.summary_indexes', { indexes: deferredIndexes })
        : t('database_maintenance.summary_jobs', { jobs: offlineJobs });

  const execTotalSteps = normalizeMaintenanceCount(execution?.totalSteps);
  const displayTotalSteps = execTotalSteps > 0 ? execTotalSteps : Math.max(onlineEligibleCount, 1);
  const execCompletedSteps = normalizeMaintenanceCount(execution?.completedSteps);
  const execPercent = getDatabaseMaintenanceProgressPercent(execution);
  const stepLabel =
    execution?.currentStepKind === 'draining_queue'
      ? t('database_maintenance.step_draining_queue')
      : execution?.currentStepKind === 'query_index'
        ? t('database_maintenance.step_query_index')
        : '';
  const activeSummary = execution
    ? execution.state === 'pausing'
      ? t('database_maintenance.pausing_progress_summary', {
          completed: execCompletedSteps,
          total: displayTotalSteps,
        })
      : execution.mode === 'auto' || execution.state === 'auto_pending'
        ? t('database_maintenance.auto_progress_summary', {
            completed: execCompletedSteps,
            total: displayTotalSteps,
          })
        : t('database_maintenance.manual_progress_summary', {
            completed: execCompletedSteps,
            total: displayTotalSteps,
          })
    : '';
  const blockedReasonLabel = resolveDatabaseMaintenanceReasonLabel(execution?.blockedReasonCode, t);
  const lastErrorLabel = resolveDatabaseMaintenanceErrorLabel(execution?.lastErrorCode, '', t);
  const actionErrorLabel = resolveDatabaseMaintenanceErrorLabel(actionErrorCode, actionError, t);
  const manualSummary = (() => {
    if (!execution) return legacySummary;
    if (execution.state === 'failed') {
      return t('database_maintenance.manual_summary_failed', {
        reason: lastErrorLabel || actionErrorLabel || t('database_maintenance.error_step_failed'),
      });
    }
    if (execution.state === 'offline_only' || execution.eligibility === 'offline_only') {
      return t('database_maintenance.offline_only_summary', { jobs: offlineItemsLabel });
    }
    if (onlineEligibleCount > 0 && offlineOnlyCount > 0) {
      return t('database_maintenance.manual_summary_both', {
        indexes: onlineIndexesLabel,
        jobs: offlineItemsLabel,
      });
    }
    if (onlineEligibleCount > 0) {
      return t('database_maintenance.manual_summary_indexes', { indexes: onlineIndexesLabel });
    }
    return t('database_maintenance.offline_only_summary', { jobs: offlineItemsLabel });
  })();

  const handleStartClick = async () => {
    if (execution?.subscribeGapWarning) {
      setConfirmingGap(true);
      return;
    }
    const next = await runMaintenance?.();
    if (
      next?.execution?.subscribeGapWarning &&
      !isDatabaseMaintenanceExecutionActive(next.execution)
    ) {
      setConfirmingGap(true);
    }
  };

  const handleConfirmStart = async () => {
    setConfirmingGap(false);
    await runMaintenance?.({ acknowledgeSubscribeGap: true });
  };

  const showGapConfirmation = Boolean(
    confirmingGap && !isActive && execution?.canStart
  );
  const showStartButton = Boolean(
    canControl && execution?.canStart && !isActive && !showGapConfirmation
  );
  const showCancelButton = Boolean(
    canControl && execution && isActive && (execution.canCancel || execution.cancelRequested)
  );
  const showDismissButton = Boolean(
    canControl && execution?.state === 'idle' && setBannerCollapsed
  );

  return (
    <div className={styles.wrapper}>
      {showModernMaintenance && execution ? (
        isActive ? (
          <aside
            className={`${styles.banner} ${styles.activeBanner}`}
            role="status"
            aria-live="polite"
            aria-labelledby={progressTitleId}
          >
            <div className={styles.inlineRow}>
              <div className={styles.inlineSummaryGroup}>
                <span className={styles.activeDot} aria-hidden="true" />
                <span id={progressTitleId} className={styles.inlineSummary}>
                  {activeSummary}
                  {stepLabel ? ` · ${stepLabel}` : ''}
                </span>
              </div>
              <div className={styles.inlineActions}>
                <div
                  className={styles.inlineProgressTrack}
                  role="progressbar"
                  aria-labelledby={progressTitleId}
                  aria-valuenow={execPercent}
                  aria-valuemin={0}
                  aria-valuemax={100}
                >
                  <div
                    className={styles.inlineProgressFill}
                    style={{ width: `${execPercent}%` }}
                  />
                </div>
                {showCancelButton ? (
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    disabled={actionPending || execution.cancelRequested}
                    onClick={() => void cancelMaintenance?.()}
                  >
                    {execution.cancelRequested
                      ? t('database_maintenance.action_stopping')
                      : t('database_maintenance.action_stop_remaining')}
                  </Button>
                ) : null}
              </div>
            </div>
            {actionErrorLabel ? <p className={styles.inlineError}>{actionErrorLabel}</p> : null}
          </aside>
        ) : (
          <aside
            className={`${styles.banner} ${
              execution.state === 'failed'
                ? styles.failedBanner
                : execution.state === 'offline_only'
                  ? styles.offlineBanner
                  : styles.manualBanner
            }`}
            role="status"
            aria-live="polite"
          >
            <div className={styles.inlineRow}>
              <div className={styles.inlineSummaryGroup}>
                <span className={styles.statusDot} aria-hidden="true" />
                <span className={styles.inlineSummary}>{manualSummary}</span>
              </div>
              <div className={styles.inlineActions}>
                {showStartButton ? (
                  <Button
                    type="button"
                    variant="primary"
                    size="sm"
                    loading={actionPending}
                    disabled={actionPending}
                    onClick={() => void handleStartClick()}
                  >
                    {execution.state === 'failed'
                      ? t('database_maintenance.action_retry')
                      : t('database_maintenance.action_start')}
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  aria-expanded={detailsOpen}
                  onClick={() => setDetailsOpen((open) => !open)}
                >
                  {detailsOpen
                    ? t('database_maintenance.action_hide_details')
                    : t('database_maintenance.action_details')}
                  {detailsOpen ? (
                    <IconChevronUp size={14} aria-hidden="true" />
                  ) : (
                    <IconChevronDown size={14} aria-hidden="true" />
                  )}
                </Button>
                {showDismissButton ? (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    iconOnly
                    aria-label={t('database_maintenance.action_dismiss')}
                    onClick={() => setBannerCollapsed?.(true)}
                  >
                    <IconX size={15} aria-hidden="true" />
                  </Button>
                ) : null}
              </div>
            </div>

            {showGapConfirmation ? (
              <div className={styles.confirmRow} role="region" aria-live="polite">
                <p className={styles.confirmText}>
                  {t('database_maintenance.subscribe_gap_confirm_text')}
                </p>
                <div className={styles.inlineActions}>
                  <Button
                    type="button"
                    variant="primary"
                    size="sm"
                    loading={actionPending}
                    disabled={actionPending}
                    onClick={() => void handleConfirmStart()}
                  >
                    {t('database_maintenance.action_confirm_start')}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={actionPending}
                    onClick={() => setConfirmingGap(false)}
                  >
                    {t('database_maintenance.action_cancel')}
                  </Button>
                </div>
              </div>
            ) : null}

            {actionErrorLabel && !showGapConfirmation ? (
              <p className={styles.inlineError}>{actionErrorLabel}</p>
            ) : null}

            {detailsOpen ? (
              <div className={styles.detailPanel}>
                <dl className={styles.metaList}>
                  <div className={styles.metaItem}>
                    <dt>{t('database_maintenance.detail_db_size')}</dt>
                    <dd>{formatFileSize(Math.max(0, execution.dbSizeBytes || 0))}</dd>
                  </div>
                  <div className={styles.metaItem}>
                    <dt>{t('database_maintenance.detail_wal_size')}</dt>
                    <dd>{formatFileSize(Math.max(0, execution.walSizeBytes || 0))}</dd>
                  </div>
                  <div className={styles.metaItem}>
                    <dt>{t('database_maintenance.detail_online_count')}</dt>
                    <dd>{formatMaintenanceCount(execution.onlineEligibleCount, i18n.language)}</dd>
                  </div>
                  <div className={styles.metaItem}>
                    <dt>{t('database_maintenance.detail_offline_count')}</dt>
                    <dd>{formatMaintenanceCount(execution.offlineOnlyCount, i18n.language)}</dd>
                  </div>
                  {!execution.diskSpaceOk ? (
                    <div className={styles.metaItem}>
                      <dt>{t('database_maintenance.detail_blocked')}</dt>
                      <dd className={styles.metaWarn}>
                        {t('database_maintenance.detail_disk_low')}
                      </dd>
                    </div>
                  ) : blockedReasonLabel ? (
                    <div className={styles.metaItem}>
                      <dt>{t('database_maintenance.detail_blocked')}</dt>
                      <dd>{blockedReasonLabel}</dd>
                    </div>
                  ) : null}
                  {lastErrorLabel ? (
                    <div className={styles.metaItem}>
                      <dt>{t('database_maintenance.detail_last_error')}</dt>
                      <dd className={styles.metaWarn}>{lastErrorLabel}</dd>
                    </div>
                  ) : null}
                </dl>

                <details className={styles.offlineDisclosure}>
                  <summary>{t('database_maintenance.offline_steps_title')}</summary>
                  <DatabaseMaintenanceOfflineSteps compact />
                </details>
              </div>
            ) : null}
          </aside>
        )
      ) : null}

      {showLegacyMaintenance ? (
        <aside className={`${styles.banner} ${styles.manualBanner}`} role="status" aria-live="polite">
          <div className={styles.inlineRow}>
            <div className={styles.inlineSummaryGroup}>
              <span className={styles.statusDot} aria-hidden="true" />
              <div className={styles.legacyHeading}>
                <h2 className={styles.title}>{t('database_maintenance.title')}</h2>
                <p className={styles.summary}>
                  {legacySummary} {t('database_maintenance.data_safe')}
                </p>
              </div>
            </div>
            <div className={styles.inlineActions}>
              <span className={styles.badge}>{t('database_maintenance.badge')}</span>
            </div>
          </div>
          <p className={styles.body}>{t('database_maintenance.body')}</p>
          <details
            className={styles.details}
            open={detailsOpen}
            onToggle={(event) => setDetailsOpen(event.currentTarget.open)}
          >
            <summary>{t('database_maintenance.steps_title')}</summary>
            <DatabaseMaintenanceOfflineSteps />
          </details>
        </aside>
      ) : null}

      {showBackfill && backfill ? (
        <aside
          className={`${styles.banner} ${styles.backfill} ${styles[backfill.status] ?? ''}`}
          aria-labelledby={backfillTitleId}
        >
          <div className={styles.content}>
            <div className={styles.headingRow}>
              <div>
                <h2 id={backfillTitleId} className={styles.title}>
                  {t('database_maintenance.backfill_title')}
                </h2>
                <p className={styles.summary}>{progressText}</p>
              </div>
              <span
                className={styles.backfillBadge}
                role={backfill.status === 'failed' ? 'alert' : 'status'}
              >
                {t(`database_maintenance.backfill_status_${backfill.status}`, {
                  defaultValue: backfill.status,
                })}
              </span>
            </div>
            <div
              className={styles.progress}
              role="progressbar"
              aria-labelledby={backfillTitleId}
              aria-valuetext={progressText}
              aria-valuenow={percent}
              aria-valuemin={0}
              aria-valuemax={100}
            >
              <div className={styles.progressFill} style={{ width: `${percent}%` }} />
            </div>
            <p className={styles.body}>
              {isHistoricalBackfillActive(backfill) && backfill.status !== 'paused'
                ? t('database_maintenance.backfill_body')
                : t('usage_service_errors.historical_backfill_pending')}
            </p>
            {(backfill.status === 'paused' || backfill.status === 'failed') &&
            backfill.lastError?.trim() ? (
              <p className={styles.safeNote}>{backfill.lastError}</p>
            ) : null}
            {backfill.status === 'failed' ? (
              <p className={styles.safeNote}>{t('database_maintenance.backfill_failed_hint')}</p>
            ) : null}
          </div>
        </aside>
      ) : null}
    </div>
  );
}

function RouterAwareDatabaseMaintenanceBanner() {
  const location = useLocation();
  return <DatabaseMaintenanceBannerBody pathname={location.pathname} hash={location.hash} />;
}

export function DatabaseMaintenanceBanner() {
  const inRouter = useInRouterContext();
  if (inRouter) return <RouterAwareDatabaseMaintenanceBanner />;
  const pathname = typeof window !== 'undefined' ? window.location.pathname : '';
  const hash = typeof window !== 'undefined' ? window.location.hash : '';
  return <DatabaseMaintenanceBannerBody pathname={pathname} hash={hash} />;
}
