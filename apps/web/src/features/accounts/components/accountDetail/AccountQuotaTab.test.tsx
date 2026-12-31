import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AccountDetailViewModel } from '@/features/accounts/model/accountDetailViewModel';
import { AccountQuotaTab } from './AccountQuotaTab';
import { parseClaudeResetStatus } from '@/utils/quota/claudeReset';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>();
  return {
    ...actual,
    useTranslation: () => ({
      t: (key: string, options?: Record<string, unknown>) => {
        if (key === 'codex_quota.reset_credit_expiry_remaining_less_than_minute') {
          return '<1 min';
        }
        if (key === 'codex_quota.reset_credit_expiry_item') {
          return `Credit ${options?.index ?? ''}`;
        }
        if (!options) return key;
        const params = Object.entries(options)
          .map(([name, value]) => `${name}=${String(value)}`)
          .join(',');
        return `${key}:${params}`;
      },
      i18n: {
        language: 'en',
      },
    }),
  };
});

const makeDetailView = (
  availableCount: number | null,
  resetCreditExpiries: AccountDetailViewModel['quota']['resetCreditExpiries'] = []
): AccountDetailViewModel =>
  ({
    identity: {
      rowKey: 'codex.json\u0000auth-1',
      name: 'codex.json',
      provider: 'codex',
      type: 'codex',
      authIndex: 'auth-1',
      account: 'test@example.com',
    },
    quota: {
      windows: [],
      resetCreditsAvailableCount: availableCount,
      resetCreditExpiries,
      cooldown: null,
    },
    history: null,
  }) as unknown as AccountDetailViewModel;

describe('AccountQuotaTab initial state', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(1_000_000);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('uses the common reset-records count, expiry and supplied action for Claude', () => {
    const source = makeDetailView(null);
    const detailView = { ...source, identity: { ...source.identity, provider: 'claude' } };
    const resetStatus = parseClaudeResetStatus({
      eligible: true,
      at_limit: true,
      grants: [
        {
          id: 'second',
          label: 'Second',
          resets_total: 2,
          resets_left: 1,
          usable_now: true,
          ends_at: new Date(Date.now() + 2 * 86400000).toISOString(),
        },
        {
          id: 'first',
          label: 'First',
          resets_total: 3,
          resets_left: 2,
          usable_now: true,
          ends_at: new Date(Date.now() + 86400000).toISOString(),
        },
        {
          id: 'expired',
          label: 'Expired',
          resets_total: 1,
          resets_left: 1,
          usable_now: true,
          ends_at: new Date(Date.now() - 1000).toISOString(),
        },
      ],
    });
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
          claudeResetStatus={resetStatus}
          claudeResetControl={<button data-test-claude-action="true">Reset Claude</button>}
        />
      );
    });
    expect(
      renderer.root.findAllByProps({ 'data-account-quota-reset-records': 'true' })
    ).toHaveLength(1);
    const count = renderer.root.findByProps({ 'data-quota-reset-count': 'true' });
    expect(count.findByType('strong').children).toEqual(['3']);
    expect(renderer.root.findAllByProps({ 'data-test-claude-action': 'true' })).toHaveLength(1);
    expect(
      renderer.root.findAllByProps({ 'data-quota-reset-credit-expiry': 'expired' })
    ).toHaveLength(0);
    const expiryIds = renderer.root
      .findAll((node) => node.type === 'strong' && node.props['data-quota-reset-credit-expiry'])
      .map((node) => node.props['data-quota-reset-credit-expiry']);
    expect(expiryIds).toEqual(['first', 'second']);
    expect(JSON.stringify(renderer.toJSON())).toContain('claude_reset.card_subtitle');
    act(() => renderer.unmount());
  });

  const renderClaudeTab = (
    claudeResetStatus: ReturnType<typeof parseClaudeResetStatus>,
    hasPendingResetIntent = false
  ) => {
    const source = makeDetailView(9);
    const detailView = { ...source, identity: { ...source.identity, provider: 'claude' } };
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
          hasPendingResetIntent={hasPendingResetIntent}
          claudeResetStatus={claudeResetStatus}
          claudeResetControl={<button data-test-claude-action="true">Reset Claude</button>}
        />
      );
    });
    return renderer;
  };
  const claudeGrant = (overrides: Record<string, unknown> = {}) => ({
    id: 'winter',
    label: 'Winter',
    resets_total: 3,
    resets_left: 2,
    usable_now: true,
    ends_at: new Date(Date.now() + 2 * 86400000).toISOString(),
    ...overrides,
  });
  const readTabText = (renderer: ReactTestRenderer) => JSON.stringify(renderer.toJSON());

  it('does not render an empty Claude reset-records card while rights are unknown', () => {
    const renderer = renderClaudeTab(null);
    expect(renderer.root.findAllByProps({ 'data-quota-reset-count': 'true' })).toHaveLength(0);
    expect(
      renderer.root.findAllByProps({ 'data-account-quota-reset-records': 'true' })
    ).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-test-claude-action': 'true' })).toHaveLength(0);
    act(() => renderer.unmount());
  });

  it('keeps the Claude reset-records card for a pending recovery even with unknown rights', () => {
    const renderer = renderClaudeTab(null, true);
    expect(
      renderer.root.findAllByProps({ 'data-account-quota-reset-records': 'true' })
    ).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-reset-count': 'true' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-test-claude-action': 'true' })).toHaveLength(1);
    act(() => renderer.unmount());
  });

  it('lists per-grant counts, open-ended grants and paused grants for Claude', () => {
    const renderer = renderClaudeTab(
      parseClaudeResetStatus({
        eligible: true,
        at_limit: true,
        grants: [
          claudeGrant({ id: 'open_ended', label: 'Open', ends_at: null }),
          claudeGrant({ id: 'paused_grant', label: 'Paused', paused: true }),
          claudeGrant(),
        ],
      })
    );
    const rows = renderer.root
      .findAll((node) => typeof node.type === 'string' && node.props['data-claude-reset-grant'])
      .map((node) => node.props['data-claude-reset-grant']);
    expect(rows).toEqual(['paused_grant', 'winter', 'open_ended']);
    const count = renderer.root.findByProps({ 'data-quota-reset-count': 'true' });
    expect(count.findByType('strong').children).toEqual(['4']);
    const text = readTabText(renderer);
    expect(text).toContain('claude_reset.count:left=2,total=3');
    expect(text).toContain('claude_reset.no_expiry');
    expect(renderer.root.findAllByProps({ 'data-claude-reset-paused': 'true' })).toHaveLength(1);
    act(() => renderer.unmount());
  });

  it('explains an active Claude reset cooldown and an ineligible account', () => {
    const cooldownUntil = new Date(Date.now() + 3600000).toISOString();
    const cooling = renderClaudeTab(
      parseClaudeResetStatus({
        eligible: true,
        at_limit: true,
        cooldown_until: cooldownUntil,
        grants: [claudeGrant()],
      })
    );
    expect(cooling.root.findAllByProps({ 'data-claude-reset-cooldown': 'true' })).toHaveLength(1);
    expect(readTabText(cooling)).toContain('claude_reset.cooldown_until');
    act(() => cooling.unmount());

    const ineligible = renderClaudeTab(
      parseClaudeResetStatus({ eligible: false, at_limit: true, grants: [claudeGrant()] })
    );
    const count = ineligible.root.findByProps({ 'data-quota-reset-count': 'true' });
    expect(count.findByType('strong').children).toEqual(['0']);
    expect(readTabText(ineligible)).toContain('claude_reset.ineligible');
    act(() => ineligible.unmount());
  });

  it('shows the initial no-quota state without inventing values from another account', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={makeDetailView(0)}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
        />
      );
    });

    const output = JSON.stringify(renderer.toJSON());
    expect(output).toContain('accounts.detail_tab_quota');
    expect(output).not.toMatch(/\d+%/);
    expect(
      renderer.root.findAllByProps({ 'data-quota-reset-credit-expiry': 'credit-1' })
    ).toHaveLength(0);
    act(() => renderer.unmount());
  });

  it('shows FEFO badge on item 0 when multiple credits exist and invokes onResetQuota(credit.id) on row click', () => {
    const onResetQuota = vi.fn();
    const detailView = makeDetailView(2, [
      { id: 'cr_early', expiresAtMs: 1_000_000 + 86_400_000, title: 'Early Bonus' },
      { id: 'cr_late', expiresAtMs: 1_000_000 + 5 * 86_400_000, title: 'Late Bonus' },
    ]);

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={onResetQuota}
          resetQuotaDisabled={false}
        />
      );
    });

    const fefoTags = renderer.root.findAllByProps({ 'data-quota-reset-fefo-tag': 'true' });
    expect(fefoTags).toHaveLength(1);

    const lateButton = renderer.root.findByProps({ 'data-quota-reset-credit-id': 'cr_late' });
    expect(lateButton.type).toBe('button');
    act(() => {
      lateButton.props.onClick();
    });
    expect(onResetQuota).toHaveBeenCalledWith('cr_late');

    const mainButton = renderer.root.findByProps({ 'data-quota-reset-action': 'true' });
    act(() => {
      mainButton.props.onClick();
    });
    expect(onResetQuota).toHaveBeenLastCalledWith();

    act(() => renderer.unmount());
  });

  it('omits FEFO badge for single credit and renders a disabled button row when resetQuotaDisabled is true', () => {
    const onResetQuota = vi.fn();
    const detailView = makeDetailView(1, [
      { id: 'cr_only', expiresAtMs: 1_000_000 + 86_400_000 },
    ]);

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={onResetQuota}
          resetQuotaDisabled
        />
      );
    });

    expect(renderer.root.findAllByProps({ 'data-quota-reset-fefo-tag': 'true' })).toHaveLength(0);
    const row = renderer.root.findByProps({ 'data-quota-reset-credit-id': 'cr_only' });
    expect(row.type).toBe('button');
    expect(row.props.disabled).toBe(true);
    act(() => {
      row.props.onClick();
    });
    expect(onResetQuota).not.toHaveBeenCalled();

    act(() => renderer.unmount());
  });

  it('labels item 0 as Earliest observed when credit list is truncated and renders reset action when hasPendingResetIntent is true', () => {
    const onResetQuota = vi.fn();
    const truncatedDetail = makeDetailView(4, [
      { id: 'cr_obs_1', expiresAtMs: 1_000_000 + 86_400_000 },
    ]);

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={truncatedDetail}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={onResetQuota}
          resetQuotaDisabled={false}
        />
      );
    });

    const tag = renderer.root.findByProps({ 'data-quota-reset-fefo-tag': 'true' });
    expect(tag.children.join('')).toContain('codex_quota.reset_card_earliest_observed_badge');
    act(() => renderer.unmount());

    const emptyDetail = makeDetailView(null, []);
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={emptyDetail}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={onResetQuota}
          hasPendingResetIntent
          resetQuotaDisabled={false}
        />
      );
    });

    const resetBtn = renderer.root.findByProps({ 'data-quota-reset-action': 'true' });
    expect(resetBtn.props.disabled).toBe(false);
    act(() => renderer.unmount());
  });

  it('folds pending_absent and inactive windows into a collapsed disclosure section at the bottom and expands on click', () => {
    const makeWindow = (
      overrides: Partial<AccountDetailViewModel['quota']['windows'][number]>
    ): AccountDetailViewModel['quota']['windows'][number] => ({
      key: 'w-default',
      label: 'Daily',
      kind: 'daily',
      remainingPercent: 80,
      usedPercent: 20,
      resetLabel: '1h',
      resetAtMs: null,
      resetAccuracy: 'exact',
      availability: 'active',
      amountLabel: '80%',
      limitWindowSeconds: 86400,
      usage: null,
      currentUsage: null,
      previousUsage: null,
      previousPeriod: null,
      forecast: null,
      forecastState: 'unavailable',
      modelScope: { kind: 'all', key: 'all', complete: true },
      ...overrides,
    });

    const baseDetail = makeDetailView(null, []);
    const detailView: AccountDetailViewModel = {
      ...baseDetail,
      selectionKey: 'acc-1',
      quota: {
        ...baseDetail.quota,
        windows: [
          makeWindow({ key: 'active-1', label: 'Daily Active', availability: 'active' }),
          makeWindow({
            key: 'pending-1',
            label: 'Legacy Bucket',
            availability: 'pending_absent',
            remainingPercent: 0,
          }),
          makeWindow({
            key: 'inactive-1',
            label: 'Retired Bucket',
            availability: 'inactive',
            remainingPercent: 10,
          }),
        ],
      },
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled={false}
        />
      );
    });

    const readText = (node: unknown): string => {
      if (typeof node === 'string' || typeof node === 'number') return String(node);
      if (Array.isArray(node)) return node.map(readText).join('');
      if (node && typeof node === 'object' && 'children' in node) {
        return readText((node as { children?: unknown }).children);
      }
      return '';
    };

    // Active group shows only active-1; unavailable windows are absent before expand
    const standardGroup = renderer.root.findByProps({ 'data-quota-window-group': 'standard' });
    expect(readText(standardGroup)).toContain('Daily Active');
    expect(readText(standardGroup)).not.toContain('Legacy Bucket');

    const disclosure = renderer.root.findByProps({ 'data-quota-unavailable-disclosure': 'true' });
    expect(disclosure.props.open).toBe(false);
    expect(
      renderer.root.findByProps({ 'data-quota-unavailable-count': 'true' }).children.join('')
    ).toBe('2');
    expect(readText(disclosure)).not.toContain('Legacy Bucket');

    // Clicking summary expands disclosure to render pending_absent and inactive windows
    const summary = disclosure.findByType('summary');
    act(() => {
      summary.props.onClick({ preventDefault: vi.fn() });
    });
    const expandedDisclosure = renderer.root.findByProps({
      'data-quota-unavailable-disclosure': 'true',
    });
    expect(expandedDisclosure.props.open).toBe(true);
    expect(readText(expandedDisclosure)).toContain('Legacy Bucket');
    expect(readText(expandedDisclosure)).toContain('Retired Bucket');
    act(() => renderer.unmount());
  });

  it('renders a separate proxy cooldown card with its own clear action', () => {
    const onClearProxyCooldown = vi.fn();
    const detailView = makeDetailView(0);
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
          proxyCooldown={{ recoverAtMs: Date.now() + 60_000 }}
          clearProxyCooldown={{
            onClick: onClearProxyCooldown,
            loading: false,
            disabled: false,
          }}
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-account-proxy-cooldown': 'true' })).toHaveLength(1);
    const proxyCard = renderer.root.findByProps({ 'data-account-proxy-cooldown': 'true' });
    expect(proxyCard.props['data-account-detail-anchor']).toBe('proxy-cooldown');
    const button = renderer.root.findByProps({ 'data-quota-clear-proxy-cooldown': 'true' });
    act(() => {
      button.props.onClick();
    });
    expect(onClearProxyCooldown).toHaveBeenCalledTimes(1);
    expect(JSON.stringify(renderer.toJSON())).toContain('accounts.proxy_cooldown_clear_button');
    act(() => renderer.unmount());
  });

  it('hides the proxy cooldown card when no proxy cooldown is active', () => {
    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={makeDetailView(0)}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
        />
      );
    });
    expect(renderer.root.findAllByProps({ 'data-account-proxy-cooldown': 'true' })).toHaveLength(0);
    expect(
      renderer.root.findAllByProps({ 'data-quota-clear-proxy-cooldown': 'true' })
    ).toHaveLength(0);
    act(() => renderer.unmount());
  });

  it('renders a danger notice with a clickable verification link when quota has a validation error', () => {
    const verifyUrl = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';
    const detailView = makeDetailView(0);
    detailView.quota.error = 'Verify your account to continue.';
    detailView.quota.errorStatus = 403;
    detailView.quota.validation = { url: verifyUrl, kind: 'validation' };
    detailView.quota.actionLink = { url: verifyUrl, kind: 'validation' };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
        />
      );
    });

    expect(renderer.root.findAllByProps({ 'data-testid': 'account-quota-error-notice' })).toHaveLength(1);
    expect(JSON.stringify(renderer.toJSON())).toContain('Verify your account to continue.');
    const link = renderer.root.findByProps({ 'data-error-action-link': 'validation' });
    expect(link.props.href).toBe(verifyUrl);
    expect(link.props.target).toBe('_blank');
    act(() => renderer.unmount());
  });

  it('renders Claude cooldown copy and reason for cpamp_claude_quota_429 manager cooldowns', () => {
    const detailView = makeDetailView(0);
    detailView.identity.provider = 'claude';
    detailView.quota.cooldown = {
      authFileName: 'claude-a.json',
      provider: 'claude',
      owner: 'cpamp_claude_quota_429',
      reasonCode: 'claude_shared_quota_exhausted',
      windowKind: 'five_hour',
      recoverAtMs: 1_794_542_430_000,
    };

    let renderer!: ReactTestRenderer;
    act(() => {
      renderer = create(
        <AccountQuotaTab
          detailView={detailView}
          windowUsageError=""
          historyAvailable={false}
          historyRefreshing={false}
          onRefreshHistory={vi.fn()}
          onResetQuota={vi.fn()}
          resetQuotaDisabled
          clearCooldown={{
            onClick: vi.fn(),
            loading: false,
            disabled: false,
          }}
        />
      );
    });

    const serialized = JSON.stringify(renderer.toJSON());
    expect(serialized).toContain('claude_quota.cooldown_title');
    expect(serialized).toContain('claude_quota.cooldown_description');
    expect(serialized).toContain('claude_quota.cooldown_reason_usage_429');
    expect(serialized).toContain('claude_quota.cooldown_clear_button');
    expect(serialized).not.toContain('codex_quota.cooldown_description');
    act(() => renderer.unmount());
  });
});
