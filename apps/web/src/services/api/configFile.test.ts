import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    getRaw: vi.fn(),
    put: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    getRaw: mocks.getRaw,
    put: mocks.put,
  },
}));

import { configFileApi } from './configFile';

beforeEach(() => {
  mocks.getRaw.mockReset();
  mocks.put.mockReset();
});

describe('configFileApi', () => {
  it('fetches v8 projected config.yaml without ?raw=true on v8 first and round-trips through PUT /config.yaml', async () => {
    const yaml = '# top comment\nconfig-version: 8\nmanagement:\n  port: 8317\n';
    mocks.getRaw.mockResolvedValueOnce({ data: yaml, headers: { etag: '"yaml-1"' } });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });

    const fetched = await configFileApi.fetchConfigYaml();
    expect(fetched).toBe(yaml);
    expect(mocks.getRaw).toHaveBeenCalledWith('/config.yaml', {
      cpampV8Namespace: true,
      responseType: 'text',
      headers: { Accept: 'application/yaml, text/yaml, text/plain' },
    });
    expect(mocks.getRaw.mock.calls[0]?.[1]).not.toHaveProperty('params');

    await configFileApi.saveConfigYaml(fetched);
    expect(mocks.put).toHaveBeenCalledWith('/config.yaml', yaml, {
      cpampV8Namespace: true,
      headers: {
        'Content-Type': 'application/yaml',
        Accept: 'application/json, text/plain, */*',
      },
    });
  });

  it('falls back to v0 /config.yaml on 404/405 and propagates 401/5xx errors', async () => {
    mocks.getRaw
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ data: 'debug: true\n' });

    await expect(configFileApi.fetchConfigYaml()).resolves.toBe('debug: true\n');
    expect(mocks.getRaw).toHaveBeenNthCalledWith(2, '/config.yaml', {
      responseType: 'text',
      headers: { Accept: 'application/yaml, text/yaml, text/plain' },
    });

    mocks.getRaw.mockRejectedValueOnce(Object.assign(new Error('Forbidden'), { status: 403 }));
    await expect(configFileApi.fetchConfigYaml()).rejects.toMatchObject({ status: 403 });
    expect(mocks.getRaw).toHaveBeenCalledTimes(3);
  });

  it('saves raw YAML via v8 PUT /config.yaml first and falls back to v0 on 405', async () => {
    mocks.put.mockResolvedValueOnce({ status: 'ok' });
    await configFileApi.saveConfigYaml('debug: false\n');
    expect(mocks.put).toHaveBeenCalledWith('/config.yaml', 'debug: false\n', {
      cpampV8Namespace: true,
      headers: {
        'Content-Type': 'application/yaml',
        Accept: 'application/json, text/plain, */*',
      },
    });

    mocks.put
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({ status: 'ok' });
    await configFileApi.saveConfigYaml('debug: true\n');
    expect(mocks.put).toHaveBeenNthCalledWith(3, '/config.yaml', 'debug: true\n', {
      headers: {
        'Content-Type': 'application/yaml',
        Accept: 'application/json, text/plain, */*',
      },
    });

    mocks.put.mockRejectedValueOnce(Object.assign(new Error('Bad Request'), { status: 400 }));
    await expect(configFileApi.saveConfigYaml('invalid: [')).rejects.toMatchObject({ status: 400 });
  });
});
