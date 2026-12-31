import type { AccountWindowUsageTargetEntry } from './accountWindowUsageRows';

// Manager's maxAccountWindowUsageItems. Keep a window's cumulative and
// observation-aligned readings together, including across a page boundary.
const WINDOW_USAGE_BATCH_SIZE = 400;

export function* accountWindowUsageBatches(entries: readonly AccountWindowUsageTargetEntry[]) {
  for (let start = 0; start < entries.length; ) {
    let end = Math.min(start + WINDOW_USAGE_BATCH_SIZE, entries.length);
    if (end < entries.length) {
      const next = entries[end];
      let split = end;
      while (
        split > start &&
        entries[split - 1].rowKey === next.rowKey &&
        entries[split - 1].providerWindowId === next.providerWindowId
      ) {
        split--;
      }
      if (split > start) end = split;
    }
    yield entries.slice(start, end).map((entry) => entry.target);
    start = end;
  }
}
