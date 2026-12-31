package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

type fakeHistoryStepper struct {
	fn func(ctx context.Context) (bool, error)
}

func (f fakeHistoryStepper) HistoryStep(ctx context.Context) (bool, error) {
	return f.fn(ctx)
}

func TestCredentialLineageAutoLinkDefaultsAndClamping(t *testing.T) {
	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) { return false, nil },
	}, CredentialLineageAutoLinkOptions{})

	if w.initialDelay != 60*time.Second {
		t.Fatalf("initialDelay = %v, want 60s", w.initialDelay)
	}
	if w.stepInterval != 1*time.Second {
		t.Fatalf("stepInterval = %v, want 1s", w.stepInterval)
	}
	if w.idlePollInterval != 60*time.Second {
		t.Fatalf("idlePollInterval = %v, want 60s", w.idlePollInterval)
	}
	if w.retryMaxDelay != 30*time.Minute {
		t.Fatalf("retryMaxDelay = %v, want 30m", w.retryMaxDelay)
	}
	if w.stepTimeout != 10*time.Second {
		t.Fatalf("stepTimeout = %v, want 10s", w.stepTimeout)
	}

	low := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) { return false, nil },
	}, CredentialLineageAutoLinkOptions{
		StepInterval:  10 * time.Millisecond,
		RetryMaxDelay: 2 * time.Hour,
		StepTimeout:   2 * time.Minute,
	})
	if low.stepInterval != 500*time.Millisecond {
		t.Fatalf("low clamped stepInterval = %v, want 500ms", low.stepInterval)
	}
	if low.retryMaxDelay != 30*time.Minute {
		t.Fatalf("clamped retryMaxDelay = %v, want 30m", low.retryMaxDelay)
	}
	if low.stepTimeout != 10*time.Second {
		t.Fatalf("clamped stepTimeout = %v, want 10s", low.stepTimeout)
	}

	high := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) { return false, nil },
	}, CredentialLineageAutoLinkOptions{
		StepInterval: 10 * time.Second,
	})
	if high.stepInterval != 2*time.Second {
		t.Fatalf("high clamped stepInterval = %v, want 2s", high.stepInterval)
	}

	// Verify exponential backoff progression and overflow safety at large failure counts.
	backoff := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) { return false, nil },
	}, CredentialLineageAutoLinkOptions{
		RetryBaseDelay: 5 * time.Second,
		RetryMaxDelay:  30 * time.Minute,
	})
	want := []time.Duration{
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		40 * time.Second,
		80 * time.Second,
	}
	for i, exp := range want {
		if got := backoff.retryDelay(i + 1); got != exp {
			t.Fatalf("retryDelay(%d) = %v, want %v", i+1, got, exp)
		}
	}
	if got := backoff.retryDelay(10); got != 30*time.Minute {
		t.Fatalf("retryDelay(10) = %v, want 30m", got)
	}
	if got := backoff.retryDelay(1000); got != 30*time.Minute {
		t.Fatalf("retryDelay(1000) = %v, want 30m", got)
	}
}

func TestCredentialLineageAutoLinkFailsClosedWhenIneligible(t *testing.T) {
	var (
		stepCalls    atomic.Int32
		backfillCall atomic.Int32
		archiveCall  atomic.Int32
		beginCalls   atomic.Int32
	)

	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) {
			stepCalls.Add(1)
			return false, nil
		},
	}, CredentialLineageAutoLinkOptions{
		BackfillPending: func(context.Context) (bool, error) {
			backfillCall.Add(1)
			return false, nil
		},
		ArchiveActive: func(context.Context) (bool, error) {
			archiveCall.Add(1)
			return false, nil
		},
	})
	w.maintenanceActive = func() bool { return false }
	w.beginMutation = func() (func(), bool) {
		beginCalls.Add(1)
		return func() {}, false
	}
	w.holdActivatedChan = nil

	outcome, err := w.runStep(t.Context())
	if outcome != autoLinkStepIneligible || err != nil {
		t.Fatalf("nil eligible: outcome=%v err=%v, want ineligible/nil", outcome, err)
	}

	w.eligible = func(context.Context) (bool, error) { return false, nil }
	outcome, err = w.runStep(t.Context())
	if outcome != autoLinkStepIneligible || err != nil {
		t.Fatalf("false eligible: outcome=%v err=%v, want ineligible/nil", outcome, err)
	}

	if stepCalls.Load() != 0 || backfillCall.Load() != 0 || archiveCall.Load() != 0 || beginCalls.Load() != 0 {
		t.Fatalf("ineligible worker touched side effects: step=%d backfill=%d archive=%d begin=%d",
			stepCalls.Load(), backfillCall.Load(), archiveCall.Load(), beginCalls.Load())
	}
}

func TestCredentialLineageAutoLinkConflictGatesAndAdmission(t *testing.T) {
	tests := []struct {
		name              string
		maintenanceActive bool
		beginBlocked      bool
		backfillPending   bool
		archiveActive     bool
		wantDoneReleased  bool
	}{
		{name: "maintenance active", maintenanceActive: true},
		{name: "write admission blocked", beginBlocked: true},
		{name: "backfill pending", backfillPending: true, wantDoneReleased: true},
		{name: "archive active", archiveActive: true, wantDoneReleased: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stepCalls, doneCalls atomic.Int32
			w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
				fn: func(context.Context) (bool, error) {
					stepCalls.Add(1)
					return false, nil
				},
			}, CredentialLineageAutoLinkOptions{
				Eligible: func(context.Context) (bool, error) { return true, nil },
				BackfillPending: func(context.Context) (bool, error) {
					return tc.backfillPending, nil
				},
				ArchiveActive: func(context.Context) (bool, error) {
					return tc.archiveActive, nil
				},
			})
			w.maintenanceActive = func() bool { return tc.maintenanceActive }
			w.beginMutation = func() (func(), bool) {
				if tc.beginBlocked {
					return nil, true
				}
				return func() { doneCalls.Add(1) }, false
			}
			w.holdActivatedChan = nil

			outcome, err := w.runStep(t.Context())
			if outcome != autoLinkStepConflict || err != nil {
				t.Fatalf("outcome=%v err=%v, want conflict/nil", outcome, err)
			}
			if stepCalls.Load() != 0 {
				t.Fatalf("HistoryStep called %d times during conflict", stepCalls.Load())
			}
			wantDone := int32(0)
			if tc.wantDoneReleased {
				wantDone = 1
			}
			if doneCalls.Load() != wantDone {
				t.Fatalf("doneCalls=%d, want %d", doneCalls.Load(), wantDone)
			}
		})
	}
}

func TestCredentialLineageAutoLinkHoldCancelsInflightStepAndDrains(t *testing.T) {
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	entered := make(chan struct{})
	cancelled := make(chan struct{})
	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(ctx context.Context) (bool, error) {
			close(entered)
			<-ctx.Done()
			close(cancelled)
			return false, ctx.Err()
		},
	}, CredentialLineageAutoLinkOptions{
		Eligible:    func(context.Context) (bool, error) { return true, nil },
		StepTimeout: 10 * time.Second,
	})

	resultCh := make(chan autoLinkStepOutcome, 1)
	go func() {
		outcome, _ := w.runStep(t.Context())
		resultCh <- outcome
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("HistoryStep did not start")
	}

	gate.Engage()
	defer gate.Release()

	drainCtx, cancelDrain := context.WithTimeout(t.Context(), time.Second)
	defer cancelDrain()
	if err := gate.WaitOtherInflightMutations(drainCtx); err != nil {
		t.Fatalf("WaitOtherInflightMutations did not drain promptly after Engage: %v", err)
	}

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("HistoryStep context was not cancelled by Engage")
	}
	select {
	case outcome := <-resultCh:
		if outcome != autoLinkStepConflict {
			t.Fatalf("outcome = %v, want conflict (no failure backoff)", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("runStep did not return promptly")
	}

	// While a database maintenance lease is held (even between index steps),
	// HistoryStep must remain blocked.
	gate.Release()
	lease, ok := middleware.TryAcquireDatabaseMaintenance(nil)
	if !ok {
		t.Fatal("failed to acquire database maintenance lease")
	}
	defer lease.Release()
	outcome, err := w.runStep(t.Context())
	if outcome != autoLinkStepConflict || err != nil {
		t.Fatalf("during maintenance lease: outcome=%v err=%v, want conflict/nil", outcome, err)
	}
}

func TestCredentialLineageAutoLinkSingleLoopIdleWakeAndBoundedDeadline(t *testing.T) {
	var (
		calls       atomic.Int32
		active      atomic.Int32
		maxActive   atomic.Int32
		sawDeadline atomic.Bool
	)
	stepSeen := make(chan int32, 8)
	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(ctx context.Context) (bool, error) {
			if _, ok := ctx.Deadline(); ok {
				sawDeadline.Store(true)
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer active.Add(-1)

			n := calls.Add(1)
			stepSeen <- n
			return n == 1, nil
		},
	}, CredentialLineageAutoLinkOptions{
		Eligible: func(context.Context) (bool, error) { return true, nil },
	})
	w.maintenanceActive = func() bool { return false }
	w.beginMutation = func() (func(), bool) { return func() {}, false }
	w.holdActivatedChan = nil
	w.initialDelay = 5 * time.Millisecond
	w.stepInterval = 10 * time.Millisecond
	w.idlePollInterval = time.Hour
	w.conflictDelay = 10 * time.Millisecond
	w.stepTimeout = time.Second

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Repeated Start calls must launch only one loop.
	w.Start(ctx)
	w.Start(ctx)

	for want := int32(1); want <= 2; want++ {
		select {
		case got := <-stepSeen:
			if got != want {
				t.Fatalf("step = %d, want %d", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for step %d", want)
		}
	}

	// Idle worker should not scan again until Wake or idlePollInterval.
	select {
	case unexpected := <-stepSeen:
		t.Fatalf("idle worker ran unexpected step %d", unexpected)
	case <-time.After(40 * time.Millisecond):
	}

	w.Wake()
	select {
	case got := <-stepSeen:
		if got != 3 {
			t.Fatalf("woken step = %d, want 3", got)
		}
	case <-time.After(time.Second):
		t.Fatal("Wake did not trigger idle poll step")
	}

	w.Wait()
	if maxActive.Load() != 1 {
		t.Fatalf("max concurrent steps = %d, want 1", maxActive.Load())
	}
	if !sawDeadline.Load() {
		t.Fatal("expected HistoryStep to receive a bounded context deadline")
	}

	// Start after Wait must be a no-op.
	w.Start(t.Context())
	select {
	case unexpected := <-stepSeen:
		t.Fatalf("stopped worker restarted and ran step %d", unexpected)
	case <-time.After(25 * time.Millisecond):
	}
}

func TestCredentialLineageAutoLinkResetsFailureBackoffAfterSuccess(t *testing.T) {
	var calls atomic.Int32
	stepTimes := make(chan time.Time, 8)
	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(context.Context) (bool, error) {
			n := calls.Add(1)
			stepTimes <- time.Now()
			switch n {
			case 1, 2:
				return false, errors.New("transient sqlite busy")
			default:
				return false, nil
			}
		},
	}, CredentialLineageAutoLinkOptions{
		Eligible: func(context.Context) (bool, error) { return true, nil },
	})
	w.maintenanceActive = func() bool { return false }
	w.beginMutation = func() (func(), bool) { return func() {}, false }
	w.holdActivatedChan = nil
	w.initialDelay = 1 * time.Millisecond
	w.stepInterval = 5 * time.Millisecond
	w.idlePollInterval = 5 * time.Millisecond
	w.retryBaseDelay = 40 * time.Millisecond
	w.retryMaxDelay = 160 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.Start(ctx)
	defer w.Wait()

	var ts [4]time.Time
	for i := range ts {
		select {
		case ts[i] = <-stepTimes:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for step %d", i+1)
		}
	}
	if gap := ts[2].Sub(ts[1]); gap < 60*time.Millisecond {
		t.Fatalf("second error backoff gap = %v, want >= 60ms", gap)
	}
	if gap := ts[3].Sub(ts[2]); gap >= 60*time.Millisecond {
		t.Fatalf("post-success idle gap = %v, want < 60ms (backoff should reset)", gap)
	}
}

func TestCredentialLineageAutoLinkWaitCancelsAndDrainsInflightStep(t *testing.T) {
	entered := make(chan struct{})
	exited := make(chan struct{})
	var doneCalls atomic.Int32

	w := NewCredentialLineageAutoLinkWorker(fakeHistoryStepper{
		fn: func(ctx context.Context) (bool, error) {
			close(entered)
			<-ctx.Done()
			time.Sleep(10 * time.Millisecond)
			close(exited)
			return false, ctx.Err()
		},
	}, CredentialLineageAutoLinkOptions{
		Eligible: func(context.Context) (bool, error) { return true, nil },
	})
	w.maintenanceActive = func() bool { return false }
	w.beginMutation = func() (func(), bool) {
		return func() { doneCalls.Add(1) }, false
	}
	w.holdActivatedChan = nil
	w.initialDelay = time.Hour
	w.stepTimeout = 10 * time.Second

	w.Start(t.Context())
	w.Wake()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("Wake did not cut short initialDelay to start HistoryStep")
	}

	w.Wait()
	select {
	case <-exited:
	default:
		t.Fatal("Wait returned before in-flight HistoryStep exited")
	}
	if doneCalls.Load() != 1 {
		t.Fatalf("doneCalls = %d, want 1 after Wait", doneCalls.Load())
	}
}
