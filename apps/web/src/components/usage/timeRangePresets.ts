export type UsageVisibleTimeRange = 'today' | 'yesterday' | 'this_week' | 'this_month' | 'custom';

export type CustomQuickTimeRange = '24h' | '7d' | '30d' | '6m';

export type UsageTimeRangeBounds = {
  startMs: number;
  endMs: number;
};

export const VISIBLE_TIME_RANGES = [
  'today',
  'yesterday',
  'this_week',
  'this_month',
  'custom',
] as const;

export const CUSTOM_QUICK_TIME_RANGES = ['24h', '7d', '30d', '6m'] as const;

export const DEFAULT_VISIBLE_TIME_RANGE: UsageVisibleTimeRange = 'today';

const HOUR_MS = 60 * 60 * 1000;
const DAY_MS = 24 * HOUR_MS;

export const padTimeUnit = (value: number) => String(value).padStart(2, '0');

export const formatDateTimeLocalInput = (timestampMs: number) => {
  const date = new Date(timestampMs);
  return `${date.getFullYear()}-${padTimeUnit(date.getMonth() + 1)}-${padTimeUnit(date.getDate())}T${padTimeUnit(date.getHours())}:${padTimeUnit(date.getMinutes())}`;
};

export const parseDateTimeLocalInput = (value: string): number | null => {
  if (!value) return null;
  const timestamp = new Date(value).getTime();
  return Number.isFinite(timestamp) ? timestamp : null;
};

export const getLocalDayStartMs = (nowMs: number) => {
  const date = new Date(nowMs);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
};

export const getPreviousLocalDayStartMs = (nowMs: number) => {
  const date = new Date(getLocalDayStartMs(nowMs));
  date.setDate(date.getDate() - 1);
  return date.getTime();
};

export const getLocalWeekStartMs = (nowMs: number) => {
  const date = new Date(getLocalDayStartMs(nowMs));
  const day = date.getDay();
  const daysSinceMonday = (day + 6) % 7;
  date.setDate(date.getDate() - daysSinceMonday);
  return date.getTime();
};

export const getLocalMonthStartMs = (nowMs: number) => {
  const date = new Date(nowMs);
  return new Date(date.getFullYear(), date.getMonth(), 1, 0, 0, 0, 0).getTime();
};

/** Subtracts calendar months while clamping the day to the target month's last day. */
export const subtractCalendarMonths = (nowMs: number, months: number) => {
  const date = new Date(nowMs);
  const targetMonthIndex = date.getMonth() - months;
  const targetYear = date.getFullYear() + Math.floor(targetMonthIndex / 12);
  const targetMonth = ((targetMonthIndex % 12) + 12) % 12;
  const lastDayOfTargetMonth = new Date(targetYear, targetMonth + 1, 0).getDate();
  return new Date(
    targetYear,
    targetMonth,
    Math.min(date.getDate(), lastDayOfTargetMonth),
    date.getHours(),
    date.getMinutes(),
    date.getSeconds(),
    date.getMilliseconds()
  ).getTime();
};

export const getCustomQuickRangeBounds = (
  preset: CustomQuickTimeRange,
  nowMs: number
): UsageTimeRangeBounds => {
  switch (preset) {
    case '24h':
      return { startMs: nowMs - DAY_MS, endMs: nowMs };
    case '7d':
      return { startMs: nowMs - 7 * DAY_MS, endMs: nowMs };
    case '30d':
      return { startMs: nowMs - 30 * DAY_MS, endMs: nowMs };
    case '6m':
    default:
      return { startMs: subtractCalendarMonths(nowMs, 6), endMs: nowMs };
  }
};

export const isVisibleTimeRange = (value: unknown): value is UsageVisibleTimeRange =>
  typeof value === 'string' && (VISIBLE_TIME_RANGES as readonly string[]).includes(value);

export const isValidUsageTimeRangeBounds = (
  bounds: UsageTimeRangeBounds | null | undefined
): bounds is UsageTimeRangeBounds =>
  Boolean(
    bounds &&
      Number.isFinite(bounds.startMs) &&
      Number.isFinite(bounds.endMs) &&
      bounds.startMs < bounds.endMs
  );

export const getUsageVisibleRangeBounds = (
  range: Exclude<UsageVisibleTimeRange, 'custom'>,
  nowMs: number
): UsageTimeRangeBounds => {
  switch (range) {
    case 'yesterday': {
      const todayStartMs = getLocalDayStartMs(nowMs);
      return { startMs: getPreviousLocalDayStartMs(nowMs), endMs: todayStartMs };
    }
    case 'this_week':
      return { startMs: getLocalWeekStartMs(nowMs), endMs: nowMs };
    case 'this_month':
      return { startMs: getLocalMonthStartMs(nowMs), endMs: nowMs };
    case 'today':
    default:
      return { startMs: getLocalDayStartMs(nowMs), endMs: nowMs };
  }
};

export type LegacyCustomTimeRangeKey = '24h' | '7d' | '30d';

export const LEGACY_CUSTOM_TIME_RANGE_PRESETS: readonly LegacyCustomTimeRangeKey[] = [
  '24h',
  '7d',
  '30d',
] as const;

export const isLegacyCustomTimeRange = (value: unknown): value is LegacyCustomTimeRangeKey =>
  typeof value === 'string' &&
  (LEGACY_CUSTOM_TIME_RANGE_PRESETS as readonly string[]).includes(value);

export type LegacyUsageTimeRangeMigration = {
  timeRange: UsageVisibleTimeRange;
  customRange: UsageTimeRangeBounds | null;
};

/**
 * Migrates persisted or URL time range values from the old per-feature presets.
 * `24h`/`7d`/`30d` become `custom` with rolling bounds computed against `nowMs`;
 * legacy monitoring `14d`/`all` collapse to the default `today`.
 */
export const migrateLegacyUsageTimeRange = (
  value: unknown,
  nowMs: number
): LegacyUsageTimeRangeMigration | null => {
  if (isVisibleTimeRange(value)) {
    return { timeRange: value, customRange: null };
  }
  if (isLegacyCustomTimeRange(value)) {
    return { timeRange: 'custom', customRange: getCustomQuickRangeBounds(value, nowMs) };
  }
  if (value === '14d' || value === 'all') {
    return { timeRange: DEFAULT_VISIBLE_TIME_RANGE, customRange: null };
  }
  return null;
};

export type CustomRangeValidationError = 'required' | 'invalid' | null;

export const validateCustomRangeInputs = (
  startInput: string,
  endInput: string
): CustomRangeValidationError => {
  const startMs = parseDateTimeLocalInput(startInput);
  const endMs = parseDateTimeLocalInput(endInput);
  if (startMs === null || endMs === null) return 'required';
  if (startMs >= endMs) return 'invalid';
  return null;
};
