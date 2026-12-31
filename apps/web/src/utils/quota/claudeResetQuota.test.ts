import type { TFunction } from 'i18next';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { CLAUDE_CONFIG } from '@/components/quota/quotaConfigs';
import {
  CLAUDE_PROFILE_URL,
  CLAUDE_REQUEST_HEADERS,
  CLAUDE_RESET_REQUEST_HEADERS,
  CLAUDE_RESET_STATUS_URL,
  CLAUDE_USAGE_URL,
} from './constants';
import { fetchClaudeQuota } from './providerRequests';

const mocks = vi.hoisted(() => ({ request: vi.fn() }));
vi.mock('@/services/api/apiCall', () => ({
  apiCallApi: { request: mocks.request },
  getApiCallErrorMessage: () => 'request failed',
}));
const t = ((key: string) => key) as TFunction;
const file = { name: 'claude.json', type: 'claude', authIndex: 'claude-1' };
const usage = { five_hour: { utilization: 23, resets_at: '2026-12-05T00:00:00Z' } };
const entitlement = {
  eligible: true,
  at_limit: true,
  grants: [{ id: 'winter', resets_total: 3, resets_left: 2, usable_now: true }],
};
type Routes = Partial<Record<string, () => unknown>>;
const route = (routes: Routes) =>
  mocks.request.mockImplementation(async (request: { url: string }) => {
    const handler = routes[request.url];
    if (!handler) throw new Error(`unexpected request ${request.url}`);
    return handler();
  });
const ok = (body: unknown) => () => ({ statusCode: 200, body });

beforeEach(() => {
  mocks.request.mockReset();
});

describe('Claude quota reset evidence propagation', () => {
  it('keeps the regular usage request unchanged and reads reset grants separately', async () => {
    route({
      [CLAUDE_USAGE_URL]: ok(usage),
      [CLAUDE_PROFILE_URL]: ok({}),
      [CLAUDE_RESET_STATUS_URL]: ok({ cedar_ember: entitlement }),
    });
    const data = await fetchClaudeQuota(file, t);
    const calls = mocks.request.mock.calls.map(([request]) => request);
    expect(calls.map((request) => request.url)).toEqual([
      CLAUDE_USAGE_URL,
      CLAUDE_PROFILE_URL,
      CLAUDE_RESET_STATUS_URL,
    ]);
    expect(calls[0].header).toEqual(CLAUDE_REQUEST_HEADERS);
    expect(calls[2].header).toEqual(CLAUDE_RESET_REQUEST_HEADERS);
    expect(data.windows[0].usedPercent).toBe(23);
    expect(data.resetStatus?.grants[0].resetsLeft).toBe(2);
    expect(CLAUDE_CONFIG.buildSuccessState(data, file).resetStatus).toEqual(data.resetStatus);
  });

  it.each([
    ['a transport failure', () => Promise.reject(new Error('network'))],
    ['an upstream 429', () => ({ statusCode: 429, body: {} })],
    ['a malformed entitlement', ok({ cedar_ember: { eligible: 'yes' } })],
    ['an absent entitlement', ok({})],
  ])('keeps usage windows and reports unknown reset rights after %s', async (_label, reset) => {
    route({
      [CLAUDE_USAGE_URL]: ok(usage),
      [CLAUDE_PROFILE_URL]: ok({}),
      [CLAUDE_RESET_STATUS_URL]: reset,
    });
    const data = await fetchClaudeQuota(file, t);
    expect(data.windows[0].usedPercent).toBe(23);
    expect(data.resetStatus).toBeNull();
  });

  it('still fails the quota refresh when the regular usage request fails', async () => {
    route({
      [CLAUDE_USAGE_URL]: () => ({ statusCode: 500, body: {} }),
      [CLAUDE_PROFILE_URL]: ok({}),
      [CLAUDE_RESET_STATUS_URL]: ok({ cedar_ember: entitlement }),
    });
    await expect(fetchClaudeQuota(file, t)).rejects.toThrow();
  });
});
