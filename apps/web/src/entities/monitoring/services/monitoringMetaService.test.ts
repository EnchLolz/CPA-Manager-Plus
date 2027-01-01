import { AxiosError, type AxiosAdapter } from 'axios';
import { beforeEach, afterEach, it, expect, vi } from 'vitest';
import { apiClient } from '@/services/api/client';
import { loadMonitoringMetaPayload } from './monitoringMetaService';

const adapter = vi.hoisted(() => vi.fn<AxiosAdapter>());
vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof import('axios')>();
  return {
    ...actual,
    default: {
      ...actual.default,
      create: (config: Parameters<typeof actual.default.create>[0]) =>
        actual.default.create({ ...config, adapter }),
    },
  };
});
vi.mock('@/i18n', () => ({ default: { t: (key: string) => key } }));

const v8 = 'https://test.invalid/proxy/v8/management';
const channelPath = v8 + '/config/api-keys/openai-compatibility';
const legacyPath = 'https://test.invalid/proxy/v0/management/openai-compatibility';
const requests: string[] = [];
const serve = (data: unknown, status = 200, legacy?: unknown, version = 'v8.2.0') => {
  adapter.mockImplementation(async (config) => {
    const url = String(config.baseURL) + config.url;
    requests.push(config.method + ' ' + url);
    const credentials = url === v8 + '/credentials';
    const response = {
      config,
      statusText: '',
      headers: version ? { 'x-cpa-version': version } : {},
      status: credentials ? 200 : url === channelPath ? status : legacy ? 200 : 404,
      data: credentials ? { files: [{ name: 'a.json' }] } : url === channelPath ? data : legacy,
    };
    if (response.status >= 400)
      throw new AxiosError('HTTP error', undefined, config, undefined, response);
    return response;
  });
};

beforeEach(() => {
  requests.length = 0;
  vi.stubGlobal('window', new EventTarget());
  apiClient.setConfig({ apiBase: 'https://test.invalid/proxy', managementKey: 'synthetic' });
});
afterEach(() => vi.unstubAllGlobals());

it.each(['v8.1.29', 'v8.2.0'])(
  'reads %s channels without retired requests or key material',
  async (version) => {
    serve(
      [
        null,
        {
          'base-url': 'https://one.example',
          auth_index: 'group',
          disabled: true,
          models: [{ name: 'model' }],
          keys: [{ auth_index: 'a', 'api-key': 'secret' }, { authIndex: 'b' }],
          'api-key-entries': [{ 'auth-index': 'a' }],
          apiKeyEntries: [{ authIndex: 'c' }],
        },
        { name: 'empty', 'base-url': 'https://two.example' },
      ],
      200,
      undefined,
      version
    );
    const result = await loadMonitoringMetaPayload(null);
    expect(requests.sort()).toEqual(['get ' + channelPath, 'get ' + v8 + '/credentials']);
    expect(result).toMatchObject({
      authFilesLoaded: true,
      channelsLoaded: true,
      error: '',
      channels: [
        {
          name: 'openai-2',
          authIndices: ['group', 'a', 'b', 'c'],
          disabled: true,
          modelNames: ['model'],
        },
        { name: 'empty', authIndices: [] },
      ],
    });
    expect(JSON.stringify(result)).not.toContain('secret');
  }
);

it.each([
  [[], 200],
  [{ 'openai-compatibility': [] }, 200],
  [{ error: 'not_found' }, 404],
] as const)('treats %j as confirmed empty channels', async (data, status) => {
  serve(data, status);
  expect(await loadMonitoringMetaPayload(null)).toMatchObject({
    channelsLoaded: true,
    channels: [],
    error: '',
  });
  expect(requests).toHaveLength(2);
});

it.each([
  [{ error: 'bad' }, 200],
  ['<html>', 200],
  [{}, 200],
  [{}, 403],
  [{}, 503],
] as const)('isolates invalid channels %j (HTTP %i) from credentials', async (data, status) => {
  serve(data, status);
  expect(await loadMonitoringMetaPayload(null)).toMatchObject({
    authFilesLoaded: true,
    channelsLoaded: false,
    error: 'notification.channels_unavailable',
  });
  expect(requests).toHaveLength(2);
});

it('falls back once on unsupported routes and accepts legacy wrappers', async () => {
  serve(
    '',
    405,
    {
      'openai-compatibility': [
        { baseUrl: 'https://example.org', 'api-key-entries': [{ authIndex: 'legacy' }] },
      ],
    },
    ''
  );
  expect(await loadMonitoringMetaPayload(null)).toMatchObject({
    channelsLoaded: true,
    channels: [{ authIndices: ['legacy'] }],
  });
  expect(requests).toHaveLength(3);
  expect(requests[requests.length - 1]).toBe('get ' + legacyPath);
});
