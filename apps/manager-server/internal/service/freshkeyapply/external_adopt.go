package freshkeyapply

import (
	"context"
	"database/sql"
	"errors"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	repo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshkeys"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeys"
)

// maxExternalUnmanagedPreviews bounds the masked previews an External summary
// carries; the count is authoritative and the preview list is illustrative.
const maxExternalUnmanagedPreviews = 5

// ExternalUnmanagedSummary describes the client keys the user's External CPA
// carries that the Manager workspace does not manage yet. It holds no secret:
// previews are the same masked shape the Key list publishes.
type ExternalUnmanagedSummary struct {
	// AdoptableCount counts distinct External credentials the workspace can
	// register as adopted keys right now.
	AdoptableCount int `json:"adoptableCount"`
	// Previews are the masked previews of the adoptable keys, in snapshot order.
	// It is always an array on the wire (empty, never omitted) so a skipped-only
	// summary and an adoptable summary share one shape.
	Previews []string `json:"previews"`
	// SkippedRetiredCount counts External credentials whose digest belongs to a
	// retired identity, secret history, a pending rotation or a conflicting
	// binding: a canonical record can never be created for them.
	SkippedRetiredCount int `json:"skippedRetiredCount,omitempty"`
	// SkippedAdminKeyCount counts External credentials that match the Manager
	// Admin Key, which is refused as a client key.
	SkippedAdminKeyCount int `json:"skippedAdminKeyCount,omitempty"`
}

// Empty reports whether the summary carries nothing worth surfacing to the page.
func (s ExternalUnmanagedSummary) Empty() bool {
	return s.AdoptableCount == 0 && s.SkippedRetiredCount == 0 && s.SkippedAdminKeyCount == 0
}

// ExternalAdoptResult is the outcome of one one-click adopt: every unmanaged
// External key is classified, and the adoptable ones are registered locally.
type ExternalAdoptResult struct {
	AdoptedCount         int `json:"adoptedCount"`
	AlreadyManagedCount  int `json:"alreadyManagedCount"`
	SkippedRetiredCount  int `json:"skippedRetiredCount"`
	SkippedAdminKeyCount int `json:"skippedAdminKeyCount"`
}

// externalKeyClassification partitions the External CPA's keys between the
// workspace's managed records and the categories of an unmanaged key. Every
// input is a digest or a masked preview; the plaintext secret only leaves this
// struct into `eligible` for registration.
type externalKeyClassification struct {
	eligible       []string
	alreadyManaged int
	skippedRetired int
	skippedAdmin   int
	previews       []string
}

// classifyExternalKeys is the single classification both the read-only summary
// and the adopt write use. uniqueExternalKeys fixes the snapshot order and
// drops duplicates the user's configuration file may carry.
func classifyExternalKeys(
	ctx context.Context,
	keysRepo *repo.Repository,
	bySecret map[string]freshkeys.Key,
	snapshotKeys []string,
	isAdminSecret func(secret string) (bool, error),
) (externalKeyClassification, error) {
	var result externalKeyClassification
	unique := uniqueExternalKeys(snapshotKeys)
	unmanaged := make([]string, 0, len(unique))
	hashes := make([]string, 0, len(unique))
	for _, secret := range unique {
		if secret == "" {
			continue
		}
		if _, managed := bySecret[secret]; managed {
			result.alreadyManaged++
			continue
		}
		unmanaged = append(unmanaged, secret)
		hashes = append(hashes, freshkeys.SecretDigest(secret))
	}
	if len(unmanaged) == 0 {
		return result, nil
	}
	states, err := keysRepo.ClassifySecretHashes(ctx, hashes)
	if err != nil {
		return externalKeyClassification{}, err
	}
	for i, secret := range unmanaged {
		state, ok := states[hashes[i]]
		switch {
		case ok && state == repo.HashManaged:
			result.alreadyManaged++
			continue
		case ok && state == repo.HashUnbound:
			// eligible, subject to the admin-key check below
		default:
			// Fail closed: any unknown or non-unbound state is not adoptable.
			result.skippedRetired++
			continue
		}
		if isAdminSecret != nil {
			matched, adminErr := isAdminSecret(secret)
			if adminErr != nil {
				return externalKeyClassification{}, adminErr
			}
			if matched {
				result.skippedAdmin++
				continue
			}
		}
		result.eligible = append(result.eligible, secret)
		if len(result.previews) < maxExternalUnmanagedPreviews {
			result.previews = append(result.previews, model.MaskedImportedClientKey(secret))
		}
	}
	return result, nil
}

// summaryOf projects the classification onto the wire shape the page reads.
// An empty summary is nil so the page hides the banner with no extra work.
func (c externalKeyClassification) summary() *ExternalUnmanagedSummary {
	if c.alreadyManaged == 0 && len(c.eligible) == 0 && c.skippedRetired == 0 && c.skippedAdmin == 0 {
		return nil
	}
	previews := c.previews
	if previews == nil {
		previews = []string{}
	}
	summary := &ExternalUnmanagedSummary{
		AdoptableCount:       len(c.eligible),
		Previews:             previews,
		SkippedRetiredCount:  c.skippedRetired,
		SkippedAdminKeyCount: c.skippedAdmin,
	}
	if summary.Empty() {
		return nil
	}
	return summary
}

// AdoptExternalKeys registers every unmanaged key the user's External CPA
// carries into the Manager workspace as adopted Client Keys. It is strictly
// read-then-register-local: the user's CPA is never written, so existing
// clients see no disruption. A journaled operation that is still in flight
// blocks the call with repo.ErrConflict, and a repeated call is idempotent.
//
// Identity fencing: the snapshot is read from one verified External target, and
// the target is re-resolved (identity + generation) immediately before the
// local registration commits. A rebind, generation bump or in-flight operation
// between the snapshot and the commit fails closed instead of registering keys
// bound to a moved target.
func (s *Service) AdoptExternalKeys(
	ctx context.Context,
	generation uint64,
	isAdminSecret func(string) (bool, error),
) (ExternalAdoptResult, error) {
	s = s.active()
	var result ExternalAdoptResult
	if s == nil || s.profile != ProfileExternal || s.repo == nil || s.keys == nil {
		return result, ErrExternalUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	latest, err := s.reconcileUnsettledLatestLocked(ctx, generation)
	if err != nil {
		return result, err
	}
	if latest != nil && !latest.IsTerminal() {
		return result, repo.ErrConflict
	}
	install, err := s.externalTarget(ctx, generation)
	if err != nil {
		return result, err
	}
	if install.Identity == "" {
		return result, ErrExternalUnavailable
	}
	w := s.externalKeyWire(install)
	if w == nil {
		return result, ErrExternalUnavailable
	}
	snap, err := w.ExternalKeySnapshot(ctx, install.ManagementKey)
	if err != nil {
		return result, err
	}
	_, bySecret, _, err := s.keys.ActiveSecretMap(ctx)
	if err != nil {
		return result, err
	}
	classified, err := classifyExternalKeys(ctx, s.repo, bySecret, snap.Keys, isAdminSecret)
	if err != nil {
		return result, err
	}
	result.AlreadyManagedCount = classified.alreadyManaged
	result.SkippedRetiredCount = classified.skippedRetired
	result.SkippedAdminKeyCount = classified.skippedAdmin
	if len(classified.eligible) == 0 {
		return result, nil
	}

	// Re-verify the target and that no journaled operation is in flight
	// immediately before committing local registration.
	confirmed, err := s.externalTarget(ctx, generation)
	if err != nil {
		return ExternalAdoptResult{}, err
	}
	if confirmed.Identity != install.Identity || confirmed.Checkpoint != install.Checkpoint {
		return ExternalAdoptResult{}, cpa.ErrExternalTargetMoved
	}
	latest, err = s.reconcileUnsettledLatestLocked(ctx, generation)
	if err != nil {
		return ExternalAdoptResult{}, err
	}
	if latest != nil && !latest.IsTerminal() {
		return ExternalAdoptResult{}, repo.ErrConflict
	}
	var beforeCommit func(context.Context, *sql.Tx) error
	if s.externalCommitFence != nil {
		fence := s.externalCommitFence
		expected := confirmed
		beforeCommit = func(ctx context.Context, tx *sql.Tx) error {
			return fence(ctx, tx, expected)
		}
	}
	registered, inserted, regErr := s.keys.RegisterAdoptedForRuntimeWithCommitCheck(ctx, confirmed.Identity, classified.eligible, beforeCommit)
	if regErr != nil {
		if errors.Is(regErr, freshkeys.ErrAdoptedSecretRetired) ||
			errors.Is(regErr, repo.ErrRetired) || errors.Is(regErr, repo.ErrSourceOwned) {
			return ExternalAdoptResult{}, repo.ErrConflict
		}
		return ExternalAdoptResult{}, regErr
	}
	// A concurrent create between classification and registration replays the
	// existing record; only newly inserted records count as adopted.
	result.AdoptedCount = inserted
	result.AlreadyManagedCount += len(registered) - inserted
	return result, nil
}
