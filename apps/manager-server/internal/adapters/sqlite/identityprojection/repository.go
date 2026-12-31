package identityprojection

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash"
	"strings"
	"time"
	appidentity "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityprojection"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const (
	StateName            = "canonical_identity_v1"
	CurrentSchemaVersion = 1
	defaultBatchLimit    = 500
	maxErrorBytes        = 1024
)

type repository struct {
	db          *sql.DB
	catchUpGate chan struct{}
	recovery    *recoveryProgress // guarded by catchUpGate; never authoritative across restarts
}

// New creates a new SQLite-backed repository for canonical identity shadow projections.
func New(db *sql.DB) ports.Repository {
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	return &repository{
		db:          db,
		catchUpGate: gate,
	}
}

func (r *repository) acquireCatchUp(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.catchUpGate:
		return nil
	}
}

func (r *repository) releaseCatchUp() {
	select {
	case r.catchUpGate <- struct{}{}:
	default:
	}
}

func (r *repository) GetState(ctx context.Context) (ports.State, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ports.State{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT
		state_name, schema_version, status, last_processed_event_id,
		target_event_id, processed_events, last_run_started_at_ms,
		updated_at_ms, finished_at_ms, COALESCE(last_error, '')
	FROM gateway_usage_identity_projection_state
	WHERE state_name = ?`, StateName)

	var s ports.State
	var lastRun, finished sql.NullInt64
	if err := row.Scan(
		&s.StateName,
		&s.SchemaVersion,
		&s.Status,
		&s.LastProcessedEventID,
		&s.TargetEventID,
		&s.ProcessedEvents,
		&lastRun,
		&s.UpdatedAtMS,
		&finished,
		&s.LastError,
	); err != nil {
		return ports.State{}, err
	}
	if lastRun.Valid {
		s.LastRunStartedAtMS = &lastRun.Int64
	}
	if finished.Valid {
		s.FinishedAtMS = &finished.Int64
	}
	gap, err := sqliterepo.LoadVerifiedLegacyIdentityArchiveGap(ctx, tx)
	if err != nil {
		if !errors.Is(err, sqliterepo.ErrLegacyArchiveGapInvalid) &&
			!errors.Is(err, sqliterepo.ErrLegacyArchiveGapProvenance) {
			return ports.State{}, err
		}
		gap = nil
	}
	if gap != nil {
		s.LegacyArchiveGap = &ports.LegacyArchiveGap{
			Reason:            gap.Reason,
			DeletedRefCount:   gap.DeletedRefCount,
			MinEventID:        gap.MinEventID,
			MaxEventID:        gap.MaxEventID,
			MinTimestampMS:    gap.MinTimestampMS,
			MaxTimestampMS:    gap.MaxTimestampMS,
			MaxRawDeletedAtMS: gap.MaxRawDeletedAtMS,
			SealedAtMS:        gap.SealedAtMS,
		}
	}
	return s, nil
}

func (r *repository) GetProjectionByEventID(ctx context.Context, eventID int64) (*ports.UsageIdentityProjection, error) {
	row := r.db.QueryRowContext(ctx, `SELECT
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	FROM gateway_usage_identity_projection_v1
	WHERE usage_event_id = ?`, eventID)

	return scanProjection(row)
}

func (r *repository) GetProjectionByEventHash(ctx context.Context, eventHash string) (*ports.UsageIdentityProjection, error) {
	row := r.db.QueryRowContext(ctx, `SELECT
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	FROM gateway_usage_identity_projection_v1
	WHERE event_hash = ?`, eventHash)

	return scanProjection(row)
}

func scanProjection(scanner interface{ Scan(dest ...any) error }) (*ports.UsageIdentityProjection, error) {
	var p ports.UsageIdentityProjection
	var apiKeyID, credID sql.NullString

	if err := scanner.Scan(
		&p.UsageEventID,
		&p.EventHash,
		&p.RequestID,
		&p.EvidenceTimestampMS,
		&p.APIKeyState,
		&apiKeyID,
		&p.APIKeySourceHash,
		&p.CredentialState,
		&credID,
		&p.CredentialSourceAuthID,
		&p.SchemaVersion,
		&p.ProjectedAtMS,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if apiKeyID.Valid {
		p.APIKeyID = &apiKeyID.String
	}
	if credID.Valid {
		p.CredentialID = &credID.String
	}
	return &p, nil
}

func (r *repository) CatchUp(ctx context.Context, limit int, nowMS int64) (ports.CatchUpResult, error) {
	if limit <= 0 {
		limit = defaultBatchLimit
	}
	if nowMS <= 0 {
		nowMS = time.Now().UnixMilli()
	}

	if err := r.acquireCatchUp(ctx); err != nil {
		return ports.CatchUpResult{}, err
	}
	defer r.releaseCatchUp()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("begin catch-up tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Update last_run_started_at_ms to mark active run
	if _, err := tx.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state SET
		last_run_started_at_ms = ?
	WHERE state_name = ? AND schema_version = ?`, nowMS, StateName, CurrentSchemaVersion); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("update last run started: %w", err)
	}

	// Read current checkpoint state
	var state ports.State
	var checkpointBindingRevision int64
	var lastRun, finished sql.NullInt64
	row := tx.QueryRowContext(ctx, `SELECT
		state_name, schema_version, status, last_processed_event_id,
		target_event_id, processed_events, last_run_started_at_ms,
		updated_at_ms, finished_at_ms, COALESCE(last_error, ''), binding_revision
	FROM gateway_usage_identity_projection_state
	WHERE state_name = ? AND schema_version = ?`, StateName, CurrentSchemaVersion)

	if err := row.Scan(
		&state.StateName,
		&state.SchemaVersion,
		&state.Status,
		&state.LastProcessedEventID,
		&state.TargetEventID,
		&state.ProcessedEvents,
		&lastRun,
		&state.UpdatedAtMS,
		&finished,
		&state.LastError,
		&checkpointBindingRevision,
	); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("read projection state: %w", err)
	}
	var currentBindingRevision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM gateway_source_binding_revision WHERE id = 1`).Scan(&currentBindingRevision); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("read source binding revision: %w", err)
	}
	rebuilding := checkpointBindingRevision != currentBindingRevision && state.LastProcessedEventID > 0
	if checkpointBindingRevision != currentBindingRevision {
		if currentBindingRevision < checkpointBindingRevision {
			r.recovery = nil
			return ports.CatchUpResult{}, errors.New("source binding revision regressed")
		}
		deleted, err := sqliterepo.HistoricalRawDeletionExists(tx)
		if err != nil {
			return ports.CatchUpResult{}, fmt.Errorf("inspect canonical identity replay source: %w", err)
		}
		hasGap, err := sqliterepo.LegacyIdentityArchiveGapExists(tx)
		if err != nil {
			return ports.CatchUpResult{}, fmt.Errorf("inspect legacy archive gap: %w", err)
		}
		gapSealedMarker, err := sqliterepo.LegacyIdentityArchiveGapMarkerSealed(tx)
		if err != nil {
			return ports.CatchUpResult{}, fmt.Errorf("inspect legacy archive gap marker: %w", err)
		}
		deletedDailyCoverage, err := sqliterepo.DeletedArchiveDailyCoverageExists(tx)
		if err != nil {
			return ports.CatchUpResult{}, fmt.Errorf("inspect deleted daily coverage: %w", err)
		}
		continuingFullRebuild := r.recovery != nil && r.recovery.fullRebuild && r.recovery.matches(state, checkpointBindingRevision, currentBindingRevision, nil)
		var detachedLedger, orphanedArchived bool
		if !continuingFullRebuild {
			detachedLedger, err = sqliterepo.DetachedIdentityLedgerExists(tx)
			if err != nil {
				return ports.CatchUpResult{}, fmt.Errorf("inspect detached identity ledger: %w", err)
			}
			orphanedArchived, err = sqliterepo.OrphanedArchivedProjectionExists(tx)
			if err != nil {
				return ports.CatchUpResult{}, err
			}
		}
		inPreservedRecovery := r.recovery != nil && !r.recovery.fullRebuild
		if deleted || hasGap || gapSealedMarker || detachedLedger || deletedDailyCoverage || orphanedArchived || inPreservedRecovery {
			if (hasGap || gapSealedMarker) && !deleted {
				r.recovery = nil
				return ports.CatchUpResult{}, fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, sqliterepo.ErrLegacyArchiveGapMismatch)
			}
			if (detachedLedger || deletedDailyCoverage || orphanedArchived || inPreservedRecovery) && !deleted {
				r.recovery = nil
				return ports.CatchUpResult{}, fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
			}
			gap, gapErr := sqliterepo.LoadVerifiedLegacyIdentityArchiveGap(ctx, tx)
			if gapErr != nil {
				r.recovery = nil
				return ports.CatchUpResult{}, fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, gapErr)
			}
			if r.recovery != nil && !r.recovery.fullRebuild && r.recovery.matches(state, checkpointBindingRevision, currentBindingRevision, gap) {
				return r.recoverBatch(ctx, tx, *r.recovery, state, limit, nowMS)
			}
			progress := recoveryProgress{
				revision:   currentBindingRevision,
				previous:   checkpointBindingRevision,
				checkpoint: state.LastProcessedEventID,
				legacyGap:  gap,
			}
			return r.recoverBatch(ctx, tx, progress, state, limit, nowMS)
		}
		if continuingFullRebuild {
			return r.recoverBatch(ctx, tx, *r.recovery, state, limit, nowMS)
		}
		if state.LastProcessedEventID > 0 {
			// Keep the previous binding_revision in SQLite across multi-batch
			// non-archive rebuilds so readers never publish mixed-revision rows.
			progress := recoveryProgress{
				revision:    currentBindingRevision,
				previous:    checkpointBindingRevision,
				checkpoint:  state.LastProcessedEventID,
				phase:       replayRetained,
				fullRebuild: true,
			}
			return r.recoverBatch(ctx, tx, progress, state, limit, nowMS)
		}
		state.LastProcessedEventID = 0
		state.TargetEventID = 0
		state.ProcessedEvents = 0
	}
	r.recovery = nil

	var latestID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM usage_events`).Scan(&latestID); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("query max usage_event id: %w", err)
	}

	targetEventID := state.TargetEventID
	if targetEventID == 0 || (state.LastProcessedEventID >= targetEventID && latestID > targetEventID) {
		targetEventID = latestID
	}
	if targetEventID < state.LastProcessedEventID {
		targetEventID = state.LastProcessedEventID
	}

	state.TargetEventID = targetEventID
	batch, err := readEvents(ctx, tx, state.LastProcessedEventID, targetEventID, limit)
	if err != nil {
		return ports.CatchUpResult{}, err
	}
	if len(batch) > 0 {
		if err := projectBatch(ctx, tx, batch, nowMS, nil); err != nil {
			return ports.CatchUpResult{}, err
		}
		state.LastProcessedEventID = batch[len(batch)-1].UsageEventID
		state.ProcessedEvents += int64(len(batch))
	}
	return finishBatch(ctx, tx, state, currentBindingRevision, latestID, nowMS, ports.CatchUpResult{Processed: len(batch), Rebuilt: rebuilding})
}

func readEvents(ctx context.Context, tx *sql.Tx, after, targetEventID int64, limit int) ([]appidentity.EventInput, error) {
	// Read next bounded batch of usage_events strictly by id order
	eventRows, err := tx.QueryContext(ctx, `SELECT
		id, event_hash, COALESCE(request_id, ''), timestamp_ms,
		COALESCE(api_key_hash, ''), COALESCE(raw_json, '')
	FROM usage_events
	WHERE id > ? AND id <= ?
	ORDER BY id ASC
	LIMIT ?`, after, targetEventID, limit)
	if err != nil {
		return nil, fmt.Errorf("query usage events batch: %w", err)
	}
	defer eventRows.Close()

	var batch []appidentity.EventInput
	for eventRows.Next() {
		var ev appidentity.EventInput
		if err := eventRows.Scan(
			&ev.UsageEventID,
			&ev.EventHash,
			&ev.RequestID,
			&ev.TimestampMS,
			&ev.APIKeyHash,
			&ev.RawJSON,
		); err != nil {
			return nil, fmt.Errorf("scan usage event: %w", err)
		}
		batch = append(batch, ev)
	}
	if err := eventRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage events: %w", err)
	}
	return batch, nil
}

func projectBatch(ctx context.Context, tx *sql.Tx, batch []appidentity.EventInput, nowMS int64, retainedDigest hash.Hash) error {
	insertProjStmt, err := tx.PrepareContext(ctx, `INSERT INTO gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id,
		schema_version, projected_at_ms
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(usage_event_id) DO UPDATE SET
		event_hash = excluded.event_hash,
		request_id = excluded.request_id,
		evidence_timestamp_ms = excluded.evidence_timestamp_ms,
		api_key_state = excluded.api_key_state,
		api_key_id = excluded.api_key_id,
		api_key_source_hash = excluded.api_key_source_hash,
		credential_state = excluded.credential_state,
		credential_id = excluded.credential_id,
		credential_source_auth_id = excluded.credential_source_auth_id,
		schema_version = excluded.schema_version,
		projected_at_ms = excluded.projected_at_ms
	WHERE (event_hash, request_id, evidence_timestamp_ms, api_key_state, api_key_id, api_key_source_hash,
		credential_state, credential_id, credential_source_auth_id, schema_version)
	IS NOT (excluded.event_hash, excluded.request_id, excluded.evidence_timestamp_ms, excluded.api_key_state,
		excluded.api_key_id, excluded.api_key_source_hash, excluded.credential_state, excluded.credential_id,
		excluded.credential_source_auth_id, excluded.schema_version)
	OR projected_at_ms <= 0`)
	if err != nil {
		return fmt.Errorf("prepare projection insert: %w", err)
	}
	defer insertProjStmt.Close()
	bindings := newBatchBindings(tx)
	for _, ev := range batch {
		authID, _ := appidentity.ExtractCredentialSourceAuthID(ev.RawJSON)
		apiKeyBindings, credBindings, err := bindings.lookup(ctx, strings.TrimSpace(ev.APIKeyHash), authID)
		if err != nil {
			return err
		}
		proj, mapErr := appidentity.MapEvent(ev, apiKeyBindings, credBindings, nowMS)
		if mapErr != nil {
			return fmt.Errorf("map event %d: %w", ev.UsageEventID, mapErr)
		}

		var apiKeyIDVal, credIDVal any
		if proj.APIKeyID != nil {
			apiKeyIDVal = *proj.APIKeyID
		}
		if proj.CredentialID != nil {
			credIDVal = *proj.CredentialID
		}

		if _, err := insertProjStmt.ExecContext(
			ctx,
			proj.UsageEventID,
			proj.EventHash,
			proj.RequestID,
			proj.EvidenceTimestampMS,
			string(proj.APIKeyState),
			apiKeyIDVal,
			proj.APIKeySourceHash,
			string(proj.CredentialState),
			credIDVal,
			proj.CredentialSourceAuthID,
			proj.SchemaVersion,
			proj.ProjectedAtMS,
		); err != nil {
			return fmt.Errorf("insert projection for event %d: %w", proj.UsageEventID, err)
		}
		if retainedDigest != nil {
			appendRetainedProjectionRowDigest(retainedDigest, proj)
		}
	}
	return nil
}

func finishBatch(ctx context.Context, tx *sql.Tx, state ports.State, revision, latestID, nowMS int64, result ports.CatchUpResult) (ports.CatchUpResult, error) {
	pending := state.LastProcessedEventID < latestID
	status := "ready"
	var finishedAtVal any = nowMS
	if pending {
		status = "backfilling"
		finishedAtVal = nil
	}

	if _, err := tx.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state SET
		status = ?,
		last_processed_event_id = ?,
		target_event_id = ?,
		processed_events = ?,
		binding_revision = ?,
		updated_at_ms = ?,
		finished_at_ms = ?,
		last_error = NULL
	WHERE state_name = ? AND schema_version = ?`,
		status, state.LastProcessedEventID, state.TargetEventID, state.ProcessedEvents, revision,
		nowMS, finishedAtVal, StateName, CurrentSchemaVersion); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("update checkpoint state: %w", err)
	}
	if revision >= 0 {
		if err := sqliterepo.MarkNoLegacyIdentityArchiveGapTx(ctx, tx); err != nil {
			return ports.CatchUpResult{}, fmt.Errorf("finalize legacy archive gap state: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return ports.CatchUpResult{}, fmt.Errorf("commit batch catch-up tx: %w", err)
	}

	result.LastProcessedEventID = state.LastProcessedEventID
	result.TargetEventID = state.TargetEventID
	result.Pending = pending
	return result, nil
}

func (r *repository) RecordFailure(ctx context.Context, catchUpErr error, nowMS int64) error {
	if catchUpErr == nil {
		return nil
	}
	if sqliteutil.IsBusyError(catchUpErr) {
		return nil
	}
	if nowMS <= 0 {
		nowMS = time.Now().UnixMilli()
	}
	sanitized := sanitizeError(catchUpErr.Error())

	_, err := r.db.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state SET
		status = 'error',
		last_error = ?,
		updated_at_ms = ?
	WHERE state_name = ? AND schema_version = ?`,
		sanitized, nowMS, StateName, CurrentSchemaVersion)
	return err
}

func (r *repository) Reset(ctx context.Context) error {
	if err := r.acquireCatchUp(ctx); err != nil {
		return err
	}
	defer r.releaseCatchUp()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := requireCompleteRawSource(tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gateway_usage_identity_projection_v1`); err != nil {
		return fmt.Errorf("truncate projection table: %w", err)
	}

	nowMS := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state SET
		status = 'pending',
		last_processed_event_id = 0,
		target_event_id = 0,
		processed_events = 0,
		binding_revision = -1,
		last_run_started_at_ms = NULL,
		finished_at_ms = NULL,
		last_error = NULL,
		updated_at_ms = ?
	WHERE state_name = ? AND schema_version = ?`, nowMS, StateName, CurrentSchemaVersion); err != nil {
		return fmt.Errorf("reset checkpoint state: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reset tx: %w", err)
	}
	r.recovery = nil
	return nil
}

// The retained monitoring projection and public archive format omit raw Auth.ID
// A destructive reset cannot reuse the retained canonical rows.
func requireCompleteRawSource(tx *sql.Tx) error {
	hasDurableEvidence, err := sqliterepo.HasDurableArchiveDeletionEvidence(tx)
	if err != nil {
		return fmt.Errorf("inspect canonical identity replay source: %w", err)
	}
	if hasDurableEvidence {
		return errors.New("cannot rebuild canonical identity projection: historical raw usage events have been archived and deleted; complete identity evidence is required")
	}
	orphanedArchived, err := sqliterepo.OrphanedArchivedProjectionExists(tx)
	if err != nil {
		return err
	}
	if orphanedArchived {
		return errors.New("cannot rebuild canonical identity projection: historical raw usage events have been archived and deleted; complete identity evidence is required")
	}
	return nil
}

func sanitizeError(msg string) string {
	cleaned := usage.FailSummaryFromBody(msg)
	if len(cleaned) > maxErrorBytes {
		cleaned = cleaned[:maxErrorBytes]
	}
	return strings.TrimSpace(cleaned)
}
