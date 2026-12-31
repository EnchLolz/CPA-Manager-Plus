import { describe, expect, it } from 'vitest';
import { getRangeBounds, shouldUseHourlyTimeline } from './range';

describe('monitoring range', () => {
  it('uses the previous local calendar day for yesterday', () => {
    const nowMs = new Date(2026, 7, 28, 15, 30, 0, 0).getTime();

    expect(getRangeBounds('yesterday', nowMs)).toEqual({
      startMs: new Date(2026, 7, 27, 0, 0, 0, 0).getTime(),
      endMs: new Date(2026, 7, 28, 0, 0, 0, 0).getTime(),
    });
  });

  it('uses local day starts for today, this_week (including Sunday), and this_month', () => {
    const nowMs = new Date(2026, 7, 30, 15, 30, 0, 0).getTime(); // Sunday, Aug 30 2026
    const todayStartMs = new Date(2026, 7, 30, 0, 0, 0, 0).getTime();

    expect(getRangeBounds('today', nowMs)).toEqual({ startMs: todayStartMs, endMs: nowMs });
    expect(getRangeBounds('this_week', nowMs)).toEqual({
      startMs: new Date(2026, 7, 24, 0, 0, 0, 0).getTime(),
      endMs: nowMs,
    });
    expect(getRangeBounds('this_month', nowMs)).toEqual({
      startMs: new Date(2026, 7, 1, 0, 0, 0, 0).getTime(),
      endMs: nowMs,
    });
  });

  it('returns null for invalid custom ranges and validates valid ones', () => {
    const nowMs = new Date(2026, 7, 28, 15, 30, 0, 0).getTime();
    expect(getRangeBounds('custom', nowMs, null)).toBeNull();
    expect(
      getRangeBounds('custom', nowMs, { startMs: nowMs, endMs: nowMs })
    ).toBeNull();
    expect(
      getRangeBounds('custom', nowMs, { startMs: nowMs - 1000, endMs: nowMs })
    ).toEqual({ startMs: nowMs - 1000, endMs: nowMs });
  });

  it('uses an hourly timeline for today and yesterday', () => {
    expect(shouldUseHourlyTimeline('today')).toBe(true);
    expect(shouldUseHourlyTimeline('yesterday')).toBe(true);
    expect(shouldUseHourlyTimeline('this_week')).toBe(false);
    expect(shouldUseHourlyTimeline('this_month')).toBe(false);
  });

  it('uses an hourly timeline for same-day or <=24h custom ranges only', () => {
    const startMs = new Date(2026, 7, 27, 22, 0, 0, 0).getTime();
    const endMs = new Date(2026, 7, 28, 10, 0, 0, 0).getTime();
    expect(shouldUseHourlyTimeline('custom', { startMs, endMs })).toBe(true);

    const longEndMs = new Date(2026, 7, 29, 10, 0, 0, 0).getTime();
    expect(shouldUseHourlyTimeline('custom', { startMs, endMs: longEndMs })).toBe(false);
    expect(shouldUseHourlyTimeline('custom', null)).toBe(false);
  });
});
