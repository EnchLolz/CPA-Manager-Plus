package sqlite

import (
	"database/sql"
	"fmt"
)

type RowQueryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

func HistoricalRawDeletionExists(queryer RowQueryer) (bool, error) {
	var tableExists int
	if err := queryer.QueryRow(`select count(*) from sqlite_master where type = 'table' and name = 'usage_archive_event_refs'`).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect usage archive event refs table for raw deletion: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var hasDeletedRaw int
	err := queryer.QueryRow(`select exists (
		select 1 from usage_archive_event_refs where raw_deleted_at_ms is not null
	)`).Scan(&hasDeletedRaw)
	if err != nil {
		return false, fmt.Errorf("inspect deleted raw events: %w", err)
	}
	return hasDeletedRaw != 0, nil
}

// DetachedIdentityLedgerExists reports whether usage_event_identity_ledger
// holds any detached historical row (raw_event_id IS NULL) whose raw
// usage_events record is absent (or when usage_events itself is missing).
// Note: idx_usage_event_identity_ledger_raw_event_id may be deferred on
// populated tables until startup maintenance completes, so hot multi-page
// rebuild loops should avoid calling this on every intermediate page.
func DetachedIdentityLedgerExists(queryer RowQueryer) (bool, error) {
	var ledgerExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = 'usage_event_identity_ledger'`,
	).Scan(&ledgerExists); err != nil {
		return false, fmt.Errorf("inspect identity ledger table for raw deletion: %w", err)
	}
	if ledgerExists == 0 {
		return false, nil
	}
	var rawEventsExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = 'usage_events'`,
	).Scan(&rawEventsExists); err != nil {
		return false, fmt.Errorf("inspect usage_events table for detached ledger: %w", err)
	}
	var hasDetached int
	if rawEventsExists == 0 {
		if err := queryer.QueryRow(`select exists (
			select 1
			from usage_event_identity_ledger
			where raw_event_id is null
		)`).Scan(&hasDetached); err != nil {
			return false, fmt.Errorf("inspect detached identity ledger rows without usage_events: %w", err)
		}
		return hasDetached != 0, nil
	}
	if err := queryer.QueryRow(`select exists (
		select 1
		from usage_event_identity_ledger l
		left join usage_events u on u.event_hash = l.event_hash
		where l.raw_event_id is null
			and u.id is null
	)`).Scan(&hasDetached); err != nil {
		return false, fmt.Errorf("inspect detached identity ledger rows: %w", err)
	}
	return hasDetached != 0, nil
}

// DeletedArchiveDailyCoverageExists reports whether the daily deleted-raw
// coverage summary records any historically deleted usage events.
func DeletedArchiveDailyCoverageExists(queryer RowQueryer) (bool, error) {
	var tableExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = 'usage_archive_deleted_coverage_daily'`,
	).Scan(&tableExists); err != nil {
		return false, fmt.Errorf("inspect deleted daily coverage table: %w", err)
	}
	if tableExists == 0 {
		return false, nil
	}
	var hasDeleted int
	if err := queryer.QueryRow(
		`select exists (select 1 from usage_archive_deleted_coverage_daily where deleted_event_count > 0)`,
	).Scan(&hasDeleted); err != nil {
		return false, fmt.Errorf("inspect deleted daily coverage rows: %w", err)
	}
	return hasDeleted != 0, nil
}

// OrphanedArchivedProjectionExists reports whether canonical identity
// projections exist whose raw usage_events rows are absent (or when
// usage_events itself is missing).
func OrphanedArchivedProjectionExists(queryer RowQueryer) (bool, error) {
	var projectionExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = ?`,
		GatewayUsageIdentityProjectionTable,
	).Scan(&projectionExists); err != nil {
		return false, fmt.Errorf("inspect canonical projection table for orphaned rows: %w", err)
	}
	if projectionExists == 0 {
		return false, nil
	}
	var rawEventsExists int
	if err := queryer.QueryRow(
		`select count(*) from sqlite_master where type = 'table' and name = 'usage_events'`,
	).Scan(&rawEventsExists); err != nil {
		return false, fmt.Errorf("inspect usage_events table for orphaned projections: %w", err)
	}
	var hasOrphan int
	if rawEventsExists == 0 {
		if err := queryer.QueryRow(
			`select exists (select 1 from ` + GatewayUsageIdentityProjectionTable + `)`,
		).Scan(&hasOrphan); err != nil {
			return false, fmt.Errorf("inspect orphaned projections without usage_events: %w", err)
		}
		return hasOrphan != 0, nil
	}
	if err := queryer.QueryRow(`select exists (
		select 1
		from ` + GatewayUsageIdentityProjectionTable + ` p
		left join usage_events u on u.id = p.usage_event_id
		where u.id is null
	)`).Scan(&hasOrphan); err != nil {
		return false, fmt.Errorf("inspect orphaned archived projections: %w", err)
	}
	return hasOrphan != 0, nil
}

// HasDurableArchiveDeletionEvidence checks the durable indicators that raw
// usage history has been archived and deleted.
func HasDurableArchiveDeletionEvidence(queryer RowQueryer) (bool, error) {
	hasDeletedRaw, err := HistoricalRawDeletionExists(queryer)
	if err != nil {
		return false, err
	}
	if hasDeletedRaw {
		return true, nil
	}
	hasGap, err := LegacyIdentityArchiveGapExists(queryer)
	if err != nil {
		return false, err
	}
	if hasGap {
		return true, nil
	}
	gapSealedMarker, err := LegacyIdentityArchiveGapMarkerSealed(queryer)
	if err != nil {
		return false, err
	}
	if gapSealedMarker {
		return true, nil
	}
	detachedLedger, err := DetachedIdentityLedgerExists(queryer)
	if err != nil {
		return false, err
	}
	if detachedLedger {
		return true, nil
	}
	return DeletedArchiveDailyCoverageExists(queryer)
}

func ensureCompleteRawSourceForDerivedRebuild(queryer RowQueryer, reason string) error {
	hasDurableEvidence, err := HasDurableArchiveDeletionEvidence(queryer)
	if err != nil {
		return fmt.Errorf("inspect raw source for derived rebuild: %w", err)
	}
	if hasDurableEvidence {
		return fmt.Errorf(
			"cannot rebuild %s: historical raw usage events have been archived and deleted; derived rebuild requires complete raw usage history",
			reason,
		)
	}
	hasOrphanedProjection, err := OrphanedArchivedProjectionExists(queryer)
	if err != nil {
		return fmt.Errorf("inspect canonical projection source for derived rebuild: %w", err)
	}
	if hasOrphanedProjection {
		return fmt.Errorf(
			"cannot rebuild %s: historical raw usage events have been archived and deleted; derived rebuild requires complete raw usage history",
			reason,
		)
	}
	return nil
}
