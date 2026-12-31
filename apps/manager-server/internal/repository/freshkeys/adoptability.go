package freshkeys

import (
	"context"
	"database/sql"
	"errors"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
)

// HashBindingState is the read-only verdict one secret digest gets against the
// durable records a canonical Client Key is fenced by. It mirrors the refusal
// conditions of stageAdoptedTx, so a digest this layer refuses is exactly one
// StageAdopted refuses too.
type HashBindingState int

const (
	// HashUnbound means no durable record holds the digest: the secret is new.
	HashUnbound HashBindingState = iota
	// HashManaged means a non-retired canonical identity already owns the
	// digest (active or passively missing): registering it again replays that
	// identity.
	HashManaged
	// HashRetired means the digest belongs to a superseded record, a secret
	// history row, a retired source binding, a pending rotation's new secret,
	// or an active binding whose identity conflicts with another record. A
	// canonical record can never be created for it.
	HashRetired
)

// ClassifySecretHashes evaluates every digest in one read transaction, so a
// batch sees one consistent snapshot of the canonical records.
func (r *Repository) ClassifySecretHashes(ctx context.Context, hashes []string) (map[string]HashBindingState, error) {
	out := make(map[string]HashBindingState, len(hashes))
	if len(hashes) == 0 {
		return out, nil
	}
	if r == nil || r.db == nil {
		return nil, errors.New("invalid client key repository")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, hash := range hashes {
		if _, seen := out[hash]; seen {
			continue
		}
		state, err := classifySecretHashTx(ctx, tx, hash)
		if err != nil {
			return nil, err
		}
		out[hash] = state
	}
	return out, nil
}

// ClassifySecretHash is ClassifySecretHashes for one digest.
func (r *Repository) ClassifySecretHash(ctx context.Context, hash string) (HashBindingState, error) {
	states, err := r.ClassifySecretHashes(ctx, []string{hash})
	if err != nil {
		return HashUnbound, err
	}
	return states[hash], nil
}

func classifySecretHashTx(ctx context.Context, tx *sql.Tx, hash string) (HashBindingState, error) {
	if !identity.IsValidSHA256Hex(hash) {
		return HashUnbound, errors.New("invalid client secret digest")
	}
	existing, err := byHash(ctx, tx, hash)
	if err != nil {
		return HashUnbound, err
	}
	activeRows, retiredRows, err := inspectSourceHashBindingsTx(ctx, tx, hash)
	if err != nil {
		return HashUnbound, err
	}
	if existing != nil {
		if existing.Identity.Lifecycle == identity.LifecycleSuperseded {
			return HashRetired, nil
		}
		if len(activeRows) == 0 && len(retiredRows) > 0 {
			return HashRetired, nil
		}
		for _, row := range activeRows {
			if !validActiveSourceBindingRow(row) || !row.hasIdentity || row.identity.Validate() != nil || row.identity.Lifecycle == identity.LifecycleSuperseded {
				return HashRetired, nil
			}
			if row.apiKeyID != existing.Identity.ID {
				return HashRetired, nil
			}
		}
		otherHashConflict, err := hasOtherActiveHashForIdentityTx(ctx, tx, existing.Identity.ID, hash)
		if err != nil {
			return HashUnbound, err
		}
		if otherHashConflict {
			return HashRetired, nil
		}
		return HashManaged, nil
	}
	var histCandidateExists bool
	if err = tx.QueryRowContext(ctx, "select exists(select 1 from fresh_client_api_key_secret_history where secret_hash = ?)", hash).Scan(&histCandidateExists); err != nil {
		return HashUnbound, err
	}
	if histCandidateExists {
		return HashRetired, nil
	}
	var rotCandidateExists bool
	if err = tx.QueryRowContext(ctx, "select exists(select 1 from fresh_client_api_key_rotations where new_secret_hash = ?)", hash).Scan(&rotCandidateExists); err != nil {
		return HashUnbound, err
	}
	if rotCandidateExists {
		return HashRetired, nil
	}
	if len(activeRows) == 0 && len(retiredRows) > 0 {
		return HashRetired, nil
	}
	if len(activeRows) > 0 {
		for _, row := range activeRows {
			if !validActiveSourceBindingRow(row) || !row.hasIdentity || row.identity.Validate() != nil || row.identity.Lifecycle == identity.LifecycleSuperseded {
				return HashRetired, nil
			}
		}
		boundIdentity := activeRows[0].identity
		for _, row := range activeRows[1:] {
			if row.apiKeyID != boundIdentity.ID {
				return HashRetired, nil
			}
		}
		var keyIDAlreadyStaged bool
		if err = tx.QueryRowContext(ctx, "select exists(select 1 from fresh_client_api_keys where api_key_id=?)", string(boundIdentity.ID)).Scan(&keyIDAlreadyStaged); err != nil {
			return HashUnbound, err
		}
		if keyIDAlreadyStaged {
			return HashRetired, nil
		}
		otherHashConflict, err := hasOtherActiveHashForIdentityTx(ctx, tx, boundIdentity.ID, hash)
		if err != nil {
			return HashUnbound, err
		}
		if otherHashConflict {
			return HashRetired, nil
		}
		// An active source binding without a staged record would be bound at
		// registration; the digest is adoptable.
		return HashUnbound, nil
	}
	return HashUnbound, nil
}

// IsAdoptableHash reports whether stageAdoptedTx would register a new record for
// this digest instead of replaying an existing identity or refusing it.
func (r *Repository) IsAdoptableHash(ctx context.Context, hash string) (bool, error) {
	state, err := r.ClassifySecretHash(ctx, hash)
	if err != nil {
		return false, err
	}
	return state == HashUnbound, nil
}
