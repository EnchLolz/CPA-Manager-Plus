/**
 * Generic CPA v8 plugin quota response parsing and formatting utilities.
 */

import type {
  GenericQuotaBucket,
  GenericQuotaGroup,
  GenericQuotaMetric,
  GenericQuotaSubscription,
} from '@/types';
import { isRecord } from '@/utils/helpers';

export interface GenericQuotaPayloadData {
  subscription: GenericQuotaSubscription | null;
  summary: GenericQuotaMetric[];
  groups: GenericQuotaGroup[];
  serverTimeOffsetMs: number | null;
}

export type GenericQuotaParseResult =
  | {
      ok: true;
      data: GenericQuotaPayloadData;
      pluginId?: string;
      provider?: string;
    }
  | {
      ok: false;
      error: string;
      data: GenericQuotaPayloadData;
      pluginId?: string;
      provider?: string;
    };

export interface ParseGenericQuotaOptions {
  pluginId?: string;
  provider?: string;
  nowMs?: number;
}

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

const parseGenericQuotaSubscription = (raw: unknown): GenericQuotaSubscription | null => {
  if (!isRecord(raw)) return null;
  const plan = readTrimmedString(raw.plan) || null;
  const tierName = readTrimmedString(raw.tierName ?? raw.tier_name) || null;
  const tierId = readTrimmedString(raw.tierId ?? raw.tier_id) || null;
  if (!plan && !tierName && !tierId) return null;
  return {
    plan,
    tierName,
    tierId,
  };
};

const parseGenericQuotaSummary = (raw: unknown): GenericQuotaMetric[] => {
  if (!Array.isArray(raw)) return [];
  const metrics: GenericQuotaMetric[] = [];
  raw.forEach((entry) => {
    if (!isRecord(entry)) return;
    const value = readFiniteNumber(entry.value);
    if (value === null) return;

    const rawKey = readTrimmedString(entry.key);
    const rawLabel = readTrimmedString(entry.label);
    const key = rawKey || rawLabel;
    const label = rawLabel || rawKey;
    if (!key || !label) return;

    const unit = readTrimmedString(entry.unit);
    const format = readTrimmedString(entry.format).toLowerCase();
    const currency = readTrimmedString(entry.currency).toUpperCase();

    const metric: GenericQuotaMetric = {
      key,
      label,
      value,
    };
    if (unit) metric.unit = unit;
    if (format) metric.format = format;
    if (currency) metric.currency = currency;
    metrics.push(metric);
  });
  return metrics;
};

const parseGenericQuotaGroups = (raw: unknown): GenericQuotaGroup[] => {
  if (!Array.isArray(raw)) return [];
  const groups: GenericQuotaGroup[] = [];
  raw.forEach((groupEntry) => {
    if (!isRecord(groupEntry)) return;
    const groupId = readTrimmedString(groupEntry.id ?? groupEntry.groupId ?? groupEntry.group_id);
    const displayName = readTrimmedString(groupEntry.displayName ?? groupEntry.display_name);
    const rawBuckets = Array.isArray(groupEntry.buckets) ? groupEntry.buckets : [];
    const buckets: GenericQuotaBucket[] = [];

    rawBuckets.forEach((bucketEntry) => {
      if (!isRecord(bucketEntry)) return;
      const rawFraction = readFiniteNumber(
        bucketEntry.remainingFraction ?? bucketEntry.remaining_fraction
      );
      if (rawFraction === null) return;
      const bucketId = readTrimmedString(
        bucketEntry.id ?? bucketEntry.bucketId ?? bucketEntry.bucket_id
      );
      const windowLabel = readTrimmedString(bucketEntry.window);
      const resetTime = readTrimmedString(bucketEntry.resetTime ?? bucketEntry.reset_time);
      const description = readTrimmedString(bucketEntry.description);

      const bucket: GenericQuotaBucket = {
        window: windowLabel,
        remainingFraction: Math.max(0, Math.min(1, rawFraction)),
      };
      if (bucketId) bucket.id = bucketId;
      if (resetTime) bucket.resetTime = resetTime;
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
  return groups;
};

const EMPTY_DATA: GenericQuotaPayloadData = {
  subscription: null,
  summary: [],
  groups: [],
  serverTimeOffsetMs: null,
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
      pluginId: options.pluginId,
      provider: options.provider,
    };
  }

  const subscription = parseGenericQuotaSubscription(raw.subscription);
  const summary = parseGenericQuotaSummary(raw.summary);
  const groups = parseGenericQuotaGroups(raw.groups);
  const serverTimeOffsetMs = readFiniteNumber(
    raw.serverTimeOffsetMs ?? raw.server_time_offset_ms
  );

  const data: GenericQuotaPayloadData = {
    subscription,
    summary,
    groups,
    serverTimeOffsetMs,
  };

  const hasUsableSection =
    groups.some((group) => group.buckets.length > 0) ||
    summary.length > 0 ||
    subscription !== null;

  if (!hasUsableSection) {
    return {
      ok: false,
      error: 'Empty quota response',
      data,
      pluginId: options.pluginId,
      provider: options.provider,
    };
  }

  return {
    ok: true,
    data,
    pluginId: options.pluginId,
    provider: options.provider,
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
