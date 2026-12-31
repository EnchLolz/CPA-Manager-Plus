package credentiallineage

import (
	"context"
	"errors"
	"strings"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	r "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
)

func (s *Service) scanStep(ctx context.Context) (bool, error) {
	f, more, err := s.repo.HistoryScanPage(ctx)
	if errors.Is(err, d.ErrHistoryStale) {
		return true, nil
	}
	if err != nil || f == nil {
		return more, err
	}

	waitingIndex := ""
	for _, b := range f.Bindings {
		if !safeDiscoveryLocator(b.Provider, b.AuthIndex, b.PhysicalName) || b.AuthIndex == "" || b.Provider == "" ||
			b.SourceAuthID != b.PhysicalName || !strings.HasSuffix(strings.ToLower(b.PhysicalName), ".json") ||
			strings.ContainsAny(b.PhysicalName, `/\`) || strings.ContainsAny(b.SourceAuthID, `/\`) {
			continue
		}
		var groups []r.UsageEventIdentityGroup
		var newGroup *r.HistoryUsageGroup
		active := 0
		for _, other := range f.Bindings {
			if b.Provider == other.Provider {
				active++
			}
		}
		for _, g := range f.Groups {
			if g.Provider != b.Provider {
				continue
			}
			groups = append(groups, g.UsageEventIdentityGroup)
			if g.AuthIndex == b.AuthIndex {
				newGroup = g
			}
		}
		for _, old := range f.Groups {
			if old.Provider != b.Provider || old.AuthIndex == b.AuthIndex || old.MinTimestampMS >= f.Cutoff {
				continue
			}
			oldIsStillActive := false
			for _, binding := range f.Bindings {
				if binding.Provider == b.Provider && binding.AuthIndex == old.AuthIndex {
					oldIsStillActive = true
					break
				}
			}
			h := evaluateHistoryCandidate(f.Cutoff, b, active, groups, old, newGroup, f.Overflow || len(f.Bindings) >= 65)
			if oldIsStillActive {
				h.State, h.Reason = "blocked", "overlapping_activity_window"
			}
			if f.EvidenceIncomplete && (h.State == "auto_eligible" || h.State == "needs_review" || h.State == "deferred") {
				// The remaining rows cannot prove uniqueness. Do not offer a
				// confirmation that would bypass the same evidence boundary.
				h.State, h.Reason = "blocked", "evidence_warning"
			}
			state, err := s.repo.ExistingHistoryLineage(ctx, h.Candidate)
			if errors.Is(err, d.ErrHistoryStale) {
				continue // malformed locator, not concurrent scan progress
			}
			if err != nil {
				return false, err
			}
			switch state {
			case "already_linked":
				h.State, h.Reason = state, "existing_lineage"
			case "revoked":
				if h.State != "blocked" && h.State != "deferred" {
					h.State, h.Reason = state, "existing_lineage"
				}
			case "blocked":
				h.State, h.Reason = "blocked", "existing_lineage_conflict"
			}
			if h.State == "deferred" && active == 1 {
				waitingIndex = b.AuthIndex
			}
			h.Evidence = f.Evidence(h.Candidate, newGroup)
			if err := s.repo.SaveHistoryCandidate(ctx, h, s.nowMS(), f.Check); err != nil {
				if errors.Is(err, d.ErrHistoryStale) {
					if err := s.repo.RefreshHistoryScanFile(ctx, f); err != nil && !errors.Is(err, d.ErrHistoryStale) {
						return false, err
					}
					return true, nil
				}
				return false, err
			}
		}
	}
	if err := s.repo.FinishHistoryScanFile(ctx, f, waitingIndex); err != nil && !errors.Is(err, d.ErrHistoryStale) {
		return false, err
	}
	return true, nil
}

func evaluateHistoryCandidate(cutoff int64, b r.ActiveCredentialBinding, active int, groups []r.UsageEventIdentityGroup,
	old, newGroup *r.HistoryUsageGroup, overflow bool) d.HistoryCandidate {
	var newFacts r.UsageEventIdentityGroup
	if newGroup != nil {
		newFacts = newGroup.UsageEventIdentityGroup
	}
	candidate := evaluateDiscoveryCandidate(b, active, groups, old.UsageEventIdentityGroup, newFacts, newGroup != nil,
		false, nil, func(_, _, _, _, _, _ string) bool { return false })
	h := d.HistoryCandidate{Candidate: candidate, OldTokens: old.Tokens}
	if newGroup != nil {
		h.NewTokens = newGroup.Tokens
	}
	set := func(state, reason string) d.HistoryCandidate { h.State, h.Reason = state, reason; return h }

	if old.NonOAuth || (newGroup != nil && newGroup.NonOAuth) {
		return set("blocked", "identity_conflict")
	}
	if old.MinTimestampMS <= 0 || old.MaxTimestampMS >= cutoff || b.FirstSeenAtMS < cutoff ||
		(newGroup != nil && newGroup.MinTimestampMS < cutoff) {
		return set("blocked", "overlapping_activity_window")
	}
	for _, reason := range candidate.BlockReasons {
		switch reason {
		case "multiple_active_bindings", "ambiguous_display_identity", "insufficient_identity_evidence":
			// These are ambiguity, not affirmative evidence of a different identity.
		case "overlapping_activity_window", "overlapping_historical_indexes":
			return set("blocked", "overlapping_activity_window")
		default:
			return set("blocked", "identity_conflict")
		}
	}
	if overflow || old.Overflow || (newGroup != nil && newGroup.Overflow) {
		return set("blocked", "identity_conflict")
	}
	if active != 1 {
		return set("needs_review", "multiple_active_bindings")
	}
	if newGroup == nil {
		return set("deferred", "awaiting_new_usage")
	}
	if len(groups) != 2 {
		return set("needs_review", "ambiguous_generations")
	}
	if len(candidate.Warnings) != 0 {
		return set("needs_review", "evidence_warning")
	}
	if !stableHistoryIdentity(b, old.UsageEventIdentityGroup, newFacts) {
		return set("needs_review", "insufficient_identity_evidence")
	}
	return set("auto_eligible", "stable_account_match")
}

func stableHistoryIdentity(b r.ActiveCredentialBinding, old, new r.UsageEventIdentityGroup) bool {
	oldEmail := collectLowerEmails(old.AccountSnapshots, b.PhysicalName)
	newEmail := collectLowerEmails(append(append([]string(nil), new.AccountSnapshots...), b.AccountSnapshot), b.PhysicalName)
	if matchingSingleton(oldEmail, newEmail) {
		return true
	}
	// For project-bearing providers, a workspace/project is not proof of the
	// account that owns it. Codex requires both its workspace and member checks
	// in the shared discovery evaluator, so a workspace ID alone is not enough.
	if b.Provider == "codex" || isProjectBearingNonCodexProvider(b.Provider) {
		return false
	}
	oldIDs := dedupeNonEmpty(old.AccountIDSnapshots)
	newIDs := dedupeNonEmpty(append(append([]string(nil), new.AccountIDSnapshots...), b.AccountIDSnapshot))
	if !matchingNonFilenameID(oldIDs, newIDs, b.Provider, b.PhysicalName) {
		return false
	}
	id := oldIDs[0]
	if strings.EqualFold(id, b.SourceAuthID) || strings.EqualFold(id, old.AuthIndex) || strings.EqualFold(id, new.AuthIndex) {
		return false
	}
	for _, group := range []r.UsageEventIdentityGroup{old, new} {
		for _, value := range append(append([]string(nil), group.ProjectIDSnapshots...), group.RawAuthIDs...) {
			if strings.EqualFold(id, value) {
				return false
			}
		}
	}
	return true
}
