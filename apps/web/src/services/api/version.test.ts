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

import { versionApi } from './version';

beforeEach(() => {
  mocks.get.mockReset();
});

describe('versionApi', () => {
  it('calls GET /server/latest-version over v8 namespace first', async () => {
    mocks.get.mockResolvedValueOnce({ 'latest-version': 'v8.1.29' });

    await expect(versionApi.checkLatest()).resolves.toEqual({ 'latest-version': 'v8.1.29' });
    expect(mocks.get).toHaveBeenCalledWith('/server/latest-version', {
      cpampV8Namespace: true,
    });
  });

  it('falls back to /latest-version on 404/405 and propagates 401/5xx errors', async () => {
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ 'latest-version': 'v7.5.0' });

    await expect(versionApi.checkLatest()).resolves.toEqual({ 'latest-version': 'v7.5.0' });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/latest-version');

    const serverError = Object.assign(new Error('Internal Server Error'), { status: 500 });
    mocks.get.mockRejectedValueOnce(serverError);
    await expect(versionApi.checkLatest()).rejects.toBe(serverError);
    expect(mocks.get).toHaveBeenCalledTimes(3);
  });
});
