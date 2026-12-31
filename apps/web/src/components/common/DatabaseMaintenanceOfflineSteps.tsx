import { useTranslation } from 'react-i18next';
import styles from './DatabaseMaintenanceBanner.module.scss';

const CLEANUP_COMMAND = 'cleanup-derived';

interface DatabaseMaintenanceOfflineStepsProps {
  compact?: boolean;
}

export function DatabaseMaintenanceOfflineSteps({
  compact = false,
}: DatabaseMaintenanceOfflineStepsProps) {
  const { t } = useTranslation();

  return (
    <div className={compact ? styles.offlineStepsCompact : styles.offlineSteps}>
      <p className={styles.stepsIntro}>{t('database_maintenance.steps_intro')}</p>
      <div className={styles.commandGrid}>
        <section className={styles.commandBlock}>
          <h3>{t('database_maintenance.docker_title')}</h3>
          <code>
            <span>
              {`docker compose stop cpamp && docker compose run --rm --no-deps --user 10002:10002 --entrypoint /usr/local/bin/cpamp cpamp ${CLEANUP_COMMAND} --db-path /data/usage.sqlite && docker compose start cpamp`}
            </span>
          </code>
        </section>
        <section className={styles.commandBlock}>
          <h3>{t('database_maintenance.native_title')}</h3>
          <code>
            <span>cpamp {CLEANUP_COMMAND}</span>
            <span>cpamp {CLEANUP_COMMAND} --db-path /path/to/usage.sqlite</span>
          </code>
        </section>
      </div>
      <p className={styles.stepsNote}>{t('database_maintenance.steps_note')}</p>
      <p className={styles.stepsNote}>{t('database_maintenance.steps_docker_note')}</p>
      <p className={styles.stepsNote}>{t('database_maintenance.steps_slot_note')}</p>
    </div>
  );
}
