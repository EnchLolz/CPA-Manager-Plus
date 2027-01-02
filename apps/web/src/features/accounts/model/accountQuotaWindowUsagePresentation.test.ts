import { describe, expect, it } from 'vitest';
import type { MonitoringAccountWindowUsageItem } from '@/services/api/usageService';
import type { AccountRow } from './accountRows';
import { accountWindowUsageRequestKey } from './accountWindowUsageRows';
import {
  resolveAccountQuotaWindowUsageAndForecast,
  type AccountQuotaWindowUsagePresentationInput,
} from './accountQuotaWindowUsagePresentation';

const makeAccountRow = (overrides: Partial<AccountRow> = {}): AccountRow =>
  ({
    key: 'account:test:key',
    selectionKey: 'account:test:key',
    fileName: 'account.json',
    provider: 'codex',
    accountLabel: 'test@example.com',
    planType: 'plus',
    priority: 0,
    disabled: false,
    runtimeOnly: false,
    authIndex: '1',
    updatedAtMs: 1000,
    statusMessage: '',
    raw: {
      name: 'account.json',
      type: 'codex',
    },
    usage: {
      success: 0,
      failure: 0,
      successRate: 100,
      recentRequests: [],
    },
    quota: {
      status: 'ok',
      remainingPercent: 100,
      usedPercent: 0,
      resetLabel: '-',
      resetAtMs: null,
      resetAccuracy: 'unknown',
      planType: 'plus',
      source: 'none',
    },
    ...overrides,
  }) as AccountRow;

const makeUsageItem = (
  overrides: Partial<MonitoringAccountWindowUsageItem> = {}
): MonitoringAccountWindowUsageItem => ({
  row_key: 'account:test:key',
  matched: true,
  from_ms: 1000,
  to_ms: 2000,
  total_requests: 10,
  success_calls: 9,
  failure_calls: 1,
  total_tokens: 15_000,
  total_cost: 1.5,
  success_rate: 0.9,
  last_seen_ms: 1500,
  sync_status: 'ready',
  scope_match_status: 'complete',
  unmatched_requests: 0,
  ...overrides,
});

describe('accountQuotaWindowUsagePresentation', () => {
  it('correctly maps matched current usage to cost and tokens', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 3000,
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ total_cost: 2.5, total_tokens: 20_000 })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(2.5);
    expect(result.currentTokens).toBe(20_000);
  });

  it('handles matched actual 0 correctly', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ total_cost: 0, total_tokens: 0, total_requests: 0 })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(0);
    expect(result.currentTokens).toBe(0);
  });

  it('does not treat unmatched current usage as trusted 0 or trusted actual', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ matched: false })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(false);
    expect(result.currentCost).toBeNull();
    expect(result.currentTokens).toBeNull();
  });

  it('does not treat incomplete model scope as trusted current actual', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ scope_match_status: 'partial' })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(false);
    expect(result.currentCost).toBeNull();
    expect(result.currentTokens).toBeNull();
  });

  it('produces forecast when current usage and reliable quota progress are available', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 5000,
      usedPercent: 50,
      quotaProgressObservedAtMs: 3000,
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        reqKey,
        makeUsageItem({
          total_cost: 2.0,
          total_tokens: 10_000,
          last_seen_ms: 2500,
        }),
      ],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(2.0);
    expect(result.currentTokens).toBe(10_000);
    expect(result.forecast).not.toBeNull();
    expect(result.forecastCost).toBe(4.0); // 2.0 / 0.5
    expect(result.forecastTokens).toBe(20_000);
  });

  it('supports previous usage fallback when current has no observation', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 5000,
      usedPercent: 20,
      quotaProgressObservedAtMs: 2000,
    };
    const prevReqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'previous');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        prevReqKey,
        makeUsageItem({
          total_cost: 10.0,
          total_tokens: 50_000,
        }),
      ],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(false);
    // Detail VM gets the forecast from previous cycle:
    expect(result.forecast).not.toBeNull();
    expect(result.forecast?.cost).toBe(10.0);
    // But list presentation must NOT show standalone forecast without current actual:
    expect(result.forecastCost).toBeNull();
    expect(result.forecastTokens).toBeNull();
  });

  it('does not forecast rolling window as fixed/calendar', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'rolling-1',
      providerWindowId: 'rolling-1',
      windowMode: 'rolling',
      usedPercent: 50,
      quotaProgressObservedAtMs: 3000,
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'rolling-1', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ total_cost: 1.0, total_tokens: 5000, last_seen_ms: 2000 })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(1.0);
    expect(result.forecast).toBeNull();
    expect(result.forecastCost).toBeNull();
  });

  it('does not forecast when stale or inactive lifecycle', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 5000,
      usedPercent: 50,
      quotaProgressObservedAtMs: 3000,
      availability: 'inactive',
      stale: true,
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [reqKey, makeUsageItem({ total_cost: 2.0, total_tokens: 10_000, last_seen_ms: 2500 })],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.forecast).toBeNull();
  });

  it('does not do unsafe quota scaling when usage observation is after quota progress observation', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 5000,
      usedPercent: 50,
      quotaProgressObservedAtMs: 2000, // quota observed at 2000
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        reqKey,
        makeUsageItem({
          total_cost: 3.0,
          total_tokens: 15_000,
          last_seen_ms: 2500, // usage occurred AFTER quota observation
        }),
      ],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(3.0);
    // Scaling should not be attempted on current usage that is ahead of quota observation
    expect(result.forecast).toBeNull();
    expect(result.forecastCost).toBeNull();
  });

  it('ensures forecast is never lower than trusted current actual', () => {
    const row = makeAccountRow();
    const window: AccountQuotaWindowUsagePresentationInput = {
      key: 'five-hour',
      providerWindowId: 'five-hour',
      windowMode: 'fixed',
      cycleStartMs: 1000,
      cycleEndMs: 5000,
      usedPercent: 80,
      quotaProgressObservedAtMs: 3000,
    };
    const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current');
    // If estimateWindowUsage somehow gave a smaller result than trusted actual, forecast is discarded
    const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
      [
        reqKey,
        makeUsageItem({
          total_cost: 10.0,
          total_tokens: 100_000,
          last_seen_ms: 2500,
        }),
      ],
    ]);

    const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
    expect(result.hasTrustedCurrentActual).toBe(true);
    expect(result.currentCost).toBe(10.0);
    if (result.forecast) {
      expect(result.forecast.cost).toBeGreaterThanOrEqual(10.0);
      expect(result.forecast.tokens).toBeGreaterThanOrEqual(100_000);
    }
  });

  describe('Claude lifecycle generation and forecast degradation', () => {
    const naturalStartMs = Date.parse('2026-12-14T00:00:00Z');
    const resetDetectedAtMs = Date.parse('2026-12-19T00:00:00Z');
    const naturalEndMs = Date.parse('2026-12-21T00:00:00Z');
    const makeClaudeRow = () =>
      makeAccountRow({
        key: 'claude.json\u0000claude-1',
        selectionKey: 'claude.json\u0000claude-1',
        fileName: 'claude.json',
        provider: 'claude',
        authIndex: 'claude-1',
        raw: { name: 'claude.json', type: 'claude', provider: 'claude' },
      });

    it('enters recalibrating instead of extrapolating after a same-natural-cycle Claude early reset', () => {
      const row = makeClaudeRow();
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 2,
        remainingPercent: 98,
        cycleStartMs: resetDetectedAtMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: resetDetectedAtMs + 60_000,
        quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
        currentCycle: {
          id: 2,
          activationId: 1,
          state: 'active',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: resetDetectedAtMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 1,
          forecastEligible: true,
        },
        previousCycle: {
          id: 1,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: naturalStartMs,
          actualEndMs: resetDetectedAtMs,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: 'early_reset',
          parentCycleId: null,
          forecastEligible: true,
        },
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: resetDetectedAtMs,
            to_ms: resetDetectedAtMs + 60_000,
            total_requests: 12,
            total_tokens: 120_000,
            total_cost: 4.5,
            last_seen_ms: resetDetectedAtMs + 30_000,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: naturalStartMs,
            to_ms: resetDetectedAtMs,
            total_requests: 500,
            total_tokens: 5_000_000,
            total_cost: 257.66,
            last_seen_ms: resetDetectedAtMs - 1_000,
          }),
        ],
      ]);

      const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(result.hasTrustedCurrentActual).toBe(true);
      expect(result.currentCost).toBe(4.5);
      expect(result.forecast).toBeNull();
      expect(result.forecastCost).toBeNull();
      expect(result.forecastTokens).toBeNull();
      expect(result.forecastState).toBe('recalibrating');
    });

    it.each(['early_reset', 'provider_reset'] as const)(
      'never falls back to an incomplete %s previous cycle even when forecastEligible is true',
      (endReason) => {
        const row = makeClaudeRow();
        const window: AccountQuotaWindowUsagePresentationInput = {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: resetDetectedAtMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: resetDetectedAtMs + 60_000,
          quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: resetDetectedAtMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: resetDetectedAtMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: resetDetectedAtMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason,
            parentCycleId: null,
            forecastEligible: true,
          },
        };
        const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'seven-day',
              from_ms: resetDetectedAtMs,
              to_ms: resetDetectedAtMs + 60_000,
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'seven-day',
              from_ms: naturalStartMs,
              to_ms: resetDetectedAtMs,
              total_requests: 400,
              total_tokens: 4_000_000,
              total_cost: 200,
              last_seen_ms: resetDetectedAtMs - 1_000,
            }),
          ],
        ]);

        const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
        expect(result.forecast).toBeNull();
        expect(result.forecastCost).toBeNull();
        expect(result.forecastState).not.toBe('ready');
      }
    );

    it('allows fallback to a complete scheduled previous cycle on Claude', () => {
      const row = makeClaudeRow();
      const prevStartMs = naturalStartMs - 7 * 24 * 3600 * 1000;
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 0,
        remainingPercent: 100,
        cycleStartMs: naturalStartMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: naturalStartMs + 60_000,
        quotaProgressObservedAtMs: naturalStartMs + 60_000,
        currentCycle: {
          id: 2,
          activationId: 1,
          state: 'active',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: naturalStartMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 1,
          forecastEligible: true,
        },
        previousCycle: {
          id: 1,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: prevStartMs,
          scheduledEndMs: naturalStartMs,
          actualStartMs: prevStartMs,
          actualEndMs: naturalStartMs,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: 'scheduled',
          parentCycleId: null,
          forecastEligible: true,
        },
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: naturalStartMs,
            to_ms: naturalStartMs + 60_000,
            total_requests: 0,
            total_tokens: 0,
            total_cost: 0,
            last_seen_ms: null,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: prevStartMs,
            to_ms: naturalStartMs,
            total_requests: 300,
            total_tokens: 3_000_000,
            total_cost: 120,
            last_seen_ms: naturalStartMs - 1_000,
          }),
        ],
      ]);

      const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(result.forecast).toMatchObject({ basis: 'previous', cost: 120, tokens: 3_000_000 });
      expect(result.forecastState).toBe('ready');
    });

    it('rejects pre-reset usage range, missing lifecycle, snapshot failure, lagging sync, and sub-1% progress on Claude', () => {
      const row = makeClaudeRow();
      const confirmedCurrentCycle = {
        id: 2,
        activationId: 1,
        state: 'active' as const,
        scheduledStartMs: naturalStartMs,
        scheduledEndMs: naturalEndMs,
        actualStartMs: naturalStartMs,
        actualEndMs: null,
        durationSeconds: 7 * 24 * 3600,
        boundaryAccuracy: 'exact' as const,
        endReason: '',
        parentCycleId: null,
        forecastEligible: true,
      };
      const baseWindow: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 20,
        remainingPercent: 80,
        cycleStartMs: naturalStartMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: naturalStartMs + 60_000,
        quotaProgressObservedAtMs: naturalStartMs + 60_000,
        currentCycle: confirmedCurrentCycle,
        previousCycle: null,
      };
      const reqKey = accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current');
      const alignedUsage = makeUsageItem({
        row_key: row.selectionKey,
        window_key: 'seven-day',
        from_ms: naturalStartMs,
        to_ms: naturalStartMs + 60_000,
        total_requests: 10,
        total_tokens: 100_000,
        total_cost: 5,
        last_seen_ms: naturalStartMs + 30_000,
      });

      // Pre-reset usage range (from_ms before actualStartMs)
      const preReset = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseWindow,
        new Map([[reqKey, { ...alignedUsage, from_ms: naturalStartMs - 1_000 }]])
      );
      expect(preReset.hasTrustedCurrentActual).toBe(false);
      expect(preReset.forecast).toBeNull();
      expect(preReset.forecastState).toBe('insufficient_evidence');

      // No lifecycle evidence on Claude
      const noLifecycle = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          usedPercent: 2,
          remainingPercent: 98,
          cycleStartMs: naturalStartMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: naturalStartMs + 60_000,
          quotaProgressObservedAtMs: naturalStartMs + 60_000,
        },
        new Map([[reqKey, alignedUsage]])
      );
      expect(noLifecycle.hasTrustedCurrentActual).toBe(false);
      expect(noLifecycle.forecast).toBeNull();
      expect(noLifecycle.forecastState).toBe('insufficient_evidence');

      // Snapshot failure suppresses extrapolation even with confirmed lifecycle
      const snapshotFailed = resolveAccountQuotaWindowUsageAndForecast(
        row,
        { ...baseWindow, snapshotUnavailable: true },
        new Map([[reqKey, alignedUsage]])
      );
      expect(snapshotFailed.forecast).toBeNull();
      expect(snapshotFailed.forecastState).toBe('insufficient_evidence');

      // Incomplete sync status
      const laggingSync = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseWindow,
        new Map([[reqKey, { ...alignedUsage, sync_status: 'syncing' }]])
      );
      expect(laggingSync.hasTrustedCurrentActual).toBe(false);
      expect(laggingSync.forecast).toBeNull();
      expect(laggingSync.forecastState).toBe('insufficient_evidence');

      // Observation gap (quota observed before current cycle start)
      const observedBeforeStart = resolveAccountQuotaWindowUsageAndForecast(
        row,
        { ...baseWindow, quotaProgressObservedAtMs: naturalStartMs - 1 },
        new Map([[reqKey, alignedUsage]])
      );
      expect(observedBeforeStart.forecast).toBeNull();
      expect(observedBeforeStart.forecastState).toBe('insufficient_evidence');

      // Sub-1% progress does not extrapolate
      const tinyPercent = resolveAccountQuotaWindowUsageAndForecast(
        row,
        { ...baseWindow, usedPercent: 0.5, remainingPercent: 99.5 },
        new Map([[reqKey, alignedUsage]])
      );
      expect(tinyPercent.hasTrustedCurrentActual).toBe(true);
      expect(tinyPercent.forecast).toBeNull();
      expect(tinyPercent.forecastState).toBe('insufficient_evidence');

      // Incomplete model scope returns unavailable
      const incompleteScope = resolveAccountQuotaWindowUsageAndForecast(
        row,
        { ...baseWindow, modelScope: { kind: 'family', key: 'opus', complete: false } },
        new Map()
      );
      expect(incompleteScope.forecast).toBeNull();
      expect(incompleteScope.forecastState).toBe('unavailable');
    });

    it('evaluates 5h and 7d Claude windows independently', () => {
      const row = makeClaudeRow();
      const fiveHourStartMs = resetDetectedAtMs - 3600_000;
      const fiveHourEndMs = resetDetectedAtMs + 4 * 3600_000;
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'five-hour',
            from_ms: fiveHourStartMs,
            to_ms: resetDetectedAtMs + 60_000,
            total_requests: 5,
            total_tokens: 50_000,
            total_cost: 2,
            last_seen_ms: resetDetectedAtMs + 30_000,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: resetDetectedAtMs,
            to_ms: resetDetectedAtMs + 60_000,
            total_requests: 5,
            total_tokens: 50_000,
            total_cost: 2,
            last_seen_ms: resetDetectedAtMs + 30_000,
          }),
        ],
      ]);

      const fiveHour = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'five-hour',
          providerWindowId: 'five-hour',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 25,
          remainingPercent: 75,
          cycleStartMs: fiveHourStartMs,
          cycleEndMs: fiveHourEndMs,
          observedAtMs: resetDetectedAtMs + 60_000,
          quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
          currentCycle: {
            id: 11,
            activationId: 1,
            state: 'active',
            scheduledStartMs: fiveHourStartMs,
            scheduledEndMs: fiveHourEndMs,
            actualStartMs: fiveHourStartMs,
            actualEndMs: null,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 10,
            forecastEligible: true,
          },
          previousCycle: null,
        },
        usageByKey
      );
      const sevenDay = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 2,
          remainingPercent: 98,
          cycleStartMs: resetDetectedAtMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: resetDetectedAtMs + 60_000,
          quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: resetDetectedAtMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: resetDetectedAtMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
        },
        usageByKey
      );

      expect(fiveHour.forecastState).toBe('ready');
      expect(fiveHour.forecast).toMatchObject({ basis: 'quota', cost: 8, tokens: 200_000 });
      expect(sevenDay.forecastState).toBe('recalibrating');
      expect(sevenDay.forecast).toBeNull();

      // Unavailable takes precedence over recalibrating on stale/incomplete-scope windows
      const staleEarlyReset = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          availability: 'active',
          stale: true,
          usedPercent: 2,
          remainingPercent: 98,
          cycleStartMs: resetDetectedAtMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: resetDetectedAtMs + 60_000,
          quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: resetDetectedAtMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: resetDetectedAtMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
        },
        usageByKey
      );
      expect(staleEarlyReset.forecast).toBeNull();
      expect(staleEarlyReset.forecastState).toBe('unavailable');

      // Lagging previous usage never qualifies as a fallback basis
      const prevStartMs = naturalStartMs - 7 * 24 * 3600 * 1000;
      const laggingPrev = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: naturalStartMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: naturalStartMs + 60_000,
          quotaProgressObservedAtMs: naturalStartMs + 60_000,
          currentCycle: {
            id: 3,
            activationId: 1,
            state: 'active',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 2,
            forecastEligible: true,
          },
          previousCycle: {
            id: 2,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevStartMs,
            scheduledEndMs: naturalStartMs,
            actualStartMs: prevStartMs,
            actualEndMs: naturalStartMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'seven-day',
              from_ms: prevStartMs,
              to_ms: naturalStartMs,
              total_requests: 100,
              total_tokens: 1_000_000,
              total_cost: 50,
              sync_status: 'syncing',
            }),
          ],
        ])
      );
      expect(laggingPrev.forecast).toBeNull();
      expect(laggingPrev.forecastState).toBe('insufficient_evidence');
    });

    it('does not fall back to a truncated Claude previous cycle later closed as scheduled', () => {
      const row = makeClaudeRow();
      const prevScheduledStartMs = naturalStartMs - 7 * 24 * 3600 * 1000;
      const prevEarlyResetAtMs = naturalStartMs - 2 * 24 * 3600 * 1000;
      const result = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 0.5,
          remainingPercent: 99.5,
          cycleStartMs: naturalStartMs,
          cycleEndMs: naturalEndMs,
          observedAtMs: naturalStartMs + 60_000,
          quotaProgressObservedAtMs: naturalStartMs + 60_000,
          currentCycle: {
            id: 3,
            activationId: 1,
            state: 'active',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: naturalEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: null,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 2,
            forecastEligible: true,
          },
          previousCycle: {
            id: 2,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevScheduledStartMs,
            scheduledEndMs: naturalStartMs,
            actualStartMs: prevEarlyResetAtMs,
            actualEndMs: naturalStartMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: 1,
            forecastEligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'seven-day',
              from_ms: naturalStartMs,
              to_ms: naturalStartMs + 60_000,
              total_requests: 1,
              total_tokens: 10_000,
              total_cost: 0.5,
              last_seen_ms: naturalStartMs + 30_000,
            }),
          ],
          [
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'seven-day',
              from_ms: prevEarlyResetAtMs,
              to_ms: naturalStartMs,
              total_requests: 90,
              total_tokens: 900_000,
              total_cost: 42,
              last_seen_ms: naturalStartMs - 1_000,
            }),
          ],
        ])
      );
      expect(result.forecast).toBeNull();
      expect(result.forecastCost).toBeNull();
      expect(result.forecastState).toBe('insufficient_evidence');
    });

    it('keeps Codex response_header delayed-rollover scheduled previous cycle eligible for fallback', () => {
      const row = makeAccountRow({
        key: 'codex.json\u0000codex-1',
        selectionKey: 'codex.json\u0000codex-1',
        fileName: 'codex.json',
        provider: 'codex',
        authIndex: 'codex-1',
        raw: { name: 'codex.json', type: 'codex', provider: 'codex' },
      });
      const prevScheduledStartMs = naturalStartMs - 5 * 3600 * 1000;
      const prevDelayedActualStartMs = prevScheduledStartMs + 2 * 3600 * 1000;
      const currentEndMs = naturalStartMs + 5 * 3600 * 1000;
      const result = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'five-hour',
          providerWindowId: 'five-hour',
          windowMode: 'fixed',
          availability: 'active',
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: naturalStartMs,
          cycleEndMs: currentEndMs,
          observedAtMs: naturalStartMs + 60_000,
          quotaProgressObservedAtMs: naturalStartMs + 60_000,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: naturalStartMs,
            scheduledEndMs: currentEndMs,
            actualStartMs: naturalStartMs,
            actualEndMs: null,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevScheduledStartMs,
            scheduledEndMs: naturalStartMs,
            actualStartMs: prevDelayedActualStartMs,
            actualEndMs: naturalStartMs,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'five-hour',
              from_ms: naturalStartMs,
              to_ms: naturalStartMs + 60_000,
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'previous'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'five-hour',
              from_ms: prevDelayedActualStartMs,
              to_ms: naturalStartMs,
              total_requests: 80,
              total_tokens: 800_000,
              total_cost: 40,
              last_seen_ms: naturalStartMs - 1_000,
            }),
          ],
        ])
      );
      expect(result.forecast).toMatchObject({ basis: 'previous', cost: 40, tokens: 800_000 });
      expect(result.forecastState).toBe('ready');
    });
  });

  describe('Antigravity lifecycle generation and forecast degradation', () => {
    const makeAntigravityRow = () =>
      makeAccountRow({
        selectionKey: 'antigravity:ag.json',
        provider: 'antigravity',
        raw: { name: 'ag.json', type: 'antigravity', provider: 'antigravity' },
      });
    const naturalStartMs = Date.parse('2026-12-21T00:00:00Z');
    const naturalEndMs = naturalStartMs + 7 * 24 * 3600 * 1000;
    const resetDetectedAtMs = naturalStartMs + 4 * 24 * 3600 * 1000;

    it('requires confirmed currentCycle lifecycle evidence for Antigravity forecasts', () => {
      const row = makeAntigravityRow();
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'gemini-models:gemini-models-weekly',
        providerWindowId: 'gemini-models:gemini-models-weekly',
        windowMode: 'fixed',
        usedPercent: 1.6,
        remainingPercent: 98.4,
        cycleStartMs: naturalStartMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: resetDetectedAtMs,
        quotaProgressObservedAtMs: resetDetectedAtMs,
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, window.key, 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: window.key,
            from_ms: naturalStartMs,
            to_ms: resetDetectedAtMs,
            total_requests: 500,
            total_tokens: 2_800_000_000,
            total_cost: 983.28,
            last_seen_ms: resetDetectedAtMs - 1_000,
          }),
        ],
      ]);

      const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(result.forecast).toBeNull();
      expect(result.forecastCost).toBeNull();
      expect(result.forecastState).toBe('insufficient_evidence');
      expect(result.hasTrustedCurrentActual).toBe(false);
    });

    it('stays recalibrating on Antigravity early_reset even when actualStartMs equals derived scheduledStartMs', () => {
      const row = makeAntigravityRow();
      const driftedStartMs = naturalStartMs + 2 * 60 * 1000;
      const driftedEndMs = naturalEndMs + 2 * 60 * 1000;
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'gemini-models:gemini-models-weekly',
        providerWindowId: 'gemini-models:gemini-models-weekly',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 1.6,
        remainingPercent: 98.4,
        cycleStartMs: driftedStartMs,
        cycleEndMs: driftedEndMs,
        observedAtMs: resetDetectedAtMs + 60_000,
        quotaProgressObservedAtMs: resetDetectedAtMs + 60_000,
        currentCycle: {
          id: 2,
          activationId: 1,
          state: 'active',
          scheduledStartMs: driftedStartMs,
          scheduledEndMs: driftedEndMs,
          actualStartMs: driftedStartMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 1,
          forecastEligible: true,
        },
        previousCycle: {
          id: 1,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: naturalStartMs,
          actualEndMs: resetDetectedAtMs,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: 'early_reset',
          parentCycleId: null,
          forecastEligible: false,
        },
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, window.key, 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: window.key,
            from_ms: driftedStartMs,
            to_ms: resetDetectedAtMs + 60_000,
            total_requests: 500,
            total_tokens: 2_800_000_000,
            total_cost: 983.28,
            last_seen_ms: resetDetectedAtMs,
          }),
        ],
      ]);

      const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(result.forecast).toBeNull();
      expect(result.forecastCost).toBeNull();
      expect(result.forecastState).toBe('recalibrating');
    });

    it('suppresses Antigravity forecast when backend marks active cycle forecastEligible false for counter discontinuity', () => {
      const row = makeAntigravityRow();
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'gemini-models:gemini-models-weekly',
        providerWindowId: 'gemini-models:gemini-models-weekly',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 2,
        remainingPercent: 98,
        cycleStartMs: naturalStartMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: resetDetectedAtMs,
        quotaProgressObservedAtMs: resetDetectedAtMs,
        currentCycle: {
          id: 1,
          activationId: 1,
          state: 'active',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: naturalStartMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: null,
          forecastEligible: false,
        },
        previousCycle: null,
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, window.key, 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: window.key,
            from_ms: naturalStartMs,
            to_ms: resetDetectedAtMs,
            total_requests: 500,
            total_tokens: 2_800_000_000,
            total_cost: 983.28,
            last_seen_ms: resetDetectedAtMs - 1_000,
          }),
        ],
      ]);

      const result = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(result.forecast).toBeNull();
      expect(result.forecastCost).toBeNull();
      expect(result.forecastState).toBe('insufficient_evidence');
    });

    it('rejects truncated Antigravity scheduled previous cycles while tolerating <=60s rollover jitter', () => {
      const row = makeAntigravityRow();
      const prevScheduledStartMs = naturalStartMs - 7 * 24 * 3600 * 1000;
      const buildWindow = (prevActualStartMs: number): AccountQuotaWindowUsagePresentationInput => ({
        key: 'gemini-models:gemini-models-weekly',
        providerWindowId: 'gemini-models:gemini-models-weekly',
        windowMode: 'fixed',
        availability: 'active',
        usedPercent: 0,
        remainingPercent: 100,
        cycleStartMs: naturalStartMs,
        cycleEndMs: naturalEndMs,
        observedAtMs: naturalStartMs + 60_000,
        quotaProgressObservedAtMs: naturalStartMs + 60_000,
        currentCycle: {
          id: 3,
          activationId: 1,
          state: 'active',
          scheduledStartMs: naturalStartMs,
          scheduledEndMs: naturalEndMs,
          actualStartMs: naturalStartMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 2,
          forecastEligible: true,
        },
        previousCycle: {
          id: 2,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: prevScheduledStartMs,
          scheduledEndMs: naturalStartMs,
          actualStartMs: prevActualStartMs,
          actualEndMs: naturalStartMs,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: 'scheduled',
          parentCycleId: 1,
          forecastEligible: true,
        },
      });
      const buildUsage = (prevFromMs: number) =>
        new Map<string, MonitoringAccountWindowUsageItem>([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'gemini-models:gemini-models-weekly', 'current'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini-models:gemini-models-weekly',
              from_ms: naturalStartMs,
              to_ms: naturalStartMs + 60_000,
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(row.selectionKey, 'gemini-models:gemini-models-weekly', 'previous'),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini-models:gemini-models-weekly',
              from_ms: prevFromMs,
              to_ms: naturalStartMs,
              total_requests: 120,
              total_tokens: 1_200_000,
              total_cost: 120,
              last_seen_ms: naturalStartMs - 1_000,
            }),
          ],
        ]);

      // Truncated post-reset cycle (started 4 days late) must be rejected.
      const truncatedStartMs = prevScheduledStartMs + 4 * 24 * 3600 * 1000;
      const truncatedResult = resolveAccountQuotaWindowUsageAndForecast(
        row,
        buildWindow(truncatedStartMs),
        buildUsage(truncatedStartMs)
      );
      expect(truncatedResult.forecast).toBeNull();
      expect(truncatedResult.forecastState).toBe('insufficient_evidence');

      // Near-scheduled-rollover <= 60s jitter remains eligible.
      const jitteredStartMs = prevScheduledStartMs + 30_000;
      const jitteredResult = resolveAccountQuotaWindowUsageAndForecast(
        row,
        buildWindow(jitteredStartMs),
        buildUsage(jitteredStartMs)
      );
      expect(jitteredResult.forecast).toMatchObject({ basis: 'previous', cost: 120, tokens: 1_200_000 });
      expect(jitteredResult.forecastState).toBe('ready');
    });
  });

  describe('QF accounting_cycle and forecast_segment regression suite', () => {
    const startMs = Date.parse('2026-12-20T00:00:00Z');
    const endMs = startMs + 5 * 3600 * 1000;
    const prevStartMs = startMs - 5 * 3600 * 1000;
    const refill1AtMs = startMs + 1 * 3600 * 1000;
    const refill2AtMs = startMs + 2 * 3600 * 1000;
    const obsMs = startMs + 3 * 3600 * 1000;
    const nowMs = startMs + 4 * 3600 * 1000;

    it('permits PHX Codex fixed-cycle start 1155ms before scheduled while rejecting >60s jitter and provisional idle zeros', () => {
      const row = makeAccountRow({ provider: 'codex' });
      const phxActualStartMs = startMs - 1155;
      const phxUsage = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'five-hour',
            from_ms: phxActualStartMs,
            to_ms: nowMs,
            total_requests: 10,
            total_tokens: 100_000,
            total_cost: 2,
            last_seen_ms: obsMs - 500,
          }),
        ],
      ]);

      // Legacy path after early_reset with <=60s PHX jitter (-1155ms).
      const phxLegacy = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'five-hour',
          providerWindowId: 'five-hour',
          windowMode: 'fixed',
          observationSource: 'response_header',
          availability: 'active',
          usedPercent: 20,
          remainingPercent: 80,
          cycleStartMs: phxActualStartMs,
          cycleEndMs: endMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: endMs,
            actualStartMs: phxActualStartMs,
            actualEndMs: null,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevStartMs,
            scheduledEndMs: startMs,
            actualStartMs: prevStartMs,
            actualEndMs: startMs - 60_000,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
        },
        phxUsage
      );
      expect(phxLegacy.forecastState).toBe('ready');
      expect(phxLegacy.forecast).toEqual({
        requests: 50,
        tokens: 500_000,
        cost: 10,
        basis: 'quota',
      });
      expect(phxLegacy.forecastRemaining).toEqual({
        requests: 40,
        tokens: 400_000,
        cost: 8,
      });
      expect(phxLegacy.forecastObservedAtMs).toBe(obsMs);

      // >60s jitter (60_001ms) stays recalibrating.
      const excessiveJitterStartMs = startMs - 60_001;
      const excessiveJitter = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'five-hour',
          providerWindowId: 'five-hour',
          windowMode: 'fixed',
          observationSource: 'response_header',
          availability: 'active',
          usedPercent: 20,
          remainingPercent: 80,
          cycleStartMs: excessiveJitterStartMs,
          cycleEndMs: endMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: endMs,
            actualStartMs: excessiveJitterStartMs,
            actualEndMs: null,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 1,
            forecastEligible: true,
          },
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevStartMs,
            scheduledEndMs: startMs,
            actualStartMs: prevStartMs,
            actualEndMs: startMs - 60_000,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'derived',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
            makeUsageItem({
              from_ms: excessiveJitterStartMs,
              to_ms: nowMs,
              last_seen_ms: obsMs - 500,
            }),
          ],
        ])
      );
      expect(excessiveJitter.forecast).toBeNull();
      expect(excessiveJitter.forecastState).toBe('recalibrating');

      // Provisional sliding idle zero is never granted.
      const provisionalIdleZero = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'five-hour',
          providerWindowId: 'five-hour',
          windowMode: 'fixed',
          observationSource: 'response_header',
          availability: 'active',
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: startMs,
          cycleEndMs: endMs,
          observedAtMs: startMs,
          quotaProgressObservedAtMs: startMs,
          currentCycle: {
            id: 2,
            activationId: 1,
            state: 'provisional',
            scheduledStartMs: startMs,
            scheduledEndMs: endMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: 5 * 3600,
            boundaryAccuracy: 'unknown',
            endReason: '',
            parentCycleId: null,
            forecastEligible: false,
          },
          accountingCycle: {
            startMs,
            endMs,
            refillCount: 0,
            complete: false,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: startMs,
            usedPercent: 0,
            transitionKind: 'provisional',
            eligible: false,
          },
        },
        phxUsage
      );
      expect(provisionalIdleZero.forecast).toBeNull();
      expect(provisionalIdleZero.forecastState).toBe('insufficient_evidence');
    });

    it('projects Claude and Antigravity multi-refill segments only after >=1pp delta and never falls back to refilled or truncated priors', () => {
      const row = makeAccountRow({
        selectionKey: 'claude.json\u0000c1',
        provider: 'claude',
      });
      const weekEndMs = startMs + 7 * 24 * 3600 * 1000;
      const baseRefillWindow = (
        usedPercent: number,
        eligible = true
      ): AccountQuotaWindowUsagePresentationInput => ({
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        availability: 'active',
        limitWindowSeconds: 7 * 24 * 3600,
        usedPercent,
        remainingPercent: 100 - usedPercent,
        cycleStartMs: refill2AtMs,
        cycleEndMs: weekEndMs,
        observedAtMs: obsMs,
        quotaProgressObservedAtMs: obsMs,
        currentCycle: {
          id: 4,
          activationId: 1,
          state: 'active',
          scheduledStartMs: startMs,
          scheduledEndMs: weekEndMs,
          actualStartMs: refill2AtMs,
          actualEndMs: null,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 3,
          forecastEligible: true,
        },
        previousCycle: {
          id: 3,
          activationId: 1,
          state: 'closed',
          scheduledStartMs: startMs,
          scheduledEndMs: weekEndMs,
          actualStartMs: refill1AtMs,
          actualEndMs: refill2AtMs,
          durationSeconds: 7 * 24 * 3600,
          boundaryAccuracy: 'exact',
          endReason: 'early_reset',
          parentCycleId: 2,
          forecastEligible: false,
        },
        accountingCycle: {
          startMs,
          endMs: weekEndMs,
          refillCount: 2,
          complete: true,
          lastRefillAtMs: refill2AtMs,
          previousStartMs: startMs - 7 * 24 * 3600 * 1000,
          previousEndMs: startMs,
        },
        forecastSegment: {
          startMs: refill2AtMs,
          baselineObservedAtMs: refill2AtMs,
          baselineUsedPercent: 4,
          observedAtMs: obsMs,
          usedPercent,
          transitionKind: 'quota_refill',
          eligible,
        },
      });
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: nowMs,
            total_requests: 200,
            total_tokens: 2_000_000,
            total_cost: 20,
            last_seen_ms: obsMs,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current', undefined, 'observed'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: obsMs + 1,
            total_requests: 200,
            total_tokens: 2_000_000,
            total_cost: 20,
            last_seen_ms: obsMs,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current', undefined, 'segment'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: refill2AtMs + 1,
            to_ms: obsMs + 1,
            total_requests: 20,
            total_tokens: 200_000,
            total_cost: 2,
            last_seen_ms: obsMs,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs - 7 * 24 * 3600 * 1000,
            to_ms: startMs,
            total_requests: 500,
            total_tokens: 5_000_000,
            total_cost: 50,
            last_seen_ms: startMs - 1_000,
          }),
        ],
      ]);

      // Sub-1pp delta stays recalibrating and never falls back to previous.
      const sub1 = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseRefillWindow(4.5, false),
        usageByKey
      );
      expect(sub1.forecast).toBeNull();
      expect(sub1.forecastRemaining).toBeNull();
      expect(sub1.forecastObservedAtMs).toBeNull();
      expect(sub1.forecastState).toBe('recalibrating');

      // Delta 10pp (14 - 4) with aligned usage (last_seen_ms <= obsMs):
      // total = 200 + 20 * (86 / 10) = 372 reqs, 37.2 cost; remaining = 372 - 200 = 172.
      const ready = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseRefillWindow(14, true),
        usageByKey
      );
      expect(ready.forecastState).toBe('ready');
      expect(ready.forecastObservedAtMs).toBe(obsMs);
      expect(ready.forecast).toEqual({
        requests: 372,
        tokens: 3_720_000,
        cost: 37.2,
        basis: 'segment_delta',
      });
      expect(ready.forecastRemaining).toEqual({
        requests: 172,
        tokens: 1_720_000,
        cost: 17.2,
      });

      // New usage after obsMs hides the stale forecast without falling back to recalibrating.
      const aheadRefillMap = new Map(usageByKey);
      aheadRefillMap.set(
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
        makeUsageItem({
          row_key: row.selectionKey,
          window_key: 'seven-day',
          from_ms: startMs,
          to_ms: nowMs,
          total_requests: 250,
          total_tokens: 2_500_000,
          total_cost: 25,
          last_seen_ms: nowMs - 1_000,
        })
      );
      const staleAfterRefill = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseRefillWindow(14, true),
        aheadRefillMap
      );
      expect(staleAfterRefill.forecast).toBeNull();
      expect(staleAfterRefill.forecastRemaining).toBeNull();
      expect(staleAfterRefill.forecastObservedAtMs).toBeNull();
      expect(staleAfterRefill.forecastState).toBe('insufficient_evidence');
      expect(staleAfterRefill.currentCost).toBe(25);
      expect(staleAfterRefill.currentTokens).toBe(2_500_000);
      // Missing segment usage fails closed instead of falling back to current or previous.
      const withoutSegment = new Map(usageByKey);
      withoutSegment.delete(
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current', undefined, 'segment')
      );
      const missingSegment = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseRefillWindow(14, true),
        withoutSegment
      );
      expect(missingSegment.forecast).toBeNull();
      expect(missingSegment.forecastState).toBe('recalibrating');

      // Suppresses forecast without fallback when latest current usage exceeds projected total.
      const exceededMap = new Map(usageByKey);
      exceededMap.set(
        accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
        makeUsageItem({
          row_key: row.selectionKey,
          window_key: 'seven-day',
          from_ms: startMs,
          to_ms: nowMs,
          total_requests: 400,
          total_tokens: 4_000_000,
          total_cost: 40,
          last_seen_ms: nowMs - 1_000,
        })
      );
      const exceeded = resolveAccountQuotaWindowUsageAndForecast(
        row,
        baseRefillWindow(14, true),
        exceededMap
      );
      expect(exceeded.forecast).toBeNull();
      expect(exceeded.forecastRemaining).toBeNull();
      expect(exceeded.forecastObservedAtMs).toBeNull();
    });

    it('handles observed.toMs > current.toMs safely and aligns ordinary path when snapshot lags nowMs', () => {
      const row = makeAccountRow({ provider: 'codex' });
      const window: AccountQuotaWindowUsagePresentationInput = {
        key: 'five-hour',
        providerWindowId: 'five-hour',
        windowMode: 'fixed',
        observationSource: 'response_header',
        cycleStartMs: startMs,
        cycleEndMs: endMs,
        usedPercent: 50,
        quotaProgressObservedAtMs: obsMs,
      };
      const usageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
          makeUsageItem({
            from_ms: startMs,
            to_ms: obsMs,
            total_requests: 9,
            total_tokens: 90_000,
            total_cost: 0.9,
            last_seen_ms: obsMs - 10,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current', undefined, 'observed'),
          makeUsageItem({
            from_ms: startMs,
            to_ms: obsMs + 1,
            total_requests: 10,
            total_tokens: 100_000,
            total_cost: 1.0,
            last_seen_ms: obsMs,
          }),
        ],
      ]);

      // Matching request at obsMs is included in actualAtObs and subtracted from remaining.
      const sameMs = resolveAccountQuotaWindowUsageAndForecast(row, window, usageByKey);
      expect(sameMs.forecastState).toBe('ready');
      expect(sameMs.forecast).toEqual({
        requests: 20,
        tokens: 200_000,
        cost: 2,
        basis: 'quota',
      });
      expect(sameMs.forecastRemaining).toEqual({
        requests: 10,
        tokens: 100_000,
        cost: 1,
      });
      expect(sameMs.forecastObservedAtMs).toBe(obsMs);

      // Ordinary path hides stale forecast as soon as currentUsage.lastSeenMs > obsMs.
      const aheadMap = new Map(usageByKey);
      aheadMap.set(
        accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
        makeUsageItem({
          from_ms: startMs,
          to_ms: nowMs,
          total_requests: 13,
          total_tokens: 130_000,
          total_cost: 1.3,
          last_seen_ms: nowMs - 1_000,
        })
      );
      const ahead = resolveAccountQuotaWindowUsageAndForecast(row, window, aheadMap);
      expect(ahead.forecastState).toBe('insufficient_evidence');
      expect(ahead.forecast).toBeNull();
      expect(ahead.forecastRemaining).toBeNull();
      expect(ahead.forecastObservedAtMs).toBeNull();
      expect(ahead.hasTrustedCurrentActual).toBe(true);
      expect(ahead.currentCost).toBe(1.3);
      expect(ahead.currentTokens).toBe(130_000);
      // Ordinary zero-request sub-1% fallback with aligned observed uses previous cleanly.
      const zeroReqWindow = { ...window, usedPercent: 0.5 };
      const zeroReqMap = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current'),
          makeUsageItem({
            from_ms: startMs,
            to_ms: nowMs,
            total_requests: 0,
            total_tokens: 0,
            total_cost: 0,
            last_seen_ms: null,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'current', undefined, 'observed'),
          makeUsageItem({
            from_ms: startMs,
            to_ms: obsMs + 1,
            total_requests: 0,
            total_tokens: 0,
            total_cost: 0,
            last_seen_ms: null,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'five-hour', 'previous'),
          makeUsageItem({
            from_ms: prevStartMs,
            to_ms: startMs,
            total_requests: 40,
            total_tokens: 400_000,
            total_cost: 4,
            last_seen_ms: startMs - 1_000,
          }),
        ],
      ]);
      const zeroReqFallback = resolveAccountQuotaWindowUsageAndForecast(
        row,
        zeroReqWindow,
        zeroReqMap
      );
      expect(zeroReqFallback.forecast).toEqual({
        requests: 40,
        tokens: 400_000,
        cost: 4,
        basis: 'previous',
      });
      expect(zeroReqFallback.forecastRemaining).toEqual({
        requests: 40,
        tokens: 400_000,
        cost: 4,
      });
      expect(zeroReqFallback.forecastObservedAtMs).toBeNull();
    });

    it('recovers after counter_discontinuity, handles inclusive counter_correction P0, preserves safe full prior, and fails closed on conflicts/coverage_incomplete', () => {
      const row = makeAccountRow({
        selectionKey: 'antigravity:ag-1',
        provider: 'antigravity',
      });
      const modelScope = { kind: 'family' as const, key: 'gemini', complete: true };
      const weekEndMs = startMs + 7 * 24 * 3600 * 1000;
      const weekPrevStartMs = startMs - 7 * 24 * 3600 * 1000;
      const currentCycle = {
        id: 5,
        activationId: 2,
        state: 'active' as const,
        scheduledStartMs: startMs,
        scheduledEndMs: weekEndMs,
        actualStartMs: startMs,
        actualEndMs: null,
        durationSeconds: 7 * 24 * 3600,
        boundaryAccuracy: 'exact' as const,
        endReason: '',
        parentCycleId: 4,
        forecastEligible: true,
      };
      const buildMap = (
        coverageIncomplete = false,
        prevDurationFrom = weekPrevStartMs,
        currentLastSeenMs = obsMs
      ) =>
        new Map<string, MonitoringAccountWindowUsageItem>([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'gemini:weekly', 'current', modelScope),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini:weekly',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: currentLastSeenMs > obsMs ? 60 : 50,
              total_tokens: currentLastSeenMs > obsMs ? 600_000 : 500_000,
              total_cost: currentLastSeenMs > obsMs ? 6 : 5,
              last_seen_ms: currentLastSeenMs,
              ...(coverageIncomplete ? { coverage_incomplete: true } : {}),
            }),
          ],
          [
            accountWindowUsageRequestKey(
              row.selectionKey,
              'gemini:weekly',
              'current',
              modelScope,
              'observed'
            ),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini:weekly',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 50,
              total_tokens: 500_000,
              total_cost: 5,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(
              row.selectionKey,
              'gemini:weekly',
              'current',
              modelScope,
              'segment'
            ),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini:weekly',
              from_ms: refill1AtMs + 1,
              to_ms: obsMs + 1,
              total_requests: 15,
              total_tokens: 150_000,
              total_cost: 1.5,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(row.selectionKey, 'gemini:weekly', 'previous', modelScope),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini:weekly',
              from_ms: prevDurationFrom,
              to_ms: startMs,
              total_requests: 300,
              total_tokens: 3_000_000,
              total_cost: 30,
              last_seen_ms: startMs - 1_000,
            }),
          ],
        ]);

      // Recovery on stable confirmed counter_discontinuity baseline.
      const recovered = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          modelScope,
          usedPercent: 20,
          remainingPercent: 80,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          previousCycle: {
            id: 4,
            activationId: 2,
            state: 'closed',
            scheduledStartMs: weekPrevStartMs,
            scheduledEndMs: startMs,
            actualStartMs: weekPrevStartMs,
            actualEndMs: startMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
          accountingCycle: { startMs, endMs: weekEndMs, refillCount: 0, complete: true },
          forecastSegment: {
            startMs: refill1AtMs,
            baselineObservedAtMs: refill1AtMs,
            baselineUsedPercent: 10,
            observedAtMs: obsMs,
            usedPercent: 20,
            transitionKind: 'counter_discontinuity',
            eligible: true,
          },
        },
        buildMap()
      );
      expect(recovered.forecastState).toBe('ready');
      expect(recovered.forecast).toEqual({
        requests: 170,
        tokens: 1_700_000,
        cost: 17,
        basis: 'segment_delta',
      });
      expect(recovered.forecastRemaining).toEqual({
        requests: 120,
        tokens: 1_200_000,
        cost: 12,
      });

      // Any newer Antigravity usage (last_seen_ms > obsMs) hides the stale forecast cleanly
      // instead of keeping a frozen value or flipping back into recalibrating.
      const staleGemini = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          modelScope,
          usedPercent: 20,
          remainingPercent: 80,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          accountingCycle: { startMs, endMs: weekEndMs, refillCount: 0, complete: true },
          forecastSegment: {
            startMs: refill1AtMs,
            baselineObservedAtMs: refill1AtMs,
            baselineUsedPercent: 10,
            observedAtMs: obsMs,
            usedPercent: 20,
            transitionKind: 'counter_discontinuity',
            eligible: true,
          },
        },
        buildMap(false, weekPrevStartMs, nowMs - 1_000)
      );
      expect(staleGemini.forecast).toBeNull();
      expect(staleGemini.forecastCost).toBeNull();
      expect(staleGemini.forecastTokens).toBeNull();
      expect(staleGemini.forecastState).toBe('insufficient_evidence');
      expect(staleGemini.currentCost).toBe(6);
      expect(staleGemini.currentTokens).toBe(600_000);
      // counter_correction with synthetic P0 at accounting start uses inclusive quota basis.
      const correctedP0 = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          modelScope,
          usedPercent: 25,
          remainingPercent: 75,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          accountingCycle: { startMs, endMs: weekEndMs, refillCount: 0, complete: true },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 25,
            transitionKind: 'counter_correction',
            eligible: true,
          },
        },
        buildMap()
      );
      expect(correctedP0.forecastState).toBe('ready');
      expect(correctedP0.forecast).toEqual({
        requests: 200,
        tokens: 2_000_000,
        cost: 20,
        basis: 'quota',
      });

      // coverage_incomplete suppresses forecast and blocks previous fallback.
      const incomplete = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          modelScope,
          usedPercent: 0,
          remainingPercent: 100,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: weekPrevStartMs,
            previousEndMs: startMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        buildMap(true)
      );
      expect(incomplete.forecast).toBeNull();
      expect(incomplete.forecastRemaining).toBeNull();
      expect(incomplete.forecastObservedAtMs).toBeNull();
      expect(incomplete.forecastState).toBe('insufficient_evidence');

      // Safe full prior preserved on brand-new scheduled period; truncated prior rejected.
      const safePrior = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          limitWindowSeconds: 7 * 24 * 3600,
          modelScope,
          usedPercent: 0,
          remainingPercent: 100,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: weekPrevStartMs,
            previousEndMs: startMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(row.selectionKey, 'gemini:weekly', 'previous', modelScope),
            makeUsageItem({
              row_key: row.selectionKey,
              window_key: 'gemini:weekly',
              from_ms: weekPrevStartMs,
              to_ms: startMs,
              total_requests: 300,
              total_tokens: 3_000_000,
              total_cost: 30,
              last_seen_ms: startMs - 1_000,
            }),
          ],
        ])
      );
      expect(safePrior.forecastState).toBe('ready');
      expect(safePrior.forecast).toEqual({
        requests: 300,
        tokens: 3_000_000,
        cost: 30,
        basis: 'previous',
      });
      expect(safePrior.forecastObservedAtMs).toBeNull();

      const truncatedPrevStartMs = startMs - 3 * 24 * 3600 * 1000;
      const truncatedPrior = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          key: 'gemini:weekly',
          providerWindowId: 'gemini:weekly',
          windowMode: 'fixed',
          availability: 'active',
          limitWindowSeconds: 7 * 24 * 3600,
          modelScope,
          usedPercent: 0,
          remainingPercent: 100,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle,
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: truncatedPrevStartMs,
            previousEndMs: startMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        buildMap(false, truncatedPrevStartMs)
      );
      expect(truncatedPrior.forecast).toBeNull();
      expect(truncatedPrior.forecastState).toBe('insufficient_evidence');
    });

    it('keeps forecast/currentUsage unchanged when previousPeriod is present, different, or malformed', () => {
      const row = makeAccountRow({
        selectionKey: 'claude.json\u0000c2',
        provider: 'claude',
      });
      const weekEndMs = startMs + 7 * 24 * 3600 * 1000;
      const nativePrevStartMs = startMs - 7 * 24 * 3600 * 1000;
      const periodStartMs = startMs - 6 * 24 * 3600 * 1000;
      const periodEndMs = startMs - 12 * 3600 * 1000;
      const currentCycle = {
        id: 2,
        activationId: 1,
        state: 'active' as const,
        scheduledStartMs: startMs,
        scheduledEndMs: weekEndMs,
        actualStartMs: startMs,
        actualEndMs: null,
        durationSeconds: 7 * 24 * 3600,
        boundaryAccuracy: 'exact' as const,
        endReason: '',
        parentCycleId: null,
        forecastEligible: true,
      };
      const baseWindow: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        availability: 'active',
        limitWindowSeconds: 7 * 24 * 3600,
        usedPercent: 0,
        remainingPercent: 100,
        observedAtMs: obsMs,
        quotaProgressObservedAtMs: obsMs,
        currentCycle,
        accountingCycle: {
          startMs,
          endMs: weekEndMs,
          refillCount: 0,
          complete: true,
          previousStartMs: nativePrevStartMs,
          previousEndMs: startMs,
        },
      };
      const nativeUsageByKey = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: nowMs,
            total_requests: 0,
            total_tokens: 0,
            total_cost: 0,
            last_seen_ms: null,
          }),
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: nativePrevStartMs,
            to_ms: startMs,
            total_requests: 120,
            total_tokens: 1_200_000,
            total_cost: 12,
            last_seen_ms: startMs - 1_000,
          }),
        ],
      ]);

      // Old forecast baseline (legacy path without forecastSegment/observedUsage) with native previous.
      const baseline = resolveAccountQuotaWindowUsageAndForecast(row, baseWindow, nativeUsageByKey);
      const withDifferentPeriod = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          ...baseWindow,
          accountingCycle: {
            ...baseWindow.accountingCycle!,
            previousPeriod: {
              startMs: periodStartMs,
              endMs: periodEndMs,
              scheduledStartMs: periodStartMs,
              scheduledEndMs: startMs,
              endReason: 'early_reset',
              boundaryAccuracy: 'exact',
              refillCount: 2,
            },
          },
        },
        nativeUsageByKey
      );
      expect(withDifferentPeriod).toEqual(baseline);
      expect(withDifferentPeriod.forecast).toEqual({
        requests: 120,
        tokens: 1_200_000,
        cost: 12,
        basis: 'previous',
      });

      // Display-only previousPeriod (even full scheduled, refillCount 0) is never consumed by nominal legacy forecast.
      const codexRow = makeAccountRow({ provider: 'codex' });
      const displayOnlyWindow: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        observationSource: 'response_header',
        limitWindowSeconds: 7 * 24 * 3600,
        usedPercent: 0.5,
        remainingPercent: 99.5,
        cycleStartMs: startMs,
        cycleEndMs: weekEndMs,
        observedAtMs: obsMs,
        quotaProgressObservedAtMs: obsMs,
        currentCycle,
        accountingCycle: {
          startMs,
          endMs: weekEndMs,
          refillCount: 0,
          complete: true,
          previousPeriod: {
            startMs: nativePrevStartMs,
            endMs: startMs,
            scheduledStartMs: nativePrevStartMs,
            scheduledEndMs: startMs,
            endReason: 'scheduled',
            boundaryAccuracy: 'exact',
            refillCount: 0,
          },
        },
      };
      const displayOnlyUsage = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(codexRow.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: codexRow.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: nowMs,
            total_requests: 0,
            total_tokens: 0,
            total_cost: 0,
            last_seen_ms: null,
          }),
        ],
        [
          accountWindowUsageRequestKey(codexRow.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: codexRow.selectionKey,
            window_key: 'seven-day',
            from_ms: nativePrevStartMs,
            to_ms: startMs,
            total_requests: 300,
            total_tokens: 3_000_000,
            total_cost: 30,
            last_seen_ms: startMs - 1_000,
          }),
        ],
      ]);
      const displayOnlyResult = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        displayOnlyWindow,
        displayOnlyUsage
      );
      expect(displayOnlyResult.previousUsage).toMatchObject({
        fromMs: nativePrevStartMs,
        toMs: startMs,
        totalRequests: 300,
      });
      expect(displayOnlyResult.forecast).toBeNull();
      expect(displayOnlyResult.forecastRemaining).toBeNull();
      expect(displayOnlyResult.forecastState).toBe('insufficient_evidence');

      // Malformed previousPeriod (null) does not affect currentUsage/forecast and rejects ordinary refill fragment previous.
      const refillUsage = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(codexRow.selectionKey, 'seven-day', 'current'),
          makeUsageItem({
            row_key: codexRow.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: nowMs,
            total_requests: 20,
            total_tokens: 200_000,
            total_cost: 2,
            last_seen_ms: obsMs - 1_000,
          }),
        ],
        [
          accountWindowUsageRequestKey(codexRow.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: codexRow.selectionKey,
            window_key: 'seven-day',
            from_ms: startMs,
            to_ms: startMs + 3_600_000,
            total_requests: 5,
            total_tokens: 50_000,
            total_cost: 0.5,
            last_seen_ms: startMs + 1_000,
          }),
        ],
      ]);
      const withoutPreviousPeriod = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          ...displayOnlyWindow,
          usedPercent: 20,
          remainingPercent: 80,
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: startMs + 3_600_000,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
          accountingCycle: { startMs, endMs: weekEndMs, refillCount: 0, complete: true },
        },
        refillUsage
      );
      const withMalformedPreviousPeriod = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          ...displayOnlyWindow,
          usedPercent: 20,
          remainingPercent: 80,
          previousCycle: {
            id: 1,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: startMs + 3_600_000,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousPeriod: null,
          },
        },
        refillUsage
      );
      expect(withMalformedPreviousPeriod.previousUsage).toBeNull();
      expect(withMalformedPreviousPeriod.currentUsage).toEqual(withoutPreviousPeriod.currentUsage);
      expect(withMalformedPreviousPeriod.forecast).toEqual(withoutPreviousPeriod.forecast);
      expect(withMalformedPreviousPeriod.forecastRemaining).toEqual(
        withoutPreviousPeriod.forecastRemaining
      );
      expect(withMalformedPreviousPeriod.forecastState).toBe(withoutPreviousPeriod.forecastState);

      // When native previous wins, cached previousUsage matching different previousPeriod range is rejected.
      const stalePeriodCache = new Map<string, MonitoringAccountWindowUsageItem>([
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current'),
          nativeUsageByKey.get(
            accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'current')
          )!,
        ],
        [
          accountWindowUsageRequestKey(row.selectionKey, 'seven-day', 'previous'),
          makeUsageItem({
            row_key: row.selectionKey,
            window_key: 'seven-day',
            from_ms: periodStartMs,
            to_ms: periodEndMs,
            total_requests: 999,
            total_tokens: 9_999_000,
            total_cost: 99,
            last_seen_ms: periodEndMs - 1_000,
          }),
        ],
      ]);
      const rejectedStalePeriod = resolveAccountQuotaWindowUsageAndForecast(
        row,
        {
          ...baseWindow,
          accountingCycle: {
            ...baseWindow.accountingCycle!,
            previousPeriod: {
              startMs: periodStartMs,
              endMs: periodEndMs,
              endReason: 'early_reset',
              boundaryAccuracy: 'exact',
              refillCount: 1,
            },
          },
        },
        stalePeriodCache
      );
      expect(rejectedStalePeriod.previousUsage).toBeNull();
      expect(rejectedStalePeriod.forecast).toBeNull();

      // forecastSegment sub-1pp scheduled path also refuses to consume display-only previousPeriod.
      const segmentSub1 = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          ...displayOnlyWindow,
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0.5,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        displayOnlyUsage
      );
      expect(segmentSub1.previousUsage).toMatchObject({
        fromMs: nativePrevStartMs,
        toMs: startMs,
        totalRequests: 300,
      });
      expect(segmentSub1.forecast).toBeNull();
      expect(segmentSub1.forecastState).toBe('insufficient_evidence');

      // Mixed-version (previousPeriod omitted) preserves history_only display and blocks forecast fallback.
      const histOnlyResult = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          ...displayOnlyWindow,
          previousCycle: {
            id: 1,
            activationId: 9,
            state: 'closed',
            scheduledStartMs: nativePrevStartMs,
            scheduledEndMs: startMs,
            actualStartMs: nativePrevStartMs,
            actualEndMs: startMs,
            durationSeconds: 7 * 24 * 3600,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: false,
            historyOnly: true,
          },
          accountingCycle: { startMs, endMs: weekEndMs, refillCount: 0, complete: true },
        },
        displayOnlyUsage
      );
      expect(histOnlyResult.previousUsage).toMatchObject({
        fromMs: nativePrevStartMs,
        toMs: startMs,
        totalRequests: 300,
      });
      expect(histOnlyResult.forecast).toBeNull();

      // Rolling window ignores accountingCycle.previousPeriod and preserves previous_equal_range.
      const rollingRow = makeAccountRow({ selectionKey: 'kimi:k1', provider: 'kimi' });
      const rollingPrevStart = startMs - 5 * 3600 * 1000;
      const rollingResult = resolveAccountQuotaWindowUsageAndForecast(
        rollingRow,
        {
          key: 'rolling-5h',
          providerWindowId: 'rolling-5h',
          windowMode: 'rolling',
          limitWindowSeconds: 5 * 3600,
          accountingCycle: displayOnlyWindow.accountingCycle,
        },
        new Map([
          [
            accountWindowUsageRequestKey(
              rollingRow.selectionKey,
              'rolling-5h',
              'previous_equal_range'
            ),
            makeUsageItem({
              row_key: rollingRow.selectionKey,
              window_key: 'rolling-5h',
              period: 'previous_equal_range',
              from_ms: rollingPrevStart,
              to_ms: startMs,
              total_requests: 15,
              total_tokens: 150_000,
              total_cost: 1.5,
              last_seen_ms: startMs - 1_000,
            }),
          ],
        ])
      );
      expect(rollingResult.previousPeriod).toBe('previous_equal_range');
      expect(rollingResult.previousUsage).toMatchObject({
        fromMs: rollingPrevStart,
        toMs: startMs,
        totalRequests: 15,
      });
    });

    it('shows previous-cycle forecast for Codex idle 100% remaining and empty-current cycles without leaking recalibrating', () => {
      const codexRow = makeAccountRow({ provider: 'codex' });
      const weekDurationSec = 7 * 24 * 3600;
      const weekDurationMs = weekDurationSec * 1000;
      const prevEndMs = startMs - 2 * 3600 * 1000; // 2h idle gap after complete previous week
      const prevWeekStartMs = prevEndMs - weekDurationMs;
      const weekEndMs = startMs + weekDurationMs;

      // 1. Codex idle 100% remaining (provisional segment, no active currentCycle, complete scheduled previousCycle).
      const idleResult = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          windowMode: 'fixed',
          observationSource: 'api_query',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: null,
          cycleEndMs: null,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: null,
          previousCycle: {
            id: 10,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevWeekStartMs,
            scheduledEndMs: prevEndMs,
            actualStartMs: prevWeekStartMs,
            actualEndMs: prevEndMs,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'derived',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
          forecastSegment: {
            startMs: obsMs,
            baselineObservedAtMs: obsMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'provisional',
            eligible: false,
            reason: 'unconfirmed_boundary',
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'previous'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: prevWeekStartMs,
              to_ms: prevEndMs,
              total_requests: 420,
              total_tokens: 4_200_000,
              total_cost: 42,
              last_seen_ms: prevEndMs - 1_000,
            }),
          ],
        ])
      );
      expect(idleResult.forecastState).toBe('ready');
      expect(idleResult.forecast).toEqual({
        requests: 420,
        tokens: 4_200_000,
        cost: 42,
        basis: 'previous',
      });
      expect(idleResult.forecastCost).toBe(42);
      expect(idleResult.forecastTokens).toBe(4_200_000);

      // Early-reset previousCycle must NEVER be promoted on idle 100%.
      const earlyResetIdle = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          windowMode: 'fixed',
          observationSource: 'api_query',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: null,
          cycleEndMs: null,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: null,
          previousCycle: {
            id: 10,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevWeekStartMs,
            scheduledEndMs: prevEndMs,
            actualStartMs: prevWeekStartMs,
            actualEndMs: prevEndMs,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'derived',
            endReason: 'early_reset',
            parentCycleId: null,
            forecastEligible: false,
          },
          forecastSegment: {
            startMs: obsMs,
            baselineObservedAtMs: obsMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'provisional',
            eligible: false,
            reason: 'unconfirmed_boundary',
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'previous'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: prevWeekStartMs,
              to_ms: prevEndMs,
              total_requests: 420,
              total_tokens: 4_200_000,
              total_cost: 42,
              last_seen_ms: prevEndMs - 1_000,
            }),
          ],
        ])
      );
      expect(earlyResetIdle.forecast).toBeNull();
      expect(earlyResetIdle.forecastCost).toBeNull();

      // 2. Confirmed active 0% cycle with 0-request empty current usage still surfaces previous forecast on list cards.
      const emptyCurrentResult = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          windowMode: 'fixed',
          observationSource: 'response_header',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: startMs,
          cycleEndMs: weekEndMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 11,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 10,
            forecastEligible: true,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: prevWeekStartMs,
            previousEndMs: prevEndMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'current'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: startMs,
              to_ms: nowMs,
              matched: false,
              sync_status: 'empty',
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'previous'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: prevWeekStartMs,
              to_ms: prevEndMs,
              total_requests: 420,
              total_tokens: 4_200_000,
              total_cost: 42,
              last_seen_ms: prevEndMs - 1_000,
            }),
          ],
        ])
      );
      expect(emptyCurrentResult.forecastState).toBe('ready');
      expect(emptyCurrentResult.forecast).toEqual({
        requests: 420,
        tokens: 4_200_000,
        cost: 42,
        basis: 'previous',
      });
      expect(emptyCurrentResult.forecastCost).toBe(42);
      expect(emptyCurrentResult.forecastTokens).toBe(4_200_000);

      // 3. Codex early_reset already eligible (11% used) with newer usage after obsMs hides stale forecast cleanly instead of showing recalibrating.
      const earlyResetStale = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          windowMode: 'fixed',
          observationSource: 'api_query',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 11,
          remainingPercent: 89,
          cycleStartMs: startMs,
          cycleEndMs: weekEndMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 11,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 10,
            forecastEligible: true,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 11,
            transitionKind: 'early_reset',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'current'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 15,
              total_tokens: 1_700_000,
              total_cost: 0.42,
              last_seen_ms: nowMs - 1_000,
            }),
          ],
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 12,
              total_tokens: 1_400_000,
              total_cost: 0.35,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(earlyResetStale.forecast).toBeNull();
      expect(earlyResetStale.forecastState).toBe('insufficient_evidence');
      expect(earlyResetStale.currentCost).toBe(0.42);
      expect(earlyResetStale.currentTokens).toBe(1_700_000);

      // 4. Standalone empty-current previous forecast is strictly restricted to Codex at exactly 0%.
      const codexHalfPercentEmpty = resolveAccountQuotaWindowUsageAndForecast(
        codexRow,
        {
          key: 'weekly',
          providerWindowId: 'weekly',
          windowMode: 'fixed',
          observationSource: 'response_header',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 0.5,
          remainingPercent: 99.5,
          cycleStartMs: startMs,
          cycleEndMs: weekEndMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 11,
            activationId: 1,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'derived',
            endReason: '',
            parentCycleId: 10,
            forecastEligible: true,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: prevWeekStartMs,
            previousEndMs: prevEndMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0.5,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'current'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: startMs,
              to_ms: nowMs,
              matched: false,
              sync_status: 'empty',
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(codexRow.selectionKey, 'weekly', 'previous'),
            makeUsageItem({
              row_key: codexRow.selectionKey,
              window_key: 'weekly',
              from_ms: prevWeekStartMs,
              to_ms: prevEndMs,
              total_requests: 420,
              total_tokens: 4_200_000,
              total_cost: 42,
              last_seen_ms: prevEndMs - 1_000,
            }),
          ],
        ])
      );
      expect(codexHalfPercentEmpty.forecast?.basis).toBe('previous');
      expect(codexHalfPercentEmpty.forecastCost).toBeNull();
      expect(codexHalfPercentEmpty.forecastTokens).toBeNull();

      const claudeRow = makeAccountRow({ provider: 'claude' });
      const claudeZeroEmpty = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          observationSource: 'api_query',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 0,
          remainingPercent: 100,
          cycleStartMs: startMs,
          cycleEndMs: weekEndMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 21,
            activationId: 2,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 20,
            forecastEligible: true,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
            previousStartMs: prevWeekStartMs,
            previousEndMs: prevEndMs,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              matched: false,
              sync_status: 'empty',
              total_requests: 0,
              total_tokens: 0,
              total_cost: 0,
              last_seen_ms: null,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'previous'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: prevWeekStartMs,
              to_ms: prevEndMs,
              total_requests: 100,
              total_tokens: 1_000_000,
              total_cost: 15,
              last_seen_ms: prevEndMs - 1_000,
            }),
          ],
        ])
      );
      expect(claudeZeroEmpty.forecast?.basis).toBe('previous');
      expect(claudeZeroEmpty.forecastCost).toBeNull();
      expect(claudeZeroEmpty.forecastTokens).toBeNull();

      // 5. Exact obsMs + 1 freshness boundary hides forecast while obsMs stays ready.
      const exactObsPlusOne = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        {
          key: 'seven-day',
          providerWindowId: 'seven-day',
          windowMode: 'fixed',
          observationSource: 'api_query',
          availability: 'active',
          limitWindowSeconds: weekDurationSec,
          usedPercent: 25,
          remainingPercent: 75,
          cycleStartMs: startMs,
          cycleEndMs: weekEndMs,
          observedAtMs: obsMs,
          quotaProgressObservedAtMs: obsMs,
          currentCycle: {
            id: 21,
            activationId: 2,
            state: 'active',
            scheduledStartMs: startMs,
            scheduledEndMs: weekEndMs,
            actualStartMs: startMs,
            actualEndMs: null,
            durationSeconds: weekDurationSec,
            boundaryAccuracy: 'exact',
            endReason: '',
            parentCycleId: 20,
            forecastEligible: true,
          },
          accountingCycle: {
            startMs,
            endMs: weekEndMs,
            refillCount: 0,
            complete: true,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 25,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 11,
              total_tokens: 110_000,
              total_cost: 1.1,
              last_seen_ms: obsMs + 1,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 10,
              total_tokens: 100_000,
              total_cost: 1.0,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(exactObsPlusOne.forecast).toBeNull();
      expect(exactObsPlusOne.forecastState).toBe('insufficient_evidence');
      expect(exactObsPlusOne.currentCost).toBe(1.1);
    });

    it('separates unavailable/partial cost from trusted request/token forecasts while preserving explicit $0', () => {
      const startMs = Date.UTC(2026, 3, 1, 0, 0, 0);
      const obsMs = startMs + 3_600_000;
      const nowMs = obsMs;
      const claudeRow = makeAccountRow({ provider: 'claude' });
      const weekEndMs = startMs + 7 * 86_400_000;
      const baseWindow: AccountQuotaWindowUsagePresentationInput = {
        key: 'seven-day',
        providerWindowId: 'seven-day',
        windowMode: 'fixed',
        observationSource: 'api_query',
        availability: 'active',
        limitWindowSeconds: 7 * 86_400,
        usedPercent: 25,
        remainingPercent: 75,
        cycleStartMs: startMs,
        cycleEndMs: weekEndMs,
        observedAtMs: obsMs,
        quotaProgressObservedAtMs: obsMs,
        currentCycle: {
          id: 21,
          activationId: 2,
          state: 'active',
          scheduledStartMs: startMs,
          scheduledEndMs: weekEndMs,
          actualStartMs: startMs,
          actualEndMs: null,
          durationSeconds: 7 * 86_400,
          boundaryAccuracy: 'exact',
          endReason: '',
          parentCycleId: 20,
          forecastEligible: true,
        },
        accountingCycle: {
          startMs,
          endMs: weekEndMs,
          refillCount: 0,
          complete: true,
        },
        forecastSegment: {
          startMs,
          baselineObservedAtMs: startMs,
          baselineUsedPercent: 0,
          observedAtMs: obsMs,
          usedPercent: 25,
          transitionKind: 'scheduled',
          eligible: true,
        },
      };

      // All-partial window: pricing_unavailable=true, total_cost=0 -> must withhold currentCost/forecastCost while keeping valid token forecast.
      const allPartial = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        baseWindow,
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 1,
              total_tokens: 1_500_000,
              total_cost: 0,
              pricing_unavailable: true,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 1,
              total_tokens: 1_500_000,
              total_cost: 0,
              pricing_unavailable: true,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(allPartial.currentUsage?.pricingUnavailable).toBe(true);
      expect(allPartial.currentCost).toBeNull();
      expect(allPartial.forecastCost).toBeNull();
      expect(allPartial.currentTokens).toBe(1_500_000);
      expect(allPartial.forecastTokens).toBe(6_000_000);
      expect(allPartial.forecast?.costUnavailable).toBe(true);
      expect(allPartial.forecastRemaining?.costUnavailable).toBe(true);

      // Mixed window: pricing_partial=true, complete subtotal=$1 -> must not publish unqualified trusted spend or spend forecast.
      const mixed = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        baseWindow,
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 1.0,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 1.0,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(mixed.currentUsage?.pricingPartial).toBe(true);
      expect(mixed.currentCost).toBeNull();
      expect(mixed.forecastCost).toBeNull();
      expect(mixed.forecastTokens).toBe(10_000_000);
      expect(mixed.forecast?.costUnavailable).toBe(true);

      // Explicitly free complete window: total_cost=0 without pricingUnavailable/pricingPartial -> stays trusted $0.
      const explicitZero = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        baseWindow,
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 1,
              total_tokens: 1_000_000,
              total_cost: 0,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 1,
              total_tokens: 1_000_000,
              total_cost: 0,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(explicitZero.currentCost).toBe(0);
      expect(explicitZero.forecastCost).toBe(0);
      expect(explicitZero.forecast?.costUnavailable).toBeUndefined();

      // Observation-boundary transition: current ($1 complete, 1 req, 1M tok) -> observed + 1ms ($0 unavailable, 2 req, 2.5M tok).
      // Must NOT reject valid request/token forecast on 0 < 1 cost drop, while keeping forecast/remaining cost unavailable.
      const boundaryTransition = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        baseWindow,
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 1,
              total_tokens: 1_000_000,
              total_cost: 1.0,
              last_seen_ms: obsMs - 1_000,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 0,
              pricing_unavailable: true,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(boundaryTransition.forecast).not.toBeNull();
      expect(boundaryTransition.forecast?.requests).toBe(8);
      expect(boundaryTransition.forecastTokens).toBe(10_000_000);
      expect(boundaryTransition.currentCost).toBe(1.0);
      expect(boundaryTransition.forecastCost).toBeNull();
      expect(boundaryTransition.forecast?.costUnavailable).toBe(true);
      expect(boundaryTransition.forecastRemaining?.costUnavailable).toBe(true);

      // Previous-cycle fallback ($12 complete) with current partial ($1 partial):
      // forecast total ($12) stays valid, while remaining cost MUST be unavailable (never fabricated $11).
      const prevStartMs = startMs - 7 * 86_400_000;
      const prevFallbackWithPartialCurrent = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        {
          ...baseWindow,
          accountingCycle: undefined,
          usedPercent: 0,
          remainingPercent: 100,
          previousCycle: {
            id: 20,
            activationId: 1,
            state: 'closed',
            scheduledStartMs: prevStartMs,
            scheduledEndMs: startMs,
            actualStartMs: prevStartMs,
            actualEndMs: startMs,
            durationSeconds: 7 * 86_400,
            boundaryAccuracy: 'exact',
            endReason: 'scheduled',
            parentCycleId: null,
            forecastEligible: true,
          },
          forecastSegment: {
            startMs,
            baselineObservedAtMs: startMs,
            baselineUsedPercent: 0,
            observedAtMs: obsMs,
            usedPercent: 0,
            transitionKind: 'scheduled',
            eligible: false,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 1.0,
              pricing_partial: true,
              last_seen_ms: obsMs - 1_000,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'previous'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              period: 'previous',
              from_ms: prevStartMs,
              to_ms: startMs,
              total_requests: 12,
              total_tokens: 12_000_000,
              total_cost: 12.0,
              last_seen_ms: startMs - 1_000,
            }),
          ],
        ])
      );
      expect(prevFallbackWithPartialCurrent.forecast?.basis).toBe('previous');
      expect(prevFallbackWithPartialCurrent.forecastCost).toBe(12.0);
      expect(prevFallbackWithPartialCurrent.forecast?.costUnavailable).toBeUndefined();
      expect(prevFallbackWithPartialCurrent.currentCost).toBeNull();
      expect(prevFallbackWithPartialCurrent.forecastRemaining?.tokens).toBe(9_500_000);
      expect(prevFallbackWithPartialCurrent.forecastRemaining?.costUnavailable).toBe(true);

      // Non-zero baseline segment-delta: pre-baseline $10 partial + post-baseline $1 complete.
      // Merged cumulative window has 2 req / 2.5M tok / $0 unavailable; post-baseline segment has 1 req / 1M tok / $1 complete.
      // At 25% -> 50% progress, must produce 4 req / 4.5M tok forecast (not rejected by $0 < $1) with cost unavailable.
      const baselineMs = startMs + 1_800_000;
      const segDeltaResult = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        {
          ...baseWindow,
          usedPercent: 50,
          remainingPercent: 50,
          forecastSegment: {
            startMs,
            baselineObservedAtMs: baselineMs,
            baselineUsedPercent: 25,
            observedAtMs: obsMs,
            usedPercent: 50,
            transitionKind: 'scheduled',
            eligible: true,
          },
        },
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 0,
              pricing_unavailable: true,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 2,
              total_tokens: 2_500_000,
              total_cost: 0,
              pricing_unavailable: true,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'segment'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: baselineMs + 1,
              to_ms: obsMs + 1,
              total_requests: 1,
              total_tokens: 1_000_000,
              total_cost: 1.0,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(segDeltaResult.forecast?.basis).toBe('segment_delta');
      expect(segDeltaResult.forecast?.requests).toBe(4);
      expect(segDeltaResult.forecastTokens).toBe(4_500_000);
      expect(segDeltaResult.forecastCost).toBeNull();
      expect(segDeltaResult.forecast?.costUnavailable).toBe(true);
      expect(segDeltaResult.forecastRemaining?.requests).toBe(2);
      expect(segDeltaResult.forecastRemaining?.tokens).toBe(2_000_000);
      expect(segDeltaResult.forecastRemaining?.costUnavailable).toBe(true);

      // Regular quota path with an untrusted huge partial cost subtotal must not fail finiteness
      // or hide a valid request/token forecast.
      const hugePartialResult = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        baseWindow,
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 2,
              total_tokens: 1_500_000,
              total_cost: 1e308,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current', undefined, 'observed'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: obsMs + 1,
              total_requests: 2,
              total_tokens: 1_500_000,
              total_cost: 1e308,
              pricing_partial: true,
              last_seen_ms: obsMs,
            }),
          ],
        ])
      );
      expect(hugePartialResult.forecastState).toBe('ready');
      expect(hugePartialResult.forecastTokens).toBe(6_000_000);
      expect(hugePartialResult.forecast?.requests).toBe(8);
      expect(hugePartialResult.forecastCost).toBeNull();
      expect(hugePartialResult.forecast?.costUnavailable).toBe(true);

      // Legacy rc.4 path (no observedUsage, no forecastSegment) must also pass costUnavailable
      // so an untrusted huge partial cost cannot overflow and hide the request/token forecast.
      const legacyHugePartialResult = resolveAccountQuotaWindowUsageAndForecast(
        claudeRow,
        {
          ...baseWindow,
          forecastSegment: undefined,
        },
        new Map([
          [
            accountWindowUsageRequestKey(claudeRow.selectionKey, 'seven-day', 'current'),
            makeUsageItem({
              row_key: claudeRow.selectionKey,
              window_key: 'seven-day',
              from_ms: startMs,
              to_ms: nowMs,
              total_requests: 2,
              total_tokens: 1_500_000,
              total_cost: 1e308,
              pricing_partial: true,
              last_seen_ms: obsMs - 1_000,
            }),
          ],
        ])
      );
      expect(legacyHugePartialResult.forecastState).toBe('ready');
      expect(legacyHugePartialResult.forecastTokens).toBe(6_000_000);
      expect(legacyHugePartialResult.forecast?.requests).toBe(8);
      expect(legacyHugePartialResult.forecastCost).toBeNull();
      expect(legacyHugePartialResult.forecast?.costUnavailable).toBe(true);
    });
  });
});
