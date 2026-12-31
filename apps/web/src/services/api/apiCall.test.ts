import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    post: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    post: mocks.post,
  },
}));

import { apiCallApi, getApiCallErrorDetails, type ApiCallResult } from './apiCall';

beforeEach(() => {
  mocks.post.mockReset();
  mocks.post.mockResolvedValue({ status_code: 200, body: {} });
});

describe('apiCallApi', () => {
  it('prefers v8 /requests/api-call and serializes the request-level proxy as proxy_url', async () => {
    await apiCallApi.request({
      authIndex: 'auth-1',
      proxyUrl: '  socks5h://proxy.example:1080  ',
      method: 'GET',
      url: 'https://api.example.com/v1/models',
    });

    expect(mocks.post).toHaveBeenCalledWith(
      '/requests/api-call',
      {
        authIndex: 'auth-1',
        proxy_url: 'socks5h://proxy.example:1080',
        method: 'GET',
        url: 'https://api.example.com/v1/models',
      },
      { cpampV8Namespace: true }
    );
    expect(mocks.post.mock.calls[0]?.[1]).not.toHaveProperty('proxyUrl');
  });

  it('omits an empty request-level proxy and rewrites scoped config to v8 first', async () => {
    await apiCallApi.request(
      {
        proxyUrl: '   ',
        method: 'GET',
        url: 'https://api.example.com/v1/models',
      },
      {
        baseURL: 'http://cpa.local:8317/v0/management',
        headers: { Authorization: 'Bearer secret' },
      }
    );

    expect(mocks.post).toHaveBeenCalledWith(
      '/requests/api-call',
      {
        method: 'GET',
        url: 'https://api.example.com/v1/models',
      },
      {
        baseURL: 'http://cpa.local:8317/v8/management',
        headers: { Authorization: 'Bearer secret' },
        cpampV8Namespace: true,
      }
    );
  });

  it('falls back to v0 /api-call on 404/405 and does not fall back on 400/401/5xx', async () => {
    mocks.post
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ status_code: 200, body: { ok: true } });

    const res = await apiCallApi.request(
      { method: 'GET', url: 'https://api.example.com/models' },
      { baseURL: 'http://cpa.local:8317/v0/management', headers: { Authorization: 'Bearer k' } }
    );
    expect(res.statusCode).toBe(200);
    expect(mocks.post).toHaveBeenNthCalledWith(
      2,
      '/api-call',
      { method: 'GET', url: 'https://api.example.com/models' },
      { baseURL: 'http://cpa.local:8317/v0/management', headers: { Authorization: 'Bearer k' } }
    );

    const badRequest = Object.assign(new Error('Bad Request'), { status: 400 });
    mocks.post.mockRejectedValueOnce(badRequest);
    await expect(
      apiCallApi.request({ method: 'GET', url: 'https://api.example.com/models' })
    ).rejects.toBe(badRequest);
    expect(mocks.post).toHaveBeenCalledTimes(3);
  });
});

const buildResult = (overrides: Partial<ApiCallResult> = {}): ApiCallResult => ({
  statusCode: 401,
  hasStatusCode: true,
  header: {},
  bodyText: '',
  body: null,
  ...overrides,
});

describe('getApiCallErrorDetails', () => {
  it('keeps the complete structured response body', () => {
    const result = buildResult({
      bodyText: '{"error":{"code":16,"message":"Forbidden"}}',
      body: { error: { code: 16, message: 'Forbidden' } },
    });

    expect(getApiCallErrorDetails(result)).toBe(
      [
        '401 Forbidden',
        '',
        'Body:',
        '{',
        '  "error": {',
        '    "code": 16,',
        '    "message": "Forbidden"',
        '  }',
        '}',
      ].join('\n')
    );
  });

  it('preserves a plain-text response body', () => {
    const result = buildResult({ bodyText: 'upstream access denied', body: 'upstream access denied' });

    expect(getApiCallErrorDetails(result)).toBe(
      '401 upstream access denied\n\nBody:\nupstream access denied'
    );
  });

  it('returns the summary when the response body is empty', () => {
    expect(getApiCallErrorDetails(buildResult())).toBe('HTTP 401');
  });
});
