import { beforeEach, describe, expect, it, vi } from 'vitest';

const { mocks } = vi.hoisted(() => ({
  mocks: {
    get: vi.fn(),
    post: vi.fn(),
    delete: vi.fn(),
  },
}));

vi.mock('./client', () => ({
  apiClient: {
    get: mocks.get,
    post: mocks.post,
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

import { captureSiwcBindingApi, oauthApi } from './oauth';

beforeEach(() => {
  mocks.get.mockReset();
  mocks.post.mockReset();
  mocks.delete.mockReset();
});

describe('oauthApi v8-first + v0 fallback', () => {
  it('marks built-in web UI OAuth starts with is_webui on GET /oauth/auth-url first', async () => {
    mocks.get.mockResolvedValue({ url: 'https://auth.example/codex', state: 'state-1' });

    await oauthApi.startAuth('codex');

    expect(mocks.get).toHaveBeenCalledWith('/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'codex', is_webui: true },
    });
  });

  it('maps anthropic to claude for v8 /oauth/auth-url and back to anthropic-auth-url on v0 fallback', async () => {
    mocks.get.mockResolvedValueOnce({ url: 'https://auth.example/claude', state: 's-claude' });
    await oauthApi.startAuth('anthropic');
    expect(mocks.get).toHaveBeenNthCalledWith(1, '/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'claude', is_webui: true },
    });

    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ url: 'https://auth.example/anthropic', state: 's-ant' });
    await oauthApi.startAuth('claude');
    expect(mocks.get).toHaveBeenNthCalledWith(3, '/anthropic-auth-url', {
      params: { is_webui: true },
    });
  });

  it('starts plugin OAuth providers through /oauth/auth-url?provider=... first and falls back on 404', async () => {
    mocks.get
      .mockResolvedValueOnce({ url: 'https://auth.example/plugin-v8', state: 'state-v8' })
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ url: 'https://auth.example/plugin-v0', state: 'state-v0' });

    await oauthApi.startAuth('sample-provider');
    expect(mocks.get).toHaveBeenNthCalledWith(1, '/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'sample-provider' },
    });

    await oauthApi.startAuth('sample-provider');
    expect(mocks.get).toHaveBeenNthCalledWith(3, '/sample-provider-auth-url');
  });

  it('does not fall back to v0 when v8 returns provider_not_found or unknown or expired state', async () => {
    const providerMissing = Object.assign(new Error('provider not found'), {
      status: 404,
      details: { error: 'provider_not_found' },
    });
    mocks.get.mockRejectedValueOnce(providerMissing);
    await expect(oauthApi.startAuth('unknown-provider')).rejects.toBe(providerMissing);
    expect(mocks.get).toHaveBeenCalledTimes(1);

    const expiredState = Object.assign(new Error('unknown or expired state'), {
      status: 404,
      details: { status: 'error', error: 'unknown or expired state' },
    });
    mocks.get.mockRejectedValueOnce(expiredState);
    await expect(oauthApi.getAuthStatus('expired-state')).rejects.toBe(expiredState);
    expect(mocks.get).toHaveBeenCalledTimes(2);
  });

  it('pins auth-link, polling, and callback requests to the captured CPA v8 scope and falls back to v0 scope', async () => {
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

    mocks.get
      .mockResolvedValueOnce({ url: 'https://auth.example/codex', state: 'state-1' })
      .mockResolvedValueOnce({ status: 'wait' });
    mocks.post.mockResolvedValueOnce({ status: 'ok' });

    await oauthApi.startAuth('codex', requestScope);
    await oauthApi.getAuthStatus('state-1', requestScope);
    await oauthApi.submitCallback('codex', 'http://localhost/callback?code=1', requestScope);

    expect(mocks.get).toHaveBeenNthCalledWith(1, '/oauth/auth-url', {
      ...v8ScopedConfig,
      params: { provider: 'codex', is_webui: true },
    });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/oauth/status', {
      ...v8ScopedConfig,
      params: { state: 'state-1' },
    });
    expect(mocks.post).toHaveBeenCalledWith(
      '/oauth/callback',
      {
        provider: 'codex',
        redirect_url: 'http://localhost/callback?code=1',
      },
      v8ScopedConfig
    );

    // Route-missing 404 triggers v0 scoped fallback
    mocks.get
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ status: 'ok' });
    mocks.post
      .mockRejectedValueOnce(Object.assign(new Error('Method Not Allowed'), { status: 405 }))
      .mockResolvedValueOnce({ status: 'ok' });
    await oauthApi.getAuthStatus('state-2', requestScope);
    await oauthApi.submitCallback('codex', 'http://localhost/callback?code=2', requestScope);
    expect(mocks.get).toHaveBeenLastCalledWith('/get-auth-status', {
      ...v0ScopedConfig,
      params: { state: 'state-2' },
    });
    expect(mocks.post).toHaveBeenLastCalledWith(
      '/oauth-callback',
      {
        provider: 'codex',
        redirect_url: 'http://localhost/callback?code=2',
      },
      v0ScopedConfig
    );
  });

  it('passes is_webui=true for devin and omits it for kimi-ai and meta', async () => {
    mocks.get.mockResolvedValue({ url: 'https://auth.example/provider', state: 'st' });

    await oauthApi.startAuth('devin');
    await oauthApi.startAuth('kimi-ai');
    await oauthApi.startAuth('meta');

    expect(mocks.get).toHaveBeenNthCalledWith(1, '/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'devin', is_webui: true },
    });
    expect(mocks.get).toHaveBeenNthCalledWith(2, '/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'kimi-ai' },
    });
    expect(mocks.get).toHaveBeenNthCalledWith(3, '/oauth/auth-url', {
      cpampV8Namespace: true,
      params: { provider: 'meta' },
    });
  });

  it('forwards AbortSignal and cancels via v8 /oauth/session with v0 /oauth-session fallback', async () => {
    const requestScope = {
      apiBase: 'http://old-cpa.local:8317',
      managementKey: 'old-cpa-key',
    };
    const controller = new AbortController();
    mocks.delete
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({ status: 'ok', cancelled: true });

    await oauthApi.cancelSession('state-9', requestScope, controller.signal);

    expect(mocks.delete).toHaveBeenNthCalledWith(1, '/oauth/session', {
      baseURL: 'http://old-cpa.local:8317/v8/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
      params: { state: 'state-9' },
      signal: controller.signal,
    });
    expect(mocks.delete).toHaveBeenNthCalledWith(2, '/oauth-session', {
      baseURL: 'http://old-cpa.local:8317/v0/management',
      headers: { Authorization: 'Bearer old-cpa-key' },
      cpampScopedRequest: true,
      params: { state: 'state-9' },
      signal: controller.signal,
    });
  });

  it('routes v8 SIWC bind, status, callback, and cancel calls through v8 namespace and captured scope', async () => {
    const controller = new AbortController();
    const scope = {
      apiBase: 'http://cpa-v8.local:8317',
      managementKey: 'v8-secret',
    };

    mocks.post.mockResolvedValueOnce({ url: 'https://auth.openai.com/siwc', state: 'st_siwc_1', flow: 'siwc_bind', expires_in: 300 });
    mocks.get.mockResolvedValueOnce({ status: 'wait' });
    mocks.post.mockResolvedValueOnce({ status: 'ok' });
    mocks.delete.mockResolvedValueOnce({ status: 'ok', cancelled: true });

    const scopedApi = captureSiwcBindingApi(scope);
    await scopedApi.start('codex-alice.json', controller.signal);
    await scopedApi.getStatus('st_siwc_1', controller.signal);
    await scopedApi.submitCallback(
      'codex',
      'http://127.0.0.1:1455/auth/callback?state=st_siwc_1&code=abc&client_id=cid',
      controller.signal
    );
    await scopedApi.cancelSession('st_siwc_1', controller.signal);

    const expectedScoped = {
      baseURL: 'http://cpa-v8.local:8317/v8/management',
      headers: { Authorization: 'Bearer v8-secret' },
      cpampScopedRequest: true,
      cpampV8Namespace: true,
      signal: controller.signal,
    };
    expect(mocks.post).toHaveBeenNthCalledWith(
      1,
      '/oauth/siwc/bind',
      { name: 'codex-alice.json' },
      expectedScoped
    );
    expect(mocks.get).toHaveBeenCalledWith('/oauth/status', {
      ...expectedScoped,
      params: { state: 'st_siwc_1' },
    });
    expect(mocks.post).toHaveBeenNthCalledWith(
      2,
      '/oauth/callback',
      {
        provider: 'codex',
        redirect_url: 'http://127.0.0.1:1455/auth/callback?state=st_siwc_1&code=abc&client_id=cid',
      },
      expectedScoped
    );
    expect(mocks.delete).toHaveBeenCalledWith('/oauth/session', {
      ...expectedScoped,
      params: { state: 'st_siwc_1' },
    });

    // Unscoped calls use cpampV8Namespace without scoped headers
    mocks.post.mockResolvedValueOnce({ url: 'https://auth.openai.com/siwc', state: 'st_siwc_2' });
    await oauthApi.startSiwcBind('codex-bob.json');
    expect(mocks.post).toHaveBeenLastCalledWith(
      '/oauth/siwc/bind',
      { name: 'codex-bob.json' },
      { cpampV8Namespace: true }
    );
  });

  it('accepts http and https authorization URLs with query strings and rejects unsupported schemes', async () => {
    const validHttps = 'https://auth.example/authorize?client_id=1&scope=openid%20email#frag';
    const validHttp = 'http://localhost:8080/authorize?code=abc';
    mocks.get
      .mockResolvedValueOnce({ url: `  ${validHttps}  `, state: 's1' })
      .mockResolvedValueOnce({ url: validHttp, state: 's2' });

    await expect(oauthApi.startAuth('codex')).resolves.toEqual({
      url: validHttps,
      state: 's1',
    });
    await expect(oauthApi.startAuth('codex')).resolves.toEqual({
      url: validHttp,
      state: 's2',
    });

    for (const badUrl of [
      'javascript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'file:///etc/passwd',
      'custom-scheme://auth/start',
    ]) {
      mocks.get.mockResolvedValueOnce({ url: badUrl, state: 's-bad' });
      await expect(oauthApi.startAuth('codex'), badUrl).rejects.toThrow(
        'Invalid OAuth authorization URL'
      );
    }
  });
});
