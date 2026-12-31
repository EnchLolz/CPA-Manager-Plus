package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"slices"
	"strings"
	"time"
)

const (
	// LegacyIdentityArchiveGapReason identifies pre-upgrade 1.x archived raw
	// deletions that predated v2 canonical identity projection.
	LegacyIdentityArchiveGapReason = "legacy_archive_gap"

	// LegacyArchiveGapStatePending indicates an upgraded store has not yet been
	// finalized for pre-upgrade legacy archive gap eligibility.
	LegacyArchiveGapStatePending = ""
	// LegacyArchiveGapStateNone permanently records that an upgraded store had
	// no pre-upgrade 1.x archived raw deletions (or used deferred copy-in), so
	// post-upgrade v2 deletions can never be sealed as a legacy gap.
	LegacyArchiveGapStateNone = "none"
	// LegacyArchiveGapStateSealed permanently records that pre-upgrade 1.x
	// archived raw deletions were sealed into gateway_usage_identity_legacy_archive_gap.
	LegacyArchiveGapStateSealed = "sealed"

	legacyArchiveGapSourceKind     = "upgraded-legacy"
	legacyArchiveGapSchemaVersion  = 1
	legacyArchiveGapRequiredDomain = "source_copy"
	legacyArchiveGapStateName      = "canonical_identity_v1"
	legacyArchiveGapProjectionVer  = 1

	createLegacyIdentityArchiveGapTable = `create table if not exists ` + GatewayUsageIdentityLegacyArchiveGapTable + ` (
			id integer primary key check(id = 1),
			schema_version integer not null check(schema_version = 1),
			reason text not null check(reason = 'legacy_archive_gap'),
			source_kind text not null check(source_kind = 'upgraded-legacy'),
			backup_manifest_sha256 text not null check(length(trim(backup_manifest_sha256)) > 0),
			source_fingerprint_after text not null check(length(trim(source_fingerprint_after)) > 0),
			deleted_ref_count integer not null check(deleted_ref_count > 0),
			min_event_id integer not null check(min_event_id > 0),
			max_event_id integer not null check(max_event_id >= min_event_id),
			min_timestamp_ms integer not null check(min_timestamp_ms > 0),
			max_timestamp_ms integer not null check(max_timestamp_ms >= min_timestamp_ms),
			max_raw_deleted_at_ms integer not null check(max_raw_deleted_at_ms > 0),
			refs_digest text not null check(length(refs_digest) = 64 and refs_digest not glob '*[^0-9a-f]*'),
			sealed_at_ms integer not null check(sealed_at_ms > 0)
		)`
)

var (
	ErrLegacyArchiveGapInvalid    = errors.New("legacy_archive_gap_invalid")
	ErrLegacyArchiveGapProvenance = errors.New("legacy_archive_gap_provenance_mismatch")
	ErrLegacyArchiveGapMismatch   = errors.New("legacy_archive_gap_mismatch")
)

// LegacyIdentityArchiveGap is the immutable, provenance-bound seal describing
// pre-upgrade 1.x archived raw deletions that occurred before v2 canonical
// identity projection existed.
type LegacyIdentityArchiveGap struct {
	SchemaVersion          int
	Reason                 string
	SourceKind             string
	BackupManifestSHA256   string
	SourceFingerprintAfter string
	DeletedRefCount        int64
	MinEventID             int64
	MaxEventID             int64
	MinTimestampMS         int64
	MaxTimestampMS         int64
	MaxRawDeletedAtMS      int64
	RefsDigest             string
	SealedAtMS             int64
}

type legacyGapQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Validate checks internal field invariants of a sealed legacy archive gap.
func (g LegacyIdentityArchiveGap) Validate() error {
	if g.SchemaVersion != legacyArchiveGapSchemaVersion ||
		g.Reason != LegacyIdentityArchiveGapReason ||
		g.SourceKind != legacyArchiveGapSourceKind ||
		strings.TrimSpace(g.BackupManifestSHA256) == "" ||
		strings.TrimSpace(g.SourceFingerprintAfter) == "" ||
		g.DeletedRefCount <= 0 ||
		g.MinEventID <= 0 ||
		g.MaxEventID < g.MinEventID ||
		g.MinTimestampMS <= 0 ||
		g.MaxTimestampMS < g.MinTimestampMS ||
		g.MaxRawDeletedAtMS <= 0 ||
		!isLowercaseSHA256Hex(g.RefsDigest) ||
		g.SealedAtMS <= 0 {
		return ErrLegacyArchiveGapInvalid
	}
	return nil
}

// AppendLegacyArchiveGapRefDigest appends one deleted archive reference to the
// running SHA-256 digest using length-prefixed framing so strings cannot collide.
func AppendLegacyArchiveGapRefDigest(h hash.Hash, eventHash, runID string, segmentSequence int, rawEventID, timestampMS, rawDeletedAtMS int64) {
	_, _ = fmt.Fprintf(h, "%d:%s|%d:%s|%d|%d|%d|%d\n",
		len(eventHash), eventHash,
		len(runID), runID,
		segmentSequence, rawEventID, timestampMS, rawDeletedAtMS,
	)
}

// LegacyIdentityArchiveGapExists reports whether a sealed legacy archive gap
// singleton row (id = 1) is present.
func LegacyIdentityArchiveGapExists(queryer RowQueryer) (bool, error) {
	var tableExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = ?`,
		GatewayUsageIdentityLegacyArchiveGapTable,
	).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect legacy archive gap table: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var exists int
	if err := queryer.QueryRow(
		`select exists (select 1 from ` + GatewayUsageIdentityLegacyArchiveGapTable + ` where id = 1)`,
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("inspect legacy archive gap row: %w", err)
	}
	return exists != 0, nil
}

// LegacyIdentityArchiveGapMarkerSealed reports whether upgrade_operations (id = 1)
// durably records legacy_archive_gap_state = 'sealed'.
func LegacyIdentityArchiveGapMarkerSealed(queryer RowQueryer) (bool, error) {
	var tableExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = 'upgrade_operations'`,
	).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect upgrade_operations table: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var colExists int
	if err := queryer.QueryRow(
		`select exists (select 1 from pragma_table_info('upgrade_operations') where name = 'legacy_archive_gap_state')`,
	).Scan(&colExists); err != nil {
		return false, fmt.Errorf("inspect upgrade_operations legacy_archive_gap_state column: %w", err)
	}
	if colExists == 0 {
		return false, nil
	}
	var sealed int
	if err := queryer.QueryRow(
		`select exists (select 1 from upgrade_operations where id = 1 and legacy_archive_gap_state = ?)`,
		LegacyArchiveGapStateSealed,
	).Scan(&sealed); err != nil {
		return false, fmt.Errorf("inspect legacy_archive_gap_state marker: %w", err)
	}
	return sealed != 0, nil
}

func legacyArchiveGapMarkerSealed(ctx context.Context, q legacyGapQueryer) (bool, error) {
	var tableExists int
	if err := q.QueryRowContext(ctx,
		`select count(*) from sqlite_master where type = 'table' and name = 'upgrade_operations'`,
	).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect upgrade_operations table: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var colExists int
	if err := q.QueryRowContext(ctx,
		`select exists (select 1 from pragma_table_info('upgrade_operations') where name = 'legacy_archive_gap_state')`,
	).Scan(&colExists); err != nil {
		return false, fmt.Errorf("inspect upgrade_operations legacy_archive_gap_state column: %w", err)
	}
	if colExists == 0 {
		return false, nil
	}
	var sealed int
	if err := q.QueryRowContext(ctx,
		`select exists (select 1 from upgrade_operations where id = 1 and legacy_archive_gap_state = ?)`,
		LegacyArchiveGapStateSealed,
	).Scan(&sealed); err != nil {
		return false, fmt.Errorf("inspect legacy_archive_gap_state marker: %w", err)
	}
	return sealed != 0, nil
}

// LoadLegacyIdentityArchiveGap reads the sealed legacy archive gap row if present.
// When the table or singleton row does not exist, it returns (nil, nil).
func LoadLegacyIdentityArchiveGap(ctx context.Context, q legacyGapQueryer) (*LegacyIdentityArchiveGap, error) {
	var tableExists int
	if err := q.QueryRowContext(ctx,
		`select count(*) from sqlite_master where type = 'table' and name = ?`,
		GatewayUsageIdentityLegacyArchiveGapTable,
	).Scan(&tableExists); err != nil {
		return nil, fmt.Errorf("inspect legacy archive gap table: %w", err)
	}
	if tableExists == 0 {
		return nil, nil
	}
	var g LegacyIdentityArchiveGap
	err := q.QueryRowContext(ctx, `select
		schema_version, reason, source_kind, backup_manifest_sha256,
		source_fingerprint_after, deleted_ref_count, min_event_id, max_event_id,
		min_timestamp_ms, max_timestamp_ms, max_raw_deleted_at_ms, refs_digest, sealed_at_ms
	from `+GatewayUsageIdentityLegacyArchiveGapTable+`
	where id = 1`).Scan(
		&g.SchemaVersion,
		&g.Reason,
		&g.SourceKind,
		&g.BackupManifestSHA256,
		&g.SourceFingerprintAfter,
		&g.DeletedRefCount,
		&g.MinEventID,
		&g.MaxEventID,
		&g.MinTimestampMS,
		&g.MaxTimestampMS,
		&g.MaxRawDeletedAtMS,
		&g.RefsDigest,
		&g.SealedAtMS,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read legacy archive gap: %w", err)
	}
	if err := g.Validate(); err != nil {
		return nil, err
	}
	return &g, nil
}

// LoadVerifiedLegacyIdentityArchiveGap reads the sealed legacy archive gap row
// and verifies that it matches the recorded 1.x Full Copy-In provenance in
// upgrade_operations (id = 1) and is not a deferred backfill store. Returns
// (nil, nil) when no gap row exists.
func LoadVerifiedLegacyIdentityArchiveGap(ctx context.Context, q legacyGapQueryer) (*LegacyIdentityArchiveGap, error) {
	gap, err := LoadLegacyIdentityArchiveGap(ctx, q)
	if err != nil {
		return nil, err
	}
	if gap == nil {
		sealed, markerErr := legacyArchiveGapMarkerSealed(ctx, q)
		if markerErr != nil {
			return nil, markerErr
		}
		if sealed {
			return nil, ErrLegacyArchiveGapProvenance
		}
		return nil, nil
	}
	provenance, ok, err := readUpgradeCopyInProvenance(ctx, q)
	if err != nil {
		return nil, err
	}
	if !ok ||
		provenance.isDeferred ||
		provenance.gapState != LegacyArchiveGapStateSealed ||
		provenance.sourceKind != gap.SourceKind ||
		provenance.backupManifestSHA256 != gap.BackupManifestSHA256 ||
		provenance.sourceFingerprintAfter != gap.SourceFingerprintAfter {
		return nil, ErrLegacyArchiveGapProvenance
	}
	return gap, nil
}

// VerifyLegacyIdentityArchiveGapTx verifies provenance AND the complete set of
// unprojected deleted refs in usage_archive_event_refs against every sealed
// aggregate (exact count, exact min/max event IDs, exact min/max timestamps,
// exact max raw_deleted_at_ms, and SHA-256 refs_digest) inside tx.
func VerifyLegacyIdentityArchiveGapTx(ctx context.Context, tx *sql.Tx) (*LegacyIdentityArchiveGap, error) {
	gap, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, tx)
	if err != nil {
		return nil, err
	}
	if gap == nil {
		return nil, ErrLegacyArchiveGapMismatch
	}
	rows, err := tx.QueryContext(ctx, `select
		a.event_hash, a.run_id, a.segment_sequence, a.raw_event_id, a.timestamp_ms, a.raw_deleted_at_ms,
		l.event_hash is not null and l.raw_event_id is null,
		u.id is null and by_hash.id is null
	from usage_archive_event_refs a
	left join gateway_usage_identity_projection_v1 p on p.usage_event_id = a.raw_event_id
	left join gateway_usage_identity_projection_v1 p_hash on p_hash.event_hash = a.event_hash
	left join usage_event_identity_ledger l on l.event_hash = a.event_hash and l.timestamp_ms = a.timestamp_ms
	left join usage_events u on u.id = a.raw_event_id
	left join usage_events by_hash on by_hash.event_hash = a.event_hash
	where a.raw_deleted_at_ms is not null
		and p.usage_event_id is null
		and p_hash.usage_event_id is null
	order by a.event_hash asc`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	digest := sha256.New()
	var (
		count             int64
		obsMinEventID     int64
		obsMaxEventID     int64
		obsMinTimestampMS int64
		obsMaxTimestampMS int64
		obsMaxDeletedAtMS int64
	)
	for rows.Next() {
		var eventHash, runID string
		var segmentSeq int
		var rawEventID, timestampMS, rawDeletedAtMS int64
		var detached, absent bool
		if err := rows.Scan(
			&eventHash, &runID, &segmentSeq, &rawEventID, &timestampMS, &rawDeletedAtMS,
			&detached, &absent,
		); err != nil {
			return nil, err
		}
		if !detached || !absent ||
			eventHash == "" || runID == "" || segmentSeq <= 0 ||
			rawEventID < gap.MinEventID || rawEventID > gap.MaxEventID ||
			timestampMS < gap.MinTimestampMS || timestampMS > gap.MaxTimestampMS ||
			rawDeletedAtMS <= 0 || rawDeletedAtMS > gap.MaxRawDeletedAtMS {
			return nil, ErrLegacyArchiveGapMismatch
		}
		if count == 0 {
			obsMinEventID = rawEventID
			obsMaxEventID = rawEventID
			obsMinTimestampMS = timestampMS
			obsMaxTimestampMS = timestampMS
			obsMaxDeletedAtMS = rawDeletedAtMS
		} else {
			if rawEventID < obsMinEventID {
				obsMinEventID = rawEventID
			}
			if rawEventID > obsMaxEventID {
				obsMaxEventID = rawEventID
			}
			if timestampMS < obsMinTimestampMS {
				obsMinTimestampMS = timestampMS
			}
			if timestampMS > obsMaxTimestampMS {
				obsMaxTimestampMS = timestampMS
			}
			if rawDeletedAtMS > obsMaxDeletedAtMS {
				obsMaxDeletedAtMS = rawDeletedAtMS
			}
		}
		count++
		if count > gap.DeletedRefCount {
			return nil, ErrLegacyArchiveGapMismatch
		}
		AppendLegacyArchiveGapRefDigest(digest, eventHash, runID, segmentSeq, rawEventID, timestampMS, rawDeletedAtMS)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count != gap.DeletedRefCount ||
		obsMinEventID != gap.MinEventID ||
		obsMaxEventID != gap.MaxEventID ||
		obsMinTimestampMS != gap.MinTimestampMS ||
		obsMaxTimestampMS != gap.MaxTimestampMS ||
		obsMaxDeletedAtMS != gap.MaxRawDeletedAtMS ||
		hex.EncodeToString(digest.Sum(nil)) != gap.RefsDigest {
		return nil, ErrLegacyArchiveGapMismatch
	}
	return gap, nil
}

// SealLegacyIdentityArchiveGapAtCopyIn finalizes the pre-upgrade legacy archive
// gap decision during Full Copy-In before database publication. If pre-upgrade
// deleted archive refs exist and satisfy all integrity checks, it seals them
// and marks upgrade_operations.legacy_archive_gap_state = 'sealed'. If no
// deleted archive refs exist, it marks legacy_archive_gap_state = 'none' so
// later post-upgrade v2 deletions can never be retroactively sealed.
func SealLegacyIdentityArchiveGapAtCopyIn(ctx context.Context, db *sql.DB, sealedAtMS int64) (bool, error) {
	return sealLegacyIdentityArchiveGap(ctx, db, sealedAtMS, true)
}

// SealLegacyIdentityArchiveGapIfEligible atomically seals pre-upgrade 1.x
// archived raw deletions into gateway_usage_identity_legacy_archive_gap when
// every strict upgrade and uninitialized-projection precondition holds.
func SealLegacyIdentityArchiveGapIfEligible(ctx context.Context, db *sql.DB, sealedAtMS int64) (bool, error) {
	return sealLegacyIdentityArchiveGap(ctx, db, sealedAtMS, true)
}

// MarkNoLegacyIdentityArchiveGap permanently closes legacy archive gap sealing
// on an upgraded store (used by Deferred Copy-In, which requires empty 1.x
// archive tables).
func MarkNoLegacyIdentityArchiveGap(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	var hasGap int
	if err := conn.QueryRowContext(ctx,
		`select exists (select 1 from `+GatewayUsageIdentityLegacyArchiveGapTable+` where id = 1)`,
	).Scan(&hasGap); err != nil {
		return fmt.Errorf("check legacy archive gap before closing: %w", err)
	}
	if hasGap != 0 {
		return ErrLegacyArchiveGapInvalid
	}
	if _, err := conn.ExecContext(ctx, `update upgrade_operations
		set legacy_archive_gap_state = ?
		where id = 1 and legacy_archive_gap_state = ''`, LegacyArchiveGapStateNone); err != nil {
		return fmt.Errorf("record legacy_archive_gap_state=none: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit legacy_archive_gap_state=none: %w", err)
	}
	committed = true
	return nil
}

// MarkNoLegacyIdentityArchiveGapTx permanently records that an upgraded store
// has no legacy archive gap once canonical projection publishes a non-negative
// binding revision without a sealed gap.
func MarkNoLegacyIdentityArchiveGapTx(ctx context.Context, tx *sql.Tx) error {
	var tableExists int
	if err := tx.QueryRowContext(ctx,
		`select count(*) from sqlite_master where type = 'table' and name = 'upgrade_operations'`,
	).Scan(&tableExists); err != nil {
		return fmt.Errorf("inspect upgrade_operations table: %w", err)
	}
	if tableExists == 0 {
		return nil
	}
	hasGap, err := LegacyIdentityArchiveGapExists(tx)
	if err != nil {
		return err
	}
	if hasGap {
		return nil
	}
	sealed, err := legacyArchiveGapMarkerSealed(ctx, tx)
	if err != nil {
		return err
	}
	if sealed {
		return ErrLegacyArchiveGapProvenance
	}
	if _, err := tx.ExecContext(ctx, `update upgrade_operations
		set legacy_archive_gap_state = ?
		where id = 1 and legacy_archive_gap_state = ''`, LegacyArchiveGapStateNone); err != nil {
		return fmt.Errorf("close legacy_archive_gap_state on projection commit: %w", err)
	}
	return nil
}

func sealLegacyIdentityArchiveGap(ctx context.Context, db *sql.DB, sealedAtMS int64, allowSealing bool) (bool, error) {
	if db == nil {
		return false, nil
	}
	if sealedAtMS <= 0 {
		sealedAtMS = time.Now().UnixMilli()
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	// 1. Immutable once sealed.
	var alreadySealed int
	if err := conn.QueryRowContext(ctx,
		`select exists (select 1 from `+GatewayUsageIdentityLegacyArchiveGapTable+` where id = 1)`,
	).Scan(&alreadySealed); err != nil {
		return false, fmt.Errorf("check legacy archive gap presence: %w", err)
	}
	if alreadySealed != 0 {
		return false, nil
	}

	// 2. Require proven 1.x Copy-In provenance in upgrade_operations whose
	//    legacy_archive_gap_state has not already been finalized.
	provenance, ok, err := readUpgradeCopyInProvenance(ctx, conn)
	if err != nil {
		return false, err
	}
	if !ok || provenance.gapState != LegacyArchiveGapStatePending {
		return false, nil
	}

	// 3. Deferred Copy-In requires empty 1.x archive tables and can never seal
	//    a legacy archive gap; permanently close its state to 'none'.
	if provenance.isDeferred {
		if _, err := conn.ExecContext(ctx, `update upgrade_operations
			set legacy_archive_gap_state = ?
			where id = 1 and legacy_archive_gap_state = ''`, LegacyArchiveGapStateNone); err != nil {
			return false, fmt.Errorf("close deferred legacy_archive_gap_state: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return false, fmt.Errorf("commit deferred legacy_archive_gap_state: %w", err)
		}
		committed = true
		return false, nil
	}

	// 4. Inspect whether deleted archive refs exist. When none exist, close
	//    legacy_archive_gap_state to 'none' so later v2 deletions can never be
	//    retroactively sealed on restart.
	var hasDeleted int
	if err := conn.QueryRowContext(ctx,
		`select exists (select 1 from usage_archive_event_refs where raw_deleted_at_ms is not null)`,
	).Scan(&hasDeleted); err != nil {
		return false, fmt.Errorf("inspect deleted archive refs for legacy gap: %w", err)
	}
	if hasDeleted == 0 {
		if _, err := conn.ExecContext(ctx, `update upgrade_operations
			set legacy_archive_gap_state = ?
			where id = 1 and legacy_archive_gap_state = ''`, LegacyArchiveGapStateNone); err != nil {
			return false, fmt.Errorf("close empty legacy_archive_gap_state: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return false, fmt.Errorf("commit empty legacy_archive_gap_state: %w", err)
		}
		committed = true
		return false, nil
	}

	// 5. On Migrate, never auto-seal if canonical projection tables were missing
	//    and just recreated empty by Migrate (damaged/partially restored v2 store).
	//    Persist the refusal so subsequent restarts can never seal post-upgrade
	//    deletions either.
	if !allowSealing {
		return false, closePendingLegacyGapState(ctx, conn, &committed, "damaged canonical projection tables")
	}

	// 6. Require an uninitialized canonical identity checkpoint that has never
	//    completed a batch (finished_at_ms IS NULL; status 'pending' right after
	//    CopyIn or 'error' on a pre-fix v2.0.0-rc.2/rc.3 database). If projection
	//    has already initialized or completed, permanently close eligibility.
	var status string
	var lastProcessed, processedEvents, bindingRevision int64
	var finishedAtMS sql.NullInt64
	err = conn.QueryRowContext(ctx, `select
		status, last_processed_event_id, processed_events, binding_revision, finished_at_ms
	from `+GatewayUsageIdentityProjectionStateTable+`
	where state_name = ? and schema_version = ?`,
		legacyArchiveGapStateName, legacyArchiveGapProjectionVer,
	).Scan(&status, &lastProcessed, &processedEvents, &bindingRevision, &finishedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, closePendingLegacyGapState(ctx, conn, &committed, "missing projection state row")
	}
	if err != nil {
		return false, fmt.Errorf("read canonical projection state for legacy gap: %w", err)
	}
	if bindingRevision != -1 || lastProcessed != 0 || processedEvents != 0 || finishedAtMS.Valid ||
		(status != "pending" && status != "error") {
		return false, closePendingLegacyGapState(ctx, conn, &committed, "already-initialized projection state")
	}

	// 7. Require an empty canonical projection table. Existing projections mean
	//    v2 projection already ran; permanently close legacy gap eligibility.
	var hasProjections int
	if err := conn.QueryRowContext(ctx,
		`select exists (select 1 from `+GatewayUsageIdentityProjectionTable+`)`,
	).Scan(&hasProjections); err != nil {
		return false, fmt.Errorf("inspect canonical projections for legacy gap: %w", err)
	}
	if hasProjections != 0 {
		return false, closePendingLegacyGapState(ctx, conn, &committed, "existing canonical projections")
	}

	// 8. Stream and validate every deleted archive ref in deterministic order.
	rows, err := conn.QueryContext(ctx, `select
		a.event_hash, a.run_id, a.segment_sequence, a.raw_event_id, a.timestamp_ms, a.raw_deleted_at_ms,
		l.event_hash is not null and l.raw_event_id is null,
		u.id is null and by_hash.id is null
	from usage_archive_event_refs a
	left join usage_event_identity_ledger l on l.event_hash = a.event_hash and l.timestamp_ms = a.timestamp_ms
	left join usage_events u on u.id = a.raw_event_id
	left join usage_events by_hash on by_hash.event_hash = a.event_hash
	where a.raw_deleted_at_ms is not null
	order by a.event_hash asc`)
	if err != nil {
		return false, fmt.Errorf("scan deleted archive refs for legacy gap: %w", err)
	}

	digest := sha256.New()
	var (
		count             int64
		minEventID        int64
		maxEventID        int64
		minTimestampMS    int64
		maxTimestampMS    int64
		maxRawDeletedAtMS int64
		valid             = true
	)
	for rows.Next() {
		var eventHash, runID string
		var segmentSeq int
		var rawEventID, timestampMS, rawDeletedAtMS int64
		var detached, absent bool
		if err := rows.Scan(
			&eventHash, &runID, &segmentSeq, &rawEventID, &timestampMS, &rawDeletedAtMS,
			&detached, &absent,
		); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("scan deleted archive ref row for legacy gap: %w", err)
		}
		if !detached || !absent ||
			eventHash == "" || runID == "" || segmentSeq <= 0 ||
			rawEventID <= 0 || timestampMS <= 0 || rawDeletedAtMS <= 0 {
			valid = false
			break
		}
		if count == 0 {
			minEventID = rawEventID
			maxEventID = rawEventID
			minTimestampMS = timestampMS
			maxTimestampMS = timestampMS
			maxRawDeletedAtMS = rawDeletedAtMS
		} else {
			if rawEventID < minEventID {
				minEventID = rawEventID
			}
			if rawEventID > maxEventID {
				maxEventID = rawEventID
			}
			if timestampMS < minTimestampMS {
				minTimestampMS = timestampMS
			}
			if timestampMS > maxTimestampMS {
				maxTimestampMS = timestampMS
			}
			if rawDeletedAtMS > maxRawDeletedAtMS {
				maxRawDeletedAtMS = rawDeletedAtMS
			}
		}
		count++
		AppendLegacyArchiveGapRefDigest(digest, eventHash, runID, segmentSeq, rawEventID, timestampMS, rawDeletedAtMS)
	}
	readErr := rows.Err()
	closeErr := rows.Close()
	if readErr != nil {
		return false, fmt.Errorf("iterate deleted archive refs for legacy gap: %w", readErr)
	}
	if closeErr != nil {
		return false, fmt.Errorf("close deleted archive refs for legacy gap: %w", closeErr)
	}
	if !valid || count == 0 {
		return false, nil
	}

	refsDigest := hex.EncodeToString(digest.Sum(nil))
	if _, err := conn.ExecContext(ctx, `insert into `+GatewayUsageIdentityLegacyArchiveGapTable+` (
		id, schema_version, reason, source_kind, backup_manifest_sha256,
		source_fingerprint_after, deleted_ref_count, min_event_id, max_event_id,
		min_timestamp_ms, max_timestamp_ms, max_raw_deleted_at_ms, refs_digest, sealed_at_ms
	) values (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		legacyArchiveGapSchemaVersion,
		LegacyIdentityArchiveGapReason,
		provenance.sourceKind,
		provenance.backupManifestSHA256,
		provenance.sourceFingerprintAfter,
		count,
		minEventID,
		maxEventID,
		minTimestampMS,
		maxTimestampMS,
		maxRawDeletedAtMS,
		refsDigest,
		sealedAtMS,
	); err != nil {
		return false, fmt.Errorf("persist legacy archive gap seal: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `update upgrade_operations
		set legacy_archive_gap_state = ?
		where id = 1`, LegacyArchiveGapStateSealed); err != nil {
		return false, fmt.Errorf("mark legacy_archive_gap_state=sealed: %w", err)
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return false, fmt.Errorf("commit legacy archive gap seal: %w", err)
	}
	committed = true
	return true, nil
}

func closePendingLegacyGapState(ctx context.Context, conn *sql.Conn, committed *bool, reason string) error {
	if _, err := conn.ExecContext(ctx, `update upgrade_operations
		set legacy_archive_gap_state = ?
		where id = 1 and legacy_archive_gap_state = ''`, LegacyArchiveGapStateNone); err != nil {
		return fmt.Errorf("close legacy_archive_gap_state (%s): %w", reason, err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit legacy_archive_gap_state (%s): %w", reason, err)
	}
	*committed = true
	return nil
}

type upgradeCopyInProvenance struct {
	sourceKind             string
	sourceFingerprintAfter string
	backupManifestSHA256   string
	gapState               string
	isDeferred             bool
}

func readUpgradeCopyInProvenance(ctx context.Context, q legacyGapQueryer) (upgradeCopyInProvenance, bool, error) {
	var tableExists int
	if err := q.QueryRowContext(ctx,
		`select count(*) from sqlite_master where type = 'table' and name = 'upgrade_operations'`,
	).Scan(&tableExists); err != nil {
		return upgradeCopyInProvenance{}, false, fmt.Errorf("inspect upgrade_operations table: %w", err)
	}
	if tableExists == 0 {
		return upgradeCopyInProvenance{}, false, nil
	}
	var sourceKind, beforeFP, afterFP, backupSHA, domainsRaw, gapState sql.NullString
	err := q.QueryRowContext(ctx, `select
		source_kind, source_fingerprint_before, source_fingerprint_after,
		backup_manifest_sha256, domains_done, legacy_archive_gap_state
	from upgrade_operations where id = 1`).Scan(
		&sourceKind, &beforeFP, &afterFP, &backupSHA, &domainsRaw, &gapState,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return upgradeCopyInProvenance{}, false, nil
	}
	if err != nil {
		return upgradeCopyInProvenance{}, false, fmt.Errorf("read upgrade_operations provenance: %w", err)
	}
	if !sourceKind.Valid || sourceKind.String != legacyArchiveGapSourceKind ||
		!beforeFP.Valid || strings.TrimSpace(beforeFP.String) == "" ||
		!afterFP.Valid || strings.TrimSpace(afterFP.String) == "" ||
		!backupSHA.Valid || strings.TrimSpace(backupSHA.String) == "" ||
		!domainsRaw.Valid {
		return upgradeCopyInProvenance{}, false, nil
	}
	var domains []string
	if err := json.Unmarshal([]byte(domainsRaw.String), &domains); err != nil {
		return upgradeCopyInProvenance{}, false, nil
	}
	if !slices.Contains(domains, legacyArchiveGapRequiredDomain) {
		return upgradeCopyInProvenance{}, false, nil
	}
	isDeferred, err := hasDeferredHistoricalBackfillRow(ctx, q)
	if err != nil {
		return upgradeCopyInProvenance{}, false, err
	}
	return upgradeCopyInProvenance{
		sourceKind:             sourceKind.String,
		sourceFingerprintAfter: afterFP.String,
		backupManifestSHA256:   backupSHA.String,
		gapState:               gapState.String,
		isDeferred:             isDeferred,
	}, true, nil
}

func hasDeferredHistoricalBackfillRow(ctx context.Context, q legacyGapQueryer) (bool, error) {
	var tableExists int
	if err := q.QueryRowContext(ctx,
		`select count(*) from sqlite_master where type = 'table' and name = 'upgrade_historical_backfill'`,
	).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect upgrade_historical_backfill table: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var exists int
	if err := q.QueryRowContext(ctx,
		`select exists (select 1 from upgrade_historical_backfill)`,
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("inspect upgrade_historical_backfill row: %w", err)
	}
	return exists != 0, nil
}

// inspectPreMigrationLegacyArchiveGapEligibility evaluates whether an existing
// database ALREADY has the exact pre-migration stuck canonical checkpoint shape
// before any DDL or migration normalization runs. Any missing table/column,
// missing/already-completed/corrupt checkpoint, or non-empty projection table
// permanently disqualifies Migrate from auto-sealing.
func inspectPreMigrationLegacyArchiveGapEligibility(db *sql.DB) (bool, error) {
	var count int
	if err := db.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name in (?, ?)`,
		GatewayUsageIdentityProjectionTable,
		GatewayUsageIdentityProjectionStateTable,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("inspect pre-existing canonical projection tables: %w", err)
	}
	if count != 2 {
		return false, nil
	}
	var hasBindingRevCol int
	if err := db.QueryRow(
		`select exists (select 1 from pragma_table_info('` + GatewayUsageIdentityProjectionStateTable + `') where name = 'binding_revision')`,
	).Scan(&hasBindingRevCol); err != nil {
		return false, fmt.Errorf("inspect pre-existing canonical checkpoint columns: %w", err)
	}
	if hasBindingRevCol == 0 {
		return false, nil
	}
	var status string
	var lastProcessed, processedEvents, bindingRevision int64
	var finishedAtMS sql.NullInt64
	err := db.QueryRow(`select
		status, last_processed_event_id, processed_events, binding_revision, finished_at_ms
	from `+GatewayUsageIdentityProjectionStateTable+`
	where state_name = ? and schema_version = ?`,
		legacyArchiveGapStateName, legacyArchiveGapProjectionVer,
	).Scan(&status, &lastProcessed, &processedEvents, &bindingRevision, &finishedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect pre-existing canonical checkpoint row: %w", err)
	}
	if bindingRevision != -1 || lastProcessed != 0 || processedEvents != 0 || finishedAtMS.Valid ||
		(status != "pending" && status != "error") {
		return false, nil
	}
	var hasProjections int
	if err := db.QueryRow(
		`select exists (select 1 from ` + GatewayUsageIdentityProjectionTable + `)`,
	).Scan(&hasProjections); err != nil {
		return false, fmt.Errorf("inspect pre-existing canonical projections: %w", err)
	}
	return hasProjections == 0, nil
}

func ensureGatewayUsageIdentityLegacyArchiveGap(ctx context.Context, db *sql.DB, allowSealing bool) error {
	_, err := sealLegacyIdentityArchiveGap(ctx, db, time.Now().UnixMilli(), allowSealing)
	return err
}

func isLowercaseSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
