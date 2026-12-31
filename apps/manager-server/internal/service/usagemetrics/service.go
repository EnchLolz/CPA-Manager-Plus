// Package usagemetrics answers the Usage page: what was spent, on which model,
// over time, and which accounts are serving requests right now. It reads the
// hourly pricing rollups, so a 90-day range costs the same as a day.
// Personal fork addition.
package usagemetrics

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usagehourly"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	LiveWindowMinutes = 30
	maxRange          = 400 * 24 * time.Hour
)

// ErrInvalidRange marks a request the caller has to fix.
var ErrInvalidRange = errors.New("from_ms must be before to_ms, at most 400 days apart")

type Service struct {
	store    *store.Store
	reader   *usagehourly.Reader
	failures failureDays
}

func New(st *store.Store, rollupEnabled bool) *Service {
	return &Service{
		store:    st,
		reader:   usagehourly.New(st, rollupEnabled, "usage-metrics"),
		failures: failureDays{days: map[int64][]store.FailureCount{}},
	}
}

type Params struct {
	FromMS      int64
	ToMS        int64
	Granularity string
	Location    *time.Location
}

// Row is one model at one speed in one bucket. Token kinds do not overlap:
// input excludes everything read from or written to the cache, and reasoning is
// the part of output spent thinking. The four cost parts add up to Cost.
type Row struct {
	BucketMS         int64   `json:"bucket_ms"`
	Model            string  `json:"model"`
	Fast             bool    `json:"fast"`
	Calls            int64   `json:"calls"`
	Failures         int64   `json:"failures"`
	InputTokens      int64   `json:"input_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens"`
	LatencySumMS     float64 `json:"latency_sum_ms"`
	LatencySamples   int64   `json:"latency_samples"`
	Cost             float64 `json:"cost"`
	InputCost        float64 `json:"input_cost"`
	CacheReadCost    float64 `json:"cache_read_cost"`
	CacheWriteCost   float64 `json:"cache_write_cost"`
	OutputCost       float64 `json:"output_cost"`
	// CacheSavings is what the cache reads would have added at the input price.
	CacheSavings float64 `json:"cache_savings"`
	// FastPremium is what the fast tier added over the standard price.
	FastPremium float64 `json:"fast_premium"`
}

type Response struct {
	FromMS      int64  `json:"from_ms"`
	ToMS        int64  `json:"to_ms"`
	Granularity string `json:"granularity"`
	// CostUnavailable means the price history has a gap, so every cost is zero.
	CostUnavailable bool  `json:"cost_unavailable"`
	Rows            []Row `json:"rows"`
}

func (s *Service) Usage(ctx context.Context, p Params) (Response, error) {
	if p.FromMS <= 0 || p.FromMS >= p.ToMS || p.ToMS-p.FromMS > maxRange.Milliseconds() {
		return Response{}, ErrInvalidRange
	}
	if p.Granularity != "day" {
		p.Granularity = "hour"
	}
	if p.Location == nil {
		p.Location = time.UTC
	}
	response := Response{FromMS: p.FromMS, ToMS: p.ToMS, Granularity: p.Granularity, Rows: []Row{}}
	err := s.store.WithModelPriceSnapshot(func() error {
		points, prices, err := s.points(ctx, p)
		if err != nil {
			return err
		}
		response.CostUnavailable = prices == nil
		response.Rows = buildRows(points, prices)
		return nil
	})
	return response, err
}

// points returns nil prices when the price history cannot cover the range.
func (s *Service) points(ctx context.Context, p Params) ([]store.TimelinePoint, map[string]store.ModelPrice, error) {
	filter := store.AnalyticsFilter{FromMS: p.FromMS, ToMS: p.ToMS, IncludeFailed: true}
	edges, err := s.deletedEdges(ctx, p.FromMS, p.ToMS)
	if err != nil {
		return nil, nil, err
	}
	snapshot, ok := s.reader.LoadAnalytics(ctx, filter, p.Granularity, p.Location, true, edges)
	if snapshot.ReadError != nil {
		if !errors.Is(snapshot.ReadError, store.ErrUsagePricingCoverageIncomplete) || !snapshot.CoreAvailable {
			return nil, nil, snapshot.ReadError
		}
		if points, ready := s.reader.AnalyticsTimeline(ctx, snapshot, p.Granularity, p.Location); ready {
			return points, nil, nil
		}
		return nil, nil, snapshot.ReadError
	}
	if ok {
		if points, ready := s.reader.AnalyticsTimeline(ctx, snapshot, p.Granularity, p.Location); ready {
			prices := snapshot.Prices
			if prices == nil {
				prices = map[string]store.ModelPrice{}
			}
			return points, prices, nil
		}
	}
	// Short ranges and half-hour time zones do not line up with whole UTC hours.
	points, err := s.store.TimelineWithFilter(ctx, filter, p.Granularity, p.Location)
	if err != nil {
		return nil, nil, err
	}
	prices, err := s.store.LoadModelPrices(ctx)
	if err != nil {
		return nil, nil, err
	}
	if prices == nil {
		prices = map[string]store.ModelPrice{}
	}
	return points, prices, nil
}

// deletedEdges reports partial hours at either end whose raw events were
// archived and deleted, so the reader takes them from retained history instead.
func (s *Service) deletedEdges(ctx context.Context, fromMS, toMS int64) (usagehourly.DeletedEdges, error) {
	edges := usagehourly.DeletedEdges{}
	hourMS := time.Hour.Milliseconds()
	firstFullMS := (fromMS + hourMS - 1) / hourMS * hourMS
	lastFullMS := toMS / hourMS * hourMS
	if firstFullMS >= lastFullMS {
		return edges, nil
	}
	var err error
	if fromMS < firstFullMS {
		if edges.Left, err = s.store.UsageArchives.HasDeletedRaw(ctx, fromMS, firstFullMS); err != nil {
			return edges, err
		}
	}
	if lastFullMS < toMS {
		edges.Right, err = s.store.UsageArchives.HasDeletedRaw(ctx, lastFullMS, toMS)
	}
	return edges, err
}

type rowKey struct {
	bucketMS int64
	model    string
	fast     bool
}

func buildRows(points []store.TimelinePoint, prices map[string]store.ModelPrice) []Row {
	grouped := map[rowKey]*Row{}
	for _, point := range points {
		key := rowKey{bucketMS: point.BucketMS, model: point.Model, fast: isFast(point.ServiceTier)}
		row := grouped[key]
		if row == nil {
			row = &Row{BucketMS: key.bucketMS, Model: key.model, Fast: key.fast}
			grouped[key] = row
		}
		reads := max(point.CachedTokens, 0) + max(point.CacheReadTokens, 0)
		writes := max(point.CacheCreationTokens, 0)
		row.Calls += point.Calls
		row.Failures += point.Failure
		row.InputTokens += max(point.InputTokens-reads-writes, 0)
		row.CacheReadTokens += reads
		row.CacheWriteTokens += writes
		row.OutputTokens += point.OutputTokens
		row.ReasoningTokens += min(max(point.ReasoningTokens, 0), max(point.OutputTokens, 0))
		if point.AvgLatencyMS.Valid {
			row.LatencySumMS += point.AvgLatencyMS.Float64 * float64(point.LatencySamples)
			row.LatencySamples += point.LatencySamples
		}
		if prices != nil {
			row.addCost(point, prices)
		}
	}
	rows := make([]Row, 0, len(grouped))
	for _, row := range grouped {
		rows = append(rows, *row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].BucketMS != rows[j].BucketMS {
			return rows[i].BucketMS < rows[j].BucketMS
		}
		if rows[i].Model != rows[j].Model {
			return rows[i].Model < rows[j].Model
		}
		return !rows[i].Fast && rows[j].Fast
	})
	return rows
}

// addCost splits the price of a point by removing one token kind at a time from
// the same calculation every other page uses, so the parts always add up to its
// total, including context tiers and speed multipliers.
func (row *Row) addCost(point store.TimelinePoint, prices map[string]store.ModelPrice) {
	tokens := pricing.ModelTokens{
		PricingModel:            point.PricingModel,
		ContextThresholdTokens:  point.ContextThresholdTokens,
		InputTokens:             point.InputTokens,
		OutputTokens:            point.OutputTokens,
		CachedTokens:            point.CachedTokens,
		CacheReadTokens:         point.CacheReadTokens,
		CacheCreationTokens:     point.CacheCreationTokens,
		LongInputTokens:         point.LongInputTokens,
		LongOutputTokens:        point.LongOutputTokens,
		LongCachedTokens:        point.LongCachedTokens,
		LongCacheReadTokens:     point.LongCacheReadTokens,
		LongCacheCreationTokens: point.LongCacheCreationTokens,
	}
	cost := func(tier string, t pricing.ModelTokens) float64 {
		return pricing.CostForModelCandidatesWithServiceTier([]string{point.BillingModel, point.Model}, tier, t, prices)
	}
	total := cost(point.ServiceTier, tokens)

	uncached := tokens
	uncached.CachedTokens, uncached.CacheReadTokens = 0, 0
	uncached.LongCachedTokens, uncached.LongCacheReadTokens = 0, 0

	rest := tokens
	rest.OutputTokens, rest.LongOutputTokens = 0, 0
	withoutOutput := cost(point.ServiceTier, rest)
	rest.InputTokens -= rest.CachedTokens + rest.CacheReadTokens
	rest.LongInputTokens -= rest.LongCachedTokens + rest.LongCacheReadTokens
	rest.CachedTokens, rest.CacheReadTokens = 0, 0
	rest.LongCachedTokens, rest.LongCacheReadTokens = 0, 0
	withoutReads := cost(point.ServiceTier, rest)
	rest.InputTokens -= rest.CacheCreationTokens
	rest.LongInputTokens -= rest.LongCacheCreationTokens
	rest.CacheCreationTokens, rest.LongCacheCreationTokens = 0, 0
	inputOnly := cost(point.ServiceTier, rest)

	row.Cost += total
	row.OutputCost += total - withoutOutput
	row.CacheReadCost += withoutOutput - withoutReads
	row.CacheWriteCost += withoutReads - inputOnly
	row.InputCost += inputOnly
	row.CacheSavings += cost(point.ServiceTier, uncached) - total
	if isFast(point.ServiceTier) {
		row.FastPremium += total - cost("", tokens)
	}
}

func isFast(serviceTier string) bool {
	tier := strings.ToLower(strings.TrimSpace(serviceTier))
	return tier == "fast" || tier == "priority"
}

// UnpricedModels lists models used in the last week whose tokens cost nothing
// because no price is stored for them, which makes every total too low.
func (s *Service) UnpricedModels(ctx context.Context, nowMS int64) ([]string, error) {
	recent, err := s.Usage(ctx, Params{
		FromMS:      nowMS - (7 * 24 * time.Hour).Milliseconds(),
		ToMS:        nowMS,
		Granularity: "day",
	})
	if err != nil || recent.CostUnavailable {
		return nil, err
	}
	priced := map[string]bool{}
	for _, row := range recent.Rows {
		if row.InputTokens+row.CacheReadTokens+row.CacheWriteTokens+row.OutputTokens > 0 {
			priced[row.Model] = priced[row.Model] || row.Cost > 0
		}
	}
	models := []string{}
	for model, ok := range priced {
		if !ok && model != "" {
			models = append(models, model)
		}
	}
	sort.Strings(models)
	return models, nil
}

// LiveAccount is one credential that served requests in the live window.
type LiveAccount struct {
	AuthFile   string `json:"auth_file"`
	AuthIndex  string `json:"auth_index"`
	Calls      int64  `json:"calls"`
	LastSeenMS int64  `json:"last_seen_ms"`
}

type LiveResponse struct {
	WindowMinutes int           `json:"window_minutes"`
	Calls         int64         `json:"calls"`
	Tokens        int64         `json:"tokens"`
	Accounts      []LiveAccount `json:"accounts"`
}

// Live summarizes the last 30 minutes from raw events, newest account first.
func (s *Service) Live(ctx context.Context, nowMS int64) (LiveResponse, error) {
	response := LiveResponse{WindowMinutes: LiveWindowMinutes, Accounts: []LiveAccount{}}
	stats, err := s.store.CredentialModelStatsWithFilter(ctx, store.AnalyticsFilter{
		FromMS:        nowMS - LiveWindowMinutes*time.Minute.Milliseconds(),
		ToMS:          nowMS,
		IncludeFailed: true,
	})
	if err != nil {
		return LiveResponse{}, err
	}
	type accountKey struct{ file, index string }
	accounts := map[accountKey]*LiveAccount{}
	for _, stat := range stats {
		response.Calls += stat.Calls
		response.Tokens += stat.TotalTokens
		if stat.AuthFileSnapshot == "" {
			continue
		}
		key := accountKey{stat.AuthFileSnapshot, stat.AuthIndex}
		account := accounts[key]
		if account == nil {
			account = &LiveAccount{AuthFile: key.file, AuthIndex: key.index}
			accounts[key] = account
		}
		account.Calls += stat.Calls
		account.LastSeenMS = max(account.LastSeenMS, stat.LastSeenMS)
	}
	for _, account := range accounts {
		response.Accounts = append(response.Accounts, *account)
	}
	sort.Slice(response.Accounts, func(i, j int) bool {
		if response.Accounts[i].LastSeenMS != response.Accounts[j].LastSeenMS {
			return response.Accounts[i].LastSeenMS > response.Accounts[j].LastSeenMS
		}
		return response.Accounts[i].AuthFile < response.Accounts[j].AuthFile
	})
	return response, nil
}
