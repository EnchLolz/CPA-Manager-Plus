import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { AxiosError, type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios';
import type * as AxiosModule from 'axios';
import { applyOAuthAliasWritePlans } from '@/features/authFiles/oauthAliasValidation';
import type { useAuthStore as AuthStore } from '@/stores/useAuthStore';
import { useConfigStore } from '@/stores/useConfigStore';

const { mocks, adapter } = vi.hoisted(() => ({
  mocks: { requestUse: vi.fn(), responseUse: vi.fn() },
  adapter: vi.fn<AxiosAdapter>(),
}));

vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof AxiosModule>();
  return {
    ...actual,
    default: {
      ...actual.default,
      create: (config: Parameters<typeof actual.default.create>[0]) => {
        const instance = actual.default.create({ ...config, adapter });
        const requestUse = instance.interceptors.request.use.bind(instance.interceptors.request);
        const responseUse = instance.interceptors.response.use.bind(instance.interceptors.response);
        vi.spyOn(instance.interceptors.request, 'use').mockImplementation((...args) => {
          mocks.requestUse(...args);
          return requestUse(...args);
        });
        vi.spyOn(instance.interceptors.response, 'use').mockImplementation((...args) => {
          mocks.responseUse(...args);
          return responseUse(...args);
        });
        return instance;
      },
    },
  };
});

import { apiClient, createScopedApiRequestConfig } from './client';
import { apiKeysApi } from './apiKeys';
import { authFilesApi } from './authFiles';

type RequestConfig = {
  baseURL?: string;
  url?: string;
  headers: Record<string, string>;
  cpampScopedRequest?: true;
  cpampConnectionEpoch?: number;
  withCredentials?: boolean;
};

const applyRequestInterceptor = (config: RequestConfig): RequestConfig => {
  const interceptor = mocks.requestUse.mock.calls[0]?.[0] as
    | ((request: RequestConfig) => RequestConfig)
    | undefined;
  if (!interceptor) throw new Error('request interceptor was not registered');
  return interceptor({ cpampConnectionEpoch: apiClient.getConnectionEpoch(), ...config });
};

const applyResponseErrorInterceptor = async (error: unknown): Promise<void> => {
  const interceptor = mocks.responseUse.mock.calls[0]?.[1] as
    | ((reason: unknown) => Promise<never>)
    | undefined;
  if (!interceptor) throw new Error('response interceptor was not registered');
  await interceptor(error);
};

const applyResponseSuccessInterceptor = (response: unknown): unknown => {
  const interceptor = mocks.responseUse.mock.calls[0]?.[0] as
    | ((value: unknown) => unknown)
    | undefined;
  if (!interceptor) throw new Error('response interceptor was not registered');
  return interceptor(response);
};

describe('ApiClient request scoping', () => {
  const dispatchEvent = vi.fn();

  beforeEach(() => {
    dispatchEvent.mockReset();
    vi.stubGlobal('window', { dispatchEvent });
    apiClient.setConfig({
      apiBase: 'http://new-cpa.local:8317',
      managementKey: 'new-cpa-key',
    });
  });

  it('preserves an explicit old connection while regular requests use the current connection', () => {
    const scoped = createScopedApiRequestConfig({
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    }) as RequestConfig;
    scoped.url = '/oauth-model-alias';

    expect(applyRequestInterceptor(scoped)).toMatchObject({
      baseURL: 'http://old-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
    });
    expect(applyRequestInterceptor({ url: '/oauth-model-alias', headers: {} })).toMatchObject({
      baseURL: 'http://new-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer new-cpa-key' },
    });
  });

  it('blocks absolute CPAMP targets before adding the Panel CPA key', () => {
    const request = { url: 'https://manager.example/control/api/v2/status', headers: {} };
    expect(() => applyRequestInterceptor(request)).toThrow('CPA Management target');
    expect(request.headers).not.toHaveProperty('Authorization');
    expect(() => applyRequestInterceptor({ url: '/api/v2/status', headers: {} })).toThrow(
      'CPA Management target'
    );
  });

  it('does not let a stale scoped 401 log out the current connection', async () => {
    const staleConfig = applyRequestInterceptor({
      ...(createScopedApiRequestConfig({
        apiBase: 'http://old-cpa.local:8317',
        managementKey: 'old-cpa-key',
      }) as RequestConfig),
      url: '/oauth-model-alias',
    });
    const currentConfig = applyRequestInterceptor({
      url: '/oauth-model-alias',
      headers: {},
    });
    const createUnauthorizedError = (config: RequestConfig) => ({
      isAxiosError: true,
      message: 'unauthorized',
      config,
      response: { status: 401, data: { message: 'unauthorized' } },
    });

    await expect(
      applyResponseErrorInterceptor(createUnauthorizedError(staleConfig))
    ).rejects.toThrow('unauthorized');
    expect(dispatchEvent).not.toHaveBeenCalled();

    await expect(
      applyResponseErrorInterceptor(createUnauthorizedError(currentConfig))
    ).rejects.toThrow('unauthorized');
    expect(dispatchEvent).toHaveBeenCalledTimes(1);
  });

  it('does not publish server metadata from a stale scoped response', () => {
    const staleConfig = applyRequestInterceptor({
      ...(createScopedApiRequestConfig({
        apiBase: 'http://old-cpa.local:8317',
        managementKey: 'old-cpa-key',
      }) as RequestConfig),
      url: '/oauth-model-alias',
    });
    const currentConfig = applyRequestInterceptor({
      url: '/oauth-model-alias',
      headers: {},
    });
    const createResponse = (config: RequestConfig) => ({
      config,
      headers: {
        'x-cpa-version': 'v1.2.3',
        'x-cpa-commit': '5bffd1514fba2ca7cbfd13bb6530a6f7d9d72d43',
        'x-cpa-support-plugin': 'true',
      },
    });

    applyResponseSuccessInterceptor(createResponse(staleConfig));
    expect(dispatchEvent).not.toHaveBeenCalled();

    applyResponseSuccessInterceptor(createResponse(currentConfig));
    expect(dispatchEvent).toHaveBeenCalledTimes(2);
    expect((dispatchEvent.mock.calls[0]?.[0] as CustomEvent).detail).toEqual({
      version: 'v1.2.3',
      commit: '5bffd1514fba2ca7cbfd13bb6530a6f7d9d72d43',
      buildDate: null,
    });
  });

  it('publishes a commit even when a development build omits version metadata', () => {
    const currentConfig = applyRequestInterceptor({
      url: '/config',
      headers: {},
    });

    applyResponseSuccessInterceptor({
      config: currentConfig,
      headers: { 'x-cpa-commit': '5bffd151' },
    });

    expect(dispatchEvent).toHaveBeenCalledTimes(1);
    expect((dispatchEvent.mock.calls[0]?.[0] as CustomEvent).detail).toEqual({
      version: null,
      commit: '5bffd151',
      buildDate: null,
    });
  });

  it('surfaces detailed response message when CPA returns machine error codes alongside message', async () => {
    const currentConfig = applyRequestInterceptor({
      url: '/config',
      headers: {},
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 400',
        config: currentConfig,
        response: {
          status: 400,
          data: {
            error: 'invalid_config',
            message: 'yaml: unmarshal errors:\n  line 4: field priority not found in type config.ClaudeModel',
          },
        },
      })
    ).rejects.toMatchObject({
      status: 400,
      message: 'yaml: unmarshal errors:\n  line 4: field priority not found in type config.ClaudeModel',
      details: {
        error: 'invalid_config',
        message: 'yaml: unmarshal errors:\n  line 4: field priority not found in type config.ClaudeModel',
      },
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 400',
        config: currentConfig,
        response: {
          status: 400,
          data: {
            error: 'Validation failed',
            message: 'base-url is required',
          },
        },
      })
    ).rejects.toMatchObject({
      status: 400,
      message: 'Validation failed: base-url is required',
    });
  });

  it('retains response headers and normalized etag on ApiError from Axios responses', async () => {
    const currentConfig = applyRequestInterceptor({
      url: '/config/api-keys/claude',
      headers: {},
    });
    const responseHeaders = {
      ETag: '  "sha256-etag-99"  ',
      'content-type': 'application/json',
    };

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 412',
        config: currentConfig,
        response: {
          status: 412,
          headers: responseHeaders,
          data: { error: 'precondition_failed' },
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 412,
      etag: '"sha256-etag-99"',
      headers: responseHeaders,
    });
  });

  it('strips weak W/ and w/ ETag prefixes when populating ApiError.etag', async () => {
    const currentConfig = applyRequestInterceptor({
      url: '/config/api-keys/claude',
      headers: {},
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 412',
        config: currentConfig,
        response: {
          status: 412,
          headers: { ETag: '  W/"sha256-weak-upper"  ' },
          data: { error: 'precondition_failed' },
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 412,
      etag: '"sha256-weak-upper"',
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 412',
        config: currentConfig,
        response: {
          status: 412,
          headers: { etag: 'w/"sha256-weak-lower"' },
          data: { error: 'precondition_failed' },
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 412,
      etag: '"sha256-weak-lower"',
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 412',
        config: currentConfig,
        response: {
          status: 412,
          headers: { etag: 'W/   ' },
          data: { error: 'precondition_failed' },
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 412,
      etag: undefined,
    });
  });

  it('increments connectionEpoch only when apiBase or managementKey changes', () => {
    const initialEpoch = apiClient.getConnectionEpoch();

    apiClient.setConfig({
      apiBase: 'http://new-cpa.local:8317',
      managementKey: 'new-cpa-key',
      timeout: 15_000,
    });
    expect(apiClient.getConnectionEpoch()).toBe(initialEpoch);

    apiClient.setConfig({
      apiBase: 'http://new-cpa.local:8317',
      managementKey: 'rotated-cpa-key',
    });
    expect(apiClient.getConnectionEpoch()).toBe(initialEpoch + 1);

    apiClient.setConfig({
      apiBase: 'http://other-cpa.local:8317',
      managementKey: 'rotated-cpa-key',
    });
    expect(apiClient.getConnectionEpoch()).toBe(initialEpoch + 2);
  });

  it('snapshots current v0 and v8 connection scopes and preserves them across later setConfig changes', async () => {
    apiClient.setConfig({
      apiBase: 'http://origin-a.local:8317',
      managementKey: 'key-origin-a',
    });

    const scopedV0 = apiClient.createCurrentScopedConfig();
    const scopedV8 = apiClient.createCurrentScopedV8Config();

    apiClient.setConfig({
      apiBase: 'http://origin-b.local:8317',
      managementKey: 'key-origin-b',
    });

    const preparedV0 = await applyRequestInterceptor({
      url: '/claude-api-key',
      ...scopedV0,
      headers: { ...(scopedV0.headers as Record<string, string>) },
    });
    expect(preparedV0.baseURL).toBe('http://origin-a.local:8317/v0/management');
    expect(preparedV0.headers.Authorization).toBe('Bearer key-origin-a');

    const preparedV8 = await applyRequestInterceptor({
      url: '/config/api-keys/claude',
      ...scopedV8,
      headers: {
        ...(scopedV8.headers as Record<string, string>),
        'If-Match': '"sha256-a"',
      },
    });
    expect(preparedV8.baseURL).toBe('http://origin-a.local:8317/v8/management');
    expect(preparedV8.headers.Authorization).toBe('Bearer key-origin-a');
    expect(preparedV8.headers['If-Match']).toBe('"sha256-a"');
  });

  it('attaches withCredentials only for exact same-origin requests when edge-auth cookie opt-in is enabled', async () => {
    const metaName = 'cpamp-edge-auth-same-origin-cookies';
    vi.stubGlobal('window', { location: new URL('https://manager.test/console') });
    vi.stubGlobal('document', {
      querySelector: () => null,
    });

    apiClient.setConfig({ apiBase: 'https://manager.test', managementKey: 'secret-key' });
    const defaultSameOrigin = await applyRequestInterceptor({
      baseURL: 'https://manager.test/v0/management',
      url: '/usage',
      headers: {},
    });
    expect(defaultSameOrigin).toMatchObject({
      withCredentials: false,
      headers: { Authorization: 'Bearer secret-key' },
    });

    vi.stubGlobal('document', {
      querySelector: (selector: string) =>
        selector === `meta[name="${metaName}"]`
          ? { getAttribute: (name: string) => (name === 'content' ? 'true' : null) }
          : null,
    });

    const enabledSameOrigin = await applyRequestInterceptor({
      baseURL: 'https://manager.test/v0/management',
      url: '/usage',
      headers: {},
    });
    expect(enabledSameOrigin).toMatchObject({
      withCredentials: true,
      headers: { Authorization: 'Bearer secret-key' },
    });

    apiClient.setConfig({ apiBase: 'https://external-cpa.test', managementKey: 'secret-key' });
    const enabledCrossOrigin = await applyRequestInterceptor({
      baseURL: 'https://external-cpa.test/v0/management',
      url: '/usage',
      withCredentials: true,
      headers: {},
    });
    expect(enabledCrossOrigin).toMatchObject({
      withCredentials: false,
      headers: { Authorization: 'Bearer secret-key' },
    });
    vi.unstubAllGlobals();
  });

  it('decodes bounded JSON Blob and string error bodies into ApiError message and details', async () => {
    const currentConfig = applyRequestInterceptor({
      url: '/credentials/download?name=missing.json',
      headers: {},
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 404',
        config: currentConfig,
        response: {
          status: 404,
          data: new Blob(['{"error":"file not found"}'], { type: 'application/json' }),
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 404,
      message: 'file not found',
      details: { error: 'file not found' },
      data: { error: 'file not found' },
    });

    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 404',
        config: currentConfig,
        response: {
          status: 404,
          data: '{"error":"log file not found"}',
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 404,
      message: 'log file not found',
      details: { error: 'log file not found' },
      data: { error: 'log file not found' },
    });

    const oversizedBlob = new Blob([`{"error":"${'a'.repeat(17 * 1024)}"}`], {
      type: 'application/json',
    });
    await expect(
      applyResponseErrorInterceptor({
        isAxiosError: true,
        message: 'Request failed with status code 404',
        config: currentConfig,
        response: {
          status: 404,
          data: oversizedBlob,
        },
      })
    ).rejects.toMatchObject({
      name: 'ApiError',
      status: 404,
      message: 'Request failed with status code 404',
      details: oversizedBlob,
    });
  });
});

describe('ApiClient session ownership through real management reads', () => {
  const sessionA = {
    apiBase: 'https://cpa-a.test',
    managementKey: 'test-a-key',
    sessionMode: 'external_panel' as const,
  };
  const sessionB = { ...sessionA, apiBase: 'https://cpa-b.test', managementKey: 'test-b-key' };
  const browserWindow = Object.assign(new EventTarget(), { location: new URL('https://panel.test') });
  const dispatchEvent = vi.spyOn(browserWindow, 'dispatchEvent');
  const memory = new Map<string, string>();
  const stubBrowser = () => {
    vi.stubGlobal('window', browserWindow);
    vi.stubGlobal('localStorage', {
      getItem: (key: string) => memory.get(key) ?? null,
      setItem: (key: string, value: string) => memory.set(key, value),
      removeItem: (key: string) => memory.delete(key),
    });
  };
  let auth: typeof AuthStore;
  const login = (session = sessionA) => auth.getState().login(session);
  const deferred = <T,>() => {
    // The test TypeScript target is ES2022, before Promise.withResolvers.
    let resolve!: (value: T) => void;
    const promise = new Promise<T>((done) => {
      resolve = done;
    });
    return { promise, resolve };
  };
  const response = (
    config: InternalAxiosRequestConfig,
    data: unknown,
    headers: Record<string, string> = {},
    status = 200
  ) => ({ config, data, headers, status, statusText: String(status) });
  const rejectedResponse = (config: InternalAxiosRequestConfig, status: number) =>
    new AxiosError(
      `HTTP ${status}`,
      'ERR_BAD_REQUEST',
      config,
      undefined,
      response(config, '', {}, status)
    );
  const configuration = (config: InternalAxiosRequestConfig) =>
    response(config, {}, { 'x-cpa-version': 'v8.1.0', 'x-cpa-support-plugin': 'false' });

  beforeAll(async () => {
    stubBrowser();
    // The auth store registers browser event listeners at module evaluation.
    ({ useAuthStore: auth } = await import('@/stores/useAuthStore'));
  });

  beforeEach(() => {
    stubBrowser();
    auth.getState().logout();
    dispatchEvent.mockClear();
    adapter.mockReset();
    adapter.mockImplementation(async (config) => configuration(config));
  });

  afterEach(() => {
    memory.clear();
    vi.unstubAllGlobals();
  });

  it.each([
    { transition: 'same-credentials login', useV0: false },
    { transition: 'A → B → A', useV0: true },
  ])(
    'keeps the new session after a late list 401 across $transition, but logs out on a current 401',
    async ({ transition, useV0 }) => {
      await login();
      const listStarted = deferred<InternalAxiosRequestConfig>();
      const finish = deferred<void>();
      if (useV0) {
        adapter.mockImplementationOnce(async (config) => {
          throw rejectedResponse(config, 405);
        });
      }
      adapter.mockImplementationOnce(async (config) => {
        listStarted.resolve(config);
        await finish.promise;
        throw rejectedResponse(config, 401);
      });
      const oldList = expect(apiKeysApi.list()).rejects.toMatchObject({ status: 401 });
      const config = await listStarted.promise;
      expect(config.url).toBe(useV0 ? '/api-keys' : '/config/access/api-keys');
      expect(config.baseURL).toBe(`https://cpa-a.test/${useV0 ? 'v0' : 'v8'}/management`);
      expect(config.headers.get('Authorization')).toBe('Bearer test-a-key');
      expect(config.headers.toJSON()).not.toHaveProperty('cpampConnectionEpoch');
      expect(config.params).toBeUndefined();
      expect(config.data).toBeUndefined();

      if (transition === 'A → B → A') await login(sessionB);
      await login();
      expect(auth.getState()).toMatchObject({ isAuthenticated: true, serverVersion: 'v8.1.0' });
      dispatchEvent.mockClear();
      finish.resolve();
      await oldList;
      expect(dispatchEvent).not.toHaveBeenCalled();
      expect(auth.getState().isAuthenticated).toBe(true);

      if (useV0) {
        adapter.mockImplementationOnce(async (config) => {
          throw rejectedResponse(config, 405);
        });
      }
      adapter.mockImplementationOnce(async (config) => {
        throw rejectedResponse(config, 401);
      });
      await expect(apiKeysApi.list()).rejects.toMatchObject({ status: 401 });
      expect(dispatchEvent.mock.calls.map(([event]) => event.type)).toEqual(['unauthorized']);
      expect(auth.getState().isAuthenticated).toBe(false);
    }
  );

  it.each(['v8', 'v0'])('does not return old list data or publish its %s metadata after same-credentials login', async (namespace) => {
    await login();
    const listStarted = deferred<InternalAxiosRequestConfig>();
    const finish = deferred<void>();
    if (namespace === 'v0') {
      adapter.mockImplementationOnce(async (config) => {
        throw rejectedResponse(config, 405);
      });
    }
    adapter.mockImplementationOnce(async (config) => {
      listStarted.resolve(config);
      await finish.promise;
      const keys = ['old-test-client-key'];
      return response(config, namespace === 'v8' ? keys : { 'api-keys': keys }, {
        'x-cpa-version': 'v8.0.0',
        'x-cpa-support-plugin': 'true',
      });
    });
    const oldList = expect(apiKeysApi.list()).rejects.toThrow('Connection changed');
    expect(await listStarted.promise).toMatchObject({
      baseURL: `https://cpa-a.test/${namespace}/management`,
      url: namespace === 'v8' ? '/config/access/api-keys' : '/api-keys',
    });
    auth.getState().logout();
    await login();
    dispatchEvent.mockClear();
    finish.resolve();
    await oldList;
    expect(dispatchEvent).not.toHaveBeenCalled();
    expect(auth.getState()).toMatchObject({ serverVersion: 'v8.1.0', supportsPlugin: false });
  });

  it.each([
    { action: 'rename', fails: false },
    { action: 'delete', fails: false },
    { action: 'rename', fails: true },
  ])('preserves alias batch commit and rollback semantics ($action, fails=$fails)', async ({ action, fails }) => {
    await login();
    const scope = apiClient.getConnectionScope();
    const plans = ['claude', 'codex'].map((channel) => {
      const name = `${channel}-upstream`;
      return {
        channel,
        previousMappings: [{ name, alias: 'shared' }],
        nextMappings: action === 'delete' ? [] : [{ name, alias: 'renamed' }],
      };
    });
    const finalWriteStarted = deferred<void>();
    const finish = deferred<void>();
    const writes: InternalAxiosRequestConfig[] = [];
    adapter.mockImplementation(async (config) => {
      if (config.method === 'get') return configuration(config);
      writes.push(config);
      if (writes.length === plans.length) {
        finalWriteStarted.resolve();
        await finish.promise;
        if (fails) throw rejectedResponse(config, 500);
        return response(config, undefined, { 'x-cpa-version': 'v8.0.0' }, 204);
      }
      return response(config, undefined, {}, 204);
    });

    const batch = applyOAuthAliasWritePlans(plans, (channel, mappings) =>
      authFilesApi.saveOauthModelAlias(channel, mappings, scope)
    );
    const outcome = fails
      ? expect(batch).rejects.toMatchObject({ status: 500 })
      : expect(batch).resolves.toBeUndefined();
    await finalWriteStarted.promise;
    if (!fails) await login();
    dispatchEvent.mockClear();
    finish.resolve();
    await outcome;

    const expectedWrites = [
      ...plans.map(({ channel, nextMappings }) => ({ channel, mappings: nextMappings })),
      ...(fails
        ? [...plans].reverse().map(({ channel, previousMappings }) => ({
            channel, mappings: previousMappings,
          }))
        : []),
    ];
    expect(writes.map(({ method, url, baseURL, headers, data }) => ({
      method, url, baseURL, authorization: headers.get('Authorization'), data,
    }))).toEqual(expectedWrites.map(({ channel, mappings }) => ({
      method: mappings.length ? 'put' : 'delete',
      url: `/config/oauth/model-alias/${channel}`,
      baseURL: 'https://cpa-a.test/v8/management',
      authorization: 'Bearer test-a-key',
      data: mappings.length ? JSON.stringify(mappings) : undefined,
    })));
    expect(dispatchEvent).not.toHaveBeenCalled();
    expect(auth.getState()).toMatchObject({ isAuthenticated: true, serverVersion: 'v8.1.0' });
  });

  it('keeps a v0 fallback within the list session that initiated the v8 request', async () => {
    await login();
    const listStarted = deferred<void>();
    const finish = deferred<void>();
    adapter.mockImplementationOnce(async (config) => {
      listStarted.resolve();
      await finish.promise;
      throw rejectedResponse(config, 405);
    });
    const oldList = expect(apiKeysApi.list()).rejects.toThrow('Connection changed');
    await listStarted.promise;
    await login();
    finish.resolve();
    await oldList;
    expect(adapter.mock.calls.some(([config]) => config.url === '/api-keys')).toBe(false);

    adapter
      .mockImplementationOnce(async (config) => {
        throw rejectedResponse(config, 405);
      })
      .mockImplementationOnce(async (config) => response(config, { 'api-keys': ['current-key'] }));
    await expect(apiKeysApi.list()).resolves.toEqual(['current-key']);
    expect(adapter.mock.lastCall?.[0]).toMatchObject({
      url: '/api-keys',
      baseURL: 'https://cpa-a.test/v0/management',
    });
  });

  it.each(['same-credentials login', 'A → B → A'])(
    'never dispatches a late top-bar config fallback across %s',
    async (transition) => {
      await login();
      const configStarted = deferred<InternalAxiosRequestConfig>();
      const finish = deferred<void>();
      adapter.mockImplementation(async (config) => {
        if (config.baseURL?.endsWith('/v0/management')) {
          throw rejectedResponse(config, 401);
        }
        return configuration(config);
      });
      adapter.mockImplementationOnce(async (config) => {
        expect(config.url).toBe('/config/api-keys');
        throw rejectedResponse(config, 404);
      });
      adapter.mockImplementationOnce(async (config) => {
        configStarted.resolve(config);
        await finish.promise;
        throw rejectedResponse(config, 405);
      });

      // Use the same forced store read as MainLayout's top-bar refresh.
      const refresh = useConfigStore.getState().fetchConfig(undefined, true);
      expect(await configStarted.promise).toMatchObject({
        url: '/config',
        baseURL: 'https://cpa-a.test/v8/management',
      });
      if (transition === 'A → B → A') await login(sessionB);
      await login();
      const currentConfig = useConfigStore.getState().config;
      dispatchEvent.mockClear();
      adapter.mockClear();

      finish.resolve();
      // A newer config read supersedes the old promise in the store.
      await expect(refresh).resolves.toBe(currentConfig);
      expect(adapter).not.toHaveBeenCalled();
      expect(dispatchEvent).not.toHaveBeenCalled();
      expect(auth.getState()).toMatchObject({ isAuthenticated: true, serverVersion: 'v8.1.0' });

      adapter.mockImplementation(async (config) => {
        if (config.baseURL?.endsWith('/v8/management')) throw rejectedResponse(config, 405);
        return response(config, { debug: true }, { 'x-cpa-version': 'v7.9.0' });
      });
      await expect(useConfigStore.getState().fetchConfig(undefined, true)).resolves.toMatchObject({
        debug: true,
        v8Supported: false,
      });
      expect(adapter.mock.calls.map(([config]) => [config.baseURL, config.url])).toContainEqual([
        'https://cpa-a.test/v0/management',
        '/config',
      ]);
      expect(auth.getState()).toMatchObject({ isAuthenticated: true, serverVersion: 'v7.9.0' });
    }
  );

  it('captures ownership before the asynchronous interceptor without invalidating a same-value config update', async () => {
    await login();
    adapter.mockClear();
    const oldRequest = apiClient.getV8('/config');
    const reconnect = login();
    await expect(oldRequest).rejects.toThrow('Connection changed');
    await reconnect;
    expect(adapter.mock.calls.map(([config]) => config.url).sort()).toEqual([
      '/config',
      '/config/api-keys',
    ]);

    dispatchEvent.mockClear();
    const currentRequest = apiClient.getV8('/config');
    apiClient.setConfig({ ...sessionA, timeout: 15_000 });
    await expect(currentRequest).resolves.toEqual({});
    expect(dispatchEvent.mock.calls.map(([event]) => event.type)).toEqual([
      'server-version-update',
      'server-plugin-support-update',
    ]);
  });
});
