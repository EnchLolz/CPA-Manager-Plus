import { expect, it } from 'vitest';
import { accountWindowUsageBatches } from './accountWindowUsageBatches';
import type { AccountWindowUsageTargetEntry } from './accountWindowUsageRows';

it('keeps all reads for a refill together at the 400-target limit without dropping the next row', () => {
  const entries = Array.from({ length: 805 }, (_, i): AccountWindowUsageTargetEntry => {
    const rowKey = `account-${Math.floor(i / 3)}`;
    const requestKey = `${rowKey}:${i}`;
    return {
      rowKey,
      requestKey,
      windowKey: 'weekly',
      providerWindowId: 'weekly',
      period: 'current',
      target: {
        request_key: requestKey,
        row_key: rowKey,
        window_key: 'weekly',
        provider_window_id: 'weekly',
        period: 'current',
        from_ms: 1 + i,
        to_ms: 1000,
      },
    };
  });
  const batches = [...accountWindowUsageBatches(entries)];
  expect(batches.map((batch) => batch.length)).toEqual([399, 399, 7]);
  expect(batches.flat()).toEqual(entries.map((entry) => entry.target));
});
