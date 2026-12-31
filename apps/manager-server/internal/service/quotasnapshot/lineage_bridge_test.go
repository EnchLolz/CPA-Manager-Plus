package quotasnapshot

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshotrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func mustAccountKey(t *testing.T, provider string, target AccountTarget) string {
	t.Helper()
	key, ok := usageidentity.AccountKey(target.identityFields(provider))
	if !ok {
		t.Fatalf("failed to build account key for %+v", target)
	}
	return key
}

func insertActiveLineageLink(
	t *testing.T,
	svc *Service,
	provider, oldAuthIndex, oldFile, newAuthIndex, newFile string,
	oldAccount, oldAccountID, oldProject string,
	validFromMS, validUntilMS int64,
) credentiallineage.LineageLink {
	t.Helper()
	link := credentiallineage.LineageLink{
		Provider:          provider,
		OldAuthIndex:      oldAuthIndex,
		NewAuthIndex:      newAuthIndex,
		OldFileName:       oldFile,
		NewFileName:       newFile,
		CredentialKind:    credentiallineage.CredentialKindOAuthFile,
		Status:            credentiallineage.LinkStatusActive,
		ProvenanceKind:    credentiallineage.ProvenanceOperatorConfirmed,
		AccountSnapshot:   oldAccount,
		AccountIDSnapshot: oldAccountID,
		ProjectIDSnapshot: oldProject,
		ValidFromMS:       validFromMS,
		ValidUntilMS:      validUntilMS,
		CreatedAtMS:       1_000,
		UpdatedAtMS:       1_000,
	}
	saved, _, err := svc.store.CredentialLineage.UpsertLink(context.Background(), link)
	if err != nil {
		t.Fatalf("upsert lineage link %s -> %s: %v", oldAuthIndex, newAuthIndex, err)
	}
	return saved
}

func writeQuotaObservation(t *testing.T, svc *Service, entry WriteEntry) {
	t.Helper()
	if _, err := svc.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
		t.Fatalf("write quota observation for %s: %v", entry.Account.AuthIndex, err)
	}
}

func quotaTableRowCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	tables := []string{
		"account_quota_observations",
		"account_quota_windows",
		"account_quota_window_activations",
		"account_quota_cycles",
		"account_quota_snapshots",
	}
	counts := make(map[string]int, len(tables))
	for _, table := range tables {
		var count int
		if err := db.QueryRow(`select count(*) from ` + table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		counts[table] = count
	}
	return counts
}

func assertNoQuotaTableMutations(t *testing.T, db *sql.DB, before map[string]int) {
	t.Helper()
	after := quotaTableRowCounts(t, db)
	for table, want := range before {
		if after[table] != want {
			t.Fatalf("read-only query mutated %s row count: got %d, want %d", table, after[table], want)
		}
	}
}

func windowsByID(windows []Window) map[string]Window {
	result := make(map[string]Window, len(windows))
	for _, window := range windows {
		result[window.ProviderWindowID] = window
	}
	return result
}

func TestQueryLineageBridgesFreshlyUpgradedAccount(t *testing.T) {
	const nowMS = int64(200_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{
		AuthFileSnapshot:     "old-codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "old-idx",
		AccountSnapshot:      "user@example.com",
	}
	newAcc := AccountTarget{
		AuthFileSnapshot:     "new-codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "new-idx",
		AccountSnapshot:      "user@example.com",
	}
	canonicalKey := mustAccountKey(t, "codex", newAcc)

	// Fresh window (cycle end in future) and stale window (cycle end in past).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "old-obs-1",
			ObservedAtMS:        100_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     100_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(50_000)),
				CycleEndMS:       new(int64(300_000)),
				DurationSeconds:  new(int64(250)),
				UsedPercent:      new(float64(42)),
				PlanType:         "pro",
			},
			{
				ProviderWindowID: "five-hour",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     100_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(80_000)),
				CycleEndMS:       new(int64(150_000)),
				DurationSeconds:  new(int64(70)),
				UsedPercent:      new(float64(18)),
				PlanType:         "pro",
			},
		},
	})
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 0, 120_000)

	before := quotaTableRowCounts(t, svc.store.SQLDB())
	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-new", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	assertNoQuotaTableMutations(t, svc.store.SQLDB(), before)

	if len(resp.Items) != 1 || resp.Items[0].AccountKey != canonicalKey {
		t.Fatalf("unexpected query item = %#v, want canonicalKey=%q", resp.Items, canonicalKey)
	}
	got := windowsByID(resp.Items[0].Windows)
	if len(got) != 2 {
		t.Fatalf("got %d windows (%#v), want 2", len(got), resp.Items[0].Windows)
	}
	weekly := got["weekly"]
	if weekly.Stale || weekly.UsedPercent == nil || *weekly.UsedPercent != 42 || weekly.Availability != "active" || weekly.FirstSeenAtMS != 100_000 {
		t.Fatalf("unexpected bridged weekly window = %#v", weekly)
	}
	fiveHour := got["five-hour"]
	if !fiveHour.Stale || fiveHour.UsedPercent == nil || *fiveHour.UsedPercent != 18 || fiveHour.Availability != "active" {
		t.Fatalf("unexpected bridged five-hour window = %#v", fiveHour)
	}
}

func TestQueryLineageDualEraCanonicalWinsAndBridgesHistory(t *testing.T) {
	const nowMS = int64(350_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{
		AuthFileSnapshot:     "old-codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "old-dual",
		AccountSnapshot:      "dual@example.com",
	}
	newAcc := AccountTarget{
		AuthFileSnapshot:     "new-codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "new-dual",
		AccountSnapshot:      "dual@example.com",
	}
	oldKey := mustAccountKey(t, "codex", oldAcc)
	canonicalKey := mustAccountKey(t, "codex", newAcc)

	// Old node has:
	// - weekly: open cycle [100_000, 200_000) (strictly before canonical [200_000, 400_000))
	// - five-hour: closed cycle [120_000, 180_000) with no open cycle (window deactivated on old node)
	// - code-review-weekly: same cycle [200_000, 400_000) as canonical, plus previous [100_000, 200_000)
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "old-1",
			ObservedAtMS:        110_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID:      "weekly",
				WindowKind:            "weekly",
				WindowMode:            "fixed",
				ModelScopeKind:        "all",
				Source:                "api_query",
				ObservedAtMS:          110_000,
				BoundaryAccuracy:      "exact",
				CycleStartMS:          new(int64(100_000)),
				CycleEndMS:            new(int64(200_000)),
				DurationSeconds:       new(int64(100)),
				UsedPercent:           new(float64(99)),
				RemainingPercent:      new(float64(1)),
				UsedValue:             new(float64(990)),
				LimitValue:            new(float64(1000)),
				ResetCreditsAvailable: new(int64(9)),
				ResetCredits:          []ResetCredit{{ID: "old-credit", ExpiresAtMS: 500_000}},
				PlanType:              "plus",
			},
			{
				ProviderWindowID: "five-hour",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     110_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(120_000)),
				CycleEndMS:       new(int64(180_000)),
				DurationSeconds:  new(int64(60)),
				UsedPercent:      new(float64(88)),
				PlanType:         "plus",
			},
			{
				ProviderWindowID: "code-review-weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     110_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(100_000)),
				CycleEndMS:       new(int64(200_000)),
				DurationSeconds:  new(int64(100)),
				UsedPercent:      new(float64(77)),
				PlanType:         "plus",
			},
		},
	})
	// Advance old code-review-weekly to [200_000, 400_000) so its CurrentCycle equals canonical's CurrentCycle.
	// Also remove old five-hour so its last cycle is closed with no open cycle.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "old-2",
			ObservedAtMS:        210_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "delta",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "code-review-weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     210_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(200_000)),
			CycleEndMS:       new(int64(400_000)),
			DurationSeconds:  new(int64(200)),
			UsedPercent:      new(float64(66)),
			PlanType:         "plus",
		}},
		RemovedWindows: []RemovedWindowInput{{
			ProviderWindowID: "five-hour",
			WindowKind:       "five_hour",
			ModelScopeKind:   "all",
		}},
	})
	// Stray post-cutover poll on old node (outside ValidUntilMS = 220_000) must be excluded.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "old-stray",
			ObservedAtMS:        300_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "stray-window",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     300_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(280_000)),
			CycleEndMS:       new(int64(480_000)),
			DurationSeconds:  new(int64(200)),
			UsedPercent:      new(float64(55)),
		}},
	})

	// Canonical node has fresh readings for all three windows (no PreviousCycle on any of them yet).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "new-1",
			ObservedAtMS:        250_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID:      "weekly",
				WindowKind:            "weekly",
				WindowMode:            "fixed",
				ModelScopeKind:        "all",
				Source:                "api_query",
				ObservedAtMS:          250_000,
				BoundaryAccuracy:      "exact",
				CycleStartMS:          new(int64(200_000)),
				CycleEndMS:            new(int64(400_000)),
				DurationSeconds:       new(int64(200)),
				UsedPercent:           new(float64(12)),
				RemainingPercent:      new(float64(88)),
				UsedValue:             new(float64(120)),
				LimitValue:            new(float64(1000)),
				ResetCreditsAvailable: new(int64(1)),
				ResetCredits:          []ResetCredit{{ID: "new-credit", ExpiresAtMS: 600_000}},
				PlanType:              "pro",
			},
			{
				ProviderWindowID: "five-hour",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     250_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(240_000)),
				CycleEndMS:       new(int64(400_000)),
				DurationSeconds:  new(int64(160)),
				UsedPercent:      new(float64(5)),
				PlanType:         "pro",
			},
			{
				ProviderWindowID: "code-review-weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     250_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(200_000)),
				CycleEndMS:       new(int64(400_000)),
				DurationSeconds:  new(int64(200)),
				UsedPercent:      new(float64(7)),
				PlanType:         "pro",
			},
		},
	})

	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 100_000, 220_000)

	canonicalStates, err := svc.store.QuotaSnapshots.ListWindowStates(context.Background(), canonicalKey, "codex")
	if err != nil {
		t.Fatalf("list canonical states: %v", err)
	}
	canonStateIDByWindow := make(map[string]model.AccountQuotaWindowState, len(canonicalStates))
	for _, st := range canonicalStates {
		canonStateIDByWindow[st.ProviderWindowID] = st
	}
	oldStates, err := svc.store.QuotaSnapshots.ListWindowStates(context.Background(), oldKey, "codex")
	if err != nil {
		t.Fatalf("list old states: %v", err)
	}
	if len(oldStates) == 0 {
		t.Fatal("expected old states")
	}

	before := quotaTableRowCounts(t, svc.store.SQLDB())
	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-dual", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	assertNoQuotaTableMutations(t, svc.store.SQLDB(), before)

	got := windowsByID(resp.Items[0].Windows)
	if _, leaked := got["stray-window"]; leaked {
		t.Fatalf("post-cutover stray window leaked into canonical response: %#v", got["stray-window"])
	}

	weekly := got["weekly"]
	if weekly.UsedPercent == nil || *weekly.UsedPercent != 12 ||
		weekly.RemainingPercent == nil || *weekly.RemainingPercent != 88 ||
		weekly.UsedValue == nil || *weekly.UsedValue != 120 ||
		weekly.LimitValue == nil || *weekly.LimitValue != 1000 ||
		weekly.ResetCreditsAvailable == nil || *weekly.ResetCreditsAvailable != 1 ||
		len(weekly.ResetCredits) != 1 || weekly.ResetCredits[0].ID != "new-credit" ||
		weekly.PlanType != "pro" ||
		weekly.Availability != "active" ||
		weekly.LastSeenAtMS != 250_000 ||
		weekly.LogicalWindowID != canonStateIDByWindow["weekly"].ID ||
		weekly.ActivationGeneration != canonStateIDByWindow["weekly"].Generation ||
		weekly.FieldSources["quota"].ObservedAtMS != 250_000 {
		t.Fatalf("canonical live fields were overwritten on weekly: %#v", weekly)
	}
	if weekly.FirstSeenAtMS != 110_000 {
		t.Fatalf("weekly FirstSeenAtMS = %d, want bridged 110000", weekly.FirstSeenAtMS)
	}
	if weekly.PreviousCycle == nil ||
		weekly.PreviousCycle.ActualStartMS != 100_000 ||
		weekly.PreviousCycle.State != "closed" ||
		weekly.PreviousCycle.ActualEndMS == nil ||
		*weekly.PreviousCycle.ActualEndMS != 200_000 ||
		weekly.PreviousCycle.EndReason != "scheduled" ||
		!weekly.PreviousCycle.ForecastEligible {
		t.Fatalf("weekly PreviousCycle = %#v, want synthesized closed scheduled cycle [100000, 200000)", weekly.PreviousCycle)
	}

	fiveHour := got["five-hour"]
	if fiveHour.UsedPercent == nil || *fiveHour.UsedPercent != 5 || fiveHour.PlanType != "pro" || fiveHour.Availability != "active" {
		t.Fatalf("canonical live fields wrong on five-hour: %#v", fiveHour)
	}
	if fiveHour.FirstSeenAtMS != 110_000 {
		t.Fatalf("five-hour FirstSeenAtMS = %d, want 110000", fiveHour.FirstSeenAtMS)
	}
	if fiveHour.PreviousCycle == nil || fiveHour.PreviousCycle.ActualStartMS != 120_000 || fiveHour.PreviousCycle.EndReason != "window_removed" {
		t.Fatalf("five-hour PreviousCycle = %#v, want ancestor closed cycle starting at 120000", fiveHour.PreviousCycle)
	}

	review := got["code-review-weekly"]
	if review.CurrentCycle == nil || review.CurrentCycle.ActualStartMS != 200_000 {
		t.Fatalf("code-review-weekly CurrentCycle = %#v", review.CurrentCycle)
	}
	// Old CurrentCycle matches canonical's [200_000, 400_000), so it must fall through to old PreviousCycle [100_000, 200_000).
	if review.PreviousCycle == nil || review.PreviousCycle.ActualStartMS != 100_000 {
		t.Fatalf("code-review-weekly PreviousCycle = %#v, want ancestor previous cycle starting at 100000", review.PreviousCycle)
	}
}

func TestQueryLineagePreviousCycleBoundsAndCanonicalOwnership(t *testing.T) {
	const nowMS = int64(350_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{
		AuthFileSnapshot:     "old-bounds.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "old-bounds",
		AccountSnapshot:      "bounds@example.com",
	}
	newAcc := AccountTarget{
		AuthFileSnapshot:     "new-bounds.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "new-bounds",
		AccountSnapshot:      "bounds@example.com",
	}

	// Ancestor cycle starts at 250_000 (both >= canonical 200_000 and > ValidUntilMS 220_000).
	// Also test a window where canonical already owns PreviousCycle.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "ob-1",
			ObservedAtMS:        110_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     110_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(250_000)),
				CycleEndMS:       new(int64(450_000)),
				DurationSeconds:  new(int64(200)),
				UsedPercent:      new(float64(50)),
			},
			{
				ProviderWindowID: "five-hour",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     110_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(100_000)),
				CycleEndMS:       new(int64(150_000)),
				DurationSeconds:  new(int64(50)),
				UsedPercent:      new(float64(50)),
			},
		},
	})
	// Ancestor window whose cycle starts before ValidUntilMS but canonical's start is identical.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "nb-1",
			ObservedAtMS:        210_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     210_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(200_000)),
				CycleEndMS:       new(int64(400_000)),
				DurationSeconds:  new(int64(200)),
				UsedPercent:      new(float64(10)),
			},
			{
				ProviderWindowID: "five-hour",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     210_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(180_000)),
				CycleEndMS:       new(int64(220_000)),
				DurationSeconds:  new(int64(40)),
				UsedPercent:      new(float64(20)),
			},
		},
	})
	// Advance canonical five-hour so canonical owns its own PreviousCycle (180_000).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "nb-2",
			ObservedAtMS:        260_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour",
			WindowKind:       "five_hour",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     260_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(250_000)),
			CycleEndMS:       new(int64(400_000)),
			DurationSeconds:  new(int64(150)),
			UsedPercent:      new(float64(30)),
		}},
	})
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 0, 220_000)

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-bounds", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	got := windowsByID(resp.Items[0].Windows)
	if got["weekly"].PreviousCycle != nil {
		t.Fatalf("expected nil PreviousCycle when ancestor cycle starts after canonical/ValidUntilMS, got %#v", got["weekly"].PreviousCycle)
	}
	if got["five-hour"].PreviousCycle == nil || got["five-hour"].PreviousCycle.ActualStartMS != 180_000 {
		t.Fatalf("canonical PreviousCycle must win over ancestor cycle, got %#v", got["five-hour"].PreviousCycle)
	}
}

func TestQueryLineageNonResurrectionAfterCanonicalCompleteObservation(t *testing.T) {
	const nowMS = int64(300_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{
		AuthFileSnapshot:     "old-xai.json",
		AuthProviderSnapshot: "xai",
		AuthIndex:            "old-xai",
		AccountSnapshot:      "xai@example.com",
	}
	newAcc := AccountTarget{
		AuthFileSnapshot:     "new-xai.json",
		AuthProviderSnapshot: "xai",
		AuthIndex:            "new-xai",
		AccountSnapshot:      "xai@example.com",
	}

	// Old node has:
	// - removed-win on xai:quota-windows (observed 100_000, stray poll at 280_000 > ValidUntilMS 150_000)
	// - included-free-rolling-24h on xai:included-free (different scope, must NOT be suppressed)
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "xai-old-1",
			ObservedAtMS:        100_000,
			InventoryScopeKey:   "xai:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "removed-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     100_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(90_000)),
			CycleEndMS:       new(int64(250_000)),
			DurationSeconds:  new(int64(160)),
			UsedPercent:      new(float64(25)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "xai-old-stray",
			ObservedAtMS:        280_000,
			InventoryScopeKey:   "xai:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "removed-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     280_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(270_000)),
			CycleEndMS:       new(int64(500_000)),
			DurationSeconds:  new(int64(230)),
			UsedPercent:      new(float64(90)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source:              "response_body",
			SourceObservationID: "xai-old-free",
			ObservedAtMS:        100_000,
			InventoryScopeKey:   "xai:included-free",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "included-free-rolling-24h",
			WindowKind:       "rolling_24h",
			WindowMode:       "rolling",
			ModelScopeKind:   "all",
			Source:           "response_body",
			ObservedAtMS:     100_000,
			BoundaryAccuracy: "derived",
			DurationSeconds:  new(int64(86_400)),
			UsedPercent:      new(float64(15)),
		}},
	})

	// Canonical has a post-cutover complete observation on xai:quota-windows at 200_000 omitting removed-win.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "xai-new-1",
			ObservedAtMS:        200_000,
			InventoryScopeKey:   "xai:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "current-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     200_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(190_000)),
			CycleEndMS:       new(int64(400_000)),
			DurationSeconds:  new(int64(210)),
			UsedPercent:      new(float64(10)),
		}},
	})

	insertActiveLineageLink(t, svc, "xai", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 0, 150_000)

	// IncludeInactive=false: removed-win must NOT be returned; different-scope included-free-rolling-24h IS returned.
	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: false,
		Accounts:        []QueryAccount{{RowKey: "row-xai", Provider: "xai", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query active only: %v", err)
	}
	activeGot := windowsByID(resp.Items[0].Windows)
	if _, resurrected := activeGot["removed-win"]; resurrected {
		t.Fatalf("removed-win must not be resurrected when IncludeInactive=false: %#v", activeGot["removed-win"])
	}
	if _, ok := activeGot["current-win"]; !ok {
		t.Fatalf("missing current-win: %#v", activeGot)
	}
	if free, ok := activeGot["included-free-rolling-24h"]; !ok || free.Availability != "active" {
		t.Fatalf("other inventory scope window must remain active: %#v", activeGot)
	}

	// IncludeInactive=true: removed-win IS returned as inactive & stale, with bounded snapshot data (25%, not stray 90%).
	respIncl, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: true,
		Accounts:        []QueryAccount{{RowKey: "row-xai", Provider: "xai", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query include inactive: %v", err)
	}
	inclGot := windowsByID(respIncl.Items[0].Windows)
	removed, ok := inclGot["removed-win"]
	if !ok {
		t.Fatalf("expected removed-win when IncludeInactive=true, got %#v", inclGot)
	}
	if removed.Availability != "inactive" || !removed.Stale || removed.UsedPercent == nil || *removed.UsedPercent != 25 || removed.LastSeenAtMS != 100_000 {
		t.Fatalf("unexpected suppressed removed-win = %#v", removed)
	}
	if removed.CurrentCycle == nil || removed.CurrentCycle.State != "active" ||
		removed.CurrentCycle.ActualStartMS != 90_000 || removed.CurrentCycle.ActualEndMS != nil ||
		removed.CurrentCycle.ScheduledEndMS == nil || *removed.CurrentCycle.ScheduledEndMS != 250_000 {
		t.Fatalf("expected in-era cycle [90000, 250000) without stray post-cutoff cycle, got %#v", removed.CurrentCycle)
	}
}

func TestQueryLineageMultiHopRevokedAndIsolationAndPreMigration(t *testing.T) {
	const nowMS = int64(400_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	accA := AccountTarget{AuthFileSnapshot: "a.json", AuthProviderSnapshot: "antigravity", AuthIndex: "idx-a", AccountSnapshot: "chain@example.com"}
	accB := AccountTarget{AuthFileSnapshot: "b.json", AuthProviderSnapshot: "antigravity", AuthIndex: "idx-b", AccountSnapshot: "chain@example.com"}
	accC := AccountTarget{AuthFileSnapshot: "c.json", AuthProviderSnapshot: "antigravity", AuthIndex: "idx-c", AccountSnapshot: "chain@example.com"}
	accRevoked := AccountTarget{AuthFileSnapshot: "r.json", AuthProviderSnapshot: "antigravity", AuthIndex: "idx-revoked", AccountSnapshot: "chain@example.com"}

	// A (oldest) -> B (middle) -> C (canonical). Revoked link: rev -> C.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "antigravity",
		Account:  accA,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "a-1",
			ObservedAtMS:        100_000,
			InventoryScopeKey:   "antigravity:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "shared-win",
				WindowKind:       "quota",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     100_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(90_000)),
				CycleEndMS:       new(int64(190_000)),
				DurationSeconds:  new(int64(100)),
				UsedPercent:      new(float64(91)),
			},
			{
				ProviderWindowID: "a-only-win",
				WindowKind:       "quota",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     100_000,
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(90_000)),
				CycleEndMS:       new(int64(500_000)),
				DurationSeconds:  new(int64(410)),
				UsedPercent:      new(float64(11)),
			},
		},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "antigravity",
		Account:  accB,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "b-1",
			ObservedAtMS:        200_000,
			InventoryScopeKey:   "antigravity:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "shared-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     200_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(190_000)),
			CycleEndMS:       new(int64(500_000)),
			DurationSeconds:  new(int64(310)),
			UsedPercent:      new(float64(22)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "antigravity",
		Account:  accRevoked,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "r-1",
			ObservedAtMS:        250_000,
			InventoryScopeKey:   "antigravity:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "revoked-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     250_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(240_000)),
			CycleEndMS:       new(int64(500_000)),
			DurationSeconds:  new(int64(260)),
			UsedPercent:      new(float64(33)),
		}},
	})

	insertActiveLineageLink(t, svc, "antigravity", accA.AuthIndex, accA.AuthFileSnapshot, accB.AuthIndex, accB.AuthFileSnapshot, accA.AccountSnapshot, "", "", 0, 150_000)
	insertActiveLineageLink(t, svc, "antigravity", accB.AuthIndex, accB.AuthFileSnapshot, accC.AuthIndex, accC.AuthFileSnapshot, accB.AccountSnapshot, "", "", 0, 250_000)
	revokedLink := insertActiveLineageLink(t, svc, "antigravity", accRevoked.AuthIndex, accRevoked.AuthFileSnapshot, accC.AuthIndex, accC.AuthFileSnapshot, accRevoked.AccountSnapshot, "", "", 0, 260_000)
	if _, err := svc.store.CredentialLineage.RevokeLink(context.Background(), revokedLink.LineageKey, "operator-revoked", 270_000); err != nil {
		t.Fatalf("revoke link: %v", err)
	}

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-c", Provider: "antigravity", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query chain: %v", err)
	}
	got := windowsByID(resp.Items[0].Windows)
	if _, leaked := got["revoked-win"]; leaked {
		t.Fatalf("revoked lineage window must be ignored: %#v", got["revoked-win"])
	}
	// Hop 1 (B) owns shared-win readings; hop 2 (A) enriches FirstSeenAtMS and PreviousCycle.
	shared := got["shared-win"]
	if shared.UsedPercent == nil || *shared.UsedPercent != 22 || shared.LastSeenAtMS != 200_000 {
		t.Fatalf("hop 1 (B) must own shared-win over hop 2 (A): %#v", shared)
	}
	if shared.FirstSeenAtMS != 100_000 {
		t.Fatalf("shared-win FirstSeenAtMS = %d, want 100000 from hop 2 (A)", shared.FirstSeenAtMS)
	}
	if shared.PreviousCycle == nil || shared.PreviousCycle.ActualStartMS != 90_000 {
		t.Fatalf("shared-win PreviousCycle = %#v, want cycle from hop 2 (A) starting at 90000", shared.PreviousCycle)
	}
	if aOnly, ok := got["a-only-win"]; !ok || aOnly.UsedPercent == nil || *aOnly.UsedPercent != 11 {
		t.Fatalf("hop 2 (A) unique window missing or wrong: %#v", aOnly)
	}

	// Non-resurrection across hops: once canonical C has a complete observation omitting shared-win,
	// hop 1 suppresses shared-win and hop 2 must NOT resurrect it.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "antigravity",
		Account:  accC,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "c-complete",
			ObservedAtMS:        300_000,
			InventoryScopeKey:   "antigravity:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "c-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     300_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(290_000)),
			CycleEndMS:       new(int64(500_000)),
			DurationSeconds:  new(int64(210)),
			UsedPercent:      new(float64(1)),
		}},
	})
	respAfter, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-c", Provider: "antigravity", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query chain after complete observation: %v", err)
	}
	afterGot := windowsByID(respAfter.Items[0].Windows)
	if _, resurrected := afterGot["shared-win"]; resurrected {
		t.Fatalf("hop 2 must not resurrect shared-win suppressed by hop 1: %#v", afterGot["shared-win"])
	}
	if _, resurrected := afterGot["a-only-win"]; resurrected {
		t.Fatalf("a-only-win must be suppressed by canonical complete observation: %#v", afterGot["a-only-win"])
	}

	// Pre-migration DB missing upgrade_credential_lineage_links table works cleanly.
	preMigDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "premig.sqlite"))
	if err != nil {
		t.Fatalf("open premig db: %v", err)
	}
	t.Cleanup(func() { _ = preMigDB.Close() })
	if _, err := preMigDB.Exec(`drop table if exists upgrade_credential_lineage_links`); err != nil {
		t.Fatalf("drop lineage table: %v", err)
	}
	preMigSvc := New(store.New(preMigDB))
	preMigSvc.now = func() time.Time { return time.UnixMilli(nowMS) }
	writeQuotaObservation(t, preMigSvc, WriteEntry{
		Provider: "antigravity",
		Account:  accC,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "pm-1",
			ObservedAtMS:        300_000,
			InventoryScopeKey:   "antigravity:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "pm-win",
			WindowKind:       "quota",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     300_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(290_000)),
			CycleEndMS:       new(int64(500_000)),
			DurationSeconds:  new(int64(210)),
			UsedPercent:      new(float64(7)),
		}},
	})
	pmResp, err := preMigSvc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-pm", Provider: "antigravity", Account: accC}},
	})
	if err != nil || len(pmResp.Items) != 1 || len(pmResp.Items[0].Windows) != 1 {
		t.Fatalf("pre-migration query = %#v, err=%v", pmResp, err)
	}

	// Nil store.CredentialLineage stub works cleanly.
	nilLineageStore := &store.Store{QuotaSnapshots: preMigSvc.store.QuotaSnapshots}
	nilLineageSvc := New(nilLineageStore)
	nilLineageSvc.now = func() time.Time { return time.UnixMilli(nowMS) }
	nlResp, err := nilLineageSvc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-nl", Provider: "antigravity", Account: accC}},
	})
	if err != nil || len(nlResp.Items) != 1 || len(nlResp.Items[0].Windows) != 1 {
		t.Fatalf("nil CredentialLineage query = %#v, err=%v", nlResp, err)
	}
}

func TestQueryLineagePreservesCodexWorkspaceIsolationAndLegacyScopeNormalization(t *testing.T) {
	const nowMS = int64(300_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	// Insert orphaned :codex-account: row and point a lineage link toward an account whose
	// AccountKey would resolve to :codex-account: (only AccountIDSnapshot, no member snapshot).
	legacyWorkspaceKey := "usage-account-history:3:codex-account:636f646578:7773"
	if !strings.Contains(legacyWorkspaceKey, ":codex-account:") {
		t.Fatal("sanity check failed")
	}
	if _, err := svc.store.SQLDB().Exec(`insert into account_quota_windows (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, scope_fingerprint, inventory_scope_key,
		availability, generation, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms
	) values (?, 'codex', 'legacy-ws-win', 'weekly', 'fixed', 'all', ?, 'codex:rate-limits', 'active', 1, 100000, 120000, 100000, 120000)`,
		legacyWorkspaceKey, quotasnapshotrepo.ScopeFingerprint("all", "", nil),
	); err != nil {
		t.Fatalf("insert legacy workspace window: %v", err)
	}
	if _, err := svc.store.SQLDB().Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, source, observed_at_ms, boundary_accuracy,
		cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms
	) values (?, 'codex', 'legacy-ws-win', 'weekly', 'fixed', 'all', 'api_query', 120000, 'exact', 100000, 400000, 300, 75, 120000)`,
		legacyWorkspaceKey,
	); err != nil {
		t.Fatalf("insert legacy workspace snapshot: %v", err)
	}

	// Normal member-scoped codex old/new pair: old has legacy un-scoped Spark window, new has scoped Spark window.
	oldMember := AccountTarget{
		AuthFileSnapshot:      "old-spark.json",
		AuthProviderSnapshot:  "codex",
		AuthIndex:             "old-spark",
		AccountSnapshot:       "spark@example.com",
		AuthAccountIDSnapshot: "ws-1",
	}
	newMember := AccountTarget{
		AuthFileSnapshot:      "new-spark.json",
		AuthProviderSnapshot:  "codex",
		AuthIndex:             "new-spark",
		AccountSnapshot:       "spark@example.com",
		AuthAccountIDSnapshot: "ws-1",
	}
	oldMemberKey := mustAccountKey(t, "codex", oldMember)
	// Insert a legacy raw 'all'-scoped Spark snapshot directly so it represents pre-scoped data.
	if _, err := svc.store.SQLDB().Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, source, observed_at_ms, boundary_accuracy,
		cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms
	) values (?, 'codex', 'gpt-5.3-codex-spark-weekly', 'weekly', 'fixed', 'all', 'api_query', 110000, 'exact', 100000, 400000, 300, 80, 110000)`,
		oldMemberKey,
	); err != nil {
		t.Fatalf("insert legacy spark snapshot: %v", err)
	}
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newMember,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "spark-new",
			ObservedAtMS:        200_000,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "gpt-5.3-codex-spark-weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     200_000,
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(180_000)),
			CycleEndMS:       new(int64(400_000)),
			DurationSeconds:  new(int64(220)),
			UsedPercent:      new(float64(12)),
		}},
	})

	insertActiveLineageLink(t, svc, "codex", oldMember.AuthIndex, oldMember.AuthFileSnapshot, newMember.AuthIndex, newMember.AuthFileSnapshot, oldMember.AccountSnapshot, oldMember.AuthAccountIDSnapshot, "", 0, 150_000)
	insertActiveLineageLink(t, svc, "codex", "ws-only-old", "ws-only.json", newMember.AuthIndex, newMember.AuthFileSnapshot, "", "ws-1", "", 0, 150_000)

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: true,
		Accounts:        []QueryAccount{{RowKey: "row-spark", Provider: "codex", Account: newMember}},
	})
	if err != nil {
		t.Fatalf("query spark: %v", err)
	}
	if len(resp.Items[0].Windows) != 1 {
		t.Fatalf("expected exactly 1 normalized Spark window without legacy :codex-account: leak, got %#v", resp.Items[0].Windows)
	}
	win := resp.Items[0].Windows[0]
	if win.UsedPercent == nil || *win.UsedPercent != 12 {
		t.Fatalf("canonical Spark window must win, got %#v", win)
	}
}

func TestQueryLineageCandidateRankingBoundedBeforeLimit(t *testing.T) {
	const nowMS = int64(400_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{AuthFileSnapshot: "old-rank.json", AuthProviderSnapshot: "codex", AuthIndex: "old-rank", AccountSnapshot: "rank@example.com"}
	newAcc := AccountTarget{AuthFileSnapshot: "new-rank.json", AuthProviderSnapshot: "codex", AuthIndex: "new-rank", AccountSnapshot: "rank@example.com"}

	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "rank-in-era", ObservedAtMS: 100_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(80_000)), CycleEndMS: new(int64(190_000)), DurationSeconds: new(int64(110)),
			UsedPercent: new(float64(23)),
		}},
	})
	for i := 1; i <= 10; i++ {
		ts := int64(200_000 + i*1_000)
		writeQuotaObservation(t, svc, WriteEntry{
			Provider: "codex",
			Account:  oldAcc,
			Observation: &ObservationInput{
				Source: "api_query", SourceObservationID: "rank-post-" + string(rune('a'+i-1)), ObservedAtMS: ts,
				InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: ts, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(190_000)), CycleEndMS: new(int64(600_000)), DurationSeconds: new(int64(410)),
				UsedPercent: new(float64(float64(70 + i))),
			}},
		})
	}
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 50_000, 150_000)

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-rank", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	got := windowsByID(resp.Items[0].Windows)
	weekly, ok := got["weekly"]
	if !ok {
		t.Fatalf("expected in-era weekly snapshot to survive 10 post-cutoff polls, got %#v", got)
	}
	if weekly.UsedPercent == nil || *weekly.UsedPercent != 23 || weekly.LastSeenAtMS != 100_000 {
		t.Fatalf("unexpected weekly window = %#v, want 23%% at 100000", weekly)
	}
	// Preserve the in-era cycle [80_000, 190_000) without leaking the post-cutoff rollover cycle starting at 190_000.
	if weekly.CurrentCycle == nil || weekly.CurrentCycle.State != "active" ||
		weekly.CurrentCycle.ActualStartMS != 80_000 || weekly.CurrentCycle.ActualEndMS != nil ||
		weekly.CurrentCycle.ScheduledEndMS == nil || *weekly.CurrentCycle.ScheduledEndMS != 190_000 {
		t.Fatalf("expected in-era cycle [80000, 190000) without post-cutoff cycle, got %#v", weekly.CurrentCycle)
	}
}

func TestQueryLineagePreCutoffPollsAndEraOverlapSemantics(t *testing.T) {
	const nowMS = int64(350_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	// Case B (freshly upgraded): window first seen at 90_000 (< ValidFromMS 100_000),
	// cycle [80_000, 400_000) started before ValidFromMS, bounded poll at 120_000.
	oldFresh := AccountTarget{AuthFileSnapshot: "old-fresh.json", AuthProviderSnapshot: "codex", AuthIndex: "old-fresh", AccountSnapshot: "fresh@example.com"}
	newFresh := AccountTarget{AuthFileSnapshot: "new-fresh.json", AuthProviderSnapshot: "codex", AuthIndex: "new-fresh", AccountSnapshot: "fresh@example.com"}
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldFresh,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "of-1", ObservedAtMS: 90_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 90_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(80_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(320)),
			UsedPercent: new(float64(15)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldFresh,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "of-2", ObservedAtMS: 120_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 120_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(80_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(320)),
			UsedPercent: new(float64(35)),
		}},
	})
	insertActiveLineageLink(t, svc, "codex", oldFresh.AuthIndex, oldFresh.AuthFileSnapshot, newFresh.AuthIndex, newFresh.AuthFileSnapshot, oldFresh.AccountSnapshot, "", "", 100_000, 200_000)

	freshResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-fresh", Provider: "codex", Account: newFresh}},
	})
	if err != nil {
		t.Fatalf("query fresh: %v", err)
	}
	freshWeekly := windowsByID(freshResp.Items[0].Windows)["weekly"]
	if freshWeekly.FirstSeenAtMS != 90_000 {
		t.Fatalf("Case B FirstSeenAtMS = %d, want pre-ValidFromMS 90000", freshWeekly.FirstSeenAtMS)
	}
	if freshWeekly.CurrentCycle == nil || freshWeekly.CurrentCycle.ActualStartMS != 80_000 {
		t.Fatalf("Case B CurrentCycle = %#v, want overlapping cycle starting at 80000", freshWeekly.CurrentCycle)
	}

	// Case A (dual-era): ancestor cycle [80_000, 220_000) and FirstSeenAtMS=90_000 both precede ValidFromMS=100_000.
	// Also verify closed cycle ending strictly before ValidFromMS (ended 95_000) and open cycle with
	// ScheduledEndMS < ValidFromMS (ended 95_000, no bounded snapshot, LastSeenAtMS < ValidFromMS) are rejected.
	oldDual := AccountTarget{AuthFileSnapshot: "old-ov.json", AuthProviderSnapshot: "codex", AuthIndex: "old-ov", AccountSnapshot: "ov@example.com"}
	newDual := AccountTarget{AuthFileSnapshot: "new-ov.json", AuthProviderSnapshot: "codex", AuthIndex: "new-ov", AccountSnapshot: "ov@example.com"}
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldDual,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ov-1", ObservedAtMS: 90_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 90_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(80_000)), CycleEndMS: new(int64(220_000)), DurationSeconds: new(int64(140)),
				UsedPercent: new(float64(40)),
			},
			{
				ProviderWindowID: "predate-open", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 90_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(95_000)), DurationSeconds: new(int64(45)),
				UsedPercent: new(float64(10)),
			},
			{
				ProviderWindowID: "predate-closed", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 90_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(95_000)), DurationSeconds: new(int64(45)),
				UsedPercent: new(float64(10)),
			},
		},
	})
	// Close predate-closed strictly before ValidFromMS (at 95_000) and give weekly an in-era poll at 120_000.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldDual,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ov-close", ObservedAtMS: 95_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "predate-closed", WindowKind: "five_hour", ModelScopeKind: "all"}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldDual,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ov-2", ObservedAtMS: 120_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 120_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(80_000)), CycleEndMS: new(int64(220_000)), DurationSeconds: new(int64(140)),
			UsedPercent: new(float64(60)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newDual,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "nv-1", ObservedAtMS: 250_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(220_000)), CycleEndMS: new(int64(420_000)), DurationSeconds: new(int64(200)),
				UsedPercent: new(float64(5)),
			},
			{
				ProviderWindowID: "predate-open", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(240_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(160)),
				UsedPercent: new(float64(5)),
			},
			{
				ProviderWindowID: "predate-closed", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(240_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(160)),
				UsedPercent: new(float64(5)),
			},
		},
	})
	insertActiveLineageLink(t, svc, "codex", oldDual.AuthIndex, oldDual.AuthFileSnapshot, newDual.AuthIndex, newDual.AuthFileSnapshot, oldDual.AccountSnapshot, "", "", 100_000, 200_000)

	dualResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-dual-ov", Provider: "codex", Account: newDual}},
	})
	if err != nil {
		t.Fatalf("query dual overlap: %v", err)
	}
	dualGot := windowsByID(dualResp.Items[0].Windows)
	dw := dualGot["weekly"]
	if dw.FirstSeenAtMS != 90_000 {
		t.Fatalf("Case A FirstSeenAtMS = %d, want pre-ValidFromMS 90000", dw.FirstSeenAtMS)
	}
	if dw.PreviousCycle == nil || dw.PreviousCycle.ActualStartMS != 80_000 ||
		dw.PreviousCycle.State != "closed" || dw.PreviousCycle.ActualEndMS == nil || *dw.PreviousCycle.ActualEndMS != 220_000 {
		t.Fatalf("Case A PreviousCycle = %#v, want synthesized closed [80000, 220000)", dw.PreviousCycle)
	}
	if po := dualGot["predate-open"]; po.PreviousCycle != nil || po.FirstSeenAtMS != 250_000 {
		t.Fatalf("predate-open must not bridge pre-era cycle or FirstSeenAtMS: %#v", po)
	}
	if pc := dualGot["predate-closed"]; pc.PreviousCycle != nil || pc.FirstSeenAtMS != 250_000 {
		t.Fatalf("predate-closed must not bridge pre-era cycle or FirstSeenAtMS: %#v", pc)
	}
}

func TestQueryLineageSynthesizesPreviousCycleEnforcesModeAndBarrier(t *testing.T) {
	const nowMS = int64(400_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{AuthFileSnapshot: "old-syn.json", AuthProviderSnapshot: "codex", AuthIndex: "old-syn", AccountSnapshot: "syn@example.com"}
	newAcc := AccountTarget{AuthFileSnapshot: "new-syn.json", AuthProviderSnapshot: "codex", AuthIndex: "new-syn", AccountSnapshot: "syn@example.com"}
	oldKey := mustAccountKey(t, "codex", oldAcc)

	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "syn-1", ObservedAtMS: 110_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			// Scheduled synthesis: [100_000, 200_000) vs canonical start 200_000.
			{
				ProviderWindowID: "win-scheduled", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(200_000)), DurationSeconds: new(int64(100)),
				UsedPercent: new(float64(30)),
			},
			// Early reset synthesis: [100_000, 300_000) vs canonical start 200_000.
			{
				ProviderWindowID: "win-reset", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(300_000)), DurationSeconds: new(int64(200)),
				UsedPercent: new(float64(40)),
			},
			// No ScheduledEndMS on active cycle: falls through to older closed cycle.
			{
				ProviderWindowID: "win-no-end", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(150_000)), DurationSeconds: new(int64(50)),
				UsedPercent: new(float64(20)),
			},
			// Mismatched WindowMode (rolling ancestor vs fixed canonical).
			{
				ProviderWindowID: "win-mode", WindowKind: "rolling_24h", WindowMode: "rolling", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "derived",
				DurationSeconds: new(int64(86_400)), UsedPercent: new(float64(10)),
			},
			// mode_changed barrier blocks older closed cycle.
			{
				ProviderWindowID: "win-barrier", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(150_000)), DurationSeconds: new(int64(50)),
				UsedPercent: new(float64(25)),
			},
			// Ineligible newer closed cycle (>= canonicalStart & > ValidUntilMS) must not hide eligible older cycle.
			{
				ProviderWindowID: "win-skip-newer", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(160_000)), DurationSeconds: new(int64(60)),
				UsedPercent: new(float64(35)),
			},
		},
	})
	// Close win-no-end's first cycle and open a second cycle, then clear scheduled_end_ms on the active
	// cycle so projection must fall through to the closed [100_000, 150_000) cycle instead of emitting null-end.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "syn-2", ObservedAtMS: 155_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "win-no-end", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 155_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(150_000)), CycleEndMS: new(int64(190_000)), DurationSeconds: new(int64(40)),
			UsedPercent: new(float64(5)),
		}},
		RemovedWindows: []RemovedWindowInput{
			{ProviderWindowID: "win-barrier", WindowKind: "weekly", ModelScopeKind: "all"},
		},
	})
	// Add a newer ineligible closed cycle on win-skip-newer (starts at 240_000 > ValidUntilMS 220_000) and remove it.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "syn-3", ObservedAtMS: 250_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "win-skip-newer", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(240_000)), CycleEndMS: new(int64(350_000)), DurationSeconds: new(int64(110)),
			UsedPercent: new(float64(80)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "syn-4", ObservedAtMS: 260_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{
			{ProviderWindowID: "win-skip-newer", WindowKind: "weekly", ModelScopeKind: "all"},
		},
	})

	// Insert a mode_changed barrier cycle at [160_000, 170_000) on win-barrier's active generation.
	oldStates, err := svc.store.QuotaSnapshots.ListWindowStates(context.Background(), oldKey, "codex")
	if err != nil {
		t.Fatalf("list old states: %v", err)
	}
	var barrierActivationID, noEndActivationID int64
	for _, st := range oldStates {
		if st.ProviderWindowID == "win-barrier" {
			barrierActivationID = st.ActivationID
		}
		if st.ProviderWindowID == "win-no-end" {
			noEndActivationID = st.ActivationID
		}
	}
	if barrierActivationID <= 0 || noEndActivationID <= 0 {
		t.Fatalf("missing activations barrier=%d noEnd=%d", barrierActivationID, noEndActivationID)
	}
	if _, err := svc.store.SQLDB().Exec(`update account_quota_cycles set scheduled_end_ms = null where activation_id = ? and state = 'active'`, noEndActivationID); err != nil {
		t.Fatalf("clear scheduled_end_ms on win-no-end active cycle: %v", err)
	}
	if _, err := svc.store.SQLDB().Exec(`insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
		created_at_ms, updated_at_ms
	) values (?, 'barrier-1', 'closed', 160000, 170000, 160000, 170000, 10, 'exact', 'mode_changed', 170000, 170000)`, barrierActivationID); err != nil {
		t.Fatalf("insert mode_changed barrier: %v", err)
	}

	// Keep win-mode as rolling on ancestor with a closed cycle so the WindowMode check is exercised directly.
	if _, err := svc.store.SQLDB().Exec(`update account_quota_windows set window_mode='rolling' where account_key=? and provider_window_id='win-mode'`, oldKey); err != nil {
		t.Fatalf("set win-mode rolling: %v", err)
	}
	var modeActivationID int64
	for _, st := range oldStates {
		if st.ProviderWindowID == "win-mode" {
			modeActivationID = st.ActivationID
		}
	}
	if _, err := svc.store.SQLDB().Exec(`insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
		created_at_ms, updated_at_ms
	) values (?, 'mode-mismatch-cycle', 'closed', 100000, 150000, 100000, 150000, 50, 'exact', 'scheduled', 150000, 150000)`, modeActivationID); err != nil {
		t.Fatalf("insert mode mismatch cycle: %v", err)
	}

	// Canonical windows starting at 200_000 (win-skip-newer starts at 230_000).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "syn-new", ObservedAtMS: 270_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{ProviderWindowID: "win-scheduled", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(200_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(200)), UsedPercent: new(float64(1))},
			{ProviderWindowID: "win-reset", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(200_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(200)), UsedPercent: new(float64(2))},
			{ProviderWindowID: "win-no-end", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(200_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(200)), UsedPercent: new(float64(3))},
			{ProviderWindowID: "win-mode", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(200_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(200)), UsedPercent: new(float64(4))},
			{ProviderWindowID: "win-barrier", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(200_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(200)), UsedPercent: new(float64(5))},
			{ProviderWindowID: "win-skip-newer", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 270_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(230_000)), CycleEndMS: new(int64(400_000)), DurationSeconds: new(int64(170)), UsedPercent: new(float64(6))},
		},
	})
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 100_000, 220_000)

	// Snapshot ancestor open cycle state before querying to prove read-only behavior.
	var openCyclesBefore int
	if err := svc.store.SQLDB().QueryRow(`select count(*) from account_quota_cycles where state='active' and actual_end_ms is null`).Scan(&openCyclesBefore); err != nil {
		t.Fatalf("count open cycles: %v", err)
	}

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-syn", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query syn: %v", err)
	}
	var openCyclesAfter int
	if err := svc.store.SQLDB().QueryRow(`select count(*) from account_quota_cycles where state='active' and actual_end_ms is null`).Scan(&openCyclesAfter); err != nil {
		t.Fatalf("count open cycles after: %v", err)
	}
	if openCyclesAfter != openCyclesBefore {
		t.Fatalf("read-only query mutated active cycle count: got %d, want %d", openCyclesAfter, openCyclesBefore)
	}

	got := windowsByID(resp.Items[0].Windows)
	ws := got["win-scheduled"].PreviousCycle
	if ws == nil || ws.State != "closed" || ws.ActualStartMS != 100_000 || ws.ActualEndMS == nil || *ws.ActualEndMS != 200_000 || ws.EndReason != "scheduled" || !ws.ForecastEligible {
		t.Fatalf("win-scheduled PreviousCycle = %#v, want closed scheduled [100000, 200000) forecastEligible=true", ws)
	}
	wr := got["win-reset"].PreviousCycle
	if wr == nil || wr.State != "closed" || wr.ActualStartMS != 100_000 || wr.ActualEndMS == nil || *wr.ActualEndMS != 200_000 || wr.EndReason != "provider_reset" || wr.ForecastEligible {
		t.Fatalf("win-reset PreviousCycle = %#v, want closed provider_reset [100000, 200000) forecastEligible=false", wr)
	}
	wn := got["win-no-end"].PreviousCycle
	if wn == nil || wn.State != "closed" || wn.ActualStartMS != 100_000 || wn.ActualEndMS == nil || *wn.ActualEndMS != 150_000 || wn.EndReason != "scheduled" {
		t.Fatalf("win-no-end PreviousCycle = %#v, want fallthrough closed cycle [100000, 150000)", wn)
	}
	if wm := got["win-mode"].PreviousCycle; wm != nil {
		t.Fatalf("mismatched WindowMode must block PreviousCycle bridging, got %#v", wm)
	}
	if wb := got["win-barrier"].PreviousCycle; wb != nil {
		t.Fatalf("mode_changed barrier must block older closed cycle, got %#v", wb)
	}
	wskip := got["win-skip-newer"].PreviousCycle
	if wskip == nil || wskip.ActualStartMS != 100_000 || wskip.State != "closed" {
		t.Fatalf("win-skip-newer PreviousCycle = %#v, want eligible older closed cycle starting at 100000", wskip)
	}
}

func TestQueryLineageMultiHopWatermarksPostCutoffDeactivationAndSelectionClamp(t *testing.T) {
	const nowMS = int64(350_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	accA := AccountTarget{AuthFileSnapshot: "mh-a.json", AuthProviderSnapshot: "xai", AuthIndex: "mh-a", AccountSnapshot: "mh@example.com"}
	accB := AccountTarget{AuthFileSnapshot: "mh-b.json", AuthProviderSnapshot: "xai", AuthIndex: "mh-b", AccountSnapshot: "mh@example.com"}
	accC := AccountTarget{AuthFileSnapshot: "mh-c.json", AuthProviderSnapshot: "xai", AuthIndex: "mh-c", AccountSnapshot: "mh@example.com"}
	keyB := mustAccountKey(t, "xai", accB)

	// A (era [0, 90_000]): has w-suppressed-by-b and w-deactivated-in-b (both on xai:quota-windows).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accA,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-a-1", ObservedAtMS: 80_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "w-suppressed-by-b", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 80_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(70_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(430)),
				UsedPercent: new(float64(11)),
			},
			{
				ProviderWindowID: "w-deactivated-in-b", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 80_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(70_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(430)),
				UsedPercent: new(float64(12)),
			},
		},
	})

	// B (era [100_000, 200_000]):
	// - w-post-deact: observed in-era at 120_000, then deactivated post-cutoff at 250_000 -> must stay ACTIVE!
	// - w-clamp: poll 1 at 110_000 (fresh, higher rank, 20%), poll 2 at 150_000 (stale, 75%),
	//   stray post-cutoff poll 3 at 260_000 (99%) -> selectionWatermarkMS must clamp to 150_000 and pick 75%!
	// - complete observation at 180_000 omitting w-suppressed-by-b (C has not polled yet!).
	// - w-deactivated-in-b: last_seen_at_ms=95_000 (< ValidFromMS 100_000), deactivated_at_ms=170_000 (in-era!),
	//   so zero bounded snapshots exist, yet B must block A from resurrecting w-deactivated-in-b.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-pre", ObservedAtMS: 95_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "w-deactivated-in-b", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 95_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)),
			UsedPercent: new(float64(22)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-1", ObservedAtMS: 110_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "w-clamp", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(400)),
				UsedPercent: new(float64(20)),
			},
			{
				ProviderWindowID: "w-post-deact", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 110_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(400)),
				UsedPercent: new(float64(44)),
			},
		},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-2", ObservedAtMS: 150_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "w-clamp", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 150_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(120_000)), CycleEndMS: new(int64(160_000)), DurationSeconds: new(int64(40)),
			UsedPercent: new(float64(75)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-deact-in-era", ObservedAtMS: 170_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "w-deactivated-in-b", WindowKind: "quota", ModelScopeKind: "all"}},
	})
	// Complete observation at 180_000 includes w-post-deact and w-clamp (so neither goes pending_absent),
	// omitting w-suppressed-by-b so A's w-suppressed-by-b is suppressed by B's watermark!
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-complete", ObservedAtMS: 180_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "complete",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "w-post-deact", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 180_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(100_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(400)),
				UsedPercent: new(float64(48)),
			},
			{
				ProviderWindowID: "w-clamp", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: 180_000, BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(120_000)), CycleEndMS: new(int64(160_000)), DurationSeconds: new(int64(40)),
				UsedPercent: new(float64(75)),
			},
		},
	})
	// Post-cutoff deactivation of w-post-deact at 250_000 (> B.ValidUntilMS 200_000).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-post-deact", ObservedAtMS: 250_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "w-post-deact", WindowKind: "quota", ModelScopeKind: "all"}},
	})
	// Post-cutoff stray poll on w-clamp at 260_000 pushes LastSeenAtMS past B.ValidUntilMS 200_000.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accB,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "mh-b-post-clamp", ObservedAtMS: 260_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "w-clamp", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 260_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(250_000)), CycleEndMS: new(int64(600_000)), DurationSeconds: new(int64(350)),
			UsedPercent: new(float64(99)),
		}},
	})
	// Confirm B's w-post-deact is inactive in SQLite with DeactivatedAtMS = 250_000.
	bStates, err := svc.store.QuotaSnapshots.ListWindowStates(context.Background(), keyB, "xai")
	if err != nil {
		t.Fatalf("list B states: %v", err)
	}
	foundPostDeact := false
	for _, st := range bStates {
		if st.ProviderWindowID == "w-post-deact" {
			foundPostDeact = st.Availability == "inactive" && st.DeactivatedAtMS != nil && *st.DeactivatedAtMS == 250_000
		}
	}
	if !foundPostDeact {
		t.Fatalf("expected w-post-deact inactive at 250000 in B states, got %#v", bStates)
	}

	insertActiveLineageLink(t, svc, "xai", accA.AuthIndex, accA.AuthFileSnapshot, accB.AuthIndex, accB.AuthFileSnapshot, accA.AccountSnapshot, "", "", 0, 90_000)
	insertActiveLineageLink(t, svc, "xai", accB.AuthIndex, accB.AuthFileSnapshot, accC.AuthIndex, accC.AuthFileSnapshot, accB.AccountSnapshot, "", "", 100_000, 200_000)

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: false,
		Accounts:        []QueryAccount{{RowKey: "row-mh-c", Provider: "xai", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query C (active only): %v", err)
	}
	got := windowsByID(resp.Items[0].Windows)
	if _, resurrected := got["w-suppressed-by-b"]; resurrected {
		t.Fatalf("B's in-era complete watermark must suppress A's w-suppressed-by-b even before C polls: %#v", got["w-suppressed-by-b"])
	}
	if _, resurrected := got["w-deactivated-in-b"]; resurrected {
		t.Fatalf("B's in-era deactivation must prevent A from resurrecting w-deactivated-in-b: %#v", got["w-deactivated-in-b"])
	}
	postDeact, ok := got["w-post-deact"]
	if !ok || postDeact.Availability != "active" || postDeact.DeactivatedAtMS != nil || postDeact.UsedPercent == nil || *postDeact.UsedPercent != 48 {
		t.Fatalf("post-cutoff deactivation must not suppress valid in-era B snapshot: %#v", postDeact)
	}
	clamp, ok := got["w-clamp"]
	if !ok || clamp.UsedPercent == nil || *clamp.UsedPercent != 75 || clamp.LastSeenAtMS != 180_000 {
		t.Fatalf("clamped selectionWatermarkMS must pick latest in-era poll (75%% at 180000), got %#v", clamp)
	}

	// With IncludeInactive=true, A's w-suppressed-by-b appears as inactive & stale (not active).
	respIncl, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: true,
		Accounts:        []QueryAccount{{RowKey: "row-mh-c", Provider: "xai", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query C (include inactive): %v", err)
	}
	inclGot := windowsByID(respIncl.Items[0].Windows)
	if sup, ok := inclGot["w-suppressed-by-b"]; !ok || sup.Availability != "inactive" || !sup.Stale {
		t.Fatalf("expected w-suppressed-by-b as inactive & stale when IncludeInactive=true, got %#v", sup)
	}
	if _, resurrected := inclGot["w-deactivated-in-b"]; resurrected {
		t.Fatalf("w-deactivated-in-b has no bounded snapshot on B and must not resurrect from A: %#v", inclGot["w-deactivated-in-b"])
	}

	// Zero-window intermediate hop B with an in-era complete observation must still suppress A's window.
	emptyA := AccountTarget{AuthFileSnapshot: "ea.json", AuthProviderSnapshot: "xai", AuthIndex: "ea", AccountSnapshot: "ea@example.com"}
	emptyB := AccountTarget{AuthFileSnapshot: "eb.json", AuthProviderSnapshot: "xai", AuthIndex: "eb", AccountSnapshot: "ea@example.com"}
	emptyC := AccountTarget{AuthFileSnapshot: "ec.json", AuthProviderSnapshot: "xai", AuthIndex: "ec", AccountSnapshot: "ea@example.com"}
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  emptyA,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ea-1", ObservedAtMS: 80_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "ea-win", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 80_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(70_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(430)),
			UsedPercent: new(float64(9)),
		}},
	})
	emptyBKey := mustAccountKey(t, "xai", emptyB)
	if err := svc.store.QuotaSnapshots.InsertObservationWrites(context.Background(), []model.AccountQuotaObservationWrite{{
		Observation: model.AccountQuotaObservation{
			ObservationHash: "eb-empty-complete", AccountKey: emptyBKey, Provider: "xai",
			Source: "api_query", SourceObservationID: "eb-empty-complete",
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "complete",
			ObservedAtMS: 180_000, WindowCount: 0, CreatedAtMS: 180_000,
		},
	}}); err != nil {
		t.Fatalf("insert empty complete observation on B: %v", err)
	}
	insertActiveLineageLink(t, svc, "xai", emptyA.AuthIndex, emptyA.AuthFileSnapshot, emptyB.AuthIndex, emptyB.AuthFileSnapshot, emptyA.AccountSnapshot, "", "", 0, 90_000)
	insertActiveLineageLink(t, svc, "xai", emptyB.AuthIndex, emptyB.AuthFileSnapshot, emptyC.AuthIndex, emptyC.AuthFileSnapshot, emptyB.AccountSnapshot, "", "", 100_000, 200_000)

	emptyResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: false,
		Accounts:        []QueryAccount{{RowKey: "row-ec", Provider: "xai", Account: emptyC}},
	})
	if err != nil {
		t.Fatalf("query empty C: %v", err)
	}
	if _, resurrected := windowsByID(emptyResp.Items[0].Windows)["ea-win"]; resurrected {
		t.Fatalf("zero-window intermediate complete observation on B must suppress A's ea-win: %#v", emptyResp.Items[0].Windows)
	}
}

func TestQueryLineageEraCutoffLifecycleSelection(t *testing.T) {
	const nowMS = int64(350_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	grandOld := AccountTarget{AuthFileSnapshot: "ec-grand.json", AuthProviderSnapshot: "codex", AuthIndex: "ec-grand", AccountSnapshot: "ec@example.com"}
	oldAcc := AccountTarget{AuthFileSnapshot: "ec-old.json", AuthProviderSnapshot: "codex", AuthIndex: "ec-old", AccountSnapshot: "ec@example.com"}
	newAcc := AccountTarget{AuthFileSnapshot: "ec-new.json", AuthProviderSnapshot: "codex", AuthIndex: "ec-new", AccountSnapshot: "ec@example.com"}

	// Deeper ancestor holds w-in-era-deact-reactivated so we verify old's in-era deactivation blocks resurrection.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  grandOld,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-g-1", ObservedAtMS: 80_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "w-in-era-deact-reactivated", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 80_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(70_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(430)),
			UsedPercent: new(float64(9)),
		}},
	})

	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-o-1", ObservedAtMS: 100_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{
			{ProviderWindowID: "w-in-era-deact-reactivated", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(11))},
			{ProviderWindowID: "w-post-rollover", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(170_000)), DurationSeconds: new(int64(120)), UsedPercent: new(float64(22))},
			{ProviderWindowID: "w-post-deact-cycle", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(33))},
			{ProviderWindowID: "w-post-pending-absent", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(44))},
			{ProviderWindowID: "w-in-era-pending-post-deact", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 100_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(55))},
		},
	})
	// In-era deactivation of w-in-era-deact-reactivated at 160k.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-o-deact", ObservedAtMS: 160_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "w-in-era-deact-reactivated", WindowKind: "weekly", ModelScopeKind: "all"}},
	})
	// In-era complete omission at 180k puts w-in-era-pending-post-deact into pending_absent (missing_since_ms = 180k).
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-o-c180", ObservedAtMS: 180_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "complete",
		},
		Windows: []WindowInput{
			{ProviderWindowID: "w-post-rollover", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 180_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(170_000)), DurationSeconds: new(int64(120)), UsedPercent: new(float64(23))},
			{ProviderWindowID: "w-post-deact-cycle", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 180_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(34))},
			{ProviderWindowID: "w-post-pending-absent", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 180_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(45))},
		},
	})
	// Explicitly remove one window after the cutoff, without confirming other absences.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-o-c220", ObservedAtMS: 220_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "w-post-deact-cycle", WindowKind: "weekly", ModelScopeKind: "all"}},
	})
	// The 250k observation confirms the pending removal effective at 180k.
	// It also reactivates one window and rolls another over with backdated starts at 180k.
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ec-o-post250", ObservedAtMS: 250_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "complete",
		},
		Windows: []WindowInput{
			{ProviderWindowID: "w-in-era-deact-reactivated", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(180_000)), CycleEndMS: new(int64(580_000)), DurationSeconds: new(int64(400)), UsedPercent: new(float64(2))},
			{ProviderWindowID: "w-post-rollover", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 250_000, BoundaryAccuracy: "exact", CycleStartMS: new(int64(180_000)), CycleEndMS: new(int64(580_000)), DurationSeconds: new(int64(400)), UsedPercent: new(float64(3))},
		},
	})

	insertActiveLineageLink(t, svc, "codex", grandOld.AuthIndex, grandOld.AuthFileSnapshot, oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, grandOld.AccountSnapshot, "", "", 0, 90_000)
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", 100_000, 200_000)

	countsBefore := quotaTableRowCounts(t, svc.store.SQLDB())
	activeResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: false,
		Accounts:        []QueryAccount{{RowKey: "row-ec-active", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query active: %v", err)
	}
	got := windowsByID(activeResp.Items[0].Windows)
	if _, exposed := got["w-in-era-deact-reactivated"]; exposed {
		t.Fatalf("in-era deactivation followed by post-cutoff reactivation must stay hidden when IncludeInactive=false: %#v", got["w-in-era-deact-reactivated"])
	}
	roll, ok := got["w-post-rollover"]
	if !ok || roll.Availability != "active" || !roll.Stale || roll.CurrentCycle == nil ||
		roll.CurrentCycle.State != "active" || roll.CurrentCycle.ActualStartMS != 50_000 ||
		roll.CurrentCycle.ScheduledEndMS == nil || *roll.CurrentCycle.ScheduledEndMS != 170_000 ||
		roll.CurrentCycle.ActualEndMS != nil || roll.CurrentCycle.EndReason != "" || roll.PreviousCycle != nil {
		t.Fatalf("w-post-rollover = %#v, want only the in-era cycle [50000, 170000) with stale usage and no confirmed closure", roll)
	}
	postDeact, ok := got["w-post-deact-cycle"]
	if !ok || postDeact.Availability != "active" || postDeact.DeactivatedAtMS != nil || postDeact.Stale ||
		postDeact.CurrentCycle == nil || postDeact.CurrentCycle.State != "active" ||
		postDeact.CurrentCycle.ActualStartMS != 90_000 || postDeact.CurrentCycle.ActualEndMS != nil {
		t.Fatalf("w-post-deact-cycle = %#v, want active with non-nil in-era CurrentCycle", postDeact)
	}
	postPending, ok := got["w-post-pending-absent"]
	if !ok || postPending.Availability != "active" || postPending.MissingSinceMS != nil || postPending.Stale ||
		postPending.CurrentCycle == nil || postPending.CurrentCycle.State != "active" {
		t.Fatalf("w-post-pending-absent = %#v, want active with nil MissingSinceMS and Stale=false", postPending)
	}
	inEraPending, ok := got["w-in-era-pending-post-deact"]
	if !ok || inEraPending.Availability != "pending_absent" || inEraPending.MissingSinceMS == nil || *inEraPending.MissingSinceMS != 180_000 ||
		inEraPending.DeactivatedAtMS != nil || !inEraPending.Stale || inEraPending.CurrentCycle == nil ||
		inEraPending.CurrentCycle.ActualStartMS != 90_000 || inEraPending.CurrentCycle.ActualEndMS != nil || inEraPending.PreviousCycle != nil {
		t.Fatalf("w-in-era-pending-post-deact = %#v, want pending_absent at 180000 with Stale=true and in-era CurrentCycle", inEraPending)
	}

	inclResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: true,
		Accounts:        []QueryAccount{{RowKey: "row-ec-incl", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query include inactive: %v", err)
	}
	react := windowsByID(inclResp.Items[0].Windows)["w-in-era-deact-reactivated"]
	if react.Availability != "inactive" || react.ActivationGeneration != 1 || react.DeactivatedAtMS == nil || *react.DeactivatedAtMS != 160_000 || !react.Stale {
		t.Fatalf("w-in-era-deact-reactivated (IncludeInactive=true) = %#v, want gen=1 inactive at 160000 (not resurrected from grandOld or reactivated gen=2)", react)
	}
	assertNoQuotaTableMutations(t, svc.store.SQLDB(), countsBefore)
}

func TestQueryLineageRejectsOverlappingClosedAncestorCycle(t *testing.T) {
	const (
		base  = int64(1_000_000)
		hour  = int64(3_600_000)
		nowMS = base + 6*hour
	)
	svc := newQuotaSnapshotTestService(t, nowMS)

	oldAcc := AccountTarget{AuthFileSnapshot: "ovc-old.json", AuthProviderSnapshot: "codex", AuthIndex: "ovc-old", AccountSnapshot: "ovc@example.com"}
	newAcc := AccountTarget{AuthFileSnapshot: "ovc-new.json", AuthProviderSnapshot: "codex", AuthIndex: "ovc-new", AccountSnapshot: "ovc@example.com"}

	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ovc-1", ObservedAtMS: base + 10_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: base + 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(base), CycleEndMS: new(base + hour), DurationSeconds: new(int64(3600)),
			UsedPercent: new(float64(15)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ovc-2", ObservedAtMS: base + hour + 10_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: base + hour + 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(base + hour), CycleEndMS: new(base + 5*hour), DurationSeconds: new(int64(4 * 3600)),
			UsedPercent: new(float64(45)),
		}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  oldAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ovc-3", ObservedAtMS: base + 5*hour,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "delta",
		},
		RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "weekly", WindowKind: "weekly", ModelScopeKind: "all"}},
	})
	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "codex",
		Account:  newAcc,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "ovc-new-1", ObservedAtMS: base + 3*hour + 10_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: base + 3*hour + 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(base + 3*hour), CycleEndMS: new(base + 7*hour), DurationSeconds: new(int64(4 * 3600)),
			UsedPercent: new(float64(5)),
		}},
	})
	insertActiveLineageLink(t, svc, "codex", oldAcc.AuthIndex, oldAcc.AuthFileSnapshot, newAcc.AuthIndex, newAcc.AuthFileSnapshot, oldAcc.AccountSnapshot, "", "", base, base+6*hour)

	resp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:    nowMS,
		Accounts: []QueryAccount{{RowKey: "row-ovc", Provider: "codex", Account: newAcc}},
	})
	if err != nil {
		t.Fatalf("query ovc: %v", err)
	}
	prev := windowsByID(resp.Items[0].Windows)["weekly"].PreviousCycle
	if prev == nil || prev.ActualStartMS != base || prev.ActualEndMS == nil || *prev.ActualEndMS != base+hour {
		t.Fatalf("PreviousCycle = %#v, want non-overlapping older cycle [%d, %d)", prev, base, base+hour)
	}

	// Direct guard checks for closed ancestor CurrentCycle and PreviousCycle in memory.
	canonicalCurrent := &model.AccountQuotaCycle{ActualStartMS: base + 3*hour, ProviderCycleKey: "new-key"}
	overlappingEnd := base + 5*hour
	overlapping := &model.AccountQuotaCycle{
		ActualStartMS:    base + hour,
		ActualEndMS:      &overlappingEnd,
		ProviderCycleKey: "old-overlap",
		State:            "closed",
		EndReason:        "window_removed",
	}
	anc := credentiallineage.ScopeLocator{ValidFromMS: new(base), ValidUntilMS: new(base + 6*hour)}
	ancState := model.AccountQuotaWindowState{CurrentCycle: overlapping, PreviousCycle: overlapping, LastSeenAtMS: base + 5*hour}
	if got := projectAncestorCurrentAsPreviousCycle(canonicalCurrent, ancState, true, anc); got != nil {
		t.Fatalf("projectAncestorCurrentAsPreviousCycle must reject overlapping closed cycle, got %#v", got)
	}
	if isEligibleAncestorClosedPreviousCycle(canonicalCurrent, overlapping, ancState, true, anc) {
		t.Fatalf("isEligibleAncestorClosedPreviousCycle must reject overlapping closed cycle")
	}
}

func TestQueryLineageMultiHopUpgradeVerifiedSuppressedByIncompleteBound(t *testing.T) {
	const nowMS = int64(300_000)
	svc := newQuotaSnapshotTestService(t, nowMS)

	accA := AccountTarget{AuthFileSnapshot: "uv-a.json", AuthProviderSnapshot: "xai", AuthIndex: "uv-a", AccountSnapshot: "uv@example.com"}
	accB := AccountTarget{AuthFileSnapshot: "uv-b.json", AuthProviderSnapshot: "xai", AuthIndex: "uv-b", AccountSnapshot: "uv@example.com"}
	accC := AccountTarget{AuthFileSnapshot: "uv-c.json", AuthProviderSnapshot: "xai", AuthIndex: "uv-c", AccountSnapshot: "uv@example.com"}

	writeQuotaObservation(t, svc, WriteEntry{
		Provider: "xai",
		Account:  accA,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "uv-a-1", ObservedAtMS: 80_000,
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "W", WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: "all",
			Source: "api_query", ObservedAtMS: 80_000, BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(70_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(430)),
			UsedPercent: new(float64(25)),
		}},
	})
	keyB := mustAccountKey(t, "xai", accB)
	if err := svc.store.QuotaSnapshots.InsertObservationWrites(context.Background(), []model.AccountQuotaObservationWrite{{
		Observation: model.AccountQuotaObservation{
			ObservationHash: "uv-b-complete-180k", AccountKey: keyB, Provider: "xai",
			Source: "api_query", SourceObservationID: "uv-b-complete-180k",
			InventoryScopeKey: "xai:quota-windows", InventoryMode: "complete",
			ObservedAtMS: 180_000, WindowCount: 0, CreatedAtMS: 180_000,
		},
	}}); err != nil {
		t.Fatalf("insert complete observation on B: %v", err)
	}

	// A -> B is unbounded upgrade_verified; B -> C is operator_confirmed [100_000, 200_000].
	if _, _, err := svc.store.CredentialLineage.UpsertLink(context.Background(), credentiallineage.LineageLink{
		Provider:        "xai",
		OldAuthIndex:    accA.AuthIndex,
		NewAuthIndex:    accB.AuthIndex,
		OldFileName:     accA.AuthFileSnapshot,
		NewFileName:     accB.AuthFileSnapshot,
		CredentialKind:  credentiallineage.CredentialKindOAuthFile,
		Status:          credentiallineage.LinkStatusActive,
		ProvenanceKind:  credentiallineage.ProvenanceUpgradeVerified,
		AccountSnapshot: accA.AccountSnapshot,
		CreatedAtMS:     1_000,
		UpdatedAtMS:     1_000,
	}); err != nil {
		t.Fatalf("upsert A->B upgrade_verified link: %v", err)
	}
	insertActiveLineageLink(t, svc, "xai", accB.AuthIndex, accB.AuthFileSnapshot, accC.AuthIndex, accC.AuthFileSnapshot, accB.AccountSnapshot, "", "", 100_000, 200_000)

	countsBefore := quotaTableRowCounts(t, svc.store.SQLDB())
	activeResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: false,
		Accounts:        []QueryAccount{{RowKey: "row-uv-active", Provider: "xai", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query C (active only): %v", err)
	}
	if _, exists := windowsByID(activeResp.Items[0].Windows)["W"]; exists {
		t.Fatalf("B complete poll at 180k (< A ValidUntilMS 200k) must suppress A's W at 80k: %#v", activeResp.Items[0].Windows)
	}

	inclResp, err := svc.Query(context.Background(), QueryRequest{
		NowMS:           nowMS,
		IncludeInactive: true,
		Accounts:        []QueryAccount{{RowKey: "row-uv-incl", Provider: "xai", Account: accC}},
	})
	if err != nil {
		t.Fatalf("query C (include inactive): %v", err)
	}
	w, ok := windowsByID(inclResp.Items[0].Windows)["W"]
	if !ok || w.Availability != "inactive" || !w.Stale {
		t.Fatalf("expected W as inactive & stale when IncludeInactive=true, got %#v", w)
	}
	assertNoQuotaTableMutations(t, svc.store.SQLDB(), countsBefore)
}
