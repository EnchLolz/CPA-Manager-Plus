package monitoring

import (
	"context"
	"database/sql"
	"errors"
	"time"

	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const clientCategoryRawPrefixLimit = 3
const clientCategoryRawPrefixCandidates = 20

type AnalyticsClientsRequest struct {
	FromMS           int64   `json:"from_ms"`
	ToMS             int64   `json:"to_ms"`
	SearchQuery      string  `json:"search_query,omitempty"`
	SearchAPIKeyHash string  `json:"search_api_key_hash,omitempty"`
	Filters          Filters `json:"filters,omitempty"`
}

type AnalyticsClientCategoryRow struct {
	Category     string   `json:"category"`
	Calls        int64    `json:"calls"`
	FailedCalls  int64    `json:"failed_calls"`
	SuccessRate  float64  `json:"success_rate"`
	TotalTokens  int64    `json:"total_tokens"`
	AvgLatencyMS *float64 `json:"avg_latency_ms"`
	SharePct     float64  `json:"share_pct"`
	RawPrefixes  []string `json:"raw_prefixes,omitempty"`
}

type AnalyticsClientsCoverage struct {
	FactRequests           int64              `json:"fact_requests"`
	RetainedRequests       int64              `json:"retained_requests"`
	RetentionStartMS       *int64             `json:"retention_start_ms"`
	IsTruncatedByRetention bool               `json:"is_truncated_by_retention"`
	AnalyticsCoverage      *AnalyticsCoverage `json:"analytics_coverage,omitempty"`
}

type AnalyticsClientsResponse struct {
	GeneratedAtMS int64                        `json:"generated_at_ms"`
	Coverage      AnalyticsClientsCoverage     `json:"coverage"`
	Categories    []AnalyticsClientCategoryRow `json:"categories"`
}

func (s *Service) AnalyticsClients(ctx context.Context, req AnalyticsClientsRequest) (*AnalyticsClientsResponse, error) {
	if req.FromMS <= 0 || req.ToMS <= 0 || req.FromMS >= req.ToMS {
		return nil, errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
	}

	ctx, cancel := context.WithTimeout(ctx, defaultAnalyticsQueryTimeout)
	defer cancel()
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

	aggRows, err := usageeventrepo.QueryClientCategoriesTx(ctx, tx, filter, clientCategoryRawPrefixCandidates)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	var totalFilteredCalls int64
	for _, row := range aggRows {
		totalFilteredCalls += row.Calls
	}

	categories := make([]AnalyticsClientCategoryRow, 0, len(aggRows))
	for _, row := range aggRows {
		successCalls := row.Calls - row.FailedCalls
		if successCalls < 0 {
			successCalls = 0
		}
		var avgLatency *float64
		if row.LatencySamples > 0 {
			v := float64(row.LatencySumMS) / float64(row.LatencySamples)
			avgLatency = &v
		}
		sharePct := 0.0
		if totalFilteredCalls > 0 {
			sharePct = float64(row.Calls) / float64(totalFilteredCalls) * 100.0
		}
		prefixes := sanitizeUniqueUserAgentPrefixes(row.UserAgentSamples, clientCategoryRawPrefixLimit)
		// With no recognized products, omit raw_prefixes; Category is the display fallback.
		categories = append(categories, AnalyticsClientCategoryRow{
			Category:     row.Category,
			Calls:        row.Calls,
			FailedCalls:  row.FailedCalls,
			SuccessRate:  ratio(successCalls, row.Calls) * 100.0,
			TotalTokens:  row.TotalTokens,
			AvgLatencyMS: avgLatency,
			SharePct:     sharePct,
			RawPrefixes:  prefixes,
		})
	}

	limitations := make([]string, 0, 1)
	mode := "raw"
	if isTruncated {
		limitations = append(limitations, "client_attribution_requires_raw_events")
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

	return &AnalyticsClientsResponse{
		GeneratedAtMS: time.Now().UnixMilli(),
		Coverage: AnalyticsClientsCoverage{
			FactRequests:           factRequests,
			RetainedRequests:       retainedRequests,
			RetentionStartMS:       retentionStartMS,
			IsTruncatedByRetention: isTruncated,
			AnalyticsCoverage:      analyticsCoverage,
		},
		Categories: categories,
	}, nil
}

func sanitizeUniqueUserAgentPrefixes(samples []string, limit int) []string {
	if len(samples) == 0 || limit <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, limit)
	out := make([]string, 0, limit)
	for _, sample := range samples {
		prefix := usage.SanitizeUserAgentPrefix(sample)
		if prefix == "" {
			continue
		}
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
