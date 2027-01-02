import { describe, expect, it } from 'vitest';
import {
  adjustQuotaResetAtMs,
  decodeGenericQuotaIdentitySegment,
  encodeGenericQuotaIdentitySegment,
  encodeGenericQuotaMetricUnit,
  formatGenericQuotaMetricValue,
  formatSnapshotMetricAmountLabel,
  parseGenericQuotaResponse,
  resolveGenericQuotaPlanType,
  MAX_QUOTA_DESCRIPTION_LENGTH,
  sanitizeQuotaDescription,
} from './genericQuota';

describe('generic quota parser and formatters', () => {
  it('parses camelCase plugin quota payloads with groups, summary, subscription, and offset', () => {
    const parsed = parseGenericQuotaResponse(
      {
        subscription: { plan: 'pro', tierName: 'Pro Tier', tierId: 'pro-1' },
        summary: [
          {
            key: 'balance',
            label: 'Balance',
            value: 12.5,
            unit: 'USD',
            format: 'currency',
            currency: 'usd',
          },
          {
            key: 'requests',
            label: 'Monthly Requests',
            value: 320,
            unit: 'requests',
          },
        ],
        serverTimeOffsetMs: 1500,
        groups: [
          {
            displayName: 'Chat',
            buckets: [
              {
                window: '5h',
                remainingFraction: 0.75,
                resetTime: '2026-12-08T12:00:00Z',
                description: '5-hour rolling',
              },
            ],
          },
        ],
      },
      { pluginId: 'acme-quota', provider: 'acme-ai' }
    );

    expect(parsed.ok).toBe(true);
    expect(parsed.pluginId).toBe('acme-quota');
    expect(parsed.provider).toBe('acme-ai');
    expect(parsed.data).toEqual({
      subscription: { plan: 'pro', tierName: 'Pro Tier', tierId: 'pro-1' },
      summary: [
        {
          key: 'balance',
          label: 'Balance',
          value: 12.5,
          unit: 'USD',
          format: 'currency',
          currency: 'USD',
        },
        {
          key: 'requests',
          label: 'Monthly Requests',
          value: 320,
          unit: 'requests',
        },
      ],
      serverTimeOffsetMs: 1500,
      groups: [
        {
          displayName: 'Chat',
          buckets: [
            {
              window: '5h',
              remainingFraction: 0.75,
              resetTime: '2026-12-08T12:00:00Z',
              description: '5-hour rolling',
            },
          ],
        },
      ],
    });
    expect(resolveGenericQuotaPlanType(parsed.data.subscription)).toBe('Pro Tier');
  });

  it('parses snake_case payloads, preserves exact [0,1] bounds, and rejects out-of-range or non-finite values', () => {
    const parsed = parseGenericQuotaResponse({
      subscription: { plan: 'starter', tier_name: '  ', tier_id: 'starter-01' },
      server_time_offset_ms: -2000,
      summary: [
        { key: 'bad_nan', label: 'Bad', value: Number.NaN },
        { key: 'bad_inf', label: 'Inf', value: Number.POSITIVE_INFINITY },
        { key: 'credits', label: 'Credits', value: '1250', unit: 'credits' },
      ],
      groups: [
        {
          display_name: 'Reasoning',
          buckets: [
            { window: 'over', remaining_fraction: 1.4, reset_time: '2026-12-09T00:00:00Z' },
            { window: 'under', remaining_fraction: -0.3 },
            { window: 'zero', remaining_fraction: 0 },
            { window: 'mid', remaining_fraction: 0.6 },
            { window: 'full', remaining_fraction: 1, reset_time: '2026-12-09T00:00:00Z' },
            { window: 'invalid', remaining_fraction: 'not-a-number' },
          ],
        },
        {
          display_name: 'Empty Group',
          buckets: [{ window: 'nan', remaining_fraction: Number.NaN }],
        },
      ],
    });

    expect(parsed.ok).toBe(true);
    expect(parsed.meta.hadPartialLoss).toBe(true);
    expect(parsed.meta.droppedBucketCount).toBe(4);
    expect(parsed.meta.droppedSummaryCount).toBe(2);
    expect(parsed.data.serverTimeOffsetMs).toBe(-2000);
    expect(parsed.data.subscription).toEqual({
      plan: 'starter',
      tierName: null,
      tierId: 'starter-01',
    });
    expect(resolveGenericQuotaPlanType(parsed.data.subscription)).toBe('starter');
    expect(parsed.data.summary).toEqual([
      { key: 'credits', label: 'Credits', value: 1250, unit: 'credits' },
    ]);
    expect(parsed.data.groups).toEqual([
      {
        displayName: 'Reasoning',
        buckets: [
          { window: 'zero', remainingFraction: 0 },
          { window: 'mid', remainingFraction: 0.6 },
          { window: 'full', remainingFraction: 1, resetTime: '2026-12-09T00:00:00Z' },
        ],
      },
    ]);
  });

  it('returns structured failure cleanly for empty or invalid payloads', () => {
    expect(parseGenericQuotaResponse(null).ok).toBe(false);
    expect(parseGenericQuotaResponse('bad').ok).toBe(false);
    expect(parseGenericQuotaResponse({}).ok).toBe(false);
    expect(
      parseGenericQuotaResponse({
        summary: [{ key: 'x', label: 'X', value: Number.NaN }],
        groups: [{ displayName: 'G', buckets: [{ window: '5h', remainingFraction: Number.NaN }] }],
      }).ok
    ).toBe(false);
  });

  it('adjusts reset timestamps with serverTimeOffsetMs', () => {
    const baseMs = Date.parse('2026-12-08T12:00:00Z');
    expect(adjustQuotaResetAtMs(baseMs, 5_000)).toBe(baseMs - 5_000);
    expect(adjustQuotaResetAtMs(baseMs, -5_000)).toBe(baseMs + 5_000);
    expect(adjustQuotaResetAtMs(baseMs, 0)).toBe(baseMs);
    expect(adjustQuotaResetAtMs(null, 5_000)).toBeNull();
  });

  it('formats currency and numeric metrics and round-trips snapshot units', () => {
    expect(
      formatGenericQuotaMetricValue(
        { value: 12.5, format: 'currency', currency: 'USD' },
        'en-US'
      )
    ).toBe('$12.50');
    expect(
      formatGenericQuotaMetricValue({ value: 320, unit: 'requests' }, 'en-US')
    ).toBe('320 requests');
    expect(
      formatGenericQuotaMetricValue({ value: 1250, unit: 'credits' }, 'en-US')
    ).toBe('1,250 credits');

    expect(
      encodeGenericQuotaMetricUnit({ format: 'currency', currency: 'usd', unit: 'USD' })
    ).toBe('currency:USD');
    expect(encodeGenericQuotaMetricUnit({ unit: 'requests' })).toBe('requests');

    expect(formatSnapshotMetricAmountLabel(10, 100, 'req', 'en-US')).toBe('10 / 100 req');
    expect(formatSnapshotMetricAmountLabel(12.5, undefined, 'currency:USD', 'en-US')).toBe(
      '$12.50'
    );
    expect(formatSnapshotMetricAmountLabel(320, undefined, 'requests', 'en-US')).toBe(
      '320 requests'
    );
    expect(formatSnapshotMetricAmountLabel(undefined, undefined, 'requests', 'en-US')).toBeUndefined();
  });

  it('retains explicit group/bucket ids, formats signed currency balances, and encodes lossless identity segments', () => {
    const parsed = parseGenericQuotaResponse({
      summary: [
        { key: 'balance', label: 'Balance', value: -5.25, currency: 'USD' },
        { label: 'A B', value: 10 },
        { label: 'A-B', value: 20 },
      ],
      groups: [
        {
          id: 'grp:1',
          displayName: 'A B',
          buckets: [
            { id: 'bkt#1', window: '5h Window', remainingFraction: 0.5 },
          ],
        },
      ],
    });
    expect(parsed.ok).toBe(true);
    expect(parsed.data.groups[0]).toMatchObject({
      id: 'grp:1',
      displayName: 'A B',
      buckets: [{ id: 'bkt#1', window: '5h Window', remainingFraction: 0.5 }],
    });
    expect(parsed.data.summary[0]).toMatchObject({ key: 'balance', value: -5.25, currency: 'USD' });
    expect(parsed.data.summary[1].key).toBe('A B');
    expect(parsed.data.summary[2].key).toBe('A-B');
    expect(encodeGenericQuotaMetricUnit({ currency: 'USD' })).toBe('currency:USD');
    expect(formatGenericQuotaMetricValue({ value: -5.25, currency: 'USD' }, 'en-US')).toBe('-$5.25');
    expect(formatSnapshotMetricAmountLabel(-5.25, undefined, 'currency:USD', 'en-US')).toBe('-$5.25');

    const segSpace = encodeGenericQuotaIdentitySegment('A B', 'default');
    const segDash = encodeGenericQuotaIdentitySegment('A-B', 'default');
    const segCjk = encodeGenericQuotaIdentitySegment('对话额度', 'default');
    const segExplicit = encodeGenericQuotaIdentitySegment('grp:1', 'default', { explicitId: true });
    const segLiteralIdPrefix = encodeGenericQuotaIdentitySegment('id=grp:1', 'default');
    expect(segSpace).not.toBe(segDash);
    expect(segExplicit).not.toBe(segLiteralIdPrefix);
    expect(decodeGenericQuotaIdentitySegment(`${segSpace}#2`)).toBe('A B');
    expect(decodeGenericQuotaIdentitySegment(segCjk)).toBe('对话额度');
    expect(decodeGenericQuotaIdentitySegment(segExplicit)).toBe('grp:1');
    expect(decodeGenericQuotaIdentitySegment(segLiteralIdPrefix)).toBe('id=grp:1');
  });

  it('sanitizes bucket descriptions by trimming, stripping control chars, and truncating by code points', () => {
    expect(sanitizeQuotaDescription('\uFEFF  745 / 838 积分  \uFEFF')).toBe('745 / 838 积分');
    expect(sanitizeQuotaDescription('\u0000  745\n/\t838\u001b 积分\r\n\u007f')).toBe('745 / 838 积分');
    expect(sanitizeQuotaDescription('745 \uD800 838')).toBe('745 \uFFFD 838');
    expect(sanitizeQuotaDescription('   \t\r\n\u0000\uFEFF ')).toBeUndefined();
    expect(sanitizeQuotaDescription(null)).toBeUndefined();

    const longCjk = `\u0000${' '.repeat(20)}${'积'.repeat(MAX_QUOTA_DESCRIPTION_LENGTH + 15)}`;
    const truncated = sanitizeQuotaDescription(longCjk);
    expect(Array.from(truncated ?? '')).toHaveLength(MAX_QUOTA_DESCRIPTION_LENGTH);
    expect(truncated).toBe('积'.repeat(MAX_QUOTA_DESCRIPTION_LENGTH));

    const parsed = parseGenericQuotaResponse({
      groups: [
        {
          displayName: 'Default',
          buckets: [
            {
              window: '总积分',
              remainingFraction: 0.8858,
              description: '  A\nB  ',
            },
          ],
        },
      ],
    });
    expect(parsed.ok).toBe(true);
    expect(parsed.data.groups[0]?.buckets[0]?.description).toBe('A\nB');
  });
});
