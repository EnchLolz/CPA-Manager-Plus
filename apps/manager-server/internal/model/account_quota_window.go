package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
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
	// LegacyObservationHash optionally holds the pre-downgrade complete observation
	// hash so exact replays of pre-upgrade legacy generic complete writes deduplicate
	// against existing observation rows without weakening native or delta dedup.
	LegacyObservationHash string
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
	return fmt.Sprintf("%x", sha256.Sum256(quotaSnapshotContentHashPayload(snapshot)))
}

// RecoverCanonicalizedQuotaSnapshotBoundary verifies whether a stored row whose
// geometry was canonicalized by an older lifecycle writer originally supplied a
// confirmed fixed/calendar boundary differing only by a uniform shift within
// maxShiftMS (and optional exact<-derived accuracy canonicalization). It
// returns the cryptographically verified original boundary or zeros.
func RecoverCanonicalizedQuotaSnapshotBoundary(
	snapshot AccountQuotaSnapshot,
	maxShiftMS int64,
	allowSubsecond bool,
) (int64, int64, string, bool) {
	return RecoverCanonicalizedQuotaSnapshotBoundaryContext(context.Background(), snapshot, maxShiftMS, allowSubsecond)
}

func RecoverCanonicalizedQuotaSnapshotBoundaryContext(
	ctx context.Context,
	snapshot AccountQuotaSnapshot,
	maxShiftMS int64,
	allowSubsecond bool,
	hintDeltas ...int64,
) (int64, int64, string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, 0, "", false
	}
	if snapshot.ContentHash == "" || snapshot.CycleStartMS == nil || snapshot.CycleEndMS == nil ||
		snapshot.DurationSeconds == nil || maxShiftMS <= 0 {
		return 0, 0, "", false
	}
	decoded, err := hex.DecodeString(snapshot.ContentHash)
	if err != nil || len(decoded) != sha256.Size {
		return 0, 0, "", false
	}
	var want [sha256.Size]byte
	copy(want[:], decoded)

	var accuracies []string
	switch snapshot.BoundaryAccuracy {
	case "exact":
		accuracies = []string{"exact", "derived"}
	case "derived":
		accuracies = []string{"derived"}
	default:
		return 0, 0, "", false
	}

	// Short-circuit inherited unknown/missing-timing snapshots before scanning shifts.
	unknownBase := snapshot
	unknownBase.CycleStartMS = nil
	unknownBase.CycleEndMS = nil
	unknownBase.BoundaryAccuracy = "unknown"
	if sha256.Sum256(quotaSnapshotContentHashPayload(unknownBase)) == want {
		return 0, 0, "", false
	}
	if unknownBase.WindowMode != "unknown" {
		unknownBase.WindowMode = "unknown"
		if sha256.Sum256(quotaSnapshotContentHashPayload(unknownBase)) == want {
			return 0, 0, "", false
		}
	}

	baseStart, baseEnd := *snapshot.CycleStartMS, *snapshot.CycleEndMS
	marker := []byte(`,"CycleStartMS":0,"CycleEndMS":0,"DurationSeconds":`)
	type accMatcher struct {
		acc      string
		tryDelta func(delta int64) (int64, int64, bool)
	}
	matchers := make([]accMatcher, 0, len(accuracies))
	for _, acc := range accuracies {
		if ctx.Err() != nil {
			return 0, 0, "", false
		}
		templateSnap := snapshot
		templateSnap.BoundaryAccuracy = acc
		zero := int64(0)
		templateSnap.CycleStartMS = &zero
		templateSnap.CycleEndMS = &zero
		base := quotaSnapshotContentHashPayload(templateSnap)
		idx := bytes.Index(base, marker)
		uniqueTemplate := idx >= 0 && bytes.Index(base[idx+len(marker):], marker) < 0

		var prefix, mid, suffix, buf []byte
		if uniqueTemplate {
			prefix = append(append([]byte(nil), base[:idx]...), `,"CycleStartMS":`...)
			mid = []byte(`,"CycleEndMS":`)
			suffix = append([]byte(`,"DurationSeconds":`), base[idx+len(marker):]...)
			buf = make([]byte, 0, len(base)+48)
		}
		tryDelta := func(delta int64) (int64, int64, bool) {
			origStart, origEnd := baseStart+delta, baseEnd+delta
			if origStart <= 0 || origEnd <= origStart {
				return 0, 0, false
			}
			if uniqueTemplate {
				buf = buf[:0]
				buf = append(buf, prefix...)
				buf = strconv.AppendInt(buf, origStart, 10)
				buf = append(buf, mid...)
				buf = strconv.AppendInt(buf, origEnd, 10)
				buf = append(buf, suffix...)
				if sha256.Sum256(buf) == want {
					return origStart, origEnd, true
				}
				return 0, 0, false
			}
			candidate := templateSnap
			candidate.CycleStartMS = &origStart
			candidate.CycleEndMS = &origEnd
			if sha256.Sum256(quotaSnapshotContentHashPayload(candidate)) == want {
				return origStart, origEnd, true
			}
			return 0, 0, false
		}
		if acc != snapshot.BoundaryAccuracy {
			if s, e, ok := tryDelta(0); ok {
				return s, e, acc, true
			}
		}
		for _, hint := range hintDeltas {
			if hint == 0 || hint < -maxShiftMS || hint > maxShiftMS || (!allowSubsecond && hint%1000 != 0) {
				continue
			}
			if s, e, ok := tryDelta(hint); ok {
				return s, e, acc, true
			}
		}
		matchers = append(matchers, accMatcher{acc: acc, tryDelta: tryDelta})
	}
	for _, m := range matchers {
		acc, tryDelta := m.acc, m.tryDelta
		if ctx.Err() != nil {
			return 0, 0, "", false
		}
		for step, sec := 0, int64(1000); sec <= maxShiftMS; step, sec = step+1, sec+1000 {
			if step&63 == 0 && ctx.Err() != nil {
				return 0, 0, "", false
			}
			if s, e, ok := tryDelta(sec); ok {
				return s, e, acc, true
			}
			if s, e, ok := tryDelta(-sec); ok {
				return s, e, acc, true
			}
		}
		if allowSubsecond {
			if rem := baseStart % 1000; rem != 0 {
				if rem <= maxShiftMS {
					if s, e, ok := tryDelta(-rem); ok {
						return s, e, acc, true
					}
				}
				if comp := 1000 - rem; comp <= maxShiftMS {
					if s, e, ok := tryDelta(comp); ok {
						return s, e, acc, true
					}
				}
			}
			for d := int64(1); d <= maxShiftMS; d++ {
				if d&63 == 0 && ctx.Err() != nil {
					return 0, 0, "", false
				}
				if d%1000 == 0 {
					continue
				}
				if s, e, ok := tryDelta(d); ok {
					return s, e, acc, true
				}
				if s, e, ok := tryDelta(-d); ok {
					return s, e, acc, true
				}
			}
		}
	}
	return 0, 0, "", false
}

func quotaSnapshotContentHashPayload(snapshot AccountQuotaSnapshot) []byte {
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
	return payload
}
