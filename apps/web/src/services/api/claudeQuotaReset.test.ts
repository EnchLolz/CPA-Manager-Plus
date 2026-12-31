import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ClaudeResetSession,
  getClaudeResetSession,
  hasClaudeResetPending,
  readClaudeResetStatus,
} from './claudeQuotaReset';

const mocks = vi.hoisted(() => ({ request: vi.fn(), resetQuota: vi.fn() }));
vi.mock('./apiCall', () => ({ apiCallApi: { request: mocks.request } }));
vi.mock('./authFiles', () => ({ authFilesApi: { resetQuota: mocks.resetQuota } }));

const RETRY_MS = 10 * 60 * 1000;
const IN_FLIGHT_MS = 2 * 60 * 1000;
const organizationId = '11111111-2222-4333-8444-555555555555';
const otherOrganizationId = '99999999-2222-4333-8444-555555555555';
const accountId = 'aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee';
const otherAccountId = 'ffffffff-bbbb-4ccc-8ddd-eeeeeeeeeeee';
const fingerprint = '00000000000001';
const scope = { apiBase: 'https://manager.test', managementKey: 'test-only-management-key' };
const grant = { id: 'winter', resets_total: 2, resets_left: 1, usable_now: true };
const entitlement = { eligible: true, at_limit: true, grants: [grant] };
const response = (body: unknown, statusCode = 200) => ({ statusCode, body });
const managementError = (status: number) =>
  Object.assign(new Error(`management ${status}`), { status });
const params = () => ({
  authIndex: 'claude-1',
  credentialFingerprint: fingerprint,
  grantId: 'winter',
  requestScope: scope,
  isCurrent: () => true,
});
const reconcileParams = (now: number) => ({
  authIndex: 'claude-1',
  credentialFingerprint: fingerprint,
  requestScope: scope,
  isCurrent: () => true,
  now: () => now,
});
const profile = (uuid = organizationId, account: string | null = accountId) =>
  response({ organization: { uuid }, ...(account ? { account: { uuid: account } } : {}) });
const resetStatus = (resetsLeft = 1) =>
  response({ cedar_ember: { ...entitlement, grants: [{ ...grant, resets_left: resetsLeft }] } });
const arrangeReads = (status: unknown = entitlement) => {
  mocks.request
    .mockResolvedValueOnce(profile())
    .mockResolvedValueOnce(response({ cedar_ember: status }));
};
const posts = () => mocks.request.mock.calls.filter(([request]) => request.method === 'POST');
/** Leaves an unknown claim (lost response) recorded at the given time. */
const leaveUnknownClaim = async (session: ClaudeResetSession, now: number) => {
  arrangeReads();
  mocks.request.mockRejectedValueOnce(new Error('lost response'));
  await expect(session.redeem({ ...params(), now: () => now })).rejects.toThrow('unknown');
  expect(session.pending).toMatchObject({ phase: 'claim', baselineRemaining: 1 });
  mocks.request.mockClear();
};

beforeEach(() => {
  vi.clearAllMocks();
  mocks.request.mockReset();
  mocks.resetQuota.mockResolvedValue({ status: 'ok', auth_index: 'claude-1', models: [] });
});

describe('Claude reset API contract', () => {
  it('reads the reset program with its opt-in query and a captured management scope', async () => {
    mocks.request.mockResolvedValueOnce(response({ cedar_ember: entitlement }));
    expect((await readClaudeResetStatus('claude-1', scope)).grants[0].resetsLeft).toBe(1);
    expect(mocks.request).toHaveBeenCalledWith(
      expect.objectContaining({
        authIndex: 'claude-1',
        method: 'GET',
        url: 'https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1',
      }),
      expect.objectContaining({ baseURL: expect.any(String), cpampScopedRequest: true })
    );
  });

  it.each([401, 403, 429, 500])('fails closed on entitlement HTTP %s', async (code) => {
    mocks.request.mockResolvedValueOnce(response({}, code));
    await expect(readClaudeResetStatus('claude-1', scope)).rejects.toThrow();
  });

  it('does not treat malformed entitlement evidence as an available reset', async () => {
    mocks.request.mockResolvedValueOnce(
      response({ cedar_ember: { eligible: true, grants: [{}] } })
    );
    await expect(readClaudeResetStatus('claude-1', scope)).rejects.toThrow();
  });
});

describe('Claude reset persistent browser guards', () => {
  const makeGuards = () => {
    const records = new Map<string, string>();
    const storage = {
      getItem: vi.fn((key: string) => records.get(key) ?? null),
      setItem: vi.fn((key: string, value: string) => {
        records.set(key, value);
      }),
      removeItem: vi.fn((key: string) => {
        records.delete(key);
      }),
    } as unknown as Storage;
    const lock = { renew: vi.fn(() => true), release: vi.fn() };
    return {
      storage,
      storageKey: 'cpamp:claude-reset:hashed-scope:credential',
      acquireLock: vi.fn(async () => lock as typeof lock | null),
      isLockActive: vi.fn(() => false),
      lock,
    };
  };

  it('restores the original unknown request after reload rather than generating another claim', async () => {
    const guards = makeGuards();
    arrangeReads();
    mocks.request.mockRejectedValueOnce(new Error('lost response'));
    await expect(new ClaudeResetSession(guards).redeem(params())).rejects.toThrow('unknown');
    const original = mocks.request.mock.calls[2][0];
    const restored = new ClaudeResetSession(guards);
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ result: 'already_used' }));
    expect(
      await restored.redeem({ ...params(), expectedRequestId: restored.pending?.requestId })
    ).toBe('already_used');
    expect(posts().map(([request]) => request)).toEqual([original, original]);
    expect(guards.storage.getItem(guards.storageKey)).toBeNull();
    expect(guards.lock.release).toHaveBeenCalledTimes(2);
  });

  it('does not submit if the pending request cannot be durably recorded', async () => {
    const guards = makeGuards();
    vi.mocked(guards.storage.setItem).mockImplementation(() => {
      throw new Error('storage denied');
    });
    arrangeReads();
    await expect(new ClaudeResetSession(guards).redeem(params())).rejects.toThrow('storage_error');
    expect(posts()).toHaveLength(0);
  });

  it('does not submit or read the upstream when another tab holds the lock', async () => {
    const guards = makeGuards();
    guards.acquireLock.mockResolvedValueOnce(null);
    await expect(new ClaudeResetSession(guards).redeem(params())).rejects.toThrow('busy');
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it('stops before submitting when the cross-tab lease was lost during the reads', async () => {
    const guards = makeGuards();
    guards.lock.renew.mockReturnValue(false);
    arrangeReads();
    const session = new ClaudeResetSession(guards);
    await expect(session.redeem(params())).rejects.toThrow('busy');
    expect(posts()).toHaveLength(0);
    expect(session.pending).toBeNull();
  });

  it('reports a lock held by another tab before any dialog read', () => {
    const guards = makeGuards();
    guards.isLockActive.mockReturnValue(true);
    expect(new ClaudeResetSession(guards).isBusy()).toBe(true);
  });

  it('does not reconcile while another tab holds the lock', async () => {
    const guards = makeGuards();
    const session = new ClaudeResetSession(guards);
    await leaveUnknownClaim(session, 1000);
    guards.acquireLock.mockResolvedValueOnce(null);
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).rejects.toThrow('busy');
    expect(mocks.request).not.toHaveBeenCalled();
    expect(session.pending?.phase).toBe('claim');
  });

  it('does not discard a malformed existing operation journal', async () => {
    const guards = makeGuards();
    guards.storage.setItem(guards.storageKey, '{"requestId":"untrusted"}');
    await expect(new ClaudeResetSession(guards).redeem(params())).rejects.toThrow('storage_error');
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it.each([
    ['a non-numeric dispatch time', { lastDispatchAt: 'soon' }],
    ['a malformed account id', { accountId: '../other' }],
    ['a malformed retry closure', { retryClosed: 'yes' }],
  ])('refuses a stored record with %s', async (_label, extra) => {
    const guards = makeGuards();
    guards.storage.setItem(
      guards.storageKey,
      JSON.stringify({
        authIndex: 'claude-1',
        organizationId,
        grantId: 'winter',
        requestId: 'stored-request',
        createdAt: 1000,
        phase: 'claim',
        ...extra,
      })
    );
    await expect(new ClaudeResetSession(guards).reconcile(reconcileParams(2000))).rejects.toThrow(
      'storage_error'
    );
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it('does not clear a journal another tab took over while this one reconciled', async () => {
    const guards = makeGuards();
    const session = new ClaudeResetSession(guards);
    await leaveUnknownClaim(session, 1000);
    const takeover = JSON.stringify({ ...session.pending, requestId: 'other-tab-request' });
    mocks.request.mockResolvedValueOnce(profile()).mockImplementationOnce(async () => {
      // This tab stalled past its lease; another tab took over and rewrote the journal.
      guards.lock.renew.mockReturnValue(false);
      guards.storage.setItem(guards.storageKey, takeover);
      return resetStatus(1);
    });
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).rejects.toThrow('busy');
    expect(guards.storage.getItem(guards.storageKey)).toBe(takeover);
  });

  it('does not rewrite a journal whose request changed while reconciling', async () => {
    const guards = makeGuards();
    const session = new ClaudeResetSession(guards);
    await leaveUnknownClaim(session, 1000);
    const replaced = JSON.stringify({ ...session.pending, requestId: 'replaced-request' });
    mocks.request.mockResolvedValueOnce(profile()).mockImplementationOnce(async () => {
      guards.storage.setItem(guards.storageKey, replaced);
      return resetStatus(0);
    });
    await expect(session.reconcile(reconcileParams(2000))).rejects.toThrow('request_changed');
    expect(guards.storage.getItem(guards.storageKey)).toBe(replaced);
  });

  it('does not clear a journal another tab took over while the gateway synced', async () => {
    const guards = makeGuards();
    const session = new ClaudeResetSession(guards);
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    let takeover = '';
    mocks.resetQuota.mockImplementationOnce(async () => {
      guards.lock.renew.mockReturnValue(false);
      takeover = JSON.stringify({ ...session.pending, requestId: 'other-tab-request' });
      guards.storage.setItem(guards.storageKey, takeover);
      return { status: 'ok', auth_index: 'claude-1', models: [] };
    });
    await expect(session.redeem(params())).rejects.toThrow('busy');
    expect(guards.storage.getItem(guards.storageKey)).toBe(takeover);
  });

  it('reads a legacy record without baseline or fingerprint instead of locking the account', async () => {
    const guards = makeGuards();
    guards.storage.setItem(
      guards.storageKey,
      JSON.stringify({
        authIndex: 'claude-1',
        organizationId,
        grantId: 'winter',
        requestId: 'legacy-request',
        createdAt: 1000,
        phase: 'claim',
      })
    );
    const session = new ClaudeResetSession(guards);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).resolves.toMatchObject({
      state: 'cleared',
      reason: 'unverified',
    });
    expect(session.pending).toBeNull();
  });

  it('refuses a stale retry after another tab has completed and removed the original claim', async () => {
    const guards = makeGuards();
    arrangeReads();
    mocks.request.mockRejectedValueOnce(new Error('unknown response'));
    const first = new ClaudeResetSession(guards);
    await expect(first.redeem(params())).rejects.toThrow('unknown');
    const originalRequestId = first.pending!.requestId;
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ result: 'already_used' }));
    await first.redeem({ ...params(), expectedRequestId: originalRequestId });
    const staleTab = new ClaudeResetSession(guards);
    mocks.request.mockClear();
    await expect(
      staleTab.redeem({ ...params(), expectedRequestId: originalRequestId })
    ).rejects.toThrow('request_changed');
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it('does not consume a second grant based on a confirmation from before another reset', async () => {
    arrangeReads();
    await expect(
      new ClaudeResetSession().redeem({ ...params(), expectedRemaining: 2 })
    ).rejects.toThrow('eligibility_changed');
    expect(posts()).toHaveLength(0);
  });
});

describe('Claude reset first-submission refusals', () => {
  it.each([
    [401, 'auth_error'],
    [403, 'auth_error'],
    [429, 'rate_limited'],
  ])(
    'clears the claim when Claude explicitly refuses a first submission with %s',
    async (code, result) => {
      arrangeReads();
      mocks.request.mockResolvedValueOnce(response({}, code));
      const session = new ClaudeResetSession();
      expect(await session.redeem(params())).toBe(result);
      expect(session.pending).toBeNull();
      expect(mocks.resetQuota).not.toHaveBeenCalled();
    }
  );

  it.each([400, 401, 403])(
    'clears the claim when the management API refuses a first submission with %s before dispatch',
    async (code) => {
      arrangeReads();
      mocks.request.mockRejectedValueOnce(managementError(code));
      const session = new ClaudeResetSession();
      await expect(session.redeem(params())).rejects.toThrow('not_submitted');
      expect(session.pending).toBeNull();
    }
  );

  it('keeps the claim when the management layer cannot prove the request was not dispatched', async () => {
    arrangeReads();
    mocks.request.mockRejectedValueOnce(managementError(502));
    const session = new ClaudeResetSession();
    await expect(session.redeem(params())).rejects.toThrow('unknown');
    expect(session.pending?.phase).toBe('claim');
  });

  it('keeps the original claim when its retry is refused or not dispatched', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, Date.now());
    const requestId = session.pending!.requestId;
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(response({}, 401));
    expect(await session.redeem({ ...params(), expectedRequestId: requestId })).toBe('auth_error');
    mocks.request.mockResolvedValueOnce(profile()).mockRejectedValueOnce(managementError(400));
    await expect(session.redeem({ ...params(), expectedRequestId: requestId })).rejects.toThrow(
      'not_submitted'
    );
    expect(session.pending).toMatchObject({ phase: 'claim', requestId });
  });

  it('clears a first claim if the account changes before anything is submitted', async () => {
    let active = true;
    mocks.request.mockResolvedValueOnce(profile()).mockImplementationOnce(async () => {
      active = false;
      return response({ cedar_ember: entitlement });
    });
    const session = new ClaudeResetSession();
    await expect(session.redeem({ ...params(), isCurrent: () => active })).rejects.toThrow(
      'connection_changed'
    );
    expect(posts()).toHaveLength(0);
    expect(session.pending).toBeNull();
  });
});

describe('Claude reset live reconciliation', () => {
  it('keeps an unconsumed claim retryable inside the retry window', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(2000))).resolves.toMatchObject({
      state: 'claim',
      pending: { phase: 'claim' },
    });
    expect(posts()).toHaveLength(0);
  });

  it('turns a claim proven consumed by live grants into sync-only recovery without mutating', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(0));
    await expect(session.reconcile(reconcileParams(2000))).resolves.toMatchObject({
      state: 'sync',
      pending: { phase: 'sync', outcome: 'reset' },
    });
    expect(posts()).toHaveLength(0);
    expect(mocks.resetQuota).not.toHaveBeenCalled();
  });

  it('clears an expired claim whose live count proves it was not consumed', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    const result = await session.reconcile(reconcileParams(1000 + RETRY_MS));
    expect(result).toMatchObject({ state: 'cleared', reason: 'not_consumed' });
    expect(result.state === 'cleared' && result.status?.grants[0].resetsLeft).toBe(1);
    expect(session.pending).toBeNull();
    expect(posts()).toHaveLength(0);
  });

  it('clears an expired claim as unverified when its grant is no longer listed', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ cedar_ember: { ...entitlement, grants: [] } }));
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).resolves.toMatchObject({
      state: 'cleared',
      reason: 'unverified',
    });
    expect(session.pending).toBeNull();
  });

  it('waits out a clock rollback instead of clearing at once or blocking forever', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 5_000_000);
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => 1000,
      })
    ).rejects.toThrow('retry_expired');
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(1000))).resolves.toMatchObject({
      state: 'settling',
      pending: { phase: 'claim', lastDispatchAt: 1000 },
    });
    expect(session.pending?.lastDispatchAt).toBe(1000);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(1000 + IN_FLIGHT_MS))).resolves.toMatchObject({
      state: 'cleared',
      reason: 'not_consumed',
    });
    expect(posts()).toHaveLength(0);
  });

  it('does not clear a past-window claim while a retry sent at the window edge may be in flight', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    const lastRetryAt = 1000 + RETRY_MS - 1000;
    mocks.request.mockResolvedValueOnce(profile()).mockRejectedValueOnce(new Error('timeout'));
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => lastRetryAt,
      })
    ).rejects.toThrow('unknown');
    expect(session.pending).toMatchObject({ phase: 'claim', lastDispatchAt: lastRetryAt });
    mocks.request.mockClear();
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(
      session.reconcile(reconcileParams(1000 + RETRY_MS + 30_000))
    ).resolves.toMatchObject({ state: 'settling', pending: { phase: 'claim' } });
    expect(session.pending?.phase).toBe('claim');
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(
      session.reconcile(reconcileParams(lastRetryAt + IN_FLIGHT_MS))
    ).resolves.toMatchObject({ state: 'cleared', reason: 'not_consumed' });
    expect(posts()).toHaveLength(0);
  });

  it('clears a past-window claim once the reset program is no longer offered', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(response({}));
    await expect(session.reconcile(reconcileParams(2000))).resolves.toMatchObject({
      state: 'claim',
    });
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(response({}));
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).resolves.toEqual({
      state: 'cleared',
      reason: 'unverified',
      status: null,
    });
    expect(session.pending).toBeNull();
  });

  it('keeps the record when the reset program answer is malformed', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ cedar_ember: { eligible: 'yes' } }));
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).rejects.toThrow('read_error');
    expect(session.pending?.phase).toBe('claim');
  });

  it('treats a clock set back behind the last retry as unknown elapsed time', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    const retryAt = 1000 + 9 * 60 * 1000;
    mocks.request.mockResolvedValueOnce(profile()).mockRejectedValueOnce(new Error('timeout'));
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => retryAt,
      })
    ).rejects.toThrow('unknown');
    mocks.request.mockClear();
    const rolledBack = 1000 + 60 * 1000;
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => rolledBack,
      })
    ).rejects.toThrow('retry_expired');
    expect(mocks.request).not.toHaveBeenCalled();
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(rolledBack))).resolves.toMatchObject({
      state: 'settling',
      pending: { lastDispatchAt: rolledBack },
    });
    // Time passing after the rollback does not reopen the window: the elapsed time stays unknown.
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => rolledBack + 1000,
      })
    ).rejects.toThrow('retry_expired');
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(session.reconcile(reconcileParams(rolledBack + 1000))).resolves.toMatchObject({
      state: 'settling',
    });
    mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(resetStatus(1));
    await expect(
      session.reconcile(reconcileParams(rolledBack + IN_FLIGHT_MS))
    ).resolves.toMatchObject({ state: 'cleared', reason: 'not_consumed' });
    expect(posts()).toHaveLength(0);
  });

  it('voids a record whose credential now belongs to another organization', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(profile(otherOrganizationId));
    await expect(session.reconcile(reconcileParams(2000))).resolves.toMatchObject({
      state: 'cleared',
      reason: 'identity_changed',
    });
    expect(session.pending).toBeNull();
    expect(mocks.request).toHaveBeenCalledTimes(1);
  });

  it('keeps the record when the live identity cannot be read', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    mocks.request.mockResolvedValueOnce(response({}, 503));
    await expect(session.reconcile(reconcileParams(1000 + RETRY_MS))).rejects.toThrow('read_error');
    expect(session.pending?.phase).toBe('claim');
  });

  it('reports no pending record without reading upstream', async () => {
    await expect(new ClaudeResetSession().reconcile(reconcileParams(1000))).resolves.toEqual({
      state: 'none',
    });
    expect(mocks.request).not.toHaveBeenCalled();
  });
});

describe('Claude reset recorded identity checks', () => {
  it('voids the record when another account of the same organization took over the credential', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, Date.now());
    expect(session.pending).toMatchObject({ organizationId, accountId });
    mocks.request.mockResolvedValueOnce(profile(organizationId, otherAccountId));
    await expect(
      session.redeem({ ...params(), expectedRequestId: session.pending!.requestId })
    ).rejects.toThrow('identity_changed');
    expect(posts()).toHaveLength(0);
    expect(session.pending).toBeNull();
  });

  it('treats a live profile without an account UUID as another account once one was recorded', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, Date.now());
    mocks.request.mockResolvedValueOnce(profile(organizationId, null));
    await expect(
      session.redeem({ ...params(), expectedRequestId: session.pending!.requestId })
    ).rejects.toThrow('identity_changed');
    expect(posts()).toHaveLength(0);
    expect(session.pending).toBeNull();
  });

  it('compares only the organization for a claim recorded without an account UUID', async () => {
    mocks.request
      .mockResolvedValueOnce(profile(organizationId, null))
      .mockResolvedValueOnce(response({ cedar_ember: entitlement }))
      .mockRejectedValueOnce(new Error('lost response'));
    const session = new ClaudeResetSession();
    await expect(session.redeem(params())).rejects.toThrow('unknown');
    expect(session.pending).not.toHaveProperty('accountId');
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ result: 'already_used' }));
    expect(
      await session.redeem({ ...params(), expectedRequestId: session.pending!.requestId })
    ).toBe('already_used');
  });

  it('refuses a retry and voids the record when the live organization changed', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, Date.now());
    mocks.request.mockResolvedValueOnce(profile(otherOrganizationId));
    await expect(
      session.redeem({ ...params(), expectedRequestId: session.pending!.requestId })
    ).rejects.toThrow('identity_changed');
    expect(posts()).toHaveLength(0);
    expect(session.pending).toBeNull();
  });

  it('refuses a sync and voids the record when the credential was replaced', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    mocks.resetQuota.mockRejectedValueOnce(new Error('gateway unavailable'));
    const session = new ClaudeResetSession();
    expect(await session.redeem(params())).toBe('cooldown_clear_failed');
    mocks.request.mockClear();
    await expect(
      session.redeem({
        ...params(),
        credentialFingerprint: '00000000000002',
        expectedRequestId: session.pending!.requestId,
      })
    ).rejects.toThrow('identity_changed');
    expect(mocks.request).not.toHaveBeenCalled();
    expect(mocks.resetQuota).toHaveBeenCalledTimes(1);
    expect(session.pending).toBeNull();
  });

  it('refuses a sync for a credential now in another organization', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    mocks.resetQuota.mockRejectedValueOnce(new Error('gateway unavailable'));
    const session = new ClaudeResetSession();
    expect(await session.redeem(params())).toBe('cooldown_clear_failed');
    mocks.request.mockResolvedValueOnce(profile(otherOrganizationId));
    await expect(
      session.redeem({ ...params(), expectedRequestId: session.pending!.requestId })
    ).rejects.toThrow('identity_changed');
    expect(mocks.resetQuota).toHaveBeenCalledTimes(1);
  });
});

describe('Claude reset session safety', () => {
  it('rechecks organization and eligibility before consuming exactly one selected grant', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    const session = new ClaudeResetSession();
    expect(await session.redeem(params())).toBe('reset');
    const claim = mocks.request.mock.calls[2];
    expect(claim[0]).toMatchObject({
      authIndex: 'claude-1',
      method: 'POST',
      url: `https://api.anthropic.com/api/organizations/${organizationId}/reset_rate_limits`,
      header: expect.objectContaining({ 'User-Agent': 'claude-cli/2.1.280 (external, cli)' }),
    });
    expect(JSON.parse(claim[0].data)).toEqual({
      program: 'cedar_ember',
      grant_id: 'winter',
      request_id: expect.stringMatching(/^[A-Za-z0-9_-]{1,64}$/),
    });
    expect(claim[1]).toMatchObject({ cpampScopedRequest: true, timeout: 25000 });
    expect(mocks.resetQuota).toHaveBeenCalledWith('claude-1', scope);
    expect(session.pending).toBeNull();
  });

  it('never submits a grant that stopped being eligible since the dialog opened', async () => {
    arrangeReads({ ...entitlement, at_limit: false });
    await expect(new ClaudeResetSession().redeem(params())).rejects.toThrow('not_limited');
    expect(posts()).toHaveLength(0);
    expect(mocks.resetQuota).not.toHaveBeenCalled();
  });

  it('refuses malformed organization identifiers before constructing a mutation URL', async () => {
    mocks.request.mockResolvedValueOnce(response({ organization: { uuid: '../unsafe' } }));
    await expect(new ClaudeResetSession().redeem(params())).rejects.toThrow();
    expect(mocks.request).toHaveBeenCalledTimes(1);
  });

  it('stops if the active credential/connection changes during the preliminary reads', async () => {
    arrangeReads();
    let reads = 0;
    await expect(
      new ClaudeResetSession().redeem({ ...params(), isCurrent: () => ++reads < 3 })
    ).rejects.toThrow('connection_changed');
    expect(posts()).toHaveLength(0);
  });

  it('rejects concurrent confirmation instead of sending a second request', async () => {
    let finish!: (value: unknown) => void;
    mocks.request.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      })
    );
    const session = new ClaudeResetSession();
    const first = session.redeem(params());
    expect(session.isBusy()).toBe(true);
    await expect(session.redeem(params())).rejects.toThrow('busy');
    finish(response({ organization: { uuid: '../invalid' } }));
    await expect(first).rejects.toThrow();
  });

  it('retains an unknown outcome and retries only the same request ID after re-verifying identity', async () => {
    arrangeReads();
    mocks.request.mockRejectedValueOnce(new Error('timeout'));
    const session = new ClaudeResetSession();
    await expect(session.redeem(params())).rejects.toThrow('unknown');
    const original = mocks.request.mock.calls[2][0];
    expect(session.pending?.grantId).toBe('winter');
    expect(mocks.resetQuota).not.toHaveBeenCalled();
    await expect(session.redeem({ ...params(), grantId: 'different' })).rejects.toThrow('pending');
    mocks.request
      .mockResolvedValueOnce(profile())
      .mockResolvedValueOnce(response({ result: 'already_used' }));
    expect(
      await session.redeem({ ...params(), expectedRequestId: session.pending?.requestId })
    ).toBe('already_used');
    expect(mocks.request.mock.calls[3][0].url).toContain('/oauth/profile');
    expect(mocks.request.mock.calls[4][0]).toEqual(original);
  });

  it('blocks an expired unknown-outcome retry without generating a fresh claim', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ unexpected: true }));
    const session = new ClaudeResetSession();
    await expect(session.redeem({ ...params(), now: () => 1000 })).rejects.toThrow('unknown');
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending?.requestId,
        now: () => 1000 + RETRY_MS,
      })
    ).rejects.toThrow('retry_expired');
    expect(posts()).toHaveLength(1);
  });

  it('checks the retry window again after the identity read, right before resending', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    let clock = 1000 + RETRY_MS - 1;
    mocks.request.mockImplementationOnce(async () => {
      clock = 1000 + RETRY_MS; // The identity read outlasted the retry window.
      return profile();
    });
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => clock,
      })
    ).rejects.toThrow('retry_expired');
    expect(posts()).toHaveLength(0);
    expect(session.pending?.phase).toBe('claim');
  });

  it('records when the request ID was sent, before every dispatch', async () => {
    const session = new ClaudeResetSession();
    await leaveUnknownClaim(session, 1000);
    expect(session.pending?.lastDispatchAt).toBe(1000);
    let recordedAtDispatch: number | undefined;
    mocks.request.mockResolvedValueOnce(profile()).mockImplementationOnce(async () => {
      recordedAtDispatch = session.pending?.lastDispatchAt;
      throw new Error('timeout');
    });
    await expect(
      session.redeem({
        ...params(),
        expectedRequestId: session.pending!.requestId,
        now: () => 5000,
      })
    ).rejects.toThrow('unknown');
    expect(recordedAtDispatch).toBe(5000);
    expect(session.pending).toMatchObject({
      phase: 'claim',
      createdAt: 1000,
      lastDispatchAt: 5000,
    });
  });

  it.each(['not_limited', 'cooldown', 'ineligible', 'unavailable'])(
    'keeps the original claim for live reconciliation when its retry answers %s',
    async (result) => {
      const session = new ClaudeResetSession();
      await leaveUnknownClaim(session, Date.now());
      const requestId = session.pending!.requestId;
      mocks.request.mockResolvedValueOnce(profile()).mockResolvedValueOnce(response({ result }));
      expect(await session.redeem({ ...params(), expectedRequestId: requestId })).toBe(result);
      expect(session.pending).toMatchObject({ phase: 'claim', requestId });
      expect(mocks.resetQuota).not.toHaveBeenCalled();
    }
  );

  it.each(['not_limited', 'cooldown', 'ineligible', 'unavailable'])(
    'does not clear gateway state for %s',
    async (result) => {
      arrangeReads();
      mocks.request.mockResolvedValueOnce(response({ result }));
      expect(await new ClaudeResetSession().redeem(params())).toBe(result);
      expect(mocks.resetQuota).not.toHaveBeenCalled();
    }
  );

  it('recovers only gateway synchronization after the grant was consumed', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    mocks.resetQuota.mockRejectedValueOnce(new Error('gateway unavailable'));
    const session = new ClaudeResetSession();
    expect(await session.redeem(params())).toBe('cooldown_clear_failed');
    expect(session.pending).toMatchObject({ phase: 'sync', outcome: 'reset' });
    mocks.request.mockResolvedValueOnce(profile());
    expect(
      await session.redeem({ ...params(), expectedRequestId: session.pending?.requestId })
    ).toBe('reset');
    expect(session.pending).toBeNull();
    expect(posts()).toHaveLength(1);
    expect(mocks.resetQuota).toHaveBeenCalledTimes(2);
  });

  it('retains a sync-only recovery record if the account is left while the claim is in flight', async () => {
    arrangeReads();
    let active = true;
    mocks.request.mockImplementationOnce(async () => {
      active = false;
      return response({ result: 'reset' });
    });
    const session = new ClaudeResetSession();
    expect(await session.redeem({ ...params(), isCurrent: () => active })).toBe(
      'cooldown_clear_failed'
    );
    expect(session.pending).toMatchObject({ phase: 'sync', outcome: 'reset' });
    expect(mocks.resetQuota).not.toHaveBeenCalled();
    active = true;
    mocks.request.mockResolvedValueOnce(profile());
    expect(
      await session.redeem({
        ...params(),
        expectedRequestId: session.pending?.requestId,
        now: () => Date.now() + 20 * 60 * 1000,
      })
    ).toBe('reset');
    expect(posts()).toHaveLength(1);
    expect(mocks.resetQuota).toHaveBeenCalledTimes(1);
  });

  it('does not clear a different gateway credential on a mismatched sync response', async () => {
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    mocks.resetQuota.mockResolvedValueOnce({ status: 'ok', auth_index: 'other-account' });
    expect(await new ClaudeResetSession().redeem(params())).toBe('cooldown_clear_failed');
  });
});

describe('Claude reset session factory', () => {
  const createMemoryStorage = (): Storage => {
    const store = new Map<string, string>();
    return {
      get length() {
        return store.size;
      },
      clear: () => store.clear(),
      getItem: (key: string) => store.get(key) ?? null,
      key: (index: number) => Array.from(store.keys())[index] ?? null,
      removeItem: (key: string) => {
        store.delete(key);
      },
      setItem: (key: string, value: string) => {
        store.set(key, String(value));
      },
    };
  };

  beforeEach(() => {
    vi.stubGlobal('localStorage', createMemoryStorage());
    // Plain HTTP on a LAN address has no Web Locks API.
    vi.stubGlobal('navigator', {});
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('redeems without Web Locks by falling back to the shared cross-tab lease', async () => {
    const session = getClaudeResetSession('lan-scope', 'claude.json::auth-1');
    arrangeReads();
    mocks.request.mockResolvedValueOnce(response({ result: 'reset' }));
    expect(await session.redeem(params())).toBe('reset');
    expect(session.isBusy()).toBe(false);
  });

  it('sees another tab holding the shared lease as busy', async () => {
    const session = getClaudeResetSession('lan-scope', 'claude.json::auth-2');
    localStorage.setItem(
      'cpamp:codex-reset-credit-lock:v1:lan-scope::claude-cred::claude.json::auth-2',
      JSON.stringify({
        lockKey: 'lan-scope::claude-cred::claude.json::auth-2',
        ownerId: 'other-tab',
        acquiredAtMs: Date.now(),
        expiresAtMs: Date.now() + 60_000,
      })
    );
    expect(session.isBusy()).toBe(true);
    await expect(session.redeem(params())).rejects.toThrow('busy');
    expect(mocks.request).not.toHaveBeenCalled();
  });

  it('reports a stored record as pending, and an unreadable one as needing attention', () => {
    const credentialKey = 'claude.json::auth-3';
    expect(hasClaudeResetPending('lan-scope', credentialKey)).toBe(false);
    localStorage.setItem(`cpamp:claude-reset:lan-scope:${credentialKey}`, '{"broken":true}');
    expect(hasClaudeResetPending('lan-scope', credentialKey)).toBe(true);
  });
});
