import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { TFunction } from 'i18next';
import type {
  CredentialHistoryItem,
  CredentialHistoryStatus,
} from '@/services/api/credentialHistory';
import { usageServiceApi } from '@/services/api/usageService';
import {
  CREDENTIAL_HISTORY_POLL_INTERVAL_MS,
  useCredentialHistory,
  type UseCredentialHistoryOptions,
  type UseCredentialHistoryResult,
} from './useCredentialHistory';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('@/services/api/usageService', () => ({
  normalizeUsageServiceBase: (base: string) => base.replace(/\/+$/, ''),
  usageServiceApi: {
    getCredentialHistory: vi.fn(),
    confirmCredentialHistory: vi.fn(),
    revokeCredentialHistory: vi.fn(),
    rescanCredentialHistory: vi.fn(),
  },
}));

const t = ((key: string) => key) as TFunction;

const makeItem = (overrides: Partial<CredentialHistoryItem> = {}): CredentialHistoryItem => ({
  id: 'h-1',
  provider: 'codex',
  account: 'al***@example.com',
  oldIndex: 'old***1',
  newIndex: 'new***2',
  state: 'needs_review',
  reason: 'ambiguous_generations',
  oldCalls: 4,
  newCalls: 9,
  oldTokens: 400,
  newTokens: 900,
  oldFirstMs: 1_700_000_000_000,
  oldLastMs: 1_700_000_100_000,
  newFirstMs: 1_700_000_200_000,
  newLastMs: 1_700_000_300_000,
  revision: 2,
  ...overrides,
});

const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
};

const flushMicrotasks = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
};

function Harness({
  onResult,
  ...props
}: Omit<UseCredentialHistoryOptions, 't' | 'onNotify'> & {
  onNotify: NonNullable<UseCredentialHistoryOptions['onNotify']>;
  onResult: (value: UseCredentialHistoryResult) => void;
}) {
  const result = useCredentialHistory({ ...props, t });
  useEffect(() => {
    onResult(result);
  });
  return null;
}

describe('useCredentialHistory', () => {
  let latest: UseCredentialHistoryResult | null = null;
  let renderer: ReactTestRenderer | null = null;
  const notify = vi.fn();
  const capture = (value: UseCredentialHistoryResult) => {
    latest = value;
  };

  const mount = async (props: Omit<UseCredentialHistoryOptions, 't' | 'onNotify'>) => {
    await act(async () => {
      renderer = create(<Harness {...props} onNotify={notify} onResult={capture} />);
    });
    await flushMicrotasks();
  };

  const update = async (props: Omit<UseCredentialHistoryOptions, 't' | 'onNotify'>) => {
    await act(async () => {
      renderer?.update(<Harness {...props} onNotify={notify} onResult={capture} />);
    });
    await flushMicrotasks();
  };
  beforeEach(() => {
    vi.useFakeTimers();
    latest = null;
    renderer = null;
    notify.mockReset();
    vi.mocked(usageServiceApi.getCredentialHistory).mockReset();
    vi.mocked(usageServiceApi.confirmCredentialHistory).mockReset();
    vi.mocked(usageServiceApi.revokeCredentialHistory).mockReset();
    vi.mocked(usageServiceApi.rescanCredentialHistory).mockReset();
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
    }
    vi.useRealTimers();
  });

  it('requests full account names only on demand and discards a late response after masking', async () => {
    const pending = deferred<CredentialHistoryStatus>();
    const masked: CredentialHistoryStatus = { state: 'complete', revision: 2, items: [makeItem()] };
    const full = { ...masked, items: [makeItem({ fullAccount: 'synthetic-alice@example.test' })] };
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce(masked)
      .mockResolvedValueOnce(full)
      .mockReturnValueOnce(pending.promise);
    const scope = {
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'test-key',
      active: true,
    };
    await mount(scope);
    expect(usageServiceApi.getCredentialHistory).toHaveBeenNthCalledWith(
      1,
      scope.serviceBase,
      scope.managementKey,
      expect.any(AbortSignal)
    );
    await update({ ...scope, displayMode: 'full' });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenNthCalledWith(
      2,
      scope.serviceBase,
      scope.managementKey,
      expect.any(AbortSignal),
      { displayMode: 'full' }
    );
    expect(latest?.status?.items[0]?.fullAccount).toBe('synthetic-alice@example.test');
    await update({ ...scope, displayMode: 'masked' });
    expect(latest?.status?.items[0]?.fullAccount).toBeUndefined();
    await update({ ...scope, displayMode: 'full' });
    const signal = vi.mocked(usageServiceApi.getCredentialHistory).mock.calls[2][2];
    await update({ ...scope, displayMode: 'masked' });
    expect(signal?.aborted).toBe(true);
    await act(async () => pending.resolve(full));
    expect(latest?.status).toEqual(masked);
  });

  it('returns an empty snapshot without polling on a fresh install', async () => {
    vi.mocked(usageServiceApi.getCredentialHistory).mockResolvedValueOnce({
      state: 'idle',
      revision: 0,
      items: [],
    });

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test/',
      managementKey: 'admin-key',
      active: true,
    });

    expect(latest?.status).toEqual({ state: 'idle', revision: 0, items: [] });
    expect(latest?.isPolling).toBe(false);
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);

    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS * 3);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);
  });

  it('settles an interrupted refresh and rejects a retained action after unmount', async () => {
    const scope = {
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'key',
      active: true,
    };
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce({ state: 'complete', revision: 1, items: [] })
      .mockImplementationOnce(() => new Promise(() => {}));
    await mount(scope);
    await act(async () => {
      void latest?.refresh();
    });
    expect(latest?.loading).toBe(true);
    await update({ ...scope, active: false });
    await update(scope);
    expect(latest?.loading).toBe(false);
    const rescan = latest!.rescan;
    await act(async () => {
      renderer?.unmount();
    });
    expect(await rescan()).toBe(false);
    expect(usageServiceApi.rescanCredentialHistory).not.toHaveBeenCalled();
  });

  it('does not fetch when disabled', async () => {
    await mount({
      enabled: false,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });
    expect(usageServiceApi.getCredentialHistory).not.toHaveBeenCalled();
    expect(latest?.status).toBeNull();
  });

  it('polls while scanning, stops when complete, and pauses when tab becomes inactive', async () => {
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce({ state: 'scanning', revision: 1, items: [] })
      .mockResolvedValueOnce({ state: 'scanning', revision: 2, items: [makeItem()] })
      .mockResolvedValueOnce({
        state: 'complete',
        revision: 3,
        items: [makeItem({ state: 'auto_linked', reason: 'stable_account_match', revision: 3 })],
      });

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });

    expect(latest?.status?.state).toBe('scanning');
    expect(latest?.isPolling).toBe(true);

    // Pause polling while hidden.
    await update({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: false,
    });
    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS * 2);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);

    // Returning catches up immediately.
    await update({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(2);
    expect(latest?.isPolling).toBe(true);

    // Next poll transitions to complete and stops polling.
    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS);
    });
    await flushMicrotasks();
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(3);
    expect(latest?.status?.state).toBe('complete');
    expect(latest?.isPolling).toBe(false);

    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS * 3);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(3);
  });

  it('drops stale out-of-order GET responses after a newer scope or mutation', async () => {
    const firstGet = deferred<CredentialHistoryStatus>();
    const secondGet = deferred<CredentialHistoryStatus>();
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockReturnValueOnce(firstGet.promise)
      .mockReturnValueOnce(secondGet.promise);

    await mount({
      enabled: true,
      serviceBase: 'https://manager-a.test',
      managementKey: 'key-a',
      active: true,
    });

    await update({
      enabled: true,
      serviceBase: 'https://manager-b.test',
      managementKey: 'key-b',
      active: true,
    });

    await act(async () => {
      secondGet.resolve({
        state: 'complete',
        revision: 5,
        items: [makeItem({ id: 'b-1', revision: 5 })],
      });
      await Promise.resolve();
    });
    await act(async () => {
      firstGet.resolve({
        state: 'complete',
        revision: 1,
        items: [makeItem({ id: 'a-stale', revision: 1 })],
      });
      await Promise.resolve();
    });

    expect(latest?.status?.items.map((item) => item.id)).toEqual(['b-1']);
    expect(latest?.status?.revision).toBe(5);
  });

  it('silently hides and stops retrying on 401/403/404 for the current scope', async () => {
    vi.mocked(usageServiceApi.getCredentialHistory).mockRejectedValueOnce(
      Object.assign(new Error('unauthorized'), { status: 401 })
    );

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'panel-key',
      active: true,
    });

    expect(latest?.status).toBeNull();
    expect(latest?.unavailable).toBe(true);
    expect(latest?.loadError).toBeNull();
    expect(latest?.isPolling).toBe(false);
    expect(notify).not.toHaveBeenCalled();

    await act(async () => {
      await latest?.refresh();
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);
  });

  it('pauses polling on 500 error while retaining prior items for recovery', async () => {
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce({
        state: 'scanning',
        revision: 1,
        items: [makeItem({ id: 'keep-me' })],
      })
      .mockRejectedValueOnce(Object.assign(new Error('boom'), { status: 500 }))
      .mockResolvedValueOnce({
        state: 'complete',
        revision: 2,
        items: [makeItem({ id: 'keep-me', state: 'auto_linked', revision: 2 })],
      });

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });
    expect(latest?.isPolling).toBe(true);

    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS);
    });
    await flushMicrotasks();

    expect(latest?.status?.items[0]?.id).toBe('keep-me');
    expect(latest?.loadError).toEqual({ key: 'monitoring.credential_history.error_load_failed' });
    expect(latest?.isPolling).toBe(false);

    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS * 3);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(2);

    await act(async () => {
      await latest?.refresh();
    });
    expect(latest?.loadError).toBeNull();
    expect(latest?.status?.state).toBe('complete');
  });

  it('handles 409 stale on confirm by warning and immediately resyncing latest revision', async () => {
    const initial = makeItem({ id: 'h-1', state: 'needs_review', revision: 2 });
    const updated = makeItem({
      id: 'h-1',
      state: 'confirmed',
      reason: 'operator_confirmed',
      revision: 3,
    });
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce({ state: 'complete', revision: 2, items: [initial] })
      .mockResolvedValueOnce({ state: 'complete', revision: 3, items: [updated] });
    vi.mocked(usageServiceApi.confirmCredentialHistory).mockRejectedValueOnce(
      Object.assign(new Error('stale'), { status: 409 })
    );

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });

    let result = true;
    await act(async () => {
      result = (await latest?.confirm(initial)) ?? true;
    });

    expect(result).toBe(false);
    expect(notify).toHaveBeenCalledWith('monitoring.credential_history.toast_stale', 'warning');
    expect(latest?.actionError).toEqual({ key: 'monitoring.credential_history.error_stale' });
    expect(latest?.status?.items[0]).toMatchObject({ state: 'confirmed', revision: 3 });
  });

  it('backs off unchanged waiting polls and preserves status identity on background scanning polls', async () => {
    const waitingStatus: CredentialHistoryStatus = { state: 'waiting', revision: 0, items: [] };
    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce(waitingStatus)
      .mockResolvedValueOnce(waitingStatus)
      .mockResolvedValueOnce(waitingStatus);

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });

    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);
    expect(latest?.loading).toBe(false);

    await act(async () => {
      vi.advanceTimersByTime(CREDENTIAL_HISTORY_POLL_INTERVAL_MS);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(1);

    await act(async () => {
      vi.advanceTimersByTime(2_500);
    });
    await flushMicrotasks();
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(2);
    expect(latest?.loading).toBe(false);
    const firstRef = latest?.status;

    // Unchanged waiting snapshot backs off to 15s instead of repeating at 2.5s/5s.
    await act(async () => {
      vi.advanceTimersByTime(14_999);
    });
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(2);

    await act(async () => {
      vi.advanceTimersByTime(1);
    });
    await flushMicrotasks();
    expect(usageServiceApi.getCredentialHistory).toHaveBeenCalledTimes(3);
    expect(latest?.status).toBe(firstRef);
  });

  it('blocks confirm/restore on conflicts, explicit revocations, and revision 0, and syncs valid actions', async () => {
    const blocked = makeItem({ id: 'blk', state: 'blocked', reason: 'identity_conflict' });
    const explicitRevoked = makeItem({
      id: 'er',
      state: 'revoked',
      reason: 'existing_lineage_revoked',
    });
    const revokedConflict = makeItem({
      id: 'rc',
      state: 'revoked',
      reason: 'existing_lineage_conflict',
    });
    const zeroRevision = makeItem({
      id: 'zr',
      state: 'needs_review',
      reason: 'ambiguous_generations',
      revision: 0,
    });
    const operatorRevoked = makeItem({
      id: 'rv',
      state: 'revoked',
      reason: 'operator_revoked',
      revision: 4,
    });

    vi.mocked(usageServiceApi.getCredentialHistory)
      .mockResolvedValueOnce({
        state: 'complete',
        revision: 4,
        items: [blocked, explicitRevoked, revokedConflict, zeroRevision, operatorRevoked],
      })
      .mockResolvedValueOnce({
        state: 'complete',
        revision: 5,
        items: [
          blocked,
          explicitRevoked,
          revokedConflict,
          zeroRevision,
          { ...operatorRevoked, state: 'confirmed', reason: 'operator_confirmed', revision: 5 },
        ],
      })
      .mockResolvedValueOnce({
        state: 'scanning',
        revision: 6,
        items: [
          blocked,
          explicitRevoked,
          revokedConflict,
          zeroRevision,
          { ...operatorRevoked, state: 'confirmed', reason: 'operator_confirmed', revision: 5 },
        ],
      });
    vi.mocked(usageServiceApi.confirmCredentialHistory).mockResolvedValueOnce({ ok: true });
    vi.mocked(usageServiceApi.rescanCredentialHistory).mockResolvedValueOnce({ ok: true });

    await mount({
      enabled: true,
      serviceBase: 'https://manager.test',
      managementKey: 'admin-key',
      active: true,
    });

    expect(await latest?.confirm(blocked)).toBe(false);
    expect(await latest?.confirm(zeroRevision)).toBe(false);
    expect(await latest?.restore(explicitRevoked)).toBe(false);
    expect(await latest?.restore(revokedConflict)).toBe(false);
    expect(usageServiceApi.confirmCredentialHistory).not.toHaveBeenCalled();

    await act(async () => {
      await latest?.restore(operatorRevoked);
    });
    expect(usageServiceApi.confirmCredentialHistory).toHaveBeenCalledWith(
      'https://manager.test',
      { id: 'rv', revision: 4 },
      'admin-key',
      expect.any(AbortSignal)
    );
    expect(latest?.status?.items[4]?.state).toBe('confirmed');

    await act(async () => {
      await latest?.rescan();
    });
    expect(usageServiceApi.rescanCredentialHistory).toHaveBeenCalledTimes(1);
    expect(latest?.isPolling).toBe(true);
  });
});
