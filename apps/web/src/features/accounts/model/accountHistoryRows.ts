import type {
  MonitoringAccountHistoryItem,
  MonitoringAccountHistoryTarget,
} from '@/services/api/usageService';
import { resolveCredentialIdentity } from '@/utils/authFileCredentialIdentity';
import type { AccountRow } from './accountRows';

export interface AccountHistoryTargetEntry {
  rowKey: string;
  target: MonitoringAccountHistoryTarget;
}

export const ACCOUNT_HISTORY_TARGET_BATCH_SIZE = 200;
export const retainAccountHistoryRowKeys = <T>(
  current: Map<string, T>,
  activeRowKeys: ReadonlySet<string>
): Map<string, T> => {
  if (Array.from(current.keys()).every((rowKey) => activeRowKeys.has(rowKey))) return current;
  return new Map(Array.from(current.entries()).filter(([rowKey]) => activeRowKeys.has(rowKey)));
};

const groupLinkedAccountHistoryEntries = (
  entries: AccountHistoryTargetEntry[]
): AccountHistoryTargetEntry[][] => {
  if (entries.length === 0) return [];
  const parent = entries.map((_, idx) => idx);
  const find = (x: number): number => {
    while (parent[x] !== x) {
      parent[x] = parent[parent[x]];
      x = parent[x];
    }
    return x;
  };
  const union = (a: number, b: number) => {
    const ra = find(a);
    const rb = find(b);
    if (ra !== rb) parent[rb] = ra;
  };
  const firstByKey = new Map<string, number>();
  entries.forEach((entry, idx) => {
    const file = entry.target.auth_file_snapshot?.trim().toLowerCase();
    if (file) {
      const k = `f:${file}`;
      const prev = firstByKey.get(k);
      if (prev !== undefined) union(prev, idx);
      else firstByKey.set(k, idx);
    }
    const provider = entry.target.auth_provider_snapshot?.trim().toLowerCase();
    const account = entry.target.account_snapshot?.trim().toLowerCase();
    if (provider && account) {
      const k = `a:${provider}\u0000${account}`;
      const prev = firstByKey.get(k);
      if (prev !== undefined) union(prev, idx);
      else firstByKey.set(k, idx);
    }
  });
  const groupsByRoot = new Map<number, AccountHistoryTargetEntry[]>();
  const orderedGroups: AccountHistoryTargetEntry[][] = [];
  entries.forEach((entry, idx) => {
    const root = find(idx);
    let group = groupsByRoot.get(root);
    if (!group) {
      group = [];
      groupsByRoot.set(root, group);
      orderedGroups.push(group);
    }
    group.push(entry);
  });
  return orderedGroups;
};

const packGroupedAccountHistoryBatches = (
  orderedGroups: AccountHistoryTargetEntry[][],
  batchSize: number
): AccountHistoryTargetEntry[][] => {
  const safeBatchSize = Math.max(1, Math.floor(batchSize));
  const batches: AccountHistoryTargetEntry[][] = [];
  let current: AccountHistoryTargetEntry[] = [];
  for (const group of orderedGroups) {
    if (group.length > safeBatchSize) {
      if (current.length > 0) {
        batches.push(current);
        current = [];
      }
      for (let i = 0; i < group.length; i += safeBatchSize) {
        batches.push(group.slice(i, i + safeBatchSize));
      }
      continue;
    }
    if (current.length > 0 && current.length + group.length > safeBatchSize) {
      batches.push(current);
      current = [];
    }
    current.push(...group);
  }
  if (current.length > 0) {
    batches.push(current);
  }
  return batches;
};

export const buildAccountHistoryTargetBatches = (
  entries: AccountHistoryTargetEntry[],
  batchSize = ACCOUNT_HISTORY_TARGET_BATCH_SIZE
): AccountHistoryTargetEntry[][] => {
  const safeBatchSize = Math.max(1, Math.floor(batchSize));
  if (entries.length <= safeBatchSize) {
    return entries.length > 0 ? [entries] : [];
  }
  return packGroupedAccountHistoryBatches(groupLinkedAccountHistoryEntries(entries), safeBatchSize);
};

export interface PartitionedAccountHistoryTargetBatches {
  visibleBatches: AccountHistoryTargetEntry[][];
  backgroundBatches: AccountHistoryTargetEntry[][];
}

export const partitionAccountHistoryTargetBatches = (
  entries: AccountHistoryTargetEntry[],
  visibleRowKeys: ReadonlySet<string>,
  batchSize = ACCOUNT_HISTORY_TARGET_BATCH_SIZE
): PartitionedAccountHistoryTargetBatches => {
  if (entries.length === 0) {
    return { visibleBatches: [], backgroundBatches: [] };
  }
  if (visibleRowKeys.size === 0 || entries.length <= 1) {
    return {
      visibleBatches: buildAccountHistoryTargetBatches(entries, batchSize),
      backgroundBatches: [],
    };
  }
  const orderedGroups = groupLinkedAccountHistoryEntries(entries);
  const visibleGroups: AccountHistoryTargetEntry[][] = [];
  const backgroundGroups: AccountHistoryTargetEntry[][] = [];
  for (const group of orderedGroups) {
    if (group.some((entry) => visibleRowKeys.has(entry.rowKey))) {
      visibleGroups.push(group);
    } else {
      backgroundGroups.push(group);
    }
  }
  return {
    visibleBatches: packGroupedAccountHistoryBatches(visibleGroups, batchSize),
    backgroundBatches: packGroupedAccountHistoryBatches(backgroundGroups, batchSize),
  };
};

const readString = (value: unknown): string => {
  if (typeof value === 'string') return value.trim();
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  return '';
};

const readRowKey = (value: unknown): string => (typeof value === 'string' ? value : '');

const hasRequiredFileProvider = (target: MonitoringAccountHistoryTarget): boolean => {
  const authFile = target.auth_file_snapshot?.trim() ?? '';
  const account = target.account_snapshot?.trim() ?? '';
  const label = target.auth_label_snapshot?.trim() ?? '';
  const source = target.source?.trim() ?? '';
  const effectiveFile = authFile || (source && source !== account && source !== label ? source : '');
  return !effectiveFile || Boolean(target.auth_provider_snapshot?.trim());
};

const normalizeProvider = (value: string): string => value.trim().toLowerCase().replace(/_/g, '-');

export const buildAccountHistoryTargetEntries = (rows: AccountRow[]): AccountHistoryTargetEntry[] =>
  rows
    .map((row) => {
      const identity = resolveCredentialIdentity(row.raw);
      const accountSnapshot = identity.accountSnapshot;
      const authLabelSnapshot = identity.authLabelSnapshot;
      const authFileSnapshot = identity.physicalName || readString(row.fileName);
      const rowProvider = readString(row.provider);
      const authProviderSnapshot = identity.provider || (rowProvider === 'unknown' ? '' : rowProvider);
      const isCodex = normalizeProvider(authProviderSnapshot) === 'codex';
      const authAccountIdSnapshot = isCodex ? identity.accountId : '';
      const authProjectIdSnapshot = isCodex ? '' : readString(row.projectId);
      const authIndex = identity.authIndex || readString(row.authIndex);

      return {
        rowKey: row.selectionKey,
        target: {
          row_key: row.selectionKey,
          account_snapshot: accountSnapshot || undefined,
          auth_label_snapshot: authLabelSnapshot || undefined,
          auth_file_snapshot: authFileSnapshot || undefined,
          auth_provider_snapshot: authProviderSnapshot || undefined,
          auth_account_id_snapshot: authAccountIdSnapshot || undefined,
          auth_project_id_snapshot: authProjectIdSnapshot || undefined,
          auth_index: authIndex || undefined,
          source: authFileSnapshot || undefined,
        },
      };
    })
    .filter(
      (entry) =>
        hasRequiredFileProvider(entry.target) &&
        Boolean(
          entry.target.auth_file_snapshot ||
          entry.target.auth_index ||
          entry.target.auth_account_id_snapshot ||
          entry.target.auth_project_id_snapshot ||
          entry.target.account_snapshot ||
          entry.target.auth_label_snapshot ||
          entry.target.source
        )
    );

export const buildAccountHistoryByRowKey = (
  entries: AccountHistoryTargetEntry[],
  items: MonitoringAccountHistoryItem[],
  generatedAtMs?: number
): Map<string, MonitoringAccountHistoryItem> => {
  const result = new Map<string, MonitoringAccountHistoryItem>();
  const requestedRowKeys = new Set(entries.map((entry) => entry.rowKey));
  items.forEach((item) => {
    const rowKey = readRowKey(item.row_key);
    if (rowKey && requestedRowKeys.has(rowKey)) {
      result.set(
        rowKey,
        generatedAtMs && generatedAtMs > 0 ? { ...item, generated_at_ms: generatedAtMs } : item
      );
    }
  });
  return result;
};
