import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient } from '@/services/api/client';
import type { ClaudeResetStatus } from '@/types/quota';
import { ClaudeQuotaReset } from './ClaudeQuotaReset';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
type PendingMock = { grantId: string; requestId: string; phase: 'claim' | 'sync' };
const mocks = vi.hoisted(() => ({
  read: vi.fn(),
  redeem: vi.fn(),
  reconcile: vi.fn(),
  isBusy: vi.fn(() => false),
  notify: vi.fn(),
  pending: null as null | PendingMock,
}));
vi.mock('@/services/api/claudeQuotaReset', () => ({
  readClaudeResetStatus: mocks.read,
  getClaudeResetSession: () => ({
    redeem: mocks.redeem,
    reconcile: mocks.reconcile,
    isBusy: mocks.isBusy,
    get pending() {
      return mocks.pending;
    },
  }),
}));
vi.mock('@/stores', () => ({
  useNotificationStore: (select: (state: { showNotification: typeof mocks.notify }) => unknown) =>
    select({ showNotification: mocks.notify }),
}));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) =>
      `${key}${options ? JSON.stringify(options) : ''}`,
    i18n: { language: 'zh-CN' },
  }),
}));
vi.mock('@/components/ui/Modal', () => ({
  Modal: (props: { open: boolean; children: React.ReactNode; footer: React.ReactNode }) =>
    props.open ? (
      <div role="dialog">
        {props.children}
        {props.footer}
      </div>
    ) : null,
}));
const status: ClaudeResetStatus = {
  eligible: true,
  atLimit: true,
  nextGrantId: 'winter',
  cooldownUntil: null,
  grants: [
    {
      id: 'winter',
      label: 'Winter',
      resetsTotal: 3,
      resetsLeft: 2,
      startsAt: null,
      endsAt: '2030-01-01T00:00:00Z',
      usableNow: true,
      paused: false,
      useRequiresLimit: true,
      clears: ['seven_day'],
      percentUsed: {},
      givesBackWeekly: false,
      resetType: 'weekly',
    },
  ],
};
const props = () => ({
  file: { name: 'claude.json', type: 'claude', authIndex: 'claude-1' },
  displayName: 'cl***@masked',
  connectionKey: 'non-secret-fingerprint',
  requestScope: { apiBase: 'https://manager.test', managementKey: 'test-key' },
  onQuotaChanged: vi.fn(),
});
const button = (renderer: ReactTestRenderer, name: string) =>
  renderer.root.findByProps({ 'data-claude-reset-action': name });
let renderer: ReactTestRenderer;
const mount = async (overrides = {}) => {
  await act(async () => {
    renderer = create(<ClaudeQuotaReset {...props()} {...overrides} />);
  });
  return renderer;
};

const text = () => JSON.stringify(renderer.toJSON());
const dialogOpen = () => renderer.root.findAllByProps({ role: 'dialog' }).length > 0;

beforeEach(() => {
  vi.clearAllMocks();
  mocks.pending = null;
  mocks.isBusy.mockReturnValue(false);
  mocks.read.mockResolvedValue(status);
  mocks.redeem.mockResolvedValue('reset');
  mocks.reconcile.mockImplementation(async () =>
    mocks.pending ? { state: mocks.pending.phase, pending: mocks.pending } : { state: 'none' }
  );
});

describe('Claude quota reset controls', () => {
  it('renders only the action for the shared reset-records header', async () => {
    await mount({ actionClassName: 'shared-reset-action' });
    expect(renderer.root.findAllByProps({ 'data-claude-reset-summary': 'true' })).toHaveLength(0);
    expect(button(renderer, 'open').props.className).toBe('shared-reset-action');
    expect(button(renderer, 'open').props['data-quota-reset-action']).toBe('true');
    act(() => renderer.unmount());
  });

  it('reads live entitlements and requires explicit confirmation before mutation', async () => {
    const onQuotaChanged = vi.fn();
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    expect(mocks.read).toHaveBeenCalledTimes(1);
    expect(mocks.redeem).not.toHaveBeenCalled();
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(1);
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).toHaveBeenCalledWith(
      expect.objectContaining({ grantId: 'winter', authIndex: 'claude-1', expectedRemaining: 2 })
    );
    expect(onQuotaChanged).toHaveBeenCalledTimes(1);
    act(() => renderer.unmount());
  });

  it('disables confirmation for known zero grants', async () => {
    mocks.read.mockResolvedValue({ ...status, grants: [] });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('shows read errors and does not permit confirmation based on cached evidence', async () => {
    mocks.read.mockRejectedValueOnce(new Error('read_error'));
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(JSON.stringify(renderer.toJSON())).toContain('claude_reset.read_error');
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('preserves an unknown outcome and exposes only the same-grant retry', async () => {
    mocks.redeem.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'original-request-id', phase: 'claim' };
      throw new Error('unknown');
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(JSON.stringify(renderer.toJSON())).toContain('claude_reset.unknown');
    expect(JSON.stringify(button(renderer, 'confirm').props.children)).toContain(
      'claude_reset.retry'
    );
    act(() => renderer.unmount());
  });

  it('binds a retry confirmation to its original request ID after live reconciliation', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'original-request-id', phase: 'claim' };
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(mocks.reconcile).toHaveBeenCalledWith(
      expect.objectContaining({
        authIndex: 'claude-1',
        credentialFingerprint: expect.stringMatching(/^[0-9a-f]{14}$/),
      })
    );
    expect(mocks.read).not.toHaveBeenCalled();
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).toHaveBeenCalledWith(
      expect.objectContaining({ expectedRequestId: 'original-request-id' })
    );
    act(() => renderer.unmount());
  });

  it('offers sync-only recovery after an already consumed grant', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'completed-request-id', phase: 'sync' };
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(JSON.stringify(renderer.toJSON())).toContain('claude_reset.sync_pending');
    expect(JSON.stringify(button(renderer, 'confirm').props.children)).toContain(
      'claude_reset.sync_retry'
    );
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).toHaveBeenCalledWith(
      expect.objectContaining({ expectedRequestId: 'completed-request-id' })
    );
    act(() => renderer.unmount());
  });

  it('releases the loading dialog when the connection is disabled during a read', async () => {
    let resolveRead!: (value: ClaudeResetStatus) => void;
    mocks.read.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveRead = resolve;
      })
    );
    const initial = props();
    await act(async () => {
      renderer = create(<ClaudeQuotaReset {...initial} />);
    });
    act(() => {
      void button(renderer, 'open').props.onClick();
    });
    await act(async () => renderer.update(<ClaudeQuotaReset {...initial} disabled />));
    await act(async () => resolveRead(status));
    await act(async () => renderer.update(<ClaudeQuotaReset {...initial} />));
    expect(button(renderer, 'confirm').props.loading).toBe(false);
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('does not submit a confirmation after the component is disabled', async () => {
    const initial = props();
    await act(async () => {
      renderer = create(<ClaudeQuotaReset {...initial} />);
    });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => renderer.update(<ClaudeQuotaReset {...initial} disabled />));
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('reports another tab at work instead of an unconfirmed previous result', async () => {
    mocks.isBusy.mockReturnValue(true);
    mocks.pending = { grantId: 'winter', requestId: 'in-flight', phase: 'claim' };
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.busy');
    expect(text()).not.toContain('claude_reset.retry_confirm');
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    expect(mocks.reconcile).not.toHaveBeenCalled();
    expect(mocks.read).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('reports another tab at work when reconciliation finds the lock taken', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'stored-request', phase: 'claim' };
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'other-tab', phase: 'claim' };
      throw new Error('busy');
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.busy');
    expect(text()).not.toContain('claude_reset.retry_confirm');
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    act(() => renderer.unmount());
  });

  it('offers a fresh choice once reconciliation proves the old claim was not consumed', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'expired-request', phase: 'claim' };
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = null;
      return { state: 'cleared', reason: 'not_consumed', status };
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.reconciled_not_consumed');
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(1);
    expect(mocks.read).not.toHaveBeenCalled();
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).toHaveBeenCalledWith(
      expect.objectContaining({ grantId: 'winter', expectedRequestId: undefined })
    );
    act(() => renderer.unmount());
  });

  it('switches to sync-only recovery when reconciliation proves the grant was spent', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'spent-request', phase: 'claim' };
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'spent-request', phase: 'sync' };
      return { state: 'sync', pending: mocks.pending };
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.sync_pending');
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(0);
    act(() => renderer.unmount());
  });

  it('reconciles instead of staying blocked when a retry window has expired', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'late-request', phase: 'claim' };
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    mocks.redeem.mockRejectedValueOnce(new Error('retry_expired'));
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = null;
      return { state: 'cleared', reason: 'unverified', status };
    });
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.reconcile).toHaveBeenCalledTimes(2);
    expect(text()).toContain('claude_reset.reconciled_unverified');
    expect(JSON.stringify(button(renderer, 'confirm').props.children)).toContain(
      'claude_reset.confirm'
    );
    act(() => renderer.unmount());
  });

  it('explains a voided record when the credential now belongs to another account', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'old-account', phase: 'sync' };
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = null;
      return { state: 'cleared', reason: 'identity_changed', status: null };
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.identity_changed');
    expect(mocks.read).toHaveBeenCalledTimes(1);
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(1);
    act(() => renderer.unmount());
  });

  it('blocks submission while a past-window attempt may still be in flight', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'edge-request', phase: 'claim' };
    mocks.reconcile.mockImplementationOnce(async () => ({
      state: 'settling',
      pending: mocks.pending,
    }));
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.in_flight');
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('never starts a new reset on a disabled credential once its record is settled', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'expired-request', phase: 'claim' };
    mocks.reconcile.mockImplementationOnce(async () => {
      mocks.pending = null;
      return { state: 'cleared', reason: 'not_consumed', status };
    });
    await mount({ allowNewReset: false });
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.reconciled_not_consumed');
    expect(text()).toContain('claude_reset.credential_disabled');
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('still lets a disabled credential finish its stored recovery', async () => {
    mocks.pending = { grantId: 'winter', requestId: 'kept-request', phase: 'sync' };
    await mount({ allowNewReset: false });
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).not.toContain('claude_reset.credential_disabled');
    expect(button(renderer, 'confirm').props.disabled).toBe(false);
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(mocks.redeem).toHaveBeenCalledWith(
      expect.objectContaining({ grantId: 'winter', expectedRequestId: 'kept-request' })
    );
    act(() => renderer.unmount());
  });

  it("hides the grant list when a confirmation surfaces another tab's sync record", async () => {
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(1);
    mocks.redeem.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'other-tab', phase: 'sync' };
      throw new Error('pending');
    });
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(text()).toContain('claude_reset.sync_pending');
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(0);
    act(() => renderer.unmount());
  });

  it('reports another tab at work when a confirmation finds the lock taken', async () => {
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    mocks.redeem.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'other-tab', phase: 'claim' };
      throw new Error('busy');
    });
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(text()).toContain('claude_reset.busy');
    expect(text()).not.toContain('claude_reset.retry_confirm');
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(0);
    expect(button(renderer, 'confirm').props.disabled).toBe(true);
    act(() => renderer.unmount());
  });

  it('does not warn about a refresh that a connection switch made irrelevant', async () => {
    let epoch = 1;
    const spy = vi.spyOn(apiClient, 'getConnectionEpoch').mockImplementation(() => epoch);
    const onQuotaChanged = vi.fn(async () => {
      epoch = 2; // The user switched connections while the quota refreshed.
      throw new Error('refresh_failed');
    });
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(onQuotaChanged).toHaveBeenCalledTimes(1);
    expect(mocks.notify).toHaveBeenCalledWith(
      'claude_reset.completed{"name":"cl***@masked"}',
      'success'
    );
    expect(mocks.notify).not.toHaveBeenCalledWith('claude_reset.refresh_failed', 'warning');
    spy.mockRestore();
    act(() => renderer.unmount());
  });

  it('closes the dialog and notifies after a completed reset and sync', async () => {
    const onQuotaChanged = vi.fn();
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(dialogOpen()).toBe(false);
    expect(mocks.notify).toHaveBeenCalledWith(
      expect.stringContaining('claude_reset.completed'),
      'success'
    );
    expect(mocks.notify.mock.calls[0][0]).toContain('cl***@masked');
    expect(onQuotaChanged).toHaveBeenCalledTimes(1);
    act(() => renderer.unmount());
  });

  it('reports a failed refresh after a completed reset without reopening the dialog', async () => {
    const onQuotaChanged = vi.fn().mockRejectedValue(new Error('refresh_failed'));
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(dialogOpen()).toBe(false);
    expect(mocks.notify).toHaveBeenCalledWith(
      expect.stringContaining('claude_reset.refresh_failed'),
      'warning'
    );
    act(() => renderer.unmount());
  });

  it('keeps the gateway sync message and hides grants when refreshing after a spent grant fails', async () => {
    const onQuotaChanged = vi.fn().mockRejectedValue(new Error('refresh_failed'));
    mocks.redeem.mockImplementationOnce(async () => {
      mocks.pending = { grantId: 'winter', requestId: 'spent', phase: 'sync' };
      return 'cooldown_clear_failed';
    });
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(onQuotaChanged).toHaveBeenCalledTimes(1);
    expect(text()).toContain('claude_reset.cooldown_clear_failed');
    expect(text()).not.toContain('claude_reset.refresh_failed');
    expect(renderer.root.findAllByProps({ type: 'radio' })).toHaveLength(0);
    expect(JSON.stringify(button(renderer, 'confirm').props.children)).toContain(
      'claude_reset.sync_retry'
    );
    act(() => renderer.unmount());
  });

  it('does not refresh quota after a result that spent nothing', async () => {
    const onQuotaChanged = vi.fn();
    mocks.redeem.mockResolvedValueOnce('not_limited');
    await mount({ onQuotaChanged });
    await act(async () => button(renderer, 'open').props.onClick());
    await act(async () => button(renderer, 'confirm').props.onClick());
    expect(onQuotaChanged).not.toHaveBeenCalled();
    expect(text()).toContain('claude_reset.not_limited');
    expect(mocks.notify).not.toHaveBeenCalled();
    act(() => renderer.unmount());
  });

  it('names the account with the masked display name, never the raw file name', async () => {
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('cl***@masked');
    expect(text()).not.toContain('claude.json');
    act(() => renderer.unmount());
  });

  it('shows per-grant counts and an open-ended grant as having no expiry date', async () => {
    mocks.read.mockResolvedValue({
      ...status,
      grants: [{ ...status.grants[0], endsAt: null }],
    });
    await mount();
    await act(async () => button(renderer, 'open').props.onClick());
    expect(text()).toContain('claude_reset.no_expiry');
    expect(text()).toContain('claude_reset.count{\\"left\\":2,\\"total\\":3}');
    act(() => renderer.unmount());
  });
});
