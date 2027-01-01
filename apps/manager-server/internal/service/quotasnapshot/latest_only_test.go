package quotasnapshot

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

// The fast path must report the same current limits as the full history,
// including a window that newer observations stopped mentioning.
func TestLatestOnlyMatchesFullHistoryForCurrentLimits(t *testing.T) {
	const minute = int64(60_000)
	now := int64(1_800_000_000_000)
	service := newQuotaSnapshotTestService(t, now)
	account := AccountTarget{AccountSnapshot: "a@example.com", AuthFileSnapshot: "a.json", AuthProviderSnapshot: "claude", AuthIndex: "a", Source: "a.json"}
	write := func(minutesAgo int64, id string, seconds int64, used float64) {
		t.Helper()
		observed := now - minutesAgo*minute
		start, end := now-300*minute, now-300*minute+seconds*1000
		_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "claude", Account: account,
			Observation: &ObservationInput{Source: "api_query", SourceObservationID: fmt.Sprintf("%s-%d", id, minutesAgo), ObservedAtMS: observed, InventoryScopeKey: "test", InventoryMode: "partial"},
			Windows: []WindowInput{{
				ProviderWindowID: id, WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
				Source: "api_query", ObservedAtMS: observed, BoundaryAccuracy: "exact",
				CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: &seconds, UsedPercent: &used,
			}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	write(290, "rarely-reported", 30*86_400, 12)
	for i := int64(250); i > 0; i-- {
		write(i, "seven-day", 7*86_400, float64(250-i)/10)
	}

	query := func(latest bool) (map[string]float64, string) {
		t.Helper()
		response, err := service.Query(context.Background(), QueryRequest{
			LatestOnly: latest,
			Accounts: []QueryAccount{
				{RowKey: "a", Provider: "claude", Account: account},
				{RowKey: "unknown", Provider: "claude", Account: AccountTarget{AuthFileSnapshot: "b.json", AuthProviderSnapshot: "claude", AuthIndex: "b"}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != 2 || len(response.Items[1].Windows) != 0 {
			t.Fatalf("items = %+v", response.Items)
		}
		used := map[string]float64{}
		for i := range response.Items[0].Windows {
			window := &response.Items[0].Windows[i]
			used[window.ProviderWindowID] = *window.UsedPercent
			if latest && (window.AccountingCycle != nil || window.ForecastSegment != nil) {
				t.Fatalf("latest-only window %s has a forecast", window.ProviderWindowID)
			}
			window.AccountingCycle, window.ForecastSegment = nil, nil
		}
		windows, err := json.Marshal(response.Items[0].Windows)
		if err != nil {
			t.Fatal(err)
		}
		return used, string(windows)
	}
	full, fullWindows := query(false)
	latest, latestWindows := query(true)
	if len(full) != 2 || latest["seven-day"] != 24.9 || fullWindows != latestWindows {
		t.Fatalf("full = %v %s, latest = %v %s", full, fullWindows, latest, latestWindows)
	}
}
