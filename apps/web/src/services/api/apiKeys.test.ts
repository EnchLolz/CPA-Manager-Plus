import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
    getRaw: vi.fn(),
    put: vi.fn(),
    patch: vi.fn(),
    delete: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    getRaw: mocks.getRaw,
    put: mocks.put,
    patch: mocks.patch,
    delete: mocks.delete,
  },
}));

import { apiKeysApi } from './apiKeys';

const notFoundError = Object.assign(new Error('Not Found'), { status: 404 });

beforeEach(() => {
  mocks.get.mockReset();
  mocks.getRaw.mockReset();
  mocks.put.mockReset();
  mocks.patch.mockReset();
  mocks.delete.mockReset();
});

describe('apiKeysApi.list v8-first and v0 fallback contracts', () => {
  it('prefers GET /config/access/api-keys over v8 namespace and returns raw string array', async () => {
    mocks.get.mockResolvedValueOnce(['sk-v8-1', 'sk-v8-2']);

    await expect(apiKeysApi.list()).resolves.toEqual(['sk-v8-1', 'sk-v8-2']);
    expect(mocks.get).toHaveBeenCalledWith('/config/access/api-keys', { cpampV8Namespace: true });
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });

  it('returns [] when v8 /config/access/api-keys returns omitted leaf 404 {"error":"not_found"}', async () => {
    mocks.get.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': 'v8.1.29' },
      })
    );

    await expect(apiKeysApi.list()).resolves.toEqual([]);
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });

  it('falls back to v0 GET /api-keys when 404 {"error":"not_found"} lacks CPA v8 headers', async () => {
    mocks.get
      .mockRejectedValueOnce(
        Object.assign(new Error('not_found'), {
          status: 404,
          details: { error: 'not_found' },
        })
      )
      .mockResolvedValueOnce({ 'api-keys': ['sk-v0-from-headerless'] });

    await expect(apiKeysApi.list()).resolves.toEqual(['sk-v0-from-headerless']);
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/api-keys');
  });

  it('returns an empty list on null v8 payload and rejects non-array v8 payloads', async () => {
    mocks.get.mockResolvedValueOnce(null);
    await expect(apiKeysApi.list()).resolves.toEqual([]);

    mocks.get.mockResolvedValueOnce({ bad: true });
    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it('propagates 401/403/5xx from v8 without falling back to v0', async () => {
    const unauthorized = Object.assign(new Error('Unauthorized'), { status: 401 });
    mocks.get.mockRejectedValueOnce(unauthorized);

    await expect(apiKeysApi.list()).rejects.toBe(unauthorized);
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });
});

describe('apiKeysApi.list v0 fallback response contract (after v8 404/405)', () => {
  it('returns an empty list for an explicit empty kebab-case list', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({ 'api-keys': [] });

    await expect(apiKeysApi.list()).resolves.toEqual([]);
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/api-keys');
  });

  it('returns an empty list for an explicit null kebab-case list', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({ 'api-keys': null });

    await expect(apiKeysApi.list()).resolves.toEqual([]);
  });

  it('returns an empty list for an explicit null camelCase list', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({ apiKeys: null });

    await expect(apiKeysApi.list()).resolves.toEqual([]);
  });

  it('rejects a response without a recognized API-key field', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({});

    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it('rejects a response with an unrelated field', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({ unexpected: ['sk-a'] });

    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it.each([
    ['a scalar', { 'api-keys': 'sk-a' }],
    ['an object', { 'api-keys': { a: 'sk-a' } }],
  ])('rejects a response whose API-key field is %s', async (_label, response) => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce(response);

    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it('keeps the camelCase fallback', async () => {
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({ apiKeys: ['fallback'] });

    await expect(apiKeysApi.list()).resolves.toEqual(['fallback']);
  });

  it('prefers the kebab-case field when both fields exist', async () => {
    mocks.get
      .mockRejectedValueOnce(notFoundError)
      .mockResolvedValueOnce({ 'api-keys': ['canonical'], apiKeys: ['fallback'] });

    await expect(apiKeysApi.list()).resolves.toEqual(['canonical']);
  });

  it('preserves canonical string values exactly', async () => {
    mocks.get
      .mockRejectedValueOnce(notFoundError)
      .mockResolvedValueOnce({ 'api-keys': ['  sk-a  '] });

    await expect(apiKeysApi.list()).resolves.toEqual(['  sk-a  ']);
  });

  it('preserves server-masked online API-key entries verbatim', async () => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({
      'api-keys': ['cpamp_sk_…1111', 'sk-…2222', '…9999'],
    });

    await expect(apiKeysApi.list()).resolves.toEqual(['cpamp_sk_…1111', 'sk-…2222', '…9999']);
  });

  it.each([
    ['a number', ['sk-a', 2]],
    ['null', ['sk-a', null]],
    ['an object', ['sk-a', { bad: true }]],
  ])('rejects an API-key list containing %s elements', async (_label, keys) => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce({ 'api-keys': keys });

    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it.each([
    ['an array', ['sk-a']],
    ['a scalar', 'sk-a'],
  ])('rejects a top-level %s response', async (_label, response) => {
    mocks.get.mockRejectedValueOnce(notFoundError).mockResolvedValueOnce(response);

    await expect(apiKeysApi.list()).rejects.toThrow('Invalid API key list response');
  });

  it('propagates a transport failure from the canonical API request', async () => {
    const error = new Error('network unavailable');
    mocks.get.mockRejectedValueOnce(error);

    await expect(apiKeysApi.list()).rejects.toBe(error);
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });
});

describe('apiKeysApi mutations (v8 read-modify-write + ETag and v0 fallback)', () => {
  it('replaces whole key list via v8 PUT /config/access/api-keys first', async () => {
    mocks.put.mockResolvedValueOnce({ status: 'ok' });

    await apiKeysApi.replace(['k1', 'k2']);

    expect(mocks.put).toHaveBeenCalledWith(
      '/config/access/api-keys',
      ['k1', 'k2'],
      { cpampV8Namespace: true }
    );
  });

  it('updates and deletes keys on v8 using getRawV8 + If-Match + PUT', async () => {
    mocks.getRaw.mockResolvedValueOnce({
      data: ['old-key', 'keep-key'],
      headers: { etag: '"etag-keys-1"' },
    });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });

    await apiKeysApi.replaceValue('old-key', 'new-key');
    expect(mocks.getRaw).toHaveBeenCalledWith('/config/access/api-keys', {
      cpampV8Namespace: true,
    });
    expect(mocks.put).toHaveBeenCalledWith(
      '/config/access/api-keys',
      ['new-key', 'keep-key'],
      { cpampV8Namespace: true, headers: { 'If-Match': '"etag-keys-1"' } }
    );

    mocks.getRaw.mockResolvedValueOnce({
      data: ['new-key', 'keep-key'],
      headers: { etag: '"etag-keys-2"' },
    });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });
    await apiKeysApi.deleteValue('new-key');
    expect(mocks.put).toHaveBeenLastCalledWith(
      '/config/access/api-keys',
      ['keep-key'],
      { cpampV8Namespace: true, headers: { 'If-Match': '"etag-keys-2"' } }
    );

    mocks.getRaw.mockResolvedValueOnce({
      data: ['keep-key', 'second-key'],
      headers: {},
    });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });
    await apiKeysApi.delete(0);
    expect(mocks.put).toHaveBeenLastCalledWith(
      '/config/access/api-keys',
      ['second-key'],
      { cpampV8Namespace: true }
    );
  });

  it('writes empty array with If-Match when last v8 key is deleted', async () => {
    mocks.getRaw.mockResolvedValueOnce({
      data: ['only-key'],
      headers: { etag: '"etag-last"' },
    });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });

    await apiKeysApi.deleteValue('only-key');
    expect(mocks.put).toHaveBeenLastCalledWith(
      '/config/access/api-keys',
      [],
      { cpampV8Namespace: true, headers: { 'If-Match': '"etag-last"' } }
    );
  });

  it('rejects missing replaceValue target with 404 and skips no-op deleteValue PUTs without falling back on 412 or invalid index', async () => {
    mocks.getRaw.mockResolvedValueOnce({
      data: ['existing'],
      headers: { etag: '"stale"' },
    });
    const conflict = Object.assign(new Error('Precondition Failed'), { status: 412 });
    mocks.put.mockRejectedValueOnce(conflict);

    await expect(apiKeysApi.replaceValue('existing', 'next')).rejects.toBe(conflict);
    expect(mocks.patch).not.toHaveBeenCalled();

    mocks.put.mockReset();
    mocks.getRaw.mockResolvedValueOnce({ data: ['existing'], headers: { etag: '"etag-up"' } });
    await expect(apiKeysApi.replaceValue('missing', 'next')).rejects.toMatchObject({
      status: 404,
      message: 'API key not found',
    });
    expect(mocks.put).not.toHaveBeenCalled();
    expect(mocks.patch).not.toHaveBeenCalled();

    mocks.getRaw.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': '8.1.29' },
      })
    );
    await expect(apiKeysApi.replaceValue('missing', 'next')).rejects.toMatchObject({
      status: 404,
      message: 'API key not found',
    });
    expect(mocks.put).not.toHaveBeenCalled();
    expect(mocks.patch).not.toHaveBeenCalled();

    mocks.getRaw.mockResolvedValueOnce({ data: ['existing'], headers: { etag: '"etag-del"' } });
    await expect(apiKeysApi.deleteValue('absent')).resolves.toEqual({ status: 'ok' });
    expect(mocks.put).not.toHaveBeenCalled();
    expect(mocks.delete).not.toHaveBeenCalled();

    mocks.getRaw.mockResolvedValueOnce({ data: ['existing'], headers: {} });
    await expect(apiKeysApi.update(99, 'next')).rejects.toThrow('Invalid API key index');
    expect(mocks.patch).not.toHaveBeenCalled();
  });

  it('falls back to v0 /api-keys patch and delete when v8 route returns 404', async () => {
    mocks.getRaw.mockRejectedValueOnce(notFoundError).mockRejectedValueOnce(notFoundError);
    mocks.patch.mockResolvedValueOnce({});
    mocks.delete.mockResolvedValueOnce({});

    await apiKeysApi.replaceValue('old-key', 'new-key');
    expect(mocks.patch).toHaveBeenCalledWith('/api-keys', {
      old: 'old-key',
      new: 'new-key',
    });

    await apiKeysApi.deleteValue('key/with ?&');
    expect(mocks.delete).toHaveBeenCalledWith('/api-keys?value=key%2Fwith%20%3F%26');
  });
});
