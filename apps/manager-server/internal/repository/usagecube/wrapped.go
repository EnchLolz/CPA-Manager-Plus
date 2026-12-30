package usagecube

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// WrappedFilter scopes annual review cube aggregation to a time window and an
// optional single API key hash.
type WrappedFilter struct {
	FromMS     int64
	ToMS       int64
	APIKeyHash string
	RawEdges   []WrappedTimeRange
}

type WrappedTimeRange struct{ FromMS, ToMS int64 }

type WrappedSnapshot struct {
	Coverage
	Usable      bool
	UpdatedAtMS int64
}

// WrappedDistinctCounts reports distinct gateway entities observed in the
// queried cube slice without returning secret key hashes or credential paths.
type WrappedDistinctCounts struct {
	Providers   int
	Credentials int
	APIKeys     int
}

// WrappedRangeResult carries pre-grouped hourly cube rows (collapsing away
// api_key_hash and auth_file_snapshot while preserving pricing bands) together
// with cube coverage metadata and distinct entity counts.
type WrappedRangeResult struct {
	Rows     []Row
	Coverage Coverage
	Distinct WrappedDistinctCounts
}

func ReadWrappedSnapshotTx(ctx context.Context, tx *sql.Tx) (WrappedSnapshot, error) {
	state, err := stateQuery(ctx, tx)
	if err != nil {
		return WrappedSnapshot{}, err
	}
	expectedRevision, err := StructureRevision(ctx, tx)
	if err != nil {
		return WrappedSnapshot{}, err
	}
	latestLiveID, err := latestEventID(ctx, tx)
	if err != nil {
		return WrappedSnapshot{}, err
	}
	targetEventID := max(state.TargetEventID, latestLiveID)
	usable := state.SchemaVersion == SchemaVersion && state.StructureRevision == expectedRevision &&
		state.StructureRevision != "" && (state.Status == "ready" || state.Status == "catching_up" || state.Status == "failed")
	return WrappedSnapshot{
		Usable:      usable,
		UpdatedAtMS: state.UpdatedAtMS,
		Coverage: Coverage{
			MinBucketMS:              state.MinBucketMS,
			MaxBucketMS:              state.MaxBucketMS,
			WatermarkEventID:         state.CoverageEventID,
			TargetEventID:            targetEventID,
			BaselineFloorEventID:     state.BaselineFloorEventID,
			PreCubeDeletedHistory:    state.BaselineFloorEventID > 0,
			HistoricalBandingPartial: state.HistoricalBandingPartial,
			StructureRevision:        state.StructureRevision,
			Status:                   state.Status,
			Ready:                    usable && state.Status == "ready" && state.LastError == "" && state.CoverageEventID >= targetEventID,
		},
	}, nil
}

func (r *repository) QueryWrappedHourlyTx(ctx context.Context, tx *sql.Tx, filter WrappedFilter, snapshot WrappedSnapshot) (WrappedRangeResult, error) {
	result := WrappedRangeResult{Coverage: snapshot.Coverage}
	if !snapshot.Usable {
		return result, nil
	}

	conditions := []string{"structure_revision = ?"}
	args := []any{snapshot.StructureRevision}
	if filter.FromMS > 0 {
		conditions = append(conditions, "bucket_ms >= ?")
		args = append(args, ceilHourMS(filter.FromMS))
	}
	if filter.ToMS > 0 {
		conditions = append(conditions, "bucket_ms < ?")
		args = append(args, floorHourMS(filter.ToMS))
	}
	if keyHash := strings.TrimSpace(filter.APIKeyHash); keyHash != "" {
		conditions = append(conditions, "api_key_hash = ?")
		args = append(args, keyHash)
	}
	whereClause := strings.Join(conditions, " and ")

	// Distinct gateway entities in scope (aggregated inside SQLite so credential
	// filenames and key hashes never cross the service boundary).
	entities := fmt.Sprintf(`select provider, auth_file_snapshot, api_key_hash from %s where %s`, TableName, whereClause)
	entityArgs := append([]any(nil), args...)
	for _, edge := range filter.RawEdges {
		entities += ` union all select coalesce(nullif(trim(auth_provider_snapshot), ''), provider, ''), auth_file_snapshot, api_key_hash
			from usage_events where timestamp_ms >= ? and timestamp_ms < ?`
		entityArgs = append(entityArgs, edge.FromMS, edge.ToMS)
		if filter.APIKeyHash != "" {
			entities += ` and api_key_hash = ?`
			entityArgs = append(entityArgs, filter.APIKeyHash)
		}
	}
	distinctQuery := `select count(distinct nullif(lower(trim(provider)), '')),
		count(distinct nullif(trim(auth_file_snapshot), '')),
		count(distinct nullif(trim(api_key_hash), '')) from (` + entities + `)`
	if err := tx.QueryRowContext(ctx, distinctQuery, entityArgs...).Scan(
		&result.Distinct.Providers, &result.Distinct.Credentials, &result.Distinct.APIKeys,
	); err != nil {
		return WrappedRangeResult{}, err
	}

	// Collapse api_key_hash and auth_file_snapshot in SQL while preserving
	// hourly bucket, model, provider, pricing band, service tier, and failed flag.
	query := fmt.Sprintf(`select
		bucket_ms,
		analytics_model,
		billing_model,
		pricing_model,
		context_threshold_tokens,
		service_tier,
		provider,
		failed,
		sum(calls),
		sum(input_tokens),
		sum(output_tokens),
		sum(reasoning_tokens),
		sum(cached_tokens),
		sum(cache_read_tokens),
		sum(cache_creation_tokens),
		sum(normalized_uncached_input_tokens),
		sum(normalized_total_input_tokens),
		sum(normalized_cache_read_tokens),
		sum(normalized_cache_creation_tokens),
		sum(long_input_tokens),
		sum(long_output_tokens),
		sum(long_cached_tokens),
		sum(long_cache_read_tokens),
		sum(long_cache_creation_tokens),
		sum(total_tokens),
		sum(latency_sum_ms),
		sum(latency_samples),
		sum(ttft_sum_ms),
		sum(ttft_samples),
		sum(stream_calls),
		sum(stream_output_tokens),
		sum(stream_reasoning_tokens),
		sum(stream_decode_ms_sum)
	from %s
	where %s
	group by bucket_ms, analytics_model, billing_model, pricing_model,
		context_threshold_tokens, service_tier, provider, failed
	order by bucket_ms asc, analytics_model asc`, TableName, whereClause)

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return WrappedRangeResult{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var row Row
		var failed int
		if err := rows.Scan(
			&row.BucketMS,
			&row.AnalyticsModel,
			&row.BillingModel,
			&row.PricingModel,
			&row.ContextThresholdTokens,
			&row.ServiceTier,
			&row.Provider,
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
			return WrappedRangeResult{}, err
		}
		row.Failed = failed != 0
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return WrappedRangeResult{}, err
	}
	return result, nil
}
