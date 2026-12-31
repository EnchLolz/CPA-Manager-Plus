package credentiallineage

import "errors"

var ErrHistoryStale = errors.New("credential history decision is stale or unavailable")

const (
	HistoryWaitingUpgradeVerification = "upgrade_verification"
	HistoryWaitingNewUsage            = "awaiting_new_usage"

	HistoryGateUpgradeIncomplete  = "upgrade_incomplete"
	HistoryGateBackfillIncomplete = "backfill_incomplete"
)

type HistoryScanSummary struct {
	TotalFiles        int  `json:"totalFiles"`
	PendingFiles      int  `json:"pendingFiles"`
	WaitingUsageFiles int  `json:"waitingUsageFiles"`
	CompletedFiles    int  `json:"completedFiles"`
	Discovering       bool `json:"discovering,omitempty"`
}

// HistoryCandidate is internal evidence, never a response payload.
type HistoryCandidate struct {
	Candidate               DiscoveryCandidate
	State, Reason, Evidence string
	OldTokens, NewTokens    int64
}

// HistoryItem carries masked identifiers. FullAccount is optional and returned
// only on explicit request. Revision identifies the displayed assessment.
type HistoryItem struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Account     string `json:"account"`
	FullAccount string `json:"fullAccount,omitempty"`
	OldIndex    string `json:"oldIndex"`
	NewIndex    string `json:"newIndex"`
	State       string `json:"state"`
	Reason      string `json:"reason"`
	OldCalls    int64  `json:"oldCalls"`
	NewCalls    int64  `json:"newCalls"`
	OldTokens   int64  `json:"oldTokens"`
	NewTokens   int64  `json:"newTokens"`
	OldFirstMS  int64  `json:"oldFirstMs"`
	OldLastMS   int64  `json:"oldLastMs"`
	NewFirstMS  int64  `json:"newFirstMs"`
	NewLastMS   int64  `json:"newLastMs"`
	Revision    int64  `json:"revision"`
}

type HistoryStatus struct {
	State         string              `json:"state"`
	WaitingReason string              `json:"waitingReason,omitempty"`
	GateReason    string              `json:"gateReason,omitempty"`
	Summary       *HistoryScanSummary `json:"summary,omitempty"`
	Revision      int64               `json:"revision"`
	Items         []HistoryItem       `json:"items"`
}
