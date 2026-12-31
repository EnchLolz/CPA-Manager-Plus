/**
 * 配置相关 API
 */

import { apiClient } from './client';
import type { Config } from '@/types';
import { isRecord } from '@/utils/helpers';
import { normalizeConfigResponse, normalizeV8ProviderGroups } from './transformers';
import { providersApi } from './providers';
import {
  isOmittedV8ConfigLeafError,
  isSafeV8FallbackError,
  normalizeV8FallbackErrorPayload,
  readErrorEtag,
  readResponseEtag,
  runV8WithFallback,
  withV8RequestConfig,
} from './v8Fallback';

const callV8Get = <T = unknown>(url: string): Promise<T> =>
  typeof apiClient.getV8 === 'function'
    ? apiClient.getV8<T>(url)
    : apiClient.get<T>(url, withV8RequestConfig());

const callV8Put = <T = unknown>(url: string, data: unknown): Promise<T> =>
  typeof apiClient.putV8 === 'function'
    ? apiClient.putV8<T>(url, data)
    : apiClient.put<T>(url, data, withV8RequestConfig());

const callV8Delete = <T = unknown>(url: string): Promise<T> =>
  typeof apiClient.deleteV8 === 'function'
    ? apiClient.deleteV8<T>(url)
    : apiClient.delete<T>(url, withV8RequestConfig());

const getRawConfigV8First = (): Promise<unknown> =>
  runV8WithFallback({
    v8: () => callV8Get('/config'),
    v0: () => apiClient.get('/config'),
  });

const putScalarV8First = (v8Path: string, v0Path: string, value: unknown) =>
  runV8WithFallback({
    v8: () => callV8Put(v8Path, value),
    v0: () => apiClient.put(v0Path, { value }),
  });
type V8ConfigOutcome =
  | { kind: 'ok'; data: unknown; headers: unknown; etag?: string }
  | { kind: 'empty'; etag?: string }
  | { kind: 'unsupported' };

export const configApi = {
  /**
   * 获取配置（会进行字段规范化，并在 CPA v8 可用时叠加 api-keys 别名与 authIndex）
   */
  async getConfig(options?: { syncLatestV8Etag?: boolean }): Promise<Config> {
    const requestEpoch =
      typeof apiClient.getConnectionEpoch === 'function'
        ? apiClient.getConnectionEpoch()
        : undefined;
    const v8WriteVersionBefore = providersApi?.getV8EtagMutationVersion?.();

    const v8Promise: Promise<V8ConfigOutcome> =
      typeof apiClient.getRawV8 === 'function'
        ? apiClient
            .getRawV8('/config/api-keys')
            .then(
              (response): V8ConfigOutcome => ({
                kind: 'ok',
                data: response.data,
                headers: response.headers,
                etag: readResponseEtag(response.headers),
              })
            )
            .catch(async (error: unknown): Promise<V8ConfigOutcome> => {
              await normalizeV8FallbackErrorPayload(error);
              if (isOmittedV8ConfigLeafError(error)) {
                return { kind: 'empty', etag: readErrorEtag(error) };
              }
              if (isSafeV8FallbackError(error, { isConfigLeaf: true })) {
                return { kind: 'unsupported' };
              }
              throw error;
            })
        : Promise.resolve({ kind: 'unsupported' });

    const [raw, v8Outcome] = await Promise.all([getRawConfigV8First(), v8Promise]);
    const epochMatches =
      requestEpoch === undefined ||
      typeof apiClient.getConnectionEpoch !== 'function' ||
      apiClient.getConnectionEpoch() === requestEpoch;
    const v8VersionMatches =
      v8WriteVersionBefore === undefined ||
      v8WriteVersionBefore === providersApi?.getV8EtagMutationVersion?.();
    const shouldSyncLatestV8Etag =
      options?.syncLatestV8Etag !== false && epochMatches && v8VersionMatches;
    const normalized = normalizeConfigResponse(raw);

    if (v8Outcome.kind === 'ok') {
      const etag = v8Outcome.etag;
      if (shouldSyncLatestV8Etag) {
        providersApi?.setLatestV8ConfigEtag?.(etag, { passiveRead: true });
      }
      const v8ApiKeys = isRecord(v8Outcome.data) ? v8Outcome.data : {};
      normalized.v8Supported = true;
      if (etag) {
        normalized.v8Etag = etag;
      }
      normalized.geminiApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'gemini', etag);
      normalized.interactionsApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'interactions', etag);
      normalized.codexApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'codex', etag);
      normalized.xaiApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'xai', etag);
      normalized.claudeApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'claude', etag);
      normalized.vertexApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'vertex', etag);
      normalized.metaApiKeys = normalizeV8ProviderGroups(v8ApiKeys, 'meta', etag);
      normalized.openaiCompatibility = normalizeV8ProviderGroups(
        v8ApiKeys,
        'openai-compatibility',
        etag
      );
    } else if (v8Outcome.kind === 'empty') {
      const etag = v8Outcome.etag;
      if (shouldSyncLatestV8Etag) {
        providersApi?.setLatestV8ConfigEtag?.(etag, { passiveRead: true });
      }
      normalized.v8Supported = true;
      if (etag) {
        normalized.v8Etag = etag;
      }
      normalized.geminiApiKeys = [];
      normalized.interactionsApiKeys = [];
      normalized.codexApiKeys = [];
      normalized.xaiApiKeys = [];
      normalized.claudeApiKeys = [];
      normalized.vertexApiKeys = [];
      normalized.metaApiKeys = [];
      normalized.openaiCompatibility = [];
      if (isRecord(normalized.raw)) {
        normalized.raw['api-keys'] = {};
      }
    } else {
      if (shouldSyncLatestV8Etag) {
        providersApi?.setLatestV8ConfigEtag?.(undefined, { passiveRead: true });
      }
      normalized.v8Supported = false;
    }

    return normalized;
  },
  /**
   * 获取原始配置（不做转换）
   */
  getRawConfig: () => getRawConfigV8First(),

  /**
   * 更新 Debug 模式
   */
  updateDebug: (enabled: boolean) =>
    putScalarV8First('/config/observability/logs/debug', '/debug', enabled),

  /**
   * 更新代理 URL
   */
  updateProxyUrl: (proxyUrl: string) =>
    putScalarV8First('/config/requests/proxy-url', '/proxy-url', proxyUrl),

  /**
   * 清除代理 URL
   */
  clearProxyUrl: () =>
    runV8WithFallback({
      v8: () => callV8Delete('/config/requests/proxy-url'),
      v0: () => apiClient.delete('/proxy-url'),
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => ({ status: 'ok' }),
    }),

  /**
   * 更新重试次数
   */
  updateRequestRetry: (retryCount: number) =>
    putScalarV8First('/config/routing/retry/request-retry', '/request-retry', retryCount),

  /**
   * 配额回退：切换项目（仅 v0 兼容字段）
   */
  updateSwitchProject: (enabled: boolean) =>
    apiClient.put('/quota-exceeded/switch-project', { value: enabled }),

  /**
   * 配额回退：切换预览模型（仅 v0 兼容字段）
   */
  updateSwitchPreviewModel: (enabled: boolean) =>
    apiClient.put('/quota-exceeded/switch-preview-model', { value: enabled }),

  /**
   * 请求日志开关
   */
  updateRequestLog: (enabled: boolean) =>
    putScalarV8First('/config/observability/logs/request-log', '/request-log', enabled),

  /**
   * 写日志到文件开关
   */
  updateLoggingToFile: (enabled: boolean) =>
    putScalarV8First('/config/observability/logs/logging-to-file', '/logging-to-file', enabled),

  /**
   * 获取日志总大小上限（MB）
   */
  async getLogsMaxTotalSizeMb(): Promise<number> {
    return runV8WithFallback({
      v8: async () => {
        const raw = await callV8Get<unknown>('/config/observability/logs/logs-max-total-size-mb');
        const parsed = Number(raw);
        return Number.isFinite(parsed) ? parsed : 0;
      },
      v0: async () => {
        const data = await apiClient.get<Record<string, unknown>>('/logs-max-total-size-mb');
        const value = data?.['logs-max-total-size-mb'] ?? data?.logsMaxTotalSizeMb ?? 0;
        const parsed = Number(value);
        return Number.isFinite(parsed) ? parsed : 0;
      },
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => 0,
    });
  },

  /**
   * 更新日志总大小上限（MB）
   */
  updateLogsMaxTotalSizeMb: (value: number) =>
    putScalarV8First(
      '/config/observability/logs/logs-max-total-size-mb',
      '/logs-max-total-size-mb',
      value
    ),

  /**
   * 获取错误日志保留文件数上限
   */
  async getErrorLogsMaxFiles(): Promise<number> {
    return runV8WithFallback({
      v8: async () => {
        const raw = await callV8Get<unknown>('/config/observability/logs/error-logs-max-files');
        const parsed = Number(raw);
        return Number.isFinite(parsed) ? parsed : 10;
      },
      v0: async () => {
        const data = await apiClient.get<Record<string, unknown>>('/error-logs-max-files');
        const value = data?.['error-logs-max-files'] ?? data?.errorLogsMaxFiles ?? 10;
        const parsed = Number(value);
        return Number.isFinite(parsed) ? parsed : 10;
      },
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => 10,
    });
  },

  /**
   * 更新错误日志保留文件数上限
   */
  updateErrorLogsMaxFiles: (value: number) =>
    putScalarV8First(
      '/config/observability/logs/error-logs-max-files',
      '/error-logs-max-files',
      value
    ),

  /**
   * WebSocket 鉴权开关
   */
  updateWsAuth: (enabled: boolean) =>
    putScalarV8First('/config/oauth/providers/aistudio/ws-auth', '/ws-auth', enabled),

  /**
   * 获取强制模型前缀开关
   */
  async getForceModelPrefix(): Promise<boolean> {
    return runV8WithFallback({
      v8: async () => Boolean(await callV8Get<unknown>('/config/routing/force-model-prefix')),
      v0: async () => {
        const data = await apiClient.get<Record<string, unknown>>('/force-model-prefix');
        return Boolean(data?.['force-model-prefix'] ?? data?.forceModelPrefix ?? false);
      },
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => false,
    });
  },

  /**
   * 更新强制模型前缀开关
   */
  updateForceModelPrefix: (enabled: boolean) =>
    putScalarV8First('/config/routing/force-model-prefix', '/force-model-prefix', enabled),

  /**
   * 获取路由策略
   */
  async getRoutingStrategy(): Promise<string> {
    return runV8WithFallback({
      v8: async () => {
        const strategy = await callV8Get<unknown>('/config/routing/strategy');
        return typeof strategy === 'string' && strategy.trim() ? strategy : 'round-robin';
      },
      v0: async () => {
        const data = await apiClient.get<Record<string, unknown>>('/routing/strategy');
        const strategy = data?.strategy ?? data?.['routing-strategy'] ?? data?.routingStrategy;
        return typeof strategy === 'string' ? strategy : 'round-robin';
      },
      isConfigLeaf: true,
      onOmittedConfigLeaf: () => 'round-robin',
    });
  },

  /**
   * 更新路由策略
   */
  updateRoutingStrategy: (strategy: string) =>
    putScalarV8First('/config/routing/strategy', '/routing/strategy', strategy),
};
