package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

// AccountQuotaObservation groups one provider quota inventory observation.
// InventoryMode is complete, partial, or delta. Complete observations can infer
// missing windows from omissions; delta observations use explicit removals.
type AccountQuotaObservation struct {
	ID                  int64
	ObservationHash     string
	AccountKey          string
	Provider            string
	Source              string
	SourceObservationID string
	InventoryScopeKey   string
	InventoryMode       string
	ObservedAtMS        int64
	WindowCount         int
	LifecycleApplied    bool
	CreatedAtMS         int64
}

type AccountQuotaWindowRemoval struct {
	ProviderWindowID string
	ModelScopeKind   string
	ModelScopeKey    string
	ModelIDsJSON     string
	ScopeFingerprint string
}

type AccountQuotaObservationWrite struct {
	Observation AccountQuotaObservation
	Snapshots   []AccountQuotaSnapshot
	Removed     []AccountQuotaWindowRemoval
	// ResponseIndex and InsertedSnapshotCount are internal plumbing used by the
	// service to report the number of rows actually persisted for each request
	// entry. They are intentionally not part of the database schema.
	ResponseIndex         int
	InsertedSnapshotCount int
}

type AccountQuotaCycle struct {
	ID                   int64
	ActivationID         int64
	ProviderCycleKey     string
	State                string
	ScheduledStartMS     *int64
	ScheduledEndMS       *int64
	ActualStartMS        int64
	ActualEndMS          *int64
	DurationSeconds      *int64
	BoundaryAccuracy     string
	EndReason            string
	FirstObservationID   *int64
	LastObservationID    *int64
	ParentCycleID        *int64
	CreatedAtMS          int64
	UpdatedAtMS          int64
	CounterDiscontinuous bool
}

type AccountQuotaWindowState struct {
	ID                        int64
	AccountKey                string
	Provider                  string
	ProviderWindowID          string
	WindowKind                string
	WindowMode                string
	ModelScopeKind            string
	ModelScopeKey             string
	ModelIDsJSON              string
	ScopeFingerprint          string
	InventoryScopeKey         string
	RelationshipKind          string
	ContainerProviderWindowID string
	Availability              string
	Generation                int
	FirstSeenAtMS             int64
	LastSeenAtMS              int64
	MissingSinceMS            *int64
	DeactivatedAtMS           *int64
	ActivationID              int64
	CurrentCycle              *AccountQuotaCycle
	PreviousCycle             *AccountQuotaCycle
}

// AccountQuotaAccountingCycle describes the natural quota period, independent
// of the counter segments within it. It is not persisted.
type AccountQuotaAccountingCycle struct {
	StartMS        int64  `json:"start_ms"`
	EndMS          int64  `json:"end_ms"`
	RefillCount    int    `json:"refill_count"`
	Complete       bool   `json:"complete"`
	LastRefillAtMS *int64 `json:"last_refill_at_ms,omitempty"`
	// Only an intact, contiguous, unrefilled predecessor is a forecast fallback.
	PreviousStartMS *int64                      `json:"previous_start_ms,omitempty"`
	PreviousEndMS   *int64                      `json:"previous_end_ms,omitempty"`
	PreviousPeriod  *AccountQuotaPreviousPeriod `json:"previous_period,omitempty"`
}

// AccountQuotaPreviousPeriod is a display-only, closed natural period. Its
// actual interval [StartMS, EndMS) is never a forecast input.
type AccountQuotaPreviousPeriod struct {
	StartMS          int64  `json:"start_ms"`
	EndMS            int64  `json:"end_ms"`
	ScheduledStartMS *int64 `json:"scheduled_start_ms,omitempty"`
	ScheduledEndMS   *int64 `json:"scheduled_end_ms,omitempty"`
	EndReason        string `json:"end_reason"`
	BoundaryAccuracy string `json:"boundary_accuracy"`
	RefillCount      int    `json:"refill_count"`
}

// AccountQuotaForecastSegment describes the counter underlying the selected
// quota observation. It is not persisted and is distinct from the cycle view.
type AccountQuotaForecastSegment struct {
	StartMS              int64   `json:"start_ms"`
	BaselineObservedAtMS int64   `json:"baseline_observed_at_ms"`
	BaselineUsedPercent  float64 `json:"baseline_used_percent"`
	ObservedAtMS         int64   `json:"observed_at_ms"`
	UsedPercent          float64 `json:"used_percent"`
	TransitionKind       string  `json:"transition_kind"`
	Eligible             bool    `json:"eligible"`
	Reason               string  `json:"reason,omitempty"`
}

// QuotaSnapshotContentHash is the existing snapshot write fingerprint. Read
// projections also use it to tell original timing evidence from geometry the
// lifecycle writer inherited from another observation. Keep the payload stable.
func QuotaSnapshotContentHash(snapshot AccountQuotaSnapshot) string {
	payload, _ := json.Marshal(struct {
		ProviderWindowID      string
		WindowKind            string
		WindowMode            string
		ModelScopeKind        string
		ModelScopeKey         string
		ModelIDsJSON          string
		ScopeFingerprint      string
		InventoryScopeKey     string
		RelationshipKind      string
		ContainerWindowID     string
		Source                string
		SourceObservationID   string
		BoundaryAccuracy      string
		CycleStartMS          *int64
		CycleEndMS            *int64
		DurationSeconds       *int64
		UsedPercent           *float64
		RemainingPercent      *float64
		UsedValue             *float64
		LimitValue            *float64
		QuotaUnit             string
		ResetCreditsAvailable *int64
		ResetCreditsJSON      string
		PlanType              string
		WindowLabel           string `json:"WindowLabel,omitempty"`
		Description           string `json:"Description,omitempty"`
	}{
		ProviderWindowID:      snapshot.ProviderWindowID,
		WindowKind:            snapshot.WindowKind,
		WindowMode:            snapshot.WindowMode,
		ModelScopeKind:        snapshot.ModelScopeKind,
		ModelScopeKey:         snapshot.ModelScopeKey,
		ModelIDsJSON:          snapshot.ModelIDsJSON,
		ScopeFingerprint:      snapshot.ScopeFingerprint,
		InventoryScopeKey:     snapshot.InventoryScopeKey,
		RelationshipKind:      snapshot.RelationshipKind,
		ContainerWindowID:     snapshot.ContainerWindowID,
		Source:                snapshot.Source,
		SourceObservationID:   snapshot.SourceObservationID,
		BoundaryAccuracy:      snapshot.BoundaryAccuracy,
		CycleStartMS:          snapshot.CycleStartMS,
		CycleEndMS:            snapshot.CycleEndMS,
		DurationSeconds:       snapshot.DurationSeconds,
		UsedPercent:           snapshot.UsedPercent,
		RemainingPercent:      snapshot.RemainingPercent,
		UsedValue:             snapshot.UsedValue,
		LimitValue:            snapshot.LimitValue,
		QuotaUnit:             snapshot.QuotaUnit,
		ResetCreditsAvailable: snapshot.ResetCreditsAvailable,
		ResetCreditsJSON:      snapshot.ResetCreditsJSON,
		PlanType:              snapshot.PlanType,
		WindowLabel:           snapshot.WindowLabel,
		Description:           snapshot.Description,
	})
	return fmt.Sprintf("%x", sha256.Sum256(payload))
}
