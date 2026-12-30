package model

import (
	"context"
	"testing"
)

func TestRecoverCanonicalizedQuotaSnapshotBoundary(t *testing.T) {
	baseStart := int64(1_798_327_559_000)
	duration := int64(5 * 3600)
	baseEnd := baseStart + duration*1000
	used := 17.70018
	rem := 82.29982

	makeSnap := func(provider, mode, acc string, start, end *int64, label, desc string) AccountQuotaSnapshot {
		return AccountQuotaSnapshot{
			Provider:            provider,
			ProviderWindowID:    "gemini-models:gemini-5h",
			WindowKind:          "five_hour",
			WindowMode:          mode,
			ModelScopeKind:      "family",
			ModelScopeKey:       "gemini",
			ModelIDsJSON:        `["gemini-3-pro"]`,
			ScopeFingerprint:    "family:gemini",
			InventoryScopeKey:   "antigravity:quota-windows",
			Source:              "api_query",
			SourceObservationID: `obs-1,"CycleStartMS":0,"CycleEndMS":0,"DurationSeconds":18000`,
			ObservedAtMS:        baseStart + 3_600_000,
			BoundaryAccuracy:    acc,
			CycleStartMS:        start,
			CycleEndMS:          end,
			DurationSeconds:     &duration,
			UsedPercent:         &used,
			RemainingPercent:    &rem,
			WindowLabel:         label,
			Description:         desc,
		}
	}

	t.Run("recovers whole-second shift for antigravity with adversarial marker in text fields", func(t *testing.T) {
		origStart := baseStart + 1000
		origEnd := baseEnd + 1000
		label := `,"CycleStartMS":0,"CycleEndMS":0,"DurationSeconds":`
		desc := `prefix,"CycleStartMS":0,"CycleEndMS":0,"DurationSeconds":suffix`
		orig := makeSnap("antigravity", "fixed", "exact", &origStart, &origEnd, label, desc)
		hash := QuotaSnapshotContentHash(orig)

		stored := makeSnap("antigravity", "fixed", "exact", &baseStart, &baseEnd, label, desc)
		stored.ContentHash = hash

		gotStart, gotEnd, gotAcc, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, false)
		if !ok || gotStart != origStart || gotEnd != origEnd || gotAcc != "exact" {
			t.Fatalf("got (%d, %d, %q, %t), want (%d, %d, exact, true)", gotStart, gotEnd, gotAcc, ok, origStart, origEnd)
		}
	})

	t.Run("recovers negative whole-second shift and exact-from-derived canonicalization", func(t *testing.T) {
		origStart := baseStart - 1000
		origEnd := baseEnd - 1000
		orig := makeSnap("antigravity", "fixed", "derived", &origStart, &origEnd, "", "")
		hash := QuotaSnapshotContentHash(orig)

		stored := makeSnap("antigravity", "fixed", "exact", &baseStart, &baseEnd, "", "")
		stored.ContentHash = hash

		gotStart, gotEnd, gotAcc, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, false)
		if !ok || gotStart != origStart || gotEnd != origEnd || gotAcc != "derived" {
			t.Fatalf("got (%d, %d, %q, %t), want (%d, %d, derived, true)", gotStart, gotEnd, gotAcc, ok, origStart, origEnd)
		}

		// Zero-shift derived -> exact upgrade.
		origZero := makeSnap("antigravity", "fixed", "derived", &baseStart, &baseEnd, "", "")
		storedZero := makeSnap("antigravity", "fixed", "exact", &baseStart, &baseEnd, "", "")
		storedZero.ContentHash = QuotaSnapshotContentHash(origZero)
		gotStart, gotEnd, gotAcc, ok = RecoverCanonicalizedQuotaSnapshotBoundary(storedZero, 1000, false)
		if !ok || gotStart != baseStart || gotEnd != baseEnd || gotAcc != "derived" {
			t.Fatalf("zero-shift derived->exact got (%d, %d, %q, %t)", gotStart, gotEnd, gotAcc, ok)
		}
	})

	t.Run("recovers sub-second jitter only when allowSubsecond is enabled", func(t *testing.T) {
		origStart := baseStart + 340
		origEnd := baseEnd + 340
		orig := makeSnap("claude", "fixed", "exact", &origStart, &origEnd, "", "")
		hash := QuotaSnapshotContentHash(orig)

		stored := makeSnap("claude", "fixed", "exact", &baseStart, &baseEnd, "", "")
		stored.ContentHash = hash

		if _, _, _, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, false); ok {
			t.Fatal("unexpected sub-second match with allowSubsecond=false")
		}
		gotStart, gotEnd, gotAcc, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, true)
		if !ok || gotStart != origStart || gotEnd != origEnd || gotAcc != "exact" {
			t.Fatalf("sub-second got (%d, %d, %q, %t), want (%d, %d, exact, true)", gotStart, gotEnd, gotAcc, ok, origStart, origEnd)
		}
	})

	t.Run("rejects shifts beyond maxShiftMS, unknown/nil timing, and estimated accuracy", func(t *testing.T) {
		cases := []struct {
			name string
			orig AccountQuotaSnapshot
		}{
			{
				name: "shift +1001ms",
				orig: func() AccountQuotaSnapshot {
					s, e := baseStart+1001, baseEnd+1001
					return makeSnap("claude", "fixed", "exact", &s, &e, "", "")
				}(),
			},
			{
				name: "shift +222s provisional drift",
				orig: func() AccountQuotaSnapshot {
					s, e := baseStart+222_000, baseEnd+222_000
					return makeSnap("antigravity", "fixed", "exact", &s, &e, "", "")
				}(),
			},
			{
				name: "inherited nil timing with fixed mode",
				orig: makeSnap("antigravity", "fixed", "unknown", nil, nil, "", ""),
			},
			{
				name: "inherited nil timing with unknown mode",
				orig: makeSnap("antigravity", "unknown", "unknown", nil, nil, "", ""),
			},
			{
				name: "estimated accuracy must not recover as confirmed",
				orig: makeSnap("antigravity", "fixed", "estimated", &baseStart, &baseEnd, "", ""),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stored := makeSnap(tc.orig.Provider, "fixed", "exact", &baseStart, &baseEnd, "", "")
				stored.ContentHash = QuotaSnapshotContentHash(tc.orig)
				if s, e, acc, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, true); ok {
					t.Fatalf("unexpected recovery for %s: (%d, %d, %q)", tc.name, s, e, acc)
				}
			})
		}
	})

	t.Run("rejects invalid hashes and missing bounds", func(t *testing.T) {
		stored := makeSnap("antigravity", "fixed", "exact", &baseStart, &baseEnd, "", "")
		stored.ContentHash = "not-hex"
		if _, _, _, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, true); ok {
			t.Fatal("accepted invalid hex hash")
		}
		stored.ContentHash = ""
		if _, _, _, ok := RecoverCanonicalizedQuotaSnapshotBoundary(stored, 1000, true); ok {
			t.Fatal("accepted empty hash")
		}
	})
}

func TestRecoverCanonicalizedQuotaSnapshotBoundaryContext(t *testing.T) {
	baseStart := int64(1_798_327_559_000)
	duration := int64(5 * 3600)
	baseEnd := baseStart + duration*1000
	used := 17.7
	origStart, origEnd := baseStart+222_000, baseEnd+222_000
	orig := AccountQuotaSnapshot{
		Provider:            "antigravity",
		ProviderWindowID:    "gemini-models:gemini-5h",
		WindowKind:          "five_hour",
		WindowMode:          "fixed",
		ModelScopeKind:      "family",
		ModelScopeKey:       "gemini",
		ScopeFingerprint:    "family:gemini",
		InventoryScopeKey:   "antigravity:quota-windows",
		Source:              "api_query",
		SourceObservationID: "obs-hint",
		ObservedAtMS:        baseStart + 3_600_000,
		BoundaryAccuracy:    "exact",
		CycleStartMS:        &origStart,
		CycleEndMS:          &origEnd,
		DurationSeconds:     &duration,
		UsedPercent:         &used,
	}
	stored := orig
	stored.CycleStartMS = &baseStart
	stored.CycleEndMS = &baseEnd
	stored.ContentHash = QuotaSnapshotContentHash(orig)

	gotStart, gotEnd, gotAcc, ok := RecoverCanonicalizedQuotaSnapshotBoundaryContext(
		context.Background(), stored, 15*60_000, false, 222_000,
	)
	if !ok || gotStart != origStart || gotEnd != origEnd || gotAcc != "exact" {
		t.Fatalf("hint recovery failed: (%d, %d, %q, %v)", gotStart, gotEnd, gotAcc, ok)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, ok := RecoverCanonicalizedQuotaSnapshotBoundaryContext(canceledCtx, stored, 15*60_000, false); ok {
		t.Fatal("canceled context must abort recovery")
	}
}
