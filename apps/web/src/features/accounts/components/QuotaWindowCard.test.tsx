import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import type {
  AccountDetailQuotaWindow,
  AccountDetailWindowUsageSummary,
} from '@/features/accounts/model/accountDetailViewModel';
import { QuotaWindowCard } from './QuotaWindowCard';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>();
  return {
    ...actual,
    useTranslation: () => ({
      t: (key: string) => key,
      i18n: { language: 'en-US' },
    }),
  };
});

const readText = (value: unknown): string => {
  if (typeof value === 'string' || typeof value === 'number') return String(value);
  if (Array.isArray(value)) return value.map(readText).join('');
  if (value && typeof value === 'object' && 'children' in value) {
    return readText((value as { children?: unknown }).children);
  }
  return '';
};

const formatDisplayRange = (fromMs: number, toMs: number): string => {
  const formatter = new Intl.DateTimeFormat('en-US', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
  return `${formatter.format(fromMs)} — ${formatter.format(toMs)}`;
};

const usage = (
  overrides: Partial<AccountDetailWindowUsageSummary> = {}
): AccountDetailWindowUsageSummary => ({
  fromMs: 1_000,
  toMs: 2_000,
  matched: true,
  totalRequests: 100,
  successCalls: 99,
  failureCalls: 1,
  totalTokens: 1_000_000,
  totalCost: 100,
  successRate: 99,
  lastSeenMs: 2_000,
  syncStatus: 'ready',
  scopeMatchStatus: 'complete',
  unmatchedRequests: 0,
  ...overrides,
});

const emptyUsage = (
  overrides: Partial<AccountDetailWindowUsageSummary> = {}
): AccountDetailWindowUsageSummary =>
  usage({
    matched: false,
    totalRequests: 0,
    successCalls: 0,
    failureCalls: 0,
    totalTokens: 0,
    totalCost: 0,
    successRate: null,
    lastSeenMs: null,
    syncStatus: 'empty',
    ...overrides,
  });

const makeWindow = (overrides: Partial<AccountDetailQuotaWindow> = {}): AccountDetailQuotaWindow =>
  ({
    key: 'five-hour',
    label: '5H',
    kind: 'five_hour',
    remainingPercent: 40,
    usedPercent: 60,
    resetLabel: '-',
    resetAtMs: 20_000,
    resetAccuracy: 'estimated',
    limitWindowSeconds: 18_000,
    fromMs: 1_000,
    toMs: 2_000,
    source: 'codex',
    observationSource: 'response_header',
    observedAtMs: 2_000,
    windowMode: 'fixed',
    cycleStartMs: 1_000,
    cycleEndMs: 20_000,
    modelScope: { kind: 'all', complete: true },
    boundaryAccuracy: 'derived',
    stale: false,
    usage: usage(),
    currentUsage: usage(),
    previousUsage: usage({ fromMs: -17_999_000, toMs: 1_000, successRate: 98 }),
    previousPeriod: 'previous',
    forecast: { requests: 200, tokens: 2_000_000, cost: 200, basis: 'quota' },
    ...overrides,
  }) as AccountDetailQuotaWindow;

const renderCard = (
  window: AccountDetailQuotaWindow,
  mode?: 'standard' | 'model' | 'other',
  nowMs?: number
): ReactTestRenderer => {
  let renderer!: ReactTestRenderer;
  act(() => {
    renderer = create(<QuotaWindowCard window={window} mode={mode} locale="en-US" nowMs={nowMs} />);
  });
  return renderer;
};

describe('QuotaWindowCard', () => {
  it('renders the standard quota as previous, current, and forecast columns', () => {
    const renderer = renderCard(makeWindow());
    expect(renderer.root.findByProps({ 'data-quota-standard-comparison': 'true' })).toBeTruthy();
    const columns = renderer.root.findByProps({ 'data-quota-standard-comparison': 'true' });
    const forecast = columns.findAll((node) =>
      node.props.className?.includes('compareColumnPrediction')
    )[0];
    if (!forecast) throw new Error('forecast column not found');
    const forecastText = readText(forecast);
    expect(forecastText).toContain('accounts.detail_forecast_requests');
    expect(forecastText).toContain('accounts.detail_forecast_tokens');
    expect(forecastText).toContain('accounts.detail_forecast_cost');
    expect(forecastText).toContain('$200.00');
    expect(forecastText).toContain('accounts.detail_forecast_basis_quota');
    expect(forecastText).not.toContain('accounts.detail_success_rate');
    expect(
      forecast.findByProps({ 'data-quota-forecast-success-rate': 'unavailable' })
    ).toBeTruthy();
    expect(renderer.root.findAllByProps({ 'data-quota-progress': 'shared' })).toHaveLength(1);

    const previous = renderer.root.findByProps({ 'data-quota-usage-period': 'previous' });
    const previousText = readText(previous);
    expect(previousText).toContain('accounts.detail_success_rate');
    expect(previousText).toContain('$100.00');
    expect(previousText).not.toContain('accounts.detail_used');
  });

  it('treats the Codex main family scope as an account-wide standard quota', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'codex_main', complete: true },
      })
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'standard' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-standard-comparison': 'true' })).toHaveLength(
      1
    );
    expect(renderer.root.findAllByProps({ 'data-quota-model-comparison': 'true' })).toHaveLength(0);
  });

  it('infers other mode for a fixed billing interval', () => {
    const renderer = renderCard(
      makeWindow({
        kind: 'billing',
        windowMode: 'fixed',
        limitWindowSeconds: 30 * 24 * 60 * 60,
        cycleStartMs: 1_000,
        cycleEndMs: 30 * 24 * 60 * 60 * 1_000,
      })
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'other' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-standard-comparison': 'true' })).toHaveLength(
      0
    );
  });

  it('renders standard card with incomplete boundary notice for unknown boundary standard window', () => {
    const renderer = renderCard(
      makeWindow({
        kind: 'weekly',
        windowMode: 'unknown',
        modelScope: { kind: 'all', complete: true },
        limitWindowSeconds: null,
        fromMs: null,
        toMs: null,
        cycleStartMs: null,
        cycleEndMs: null,
        usage: undefined,
        currentUsage: undefined,
        previousUsage: undefined,
        forecast: undefined,
      })
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'standard' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'other' })).toHaveLength(0);
    const cardText = readText(renderer.root);
    expect(cardText).toContain('accounts.detail_window_boundary_incomplete');
  });

  it('uses semantic colors for the current usage metric icons', () => {
    const renderer = renderCard(makeWindow());
    const current = renderer.root.findByProps({ 'data-quota-usage-period': 'current' });
    const icons = current.findAll(
      (node) => typeof node.props.className === 'string' && node.props.className.includes('rowIcon')
    );

    expect(icons).toHaveLength(4);
    expect(icons.map((node) => node.props.className)).toEqual([
      expect.stringContaining('rowIconBlue'),
      expect.stringContaining('rowIconTeal'),
      expect.stringContaining('rowIconAmber'),
      expect.stringContaining('rowIconGreen'),
    ]);

    const forecast = renderer.root.findAll(
      (node) =>
        typeof node.props.className === 'string' &&
        node.props.className.includes('compareColumnPrediction')
    )[0];
    if (!forecast) throw new Error('forecast column not found');
    const forecastIcons = forecast.findAll(
      (node) => typeof node.props.className === 'string' && node.props.className.includes('rowIcon')
    );
    expect(forecastIcons.map((node) => node.props.className)).toEqual([
      expect.stringContaining('rowIconBlue'),
      expect.stringContaining('rowIconTeal'),
      expect.stringContaining('rowIconAmber'),
    ]);
  });

  it('uses the shared compact formatter for large token counts', () => {
    const renderer = renderCard(
      makeWindow({
        currentUsage: usage({ totalTokens: 1_000_190_000 }),
      })
    );
    const currentText = readText(
      renderer.root.findByProps({ 'data-quota-usage-period': 'current' })
    );

    expect(currentText).toContain('1.0B');
    expect(currentText).not.toContain('1000.2M');
  });

  it('uses complete fixed-cycle boundaries instead of the current data cutoff', () => {
    const cycleStartMs = Date.parse('2026-08-05T10:00:00Z');
    const cycleEndMs = Date.parse('2026-08-05T15:00:00Z');
    const dataEndMs = Date.parse('2026-08-05T11:40:00Z');
    const window = makeWindow({
      cycleStartMs,
      cycleEndMs,
      usage: usage({ fromMs: cycleStartMs, toMs: dataEndMs }),
      currentUsage: usage({ fromMs: cycleStartMs, toMs: dataEndMs }),
    });

    for (const mode of ['standard', 'model'] as const) {
      const renderer = renderCard(window, mode);
      const current = renderer.root.findByProps({ 'data-quota-usage-period': 'current' });
      const currentText = readText(current);

      expect(currentText).toContain(formatDisplayRange(cycleStartMs, cycleEndMs));
      expect(currentText).not.toContain(formatDisplayRange(cycleStartMs, dataEndMs));
    }
  });

  it('suppresses the sliding reset in an unconfirmed lifecycle card', () => {
    const sliding = makeWindow({
      resetAtMs: Date.now() + 60 * 60 * 1000,
      resetLabel: 'sliding reset',
      boundaryAccuracy: 'unknown',
      availability: 'active',
      currentCycle: null,
      usage: null,
      currentUsage: null,
      forecast: null,
    });
    const idleText = readText(renderCard(sliding).root);
    const liveText = readText(
      renderCard({ ...sliding, availability: undefined, currentCycle: undefined }).root
    );
    const unknownAvailabilityText = readText(
      renderCard({ ...sliding, availability: 'unknown', currentCycle: null, previousCycle: null })
        .root
    );
    expect(idleText).toContain('accounts.detail_current_window_boundary_unconfirmed');
    expect(idleText).not.toContain('accounts.detail_quota_reset_at');
    expect(liveText).toContain('accounts.detail_quota_reset_at');
    expect(unknownAvailabilityText).toContain('accounts.detail_quota_reset_at');
    expect(unknownAvailabilityText).not.toContain(
      'accounts.detail_current_window_boundary_unconfirmed'
    );
  });

  it('does not present a provisional current candidate as a confirmed range', () => {
    const currentStartMs = Date.parse('2026-08-28T17:42:00Z');
    const currentEndMs = Date.parse('2026-08-28T22:42:00Z');
    const previousStartMs = Date.parse('2026-08-28T07:23:00Z');
    const previousEndMs = Date.parse('2026-08-28T12:23:00Z');
    const window = makeWindow({
      boundaryAccuracy: 'unknown',
      cycleStartMs: currentStartMs,
      cycleEndMs: currentEndMs,
      usage: null,
      currentUsage: null,
      previousUsage: usage({ fromMs: previousStartMs, toMs: previousEndMs }),
      forecast: null,
      currentCycle: {
        id: 2,
        activationId: 1,
        state: 'provisional',
        scheduledStartMs: currentStartMs,
        scheduledEndMs: currentEndMs,
        actualStartMs: currentStartMs,
        actualEndMs: null,
        durationSeconds: 5 * 60 * 60,
        boundaryAccuracy: 'unknown',
        endReason: '',
        parentCycleId: null,
        forecastEligible: false,
      },
      previousCycle: {
        id: 1,
        activationId: 1,
        state: 'closed',
        scheduledStartMs: previousStartMs,
        scheduledEndMs: previousEndMs,
        actualStartMs: previousStartMs,
        actualEndMs: previousEndMs,
        durationSeconds: 5 * 60 * 60,
        boundaryAccuracy: 'exact',
        endReason: 'scheduled',
        parentCycleId: null,
        forecastEligible: false,
      },
    });

    const renderer = renderCard(window);
    const current = renderer.root.findByProps({ 'data-quota-usage-period': 'current' });
    const previous = renderer.root.findByProps({ 'data-quota-usage-period': 'previous' });

    expect(readText(current)).toContain('accounts.detail_current_window_boundary_unconfirmed');
    expect(readText(current)).not.toContain(formatDisplayRange(currentStartMs, currentEndMs));
    expect(readText(previous)).toContain(formatDisplayRange(previousStartMs, previousEndMs));
  });

  it('shows actual usage dates after early reset and retains the planned range in a tip', () => {
    const scheduledStartMs = Date.parse('2026-08-09T00:28:00Z');
    const scheduledEndMs = Date.parse('2026-08-16T00:28:00Z');
    const actualEndMs = Date.parse('2026-08-11T00:00:00Z');
    const window = makeWindow({
      previousCycle: {
        id: 1,
        activationId: 1,
        state: 'closed',
        scheduledStartMs,
        scheduledEndMs,
        actualStartMs: scheduledStartMs,
        actualEndMs,
        durationSeconds: 7 * 24 * 60 * 60,
        boundaryAccuracy: 'exact',
        endReason: 'early_reset',
        parentCycleId: null,
        forecastEligible: false,
      },
      previousUsage: usage({ fromMs: scheduledStartMs, toMs: actualEndMs }),
    });

    for (const mode of ['standard', 'model'] as const) {
      const renderer = renderCard(window, mode);
      const previous = renderer.root.findByProps({ 'data-quota-usage-period': 'previous' });
      const previousText = readText(previous);

      expect(previousText).toContain(formatDisplayRange(scheduledStartMs, actualEndMs));
      expect(previousText).not.toContain(formatDisplayRange(scheduledStartMs, scheduledEndMs));
      expect(
        previous.findByProps({ ariaLabel: 'accounts.detail_quota_planned_range' })
      ).toBeTruthy();
      expect(window.previousUsage).toMatchObject({
        fromMs: scheduledStartMs,
        toMs: actualEndMs,
      });
    }
  });

  it('labels rolling comparisons separately and exposes stale boundary evidence', () => {
    const renderer = renderCard(
      makeWindow({
        label: 'Last 24 hours',
        windowMode: 'rolling',
        previousPeriod: 'previous_equal_range',
        forecast: null,
        boundaryAccuracy: 'estimated',
        stale: true,
      })
    );
    const text = readText(renderer.root);
    expect(text).toContain('Last 24 hours');
    expect(text).toContain('accounts.detail_previous_equal_range');
    expect(text).toContain('accounts.detail_rolling_estimated_recovery');
    expect(text).toContain('accounts.quota_boundary_estimated');
    expect(text).toContain('accounts.detail_quota_snapshot_stale');
    expect(text).toContain('accounts.detail_quota_history');
    expect(text).toContain('accounts.detail_quota_observed_usage');
    expect(text).not.toContain('accounts.detail_current_forecast');
    expect(renderer.root.findAllByProps({ 'data-quota-usage-forecast': 'true' })).toHaveLength(0);
  });

  it.each([null, emptyUsage()])(
    'does not warn about missing stats on confirmed empty periods',
    (previousUsage) => {
      const renderer = renderCard(
        makeWindow({
          previousPeriod: previousUsage ? 'previous' : null,
          previousUsage,
          currentUsage: emptyUsage(),
          usage: emptyUsage(),
          forecast: null,
          forecastState: 'recalibrating',
        }),
        'standard'
      );
      expect(renderer.root.findAllByProps({ role: 'alert' })).toHaveLength(0);
      expect(readText(renderer.root)).toContain('accounts.quota_forecast_state_recalibrating');
    }
  );

  it.each(['standard', 'model'] as const)(
    'keeps expired %s data in history without presenting a live balance',
    (mode) => {
      const renderer = renderCard(
        makeWindow({
          stale: false,
          source: 'antigravity',
          description: 'It will fully refresh in 2 hours.',
          currentUsage: null,
          usage: null,
          forecast: null,
        }),
        mode,
        20_000
      );
      const text = readText(renderer.root);
      expect(text).not.toContain('fully refresh');
      expect(text).toContain('accounts.detail_quota_expired_at');
      expect(text).toContain('accounts.detail_quota_last_remaining');
      expect(text).not.toContain('accounts.detail_quota_reset_at');
      expect(text).not.toContain('accounts.detail_current_forecast');
      expect(readText(renderer.root.findByType('details'))).toContain('$100.00');
    }
  );

  it('renders lifecycle, reset, reopening, and subwindow evidence', () => {
    const renderer = renderCard(
      makeWindow({
        availability: 'active',
        activationGeneration: 2,
        relationshipKind: 'concurrent_subwindow',
        containerProviderWindowId: 'weekly',
        previousCycle: {
          id: 1,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: 1_000,
          scheduledEndMs: 2_000,
          actualStartMs: 1_000,
          actualEndMs: 1_500,
          durationSeconds: 1,
          boundaryAccuracy: 'exact',
          endReason: 'provider_reset',
          parentCycleId: null,
          forecastEligible: false,
        },
      })
    );

    expect(renderer.root.findByProps({ 'data-quota-window-availability': 'active' })).toBeTruthy();
    expect(renderer.root.findByProps({ 'data-quota-lifecycle-notice': 'reopened' })).toBeTruthy();
    expect(
      renderer.root.findByProps({ 'data-quota-lifecycle-notice': 'provider_reset' })
    ).toBeTruthy();
    expect(
      renderer.root.findByProps({ 'data-quota-window-relationship': 'subwindow' })
    ).toBeTruthy();
    const text = readText(renderer.root);
    expect(text).toContain('accounts.detail_quota_window_reopened');
    expect(text).toContain('accounts.detail_quota_window_provider_reset');
    expect(text).toContain('accounts.detail_quota_window_subwindow');
  });

  it('uses the specific inactive lifecycle warning instead of the generic stale warning', () => {
    const renderer = renderCard(
      makeWindow({
        availability: 'inactive',
        stale: true,
        usage: null,
        currentUsage: null,
        previousUsage: null,
        forecast: null,
      })
    );

    expect(
      renderer.root.findByProps({ 'data-quota-window-availability': 'inactive' })
    ).toBeTruthy();
    expect(renderer.root.findByProps({ 'data-quota-lifecycle-notice': 'inactive' })).toBeTruthy();
    const text = readText(renderer.root);
    expect(text).toContain('accounts.detail_quota_window_inactive');
    expect(text).not.toContain('accounts.detail_quota_snapshot_stale');
  });

  it('does not render interval usage for non-window quota', () => {
    const renderer = renderCard(
      makeWindow({
        windowMode: 'non_window',
        usage: null,
        currentUsage: null,
        previousUsage: null,
        previousPeriod: null,
        forecast: null,
      })
    );
    const text = readText(renderer.root);
    expect(text).toContain('accounts.detail_used');
    expect(text).not.toContain('accounts.detail_window_stats_empty');
    expect(text).not.toContain('accounts.detail_window_requests');
    expect(text).not.toContain('accounts.detail_current_window');
  });

  it('renders model quota cards with an unavailable-usage warning', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'models', models: ['demo-model'], complete: true },
        usage: null,
        currentUsage: null,
        previousUsage: null,
        forecast: null,
      }),
      'model'
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'model' })).toHaveLength(1);
    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning).toBeTruthy();
    expect(warning.props.role).toBe('alert');
    expect(warning.props['data-quota-window-warning-reason']).toBe('usage_unavailable');
    expect(renderer.root.findByProps({ 'data-quota-window-icon': 'model' })).toBeTruthy();
    expect(renderer.root.findAllByProps({ 'data-quota-progress': 'shared' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-standard-comparison': 'true' })).toHaveLength(
      0
    );
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
    expect(readText(renderer.root)).toContain('accounts.detail_model_window_usage_unavailable');
    expect(readText(renderer.root)).toContain(
      'accounts.detail_model_window_usage_unavailable_desc'
    );
  });

  it('shows a neutral empty-usage hint when both windows are explicitly empty', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'models', models: ['demo-model'], complete: true },
        usage: emptyUsage(),
        currentUsage: emptyUsage(),
        previousUsage: emptyUsage({ fromMs: -17_999_000, toMs: 1_000 }),
        forecast: null,
      }),
      'model'
    );

    expect(renderer.root.findByProps({ 'data-quota-window-empty': 'true' })).toBeTruthy();
    expect(renderer.root.findAllByProps({ 'data-quota-model-warning': 'true' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ role: 'alert' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-quota-model-comparison': 'true' })).toHaveLength(0);
    expect(readText(renderer.root)).toContain('accounts.detail_model_window_empty_usage');
  });

  it('keeps the empty-usage state neutral only when the snapshot is current', () => {
    const renderer = renderCard(
      makeWindow({
        stale: true,
        modelScope: { kind: 'models', models: ['demo-model'], complete: true },
        usage: emptyUsage(),
        currentUsage: emptyUsage(),
        previousUsage: emptyUsage({ fromMs: -17_999_000, toMs: 1_000 }),
        forecast: null,
      }),
      'model'
    );

    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning.props['data-quota-window-warning-reason']).toBe('stale');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
    expect(readText(warning)).toContain('accounts.detail_quota_snapshot_stale');
    expect(renderer.root.findAllByProps({ 'data-quota-source-warnings': 'true' })).toHaveLength(0);
  });

  it('does not treat an incomplete model scope as an empty window', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'models', models: ['demo-model'], complete: true },
        usage: emptyUsage({ scopeMatchStatus: 'partial', unmatchedRequests: 3 }),
        currentUsage: emptyUsage({ scopeMatchStatus: 'partial', unmatchedRequests: 3 }),
        previousUsage: emptyUsage({ fromMs: -17_999_000, toMs: 1_000 }),
        forecast: null,
      }),
      'model'
    );

    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning.props['data-quota-window-warning-reason']).toBe('scope_incomplete');
    expect(readText(warning)).toContain('accounts.detail_scope_incomplete');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
  });

  it('renders model quota cards with previous, current, and forecast columns', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
      }),
      'model'
    );

    const comparison = renderer.root.findByProps({ 'data-quota-model-comparison': 'true' });
    expect(comparison.findByProps({ 'data-quota-usage-period': 'previous' })).toBeTruthy();
    expect(comparison.findByProps({ 'data-quota-usage-period': 'current' })).toBeTruthy();
    expect(comparison.findByProps({ 'data-quota-usage-forecast': 'true' })).toBeTruthy();
    expect(readText(comparison)).toContain('accounts.detail_forecast_requests');
    expect(readText(comparison)).toContain('accounts.detail_forecast_tokens');
    expect(readText(comparison)).toContain('accounts.detail_forecast_cost');
    expect(readText(comparison)).not.toContain('accounts.detail_model_window_stats_unavailable');
    expect(renderer.root.findAllByProps({ 'data-quota-standard-comparison': 'true' })).toHaveLength(
      0
    );
  });

  it('warns when a model quota boundary is incomplete even if usage exists', () => {
    const renderer = renderCard(
      makeWindow({
        kind: 'weekly',
        windowMode: 'unknown',
        modelScope: { kind: 'models', models: ['gpt-5'], complete: true },
        limitWindowSeconds: null,
        fromMs: null,
        toMs: null,
        cycleStartMs: null,
        cycleEndMs: null,
        usage: usage(),
        currentUsage: usage(),
        previousUsage: usage({ fromMs: -604_799_000, toMs: 1_000 }),
        forecast: { requests: 200, tokens: 2_000_000, cost: 200, basis: 'quota' },
      }),
      'model'
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'model' })).toHaveLength(1);
    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning.props['data-quota-window-warning-reason']).toBe('boundary_incomplete');
    expect(readText(warning)).toContain('accounts.detail_window_boundary_incomplete');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
    expect(readText(renderer.root)).not.toContain('accounts.detail_model_window_stats_unavailable');
    expect(readText(renderer.root)).not.toContain(
      'accounts.detail_model_window_stats_unavailable_desc'
    );
    expect(renderer.root.findAllByProps({ 'data-quota-model-comparison': 'true' })).toHaveLength(0);
  });

  it('keeps model comparisons when only the previous window has actual usage', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
        usage: emptyUsage(),
        currentUsage: emptyUsage(),
        forecast: { requests: 120, tokens: 1_200_000, cost: 120, basis: 'previous' },
      }),
      'model'
    );

    const comparison = renderer.root.findByProps({ 'data-quota-model-comparison': 'true' });
    const current = comparison.findByProps({ 'data-quota-usage-period': 'current' });
    const currentText = readText(current);
    expect(renderer.root.findAllByProps({ 'data-quota-model-warning': 'true' })).toHaveLength(0);
    expect(currentText).toContain('accounts.detail_model_window_empty_usage');
    expect(currentText).not.toContain('accounts.detail_window_stats_empty');
    expect(readText(comparison)).toContain('accounts.detail_forecast_basis_previous');
  });

  it('keeps model comparisons when only the current window has actual usage', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
        usage: usage(),
        currentUsage: usage(),
        previousUsage: emptyUsage({ fromMs: -17_999_000, toMs: 1_000 }),
        forecast: null,
      }),
      'model'
    );

    const comparison = renderer.root.findByProps({ 'data-quota-model-comparison': 'true' });
    const previous = comparison.findByProps({ 'data-quota-usage-period': 'previous' });
    const current = comparison.findByProps({ 'data-quota-usage-period': 'current' });
    const previousText = readText(previous);
    const currentText = readText(current);
    expect(previousText).toContain('accounts.detail_model_window_empty_usage');
    expect(previousText).not.toContain('accounts.detail_window_stats_empty');
    expect(currentText).toContain('accounts.detail_usage_requests');
    expect(currentText).toContain('accounts.detail_usage_tokens');
    expect(currentText).toContain('accounts.detail_usage_cost');
    expect(currentText).not.toContain('accounts.detail_model_window_empty_usage');
    expect(renderer.root.findAllByProps({ 'data-quota-model-warning': 'true' })).toHaveLength(0);
  });

  it('distinguishes unavailable usage from an explicit empty period and keeps the alert visible when previous usage exists', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
        usage: null,
        currentUsage: null,
        previousUsage: usage({ fromMs: -17_999_000, toMs: 1_000, successRate: 98 }),
        forecast: null,
      }),
      'model'
    );

    const comparison = renderer.root.findByProps({ 'data-quota-model-comparison': 'true' });
    const current = comparison.findByProps({ 'data-quota-usage-period': 'current' });
    const currentText = readText(current);
    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(currentText).toContain('accounts.detail_model_window_usage_unavailable');
    expect(currentText).not.toContain('accounts.detail_model_window_empty_usage');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
    expect(warning.props.role).toBe('alert');
    expect(warning.props['data-quota-window-warning-reason']).toBe('usage_unavailable');
    expect(readText(warning)).toContain('accounts.detail_model_window_usage_unavailable');
    expect(readText(warning)).toContain('accounts.detail_model_window_usage_unavailable_desc');
  });

  it('warns when the current window sync status is unknown even if previous usage or forecast exists', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
        usage: usage({ matched: false, syncStatus: 'unknown' }),
        currentUsage: usage({ matched: false, syncStatus: 'unknown' }),
        previousUsage: usage({ fromMs: -17_999_000, toMs: 1_000, successRate: 98 }),
        forecast: { requests: 120, tokens: 1_200_000, cost: 120, basis: 'previous' },
      }),
      'model'
    );

    const comparison = renderer.root.findByProps({ 'data-quota-model-comparison': 'true' });
    const current = comparison.findByProps({ 'data-quota-usage-period': 'current' });
    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(readText(current)).toContain('accounts.detail_model_window_usage_unavailable');
    expect(warning.props.role).toBe('alert');
    expect(warning.props['data-quota-window-warning-reason']).toBe('usage_unavailable');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
  });

  it('does not let a quota-based forecast suppress the unavailable current-window warning', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'family', key: 'gemini', complete: true },
        usage: null,
        currentUsage: null,
        previousUsage: emptyUsage({ fromMs: -17_999_000, toMs: 1_000 }),
        forecast: { requests: 80, tokens: 800_000, cost: 80, basis: 'quota' },
      }),
      'model'
    );

    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning.props.role).toBe('alert');
    expect(warning.props['data-quota-window-warning-reason']).toBe('usage_unavailable');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
  });

  it('keeps the scope-incomplete alert when current window is empty with partial scope even if previous usage exists', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'models', models: ['demo-model'], complete: true },
        usage: emptyUsage({ scopeMatchStatus: 'partial', unmatchedRequests: 3 }),
        currentUsage: emptyUsage({ scopeMatchStatus: 'partial', unmatchedRequests: 3 }),
        previousUsage: usage({ fromMs: -17_999_000, toMs: 1_000, successRate: 98 }),
        forecast: null,
      }),
      'model'
    );

    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    expect(warning.props.role).toBe('alert');
    expect(warning.props['data-quota-window-warning-reason']).toBe('scope_incomplete');
    expect(readText(warning)).toContain('accounts.detail_scope_incomplete');
    expect(renderer.root.findAllByProps({ 'data-quota-window-empty': 'true' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-quota-source-warnings': 'true' })).toHaveLength(0);
  });

  it('merges missing model scope into the single alert while keeping stale evidence separate', () => {
    const renderer = renderCard(
      makeWindow({
        stale: true,
        modelScope: { kind: 'models', models: [], complete: false },
        usage: null,
        currentUsage: null,
        previousUsage: null,
        forecast: null,
      }),
      'model'
    );

    const warning = renderer.root.findByProps({ 'data-quota-model-warning': 'true' });
    const sourceWarnings = renderer.root.findByProps({ 'data-quota-source-warnings': 'true' });
    expect(warning.props.role).toBe('alert');
    expect(readText(warning)).toContain('accounts.detail_scope_unknown');
    expect(readText(sourceWarnings)).toContain('accounts.detail_quota_snapshot_stale');
    expect(readText(sourceWarnings)).not.toContain('accounts.detail_scope_unknown');
    expect(renderer.root.findAllByProps({ role: 'alert' })).toHaveLength(1);
  });

  it('explains unknown window boundaries without rendering interval usage', () => {
    const renderer = renderCard(
      makeWindow({
        windowMode: 'unknown',
        usage: null,
        currentUsage: null,
        previousUsage: null,
        previousPeriod: null,
        forecast: null,
      })
    );
    const text = readText(renderer.root);
    expect(text).toContain('accounts.detail_window_boundary_incomplete');
    expect(text).not.toContain('accounts.detail_window_stats_empty');
    expect(text).not.toContain('accounts.detail_window_requests');
    expect(text).not.toContain('accounts.detail_current_window');
  });

  it('explains when provider model scope is not queryable', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'feature', key: 'future_feature', complete: false },
        usage: null,
        currentUsage: null,
        previousUsage: null,
        forecast: null,
      })
    );
    expect(readText(renderer.root)).toContain('accounts.detail_scope_unknown');
  });

  it('fails closed for an incomplete all scope instead of rendering account-wide comparison stats', () => {
    const renderer = renderCard(
      makeWindow({
        modelScope: { kind: 'all', complete: false },
        usage: usage({ totalRequests: 250, totalTokens: 29_000_000, totalCost: 21.23 }),
        currentUsage: usage({ totalRequests: 250, totalTokens: 29_000_000, totalCost: 21.23 }),
        previousUsage: usage({ totalRequests: 250, totalTokens: 29_000_000, totalCost: 21.23 }),
        forecast: { requests: 250, tokens: 29_000_000, cost: 21.23, basis: 'previous' },
      })
    );

    expect(renderer.root.findAllByProps({ 'data-quota-card-mode': 'model' })).toHaveLength(1);
    expect(renderer.root.findAllByProps({ 'data-quota-model-comparison': 'true' })).toHaveLength(0);
    expect(readText(renderer.root)).toContain('accounts.detail_scope_unknown');
  });

  it('renders a header icon keyed by window kind', () => {
    const fiveHour = renderCard(makeWindow({ kind: 'five_hour' }));
    expect(fiveHour.root.findByProps({ 'data-quota-window-icon': 'five_hour' })).toBeTruthy();

    const weekly = renderCard(makeWindow({ kind: 'weekly' }));
    expect(weekly.root.findByProps({ 'data-quota-window-icon': 'weekly' })).toBeTruthy();
  });

  it('keeps comparison details and source metadata visible by default', () => {
    const renderer = renderCard(makeWindow());
    expect(renderer.root.findByProps({ 'data-quota-standard-comparison': 'true' })).toBeTruthy();
    expect(renderer.root.findAllByProps({ 'data-quota-extra-toggle': 'true' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-quota-source-warnings': 'true' })).toHaveLength(0);
    expect(readText(renderer.root)).toContain('accounts.detail_quota_latest_observation_time');
  });

  it('hides interval usage and folds amount-only windows into the compact shape', () => {
    const renderer = renderCard(
      makeWindow({
        kind: 'billing',
        windowMode: 'non_window',
        amountLabel: '剩余 $140.00 / $1000.00',
        usage: null,
        currentUsage: null,
        previousUsage: null,
        previousPeriod: null,
        forecast: null,
      })
    );
    const text = readText(renderer.root);
    expect(text).toContain('剩余 $140.00 / $1000.00');
    expect(renderer.root.findAllByProps({ 'data-quota-usage-period': 'current' })).toHaveLength(0);
    expect(renderer.root.findAllByProps({ 'data-quota-extra-toggle': 'true' })).toHaveLength(0);
    expect(renderer.root.findByProps({ 'data-quota-window-icon': 'billing' })).toBeTruthy();
  });

  it('groups source-meta warnings into a dedicated region', () => {
    const renderer = renderCard(
      makeWindow({
        stale: true,
        modelScope: { kind: 'models', models: [], complete: false },
      })
    );
    const warnings = renderer.root.findByProps({ 'data-quota-source-warnings': 'true' });
    const text = readText(warnings);
    expect(text).toContain('accounts.detail_quota_snapshot_stale');
    expect(text).not.toContain('accounts.detail_scope_unknown');
    expect(readText(renderer.root.findByProps({ 'data-quota-model-warning': 'true' }))).toContain(
      'accounts.detail_scope_unknown'
    );
  });

  it('renders non-percentage summary metric cards with amountLabel and no empty progress bar', () => {
    const renderer = renderCard(
      makeWindow({
        key: 'generic:summary:balance',
        label: 'Balance',
        kind: 'summary',
        windowMode: 'non_window',
        remainingPercent: null,
        usedPercent: null,
        amountLabel: '$12.50',
        modelScope: { kind: 'feature', key: 'Balance', complete: true },
        usage: null,
        currentUsage: null,
        previousUsage: null,
        previousPeriod: null,
        forecast: null,
      }),
      'other'
    );

    const card = renderer.root.findByProps({ 'data-quota-metric-only': 'true' });
    expect(card).toBeTruthy();
    const valueEl = renderer.root.findByProps({ 'data-quota-metric-value': 'true' });
    expect(readText(valueEl)).toContain('$12.50');
    expect(readText(card)).not.toContain('accounts.detail_used');
    expect(readText(card)).not.toContain('accounts.detail_quota_remaining_label');
    expect(renderer.root.findAllByProps({ role: 'progressbar' })).toHaveLength(0);
  });

  it('shows cumulative usage boundaries and remaining capacity after a refill', () => {
    const startMs = Date.UTC(2026, 11, 21, 7);
    const endMs = startMs + 7 * 86_400_000;
    const lastRefillAtMs = startMs + 3 * 86_400_000;
    const renderer = renderCard(
      makeWindow({
        cycleStartMs: lastRefillAtMs,
        cycleEndMs: endMs,
        accountingCycle: { startMs, endMs, complete: true, refillCount: 2, lastRefillAtMs },
        forecast: { basis: 'segment_delta', requests: 160, tokens: 1_600_000, cost: 160 },
        forecastRemaining: { requests: 60, tokens: 600_000, cost: 60 },
        forecastObservedAtMs: lastRefillAtMs + 3_600_000,
      })
    );
    const current = renderer.root.findByProps({ 'data-quota-usage-period': 'current' });
    expect(readText(current)).toContain(formatDisplayRange(startMs, endMs));
    const details = readText(renderer.root.findByProps({ 'data-quota-accounting': 'true' }));
    expect(details).toContain('accounts.detail_quota_refill_count');
    expect(details).toContain('accounts.detail_quota_refill_time');
    expect(details).toContain('accounts.detail_forecast_remaining');
    expect(details).toContain('accounts.detail_forecast_observed');
    expect(readText(renderer.root)).toContain('accounts.detail_forecast_basis_segment');
  });

  it('retains refill evidence but hides remaining capacity when a window expires in the drawer', () => {
    const endMs = 20_000;
    const renderer = renderCard(
      makeWindow({
        accountingCycle: {
          startMs: 1_000,
          endMs,
          complete: true,
          refillCount: 1,
          lastRefillAtMs: 5_000,
        },
        forecast: { basis: 'segment_delta', requests: 160, tokens: 1_600_000, cost: 160 },
        forecastRemaining: { requests: 60, tokens: 600_000, cost: 60 },
        forecastObservedAtMs: 8_000,
      }),
      'model',
      endMs
    );
    const text = readText(renderer.root);
    expect(text).toContain('accounts.detail_quota_refill_count');
    expect(text).toContain('accounts.detail_quota_history');
    expect(text).not.toContain('accounts.detail_forecast_remaining');
    expect(text).not.toContain('accounts.detail_forecast_observed');
  });

  it('surfaces recalibrating and insufficient_evidence forecast states without changing the column title', () => {
    const recalibrating = renderCard(
      makeWindow({
        forecast: null,
        forecastState: 'recalibrating',
      })
    );
    const recalibratingCol = recalibrating.root.findByProps({
      'data-quota-forecast-state': 'recalibrating',
    });
    const recalibratingText = readText(recalibratingCol);
    expect(recalibratingText).toContain('accounts.detail_current_forecast');
    expect(recalibratingText).toContain('accounts.quota_forecast_state_recalibrating');
    expect(recalibratingText).toContain('accounts.detail_forecast_state_recalibrating');
    expect(recalibrating.root.findAllByProps({ 'data-quota-usage-forecast': 'true' })).toHaveLength(
      0
    );

    const insufficient = renderCard(
      makeWindow({
        forecast: null,
        forecastState: 'insufficient_evidence',
      })
    );
    const insufficientCol = insufficient.root.findByProps({
      'data-quota-forecast-state': 'insufficient_evidence',
    });
    const insufficientText = readText(insufficientCol);
    expect(insufficientText).toContain('accounts.detail_current_forecast');
    expect(insufficientText).toContain('accounts.quota_forecast_state_insufficient_evidence');
    expect(insufficientText).toContain('accounts.detail_forecast_state_insufficient_evidence');
    expect(insufficient.root.findAllByProps({ 'data-quota-usage-forecast': 'true' })).toHaveLength(
      0
    );
  });

  it('binds previous history range, reset notice, planned tooltip, and refill count to accountingCycle.previousPeriod even after current refills', () => {
    const currentStartMs = Date.UTC(2026, 11, 20, 0);
    const currentEndMs = currentStartMs + 7 * 86_400_000;
    const currentRefillAtMs = currentStartMs + 2 * 86_400_000;
    const prevStartMs = Date.UTC(2026, 11, 13, 0);
    const prevActualEndMs = Date.UTC(2026, 11, 18, 6);
    const prevScheduledEndMs = currentStartMs;

    const renderer = renderCard(
      makeWindow({
        cycleStartMs: currentRefillAtMs,
        cycleEndMs: currentEndMs,
        accountingCycle: {
          startMs: currentStartMs,
          endMs: currentEndMs,
          complete: true,
          refillCount: 1,
          lastRefillAtMs: currentRefillAtMs,
          previousPeriod: {
            startMs: prevStartMs,
            endMs: prevActualEndMs,
            scheduledStartMs: prevStartMs,
            scheduledEndMs: prevScheduledEndMs,
            endReason: 'early_reset',
            boundaryAccuracy: 'exact',
            refillCount: 2,
          },
        },
        previousCycle: {
          id: 9,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: currentStartMs,
          scheduledEndMs: currentEndMs,
          actualStartMs: currentStartMs,
          actualEndMs: currentRefillAtMs,
          durationSeconds: 7 * 86_400,
          boundaryAccuracy: 'exact',
          endReason: 'provider_reset',
          parentCycleId: null,
          forecastEligible: false,
        },
        previousUsage: usage({ fromMs: prevStartMs, toMs: prevActualEndMs, totalCost: 42 }),
      })
    );
    const previousCol = renderer.root.findByProps({ 'data-quota-usage-period': 'previous' });
    const previousText = readText(previousCol);
    expect(previousText).toContain(formatDisplayRange(prevStartMs, prevActualEndMs));
    expect(previousText).not.toContain(formatDisplayRange(prevStartMs, prevScheduledEndMs));
    expect(previousText).toContain('$42.00');
    expect(
      previousCol.findByProps({ ariaLabel: 'accounts.detail_quota_planned_range' })
    ).toBeTruthy();
    expect(
      renderer.root.findByProps({ 'data-quota-lifecycle-notice': 'early_reset' })
    ).toBeTruthy();
    expect(
      renderer.root.findAllByProps({ 'data-quota-lifecycle-notice': 'provider_reset' })
    ).toHaveLength(0);
    const details = readText(renderer.root.findByProps({ 'data-quota-accounting': 'true' }));
    expect(details).toContain('accounts.detail_quota_refill_count');
    expect(details).toContain('accounts.detail_quota_previous_refill_count');
  });

  it('prefers native accounting previous over a different previousPeriod and does not leak unselected or malformed metadata', () => {
    const currentStartMs = Date.UTC(2026, 11, 20, 0);
    const currentEndMs = currentStartMs + 7 * 86_400_000;
    const nativePrevStartMs = currentStartMs - 7 * 86_400_000;
    const differentStartMs = currentStartMs - 5 * 86_400_000;
    const differentEndMs = currentStartMs - 86_400_000;

    const nativeWon = renderCard(
      makeWindow({
        accountingCycle: {
          startMs: currentStartMs,
          endMs: currentEndMs,
          complete: true,
          refillCount: 0,
          previousStartMs: nativePrevStartMs,
          previousEndMs: currentStartMs,
          previousPeriod: {
            startMs: differentStartMs,
            endMs: differentEndMs,
            scheduledStartMs: differentStartMs,
            scheduledEndMs: currentStartMs,
            endReason: 'provider_reset',
            boundaryAccuracy: 'exact',
            refillCount: 3,
          },
        },
        previousUsage: usage({ fromMs: nativePrevStartMs, toMs: currentStartMs, totalCost: 88 }),
      })
    );
    const nativePrevText = readText(
      nativeWon.root.findByProps({ 'data-quota-usage-period': 'previous' })
    );
    expect(nativePrevText).toContain(formatDisplayRange(nativePrevStartMs, currentStartMs));
    expect(nativePrevText).toContain('$88.00');
    expect(
      nativeWon.root.findAllByProps({ 'data-quota-lifecycle-notice': 'provider_reset' })
    ).toHaveLength(0);
    expect(readText(nativeWon.root)).not.toContain('accounts.detail_quota_previous_refill_count');

    for (const previousPeriod of [null, undefined]) {
      const rejected = renderCard(
        makeWindow({
          accountingCycle: {
            startMs: currentStartMs,
            endMs: currentEndMs,
            complete: true,
            refillCount: 0,
            ...(previousPeriod === null ? { previousPeriod } : {}),
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: differentStartMs,
            scheduledEndMs: currentStartMs,
            actualStartMs: differentStartMs,
            actualEndMs: differentEndMs,
            durationSeconds: 7 * 86_400,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
          previousUsage: usage({ fromMs: differentStartMs, toMs: differentEndMs, totalCost: 77 }),
        })
      );
      const previousText = readText(
        rejected.root.findByProps({ 'data-quota-usage-period': 'previous' })
      );
      expect(previousText).not.toContain('$77.00');
      expect(previousText).toContain('accounts.detail_model_window_usage_unavailable');
      expect(
        rejected.root.findAllByProps({ 'data-quota-lifecycle-notice': 'early_reset' })
      ).toHaveLength(0);
    }
  });

  it('retains expired previousPeriod data in history fold and distinguishes incomplete, empty, and unavailable states', () => {
    const currentStartMs = Date.UTC(2026, 11, 20, 0);
    const currentEndMs = currentStartMs + 7 * 86_400_000;
    const prevStartMs = Date.UTC(2026, 11, 13, 0);
    const prevEndMs = Date.UTC(2026, 11, 18, 0);
    const baseAccounting = {
      startMs: currentStartMs,
      endMs: currentEndMs,
      complete: true,
      refillCount: 0,
      previousPeriod: {
        startMs: prevStartMs,
        endMs: prevEndMs,
        scheduledStartMs: prevStartMs,
        scheduledEndMs: currentStartMs,
        endReason: 'provider_reset' as const,
        boundaryAccuracy: 'exact' as const,
        refillCount: 1,
      },
    };

    const expired = renderCard(
      makeWindow({
        stale: true,
        accountingCycle: baseAccounting,
        currentUsage: null,
        usage: null,
        forecast: null,
        previousUsage: usage({
          fromMs: prevStartMs,
          toMs: prevEndMs,
          totalCost: 55,
          coverageIncomplete: true,
        }),
      })
    );
    const historyText = readText(expired.root.findByType('details'));
    expect(historyText).toContain(formatDisplayRange(prevStartMs, prevEndMs));
    expect(historyText).toContain('$55.00');
    expect(historyText).not.toContain('accounts.detail_quota_observed_usage');
    const expiredMeta = readText(expired.root.findByProps({ 'data-quota-accounting': 'true' }));
    expect(expiredMeta).toContain('accounts.detail_quota_previous_incomplete');
    expect(expiredMeta).toContain('accounts.detail_quota_previous_refill_count');
    expect(
      expired.root.findByProps({ 'data-quota-lifecycle-notice': 'provider_reset' })
    ).toBeTruthy();

    const incompleteEmpty = renderCard(
      makeWindow({
        accountingCycle: baseAccounting,
        previousUsage: emptyUsage({
          fromMs: prevStartMs,
          toMs: prevEndMs,
          coverageIncomplete: true,
        }),
      })
    );
    expect(
      readText(incompleteEmpty.root.findByProps({ 'data-quota-usage-period': 'previous' }))
    ).toContain('accounts.detail_quota_previous_incomplete');

    const unresolvedScope = renderCard(
      makeWindow({
        accountingCycle: baseAccounting,
        previousUsage: emptyUsage({
          fromMs: prevStartMs,
          toMs: prevEndMs,
          scopeMatchStatus: 'partial',
          unmatchedRequests: 3,
        }),
      })
    );
    const unresolvedText = readText(
      unresolvedScope.root.findByProps({ 'data-quota-usage-period': 'previous' })
    );
    expect(unresolvedText).toContain('accounts.detail_scope_incomplete');
    expect(unresolvedText).not.toContain('accounts.detail_model_window_empty_usage');

    const noStats = renderCard(
      makeWindow({
        accountingCycle: baseAccounting,
        usage: emptyUsage(),
        currentUsage: emptyUsage(),
        forecast: null,
        previousUsage: emptyUsage({
          fromMs: prevStartMs,
          toMs: prevEndMs,
          coverageIncomplete: true,
        }),
      })
    );
    expect(readText(noStats.root)).toContain('accounts.detail_quota_previous_incomplete');

    const confirmedEmpty = renderCard(
      makeWindow({
        accountingCycle: baseAccounting,
        previousUsage: emptyUsage({ fromMs: prevStartMs, toMs: prevEndMs }),
      })
    );
    expect(
      readText(confirmedEmpty.root.findByProps({ 'data-quota-usage-period': 'previous' }))
    ).toContain('accounts.detail_model_window_empty_usage');

    const unavailable = renderCard(
      makeWindow({
        accountingCycle: baseAccounting,
        previousUsage: null,
      })
    );
    expect(
      readText(unavailable.root.findByProps({ 'data-quota-usage-period': 'previous' }))
    ).toContain('accounts.detail_model_window_usage_unavailable');
  });

  it('renders unavailable and partial cost states without formatting unavailable zero as $0.00', () => {
    const startMs = Date.UTC(2026, 3, 1, 0, 0, 0);
    const endMs = startMs + 5 * 3_600_000;

    const allPartialUsage = {
      fromMs: startMs,
      toMs: endMs,
      matched: true,
      totalRequests: 1,
      successCalls: 1,
      failureCalls: 0,
      totalTokens: 1_500_000,
      totalCost: 0,
      pricingUnavailable: true,
      pricingPartial: true,
      successRate: 100,
      lastSeenMs: endMs,
      syncStatus: 'ready',
      scopeMatchStatus: 'complete',
      unmatchedRequests: 0,
    };
    const allPartialCard = renderCard(
      makeWindow({
        usage: allPartialUsage,
        currentUsage: allPartialUsage,
        previousUsage: null,
        forecast: {
          requests: 4,
          tokens: 6_000_000,
          cost: 0,
          costUnavailable: true,
          basis: 'quota',
        },
      })
    );
    const allPartialCurrentText = readText(
      allPartialCard.root.findByProps({ 'data-quota-usage-period': 'current' })
    );
    const allPartialForecastText = readText(
      allPartialCard.root.findByProps({ 'data-quota-usage-forecast': 'true' })
    );
    expect(allPartialCurrentText).toContain('—');
    expect(allPartialCurrentText).not.toContain('$0.00');
    expect(allPartialForecastText).toContain('—');
    expect(allPartialForecastText).not.toContain('$0.00');

    const mixedUsage = {
      fromMs: startMs,
      toMs: endMs,
      matched: true,
      totalRequests: 2,
      successCalls: 2,
      failureCalls: 0,
      totalTokens: 2_500_000,
      totalCost: 1.0,
      pricingPartial: true,
      successRate: 100,
      lastSeenMs: endMs,
      syncStatus: 'ready',
      scopeMatchStatus: 'complete',
      unmatchedRequests: 0,
    };
    const mixedCard = renderCard(
      makeWindow({
        usage: mixedUsage,
        currentUsage: mixedUsage,
        previousUsage: null,
        forecast: null,
      })
    );
    expect(
      readText(mixedCard.root.findByProps({ 'data-quota-usage-period': 'current' }))
    ).toContain('≈$1.00');

    const freeUsage = {
      fromMs: startMs,
      toMs: endMs,
      matched: true,
      totalRequests: 1,
      successCalls: 1,
      failureCalls: 0,
      totalTokens: 1_000_000,
      totalCost: 0,
      successRate: 100,
      lastSeenMs: endMs,
      syncStatus: 'ready',
      scopeMatchStatus: 'complete',
      unmatchedRequests: 0,
    };
    const freeCard = renderCard(
      makeWindow({
        usage: freeUsage,
        currentUsage: freeUsage,
        previousUsage: null,
        forecast: null,
      })
    );
    expect(
      readText(freeCard.root.findByProps({ 'data-quota-usage-period': 'current' }))
    ).toContain('$0.00');
  });
});
