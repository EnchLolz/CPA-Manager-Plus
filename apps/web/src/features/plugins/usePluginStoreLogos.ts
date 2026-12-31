import { useEffect, useMemo, useState } from 'react';
import { pluginStoreApi } from '@/services/api';
import type { ApiClientRequestScope } from '@/services/api/client';

const STORE_LOGO_TOKEN_PATTERN = /^[0-9a-f]{32}$/;
const MAX_LOGO_CACHE_ENTRIES = 256;
const MAX_FAILED_LOGO_KEYS = 256;
const MAX_CONCURRENT_LOGO_FETCHES = 6;

const logoCache = new Map<string, string>();
const failedLogoKeys = new Set<string>();
const inflightLogoFetches = new Map<string, Promise<string | null>>();

export function clearPluginStoreLogoCacheForTests(): void {
  logoCache.clear();
  failedLogoKeys.clear();
  inflightLogoFetches.clear();
}

interface StoreLogoRequest {
  cacheKey: string;
  token: string;
}

const touchLru = (key: string, value: string): void => {
  logoCache.delete(key);
  logoCache.set(key, value);
  if (logoCache.size > MAX_LOGO_CACHE_ENTRIES) {
    const oldest = logoCache.keys().next().value;
    if (oldest !== undefined) logoCache.delete(oldest);
  }
};

const markFailed = (key: string): void => {
  failedLogoKeys.delete(key);
  failedLogoKeys.add(key);
  if (failedLogoKeys.size > MAX_FAILED_LOGO_KEYS) {
    const oldest = failedLogoKeys.values().next().value;
    if (oldest !== undefined) failedLogoKeys.delete(oldest);
  }
};

const fetchWithSharedCache = async (
  request: StoreLogoRequest,
  requestScope: ApiClientRequestScope | undefined,
  sessionMode: string
): Promise<string | null> => {
  const fetchLogoDataUrl = pluginStoreApi.fetchStoreLogoDataUrl;
  if (typeof fetchLogoDataUrl !== 'function') {
    return null;
  }
  const existing = inflightLogoFetches.get(request.cacheKey);
  if (existing) {
    return existing;
  }
  const pending = Promise.resolve()
    .then(() => fetchLogoDataUrl(request.token, requestScope, { sessionMode }))
    .catch(() => null);
  inflightLogoFetches.set(request.cacheKey, pending);
  try {
    const dataUrl = await pending;
    if (typeof dataUrl === 'string' && dataUrl) {
      touchLru(request.cacheKey, dataUrl);
    } else {
      markFailed(request.cacheKey);
    }
    return dataUrl;
  } finally {
    if (inflightLogoFetches.get(request.cacheKey) === pending) {
      inflightLogoFetches.delete(request.cacheKey);
    }
  }
};

/**
 * Resolves store-card logos through the canonical manager endpoint so no
 * upstream image host is contacted from the browser. Cached hits are served
 * synchronously; uncached tokens are fetched lazily in bounded batches while
 * the page stays interactive.
 */
export function usePluginStoreLogos(
  tokens: readonly string[],
  options: {
    active: boolean;
    sessionMode: string;
    requestScope?: ApiClientRequestScope;
  }
): Readonly<Record<string, string>> {
  const { active, sessionMode, requestScope } = options;
  const apiBase = String(requestScope?.apiBase ?? '')
    .trim()
    .replace(/\/+$/, '');
  const cacheableKey = sessionMode === 'manager_embedded' ? apiBase : '';

  const seenTokens = new Set<string>();
  const dedupedTokens: string[] = [];
  if (cacheableKey) {
    for (const raw of tokens) {
      const token = typeof raw === 'string' ? raw.trim() : '';
      if (!STORE_LOGO_TOKEN_PATTERN.test(token) || seenTokens.has(token)) continue;
      seenTokens.add(token);
      dedupedTokens.push(token);
    }
  }
  const tokensSignature = dedupedTokens.join(',');

  const requests = useMemo<StoreLogoRequest[]>(() => {
    if (!cacheableKey || !tokensSignature) return [];
    return tokensSignature.split(',').map((token) => ({
      cacheKey: `${cacheableKey}|${token}`,
      token,
    }));
  }, [cacheableKey, tokensSignature]);

  const [cacheVersion, setCacheVersion] = useState(0);

  useEffect(() => {
    if (!active || sessionMode !== 'manager_embedded' || !cacheableKey || requests.length === 0) {
      return;
    }
    const pending: StoreLogoRequest[] = [];
    for (const request of requests) {
      if (logoCache.has(request.cacheKey) || failedLogoKeys.has(request.cacheKey)) continue;
      pending.push(request);
    }
    if (pending.length === 0) return;

    let cancelled = false;
    let cursor = 0;

    const worker = async (): Promise<void> => {
      while (!cancelled && cursor < pending.length) {
        const request = pending[cursor];
        cursor += 1;
        if (!request) continue;
        const dataUrl = await fetchWithSharedCache(request, requestScope, sessionMode);
        if (!cancelled && dataUrl) {
          setCacheVersion((version) => version + 1);
        }
      }
    };

    const workerCount = Math.min(MAX_CONCURRENT_LOGO_FETCHES, pending.length);
    void Promise.all(Array.from({ length: workerCount }, () => worker()));

    return () => {
      cancelled = true;
    };
  }, [active, cacheableKey, requestScope, requests, sessionMode]);

  return useMemo(() => {
    void cacheVersion;
    if (!cacheableKey || requests.length === 0) return {};
    const result: Record<string, string> = {};
    for (const request of requests) {
      const dataUrl = logoCache.get(request.cacheKey);
      if (dataUrl) {
        result[request.token] = dataUrl;
      }
    }
    return result;
  }, [cacheVersion, cacheableKey, requests]);
}
