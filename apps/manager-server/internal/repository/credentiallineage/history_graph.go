package credentiallineage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

func historyExplicitClaim(ctx context.Context, q HistoryReader, edge d.LineageLink) (state, reason string, err error) {
	rows, err := q.QueryContext(ctx, `select provider, old_file_name, new_file_name, old_auth_index, new_auth_index,
		lineage_key, status from upgrade_credential_lineage_links
		where old_file_name = ? or new_file_name = ?`, edge.OldFileName, edge.OldFileName)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	provider := d.CanonicalScopeProvider(edge.Provider)
	overlaps := func(file, index string) bool {
		return file == edge.OldFileName && (strings.EqualFold(index, edge.OldAuthIndex) || strings.EqualFold(index, edge.NewAuthIndex))
	}
	for rows.Next() {
		var p, oldFile, newFile, oldIndex, newIndex, key, status string
		if err := rows.Scan(&p, &oldFile, &newFile, &oldIndex, &newIndex, &key, &status); err != nil {
			return "", "", err
		}
		if d.CanonicalScopeProvider(p) != provider || !(overlaps(oldFile, oldIndex) || overlaps(newFile, newIndex)) {
			continue
		}
		if key != edge.LineageKey {
			return "blocked", "existing_lineage_conflict", nil
		}
		if status == "revoked" {
			state, reason = "revoked", "existing_lineage_revoked"
		} else {
			state, reason = "already_linked", "existing_lineage"
		}
	}
	return state, reason, rows.Err()
}

// Used only with candidates whose file_key was matched to this exact file.
func historyLiveDestinationSQL() string {
	return `exists (select 1 from gateway_credential_source_bindings b
		where b.binding_id = c.binding_id and b.binding_id > 0 and b.retired_at_ms is null
		and b.source_auth_id collate binary = b.physical_name
		and b.physical_name collate binary = ? and b.first_seen_at_ms = c.binding_first_ms
		and lower(trim(b.auth_index)) = c.new_auth_index and ` + normalizedProviderSQL("b.provider") + ` = c.provider)`
}

func historyOtherClaim(ctx context.Context, q HistoryReader, v historyRecord, file string) (bool, error) {
	var claimed bool
	err := q.QueryRowContext(ctx, `select exists (
		select 1 from upgrade_credential_autolink_candidates c
		join upgrade_credential_history_links l on l.candidate_id = c.id and l.status in ('active', 'revoked')
		where c.scope_provider = ? and c.file_key = ? and c.id <> ?
		and (c.old_auth_index in (?, ?) or c.new_auth_index in (?, ?))
		and `+historyLiveDestinationSQL()+`
	)`, d.CanonicalScopeProvider(v.item.Provider), v.fileKey, v.item.ID, v.oldIndex, v.newIndex, v.oldIndex, v.newIndex, file).Scan(&claimed)
	return claimed, err
}

// Persist a terminal marker after the scan fence. An empty scopeProvider
// sweeps the file at scan completion, even if no candidate was produced.
// Never remove a row or disarm a still-live link because a competitor appeared.
func retireOrphanedHistory(ctx context.Context, tx *sql.Conn, file, scopeProvider string, nowMS int64) error {
	where := ` where c.file_key = ? and c.binding_id > 0 and not ` + historyLiveDestinationSQL()
	args := []any{historyFileKey(file), file}
	if scopeProvider != "" {
		where += ` and c.scope_provider = ?`
		args = append(args, scopeProvider)
	}
	records, err := loadHistoryRecords(ctx, tx, where, args...)
	if err != nil {
		return err
	}
	for _, v := range records {
		v.bindingID = 0
		v.item.State, v.item.Reason = "deferred", "evidence_changed"
		v.item.Revision, err = historyRevision(ctx, tx)
		if err != nil {
			return err
		}
		if err := writeHistoryRecord(ctx, tx, v); err != nil {
			return err
		}
		if v.linkStatus == "active" {
			if err := writeHistoryLink(ctx, tx, v.item.ID, "inactive", v.provenance, nowMS); err != nil {
				return err
			}
		}
	}
	return nil
}

// Explicit lineage is authoritative. Install it even when a history edge
// overlaps; switch the history lane off in the same transaction. Don't undo a
// history revocation, and don't revive a shadowed link if CLI later revokes.
func shadowHistoryOnExplicitWrite(ctx context.Context, tx *sql.Conn, link d.LineageLink) error {
	if missing, err := historySchemaMissing(ctx, tx); missing || err != nil {
		return err
	}
	matches, err := loadHistoryRecords(ctx, tx, ` where c.scope_provider = ?
		and ((c.file_key = ? and (c.old_auth_index = ? or c.new_auth_index = ?))
		  or (c.file_key = ? and (c.old_auth_index = ? or c.new_auth_index = ?)))`,
		d.CanonicalScopeProvider(link.Provider), historyFileKey(link.OldFileName), link.OldAuthIndex, link.OldAuthIndex,
		historyFileKey(link.NewFileName), link.NewAuthIndex, link.NewAuthIndex)
	if err != nil {
		return err
	}
	for _, v := range matches {
		if v.orphaned() {
			continue
		}
		before := v
		v.item.State, v.item.Reason = "blocked", "existing_lineage_conflict"
		if v.pair == link.LineageKey {
			if link.Status == d.LinkStatusRevoked {
				v.item.State, v.item.Reason = "revoked", "existing_lineage_revoked"
			} else {
				v.item.State, v.item.Reason = "already_linked", "existing_lineage"
			}
		}
		if v.linkStatus == "active" {
			v.linkStatus = "inactive"
		}
		if v == before {
			continue
		}
		v.item.Revision, err = historyRevision(ctx, tx)
		if err != nil {
			return err
		}
		if err := writeHistoryRecord(ctx, tx, v); err != nil {
			return err
		}
		if before.linkStatus != v.linkStatus {
			if err := writeHistoryLink(ctx, tx, v.item.ID, v.linkStatus, v.provenance, link.UpdatedAtMS); err != nil {
				return err
			}
		}
	}
	return nil
}

func activeHistoryEdge(ctx context.Context, q HistoryReader, v historyRecord) (d.LineageLink, error) {
	h, err := v.candidate(ctx, q)
	if err != nil {
		return d.LineageLink{}, err
	}
	if !historyProofWindow(h.Candidate) {
		return d.LineageLink{}, d.ErrHistoryStale
	}
	if _, err := checkHistoryCurrent(ctx, q, h, false); err != nil {
		return d.LineageLink{}, err
	}
	link := historyEdge(h.Candidate, v.provenance)
	state, _, err := historyExplicitClaim(ctx, q, link)
	if err != nil {
		return d.LineageLink{}, err
	}
	if state != "" {
		return d.LineageLink{}, d.ErrHistoryStale
	}
	link.LineageKey, link.CreatedAtMS = v.pair, v.createdAt
	return link, nil
}

func loadHistoryGraphLinks(ctx context.Context, q HistoryReader, clause string, args []any) ([]d.LineageLink, error) {
	if missing, err := historySchemaMissing(ctx, q); missing || err != nil {
		return nil, err
	}
	records, err := loadHistoryRecords(ctx, q, " where l.status = 'active'"+clause, args...)
	if err != nil {
		return nil, err
	}
	links := make([]d.LineageLink, 0, len(records))
	for _, v := range records {
		link, err := activeHistoryEdge(ctx, q, v)
		if errors.Is(err, d.ErrHistoryStale) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("check active credential history binding: %w", err)
		}
		links = append(links, link)
	}
	return links, nil
}
