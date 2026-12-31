package monitoring

import (
	"hash/fnv"
	"math"
	"slices"
)

const (
	telemetryGlobalReservoirCap    = 2048
	telemetryBucketReservoirCap    = 512
	telemetryDimensionReservoirCap = 1024
	telemetryScatterCap            = 1000
	telemetryMaxFailureGroups      = 64
	telemetryMaxSubstitutionPairs  = 100
	telemetryMaxMatrixRows         = 100
	telemetryMaxMoversPerSide      = 10
)

// AnalyticsDistributionStats summarizes a metric sample stream. When samples is
// zero, avg/p50/p95 are nil rather than 0.
type AnalyticsDistributionStats struct {
	Samples int      `json:"samples"`
	Sampled bool     `json:"sampled"`
	Avg     *float64 `json:"avg"`
	P50     *float64 `json:"p50"`
	P95     *float64 `json:"p95"`
}

// splitMix64 is a fast deterministic PRNG seeded per query/stream so repeated
// refreshes over identical data produce identical reservoir samples.
type splitMix64 struct {
	state uint64
}

func newSplitMix64(seed uint64) splitMix64 {
	return splitMix64{state: seed}
}

func (r *splitMix64) nextUint64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *splitMix64) intn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.nextUint64() % uint64(n))
}

func deriveTelemetrySeed(baseSeed uint64, parts ...string) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	for i := range buf {
		buf[i] = byte(baseSeed >> (8 * i))
	}
	_, _ = h.Write(buf[:])
	for _, part := range parts {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(part))
	}
	return h.Sum64()
}

// boundedFloatReservoir maintains exact count/sum and a deterministic Algorithm R
// bounded sample for percentile estimates.
type boundedFloatReservoir struct {
	maxCap int
	count  int
	sum    float64
	values []float64
	rng    splitMix64
}

func newBoundedFloatReservoir(maxCap int, seed uint64) *boundedFloatReservoir {
	if maxCap < 0 {
		maxCap = 0
	}
	return &boundedFloatReservoir{
		maxCap: maxCap,
		rng:    newSplitMix64(seed),
	}
}

func (r *boundedFloatReservoir) Add(v float64) {
	if r == nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	r.count++
	r.sum += v
	if r.maxCap == 0 {
		return
	}
	if len(r.values) < r.maxCap {
		r.values = append(r.values, v)
		return
	}
	idx := r.rng.intn(r.count)
	if idx < r.maxCap {
		r.values[idx] = v
	}
}

func (r *boundedFloatReservoir) Stats() AnalyticsDistributionStats {
	if r == nil || r.count == 0 {
		return AnalyticsDistributionStats{
			Samples: 0,
			Sampled: false,
			Avg:     nil,
			P50:     nil,
			P95:     nil,
		}
	}
	avg := r.sum / float64(r.count)
	stats := AnalyticsDistributionStats{
		Samples: r.count,
		Sampled: r.count > r.maxCap,
		Avg:     &avg,
	}
	if len(r.values) > 0 {
		sorted := slices.Clone(r.values)
		slices.Sort(sorted)
		p50 := percentileLinear(sorted, 0.50)
		p95 := percentileLinear(sorted, 0.95)
		stats.P50 = &p50
		stats.P95 = &p95
	}
	return stats
}

// boundedReservoir keeps a deterministic Algorithm R sample of arbitrary items.
type boundedReservoir[T any] struct {
	maxCap int
	count  int
	values []T
	rng    splitMix64
}

func newBoundedReservoir[T any](maxCap int, seed uint64) *boundedReservoir[T] {
	if maxCap < 0 {
		maxCap = 0
	}
	return &boundedReservoir[T]{
		maxCap: maxCap,
		rng:    newSplitMix64(seed),
	}
}

func (r *boundedReservoir[T]) Add(v T) {
	if r == nil {
		return
	}
	r.count++
	if r.maxCap == 0 {
		return
	}
	if len(r.values) < r.maxCap {
		r.values = append(r.values, v)
		return
	}
	idx := r.rng.intn(r.count)
	if idx < r.maxCap {
		r.values[idx] = v
	}
}

func (r *boundedReservoir[T]) Items() []T {
	if r == nil || len(r.values) == 0 {
		return []T{}
	}
	out := make([]T, len(r.values))
	copy(out, r.values)
	return out
}

func (r *boundedReservoir[T]) Count() int {
	if r == nil {
		return 0
	}
	return r.count
}

func (r *boundedReservoir[T]) Sampled() bool {
	return r != nil && r.count > r.maxCap
}
