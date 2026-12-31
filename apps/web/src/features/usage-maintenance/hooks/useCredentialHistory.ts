import axios from 'axios';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { TFunction } from 'i18next';
import type { LocalizedText } from '@/i18n/localizedText';
import {
  canConfirmCredentialHistoryItem,
  canRestoreCredentialHistoryItem,
  canRevokeCredentialHistoryItem,
  isCredentialHistoryRunActive,
  isCredentialHistoryStaleError,
  isCredentialHistoryUnavailableOrUnauthorizedError,
  isSameCredentialHistoryStatus,
  resolveCredentialHistoryWaitingReason,
  stripCredentialHistoryFullFields,
  type CredentialHistoryDisplayMode,
  type CredentialHistoryItem,
  type CredentialHistoryStatus,
} from '@/services/api/credentialHistory';
import { normalizeUsageServiceBase, usageServiceApi } from '@/services/api/usageService';
import { useInterval } from '@/hooks/useInterval';
import { invalidateSwr } from '@/services/cache/swrCache';
import { invalidateUsageAnalyticsCaches } from '@/services/cache/swrInvalidation';

function invalidateLinkedUsage() {
  invalidateUsageAnalyticsCaches();
  invalidateSwr('accounts-history-map');
}

function linkedRows(status: CredentialHistoryStatus) {
  return status.items
    .filter((item) => item.state === 'auto_linked' || item.state === 'confirmed')
    .map((item) => `${item.id}:${item.revision}`)
    .join(',');
}

export const CREDENTIAL_HISTORY_POLL_INTERVAL_MS = 2_500;

const resolveCredentialHistoryPollDelayMs = (
  status: CredentialHistoryStatus | null | undefined,
  unchangedPolls: number
): number | null => {
  if (status?.state === 'scanning') {
    return unchangedPolls < 6 ? CREDENTIAL_HISTORY_POLL_INTERVAL_MS : 10_000;
  }
  if (status?.state === 'waiting') {
    if (resolveCredentialHistoryWaitingReason(status) === 'awaiting_new_usage') {
      return unchangedPolls === 0 ? 30_000 : 60_000;
    }
    if (unchangedPolls === 0) return 5_000;
    return unchangedPolls < 3 ? 15_000 : 60_000;
  }
  return null;
};
export type CredentialHistoryActionKind = 'confirm' | 'revoke' | 'restore' | 'rescan';

export type CredentialHistoryPendingAction = {
  kind: CredentialHistoryActionKind;
  id?: string;
};

type ScopedHistorySnapshot = {
  scopeKey: string;
  status: CredentialHistoryStatus | null;
  hasLoaded: boolean;
  loading: boolean;
  loadError: LocalizedText | null;
  actionError: LocalizedText | null;
  errorIsAuthOrUnsupported: boolean;
  pollPaused: boolean;
  pendingAction: CredentialHistoryPendingAction | null;
  lastSyncedAtMs: number | null;
  unchangedPolls: number;
};

const emptySnapshot = (scopeKey: string): ScopedHistorySnapshot => ({
  scopeKey,
  status: null,
  hasLoaded: false,
  loading: false,
  loadError: null,
  actionError: null,
  errorIsAuthOrUnsupported: false,
  pollPaused: false,
  pendingAction: null,
  lastSyncedAtMs: null,
  unchangedPolls: 0,
});

const isAbortError = (error: unknown): boolean => {
  if (axios.isCancel(error)) return true;
  if (!error || typeof error !== 'object') return false;
  const name = 'name' in error ? error.name : undefined;
  const code = 'code' in error ? error.code : undefined;
  return name === 'CanceledError' || name === 'AbortError' || code === 'ERR_CANCELED';
};

export type UseCredentialHistoryOptions = {
  enabled: boolean;
  serviceBase: string;
  managementKey: string;
  active: boolean;
  displayMode?: CredentialHistoryDisplayMode;
  onNotify?: (message: string, type: 'success' | 'warning' | 'error' | 'info') => void;
  t: TFunction;
};
export type UseCredentialHistoryResult = {
  unavailable: boolean;
  status: CredentialHistoryStatus | null;
  loading: boolean;
  hasLoaded: boolean;
  loadError: LocalizedText | null;
  actionError: LocalizedText | null;
  pendingAction: CredentialHistoryPendingAction | null;
  isPolling: boolean;
  lastSyncedAtMs: number | null;
  refresh: (options?: { clearActionError?: boolean }) => Promise<void>;
  confirm: (item: CredentialHistoryItem) => Promise<boolean>;
  revoke: (item: CredentialHistoryItem) => Promise<boolean>;
  restore: (item: CredentialHistoryItem) => Promise<boolean>;
  rescan: () => Promise<boolean>;
};

export function useCredentialHistory({
  enabled,
  serviceBase,
  managementKey,
  active,
  displayMode = 'masked',
  onNotify,
  t,
}: UseCredentialHistoryOptions): UseCredentialHistoryResult {
  const normalizedBase = useMemo(
    () => (enabled && serviceBase ? normalizeUsageServiceBase(serviceBase) : ''),
    [enabled, serviceBase]
  );
  const scopeKey = useMemo(
    () =>
      enabled && normalizedBase && managementKey ? `${normalizedBase}\u001f${managementKey}` : '',
    [enabled, managementKey, normalizedBase]
  );

  const [snapshot, setSnapshot] = useState<ScopedHistorySnapshot>(() => emptySnapshot(scopeKey));
  const current = snapshot.scopeKey === scopeKey ? snapshot : emptySnapshot(scopeKey);

  const scopeKeyRef = useRef(scopeKey);
  const baseRef = useRef(normalizedBase);
  const keyRef = useRef(managementKey);
  const mountedRef = useRef(true);
  const readSeqRef = useRef(0);
  const readAbortRef = useRef<AbortController | null>(null);
  const actionAbortRef = useRef<AbortController | null>(null);
  const actionInFlightRef = useRef(false);
  const lastAuthBlockedScopeRef = useRef('');
  const wasActiveRef = useRef(active);
  const displayModeRef = useRef<CredentialHistoryDisplayMode>(displayMode);
  const prevDisplayModeRef = useRef<CredentialHistoryDisplayMode>(displayMode);
  const currentRef = useRef(current);
  const onNotifyRef = useRef(onNotify);
  const tRef = useRef(t);

  scopeKeyRef.current = scopeKey;
  baseRef.current = normalizedBase;
  keyRef.current = managementKey;
  displayModeRef.current = displayMode;
  currentRef.current = current;
  onNotifyRef.current = onNotify;
  tRef.current = t;
  const updateCurrentScope = useCallback(
    (expectedScope: string, updater: (prev: ScopedHistorySnapshot) => ScopedHistorySnapshot) => {
      if (!mountedRef.current || scopeKeyRef.current !== expectedScope) return;
      setSnapshot((prev) => {
        const base = prev.scopeKey === expectedScope ? prev : emptySnapshot(expectedScope);
        return updater(base);
      });
    },
    []
  );

  const runRead = useCallback(
    async (
      expectedScope: string,
      options?: { force?: boolean; clearActionError?: boolean; background?: boolean }
    ): Promise<void> => {
      if (!expectedScope || scopeKeyRef.current !== expectedScope) return;
      if (!options?.force && lastAuthBlockedScopeRef.current === expectedScope) return;
      if (actionInFlightRef.current && !options?.force) return;

      const base = baseRef.current;
      const key = keyRef.current;
      if (!base || !key) return;

      readSeqRef.current += 1;
      const seq = readSeqRef.current;
      readAbortRef.current?.abort();
      const controller = new AbortController();
      readAbortRef.current = controller;

      if (!options?.background) {
        updateCurrentScope(expectedScope, (prev) => ({
          ...prev,
          loading: true,
          loadError: null,
          pollPaused: false,
          ...(options?.clearActionError ? { actionError: null } : {}),
        }));
      }

      try {
        const requestedDisplayMode = displayModeRef.current;
        const rawStatus =
          requestedDisplayMode === 'full'
            ? await usageServiceApi.getCredentialHistory(base, key, controller.signal, {
                displayMode: 'full',
              })
            : await usageServiceApi.getCredentialHistory(base, key, controller.signal);
        if (
          !mountedRef.current ||
          scopeKeyRef.current !== expectedScope ||
          readSeqRef.current !== seq
        ) {
          return;
        }
        const nextStatus =
          displayModeRef.current === 'masked'
            ? stripCredentialHistoryFullFields(rawStatus)
            : rawStatus;
        lastAuthBlockedScopeRef.current = '';
        const previous = currentRef.current.status;
        if (previous && linkedRows(previous) !== linkedRows(nextStatus)) invalidateLinkedUsage();
        updateCurrentScope(expectedScope, (prev) => {
          const sameStatus = isSameCredentialHistoryStatus(prev.status, nextStatus);
          return {
            ...prev,
            status: sameStatus && prev.status ? prev.status : nextStatus,
            hasLoaded: true,
            loading: false,
            loadError: null,
            errorIsAuthOrUnsupported: false,
            pollPaused: false,
            lastSyncedAtMs: Date.now(),
            unchangedPolls: options?.background && sameStatus ? prev.unchangedPolls + 1 : 0,
          };
        });
      } catch (error) {
        if (
          isAbortError(error) ||
          !mountedRef.current ||
          scopeKeyRef.current !== expectedScope ||
          readSeqRef.current !== seq
        ) {
          return;
        }
        if (isCredentialHistoryUnavailableOrUnauthorizedError(error)) {
          lastAuthBlockedScopeRef.current = expectedScope;
          updateCurrentScope(expectedScope, (prev) => ({
            ...prev,
            status: null,
            hasLoaded: true,
            loading: false,
            loadError: null,
            actionError: null,
            errorIsAuthOrUnsupported: true,
            pollPaused: true,
          }));
          return;
        }
        updateCurrentScope(expectedScope, (prev) => ({
          ...prev,
          hasLoaded: true,
          loading: false,
          pollPaused: true,
          loadError: { key: 'monitoring.credential_history.error_load_failed' },
        }));
      } finally {
        if (readAbortRef.current === controller) {
          readAbortRef.current = null;
        }
      }
    },
    [updateCurrentScope]
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      readSeqRef.current += 1;
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      actionAbortRef.current?.abort();
      actionAbortRef.current = null;
      actionInFlightRef.current = false;
    };
  }, []);

  useEffect(() => {
    readSeqRef.current += 1;
    readAbortRef.current?.abort();
    readAbortRef.current = null;
    actionAbortRef.current?.abort();
    actionAbortRef.current = null;
    actionInFlightRef.current = false;
    setSnapshot(emptySnapshot(scopeKey));

    if (!scopeKey || !active) return;
    if (lastAuthBlockedScopeRef.current === scopeKey) return;
    void runRead(scopeKey, { force: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scopeKey]);

  useEffect(() => {
    const becameActive = active && !wasActiveRef.current;
    wasActiveRef.current = active;
    if (!scopeKey) return;
    if (!active) {
      readSeqRef.current += 1;
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      updateCurrentScope(scopeKey, (prev) => (prev.loading ? { ...prev, loading: false } : prev));
      return;
    }
    if (!becameActive || lastAuthBlockedScopeRef.current === scopeKey) return;
    const latest = currentRef.current;
    if (!latest.hasLoaded) {
      void runRead(scopeKey, { force: true });
    } else if (isCredentialHistoryRunActive(latest.status) && !latest.pollPaused) {
      void runRead(scopeKey, { background: true });
    }
  }, [active, runRead, scopeKey, updateCurrentScope]);

  useEffect(() => {
    const prevMode = prevDisplayModeRef.current;
    prevDisplayModeRef.current = displayMode;
    if (prevMode === displayMode || !scopeKey) return;
    if (displayMode === 'masked') {
      readSeqRef.current += 1;
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      updateCurrentScope(scopeKey, (prev) => ({
        ...prev,
        loading: false,
        status: prev.status ? stripCredentialHistoryFullFields(prev.status) : prev.status,
      }));
      if (active && !currentRef.current.hasLoaded) void runRead(scopeKey);
      return;
    }
    if (!active || lastAuthBlockedScopeRef.current === scopeKey) return;
    void runRead(scopeKey, { background: Boolean(currentRef.current.status) });
  }, [active, displayMode, runRead, scopeKey, updateCurrentScope]);

  const pollDelayMs =
    Boolean(scopeKey) &&
    active &&
    !current.errorIsAuthOrUnsupported &&
    !current.pollPaused &&
    current.pendingAction === null
      ? resolveCredentialHistoryPollDelayMs(current.status, current.unchangedPolls)
      : null;
  const shouldPoll = pollDelayMs !== null;

  useInterval(() => {
    if (!scopeKeyRef.current || actionInFlightRef.current) return;
    void runRead(scopeKeyRef.current, { background: true });
  }, pollDelayMs);

  const refresh = useCallback(
    async (options?: { force?: boolean; clearActionError?: boolean }) => {
      if (!scopeKeyRef.current) return;
      await runRead(scopeKeyRef.current, {
        force: options?.force === true,
        clearActionError: options?.clearActionError !== false,
      });
    },
    [runRead]
  );

  const runMutation = useCallback(
    async (
      kind: CredentialHistoryActionKind,
      item: CredentialHistoryItem | null
    ): Promise<boolean> => {
      if (!mountedRef.current) return false;
      const expectedScope = scopeKeyRef.current;
      const base = baseRef.current;
      const key = keyRef.current;
      if (!expectedScope || !base || !key || actionInFlightRef.current) return false;
      if (lastAuthBlockedScopeRef.current === expectedScope) return false;

      if (kind === 'confirm' && (!item || !canConfirmCredentialHistoryItem(item))) return false;
      if (kind === 'restore' && (!item || !canRestoreCredentialHistoryItem(item))) return false;
      if (kind === 'revoke' && (!item || !canRevokeCredentialHistoryItem(item))) return false;

      actionInFlightRef.current = true;
      readSeqRef.current += 1;
      readAbortRef.current?.abort();
      readAbortRef.current = null;
      actionAbortRef.current?.abort();
      const controller = new AbortController();
      actionAbortRef.current = controller;

      updateCurrentScope(expectedScope, (prev) => ({
        ...prev,
        loading: false,
        pendingAction: item ? { kind, id: item.id } : { kind },
        actionError: null,
        pollPaused: false,
      }));

      let succeeded = false;
      let shouldResync = false;
      let authBlocked = false;

      try {
        if (kind === 'rescan') {
          await usageServiceApi.rescanCredentialHistory(base, key, controller.signal);
          onNotifyRef.current?.(
            tRef.current('monitoring.credential_history.toast_rescan_started'),
            'success'
          );
        } else if (kind === 'revoke' && item) {
          await usageServiceApi.revokeCredentialHistory(
            base,
            { id: item.id, revision: item.revision },
            key,
            controller.signal
          );
          onNotifyRef.current?.(
            tRef.current('monitoring.credential_history.toast_revoke_success'),
            'success'
          );
        } else if (item) {
          await usageServiceApi.confirmCredentialHistory(
            base,
            { id: item.id, revision: item.revision },
            key,
            controller.signal
          );
          onNotifyRef.current?.(
            tRef.current(
              kind === 'restore'
                ? 'monitoring.credential_history.toast_restore_success'
                : 'monitoring.credential_history.toast_confirm_success'
            ),
            'success'
          );
        }
        if (kind !== 'rescan') invalidateLinkedUsage();
        succeeded = true;
        shouldResync = true;
      } catch (error) {
        if (isAbortError(error) || !mountedRef.current || scopeKeyRef.current !== expectedScope) {
          return false;
        }
        if (isCredentialHistoryUnavailableOrUnauthorizedError(error)) {
          authBlocked = true;
          lastAuthBlockedScopeRef.current = expectedScope;
          onNotifyRef.current?.(
            tRef.current('monitoring.credential_history.error_action_failed'),
            'error'
          );
          updateCurrentScope(expectedScope, (prev) => ({
            ...prev,
            status: null,
            hasLoaded: true,
            loading: false,
            loadError: null,
            actionError: null,
            errorIsAuthOrUnsupported: true,
            pollPaused: true,
            pendingAction: null,
          }));
          return false;
        }
        if (isCredentialHistoryStaleError(error)) {
          shouldResync = true;
          onNotifyRef.current?.(
            tRef.current('monitoring.credential_history.toast_stale'),
            'warning'
          );
          updateCurrentScope(expectedScope, (prev) => ({
            ...prev,
            actionError: { key: 'monitoring.credential_history.error_stale' },
          }));
        } else {
          onNotifyRef.current?.(
            tRef.current('monitoring.credential_history.error_action_failed'),
            'error'
          );
          updateCurrentScope(expectedScope, (prev) => ({
            ...prev,
            actionError: { key: 'monitoring.credential_history.error_action_failed' },
          }));
        }
      } finally {
        if (actionAbortRef.current === controller) {
          actionAbortRef.current = null;
        }
        actionInFlightRef.current = false;
        if (!authBlocked) {
          updateCurrentScope(expectedScope, (prev) => ({
            ...prev,
            pendingAction: null,
          }));
        }
      }

      if (shouldResync && mountedRef.current && scopeKeyRef.current === expectedScope) {
        await runRead(expectedScope, { force: true, clearActionError: succeeded });
      }
      return succeeded;
    },
    [runRead, updateCurrentScope]
  );

  const confirm = useCallback(
    (item: CredentialHistoryItem) => runMutation('confirm', item),
    [runMutation]
  );
  const revoke = useCallback(
    (item: CredentialHistoryItem) => runMutation('revoke', item),
    [runMutation]
  );
  const restore = useCallback(
    (item: CredentialHistoryItem) => runMutation('restore', item),
    [runMutation]
  );
  const rescan = useCallback(() => runMutation('rescan', null), [runMutation]);

  return {
    status: current.status,
    unavailable: current.errorIsAuthOrUnsupported,
    loading: current.loading,
    hasLoaded: current.hasLoaded,
    loadError: current.loadError,
    actionError: current.actionError,
    pendingAction: current.pendingAction,
    isPolling: shouldPoll,
    lastSyncedAtMs: current.lastSyncedAtMs,
    refresh,
    confirm,
    revoke,
    restore,
    rescan,
  };
}
