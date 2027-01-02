package monitoring

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	maxCubeRows = 40000
	// Source rows can outnumber display groups due to billing and pricing bands.
	cubeSourceRowsPerGroupBudget = 4
	defaultAnalyticsQueryTimeout = 30 * time.Second
	cubeHourMS                   = int64(time.Hour / time.Millisecond)
	cubeQuarterHourMS            = usageeventrepo.AnalyticsCubeQuarterHourMS
	cubeAutoDayThresholdMS       = 14 * 24 * cubeHourMS
	earliestStoredCacheTTL       = 30 * time.Second
	cubeSourceCube               = "cube"
	cubeSourceRaw                = "raw"
	cubeGranularityAuto          = "auto"
	cubeGranularityHour          = "hour"
	cubeGranularityDay           = "day"
	cubeGranularityWeek          = "week"

	CubeCompareModePreviousSpan         = "previous_span"
	CubeCompareModeSameTimePreviousDay  = "same_time_previous_day"
	CubeCompareModeSameTimePreviousWeek = "same_time_previous_week"
)

var ErrCubeRowLimitExceeded = errors.New("analytics cube row limit exceeded")

var ErrAnalyticsQueryLimitExceeded = errors.New("analytics query exceeds work limits; narrow the time range or filters")

var AnalyticsCubeColumns = []string{
	"bucket_ms",             // 0
	"model_idx",             // 1
	"provider_idx",          // 2
	"api_key_idx",           // 3
	"credential_idx",        // 4
	"failed",                // 5
	"calls",                 // 6
	"input_tokens",          // 7
	"output_tokens",         // 8
	"reasoning_tokens",      // 9
	"uncached_input_tokens", // 10
	"cache_read_tokens",     // 11
	"cache_creation_tokens", // 12
	"regular_output_tokens", // 13
	"total_tokens",          // 14
	"cost_usd",              // 15
	"priced_calls",          // 16
	"latency_sum_ms",        // 17
	"latency_samples",       // 18
	"ttft_sum_ms",           // 19
	"ttft_samples",          // 20
	"stream_calls",          // 21
	"stream_output_tokens",  // 22
	"stream_decode_ms_sum",  // 23
}

type AnalyticsCubeRequest struct {
	FromMS            int64   `json:"from_ms"`
	ToMS              int64   `json:"to_ms"`
	Timezone          string  `json:"timezone,omitempty"`
	Granularity       string  `json:"granularity,omitempty"`
	IncludeComparison *bool   `json:"include_comparison,omitempty"`
	CompareMode       string  `json:"compare_mode,omitempty"`
	SearchQuery       string  `json:"search_query,omitempty"`
	SearchAPIKeyHash  string  `json:"search_api_key_hash,omitempty"`
	Filters           Filters `json:"filters,omitempty"`
}

type AnalyticsCubeWindow struct {
	FromMS               int64  `json:"from_ms"`
	ToMS                 int64  `json:"to_ms"`
	Timezone             string `json:"timezone"`
	RequestedGranularity string `json:"requested_granularity"`
	Granularity          string `json:"granularity"`
	Coarsened            bool   `json:"coarsened"`
	FirstStoredMS        *int64 `json:"first_stored_ms,omitempty"`
}

type AnalyticsCubePricing struct {
	PricingUnavailable       bool    `json:"pricing_unavailable"`
	PricedRequests           int64   `json:"priced_requests"`
	TotalRequests            int64   `json:"total_requests"`
	PricedRatio              float64 `json:"priced_ratio"`
	HistoricalBandingPartial bool    `json:"historical_banding_partial"`
	DegradedReason           string  `json:"degraded_reason,omitempty"`
}

type AnalyticsCubeDims struct {
	Models      []string `json:"models"`
	Providers   []string `json:"providers"`
	APIKeys     []string `json:"api_keys"`
	Credentials []string `json:"credentials"`
}

type AnalyticsCubeComparisonSeriesPoint struct {
	OffsetIndex  int      `json:"offset_index"`
	BucketMS     int64    `json:"bucket_ms"`
	Calls        int64    `json:"calls"`
	PricedCalls  int64    `json:"priced_calls"`
	TotalTokens  int64    `json:"total_tokens"`
	CostUSD      float64  `json:"cost_usd"`
	AvgLatencyMS *float64 `json:"avg_latency_ms"`
}

type AnalyticsCubeComparisonMetrics struct {
	CostUSD      AnalyticsComparisonMetric `json:"cost_usd"`
	TotalTokens  AnalyticsComparisonMetric `json:"total_tokens"`
	Calls        AnalyticsComparisonMetric `json:"calls"`
	AvgLatencyMS AnalyticsComparisonMetric `json:"avg_latency_ms"`
}

type AnalyticsCubeComparison struct {
	CompareMode   string                               `json:"compare_mode,omitempty"`
	Window        AnalyticsCubeWindow                  `json:"window"`
	Coverage      AnalyticsCoverage                    `json:"coverage"`
	Pricing       AnalyticsCubePricing                 `json:"pricing"`
	BaselineMode  string                               `json:"baseline_mode"`
	ActiveBuckets int                                  `json:"active_buckets"`
	Metrics       AnalyticsCubeComparisonMetrics       `json:"metrics"`
	Series        []AnalyticsCubeComparisonSeriesPoint `json:"series"`
}

type AnalyticsCubeResponse struct {
	GeneratedAtMS int64                    `json:"generated_at_ms"`
	Source        string                   `json:"source"`
	Window        AnalyticsCubeWindow      `json:"window"`
	Coverage      AnalyticsCoverage        `json:"coverage"`
	Pricing       AnalyticsCubePricing     `json:"pricing"`
	Dims          AnalyticsCubeDims        `json:"dims"`
	Columns       []string                 `json:"columns"`
	Rows          [][]any                  `json:"rows"`
	Comparison    *AnalyticsCubeComparison `json:"comparison,omitempty"`
}

type cubeWindowResult struct {
	source         string
	window         AnalyticsCubeWindow
	coverage       AnalyticsCoverage
	pricing        AnalyticsCubePricing
	dims           AnalyticsCubeDims
	rows           [][]any
	bucketSummary  map[int64]*cubeBucketTotals
	totals         cubeBucketTotals
	effectiveRange cubeTimeRange
}

type cubeBucketTotals struct {
	calls          int64
	pricedCalls    int64
	totalTokens    int64
	costUSD        float64
	latencySumMS   int64
	latencySamples int64
}

type cubeAggKey struct {
	bucketMS         int64
	analyticsModel   string
	provider         string
	apiKeyHash       string
	authFileSnapshot string
	failed           int
}

type cubeAggRow struct {
	key                 cubeAggKey
	calls               int64
	inputTokens         int64
	outputTokens        int64
	reasoningTokens     int64
	uncachedInputTokens int64
	cacheReadTokens     int64
	cacheCreationTokens int64
	regularOutputTokens int64
	totalTokens         int64
	costUSD             float64
	pricedCalls         int64
	latencySumMS        int64
	latencySamples      int64
	ttftSumMS           int64
	ttftSamples         int64
	streamCalls         int64
	streamOutputTokens  int64
	streamDecodeMSSum   int64
}

func (s *Service) AnalyticsCube(ctx context.Context, req AnalyticsCubeRequest) (*AnalyticsCubeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultAnalyticsQueryTimeout)
	defer cancel()
	if req.FromMS <= 0 || req.ToMS <= 0 || req.FromMS >= req.ToMS {
		return nil, errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
	}

	tzName, loc := resolveCubeLocation(req.Timezone)
	requestedGranularity := normalizeCubeGranularity(req.Granularity)
	includeComparison := true
	if req.IncludeComparison != nil {
		includeComparison = *req.IncludeComparison
	}
	rawFilter, _, err := s.buildAnalyticsFilter(ctx, buildCubeRawFilter(req, req.FromMS, req.ToMS))
	if err != nil {
		return nil, err
	}

	// Read prices and their corresponding cube/raw pricing bands in the same
	// SQLite snapshot, without waiting on the model-price mutex.
	tx, err := s.store.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	pricingUnavailableBySnapshot := false
	prices, err := s.store.ModelPrices.LoadAllTx(ctx, tx)
	if err != nil {
		if errors.Is(err, store.ErrUsagePricingCoverageIncomplete) {
			pricingUnavailableBySnapshot = true
			prices = map[string]store.ModelPrice{}
		} else {
			return nil, err
		}
	}
	if prices == nil {
		prices = map[string]store.ModelPrice{}
	}

	firstStoredMS, err := s.earliestStoredTimestampMSTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	currentStartGranularity := initialCubeGranularity(requestedGranularity, req.FromMS, req.ToMS)
	current, err := s.loadCubeWindow(
		ctx,
		tx,
		req,
		rawFilter,
		req.FromMS,
		req.ToMS,
		tzName,
		loc,
		requestedGranularity,
		currentStartGranularity,
		false,
		firstStoredMS,
		prices,
		pricingUnavailableBySnapshot,
		maxCubeRows,
	)
	if err != nil {
		return nil, err
	}

	resp := &AnalyticsCubeResponse{
		GeneratedAtMS: time.Now().UnixMilli(),
		Source:        current.source,
		Window:        current.window,
		Coverage:      current.coverage,
		Pricing:       current.pricing,
		Dims:          current.dims,
		Columns:       append([]string(nil), AnalyticsCubeColumns...),
		Rows:          current.rows,
	}

	if includeComparison {
		comparison, compErr := s.buildCubeComparison(
			ctx,
			tx,
			req,
			rawFilter,
			current,
			tzName,
			loc,
			requestedGranularity,
			firstStoredMS,
			prices,
			pricingUnavailableBySnapshot,
		)
		if compErr != nil {
			return nil, compErr
		}
		resp.Comparison = comparison
		if comparison == nil {
			resp.Coverage.FidelityLimitations = append(resp.Coverage.FidelityLimitations, "comparison_overlapping_hourly_edge")
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return resp, nil
}

type cubeTimeRange struct {
	fromMS int64
	toMS   int64
}

func (s *Service) resolveCubePartialEdgesTx(
	ctx context.Context,
	tx *sql.Tx,
	fromMS int64,
	toMS int64,
) (cubeFromMS int64, cubeToMS int64, rawEdgeRanges []cubeTimeRange, partialEdgeAggregated bool, err error) {
	fullStartMS := ceilCubeHourMS(fromMS)
	fullEndMS := floorCubeHourMS(toMS)
	if fullStartMS > fullEndMS {
		// Single partial hour window with deleted raw already confirmed in range.
		return fromMS, toMS, nil, true, nil
	}

	var leftDeleted, rightDeleted bool
	if fullStartMS < fullEndMS {
		edges, edgeErr := s.deletedHourlyEdgesTx(ctx, tx, fromMS, toMS, true)
		if edgeErr != nil {
			return 0, 0, nil, false, edgeErr
		}
		leftDeleted = edges.Left
		rightDeleted = edges.Right
	} else {
		// Two adjacent partial hours with no full interior hour.
		if fromMS < fullStartMS {
			leftDeleted, err = s.store.UsageArchives.HasDeletedRawTx(ctx, tx, fromMS, fullStartMS)
			if err != nil {
				return 0, 0, nil, false, err
			}
		}
		if fullEndMS < toMS {
			rightDeleted, err = s.store.UsageArchives.HasDeletedRawTx(ctx, tx, fullEndMS, toMS)
			if err != nil {
				return 0, 0, nil, false, err
			}
		}
	}

	cubeFromMS = fromMS
	if fromMS < fullStartMS && !leftDeleted {
		cubeFromMS = fullStartMS
		rawEdgeRanges = append(rawEdgeRanges, cubeTimeRange{fromMS: fromMS, toMS: fullStartMS})
	} else if fromMS < fullStartMS && leftDeleted {
		partialEdgeAggregated = true
	}

	cubeToMS = toMS
	if fullEndMS < toMS && !rightDeleted {
		cubeToMS = fullEndMS
		rawEdgeRanges = append(rawEdgeRanges, cubeTimeRange{fromMS: fullEndMS, toMS: toMS})
	} else if fullEndMS < toMS && rightDeleted {
		partialEdgeAggregated = true
	}

	return cubeFromMS, cubeToMS, rawEdgeRanges, partialEdgeAggregated, nil
}

func (s *Service) loadCubeWindow(
	ctx context.Context,
	tx *sql.Tx,
	req AnalyticsCubeRequest,
	filter store.AnalyticsFilter,
	fromMS int64,
	toMS int64,
	tzName string,
	loc *time.Location,
	requestedGranularity string,
	startGranularity string,
	summaryOnly bool,
	firstStoredMS *int64,
	prices map[string]store.ModelPrice,
	pricingUnavailableBySnapshot bool,
	maxRows int,
) (cubeWindowResult, error) {
	maxSourceRows := cubeSourceRowsPerGroupBudget * maxRows
	rawCoverage, err := s.store.UsageArchives.RawCoverageTx(ctx, tx, fromMS, toMS)
	if err != nil {
		return cubeWindowResult{}, err
	}
	if rawCoverage.RawDeletedEventCount == 0 {
		rawCount, countErr := s.store.UsageArchives.RawEventCountTx(ctx, tx, fromMS, toMS)
		if countErr != nil {
			return cubeWindowResult{}, countErr
		}
		rawCoverage.RawEventCount = rawCount
	}

	eventOnlyFilters := hasCubeEventOnlyFilters(filter)
	partialHourWindow := fromMS%cubeHourMS != 0 || toMS%cubeHourMS != 0
	subHourOffset := locationHasSubHourOffset(loc, fromMS, toMS)
	rawBucketMS := cubeHourMS
	if subHourOffset {
		rawBucketMS = cubeQuarterHourMS
	}

	var (
		source                   string
		sourceRows               []usagecube.Row
		cubeCoverage             usagecube.Coverage
		historicalBandingPartial bool
		partialEdgeAggregated    bool
	)
	effectiveRange := cubeTimeRange{fromMS: fromMS, toMS: toMS}

	if !eventOnlyFilters && ((!partialHourWindow && !subHourOffset) || rawCoverage.RawDeletedEventCount > 0) {
		cubeFromMS := fromMS
		cubeToMS := toMS
		var rawEdgeRanges []cubeTimeRange
		if partialHourWindow && rawCoverage.RawDeletedEventCount > 0 {
			cubeFromMS, cubeToMS, rawEdgeRanges, partialEdgeAggregated, err = s.resolveCubePartialEdgesTx(ctx, tx, fromMS, toMS)
			if err != nil {
				return cubeWindowResult{}, err
			}
		}
		if cubeFromMS < cubeToMS {
			cubeFilter := buildUsageCubeFilter(req, cubeFromMS, cubeToMS)
			cubeFilter.RowLimit = maxSourceRows + 1
			cubeRes, cubeErr := s.store.UsageCube.QueryRangeTx(ctx, tx, cubeFilter)
			if cubeErr != nil {
				return cubeWindowResult{}, cubeErr
			}
			cubeCoverage = cubeRes.Coverage
			if cubeRes.Coverage.Ready {
				source = cubeSourceCube
				sourceRows = cubeRes.Rows
				if len(sourceRows) > maxSourceRows {
					return cubeWindowResult{}, ErrAnalyticsQueryLimitExceeded
				}
				// Match the repository's outward rounding only for edges served by cube rows.
				if len(sourceRows) > 0 {
					if first := sourceRows[0].BucketMS; first < fromMS {
						effectiveRange.fromMS = first
					}
					if last := sourceRows[len(sourceRows)-1].BucketMS; last == floorCubeHourMS(toMS) && last < toMS {
						effectiveRange.toMS = ceilCubeHourMS(toMS)
					}
				}
				historicalBandingPartial = cubeRes.Coverage.HistoricalBandingPartial
				for _, edgeRange := range rawEdgeRanges {
					rawFilter := filter
					rawFilter.FromMS, rawFilter.ToMS = edgeRange.fromMS, edgeRange.toMS
					rawFilter.AggregateRowLimit = maxSourceRows - len(sourceRows) + 1
					edgeRows, edgeErr := usageeventrepo.QueryCubeRowsWithBucketTx(ctx, tx, rawFilter, rawBucketMS)
					if edgeErr != nil {
						return cubeWindowResult{}, edgeErr
					}
					if len(edgeRows) == rawFilter.AggregateRowLimit {
						return cubeWindowResult{}, ErrAnalyticsQueryLimitExceeded
					}
					for _, r := range edgeRows {
						sourceRows = append(sourceRows, usagecube.Row(r))
					}
				}
			} else {
				partialEdgeAggregated = false
			}
		}
	}

	if source == "" {
		source = cubeSourceRaw
		partialEdgeAggregated = false
		rawFilter := filter
		rawFilter.FromMS, rawFilter.ToMS = fromMS, toMS
		rawFilter.AggregateRowLimit = maxSourceRows + 1
		rawRows, rawErr := usageeventrepo.QueryCubeRowsWithBucketTx(ctx, tx, rawFilter, rawBucketMS)
		if rawErr != nil {
			return cubeWindowResult{}, rawErr
		}
		if len(rawRows) > maxSourceRows {
			return cubeWindowResult{}, ErrAnalyticsQueryLimitExceeded
		}
		sourceRows = make([]usagecube.Row, len(rawRows))
		for i, r := range rawRows {
			sourceRows[i] = usagecube.Row(r)
		}
	}

	encoded, err := encodeCubeRows(
		ctx,
		sourceRows,
		prices,
		pricingUnavailableBySnapshot,
		historicalBandingPartial,
		startGranularity,
		summaryOnly,
		loc,
		maxRows,
	)
	if err != nil {
		return cubeWindowResult{}, err
	}

	window := AnalyticsCubeWindow{
		FromMS:               fromMS,
		ToMS:                 toMS,
		Timezone:             tzName,
		RequestedGranularity: requestedGranularity,
		Granularity:          encoded.granularity,
		Coarsened:            encoded.coarsened,
		FirstStoredMS:        firstStoredMS,
	}

	coverage := buildCubeCoverage(rawCoverage, source, cubeCoverage, encoded.pricing, partialEdgeAggregated)

	return cubeWindowResult{
		source:         source,
		window:         window,
		coverage:       coverage,
		pricing:        encoded.pricing,
		dims:           encoded.dims,
		rows:           encoded.rows,
		bucketSummary:  encoded.bucketSummary,
		totals:         encoded.totals,
		effectiveRange: effectiveRange,
	}, nil
}

type encodedCubePayload struct {
	granularity   string
	coarsened     bool
	dims          AnalyticsCubeDims
	rows          [][]any
	pricing       AnalyticsCubePricing
	bucketSummary map[int64]*cubeBucketTotals
	totals        cubeBucketTotals
}

func encodeCubeRows(
	ctx context.Context,
	sourceRows []usagecube.Row,
	prices map[string]store.ModelPrice,
	pricingUnavailableBySnapshot bool,
	historicalBandingPartial bool,
	startGranularity string,
	summaryOnly bool,
	loc *time.Location,
	maxRows int,
) (encodedCubePayload, error) {
	if maxRows <= 0 {
		maxRows = maxCubeRows
	}
	granularity := startGranularity
	coarsened := false

	// Evaluate row-level pricing once per source cube row before bucketing.
	pricedRows := make([]cubeSourceEvaluatedRow, len(sourceRows))
	var totalRequests int64
	var pricedRequests int64
	var partialCardMatched bool
	for i, row := range sourceRows {
		if err := ctx.Err(); err != nil {
			return encodedCubePayload{}, err
		}
		costUSD := 0.0
		var pricedCalls int64
		if !pricingUnavailableBySnapshot {
			evalCost, complete, status := pricing.EvaluateCostSummaryForModelCandidatesWithServiceTier(
				[]string{row.BillingModel, row.AnalyticsModel},
				row.ServiceTier,
				pricing.ModelTokens{
					PricingModel:            row.PricingModel,
					ContextThresholdTokens:  row.ContextThresholdTokens,
					InputTokens:             row.NormalizedTotalInputTokens,
					OutputTokens:            row.OutputTokens,
					ReasoningTokens:         row.ReasoningTokens,
					CachedTokens:            row.CachedTokens,
					CacheReadTokens:         row.CacheReadTokens,
					CacheCreationTokens:     row.CacheCreationTokens,
					LongInputTokens:         row.LongInputTokens,
					LongOutputTokens:        row.LongOutputTokens,
					LongCachedTokens:        row.LongCachedTokens,
					LongCacheReadTokens:     row.LongCacheReadTokens,
					LongCacheCreationTokens: row.LongCacheCreationTokens,
				},
				prices,
			)
			if complete {
				costUSD = evalCost
				pricedCalls = row.Calls
			} else if status == pricing.CostStatusPartial {
				// Keep costUSD and pricedCalls strictly paired on completely priced
				// rows so unit-cost ratios (costUSD / pricedCalls) are never inflated,
				// while recording partial_model_prices for coverage reporting.
				partialCardMatched = true
			}
		}
		totalRequests += row.Calls
		pricedRequests += pricedCalls
		pricedRows[i] = cubeSourceEvaluatedRow{
			row:                 row,
			costUSD:             costUSD,
			pricedCalls:         pricedCalls,
			regularOutputTokens: cubeRegularOutputTokens(row.BillingModel, row.AnalyticsModel, row.Provider, row.OutputTokens, row.ReasoningTokens),
		}
	}

	pricingInfo := buildCubePricingInfo(totalRequests, pricedRequests, historicalBandingPartial, pricingUnavailableBySnapshot, partialCardMatched)

	if summaryOnly {
		bucketSummary, totals, err := summarizeCubeForGranularity(ctx, pricedRows, granularity, loc, maxRows)
		if err != nil {
			return encodedCubePayload{}, err
		}
		return encodedCubePayload{
			granularity:   granularity,
			coarsened:     false,
			pricing:       pricingInfo,
			bucketSummary: bucketSummary,
			totals:        totals,
		}, nil
	}

	var (
		grouped       map[cubeAggKey]*cubeAggRow
		bucketSummary map[int64]*cubeBucketTotals
		totals        cubeBucketTotals
		modelSet      map[string]struct{}
		providerSet   map[string]struct{}
		apiKeySet     map[string]struct{}
		credentialSet map[string]struct{}
	)

	for {
		var err error
		grouped, bucketSummary, totals, modelSet, providerSet, apiKeySet, credentialSet, err = groupCubeForGranularity(ctx, pricedRows, granularity, loc, maxRows)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrCubeRowLimitExceeded) {
			return encodedCubePayload{}, err
		}
		nextGranularity, ok := coarsenCubeGranularity(granularity)
		if !ok {
			return encodedCubePayload{}, err
		}
		granularity = nextGranularity
		coarsened = true
	}

	dims, rows := materializeCubeRows(grouped, modelSet, providerSet, apiKeySet, credentialSet)
	if err := ctx.Err(); err != nil {
		return encodedCubePayload{}, err
	}
	return encodedCubePayload{
		granularity:   granularity,
		coarsened:     coarsened,
		dims:          dims,
		rows:          rows,
		pricing:       pricingInfo,
		bucketSummary: bucketSummary,
		totals:        totals,
	}, nil
}

type cubeSourceEvaluatedRow struct {
	row                 usagecube.Row
	costUSD             float64
	pricedCalls         int64
	regularOutputTokens int64
}

func summarizeCubeForGranularity(
	ctx context.Context,
	sourceRows []cubeSourceEvaluatedRow,
	granularity string,
	loc *time.Location,
	maxRows int,
) (map[int64]*cubeBucketTotals, cubeBucketTotals, error) {
	bucketSummary := make(map[int64]*cubeBucketTotals)
	var totals cubeBucketTotals
	for _, ev := range sourceRows {
		if err := ctx.Err(); err != nil {
			return nil, cubeBucketTotals{}, err
		}
		r := ev.row
		bucketMS := cubeBucketMS(r.BucketMS, granularity, loc)
		bs := bucketSummary[bucketMS]
		if bs == nil {
			if len(bucketSummary) >= maxRows {
				return nil, cubeBucketTotals{}, ErrAnalyticsQueryLimitExceeded
			}
			bs = &cubeBucketTotals{}
			bucketSummary[bucketMS] = bs
		}
		bs.calls += r.Calls
		bs.pricedCalls += ev.pricedCalls
		bs.totalTokens += r.TotalTokens
		bs.costUSD += ev.costUSD
		bs.latencySumMS += r.LatencySumMS
		bs.latencySamples += r.LatencySamples

		totals.calls += r.Calls
		totals.totalTokens += r.TotalTokens
		totals.costUSD += ev.costUSD
		totals.latencySumMS += r.LatencySumMS
		totals.latencySamples += r.LatencySamples
	}
	return bucketSummary, totals, nil
}

func groupCubeForGranularity(
	ctx context.Context,
	sourceRows []cubeSourceEvaluatedRow,
	granularity string,
	loc *time.Location,
	maxRows int,
) (
	map[cubeAggKey]*cubeAggRow,
	map[int64]*cubeBucketTotals,
	cubeBucketTotals,
	map[string]struct{},
	map[string]struct{},
	map[string]struct{},
	map[string]struct{},
	error,
) {
	grouped := make(map[cubeAggKey]*cubeAggRow, min(len(sourceRows), maxRows))
	bucketSummary := make(map[int64]*cubeBucketTotals)
	var totals cubeBucketTotals

	modelSet := make(map[string]struct{})
	providerSet := make(map[string]struct{})
	apiKeySet := make(map[string]struct{})
	credentialSet := make(map[string]struct{})

	for _, ev := range sourceRows {
		if err := ctx.Err(); err != nil {
			return nil, nil, cubeBucketTotals{}, nil, nil, nil, nil, err
		}
		r := ev.row
		bucketMS := cubeBucketMS(r.BucketMS, granularity, loc)
		failedFlag := 0
		if r.Failed {
			failedFlag = 1
		}
		key := cubeAggKey{
			bucketMS:         bucketMS,
			analyticsModel:   r.AnalyticsModel,
			provider:         r.Provider,
			apiKeyHash:       r.APIKeyHash,
			authFileSnapshot: r.AuthFileSnapshot,
			failed:           failedFlag,
		}
		agg := grouped[key]
		if agg == nil {
			if len(grouped) >= maxRows {
				return nil, nil, cubeBucketTotals{}, nil, nil, nil, nil,
					fmt.Errorf("%w: more than %d rows at %s granularity", ErrCubeRowLimitExceeded, maxRows, granularity)
			}
			agg = &cubeAggRow{key: key}
			grouped[key] = agg
			if r.AnalyticsModel != "" {
				modelSet[r.AnalyticsModel] = struct{}{}
			}
			if r.Provider != "" {
				providerSet[r.Provider] = struct{}{}
			}
			if r.APIKeyHash != "" {
				apiKeySet[r.APIKeyHash] = struct{}{}
			}
			if r.AuthFileSnapshot != "" {
				credentialSet[r.AuthFileSnapshot] = struct{}{}
			}
		}

		agg.calls += r.Calls
		agg.inputTokens += r.InputTokens
		agg.outputTokens += r.OutputTokens
		agg.reasoningTokens += r.ReasoningTokens
		agg.uncachedInputTokens += r.NormalizedUncachedInputTokens
		agg.cacheReadTokens += r.NormalizedCacheReadTokens
		agg.cacheCreationTokens += r.NormalizedCacheCreationTokens
		agg.regularOutputTokens += ev.regularOutputTokens
		agg.totalTokens += r.TotalTokens
		agg.costUSD += ev.costUSD
		agg.pricedCalls += ev.pricedCalls
		agg.latencySumMS += r.LatencySumMS
		agg.latencySamples += r.LatencySamples
		agg.ttftSumMS += r.TTFTSumMS
		agg.ttftSamples += r.TTFTSamples
		agg.streamCalls += r.StreamCalls
		agg.streamOutputTokens += r.StreamOutputTokens + r.StreamReasoningTokens
		agg.streamDecodeMSSum += r.StreamDecodeMSSum
		bs := bucketSummary[bucketMS]
		if bs == nil {
			bs = &cubeBucketTotals{}
			bucketSummary[bucketMS] = bs
		}
		bs.calls += r.Calls
		bs.pricedCalls += ev.pricedCalls
		bs.totalTokens += r.TotalTokens
		bs.costUSD += ev.costUSD
		bs.latencySumMS += r.LatencySumMS
		bs.latencySamples += r.LatencySamples

		totals.calls += r.Calls
		totals.totalTokens += r.TotalTokens
		totals.costUSD += ev.costUSD
		totals.latencySumMS += r.LatencySumMS
		totals.latencySamples += r.LatencySamples
	}

	return grouped, bucketSummary, totals, modelSet, providerSet, apiKeySet, credentialSet, nil
}

func materializeCubeRows(
	grouped map[cubeAggKey]*cubeAggRow,
	modelSet map[string]struct{},
	providerSet map[string]struct{},
	apiKeySet map[string]struct{},
	credentialSet map[string]struct{},
) (AnalyticsCubeDims, [][]any) {
	models, modelIdx := buildSortedCubeDict(modelSet)
	providers, providerIdx := buildSortedCubeDict(providerSet)
	apiKeys, apiKeyIdx := buildSortedCubeDict(apiKeySet)
	credentials, credentialIdx := buildSortedCubeDict(credentialSet)

	aggList := make([]*cubeAggRow, 0, len(grouped))
	for _, agg := range grouped {
		aggList = append(aggList, agg)
	}
	slices.SortFunc(aggList, func(a, b *cubeAggRow) int {
		if a.key.bucketMS != b.key.bucketMS {
			if a.key.bucketMS < b.key.bucketMS {
				return -1
			}
			return 1
		}
		am, bm := lookupCubeDict(modelIdx, a.key.analyticsModel), lookupCubeDict(modelIdx, b.key.analyticsModel)
		if am != bm {
			return am - bm
		}
		ap, bp := lookupCubeDict(providerIdx, a.key.provider), lookupCubeDict(providerIdx, b.key.provider)
		if ap != bp {
			return ap - bp
		}
		ak, bk := lookupCubeDict(apiKeyIdx, a.key.apiKeyHash), lookupCubeDict(apiKeyIdx, b.key.apiKeyHash)
		if ak != bk {
			return ak - bk
		}
		ac, bc := lookupCubeDict(credentialIdx, a.key.authFileSnapshot), lookupCubeDict(credentialIdx, b.key.authFileSnapshot)
		if ac != bc {
			return ac - bc
		}
		return a.key.failed - b.key.failed
	})

	rows := make([][]any, 0, len(aggList))
	for _, agg := range aggList {
		costUSD := agg.costUSD
		if agg.pricedCalls == 0 {
			costUSD = 0
		}
		rows = append(rows, []any{
			agg.key.bucketMS,
			lookupCubeDict(modelIdx, agg.key.analyticsModel),
			lookupCubeDict(providerIdx, agg.key.provider),
			lookupCubeDict(apiKeyIdx, agg.key.apiKeyHash),
			lookupCubeDict(credentialIdx, agg.key.authFileSnapshot),
			agg.key.failed,
			agg.calls,
			agg.inputTokens,
			agg.outputTokens,
			agg.reasoningTokens,
			agg.uncachedInputTokens,
			agg.cacheReadTokens,
			agg.cacheCreationTokens,
			agg.regularOutputTokens,
			agg.totalTokens,
			costUSD,
			agg.pricedCalls,
			agg.latencySumMS,
			agg.latencySamples,
			agg.ttftSumMS,
			agg.ttftSamples,
			agg.streamCalls,
			agg.streamOutputTokens,
			agg.streamDecodeMSSum,
		})
	}

	return AnalyticsCubeDims{
		Models:      models,
		Providers:   providers,
		APIKeys:     apiKeys,
		Credentials: credentials,
	}, rows
}

func (s *Service) buildCubeComparison(
	ctx context.Context,
	tx *sql.Tx,
	req AnalyticsCubeRequest,
	filter store.AnalyticsFilter,
	current cubeWindowResult,
	tzName string,
	loc *time.Location,
	requestedGranularity string,
	firstStoredMS *int64,
	prices map[string]store.ModelPrice,
	pricingUnavailableBySnapshot bool,
) (*AnalyticsCubeComparison, error) {
	compareMode, prevFromMS, prevToMS := resolveCubeComparisonWindow(req.FromMS, req.ToMS, req.CompareMode, loc)

	if prevFromMS <= 0 {
		unavailable := CompareMetric(0, 0, nil, false, true)
		return &AnalyticsCubeComparison{
			CompareMode: compareMode,
			Window: AnalyticsCubeWindow{
				FromMS:               prevFromMS,
				ToMS:                 prevToMS,
				Timezone:             tzName,
				RequestedGranularity: requestedGranularity,
				Granularity:          current.window.Granularity,
				Coarsened:            false,
				FirstStoredMS:        firstStoredMS,
			},
			Coverage: AnalyticsCoverage{
				Scope:               "time_range",
				Mode:                "unavailable",
				RawComplete:         false,
				FidelityLimitations: []string{"comparison_window_out_of_range"},
			},
			Pricing: AnalyticsCubePricing{
				PricingUnavailable: true,
				DegradedReason:     "comparison_window_out_of_range",
			},
			BaselineMode:  BaselineModeUnavailable,
			ActiveBuckets: 0,
			Metrics: AnalyticsCubeComparisonMetrics{
				CostUSD:      unavailable,
				TotalTokens:  unavailable,
				Calls:        unavailable,
				AvgLatencyMS: unavailable,
			},
			Series: []AnalyticsCubeComparisonSeriesPoint{},
		}, nil
	}

	prev, err := s.loadCubeWindow(
		ctx,
		tx,
		req,
		filter,
		prevFromMS,
		prevToMS,
		tzName,
		loc,
		requestedGranularity,
		current.window.Granularity,
		true,
		firstStoredMS,
		prices,
		pricingUnavailableBySnapshot,
		maxCubeRows,
	)
	if err != nil {
		return nil, err
	}
	// The requested ranges are disjoint, but a stored hour may contain
	// events from both sides of a partial boundary. Do not compare them.
	if prev.effectiveRange.toMS > current.effectiveRange.fromMS {
		return nil, nil
	}

	prevBucketKeys := make([]int64, 0, len(prev.bucketSummary))
	for bucketMS := range prev.bucketSummary {
		prevBucketKeys = append(prevBucketKeys, bucketMS)
	}
	slices.Sort(prevBucketKeys)

	prevStartBucketMS := cubeBucketMS(prevFromMS, prev.window.Granularity, loc)
	prevBucketCosts := make([]float64, 0, len(prevBucketKeys))
	prevBucketTokens := make([]float64, 0, len(prevBucketKeys))
	prevBucketCalls := make([]float64, 0, len(prevBucketKeys))
	prevBucketLatencies := make([]float64, 0, len(prevBucketKeys))
	prevBucketLatencyWeights := make([]float64, 0, len(prevBucketKeys))
	series := make([]AnalyticsCubeComparisonSeriesPoint, 0, len(prevBucketKeys))

	for _, bucketMS := range prevBucketKeys {
		bs := prev.bucketSummary[bucketMS]
		if bs == nil || bs.calls <= 0 {
			continue
		}
		var avgLatency *float64
		if bs.latencySamples > 0 {
			v := float64(bs.latencySumMS) / float64(bs.latencySamples)
			avgLatency = &v
			prevBucketLatencies = append(prevBucketLatencies, v)
			prevBucketLatencyWeights = append(prevBucketLatencyWeights, float64(bs.latencySamples))
		}
		prevBucketCosts = append(prevBucketCosts, bs.costUSD)
		prevBucketTokens = append(prevBucketTokens, float64(bs.totalTokens))
		prevBucketCalls = append(prevBucketCalls, float64(bs.calls))
		series = append(series, AnalyticsCubeComparisonSeriesPoint{
			OffsetIndex:  cubeBucketOffsetIndex(prevStartBucketMS, bucketMS, prev.window.Granularity, loc),
			BucketMS:     bucketMS,
			Calls:        bs.calls,
			PricedCalls:  bs.pricedCalls,
			TotalTokens:  bs.totalTokens,
			CostUSD:      bs.costUSD,
			AvgLatencyMS: avgLatency,
		})
	}

	activeBuckets := len(prevBucketCalls)
	costUnavailable := current.pricing.PricingUnavailable || prev.pricing.PricingUnavailable
	currCost := current.totals.costUSD
	prevCost := prev.totals.costUSD
	if costUnavailable {
		currCost = 0
		prevCost = 0
	}

	currAvgLatency := 0.0
	if current.totals.latencySamples > 0 {
		currAvgLatency = float64(current.totals.latencySumMS) / float64(current.totals.latencySamples)
	}
	prevAvgLatency := 0.0
	if prev.totals.latencySamples > 0 {
		prevAvgLatency = float64(prev.totals.latencySumMS) / float64(prev.totals.latencySamples)
	}
	latencyUnavailable := current.totals.latencySamples == 0

	costMetric, costMode := compareMetricWithWeights(currCost, prevCost, prevBucketCosts, nil, false, costUnavailable, false)
	tokensMetric, tokensMode := compareMetricWithWeights(float64(current.totals.totalTokens), float64(prev.totals.totalTokens), prevBucketTokens, nil, false, false, false)
	callsMetric, callsMode := compareMetricWithWeights(float64(current.totals.calls), float64(prev.totals.calls), prevBucketCalls, nil, false, false, true)
	latencyMetric, latencyMode := compareMetricWithWeights(currAvgLatency, prevAvgLatency, prevBucketLatencies, prevBucketLatencyWeights, true, latencyUnavailable, false)

	baselineMode := BaselineModeRaw
	if activeBuckets >= minRobustBaselineBuckets &&
		(costMode == BaselineModeRobust || tokensMode == BaselineModeRobust || callsMode == BaselineModeRobust || latencyMode == BaselineModeRobust) {
		baselineMode = BaselineModeRobust
	}

	return &AnalyticsCubeComparison{
		CompareMode:   compareMode,
		Window:        prev.window,
		Coverage:      prev.coverage,
		Pricing:       prev.pricing,
		BaselineMode:  baselineMode,
		ActiveBuckets: activeBuckets,
		Metrics: AnalyticsCubeComparisonMetrics{
			CostUSD:      costMetric,
			TotalTokens:  tokensMetric,
			Calls:        callsMetric,
			AvgLatencyMS: latencyMetric,
		},
		Series: series,
	}, nil
}

func normalizeCubeCompareMode(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case CubeCompareModeSameTimePreviousDay:
		return CubeCompareModeSameTimePreviousDay
	case CubeCompareModeSameTimePreviousWeek:
		return CubeCompareModeSameTimePreviousWeek
	default:
		return CubeCompareModePreviousSpan
	}
}

func resolveCubeComparisonWindow(fromMS, toMS int64, compareMode string, loc *time.Location) (string, int64, int64) {
	if loc == nil {
		loc = time.UTC
	}
	mode := normalizeCubeCompareMode(compareMode)
	windowSpan := toMS - fromMS
	switch mode {
	case CubeCompareModeSameTimePreviousDay:
		prevFrom := time.UnixMilli(fromMS).In(loc).AddDate(0, 0, -1).UnixMilli()
		prevTo := time.UnixMilli(toMS).In(loc).AddDate(0, 0, -1).UnixMilli()
		if prevTo <= prevFrom {
			prevTo = prevFrom + windowSpan
		}
		if prevTo > fromMS {
			prevTo = fromMS
		}
		return mode, prevFrom, prevTo
	case CubeCompareModeSameTimePreviousWeek:
		prevFrom := time.UnixMilli(fromMS).In(loc).AddDate(0, 0, -7).UnixMilli()
		prevTo := time.UnixMilli(toMS).In(loc).AddDate(0, 0, -7).UnixMilli()
		if prevTo <= prevFrom {
			prevTo = prevFrom + windowSpan
		}
		if prevTo > fromMS {
			prevTo = fromMS
		}
		return mode, prevFrom, prevTo
	default:
		return CubeCompareModePreviousSpan, fromMS - windowSpan, fromMS
	}
}

func buildCubePricingInfo(totalRequests, pricedRequests int64, historicalBandingPartial, snapshotUnavailable bool, partialCardMatched ...bool) AnalyticsCubePricing {
	hasPartialCard := len(partialCardMatched) > 0 && partialCardMatched[0]
	info := AnalyticsCubePricing{
		TotalRequests:            totalRequests,
		PricedRequests:           pricedRequests,
		HistoricalBandingPartial: historicalBandingPartial,
	}
	if totalRequests > 0 {
		info.PricedRatio = math.Min(1, math.Max(0, float64(pricedRequests)/float64(totalRequests)))
	}
	switch {
	case snapshotUnavailable:
		info.PricingUnavailable = true
		info.PricedRequests = 0
		info.PricedRatio = 0
		info.DegradedReason = "pricing_coverage_incomplete"
	case totalRequests > 0 && pricedRequests == 0:
		info.PricingUnavailable = true
		if hasPartialCard {
			info.DegradedReason = "partial_model_prices"
		} else {
			info.DegradedReason = "no_matching_model_prices"
		}
	case pricedRequests > 0 && pricedRequests < totalRequests:
		info.DegradedReason = "partial_model_prices"
	case historicalBandingPartial:
		info.DegradedReason = "historical_banding_partial"
	}
	return info
}

func buildCubeCoverage(
	rawCoverage store.UsageArchiveRawCoverage,
	source string,
	cubeCoverage usagecube.Coverage,
	pricingInfo AnalyticsCubePricing,
	partialEdgeAggregated bool,
) AnalyticsCoverage {
	limitations := make([]string, 0, 4)
	if rawCoverage.RawDeletedEventCount > 0 {
		limitations = append(limitations, "raw_events_pruned_by_retention")
		if partialEdgeAggregated && source == cubeSourceCube {
			limitations = append(limitations, "partial_hour_edge_aggregated")
		}
	}
	if pricingInfo.PricingUnavailable {
		limitations = append(limitations, "pricing_metrics_unavailable")
	} else if pricingInfo.HistoricalBandingPartial {
		limitations = append(limitations, "historical_banding_partial")
	}
	if source == cubeSourceCube && cubeCoverage.PreCubeDeletedHistory {
		limitations = append(limitations, "pre_cube_deleted_history")
	}

	mode := cubeSourceRaw
	if source == cubeSourceCube {
		mode = cubeSourceCube
		if rawCoverage.RawEventCount > 0 && rawCoverage.RawDeletedEventCount > 0 {
			mode = "mixed"
		}
	} else if rawCoverage.RawDeletedEventCount > 0 {
		if rawCoverage.RawEventCount > 0 {
			mode = "mixed"
		} else {
			mode = "raw_incomplete"
		}
	}

	result := AnalyticsCoverage{
		Scope:                 "time_range",
		Mode:                  mode,
		RawComplete:           rawCoverage.RawDeletedEventCount == 0 && !rawCoverage.Incomplete,
		CoreAggregateUsed:     source == cubeSourceCube,
		RawEventCount:         rawCoverage.RawEventCount,
		RawDeletedEventCount:  rawCoverage.RawDeletedEventCount,
		MinDeletedTimestampMS: rawCoverage.MinDeletedTimestampMS,
		MaxDeletedTimestampMS: rawCoverage.MaxDeletedTimestampMS,
		Incomplete:            rawCoverage.Incomplete,
		FidelityLimitations:   limitations,
		PricingUnavailable:    pricingInfo.PricingUnavailable,
		PricingDegradedReason: pricingInfo.DegradedReason,
	}
	if len(rawCoverage.IncompleteDays) > 0 {
		result.IncompleteDays = incompleteDayViews(rawCoverage.IncompleteDays)
	}
	return result
}

func cubeRegularOutputTokens(billingModel, analyticsModel, provider string, outputTokens, reasoningTokens int64) int64 {
	if outputTokens <= 0 {
		return 0
	}
	if reasoningTokens <= 0 {
		return outputTokens
	}
	if usage.ReasoningTokensSeparateFromOutput(usage.CacheInputContext{
		ResolvedModel: billingModel,
		DisplayModel:  analyticsModel,
		Provider:      provider,
	}) {
		return outputTokens
	}
	if outputTokens > reasoningTokens {
		return outputTokens - reasoningTokens
	}
	return 0
}

func hasCubeEventOnlyFilters(filter store.AnalyticsFilter) bool {
	return len(filter.CredentialScopes) > 0 ||
		strings.TrimSpace(filter.SearchQuery) != "" ||
		strings.TrimSpace(filter.SearchAPIKeyHash) != "" ||
		filter.MinLatencyMS > 0 ||
		strings.TrimSpace(filter.CacheStatus) != "" ||
		hasNonEmptyString(filter.ClientCategories) ||
		hasNonEmptyString(filter.FailCodes) ||
		hasNonEmptyString(filter.Accounts) ||
		hasNonEmptyString(filter.CredentialIDs) ||
		hasNonEmptyString(filter.AuthIndices) ||
		hasNonEmptyString(filter.SourceHashes) ||
		hasNonEmptyString(filter.ProjectIDs) ||
		hasNonEmptyString(filter.RequestTypes) ||
		hasNonEmptyString(filter.HeaderErrorKinds) ||
		hasNonEmptyString(filter.HeaderErrorCodes) ||
		hasNonEmptyString(filter.HeaderQuotaPlans) ||
		hasNonEmptyString(filter.HeaderTraceIDs)
}

func hasNonEmptyString(values []string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func buildUsageCubeFilter(req AnalyticsCubeRequest, fromMS, toMS int64) usagecube.Filter {
	includeFailed := true
	if req.Filters.IncludeFailed != nil {
		includeFailed = *req.Filters.IncludeFailed
	}
	var analyticsModels []string
	for _, model := range req.Filters.Models {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			continue
		}
		analyticsModels = append(analyticsModels, usageidentity.AnalyticsModel(trimmed))
	}
	var providers []string
	for _, provider := range req.Filters.Providers {
		trimmed := strings.ToLower(strings.TrimSpace(provider))
		if trimmed == "" {
			continue
		}
		providers = append(providers, trimmed)
	}
	return usagecube.Filter{
		FromMS:            fromMS,
		ToMS:              toMS,
		AnalyticsModels:   analyticsModels,
		Providers:         providers,
		APIKeyHashes:      req.Filters.APIKeyHashes,
		AuthFileSnapshots: req.Filters.AuthFiles,
		IncludeFailed:     includeFailed,
		FailedOnly:        req.Filters.FailedOnly,
	}
}

func buildCubeRawFilter(req AnalyticsCubeRequest, fromMS, toMS int64) store.AnalyticsFilter {
	return buildFilter(Request{
		FromMS:           fromMS,
		ToMS:             toMS,
		SearchQuery:      req.SearchQuery,
		SearchAPIKeyHash: req.SearchAPIKeyHash,
		Filters:          req.Filters,
	})
}

func resolveCubeLocation(tz string) (string, *time.Location) {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" || strings.EqualFold(trimmed, "Local") {
		return "UTC", time.UTC
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return "UTC", time.UTC
	}
	return trimmed, loc
}

func floorCubeHourMS(value int64) int64 {
	rem := value % cubeHourMS
	if rem < 0 {
		rem += cubeHourMS
	}
	return value - rem
}

func ceilCubeHourMS(value int64) int64 {
	rem := value % cubeHourMS
	if rem == 0 {
		return value
	}
	if rem < 0 {
		return value - rem
	}
	return value - rem + cubeHourMS
}

func normalizeCubeGranularity(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case cubeGranularityHour:
		return cubeGranularityHour
	case cubeGranularityDay:
		return cubeGranularityDay
	case cubeGranularityWeek:
		return cubeGranularityWeek
	default:
		return cubeGranularityAuto
	}
}

func initialCubeGranularity(requested string, fromMS, toMS int64) string {
	if requested != cubeGranularityAuto {
		return requested
	}
	if toMS-fromMS > cubeAutoDayThresholdMS {
		return cubeGranularityDay
	}
	return cubeGranularityHour
}

func coarsenCubeGranularity(current string) (string, bool) {
	switch current {
	case cubeGranularityHour:
		return cubeGranularityDay, true
	case cubeGranularityDay:
		return cubeGranularityWeek, true
	default:
		return current, false
	}
}

func locationHasSubHourOffset(loc *time.Location, fromMS, toMS int64) bool {
	if loc == nil || loc == time.UTC {
		return false
	}
	_, offStart := time.UnixMilli(fromMS).In(loc).Zone()
	if offStart%3600 != 0 {
		return true
	}
	if toMS > fromMS {
		_, offEnd := time.UnixMilli(toMS - 1).In(loc).Zone()
		if offEnd%3600 != 0 {
			return true
		}
		_, offMid := time.UnixMilli(fromMS + (toMS-fromMS)/2).In(loc).Zone()
		if offMid%3600 != 0 {
			return true
		}
	}
	return false
}

func cubeBucketMS(timestampMS int64, granularity string, loc *time.Location) int64 {
	if loc == nil {
		loc = time.UTC
	}
	switch granularity {
	case cubeGranularityDay:
		tm := time.UnixMilli(timestampMS).In(loc)
		return time.Date(tm.Year(), tm.Month(), tm.Day(), 0, 0, 0, 0, loc).UnixMilli()
	case cubeGranularityWeek:
		tm := time.UnixMilli(timestampMS).In(loc)
		offset := (int(tm.Weekday()) + 6) % 7 // ISO Monday = 0 .. Sunday = 6
		dayStart := time.Date(tm.Year(), tm.Month(), tm.Day(), 0, 0, 0, 0, loc)
		return dayStart.AddDate(0, 0, -offset).UnixMilli()
	default:
		if loc != time.UTC {
			tm := time.UnixMilli(timestampMS).In(loc)
			if _, offset := tm.Zone(); offset%3600 != 0 {
				return time.Date(tm.Year(), tm.Month(), tm.Day(), tm.Hour(), 0, 0, 0, loc).UnixMilli()
			}
		}
		rem := timestampMS % cubeHourMS
		if rem < 0 {
			rem += cubeHourMS
		}
		return timestampMS - rem
	}
}

func cubeBucketOffsetIndex(startBucketMS, bucketMS int64, granularity string, loc *time.Location) int {
	if bucketMS <= startBucketMS {
		return 0
	}
	if loc == nil {
		loc = time.UTC
	}
	switch granularity {
	case cubeGranularityDay:
		return localDateDiffDays(startBucketMS, bucketMS, loc)
	case cubeGranularityWeek:
		return localDateDiffDays(startBucketMS, bucketMS, loc) / 7
	default:
		return int((bucketMS - startBucketMS) / cubeHourMS)
	}
}

func localDateDiffDays(startMS, endMS int64, loc *time.Location) int {
	st := time.UnixMilli(startMS).In(loc)
	et := time.UnixMilli(endMS).In(loc)
	sDay := time.Date(st.Year(), st.Month(), st.Day(), 0, 0, 0, 0, time.UTC)
	eDay := time.Date(et.Year(), et.Month(), et.Day(), 0, 0, 0, 0, time.UTC)
	return int(eDay.Sub(sDay) / (24 * time.Hour))
}

func buildSortedCubeDict(set map[string]struct{}) ([]string, map[string]int) {
	items := make([]string, 0, len(set))
	for item := range set {
		items = append(items, item)
	}
	slices.Sort(items)
	index := make(map[string]int, len(items))
	for i, item := range items {
		index[item] = i
	}
	return items, index
}

func lookupCubeDict(index map[string]int, value string) int {
	if value == "" {
		return -1
	}
	if idx, ok := index[value]; ok {
		return idx
	}
	return -1
}

// earliestStoredTimestampMS reads the minimum positive timestamp across
// usage_analytics_hourly_cube_v1, usage_hourly_aggregate_v1, and usage_events
// using their leading timestamp/bucket indexes. Non-empty results are cached
// briefly on Service.
type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) earliestStoredTimestampMS(ctx context.Context) (*int64, error) {
	db := s.store.SQLDB()
	if db == nil {
		return nil, nil
	}
	return s.earliestStoredTimestampMSOn(ctx, db)
}

func (s *Service) earliestStoredTimestampMSTx(ctx context.Context, tx *sql.Tx) (*int64, error) {
	if tx == nil {
		return s.earliestStoredTimestampMS(ctx)
	}
	return s.earliestStoredTimestampMSOn(ctx, tx)
}

func (s *Service) earliestStoredTimestampMSOn(ctx context.Context, q rowQueryer) (*int64, error) {
	now := time.Now()
	s.firstStoredMu.Lock()
	if s.firstStoredMS != nil && now.Sub(s.firstStoredAt) < earliestStoredCacheTTL {
		value := *s.firstStoredMS
		s.firstStoredMu.Unlock()
		return &value, nil
	}
	s.firstStoredMu.Unlock()

	var (
		cubeMin  sql.NullInt64
		hourMin  sql.NullInt64
		eventMin sql.NullInt64
	)

	if err := q.QueryRowContext(
		ctx,
		`select min(bucket_ms) from usage_analytics_hourly_cube_v1
			where structure_revision = (
				select structure_revision from usage_analytics_cube_state
				where rollup_name = ? and structure_revision != '' and status not in ('clearing', 'rebuilding')
			)`,
		usagecube.RollupName,
	).Scan(&cubeMin); err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(
		ctx,
		`select min(bucket_ms) from usage_hourly_aggregate_v1
			where exists (
				select 1 from usage_hourly_aggregate_state
				where aggregate_name = 'hourly_core' and status not in ('clearing', 'rebuilding')
			)`,
	).Scan(&hourMin); err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `select min(timestamp_ms) from usage_events`).Scan(&eventMin); err != nil {
		return nil, err
	}

	var earliest int64
	found := false
	for _, candidate := range []sql.NullInt64{cubeMin, hourMin, eventMin} {
		if !candidate.Valid || candidate.Int64 <= 0 {
			continue
		}
		if !found || candidate.Int64 < earliest {
			earliest = candidate.Int64
			found = true
		}
	}
	if !found {
		return nil, nil
	}

	s.firstStoredMu.Lock()
	value := earliest
	s.firstStoredMS = &value
	s.firstStoredAt = now
	s.firstStoredMu.Unlock()
	return &value, nil
}
