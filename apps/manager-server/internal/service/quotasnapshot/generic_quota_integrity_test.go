package quotasnapshot

import (
	"context"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func queryQuotaWindowLifecycleState(
	t *testing.T,
	svc *Service,
	accountKey, provider, scopeKey, providerWindowID string,
) (availability string, absenceCount int, lastSeenAtMS int64, missingSinceMS *int64, deactivatedAtMS *int64) {
	t.Helper()
	var missing, deactivated *int64
	err := svc.store.SQLDB().QueryRow(`select availability, absence_count, last_seen_at_ms, missing_since_ms, deactivated_at_ms
		from account_quota_windows
		where account_key = ? and provider = ? and inventory_scope_key = ? and provider_window_id = ?`,
		accountKey, provider, scopeKey, providerWindowID,
	).Scan(&availability, &absenceCount, &lastSeenAtMS, &missing, &deactivated)
	if err != nil {
		t.Fatalf("query window lifecycle state (%s/%s/%s): %v", provider, scopeKey, providerWindowID, err)
	}
	return availability, absenceCount, lastSeenAtMS, missing, deactivated
}

func countObservationsForScope(t *testing.T, svc *Service, accountKey, provider, scopeKey string) (count int, maxObservedAtMS int64) {
	t.Helper()
	var maxObs *int64
	err := svc.store.SQLDB().QueryRow(`select count(*), max(observed_at_ms)
		from account_quota_observations
		where account_key = ? and provider = ? and inventory_scope_key = ?`,
		accountKey, provider, scopeKey,
	).Scan(&count, &maxObs)
	if err != nil {
		t.Fatalf("count observations: %v", err)
	}
	if maxObs != nil {
		maxObservedAtMS = *maxObs
	}
	return count, maxObservedAtMS
}

func TestGenericQuotaIntegrity_E01_EmptyCompleteFromOldWebSkipsWithoutDeactivating(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+600_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-main.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-1",
		AccountSnapshot:      "user@example.com",
	}
	scopeKey := "generic-plugin:plugin-a"
	rem60 := 60.0
	used40 := 40.0

	res1, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-1",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "obs-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:Chat:weekly",
				WindowLabel:      "Weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "family",
				ModelScopeKey:    "Chat",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &used40,
				RemainingPercent: &rem60,
				PlanType:         "free",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("initial write failed: %v", err)
	}
	accountKey := res1.Items[0].AccountKey
	if res1.Items[0].InsertedCount != 1 {
		t.Fatalf("initial inserted_count = %d, want 1", res1.Items[0].InsertedCount)
	}

	// Simulate old Web sending two advancing empty "complete" observations (subscription-only).
	for i, ts := range []int64{baseMS + 60_000, baseMS + 120_000} {
		res, err := svc.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-1",
				Provider: "acme-ai",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: "obs-empty-" + string(rune('1'+i)),
					ObservedAtMS:        ts,
					InventoryScopeKey:   scopeKey,
					InventoryMode:       "complete",
				},
				Windows: nil,
			}},
		})
		if err != nil {
			t.Fatalf("empty complete #%d failed: %v", i+1, err)
		}
		if len(res.Items) != 1 || res.Items[0].RowKey != "row-1" || res.Items[0].AccountKey != accountKey || res.Items[0].Provider != "acme-ai" || res.Items[0].InsertedCount != 0 {
			t.Fatalf("empty complete #%d response = %+v", i+1, res)
		}
	}

	availability, absenceCount, lastSeenAtMS, missingSinceMS, deactivatedAtMS := queryQuotaWindowLifecycleState(
		t, svc, accountKey, "acme-ai", scopeKey, "generic:bucket:Chat:weekly",
	)
	if availability != "active" || absenceCount != 0 || lastSeenAtMS != baseMS || missingSinceMS != nil || deactivatedAtMS != nil {
		t.Fatalf("weekly window mutated by empty generic complete: availability=%s absence=%d lastSeen=%d missing=%v deactivated=%v",
			availability, absenceCount, lastSeenAtMS, missingSinceMS, deactivatedAtMS)
	}

	obsCount, maxObsMS := countObservationsForScope(t, svc, accountKey, "acme-ai", scopeKey)
	if obsCount != 1 || maxObsMS != baseMS {
		t.Fatalf("observation history mutated by skipped empty generic complete: count=%d maxObsMS=%d, want count=1 maxObsMS=%d",
			obsCount, maxObsMS, baseMS)
	}
}

func TestGenericQuotaIntegrity_E02_NonEmptyCompleteFromOldWebDowngradesToPartial(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+600_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-two.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-2",
		AccountSnapshot:      "two@example.com",
	}
	scopeKey := "generic-plugin:plugin-a"
	rem40, used60 := 40.0, 60.0
	rem70, used30 := 70.0, 30.0
	rem0, used100 := 0.0, 100.0

	res1, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-2",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "obs-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{
				{
					ProviderWindowID: "generic:bucket:Chat:5h",
					WindowKind:       "five_hour",
					WindowMode:       "unknown",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Chat",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &used60,
					RemainingPercent: &rem40,
				},
				{
					ProviderWindowID: "generic:bucket:Chat:weekly",
					WindowKind:       "weekly",
					WindowMode:       "unknown",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Chat",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &used30,
					RemainingPercent: &rem70,
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("seed write failed: %v", err)
	}
	accountKey := res1.Items[0].AccountKey

	// Two advancing unattested "complete" writes returning only 5h must NOT mark weekly pending_absent or inactive.
	for i, ts := range []int64{baseMS + 60_000, baseMS + 120_000} {
		_, err := svc.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-2",
				Provider: "acme-ai",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: "obs-only-5h-" + string(rune('1'+i)),
					ObservedAtMS:        ts,
					InventoryScopeKey:   scopeKey,
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "generic:bucket:Chat:5h",
					WindowKind:       "five_hour",
					WindowMode:       "unknown",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Chat",
					Source:           "api_query",
					ObservedAtMS:     ts,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &used100,
					RemainingPercent: &rem0,
				}},
			}},
		})
		if err != nil {
			t.Fatalf("partial-like complete #%d failed: %v", i+1, err)
		}
	}

	// Verify persisted inventory_mode was downgraded to partial.
	var storedMode string
	if err := svc.store.SQLDB().QueryRow(`select inventory_mode from account_quota_observations
		where account_key = ? and provider = ? and inventory_scope_key = ? and observed_at_ms = ?`,
		accountKey, "acme-ai", scopeKey, baseMS+120_000,
	).Scan(&storedMode); err != nil {
		t.Fatalf("query stored observation mode: %v", err)
	}
	if storedMode != "partial" {
		t.Fatalf("stored inventory_mode = %q, want partial", storedMode)
	}

	// Weekly must remain active with original lastSeenAtMS and zero absences.
	availability, absenceCount, lastSeenAtMS, missingSinceMS, deactivatedAtMS := queryQuotaWindowLifecycleState(
		t, svc, accountKey, "acme-ai", scopeKey, "generic:bucket:Chat:weekly",
	)
	if availability != "active" || absenceCount != 0 || lastSeenAtMS != baseMS || missingSinceMS != nil || deactivatedAtMS != nil {
		t.Fatalf("weekly window unexpectedly affected: availability=%s absence=%d lastSeen=%d missing=%v deactivated=%v",
			availability, absenceCount, lastSeenAtMS, missingSinceMS, deactivatedAtMS)
	}

	// 5h must have been updated to the latest observation timestamp and 0% remaining.
	avail5h, _, lastSeen5h, _, _ := queryQuotaWindowLifecycleState(
		t, svc, accountKey, "acme-ai", scopeKey, "generic:bucket:Chat:5h",
	)
	if avail5h != "active" || lastSeen5h != baseMS+120_000 {
		t.Fatalf("5h window not updated: availability=%s lastSeen=%d", avail5h, lastSeen5h)
	}
}

func TestGenericQuotaIntegrity_E04_EmptyPartialStillRejected(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+60_000)
	ctx := context.Background()

	_, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-empty-partial",
			Provider: "acme-ai",
			Account: AccountTarget{
				AuthFileSnapshot:     "acme.json",
				AuthProviderSnapshot: "acme-ai",
				AuthIndex:            "auth-1",
			},
			Observation: &ObservationInput{
				Source:              "api_query",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   "generic-plugin:plugin-a",
				InventoryMode:       "partial",
			},
			Windows: nil,
		}},
	})
	if err == nil {
		t.Fatal("expected empty partial observation to be rejected")
	}
}

func TestGenericQuotaIntegrity_E05_E09_MixedBatchSkipPositionsAndB01(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+60_000)
	ctx := context.Background()

	rem30, used70 := 30.0, 70.0
	rem0, used100 := 0.0, 100.0
	rem100, used0 := 100.0, 0.0

	// B01: 4 rows: [0]=empty complete (first), [1]=1 window, [2]=empty complete (middle), [3]=2 windows,
	// plus [4]=empty complete (last).
	res, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{
			{
				RowKey:   "row-x",
				Provider: "acme-ai",
				Account: AccountTarget{
					AuthFileSnapshot: "x.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "auth-x",
				},
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "b01-x", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
				Windows: nil,
			},
			{
				RowKey:   "row-y",
				Provider: "acme-ai",
				Account: AccountTarget{
					AuthFileSnapshot: "y.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "auth-y",
				},
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "b01-y", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "generic:bucket:Chat:weekly",
					WindowKind:       "weekly", WindowMode: "unknown",
					ModelScopeKind:   "family", ModelScopeKey: "Chat",
					Source:           "api_query", ObservedAtMS: baseMS, BoundaryAccuracy: "unknown",
					UsedPercent:      &used70, RemainingPercent: &rem30,
				}},
			},
			{
				RowKey:   "row-z",
				Provider: "acme-ai",
				Account: AccountTarget{
					AuthFileSnapshot: "z.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "auth-z",
				},
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "b01-z", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
				Windows: nil,
			},
			{
				RowKey:   "row-u",
				Provider: "acme-ai",
				Account: AccountTarget{
					AuthFileSnapshot: "u.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "auth-u",
				},
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "b01-u", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
				Windows: []WindowInput{
					{
						ProviderWindowID: "generic:bucket:Chat:5h",
						WindowKind:       "five_hour", WindowMode: "unknown",
						ModelScopeKind:   "family", ModelScopeKey: "Chat",
						Source:           "api_query", ObservedAtMS: baseMS, BoundaryAccuracy: "unknown",
						UsedPercent:      &used100, RemainingPercent: &rem0,
					},
					{
						ProviderWindowID: "generic:bucket:Chat:weekly",
						WindowKind:       "weekly", WindowMode: "unknown",
						ModelScopeKind:   "family", ModelScopeKey: "Chat",
						Source:           "api_query", ObservedAtMS: baseMS, BoundaryAccuracy: "unknown",
						UsedPercent:      &used0, RemainingPercent: &rem100,
					},
				},
			},
			{
				RowKey:   "row-end",
				Provider: "acme-ai",
				Account: AccountTarget{
					AuthFileSnapshot: "end.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "auth-end",
				},
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "b01-end", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
				Windows: nil,
			},
		},
	})
	if err != nil {
		t.Fatalf("mixed batch failed: %v", err)
	}

	wantRows := []struct {
		rowKey   string
		inserted int
	}{
		{"row-x", 0},
		{"row-y", 1},
		{"row-z", 0},
		{"row-u", 2},
		{"row-end", 0},
	}
	if len(res.Items) != len(wantRows) {
		t.Fatalf("items len = %d, want %d", len(res.Items), len(wantRows))
	}
	for i, want := range wantRows {
		got := res.Items[i]
		if got.RowKey != want.rowKey || got.InsertedCount != want.inserted || got.Provider != "acme-ai" || got.AccountKey == "" {
			t.Fatalf("items[%d] = %+v, want row_key=%s inserted_count=%d", i, got, want.rowKey, want.inserted)
		}
	}

	// Only 2 observations (row-y and row-u) should have been persisted.
	var totalObs int
	if err := svc.store.SQLDB().QueryRow(`select count(*) from account_quota_observations`).Scan(&totalObs); err != nil {
		t.Fatalf("count observations: %v", err)
	}
	if totalObs != 2 {
		t.Fatalf("persisted observation count = %d, want 2", totalObs)
	}
}

func TestGenericQuotaIntegrity_E08_AllSkippedBatchAvoidsDBWrites(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+60_000)
	ctx := context.Background()

	res, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{
			{
				RowKey:   "skip-1",
				Provider: "acme-ai",
				Account:  AccountTarget{AuthFileSnapshot: "a.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "a1"},
				Observation: &ObservationInput{
					Source: "api_query", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
				},
			},
			{
				RowKey:   "skip-2",
				Provider: "acme-ai",
				Account:  AccountTarget{AuthFileSnapshot: "b.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "b1"},
				Observation: &ObservationInput{
					Source: "api_query", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-b", InventoryMode: "complete",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("all-skipped batch failed: %v", err)
	}
	if len(res.Items) != 2 || res.Items[0].InsertedCount != 0 || res.Items[1].InsertedCount != 0 {
		t.Fatalf("all-skipped response = %+v", res)
	}
	var totalObs int
	if err := svc.store.SQLDB().QueryRow(`select count(*) from account_quota_observations`).Scan(&totalObs); err != nil {
		t.Fatalf("count observations: %v", err)
	}
	if totalObs != 0 {
		t.Fatalf("persisted observation count = %d, want 0", totalObs)
	}
}

func TestGenericQuotaIntegrity_E10_E11_E12_E13_E14_ContractsAndIsolation(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+600_000)
	ctx := context.Background()

	// E10: removed_windows on empty generic complete MUST still fail validation.
	if _, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "invalid-removed",
			Provider: "acme-ai",
			Account:  AccountTarget{AuthFileSnapshot: "a.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "a1"},
			Observation: &ObservationInput{
				Source: "api_query", ObservedAtMS: baseMS,
				InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "complete",
			},
			RemovedWindows: []RemovedWindowInput{{ProviderWindowID: "generic:bucket:Chat:5h"}},
		}},
	}); err == nil {
		t.Fatal("expected removed_windows with complete mode to be rejected")
	}

	// E11: Trusted native provider (codex) complete with 2 absences still deactivates normally.
	codexAccount := AccountTarget{
		AuthFileSnapshot: "codex.json", AuthProviderSnapshot: "codex", AuthIndex: "c1",
	}
	used20 := 20.0
	resCodex, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "codex-1",
			Provider: "codex",
			Account:  codexAccount,
			Observation: &ObservationInput{
				Source: "api_query", SourceObservationID: "c-obs-1", ObservedAtMS: baseMS,
				InventoryScopeKey: "codex:rate-limits", InventoryMode: "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "unknown",
				ModelScopeKind: "all", Source: "api_query", ObservedAtMS: baseMS,
				BoundaryAccuracy: "unknown", UsedPercent: &used20,
			}},
		}},
	})
	if err != nil {
		t.Fatalf("native seed failed: %v", err)
	}
	codexKey := resCodex.Items[0].AccountKey
	for i, ts := range []int64{baseMS + 60_000, baseMS + 120_000} {
		if _, err := svc.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "codex-1",
				Provider: "codex",
				Account:  codexAccount,
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "c-empty-" + string(rune('1'+i)), ObservedAtMS: ts,
					InventoryScopeKey: "codex:rate-limits", InventoryMode: "complete",
				},
			}},
		}); err != nil {
			t.Fatalf("native complete #%d failed: %v", i+1, err)
		}
	}
	avail, absCount, _, _, deact := queryQuotaWindowLifecycleState(t, svc, codexKey, "codex", "codex:rate-limits", "weekly")
	if avail != "inactive" || absCount != 2 || deact == nil {
		t.Fatalf("native complete deactivation regressed: avail=%s abs=%d deact=%v", avail, absCount, deact)
	}

	// E12 + E14: Explicit delta removal works on generic-plugin:plugin-a without touching generic-plugin:plugin-b.
	acmeAccount := AccountTarget{
		AuthFileSnapshot: "acme-delta.json", AuthProviderSnapshot: "acme-ai", AuthIndex: "ad1",
	}
	rem50, used50 := 50.0, 50.0
	resDeltaSeed, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{
			{
				RowKey: "delta-a", Provider: "acme-ai", Account: acmeAccount,
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "da-1", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "partial",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "generic:bucket:Chat:5h", WindowKind: "five_hour", WindowMode: "unknown",
					ModelScopeKind: "family", ModelScopeKey: "Chat", Source: "api_query", ObservedAtMS: baseMS,
					BoundaryAccuracy: "unknown", UsedPercent: &used50, RemainingPercent: &rem50,
				}},
			},
			{
				RowKey: "delta-b", Provider: "acme-ai", Account: acmeAccount,
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "db-1", ObservedAtMS: baseMS,
					InventoryScopeKey: "generic-plugin:plugin-b", InventoryMode: "partial",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "generic:bucket:Chat:weekly", WindowKind: "weekly", WindowMode: "unknown",
					ModelScopeKind: "family", ModelScopeKey: "Chat", Source: "api_query", ObservedAtMS: baseMS,
					BoundaryAccuracy: "unknown", UsedPercent: &used50, RemainingPercent: &rem50,
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("delta seed failed: %v", err)
	}
	acmeKey := resDeltaSeed.Items[0].AccountKey
	if _, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey: "delta-a", Provider: "acme-ai", Account: acmeAccount,
			Observation: &ObservationInput{
				Source: "api_query", SourceObservationID: "da-remove", ObservedAtMS: baseMS + 60_000,
				InventoryScopeKey: "generic-plugin:plugin-a", InventoryMode: "delta",
			},
			RemovedWindows: []RemovedWindowInput{{
				ProviderWindowID: "generic:bucket:Chat:5h",
				ModelScopeKind:   "family",
				ModelScopeKey:    "Chat",
			}},
		}},
	}); err != nil {
		t.Fatalf("explicit delta removal failed: %v", err)
	}
	availA, _, _, _, deactA := queryQuotaWindowLifecycleState(t, svc, acmeKey, "acme-ai", "generic-plugin:plugin-a", "generic:bucket:Chat:5h")
	availB, absB, lastSeenB, _, deactB := queryQuotaWindowLifecycleState(t, svc, acmeKey, "acme-ai", "generic-plugin:plugin-b", "generic:bucket:Chat:weekly")
	if availA != "inactive" || deactA == nil {
		t.Fatalf("explicit delta removal did not deactivate plugin-a window: avail=%s deact=%v", availA, deactA)
	}
	if availB != "active" || absB != 0 || lastSeenB != baseMS || deactB != nil {
		t.Fatalf("scope isolation violated for plugin-b: avail=%s abs=%d lastSeen=%d deact=%v", availB, absB, lastSeenB, deactB)
	}

	// E13: Replay of identical partial observation deduplicates cleanly, and out-of-order older observation does not overwrite newer state.
	rem80, used20b := 80.0, 20.0
	rem10, used90 := 10.0, 90.0
	replayEntry := WriteEntry{
		RowKey: "replay-b", Provider: "acme-ai", Account: acmeAccount,
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "db-2", ObservedAtMS: baseMS + 120_000,
			InventoryScopeKey: "generic-plugin:plugin-b", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "generic:bucket:Chat:weekly", WindowKind: "weekly", WindowMode: "unknown",
			ModelScopeKind: "family", ModelScopeKey: "Chat", Source: "api_query", ObservedAtMS: baseMS + 120_000,
			BoundaryAccuracy: "unknown", UsedPercent: &used20b, RemainingPercent: &rem80,
		}},
	}
	resReplay1, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{replayEntry}})
	if err != nil || resReplay1.Items[0].InsertedCount != 1 {
		t.Fatalf("first partial write failed: res=%+v err=%v", resReplay1, err)
	}
	resReplay2, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{replayEntry}})
	if err != nil || resReplay2.Items[0].InsertedCount != 0 {
		t.Fatalf("duplicate replay should insert 0: res=%+v err=%v", resReplay2, err)
	}
	// Out-of-order older observation must not regress watermark or last_seen_at_ms.
	if _, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey: "replay-b-old", Provider: "acme-ai", Account: acmeAccount,
			Observation: &ObservationInput{
				Source: "api_query", SourceObservationID: "db-old", ObservedAtMS: baseMS + 30_000,
				InventoryScopeKey: "generic-plugin:plugin-b", InventoryMode: "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:Chat:weekly", WindowKind: "weekly", WindowMode: "unknown",
				ModelScopeKind: "family", ModelScopeKey: "Chat", Source: "api_query", ObservedAtMS: baseMS + 30_000,
				BoundaryAccuracy: "unknown", UsedPercent: &used90, RemainingPercent: &rem10,
			}},
		}},
	}); err != nil {
		t.Fatalf("out-of-order write failed: %v", err)
	}
	_, _, lastSeenAfterOld, _, _ := queryQuotaWindowLifecycleState(t, svc, acmeKey, "acme-ai", "generic-plugin:plugin-b", "generic:bucket:Chat:weekly")
	if lastSeenAfterOld != baseMS+120_000 {
		t.Fatalf("out-of-order observation regressed last_seen_at_ms: got %d want %d", lastSeenAfterOld, baseMS+120_000)
	}

	// Builtin provider routed through generic-plugin:* scope is also protected from unattested empty complete.
	if _, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "codex-via-plugin",
			Provider: "codex",
			Account:  codexAccount,
			Observation: &ObservationInput{
				Source: "api_query", SourceObservationID: "cp-1", ObservedAtMS: baseMS,
				InventoryScopeKey: "generic-plugin:custom-codex", InventoryMode: "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:chat:5h", WindowKind: "five_hour", WindowMode: "unknown",
				ModelScopeKind: "family", ModelScopeKey: "Chat", Source: "api_query", ObservedAtMS: baseMS,
				BoundaryAccuracy: "unknown", UsedPercent: &used50, RemainingPercent: &rem50,
			}},
		}},
	}); err != nil {
		t.Fatalf("builtin-via-plugin seed failed: %v", err)
	}
	for i, ts := range []int64{baseMS + 60_000, baseMS + 120_000} {
		resEmpty, err := svc.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "codex-via-plugin",
				Provider: "codex",
				Account:  codexAccount,
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "cp-empty-" + string(rune('1'+i)), ObservedAtMS: ts,
					InventoryScopeKey: "generic-plugin:custom-codex", InventoryMode: "complete",
				},
			}},
		})
		if err != nil || resEmpty.Items[0].InsertedCount != 0 {
			t.Fatalf("builtin-via-plugin empty complete #%d: res=%+v err=%v", i+1, resEmpty, err)
		}
	}
	availCP, absCP, lastSeenCP, _, deactCP := queryQuotaWindowLifecycleState(t, svc, codexKey, "codex", "generic-plugin:custom-codex", "generic:bucket:chat:5h")
	if availCP != "active" || absCP != 0 || lastSeenCP != baseMS || deactCP != nil {
		t.Fatalf("builtin-via-plugin window mutated: avail=%s abs=%d lastSeen=%d deact=%v", availCP, absCP, lastSeenCP, deactCP)
	}
}

func TestGenericQuotaIntegrity_QueryExposesInventoryScopeKeyAndUpgradeReplayDeduplicates(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+600_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-upgrade.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-upg",
		AccountSnapshot:      "upg@example.com",
	}
	scopeKey := "generic-plugin:plugin-a"
	rem60, used40 := 60.0, 40.0

	entry := WriteEntry{
		RowKey:   "row-upg",
		Provider: "acme-ai",
		Account:  account,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "obs-upg-1",
			ObservedAtMS:        baseMS,
			InventoryScopeKey:   scopeKey,
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "generic:bucket:Chat:weekly",
			WindowLabel:      "Weekly",
			WindowKind:       "weekly",
			WindowMode:       "unknown",
			ModelScopeKind:   "family",
			ModelScopeKey:    "Chat",
			Source:           "api_query",
			ObservedAtMS:     baseMS,
			BoundaryAccuracy: "unknown",
			UsedPercent:      &used40,
			RemainingPercent: &rem60,
			PlanType:         "pro",
		}},
	}

	// Simulate an observation row persisted as "complete" by pre-upgrade Manager.
	resFirst, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{entry}})
	if err != nil || resFirst.Items[0].InsertedCount != 1 {
		t.Fatalf("seed write failed: res=%+v err=%v", resFirst, err)
	}
	accountKey := resFirst.Items[0].AccountKey

	// Rewrite stored observation row to the legacy complete mode & hash to simulate pre-upgrade DB state.
	var storedContentHash string
	if err := svc.store.SQLDB().QueryRow(`select content_hash from account_quota_snapshots limit 1`).Scan(&storedContentHash); err != nil {
		t.Fatalf("read content_hash: %v", err)
	}
	legacyWrite := entry
	legacyObs, err := normalizeObservationInput(accountKey, "acme-ai", legacyWrite, baseMS+600_000)
	if err != nil {
		t.Fatalf("normalize legacy obs: %v", err)
	}
	legacySnap, err := normalizeWindowInput(accountKey, "acme-ai", entry.Windows[0], baseMS+600_000)
	if err != nil {
		t.Fatalf("normalize legacy snap: %v", err)
	}
	legacySnap.SourceObservationID = legacyObs.SourceObservationID
	legacySnap.InventoryScopeKey = scopeKey
	legacySnap.ContentHash = storedContentHash
	legacyObs.InventoryMode = "complete"
	legacyHash := observationHash(model.AccountQuotaObservationWrite{
		Observation: legacyObs,
		Snapshots:   []model.AccountQuotaSnapshot{legacySnap},
	})
	if _, err := svc.store.SQLDB().Exec(
		`update account_quota_observations set inventory_mode = 'complete', observation_hash = ? where account_key = ?`,
		legacyHash,
		accountKey,
	); err != nil {
		t.Fatalf("simulate legacy observation row: %v", err)
	}

	// Replaying the exact same legacy complete request to new Manager must deduplicate with 0 inserts.
	resReplay, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{entry}})
	if err != nil {
		t.Fatalf("upgrade replay failed: %v", err)
	}
	if resReplay.Items[0].InsertedCount != 0 {
		t.Fatalf("upgrade replay inserted_count = %d, want 0", resReplay.Items[0].InsertedCount)
	}
	obsCount, _ := countObservationsForScope(t, svc, accountKey, "acme-ai", scopeKey)
	if obsCount != 1 {
		t.Fatalf("upgrade replay created duplicate observation: count=%d, want 1", obsCount)
	}

	// Query response must expose inventory_scope_key so Web can enforce cross-plugin snapshot isolation.
	queryResp, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-upg",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(queryResp.Items) != 1 || len(queryResp.Items[0].Windows) != 1 {
		t.Fatalf("unexpected query response: %+v", queryResp)
	}
	if queryResp.Items[0].Windows[0].InventoryScopeKey != scopeKey {
		t.Fatalf("query window inventory_scope_key = %q, want %q", queryResp.Items[0].Windows[0].InventoryScopeKey, scopeKey)
	}
}

func TestGenericQuotaIntegrity_PluginSwitchSameWindowIDHandoverAndLateOldPluginRejected(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+900_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-switch.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-switch",
		AccountSnapshot:      "switch@example.com",
	}
	rem60, used40 := 60.0, 40.0
	rem85, used15 := 85.0, 15.0
	rem10, used90 := 10.0, 90.0

	// 1. Plugin A writes weekly 60% at t1.
	resA, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-switch",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "obs-a-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   "generic-plugin:plugin-a",
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:Chat:weekly",
				WindowLabel:      "Weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "family",
				ModelScopeKey:    "Chat",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &used40,
				RemainingPercent: &rem60,
				PlanType:         "pro-a",
			}},
		}},
	})
	if err != nil || resA.Items[0].InsertedCount != 1 {
		t.Fatalf("plugin-a write failed: res=%+v err=%v", resA, err)
	}

	// 2. Credential switches to Plugin B; Plugin B writes the SAME provider_window_id at t2 > t1 with 85%.
	resB, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-switch",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "obs-b-1",
				ObservedAtMS:        baseMS + 60_000,
				InventoryScopeKey:   "generic-plugin:plugin-b",
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:Chat:weekly",
				WindowLabel:      "Weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "family",
				ModelScopeKey:    "Chat",
				Source:           "api_query",
				ObservedAtMS:     baseMS + 60_000,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &used15,
				RemainingPercent: &rem85,
				PlanType:         "pro-b",
			}},
		}},
	})
	if err != nil || resB.Items[0].InsertedCount != 1 {
		t.Fatalf("plugin-b handover write failed: res=%+v err=%v", resB, err)
	}

	// 3. Both strictly older AND equal-millisecond delayed observations from Plugin A
	//    (ObservedAtMS <= Plugin B's t2) must NOT hijack Plugin B.
	for _, tc := range []struct {
		id         string
		observedAt int64
	}{
		{id: "obs-a-late-older", observedAt: baseMS + 30_000},
		{id: "obs-a-late-same-ms", observedAt: baseMS + 60_000},
	} {
		if _, err := svc.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-switch",
				Provider: "acme-ai",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: tc.id,
					ObservedAtMS:        tc.observedAt,
					InventoryScopeKey:   "generic-plugin:plugin-a",
					InventoryMode:       "partial",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "generic:bucket:Chat:weekly",
					WindowLabel:      "Weekly",
					WindowKind:       "weekly",
					WindowMode:       "unknown",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Chat",
					Source:           "api_query",
					ObservedAtMS:     tc.observedAt,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &used90,
					RemainingPercent: &rem10,
					PlanType:         "pro-a-late",
				}},
			}},
		}); err != nil {
			t.Fatalf("%s write errored unexpectedly: %v", tc.id, err)
		}
	}

	// 4. Reload query must return Plugin B's 85% window with inventory_scope_key="generic-plugin:plugin-b"
	//    and generation >= 2, never Plugin A's 60% or late 10%.
	queryResp, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-switch",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(queryResp.Items) != 1 || len(queryResp.Items[0].Windows) != 1 {
		t.Fatalf("expected 1 active window for plugin-b after handover, got %+v", queryResp)
	}
	win := queryResp.Items[0].Windows[0]
	if win.InventoryScopeKey != "generic-plugin:plugin-b" {
		t.Fatalf("window inventory_scope_key = %q, want generic-plugin:plugin-b", win.InventoryScopeKey)
	}
	if win.RemainingPercent == nil || *win.RemainingPercent != 85 {
		t.Fatalf("window remaining_percent = %v, want 85", win.RemainingPercent)
	}
	if win.PlanType != "pro-b" {
		t.Fatalf("window plan_type = %q, want pro-b", win.PlanType)
	}
	if win.ActivationGeneration != 2 {
		t.Fatalf("window activation_generation = %d, want 2 (delayed old-plugin writes must not reclaim gen 3)", win.ActivationGeneration)
	}
}

func TestGenericQuotaIntegrity_SamePluginNewRuntimeDoesNotInheritOldResetBoundary(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+900_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-rev.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-rev",
		AccountSnapshot:      "rev@example.com",
	}
	scopeKey := "generic-plugin:plugin-a"
	rev1ObsID := "accounts-provider-query:1774000000000|qp=acme-ai|rev=g1saaaaaaaaaaaaaaaa"
	rev2ObsID := "accounts-provider-query:1774000060000|qp=acme-ai|rev=g2saaaaaaaaaaaaaaaa"
	rev1ResetMS := baseMS + 5*3_600_000
	duration5h := int64(5 * 3600)
	rem40, used60 := 40.0, 60.0
	rem75, used25 := 75.0, 25.0

	// 1. Runtime 1 reports 5h window with fixed mode + valid reset boundary.
	res1, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-rev",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: rev1ObsID,
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:Chat:5h",
				WindowLabel:      "5h",
				WindowKind:       "five_hour",
				WindowMode:       "fixed",
				ModelScopeKind:   "family",
				ModelScopeKey:    "Chat",
				Source:           "api_query",
				SourceObservationID: rev1ObsID,
				ObservedAtMS:     baseMS,
				DurationSeconds:  &duration5h,
				CycleEndMS:       &rev1ResetMS,
				BoundaryAccuracy: "exact",
				UsedPercent:      &used60,
				RemainingPercent: &rem40,
			}},
		}},
	})
	if err != nil || res1.Items[0].InsertedCount != 1 {
		t.Fatalf("rev1 write failed: res=%+v err=%v", res1, err)
	}

	// 2. Runtime 2 (same plugin ID, new runtime revision) reports same 5h window with fresh percentage
	//    but NO reset time (unknown mode, cycle_end_ms omitted).
	res2, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-rev",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: rev2ObsID,
				ObservedAtMS:        baseMS + 60_000,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID:    "generic:bucket:Chat:5h",
				WindowLabel:         "5h",
				WindowKind:          "five_hour",
				WindowMode:          "unknown",
				ModelScopeKind:      "family",
				ModelScopeKey:       "Chat",
				Source:              "api_query",
				SourceObservationID: rev2ObsID,
				ObservedAtMS:        baseMS + 60_000,
				BoundaryAccuracy:    "unknown",
				UsedPercent:         &used25,
				RemainingPercent:    &rem75,
			}},
		}},
	})
	if err != nil || res2.Items[0].InsertedCount != 1 {
		t.Fatalf("rev2 write failed: res=%+v err=%v", res2, err)
	}

	// 3. Query must return runtime 2's 75% sample with unknown mode and NO inherited runtime-1 reset boundary.
	queryResp, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-rev",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(queryResp.Items) != 1 || len(queryResp.Items[0].Windows) != 1 {
		t.Fatalf("expected 1 window for rev2, got %+v", queryResp)
	}
	win := queryResp.Items[0].Windows[0]
	if win.SourceObservationID != rev2ObsID {
		t.Fatalf("source_observation_id = %q, want %q", win.SourceObservationID, rev2ObsID)
	}
	if win.RemainingPercent == nil || *win.RemainingPercent != 75 {
		t.Fatalf("remaining_percent = %v, want 75", win.RemainingPercent)
	}
	if win.WindowMode != "unknown" {
		t.Fatalf("window_mode = %q, want unknown (must not inherit rev1 fixed mode)", win.WindowMode)
	}
	if win.CycleEndMS != nil {
		t.Fatalf("cycle_end_ms = %d, want nil (must not inherit rev1 reset boundary)", *win.CycleEndMS)
	}
	if win.ActivationGeneration != 2 {
		t.Fatalf("activation_generation = %d, want 2", win.ActivationGeneration)
	}
}

func TestGenericQuotaIntegrity_UntaggedOldWebDoesNotRetireProvenActivation(t *testing.T) {
	baseMS := int64(1_774_000_000_000)
	svc := newQuotaSnapshotTestService(t, baseMS+900_000)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "acme-mixed.json",
		AuthProviderSnapshot: "acme-ai",
		AuthIndex:            "auth-acme-mixed",
		AccountSnapshot:      "mixed@example.com",
	}
	scopeKey := "generic-plugin:plugin-a"
	taggedObs1 := "accounts-provider-query:1774000000000|qp=acme-ai|rev=g1saaaaaaaaaaaaaaaa"
	taggedObs2Delayed := "accounts-provider-query:1774000060000|qp=acme-ai|rev=g1saaaaaaaaaaaaaaaa"
	legacyObs3Early := "accounts-provider-query:1774000120000"
	taggedObs4 := "accounts-provider-query:1774000180000|qp=acme-ai|rev=g1saaaaaaaaaaaaaaaa"
	resetMS := baseMS + 5*3_600_000
	duration5h := int64(5 * 3600)
	rem60, used40 := 60.0, 40.0
	rem55, used45 := 55.0, 45.0
	rem50, used50 := 50.0, 50.0

	// 1. New Web writes tagged observation at t1 -> establishes proven generation 1.
	res1, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: taggedObs1,
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID:    "generic:bucket:Chat:5h",
				WindowLabel:         "5h",
				WindowKind:          "five_hour",
				WindowMode:          "fixed",
				ModelScopeKind:      "family",
				ModelScopeKey:       "Chat",
				Source:              "api_query",
				SourceObservationID: taggedObs1,
				ObservedAtMS:        baseMS,
				DurationSeconds:     &duration5h,
				CycleEndMS:          &resetMS,
				BoundaryAccuracy:    "exact",
				UsedPercent:         &used40,
				RemainingPercent:    &rem60,
			}},
		}},
	})
	if err != nil || res1.Items[0].InsertedCount != 1 {
		t.Fatalf("tagged t1 write failed: res=%+v err=%v", res1, err)
	}

	// 2. Old Web writes untagged nonempty complete at t3 > t2 > t1 (arriving BEFORE delayed tagged t2).
	//    Must NOT retire proven generation 1, overwrite its sample, OR advance the lifecycle watermark.
	if _, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: legacyObs3Early,
				ObservedAtMS:        baseMS + 120_000,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID:    "generic:bucket:Chat:5h",
				WindowLabel:         "5h",
				WindowKind:          "five_hour",
				WindowMode:          "fixed",
				ModelScopeKind:      "family",
				ModelScopeKey:       "Chat",
				Source:              "api_query",
				SourceObservationID: legacyObs3Early,
				ObservedAtMS:        baseMS + 120_000,
				DurationSeconds:     &duration5h,
				CycleEndMS:          &resetMS,
				BoundaryAccuracy:    "exact",
				UsedPercent:         &used45,
				RemainingPercent:    &rem55,
			}},
		}},
	}); err != nil {
		t.Fatalf("legacy t3 write errored unexpectedly: %v", err)
	}

	// After legacy t2 write, generation 1 and its tagged sample must remain intact.
	queryMid, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil || len(queryMid.Items) != 1 || len(queryMid.Items[0].Windows) != 1 {
		t.Fatalf("mid query failed: resp=%+v err=%v", queryMid, err)
	}
	winMid := queryMid.Items[0].Windows[0]
	if winMid.ActivationGeneration != 1 {
		t.Fatalf("mid activation_generation = %d, want 1", winMid.ActivationGeneration)
	}
	if winMid.SourceObservationID != taggedObs1 {
		t.Fatalf("mid source_observation_id = %q, want %q", winMid.SourceObservationID, taggedObs1)
	}
	if winMid.CycleEndMS == nil || *winMid.CycleEndMS != resetMS {
		t.Fatalf("mid cycle_end_ms = %v, want %d", winMid.CycleEndMS, resetMS)
	}

	// 3. Delayed valid tagged write observed at t2 (between t1 and legacy t3) arrives AFTER legacy t3.
	//    Because legacy t3 applied no lifecycle mutation, its observation must not advance the watermark,
	//    so tagged t2 MUST attach and become current on generation 1!
	res2Delayed, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: taggedObs2Delayed,
				ObservedAtMS:        baseMS + 60_000,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID:    "generic:bucket:Chat:5h",
				WindowLabel:         "5h",
				WindowKind:          "five_hour",
				WindowMode:          "fixed",
				ModelScopeKind:      "family",
				ModelScopeKey:       "Chat",
				Source:              "api_query",
				SourceObservationID: taggedObs2Delayed,
				ObservedAtMS:        baseMS + 60_000,
				DurationSeconds:     &duration5h,
				CycleEndMS:          &resetMS,
				BoundaryAccuracy:    "exact",
				UsedPercent:         &used50,
				RemainingPercent:    &rem50,
			}},
		}},
	})
	if err != nil || res2Delayed.Items[0].InsertedCount != 1 {
		t.Fatalf("delayed tagged t2 write failed: res=%+v err=%v", res2Delayed, err)
	}

	queryAfterDelayed, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil || len(queryAfterDelayed.Items) != 1 || len(queryAfterDelayed.Items[0].Windows) != 1 {
		t.Fatalf("after-delayed query failed: resp=%+v err=%v", queryAfterDelayed, err)
	}
	winDelayed := queryAfterDelayed.Items[0].Windows[0]
	if winDelayed.ActivationGeneration != 1 {
		t.Fatalf("after-delayed activation_generation = %d, want 1", winDelayed.ActivationGeneration)
	}
	if winDelayed.SourceObservationID != taggedObs2Delayed {
		t.Fatalf("after-delayed source_observation_id = %q, want %q (legacy t3 must not advance watermark)", winDelayed.SourceObservationID, taggedObs2Delayed)
	}
	if winDelayed.RemainingPercent == nil || *winDelayed.RemainingPercent != 50 {
		t.Fatalf("after-delayed remaining_percent = %v, want 50", winDelayed.RemainingPercent)
	}

	// 4. Subsequent tagged observation at t4 > legacy t3 also updates same generation 1 cleanly.
	rem40, used60 := 40.0, 60.0
	res4, err := svc.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: taggedObs4,
				ObservedAtMS:        baseMS + 180_000,
				InventoryScopeKey:   scopeKey,
				InventoryMode:       "partial",
			},
			Windows: []WindowInput{{
				ProviderWindowID:    "generic:bucket:Chat:5h",
				WindowLabel:         "5h",
				WindowKind:          "five_hour",
				WindowMode:          "fixed",
				ModelScopeKind:      "family",
				ModelScopeKey:       "Chat",
				Source:              "api_query",
				SourceObservationID: taggedObs4,
				ObservedAtMS:        baseMS + 180_000,
				DurationSeconds:     &duration5h,
				CycleEndMS:          &resetMS,
				BoundaryAccuracy:    "exact",
				UsedPercent:         &used60,
				RemainingPercent:    &rem40,
			}},
		}},
	})
	if err != nil || res4.Items[0].InsertedCount != 1 {
		t.Fatalf("tagged t4 write failed: res=%+v err=%v", res4, err)
	}

	queryFinal, err := svc.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-mixed",
			Provider: "acme-ai",
			Account:  account,
		}},
	})
	if err != nil || len(queryFinal.Items) != 1 || len(queryFinal.Items[0].Windows) != 1 {
		t.Fatalf("final query failed: resp=%+v err=%v", queryFinal, err)
	}
	winFinal := queryFinal.Items[0].Windows[0]
	if winFinal.ActivationGeneration != 1 {
		t.Fatalf("final activation_generation = %d, want 1 (no churn across tagged->untagged->tagged)", winFinal.ActivationGeneration)
	}
	if winFinal.SourceObservationID != taggedObs4 {
		t.Fatalf("final source_observation_id = %q, want %q", winFinal.SourceObservationID, taggedObs4)
	}
	if winFinal.RemainingPercent == nil || *winFinal.RemainingPercent != 40 {
		t.Fatalf("final remaining_percent = %v, want 40", winFinal.RemainingPercent)
	}
	if winFinal.CycleEndMS == nil || *winFinal.CycleEndMS != resetMS {
		t.Fatalf("final cycle_end_ms = %v, want %d", winFinal.CycleEndMS, resetMS)
	}
}

func TestGenericQuotaIntegrity_NativeClaudePartialDelayedAPIBoundaryPreserved(t *testing.T) {
	const now = int64(1794538800000)
	const fiveEnd = now + 3600000
	ctx := context.Background()
	svc := newQuotaSnapshotTestService(t, now+10000)
	pct := func(v float64) *float64 { return &v }

	initial := claudeTestUsageEvent(now, "initial-header", &usage.ClaudeHeaderQuotaWindow{UsedPercent: pct(10), ResetAtMS: fiveEnd}, nil)
	entry, ok := quotaSnapshotEntryFromUsageEvent(initial)
	if !ok {
		t.Fatal("expected initial header entry")
	}
	if err := svc.WriteUsageEvents(ctx, []usage.Event{initial}); err != nil {
		t.Fatal(err)
	}
	progressOnly := claudeTestUsageEvent(now+3000, "newer-progress-only", &usage.ClaudeHeaderQuotaWindow{UsedPercent: pct(25)}, nil)
	if err := svc.WriteUsageEvents(ctx, []usage.Event{progressOnly}); err != nil {
		t.Fatal(err)
	}
	// Delayed native Claude partial API query after newer progress-only header must keep +350ms boundary correction.
	_, err := svc.Write(ctx, WriteRequest{Entries: []WriteEntry{{
		Provider: "claude",
		Account:  entry.Account,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "delayed-partial-api",
			ObservedAtMS:        now + 1500,
			InventoryScopeKey:   "claude:quota-windows",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour",
			WindowKind:       "five_hour",
			ModelScopeKind:   "all",
			Source:           "api_query",
			ObservedAtMS:     now + 1500,
			WindowMode:       "fixed",
			BoundaryAccuracy: "derived",
			CycleStartMS:     int64Pointer(fiveEnd + 350 - 18000*1000),
			CycleEndMS:       int64Pointer(fiveEnd + 350),
			DurationSeconds:  int64Pointer(18000),
			UsedPercent:      pct(18),
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Query(ctx, QueryRequest{Accounts: []QueryAccount{{RowKey: "claude", Provider: "claude", Account: entry.Account}}})
	if err != nil || len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
		t.Fatalf("unexpected query result: %+v / %v", res, err)
	}
	five := res.Items[0].Windows[0]
	if five.UsedPercent == nil || *five.UsedPercent != 25 || five.FieldSources["quota"] != (FieldSource{Source: "response_header", ObservedAtMS: now + 3000}) {
		t.Fatalf("expected newest progress-only utilization to remain: %+v", five)
	}
	if five.FieldSources["boundary"] != (FieldSource{Source: "api_query", ObservedAtMS: now + 1500}) ||
		five.CycleEndMS == nil || *five.CycleEndMS != fiveEnd+350 ||
		five.CurrentCycle == nil || five.CurrentCycle.ScheduledEndMS == nil || *five.CurrentCycle.ScheduledEndMS != fiveEnd+350 {
		t.Fatalf("expected delayed partial api_query boundary source and corrected timestamp (+350ms): %+v", five)
	}
}
