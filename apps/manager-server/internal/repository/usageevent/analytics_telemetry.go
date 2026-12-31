package usageevent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

const (
	TelemetryDimModel      = "model"
	TelemetryDimProvider   = "provider"
	TelemetryDimCredential = "credential"
)

// TelemetryEventRow carries only the columns required for streaming telemetry
// aggregation. Raw fail_body and payload fields are intentionally never queried.
type TelemetryEventRow struct {
	TimestampMS          int64
	AnalyticsModel       string
	RequestedModel       string
	ResolvedModel        string
	ResponseModel        string
	Provider             string
	RawProvider          string
	AuthProviderSnapshot string
	ExecutorType         string
	AuthType             string
	Credential           string
	OutputTokens         int64
	ReasoningTokens      int64
	Stream               bool
	LatencyMS            int64
	TTFTMS               int64
	Failed               bool
	FailStatusCode       int64
	FailCode             string
	FailSummary          string
}

// TelemetryDimensionBucketRow carries hourly call counts per dimension key for
// previous-window mover baselines.
type TelemetryDimensionBucketRow struct {
	BucketMS int64
	Key      string
	Calls    int64
}

// StreamTelemetryEventsTx streams matching usage_events rows one at a time
// inside tx without buffering full event rows in Go memory.
func StreamTelemetryEventsTx(
	ctx context.Context,
	tx *sql.Tx,
	filter AnalyticsFilter,
	visit func(TelemetryEventRow) error,
) error {
	where, whereArgs := analyticsWhere(filter)
	analyticsModelExpr := usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")
	requestedModelExpr := usageidentity.SQLEffectiveRequestedModelExpression("model", "requested_model")

	query := fmt.Sprintf(`select
		timestamp_ms,
		%s,
		%s,
		coalesce(resolved_model, ''),
		coalesce(response_model, ''),
		lower(trim(coalesce(nullif(trim(auth_provider_snapshot), ''), provider, ''))),
		coalesce(provider, ''),
		coalesce(auth_provider_snapshot, ''),
		coalesce(executor_type, ''),
		coalesce(auth_type, ''),
		%s,
		coalesce(output_tokens, 0),
		coalesce(reasoning_tokens, 0),
		coalesce(stream, 0),
		latency_ms,
		ttft_ms,
		case when failed != 0 then 1 else 0 end,
		fail_status_code,
		coalesce(fail_code, ''),
		coalesce(fail_summary, '')
	from usage_events
	%s
	order by timestamp_ms asc, id asc`,
		analyticsModelExpr,
		requestedModelExpr,
		credentialIDExpr,
		where,
	)

	rows, err := tx.QueryContext(ctx, query, whereArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()

	var (
		ev             TelemetryEventRow
		streamFlag     int
		failedFlag     int
		latencyMS      sql.NullInt64
		ttftMS         sql.NullInt64
		failStatusCode sql.NullInt64
	)
	for rows.Next() {
		ev = TelemetryEventRow{}
		latencyMS = sql.NullInt64{}
		ttftMS = sql.NullInt64{}
		failStatusCode = sql.NullInt64{}
		if err := rows.Scan(
			&ev.TimestampMS,
			&ev.AnalyticsModel,
			&ev.RequestedModel,
			&ev.ResolvedModel,
			&ev.ResponseModel,
			&ev.Provider,
			&ev.RawProvider,
			&ev.AuthProviderSnapshot,
			&ev.ExecutorType,
			&ev.AuthType,
			&ev.Credential,
			&ev.OutputTokens,
			&ev.ReasoningTokens,
			&streamFlag,
			&latencyMS,
			&ttftMS,
			&failedFlag,
			&failStatusCode,
			&ev.FailCode,
			&ev.FailSummary,
		); err != nil {
			return err
		}
		ev.Stream = streamFlag != 0
		ev.Failed = failedFlag != 0
		if latencyMS.Valid {
			ev.LatencyMS = latencyMS.Int64
		}
		if ttftMS.Valid {
			ev.TTFTMS = ttftMS.Int64
		}
		if failStatusCode.Valid {
			ev.FailStatusCode = failStatusCode.Int64
		}
		if err := visit(ev); err != nil {
			return err
		}
	}
	return rows.Err()
}

// QueryTelemetryDimensionBucketsTx loads hourly call counts grouped by the
// selected dimension inside tx. When useCubeIfReady is true and the hourly cube
// is ready for the current revision and hour-aligned window (and dimension is
// not credential), it reads from usage_analytics_hourly_cube_v1; otherwise it
// groups directly over usage_events.
func QueryTelemetryDimensionBucketsTx(
	ctx context.Context,
	tx *sql.Tx,
	filter AnalyticsFilter,
	dimension string,
	useCubeIfReady bool,
) ([]TelemetryDimensionBucketRow, string, error) {
	return QueryTelemetryDimensionBucketsWithBucketTx(ctx, tx, filter, dimension, useCubeIfReady, analyticsCubeHourMS)
}

// QueryTelemetryDimensionBucketsWithBucketTx behaves like
// QueryTelemetryDimensionBucketsTx while letting callers pre-bucket raw queries
// on sub-hour boundaries (e.g. 15 minutes for fractional-hour timezones).
func QueryTelemetryDimensionBucketsWithBucketTx(
	ctx context.Context,
	tx *sql.Tx,
	filter AnalyticsFilter,
	dimension string,
	useCubeIfReady bool,
	rawBucketMS int64,
) ([]TelemetryDimensionBucketRow, string, error) {
	if rawBucketMS <= 0 {
		rawBucketMS = analyticsCubeHourMS
	}
	if useCubeIfReady &&
		len(filter.CredentialScopes) == 0 &&
		rawBucketMS == analyticsCubeHourMS &&
		dimension != TelemetryDimCredential &&
		filter.FromMS%analyticsCubeHourMS == 0 &&
		filter.ToMS%analyticsCubeHourMS == 0 {
		revision, ready, err := readyAnalyticsCubeRevisionTx(ctx, tx)
		if err != nil {
			return nil, "", err
		}
		if ready {
			rows, err := queryCubeDimensionBucketsTx(ctx, tx, revision, filter, dimension)
			if err != nil {
				return nil, "", err
			}
			return rows, "cube", nil
		}
	}

	rows, err := queryRawDimensionBucketsTx(ctx, tx, filter, dimension, rawBucketMS)
	if err != nil {
		return nil, "", err
	}
	return rows, "raw", nil
}

func readyAnalyticsCubeRevisionTx(ctx context.Context, tx *sql.Tx) (string, bool, error) {
	var (
		schemaVersion     int
		structureRevision string
		status            string
		coverageEventID   int64
		targetEventID     int64
		lastError         sql.NullString
	)
	err := tx.QueryRowContext(ctx, `select
		schema_version, structure_revision, status, coverage_event_id, target_event_id, last_error
		from usage_analytics_cube_state where rollup_name = ?`,
		usageidentity.AnalyticsCubeRollupName,
	).Scan(
		&schemaVersion,
		&structureRevision,
		&status,
		&coverageEventID,
		&targetEventID,
		&lastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if schemaVersion != usageidentity.AnalyticsCubeSchemaVersion ||
		status != "ready" ||
		lastError.String != "" ||
		structureRevision == "" {
		return "", false, nil
	}
	pricingRevision, err := usagepricing.StructureRevision(ctx, tx)
	if err != nil {
		return "", false, err
	}
	expectedRevision := usageidentity.AnalyticsCubeStructureRevision(pricingRevision)
	if structureRevision != expectedRevision {
		return "", false, nil
	}
	var latestLiveID int64
	if err := tx.QueryRowContext(ctx, `select coalesce(max(id), 0) from usage_events`).Scan(&latestLiveID); err != nil {
		return "", false, err
	}
	if coverageEventID < max(targetEventID, latestLiveID) {
		return "", false, nil
	}
	return structureRevision, true, nil
}

func queryCubeDimensionBucketsTx(
	ctx context.Context,
	tx *sql.Tx,
	revision string,
	filter AnalyticsFilter,
	dimension string,
) ([]TelemetryDimensionBucketRow, error) {
	dimCol := "analytics_model"
	if dimension == TelemetryDimProvider {
		dimCol = NormalizedProviderCaseSQL("provider")
	}

	conditions := []string{
		"structure_revision = ?",
		"bucket_ms >= ?",
		"bucket_ms < ?",
	}
	args := []any{revision, filter.FromMS, filter.ToMS}

	addIn := func(expr string, values []string) {
		if len(values) == 0 {
			return
		}
		conditions = append(conditions, fmt.Sprintf("%s in (select value from json_each(?))", expr))
		args = append(args, encodeJSONFilterValues(values))
	}
	addIn("analytics_model", normalizeModelFilterValues(filter.Models))
	addIn(NormalizedProviderCaseSQL("provider"), NormalizeProviderFilterValues(filter.Providers))
	addIn("api_key_hash", normalizeFilterValues(filter.APIKeyHashes))
	addIn("auth_file_snapshot", normalizeFilterValues(filter.AuthFiles))
	if !filter.IncludeFailed {
		conditions = append(conditions, "failed = 0")
	}
	if filter.FailedOnly {
		conditions = append(conditions, "failed = 1")
	}

	query := fmt.Sprintf(`select bucket_ms, %s as dim_key, coalesce(sum(calls), 0)
		from usage_analytics_hourly_cube_v1
		where %s
		group by 1, 2
		order by 1, 2`, dimCol, strings.Join(conditions, " and "))

	return scanTelemetryDimensionBuckets(ctx, tx, query, args, filter.AggregateRowLimit)
}

func queryRawDimensionBucketsTx(
	ctx context.Context,
	tx *sql.Tx,
	filter AnalyticsFilter,
	dimension string,
	bucketMS int64,
) ([]TelemetryDimensionBucketRow, error) {
	if bucketMS <= 0 {
		bucketMS = analyticsCubeHourMS
	}
	var dimExpr string
	switch dimension {
	case TelemetryDimProvider:
		dimExpr = NormalizedEventProviderSQL("")
	case TelemetryDimCredential:
		dimExpr = credentialIDExpr
	default:
		dimExpr = usageidentity.SQLRequestAnalyticsModelExpression("model", "requested_model")
	}
	where, whereArgs := analyticsWhere(filter)
	query := fmt.Sprintf(`select
		timestamp_ms - (timestamp_ms %% %d) as bucket_ms,
		%s as dim_key,
		count(*)
		from usage_events
		%s
		group by 1, 2
		order by 1, 2`, bucketMS, dimExpr, where)

	return scanTelemetryDimensionBuckets(ctx, tx, query, whereArgs, filter.AggregateRowLimit)
}

func scanTelemetryDimensionBuckets(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	rowLimit int,
) ([]TelemetryDimensionBucketRow, error) {
	if rowLimit > 0 {
		query += " limit ?"
		args = append(args, rowLimit)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]TelemetryDimensionBucketRow, 0)
	for rows.Next() {
		var row TelemetryDimensionBucketRow
		if err := rows.Scan(&row.BucketMS, &row.Key, &row.Calls); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
