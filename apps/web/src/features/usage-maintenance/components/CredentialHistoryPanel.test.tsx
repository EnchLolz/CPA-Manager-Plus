import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import type { TFunction } from 'i18next';
import { Select } from '@/components/ui/Select';
import enLocale from '@/i18n/locales/en.json';
import zhCNLocale from '@/i18n/locales/zh-CN.json';
import zhTWLocale from '@/i18n/locales/zh-TW.json';
import ruLocale from '@/i18n/locales/ru.json';
import {
  CREDENTIAL_HISTORY_ITEM_STATES,
  CREDENTIAL_HISTORY_REASON_CODES,
  CREDENTIAL_HISTORY_RUN_STATES,
  type CredentialHistoryItem,
  type CredentialHistoryStatus,
} from '@/services/api/credentialHistory';
import {
  CredentialHistoryPanel,
  type CredentialHistoryConfirmOptions,
  type CredentialHistoryPanelProps,
} from './CredentialHistoryPanel';

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const t = ((key: string, options?: Record<string, unknown>) => {
  let output = key;
  for (const [name, value] of Object.entries(options ?? {})) {
    output = `${output}:${name}=${String(value)}`;
  }
  return output;
}) as TFunction;

const makeItem = (overrides: Partial<CredentialHistoryItem> = {}): CredentialHistoryItem => ({
  id: 'hist-1',
  provider: 'codex',
  account: 'al***@example.com',
  oldIndex: 'idx_old***1',
  newIndex: 'idx_new***9',
  state: 'needs_review',
  reason: 'ambiguous_generations',
  oldCalls: 12,
  newCalls: 40,
  oldTokens: 1200,
  newTokens: 4500,
  oldFirstMs: 1_700_000_000_000,
  oldLastMs: 1_700_000_100_000,
  newFirstMs: 1_700_000_200_000,
  newLastMs: 1_700_000_300_000,
  revision: 3,
  ...overrides,
});

const renderPanel = (
  status: CredentialHistoryStatus | null,
  overrides: Partial<CredentialHistoryPanelProps> = {}
) => {
  const handlers = {
    onRefresh: vi.fn(),
    onConfirm: vi.fn(),
    onRevoke: vi.fn(),
    onRestore: vi.fn(),
    onShowConfirmation: vi.fn<(options: CredentialHistoryConfirmOptions) => void>(),
  };
  const baseProps: CredentialHistoryPanelProps = {
    status,
    loading: false,
    loadError: null,
    actionError: null,
    pendingAction: null,
    locale: 'en',
    t,
    ...handlers,
    ...overrides,
  };
  let renderer!: ReactTestRenderer;
  act(() => {
    renderer = create(<CredentialHistoryPanel {...baseProps} />);
  });
  const rerender = (nextOverrides: Partial<CredentialHistoryPanelProps>) => {
    act(() => {
      renderer.update(<CredentialHistoryPanel {...baseProps} {...nextOverrides} />);
    });
  };
  return { renderer, handlers, rerender };
};

const findByTestId = (renderer: ReactTestRenderer, testId: string): ReactTestInstance[] =>
  renderer.root.findAll(
    (node) => typeof node.type === 'string' && node.props['data-testid'] === testId
  );

const findRows = (renderer: ReactTestRenderer): ReactTestInstance[] =>
  renderer.root.findAll(
    (node) =>
      typeof node.type === 'string' &&
      typeof node.props['data-testid'] === 'string' &&
      node.props['data-testid'].startsWith('credential-history-row-')
  );

const findSelectByAriaLabel = (
  renderer: ReactTestRenderer,
  ariaLabel: string
): ReactTestInstance => {
  const match = renderer.root
    .findAllByType(Select)
    .find((node) => node.props.ariaLabel === ariaLabel);
  if (!match) {
    throw new Error(`Select with ariaLabel "${ariaLabel}" not found`);
  }
  return match;
};

const collectText = (node: ReactTestInstance | string): string => {
  if (typeof node === 'string') return node;
  return node.children.map((child) => collectText(child)).join(' ');
};

describe('CredentialHistoryPanel', () => {
  it('keeps the workspace panel visible with true-empty state (not load failure or idle) for null and completed empty responses', () => {
    for (const status of [null, { state: 'complete', revision: 1, items: [] }]) {
      const { renderer } = renderPanel(status);
      expect(findByTestId(renderer, 'credential-history-panel')).toHaveLength(1);
      expect(findByTestId(renderer, 'credential-history-toolbar')).toHaveLength(1);
      expect(findByTestId(renderer, 'credential-history-empty')).toHaveLength(1);
      expect(findByTestId(renderer, 'credential-history-idle-empty')).toHaveLength(0);
      expect(findByTestId(renderer, 'credential-history-unavailable')).toHaveLength(0);
      expect(findByTestId(renderer, 'credential-history-filter-empty')).toHaveLength(0);
      expect(findByTestId(renderer, 'credential-history-load-error')).toHaveLength(0);
      expect(findByTestId(renderer, 'credential-history-list')).toHaveLength(0);
      expect(findByTestId(renderer, 'credential-history-pagination')).toHaveLength(1);
      renderer.unmount();
    }
  });

  it('distinguishes unavailable state from idle and true-empty states without rendering cached items or buttons', () => {
    const cachedItem = makeItem({ id: 'cached-1', state: 'needs_review' });
    const blocked = renderPanel(
      { state: 'failed', revision: 4, items: [cachedItem] },
      {
        unavailable: true,
        loading: true,
        loadError: { key: 'monitoring.credential_history.error_load_failed' },
        actionError: { key: 'monitoring.credential_history.error_action_failed' },
        pendingAction: { kind: 'confirm', id: cachedItem.id },
      }
    );
    expect(findByTestId(blocked.renderer, 'credential-history-panel')).toHaveLength(1);
    const unavailableNode = findByTestId(blocked.renderer, 'credential-history-unavailable');
    expect(unavailableNode).toHaveLength(1);
    expect(collectText(unavailableNode[0])).toContain(
      'monitoring.credential_history.unavailable_title'
    );
    expect(collectText(unavailableNode[0])).toContain(
      'monitoring.credential_history.unavailable_description'
    );
    expect(findByTestId(blocked.renderer, 'credential-history-empty')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-idle-empty')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-filter-empty')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-loading-skeleton')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-toolbar')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-list')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-row-cached-1')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-load-error')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-action-error')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-run-failed')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-run-status')).toHaveLength(0);
    expect(findByTestId(blocked.renderer, 'credential-history-pagination')).toHaveLength(0);
    expect(blocked.renderer.root.findAllByType('button')).toHaveLength(0);
    blocked.renderer.unmount();

    for (const status of [null, { state: 'idle', revision: 0, items: [] }]) {
      const unavailableEmpty = renderPanel(status, { unavailable: true });
      expect(
        findByTestId(unavailableEmpty.renderer, 'credential-history-unavailable')
      ).toHaveLength(1);
      expect(findByTestId(unavailableEmpty.renderer, 'credential-history-idle-empty')).toHaveLength(
        0
      );
      expect(findByTestId(unavailableEmpty.renderer, 'credential-history-empty')).toHaveLength(0);
      expect(unavailableEmpty.renderer.root.findAllByType('button')).toHaveLength(0);
      unavailableEmpty.renderer.unmount();
    }

    const idleEmpty = renderPanel({ state: 'idle', revision: 0, items: [] });
    expect(findByTestId(idleEmpty.renderer, 'credential-history-panel')).toHaveLength(1);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-toolbar')).toHaveLength(1);
    const idleNotice = findByTestId(idleEmpty.renderer, 'credential-history-idle-empty');
    expect(idleNotice).toHaveLength(1);
    expect(collectText(idleNotice[0])).toContain('monitoring.credential_history.idle_empty_title');
    expect(collectText(idleNotice[0])).toContain(
      'monitoring.credential_history.idle_empty_description'
    );
    expect(findByTestId(idleEmpty.renderer, 'credential-history-empty')).toHaveLength(0);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-unavailable')).toHaveLength(0);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-filter-empty')).toHaveLength(0);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-load-error')).toHaveLength(0);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-list')).toHaveLength(0);
    expect(findByTestId(idleEmpty.renderer, 'credential-history-pagination')).toHaveLength(1);
    idleEmpty.renderer.unmount();

    const idleWithRecords = renderPanel({
      state: 'idle',
      revision: 2,
      items: [makeItem({ id: 'idle-1', state: 'needs_review' })],
    });
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-idle-empty')).toHaveLength(0);
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-empty')).toHaveLength(0);
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-unavailable')).toHaveLength(
      0
    );
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-list')).toHaveLength(1);
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-row-idle-1')).toHaveLength(1);
    expect(
      findByTestId(idleWithRecords.renderer, 'credential-history-confirm-idle-1')
    ).toHaveLength(1);
    act(() => {
      findByTestId(idleWithRecords.renderer, 'credential-history-search-input')[0].props.onChange({
        target: { value: 'no-such-account' },
      });
    });
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-filter-empty')).toHaveLength(
      1
    );
    expect(findByTestId(idleWithRecords.renderer, 'credential-history-idle-empty')).toHaveLength(0);
    idleWithRecords.renderer.unmount();

    const recovered = renderPanel(
      { state: 'complete', revision: 5, items: [cachedItem] },
      { unavailable: true }
    );
    expect(findByTestId(recovered.renderer, 'credential-history-unavailable')).toHaveLength(1);
    expect(findByTestId(recovered.renderer, 'credential-history-row-cached-1')).toHaveLength(0);
    recovered.rerender({ unavailable: false });
    expect(findByTestId(recovered.renderer, 'credential-history-unavailable')).toHaveLength(0);
    expect(findByTestId(recovered.renderer, 'credential-history-row-cached-1')).toHaveLength(1);
    recovered.renderer.unmount();
  });

  it('renders loading skeleton on initial load and distinguishes loadError from empty state with retry', () => {
    const initial = renderPanel(null, { loading: true });
    expect(findByTestId(initial.renderer, 'credential-history-loading-skeleton')).toHaveLength(1);
    expect(findByTestId(initial.renderer, 'credential-history-empty')).toHaveLength(0);
    expect(findByTestId(initial.renderer, 'credential-history-load-error')).toHaveLength(0);
    initial.renderer.unmount();

    const failed = renderPanel(null, {
      loadError: { key: 'monitoring.credential_history.error_load_failed' },
    });
    expect(findByTestId(failed.renderer, 'credential-history-load-error')).toHaveLength(1);
    expect(findByTestId(failed.renderer, 'credential-history-empty')).toHaveLength(0);
    act(() => {
      findByTestId(failed.renderer, 'credential-history-load-retry')[0].props.onClick();
    });
    expect(failed.handlers.onRefresh).toHaveBeenCalledTimes(1);
    failed.renderer.unmount();
  });

  it('surfaces scanning, waiting, failed run notices and actionError retry without hiding the panel', () => {
    const waiting = renderPanel({
      state: 'waiting',
      waitingReason: 'upgrade_verification',
      revision: 1,
      items: [],
    });
    expect(
      collectText(findByTestId(waiting.renderer, 'credential-history-run-status')[0])
    ).toContain('monitoring.credential_history.waiting_summary');
    expect(findByTestId(waiting.renderer, 'credential-history-load-error')).toHaveLength(0);
    waiting.renderer.unmount();

    const deferred = renderPanel({
      state: 'waiting',
      waitingReason: 'awaiting_new_usage',
      revision: 1,
      items: [makeItem({ state: 'deferred', reason: 'awaiting_new_usage' })],
    });
    expect(findByTestId(deferred.renderer, 'credential-history-run-status')).toHaveLength(0);
    expect(
      collectText(findByTestId(deferred.renderer, 'credential-history-scope-note')[0])
    ).toContain('waiting_new_usage_summary');
    expect(findByTestId(deferred.renderer, 'credential-history-filter-deferred')).toHaveLength(1);
    expect(
      collectText(findByTestId(deferred.renderer, 'credential-history-filter-deferred')[0])
    ).toContain('filter_awaiting_usage');
    expect(
      collectText(findByTestId(deferred.renderer, 'credential-history-row-hist-1')[0])
    ).toContain('state_awaiting_usage');
    deferred.renderer.unmount();

    const mixedDeferred = renderPanel({
      state: 'complete',
      revision: 1,
      items: [
        makeItem({ id: 'def-usage', state: 'deferred', reason: 'awaiting_new_usage' }),
        makeItem({ id: 'def-ev', state: 'deferred', reason: 'evidence_changed' }),
      ],
    });
    expect(
      collectText(findByTestId(mixedDeferred.renderer, 'credential-history-filter-deferred')[0])
    ).toContain('filter_deferred');
    expect(
      collectText(findByTestId(mixedDeferred.renderer, 'credential-history-row-def-usage')[0])
    ).toContain('state_awaiting_usage');
    expect(
      collectText(findByTestId(mixedDeferred.renderer, 'credential-history-row-def-ev')[0])
    ).toContain('state_deferred');
    mixedDeferred.renderer.unmount();

    const backfillWaiting = renderPanel({
      state: 'waiting',
      waitingReason: 'upgrade_verification',
      gateReason: 'backfill_incomplete',
      revision: 1,
      items: [],
    });
    expect(
      collectText(findByTestId(backfillWaiting.renderer, 'credential-history-run-status')[0])
    ).toContain('monitoring.credential_history.waiting_backfill_summary');
    backfillWaiting.renderer.unmount();

    const upgradeWaiting = renderPanel({
      state: 'waiting',
      waitingReason: 'upgrade_verification',
      gateReason: 'upgrade_incomplete',
      revision: 1,
      items: [],
    });
    expect(
      collectText(findByTestId(upgradeWaiting.renderer, 'credential-history-run-status')[0])
    ).toContain('monitoring.credential_history.waiting_upgrade_summary');
    upgradeWaiting.renderer.unmount();

    const scanningProgress = renderPanel({
      state: 'scanning',
      revision: 1,
      summary: {
        totalFiles: 10,
        pendingFiles: 7,
        waitingUsageFiles: 1,
        completedFiles: 2,
      },
      items: [],
    });
    expect(
      collectText(findByTestId(scanningProgress.renderer, 'credential-history-run-status')[0])
    ).toContain('monitoring.credential_history.scanning_progress_summary:completed=3:total=10');
    scanningProgress.renderer.unmount();

    const awaitingWithTotal = renderPanel({
      state: 'waiting',
      waitingReason: 'awaiting_new_usage',
      revision: 1,
      summary: {
        totalFiles: 10,
        pendingFiles: 0,
        waitingUsageFiles: 8,
        completedFiles: 2,
      },
      items: [makeItem({ state: 'deferred', reason: 'awaiting_new_usage' })],
    });
    expect(findByTestId(awaitingWithTotal.renderer, 'credential-history-run-status')).toHaveLength(
      0
    );
    expect(
      collectText(findByTestId(awaitingWithTotal.renderer, 'credential-history-scope-note')[0])
    ).toContain('waiting_new_usage_with_total_summary:total=10:waiting=8');
    awaitingWithTotal.renderer.unmount();

    const completeWithTotal = renderPanel({
      state: 'complete',
      revision: 2,
      summary: {
        totalFiles: 10,
        pendingFiles: 0,
        waitingUsageFiles: 0,
        completedFiles: 10,
      },
      items: [makeItem({ state: 'auto_linked', reason: 'stable_account_match' })],
    });
    expect(
      collectText(findByTestId(completeWithTotal.renderer, 'credential-history-scope-note')[0])
    ).toContain('complete_with_total_summary:total=10');
    completeWithTotal.renderer.unmount();

    const failed = renderPanel(
      { state: 'failed', revision: 2, items: [] },
      { actionError: { key: 'monitoring.credential_history.error_action_failed' } }
    );
    expect(findByTestId(failed.renderer, 'credential-history-run-failed')).toHaveLength(1);
    expect(findByTestId(failed.renderer, 'credential-history-load-error')).toHaveLength(0);
    act(() => {
      findByTestId(failed.renderer, 'credential-history-action-retry')[0].props.onClick();
    });
    expect(failed.handlers.onRefresh).toHaveBeenCalledTimes(1);
    failed.renderer.unmount();
  });

  it('renders auto_linked items immediately visible without an outer collapse toggle', () => {
    const { renderer } = renderPanel({
      state: 'complete',
      revision: 3,
      items: [makeItem({ id: 'ok-1', state: 'auto_linked', reason: 'stable_account_match' })],
    });
    expect(findByTestId(renderer, 'credential-history-list')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-row-ok-1')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-toggle-panel')).toHaveLength(0);
    renderer.unmount();
  });

  it('enforces row actions, explicit confirmations, conflict lock, and display-only masked values', () => {
    const items = [
      makeItem({ id: 'review', state: 'needs_review', reason: 'ambiguous_generations' }),
      makeItem({
        id: 'review-zero',
        state: 'needs_review',
        reason: 'ambiguous_generations',
        revision: 0,
      }),
      makeItem({ id: 'auto', state: 'auto_linked', reason: 'stable_account_match' }),
      makeItem({ id: 'blocked', state: 'blocked', reason: 'identity_conflict' }),
      makeItem({ id: 'overlap', state: 'blocked', reason: 'overlapping_activity_window' }),
      makeItem({ id: 'operator-revoked', state: 'revoked', reason: 'operator_revoked' }),
      makeItem({ id: 'explicit-revoked', state: 'revoked', reason: 'existing_lineage_revoked' }),
      makeItem({ id: 'revoked-conflict', state: 'revoked', reason: 'existing_lineage_conflict' }),
      makeItem({ id: 'existing', state: 'already_linked', reason: 'existing_lineage' }),
      makeItem({ id: 'deferred', state: 'deferred', reason: 'awaiting_new_usage' }),
      makeItem({
        id: 'unknown',
        state: 'mystery_state',
        reason: 'mystery_reason',
        oldFirstMs: 0,
        oldLastMs: 0,
      }),
    ];

    const { renderer, handlers } = renderPanel({ state: 'complete', revision: 7, items });

    // Confirm / Revoke / Restore buttons match state, reason, and revision > 0 contract strictly.
    expect(findByTestId(renderer, 'credential-history-confirm-review')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-confirm-review-zero')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-revoke-auto')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-restore-operator-revoked')).toHaveLength(1);

    // Explicit lineage revocations are read-only (no restore button, not labeled as conflict).
    expect(findByTestId(renderer, 'credential-history-restore-explicit-revoked')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-locked-explicit-revoked')).toHaveLength(0);

    // Conflicts and overlaps are locked with zero forced action buttons.
    expect(findByTestId(renderer, 'credential-history-locked-blocked')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-confirm-blocked')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-restore-blocked')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-locked-overlap')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-confirm-overlap')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-locked-revoked-conflict')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-restore-revoked-conflict')).toHaveLength(0);

    // Already linked / deferred / unknown are read-only.
    for (const id of ['existing', 'deferred', 'unknown']) {
      expect(findByTestId(renderer, `credential-history-confirm-${id}`)).toHaveLength(0);
      expect(findByTestId(renderer, `credential-history-revoke-${id}`)).toHaveLength(0);
      expect(findByTestId(renderer, `credential-history-restore-${id}`)).toHaveLength(0);
    }

    // Masked row fields inside the list remain display-only (no inputs or links).
    const listSurface = findByTestId(renderer, 'credential-history-list')[0];
    expect(listSurface.findAllByType('input')).toHaveLength(0);
    expect(listSurface.findAllByType('a')).toHaveLength(0);

    // Confirm, revoke, and explicit restore all route through confirmation dialog first.
    act(() => {
      findByTestId(renderer, 'credential-history-confirm-review')[0].props.onClick();
    });
    expect(handlers.onConfirm).not.toHaveBeenCalled();
    expect(handlers.onShowConfirmation).toHaveBeenCalledTimes(1);
    act(() => {
      handlers.onShowConfirmation.mock.calls[0][0].onConfirm();
    });
    expect(handlers.onConfirm).toHaveBeenCalledWith(items[0]);

    act(() => {
      findByTestId(renderer, 'credential-history-revoke-auto')[0].props.onClick();
    });
    expect(handlers.onShowConfirmation.mock.calls[1][0].variant).toBe('danger');
    act(() => {
      handlers.onShowConfirmation.mock.calls[1][0].onConfirm();
    });
    expect(handlers.onRevoke).toHaveBeenCalledWith(items[2]);

    act(() => {
      findByTestId(renderer, 'credential-history-restore-operator-revoked')[0].props.onClick();
    });
    expect(handlers.onShowConfirmation.mock.calls[2][0].title).toBe(
      'monitoring.credential_history.dialog_restore_title'
    );
    act(() => {
      handlers.onShowConfirmation.mock.calls[2][0].onConfirm();
    });
    expect(handlers.onRestore).toHaveBeenCalledWith(items[5]);

    // Expanding unknown-state row reveals generic fallback labels, "—" for missing timestamps,
    // no raw technical codes or revisions, and no false combined total for unlinked states.
    act(() => {
      findByTestId(renderer, 'credential-history-expand-unknown')[0].props.onClick();
    });
    const detail = findByTestId(renderer, 'credential-history-detail-unknown')[0];
    const detailText = collectText(detail);
    expect(collectText(findByTestId(renderer, 'credential-history-row-unknown')[0])).toContain(
      'monitoring.credential_history.reason_unknown'
    );
    expect(detailText).not.toContain('mystery_reason');
    expect(detailText).toContain('—');
    expect(detailText).not.toContain('#3');
    expect(detailText).not.toContain('monitoring.credential_history.segment_total');
    expect(detailText).not.toContain('monitoring.credential_history.scope_note');
    renderer.unmount();
  });

  it('shows combined snapshot totals only for linked rows and keeps unlinked segments separate', () => {
    const linkedItem = makeItem({
      id: 'linked-ag',
      provider: 'antigravity',
      account: 'e••••',
      oldIndex: '••••0001',
      newIndex: '••••0002',
      state: 'auto_linked',
      reason: 'stable_account_match',
      oldCalls: 159_491,
      newCalls: 20_819,
      oldTokens: 32_460_684_075,
      newTokens: 3_947_908_381,
      revision: 1,
    });
    const reviewItem = makeItem({
      id: 'review-cx',
      provider: 'codex',
      state: 'needs_review',
      reason: 'ambiguous_generations',
      oldCalls: 12,
      newCalls: 40,
      oldTokens: 1_200,
      newTokens: 4_500,
      revision: 2,
    });

    const { renderer } = renderPanel({
      state: 'complete',
      revision: 4,
      items: [linkedItem, reviewItem],
    });

    const linkedRowText = collectText(
      findByTestId(renderer, 'credential-history-row-linked-ag')[0]
    );
    expect(linkedRowText).toContain('180,310');
    expect(linkedRowText).toContain('36.4B');
    expect(linkedRowText).toContain('monitoring.credential_history.row_calls_linked_breakdown');
    expect(linkedRowText).toContain('Antigravity');
    expect(linkedRowText).not.toMatch(/\bstable_account_match\b/);

    const reviewRowText = collectText(
      findByTestId(renderer, 'credential-history-row-review-cx')[0]
    );
    for (const [segment, value] of [
      ['legacy', '12'],
      ['current', '40'],
      ['legacy', '1.2K'],
      ['current', '4.5K'],
    ]) {
      expect(reviewRowText).toContain(
        `monitoring.credential_history.row_unlinked_${segment}_value:value=${value}`
      );
    }
    expect(reviewRowText).not.toContain('monitoring.credential_history.segment_total');
    expect(reviewRowText).not.toContain('5.7K');

    act(() => {
      findByTestId(renderer, 'credential-history-expand-linked-ag')[0].props.onClick();
      findByTestId(renderer, 'credential-history-expand-review-cx')[0].props.onClick();
    });

    const linkedDetailText = collectText(
      findByTestId(renderer, 'credential-history-detail-linked-ag')[0]
    );
    expect(linkedDetailText).toContain('monitoring.credential_history.segment_total');
    expect(linkedDetailText).toContain('180,310');
    expect(linkedDetailText).toContain('36.4B');
    expect(linkedDetailText).toContain('36,408,592,456');
    expect(linkedDetailText).not.toMatch(/\bstable_account_match\b/);
    expect(linkedDetailText).not.toContain('#1');

    const reviewDetailText = collectText(
      findByTestId(renderer, 'credential-history-detail-review-cx')[0]
    );
    expect(reviewDetailText).toContain('monitoring.credential_history.unlinked_detail_hint');
    expect(reviewDetailText).not.toContain('monitoring.credential_history.segment_total');
    expect(reviewDetailText).not.toMatch(/\bambiguous_generations\b/);
    expect(reviewDetailText).not.toContain('#2');
    renderer.unmount();
  });

  it('filters by account/index search, canonical provider, and status tabs, distinguishing no-match empty state with reset', () => {
    const items = [
      makeItem({
        id: 'cx-review',
        provider: 'codex',
        account: 'alice***@example.com',
        oldIndex: 'old_alpha_01',
        newIndex: 'new_alpha_02',
        state: 'needs_review',
      }),
      makeItem({
        id: 'cl-conflict',
        provider: 'anthropic',
        account: 'bob***@example.com',
        oldIndex: 'old_beta_01',
        newIndex: 'new_beta_02',
        state: 'blocked',
        reason: 'identity_conflict',
      }),
      makeItem({
        id: 'cl-linked',
        provider: 'claude',
        account: 'carol***@example.com',
        oldIndex: 'old_gamma_01',
        newIndex: 'new_gamma_02',
        state: 'auto_linked',
        reason: 'stable_account_match',
      }),
    ];

    const { renderer } = renderPanel({ state: 'complete', revision: 5, items });

    // Provider filter canonicalizes anthropic + claude under one Claude option.
    const providerSelect = findSelectByAriaLabel(
      renderer,
      'monitoring.credential_history.provider_filter_aria_label'
    );
    expect(providerSelect.props.options).toEqual([
      { value: 'all', label: 'monitoring.credential_history.provider_filter_all' },
      { value: 'claude', label: 'Claude' },
      { value: 'codex', label: 'Codex' },
    ]);

    act(() => {
      providerSelect.props.onChange('claude');
    });
    expect(findRows(renderer).map((row) => row.props['data-testid'])).toEqual([
      'credential-history-row-cl-conflict',
      'credential-history-row-cl-linked',
    ]);

    // Status filter narrows to conflict (blocked) inside selected provider.
    act(() => {
      findByTestId(renderer, 'credential-history-filter-blocked')[0].props.onClick();
    });
    expect(findRows(renderer).map((row) => row.props['data-testid'])).toEqual([
      'credential-history-row-cl-conflict',
    ]);

    // Search matches masked index (case-insensitive) and shows no-match empty state when unfulfilled.
    const searchInput = findByTestId(renderer, 'credential-history-search-input')[0];
    act(() => {
      searchInput.props.onChange({ target: { value: '  BETA_02 ' } });
    });
    expect(findRows(renderer)).toHaveLength(1);

    act(() => {
      searchInput.props.onChange({ target: { value: 'nonexistent-index' } });
    });
    expect(findRows(renderer)).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-filter-empty')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-empty')).toHaveLength(0);
    expect(findByTestId(renderer, 'credential-history-load-error')).toHaveLength(0);

    // Resetting filters clears search, provider, and status back to all 3 items.
    act(() => {
      findByTestId(renderer, 'credential-history-filter-reset')[0].props.onClick();
    });
    expect(findRows(renderer)).toHaveLength(3);
    expect(findByTestId(renderer, 'credential-history-search-input')[0].props.value).toBe('');
    renderer.unmount();
  });

  it('paginates with initial size 20, switches page size, clamps without blank pages on shrink, and resets page on filter change', () => {
    const buildItems = (count: number): CredentialHistoryItem[] =>
      Array.from({ length: count }, (_, idx) => {
        const num = idx + 1;
        return makeItem({
          id: `item-${num}`,
          provider: num % 2 === 0 ? 'claude' : 'codex',
          account: `user${String(num).padStart(2, '0')}***@example.com`,
          oldIndex: `old_${num}`,
          newIndex: `new_${num}`,
          state: num % 3 === 0 ? 'blocked' : 'auto_linked',
          reason: num % 3 === 0 ? 'identity_conflict' : 'stable_account_match',
        });
      });

    const all45 = buildItems(45);
    const { renderer, rerender } = renderPanel({
      state: 'complete',
      revision: 10,
      items: all45,
    });

    // All conflicts are shown before linked rows; first page still contains exactly 20.
    expect(findRows(renderer)).toHaveLength(20);
    expect(findByTestId(renderer, 'credential-history-row-item-45')).toHaveLength(1);
    expect(
      findRows(renderer)
        .slice(0, 15)
        .every((row) => row.props['data-state'] === 'blocked')
    ).toBe(true);
    expect(findByTestId(renderer, 'credential-history-pagination-prev')[0].props.disabled).toBe(
      true
    );

    // Advance to the last page; every row must appear exactly once across pages.
    const rowIds = () => findRows(renderer).map((row) => row.props['data-testid']);
    const seen = rowIds();
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    seen.push(...rowIds());
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    expect(findRows(renderer)).toHaveLength(5);
    expect(new Set([...seen, ...rowIds()]).size).toBe(45);
    expect(findByTestId(renderer, 'credential-history-pagination-next')[0].props.disabled).toBe(
      true
    );

    // Shrink dataset from 45 -> 15 while on page 3: clamps immediately to page 1 with zero blank page.
    rerender({ status: { state: 'complete', revision: 11, items: buildItems(15) } });
    expect(findRows(renderer)).toHaveLength(15);
    expect(findByTestId(renderer, 'credential-history-row-item-1')).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-row-item-15')).toHaveLength(1);

    // Restore 45 items -> stays clamped on page 1 instead of jumping back to stale page 3.
    rerender({ status: { state: 'complete', revision: 12, items: all45 } });
    expect(findRows(renderer)).toHaveLength(20);
    expect(findByTestId(renderer, 'credential-history-row-item-45')).toHaveLength(1);

    // Switch page size to 10 -> shows 10 rows and resets to page 1.
    const pageSizeSelect = findSelectByAriaLabel(renderer, 'monitoring.page_size_label');
    act(() => {
      pageSizeSelect.props.onChange('10');
    });
    expect(findRows(renderer)).toHaveLength(10);
    expect(findRows(renderer).every((row) => row.props['data-state'] === 'blocked')).toBe(true);

    // Navigate to page 2, then apply a status filter -> page resets to 1 so matching rows are visible.
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    expect(findRows(renderer).some((row) => row.props['data-state'] === 'auto_linked')).toBe(true);
    act(() => {
      findByTestId(renderer, 'credential-history-filter-blocked')[0].props.onClick();
    });
    expect(findRows(renderer)).toHaveLength(10);
    expect(findRows(renderer).every((row) => row.props['data-state'] === 'blocked')).toBe(true);

    // Navigate to page 2 within blocked items, then search -> resets to page 1.
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    expect(findRows(renderer)).toHaveLength(5);
    act(() => {
      findByTestId(renderer, 'credential-history-search-input')[0].props.onChange({
        target: { value: 'user03' },
      });
    });
    expect(findRows(renderer)).toHaveLength(1);
    expect(findByTestId(renderer, 'credential-history-row-item-3')).toHaveLength(1);

    // Clear search, go to page 2 again, then filter by provider -> resets to page 1.
    act(() => {
      findByTestId(renderer, 'credential-history-search-clear')[0].props.onClick();
    });
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    expect(findRows(renderer)).toHaveLength(5);
    act(() => {
      findSelectByAriaLabel(
        renderer,
        'monitoring.credential_history.provider_filter_aria_label'
      ).props.onChange('claude');
    });
    expect(findRows(renderer)).toHaveLength(7);
    expect(findByTestId(renderer, 'credential-history-row-item-6')).toHaveLength(1);

    // Switch page size to 50 from page 2 on unfiltered list -> shows all 45 rows on page 1.
    act(() => {
      findByTestId(renderer, 'credential-history-filter-all')[0].props.onClick();
      findSelectByAriaLabel(
        renderer,
        'monitoring.credential_history.provider_filter_aria_label'
      ).props.onChange('all');
    });
    act(() => {
      findByTestId(renderer, 'credential-history-pagination-next')[0].props.onClick();
    });
    act(() => {
      findSelectByAriaLabel(renderer, 'monitoring.page_size_label').props.onChange('50');
    });
    expect(findRows(renderer)).toHaveLength(45);
    renderer.unmount();
  });

  it('keeps monitoring.credential_history keys and placeholders aligned across all 4 locales', () => {
    const extractPlaceholders = (value: string) =>
      Array.from(value.matchAll(/\{\{([^}]+)\}\}/g))
        .map((match) => match[1].trim())
        .sort()
        .join(',');

    const locales = [
      ['en', enLocale.monitoring.credential_history],
      ['zh-CN', zhCNLocale.monitoring.credential_history],
      ['zh-TW', zhTWLocale.monitoring.credential_history],
      ['ru', ruLocale.monitoring.credential_history],
    ] as const;

    const baselineKeys = Object.keys(enLocale.monitoring.credential_history).sort();
    for (const runState of CREDENTIAL_HISTORY_RUN_STATES) {
      expect(baselineKeys).toContain(`run_state_${runState}`);
    }
    expect(baselineKeys).toContain('run_state_unknown');
    for (const itemState of CREDENTIAL_HISTORY_ITEM_STATES) {
      expect(baselineKeys).toContain(`state_${itemState}`);
    }
    expect(baselineKeys).toContain('state_unknown');
    for (const reason of CREDENTIAL_HISTORY_REASON_CODES) {
      expect(baselineKeys).toContain(`reason_${reason}`);
    }
    expect(baselineKeys).toContain('reason_unknown');
    for (const key of [
      'unavailable_title',
      'unavailable_description',
      'idle_empty_title',
      'idle_empty_description',
    ]) {
      expect(baselineKeys).toContain(key);
    }

    expect(enLocale.monitoring.credential_history.title).toBe('Account links');
    expect(zhCNLocale.monitoring.credential_history.title).toBe('账号关联');
    expect(zhCNLocale.monitoring.credential_history.state_blocked).toBe('存在冲突');
    expect(zhCNLocale.monitoring.credential_history.filter_blocked).toBe('存在冲突');

    for (const [, section] of locales) {
      const record = section as Record<string, string>;
      expect(Object.keys(record).sort()).toEqual(baselineKeys);
      for (const key of baselineKeys) {
        expect(record[key].trim().length).toBeGreaterThan(0);
        expect(extractPlaceholders(record[key])).toBe(
          extractPlaceholders(
            (enLocale.monitoring.credential_history as Record<string, string>)[key]
          )
        );
      }
    }
  });
});
