import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { DatabaseMaintenanceOfflineSteps } from '@/components/common/DatabaseMaintenanceOfflineSteps';
import {
  getDatabaseMaintenanceProgressPercent,
  isDatabaseMaintenanceExecutionActive,
  resolveDatabaseMaintenanceErrorLabel,
  resolveDatabaseMaintenanceReasonLabel,
  useDatabaseMaintenance,
} from '@/components/common/useDatabaseMaintenance';
import { Button } from '@/components/ui/Button';
import { Card } from '@/components/ui/Card';
import { IconDatabaseZap } from '@/components/ui/icons';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { normalizeHistoricalBackfillPercent } from '@/services/api/historicalBackfill';
import type { UsageServiceStatus } from '@/services/api/usageService';
import { formatFileSize } from '@/utils/format';
import styles from './DatabaseStatusCard.module.scss';
interface DatabaseStatusCardProps {
  status: UsageServiceStatus | null;
  loading: boolean;
  error: string;
}

const formatBytes = (value: number | undefined) =>
  Number.isFinite(value) && Number(value) >= 0 ? formatFileSize(Number(value)) : '-';

const formatCount = (value: number | undefined, locale: string) =>
  Number.isFinite(value) ? Number(value).toLocaleString(locale) : '-';

const normalizeMaintenanceCount = (value: number | undefined) =>
  Number.isFinite(value) && Number(value) >= 0 ? Number(value) : 0;

const normalizeBytes = (value: number | undefined) =>
  Number.isFinite(value) && Number(value) > 0 ? Number(value) : 0;

const formatSharePercent = (part: number, total: number): string => {
  if (total <= 0 || part <= 0) return '0%';
  const pct = (part / total) * 100;
  if (pct < 1) return '<1%';
  return `${Math.round(pct)}%`;
};

const formatWalUsagePercent = (walBytes: number | undefined, limitBytes: number | undefined) => {
  if (
    !Number.isFinite(walBytes) ||
    !Number.isFinite(limitBytes) ||
    Number(walBytes) < 0 ||
    Number(limitBytes) <= 0
  ) {
    return '';
  }
  const pct = (Number(walBytes) / Number(limitBytes)) * 100;
  if (pct === 0) return '0%';
  if (pct < 0.1) return '<0.1%';
  return `${pct >= 10 ? Math.round(pct) : pct.toFixed(1)}%`;
};

export function DatabaseStatusCard({ status, loading, error }: DatabaseStatusCardProps) {
  const { t, i18n } = useTranslation();
  const { managerServiceAvailable } = usePanelFeatureAvailability();
  const maintenanceContext = useDatabaseMaintenance();
  const [confirmingGap, setConfirmingGap] = useState(false);
  const database = status?.database;
  const databaseMaintenance =
    maintenanceContext.status?.databaseMaintenance ?? status?.databaseMaintenance;
  const execution = databaseMaintenance?.execution;
  const maintenanceActive = isDatabaseMaintenanceExecutionActive(execution);
  const maintenanceCompleted = Boolean(
    execution?.state === 'completed' && !databaseMaintenance?.required
  );
  const showMaintenanceSection = Boolean(
    databaseMaintenance?.required || maintenanceActive || maintenanceCompleted
  );
  const canOperateMaintenance =
    !__PANEL_LITE__ && Boolean(managerServiceAvailable && maintenanceContext.canControl);
  const backfill = (maintenanceContext.status ?? status)?.historicalBackfill;
  const maintenanceTitleId = useId();
  const backfillTitleId = useId();
  const backfillPercent = normalizeHistoricalBackfillPercent(backfill);
  const backfillProgressText = backfill ? t('database_maintenance.backfill_progress', {
    copied: formatCount(backfill.copiedEvents, i18n.language),
    total: formatCount(backfill.totalEvents, i18n.language),
    percent: backfillPercent.toLocaleString(i18n.language, { maximumFractionDigits: 1 }),
  }) : '';
  const checkpoint = database?.checkpoint;
  const checkpointError = checkpoint?.error;
  const statusError = !database ? error : '';
  const databaseUnavailable = !loading && !database;
  const checkpointModeRaw = checkpoint?.mode?.trim().toLowerCase();
  const checkpointUnobserved = checkpointModeRaw === 'unobserved';
  const checkpointUnavailable = Boolean(database && (!checkpoint || !checkpointModeRaw));
  const checkpointBehind =
    !checkpointUnobserved &&
    Number.isFinite(checkpoint?.logFrames) &&
    Number.isFinite(checkpoint?.checkpointedFrames) &&
    Number(checkpoint?.checkpointedFrames) < Number(checkpoint?.logFrames);
  const checkpointPending = checkpointModeRaw === 'pending';
  const walOverLimit =
    Number.isFinite(database?.walBytes) &&
    Number.isFinite(database?.journalSizeLimitBytes) &&
    Number(database?.walBytes) > Number(database?.journalSizeLimitBytes);
  const checkpointBusyCount = checkpointUnobserved ? undefined : checkpoint?.busy;
  const checkpointBusyAlert = !checkpointUnobserved && Number(checkpoint?.busy) > 0;
  const checkpointWarning = Boolean(
    statusError ||
    databaseUnavailable ||
    checkpointUnavailable ||
    checkpointError ||
    checkpointBusyAlert ||
    checkpointBehind ||
    checkpointPending ||
    walOverLimit
  );
  const initialLoading = loading && !database;
  const maintenanceDeferredIndexes = normalizeMaintenanceCount(
    databaseMaintenance?.deferredIndexes
  );
  const maintenanceOfflineJobs = normalizeMaintenanceCount(databaseMaintenance?.offlineJobs);
  const maintenanceOnlineCount = execution
    ? normalizeMaintenanceCount(execution.onlineEligibleCount)
    : maintenanceDeferredIndexes;
  const maintenanceOfflineCount = execution
    ? normalizeMaintenanceCount(execution.offlineOnlyCount)
    : maintenanceOfflineJobs;
  const maintenanceDeferredIndexLabel = t('database_maintenance.query_index_count', {
    count: maintenanceOnlineCount,
    formattedCount: formatCount(maintenanceOnlineCount, i18n.language),
  });
  const maintenanceOfflineJobLabel = t('database_maintenance.offline_job_count', {
    count: maintenanceOfflineCount,
    formattedCount: formatCount(maintenanceOfflineCount, i18n.language),
  });
  const maintenanceTotalSteps = normalizeMaintenanceCount(execution?.totalSteps);
  const maintenanceDisplayTotalSteps =
    maintenanceTotalSteps > 0 ? maintenanceTotalSteps : Math.max(maintenanceOnlineCount, 1);
  const maintenanceCompletedSteps = normalizeMaintenanceCount(execution?.completedSteps);
  const maintenancePercent = getDatabaseMaintenanceProgressPercent(execution);
  const maintenanceBlockedLabel = resolveDatabaseMaintenanceReasonLabel(
    execution?.blockedReasonCode,
    t
  );
  const maintenanceLastErrorLabel = resolveDatabaseMaintenanceErrorLabel(
    execution?.lastErrorCode,
    '',
    t
  );
  const maintenanceActionErrorLabel = resolveDatabaseMaintenanceErrorLabel(
    maintenanceContext.actionErrorCode,
    maintenanceContext.actionError,
    t
  );
  const maintenanceStateTone = maintenanceCompleted
    ? styles.maintenanceBadge_completed
    : maintenanceActive
      ? styles.maintenanceBadge_active
      : execution?.state === 'failed'
        ? styles.maintenanceBadge_failed
        : execution?.state === 'offline_only'
          ? styles.maintenanceBadge_neutral
          : styles.maintenanceBadge_warn;
  const maintenanceStateLabel = execution
    ? t(`database_maintenance.status_${execution.state}`, { defaultValue: execution.state })
    : '';
  const maintenanceActionPending = Boolean(maintenanceContext.actionPending);
  const showStartMaintenance = Boolean(
    canOperateMaintenance && execution?.canStart && !maintenanceActive && !confirmingGap
  );
  const showCancelMaintenance = Boolean(
    canOperateMaintenance &&
      execution &&
      maintenanceActive &&
      (execution.canCancel || execution.cancelRequested)
  );
  const handleStartMaintenance = async () => {
    if (execution?.subscribeGapWarning) {
      setConfirmingGap(true);
      return;
    }
    const next = await maintenanceContext.runMaintenance?.();
    if (
      next?.execution?.subscribeGapWarning &&
      !isDatabaseMaintenanceExecutionActive(next.execution)
    ) {
      setConfirmingGap(true);
    }
  };
  const handleConfirmMaintenance = async () => {
    setConfirmingGap(false);
    await maintenanceContext.runMaintenance?.({ acknowledgeSubscribeGap: true });
  };

  const checkpointMode = (() => {
    switch (checkpointModeRaw) {
      case 'passive':
        return t('system_info.database_checkpoint_passive');
      case 'truncate':
        return t('system_info.database_checkpoint_truncate');
      case 'pending':
        return t('system_info.database_checkpoint_pending');
      case 'unobserved':
        return t('system_info.database_checkpoint_unobserved', {
          defaultValue: t('system_info.database_checkpoint_unavailable'),
        });
      case undefined:
      case '':
        return t('system_info.database_checkpoint_unavailable');
      default:
        return checkpoint?.mode || t('system_info.database_checkpoint_unavailable');
    }
  })();

  const checkpointProgress =
    !checkpointUnobserved &&
    Number.isFinite(checkpoint?.logFrames) &&
    Number.isFinite(checkpoint?.checkpointedFrames)
      ? t('system_info.database_checkpoint_frames', {
          checkpointed: formatCount(checkpoint?.checkpointedFrames, i18n.language),
          log: formatCount(checkpoint?.logFrames, i18n.language),
        })
      : '-';

  const checkpointTime = !checkpoint
    ? t('system_info.database_checkpoint_unavailable')
    : checkpointUnobserved
      ? '-'
      : checkpoint.executedAtMs && Number.isFinite(checkpoint.executedAtMs)
        ? t('system_info.database_checkpoint_time', {
            time: new Date(checkpoint.executedAtMs).toLocaleString(i18n.language),
            duration: formatCount(checkpoint.durationMs, i18n.language),
          })
        : t('system_info.database_checkpoint_pending');

  const dbBytes = normalizeBytes(database?.databaseBytes);
  const walBytes = normalizeBytes(database?.walBytes);
  const shmBytes = normalizeBytes(database?.shmBytes);
  const partsSum = dbBytes + walBytes + shmBytes;

  const walLimitLabel = formatBytes(database?.journalSizeLimitBytes);
  const walUsagePercent = formatWalUsagePercent(
    database?.walBytes,
    database?.journalSizeLimitBytes
  );
  const subtitleText =
    !initialLoading && walUsagePercent
      ? t('system_info.database_wal_usage', {
          defaultValue: 'WAL limit {{limit}} · {{percent}} used',
          limit: walLimitLabel,
          percent: walUsagePercent,
        })
      : `${t('system_info.database_journal_size_limit')} ${initialLoading ? '...' : walLimitLabel}`;

  const breakdownItems = [
    {
      key: 'db',
      label: t('system_info.database_file'),
      value: formatBytes(database?.databaseBytes),
      share: formatSharePercent(dbBytes, partsSum),
      bytes: dbBytes,
      segmentClass: styles.segmentDb,
      dotClass: styles.dotDb,
    },
    {
      key: 'wal',
      label: t('system_info.database_wal_file'),
      value: formatBytes(database?.walBytes),
      share: formatSharePercent(walBytes, partsSum),
      bytes: walBytes,
      segmentClass: walOverLimit ? styles.segmentDanger : styles.segmentWal,
      dotClass: walOverLimit ? styles.dotDanger : styles.dotWal,
    },
    {
      key: 'shm',
      label: t('system_info.database_shm_file'),
      value: formatBytes(database?.shmBytes),
      share: formatSharePercent(shmBytes, partsSum),
      bytes: shmBytes,
      segmentClass: styles.segmentShm,
      dotClass: styles.dotShm,
    },
  ];

  const statusTone = initialLoading
    ? styles.statusPending
    : checkpointWarning
      ? styles.statusWarn
      : checkpointUnobserved
        ? styles.statusPending
        : styles.statusOk;

  const syncTone =
    checkpointBehind || checkpointPending || checkpointUnavailable
      ? styles.valueWarn
      : checkpointUnobserved || initialLoading
        ? ''
        : styles.valueOk;

  return (
    <Card className={styles.card}>
      <div className={styles.header}>
        <div className={styles.heading}>
          <span className={styles.iconBox} aria-hidden="true">
            <IconDatabaseZap size={18} />
          </span>
          <div className={styles.titles}>
            <h2>{t('system_info.database_status_title')}</h2>
            <small className={walOverLimit ? styles.subtitleWarn : undefined}>{subtitleText}</small>
          </div>
        </div>
        <span className={`${styles.statusBadge} ${statusTone}`}>
          <span className={styles.statusDot} aria-hidden="true" />
          {initialLoading ? t('common.loading') : checkpointMode}
        </span>
      </div>

      <div className={styles.heroRow}>
        <div className={styles.heroTotal}>
          <span className={styles.label}>{t('system_info.database_total_size')}</span>
          <strong className={styles.heroValue}>
            {initialLoading ? '...' : formatBytes(database?.totalBytes)}
          </strong>
        </div>
        <div className={styles.syncStats}>
          <div className={styles.syncItem}>
            <span className={styles.label}>{t('system_info.database_checkpoint_progress')}</span>
            <strong className={`${styles.syncValue} ${syncTone}`}>
              {initialLoading ? '...' : checkpointProgress}
            </strong>
          </div>
          <div className={styles.syncItem}>
            <span className={styles.label}>{t('system_info.database_checkpoint_busy')}</span>
            <strong
              className={`${styles.syncValue} ${checkpointBusyAlert ? styles.valueWarn : ''}`}
            >
              {initialLoading ? '...' : formatCount(checkpointBusyCount, i18n.language)}
            </strong>
          </div>
        </div>
      </div>

      <div className={styles.barTrack} role="presentation" aria-hidden="true">
        {partsSum > 0 ? (
          breakdownItems.map((item) =>
            item.bytes > 0 ? (
              <span
                key={item.key}
                className={`${styles.barSegment} ${item.segmentClass}`}
                style={{ flexGrow: item.bytes }}
                title={`${item.label}: ${item.value} (${item.share})`}
              />
            ) : null
          )
        ) : (
          <span className={styles.barEmpty} />
        )}
      </div>

      <div className={styles.breakdownGrid}>
        {breakdownItems.map((item) => (
          <div key={item.key} className={styles.breakdownTile}>
            <div className={styles.breakdownHeader}>
              <span className={`${styles.legendDot} ${item.dotClass}`} aria-hidden="true" />
              <span className={styles.label}>{item.label}</span>
            </div>
            <div className={styles.breakdownValueRow}>
              <strong className={styles.breakdownValue} title={item.value}>
                {initialLoading ? '...' : item.value}
              </strong>
              {!initialLoading && partsSum > 0 ? (
                <span className={styles.shareText}>{item.share}</span>
              ) : null}
            </div>
          </div>
        ))}
      </div>

      {showMaintenanceSection ? (
        <div
          className={`${styles.maintenanceNotice} ${
            maintenanceCompleted
              ? styles.maintenanceCompleted
              : maintenanceActive
                ? styles.maintenanceActive
                : execution?.state === 'failed'
                  ? styles.maintenanceFailed
                  : ''
          }`}
          role="status"
          aria-live="polite"
        >
          <div className={styles.maintenanceHeader}>
            <strong id={maintenanceTitleId}>
              {maintenanceCompleted
                ? t('database_maintenance.completed_summary')
                : t('system_info.database_maintenance_title')}
            </strong>
            {maintenanceStateLabel ? (
              <span className={`${styles.maintenanceBadge} ${maintenanceStateTone}`}>
                {maintenanceStateLabel}
              </span>
            ) : null}
          </div>
          {databaseMaintenance?.required ? (
            <span>
              {t('system_info.database_maintenance_counts', {
                indexes: maintenanceDeferredIndexLabel,
                jobs: maintenanceOfflineJobLabel,
              })}
            </span>
          ) : null}
          {maintenanceActive && execution ? (
            <>
              <div
                className={styles.maintenanceProgress}
                role="progressbar"
                aria-labelledby={maintenanceTitleId}
                aria-valuenow={maintenancePercent}
                aria-valuemin={0}
                aria-valuemax={100}
              >
                <div style={{ width: `${maintenancePercent}%` }} />
              </div>
              <span>
                {execution.state === 'pausing'
                  ? t('database_maintenance.pausing_progress_summary', {
                      completed: maintenanceCompletedSteps,
                      total: maintenanceDisplayTotalSteps,
                    })
                  : execution.mode === 'auto' || execution.state === 'auto_pending'
                    ? t('database_maintenance.auto_progress_summary', {
                        completed: maintenanceCompletedSteps,
                        total: maintenanceDisplayTotalSteps,
                      })
                    : t('database_maintenance.manual_progress_summary', {
                        completed: maintenanceCompletedSteps,
                        total: maintenanceDisplayTotalSteps,
                      })}
              </span>
            </>
          ) : null}
          {execution && !execution.diskSpaceOk ? (
            <span className={styles.maintenanceError}>
              {t('database_maintenance.detail_disk_low')}
            </span>
          ) : maintenanceBlockedLabel ? (
            <span>{maintenanceBlockedLabel}</span>
          ) : null}
          {maintenanceLastErrorLabel ? (
            <span className={styles.maintenanceError}>{maintenanceLastErrorLabel}</span>
          ) : null}
          {maintenanceActionErrorLabel && !confirmingGap ? (
            <span className={styles.maintenanceError}>{maintenanceActionErrorLabel}</span>
          ) : null}
          {showStartMaintenance || showCancelMaintenance ? (
            <div className={styles.maintenanceActions}>
              {showStartMaintenance ? (
                <Button
                  type="button"
                  variant="primary"
                  size="xs"
                  loading={maintenanceActionPending}
                  disabled={maintenanceActionPending}
                  onClick={() => void handleStartMaintenance()}
                >
                  {execution?.state === 'failed'
                    ? t('database_maintenance.action_retry')
                    : t('database_maintenance.action_start')}
                </Button>
              ) : null}
              {showCancelMaintenance ? (
                <Button
                  type="button"
                  variant="secondary"
                  size="xs"
                  disabled={maintenanceActionPending || execution?.cancelRequested}
                  onClick={() => void maintenanceContext.cancelMaintenance?.()}
                >
                  {execution?.cancelRequested
                    ? t('database_maintenance.action_stopping')
                    : t('database_maintenance.action_stop_remaining')}
                </Button>
              ) : null}
            </div>
          ) : null}
          {confirmingGap && !maintenanceActive && execution?.canStart ? (
            <div className={styles.maintenanceConfirm}>
              <span>{t('database_maintenance.subscribe_gap_confirm_text')}</span>
              <div className={styles.maintenanceActions}>
                <Button
                  type="button"
                  variant="primary"
                  size="xs"
                  loading={maintenanceActionPending}
                  disabled={maintenanceActionPending}
                  onClick={() => void handleConfirmMaintenance()}
                >
                  {t('database_maintenance.action_confirm_start')}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  disabled={maintenanceActionPending}
                  onClick={() => setConfirmingGap(false)}
                >
                  {t('database_maintenance.action_cancel')}
                </Button>
              </div>
            </div>
          ) : null}
          {!execution ||
          execution.eligibility === 'offline_only' ||
          normalizeMaintenanceCount(execution.offlineOnlyCount) > 0 ||
          maintenanceOfflineJobs > 0 ? (
            <span>{t('system_info.database_maintenance_hint')}</span>
          ) : null}
          {databaseMaintenance?.required ? (
            <details className={styles.maintenanceDetails}>
              <summary>{t('database_maintenance.offline_steps_title')}</summary>
              <DatabaseMaintenanceOfflineSteps compact />
            </details>
          ) : null}
        </div>
      ) : null}
      {backfill ? (
        <section className={`${styles.backfill} ${styles[`backfill_${backfill.status}`] ?? ''}`} aria-labelledby={backfillTitleId}>
          <div className={styles.backfillHeading}>
            <h3 id={backfillTitleId}>{t('system_info.database_backfill_title')}</h3>
            <span className={styles.backfillBadge}>
              {t(`database_maintenance.backfill_status_${backfill.status}`, { defaultValue: backfill.status })}
            </span>
          </div>
          <div className={styles.backfillProgress} role="progressbar" aria-labelledby={backfillTitleId} aria-valuetext={backfillProgressText} aria-valuenow={backfillPercent} aria-valuemin={0} aria-valuemax={100}>
            <div style={{ width: `${backfillPercent}%` }} />
          </div>
          <span>{backfillProgressText}</span>
          {backfill.skippedDuplicates > 0 ? <span>{t('system_info.database_backfill_skipped', { duplicates: formatCount(backfill.skippedDuplicates, i18n.language) })}</span> : null}
          {backfill.lastError?.trim() ? <span className={styles.backfillError}>{backfill.lastError}</span> : null}
          {backfill.status === 'failed' ? <span>{t('database_maintenance.backfill_failed_hint')}</span> : null}
          {backfill.status === 'completed' && backfill.canRemoveSourceMount ? <span className={styles.backfillSuccess}>{t('system_info.database_backfill_detach')}</span> : null}
        </section>
      ) : null}


      {checkpointError || statusError ? (
        <div className={styles.errorStack}>
          {checkpointError ? (
            <div className={styles.errorLine}>
              <span>{t('system_info.database_checkpoint_error')}</span>
              <strong>{checkpointError}</strong>
            </div>
          ) : null}
          {statusError ? (
            <div className={styles.errorLine}>
              <span>{t('system_info.database_status_error')}</span>
              <strong>{statusError}</strong>
            </div>
          ) : null}
        </div>
      ) : null}

      <footer className={styles.footer}>
        <div className={styles.footerItem}>
          <span className={styles.label}>{t('system_info.database_checkpoint_last_run')}</span>
          <strong className={styles.footerValue} title={checkpointTime}>
            {initialLoading ? '...' : checkpointTime}
          </strong>
        </div>
        <div className={styles.footerItem}>
          <span className={styles.label}>{t('system_info.database_journal_size_limit')}</span>
          <strong
            className={`${styles.footerValue} ${walOverLimit ? styles.valueWarn : ''}`}
            title={walLimitLabel}
          >
            {initialLoading ? '...' : walLimitLabel}
          </strong>
        </div>
      </footer>
    </Card>
  );
}
