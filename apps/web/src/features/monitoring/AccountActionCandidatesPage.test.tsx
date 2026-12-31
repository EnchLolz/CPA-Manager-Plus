import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PaginationFooter } from '@/components/common/PaginationFooter';
import { SegmentedTabs } from '@/components/ui/SegmentedTabs';
import type { AccountActionCandidate } from '@/services/api/usageService';
import { ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY } from './accountActionCandidatesUiState';
import { AccountActionCandidatesPage } from './AccountActionCandidatesPage';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const mocks = vi.hoisted(() => ({
  listCandidates: vi.fn(),
  showNotification: vi.fn(),
  showConfirmation: vi.fn(),
  t: (key: string) => key,
  featureAvailability: {
    checking: false,
    managerServiceAvailable: true,
    managerServiceBase: 'http://manager.local:8318',
    requestMonitoringAvailable: true,
  },
  notificationStore: {
    showNotification: vi.fn(),
    showConfirmation: vi.fn(),
  },
}));

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => undefined },
  useTranslation: () => ({ t: mocks.t }),
}));

vi.mock('@/hooks/useHeaderRefresh', () => ({
  useHeaderRefresh: vi.fn(),
}));

vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => mocks.featureAvailability,
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector: (state: { apiBase: string; managementKey: string }) => unknown) =>
    selector({
      apiBase: 'http://cpa.local:8317',
      managementKey: 'manager-key',
    }),
  useNotificationStore: () => mocks.notificationStore,
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/usageService')>();
  return {
    ...actual,
    usageServiceApi: {
      ...actual.usageServiceApi,
      listAccountActionCandidates: mocks.listCandidates,
    },
  };
});

const createCandidate = (index: number): AccountActionCandidate => ({
  id: index + 1,
  provider: 'codex',
  authFileName: `codex-${index + 1}.json`,
  authLabel: `Account ${index + 1}`,
  accountSnapshot: `user-${index + 1}@example.com`,
  accountIdSnapshot: `acct-${index + 1}`,
  authIndex: `idx-${index + 1}`,
  actionType: 'disable',
  status: 'ignored',
  reason: 'quota exhausted',
  reasonCode: 'quota_exhausted',
  hitCount: 1,
  firstSeenAtMs: 1_000,
  lastSeenAtMs: 2_000 + index,
  createdAtMs: 1_000,
  updatedAtMs: 2_000,
});

const originalWindow = (globalThis as { window?: unknown }).window;

describe('AccountActionCandidatesPage UI state persistence', () => {
  let renderer: ReactTestRenderer | null = null;
  let store: Map<string, string>;

  beforeEach(() => {
    store = new Map<string, string>();
    (globalThis as { window?: unknown }).window = {
      localStorage: {
        getItem: (key: string) => (store.has(key) ? (store.get(key) as string) : null),
        setItem: (key: string, value: string) => {
          store.set(key, value);
        },
        removeItem: (key: string) => {
          store.delete(key);
        },
      },
    };
    mocks.listCandidates.mockReset();
    mocks.listCandidates.mockResolvedValue({
      items: Array.from({ length: 60 }, (_, index) => createCandidate(index)),
      pendingCount: 3,
    });
  });

  afterEach(async () => {
    if (renderer) {
      const current = renderer;
      renderer = null;
      await act(async () => {
        current.unmount();
      });
    }
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      (globalThis as { window?: unknown }).window = originalWindow;
    }
  });

  it('restores filter and pageSize from localStorage and persists updates across remounts', async () => {
    store.set(
      ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY,
      JSON.stringify({
        filter: 'ignored',
        pageSize: 50,
      })
    );

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <AccountActionCandidatesPage />
        </MemoryRouter>
      );
      await Promise.resolve();
    });

    expect(mocks.listCandidates).toHaveBeenCalledWith(
      'http://manager.local:8318',
      'manager-key',
      'ignored',
      200
    );
    expect(renderer!.root.findByType(SegmentedTabs).props.activeTab).toBe('ignored');
    expect(renderer!.root.findByType(PaginationFooter).props.pageSize).toBe(50);

    await act(async () => {
      renderer!.root.findByType(SegmentedTabs).props.onChange('resolved');
      renderer!.root.findByType(PaginationFooter).props.onPageSizeChange?.(100);
      await Promise.resolve();
    });

    expect(
      JSON.parse(store.get(ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY) ?? '{}')
    ).toEqual({
      filter: 'resolved',
      pageSize: 100,
    });

    await act(async () => {
      renderer!.unmount();
      renderer = null;
    });

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <AccountActionCandidatesPage />
        </MemoryRouter>
      );
      await Promise.resolve();
    });

    expect(renderer!.root.findByType(SegmentedTabs).props.activeTab).toBe('resolved');
    expect(renderer!.root.findByType(PaginationFooter).props.pageSize).toBe(100);
  });

  it('falls back safely when stored UI state is malformed', async () => {
    store.set(ACCOUNT_ACTION_CANDIDATES_UI_STATE_STORAGE_KEY, '{invalid');

    await act(async () => {
      renderer = create(
        <MemoryRouter>
          <AccountActionCandidatesPage />
        </MemoryRouter>
      );
      await Promise.resolve();
    });

    expect(renderer!.root.findByType(SegmentedTabs).props.activeTab).toBe('pending');
    expect(renderer!.root.findByType(PaginationFooter).props.pageSize).toBe(20);
  });
});
