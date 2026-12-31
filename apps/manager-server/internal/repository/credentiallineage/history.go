package credentiallineage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

// HistoryReader is the read side of the transaction used to recheck scan evidence.
type HistoryReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

const maxHistoryRevision = 1<<53 - 1

const historySelect = `select c.id, c.pair_key, c.provider, c.file_key, c.old_auth_index,
	c.new_auth_index, c.binding_id, c.binding_first_ms, c.account_mask, c.state, c.reason,
	c.old_calls, c.new_calls, c.old_tokens, c.new_tokens, c.old_first_ms, c.old_last_ms,
	c.new_first_ms, c.new_last_ms, c.evidence, c.revision, coalesce(l.status, ''),
	coalesce(l.provenance_kind, ''), coalesce(l.created_at_ms, 0)
	from upgrade_credential_autolink_candidates c
	left join upgrade_credential_history_links l on l.candidate_id = c.id`

type historyRecord struct {
	item                    d.HistoryItem // includes the scan state, not the derived link state
	pair, fileKey           string
	oldIndex, newIndex      string
	bindingID, bindingFirst int64
	evidence, linkStatus    string
	provenance              d.ProvenanceKind
	createdAt               int64
}

func readHistoryRecord(row interface{ Scan(...any) error }) (v historyRecord, err error) {
	i := &v.item
	err = row.Scan(&i.ID, &v.pair, &i.Provider, &v.fileKey, &v.oldIndex, &v.newIndex,
		&v.bindingID, &v.bindingFirst, &i.Account, &i.State, &i.Reason, &i.OldCalls, &i.NewCalls,
		&i.OldTokens, &i.NewTokens, &i.OldFirstMS, &i.OldLastMS, &i.NewFirstMS, &i.NewLastMS,
		&v.evidence, &i.Revision, &v.linkStatus, &v.provenance, &v.createdAt)
	return v, err
}

func historyFileKey(file string) string {
	digest := sha256.Sum256([]byte("history-file:v1:" + file))
	return hex.EncodeToString(digest[:])
}

// Rehydrate the exact filename from its original row instead of duplicating
// an identity-bearing filename in the history tables. A deleted/reused row
// must not supply a different locator.
func (v historyRecord) candidate(ctx context.Context, q HistoryReader) (d.HistoryCandidate, error) {
	if v.bindingID <= 0 {
		return d.HistoryCandidate{}, d.ErrHistoryStale
	}
	var file, generation string
	err := q.QueryRowContext(ctx, `select physical_name, coalesce(observed_runtime_generation, '')
		from gateway_credential_source_bindings where binding_id = ? and retired_at_ms is null
		and source_auth_id collate binary = physical_name
		and first_seen_at_ms = ? and lower(trim(auth_index)) = ? and `+normalizedProviderSQL("provider")+` = ?`,
		v.bindingID, v.bindingFirst, v.newIndex, v.item.Provider).Scan(&file, &generation)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && historyFileKey(file) != v.fileKey) {
		return d.HistoryCandidate{}, d.ErrHistoryStale
	}
	if err != nil {
		return d.HistoryCandidate{}, err
	}
	i := v.item
	return d.HistoryCandidate{
		Candidate: d.DiscoveryCandidate{
			Provider: i.Provider, CredentialKind: d.CredentialKindOAuthFile,
			OldFileName: file, NewFileName: file, OldAuthIndex: v.oldIndex, NewAuthIndex: v.newIndex,
			OldEventCount: i.OldCalls, NewEventCount: i.NewCalls, OldFirstSeenMS: i.OldFirstMS,
			OldLastSeenMS: i.OldLastMS, NewFirstSeenMS: i.NewFirstMS, NewLastSeenMS: i.NewLastMS,
			BindingFirstSeenMS: v.bindingFirst, DestinationRuntimeGeneration: generation,
		},
		State: i.State, Reason: i.Reason, OldTokens: i.OldTokens, NewTokens: i.NewTokens, Evidence: v.evidence,
	}, nil
}

// Only reveal a plain account email from the exact binding snapshot assessed
// by the scan. Runtime IDs, project IDs, and file names are never labels.
func (v historyRecord) fullAccountLabel(ctx context.Context, q HistoryReader, gate historyGate) (string, error) {
	evidence, valid := parseHistoryEvidence(v.evidence)
	if !valid || gate.state != "ready" || evidence.Gate != gate.fingerprint {
		return "", nil
	}
	candidate, err := v.candidate(ctx, q)
	if errors.Is(err, d.ErrHistoryStale) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	c := candidate.Candidate
	if evidence.Pair != historyPairDigest(c) {
		return "", nil
	}
	bindings, err := historyBindings(ctx, q, c.NewFileName)
	if err != nil {
		return "", err
	}
	if len(bindings) != 1 || bindings[0].BindingID != v.bindingID || historyBindingDigest(bindings) != evidence.Binding {
		return "", nil
	}
	var active bool
	if err := q.QueryRowContext(ctx, `select exists(select 1 from gateway_credential_identities where id = ? and lifecycle = 'active')`, bindings[0].CredentialID).Scan(&active); err != nil || !active {
		return "", err
	}
	label := bindings[0].AccountSnapshot
	if _, ok := d.ExtractPlainEmail(label, c.NewFileName); !ok || !d.ValidateAccountSnapshot(label) {
		return "", nil
	}
	return label, nil
}

func historyEdge(c d.DiscoveryCandidate, p d.ProvenanceKind) d.LineageLink {
	return (d.LineageLink{
		Provider: c.Provider, CredentialKind: c.CredentialKind, MemberDiscriminator: c.MemberDiscriminator,
		OldAuthIndex: c.OldAuthIndex, OldFileName: c.OldFileName, NewAuthIndex: c.NewAuthIndex, NewFileName: c.NewFileName,
		ValidFromMS: c.OldFirstSeenMS, ValidUntilMS: c.OldLastSeenMS, ProvenanceKind: p,
	}).Normalize()
}

func historyReasonCode(v string) bool {
	switch v {
	case "stable_account_match", "ambiguous_generations", "multiple_active_bindings", "insufficient_identity_evidence",
		"identity_conflict", "overlapping_activity_window", "evidence_warning", "awaiting_new_usage", "existing_lineage",
		"existing_lineage_conflict", "operator_revoked", "existing_lineage_revoked", "evidence_changed":
		return true
	}
	return false
}

func historyAssessment(v string) bool {
	switch v {
	case "auto_eligible", "needs_review", "blocked", "deferred", "already_linked", "revoked":
		return true
	}
	return false
}

func historyConfirmable(state string) bool {
	return state == "auto_eligible" || state == "needs_review"
}

func (v historyRecord) orphaned() bool {
	return v.bindingID == 0 && v.item.State == "deferred" && v.item.Reason == "evidence_changed"
}

func historyDisplayMask(v string) string {
	if len(v) < 4 {
		return "••••"
	}
	ch := v[0]
	if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
		return string(ch) + "••••"
	}
	return "••••"
}

func historyIndexMask(v string) string {
	// Suffixes are only meaningful for the canonical opaque CPA index format.
	if len(v) == 16 {
		if _, err := hex.DecodeString(v); err == nil {
			return "••••" + v[12:]
		}
	}
	return historyDisplayMask(v)
}

func historyRevision(ctx context.Context, q HistoryReader) (int64, error) {
	var latest int64
	err := q.QueryRowContext(ctx, `select coalesce(max(revision), 0) from upgrade_credential_autolink_candidates`).Scan(&latest)
	if err == nil && latest >= maxHistoryRevision {
		return 0, errors.New("credential history revision exhausted")
	}
	return latest + 1, err
}

func historyBindingID(ctx context.Context, q HistoryReader, c d.DiscoveryCandidate, edge d.LineageLink) (int64, error) {
	if c.BindingFirstSeenMS <= 0 {
		return 0, nil
	}
	var id int64
	err := q.QueryRowContext(ctx, `select binding_id from gateway_credential_source_bindings
		where retired_at_ms is null and physical_name collate binary = ? and lower(trim(auth_index)) = ?
		and source_auth_id collate binary = physical_name
		and first_seen_at_ms = ? and `+normalizedProviderSQL("provider")+` = ?
		order by binding_id limit 1`, edge.NewFileName, edge.NewAuthIndex, c.BindingFirstSeenMS, edge.Provider).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func writeHistoryRecord(ctx context.Context, tx *sql.Conn, v historyRecord) error {
	i := v.item
	_, err := tx.ExecContext(ctx, `insert into upgrade_credential_autolink_candidates (
		id, pair_key, provider, scope_provider, file_key, old_auth_index, new_auth_index,
		binding_id, binding_first_ms, account_mask, state, reason, old_calls, new_calls, old_tokens, new_tokens,
		old_first_ms, old_last_ms, new_first_ms, new_last_ms, evidence, revision)
		values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		on conflict(id) do update set binding_id = excluded.binding_id, binding_first_ms = excluded.binding_first_ms,
		account_mask = excluded.account_mask, state = excluded.state, reason = excluded.reason,
		old_calls = excluded.old_calls, new_calls = excluded.new_calls, old_tokens = excluded.old_tokens,
		new_tokens = excluded.new_tokens, old_first_ms = excluded.old_first_ms, old_last_ms = excluded.old_last_ms,
		new_first_ms = excluded.new_first_ms, new_last_ms = excluded.new_last_ms, evidence = excluded.evidence,
		revision = excluded.revision`, i.ID, v.pair, i.Provider, d.CanonicalScopeProvider(i.Provider), v.fileKey,
		v.oldIndex, v.newIndex, v.bindingID, v.bindingFirst, i.Account, i.State, i.Reason,
		i.OldCalls, i.NewCalls, i.OldTokens, i.NewTokens, i.OldFirstMS, i.OldLastMS,
		i.NewFirstMS, i.NewLastMS, v.evidence, i.Revision)
	return err
}

func writeHistoryLink(ctx context.Context, tx *sql.Conn, id, status string, p d.ProvenanceKind, nowMS int64) error {
	_, err := tx.ExecContext(ctx, `insert into upgrade_credential_history_links
		(candidate_id, provenance_kind, status, created_at_ms, updated_at_ms) values (?, ?, ?, ?, ?)
		on conflict(candidate_id) do update set provenance_kind = excluded.provenance_kind,
		status = excluded.status, updated_at_ms = max(updated_at_ms, excluded.updated_at_ms)`, id, p, status, nowMS, nowMS)
	return err
}

func historyProofWindow(c d.DiscoveryCandidate) bool {
	return c.OldEventCount > 0 && c.NewEventCount > 0 && c.OldFirstSeenMS > 0 &&
		c.OldLastSeenMS >= c.OldFirstSeenMS && c.NewFirstSeenMS > c.OldLastSeenMS &&
		c.NewLastSeenMS >= c.NewFirstSeenMS && c.BindingFirstSeenMS > c.OldLastSeenMS
}

// SaveHistoryCandidate serializes the scan fence, conflict check and write. A
// stale fence changes neither the existing history edge nor its revision.
func (r *Repository) SaveHistoryCandidate(ctx context.Context, h d.HistoryCandidate, nowMS int64, check func(context.Context, HistoryReader) error) error {
	if r == nil || r.db == nil {
		return errors.New("credential lineage repository is not initialized")
	}
	c := h.Candidate
	edge := historyEdge(c, d.ProvenanceHistoryAuto)
	_, validEvidence := parseHistoryEvidence(h.Evidence)
	if check == nil || edge.Validate() != nil || edge.CredentialKind != d.CredentialKindOAuthFile ||
		edge.MemberDiscriminator != "" || edge.OldFileName != edge.NewFileName ||
		strings.ContainsAny(edge.OldFileName, `/\`) || auditProvider(edge.Provider) != edge.Provider ||
		!historyAssessment(h.State) || !historyReasonCode(h.Reason) ||
		!validEvidence {
		return d.ErrHistoryStale
	}
	return withImmediateTx(ctx, r.db, func(tx *sql.Conn) error {
		if err := check(ctx, tx); err != nil {
			return err
		}
		if err := retireOrphanedHistory(ctx, tx, edge.NewFileName, d.CanonicalScopeProvider(edge.Provider), nowMS); err != nil {
			return err
		}
		prev, err := readHistoryRecord(tx.QueryRowContext(ctx, historySelect+" where c.pair_key = ?", edge.LineageKey))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// The pair key may recur with the same indexes on a new binding.
		// Never move an orphan (including its revocation) to that binding.
		if prev.orphaned() {
			return nil
		}
		bindingID, err := historyBindingID(ctx, tx, c, edge)
		if err != nil {
			return err
		}
		if prev.linkStatus != "" && prev.bindingID > 0 && bindingID != prev.bindingID {
			return nil // Don't overwrite another live binding's link or revocation.
		}
		mask := ""
		if identity := strings.TrimSpace(c.AccountIDSnapshot); identity != "" {
			mask = historyDisplayMask(identity)
		} else if identity := strings.TrimSpace(c.AccountSnapshot); identity != "" {
			mask = historyDisplayMask(identity)
		}
		next := historyRecord{
			item: d.HistoryItem{ID: prev.item.ID, Revision: prev.item.Revision, Provider: edge.Provider,
				Account: mask, State: h.State, Reason: h.Reason, OldCalls: c.OldEventCount, NewCalls: c.NewEventCount,
				OldTokens: h.OldTokens, NewTokens: h.NewTokens, OldFirstMS: c.OldFirstSeenMS, OldLastMS: c.OldLastSeenMS,
				NewFirstMS: c.NewFirstSeenMS, NewLastMS: c.NewLastSeenMS},
			pair: edge.LineageKey, fileKey: historyFileKey(edge.OldFileName), oldIndex: edge.OldAuthIndex, newIndex: edge.NewAuthIndex,
			bindingID: bindingID, bindingFirst: c.BindingFirstSeenMS, evidence: h.Evidence,
			linkStatus: prev.linkStatus, provenance: prev.provenance, createdAt: prev.createdAt,
		}
		if next.item.ID == "" {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return err
			}
			next.item.ID = hex.EncodeToString(id[:])
		}
		if err := assessHistorySave(ctx, tx, prev, &next, h, edge); err != nil {
			return err
		}
		if next == prev {
			return nil
		}
		next.item.Revision, err = historyRevision(ctx, tx)
		if err != nil {
			return err
		}
		if err := writeHistoryRecord(ctx, tx, next); err != nil {
			return err
		}
		if next.linkStatus != prev.linkStatus {
			return writeHistoryLink(ctx, tx, next.item.ID, next.linkStatus, next.provenance, nowMS)
		}
		return nil
	})
}

func assessHistorySave(ctx context.Context, tx *sql.Conn, prev historyRecord, next *historyRecord, h d.HistoryCandidate, edge d.LineageLink) error {
	state, reason, err := historyExplicitClaim(ctx, tx, edge)
	if err != nil {
		return err
	}
	if state == "" && (h.State == "auto_eligible" || h.State == "needs_review") {
		claimed, err := historyOtherClaim(ctx, tx, *next, edge.NewFileName)
		if err != nil {
			return err
		}
		if claimed {
			state, reason = "blocked", "existing_lineage_conflict"
		}
	}
	if state != "" {
		next.item.State, next.item.Reason = state, reason
	}
	if next.linkStatus == "active" {
		old, err := prev.candidate(ctx, tx)
		if err == nil {
			if prev.provenance == d.ProvenanceHistoryManual {
				_, err = checkHistoryCurrent(ctx, tx, old, false)
			} else {
				err = checkHistoryBinding(ctx, tx, old)
			}
		}
		if err != nil && !errors.Is(err, d.ErrHistoryStale) {
			return err
		}
		acceptable := next.item.State == "auto_eligible" ||
			next.item.State == "needs_review" && prev.provenance == d.ProvenanceHistoryManual &&
				next.item.State == prev.item.State && next.item.Reason == prev.item.Reason
		if err != nil || !acceptable || next.bindingID != prev.bindingID ||
			next.item.OldFirstMS != prev.item.OldFirstMS || next.item.OldLastMS != prev.item.OldLastMS {
			next.linkStatus = "inactive"
		}
	}
	if next.item.State == "auto_eligible" && next.linkStatus == "inactive" {
		next.item.State, next.item.Reason = "needs_review", "evidence_changed"
	}
	// Check the tail before publishing a manually confirmable row as well
	// as before linking; its insert watch will cover later mutations.
	if !historyConfirmable(next.item.State) {
		return nil
	}
	if next.bindingID == 0 || !historyProofWindow(h.Candidate) {
		if next.item.State == "auto_eligible" && next.linkStatus != "revoked" {
			return d.ErrHistoryStale
		}
		return nil
	}
	if err := checkHistoryEvidence(ctx, tx, h); err != nil {
		return err
	}
	if next.item.State == "auto_eligible" && next.linkStatus == "" {
		next.linkStatus, next.provenance = "active", d.ProvenanceHistoryAuto
	}
	return nil
}

// Share the confirmation fence with the DTO so it offers Restore/Confirm
// only when the stored assessment and its current evidence allow it.
func historyConfirmationBlock(ctx context.Context, q HistoryReader, v historyRecord) (state, reason string, err error) {
	h, err := v.candidate(ctx, q)
	if errors.Is(err, d.ErrHistoryStale) || (err == nil && !historyProofWindow(h.Candidate)) {
		return "deferred", "evidence_changed", nil
	}
	if err != nil {
		return "", "", err
	}
	if state, reason, err = historyExplicitClaim(ctx, q, historyEdge(h.Candidate, d.ProvenanceHistoryManual)); state != "" || err != nil {
		return state, reason, err
	}
	if claimed, err := historyOtherClaim(ctx, q, v, h.Candidate.NewFileName); err != nil {
		return "", "", err
	} else if claimed {
		return "blocked", "existing_lineage_conflict", nil
	}
	if _, err = checkHistoryEstablishedEvidence(ctx, q, h); errors.Is(err, d.ErrHistoryStale) {
		return "deferred", "evidence_changed", nil
	}
	return "", "", err
}

// DecideHistory mutates only the historical lane. Revision and evidence are
// checked while holding the same write lock used by explicit lineage writers.
func (r *Repository) DecideHistory(ctx context.Context, action, id string, revision, nowMS int64) error {
	if r == nil || r.db == nil {
		return errors.New("credential lineage repository is not initialized")
	}
	if id == "" || revision <= 0 || revision > maxHistoryRevision || (action != "confirm" && action != "revoke") {
		return d.ErrHistoryStale
	}
	return withImmediateTx(ctx, r.db, func(tx *sql.Conn) error {
		v, err := readHistoryRecord(tx.QueryRowContext(ctx, historySelect+" where c.id = ?", id))
		if errors.Is(err, sql.ErrNoRows) || (err == nil && revision != v.item.Revision) {
			return d.ErrHistoryStale
		}
		if err != nil {
			return err
		}
		switch action {
		case "confirm":
			if v.linkStatus == "active" || !historyConfirmable(v.item.State) {
				return d.ErrHistoryStale
			}
			if state, _, err := historyConfirmationBlock(ctx, tx, v); err != nil {
				return err
			} else if state != "" {
				return d.ErrHistoryStale
			}
			v.linkStatus, v.provenance = "active", d.ProvenanceHistoryManual
		case "revoke":
			if v.linkStatus != "active" && v.linkStatus != "inactive" {
				return d.ErrHistoryStale
			}
			v.linkStatus = "revoked"
		}
		v.item.Revision, err = historyRevision(ctx, tx)
		if err != nil {
			return err
		}
		if err := writeHistoryRecord(ctx, tx, v); err != nil {
			return err
		}
		return writeHistoryLink(ctx, tx, id, v.linkStatus, v.provenance, nowMS)
	})
}

func loadHistoryRecords(ctx context.Context, q HistoryReader, where string, args ...any) ([]historyRecord, error) {
	rows, err := q.QueryContext(ctx, historySelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []historyRecord
	for rows.Next() {
		v, err := readHistoryRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, v)
	}
	return records, rows.Err()
}

func historySchemaMissing(ctx context.Context, q HistoryReader) (bool, error) {
	present, err := rebindObjectExists(ctx, q, "table", "upgrade_credential_history_links")
	return !present, err
}

// HistoryItems returns masked read models only (never locators or evidence).
func (r *Repository) HistoryItems(ctx context.Context) ([]d.HistoryItem, error) {
	return r.historyItems(ctx, false)
}

// HistoryItemsFull returns history read models with unmasked display labels
// resolved from verified live bindings alongside the masked defaults.
func (r *Repository) HistoryItemsFull(ctx context.Context) ([]d.HistoryItem, error) {
	return r.historyItems(ctx, true)
}

func (r *Repository) historyItems(ctx context.Context, includeFull bool) ([]d.HistoryItem, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("credential lineage repository is not initialized")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	items := make([]d.HistoryItem, 0)
	if missing, err := historySchemaMissing(ctx, tx); missing || err != nil {
		return items, err
	}
	records, err := loadHistoryRecords(ctx, tx, " order by c.provider, c.id")
	if err != nil {
		return nil, err
	}
	var gate historyGate
	if includeFull && len(records) != 0 {
		gate, err = readHistoryGate(ctx, tx)
		if err != nil {
			return nil, err
		}
	}
	for _, v := range records {
		i := v.item
		i.OldIndex, i.NewIndex = historyIndexMask(v.oldIndex), historyIndexMask(v.newIndex)
		if includeFull {
			fullAccount, err := v.fullAccountLabel(ctx, tx, gate)
			if err != nil {
				return nil, fmt.Errorf("resolve full credential history account: %w", err)
			}
			i.FullAccount = fullAccount
		}
		switch v.linkStatus {
		case "active":
			_, err := activeHistoryEdge(ctx, tx, v)
			if errors.Is(err, d.ErrHistoryStale) {
				i.State, i.Reason = "deferred", "evidence_changed"
			} else if err != nil {
				return nil, fmt.Errorf("check active credential history binding: %w", err)
			} else if v.provenance == d.ProvenanceHistoryManual {
				i.State, i.Reason = "confirmed", "operator_confirmed"
			} else {
				i.State = "auto_linked"
			}
		default:
			if historyConfirmable(i.State) && (v.bindingID > 0 || v.linkStatus != "") {
				state, reason, err := historyConfirmationBlock(ctx, tx, v)
				if err != nil {
					return nil, fmt.Errorf("check credential history candidate: %w", err)
				}
				if state != "" {
					i.State, i.Reason = state, reason
				} else if v.linkStatus == "revoked" {
					i.State, i.Reason = "revoked", "operator_revoked"
				}
			}
			if v.linkStatus == "revoked" && i.State == "deferred" {
				i.State = "revoked" // Keep the tombstone visible, but don't offer Restore.
			}
		}
		// auto_eligible is a scan verdict, not an API state.
		if i.State == "auto_eligible" {
			i.State = "needs_review"
		}
		items = append(items, i)
	}
	return items, nil
}
