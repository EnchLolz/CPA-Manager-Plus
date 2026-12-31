package monitoring

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestBoundedFloatReservoirEmptyReturnsNilStats(t *testing.T) {
	r := newBoundedFloatReservoir(16, 42)
	stats := r.Stats()
	if stats.Samples != 0 || stats.Sampled {
		t.Fatalf("empty stats = %+v, want samples=0 sampled=false", stats)
	}
	if stats.Avg != nil || stats.P50 != nil || stats.P95 != nil {
		t.Fatalf("empty stats pointers must be nil, got %+v", stats)
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("marshal empty stats: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal empty stats: %v", err)
	}
	for _, field := range []string{"avg", "p50", "p95"} {
		v, exists := decoded[field]
		if !exists || v != nil {
			t.Fatalf("empty stats JSON field %q = (%v, exists=%v), want explicit null", field, v, exists)
		}
	}
}

func TestBoundedFloatReservoirExactWhenWithinCapacity(t *testing.T) {
	r := newBoundedFloatReservoir(10, 7)
	vals := []float64{100, 10, 50, 20, 90, 40, 80, 30, 70, 60}
	for _, v := range vals {
		r.Add(v)
	}
	r.Add(math.NaN())
	r.Add(math.Inf(1))

	stats := r.Stats()
	if stats.Samples != len(vals) || stats.Sampled {
		t.Fatalf("stats = %+v, want samples=%d sampled=false", stats, len(vals))
	}
	if stats.Avg == nil || math.Abs(*stats.Avg-55.0) > 1e-9 {
		t.Fatalf("avg = %v, want 55", stats.Avg)
	}
	if stats.P50 == nil || math.Abs(*stats.P50-55.0) > 1e-9 {
		t.Fatalf("p50 = %v, want 55", stats.P50)
	}
	if stats.P95 == nil || math.Abs(*stats.P95-95.5) > 1e-9 {
		t.Fatalf("p95 = %v, want 95.5", stats.P95)
	}
}

func TestBoundedFloatReservoirDeterministicWhenSampled(t *testing.T) {
	const total = 10000
	const maxCap = 256
	const seed = uint64(0xdeadbeef12345678)

	build := func() AnalyticsDistributionStats {
		r := newBoundedFloatReservoir(maxCap, seed)
		for i := 1; i <= total; i++ {
			r.Add(float64(i))
		}
		if len(r.values) != maxCap {
			t.Fatalf("len(values) = %d, want %d", len(r.values), maxCap)
		}
		return r.Stats()
	}

	s1 := build()
	s2 := build()
	if s1.Samples != total || !s1.Sampled {
		t.Fatalf("s1 = %+v, want samples=%d sampled=true", s1, total)
	}
	wantExactAvg := float64(total+1) / 2.0
	if s1.Avg == nil || math.Abs(*s1.Avg-wantExactAvg) > 1e-9 {
		t.Fatalf("avg = %v, want exact %v", s1.Avg, wantExactAvg)
	}
	if s1.P50 == nil || s2.P50 == nil || *s1.P50 != *s2.P50 {
		t.Fatalf("non-deterministic p50: %v vs %v", s1.P50, s2.P50)
	}
	if s1.P95 == nil || s2.P95 == nil || *s1.P95 != *s2.P95 {
		t.Fatalf("non-deterministic p95: %v vs %v", s1.P95, s2.P95)
	}
	// Sanity bounds for uniform 1..10000 sample of 256 items.
	if *s1.P50 < 3000 || *s1.P50 > 7000 {
		t.Fatalf("sampled p50 = %v out of reasonable range", *s1.P50)
	}
	if *s1.P95 < 8000 || *s1.P95 > 10000 {
		t.Fatalf("sampled p95 = %v out of reasonable range", *s1.P95)
	}
}

func TestBoundedGenericReservoir(t *testing.T) {
	empty := newBoundedReservoir[int](5, 99)
	if items := empty.Items(); items == nil || len(items) != 0 {
		t.Fatalf("empty items = %#v, want non-nil empty slice", items)
	}
	if empty.Count() != 0 || empty.Sampled() {
		t.Fatalf("empty count/sampled = (%d, %v), want (0, false)", empty.Count(), empty.Sampled())
	}

	build := func(n int) []int {
		r := newBoundedReservoir[int](10, 1234)
		for i := range n {
			r.Add(i)
		}
		if r.Count() != n {
			t.Fatalf("count = %d, want %d", r.Count(), n)
		}
		if r.Sampled() != (n > 10) {
			t.Fatalf("sampled = %v, want %v", r.Sampled(), n > 10)
		}
		return r.Items()
	}

	exact := build(5)
	if !slices.Equal(exact, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("exact items = %v, want [0 1 2 3 4]", exact)
	}
	a := build(500)
	b := build(500)
	if len(a) != 10 {
		t.Fatalf("bounded len = %d, want 10", len(a))
	}
	if !slices.Equal(a, b) {
		t.Fatalf("non-deterministic generic reservoir: %v vs %v", a, b)
	}
}
