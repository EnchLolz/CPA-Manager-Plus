package monitoring

import (
	"math"
	"slices"
)

const (
	ComparisonKindNormal      = "normal"
	ComparisonKindNew         = "new"
	ComparisonKindNoise       = "noise"
	ComparisonKindUnavailable = "unavailable"

	BaselineModeRobust      = "robust"
	BaselineModeRaw         = "raw"
	BaselineModeUnavailable = "unavailable"

	minRobustBaselineBuckets = 4
	madScaleToStdDev         = 1.4826
	tukeyFenceMultiplier     = 3.0
	madLogFenceMultiplier    = 3.0
	medianFloorMultiplier    = 2.5
	noiseDeltaPctThreshold   = 5.0
	noiseZScoreThreshold     = 2.0
	noiseTinyCountCeiling    = 10.0
	noiseTinyCountDelta      = 3.0
)

type AnalyticsComparisonMetric struct {
	Current  float64  `json:"current"`
	Previous float64  `json:"previous"`
	Baseline float64  `json:"baseline"`
	Delta    float64  `json:"delta"`
	DeltaPct *float64 `json:"delta_pct"`
	Kind     string   `json:"kind"`
}

// ComputeMoverZScore returns a dispersion-normalized z-score for (current - baseline).
// When bucketDispersion is zero or non-finite, it falls back to sqrt(baseline) (or 1).
func ComputeMoverZScore(current, baseline, bucketDispersion float64) float64 {
	if math.IsNaN(current) || math.IsInf(current, 0) || math.IsNaN(baseline) || math.IsInf(baseline, 0) {
		return 0
	}
	denom := bucketDispersion
	if denom <= 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		if baseline > 0 {
			denom = math.Sqrt(baseline)
		} else {
			denom = 1
		}
	}
	if denom <= 0 {
		return 0
	}
	return (current - baseline) / denom
}

// CompareMetric computes a robust period-over-period comparison using
// Tukey 3xIQR intersected with log-space 3xMAD upper Winsorization over active
// comparison buckets (floored at 2.5 * median so sparse low-median series are
// not over-clipped).
func CompareMetric(current, previous float64, prevBucketValues []float64, isAvg bool, unavailable bool) AnalyticsComparisonMetric {
	return compareMetricWithOptions(current, previous, prevBucketValues, isAvg, unavailable, true)
}

func compareMetricWithOptions(
	current float64,
	previous float64,
	prevBucketValues []float64,
	isAvg bool,
	unavailable bool,
	isCountMetric bool,
) AnalyticsComparisonMetric {
	metric, _ := compareMetricWithWeights(current, previous, prevBucketValues, nil, isAvg, unavailable, isCountMetric)
	return metric
}

func compareMetricWithWeights(
	current float64,
	previous float64,
	prevBucketValues []float64,
	prevBucketWeights []float64,
	isAvg bool,
	unavailable bool,
	isCountMetric bool,
) (AnalyticsComparisonMetric, string) {
	if unavailable || math.IsNaN(current) || math.IsInf(current, 0) || math.IsNaN(previous) || math.IsInf(previous, 0) {
		return AnalyticsComparisonMetric{
			Current:  sanitizeFinite(current),
			Previous: sanitizeFinite(previous),
			Baseline: 0,
			Delta:    0,
			DeltaPct: nil,
			Kind:     ComparisonKindUnavailable,
		}, BaselineModeUnavailable
	}

	baseline, dispersion, mode := computeRobustBaselineAndDispersion(previous, prevBucketValues, prevBucketWeights, isAvg)
	delta := current - baseline

	if previous == 0 && current > 0 {
		return AnalyticsComparisonMetric{
			Current:  current,
			Previous: previous,
			Baseline: baseline,
			Delta:    current - baseline,
			DeltaPct: nil,
			Kind:     ComparisonKindNew,
		}, mode
	}

	if current == 0 && previous == 0 {
		return AnalyticsComparisonMetric{
			Current:  0,
			Previous: 0,
			Baseline: 0,
			Delta:    0,
			DeltaPct: nil,
			Kind:     ComparisonKindNoise,
		}, mode
	}

	var deltaPct *float64
	if baseline > 0 {
		pct := (delta / baseline) * 100.0
		deltaPct = &pct
	}

	kind := ComparisonKindNormal
	if deltaPct != nil && math.Abs(*deltaPct) < noiseDeltaPctThreshold {
		kind = ComparisonKindNoise
	} else if isCountMetric && current < noiseTinyCountCeiling && previous < noiseTinyCountCeiling && math.Abs(delta) < noiseTinyCountDelta {
		kind = ComparisonKindNoise
	} else if dispersion > 0 && math.Abs(ComputeMoverZScore(current, baseline, dispersion)) < noiseZScoreThreshold {
		kind = ComparisonKindNoise
	}

	return AnalyticsComparisonMetric{
		Current:  current,
		Previous: previous,
		Baseline: baseline,
		Delta:    delta,
		DeltaPct: deltaPct,
		Kind:     kind,
	}, mode
}

func computeRobustBaselineAndDispersion(previous float64, prevBucketValues []float64, prevBucketWeights []float64, isAvg bool) (float64, float64, string) {
	useWeights := isAvg && len(prevBucketWeights) == len(prevBucketValues)
	values := make([]float64, 0, len(prevBucketValues))
	var weights []float64
	if useWeights {
		weights = make([]float64, 0, len(prevBucketValues))
	}
	for i, v := range prevBucketValues {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		if useWeights {
			w := prevBucketWeights[i]
			if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
				continue
			}
			weights = append(weights, w)
		}
		values = append(values, v)
	}
	if len(values) == 0 {
		return previous, 0, BaselineModeRaw
	}

	if len(values) < minRobustBaselineBuckets {
		dispersion := windowDispersion(values, isAvg)
		return previous, dispersion, BaselineModeRaw
	}

	sorted := append([]float64(nil), values...)
	slices.Sort(sorted)
	upperFence := winsorizeUpperFence(sorted)
	if upperFence <= 0 && previous > 0 {
		return previous, windowDispersion(values, isAvg), BaselineModeRaw
	}

	clipped := make([]float64, len(values))
	excessSum := 0.0
	clippedSum := 0.0
	clippedWeightedSum := 0.0
	weightSum := 0.0
	anyClipped := false
	for i, v := range values {
		if v > upperFence {
			clipped[i] = upperFence
			excessSum += v - upperFence
			anyClipped = true
		} else {
			clipped[i] = v
		}
		clippedSum += clipped[i]
		if useWeights {
			w := weights[i]
			clippedWeightedSum += clipped[i] * w
			weightSum += w
		}
	}

	var baseline float64
	if !anyClipped {
		baseline = previous
	} else if isAvg {
		if useWeights && weightSum > 0 {
			baseline = clippedWeightedSum / weightSum
		} else {
			baseline = clippedSum / float64(len(clipped))
		}
	} else {
		baseline = math.Max(0, previous-excessSum)
	}

	return baseline, windowDispersion(clipped, isAvg), BaselineModeRobust
}

// winsorizeUpperFence computes max(max(Tukey 3xIQR, log-space 3xMAD), 2.5*median).
// Intersecting the outlier sets (taking the higher of the two fences) avoids
// aggressively clipping genuinely skewed heavy-tailed series while still
// suppressing extreme spike buckets.
func winsorizeUpperFence(sorted []float64) float64 {
	q1 := percentileLinear(sorted, 0.25)
	median := percentileLinear(sorted, 0.50)
	q3 := percentileLinear(sorted, 0.75)
	iqr := q3 - q1
	tukeyUpper := q3 + tukeyFenceMultiplier*iqr

	logVals := make([]float64, len(sorted))
	for i, v := range sorted {
		logVals[i] = math.Log1p(v)
	}
	logMedian := percentileLinear(logVals, 0.50)
	absDevs := make([]float64, len(logVals))
	for i, lv := range logVals {
		absDevs[i] = math.Abs(lv - logMedian)
	}
	slices.Sort(absDevs)
	logMAD := percentileLinear(absDevs, 0.50)
	madUpper := math.Expm1(logMedian + madLogFenceMultiplier*madScaleToStdDev*logMAD)

	fence := math.Max(tukeyUpper, madUpper)
	floor := medianFloorMultiplier * median
	return math.Max(fence, floor)
}

func windowDispersion(values []float64, isAvg bool) float64 {
	n := len(values)
	if n < 2 {
		return 0
	}
	sd := sampleStdDev(values)
	if sd <= 0 {
		return 0
	}
	if isAvg {
		return sd / math.Sqrt(float64(n))
	}
	return sd * math.Sqrt(float64(n))
}

func sampleStdDev(values []float64) float64 {
	n := len(values)
	if n < 2 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(n)
	varSum := 0.0
	for _, v := range values {
		diff := v - mean
		varSum += diff * diff
	}
	return math.Sqrt(varSum / float64(n-1))
}

func percentileLinear(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	weight := pos - float64(lo)
	return sorted[lo]*(1-weight) + sorted[hi]*weight
}

func sanitizeFinite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
