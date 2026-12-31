/**
 * API 密钥管理
 */

import type { ApiError } from '@/types';
import { apiClient } from './client';
import {
  isOmittedV8ConfigLeafError,
  isSafeV8FallbackError,
  normalizeV8FallbackErrorPayload,
  readErrorEtag,
  readResponseEtag,
  runV8WithFallback,
  v8FirstPut,
  withV8RequestConfig,
} from './v8Fallback';
const INVALID_API_KEY_LIST_RESPONSE = 'Invalid API key list response';
const V8_API_KEYS_PATH = '/config/access/api-keys';
const V0_API_KEYS_PATH = '/api-keys';

const isApiKeyListResponseRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value);

const parseV8ApiKeyListResponse = (data: unknown): string[] => {
  if (data == null) return [];
  if (!Array.isArray(data) || !data.every((key): key is string => typeof key === 'string')) {
    throw new Error(INVALID_API_KEY_LIST_RESPONSE);
  }
  return data;
};

const parseApiKeyListResponse = (data: unknown): string[] => {
  if (!isApiKeyListResponseRecord(data)) {
    throw new Error(INVALID_API_KEY_LIST_RESPONSE);
  }

  const hasKebabCaseField = Object.prototype.hasOwnProperty.call(data, 'api-keys');
  const hasCamelCaseField = Object.prototype.hasOwnProperty.call(data, 'apiKeys');
  if (!hasKebabCaseField && !hasCamelCaseField) {
    throw new Error(INVALID_API_KEY_LIST_RESPONSE);
  }

  const keys = hasKebabCaseField ? data['api-keys'] : data.apiKeys;
  if (keys == null) return [];
  if (!Array.isArray(keys)) {
    throw new Error(INVALID_API_KEY_LIST_RESPONSE);
  }

  if (!keys.every((key): key is string => typeof key === 'string')) {
    throw new Error(INVALID_API_KEY_LIST_RESPONSE);
  }

  return keys;
};

const readV8ApiKeysWithEtag = async (): Promise<
  | { supported: true; keys: string[]; etag?: string; omitted: boolean }
  | { supported: false }
> => {
  try {
    if (typeof apiClient.getRaw === 'function') {
      const response = await apiClient.getRaw<unknown>(V8_API_KEYS_PATH, withV8RequestConfig());
      return {
        supported: true,
        keys: parseV8ApiKeyListResponse(response.data),
        etag: readResponseEtag(response.headers),
        omitted: false,
      };
    }
    const data = await apiClient.get<unknown>(V8_API_KEYS_PATH, withV8RequestConfig());
    return {
      supported: true,
      keys: parseV8ApiKeyListResponse(data),
      omitted: false,
    };
  } catch (error) {
    await normalizeV8FallbackErrorPayload(error);
    if (isOmittedV8ConfigLeafError(error)) {
      return {
        supported: true,
        keys: [],
        etag: readErrorEtag(error),
        omitted: true,
      };
    }
    if (isSafeV8FallbackError(error, { isConfigLeaf: true })) {
      return { supported: false };
    }
    throw error;
  }
};

const writeV8ApiKeys = (keys: string[], etag?: string) =>
  apiClient.put(
    V8_API_KEYS_PATH,
    keys,
    withV8RequestConfig(etag ? { headers: { 'If-Match': etag } } : undefined)
  );
const createApiKeyNotFoundError = (): ApiError => {
  const error = new Error('API key not found') as ApiError;
  error.name = 'ApiError';
  error.status = 404;
  error.details = { error: 'item not found' };
  error.data = { error: 'item not found' };
  return error;
};


export const apiKeysApi = {
  async list(): Promise<string[]> {
    return runV8WithFallback({
      v8: async () =>
        parseV8ApiKeyListResponse(await apiClient.get<unknown>(V8_API_KEYS_PATH, withV8RequestConfig())),
      v0: async () => parseApiKeyListResponse(await apiClient.get<unknown>(V0_API_KEYS_PATH)),
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => [],
    });
  },

  replace: (keys: string[]) => v8FirstPut(V8_API_KEYS_PATH, V0_API_KEYS_PATH, keys),

  async update(index: number, value: string) {
    const state = await readV8ApiKeysWithEtag();
    if (!state.supported) {
      return apiClient.patch(V0_API_KEYS_PATH, { index, value });
    }
    if (!Number.isInteger(index) || index < 0 || index >= state.keys.length) {
      throw new Error('Invalid API key index');
    }
    const next = [...state.keys];
    next[index] = value;
    return writeV8ApiKeys(next, state.etag);
  },

  async replaceValue(oldValue: string, newValue: string) {
    const state = await readV8ApiKeysWithEtag();
    if (!state.supported) {
      return apiClient.patch(V0_API_KEYS_PATH, { old: oldValue, new: newValue });
    }
    if (state.omitted) {
      throw createApiKeyNotFoundError();
    }
    const next = [...state.keys];
    const existingIndex = next.indexOf(oldValue);
    if (existingIndex < 0) {
      throw createApiKeyNotFoundError();
    }
    next[existingIndex] = newValue;
    return writeV8ApiKeys(next, state.etag);
  },

  async delete(index: number) {
    const state = await readV8ApiKeysWithEtag();
    if (!state.supported) {
      return apiClient.delete(`${V0_API_KEYS_PATH}?index=${index}`);
    }
    if (!Number.isInteger(index) || index < 0 || index >= state.keys.length) {
      throw new Error('Invalid API key index');
    }
    const next = state.keys.filter((_, idx) => idx !== index);
    return writeV8ApiKeys(next, state.etag);
  },

  async deleteValue(value: string) {
    const state = await readV8ApiKeysWithEtag();
    if (!state.supported) {
      return apiClient.delete(`${V0_API_KEYS_PATH}?value=${encodeURIComponent(value)}`);
    }
    const trimmed = String(value ?? '').trim();
    if (!trimmed) {
      throw new Error('API key value is required');
    }
    if (state.omitted) {
      return { status: 'ok' };
    }
    const next = state.keys.filter((item) => item.trim() !== trimmed);
    if (next.length === state.keys.length) {
      return { status: 'ok' };
    }
    return writeV8ApiKeys(next, state.etag);
  },
};
