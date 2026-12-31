import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { Modal } from '@/components/ui/Modal';
import { IconExternalLink, IconTriangleAlert } from '@/components/ui/icons';
import styles from './PluginReinstallConfirmModal.module.scss';

export interface PluginReinstallConfirmModalProps {
  open: boolean;
  pluginName: string;
  pluginId: string;
  currentSourceLabel: string;
  targetSourceLabel: string;
  repositoryDisplay: string;
  repositoryUrl?: string;
  currentVersion: string;
  targetVersion: string;
  thirdPartyFollowUp: boolean;
  submitting: boolean;
  onClose: () => void;
  onConfirm: () => void | Promise<void>;
}

export function PluginReinstallConfirmModal({
  open,
  pluginName,
  pluginId,
  currentSourceLabel,
  targetSourceLabel,
  repositoryDisplay,
  repositoryUrl,
  currentVersion,
  targetVersion,
  thirdPartyFollowUp,
  submitting,
  onClose,
  onConfirm,
}: PluginReinstallConfirmModalProps) {
  const { t } = useTranslation();

  const handleClose = () => {
    if (submitting) return;
    onClose();
  };

  const handleConfirm = async () => {
    if (submitting) return;
    try {
      await onConfirm();
    } catch {
      // Caller surfaces the failure notification.
    }
  };

  const unknownLabel = t('plugin_store.reinstall_unknown_value');

  return (
    <Modal
      open={open}
      onClose={handleClose}
      closeDisabled={submitting}
      width={560}
      title={t('plugin_store.reinstall_confirm_title')}
      className={styles.modal}
      footer={
        <>
          <Button variant="secondary" onClick={handleClose} disabled={submitting}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="danger"
            onClick={handleConfirm}
            loading={submitting}
            disabled={submitting}
          >
            {thirdPartyFollowUp
              ? t('plugin_store.reinstall_continue_third_party')
              : t('plugin_store.reinstall_confirm_action')}
          </Button>
        </>
      }
    >
      <div className={styles.content}>
        <div className={styles.warningBanner}>
          <IconTriangleAlert size={18} />
          <span>{t('plugin_store.reinstall_destructive_banner')}</span>
        </div>

        <dl className={styles.summaryGrid}>
          <dt>{t('plugin_store.reinstall_field_plugin')}</dt>
          <dd>
            <strong>{pluginName || pluginId}</strong>{' '}
            <code className={styles.code}>{pluginId}</code>
          </dd>

          <dt>{t('plugin_store.reinstall_field_current_source')}</dt>
          <dd>{currentSourceLabel || unknownLabel}</dd>

          <dt>{t('plugin_store.reinstall_field_target_source')}</dt>
          <dd>{targetSourceLabel || unknownLabel}</dd>

          {repositoryDisplay ? (
            <>
              <dt>{t('plugin_store.gate_repository_label')}</dt>
              <dd>
                {repositoryUrl ? (
                  <a
                    className={styles.repoLink}
                    href={repositoryUrl}
                    target="_blank"
                    rel="noreferrer"
                  >
                    <span>{repositoryDisplay}</span>
                    <IconExternalLink size={12} />
                  </a>
                ) : (
                  <code className={styles.code}>{repositoryDisplay}</code>
                )}
              </dd>
            </>
          ) : null}

          <dt>{t('plugin_store.reinstall_field_version')}</dt>
          <dd>
            <code className={styles.code}>{currentVersion || unknownLabel}</code>
            {' -> '}
            <code className={styles.code}>{targetVersion || unknownLabel}</code>
          </dd>
        </dl>

        <div className={styles.riskBox}>
          <p className={styles.riskTitle}>{t('plugin_store.reinstall_risks_title')}</p>
          <ul className={styles.riskList}>
            <li>{t('plugin_store.reinstall_risk_delete_files_config')}</li>
            <li>{t('plugin_store.reinstall_risk_install_may_fail')}</li>
            <li>{t('plugin_store.reinstall_risk_reenter_settings')}</li>
            <li>{t('plugin_store.reinstall_risk_private_data')}</li>
          </ul>
        </div>
      </div>
    </Modal>
  );
}
