package credentiallineage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func (s *Service) ReconcileUpgradeLineage(ctx context.Context, req domain.ReconcileUpgradeRequest) (domain.ReconcileUpgradeReport, error) {
	if s == nil || s.repo == nil {
		return domain.ReconcileUpgradeReport{}, errors.New("credential lineage service is not initialized")
	}
	if req.SourceCaptureID != "" && !domain.ValidateCaptureID(req.SourceCaptureID) {
		return domain.ReconcileUpgradeReport{}, fmt.Errorf("%w: invalid source capture ID", domain.ErrInvalidLineage)
	}
	captureID := req.SourceCaptureID
	sourceInventory := req.SourceInventory
	if req.SourceCapture != nil {
		capture := req.SourceCapture.Normalize()
		if captureID != "" && captureID != capture.CaptureID {
			return domain.ReconcileUpgradeReport{}, fmt.Errorf("%w: source capture IDs disagree", domain.ErrInvalidLineage)
		}
		captureID = capture.CaptureID
		if sourceInventory == nil {
			sourceInventory = capture.Items
		}
	}

	report := domain.ReconcileUpgradeReport{
		Status:          "reconciled",
		SourceCaptureID: captureID,
	}
	if len(sourceInventory) == 0 {
		report.Status = "skipped_no_source_inventory"
	}
	nowMS := s.nowMS()

	// Receipt evidence is required even if the caller leaves the bool unset.
	receiptLookup := buildReceiptIndex(req.SettledReceipts)

	type fileGroupKey struct {
		provider     string
		physicalName string
	}
	type siblingCount struct {
		total     int
		hasNested bool
	}
	isNested := func(obs domain.InventoryObservation) bool {
		return strings.ContainsAny(obs.SourceAuthID, "/\\") || strings.ContainsAny(obs.PhysicalName, "/\\")
	}
	countSiblings := func(items []domain.InventoryObservation) map[fileGroupKey]siblingCount {
		counts := make(map[fileGroupKey]siblingCount)
		for _, raw := range items {
			key := fileGroupKey{provider: domain.NormalizeProvider(raw.Provider), physicalName: strings.TrimSpace(raw.PhysicalName)}
			count := counts[key]
			count.total++
			count.hasNested = count.hasNested || isNested(raw)
			counts[key] = count
		}
		return counts
	}
	sourceCounts := countSiblings(sourceInventory)
	destinationCounts := countSiblings(req.DestinationInventory)

	blocked := make(map[string]struct{}, len(req.BlockedSourceFiles)+len(req.BlockedDestinationFiles))
	for key := range req.BlockedSourceFiles {
		blocked[key] = struct{}{}
	}
	for key := range req.BlockedDestinationFiles {
		blocked[key] = struct{}{}
	}
	blockFile := func(obs domain.InventoryObservation) {
		if obs.PhysicalName != "" {
			blocked[obs.Provider+"\x00"+obs.PhysicalName] = struct{}{}
		}
	}
	srcGroups := make(map[fileGroupKey][]domain.InventoryObservation)
	for _, raw := range sourceInventory {
		obs := raw.Normalize()
		if err := raw.Validate(); err != nil {
			blockFile(obs)
			report.Unresolved = append(report.Unresolved, domain.UnresolvedLineageItem{
				Reason: "invalid_observation",
				Detail: err.Error(),
			})
			continue
		}
		key := fileGroupKey{provider: obs.Provider, physicalName: obs.PhysicalName}
		if isNested(obs) && sourceCounts[key].total == 1 {
			report.Unresolved = append(report.Unresolved, domain.UnresolvedLineageItem{
				Provider:            obs.Provider,
				FileName:            obs.PhysicalName,
				SourceAuthID:        obs.SourceAuthID,
				OldAuthIndex:        obs.AuthIndex,
				MemberDiscriminator: obs.MemberDiscriminator,
				CredentialKind:      obs.CredentialKind,
				Reason:              "nested_source_not_imported",
				Detail:              fmt.Sprintf("nested source path %q (%s) is outside flat top-level cpaimport scope", obs.SourceAuthID, obs.PhysicalName),
			})
			continue
		}
		srcGroups[key] = append(srcGroups[key], obs)
	}

	dstGroups := make(map[fileGroupKey][]domain.InventoryObservation)
	for _, raw := range req.DestinationInventory {
		obs := raw.Normalize()
		if err := raw.Validate(); err != nil {
			blockFile(obs)
			continue
		}
		if isNested(obs) {
			continue
		}
		key := fileGroupKey{provider: obs.Provider, physicalName: obs.PhysicalName}
		dstGroups[key] = append(dstGroups[key], obs)
	}

	keys := make([]fileGroupKey, 0, len(srcGroups))
	for k := range srcGroups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		return keys[i].physicalName < keys[j].physicalName
	})

	recordUnresolved := func(src domain.InventoryObservation, dst *domain.InventoryObservation, reason, detail string) {
		item := domain.UnresolvedLineageItem{
			Provider:            src.Provider,
			FileName:            src.PhysicalName,
			SourceAuthID:        src.SourceAuthID,
			OldAuthIndex:        src.AuthIndex,
			MemberDiscriminator: src.MemberDiscriminator,
			CredentialKind:      src.CredentialKind,
			Reason:              reason,
			Detail:              detail,
		}
		if dst != nil {
			item.NewAuthIndex = dst.AuthIndex
		}
		report.Unresolved = append(report.Unresolved, item)
	}

	var candidateLinks []domain.LineageLink
	collectVerified := func(src, dst domain.InventoryObservation, receipt domain.SettledImportReceipt) {
		if (src.CredentialKind == domain.CredentialKindOAuthFile && !src.FileBackedProven) || !copiedFileVersionMatches(src, receipt) {
			recordUnresolved(src, &dst, "copied_source_identity_unverified", "source capture file version does not match the credential file copied by cpa-import")
			return
		}
		if detail, ok := observationsIdentityCompatible(src, dst); !ok {
			recordUnresolved(src, &dst, "identity_mismatch", detail)
			return
		}
		if src.CredentialKind == domain.CredentialKindOAuthFile {
			if !dst.FileBackedProven || src.SourceAuthID != src.PhysicalName {
				recordUnresolved(src, &dst, "physical_file_unverified", "the CPA observations do not prove the imported file locator")
				return
			}
			if src.Provider != "codex" && !sharedStableIdentity(src, dst) {
				recordUnresolved(src, &dst, "insufficient_identity_evidence", "source and destination share no stable account identifier")
				return
			}
		}
		if !copiedSourceIdentityMatches(src, receipt) {
			recordUnresolved(src, &dst, "copied_source_identity_unverified", "source capture identity does not match the credential file copied by cpa-import")
			return
		}
		if src.AuthIndex == dst.AuthIndex {
			report.UnchangedCount++
			return
		}
		accountSnap := dst.AccountSnapshot
		if accountSnap == "" {
			accountSnap = src.AccountSnapshot
		}
		accountID := dst.AccountIDSnapshot
		if accountID == "" {
			accountID = src.AccountIDSnapshot
		}
		projectID := dst.ProjectIDSnapshot
		if projectID == "" {
			projectID = src.ProjectIDSnapshot
		}
		link := domain.LineageLink{
			Provider:                     src.Provider,
			CredentialKind:               src.CredentialKind,
			OldAuthIndex:                 src.AuthIndex,
			OldFileName:                  src.PhysicalName,
			OldSourceAuthID:              src.SourceAuthID,
			NewAuthIndex:                 dst.AuthIndex,
			NewFileName:                  dst.PhysicalName,
			NewSourceAuthID:              dst.SourceAuthID,
			MemberDiscriminator:          src.MemberDiscriminator,
			AccountSnapshot:              accountSnap,
			AccountIDSnapshot:            accountID,
			ProjectIDSnapshot:            projectID,
			ProvenanceKind:               domain.ProvenanceUpgradeVerified,
			UpgradeOperationID:           req.UpgradeOperationID,
			UpgradeAttempt:               strings.TrimSpace(req.UpgradeAttempt),
			DestinationRuntimeGeneration: strings.TrimSpace(req.DestinationRuntimeGeneration),
			SourceCaptureID:              captureID,
			SourceDigest:                 strings.TrimSpace(receipt.SourceSHA256),
			EvidenceSummary:              "mode=upgrade_verified;receipt_sha256=" + strings.TrimSpace(receipt.SourceSHA256),
			Status:                       domain.LinkStatusActive,
			CreatedAtMS:                  nowMS,
			UpdatedAtMS:                  nowMS,
		}
		candidateLinks = append(candidateLinks, link)
	}

	for _, key := range keys {
		srcItems := srcGroups[key]
		dstItems := dstGroups[key]
		if count := sourceCounts[key]; count.hasNested && count.total > 1 {
			for _, src := range srcItems {
				recordUnresolved(src, nil, "source_ambiguous", "a nested source observation shares the physical filename")
			}
			continue
		}
		if count := destinationCounts[key]; count.hasNested && count.total > 1 {
			for _, src := range srcItems {
				recordUnresolved(src, nil, "destination_ambiguous", "a nested destination observation shares the physical filename")
			}
			continue
		}
		_, blockedFile := blocked[key.provider+"\x00"+key.physicalName]
		_, unknownProvider := blocked["\x00"+key.physicalName]
		if blockedFile || unknownProvider {
			for _, src := range srcItems {
				recordUnresolved(src, nil, "sibling_observation_unverifiable", "source or destination sibling could not be verified")
			}
			continue
		}

		hasVirtual := false
		hasOAuthFile := false
		for _, item := range srcItems {
			if item.CredentialKind == domain.CredentialKindPluginVirtual || item.RuntimeOnly {
				hasVirtual = true
			} else {
				hasOAuthFile = true
			}
		}
		for _, item := range dstItems {
			if item.CredentialKind == domain.CredentialKindPluginVirtual || item.RuntimeOnly {
				hasVirtual = true
			} else {
				hasOAuthFile = true
			}
		}

		if hasVirtual {
			if hasOAuthFile {
				for _, src := range srcItems {
					recordUnresolved(src, nil, "plugin_virtual_member_ambiguous", "mixed oauth_file and plugin_virtual observations for the same physical file")
				}
				continue
			}
			reconcilePluginVirtualGroup(srcItems, dstItems, receiptLookup, recordUnresolved, collectVerified)
			continue
		}

		// Regular oauth_file path: require exact 1 source item and 1 destination item matching (provider, physical_name, source_auth_id).
		if len(srcItems) > 1 {
			for _, src := range srcItems {
				recordUnresolved(src, nil, "source_ambiguous", fmt.Sprintf("found %d source observations for (%s, %s)", len(srcItems), key.provider, key.physicalName))
			}
			continue
		}
		src := srcItems[0]

		receipt, reason, detail := receiptLookup.lookup(src.Provider, src.PhysicalName)
		if reason != "" {
			recordUnresolved(src, nil, reason, detail)
			continue
		}

		if len(dstItems) == 0 {
			recordUnresolved(src, nil, "destination_missing", fmt.Sprintf("no destination observation found for (%s, %s)", src.Provider, src.PhysicalName))
			continue
		}
		if len(dstItems) > 1 {
			recordUnresolved(src, nil, "destination_ambiguous", fmt.Sprintf("found %d destination observations for (%s, %s)", len(dstItems), src.Provider, src.PhysicalName))
			continue
		}
		dst := dstItems[0]
		if dst.SourceAuthID != src.SourceAuthID {
			recordUnresolved(src, &dst, "identity_mismatch", fmt.Sprintf("source_auth_id mismatch (%q != %q)", src.SourceAuthID, dst.SourceAuthID))
			continue
		}
		collectVerified(src, dst, receipt)
	}

	if req.SourceCapture != nil || len(candidateLinks) > 0 {
		batch, err := s.repo.PersistReconcileBatch(ctx, req.SourceCapture, candidateLinks)
		if err != nil {
			return domain.ReconcileUpgradeReport{}, err
		}
		report.CreatedCount = batch.CreatedCount
		report.UpdatedCount = batch.UpdatedCount
		report.PreservedRevokedCount = batch.PreservedRevokedCount
		report.Links = batch.Links
		for _, conflict := range batch.ConflictLinks {
			reason := "lineage_conflict"
			if errors.Is(conflict.Err, domain.ErrLineageCycle) {
				reason = "lineage_cycle"
			}
			link := conflict.Link
			report.Unresolved = append(report.Unresolved, domain.UnresolvedLineageItem{
				Provider: link.Provider, FileName: link.OldFileName, SourceAuthID: link.OldSourceAuthID,
				OldAuthIndex: link.OldAuthIndex, NewAuthIndex: link.NewAuthIndex, MemberDiscriminator: link.MemberDiscriminator,
				CredentialKind: link.CredentialKind, Reason: reason, Detail: conflict.Err.Error(),
			})
		}
	}

	report.UnresolvedCount = len(report.Unresolved)
	if report.UnresolvedCount > 0 {
		report.Status = "reconciled_with_unresolved"
	}
	return report, nil
}

func reconcilePluginVirtualGroup(
	srcItems []domain.InventoryObservation,
	dstItems []domain.InventoryObservation,
	receiptLookup receiptIndex,
	recordUnresolved func(src domain.InventoryObservation, dst *domain.InventoryObservation, reason, detail string),
	collectVerified func(src, dst domain.InventoryObservation, receipt domain.SettledImportReceipt),
) {
	srcCounts := make(map[string]int, len(srcItems))
	for _, src := range srcItems {
		if src.BackingSourceName == "" {
			for _, s := range srcItems {
				recordUnresolved(s, nil, "plugin_virtual_backing_unproven", "plugin_virtual source sibling has no explicit backing filename")
			}
			return
		}
		if src.MemberDiscriminator == "" {
			for _, s := range srcItems {
				recordUnresolved(s, nil, "plugin_virtual_member_ambiguous", "plugin_virtual sibling missing unambiguous member_discriminator on source")
			}
			return
		}
		srcCounts[src.MemberDiscriminator]++
	}
	dstByDisc := make(map[string][]domain.InventoryObservation, len(dstItems))
	for _, dst := range dstItems {
		if dst.BackingSourceName == "" {
			for _, s := range srcItems {
				recordUnresolved(s, nil, "plugin_virtual_backing_unproven", "plugin_virtual destination sibling has no explicit backing filename")
			}
			return
		}
		if dst.MemberDiscriminator == "" {
			for _, s := range srcItems {
				recordUnresolved(s, nil, "plugin_virtual_member_ambiguous", "plugin_virtual sibling missing unambiguous member_discriminator on destination")
			}
			return
		}
		dstByDisc[dst.MemberDiscriminator] = append(dstByDisc[dst.MemberDiscriminator], dst)
	}

	for _, src := range srcItems {
		discKey := src.MemberDiscriminator
		if srcCounts[discKey] > 1 {
			recordUnresolved(src, nil, "plugin_virtual_member_ambiguous", fmt.Sprintf("duplicate source member_discriminator %q", src.MemberDiscriminator))
			continue
		}
		receipt, reason, detail := receiptLookup.lookup(src.Provider, src.BackingSourceName)
		if reason != "" {
			recordUnresolved(src, nil, reason, detail)
			continue
		}
		matches := dstByDisc[discKey]
		if len(matches) == 0 {
			recordUnresolved(src, nil, "destination_missing", fmt.Sprintf("no destination plugin_virtual observation for member_discriminator %q", src.MemberDiscriminator))
			continue
		}
		if len(matches) > 1 {
			recordUnresolved(src, nil, "plugin_virtual_member_ambiguous", fmt.Sprintf("multiple destination observations for member_discriminator %q", src.MemberDiscriminator))
			continue
		}
		if src.BackingSourceName != receipt.FileName || matches[0].BackingSourceName != receipt.FileName {
			recordUnresolved(src, &matches[0], "plugin_virtual_backing_unproven", "plugin_virtual observations must name the backing file in the receipt")
			continue
		}
		collectVerified(src, matches[0], receipt)
	}
}

func sharedStableIdentity(src, dst domain.InventoryObservation) bool {
	left, _ := domain.ExtractPlainEmail(src.AccountSnapshot, src.PhysicalName)
	right, _ := domain.ExtractPlainEmail(dst.AccountSnapshot, dst.PhysicalName)
	return left != "" && left == right || src.AccountIDSnapshot != "" && src.AccountIDSnapshot == dst.AccountIDSnapshot ||
		src.ProjectIDSnapshot != "" && src.ProjectIDSnapshot == dst.ProjectIDSnapshot
}

func copiedFileVersionMatches(src domain.InventoryObservation, receipt domain.SettledImportReceipt) bool {
	return src.FileModTimeMS > 0 && src.FileModTimeMS == receipt.ExpectedFileModTimeMS &&
		src.FileModTimeMS <= src.CapturedAtMS && src.FileSizeBytes > 0 && src.FileSizeBytes == receipt.ExpectedFileSizeBytes
}

func copiedSourceIdentityMatches(src domain.InventoryObservation, receipt domain.SettledImportReceipt) bool {
	if receipt.ExpectedProvider == "" || receipt.ExpectedProvider != src.Provider {
		return false
	}
	email, _ := domain.ExtractPlainEmail(src.AccountSnapshot, src.PhysicalName)
	if (receipt.ExpectedEmail != "" && email != receipt.ExpectedEmail) ||
		(receipt.ExpectedAccountID != "" && src.AccountIDSnapshot != receipt.ExpectedAccountID) ||
		(receipt.ExpectedProjectID != "" && src.ProjectIDSnapshot != receipt.ExpectedProjectID) {
		return false
	}
	return receipt.ExpectedEmail != "" || receipt.ExpectedAccountID != "" || receipt.ExpectedProjectID != ""
}

func observationsIdentityCompatible(src, dst domain.InventoryObservation) (string, bool) {
	if src.AccountIDSnapshot != "" && dst.AccountIDSnapshot != "" && src.AccountIDSnapshot != dst.AccountIDSnapshot {
		return fmt.Sprintf("account_id_snapshot mismatch (%q != %q)", src.AccountIDSnapshot, dst.AccountIDSnapshot), false
	}
	if src.ProjectIDSnapshot != "" && dst.ProjectIDSnapshot != "" && src.ProjectIDSnapshot != dst.ProjectIDSnapshot {
		return fmt.Sprintf("project_id_snapshot mismatch (%q != %q)", src.ProjectIDSnapshot, dst.ProjectIDSnapshot), false
	}
	srcEmail, srcEmailOK := domain.ExtractPlainEmail(src.AccountSnapshot, src.PhysicalName)
	dstEmail, dstEmailOK := domain.ExtractPlainEmail(dst.AccountSnapshot, dst.PhysicalName)
	if src.Provider == "codex" {
		if src.AccountIDSnapshot == "" || dst.AccountIDSnapshot == "" || src.AccountIDSnapshot != dst.AccountIDSnapshot {
			return "codex workspace snapshots must be present and match", false
		}
		srcMember, srcMemberOK := usageidentity.NormalizeCodexMemberSnapshot(srcEmail)
		dstMember, dstMemberOK := usageidentity.NormalizeCodexMemberSnapshot(dstEmail)
		if !srcEmailOK || !dstEmailOK || !srcMemberOK || !dstMemberOK || srcMember != dstMember {
			return "codex plain email members must be present and match", false
		}
	} else if srcEmailOK && dstEmailOK && srcEmail != dstEmail {
		return "plain email account snapshots do not match", false
	}
	return "", true
}

type receiptIndex struct {
	exact map[string][]domain.SettledImportReceipt
}

func buildReceiptIndex(receipts []domain.SettledImportReceipt) receiptIndex {
	idx := receiptIndex{
		exact: make(map[string][]domain.SettledImportReceipt, len(receipts)),
	}
	for _, r := range receipts {
		fileName := strings.TrimSpace(r.FileName)
		if fileName == "" {
			key := strings.TrimSpace(r.ItemKey)
			fileName = strings.TrimPrefix(key, "credential:")
		}
		if fileName == "" {
			continue
		}
		norm := r
		norm.FileName = fileName
		norm.Provider = domain.NormalizeProvider(r.Provider)
		norm.Outcome = strings.ToLower(strings.TrimSpace(r.Outcome))
		idx.exact[fileName] = append(idx.exact[fileName], norm)
	}
	return idx
}

func (idx receiptIndex) lookup(provider, physicalName string) (domain.SettledImportReceipt, string, string) {
	matches := idx.exact[physicalName]
	if len(matches) == 0 {
		return domain.SettledImportReceipt{}, "source_receipt_missing", fmt.Sprintf("no cpaimport receipt for %q", physicalName)
	}
	if len(matches) > 1 {
		return domain.SettledImportReceipt{}, "source_receipt_ambiguous", fmt.Sprintf("multiple cpaimport receipts for %q", physicalName)
	}
	rec := matches[0]
	if rec.Outcome != "migrated" {
		return domain.SettledImportReceipt{}, "source_receipt_missing", fmt.Sprintf("cpaimport receipt for %q has non-settled outcome %q", physicalName, rec.Outcome)
	}
	if rec.Provider != "" && rec.Provider != provider {
		return domain.SettledImportReceipt{}, "identity_mismatch", fmt.Sprintf("cpaimport receipt provider %q does not match %q", rec.Provider, provider)
	}
	digest := strings.TrimSpace(rec.SourceSHA256)
	if !domain.ValidateEvidenceSummary("receipt_sha256=" + digest) {
		return domain.SettledImportReceipt{}, "source_receipt_unverified", fmt.Sprintf("cpaimport receipt for %q has no valid source digest", physicalName)
	}
	return rec, "", ""
}
