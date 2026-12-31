import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  IDLE_PREWARM_DELAY_MS,
  prefetchRouteData,
  scheduleIdleRoutePrewarm,
} from './routePrefetch';
import { buildSwrScopeKey, readSwrSnapshot } from '@/services/cache/swrCache';
import { createConnectionFingerprint } from '@/utils/connectionFingerprint';

const mocks = vi.hoisted(() => ({
  authFilesList: vi.fn(),
  dashboardSummary: vi.fn(),
  getModelPrices: vi.fn(),
  getApiKeyAliases: vi.fn(),
  getModelPriceUsageSummary: vi.fn(),
  getStatus: vi.fn(),
  fetchConfig: vi.fn(),
}));

vi.mock('@/services/api', () => ({
  authFilesApi: {
    list: mocks.authFilesList,
  },
  dashboardApi: {
    getSummary: mocks.dashboardSummary,
  },
  usageServiceApi: {
    getModelPrices: mocks.getModelPrices,
    getApiKeyAliases: mocks.getApiKeyAliases,
    getModelPriceUsageSummary: mocks.getModelPriceUsageSummary,
    getStatus: mocks.getStatus,
  },
}));

vi.mock('@/stores', () => ({
  useConfigStore: {
    getState: () => ({
      fetchConfig: mocks.fetchConfig,
    }),
  },
}));

describe('routePrefetch', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.fetchConfig.mockResolvedValue({});
    mocks.authFilesList.mockResolvedValue({ files: [{ name: 'a.json' }] });
    mocks.dashboardSummary.mockResolvedValue({ overview: { requests: 12 } });
    mocks.getModelPrices.mockResolvedValue({ prices: { 'gpt-5': { prompt: 1 } } });
    mocks.getApiKeyAliases.mockResolvedValue({
      items: [{ key_hash: 'hash-1', alias: 'Team Key' }],
    });
    mocks.getModelPriceUsageSummary.mockResolvedValue({
      models: [{ model: 'gpt-5', requests: 10 }],
    });
    mocks.getStatus.mockResolvedValue({ status: 'ok' });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('prefetches /accounts into the exact auth-files SWR scope and key', async () => {
    prefetchRouteData('/accounts', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
    });

    await Promise.resolve();
    await Promise.resolve();

    expect(mocks.authFilesList).toHaveBeenCalledTimes(1);
    const scopeKey = buildSwrScopeKey([
      'https://cpa.example.com',
      'key-1',
      createConnectionFingerprint('https://cpa.example.com', 'key-1') ?? '',
    ]);
    const snapshot = readSwrSnapshot<Array<{ name: string }>>(scopeKey, ['auth-files-list']);
    expect(snapshot?.data).toEqual([{ name: 'a.json' }]);
  });

  it('prefetches dashboard summary when manager service is available', async () => {
    prefetchRouteData('/dashboard', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      requestMonitoringAvailable: true,
    });

    await Promise.resolve();
    await Promise.resolve();

    expect(mocks.fetchConfig).toHaveBeenCalledTimes(1);
    expect(mocks.dashboardSummary).toHaveBeenCalledTimes(1);
    const scopeKey = buildSwrScopeKey([
      'https://cpa.example.com',
      'https://mgr.example.com',
      'key-1',
    ]);
    const snapshot = readSwrSnapshot<{ overview: { requests: number } }>(scopeKey, [
      'dashboard-summary',
    ]);
    expect(snapshot?.data).toEqual({ overview: { requests: 12 } });
  });

  it('schedules idle prewarm on desktop and skips current route', async () => {
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      matchMedia: () => ({ matches: false }),
      setTimeout,
      clearTimeout,
    });
    vi.stubGlobal('document', { visibilityState: 'visible' });
    vi.stubGlobal('navigator', { connection: { saveData: false } });

    const cancel = scheduleIdleRoutePrewarm('/accounts', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      requestMonitoringAvailable: true,
    });

    vi.advanceTimersByTime(IDLE_PREWARM_DELAY_MS + 10);
    await Promise.resolve();

    expect(mocks.authFilesList).not.toHaveBeenCalled();
    // Personal fork: the dashboard is no longer the home page.
    expect(mocks.dashboardSummary).not.toHaveBeenCalled();
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
    cancel();
  });

  it('cancels pending idle prewarm cleanly before timer fires', () => {
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      matchMedia: () => ({ matches: false }),
      setTimeout,
      clearTimeout,
    });
    vi.stubGlobal('document', { visibilityState: 'visible' });
    vi.stubGlobal('navigator', { connection: { saveData: false } });

    const cancel = scheduleIdleRoutePrewarm('/', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      requestMonitoringAvailable: true,
    });
    cancel();

    vi.advanceTimersByTime(IDLE_PREWARM_DELAY_MS + 100);
    expect(mocks.authFilesList).not.toHaveBeenCalled();
  });

  it('does not poison SWR cache when /accounts returns a malformed payload', async () => {
    mocks.authFilesList.mockResolvedValue({ invalid: true });

    prefetchRouteData('/accounts', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
    });

    await Promise.resolve();
    await Promise.resolve();

    const scopeKey = buildSwrScopeKey([
      'https://cpa.example.com',
      'key-1',
      createConnectionFingerprint('https://cpa.example.com', 'key-1') ?? '',
    ]);
    expect(readSwrSnapshot(scopeKey, ['auth-files-list'])).toBeNull();
  });

  it('gates model-prices and api-key-aliases prefetch on modelPricesAvailable rather than requestMonitoringAvailable', async () => {
    prefetchRouteData('/model-prices', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      requestMonitoringAvailable: false,
      modelPricesAvailable: true,
    });

    await Promise.resolve();
    await Promise.resolve();

    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
    expect(mocks.getApiKeyAliases).toHaveBeenCalledTimes(1);

    const scopeKey = buildSwrScopeKey([
      JSON.stringify(['https://cpa.example.com', 'key-1', 'https://mgr.example.com']),
    ]);
    expect(readSwrSnapshot(scopeKey, ['api-key-aliases'])?.data).toEqual([
      { key_hash: 'hash-1', alias: 'Team Key' },
    ]);
  });

  it('prewarms the other pages from the home page', async () => {
    vi.useFakeTimers();
    vi.stubGlobal('window', {
      matchMedia: () => ({ matches: false }),
      setTimeout,
      clearTimeout,
    });
    vi.stubGlobal('document', { visibilityState: 'visible' });
    vi.stubGlobal('navigator', { connection: { saveData: false } });

    const cancel = scheduleIdleRoutePrewarm('/', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      requestMonitoringAvailable: true,
    });

    vi.advanceTimersByTime(IDLE_PREWARM_DELAY_MS + 10);
    await Promise.resolve();

    expect(mocks.dashboardSummary).not.toHaveBeenCalled();
    expect(mocks.authFilesList).toHaveBeenCalledTimes(1);
    expect(mocks.getModelPrices).toHaveBeenCalledTimes(1);
    cancel();
  });

  it('prefetches model-price-usage-summary on /model-prices', async () => {
    prefetchRouteData('/model-prices', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
      modelPricesAvailable: true,
    });

    await Promise.resolve();
    await Promise.resolve();

    expect(mocks.getModelPriceUsageSummary).toHaveBeenCalledTimes(1);
    expect(mocks.getModelPriceUsageSummary).toHaveBeenCalledWith(
      'https://mgr.example.com',
      'key-1'
    );
    const scopeKey = buildSwrScopeKey([
      JSON.stringify(['https://cpa.example.com', 'key-1', 'https://mgr.example.com']),
    ]);
    expect(readSwrSnapshot(scopeKey, ['model-price-usage-summary'])?.data).toEqual({
      models: [{ model: 'gpt-5', requests: 10 }],
    });
  });

  it('prefetches runtime-usage-status on /system/runtime', async () => {
    prefetchRouteData('/system/runtime', {
      apiBase: 'https://cpa.example.com',
      managementKey: 'key-1',
      managerServiceBase: 'https://mgr.example.com',
    });

    await Promise.resolve();
    await Promise.resolve();

    expect(mocks.fetchConfig).toHaveBeenCalledTimes(1);
    expect(mocks.getStatus).toHaveBeenCalledTimes(1);
    expect(mocks.getStatus).toHaveBeenCalledWith('https://mgr.example.com', 'key-1');
    const scopeKey = buildSwrScopeKey([
      'https://cpa.example.com',
      'key-1',
      'https://mgr.example.com',
    ]);
    expect(readSwrSnapshot(scopeKey, ['runtime-usage-status'])?.data).toEqual({
      status: 'ok',
    });
  });
});
