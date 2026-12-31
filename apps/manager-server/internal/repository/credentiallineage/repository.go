package credentiallineage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	maxCycleCheckDepth   = 64
	maxAncestorWalkDepth = 16
)

type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository {
	return &Repository{db: db}
}

type ActiveCredentialBinding struct {
	BindingID                 int64
	CredentialID              string
	RuntimeIdentity           string
	SourceAuthID              string
	AuthIndex                 string
	Provider                  string
	PhysicalName              string
	AccountSnapshot           string
	AccountIDSnapshot         string
	ObservedRuntimeGeneration string
	FirstSeenAtMS             int64
	LastSeenAtMS              int64
}

type UsageEventIdentityGroup struct {
	Provider              string
	AuthFileSnapshot      string
	AuthIndex             string
	EventCount            int64
	MinTimestampMS        int64
	MaxTimestampMS        int64
	MalformedRawJSONCount int64
	AccountSnapshots      []string
	AccountIDSnapshots    []string
	ProjectIDSnapshots    []string
	RawAuthIDs            []string
}

type DiscoverySnapshot struct {
	ActiveBindings      []ActiveCredentialBinding
	UsageGroups         []UsageEventIdentityGroup
	ActiveLinks         []domain.LineageLink
	LineageTablePresent bool
}

// withImmediateTx serializes graph reads and writes on one connection. Only
// acquisition is retried; the callback is executed at most once.
func withImmediateTx(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire lineage connection: %w", err)
	}
	defer conn.Close()

	// The pool's normal busy timeout can be several seconds per statement.
	// Limit it for BEGIN, then restore it for the rest of the connection's use.
	var busyTimeout int
	if err := conn.QueryRowContext(ctx, "pragma busy_timeout").Scan(&busyTimeout); err != nil {
		return fmt.Errorf("read lineage connection busy timeout: %w", err)
	}
	begun, committed, restored := false, false, false
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if begun && !committed {
			if _, err := conn.ExecContext(cleanup, "rollback"); err != nil {
				// Never return a connection with unknown transaction state to the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				return
			}
		}
		if !restored {
			if _, err := conn.ExecContext(cleanup, fmt.Sprintf("pragma busy_timeout = %d", busyTimeout)); err != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}
	}()
	if _, err := conn.ExecContext(ctx, "pragma busy_timeout = 0"); err != nil {
		return fmt.Errorf("set lineage connection busy timeout: %w", err)
	}

	for attempt := 1; ; attempt++ {
		if _, err = conn.ExecContext(ctx, "begin immediate"); err == nil {
			begun = true
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 5 || !isTransientSQLiteLock(err) {
			return fmt.Errorf("begin immediate lineage transaction: %w", err)
		}
		timer := time.NewTimer(time.Duration(attempt) * 10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("pragma busy_timeout = %d", busyTimeout)); err != nil {
		return fmt.Errorf("restore lineage connection busy timeout: %w", err)
	}
	restored = true
	if err := fn(conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "commit"); err != nil {
		return fmt.Errorf("commit lineage transaction: %w", err)
	}
	committed = true
	return nil
}

func isTransientSQLiteLock(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	switch sqliteErr.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return true
	default:
		return false
	}
}

func (r *Repository) SaveSourceInventoryCapture(ctx context.Context, capture domain.InventoryCapture) error {
	if r == nil || r.db == nil {
		return errors.New("credential lineage repository is not initialized")
	}
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		return saveSourceInventoryCaptureTx(ctx, conn, capture)
	})
}

func saveSourceInventoryCaptureTx(ctx context.Context, conn *sql.Conn, capture domain.InventoryCapture) error {
	if err := capture.Validate(); err != nil {
		return err
	}
	norm := capture.Normalize()

	var opID, capturedAtMS int64
	var baseURL string
	err := conn.QueryRowContext(ctx, `
		select upgrade_operation_id, captured_at_ms, source_base_url
		from upgrade_source_credential_captures where capture_id = ?
	`, norm.CaptureID).Scan(&opID, &capturedAtMS, &baseURL)
	if err == nil {
		if opID == norm.UpgradeOperationID && capturedAtMS == norm.CapturedAtMS && baseURL == norm.SourceBaseURL {
			existing, err := loadSourceInventoryByCaptureTx(ctx, conn, norm.CaptureID)
			if err != nil {
				return err
			}
			if inventoryObservationsEqual(existing, norm.Items) {
				return nil
			}
		}
		return fmt.Errorf("%w: capture_id %q already exists with different metadata or observations", domain.ErrLineageConflict, norm.CaptureID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("query source capture metadata: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
		insert into upgrade_source_credential_captures (capture_id, upgrade_operation_id, captured_at_ms, source_base_url)
		values (?, ?, ?, ?)
	`, norm.CaptureID, norm.UpgradeOperationID, norm.CapturedAtMS, norm.SourceBaseURL); err != nil {
		return fmt.Errorf("insert source capture metadata: %w", err)
	}
	if len(norm.Items) == 0 {
		return nil
	}

	stmt, err := conn.PrepareContext(ctx, `
		insert into upgrade_source_credential_inventory (
			capture_id, upgrade_operation_id, source_base_url, source_auth_id, auth_index,
			provider, physical_name, account_snapshot, account_id_snapshot, project_id_snapshot,
			member_discriminator, credential_kind, runtime_only, captured_at_ms, file_backed_proven, file_mod_time_ms,
			file_size_bytes, backing_source_name
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare source inventory insert: %w", err)
	}
	defer stmt.Close()
	for _, item := range norm.Items {
		if _, err := stmt.ExecContext(ctx, item.CaptureID, item.UpgradeOperationID, item.SourceBaseURL,
			item.SourceAuthID, item.AuthIndex, item.Provider, item.PhysicalName, item.AccountSnapshot,
			item.AccountIDSnapshot, item.ProjectIDSnapshot, item.MemberDiscriminator,
			string(item.CredentialKind), item.RuntimeOnly, item.CapturedAtMS, item.FileBackedProven, item.FileModTimeMS,
			item.FileSizeBytes, item.BackingSourceName); err != nil {
			return fmt.Errorf("insert source inventory observation (%s, %s, %s): %w", item.Provider, item.PhysicalName, item.AuthIndex, err)
		}
	}
	return nil
}

func (r *Repository) LatestSourceInventoryCapture(ctx context.Context, upgradeOperationID int64) (*domain.InventoryCapture, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("credential lineage repository is not initialized")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin latest source inventory capture tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var captureID string
	var opID int64
	var baseURL string
	var capturedAtMS int64
	var row *sql.Row
	if upgradeOperationID > 0 {
		row = tx.QueryRowContext(ctx, `
			select capture_id, upgrade_operation_id, source_base_url, captured_at_ms
			from upgrade_source_credential_captures
			where upgrade_operation_id = ?
			order by captured_at_ms desc, id desc
			limit 1
		`, upgradeOperationID)
	} else {
		row = tx.QueryRowContext(ctx, `
			select capture_id, upgrade_operation_id, source_base_url, captured_at_ms
			from upgrade_source_credential_captures
			order by captured_at_ms desc, id desc
			limit 1
		`)
	}
	if err := row.Scan(&captureID, &opID, &baseURL, &capturedAtMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("query latest source inventory capture: %w", err)
	}

	items, err := loadSourceInventoryByCaptureTx(ctx, tx, captureID)
	if err != nil {
		return nil, err
	}
	out := domain.InventoryCapture{
		CaptureID:          captureID,
		UpgradeOperationID: opID,
		SourceBaseURL:      baseURL,
		CapturedAtMS:       capturedAtMS,
		Items:              items,
	}.Normalize()
	return &out, nil
}

func (r *Repository) ListSourceInventoryByCapture(ctx context.Context, captureID string) ([]domain.InventoryObservation, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("credential lineage repository is not initialized")
	}
	captureID = strings.TrimSpace(captureID)
	if captureID == "" {
		return nil, fmt.Errorf("%w: capture_id is required", domain.ErrInvalidLineage)
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin list source inventory tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return loadSourceInventoryByCaptureTx(ctx, tx, captureID)
}

type rowQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadSourceInventoryByCaptureTx(ctx context.Context, tx rowQuerier, captureID string) ([]domain.InventoryObservation, error) {
	rows, err := tx.QueryContext(ctx, `
		select id, capture_id, upgrade_operation_id, source_base_url, source_auth_id,
		       auth_index, provider, physical_name, account_snapshot, account_id_snapshot,
		       project_id_snapshot, member_discriminator, credential_kind, runtime_only,
		       captured_at_ms, file_backed_proven, file_mod_time_ms, file_size_bytes, backing_source_name
		from upgrade_source_credential_inventory
		where capture_id = ?
		order by provider asc, physical_name asc, credential_kind asc, auth_index asc, source_auth_id asc, member_discriminator asc, id asc
	`, captureID)
	if err != nil {
		return nil, fmt.Errorf("query source inventory by capture %q: %w", captureID, err)
	}
	defer func() { _ = rows.Close() }()

	var items []domain.InventoryObservation
	for rows.Next() {
		var obs domain.InventoryObservation
		var kind string
		var runtimeOnlyInt int
		if err := rows.Scan(
			&obs.ID,
			&obs.CaptureID,
			&obs.UpgradeOperationID,
			&obs.SourceBaseURL,
			&obs.SourceAuthID,
			&obs.AuthIndex,
			&obs.Provider,
			&obs.PhysicalName,
			&obs.AccountSnapshot,
			&obs.AccountIDSnapshot,
			&obs.ProjectIDSnapshot,
			&obs.MemberDiscriminator,
			&kind,
			&runtimeOnlyInt,
			&obs.CapturedAtMS,
			&obs.FileBackedProven,
			&obs.FileModTimeMS,
			&obs.FileSizeBytes,
			&obs.BackingSourceName,
		); err != nil {
			return nil, fmt.Errorf("scan source inventory observation: %w", err)
		}
		obs.CredentialKind = domain.CredentialKind(kind)
		obs.RuntimeOnly = runtimeOnlyInt != 0
		items = append(items, obs.Normalize())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate source inventory observations: %w", err)
	}
	return items, nil
}

func inventoryObservationsEqual(a, b []domain.InventoryObservation) bool {
	if len(a) != len(b) {
		return false
	}
	items := make(map[domain.InventoryObservation]int, len(a))
	for _, item := range a {
		item.ID = 0 // DB-assigned identity is not part of the capture payload.
		items[item]++
	}
	for _, item := range b {
		item.ID = 0
		if items[item] == 0 {
			return false
		}
		items[item]--
	}
	return true
}

type BatchLinkConflict struct {
	Link domain.LineageLink
	Err  error
}

type PersistBatchResult struct {
	Links                 []domain.LineageLink
	ConflictLinks         []BatchLinkConflict
	CreatedCount          int
	UpdatedCount          int
	PreservedRevokedCount int
}

// PersistReconcileBatch commits the optional capture and all independent links
// together. Graph conflicts and cycles are reported per link without aborting
// independent items. Any other failure rolls back the entire batch.
func (r *Repository) PersistReconcileBatch(ctx context.Context, capture *domain.InventoryCapture, links []domain.LineageLink) (PersistBatchResult, error) {
	if r == nil || r.db == nil {
		return PersistBatchResult{}, errors.New("credential lineage repository is not initialized")
	}
	var result PersistBatchResult
	err := withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		if capture != nil {
			if err := saveSourceInventoryCaptureTx(ctx, conn, *capture); err != nil {
				return err
			}
		}
		for _, link := range links {
			saved, change, err := upsertLinkTx(ctx, conn, link)
			if errors.Is(err, domain.ErrLineageConflict) || errors.Is(err, domain.ErrLineageCycle) {
				result.ConflictLinks = append(result.ConflictLinks, BatchLinkConflict{Link: link.Normalize(), Err: err})
				continue
			}
			if err != nil {
				return err
			}
			if saved.Status == domain.LinkStatusRevoked {
				result.PreservedRevokedCount++
				continue
			}
			switch change {
			case linkActivated:
				result.CreatedCount++
			case linkUpdated:
				result.UpdatedCount++
			}
			result.Links = append(result.Links, saved)
		}
		return nil
	})
	if err != nil {
		return PersistBatchResult{}, err
	}
	return result, nil
}

type linkChange uint8

const (
	linkUnchanged linkChange = iota
	linkActivated
	linkUpdated
)

func (r *Repository) UpsertLink(ctx context.Context, link domain.LineageLink) (domain.LineageLink, bool, error) {
	if r == nil || r.db == nil {
		return domain.LineageLink{}, false, errors.New("credential lineage repository is not initialized")
	}
	var saved domain.LineageLink
	var change linkChange
	err := withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		var err error
		saved, change, err = upsertLinkTx(ctx, conn, link)
		return err
	})
	if err != nil {
		return domain.LineageLink{}, false, err
	}
	return saved, change == linkActivated, nil
}

func upsertLinkTx(ctx context.Context, tx *sql.Conn, link domain.LineageLink) (domain.LineageLink, linkChange, error) {
	norm := link.Normalize()
	if norm.CreatedAtMS <= 0 {
		norm.CreatedAtMS = time.Now().UnixMilli()
	}
	if norm.UpdatedAtMS <= 0 {
		norm.UpdatedAtMS = norm.CreatedAtMS
	}
	if norm.Status != domain.LinkStatusActive {
		return domain.LineageLink{}, linkUnchanged, fmt.Errorf("%w: UpsertLink requires active status (use RevokeLink to revoke)", domain.ErrInvalidLineage)
	}
	if err := link.Validate(); err != nil {
		return domain.LineageLink{}, linkUnchanged, err
	}
	if norm.ProvenanceKind != domain.ProvenanceUpgradeVerified && norm.ProvenanceKind != domain.ProvenanceOperatorConfirmed {
		return domain.LineageLink{}, linkUnchanged, fmt.Errorf("%w: upsert link requires explicit lineage provenance", domain.ErrInvalidLineage)
	}

	existing, found, err := findLinkByKeyTx(ctx, tx, norm.LineageKey)
	if err != nil {
		return domain.LineageLink{}, linkUnchanged, err
	}
	if found && ((existing.Status == domain.LinkStatusRevoked && norm.ProvenanceKind == domain.ProvenanceUpgradeVerified) ||
		(existing.Status == domain.LinkStatusActive && existing.ProvenanceKind == domain.ProvenanceUpgradeVerified && norm.ProvenanceKind == domain.ProvenanceOperatorConfirmed)) {
		return existing, linkUnchanged, nil
	}

	if !found || existing.Status == domain.LinkStatusRevoked {
		// Enforce no active fork on (provider, old_auth_index, old_file_name, member_discriminator).
		var conflictKey, conflictNewIdx, conflictNewFile string
		err = tx.QueryRowContext(ctx, `
			select lineage_key, new_auth_index, new_file_name
			from upgrade_credential_lineage_links
			where status = 'active'
			  and provider = ?
			  and old_auth_index = ?
			  and old_file_name = ?
			  and (member_discriminator = ? or member_discriminator = '' or ? = '')
			limit 1
		`, norm.Provider, norm.OldAuthIndex, norm.OldFileName, norm.MemberDiscriminator, norm.MemberDiscriminator).Scan(&conflictKey, &conflictNewIdx, &conflictNewFile)
		if err == nil {
			return domain.LineageLink{}, linkUnchanged, fmt.Errorf(
				"%w: (%s, %s, %s) already linked to (%s, %s) [lineage_key=%s]",
				domain.ErrLineageConflict,
				norm.Provider,
				norm.OldAuthIndex,
				norm.OldFileName,
				conflictNewIdx,
				conflictNewFile,
				conflictKey,
			)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.LineageLink{}, linkUnchanged, fmt.Errorf("check active lineage fork: %w", err)
		}

		// Enforce no cycle (including transitive cycles A -> B -> C -> A).
		if err := checkNoCycleTx(ctx, tx, norm); err != nil {
			return domain.LineageLink{}, linkUnchanged, err
		}
	}
	if err := shadowHistoryOnExplicitWrite(ctx, tx, norm); err != nil {
		return domain.LineageLink{}, linkUnchanged, fmt.Errorf("shadow overlapping history lineage: %w", err)
	}

	if found {
		// Replace evidence as a unit; missing fields in new evidence must not
		// inherit values from an unrelated snapshot or proof window.
		norm.ID = existing.ID
		norm.CreatedAtMS = existing.CreatedAtMS
		norm.UpdatedAtMS = max(norm.UpdatedAtMS, existing.UpdatedAtMS)
		if _, err := tx.ExecContext(ctx, `
			update upgrade_credential_lineage_links
			set old_source_auth_id = ?, new_source_auth_id = ?, account_snapshot = ?,
			    account_id_snapshot = ?, project_id_snapshot = ?, provenance_kind = ?,
			    upgrade_operation_id = ?, upgrade_attempt = ?, destination_runtime_generation = ?,
			    source_capture_id = ?, source_digest = ?, valid_from_ms = ?, valid_until_ms = ?,
			    evidence_summary = ?, status = 'active', updated_at_ms = ?, revoked_at_ms = null, revoke_reason = ''
			where lineage_key = ?
		`, norm.OldSourceAuthID, norm.NewSourceAuthID, norm.AccountSnapshot, norm.AccountIDSnapshot,
			norm.ProjectIDSnapshot, string(norm.ProvenanceKind), norm.UpgradeOperationID, norm.UpgradeAttempt,
			norm.DestinationRuntimeGeneration, norm.SourceCaptureID, norm.SourceDigest, norm.ValidFromMS,
			norm.ValidUntilMS, norm.EvidenceSummary, norm.UpdatedAtMS, norm.LineageKey); err != nil {
			return domain.LineageLink{}, linkUnchanged, fmt.Errorf("update lineage link %q: %w", norm.LineageKey, err)
		}
		if existing.Status == domain.LinkStatusRevoked {
			return norm, linkActivated, nil
		}
		return norm, linkUpdated, nil
	}

	res, err := tx.ExecContext(ctx, `
		insert into upgrade_credential_lineage_links (
			lineage_key,
			provider,
			credential_kind,
			old_auth_index,
			old_file_name,
			old_source_auth_id,
			new_auth_index,
			new_file_name,
			new_source_auth_id,
			member_discriminator,
			account_snapshot,
			account_id_snapshot,
			project_id_snapshot,
			provenance_kind,
			upgrade_operation_id,
			upgrade_attempt,
			destination_runtime_generation,
			source_capture_id,
			source_digest,
			valid_from_ms,
			valid_until_ms,
			evidence_summary,
			status,
			created_at_ms,
			updated_at_ms,
			revoked_at_ms,
			revoke_reason
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, null, '')
	`,
		norm.LineageKey,
		norm.Provider,
		string(norm.CredentialKind),
		norm.OldAuthIndex,
		norm.OldFileName,
		norm.OldSourceAuthID,
		norm.NewAuthIndex,
		norm.NewFileName,
		norm.NewSourceAuthID,
		norm.MemberDiscriminator,
		norm.AccountSnapshot,
		norm.AccountIDSnapshot,
		norm.ProjectIDSnapshot,
		string(norm.ProvenanceKind),
		norm.UpgradeOperationID,
		norm.UpgradeAttempt,
		norm.DestinationRuntimeGeneration,
		norm.SourceCaptureID,
		norm.SourceDigest,
		norm.ValidFromMS,
		norm.ValidUntilMS,
		norm.EvidenceSummary,
		norm.CreatedAtMS,
		norm.UpdatedAtMS,
	)
	if err != nil {
		return domain.LineageLink{}, linkUnchanged, fmt.Errorf("insert lineage link %q: %w", norm.LineageKey, err)
	}
	norm.ID, err = res.LastInsertId()
	if err != nil {
		return domain.LineageLink{}, linkUnchanged, fmt.Errorf("read inserted lineage link id: %w", err)
	}
	return norm, linkActivated, nil
}

type lineageNodeKey struct {
	provider  string
	authIndex string
	fileName  string
	member    string
}

func makeLineageNodeKey(provider, authIndex, fileName, member string) lineageNodeKey {
	return lineageNodeKey{
		provider:  domain.NormalizeProvider(provider),
		authIndex: strings.ToLower(strings.TrimSpace(authIndex)),
		fileName:  strings.TrimSpace(fileName),
		member:    strings.TrimSpace(member),
	}
}

func checkNoCycleTx(ctx context.Context, tx *sql.Conn, link domain.LineageLink) error {
	source := makeLineageNodeKey(link.Provider, link.OldAuthIndex, link.OldFileName, link.MemberDiscriminator)
	node := makeLineageNodeKey(link.Provider, link.NewAuthIndex, link.NewFileName, link.MemberDiscriminator)
	for depth := 0; depth <= maxCycleCheckDepth; depth++ {
		if node == source {
			return domain.ErrLineageCycle
		}
		// The active-old unique index permits at most one outgoing edge per node.
		var nextIndex, nextFile string
		err := tx.QueryRowContext(ctx, `
			select new_auth_index, new_file_name
			from upgrade_credential_lineage_links
			where status = 'active' and provider = ? and old_auth_index = ? and old_file_name = ? and member_discriminator = ?
		`, node.provider, node.authIndex, node.fileName, node.member).Scan(&nextIndex, &nextFile)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("walk outgoing lineage edges: %w", err)
		}
		node.authIndex, node.fileName = nextIndex, nextFile
	}
	return fmt.Errorf("%w: active lineage graph exceeded max cycle-check depth (%d)", domain.ErrLineageCycle, maxCycleCheckDepth)
}

func (r *Repository) RevokeLink(ctx context.Context, lineageKey string, reason string, nowMS int64) (domain.LineageLink, error) {
	if r == nil || r.db == nil {
		return domain.LineageLink{}, errors.New("credential lineage repository is not initialized")
	}
	lineageKey = strings.TrimSpace(lineageKey)
	if lineageKey == "" {
		return domain.LineageLink{}, fmt.Errorf("%w: lineage_key is required", domain.ErrInvalidLineage)
	}
	if !domain.ValidateOperatorReason(reason) {
		return domain.LineageLink{}, fmt.Errorf("%w: invalid lineage revoke reason", domain.ErrInvalidLineage)
	}
	if nowMS <= 0 {
		nowMS = time.Now().UnixMilli()
	}

	var revoked domain.LineageLink
	err := withImmediateTx(ctx, r.db, func(tx *sql.Conn) error {
		existing, found, err := findLinkByKeyTx(ctx, tx, lineageKey)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: %s", domain.ErrLineageNotFound, lineageKey)
		}
		if existing.Status == domain.LinkStatusRevoked {
			revoked = existing
			return nil
		}

		updatedAt := nowMS
		if existing.UpdatedAtMS > updatedAt {
			updatedAt = existing.UpdatedAtMS
		}
		if _, err := tx.ExecContext(ctx, `
			update upgrade_credential_lineage_links
			set status = 'revoked',
			    revoked_at_ms = ?,
			    revoke_reason = ?,
			    updated_at_ms = ?
			where lineage_key = ?
		`, nowMS, reason, updatedAt, lineageKey); err != nil {
			return fmt.Errorf("revoke lineage link %q: %w", lineageKey, err)
		}
		existing.Status = domain.LinkStatusRevoked
		existing.RevokedAtMS = &nowMS
		existing.RevokeReason = reason
		existing.UpdatedAtMS = updatedAt
		if err := shadowHistoryOnExplicitWrite(ctx, tx, existing); err != nil {
			return fmt.Errorf("fence history for revoked explicit lineage: %w", err)
		}
		revoked = existing
		return nil
	})
	if err != nil {
		return domain.LineageLink{}, err
	}
	return revoked, nil
}

func (r *Repository) ListLinks(ctx context.Context, filter domain.ListFilter) ([]domain.LineageLink, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("credential lineage repository is not initialized")
	}
	if filter.Status != "" && !filter.Status.IsValid() {
		return nil, fmt.Errorf("%w: invalid status filter %q", domain.ErrInvalidLineage, filter.Status)
	}
	if filter.ProvenanceKind != "" && !filter.ProvenanceKind.IsValid() {
		return nil, fmt.Errorf("%w: invalid provenance_kind filter %q", domain.ErrInvalidLineage, filter.ProvenanceKind)
	}

	var conditions []string
	var args []any

	if provider := domain.NormalizeProvider(filter.Provider); provider != "" {
		conditions = append(conditions, "provider = ?")
		args = append(args, provider)
	}
	if filter.Status != "" {
		conditions = append(conditions, "status = ?")
		args = append(args, string(filter.Status))
	}
	if filter.ProvenanceKind != "" {
		conditions = append(conditions, "provenance_kind = ?")
		args = append(args, string(filter.ProvenanceKind))
	}
	if fileName := strings.TrimSpace(filter.FileName); fileName != "" {
		conditions = append(conditions, "(old_file_name = ? or new_file_name = ?)")
		args = append(args, fileName, fileName)
	}
	if authIndex := strings.ToLower(strings.TrimSpace(filter.AuthIndex)); authIndex != "" {
		conditions = append(conditions, "(old_auth_index = ? or new_auth_index = ?)")
		args = append(args, authIndex, authIndex)
	}
	if filter.UpgradeOperationID > 0 {
		conditions = append(conditions, "upgrade_operation_id = ?")
		args = append(args, filter.UpgradeOperationID)
	}

	query := lineageSelectBase
	if len(conditions) > 0 {
		query += " where " + strings.Join(conditions, " and ")
	}
	query += " order by updated_at_ms desc, id desc"
	if filter.Limit > 0 {
		query += " limit ?"
		args = append(args, filter.Limit)
	}

	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin list lineage links tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query lineage links: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanLineageLinks(rows)
}

// ResolveAncestorsForTarget walks active incoming edges in breadth-first order.
// An unspecified member can only be inferred once, at the initial target.
func (r *Repository) ResolveAncestorsForTarget(ctx context.Context, provider, authIndex, fileName, memberDiscriminator string) ([]domain.LineageLink, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, errors.New("credential lineage repository is not initialized")
	}
	start := makeLineageNodeKey(provider, authIndex, fileName, memberDiscriminator)
	if start.provider == "" || start.authIndex == "" || start.fileName == "" {
		return nil, false, fmt.Errorf("%w: provider, auth_index, and file_name are required", domain.ErrInvalidLineage)
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, fmt.Errorf("begin resolve ancestors tx: %w", err)
	}
	defer tx.Rollback()

	const incomingTarget = " where status = 'active' and provider = ? and new_auth_index = ? and new_file_name = ?"
	const incomingNode = incomingTarget + " and member_discriminator = ?"
	if start.member == "" {
		rows, err := tx.QueryContext(ctx, "select distinct member_discriminator from upgrade_credential_lineage_links"+incomingTarget+" limit 2", start.provider, start.authIndex, start.fileName)
		if err != nil {
			return nil, false, fmt.Errorf("query target lineage members: %w", err)
		}
		if rows.Next() {
			if err := rows.Scan(&start.member); err != nil {
				_ = rows.Close()
				return nil, false, fmt.Errorf("scan target lineage member: %w", err)
			}
			if rows.Next() {
				_ = rows.Close()
				return nil, false, domain.ErrLineageAmbiguous
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, false, fmt.Errorf("iterate target lineage members: %w", err)
		}
	}

	type queueItem struct {
		node  lineageNodeKey
		depth int
	}
	queue := []queueItem{{node: start}}
	visited := map[lineageNodeKey]struct{}{start: {}}
	var ancestors []domain.LineageLink
	truncated := false
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		n := curr.node
		if curr.depth == maxAncestorWalkDepth {
			if !truncated {
				err := tx.QueryRowContext(ctx, "select exists(select 1 from upgrade_credential_lineage_links"+incomingNode+")", n.provider, n.authIndex, n.fileName, n.member).Scan(&truncated)
				if err != nil {
					return nil, false, fmt.Errorf("check for additional incoming lineage links: %w", err)
				}
			}
			continue
		}
		rows, err := tx.QueryContext(ctx, lineageSelectBase+incomingNode+" order by valid_until_ms desc, created_at_ms desc, id desc", n.provider, n.authIndex, n.fileName, n.member)
		if err != nil {
			return nil, false, fmt.Errorf("query incoming lineage links: %w", err)
		}
		incoming, err := scanLineageLinks(rows)
		_ = rows.Close()
		if err != nil {
			return nil, false, err
		}
		ancestors = append(ancestors, incoming...)
		for _, link := range incoming {
			prev := makeLineageNodeKey(link.Provider, link.OldAuthIndex, link.OldFileName, link.MemberDiscriminator)
			if _, seen := visited[prev]; !seen {
				visited[prev] = struct{}{}
				queue = append(queue, queueItem{node: prev, depth: curr.depth + 1})
			}
		}
	}
	return ancestors, truncated, nil
}

func (r *Repository) InspectDiscoveryFacts(ctx context.Context, providerFilter, fileFilter string) (DiscoverySnapshot, error) {
	if r == nil || r.db == nil {
		return DiscoverySnapshot{}, errors.New("credential lineage repository is not initialized")
	}
	normProvider := domain.NormalizeProvider(providerFilter)
	normFile := strings.TrimSpace(fileFilter)

	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DiscoverySnapshot{}, fmt.Errorf("begin inspect discovery facts tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var snapshot DiscoverySnapshot

	// 1. Active v2 credential source bindings.
	bindingQuery := `
		select binding_id, credential_id, runtime_identity, source_auth_id, auth_index,
		       provider, physical_name, account_snapshot, account_id_snapshot,
		       coalesce(observed_runtime_generation, ''), first_seen_at_ms, last_seen_at_ms
		from gateway_credential_source_bindings
		where retired_at_ms is null
	`
	var bindingArgs []any
	if normProvider != "" {
		bindingQuery += " and " + normalizedProviderSQL("provider") + " = ?"
		bindingArgs = append(bindingArgs, normProvider)
	}
	if normFile != "" {
		bindingQuery += " and trim(physical_name) = ? collate binary"
		bindingArgs = append(bindingArgs, normFile)
	}
	bindingQuery += " order by provider, physical_name collate binary, auth_index, binding_id asc"

	bRows, err := tx.QueryContext(ctx, bindingQuery, bindingArgs...)
	if err != nil {
		return DiscoverySnapshot{}, fmt.Errorf("query active gateway_credential_source_bindings: %w", err)
	}
	for bRows.Next() {
		var b ActiveCredentialBinding
		if err := bRows.Scan(
			&b.BindingID,
			&b.CredentialID,
			&b.RuntimeIdentity,
			&b.SourceAuthID,
			&b.AuthIndex,
			&b.Provider,
			&b.PhysicalName,
			&b.AccountSnapshot,
			&b.AccountIDSnapshot,
			&b.ObservedRuntimeGeneration,
			&b.FirstSeenAtMS,
			&b.LastSeenAtMS,
		); err != nil {
			_ = bRows.Close()
			return DiscoverySnapshot{}, fmt.Errorf("scan gateway_credential_source_bindings: %w", err)
		}
		b.Provider = domain.NormalizeProvider(b.Provider)
		b.SourceAuthID = strings.TrimSpace(b.SourceAuthID)
		b.AuthIndex = strings.ToLower(strings.TrimSpace(b.AuthIndex))
		b.PhysicalName = strings.TrimSpace(b.PhysicalName)
		b.AccountSnapshot = strings.TrimSpace(b.AccountSnapshot)
		b.AccountIDSnapshot = strings.TrimSpace(b.AccountIDSnapshot)
		b.ObservedRuntimeGeneration = strings.TrimSpace(b.ObservedRuntimeGeneration)
		snapshot.ActiveBindings = append(snapshot.ActiveBindings, b)
	}
	if err := bRows.Err(); err != nil {
		_ = bRows.Close()
		return DiscoverySnapshot{}, fmt.Errorf("iterate gateway_credential_source_bindings: %w", err)
	}
	_ = bRows.Close()

	// 2. Read-only usage_events aggregation grouped by (provider, auth_file_snapshot, auth_index).
	usageProvider := normalizedProviderSQL("coalesce(nullif(trim(auth_provider_snapshot), ''), nullif(trim(provider), ''), '')")
	usageQuery := `
		select ` + usageProvider + ` as eff_provider,
		       trim(auth_file_snapshot) collate binary as auth_file,
		       lower(trim(auth_index)) as auth_idx,
		       trim(coalesce(account_snapshot, '')) as acct_snap,
		       trim(coalesce(auth_account_id_snapshot, '')) as acct_id_snap,
		       trim(coalesce(auth_project_id_snapshot, '')) as proj_id_snap,
		       case
		           when json_valid(raw_json) and json_type(case when json_valid(raw_json) then raw_json else '{}' end, '$.auth_id') in ('text', 'integer', 'real')
		           then trim(cast(json_extract(case when json_valid(raw_json) then raw_json else '{}' end, '$.auth_id') as text))
		           else ''
		       end as raw_auth_id,
		       count(*) as event_count,
		       sum(case when trim(coalesce(raw_json, ''), char(9, 10, 13, 32)) <> '' and not json_valid(raw_json) then 1 else 0 end),
		       min(timestamp_ms) as min_ts,
		       max(timestamp_ms) as max_ts
		from usage_events
		where auth_file_snapshot is not null and auth_file_snapshot <> ''
		  and auth_index is not null and auth_index <> ''
	`
	var usageArgs []any
	if normProvider != "" {
		usageQuery += " and " + usageProvider + " = ?"
		usageArgs = append(usageArgs, normProvider)
	}
	if normFile != "" {
		usageQuery += " and trim(auth_file_snapshot) = ? collate binary"
		usageArgs = append(usageArgs, normFile)
	}
	usageQuery += " group by 1, 2, 3, 4, 5, 6, 7"

	uRows, err := tx.QueryContext(ctx, usageQuery, usageArgs...)
	if err != nil {
		return DiscoverySnapshot{}, fmt.Errorf("query usage_events discovery groups: %w", err)
	}

	type groupKey struct {
		provider       string
		authFile       string
		authIndexLower string
	}
	type groupAccum struct {
		group     UsageEventIdentityGroup
		accts     map[string]struct{}
		acctIDs   map[string]struct{}
		projIDs   map[string]struct{}
		rawAuthID map[string]struct{}
	}
	grouped := make(map[groupKey]*groupAccum)

	for uRows.Next() {
		var rawProvider, authFile, authIdx, acctSnap, acctIDSnap, projIDSnap, rawAuthID string
		var cnt, malformedCount, minTS, maxTS int64
		if err := uRows.Scan(
			&rawProvider,
			&authFile,
			&authIdx,
			&acctSnap,
			&acctIDSnap,
			&projIDSnap,
			&rawAuthID,
			&cnt,
			&malformedCount,
			&minTS,
			&maxTS,
		); err != nil {
			_ = uRows.Close()
			return DiscoverySnapshot{}, fmt.Errorf("scan usage_events discovery group: %w", err)
		}
		provider := domain.NormalizeProvider(rawProvider)
		if provider == "" || authFile == "" || authIdx == "" {
			continue
		}
		key := groupKey{
			provider:       provider,
			authFile:       authFile,
			authIndexLower: authIdx,
		}
		acc, ok := grouped[key]
		if !ok {
			acc = &groupAccum{
				group: UsageEventIdentityGroup{
					Provider:         provider,
					AuthFileSnapshot: authFile,
					AuthIndex:        authIdx,
					MinTimestampMS:   minTS,
					MaxTimestampMS:   maxTS,
				},
				accts:     make(map[string]struct{}),
				acctIDs:   make(map[string]struct{}),
				projIDs:   make(map[string]struct{}),
				rawAuthID: make(map[string]struct{}),
			}
			grouped[key] = acc
		}
		acc.group.EventCount += cnt
		acc.group.MalformedRawJSONCount += malformedCount
		if minTS < acc.group.MinTimestampMS {
			acc.group.MinTimestampMS = minTS
		}
		if maxTS > acc.group.MaxTimestampMS {
			acc.group.MaxTimestampMS = maxTS
		}
		if acctSnap != "" {
			acc.accts[acctSnap] = struct{}{}
		}
		if acctIDSnap != "" {
			acc.acctIDs[acctIDSnap] = struct{}{}
		}
		if projIDSnap != "" {
			acc.projIDs[projIDSnap] = struct{}{}
		}
		if rawAuthID != "" {
			acc.rawAuthID[rawAuthID] = struct{}{}
		}
	}
	if err := uRows.Err(); err != nil {
		_ = uRows.Close()
		return DiscoverySnapshot{}, fmt.Errorf("iterate usage_events discovery groups: %w", err)
	}
	_ = uRows.Close()

	snapshot.UsageGroups = make([]UsageEventIdentityGroup, 0, len(grouped))
	for _, acc := range grouped {
		acc.group.AccountSnapshots = sortedSetKeys(acc.accts)
		acc.group.AccountIDSnapshots = sortedSetKeys(acc.acctIDs)
		acc.group.ProjectIDSnapshots = sortedSetKeys(acc.projIDs)
		acc.group.RawAuthIDs = sortedSetKeys(acc.rawAuthID)
		snapshot.UsageGroups = append(snapshot.UsageGroups, acc.group)
	}
	sort.Slice(snapshot.UsageGroups, func(i, j int) bool {
		a, b := snapshot.UsageGroups[i], snapshot.UsageGroups[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.AuthFileSnapshot != b.AuthFileSnapshot {
			return a.AuthFileSnapshot < b.AuthFileSnapshot
		}
		if a.MinTimestampMS != b.MinTimestampMS {
			return a.MinTimestampMS < b.MinTimestampMS
		}
		return a.AuthIndex < b.AuthIndex
	})

	// 3. Existing active lineage links.
	if err := tx.QueryRowContext(ctx, `select exists(
		select 1 from sqlite_master where type = 'table' and name = 'upgrade_credential_lineage_links'
	)`).Scan(&snapshot.LineageTablePresent); err != nil {
		return DiscoverySnapshot{}, fmt.Errorf("check lineage schema: %w", err)
	}
	if !snapshot.LineageTablePresent {
		return snapshot, nil
	}
	// Keep all edges for the selected provider: a cycle can cross files.
	linkQuery := lineageSelectBase + " where status = 'active'"
	var linkArgs []any
	if normProvider != "" {
		linkQuery += " and provider = ?"
		linkArgs = append(linkArgs, normProvider)
	}
	linkQuery += " order by updated_at_ms desc, id desc"

	lRows, err := tx.QueryContext(ctx, linkQuery, linkArgs...)
	if err != nil {
		return DiscoverySnapshot{}, fmt.Errorf("query active lineage links: %w", err)
	}
	defer func() { _ = lRows.Close() }()
	snapshot.ActiveLinks, err = scanLineageLinks(lRows)
	if err != nil {
		return DiscoverySnapshot{}, err
	}

	return snapshot, nil
}

// Keep the SQL filter equivalent to domain.NormalizeProvider for CPA provider IDs.
func normalizedProviderSQL(column string) string {
	value := "lower(replace(trim(" + column + "), '_', '-'))"
	return "case " + value + " when 'x-ai' then 'xai' when 'grok' then 'xai' else " + value + " end"
}

const lineageSelectBase = `
	select id, lineage_key, provider, credential_kind, old_auth_index, old_file_name,
	       old_source_auth_id, new_auth_index, new_file_name, new_source_auth_id,
	       member_discriminator, account_snapshot, account_id_snapshot, project_id_snapshot,
	       provenance_kind, upgrade_operation_id, upgrade_attempt,
	       destination_runtime_generation, source_capture_id, source_digest,
	       valid_from_ms, valid_until_ms, evidence_summary, status,
	       created_at_ms, updated_at_ms, revoked_at_ms, revoke_reason
	from upgrade_credential_lineage_links
`

func findLinkByKeyTx(ctx context.Context, tx rowQuerier, lineageKey string) (domain.LineageLink, bool, error) {
	rows, err := tx.QueryContext(ctx, lineageSelectBase+" where lineage_key = ? limit 1", lineageKey)
	if err != nil {
		return domain.LineageLink{}, false, fmt.Errorf("query lineage link %q: %w", lineageKey, err)
	}
	defer func() { _ = rows.Close() }()
	links, err := scanLineageLinks(rows)
	if err != nil {
		return domain.LineageLink{}, false, err
	}
	if len(links) == 0 {
		return domain.LineageLink{}, false, nil
	}
	return links[0], true, nil
}

func scanLineageLinks(rows *sql.Rows) ([]domain.LineageLink, error) {
	var out []domain.LineageLink
	for rows.Next() {
		var link domain.LineageLink
		var kind, provenance, status string
		var revokedAt sql.NullInt64
		if err := rows.Scan(
			&link.ID,
			&link.LineageKey,
			&link.Provider,
			&kind,
			&link.OldAuthIndex,
			&link.OldFileName,
			&link.OldSourceAuthID,
			&link.NewAuthIndex,
			&link.NewFileName,
			&link.NewSourceAuthID,
			&link.MemberDiscriminator,
			&link.AccountSnapshot,
			&link.AccountIDSnapshot,
			&link.ProjectIDSnapshot,
			&provenance,
			&link.UpgradeOperationID,
			&link.UpgradeAttempt,
			&link.DestinationRuntimeGeneration,
			&link.SourceCaptureID,
			&link.SourceDigest,
			&link.ValidFromMS,
			&link.ValidUntilMS,
			&link.EvidenceSummary,
			&status,
			&link.CreatedAtMS,
			&link.UpdatedAtMS,
			&revokedAt,
			&link.RevokeReason,
		); err != nil {
			return nil, fmt.Errorf("scan lineage link: %w", err)
		}
		link.CredentialKind = domain.CredentialKind(kind)
		link.ProvenanceKind = domain.ProvenanceKind(provenance)
		link.Status = domain.LinkStatus(status)
		if revokedAt.Valid {
			val := revokedAt.Int64
			link.RevokedAtMS = &val
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate lineage links: %w", err)
	}
	return out, nil
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
