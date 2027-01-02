package monitoring

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	WrappedModeCalendarYear = "calendar_year"
	WrappedModeTrailing365D = "trailing_365d"
	WrappedModeCustom       = "custom"

	WrappedScopeInstance = "instance"
	WrappedScopeAPIKey   = "api_key"

	maxWrappedSpanMS             = int64(366 * 24 * time.Hour / time.Millisecond)
	maxWrappedConcurrencySamples = 2_000_000
	wrappedRawFallbackRowLimit   = 250_000
	wrappedAnalyticsQueryTimeout = 45 * time.Second
	wrappedHighlightsScanBudget  = 18 * time.Second
	wrappedMinReignDays          = 10
	wrappedReignSmoothHalfWindow = 7
)

type WrappedScopeRequest struct {
	Kind       string `json:"kind,omitempty"`
	APIKeyHash string `json:"api_key_hash,omitempty"`
}

type WrappedRequest struct {
	Mode     string              `json:"mode,omitempty"`
	Year     int                 `json:"year,omitempty"`
	FromMS   int64               `json:"from_ms,omitempty"`
	ToMS     int64               `json:"to_ms,omitempty"`
	Timezone string              `json:"timezone,omitempty"`
	Scope    WrappedScopeRequest `json:"scope,omitempty"`
}

type WrappedSnapshotMeta struct {
	GeneratedAtMS               int64  `json:"generated_at_ms"`
	CubeWatermarkEventID        int64  `json:"cube_watermark_event_id,omitempty"`
	CubeStructureRevision       string `json:"cube_structure_revision,omitempty"`
	PricingRevision             string `json:"pricing_revision,omitempty"`
	Mode                        string `json:"mode"`
	Year                        int    `json:"year,omitempty"`
	FromMS                      int64  `json:"from_ms"`
	ToMS                        int64  `json:"to_ms"`
	FromDate                    string `json:"from_date"`
	ToDate                      string `json:"to_date"`
	Timezone                    string `json:"timezone"`
	TimezoneSubhourApproximated bool   `json:"timezone_subhour_approximated"`
	ScopeKind                   string `json:"scope_kind"`
	ScopeLabel                  string `json:"scope_label"`
}

type WrappedSummaryCoverage struct {
	Source                   string                           `json:"source"`
	CubeReady                bool                             `json:"cube_ready"`
	PreCubeDeletedHistory    bool                             `json:"pre_cube_deleted_history"`
	HistoricalBandingPartial bool                             `json:"historical_banding_partial"`
	RawDeletedEventCount     int64                            `json:"raw_deleted_event_count"`
	Incomplete               bool                             `json:"incomplete"`
	IncompleteDays           []AnalyticsCoverageIncompleteDay `json:"incomplete_days,omitempty"`
	FirstStoredMS            *int64                           `json:"first_stored_ms,omitempty"`
	IsPartialYear            bool                             `json:"is_partial_year"`
	WindowDays               int                              `json:"window_days"`
	ActiveSpanDays           int                              `json:"active_span_days"`
	Limitations              []string                         `json:"limitations,omitempty"`
}

type WrappedPricingTruth struct {
	Basis                    string  `json:"basis"`
	PricingUnavailable       bool    `json:"pricing_unavailable"`
	PricedRequests           int64   `json:"priced_requests"`
	TotalRequests            int64   `json:"total_requests"`
	PricedRatio              float64 `json:"priced_ratio"`
	UnpricedRequests         int64   `json:"unpriced_requests"`
	HistoricalBandingPartial bool    `json:"historical_banding_partial"`
	DegradedReason           string  `json:"degraded_reason,omitempty"`
}

type WrappedTotals struct {
	Requests                   int64    `json:"requests"`
	SuccessRequests            int64    `json:"success_requests"`
	FailedRequests             int64    `json:"failed_requests"`
	SuccessRatePct             float64  `json:"success_rate_pct"`
	TotalTokens                int64    `json:"total_tokens"`
	UncachedInputTokens        int64    `json:"uncached_input_tokens"`
	CacheReadTokens            int64    `json:"cache_read_tokens"`
	CacheCreationTokens        int64    `json:"cache_creation_tokens"`
	RegularOutputTokens        int64    `json:"regular_output_tokens"`
	ReasoningTokens            int64    `json:"reasoning_tokens"`
	LongContextInputTokens     int64    `json:"long_context_input_tokens"`
	LongContextRatio           float64  `json:"long_context_ratio"`
	ActiveDays                 int      `json:"active_days"`
	LongestStreakDays          int      `json:"longest_streak_days"`
	LongestStreakFrom          string   `json:"longest_streak_from,omitempty"`
	LongestStreakTo            string   `json:"longest_streak_to,omitempty"`
	PeakDayDate                string   `json:"peak_day_date,omitempty"`
	PeakDayTokens              int64    `json:"peak_day_tokens"`
	PeakHour                   int      `json:"peak_hour"`
	NightSharePct              float64  `json:"night_share_pct"`
	WeekendSharePct            float64  `json:"weekend_share_pct"`
	EstimatedCostUSD           *float64 `json:"estimated_cost_usd"`
	EstimatedCacheNetSavingUSD *float64 `json:"estimated_cache_net_saving_usd"`
	CacheHitRatio              float64  `json:"cache_hit_ratio"`
	AvgLatencyMS               *float64 `json:"avg_latency_ms"`
	AvgTTFTMS                  *float64 `json:"avg_ttft_ms"`
	AvgStreamTPS               *float64 `json:"avg_stream_tps"`
}

type WrappedDailyPoint struct {
	DayIdx           int      `json:"day_idx"`
	Date             string   `json:"date"`
	Tokens           int64    `json:"tokens"`
	Calls            int64    `json:"calls"`
	DominantModelIdx int      `json:"dominant_model_idx"`
	ByModel          [7]int64 `json:"by_model"`
}

type WrappedMonthSummary struct {
	Month            string   `json:"month"`
	Tokens           int64    `json:"tokens"`
	Calls            int64    `json:"calls"`
	EstimatedCostUSD *float64 `json:"estimated_cost_usd"`
	UnpricedRequests int64    `json:"unpriced_requests"`
}

type WrappedModelSummary struct {
	Name              string   `json:"name"`
	Tokens            int64    `json:"tokens"`
	Calls             int64    `json:"calls"`
	SharePct          float64  `json:"share_pct"`
	EstimatedCostUSD  *float64 `json:"estimated_cost_usd"`
	UnpricedRequests  int64    `json:"unpriced_requests"`
	FirstDay          string   `json:"first_day,omitempty"`
	LastDay           string   `json:"last_day,omitempty"`
	LongContextTokens int64    `json:"long_context_tokens"`
}

type WrappedModelReign struct {
	ModelIdx  int     `json:"model_idx"`
	ModelName string  `json:"model_name"`
	StartDay  int     `json:"start_day"`
	EndDay    int     `json:"end_day"`
	StartDate string  `json:"start_date"`
	EndDate   string  `json:"end_date"`
	SharePct  float64 `json:"share_pct"`
}

type WrappedProviderSummary struct {
	Name           string   `json:"name"`
	Tokens         int64    `json:"tokens"`
	Calls          int64    `json:"calls"`
	SharePct       float64  `json:"share_pct"`
	SuccessRatePct float64  `json:"success_rate_pct"`
	AvgTTFTMS      *float64 `json:"avg_ttft_ms"`
	AvgStreamTPS   *float64 `json:"avg_stream_tps"`
}

type WrappedGatewayShield struct {
	DistinctProviders   int      `json:"distinct_providers"`
	DistinctCredentials int      `json:"distinct_credentials"`
	DistinctAPIKeys     int      `json:"distinct_api_keys"`
	SuccessRatePct      float64  `json:"success_rate_pct"`
	AvgTTFTMS           *float64 `json:"avg_ttft_ms"`
	AvgStreamTPS        *float64 `json:"avg_stream_tps"`
}

type WrappedSummaryResponse struct {
	Snapshot           WrappedSnapshotMeta      `json:"snapshot"`
	Coverage           WrappedSummaryCoverage   `json:"coverage"`
	PricingTruth       WrappedPricingTruth      `json:"pricing_truth"`
	Totals             WrappedTotals            `json:"totals"`
	HourlyActivity     [][]int64                `json:"hourly_activity"`
	DailySeries        []WrappedDailyPoint      `json:"daily_series"`
	HourlyDistribution [24]int64                `json:"hourly_distribution"`
	HourlyTokens       [24]int64                `json:"hourly_tokens"`
	Months             []WrappedMonthSummary    `json:"months"`
	Models             []WrappedModelSummary    `json:"models"`
	Reigns             []WrappedModelReign      `json:"reigns"`
	Providers          []WrappedProviderSummary `json:"providers"`
	GatewayShield      WrappedGatewayShield     `json:"gateway_shield"`
	AvailableYears     []int                    `json:"available_years"`
}

type WrappedHighlightsCoverage struct {
	Mode                   string                           `json:"mode"`
	FactRequests           *int64                           `json:"fact_requests"`
	RetainedRequests       int64                            `json:"retained_requests"`
	RetentionStartMS       *int64                           `json:"retention_start_ms"`
	IsTruncatedByRetention bool                             `json:"is_truncated_by_retention"`
	TruncatedByWorkLimit   bool                             `json:"truncated_by_work_limit"`
	Incomplete             bool                             `json:"incomplete"`
	IncompleteDays         []AnalyticsCoverageIncompleteDay `json:"incomplete_days,omitempty"`
	Limitations            []string                         `json:"limitations,omitempty"`
}

type WrappedConcurrencyHighlight struct {
	Peak            int    `json:"peak"`
	PeakAtMS        int64  `json:"peak_at_ms"`
	Basis           string `json:"basis"`
	SampledRequests int64  `json:"sampled_requests"`
}

type WrappedLongestRequestHighlight struct {
	LatencyMS       int64  `json:"latency_ms"`
	TTFTMS          int64  `json:"ttft_ms"`
	Model           string `json:"model"`
	OutputTokens    int64  `json:"output_tokens"`
	ReasoningTokens int64  `json:"reasoning_tokens"`
	AtMS            int64  `json:"at_ms"`
}

type WrappedMomentHighlight struct {
	AtMS         int64  `json:"at_ms"`
	Model        string `json:"model"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
}

type WrappedEffortHighlight struct {
	ObservedRequests       int64   `json:"observed_requests"`
	TotalSuccessRequests   int64   `json:"total_success_requests"`
	TopEffortRequests      int64   `json:"top_effort_requests"`
	TopEffortSharePct      float64 `json:"top_effort_share_pct"`
	TopEffortTokens        int64   `json:"top_effort_tokens"`
	TopEffortTokenSharePct float64 `json:"top_effort_token_share_pct"`
}

type WrappedSubstitutionPair struct {
	RequestedModel string `json:"requested_model"`
	ActualModel    string `json:"actual_model"`
	Calls          int64  `json:"calls"`
}

type WrappedSubstitutionHighlight struct {
	TotalSubstitutedCalls int64                     `json:"total_substituted_calls"`
	TopPairs              []WrappedSubstitutionPair `json:"top_pairs"`
}

type WrappedBurstTraceItem struct {
	OffsetMS        int64  `json:"offset_ms"`
	DurationMS      int64  `json:"duration_ms"`
	TTFTMS          int64  `json:"ttft_ms"`
	Model           string `json:"model"`
	OutputTokens    int64  `json:"output_tokens"`
	Failed          bool   `json:"failed"`
	ContinuesBefore bool   `json:"continues_before,omitempty"`
	ContinuesAfter  bool   `json:"continues_after,omitempty"`
	ActiveAtPeak    bool   `json:"active_at_peak,omitempty"`
}

type WrappedPeakMinuteBurst struct {
	WindowStartMS          int64                   `json:"window_start_ms"`
	WindowEndMS            int64                   `json:"window_end_ms"`
	PeakAtMS               int64                   `json:"peak_at_ms"`
	PeakCount              int                     `json:"peak_count"`
	TotalInWindow          int                     `json:"total_in_window"`
	WindowStartedCount     int                     `json:"window_started_count"`
	WindowOverlappingCount int                     `json:"window_overlapping_count"`
	Sampled                bool                    `json:"sampled,omitempty"`
	TruncatedByWorkLimit   bool                    `json:"truncated_by_work_limit,omitempty"`
	Traces                 []WrappedBurstTraceItem `json:"traces"`
}

// WrappedStoryResponse freezes summary and highlights inside one read-only
// SQLite snapshot so the interactive story, soundtrack, and exports share an
// identical data boundary.
type WrappedStoryResponse struct {
	SnapshotID    string                     `json:"snapshot_id"`
	GeneratedAtMS int64                      `json:"generated_at_ms"`
	Summary       *WrappedSummaryResponse    `json:"summary"`
	Highlights    *WrappedHighlightsResponse `json:"highlights"`
}

type WrappedPeakDayClues struct {
	Date            string   `json:"date"`
	TopClient       string   `json:"top_client,omitempty"`
	TopModels       []string `json:"top_models,omitempty"`
	PeakWindowStart int      `json:"peak_window_start"`
	PeakWindowEnd   int      `json:"peak_window_end"`
	Calls           int64    `json:"calls"`
}

type WrappedHighlightsResponse struct {
	Snapshot           WrappedSnapshotMeta             `json:"snapshot"`
	Coverage           WrappedHighlightsCoverage       `json:"coverage"`
	Clients            []AnalyticsClientCategoryRow    `json:"clients"`
	Concurrency        *WrappedConcurrencyHighlight    `json:"concurrency"`
	PeakMinuteBurst    *WrappedPeakMinuteBurst         `json:"peak_minute_burst,omitempty"`
	PeakDayClues       *WrappedPeakDayClues            `json:"peak_day_clues,omitempty"`
	LongestRequest     *WrappedLongestRequestHighlight `json:"longest_request"`
	FirstRequest       *WrappedMomentHighlight         `json:"first_request,omitempty"`
	LatestNightRequest *WrappedMomentHighlight         `json:"latest_night_request,omitempty"`
	BiggestRequest     *WrappedMomentHighlight         `json:"biggest_request,omitempty"`
	Effort             *WrappedEffortHighlight         `json:"effort"`
	Substitutions      WrappedSubstitutionHighlight    `json:"substitutions"`
}

type resolvedWrappedWindow struct {
	mode          string
	year          int
	fromMS        int64
	toMS          int64
	fromDate      string
	toDate        string
	windowDays    int
	isPartialYear bool
	tzName        string
	loc           *time.Location
	subhourOffset bool
	scopeKind     string
	apiKeyHash    string
	scopeLabel    string
}

func (s *Service) resolveWrappedWindow(ctx context.Context, req WrappedRequest, now time.Time) (resolvedWrappedWindow, error) {
	tzName, loc := resolveCubeLocation(req.Timezone)
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if req.FromMS != 0 || req.ToMS != 0 {
			mode = WrappedModeCustom
		} else {
			mode = WrappedModeCalendarYear
		}
	}

	nowInLoc := now.In(loc)
	var fromMS, toMS int64
	var year int
	var isPartialYear bool

	switch mode {
	case WrappedModeCalendarYear:
		year = req.Year
		if year == 0 {
			year = nowInLoc.Year()
		}
		if year < 2000 || year > 2100 {
			return resolvedWrappedWindow{}, errors.New("year must be between 2000 and 2100")
		}
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
		end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)
		fromMS = start.UnixMilli()
		toMS = end.UnixMilli()
		if nowInLoc.Before(end) && !nowInLoc.Before(start) {
			// Cap active current year to the end of today (local) so window_days reflects elapsed year.
			nextLocalDay := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day()+1, 0, 0, 0, 0, loc)
			if nextLocalDay.Before(end) {
				toMS = nextLocalDay.UnixMilli()
				isPartialYear = true
			}
		} else if nowInLoc.Before(start) {
			isPartialYear = true
		}
	case WrappedModeTrailing365D:
		end := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day()+1, 0, 0, 0, 0, loc)
		start := end.AddDate(0, 0, -365)
		fromMS = start.UnixMilli()
		toMS = end.UnixMilli()
		year = nowInLoc.Year()
	case WrappedModeCustom:
		if req.FromMS <= 0 || req.ToMS <= 0 || req.FromMS >= req.ToMS {
			return resolvedWrappedWindow{}, errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
		}
		if req.ToMS-req.FromMS > maxWrappedSpanMS {
			return resolvedWrappedWindow{}, errors.New("time range must not exceed 366 days")
		}
		fromMS = req.FromMS
		toMS = req.ToMS
		year = time.UnixMilli(fromMS).In(loc).Year()
		startLocal := time.UnixMilli(fromMS).In(loc)
		endLocal := time.UnixMilli(toMS).In(loc)
		if startLocal.Month() != time.January || startLocal.Day() != 1 || endLocal.Sub(startLocal) < 364*24*time.Hour {
			isPartialYear = true
		}
	default:
		return resolvedWrappedWindow{}, errors.New("mode must be calendar_year, trailing_365d, or custom")
	}

	scopeKind := strings.ToLower(strings.TrimSpace(req.Scope.Kind))
	apiKeyHash := strings.ToLower(strings.TrimSpace(req.Scope.APIKeyHash))
	if len(apiKeyHash) > 256 {
		return resolvedWrappedWindow{}, errors.New("scope.api_key_hash exceeds maximum length")
	}
	if scopeKind == "" {
		if apiKeyHash != "" {
			scopeKind = WrappedScopeAPIKey
		} else {
			scopeKind = WrappedScopeInstance
		}
	}
	scopeLabel := ""
	switch scopeKind {
	case WrappedScopeInstance:
		apiKeyHash = ""
		scopeLabel = "instance"
	case WrappedScopeAPIKey:
		if apiKeyHash == "" {
			return resolvedWrappedWindow{}, errors.New("scope.api_key_hash is required when scope.kind is api_key")
		}
		scopeLabel = s.resolveSafeAPIKeyScopeLabel(ctx, apiKeyHash)
	default:
		return resolvedWrappedWindow{}, errors.New("scope.kind must be instance or api_key")
	}

	startLocal := time.UnixMilli(fromMS).In(loc)
	inclusiveEndLocal := time.UnixMilli(toMS - 1).In(loc)
	windowDays := localDateDiffDays(fromMS, toMS-1, loc) + 1
	if windowDays < 1 {
		windowDays = 1
	}

	return resolvedWrappedWindow{
		mode:          mode,
		year:          year,
		fromMS:        fromMS,
		toMS:          toMS,
		fromDate:      startLocal.Format("2006-01-02"),
		toDate:        inclusiveEndLocal.Format("2006-01-02"),
		windowDays:    windowDays,
		isPartialYear: isPartialYear,
		tzName:        tzName,
		loc:           loc,
		subhourOffset: locationHasSubHourOffset(loc, fromMS, toMS),
		scopeKind:     scopeKind,
		apiKeyHash:    apiKeyHash,
		scopeLabel:    scopeLabel,
	}, nil
}

func (s *Service) resolveSafeAPIKeyScopeLabel(ctx context.Context, apiKeyHash string) string {
	if s.store != nil && s.store.APIKeyAliases != nil {
		if aliases, err := s.store.APIKeyAliases.LoadAll(ctx); err == nil {
			for _, item := range aliases {
				if strings.EqualFold(strings.TrimSpace(item.APIKeyHash), apiKeyHash) {
					if alias := strings.TrimSpace(item.Alias); alias != "" {
						return alias
					}
					if masked := strings.TrimSpace(item.MaskedPreview); masked != "" {
						return masked
					}
				}
			}
		}
	}
	if len(apiKeyHash) >= 4 {
		return "key-" + apiKeyHash[len(apiKeyHash)-4:]
	}
	return "api-key"
}

// AnalyticsWrappedSummary builds the annual review summary primarily from the
// persistent hourly analytics cube (zero raw-table scan when the cube is ready).
func (s *Service) AnalyticsWrappedSummary(ctx context.Context, req WrappedRequest) (*WrappedSummaryResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, wrappedAnalyticsQueryTimeout)
	defer cancel()

	now := time.Now()
	win, err := s.resolveWrappedWindow(ctx, req, now)
	if err != nil {
		return nil, err
	}

	// Bound structure and raw scans across concurrent scope/window requests.
	release, err := s.wrappedCache.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	tx, err := s.store.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cube, err := usagecube.ReadWrappedSnapshotTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	return s.computeWrappedSummary(ctx, tx, win, now, cube)
}

func (s *Service) computeWrappedSummary(ctx context.Context, tx *sql.Tx, win resolvedWrappedWindow, now time.Time, cube usagecube.WrappedSnapshot) (*WrappedSummaryResponse, error) {

	pricingUnavailable := false
	prices, err := s.store.ModelPrices.LoadAllTx(ctx, tx)
	if err != nil {
		if errors.Is(err, store.ErrUsagePricingCoverageIncomplete) {
			pricingUnavailable = true
			prices = map[string]store.ModelPrice{}
		} else {
			return nil, err
		}
	}
	if prices == nil {
		prices = map[string]store.ModelPrice{}
	}
	priceRev := "unavailable"
	if !pricingUnavailable {
		priceRev = fingerprintModelPrices(prices)
	}

	rawCoverage, err := s.store.UsageArchives.RawCoverageBoundsTx(ctx, tx, win.fromMS, win.toMS)
	if err != nil {
		return nil, err
	}

	partialBucket := win.fromMS%cubeHourMS != 0 || win.toMS%cubeHourMS != 0
	// A healthy ready cube whose watermark trails only newly arrived live events
	// (between background CatchUp ticks) must stay on the cube + live TTL cache
	// rather than abandoning the cube for a multi-second raw fallback scan.
	cubeBuiltAndReady := cube.Ready || (cube.Usable && cube.Status == "ready" && cube.WatermarkEventID > 0)
	useCube := cube.Usable && ((cubeBuiltAndReady && !partialBucket && !win.subhourOffset) || rawCoverage.RawDeletedEventCount > 0)
	cacheKey := ""
	cacheTTL := wrappedCacheTTL
	// Key ready cube-backed summaries by durable structural state, price revision,
	// and archive coverage (omitting per-request volatile TargetEventID/UpdatedAtMS)
	// so active-year traffic benefits from bounded short-TTL caching without
	// thrashing on every incoming request, while price edits and archive deletions
	// still invalidate immediately.
	if useCube && cubeBuiltAndReady && !partialBucket {
		if win.toMS > now.UnixMilli() {
			cacheTTL = wrappedCacheLiveTTL
		}
		cacheKey = fmt.Sprintf("summary|%s|%s|%d|%t|%d|%d|%s|%s|%s|%q|%#v|%s",
			cube.StructureRevision, cube.Status, cube.BaselineFloorEventID, cube.HistoricalBandingPartial,
			win.fromMS, win.toMS, win.mode, win.tzName, win.apiKeyHash, win.scopeLabel, rawCoverage, priceRev)
	}
	value, err := s.wrappedCache.DoWithTTL(ctx, cacheKey, cacheTTL, func(ctx context.Context) (any, error) {
		firstStoredMS, err := wrappedFirstStoredTx(ctx, tx, win.apiKeyHash, cube)
		if err != nil {
			return nil, err
		}
		return s.assembleWrappedWindowTx(ctx, tx, win, now, cube, useCube, rawCoverage, firstStoredMS, prices, pricingUnavailable, priceRev)
	})
	if err != nil {
		return nil, err
	}
	return value.(*WrappedSummaryResponse), nil
}

func wrappedFirstStoredTx(ctx context.Context, tx *sql.Tx, apiKeyHash string, cube usagecube.WrappedSnapshot) (*int64, error) {
	var rawMin, cubeMin sql.NullInt64
	rawQuery := `select min(timestamp_ms) from usage_events`
	cubeQuery := `select min(bucket_ms) from ` + usagecube.TableName + ` where structure_revision = ?`
	var rawArgs []any
	cubeArgs := []any{cube.StructureRevision}
	if apiKeyHash != "" {
		rawQuery += ` where api_key_hash = ?`
		cubeQuery += ` and api_key_hash = ?`
		rawArgs = append(rawArgs, apiKeyHash)
		cubeArgs = append(cubeArgs, apiKeyHash)
	}
	if err := tx.QueryRowContext(ctx, rawQuery, rawArgs...).Scan(&rawMin); err != nil {
		return nil, err
	}
	if cube.Usable {
		if apiKeyHash == "" {
			cubeMin = cube.MinBucketMS
		} else if err := tx.QueryRowContext(ctx, cubeQuery, cubeArgs...).Scan(&cubeMin); err != nil {
			return nil, err
		}
	}
	if cubeMin.Valid && (!rawMin.Valid || cubeMin.Int64 < rawMin.Int64) {
		return &cubeMin.Int64, nil
	}
	if rawMin.Valid {
		return &rawMin.Int64, nil
	}
	return nil, nil
}

func (s *Service) assembleWrappedWindowTx(ctx context.Context, tx *sql.Tx, win resolvedWrappedWindow, now time.Time,
	cube usagecube.WrappedSnapshot, useCube bool, rawCoverage store.UsageArchiveRawCoverage, firstStoredMS *int64,
	prices map[string]store.ModelPrice, pricingUnavailable bool, priceRev string,
) (*WrappedSummaryResponse, error) {
	source := cubeSourceRaw
	var sourceRows []usagecube.Row
	var distinctCounts usagecube.WrappedDistinctCounts
	var historicalBandingPartial bool
	limitations := make([]string, 0, 4)

	rawRanges := []usagecube.WrappedTimeRange{{FromMS: win.fromMS, ToMS: win.toMS}}
	if useCube {
		source = cubeSourceCube
		rawRanges = nil
		partialEdgeUnavailable := false
		addEdge := func(from, to int64) error {
			if from >= to {
				return nil
			}
			deleted, err := s.store.UsageArchives.HasDeletedRawTx(ctx, tx, from, to)
			if err != nil {
				return err
			}
			if deleted {
				partialEdgeUnavailable = true
			} else {
				rawRanges = append(rawRanges, usagecube.WrappedTimeRange{FromMS: from, ToMS: to})
			}
			return nil
		}
		leftEnd := min(ceilCubeHourMS(win.fromMS), win.toMS)
		if err := addEdge(win.fromMS, leftEnd); err != nil {
			return nil, err
		}
		if err := addEdge(max(leftEnd, floorCubeHourMS(win.toMS)), win.toMS); err != nil {
			return nil, err
		}
		if partialEdgeUnavailable {
			limitations = append(limitations, "partial_hour_history_unavailable")
		}
		res, err := s.store.UsageCube.QueryWrappedHourlyTx(ctx, tx, usagecube.WrappedFilter{
			FromMS: win.fromMS, ToMS: win.toMS, APIKeyHash: win.apiKeyHash, RawEdges: rawRanges,
		}, cube)
		if err != nil {
			return nil, err
		}
		sourceRows, distinctCounts = res.Rows, res.Distinct
		historicalBandingPartial = cube.HistoricalBandingPartial
		if !cube.Ready {
			limitations = append(limitations, "cube_catching_up")
		}
	} else {
		if !cube.Ready {
			limitations = append(limitations, "cube_catching_up_raw_fallback")
		}
		if rawCoverage.RawDeletedEventCount > 0 {
			limitations = append(limitations, "raw_events_pruned_by_retention")
		}
	}

	for _, rawRange := range rawRanges {
		rawFilter := store.AnalyticsFilter{FromMS: rawRange.FromMS, ToMS: rawRange.ToMS,
			IncludeFailed: true, AggregateRowLimit: wrappedRawFallbackRowLimit + 1}
		if win.apiKeyHash != "" {
			rawFilter.APIKeyHashes = []string{win.apiKeyHash}
		}
		bucketMS := cubeHourMS
		if win.subhourOffset {
			bucketMS = cubeQuarterHourMS
		}
		rawRows, err := usageeventrepo.QueryCubeRowsWithBucketTx(ctx, tx, rawFilter, bucketMS)
		if err != nil {
			return nil, err
		}
		if len(rawRows) > wrappedRawFallbackRowLimit {
			return nil, ErrAnalyticsQueryLimitExceeded
		}
		for _, row := range rawRows {
			row.BucketMS = max(row.BucketMS, rawRange.FromMS)
			sourceRows = append(sourceRows, usagecube.Row(row))
		}
	}
	if !useCube {
		// The raw-only window has no collapsed dimensions.
		provSet := make(map[string]struct{})
		credSet := make(map[string]struct{})
		keySet := make(map[string]struct{})
		for _, r := range sourceRows {
			if p := strings.ToLower(strings.TrimSpace(r.Provider)); p != "" {
				provSet[p] = struct{}{}
			}
			if c := strings.TrimSpace(r.AuthFileSnapshot); c != "" {
				credSet[c] = struct{}{}
			}
			if k := strings.TrimSpace(r.APIKeyHash); k != "" {
				keySet[k] = struct{}{}
			}
		}
		distinctCounts = usagecube.WrappedDistinctCounts{
			Providers:   len(provSet),
			Credentials: len(credSet),
			APIKeys:     len(keySet),
		}
	}

	win.subhourOffset = win.subhourOffset && useCube
	if win.subhourOffset {
		limitations = append(limitations, "subhour_timezone_hourly_bucket_offset")
	}
	if cube.PreCubeDeletedHistory {
		limitations = append(limitations, "pre_cube_deleted_history")
	}
	if historicalBandingPartial {
		limitations = append(limitations, "historical_banding_partial")
	}
	if rawCoverage.Incomplete {
		limitations = append(limitations, "coverage_incomplete_days")
	}

	isPartialYear := win.isPartialYear
	if firstStoredMS != nil && *firstStoredMS > win.fromMS+24*cubeHourMS {
		isPartialYear = true
	}

	if win.apiKeyHash != "" {
		rawCoverage.RawDeletedEventCount = 0 // The archive ledger is not keyed by API key.
	}
	resp := assembleWrappedSummary(
		win,
		now,
		source,
		sourceRows,
		cube.Coverage,
		distinctCounts,
		rawCoverage,
		firstStoredMS,
		isPartialYear,
		prices,
		pricingUnavailable,
		priceRev,
		historicalBandingPartial,
		limitations,
	)
	return resp, nil
}

type wrappedModelAcc struct {
	name              string
	tokens            int64
	calls             int64
	costUSD           float64
	pricedCalls       int64
	unpricedCalls     int64
	firstDayIdx       int
	lastDayIdx        int
	longContextTokens int64
}

type wrappedMonthAcc struct {
	month         string
	tokens        int64
	calls         int64
	costUSD       float64
	pricedCalls   int64
	unpricedCalls int64
}

type wrappedProviderAcc struct {
	name            string
	tokens          int64
	calls           int64
	failedCalls     int64
	ttftSumMS       int64
	ttftSamples     int64
	streamOutTokens int64
	streamDecodeMS  int64
}

type wrappedDayHourModelKey struct {
	dayIdx int
	hour   int
	model  string
}

type wrappedDayHourModelVal struct {
	tokens int64
	calls  int64
}

func assembleWrappedSummary(
	win resolvedWrappedWindow,
	now time.Time,
	source string,
	rows []usagecube.Row,
	cubeCov usagecube.Coverage,
	distinct usagecube.WrappedDistinctCounts,
	rawCov store.UsageArchiveRawCoverage,
	firstStoredMS *int64,
	isPartialYear bool,
	prices map[string]store.ModelPrice,
	pricingUnavailable bool,
	priceRev string,
	historicalBandingPartial bool,
	limitations []string,
) *WrappedSummaryResponse {
	modelMap := make(map[string]*wrappedModelAcc)
	monthMap := make(map[string]*wrappedMonthAcc)
	providerMap := make(map[string]*wrappedProviderAcc)
	hourModelMap := make(map[wrappedDayHourModelKey]*wrappedDayHourModelVal)

	dayTokens := make([]int64, win.windowDays)
	dayCalls := make([]int64, win.windowDays)
	dayModelTokens := make([]map[string]int64, win.windowDays)

	var (
		totalRequests       int64
		failedRequests      int64
		pricedRequests      int64
		totalTokens         int64
		uncachedInputTokens int64
		cacheReadTokens     int64
		cacheCreationTokens int64
		regularOutputTokens int64
		reasoningTokens     int64
		longInputTokens     int64
		totalInputTokens    int64
		totalCostUSD          float64
		totalCacheNetSaving   float64
		hasPricedCost         bool
		hasCacheSaving        bool
		cacheSavingIncomplete bool
		partialCardMatched    bool
		latencySumMS        int64
		latencySamples      int64
		ttftSumMS           int64
		ttftSamples         int64
		streamOutTokens     int64
		streamDecodeMS      int64
		hourlyCalls         [24]int64
		hourlyTokens        [24]int64
		nightCalls          int64
		weekendCalls        int64
	)

	startDate := time.UnixMilli(win.fromMS).In(win.loc)
	dayDate := func(dayIdx int) string {
		return time.Date(startDate.Year(), startDate.Month(), startDate.Day()+dayIdx, 0, 0, 0, 0, win.loc).Format("2006-01-02")
	}

	for _, row := range rows {
		if row.Calls <= 0 && row.TotalTokens <= 0 {
			continue
		}
		if row.BucketMS < floorCubeHourMS(win.fromMS) || row.BucketMS >= win.toMS {
			continue
		}
		localTime := time.UnixMilli(row.BucketMS).In(win.loc)
		dayIdx := localDateDiffDays(win.fromMS, row.BucketMS, win.loc)
		if dayIdx < 0 || dayIdx >= win.windowDays {
			continue
		}
		hour := localTime.Hour()
		monthKey := localTime.Format("2006-01")

		modelName := strings.TrimSpace(row.AnalyticsModel)
		if modelName == "" {
			modelName = strings.TrimSpace(row.BillingModel)
		}
		if modelName == "" {
			modelName = "unknown"
		}

		providerName := strings.ToLower(strings.TrimSpace(row.Provider))
		if providerName == "" {
			providerName = "unknown"
		}

		var costUSD float64
		var cacheSavingUSD float64
		matched := false
		if !pricingUnavailable {
			tokens := pricing.ModelTokens{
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
			}
			candidates := []string{row.BillingModel, row.AnalyticsModel}
			evalCost, complete, status := pricing.EvaluateCostSummaryForModelCandidatesWithServiceTier(candidates, row.ServiceTier, tokens, prices)
			if complete {
				matched = true
				costUSD = evalCost
				if s, okSave := pricing.CacheNetSavingForModelCandidatesWithServiceTierMatched(candidates, row.ServiceTier, tokens, prices); okSave {
					cacheSavingUSD = s
					hasCacheSaving = true
				} else if tokens.CachedTokens > 0 || tokens.CacheReadTokens > 0 || tokens.CacheCreationTokens > 0 {
					cacheSavingIncomplete = true
				}
			} else if status == pricing.CostStatusPartial {
				partialCardMatched = true
			}
		}

		regOut := cubeRegularOutputTokens(row.BillingModel, row.AnalyticsModel, row.Provider, row.OutputTokens, row.ReasoningTokens)
		cacheRead := row.NormalizedCacheReadTokens
		if cacheRead == 0 && (row.CacheReadTokens > 0 || row.CachedTokens > 0) {
			cacheRead = row.CacheReadTokens + row.CachedTokens
		}
		cacheCreation := row.NormalizedCacheCreationTokens
		if cacheCreation == 0 && row.CacheCreationTokens > 0 {
			cacheCreation = row.CacheCreationTokens
		}
		uncachedIn := row.NormalizedUncachedInputTokens
		normTotalIn := row.NormalizedTotalInputTokens
		if normTotalIn == 0 {
			normTotalIn = row.InputTokens
		}
		if uncachedIn == 0 && normTotalIn > 0 {
			uncachedIn = max(normTotalIn-cacheRead-cacheCreation, 0)
		}

		totalRequests += row.Calls
		if row.Failed {
			failedRequests += row.Calls
		}
		if matched {
			pricedRequests += row.Calls
			totalCostUSD += costUSD
			totalCacheNetSaving += cacheSavingUSD
			hasPricedCost = true
		}

		totalTokens += row.TotalTokens
		uncachedInputTokens += uncachedIn
		cacheReadTokens += cacheRead
		cacheCreationTokens += cacheCreation
		regularOutputTokens += regOut
		reasoningTokens += row.ReasoningTokens
		longInputTokens += row.LongInputTokens
		totalInputTokens += normTotalIn

		latencySumMS += row.LatencySumMS
		latencySamples += row.LatencySamples
		ttftSumMS += row.TTFTSumMS
		ttftSamples += row.TTFTSamples
		streamOutTokens += row.StreamOutputTokens + row.StreamReasoningTokens
		streamDecodeMS += row.StreamDecodeMSSum

		hourlyCalls[hour] += row.Calls
		hourlyTokens[hour] += row.TotalTokens
		if hour < 6 {
			nightCalls += row.Calls
		}
		if wd := localTime.Weekday(); wd == time.Saturday || wd == time.Sunday {
			weekendCalls += row.Calls
		}

		dayTokens[dayIdx] += row.TotalTokens
		dayCalls[dayIdx] += row.Calls
		if dayModelTokens[dayIdx] == nil {
			dayModelTokens[dayIdx] = make(map[string]int64, 4)
		}
		dayModelTokens[dayIdx][modelName] += row.TotalTokens

		hmKey := wrappedDayHourModelKey{dayIdx: dayIdx, hour: hour, model: modelName}
		hmVal := hourModelMap[hmKey]
		if hmVal == nil {
			hmVal = &wrappedDayHourModelVal{}
			hourModelMap[hmKey] = hmVal
		}
		hmVal.tokens += row.TotalTokens
		hmVal.calls += row.Calls

		mAcc := modelMap[modelName]
		if mAcc == nil {
			mAcc = &wrappedModelAcc{name: modelName, firstDayIdx: dayIdx, lastDayIdx: dayIdx}
			modelMap[modelName] = mAcc
		}
		mAcc.tokens += row.TotalTokens
		mAcc.calls += row.Calls
		mAcc.longContextTokens += row.LongInputTokens
		if dayIdx < mAcc.firstDayIdx {
			mAcc.firstDayIdx = dayIdx
		}
		if dayIdx > mAcc.lastDayIdx {
			mAcc.lastDayIdx = dayIdx
		}
		if matched {
			mAcc.costUSD += costUSD
			mAcc.pricedCalls += row.Calls
		} else {
			mAcc.unpricedCalls += row.Calls
		}

		moAcc := monthMap[monthKey]
		if moAcc == nil {
			moAcc = &wrappedMonthAcc{month: monthKey}
			monthMap[monthKey] = moAcc
		}
		moAcc.tokens += row.TotalTokens
		moAcc.calls += row.Calls
		if matched {
			moAcc.costUSD += costUSD
			moAcc.pricedCalls += row.Calls
		} else {
			moAcc.unpricedCalls += row.Calls
		}

		pAcc := providerMap[providerName]
		if pAcc == nil {
			pAcc = &wrappedProviderAcc{name: providerName}
			providerMap[providerName] = pAcc
		}
		pAcc.tokens += row.TotalTokens
		pAcc.calls += row.Calls
		if row.Failed {
			pAcc.failedCalls += row.Calls
		}
		pAcc.ttftSumMS += row.TTFTSumMS
		pAcc.ttftSamples += row.TTFTSamples
		pAcc.streamOutTokens += row.StreamOutputTokens + row.StreamReasoningTokens
		pAcc.streamDecodeMS += row.StreamDecodeMSSum
	}

	// Sort models descending by tokens, then calls, then name.
	modelList := make([]*wrappedModelAcc, 0, len(modelMap))
	for _, item := range modelMap {
		modelList = append(modelList, item)
	}
	sort.Slice(modelList, func(i, j int) bool {
		if modelList[i].tokens != modelList[j].tokens {
			return modelList[i].tokens > modelList[j].tokens
		}
		if modelList[i].calls != modelList[j].calls {
			return modelList[i].calls > modelList[j].calls
		}
		return modelList[i].name < modelList[j].name
	})

	modelIndex := make(map[string]int, len(modelList))
	models := make([]WrappedModelSummary, 0, len(modelList))
	for idx, item := range modelList {
		modelIndex[item.name] = idx
		var estCost *float64
		if !pricingUnavailable && item.pricedCalls > 0 {
			v := roundUSD(item.costUSD)
			estCost = &v
		}
		models = append(models, WrappedModelSummary{
			Name:              item.name,
			Tokens:            item.tokens,
			Calls:             item.calls,
			SharePct:          pctRatio(item.tokens, totalTokens),
			EstimatedCostUSD:  estCost,
			UnpricedRequests:  item.unpricedCalls,
			FirstDay:          dayDate(item.firstDayIdx),
			LastDay:           dayDate(item.lastDayIdx),
			LongContextTokens: item.longContextTokens,
		})
	}

	// Compact hourly activity tuples: [day_idx, hour, model_idx, tokens, calls].
	hourlyKeys := make([]wrappedDayHourModelKey, 0, len(hourModelMap))
	for k := range hourModelMap {
		hourlyKeys = append(hourlyKeys, k)
	}
	sort.Slice(hourlyKeys, func(i, j int) bool {
		if hourlyKeys[i].dayIdx != hourlyKeys[j].dayIdx {
			return hourlyKeys[i].dayIdx < hourlyKeys[j].dayIdx
		}
		if hourlyKeys[i].hour != hourlyKeys[j].hour {
			return hourlyKeys[i].hour < hourlyKeys[j].hour
		}
		return modelIndex[hourlyKeys[i].model] < modelIndex[hourlyKeys[j].model]
	})
	hourlyActivity := make([][]int64, 0, len(hourlyKeys))
	for _, k := range hourlyKeys {
		v := hourModelMap[k]
		if v.tokens <= 0 && v.calls <= 0 {
			continue
		}
		hourlyActivity = append(hourlyActivity, []int64{
			int64(k.dayIdx),
			int64(k.hour),
			int64(modelIndex[k.model]),
			v.tokens,
			v.calls,
		})
	}

	// Daily series, streaks, peak day, active span.
	dailySeries := make([]WrappedDailyPoint, 0, win.windowDays)
	activeDays := 0
	firstActiveDay := -1
	lastActiveDay := -1
	curStreak := 0
	curStreakStart := 0
	longestStreak := 0
	longestStreakStart := 0
	longestStreakEnd := 0
	peakDayIdx := -1
	var peakDayTokens int64

	for d := range win.windowDays {
		if dayCalls[d] > 0 || dayTokens[d] > 0 {
			activeDays++
			if firstActiveDay == -1 {
				firstActiveDay = d
			}
			lastActiveDay = d
			if curStreak == 0 {
				curStreakStart = d
			}
			curStreak++
			if curStreak > longestStreak {
				longestStreak = curStreak
				longestStreakStart = curStreakStart
				longestStreakEnd = d
			}
			if dayTokens[d] > peakDayTokens || (peakDayIdx == -1 && dayCalls[d] > 0) {
				peakDayTokens = dayTokens[d]
				peakDayIdx = d
			}
		} else {
			curStreak = 0
		}

		domIdx := -1
		var domTok int64 = -1
		var byModel [7]int64
		for mName, tok := range dayModelTokens[d] {
			idx := modelIndex[mName]
			if tok > domTok || (tok == domTok && (domIdx == -1 || idx < domIdx)) {
				domTok = tok
				domIdx = idx
			}
			slot := idx
			if slot < 0 || slot >= 6 {
				slot = 6
			}
			byModel[slot] += tok
		}
		if dayCalls[d] > 0 || dayTokens[d] > 0 {
			dailySeries = append(dailySeries, WrappedDailyPoint{
				DayIdx:           d,
				Date:             dayDate(d),
				Tokens:           dayTokens[d],
				Calls:            dayCalls[d],
				DominantModelIdx: domIdx,
				ByModel:          byModel,
			})
		}
	}

	activeSpanDays := 0
	if firstActiveDay >= 0 && lastActiveDay >= firstActiveDay {
		activeSpanDays = lastActiveDay - firstActiveDay + 1
	}

	peakHour := 0
	for h := 1; h < 24; h++ {
		if hourlyCalls[h] > hourlyCalls[peakHour] {
			peakHour = h
		}
	}

	// Smoothed model reigns across active window.
	reigns := computeWrappedModelReigns(dayModelTokens, modelList, modelIndex, firstActiveDay, lastActiveDay, dayDate)

	// Monthly summaries sorted chronologically.
	months := make([]WrappedMonthSummary, 0, len(monthMap))
	for _, mo := range monthMap {
		var estCost *float64
		if !pricingUnavailable && mo.pricedCalls > 0 {
			v := roundUSD(mo.costUSD)
			estCost = &v
		}
		months = append(months, WrappedMonthSummary{
			Month:            mo.month,
			Tokens:           mo.tokens,
			Calls:            mo.calls,
			EstimatedCostUSD: estCost,
			UnpricedRequests: mo.unpricedCalls,
		})
	}
	sort.Slice(months, func(i, j int) bool { return months[i].Month < months[j].Month })

	// Providers sorted descending by tokens.
	providers := make([]WrappedProviderSummary, 0, len(providerMap))
	for _, p := range providerMap {
		var avgTTFT *float64
		if p.ttftSamples > 0 {
			v := round1(float64(p.ttftSumMS) / float64(p.ttftSamples))
			avgTTFT = &v
		}
		var avgTPS *float64
		if p.streamDecodeMS > 0 && p.streamOutTokens > 0 {
			v := round1(float64(p.streamOutTokens) / (float64(p.streamDecodeMS) / 1000.0))
			avgTPS = &v
		}
		providers = append(providers, WrappedProviderSummary{
			Name:           p.name,
			Tokens:         p.tokens,
			Calls:          p.calls,
			SharePct:       pctRatio(p.tokens, totalTokens),
			SuccessRatePct: pctRatio(max(p.calls-p.failedCalls, 0), p.calls),
			AvgTTFTMS:      avgTTFT,
			AvgStreamTPS:   avgTPS,
		})
	}
	sort.Slice(providers, func(i, j int) bool {
		if providers[i].Tokens != providers[j].Tokens {
			return providers[i].Tokens > providers[j].Tokens
		}
		return providers[i].Name < providers[j].Name
	})

	pricingInfo := buildCubePricingInfo(totalRequests, pricedRequests, historicalBandingPartial, pricingUnavailable, partialCardMatched)
	var estCostPtr *float64
	var estCacheSavingPtr *float64
	if !pricingInfo.PricingUnavailable && hasPricedCost {
		c := roundUSD(totalCostUSD)
		estCostPtr = &c
		if hasCacheSaving && !cacheSavingIncomplete {
			s := roundUSD(totalCacheNetSaving)
			estCacheSavingPtr = &s
		}
	}

	var avgLatencyPtr, avgTTFTPtr, avgTPSPtr *float64
	if latencySamples > 0 {
		v := round1(float64(latencySumMS) / float64(latencySamples))
		avgLatencyPtr = &v
	}
	if ttftSamples > 0 {
		v := round1(float64(ttftSumMS) / float64(ttftSamples))
		avgTTFTPtr = &v
	}
	if streamDecodeMS > 0 && streamOutTokens > 0 {
		v := round1(float64(streamOutTokens) / (float64(streamDecodeMS) / 1000.0))
		avgTPSPtr = &v
	}

	successRequests := max(totalRequests-failedRequests, 0)
	successRatePct := pctRatio(successRequests, totalRequests)

	var cacheHitRatio float64
	if totalInputTokens > 0 {
		cacheHitRatio = math.Min(1.0, float64(cacheReadTokens)/float64(totalInputTokens))
	}
	var longContextRatio float64
	if totalInputTokens > 0 {
		longContextRatio = math.Min(1.0, float64(longInputTokens)/float64(totalInputTokens))
	}

	longestFrom, longestTo := "", ""
	if longestStreak > 0 {
		longestFrom = dayDate(longestStreakStart)
		longestTo = dayDate(longestStreakEnd)
	}
	peakDayDate := ""
	if peakDayIdx >= 0 {
		peakDayDate = dayDate(peakDayIdx)
	}

	// Available calendar years derived from earliest stored data up to current year.
	currentYear := now.In(win.loc).Year()
	startYear := currentYear
	if firstStoredMS != nil && *firstStoredMS > 0 {
		y := time.UnixMilli(*firstStoredMS).In(win.loc).Year()
		if y >= 2020 && y <= currentYear {
			startYear = y
		}
	}
	availableYears := make([]int, 0, currentYear-startYear+1)
	for y := currentYear; y >= startYear; y-- {
		availableYears = append(availableYears, y)
	}

	cov := WrappedSummaryCoverage{
		Source:                   source,
		CubeReady:                cubeCov.Ready,
		PreCubeDeletedHistory:    cubeCov.PreCubeDeletedHistory,
		HistoricalBandingPartial: historicalBandingPartial,
		RawDeletedEventCount:     rawCov.RawDeletedEventCount,
		Incomplete:               rawCov.Incomplete,
		FirstStoredMS:            firstStoredMS,
		IsPartialYear:            isPartialYear,
		WindowDays:               win.windowDays,
		ActiveSpanDays:           activeSpanDays,
		Limitations:              limitations,
	}
	if len(rawCov.IncompleteDays) > 0 {
		cov.IncompleteDays = incompleteDayViews(rawCov.IncompleteDays)
	}

	return &WrappedSummaryResponse{
		Snapshot: WrappedSnapshotMeta{
			GeneratedAtMS:               now.UnixMilli(),
			CubeWatermarkEventID:        cubeCov.WatermarkEventID,
			CubeStructureRevision:       cubeCov.StructureRevision,
			PricingRevision:             priceRev,
			Mode:                        win.mode,
			Year:                        win.year,
			FromMS:                      win.fromMS,
			ToMS:                        win.toMS,
			FromDate:                    win.fromDate,
			ToDate:                      win.toDate,
			Timezone:                    win.tzName,
			TimezoneSubhourApproximated: win.subhourOffset,
			ScopeKind:                   win.scopeKind,
			ScopeLabel:                  win.scopeLabel,
		},
		Coverage: cov,
		PricingTruth: WrappedPricingTruth{
			Basis:                    "public_list_estimate",
			PricingUnavailable:       pricingInfo.PricingUnavailable,
			PricedRequests:           pricingInfo.PricedRequests,
			TotalRequests:            pricingInfo.TotalRequests,
			PricedRatio:              pricingInfo.PricedRatio,
			UnpricedRequests:         max(pricingInfo.TotalRequests-pricingInfo.PricedRequests, 0),
			HistoricalBandingPartial: pricingInfo.HistoricalBandingPartial,
			DegradedReason:           pricingInfo.DegradedReason,
		},
		Totals: WrappedTotals{
			Requests:                   totalRequests,
			SuccessRequests:            successRequests,
			FailedRequests:             failedRequests,
			SuccessRatePct:             successRatePct,
			TotalTokens:                totalTokens,
			UncachedInputTokens:        uncachedInputTokens,
			CacheReadTokens:            cacheReadTokens,
			CacheCreationTokens:        cacheCreationTokens,
			RegularOutputTokens:        regularOutputTokens,
			ReasoningTokens:            reasoningTokens,
			LongContextInputTokens:     longInputTokens,
			LongContextRatio:           longContextRatio,
			ActiveDays:                 activeDays,
			LongestStreakDays:          longestStreak,
			LongestStreakFrom:          longestFrom,
			LongestStreakTo:            longestTo,
			PeakDayDate:                peakDayDate,
			PeakDayTokens:              peakDayTokens,
			PeakHour:                   peakHour,
			NightSharePct:              pctRatio(nightCalls, totalRequests),
			WeekendSharePct:            pctRatio(weekendCalls, totalRequests),
			EstimatedCostUSD:           estCostPtr,
			EstimatedCacheNetSavingUSD: estCacheSavingPtr,
			CacheHitRatio:              cacheHitRatio,
			AvgLatencyMS:               avgLatencyPtr,
			AvgTTFTMS:                  avgTTFTPtr,
			AvgStreamTPS:               avgTPSPtr,
		},
		HourlyActivity:     hourlyActivity,
		DailySeries:        dailySeries,
		HourlyDistribution: hourlyCalls,
		HourlyTokens:       hourlyTokens,
		Months:             months,
		Models:             models,
		Reigns:             reigns,
		Providers:          providers,
		GatewayShield: WrappedGatewayShield{
			DistinctProviders:   distinct.Providers,
			DistinctCredentials: distinct.Credentials,
			DistinctAPIKeys:     distinct.APIKeys,
			SuccessRatePct:      successRatePct,
			AvgTTFTMS:           avgTTFTPtr,
			AvgStreamTPS:        avgTPSPtr,
		},
		AvailableYears: availableYears,
	}
}

func computeWrappedModelReigns(
	dayModelTokens []map[string]int64,
	modelList []*wrappedModelAcc,
	modelIndex map[string]int,
	firstActive int,
	lastActive int,
	dayDate func(int) string,
) []WrappedModelReign {
	if firstActive < 0 || lastActive-firstActive+1 < wrappedMinReignDays || len(modelList) == 0 {
		return []WrappedModelReign{}
	}

	n := len(dayModelTokens)
	dailyLead := make([]int, n)
	for i := range dailyLead {
		dailyLead[i] = -1
	}

	for d := firstActive; d <= lastActive; d++ {
		if len(dayModelTokens[d]) == 0 {
			continue
		}
		lo := max(firstActive, d-wrappedReignSmoothHalfWindow)
		hi := min(lastActive, d+wrappedReignSmoothHalfWindow)
		winSum := make(map[int]int64, 6)
		for k := lo; k <= hi; k++ {
			for mName, tok := range dayModelTokens[k] {
				winSum[modelIndex[mName]] += tok
			}
		}
		bestIdx := -1
		var bestTok int64
		for idx, tok := range winSum {
			if tok > bestTok || (tok == bestTok && (bestIdx == -1 || idx < bestIdx)) {
				bestTok = tok
				bestIdx = idx
			}
		}
		dailyLead[d] = bestIdx
	}

	type rawSpan struct {
		modelIdx int
		start    int
		end      int
	}
	spans := make([]rawSpan, 0, 8)
	for d := firstActive; d <= lastActive; d++ {
		m := dailyLead[d]
		if m < 0 {
			continue
		}
		if len(spans) > 0 && spans[len(spans)-1].modelIdx == m && d-spans[len(spans)-1].end <= wrappedReignSmoothHalfWindow {
			spans[len(spans)-1].end = d
		} else {
			spans = append(spans, rawSpan{modelIdx: m, start: d, end: d})
		}
	}

	// Short blips do not define eras. Merge repeated leaders across a short
	// intervening swing, but never span a long inactive interval.
	merged := make([]rawSpan, 0, len(spans))
	for _, sp := range spans {
		if sp.end-sp.start+1 < wrappedMinReignDays {
			continue
		}
		if len(merged) > 0 && merged[len(merged)-1].modelIdx == sp.modelIdx && sp.start-merged[len(merged)-1].end <= wrappedReignSmoothHalfWindow {
			merged[len(merged)-1].end = sp.end
		} else {
			merged = append(merged, sp)
		}
	}

	reigns := make([]WrappedModelReign, 0, len(merged))
	for _, sp := range merged {
		var spanTotal, modelTok int64
		for d := sp.start; d <= sp.end; d++ {
			for mName, tok := range dayModelTokens[d] {
				spanTotal += tok
				if modelIndex[mName] == sp.modelIdx {
					modelTok += tok
				}
			}
		}
		reigns = append(reigns, WrappedModelReign{
			ModelIdx:  sp.modelIdx,
			ModelName: modelList[sp.modelIdx].name,
			StartDay:  sp.start,
			EndDay:    sp.end,
			StartDate: dayDate(sp.start),
			EndDate:   dayDate(sp.end),
			SharePct:  pctRatio(modelTok, spanTotal),
		})
	}
	return reigns
}

// AnalyticsWrappedHighlights computes bounded raw-event highlights (clients,
// peak concurrency, longest single request, reasoning effort share, and model
// substitutions) inside a single read-only SQLite snapshot with explicit
// retention truncation disclosure.
func (s *Service) AnalyticsWrappedHighlights(ctx context.Context, req WrappedRequest) (*WrappedHighlightsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, wrappedAnalyticsQueryTimeout)
	defer cancel()

	now := time.Now()
	win, err := s.resolveWrappedWindow(ctx, req, now)
	if err != nil {
		return nil, err
	}

	// Raw highlights may change without inserts (retention or backfills), so
	// always read them from the current bounded snapshot.
	release, err := s.wrappedCache.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.computeWrappedHighlights(ctx, win, now)
}

// AnalyticsWrappedStory returns a frozen, single-transaction snapshot combining
// summary and raw highlights for the interactive annual story experience.
func (s *Service) AnalyticsWrappedStory(ctx context.Context, req WrappedRequest) (*WrappedStoryResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, wrappedAnalyticsQueryTimeout)
	defer cancel()

	now := time.Now()
	win, err := s.resolveWrappedWindow(ctx, req, now)
	if err != nil {
		return nil, err
	}

	release, err := s.wrappedCache.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	tx, err := s.store.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	cube, err := usagecube.ReadWrappedSnapshotTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	summary, err := s.computeWrappedSummary(ctx, tx, win, now, cube)
	if err != nil {
		return nil, err
	}
	highlights, err := s.computeWrappedHighlightsTx(ctx, tx, win, now, summary.Totals.PeakDayDate)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	snapshotID := fmt.Sprintf(
		"%d:%s:%s:%s:%d:%d",
		win.year,
		win.scopeKind,
		win.scopeLabel,
		win.tzName,
		summary.Totals.Requests,
		summary.Totals.TotalTokens,
	)
	return &WrappedStoryResponse{
		SnapshotID:    snapshotID,
		GeneratedAtMS: now.UnixMilli(),
		Summary:       summary,
		Highlights:    highlights,
	}, nil
}

func (s *Service) computeWrappedHighlights(ctx context.Context, win resolvedWrappedWindow, now time.Time) (*WrappedHighlightsResponse, error) {
	tx, err := s.store.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	resp, err := s.computeWrappedHighlightsTx(ctx, tx, win, now, "")
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return resp, nil
}

func (s *Service) computeWrappedHighlightsTx(ctx context.Context, tx *sql.Tx, win resolvedWrappedWindow, now time.Time, peakDayDate string) (*WrappedHighlightsResponse, error) {
	rawCoverage, err := s.store.UsageArchives.RawCoverageBoundsTx(ctx, tx, win.fromMS, win.toMS)
	if err != nil {
		return nil, err
	}

	// Key highlights by window, scope, peak-day clue target, and archive coverage
	// with a shorter TTL for active windows and standard TTL for closed historical
	// years. Avoids scanning the timestamp index on every cache hit and prevents
	// per-request cache busting on high-throughput live instances while still
	// invalidating immediately on retention/archive coverage changes.
	cacheTTL := wrappedCacheTTL
	if win.toMS > now.UnixMilli() {
		cacheTTL = wrappedCacheLiveTTL
	}
	cacheKey := fmt.Sprintf(
		"highlights|%d|%d|%s|%s|%s|%q|%#v",
		win.fromMS,
		win.toMS,
		win.mode,
		win.tzName,
		win.apiKeyHash,
		peakDayDate,
		rawCoverage,
	)

	cached, err := s.wrappedCache.DoWithTTL(ctx, cacheKey, cacheTTL, func(ctx context.Context) (any, error) {
		return s.assembleWrappedHighlightsTx(ctx, tx, win, now, peakDayDate, rawCoverage)
	})
	if err != nil {
		return nil, err
	}
	return cached.(*WrappedHighlightsResponse), nil
}

func (s *Service) assembleWrappedHighlightsTx(ctx context.Context, tx *sql.Tx, win resolvedWrappedWindow, now time.Time, peakDayDate string, rawCoverage store.UsageArchiveRawCoverage) (*WrappedHighlightsResponse, error) {
	isTruncated := rawCoverage.RawDeletedEventCount > 0
	bundle, err := usageeventrepo.QueryWrappedHighlightsBundleWithOptionsTx(
		ctx,
		tx,
		win.fromMS,
		win.toMS,
		win.apiKeyHash,
		win.loc,
		usageeventrepo.WrappedHighlightsScanOptions{
			MaxConcurrencySamples:      maxWrappedConcurrencySamples,
			ClientPrefixCandidateLimit: clientCategoryRawPrefixCandidates,
			PeakDayDate:                peakDayDate,
			MaxScanDuration:            wrappedHighlightsScanBudget,
		},
	)
	if err != nil {
		return nil, err
	}

	retainedRequests := bundle.RetainedRequests
	retentionStartMS := bundle.FirstRetainedMS
	var factRequests *int64
	if win.apiKeyHash == "" || !isTruncated {
		total := retainedRequests + rawCoverage.RawDeletedEventCount
		factRequests = &total
	}
	clientRows := bundle.Clients
	rawHighlights := bundle.Highlights

	var peakDayClues *WrappedPeakDayClues
	if bundle.PeakDayClues != nil {
		peakDayClues = &WrappedPeakDayClues{
			Date:            bundle.PeakDayClues.Date,
			TopClient:       bundle.PeakDayClues.TopClient,
			TopModels:       bundle.PeakDayClues.TopModels,
			PeakWindowStart: bundle.PeakDayClues.PeakWindowStart,
			PeakWindowEnd:   bundle.PeakDayClues.PeakWindowEnd,
			Calls:           bundle.PeakDayClues.Calls,
		}
	}

	var totalClientCalls int64
	for _, r := range clientRows {
		totalClientCalls += r.Calls
	}
	clients := make([]AnalyticsClientCategoryRow, 0, len(clientRows))
	for _, r := range clientRows {
		successCalls := max(r.Calls-r.FailedCalls, 0)
		var avgLatency *float64
		if r.LatencySamples > 0 {
			v := round1(float64(r.LatencySumMS) / float64(r.LatencySamples))
			avgLatency = &v
		}
		clients = append(clients, AnalyticsClientCategoryRow{
			Category:     r.Category,
			Calls:        r.Calls,
			FailedCalls:  r.FailedCalls,
			SuccessRate:  ratio(successCalls, r.Calls) * 100.0,
			TotalTokens:  r.TotalTokens,
			AvgLatencyMS: avgLatency,
			SharePct:     pctRatio(r.Calls, totalClientCalls),
			RawPrefixes:  sanitizeUniqueUserAgentPrefixes(r.UserAgentSamples, clientCategoryRawPrefixLimit),
		})
	}

	var conc *WrappedConcurrencyHighlight
	if rawHighlights.Concurrency.Peak > 0 {
		conc = &WrappedConcurrencyHighlight{
			Peak:            rawHighlights.Concurrency.Peak,
			PeakAtMS:        rawHighlights.Concurrency.PeakAtMS,
			Basis:           "request_start_plus_latency_retained_raw",
			SampledRequests: rawHighlights.Concurrency.SampledRequests,
		}
	}

	var peakBurst *WrappedPeakMinuteBurst
	if rawHighlights.PeakMinuteBurst != nil && len(rawHighlights.PeakMinuteBurst.Traces) > 0 {
		items := make([]WrappedBurstTraceItem, 0, len(rawHighlights.PeakMinuteBurst.Traces))
		for _, tr := range rawHighlights.PeakMinuteBurst.Traces {
			items = append(items, WrappedBurstTraceItem{
				OffsetMS:        tr.OffsetMS,
				DurationMS:      tr.DurationMS,
				TTFTMS:          tr.TTFTMS,
				Model:           tr.Model,
				OutputTokens:    tr.OutputTokens,
				Failed:          tr.Failed,
				ContinuesBefore: tr.ContinuesBefore,
				ContinuesAfter:  tr.ContinuesAfter,
				ActiveAtPeak:    tr.ActiveAtPeak,
			})
		}
		peakBurst = &WrappedPeakMinuteBurst{
			WindowStartMS:          rawHighlights.PeakMinuteBurst.WindowStartMS,
			WindowEndMS:            rawHighlights.PeakMinuteBurst.WindowEndMS,
			PeakAtMS:               rawHighlights.PeakMinuteBurst.PeakAtMS,
			PeakCount:              rawHighlights.PeakMinuteBurst.PeakCount,
			TotalInWindow:          rawHighlights.PeakMinuteBurst.TotalInWindow,
			WindowStartedCount:     rawHighlights.PeakMinuteBurst.WindowStartedCount,
			WindowOverlappingCount: rawHighlights.PeakMinuteBurst.WindowOverlappingCount,
			Sampled:                rawHighlights.PeakMinuteBurst.Sampled,
			TruncatedByWorkLimit:   rawHighlights.PeakMinuteBurst.TruncatedByWorkLimit,
			Traces:                 items,
		}
	}

	var longest *WrappedLongestRequestHighlight
	if rawHighlights.LongestRequest != nil {
		longest = &WrappedLongestRequestHighlight{
			LatencyMS:       rawHighlights.LongestRequest.LatencyMS,
			TTFTMS:          rawHighlights.LongestRequest.TTFTMS,
			Model:           rawHighlights.LongestRequest.Model,
			OutputTokens:    rawHighlights.LongestRequest.OutputTokens,
			ReasoningTokens: rawHighlights.LongestRequest.ReasoningTokens,
			AtMS:            rawHighlights.LongestRequest.TimestampMS,
		}
	}

	toMoment := func(row *usageeventrepo.WrappedMomentRow) *WrappedMomentHighlight {
		if row == nil {
			return nil
		}
		return &WrappedMomentHighlight{
			AtMS:         row.TimestampMS,
			Model:        row.Model,
			InputTokens:  row.InputTokens,
			OutputTokens: row.OutputTokens,
			TotalTokens:  row.TotalTokens,
		}
	}
	firstReq := toMoment(rawHighlights.FirstRequest)
	latestNightReq := toMoment(rawHighlights.LatestNightRequest)
	biggestReq := toMoment(rawHighlights.BiggestRequest)

	var effort *WrappedEffortHighlight
	if rawHighlights.Effort.ObservedRequests > 0 {
		effort = &WrappedEffortHighlight{
			ObservedRequests:       rawHighlights.Effort.ObservedRequests,
			TotalSuccessRequests:   rawHighlights.Effort.TotalSuccessRequests,
			TopEffortRequests:      rawHighlights.Effort.TopEffortRequests,
			TopEffortSharePct:      pctRatio(rawHighlights.Effort.TopEffortRequests, rawHighlights.Effort.ObservedRequests),
			TopEffortTokens:        rawHighlights.Effort.TopEffortTokens,
			TopEffortTokenSharePct: pctRatio(rawHighlights.Effort.TopEffortTokens, rawHighlights.Effort.ObservedTokens),
		}
	}

	pairs := make([]WrappedSubstitutionPair, 0, len(rawHighlights.SubstitutionPairs))
	for _, p := range rawHighlights.SubstitutionPairs {
		pairs = append(pairs, WrappedSubstitutionPair{
			RequestedModel: p.RequestedModel,
			ActualModel:    p.ActualModel,
			Calls:          p.Calls,
		})
	}

	limitations := make([]string, 0, 3)
	mode := "raw"
	if isTruncated {
		limitations = append(limitations, "highlights_require_retained_raw_events")
		if retainedRequests > 0 {
			mode = "mixed"
		} else {
			mode = "raw_incomplete"
		}
	}
	truncatedByWorkLimit := bundle.TruncatedByWorkLimit || rawHighlights.Concurrency.TruncatedByWorkLimit
	if truncatedByWorkLimit {
		limitations = append(limitations, "concurrency_scan_work_limit_reached")
	}
	if rawCoverage.Incomplete {
		if mode == "raw" {
			mode = "raw_incomplete"
		}
		limitations = append(limitations, "coverage_incomplete_days")
	}

	cov := WrappedHighlightsCoverage{
		Mode:                   mode,
		FactRequests:           factRequests,
		RetainedRequests:       retainedRequests,
		RetentionStartMS:       retentionStartMS,
		IsTruncatedByRetention: isTruncated,
		TruncatedByWorkLimit:   truncatedByWorkLimit,
		Incomplete:             rawCoverage.Incomplete,
		Limitations:            limitations,
	}
	if len(rawCoverage.IncompleteDays) > 0 {
		cov.IncompleteDays = incompleteDayViews(rawCoverage.IncompleteDays)
	}

	return &WrappedHighlightsResponse{
		Snapshot: WrappedSnapshotMeta{
			GeneratedAtMS: now.UnixMilli(),
			Mode:          win.mode,
			Year:          win.year,
			FromMS:        win.fromMS,
			ToMS:          win.toMS,
			FromDate:      win.fromDate,
			ToDate:        win.toDate,
			Timezone:      win.tzName,
			ScopeKind:     win.scopeKind,
			ScopeLabel:    win.scopeLabel,
		},
		Coverage:           cov,
		Clients:            clients,
		Concurrency:        conc,
		PeakMinuteBurst:    peakBurst,
		PeakDayClues:       peakDayClues,
		LongestRequest:     longest,
		FirstRequest:       firstReq,
		LatestNightRequest: latestNightReq,
		BiggestRequest:     biggestReq,
		Effort:             effort,
		Substitutions: WrappedSubstitutionHighlight{
			TotalSubstitutedCalls: rawHighlights.TotalSubstitutedCalls,
			TopPairs:              pairs,
		},
	}, nil
}

func pctRatio(part, total int64) float64 {
	if total <= 0 || part <= 0 {
		return 0
	}
	return math.Round(float64(part)/float64(total)*10000.0) / 100.0
}

func roundUSD(v float64) float64 {
	return math.Round(v*100.0) / 100.0
}

func round1(v float64) float64 {
	return math.Round(v*10.0) / 10.0
}
