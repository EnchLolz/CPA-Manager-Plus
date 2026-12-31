import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ToggleSwitch } from '@/components/ui/ToggleSwitch';
import type {
  AccountProcessingPolicy,
  AccountProcessingPolicyPatch,
} from '@/services/api/usageService';
import { buildSwrScopeKey, clearSwrCache, readSwrSnapshot } from '@/services/cache/swrCache';
import { AccountProcessingPolicySection } from './AccountProcessingPolicySection';

const mocks = vi.hoisted(() => {
  (
    globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  return {
    auth: {
      apiBase: 'https://cpa.test',
      managementKey: 'key-a',
    },
    managerServiceBase: 'https://manager.test',
    getPolicy: vi.fn<(base: string, key?: string) => Promise<AccountProcessingPolicy>>(),
    updatePolicy: vi.fn<
      (
        base: string,
        key: string,
        patch: AccountProcessingPolicyPatch
      ) => Promise<AccountProcessingPolicy>
    >(),
    showNotification: vi.fn(),
    t: (key: string, options?: { returnObjects?: boolean; defaultValue?: string }) =>
      options?.returnObjects ? [] : (options?.defaultValue ?? key),
  };
});

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: mocks.t,
  }),
}));
vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    managerServiceBase: mocks.managerServiceBase,
  }),
}));

vi.mock('@/services/api/usageService', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/services/api/usageService')>();
  return {
    ...actual,
    usageServiceApi: {
      ...actual.usageServiceApi,
      getAccountProcessingPolicy: mocks.getPolicy,
      updateAccountProcessingPolicy: mocks.updatePolicy,
    },
  };
});

vi.mock('@/stores', () => {
  const notificationState = {
    showNotification: mocks.showNotification,
  };
  return {
    useAuthStore: (selector: (state: typeof mocks.auth) => unknown) => selector(mocks.auth),
    useNotificationStore: () => notificationState,
  };
});
function makePolicy(overrides?: {
  cooldown?: boolean;
  queue?: boolean;
  autoDisable?: boolean;
}): AccountProcessingPolicy {
  const cooldown = overrides?.cooldown ?? true;
  const queue = overrides?.queue ?? false;
  const autoDisable = overrides?.autoDisable ?? false;
  return {
    source: 'database',
    codexQuotaCooldown: {
      enabled: cooldown,
      configured: cooldown,
      source: 'database',
      locked: false,
      envKey: 'CODEX_QUOTA_COOLDOWN',
      configFileKey: 'codexQuotaCooldownEnabled',
    },
    authIssueQueue: {
      enabled: queue,
      configured: queue,
      source: 'database',
      locked: false,
      envKey: 'AUTH_ISSUE_QUEUE',
      configFileKey: 'authIssueQueueEnabled',
    },
    authIssueAutoDisable: {
      enabled: autoDisable,
      configured: autoDisable,
      source: 'database',
      locked: false,
      envKey: 'AUTH_ISSUE_AUTO_DISABLE',
      configFileKey: 'authIssueAutoDisableEnabled',
      dependsOn: 'authIssueQueue',
    },
  };
}

function renderSection(): ReactTestRenderer {
  let renderer!: ReactTestRenderer;
  act(() => {
    renderer = create(
      <MemoryRouter>
        <AccountProcessingPolicySection />
      </MemoryRouter>
    );
  });
  return renderer;
}

describe('AccountProcessingPolicySection SWR hydration', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(() => {
    clearSwrCache();
    mocks.getPolicy.mockReset();
    mocks.updatePolicy.mockReset();
    mocks.showNotification.mockClear();
    mocks.auth.apiBase = 'https://cpa.test';
    mocks.auth.managementKey = 'key-a';
    mocks.managerServiceBase = 'https://manager.test';
  });
  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('reserves a cold skeleton with delayed reveal, then hydrates synchronously on warm revisit and isolates scopes', async () => {
    let resolveInitial!: (value: AccountProcessingPolicy) => void;
    mocks.getPolicy.mockReturnValueOnce(
      new Promise<AccountProcessingPolicy>((resolve) => {
        resolveInitial = resolve;
      })
    );

    renderer = renderSection();
    expect(
      renderer.root.findAllByProps({ 'data-testid': 'account-policy-skeleton' })
    ).toHaveLength(1);
    const skeleton = renderer.root.findByProps({
      'data-testid': 'account-policy-loading-skeleton',
    });
    expect(skeleton.props['data-skeleton-immediate']).toBeUndefined();
    expect(renderer.root.findAllByType(ToggleSwitch)).toHaveLength(0);

    await act(async () => {
      resolveInitial(makePolicy({ cooldown: true, queue: true, autoDisable: false }));
      await Promise.resolve();
    });
    expect(
      renderer.root.findAllByProps({ 'data-testid': 'account-policy-skeleton' })
    ).toHaveLength(0);
    expect(renderer.root.findAllByType(ToggleSwitch).map((n) => n.props.checked)).toEqual([
      true,
      true,
      false,
    ]);

    await act(async () => {
      renderer?.unmount();
    });
    mocks.getPolicy.mockReturnValueOnce(new Promise<AccountProcessingPolicy>(() => {}));
    renderer = renderSection();

    expect(
      renderer.root.findAllByProps({ 'data-testid': 'account-policy-skeleton' })
    ).toHaveLength(0);
    const warmToggles = renderer.root.findAllByType(ToggleSwitch);
    expect(warmToggles.map((n) => n.props.checked)).toEqual([true, true, false]);
    expect(warmToggles.every((n) => !n.props.disabled)).toBe(true);

    // Switching scope does not reuse the previous credential's policy snapshot.
    mocks.auth.managementKey = 'key-b';
    mocks.getPolicy.mockReturnValueOnce(new Promise<AccountProcessingPolicy>(() => {}));
    await act(async () => {
      renderer?.update(
        <MemoryRouter>
          <AccountProcessingPolicySection />
        </MemoryRouter>
      );
    });
    expect(
      renderer.root.findAllByProps({ 'data-testid': 'account-policy-skeleton' })
    ).toHaveLength(1);
    expect(renderer.root.findAllByType(ToggleSwitch)).toHaveLength(0);
  });

  it('writes policy updates back to SWR and invalidates on explicit refresh and auth errors', async () => {
    const scopeKey = buildSwrScopeKey([
      mocks.auth.apiBase,
      mocks.auth.managementKey,
      mocks.managerServiceBase,
    ]);
    const queryKey = ['account-processing-policy', mocks.managerServiceBase] as const;

    mocks.getPolicy.mockResolvedValueOnce(
      makePolicy({ cooldown: true, queue: false, autoDisable: false })
    );
    mocks.updatePolicy.mockResolvedValueOnce(
      makePolicy({ cooldown: false, queue: false, autoDisable: false })
    );

    renderer = renderSection();
    await act(async () => {
      await Promise.resolve();
    });

    await act(async () => {
      renderer!.root.findAllByType(ToggleSwitch)[0].props.onChange(false);
      await Promise.resolve();
    });
    expect(readSwrSnapshot<AccountProcessingPolicy>(scopeKey, queryKey)?.data.codexQuotaCooldown.enabled).toBe(
      false
    );

    // Explicit refresh marks snapshot stale while keeping toggles visible and disabled.
    let rejectRefresh!: (err: unknown) => void;
    mocks.getPolicy.mockReturnValueOnce(
      new Promise<AccountProcessingPolicy>((_, reject) => {
        rejectRefresh = reject;
      })
    );
    const refreshBtn = renderer.root
      .findAllByType('button')
      .find((node) =>
        node
          .findAll((candidate) => typeof candidate.type === 'string')
          .flatMap((el) => el.children)
          .filter((child): child is string => typeof child === 'string')
          .join('')
          .includes('Refresh')
      )!;
    let pendingRefresh!: Promise<unknown>;
    act(() => {
      pendingRefresh = refreshBtn.props.onClick();
    });
    expect(readSwrSnapshot<AccountProcessingPolicy>(scopeKey, queryKey)?.isStale).toBe(true);
    const afterClickToggles = renderer.root.findAllByType(ToggleSwitch);
    expect(afterClickToggles.map((n) => n.props.disabled)).toEqual([true, true, true]);
    await act(async () => {
      rejectRefresh(new Error('offline'));
      await pendingRefresh;
    });

    // Fresh cache becomes stale immediately on an auth error.
    await act(async () => {
      renderer?.unmount();
    });
    mocks.getPolicy.mockResolvedValueOnce(
      makePolicy({ cooldown: false, queue: false, autoDisable: false })
    );
    renderer = renderSection();
    await act(async () => {
      await Promise.resolve();
    });
    expect(readSwrSnapshot<AccountProcessingPolicy>(scopeKey, queryKey)?.isStale).toBe(false);

    await act(async () => {
      renderer?.unmount();
    });
    mocks.getPolicy.mockRejectedValueOnce(Object.assign(new Error('forbidden'), { status: 403 }));
    renderer = renderSection();
    await act(async () => {
      await Promise.resolve();
    });
    expect(readSwrSnapshot<AccountProcessingPolicy>(scopeKey, queryKey)?.isStale).toBe(true);
  });
});
