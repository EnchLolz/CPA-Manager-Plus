import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import type { TFunction } from 'i18next';
import type { MonitoringAccountRow } from '@/features/monitoring/hooks/useMonitoringData';
import { formatQuotaResetTime } from '@/utils/quota/formatters';
import {
  buildAccountSummaryMetrics,
  formatAccountCoverageCost,
  formatAccountQuotaResetDisplay,
} from './accountOverviewPresentation';
import { AccountExpandedDetails } from './AccountOverviewCard';

describe('accountOverviewPresentation reset display', () => {
  it('prefers the canonical timestamp over a legacy reset label', () => {
    const resetAtMs = Date.parse('2026-08-20T03:40:00Z');

    expect(
      formatAccountQuotaResetDisplay(resetAtMs, '08/20 03:40', {
        locale: 'zh-CN',
        timeZone: 'Asia/Shanghai',
      })
    ).toBe('08/20 11:40');
    expect(formatQuotaResetTime(resetAtMs, { locale: 'zh-CN', timeZone: 'UTC' })).toBe(
      '08/20 03:40'
    );
  });

  it('preserves legacy relative text when no timestamp is available', () => {
    expect(formatAccountQuotaResetDisplay(null, '2h 18m')).toBe('2h 18m');
  });

  it('formats an ISO legacy label when no canonical timestamp is available', () => {
    const resetLabel = '2026-08-20T03:40:00Z';

    expect(formatAccountQuotaResetDisplay(null, resetLabel)).toBe(formatQuotaResetTime(resetLabel));
  });

  it('returns the empty reset marker when neither source has a value', () => {
    expect(formatAccountQuotaResetDisplay(null, '-')).toBe('-');
    expect(formatAccountQuotaResetDisplay(null, null)).toBe('-');
  });
});

describe('accountOverviewPresentation coverage-aware cost display', () => {
  const t = ((key: string) => key) as unknown as TFunction;

  const baseRow = (overrides: Partial<MonitoringAccountRow> = {}): MonitoringAccountRow => ({
    id: 'acct-1',
    account: 'acct-1@example.com',
    provider: 'openai',
    filterValue: 'acct-1',
    displayAccount: 'acct-1@example.com',
    accountMasked: 'acct-1@example.com',
    authLabels: [],
    authIndices: ['auth-1'],
    sourceKeys: ['acct-1@example.com'],
    channels: ['openai'],
    planTypes: [],
    totalCalls: 2,
    successCalls: 2,
    failureCalls: 0,
    successRate: 1,
    inputTokens: 1000,
    outputTokens: 500,
    cachedTokens: 0,
    cacheReadTokens: 0,
    cacheCreationTokens: 0,
    totalTokens: 1500,
    totalCost: 0,
    averageLatencyMs: 100,
    lastSeenAt: Date.parse('2026-12-20T12:00:00Z'),
    recentPattern: [],
    models: [],
    ...overrides,
  });

  it('distinguishes unavailable, partial, all-partial, and configured-zero costs in table and expanded model rows', () => {
    expect(formatAccountCoverageCost(0, true, false, true, false, t)).toEqual({
      value: '—',
      title: 'usage_analytics.pricing_unavailable_short',
    });
    expect(formatAccountCoverageCost(0, true, false, true, true, t)).toEqual({
      value: '—',
      title: 'monitoring.cost_status_partial',
    });
    expect(formatAccountCoverageCost(1.5, true, false, false, true, t)).toEqual({
      value: '≈$1.50',
      title: 'monitoring.cost_status_partial',
    });
    expect(formatAccountCoverageCost(0, true, false, false, false, t)).toEqual({
      value: '$0.00',
    });

    const unpricedRow = baseRow({ totalCost: 0, pricingUnavailable: true });
    const unpricedMetric = buildAccountSummaryMetrics(unpricedRow, true, 'en', t, false).find(
      (m) => m.key === 'estimated-cost'
    );
    expect(unpricedMetric?.value).toBe('—');
    expect(unpricedMetric?.valueTitle).toBe('usage_analytics.pricing_unavailable_short');

    const partialRow = baseRow({
      totalCost: 1.5,
      pricingPartial: true,
      models: [
        {
          model: 'model-unpriced',
          totalCalls: 1,
          successCalls: 1,
          failureCalls: 0,
          successRate: 1,
          inputTokens: 1000,
          outputTokens: 0,
          cachedTokens: 0,
          cacheReadTokens: 0,
          cacheCreationTokens: 0,
          totalTokens: 1000,
          totalCost: 0,
          pricingUnavailable: true,
          lastSeenAt: Date.parse('2026-12-20T12:00:00Z'),
        },
        {
          model: 'model-partial',
          totalCalls: 1,
          successCalls: 1,
          failureCalls: 0,
          successRate: 1,
          inputTokens: 1000,
          outputTokens: 500,
          cachedTokens: 0,
          cacheReadTokens: 0,
          cacheCreationTokens: 0,
          totalTokens: 1500,
          totalCost: 0.75,
          pricingPartial: true,
          lastSeenAt: Date.parse('2026-12-20T12:00:00Z'),
        },
        {
          model: 'model-free',
          totalCalls: 1,
          successCalls: 1,
          failureCalls: 0,
          successRate: 1,
          inputTokens: 1000,
          outputTokens: 0,
          cachedTokens: 0,
          cacheReadTokens: 0,
          cacheCreationTokens: 0,
          totalTokens: 1000,
          totalCost: 0,
          lastSeenAt: Date.parse('2026-12-20T12:00:00Z'),
        },
      ],
    });
    const partialMetric = buildAccountSummaryMetrics(partialRow, true, 'en', t, false).find(
      (m) => m.key === 'estimated-cost'
    );
    expect(partialMetric?.value).toBe('≈$1.50');
    expect(partialMetric?.valueTitle).toBe('monitoring.cost_status_partial');

    const expandedHtml = renderToStaticMarkup(
      createElement(AccountExpandedDetails, {
        row: partialRow,
        hasPrices: true,
        pricingUnavailable: false,
        locale: 'en',
        t,
        summaryMetrics: buildAccountSummaryMetrics(partialRow, true, 'en', t, false),
        quotaState: undefined,
        onRefreshQuota: () => {},
        variant: 'table',
      })
    );
    expect(expandedHtml).toContain('title="usage_analytics.pricing_unavailable_short">—</td>');
    expect(expandedHtml).toContain('title="monitoring.cost_status_partial">≈$0.75</td>');

    const freeRow = baseRow({
      id: 'acct-free',
      totalCost: 0,
      models: [partialRow.models[2]],
    });
    const freeExpandedHtml = renderToStaticMarkup(
      createElement(AccountExpandedDetails, {
        row: freeRow,
        hasPrices: true,
        pricingUnavailable: false,
        locale: 'en',
        t,
        summaryMetrics: buildAccountSummaryMetrics(freeRow, true, 'en', t, false),
        quotaState: undefined,
        onRefreshQuota: () => {},
        variant: 'table',
      })
    );
    expect(freeExpandedHtml).toContain('<td>$0.00</td>');
  });
});
