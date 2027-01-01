package usagecube

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	RollupName        = usageidentity.AnalyticsCubeRollupName
	SchemaVersion     = usageidentity.AnalyticsCubeSchemaVersion
	TableName         = "usage_analytics_hourly_cube_v1"
	StateTableName    = "usage_analytics_cube_state"
	hourMS            = int64(time.Hour / time.Millisecond)
	defaultBatchLimit = 1000
)

var (
	ErrUnsupportedSchema             = errors.New("unsupported usage analytics cube schema")
	ErrRetainedCubeHistoryIncomplete = errors.New("retained usage analytics cube history is incomplete")
)

type Repository interface {
	Advance(ctx context.Context, limit int) (CatchUpResult, error)
	CatchUp(ctx context.Context, limit int, nowMS int64) (CatchUpResult, error)
	Rebuild(ctx context.Context) error
	RecordFailure(ctx context.Context, cubeErr error, nowMS int64) error
	State(ctx context.Context) (State, error)
	QueryRange(ctx context.Context, filter Filter) (RangeResult, error)
	QueryRangeTx(ctx context.Context, tx *sql.Tx, filter Filter) (RangeResult, error)
	QueryWrappedHourlyTx(ctx context.Context, tx *sql.Tx, filter WrappedFilter, snapshot WrappedSnapshot) (WrappedRangeResult, error)
}

type State struct {
	RollupName               string
	SchemaVersion            int
	StructureRevision        string
	Status                   string
	BackfillLastEventID      int64
	CoverageEventID          int64
	TargetEventID            int64
	ProcessedEvents          int64
	MinBucketMS              sql.NullInt64
	MaxBucketMS              sql.NullInt64
	LastRunStartedAtMS       sql.NullInt64
	UpdatedAtMS              int64
	FinishedAtMS             sql.NullInt64
	LastError                string
	BaselineFloorEventID     int64
	PreCubeDeletedHistory    bool
	HistoricalBandingPartial bool
}

type CatchUpResult struct {
	Processed       int
	LastEventID     int64
	CoverageEventID int64
	TargetEventID   int64
	Pending         bool
	Rebuilt         bool
	ContinueSoon    bool
}

type Filter struct {
	FromMS            int64
	ToMS              int64
	AnalyticsModels   []string
	BillingModels     []string
	PricingModels     []string
	Providers         []string
	ServiceTiers      []string
	APIKeyHashes      []string
	AuthFileSnapshots []string
	IncludeFailed     bool
	FailedOnly        bool
	RowLimit          int // zero means unlimited
}

type Row struct {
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

type Coverage struct {
	MinBucketMS              sql.NullInt64
	MaxBucketMS              sql.NullInt64
	WatermarkEventID         int64
	TargetEventID            int64
	BaselineFloorEventID     int64
	PreCubeDeletedHistory    bool
	HistoricalBandingPartial bool
	StructureRevision        string
	Status                   string
	Ready                    bool
}

type RangeResult struct {
	Rows     []Row
	Coverage Coverage
}

type repository struct {
	db          *sql.DB
	catchUpGate chan struct{}
}

func New(db *sql.DB) Repository {
	return &repository{db: db, catchUpGate: make(chan struct{}, 1)}
}

func StructureRevisionFromPricing(pricingRevision string) string {
	return usageidentity.AnalyticsCubeStructureRevision(pricingRevision)
}

func StructureRevision(ctx context.Context, db usagepricing.RowQuerier) (string, error) {
	pricingRevision, err := usagepricing.StructureRevision(ctx, db)
	if err != nil {
		return "", err
	}
	return StructureRevisionFromPricing(pricingRevision), nil
}

func (r *repository) Advance(ctx context.Context, limit int) (CatchUpResult, error) {
	return r.CatchUp(ctx, limit, time.Now().UnixMilli())
}

func (r *repository) CatchUp(ctx context.Context, limit int, nowMS int64) (CatchUpResult, error) {
	if limit <= 0 {
		limit = defaultBatchLimit
	}
	if nowMS <= 0 {
		return CatchUpResult{}, errors.New("nowMS must be greater than 0")
	}
	if err := r.acquireCatchUp(ctx); err != nil {
		return CatchUpResult{}, err
	}
	defer r.releaseCatchUp()

	preResult, idle, err := r.catchUpReadOnlyPrecheck(ctx)
	if err != nil {
		return CatchUpResult{}, err
	}
	if idle {
		return preResult, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return CatchUpResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
		last_run_started_at_ms = ?
		where rollup_name = ?`, nowMS, RollupName); err != nil {
		return CatchUpResult{}, err
	}

	state, err := stateQuery(ctx, tx)
	if err != nil {
		return CatchUpResult{}, err
	}
	if state.SchemaVersion != SchemaVersion {
		return CatchUpResult{}, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedSchema, state.SchemaVersion, SchemaVersion)
	}
	revision, err := StructureRevision(ctx, tx)
	if err != nil {
		return CatchUpResult{}, err
	}
	rebuildMode := state.StructureRevision != revision || stateRequiresRebuild(state)
	rebuilt := stateRequiresRebuild(state) && state.CoverageEventID < state.TargetEventID

	if state.StructureRevision != revision {
		hasDeleted, err := hasDeletedArchivedRawEventsTx(ctx, tx)
		if err != nil {
			return CatchUpResult{}, err
		}
		latestID, err := latestEventID(ctx, tx)
		if err != nil {
			return CatchUpResult{}, err
		}
		if hasDeleted {
			maxDeletedID, err := maxDeletedArchivedRawEventIDTx(ctx, tx)
			if err != nil {
				return CatchUpResult{}, err
			}
			if state.StructureRevision == "" {
				// Upgraded database with pre-existing deleted raw archive rows:
				// record the deleted floor and advance live events forward instead
				// of wedging cube queries and future archive deletions.
				if _, err := tx.ExecContext(ctx, `delete from usage_analytics_hourly_cube_v1 where structure_revision = ?`, revision); err != nil {
					return CatchUpResult{}, err
				}
				targetID := max(latestID, maxDeletedID)
				initStatus := "ready"
				initBackfillID := maxDeletedID
				initCoverageID := maxDeletedID
				finishedAt := any(nowMS)
				if latestID > 0 {
					// Surviving live rows may have IDs below maxDeletedID (for
					// example after importing older events that were later
					// archived/deleted). Scan from id > 0 so no live row is
					// skipped while deleted gaps are skipped via the PK index.
					initStatus = "catching_up"
					initBackfillID = 0
					initCoverageID = 0
					finishedAt = nil
				}
				if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
					structure_revision = ?,
					status = ?,
					backfill_last_event_id = ?,
					coverage_event_id = ?,
					target_event_id = ?,
					processed_events = 0,
					min_bucket_ms = null,
					max_bucket_ms = null,
					baseline_floor_event_id = ?,
					historical_banding_partial = 0,
					last_run_started_at_ms = ?,
					updated_at_ms = ?,
					finished_at_ms = ?,
					last_error = null
					where rollup_name = ?`,
					revision, initStatus, initBackfillID, initCoverageID, targetID,
					maxDeletedID, nowMS, nowMS, finishedAt, RollupName,
				); err != nil {
					return CatchUpResult{}, err
				}
				state = State{
					RollupName:               RollupName,
					SchemaVersion:            SchemaVersion,
					StructureRevision:        revision,
					Status:                   initStatus,
					BackfillLastEventID:      initBackfillID,
					CoverageEventID:          initCoverageID,
					TargetEventID:            targetID,
					UpdatedAtMS:              nowMS,
					BaselineFloorEventID:     maxDeletedID,
					PreCubeDeletedHistory:    maxDeletedID > 0,
					HistoricalBandingPartial: false,
				}
				rebuildMode = false
				rebuilt = false
			} else {
				if state.Status == "clearing" || (state.Status == "rebuilding" && state.CoverageEventID < maxDeletedID) {
					return CatchUpResult{}, fmt.Errorf("%w: cannot migrate cube revision %q from %s state after raw archive deletion (stored=%q)", ErrRetainedCubeHistoryIncomplete, revision, state.Status, state.StructureRevision)
				}
				// Retained-safe revision migration: preserve already-aggregated cube
				// rows in-place under the new revision so boundary hours are never
				// double-counted or lost, and disclose partial historical banding.
				if _, err := tx.ExecContext(ctx, `delete from usage_analytics_hourly_cube_v1 where structure_revision = ?`, revision); err != nil {
					return CatchUpResult{}, err
				}
				if _, err := tx.ExecContext(ctx, `update usage_analytics_hourly_cube_v1
					set structure_revision = ?, updated_at_ms = ?
					where structure_revision = ?`, revision, nowMS, state.StructureRevision); err != nil {
					return CatchUpResult{}, err
				}
				targetID := max(state.TargetEventID, state.CoverageEventID, latestID)
				migratedStatus := "ready"
				finishedAt := any(nowMS)
				if targetID > state.CoverageEventID {
					migratedStatus = "catching_up"
					finishedAt = nil
				}
				if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
					structure_revision = ?,
					status = ?,
					target_event_id = ?,
					historical_banding_partial = 1,
					last_run_started_at_ms = ?,
					updated_at_ms = ?,
					finished_at_ms = ?,
					last_error = null
					where rollup_name = ?`,
					revision, migratedStatus, targetID, nowMS, nowMS, finishedAt, RollupName,
				); err != nil {
					return CatchUpResult{}, err
				}
				state.StructureRevision = revision
				state.Status = migratedStatus
				state.TargetEventID = targetID
				state.HistoricalBandingPartial = true
				state.LastError = ""
				state.UpdatedAtMS = nowMS
				rebuildMode = false
				rebuilt = false
			}
		} else {
			if err := resetForRevision(ctx, tx, revision, latestID, nowMS); err != nil {
				return CatchUpResult{}, err
			}
			state = State{
				RollupName:        RollupName,
				SchemaVersion:     SchemaVersion,
				StructureRevision: revision,
				Status:            "clearing",
				TargetEventID:     latestID,
				UpdatedAtMS:       nowMS,
			}
			rebuilt = true
		}
	}

	latestID, err := latestEventID(ctx, tx)
	if err != nil {
		return CatchUpResult{}, err
	}
	if rebuildMode && stateRequiresRebuild(state) && state.TargetEventID < latestID {
		state.TargetEventID = latestID
	}

	if state.Status == "clearing" {
		pending, err := clearRevisionRowsBatch(ctx, tx, revision, limit)
		if err != nil {
			return CatchUpResult{}, err
		}
		if pending {
			if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
				target_event_id = ?, updated_at_ms = ?
				where rollup_name = ? and structure_revision = ?`,
				state.TargetEventID, nowMS, RollupName, revision); err != nil {
				return CatchUpResult{}, err
			}
			if err := tx.Commit(); err != nil {
				return CatchUpResult{}, err
			}
			return CatchUpResult{
				TargetEventID: state.TargetEventID,
				Pending:       true,
				Rebuilt:       true,
				ContinueSoon:  true,
			}, nil
		}
		if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
			status = 'rebuilding', target_event_id = ?, updated_at_ms = ?, last_error = null
			where rollup_name = ? and structure_revision = ?`,
			state.TargetEventID, nowMS, RollupName, revision); err != nil {
			return CatchUpResult{}, err
		}
		state.Status = "rebuilding"
	}

	targetEventID := max(state.TargetEventID, state.CoverageEventID)
	if !rebuilt && state.CoverageEventID >= targetEventID && latestID > state.CoverageEventID {
		targetEventID = latestID
		if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
			status = 'catching_up', target_event_id = ?, finished_at_ms = null
			where rollup_name = ? and structure_revision = ?`, targetEventID, RollupName, revision); err != nil {
			return CatchUpResult{}, err
		}
	}

	ids, err := liveEventIDsThrough(ctx, tx, state.BackfillLastEventID, targetEventID, limit)
	if err != nil {
		return CatchUpResult{}, err
	}
	if len(ids) == 0 {
		coverageEventID := max(state.CoverageEventID, targetEventID)
		pending := latestID > coverageEventID
		status := "ready"
		finishedAt := any(nowMS)
		if pending {
			status = "catching_up"
			finishedAt = nil
		}
		if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
			status = ?,
			backfill_last_event_id = ?,
			coverage_event_id = ?,
			target_event_id = ?,
			last_run_started_at_ms = ?,
			updated_at_ms = ?,
			finished_at_ms = ?,
			last_error = null
			where rollup_name = ? and structure_revision = ?`,
			status, coverageEventID, coverageEventID, targetEventID,
			nowMS, nowMS, finishedAt, RollupName, revision,
		); err != nil {
			return CatchUpResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return CatchUpResult{}, err
		}
		return CatchUpResult{
			LastEventID:     coverageEventID,
			CoverageEventID: coverageEventID,
			TargetEventID:   targetEventID,
			Pending:         pending,
			Rebuilt:         rebuilt,
		}, nil
	}

	afterID := state.BackfillLastEventID
	lastEventID := ids[len(ids)-1]
	if err := upsertCubeBatch(ctx, tx, revision, afterID, lastEventID, nowMS); err != nil {
		return CatchUpResult{}, err
	}
	minBucket, maxBucket, err := batchBucketRange(ctx, tx, afterID, lastEventID)
	if err != nil {
		return CatchUpResult{}, err
	}

	pending := lastEventID < targetEventID || latestID > lastEventID
	status := "ready"
	if lastEventID < targetEventID && rebuilt {
		status = "rebuilding"
	} else if pending {
		status = "catching_up"
	}

	if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
		status = ?,
		backfill_last_event_id = ?,
		coverage_event_id = ?,
		target_event_id = ?,
		processed_events = processed_events + ?,
		min_bucket_ms = case
			when ? is null then min_bucket_ms
			when min_bucket_ms is null then ?
			else min(min_bucket_ms, ?)
		end,
		max_bucket_ms = case
			when ? is null then max_bucket_ms
			when max_bucket_ms is null then ?
			else max(max_bucket_ms, ?)
		end,
		last_run_started_at_ms = ?,
		updated_at_ms = ?,
		finished_at_ms = case when ? then null else ? end,
		last_error = null
		where rollup_name = ? and structure_revision = ?`,
		status,
		lastEventID,
		lastEventID,
		targetEventID,
		len(ids),
		nullInt64(minBucket), nullInt64(minBucket), nullInt64(minBucket),
		nullInt64(maxBucket), nullInt64(maxBucket), nullInt64(maxBucket),
		nowMS,
		nowMS,
		pending,
		nowMS,
		RollupName,
		revision,
	); err != nil {
		return CatchUpResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return CatchUpResult{}, err
	}
	return CatchUpResult{
		Processed:       len(ids),
		LastEventID:     lastEventID,
		CoverageEventID: lastEventID,
		TargetEventID:   targetEventID,
		Pending:         pending,
		Rebuilt:         rebuilt,
	}, nil
}

func (r *repository) Rebuild(ctx context.Context) error {
	if err := r.acquireCatchUp(ctx); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		r.releaseCatchUp()
		return err
	}
	nowMS := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
		last_run_started_at_ms = ?
		where rollup_name = ?`, nowMS, RollupName); err != nil {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return err
	}
	hasDeleted, err := hasDeletedArchivedRawEventsTx(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return err
	}
	if hasDeleted {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return fmt.Errorf("%w: cannot rebuild cube after raw archive deletion", ErrRetainedCubeHistoryIncomplete)
	}
	revision, err := StructureRevision(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return err
	}
	latestID, err := latestEventID(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return err
	}
	if err := resetForRevision(ctx, tx, revision, latestID, nowMS); err != nil {
		_ = tx.Rollback()
		r.releaseCatchUp()
		return err
	}
	if err := tx.Commit(); err != nil {
		r.releaseCatchUp()
		return err
	}
	r.releaseCatchUp()

	for {
		result, err := r.CatchUp(ctx, defaultBatchLimit, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		if !result.Pending && !result.ContinueSoon {
			return nil
		}
	}
}

func (r *repository) RecordFailure(ctx context.Context, cubeErr error, nowMS int64) error {
	if cubeErr == nil || nowMS <= 0 {
		return nil
	}
	if sqliteutil.IsBusyError(cubeErr) {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `update usage_analytics_cube_state set
		status = case
			when status in ('clearing', 'rebuilding') then status
			when status = 'pending' and target_event_id > coverage_event_id then status
			else 'failed'
		end,
		updated_at_ms = ?, finished_at_ms = ?, last_error = ?
		where rollup_name = ?`, nowMS, nowMS, cubeErr.Error(), RollupName)
	return err
}

func (r *repository) State(ctx context.Context) (State, error) {
	return stateQuery(ctx, r.db)
}

func (r *repository) QueryRange(ctx context.Context, filter Filter) (RangeResult, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RangeResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return r.QueryRangeTx(ctx, tx, filter)
}

func (r *repository) QueryRangeTx(ctx context.Context, tx *sql.Tx, filter Filter) (RangeResult, error) {
	state, err := stateQuery(ctx, tx)
	if err != nil {
		return RangeResult{}, err
	}
	expectedRevision, err := StructureRevision(ctx, tx)
	if err != nil {
		return RangeResult{}, err
	}
	latestLiveID, err := latestEventID(ctx, tx)
	if err != nil {
		return RangeResult{}, err
	}
	targetEventID := max(state.TargetEventID, latestLiveID)
	ready := state.SchemaVersion == SchemaVersion &&
		state.StructureRevision == expectedRevision &&
		state.Status == "ready" &&
		state.LastError == "" &&
		state.CoverageEventID >= targetEventID

	result := RangeResult{
		Rows: []Row{},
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
			Ready:                    ready,
		},
	}
	if state.StructureRevision == "" ||
		state.StructureRevision != expectedRevision ||
		state.SchemaVersion != SchemaVersion ||
		state.Status == "clearing" ||
		state.Status == "rebuilding" {
		return result, nil
	}
	if filter.ToMS > 0 && filter.FromMS >= filter.ToMS {
		return result, nil
	}

	conditions := []string{"structure_revision = ?"}
	args := []any{state.StructureRevision}
	if filter.FromMS > 0 {
		conditions = append(conditions, "bucket_ms >= ?")
		args = append(args, floorHourMS(filter.FromMS))
	}
	if filter.ToMS > 0 {
		conditions = append(conditions, "bucket_ms < ?")
		args = append(args, ceilHourMS(filter.ToMS))
	}
	conditions, args = appendInCondition(conditions, args, "analytics_model", normalizeValues(filter.AnalyticsModels))
	conditions, args = appendInCondition(conditions, args, "billing_model", normalizeValues(filter.BillingModels))
	conditions, args = appendInCondition(conditions, args, "pricing_model", normalizeValues(filter.PricingModels))
	conditions, args = appendInCondition(conditions, args, usageevent.NormalizedProviderCaseSQL("provider"), usageevent.NormalizeProviderFilterValues(filter.Providers))
	conditions, args = appendInCondition(conditions, args, "service_tier", normalizeValues(filter.ServiceTiers))
	conditions, args = appendInCondition(conditions, args, "api_key_hash", normalizeValues(filter.APIKeyHashes))
	conditions, args = appendInCondition(conditions, args, "auth_file_snapshot", normalizeValues(filter.AuthFileSnapshots))
	if !filter.IncludeFailed {
		conditions = append(conditions, "failed = 0")
	}
	if filter.FailedOnly {
		conditions = append(conditions, "failed = 1")
	}
	query := fmt.Sprintf(`select
		bucket_ms,
		analytics_model,
		billing_model,
		pricing_model,
		context_threshold_tokens,
		service_tier,
		provider,
		api_key_hash,
		auth_file_snapshot,
		failed,
		calls,
		input_tokens,
		output_tokens,
		reasoning_tokens,
		cached_tokens,
		cache_read_tokens,
		cache_creation_tokens,
		normalized_uncached_input_tokens,
		normalized_total_input_tokens,
		normalized_cache_read_tokens,
		normalized_cache_creation_tokens,
		long_input_tokens,
		long_output_tokens,
		long_cached_tokens,
		long_cache_read_tokens,
		long_cache_creation_tokens,
		total_tokens,
		latency_sum_ms,
		latency_samples,
		ttft_sum_ms,
		ttft_samples,
		stream_calls,
		stream_output_tokens,
		stream_reasoning_tokens,
		stream_decode_ms_sum
	from %s
	where %s
	order by bucket_ms, analytics_model, billing_model, pricing_model,
		context_threshold_tokens, service_tier, provider, api_key_hash, auth_file_snapshot, failed`,
		TableName, strings.Join(conditions, " and "))
	if filter.RowLimit > 0 {
		query += " limit ?"
		args = append(args, filter.RowLimit)
	}

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return RangeResult{}, err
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
			return RangeResult{}, err
		}
		row.Failed = failed != 0
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return RangeResult{}, err
	}
	return result, nil
}

func (r *repository) catchUpReadOnlyPrecheck(ctx context.Context) (CatchUpResult, bool, error) {
	readTx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CatchUpResult{}, false, err
	}
	defer func() { _ = readTx.Rollback() }()

	state, err := stateQuery(ctx, readTx)
	if err != nil {
		return CatchUpResult{}, false, err
	}
	if state.SchemaVersion != SchemaVersion {
		return CatchUpResult{}, false, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedSchema, state.SchemaVersion, SchemaVersion)
	}
	revision, err := StructureRevision(ctx, readTx)
	if err != nil {
		return CatchUpResult{}, false, err
	}
	latestLiveID, err := latestEventID(ctx, readTx)
	if err != nil {
		return CatchUpResult{}, false, err
	}
	if state.Status == "ready" &&
		state.StructureRevision == revision &&
		state.LastError == "" &&
		state.TargetEventID <= state.CoverageEventID &&
		latestLiveID <= state.CoverageEventID {
		return CatchUpResult{
			LastEventID:     state.CoverageEventID,
			CoverageEventID: state.CoverageEventID,
			TargetEventID:   state.CoverageEventID,
		}, true, nil
	}
	return CatchUpResult{}, false, nil
}

func stateRequiresRebuild(state State) bool {
	if state.Status == "clearing" || state.Status == "rebuilding" || state.Status == "pending" {
		return true
	}
	return state.Status == "failed" && (state.CoverageEventID == 0 || state.TargetEventID == 0 || state.CoverageEventID < state.TargetEventID)
}

func resetForRevision(ctx context.Context, tx *sql.Tx, revision string, latestID, nowMS int64) error {
	_, err := tx.ExecContext(ctx, `update usage_analytics_cube_state set
		structure_revision = ?,
		status = 'clearing',
		backfill_last_event_id = 0,
		coverage_event_id = 0,
		target_event_id = ?,
		processed_events = 0,
		baseline_floor_event_id = 0,
		historical_banding_partial = 0,
		min_bucket_ms = null,
		max_bucket_ms = null,
		last_run_started_at_ms = ?,
		updated_at_ms = ?,
		finished_at_ms = null,
		last_error = null
		where rollup_name = ?`, revision, latestID, nowMS, nowMS, RollupName)
	return err
}

func clearRevisionRowsBatch(ctx context.Context, tx *sql.Tx, revision string, limit int) (bool, error) {
	if limit > 0 {
		if _, err := tx.ExecContext(ctx, `delete from usage_analytics_hourly_cube_v1 where rowid in (
			select rowid from usage_analytics_hourly_cube_v1 where structure_revision = ? limit ?
		)`, revision, limit); err != nil {
			return false, fmt.Errorf("clear analytics cube revision rows: %w", err)
		}
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `select exists(
		select 1 from usage_analytics_hourly_cube_v1 where structure_revision = ? limit 1
	)`, revision).Scan(&pending); err != nil {
		return false, fmt.Errorf("inspect remaining analytics cube revision rows: %w", err)
	}
	return pending != 0, nil
}

func upsertCubeBatch(ctx context.Context, tx *sql.Tx, revision string, afterID, throughID, nowMS int64) error {
	requestedModelExpr := usageidentity.SQLEffectiveRequestedModelExpression("e.model", "e.requested_model")
	analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("e.model", "e.requested_model")
	reasoningSeparateExpr := usage.SQLReasoningTokensSeparateFromOutputExpression(
		"e.resolved_model", requestedModelExpr, analyticsModelExpr,
		"e.executor_type", "e.provider", "e.auth_provider_snapshot", "e.auth_type",
	)
	query := fmt.Sprintf(`with base_events as (
		select
			e.*,
			%s as requested_model_value,
			%s as analytics_model_value,
			coalesce(nullif(e.resolved_model, ''), %s) as billing_model_value,
			coalesce(e.normalized_uncached_input_tokens, e.input_tokens, 0) as normalized_uncached_input_value,
			coalesce(e.normalized_total_input_tokens, e.input_tokens, 0) as normalized_total_input_value,
			coalesce(e.normalized_cache_read_tokens, e.cache_read_tokens, 0) as normalized_cache_read_value,
			coalesce(e.normalized_cache_creation_tokens, e.cache_creation_tokens, 0) as normalized_cache_creation_value,
			max(
				max(coalesce(e.cached_tokens, 0), coalesce(e.cache_tokens, 0)) -
				max(coalesce(e.cache_read_tokens, 0), 0) -
				max(coalesce(e.cache_creation_tokens, 0), 0),
				0
			) as compatible_cached_tokens_value,
			%s as reasoning_separate_value
		from usage_events e
		where e.id > ? and e.id <= ?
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
	insert into usage_analytics_hourly_cube_v1 (
		structure_revision,
		bucket_ms,
		analytics_model,
		billing_model,
		pricing_model,
		context_threshold_tokens,
		service_tier,
		provider,
		api_key_hash,
		auth_file_snapshot,
		failed,
		calls,
		input_tokens,
		output_tokens,
		reasoning_tokens,
		cached_tokens,
		cache_read_tokens,
		cache_creation_tokens,
		normalized_uncached_input_tokens,
		normalized_total_input_tokens,
		normalized_cache_read_tokens,
		normalized_cache_creation_tokens,
		long_input_tokens,
		long_output_tokens,
		long_cached_tokens,
		long_cache_read_tokens,
		long_cache_creation_tokens,
		total_tokens,
		latency_sum_ms,
		latency_samples,
		ttft_sum_ms,
		ttft_samples,
		stream_calls,
		stream_output_tokens,
		stream_reasoning_tokens,
		stream_decode_ms_sum,
		updated_at_ms
	)
	select
		?,
		timestamp_ms - (timestamp_ms %% %d),
		analytics_model_value,
		billing_model_value,
		pricing_model_value,
		context_threshold_tokens_value,
		coalesce(service_tier, ''),
		lower(trim(coalesce(nullif(trim(auth_provider_snapshot), ''), provider, ''))),
		coalesce(api_key_hash, ''),
		coalesce(auth_file_snapshot, ''),
		case when failed != 0 then 1 else 0 end,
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
		coalesce(sum(case when coalesce(stream, 0) = 1 and ttft_ms is not null and ttft_ms > 0 and latency_ms is not null and latency_ms > ttft_ms and stream_eff_output_value > 0 then latency_ms - ttft_ms else 0 end), 0),
		?
	from banded_events
	group by 2, 3, 4, 5, 6, 7, 8, 9, 10, 11
	on conflict(
		structure_revision, bucket_ms, analytics_model, billing_model, pricing_model,
		context_threshold_tokens, service_tier, provider, api_key_hash, auth_file_snapshot, failed
	) do update set
		calls = usage_analytics_hourly_cube_v1.calls + excluded.calls,
		input_tokens = usage_analytics_hourly_cube_v1.input_tokens + excluded.input_tokens,
		output_tokens = usage_analytics_hourly_cube_v1.output_tokens + excluded.output_tokens,
		reasoning_tokens = usage_analytics_hourly_cube_v1.reasoning_tokens + excluded.reasoning_tokens,
		cached_tokens = usage_analytics_hourly_cube_v1.cached_tokens + excluded.cached_tokens,
		cache_read_tokens = usage_analytics_hourly_cube_v1.cache_read_tokens + excluded.cache_read_tokens,
		cache_creation_tokens = usage_analytics_hourly_cube_v1.cache_creation_tokens + excluded.cache_creation_tokens,
		normalized_uncached_input_tokens = usage_analytics_hourly_cube_v1.normalized_uncached_input_tokens + excluded.normalized_uncached_input_tokens,
		normalized_total_input_tokens = usage_analytics_hourly_cube_v1.normalized_total_input_tokens + excluded.normalized_total_input_tokens,
		normalized_cache_read_tokens = usage_analytics_hourly_cube_v1.normalized_cache_read_tokens + excluded.normalized_cache_read_tokens,
		normalized_cache_creation_tokens = usage_analytics_hourly_cube_v1.normalized_cache_creation_tokens + excluded.normalized_cache_creation_tokens,
		long_input_tokens = usage_analytics_hourly_cube_v1.long_input_tokens + excluded.long_input_tokens,
		long_output_tokens = usage_analytics_hourly_cube_v1.long_output_tokens + excluded.long_output_tokens,
		long_cached_tokens = usage_analytics_hourly_cube_v1.long_cached_tokens + excluded.long_cached_tokens,
		long_cache_read_tokens = usage_analytics_hourly_cube_v1.long_cache_read_tokens + excluded.long_cache_read_tokens,
		long_cache_creation_tokens = usage_analytics_hourly_cube_v1.long_cache_creation_tokens + excluded.long_cache_creation_tokens,
		total_tokens = usage_analytics_hourly_cube_v1.total_tokens + excluded.total_tokens,
		latency_sum_ms = usage_analytics_hourly_cube_v1.latency_sum_ms + excluded.latency_sum_ms,
		latency_samples = usage_analytics_hourly_cube_v1.latency_samples + excluded.latency_samples,
		ttft_sum_ms = usage_analytics_hourly_cube_v1.ttft_sum_ms + excluded.ttft_sum_ms,
		ttft_samples = usage_analytics_hourly_cube_v1.ttft_samples + excluded.ttft_samples,
		stream_calls = usage_analytics_hourly_cube_v1.stream_calls + excluded.stream_calls,
		stream_output_tokens = usage_analytics_hourly_cube_v1.stream_output_tokens + excluded.stream_output_tokens,
		stream_reasoning_tokens = usage_analytics_hourly_cube_v1.stream_reasoning_tokens + excluded.stream_reasoning_tokens,
		stream_decode_ms_sum = usage_analytics_hourly_cube_v1.stream_decode_ms_sum + excluded.stream_decode_ms_sum,
		updated_at_ms = excluded.updated_at_ms`,
		requestedModelExpr,
		analyticsModelExpr,
		analyticsModelExpr,
		reasoningSeparateExpr,
		model.ModelPriceBaseContextThreshold,
		hourMS,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
		usage.LongContextInputTokenThreshold,
	)
	_, err := tx.ExecContext(ctx, query, afterID, throughID, revision, nowMS)
	return err
}

func hasDeletedArchivedRawEventsTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	var hasDeleted bool
	err := tx.QueryRowContext(ctx, `with recursive runs(run_id) as (
		select min(run_id) from usage_archive_event_refs
		union all
		select (select min(run_id) from usage_archive_event_refs where run_id > runs.run_id)
		from runs
		where run_id is not null
	)
	select exists (
		select 1 from runs
		where run_id is not null
			and exists (
				select 1 from usage_archive_event_refs archived
				where archived.run_id = runs.run_id
					and archived.raw_deleted_at_ms is not null
			)
	)`).Scan(&hasDeleted)
	return hasDeleted, err
}

func maxDeletedArchivedRawEventIDTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	var maxID int64
	err := tx.QueryRowContext(ctx, `with recursive runs(run_id) as (
		select min(run_id) from usage_archive_event_refs
		union all
		select (select min(run_id) from usage_archive_event_refs where run_id > runs.run_id)
		from runs
		where run_id is not null
	)
	select coalesce(max((
		select archived.raw_event_id
		from usage_archive_event_refs archived
		where archived.run_id = runs.run_id
			and archived.raw_deleted_at_ms is not null
		order by archived.raw_event_id desc
		limit 1
	)), 0)
	from runs
	where run_id is not null`).Scan(&maxID)
	return maxID, err
}

type stateQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func stateQuery(ctx context.Context, db stateQuerier) (State, error) {
	var state State
	var lastError sql.NullString
	var historicalBandingPartial int
	err := db.QueryRowContext(ctx, `select
		rollup_name, schema_version, structure_revision, status,
		backfill_last_event_id, coverage_event_id, target_event_id,
		processed_events, min_bucket_ms, max_bucket_ms,
		last_run_started_at_ms, updated_at_ms, finished_at_ms, last_error,
		baseline_floor_event_id, historical_banding_partial
		from usage_analytics_cube_state where rollup_name = ?`, RollupName).Scan(
		&state.RollupName,
		&state.SchemaVersion,
		&state.StructureRevision,
		&state.Status,
		&state.BackfillLastEventID,
		&state.CoverageEventID,
		&state.TargetEventID,
		&state.ProcessedEvents,
		&state.MinBucketMS,
		&state.MaxBucketMS,
		&state.LastRunStartedAtMS,
		&state.UpdatedAtMS,
		&state.FinishedAtMS,
		&lastError,
		&state.BaselineFloorEventID,
		&historicalBandingPartial,
	)
	if err != nil {
		return State{}, err
	}
	state.LastError = lastError.String
	state.PreCubeDeletedHistory = state.BaselineFloorEventID > 0
	state.HistoricalBandingPartial = historicalBandingPartial != 0
	return state, nil
}

func latestEventID(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, `select coalesce(max(id), 0) from usage_events`).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

func liveEventIDsThrough(ctx context.Context, tx *sql.Tx, lastEventID, targetEventID int64, limit int) ([]int64, error) {
	if targetEventID <= lastEventID || limit <= 0 {
		return []int64{}, nil
	}
	rows, err := tx.QueryContext(ctx,
		`select id from usage_events where id > ? and id <= ? order by id limit ?`,
		lastEventID, targetEventID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func batchBucketRange(ctx context.Context, tx *sql.Tx, afterID, throughID int64) (sql.NullInt64, sql.NullInt64, error) {
	var minBucket, maxBucket sql.NullInt64
	err := tx.QueryRowContext(ctx, fmt.Sprintf(`select
		min(timestamp_ms - (timestamp_ms %% %d)),
		max(timestamp_ms - (timestamp_ms %% %d))
		from usage_events where id > ? and id <= ?`, hourMS, hourMS), afterID, throughID).Scan(&minBucket, &maxBucket)
	return minBucket, maxBucket, err
}

func appendInCondition(conditions []string, args []any, column string, values []string) ([]string, []any) {
	if len(values) == 0 {
		return conditions, args
	}
	placeholders := make([]string, len(values))
	for i, value := range values {
		placeholders[i] = "?"
		args = append(args, value)
	}
	conditions = append(conditions, fmt.Sprintf("%s in (%s)", column, strings.Join(placeholders, ",")))
	return conditions, args
}

func normalizeValues(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func floorHourMS(value int64) int64 {
	return value - value%hourMS
}

func ceilHourMS(value int64) int64 {
	if value%hourMS == 0 {
		return value
	}
	return value - value%hourMS + hourMS
}

func nullInt64(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return value.Int64
}

func (r *repository) acquireCatchUp(ctx context.Context) error {
	select {
	case r.catchUpGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *repository) releaseCatchUp() {
	<-r.catchUpGate
}
