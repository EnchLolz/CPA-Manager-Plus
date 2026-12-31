package usagearchive

import (
	"context"
	"fmt"
	"strings"
)

// These statements are shared with Records, RecordSegment and DeleteBatch so offline schema
// qualification compiles the production data path rather than a column list.
const archiveRecordsSQL = `select
	e.id,
	e.event_hash,
	e.timestamp_ms,
	` + archiveRecordExpression + ` as payload
from usage_events e
where e.id > ? and e.id <= ? and e.timestamp_ms < ?
	and not exists (
		select 1 from usage_archive_event_refs archived
		where archived.event_hash = e.event_hash
	)
order by e.id asc
limit ?`

const recordSegmentLedgerInsertSQL = `insert or ignore into usage_event_identity_ledger (
	event_hash, raw_event_id, timestamp_ms, bucket_ms, aggregate_schema_version,
	first_seen_at_ms, updated_at_ms
)
select
	e.event_hash,
	e.id,
	e.timestamp_ms,
	e.timestamp_ms - (e.timestamp_ms % 3600000),
	0,
	case when e.created_at_ms > 0 then e.created_at_ms else ? end,
	?
from usage_events e
where e.id = ? and e.event_hash = ?`

const recordSegmentLedgerUpdateSQL = `update usage_event_identity_ledger set
	raw_event_id = ?,
	timestamp_ms = (select timestamp_ms from usage_events where id = ? and event_hash = ?),
	bucket_ms = (select timestamp_ms - (timestamp_ms % 3600000)
		from usage_events where id = ? and event_hash = ?),
	updated_at_ms = ?
where event_hash = ? and (raw_event_id is null or raw_event_id = ?)`

const recordSegmentRefsInsertSQL = `insert into usage_archive_event_refs (
	event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms,
	archived_at_ms, raw_deleted_at_ms
)
select event_hash, ?, ?, raw_event_id, timestamp_ms, ?, null
from usage_event_identity_ledger
where event_hash = ? and raw_event_id = ?`

const deleteCoverageMissingRawQuery = `select exists (
	select 1
	from usage_archive_event_refs archived
	left join usage_events e
		on e.id = archived.raw_event_id
		and e.event_hash = archived.event_hash
		and e.timestamp_ms = archived.timestamp_ms
	where archived.run_id = ?
		and archived.raw_deleted_at_ms is null
		and e.id is null
	limit 1
)`

const deleteBatchWatermarkCheckQuery = `select exists (
	select 1
	from usage_archive_event_refs
	where run_id = ?
		and raw_deleted_at_ms is null
		and raw_event_id <= ?
	limit 1
)`

const deleteCandidatesSQL = `select
	archived.raw_event_id,
	archived.event_hash,
	archived.timestamp_ms,
	e.id,
	e.event_hash,
	e.timestamp_ms,
	l.event_hash,
	l.raw_event_id,
	l.aggregate_schema_version,
	l.aggregate_structure_revision
from usage_archive_event_refs archived
left join usage_events e on e.id = archived.raw_event_id
left join usage_event_identity_ledger l on l.event_hash = archived.event_hash
where archived.run_id = ?
	and archived.raw_deleted_at_ms is null
	and archived.raw_event_id > ?
order by archived.raw_event_id asc
limit ?`

const deleteBatchRemainingCheckQuery = `select exists (
	select 1
	from usage_archive_event_refs
	where run_id = ?
		and raw_deleted_at_ms is null
	limit 1
)`

const deleteRawEventSQL = `delete from usage_events where id = ? and event_hash = ?`

const deleteDetachLedgerSQL = `update usage_event_identity_ledger set
	raw_event_id = null, updated_at_ms = ?
	where event_hash = ? and raw_event_id = ?`

const deleteMarkRefSQL = `update usage_archive_event_refs set
	raw_deleted_at_ms = ?
	where run_id = ? and event_hash = ? and raw_event_id = ?
		and raw_deleted_at_ms is null`

const deleteDailyCoverageUpsertSQL = `insert into usage_archive_deleted_coverage_daily (
	utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms
) values (?, ?, ?, ?)
on conflict(utc_day) do update set
	deleted_event_count = deleted_event_count + excluded.deleted_event_count,
	min_timestamp_ms = min(min_timestamp_ms, excluded.min_timestamp_ms),
	max_timestamp_ms = max(max_timestamp_ms, excluded.max_timestamp_ms)`

const createRunEstimateBytesSQL = `select coalesce(sum(
	512 + length(coalesce(e.request_id, '')) + length(e.event_hash) + length(e.timestamp) +
	length(coalesce(e.provider, '')) + length(coalesce(e.executor_type, '')) + length(e.model) +
	length(coalesce(e.endpoint, '')) + length(coalesce(e.auth_index, '')) +
	length(coalesce(e.account_snapshot, '')) + length(coalesce(e.response_metadata_json, '')) +
	length(coalesce(e.fail_body, '')) + length(coalesce(e.raw_json, ''))
), 0)
from usage_events e
where e.timestamp_ms < ?
	and not exists (
		select 1 from usage_archive_event_refs archived
		where archived.event_hash = e.event_hash
	)`

const createRunScopeSQL = `select
	coalesce(max(e.id), 0),
	count(*),
	coalesce(sum(case when length(e.event_hash) != 64 or lower(e.event_hash) glob '*[^0-9a-f]*' then 1 else 0 end), 0)
from usage_events e
where e.timestamp_ms < ?
	and not exists (
		select 1 from usage_archive_event_refs archived
		where archived.event_hash = e.event_hash
	)`

// ValidateDataPlaneSchema compiles archive read/write and delete persistence SQL.
// EXPLAIN returns bytecode without reading event payloads or executing writes;
// this does not qualify coverage, ledger contents, or historical compatibility.
func (r *Repository) ValidateDataPlaneSchema(ctx context.Context) error {
	for _, query := range []struct{ name, sql string }{
		{"create run estimate bytes", createRunEstimateBytesSQL},
		{"create run scope", createRunScopeSQL},
		{"records", archiveRecordsSQL},
		{"identity ledger insert", recordSegmentLedgerInsertSQL},
		{"identity ledger update", recordSegmentLedgerUpdateSQL},
		{"event refs insert", recordSegmentRefsInsertSQL},
		{"delete coverage missing raw", deleteCoverageMissingRawQuery},
		{"delete watermark check", deleteBatchWatermarkCheckQuery},
		{"delete candidates", deleteCandidatesSQL},
		{"raw event delete", deleteRawEventSQL},
		{"delete ledger detach", deleteDetachLedgerSQL},
		{"delete event ref update", deleteMarkRefSQL},
		{"delete remaining check", deleteBatchRemainingCheckQuery},
		{"deleted coverage upsert", deleteDailyCoverageUpsertSQL},
	} {
		// The shared statements use only anonymous positional placeholders.
		args := make([]any, strings.Count(query.sql, "?"))
		rows, err := r.db.QueryContext(ctx, "EXPLAIN "+query.sql, args...)
		if err != nil {
			return fmt.Errorf("compile archive %s: %w", query.name, err)
		}
		for rows.Next() {
			// Drain only EXPLAIN bytecode, never the underlying query results.
		}
		readErr := rows.Err()
		closeErr := rows.Close()
		if readErr != nil {
			return fmt.Errorf("read archive %s compilation: %w", query.name, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close archive %s compilation: %w", query.name, closeErr)
		}
	}
	return ctx.Err()
}
