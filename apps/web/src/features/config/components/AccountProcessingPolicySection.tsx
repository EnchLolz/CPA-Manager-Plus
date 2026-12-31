import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { Button } from '@/components/ui/Button';
import { IconRefreshCw } from '@/components/ui/icons';
import { Modal } from '@/components/ui/Modal';
import { ConfigSectionSkeleton } from '@/components/ui/Skeleton';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import {
  buildAccountProcessingPolicyViewModel,
  type AccountPolicyCapabilityKey,
  type AccountPolicyViewItem,
} from '@/features/config/model/accountProcessingPolicyViewModel';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import {
  usageServiceApi,
  getUsageServiceErrorCode,
  type AccountProcessingPolicy,
  type AccountProcessingPolicyPatch,
} from '@/services/api/usageService';
import {
  buildSwrScopeKey,
  captureSwrWriteToken,
  invalidateSwr,
  readSwrSnapshot,
  trackSwrActivity,
  writeSwrSnapshot,
} from '@/services/cache/swrCache';
import { useAuthStore, useNotificationStore } from '@/stores';
import styles from './AccountProcessingPolicySection.module.scss';

const ACCOUNT_POLICY_SWR_PREFIX = 'account-processing-policy';

function isPolicyAuthError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const candidate = error as {
    kind?: unknown;
    status?: unknown;
    response?: { status?: unknown };
  };
  const status =
    typeof candidate.status === 'number'
      ? candidate.status
      : typeof candidate.response?.status === 'number'
        ? candidate.response.status
        : undefined;
  if (status === 401 || status === 403 || candidate.kind === 'authentication') {
    return true;
  }
  const code = getUsageServiceErrorCode(error);
  return code === 'unauthorized' || code === 'invalid_admin_key';
}
const patchKeyByCapability: Record<AccountPolicyCapabilityKey, keyof AccountProcessingPolicyPatch> =
  {
    providerQuotaCooldown: 'codexQuotaCooldownEnabled',
    authIssueQueue: 'authIssueQueueEnabled',
    authIssueAutoDisable: 'authIssueAutoDisableEnabled',
  };

const toneClassByStatus: Record<AccountPolicyViewItem['statusTone'], string> = {
  on: styles.statusOn,
  off: styles.statusOff,
  blocked: styles.statusBlocked,
  locked: styles.statusLocked,
};

export function AccountProcessingPolicySection({ headerExtra }: { headerExtra?: ReactNode } = {}) {
  const connectionScope = useAuthStore((state) =>
    JSON.stringify([state.apiBase, state.managementKey])
  );
  const { managerServiceBase } = usePanelFeatureAvailability();

  return (
    <AccountProcessingPolicyContent
      key={`${connectionScope}:${managerServiceBase}`}
      headerExtra={headerExtra}
    />
  );
}

function AccountProcessingPolicyContent({ headerExtra }: { headerExtra?: ReactNode }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const apiBase = useAuthStore((state) => state.apiBase);
  const managementKey = useAuthStore((state) => state.managementKey);
  const { showNotification } = useNotificationStore();
  const featureAvailability = usePanelFeatureAvailability();
  const managerServiceBase = featureAvailability.managerServiceBase;
  const canLoad = Boolean(managerServiceBase && managementKey);
  const swrScopeKey = useMemo(
    () => buildSwrScopeKey([apiBase, managementKey, managerServiceBase]),
    [apiBase, managementKey, managerServiceBase]
  );
  const policyQueryKey = useMemo(
    () => [ACCOUNT_POLICY_SWR_PREFIX, managerServiceBase] as const,
    [managerServiceBase]
  );
  const initialSnapshot = canLoad
    ? readSwrSnapshot<AccountProcessingPolicy>(swrScopeKey, policyQueryKey)
    : null;

  const [status, setStatus] = useState<AccountProcessingPolicy | null>(
    () => initialSnapshot?.data ?? null
  );
  const [loading, setLoading] = useState(() => canLoad && !initialSnapshot);
  const [savingKey, setSavingKey] = useState<AccountPolicyCapabilityKey | null>(null);
  const [loadError, setLoadError] = useState('');
  const [saveError, setSaveError] = useState<{
    key: AccountPolicyCapabilityKey;
    message: string;
  } | null>(null);
  const [confirmAutoDisableOpen, setConfirmAutoDisableOpen] = useState(false);

  const statusRef = useRef(status);
  statusRef.current = status;
  const requestIdRef = useRef(0);
  const scopeActiveRef = useRef(false);

  const load = useCallback(
    async (options?: { explicitRefresh?: boolean }) => {
      const requestId = ++requestIdRef.current;
      if (!managerServiceBase || !managementKey) return;
      const explicitRefresh = options?.explicitRefresh === true;
      if (explicitRefresh) {
        invalidateSwr(ACCOUNT_POLICY_SWR_PREFIX, swrScopeKey);
      }
      const cached = readSwrSnapshot<AccountProcessingPolicy>(swrScopeKey, policyQueryKey);
      if (explicitRefresh || (!cached && !statusRef.current)) {
        setLoading(true);
      }
      setLoadError('');
      setSaveError(null);
      const swrWriteToken = captureSwrWriteToken(swrScopeKey, policyQueryKey);
      try {
        const data = await trackSwrActivity(
          usageServiceApi.getAccountProcessingPolicy(managerServiceBase, managementKey)
        );
        if (requestId !== requestIdRef.current) return;
        writeSwrSnapshot(swrScopeKey, policyQueryKey, data, swrWriteToken);
        setStatus(data);
      } catch (err) {
        if (requestId !== requestIdRef.current) return;
        if (isPolicyAuthError(err)) {
          invalidateSwr(ACCOUNT_POLICY_SWR_PREFIX, swrScopeKey);
        }
        const message = err instanceof Error ? err.message : String(err || 'request failed');
        setLoadError(message);
        showNotification(
          t('accountPolicy.load_failed', { message, defaultValue: `Load failed: ${message}` }),
          'error'
        );
      } finally {
        if (requestId === requestIdRef.current) setLoading(false);
      }
    },
    [managerServiceBase, managementKey, policyQueryKey, showNotification, swrScopeKey, t]
  );

  useLayoutEffect(() => {
    scopeActiveRef.current = true;
    return () => {
      scopeActiveRef.current = false;
      requestIdRef.current += 1;
    };
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const persistCapability = useCallback(
    async (key: AccountPolicyCapabilityKey, value: boolean) => {
      if (!managerServiceBase || !managementKey) return;
      setSavingKey(key);
      requestIdRef.current += 1;
      setLoading(false);
      setSaveError(null);
      try {
        const patch: AccountProcessingPolicyPatch = { [patchKeyByCapability[key]]: value };
        const data = await usageServiceApi.updateAccountProcessingPolicy(
          managerServiceBase,
          managementKey,
          patch
        );
        if (!scopeActiveRef.current) return;
        writeSwrSnapshot(swrScopeKey, policyQueryKey, data);
        setStatus(data);
        showNotification(
          t('accountPolicy.save_success', { defaultValue: 'Account processing policy updated.' }),
          'success'
        );
      } catch (err) {
        if (!scopeActiveRef.current) return;
        if (isPolicyAuthError(err)) {
          invalidateSwr(ACCOUNT_POLICY_SWR_PREFIX, swrScopeKey);
        }
        const code = getUsageServiceErrorCode(err);
        const message =
          code === 'account_processing_policy_env_locked'
            ? t('accountPolicy.env_locked_hint', {
                defaultValue:
                  'This switch is locked by an environment variable. Update the service environment variable and restart to change it.',
              })
            : err instanceof Error
              ? err.message
              : String(err || 'request failed');
        setSaveError({ key, message });
        showNotification(
          t('accountPolicy.save_failed', { message, defaultValue: `Save failed: ${message}` }),
          'error'
        );
      } finally {
        if (scopeActiveRef.current) setSavingKey(null);
      }
    },
    [managerServiceBase, managementKey, policyQueryKey, showNotification, swrScopeKey, t]
  );

  const updateCapability = useCallback(
    (key: AccountPolicyCapabilityKey, value: boolean) => {
      if (key === 'authIssueAutoDisable' && value) {
        setConfirmAutoDisableOpen(true);
        return;
      }
      void persistCapability(key, value);
    },
    [persistCapability]
  );

  const confirmAutoDisable = useCallback(() => {
    setConfirmAutoDisableOpen(false);
    void persistCapability('authIssueAutoDisable', true);
  }, [persistCapability]);

  const renderCapabilityCard = (item: AccountPolicyViewItem) => {
    const behavior = t(item.behaviorKey, {
      returnObjects: true,
      defaultValue: [],
    }) as string[];
    const cardClassName = [
      styles.card,
      item.nested ? styles.nestedCard : '',
      toneClassByStatus[item.statusTone],
    ]
      .filter(Boolean)
      .join(' ');

    return (
      <section className={cardClassName} key={item.key}>
        <header className={styles.cardHeader}>
          <h5 className={styles.cardTitle}>{t(item.titleKey)}</h5>
          <ToggleSwitch
            checked={item.configured}
            onChange={(value) => updateCapability(item.key, value)}
            disabled={item.toggleDisabled}
            ariaLabel={t(item.toggleLabelKey)}
          />
        </header>

        {item.locked ? (
          <p className={styles.envLockedReason}>
            {t('accountPolicy.env_locked_reason', {
              envKey: item.capability.envKey,
              defaultValue:
                'Locked by the {{envKey}} environment variable. Update it and restart the service to change this switch.',
            })}
          </p>
        ) : null}

        {item.dependencyBlocked ? (
          <p className={styles.dependencyNote}>
            {item.configured
              ? t('accountPolicy.authIssueAutoDisable_configured_dependency_note')
              : t('accountPolicy.authIssueAutoDisable_dependency_note')}
          </p>
        ) : null}
        <p className={styles.cardDescription}>{t(item.descriptionKey)}</p>

        <details className={styles.advancedInfo}>
          <summary className={styles.advancedSummary}>
            {t('accountPolicy.advanced_summary', {
              defaultValue: 'Details: behavior / config field / environment variable',
            })}
          </summary>
          <div className={styles.advancedBody}>
            <ul className={styles.behaviorList}>
              {behavior.map((line: string, idx: number) => (
                <li key={`${item.key}-behavior-${idx}`}>{line}</li>
              ))}
            </ul>
            <div className={styles.metaRow}>
              <span className={styles.metaLabel}>
                {t('accountPolicy.meta_source', { defaultValue: 'Source' })}
              </span>
              <span className={styles.metaValue}>
                {t(`accountPolicy.source_${item.source}`, { defaultValue: item.source })}
              </span>
            </div>
            <div className={styles.metaRow}>
              <span className={styles.metaLabel}>
                {t('accountPolicy.meta_config_key', { defaultValue: 'Config key' })}
              </span>
              <span className={styles.metaValue}>
                <code>{item.capability.configFileKey}</code>
              </span>
            </div>
            <div className={styles.metaRow}>
              <span className={styles.metaLabel}>
                {t('accountPolicy.meta_env_key', { defaultValue: 'Environment variable' })}
              </span>
              <span className={styles.metaValue}>
                <code>{item.capability.envKey}</code>
              </span>
            </div>
          </div>
        </details>

        {item.key === 'authIssueQueue' ? (
          <div className={styles.cardActions}>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => navigate('/monitoring/account-actions')}
            >
              {t('accountPolicy.open_auth_issues', { defaultValue: 'Open Auth Issues' })}
            </Button>
          </div>
        ) : null}
      </section>
    );
  };

  const groups = status
    ? buildAccountProcessingPolicyViewModel(status, { loading, savingKey })
    : [];

  return (
    <section className={styles.section}>
      <div className={styles.sectionHeader}>
        <div className={styles.sectionHeaderText}>
          <h3 className={styles.sectionTitle}>
            {t('accountPolicy.section_title', { defaultValue: 'Account Processing Policy' })}
          </h3>
          <p className={styles.sectionHint}>
            {t('accountPolicy.section_hint', {
              defaultValue:
                'Only affects new request-monitoring events. Queued or running tasks continue to finish.',
            })}
          </p>
        </div>
        <div className={styles.sectionHeaderActions}>
          {headerExtra}
          <Button
            variant="ghost"
            size="sm"
            onClick={() => load({ explicitRefresh: true })}
            disabled={loading || savingKey !== null}
          >
            <IconRefreshCw size={14} />
            {t('accountPolicy.refresh', { defaultValue: 'Refresh' })}
          </Button>
        </div>
      </div>
      {loadError && !status ? (
        <div className={styles.errorState}>
          <strong>{t('accountPolicy.load_failed_title', { defaultValue: 'Load failed' })}</strong>
          <span>{loadError}</span>
        </div>
      ) : !status && loading ? (
        <div className={styles.loadingPlaceholder} data-testid="account-policy-skeleton">
          <ConfigSectionSkeleton
            sections={2}
            rowsPerSection={2}
            testId="account-policy-loading-skeleton"
            label={t('common.loading')}
          />
        </div>
      ) : (
        <>
          {saveError ? (
            <div className={styles.saveErrorBanner} role="alert">
              <strong>{t(`accountPolicy.${saveError.key}_title`)}</strong>
              <span>{saveError.message}</span>
            </div>
          ) : null}
          {loadError ? (
            <div className={styles.saveErrorBanner} role="alert">
              <strong>
                {t('accountPolicy.load_failed_title', { defaultValue: 'Load failed' })}
              </strong>
              <span>{loadError}</span>
            </div>
          ) : null}
          <div className={styles.groups}>
            {groups.map((group) => (
              <section className={styles.group} key={group.key}>
                {group.items.length > 1 ? (
                  <header className={styles.groupHeader}>
                    <h4>{t(group.titleKey)}</h4>
                  </header>
                ) : null}
                <div className={styles.cards}>{group.items.map(renderCapabilityCard)}</div>
              </section>
            ))}
          </div>
        </>
      )}

      <Modal
        open={confirmAutoDisableOpen}
        title={t('accountPolicy.authIssueAutoDisable_confirm_title', {
          defaultValue: 'Enable auth issue auto-disable?',
        })}
        width={560}
        onClose={() => setConfirmAutoDisableOpen(false)}
        footer={
          <div className={styles.confirmFooter}>
            <Button
              variant="secondary"
              onClick={() => setConfirmAutoDisableOpen(false)}
              disabled={savingKey !== null}
            >
              {t('common.cancel', { defaultValue: 'Cancel' })}
            </Button>
            <Button
              variant="danger"
              onClick={confirmAutoDisable}
              loading={savingKey === 'authIssueAutoDisable'}
            >
              {t('accountPolicy.authIssueAutoDisable_confirm_button', {
                defaultValue: 'Enable auto-disable',
              })}
            </Button>
          </div>
        }
      >
        <div className={styles.confirmBody}>
          <p>{t('accountPolicy.authIssueAutoDisable_confirm_body')}</p>
          <ul>
            <li>{t('accountPolicy.authIssueAutoDisable_confirm_disable_only')}</li>
            <li>{t('accountPolicy.authIssueAutoDisable_confirm_no_recovery')}</li>
            <li>{t('accountPolicy.authIssueAutoDisable_confirm_requires_queue')}</li>
          </ul>
        </div>
      </Modal>
    </section>
  );
}
