package monitoring

import (
	"context"
	"database/sql"
	"errors"
	"hash/fnv"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const (
	TelemetryTPSModeExcludeTTFT = "exclude_ttft"
	TelemetryTPSModeIncludeTTFT = "include_ttft"

	TelemetryDimensionModel      = usageeventrepo.TelemetryDimModel
	TelemetryDimensionProvider   = usageeventrepo.TelemetryDimProvider
	TelemetryDimensionCredential = usageeventrepo.TelemetryDimCredential

	telemetryMaxSummaryRunes         = 200
	telemetryMoverMinZScore          = 2.0
	telemetryMoverMinPeakCalls       = 10
	telemetryMoverMinAbsDelta        = 5
	telemetryMaxDimensionRows        = 100
	telemetryMaxTrackedDimKeys       = 2048
	telemetryMaxTrackedMatrixKeys    = 2048
	telemetryMaxTrackedFailureGroups = 1024
	telemetryMaxTrackedSubPairs      = 1024
	telemetryMaxStatusFailCodeKeys   = 64
	telemetryHighCapDimKeys          = 256
	telemetryOverflowDimReservoirCap = 128
	maxTelemetryDistinctDimensions   = 10_000
	maxTelemetryBuckets              = 10_000
	maxTelemetryPreviousBucketRows   = 100_000
)

var (
	telemetryURLPattern   = regexp.MustCompile(`(?i)(?:(?:https?|wss?):)?//(?:(?:[^\s"'<>()[\]{}]+@)?\[[^\s"'<>()[\]{}]+\][^\s"'<>)\]}]*|[^\s"'<>)\]}]+)`)
	telemetryEmailPattern = regexp.MustCompile(`(?i)[a-z0-9._%+\-*]+@[a-z0-9.\-]+\.[a-z]{2,}`)
)

type AnalyticsTelemetryRequest struct {
	FromMS           int64   `json:"from_ms"`
	ToMS             int64   `json:"to_ms"`
	Timezone         string  `json:"timezone,omitempty"`
	Granularity      string  `json:"granularity,omitempty"`
	TPSMode          string  `json:"tps_mode,omitempty"`
	Dimension        string  `json:"dimension,omitempty"`
	SearchQuery      string  `json:"search_query,omitempty"`
	SearchAPIKeyHash string  `json:"search_api_key_hash,omitempty"`
	Filters          Filters `json:"filters,omitempty"`
}

type AnalyticsTelemetryCoverage struct {
	FactRequests              int64              `json:"fact_requests"`
	RetainedRequests          int64              `json:"retained_requests"`
	RetentionStartMS          *int64             `json:"retention_start_ms"`
	IsTruncatedByRetention    bool               `json:"is_truncated_by_retention"`
	MissingResponseModelCalls int64              `json:"missing_response_model_calls"`
	AnalyticsCoverage         *AnalyticsCoverage `json:"analytics_coverage,omitempty"`
}

type AnalyticsTelemetrySummary struct {
	TotalCalls  int64                      `json:"total_calls"`
	FailedCalls int64                      `json:"failed_calls"`
	SuccessRate float64                    `json:"success_rate"`
	Latency     AnalyticsDistributionStats `json:"latency"`
	TTFT        AnalyticsDistributionStats `json:"ttft"`
	TPS         AnalyticsDistributionStats `json:"tps"`
}

type AnalyticsTelemetryBucket struct {
	BucketMS          int64    `json:"bucket_ms"`
	Calls             int64    `json:"calls"`
	FailedCalls       int64    `json:"failed_calls"`
	LatencyP50MS      *float64 `json:"latency_p50_ms"`
	LatencyP95MS      *float64 `json:"latency_p95_ms"`
	TTFTP50MS         *float64 `json:"ttft_p50_ms"`
	TTFTP95MS         *float64 `json:"ttft_p95_ms"`
	TPSP50            *float64 `json:"tps_p50"`
	TPSP95            *float64 `json:"tps_p95"`
	RateLimit429      int64    `json:"rate_limit_429"`
	Upstream5xx       int64    `json:"upstream_5xx"`
	StreamTruncated   int64    `json:"stream_truncated"`
	ForceCooldown     int64    `json:"force_cooldown"`
	ClientCanceled499 int64    `json:"client_canceled_499"`
	OtherFailed       int64    `json:"other_failed"`
}

type AnalyticsTelemetryDimensionRow struct {
	Key          string                     `json:"key"`
	SecondaryKey string                     `json:"secondary_key,omitempty"`
	Calls        int64                      `json:"calls"`
	FailedCalls  int64                      `json:"failed_calls"`
	SuccessRate  float64                    `json:"success_rate"`
	Latency      AnalyticsDistributionStats `json:"latency"`
	TTFT         AnalyticsDistributionStats `json:"ttft"`
	TPS          AnalyticsDistributionStats `json:"tps"`
}

type AnalyticsTelemetryScatterPoint struct {
	TimestampMS int64    `json:"timestamp_ms"`
	TTFTMS      int64    `json:"ttft_ms"`
	LatencyMS   int64    `json:"latency_ms"`
	TPS         *float64 `json:"tps"`
	Model       string   `json:"model"`
	Provider    string   `json:"provider"`
	Failed      bool     `json:"failed"`
}

type AnalyticsTelemetryMover struct {
	Key           string   `json:"key"`
	Dimension     string   `json:"dimension"`
	CurrentCalls  int64    `json:"current_calls"`
	PreviousCalls int64    `json:"previous_calls"`
	BaselineCalls float64  `json:"baseline_calls"`
	DeltaCalls    float64  `json:"delta_calls"`
	DeltaPct      *float64 `json:"delta_pct"`
	ZScore        *float64 `json:"z_score"`
	Direction     string   `json:"direction"`
	Kind          string   `json:"kind"`
}

type AnalyticsTelemetryMovers struct {
	Risers       []AnalyticsTelemetryMover `json:"risers"`
	Fallers      []AnalyticsTelemetryMover `json:"fallers"`
	BaselineMode string                    `json:"baseline_mode"`
}

type AnalyticsFailureGroup struct {
	Model             string           `json:"model"`
	Provider          string           `json:"provider"`
	Credential        string           `json:"credential"`
	Calls             int64            `json:"calls"`
	SharePct          float64          `json:"share_pct"`
	LatestTimestampMS int64            `json:"latest_timestamp_ms"`
	StatusCodeCounts  map[string]int64 `json:"status_code_counts"`
	FailCodeCounts    map[string]int64 `json:"fail_code_counts"`
	SampleSummary     string           `json:"sample_summary,omitempty"`
}

type AnalyticsSubstitutionPair struct {
	RequestedModel  string  `json:"requested_model"`
	ResponseModel   string  `json:"response_model"`
	ResolvedModel   string  `json:"resolved_model"`
	Calls           int64   `json:"calls"`
	SharePct        float64 `json:"share_pct"`
	MatchesResolved bool    `json:"matches_resolved"`
	IsVariantSuffix bool    `json:"is_variant_suffix"`
}

type AnalyticsTelemetryResponse struct {
	GeneratedAtMS       int64                            `json:"generated_at_ms"`
	TPSMode             string                           `json:"tps_mode"`
	Dimension           string                           `json:"dimension"`
	Window              AnalyticsCubeWindow              `json:"window"`
	Coverage            AnalyticsTelemetryCoverage       `json:"coverage"`
	Summary             AnalyticsTelemetrySummary        `json:"summary"`
	Buckets             []AnalyticsTelemetryBucket       `json:"buckets"`
	ByDimension         []AnalyticsTelemetryDimensionRow `json:"by_dimension"`
	ModelProviderMatrix []AnalyticsTelemetryDimensionRow `json:"model_provider_matrix"`
	Scatter             []AnalyticsTelemetryScatterPoint `json:"scatter"`
	Movers              AnalyticsTelemetryMovers         `json:"movers"`
	FailureGroups       []AnalyticsFailureGroup          `json:"failure_groups"`
	SubstitutionPairs   []AnalyticsSubstitutionPair      `json:"substitution_pairs"`
}

type telemetryBucketAcc struct {
	bucketMS          int64
	calls             int64
	failedCalls       int64
	latency           *boundedFloatReservoir
	ttft              *boundedFloatReservoir
	tps               *boundedFloatReservoir
	rateLimit429      int64
	upstream5xx       int64
	streamTruncated   int64
	forceCooldown     int64
	clientCanceled499 int64
	otherFailed       int64
}

type telemetryDimAcc struct {
	key          string
	secondaryKey string
	calls        int64
	failedCalls  int64
	latency      *boundedFloatReservoir
	ttft         *boundedFloatReservoir
	tps          *boundedFloatReservoir
}

type telemetryMatrixKey struct {
	model    string
	provider string
}

type telemetryFailureGroupKey struct {
	model      string
	provider   string
	credential string
}

type telemetryFailureGroupAcc struct {
	key              telemetryFailureGroupKey
	calls            int64
	latestTS         int64
	statusCodeCounts map[string]int64
	failCodeCounts   map[string]int64
	sampleSummary    string
	sampleSummaryTS  int64
}

type telemetrySubPairKey struct {
	requestedModel string
	responseModel  string
	resolvedModel  string
}

type telemetrySubPairAcc struct {
	key             telemetrySubPairKey
	calls           int64
	matchesResolved bool
	isVariantSuffix bool
}

func (s *Service) AnalyticsTelemetry(ctx context.Context, req AnalyticsTelemetryRequest) (*AnalyticsTelemetryResponse, error) {
	if req.FromMS <= 0 || req.ToMS <= 0 || req.FromMS >= req.ToMS {
		return nil, errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
	}

	ctx, cancel := context.WithTimeout(ctx, defaultAnalyticsQueryTimeout)
	defer cancel()

	tzName, loc := resolveCubeLocation(req.Timezone)
	requestedGranularity := normalizeTelemetryGranularity(req.Granularity)
	granularity := initialCubeGranularity(requestedGranularity, req.FromMS, req.ToMS)
	tpsMode := normalizeTelemetryTPSMode(req.TPSMode)
	dimension := normalizeTelemetryDimension(req.Dimension)
	baseSeed := telemetryQuerySeed(req, tzName, granularity, tpsMode, dimension)
	filter, _, err := s.buildAnalyticsFilter(ctx, buildFilter(Request{
		FromMS:           req.FromMS,
		ToMS:             req.ToMS,
		SearchQuery:      req.SearchQuery,
		SearchAPIKeyHash: req.SearchAPIKeyHash,
		Filters:          req.Filters,
	}))
	if err != nil {
		return nil, err
	}

	tx, err := s.store.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	firstStoredMS, err := s.earliestStoredTimestampMSTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	rawCoverage, err := s.store.UsageArchives.RawCoverageTx(ctx, tx, req.FromMS, req.ToMS)
	if err != nil {
		return nil, err
	}
	isTruncated := rawCoverage.RawDeletedEventCount > 0
	retainedRequests := rawCoverage.RawEventCount
	if !isTruncated {
		retainedRequests, err = s.store.UsageArchives.RawEventCountTx(ctx, tx, req.FromMS, req.ToMS)
		if err != nil {
			return nil, err
		}
		rawCoverage.RawEventCount = retainedRequests
	}
	factRequests := retainedRequests + rawCoverage.RawDeletedEventCount

	retentionStartMS, err := usageeventrepo.EarliestEventTimestampMSTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	globalLatency := newBoundedFloatReservoir(telemetryGlobalReservoirCap, deriveTelemetrySeed(baseSeed, "global", "latency"))
	globalTTFT := newBoundedFloatReservoir(telemetryGlobalReservoirCap, deriveTelemetrySeed(baseSeed, "global", "ttft"))
	globalTPS := newBoundedFloatReservoir(telemetryGlobalReservoirCap, deriveTelemetrySeed(baseSeed, "global", "tps"))
	scatter := newBoundedReservoir[AnalyticsTelemetryScatterPoint](telemetryScatterCap, deriveTelemetrySeed(baseSeed, "scatter"))

	bucketMap := make(map[int64]*telemetryBucketAcc)
	dimMap := make(map[string]*telemetryDimAcc)
	currentDimCalls := make(map[string]int64)
	matrixMap := make(map[telemetryMatrixKey]*telemetryDimAcc)
	failureMap := make(map[telemetryFailureGroupKey]*telemetryFailureGroupAcc)
	subPairMap := make(map[telemetrySubPairKey]*telemetrySubPairAcc)
	var (
		totalCalls                int64
		failedCalls               int64
		missingResponseModelCalls int64
	)

	err = usageeventrepo.StreamTelemetryEventsTx(ctx, tx, filter, func(ev usageeventrepo.TelemetryEventRow) error {
		totalCalls++
		if ev.Failed {
			failedCalls++
		}

		bucketMS := cubeBucketMS(ev.TimestampMS, granularity, loc)
		bucket := bucketMap[bucketMS]
		if bucket == nil {
			if len(bucketMap) >= maxTelemetryBuckets {
				return ErrAnalyticsQueryLimitExceeded
			}
			bTag := strconv.FormatInt(bucketMS, 10)
			bucket = &telemetryBucketAcc{
				bucketMS: bucketMS,
				latency:  newBoundedFloatReservoir(telemetryBucketReservoirCap, deriveTelemetrySeed(baseSeed, "bucket", bTag, "latency")),
				ttft:     newBoundedFloatReservoir(telemetryBucketReservoirCap, deriveTelemetrySeed(baseSeed, "bucket", bTag, "ttft")),
				tps:      newBoundedFloatReservoir(telemetryBucketReservoirCap, deriveTelemetrySeed(baseSeed, "bucket", bTag, "tps")),
			}
			bucketMap[bucketMS] = bucket
		}
		bucket.calls++

		dimKey := telemetryDimensionValue(ev, dimension)
		if dimKey != "" {
			if _, exists := currentDimCalls[dimKey]; !exists && len(currentDimCalls) >= maxTelemetryDistinctDimensions {
				return ErrAnalyticsQueryLimitExceeded
			}
			currentDimCalls[dimKey]++
		}
		dimAcc := dimMap[dimKey]
		if dimAcc == nil && len(dimMap) < telemetryMaxTrackedDimKeys {
			resCap := telemetryDimensionReservoirCap
			if len(dimMap) >= telemetryHighCapDimKeys {
				resCap = telemetryOverflowDimReservoirCap
			}
			dimAcc = &telemetryDimAcc{
				key:     dimKey,
				latency: newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "dim", dimKey, "latency")),
				ttft:    newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "dim", dimKey, "ttft")),
				tps:     newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "dim", dimKey, "tps")),
			}
			dimMap[dimKey] = dimAcc
		}
		if dimAcc != nil {
			dimAcc.calls++
		}
		matrixKey := telemetryMatrixKey{model: ev.AnalyticsModel, provider: ev.Provider}
		matrixAcc := matrixMap[matrixKey]
		if matrixAcc == nil && len(matrixMap) < telemetryMaxTrackedMatrixKeys {
			resCap := telemetryDimensionReservoirCap
			if len(matrixMap) >= telemetryHighCapDimKeys {
				resCap = telemetryOverflowDimReservoirCap
			}
			matrixAcc = &telemetryDimAcc{
				key:          matrixKey.model,
				secondaryKey: matrixKey.provider,
				latency:      newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "matrix", matrixKey.model, matrixKey.provider, "latency")),
				ttft:         newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "matrix", matrixKey.model, matrixKey.provider, "ttft")),
				tps:          newBoundedFloatReservoir(resCap, deriveTelemetrySeed(baseSeed, "matrix", matrixKey.model, matrixKey.provider, "tps")),
			}
			matrixMap[matrixKey] = matrixAcc
		}
		if matrixAcc != nil {
			matrixAcc.calls++
		}

		if ev.LatencyMS > 0 {
			lat := float64(ev.LatencyMS)
			globalLatency.Add(lat)
			bucket.latency.Add(lat)
			if dimAcc != nil {
				dimAcc.latency.Add(lat)
			}
			if matrixAcc != nil {
				matrixAcc.latency.Add(lat)
			}
		}
		if ev.TTFTMS > 0 {
			ttft := float64(ev.TTFTMS)
			globalTTFT.Add(ttft)
			bucket.ttft.Add(ttft)
			if dimAcc != nil {
				dimAcc.ttft.Add(ttft)
			}
			if matrixAcc != nil {
				matrixAcc.ttft.Add(ttft)
			}
		}
		effOut := telemetryEffectiveOutputTokens(
			ev.ResolvedModel,
			ev.RequestedModel,
			ev.AnalyticsModel,
			ev.ExecutorType,
			ev.RawProvider,
			ev.AuthProviderSnapshot,
			ev.Provider,
			ev.AuthType,
			ev.OutputTokens,
			ev.ReasoningTokens,
		)
		tpsVal, hasTPS := computeTelemetryTPS(tpsMode, ev.Stream, ev.LatencyMS, ev.TTFTMS, effOut)
		if hasTPS {
			globalTPS.Add(tpsVal)
			bucket.tps.Add(tpsVal)
			if dimAcc != nil {
				dimAcc.tps.Add(tpsVal)
			}
			if matrixAcc != nil {
				matrixAcc.tps.Add(tpsVal)
			}
		}

		if ev.TTFTMS > 0 && ev.LatencyMS > 0 {
			var scatterTPS *float64
			if hasTPS {
				v := tpsVal
				scatterTPS = &v
			}
			scatter.Add(AnalyticsTelemetryScatterPoint{
				TimestampMS: ev.TimestampMS,
				TTFTMS:      ev.TTFTMS,
				LatencyMS:   ev.LatencyMS,
				TPS:         scatterTPS,
				Model:       ev.AnalyticsModel,
				Provider:    ev.Provider,
				Failed:      ev.Failed,
			})
		}

		if ev.Failed {
			bucket.failedCalls++
			if dimAcc != nil {
				dimAcc.failedCalls++
			}
			if matrixAcc != nil {
				matrixAcc.failedCalls++
			}
			failCodeLower := usage.NormalizePublicFailCode(ev.FailCode)
			failSummaryLower := strings.ToLower(strings.TrimSpace(ev.FailSummary))
			switch {
			case failCodeLower == "stream_truncated" ||
				strings.Contains(failSummaryLower, "stream_truncated") ||
				strings.Contains(failSummaryLower, "stream truncated"):
				bucket.streamTruncated++
			case failCodeLower == "force_cooldown" ||
				strings.Contains(failSummaryLower, "force_cooldown") ||
				strings.Contains(failSummaryLower, "force cooldown"):
				bucket.forceCooldown++
			case ev.FailStatusCode == 429 ||
				failCodeLower == "code_429" ||
				failCodeLower == "rate_limit_exceeded" ||
				failCodeLower == "credits_exhausted" ||
				strings.Contains(failSummaryLower, "upstream 429") ||
				strings.Contains(failSummaryLower, "rate limit"):
				bucket.rateLimit429++
			case ev.FailStatusCode == 499 || failCodeLower == "context_canceled":
				bucket.clientCanceled499++
			case ev.FailStatusCode >= 500 && ev.FailStatusCode <= 599:
				bucket.upstream5xx++
			default:
				bucket.otherFailed++
			}

			fgKey := telemetryFailureGroupKey{
				model:      ev.AnalyticsModel,
				provider:   ev.Provider,
				credential: ev.Credential,
			}
			fg := failureMap[fgKey]
			if fg == nil && len(failureMap) < telemetryMaxTrackedFailureGroups {
				fg = &telemetryFailureGroupAcc{
					key:              fgKey,
					statusCodeCounts: make(map[string]int64),
					failCodeCounts:   make(map[string]int64),
				}
				failureMap[fgKey] = fg
			}
			if fg != nil {
				fg.calls++
				if ev.TimestampMS > fg.latestTS {
					fg.latestTS = ev.TimestampMS
				}
				if ev.FailStatusCode > 0 {
					statusKey := strconv.FormatInt(ev.FailStatusCode, 10)
					if _, exists := fg.statusCodeCounts[statusKey]; exists || len(fg.statusCodeCounts) < telemetryMaxStatusFailCodeKeys {
						fg.statusCodeCounts[statusKey]++
					}
				}
				if failCodeLower != "" {
					fg.failCodeCounts[failCodeLower]++
				}
				if ev.TimestampMS >= fg.sampleSummaryTS && strings.TrimSpace(ev.FailSummary) != "" {
					fg.sampleSummary = ev.FailSummary
					fg.sampleSummaryTS = ev.TimestampMS
				}
			}
		}

		trimmedRespModel := strings.TrimSpace(ev.ResponseModel)
		if trimmedRespModel == "" {
			missingResponseModelCalls++
		} else {
			trimmedReqModel := strings.TrimSpace(ev.RequestedModel)
			if trimmedReqModel != "" && !strings.EqualFold(trimmedReqModel, trimmedRespModel) {
				trimmedResolvedModel := strings.TrimSpace(ev.ResolvedModel)
				subKey := telemetrySubPairKey{
					requestedModel: trimmedReqModel,
					responseModel:  trimmedRespModel,
					resolvedModel:  trimmedResolvedModel,
				}
				sub := subPairMap[subKey]
				if sub == nil && len(subPairMap) < telemetryMaxTrackedSubPairs {
					sub = &telemetrySubPairAcc{
						key:             subKey,
						matchesResolved: trimmedResolvedModel != "" && strings.EqualFold(trimmedResolvedModel, trimmedRespModel),
						isVariantSuffix: isModelVariantSuffixPair(trimmedReqModel, trimmedRespModel),
					}
					subPairMap[subKey] = sub
				}
				if sub != nil {
					sub.calls++
				}
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	spanMS := req.ToMS - req.FromMS
	prevFromMS := req.FromMS - spanMS
	prevToMS := req.FromMS
	movers := AnalyticsTelemetryMovers{
		Risers:       []AnalyticsTelemetryMover{},
		Fallers:      []AnalyticsTelemetryMover{},
		BaselineMode: BaselineModeUnavailable,
	}
	if prevFromMS > 0 {
		prevFilter := filter
		prevFilter.FromMS, prevFilter.ToMS = prevFromMS, prevToMS
		prevFilter.AggregateRowLimit = maxTelemetryPreviousBucketRows + 1
		subHourOffset := locationHasSubHourOffset(loc, prevFromMS, prevToMS)
		prevRawBucketMS := cubeHourMS
		if subHourOffset {
			prevRawBucketMS = cubeQuarterHourMS
		}
		useCubeIfReady := !subHourOffset && !hasCubeEventOnlyFilters(prevFilter)
		prevRows, _, prevErr := usageeventrepo.QueryTelemetryDimensionBucketsWithBucketTx(ctx, tx, prevFilter, dimension, useCubeIfReady, prevRawBucketMS)
		if prevErr != nil {
			return nil, prevErr
		}
		movers, err = buildTelemetryMovers(ctx, dimension, currentDimCalls, prevRows, granularity, loc)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	buckets := materializeTelemetryBuckets(bucketMap)
	byDimension := materializeTelemetryDimensionRows(dimMap, telemetryMaxDimensionRows)
	matrix := materializeTelemetryDimensionRows(matrixMap, telemetryMaxMatrixRows)
	failureGroups := materializeTelemetryFailureGroups(failureMap, failedCalls)
	subPairs := materializeTelemetrySubstitutionPairs(subPairMap, totalCalls)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	limitations := make([]string, 0, 1)
	mode := cubeSourceRaw
	if isTruncated {
		limitations = append(limitations, "telemetry_requires_raw_events")
		if retainedRequests > 0 {
			mode = "mixed"
		} else {
			mode = "raw_incomplete"
		}
	}
	analyticsCoverage := &AnalyticsCoverage{
		Scope:                 "time_range",
		Mode:                  mode,
		RawComplete:           !isTruncated && !rawCoverage.Incomplete,
		CoreAggregateUsed:     false,
		RawEventCount:         retainedRequests,
		RawDeletedEventCount:  rawCoverage.RawDeletedEventCount,
		MinDeletedTimestampMS: rawCoverage.MinDeletedTimestampMS,
		MaxDeletedTimestampMS: rawCoverage.MaxDeletedTimestampMS,
		Incomplete:            rawCoverage.Incomplete,
		FidelityLimitations:   limitations,
	}
	if len(rawCoverage.IncompleteDays) > 0 {
		analyticsCoverage.IncompleteDays = incompleteDayViews(rawCoverage.IncompleteDays)
	}

	successCalls := totalCalls - failedCalls
	if successCalls < 0 {
		successCalls = 0
	}

	return &AnalyticsTelemetryResponse{
		GeneratedAtMS: time.Now().UnixMilli(),
		TPSMode:       tpsMode,
		Dimension:     dimension,
		Window: AnalyticsCubeWindow{
			FromMS:               req.FromMS,
			ToMS:                 req.ToMS,
			Timezone:             tzName,
			RequestedGranularity: requestedGranularity,
			Granularity:          granularity,
			Coarsened:            false,
			FirstStoredMS:        firstStoredMS,
		},
		Coverage: AnalyticsTelemetryCoverage{
			FactRequests:              factRequests,
			RetainedRequests:          retainedRequests,
			RetentionStartMS:          retentionStartMS,
			IsTruncatedByRetention:    isTruncated,
			MissingResponseModelCalls: missingResponseModelCalls,
			AnalyticsCoverage:         analyticsCoverage,
		},
		Summary: AnalyticsTelemetrySummary{
			TotalCalls:  totalCalls,
			FailedCalls: failedCalls,
			SuccessRate: ratio(successCalls, totalCalls) * 100.0,
			Latency:     globalLatency.Stats(),
			TTFT:        globalTTFT.Stats(),
			TPS:         globalTPS.Stats(),
		},
		Buckets:             buckets,
		ByDimension:         byDimension,
		ModelProviderMatrix: matrix,
		Scatter:             scatter.Items(),
		Movers:              movers,
		FailureGroups:       failureGroups,
		SubstitutionPairs:   subPairs,
	}, nil
}

func normalizeTelemetryGranularity(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case cubeGranularityHour:
		return cubeGranularityHour
	case cubeGranularityDay:
		return cubeGranularityDay
	default:
		return cubeGranularityAuto
	}
}

func normalizeTelemetryTPSMode(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case TelemetryTPSModeIncludeTTFT:
		return TelemetryTPSModeIncludeTTFT
	default:
		return TelemetryTPSModeExcludeTTFT
	}
}

func normalizeTelemetryDimension(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case TelemetryDimensionProvider:
		return TelemetryDimensionProvider
	case TelemetryDimensionCredential:
		return TelemetryDimensionCredential
	default:
		return TelemetryDimensionModel
	}
}

func telemetryDimensionValue(ev usageeventrepo.TelemetryEventRow, dimension string) string {
	switch dimension {
	case TelemetryDimensionProvider:
		return ev.Provider
	case TelemetryDimensionCredential:
		return ev.Credential
	default:
		return ev.AnalyticsModel
	}
}

func telemetryEffectiveOutputTokens(
	resolvedModel string,
	requestedModel string,
	analyticsModel string,
	executorType string,
	rawProvider string,
	providerSnapshot string,
	provider string,
	authType string,
	outputTokens int64,
	reasoningTokens int64,
) int64 {
	if outputTokens < 0 {
		outputTokens = 0
	}
	if reasoningTokens < 0 {
		reasoningTokens = 0
	}
	if reasoningTokens == 0 {
		return outputTokens
	}
	effectiveProvider := rawProvider
	if effectiveProvider == "" {
		effectiveProvider = provider
	}
	if usage.ReasoningTokensSeparateFromOutput(usage.CacheInputContext{
		ResolvedModel:    resolvedModel,
		RequestedModel:   requestedModel,
		DisplayModel:     analyticsModel,
		ExecutorType:     executorType,
		Provider:         effectiveProvider,
		ProviderSnapshot: providerSnapshot,
		AuthType:         authType,
	}) {
		return outputTokens + reasoningTokens
	}
	return outputTokens
}

func computeTelemetryTPS(tpsMode string, stream bool, latencyMS, ttftMS, effectiveOutputTokens int64) (float64, bool) {
	if effectiveOutputTokens <= 0 {
		return 0, false
	}
	if tpsMode == TelemetryTPSModeIncludeTTFT {
		if latencyMS <= 0 {
			return 0, false
		}
		v := float64(effectiveOutputTokens) / (float64(latencyMS) / 1000.0)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	}
	if !stream || ttftMS <= 0 || latencyMS <= ttftMS {
		return 0, false
	}
	v := float64(effectiveOutputTokens) / (float64(latencyMS-ttftMS) / 1000.0)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func sanitizeTelemetryFailSummary(raw string) string {
	sanitized := telemetryURLPattern.ReplaceAllString(raw, "[redacted-url]")
	sanitized = telemetryEmailPattern.ReplaceAllString(sanitized, "[redacted-email]")
	sanitized = usage.FailSummaryFromBody(sanitized)
	if sanitized == "" {
		return ""
	}
	if utf8.RuneCountInString(sanitized) <= telemetryMaxSummaryRunes && len(sanitized) <= telemetryMaxSummaryRunes {
		return sanitized
	}
	const ellipsis = "..."
	limit := telemetryMaxSummaryRunes - len(ellipsis)
	var b strings.Builder
	runes := 0
	for _, r := range sanitized {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = len(string(r))
		}
		if runes+1 > limit || b.Len()+size > limit {
			break
		}
		b.WriteRune(r)
		runes++
	}
	b.WriteString(ellipsis)
	return b.String()
}

func telemetryQuerySeed(req AnalyticsTelemetryRequest, tzName, granularity, tpsMode, dimension string) uint64 {
	h := fnv.New64a()
	writeStr := func(s string) {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(s))
	}
	writeSlice := func(name string, values []string) {
		writeStr(name)
		writeStr(strconv.Itoa(len(values)))
		for _, v := range values {
			writeStr(v)
		}
	}
	writeStr(strconv.FormatInt(req.FromMS, 10))
	writeStr(strconv.FormatInt(req.ToMS, 10))
	writeStr(tzName)
	writeStr(granularity)
	writeStr(tpsMode)
	writeStr(dimension)
	writeStr(req.SearchQuery)
	writeStr(req.SearchAPIKeyHash)
	f := req.Filters
	writeSlice("models", f.Models)
	writeSlice("providers", f.Providers)
	writeSlice("accounts", f.Accounts)
	writeSlice("credential_ids", f.CredentialIDs)
	writeSlice("auth_files", f.AuthFiles)
	writeSlice("auth_indices", f.AuthIndices)
	writeSlice("api_key_hashes", f.APIKeyHashes)
	writeSlice("source_hashes", f.SourceHashes)
	writeSlice("project_ids", f.ProjectIDs)
	writeSlice("request_types", f.RequestTypes)
	writeSlice("header_error_kinds", f.HeaderErrorKinds)
	writeSlice("header_error_codes", f.HeaderErrorCodes)
	writeSlice("header_quota_plans", f.HeaderQuotaPlans)
	writeSlice("header_trace_ids", f.HeaderTraceIDs)
	writeStr(f.ClientCategory)
	writeSlice("client_categories", f.ClientCategories)
	writeStr(f.FailCode)
	writeSlice("fail_codes", f.FailCodes)
	if f.IncludeFailed == nil {
		writeStr("include_failed:nil")
	} else {
		writeStr("include_failed:" + strconv.FormatBool(*f.IncludeFailed))
	}
	writeStr("failed_only:" + strconv.FormatBool(f.FailedOnly))
	writeStr("min_latency_ms:" + strconv.FormatInt(f.MinLatencyMS, 10))
	writeStr(f.CacheStatus)
	return h.Sum64()
}

func materializeTelemetryBuckets(bucketMap map[int64]*telemetryBucketAcc) []AnalyticsTelemetryBucket {
	keys := make([]int64, 0, len(bucketMap))
	for k := range bucketMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]AnalyticsTelemetryBucket, 0, len(keys))
	for _, k := range keys {
		acc := bucketMap[k]
		latStats := acc.latency.Stats()
		ttftStats := acc.ttft.Stats()
		tpsStats := acc.tps.Stats()
		out = append(out, AnalyticsTelemetryBucket{
			BucketMS:          acc.bucketMS,
			Calls:             acc.calls,
			FailedCalls:       acc.failedCalls,
			LatencyP50MS:      latStats.P50,
			LatencyP95MS:      latStats.P95,
			TTFTP50MS:         ttftStats.P50,
			TTFTP95MS:         ttftStats.P95,
			TPSP50:            tpsStats.P50,
			TPSP95:            tpsStats.P95,
			RateLimit429:      acc.rateLimit429,
			Upstream5xx:       acc.upstream5xx,
			StreamTruncated:   acc.streamTruncated,
			ForceCooldown:     acc.forceCooldown,
			ClientCanceled499: acc.clientCanceled499,
			OtherFailed:       acc.otherFailed,
		})
	}
	return out
}

func materializeTelemetryDimensionRows[K comparable](m map[K]*telemetryDimAcc, limit int) []AnalyticsTelemetryDimensionRow {
	out := make([]AnalyticsTelemetryDimensionRow, 0, len(m))
	for _, acc := range m {
		successCalls := acc.calls - acc.failedCalls
		if successCalls < 0 {
			successCalls = 0
		}
		out = append(out, AnalyticsTelemetryDimensionRow{
			Key:          acc.key,
			SecondaryKey: acc.secondaryKey,
			Calls:        acc.calls,
			FailedCalls:  acc.failedCalls,
			SuccessRate:  ratio(successCalls, acc.calls) * 100.0,
			Latency:      acc.latency.Stats(),
			TTFT:         acc.ttft.Stats(),
			TPS:          acc.tps.Stats(),
		})
	}
	slices.SortFunc(out, func(a, b AnalyticsTelemetryDimensionRow) int {
		if a.Calls != b.Calls {
			if a.Calls > b.Calls {
				return -1
			}
			return 1
		}
		if a.Key != b.Key {
			return strings.Compare(a.Key, b.Key)
		}
		return strings.Compare(a.SecondaryKey, b.SecondaryKey)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func materializeTelemetryFailureGroups(m map[telemetryFailureGroupKey]*telemetryFailureGroupAcc, totalFailedCalls int64) []AnalyticsFailureGroup {
	items := make([]*telemetryFailureGroupAcc, 0, len(m))
	for _, acc := range m {
		items = append(items, acc)
	}
	slices.SortFunc(items, func(a, b *telemetryFailureGroupAcc) int {
		if a.calls != b.calls {
			if a.calls > b.calls {
				return -1
			}
			return 1
		}
		if a.latestTS != b.latestTS {
			if a.latestTS > b.latestTS {
				return -1
			}
			return 1
		}
		if a.key.model != b.key.model {
			return strings.Compare(a.key.model, b.key.model)
		}
		if a.key.provider != b.key.provider {
			return strings.Compare(a.key.provider, b.key.provider)
		}
		return strings.Compare(a.key.credential, b.key.credential)
	})
	if len(items) > telemetryMaxFailureGroups {
		items = items[:telemetryMaxFailureGroups]
	}
	out := make([]AnalyticsFailureGroup, 0, len(items))
	for _, acc := range items {
		sharePct := 0.0
		if totalFailedCalls > 0 {
			sharePct = float64(acc.calls) / float64(totalFailedCalls) * 100.0
		}
		out = append(out, AnalyticsFailureGroup{
			Model:             acc.key.model,
			Provider:          acc.key.provider,
			Credential:        acc.key.credential,
			Calls:             acc.calls,
			SharePct:          sharePct,
			LatestTimestampMS: acc.latestTS,
			StatusCodeCounts:  acc.statusCodeCounts,
			FailCodeCounts:    acc.failCodeCounts,
			SampleSummary:     sanitizeTelemetryFailSummary(acc.sampleSummary),
		})
	}
	return out
}

func materializeTelemetrySubstitutionPairs(m map[telemetrySubPairKey]*telemetrySubPairAcc, totalCalls int64) []AnalyticsSubstitutionPair {
	items := make([]*telemetrySubPairAcc, 0, len(m))
	for _, acc := range m {
		items = append(items, acc)
	}
	slices.SortFunc(items, func(a, b *telemetrySubPairAcc) int {
		if a.calls != b.calls {
			if a.calls > b.calls {
				return -1
			}
			return 1
		}
		if a.key.requestedModel != b.key.requestedModel {
			return strings.Compare(a.key.requestedModel, b.key.requestedModel)
		}
		if a.key.responseModel != b.key.responseModel {
			return strings.Compare(a.key.responseModel, b.key.responseModel)
		}
		return strings.Compare(a.key.resolvedModel, b.key.resolvedModel)
	})
	if len(items) > telemetryMaxSubstitutionPairs {
		items = items[:telemetryMaxSubstitutionPairs]
	}
	out := make([]AnalyticsSubstitutionPair, 0, len(items))
	for _, acc := range items {
		sharePct := 0.0
		if totalCalls > 0 {
			sharePct = float64(acc.calls) / float64(totalCalls) * 100.0
		}
		out = append(out, AnalyticsSubstitutionPair{
			RequestedModel:  acc.key.requestedModel,
			ResponseModel:   acc.key.responseModel,
			ResolvedModel:   acc.key.resolvedModel,
			Calls:           acc.calls,
			SharePct:        sharePct,
			MatchesResolved: acc.matchesResolved,
			IsVariantSuffix: acc.isVariantSuffix,
		})
	}
	return out
}

var modelVariantRoutingSuffixes = []string{
	"-thinking", ":thinking",
	"-minimal", ":minimal",
	"-medium", ":medium",
	"-xhigh", ":xhigh",
	"-high", ":high",
	"-fast", ":fast",
	"-none", ":none",
	"-auto", ":auto",
	"-low", ":low",
	"-max", ":max",
	"-any", ":any",
}

func isModelVariantSuffixPair(requestedModel, responseModel string) bool {
	reqLower := strings.ToLower(strings.TrimSpace(requestedModel))
	respLower := strings.ToLower(strings.TrimSpace(responseModel))
	if reqLower == "" || respLower == "" || reqLower == respLower {
		return false
	}
	cur := reqLower
	for range 2 {
		stripped := false
		for _, suffix := range modelVariantRoutingSuffixes {
			if len(cur) > len(suffix) && strings.HasSuffix(cur, suffix) {
				cur = cur[:len(cur)-len(suffix)]
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
		if cur == respLower {
			return true
		}
	}
	return false
}

func buildTelemetryMovers(
	ctx context.Context,
	dimension string,
	currentDimCalls map[string]int64,
	prevRows []usageeventrepo.TelemetryDimensionBucketRow,
	granularity string,
	loc *time.Location,
) (AnalyticsTelemetryMovers, error) {
	if len(currentDimCalls) > maxTelemetryDistinctDimensions || len(prevRows) > maxTelemetryPreviousBucketRows {
		return AnalyticsTelemetryMovers{}, ErrAnalyticsQueryLimitExceeded
	}
	prevTotals := make(map[string]int64)
	prevBuckets := make(map[string]map[int64]int64)
	allKeys := make(map[string]struct{}, len(currentDimCalls))
	for key, calls := range currentDimCalls {
		if key != "" && calls > 0 {
			allKeys[key] = struct{}{}
		}
	}
	for _, row := range prevRows {
		if err := ctx.Err(); err != nil {
			return AnalyticsTelemetryMovers{}, err
		}
		if row.Key == "" || row.Calls <= 0 {
			continue
		}
		if _, exists := prevTotals[row.Key]; !exists && len(prevTotals) >= maxTelemetryDistinctDimensions {
			return AnalyticsTelemetryMovers{}, ErrAnalyticsQueryLimitExceeded
		}
		allKeys[row.Key] = struct{}{}
		prevTotals[row.Key] += row.Calls
		bucketMS := cubeBucketMS(row.BucketMS, granularity, loc)
		bm := prevBuckets[row.Key]
		if bm == nil {
			bm = make(map[int64]int64)
			prevBuckets[row.Key] = bm
		}
		bm[bucketMS] += row.Calls
	}

	if len(prevTotals) == 0 && len(allKeys) == 0 {
		return AnalyticsTelemetryMovers{
			Risers:       []AnalyticsTelemetryMover{},
			Fallers:      []AnalyticsTelemetryMover{},
			BaselineMode: BaselineModeUnavailable,
		}, nil
	}

	risers := make([]AnalyticsTelemetryMover, 0)
	fallers := make([]AnalyticsTelemetryMover, 0)
	anyRobust := false

	for key := range allKeys {
		if err := ctx.Err(); err != nil {
			return AnalyticsTelemetryMovers{}, err
		}
		currCalls := currentDimCalls[key]
		prevCalls := prevTotals[key]

		if prevCalls == 0 {
			if currCalls < telemetryMoverMinPeakCalls {
				continue
			}
			risers = append(risers, AnalyticsTelemetryMover{
				Key:           key,
				Dimension:     dimension,
				CurrentCalls:  currCalls,
				PreviousCalls: 0,
				BaselineCalls: 0,
				DeltaCalls:    float64(currCalls),
				DeltaPct:      nil,
				ZScore:        nil,
				Direction:     "riser",
				Kind:          "new",
			})
			continue
		}

		var prevBucketVals []float64
		if bm := prevBuckets[key]; len(bm) > 0 {
			prevBucketVals = make([]float64, 0, len(bm))
			for _, cnt := range bm {
				prevBucketVals = append(prevBucketVals, float64(cnt))
			}
		}

		baseline, dispersion, mode := computeRobustBaselineAndDispersion(float64(prevCalls), prevBucketVals, nil, false)
		if mode == BaselineModeRobust {
			anyRobust = true
		}
		delta := float64(currCalls) - baseline
		zScore := ComputeMoverZScore(float64(currCalls), baseline, dispersion)
		peak := max(currCalls, prevCalls)
		if math.Abs(zScore) < telemetryMoverMinZScore || peak < telemetryMoverMinPeakCalls || math.Abs(delta) < telemetryMoverMinAbsDelta {
			continue
		}
		var deltaPct *float64
		if baseline > 0 {
			pct := (delta / baseline) * 100.0
			deltaPct = &pct
		}
		kind := "normal"
		if currCalls == 0 {
			kind = "silent"
		}
		direction := "riser"
		if delta < 0 {
			direction = "faller"
		}
		z := zScore
		mover := AnalyticsTelemetryMover{
			Key:           key,
			Dimension:     dimension,
			CurrentCalls:  currCalls,
			PreviousCalls: prevCalls,
			BaselineCalls: baseline,
			DeltaCalls:    delta,
			DeltaPct:      deltaPct,
			ZScore:        &z,
			Direction:     direction,
			Kind:          kind,
		}
		if direction == "riser" {
			risers = append(risers, mover)
		} else {
			fallers = append(fallers, mover)
		}
	}

	sortMovers := func(items []AnalyticsTelemetryMover) {
		slices.SortFunc(items, func(a, b AnalyticsTelemetryMover) int {
			aNew := a.Kind == "new"
			bNew := b.Kind == "new"
			if aNew != bNew {
				if !aNew {
					return -1
				}
				return 1
			}
			if aNew {
				if a.CurrentCalls != b.CurrentCalls {
					if a.CurrentCalls > b.CurrentCalls {
						return -1
					}
					return 1
				}
				return strings.Compare(a.Key, b.Key)
			}
			absZA := 0.0
			if a.ZScore != nil {
				absZA = math.Abs(*a.ZScore)
			}
			absZB := 0.0
			if b.ZScore != nil {
				absZB = math.Abs(*b.ZScore)
			}
			if absZA != absZB {
				if absZA > absZB {
					return -1
				}
				return 1
			}
			absDA := math.Abs(a.DeltaCalls)
			absDB := math.Abs(b.DeltaCalls)
			if absDA != absDB {
				if absDA > absDB {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Key, b.Key)
		})
	}
	sortMovers(risers)
	sortMovers(fallers)
	if len(risers) > telemetryMaxMoversPerSide {
		risers = risers[:telemetryMaxMoversPerSide]
	}
	if len(fallers) > telemetryMaxMoversPerSide {
		fallers = fallers[:telemetryMaxMoversPerSide]
	}

	baselineMode := BaselineModeRaw
	if len(prevTotals) == 0 {
		baselineMode = BaselineModeUnavailable
	} else if anyRobust {
		baselineMode = BaselineModeRobust
	}
	return AnalyticsTelemetryMovers{
		Risers:       risers,
		Fallers:      fallers,
		BaselineMode: baselineMode,
	}, nil
}
