package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutingHealthRedactsAccountsAndRespectsPins(t *testing.T) {
	early, late := int64(10000), int64(20000)
	used := 5.0
	s := RoutingStatus{Enabled: true, LastPollAtMS: 3, LastAppliedAtMS: 2, LastError: "private", Order: []RoutingAccount{
		{Name: "private", Priority: 30, Pinned: true, CycleEndMS: &late, UsedPercent: &used},
		{AuthIndex: "private", Priority: 20, CycleEndMS: &early, UsedPercent: &used, QuotaErrorStatus: 429},
		{QuotaError: "private", Priority: 10, QuotaUnknown: true, QuotaErrorStatus: 401},
	}}
	h := summarizeRouting(s)
	if h.OutOfOrder || h.Rejected != 1 || h.Unknown != 1 || h.Limited != 1 || !h.Paused || h.Accounts != 3 || h.Polled != 3 || h.Applied != 2 {
		t.Fatal(h)
	}
	s.Order[0].Pinned = false
	if !summarizeRouting(s).OutOfOrder {
		t.Fatal("missed reset inversion")
	}
	path := filepath.Join(t.TempDir(), "health.json")
	if err := writeRoutingHealth(path, h); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatal("private data appeared in health")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("health must be private")
	}
}
