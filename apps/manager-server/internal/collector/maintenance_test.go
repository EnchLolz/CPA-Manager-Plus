package collector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

func TestMaintenanceDrainRequiresCurrentRunAndPostHoldLowWater(t *testing.T) {
	middleware.SetProcessTrialHoldGate(middleware.NewTrialHoldGate(false, ""))
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })
	_, stop := context.WithCancel(t.Context())
	defer stop()
	m := &Manager{cancel: stop, starts: 2, status: Status{Mode: "auto", Transport: "http", Collector: "running"},
		runRetention: map[uint64]runRetentionState{2: {budgetMS: 60_000, verified: true}}}
	if got := m.MaintenanceSafetyInfo(); !got.Running || !got.RetentionVerified || got.RetentionBudgetMS != 60_000 || got.Mode != "http" {
		t.Fatalf("queue state: %+v", got)
	}
	lease, ok := middleware.TryAcquireDatabaseMaintenance(nil)
	if !ok || !lease.SetMaintenanceHold(true) {
		t.Fatal("could not engage maintenance hold")
	}
	defer lease.Release()
	before := time.Now()
	lease.SetMaintenanceHold(false)
	m.markMaintenanceLowWater(2, before)
	m.markMaintenanceLowWater(1, time.Now()) // superseded run
	blocked, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := m.WaitPostHoldDrain(blocked); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("accepted stale poll: %v", err)
	}
	m.hasPending.Store(true)
	m.markMaintenanceLowWater(2, time.Now())
	blocked, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := m.WaitPostHoldDrain(blocked); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("accepted pending receipt: %v", err)
	}
	m.hasPending.Store(false)
	m.markMaintenanceLowWater(2, time.Now())
	if err := m.WaitPostHoldDrain(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.setStatus(func(s *Status) { s.Transport = "subscribe" })
	if got := m.MaintenanceSafetyInfo(); got.Mode != "subscribe" {
		t.Fatalf("promoted collector: %+v", got)
	}
	m.Stop()
	if err := m.WaitPostHoldDrain(t.Context()); err != nil {
		t.Fatal(err)
	}
}
