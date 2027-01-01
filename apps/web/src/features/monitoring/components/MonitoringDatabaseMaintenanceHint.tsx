import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import styles from '../MonitoringCenterPage.module.scss';

interface MonitoringDatabaseMaintenanceHintProps {
  performanceDegraded: boolean;
  longRange: boolean;
  bannerCollapsed?: boolean;
  maintenanceActive?: boolean;
  canStart?: boolean;
  actionPending?: boolean;
  subscribeGapWarning?: boolean;
  onStart?: () => void;
  onShowDetails?: () => void;
}

export function MonitoringDatabaseMaintenanceHint({
  performanceDegraded,
  longRange,
  bannerCollapsed = true,
  maintenanceActive = false,
  canStart = false,
  actionPending = false,
  subscribeGapWarning = false,
  onStart,
  onShowDetails,
}: MonitoringDatabaseMaintenanceHintProps) {
  const { t } = useTranslation();
  if (!performanceDegraded || maintenanceActive || !bannerCollapsed) return null;

  return (
    <div className={styles.databaseMaintenanceHint} role="status" aria-live="polite">
      <div className={styles.databaseMaintenanceHintContent}>
        <span className={styles.databaseMaintenanceHintDot} aria-hidden="true" />
        <strong>{t('monitoring.database_maintenance_hint_title')}</strong>
        <span>{t('monitoring.database_maintenance_hint_body')}</span>
        {longRange ? <span>{t('monitoring.database_maintenance_long_range_hint')}</span> : null}
        {canStart && onStart && subscribeGapWarning ? (
          <span>{t('database_maintenance.subscribe_gap_confirm_text')}</span>
        ) : null}
      </div>
      {canStart || onShowDetails ? (
        <div className={styles.databaseMaintenanceHintActions}>
          {canStart && onStart ? (
            <Button
              type="button"
              variant="secondary"
              size="xs"
              loading={actionPending}
              disabled={actionPending}
              onClick={onStart}
            >
              {t('database_maintenance.action_start')}
            </Button>
          ) : null}
          {onShowDetails ? (
            <Button type="button" variant="ghost" size="xs" onClick={onShowDetails}>
              {t('database_maintenance.action_details')}
            </Button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
