// Package upgradebackfill persists the singleton checkpoint row (id = 1) for
// deferred historical usage_events backfill after a v1->v2 upgrade cutover.
package upgradebackfill

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// TableName is the singleton backfill checkpoint table in the upgrade_* namespace.
const TableName = "upgrade_historical_backfill"

var (
	// ErrNotFound reports that no deferred historical backfill row exists.
	ErrNotFound = errors.New("upgrade historical backfill state not found")
	// ErrAlreadyCompleted reports an attempt to move a completed backfill row
	// back into an active or failed state.
	ErrAlreadyCompleted = errors.New("upgrade historical backfill is already completed")
	// ErrAlreadyFailed reports an attempt to transition a failed backfill row
	// without reinitializing it.
	ErrAlreadyFailed = errors.New("upgrade historical backfill is already failed")
)

// Queryer is the narrow read surface accepted by transactional readers so
// callers holding an open transaction or snapshot can read backfill state
// without opening a second connection.
type Queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Execer is the narrow write surface accepted by transactional writers.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Repository reads and updates the singleton upgrade_historical_backfill row.
type Repository struct {
	db *sql.DB
}

// New constructs a Repository backed by db.
func New(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Get returns the singleton backfill row. found is false when the table is
// absent (pre-migration snapshot) or empty.
func (r *Repository) Get(ctx context.Context) (model.UpgradeHistoricalBackfill, bool, error) {
	if r == nil || r.db == nil {
		return model.UpgradeHistoricalBackfill{}, false, errors.New("upgrade backfill repository is not initialized")
	}
	return GetTx(ctx, r.db)
}

// GetTx returns the singleton backfill row using q.
func (r *Repository) GetTx(ctx context.Context, q Queryer) (model.UpgradeHistoricalBackfill, bool, error) {
	return GetTx(ctx, q)
}

// GetTx returns the singleton backfill row using q. If the
// upgrade_historical_backfill table does not exist (for example on a legacy or
// pre-migration snapshot), it returns (zero, false, nil).
func GetTx(ctx context.Context, q Queryer) (model.UpgradeHistoricalBackfill, bool, error) {
	if q == nil {
		return model.UpgradeHistoricalBackfill{}, false, errors.New("upgrade backfill queryer is nil")
	}
	present, err := tablePresent(ctx, q)
	if err != nil {
		return model.UpgradeHistoricalBackfill{}, false, err
	}
	if !present {
		return model.UpgradeHistoricalBackfill{}, false, nil
	}
	var (
		rec         model.UpgradeHistoricalBackfill
		status      string
		startedAt   sql.NullInt64
		completedAt sql.NullInt64
		verifiedAt  sql.NullInt64
	)
	err = q.QueryRowContext(ctx, `select
		status, source_path, source_db_sha256, source_fingerprint,
		hot_window_ms, hot_cutoff_timestamp_ms,
		source_min_event_id, source_max_event_id, cursor_source_event_id,
		total_source_events, hot_copied_events, backfilled_events, skipped_duplicate_events,
		failed_attempts, last_error,
		started_at_ms, updated_at_ms, completed_at_ms, verified_at_ms
	from `+TableName+` where id = 1`).Scan(
		&status,
		&rec.SourcePath,
		&rec.SourceDBSHA256,
		&rec.SourceFingerprint,
		&rec.HotWindowMS,
		&rec.HotCutoffTimestampMS,
		&rec.SourceMinEventID,
		&rec.SourceMaxEventID,
		&rec.CursorSourceEventID,
		&rec.TotalSourceEvents,
		&rec.HotCopiedEvents,
		&rec.BackfilledEvents,
		&rec.SkippedDuplicateEvents,
		&rec.FailedAttempts,
		&rec.LastError,
		&startedAt,
		&rec.UpdatedAtMS,
		&completedAt,
		&verifiedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.UpgradeHistoricalBackfill{}, false, nil
	}
	if err != nil {
		return model.UpgradeHistoricalBackfill{}, false, err
	}
	rec.Status = model.UpgradeBackfillStatus(status)
	if !rec.Status.Valid() {
		return model.UpgradeHistoricalBackfill{}, false, fmt.Errorf("invalid upgrade historical backfill status %q", status)
	}
	rec.StartedAtMS = nullInt64Ptr(startedAt)
	rec.CompletedAtMS = nullInt64Ptr(completedAt)
	rec.VerifiedAtMS = nullInt64Ptr(verifiedAt)
	return rec, true, nil
}

// IsPending reports whether a deferred historical backfill row exists and is
// not yet completed.
func (r *Repository) IsPending(ctx context.Context) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("upgrade backfill repository is not initialized")
	}
	return IsPendingTx(ctx, r.db)
}

// IsPendingTx reports whether a deferred historical backfill row exists and is
// not yet completed, reading through q.
func (r *Repository) IsPendingTx(ctx context.Context, q Queryer) (bool, error) {
	return IsPendingTx(ctx, q)
}

// IsPendingTx reports whether a deferred historical backfill row exists and is
// not yet completed, reading through q. Returns (false, nil) if the table or
// singleton row is absent.
func IsPendingTx(ctx context.Context, q Queryer) (bool, error) {
	rec, found, err := GetTx(ctx, q)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	return rec.Status != model.UpgradeBackfillStatusCompleted, nil
}

// InitTx inserts or replaces the singleton backfill row (id = 1) inside tx.
func (r *Repository) InitTx(ctx context.Context, tx Execer, rec model.UpgradeHistoricalBackfill) error {
	return InitTx(ctx, tx, rec)
}

// InitTx inserts or replaces the singleton backfill row (id = 1) inside tx.
func InitTx(ctx context.Context, tx Execer, rec model.UpgradeHistoricalBackfill) error {
	if tx == nil {
		return errors.New("upgrade backfill transaction is nil")
	}
	rec.SourcePath = strings.TrimSpace(rec.SourcePath)
	rec.SourceDBSHA256 = strings.TrimSpace(rec.SourceDBSHA256)
	rec.SourceFingerprint = strings.TrimSpace(rec.SourceFingerprint)
	if err := rec.Validate(); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `insert or replace into `+TableName+` (
		id, status, source_path, source_db_sha256, source_fingerprint,
		hot_window_ms, hot_cutoff_timestamp_ms,
		source_min_event_id, source_max_event_id, cursor_source_event_id,
		total_source_events, hot_copied_events, backfilled_events, skipped_duplicate_events,
		failed_attempts, last_error,
		started_at_ms, updated_at_ms, completed_at_ms, verified_at_ms
	) values (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(rec.Status),
		rec.SourcePath,
		rec.SourceDBSHA256,
		rec.SourceFingerprint,
		rec.HotWindowMS,
		rec.HotCutoffTimestampMS,
		rec.SourceMinEventID,
		rec.SourceMaxEventID,
		rec.CursorSourceEventID,
		rec.TotalSourceEvents,
		rec.HotCopiedEvents,
		rec.BackfilledEvents,
		rec.SkippedDuplicateEvents,
		rec.FailedAttempts,
		rec.LastError,
		toNullInt64(rec.StartedAtMS),
		rec.UpdatedAtMS,
		toNullInt64(rec.CompletedAtMS),
		toNullInt64(rec.VerifiedAtMS),
	)
	return err
}

// AdvanceBatchTx atomically advances the backfill cursor and counters inside tx.
func (r *Repository) AdvanceBatchTx(ctx context.Context, tx Execer, nextCursorID, insertedDelta, skippedDelta, nowMS int64) error {
	return AdvanceBatchTx(ctx, tx, nextCursorID, insertedDelta, skippedDelta, nowMS)
}

// AdvanceBatchTx atomically advances the backfill cursor and counters inside tx.
func AdvanceBatchTx(ctx context.Context, tx Execer, nextCursorID, insertedDelta, skippedDelta, nowMS int64) error {
	if tx == nil {
		return errors.New("upgrade backfill transaction is nil")
	}
	if nextCursorID < 0 || insertedDelta < 0 || skippedDelta < 0 || nowMS <= 0 {
		return errors.New("invalid upgrade historical backfill batch progress")
	}
	res, err := tx.ExecContext(ctx, `update `+TableName+`
		set status = ?,
			started_at_ms = coalesce(started_at_ms, ?),
			cursor_source_event_id = ?,
			backfilled_events = backfilled_events + ?,
			skipped_duplicate_events = skipped_duplicate_events + ?,
			failed_attempts = 0,
			last_error = '',
			updated_at_ms = ?
		where id = 1 and status not in (?, ?)`,
		string(model.UpgradeBackfillStatusRunning),
		nowMS,
		nextCursorID,
		insertedDelta,
		skippedDelta,
		nowMS,
		string(model.UpgradeBackfillStatusCompleted),
		string(model.UpgradeBackfillStatusFailed),
	)
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, tx, res)
}

// MarkRunning transitions an incomplete backfill row to running and stamps
// started_at_ms on first entry.
func (r *Repository) MarkRunning(ctx context.Context, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("upgrade backfill repository is not initialized")
	}
	if nowMS <= 0 {
		return errors.New("nowMS must be greater than zero")
	}
	res, err := r.db.ExecContext(ctx, `update `+TableName+`
		set status = ?,
			started_at_ms = coalesce(started_at_ms, ?),
			last_error = '',
			updated_at_ms = ?
		where id = 1 and status not in (?, ?)`,
		string(model.UpgradeBackfillStatusRunning),
		nowMS,
		nowMS,
		string(model.UpgradeBackfillStatusCompleted),
		string(model.UpgradeBackfillStatusFailed),
	)
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, r.db, res)
}

// MarkPaused transitions an incomplete backfill row to paused. When lastErr is
// non-empty, failed_attempts is incremented so retry backoff can observe it.
func (r *Repository) MarkPaused(ctx context.Context, lastErr string, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("upgrade backfill repository is not initialized")
	}
	if nowMS <= 0 {
		return errors.New("nowMS must be greater than zero")
	}
	trimmedErr := strings.TrimSpace(lastErr)
	var (
		res sql.Result
		err error
	)
	if trimmedErr != "" {
		res, err = r.db.ExecContext(ctx, `update `+TableName+`
			set status = ?,
				failed_attempts = failed_attempts + 1,
				last_error = ?,
				updated_at_ms = ?
			where id = 1 and status not in (?, ?)`,
			string(model.UpgradeBackfillStatusPaused),
			trimmedErr,
			nowMS,
			string(model.UpgradeBackfillStatusCompleted),
			string(model.UpgradeBackfillStatusFailed),
		)
	} else {
		res, err = r.db.ExecContext(ctx, `update `+TableName+`
			set status = ?,
				last_error = '',
				updated_at_ms = ?
			where id = 1 and status not in (?, ?)`,
			string(model.UpgradeBackfillStatusPaused),
			nowMS,
			string(model.UpgradeBackfillStatusCompleted),
			string(model.UpgradeBackfillStatusFailed),
		)
	}
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, r.db, res)
}

// MarkVerifying transitions an incomplete backfill row to verifying.
func (r *Repository) MarkVerifying(ctx context.Context, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("upgrade backfill repository is not initialized")
	}
	if nowMS <= 0 {
		return errors.New("nowMS must be greater than zero")
	}
	res, err := r.db.ExecContext(ctx, `update `+TableName+`
		set status = ?,
			started_at_ms = coalesce(started_at_ms, ?),
			last_error = '',
			updated_at_ms = ?
		where id = 1 and status not in (?, ?)`,
		string(model.UpgradeBackfillStatusVerifying),
		nowMS,
		nowMS,
		string(model.UpgradeBackfillStatusCompleted),
		string(model.UpgradeBackfillStatusFailed),
	)
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, r.db, res)
}

// MarkCompleted transitions the backfill row to completed with verifiedAtMS.
func (r *Repository) MarkCompleted(ctx context.Context, nowMS, verifiedAtMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("upgrade backfill repository is not initialized")
	}
	if nowMS <= 0 || verifiedAtMS <= 0 {
		return errors.New("nowMS and verifiedAtMS must be greater than zero")
	}
	res, err := r.db.ExecContext(ctx, `update `+TableName+`
		set status = ?,
			started_at_ms = coalesce(started_at_ms, ?),
			failed_attempts = 0,
			last_error = '',
			updated_at_ms = ?,
			completed_at_ms = coalesce(completed_at_ms, ?),
			verified_at_ms = ?
		where id = 1 and status not in (?, ?)`,
		string(model.UpgradeBackfillStatusCompleted),
		nowMS,
		nowMS,
		nowMS,
		verifiedAtMS,
		string(model.UpgradeBackfillStatusCompleted),
		string(model.UpgradeBackfillStatusFailed),
	)
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, r.db, res)
}

// MarkFailed transitions an incomplete backfill row to failed and increments
// failed_attempts.
func (r *Repository) MarkFailed(ctx context.Context, lastErr string, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("upgrade backfill repository is not initialized")
	}
	if nowMS <= 0 {
		return errors.New("nowMS must be greater than zero")
	}
	res, err := r.db.ExecContext(ctx, `update `+TableName+`
		set status = ?,
			failed_attempts = failed_attempts + 1,
			last_error = ?,
			updated_at_ms = ?
		where id = 1 and status not in (?, ?)`,
		string(model.UpgradeBackfillStatusFailed),
		strings.TrimSpace(lastErr),
		nowMS,
		string(model.UpgradeBackfillStatusCompleted),
		string(model.UpgradeBackfillStatusFailed),
	)
	if err != nil {
		return err
	}
	return checkTransitionAffected(ctx, r.db, res)
}

func checkTransitionAffected(ctx context.Context, execer Execer, res sql.Result) error {
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}
	if q, ok := execer.(Queryer); ok {
		rec, found, getErr := GetTx(ctx, q)
		if getErr == nil && found {
			switch rec.Status {
			case model.UpgradeBackfillStatusCompleted:
				return ErrAlreadyCompleted
			case model.UpgradeBackfillStatusFailed:
				return ErrAlreadyFailed
			}
		}
	}
	return ErrNotFound
}

func tablePresent(ctx context.Context, q Queryer) (bool, error) {
	var count int
	if err := q.QueryRowContext(ctx, `select count(*) from sqlite_master where type = 'table' and name = ?`, TableName).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func toNullInt64(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func nullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	val := v.Int64
	return &val
}
