import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { UsageServiceStatus } from '@/services/api/usageService';
import { DatabaseStatusCard } from './components/DatabaseStatusCard';
import { SystemPage } from './SystemPage';

const mocks = vi.hoisted(() => {
  (
    globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  return {
    auth: {
      apiBase: 'https://a.test',
      managementKey: 'key-a',
      connectionStatus: 'connected' as const,
      sessionMode: undefined as string | undefined,
      logout: vi.fn(),
    },
    availability: {
      checking: false,
      managerServiceAvailable: true,
      managerServiceBase: 'https://manager.test',
    },
    status: vi.fn(),
    fetchConfig: vi.fn(async () => undefined),
    fetchModels: vi.fn(async () => []),
  };
});

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

vi.mock('react-router-dom', () => ({
  Link: ({ children }: { children: ReactNode }) => <a>{children}</a>,
}));

vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn(),
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => mocks.availability,
}));

vi.mock('./ManagerUpdates', () => ({
  useManagerUpdates: () => ({ available: false }),
}));

vi.mock('@/stores', () => {
  const useAuthStore = Object.assign(
    (selector?: (state: typeof mocks.auth) => unknown) =>
      selector ? selector(mocks.auth) : mocks.auth,
    {
      getState: () => mocks.auth,
      subscribe: () => () => undefined,
    }
  );
  const modelsState = {
    models: [],
    loading: false,
    error: null,
    cache: { data: [], timestamp: 1, apiBase: 'https://a.test', apiKey: 'key' },
    fetchModels: mocks.fetchModels,
  };
  const configState = {
    config: { apiKeys: ['key'] },
    fetchConfig: mocks.fetchConfig,
  };
  const notificationState = {
    showNotification: vi.fn(),
    showConfirmation: vi.fn(),
  };
  const themeState = { resolvedTheme: 'light' as const };
  return {
    useAuthStore,
    useConfigStore: (selector?: (state: typeof configState) => unknown) =>
      selector ? selector(configState) : configState,
    useModelsStore: (selector?: (state: typeof modelsState) => unknown) =>
      selector ? selector(modelsState) : modelsState,
    useNotificationStore: () => notificationState,
    useThemeStore: (selector?: (state: typeof themeState) => unknown) =>
      selector ? selector(themeState) : themeState,
  };
});

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/usageService')>();
  return {
    ...actual,
    usageServiceApi: {
      ...actual.usageServiceApi,
      getStatus: mocks.status,
    },
  };
});

const sampleStatus: UsageServiceStatus = {
  databaseMaintenance: {
    required: false,
    performanceDegraded: false,
    deferredIndexes: 0,
    offlineJobs: 0,
    reasons: [],
  },
  database: {
    databaseBytes: 1024 * 1024,
    walBytes: 64 * 1024,
    shmBytes: 4 * 1024,
    totalBytes: 1024 * 1024 + 68 * 1024,
    journalSizeLimitBytes: 10 * 1024 * 1024,
    checkpoint: {
      mode: 'passive',
      busy: 0,
      logFrames: 12,
      checkpointedFrames: 12,
      executedAtMs: 1_700_000_000_000,
      durationMs: 8,
    },
  },
};

describe('SystemPage database status SWR hydration', () => {
  let renderer: ReactTestRenderer;

  beforeEach(() => {
    vi.clearAllMocks();
    mocks.auth.apiBase = 'https://a.test';
    mocks.auth.managementKey = 'key-a';
    mocks.availability.checking = false;
    mocks.availability.managerServiceAvailable = true;
    mocks.availability.managerServiceBase = 'https://manager.test';
    mocks.fetchConfig.mockResolvedValue(undefined);
    mocks.fetchModels.mockResolvedValue([]);
    vi.stubGlobal('window', {
      setInterval: vi.fn(() => 1),
      clearInterval: vi.fn(),
    });
  });

  afterEach(async () => {
    await act(async () => {
      renderer?.unmount();
    });
    vi.unstubAllGlobals();
  });

  it('hydrates DatabaseStatusCard synchronously on warm revisit and isolates different credentials', async () => {
    let resolveInitial!: (value: UsageServiceStatus) => void;
    mocks.status
      .mockReturnValueOnce(
        new Promise<UsageServiceStatus>((resolve) => {
          resolveInitial = resolve;
        })
      )
      .mockReturnValue(new Promise<UsageServiceStatus>(() => {}));

    await act(async () => {
      renderer = create(<SystemPage />);
    });
    const coldCard = renderer.root.findByType(DatabaseStatusCard);
    expect(coldCard.props.status).toBeNull();
    expect(coldCard.props.loading).toBe(true);

    await act(async () => {
      resolveInitial(sampleStatus);
      await Promise.resolve();
    });
    const settledCard = renderer.root.findByType(DatabaseStatusCard);
    expect(settledCard.props.status).toEqual(sampleStatus);
    expect(settledCard.props.loading).toBe(false);

    // Warm revisit with the same connection scope renders cached databaseStatus on frame 1.
    await act(async () => {
      renderer.unmount();
    });
    await act(async () => {
      renderer = create(<SystemPage />);
    });
    const warmCard = renderer.root.findByType(DatabaseStatusCard);
    expect(warmCard.props.status).toEqual(sampleStatus);
    expect(warmCard.props.loading).toBe(false);

    // Switching connection scope does not reuse the previous credential's snapshot.
    mocks.auth.managementKey = 'key-b';
    await act(async () => {
      renderer.update(<SystemPage />);
    });
    const switchedCard = renderer.root.findByType(DatabaseStatusCard);
    expect(switchedCard.props.status).toBeNull();
    expect(switchedCard.props.loading).toBe(true);
  });
});
