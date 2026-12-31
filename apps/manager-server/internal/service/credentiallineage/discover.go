package credentiallineage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	repository "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type oldLocatorKey struct {
	provider  string
	authIndex string
	fileName  string
	member    string
}

func (s *Service) Discover(ctx context.Context, opts domain.DiscoveryOptions) ([]domain.DiscoveryCandidate, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("credential lineage service is not initialized")
	}

	providerFilter := domain.NormalizeProvider(opts.Provider)
	fileFilter := strings.TrimSpace(opts.FileName)
	newFileFilter := strings.TrimSpace(opts.NewFileName)
	newAuthFilter := strings.ToLower(strings.TrimSpace(opts.NewAuthIndex))
	queryFileFilter := fileFilter
	if queryFileFilter == "" && newFileFilter != "" {
		queryFileFilter = newFileFilter
	}

	snapshot, err := s.repo.InspectDiscoveryFacts(ctx, providerFilter, queryFileFilter)
	if err != nil {
		return nil, err
	}

	type fileKey struct {
		provider string
		fileName string
	}
	type groupKey struct {
		provider  string
		fileName  string
		authIndex string
	}

	activeCountByFile := make(map[fileKey]int, len(snapshot.ActiveBindings))
	for _, b := range snapshot.ActiveBindings {
		if b.Provider == "" || b.PhysicalName == "" || b.AuthIndex == "" {
			continue
		}
		fk := fileKey{provider: b.Provider, fileName: b.PhysicalName}
		activeCountByFile[fk]++
	}

	groupsByFile := make(map[fileKey][]repository.UsageEventIdentityGroup, len(snapshot.UsageGroups))
	groupByExact := make(map[groupKey]repository.UsageEventIdentityGroup, len(snapshot.UsageGroups))
	for _, g := range snapshot.UsageGroups {
		fk := fileKey{provider: g.Provider, fileName: g.AuthFileSnapshot}
		groupsByFile[fk] = append(groupsByFile[fk], g)
		gk := groupKey{provider: g.Provider, fileName: fk.fileName, authIndex: g.AuthIndex}
		groupByExact[gk] = g
	}

	activeByOld := make(map[oldLocatorKey]domain.LineageLink, len(snapshot.ActiveLinks))
	memberEdges := make(map[groupKey]bool)
	for _, link := range snapshot.ActiveLinks {
		key := oldLocatorKey{provider: link.Provider, authIndex: link.OldAuthIndex, fileName: link.OldFileName, member: link.MemberDiscriminator}
		activeByOld[key] = link
		if link.MemberDiscriminator != "" {
			memberEdges[groupKey{provider: link.Provider, fileName: link.OldFileName, authIndex: link.OldAuthIndex}] = true
		}
	}

	wouldCreateCycle := func(provider, oldIdx, oldFile, member, newIdx, newFile string) bool {
		source := oldLocatorKey{provider: provider, authIndex: oldIdx, fileName: oldFile, member: member}
		node := oldLocatorKey{provider: provider, authIndex: newIdx, fileName: newFile, member: member}
		for depth := 0; depth <= 64; depth++ {
			if node == source {
				return true
			}
			edge, ok := activeByOld[node]
			if !ok {
				return false
			}
			node.authIndex, node.fileName = edge.NewAuthIndex, edge.NewFileName
		}
		return true // Fail closed if the graph walk exceeds the inspection bound.
	}

	var candidates []domain.DiscoveryCandidate
	for _, b := range snapshot.ActiveBindings {
		if b.Provider == "" || b.PhysicalName == "" || b.AuthIndex == "" {
			continue
		}
		if providerFilter != "" && b.Provider != providerFilter {
			continue
		}
		if fileFilter != "" && b.PhysicalName != fileFilter {
			continue
		}
		if newFileFilter != "" && b.PhysicalName != newFileFilter {
			continue
		}
		if newAuthFilter != "" && b.AuthIndex != newAuthFilter {
			continue
		}

		if !safeDiscoveryLocator(b.Provider, b.AuthIndex, b.PhysicalName) {
			continue
		}
		fk := fileKey{provider: b.Provider, fileName: b.PhysicalName}
		groupsForFile := groupsByFile[fk]
		newGrp, hasNewEvents := groupByExact[groupKey{provider: b.Provider, fileName: fk.fileName, authIndex: b.AuthIndex}]

		for _, oldGrp := range groupsForFile {
			if oldGrp.AuthIndex == b.AuthIndex || !safeDiscoveryLocator(oldGrp.Provider, oldGrp.AuthIndex, oldGrp.AuthFileSnapshot) {
				continue
			}

			cand := evaluateDiscoveryCandidate(
				b,
				activeCountByFile[fk],
				groupsForFile,
				oldGrp,
				newGrp,
				hasNewEvents,
				memberEdges[groupKey{provider: b.Provider, fileName: oldGrp.AuthFileSnapshot, authIndex: oldGrp.AuthIndex}],
				activeByOld,
				wouldCreateCycle,
			)
			if opts.OnlyEligible && !cand.Eligible {
				continue
			}
			candidates = append(candidates, cand)
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.NewFileName != b.NewFileName {
			return a.NewFileName < b.NewFileName
		}
		if a.NewAuthIndex != b.NewAuthIndex {
			return a.NewAuthIndex < b.NewAuthIndex
		}
		if a.OldFirstSeenMS != b.OldFirstSeenMS {
			return a.OldFirstSeenMS < b.OldFirstSeenMS
		}
		return a.OldAuthIndex < b.OldAuthIndex
	})

	return candidates, nil
}

func evaluateDiscoveryCandidate(
	b repository.ActiveCredentialBinding,
	activeBindingsForFile int,
	groupsForFile []repository.UsageEventIdentityGroup,
	oldGrp repository.UsageEventIdentityGroup,
	newGrp repository.UsageEventIdentityGroup,
	hasNewEvents bool,
	hasMemberEdge bool,
	activeByOld map[oldLocatorKey]domain.LineageLink,
	wouldCreateCycle func(provider, oldIdx, oldFile, member, newIdx, newFile string) bool,
) domain.DiscoveryCandidate {
	var blockReasons []string
	blockSet := make(map[string]struct{})
	addBlock := func(reason string) {
		if _, exists := blockSet[reason]; !exists {
			blockSet[reason] = struct{}{}
			blockReasons = append(blockReasons, reason)
		}
	}

	var warnings []string
	warnSet := make(map[string]struct{})
	addWarning := func(warn string) {
		if _, exists := warnSet[warn]; !exists {
			warnSet[warn] = struct{}{}
			warnings = append(warnings, warn)
		}
	}

	// 1. Multiple active v2 bindings sharing the same physical filename are ambiguous (e.g. plugin_virtual).
	if activeBindingsForFile > 1 {
		addBlock("multiple_active_bindings")
	}

	// 2. Non-overlapping activity interval between old and new.
	if b.FirstSeenAtMS <= 0 || oldGrp.MaxTimestampMS >= b.FirstSeenAtMS ||
		(hasNewEvents && oldGrp.MaxTimestampMS >= newGrp.MinTimestampMS) {
		addBlock("overlapping_activity_window")
	}
	if strings.ContainsAny(b.SourceAuthID, "/\\") {
		addBlock("nested_source_unsupported")
	}
	if oldGrp.MalformedRawJSONCount > 0 || newGrp.MalformedRawJSONCount > 0 {
		addWarning("malformed_raw_json")
	}

	// 3. Multiple historical auth_index values for the same (provider, file) that overlap in time.
	for _, other := range groupsForFile {
		if other.AuthIndex == oldGrp.AuthIndex || other.AuthIndex == b.AuthIndex {
			continue
		}
		if other.MinTimestampMS <= oldGrp.MaxTimestampMS && oldGrp.MinTimestampMS <= other.MaxTimestampMS {
			addBlock("overlapping_historical_indexes")
			break
		}
	}
	filter := func(values []string, validate func(string) bool) []string {
		var safe []string
		for _, v := range values {
			if validate(v) {
				safe = append(safe, v)
			} else {
				addBlock("invalid_identity_snapshot")
			}
		}
		return dedupeNonEmpty(safe)
	}
	if !domain.ValidateIdentifierField(b.SourceAuthID) {
		addBlock("invalid_identity_snapshot")
		b.SourceAuthID = ""
	}
	if !domain.ValidateBoundedNonSecret(b.ObservedRuntimeGeneration, 128) {
		addBlock("invalid_identity_snapshot")
		b.ObservedRuntimeGeneration = ""
	}
	projectOrCodexWorkspace := func(v string) bool {
		if b.Provider == "codex" && usageidentity.HasCodexAccountIDSnapshotMarker(v) {
			workspace := usageidentity.CodexAccountIDFromSnapshot(v)
			return workspace != "" && domain.ValidateAccountID(workspace) && domain.ValidateProjectID(v)
		}
		return domain.ValidateProjectID(v)
	}
	oldProjects := filter(oldGrp.ProjectIDSnapshots, projectOrCodexWorkspace)
	newProjects := filter(newGrp.ProjectIDSnapshots, projectOrCodexWorkspace)

	// Project-bearing providers store their binding project in AccountIDSnapshot.
	oldAccountIDs := filter(oldGrp.AccountIDSnapshots, domain.ValidateAccountID)
	newAccountIDCandidates := append([]string(nil), newGrp.AccountIDSnapshots...)
	newProjCandidates := append([]string(nil), newProjects...)
	if b.AccountIDSnapshot != "" {
		if isProjectBearingNonCodexProvider(b.Provider) {
			newProjCandidates = append(newProjCandidates, b.AccountIDSnapshot)
		} else {
			newAccountIDCandidates = append(newAccountIDCandidates, b.AccountIDSnapshot)
		}
	}
	newAccountIDs := filter(newAccountIDCandidates, domain.ValidateAccountID)
	if b.Provider != "codex" && (len(oldAccountIDs) > 1 || len(newAccountIDs) > 1 ||
		(len(oldAccountIDs) == 1 && len(newAccountIDs) == 1 && oldAccountIDs[0] != newAccountIDs[0])) {
		addBlock("account_id_mismatch")
	}

	oldProjIDs := collectProjectIDs(b.Provider, oldProjects)
	newProjIDs := collectProjectIDs(b.Provider, filter(newProjCandidates, projectOrCodexWorkspace))
	if len(oldProjIDs) > 1 || len(newProjIDs) > 1 ||
		(len(oldProjIDs) == 1 && len(newProjIDs) == 1 && oldProjIDs[0] != newProjIDs[0]) {
		addBlock("project_id_mismatch")
	}

	// 6. raw_json.auth_id consistency against destination auth_id / source_auth_id.
	oldRawAuthIDs := filter(oldGrp.RawAuthIDs, domain.ValidateIdentifierField)
	var newAuthIDCandidates []string
	if b.SourceAuthID != "" {
		newAuthIDCandidates = append(newAuthIDCandidates, b.SourceAuthID)
	}
	if hasNewEvents {
		newAuthIDCandidates = append(newAuthIDCandidates, newGrp.RawAuthIDs...)
	}
	newAuthIDs := filter(newAuthIDCandidates, domain.ValidateIdentifierField)
	for _, oldID := range oldRawAuthIDs {
		if strings.ContainsAny(oldID, "/\\") {
			addBlock("source_auth_id_mismatch")
			break
		}
	}
	if len(oldRawAuthIDs) > 1 || len(newAuthIDs) > 1 {
		addBlock("source_auth_id_mismatch")
	} else if len(oldRawAuthIDs) == 1 && len(newAuthIDs) == 1 && oldRawAuthIDs[0] != newAuthIDs[0] {
		addBlock("source_auth_id_mismatch")
	}

	// 7. Provider-specific account / member consistency & confidence evaluation.
	confidence := domain.ConfidenceHigh
	// Historical display labels can inform discovery but must not be persisted.
	validDiscoveryLabel := func(v string) bool {
		return domain.ValidateAccountSnapshot(v) || len(v) <= 128 && domain.ValidateIdentifierField(v)
	}
	oldAccts := filter(oldGrp.AccountSnapshots, validDiscoveryLabel)
	var newAcctCandidates []string
	if b.AccountSnapshot != "" {
		newAcctCandidates = append(newAcctCandidates, b.AccountSnapshot)
	}
	if hasNewEvents {
		newAcctCandidates = append(newAcctCandidates, newGrp.AccountSnapshots...)
	}
	newAccts := filter(newAcctCandidates, validDiscoveryLabel)

	var effectiveMember, codexWorkspace string
	if b.Provider == "codex" {
		oldWS, oldWSOK := singleCodexWorkspace(oldAccountIDs, oldProjects)
		newWS, newWSOK := singleCodexWorkspace(newAccountIDs, newProjects)
		oldMember, oldMemberOK := singleCodexMember(oldAccts, oldGrp.AuthFileSnapshot)
		newMember, newMemberOK := singleCodexMember(newAccts, b.PhysicalName)
		if !oldWSOK || !newWSOK || oldWS != newWS || !oldMemberOK || !newMemberOK || oldMember != newMember {
			addBlock("codex_identity_unverified")
		} else {
			codexWorkspace, effectiveMember = newWS, newMember
		}
	} else {
		oldEmails := collectLowerEmails(oldAccts, oldGrp.AuthFileSnapshot)
		newEmails := collectLowerEmails(newAccts, b.PhysicalName)
		commonEmail := matchingSingleton(oldEmails, newEmails)
		commonAccount := matchingNonFilenameID(oldAccountIDs, newAccountIDs, b.Provider, b.PhysicalName)
		commonProject := matchingNonFilenameID(oldProjIDs, newProjIDs, b.Provider, b.PhysicalName)
		oldNonFileLabels := collectNonFileLabels(oldAccts, b.Provider, oldGrp.AuthFileSnapshot, oldRawAuthIDs)
		newNonFileLabels := collectNonFileLabels(newAccts, b.Provider, b.PhysicalName, newAuthIDs)
		commonDisplay := matchingSingleton(oldNonFileLabels, newNonFileLabels)
		if !commonEmail && !commonAccount && !commonProject && !commonDisplay {
			addBlock("insufficient_identity_evidence")
		}
		if commonDisplay && !commonEmail && !commonAccount && !commonProject {
			for _, sibling := range groupsForFile {
				if sibling.AuthIndex != oldGrp.AuthIndex && sibling.AuthIndex != b.AuthIndex {
					addBlock("ambiguous_display_identity")
					break
				}
			}
			confidence = domain.ConfidenceMedium
		}
		if len(newEmails) == 1 {
			effectiveMember = newEmails[0]
		} else if len(oldEmails) == 1 {
			effectiveMember = oldEmails[0]
		}
		switch {
		case len(oldEmails) > 1 || len(newEmails) > 1:
			addBlock("email_mismatch")
		case len(oldEmails) == 1 && len(newEmails) == 1 && oldEmails[0] != newEmails[0]:
			addBlock("email_mismatch")
		case commonEmail || commonDisplay:
		case len(oldAccts) > 0 && len(newAccts) > 0:
			addWarning("account_snapshot_display_changed")
			confidence = domain.ConfidenceMedium
		default:
			if !commonAccount && !commonProject {
				addWarning("account_snapshot_partial")
				confidence = domain.ConfidenceMedium
			}
		}
	}

	// 8. Check existing active lineage state (already linked vs conflicting fork/cycle).
	oldSourceAuthID := ""
	if len(oldRawAuthIDs) == 1 {
		oldSourceAuthID = oldRawAuthIDs[0]
	}
	if hasMemberEdge {
		addBlock("existing_member_scoped_lineage")
	}
	alreadyLinked := false
	existingKey := ""
	lookupKey := oldLocatorKey{provider: b.Provider, authIndex: oldGrp.AuthIndex, fileName: oldGrp.AuthFileSnapshot}
	if existing, ok := activeByOld[lookupKey]; ok {
		existingKey = existing.LineageKey
		if existing.NewAuthIndex == b.AuthIndex && existing.NewFileName == b.PhysicalName {
			alreadyLinked = true
		} else {
			addBlock("existing_active_lineage_conflict")
		}
	} else if wouldCreateCycle(b.Provider, oldGrp.AuthIndex, oldGrp.AuthFileSnapshot, "", b.AuthIndex, b.PhysicalName) {
		addBlock("existing_active_lineage_conflict")
	}

	eligible := len(blockReasons) == 0
	if !eligible {
		confidence = domain.ConfidenceNone
	}

	// Prefer a plain email; expose only account snapshots suitable for storage.
	oldSafeAccount, oldAccountUnique := persistableAccountSnapshot(oldAccts)
	newSafeAccount, newAccountUnique := persistableAccountSnapshot(newAccts)
	effAcctSnap := effectiveMember
	if effAcctSnap == "" {
		effAcctSnap = newSafeAccount
		if effAcctSnap == "" {
			effAcctSnap = oldSafeAccount
		}
	}
	effAcctID := codexWorkspace
	if b.Provider != "codex" {
		if len(newAccountIDs) == 1 {
			effAcctID = newAccountIDs[0]
		} else if len(oldAccountIDs) == 1 {
			effAcctID = oldAccountIDs[0]
		}
	}
	effProjID := ""
	if len(newProjIDs) == 1 {
		effProjID = newProjIDs[0]
	} else if len(oldProjIDs) == 1 {
		effProjID = oldProjIDs[0]
	}

	var newFirstSeen, newLastSeen, newEventCount int64
	if hasNewEvents {
		newFirstSeen = newGrp.MinTimestampMS
		newLastSeen = newGrp.MaxTimestampMS
		newEventCount = newGrp.EventCount
	}

	summary := fmt.Sprintf(
		"mode=discovery;old_events=%d;new_events=%d;confidence=%s",
		oldGrp.EventCount,
		newEventCount,
		confidence,
	)

	if !oldAccountUnique {
		oldSafeAccount = ""
	}
	if !newAccountUnique {
		newSafeAccount = ""
	}
	return domain.DiscoveryCandidate{
		Provider:                     b.Provider,
		CredentialKind:               domain.CredentialKindOAuthFile,
		OldAuthIndex:                 oldGrp.AuthIndex,
		OldFileName:                  oldGrp.AuthFileSnapshot,
		OldSourceAuthID:              oldSourceAuthID,
		NewAuthIndex:                 b.AuthIndex,
		NewFileName:                  b.PhysicalName,
		NewSourceAuthID:              b.SourceAuthID,
		AccountSnapshot:              effAcctSnap,
		OldAccountSnapshot:           oldSafeAccount,
		NewAccountSnapshot:           newSafeAccount,
		AccountIDSnapshot:            effAcctID,
		ProjectIDSnapshot:            effProjID,
		OldEventCount:                oldGrp.EventCount,
		OldFirstSeenMS:               oldGrp.MinTimestampMS,
		OldLastSeenMS:                oldGrp.MaxTimestampMS,
		NewEventCount:                newEventCount,
		NewFirstSeenMS:               newFirstSeen,
		NewLastSeenMS:                newLastSeen,
		BindingFirstSeenMS:           b.FirstSeenAtMS,
		DestinationRuntimeGeneration: b.ObservedRuntimeGeneration,
		Confidence:                   confidence,
		Eligible:                     eligible,
		AlreadyLinked:                alreadyLinked,
		ExistingLineageKey:           existingKey,
		BlockReasons:                 blockReasons,
		Warnings:                     warnings,
		EvidenceSummary:              summary,
	}
}

func (s *Service) ConfirmLink(ctx context.Context, req domain.ConfirmLinkRequest) (domain.LineageLink, bool, error) {
	if s == nil || s.repo == nil {
		return domain.LineageLink{}, false, errors.New("credential lineage service is not initialized")
	}

	if !domain.ValidateOperatorReason(req.Reason) || !domain.ValidateEvidenceSummary(req.EvidenceSummary) {
		return domain.LineageLink{}, false, fmt.Errorf("%w: invalid confirmation reason or evidence summary", domain.ErrInvalidLineage)
	}

	provider := domain.NormalizeProvider(req.Provider)
	oldAuth := strings.ToLower(strings.TrimSpace(req.OldAuthIndex))
	oldFile := strings.TrimSpace(req.OldFileName)
	newAuth := strings.ToLower(strings.TrimSpace(req.NewAuthIndex))
	newFile := strings.TrimSpace(req.NewFileName)
	if provider == "" || oldAuth == "" || oldFile == "" || newAuth == "" || newFile == "" {
		return domain.LineageLink{}, false, fmt.Errorf("%w: provider, old/new auth_index and file_name are required", domain.ErrInvalidLineage)
	}
	if oldAuth == newAuth && oldFile == newFile {
		return domain.LineageLink{}, false, domain.ErrSelfLink
	}

	candidates, err := s.Discover(ctx, domain.DiscoveryOptions{
		Provider:     provider,
		FileName:     newFile,
		NewFileName:  newFile,
		NewAuthIndex: newAuth,
	})
	if err != nil {
		return domain.LineageLink{}, false, err
	}

	var matched *domain.DiscoveryCandidate
	for i := range candidates {
		c := &candidates[i]
		if c.Provider == provider && c.OldAuthIndex == oldAuth && c.OldFileName == oldFile &&
			c.NewAuthIndex == newAuth && c.NewFileName == newFile && c.MemberDiscriminator == "" && c.CredentialKind == domain.CredentialKindOAuthFile {
			if matched != nil {
				return domain.LineageLink{}, false, domain.ErrLineageAmbiguous
			}
			matched = c
		}
	}
	if matched == nil {
		return domain.LineageLink{}, false, fmt.Errorf("%w: candidate (%s, %s, %s) -> (%s, %s) not found",
			domain.ErrCandidateIneligible, provider, oldAuth, oldFile, newAuth, newFile)
	}
	if !matched.Eligible {
		return domain.LineageLink{}, false, fmt.Errorf("%w: blocked by %s",
			domain.ErrCandidateIneligible, strings.Join(matched.BlockReasons, ", "))
	}

	nowMS := s.nowMS()
	summary := confirmationEvidence(*matched, req.Reason)
	if req.EvidenceSummary != "" {
		summary += ";" + req.EvidenceSummary
	}

	link := domain.LineageLink{
		Provider:                     matched.Provider,
		CredentialKind:               matched.CredentialKind,
		OldAuthIndex:                 matched.OldAuthIndex,
		OldFileName:                  matched.OldFileName,
		OldSourceAuthID:              matched.OldSourceAuthID,
		NewAuthIndex:                 matched.NewAuthIndex,
		NewFileName:                  matched.NewFileName,
		NewSourceAuthID:              matched.NewSourceAuthID,
		MemberDiscriminator:          matched.MemberDiscriminator,
		AccountSnapshot:              matched.AccountSnapshot,
		AccountIDSnapshot:            matched.AccountIDSnapshot,
		ProjectIDSnapshot:            matched.ProjectIDSnapshot,
		ProvenanceKind:               domain.ProvenanceOperatorConfirmed,
		DestinationRuntimeGeneration: matched.DestinationRuntimeGeneration,
		ValidFromMS:                  matched.OldFirstSeenMS,
		ValidUntilMS:                 matched.OldLastSeenMS,
		EvidenceSummary:              summary,
		Status:                       domain.LinkStatusActive,
		CreatedAtMS:                  nowMS,
		UpdatedAtMS:                  nowMS,
	}
	return s.repo.UpsertLink(ctx, link)
}

func (s *Service) ConfirmAllEligible(ctx context.Context, opts domain.DiscoveryOptions, minConfidence string, reason string) (domain.ConfirmAllReport, error) {
	if s == nil || s.repo == nil {
		return domain.ConfirmAllReport{}, errors.New("credential lineage service is not initialized")
	}

	if !domain.ValidateOperatorReason(reason) {
		return domain.ConfirmAllReport{}, fmt.Errorf("%w: invalid confirmation reason", domain.ErrInvalidLineage)
	}

	threshold := strings.ToLower(strings.TrimSpace(minConfidence))
	if threshold == "" {
		threshold = domain.ConfidenceHigh
	}
	if threshold != domain.ConfidenceHigh && threshold != domain.ConfidenceMedium {
		return domain.ConfirmAllReport{}, fmt.Errorf("%w: invalid minConfidence %q (expected high or medium)", domain.ErrInvalidLineage, minConfidence)
	}

	scanOpts := opts
	scanOpts.OnlyEligible = false
	candidates, err := s.Discover(ctx, scanOpts)
	if err != nil {
		return domain.ConfirmAllReport{}, err
	}

	nowMS := s.nowMS()
	var report domain.ConfirmAllReport
	for _, c := range candidates {
		report.ScannedCount++
		if c.Eligible {
			report.EligibleCount++
		}
		if !c.Eligible || c.AlreadyLinked || !confidenceMeetsThreshold(c.Confidence, threshold) {
			report.SkippedCount++
			report.Skipped = append(report.Skipped, c)
			continue
		}

		link := domain.LineageLink{
			Provider:                     c.Provider,
			CredentialKind:               c.CredentialKind,
			OldAuthIndex:                 c.OldAuthIndex,
			OldFileName:                  c.OldFileName,
			OldSourceAuthID:              c.OldSourceAuthID,
			NewAuthIndex:                 c.NewAuthIndex,
			NewFileName:                  c.NewFileName,
			NewSourceAuthID:              c.NewSourceAuthID,
			MemberDiscriminator:          c.MemberDiscriminator,
			AccountSnapshot:              c.AccountSnapshot,
			AccountIDSnapshot:            c.AccountIDSnapshot,
			ProjectIDSnapshot:            c.ProjectIDSnapshot,
			ProvenanceKind:               domain.ProvenanceOperatorConfirmed,
			DestinationRuntimeGeneration: c.DestinationRuntimeGeneration,
			ValidFromMS:                  c.OldFirstSeenMS,
			ValidUntilMS:                 c.OldLastSeenMS,
			EvidenceSummary:              confirmationEvidence(c, reason),
			Status:                       domain.LinkStatusActive,
			CreatedAtMS:                  nowMS,
			UpdatedAtMS:                  nowMS,
		}
		saved, _, err := s.repo.UpsertLink(ctx, link)
		if err != nil {
			if errors.Is(err, domain.ErrLineageConflict) || errors.Is(err, domain.ErrLineageCycle) || errors.Is(err, domain.ErrSelfLink) || errors.Is(err, domain.ErrInvalidLineage) {
				report.FailedCount++
				report.Skipped = append(report.Skipped, c)
				continue
			}
			return domain.ConfirmAllReport{}, err
		}
		report.ConfirmedCount++
		report.Links = append(report.Links, saved)
	}

	return report, nil
}

func confirmationEvidence(c domain.DiscoveryCandidate, reason string) string {
	summary := fmt.Sprintf("mode=operator_confirmed;old_events=%d;new_events=%d;confidence=%s", c.OldEventCount, c.NewEventCount, c.Confidence)
	if reason != "" {
		summary += ";reason_code=" + reason
	}
	return summary
}

func confidenceMeetsThreshold(actual, minThreshold string) bool {
	rank := func(v string) int {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case domain.ConfidenceHigh:
			return 2
		case domain.ConfidenceMedium:
			return 1
		default:
			return 0
		}
	}
	return rank(actual) >= rank(minThreshold) && rank(actual) > 0
}

func persistableAccountSnapshot(values []string) (first string, unique bool) {
	for _, v := range values {
		if v != "" && domain.ValidateAccountSnapshot(v) {
			if first != "" {
				return first, false
			}
			first = v
		}
	}
	return first, first != ""
}

func isFilenameDerivedSnapshot(value, provider, fileName string) bool {
	value = strings.TrimSpace(value)
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	if strings.EqualFold(value, fileName) || strings.EqualFold(value, stem) {
		return true
	}
	lowerStem := strings.ToLower(stem)
	short, ok := strings.CutPrefix(lowerStem, strings.ToLower(provider)+"-")
	if !ok || short == "" || !strings.EqualFold(value, short) {
		return false
	}
	_, isEmail := domain.ExtractPlainEmail(short, "")
	return !isEmail
}

func collectNonFileLabels(values []string, provider, name string, authIDs []string) []string {
	var labels []string
	for _, v := range values {
		if _, isEmail := domain.ExtractPlainEmail(v, name); isEmail || isFilenameDerivedSnapshot(v, provider, name) ||
			strings.HasSuffix(strings.ToLower(v), ".json") || strings.ContainsAny(v, "/\\") {
			continue
		}
		matchesLocator := false
		for _, authID := range authIDs {
			if strings.EqualFold(v, authID) {
				matchesLocator = true
				break
			}
		}
		if !matchesLocator {
			labels = append(labels, v)
		}
	}
	return labels
}

func safeDiscoveryLocator(provider, authIndex, fileName string) bool {
	return domain.ValidateBoundedNonSecret(provider, 64) && domain.ValidateBoundedNonSecret(authIndex, 64) &&
		domain.ValidateBoundedNonSecret(fileName, 256)
}

func dedupeNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out
}

func isProjectBearingNonCodexProvider(provider string) bool {
	switch provider {
	case "antigravity", "gemini", "gemini-cli", "vertex":
		return true
	default:
		return false
	}
}

func matchingSingleton(old, new []string) bool {
	return len(old) == 1 && len(new) == 1 && old[0] == new[0]
}

func matchingNonFilenameID(old, new []string, provider, fileName string) bool {
	return matchingSingleton(old, new) && !isFilenameDerivedSnapshot(old[0], provider, fileName) &&
		!strings.HasSuffix(strings.ToLower(old[0]), ".json")
}

func collectProjectIDs(provider string, rawValues []string) []string {
	seen := make(map[string]struct{}, len(rawValues))
	var out []string
	for _, raw := range rawValues {
		if provider == "codex" && usageidentity.HasCodexAccountIDSnapshotMarker(raw) {
			continue
		}
		norm := usageidentity.ProjectIDSnapshot(provider, raw)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out
}

func collectLowerEmails(values []string, fileName string) []string {
	var emails []string
	for _, raw := range values {
		if email, ok := domain.ExtractPlainEmail(raw, fileName); ok {
			emails = append(emails, email)
		}
	}
	return dedupeNonEmpty(emails)
}

func singleCodexMember(values []string, fileName string) (string, bool) {
	emails := collectLowerEmails(values, fileName)
	if len(emails) != 1 {
		return "", false
	}
	return usageidentity.NormalizeCodexMemberSnapshot(emails[0])
}

func singleCodexWorkspace(accountIDs, projectIDs []string) (string, bool) {
	workspace := ""
	add := func(id string) bool {
		if id == "" || (workspace != "" && workspace != id) {
			return false
		}
		workspace = id
		return true
	}
	for _, id := range accountIDs {
		if usageidentity.HasCodexAccountIDSnapshotMarker(id) {
			id = usageidentity.CodexAccountIDFromSnapshot(id)
		}
		if !add(id) {
			return "", false
		}
	}
	for _, project := range projectIDs {
		if usageidentity.HasCodexAccountIDSnapshotMarker(project) && !add(usageidentity.CodexAccountIDFromSnapshot(project)) {
			return "", false
		}
	}
	return workspace, workspace != ""
}
