import axios, { AxiosError, AxiosHeaders } from 'axios';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearSwrCache } from '@/services/cache/swrCache';
import {
  CREDENTIAL_HISTORY_ITEM_STATES,
  CREDENTIAL_HISTORY_REASON_CODES,
  CREDENTIAL_HISTORY_RUN_STATES,
  canConfirmCredentialHistoryItem,
  canRestoreCredentialHistoryItem,
  canRevokeCredentialHistoryItem,
  isCredentialHistoryConflictLocked,
  isCredentialHistoryRunActive,
  isCredentialHistoryStaleError,
  isCredentialHistoryUnavailableOrUnauthorizedError,
  isCredentialHistoryUpgradeWaiting,
  isSameCredentialHistoryStatus,
  isValidCredentialHistoryActionRequest,
  normalizeCredentialHistoryActionResponse,
  normalizeCredentialHistoryStatus,
  resolveCredentialHistoryReasonKey,
  resolveCredentialHistoryRunStateKey,
  resolveCredentialHistoryStateKey,
  resolveCredentialHistoryWaitingReason,
  stripCredentialHistoryFullFields,
  summarizeCredentialHistoryItems,
  type CredentialHistoryItem,
} from './credentialHistory';
import { usageServiceApi } from './usageService';

vi.mock('@/services/cache/swrCache', () => ({
  clearSwrCache: vi.fn(),
}));

const makeItem = (overrides: Partial<CredentialHistoryItem> = {}): CredentialHistoryItem => ({
  id: 'hist-1',
  provider: 'codex',
  account: 'al***@example.com',
  oldIndex: 'idx_old***1',
  newIndex: 'idx_new***9',
  state: 'needs_review',
  reason: 'ambiguous_generations',
  oldCalls: 12,
  newCalls: 25,
  oldTokens: 1200,
  newTokens: 2500,
  oldFirstMs: 1_700_000_000_000,
  oldLastMs: 1_700_000_100_000,
  newFirstMs: 1_700_000_200_000,
  newLastMs: 1_700_000_300_000,
  revision: 3,
  ...overrides,
});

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

describe('credentialHistory domain helpers', () => {
  it('validates status payloads strictly so malformed responses never look like empty installs', () => {
    expect(normalizeCredentialHistoryStatus(null)).toBeNull();
    expect(normalizeCredentialHistoryStatus({})).toBeNull();
    expect(normalizeCredentialHistoryStatus({ state: 'idle', revision: 0 })).toBeNull();
    expect(normalizeCredentialHistoryStatus({ state: 'idle', revision: -1, items: [] })).toBeNull();
    expect(
      normalizeCredentialHistoryStatus({ state: 'idle', revision: 1.5, items: [] })
    ).toBeNull();
    expect(
      normalizeCredentialHistoryStatus({
        state: 'complete',
        revision: 2,
        items: [{ id: '', state: 'auto_linked', revision: 1 }],
      })
    ).toBeNull();
    expect(
      normalizeCredentialHistoryStatus({
        state: 'complete',
        revision: 2,
        items: [{ id: 'a', state: 'auto_linked', revision: '2' }],
      })
    ).toBeNull();
    expect(
      normalizeCredentialHistoryStatus({
        state: 'complete',
        revision: 0,
        items: [makeItem({ revision: 0 })],
      })
    ).toBeNull();
    expect(
      normalizeCredentialHistoryStatus({
        state: 'complete',
        revision: 2,
        items: [makeItem({ revision: Number.MAX_SAFE_INTEGER + 1 })],
      })
    ).toBeNull();
    expect(normalizeCredentialHistoryStatus({ state: 'idle', revision: 0, items: [] })).toEqual({
      state: 'idle',
      revision: 0,
      items: [],
    });

    const valid = normalizeCredentialHistoryStatus({
      state: 'complete',
      revision: 4,
      items: [
        {
          id: 'item-1',
          provider: 'codex',
          account: 'us***@example.com',
          oldIndex: 'old***1',
          newIndex: 'new***2',
          state: 'auto_linked',
          reason: 'stable_account_match',
          oldCalls: 10,
          newCalls: -5,
          oldTokens: Number.NaN,
          newTokens: 400.9,
          oldFirstMs: 1000,
          oldLastMs: 2000,
          newFirstMs: 3000,
          newLastMs: 4000,
          revision: 4,
        },
      ],
    });
    expect(valid).toEqual({
      state: 'complete',
      revision: 4,
      items: [
        {
          id: 'item-1',
          provider: 'codex',
          account: 'us***@example.com',
          oldIndex: 'old***1',
          newIndex: 'new***2',
          state: 'auto_linked',
          reason: 'stable_account_match',
          oldCalls: 10,
          newCalls: 0,
          oldTokens: 0,
          newTokens: 400,
          oldFirstMs: 1000,
          oldLastMs: 2000,
          newFirstMs: 3000,
          newLastMs: 4000,
          revision: 4,
        },
      ],
    });
  });

  it('normalizes waitingReason, gateReason, scan summary, and fullAccount and tracks them in equality checks', () => {
    const scanning = normalizeCredentialHistoryStatus({
      state: 'scanning',
      revision: 2,
      summary: {
        totalFiles: 10,
        pendingFiles: 7,
        waitingUsageFiles: 1,
        completedFiles: 2,
        discovering: true,
      },
      items: [makeItem({ fullAccount: 'alice@example.test' })],
    });
    expect(scanning).toEqual({
      state: 'scanning',
      revision: 2,
      summary: {
        totalFiles: 10,
        pendingFiles: 7,
        waitingUsageFiles: 1,
        completedFiles: 2,
        discovering: true,
      },
      items: [makeItem({ fullAccount: 'alice@example.test' })],
    });
    const advanced = normalizeCredentialHistoryStatus({
      state: 'scanning',
      revision: 2,
      summary: {
        totalFiles: 10,
        pendingFiles: 4,
        waitingUsageFiles: 1,
        completedFiles: 5,
      },
      items: [makeItem({ fullAccount: 'alice@example.test' })],
    });
    expect(isSameCredentialHistoryStatus(scanning, advanced)).toBe(false);

    const gateWaiting = normalizeCredentialHistoryStatus({
      state: 'waiting',
      waitingReason: 'upgrade_verification',
      gateReason: 'backfill_incomplete',
      revision: 0,
      items: [],
    });
    expect(gateWaiting?.gateReason).toBe('backfill_incomplete');
    expect(resolveCredentialHistoryWaitingReason(gateWaiting)).toBe('upgrade_verification');
    expect(isCredentialHistoryUpgradeWaiting(gateWaiting)).toBe(true);

    const stripped = stripCredentialHistoryFullFields(scanning!);
    expect(stripped.items[0]?.fullAccount).toBeUndefined();
    expect(isSameCredentialHistoryStatus(scanning, stripped)).toBe(false);
  });

  it('requires explicit ok:true for action responses', () => {
    expect(normalizeCredentialHistoryActionResponse({ ok: true })).toEqual({ ok: true });
    expect(normalizeCredentialHistoryActionResponse({ ok: false })).toBeNull();
    expect(normalizeCredentialHistoryActionResponse({})).toBeNull();
    expect(normalizeCredentialHistoryActionResponse('ok')).toBeNull();
  });

  it('gates actions strictly, requires revision > 0, and excludes explicit revocations and conflicts', () => {
    const needsReview = makeItem({ state: 'needs_review', reason: 'ambiguous_generations' });
    const needsReviewChanged = makeItem({ state: 'needs_review', reason: 'evidence_changed' });
    const needsReviewConflict = makeItem({
      state: 'needs_review',
      reason: 'identity_conflict',
    });
    const needsReviewLineageConflict = makeItem({
      state: 'needs_review',
      reason: 'existing_lineage_conflict',
    });
    const needsReviewOverlap = makeItem({
      state: 'needs_review',
      reason: 'overlapping_activity_window',
    });
    const needsReviewExplicit = makeItem({ state: 'needs_review', reason: 'existing_lineage' });
    const needsReviewExplicitRevoked = makeItem({
      state: 'needs_review',
      reason: 'existing_lineage_revoked',
    });
    const blocked = makeItem({ state: 'blocked', reason: 'identity_conflict' });
    const autoLinked = makeItem({ state: 'auto_linked', reason: 'stable_account_match' });
    const confirmed = makeItem({ state: 'confirmed', reason: 'operator_confirmed' });
    const operatorRevoked = makeItem({ state: 'revoked', reason: 'operator_revoked' });
    const explicitRevoked = makeItem({ state: 'revoked', reason: 'existing_lineage_revoked' });
    const revokedLegacy = makeItem({ state: 'revoked', reason: 'existing_lineage' });
    const revokedUnknown = makeItem({ state: 'revoked', reason: '' });
    const revokedConflict = makeItem({ state: 'revoked', reason: 'identity_conflict' });
    const alreadyLinked = makeItem({ state: 'already_linked', reason: 'existing_lineage' });
    const deferred = makeItem({ state: 'deferred', reason: 'awaiting_new_usage' });

    expect(canConfirmCredentialHistoryItem(needsReview)).toBe(true);
    expect(canConfirmCredentialHistoryItem(needsReviewChanged)).toBe(true);
    expect(canConfirmCredentialHistoryItem(needsReviewConflict)).toBe(false);
    expect(canConfirmCredentialHistoryItem(needsReviewLineageConflict)).toBe(false);
    expect(canConfirmCredentialHistoryItem(needsReviewOverlap)).toBe(false);
    expect(canConfirmCredentialHistoryItem(needsReviewExplicit)).toBe(false);
    expect(canConfirmCredentialHistoryItem(needsReviewExplicitRevoked)).toBe(false);
    expect(canConfirmCredentialHistoryItem(blocked)).toBe(false);
    expect(isCredentialHistoryConflictLocked(blocked)).toBe(true);
    expect(isCredentialHistoryConflictLocked(needsReviewConflict)).toBe(true);
    expect(isCredentialHistoryConflictLocked(needsReviewLineageConflict)).toBe(true);
    expect(isCredentialHistoryConflictLocked(needsReviewOverlap)).toBe(true);
    expect(isCredentialHistoryConflictLocked(revokedConflict)).toBe(true);
    expect(isCredentialHistoryConflictLocked(explicitRevoked)).toBe(false);

    expect(canRevokeCredentialHistoryItem(autoLinked)).toBe(true);
    expect(canRevokeCredentialHistoryItem(confirmed)).toBe(true);
    expect(canRevokeCredentialHistoryItem(alreadyLinked)).toBe(false);
    expect(canRevokeCredentialHistoryItem(needsReview)).toBe(false);
    expect(canRevokeCredentialHistoryItem(blocked)).toBe(false);
    expect(canRevokeCredentialHistoryItem(operatorRevoked)).toBe(false);
    expect(canRevokeCredentialHistoryItem(explicitRevoked)).toBe(false);
    expect(canRevokeCredentialHistoryItem(deferred)).toBe(false);

    expect(canRestoreCredentialHistoryItem(operatorRevoked)).toBe(true);
    expect(canRestoreCredentialHistoryItem(explicitRevoked)).toBe(false);
    expect(canRestoreCredentialHistoryItem(revokedLegacy)).toBe(false);
    expect(canRestoreCredentialHistoryItem(revokedUnknown)).toBe(false);
    expect(canRestoreCredentialHistoryItem(revokedConflict)).toBe(false);
    expect(canRestoreCredentialHistoryItem(blocked)).toBe(false);
    expect(canRestoreCredentialHistoryItem(alreadyLinked)).toBe(false);

    expect(isValidCredentialHistoryActionRequest({ id: 'hist-1', revision: 1 })).toBe(true);
    expect(isValidCredentialHistoryActionRequest({ id: 'hist-1', revision: 0 })).toBe(false);
    expect(isValidCredentialHistoryActionRequest({ id: 'hist-1', revision: -1 })).toBe(false);
    expect(
      isValidCredentialHistoryActionRequest({ id: 'hist-1', revision: Number.MAX_SAFE_INTEGER + 1 })
    ).toBe(false);
    expect(canConfirmCredentialHistoryItem(makeItem({ id: '', state: 'needs_review' }))).toBe(
      false
    );
    expect(canConfirmCredentialHistoryItem(makeItem({ revision: 0, state: 'needs_review' }))).toBe(
      false
    );
    expect(canConfirmCredentialHistoryItem(makeItem({ revision: -1, state: 'needs_review' }))).toBe(
      false
    );
    expect(canRevokeCredentialHistoryItem(makeItem({ revision: 0, state: 'auto_linked' }))).toBe(
      false
    );
    expect(
      canRestoreCredentialHistoryItem(
        makeItem({ revision: 0, state: 'revoked', reason: 'operator_revoked' })
      )
    ).toBe(false);
  });

  it('compares normalized statuses structurally to avoid duplicate polling churn', () => {
    const first = { state: 'scanning', revision: 2, items: [makeItem({ id: '1', revision: 2 })] };
    const identical = {
      state: 'scanning',
      revision: 2,
      items: [makeItem({ id: '1', revision: 2 })],
    };
    const changed = {
      state: 'scanning',
      revision: 2,
      items: [makeItem({ id: '1', revision: 2, newCalls: 99 })],
    };
    expect(isSameCredentialHistoryStatus(first, identical)).toBe(true);
    expect(isSameCredentialHistoryStatus(first, changed)).toBe(false);
    expect(isSameCredentialHistoryStatus(first, null)).toBe(false);
  });

  it('classifies stale (409) and auth/unavailable errors accurately including Error instances', () => {
    const staleErr = Object.assign(new Error('stale'), { status: 409 });
    const codeErr = Object.assign(new Error('conflict'), { code: 'history_stale' });
    const unauthorizedErr = Object.assign(new Error('unauth'), { status: 401 });
    const forbiddenErr = Object.assign(new Error('forbidden'), { status: 403 });
    const missingErr = Object.assign(new Error('not found'), { status: 404 });
    const serverErr = Object.assign(new Error('boom'), { status: 500 });

    expect(isCredentialHistoryStaleError(staleErr)).toBe(true);
    expect(isCredentialHistoryStaleError(codeErr)).toBe(true);
    expect(isCredentialHistoryStaleError(serverErr)).toBe(false);
    expect(isCredentialHistoryStaleError(null)).toBe(false);

    expect(isCredentialHistoryUnavailableOrUnauthorizedError(unauthorizedErr)).toBe(true);
    expect(isCredentialHistoryUnavailableOrUnauthorizedError(forbiddenErr)).toBe(true);
    expect(isCredentialHistoryUnavailableOrUnauthorizedError(missingErr)).toBe(true);
    expect(isCredentialHistoryUnavailableOrUnauthorizedError(staleErr)).toBe(false);
    expect(isCredentialHistoryUnavailableOrUnauthorizedError(serverErr)).toBe(false);
  });

  it('maps known and unknown states/reasons and summarizes counts', () => {
    for (const runState of CREDENTIAL_HISTORY_RUN_STATES) {
      expect(resolveCredentialHistoryRunStateKey(runState)).toBe(
        `monitoring.credential_history.run_state_${runState}`
      );
    }
    expect(resolveCredentialHistoryRunStateKey('future_state')).toBe(
      'monitoring.credential_history.run_state_unknown'
    );

    for (const itemState of CREDENTIAL_HISTORY_ITEM_STATES) {
      expect(resolveCredentialHistoryStateKey(itemState)).toBe(
        `monitoring.credential_history.state_${itemState}`
      );
    }
    expect(resolveCredentialHistoryStateKey('future_item')).toBe(
      'monitoring.credential_history.state_unknown'
    );

    for (const reason of CREDENTIAL_HISTORY_REASON_CODES) {
      expect(resolveCredentialHistoryReasonKey(reason)).toBe(
        `monitoring.credential_history.reason_${reason}`
      );
    }
    expect(resolveCredentialHistoryReasonKey('future_reason')).toBe(
      'monitoring.credential_history.reason_unknown'
    );

    expect(isCredentialHistoryRunActive({ state: 'waiting', revision: 0, items: [] })).toBe(true);
    expect(isCredentialHistoryRunActive({ state: 'scanning', revision: 0, items: [] })).toBe(true);
    expect(isCredentialHistoryRunActive({ state: 'complete', revision: 1, items: [] })).toBe(false);

    const summary = summarizeCredentialHistoryItems([
      makeItem({ id: '1', state: 'auto_linked' }),
      makeItem({ id: '2', state: 'confirmed' }),
      makeItem({ id: '3', state: 'needs_review' }),
      makeItem({ id: '4', state: 'blocked' }),
      makeItem({ id: '5', state: 'revoked' }),
      makeItem({ id: '6', state: 'already_linked' }),
      makeItem({ id: '7', state: 'deferred' }),
    ]);
    expect(summary).toEqual({
      total: 7,
      autoLinked: 1,
      confirmed: 1,
      needsReview: 1,
      blocked: 1,
      revoked: 1,
      alreadyLinked: 1,
      deferred: 1,
    });
  });
});

describe('usageServiceApi credential history endpoints', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.mocked(clearSwrCache).mockClear();
  });

  it('calls GET/POST endpoints with locked paths and payloads and validates responses', async () => {
    const getSpy = vi.spyOn(axios, 'get').mockResolvedValueOnce({
      data: { state: 'complete', revision: 2, items: [makeItem()] },
    });
    const postSpy = vi
      .spyOn(axios, 'post')
      .mockResolvedValueOnce({ data: { ok: true } })
      .mockResolvedValueOnce({ data: { ok: true } })
      .mockResolvedValueOnce({ data: { ok: true } });

    const status = await usageServiceApi.getCredentialHistory('https://manager.test', 'admin-key');
    expect(status.state).toBe('complete');
    expect(status.items).toHaveLength(1);
    expect(getSpy).toHaveBeenCalledWith(
      'https://manager.test/usage-service/credential-history',
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }),
      })
    );

    await usageServiceApi.confirmCredentialHistory(
      'https://manager.test',
      { id: ' hist-1 ', revision: 3 },
      'admin-key'
    );
    expect(postSpy).toHaveBeenNthCalledWith(
      1,
      'https://manager.test/usage-service/credential-history/confirm',
      { id: 'hist-1', revision: 3 },
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }),
      })
    );

    await usageServiceApi.revokeCredentialHistory(
      'https://manager.test',
      { id: 'hist-1', revision: 4 },
      'admin-key'
    );
    expect(postSpy).toHaveBeenNthCalledWith(
      2,
      'https://manager.test/usage-service/credential-history/revoke',
      { id: 'hist-1', revision: 4 },
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }),
      })
    );

    await usageServiceApi.rescanCredentialHistory('https://manager.test', 'admin-key');
    expect(postSpy).toHaveBeenNthCalledWith(
      3,
      'https://manager.test/usage-service/credential-history/rescan',
      {},
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: 'Bearer admin-key' }),
      })
    );
  });

  it('supports Full Web legacy bridge bases and rejects empty, protocol-relative, or query bases', async () => {
    const getSpy = vi.spyOn(axios, 'get').mockResolvedValue({
      data: { state: 'idle', revision: 0, items: [] },
    });

    await usageServiceApi.getCredentialHistory(
      'https://manager.test/control/api/v2/cpamp/',
      'admin-key'
    );
    expect(getSpy).toHaveBeenNthCalledWith(
      1,
      'https://manager.test/control/api/v2/cpamp/usage-service/credential-history',
      expect.anything()
    );

    await usageServiceApi.getCredentialHistory('/control/api/v2/cpamp', 'admin-key');
    expect(getSpy).toHaveBeenNthCalledWith(
      2,
      '/control/api/v2/cpamp/usage-service/credential-history',
      expect.anything()
    );

    getSpy.mockClear();
    for (const invalidBase of [
      '',
      '   ',
      '//evil.example/control/api/v2/cpamp',
      'https://manager.test/control/api/v2/cpamp?x=1',
    ]) {
      await expect(
        usageServiceApi.getCredentialHistory(invalidBase, 'admin-key')
      ).rejects.toMatchObject({ status: 400, code: 'request_failed' });
    }
    expect(getSpy).not.toHaveBeenCalled();
  });

  it('rejects malformed payloads, invalid action requests, and ok:false responses', async () => {
    vi.spyOn(axios, 'get').mockResolvedValueOnce({ data: { unexpected: true } });
    await expect(
      usageServiceApi.getCredentialHistory('https://manager.test', 'admin-key')
    ).rejects.toMatchObject({ name: 'UsageServiceApiError', code: 'request_failed' });

    const postSpy = vi.spyOn(axios, 'post').mockResolvedValueOnce({ data: { ok: false } });
    await expect(
      usageServiceApi.confirmCredentialHistory(
        'https://manager.test',
        { id: '', revision: 1 },
        'admin-key'
      )
    ).rejects.toMatchObject({ status: 400 });
    await expect(
      usageServiceApi.confirmCredentialHistory(
        'https://manager.test',
        { id: 'hist-1', revision: 0 },
        'admin-key'
      )
    ).rejects.toMatchObject({ status: 400 });
    expect(postSpy).not.toHaveBeenCalled();

    await expect(
      usageServiceApi.revokeCredentialHistory(
        'https://manager.test',
        { id: 'hist-1', revision: 1 },
        'admin-key'
      )
    ).rejects.toMatchObject({ name: 'UsageServiceApiError', code: 'request_failed' });
  });

  it('preserves 409 history_stale errors and does not clear monitoring SWR cache on 401', async () => {
    vi.spyOn(axios, 'get').mockRejectedValueOnce(axiosError(401, { error: 'invalid admin key' }));
    await expect(
      usageServiceApi.getCredentialHistory('https://manager.test', 'panel-key')
    ).rejects.toMatchObject({ status: 401 });
    expect(clearSwrCache).not.toHaveBeenCalled();

    vi.spyOn(axios, 'post').mockRejectedValueOnce(
      axiosError(409, { code: 'history_stale', error: 'stale revision' })
    );
    await expect(
      usageServiceApi.confirmCredentialHistory(
        'https://manager.test',
        { id: 'hist-1', revision: 1 },
        'admin-key'
      )
    ).rejects.toMatchObject({ status: 409, code: 'history_stale' });
  });
});
