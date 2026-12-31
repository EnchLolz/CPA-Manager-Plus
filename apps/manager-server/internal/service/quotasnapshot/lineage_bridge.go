package quotasnapshot

import (
	"context"
	"math"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/codexquota"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshotrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func normalizeCodexForQuery(
	provider string,
	candidates []model.AccountQuotaSnapshot,
	states []model.AccountQuotaWindowState,
) ([]model.AccountQuotaSnapshot, []model.AccountQuotaWindowState) {
	stateByID := make(map[int64]model.AccountQuotaWindowState, len(states))
	for _, state := range states {
		stateByID[state.ID] = state
	}
	explicitScopedCandidates := make(map[string]struct{})
	for _, candidate := range candidates {
		state, hasState := stateByID[candidate.LogicalWindowID]
		if hasState && state.Availability == "inactive" {
			continue
		}
		scope := codexquota.ScopeFromFields(
			candidate.ModelScopeKind,
			candidate.ModelScopeKey,
			unmarshalStringList(candidate.ModelIDsJSON),
		)
		if provider == "codex" && scope.Kind != "all" {
			explicitScopedCandidates[codexQueryScopeKey(candidate.ProviderWindowID, candidate.WindowKind, scope)] = struct{}{}
		}
	}
	normalizedCandidates := candidates[:0]
	for index := range candidates {
		state, hasState := stateByID[candidates[index].LogicalWindowID]
		if hasState && state.Availability == "inactive" {
			normalizedCandidates = append(normalizedCandidates, candidates[index])
			continue
		}
		wasLegacyScoped := normalizeCodexSnapshotForQuery(&candidates[index])
		if wasLegacyScoped {
			scope := codexquota.ScopeFromFields(
				candidates[index].ModelScopeKind,
				candidates[index].ModelScopeKey,
				unmarshalStringList(candidates[index].ModelIDsJSON),
			)
			if _, exists := explicitScopedCandidates[codexQueryScopeKey(candidates[index].ProviderWindowID, candidates[index].WindowKind, scope)]; exists {
				continue
			}
		}
		normalizedCandidates = append(normalizedCandidates, candidates[index])
	}
	candidates = normalizedCandidates

	explicitScopedStates := make(map[string]struct{})
	for _, state := range states {
		if state.Availability == "inactive" {
			continue
		}
		scope := codexquota.ScopeFromFields(state.ModelScopeKind, state.ModelScopeKey, unmarshalStringList(state.ModelIDsJSON))
		if provider == "codex" && scope.Kind != "all" {
			explicitScopedStates[codexQueryScopeKey(state.ProviderWindowID, state.WindowKind, scope)] = struct{}{}
		}
	}
	normalizedStates := states[:0]
	for index := range states {
		if states[index].Availability == "inactive" {
			normalizedStates = append(normalizedStates, states[index])
			continue
		}
		wasLegacyScoped := normalizeCodexWindowStateForQuery(&states[index])
		if wasLegacyScoped {
			scope := codexquota.ScopeFromFields(states[index].ModelScopeKind, states[index].ModelScopeKey, unmarshalStringList(states[index].ModelIDsJSON))
			if _, exists := explicitScopedStates[codexQueryScopeKey(states[index].ProviderWindowID, states[index].WindowKind, scope)]; exists {
				continue
			}
		}
		normalizedStates = append(normalizedStates, states[index])
	}
	return candidates, normalizedStates
}

// Quota rows do not store the raw credential snapshots. Only the physical
// file/index key, together with the stored provider, can prove their owner.
func exactQuotaFileIndexKey(provider, file, index string) string {
	if file == "" || index == "" {
		return ""
	}
	key, _ := usageidentity.LegacyAccountKey(usageidentity.Fields{
		AuthProviderSnapshot: provider, AuthFileSnapshot: file, AuthIndex: index,
	})
	return key
}

func historyOnlyQuotaAncestor(scope credentiallineage.CredentialHistoryScope, target credentiallineage.ScopeTarget, accountKey string) (credentiallineage.ScopeLocator, bool) {
	file, index := strings.TrimSpace(target.FileName), strings.TrimSpace(target.AuthIndex)
	if scope.Ambiguous || scope.Truncated || scope.Canonical.FileName != file || scope.Canonical.AuthIndex != index ||
		exactQuotaFileIndexKey(target.Provider, file, index) != accountKey {
		return credentiallineage.ScopeLocator{}, false
	}
	var found credentiallineage.ScopeLocator
	for _, anc := range scope.Ancestors {
		if anc.ExactProvider == "" {
			continue
		}
		if found.LineageKey != "" || anc.ExactProvider != target.Provider || anc.HopDepth != 1 || anc.LineageKey == "" ||
			anc.FileName != file || anc.AuthIndex == "" || anc.AuthIndex == index ||
			anc.ValidFromMS == nil || anc.ValidUntilMS == nil || *anc.ValidFromMS <= 0 || *anc.ValidUntilMS < *anc.ValidFromMS {
			return credentiallineage.ScopeLocator{}, false
		}
		found = anc
	}
	return found, found.LineageKey != ""
}

func sameHistoryQuotaAncestor(a, b credentiallineage.ScopeLocator) bool {
	return a.LineageKey == b.LineageKey && a.ProvenanceKind == b.ProvenanceKind && a.ExactProvider == b.ExactProvider &&
		a.FileName == b.FileName && a.AuthIndex == b.AuthIndex &&
		equalOptionalInt64(a.ValidFromMS, b.ValidFromMS) && equalOptionalInt64(a.ValidUntilMS, b.ValidUntilMS)
}

type historyQuotaCyclePatch struct {
	index int
	cycle *Cycle
}

type quotaCycleRef struct{ window, activation, cycle int64 }

func quotaCycleObservations(candidates []model.AccountQuotaSnapshot, accountKey, provider string) map[quotaCycleRef][]int64 {
	observations := make(map[quotaCycleRef][]int64)
	for _, c := range candidates {
		if c.AccountKey == accountKey && c.Provider == provider && c.ObservationID > 0 &&
			c.LogicalWindowID > 0 && c.ActivationID > 0 && c.CycleID > 0 {
			ref := quotaCycleRef{c.LogicalWindowID, c.ActivationID, c.CycleID}
			observations[ref] = append(observations[ref], c.ObservedAtMS)
		}
	}
	return observations
}

// Unlike authoritative lineage, a history-only link cannot create a quota
// window, infer a cycle close, or transfer availability or quota values.
func (s *Service) historyOnlyQuotaCycles(
	ctx context.Context, anc credentiallineage.ScopeLocator, accountKey string, windows []Window,
	candidates []model.AccountQuotaSnapshot, states []model.AccountQuotaWindowState, nowMS int64,
) ([]historyQuotaCyclePatch, error) {
	provider := anc.ExactProvider
	currentObservations := quotaCycleObservations(candidates, accountKey, provider)
	statesByID := make(map[int64]model.AccountQuotaWindowState, len(states))
	for _, state := range states {
		statesByID[state.ID] = state
	}
	eligible := make([]int, 0)
	for i, window := range windows {
		state := statesByID[window.LogicalWindowID]
		cycle := state.CurrentCycle
		if window.PreviousCycle != nil || window.CurrentCycle == nil || window.Availability != "active" ||
			state.AccountKey != accountKey || state.Provider != provider || state.ScopeFingerprint == "" || state.InventoryScopeKey == "" ||
			(state.WindowMode != "fixed" && state.WindowMode != "calendar") || !reliableQuotaCycleBoundary(cycle) ||
			cycle.State != "active" || cycle.ActualEndMS != nil || cycle.ID != window.CurrentCycle.ID || cycle.ActualStartMS <= 0 ||
			state.FirstSeenAtMS <= *anc.ValidUntilMS || window.ObservedAtMS < state.FirstSeenAtMS ||
			window.ObservedAtMS > nowMS || window.ObservedAtMS < cycle.ActualStartMS {
			continue
		}
		for _, at := range currentObservations[quotaCycleRef{state.ID, state.ActivationID, cycle.ID}] {
			if at == window.ObservedAtMS {
				eligible = append(eligible, i)
				break
			}
		}
	}
	if len(eligible) == 0 {
		return nil, nil
	}

	oldKey := exactQuotaFileIndexKey(provider, anc.FileName, anc.AuthIndex)
	oldCandidates, err := s.store.QuotaSnapshots.ListCandidatesBounded(ctx, oldKey, provider, anc.ValidFromMS, anc.ValidUntilMS, maxSnapshotsPerQuery)
	if err != nil || len(oldCandidates) == 0 {
		return nil, err
	}
	oldStates, err := s.store.QuotaSnapshots.ListWindowStatesAsOf(ctx, oldKey, provider, anc.ValidFromMS, anc.ValidUntilMS)
	if err != nil {
		return nil, err
	}
	oldObservations := quotaCycleObservations(oldCandidates, oldKey, provider)
	oldByWindow := make(map[string]model.AccountQuotaWindowState, len(oldStates))
	for _, state := range oldStates {
		if state.AccountKey != oldKey || state.Provider != provider || state.ScopeFingerprint == "" {
			continue
		}
		key := legacyCodexQuotaBridgeWindowKey(state)
		if _, duplicate := oldByWindow[key]; duplicate {
			oldByWindow[key] = model.AccountQuotaWindowState{}
		} else {
			oldByWindow[key] = state
		}
	}

	var patches []historyQuotaCyclePatch
	for _, i := range eligible {
		state := statesByID[windows[i].LogicalWindowID]
		old := oldByWindow[legacyCodexQuotaBridgeWindowKey(state)]
		cycle := old.PreviousCycle
		if !reliableQuotaCycleBoundary(cycle) || cycle.State != "closed" || cycle.ActualEndMS == nil ||
			cycle.ActualStartMS < *anc.ValidFromMS || *cycle.ActualEndMS > *anc.ValidUntilMS ||
			*cycle.ActualEndMS <= cycle.ActualStartMS || *cycle.ActualEndMS > state.CurrentCycle.ActualStartMS ||
			quotasnapshotrepo.SameProviderCycleKey(cycle.ProviderCycleKey, state.CurrentCycle.ProviderCycleKey) {
			continue
		}
		switch cycle.EndReason {
		case "scheduled", "provider_reset", "early_reset":
		default:
			continue
		}
		for _, at := range oldObservations[quotaCycleRef{old.ID, old.ActivationID, cycle.ID}] {
			if anc.ContainsTimestamp(at) && at >= cycle.ActualStartMS && at < *cycle.ActualEndMS {
				previous := quotaCycleResponse(cycle, false)
				previous.ForecastEligible = false
				previous.HistoryOnly = true
				patches = append(patches, historyQuotaCyclePatch{index: i, cycle: previous})
				break
			}
		}
	}
	return patches, nil
}

func (s *Service) bridgeLineageQuotaHistory(
	ctx context.Context,
	canonicalAccountKey string,
	provider string,
	scope credentiallineage.CredentialHistoryScope,
	canonicalSelected []Window,
	canonicalStates []model.AccountQuotaWindowState,
	nowMS int64,
	includeInactive bool,
) ([]Window, error) {
	canonicalStateIndexByKey := make(map[string]int, len(canonicalStates))
	for index, state := range canonicalStates {
		key := quotaStateWindowKey(state)
		if _, exists := canonicalStateIndexByKey[key]; !exists {
			canonicalStateIndexByKey[key] = index
		}
	}
	canonicalSelectedIndexByKey := make(map[string]int, len(canonicalSelected))
	knownKeys := make(map[string]struct{}, len(canonicalStates)+len(canonicalSelected))
	for key := range canonicalStateIndexByKey {
		knownKeys[key] = struct{}{}
	}
	for index, window := range canonicalSelected {
		key := quotaWindowKey(window)
		if _, exists := canonicalSelectedIndexByKey[key]; !exists {
			canonicalSelectedIndexByKey[key] = index
		}
		knownKeys[key] = struct{}{}
	}

	bridgedStates := make([]model.AccountQuotaWindowState, 0)
	bridgedStateIndexByKey := make(map[string]int)
	bridgedSelected := make([]Window, 0)
	seenAncestorKeys := map[string]struct{}{
		canonicalAccountKey: {},
	}
	maxHopDepth := 0
	for _, anc := range scope.Ancestors {
		ancKey, ok := anc.AccountKey()
		if !ok || ancKey == "" || ancKey == canonicalAccountKey || strings.Contains(ancKey, ":codex-account:") {
			continue
		}
		if anc.HopDepth > maxHopDepth {
			maxHopDepth = anc.HopDepth
		}
	}
	newestCompleteByScope := make(map[string]int64)
	var pendingHopComplete map[string]int64
	activeHopDepth := 0
	canonicalCompleteLoaded := false
	ensureCanonicalComplete := func() error {
		if canonicalCompleteLoaded {
			return nil
		}
		loaded, err := s.store.QuotaSnapshots.LatestCompleteObservationAtByInventoryScope(ctx, canonicalAccountKey, provider)
		if err != nil {
			return err
		}
		mergeCompleteWatermarks(newestCompleteByScope, loaded)
		canonicalCompleteLoaded = true
		return nil
	}

	for _, anc := range scope.Ancestors {
		ancKey, ok := anc.AccountKey()
		if !ok || ancKey == "" || strings.Contains(ancKey, ":codex-account:") {
			continue
		}
		if _, seen := seenAncestorKeys[ancKey]; seen {
			continue
		}
		seenAncestorKeys[ancKey] = struct{}{}

		if anc.HopDepth > activeHopDepth {
			mergeCompleteWatermarks(newestCompleteByScope, pendingHopComplete)
			pendingHopComplete = nil
			activeHopDepth = anc.HopDepth
		}

		rawCandidates, err := s.store.QuotaSnapshots.ListCandidatesBounded(
			ctx,
			ancKey,
			provider,
			anc.ValidFromMS,
			anc.ValidUntilMS,
			maxSnapshotsPerQuery,
		)
		if err != nil {
			return nil, err
		}
		rawStates, err := s.store.QuotaSnapshots.ListWindowStatesAsOf(ctx, ancKey, provider, anc.ValidFromMS, anc.ValidUntilMS)
		if err != nil {
			return nil, err
		}
		if len(rawCandidates) > 0 || len(rawStates) > 0 {
			ancCandidates, ancStates := normalizeCodexForQuery(provider, rawCandidates, rawStates)

			ancStateByKey := make(map[string]model.AccountQuotaWindowState, len(ancStates))
			for _, state := range ancStates {
				key := quotaStateWindowKey(state)
				if _, exists := ancStateByKey[key]; !exists {
					ancStateByKey[key] = state
				}
			}
			maxObservedByKey := make(map[string]int64, len(ancCandidates))
			for _, candidate := range ancCandidates {
				key := quotaSnapshotWindowKey(candidate)
				if prev, exists := maxObservedByKey[key]; !exists || candidate.ObservedAtMS > prev {
					maxObservedByKey[key] = candidate.ObservedAtMS
				}
			}

			needClosedQueries := make([]quotasnapshotrepo.EligibleClosedCycleQuery, 0)
			for key, ancState := range ancStateByKey {
				if ancState.ID <= 0 {
					continue
				}
				var target *model.AccountQuotaWindowState
				if idx, ok := canonicalStateIndexByKey[key]; ok {
					target = &canonicalStates[idx]
				} else if idx, ok := bridgedStateIndexByKey[key]; ok {
					target = &bridgedStates[idx]
				}
				if target == nil || target.PreviousCycle != nil || target.CurrentCycle == nil {
					continue
				}
				if target.WindowMode == "" || ancState.WindowMode != target.WindowMode {
					continue
				}
				_, hasBounded := maxObservedByKey[key]
				if selectAncestorPreviousCycle(target.CurrentCycle, ancState, nil, hasBounded, anc) != nil {
					continue
				}
				needClosedQueries = append(needClosedQueries, quotasnapshotrepo.EligibleClosedCycleQuery{
					WindowID:                ancState.ID,
					CanonicalCurrentStartMS: target.CurrentCycle.ActualStartMS,
					ExcludeProviderCycleKey: target.CurrentCycle.ProviderCycleKey,
					ValidFromMS:             anc.ValidFromMS,
					ValidUntilMS:            anc.ValidUntilMS,
				})
			}
			var latestClosedByWindow map[int64]model.AccountQuotaCycle
			if len(needClosedQueries) > 0 {
				latestClosedByWindow, err = s.store.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, needClosedQueries)
				if err != nil {
					return nil, err
				}
			}
			var ancSelected []Window
			if len(ancCandidates) > 0 {
				ancSelected = selectWindows(ancCandidates, ancStates, nowMS)
			}

			for key, ancState := range ancStateByKey {
				_, hasBounded := maxObservedByKey[key]
				if idx, ok := canonicalStateIndexByKey[key]; ok {
					enrichStateFromAncestor(&canonicalStates[idx], ancState, latestClosedByWindow, hasBounded, anc)
					continue
				}
				if idx, ok := bridgedStateIndexByKey[key]; ok {
					enrichStateFromAncestor(&bridgedStates[idx], ancState, latestClosedByWindow, hasBounded, anc)
					continue
				}
				if idx, ok := canonicalSelectedIndexByKey[key]; ok {
					if canBridgeAncestorFirstSeen(ancState, hasBounded, anc) {
						if canonicalSelected[idx].FirstSeenAtMS == 0 || ancState.FirstSeenAtMS < canonicalSelected[idx].FirstSeenAtMS {
							canonicalSelected[idx].FirstSeenAtMS = ancState.FirstSeenAtMS
						}
					}
					continue
				}
			}

			for _, ancWindow := range ancSelected {
				key := quotaWindowKey(ancWindow)
				if _, exists := knownKeys[key]; exists {
					continue
				}
				_, hasBounded := maxObservedByKey[key]
				ancState, hasState := ancStateByKey[key]
				fenceQuotaProjection(&ancWindow, anc)
				if hasState {
					effectiveLastSeenMS := ancState.LastSeenAtMS
					if !anc.ContainsTimestamp(effectiveLastSeenMS) {
						effectiveLastSeenMS = ancWindow.ObservedAtMS
					}
					stateCopy := ancState
					stateCopy.LastSeenAtMS = effectiveLastSeenMS
					if !canBridgeAncestorFirstSeen(stateCopy, hasBounded, anc) {
						stateCopy.FirstSeenAtMS = 0
					}
					if stateCopy.CurrentCycle != nil && !ancestorCycleOverlapsEra(stateCopy.CurrentCycle, ancState, hasBounded, anc) {
						stateCopy.CurrentCycle = nil
					}
					if stateCopy.PreviousCycle != nil && !ancestorCycleOverlapsEra(stateCopy.PreviousCycle, ancState, hasBounded, anc) {
						stateCopy.PreviousCycle = nil
					}
					if stateCopy.Availability != "inactive" {
						if loadErr := ensureCanonicalComplete(); loadErr != nil {
							return nil, loadErr
						}
						if isSuppressedByNewerComplete(newestCompleteByScope, stateCopy.InventoryScopeKey, effectiveLastSeenMS) {
							stateCopy.Availability = "inactive"
						}
					}
					knownKeys[key] = struct{}{}
					bridgedStateIndexByKey[key] = len(bridgedStates)
					bridgedStates = append(bridgedStates, stateCopy)
					bridgedSelected = append(bridgedSelected, ancWindow)
					continue
				}

				if loadErr := ensureCanonicalComplete(); loadErr != nil {
					return nil, loadErr
				}
				inventoryScopeKey := legacyInventoryScopeKeyForWindow(provider, ancWindow)
				knownKeys[key] = struct{}{}
				if isSuppressedByNewerComplete(newestCompleteByScope, inventoryScopeKey, ancWindow.ObservedAtMS) {
					ancWindow.Availability = "inactive"
					ancWindow.Stale = true
					if !includeInactive {
						continue
					}
				}
				bridgedSelected = append(bridgedSelected, ancWindow)
			}
			for key, ancState := range ancStateByKey {
				inEraLastSeen := anc.ContainsTimestamp(ancState.LastSeenAtMS)
				inEraDeactivated := ancState.DeactivatedAtMS != nil && anc.ContainsTimestamp(*ancState.DeactivatedAtMS)
				if ancState.Availability == "inactive" && (inEraLastSeen || inEraDeactivated) {
					knownKeys[key] = struct{}{}
				}
			}
		}

		if anc.HopDepth < maxHopDepth {
			hopComplete, err := s.store.QuotaSnapshots.LatestCompleteObservationAtByInventoryScopeBounded(
				ctx,
				ancKey,
				provider,
				anc.ValidFromMS,
				anc.ValidUntilMS,
			)
			if err != nil {
				return nil, err
			}
			if pendingHopComplete == nil {
				pendingHopComplete = make(map[string]int64, len(hopComplete))
			}
			mergeCompleteWatermarks(pendingHopComplete, hopComplete)
		}
	}

	merged := mergeLifecycleWindows(canonicalSelected, canonicalStates, nowMS, includeInactive)
	if len(bridgedSelected) > 0 {
		merged = append(merged, mergeLifecycleWindows(bridgedSelected, bridgedStates, nowMS, includeInactive)...)
		sortWindows(merged)
	}
	return merged, nil
}

func fenceQuotaProjection(window *Window, era credentiallineage.ScopeLocator) {
	if era.ValidFromMS != nil {
		window.projectionQuery.ValidFromMS = *era.ValidFromMS
	}
	if era.ValidUntilMS != nil {
		window.projectionQuery.ValidUntilMS = *era.ValidUntilMS
	}
}

func mergeCompleteWatermarks(dst, src map[string]int64) {
	for scopeKey, observedAtMS := range src {
		if prev, exists := dst[scopeKey]; !exists || observedAtMS > prev {
			dst[scopeKey] = observedAtMS
		}
	}
}

func enrichStateFromAncestor(
	target *model.AccountQuotaWindowState,
	ancState model.AccountQuotaWindowState,
	latestClosedByWindow map[int64]model.AccountQuotaCycle,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) {
	if canBridgeAncestorFirstSeen(ancState, hasBoundedCandidate, anc) {
		if target.FirstSeenAtMS == 0 || ancState.FirstSeenAtMS < target.FirstSeenAtMS {
			target.FirstSeenAtMS = ancState.FirstSeenAtMS
		}
	}
	if target.PreviousCycle == nil && target.CurrentCycle != nil &&
		target.WindowMode != "" && ancState.WindowMode == target.WindowMode {
		if previous := selectAncestorPreviousCycle(target.CurrentCycle, ancState, latestClosedByWindow, hasBoundedCandidate, anc); previous != nil {
			copied := *previous
			target.PreviousCycle = &copied
		}
	}
}

func selectAncestorPreviousCycle(
	canonicalCurrent *model.AccountQuotaCycle,
	ancState model.AccountQuotaWindowState,
	latestClosedByWindow map[int64]model.AccountQuotaCycle,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) *model.AccountQuotaCycle {
	if canonicalCurrent == nil {
		return nil
	}
	if projected := projectAncestorCurrentAsPreviousCycle(canonicalCurrent, ancState, hasBoundedCandidate, anc); projected != nil {
		return projected
	}
	if isEligibleAncestorClosedPreviousCycle(canonicalCurrent, ancState.PreviousCycle, ancState, hasBoundedCandidate, anc) {
		copied := *ancState.PreviousCycle
		return &copied
	}
	if closed, ok := latestClosedByWindow[ancState.ID]; ok &&
		isEligibleAncestorClosedPreviousCycle(canonicalCurrent, &closed, ancState, hasBoundedCandidate, anc) {
		copied := closed
		return &copied
	}
	return nil
}

func projectAncestorCurrentAsPreviousCycle(
	canonicalCurrent *model.AccountQuotaCycle,
	ancState model.AccountQuotaWindowState,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) *model.AccountQuotaCycle {
	ancCurrent := ancState.CurrentCycle
	if canonicalCurrent == nil || ancCurrent == nil {
		return nil
	}
	if ancCurrent.EndReason == "mode_changed" {
		return nil
	}
	if ancCurrent.ActualStartMS <= 0 || ancCurrent.ActualStartMS >= canonicalCurrent.ActualStartMS {
		return nil
	}
	if quotasnapshotrepo.SameProviderCycleKey(ancCurrent.ProviderCycleKey, canonicalCurrent.ProviderCycleKey) {
		return nil
	}
	if !ancestorCycleOverlapsEra(ancCurrent, ancState, hasBoundedCandidate, anc) {
		return nil
	}
	if ancCurrent.ActualEndMS != nil {
		if *ancCurrent.ActualEndMS <= ancCurrent.ActualStartMS ||
			!withinPreviousCycleOverlapFence(canonicalCurrent.ActualStartMS, *ancCurrent.ActualEndMS) {
			return nil
		}
		copied := *ancCurrent
		return &copied
	}
	if ancCurrent.ScheduledEndMS == nil {
		return nil
	}
	if *ancCurrent.ScheduledEndMS > ancCurrent.ActualStartMS && *ancCurrent.ScheduledEndMS <= canonicalCurrent.ActualStartMS {
		copied := *ancCurrent
		endMS := *ancCurrent.ScheduledEndMS
		copied.State = "closed"
		copied.ActualEndMS = &endMS
		copied.EndReason = "scheduled"
		return &copied
	}
	if *ancCurrent.ScheduledEndMS > canonicalCurrent.ActualStartMS {
		copied := *ancCurrent
		endMS := canonicalCurrent.ActualStartMS
		copied.State = "closed"
		copied.ActualEndMS = &endMS
		copied.EndReason = "provider_reset"
		return &copied
	}
	return nil
}

func isEligibleAncestorClosedPreviousCycle(
	canonicalCurrent *model.AccountQuotaCycle,
	candidate *model.AccountQuotaCycle,
	ancState model.AccountQuotaWindowState,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) bool {
	if canonicalCurrent == nil || candidate == nil || candidate.ActualEndMS == nil {
		return false
	}
	if candidate.EndReason == "mode_changed" {
		return false
	}
	if candidate.ActualStartMS <= 0 || candidate.ActualStartMS >= canonicalCurrent.ActualStartMS {
		return false
	}
	if *candidate.ActualEndMS <= candidate.ActualStartMS ||
		!withinPreviousCycleOverlapFence(canonicalCurrent.ActualStartMS, *candidate.ActualEndMS) {
		return false
	}
	if quotasnapshotrepo.SameProviderCycleKey(candidate.ProviderCycleKey, canonicalCurrent.ProviderCycleKey) {
		return false
	}
	return ancestorCycleOverlapsEra(candidate, ancState, hasBoundedCandidate, anc)
}

func ancestorWindowOverlapsEra(
	ancState model.AccountQuotaWindowState,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) bool {
	if hasBoundedCandidate {
		return true
	}
	startMS := ancState.FirstSeenAtMS
	if startMS <= 0 {
		startMS = ancState.LastSeenAtMS
	}
	if startMS <= 0 {
		return false
	}
	if anc.ValidUntilMS != nil && startMS > *anc.ValidUntilMS {
		return false
	}
	endMS := ancState.LastSeenAtMS
	if ancState.DeactivatedAtMS != nil && *ancState.DeactivatedAtMS > endMS {
		endMS = *ancState.DeactivatedAtMS
	}
	if anc.ValidFromMS != nil && endMS < *anc.ValidFromMS {
		return false
	}
	return true
}

func canBridgeAncestorFirstSeen(
	ancState model.AccountQuotaWindowState,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) bool {
	if ancState.FirstSeenAtMS <= 0 {
		return false
	}
	if anc.ValidUntilMS != nil && ancState.FirstSeenAtMS > *anc.ValidUntilMS {
		return false
	}
	return ancestorWindowOverlapsEra(ancState, hasBoundedCandidate, anc)
}

func ancestorCycleOverlapsEra(
	cycle *model.AccountQuotaCycle,
	ancState model.AccountQuotaWindowState,
	hasBoundedCandidate bool,
	anc credentiallineage.ScopeLocator,
) bool {
	if cycle == nil || cycle.ActualStartMS <= 0 {
		return false
	}
	if anc.ValidUntilMS != nil && cycle.ActualStartMS > *anc.ValidUntilMS {
		return false
	}
	if anc.ValidFromMS != nil {
		if cycle.ActualEndMS != nil {
			if *cycle.ActualEndMS < *anc.ValidFromMS {
				return false
			}
		} else {
			if cycle.ScheduledEndMS != nil && *cycle.ScheduledEndMS < *anc.ValidFromMS {
				return false
			}
			if !hasBoundedCandidate && ancState.LastSeenAtMS < *anc.ValidFromMS {
				return false
			}
		}
	}
	return true
}

func withinPreviousCycleOverlapFence(canonicalCurrentStartMS, actualEndMS int64) bool {
	overlapCutoffMS := canonicalCurrentStartMS
	if overlapCutoffMS > math.MaxInt64-quotasnapshotrepo.PreviousCycleOverlapJitterMS {
		overlapCutoffMS = math.MaxInt64
	} else {
		overlapCutoffMS += quotasnapshotrepo.PreviousCycleOverlapJitterMS
	}
	return actualEndMS <= overlapCutoffMS
}

func isSuppressedByNewerComplete(
	completeByScope map[string]int64,
	inventoryScopeKey string,
	effectiveLastSeenMS int64,
) bool {
	latestComplete, hasComplete := completeByScope[inventoryScopeKey]
	return hasComplete && latestComplete > effectiveLastSeenMS
}

func quotaSnapshotWindowKey(snapshot model.AccountQuotaSnapshot) string {
	fingerprint := snapshot.ScopeFingerprint
	if fingerprint == "" {
		fingerprint = quotasnapshotrepo.ScopeFingerprint(
			snapshot.ModelScopeKind,
			snapshot.ModelScopeKey,
			unmarshalStringList(snapshot.ModelIDsJSON),
		)
	}
	return snapshot.ProviderWindowID + "\x00" + fingerprint
}

func quotaStateWindowKey(state model.AccountQuotaWindowState) string {
	fingerprint := state.ScopeFingerprint
	if fingerprint == "" {
		fingerprint = quotasnapshotrepo.ScopeFingerprint(
			state.ModelScopeKind,
			state.ModelScopeKey,
			unmarshalStringList(state.ModelIDsJSON),
		)
	}
	return state.ProviderWindowID + "\x00" + fingerprint
}

func quotaWindowKey(window Window) string {
	fingerprint := window.ScopeFingerprint
	if fingerprint == "" {
		fingerprint = quotasnapshotrepo.ScopeFingerprint(
			window.ModelScopeKind,
			window.ModelScopeKey,
			window.ModelIDs,
		)
	}
	return window.ProviderWindowID + "\x00" + fingerprint
}

func legacyInventoryScopeKeyForWindow(provider string, window Window) string {
	if strings.EqualFold(strings.TrimSpace(provider), "xai") &&
		(strings.EqualFold(strings.TrimSpace(window.Source), "response_body") ||
			strings.EqualFold(strings.TrimSpace(window.ProviderWindowID), "included-free-rolling-24h")) {
		return "xai:included-free"
	}
	return quotasnapshotrepo.InventoryScopeKey(provider)
}
