import { describe, expect, it } from 'vitest';
import { estimateWindowUsage } from './estimateWindowUsage';

describe('estimateWindowUsage', () => {
  it('projects request, token and cost totals from provider quota progress', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 1,
        current: { requests: 2, tokens: 6_400, cost: 0.02 },
      })
    ).toEqual({ requests: 200, tokens: 640_000, cost: 2, basis: 'quota' });
  });

  it('rounds dynamic projections while preserving current actual minimums', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 7,
        current: { requests: 1, tokens: 6_400, cost: 0.06 },
      })
    ).toEqual({ requests: 14, tokens: 91_429, cost: 0.86, basis: 'quota' });
  });

  it('returns current actual metrics when the provider quota is fully used', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 100,
        current: { requests: 12, tokens: 34_500, cost: 1.23 },
      })
    ).toEqual({ requests: 12, tokens: 34_500, cost: 1.23, basis: 'quota' });
  });

  it('uses previous actual metrics when provider quota progress is unavailable', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 0,
        current: { requests: 1, tokens: 10, cost: 0.01 },
        previous: { requests: 60, tokens: 600_000, cost: 6 },
      })
    ).toEqual({ requests: 60, tokens: 600_000, cost: 6, basis: 'previous' });
  });

  it('falls back instead of returning non-finite projections', () => {
    expect(
      estimateWindowUsage({
        usedPercent: Number.MIN_VALUE,
        current: { requests: 2, tokens: 6_400, cost: 0.02 },
        previous: { requests: 60, tokens: 600_000, cost: 6 },
      })
    ).toEqual({ requests: 60, tokens: 600_000, cost: 6, basis: 'previous' });
  });

  it('rejects non-finite current and previous metrics', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 1,
        current: { requests: Number.POSITIVE_INFINITY, tokens: 6_400, cost: 0.02 },
        previous: { requests: 60, tokens: Number.NaN, cost: 6 },
      })
    ).toBeNull();
  });

  it('returns null without a usable actual basis', () => {
    expect(
      estimateWindowUsage({
        usedPercent: null,
        current: { requests: 2, tokens: 6_400, cost: 0.02 },
      })
    ).toBeNull();
  });

  it('rejects sub-1% quota progress for percentage projection while allowing an eligible previous fallback', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 0.5,
        current: { requests: 1, tokens: 10_000, cost: 0.5 },
      })
    ).toBeNull();
    expect(
      estimateWindowUsage({
        usedPercent: 0.5,
        current: { requests: 1, tokens: 10_000, cost: 0.5 },
        previous: { requests: 40, tokens: 400_000, cost: 4 },
        previousEligible: true,
      })
    ).toEqual({ requests: 40, tokens: 400_000, cost: 4, basis: 'previous' });
  });

  it('returns null when forecastEligible is false even with usable current and previous metrics', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 20,
        current: { requests: 10, tokens: 100_000, cost: 1 },
        previous: { requests: 50, tokens: 500_000, cost: 5 },
        forecastEligible: false,
        forecastInputAligned: true,
        previousEligible: true,
      })
    ).toBeNull();
  });

  it('separates forecastInputAligned from previousEligible when percentage inputs are misaligned', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 2,
        current: { requests: 10, tokens: 100_000, cost: 257.66 },
        previous: { requests: 60, tokens: 600_000, cost: 6 },
        forecastEligible: true,
        forecastInputAligned: false,
        previousEligible: true,
      })
    ).toEqual({ requests: 60, tokens: 600_000, cost: 6, basis: 'previous' });
    expect(
      estimateWindowUsage({
        usedPercent: 2,
        current: { requests: 10, tokens: 100_000, cost: 257.66 },
        previous: { requests: 60, tokens: 600_000, cost: 6 },
        forecastEligible: true,
        forecastInputAligned: false,
        previousEligible: false,
      })
    ).toBeNull();
  });

  it('projects segment_delta from actualAtObservation plus remaining delta usage', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 35,
        current: null,
        segment: {
          actualAtObservation: { requests: 100, tokens: 1_000_000, cost: 10 },
          usageSinceBaseline: { requests: 25, tokens: 250_000, cost: 2.5 },
          baselineUsedPercent: 10,
          usedPercent: 35,
        },
      })
    ).toEqual({
      requests: 165,
      tokens: 1_650_000,
      cost: 16.5,
      basis: 'segment_delta',
    });
  });

  it('accepts exact 1pp float deltas, rejects sub-1pp deltas, and caps p1=100 at actualAtObservation', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 1.2,
        current: null,
        segment: {
          actualAtObservation: { requests: 10, tokens: 10_000, cost: 1 },
          usageSinceBaseline: { requests: 1, tokens: 1_000, cost: 0.1 },
          baselineUsedPercent: 0.2,
          usedPercent: 1.2,
        },
      })
    ).toMatchObject({
      basis: 'segment_delta',
      requests: 109,
      tokens: 108_800,
      cost: 10.88,
    });

    expect(
      estimateWindowUsage({
        usedPercent: 100,
        current: null,
        segment: {
          actualAtObservation: { requests: 40, tokens: 400_000, cost: 4 },
          usageSinceBaseline: { requests: 10, tokens: 100_000, cost: 1 },
          baselineUsedPercent: 90,
          usedPercent: 100,
        },
      })
    ).toEqual({
      requests: 40,
      tokens: 400_000,
      cost: 4,
      basis: 'segment_delta',
    });

    expect(
      estimateWindowUsage({
        usedPercent: 10.99,
        current: { requests: 50, tokens: 500_000, cost: 5 },
        segment: {
          actualAtObservation: { requests: 50, tokens: 500_000, cost: 5 },
          usageSinceBaseline: { requests: 5, tokens: 50_000, cost: 0.5 },
          baselineUsedPercent: 10,
          usedPercent: 10.99,
        },
        previousEligible: false,
      })
    ).toBeNull();
  });

  it('fails closed on zero delta usage or subset conflict and never falls back to current scaling', () => {
    expect(
      estimateWindowUsage({
        usedPercent: 25,
        current: { requests: 10, tokens: 100_000, cost: 1 },
        segment: {
          actualAtObservation: { requests: 10, tokens: 100_000, cost: 1 },
          usageSinceBaseline: { requests: 0, tokens: 0, cost: 0 },
          baselineUsedPercent: 20,
          usedPercent: 25,
        },
        previousEligible: false,
      })
    ).toBeNull();

    expect(
      estimateWindowUsage({
        usedPercent: 25,
        current: { requests: 10, tokens: 100_000, cost: 1 },
        segment: {
          actualAtObservation: { requests: 5, tokens: 50_000, cost: 0.5 },
          usageSinceBaseline: { requests: 6, tokens: 50_000, cost: 0.5 },
          baselineUsedPercent: 20,
          usedPercent: 25,
        },
        previousEligible: false,
      })
    ).toBeNull();

    expect(
      estimateWindowUsage({
        usedPercent: 25,
        current: { requests: 10, tokens: 100_000, cost: 1 },
        previous: { requests: 80, tokens: 800_000, cost: 8 },
        segment: null,
        previousEligible: true,
      })
    ).toEqual({ requests: 80, tokens: 800_000, cost: 8, basis: 'previous' });
  });
});
