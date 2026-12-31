import axios, { AxiosError, AxiosHeaders } from 'axios';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { getUsageServiceErrorCode, usageServiceApi } from './usageService';

const axiosError = (status: number, data: unknown) =>
  new AxiosError(
    `Request failed with status code ${status}`,
    'ERR_BAD_RESPONSE',
    undefined,
    undefined,
    {
      data,
      status,
      statusText: 'Error',
      headers: {},
      config: { headers: new AxiosHeaders() },
    }
  );

describe('usageService database maintenance API', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('starts online maintenance with acknowledgeSubscribeGap defaulting to false and passes true when confirmed', async () => {
    const maintenance = {
      required: true,
      performanceDegraded: true,
      deferredIndexes: 2,
      offlineJobs: 0,
      reasons: ['deferred_indexes'],
      execution: {
        operationId: 'dm-1',
        state: 'running' as const,
        mode: 'manual' as const,
        eligibility: 'manual_recommended' as const,
        onlineEligibleCount: 2,
        offlineOnlyCount: 0,
        dbSizeBytes: 1024,
        walSizeBytes: 256,
        diskSpaceOk: true,
        subscribeGapWarning: false,
        totalSteps: 2,
        completedSteps: 0,
        currentStepKind: 'query_index' as const,
        canStart: false,
        canCancel: true,
        cancelRequested: false,
        blockedReasonCode: '',
        lastErrorCode: '',
        startedAtMs: 1,
        updatedAtMs: 1,
        finishedAtMs: 0,
      },
    };
    const post = vi
      .spyOn(axios, 'post')
      .mockResolvedValueOnce({ data: { databaseMaintenance: maintenance } })
      .mockResolvedValueOnce({ data: { databaseMaintenance: maintenance } });

    const first = await usageServiceApi.runDatabaseMaintenance(
      'https://manager.test',
      'admin-key'
    );
    expect(first.databaseMaintenance.execution?.operationId).toBe('dm-1');
    expect(post).toHaveBeenNthCalledWith(
      1,
      'https://manager.test/usage-service/database-maintenance/run',
      { acknowledgeSubscribeGap: false },
      expect.objectContaining({ headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }) })
    );

    await usageServiceApi.runDatabaseMaintenance('https://manager.test', 'admin-key', {
      acknowledgeSubscribeGap: true,
    });
    expect(post).toHaveBeenNthCalledWith(
      2,
      'https://manager.test/usage-service/database-maintenance/run',
      { acknowledgeSubscribeGap: true },
      expect.objectContaining({ headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }) })
    );
  });

  it('cancels remaining steps with operationId and does not retry POST on 503', async () => {
    const post = vi
      .spyOn(axios, 'post')
      .mockResolvedValueOnce({ data: { databaseMaintenance: { required: true, performanceDegraded: true, deferredIndexes: 1, offlineJobs: 0, reasons: [] } } })
      .mockRejectedValueOnce(
        axiosError(503, { code: 'database_maintenance_active' })
      );

    await usageServiceApi.cancelDatabaseMaintenance('https://manager.test', 'admin-key', 'dm-42');
    expect(post).toHaveBeenNthCalledWith(
      1,
      'https://manager.test/usage-service/database-maintenance/cancel',
      { operationId: 'dm-42' },
      expect.any(Object)
    );

    await expect(
      usageServiceApi.runDatabaseMaintenance('https://manager.test', 'admin-key')
    ).rejects.toMatchObject({
      code: 'database_maintenance_active',
      status: 503,
      message: 'Database index optimization is in progress. Please try again shortly (AI inference is unaffected).',
    });
    expect(post).toHaveBeenCalledTimes(2);
  });

  it('extracts 409/422 maintenance error codes without fabricating database_maintenance_active for generic 503', () => {
    for (const code of [
      'database_maintenance_active',
      'self_update_active',
      'archive_active',
      'historical_backfill_active',
      'subscribe_gap_ack_required',
      'offline_maintenance_required',
      'insufficient_disk_space',
      'startup_write_freeze',
      'operation_mismatch',
    ]) {
      expect(getUsageServiceErrorCode(axiosError(409, { code, error: 'conflict' }))).toBe(code);
    }

    expect(getUsageServiceErrorCode(axiosError(503, { error: 'busy' }))).toBe('');
  });
});
