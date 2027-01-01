package usageevent

import (
	"container/heap"
	"context"
	"database/sql"
	"fmt"
	"sort"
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

// WrappedHighlightsBundle returns retained counts, client categories, raw
// highlights, and optional peak-day clues computed in one streaming scan of
// usage_events so multi-GB databases avoid repeated full-year table scans.
type WrappedHighlightsBundle struct {
	RetainedRequests     int64
	FirstRetainedMS      *int64
	TruncatedByWorkLimit bool
	Clients              []ClientCategoryAggregate
	Highlights           WrappedRawHighlights
	PeakDayClues         *WrappedPeakDayCluesRow
}

// WrappedHighlightsScanOptions bounds single-pass raw usage_events scanning so
// multi-million-row databases degrade gracefully instead of hitting HTTP timeouts.
type WrappedHighlightsScanOptions struct {
	MaxConcurrencySamples      int
	ClientPrefixCandidateLimit int
	PeakDayDate                string
	MaxScanDuration            time.Duration
	MaxScanRows                int64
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
	bundle, err := QueryWrappedHighlightsBundleTx(
		ctx,
		tx,
		fromMS,
		toMS,
		apiKeyHash,
		loc,
		maxConcurrencySamples,
		0,
		"",
	)
	if err != nil {
		return WrappedRawHighlights{}, err
	}
	return bundle.Highlights, nil
}

// QueryWrappedHighlightsBundleTx computes retained counts, client categories,
// raw highlights, and optional peak-day clues in a single ordered streaming scan
// over usage_events (never reading raw_json or fail_body), followed only by the
// bounded 60-second peak-minute burst lookup.
func QueryWrappedHighlightsBundleTx(
	ctx context.Context,
	tx *sql.Tx,
	fromMS int64,
	toMS int64,
	apiKeyHash string,
	loc *time.Location,
	maxConcurrencySamples int,
	clientPrefixCandidateLimit int,
	peakDayDate string,
) (WrappedHighlightsBundle, error) {
	return QueryWrappedHighlightsBundleWithOptionsTx(
		ctx,
		tx,
		fromMS,
		toMS,
		apiKeyHash,
		loc,
		WrappedHighlightsScanOptions{
			MaxConcurrencySamples:      maxConcurrencySamples,
			ClientPrefixCandidateLimit: clientPrefixCandidateLimit,
			PeakDayDate:                peakDayDate,
		},
	)
}

// QueryWrappedHighlightsBundleWithOptionsTx runs the single-pass streaming scan
// over retained usage_events with optional wall-clock and row work budgets so
// ultra-large databases return partial highlights cleanly instead of timing out.
func QueryWrappedHighlightsBundleWithOptionsTx(
	ctx context.Context,
	tx *sql.Tx,
	fromMS int64,
	toMS int64,
	apiKeyHash string,
	loc *time.Location,
	opts WrappedHighlightsScanOptions,
) (WrappedHighlightsBundle, error) {
	maxConcurrencySamples := opts.MaxConcurrencySamples
	clientPrefixCandidateLimit := opts.ClientPrefixCandidateLimit
	peakDayDate := opts.PeakDayDate
	var scanDeadline time.Time
	if opts.MaxScanDuration > 0 {
		scanDeadline = time.Now().Add(opts.MaxScanDuration)
	}
	if loc == nil {
		loc = time.UTC
	}
	bundle := WrappedHighlightsBundle{
		Clients: []ClientCategoryAggregate{},
		Highlights: WrappedRawHighlights{
			SubstitutionPairs: []WrappedSubstitutionPairRow{},
		},
	}

	baseConds := []string{"timestamp_ms >= ?", "timestamp_ms < ?"}
	baseArgs := []any{fromMS, toMS}
	if trimmed := strings.TrimSpace(apiKeyHash); trimmed != "" {
		baseConds = append(baseConds, "api_key_hash = ?")
		baseArgs = append(baseArgs, trimmed)
	}

	// Optional single-day bounds for peak-day clues computed inline during the scan.
	trimmedPeakDate := strings.TrimSpace(peakDayDate)
	var hasPeakDay bool
	var peakDayStartMS, peakDayEndMS int64
	if trimmedPeakDate != "" {
		if parsedDay, err := time.ParseInLocation("2006-01-02", trimmedPeakDate, loc); err == nil {
			peakDayStartMS = max(fromMS, parsedDay.UnixMilli())
			peakDayEndMS = min(toMS, parsedDay.AddDate(0, 0, 1).UnixMilli())
			hasPeakDay = peakDayEndMS > peakDayStartMS
		}
	}

	scanQuery := fmt.Sprintf(`select
		timestamp_ms,
		failed,
		coalesce(latency_ms, 0),
		coalesce(ttft_ms, 0),
		coalesce(input_tokens, 0),
		coalesce(output_tokens, 0),
		coalesce(reasoning_tokens, 0),
		coalesce(total_tokens, 0),
		coalesce(model, ''),
		coalesce(requested_model, ''),
		coalesce(response_model, ''),
		coalesce(reasoning_effort, ''),
		coalesce(client_category, ''),
		coalesce(user_agent, '')
	from usage_events
	where %s
	order by timestamp_ms asc, id asc`, strings.Join(baseConds, " and "))

	rows, err := tx.QueryContext(ctx, scanQuery, baseArgs...)
	if err != nil {
		return WrappedHighlightsBundle{}, err
	}
	defer rows.Close()

	type clientBucket struct {
		agg      ClientCategoryAggregate
		uaCounts map[string]int64
	}
	type substPairKey struct {
		req    string
		actual string
	}

	const maxUniqueUAsPerCategory = 2048
	collectClients := clientPrefixCandidateLimit >= 0
	clientBuckets := make(map[string]*clientBucket, 12)
	substCounts := make(map[substPairKey]int64, 16)

	var (
		retainedRequests     int64
		firstRetainedMS      int64
		hasFirstRetained     bool
		longest              *WrappedLongestRequestRow
		firstRow             *WrappedMomentRow
		biggestRow           *WrappedMomentRow
		latestNightRow       *WrappedMomentRow
		bestNightMins        = -1
		bestNightTS          int64
		effort               WrappedEffortSummaryRow
		totalSubstituted     int64
		sampled              int64
		peak                 int
		peakAtMS             int64
		maxObservedLatencyMS int64
		truncated            bool

		peakDayCalls       int64
		peakDayHourly      [24]int64
		peakDayModelTokens = make(map[string]int64, 16)
		peakDayClients     = make(map[string]int64, 8)
	)

	activeEnds := &int64MinHeap{}
	heap.Init(activeEnds)

	var rowCount int
	var truncatedByScanBudget bool
	for rows.Next() {
		rowCount++
		if opts.MaxScanRows > 0 && retainedRequests >= opts.MaxScanRows {
			truncatedByScanBudget = true
			truncated = true
			break
		}
		if rowCount&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return WrappedHighlightsBundle{}, err
			}
			if !scanDeadline.IsZero() && time.Now().After(scanDeadline) {
				truncatedByScanBudget = true
				truncated = true
				break
			}
		}

		var (
			tsMS, latencyMS, ttftMS                     int64
			inputTok, outputTok, reasoningTok, totalTok int64
			failedInt                                   int
			modelRaw, reqModelRaw, respModelRaw         string
			effortRaw, clientCatRaw, uaRaw              string
		)
		if err := rows.Scan(
			&tsMS,
			&failedInt,
			&latencyMS,
			&ttftMS,
			&inputTok,
			&outputTok,
			&reasoningTok,
			&totalTok,
			&modelRaw,
			&reqModelRaw,
			&respModelRaw,
			&effortRaw,
			&clientCatRaw,
			&uaRaw,
		); err != nil {
			return WrappedHighlightsBundle{}, err
		}

		retainedRequests++
		if !hasFirstRetained {
			hasFirstRetained = true
			firstRetainedMS = tsMS
		}

		category := strings.ToLower(strings.TrimSpace(clientCatRaw))
		if category == "" {
			category = "unknown"
		}
		if collectClients {
			b := clientBuckets[category]
			if b == nil {
				b = &clientBucket{
					agg: ClientCategoryAggregate{Category: category},
				}
				if clientPrefixCandidateLimit > 0 {
					b.uaCounts = make(map[string]int64, 16)
				}
				clientBuckets[category] = b
			}
			b.agg.Calls++
			if failedInt != 0 {
				b.agg.FailedCalls++
			}
			b.agg.TotalTokens += totalTok
			if latencyMS > 0 {
				b.agg.LatencySumMS += latencyMS
				b.agg.LatencySamples++
			}
			if clientPrefixCandidateLimit > 0 {
				if ua := strings.TrimSpace(uaRaw); ua != "" {
					if _, exists := b.uaCounts[ua]; exists || len(b.uaCounts) < maxUniqueUAsPerCategory {
						b.uaCounts[ua]++
					}
				}
			}
		}

		if failedInt == 0 {
			analyticsModel := usageidentity.AnalyticsModelForRequest(modelRaw, reqModelRaw)
			if firstRow == nil {
				firstRow = &WrappedMomentRow{
					TimestampMS:  tsMS,
					Model:        analyticsModel,
					InputTokens:  inputTok,
					OutputTokens: outputTok,
					TotalTokens:  totalTok,
				}
			}
			if latencyMS > 0 && (longest == nil || latencyMS > longest.LatencyMS) {
				longest = &WrappedLongestRequestRow{
					TimestampMS:     tsMS,
					LatencyMS:       latencyMS,
					TTFTMS:          ttftMS,
					Model:           analyticsModel,
					OutputTokens:    outputTok,
					ReasoningTokens: reasoningTok,
				}
			}
			if totalTok > 0 && (biggestRow == nil || totalTok > biggestRow.TotalTokens) {
				biggestRow = &WrappedMomentRow{
					TimestampMS:  tsMS,
					Model:        analyticsModel,
					InputTokens:  inputTok,
					OutputTokens: outputTok,
					TotalTokens:  totalTok,
				}
			}

			lt := time.UnixMilli(tsMS).In(loc)
			mins := lt.Hour()*60 + lt.Minute()
			if mins >= 0 && mins < 5*60+30 {
				if mins > bestNightMins || (mins == bestNightMins && tsMS > bestNightTS) {
					bestNightMins = mins
					bestNightTS = tsMS
					latestNightRow = &WrappedMomentRow{
						TimestampMS:  tsMS,
						Model:        analyticsModel,
						InputTokens:  inputTok,
						OutputTokens: outputTok,
						TotalTokens:  totalTok,
					}
				}
			}

			effort.TotalSuccessRequests++
			if eff := strings.ToLower(strings.TrimSpace(effortRaw)); eff != "" {
				effort.ObservedRequests++
				effort.ObservedTokens += totalTok
				if eff == "high" || eff == "xhigh" || eff == "max" {
					effort.TopEffortRequests++
					effort.TopEffortTokens += totalTok
				}
			}

			if respModelRaw != "" {
				reqLower := strings.ToLower(strings.TrimSpace(analyticsModel))
				actualLower := strings.ToLower(strings.TrimSpace(usageidentity.AnalyticsModel(respModelRaw)))
				if reqLower != "" && actualLower != "" && reqLower != actualLower {
					totalSubstituted++
					substCounts[substPairKey{req: reqLower, actual: actualLower}]++
				}
			}

			if hasPeakDay && tsMS >= peakDayStartMS && tsMS < peakDayEndMS {
				peakDayCalls++
				if mTrim := strings.TrimSpace(analyticsModel); mTrim != "" {
					peakDayModelTokens[mTrim] += totalTok
				}
				if h := lt.Hour(); h >= 0 && h < 24 {
					peakDayHourly[h] += max(totalTok, int64(1))
				}
				peakDayClients[category]++
			}
		}

		if latencyMS > 0 {
			if maxConcurrencySamples > 0 && sampled >= int64(maxConcurrencySamples) {
				truncated = true
			} else {
				cappedLat := min(latencyMS, toMS-tsMS)
				if cappedLat > maxObservedLatencyMS {
					maxObservedLatencyMS = cappedLat
				}
				sampled++
				for activeEnds.Len() > 0 && (*activeEnds)[0] <= tsMS {
					heap.Pop(activeEnds)
				}
				heap.Push(activeEnds, tsMS+cappedLat)
				if activeEnds.Len() > peak {
					peak = activeEnds.Len()
					peakAtMS = tsMS
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return WrappedHighlightsBundle{}, err
	}
	// Close cursor explicitly before running bounded PeakMinuteBurst lookup in the same tx.
	_ = rows.Close()

	bundle.RetainedRequests = retainedRequests
	bundle.TruncatedByWorkLimit = truncatedByScanBudget || truncated
	if hasFirstRetained {
		v := firstRetainedMS
		bundle.FirstRetainedMS = &v
	}

	if collectClients && len(clientBuckets) > 0 {
		clients := make([]ClientCategoryAggregate, 0, len(clientBuckets))
		for _, b := range clientBuckets {
			if clientPrefixCandidateLimit > 0 && len(b.uaCounts) > 0 {
				type uaFreq struct {
					ua  string
					cnt int64
				}
				list := make([]uaFreq, 0, len(b.uaCounts))
				for ua, cnt := range b.uaCounts {
					list = append(list, uaFreq{ua: ua, cnt: cnt})
				}
				sort.Slice(list, func(i, j int) bool {
					if list[i].cnt != list[j].cnt {
						return list[i].cnt > list[j].cnt
					}
					return list[i].ua < list[j].ua
				})
				limit := min(clientPrefixCandidateLimit, len(list))
				samples := make([]string, 0, limit)
				for i := 0; i < limit; i++ {
					samples = append(samples, list[i].ua)
				}
				b.agg.UserAgentSamples = samples
			}
			clients = append(clients, b.agg)
		}
		sort.Slice(clients, func(i, j int) bool {
			if clients[i].Calls != clients[j].Calls {
				return clients[i].Calls > clients[j].Calls
			}
			return clients[i].Category < clients[j].Category
		})
		bundle.Clients = clients
	}

	pairs := make([]WrappedSubstitutionPairRow, 0, min(len(substCounts), maxWrappedSubstitutionPairs))
	if len(substCounts) > 0 {
		allPairs := make([]WrappedSubstitutionPairRow, 0, len(substCounts))
		for k, cnt := range substCounts {
			allPairs = append(allPairs, WrappedSubstitutionPairRow{
				RequestedModel: k.req,
				ActualModel:    k.actual,
				Calls:          cnt,
			})
		}
		sort.Slice(allPairs, func(i, j int) bool {
			if allPairs[i].Calls != allPairs[j].Calls {
				return allPairs[i].Calls > allPairs[j].Calls
			}
			if allPairs[i].RequestedModel != allPairs[j].RequestedModel {
				return allPairs[i].RequestedModel < allPairs[j].RequestedModel
			}
			return allPairs[i].ActualModel < allPairs[j].ActualModel
		})
		if len(allPairs) > maxWrappedSubstitutionPairs {
			allPairs = allPairs[:maxWrappedSubstitutionPairs]
		}
		pairs = allPairs
	}

	result := WrappedRawHighlights{
		LongestRequest:        longest,
		FirstRequest:          firstRow,
		LatestNightRequest:    latestNightRow,
		BiggestRequest:        biggestRow,
		Effort:                effort,
		TotalSubstitutedCalls: totalSubstituted,
		SubstitutionPairs:     pairs,
		Concurrency: WrappedConcurrencyResult{
			Peak:                 peak,
			PeakAtMS:             peakAtMS,
			SampledRequests:      sampled,
			TruncatedByWorkLimit: truncated,
		},
	}

	if hasPeakDay && peakDayCalls > 0 {
		type modelTok struct {
			name string
			tok  int64
		}
		mList := make([]modelTok, 0, len(peakDayModelTokens))
		for mName, tok := range peakDayModelTokens {
			mList = append(mList, modelTok{name: mName, tok: tok})
		}
		sort.Slice(mList, func(i, j int) bool {
			if mList[i].tok != mList[j].tok {
				return mList[i].tok > mList[j].tok
			}
			return mList[i].name < mList[j].name
		})
		topModels := make([]string, 0, 2)
		for i := 0; i < min(2, len(mList)); i++ {
			topModels = append(topModels, mList[i].name)
		}

		bestStart := 0
		var bestSum int64 = -1
		for h := 0; h < 24; h++ {
			sum := peakDayHourly[h]
			if h+1 < 24 {
				sum += peakDayHourly[h+1]
			}
			if sum > bestSum {
				bestSum = sum
				bestStart = h
			}
		}

		type catCalls struct {
			cat   string
			calls int64
		}
		cList := make([]catCalls, 0, len(peakDayClients))
		for cat, cnt := range peakDayClients {
			cList = append(cList, catCalls{cat: cat, calls: cnt})
		}
		sort.Slice(cList, func(i, j int) bool {
			if cList[i].calls != cList[j].calls {
				return cList[i].calls > cList[j].calls
			}
			return cList[i].cat < cList[j].cat
		})
		topClient := ""
		for _, c := range cList {
			if c.cat != "" && c.cat != "other" && c.cat != "unknown" {
				topClient = c.cat
				break
			}
		}
		if topClient == "" && len(cList) > 0 {
			topClient = cList[0].cat
		}

		bundle.PeakDayClues = &WrappedPeakDayCluesRow{
			Date:            trimmedPeakDate,
			TopClient:       topClient,
			TopModels:       topModels,
			PeakWindowStart: bestStart,
			PeakWindowEnd:   min(24, bestStart+2),
			Calls:           peakDayCalls,
		}
	}

	// Bounded 60-second de-identified micro-window overlapping peak concurrency.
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
		analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")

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
			return WrappedHighlightsBundle{}, err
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
				return WrappedHighlightsBundle{}, err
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
			return WrappedHighlightsBundle{}, err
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

	bundle.Highlights = result
	return bundle, nil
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
