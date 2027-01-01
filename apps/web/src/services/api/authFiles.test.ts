import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
    getRaw: vi.fn(),
    post: vi.fn(),
    postForm: vi.fn(),
    patch: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    getRaw: mocks.getRaw,
    post: mocks.post,
    postForm: mocks.postForm,
    patch: mocks.patch,
    put: mocks.put,
    delete: mocks.delete,
  },
  createScopedApiRequestConfig: (scope: { apiBase: string; managementKey: string }) => ({
    baseURL: `${scope.apiBase.replace(/\/+$/, '')}/v0/management`,
    headers: { Authorization: `Bearer ${scope.managementKey}` },
    cpampScopedRequest: true,
  }),
  createScopedV8ApiRequestConfig: (scope: { apiBase: string; managementKey: string }) => ({
    baseURL: `${scope.apiBase.replace(/\/+$/, '')}/v8/management`,
    headers: { Authorization: `Bearer ${scope.managementKey}` },
    cpampScopedRequest: true,
    cpampV8Namespace: true,
  }),
}));

import {
  applyAuthFileFieldsPatchToRecord,
  assertValidAuthFilesResponse,
  authFilesApi,
  isValidAuthFileRecord,
  isValidAuthFilesResponse,
} from './authFiles';
import { sha256RawTextHex } from '@/utils/apiKeyHash';

beforeEach(() => {
  mocks.get.mockReset();
  mocks.getRaw.mockReset();
  mocks.post.mockReset();
  mocks.postForm.mockReset();
  mocks.patch.mockReset();
  mocks.put.mockReset();
  mocks.delete.mockReset();
});

describe('authFilesApi OAuth excluded model normalization', () => {
  it.each([
    { 'oauth-excluded-models': null },
    { 'oauth-excluded-models': {} },
    { items: null },
    { items: {} },
    {},
    null,
    { 'oauth-excluded-models': [] },
    { 'oauth-excluded-models': 'bad' },
    { 'oauth-excluded-models': 123 },
    { items: [] },
  ])('returns an empty map for %j', async (payload) => {
    mocks.get.mockResolvedValue(payload);

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({});
    expect(mocks.get).toHaveBeenCalledWith('/config/oauth/excluded-models', {
      cpampV8Namespace: true,
    });
  });

  it.each([
    { 'oauth-excluded-models': { ' Codex ': [' model-a ', 'MODEL-A', 'model-b'] } },
    { items: { ' Codex ': [' model-a ', 'MODEL-A', 'model-b'] } },
    { ' Codex ': [' model-a ', 'MODEL-A', 'model-b'] },
    { codex: ' model-a, MODEL-A\nmodel-b ' },
  ])('preserves supported response formats and normalization for %j', async (payload) => {
    mocks.get.mockResolvedValue(payload);

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({
      codex: ['model-a', 'model-b'],
    });
  });

  it('does not fall through an explicit null wrapper to items or provider keys', async () => {
    mocks.get.mockResolvedValue({
      'oauth-excluded-models': null,
      items: { codex: ['model-a'] },
      codex: ['model-b'],
    });

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({});
  });

  it('does not fall through an explicit null items wrapper to provider keys', async () => {
    mocks.get.mockResolvedValue({ items: null, codex: ['model-a'] });

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({});
  });

  it.each([
    { 'oauth-excluded-models': [], items: { codex: ['model-a'] }, codex: ['model-b'] },
    { 'oauth-excluded-models': 'bad', items: { codex: ['model-a'] }, codex: ['model-b'] },
    { 'oauth-excluded-models': 123, items: { codex: ['model-a'] }, codex: ['model-b'] },
    { items: [], codex: ['model-a'] },
  ])('does not fall through invalid non-object wrappers %j', async (payload) => {
    mocks.get.mockResolvedValue(payload);

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({});
  });

  it('prefers the canonical wrapper over items', async () => {
    mocks.get.mockResolvedValue({
      'oauth-excluded-models': { codex: ['model-a'] },
      items: { codex: ['model-b'] },
    });

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({
      codex: ['model-a'],
    });
  });
});

describe('authFilesApi OAuth model alias normalization', () => {
  it('preserves display-name and force-mapping returned by CPA', async () => {
    mocks.get.mockResolvedValue({
      'oauth-model-alias': {
        codex: [
          {
            name: 'gpt-5-codex',
            alias: 'team-codex',
            fork: true,
            'display-name': 'Team Codex',
            'force-mapping': true,
          },
        ],
      },
    });

    await expect(authFilesApi.getOauthModelAlias()).resolves.toEqual({
      codex: [
        {
          name: 'gpt-5-codex',
          alias: 'team-codex',
          fork: true,
          displayName: 'Team Codex',
          forceMapping: true,
        },
      ],
    });
  });

  it('serializes optional alias fields using CPA field names', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });

    await authFilesApi.saveOauthModelAlias('codex', [
      {
        name: 'gpt-5-codex',
        alias: 'team-codex',
        displayName: 'Team Codex',
        forceMapping: true,
      },
    ]);

    expect(mocks.put).toHaveBeenCalledWith(
      '/config/oauth/model-alias/codex',
      [
        {
          name: 'gpt-5-codex',
          alias: 'team-codex',
          'display-name': 'Team Codex',
          'force-mapping': true,
        },
      ],
      { cpampV8Namespace: true }
    );
  });

  it('drops identity mappings and duplicate aliases before patch', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });

    await authFilesApi.saveOauthModelAlias('claude', [
      { name: 'claude-sonnet-4-5', alias: 'claude-sonnet-4-5' },
      { name: 'claude-sonnet-4-5-20250929', alias: 'cs4.5', fork: true },
      { name: 'claude-opus-4-1-20250805', alias: 'CS4.5' },
      { name: 'claude-opus-4-1-20250805', alias: 'opus' },
    ]);

    expect(mocks.put).toHaveBeenCalledWith(
      '/config/oauth/model-alias/claude',
      [
        { name: 'claude-sonnet-4-5-20250929', alias: 'cs4.5', fork: true },
        { name: 'claude-opus-4-1-20250805', alias: 'opus' },
      ],
      { cpampV8Namespace: true }
    );
  });

  it('prefers v8 DELETE /config/oauth/model-alias/<channel> and falls back to v0 PATCH/DELETE on 404/405', async () => {
    const methodNotAllowed = Object.assign(new Error('method not allowed'), { status: 405 });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };
    const v8ScopedConfig = {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    };
    const v0ScopedConfig = {
      baseURL: 'http://old-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
    };
    mocks.delete.mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }));
    mocks.patch.mockRejectedValueOnce(methodNotAllowed);
    mocks.delete.mockResolvedValueOnce({ status: 'ok' });

    await authFilesApi.deleteOauthModelAlias('codex', requestScope);

    expect(mocks.delete).toHaveBeenNthCalledWith(1, '/config/oauth/model-alias/codex', v8ScopedConfig);
    expect(mocks.patch).toHaveBeenCalledWith(
      '/oauth-model-alias',
      { channel: 'codex', aliases: [] },
      v0ScopedConfig
    );
    expect(mocks.delete).toHaveBeenNthCalledWith(
      2,
      '/oauth-model-alias?channel=codex',
      v0ScopedConfig
    );
  });

  it('normalizes excluded models and delegates empty lists to v8 DELETE / v0 PATCH', async () => {
    mocks.put.mockResolvedValue({ status: 'ok' });
    await authFilesApi.saveOauthExcludedModels('  Codex ', [' model-a ', 'MODEL-A', '', 'model-b']);
    expect(mocks.put).toHaveBeenCalledWith(
      '/config/oauth/excluded-models/codex',
      ['model-a', 'model-b'],
      { cpampV8Namespace: true }
    );

    mocks.delete.mockResolvedValueOnce({ status: 'ok' });
    await authFilesApi.saveOauthExcludedModels('codex', ['  ', '']);
    expect(mocks.delete).toHaveBeenLastCalledWith('/config/oauth/excluded-models/codex', {
      cpampV8Namespace: true,
    });

    mocks.delete.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': '8.1.29' },
      })
    );
    await expect(authFilesApi.saveOauthExcludedModels('codex', [])).resolves.toEqual({
      status: 'ok',
    });
    expect(mocks.patch).not.toHaveBeenCalled();

    mocks.delete.mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }));
    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await authFilesApi.saveOauthExcludedModels('codex', []);
    expect(mocks.patch).toHaveBeenCalledWith('/oauth-excluded-models', {
      provider: 'codex',
      models: [],
    });
  });

  it('delegates empty or identity-only OAuth model aliases to v8 DELETE / v0 PATCH', async () => {
    mocks.delete.mockResolvedValueOnce({ status: 'ok' });
    await authFilesApi.saveOauthModelAlias('codex', []);
    expect(mocks.delete).toHaveBeenLastCalledWith('/config/oauth/model-alias/codex', {
      cpampV8Namespace: true,
    });
    expect(mocks.put).not.toHaveBeenCalled();

    mocks.delete.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': '8.1.29' },
      })
    );
    await expect(
      authFilesApi.saveOauthModelAlias('codex', [{ name: 'gpt-5', alias: 'gpt-5' }])
    ).resolves.toBeUndefined();
    expect(mocks.patch).not.toHaveBeenCalled();

    mocks.delete.mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }));
    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await authFilesApi.saveOauthModelAlias('codex', []);
    expect(mocks.patch).toHaveBeenCalledWith('/oauth-model-alias', {
      channel: 'codex',
      aliases: [],
    });
  });
});

describe('authFilesApi model endpoints', () => {
  it('normalizes malformed model payloads before exposing them to the UI', async () => {
    mocks.get.mockResolvedValue({
      models: [
        { id: '  model-a  ', display_name: ' Model A ', type: 7 },
        { id: 'MODEL-A', owned_by: ' team ' },
        { id: '', display_name: 'ignored' },
        { display_name: 'missing id' },
        null,
      ],
    });

    await expect(authFilesApi.getModelsForAuthFile('runtime-1')).resolves.toEqual([
      { id: 'model-a', display_name: 'Model A' },
    ]);
  });

  it("maps the gemini-cli definition alias to CPA's gemini channel", async () => {
    mocks.get.mockResolvedValue({ models: [{ id: 'gemini-2.5-pro' }] });

    await expect(authFilesApi.getModelDefinitions('gemini-cli')).resolves.toEqual([
      { id: 'gemini-2.5-pro' },
    ]);
    expect(mocks.get).toHaveBeenCalledWith('/routing/model-definitions/gemini', {
      cpampV8Namespace: true,
    });
  });

  it('pins model definition requests to the captured CPA connection', async () => {
    mocks.get.mockResolvedValue({ models: [{ id: 'gpt-5-codex' }] });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await expect(authFilesApi.getModelDefinitions('codex', requestScope)).resolves.toEqual([
      { id: 'gpt-5-codex' },
    ]);
    expect(mocks.get).toHaveBeenCalledWith('/routing/model-definitions/codex', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    });
  });

  it('pins credential model requests to the captured CPA connection', async () => {
    mocks.get.mockResolvedValue({ models: [{ id: 'gpt-5-codex' }] });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await authFilesApi.getModelsForAuthFile('runtime-1', requestScope);

    expect(mocks.get).toHaveBeenCalledWith('/credentials/models?name=runtime-1', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    });
  });
});

describe('authFilesApi list normalization', () => {
  it('pins list requests to the captured CPA v8 connection', async () => {
    mocks.get.mockResolvedValue({ files: [] });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await authFilesApi.list(requestScope);

    expect(mocks.get).toHaveBeenCalledWith('/credentials', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    });
  });

  it('falls back to /auth-files on pre-v8 404/405 responses and propagates other errors', async () => {
    const requestScope = {
      apiBase: 'http://legacy-cpa.local:8317',
      managementKey: 'legacy-key',
    };
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ files: [{ name: 'codex-legacy.json', type: 'codex' }] });

    const fallback = await authFilesApi.list(requestScope);
    expect(fallback.files.map((item) => item.name)).toEqual(['codex-legacy.json']);
    expect(mocks.get).toHaveBeenNthCalledWith(1, '/credentials', {
      baseURL: 'http://legacy-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer legacy-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/auth-files', {
      baseURL: 'http://legacy-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer legacy-key' },
      cpampScopedRequest: true,
    });

    mocks.get.mockReset();
    mocks.get.mockRejectedValueOnce(Object.assign(new Error('Unauthorized'), { status: 401 }));
    await expect(authFilesApi.list()).rejects.toThrow('Unauthorized');
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });

  it.each([404, 405])('never retries CPA 8.2 credential reads on v0 after HTTP %i', async (status) => {
    const error = Object.assign(new Error('unavailable'), {
      status,
      headers: { 'x-cpa-version': '8.2.0' },
    });
    mocks.get.mockRejectedValueOnce(error);
    mocks.getRaw.mockRejectedValueOnce(error);
    await expect(authFilesApi.list()).rejects.toBe(error);
    await expect(authFilesApi.downloadBlob('account.json')).rejects.toBe(error);
    expect(mocks.get).toHaveBeenCalledTimes(1);
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);
  });

  it('stays strictly on v8 /credentials without fallback when v8Only is set', async () => {
    const requestScope = {
      apiBase: 'http://v8only-cpa.local:8317',
      managementKey: 'v8-key',
    };
    for (const status of [404, 405]) {
      mocks.get.mockReset();
      const routeMissing = Object.assign(new Error('Not Found'), { status });
      mocks.get.mockRejectedValueOnce(routeMissing);
      await expect(authFilesApi.list(requestScope, { v8Only: true })).rejects.toBe(routeMissing);
      expect(mocks.get).toHaveBeenCalledTimes(1);
      expect(mocks.get).toHaveBeenCalledWith('/credentials', {
        baseURL: 'http://v8only-cpa.local:8317/v8/management',
        headers: { Authorization: 'Bearer v8-key' },
        cpampScopedRequest: true,
        cpampV8Namespace: true,
      });
    }
  });

  it('scopes credential lookups over v8 /credentials and filters full responses from older CPA builds', async () => {
    mocks.get.mockResolvedValue({
      files: [
        {
          name: 'shared.json',
          id: 'runtime-1',
          auth_index: 'auth-1',
          type: 'codex',
        },
        {
          name: 'shared.json',
          id: 'runtime-2',
          auth_index: 'auth-2',
          type: 'codex',
          siwc_bound: true,
        },
        {
          name: 'unrelated.json',
          id: 'runtime-3',
          auth_index: 'auth-2',
          type: 'codex',
        },
      ],
    });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    const result = await authFilesApi.lookup(
      { name: 'shared.json', authIndex: 'auth-2' },
      requestScope
    );

    expect(mocks.get).toHaveBeenCalledWith('/credentials', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
      params: { name: 'shared.json', auth_index: 'auth-2' },
    });
    expect(result).toEqual([
      expect.objectContaining({
        name: 'shared.json',
        id: 'runtime-2',
        auth_index: 'auth-2',
        siwc_bound: true,
      }),
    ]);
  });

  it('falls back to /auth-files for scoped lookups on pre-v8 404/405 responses and propagates other errors', async () => {
    const requestScope = {
      apiBase: 'http://legacy-cpa.local:8317',
      managementKey: 'legacy-key',
    };
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({
        files: [
          {
            name: 'shared.json',
            id: 'runtime-1',
            auth_index: 'auth-1',
            type: 'codex',
          },
          {
            name: 'unrelated.json',
            id: 'runtime-2',
            auth_index: 'auth-2',
            type: 'codex',
          },
        ],
      });

    const fallback = await authFilesApi.lookup(
      { name: 'shared.json', authIndex: 'auth-1' },
      requestScope
    );

    expect(mocks.get).toHaveBeenNthCalledWith(1, '/credentials', {
      baseURL: 'http://legacy-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer legacy-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
      params: { name: 'shared.json', auth_index: 'auth-1' },
    });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/auth-files', {
      baseURL: 'http://legacy-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer legacy-key' },
      cpampScopedRequest: true,
      params: { name: 'shared.json', auth_index: 'auth-1' },
    });
    expect(fallback).toEqual([
      expect.objectContaining({
        name: 'shared.json',
        id: 'runtime-1',
        auth_index: 'auth-1',
      }),
    ]);

    mocks.get.mockReset();
    mocks.get.mockRejectedValueOnce(Object.assign(new Error('Unauthorized'), { status: 401 }));
    await expect(authFilesApi.lookup({ name: 'shared.json' })).rejects.toThrow('Unauthorized');
    expect(mocks.get).toHaveBeenCalledTimes(1);
  });

  it('returns an empty array for blank lookup names and valid empty payloads', async () => {
    await expect(authFilesApi.lookup({ name: '   ' })).resolves.toEqual([]);
    expect(mocks.get).not.toHaveBeenCalled();

    mocks.get.mockResolvedValueOnce({ files: [] });
    await expect(authFilesApi.lookup({ name: 'shared.json' })).resolves.toEqual([]);
  });

  it.each([
    null,
    undefined,
    '',
    'bad',
    123,
    true,
    [],
    {},
    { files: null },
    { files: undefined },
    { files: 'bad' },
    { files: {} },
    { files: 123 },
    { files: [null] },
    { files: [[]] },
    { files: [{ name: 'shared.json' }, 'bad'] },
    { files: [{}] },
    { files: [{ name: '' }] },
    { files: [{ name: '   ' }] },
    { files: [{ name: 123 }] },
    { files: [{ name: null }] },
    { files: [{ name: 'shared.json', type: 'codex' }, {}] },
    { files: [{ name: 'shared.json', type: 'codex' }, { name: '' }] },
    { files: [{ name: 'shared.json', type: 'codex' }, { name: '   ' }] },
    { files: [{ name: 'shared.json', type: 'codex' }, { name: 123 }] },
    { files: [{ name: 'shared.json', type: 'codex' }, { name: null }] },
  ])(
    'rejects invalid list, listStrict, and lookup response %j without treating it as empty',
    async (payload) => {
      expect(isValidAuthFilesResponse(payload)).toBe(false);
      expect(() => assertValidAuthFilesResponse(payload)).toThrow(
        'Invalid auth-files list response'
      );

      mocks.get.mockResolvedValueOnce(payload);
      await expect(authFilesApi.list()).rejects.toThrow('Invalid auth-files list response');

      mocks.get.mockResolvedValueOnce(payload);
      await expect(authFilesApi.lookup({ name: 'shared.json' })).rejects.toThrow(
        'Invalid auth-files lookup response'
      );

      mocks.get.mockResolvedValueOnce(payload);
      await expect(authFilesApi.listStrict()).rejects.toThrow('Invalid auth-files list response');
    }
  );

  it('enforces the minimal valid credential record contract while preserving legacy compatibility', () => {
    expect(isValidAuthFileRecord({ name: 'legacy.json' })).toBe(true);
    expect(isValidAuthFileRecord({ name: '  spaced.json  ' })).toBe(true);
    expect(isValidAuthFileRecord({ name: 'codex.json', type: 'codex' })).toBe(true);

    for (const invalid of [
      null,
      undefined,
      '',
      'legacy.json',
      123,
      [],
      {},
      { name: '' },
      { name: '   ' },
      { name: 123 },
      { name: null },
    ]) {
      expect(isValidAuthFileRecord(invalid)).toBe(false);
    }

    expect(isValidAuthFilesResponse({ files: [] })).toBe(true);
    expect(assertValidAuthFilesResponse({ files: [] })).toEqual({ files: [] });
    expect(isValidAuthFilesResponse({ files: [{ name: 'legacy.json' }] })).toBe(true);
    expect(assertValidAuthFilesResponse({ files: [{ name: 'legacy.json' }] })).toEqual({
      files: [{ name: 'legacy.json' }],
    });
  });

  it('validates listStrict responses across v8 /credentials and v0 /auth-files fallback', async () => {
    expect(isValidAuthFilesResponse({ files: [] })).toBe(true);
    expect(isValidAuthFilesResponse({ files: [{ name: 'shared.json' }] })).toBe(true);

    mocks.get.mockResolvedValueOnce({ files: [] });
    await expect(authFilesApi.list()).resolves.toEqual({ files: [], total: 0 });

    mocks.get.mockResolvedValueOnce({ files: [] });
    await expect(authFilesApi.listStrict()).resolves.toEqual({ files: [], total: 0 });
    const requestScope = {
      apiBase: 'http://legacy-cpa.local:8317',
      managementKey: 'legacy-key',
    };
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ files: [{ name: 'legacy.json', type: 'codex' }] });
    const fallback = await authFilesApi.listStrict(requestScope);
    expect(fallback.files.map((item) => item.name)).toEqual(['legacy.json']);

    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({});
    await expect(authFilesApi.listStrict(requestScope)).rejects.toThrow(
      'Invalid auth-files list response'
    );

    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce(null);
    await expect(authFilesApi.lookup({ name: 'legacy.json' }, requestScope)).rejects.toThrow(
      'Invalid auth-files lookup response'
    );

    mocks.get.mockRejectedValueOnce(Object.assign(new Error('Unauthorized'), { status: 401 }));
    await expect(authFilesApi.listStrict()).rejects.toThrow('Unauthorized');
  });

  it('preserves same-name auth file rows when authIndex differs', async () => {
    mocks.get.mockResolvedValue({
      files: [
        {
          name: 'sub2api-codex-accounts.codex.json',
          type: 'codex',
          authIndex: 1,
          account: 'second@example.com',
        },
        {
          name: 'sub2api-codex-accounts.codex.json',
          type: 'codex',
          authIndex: 0,
          account: 'first@example.com',
        },
      ],
    });

    const result = await authFilesApi.list();

    expect(mocks.get).toHaveBeenCalledWith('/credentials', { cpampV8Namespace: true });
    expect(result.files).toEqual([
      expect.objectContaining({
        name: 'sub2api-codex-accounts.codex.json',
        authIndex: 0,
        account: 'first@example.com',
      }),
      expect.objectContaining({
        name: 'sub2api-codex-accounts.codex.json',
        authIndex: 1,
        account: 'second@example.com',
      }),
    ]);
    expect(result.total).toBe(2);
  });

  it('preserves same-name auth file rows when authIndex matches but runtime IDs differ', async () => {
    mocks.get.mockResolvedValue({
      files: [
        {
          name: 'shared.json',
          id: 'runtime-a',
          type: 'codex',
          authIndex: 'auth-1',
          account: 'alice@example.com',
        },
        {
          name: 'shared.json',
          id: 'runtime-b',
          type: 'codex',
          authIndex: 'auth-1',
          account: 'bob@example.com',
        },
      ],
    });

    const result = await authFilesApi.list();

    expect(result.files).toEqual([
      expect.objectContaining({
        name: 'shared.json',
        id: 'runtime-a',
        authIndex: 'auth-1',
        account: 'alice@example.com',
      }),
      expect.objectContaining({
        name: 'shared.json',
        id: 'runtime-b',
        authIndex: 'auth-1',
        account: 'bob@example.com',
      }),
    ]);
    expect(result.total).toBe(2);
  });

  it('merges same-name auth file representations when authIndex and runtime ID match', async () => {
    mocks.get.mockResolvedValue({
      files: [
        {
          name: 'shared.json',
          id: 'runtime-a',
          type: 'codex',
          authIndex: 'auth-1',
          source: 'runtime',
          status: 'ok',
        },
        {
          name: 'shared.json',
          id: 'runtime-a',
          type: 'codex',
          authIndex: 'auth-1',
          source: 'file',
          path: '/auth/shared.json',
          size: 123,
        },
      ],
    });

    const result = await authFilesApi.list();

    expect(result.files).toHaveLength(1);
    expect(result.files[0]).toEqual(
      expect.objectContaining({
        name: 'shared.json',
        id: 'runtime-a',
        authIndex: 'auth-1',
        source: 'file',
        path: '/auth/shared.json',
        size: 123,
        status: 'ok',
      })
    );
    expect(result.total).toBe(1);
  });

  it('still merges duplicate same-name rows when authIndex is absent', async () => {
    mocks.get.mockResolvedValue({
      files: [
        {
          name: 'single-codex.json',
          type: 'codex',
          source: 'runtime',
          status: 'ok',
        },
        {
          name: 'single-codex.json',
          type: 'codex',
          source: 'file',
          path: '/auth/single-codex.json',
          size: 123,
        },
      ],
    });

    const result = await authFilesApi.list();

    expect(result.files).toHaveLength(1);
    expect(result.files[0]).toEqual(
      expect.objectContaining({
        name: 'single-codex.json',
        source: 'file',
        path: '/auth/single-codex.json',
        size: 123,
        status: 'ok',
      })
    );
    expect(result.total).toBe(1);
  });
});

describe('authFilesApi delete contracts', () => {
  it('preserves scoped authorization alongside delete identity headers', async () => {
    mocks.delete.mockResolvedValue({ status: 'ok' });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await authFilesApi.deleteFileByName(
      'runtime-auth-1',
      'shared.json',
      undefined,
      [],
      requestScope
    );

    expect(mocks.delete).toHaveBeenCalledWith('/credentials?name=runtime-auth-1', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: {
        Authorization: 'Bearer old-cpa-key',
        'X-CPAMP-Auth-File-Physical-Name': 'shared.json',
      },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
    });
  });

  it('sends a stable runtime selector while normalizing the deleted physical file name', async () => {
    mocks.delete.mockResolvedValue({ status: 'ok' });

    await expect(authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json')).resolves.toEqual({
      status: 'ok',
      deleted: 1,
      files: ['shared.json'],
      failed: [],
    });

    expect(mocks.delete).toHaveBeenCalledWith('/credentials?name=runtime-auth-1', {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Physical-Name': 'shared.json',
      },
    });
  });

  it('maps selector-based failures back to the physical file name', async () => {
    mocks.delete.mockResolvedValue({
      status: 'error',
      deleted: 0,
      failed: [{ name: 'runtime-auth-1', error: 'not found' }],
    });

    await expect(authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json')).resolves.toEqual({
      status: 'error',
      deleted: 0,
      files: [],
      failed: [{ name: 'shared.json', error: 'not found' }],
    });
  });

  it('sends verified delete identities as encoded CPAMP metadata', async () => {
    mocks.delete.mockResolvedValue({ status: 'ok' });
    const identities = [
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-1',
        authIndex: 'auth-1',
        provider: 'codex',
        accountId: 'account-1',
        accountSnapshot: 'user@example.com',
      },
    ];

    await authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json', undefined, identities);

    expect(mocks.delete).toHaveBeenCalledWith('/credentials?name=runtime-auth-1', {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Physical-Name': 'shared.json',
        'X-CPAMP-Auth-File-Delete-Identities': encodeURIComponent(JSON.stringify(identities)),
      },
    });
  });

  it('retries the physical source only for CPA plugin-virtual conflicts', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.delete.mockRejectedValueOnce(conflict).mockResolvedValueOnce({ status: 'ok' });
    const verifyFallback = vi.fn().mockResolvedValue(undefined);
    const identities = [
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-1',
        authIndex: 'auth-1',
        provider: 'gemini-cli',
        accountSnapshot: 'user@example.com',
      },
    ];

    await expect(
      authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json', verifyFallback, identities)
    ).resolves.toEqual({ status: 'ok', deleted: 1, files: ['shared.json'], failed: [] });

    expect(verifyFallback).toHaveBeenCalledTimes(1);
    expect(mocks.delete).toHaveBeenCalledTimes(2);
    expect(mocks.delete).toHaveBeenNthCalledWith(1, '/credentials?name=runtime-auth-1', {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Physical-Name': 'shared.json',
        'X-CPAMP-Auth-File-Delete-Identities': encodeURIComponent(JSON.stringify(identities)),
      },
    });
    expect(mocks.delete).toHaveBeenNthCalledWith(2, '/credentials?name=shared.json', {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Physical-Name': 'shared.json',
        'X-CPAMP-Auth-File-Delete-Identities': encodeURIComponent(JSON.stringify(identities)),
      },
    });
  });

  it('does not widen an exact plugin conflict without post-conflict verification', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.delete.mockRejectedValueOnce(conflict);

    await expect(authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json')).rejects.toBe(
      conflict
    );

    expect(mocks.delete).toHaveBeenCalledTimes(1);
  });

  it('does not widen deletion for unrelated conflicts', async () => {
    const conflict = Object.assign(new Error('credential is busy'), { status: 409 });
    mocks.delete.mockRejectedValueOnce(conflict);

    await expect(authFilesApi.deleteFileByName('runtime-auth-1', 'shared.json')).rejects.toBe(
      conflict
    );

    expect(mocks.delete).toHaveBeenCalledTimes(1);
  });
});

describe('authFilesApi save auth file upload contracts', () => {
  const getUploadedFile = () => {
    const formData = mocks.postForm.mock.calls[0]?.[1];
    expect(formData).toBeInstanceOf(FormData);
    const file = (formData as FormData).get('file');
    expect(file).toBeInstanceOf(File);
    return file as File;
  };

  it('saveText resolves when upload reports one uploaded file', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['direct-auth.json'],
      failed: [],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveText('direct-auth.json', '{"type":"codex","access_token":"token"}')
    ).resolves.toBeUndefined();
    expect(mocks.postForm).toHaveBeenCalledWith('/credentials', expect.any(FormData), {
      cpampV8Namespace: true,
    });
    const file = getUploadedFile();
    expect(file.name).toBe('direct-auth.json');
    await expect(file.text()).resolves.toBe('{"type":"codex","access_token":"token"}');
  });

  it('saveJsonObject resolves when upload succeeds', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['converted-auth.json'],
      failed: [],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('converted-auth.json', {
        type: 'codex',
        access_token: 'token',
      })
    ).resolves.toBeUndefined();
    expect(mocks.postForm).toHaveBeenCalledWith('/credentials', expect.any(FormData), {
      cpampV8Namespace: true,
    });
    const file = getUploadedFile();
    expect(file.name).toBe('converted-auth.json');
    await expect(file.text()).resolves.toBe('{"type":"codex","access_token":"token"}');
  });

  it('saveJsonObject serializes auth file arrays without wrapping them', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['converted-auth-array.json'],
      failed: [],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('converted-auth-array.json', [
        {
          type: 'codex',
          access_token: 'first-token',
        },
        {
          type: 'codex',
          access_token: 'second-token',
        },
      ])
    ).resolves.toBeUndefined();
    expect(mocks.postForm).toHaveBeenCalledWith('/credentials', expect.any(FormData), {
      cpampV8Namespace: true,
    });
    const file = getUploadedFile();
    expect(file.name).toBe('converted-auth-array.json');
    await expect(file.text()).resolves.toBe(
      '[{"type":"codex","access_token":"first-token"},{"type":"codex","access_token":"second-token"}]'
    );
  });

  it('uploadFiles sends multi-file selections as separate requests', async () => {
    // Arrange
    mocks.postForm
      .mockResolvedValueOnce({
        status: 'ok',
        uploaded: 1,
        files: ['first-auth.json'],
        failed: [],
      })
      .mockResolvedValueOnce({
        status: 'ok',
        uploaded: 1,
        files: ['second-auth.json'],
        failed: [],
      });

    const firstFile = new File(['{"type":"codex"}'], 'first-auth.json', {
      type: 'application/json',
    });
    const secondFile = new File(['{"type":"claude"}'], 'second-auth.json', {
      type: 'application/json',
    });

    // Act
    const result = await authFilesApi.uploadFiles([firstFile, secondFile]);

    // Assert
    expect(result).toEqual({
      status: 'ok',
      uploaded: 2,
      files: ['first-auth.json', 'second-auth.json'],
      failed: [],
    });
    expect(mocks.postForm).toHaveBeenCalledTimes(2);

    const firstFormData = mocks.postForm.mock.calls[0]?.[1] as FormData;
    const secondFormData = mocks.postForm.mock.calls[1]?.[1] as FormData;
    expect(Array.from(firstFormData.getAll('file'))).toHaveLength(1);
    expect(Array.from(secondFormData.getAll('file'))).toHaveLength(1);
    expect((firstFormData.get('file') as File).name).toBe('first-auth.json');
    expect((secondFormData.get('file') as File).name).toBe('second-auth.json');
  });

  it('uploadFiles aggregates per-file upload failures after successful uploads', async () => {
    // Arrange
    mocks.postForm
      .mockResolvedValueOnce({
        status: 'ok',
        uploaded: 1,
        files: ['first-auth.json'],
        failed: [],
      })
      .mockRejectedValueOnce(new Error('request body too large'));

    const firstFile = new File(['{"type":"codex"}'], 'first-auth.json', {
      type: 'application/json',
    });
    const secondFile = new File(['{"type":"claude"}'], 'second-auth.json', {
      type: 'application/json',
    });

    // Act
    const result = await authFilesApi.uploadFiles([firstFile, secondFile]);

    // Assert
    expect(result).toEqual({
      status: 'partial',
      uploaded: 1,
      files: ['first-auth.json'],
      failed: [{ name: 'second-auth.json', error: 'request body too large' }],
    });
    expect(mocks.postForm).toHaveBeenCalledTimes(2);
  });

  it('saveJsonObject throws Upload failed when backend reports zero uploaded files without explicit failures', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 0,
      files: [],
      failed: [],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('failed-converted-auth.json', {
        type: 'codex',
        access_token: 'token',
      })
    ).rejects.toThrow('Upload failed');
  });

  it('saveText throws Upload failed when backend reports zero uploaded files without explicit failures', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 0,
      files: [],
      failed: [],
    });

    // Act / Assert
    await expect(authFilesApi.saveText('failed-auth.json', '{"type":"codex"}')).rejects.toThrow(
      'Upload failed'
    );
  });

  it('saveJsonObject surfaces backend failure error text', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'partial',
      uploaded: 0,
      files: [],
      failed: [{ name: 'converted-auth.json', error: 'Storage quota exceeded' }],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('converted-auth.json', {
        type: 'codex',
        access_token: 'token',
      })
    ).rejects.toThrow('Storage quota exceeded');
  });

  it('saveJsonObject throws when backend reports partial failure despite uploaded files', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'partial',
      uploaded: 1,
      files: ['converted-auth.json'],
      failed: [{ name: 'secondary-auth.json', error: 'Invalid auth payload' }],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('converted-auth.json', {
        type: 'codex',
        access_token: 'token',
      })
    ).rejects.toThrow('Invalid auth payload');
  });

  it('saveJsonObject throws when backend reports explicit error status without upload counters', async () => {
    // Arrange
    mocks.postForm.mockResolvedValue({
      status: 'error',
      files: [],
      failed: [],
    });

    // Act / Assert
    await expect(
      authFilesApi.saveJsonObject('failed-status-auth.json', {
        type: 'codex',
        access_token: 'token',
      })
    ).rejects.toThrow('Upload failed');
  });
});

describe('authFilesApi requestCredentialRefresh', () => {
  it('backdates refresh fields for the exact runtime auth selector', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });
    const target = {
      name: 'codex-account.json',
      runtimeId: 'codex-runtime-auth-id',
      authIndex: 'auth-1',
      provider: 'codex',
      accountId: 'account-1',
    };

    await authFilesApi.requestCredentialRefresh(target);

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/fields',
      {
        name: 'codex-runtime-auth-id',
        expired: '2000-01-01T00:00:00Z',
        last_refresh: '2000-01-01T00:00:00Z',
      },
      {
        cpampV8Namespace: true,
        headers: {
          'X-CPAMP-Auth-File-Mutation-Identity': encodeURIComponent(JSON.stringify([target])),
        },
      }
    );
  });

  it('sends the same verified identity contract for ordinary field patches', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });
    const target = {
      name: 'codex-account.json',
      runtimeId: 'codex-runtime-auth-id',
      authIndex: 'auth-1',
      provider: 'codex',
      accountSnapshot: 'user@example.com',
    };

    await authFilesApi.patchFields(target, { priority: 10, weight: 0 });

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/fields',
      { name: 'codex-runtime-auth-id', priority: 10, weight: 0 },
      {
        cpampV8Namespace: true,
        headers: {
          'X-CPAMP-Auth-File-Mutation-Identity': encodeURIComponent(JSON.stringify([target])),
        },
      }
    );
  });

  it('serializes null when an auth-file weight is cleared', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });

    await authFilesApi.patchFields(
      { name: 'codex-account.json', runtimeId: 'codex-runtime-auth-id' },
      { weight: null }
    );

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/fields',
      { name: 'codex-runtime-auth-id', weight: null },
      {
        cpampV8Namespace: true,
        headers: {
          'X-CPAMP-Auth-File-Mutation-Identity': encodeURIComponent(
            JSON.stringify([{ name: 'codex-account.json', runtimeId: 'codex-runtime-auth-id' }])
          ),
        },
      }
    );
  });

  it('preserves scoped authorization alongside field mutation identity headers', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok' });
    const target = {
      name: 'codex-account.json',
      runtimeId: 'codex-runtime-auth-id',
      authIndex: 'auth-1',
      provider: 'codex',
    };
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await authFilesApi.patchFields(target, { priority: 10 }, requestScope);

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/fields',
      { name: 'codex-runtime-auth-id', priority: 10 },
      {
        baseURL: 'http://old-cpa.local:8317/v8/management',
        headers: {
          Authorization: 'Bearer old-cpa-key',
          'X-CPAMP-Auth-File-Mutation-Identity': encodeURIComponent(JSON.stringify([target])),
        },
        cpampScopedRequest: true,
        cpampV8Namespace: true,
      }
    );
  });
});

describe('authFilesApi status targeting', () => {
  it('pins status mutations to the captured CPA connection', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok', disabled: true });
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };

    await authFilesApi.setStatus(
      { name: 'shared.json', runtimeId: 'runtime-auth-0', authIndex: 0 },
      true,
      requestScope
    );

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'runtime-auth-0',
        auth_index: '0',
        disabled: true,
      },
      {
        baseURL: 'http://old-cpa.local:8317/v8/management',
        headers: { Authorization: 'Bearer old-cpa-key' },
        cpampScopedRequest: true,
        cpampV8Namespace: true,
      }
    );
  });

  it('sends auth_index for an exact status target, including numeric zero', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok', disabled: true });

    await authFilesApi.setStatus(
      { name: 'shared.json', runtimeId: 'runtime-auth-0', authIndex: 0 },
      true
    );

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'runtime-auth-0',
        auth_index: '0',
        disabled: true,
      },
      { cpampV8Namespace: true }
    );
  });

  it('sends CPAMP identity preconditions for manager-side status revalidation', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok', disabled: true });

    await authFilesApi.setStatus(
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-1',
        authIndex: 'auth-1',
        provider: 'codex',
        accountId: 'account-1',
        accountSnapshot: 'user@example.com',
      },
      true
    );

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'runtime-auth-1',
        auth_index: 'auth-1',
        disabled: true,
        cpamp_physical_name: 'shared.json',
        cpamp_runtime_id: 'runtime-auth-1',
        cpamp_provider: 'codex',
        cpamp_account_id: 'account-1',
        cpamp_account_snapshot: 'user@example.com',
      },
      { cpampV8Namespace: true }
    );
  });

  it('does not fall back to a physical filename when the runtime target no longer exists', async () => {
    const missing = Object.assign(new Error('auth file not found'), {
      status: 404,
      details: { error: 'auth file not found' },
    });
    mocks.patch.mockRejectedValueOnce(missing);

    await expect(
      authFilesApi.setStatusWithFallback(
        { name: 'shared.json', runtimeId: 'runtime-auth-2', authIndex: 'auth-2' },
        false
      )
    ).rejects.toBe(missing);

    expect(mocks.patch).toHaveBeenCalledTimes(1);
    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'runtime-auth-2',
        auth_index: 'auth-2',
        disabled: false,
      },
      { cpampV8Namespace: true }
    );
  });

  it('does not retry a rejected or failed canonical status mutation', async () => {
    const conflict = Object.assign(new Error('ambiguous'), { status: 409 });
    mocks.patch.mockRejectedValueOnce(conflict);

    await expect(
      authFilesApi.setStatusWithFallback(
        { name: 'shared.json', runtimeId: 'runtime-auth-2', authIndex: 'auth-2' },
        true
      )
    ).rejects.toBe(conflict);
    expect(mocks.patch).toHaveBeenCalledTimes(1);
    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'runtime-auth-2',
        auth_index: 'auth-2',
        disabled: true,
      },
      { cpampV8Namespace: true }
    );
  });

  it('exposes the verified plugin source fallback through the compatibility status helper', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.patch
      .mockRejectedValueOnce(conflict)
      .mockResolvedValueOnce({ status: 'ok', disabled: true });
    const verifyFallback = vi.fn().mockResolvedValue([
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-1',
        authIndex: 'auth-1',
        provider: 'gemini-cli',
        accountSnapshot: 'first@example.com',
      },
    ]);

    await expect(
      authFilesApi.setStatusWithFallback(
        {
          name: 'shared.json',
          runtimeId: 'runtime-auth-1',
          authIndex: 'auth-1',
          provider: 'gemini-cli',
          accountSnapshot: 'first@example.com',
        },
        true,
        verifyFallback
      )
    ).resolves.toEqual({ status: 'ok', disabled: true, mutationScope: 'source-file' });

    expect(verifyFallback).toHaveBeenCalledTimes(1);
    expect(mocks.patch).toHaveBeenCalledTimes(2);
  });

  it('sends the complete member identity snapshot for an explicit source-file status change', async () => {
    mocks.patch.mockResolvedValue({ status: 'ok', disabled: true });

    await expect(
      authFilesApi.setVerifiedSourceFileStatus(
        {
          name: 'shared.json',
          runtimeId: 'shared.json',
          authIndex: 'auth-source',
          provider: 'gemini-cli',
          accountId: 'account-source',
        },
        true,
        [
          {
            name: 'shared.json',
            runtimeId: 'shared.json',
            authIndex: 'auth-source',
            provider: 'gemini-cli',
            accountId: 'account-source',
          },
          {
            name: 'shared.json',
            runtimeId: 'runtime-child',
            authIndex: 'auth-child',
            provider: 'gemini-cli',
            accountId: 'account-child',
          },
        ]
      )
    ).resolves.toEqual({ status: 'ok', disabled: true, mutationScope: 'source-file' });

    expect(mocks.patch).toHaveBeenCalledWith(
      '/credentials/status',
      {
        name: 'shared.json',
        auth_index: 'auth-source',
        disabled: true,
        cpamp_source_file: true,
        cpamp_source_identities: [
          {
            name: 'shared.json',
            runtime_id: 'shared.json',
            auth_index: 'auth-source',
            provider: 'gemini-cli',
            account_id: 'account-source',
          },
          {
            name: 'shared.json',
            runtime_id: 'runtime-child',
            auth_index: 'auth-child',
            provider: 'gemini-cli',
            account_id: 'account-child',
          },
        ],
        cpamp_physical_name: 'shared.json',
        cpamp_runtime_id: 'shared.json',
        cpamp_provider: 'gemini-cli',
        cpamp_account_id: 'account-source',
      },
      { cpampV8Namespace: true }
    );
  });

  it('retries the physical source only for CPA plugin-virtual conflicts', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.patch
      .mockRejectedValueOnce(conflict)
      .mockResolvedValueOnce({ status: 'ok', disabled: true });
    const verifyFallback = vi.fn().mockResolvedValue([
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-1',
        authIndex: 'auth-1',
        provider: 'gemini-cli',
        accountId: 'account-1',
      },
      {
        name: 'shared.json',
        runtimeId: 'runtime-auth-2',
        authIndex: 'auth-2',
        provider: 'gemini-cli',
        accountId: 'account-2',
      },
    ]);

    await expect(
      authFilesApi.setStatusWithPluginSourceFallback(
        { name: 'shared.json', runtimeId: 'runtime-auth-2', authIndex: 'auth-2' },
        true,
        verifyFallback
      )
    ).resolves.toEqual({ status: 'ok', disabled: true, mutationScope: 'source-file' });

    expect(verifyFallback).toHaveBeenCalledTimes(1);
    expect(mocks.patch).toHaveBeenCalledTimes(2);
    expect(mocks.patch).toHaveBeenNthCalledWith(
      1,
      '/credentials/status',
      {
        name: 'runtime-auth-2',
        auth_index: 'auth-2',
        disabled: true,
      },
      { cpampV8Namespace: true }
    );
    expect(mocks.patch).toHaveBeenNthCalledWith(
      2,
      '/credentials/status',
      {
        name: 'shared.json',
        auth_index: 'auth-2',
        disabled: true,
        cpamp_source_file: true,
        cpamp_source_identities: [
          {
            name: 'shared.json',
            runtime_id: 'runtime-auth-1',
            auth_index: 'auth-1',
            provider: 'gemini-cli',
            account_id: 'account-1',
          },
          {
            name: 'shared.json',
            runtime_id: 'runtime-auth-2',
            auth_index: 'auth-2',
            provider: 'gemini-cli',
            account_id: 'account-2',
          },
        ],
      },
      { cpampV8Namespace: true }
    );
  });

  it('does not retry the physical source without a post-conflict verifier', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.patch.mockRejectedValueOnce(conflict);

    await expect(
      authFilesApi.setStatusWithPluginSourceFallback(
        { name: 'shared.json', runtimeId: 'runtime-auth-2', authIndex: 'auth-2' },
        true
      )
    ).rejects.toBe(conflict);

    expect(mocks.patch).toHaveBeenCalledTimes(1);
  });

  it('does not retry the physical source when post-conflict verification fails', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    const verificationError = new Error('status target changed');
    const verifyFallback = vi.fn().mockRejectedValue(verificationError);
    mocks.patch.mockRejectedValueOnce(conflict);

    await expect(
      authFilesApi.setStatusWithPluginSourceFallback(
        { name: 'shared.json', runtimeId: 'runtime-auth-2', authIndex: 'auth-2' },
        true,
        verifyFallback
      )
    ).rejects.toBe(verificationError);

    expect(verifyFallback).toHaveBeenCalledTimes(1);
    expect(mocks.patch).toHaveBeenCalledTimes(1);
  });

  it('does not retry a plugin conflict when the canonical runtime is already the source name', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.patch.mockRejectedValueOnce(conflict);

    await expect(
      authFilesApi.setStatusWithPluginSourceFallback(
        { name: 'shared.json', runtimeId: 'shared.json', authIndex: 'auth-source' },
        true
      )
    ).rejects.toBe(conflict);

    expect(mocks.patch).toHaveBeenCalledTimes(1);
  });
});

describe('authFilesApi patchFieldsForAuthIndexes', () => {
  const getUploadedFile = () => {
    const formData = mocks.postForm.mock.calls[0]?.[1];
    expect(formData).toBeInstanceOf(FormData);
    const file = (formData as FormData).get('file');
    expect(file).toBeInstanceOf(File);
    return file as File;
  };

  it('updates only matching auth records in an auth array', async () => {
    const rawText = JSON.stringify([
      { type: 'codex', authIndex: 0, priority: 1, weight: 4, websocket: true },
      { type: 'codex', auth_index: 'auth-2', priority: 2, weight: 5 },
      { type: 'codex', authIndex: 'auth-3', priority: 3, weight: 6, websocket: true },
    ]);
    mocks.getRaw.mockResolvedValue({
      data: new Blob([rawText]),
    });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['shared-codex.json'],
      failed: [],
    });

    const targets = [
      {
        name: 'shared-codex.json',
        runtimeId: 'runtime-1',
        authIndex: 0,
        provider: 'codex',
      },
      {
        name: 'shared-codex.json',
        runtimeId: 'runtime-2',
        authIndex: 'auth-2',
        provider: 'codex',
      },
    ];
    const sourceIdentities = [
      ...targets,
      {
        name: 'shared-codex.json',
        runtimeId: 'runtime-3',
        authIndex: 'auth-3',
        provider: 'codex',
      },
    ];

    await authFilesApi.patchFieldsForAuthIndexes('shared-codex.json', targets, sourceIdentities, {
      priority: 10,
      weight: 0,
      websockets: false,
    });

    expect(mocks.getRaw).toHaveBeenCalledWith('/credentials/download?name=shared-codex.json', {
      cpampV8Namespace: true,
      responseType: 'blob',
    });
    expect(mocks.postForm).toHaveBeenCalledWith('/credentials', expect.any(FormData), {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Write-Identities': encodeURIComponent(
          JSON.stringify([
            { ...sourceIdentities[0], authIndex: '0' },
            sourceIdentities[1],
            sourceIdentities[2],
          ])
        ),
        'X-CPAMP-Auth-File-Write-Content-SHA256': sha256RawTextHex(rawText),
      },
    });
    const file = getUploadedFile();
    expect(file.name).toBe('shared-codex.json');
    await expect(file.text()).resolves.toBe(
      JSON.stringify([
        { type: 'codex', authIndex: 0, priority: 10, weight: 0, websockets: false },
        { type: 'codex', auth_index: 'auth-2', priority: 10, weight: 0, websockets: false },
        { type: 'codex', authIndex: 'auth-3', priority: 3, weight: 6, websocket: true },
      ])
    );
  });

  it('removes weight from a verified source record when the patch value is null', async () => {
    const rawText = JSON.stringify({
      type: 'codex',
      auth_index: 'auth-1',
      weight: 0,
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['codex.json'],
      failed: [],
    });
    const target = {
      name: 'codex.json',
      runtimeId: 'runtime-auth-1',
      authIndex: 'auth-1',
      provider: 'codex',
    };

    await authFilesApi.patchFieldsForAuthIndexes('codex.json', [target], [target], {
      weight: null,
    });

    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({ type: 'codex', auth_index: 'auth-1' })
    );
  });

  it('targets array records by position when the source omits explicit auth indexes', async () => {
    const rawText = JSON.stringify([
      { type: 'claude', account: 'one@example.com', cloak_mode: 'auto' },
      { type: 'claude', account: 'two@example.com', cloak_mode: 'never' },
    ]);
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['shared-claude.json'],
      failed: [],
    });
    const target = {
      name: 'shared-claude.json',
      runtimeId: 'runtime-two',
      authIndex: '1',
      provider: 'claude',
      accountSnapshot: 'two@example.com',
    };

    await authFilesApi.patchFieldsForAuthIndexes(
      'shared-claude.json',
      [target],
      [
        {
          name: 'shared-claude.json',
          runtimeId: 'runtime-one',
          authIndex: '0',
          provider: 'claude',
          accountSnapshot: 'one@example.com',
        },
        target,
      ],
      { cloak_mode: 'always', tool_prefix_disabled: true }
    );

    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify([
        { type: 'claude', account: 'one@example.com', cloak_mode: 'auto' },
        {
          type: 'claude',
          account: 'two@example.com',
          cloak_mode: 'always',
          tool_prefix_disabled: true,
        },
      ])
    );
  });

  it('removes a legacy excluded_models key while writing the canonical exclusion field', async () => {
    const rawText = JSON.stringify({
      type: 'xai',
      auth_index: 'auth-1',
      account_id: 'account-1',
      excluded_models: ['legacy-model'],
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['xai.json'],
      failed: [],
    });
    const target = {
      name: 'xai.json',
      runtimeId: 'runtime-xai-1',
      authIndex: 'auth-1',
      provider: 'xai',
      accountId: 'account-1',
    };

    await authFilesApi.patchFieldsForAuthIndexes('xai.json', [target], [target], {
      'excluded-models': ['canonical-model'],
      excluded_models: null,
    });

    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({
        type: 'xai',
        auth_index: 'auth-1',
        account_id: 'account-1',
        'excluded-models': ['canonical-model'],
      })
    );
  });

  it('accepts gemini and gemini-cli as the same verified source identity', async () => {
    const rawText = JSON.stringify({
      type: 'gemini',
      auth_index: 'auth-1',
      account_id: 'account-1',
      excluded_models: ['legacy-model'],
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['gemini.json'],
      failed: [],
    });
    const target = {
      name: 'gemini.json',
      runtimeId: 'runtime-gemini-1',
      authIndex: 'auth-1',
      provider: 'gemini-cli',
      accountId: 'account-1',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes('gemini.json', [target], [target], {
        'excluded-models': [],
        excluded_models: null,
      })
    ).resolves.toBeUndefined();
    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({ type: 'gemini', auth_index: 'auth-1', account_id: 'account-1' })
    );
  });

  it('falls back to a verified physical source write for plugin virtual fields', async () => {
    const conflict = Object.assign(
      new Error(
        'plugin virtual auth cannot be modified directly; edit or delete the source auth file'
      ),
      { status: 409 }
    );
    mocks.patch.mockRejectedValueOnce(conflict);
    const rawText = JSON.stringify({
      type: 'gemini-cli',
      auth_index: 'auth-1',
      account_id: 'account-1',
      note: 'old',
      using_api: false,
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['plugin-source.json'],
      failed: [],
    });
    const target = {
      name: 'plugin-source.json',
      runtimeId: 'runtime-auth-1',
      authIndex: 'auth-1',
      provider: 'gemini-cli',
      accountId: 'account-1',
    };

    await authFilesApi.patchFieldsWithPluginSourceFallback(
      target,
      { note: 'updated', using_api: true },
      [target]
    );

    expect(mocks.patch).toHaveBeenCalledTimes(1);
    expect(mocks.getRaw).toHaveBeenCalledWith('/credentials/download?name=plugin-source.json', {
      cpampV8Namespace: true,
      responseType: 'blob',
    });
    expect(mocks.postForm).toHaveBeenCalledWith('/credentials', expect.any(FormData), {
      cpampV8Namespace: true,
      headers: {
        'X-CPAMP-Auth-File-Write-Identities': encodeURIComponent(JSON.stringify([target])),
        'X-CPAMP-Auth-File-Write-Content-SHA256': sha256RawTextHex(rawText),
      },
    });
    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({
        type: 'gemini-cli',
        auth_index: 'auth-1',
        account_id: 'account-1',
        note: 'updated',
        using_api: true,
      })
    );
  });

  it('rejects a multi-member plugin source stored as one root object', async () => {
    mocks.getRaw.mockResolvedValue({
      data: new Blob([
        JSON.stringify({
          type: 'gemini-cli',
          auth_index: 'auth-1',
          account_id: 'account-1',
          note: 'old',
        }),
      ]),
    });
    const target = {
      name: 'plugin-source.json',
      runtimeId: 'runtime-auth-1',
      authIndex: 'auth-1',
      provider: 'gemini-cli',
      accountId: 'account-1',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes(
        'plugin-source.json',
        [target],
        [
          target,
          {
            name: 'plugin-source.json',
            runtimeId: 'runtime-auth-2',
            authIndex: 'auth-2',
            provider: 'gemini-cli',
            accountId: 'account-2',
          },
        ],
        { note: 'updated' }
      )
    ).rejects.toThrow('Auth file patch target changed');

    expect(mocks.postForm).not.toHaveBeenCalled();
  });

  it('rejects an auth-index replacement before reuploading the source file', async () => {
    mocks.getRaw.mockResolvedValue({
      data: new Blob([
        JSON.stringify([
          {
            type: 'codex',
            auth_index: 'auth-1',
            account_id: 'replacement-account',
          },
        ]),
      ]),
    });

    await expect(
      authFilesApi.patchFieldsForAuthIndexes(
        'shared-codex.json',
        [
          {
            name: 'shared-codex.json',
            runtimeId: 'runtime-1',
            authIndex: 'auth-1',
            provider: 'codex',
            accountId: 'original-account',
          },
        ],
        [
          {
            name: 'shared-codex.json',
            runtimeId: 'runtime-1',
            authIndex: 'auth-1',
            provider: 'codex',
            accountId: 'original-account',
          },
        ],
        { priority: 10 }
      )
    ).rejects.toThrow('Auth file patch target changed');

    expect(mocks.postForm).not.toHaveBeenCalled();
  });

  it('rejects conflicting Codex member evidence before reuploading the source file', async () => {
    mocks.getRaw.mockResolvedValue({
      data: new Blob([
        JSON.stringify({
          type: 'codex',
          auth_index: 'auth-1',
          account_id: 'workspace-a',
          accountSnapshot: 'alice@example.com',
          account_snapshot: 'bob@example.com',
        }),
      ]),
    });
    const target = {
      name: 'codex.json',
      runtimeId: 'runtime-1',
      authIndex: 'auth-1',
      provider: 'codex',
      accountId: 'workspace-a',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes('codex.json', [target], [target], { priority: 10 })
    ).rejects.toThrow('Auth file patch target changed');

    expect(mocks.postForm).not.toHaveBeenCalled();
  });

  it('allows missing Codex Workspace and member evidence for a uniquely located source record', async () => {
    const rawText = JSON.stringify({
      type: 'codex',
      auth_index: 'auth-1',
      priority: 1,
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['codex.json'],
      failed: [],
    });
    const target = {
      name: 'codex.json',
      runtimeId: 'runtime-auth-1',
      authIndex: 'auth-1',
      provider: 'codex',
      accountId: 'workspace-a',
      accountSnapshot: 'alice@example.com',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes('codex.json', [target], [target], { priority: 10 })
    ).resolves.toBeUndefined();

    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({ type: 'codex', auth_index: 'auth-1', priority: 10 })
    );
  });

  it('uses a runtime locator when the Codex member snapshot is only a display value', async () => {
    const rawText = JSON.stringify({
      type: 'codex',
      account_id: 'workspace-a',
      account: 'Alice',
      priority: 1,
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    mocks.postForm.mockResolvedValue({
      status: 'ok',
      uploaded: 1,
      files: ['codex.json'],
      failed: [],
    });
    const target = {
      name: 'codex.json',
      runtimeId: 'runtime-auth-1',
      provider: 'codex',
      accountId: 'workspace-a',
      accountSnapshot: 'Alice',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes('codex.json', [target], [target], { priority: 10 })
    ).resolves.toBeUndefined();

    await expect(getUploadedFile().text()).resolves.toBe(
      JSON.stringify({ type: 'codex', account_id: 'workspace-a', account: 'Alice', priority: 10 })
    );
  });

  it('rejects a weak Codex member snapshot without a credential locator', async () => {
    const rawText = JSON.stringify({
      type: 'codex',
      account_id: 'workspace-a',
      account: 'Alice',
    });
    mocks.getRaw.mockResolvedValue({ data: new Blob([rawText]) });
    const target = {
      name: 'codex.json',
      provider: 'codex',
      accountId: 'workspace-a',
      accountSnapshot: 'Alice',
    };

    await expect(
      authFilesApi.patchFieldsForAuthIndexes('codex.json', [target], [target], { priority: 10 })
    ).rejects.toThrow('Auth file patch target changed');

    expect(mocks.postForm).not.toHaveBeenCalled();
  });
});

describe('applyAuthFileFieldsPatchToRecord', () => {
  it('clears legacy cooling aliases when canonical inherit is requested', () => {
    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          disable_cooling: true,
          disableCooling: true,
          'disable-cooling': true,
          'unknown-field': 'keep',
        },
        { disable_cooling: null }
      )
    ).toEqual({ 'unknown-field': 'keep' });
  });

  it('applies extended credential configuration fields with source-file cleanup semantics', () => {
    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          type: 'xai',
          base_url: 'https://old.example/v1',
          baseUrl: 'https://legacy.example/v1',
          proxyUrl: 'http://legacy-proxy.local',
          weight: 5,
          excluded_models: ['old-model'],
          excludedModels: ['legacy-model'],
          'excluded-models': ['legacy-model-2'],
          disable_cooling: true,
          request_retry: 2,
          'request-retry': 3,
          cloak_strict_mode: 'true',
          tool_prefix_disabled: true,
          'tool-prefix-disabled': true,
        },
        {
          proxy_url: '',
          proxyUrl: null,
          base_url: '',
          baseUrl: null,
          weight: 0,
          'excluded-models': [],
          excluded_models: null,
          excludedModels: null,
          disable_cooling: false,
          request_retry: null,
          'request-retry': null,
          cloak_strict_mode: '',
          tool_prefix_disabled: false,
          'tool-prefix-disabled': null,
        }
      )
    ).toEqual({
      type: 'xai',
      weight: 0,
      disable_cooling: false,
    });
  });

  it('gives model_aliases canonical precedence when both aliases are present in a patch', () => {
    expect(
      applyAuthFileFieldsPatchToRecord(
        { type: 'codex', 'model-aliases': [{ name: 'old', alias: 'old' }] },
        {
          model_aliases: [{ name: 'canonical', alias: 'canonical-alias' }],
          'model-aliases': [{ name: 'legacy', alias: 'legacy-alias' }],
        }
      )
    ).toEqual({
      type: 'codex',
      model_aliases: [{ name: 'canonical', alias: 'canonical-alias' }],
    });
  });

  it('preserves non-alias models entries unless models is explicitly replaced', () => {
    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          type: 'vertex',
          model_aliases: [{ name: 'gpt-5-codex', alias: 'gpt-5' }],
          models: ['anthropic/claude-sonnet-4', { name: 'custom', context: 128 }],
        },
        { model_aliases: [] }
      )
    ).toEqual({
      type: 'vertex',
      models: ['anthropic/claude-sonnet-4', { name: 'custom', context: 128 }],
    });

    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          type: 'vertex',
          models: [{ name: 'custom', context: 128 }],
        },
        { models: ['keep-me'] }
      )
    ).toEqual({ type: 'vertex', models: ['keep-me'] });

    expect(
      applyAuthFileFieldsPatchToRecord(
        { type: 'vertex', models: ['keep-me'] },
        { models: null }
      )
    ).toEqual({ type: 'vertex' });
  });

  it('normalizes model_aliases patches and removes legacy model-aliases keys', () => {
    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          type: 'codex',
          'model-aliases': [{ name: 'legacy', alias: 'legacy' }],
          note: 'keep',
        },
        {
          model_aliases: [
            { name: ' gpt-5-codex ', alias: ' gpt-5 ', 'display-name': ' GPT-5 ', fork: true },
          ],
        }
      )
    ).toEqual({
      type: 'codex',
      note: 'keep',
      model_aliases: [
        { name: 'gpt-5-codex', alias: 'gpt-5', 'display-name': 'GPT-5', fork: true },
      ],
    });

    expect(
      applyAuthFileFieldsPatchToRecord(
        {
          type: 'codex',
          model_aliases: [{ name: 'gpt-5-codex', alias: 'gpt-5' }],
          'model-aliases': [{ name: 'legacy', alias: 'legacy' }],
        },
        { model_aliases: [] }
      )
    ).toEqual({ type: 'codex' });
  });

  it('tombstones every supported legacy alias when canonical fields are written', () => {
    const result = applyAuthFileFieldsPatchToRecord(
      {
        proxyUrl: 'https://legacy.proxy',
        'proxy-url': 'https://legacy.proxy-2',
        baseUrl: 'https://legacy.base/v1',
        'base-url': 'https://legacy.base-2/v1',
        usingApi: true,
        'using-api': true,
        disableCooling: true,
        'disable-cooling': true,
        requestRetry: 2,
        'request-retry': 3,
        excludedModels: ['legacy-a'],
        excluded_models: ['legacy-b'],
        cloakMode: 'auto',
        'cloak-mode': 'always',
        cloakStrictMode: true,
        'cloak-strict-mode': true,
        cloakSensitiveWords: 'legacy',
        'cloak-sensitive-words': 'legacy-2',
        cloakCacheUserId: true,
        'cloak-cache-user-id': true,
        toolPrefixDisabled: true,
        'tool-prefix-disabled': true,
      },
      {
        proxy_url: 'https://canonical.proxy',
        proxyUrl: null,
        'proxy-url': null,
        base_url: 'https://canonical.base/v1',
        baseUrl: null,
        'base-url': null,
        using_api: false,
        usingApi: null,
        'using-api': null,
        disable_cooling: false,
        disableCooling: null,
        'disable-cooling': null,
        request_retry: 1,
        requestRetry: null,
        'request-retry': null,
        'excluded-models': ['canonical-model'],
        excluded_models: null,
        excludedModels: null,
        cloak_mode: 'never',
        cloakMode: null,
        'cloak-mode': null,
        cloak_strict_mode: 'false',
        cloakStrictMode: null,
        'cloak-strict-mode': null,
        cloak_sensitive_words: 'canonical',
        cloakSensitiveWords: null,
        'cloak-sensitive-words': null,
        cloak_cache_user_id: 'false',
        cloakCacheUserId: null,
        'cloak-cache-user-id': null,
        tool_prefix_disabled: false,
        toolPrefixDisabled: null,
        'tool-prefix-disabled': null,
      }
    );

    expect(result).toEqual({
      proxy_url: 'https://canonical.proxy',
      base_url: 'https://canonical.base/v1',
      using_api: false,
      request_retry: 1,
      'excluded-models': ['canonical-model'],
      disable_cooling: false,
      cloak_mode: 'never',
      cloak_strict_mode: 'false',
      cloak_sensitive_words: 'canonical',
      cloak_cache_user_id: 'false',
    });
  });
});

describe('authFilesApi resetQuota', () => {
  it('posts v8 routing cooldown reset with normalized auth_index and scope', async () => {
    mocks.post.mockResolvedValueOnce({
      status: 'ok',
      auth_index: 'idx-1',
      models: ['gpt-6-astra'],
    });

    const result = await authFilesApi.resetQuota('  idx-1  ', {
      apiBase: 'http://cpa.local:8317',
      managementKey: 'secret',
    });

    expect(result).toEqual({
      status: 'ok',
      auth_index: 'idx-1',
      models: ['gpt-6-astra'],
    });
    expect(mocks.post).toHaveBeenCalledWith(
      '/routing/cooldown/reset',
      { auth_index: 'idx-1' },
      expect.objectContaining({
        baseURL: 'http://cpa.local:8317/v8/management',
        cpampScopedRequest: true,
        cpampV8Namespace: true,
      })
    );
  });

  it('rejects when auth_index is empty', async () => {
    await expect(authFilesApi.resetQuota('   ')).rejects.toThrow('auth_index is required');
    expect(mocks.post).not.toHaveBeenCalled();
  });

  it('never falls back to deprecated v0 /reset-quota on any failure', async () => {
    const authMissing = Object.assign(new Error('auth not found'), {
      status: 404,
      details: { error: 'auth not found' },
    });
    mocks.post.mockRejectedValueOnce(authMissing);

    await expect(authFilesApi.resetQuota('missing-idx')).rejects.toBe(authMissing);
    expect(mocks.post).toHaveBeenCalledTimes(1);
    expect(mocks.post).toHaveBeenCalledWith(
      '/routing/cooldown/reset',
      { auth_index: 'missing-idx' },
      { cpampV8Namespace: true }
    );
  });

  it('surfaces unsupported-backend 404/405/501 without a v0 fallback', async () => {
    for (const status of [404, 405, 501]) {
      const unsupported = Object.assign(new Error('unsupported'), { status });
      mocks.post.mockRejectedValueOnce(unsupported);
      await expect(authFilesApi.resetQuota('idx-1')).rejects.toBe(unsupported);
      expect(mocks.post).toHaveBeenLastCalledWith(
        '/routing/cooldown/reset',
        { auth_index: 'idx-1' },
        { cpampV8Namespace: true }
      );
    }
    expect(mocks.post).toHaveBeenCalledTimes(3);
  });
});

describe('authFilesApi v8-first fallback and resource-404 safety', () => {
  it('falls back to v0 on route-missing 404/405 for download, models, and excluded-models', async () => {
    mocks.getRaw
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ data: new Blob(['{"ok":true}']) });
    await expect(authFilesApi.downloadText('a.json')).resolves.toBe('{"ok":true}');
    expect(mocks.getRaw).toHaveBeenNthCalledWith(2, '/auth-files/download?name=a.json', {
      responseType: 'blob',
    });

    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({ models: [{ id: 'gpt-5' }] });
    await expect(authFilesApi.getModelsForAuthFile('a.json')).resolves.toEqual([{ id: 'gpt-5' }]);
    expect(mocks.get).toHaveBeenLastCalledWith('/auth-files/models?name=a.json');

    // Omitted v8 config leaf 404 {"error":"not_found"} returns {} without falling back
    mocks.get.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': 'v8.1.29' },
      })
    );
    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({});
  });

  it('falls back to v0 on headerless 404 {"error":"not_found"} for OAuth config leaf getters', async () => {
    mocks.get
      .mockRejectedValueOnce(
        Object.assign(new Error('not_found'), {
          status: 404,
          details: { error: 'not_found' },
        })
      )
      .mockResolvedValueOnce({ 'oauth-excluded-models': { codex: ['gpt-4'] } });

    await expect(authFilesApi.getOauthExcludedModels()).resolves.toEqual({ codex: ['gpt-4'] });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/oauth-excluded-models');
  });

  it('never falls back to v0 on resource-not-found JSON 404s for credential download, models, fields, or delete', async () => {
    const fileMissing = Object.assign(new Error('file not found'), {
      status: 404,
      details: { error: 'file not found' },
    });
    mocks.getRaw.mockRejectedValueOnce(fileMissing);
    await expect(authFilesApi.downloadText('missing.json')).rejects.toBe(fileMissing);
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);

    const credMissing = Object.assign(new Error('credential not found'), {
      status: 404,
      details: { error: 'credential not found' },
    });
    mocks.get.mockRejectedValueOnce(credMissing);
    await expect(authFilesApi.getModelsForAuthFile('missing.json')).rejects.toBe(credMissing);
    expect(mocks.get).toHaveBeenCalledTimes(1);

    const authMissing = Object.assign(new Error('auth file not found'), {
      status: 404,
      details: { error: 'auth file not found' },
    });
    mocks.patch.mockRejectedValueOnce(authMissing);
    await expect(
      authFilesApi.patchFields({ name: 'missing.json', runtimeId: 'missing.json' }, { note: 'x' })
    ).rejects.toBe(authMissing);
    expect(mocks.patch).toHaveBeenCalledTimes(1);

    mocks.delete.mockRejectedValueOnce(fileMissing);
    await expect(authFilesApi.deleteFileByName('missing.json')).rejects.toBe(fileMissing);
    expect(mocks.delete).toHaveBeenCalledTimes(1);
  });

  it('decodes Blob and raw JSON string 404 payloads on downloadText without falling back to v0', async () => {
    const blobFileMissing = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: new Blob(['{"error":"file not found"}'], { type: 'application/json' }),
    });
    mocks.getRaw.mockRejectedValueOnce(blobFileMissing);
    await expect(authFilesApi.downloadText('missing-blob.json')).rejects.toBe(blobFileMissing);
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);

    const stringFileMissing = Object.assign(new Error('Request failed with status code 404'), {
      status: 404,
      details: '{"error":"file not found"}',
    });
    mocks.getRaw.mockRejectedValueOnce(stringFileMissing);
    await expect(authFilesApi.downloadText('missing-str.json')).rejects.toBe(stringFileMissing);
    expect(mocks.getRaw).toHaveBeenCalledTimes(2);
  });

  it('keeps v8Only model alias source rewrites off the legacy fallback route', async () => {
    const missing = Object.assign(new Error('Not Found'), { status: 404 });
    const target = {
      name: 'model.json',
      runtimeId: 'model.json',
      authIndex: 'auth-1',
    };
    mocks.getRaw.mockRejectedValueOnce(missing);
    await expect(
      authFilesApi.patchFieldsForAuthIndexes(
        'model.json',
        [target],
        [target],
        { model_aliases: [{ name: 'gpt-5-codex', alias: 'gpt-5' }] },
        undefined,
        { v8Only: true }
      )
    ).rejects.toBe(missing);
    expect(mocks.getRaw).toHaveBeenCalledWith(
      '/credentials/download?name=model.json',
      { responseType: 'blob', cpampV8Namespace: true }
    );
    expect(mocks.getRaw).toHaveBeenCalledTimes(1);
    expect(mocks.postForm).not.toHaveBeenCalled();

    mocks.getRaw.mockReset();
    mocks.getRaw.mockResolvedValueOnce({
      data: new Blob([JSON.stringify({ type: 'codex', auth_index: 'auth-1' })]),
    });
    const uploadRouteMissing = Object.assign(new Error('Not Found'), { status: 404 });
    mocks.postForm.mockRejectedValueOnce(uploadRouteMissing);
    await expect(
      authFilesApi.patchFieldsForAuthIndexes(
        'model.json',
        [target],
        [target],
        { model_aliases: [{ name: 'gpt-5-codex', alias: 'gpt-5' }] },
        undefined,
        { v8Only: true }
      )
    ).rejects.toBe(uploadRouteMissing);
    expect(mocks.postForm).toHaveBeenCalledTimes(1);
    expect(mocks.postForm).toHaveBeenCalledWith(
      '/credentials',
      expect.any(FormData),
      expect.objectContaining({ cpampV8Namespace: true })
    );
  });

  it('keeps v8Only list, lookup, downloadText, and source rewrites off legacy routes on 404 and 405', async () => {
    for (const status of [404, 405]) {
      mocks.get.mockReset();
      mocks.getRaw.mockReset();
      mocks.postForm.mockReset();
      const err = Object.assign(new Error(`HTTP ${status}`), { status });

      mocks.get.mockRejectedValueOnce(err);
      await expect(authFilesApi.listStrict(undefined, { v8Only: true })).rejects.toBe(err);
      expect(mocks.get).toHaveBeenCalledTimes(1);
      expect(mocks.get).toHaveBeenCalledWith('/credentials', { cpampV8Namespace: true });

      mocks.get.mockReset();
      mocks.get.mockRejectedValueOnce(err);
      await expect(
        authFilesApi.lookup({ name: 'model.json', authIndex: 'auth-1' }, undefined, { v8Only: true })
      ).rejects.toBe(err);
      expect(mocks.get).toHaveBeenCalledTimes(1);
      expect(mocks.get).toHaveBeenCalledWith('/credentials', {
        cpampV8Namespace: true,
        params: { name: 'model.json', auth_index: 'auth-1' },
      });

      mocks.getRaw.mockRejectedValueOnce(err);
      await expect(
        authFilesApi.downloadText('model.json', undefined, { v8Only: true })
      ).rejects.toBe(err);
      expect(mocks.getRaw).toHaveBeenCalledTimes(1);
      expect(mocks.getRaw).toHaveBeenCalledWith('/credentials/download?name=model.json', {
        responseType: 'blob',
        cpampV8Namespace: true,
      });

      mocks.getRaw.mockReset();
      mocks.getRaw.mockResolvedValueOnce({
        data: new Blob([JSON.stringify({ type: 'codex', auth_index: 'auth-1' })]),
      });
      mocks.postForm.mockRejectedValueOnce(err);
      const target = { name: 'model.json', runtimeId: 'model.json', authIndex: 'auth-1' };
      await expect(
        authFilesApi.patchFieldsForAuthIndexes(
          'model.json',
          [target],
          [target],
          { model_aliases: [{ name: 'gpt-5-codex', alias: 'gpt-5' }] },
          undefined,
          { v8Only: true }
        )
      ).rejects.toBe(err);
      expect(mocks.postForm).toHaveBeenCalledTimes(1);
      expect(mocks.postForm).toHaveBeenCalledWith(
        '/credentials',
        expect.any(FormData),
        expect.objectContaining({ cpampV8Namespace: true })
      );
    }
  });

  it('preserves unknown properties on non-alias openapi and identity entries in applyAuthFileFieldsPatchToRecord', () => {
    const record = {
      type: 'vertex',
      model_aliases: [
        { name: 'gemini-2.5-pro', alias: 'gemini-pro', openapi: true },
        { name: 'vertex-only', openapi: false, context: 128, customFlag: 'keep' },
      ],
      models: [
        { name: 'custom', openapi: false, context: 128 },
        { name: 'same', alias: 'same', extra: 'keep-identity' },
      ],
    };
    const next = applyAuthFileFieldsPatchToRecord(record, {
      model_aliases: [
        { name: 'vertex-only', openapi: false, context: 128, customFlag: 'keep' } as unknown as {
          name: string;
          alias?: string;
          openapi?: boolean;
        },
      ],
    });
    expect(next.model_aliases).toEqual([
      { name: 'vertex-only', openapi: false, context: 128, customFlag: 'keep' },
    ]);
    expect(next.models).toEqual([
      { name: 'custom', openapi: false, context: 128 },
      { name: 'same', alias: 'same', extra: 'keep-identity' },
    ]);
  });

});
