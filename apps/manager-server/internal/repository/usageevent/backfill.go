package usageevent

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageprojection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const (
	defaultResponseMetadataBackfillBatch = 1000
	defaultClassificationBackfillBatch   = 1000
	ClassificationBackfillCheckpointName = "event_classification_v1"
	ClassificationVersionSettingKey      = "usage_event_classification_version"
)

type ClassificationBackfillResult struct {
	Scanned     int
	Updated     int
	LastEventID int64
	Pending     bool
}

type responseMetadataBackfillRow struct {
	ID                   int64
	TimestampMS          int64
	RawJSON              string
	ResponseMetadataJSON string
}

type responseMetadataBackfillUpdate struct {
	ID                   int64
	PreviousMetadataJSON string
	Derived              usage.ResponseHeaderDerived
}

const responseMetadataBackfillSelect = `with candidates as (
	select
		id,
		timestamp_ms,
		coalesce(raw_json, '') as raw_json,
		coalesce(response_metadata_json, '') as response_metadata_json,
		response_metadata_json is null as response_metadata_missing,
		case when json_valid(response_metadata_json) then response_metadata_json else '{}' end as metadata_json,
		replace(lower(trim(coalesce(provider, ''))), '_', '-') as provider_identity,
		replace(lower(trim(coalesce(auth_provider_snapshot, ''))), '_', '-') as auth_provider_identity,
		replace(replace(replace(lower(trim(coalesce(executor_type, ''))), '-', ''), '_', ''), ' ', '') as executor_identity
	from usage_events
	where id > ? and raw_json is not null
)
select id, timestamp_ms, raw_json, response_metadata_json
from candidates
where
	(response_metadata_missing and (raw_json like '%response_headers%' or raw_json like '%responseHeaders%'))
	or (
		raw_json like '%subscription:free-usage-exhausted%'
		and (
			provider_identity in ('xai', 'x-ai')
			or auth_provider_identity in ('xai', 'x-ai')
			or (
				executor_identity = 'xaiexecutor'
				and provider_identity in ('', 'grok')
				and auth_provider_identity in ('', 'grok')
			)
		)
		and (
			json_type(metadata_json, '$.provider_usage') is null
			or json_type(metadata_json, '$.provider_usage.provider') is null
			or json_type(metadata_json, '$.provider_usage.kind') is null
			or json_type(metadata_json, '$.provider_usage.state') is null
			or json_type(metadata_json, '$.provider_usage.code') is null
			or json_type(metadata_json, '$.provider_usage.unit') is null
			or json_type(metadata_json, '$.provider_usage.window_kind') is null
			or json_type(metadata_json, '$.provider_usage.observed_at_ms') is null
			or json_type(metadata_json, '$.provider_usage.recover_at_ms') is null
			or json_type(metadata_json, '$.provider_usage.source') is null
			or (
				raw_json like '%actual/limit%'
				and (
					json_type(metadata_json, '$.provider_usage.actual') is null
					or json_type(metadata_json, '$.provider_usage.limit') is null
					or json_type(metadata_json, '$.provider_usage.remaining') is null
					or json_type(metadata_json, '$.provider_usage.overage') is null
				)
			)
		)
	)
	or (raw_json like '%X-Ratelimit-Limit-Requests%' and json_type(metadata_json, '$.rate_limit.requests.limit') is null)
	or (raw_json like '%X-Ratelimit-Remaining-Requests%' and json_type(metadata_json, '$.rate_limit.requests.remaining') is null)
	or (raw_json like '%X-Ratelimit-Limit-Tokens%' and json_type(metadata_json, '$.rate_limit.tokens.limit') is null)
	or (raw_json like '%X-Ratelimit-Remaining-Tokens%' and json_type(metadata_json, '$.rate_limit.tokens.remaining') is null)
	or (raw_json like '%X-Data-Retention%' and json_type(metadata_json, '$.data_policy.retention_mode') is null)
	or (
		(raw_json like '%X-Zero-Retention%' or raw_json like '%X-Zero-Data-Retention%')
		and json_type(metadata_json, '$.data_policy.zero_retention') is null
	)
order by id
limit ?`

func (r *repository) collectResponseMetadataBackfillUpdates(ctx context.Context, maxUpdates int, pageLimit int) ([]responseMetadataBackfillUpdate, error) {
	if maxUpdates <= 0 {
		return nil, nil
	}
	if pageLimit <= 0 {
		pageLimit = defaultResponseMetadataBackfillBatch
	}

	updates := make([]responseMetadataBackfillUpdate, 0, maxUpdates)
	lastID := int64(0)
	for len(updates) < maxUpdates {
		items, err := r.responseMetadataBackfillPage(ctx, lastID, pageLimit)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			lastID = item.ID
			metadata := mergeResponseMetadata(
				item.ResponseMetadataJSON,
				usage.ParseResponseHeaderMetadataFromRawJSON(item.RawJSON, time.UnixMilli(item.TimestampMS)),
			)
			derived := usage.DeriveResponseHeaderMetadata(metadata)
			if derived.MetadataJSON == "" {
				if strings.TrimSpace(item.ResponseMetadataJSON) == "" {
					// Preserve the old backfill's processed-row behavior. A valid empty
					// object prevents unsupported-only header rows from being rescanned
					// on every startup while explicit future feature clauses can still
					// select the row when a new parser is added.
					updates = append(updates, responseMetadataBackfillUpdate{
						ID:                   item.ID,
						PreviousMetadataJSON: item.ResponseMetadataJSON,
						Derived:              usage.ResponseHeaderDerived{MetadataJSON: "{}"},
					})
					if len(updates) == maxUpdates {
						break
					}
				}
				continue
			}
			if responseMetadataJSONEqual(item.ResponseMetadataJSON, derived.MetadataJSON) {
				continue
			}
			updates = append(updates, responseMetadataBackfillUpdate{
				ID:                   item.ID,
				PreviousMetadataJSON: item.ResponseMetadataJSON,
				Derived:              derived,
			})
			if len(updates) == maxUpdates {
				break
			}
		}
		if len(items) < pageLimit {
			break
		}
	}
	return updates, nil
}

func (r *repository) ResponseMetadataBackfillPending(ctx context.Context) (bool, error) {
	updates, err := r.collectResponseMetadataBackfillUpdates(ctx, 1, defaultResponseMetadataBackfillBatch)
	if err != nil {
		return false, err
	}
	return len(updates) > 0, nil
}

func (r *repository) BackfillResponseMetadata(ctx context.Context, batchLimit int) (int, error) {
	if batchLimit <= 0 {
		batchLimit = defaultResponseMetadataBackfillBatch
	}

	updates, err := r.collectResponseMetadataBackfillUpdates(ctx, batchLimit, batchLimit)
	if err != nil {
		return 0, err
	}
	if len(updates) == 0 {
		return 0, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	stmt, err := tx.PrepareContext(ctx, `update usage_events set
	response_metadata_json = ?,
	header_quota_recover_at_ms = ?,
	header_quota_used_percent = ?,
	header_quota_plan_type = ?,
	header_error_kind = ?,
	header_error_code = ?,
	header_trace_id = ?
	where id = ? and coalesce(response_metadata_json, '') = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	updatedIDs := make([]int64, 0, len(updates))
	for _, update := range updates {
		derived := update.Derived
		res, err := stmt.ExecContext(
			ctx,
			derived.MetadataJSON,
			nullPositiveInt64(derived.QuotaRecoverAtMS),
			nullFloat(derived.QuotaUsedPercent),
			nullString(derived.QuotaPlanType),
			nullString(derived.ErrorKind),
			nullString(derived.ErrorCode),
			nullString(derived.TraceID),
			update.ID,
			update.PreviousMetadataJSON,
		)
		if err != nil {
			return 0, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if affected == 1 {
			updatedIDs = append(updatedIDs, update.ID)
		}
	}
	if len(updatedIDs) == 0 {
		return 0, nil
	}
	nowMS := time.Now().UnixMilli()
	if err := usageprojection.UpsertEventIDs(ctx, tx, updatedIDs, nowMS); err != nil {
		return 0, err
	}
	if err := usageprojection.UpsertHeaderIDs(ctx, tx, updatedIDs, nowMS); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(updatedIDs), nil
}

func (r *repository) responseMetadataBackfillPage(ctx context.Context, afterID int64, limit int) ([]responseMetadataBackfillRow, error) {
	rows, err := r.db.QueryContext(ctx, responseMetadataBackfillSelect, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]responseMetadataBackfillRow, 0, limit)
	for rows.Next() {
		var item responseMetadataBackfillRow
		if err := rows.Scan(&item.ID, &item.TimestampMS, &item.RawJSON, &item.ResponseMetadataJSON); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func responseMetadataJSONEqual(existingJSON string, candidateJSON string) bool {
	existing := usage.DeriveResponseHeaderMetadata(usage.ResponseHeaderMetadataFromJSON(existingJSON)).MetadataJSON
	return existing != "" && existing == candidateJSON
}

func mergeResponseMetadata(existingJSON string, parsed *usage.ResponseHeaderMetadata) *usage.ResponseHeaderMetadata {
	existing := usage.ResponseHeaderMetadataFromJSON(existingJSON)
	return usage.MergeResponseHeaderMetadata(existing, parsed)
}

// parseClassificationVersion parses the persisted usage_event_classification_version
// setting value. A plain integer ("2") reports a completed version; "<N>:pending"
// reports that a cursor reset for version N already started and is in progress.
func parseClassificationVersion(raw string) (completed int, pending int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0
	}
	if before, ok := strings.CutSuffix(trimmed, ":pending"); ok {
		if v, err := strconv.Atoi(strings.TrimSpace(before)); err == nil && v > 0 {
			return 0, v
		}
		return 0, 0
	}
	if v, err := strconv.Atoi(trimmed); err == nil && v > 0 {
		return v, 0
	}
	return 0, 0
}

// BackfillClassification incrementally populates client_category (and fail_code
// from raw_json or fallback fail_summary/fail_body for failed events) on
// existing rows in bounded ID windows, persisting its cursor in
// usage_rollup_checkpoints and its completed version in settings so classifier
// upgrades re-scan once without dirtying pristine empty databases.
func (r *repository) BackfillClassification(ctx context.Context, batchLimit int) (ClassificationBackfillResult, error) {
	if batchLimit <= 0 {
		batchLimit = defaultClassificationBackfillBatch
	}
	type candidate struct {
		id                    int64
		userAgent             string
		failed                bool
		failStatusCode        int64
		failCode              string
		failSummary           string
		failBody              string
		clientCategory        string
		rawJSON               string
		responseModel         string
		projNeedsResponseSync bool
	}

	readTx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ClassificationBackfillResult{}, err
	}
	defer func() { _ = readTx.Rollback() }()

	var lastID int64
	err = readTx.QueryRowContext(
		ctx,
		`select last_event_id from usage_rollup_checkpoints where name = ?`,
		ClassificationBackfillCheckpointName,
	).Scan(&lastID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ClassificationBackfillResult{}, err
	}

	var maxID int64
	if err := readTx.QueryRowContext(ctx, `select coalesce(max(id), 0) from usage_events`).Scan(&maxID); err != nil {
		return ClassificationBackfillResult{}, err
	}
	if maxID <= 0 {
		return ClassificationBackfillResult{LastEventID: lastID}, nil
	}

	var versionRaw string
	err = readTx.QueryRowContext(
		ctx,
		`select value from settings where key = ?`,
		ClassificationVersionSettingKey,
	).Scan(&versionRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ClassificationBackfillResult{}, err
	}
	completedVer, pendingVer := parseClassificationVersion(versionRaw)
	targetVer := usage.ClientClassifierVersion
	upgrading := completedVer < targetVer
	needsReset := upgrading && pendingVer != targetVer
	if needsReset {
		lastID = 0
	} else if maxID <= lastID {
		if upgrading {
			_ = readTx.Rollback()
			nowMS := time.Now().UnixMilli()
			if _, err := r.db.ExecContext(ctx, `insert into settings (key, value, updated_at_ms) values (?, ?, ?)
				on conflict(key) do update set
					value = excluded.value,
					updated_at_ms = excluded.updated_at_ms`,
				ClassificationVersionSettingKey, strconv.Itoa(targetVer), nowMS); err != nil {
				return ClassificationBackfillResult{}, err
			}
		}
		return ClassificationBackfillResult{LastEventID: lastID}, nil
	}

	windowSpan := int64(batchLimit) * 4
	windowEnd := maxID
	if maxID-lastID > windowSpan {
		windowEnd = lastID + windowSpan
	}

	categoryPredicate := `coalesce(e.client_category, '') = ''`
	if upgrading {
		categoryPredicate = `coalesce(e.client_category, '') = '' or trim(coalesce(e.user_agent, '')) <> ''`
	}

	rows, err := readTx.QueryContext(ctx, `select
		e.id,
		coalesce(e.user_agent, ''),
		e.failed,
		coalesce(e.fail_status_code, 0),
		coalesce(e.fail_code, ''),
		coalesce(e.fail_summary, ''),
		coalesce(e.fail_body, ''),
		coalesce(e.client_category, ''),
		coalesce(e.raw_json, ''),
		coalesce(e.response_model, ''),
		case when coalesce(e.response_model, '') <> '' and exists (
			select 1 from usage_monitoring_event_projection_v1 p
			where p.event_id = e.id and coalesce(p.response_model, '') = ''
		) then 1 else 0 end
	from usage_events e
	where e.id > ? and e.id <= ?
		and (
			`+categoryPredicate+`
			or (
				e.failed = 1
				and trim(coalesce(e.fail_code, '')) = ''
			)
			or (
				coalesce(e.response_model, '') <> ''
				and exists (
					select 1 from usage_monitoring_event_projection_v1 p
					where p.event_id = e.id and coalesce(p.response_model, '') = ''
				)
			)
		)
	order by e.id
	limit ?`, lastID, windowEnd, batchLimit)
	if err != nil {
		return ClassificationBackfillResult{}, err
	}
	candidates := make([]candidate, 0, min(batchLimit, 256))
	for rows.Next() {
		var item candidate
		var failed int
		var projNeedsSync int
		if err := rows.Scan(
			&item.id,
			&item.userAgent,
			&failed,
			&item.failStatusCode,
			&item.failCode,
			&item.failSummary,
			&item.failBody,
			&item.clientCategory,
			&item.rawJSON,
			&item.responseModel,
			&projNeedsSync,
		); err != nil {
			_ = rows.Close()
			return ClassificationBackfillResult{}, err
		}
		item.failed = failed != 0
		item.projNeedsResponseSync = projNeedsSync != 0
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return ClassificationBackfillResult{}, err
	}
	if err := rows.Close(); err != nil {
		return ClassificationBackfillResult{}, err
	}
	_ = readTx.Rollback()

	nowMS := time.Now().UnixMilli()
	nextCursor := windowEnd
	pending := windowEnd < maxID
	if len(candidates) == batchLimit {
		nextCursor = candidates[len(candidates)-1].id
		pending = nextCursor < maxID
	}

	type updateItem struct {
		id             int64
		failCode       string
		clientCategory string
		responseModel  string
		updateEvent    bool
	}
	updates := make([]updateItem, 0, len(candidates))
	for _, item := range candidates {
		nextCategory := item.clientCategory
		trimmedCat := strings.ToLower(strings.TrimSpace(nextCategory))
		if trimmedCat == "" || (upgrading && strings.TrimSpace(item.userAgent) != "") {
			nextCategory = usage.ClassifyUserAgent(item.userAgent)
		}
		nextFailCode := item.failCode
		if item.failed && strings.TrimSpace(nextFailCode) == "" {
			if item.rawJSON != "" {
				nextFailCode = usage.ExtractFailCodeFromRawJSON(item.rawJSON)
			}
			if nextFailCode == "" {
				nextFailCode = usage.DeriveFallbackFailCode(item.failSummary, item.failBody, item.failStatusCode)
			}
		}
		eventChanged := nextCategory != item.clientCategory || nextFailCode != item.failCode
		if eventChanged || item.projNeedsResponseSync {
			updates = append(updates, updateItem{
				id:             item.id,
				failCode:       nextFailCode,
				clientCategory: nextCategory,
				responseModel:  item.responseModel,
				updateEvent:    eventChanged,
			})
		}
	}

	nextVersionValue := ""
	if upgrading {
		if !pending {
			nextVersionValue = strconv.Itoa(targetVer)
		} else {
			nextVersionValue = strconv.Itoa(targetVer) + ":pending"
		}
	}

	if len(updates) == 0 && nextCursor <= lastID && !needsReset && nextVersionValue == "" {
		return ClassificationBackfillResult{
			Scanned:     len(candidates),
			LastEventID: lastID,
			Pending:     pending,
		}, nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return ClassificationBackfillResult{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if len(updates) > 0 {
		updateEventStmt, err := tx.PrepareContext(ctx, `update usage_events set
			client_category = ?,
			fail_code = nullif(?, '')
			where id = ?`)
		if err != nil {
			return ClassificationBackfillResult{}, err
		}
		defer updateEventStmt.Close()
		updateProjStmt, err := tx.PrepareContext(ctx, `update usage_monitoring_event_projection_v1 set
			client_category = coalesce(nullif(?, ''), client_category),
			fail_code = coalesce(nullif(?, ''), fail_code),
			response_model = coalesce(nullif(response_model, ''), ?),
			updated_at_ms = ?
			where event_id = ?`)
		if err != nil {
			return ClassificationBackfillResult{}, err
		}
		defer updateProjStmt.Close()
		for _, u := range updates {
			if u.updateEvent {
				if _, err := updateEventStmt.ExecContext(ctx, u.clientCategory, u.failCode, u.id); err != nil {
					return ClassificationBackfillResult{}, err
				}
			}
			if _, err := updateProjStmt.ExecContext(ctx, u.clientCategory, u.failCode, u.responseModel, nowMS, u.id); err != nil {
				return ClassificationBackfillResult{}, err
			}
		}
	}
	checkpointUpsert := `insert into usage_rollup_checkpoints (
		name, last_event_id, updated_at_ms, last_run_started_at_ms, last_run_finished_at_ms
	) values (?, ?, ?, ?, ?)
	on conflict(name) do update set
		last_event_id = max(usage_rollup_checkpoints.last_event_id, excluded.last_event_id),
		updated_at_ms = excluded.updated_at_ms,
		last_run_started_at_ms = excluded.last_run_started_at_ms,
		last_run_finished_at_ms = excluded.last_run_finished_at_ms,
		last_error = null`
	if needsReset {
		checkpointUpsert = `insert into usage_rollup_checkpoints (
			name, last_event_id, updated_at_ms, last_run_started_at_ms, last_run_finished_at_ms
		) values (?, ?, ?, ?, ?)
		on conflict(name) do update set
			last_event_id = excluded.last_event_id,
			updated_at_ms = excluded.updated_at_ms,
			last_run_started_at_ms = excluded.last_run_started_at_ms,
			last_run_finished_at_ms = excluded.last_run_finished_at_ms,
			last_error = null`
	}
	if _, err := tx.ExecContext(ctx, checkpointUpsert,
		ClassificationBackfillCheckpointName, nextCursor, nowMS, nowMS, nowMS); err != nil {
		return ClassificationBackfillResult{}, err
	}
	if nextVersionValue != "" {
		if _, err := tx.ExecContext(ctx, `insert into settings (
			key, value, updated_at_ms
		) values (?, ?, ?)
		on conflict(key) do update set
			value = excluded.value,
			updated_at_ms = excluded.updated_at_ms`,
			ClassificationVersionSettingKey, nextVersionValue, nowMS); err != nil {
			return ClassificationBackfillResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ClassificationBackfillResult{}, err
	}
	return ClassificationBackfillResult{
		Scanned:     len(candidates),
		Updated:     len(updates),
		LastEventID: nextCursor,
		Pending:     pending,
	}, nil
}
