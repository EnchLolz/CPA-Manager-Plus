import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient } from './client';
import { parsePluginExtensionManifest, pluginsApi } from './plugins';
import type { PluginListEntry } from '@/types';

const VALID_SHA256 = 'deadbeef'.repeat(8);

const makePlugin = (overrides: Partial<PluginListEntry> = {}): PluginListEntry => ({
  id: 'workbuddy',
  oauthProvider: 'wb-cn',
  oauthProviders: ['wb-cn'],
  oauthProviderEntries: [{ identifier: 'wb-cn', name: 'WB CN' }],
  credentialProvider: 'wb-cred',
  quotaProvider: 'wb-quota',
  path: '/plugins/workbuddy',
  configured: true,
  registered: true,
  enabled: true,
  effectiveEnabled: true,
  supportsOAuth: true,
  logo: '/v0/resource/plugins/workbuddy/logo.png',
  configFields: [],
  menus: [],
  metadata: {
    name: 'WorkBuddy',
    version: '1.0.0',
    author: 'Tester',
    githubRepository: '',
    logo: '/v0/resource/plugins/workbuddy/logo.png',
    configFields: [],
  },
  runtimeGeneration: 4,
  artifactSha256: VALID_SHA256,
  fused: false,
  priority: 10,
  managementRoutes: [{ method: 'GET', path: '/v0/management/cpamp-ext/workbuddy/manifest' }],
  ...overrides,
});

const createStreamResponse = (
  chunks: Uint8Array[],
  init: { status?: number; headers?: Record<string, string>; redirected?: boolean } = {}
): Response => {
  let index = 0;
  const reader = {
    read: vi.fn(async () => {
      if (index < chunks.length) {
        const value = chunks[index];
        index += 1;
        return { done: false, value };
      }
      return { done: true, value: undefined };
    }),
    cancel: vi.fn(async () => {}),
    releaseLock: vi.fn(),
  };
  return {
    ok: (init.status ?? 200) >= 200 && (init.status ?? 200) < 300,
    status: init.status ?? 200,
    redirected: init.redirected ?? false,
    headers: new Headers(init.headers ?? { 'content-type': 'application/json; charset=utf-8' }),
    body: {
      getReader: () => reader,
      cancel: vi.fn(async () => {}),
    },
  } as unknown as Response;
};

describe('parsePluginExtensionManifest', () => {
  it('parses valid schemaVersion 1 manifests, normalizes owned providers, and preserves single-pass plain text', () => {
    const plugin = makePlugin();
    const raw = JSON.stringify({
      schemaVersion: 1,
      ui: { nativeKit: true, shell: 'contained' },
      locales: {
        'zh-CN': { name: '工作伙伴 &amp;amp; 扩展', description: '安全文本\u202E' },
        en: { name: 'WorkBuddy &amp; Ext', description: 'Official integration' },
      },
      providers: {
        wb_cn: {
          name: 'WB &amp;lt;CN&amp;gt;',
          locales: {
            'zh-CN': { name: '中国区', description: '国内节点' },
          },
          logo: '/v0/resource/plugins/workbuddy/cn.png',
          logoDark: 'data:image/png;base64,AAAA',
          oauth: {
            flow: 'browser',
            region: 'ap-shanghai',
            supportsCallback: true,
            description: { en: 'Login via browser', 'zh-CN': '浏览器登录' },
            callbackHint: 'Paste redirect URL',
            callbackPlaceholder: 'http://localhost:3000/callback',
          },
        },
        codex: { name: 'Reserved Override' },
        'other-plugin': { name: 'Unowned Provider' },
      },
      drawerTabs: [
        {
          id: 'usage-tab',
          target: 'account-detail',
          providers: ['wb_cn', 'codex', 'unowned'],
          label: { en: 'Usage Details', 'zh-CN': '用量明细' },
          entry: '/v0/resource/plugins/workbuddy/tabs/usage.html',
          order: 2,
        },
      ],
    });

    const manifest = parsePluginExtensionManifest(plugin, raw);
    expect(manifest).not.toBeNull();
    expect(manifest?.schemaVersion).toBe(1);
    expect(manifest?.ui).toEqual({ nativeKit: true, shell: 'contained' });
    expect(manifest?.locales?.['zh-CN']).toEqual({
      name: '工作伙伴 &amp; 扩展',
      description: '安全文本',
    });
    expect(Object.keys(manifest?.providers ?? {})).toEqual(['wb-cn']);
    expect(manifest?.providers?.['wb-cn']).toEqual({
      name: 'WB &lt;CN&gt;',
      locales: { 'zh-CN': { name: '中国区', description: '国内节点' } },
      logo: '/v0/resource/plugins/workbuddy/cn.png',
      logoDark: 'data:image/png;base64,AAAA',
      oauth: {
        flow: 'browser',
        region: 'ap-shanghai',
        supportsCallback: true,
        description: { en: 'Login via browser', 'zh-CN': '浏览器登录' },
        callbackHint: 'Paste redirect URL',
        callbackPlaceholder: 'http://localhost:3000/callback',
      },
    });
    expect(manifest?.drawerTabs).toEqual([
      {
        id: 'usage-tab',
        target: 'account-detail',
        providers: ['wb-cn'],
        label: { en: 'Usage Details', 'zh-CN': '用量明细' },
        entry: '/v0/resource/plugins/workbuddy/tabs/usage.html',
        order: 2,
      },
    ]);
  });

  it('fails closed on invalid schemaVersion, malformed JSON, excessive nesting depth, or excessive key count', () => {
    const plugin = makePlugin();
    expect(parsePluginExtensionManifest(plugin, '')).toBeNull();
    expect(parsePluginExtensionManifest(plugin, '{bad json')).toBeNull();
    expect(parsePluginExtensionManifest(plugin, '[]')).toBeNull();
    expect(parsePluginExtensionManifest(plugin, JSON.stringify({ schemaVersion: 2 }))).toBeNull();
    expect(parsePluginExtensionManifest(plugin, JSON.stringify({ schemaVersion: '1' }))).toBeNull();

    // Depth 13 exceeds limit of 12.
    let deep: Record<string, unknown> = { leaf: 1 };
    for (let i = 0; i < 12; i += 1) {
      deep = { nested: deep };
    }
    expect(
      parsePluginExtensionManifest(plugin, JSON.stringify({ schemaVersion: 1, extra: deep }))
    ).toBeNull();

    // Over 512 object keys exceeds limit.
    const manyKeys: Record<string, string> = {};
    for (let i = 0; i < 520; i += 1) {
      manyKeys[`k${i}`] = 'v';
    }
    expect(
      parsePluginExtensionManifest(plugin, JSON.stringify({ schemaVersion: 1, extra: manyKeys }))
    ).toBeNull();
  });

  it('strips prototype keys and untrusted image or drawerTab targets', () => {
    const plugin = makePlugin();
    const raw =
      '{"schemaVersion":1,"__proto__":{"polluted":"yes"},"locales":{"__proto__":{"name":"x"},"constructor":{"name":"x"},"prototype":{"name":"x"},"en":{"name":"OK"}},"providers":{"wb-cn":{"logo":"data:image/svg+xml;base64,PHN2Zy8+","logoDark":"https://evil.test/a.png","oauth":{"flow":"implicit","region":"' +
      'r'.repeat(40) +
      '","description":"' +
      'd'.repeat(260) +
      '"}}},"drawerTabs":[{"id":"bad-target","target":"sidebar","entry":"/v0/resource/plugins/workbuddy/a.html","label":"A"},{"id":"BadUpper","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/a.html","label":"B"},{"id":"cross-plugin","target":"account-detail","entry":"/v0/resource/plugins/other/a.html","label":"C"},{"id":"query-entry","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/a.html?x=1","label":"D"},{"id":"unowned-prov","target":"account-detail","providers":["codex","other"],"entry":"/v0/resource/plugins/workbuddy/a.html","label":"E"},{"id":"tab-1","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/t1.html","label":"' +
      'L'.repeat(40) +
      '","order":"not-a-number"},{"id":"tab-1","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/dup.html","label":"Dup"},{"id":"tab-2","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/t2.html","label":"Two","order":2},{"id":"tab-3","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/t3.html","label":"Three","order":3},{"id":"tab-4","target":"account-detail","entry":"/v0/resource/plugins/workbuddy/t4.html","label":"Four","order":4}]}';

    const manifest = parsePluginExtensionManifest(plugin, raw);
    expect((Object.prototype as Record<string, unknown>).polluted).toBeUndefined();
    expect(manifest).not.toBeNull();
    expect(Object.keys(manifest?.locales ?? {})).toEqual(['en']);
    expect(manifest?.providers?.['wb-cn']?.logo).toBeUndefined();
    expect(manifest?.providers?.['wb-cn']?.logoDark).toBeUndefined();
    expect(manifest?.providers?.['wb-cn']?.oauth?.flow).toBeUndefined();
    expect(manifest?.providers?.['wb-cn']?.oauth?.region).toBe('r'.repeat(32));
    expect(manifest?.providers?.['wb-cn']?.oauth?.description).toBe('d'.repeat(240));

    // Only first 3 valid unique tabs remain; invalid targets, entries, duplicates, and unowned providers are dropped.
    expect(manifest?.drawerTabs?.map((t) => t.id)).toEqual(['tab-1', 'tab-2', 'tab-3']);
    expect(manifest?.drawerTabs?.[0].label).toBe('L'.repeat(32));
    expect(manifest?.drawerTabs?.[0].order).toBe(0);
    expect(manifest?.drawerTabs?.[0].providers).toEqual(['wb-cn', 'wb-quota', 'wb-cred']);
  });
});

describe('pluginsApi.getExtensionManifest', () => {
  beforeEach(() => {
    vi.stubGlobal('window', { location: { origin: 'https://panel.example.test' } });
    vi.stubGlobal('document', { querySelector: () => null });
    apiClient.setConfig({
      apiBase: 'https://cpa.example.test',
      managementKey: 'mgmt-secret-key',
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
    apiClient.setConfig({ apiBase: '', managementKey: '' });
  });

  it('returns absent with zero HTTP requests when plugin does not declare a valid manifest route', async () => {
    const fetchSpy = vi.fn();
    vi.stubGlobal('fetch', fetchSpy);

    expect(
      await pluginsApi.getExtensionManifest(makePlugin({ managementRoutes: [] }))
    ).toEqual({ status: 'absent' });
    expect(
      await pluginsApi.getExtensionManifest(
        makePlugin({
          managementRoutes: [{ method: 'GET', path: '/cpamp-ext/workbuddy/manifest' }],
        })
      )
    ).toEqual({ status: 'absent' });
    expect(
      await pluginsApi.getExtensionManifest(
        makePlugin({
          managementRoutes: [
            { method: 'GET', path: '/v0/management/cpamp-ext/workbuddy/manifest/' },
          ],
        })
      )
    ).toEqual({ status: 'absent' });
    expect(
      await pluginsApi.getExtensionManifest(makePlugin({ fused: true }))
    ).toEqual({ status: 'absent' });
    expect(
      await pluginsApi.getExtensionManifest(makePlugin({ effectiveEnabled: false }))
    ).toEqual({ status: 'absent' });
    expect(
      await pluginsApi.getExtensionManifest(makePlugin({ runtimeGeneration: undefined }))
    ).toEqual({ status: 'absent' });
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('sends native fetch with Bearer header, generation/sha headers, and omit credentials for cross-origin standalone base', async () => {
    const manifestJson = JSON.stringify({ schemaVersion: 1, ui: { nativeKit: true } });
    const fetchSpy = vi.fn(async () =>
      createStreamResponse([new TextEncoder().encode(manifestJson)])
    );
    vi.stubGlobal('fetch', fetchSpy);

    const res = await pluginsApi.getExtensionManifest(makePlugin());
    expect(res).toEqual({
      status: 'ok',
      manifest: { schemaVersion: 1, ui: { nativeKit: true } },
    });
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe(
      'https://cpa.example.test/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest'
    );
    expect(init.method).toBe('GET');
    expect(init.credentials).toBe('omit');
    expect(init.redirect).toBe('error');
    expect(init.headers).toEqual({
      Accept: 'application/json',
      'X-CPA-Plugin-Generation': '4',
      'X-CPA-Plugin-SHA256': VALID_SHA256,
      Authorization: 'Bearer mgmt-secret-key',
    });
  });

  it('omits X-CPA-Plugin-SHA256 header when artifactSha256 is not a 64-character hex digest', async () => {
    const fetchSpy = vi.fn(async (_url: string, _init?: RequestInit) =>
      createStreamResponse([new TextEncoder().encode('{"schemaVersion":1}')])
    );
    vi.stubGlobal('fetch', fetchSpy);

    for (const invalidSha of ['deadbeef01234567', 'a'.repeat(63), 'a'.repeat(65), 'z'.repeat(64)]) {
      const res = await pluginsApi.getExtensionManifest(
        makePlugin({ artifactSha256: invalidSha })
      );
      expect(res.status).toBe('ok');
      const lastCall = fetchSpy.mock.calls[fetchSpy.mock.calls.length - 1];
      const headers = lastCall?.[1]?.headers as Record<string, string> | undefined;
      expect(headers?.['X-CPA-Plugin-SHA256']).toBeUndefined();
    }
  });

  it('uses same-origin credentials on Full Web edge-auth base when meta opt-in is enabled', async () => {
    vi.stubGlobal('document', {
      querySelector: (selector: string) =>
        selector === 'meta[name="cpamp-edge-auth-same-origin-cookies"]'
          ? { getAttribute: () => 'true' }
          : null,
    });
    apiClient.setConfig({
      apiBase: 'https://panel.example.test/api/v2/cpamp',
      managementKey: '',
    });
    const fetchSpy = vi.fn(async () =>
      createStreamResponse([new TextEncoder().encode('{"schemaVersion":1}')])
    );
    vi.stubGlobal('fetch', fetchSpy);

    const res = await pluginsApi.getExtensionManifest(makePlugin({ artifactSha256: undefined }));
    expect(res.status).toBe('ok');
    const [url, init] = fetchSpy.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe(
      'https://panel.example.test/api/v2/cpamp/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest'
    );
    expect(init.credentials).toBe('same-origin');
    expect((init.headers as Record<string, string>).Authorization).toBeUndefined();
    expect((init.headers as Record<string, string>)['X-CPA-Plugin-SHA256']).toBeUndefined();
  });

  it('handles 401/403 unauthorized, 409 mismatch, 404/405 absent, redirect, and 500 error', async () => {
    const unauth401 = createStreamResponse([new TextEncoder().encode('denied')], {
      status: 401,
      headers: { 'content-type': 'text/plain' },
    });
    const unauth403 = createStreamResponse([], {
      status: 403,
      headers: {},
    });
    const fetchSpy = vi
      .fn()
      .mockResolvedValueOnce(unauth401)
      .mockResolvedValueOnce(unauth403)
      .mockResolvedValueOnce(
        createStreamResponse(
          [new TextEncoder().encode('{"error":"plugin_generation_mismatch"}')],
          { status: 409 }
        )
      )
      .mockResolvedValueOnce(
        createStreamResponse(
          [new TextEncoder().encode('{"code":"plugin_artifact_mismatch"}')],
          { status: 409 }
        )
      )
      .mockResolvedValueOnce(
        createStreamResponse([new TextEncoder().encode('{"error":"other_conflict"}')], {
          status: 409,
        })
      )
      .mockResolvedValueOnce(createStreamResponse([], { status: 404 }))
      .mockResolvedValueOnce(createStreamResponse([], { status: 405 }))
      .mockResolvedValueOnce(createStreamResponse([], { status: 302, redirected: true }))
      .mockResolvedValueOnce(createStreamResponse([], { status: 500 }));
    vi.stubGlobal('fetch', fetchSpy);

    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({
      status: 'unauthorized',
      httpStatus: 401,
    });
    expect(unauth401.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({
      status: 'unauthorized',
      httpStatus: 403,
    });
    expect(unauth403.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({
      status: 'generation_mismatch',
    });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({
      status: 'generation_mismatch',
    });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'absent' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'absent' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
  });

  it('requires strict application/json Content-Type on 200 and 409 responses and enforces 64 KiB body cap', async () => {
    const missingCtResp = createStreamResponse([new TextEncoder().encode('{"schemaVersion":1}')], {
      headers: {},
    });
    const emptyMediaTypeResp = createStreamResponse(
      [new TextEncoder().encode('{"schemaVersion":1}')],
      {
        headers: { 'content-type': '; charset=utf-8' },
      }
    );
    const conflictMissingCtResp = createStreamResponse(
      [new TextEncoder().encode('{"error":"plugin_generation_mismatch"}')],
      {
        status: 409,
        headers: {},
      }
    );
    const conflictEmptyMediaTypeResp = createStreamResponse(
      [new TextEncoder().encode('{"error":"plugin_generation_mismatch"}')],
      {
        status: 409,
        headers: { 'content-type': '; charset=utf-8' },
      }
    );
    const htmlResp = createStreamResponse([new TextEncoder().encode('<html></html>')], {
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
    const octetResp = createStreamResponse([new TextEncoder().encode('{"schemaVersion":1}')], {
      headers: { 'content-type': 'application/octet-stream' },
    });
    const declaredLargeResp = createStreamResponse([new TextEncoder().encode('{"schemaVersion":1}')], {
      headers: { 'content-type': 'application/json', 'content-length': '65537' },
    });

    const chunk1 = new Uint8Array(40000).fill(0x20);
    const chunk2 = new Uint8Array(30000).fill(0x20);
    const spyReader = {
      read: vi
        .fn()
        .mockResolvedValueOnce({ done: false, value: chunk1 })
        .mockResolvedValueOnce({ done: false, value: chunk2 }),
      cancel: vi.fn(async () => {}),
      releaseLock: vi.fn(),
    };
    const overflowResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json' }),
      body: {
        getReader: () => spyReader,
        cancel: vi.fn(async () => {}),
      },
    } as unknown as Response;

    const nonStreamingDeclaredLargeArrayBuffer = vi.fn(async () => new Uint8Array(16).buffer);
    const nonStreamingDeclaredLargeResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json', 'content-length': '65537' }),
      body: null,
      arrayBuffer: nonStreamingDeclaredLargeArrayBuffer,
    } as unknown as Response;

    const arrayBufferOverflowResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json', 'content-length': '64' }),
      body: null,
      arrayBuffer: vi.fn(async () => new Uint8Array(65537).buffer),
    } as unknown as Response;

    const textOverflowResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json', 'content-length': '64' }),
      body: null,
      text: vi.fn(async () => 'a'.repeat(65537)),
    } as unknown as Response;

    const fetchSpy = vi
      .fn()
      .mockResolvedValueOnce(missingCtResp)
      .mockResolvedValueOnce(emptyMediaTypeResp)
      .mockResolvedValueOnce(conflictMissingCtResp)
      .mockResolvedValueOnce(conflictEmptyMediaTypeResp)
      .mockResolvedValueOnce(htmlResp)
      .mockResolvedValueOnce(octetResp)
      .mockResolvedValueOnce(declaredLargeResp)
      .mockResolvedValueOnce(overflowResp)
      .mockResolvedValueOnce(nonStreamingDeclaredLargeResp)
      .mockResolvedValueOnce(arrayBufferOverflowResp)
      .mockResolvedValueOnce(textOverflowResp);
    vi.stubGlobal('fetch', fetchSpy);

    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(missingCtResp.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(emptyMediaTypeResp.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(conflictMissingCtResp.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(conflictEmptyMediaTypeResp.body?.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(spyReader.cancel).toHaveBeenCalledTimes(1);
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(nonStreamingDeclaredLargeArrayBuffer).not.toHaveBeenCalled();
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
  });
  it('aborts on 3000ms timeout and chains external AbortSignal', async () => {
    vi.useFakeTimers();
    const fetchSpy = vi.fn(
      (_url: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new Error('aborted')), {
            once: true,
          });
        })
    );
    vi.stubGlobal('fetch', fetchSpy);

    const timeoutPromise = pluginsApi.getExtensionManifest(makePlugin());
    await vi.advanceTimersByTimeAsync(3000);
    expect(await timeoutPromise).toEqual({ status: 'error' });

    const externalController = new AbortController();
    const externalPromise = pluginsApi.getExtensionManifest(makePlugin(), {
      signal: externalController.signal,
    });
    externalController.abort();
    expect(await externalPromise).toEqual({ status: 'error' });
  });

  it('rejects streamless manifest responses missing or malformed Content-Length without reading body', async () => {
    const missingLengthText = vi.fn(async () => '{"schemaVersion":1}');
    const missingLengthBuffer = vi.fn(async () => new TextEncoder().encode('{"schemaVersion":1}').buffer);
    const missingLengthResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json' }),
      body: null,
      text: missingLengthText,
      arrayBuffer: missingLengthBuffer,
    } as unknown as Response;

    const malformedLengthText = vi.fn(async () => '{"schemaVersion":1}');
    const malformedLengthBuffer = vi.fn(async () => new TextEncoder().encode('{"schemaVersion":1}').buffer);
    const malformedLengthResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({ 'content-type': 'application/json', 'content-length': '12abc' }),
      body: null,
      text: malformedLengthText,
      arrayBuffer: malformedLengthBuffer,
    } as unknown as Response;

    const validPayload = JSON.stringify({
      schemaVersion: 1,
      drawerTabs: [
        {
          id: 'usage',
          target: 'account-detail',
          providers: ['wb-cn'],
          label: { en: 'Usage' },
          entry: '/v0/resource/plugins/workbuddy/usage.html',
        },
      ],
    });
    const validStreamlessResp = {
      ok: true,
      status: 200,
      redirected: false,
      headers: new Headers({
        'content-type': 'application/json',
        'content-length': String(new TextEncoder().encode(validPayload).byteLength),
      }),
      body: null,
      text: vi.fn(async () => validPayload),
    } as unknown as Response;

    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValueOnce(missingLengthResp)
        .mockResolvedValueOnce(malformedLengthResp)
        .mockResolvedValueOnce(validStreamlessResp)
    );

    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(missingLengthText).not.toHaveBeenCalled();
    expect(missingLengthBuffer).not.toHaveBeenCalled();

    expect(await pluginsApi.getExtensionManifest(makePlugin())).toEqual({ status: 'error' });
    expect(malformedLengthText).not.toHaveBeenCalled();
    expect(malformedLengthBuffer).not.toHaveBeenCalled();

    const okResult = await pluginsApi.getExtensionManifest(makePlugin());
    expect(okResult.status).toBe('ok');
  });
});
