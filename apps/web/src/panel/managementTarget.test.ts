import { describe, expect, it } from 'vitest';
import { assertPanelManagementTarget } from './managementTarget';
import {
  apiClient,
  createScopedApiRequestConfig,
  toV8ManagementBaseUrl,
} from '@/services/api/client';
import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios';
import {
  isUsageServiceId,
  usageServiceApi,
  dashboardApi,
  monitoringAnalyticsApi,
  accountQuotaSnapshotApi,
} from './unsupportedManagerApi';

describe('Panel Lite CPA transport boundary', () => {
  it.each(['cpamp', 'cpa-manager-plus', 'cpa-manager', 'cpa-usage-service'])(
    'recognizes the Manager service ID %s without enabling Manager transport',
    (service) => {
      expect(isUsageServiceId(service)).toBe(true);
      expect(isUsageServiceId('cli-proxy-api')).toBe(false);
    }
  );

  it.each([
    '/config',
    '/auth-files/a.json',
    '/request-log-by-id/log%201?download=true',
    '/plugin-store/demo%2Fplugin/install',
  ])('preserves CPA Management resources %s', (resource) => {
    expect(() =>
      assertPanelManagementTarget('http://cpa:8317/v0/management', resource)
    ).not.toThrow();
  });

  it.each([
    '/api/v2',
    '/api/v2/status',
    'https://manager.example/control/api/v2/status',
    '//manager.example/control/api/v2/status',
    '/../../control/api/v2/status',
    '/%2e%2e/control/api/v2/status',
    '/.%2e/control/api/v2/status',
    '/%5cmanager.example/path',
    '/\\manager.example/path',
  ])('rejects CPAMP or escaping destinations %s', (resource) => {
    expect(() => assertPanelManagementTarget('http://cpa:8317/v0/management', resource)).toThrow();
  });

  it('rejects a non-CPA base before a CPA key can be sent', () => {
    expect(() =>
      assertPanelManagementTarget('https://manager.example/control/api/v2', '/status')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('https://manager.example/control/api/v2/v0/management', '/status')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('//evil.example/v0/management', '/config')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('//evil.example/v8/management', '/credentials')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('  //evil.example/api/v2/cpamp/v8/management', '/oauth/siwc/bind')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('/\\evil.com/v0/management', '/config')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('/\\evil.com/v8/management', '/credentials')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('/prefix\\evil/v0/management', '/config')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('/prefix?x=1/v0/management', '/config')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget('/prefix#frag/v0/management', '/config')
    ).toThrow();
  });

  it('allows only the authenticated Full Web legacy bridge target', () => {
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/cpamp/v0/management',
        '/config'
      )
    ).not.toThrow();
    expect(() =>
      assertPanelManagementTarget('https://manager.example/control/api/v2/v0/management', '/config')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/cpamp/v8/management',
        '/oauth/siwc/bind'
      )
    ).not.toThrow();
    expect(() =>
      assertPanelManagementTarget('http://cpa:8317/v8/management', '/oauth/siwc/bind')
    ).not.toThrow();
    expect(() =>
      assertPanelManagementTarget('https://manager.example/control/api/v2/v8/management', '/oauth/siwc/bind')
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/settings?x=/api/v2/cpamp/v0/management',
        '/config'
      )
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/settings#x=/api/v2/cpamp/v0/management',
        '/config'
      )
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/settings?x=/api/v2/cpamp/v8/management',
        '/config'
      )
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'http://cpa:8317/other?x=/v0/management',
        '/config'
      )
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'http://cpa:8317/other#x=/v8/management',
        '/config'
      )
    ).toThrow();
  });

  it.each([
    '/config',
    '/config.yaml',
    '/config/access/api-keys',
    '/config/api-keys',
    '/config/api-keys/gemini',
    '/config/api-keys/interactions',
    '/config/api-keys/vertex',
    '/config/api-keys/codex',
    '/config/api-keys/claude',
    '/config/api-keys/xai',
    '/config/api-keys/meta',
    '/config/api-keys/openai-compatibility',
    '/config/observability/logs/debug',
    '/config/observability/logs/logging-to-file',
    '/config/observability/logs/request-log',
    '/config/observability/logs/logs-max-total-size-mb',
    '/config/observability/logs/error-logs-max-files',
    '/config/observability/usage/usage-statistics-enabled',
    '/config/requests/proxy-url',
    '/config/routing/retry/request-retry',
    '/config/routing/force-model-prefix',
    '/config/routing/strategy',
    '/config/oauth/providers/aistudio/ws-auth',
    '/config/oauth/excluded-models',
    '/config/oauth/excluded-models/codex',
    '/config/oauth/excluded-models/gemini-cli',
    '/config/oauth/model-alias',
    '/config/oauth/model-alias/claude',
    '/config/plugins/configs/workbuddy',
    '/config/plugins/configs/A1.b_2-c',
    '/credentials',
    '/credentials/status',
    '/credentials/fields',
    '/credentials/download',
    '/credentials/models',
    '/credentials/refresh',
    '/routing/model-definitions/gemini',
    '/routing/model-definitions/codex',
    '/routing/cooldown/reset',
    '/oauth/auth-url',
    '/oauth/status',
    '/oauth/session',
    '/oauth/callback',
    '/oauth/siwc/bind',
    '/oauth/import',
    '/observability/logs',
    '/observability/logs/errors',
    '/observability/logs/errors/error-2026-12-17.log',
    '/observability/logs/requests/req-123',
    '/observability/logs/requests/log%201',
    '/observability/usage/api-keys',
    '/plugins',
    '/plugins/workbuddy',
    '/plugins/workbuddy/quota',
    '/plugins/A1.b_2-c/quota',
    `/plugins/${'a'.repeat(128)}/quota`,
    '/plugins/store',
    '/plugins/store/workbuddy/install',
    '/server/latest-version',
    '/requests/api-call',
    '/models/refresh',
    '/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest',
    '/plugin-routes/A1.b_2-c/cpamp-ext/A1.b_2-c/manifest',
  ])('permits allowlisted CPA v8 management path %s on standalone and Full Web bases', (resource) => {
    expect(() =>
      assertPanelManagementTarget('http://cpa:8317/v8/management', resource)
    ).not.toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/cpamp/v8/management',
        resource
      )
    ).not.toThrow();
  });

  it.each([
    '/config/unknown',
    '/config//observability/logs/debug',
    '/config/api-keys/unknown',
    '/config/api-keys/',
    '/config/api-keys/claude/',
    '/config/api-keys/claude/extra',
    '/config/api-keys/../access/api-keys',
    '/config/api-keys/%2e%2e/access/api-keys',
    '/config/oauth/excluded-models/',
    '/config/oauth/excluded-models/%20',
    '/config/oauth/excluded-models/a%2Fb',
    '/config/oauth/excluded-models/..',
    '/config/oauth/excluded-models/%ZZ',
    '/config/oauth/excluded-models/codex/extra',
    '/config/oauth/model-alias/',
    '/config/oauth/model-alias/a%5Cb',
    '/config/oauth/model-alias/%E0%A4%A',
    '/config/oauth/model-alias/%252e%252e',
    '/config/plugins/configs/',
    '/config/plugins/configs/.hidden',
    '/config/plugins/configs/a..b',
    '/config/plugins/configs/a%2Fb',
    '/routing/model-definitions/',
    '/routing/model-definitions/%20',
    '/routing/model-definitions/a%2Fb',
    '/routing/model-definitions/%2',
    '/observability/logs/errors/',
    '/observability/logs/errors/.hidden',
    '/observability/logs/errors/a..b.log',
    '/observability/logs/errors/a%2Fb.log',
    '/observability/logs/errors/%FF',
    '/observability/logs/requests/',
    '/observability/logs/requests/%20',
    '/observability/logs/requests/a%2Fb',
    '/observability/logs/requests/..',
    '/observability/logs/requests/%ZZ',
    '/oauth/status/',
    '/api/v2',
    '/api/v2/status',
    '/credentials/unknown',
    '/oauth/siwc/bind/extra',
    '/plugins/',
    '/plugins/.hidden',
    '/plugins/a..b',
    '/plugins/a%2Fb',
    '/plugins/a..b/quota',
    '/plugins/_under/quota',
    '/plugins/.hidden/quota',
    `/plugins/${'a'.repeat(129)}/quota`,
    '/plugins/workbuddy/quota/',
    '/plugins/workbuddy/quota/reset',
    '/plugins/workbuddy/config',
    '/plugins/a%2Fb/quota',
    '/plugins/store//install',
    '/plugins/store/a%2Fb/install',
    '/plugins/store/..%2Ffoo/install',
    '/plugins/store/install',
    '/plugin-routes/workbuddy/other',
    '/plugin-routes/workbuddy/cpamp-ext/other/manifest',
    '/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest/extra',
    '/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest/',
    '/plugin-routes/workbuddy/cpamp-ext/workbuddy/other',
    '/plugin-routes/a..b/cpamp-ext/a..b/manifest',
    '/plugin-routes/.hidden/cpamp-ext/.hidden/manifest',
    '/plugin-routes/a%2Fb/cpamp-ext/a%2Fb/manifest',
    '/plugin-routes/%2e%2e/cpamp-ext/%2e%2e/manifest',
  ])('rejects non-allowlisted or escaping CPA v8 management path %s', (resource) => {
    expect(() =>
      assertPanelManagementTarget('http://cpa:8317/v8/management', resource)
    ).toThrow();
    expect(() =>
      assertPanelManagementTarget(
        'https://manager.example/control/api/v2/cpamp/v8/management',
        resource
      )
    ).toThrow();
  });

  it('converts v0 management bases to v8 and preserves headers on getV8, getRawV8, and putV8', async () => {
    expect(toV8ManagementBaseUrl('http://127.0.0.1:8317/v0/management/')).toBe(
      'http://127.0.0.1:8317/v8/management'
    );
    expect(
      toV8ManagementBaseUrl('https://manager.example/control/api/v2/cpamp/v0/management')
    ).toBe('https://manager.example/control/api/v2/cpamp/v8/management');

    const seen: InternalAxiosRequestConfig[] = [];
    const adapter: AxiosAdapter = async (config) => {
      seen.push(config);
      return {
        data: { claude: [] },
        status: 200,
        statusText: 'OK',
        headers: { etag: '"etag-v8"' },
        config,
      };
    };

    apiClient.setConfig({
      apiBase: 'https://current-cpa.local:8317',
      managementKey: 'current-secret',
    });

    const data = await apiClient.getV8('/config/api-keys', { adapter });
    expect(data).toEqual({ claude: [] });
    expect(seen[0]?.baseURL).toBe('https://current-cpa.local:8317/v8/management');
    expect(seen[0]?.headers?.Authorization).toBe('Bearer current-secret');

    const rawResponse = await apiClient.getRawV8('/config/api-keys/claude', { adapter });
    expect(rawResponse.headers.etag).toBe('"etag-v8"');

    const scoped = createScopedApiRequestConfig({
      apiBase: 'https://scoped-cpa.local:8317',
      managementKey: 'scoped-secret',
    });
    await apiClient.putV8('/config/api-keys/claude', [], {
      ...scoped,
      adapter,
      headers: {
        ...(scoped.headers || {}),
        'If-Match': '"etag-v8"',
      },
    });
    expect(seen[2]?.baseURL).toBe('https://scoped-cpa.local:8317/v8/management');
    expect(seen[2]?.headers?.Authorization).toBe('Bearer scoped-secret');
    expect(seen[2]?.headers?.['If-Match']).toBe('"etag-v8"');

    await expect(apiClient.getV8('/config/unknown-nonexistent-leaf', { adapter })).rejects.toThrow(
      'CPA Management target'
    );
  });

  it('legacy Manager compatibility calls cannot reach the network', async () => {
    await expect(usageServiceApi.getInfo('https://manager.example')).rejects.toThrow(
      'unavailable in Panel Lite'
    );
    for (const adapter of [dashboardApi, monitoringAnalyticsApi, accountQuotaSnapshotApi]) {
      const operation = (
        adapter as unknown as Record<string, (...args: unknown[]) => Promise<never>>
      ).anyOperation;
      await expect(operation('https://manager.example', 'cpa-key')).rejects.toThrow(
        'unavailable in Panel Lite'
      );
    }
  });
});
