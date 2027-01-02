package usageevent

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	analyticsCubeHourMS        = int64(time.Hour / time.Millisecond)
	AnalyticsCubeQuarterHourMS = int64(15 * time.Minute / time.Millisecond)
)

// CubeRow mirrors usagecube.Row without importing usagecube (whose tests import
// usageevent).
type CubeRow struct {
	BucketMS                      int64
	AnalyticsModel                string
	BillingModel                  string
	PricingModel                  string
	ContextThresholdTokens        int64
	ServiceTier                   string
	Provider                      string
	APIKeyHash                    string
	AuthFileSnapshot              string
	Failed                        bool
	Calls                         int64
	InputTokens                   int64
	OutputTokens                  int64
	ReasoningTokens               int64
	CachedTokens                  int64
	CacheReadTokens               int64
	CacheCreationTokens           int64
	NormalizedUncachedInputTokens int64
	NormalizedTotalInputTokens    int64
	NormalizedCacheReadTokens     int64
	NormalizedCacheCreationTokens int64
	LongInputTokens               int64
	LongOutputTokens              int64
	LongCachedTokens              int64
	LongCacheReadTokens           int64
	LongCacheCreationTokens       int64
	TotalTokens                   int64
	LatencySumMS                  int64
	LatencySamples                int64
	TTFTSumMS                     int64
	TTFTSamples                   int64
	StreamCalls                   int64
	StreamOutputTokens            int64
	StreamReasoningTokens         int64
	StreamDecodeMSSum             int64
}

// ClientCategoryAggregate holds live usage_events totals grouped by client_category
// alongside candidate raw User-Agent strings that callers must sanitize before output.
type ClientCategoryAggregate struct {
	Category         string
	Calls            int64
	FailedCalls      int64
	TotalTokens      int64
	LatencySumMS     int64
	LatencySamples   int64
	UserAgentSamples []string
}

// QueryCubeRows aggregates live usage_events into the exact CubeRow shape
// and pricing-band semantics used by usage_analytics_hourly_cube_v1.
func QueryCubeRows(ctx context.Context, db *sql.DB, filter AnalyticsFilter) ([]CubeRow, error) {
	return queryCubeRowsOn(ctx, db, filter, analyticsCubeHourMS)
}

// QueryCubeRowsTx runs QueryCubeRows inside an existing read-only transaction.
func QueryCubeRowsTx(ctx context.Context, tx *sql.Tx, filter AnalyticsFilter) ([]CubeRow, error) {
	return queryCubeRowsOn(ctx, tx, filter, analyticsCubeHourMS)
}

// QueryCubeRowsWithBucketTx runs QueryCubeRows inside an existing read-only
// transaction using the requested pre-bucketing interval (defaults to 1 hour).
func QueryCubeRowsWithBucketTx(ctx context.Context, tx *sql.Tx, filter AnalyticsFilter, bucketMS int64) ([]CubeRow, error) {
	return queryCubeRowsOn(ctx, tx, filter, bucketMS)
}

func queryCubeRowsOn(ctx context.Context, q cubeReadQueryer, filter AnalyticsFilter, bucketMS int64) ([]CubeRow, error) {
	if bucketMS <= 0 {
		bucketMS = analyticsCubeHourMS
	}
	where, whereArgs := analyticsWhere(filter)
	requestedModelExpr := usageidentity.SQLEffectiveRequestedModelExpression("model", "requested_model")
	analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")
	reasoningSeparateExpr := usage.SQLReasoningTokensSeparateFromOutputExpression(
		"resolved_model", requestedModelExpr, analyticsModelExpr,
		"executor_type", "provider", "auth_provider_snapshot", "auth_type",
	)

	query := fmt.Sprintf(`with base_events as (
		select
			timestamp_ms,
			service_tier,
			provider,
			auth_provider_snapshot,
			api_key_hash,
			auth_file_snapshot,
			failed,
			input_tokens,
			output_tokens,
			reasoning_tokens,
			cache_read_tokens,
			cache_creation_tokens,
			total_tokens,
			latency_ms,
			ttft_ms,
			stream,
			%s as requested_model_value,
			%s as analytics_model_value,
			coalesce(nullif(resolved_model, ''), %s) as billing_model_value,
			coalesce(normalized_uncached_input_tokens, input_tokens, 0) as normalized_uncached_input_value,
			coalesce(normalized_total_input_tokens, input_tokens, 0) as normalized_total_input_value,
			coalesce(normalized_cache_read_tokens, cache_read_tokens, 0) as normalized_cache_read_value,
			coalesce(normalized_cache_creation_tokens, cache_creation_tokens, 0) as normalized_cache_creation_value,
			max(
				max(coalesce(cached_tokens, 0), coalesce(cache_tokens, 0)) -
				max(coalesce(cache_read_tokens, 0), 0) -
				max(coalesce(cache_creation_tokens, 0), 0),
				0
			) as compatible_cached_tokens_value,
			%s as reasoning_separate_value
		from usage_events
		%s
	), priced_events as (
		select
			base_events.*,
			max(coalesce(base_events.output_tokens, 0), 0) +
				case when base_events.reasoning_separate_value = 1 then max(coalesce(base_events.reasoning_tokens, 0), 0) else 0 end as stream_eff_output_value,
			case
				when billing_price.model is not null then billing_model_value
				when analytics_price.model is not null then base_events.analytics_model_value
				when display_price.model is not null then base_events.requested_model_value
				else billing_model_value
			end as pricing_model_value
		from base_events
		left join model_prices billing_price on billing_price.model = base_events.billing_model_value
		left join model_prices analytics_price on analytics_price.model = base_events.analytics_model_value
		left join model_prices display_price on display_price.model = base_events.requested_model_value
	), banded_events as (
		select
			priced_events.*,
			coalesce((
				select max(tier.threshold_tokens)
				from model_price_context_tiers tier
				where tier.model = priced_events.pricing_model_value
					and priced_events.normalized_total_input_value > tier.threshold_tokens
			), %d) as context_threshold_tokens_value
		from priced_events
	)
	select
		timestamp_ms - (timestamp_ms %% %d) as bucket_ms,
		analytics_model_value,
		billing_model_value,
		pricing_model_value,
		context_threshold_tokens_value,
		coalesce(service_tier, ''),
		lower(trim(coalesce(nullif(trim(auth_provider_snapshot), ''), provider, ''))),
		coalesce(api_key_hash, ''),
		coalesce(auth_file_snapshot, ''),
		case when failed != 0 then 1 else 0 end as failed_flag,
		count(*),
		coalesce(sum(coalesce(input_tokens, 0)), 0),
		coalesce(sum(coalesce(output_tokens, 0)), 0),
		coalesce(sum(coalesce(reasoning_tokens, 0)), 0),
		coalesce(sum(compatible_cached_tokens_value), 0),
		coalesce(sum(coalesce(cache_read_tokens, 0)), 0),
		coalesce(sum(coalesce(cache_creation_tokens, 0)), 0),
		coalesce(sum(normalized_uncached_input_value), 0),
		coalesce(sum(normalized_total_input_value), 0),
		coalesce(sum(normalized_cache_read_value), 0),
		coalesce(sum(normalized_cache_creation_value), 0),
		coalesce(sum(case when normalized_total_input_value > %d then normalized_total_input_value else 0 end), 0),
		coalesce(sum(case when normalized_total_input_value > %d then coalesce(output_tokens, 0) else 0 end), 0),
		coalesce(sum(case when normalized_total_input_value > %d then compatible_cached_tokens_value else 0 end), 0),
		coalesce(sum(case when normalized_total_input_value > %d then coalesce(cache_read_tokens, 0) else 0 end), 0),
		coalesce(sum(case when normalized_total_input_value > %d then coalesce(cache_creation_tokens, 0) else 0 end), 0),
		coalesce(sum(coalesce(total_tokens, 0)), 0),
		coalesce(sum(case when latency_ms is not null and latency_ms > 0 then latency_ms else 0 end), 0),
		coalesce(sum(case when latency_ms is not null and latency_ms > 0 then 1 else 0 end), 0),
		coalesce(sum(case when ttft_ms is not null and ttft_ms > 0 then ttft_ms else 0 end), 0),
		coalesce(sum(case when ttft_ms is not null and ttft_ms > 0 then 1 else 0 end), 0),
		coalesce(sum(case when coalesce(stream, 0) = 1 then 1 else 0 end), 0),
		coalesce(sum(case when coalesce(stream, 0) = 1 and ttft_ms is not null and ttft_ms > 0 and latency_ms is not null and latency_ms > ttft_ms and stream_eff_output_value > 0 then max(coalesce(output_tokens, 0), 0) else 0 end), 0),
		coalesce(sum(case when coalesce(stream, 0) = 1 and ttft_ms is not null and ttft_ms > 0 and latency_ms is not null and latency_ms > ttft_ms and stream_eff_output_value > 0 and reasoning_separate_value = 1 then max(coalesce(reasoning_tokens, 0), 0) else 0 end), 0),
		coalesce(sum(case when coalesce(stream, 0) = 1 and ttft_ms is not null and ttft_ms > 0 and latency_ms is not null and latency_ms > ttft_ms and stream_eff_output_value > 0 then latency_ms - ttft_ms else 0 end), 0)
	from banded_events
	group by 1, 2, 3, 4, 5, 6, 7, 8, 9, 10`+usage.SQLRawPricingComponentGroupBy(
		"normalized_total_input_value",
		"coalesce(output_tokens, 0)",
		"coalesce(reasoning_tokens, 0)",
		"compatible_cached_tokens_value",
		"coalesce(cache_read_tokens, 0)",
		"coalesce(cache_creation_tokens, 0)",
	)+`
	order by 1, 2, 3, 4, 5, 6, 7, 8, 9, 10`,
		requestedModelExpr,
		analyticsModelExpr,
		analyticsModelExpr,
		reasoningSeparateExpr,
		where,
		model.ModelPriceBaseContextThreshold,
		bucketMS,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
	)
	if filter.AggregateRowLimit > 0 {
		query += " limit ?"
		whereArgs = append(whereArgs, filter.AggregateRowLimit)
	}

	rows, err := q.QueryContext(ctx, query, whereArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]CubeRow, 0)
	for rows.Next() {
		var row CubeRow
		var failed int
		if err := rows.Scan(
			&row.BucketMS,
			&row.AnalyticsModel,
			&row.BillingModel,
			&row.PricingModel,
			&row.ContextThresholdTokens,
			&row.ServiceTier,
			&row.Provider,
			&row.APIKeyHash,
			&row.AuthFileSnapshot,
			&failed,
			&row.Calls,
			&row.InputTokens,
			&row.OutputTokens,
			&row.ReasoningTokens,
			&row.CachedTokens,
			&row.CacheReadTokens,
			&row.CacheCreationTokens,
			&row.NormalizedUncachedInputTokens,
			&row.NormalizedTotalInputTokens,
			&row.NormalizedCacheReadTokens,
			&row.NormalizedCacheCreationTokens,
			&row.LongInputTokens,
			&row.LongOutputTokens,
			&row.LongCachedTokens,
			&row.LongCacheReadTokens,
			&row.LongCacheCreationTokens,
			&row.TotalTokens,
			&row.LatencySumMS,
			&row.LatencySamples,
			&row.TTFTSumMS,
			&row.TTFTSamples,
			&row.StreamCalls,
			&row.StreamOutputTokens,
			&row.StreamReasoningTokens,
			&row.StreamDecodeMSSum,
		); err != nil {
		}
		row.Failed = failed != 0
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// cubeReadQueryer is satisfied by both *sql.DB and *sql.Tx so client-category
// and retention-boundary reads can share one read-only snapshot transaction.
type cubeReadQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// QueryClientCategories groups live usage_events matching filter by canonical
// client_category and gathers up to candidatePrefixLimit distinct non-empty
// user_agent samples per category (ordered by frequency DESC).
func QueryClientCategories(ctx context.Context, db *sql.DB, filter AnalyticsFilter, candidatePrefixLimit int) ([]ClientCategoryAggregate, error) {
	return queryClientCategoriesOn(ctx, db, filter, candidatePrefixLimit)
}

// QueryClientCategoriesTx runs QueryClientCategories on an existing transaction.
func QueryClientCategoriesTx(ctx context.Context, tx *sql.Tx, filter AnalyticsFilter, candidatePrefixLimit int) ([]ClientCategoryAggregate, error) {
	return queryClientCategoriesOn(ctx, tx, filter, candidatePrefixLimit)
}

func queryClientCategoriesOn(ctx context.Context, q cubeReadQueryer, filter AnalyticsFilter, candidatePrefixLimit int) ([]ClientCategoryAggregate, error) {
	if candidatePrefixLimit <= 0 {
		candidatePrefixLimit = 20
	}
	where, whereArgs := analyticsWhere(filter)

	aggQuery := fmt.Sprintf(`select
		coalesce(nullif(lower(trim(client_category)), ''), 'unknown') as category,
		count(*) as calls,
		coalesce(sum(case when failed != 0 then 1 else 0 end), 0) as failed_calls,
		coalesce(sum(coalesce(total_tokens, 0)), 0) as total_tokens,
		coalesce(sum(case when latency_ms is not null and latency_ms > 0 then latency_ms else 0 end), 0) as latency_sum_ms,
		coalesce(sum(case when latency_ms is not null and latency_ms > 0 then 1 else 0 end), 0) as latency_samples
	from usage_events
	%s
	group by category
	order by calls desc, category asc`, where)

	rows, err := q.QueryContext(ctx, aggQuery, whereArgs...)
	if err != nil {
		return nil, err
	}

	result := make([]ClientCategoryAggregate, 0)
	byCategory := make(map[string]int)
	for rows.Next() {
		var row ClientCategoryAggregate
		if err := rows.Scan(
			&row.Category,
			&row.Calls,
			&row.FailedCalls,
			&row.TotalTokens,
			&row.LatencySumMS,
			&row.LatencySamples,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		byCategory[row.Category] = len(result)
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return result, nil
	}

	prefixArgs := append(append([]any(nil), whereArgs...), candidatePrefixLimit)
	prefixQuery := fmt.Sprintf(`with ua_counts as (
		select
			coalesce(nullif(lower(trim(client_category)), ''), 'unknown') as category,
			trim(coalesce(user_agent, '')) as user_agent,
			count(*) as cnt
		from usage_events
		%s
			and trim(coalesce(user_agent, '')) != ''
		group by category, user_agent
	), ranked as (
		select
			category,
			user_agent,
			row_number() over (partition by category order by cnt desc, user_agent asc) as rn
		from ua_counts
	)
	select category, user_agent
	from ranked
	where rn <= ?
	order by category asc, rn asc`, where)

	prefixRows, err := q.QueryContext(ctx, prefixQuery, prefixArgs...)
	if err != nil {
		return nil, err
	}
	defer prefixRows.Close()

	for prefixRows.Next() {
		var category, userAgent string
		if err := prefixRows.Scan(&category, &userAgent); err != nil {
			return nil, err
		}
		if idx, ok := byCategory[category]; ok {
			result[idx].UserAgentSamples = append(result[idx].UserAgentSamples, userAgent)
		}
	}
	if err := prefixRows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// EarliestEventTimestampMS returns the oldest live usage_events timestamp_ms
// using the timestamp index, or nil when no live events exist.
func EarliestEventTimestampMS(ctx context.Context, db *sql.DB) (*int64, error) {
	return earliestEventTimestampMSOn(ctx, db)
}

// EarliestEventTimestampMSTx runs EarliestEventTimestampMS on an existing transaction.
func EarliestEventTimestampMSTx(ctx context.Context, tx *sql.Tx) (*int64, error) {
	return earliestEventTimestampMSOn(ctx, tx)
}

func earliestEventTimestampMSOn(ctx context.Context, q cubeReadQueryer) (*int64, error) {
	var minMS sql.NullInt64
	if err := q.QueryRowContext(ctx, `select min(timestamp_ms) from usage_events`).Scan(&minMS); err != nil {
		return nil, err
	}
	if !minMS.Valid || minMS.Int64 <= 0 {
		return nil, nil
	}
	value := minMS.Int64
	return &value, nil
}
