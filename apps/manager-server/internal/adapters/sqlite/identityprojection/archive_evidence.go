package identityprojection

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding"
	"encoding/hex"
	"fmt"
	"hash"

	appidentity "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityprojection"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

// Cache only within a batch: both tables may change between transactions.
type batchBindings struct {
	tx                *sql.Tx
	keys, credentials map[string][]appidentity.SourceBindingRecord
}

func newBatchBindings(tx *sql.Tx) batchBindings {
	return batchBindings{tx, make(map[string][]appidentity.SourceBindingRecord), make(map[string][]appidentity.SourceBindingRecord)}
}

func (b batchBindings) lookup(ctx context.Context, hash, authID string) ([]appidentity.SourceBindingRecord, []appidentity.SourceBindingRecord, error) {
	keys, err := b.load(ctx, b.keys, hash, `SELECT api_key_id, runtime_identity, first_seen_at_ms, COALESCE(retired_at_ms,0)
 FROM gateway_api_key_source_bindings WHERE api_key_hash = ?`)
	if err != nil {
		return nil, nil, err
	}
	creds, err := b.load(ctx, b.credentials, authID, `SELECT credential_id, runtime_identity, first_seen_at_ms, COALESCE(retired_at_ms,0)
 FROM gateway_credential_source_bindings WHERE source_auth_id = ?`)
	return keys, creds, err
}

func (b batchBindings) load(ctx context.Context, cache map[string][]appidentity.SourceBindingRecord, key, query string) ([]appidentity.SourceBindingRecord, error) {
	if records, ok := cache[key]; key == "" || ok {
		return records, nil
	}
	rows, err := b.tx.QueryContext(ctx, query, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []appidentity.SourceBindingRecord
	for rows.Next() {
		var record appidentity.SourceBindingRecord
		if err := rows.Scan(&record.CanonicalID, &record.RuntimeIdentity, &record.FirstSeenAtMS, &record.RetiredAtMS); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	cache[key] = records
	return records, nil
}

// A source ID is unique only within an archive run. Walk the event_hash primary
// key, including undeleted refs in the page limit to bound sparse scans.
func (p *recoveryProgress) verifyRefs(ctx context.Context, tx *sql.Tx, s ports.State, remaining *int) error {
	pageLimit := *remaining
	var (
		rows *sql.Rows
		err  error
	)
	if p.hasRefCursor {
		rows, err = tx.QueryContext(ctx, `SELECT a.event_hash, a.run_id, a.segment_sequence, a.raw_event_id,
			a.timestamp_ms, COALESCE(a.raw_deleted_at_ms, 0), a.raw_deleted_at_ms IS NOT NULL,
			p.usage_event_id IS NOT NULL OR p_hash.usage_event_id IS NOT NULL,
			p.usage_event_id IS NOT NULL AND p.event_hash=a.event_hash AND p.evidence_timestamp_ms=a.timestamp_ms AND p.schema_version=?,
			l.event_hash IS NOT NULL AND l.raw_event_id IS NULL,
			u.id IS NULL AND by_hash.id IS NULL
		FROM usage_archive_event_refs a
		LEFT JOIN gateway_usage_identity_projection_v1 p ON p.usage_event_id=a.raw_event_id
		LEFT JOIN gateway_usage_identity_projection_v1 p_hash ON p_hash.event_hash=a.event_hash
		LEFT JOIN usage_event_identity_ledger l ON l.event_hash=a.event_hash AND l.timestamp_ms=a.timestamp_ms
		LEFT JOIN usage_events u ON u.id=a.raw_event_id
		LEFT JOIN usage_events by_hash ON by_hash.event_hash=a.event_hash
		WHERE a.event_hash > ? ORDER BY a.event_hash LIMIT ?`, CurrentSchemaVersion, p.refCursor, pageLimit+1)
	} else {
		rows, err = tx.QueryContext(ctx, `SELECT a.event_hash, a.run_id, a.segment_sequence, a.raw_event_id,
			a.timestamp_ms, COALESCE(a.raw_deleted_at_ms, 0), a.raw_deleted_at_ms IS NOT NULL,
			p.usage_event_id IS NOT NULL OR p_hash.usage_event_id IS NOT NULL,
			p.usage_event_id IS NOT NULL AND p.event_hash=a.event_hash AND p.evidence_timestamp_ms=a.timestamp_ms AND p.schema_version=?,
			l.event_hash IS NOT NULL AND l.raw_event_id IS NULL,
			u.id IS NULL AND by_hash.id IS NULL
		FROM usage_archive_event_refs a
		LEFT JOIN gateway_usage_identity_projection_v1 p ON p.usage_event_id=a.raw_event_id
		LEFT JOIN gateway_usage_identity_projection_v1 p_hash ON p_hash.event_hash=a.event_hash
		LEFT JOIN usage_event_identity_ledger l ON l.event_hash=a.event_hash AND l.timestamp_ms=a.timestamp_ms
		LEFT JOIN usage_events u ON u.id=a.raw_event_id
		LEFT JOIN usage_events by_hash ON by_hash.event_hash=a.event_hash
		ORDER BY a.event_hash LIMIT ?`, CurrentSchemaVersion, pageLimit+1)
	}
	if err != nil {
		return err
	}
	defer rows.Close()

	var legacyDigest hash.Hash
	if p.legacyGap != nil {
		legacyDigest = sha256.New()
		if len(p.legacyDigestState) > 0 {
			unmarshaler, ok := legacyDigest.(encoding.BinaryUnmarshaler)
			if !ok {
				return fmt.Errorf("%w: legacy_archive_gap_digest_unsupported", ports.ErrArchiveEvidence)
			}
			if err := unmarshaler.UnmarshalBinary(p.legacyDigestState); err != nil {
				return fmt.Errorf("%w: legacy_archive_gap_digest_state: %w", ports.ErrArchiveEvidence, err)
			}
		}
	}

	n := 0
	hasMore := false
	for rows.Next() {
		var eventHash, runID string
		var segmentSeq int
		var rawEventID, timestampMS, rawDeletedAtMS int64
		var deleted, hasAnyProjection, projectionMatches, detached, absent bool
		if err := rows.Scan(
			&eventHash, &runID, &segmentSeq, &rawEventID, &timestampMS, &rawDeletedAtMS,
			&deleted, &hasAnyProjection, &projectionMatches, &detached, &absent,
		); err != nil {
			return err
		}
		if n == pageLimit {
			hasMore = true
			break
		}
		n++
		p.refCursor = eventHash
		p.hasRefCursor = true
		if !deleted {
			continue
		}
		if hasAnyProjection {
			if !projectionMatches {
				return fmt.Errorf("%w: archived_projection_missing_or_mismatched", ports.ErrArchiveEvidence)
			}
			if !detached || !absent {
				return fmt.Errorf("%w: archive_evidence_mismatch", ports.ErrArchiveEvidence)
			}
			p.archived++
			continue
		}
		if p.legacyGap == nil {
			return fmt.Errorf("%w: archived_projection_missing_or_mismatched", ports.ErrArchiveEvidence)
		}
		if !detached || !absent {
			return fmt.Errorf("%w: archive_evidence_mismatch", ports.ErrArchiveEvidence)
		}
		if eventHash == "" || runID == "" || segmentSeq <= 0 ||
			rawEventID < p.legacyGap.MinEventID || rawEventID > p.legacyGap.MaxEventID ||
			timestampMS < p.legacyGap.MinTimestampMS || timestampMS > p.legacyGap.MaxTimestampMS ||
			rawDeletedAtMS <= 0 || rawDeletedAtMS > p.legacyGap.MaxRawDeletedAtMS {
			return fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, sqliterepo.ErrLegacyArchiveGapMismatch)
		}
		if p.legacyGapCount == 0 {
			p.legacyMinEventID = rawEventID
			p.legacyMaxEventID = rawEventID
			p.legacyMinTimestampMS = timestampMS
			p.legacyMaxTimestampMS = timestampMS
			p.legacyMaxDeletedAtMS = rawDeletedAtMS
		} else {
			if rawEventID < p.legacyMinEventID {
				p.legacyMinEventID = rawEventID
			}
			if rawEventID > p.legacyMaxEventID {
				p.legacyMaxEventID = rawEventID
			}
			if timestampMS < p.legacyMinTimestampMS {
				p.legacyMinTimestampMS = timestampMS
			}
			if timestampMS > p.legacyMaxTimestampMS {
				p.legacyMaxTimestampMS = timestampMS
			}
			if rawDeletedAtMS > p.legacyMaxDeletedAtMS {
				p.legacyMaxDeletedAtMS = rawDeletedAtMS
			}
		}
		p.legacyGapCount++
		if p.legacyGapCount > p.legacyGap.DeletedRefCount {
			return fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, sqliterepo.ErrLegacyArchiveGapMismatch)
		}
		sqliterepo.AppendLegacyArchiveGapRefDigest(legacyDigest, eventHash, runID, segmentSeq, rawEventID, timestampMS, rawDeletedAtMS)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	*remaining -= n
	if !hasMore {
		if p.legacyGap != nil {
			if p.legacyGapCount != p.legacyGap.DeletedRefCount ||
				p.legacyMinEventID != p.legacyGap.MinEventID ||
				p.legacyMaxEventID != p.legacyGap.MaxEventID ||
				p.legacyMinTimestampMS != p.legacyGap.MinTimestampMS ||
				p.legacyMaxTimestampMS != p.legacyGap.MaxTimestampMS ||
				p.legacyMaxDeletedAtMS != p.legacyGap.MaxRawDeletedAtMS ||
				hex.EncodeToString(legacyDigest.Sum(nil)) != p.legacyGap.RefsDigest {
				return fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, sqliterepo.ErrLegacyArchiveGapMismatch)
			}
			if p.archived > 0 && (p.previous < 0 || s.ProcessedEvents <= 0) {
				return fmt.Errorf("%w: no trusted identity checkpoint", ports.ErrArchiveEvidence)
			}
		}
		if p.archived+p.legacyGapCount == 0 {
			return fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
		}
		p.legacyDigestState = nil
		p.phase = verifyProjections
		return nil
	}
	if legacyDigest != nil {
		marshaler, ok := legacyDigest.(encoding.BinaryMarshaler)
		if !ok {
			return fmt.Errorf("%w: legacy_archive_gap_digest_unsupported", ports.ErrArchiveEvidence)
		}
		stateBytes, err := marshaler.MarshalBinary()
		if err != nil {
			return fmt.Errorf("%w: legacy_archive_gap_digest_state: %w", ports.ErrArchiveEvidence, err)
		}
		p.legacyDigestState = stateBytes
	}
	return nil
}

// Reverse check. Every deleted ref matched a distinct projection above. The
// number of projections with no raw source must be exactly that count. No
// deleted source may be beyond the last trusted checkpoint.
func (p *recoveryProgress) verifyRows(ctx context.Context, tx *sql.Tx, remaining *int) error {
	pageLimit := *remaining
	var (
		rows *sql.Rows
		err  error
	)
	if p.hasRowCursor {
		rows, err = tx.QueryContext(ctx, `SELECT p.usage_event_id,p.event_hash,p.request_id,p.evidence_timestamp_ms,
			p.api_key_state,p.api_key_id,p.api_key_source_hash,p.credential_state,p.credential_id,p.credential_source_auth_id,
			p.schema_version,p.projected_at_ms,u.id IS NULL,u.event_hash IS p.event_hash AND u.timestamp_ms IS p.evidence_timestamp_ms
		FROM gateway_usage_identity_projection_v1 p LEFT JOIN usage_events u ON u.id=p.usage_event_id
		WHERE p.usage_event_id > ? ORDER BY p.usage_event_id LIMIT ?`, p.rowCursor, pageLimit+1)
	} else {
		rows, err = tx.QueryContext(ctx, `SELECT p.usage_event_id,p.event_hash,p.request_id,p.evidence_timestamp_ms,
			p.api_key_state,p.api_key_id,p.api_key_source_hash,p.credential_state,p.credential_id,p.credential_source_auth_id,
			p.schema_version,p.projected_at_ms,u.id IS NULL,u.event_hash IS p.event_hash AND u.timestamp_ms IS p.evidence_timestamp_ms
		FROM gateway_usage_identity_projection_v1 p LEFT JOIN usage_events u ON u.id=p.usage_event_id
		ORDER BY p.usage_event_id LIMIT ?`, pageLimit+1)
	}
	if err != nil {
		return err
	}
	type scannedRow struct {
		proj    ports.UsageIdentityProjection
		deleted bool
		same    bool
	}
	batch := make([]scannedRow, 0, pageLimit)
	hasMore := false
	for rows.Next() {
		var item scannedRow
		if err := rows.Scan(&item.proj.UsageEventID, &item.proj.EventHash, &item.proj.RequestID, &item.proj.EvidenceTimestampMS,
			&item.proj.APIKeyState, &item.proj.APIKeyID, &item.proj.APIKeySourceHash, &item.proj.CredentialState, &item.proj.CredentialID, &item.proj.CredentialSourceAuthID,
			&item.proj.SchemaVersion, &item.proj.ProjectedAtMS, &item.deleted, &item.same); err != nil {
			rows.Close()
			return err
		}
		if len(batch) == pageLimit {
			hasMore = true
			break
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	archivedDigest := sha256.New()
	if len(p.archivedRowsDigestState) > 0 {
		unmarshaler, ok := archivedDigest.(encoding.BinaryUnmarshaler)
		if !ok {
			return fmt.Errorf("%w: archived_projection_digest_unsupported", ports.ErrArchiveEvidence)
		}
		if err := unmarshaler.UnmarshalBinary(p.archivedRowsDigestState); err != nil {
			return fmt.Errorf("%w: archived_projection_digest_state: %w", ports.ErrArchiveEvidence, err)
		}
	}

	bindings := newBatchBindings(tx)
	for _, item := range batch {
		row := item.proj
		p.rowCursor = row.UsageEventID
		p.hasRowCursor = true
		if !item.deleted {
			if !item.same || row.UsageEventID > p.target {
				return fmt.Errorf("%w: retained_projection_mismatch", ports.ErrArchiveEvidence)
			}
			continue
		}
		if row.UsageEventID > p.checkpoint {
			return fmt.Errorf("%w: archived_projection_beyond_checkpoint", ports.ErrArchiveEvidence)
		}
		keys, creds, err := bindings.lookup(ctx, row.APIKeySourceHash, row.CredentialSourceAuthID)
		if err != nil {
			return err
		}
		if err := appidentity.CheckArchivedMapping(row, keys, creds); err != nil {
			return fmt.Errorf("%w: %w", ports.ErrArchiveEvidence, err)
		}
		appendArchivedProjectionRowDigest(archivedDigest, row)
		p.verified++
	}
	*remaining -= len(batch)
	if !hasMore {
		if p.archived != p.verified {
			return fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
		}
		p.archivedRowsDigest = hex.EncodeToString(archivedDigest.Sum(nil))
		p.archivedRowsDigestState = nil
		p.phase = replayRetained
		return nil
	}
	marshaler, ok := archivedDigest.(encoding.BinaryMarshaler)
	if !ok {
		return fmt.Errorf("%w: archived_projection_digest_unsupported", ports.ErrArchiveEvidence)
	}
	stateBytes, err := marshaler.MarshalBinary()
	if err != nil {
		return fmt.Errorf("%w: archived_projection_digest_state: %w", ports.ErrArchiveEvidence, err)
	}
	p.archivedRowsDigestState = stateBytes
	return nil
}

func appendArchivedProjectionRowDigest(h hash.Hash, row ports.UsageIdentityProjection) {
	appendRetainedProjectionRowDigest(h, row)
	_, _ = fmt.Fprintf(h, "projected_at_ms=%d\n", row.ProjectedAtMS)
}

func appendRetainedProjectionRowDigest(h hash.Hash, row ports.UsageIdentityProjection) {
	apiKeyID := ""
	apiKeyHasID := 0
	if row.APIKeyID != nil {
		apiKeyHasID = 1
		apiKeyID = *row.APIKeyID
	}
	credID := ""
	credHasID := 0
	if row.CredentialID != nil {
		credHasID = 1
		credID = *row.CredentialID
	}
	_, _ = fmt.Fprintf(h, "%d|%d:%s|%d:%s|%d|%d:%s|%d:%d:%s|%d:%s|%d:%s|%d:%d:%s|%d:%s|%d\n",
		row.UsageEventID,
		len(row.EventHash), row.EventHash,
		len(row.RequestID), row.RequestID,
		row.EvidenceTimestampMS,
		len(row.APIKeyState), row.APIKeyState,
		apiKeyHasID, len(apiKeyID), apiKeyID,
		len(row.APIKeySourceHash), row.APIKeySourceHash,
		len(row.CredentialState), row.CredentialState,
		credHasID, len(credID), credID,
		len(row.CredentialSourceAuthID), row.CredentialSourceAuthID,
		row.SchemaVersion,
	)
}

func (p *recoveryProgress) replayRetainedBatch(ctx context.Context, tx *sql.Tx, batch []appidentity.EventInput, nowMS int64, hasMore bool) error {
	retainedDigest := sha256.New()
	if len(p.retainedRowsDigestState) > 0 {
		unmarshaler, ok := retainedDigest.(encoding.BinaryUnmarshaler)
		if !ok {
			return fmt.Errorf("%w: retained_projection_digest_unsupported", ports.ErrArchiveEvidence)
		}
		if err := unmarshaler.UnmarshalBinary(p.retainedRowsDigestState); err != nil {
			return fmt.Errorf("%w: retained_projection_digest_state: %w", ports.ErrArchiveEvidence, err)
		}
	}
	if len(batch) > 0 {
		if err := projectBatch(ctx, tx, batch, nowMS, retainedDigest); err != nil {
			return err
		}
	}
	if !hasMore {
		p.retainedRowsDigest = hex.EncodeToString(retainedDigest.Sum(nil))
		p.retainedRowsDigestState = nil
		return nil
	}
	marshaler, ok := retainedDigest.(encoding.BinaryMarshaler)
	if !ok {
		return fmt.Errorf("%w: retained_projection_digest_unsupported", ports.ErrArchiveEvidence)
	}
	stateBytes, err := marshaler.MarshalBinary()
	if err != nil {
		return fmt.Errorf("%w: retained_projection_digest_state: %w", ports.ErrArchiveEvidence, err)
	}
	p.retainedRowsDigestState = stateBytes
	return nil
}

// verifyPublicationSnapshot rechecks all archived deleted-ref and projection
// evidence atomically inside the final publication transaction so cross-page
// mutations (including mutations to projected v2 archive refs during mixed or
// pure v2 preserved recovery) can never slip past cached multi-page proofs.
func (p *recoveryProgress) verifyPublicationSnapshot(ctx context.Context, tx *sql.Tx) error {
	var corruptedProjected bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1
		FROM usage_archive_event_refs a
		LEFT JOIN gateway_usage_identity_projection_v1 p ON p.usage_event_id = a.raw_event_id
		LEFT JOIN gateway_usage_identity_projection_v1 p_hash ON p_hash.event_hash = a.event_hash
		LEFT JOIN usage_event_identity_ledger l ON l.event_hash = a.event_hash AND l.timestamp_ms = a.timestamp_ms
		LEFT JOIN usage_events u ON u.id = a.raw_event_id
		LEFT JOIN usage_events by_hash ON by_hash.event_hash = a.event_hash
		WHERE a.raw_deleted_at_ms IS NOT NULL
			AND (p.usage_event_id IS NOT NULL OR p_hash.usage_event_id IS NOT NULL)
			AND (
				p.usage_event_id IS NULL
				OR p.event_hash <> a.event_hash
				OR p.evidence_timestamp_ms <> a.timestamp_ms
				OR p.schema_version <> ?
				OR l.event_hash IS NULL
				OR l.raw_event_id IS NOT NULL
				OR u.id IS NOT NULL
				OR by_hash.id IS NOT NULL
			)
	)`, CurrentSchemaVersion).Scan(&corruptedProjected); err != nil {
		return err
	}
	if corruptedProjected {
		return fmt.Errorf("%w: archive_evidence_mismatch", ports.ErrArchiveEvidence)
	}

	var projectedDeletedCount, unprojectedDeletedCount int64
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN p.usage_event_id IS NOT NULL OR p_hash.usage_event_id IS NOT NULL THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN p.usage_event_id IS NULL AND p_hash.usage_event_id IS NULL THEN 1 ELSE 0 END), 0)
	FROM usage_archive_event_refs a
	LEFT JOIN gateway_usage_identity_projection_v1 p ON p.usage_event_id = a.raw_event_id
	LEFT JOIN gateway_usage_identity_projection_v1 p_hash ON p_hash.event_hash = a.event_hash
	WHERE a.raw_deleted_at_ms IS NOT NULL`).Scan(&projectedDeletedCount, &unprojectedDeletedCount); err != nil {
		return err
	}
	if projectedDeletedCount != p.archived || unprojectedDeletedCount != p.legacyGapCount {
		return fmt.Errorf("%w: archive_evidence_mismatch", ports.ErrArchiveEvidence)
	}

	rows, err := tx.QueryContext(ctx, `SELECT
		p.usage_event_id, p.event_hash, p.request_id, p.evidence_timestamp_ms,
		p.api_key_state, p.api_key_id, p.api_key_source_hash,
		p.credential_state, p.credential_id, p.credential_source_auth_id,
		p.schema_version, p.projected_at_ms
	FROM gateway_usage_identity_projection_v1 p
	LEFT JOIN usage_events u ON u.id = p.usage_event_id
	WHERE u.id IS NULL
	ORDER BY p.usage_event_id ASC`)
	if err != nil {
		return err
	}
	defer rows.Close()

	liveDigest := sha256.New()
	var archivedProjectionCount int64
	for rows.Next() {
		var row ports.UsageIdentityProjection
		if err := rows.Scan(
			&row.UsageEventID, &row.EventHash, &row.RequestID, &row.EvidenceTimestampMS,
			&row.APIKeyState, &row.APIKeyID, &row.APIKeySourceHash,
			&row.CredentialState, &row.CredentialID, &row.CredentialSourceAuthID,
			&row.SchemaVersion, &row.ProjectedAtMS,
		); err != nil {
			return err
		}
		if row.UsageEventID > p.checkpoint {
			return fmt.Errorf("%w: archived_projection_beyond_checkpoint", ports.ErrArchiveEvidence)
		}
		if row.ProjectedAtMS <= 0 {
			return fmt.Errorf("%w: archived_projection_invalid", ports.ErrArchiveEvidence)
		}
		appendArchivedProjectionRowDigest(liveDigest, row)
		archivedProjectionCount++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if archivedProjectionCount != p.verified || archivedProjectionCount != projectedDeletedCount {
		return fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
	}
	if hex.EncodeToString(liveDigest.Sum(nil)) != p.archivedRowsDigest {
		return fmt.Errorf("%w: archive_evidence_mismatch", ports.ErrArchiveEvidence)
	}
	var detachedLedgerWithoutDeletedRef bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1
		FROM usage_event_identity_ledger l
		LEFT JOIN usage_events u ON u.event_hash = l.event_hash
		LEFT JOIN usage_archive_event_refs a ON a.event_hash = l.event_hash AND a.raw_deleted_at_ms IS NOT NULL
		WHERE l.raw_event_id IS NULL
			AND u.id IS NULL
			AND a.event_hash IS NULL
	)`).Scan(&detachedLedgerWithoutDeletedRef); err != nil {
		return err
	}
	if detachedLedgerWithoutDeletedRef {
		return fmt.Errorf("%w: archive_evidence_missing", ports.ErrArchiveEvidence)
	}
	return nil
}

// verifyRetainedPublicationSnapshot rechecks all replayed retained projections
// up to p.target atomically inside the final publication transaction so
// cross-page deletions or attribution mutations on retained rows can never be
// published as ready.
func (p *recoveryProgress) verifyRetainedPublicationSnapshot(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT
		u.id,
		p.usage_event_id, p.event_hash, p.request_id, p.evidence_timestamp_ms,
		p.api_key_state, p.api_key_id, p.api_key_source_hash,
		p.credential_state, p.credential_id, p.credential_source_auth_id,
		p.schema_version, p.projected_at_ms
	FROM usage_events u
	LEFT JOIN gateway_usage_identity_projection_v1 p ON p.usage_event_id = u.id
	WHERE u.id <= ?
	ORDER BY u.id ASC`, p.target)
	if err != nil {
		return err
	}
	defer rows.Close()

	liveDigest := sha256.New()
	var retainedCount int64
	for rows.Next() {
		var (
			rawID                  int64
			projID                 sql.NullInt64
			eventHash, requestID   sql.NullString
			evidenceTimestampMS    sql.NullInt64
			apiKeyState            sql.NullString
			apiKeyID               sql.NullString
			apiKeySourceHash       sql.NullString
			credentialState        sql.NullString
			credentialID           sql.NullString
			credentialSourceAuthID sql.NullString
			schemaVersion          sql.NullInt64
			projectedAtMS          sql.NullInt64
		)
		if err := rows.Scan(
			&rawID,
			&projID, &eventHash, &requestID, &evidenceTimestampMS,
			&apiKeyState, &apiKeyID, &apiKeySourceHash,
			&credentialState, &credentialID, &credentialSourceAuthID,
			&schemaVersion, &projectedAtMS,
		); err != nil {
			return err
		}
		if !projID.Valid || projID.Int64 != rawID {
			return fmt.Errorf("%w: retained_projection_missing", ports.ErrArchiveEvidence)
		}
		if !projectedAtMS.Valid || projectedAtMS.Int64 <= 0 ||
			!eventHash.Valid || !requestID.Valid || !evidenceTimestampMS.Valid ||
			!apiKeyState.Valid || !apiKeySourceHash.Valid ||
			!credentialState.Valid || !credentialSourceAuthID.Valid || !schemaVersion.Valid {
			return fmt.Errorf("%w: retained_projection_invalid", ports.ErrArchiveEvidence)
		}
		row := ports.UsageIdentityProjection{
			UsageEventID:           projID.Int64,
			EventHash:              eventHash.String,
			RequestID:              requestID.String,
			EvidenceTimestampMS:    evidenceTimestampMS.Int64,
			APIKeyState:            ports.MappingState(apiKeyState.String),
			APIKeySourceHash:       apiKeySourceHash.String,
			CredentialState:        ports.MappingState(credentialState.String),
			CredentialSourceAuthID: credentialSourceAuthID.String,
			SchemaVersion:          int(schemaVersion.Int64),
			ProjectedAtMS:          projectedAtMS.Int64,
		}
		if apiKeyID.Valid {
			v := apiKeyID.String
			row.APIKeyID = &v
		}
		if credentialID.Valid {
			v := credentialID.String
			row.CredentialID = &v
		}
		appendRetainedProjectionRowDigest(liveDigest, row)
		retainedCount++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if retainedCount != p.processed {
		return fmt.Errorf("%w: retained_projection_mismatch", ports.ErrArchiveEvidence)
	}
	if hex.EncodeToString(liveDigest.Sum(nil)) != p.retainedRowsDigest {
		return fmt.Errorf("%w: retained_projection_mismatch", ports.ErrArchiveEvidence)
	}
	return nil
}
