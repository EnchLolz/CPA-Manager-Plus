package derivedmaintenance

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func fixture(t *testing.T, opts Options) *Service {
	t.Helper()
	middleware.SetProcessTrialHoldGate(middleware.NewTrialHoldGate(false, ""))
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })
	opts.DBPath = filepath.Join(t.TempDir(), "local.sqlite")
	db, err := sqliterepo.Open(opts.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqliterepo.RunDerivedStartupMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`drop index if exists idx_usage_events_timestamp`, `drop index if exists idx_usage_events_request_id`,
		`insert into usage_events(id,request_id,event_hash,timestamp_ms,timestamp,model,created_at_ms) values(1,1,1,1,1,'model',1)`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	opts.DB = db
	s := New(t.Context(), opts)
	s.freeBytes = func(string) (uint64, error) { return 4 * 1024 * mib, nil }
	t.Cleanup(s.Close)
	return s
}

func awaitState(t *testing.T, s *Service, state string) Status {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		status, err := s.Status(ctx)
		if err == nil && status.Execution.State == state {
			return status
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Millisecond):
		}
	}
	status, err := s.Status(t.Context())
	t.Fatalf("expected %s, got %+v, %v", state, status, err)
	return Status{}
}

func signal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for operation")
	}
}

func TestCancellationAndSelfUpdateWaitForIndexTransaction(t *testing.T) {
	for _, preempt := range []bool{false, true} {
		name := "cancelled"
		if preempt {
			name = "preempted_by_self_update"
		}
		t.Run(name, func(t *testing.T) {
			s := fixture(t, Options{})
			started, finish := make(chan struct{}), make(chan struct{})
			var steps atomic.Int32
			s.prepare = func(ctx context.Context, db *sql.DB, index string) error {
				if steps.Add(1) > 1 {
					return errors.New("unexpected next step")
				}
				close(started)
				select {
				case <-finish:
				case <-ctx.Done():
					return ctx.Err()
				}
				return sqliterepo.PrepareSingleDerivedIndex(ctx, db, index)
			}
			req, cancel := context.WithCancel(t.Context())
			status, httpStatus, code, err := s.Run(req, false)
			cancel()
			if err != nil || httpStatus != http.StatusAccepted || code != "" || status.Execution.TotalSteps != 2 {
				t.Fatalf("start: %+v, %d %s %v", status, httpStatus, code, err)
			}
			signal(t, started)
			if !middleware.IsProcessWriteHoldActive() || middleware.IsProcessSelfUpdateHoldActive() {
				t.Fatal("wrong hold holder")
			}
			duplicate, httpStatus, _, _ := s.Run(t.Context(), false)
			if httpStatus != http.StatusAccepted || duplicate.Execution.OperationID != status.Execution.OperationID {
				t.Fatal("duplicate started a different operation")
			}
			_, httpStatus, code, _ = s.Cancel(t.Context(), "another-id")
			if httpStatus != http.StatusConflict || code != "operation_mismatch" {
				t.Fatal("wrong operation accepted")
			}
			leases := make(chan middleware.WriteAuthorityLease, 1)
			if preempt {
				go func() {
					ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
					defer cancel()
					lease, _ := middleware.AcquireSelfUpdateAuthority(ctx)
					leases <- lease
				}()
			} else {
				paused, httpStatus, _, _ := s.Cancel(t.Context(), status.Execution.OperationID)
				if httpStatus != http.StatusAccepted || !paused.Execution.CancelRequested {
					t.Fatalf("cancel: %+v %d", paused, httpStatus)
				}
			}
			awaitState(t, s, "pausing")
			select {
			case <-leases:
				t.Fatal("update reservation acquired during admitted step")
			default:
			}
			close(finish)
			if preempt {
				select {
				case lease := <-leases:
					lease.Release()
				case <-time.After(4 * time.Second):
					t.Fatal("update did not receive reservation")
				}
			}
			end := awaitState(t, s, "failed")
			if end.Execution.LastErrorCode != name || end.Execution.CompletedSteps != 1 || end.Execution.OnlineEligibleCount != 1 || steps.Load() != 1 || middleware.IsProcessWriteHoldActive() {
				t.Fatalf("terminal status = %+v", end)
			}
		})
	}
}

type collectorStub struct {
	info  collector.MaintenanceSafetyInfo
	drain func(context.Context) error
}

func (c collectorStub) MaintenanceSafetyInfo() collector.MaintenanceSafetyInfo { return c.info }
func (c collectorStub) QuiesceForTrialHold(context.Context) error              { return nil }
func (c collectorStub) WaitPostHoldDrain(ctx context.Context) error            { return c.drain(ctx) }

func TestAutoGatesAndBacklogFingerprint(t *testing.T) {
	var drains atomic.Int32
	c := collectorStub{info: collector.MaintenanceSafetyInfo{Mode: "http", Running: true, RetentionVerified: true, RetentionBudgetMS: 60_000, LowWaterAt: time.Now()}, drain: func(ctx context.Context) error {
		if middleware.IsProcessWriteHoldActive() {
			return errors.New("hold not released")
		}
		if _, bounded := ctx.Deadline(); !bounded {
			return errors.New("drain has no deadline")
		}
		if drains.Add(1) == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}}
	s := fixture(t, Options{AwaitRecovery: true, Collector: c})
	s.StartupReady()
	status, _, code, err := s.Run(t.Context(), false)
	if err != nil || code != "self_update_active" || status.Execution.CanStart {
		t.Fatalf("unsettled startup: %+v %s %v", status, code, err)
	}
	s.RecoverySettled()
	end := awaitState(t, s, "failed")
	if end.Execution.Mode != "auto" || end.Execution.LastErrorCode != "collector_backlog_deferred" || end.Execution.CompletedSteps != 1 || drains.Load() != 1 {
		t.Fatalf("auto operation: %+v", end)
	}
	if _, code, _, err := s.start(t.Context(), "auto", false); err != nil || code != http.StatusOK {
		t.Fatalf("same pending fingerprint was retried: %d %v", code, err)
	}
	if _, code, _, err := s.Run(t.Context(), false); err != nil || code != http.StatusAccepted {
		t.Fatalf("manual retry: %d %v", code, err)
	}
	end = awaitState(t, s, "completed")
	if end.Required || end.Execution.Mode != "manual" {
		t.Fatalf("completed: %+v", end)
	}
}

func TestSubscribeAcknowledgementAndBothVolumes(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("SQLITE_TMPDIR", tmp)
	c := collectorStub{info: collector.MaintenanceSafetyInfo{Mode: "subscribe", Running: true}, drain: func(context.Context) error { return nil }}
	s := fixture(t, Options{Collector: c})
	s.freeBytes = func(path string) (uint64, error) {
		if path == tmp {
			return 64*mib - 1, nil
		}
		return 4 * 1024 * mib, nil
	}
	status, httpStatus, code, err := s.Run(t.Context(), true)
	if err != nil || httpStatus != http.StatusUnprocessableEntity || code != "insufficient_disk_space" || status.Execution.DiskSpaceOK {
		t.Fatalf("temp volume: %+v %d %s %v", status, httpStatus, code, err)
	}
	s.freeBytes = func(string) (uint64, error) { return 64 * mib, nil }
	status, httpStatus, code, err = s.Run(t.Context(), false)
	if err != nil || httpStatus != http.StatusConflict || code != "subscribe_gap_ack_required" || !status.Execution.SubscribeGapWarning || status.Execution.Eligibility != "manual_recommended" {
		t.Fatalf("subscribe: %+v %d %s %v", status, httpStatus, code, err)
	}
	if _, httpStatus, _, err = s.Run(t.Context(), true); err != nil || httpStatus != http.StatusAccepted {
		t.Fatalf("start acknowledged: %d %v", httpStatus, err)
	}
	awaitState(t, s, "completed")
}

func TestAutoRetentionBudgetAndStartupReadyGate(t *testing.T) {
	shortCollector := collectorStub{info: collector.MaintenanceSafetyInfo{Mode: "http", Running: true, RetentionVerified: true, RetentionBudgetMS: 15_000}}
	s := fixture(t, Options{Collector: shortCollector, RequireStartupReady: true})
	status, httpStatus, code, err := s.Run(t.Context(), false)
	if err != nil || httpStatus != http.StatusUnprocessableEntity || code != "startup_write_freeze" || status.Execution.CanStart {
		t.Fatalf("expected startup_write_freeze before StartupReady, got %+v %d %s %v", status, httpStatus, code, err)
	}
	s.StartupReady()
	status, err = s.Status(t.Context())
	if err != nil || status.Execution.Eligibility != "manual_recommended" || status.Execution.BlockedReasonCode != "retention_budget_too_short" || !status.Execution.CanStart {
		t.Fatalf("expected retention_budget_too_short manual_recommended, got %+v %v", status, err)
	}
	if _, codeStatus, _, err := s.start(t.Context(), "auto", false); err != nil || codeStatus != http.StatusOK {
		t.Fatalf("short retention must not auto-start: %d %v", codeStatus, err)
	}

	// Auto mode with 25s retention caps combined quiesce+DDL budget to <= 15s (60%), NOT 120s.
	// Auto mode with 25s retention and fresh LowWaterAt caps combined quiesce+DDL budget to <= 15s (60%), NOT 120s.
	okCollector := collectorStub{
		info:  collector.MaintenanceSafetyInfo{Mode: "http", Running: true, RetentionVerified: true, RetentionBudgetMS: 25_000, LowWaterAt: time.Now()},
		drain: func(context.Context) error { return nil },
	}
	s2 := fixture(t, Options{Collector: okCollector})
	var observedBudget time.Duration
	s2.prepare = func(ctx context.Context, db *sql.DB, index string) error {
		deadline, ok := ctx.Deadline()
		if !ok {
			return errors.New("missing step deadline")
		}
		observedBudget = time.Until(deadline)
		return sqliterepo.PrepareSingleDerivedIndex(ctx, db, index)
	}
	preStatus, err := s2.Status(t.Context())
	if err != nil || preStatus.Execution.State != "auto_pending" || preStatus.Execution.TotalSteps != 2 {
		t.Fatalf("expected auto_pending with totalSteps=2, got %+v %v", preStatus, err)
	}
	s2.StartupReady()
	end := awaitState(t, s2, "completed")
	if end.Required || observedBudget <= 0 || observedBudget > 16*time.Second {
		t.Fatalf("expected retention-capped DDL budget <=16s, got %v (status=%+v)", observedBudget, end)
	}

	// Real tight 30s CPA retention (~22.5s verified budget) with 3s queue age must succeed smoothly without a 20s cliff.
	tightCollector := collectorStub{
		info: collector.MaintenanceSafetyInfo{
			Mode: "http", Running: true, RetentionVerified: true, RetentionBudgetMS: 22_500,
			LowWaterAt: time.Now().Add(-3 * time.Second),
		},
		drain: func(context.Context) error { return nil },
	}
	sTight := fixture(t, Options{Collector: tightCollector})
	sTight.StartupReady()
	endTight := awaitState(t, sTight, "completed")
	if endTight.Required {
		t.Fatalf("expected 22.5s budget with 3s queue age to complete smoothly, got %+v", endTight)
	}

	// Stale queue age before step 1 (e.g. 56s aged on 60s retention -> <4s allowed) must NOT freeze past remaining retention.
	var staleDrains int
	staleCollector := collectorStub{
		info: collector.MaintenanceSafetyInfo{
			Mode: "http", Running: true, RetentionVerified: true, RetentionBudgetMS: 60_000,
			LowWaterAt: time.Now().Add(-56 * time.Second),
		},
		drain: func(context.Context) error {
			staleDrains++
			return nil
		},
	}
	s3 := fixture(t, Options{Collector: staleCollector})
	s3.StartupReady()
	end3 := awaitState(t, s3, "failed")
	if staleDrains == 0 || end3.Execution.LastErrorCode != "collector_backlog_deferred" || !end3.Required {
		t.Fatalf("expected pre-step-1 drain + stale queue age deferral, got drains=%d status=%+v", staleDrains, end3)
	}
}
