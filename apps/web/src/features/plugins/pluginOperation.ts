import { pluginsApi, pluginStoreApi, type ApiClientRequestScope } from '@/services/api';
import type { PluginDeleteResult, PluginStoreInstallResult, PluginStoreResponse } from '@/types';
import { isRecord } from '@/utils/helpers';
import {
  formatSnapshotValidationMessage,
  isTerminalCpaInstallRejection,
  validatePluginOperationSnapshot,
  validatePostDeleteReinstallTarget,
  type PluginOperationSnapshot,
  type SnapshotValidationFailureCode,
} from './pluginStoreLogic';
import { pollPluginOperation, type OperationRead } from './pluginPolling';
import {
  checkDeleteReceipt,
  checkInstallReceipt,
  observedChange,
  verifiedRuntime,
  type PluginOperationResult,
} from './pluginOperationResult';

interface OperationContext {
  requestScope: ApiClientRequestScope;
  signal: AbortSignal;
  current: () => boolean;
  scopeKey: () => string;
  publish: (store: PluginStoreResponse) => void;
  onWrite: () => void;
  onProgress: (result: PluginOperationResult) => void;
}

function classifyFailure(error: unknown, deleting: boolean) {
  const response = isRecord(error) ? error : {};
  const data = isRecord(response.data)
    ? response.data
    : isRecord(response.details)
      ? response.details
      : {};
  if (response.status === 401 || response.status === 403) throw error;
  if (
    response.status === 409 &&
    (data.restart_required === true ||
      data.error === 'plugin_update_requires_restart' ||
      data.error === 'plugin_delete_requires_restart')
  )
    return 'locked';
  if (data.error === 'config_save_failed') return 'save_failed';
  if (deleting && (data.error === 'plugin_not_found' || data.error === 'invalid_plugin_id'))
    return 'rejected';
  if (!deleting && isTerminalCpaInstallRejection(error)) return 'rejected';
  return 'unknown';
}

// Only these two call sites mutate CPA. Every failure path after a write is read-only.
export async function runPluginOperation(
  s: PluginOperationSnapshot,
  ctx: OperationContext
): Promise<PluginOperationResult | SnapshotValidationFailureCode | undefined> {
  const { requestScope, signal, scopeKey, publish } = ctx;
  const current = () => !signal.aborted && ctx.current() && scopeKey() === s.scopeKey;
  const read = (done: (state: OperationRead) => boolean = () => true) =>
    pollPluginOperation(requestScope, signal, done, current);
  const base = { id: s.pluginId, targetVersion: s.targetVersion };
  if (!current()) return;
  const before = await read();
  if (!current()) return;
  if (!before.list || !before.store) return 'install_state_changed';
  const preflight = validatePluginOperationSnapshot(s, before.list, before.store, scopeKey());
  if (!before.store.unavailable?.includes('plugins')) publish(before.store);
  if (!preflight.valid) return preflight.reason;

  let runtime = before.list;
  const cleared = s.action === 'reinstall';
  if (cleared) {
    let deletion: PluginDeleteResult | undefined;
    let failure: ReturnType<typeof classifyFailure> | undefined;
    try {
      deletion = await pluginsApi.deletePlugin(s.pluginId, requestScope);
    } catch (error) {
      failure = classifyFailure(error, true);
    }
    if (!current()) return;
    ctx.onWrite();
    const fields = checkDeleteReceipt(s, deletion);
    const stage = failure === 'save_failed' ? 'delete_save_failed' : 'delete';
    let reads = 0;
    const after = await read(
      ({ list }) =>
        !failure ||
        failure === 'locked' ||
        failure === 'rejected' ||
        observedChange(s, list, stage) ||
        ++reads >= 2
    );
    if (!current()) return;
    const { list, store } = after;
    if (store && !store.unavailable?.includes('plugins')) publish(store);
    const result = { ...base, runtime: list };
    if (failure === 'rejected') return { ...result, state: 'rejected' };
    if (failure === 'locked') return { ...result, state: 'rejected', reason: 'delete_locked' };
    if (failure || fields.length) {
      return {
        ...result,
        state: observedChange(s, list, stage) ? 'partial' : 'unknown',
        fields: failure ? undefined : fields,
        reason: failure === 'save_failed' ? 'delete_save_failed' : 'delete_unknown',
      };
    }
    if (deletion?.restartRequired) return { ...result, state: 'restart', reason: 'delete_restart' };
    if (!list || !store || list.unavailable?.length || store.unavailable?.length)
      return { ...result, state: 'partial', reason: 'delete_read_failed' };
    runtime = list;
    const check = validatePostDeleteReinstallTarget(s, list, store, scopeKey());
    if (!check.valid)
      return {
        ...result,
        state: 'partial',
        reason: check.reason === 'delete_incomplete' ? 'residual' : 'drift',
      };
  }

  if (!current()) return;
  let receipt: PluginStoreInstallResult | undefined;
  let failure: ReturnType<typeof classifyFailure> | undefined;
  try {
    receipt = await pluginStoreApi.install(s.pluginId, {
      sourceId: s.sourceId || undefined,
      version: s.targetVersion || undefined,
      requestScope,
    });
  } catch (error) {
    failure = classifyFailure(error, false);
  }
  if (!current()) return;
  ctx.onWrite();
  const fields = checkInstallReceipt(s, receipt);
  const valid = receipt && !fields.length ? receipt : undefined;
  const result = { ...base, targetVersion: s.targetVersion || valid?.version || '', cleared };
  if (valid)
    ctx.onProgress({ ...result, runtime, state: valid.restartRequired ? 'restart' : 'submitted' });

  // A missing response can race CPA's async reload. Allow a second
  // observation under the same deadline, without retrying the mutation.
  let reads = 0;
  const { list, store } = await read(({ list, store }) => {
    if (!valid) {
      return (
        !failure ||
        failure === 'locked' ||
        failure === 'rejected' ||
        observedChange(s, list) ||
        ++reads >= 2
      );
    }
    return (
      valid.restartRequired ||
      !valid.pluginsEnabled ||
      !list ||
      !store ||
      !list.pluginsEnabled ||
      verifiedRuntime(s, valid, list, store)
    );
  });
  if (!current()) return;
  if (store && !store.unavailable?.includes('plugins')) publish(store);
  const outcome = { ...result, runtime: list };
  if (failure === 'locked' || failure === 'rejected')
    return { ...outcome, state: 'rejected', reason: failure };
  if (!valid) {
    const partial = cleared || observedChange(s, list);
    return {
      ...outcome,
      state: partial ? 'partial' : 'unknown',
      fields: failure ? undefined : fields,
      reason: failure === 'unknown' && partial ? 'install_unknown' : (failure ?? 'receipt'),
    };
  }
  if (valid.restartRequired) return { ...outcome, state: 'restart' };
  if (list && store && verifiedRuntime(s, valid, list, store))
    return { ...outcome, state: 'verified' };
  return {
    ...outcome,
    state: 'submitted',
    reason:
      !list || !store || list.unavailable?.length || store.unavailable?.length
        ? 'read_failed'
        : 'pending',
  };
}

export async function presentPluginOperation(
  snapshot: PluginOperationSnapshot,
  ctx: OperationContext & {
    t: (key: string) => string;
    notify: (message: string, kind: 'warning' | 'success' | 'error') => void;
    revoke: (error: unknown) => void;
    refresh: (result: PluginOperationResult) => void;
  }
) {
  const { t, notify, current, signal } = ctx;
  try {
    const result = await runPluginOperation(snapshot, ctx);
    if (!result || !current() || signal.aborted) return;
    if (typeof result === 'string') {
      notify(formatSnapshotValidationMessage(result, t), 'warning');
      return;
    }
    ctx.onProgress(result);
    ctx.refresh(result);
    const message = [t('plugin_operation.' + result.state)];
    if (result.reason && result.reason !== result.state)
      message.push(t('plugin_operation.' + result.reason));
    if (result.cleared && ['partial', 'unknown', 'rejected'].includes(result.state))
      message.push(t('plugin_operation.cleared'));
    notify(
      message.join(' · '),
      result.state === 'verified' ? 'success' : result.state === 'rejected' ? 'error' : 'warning'
    );
  } catch (error) {
    if (!current() || signal.aborted) return;
    if (isRecord(error) && (error.status === 401 || error.status === 403)) {
      ctx.revoke(error);
      return;
    }
    notify(t('plugin_operation.unknown'), 'warning');
  }
}
