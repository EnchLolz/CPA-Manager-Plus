import {
  apiClient,
  createScopedApiRequestConfig,
  createScopedV8ApiRequestConfig,
  type ApiClientRequestScope,
  type ScopedApiRequestConfig,
} from './client';
import { runV8WithFallback, v8FirstDelete, v8FirstGet, v8FirstPost } from './v8Fallback';
import { normalizeSafeHttpUrl } from '@/utils/httpUrl';

export type BuiltInOAuthProvider =
  | 'codex'
  | 'anthropic'
  | 'antigravity'
  | 'kimi'
  | 'kimi-ai'
  | 'xai'
  | 'devin'
  | 'meta';
export type OAuthProvider = BuiltInOAuthProvider | (string & {});

export interface OAuthStartResponse {
  url: string;
  state?: string;
  user_code?: string;
  flow?: string;
  expires_in?: number;
}

export interface OAuthCallbackResponse {
  status: 'ok';
}

export interface OAuthCancelResponse {
  status: 'ok';
  cancelled: boolean;
}

export interface OAuthStatusResponse {
  status: 'ok' | 'wait' | 'error';
  error?: string;
}

export interface SiwcBindStartResponse {
  status?: string;
  url: string;
  state: string;
  flow?: 'siwc_bind';
  expires_in?: number;
}

export interface SiwcBindingApi {
  start: (name: string, signal?: AbortSignal) => Promise<SiwcBindStartResponse>;
  getStatus: (state: string, signal?: AbortSignal) => Promise<OAuthStatusResponse>;
  submitCallback: (
    provider: string,
    redirectUrl: string,
    signal?: AbortSignal
  ) => Promise<OAuthCallbackResponse>;
  cancelSession: (state: string, signal?: AbortSignal) => Promise<OAuthCancelResponse>;
}

const createV8RequestConfig = (
  requestScope?: ApiClientRequestScope,
  signal?: AbortSignal,
  params?: Record<string, string | boolean>
): ScopedApiRequestConfig => ({
  ...(requestScope ? createScopedV8ApiRequestConfig(requestScope) : { cpampV8Namespace: true }),
  ...(params ? { params } : {}),
  ...(signal ? { signal } : {}),
});

const createV0RequestConfig = (
  requestScope?: ApiClientRequestScope,
  signal?: AbortSignal,
  params?: Record<string, string | boolean>
): ScopedApiRequestConfig | undefined => {
  if (!requestScope && !signal && !params) return undefined;
  return {
    ...(requestScope ? createScopedApiRequestConfig(requestScope) : {}),
    ...(params ? { params } : {}),
    ...(signal ? { signal } : {}),
  };
};

const WEBUI_SUPPORTED: Record<string, true> = {
  codex: true,
  anthropic: true,
  claude: true,
  antigravity: true,
  xai: true,
  devin: true,
};

const validateOAuthStartResponse = (response: OAuthStartResponse): OAuthStartResponse => {
  const rawUrl = response?.url;
  if (typeof rawUrl === 'string' && rawUrl.trim() !== '') {
    const safeUrl = normalizeSafeHttpUrl(rawUrl);
    if (!safeUrl) {
      throw new Error('Invalid OAuth authorization URL');
    }
    if (safeUrl !== rawUrl) {
      return { ...response, url: safeUrl };
    }
  }
  return response;
};

export const oauthApi = {
  startAuth: (
    provider: OAuthProvider,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) => {
    const normalizedProvider = String(provider ?? '').trim();
    const lowerProvider = normalizedProvider.toLowerCase();
    const v8Provider = lowerProvider === 'anthropic' ? 'claude' : normalizedProvider;
    const v0Provider = lowerProvider === 'claude' ? 'anthropic' : normalizedProvider;
    const isWebUI = Object.prototype.hasOwnProperty.call(WEBUI_SUPPORTED, lowerProvider);

    const v8Params: Record<string, string | boolean> = {
      provider: v8Provider,
      ...(isWebUI ? { is_webui: true } : {}),
    };
    const v0Params: Record<string, string | boolean> | undefined = isWebUI
      ? { is_webui: true }
      : undefined;

    return runV8WithFallback({
      v8: () =>
        apiClient.get<OAuthStartResponse>(
          '/oauth/auth-url',
          createV8RequestConfig(requestScope, signal, v8Params)
        ),
      v0: () => {
        const v0Config = createV0RequestConfig(requestScope, signal, v0Params);
        return v0Config
          ? apiClient.get<OAuthStartResponse>(`/${v0Provider}-auth-url`, v0Config)
          : apiClient.get<OAuthStartResponse>(`/${v0Provider}-auth-url`);
      },
    }).then(validateOAuthStartResponse);
  },

  getAuthStatus: (
    state: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    v8FirstGet<OAuthStatusResponse>(
      '/oauth/status',
      '/get-auth-status',
      createV0RequestConfig(requestScope, signal, { state })
    ),

  cancelSession: (
    state: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    v8FirstDelete<OAuthCancelResponse>(
      '/oauth/session',
      '/oauth-session',
      createV0RequestConfig(requestScope, signal, { state })
    ),

  submitCallback: (
    provider: OAuthProvider,
    redirectUrl: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    v8FirstPost<OAuthCallbackResponse>(
      '/oauth/callback',
      '/oauth-callback',
      {
        provider,
        redirect_url: redirectUrl,
      },
      createV0RequestConfig(requestScope, signal)
    ),
  startSiwcBind: (
    name: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    apiClient.post<SiwcBindStartResponse>(
      '/oauth/siwc/bind',
      { name },
      createV8RequestConfig(requestScope, signal)
    ),

  getV8OAuthStatus: (
    state: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    apiClient.get<OAuthStatusResponse>(
      '/oauth/status',
      createV8RequestConfig(requestScope, signal, { state })
    ),

  submitV8OAuthCallback: (
    provider: string,
    redirectUrl: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    apiClient.post<OAuthCallbackResponse>(
      '/oauth/callback',
      {
        provider,
        redirect_url: redirectUrl,
      },
      createV8RequestConfig(requestScope, signal)
    ),

  cancelV8OAuthSession: (
    state: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) =>
    apiClient.delete<OAuthCancelResponse>(
      '/oauth/session',
      createV8RequestConfig(requestScope, signal, { state })
    ),
};

export const captureSiwcBindingApi = (requestScope?: ApiClientRequestScope): SiwcBindingApi => ({
  start: (name, signal) => oauthApi.startSiwcBind(name, requestScope, signal),
  getStatus: (state, signal) => oauthApi.getV8OAuthStatus(state, requestScope, signal),
  submitCallback: (provider, redirectUrl, signal) =>
    oauthApi.submitV8OAuthCallback(provider, redirectUrl, requestScope, signal),
  cancelSession: (state, signal) => oauthApi.cancelV8OAuthSession(state, requestScope, signal),
});
