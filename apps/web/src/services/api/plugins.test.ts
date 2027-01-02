import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
    getRaw: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    patch: vi.fn(),
    delete: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    getRaw: mocks.getRaw,
    post: mocks.post,
    put: mocks.put,
    patch: mocks.patch,
    delete: mocks.delete,
  },
  createScopedApiRequestConfig: (scope: Record<string, unknown>, extra?: Record<string, unknown>) => ({
    ...extra,
    cpampRequestScope: scope,
  }),
  createScopedV8ApiRequestConfig: (
    scope: Record<string, unknown>,
    extra?: Record<string, unknown>
  ) => ({
    ...extra,
    cpampV8Namespace: true,
    cpampRequestScope: scope,
  }),
}));

import { apiClient } from './client';

import {
  getPluginServerOwnedProviders,
  hasDeclaredExtensionManifestRoute,
  normalizePluginDeleteResult,
  normalizePluginList,
  normalizePluginStoreList,
  normalizePluginStoreInstallResult,
  normalizePluginStoreSourceStatus,
  pluginsApi,
  pluginStoreApi,
} from './plugins';

beforeEach(() => {
  mocks.get.mockReset();
  mocks.getRaw.mockReset();
  mocks.post.mockReset();
  mocks.put.mockReset();
  mocks.patch.mockReset();
  mocks.delete.mockReset();
});
describe('plugin API normalizers', () => {
  it('normalizes plugin list responses and filters invalid entries', () => {
    const result = normalizePluginList({
      plugins_enabled: true,
      plugins_dir: 'custom-plugins',
      plugins: [
        {
          id: 'demo',
          path: '/plugins/demo',
          configured: true,
          registered: true,
          enabled: false,
          effective_enabled: true,
          supports_oauth: true,
          logo: '/plugins/demo/logo.png',
          config_fields: [
            {
              name: 'mode',
              type: 'enum',
              enum_values: ['fast', 'safe'],
              description: 'Mode',
            },
          ],
          menus: [{ path: '/plugins/demo/page', menu: 'Demo', description: 'Demo page' }],
          metadata: {
            name: 'Demo Plugin',
            version: '1.0.0',
            author: 'CPA',
            github_repository: 'owner/repo',
          },
        },
        { path: '/missing-id' },
      ],
    });

    expect(result.pluginsEnabled).toBe(true);
    expect(result.pluginsDir).toBe('custom-plugins');
    expect(result.plugins).toHaveLength(1);
    expect(result.plugins[0]).toMatchObject({
      id: 'demo',
      oauthProvider: 'demo',
      enabled: false,
      effectiveEnabled: true,
      supportsOAuth: true,
      metadata: {
        name: 'Demo Plugin',
        githubRepository: 'owner/repo',
      },
    });
    expect(result.plugins[0]?.configFields[0]?.enumValues).toEqual(['fast', 'safe']);
    expect(result.plugins[0]?.menus[0]?.path).toBe('/plugins/demo/page');
  });

  it('normalizes explicit plugin OAuth providers without legacy fallback override', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'legacy-plugin',
          supports_oauth: true,
          oauth_provider: 'custom-oauth-provider',
        },
        {
          id: 'no-provider',
          supports_oauth: true,
          oauth_provider: '',
        },
      ],
    });

    expect(result.plugins[0]).toMatchObject({
      id: 'legacy-plugin',
      oauthProvider: 'custom-oauth-provider',
    });
    expect(result.plugins[1]).toMatchObject({
      id: 'no-provider',
      supportsOAuth: true,
      oauthProviderExplicitlyEmpty: true,
    });
    expect(result.plugins[1]?.oauthProvider).toBeUndefined();
  });

  it('distinguishes missing, malformed and empty lists, and keeps wire facts separate from display defaults', () => {
    for (const normalize of [normalizePluginList, normalizePluginStoreList]) {
      for (const plugins of [undefined, null, {}, [null], [{ id: 3 }]]) {
        expect(normalize({ plugins }).unavailable).toContain('plugins');
      }
      expect(normalize({ plugins: [] }).unavailable).not.toContain('plugins');
    }
    const list = normalizePluginList({ plugins: [{ id: 'demo', configured: true }] });
    expect(list.plugins[0].enabled).toBe(true);
    expect(list.plugins[0].unavailable).toContain('enabled');
    expect(normalizePluginDeleteResult({ file_deleted: 'false' }).unavailable).toContain(
      'fileDeleted'
    );
    expect(normalizePluginDeleteResult({ configured_removed: false }).unavailable).not.toContain(
      'configuredRemoved'
    );
    expect(normalizePluginStoreInstallResult({ restart_required: 0 }).unavailable).toContain(
      'restartRequired'
    );
    expect(
      normalizePluginStoreInstallResult({ restart_required: true, restartRequired: false })
        .unavailable
    ).toContain('restartRequired');
  });

  it.each([
    ['installSourceStatus', 'install_source_status', 'matched'],
    ['installedSourceId', 'installed_source_id', 'store'],
    ['sourceUrl', 'source_url', 'https://fixture.test'],
    ['installedVersion', 'installed_version', '1.0'],
    ['version', 'version', '2.0'],
  ])('preserves invalid wire evidence for %s', (key, field, value) => {
    const issues = (patch: object) =>
      normalizePluginStoreList({ plugins: [{ id: 'demo', ...patch }] }).plugins[0].unavailable;
    for (const invalid of [[value], 2, {}, null]) {
      expect(issues({ [field]: invalid })).toContain(key);
    }
    if (key !== field) expect(issues({ [key]: value, [field]: 'conflict' })).toContain(key);
    expect(issues({ [field]: value })).not.toContain(key);
    expect(issues({})).not.toContain(key);
  });

  it('normalizes plugin delete results', () => {
    expect(
      normalizePluginDeleteResult({
        status: 'deleted',
        id: 'demo',
        path: '/plugins/demo.so',
        file_deleted: true,
        configured_removed: true,
        restart_required: false,
      })
    ).toEqual({
      status: 'deleted',
      id: 'demo',
      path: '/plugins/demo.so',
      fileDeleted: true,
      configuredRemoved: true,
      restartRequired: false,
    });

    expect(
      normalizePluginDeleteResult({
        fileDeleted: true,
        configuredRemoved: false,
        restartRequired: true,
      })
    ).toMatchObject({
      fileDeleted: true,
      configuredRemoved: false,
      restartRequired: true,
    });
  });

  it('normalizes plugin store responses and install results', () => {
    const store = normalizePluginStoreList({
      pluginsEnabled: true,
      pluginsDir: 'plugins',
      sources: [
        { id: 'official', name: 'Official', url: 'https://example.test/registry.json' },
        { name: '', url: '' },
      ],
      source_errors: [
        {
          source_id: 'community',
          source_name: 'Community',
          source_url: 'https://community.test/registry.json',
          message: 'timeout',
        },
      ],
      plugins: [
        {
          store_id: 'official/demo',
          source_id: 'official',
          source_name: 'Official',
          source_url: 'https://example.test/registry.json',
          id: 'demo',
          name: 'Demo',
          install_type: 'github-release',
          auth_required: true,
          auth_configured: false,
          platforms: [{ goos: 'linux', goarch: 'amd64' }],
          installed: true,
          installedVersion: '1.0.0',
          installed_source_id: 'official',
          install_source_status: 'DIFFERENT',
          effectiveEnabled: true,
          updateAvailable: true,
          tags: ['tool', null, ''],
        },
      ],
    });

    expect(store.pluginsEnabled).toBe(true);
    expect(store.sources).toEqual([
      { id: 'official', name: 'Official', url: 'https://example.test/registry.json' },
    ]);
    expect(store.sourceErrors).toEqual([
      {
        sourceId: 'community',
        sourceName: 'Community',
        sourceUrl: 'https://community.test/registry.json',
        message: 'timeout',
      },
    ]);
    expect(store.plugins[0]).toMatchObject({
      storeId: 'official/demo',
      sourceId: 'official',
      sourceName: 'Official',
      sourceUrl: 'https://example.test/registry.json',
      id: 'demo',
      installed: true,
      installedVersion: '1.0.0',
      installedSourceId: 'official',
      installSourceStatus: 'different',
      effectiveEnabled: true,
      updateAvailable: true,
      tags: ['tool'],
      installType: 'github-release',
      authRequired: true,
      authConfigured: false,
      platforms: [{ goos: 'linux', goarch: 'amd64' }],
    });

    expect(
      normalizePluginStoreInstallResult({
        status: 'installed',
        source_id: 'official',
        source_name: 'Official',
        source_url: 'https://example.test/registry.json',
        id: 'demo',
        version: '1.1.0',
        install_type: 'github-release',
        path: '/plugins/demo',
        plugins_enabled: true,
        restart_required: true,
      })
    ).toEqual({
      status: 'installed',
      sourceId: 'official',
      sourceName: 'Official',
      sourceUrl: 'https://example.test/registry.json',
      id: 'demo',
      version: '1.1.0',
      installType: 'github-release',
      path: '/plugins/demo',
      pluginsEnabled: true,
      restartRequired: true,
    });
  });

  it('prefers v8 /plugins/store/<id>/install with selected source and falls back to v0 on 404', async () => {
    mocks.post.mockResolvedValueOnce({
      status: 'installed',
      source_id: 'official',
      id: 'demo.plugin-1',
    });

    const result = await pluginStoreApi.install('demo.plugin-1', {
      sourceId: ' official ',
      version: ' v1.2.3 ',
    });

    expect(mocks.post).toHaveBeenCalledWith(
      '/plugins/store/demo.plugin-1/install',
      { version: 'v1.2.3' },
      {
        cpampV8Namespace: true,
        params: { source: 'official', version: 'v1.2.3' },
      }
    );
    expect(result).toMatchObject({
      status: 'installed',
      sourceId: 'official',
      id: 'demo.plugin-1',
    });

    mocks.post
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({
        status: 'installed',
        source_id: 'official',
        id: 'demo.plugin-1',
      });
    await pluginStoreApi.install('demo.plugin-1', {
      sourceId: 'official',
      version: 'v1.2.3',
    });
    expect(mocks.post).toHaveBeenNthCalledWith(
      3,
      '/plugin-store/demo.plugin-1/install',
      { version: 'v1.2.3' },
      {
        params: { source: 'official', version: 'v1.2.3' },
      }
    );
  });
  it('preserves plugin field defaults without coercing their types', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'top-level',
          config_fields: [
            { name: 'on', type: 'boolean', default: true },
            { name: 'off', type: 'boolean', default: false },
            { name: 'count', type: 'integer', default: 0 },
            { name: 'options', type: 'object', default: { flags: [true, 2] } },
            { name: 'unset', type: 'string' },
          ],
        },
        {
          id: 'metadata-only',
          metadata: {
            config_fields: [{ name: 'timezone', type: 'string', default: 'Asia/Shanghai' }],
          },
        },
      ],
    });

    expect(result.plugins[0]?.configFields.map((field) => field.defaultValue)).toEqual([
      true,
      false,
      0,
      { flags: [true, 2] },
      undefined,
    ]);
    expect(result.plugins[1]?.configFields[0]?.defaultValue).toBe('Asia/Shanghai');
    expect(result.plugins[1]?.metadata?.configFields[0]?.defaultValue).toBe('Asia/Shanghai');
  });

  it('normalizes multi-entry oauth_providers and oauth_provider_entries while keeping legacy fallback', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'suite-plugin',
          supports_oauth: true,
          oauth_providers: ['alpha', 'beta', 'alpha'],
          oauth_provider_entries: [
            { identifier: 'alpha', name: 'Alpha', logo: '/v0/resource/plugins/suite/alpha.svg' },
            { identifier: 'beta', name: 'Beta' },
          ],
        },
        {
          id: 'legacy-plugin',
          supports_oauth: true,
        },
      ],
    });

    expect(result.plugins[0]).toMatchObject({
      oauthProvider: 'alpha',
      oauthProviders: ['alpha', 'beta'],
      oauthProviderEntries: [
        { identifier: 'alpha', name: 'Alpha', logo: '/v0/resource/plugins/suite/alpha.svg' },
        { identifier: 'beta', name: 'Beta' },
      ],
    });
    expect(result.plugins[1]?.oauthProvider).toBe('legacy-plugin');
  });
  it('derives oauthProvider from oauth_provider_entries when oauth_provider and oauth_providers are omitted', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'cpa-workbuddy',
          supports_oauth: true,
          oauth_provider_entries: [
            { identifier: 'workbuddy', name: 'WorkBuddy CN' },
            { identifier: 'workbuddy-ai', name: 'WorkBuddy Global' },
          ],
        },
      ],
    });

    expect(result.plugins[0]).toMatchObject({
      id: 'cpa-workbuddy',
      oauthProvider: 'workbuddy',
      oauthProviderEntries: [
        { identifier: 'workbuddy', name: 'WorkBuddy CN' },
        { identifier: 'workbuddy-ai', name: 'WorkBuddy Global' },
      ],
    });
  });
  it('normalizes credential_provider, credential_providers, metadata.credential_provider, and per-entry credential_provider', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'zcode-suite',
          supports_oauth: true,
          oauth_providers: ['zcode-zai', 'zcode-bigmodel'],
          credential_providers: ['zcode', 'zcode-alt'],
          oauth_provider_entries: [
            { identifier: 'zcode-zai', name: 'Z.ai' },
            { identifier: 'zcode-bigmodel', name: 'BigModel', credential_provider: 'zcode-cn' },
          ],
        },
        {
          id: 'meta-cred-plugin',
          supports_oauth: true,
          oauth_provider: 'meta-entry',
          metadata: {
            name: 'Meta Cred',
            credential_provider: 'meta-cred',
          },
        },
        {
          id: 'empty-providers-list',
          supports_oauth: true,
          oauth_providers: [],
        },
      ],
    });

    expect(result.plugins[0]).toMatchObject({
      credentialProvider: 'zcode',
      credentialProviders: ['zcode', 'zcode-alt'],
      oauthProviderEntries: [
        { identifier: 'zcode-zai', name: 'Z.ai' },
        { identifier: 'zcode-bigmodel', name: 'BigModel', credentialProvider: 'zcode-cn' },
      ],
    });
    expect(result.plugins[1]).toMatchObject({
      credentialProvider: 'meta-cred',
      metadata: {
        credentialProvider: 'meta-cred',
      },
    });
    expect(result.plugins[2]).toMatchObject({
      id: 'empty-providers-list',
      oauthProviderExplicitlyEmpty: true,
    });
    expect(result.plugins[2]?.oauthProvider).toBeUndefined();
  });
  it('normalizes mixed-case identifiers, filters disallowed characters, and parses quota_provider', () => {
    const result = normalizePluginList({
      plugins: [
        {
          id: 'ZCode-Suite',
          supports_oauth: true,
          oauth_provider: '  ZCode-Zai  ',
          oauth_providers: ['ZCODE-ZAI', 'zcode-zai', '../admin', 'foo/bar', 'ZCode-BigModel'],
          oauth_provider_entries: [
            {
              identifier: ' ZCode-Zai ',
              name: 'Z.ai',
              credential_provider: '  ZCode  ',
            },
            {
              identifier: 'zcode-zai',
              name: 'Duplicate Z.ai',
            },
            {
              identifier: 'a?b=1',
              name: 'Invalid Entry',
            },
            {
              identifier: 'ZCode-BigModel',
              name: 'BigModel',
              credential_provider: 'bad/cred',
            },
          ],
          credential_provider: 'bad?cred',
          credential_providers: ['ZCode', 'ZCODE', 'zcode#bad', 'ZCode-Alt'],
          quota_provider: '  ZCode-Quota  ',
          metadata: {
            name: 'ZCode Suite',
            credential_provider: 'ZCode-Meta',
          },
        },
        {
          id: 'camel-quota',
          supports_oauth: true,
          quotaProvider: 'Opencode-Go',
        },
        {
          id: 'invalid-quota-and-oauth',
          supports_oauth: true,
          oauth_provider: '../admin',
          quota_provider: 'foo/bar',
        },
      ],
    });

    expect(result.plugins[0]).toMatchObject({
      id: 'ZCode-Suite',
      oauthProvider: 'zcode-zai',
      oauthProviders: ['zcode-zai', 'zcode-bigmodel'],
      oauthProviderEntries: [
        { identifier: 'zcode-zai', name: 'Z.ai', credentialProvider: 'zcode' },
        { identifier: 'zcode-bigmodel', name: 'BigModel' },
      ],
      credentialProvider: 'zcode-meta',
      credentialProviders: ['zcode', 'zcode-alt'],
      quotaProvider: 'zcode-quota',
      metadata: {
        name: 'ZCode Suite',
        credentialProvider: 'zcode-meta',
      },
    });
    expect(result.plugins[1]).toMatchObject({
      id: 'camel-quota',
      oauthProvider: 'camel-quota',
      quotaProvider: 'opencode-go',
    });
    expect(result.plugins[2]).toMatchObject({
      id: 'invalid-quota-and-oauth',
      oauthProviderExplicitlyEmpty: true,
    });
    expect(result.plugins[2]?.oauthProvider).toBeUndefined();
    expect(result.plugins[2]?.quotaProvider).toBeUndefined();
  });
});

describe('pluginsApi.fetchQuota', () => {
  it('posts auth_index to v8 plugin quota endpoint with URL-encoded pluginId', async () => {
    const payload = {
      summary: [{ key: 'balance', label: 'Balance', value: 12.5, format: 'currency', currency: 'USD' }],
    };
    mocks.post.mockResolvedValueOnce(payload);

    const result = await pluginsApi.fetchQuota('acme/quota plugin', '  auth-42  ');

    expect(result).toEqual(payload);
    expect(mocks.post).toHaveBeenCalledTimes(1);
    expect(mocks.post).toHaveBeenCalledWith(
      '/plugins/acme%2Fquota%20plugin/quota',
      { auth_index: 'auth-42' },
      { cpampV8Namespace: true }
    );
  });

  it('forwards scoped v8 request configuration when requestScope is provided', async () => {
    mocks.post.mockResolvedValueOnce({ groups: [] });
    const scope = { apiBase: 'https://cpa.example.com', managementKey: 'secret' };

    await pluginsApi.fetchQuota('acme-quota', 'auth-7', scope);

    expect(mocks.post).toHaveBeenCalledWith(
      '/plugins/acme-quota/quota',
      { auth_index: 'auth-7' },
      { cpampV8Namespace: true, cpampRequestScope: scope }
    );
  });

  it('propagates 404 and 502 plugin errors directly without silent fallback', async () => {
    const notFound = Object.assign(new Error('Plugin quota endpoint not found'), { status: 404 });
    mocks.post.mockRejectedValueOnce(notFound);

    await expect(pluginsApi.fetchQuota('missing-plugin', 'auth-1')).rejects.toMatchObject({
      message: 'Plugin quota endpoint not found',
      status: 404,
    });
    expect(mocks.post).toHaveBeenCalledTimes(1);

    const badGateway = Object.assign(new Error('Upstream plugin unavailable'), { status: 502 });
    mocks.post.mockRejectedValueOnce(badGateway);

    await expect(pluginsApi.fetchQuota('flaky-plugin', 'auth-1')).rejects.toMatchObject({
      message: 'Upstream plugin unavailable',
      status: 502,
    });
    expect(mocks.post).toHaveBeenCalledTimes(2);
  });
});

describe('pluginsApi and pluginStoreApi v8-first routes & null-patch handling', () => {
  it('routes list, deletePlugin, store list, updateEnabled, and getConfig via v8 first with safe fallback', async () => {
    mocks.get.mockResolvedValueOnce({ plugins: [{ id: 'workbuddy', name: 'WorkBuddy', enabled: true }] });
    await pluginsApi.list({ apiBase: 'http://cpa.local:8317', managementKey: 'k' });
    expect(mocks.get).toHaveBeenCalledWith('/plugins', {
      cpampV8Namespace: true,
      cpampRequestScope: { apiBase: 'http://cpa.local:8317', managementKey: 'k' },
    });

    const listController = new AbortController();
    mocks.get.mockResolvedValueOnce({ plugins: [] });
    await pluginsApi.list(
      { apiBase: 'http://cpa.local:8317', managementKey: 'k' },
      { signal: listController.signal }
    );
    expect(mocks.get).toHaveBeenLastCalledWith('/plugins', {
      cpampV8Namespace: true,
      cpampRequestScope: { apiBase: 'http://cpa.local:8317', managementKey: 'k' },
      signal: listController.signal,
    });

    mocks.delete.mockResolvedValueOnce({ status: 'ok', id: 'workbuddy' });
    await pluginsApi.deletePlugin('workbuddy');
    expect(mocks.delete).toHaveBeenCalledWith('/plugins/workbuddy', { cpampV8Namespace: true });

    mocks.get.mockResolvedValueOnce({ items: [] });
    await pluginStoreApi.list();
    expect(mocks.get).toHaveBeenCalledWith('/plugins/store', { cpampV8Namespace: true });

    mocks.get.mockResolvedValueOnce({ items: [] });
    await pluginStoreApi.list({ apiBase: 'http://cpa.local:8317', managementKey: 'k' });
    expect(mocks.get).toHaveBeenCalledWith('/plugins/store', {
      cpampV8Namespace: true,
      cpampRequestScope: { apiBase: 'http://cpa.local:8317', managementKey: 'k' },
    });

    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await pluginsApi.updateEnabled('workbuddy', false);
    expect(mocks.patch).toHaveBeenCalledWith(
      '/config/plugins/configs/workbuddy',
      { enabled: false },
      { cpampV8Namespace: true }
    );

    // Omitted v8 config leaf 404 {"error":"not_found"} returns {} without v0 fallback
    mocks.get.mockRejectedValueOnce(
      Object.assign(new Error('not_found'), {
        status: 404,
        details: { error: 'not_found' },
        headers: { 'x-cpa-version': 'v8.1.29' },
      })
    );
    await expect(pluginsApi.getConfig('workbuddy')).resolves.toEqual({});
    expect(mocks.get).toHaveBeenCalledTimes(5);
  });

  it('falls back to v0 GET /plugins/<id>/config when 404 {"error":"not_found"} lacks CPA v8 headers', async () => {
    mocks.get
      .mockRejectedValueOnce(
        Object.assign(new Error('not_found'), {
          status: 404,
          details: { error: 'not_found' },
        })
      )
      .mockResolvedValueOnce({ mode: 'v0-fallback' });

    await expect(pluginsApi.getConfig('workbuddy')).resolves.toEqual({ mode: 'v0-fallback' });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/plugins/workbuddy/config');
  });

  it('uses PATCH when patchConfig has no null deletions, and GET+strip-null+PUT when clearing fields on v8', async () => {
    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await pluginsApi.patchConfig('workbuddy', { timeout: 30 });
    expect(mocks.patch).toHaveBeenCalledWith(
      '/config/plugins/configs/workbuddy',
      { timeout: 30 },
      { cpampV8Namespace: true }
    );

    mocks.getRaw.mockResolvedValueOnce({
      data: { timeout: 30, secret: 'old-val', enabled: true },
      headers: { etag: '"plugin-cfg-etag"' },
    });
    mocks.put.mockResolvedValueOnce({ status: 'ok' });
    await pluginsApi.patchConfig('workbuddy', { secret: null, mode: 'strict' });
    expect(mocks.getRaw).toHaveBeenCalledWith('/config/plugins/configs/workbuddy', {
      cpampV8Namespace: true,
    });
    expect(mocks.put).toHaveBeenCalledWith(
      '/config/plugins/configs/workbuddy',
      { timeout: 30, enabled: true, mode: 'strict' },
      { cpampV8Namespace: true, headers: { 'If-Match': '"plugin-cfg-etag"' } }
    );
  });

  it('falls back to v0 PATCH /plugins/<id>/config on route-missing 404 during null-clearing patch and never falls back on plugin_not_found', async () => {
    mocks.getRaw.mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }));
    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await pluginsApi.patchConfig('workbuddy', { secret: null });
    expect(mocks.patch).toHaveBeenCalledWith('/plugins/workbuddy/config', { secret: null });

    const pluginNotFound = Object.assign(new Error('plugin not found'), {
      status: 404,
      details: { error: 'plugin_not_found' },
    });
    mocks.delete.mockRejectedValueOnce(pluginNotFound);
    await expect(pluginsApi.deletePlugin('missing')).rejects.toBe(pluginNotFound);
    expect(mocks.delete).toHaveBeenCalledTimes(1);

    const storeMissing = Object.assign(new Error('source not found'), {
      status: 404,
      details: { error: 'plugin_store_source_not_found' },
    });
    mocks.post.mockRejectedValueOnce(storeMissing);
    await expect(pluginStoreApi.install('workbuddy', { sourceId: 'bad' })).rejects.toBe(
      storeMissing
    );
    expect(mocks.post).toHaveBeenCalledTimes(1);
  });

  it('forwards captured requestScope across single-stage and multi-stage config read/write calls', async () => {
    const scopeA = { apiBase: 'https://server-a.test', managementKey: 'key-a' };
    const scopeB = { apiBase: 'https://server-b.test', managementKey: 'key-b' };

    mocks.get.mockResolvedValueOnce({ mode: 'scoped' });
    await expect(pluginsApi.getConfig('workbuddy', scopeA)).resolves.toEqual({ mode: 'scoped' });
    expect(mocks.get).toHaveBeenCalledWith('/config/plugins/configs/workbuddy', {
      cpampV8Namespace: true,
      cpampRequestScope: scopeA,
    });

    mocks.patch.mockResolvedValueOnce({ status: 'ok' });
    await pluginsApi.updateEnabled('workbuddy', true, scopeA);
    expect(mocks.patch).toHaveBeenCalledWith(
      '/config/plugins/configs/workbuddy',
      { enabled: true },
      { cpampV8Namespace: true, cpampRequestScope: scopeA }
    );

    mocks.delete.mockResolvedValueOnce({ status: 'ok', restart_required: false });
    await pluginsApi.deletePlugin('workbuddy', scopeA);
    expect(mocks.delete).toHaveBeenCalledWith('/plugins/workbuddy', {
      cpampV8Namespace: true,
      cpampRequestScope: scopeA,
    });

    // Multi-stage null-clearing patch on v8 must keep scopeA on both GET and PUT
    // even if the active global connection scope switches to scopeB mid-flight.
    let activeScope = scopeA;
    Reflect.set(apiClient, 'getConnectionScope', () => activeScope);
    try {
      mocks.getRaw.mockImplementationOnce(async () => {
        activeScope = scopeB;
        return {
          data: { timeout: 30, secret: 'old-val', enabled: true },
          headers: { etag: '"etag-a"' },
        };
      });
      mocks.put.mockResolvedValueOnce({ status: 'ok' });

      await pluginsApi.patchConfig('workbuddy', { secret: null, mode: 'strict' }, scopeA);
      expect(mocks.getRaw).toHaveBeenCalledWith('/config/plugins/configs/workbuddy', {
        cpampV8Namespace: true,
        cpampRequestScope: scopeA,
      });
      expect(mocks.put).toHaveBeenCalledWith(
        '/config/plugins/configs/workbuddy',
        { timeout: 30, enabled: true, mode: 'strict' },
        {
          cpampV8Namespace: true,
          cpampRequestScope: scopeA,
          headers: { 'If-Match': '"etag-a"' },
        }
      );

      // Implicit capture when requestScope is omitted and v8 falls back to v0 PATCH:
      activeScope = scopeA;
      mocks.getRaw.mockImplementationOnce(async () => {
        activeScope = scopeB;
        throw Object.assign(new Error('Not Found'), { status: 404 });
      });
      mocks.patch.mockResolvedValueOnce({ status: 'ok' });

      await pluginsApi.patchConfig('workbuddy', { secret: null });
      expect(mocks.patch).toHaveBeenLastCalledWith(
        '/plugins/workbuddy/config',
        { secret: null },
        { cpampRequestScope: scopeA }
      );
    } finally {
      Reflect.deleteProperty(apiClient, 'getConnectionScope');
    }
  });
});

describe('Wave 1 plugin normalizers, manifest route detection, and owned providers', () => {
  it('normalizes underscores to hyphens on provider identifiers and parses Wave 1 plugin metadata', () => {
    const list = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'workbuddy',
          effective_enabled: true,
          supports_oauth: true,
          oauth_provider: 'WorkBuddy_CN',
          oauth_providers: ['WorkBuddy_CN', 'WorkBuddy_Global'],
          oauth_provider_entries: [
            {
              identifier: 'WorkBuddy_CN',
              name: 'WorkBuddy CN',
              logo: '/v0/resource/plugins/workbuddy/cn.png',
              logo_dark: '/v0/resource/plugins/workbuddy/cn-dark.png',
              credential_provider: 'workbuddy_main',
              flow: 'browser',
              supports_callback: true,
              region: 'cn-north-1',
              description: 'Mainland login',
              callback_hint: 'Paste callback URL',
              callback_placeholder: 'http://localhost:8080/cb?code=...',
            },
          ],
          credential_provider: 'workbuddy_main',
          credential_providers: ['workbuddy_main', 'workbuddy_alt'],
          quota_provider: 'workbuddy_quota',
          runtime_generation: 3,
          artifact_sha256: 'a'.repeat(64),
          fused: false,
          priority: 15,
          management_routes: [
            { method: 'get', path: ' /v0/management/cpamp-ext/workbuddy/manifest ' },
          ],
        },
      ],
    });

    const plugin = list.plugins[0];
    expect(plugin.oauthProvider).toBe('workbuddy-cn');
    expect(plugin.oauthProviders).toEqual(['workbuddy-cn', 'workbuddy-global']);
    expect(plugin.credentialProvider).toBe('workbuddy-main');
    expect(plugin.credentialProviders).toEqual(['workbuddy-main', 'workbuddy-alt']);
    expect(plugin.quotaProvider).toBe('workbuddy-quota');
    expect(plugin.runtimeGeneration).toBe(3);
    expect(plugin.artifactSha256).toBe('a'.repeat(64));
    expect(plugin.fused).toBe(false);
    expect(plugin.priority).toBe(15);
    expect(plugin.managementRoutes).toEqual([
      { method: 'GET', path: '/v0/management/cpamp-ext/workbuddy/manifest' },
    ]);
    expect(plugin.oauthProviderEntries?.[0]).toEqual({
      identifier: 'workbuddy-cn',
      name: 'WorkBuddy CN',
      logo: '/v0/resource/plugins/workbuddy/cn.png',
      logoDark: '/v0/resource/plugins/workbuddy/cn-dark.png',
      credentialProvider: 'workbuddy-main',
      flow: 'browser',
      supportsCallback: true,
      region: 'cn-north-1',
      description: 'Mainland login',
      callbackHint: 'Paste callback URL',
      callbackPlaceholder: 'http://localhost:8080/cb?code=...',
    });
  });

  it('rejects non-integer runtimeGeneration, non-64-hex artifactSha256, non-finite priority, and non-boolean fused', () => {
    const list = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'bad-types',
          effective_enabled: true,
          runtime_generation: 1.5,
          artifact_sha256: 'bad sha\r\nheader',
          fused: 'yes',
          priority: Number.POSITIVE_INFINITY,
        },
        {
          id: 'short-sha',
          effective_enabled: true,
          runtime_generation: 2,
          artifact_sha256: 'deadbeef01234567',
        },
        {
          id: 'non-hex-sha',
          effective_enabled: true,
          runtime_generation: 2,
          artifact_sha256: 'g'.repeat(64),
        },
        {
          id: 'zero-gen',
          effective_enabled: true,
          runtime_generation: 0,
          fused: true,
          priority: -2,
        },
      ],
    });

    expect(list.plugins[0].runtimeGeneration).toBeUndefined();
    expect(list.plugins[0].artifactSha256).toBeUndefined();
    expect(list.plugins[0].fused).toBeUndefined();
    expect(list.plugins[0].priority).toBeUndefined();
    expect(list.plugins[1].artifactSha256).toBeUndefined();
    expect(list.plugins[2].artifactSha256).toBeUndefined();
    expect(list.plugins[3].runtimeGeneration).toBeUndefined();
    expect(list.plugins[3].fused).toBe(true);
    expect(list.plugins[3].priority).toBe(-2);
  });

  it('safely normalizes store entry locales using null-prototype maps and drops unsafe keys', () => {
    const rawJson = JSON.stringify({
      plugins_enabled: true,
      plugins: [
        {
          id: 'wb-store',
          name: 'WorkBuddy',
          locales: {
            'zh-CN': { name: '工作伙伴 &amp; 助手', description: '简介\u202E' },
            en: { name: 'WorkBuddy', description: 'Official plugin' },
            constructor: { name: 'bad' },
            prototype: { name: 'bad' },
            'not a locale': { name: 'bad' },
          },
        },
      ],
    });
    const parsedPayload = JSON.parse(rawJson, (key, value) =>
      key === '__proto__' ? undefined : value
    ) as Record<string, unknown>;
    // Add explicit __proto__ property onto a nested map to verify runtime guard.
    const storeItem = (parsedPayload.plugins as Array<Record<string, unknown>>)[0];
    Object.defineProperty(storeItem.locales as object, '__proto__', {
      value: { name: 'proto-bad' },
      enumerable: true,
      configurable: true,
    });

    const normalized = normalizePluginStoreList(parsedPayload);
    const locales = normalized.plugins[0].locales;
    expect(locales).toBeDefined();
    expect(Object.getPrototypeOf(locales)).toBeNull();
    expect(Object.keys(locales!)).toEqual(['zh-CN', 'en']);
    expect(locales!['zh-CN']).toEqual({ name: '工作伙伴 & 助手', description: '简介' });
    expect(locales!.en).toEqual({ name: 'WorkBuddy', description: 'Official plugin' });
  });

  it('detects declared manifest routes only when active, non-fused, valid id/generation, and exact route match', () => {
    const basePlugin = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'workbuddy',
          effective_enabled: true,
          fused: false,
          runtime_generation: 2,
          management_routes: [{ method: 'GET', path: '/v0/management/cpamp-ext/workbuddy/manifest' }],
        },
      ],
    }).plugins[0];

    expect(hasDeclaredExtensionManifestRoute(basePlugin)).toBe(true);
    expect(
      hasDeclaredExtensionManifestRoute({
        ...basePlugin,
        managementRoutes: [{ method: 'GET', path: '/cpamp-ext/workbuddy/manifest' }],
      })
    ).toBe(false);
    expect(
      hasDeclaredExtensionManifestRoute({
        ...basePlugin,
        managementRoutes: [{ method: 'GET', path: '/v0/management/cpamp-ext/workbuddy/manifest/' }],
      })
    ).toBe(false);
    expect(
      hasDeclaredExtensionManifestRoute({
        ...basePlugin,
        managementRoutes: [{ method: 'get', path: '/v0/management/cpamp-ext/workbuddy/manifest' }],
      })
    ).toBe(false);
    expect(hasDeclaredExtensionManifestRoute({ ...basePlugin, effectiveEnabled: false })).toBe(
      false
    );
    expect(hasDeclaredExtensionManifestRoute({ ...basePlugin, fused: true })).toBe(false);
    expect(hasDeclaredExtensionManifestRoute({ ...basePlugin, runtimeGeneration: 0 })).toBe(false);
    expect(
      hasDeclaredExtensionManifestRoute({
        ...basePlugin,
        managementRoutes: [{ method: 'POST', path: '/v0/management/cpamp-ext/workbuddy/manifest' }],
      })
    ).toBe(false);
    expect(
      hasDeclaredExtensionManifestRoute({
        ...basePlugin,
        managementRoutes: [{ method: 'GET', path: '/v0/management/cpamp-ext/other/manifest' }],
      })
    ).toBe(false);
  });

  it('collects server-owned providers while excluding reserved built-in providers', () => {
    const plugin = normalizePluginList({
      plugins_enabled: true,
      plugins: [
        {
          id: 'hybrid',
          effective_enabled: true,
          supports_oauth: true,
          oauth_provider: 'codex',
          oauth_providers: ['wb_cn', 'gemini_cli', 'wb_global'],
          oauth_provider_entries: [
            { identifier: 'wb_cn' },
            { identifier: 'x_ai' },
            { identifier: 'wb_extra' },
          ],
          quota_provider: 'wb_quota',
          credential_provider: 'anthropic',
          credential_providers: ['wb_cred', 'kimi_ai'],
        },
      ],
    }).plugins[0];

    expect(getPluginServerOwnedProviders(plugin)).toEqual([
      'wb-cn',
      'wb-global',
      'wb-extra',
      'wb-quota',
      'wb-cred',
    ]);
  });
});

describe('CPAMP Plugins Store projections', () => {
  it('normalizes source, source-error, and entry CPAMP fields in snake and camel case', () => {
    const snake = normalizePluginStoreList({
      sources: [
        {
          id: 'cpamp',
          name: 'CPAMP Plugins Store',
          url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          is_cpamp: true,
        },
        { id: 'official', name: 'official', url: 'https://example.test/registry.json' },
      ],
      source_errors: [
        {
          source_id: 'cpamp',
          source_name: 'CPAMP Plugins Store',
          source_url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          message: 'timeout',
          is_cpamp: true,
        },
      ],
      plugins: [
        {
          store_id: 'cpamp:demo',
          source_id: 'cpamp',
          source_name: 'CPAMP Plugins Store',
          source_url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          id: 'demo',
          name: 'Demo',
          repository: 'https://github.com/cpamp-hq/demo',
          is_cpamp: true,
          is_cpamp_repository: true,
          cpamp_adaptation: {
            tier: 'native',
            capabilities: ['native-kit', 'host-bridge-v1', 'drawer-tabs', 'oauth-grid', ''],
            verified_version: '1.2.0',
            min_cpamp_version: '2.0.0-rc.1',
            min_cpa_version: '8.1.29',
            verified_at: '2026-12-21',
            notes: 'Verified by CPAMP',
          },
        },
      ],
    });

    const camel = normalizePluginStoreList({
      sources: [
        {
          id: 'cpamp',
          name: 'CPAMP Plugins Store',
          url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
          isCpamp: true,
        },
      ],
      sourceErrors: [
        {
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
          message: 'timeout',
          isCpamp: true,
        },
      ],
      plugins: [
        {
          storeId: 'cpamp:demo',
          sourceId: 'cpamp',
          sourceName: 'CPAMP Plugins Store',
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/official.json',
          id: 'demo',
          name: 'Demo',
          repository: 'https://github.com/cpamp-hq/demo',
          isCpamp: true,
          isCpampRepository: true,
          cpampAdaptation: {
            tier: 'compatible',
            capabilities: ['manifest-v1'],
            verifiedVersion: '1.0.0',
            minCpampVersion: '2.0.0-rc.1',
            minCpaVersion: '8.1.29',
            verifiedAt: '2026-12-21',
          },
        },
      ],
    });

    expect(snake.sources[0]).toMatchObject({ isCpamp: true });
    expect(snake.sources[1]?.isCpamp).toBeUndefined();
    expect(snake.sourceErrors[0]).toMatchObject({ isCpamp: true });
    expect(snake.plugins[0]).toMatchObject({
      isCpamp: true,
      isCpampRepository: true,
      cpampAdaptation: {
        tier: 'native',
        capabilities: ['native-kit', 'host-bridge-v1', 'drawer-tabs', 'oauth-grid'],
        verifiedVersion: '1.2.0',
        minCpampVersion: '2.0.0-rc.1',
        minCpaVersion: '8.1.29',
        verifiedAt: '2026-12-21',
        notes: 'Verified by CPAMP',
      },
    });
    expect(camel.sources[0]).toMatchObject({ isCpamp: true });
    expect(camel.sourceErrors[0]).toMatchObject({ isCpamp: true });
    expect(camel.plugins[0]).toMatchObject({
      isCpamp: true,
      isCpampRepository: true,
      cpampAdaptation: {
        tier: 'compatible',
        capabilities: ['manifest-v1'],
        verifiedVersion: '1.0.0',
      },
    });
  });

  it('rejects adaptation objects with unknown tiers or malformed shapes', () => {
    const store = normalizePluginStoreList({
      plugins: [
        {
          id: 'demo',
          cpamp_adaptation: { tier: 'trusted', capabilities: ['native-kit'] },
        },
        {
          id: 'demo-2',
          cpamp_adaptation: 'native',
        },
      ],
    });
    expect(store.plugins[0]?.cpampAdaptation).toBeUndefined();
    expect(store.plugins[1]?.cpampAdaptation).toBeUndefined();
  });

  it('normalizes plugin store source status responses', () => {
    expect(
      normalizePluginStoreSourceStatus({
        mode: 'managed',
        managed: true,
        editable: true,
        preference: true,
        configured: true,
        source_url: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
        source_name: 'CPAMP Plugins Store',
        reason: '',
      })
    ).toEqual({
      mode: 'managed',
      managed: true,
      editable: true,
      preference: true,
      configured: true,
      sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
      sourceName: 'CPAMP Plugins Store',
    });
    expect(normalizePluginStoreSourceStatus({ mode: '' })).toBeNull();
    expect(normalizePluginStoreSourceStatus(null)).toBeNull();
  });

  it('normalizes plugin store logo_token to a strict 32-hex logoToken and ignores malformed values', () => {
    const validToken = '0123456789abcdef0123456789abcdef';
    const store = normalizePluginStoreList({
      plugins: [
        { id: 'snake', logo_token: `  ${validToken.toUpperCase()}  ` },
        { id: 'camel', logoToken: validToken },
        { id: 'short', logo_token: 'abc123' },
        { id: 'long', logo_token: `${validToken}0` },
        { id: 'nonhex', logo_token: 'zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz' },
        { id: 'object', logo_token: { value: validToken } },
        { id: 'missing' },
        { id: 'blank', logo_token: '   ' },
      ],
    });

    expect(store.plugins[0]?.logoToken).toBe(validToken);
    expect(store.plugins[1]?.logoToken).toBe(validToken);
    for (const entry of store.plugins.slice(2)) {
      expect(entry.logoToken).toBeUndefined();
    }
  });
});

describe('pluginStoreApi CPAMP store source control', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('derives the canonical Full Web store-source URL only for a manager_embedded session', () => {
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('/console/api/v2/plugins/store-source');
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        {
          apiBase: 'http://host/api/v2/cpamp',
          managementKey: 'k',
        },
        'manager_embedded'
      )
    ).toBe('http://host/api/v2/plugins/store-source');
    // Empty or non-canonical apiBase yields no URL even in a manager_embedded session.
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        { apiBase: '', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        { apiBase: 'https://cpa.test', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    // Any other session mode never derives the Full Web control URL.
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'external_panel'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl(
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        ''
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveCpampSourceStatusUrl({
        apiBase: '/console/api/v2/cpamp',
        managementKey: 'k',
      })
    ).toBe('');
  });

  it('returns null without a network request when the apiBase is not the canonical namespace', async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);

    // Panel Lite's direct CPA scope must never reach the Full Web endpoint.
    await expect(
      pluginStoreApi.getCpampSourceStatus(
        { apiBase: 'https://cpa.test', managementKey: 'key' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('makes zero requests for an external_panel or empty sessionMode even with a canonical apiBase', async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);

    const scope = { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' };
    await expect(
      pluginStoreApi.getCpampSourceStatus(scope, { sessionMode: 'external_panel' })
    ).resolves.toBeNull();
    await expect(pluginStoreApi.getCpampSourceStatus(scope, { sessionMode: '' })).resolves.toBeNull();
    await expect(pluginStoreApi.getCpampSourceStatus(scope)).resolves.toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();

    await expect(
      pluginStoreApi.setCpampSourceEnabled(true, scope, { sessionMode: 'external_panel' })
    ).rejects.toThrow();
    await expect(
      pluginStoreApi.setCpampSourceEnabled(true, scope, { sessionMode: '' })
    ).rejects.toThrow();
    await expect(pluginStoreApi.setCpampSourceEnabled(true, scope)).rejects.toThrow();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('fetches the status with bearer auth and no-store cache and treats 404/405 as null', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            mode: 'managed',
            managed: true,
            editable: true,
            preference: true,
            configured: true,
            sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
            sourceName: 'CPAMP Plugins Store',
            reason: '',
          }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        )
      )
      .mockResolvedValueOnce(new Response('', { status: 404 }))
      .mockResolvedValueOnce(new Response('', { status: 405 }));
    vi.stubGlobal('fetch', fetchMock);

    const scope = { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' };
    const status = await pluginStoreApi.getCpampSourceStatus(scope, {
      sessionMode: 'manager_embedded',
    });
    expect(status).toMatchObject({
      mode: 'managed',
      managed: true,
      editable: true,
      configured: true,
    });
    expect(fetchMock.mock.calls[0]?.[0]).toBe('/console/api/v2/plugins/store-source');
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
      method: 'GET',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: {
        Accept: 'application/json',
        Authorization: 'Bearer secret',
      },
    });
    await expect(
      pluginStoreApi.getCpampSourceStatus(scope, { sessionMode: 'manager_embedded' })
    ).resolves.toBeNull();
    await expect(
      pluginStoreApi.getCpampSourceStatus(scope, { sessionMode: 'manager_embedded' })
    ).resolves.toBeNull();
  });

  it('PUTs an exact enabled boolean body and returns the updated status', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          mode: 'external',
          managed: false,
          editable: true,
          preference: false,
          configured: false,
          sourceUrl: 'https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json',
          sourceName: 'CPAMP Plugins Store',
        }),
        { status: 200, headers: { 'content-type': 'application/json' } }
      )
    );
    vi.stubGlobal('fetch', fetchMock);

    const status = await pluginStoreApi.setCpampSourceEnabled(
      false,
      {
        apiBase: 'http://host/api/v2/cpamp',
        managementKey: 'secret',
      },
      { sessionMode: 'manager_embedded' }
    );
    expect(status).toMatchObject({ mode: 'external', configured: false });
    expect(fetchMock.mock.calls[0]?.[0]).toBe('http://host/api/v2/plugins/store-source');
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
      method: 'PUT',
      credentials: 'same-origin',
      cache: 'no-store',
      body: JSON.stringify({ enabled: false }),
    });
  });

  it('surfaces HTTP failures with the response status attached', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('', { status: 409 }));
    vi.stubGlobal('fetch', fetchMock);

    await expect(
      pluginStoreApi.setCpampSourceEnabled(
        true,
        {
          apiBase: '/console/api/v2/cpamp',
          managementKey: 'secret',
        },
        { sessionMode: 'manager_embedded' }
      )
    ).rejects.toMatchObject({ status: 409 });
  });

  it('parses a bounded structured 409 error body into the thrown error', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          code: 'external_cpa_version_unsupported',
          field: 'plugins.store-sources',
          message: 'External CPA must be upgraded before the store source can change',
        }),
        { status: 409, headers: { 'content-type': 'application/json' } }
      )
    );
    vi.stubGlobal('fetch', fetchMock);

    const failure = await pluginStoreApi
      .setCpampSourceEnabled(
        true,
        {
          apiBase: '/console/api/v2/cpamp',
          managementKey: 'secret',
        },
        { sessionMode: 'manager_embedded' }
      )
      .then(
        () => null,
        (error: unknown) => error
      );
    expect(failure).toBeInstanceOf(Error);
    expect(failure).toMatchObject({
      status: 409,
      code: 'external_cpa_version_unsupported',
      message: 'External CPA must be upgraded before the store source can change',
      details: {
        code: 'external_cpa_version_unsupported',
        field: 'plugins.store-sources',
        message: 'External CPA must be upgraded before the store source can change',
      },
    });
  });

  it('fails closed when the PUT returns 2xx with an unparseable status payload', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ unexpected: true }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      })
    );
    vi.stubGlobal('fetch', fetchMock);

    await expect(
      pluginStoreApi.setCpampSourceEnabled(
        false,
        {
          apiBase: '/console/api/v2/cpamp',
          managementKey: 'secret',
        },
        { sessionMode: 'manager_embedded' }
      )
    ).rejects.toThrow();
  });

  it('rejects a PUT when no canonical endpoint can be derived', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('', { status: 200 }));
    vi.stubGlobal('fetch', fetchMock);

    await expect(
      pluginStoreApi.setCpampSourceEnabled(
        true,
        { apiBase: 'https://cpa.test', managementKey: 'secret' },
        { sessionMode: 'manager_embedded' }
      )
    ).rejects.toThrow();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe('pluginStoreApi store logo proxy', () => {
  const TOKEN = '0123456789abcdef0123456789abcdef';

  const imageResponse = (bytes: Uint8Array | string, contentType: string, status = 200) =>
    new Response(
      typeof bytes === 'string' ? bytes : new Blob([bytes.buffer as ArrayBuffer]),
      {
        status,
        headers: { 'content-type': contentType },
      }
    );

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('derives the canonical store-logo URL only for manager_embedded with a valid token and namespace', () => {
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe(`/console/api/v2/plugins/store-logo/${TOKEN}`);
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: 'http://host/api/v2/cpamp', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe(`http://host/api/v2/plugins/store-logo/${TOKEN}`);
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: 'http://host/api/v2/CPAMP/', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe(`http://host/api/v2/plugins/store-logo/${TOKEN}`);
    // Non-canonical apiBase yields no URL even in a manager_embedded session.
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: 'https://cpa.test', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: '', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    // Malformed tokens yield no URL regardless of session.
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        'not-a-token',
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN.toUpperCase(),
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'manager_embedded'
      )
    ).toBe('');
    // Any other session mode never derives the Full Web URL.
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        'external_panel'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: 'https://cpa.test', managementKey: 'k' },
        'direct'
      )
    ).toBe('');
    expect(
      pluginStoreApi.resolveStoreLogoUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'k' },
        ''
      )
    ).toBe('');
  });

  it('returns null without a network request when the URL cannot be derived', async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);

    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: 'https://cpa.test', managementKey: 'key' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'key' },
        { sessionMode: 'external_panel' }
      )
    ).resolves.toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('fetches a verified SVG logo with bearer auth and returns a base64 data URL', async () => {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>';
    const fetchMock = vi
      .fn()
      .mockResolvedValue(imageResponse(svg, 'image/svg+xml; charset=utf-8'));
    vi.stubGlobal('fetch', fetchMock);

    const scope = { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' };
    const dataUrl = await pluginStoreApi.fetchStoreLogoDataUrl(TOKEN, scope, {
      sessionMode: 'manager_embedded',
    });
    expect(dataUrl).toBe(`data:image/svg+xml;base64,${btoa(svg)}`);
    expect(fetchMock.mock.calls[0]?.[0]).toBe(
      `/console/api/v2/plugins/store-logo/${TOKEN}`
    );
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
      method: 'GET',
      credentials: 'same-origin',
      cache: 'default',
      redirect: 'error',
      headers: {
        Authorization: 'Bearer secret',
      },
    });
  });

  it('returns a PNG data URL for allowed binary image responses', async () => {
    const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    const fetchMock = vi.fn().mockResolvedValue(imageResponse(png, 'image/png'));
    vi.stubGlobal('fetch', fetchMock);

    const dataUrl = await pluginStoreApi.fetchStoreLogoDataUrl(
      TOKEN,
      { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' },
      { sessionMode: 'manager_embedded' }
    );
    expect(dataUrl).toBe(`data:image/png;base64,${btoa(String.fromCharCode(...png))}`);
  });

  it('rejects disallowed content types', async () => {
    for (const contentType of ['text/html', 'application/json', 'image/bmp', '']) {
      const fetchMock = vi
        .fn()
        .mockResolvedValue(imageResponse('<html>nope</html>', contentType));
      vi.stubGlobal('fetch', fetchMock);
      await expect(
        pluginStoreApi.fetchStoreLogoDataUrl(
          TOKEN,
          { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' },
          { sessionMode: 'manager_embedded' }
        )
      ).resolves.toBeNull();
    }
  });

  it('rejects oversized payloads declared by content-length and by the streamed body', async () => {
    const oversized = new Uint8Array(256 * 1024 + 1);
    const declaredFetch = vi.fn().mockResolvedValue(
      new Response(oversized, {
        status: 200,
        headers: { 'content-type': 'image/png', 'content-length': String(oversized.byteLength) },
      })
    );
    vi.stubGlobal('fetch', declaredFetch);
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();

    const streamedFetch = vi.fn().mockResolvedValue(
      new Response(oversized, {
        status: 200,
        headers: { 'content-type': 'image/png' },
      })
    );
    vi.stubGlobal('fetch', streamedFetch);
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();
  });

  it('rejects an empty body, non-OK status, redirect, and invalid credentials', async () => {
    const scope = { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' };

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(imageResponse('', 'image/png'))
    );
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(TOKEN, scope, { sessionMode: 'manager_embedded' })
    ).resolves.toBeNull();

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(imageResponse('x', 'image/png', 404))
    );
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(TOKEN, scope, { sessionMode: 'manager_embedded' })
    ).resolves.toBeNull();

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(null, { status: 302, headers: { location: 'https://evil.test/x.png' } })
      )
    );
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(TOKEN, scope, { sessionMode: 'manager_embedded' })
    ).resolves.toBeNull();

    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: 'bad\u0000key' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();
    await expect(
      pluginStoreApi.fetchStoreLogoDataUrl(
        TOKEN,
        { apiBase: '/console/api/v2/cpamp', managementKey: '' },
        { sessionMode: 'manager_embedded' }
      )
    ).resolves.toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
