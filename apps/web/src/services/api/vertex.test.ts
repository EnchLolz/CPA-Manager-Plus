import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    postForm: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    postForm: mocks.postForm,
  },
  createScopedApiRequestConfig: (scope: { apiBase: string; managementKey: string }) => ({
    baseURL: `${scope.apiBase.replace(/\/+$/, '')}/v0/management`,
    headers: { Authorization: `Bearer ${scope.managementKey}` },
    cpampScopedRequest: true,
  }),
}));

import { vertexApi } from './vertex';

beforeEach(() => {
  mocks.postForm.mockReset();
});

describe('vertexApi', () => {
  it('posts multipart credential import to v8 /oauth/import?provider=vertex first', async () => {
    mocks.postForm.mockResolvedValueOnce({
      status: 'ok',
      'auth-file': 'vertex-1.json',
      project_id: 'proj-1',
      location: 'us-central1',
    });
    const file = new File(['{}'], 'sa.json', { type: 'application/json' });
    const controller = new AbortController();

    const result = await vertexApi.importCredential(
      file,
      'us-central1',
      { apiBase: 'http://cpa.local:8317', managementKey: 'sec' },
      controller.signal
    );

    expect(result).toEqual({
      status: 'ok',
      'auth-file': 'vertex-1.json',
      project_id: 'proj-1',
      location: 'us-central1',
    });
    expect(mocks.postForm).toHaveBeenCalledWith(
      '/oauth/import?provider=vertex',
      expect.any(FormData),
      {
        baseURL: 'http://cpa.local:8317/v8/management',
        headers: { Authorization: 'Bearer sec' },
        cpampScopedRequest: true,
        cpampV8Namespace: true,
        signal: controller.signal,
      }
    );
    const form = mocks.postForm.mock.calls[0]?.[1] as FormData;
    expect(form.get('location')).toBe('us-central1');
    expect((form.get('file') as File).name).toBe('sa.json');
  });

  it('falls back to /vertex/import on 404/405 and propagates 400/401/5xx errors', async () => {
    const file = new File(['{}'], 'sa.json', { type: 'application/json' });
    mocks.postForm
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({ status: 'ok', 'auth-file': 'vertex-v0.json' });

    await expect(vertexApi.importCredential(file)).resolves.toMatchObject({
      'auth-file': 'vertex-v0.json',
    });
    expect(mocks.postForm).toHaveBeenNthCalledWith(2, '/vertex/import', expect.any(FormData));

    const badRequest = Object.assign(new Error('invalid service account'), { status: 400 });
    mocks.postForm.mockRejectedValueOnce(badRequest);
    await expect(vertexApi.importCredential(file)).rejects.toBe(badRequest);
    expect(mocks.postForm).toHaveBeenCalledTimes(3);
  });
});
