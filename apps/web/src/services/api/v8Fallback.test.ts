import { afterEach, describe, expect, it, vi } from 'vitest';
import type * as AxiosNamespace from 'axios';
import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios';

const { adapter } = vi.hoisted(() => ({ adapter: vi.fn<AxiosAdapter>() }));

vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof AxiosNamespace>();
  return {
    ...actual,
    default: {
      ...actual.default,
      create: (config: Parameters<typeof actual.default.create>[0]) =>
        actual.default.create({ ...config, adapter }),
    },
  };
});

import { apiClient, createScopedApiRequestConfig } from './client';
import {
  isOmittedV8ConfigLeafError,
  isResourceNotFoundError,
  isSafeV8FallbackError,
  normalizeV8FallbackErrorPayload,
  readErrorDetails,
  runV8WithFallback,
  v8FirstGet,
  v8FirstGetRaw,
  v8FirstPatch,
  withV0FallbackRequestConfig,
  withV8RequestConfig,
} from './v8Fallback';

afterEach(() => {
  vi.unstubAllGlobals();
  adapter.mockReset();
});

// The web TypeScript target predates Promise.withResolvers.
const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
};

describe('v8Fallback error classification', () => {
  it.each([404, 405])('avoids retired routes on explicit CPA 8.2+ HTTP %i', (status) => {
    for (const version of ['v8.2.0', '8.10.1', '9.0.0']) {
      expect(isSafeV8FallbackError({ status, headers: { 'X-CPA-Version': version } })).toBe(false);
    }
    for (const version of ['8.1.29', 'dev', '']) {
      expect(isSafeV8FallbackError({ status, headers: { 'x-cpa-version': version } })).toBe(true);
    }
  });

  it('classifies route-missing 404/405 as safe to fall back while blocking non-404/405 and network errors', () => {
    expect(isSafeV8FallbackError(Object.assign(new Error('Not Found'), { status: 404 }))).toBe(true);
    expect(isSafeV8FallbackError(Object.assign(new Error('Method Not Allowed'), { status: 405 }))).toBe(
      true
    );

    for (const status of [400, 401, 403, 409, 412, 422, 500, 502, 503]) {
      expect(
        isSafeV8FallbackError(Object.assign(new Error(`HTTP ${status}`), { status }))
      ).toBe(false);
    }
    expect(isSafeV8FallbackError(new Error('Network Error'))).toBe(false);
  });

  it('never classifies CPA resource-not-found JSON 404 payloads as route-missing fallback candidates', () => {
    const resourceErrors = [
      { error: 'auth not found' },
      { error: 'file not found' },
      { error: 'auth file not found' },
      { error: 'credential not found' },
      { error: 'config api key entry not found' },
      { error: 'log directory not found' },
      { error: 'log file not found' },
      { error: 'log file not found for the given request ID' },
      { status: 'error', error: 'unknown or expired state' },
      { error: 'plugin_not_found', message: 'plugin not found' },
      { error: 'plugin_store_source_not_found' },
      { error: 'provider_not_found' },
    ];

    for (const details of resourceErrors) {
      const err = Object.assign(new Error('Not Found'), { status: 404, details });
      expect(isResourceNotFoundError(err)).toBe(true);
      expect(isSafeV8FallbackError(err)).toBe(false);
    }
  });

  it('distinguishes omitted v8 config leaf 404 {"error":"not_found"} from legacy pre-v8 404s', () => {
    const v8LeafOmitted = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
      headers: { 'x-cpa-version': 'v8.1.29', etag: '"leaf-etag"' },
    });
    expect(isOmittedV8ConfigLeafError(v8LeafOmitted)).toBe(true);
    expect(isSafeV8FallbackError(v8LeafOmitted, { isConfigLeaf: true })).toBe(false);
    // On non-config endpoints, generic {"error":"not_found"} can fall back when no resource error matches.
    expect(isSafeV8FallbackError(v8LeafOmitted, { isConfigLeaf: false })).toBe(true);

    const legacyVersioned = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
      headers: { 'x-cpa-version': 'v7.9.0' },
    });
    expect(isOmittedV8ConfigLeafError(legacyVersioned)).toBe(false);
    expect(isSafeV8FallbackError(legacyVersioned, { isConfigLeaf: true })).toBe(true);

    const managerProxyError = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found', code: 'proxy_route_disabled' },
    });
    expect(isOmittedV8ConfigLeafError(managerProxyError)).toBe(false);
    expect(isSafeV8FallbackError(managerProxyError, { isConfigLeaf: true })).toBe(true);

    const headerlessNotFound = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
    });
    expect(isOmittedV8ConfigLeafError(headerlessNotFound)).toBe(false);
    expect(isSafeV8FallbackError(headerlessNotFound, { isConfigLeaf: true })).toBe(true);

    const devBuildServerIdOnly = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
      headers: { 'x-cpa-server-id': 'srv-dev-123' },
    });
    expect(isOmittedV8ConfigLeafError(devBuildServerIdOnly)).toBe(true);
    expect(isSafeV8FallbackError(devBuildServerIdOnly, { isConfigLeaf: true })).toBe(false);

    const devBuildWithDevVersion = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
      headers: { 'x-cpa-version': 'dev', 'x-cpa-server-id': 'srv-dev-123' },
    });
    expect(isOmittedV8ConfigLeafError(devBuildWithDevVersion)).toBe(true);

    const legacyWithServerId = Object.assign(new Error('not_found'), {
      status: 404,
      details: { error: 'not_found' },
      headers: { 'x-cpa-version': '7.9.0', 'x-cpa-server-id': 'srv-legacy' },
    });
    expect(isOmittedV8ConfigLeafError(legacyWithServerId)).toBe(false);
    expect(isSafeV8FallbackError(legacyWithServerId, { isConfigLeaf: true })).toBe(true);
  });

  it('rewrites scoped RequestConfig baseURLs and strips If-Match on v0 fallback', () => {
    const scope = { apiBase: 'http://cpa.local:8317', managementKey: 'key-1' };
    const scoped = createScopedApiRequestConfig(scope);
    const controller = new AbortController();

    const v8Config = withV8RequestConfig({
      ...scoped,
      headers: { ...scoped.headers, 'If-Match': '"v8-etag"' },
      signal: controller.signal,
    });
    expect(v8Config.baseURL).toBe('http://cpa.local:8317/v8/management');
    expect(v8Config.cpampV8Namespace).toBe(true);
    expect(v8Config.headers?.['If-Match']).toBe('"v8-etag"');
    expect(v8Config.signal).toBe(controller.signal);

    const v0Config = withV0FallbackRequestConfig(v8Config);
    expect(v0Config?.baseURL).toBe('http://cpa.local:8317/v0/management');
    expect((v0Config as Record<string, unknown>)?.cpampV8Namespace).toBeUndefined();
    expect(v0Config?.headers).toEqual({ Authorization: 'Bearer key-1' });
    expect(v0Config?.signal).toBe(controller.signal);
  });

  it('runs omitted leaf handler on v8 config leaf 404 not_found without invoking v0', async () => {
    const v0 = vi.fn();
    const result = await runV8WithFallback({
      v8: async () => {
        throw Object.assign(new Error('not_found'), {
          status: 404,
          details: { error: 'not_found' },
          headers: { 'x-cpa-version': '8.1.29' },
        });
      },
      v0,
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => ['default'],
    });

    expect(result).toEqual(['default']);
    expect(v0).not.toHaveBeenCalled();
  });

  it('falls back to v0 when config leaf 404 {"error":"not_found"} lacks CPA v8 headers', async () => {
    const v0 = vi.fn().mockResolvedValue(['from-v0']);
    const result = await runV8WithFallback({
      v8: async () => {
        throw Object.assign(new Error('not_found'), {
          status: 404,
          details: { error: 'not_found' },
        });
      },
      v0,
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => ['default'],
    });

    expect(result).toEqual(['from-v0']);
    expect(v0).toHaveBeenCalledTimes(1);
  });

  it.each([
    { kind: 'omitted', version: '8.1.29' },
    { kind: 'fallback-eligible', version: '7.9.0' },
  ])('rejects a stale $kind error after asynchronous classification', async ({ version }) => {
    const session = { apiBase: 'http://cpa.local:8317', managementKey: 'test-key' };
    apiClient.setConfig(session);
    const reading = deferred<void>();
    const body = deferred<string>();
    const v8Error = Object.assign(new Error('Not Found'), {
      status: 404,
      headers: { 'x-cpa-version': version },
      details: {
        size: 21,
        text: () => {
          reading.resolve();
          return body.promise;
        },
      },
    });
    const v0 = vi.fn().mockResolvedValue('legacy');
    const onOmittedConfigLeaf = vi.fn().mockReturnValue('default');
    const rejected = expect(
      runV8WithFallback({
        v8: async () => {
          throw v8Error;
        },
        v0,
        isConfigLeaf: true,
        onOmittedConfigLeaf,
      })
    ).rejects.toThrow('Connection changed');

    await reading.promise;
    apiClient.setConfig(session, { newSession: true });
    body.resolve('{"error":"not_found"}');
    await rejected;
    expect(v0).not.toHaveBeenCalled();
    expect(onOmittedConfigLeaf).not.toHaveBeenCalled();
  });

  it('decodes Blob and raw JSON string error payloads before classifying 404s in runV8WithFallback', async () => {
    const blobErr = Object.assign(new Error('Request failed'), {
      status: 404,
      details: new Blob(['{"error":"file not found"}'], { type: 'application/json' }),
    });
    const v0ForBlob = vi.fn();
    await expect(
      runV8WithFallback({
        v8: async () => {
          throw blobErr;
        },
        v0: v0ForBlob,
      })
    ).rejects.toBe(blobErr);
    expect(v0ForBlob).not.toHaveBeenCalled();
    expect(readErrorDetails(blobErr)).toEqual({ error: 'file not found' });

    const strErr = Object.assign(new Error('Request failed'), {
      status: 404,
      details: '{"error":"log file not found"}',
    });
    const v0ForStr = vi.fn();
    await expect(
      runV8WithFallback({
        v8: async () => {
          throw strErr;
        },
        v0: v0ForStr,
      })
    ).rejects.toBe(strErr);
    expect(v0ForStr).not.toHaveBeenCalled();

    const leafBlobErr = Object.assign(new Error('not_found'), {
      status: 404,
      details: new Blob(['{"error":"not_found"}'], { type: 'application/json' }),
      headers: { 'x-cpa-version': '8.1.29' },
    });
    await normalizeV8FallbackErrorPayload(leafBlobErr);
    expect(isOmittedV8ConfigLeafError(leafBlobErr)).toBe(true);

    const nonJsonBlobErr = Object.assign(new Error('Not Found'), {
      status: 404,
      details: new Blob(['404 page not found'], { type: 'text/plain' }),
    });
    const v0ForPlainBlob = vi.fn().mockResolvedValue('v0-ok');
    await expect(
      runV8WithFallback({
        v8: async () => {
          throw nonJsonBlobErr;
        },
        v0: v0ForPlainBlob,
      })
    ).resolves.toBe('v0-ok');
    expect(v0ForPlainBlob).toHaveBeenCalledTimes(1);

    const oversizedBlobErr = Object.assign(new Error('Not Found'), {
      status: 404,
      details: new Blob([`{"error":"file not found","pad":"${'x'.repeat(17 * 1024)}"}`], {
        type: 'application/json',
      }),
    });
    const v0ForOversized = vi.fn().mockResolvedValue('v0-oversized-ok');
    await expect(
      runV8WithFallback({
        v8: async () => {
          throw oversizedBlobErr;
        },
        v0: v0ForOversized,
      })
    ).resolves.toBe('v0-oversized-ok');
    expect(v0ForOversized).toHaveBeenCalledTimes(1);
  });
});

describe('v8Fallback real ApiClient transport across Panel Lite and Full Web', () => {
  it.each([
    {
      name: 'Panel Lite',
      apiBase: 'http://cpa.local:8317',
      expectedV8Base: 'http://cpa.local:8317/v8/management',
      expectedV0Base: 'http://cpa.local:8317/v0/management',
    },
    {
      name: 'Full Web',
      apiBase: 'https://manager.example/control/api/v2/cpamp',
      expectedV8Base: 'https://manager.example/control/api/v2/cpamp/v8/management',
      expectedV0Base: 'https://manager.example/control/api/v2/cpamp/v0/management',
    },
  ])(
    'tries v8 first and falls back to v0 on route-missing 404 in $name mode',
    async ({ apiBase, expectedV8Base, expectedV0Base }) => {
      vi.stubGlobal('window', { dispatchEvent: vi.fn(), location: new URL('https://manager.example') });
      apiClient.setConfig({ apiBase, managementKey: 'secret-token' });

      const seen: InternalAxiosRequestConfig[] = [];
      adapter.mockImplementation(async (config) => {
        seen.push(config);
        if (config.baseURL === expectedV8Base) {
          throw {
            isAxiosError: true,
            response: { status: 404, data: '404 page not found', headers: {} },
            config,
          };
        }
        return {
          data: { 'latest-version': 'v7.9.0' },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        };
      });

      const result = await v8FirstGet('/server/latest-version', '/latest-version');
      expect(result).toEqual({ 'latest-version': 'v7.9.0' });
      expect(seen).toHaveLength(2);
      expect(seen[0]?.baseURL).toBe(expectedV8Base);
      expect(seen[0]?.url).toBe('/server/latest-version');
      expect(seen[1]?.baseURL).toBe(expectedV0Base);
      expect(seen[1]?.url).toBe('/latest-version');
    }
  );

  it.each(['v8', 'v0'])(
    'checks session ownership before PATCH fallback, not after a confirmed write (%s)',
    async (pendingNamespace) => {
      const dispatchEvent = vi.fn();
      vi.stubGlobal('window', { dispatchEvent, location: new URL('https://manager.example') });
      const session = { apiBase: 'http://cpa.local:8317', managementKey: 'test-key' };
      apiClient.setConfig(session);
      const scope = createScopedApiRequestConfig(session);
      const started = deferred<void>();
      const finish = deferred<void>();
      adapter.mockImplementation(async (config) => {
        const isV8 = config.baseURL?.endsWith('/v8/management');
        if (pendingNamespace === (isV8 ? 'v8' : 'v0')) {
          started.resolve();
          await finish.promise;
        }
        if (isV8) {
          throw {
            isAxiosError: true,
            response: { status: 405, data: 'Method Not Allowed', headers: {} },
            config,
          };
        }
        return {
          data: { status: 'ok' },
          status: 200,
          statusText: 'OK',
          headers: { 'x-cpa-version': 'v7.9.0' },
          config,
        };
      });
      const write = v8FirstPatch(
        '/config/requests/proxy-url', '/proxy-url', 'proxy', { value: 'proxy' },
        { ...scope, headers: { ...scope.headers, 'If-Match': '"v8-etag"' } }
      );
      const outcome =
        pendingNamespace === 'v8'
          ? expect(write).rejects.toThrow('Connection changed')
          : expect(write).resolves.toEqual({ status: 'ok' });

      await started.promise;
      apiClient.setConfig(session, { newSession: true });
      finish.resolve();
      await outcome;

      expect(adapter.mock.calls[0]?.[0].headers.get('If-Match')).toBe('"v8-etag"');
      expect(dispatchEvent).not.toHaveBeenCalled();
      if (pendingNamespace === 'v8') {
        expect(adapter).toHaveBeenCalledTimes(1);
      } else {
        expect(adapter).toHaveBeenCalledTimes(2);
        const fallback = adapter.mock.calls[1]?.[0];
        expect(fallback).toMatchObject({
          baseURL: 'http://cpa.local:8317/v0/management',
          url: '/proxy-url',
          data: '{"value":"proxy"}',
        });
        expect(fallback?.headers.get('Authorization')).toBe('Bearer test-key');
        expect(fallback?.headers.has('If-Match')).toBe(false);
      }
    }
  );

  it('decodes Blob 404 error responses from real ApiClient without falling back to v0', async () => {
    vi.stubGlobal('window', { dispatchEvent: vi.fn(), location: new URL('https://manager.example') });
    apiClient.setConfig({ apiBase: 'http://cpa.local:8317', managementKey: 'secret-token' });

    const seen: InternalAxiosRequestConfig[] = [];
    adapter.mockImplementation(async (config) => {
      seen.push(config);
      throw {
        isAxiosError: true,
        message: 'Request failed with status code 404',
        response: {
          status: 404,
          data: new Blob(['{"error":"file not found"}'], { type: 'application/json' }),
          headers: { 'x-cpa-version': '8.1.29' },
        },
        config,
      };
    });

    await expect(
      v8FirstGetRaw('/credentials/download?name=missing.json', '/auth-files/download?name=missing.json', {
        responseType: 'blob',
      })
    ).rejects.toMatchObject({
      status: 404,
      message: 'file not found',
      details: { error: 'file not found' },
    });
    expect(seen).toHaveLength(1);
    expect(seen[0]?.baseURL).toBe('http://cpa.local:8317/v8/management');
  });
});
