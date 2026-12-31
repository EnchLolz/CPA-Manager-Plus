package usagemetrics

import (
	"container/heap"
	"context"
	"sort"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	hourMS = int64(time.Hour / time.Millisecond)
	// leadMS is how far before a range requests may start and still be running in it.
	leadMS = hourMS
)

// Hour is the health of every request in one hour, all models together.
type Hour struct {
	StartMS          int64   `json:"start_ms"`
	Calls            int64   `json:"calls"`
	Failures         int64   `json:"failures"`
	InputTokens      int64   `json:"input_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	Cost             float64 `json:"cost"`
	CacheSavings     float64 `json:"cache_savings"`
	LatencySumMS     float64 `json:"latency_sum_ms"`
	LatencySamples   int64   `json:"latency_samples"`
	// Peak is the most requests that were running at the same moment.
	Peak              int64 `json:"peak"`
	FirstTokenSumMS   int64 `json:"first_token_sum_ms"`
	FirstTokenSamples int64 `json:"first_token_samples"`
}

type ActivityResponse struct {
	FromMS          int64  `json:"from_ms"`
	ToMS            int64  `json:"to_ms"`
	CostUnavailable bool   `json:"cost_unavailable"`
	Hours           []Hour `json:"hours"`
}

// Activity lists every hour with requests, oldest first.
func (s *Service) Activity(ctx context.Context, p Params) (ActivityResponse, error) {
	p.Granularity = "hour"
	usage, err := s.Usage(ctx, p)
	if err != nil {
		return ActivityResponse{}, err
	}
	spans, err := s.spans(ctx, p.FromMS, p.ToMS)
	if err != nil {
		return ActivityResponse{}, err
	}
	hours := map[int64]*Hour{}
	at := func(ms int64) *Hour {
		if hours[ms] == nil {
			hours[ms] = &Hour{StartMS: ms}
		}
		return hours[ms]
	}
	for _, row := range usage.Rows {
		hour := at(row.BucketMS)
		hour.Calls += row.Calls
		hour.Failures += row.Failures
		hour.InputTokens += row.InputTokens
		hour.CacheReadTokens += row.CacheReadTokens
		hour.CacheWriteTokens += row.CacheWriteTokens
		hour.Cost += row.Cost
		hour.CacheSavings += row.CacheSavings
		hour.LatencySumMS += row.LatencySumMS
		hour.LatencySamples += row.LatencySamples
	}
	for ms, span := range spans {
		hour := at(ms)
		hour.Peak = span.peak
		hour.FirstTokenSumMS = span.firstTokenSumMS
		hour.FirstTokenSamples = span.firstTokenSamples
	}
	response := ActivityResponse{
		FromMS: p.FromMS, ToMS: p.ToMS, CostUnavailable: usage.CostUnavailable, Hours: make([]Hour, 0, len(hours)),
	}
	for _, hour := range hours {
		response.Hours = append(response.Hours, *hour)
	}
	sort.Slice(response.Hours, func(i, j int) bool { return response.Hours[i].StartMS < response.Hours[j].StartMS })
	return response, nil
}

type spanStats struct {
	peak              int64
	firstTokenSumMS   int64
	firstTokenSamples int64
}

// endTimes is a min-heap of when the running requests end.
type endTimes []int64

func (h endTimes) Len() int           { return len(h) }
func (h endTimes) Less(i, j int) bool { return h[i] < h[j] }
func (h endTimes) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *endTimes) Push(x any)        { *h = append(*h, x.(int64)) }
func (h *endTimes) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// spans walks requests in start order. The count only grows when one starts, so
// an hour's peak is its highest count at a start, or what was already running
// when it began.
func (s *Service) spans(ctx context.Context, fromMS, toMS int64) (map[int64]spanStats, error) {
	stats := map[int64]spanStats{}
	running := &endTimes{}
	hour := int64(-1)
	raise := func(ms, count int64) {
		if ms < fromMS/hourMS*hourMS || count == 0 {
			return
		}
		entry := stats[ms]
		entry.peak = max(entry.peak, count)
		stats[ms] = entry
	}
	advance := func(ms int64) {
		for running.Len() > 0 && (*running)[0] <= ms {
			heap.Pop(running)
		}
	}
	err := s.store.EachRequestSpan(ctx, fromMS-leadMS, toMS, func(span store.RequestSpan) {
		start := span.StartMS / hourMS * hourMS
		// Requests that outlast an hour also run in the next one, even if none start there.
		for next := hour + hourMS; hour >= 0 && next <= start; next += hourMS {
			advance(next)
			raise(next, int64(running.Len()))
			if running.Len() == 0 {
				break
			}
		}
		hour = start
		advance(span.StartMS)
		heap.Push(running, span.StartMS+max(span.LatencyMS, 1))
		raise(start, int64(running.Len()))
		if span.FirstTokenMS >= 0 && span.StartMS >= fromMS {
			entry := stats[start]
			entry.firstTokenSumMS += span.FirstTokenMS
			entry.firstTokenSamples++
			stats[start] = entry
		}
	})
	if err != nil {
		return nil, err
	}
	for next := hour + hourMS; hour >= 0 && next < toMS && running.Len() > 0; next += hourMS {
		advance(next)
		raise(next, int64(running.Len()))
	}
	return stats, nil
}

// FailureReason is how many requests failed with one HTTP status. Zero means
// the request ended without one.
type FailureReason struct {
	Status int   `json:"status"`
	Count  int64 `json:"count"`
}

type FailuresResponse struct {
	FromMS  int64           `json:"from_ms"`
	ToMS    int64           `json:"to_ms"`
	Reasons []FailureReason `json:"reasons"`
}

// Failures counts why requests failed, most common first.
func (s *Service) Failures(ctx context.Context, fromMS, toMS int64) (FailuresResponse, error) {
	if fromMS <= 0 || fromMS >= toMS || toMS-fromMS > maxRange.Milliseconds() {
		return FailuresResponse{}, ErrInvalidRange
	}
	counts, err := s.store.FailureCounts(ctx, fromMS, toMS)
	if err != nil {
		return FailuresResponse{}, err
	}
	response := FailuresResponse{FromMS: fromMS, ToMS: toMS, Reasons: []FailureReason{}}
	for status, count := range counts {
		response.Reasons = append(response.Reasons, FailureReason{Status: status, Count: count})
	}
	sort.Slice(response.Reasons, func(i, j int) bool {
		a, b := response.Reasons[i], response.Reasons[j]
		return a.Count > b.Count || (a.Count == b.Count && a.Status < b.Status)
	})
	return response, nil
}
