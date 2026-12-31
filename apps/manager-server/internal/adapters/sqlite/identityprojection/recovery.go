package identityprojection

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
)

type recoveryPhase int

const (
	verifyArchive recoveryPhase = iota
	verifyProjections
	replayRetained
)

// Only the final transaction publishes a new checkpoint. This cursor is a
// disposable optimization: on restart repeat both proofs and idempotent writes.
type recoveryProgress struct {
	revision, previous, checkpoint, target int64
	phase                                  recoveryPhase
	fullRebuild                            bool
	hasRefCursor, hasRowCursor             bool
	refCursor                              string
	rowCursor, rawCursor                   int64
	archived, verified, processed          int64
	legacyGap                                                        *sqliterepo.LegacyIdentityArchiveGap
	legacyDigestState                                                []byte
	legacyGapCount                                                   int64
	legacyMinEventID, legacyMaxEventID                               int64
	legacyMinTimestampMS, legacyMaxTimestampMS, legacyMaxDeletedAtMS int64
	archivedRowsDigestState                                          []byte
	archivedRowsDigest                                               string
	retainedRowsDigestState                                          []byte
	retainedRowsDigest                                               string
}

func (p recoveryProgress) matches(s ports.State, previous, current int64, gap *sqliterepo.LegacyIdentityArchiveGap) bool {
	return p.revision == current && p.previous == previous && p.checkpoint == s.LastProcessedEventID && legacyGapsEqual(p.legacyGap, gap)
}

func legacyGapsEqual(a, b *sqliterepo.LegacyIdentityArchiveGap) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func validateRecoveryCheckpoint(p recoveryProgress, s ports.State) error {
	if p.legacyGap == nil {
		if p.previous < 0 || p.checkpoint <= 0 || s.ProcessedEvents <= 0 {
			return fmt.Errorf("%w: no trusted identity checkpoint", ports.ErrArchiveEvidence)
		}
		return nil
	}
	// A provenance-bound 1.x legacy archive gap permits either the initial
	// post-upgrade bootstrap from an uninitialized checkpoint or a steady-state
	// recovery whose checkpoint already covers the sealed legacy gap boundary.
	if p.previous == -1 && p.checkpoint == 0 && s.ProcessedEvents == 0 {
		return nil
	}
	if p.previous >= 0 && p.checkpoint >= p.legacyGap.MaxEventID && s.ProcessedEvents >= 0 {
		return nil
	}
	return fmt.Errorf("%w: no trusted identity checkpoint", ports.ErrArchiveEvidence)
}

// CatchUp acquired a write lock before reading the revision and checkpoint.
// Each page therefore runs against that revision through commit. The old
// revision stays in SQLite until the final batch commits, preventing archive
// deletion and cross-revision reads while status is pending or backfilling.
func (r *repository) recoverBatch(ctx context.Context, tx *sql.Tx, p recoveryProgress, s ports.State, limit int, nowMS int64) (result ports.CatchUpResult, err error) {
	defer func() {
		if err != nil && !sqliteutil.IsBusyError(err) {
			r.recovery = nil
		}
	}()
	if !p.fullRebuild {
		if err = validateRecoveryCheckpoint(p, s); err != nil {
			return result, err
		}
	}
	if p.target == 0 {
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM usage_events`).Scan(&p.target); err != nil {
			return result, err
		}
		p.target = max(p.target, p.checkpoint)
		if p.legacyGap != nil {
			p.target = max(p.target, p.legacyGap.MaxEventID)
		}
		if !p.fullRebuild {
			if p.legacyGap != nil {
				log.Printf("[canonical-projection] preserved replay started (legacy_archive_gap=%d): previous_revision=%d target_revision=%d target_event_id=%d",
					p.legacyGap.DeletedRefCount, p.previous, p.revision, p.target)
			} else {
				log.Printf("[canonical-projection] preserved replay started: previous_revision=%d target_revision=%d target_event_id=%d", p.previous, p.revision, p.target)
			}
		}
	}
	remaining := limit
	status := "pending"
	for remaining > 0 {
		switch p.phase {
		case verifyArchive:
			if err = p.verifyRefs(ctx, tx, s, &remaining); err != nil {
				return result, err
			}
		case verifyProjections:
			if err = p.verifyRows(ctx, tx, &remaining); err != nil {
				return result, err
			}
		case replayRetained:
			status = "backfilling"
			batch, readErr := readEvents(ctx, tx, p.rawCursor, p.target, remaining+1)
			if readErr != nil {
				return result, readErr
			}
			hasMore := len(batch) > remaining
			if hasMore {
				batch = batch[:remaining]
			}
			if err = p.replayRetainedBatch(ctx, tx, batch, nowMS, hasMore); err != nil {
				return result, err
			}
			if len(batch) > 0 {
				p.rawCursor = batch[len(batch)-1].UsageEventID
				p.processed += int64(len(batch))
				result.Processed += len(batch)
				remaining -= len(batch)
			}
			if !hasMore {
				if !p.fullRebuild {
					if p.legacyGap != nil {
						verifiedGap, verifyErr := sqliterepo.VerifyLegacyIdentityArchiveGapTx(ctx, tx)
						if verifyErr != nil {
							return result, fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, verifyErr)
						}
						if !legacyGapsEqual(verifiedGap, p.legacyGap) {
							return result, fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, sqliterepo.ErrLegacyArchiveGapMismatch)
						}
					}
					if verifyErr := p.verifyPublicationSnapshot(ctx, tx); verifyErr != nil {
						return result, verifyErr
					}
				} else {
					detachedLedger, ledgerErr := sqliterepo.DetachedIdentityLedgerExists(tx)
					if ledgerErr != nil {
						return result, fmt.Errorf("inspect detached identity ledger: %w", ledgerErr)
					}
					if detachedLedger {
						return result, fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
					}
					orphanedArchived, orphanErr := sqliterepo.OrphanedArchivedProjectionExists(tx)
					if orphanErr != nil {
						return result, orphanErr
					}
					if orphanedArchived {
						return result, fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
					}
				}
				if verifyErr := p.verifyRetainedPublicationSnapshot(ctx, tx); verifyErr != nil {
					return result, verifyErr
				}
				var latest int64
				if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM usage_events`).Scan(&latest); err != nil {
					return result, err
				}
				s.LastProcessedEventID = p.target
				s.TargetEventID = max(p.target, latest)
				s.ProcessedEvents = p.processed + p.verified
				result.Rebuilt = p.fullRebuild || p.previous >= 0
				result, err = finishBatch(ctx, tx, s, p.revision, latest, nowMS, result)
				if err == nil {
					r.recovery = nil
					if !p.fullRebuild {
						if p.legacyGap != nil {
							log.Printf("[canonical-projection] preserved replay completed: legacy_gap=%d verified=%d retained=%d pending=%t",
								p.legacyGapCount, p.verified, p.processed, result.Pending)
						} else {
							log.Printf("[canonical-projection] preserved replay completed: verified=%d retained=%d pending=%t", p.verified, p.processed, result.Pending)
						}
					}
				}
				return result, err
			}
			remaining = 0
		}
	}
	// Keep an existing error status and last_error intact while pure evidence
	// verification is still running so multi-batch periodic retries of a large
	// failing archive never flap error -> pending -> error.
	if status == "pending" && s.Status == "error" {
		if _, err = tx.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state
		SET updated_at_ms=? WHERE state_name=? AND schema_version=?`, nowMS, StateName, CurrentSchemaVersion); err != nil {
			return result, err
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE gateway_usage_identity_projection_state
		SET status=?,updated_at_ms=?,finished_at_ms=NULL,last_error=NULL WHERE state_name=? AND schema_version=?`, status, nowMS, StateName, CurrentSchemaVersion); err != nil {
			return result, err
		}
	}
	if err = tx.Commit(); err != nil {
		return ports.CatchUpResult{}, err
	}
	r.recovery = &p
	if p.fullRebuild {
		result.LastProcessedEventID = p.rawCursor
		result.Rebuilt = true
	} else {
		result.LastProcessedEventID = p.checkpoint
	}
	result.TargetEventID = p.target
	result.Pending = true
	return result, nil
}
