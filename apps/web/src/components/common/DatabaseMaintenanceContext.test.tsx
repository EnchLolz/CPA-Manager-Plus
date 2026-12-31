import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as UsageServiceModule from '@/services/api/usageService';
import type { UsageServiceStatus } from '@/services/api/usageService';
import { DatabaseMaintenanceProvider } from './DatabaseMaintenanceContext';
import {
  useDatabaseMaintenance,
  type DatabaseMaintenanceContextValue,
} from './useDatabaseMaintenance';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  getStatus: vi.fn(),
  runDatabaseMaintenance: vi.fn(),
  cancelDatabaseMaintenance: vi.fn(),
  authState: {
    managementKey: 'manager-admin-key',
    connectionStatus: 'connected' as 'connected' | 'disconnected',
  },
  availability: {
    checking: false,
    managerServiceAvailable: true,
    managerServiceBase: 'http://manager.local:18317',
  },
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof UsageServiceModule>();
  return {
    ...actual,
    usageServiceApi: {
      getStatus: mocks.getStatus,
      runDatabaseMaintenance: mocks.runDatabaseMaintenance,
      cancelDatabaseMaintenance: mocks.cancelDatabaseMaintenance,
    },
  };
});

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: typeof mocks.authState) => unknown) => selector(mocks.authState),
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => mocks.availability,
}));

const maintenanceStatus = (required: boolean): UsageServiceStatus => ({
  databaseMaintenance: {
    required,
    performanceDegraded: required,
    deferredIndexes: required ? 10 : 0,
    offlineJobs: required ? 1 : 0,
    reasons: required ? ['deferred_indexes', 'offline_derived_cleanup'] : [],
    command: required ? 'cleanup-derived' : undefined,
  },
});

let renderer: ReactTestRenderer | null = null;
const contextObserver = vi.fn<(value: DatabaseMaintenanceContextValue) => void>();

function Probe() {
  const value = useDatabaseMaintenance();
  useEffect(() => contextObserver(value), [value]);
  return null;
}

const latestContext = () => {
  const calls = contextObserver.mock.calls;
  return calls[calls.length - 1]?.[0];
};

beforeEach(() => {
  contextObserver.mockReset();
  mocks.getStatus.mockReset();
  mocks.runDatabaseMaintenance.mockReset();
  mocks.cancelDatabaseMaintenance.mockReset();
  mocks.authState.managementKey = 'manager-admin-key';
  mocks.authState.connectionStatus = 'connected';
  vi.stubGlobal('window', {
    setInterval: vi.fn(() => 1),
    clearInterval: vi.fn(),
  });
  vi.stubGlobal('document', {
    visibilityState: 'visible',
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});

afterEach(() => {
  if (renderer) {
    act(() => renderer?.unmount());
    renderer = null;
  }
  vi.unstubAllGlobals();
});

describe('DatabaseMaintenanceProvider', () => {
  it.each(['pending', 'running', 'paused', 'verifying'] as const)('polls every ten seconds while %s and returns to the idle interval', async (status) => {
    const backfill = { status, totalEvents: 100, hotCopiedEvents: 10, copiedEvents: 20, skippedDuplicates: 0, percent: 20, hotCutoffTimestampMs: 1, updatedAtMs: 1, canRemoveSourceMount: false };
    mocks.getStatus.mockResolvedValueOnce({ historicalBackfill: backfill }).mockResolvedValueOnce({ historicalBackfill: { ...backfill, status: 'completed' } }).mockResolvedValueOnce({ historicalBackfill: { ...backfill, status: 'failed' } });
    await act(async () => { renderer = create(<DatabaseMaintenanceProvider><Probe /></DatabaseMaintenanceProvider>); await Promise.resolve(); await Promise.resolve(); });
    expect(mocks.getStatus).toHaveBeenCalledTimes(1);
    expect(window.setInterval).toHaveBeenLastCalledWith(expect.any(Function), 10_000);
    await act(async () => { await latestContext()?.refresh(); });
    expect(window.setInterval).toHaveBeenLastCalledWith(expect.any(Function), 60_000);
    await act(async () => { await latestContext()?.refresh(); });
    expect(window.setInterval).toHaveBeenLastCalledWith(expect.any(Function), 60_000);
    expect(window.clearInterval).toHaveBeenCalled();
  });

  it('shares a slow in-flight poll across ticks and publishes its terminal response', async () => {
    const backfill = {
      status: 'running', totalEvents: 100, hotCopiedEvents: 10, copiedEvents: 20,
      skippedDuplicates: 0, percent: 20, hotCutoffTimestampMs: 1,
      updatedAtMs: 1, canRemoveSourceMount: false,
    } as const;
    let resolvePoll!: (status: UsageServiceStatus) => void;
    mocks.getStatus.mockResolvedValueOnce({ historicalBackfill: backfill });
    mocks.getStatus.mockImplementationOnce(() => new Promise<UsageServiceStatus>((resolve) => {
      resolvePoll = resolve;
    }));
    const tree = <DatabaseMaintenanceProvider><Probe /></DatabaseMaintenanceProvider>;
    await act(async () => { renderer = create(tree); });

    const intervals = vi.mocked(window.setInterval).mock.calls;
    const tick = intervals[intervals.length - 1][0] as () => void;
    await act(async () => { tick(); });
    await act(async () => { tick(); tick(); });
    expect(mocks.getStatus).toHaveBeenCalledTimes(2);
    expect(latestContext()?.status?.historicalBackfill?.status).toBe('running');

    await act(async () => { resolvePoll({ historicalBackfill: { ...backfill, status: 'failed' } }); });
    expect(latestContext()?.status?.historicalBackfill?.status).toBe('failed');
    expect(window.setInterval).toHaveBeenLastCalledWith(expect.any(Function), 60_000);
  });

  it('keeps archive actions blocked after a conflict until a new status request succeeds', async () => {
    let resolveOldPoll!: (status: UsageServiceStatus) => void;
    const outdatedPoll = new Promise<UsageServiceStatus>((resolve) => { resolveOldPoll = resolve; });
    mocks.getStatus
      .mockResolvedValueOnce({})
      .mockReturnValueOnce(outdatedPoll)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValueOnce({});
    await act(async () => { renderer = create(<DatabaseMaintenanceProvider><Probe /></DatabaseMaintenanceProvider>); });
    await act(async () => { void latestContext()?.refresh(); });
    await act(async () => { await latestContext()?.refresh({ archiveConflict: true }); });
    expect(latestContext()?.archiveBlockedByConflict).toBe(true);
    expect(latestContext()?.error).toBe('temporary failure');
    await act(async () => { resolveOldPoll({}); });
    expect(latestContext()?.archiveBlockedByConflict).toBe(true);
    await act(async () => { await latestContext()?.refresh(); });
    expect(latestContext()?.archiveBlockedByConflict).toBe(false);
  });

  it('never exposes the previous credential snapshot on the next scope render', async () => {
    const observed = vi.fn<(status: UsageServiceStatus | null) => void>();
    function RenderProbe() {
      observed(useDatabaseMaintenance().status);
      return null;
    }
    mocks.getStatus.mockResolvedValueOnce(maintenanceStatus(true))
      .mockResolvedValueOnce(maintenanceStatus(false));
    const tree = () => <DatabaseMaintenanceProvider><RenderProbe /></DatabaseMaintenanceProvider>;
    await act(async () => { renderer = create(tree()); });
    expect(observed).toHaveBeenLastCalledWith(maintenanceStatus(true));
    observed.mockClear();
    mocks.authState.managementKey = 'new-credential';
    await act(async () => { renderer?.update(tree()); });
    expect(observed.mock.calls[0]).toEqual([null]);
    expect(observed).toHaveBeenLastCalledWith(maintenanceStatus(false));
    expect(mocks.getStatus).toHaveBeenLastCalledWith('http://manager.local:18317', 'new-credential', 'database-maintenance');
  });

  it('loads degraded metadata and recovers automatically after cleanup is observed', async () => {
    mocks.getStatus
      .mockResolvedValueOnce(maintenanceStatus(true))
      .mockResolvedValueOnce(maintenanceStatus(false));

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mocks.getStatus).toHaveBeenCalledWith(
      'http://manager.local:18317',
      'manager-admin-key',
      'database-maintenance'
    );
    expect(latestContext()?.status?.databaseMaintenance).toMatchObject({
      required: true,
      deferredIndexes: 10,
      offlineJobs: 1,
    });

    await act(async () => {
      await latestContext()?.refresh();
    });

    expect(latestContext()?.status?.databaseMaintenance).toEqual({
      required: false,
      performanceDegraded: false,
      deferredIndexes: 0,
      offlineJobs: 0,
      reasons: [],
    });
  });

  it('retains the last warning when a later bounded status request fails transiently', async () => {
    mocks.getStatus
      .mockResolvedValueOnce(maintenanceStatus(true))
      .mockRejectedValueOnce(new Error('temporary status failure'));

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      await latestContext()?.refresh();
    });

    expect(latestContext()?.status?.databaseMaintenance?.required).toBe(true);
    expect(latestContext()?.error).toBe('temporary status failure');
  });

  it('clears the previous server state immediately when the connection identity changes', async () => {
    let resolvePendingStatus: ((status: UsageServiceStatus) => void) | undefined;
    mocks.getStatus
      .mockResolvedValueOnce(maintenanceStatus(true))
      .mockImplementationOnce(
        () =>
          new Promise<UsageServiceStatus>((resolve) => {
            resolvePendingStatus = resolve;
          })
      );

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(latestContext()?.status?.databaseMaintenance?.required).toBe(true);

    await act(async () => {
      void latestContext()?.refresh();
      await Promise.resolve();
    });
    expect(latestContext()?.status?.databaseMaintenance?.required).toBe(true);

    mocks.authState.connectionStatus = 'disconnected';
    await act(async () => {
      renderer?.update(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
    });

    expect(latestContext()?.status).toBeNull();
    expect(latestContext()?.error).toBe('');

    await act(async () => {
      resolvePendingStatus?.(maintenanceStatus(true));
      await Promise.resolve();
    });
    expect(latestContext()?.status).toBeNull();
    expect(mocks.getStatus).toHaveBeenCalledTimes(2);
  });

  it.each(['auto_pending', 'running', 'pausing'] as const)(
    'polls every two seconds while execution state is %s and skips ticks while hidden',
    async (state) => {
      const activeStatus: UsageServiceStatus = {
        databaseMaintenance: {
          required: true,
          performanceDegraded: true,
          deferredIndexes: 2,
          offlineJobs: 0,
          reasons: ['deferred_indexes'],
          execution: {
            operationId: 'dm-1',
            state,
            mode: 'auto',
            eligibility: 'auto',
            onlineEligibleCount: 2,
            offlineOnlyCount: 0,
            dbSizeBytes: 1024,
            walSizeBytes: 256,
            diskSpaceOk: true,
            subscribeGapWarning: false,
            totalSteps: 2,
            completedSteps: 1,
            currentStepKind: 'query_index',
            canStart: false,
            canCancel: state !== 'pausing',
            cancelRequested: state === 'pausing',
            blockedReasonCode: '',
            lastErrorCode: '',
            startedAtMs: 1,
            updatedAtMs: 2,
            finishedAtMs: 0,
          },
        },
      };
      mocks.getStatus.mockResolvedValueOnce(activeStatus);
      await act(async () => {
        renderer = create(
          <DatabaseMaintenanceProvider>
            <Probe />
          </DatabaseMaintenanceProvider>
        );
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(window.setInterval).toHaveBeenLastCalledWith(expect.any(Function), 2_000);

      vi.stubGlobal('document', {
        visibilityState: 'hidden',
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      });
      const intervals = vi.mocked(window.setInterval).mock.calls;
      const tick = intervals[intervals.length - 1][0] as () => void;
      await act(async () => {
        tick();
      });
      expect(mocks.getStatus).toHaveBeenCalledTimes(1);
    }
  );

  it('updates snapshot immediately on run/cancel and blocks stale in-flight status polls', async () => {
    const idleMaintenance = {
      required: true,
      performanceDegraded: true,
      deferredIndexes: 2,
      offlineJobs: 0,
      reasons: ['deferred_indexes'],
      execution: {
        operationId: '',
        state: 'idle' as const,
        mode: 'manual' as const,
        eligibility: 'manual_recommended' as const,
        onlineEligibleCount: 2,
        offlineOnlyCount: 0,
        dbSizeBytes: 2048,
        walSizeBytes: 512,
        diskSpaceOk: true,
        subscribeGapWarning: false,
        totalSteps: 2,
        completedSteps: 0,
        canStart: true,
        canCancel: false,
        cancelRequested: false,
        blockedReasonCode: '',
        lastErrorCode: '',
        startedAtMs: 0,
        updatedAtMs: 0,
        finishedAtMs: 0,
      },
    };
    const runningMaintenance = {
      ...idleMaintenance,
      execution: {
        ...idleMaintenance.execution,
        operationId: 'dm-99',
        state: 'running' as const,
        canStart: false,
        canCancel: true,
      },
    };
    const pausingMaintenance = {
      ...runningMaintenance,
      execution: {
        ...runningMaintenance.execution,
        state: 'pausing' as const,
        canCancel: false,
        cancelRequested: true,
      },
    };
    let resolveStalePoll!: (status: UsageServiceStatus) => void;
    mocks.getStatus
      .mockResolvedValueOnce({ databaseMaintenance: idleMaintenance })
      .mockImplementationOnce(
        () =>
          new Promise<UsageServiceStatus>((resolve) => {
            resolveStalePoll = resolve;
          })
      );
    mocks.runDatabaseMaintenance.mockResolvedValueOnce({ databaseMaintenance: runningMaintenance });
    mocks.cancelDatabaseMaintenance.mockResolvedValueOnce({
      databaseMaintenance: pausingMaintenance,
    });

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      latestContext()?.setBannerCollapsed?.(true);
      void latestContext()?.refresh();
    });
    await act(async () => {
      await latestContext()?.runMaintenance?.({ acknowledgeSubscribeGap: true });
    });
    expect(latestContext()?.status?.databaseMaintenance?.execution?.state).toBe('running');
    expect(latestContext()?.bannerCollapsed).toBe(false);

    await act(async () => {
      resolveStalePoll({ databaseMaintenance: idleMaintenance });
      await Promise.resolve();
    });
    expect(latestContext()?.status?.databaseMaintenance?.execution?.state).toBe('running');

    await act(async () => {
      await latestContext()?.cancelMaintenance?.();
    });
    expect(mocks.cancelDatabaseMaintenance).toHaveBeenCalledWith(
      'http://manager.local:18317',
      'manager-admin-key',
      'dm-99'
    );
    expect(latestContext()?.status?.databaseMaintenance?.execution?.state).toBe('pausing');
    expect(latestContext()?.status?.databaseMaintenance?.execution?.cancelRequested).toBe(true);
  });

  it('applies returned maintenance snapshot and error code on 409 conflicts and refreshes on operation_mismatch', async () => {
    const conflictMaintenance = {
      required: true,
      performanceDegraded: true,
      deferredIndexes: 1,
      offlineJobs: 0,
      reasons: ['deferred_indexes'],
      execution: {
        operationId: 'dm-1',
        state: 'idle' as const,
        mode: 'manual' as const,
        eligibility: 'manual_recommended' as const,
        onlineEligibleCount: 1,
        offlineOnlyCount: 0,
        dbSizeBytes: 1000,
        walSizeBytes: 200,
        diskSpaceOk: true,
        subscribeGapWarning: true,
        totalSteps: 1,
        completedSteps: 0,
        canStart: true,
        canCancel: false,
        cancelRequested: false,
        blockedReasonCode: 'subscribe_mode',
        lastErrorCode: '',
        startedAtMs: 0,
        updatedAtMs: 0,
        finishedAtMs: 0,
      },
    };
    mocks.getStatus
      .mockResolvedValueOnce({ databaseMaintenance: { ...conflictMaintenance, execution: { ...conflictMaintenance.execution, subscribeGapWarning: false } } })
      .mockResolvedValueOnce({ databaseMaintenance: conflictMaintenance });
    mocks.runDatabaseMaintenance.mockRejectedValueOnce(
      Object.assign(new Error('ack required'), {
        code: 'subscribe_gap_ack_required',
        data: { databaseMaintenance: conflictMaintenance },
      })
    );
    mocks.cancelDatabaseMaintenance.mockRejectedValueOnce(
      Object.assign(new Error('mismatch'), {
        code: 'operation_mismatch',
      })
    );

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      await latestContext()?.runMaintenance?.();
    });
    expect(latestContext()?.actionErrorCode).toBe('subscribe_gap_ack_required');
    expect(latestContext()?.status?.databaseMaintenance?.execution?.subscribeGapWarning).toBe(true);

    await act(async () => {
      await latestContext()?.cancelMaintenance?.();
    });
    expect(mocks.getStatus).toHaveBeenCalledTimes(2);
    expect(latestContext()?.actionErrorCode).toBe('operation_mismatch');
  });

  it('prevents a late-arriving POST 202 running snapshot from regressing a newer completed GET for the same operationId', async () => {
    let resolveRun!: (value: { databaseMaintenance: Record<string, unknown> }) => void;
    const runPromise = new Promise<{ databaseMaintenance: Record<string, unknown> }>((resolve) => {
      resolveRun = resolve;
    });
    const runningSnapshot = {
      required: true,
      performanceDegraded: true,
      deferredIndexes: 2,
      offlineJobs: 0,
      reasons: ['deferred_indexes'],
      execution: {
        operationId: 'dm-mono-1',
        state: 'running',
        mode: 'manual',
        eligibility: 'manual_recommended',
        onlineEligibleCount: 2,
        offlineOnlyCount: 0,
        dbSizeBytes: 1024,
        walSizeBytes: 0,
        diskSpaceOk: true,
        subscribeGapWarning: false,
        totalSteps: 2,
        completedSteps: 0,
        currentStepKind: 'query_index',
        canStart: false,
        canCancel: true,
        cancelRequested: false,
        blockedReasonCode: '',
        lastErrorCode: '',
        startedAtMs: 1000,
        updatedAtMs: 1000,
        finishedAtMs: 0,
      },
    };
    const completedSnapshot = {
      required: false,
      performanceDegraded: false,
      deferredIndexes: 0,
      offlineJobs: 0,
      reasons: [],
      execution: {
        ...runningSnapshot.execution,
        state: 'completed',
        onlineEligibleCount: 0,
        completedSteps: 2,
        canCancel: false,
        updatedAtMs: 2000,
        finishedAtMs: 2000,
      },
    };
    mocks.getStatus
      .mockResolvedValueOnce({ databaseMaintenance: { ...runningSnapshot, execution: { ...runningSnapshot.execution, operationId: '', state: 'idle', canStart: true, canCancel: false } } })
      .mockResolvedValueOnce({ databaseMaintenance: completedSnapshot });
    mocks.runDatabaseMaintenance.mockReturnValueOnce(runPromise);

    await act(async () => {
      renderer = create(
        <DatabaseMaintenanceProvider>
          <Probe />
        </DatabaseMaintenanceProvider>
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    let runCall!: Promise<unknown>;
    await act(async () => {
      runCall = latestContext()?.runMaintenance?.() ?? Promise.resolve(null);
      await latestContext()?.refresh();
    });
    expect(latestContext()?.status?.databaseMaintenance?.execution?.state).toBe('completed');

    await act(async () => {
      resolveRun({ databaseMaintenance: runningSnapshot });
      await runCall;
    });
    expect(latestContext()?.status?.databaseMaintenance?.execution?.state).toBe('completed');
    expect(latestContext()?.status?.databaseMaintenance?.execution?.completedSteps).toBe(2);
  });
});
