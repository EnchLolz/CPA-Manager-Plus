import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  delete: vi.fn(),
  getV8: vi.fn(),
  putV8: vi.fn(),
  deleteV8: vi.fn(),
  getRawV8: vi.fn(),
  epoch: 0,
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    put: mocks.put,
    delete: mocks.delete,
    getV8: mocks.getV8,
    putV8: mocks.putV8,
    deleteV8: mocks.deleteV8,
    getRawV8: mocks.getRawV8,
    getConnectionEpoch: () => mocks.epoch,
  },
}));

import { configApi } from './config';
import { providersApi } from './providers';

describe('configApi.getConfig', () => {
  beforeEach(() => {
    mocks.get.mockReset();
    mocks.put.mockReset();
    mocks.delete.mockReset();
    mocks.getV8.mockReset();
    mocks.putV8.mockReset();
    mocks.deleteV8.mockReset();
    mocks.getRawV8.mockReset();
    mocks.epoch = 0;
    providersApi.setLatestV8ConfigEtag(undefined);
    mocks.getV8.mockRejectedValue(Object.assign(new Error('Not Found'), { status: 404 }));
  });
  it('overlays all 8 CPA v8 provider families including meta and records v8Supported + v8Etag', async () => {
    mocks.get.mockResolvedValueOnce({
      debug: true,
      'api-keys': ['client-key-1'],
      'meta-api-key': [{ 'api-key': 'legacy-meta' }],
    });
    mocks.getRawV8.mockResolvedValueOnce({
      data: {
        claude: [{ name: 'Claude Pool', keys: [{ 'api-key': 'sk-ant-1', auth_index: 'c-1' }] }],
        meta: [
          {
            name: 'Meta Endpoint',
            'base-url': 'https://meta.example/v1',
            keys: [{ 'api-key': '', auth_index: 'meta-1' }],
          },
        ],
      },
      headers: { ETag: '"v8-etag-42"' },
    });

    const config = await configApi.getConfig();
    expect(config.v8Supported).toBe(true);
    expect(config.v8Etag).toBe('"v8-etag-42"');
    expect(config.apiKeys).toEqual(['client-key-1']);
    expect(config.claudeApiKeys?.[0]).toMatchObject({
      name: 'Claude Pool',
      apiKey: 'sk-ant-1',
      authIndex: 'c-1',
    });
    expect(config.metaApiKeys?.[0]).toMatchObject({
      name: 'Meta Endpoint',
      apiKey: '',
      baseUrl: 'https://meta.example/v1',
      authIndex: 'meta-1',
    });
    expect(providersApi.getLatestV8ConfigEtag()).toBe('"v8-etag-42"');
  });

  it('initializes all 8 provider arrays to empty when v8 returns 404 not_found', async () => {
    providersApi.setLatestV8ConfigEtag('"stale-before-empty"');
    mocks.get.mockResolvedValueOnce({
      debug: false,
      'claude-api-key': [{ 'api-key': 'stale-v0-key' }],
    });
    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': '8.1.29' },
      })
    );

    const config = await configApi.getConfig();
    expect(config.v8Supported).toBe(true);
    expect(config.v8Etag).toBeUndefined();
    expect(config.geminiApiKeys).toEqual([]);
    expect(config.interactionsApiKeys).toEqual([]);
    expect(config.codexApiKeys).toEqual([]);
    expect(config.xaiApiKeys).toEqual([]);
    expect(config.claudeApiKeys).toEqual([]);
    expect(config.vertexApiKeys).toEqual([]);
    expect(config.metaApiKeys).toEqual([]);
    expect(config.openaiCompatibility).toEqual([]);
    expect(providersApi.getLatestV8ConfigEtag()).toBeUndefined();
  });

  it('marks v8Supported false and preserves v0 provider arrays when v8 endpoint returns 404/405 unsupported', async () => {
    providersApi.setLatestV8ConfigEtag('"stale-before-unsupported"');
    mocks.get.mockResolvedValueOnce({
      'claude-api-key': [{ 'api-key': 'v0-claude' }],
      'meta-api-key': [{ 'api-key': 'v0-meta' }],
    });
    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('Method Not Allowed'), { status: 405 })
    );

    const config = await configApi.getConfig();
    expect(config.v8Supported).toBe(false);
    expect(config.claudeApiKeys).toEqual([{ apiKey: 'v0-claude' }]);
    expect(config.metaApiKeys).toEqual([{ apiKey: 'v0-meta' }]);
    expect(providersApi.getLatestV8ConfigEtag()).toBeUndefined();
  });

  it('treats headerless 404 {"error":"not_found"} from /config/api-keys as unsupported and preserves v0 providers', async () => {
    mocks.get.mockResolvedValueOnce({
      'claude-api-key': [{ 'api-key': 'v0-claude' }],
    });
    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
      })
    );

    const config = await configApi.getConfig();
    expect(config.v8Supported).toBe(false);
    expect(config.claudeApiKeys).toEqual([{ apiKey: 'v0-claude' }]);
  });

  it('prefers GET /v8/management/config first and does not fall back on 401/5xx errors', async () => {
    mocks.getV8.mockResolvedValueOnce({
      observability: { logs: { debug: true, 'request-log': true } },
      requests: { 'proxy-url': 'http://proxy:8080' },
      routing: { strategy: 'fill-first', 'force-model-prefix': true, retry: { 'request-retry': 2 } },
      access: { 'api-keys': ['v8-client-key'] },
    });
    mocks.getRawV8.mockResolvedValueOnce({ data: {}, headers: { etag: '"v8-cfg-etag"' } });

    const config = await configApi.getConfig();
    expect(mocks.getV8).toHaveBeenCalledWith('/config');
    expect(mocks.get).not.toHaveBeenCalled();
    expect(config).toMatchObject({
      debug: true,
      requestLog: true,
      proxyUrl: 'http://proxy:8080',
      routingStrategy: 'fill-first',
      forceModelPrefix: true,
      requestRetry: 2,
      apiKeys: ['v8-client-key'],
      v8Supported: true,
      v8Etag: '"v8-cfg-etag"',
    });

    mocks.getV8.mockRejectedValueOnce(Object.assign(new Error('Unauthorized'), { status: 401 }));
    mocks.getRawV8.mockResolvedValueOnce({ data: {}, headers: {} });
    await expect(configApi.getConfig()).rejects.toMatchObject({ status: 401 });
    expect(mocks.get).not.toHaveBeenCalled();
  });

  it('rethrows transient 5xx and 429 errors instead of caching degraded alias-less config', async () => {
    mocks.get.mockResolvedValue({
      'claude-api-key': [{ 'api-key': 'v0-claude' }],
    });
    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('Bad Gateway'), { status: 502 })
    );
    await expect(configApi.getConfig()).rejects.toMatchObject({ status: 502 });

    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('Too Many Requests'), { status: 429 })
    );
    await expect(configApi.getConfig()).rejects.toMatchObject({ status: 429 });
  });
  it('ignores late getConfig completions from an older connection epoch when syncing latestV8ConfigEtag', async () => {
    let resolveOldV8!: (value: unknown) => void;
    mocks.get.mockResolvedValueOnce({ debug: false });
    mocks.getRawV8.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveOldV8 = resolve;
      })
    );

    const oldRequest = configApi.getConfig();
    // Let the base config finish; only the parallel ETag probe belongs to the late response.
    await vi.waitFor(() => expect(mocks.get).toHaveBeenCalledWith('/config'));
    mocks.epoch = 1;
    providersApi.setLatestV8ConfigEtag('"new-target-etag"');

    resolveOldV8({
      data: {},
      headers: { etag: '"old-target-etag"' },
    });
    await oldRequest;

    expect(providersApi.getLatestV8ConfigEtag()).toBe('"new-target-etag"');
  });

  it('preserves normalized strong ETag from 404 not_found error responses and skips ETag sync when disabled', async () => {
    mocks.get.mockResolvedValueOnce({ debug: false });
    mocks.getRawV8.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': '8.1.29', ETag: 'W/"empty-root-etag-1"' },
      })
    );

    const config = await configApi.getConfig();
    expect(config.v8Supported).toBe(true);
    expect(config.v8Etag).toBe('"empty-root-etag-1"');
    expect(providersApi.getLatestV8ConfigEtag()).toBe('"empty-root-etag-1"');

    mocks.get.mockResolvedValueOnce({ debug: true });
    mocks.getRawV8.mockResolvedValueOnce({
      data: {},
      headers: { etag: '"unsynced-etag-2"' },
    });
    const unsynced = await configApi.getConfig({ syncLatestV8Etag: false });
    expect(unsynced.v8Etag).toBe('"unsynced-etag-2"');
    expect(providersApi.getLatestV8ConfigEtag()).toBe('"empty-root-etag-1"');
  });

  it('does not regress latestV8ConfigEtag when a concurrent write advances ETag while getConfig is in flight', async () => {
    let resolveSlowV8!: (value: unknown) => void;
    mocks.get.mockResolvedValueOnce({ debug: false });
    mocks.getRawV8.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSlowV8 = resolve;
      })
    );

    const inFlightGetConfig = configApi.getConfig();

    // Concurrent provider write updates latestV8ConfigEtag while getConfig is still waiting.
    providersApi.setLatestV8ConfigEtag('"newer-write-etag-2"');

    resolveSlowV8({
      data: {},
      headers: { etag: '"older-read-etag-1"' },
    });
    const result = await inFlightGetConfig;

    expect(result.v8Etag).toBe('"older-read-etag-1"');
    expect(providersApi.getLatestV8ConfigEtag()).toBe('"newer-write-etag-2"');
  });

  it('allows getConfig to sync a newer ETag when a concurrent passive getVertexConfigs read completes mid-flight', async () => {
    let resolveConfigV8!: (value: unknown) => void;
    mocks.get.mockResolvedValueOnce({ debug: false });
    mocks.getRawV8
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveConfigV8 = resolve;
        })
      )
      .mockResolvedValueOnce({
        data: [{ name: 'Vertex 1', keys: [{ 'api-key': 'vx-1' }] }],
        headers: { etag: '"older-vertex-read-etag-1"' },
      });

    const inFlightGetConfig = configApi.getConfig();
    await providersApi.getVertexConfigs();
    expect(providersApi.getLatestV8ConfigEtag()).toBe('"older-vertex-read-etag-1"');

    resolveConfigV8({
      data: {},
      headers: { etag: '"newer-config-etag-2"' },
    });
    await inFlightGetConfig;

    expect(providersApi.getLatestV8ConfigEtag()).toBe('"newer-config-etag-2"');
  });
});

describe('configApi scalar v8-first routes and v0 fallback', () => {
  beforeEach(() => {
    mocks.get.mockReset();
    mocks.put.mockReset();
    mocks.delete.mockReset();
    mocks.getV8.mockReset();
    mocks.putV8.mockReset();
    mocks.deleteV8.mockReset();
    mocks.getRawV8.mockReset();
  });

  it('writes raw JSON scalar values to v8 config leaf endpoints first', async () => {
    mocks.putV8.mockResolvedValue({ status: 'ok' });
    mocks.deleteV8.mockResolvedValue({ status: 'ok' });

    await configApi.updateDebug(false);
    await configApi.updateProxyUrl('http://127.0.0.1:7890');
    await configApi.clearProxyUrl();
    await configApi.updateRequestRetry(3);
    await configApi.updateRequestLog(true);
    await configApi.updateLoggingToFile(true);
    await configApi.updateLogsMaxTotalSizeMb(256);
    await configApi.updateErrorLogsMaxFiles(15);
    await configApi.updateWsAuth(false);
    await configApi.updateForceModelPrefix(true);
    await configApi.updateRoutingStrategy('fill-first');

    expect(mocks.putV8).toHaveBeenNthCalledWith(1, '/config/observability/logs/debug', false);
    expect(mocks.putV8).toHaveBeenNthCalledWith(
      2,
      '/config/requests/proxy-url',
      'http://127.0.0.1:7890'
    );
    expect(mocks.deleteV8).toHaveBeenCalledWith('/config/requests/proxy-url');
    expect(mocks.putV8).toHaveBeenNthCalledWith(3, '/config/routing/retry/request-retry', 3);
    expect(mocks.putV8).toHaveBeenNthCalledWith(4, '/config/observability/logs/request-log', true);
    expect(mocks.putV8).toHaveBeenNthCalledWith(
      5,
      '/config/observability/logs/logging-to-file',
      true
    );
    expect(mocks.putV8).toHaveBeenNthCalledWith(
      6,
      '/config/observability/logs/logs-max-total-size-mb',
      256
    );
    expect(mocks.putV8).toHaveBeenNthCalledWith(
      7,
      '/config/observability/logs/error-logs-max-files',
      15
    );
    expect(mocks.putV8).toHaveBeenNthCalledWith(
      8,
      '/config/oauth/providers/aistudio/ws-auth',
      false
    );
    expect(mocks.putV8).toHaveBeenNthCalledWith(9, '/config/routing/force-model-prefix', true);
    expect(mocks.putV8).toHaveBeenNthCalledWith(10, '/config/routing/strategy', 'fill-first');
    expect(mocks.put).not.toHaveBeenCalled();
    expect(mocks.delete).not.toHaveBeenCalled();
  });

  it('falls back to v0 {value} wrappers on 404/405 and keeps quota-exceeded on v0 only', async () => {
    const notFound = Object.assign(new Error('Not Found'), { status: 404 });
    const methodNotAllowed = Object.assign(new Error('Method Not Allowed'), { status: 405 });
    mocks.putV8.mockRejectedValueOnce(notFound).mockRejectedValueOnce(methodNotAllowed);
    mocks.deleteV8.mockRejectedValueOnce(notFound);
    mocks.put.mockResolvedValue({ status: 'ok' });
    mocks.delete.mockResolvedValue({ status: 'ok' });

    await configApi.updateDebug(true);
    await configApi.updateRoutingStrategy('round-robin');
    await configApi.clearProxyUrl();
    await configApi.updateSwitchProject(true);
    await configApi.updateSwitchPreviewModel(false);

    expect(mocks.put).toHaveBeenNthCalledWith(1, '/debug', { value: true });
    expect(mocks.put).toHaveBeenNthCalledWith(2, '/routing/strategy', { value: 'round-robin' });
    expect(mocks.delete).toHaveBeenCalledWith('/proxy-url');
    expect(mocks.put).toHaveBeenNthCalledWith(3, '/quota-exceeded/switch-project', { value: true });
    expect(mocks.put).toHaveBeenNthCalledWith(4, '/quota-exceeded/switch-preview-model', {
      value: false,
    });
    expect(mocks.putV8).toHaveBeenCalledTimes(2);
  });

  it('returns default values for omitted v8 scalar config leaves without falling back to v0', async () => {
    const omittedLeaf = () =>
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': 'v8.1.29' },
      });
    mocks.getV8
      .mockRejectedValueOnce(omittedLeaf())
      .mockRejectedValueOnce(omittedLeaf())
      .mockRejectedValueOnce(omittedLeaf())
      .mockRejectedValueOnce(omittedLeaf());
    mocks.deleteV8.mockRejectedValueOnce(omittedLeaf());

    await expect(configApi.getLogsMaxTotalSizeMb()).resolves.toBe(0);
    await expect(configApi.getErrorLogsMaxFiles()).resolves.toBe(10);
    await expect(configApi.getForceModelPrefix()).resolves.toBe(false);
    await expect(configApi.getRoutingStrategy()).resolves.toBe('round-robin');
    await expect(configApi.clearProxyUrl()).resolves.toEqual({ status: 'ok' });
    expect(mocks.get).not.toHaveBeenCalled();
    expect(mocks.delete).not.toHaveBeenCalled();
  });

  it('falls back to v0 on headerless 404 {"error":"not_found"} for scalar config leaves', async () => {
    const headerlessNotFound = () =>
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
      });
    mocks.getV8.mockRejectedValueOnce(headerlessNotFound());
    mocks.deleteV8.mockRejectedValueOnce(headerlessNotFound());
    mocks.get.mockResolvedValueOnce({ 'logs-max-total-size-mb': 64 });
    mocks.delete.mockResolvedValueOnce({ status: 'ok', source: 'v0' });

    await expect(configApi.getLogsMaxTotalSizeMb()).resolves.toBe(64);
    expect(mocks.get).toHaveBeenCalledWith('/logs-max-total-size-mb');

    await expect(configApi.clearProxyUrl()).resolves.toEqual({ status: 'ok', source: 'v0' });
    expect(mocks.delete).toHaveBeenCalledWith('/proxy-url');
  });

  it('falls back to v0 scalar getters on route-missing 404 and propagates 401/5xx errors', async () => {
    mocks.getV8
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }));
    mocks.get
      .mockResolvedValueOnce({ 'logs-max-total-size-mb': 128 })
      .mockResolvedValueOnce({ strategy: 'fill-first' });

    await expect(configApi.getLogsMaxTotalSizeMb()).resolves.toBe(128);
    await expect(configApi.getRoutingStrategy()).resolves.toBe('fill-first');

    mocks.putV8.mockRejectedValueOnce(Object.assign(new Error('Unauthorized'), { status: 401 }));
    await expect(configApi.updateDebug(true)).rejects.toMatchObject({ status: 401 });
    expect(mocks.put).not.toHaveBeenCalled();
  });
});
