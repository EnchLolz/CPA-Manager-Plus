import axios, { AxiosError, type AxiosResponse } from 'axios';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  accountQuotaSnapshotApi,
  dashboardApi,
  monitoringAnalyticsApi,
  usageServiceApi,
} from './usageService';
import { CPA_MANAGER_UPDATE_INDEX_URL, versionApi } from './version';
import { EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME } from '@/utils/edgeAuthCookies';

const ok = (data: unknown) => ({ data, status: 200 }) as AxiosResponse;

function stubBrowser(origin: string, metaContent: string | null) {
  vi.stubGlobal('window', { location: new URL(origin) });
  vi.stubGlobal('document', {
    querySelector: (selector: string) =>
      selector === `meta[name="${EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME}"]` &&
      metaContent !== null
        ? { getAttribute: (name: string) => (name === 'content' ? metaContent : null) }
        : null,
  });
}

describe('usageService and versionApi edge-auth cookie opt-in', () => {
  const getSpy = vi.spyOn(axios, 'get');
  const postSpy = vi.spyOn(axios, 'post');
  const putSpy = vi.spyOn(axios, 'put');
  const patchSpy = vi.spyOn(axios, 'patch');
  const deleteSpy = vi.spyOn(axios, 'delete');

  beforeEach(() => {
    getSpy.mockReset();
    postSpy.mockReset();
    putSpy.mockReset();
    patchSpy.mockReset();
    deleteSpy.mockReset();
    stubBrowser('https://manager.test', null);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  it('keeps withCredentials omitted by default and attaches it only for exact same-origin Manager requests when opt-in is enabled', async () => {
    getSpy.mockResolvedValueOnce(ok({ service: 'cpamp' }));
    await usageServiceApi.getInfo('https://manager.test/console/api/v2/cpamp', 'admin-key');
    expect(getSpy.mock.calls[0]?.[1]).toMatchObject({
      headers: { Authorization: 'Bearer admin-key' },
    });
    expect(getSpy.mock.calls[0]?.[1]).not.toHaveProperty('withCredentials');

    stubBrowser('https://manager.test', 'true');

    getSpy.mockResolvedValueOnce(ok({}));
    await dashboardApi.getSummary('https://manager.test/console/api/v2/cpamp', 'admin-key', {
      todayStartMs: 1_000,
    });
    expect(getSpy.mock.calls[1]?.[1]).toMatchObject({
      withCredentials: true,
      headers: { Authorization: 'Bearer admin-key' },
    });

    putSpy.mockResolvedValueOnce(ok({ config: {} }));
    await usageServiceApi.saveManagerConfig(
      'https://manager.test/console/api/v2/cpamp',
      {} as never,
      'admin-key'
    );
    expect(putSpy.mock.calls[0]?.[2]).toMatchObject({ withCredentials: true });

    patchSpy.mockResolvedValueOnce(ok({ config: {} }));
    await usageServiceApi.setRequestMonitoring(
      'https://manager.test/console/api/v2/cpamp',
      true,
      'admin-key'
    );
    expect(patchSpy.mock.calls[0]?.[2]).toMatchObject({ withCredentials: true });

    patchSpy.mockResolvedValueOnce(ok({ config: {} }));
    await usageServiceApi.patchManagerCodexInspection(
      'https://manager.test/console/api/v2/cpamp',
      { enabled: false, schedule: { mode: 'interval', intervalMinutes: 60 } },
      'admin-key'
    );
    expect(patchSpy).toHaveBeenLastCalledWith(
      'https://manager.test/console/api/v2/cpamp/usage-service/config',
      {
        codexInspection: {
          enabled: false,
          schedule: { mode: 'interval', intervalMinutes: 60 },
        },
      },
      expect.objectContaining({
        withCredentials: true,
        headers: { Authorization: 'Bearer admin-key' },
      })
    );

    postSpy.mockResolvedValueOnce(ok({}));
    await monitoringAnalyticsApi.getAnalytics(
      '/console/api/v2/cpamp',
      'admin-key',
      {} as never
    );
    expect(postSpy.mock.calls[0]?.[2]).toMatchObject({ withCredentials: true });

    postSpy.mockResolvedValueOnce(ok({ items: [] }));
    await accountQuotaSnapshotApi.query('/console/api/v2/cpamp', 'admin-key', []);
    expect(postSpy.mock.calls[1]?.[2]).toMatchObject({ withCredentials: true });

    deleteSpy.mockResolvedValueOnce(ok({}));
    await usageServiceApi.deleteApiKeyAlias('/console/api/v2/cpamp', 'hash-1', 'admin-key');
    expect(deleteSpy.mock.calls[0]?.[1]).toMatchObject({ withCredentials: true });

    // Cross-origin Manager base and external GitHub update index must never receive cookies.
    getSpy.mockResolvedValueOnce(ok({ service: 'other' }));
    await usageServiceApi.getInfo('https://other.test/v0/management', 'other-key');
    expect(getSpy.mock.calls[2]?.[1]).not.toHaveProperty('withCredentials');

    getSpy.mockResolvedValueOnce(ok({ latest: '2.0.0' }));
    await versionApi.checkManagerUpdateIndex();
    expect(getSpy).toHaveBeenLastCalledWith(
      CPA_MANAGER_UPDATE_INDEX_URL,
      expect.not.objectContaining({ withCredentials: true })
    );
  });

  it('preserves proxyRedirect on UsageServiceApiError when Axios reports a redirect failure', async () => {
    const err = new AxiosError(
      'Request failed because redirect mode is error',
      'ERR_NETWORK'
    );
    getSpy.mockRejectedValueOnce(err);

    await expect(
      usageServiceApi.getInfo('https://manager.test/console/api/v2/cpamp', 'admin-key')
    ).rejects.toMatchObject({
      code: 'ERR_NETWORK',
      proxyRedirect: true,
    });
  });
});
