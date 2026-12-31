import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { useLayoutEffect } from 'react';
import { MemoryRouter, useNavigate, type NavigateFunction } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ManagerUpdates, useManagerUpdates } from './ManagerUpdates';
import type { ReleaseInfo, UpdateStatus } from './managerUpdateApi';

const mocks = vi.hoisted(() => ({ request: vi.fn(), available: true }));
vi.mock('@/stores', () => ({
  useAuthStore: (select: (s: unknown) => unknown) =>
    select({ isAuthenticated: true, managementKey: 'test' }),
}));
vi.mock('@/hooks/usePanelFeatureAvailability', () => ({
  usePanelFeatureAvailability: () => ({
    managerServiceAvailable: mocks.available,
    managerServiceBase: 'http://manager.test',
  }),
}));
vi.mock('./managerUpdateApi', () => ({ managerUpdateRequest: mocks.request }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let renderer: ReactTestRenderer | undefined;
let controls: ReturnType<typeof useManagerUpdates>;
let navigate: NavigateFunction;
function Consumer() {
  const value = useManagerUpdates();
  const go = useNavigate();
  useLayoutEffect(() => {
    controls = value;
    navigate = go;
  }, [value, go]);
  return null;
}
const info = (tag: string) => {
  const versionTag = tag.replace(/^v/, '');
  const slimDigest = 'sha256:' + '1'.repeat(64);
  const fullDigest = 'sha256:' + '2'.repeat(64);
  return {
    schema_version: 2,
    release: { version: tag, stage: 'stable', source_commit: 'a'.repeat(40) },
    content: { summary: { en: tag, zh: tag }, notes: {} },
    update: {
      breaking: false,
      migration_required: false,
      minimum_direct_upgrade_version: null,
      upgrade_guide_url: 'https://github.com/cpamp-hq/cpamp/releases/tag/' + tag,
    },
    distribution: {
      docker: {
        version_tag: versionTag,
        images: [
          {
            role: 'slim',
            name: 'seakee/cpamp',
            tag: versionTag,
            digest: slimDigest,
            platforms: ['linux/amd64'],
          },
          {
            role: 'full',
            name: 'seakee/cpamp',
            tag: versionTag + '-full',
            digest: fullDigest,
            platforms: ['linux/amd64'],
          },
          {
            role: 'slim',
            name: 'ghcr.io/cpamp-hq/cpamp',
            tag: versionTag,
            digest: slimDigest,
            platforms: ['linux/amd64'],
          },
          {
            role: 'full',
            name: 'ghcr.io/cpamp-hq/cpamp',
            tag: versionTag + '-full',
            digest: fullDigest,
            platforms: ['linux/amd64'],
          },
        ],
      },
      native: { assets: ['cpamp-native-v2_' + tag + '_linux_amd64.tar.gz'] },
    },
    compatibility: { minimum_cpa_version: null },
  } as ReleaseInfo;
};
let target: ReleaseInfo;
let claimed: Set<string>;
beforeEach(() => {
  mocks.available = true;
  target = info('v2.0.0');
  claimed = new Set();
  vi.stubGlobal('window', { setInterval: vi.fn(() => 1), clearInterval: vi.fn() });
  vi.stubGlobal('document', {
    visibilityState: 'visible',
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
  mocks.request.mockImplementation(async (_base, _key, suffix = '') => {
    if (suffix === '/notification') {
      if (claimed.has(target.release.version)) return null;
      claimed.add(target.release.version);
      return target;
    }
    if (suffix === '/dismiss') return { ok: true };
    return {
      state: 'update_available',
      target,
      stale: false,
      channel_preference: 'stable',
    } as UpdateStatus;
  });
});
afterEach(async () => {
  if (renderer) await act(async () => renderer?.unmount());
  renderer = undefined;
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});
async function mount(initialPath = '/') {
  await act(async () => {
    renderer = create(
      <MemoryRouter initialEntries={[initialPath]}>
        <ManagerUpdates>
          <Consumer />
        </ManagerUpdates>
      </MemoryRouter>
    );
  });
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}
describe('one-time update notification', () => {
  it('opens the internal update page from the notice and does not repeat on return', async () => {
    await mount();
    const link = renderer!.root.findByType('a');
    expect(link.props.href).toBe('/system/updates');
    expect(link.props.target).toBeUndefined();
    await act(async () => {
      link.props.onClick({ button: 0, defaultPrevented: false, preventDefault: vi.fn() });
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      await navigate('/');
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    expect(window.setInterval).toHaveBeenCalledTimes(1);
  });

  it('records a version viewed on the update page without displaying a notice', async () => {
    await mount('/system/updates');
    expect(claimed.has(target.release.version)).toBe(true);
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      await navigate('/');
      await controls.check();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
  });

  it.each(['/', '/system/updates'])(
    'does not surface a delayed claim after viewing details from %s',
    async (initialPath) => {
      const pending = deferred<ReleaseInfo>();
      mocks.request.mockImplementation(async (_base, _key, suffix = '') =>
        suffix === '/notification'
          ? pending.promise
          : ({ state: 'update_available', target, stale: false } as UpdateStatus)
      );
      await mount(initialPath);
      if (initialPath === '/') {
        await act(async () => {
          await navigate('/system/updates');
        });
      }
      await act(async () => {
        await navigate('/');
      });
      await act(async () => {
        pending.resolve(target);
      });
      expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    }
  );

  it('dismisses immediately and does not repeat after manual check or remount; a new tag may notify', async () => {
    await mount();
    expect(renderer!.root.findAllByType('aside')).toHaveLength(1);
    await act(async () => {
      renderer!.root.findByType('button').props.onClick();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      await controls.check();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      renderer!.unmount();
    });
    await mount();
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    target = info('v2.0.1');
    await act(async () => {
      await controls.check();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(1);
  });
  it('does not consume a notification while hidden or without a Manager', async () => {
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true });
    await mount();
    expect(claimed.size).toBe(0);
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      renderer!.unmount();
    });
    mocks.available = false;
    mocks.request.mockClear();
    await mount();
    expect(mocks.request).not.toHaveBeenCalled();
  });
  it('discards a claim from the previous channel and can notify the new target', async () => {
    const pending = deferred<ReleaseInfo>();
    const previous = info('v2.1.0-beta.1');
    target = previous;
    let claims = 0;
    mocks.request.mockImplementation(async (_base, _key, suffix = '') => {
      if (suffix === '/notification') return ++claims === 1 ? pending.promise : target;
      return { state: 'update_available', target, stale: false } as UpdateStatus;
    });
    await mount();
    target = info('v2.0.0');
    await act(async () => {
      await controls.setChannel('stable');
    });
    await act(async () => {
      pending.resolve(previous);
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      await controls.check();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(1);
    expect(renderer!.root.findByType('p').children).toEqual(['v2.0.0']);
  });
  it('retains a valid claim across polling of the same target', async () => {
    const pending = deferred<ReleaseInfo>();
    mocks.request.mockImplementation(async (_base, _key, suffix = '') =>
      suffix === '/notification'
        ? pending.promise
        : ({ state: 'update_available', target, stale: false } as UpdateStatus)
    );
    await mount();
    await act(async () => {
      (vi.mocked(window.setInterval).mock.calls[0][0] as () => void)();
    });
    await act(async () => {
      pending.resolve(target);
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(1);
  });
  it('ignores an earlier failed read after a successful channel change', async () => {
    const pending = deferred<UpdateStatus>();
    mocks.request.mockImplementation(async (_base, _key, suffix = '') => {
      if (!suffix) return pending.promise;
      if (suffix === '/notification') return null;
      return { state: 'update_available', target, stale: false } as UpdateStatus;
    });
    await mount();
    await act(async () => {
      await controls.setChannel('beta');
    });
    await act(async () => {
      pending.reject(new Error('old request failed'));
    });
    expect(controls.error).toBe(false);
  });
  it('pauses polling while a channel mutation is pending', async () => {
    await mount();
    const pending = deferred<UpdateStatus>();
    mocks.request.mockImplementation((_base, _key, suffix = '') =>
      suffix === '/channel' ? pending.promise : Promise.resolve(null)
    );
    let changed!: Promise<void>;
    await act(async () => {
      changed = controls.setChannel('beta');
    });
    mocks.request.mockClear();
    await act(async () => {
      (vi.mocked(window.setInterval).mock.calls[0][0] as () => void)();
    });
    expect(mocks.request).not.toHaveBeenCalled();
    await act(async () => {
      pending.resolve({ state: 'update_available', target, stale: false } as UpdateStatus);
      await changed;
    });
    expect(controls.busy).toBe(false);
  });
  it('removes an open notice when cached information becomes stale', async () => {
    await mount();
    mocks.request.mockResolvedValue({
      state: 'update_available',
      target,
      stale: true,
    } as UpdateStatus);
    await act(async () => {
      await controls.check();
    });
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
  });

  it('removes an open notice on a failed check and does not repeat it after recovery', async () => {
    await mount();
    mocks.request.mockRejectedValueOnce(new Error('offline'));
    await act(async () => {
      await controls.check();
    });
    expect(controls.error).toBe(true);
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
    await act(async () => {
      await controls.check();
    });
    expect(controls.error).toBe(false);
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
  });

  it('does not restore an in-flight notice after a newer check fails', async () => {
    const pending = deferred<ReleaseInfo>();
    mocks.request.mockImplementation(async (_base, _key, suffix = '') => {
      if (suffix === '/notification') return pending.promise;
      if (suffix === '/check') throw new Error('offline');
      return { state: 'update_available', target, stale: false } as UpdateStatus;
    });
    await mount();
    await act(async () => {
      await controls.check();
    });
    await act(async () => {
      pending.resolve(target);
    });
    expect(controls.error).toBe(true);
    expect(renderer!.root.findAllByType('aside')).toHaveLength(0);
  });

  it('exposes connection and self_update fields from status', async () => {
    mocks.request.mockResolvedValue({
      current_version: 'v2.0.0-beta.2',
      base_image_version: 'v2.0.0-beta.1',
      active_slot: 'v2.0.0-beta.2',
      state: 'up_to_date',
      stale: false,
      self_update: {
        supported: true,
        state: 'committed',
        active_slot: 'v2.0.0-beta.2',
        base_version: 'v2.0.0-beta.1',
        rollback_available: true,
        rollback_target_version: 'v2.0.0-beta.1',
        rollback_same_schema: true,
        rollback_blocked_reason: '',
        staged_slots: ['v2.0.0-beta.2'],
        prepare_operation: null,
        last_failure_code: '',
        last_rolled_back_slot: '',
        cdn_presets: ['https://ghfast.top/', 'https://gh-proxy.com/'],
      },
    } as UpdateStatus);
    await mount();
    expect(controls.status?.active_slot).toBe('v2.0.0-beta.2');
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.connection).toEqual({
      base: 'http://manager.test',
      key: 'test',
    });
  });

  it('preserves structured HTTP 503 persistence_failed errorCode through useManagerUpdates', async () => {
    const err503 = Object.assign(new Error('Request failed with status code 503'), {
      isAxiosError: true,
      response: {
        status: 503,
        data: { code: 'persistence_failed', error: 'update state unavailable' },
      },
    });
    mocks.request.mockRejectedValueOnce(err503);
    await mount();
    expect(controls.error).toBe(true);
    expect(controls.errorCode).toBe('persistence_failed');
  });

  it('prevents a delayed provider GET returning terminal attempt A from overwriting newer pending attempt B published by a direct observation', async () => {
    const attemptA = 'attempt-aaaaaaaaaaaaaaaa';
    const attemptB = 'attempt-bbbbbbbbbbbbbbbb';
    const baseSelf = {
      supported: true,
      state: 'committed' as const,
      active_slot: 'v2.0.0-beta.2',
      base_version: 'v2.0.0-beta.1',
      rollback_available: false,
      rollback_target_version: 'v2.0.0-beta.1',
      rollback_same_schema: true,
      rollback_blocked_reason: '',
      staged_slots: ['v2.0.0-beta.2'],
      prepare_operation: null,
      last_failure_code: '',
      last_rolled_back_slot: '',
      active_attempt_id: '',
      last_attempt_id: attemptA,
      cdn_presets: ['https://ghfast.top/', 'https://gh-proxy.com/'],
    };
    await mount();

    let resolveDelayedProviderGet!: (value: UpdateStatus) => void;
    mocks.request.mockImplementationOnce(
      () =>
        new Promise<UpdateStatus>((resolve) => {
          resolveDelayedProviderGet = resolve;
        })
    );

    // 1) Provider refresh starts first and is delayed in flight (will return terminal attempt A).
    let refreshPromise!: Promise<void>;
    await act(async () => {
      refreshPromise = controls.refresh();
    });

    // 2) Direct observation (e.g. standalone poll) starts afterward and publishes pending attempt B first.
    await act(async () => {
      const token = controls.beginSelfUpdateObservation!();
      const accepted = controls.commitSelfUpdateObservation!(token, {
        ...baseSelf,
        active_attempt_id: attemptB,
      });
      expect(accepted).toBe(true);
    });
    expect(controls.status?.self_update?.active_attempt_id).toBe(attemptB);

    // 3) Delayed provider GET finally arrives with older terminal attempt A -> MUST preserve pending attempt B!
    await act(async () => {
      resolveDelayedProviderGet({
        state: 'up_to_date',
        stale: false,
        channel_preference: 'beta',
        self_update: {
          ...baseSelf,
          active_attempt_id: '',
          last_attempt_id: attemptA,
        },
      } as UpdateStatus);
      await refreshPromise;
    });
    expect(controls.status?.self_update?.active_attempt_id).toBe(attemptB);
    expect(controls.getLatestVerifiedSelfUpdate!()?.active_attempt_id).toBe(attemptB);
  });

  it('overlays the newest degraded observation_error and activation_operation onto the cached verified self_update', async () => {
    const cached = {
      supported: true,
      state: 'committed' as const,
      active_slot: 'v2.0.0-beta.2',
      base_version: 'v2.0.0-beta.1',
      running_version: 'v2.0.0-beta.2',
      rollback_available: true,
      rollback_target_version: 'v2.0.0-beta.1',
      rollback_same_schema: true,
      rollback_blocked_reason: '',
      staged_slots: ['v2.0.0-beta.2', 'v2.0.0-beta.3'],
      prepare_operation: null,
      last_failure_code: '',
      last_rolled_back_slot: '',
      active_attempt_id: '',
      last_attempt_id: 'attempt-aaaaaaaaaaaaaaaa',
      cdn_presets: ['https://ghfast.top/', 'https://gh-proxy.com/'],
      capabilities: ['async_activation_v1'],
    };
    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: cached,
    } as unknown as UpdateStatus);
    await mount();
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.status?.self_update?.staged_slots).toEqual([
      'v2.0.0-beta.2',
      'v2.0.0-beta.3',
    ]);

    // Degraded launcher snapshot: the observation fields must survive the cache fallback.
    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: {
        supported: false,
        state: '',
        active_slot: '',
        base_version: '',
        rollback_available: false,
        rollback_target_version: '',
        rollback_same_schema: false,
        rollback_blocked_reason: '',
        staged_slots: [],
        prepare_operation: null,
        last_failure_code: 'launcher_unavailable',
        last_rolled_back_slot: '',
        cdn_presets: [],
        observation_error: 'launcher_unavailable',
        activation_operation: {
          attempt_id: 'attempt-bbbbbbbbbbbbbbbb',
          target_version: 'v2.0.0-beta.3',
          phase: 'snapshotting',
          revision: 3,
          started_at: '2026-12-20T10:00:00Z',
          phase_started_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
        },
      },
    } as unknown as UpdateStatus);
    await act(async () => {
      await controls.refresh();
    });
    const degraded = controls.status?.self_update;
    expect(degraded?.supported).toBe(false);
    expect(degraded?.observation_error).toBe('launcher_unavailable');
    expect(degraded?.last_failure_code).toBe('launcher_unavailable');
    expect(degraded?.activation_operation?.attempt_id).toBe('attempt-bbbbbbbbbbbbbbbb');
    expect(degraded?.activation_operation?.phase).toBe('snapshotting');
    // Static slot projection from the verified snapshot is preserved.
    expect(degraded?.staged_slots).toEqual(['v2.0.0-beta.2', 'v2.0.0-beta.3']);
    expect(degraded?.active_slot).toBe('v2.0.0-beta.2');
    expect(degraded?.rollback_target_version).toBe('v2.0.0-beta.1');
    expect(degraded?.capabilities).toEqual(['async_activation_v1']);

    // A later bare degraded response (no observation fields) falls back to the cache.
    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: {
        supported: false,
        state: '',
        active_slot: '',
        base_version: '',
        rollback_available: false,
        rollback_target_version: '',
        rollback_same_schema: false,
        rollback_blocked_reason: '',
        staged_slots: [],
        prepare_operation: null,
        last_failure_code: '',
        last_rolled_back_slot: '',
        cdn_presets: [],
      },
    } as unknown as UpdateStatus);
    await act(async () => {
      await controls.refresh();
    });
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.status?.self_update?.staged_slots).toEqual([
      'v2.0.0-beta.2',
      'v2.0.0-beta.3',
    ]);
    expect(controls.getLatestVerifiedSelfUpdate!()?.staged_slots).toEqual([
      'v2.0.0-beta.2',
      'v2.0.0-beta.3',
    ]);
  });

  it('clears degraded observation_error when a later verified supported observation arrives without it', async () => {
    const cached = {
      supported: true,
      state: 'none' as const,
      active_slot: '',
      base_version: 'v2.0.0-beta.1',
      rollback_available: false,
      rollback_target_version: '',
      rollback_same_schema: true,
      rollback_blocked_reason: '',
      staged_slots: ['v2.0.0-beta.2'],
      prepare_operation: null,
      last_failure_code: '',
      last_rolled_back_slot: '',
      cdn_presets: [],
    };
    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: cached,
    } as unknown as UpdateStatus);
    await mount();

    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: {
        ...cached,
        supported: false,
        state: '',
        observation_error: 'launcher_unavailable',
        activation_operation: {
          attempt_id: 'attempt-cccccccccccccccc',
          target_version: 'v2.0.0-beta.2',
          phase: 'verifying_snapshot',
          revision: 4,
          started_at: '2026-12-20T10:00:00Z',
          phase_started_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
        },
      },
    } as unknown as UpdateStatus);
    await act(async () => {
      await controls.refresh();
    });
    expect(controls.status?.self_update?.supported).toBe(false);
    expect(controls.status?.self_update?.observation_error).toBe('launcher_unavailable');
    expect(controls.status?.self_update?.activation_operation?.phase).toBe('verifying_snapshot');

    // Once Launcher recovers, Go omits observation_error (omitempty) on the verified response;
    // committing that newer verified snapshot must clear the stale degraded banner.
    await act(async () => {
      const token = controls.beginSelfUpdateObservation!();
      const accepted = controls.commitSelfUpdateObservation!(token, {
        ...cached,
        supported: true,
        activation_operation: null,
      });
      expect(accepted).toBe(true);
    });
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.status?.self_update?.observation_error).toBeUndefined();
    expect(controls.status?.self_update?.activation_operation).toBeNull();
  });

  it('prevents a stale delayed GET carrying activation_operation or observation_error from overwriting a newer direct observation', async () => {
    const baseSelf = {
      supported: true,
      state: 'committed' as const,
      active_slot: 'v2.0.0-beta.2',
      base_version: 'v2.0.0-beta.1',
      rollback_available: false,
      rollback_target_version: '',
      rollback_same_schema: true,
      rollback_blocked_reason: '',
      staged_slots: ['v2.0.0-beta.3'],
      prepare_operation: null,
      last_failure_code: '',
      last_rolled_back_slot: '',
      cdn_presets: [],
    };
    mocks.request.mockResolvedValueOnce({
      state: 'up_to_date',
      stale: false,
      channel_preference: 'beta',
      self_update: baseSelf,
    } as unknown as UpdateStatus);
    await mount();
    const createDeferred = <T,>() => {
      let resolve!: (value: T) => void;
      const promise = new Promise<T>((res) => {
        resolve = res;
      });
      return { promise, resolve };
    };

    // 1. Start a Provider GET that will lag behind a newer direct observation.
    const delayedVerified = createDeferred<UpdateStatus>();
    mocks.request.mockImplementationOnce(() => delayedVerified.promise);
    let delayedVerifiedPromise!: Promise<void>;
    await act(async () => {
      delayedVerifiedPromise = controls.refresh();
    });

    // Newer direct observation commits attempt B (supported: true, no observation_error).
    await act(async () => {
      const token = controls.beginSelfUpdateObservation!();
      const accepted = controls.commitSelfUpdateObservation!(token, {
        ...baseSelf,
        activation_operation: {
          attempt_id: 'attempt-bbbbbbbbbbbbbbbb',
          target_version: 'v2.0.0-beta.3',
          phase: 'verifying_snapshot',
          revision: 5,
          started_at: '2026-12-20T10:00:00Z',
          phase_started_at: '2026-12-20T10:00:05Z',
          updated_at: '2026-12-20T10:00:05Z',
        },
      });
      expect(accepted).toBe(true);
    });

    // Stale GET resolves with supported: true + older attempt A. Must NOT flip supported:false or regress to attempt A.
    await act(async () => {
      delayedVerified.resolve({
        state: 'up_to_date',
        stale: false,
        channel_preference: 'beta',
        self_update: {
          ...baseSelf,
          supported: true,
          activation_operation: {
            attempt_id: 'attempt-aaaaaaaaaaaaaaaa',
            target_version: 'v2.0.0-beta.3',
            phase: 'snapshotting',
            revision: 2,
            started_at: '2026-12-20T10:00:00Z',
            phase_started_at: '2026-12-20T10:00:01Z',
            updated_at: '2026-12-20T10:00:01Z',
          },
        },
      } as unknown as UpdateStatus);
      await delayedVerifiedPromise;
    });
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.status?.self_update?.activation_operation?.attempt_id).toBe(
      'attempt-bbbbbbbbbbbbbbbb'
    );
    expect(controls.status?.self_update?.observation_error).toBeUndefined();

    // 2. Start another lagging GET that resolves with a stale degraded observation_error after recovery.
    const delayedDegraded = createDeferred<UpdateStatus>();
    mocks.request.mockImplementationOnce(() => delayedDegraded.promise);
    let delayedDegradedPromise!: Promise<void>;
    await act(async () => {
      delayedDegradedPromise = controls.refresh();
    });

    await act(async () => {
      const token = controls.beginSelfUpdateObservation!();
      const accepted = controls.commitSelfUpdateObservation!(token, {
        ...baseSelf,
        supported: true,
        activation_operation: null,
      });
      expect(accepted).toBe(true);
    });

    await act(async () => {
      delayedDegraded.resolve({
        state: 'up_to_date',
        stale: false,
        channel_preference: 'beta',
        self_update: {
          ...baseSelf,
          supported: false,
          observation_error: 'launcher_unavailable',
          activation_operation: {
            attempt_id: 'attempt-aaaaaaaaaaaaaaaa',
            target_version: 'v2.0.0-beta.3',
            phase: 'snapshotting',
            revision: 2,
            started_at: '2026-12-20T10:00:00Z',
            phase_started_at: '2026-12-20T10:00:01Z',
            updated_at: '2026-12-20T10:00:01Z',
          },
        },
      } as unknown as UpdateStatus);
      await delayedDegradedPromise;
    });
    expect(controls.status?.self_update?.supported).toBe(true);
    expect(controls.status?.self_update?.observation_error).toBeUndefined();
    expect(controls.status?.self_update?.activation_operation).toBeNull();
  });
});
