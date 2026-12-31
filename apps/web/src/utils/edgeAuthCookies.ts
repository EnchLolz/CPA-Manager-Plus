import type { AxiosRequestConfig } from 'axios';

export const EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME = 'cpamp-edge-auth-same-origin-cookies';
export const EDGE_AUTH_SAME_ORIGIN_COOKIES_ENV_NAME = 'CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES';

const TRUTHY_FLAGS: Record<string, true> = {
  '1': true,
  true: true,
  yes: true,
  on: true,
};
const SCHEME_OR_PROTOCOL_RELATIVE_PATTERN = /^(?:[a-zA-Z][a-zA-Z0-9+.-]*:|\/\/)/;
const LEADING_BACKSLASH_AUTHORITY_PATTERN = /^[/\\]*\\/;

function isTruthyFlag(value: unknown): boolean {
  if (typeof value === 'boolean') return value;
  if (typeof value !== 'string') return false;
  return TRUTHY_FLAGS[value.trim().toLowerCase()] === true;
}

function readBuildTimeEdgeAuthOptIn(): boolean {
  try {
    if (typeof import.meta !== 'object' || import.meta === null || !('env' in import.meta)) {
      return false;
    }
    const envValue: unknown = import.meta.env;
    if (typeof envValue !== 'object' || envValue === null || !('VITE_CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES' in envValue)) {
      return false;
    }
    return isTruthyFlag(envValue.VITE_CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES);
  } catch {
    return false;
  }
}
function readMetaEdgeAuthOptIn(): boolean {
  if (typeof document === 'undefined') return false;
  try {
    let meta: Element | null = null;
    if (typeof document.querySelector === 'function') {
      meta = document.querySelector(`meta[name="${EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME}"]`);
    } else if (typeof document.getElementsByTagName === 'function') {
      const metas = document.getElementsByTagName('meta');
      for (let i = 0; i < metas.length; i += 1) {
        if (metas[i]?.getAttribute?.('name') === EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME) {
          meta = metas[i];
          break;
        }
      }
    }
    return isTruthyFlag(meta?.getAttribute?.('content'));
  } catch {
    return false;
  }
}

export function isEdgeAuthSameOriginCookiesEnabled(): boolean {
  return readBuildTimeEdgeAuthOptIn() || readMetaEdgeAuthOptIn();
}

export function currentWindowOrigin(): string {
  if (typeof window === 'undefined' || !window.location) {
    return '';
  }
  const rawOrigin = typeof window.location.origin === 'string' ? window.location.origin.trim() : '';
  if (rawOrigin && rawOrigin !== 'null') {
    try {
      const parsed = new URL(rawOrigin);
      if (
        (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
        parsed.origin !== 'null'
      ) {
        return parsed.origin;
      }
    } catch {
      return '';
    }
  }
  const rawHref = typeof window.location.href === 'string' ? window.location.href.trim() : '';
  if (!rawHref) {
    return '';
  }
  try {
    const parsed = new URL(rawHref);
    if (
      (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
      parsed.origin !== 'null'
    ) {
      return parsed.origin;
    }
  } catch {
    return '';
  }
  return '';
}

function isStrictSameOriginParsedUrl(parsed: URL, origin: string): boolean {
  return (
    (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
    parsed.origin === origin &&
    parsed.origin !== 'null' &&
    !parsed.username &&
    !parsed.password
  );
}

export function isExactSameOriginRequestUrl(targetUrl: string, baseUrl?: string): boolean {
  const origin = currentWindowOrigin();
  if (!origin) return false;

  const trimmedTarget = typeof targetUrl === 'string' ? targetUrl.trim() : '';
  const trimmedBase = typeof baseUrl === 'string' ? baseUrl.trim() : '';
  if (!trimmedTarget && !trimmedBase) return false;

  if (LEADING_BACKSLASH_AUTHORITY_PATTERN.test(trimmedTarget)) return false;
  if (LEADING_BACKSLASH_AUTHORITY_PATTERN.test(trimmedBase)) return false;

  try {
    if (trimmedTarget && SCHEME_OR_PROTOCOL_RELATIVE_PATTERN.test(trimmedTarget)) {
      return isStrictSameOriginParsedUrl(new URL(trimmedTarget, origin), origin);
    }

    if (trimmedBase) {
      const parsedBase = new URL(trimmedBase, origin);
      if (!isStrictSameOriginParsedUrl(parsedBase, origin)) {
        return false;
      }
      if (!trimmedTarget) {
        return true;
      }
      const combined =
        trimmedTarget.startsWith('?') || trimmedTarget.startsWith('#')
          ? `${trimmedBase}${trimmedTarget}`
          : `${trimmedBase.replace(/\/+$/, '')}/${trimmedTarget.replace(/^\/+/, '')}`;
      return isStrictSameOriginParsedUrl(new URL(combined, origin), origin);
    }

    return isStrictSameOriginParsedUrl(new URL(trimmedTarget, origin), origin);
  } catch {
    return false;
  }
}

/**
 * Resolves `fetch()` credentials mode: strictly `'omit'` by default, and
 * `'same-origin'` only when operator opt-in is enabled and the target resolves
 * to the exact `window.location.origin` HTTP(S) origin.
 */
export function resolveSameOriginEdgeAuthCredentials(targetUrl: string): RequestCredentials {
  return isEdgeAuthSameOriginCookiesEnabled() && isExactSameOriginRequestUrl(targetUrl)
    ? 'same-origin'
    : 'omit';
}

/**
 * Returns true only when operator opt-in is active and the target URL matches
 * the exact `window.location.origin` HTTP(S) origin.
 */
export function shouldSendSameOriginEdgeAuthCookies(targetUrl: string, baseUrl?: string): boolean {
  return isEdgeAuthSameOriginCookiesEnabled() && isExactSameOriginRequestUrl(targetUrl, baseUrl);
}

/**
 * Adapts Axios request config for opt-in same-origin edge-auth cookies without
 * replacing Axios's XHR adapter (preserving upload progress and Panel Lite).
 * - Opt-in enabled + exact same-origin HTTP(S): sets `withCredentials: true`.
 * - Cross-origin or opt-in disabled: preserves caller config when `withCredentials`
 *   is omitted, and forces `withCredentials: false` if a caller supplied it.
 * Note: standard browser XHR ignores `withCredentials=false` for same-origin
 * requests; strict pre-opt-in cookie suppression is enforced on `fetch()` paths.
 */
export function withSameOriginEdgeAuthAxiosConfig<T extends AxiosRequestConfig>(
  targetUrl: string,
  config?: T
): T | undefined {
  const allow = shouldSendSameOriginEdgeAuthCookies(targetUrl, config?.baseURL);
  if (allow) {
    return {
      ...(config ?? {}),
      withCredentials: true,
    } as T;
  }
  if (config?.withCredentials !== undefined) {
    return {
      ...config,
      withCredentials: false,
    };
  }
  return config;
}

export function isRedirectResponse(
  response: Pick<Response, 'type' | 'redirected' | 'status'> | null | undefined
): boolean {
  if (!response) return false;
  return (
    response.type === 'opaqueredirect' ||
    response.redirected === true ||
    (typeof response.status === 'number' && response.status >= 300 && response.status < 400)
  );
}

export function isProxyRedirectFailure(
  error: unknown,
  response?: Pick<Response, 'type' | 'redirected' | 'status'> | null
): boolean {
  if (isRedirectResponse(response)) return true;
  if (typeof error !== 'object' || error === null) return false;
  if ('name' in error && error.name === 'AbortError') return false;
  if ('proxyRedirect' in error && error.proxyRedirect === true) return true;
  const message = 'message' in error && typeof error.message === 'string' ? error.message : '';
  const cause = 'cause' in error ? error.cause : undefined;
  const causeMessage =
    typeof cause === 'object' && cause !== null && 'message' in cause && typeof cause.message === 'string'
      ? cause.message
      : '';
  return /redirect|opaqueredirect/i.test(`${message} ${causeMessage}`);
}

export function isNavigatorOffline(): boolean {
  return typeof navigator !== 'undefined' && navigator.onLine === false;
}
