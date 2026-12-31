import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { AuthFileItem, ClaudeResetStatus } from '@/types';
import { Button } from '@/components/ui/Button';
import { Modal } from '@/components/ui/Modal';
import { IconRefreshCw } from '@/components/ui/icons';
import {
  getClaudeResetSession,
  readClaudeResetStatus,
  type ClaudeResetPending,
  type ClaudeResetReconciliation,
  type ClaudeResetResult,
} from '@/services/api/claudeQuotaReset';
import { apiClient, type ApiClientRequestScope } from '@/services/api/client';
import { useNotificationStore } from '@/stores';
import { normalizeAuthIndex } from '@/utils/authIndex';
import { getQuotaCredentialStoreKey } from '@/utils/quota/credentialScope';
import {
  buildClaudeResetCredentialFingerprint,
  getClaudeResetBlockReason,
} from '@/utils/quota/claudeReset';
import styles from './ClaudeQuotaReset.module.scss';

const ERROR_CODES = new Set([
  'unknown',
  'busy',
  'pending',
  'request_changed',
  'retry_expired',
  'read_error',
  'auth_error',
  'rate_limited',
  'organization_error',
  'connection_changed',
  'eligibility_changed',
  'safety_unavailable',
  'storage_error',
  'not_submitted',
  'identity_changed',
  'ineligible',
  'unknown_grant',
  'expired',
  'paused',
  'not_usable',
  'exhausted',
  'cooldown',
  'not_limited',
  'no_usage',
]);
// After these messages nothing may be submitted until the dialog is reopened.
const BLOCKING_MESSAGES = new Set([
  'request_changed',
  'busy',
  'storage_error',
  'safety_unavailable',
  'in_flight',
]);
// Results after which a grant has been spent, so the quota is worth refreshing.
const SPENT_RESULTS = new Set(['reset', 'already_used', 'cooldown_clear_failed']);
const RECONCILED_MESSAGES = {
  not_consumed: 'reconciled_not_consumed',
  unverified: 'reconciled_unverified',
  identity_changed: 'identity_changed',
} as const;

const errorCode = (error: unknown): string =>
  error instanceof Error && ERROR_CODES.has(error.message) ? error.message : 'read_error';

type DialogView = {
  identity: string;
  open: boolean;
  busy: boolean;
  selected: string;
  pendingGrant: string;
  pendingRequestId: string;
  syncOnly: boolean;
  message: string;
  status: ClaudeResetStatus | null;
};

const closedView = (identity: string): DialogView => ({
  identity,
  open: false,
  busy: false,
  selected: '',
  pendingGrant: '',
  pendingRequestId: '',
  syncOnly: false,
  message: '',
  status: null,
});

// Another operation (in another tab or dialog) owns the record while it runs, so none of it is
// shown here.
const busyView = (identity: string): DialogView => ({
  ...closedView(identity),
  open: true,
  message: 'busy',
});

const pendingView = (
  identity: string,
  pending: ClaudeResetPending,
  message: string
): DialogView => ({
  ...closedView(identity),
  open: true,
  selected: pending.grantId,
  pendingGrant: pending.grantId,
  pendingRequestId: pending.requestId,
  syncOnly: pending.phase === 'sync',
  message,
});

const freshView = (identity: string, status: ClaudeResetStatus, message: string): DialogView => ({
  ...closedView(identity),
  open: true,
  message,
  status,
  selected:
    status.grants.find(
      (grant) => grant.id === status.nextGrantId && !getClaudeResetBlockReason(status, grant.id)
    )?.id ??
    status.grants.find((grant) => !getClaudeResetBlockReason(status, grant.id))?.id ??
    '',
});

interface ClaudeQuotaResetProps {
  file: AuthFileItem;
  /** Account name already masked for the current /accounts privacy mode. */
  displayName: string;
  connectionKey: string;
  requestScope: ApiClientRequestScope;
  disabled?: boolean;
  /**
   * False for a disabled credential: a stored record can still be verified, retried with its
   * original request ID or synced, but no new grant may be spent.
   */
  allowNewReset?: boolean;
  actionClassName?: string;
  onQuotaChanged: (context?: { result: ClaudeResetResult }) => unknown;
}

export function ClaudeQuotaReset({
  file,
  displayName,
  connectionKey,
  requestScope,
  disabled = false,
  allowNewReset = true,
  actionClassName,
  onQuotaChanged,
}: ClaudeQuotaResetProps) {
  const { t, i18n } = useTranslation();
  const showNotification = useNotificationStore((state) => state.showNotification);
  const radioName = useId();
  const authIndex = normalizeAuthIndex(file.authIndex ?? file.auth_index);
  const credentialKey = getQuotaCredentialStoreKey(file);
  const credentialFingerprint = buildClaudeResetCredentialFingerprint(file);
  // The fingerprint is part of the identity, so replacing the account behind the same file
  // name and auth index stops any operation that is still running for the previous one.
  const identity = `${connectionKey}:${credentialKey}:${credentialFingerprint}`;
  const current = useRef({ identity, disabled, mounted: true });
  current.current = { identity, disabled, mounted: current.current.mounted };
  useEffect(() => {
    current.current.mounted = true;
    return () => {
      current.current.mounted = false;
    };
  }, []);
  const session = useMemo(
    () => getClaudeResetSession(connectionKey, credentialKey),
    [connectionKey, credentialKey]
  );
  const [view, setView] = useState<DialogView>(() => closedView(identity));
  const activeView = view.identity === identity ? view : closedView(identity);
  const busy = useRef(false);
  const isCurrent = () =>
    current.current.mounted && current.current.identity === identity && !current.current.disabled;
  const finishBusy = () => {
    busy.current = false;
    if (current.current.mounted && current.current.identity === identity) {
      setView((previous) => ({ ...previous, busy: false }));
    }
  };
  // Without a stored record only a new reset could be submitted.
  const newResetBlocked = !activeView.pendingGrant && !allowNewReset;
  const canConfirm =
    !disabled &&
    !activeView.busy &&
    !newResetBlocked &&
    !BLOCKING_MESSAGES.has(activeView.message) &&
    Boolean(activeView.selected) &&
    (activeView.pendingGrant
      ? Boolean(activeView.pendingRequestId) && activeView.selected === activeView.pendingGrant
      : Boolean(
          activeView.status && !getClaudeResetBlockReason(activeView.status, activeView.selected)
        ));

  // Resolves a stored record against the live account and shows what may happen next.
  const showReconciled = async (activeAuthIndex: string, isActive: () => boolean) => {
    let result: ClaudeResetReconciliation;
    try {
      result = await session.reconcile({
        authIndex: activeAuthIndex,
        credentialFingerprint,
        requestScope,
        isCurrent: isActive,
      });
    } catch (error) {
      if (!isActive()) return;
      const code = errorCode(error);
      if (code === 'busy') {
        setView(busyView(identity));
        return;
      }
      // Keep the record visible: a retry or sync re-verifies the account before acting.
      let pending: ClaudeResetPending | null = null;
      try {
        pending = session.pending;
      } catch {
        /* Report the original failure. */
      }
      setView(
        pending
          ? pendingView(identity, pending, code)
          : { ...closedView(identity), open: true, message: code }
      );
      return;
    }
    if (!isActive()) return;
    if (result.state === 'settling') {
      setView(pendingView(identity, result.pending, 'in_flight'));
      return;
    }
    if (result.state === 'claim' || result.state === 'sync') {
      setView(pendingView(identity, result.pending, result.state === 'claim' ? 'unknown' : ''));
      return;
    }
    const message = result.state === 'cleared' ? RECONCILED_MESSAGES[result.reason] : '';
    let status = result.state === 'cleared' ? result.status : null;
    if (!status) {
      try {
        status = await readClaudeResetStatus(activeAuthIndex, requestScope);
      } catch (error) {
        if (isActive())
          setView({ ...closedView(identity), open: true, message: message || errorCode(error) });
        return;
      }
    }
    if (isActive()) setView(freshView(identity, status, message));
  };

  const openDialog = async () => {
    if (busy.current || disabled || !authIndex) return;
    busy.current = true;
    const epoch = apiClient.getConnectionEpoch();
    const isActive = () => isCurrent() && apiClient.getConnectionEpoch() === epoch;
    setView({ ...closedView(identity), open: true, busy: true });
    try {
      // While another tab is redeeming, its record is not an unconfirmed outcome yet.
      if (session.isBusy()) {
        setView(busyView(identity));
        return;
      }
      if (session.pending) {
        await showReconciled(authIndex, isActive);
        return;
      }
      const status = await readClaudeResetStatus(authIndex, requestScope);
      if (isActive()) setView(freshView(identity, status, ''));
    } catch (error) {
      if (isActive())
        setView((previous) => ({ ...previous, busy: false, message: errorCode(error) }));
    } finally {
      finishBusy();
    }
  };

  const refreshAfterCompletion = async (epoch: number, result: ClaudeResetResult) => {
    setView(closedView(identity));
    showNotification(t('claude_reset.completed', { name: displayName }), 'success');
    try {
      await onQuotaChanged({ result });
    } catch {
      // After a connection switch the failed refresh no longer concerns what is on screen.
      if (apiClient.getConnectionEpoch() === epoch)
        showNotification(t('claude_reset.refresh_failed'), 'warning');
    }
  };

  const confirm = async () => {
    if (busy.current || !canConfirm || !authIndex || !isCurrent()) return;
    busy.current = true;
    const epoch = apiClient.getConnectionEpoch();
    const isActive = () => isCurrent() && apiClient.getConnectionEpoch() === epoch;
    setView((previous) => ({ ...previous, busy: true, message: '' }));
    try {
      const grant = activeView.status?.grants.find((item) => item.id === activeView.selected);
      const result = await session.redeem({
        authIndex,
        credentialFingerprint,
        grantId: activeView.selected,
        expectedRemaining: grant?.resetsLeft,
        expectedRequestId: activeView.pendingRequestId || undefined,
        requestScope,
        isCurrent: isActive,
      });
      if (!isActive()) return;
      const pending = session.pending;
      if (!pending && (result === 'reset' || result === 'already_used')) {
        // Redeemed or confirmed, and the gateway cooldown is in sync: nothing is left here.
        await refreshAfterCompletion(epoch, result);
        return;
      }
      setView((previous) => ({
        ...previous,
        message: result,
        selected: pending?.grantId ?? '',
        pendingGrant: pending?.grantId ?? '',
        pendingRequestId: pending?.requestId ?? '',
        syncOnly: pending?.phase === 'sync',
        // Once a grant is spent only the gateway sync remains, and any settled result needs a
        // fresh read before another grant can be chosen.
        status: pending?.phase === 'claim' ? previous.status : null,
      }));
      if (SPENT_RESULTS.has(result)) {
        try {
          await onQuotaChanged({ result });
        } catch {
          /* Keep the gateway sync message, which matters more than the refresh. */
        }
      }
    } catch (error) {
      if (!isActive()) return;
      const code = errorCode(error);
      if (code === 'busy') {
        // Whoever holds the lock now owns the record; it is not this dialog's to retry or sync.
        setView(busyView(identity));
        return;
      }
      if (code === 'retry_expired') {
        await showReconciled(authIndex, isActive);
        return;
      }
      let pendingGrant = activeView.pendingGrant;
      let pendingRequestId = activeView.pendingRequestId;
      let syncOnly = activeView.syncOnly;
      try {
        const pending = session.pending;
        pendingGrant = pending?.grantId ?? '';
        pendingRequestId = pending?.requestId ?? '';
        syncOnly = pending?.phase === 'sync';
      } catch {
        /* Preserve the safety error. */
      }
      setView((previous) => ({
        ...previous,
        message: code,
        pendingGrant,
        pendingRequestId,
        syncOnly,
        selected: pendingGrant || previous.selected,
        // A surfaced sync record leaves nothing to choose; a claim keeps its grant visible.
        status: pendingGrant && !syncOnly ? previous.status : null,
      }));
    } finally {
      finishBusy();
    }
  };

  return (
    <>
      <Button
        variant="secondary"
        size="xs"
        className={actionClassName}
        disabled={disabled || !authIndex}
        title={t('claude_reset.use')}
        aria-label={t('claude_reset.use')}
        aria-haspopup="dialog"
        data-claude-reset-action="open"
        data-quota-reset-action="true"
        onClick={() => void openDialog()}
      >
        <IconRefreshCw size={13} />
        {t('claude_reset.use')}
      </Button>
      <Modal
        open={activeView.open}
        title={t('claude_reset.title')}
        closeDisabled={activeView.busy}
        onClose={() => setView((previous) => ({ ...previous, open: false }))}
        footer={
          <div className={styles.actions}>
            <Button
              variant="secondary"
              disabled={activeView.busy}
              onClick={() => setView((previous) => ({ ...previous, open: false }))}
            >
              {t('common.cancel')}
            </Button>
            <Button
              data-claude-reset-action="confirm"
              disabled={!canConfirm}
              loading={activeView.busy}
              onClick={() => void confirm()}
            >
              {t(
                activeView.syncOnly
                  ? 'claude_reset.sync_retry'
                  : activeView.pendingGrant
                    ? 'claude_reset.retry'
                    : 'claude_reset.confirm'
              )}
            </Button>
          </div>
        }
      >
        <p>
          {t(
            activeView.syncOnly
              ? 'claude_reset.sync_pending'
              : activeView.pendingGrant
                ? 'claude_reset.retry_confirm'
                : 'claude_reset.confirm_text',
            { name: displayName }
          )}
        </p>
        {activeView.busy ? <p role="status">{t('common.loading')}</p> : null}
        {newResetBlocked && !activeView.busy ? (
          <p role="note">{t('claude_reset.credential_disabled')}</p>
        ) : null}
        {activeView.status ? (
          <fieldset
            className={styles.grants}
            disabled={activeView.busy || disabled || newResetBlocked}
          >
            <legend>{t('claude_reset.choose_grant')}</legend>
            {activeView.status.grants.length === 0 ? <p>{t('claude_reset.empty')}</p> : null}
            {activeView.status.grants.map((grant) => {
              const reason = getClaudeResetBlockReason(activeView.status!, grant.id);
              return (
                <label key={grant.id} className={styles.grant}>
                  <input
                    type="radio"
                    name={radioName}
                    value={grant.id}
                    checked={activeView.selected === grant.id}
                    disabled={Boolean(reason) || Boolean(activeView.pendingGrant)}
                    onChange={() => setView((previous) => ({ ...previous, selected: grant.id }))}
                  />
                  <span className={styles.grantDetails}>
                    <strong>
                      {t(
                        `claude_reset.kind_${grant.givesBackWeekly ? 'fable' : (grant.resetType ?? 'unknown')}`
                      )}{' '}
                      · {grant.label || grant.id}
                    </strong>
                    <span className={styles.grantCount}>
                      {t('claude_reset.count', {
                        left: grant.resetsLeft,
                        total: grant.resetsTotal,
                      })}
                    </span>
                    <span className={styles.grantExpiry}>
                      {grant.endsAt
                        ? t('claude_reset.ends', {
                            date: new Date(grant.endsAt).toLocaleString(i18n.language),
                          })
                        : t('claude_reset.no_expiry')}
                    </span>
                    {reason ? <span>{t(`claude_reset.${reason}`)}</span> : null}
                  </span>
                </label>
              );
            })}
          </fieldset>
        ) : null}
        {activeView.message ? (
          <p role="status" className={styles.message}>
            {t(`claude_reset.${activeView.message}`)}
          </p>
        ) : null}
      </Modal>
    </>
  );
}
