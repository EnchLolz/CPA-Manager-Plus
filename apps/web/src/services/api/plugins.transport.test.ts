import { afterEach, describe, expect, it, vi } from 'vitest';
import type * as AxiosNamespace from 'axios';
import type { AxiosAdapter } from 'axios';

const { adapter } = vi.hoisted(() => ({ adapter: vi.fn<AxiosAdapter>() }));

// Keep real Axios and ApiClient interceptors; replace only network delivery.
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

import { apiClient } from './client';
import { pluginsApi, pluginStoreApi } from './plugins';

afterEach(() => {
  vi.unstubAllGlobals();
  adapter.mockReset();
});

describe('Panel plugin store through the real ApiClient interceptor', () => {
  it('delivers valid plugin install to /v8/management first and falls back to /v0/management on 404', async () => {
    vi.stubGlobal('window', { dispatchEvent: vi.fn(), location: new URL('http://panel.local') });
    apiClient.setConfig({ apiBase: 'http://cpa.local:8317', managementKey: 'panel-cpa-key' });
    adapter
      .mockImplementationOnce(async (config) => {
        throw {
          isAxiosError: true,
          response: { status: 404, data: '404 page not found', headers: {} },
          config,
        };
      })
      .mockImplementationOnce(async (config) => ({
        data: { status: 'installed', id: 'demo.plugin-1' },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      }));

    await expect(
      pluginStoreApi.install('demo.plugin-1', { version: 'v1.2.3' })
    ).resolves.toMatchObject({
      status: 'installed',
      id: 'demo.plugin-1',
    });
    expect(adapter).toHaveBeenCalledTimes(2);
    expect(adapter.mock.calls[0]?.[0]).toMatchObject({
      baseURL: 'http://cpa.local:8317/v8/management',
      url: '/plugins/store/demo.plugin-1/install',
      method: 'post',
      headers: { Authorization: 'Bearer panel-cpa-key' },
    });
    expect(adapter.mock.calls[1]?.[0]).toMatchObject({
      baseURL: 'http://cpa.local:8317/v0/management',
      url: '/plugin-store/demo.plugin-1/install',
      method: 'post',
      headers: { Authorization: 'Bearer panel-cpa-key' },
    });
  });

  it.each([
    [409, { error: 'plugin_update_requires_restart', restart_required: true }],
    [409, { error: 'plugin_delete_requires_restart', restart_required: true }],
    [500, { error: 'config_save_failed', file_deleted: true }],
    [500, { error: 'plugin_manifest_failed' }],
    [502, { error: 'plugin_install_failed' }],
    [502, 'Bad gateway'],
    [504, 'Gateway timeout'],
  ] as const)('does not replay either mutation after HTTP %s (%j)', async (status, data) => {
    vi.stubGlobal('window', { dispatchEvent: vi.fn(), location: new URL('http://panel.local') });
    apiClient.setConfig({ apiBase: 'http://cpa.local:8317', managementKey: 'fixture' });
    adapter.mockImplementation(async (config) => {
      throw {
        isAxiosError: true,
        response: { status, data, headers: {} },
        config,
      };
    });
    await expect(pluginsApi.deletePlugin('demo')).rejects.toMatchObject({ status, data });
    await expect(pluginStoreApi.install('demo')).rejects.toMatchObject({ status, data });
    expect(adapter.mock.calls.map(([config]) => config.method)).toEqual(['delete', 'post']);
  });

  it('rejects path-separator plugin IDs before sending any v8 or v0 request', async () => {
    vi.stubGlobal('window', { dispatchEvent: vi.fn(), location: new URL('http://panel.local') });
    apiClient.setConfig({ apiBase: 'http://cpa.local:8317', managementKey: 'panel-cpa-key' });

    await expect(pluginStoreApi.install('demo/plugin', { version: 'v1.2.3' })).rejects.toThrow(
      'CPA Management target'
    );
    expect(adapter).not.toHaveBeenCalled();
  });
});
