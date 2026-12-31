import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
  },
}));

import { apiKeyUsageApi } from './apiKeyUsage';

beforeEach(() => {
  mocks.get.mockReset();
});

describe('apiKeyUsageApi', () => {
  it('fetches GET /observability/usage/api-keys over v8 namespace first', async () => {
    const payload = { summary: [{ apiKey: 'k1', requests: 10 }] };
    mocks.get.mockResolvedValueOnce(payload);

    await expect(apiKeyUsageApi.getUsage()).resolves.toEqual(payload);
    expect(mocks.get).toHaveBeenCalledWith('/observability/usage/api-keys', {
      cpampV8Namespace: true,
      timeout: 30000,
    });
  });

  it('falls back to /api-key-usage on 404/405 and propagates 401/5xx errors', async () => {
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ summary: [] });

    await expect(apiKeyUsageApi.getUsage()).resolves.toEqual({ summary: [] });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/api-key-usage', { timeout: 30000 });

    const unauthorized = Object.assign(new Error('Unauthorized'), { status: 401 });
    mocks.get.mockRejectedValueOnce(unauthorized);
    await expect(apiKeyUsageApi.getUsage()).rejects.toBe(unauthorized);
    expect(mocks.get).toHaveBeenCalledTimes(3);
  });
});
