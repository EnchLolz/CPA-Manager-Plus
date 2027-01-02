/**
 * Generic CPA v8 plugin quota response parsing and formatting utilities.
 */

import type {
  GenericQuotaBucket,
  GenericQuotaGroup,
  GenericQuotaMetric,
  GenericQuotaState,
  GenericQuotaSubscription,
} from '@/types';
import { isRecord } from '@/utils/helpers';
import { resolveAbsoluteQuotaReset } from '@/utils/quota/formatters';
import type { GenericQuotaSourceBinding } from '@/utils/quota/credentialScope';

export interface GenericQuotaPayloadData {
  subscription: GenericQuotaSubscription | null;
  summary: GenericQuotaMetric[];
  groups: GenericQuotaGroup[];
  serverTimeOffsetMs: number | null;
}

export interface GenericQuotaParseMeta {
  hasValidSubscription: boolean;
  hasValidSummary: boolean;
  hasStablyMappableSummary: boolean;
  hasValidBuckets: boolean;
  hasStablyIdentifiableBuckets: boolean;
  hadPartialLoss: boolean;
  droppedBucketCount: number;
  droppedSummaryCount: number;
  invalidSubscription: boolean;
  unmappableSummaryCount: number;
  unidentifiableBucketCount: number;
  ambiguousBucketCount: number;
  ambiguousSummaryCount: number;
  invalidResetTimeCount: number;
}

export type GenericQuotaParseResult =
  | {
      ok: true;
      data: GenericQuotaPayloadData;
      meta: GenericQuotaParseMeta;
      pluginId?: string;
      provider?: string;
    }
  | {
      ok: false;
      error: string;
      data: GenericQuotaPayloadData;
      meta: GenericQuotaParseMeta;
      pluginId?: string;
      provider?: string;
    };

export interface ParseGenericQuotaOptions {
  pluginId?: string;
  provider?: string;
  nowMs?: number;
}

export const isValidGenericQuotaFraction = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value >= 0 && value <= 1;

const ISO_CURRENCY_PATTERN = /^[A-Z]{3}$/;

const readTrimmedString = (value: unknown): string => {
  if (typeof value !== 'string') return '';
  return value.trim();
};

export const MAX_QUOTA_DESCRIPTION_LENGTH = 256;

export const sanitizeQuotaDescription = (value: unknown): string | undefined => {
  if (typeof value !== 'string') return undefined;
  let result = '';
  let count = 0;
  for (const ch of value) {
    const code = ch.codePointAt(0) ?? 0;
    let normalized = ch;
    if (code === 0x09 || code === 0x0a || code === 0x0d) {
      normalized = ' ';
    } else if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
      continue;
    } else if (code >= 0xd800 && code <= 0xdfff) {
      normalized = '\uFFFD';
    }
    if (count === 0 && normalized.trim() === '') {
      continue;
    }
    if (count >= MAX_QUOTA_DESCRIPTION_LENGTH) {
      break;
    }
    result += normalized;
    count += 1;
  }
  const trimmed = result.trim();
  return trimmed || undefined;
};

const readFiniteNumber = (value: unknown): number | null => {
  if (typeof value === 'number') {
    return Number.isFinite(value) ? value : null;
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (!trimmed) return null;
    const parsed = Number(trimmed);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
};

export const adjustQuotaResetAtMs = (
  resetAtMs: number | null,
  serverTimeOffsetMs?: number | null
): number | null => {
  if (resetAtMs === null || !Number.isFinite(resetAtMs) || resetAtMs <= 0) {
    return null;
  }
  if (
    typeof serverTimeOffsetMs !== 'number' ||
    !Number.isFinite(serverTimeOffsetMs) ||
    serverTimeOffsetMs === 0
  ) {
    return resetAtMs;
  }
  const adjusted = resetAtMs - serverTimeOffsetMs;
  return Number.isFinite(adjusted) && adjusted > 0 ? adjusted : resetAtMs;
};
export const encodeGenericQuotaIdentitySegment = (
  value: string,
  fallback: string,
  options?: { explicitId?: boolean }
): string => {
  const trimmed = value.trim();
  if (!trimmed) return fallback;
  const encoded = encodeURIComponent(trimmed);
  return options?.explicitId ? `id=${encoded}` : encoded;
};

export const decodeGenericQuotaIdentitySegment = (segment: string): string => {
  const stripped = segment.replace(/#\d+$/, '');
  const raw = stripped.startsWith('id=') ? stripped.slice(3) : stripped;
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
};

export const assignOrderIndependentGenericQuotaKeys = <T>(
  items: readonly T[],
  getBaseKey: (item: T) => string,
  getDiscriminator: (item: T) => string
): string[] => {
  const groups = new Map<string, Array<{ index: number; discriminator: string }>>();
  items.forEach((item, index) => {
    const baseKey = getBaseKey(item);
    const entry = { index, discriminator: getDiscriminator(item) };
    const existing = groups.get(baseKey);
    if (existing) {
      existing.push(entry);
    } else {
      groups.set(baseKey, [entry]);
    }
  });

  const keys = new Array<string>(items.length);
  groups.forEach((entries, baseKey) => {
    if (entries.length === 1) {
      keys[entries[0].index] = baseKey;
      return;
    }
    const sorted = [...entries].sort((left, right) => {
      if (left.discriminator < right.discriminator) return -1;
      if (left.discriminator > right.discriminator) return 1;
      return left.index - right.index;
    });
    sorted.forEach((entry, rank) => {
      keys[entry.index] = rank === 0 ? baseKey : `${baseKey}#${rank + 1}`;
    });
  });
  return keys;
};

export const resolveGenericQuotaPlanType = (
  subscription?: GenericQuotaSubscription | null
): string | null => {
  if (!subscription) return null;
  const candidates = [subscription.tierName, subscription.plan, subscription.tierId];
  for (const candidate of candidates) {
    const trimmed = readTrimmedString(candidate);
    if (trimmed) return trimmed;
  }
  return null;
};

const parseGenericQuotaSubscription = (
  raw: unknown
): { subscription: GenericQuotaSubscription | null; invalid: boolean } => {
  if (raw === undefined || raw === null) {
    return { subscription: null, invalid: false };
  }
  if (!isRecord(raw)) {
    return { subscription: null, invalid: true };
  }
  const plan = readTrimmedString(raw.plan) || null;
  const tierName = readTrimmedString(raw.tierName ?? raw.tier_name) || null;
  const tierId = readTrimmedString(raw.tierId ?? raw.tier_id) || null;
  if (!plan && !tierName && !tierId) {
    const hasInvalidField =
      (raw.plan !== undefined && raw.plan !== null && typeof raw.plan !== 'string') ||
      (raw.tierName !== undefined && raw.tierName !== null && typeof raw.tierName !== 'string') ||
      (raw.tier_name !== undefined && raw.tier_name !== null && typeof raw.tier_name !== 'string') ||
      (raw.tierId !== undefined && raw.tierId !== null && typeof raw.tierId !== 'string') ||
      (raw.tier_id !== undefined && raw.tier_id !== null && typeof raw.tier_id !== 'string');
    return { subscription: null, invalid: hasInvalidField };
  }
  return {
    subscription: {
      plan,
      tierName,
      tierId,
    },
    invalid: false,
  };
};

const parseGenericQuotaSummary = (
  raw: unknown
): {
  metrics: GenericQuotaMetric[];
  droppedCount: number;
  unmappableCount: number;
} => {
  if (raw === undefined || raw === null) {
    return { metrics: [], droppedCount: 0, unmappableCount: 0 };
  }
  if (!Array.isArray(raw)) {
    return { metrics: [], droppedCount: 1, unmappableCount: 0 };
  }
  const metrics: GenericQuotaMetric[] = [];
  let droppedCount = 0;
  let unmappableCount = 0;
  raw.forEach((entry) => {
    if (!isRecord(entry)) {
      droppedCount += 1;
      return;
    }
    const value = readFiniteNumber(entry.value);
    if (value === null) {
      droppedCount += 1;
      return;
    }

    const rawKey = readTrimmedString(entry.key);
    const rawLabel = readTrimmedString(entry.label);
    const key = rawKey || rawLabel;
    const label = rawLabel || rawKey;
    if (!key || !label) {
      droppedCount += 1;
      return;
    }

    const unit = readTrimmedString(entry.unit);
    const format = readTrimmedString(entry.format).toLowerCase();
    const currency = readTrimmedString(entry.currency).toUpperCase();

    const metric: GenericQuotaMetric = {
      key,
      label,
      value,
    };
    if (!rawKey) {
      metric.stableIdentity = false;
      unmappableCount += 1;
    }
    if (unit) metric.unit = unit;
    if (format) metric.format = format;
    if (currency) metric.currency = currency;
    metrics.push(metric);
  });
  return { metrics, droppedCount, unmappableCount };
};

const parseGenericQuotaGroups = (
  raw: unknown
): {
  groups: GenericQuotaGroup[];
  droppedCount: number;
  unidentifiableCount: number;
  invalidResetTimeCount: number;
} => {
  if (raw === undefined || raw === null) {
    return { groups: [], droppedCount: 0, unidentifiableCount: 0, invalidResetTimeCount: 0 };
  }
  if (!Array.isArray(raw)) {
    return { groups: [], droppedCount: 1, unidentifiableCount: 0, invalidResetTimeCount: 0 };
  }
  const groups: GenericQuotaGroup[] = [];
  let droppedCount = 0;
  let unidentifiableCount = 0;
  let invalidResetTimeCount = 0;

  raw.forEach((groupEntry) => {
    if (!isRecord(groupEntry)) {
      droppedCount += 1;
      return;
    }
    const groupId = readTrimmedString(groupEntry.id ?? groupEntry.groupId ?? groupEntry.group_id);
    const displayName = readTrimmedString(groupEntry.displayName ?? groupEntry.display_name);
    if (
      groupEntry.buckets !== undefined &&
      groupEntry.buckets !== null &&
      !Array.isArray(groupEntry.buckets)
    ) {
      droppedCount += 1;
      return;
    }
    const rawBuckets = Array.isArray(groupEntry.buckets) ? groupEntry.buckets : [];
    const buckets: GenericQuotaBucket[] = [];

    rawBuckets.forEach((bucketEntry) => {
      if (!isRecord(bucketEntry)) {
        droppedCount += 1;
        return;
      }
      const rawFraction = readFiniteNumber(
        bucketEntry.remainingFraction ?? bucketEntry.remaining_fraction
      );
      if (!isValidGenericQuotaFraction(rawFraction)) {
        droppedCount += 1;
        return;
      }
      const normalizedFraction = rawFraction === 0 ? 0 : rawFraction;
      const bucketId = readTrimmedString(
        bucketEntry.id ?? bucketEntry.bucketId ?? bucketEntry.bucket_id
      );
      const windowLabel = readTrimmedString(bucketEntry.window);
      const resetTime = readTrimmedString(bucketEntry.resetTime ?? bucketEntry.reset_time);
      const description = readTrimmedString(bucketEntry.description);

      const bucket: GenericQuotaBucket = {
        window: windowLabel,
        remainingFraction: normalizedFraction,
      };
      if (!bucketId && !windowLabel) {
        bucket.stableIdentity = false;
        unidentifiableCount += 1;
      }
      if (bucketId) bucket.id = bucketId;
      if (resetTime) {
        bucket.resetTime = resetTime;
        const resolvedReset = resolveAbsoluteQuotaReset(resetTime);
        if (resolvedReset.resetAtMs === null) {
          invalidResetTimeCount += 1;
        }
      }
      if (description) bucket.description = description;
      buckets.push(bucket);
    });

    if (buckets.length > 0) {
      const group: GenericQuotaGroup = {
        displayName,
        buckets,
      };
      if (groupId) group.id = groupId;
      groups.push(group);
    }
  });
  return { groups, droppedCount, unidentifiableCount, invalidResetTimeCount };
};

export const buildGenericQuotaBucketBaseKey = (
  group: Pick<GenericQuotaGroup, 'id' | 'displayName'>,
  bucket: Pick<GenericQuotaBucket, 'id' | 'window'>
): string => {
  const groupId = group.id?.trim() ?? '';
  const groupDisplayName = group.displayName.trim();
  const groupSegment = encodeGenericQuotaIdentitySegment(
    groupId || groupDisplayName,
    'default',
    { explicitId: Boolean(groupId) }
  );
  const bucketId = bucket.id?.trim() ?? '';
  const bucketWindow = bucket.window.trim();
  const bucketSegment = encodeGenericQuotaIdentitySegment(
    bucketId || bucketWindow,
    'default',
    { explicitId: Boolean(bucketId) }
  );
  return `generic:bucket:${groupSegment}:${bucketSegment}`;
};

export const buildGenericQuotaSummaryBaseKey = (
  metric: Pick<GenericQuotaMetric, 'key' | 'label'>
): string => {
  const metricKeySegment = encodeGenericQuotaIdentitySegment(
    metric.key || metric.label,
    'default'
  );
  return `generic:summary:${metricKeySegment}`;
};

const EMPTY_DATA: GenericQuotaPayloadData = {
  subscription: null,
  summary: [],
  groups: [],
  serverTimeOffsetMs: null,
};

const EMPTY_META: GenericQuotaParseMeta = {
  hasValidSubscription: false,
  hasValidSummary: false,
  hasStablyMappableSummary: false,
  hasValidBuckets: false,
  hasStablyIdentifiableBuckets: false,
  hadPartialLoss: false,
  droppedBucketCount: 0,
  droppedSummaryCount: 0,
  invalidSubscription: false,
  unmappableSummaryCount: 0,
  unidentifiableBucketCount: 0,
  ambiguousBucketCount: 0,
  ambiguousSummaryCount: 0,
  invalidResetTimeCount: 0,
};

export const parseGenericQuotaResponse = (
  raw: unknown,
  options: ParseGenericQuotaOptions = {}
): GenericQuotaParseResult => {
  if (!isRecord(raw)) {
    return {
      ok: false,
      error: 'Invalid quota response payload',
      data: { ...EMPTY_DATA },
      meta: { ...EMPTY_META, hadPartialLoss: true },
      pluginId: options.pluginId,
      provider: options.provider,
    };
  }

  const parsedSub = parseGenericQuotaSubscription(raw.subscription);
  const parsedSummary = parseGenericQuotaSummary(raw.summary);
  const parsedGroups = parseGenericQuotaGroups(raw.groups);
  const serverTimeOffsetMs = readFiniteNumber(
    raw.serverTimeOffsetMs ?? raw.server_time_offset_ms
  );

  const subscription = parsedSub.subscription;
  const summary = parsedSummary.metrics;
  const groups = parsedGroups.groups;

  const bucketBaseKeyCounts = new Map<string, number>();
  groups.forEach((group) => {
    group.buckets.forEach((bucket) => {
      if (bucket.stableIdentity === false) return;
      const baseKey = buildGenericQuotaBucketBaseKey(group, bucket);
      bucketBaseKeyCounts.set(baseKey, (bucketBaseKeyCounts.get(baseKey) ?? 0) + 1);
    });
  });
  let ambiguousBucketCount = 0;
  let stablyIdentifiableBucketCount = 0;
  groups.forEach((group) => {
    group.buckets.forEach((bucket) => {
      if (bucket.stableIdentity === false) return;
      const baseKey = buildGenericQuotaBucketBaseKey(group, bucket);
      if ((bucketBaseKeyCounts.get(baseKey) ?? 0) > 1) {
        ambiguousBucketCount += 1;
      } else {
        stablyIdentifiableBucketCount += 1;
      }
    });
  });

  const summaryBaseKeyCounts = new Map<string, number>();
  summary.forEach((metric) => {
    if (metric.stableIdentity === false) return;
    const baseKey = buildGenericQuotaSummaryBaseKey(metric);
    summaryBaseKeyCounts.set(baseKey, (summaryBaseKeyCounts.get(baseKey) ?? 0) + 1);
  });
  let ambiguousSummaryCount = 0;
  let stablyMappableSummaryCount = 0;
  summary.forEach((metric) => {
    if (metric.stableIdentity === false) return;
    const baseKey = buildGenericQuotaSummaryBaseKey(metric);
    if ((summaryBaseKeyCounts.get(baseKey) ?? 0) > 1) {
      ambiguousSummaryCount += 1;
    } else {
      stablyMappableSummaryCount += 1;
    }
  });

  const hasValidBuckets = groups.some((group) => group.buckets.length > 0);
  const hasValidSummary = summary.length > 0;
  const hasValidSubscription = subscription !== null;
  const hadPartialLoss =
    parsedGroups.droppedCount > 0 ||
    parsedSummary.droppedCount > 0 ||
    parsedSub.invalid ||
    parsedGroups.unidentifiableCount > 0 ||
    parsedGroups.invalidResetTimeCount > 0 ||
    ambiguousBucketCount > 0 ||
    ambiguousSummaryCount > 0;

  const meta: GenericQuotaParseMeta = {
    hasValidSubscription,
    hasValidSummary,
    hasStablyMappableSummary: stablyMappableSummaryCount > 0,
    hasValidBuckets,
    hasStablyIdentifiableBuckets: stablyIdentifiableBucketCount > 0,
    hadPartialLoss,
    droppedBucketCount: parsedGroups.droppedCount,
    droppedSummaryCount: parsedSummary.droppedCount,
    invalidSubscription: parsedSub.invalid,
    unmappableSummaryCount: parsedSummary.unmappableCount,
    unidentifiableBucketCount: parsedGroups.unidentifiableCount,
    ambiguousBucketCount,
    ambiguousSummaryCount,
    invalidResetTimeCount: parsedGroups.invalidResetTimeCount,
  };

  const data: GenericQuotaPayloadData = {
    subscription,
    summary,
    groups,
    serverTimeOffsetMs,
  };

  const hasUsableSection = hasValidBuckets || hasValidSummary || hasValidSubscription;

  if (!hasUsableSection) {
    return {
      ok: false,
      error: hadPartialLoss ? 'Invalid quota response payload' : 'Empty quota response',
      data,
      meta,
      pluginId: options.pluginId,
      provider: options.provider,
    };
  }

  return {
    ok: true,
    data,
    meta,
    pluginId: options.pluginId,
    provider: options.provider,
  };
};

const groupIdentityKey = (group: Pick<GenericQuotaGroup, 'id' | 'displayName'>): string =>
  `${group.id?.trim() ? `id:${group.id.trim()}` : ''}\u0000${group.displayName.trim()}`;

export const normalizeRetainedGenericQuotaGroups = (
  groups: GenericQuotaGroup[],
  fallbackObservedAtMs: number | undefined,
  fallbackServerTimeOffsetMs: number | null | undefined
): GenericQuotaGroup[] =>
  groups
    .map((group) => ({
      ...group,
      buckets: group.buckets
        .filter((bucket) => isValidGenericQuotaFraction(bucket.remainingFraction))
        .map((bucket) => ({
          ...bucket,
          ...(bucket.observedAtMs !== undefined
            ? { observedAtMs: bucket.observedAtMs }
            : fallbackObservedAtMs !== undefined
              ? { observedAtMs: fallbackObservedAtMs }
              : {}),
          serverTimeOffsetMs:
            bucket.serverTimeOffsetMs !== undefined
              ? bucket.serverTimeOffsetMs
              : (fallbackServerTimeOffsetMs ?? null),
        })),
    }))
    .filter((group) => group.buckets.length > 0);

export const normalizeRetainedGenericQuotaSummary = (
  summary: GenericQuotaMetric[],
  fallbackObservedAtMs: number | undefined
): GenericQuotaMetric[] =>
  summary.map((metric) => ({
    ...metric,
    ...(metric.observedAtMs !== undefined
      ? { observedAtMs: metric.observedAtMs }
      : fallbackObservedAtMs !== undefined
        ? { observedAtMs: fallbackObservedAtMs }
        : {}),
  }));

export const mergeGenericQuotaObservation = ({
  previousState,
  binding,
  parseResult,
  observedAtMs,
}: {
  previousState: GenericQuotaState | undefined;
  binding: GenericQuotaSourceBinding;
  parseResult: Extract<GenericQuotaParseResult, { ok: true }>;
  observedAtMs: number;
}): GenericQuotaState => {
  const { data, meta } = parseResult;
  const normalizedObservedAtMs = Math.trunc(observedAtMs);
  const normalizedPreviousGroups = previousState
    ? normalizeRetainedGenericQuotaGroups(
        previousState.groups,
        previousState.fetchedAtMs,
        previousState.serverTimeOffsetMs
      )
    : [];
  const normalizedPreviousSummary = previousState
    ? normalizeRetainedGenericQuotaSummary(previousState.summary, previousState.fetchedAtMs)
    : [];

  const subscription =
    data.subscription !== null ? data.subscription : (previousState?.subscription ?? null);
  const subscriptionObservedAtMs =
    data.subscription !== null ? normalizedObservedAtMs : previousState?.subscriptionObservedAtMs;

  // Always stamp newly observed buckets with explicit observedAtMs and explicit serverTimeOffsetMs
  // (including null) so subsequent responses cannot shift an earlier bucket's reset boundary.
  const stampedNewGroups: GenericQuotaGroup[] = data.groups.map((group) => ({
    ...group,
    buckets: group.buckets.map((bucket) => ({
      ...bucket,
      observedAtMs: normalizedObservedAtMs,
      serverTimeOffsetMs: data.serverTimeOffsetMs,
    })),
  }));

  const newBucketKeyCounts = new Map<string, number>();
  stampedNewGroups.forEach((group) => {
    group.buckets.forEach((bucket) => {
      if (bucket.stableIdentity === false) return;
      const key = buildGenericQuotaBucketBaseKey(group, bucket);
      newBucketKeyCounts.set(key, (newBucketKeyCounts.get(key) ?? 0) + 1);
    });
  });

  // Merge groups: keep newly observed buckets, and retain unreported unambiguous buckets
  // from the same trusted source with their original observation timestamp & explicit offset.
  let mergedGroups: GenericQuotaGroup[];
  if (stampedNewGroups.length === 0) {
    mergedGroups = normalizedPreviousGroups;
  } else if (normalizedPreviousGroups.length === 0) {
    mergedGroups = stampedNewGroups;
  } else {
    const prevBaseKeyCounts = new Map<string, number>();
    normalizedPreviousGroups.forEach((group) => {
      group.buckets.forEach((bucket) => {
        if (bucket.stableIdentity === false) return;
        const key = buildGenericQuotaBucketBaseKey(group, bucket);
        prevBaseKeyCounts.set(key, (prevBaseKeyCounts.get(key) ?? 0) + 1);
      });
    });

    const groupsByKey = new Map<string, GenericQuotaGroup>();
    const orderedGroups: GenericQuotaGroup[] = [];
    stampedNewGroups.forEach((group) => {
      const cloned: GenericQuotaGroup = { ...group, buckets: [...group.buckets] };
      groupsByKey.set(groupIdentityKey(cloned), cloned);
      orderedGroups.push(cloned);
    });

    normalizedPreviousGroups.forEach((prevGroup) => {
      const retainedBuckets = prevGroup.buckets.filter((bucket) => {
        if (bucket.stableIdentity === false) return false;
        const baseKey = buildGenericQuotaBucketBaseKey(prevGroup, bucket);
        if ((prevBaseKeyCounts.get(baseKey) ?? 0) > 1) return false;
        return !newBucketKeyCounts.has(baseKey);
      });
      if (retainedBuckets.length === 0) return;

      const gKey = groupIdentityKey(prevGroup);
      const existing = groupsByKey.get(gKey);
      if (existing) {
        existing.buckets.push(...retainedBuckets);
      } else {
        const retainedGroup: GenericQuotaGroup = {
          displayName: prevGroup.displayName,
          ...(prevGroup.id ? { id: prevGroup.id } : {}),
          buckets: retainedBuckets,
        };
        groupsByKey.set(gKey, retainedGroup);
        orderedGroups.push(retainedGroup);
      }
    });
    mergedGroups = orderedGroups;
  }

  // Merge summary metrics similarly: keep newly observed metrics, retain unreported stable metrics
  // with their original observation timestamp.
  const stampedNewSummary: GenericQuotaMetric[] = data.summary.map((metric) => ({
    ...metric,
    observedAtMs: normalizedObservedAtMs,
  }));
  const newSummaryKeyCounts = new Map<string, number>();
  stampedNewSummary.forEach((metric) => {
    if (metric.stableIdentity === false) return;
    const key = buildGenericQuotaSummaryBaseKey(metric);
    newSummaryKeyCounts.set(key, (newSummaryKeyCounts.get(key) ?? 0) + 1);
  });

  let mergedSummary: GenericQuotaMetric[];
  if (stampedNewSummary.length === 0) {
    mergedSummary = normalizedPreviousSummary;
  } else if (normalizedPreviousSummary.length === 0) {
    mergedSummary = stampedNewSummary;
  } else {
    const prevSummaryCounts = new Map<string, number>();
    normalizedPreviousSummary.forEach((metric) => {
      if (metric.stableIdentity === false) return;
      const key = buildGenericQuotaSummaryBaseKey(metric);
      prevSummaryCounts.set(key, (prevSummaryCounts.get(key) ?? 0) + 1);
    });
    const retainedSummary = normalizedPreviousSummary.filter((metric) => {
      if (metric.stableIdentity === false) return false;
      const baseKey = buildGenericQuotaSummaryBaseKey(metric);
      if ((prevSummaryCounts.get(baseKey) ?? 0) > 1) return false;
      return !newSummaryKeyCounts.has(baseKey);
    });
    mergedSummary = [...stampedNewSummary, ...retainedSummary];
  }

  // Track exact membership of stably identifiable, unambiguous windows newly observed in THIS
  // response. Retained old windows are never included here, preventing legacy timestamp promotion
  // and same-millisecond clock-tick leakage into persisted snapshots.
  const latestPersistableWindowKeys: string[] = [];
  newBucketKeyCounts.forEach((count, key) => {
    if (count === 1) latestPersistableWindowKeys.push(key);
  });
  newSummaryKeyCounts.forEach((count, key) => {
    if (count === 1) latestPersistableWindowKeys.push(key);
  });

  const hasNewQuotaValues = meta.hasValidBuckets || meta.hasStablyMappableSummary;
  const hasPersistableNewWindows = latestPersistableWindowKeys.length > 0;
  const fetchedAtMs = hasNewQuotaValues ? normalizedObservedAtMs : previousState?.fetchedAtMs;
  const partialLossCount =
    meta.droppedBucketCount +
    meta.droppedSummaryCount +
    (meta.invalidSubscription ? 1 : 0) +
    meta.unidentifiableBucketCount +
    meta.invalidResetTimeCount +
    meta.ambiguousBucketCount +
    meta.ambiguousSummaryCount;

  return {
    authFileKey: binding.authFileKey,
    authFileName: binding.authFileName,
    authIndex: binding.authIndex,
    authFileIdentityVerified: binding.authFileIdentityVerified,
    status: 'success',
    pluginId: binding.pluginId,
    provider: binding.provider,
    credentialProvider: binding.credentialProvider,
    ...(binding.pluginInstanceRevision
      ? { pluginInstanceRevision: binding.pluginInstanceRevision }
      : {}),
    subscription,
    ...(subscriptionObservedAtMs !== undefined ? { subscriptionObservedAtMs } : {}),
    summary: mergedSummary,
    groups: mergedGroups,
    serverTimeOffsetMs: data.serverTimeOffsetMs,
    quotaInventoryObserved: false,
    ...(fetchedAtMs !== undefined ? { fetchedAtMs } : {}),
    lastObservationAtMs: normalizedObservedAtMs,
    latestPersistableObservationAtMs: hasPersistableNewWindows ? normalizedObservedAtMs : null,
    latestPersistableWindowKeys,
    hasPartialParseLoss: meta.hadPartialLoss,
    partialLossCount,
  };
};

export const encodeGenericQuotaMetricUnit = (
  metric: Pick<GenericQuotaMetric, 'unit' | 'format' | 'currency'>
): string | undefined => {
  const format = readTrimmedString(metric.format).toLowerCase();
  const currency = readTrimmedString(metric.currency).toUpperCase();
  if ((format === 'currency' || !format) && ISO_CURRENCY_PATTERN.test(currency)) {
    return `currency:${currency}`;
  }
  const unit = readTrimmedString(metric.unit);
  return unit || undefined;
};

export const formatGenericQuotaMetricValue = (
  metric: Pick<GenericQuotaMetric, 'value' | 'unit' | 'format' | 'currency'>,
  locale?: string
): string => {
  if (typeof metric.value !== 'number' || !Number.isFinite(metric.value)) {
    return '-';
  }

  const format = readTrimmedString(metric.format).toLowerCase();
  const currency = readTrimmedString(metric.currency).toUpperCase();
  const resolvedLocale = locale?.trim() || undefined;

  if ((format === 'currency' || !format) && ISO_CURRENCY_PATTERN.test(currency)) {
    try {
      return new Intl.NumberFormat(resolvedLocale, {
        style: 'currency',
        currency,
        maximumFractionDigits: 2,
      }).format(metric.value);
    } catch {
      return `${currency} ${metric.value.toFixed(2)}`;
    }
  }

  let formattedNumber: string;
  try {
    formattedNumber = new Intl.NumberFormat(resolvedLocale, {
      maximumFractionDigits: 2,
    }).format(metric.value);
  } catch {
    formattedNumber = String(metric.value);
  }

  const unit = readTrimmedString(metric.unit);
  return unit ? `${formattedNumber} ${unit}` : formattedNumber;
};

export const formatSnapshotMetricAmountLabel = (
  usedValue: number | undefined,
  limitValue: number | undefined,
  quotaUnit: string | undefined,
  locale?: string
): string | undefined => {
  const hasUsed = typeof usedValue === 'number' && Number.isFinite(usedValue);
  if (!hasUsed) return undefined;

  const hasLimit = typeof limitValue === 'number' && Number.isFinite(limitValue);
  const trimmedUnit = readTrimmedString(quotaUnit);

  if (hasLimit) {
    return `${usedValue} / ${limitValue}${trimmedUnit ? ` ${trimmedUnit}` : ''}`;
  }

  if (trimmedUnit.toLowerCase().startsWith('currency:')) {
    const currencyCode = trimmedUnit.slice('currency:'.length).trim().toUpperCase();
    return formatGenericQuotaMetricValue(
      {
        value: usedValue,
        format: 'currency',
        currency: currencyCode,
      },
      locale
    );
  }

  return formatGenericQuotaMetricValue(
    {
      value: usedValue,
      format: 'number',
      unit: trimmedUnit || undefined,
    },
    locale
  );
};
