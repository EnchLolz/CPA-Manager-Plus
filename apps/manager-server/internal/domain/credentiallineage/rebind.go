package credentiallineage

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// RuntimeRebindLinkSemanticDigest identifies the evidence version applied for a
// lineage key. It excludes graph endpoints and metadata-only changes.
func RuntimeRebindLinkSemanticDigest(link LineageLink) string {
	h := sha256.New()
	writeLenPrefixedField(h, link.OldSourceAuthID)
	writeLenPrefixedField(h, link.NewSourceAuthID)
	writeLenPrefixedField(h, link.AccountSnapshot)
	writeLenPrefixedField(h, link.AccountIDSnapshot)
	writeLenPrefixedField(h, link.ProjectIDSnapshot)
	writeLenPrefixedField(h, string(link.ProvenanceKind))
	writeLenPrefixedField(h, strconv.FormatInt(link.UpgradeOperationID, 10))
	writeLenPrefixedField(h, link.UpgradeAttempt)
	writeLenPrefixedField(h, link.DestinationRuntimeGeneration)
	return hex.EncodeToString(h.Sum(nil))
}

// RuntimeRebindTargetTable identifies a mutable runtime-state table.
type RuntimeRebindTargetTable string

const (
	RuntimeRebindTableQuotaCooldowns           RuntimeRebindTargetTable = "quota_cooldowns"
	RuntimeRebindTableAccountActionCandidates  RuntimeRebindTargetTable = "account_action_candidates"
	RuntimeRebindTableCodexInspectionOwnership RuntimeRebindTargetTable = "codex_inspection_disable_ownership"
)

// RuntimeRebindOutcome describes a move, merge, or an unchanged source row.
type RuntimeRebindOutcome string

const (
	RuntimeRebindOutcomeRebound                    RuntimeRebindOutcome = "rebound"
	RuntimeRebindOutcomeMerged                     RuntimeRebindOutcome = "merged"
	RuntimeRebindOutcomeSkippedConflict            RuntimeRebindOutcome = "skipped_conflict"
	RuntimeRebindOutcomeSkippedPendingDeleteIntent RuntimeRebindOutcome = "skipped_pending_delete_intent"
	RuntimeRebindOutcomeSkippedLegacyIndex         RuntimeRebindOutcome = "skipped_legacy_index"
	RuntimeRebindOutcomeSkippedIdentityMismatch    RuntimeRebindOutcome = "skipped_identity_mismatch"
)

type RebindRuntimeStateOptions struct {
	DryRun                       bool
	ProvenanceFilter             ProvenanceKind // Empty selects all active links.
	UpgradeOperationID           int64          // A positive ID fences every edge in the path.
	UpgradeAttempt               string         // Audit metadata, not a link filter.
	DestinationRuntimeGeneration string         // When set, fences every edge in the path.
	RestrictToLineageKeys        bool           // Restricts writes, not active-graph conflict detection.
	AllowedLineageKeys           []string       // When restricted, every traversed edge must be listed.
	NowMS                        int64          // Zero uses the current time.
}

// RuntimeRebindItem contains opaque audit metadata, never filenames or row identity evidence.
// AffectedRows counts runtime rows changed (or projected to change), not audit rows.
type RuntimeRebindItem struct {
	LineageKey                   string                   `json:"lineageKey"`
	ProvenanceKind               ProvenanceKind           `json:"provenanceKind"`
	TargetTable                  RuntimeRebindTargetTable `json:"targetTable"`
	Provider                     string                   `json:"provider"`
	OldAuthIndex                 string                   `json:"oldAuthIndex"`
	NewAuthIndex                 string                   `json:"newAuthIndex"`
	DestinationRuntimeGeneration string                   `json:"destinationRuntimeGeneration,omitempty"`
	UpgradeOperationID           int64                    `json:"upgradeOperationId,omitempty"`
	UpgradeAttempt               string                   `json:"upgradeAttempt,omitempty"`
	Outcome                      RuntimeRebindOutcome     `json:"outcome"`
	AffectedRows                 int                      `json:"affectedRows"`
	Reason                       string                   `json:"reason,omitempty"`
	CreatedAtMS                  int64                    `json:"createdAtMs"`
}

// RebindRuntimeStateReport counts outcomes per item; a merge counts once even
// though it changes two rows. A checkpoint includes evaluated links even when
// they emitted no items; LegacyCheckpoint indicates an older completed run with
// no version information.
type RebindRuntimeStateReport struct {
	DryRun                       bool                `json:"dryRun"`
	SchemaInitialized            bool                `json:"schemaInitialized"`
	Recorded                     bool                `json:"recorded"`
	RecordedStatus               string              `json:"recordedStatus,omitempty"`
	CompletedLineageVersions     map[string]string   `json:"completedLineageVersions,omitempty"`
	LegacyCheckpoint             bool                `json:"legacyCheckpoint,omitempty"`
	EvaluatedLinks               int                 `json:"evaluatedLinks"`
	ReboundCount                 int                 `json:"reboundCount"`
	MergedCount                  int                 `json:"mergedCount"`
	SkippedCount                 int                 `json:"skippedCount"`
	SkippedPendingDeleteCount    int                 `json:"skippedPendingDeleteCount"`
	SkippedConflictCount         int                 `json:"skippedConflictCount"`
	SkippedLegacyIndexCount      int                 `json:"skippedLegacyIndexCount"`
	SkippedIdentityMismatchCount int                 `json:"skippedIdentityMismatchCount"`
	Items                        []RuntimeRebindItem `json:"items"`
}

func (r RebindRuntimeStateReport) Status() string {
	switch {
	case r.RecordedStatus != "":
		return r.RecordedStatus
	case len(r.Items) == 0 && r.ReboundCount+r.MergedCount+r.SkippedCount == 0:
		return "no_op"
	case r.DryRun:
		return "dry_run"
	case r.ReboundCount+r.MergedCount == 0:
		return "skipped"
	case r.SkippedCount != 0:
		return "rebound_with_skips"
	default:
		return "rebound"
	}
}

// ResolveActiveTerminalHead resolves runtime lineage without an observation
// timestamp. It still rejects cycles, forks and inconsistent era bounds.
func (g *ActiveLineageGraph) ResolveActiveTerminalHead(provider, authIndex, fileName, memberDiscriminator string) (ScopeLocator, bool) {
	start := newScopeNode(provider, authIndex, fileName, memberDiscriminator)
	head, ancestor, ok := g.terminalEra(start)
	if !ok || ancestor.MemberDiscriminator != start.member || head.MemberDiscriminator != start.member {
		return ScopeLocator{}, false
	}
	// The history walk stops when the exact lane has no successor. For a
	// runtime move, an overlapping wildcard/explicit lane at that endpoint
	// also makes it unsafe to call that endpoint terminal.
	if edge, conflict := g.outgoingForNode(head.node()); edge != nil || conflict {
		return ScopeLocator{}, false
	}
	return head, true
}
