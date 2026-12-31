import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ManagerConfig, ManagerConfigResponse } from '@/services/api/usageService';
import { buildSwrScopeKey, clearSwrCache, readSwrSnapshot } from '@/services/cache/swrCache';
import { useRequestMonitoringSwitch, type RequestMonitoringSwitch } from './useRequestMonitoringSwitch';

const mocks = vi.hoisted(() => ({
  getManagerConfig: vi.fn<(base: string, key?: string) => Promise<ManagerConfigResponse>>(),
  setRequestMonitoring: vi.fn<
    (base: string, enabled: boolean, key?: string) => Promise<ManagerConfigResponse>
  >(),
  refreshPanelFeatureAvailability: vi.fn(),
  managerServiceBase: '/console/api/v2/cpamp',
  apiBase: 'https://cpa-a.test',
  managementKey: 'admin-key',
}));

vi.mock('@/services/api/usageService', () => ({
  usageServiceApi: {
    getManagerConfig: mocks.getManagerConfig,
    setRequestMonitoring: mocks.setRequestMonitoring,
  },
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    managerServiceBase: mocks.managerServiceBase,
    checking: false,
  }),
  refreshPanelFeatureAvailability: mocks.refreshPanelFeatureAvailability,
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: { apiBase: string; managementKey: string }) => unknown) =>
    selector({ apiBase: mocks.apiBase, managementKey: mocks.managementKey }),
}));

const stored: ManagerConfig = {
  cpaConnection: { cpaBaseUrl: 'http://cpa.internal:8317', managementKeyConfigured: true },
  collector: {
    enabled: true,
    collectorMode: 'resp',
    queue: 'usage-events',
    popSide: 'right',
    batchSize: 250,
    pollIntervalMs: 1500,
    queryLimit: 20000,
    tlsSkipVerify: true,
  },
  codexInspection: { enabled: true, workers: 4 },
  externalUsageService: { enabled: true, serviceBase: 'https://usage.example.com' },
};

const response = (config: ManagerConfig): ManagerConfigResponse => ({ config, source: 'db' });

let renderer: ReactTestRenderer | undefined;
let current: RequestMonitoringSwitch | undefined;

function Probe() {
  const state = useRequestMonitoringSwitch();
  useEffect(() => {
    current = state;
  });
  return null;
}

async function mount() {
  await act(async () => {
    renderer = create(<Probe />);
  });
  await act(async () => {
    await Promise.resolve();
  });
}

beforeEach(() => {
  clearSwrCache();
  mocks.apiBase = 'https://cpa-a.test';
  mocks.managementKey = 'admin-key';
  mocks.managerServiceBase = '/console/api/v2/cpamp';
  current = undefined;
  mocks.getManagerConfig.mockReset();
  mocks.setRequestMonitoring.mockReset();
  mocks.refreshPanelFeatureAvailability.mockReset();
  mocks.getManagerConfig.mockResolvedValue(response(stored));
  mocks.setRequestMonitoring.mockImplementation(
    async (_base: string, enabled: boolean) =>
      response({ ...stored, collector: { ...stored.collector, enabled } })
  );
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

afterEach(async () => {
  if (renderer) await act(async () => renderer?.unmount());
  renderer = undefined;
});

describe('useRequestMonitoringSwitch', () => {
  it('reads the stored collector state from the Manager service', async () => {
    await mount();

    expect(mocks.getManagerConfig).toHaveBeenCalledWith(
      '/console/api/v2/cpamp',
      'admin-key'
    );
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(true);
    expect(current?.writable).toBe(true);
  });

  it('writes the switch as one narrow field instead of the whole document', async () => {
    await mount();

    await act(async () => {
      await current!.setEnabled(false);
    });

    // One write, carrying the switch and nothing else: a whole-document PUT is
    // how a switch that owns one field used to drop the fields it does not own.
    expect(mocks.setRequestMonitoring).toHaveBeenCalledTimes(1);
    expect(mocks.setRequestMonitoring).toHaveBeenCalledWith(
      '/console/api/v2/cpamp',
      false,
      'admin-key'
    );
    expect(current?.enabled).toBe(false);
    // Sidebar entry and route gate read the same availability probe.
    expect(mocks.refreshPanelFeatureAvailability).toHaveBeenCalledTimes(1);
  });

  it('keeps the stored state and reports the failure when the write is rejected', async () => {
    mocks.setRequestMonitoring.mockRejectedValueOnce(new Error('cpa unreachable'));
    await mount();

    await act(async () => {
      await current!.setEnabled(false);
    });

    expect(current?.enabled).toBe(true);
    expect(current?.failed).toBe(true);
    expect(mocks.refreshPanelFeatureAvailability).not.toHaveBeenCalled();
  });

  it('never calls the service when no Manager service is available', async () => {
    mocks.managerServiceBase = '';
    await mount();

    await act(async () => {
      await current!.setEnabled(true);
    });

    expect(mocks.getManagerConfig).not.toHaveBeenCalled();
    expect(mocks.setRequestMonitoring).not.toHaveBeenCalled();
    expect(current?.writable).toBe(false);
    mocks.managerServiceBase = '/console/api/v2/cpamp';
  });

  it('ignores a slow initial GET that resolves after a PATCH has already completed', async () => {
    let resolveInitialRead!: (value: ManagerConfigResponse) => void;
    mocks.getManagerConfig.mockImplementationOnce(
      () =>
        new Promise<ManagerConfigResponse>((resolve) => {
          resolveInitialRead = resolve;
        })
    );

    await mount();
    expect(current?.loaded).toBe(false);

    await act(async () => {
      await current!.setEnabled(true);
    });
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(true);

    await act(async () => {
      resolveInitialRead(
        response({ ...stored, collector: { ...stored.collector, enabled: false } })
      );
      await Promise.resolve();
    });

    expect(current?.enabled).toBe(true);
  });

  it('hydrates synchronously from SWR on warm revisit and isolates scopes', async () => {
    await mount();
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(true);

    await act(async () => {
      await current!.setEnabled(false);
    });
    expect(current?.enabled).toBe(false);

    await act(async () => {
      renderer?.unmount();
    });
    mocks.getManagerConfig.mockReturnValueOnce(new Promise<ManagerConfigResponse>(() => {}));
    await act(async () => {
      renderer = create(<Probe />);
    });
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(false);

    mocks.managementKey = 'other-key';
    mocks.getManagerConfig.mockReturnValueOnce(new Promise<ManagerConfigResponse>(() => {}));
    await act(async () => {
      renderer?.update(<Probe />);
    });
    expect(current?.loaded).toBe(false);
    expect(current?.enabled).toBe(false);
    mocks.managementKey = 'admin-key';
  });

  it('drops a deferred PATCH result after an apiBase scope switch without blocking the new scope GET', async () => {
    let resolvePatchA!: (value: ManagerConfigResponse) => void;
    let resolveGetB!: (value: ManagerConfigResponse) => void;
    mocks.setRequestMonitoring.mockImplementationOnce(
      () =>
        new Promise<ManagerConfigResponse>((resolve) => {
          resolvePatchA = resolve;
        })
    );

    await mount();
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(true);

    let patchPromise!: Promise<void>;
    await act(async () => {
      patchPromise = current!.setEnabled(false);
      await Promise.resolve();
    });

    mocks.apiBase = 'https://cpa-b.test';
    mocks.getManagerConfig.mockImplementationOnce(
      () =>
        new Promise<ManagerConfigResponse>((resolve) => {
          resolveGetB = resolve;
        })
    );
    await act(async () => {
      renderer?.update(<Probe />);
      await Promise.resolve();
    });
    expect(current?.loaded).toBe(false);

    await act(async () => {
      resolvePatchA(response({ ...stored, collector: { ...stored.collector, enabled: false } }));
      await patchPromise;
      await Promise.resolve();
    });

    expect(current?.loaded).toBe(false);
    expect(mocks.refreshPanelFeatureAvailability).not.toHaveBeenCalled();
    expect(
      readSwrSnapshot<boolean>(
        buildSwrScopeKey(['https://cpa-a.test', '/console/api/v2/cpamp', 'admin-key']),
        ['request-monitoring-switch', '/console/api/v2/cpamp']
      )?.data
    ).toBe(true);

    await act(async () => {
      resolveGetB(response({ ...stored, collector: { ...stored.collector, enabled: true } }));
      await Promise.resolve();
    });
    expect(current?.loaded).toBe(true);
    expect(current?.enabled).toBe(true);
  });
});
