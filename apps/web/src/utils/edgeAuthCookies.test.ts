import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME,
  currentWindowOrigin,
  isEdgeAuthSameOriginCookiesEnabled,
  isExactSameOriginRequestUrl,
  isProxyRedirectFailure,
  isRedirectResponse,
  resolveSameOriginEdgeAuthCredentials,
  shouldSendSameOriginEdgeAuthCookies,
  withSameOriginEdgeAuthAxiosConfig,
} from './edgeAuthCookies';

function stubWindowOrigin(origin: string, href?: string) {
  vi.stubGlobal('window', {
    location: {
      origin,
      href: href ?? (origin !== 'null' ? `${origin}/console` : ''),
    },
  });
}

function stubEdgeAuthMeta(content: string | null) {
  vi.stubGlobal('document', {
    querySelector: (selector: string) =>
      selector === `meta[name="${EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME}"]` && content !== null
        ? { getAttribute: (name: string) => (name === 'content' ? content : null) }
        : null,
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe('edgeAuthCookies', () => {
  it('defaults opt-in to false and keeps credentials omit when neither build env nor meta tag is set', () => {
    stubWindowOrigin('https://manager.example');
    stubEdgeAuthMeta(null);

    expect(isEdgeAuthSameOriginCookiesEnabled()).toBe(false);
    expect(resolveSameOriginEdgeAuthCredentials('/api/v2/operation')).toBe('omit');
    expect(resolveSameOriginEdgeAuthCredentials('https://manager.example/api/v2/operation')).toBe(
      'omit'
    );
    expect(shouldSendSameOriginEdgeAuthCookies('/v0/management/usage')).toBe(false);

    const original = { headers: { Authorization: 'Bearer admin-key' } };
    const result = withSameOriginEdgeAuthAxiosConfig('/v0/management/usage', original);
    expect(result).toBe(original);
    expect(result).not.toHaveProperty('withCredentials');
  });

  it.each(['true', '1', 'yes', 'on', ' TRUE '])(
    'enables same-origin credentials when meta content is %j and supports getElementsByTagName fallback',
    (flag) => {
      stubWindowOrigin('https://manager.example');
      stubEdgeAuthMeta(flag);
      expect(isEdgeAuthSameOriginCookiesEnabled()).toBe(true);
      expect(resolveSameOriginEdgeAuthCredentials('/.well-known/cpamp-bootstrap')).toBe(
        'same-origin'
      );
      expect(
        resolveSameOriginEdgeAuthCredentials('https://manager.example/ctl/api/v2/operation')
      ).toBe('same-origin');

      vi.stubGlobal('document', {
        getElementsByTagName: (tag: string) =>
          tag === 'meta'
            ? [
                {
                  getAttribute: (attr: string) =>
                    attr === 'name'
                      ? EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME
                      : attr === 'content'
                        ? flag
                        : null,
                },
              ]
            : [],
      });
      expect(isEdgeAuthSameOriginCookiesEnabled()).toBe(true);
    }
  );

  it('supports build-time VITE_CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES opt-in', () => {
    stubWindowOrigin('https://manager.example');
    stubEdgeAuthMeta(null);
    vi.stubEnv('VITE_CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES', 'true');
    expect(isEdgeAuthSameOriginCookiesEnabled()).toBe(true);
    expect(resolveSameOriginEdgeAuthCredentials('/api/v2/operation')).toBe('same-origin');

    vi.stubEnv('VITE_CPAMP_EDGE_AUTH_SAME_ORIGIN_COOKIES', 'false');
    expect(isEdgeAuthSameOriginCookiesEnabled()).toBe(false);
    expect(resolveSameOriginEdgeAuthCredentials('/api/v2/operation')).toBe('omit');
  });

  it('rejects cross-origin, scheme-mismatched, protocol-relative, backslash-authority, userinfo, non-HTTP(S), and opaque null-origin URLs even when opt-in is enabled', () => {
    stubWindowOrigin('https://manager.example:8443');
    stubEdgeAuthMeta('true');

    expect(currentWindowOrigin()).toBe('https://manager.example:8443');
    expect(isExactSameOriginRequestUrl('/console/api/v2/operation')).toBe(true);
    expect(
      isExactSameOriginRequestUrl('https://manager.example:8443/console/api/v2/operation')
    ).toBe(true);
    expect(
      isExactSameOriginRequestUrl('/v0/management/usage', 'https://manager.example:8443/console')
    ).toBe(true);

    for (const unsafeTarget of [
      'https://other.example/api/v2/operation',
      'https://manager.example/api/v2/operation',
      'http://manager.example:8443/api/v2/operation',
      '//other.example/api/v2/operation',
      '\\\\other.example\\api',
      '/\\\\other.example/api',
      'https://user:secret@manager.example:8443/api/v2/operation',
      'javascript:alert(1)',
      'data:text/plain,hello',
      'file:///etc/passwd',
      '',
    ]) {
      expect(isExactSameOriginRequestUrl(unsafeTarget)).toBe(false);
      expect(resolveSameOriginEdgeAuthCredentials(unsafeTarget)).toBe('omit');
      expect(shouldSendSameOriginEdgeAuthCookies(unsafeTarget)).toBe(false);
    }

    expect(shouldSendSameOriginEdgeAuthCookies('/v0/management/usage', 'https://other.example')).toBe(
      false
    );
    expect(
      withSameOriginEdgeAuthAxiosConfig('https://other.example/v0/management/usage', {
        withCredentials: true,
        headers: { Authorization: 'Bearer key' },
      })
    ).toEqual({
      withCredentials: false,
      headers: { Authorization: 'Bearer key' },
    });

    stubWindowOrigin('null', 'about:blank');
    expect(currentWindowOrigin()).toBe('');
    expect(resolveSameOriginEdgeAuthCredentials('/api/v2/operation')).toBe('omit');
  });

  it('classifies redirect responses and redirect transport failures while excluding AbortError and plain network failures', () => {
    expect(isRedirectResponse({ type: 'opaqueredirect', redirected: false, status: 0 })).toBe(true);
    expect(isRedirectResponse({ type: 'basic', redirected: true, status: 200 })).toBe(true);
    expect(isRedirectResponse({ type: 'basic', redirected: false, status: 302 })).toBe(true);
    expect(isRedirectResponse({ type: 'basic', redirected: false, status: 200 })).toBe(false);
    expect(isRedirectResponse({ type: 'basic', redirected: false, status: 401 })).toBe(false);

    expect(
      isProxyRedirectFailure(new TypeError('Failed to fetch because redirect mode is error'))
    ).toBe(true);
    expect(
      isProxyRedirectFailure(new Error('opaque response'), {
        type: 'opaqueredirect',
        redirected: false,
        status: 0,
      })
    ).toBe(true);
    expect(isProxyRedirectFailure({ proxyRedirect: true })).toBe(true);
    expect(
      isProxyRedirectFailure(
        Object.assign(new Error('fetch failed'), {
          cause: new Error('blocked opaqueredirect response'),
        })
      )
    ).toBe(true);

    const abortErr = new Error('The operation was aborted due to redirect');
    abortErr.name = 'AbortError';
    expect(isProxyRedirectFailure(abortErr)).toBe(false);
    expect(isProxyRedirectFailure(new TypeError('Failed to fetch'))).toBe(false);
    expect(isProxyRedirectFailure(new TypeError('Load failed'))).toBe(false);
    expect(isProxyRedirectFailure(null)).toBe(false);
  });
});
