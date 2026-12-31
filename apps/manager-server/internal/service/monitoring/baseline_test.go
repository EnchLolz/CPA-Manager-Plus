package monitoring

import (
	"math"
	"testing"
)

func TestCompareMetricUnavailable(t *testing.T) {
	got := CompareMetric(100, 50, []float64{10, 10, 10, 20}, false, true)
	if got.Kind != ComparisonKindUnavailable || got.DeltaPct != nil || got.Baseline != 0 || got.Delta != 0 {
		t.Fatalf("unavailable comparison = %+v", got)
	}
}

func TestCompareMetricNewZeroBaseline(t *testing.T) {
	got := CompareMetric(42, 0, nil, false, false)
	if got.Kind != ComparisonKindNew || got.DeltaPct != nil || got.Delta != 42 || got.Previous != 0 || got.Current != 42 {
		t.Fatalf("new comparison = %+v", got)
	}
}

func TestCompareMetricNoiseZeroAndTinyCounts(t *testing.T) {
	bothZero := CompareMetric(0, 0, nil, false, false)
	if bothZero.Kind != ComparisonKindNoise || bothZero.DeltaPct != nil {
		t.Fatalf("both zero comparison = %+v", bothZero)
	}

	smallPct := CompareMetric(103, 100, []float64{25, 25, 25, 25}, false, false)
	if smallPct.Kind != ComparisonKindNoise {
		t.Fatalf("small pct change comparison = %+v, want noise", smallPct)
	}

	tinyCount := CompareMetric(5, 3, []float64{1, 1, 1}, false, false)
	if tinyCount.Kind != ComparisonKindNoise {
		t.Fatalf("tiny count comparison = %+v, want noise", tinyCount)
	}

	highVariance := CompareMetric(140, 120, []float64{10, 30, 10, 30, 10, 30}, false, false)
	if highVariance.Kind != ComparisonKindNoise {
		t.Fatalf("high-variance comparison = %+v, want noise", highVariance)
	}
}

func TestCompareMetricOutlierSpikeSuppression(t *testing.T) {
	// Six normal buckets around 10 plus one 100x spike bucket (1000).
	// Tukey 3xIQR and log-space 3xMAD both flag 1000, floored at 2.5 * median (25).
	buckets := []float64{10, 10, 10, 10, 10, 10, 1000}
	rawPrev := 1060.0
	got := CompareMetric(130, rawPrev, buckets, false, false)

	if got.Kind != ComparisonKindNormal {
		t.Fatalf("spike-suppressed comparison kind = %q, want normal (%+v)", got.Kind, got)
	}
	wantBaseline := 6*10.0 + 25.0
	if math.Abs(got.Baseline-wantBaseline) > 1e-9 {
		t.Fatalf("baseline = %.6f, want %.6f", got.Baseline, wantBaseline)
	}
	wantDelta := 130.0 - wantBaseline
	if math.Abs(got.Delta-wantDelta) > 1e-9 {
		t.Fatalf("delta = %.6f, want %.6f", got.Delta, wantDelta)
	}
	if got.DeltaPct == nil {
		t.Fatalf("delta_pct is nil, want finite value")
	}
	wantPct := (wantDelta / wantBaseline) * 100.0
	if math.Abs(*got.DeltaPct-wantPct) > 1e-6 {
		t.Fatalf("delta_pct = %.6f, want %.6f", *got.DeltaPct, wantPct)
	}
}

func TestCompareMetricSparseLowMedianFloorPreventsOverClipping(t *testing.T) {
	buckets := []float64{1, 1, 1, 1, 1, 2}
	got := CompareMetric(20, 7, buckets, false, false)
	if math.Abs(got.Baseline-7) > 1e-9 {
		t.Fatalf("low-median floor baseline = %.6f, want 7 (unclipped)", got.Baseline)
	}
	if got.Kind != ComparisonKindNormal {
		t.Fatalf("kind = %q, want normal", got.Kind)
	}
}

func TestCompareMetricFewerThanFourBucketsUsesRawBaseline(t *testing.T) {
	buckets := []float64{10, 10, 1000}
	rawPrev := 1020.0
	got := CompareMetric(3500, rawPrev, buckets, false, false)
	if math.Abs(got.Baseline-rawPrev) > 1e-9 {
		t.Fatalf("raw baseline (<4 buckets) = %.6f, want %.6f", got.Baseline, rawPrev)
	}
	if got.Kind != ComparisonKindNormal {
		t.Fatalf("kind = %q, want normal", got.Kind)
	}
}

func TestCompareMetricAvgLatencyRobustBaseline(t *testing.T) {
	buckets := []float64{100, 102, 98, 101, 99, 10000}
	got := CompareMetric(200, 1750, buckets, true, false)
	if got.Baseline >= 200 {
		t.Fatalf("avg latency baseline = %.2f, expected 10000ms spike to be clipped", got.Baseline)
	}
	if got.Kind != ComparisonKindNormal {
		t.Fatalf("avg latency comparison = %+v, want normal", got)
	}
}

func TestCompareMetricCostJumpNotSuppressedByTinyCountRule(t *testing.T) {
	// Continuous dollar metrics must not be suppressed by the <10 call-count noise rule.
	got := compareMetricWithOptions(1.2, 0.5, []float64{0.1, 0.1, 0.1, 0.1, 0.1}, false, false, false)
	if got.Kind != ComparisonKindNormal {
		t.Fatalf("cost jump comparison = %+v, want normal", got)
	}
}

func TestComputeMoverZScore(t *testing.T) {
	if z := ComputeMoverZScore(120, 100, 10); math.Abs(z-2.0) > 1e-9 {
		t.Fatalf("z(120, 100, 10) = %.6f, want 2.0", z)
	}
	if z := ComputeMoverZScore(120, 100, 0); math.Abs(z-2.0) > 1e-9 {
		t.Fatalf("z(120, 100, 0) fallback = %.6f, want 2.0", z)
	}
	if z := ComputeMoverZScore(math.NaN(), 100, 10); z != 0 {
		t.Fatalf("z(NaN) = %.6f, want 0", z)
	}
}

func TestCompareMetricSparseZeroMedianFallsBackToRawBaseline(t *testing.T) {
	buckets := []float64{0, 0, 0, 0, 100}

	drop, dropMode := compareMetricWithWeights(50, 100, buckets, nil, false, false, true)
	if dropMode != BaselineModeRaw {
		t.Fatalf("drop mode = %q, want %q", dropMode, BaselineModeRaw)
	}
	if math.Abs(drop.Baseline-100) > 1e-9 {
		t.Fatalf("drop baseline = %.6f, want 100", drop.Baseline)
	}
	if math.Abs(drop.Delta-(-50)) > 1e-9 {
		t.Fatalf("drop delta = %.6f, want -50", drop.Delta)
	}
	if drop.DeltaPct == nil || math.Abs(*drop.DeltaPct-(-50)) > 1e-6 {
		t.Fatalf("drop delta_pct = %v, want -50", drop.DeltaPct)
	}

	rise, riseMode := compareMetricWithWeights(150, 100, buckets, nil, false, false, true)
	if riseMode != BaselineModeRaw {
		t.Fatalf("rise mode = %q, want %q", riseMode, BaselineModeRaw)
	}
	if math.Abs(rise.Baseline-100) > 1e-9 {
		t.Fatalf("rise baseline = %.6f, want 100", rise.Baseline)
	}
	if math.Abs(rise.Delta-50) > 1e-9 {
		t.Fatalf("rise delta = %.6f, want 50", rise.Delta)
	}
	if rise.DeltaPct == nil || math.Abs(*rise.DeltaPct-50) > 1e-6 {
		t.Fatalf("rise delta_pct = %v, want 50", rise.DeltaPct)
	}
}

func TestCompareMetricWeightedAverageBaseline(t *testing.T) {
	// Spike bucket (10000ms) has only 1 sample while normal buckets (100ms) have 100 each.
	// upperFence = 2.5 * median(100) = 250.
	// Weighted clipped mean = (4*100*100 + 1*250) / 401 = 40250 / 401 (~100.374).
	// Unweighted clipped mean would be 130 (higher than raw previous ~124.688).
	values := []float64{100, 100, 100, 100, 10000}
	weights := []float64{100, 100, 100, 100, 1}
	rawPrev := (400*100.0 + 10000.0) / 401.0
	got, mode := compareMetricWithWeights(200, rawPrev, values, weights, true, false, false)
	if mode != BaselineModeRobust {
		t.Fatalf("weighted clipped mode = %q, want %q", mode, BaselineModeRobust)
	}
	wantBaseline := (400*100.0 + 250.0) / 401.0
	if math.Abs(got.Baseline-wantBaseline) > 1e-9 {
		t.Fatalf("weighted clipped baseline = %.9f, want %.9f", got.Baseline, wantBaseline)
	}

	// When no bucket is clipped, baseline matches previous identically.
	unclippedVals := []float64{100, 110, 90, 120}
	unclippedWeights := []float64{100, 10, 50, 20}
	unclippedPrev := (100*100.0 + 110*10.0 + 90*50.0 + 120*20.0) / 180.0
	unclipped, _ := compareMetricWithWeights(150, unclippedPrev, unclippedVals, unclippedWeights, true, false, false)
	if math.Abs(unclipped.Baseline-unclippedPrev) > 1e-9 {
		t.Fatalf("unclipped weighted baseline = %.9f, want previous %.9f", unclipped.Baseline, unclippedPrev)
	}
}
