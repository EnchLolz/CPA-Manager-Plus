import type { AxiosRequestConfig, AxiosResponse } from 'axios';
import { VERSION_HEADER_KEYS } from '@/utils/constants';
import { isRecord } from '@/utils/helpers';
import { apiClient, type ScopedApiRequestConfig } from './client';

const rewriteToV8ManagementBaseUrl = (apiBase: string): string => {
  const normalized = apiBase.trim().replace(/\/+$/, '');
  if (!normalized) return '';
  return normalized.replace(/\/v0\/management$/i, '/v8/management');
};

const rewriteToV0ManagementBaseUrl = (apiBase: string): string => {
  const normalized = apiBase.trim().replace(/\/+$/, '');
  if (!normalized) return '';
  return normalized.replace(/\/v8\/management$/i, '/v0/management');
};

export type V8RequestConfig = AxiosRequestConfig & Partial<ScopedApiRequestConfig>;

const readHeaderFromContainer = (headers: unknown, keys: readonly string[]): string | undefined => {
  if (!headers || typeof headers !== 'object') return undefined;

  const normalize = (value: unknown): string | undefined => {
    if (value === undefined || value === null) return undefined;
    if (Array.isArray(value)) {
      const first = value.find((item) => item !== undefined && item !== null && String(item).trim());
      return first !== undefined ? String(first).trim() : undefined;
    }
    const text = String(value).trim();
    return text || undefined;
  };

  if ('get' in headers && typeof headers.get === 'function') {
    for (const key of keys) {
      const found = normalize(headers.get(key));
      if (found) return found;
    }
  }

  const entries =
    'entries' in headers && typeof headers.entries === 'function'
      ? Array.from(headers.entries() as Iterable<[string, unknown]>)
      : Object.entries(headers);

  const targets: Record<string, true> = {};
  for (const key of keys) {
    targets[key.toLowerCase()] = true;
  }
  for (const [name, value] of entries) {
    if (Object.prototype.hasOwnProperty.call(targets, String(name).toLowerCase())) {
      const found = normalize(value);
      if (found) return found;
    }
  }
  return undefined;
};

export const normalizeEtagHeader = (etag: unknown): string | undefined => {
  if (typeof etag !== 'string') return undefined;
  const trimmed = etag.trim();
  if (!trimmed) return undefined;
  if (/^w\//i.test(trimmed)) {
    const stripped = trimmed.slice(2).trim();
    return stripped || undefined;
  }
  return trimmed;
};

export const readResponseEtag = (headers: unknown): string | undefined =>
  normalizeEtagHeader(readHeaderFromContainer(headers, ['etag']));

export const readHttpStatus = (error: unknown): number | undefined => {
  if (!isRecord(error)) return undefined;
  if (typeof error.status === 'number') return error.status;
  if (typeof error.statusCode === 'number') return error.statusCode;
  const response = isRecord(error.response) ? error.response : undefined;
  if (response && typeof response.status === 'number') return response.status;
  return undefined;
};

const MAX_V8_ERROR_PAYLOAD_BYTES = 16 * 1024;
const CPA_SERVER_ID_HEADER_KEYS = ['x-cpa-server-id'] as const;
const decodedErrorPayloadCache = new WeakMap<object, Record<string, unknown>>();

const isBlobLike = (
  value: unknown
): value is { size: number; text: () => Promise<string> } => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return false;
  }
  if (typeof Blob !== 'undefined' && value instanceof Blob) {
    return true;
  }
  const candidate = value as { size?: unknown; text?: unknown };
  return typeof candidate.size === 'number' && typeof candidate.text === 'function';
};

const isPlainErrorRecord = (value: unknown): value is Record<string, unknown> =>
  isRecord(value) && !isBlobLike(value);

const parseBoundedJsonObjectString = (raw: string): Record<string, unknown> | undefined => {
  if (raw.length > MAX_V8_ERROR_PAYLOAD_BYTES) return undefined;
  const trimmed = raw.trim();
  if (!trimmed.startsWith('{')) return undefined;
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return isPlainErrorRecord(parsed) ? parsed : undefined;
  } catch {
    return undefined;
  }
};

const decodeBoundedJsonErrorCandidate = async (
  candidate: unknown
): Promise<Record<string, unknown> | undefined> => {
  if (isPlainErrorRecord(candidate)) {
    return candidate;
  }
  if (typeof candidate === 'string') {
    return parseBoundedJsonObjectString(candidate);
  }
  if (isBlobLike(candidate)) {
    if (
      !Number.isFinite(candidate.size) ||
      candidate.size < 0 ||
      candidate.size > MAX_V8_ERROR_PAYLOAD_BYTES
    ) {
      return undefined;
    }
    try {
      const text = await candidate.text();
      return typeof text === 'string' ? parseBoundedJsonObjectString(text) : undefined;
    } catch {
      return undefined;
    }
  }
  return undefined;
};

const readRawErrorDetails = (error: unknown): unknown => {
  if (!isRecord(error)) return undefined;
  if (error.details !== undefined) return error.details;
  const response = isRecord(error.response) ? error.response : undefined;
  if (response && response.data !== undefined) return response.data;
  if (error.data !== undefined) return error.data;
  return undefined;
};

export const normalizeV8FallbackErrorPayload = async (error: unknown): Promise<unknown> => {
  if (!isRecord(error)) return error;
  if (decodedErrorPayloadCache.has(error)) return error;

  const raw = readRawErrorDetails(error);
  if (raw === undefined || isPlainErrorRecord(raw)) {
    return error;
  }

  const decoded = await decodeBoundedJsonErrorCandidate(raw);
  if (decoded) {
    decodedErrorPayloadCache.set(error, decoded);
  }
  return error;
};

export const readErrorDetails = (error: unknown): unknown => {
  if (!isRecord(error)) return undefined;
  const cached = decodedErrorPayloadCache.get(error);
  if (cached !== undefined) return cached;
  const raw = readRawErrorDetails(error);
  if (typeof raw === 'string') {
    return parseBoundedJsonObjectString(raw) ?? raw;
  }
  return raw;
};

export const readErrorHeaders = (error: unknown): unknown => {
  if (!isRecord(error)) return undefined;
  if (error.headers !== undefined) return error.headers;
  const response = isRecord(error.response) ? error.response : undefined;
  if (response && response.headers !== undefined) return response.headers;
  return undefined;
};

export const readErrorEtag = (error: unknown): string | undefined => {
  if (isRecord(error)) {
    const direct = normalizeEtagHeader(error.etag);
    if (direct) return direct;
  }
  return readResponseEtag(readErrorHeaders(error));
};

const parseCpaMajorVersion = (error: unknown): number | undefined => {
  const rawVersion = readHeaderFromContainer(readErrorHeaders(error), VERSION_HEADER_KEYS);
  if (!rawVersion) return undefined;
  const match = /^v?(\d+)/i.exec(rawVersion);
  if (!match) return undefined;
  const major = Number(match[1]);
  return Number.isFinite(major) ? major : undefined;
};

// Only an explicit CPA version identifies a server that removed built-in v0 routes.
// A proxy's own version or an absent header is not sufficient.
export const hasRetiredV0Management = (error: unknown): boolean => {
  const version = readHeaderFromContainer(readErrorHeaders(error), ['x-cpa-version']);
  const match = version?.match(/^v?(\d+)\.(\d+)(?:\.|$)/i);
  if (!match) return false;
  const major = Number(match[1]);
  return major > 8 || (major === 8 && Number(match[2]) >= 2);
};

export const hasExplicitLegacyCpaVersionHeader = (error: unknown): boolean => {
  const major = parseCpaMajorVersion(error);
  return major !== undefined && major < 8;
};

export const hasConfirmedCpaV8Header = (error: unknown): boolean => {
  const major = parseCpaMajorVersion(error);
  return major !== undefined && major >= 8;
};

export const hasCpaServerIdHeader = (error: unknown): boolean =>
  Boolean(readHeaderFromContainer(readErrorHeaders(error), CPA_SERVER_ID_HEADER_KEYS));

export const isConfirmedCpaV8ServerResponse = (error: unknown): boolean =>
  hasConfirmedCpaV8Header(error) ||
  (hasCpaServerIdHeader(error) && !hasExplicitLegacyCpaVersionHeader(error));

/**
 * CPA v8 ConfigV8 returns 404 {"error":"not_found"} when a requested config leaf
 * has not been set in config.yaml (or when deleting an absent config leaf).
 * Require positive CPA v8 server confirmation (X-CPA-VERSION >= 8, or dev build
 * X-CPA-SERVER-ID without an explicit pre-v8 X-CPA-VERSION < 8) and reject
 * Manager proxy error codes.
 */
export const isOmittedV8ConfigLeafError = (error: unknown): boolean => {
  if (readHttpStatus(error) !== 404) return false;
  if (!isConfirmedCpaV8ServerResponse(error)) return false;
  const details = readErrorDetails(error);
  if (!isPlainErrorRecord(details)) return false;
  if (typeof details.code === 'string' && details.code.trim()) return false;
  return details.error === 'not_found';
};

const RESOURCE_NOT_FOUND_ERROR_CODES: Record<string, true> = {
  'auth not found': true,
  'file not found': true,
  'auth file not found': true,
  'credential not found': true,
  'config api key entry not found': true,
  file_not_found: true,
  'log directory not found': true,
  'log file not found': true,
  'log file not found for the given request id': true,
  'unknown or expired state': true,
  'provider not found': true,
  provider_not_found: true,
  'plugin not found': true,
  plugin_not_found: true,
  plugin_store_source_not_found: true,
  plugin_management_route_not_found: true,
  'item not found': true,
};

const RESOURCE_NOT_FOUND_PATTERNS = [
  /^(?:auth|auth file|file|credential|config api key entry) not found$/i,
  /^log (?:directory|file) not found(?:\s+for\b.*)?$/i,
  /^unknown or expired state$/i,
];

/**
 * Distinguishes domain/resource 404 JSON responses emitted by CPA v8 handlers
 * (missing credential, missing log file/id, unknown plugin, expired OAuth state)
 * from route-not-found 404s so mutations/downloads never silently fall back to v0.
 */
export const isResourceNotFoundError = (error: unknown): boolean => {
  if (readHttpStatus(error) !== 404) return false;
  const details = readErrorDetails(error);
  if (!isPlainErrorRecord(details)) return false;
  const candidates = [details.error, details.message].filter(
    (entry): entry is string => typeof entry === 'string' && entry.trim().length > 0
  );

  for (const rawCandidate of candidates) {
    const normalized = rawCandidate.trim().toLowerCase();
    if (Object.prototype.hasOwnProperty.call(RESOURCE_NOT_FOUND_ERROR_CODES, normalized)) {
      return true;
    }
    if (RESOURCE_NOT_FOUND_PATTERNS.some((pattern) => pattern.test(normalized))) {
      return true;
    }
  }

  return false;
};

export interface V8FallbackClassificationOptions {
  /** True when the v8 endpoint targets a `/config/...` leaf where `{"error":"not_found"}` means omitted/default config. */
  isConfigLeaf?: boolean;
}

export const isSafeV8FallbackError = (
  error: unknown,
  options?: V8FallbackClassificationOptions
): boolean => {
  const status = readHttpStatus(error);
  if (hasRetiredV0Management(error)) return false;
  if (status === 405) return true;
  if (status !== 404) return false;
  if (options?.isConfigLeaf && isOmittedV8ConfigLeafError(error)) {
    return false;
  }
  if (isResourceNotFoundError(error)) {
    return false;
  }
  return true;
};

const stripIfMatchHeaders = (
  headers: AxiosRequestConfig['headers']
): AxiosRequestConfig['headers'] => {
  if (!headers || typeof headers !== 'object') return headers;
  const next: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(headers)) {
    if (key.toLowerCase() === 'if-match') continue;
    next[key] = value;
  }
  return next as AxiosRequestConfig['headers'];
};

export const withV8RequestConfig = (config?: V8RequestConfig): ScopedApiRequestConfig => {
  const next: ScopedApiRequestConfig = {
    ...(config || {}),
    cpampV8Namespace: true,
  };
  if (typeof config?.baseURL === 'string' && config.baseURL.trim()) {
    next.baseURL = rewriteToV8ManagementBaseUrl(config.baseURL);
  }
  return next;
};

export const withV0FallbackRequestConfig = (
  config?: V8RequestConfig
): AxiosRequestConfig | undefined => {
  if (!config) return undefined;
  const next: V8RequestConfig = { ...config };
  delete next.cpampV8Namespace;
  if (typeof next.baseURL === 'string' && next.baseURL.trim()) {
    next.baseURL = rewriteToV0ManagementBaseUrl(next.baseURL);
  }
  if (next.headers) {
    next.headers = stripIfMatchHeaders(next.headers);
  }
  return next;
};

export async function runV8WithFallback<T>(options: {
  v8: () => Promise<T>;
  v0: () => Promise<T>;
  isConfigLeaf?: boolean;
  onOmittedConfigLeaf?: (error: unknown) => T | Promise<T>;
}): Promise<T> {
  const startEpoch = apiClient.getConnectionEpoch?.();
  const assertCurrentConnection = () => {
    if (startEpoch !== undefined && apiClient.getConnectionEpoch() !== startEpoch) {
      throw new Error('Connection changed during v8 fallback operation');
    }
  };

  // Check before starting a new step, not after a write has been confirmed.
  try {
    return await options.v8();
  } catch (error) {
    await normalizeV8FallbackErrorPayload(error);
    if (options.isConfigLeaf && options.onOmittedConfigLeaf && isOmittedV8ConfigLeafError(error)) {
      assertCurrentConnection();
      return options.onOmittedConfigLeaf(error);
    }
    if (isSafeV8FallbackError(error, { isConfigLeaf: options.isConfigLeaf })) {
      // Invoke v0 synchronously after the check so the client captures this same epoch.
      assertCurrentConnection();
      return options.v0();
    }
    // Preserve terminal HTTP errors, including 401 after the client's own logout event.
    throw error;
  }
}

export const v8FirstGet = <T = unknown>(
  v8Path: string,
  v0Path: string,
  config?: V8RequestConfig,
  options?: { isConfigLeaf?: boolean; omittedConfigLeafValue?: T }
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.get<T>(v8Path, withV8RequestConfig(config)),
    v0: () => (v0Config ? apiClient.get<T>(v0Path, v0Config) : apiClient.get<T>(v0Path)),
    isConfigLeaf: options?.isConfigLeaf,
    onOmittedConfigLeaf:
      options && 'omittedConfigLeafValue' in options
        ? () => options.omittedConfigLeafValue as T
        : undefined,
  });
};

export const v8FirstGetRaw = <T = BlobPart>(
  v8Path: string,
  v0Path: string,
  config?: V8RequestConfig,
  options?: { isConfigLeaf?: boolean }
): Promise<AxiosResponse<T>> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<AxiosResponse<T>>({
    v8: () => apiClient.getRaw<T>(v8Path, withV8RequestConfig(config)),
    v0: () => (v0Config ? apiClient.getRaw<T>(v0Path, v0Config) : apiClient.getRaw<T>(v0Path)),
    isConfigLeaf: options?.isConfigLeaf,
  });
};

export const v8FirstPost = <T = unknown>(
  v8Path: string,
  v0Path: string,
  data?: unknown,
  config?: V8RequestConfig
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.post<T>(v8Path, data, withV8RequestConfig(config)),
    v0: () =>
      v0Config ? apiClient.post<T>(v0Path, data, v0Config) : apiClient.post<T>(v0Path, data),
  });
};

export const v8FirstPut = <T = unknown>(
  v8Path: string,
  v0Path: string,
  v8Data?: unknown,
  v0Data: unknown = v8Data,
  config?: V8RequestConfig,
  options?: { isConfigLeaf?: boolean }
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.put<T>(v8Path, v8Data, withV8RequestConfig(config)),
    v0: () =>
      v0Config ? apiClient.put<T>(v0Path, v0Data, v0Config) : apiClient.put<T>(v0Path, v0Data),
    isConfigLeaf: options?.isConfigLeaf,
  });
};

export const v8FirstPatch = <T = unknown>(
  v8Path: string,
  v0Path: string,
  v8Data?: unknown,
  v0Data: unknown = v8Data,
  config?: V8RequestConfig,
  options?: { isConfigLeaf?: boolean }
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.patch<T>(v8Path, v8Data, withV8RequestConfig(config)),
    v0: () =>
      v0Config ? apiClient.patch<T>(v0Path, v0Data, v0Config) : apiClient.patch<T>(v0Path, v0Data),
    isConfigLeaf: options?.isConfigLeaf,
  });
};

export const v8FirstDelete = <T = unknown>(
  v8Path: string,
  v0Path: string,
  config?: V8RequestConfig,
  options?: { isConfigLeaf?: boolean; omittedConfigLeafValue?: T }
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.delete<T>(v8Path, withV8RequestConfig(config)),
    v0: () => (v0Config ? apiClient.delete<T>(v0Path, v0Config) : apiClient.delete<T>(v0Path)),
    isConfigLeaf: options?.isConfigLeaf,
    onOmittedConfigLeaf:
      options && 'omittedConfigLeafValue' in options
        ? () => options.omittedConfigLeafValue as T
        : undefined,
  });
};

export const v8FirstPostForm = <T = unknown>(
  v8Path: string,
  v0Path: string,
  formData: FormData,
  config?: V8RequestConfig
): Promise<T> => {
  const v0Config = withV0FallbackRequestConfig(config);
  return runV8WithFallback<T>({
    v8: () => apiClient.postForm<T>(v8Path, formData, withV8RequestConfig(config)),
    v0: () =>
      v0Config
        ? apiClient.postForm<T>(v0Path, formData, v0Config)
        : apiClient.postForm<T>(v0Path, formData),
  });
};
