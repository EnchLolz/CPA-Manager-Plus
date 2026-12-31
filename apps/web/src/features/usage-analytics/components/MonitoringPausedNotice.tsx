import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { IconShield } from '@/components/ui/icons';
import { useRequestMonitoringSwitch } from '@/hooks/useRequestMonitoringSwitch';
import { configurationText as workspaceText } from '@/i18n/configurationWorkspace';
import { useNotificationStore } from '@/stores';
import styles from '../UsageAnalyticsPage.module.scss';

export function MonitoringPausedNotice() {
  const { t } = useTranslation();
  const showNotification = useNotificationStore((state) => state.showNotification);
  const requestMonitoringSwitch = useRequestMonitoringSwitch();

  useEffect(() => {
    if (!requestMonitoringSwitch.failed) return;
    showNotification(workspaceText('requestMonitoringFailed'), 'error');
  }, [requestMonitoringSwitch.failed, showNotification]);

  return (
    <section
      className={styles.pausedNoticePanel}
      role="status"
      data-testid="usage-analytics-monitoring-paused-notice"
    >
      <div className={styles.pausedNoticeLead}>
        <IconShield size={20} />
        <div className={styles.pausedNoticeText}>
          <strong>{t('usage_analytics.monitoring_paused_title')}</strong>
          <span>{t('usage_analytics.monitoring_paused_body')}</span>
        </div>
      </div>
      {requestMonitoringSwitch.writable ? (
        <Button
          type="button"
          variant="primary"
          size="sm"
          data-testid="usage-analytics-enable-request-monitoring"
          disabled={requestMonitoringSwitch.saving}
          onClick={() => void requestMonitoringSwitch.setEnabled(true)}
        >
          {requestMonitoringSwitch.saving
            ? workspaceText('requestMonitoringSaving')
            : workspaceText('requestMonitoringEnable')}
        </Button>
      ) : null}
    </section>
  );
}
