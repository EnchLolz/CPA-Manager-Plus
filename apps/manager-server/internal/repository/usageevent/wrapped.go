package usageevent

import (
	"container/heap"
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const maxWrappedSubstitutionPairs = 8

// WrappedLongestRequestRow holds the single longest successful request observed
// in retained raw usage_events for the requested window.
type WrappedLongestRequestRow struct {
	TimestampMS     int64
	LatencyMS       int64
	TTFTMS          int64
	Model           string
	OutputTokens    int64
	ReasoningTokens int64
}

// WrappedMomentRow captures a single notable successful request timestamp and
// token footprint (e.g. first request of the year, latest late-night request,
// or largest single-request token volume).
type WrappedMomentRow struct {
	TimestampMS  int64
	Model        string
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
}

// WrappedEffortSummaryRow captures request-side reasoning_effort distribution
// over retained successful raw events.
type WrappedEffortSummaryRow struct {
	TotalSuccessRequests int64
	ObservedRequests     int64
	TopEffortRequests    int64
	ObservedTokens       int64
	TopEffortTokens      int64
}

// WrappedSubstitutionPairRow counts requests where actual resolved/response
// model differed from the requested model.
type WrappedSubstitutionPairRow struct {
	RequestedModel string
	ActualModel    string
	Calls          int64
}

// WrappedConcurrencyResult reports peak overlapping in-flight requests computed
// via bounded streaming min-heap sweep over [timestamp_ms, timestamp_ms + latency_ms).
type WrappedConcurrencyResult struct {
	Peak                 int
	PeakAtMS             int64
	SampledRequests      int64
	TruncatedByWorkLimit bool
}

// WrappedBurstTraceRow captures one de-identified request lifespan overlapping
// the peak-concurrency 60-second window. Never carries prompts, credentials, or fail_body.
type WrappedBurstTraceRow struct {
	OffsetMS        int64
	DurationMS      int64
	TTFTMS          int64
	Model           string
	OutputTokens    int64
	Failed          bool
	ContinuesBefore bool
	ContinuesAfter  bool
	ActiveAtPeak    bool
}

// WrappedPeakMinuteBurstRow bundles bounded de-identified lifespans overlapping peak concurrency.
type WrappedPeakMinuteBurstRow struct {
	WindowStartMS          int64
	WindowEndMS            int64
	PeakAtMS               int64
	PeakCount              int
	TotalInWindow          int
	WindowStartedCount     int
	WindowOverlappingCount int
	Sampled                bool
	TruncatedByWorkLimit   bool
	Traces                 []WrappedBurstTraceRow
}

// WrappedPeakDayCluesRow captures privacy-safe memory cues for the busiest
// calendar day: dominant client category, top 2 models, and densest 2-hour block.
type WrappedPeakDayCluesRow struct {
	Date            string
	TopClient       string
	TopModels       []string
	PeakWindowStart int
	PeakWindowEnd   int
	Calls           int64
}

// WrappedRawHighlights bundles bounded highlights extracted from retained raw
// usage_events inside a single read-only SQLite snapshot.
type WrappedRawHighlights struct {
	LongestRequest        *WrappedLongestRequestRow
	FirstRequest          *WrappedMomentRow
	LatestNightRequest    *WrappedMomentRow
	BiggestRequest        *WrappedMomentRow
	Effort                WrappedEffortSummaryRow
	TotalSubstitutedCalls int64
	SubstitutionPairs     []WrappedSubstitutionPairRow
	Concurrency           WrappedConcurrencyResult
	PeakMinuteBurst       *WrappedPeakMinuteBurstRow
}

type int64MinHeap []int64

func (h int64MinHeap) Len() int           { return len(h) }
func (h int64MinHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h int64MinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *int64MinHeap) Push(x any)        { *h = append(*h, x.(int64)) }
func (h *int64MinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// QueryWrappedRawHighlightsTx runs bounded indexed highlight queries over
// retained usage_events inside tx. Never scans unbounded history or loads raw
// event bodies/headers into memory.
func QueryWrappedRawHighlightsTx(
	ctx context.Context,
	tx *sql.Tx,
	fromMS int64,
	toMS int64,
	apiKeyHash string,
	loc *time.Location,
	maxConcurrencySamples int,
) (WrappedRawHighlights, error) {
	if loc == nil {
		loc = time.UTC
	}
	result := WrappedRawHighlights{
		SubstitutionPairs: []WrappedSubstitutionPairRow{},
	}

	baseConds := []string{"timestamp_ms >= ?", "timestamp_ms < ?"}
	baseArgs := []any{fromMS, toMS}
	if trimmed := strings.TrimSpace(apiKeyHash); trimmed != "" {
		baseConds = append(baseConds, "api_key_hash = ?")
		baseArgs = append(baseArgs, trimmed)
	}
	whereSuccess := strings.Join(append(append([]string(nil), baseConds...), "failed = 0"), " and ")

	analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")
	requestedModelExpr := "lower(trim(" + analyticsModelExpr + "))"

	// 1. Longest single successful request (top-1 only).
	longestQuery := fmt.Sprintf(`select
		timestamp_ms,
		latency_ms,
		coalesce(ttft_ms, 0),
		%s,
		coalesce(output_tokens, 0),
		coalesce(reasoning_tokens, 0)
	from usage_events
	where %s and latency_ms > 0
	order by latency_ms desc, timestamp_ms asc
	limit 1`, analyticsModelExpr, whereSuccess)
	var longest WrappedLongestRequestRow
	err := tx.QueryRowContext(ctx, longestQuery, baseArgs...).Scan(
		&longest.TimestampMS,
		&longest.LatencyMS,
		&longest.TTFTMS,
		&longest.Model,
		&longest.OutputTokens,
		&longest.ReasoningTokens,
	)
	if err == nil {
		result.LongestRequest = &longest
	} else if err != sql.ErrNoRows {
		return WrappedRawHighlights{}, err
	}

	// 1b. First successful request in the retained window (top-1 indexed scan).
	firstQuery := fmt.Sprintf(`select
		timestamp_ms,
		%s,
		coalesce(input_tokens, 0),
		coalesce(output_tokens, 0),
		coalesce(total_tokens, 0)
	from usage_events
	where %s
	order by timestamp_ms asc, id asc
	limit 1`, analyticsModelExpr, whereSuccess)
	var firstRow WrappedMomentRow
	if err := tx.QueryRowContext(ctx, firstQuery, baseArgs...).Scan(
		&firstRow.TimestampMS,
		&firstRow.Model,
		&firstRow.InputTokens,
		&firstRow.OutputTokens,
		&firstRow.TotalTokens,
	); err == nil {
		result.FirstRequest = &firstRow
	} else if err != sql.ErrNoRows {
		return WrappedRawHighlights{}, err
	}

	// 1c. Largest single successful request by total_tokens (top-1).
	biggestQuery := fmt.Sprintf(`select
		timestamp_ms,
		%s,
		coalesce(input_tokens, 0),
		coalesce(output_tokens, 0),
		coalesce(total_tokens, 0)
	from usage_events
	where %s and total_tokens > 0
	order by total_tokens desc, timestamp_ms asc
	limit 1`, analyticsModelExpr, whereSuccess)
	var biggestRow WrappedMomentRow
	if err := tx.QueryRowContext(ctx, biggestQuery, baseArgs...).Scan(
		&biggestRow.TimestampMS,
		&biggestRow.Model,
		&biggestRow.InputTokens,
		&biggestRow.OutputTokens,
		&biggestRow.TotalTokens,
	); err == nil {
		result.BiggestRequest = &biggestRow
	} else if err != sql.ErrNoRows {
		return WrappedRawHighlights{}, err
	}

	// 2. Request-side reasoning_effort distribution over retained successful events.
	effortQuery := fmt.Sprintf(`select
		count(*),
		coalesce(sum(case when trim(coalesce(reasoning_effort, '')) != '' then 1 else 0 end), 0),
		coalesce(sum(case when lower(trim(coalesce(reasoning_effort, ''))) in ('high', 'xhigh', 'max') then 1 else 0 end), 0),
		coalesce(sum(case when trim(coalesce(reasoning_effort, '')) != '' then coalesce(total_tokens, 0) else 0 end), 0),
		coalesce(sum(case when lower(trim(coalesce(reasoning_effort, ''))) in ('high', 'xhigh', 'max') then coalesce(total_tokens, 0) else 0 end), 0)
	from usage_events
	where %s`, whereSuccess)
	if err := tx.QueryRowContext(ctx, effortQuery, baseArgs...).Scan(
		&result.Effort.TotalSuccessRequests,
		&result.Effort.ObservedRequests,
		&result.Effort.TopEffortRequests,
		&result.Effort.ObservedTokens,
		&result.Effort.TopEffortTokens,
	); err != nil {
		return WrappedRawHighlights{}, err
	}

	// 3. Model substitutions (requested != actual resolved/response model).
	actualModelExpr := "lower(trim(" + usageidentity.SQLAnalyticsModelExpression("response_model") + "))"
	substCond := fmt.Sprintf("%s and %s != '' and %s != '' and %s != %s",
		whereSuccess, actualModelExpr, requestedModelExpr, requestedModelExpr, actualModelExpr)
	totalSubstQuery := fmt.Sprintf(`select count(*) from usage_events where %s`, substCond)
	if err := tx.QueryRowContext(ctx, totalSubstQuery, baseArgs...).Scan(&result.TotalSubstitutedCalls); err != nil {
		return WrappedRawHighlights{}, err
	}
	if result.TotalSubstitutedCalls > 0 {
		pairsQuery := fmt.Sprintf(`select
			%s as req_model,
			%s as actual_model,
			count(*) as calls
		from usage_events
		where %s
		group by req_model, actual_model
		order by calls desc, req_model asc, actual_model asc
		limit %d`, requestedModelExpr, actualModelExpr, substCond, maxWrappedSubstitutionPairs)
		rows, err := tx.QueryContext(ctx, pairsQuery, baseArgs...)
		if err != nil {
			return WrappedRawHighlights{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var pair WrappedSubstitutionPairRow
			if err := rows.Scan(&pair.RequestedModel, &pair.ActualModel, &pair.Calls); err != nil {
				return WrappedRawHighlights{}, err
			}
			result.SubstitutionPairs = append(result.SubstitutionPairs, pair)
		}
		if err := rows.Err(); err != nil {
			return WrappedRawHighlights{}, err
		}
	}

	// 4. Streaming min-heap peak concurrency (O(K) memory where K = peak active)
	// plus single-pass late-night (00:00-05:29 local clock) watermark detection.
	concQuery := fmt.Sprintf(`select timestamp_ms, latency_ms, failed
	from usage_events
	where %s and latency_ms > 0
	order by timestamp_ms asc, id asc`, strings.Join(baseConds, " and "))
	concRows, err := tx.QueryContext(ctx, concQuery, baseArgs...)
	if err != nil {
		return WrappedRawHighlights{}, err
	}
	defer concRows.Close()

	activeEnds := &int64MinHeap{}
	heap.Init(activeEnds)
	var sampled int64
	peak := 0
	var peakAtMS int64
	var maxObservedLatencyMS int64
	truncated := false
	bestNightMins := -1
	var bestNightTS int64
	for concRows.Next() {
		if err := ctx.Err(); err != nil {
			return WrappedRawHighlights{}, err
		}
		if maxConcurrencySamples > 0 && sampled >= int64(maxConcurrencySamples) {
			truncated = true
			break
		}
		var startMS, latencyMS int64
		var failed int
		if err := concRows.Scan(&startMS, &latencyMS, &failed); err != nil {
			return WrappedRawHighlights{}, err
		}
		if failed == 0 {
			lt := time.UnixMilli(startMS).In(loc)
			mins := lt.Hour()*60 + lt.Minute()
			if mins >= 0 && mins < 5*60+30 {
				if mins > bestNightMins || (mins == bestNightMins && startMS > bestNightTS) {
					bestNightMins = mins
					bestNightTS = startMS
				}
			}
		}
		if latencyMS <= 0 {
			continue
		}
		latencyMS = min(latencyMS, toMS-startMS)
		if latencyMS > maxObservedLatencyMS {
			maxObservedLatencyMS = latencyMS
		}
		sampled++
		for activeEnds.Len() > 0 && (*activeEnds)[0] <= startMS {
			heap.Pop(activeEnds)
		}
		heap.Push(activeEnds, startMS+latencyMS)
		if activeEnds.Len() > peak {
			peak = activeEnds.Len()
			peakAtMS = startMS
		}
	}
	if err := concRows.Err(); err != nil {
		return WrappedRawHighlights{}, err
	}
	result.Concurrency = WrappedConcurrencyResult{
		Peak:                 peak,
		PeakAtMS:             peakAtMS,
		SampledRequests:      sampled,
		TruncatedByWorkLimit: truncated,
	}

	if bestNightTS > 0 {
		nightArgs := append(append([]any(nil), baseArgs...), bestNightTS)
		nightQuery := fmt.Sprintf(`select
			timestamp_ms,
			%s,
			coalesce(input_tokens, 0),
			coalesce(output_tokens, 0),
			coalesce(total_tokens, 0)
		from usage_events
		where %s and timestamp_ms = ?
		order by id asc
		limit 1`, analyticsModelExpr, whereSuccess)
		var nightRow WrappedMomentRow
		if err := tx.QueryRowContext(ctx, nightQuery, nightArgs...).Scan(
			&nightRow.TimestampMS,
			&nightRow.Model,
			&nightRow.InputTokens,
			&nightRow.OutputTokens,
			&nightRow.TotalTokens,
		); err == nil {
			result.LatestNightRequest = &nightRow
		} else if err != sql.ErrNoRows {
			return WrappedRawHighlights{}, err
		}
	}

	// 5. Bounded 60-second de-identified micro-window overlapping peak concurrency.
	// Uses an exact lookback bound from maxObservedLatencyMS so requests that
	// started before winStart and remained in-flight across [winStart, winEnd)
	// are faithfully included with continues_before / active_at_peak flags.
	if peak > 0 && peakAtMS > 0 {
		winStart := max(fromMS, peakAtMS-15_000)
		winEnd := min(toMS, winStart+60_000)
		if winEnd-winStart < 60_000 {
			winStart = max(fromMS, winEnd-60_000)
		}
		lookbackMS := maxObservedLatencyMS
		if lookbackMS < 60_000 {
			lookbackMS = 60_000
		}
		lookbackStart := max(fromMS, winStart-lookbackMS)
		overlapConds := []string{
			"timestamp_ms >= ?",
			"timestamp_ms < ?",
			"latency_ms > 0",
			"(timestamp_ms + latency_ms) > ?",
		}
		overlapArgs := []any{lookbackStart, winEnd, winStart}
		if trimmed := strings.TrimSpace(apiKeyHash); trimmed != "" {
			overlapConds = append(overlapConds, "api_key_hash = ?")
			overlapArgs = append(overlapArgs, trimmed)
		}
		whereOverlap := strings.Join(overlapConds, " and ")

		const maxBurstScan = 4000
		const maxBurstTraces = 120
		traceQuery := fmt.Sprintf(`select
			timestamp_ms,
			latency_ms,
			coalesce(ttft_ms, 0),
			%s,
			coalesce(output_tokens, 0),
			failed
		from usage_events
		where %s
		order by timestamp_ms asc, id asc
		limit %d`, analyticsModelExpr, whereOverlap, maxBurstScan+1)
		traceRows, err := tx.QueryContext(ctx, traceQuery, overlapArgs...)
		if err != nil {
			return WrappedRawHighlights{}, err
		}
		defer traceRows.Close()

		var startedCount int
		var overlappingCount int
		peakTraces := make([]WrappedBurstTraceRow, 0, min(peak, maxBurstTraces))
		otherTraces := make([]WrappedBurstTraceRow, 0, maxBurstTraces)
		burstTruncated := truncated
		winSpanMS := max(int64(1), winEnd-winStart)

		for traceRows.Next() {
			if overlappingCount >= maxBurstScan {
				burstTruncated = true
				break
			}
			var tsMS, latMS, ttftMS, outTok int64
			var modelName string
			var failedInt int
			if err := traceRows.Scan(&tsMS, &latMS, &ttftMS, &modelName, &outTok, &failedInt); err != nil {
				return WrappedRawHighlights{}, err
			}
			if latMS <= 0 {
				continue
			}
			endMS := min(toMS, tsMS+latMS)
			if endMS <= winStart || tsMS >= winEnd {
				continue
			}
			overlappingCount++
			if tsMS >= winStart && tsMS < winEnd {
				startedCount++
			}
			continuesBefore := tsMS < winStart
			continuesAfter := endMS > winEnd
			activeAtPeak := tsMS <= peakAtMS && endMS > peakAtMS
			clippedStart := max(winStart, tsMS)
			clippedEnd := min(winEnd, endMS)
			clippedDur := max(int64(1), clippedEnd-clippedStart)
			if clippedDur > winSpanMS {
				clippedDur = winSpanMS
			}
			cleanTTFT := int64(0)
			if !continuesBefore && ttftMS > 0 && ttftMS <= latMS {
				cleanTTFT = min(ttftMS, clippedDur)
			}
			row := WrappedBurstTraceRow{
				OffsetMS:        clippedStart - winStart,
				DurationMS:      clippedDur,
				TTFTMS:          cleanTTFT,
				Model:           strings.TrimSpace(modelName),
				OutputTokens:    max(0, outTok),
				Failed:          failedInt != 0,
				ContinuesBefore: continuesBefore,
				ContinuesAfter:  continuesAfter,
				ActiveAtPeak:    activeAtPeak,
			}
			if activeAtPeak {
				peakTraces = append(peakTraces, row)
			} else {
				otherTraces = append(otherTraces, row)
			}
		}
		if err := traceRows.Err(); err != nil {
			return WrappedRawHighlights{}, err
		}

		// Prioritize true peak-concurrent participants first, then evenly
		// sample remaining overlapping traces so the visual burst is faithful.
		traces := make([]WrappedBurstTraceRow, 0, min(overlappingCount, maxBurstTraces))
		isSampled := false
		if len(peakTraces) <= maxBurstTraces {
			traces = append(traces, peakTraces...)
			rem := maxBurstTraces - len(traces)
			if len(otherTraces) <= rem {
				traces = append(traces, otherTraces...)
			} else if rem > 0 {
				isSampled = true
				for i := 0; i < rem; i++ {
					idx := i * len(otherTraces) / rem
					traces = append(traces, otherTraces[idx])
				}
			} else if len(otherTraces) > 0 {
				isSampled = true
			}
		} else {
			isSampled = true
			for i := 0; i < maxBurstTraces; i++ {
				idx := i * len(peakTraces) / maxBurstTraces
				traces = append(traces, peakTraces[idx])
			}
		}
		if len(traces) > 0 {
			result.PeakMinuteBurst = &WrappedPeakMinuteBurstRow{
				WindowStartMS:          winStart,
				WindowEndMS:            winEnd,
				PeakAtMS:               peakAtMS,
				PeakCount:              peak,
				TotalInWindow:          startedCount,
				WindowStartedCount:     startedCount,
				WindowOverlappingCount: overlappingCount,
				Sampled:                isSampled,
				TruncatedByWorkLimit:   burstTruncated,
				Traces:                 traces,
			}
		}
	}

	return result, nil
}

// QueryWrappedPeakDayCluesTx extracts privacy-safe memory clues for one local
// calendar date (YYYY-MM-DD) inside [fromMS, toMS) using bounded indexed queries.
func QueryWrappedPeakDayCluesTx(
	ctx context.Context,
	tx *sql.Tx,
	dayDate string,
	fromMS int64,
	toMS int64,
	apiKeyHash string,
	loc *time.Location,
) (*WrappedPeakDayCluesRow, error) {
	trimmedDate := strings.TrimSpace(dayDate)
	if trimmedDate == "" {
		return nil, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	parsedDay, err := time.ParseInLocation("2006-01-02", trimmedDate, loc)
	if err != nil {
		return nil, nil
	}
	dayStartMS := max(fromMS, parsedDay.UnixMilli())
	dayEndMS := min(toMS, parsedDay.AddDate(0, 0, 1).UnixMilli())
	if dayEndMS <= dayStartMS {
		return nil, nil
	}

	conds := []string{"timestamp_ms >= ?", "timestamp_ms < ?", "failed = 0"}
	args := []any{dayStartMS, dayEndMS}
	if trimmed := strings.TrimSpace(apiKeyHash); trimmed != "" {
		conds = append(conds, "api_key_hash = ?")
		args = append(args, trimmed)
	}
	whereClause := strings.Join(conds, " and ")
	analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")

	// 1. Top 2 models on the peak day.
	modelQuery := fmt.Sprintf(`select
		%s as model_name,
		coalesce(sum(total_tokens), 0) as tok
	from usage_events
	where %s
	group by model_name
	having trim(model_name) != ''
	order by tok desc, model_name asc
	limit 2`, analyticsModelExpr, whereClause)
	modelRows, err := tx.QueryContext(ctx, modelQuery, args...)
	if err != nil {
		return nil, err
	}
	defer modelRows.Close()
	topModels := make([]string, 0, 2)
	for modelRows.Next() {
		var m string
		var tok int64
		if err := modelRows.Scan(&m, &tok); err != nil {
			return nil, err
		}
		if strings.TrimSpace(m) != "" {
			topModels = append(topModels, strings.TrimSpace(m))
		}
	}
	if err := modelRows.Err(); err != nil {
		return nil, err
	}

	// 2. Hourly token distribution on the peak day to locate densest 2-hour block.
	var hourly [24]int64
	var calls int64
	hourQuery := fmt.Sprintf(`select timestamp_ms, coalesce(total_tokens, 0)
	from usage_events
	where %s`, whereClause)
	hourRows, err := tx.QueryContext(ctx, hourQuery, args...)
	if err != nil {
		return nil, err
	}
	defer hourRows.Close()
	for hourRows.Next() {
		var tsMS, tok int64
		if err := hourRows.Scan(&tsMS, &tok); err != nil {
			return nil, err
		}
		h := time.UnixMilli(tsMS).In(loc).Hour()
		if h >= 0 && h < 24 {
			hourly[h] += max(tok, int64(1))
		}
		calls++
	}
	if err := hourRows.Err(); err != nil {
		return nil, err
	}
	if calls == 0 {
		return nil, nil
	}

	bestStart := 0
	var bestSum int64 = -1
	for h := 0; h < 24; h++ {
		nextH := h + 1
		sum := hourly[h]
		if nextH < 24 {
			sum += hourly[nextH]
		}
		if sum > bestSum {
			bestSum = sum
			bestStart = h
		}
	}
	bestEnd := min(24, bestStart+2)

	// 3. Dominant sanitized client category on that exact day.
	clientFilter := AnalyticsFilter{
		FromMS:        dayStartMS,
		ToMS:          dayEndMS,
		IncludeFailed: false,
	}
	if trimmed := strings.TrimSpace(apiKeyHash); trimmed != "" {
		clientFilter.APIKeyHashes = []string{trimmed}
	}
	dayClients, err := QueryClientCategoriesTx(ctx, tx, clientFilter, 0)
	if err != nil {
		return nil, err
	}
	topClient := ""
	for _, c := range dayClients {
		if c.Category != "" && c.Category != "other" && c.Category != "unknown" {
			topClient = c.Category
			break
		}
	}
	if topClient == "" && len(dayClients) > 0 {
		topClient = dayClients[0].Category
	}

	return &WrappedPeakDayCluesRow{
		Date:            trimmedDate,
		TopClient:       topClient,
		TopModels:       topModels,
		PeakWindowStart: bestStart,
		PeakWindowEnd:   bestEnd,
		Calls:           calls,
	}, nil
}
