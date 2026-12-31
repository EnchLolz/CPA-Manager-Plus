package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

type stubLauncherServer struct {
	mu                sync.Mutex
	status            LauncherSlotStatus
	statusErr         bool
	activateErrStatus int
	rollbackErrStatus int
	rollbackDropConn  bool
	abortFailCount    int
	activateDropConn  bool
	activateDelay     time.Duration
	activateCalls     []LauncherActivateRequest
	abortOutcome      string
	abortErr          bool
	abortCalls        []string
	server            *httptest.Server
}

func newStubLauncherServer(t *testing.T, initial LauncherSlotStatus) *stubLauncherServer {
	t.Helper()
	st := &stubLauncherServer{
		status:       initial,
		abortOutcome: LauncherAbortOutcomeAborted,
	}
	st.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/launcher/slot/status":
			st.mu.Lock()
			errOut := st.statusErr
			snap := st.status
			st.mu.Unlock()
			if errOut {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(snap)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/launcher/slot/activate":
			var req LauncherActivateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			st.mu.Lock()
			st.activateCalls = append(st.activateCalls, req)
			drop := st.activateDropConn
			errStatus := st.activateErrStatus
			delay := st.activateDelay
			st.mu.Unlock()
			if delay > 0 {
				time.Sleep(delay)
			}
			if drop {
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if errStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(errStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  "slot_not_staged",
					"error": "rejected by launcher",
				})
				return
			}
			st.mu.Lock()
			st.status.State = "trial"
			st.status.ActiveSlot = req.TargetVersion
			st.status.ActiveAttemptID = req.AttemptID
			st.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(SlotActionAccepted{
				Accepted:            true,
				TargetVersion:       req.TargetVersion,
				TrialTimeoutSeconds: 60,
				AttemptID:           req.AttemptID,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/launcher/slot/abort-attempt":
			var req struct {
				AttemptID string `json:"attempt_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			st.mu.Lock()
			st.abortCalls = append(st.abortCalls, req.AttemptID)
			errOut := st.abortErr
			if !errOut && st.abortFailCount > 0 {
				st.abortFailCount--
				errOut = true
			}
			outcome := st.abortOutcome
			st.mu.Unlock()
			if errOut {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(LauncherAbortAttemptResponse{
				AttemptID: req.AttemptID,
				Outcome:   outcome,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/launcher/slot/rollback":
			var req LauncherRollbackRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			st.mu.Lock()
			dropConn := st.rollbackDropConn
			errStatus := st.rollbackErrStatus
			prevSlot := st.status.PreviousSlot
			st.mu.Unlock()
			if dropConn {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, hijackErr := hj.Hijack(); hijackErr == nil {
						_ = conn.Close()
						return
					}
				}
			}
			if errStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(errStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  "rollback_blocked",
					"error": "rejected by launcher",
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(SlotActionAccepted{
				Accepted:            true,
				TargetVersion:       prevSlot,
				TrialTimeoutSeconds: 60,
				AttemptID:           req.AttemptID,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(st.server.Close)
	return st
}

func newAsyncTestService(t *testing.T, launcherSrv *stubLauncherServer, statePath string) *Service {
	t.Helper()
	t.Cleanup(func() {
		middleware.ReleaseProcessTrialHold()
	})
	tokenFile := filepath.Join(t.TempDir(), "launcher-token")
	if err := os.WriteFile(tokenFile, []byte("test-token\n"), 0o600); err != nil {
		t.Fatalf("write launcher token: %v", err)
	}
	client, err := NewLauncherClient(launcherSrv.server.URL, tokenFile)
	if err != nil {
		t.Fatalf("NewLauncherClient: %v", err)
	}
	st := &memoryStore{}
	svc := New(st, "v2.0.0-beta.7", strings.Repeat("1", 40), false)
	svc.WithLauncherClient(client).
		WithCurrentSchemaGeneration(4).
		WithHostPlatform("linux", "amd64")
	if statePath != "" {
		svc.SetActivationStatePath(statePath)
	}
	svc.SetAsyncLogger(func(string, ...any) {})
	return svc
}
func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestActivateSlotAsync_DecouplesSnapshotFromRequestCancel(t *testing.T) {
	launcher := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		BaseVersion:    "v2.0.0-beta.5",
		RunningVersion: "v2.0.0-beta.7",
		ActiveSlot:     "v2.0.0-beta.7",
		StagedSlots:    []string{"v2.0.0-rc.1"},
	})
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
	svc := newAsyncTestService(t, launcher, statePath)

	var logsMu sync.Mutex
	var logs []string
	svc.SetAsyncLogger(func(format string, args ...any) {
		logsMu.Lock()
		logs = append(logs, format)
		logsMu.Unlock()
	})

	snapDir := filepath.Join(tmpDir, "backups", "pre-slot-test")
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		t.Fatalf("mkdir snapDir: %v", err)
	}

	snapStarted := make(chan struct{})
	releaseSnap := make(chan struct{})
	var fenceReleased atomic.Bool
	svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
		return func() { fenceReleased.Store(true) }, nil
	})
	svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		close(snapStarted)
		select {
		case <-releaseSnap:
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
		if onPhase != nil {
			onPhase(ActivationPhaseVerifyingSnapshot)
		}
		return snapDir, 4, nil
	})
	svc.SetCollectorInfo(func() CollectorActivationInfo {
		return CollectorActivationInfo{Mode: "subscription", RetentionMS: 60_000, RetentionKnown: true, Running: true}
	})

	reqCtx, cancelReq := context.WithCancel(context.Background())
	start := time.Now()
	accepted, err := svc.ActivateSlotWithOptions(reqCtx, "v2.0.0-rc.1", "attempt-0123456789abcdef", ActivationModeAsyncV1)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ActivateSlotWithOptions async failed: %v", err)
	}
	if !accepted.Accepted || accepted.ActivationMode != ActivationModeAsyncV1 || accepted.Phase != ActivationPhaseAccepted {
		t.Fatalf("unexpected accepted response: %+v", accepted)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("expected immediate 202 acceptance before snapshot, took %v", elapsed)
	}

	// Simulate reverse proxy 504 / browser disconnect right after 202.
	cancelReq()

	<-snapStarted
	// Poll status while snapshot is in progress.
	st, err := svc.StatusWithAttempt(context.Background(), "attempt-0123456789abcdef")
	if err != nil {
		t.Fatalf("StatusWithAttempt failed: %v", err)
	}
	if st.SelfUpdate == nil || st.SelfUpdate.ActivationOperation == nil {
		t.Fatalf("expected activation_operation in status")
	}
	if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseSnapshotting {
		t.Fatalf("expected snapshotting phase, got %s", st.SelfUpdate.ActivationOperation.Phase)
	}
	if len(st.SelfUpdate.Capabilities) == 0 || st.SelfUpdate.Capabilities[0] != AsyncActivationCapabilityV1 {
		t.Fatalf("expected async_activation_v1 capability, got %v", st.SelfUpdate.Capabilities)
	}

	close(releaseSnap)

	waitForCondition(t, 2*time.Second, func() bool {
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-0123456789abcdef")
		return err == nil && st.SelfUpdate != nil && st.SelfUpdate.ActivationOperation != nil &&
			st.SelfUpdate.ActivationOperation.Phase == ActivationPhaseActivating &&
			st.SelfUpdate.ActivationOperation.HandoffConfirmed
	}, "handoff_confirmed")

	if fenceReleased.Load() {
		t.Fatalf("write fence must NOT be released after confirmed handoff")
	}
	launcher.mu.Lock()
	calls := len(launcher.activateCalls)
	launcher.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected exactly 1 launcher activate call, got %d", calls)
	}

	// H2: Launcher projects in-memory pendingSwitch as state=trial while still on beta.7;
	// Manager must keep phase=activating until running_version matches target_version.
	st, err = svc.StatusWithAttempt(context.Background(), "attempt-0123456789abcdef")
	if err != nil {
		t.Fatalf("StatusWithAttempt failed: %v", err)
	}
	if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseActivating {
		t.Fatalf("expected activating while running_version is still beta.7, got %s", st.SelfUpdate.ActivationOperation.Phase)
	}

	// Once target version is running in trial, phase becomes trial.
	launcher.mu.Lock()
	launcher.status.RunningVersion = "v2.0.0-rc.1"
	launcher.mu.Unlock()
	st, err = svc.StatusWithAttempt(context.Background(), "attempt-0123456789abcdef")
	if err != nil {
		t.Fatalf("StatusWithAttempt failed: %v", err)
	}
	if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseTrial {
		t.Fatalf("expected trial once running_version matches target, got %s", st.SelfUpdate.ActivationOperation.Phase)
	}

	// Once committed, resolves to committed and moves to history.
	launcher.mu.Lock()
	launcher.status.State = "committed"
	launcher.status.ActiveAttemptID = ""
	launcher.status.LastAttemptID = "attempt-0123456789abcdef"
	launcher.mu.Unlock()
	st, err = svc.StatusWithAttempt(context.Background(), "attempt-0123456789abcdef")
	if err != nil {
		t.Fatalf("StatusWithAttempt failed: %v", err)
	}
	if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseCommitted || st.SelfUpdate.ActivationOperation.WriteHoldActive {
		t.Fatalf("expected committed with write_hold_active=false, got %+v", st.SelfUpdate.ActivationOperation)
	}

	// Verify state file permissions are 0600.
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("stat state file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 state file perms, got %o", info.Mode().Perm())
	}
	logsMu.Lock()
	logCount := len(logs)
	logsMu.Unlock()
	if logCount == 0 {
		t.Fatalf("expected structured async logs")
	}
}

func TestActivateSlotAsync_WriteFenceWaitsForAllInflightWithoutSelfDeadlock(t *testing.T) {
	launcher := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		BaseVersion:    "v2.0.0-beta.5",
		RunningVersion: "v2.0.0-beta.7",
		ActiveSlot:     "v2.0.0-beta.7",
		StagedSlots:    []string{"v2.0.0-rc.1"},
	})
	svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })
	var snapshotStarted atomic.Bool
	svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
		middleware.EngageProcessTrialHold()
		if err := middleware.WaitOtherInflightMutations(ctx); err != nil {
			middleware.ReleaseProcessTrialHold()
			return nil, err
		}
		return func() { middleware.ReleaseProcessTrialHold() }, nil
	})
	svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		snapshotStarted.Store(true)
		return filepath.Join(t.TempDir(), "snap"), 4, nil
	})

	// Hold an active background mutation AND an active HTTP mutation on the real TrialHoldGate.
	finishBg, blocked := middleware.BeginBackgroundMutation()
	if blocked {
		t.Fatalf("expected BeginBackgroundMutation to succeed")
	}
	otherHTTPStarted := make(chan struct{})
	releaseOtherHTTP := make(chan struct{})
	otherHTTPDone := make(chan struct{})
	otherHandler := gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(otherHTTPStarted)
		<-releaseOtherHTTP
		w.WriteHeader(http.StatusOK)
	}))
	go func() {
		defer close(otherHTTPDone)
		req := httptest.NewRequest(http.MethodPost, "/api/v2/other-mutation", nil)
		otherHandler.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-otherHTTPStarted

	// Call ActivateSlotWithOptions from inside a gate-wrapped HTTP POST (carries trialHoldTrackedMutationKey!).
	activateHandler := gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := svc.ActivateSlotWithOptions(r.Context(), "v2.0.0-rc.1", "attempt-1111222233334444", ActivationModeAsyncV1)
		if err != nil {
			t.Errorf("activate failed: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	rec := httptest.NewRecorder()
	activateHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/usage-service/updates/slot/activate", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}

	// Because otherHTTP and bgMutation are STILL in flight, snapshot MUST NOT start!
	time.Sleep(100 * time.Millisecond)
	if snapshotStarted.Load() {
		t.Fatalf("H1 VIOLATION: snapshot started while another HTTP & background mutation were still in flight!")
	}

	// Release only background mutation; otherHTTP is still running -> snapshot STILL must not start!
	finishBg()
	time.Sleep(100 * time.Millisecond)
	if snapshotStarted.Load() {
		t.Fatalf("H1 VIOLATION: snapshot started while final in-flight HTTP mutation was still running (selfCount leak)!")
	}

	// Release final in-flight HTTP mutation -> now snapshot MUST proceed and hand off cleanly!
	close(releaseOtherHTTP)
	<-otherHTTPDone

	waitForCondition(t, 2*time.Second, func() bool {
		return snapshotStarted.Load()
	}, "snapshot to start once inflight reaches 0")
	waitForCondition(t, 2*time.Second, func() bool {
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-1111222233334444")
		return err == nil && st.SelfUpdate != nil && st.SelfUpdate.ActivationOperation != nil &&
			st.SelfUpdate.ActivationOperation.HandoffConfirmed
	}, "background activation to finish writing state before TempDir cleanup")
}

func TestActivateSlotAsync_PhaseBudgetCapsFenceIndependently(t *testing.T) {
	launcher := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		BaseVersion:    "v2.0.0-beta.5",
		RunningVersion: "v2.0.0-beta.7",
		ActiveSlot:     "v2.0.0-beta.7",
		StagedSlots:    []string{"v2.0.0-rc.1"},
	})
	svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))
	// Total budget is 5s, but fence cap is 80ms -> fence MUST time out around 80ms, not 5s.
	svc.SetAsyncActivationBudgets(80*time.Millisecond, 2*time.Second, 5*time.Second)
	svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})

	start := time.Now()
	_, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", "attempt-aaaa1111bbbb2222", ActivationModeAsyncV1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	waitForCondition(t, 1*time.Second, func() bool {
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-aaaa1111bbbb2222")
		return err == nil && st.SelfUpdate != nil && st.SelfUpdate.ActivationOperation != nil &&
			st.SelfUpdate.ActivationOperation.Phase == ActivationPhaseFailed
	}, "fence timeout failure")
	if time.Since(start) > 1*time.Second {
		t.Fatalf("fence cap was not enforced independently of total budget")
	}
}

func TestActivateSlotAsync_IdempotencyConflictAndExclusivity(t *testing.T) {
	launcher := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		BaseVersion:    "v2.0.0-beta.5",
		RunningVersion: "v2.0.0-beta.7",
		ActiveSlot:     "v2.0.0-beta.7",
		StagedSlots:    []string{"v2.0.0-rc.1", "v2.0.0-rc.2"},
	})
	svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))

	blockSnap := make(chan struct{})
	var snapCount atomic.Int32
	svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		snapCount.Add(1)
		<-blockSnap
		return "", 0, errors.New("forced fail")
	})

	attemptID := "attempt-cccc3333dddd4444"
	first, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", attemptID, ActivationModeAsyncV1)
	if err != nil || !first.Accepted {
		t.Fatalf("first activate failed: %v %+v", err, first)
	}

	// Same attempt_id + same target -> idempotent 202, no second job.
	second, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", attemptID, ActivationModeAsyncV1)
	if err != nil || !second.Accepted || second.AttemptID != attemptID {
		t.Fatalf("idempotent retry failed: %v %+v", err, second)
	}

	// Same attempt_id + different target -> 409 slot_conflict.
	_, err = svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.2", attemptID, ActivationModeAsyncV1)
	var suErr *SelfUpdateError
	if !errors.As(err, &suErr) || suErr.Code != "slot_conflict" {
		t.Fatalf("expected slot_conflict, got %v", err)
	}

	// Different attempt_id -> 409 slot_busy.
	_, err = svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", "attempt-9999888877776666", ActivationModeAsyncV1)
	if !errors.As(err, &suErr) || suErr.Code != "slot_busy" {
		t.Fatalf("expected slot_busy, got %v", err)
	}

	// Concurrent DeleteStagedSlot and sync ActivateSlot must also be blocked.
	_, err = svc.DeleteStagedSlot(context.Background(), "v2.0.0-rc.1")
	if !errors.As(err, &suErr) || suErr.Code != "slot_busy" {
		t.Fatalf("expected DeleteStagedSlot blocked by active async activation, got %v", err)
	}
	_, err = svc.ActivateSlot(context.Background(), "v2.0.0-rc.1", "")
	if !errors.As(err, &suErr) || suErr.Code != "slot_busy" {
		t.Fatalf("expected legacy sync ActivateSlot blocked, got %v", err)
	}

	close(blockSnap)
	waitForCondition(t, 2*time.Second, func() bool {
		st, err := svc.StatusWithAttempt(context.Background(), attemptID)
		return err == nil && st.SelfUpdate != nil && st.SelfUpdate.ActivationOperation != nil &&
			st.SelfUpdate.ActivationOperation.Phase == ActivationPhaseFailed
	}, "forced snapshot fail")
	if snapCount.Load() != 1 {
		t.Fatalf("expected exactly 1 snapshot invocation, got %d", snapCount.Load())
	}
}

func TestActivateSlotAsync_UncertainHandoffArbitration(t *testing.T) {
	cases := []struct {
		name              string
		abortOutcome      string
		abortErr          bool
		wantPhase         string
		wantFenceReleased bool
		wantSnapDeleted   bool
	}{
		{
			name:              "aborted_releases_fence_and_cleans_snapshot",
			abortOutcome:      LauncherAbortOutcomeAborted,
			wantPhase:         ActivationPhaseFailed,
			wantFenceReleased: true,
			wantSnapDeleted:   true,
		},
		{
			name:              "accepted_keeps_fence_and_snapshot",
			abortOutcome:      LauncherAbortOutcomeAccepted,
			wantPhase:         ActivationPhaseActivating,
			wantFenceReleased: false,
			wantSnapDeleted:   false,
		},
		{
			name:              "abort_error_fails_closed_unknown",
			abortErr:          true,
			wantPhase:         ActivationPhaseUnknown,
			wantFenceReleased: false,
			wantSnapDeleted:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			launcher := newStubLauncherServer(t, LauncherSlotStatus{
				Supported:      true,
				State:          "committed",
				BaseVersion:    "v2.0.0-beta.5",
				RunningVersion: "v2.0.0-beta.7",
				ActiveSlot:     "v2.0.0-beta.7",
				StagedSlots:    []string{"v2.0.0-rc.1"},
			})
			launcher.activateDropConn = true
			launcher.abortOutcome = tc.abortOutcome
			launcher.abortErr = tc.abortErr

			tmpDir := t.TempDir()
			snapDir := filepath.Join(tmpDir, "backups", "pre-slot-case")
			if err := os.MkdirAll(snapDir, 0o700); err != nil {
				t.Fatalf("mkdir snapDir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(snapDir, "manifest.json"), []byte(`{}`), 0o600); err != nil {
				t.Fatalf("write manifest: %v", err)
			}
			svc := newAsyncTestService(t, launcher, filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json"))
			var fenceReleased atomic.Bool
			svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
				return func() { fenceReleased.Store(true) }, nil
			})
			svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
				return snapDir, 4, nil
			})

			attemptID := "attempt-eeee5555ffff6666"
			if _, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", attemptID, ActivationModeAsyncV1); err != nil {
				t.Fatalf("activate failed: %v", err)
			}
			waitForCondition(t, 2*time.Second, func() bool {
				st, err := svc.StatusWithAttempt(context.Background(), attemptID)
				if err != nil || st.SelfUpdate == nil || st.SelfUpdate.ActivationOperation == nil {
					return false
				}
				op := st.SelfUpdate.ActivationOperation
				if tc.wantPhase == ActivationPhaseActivating {
					return op.Phase == ActivationPhaseActivating && op.HandoffConfirmed
				}
				return op.Phase == tc.wantPhase
			}, "arbitrated phase "+tc.wantPhase)

			if fenceReleased.Load() != tc.wantFenceReleased {
				t.Fatalf("fenceReleased=%v want %v", fenceReleased.Load(), tc.wantFenceReleased)
			}
			_, statErr := os.Stat(snapDir)
			if tc.wantSnapDeleted && !os.IsNotExist(statErr) {
				t.Fatalf("expected orphan snapshot deleted, statErr=%v", statErr)
			}
			if !tc.wantSnapDeleted && statErr != nil {
				t.Fatalf("expected snapshot preserved, statErr=%v", statErr)
			}
		})
	}
}

func TestActivateSlotAsync_CrashRecoveryPreAndPostIntent(t *testing.T) {
	t.Run("pre_handoff_crash_marks_failed_and_cleans_snapshot", func(t *testing.T) {
		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		snapDir := filepath.Join(tmpDir, "backups", "pre-slot-crash")
		if err := os.MkdirAll(snapDir, 0o700); err != nil {
			t.Fatalf("mkdir snapDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(snapDir, "manifest.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatalf("write snapshot file: %v", err)
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:      "attempt-1234567890abcdef",
				TargetVersion:  "v2.0.0-rc.1",
				Phase:          ActivationPhaseSnapshotting,
				Revision:       3,
				StartedAt:      now,
				PhaseStartedAt: now,
				UpdatedAt:      now,
				SnapshotDir:    snapDir,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-beta.7",
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.RecoverPendingActivation(context.Background())

		if middleware.IsProcessTrialHoldActive() {
			t.Fatalf("pre-handoff crash must NOT engage write hold")
		}
		if _, err := os.Stat(snapDir); !os.IsNotExist(err) {
			t.Fatalf("expected unused pre-handoff snapshot cleaned up")
		}
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-1234567890abcdef")
		if err != nil {
			t.Fatalf("status failed: %v", err)
		}
		op := st.SelfUpdate.ActivationOperation
		if op == nil || op.Phase != ActivationPhaseFailed || op.ErrorCode != "manager_restarted_before_handoff" {
			t.Fatalf("unexpected recovered op: %+v", op)
		}
	})

	t.Run("post_intent_crash_without_launcher_match_fails_closed_with_hold", func(t *testing.T) {
		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		snapDir := filepath.Join(tmpDir, "backups", "pre-slot-post-intent")
		if err := os.MkdirAll(snapDir, 0o700); err != nil {
			t.Fatalf("mkdir snapDir: %v", err)
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:       "attempt-fedcba0987654321",
				TargetVersion:   "v2.0.0-rc.1",
				Phase:           ActivationPhaseActivating,
				Revision:        5,
				StartedAt:       now,
				PhaseStartedAt:  now,
				UpdatedAt:       now,
				SnapshotDir:     snapDir,
				WriteHoldActive: true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-beta.7",
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.RecoverPendingActivation(context.Background())

		if !middleware.IsProcessTrialHoldActive() {
			t.Fatalf("post-intent unverified crash MUST keep process write hold engaged")
		}
		if _, err := os.Stat(snapDir); err != nil {
			t.Fatalf("post-intent snapshot MUST NOT be deleted when outcome is unverified")
		}
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-fedcba0987654321")
		if err != nil {
			t.Fatalf("status failed: %v", err)
		}
		op := st.SelfUpdate.ActivationOperation
		if op == nil || op.Phase != ActivationPhaseUnknown || !op.WriteHoldActive {
			t.Fatalf("expected fail-closed unknown with write_hold_active=true, got %+v", op)
		}
	})

	t.Run("corrupt_state_file_fails_closed_without_overwriting", func(t *testing.T) {
		tmpDir := t.TempDir()
		stateDir := filepath.Join(tmpDir, "runtime-state")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		statePath := filepath.Join(stateDir, "slot-activation-state.json")
		if err := os.WriteFile(statePath, []byte("{corrupt-json"), 0o600); err != nil {
			t.Fatalf("write corrupt: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-beta.7",
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.RecoverPendingActivation(context.Background())

		_, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", "attempt-0000111122223333", ActivationModeAsyncV1)
		var suErr *SelfUpdateError
		if !errors.As(err, &suErr) || suErr.Code != "activation_state_corrupt" {
			t.Fatalf("expected activation_state_corrupt, got %v", err)
		}
		raw, err := os.ReadFile(statePath)
		if err != nil || string(raw) != "{corrupt-json" {
			t.Fatalf("corrupt state file must be preserved untouched, got %q err=%v", string(raw), err)
		}
	})
}

func TestLauncherReconciliationRequiresExplicitTerminalState(t *testing.T) {
	const attemptID = "attempt-0123456789abcdef"
	const targetVersion = "v2.0.0-rc.1"
	for _, tc := range []struct {
		name, state, activeID string
	}{
		{name: "trial_without_active_id", state: "trial"},
		{name: "awaiting_group_exit", state: "awaiting_group_exit"},
		{name: "recovery_required", state: "recovery_required"},
		{name: "decided", state: "decided"},
		{name: "future_state", state: "future_transition"},
		{name: "missing_state"},
		{name: "terminal_with_active_id", state: "rolled_back", activeID: attemptID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, record := range []string{"corrupt", "post_intent"} {
				t.Run(record, func(t *testing.T) {
					t.Setenv("CPAMP_TRIAL_HOLD", "")
					middleware.SetProcessTrialHoldGate(middleware.NewTrialHoldGate(false, ""))
					t.Cleanup(func() {
						middleware.ReleaseProcessStartupWriteFreeze()
						middleware.SetProcessTrialHoldGate(nil)
					})
					dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
					statePath := ActivationStatePathForDB(dbPath)
					const corruptJSON = "{corrupt-json"
					if record == "corrupt" {
						if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(statePath, []byte(corruptJSON), 0o600); err != nil {
							t.Fatal(err)
						}
					} else {
						now := time.Now().UTC().Format(time.RFC3339Nano)
						if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
							SchemaVersion: activationStateSchemaVersion,
							Active: &persistedActivationRecord{
								AttemptID:       attemptID,
								TargetVersion:   targetVersion,
								Phase:           ActivationPhaseActivating,
								Revision:        1,
								StartedAt:       now,
								PhaseStartedAt:  now,
								UpdatedAt:       now,
								WriteHoldActive: true,
							},
						}); err != nil {
							t.Fatal(err)
						}
					}
					ls := LauncherSlotStatus{
						Supported:          true,
						State:              tc.state,
						RunningVersion:     "v2.0.0-beta.7",
						ActiveAttemptID:    tc.activeID,
						LastAttemptID:      attemptID,
						LastRolledBackSlot: targetVersion,
					}
					stub := newStubLauncherServer(t, ls)
					svc := newAsyncTestService(t, stub, statePath)
					launcher, _, _, _, _, _, _, _, _ := svc.slotSettings()
					t.Setenv(LauncherControlURLEnv, stub.server.URL)
					t.Setenv(LauncherTokenFileEnv, launcher.tokenFile)

					if !PreEngageActivationWriteHoldIfPending(dbPath) || !middleware.IsProcessStartupWriteFreezeActive() || !middleware.IsProcessTrialHoldActive() {
						t.Fatal("pre-open reconciliation must hold writes until terminal publication")
					}
					initCalls, settledCalls := 0, 0
					svc.WithPostFreezeInitHook(func(context.Context) error {
						initCalls++
						return nil
					})
					svc.WithActivationSettledHook(func() { settledCalls++ })
					svc.RecoverPendingActivation(context.Background())
					if initCalls != 0 || settledCalls != 0 || !middleware.IsProcessStartupWriteFreezeActive() || !middleware.IsProcessTrialHoldActive() {
						t.Fatal("recovery must not resume startup or release writes before terminal publication")
					}
					if op := synthesizeOperationFromLauncher(ls, ls.RunningVersion, attemptID); op != nil && (!op.WriteHoldActive || isTerminalActivationPhase(op.Phase)) {
						t.Fatalf("nonterminal launcher state projected as settled: %+v", op)
					}
					if record == "post_intent" {
						persisted, corrupt, err := readPersistedActivationState(statePath)
						if err != nil || corrupt || persisted.Active == nil || !persisted.Active.WriteHoldActive || len(persisted.History) != 0 {
							t.Fatalf("nonterminal attempt persisted as settled: %+v corrupt=%t err=%v", persisted, corrupt, err)
						}
					}

					stub.mu.Lock()
					stub.status.State = "rolled_back"
					stub.status.ActiveAttemptID = ""
					stub.mu.Unlock()
					svc.RecoverPendingActivation(context.Background())
					if initCalls != 1 || settledCalls != 1 || middleware.IsProcessSelfUpdateHoldActive() {
						t.Fatalf("verified terminal rollback did not release writes: init=%d settled=%d", initCalls, settledCalls)
					}
					if record == "corrupt" {
						raw, err := os.ReadFile(statePath)
						if err != nil || string(raw) != corruptJSON {
							t.Fatalf("corrupt state must not be overwritten: %q err=%v", raw, err)
						}
					} else {
						persisted, corrupt, err := readPersistedActivationState(statePath)
						if err != nil || corrupt || persisted.Active != nil || len(persisted.History) != 1 || persisted.History[0].Phase != ActivationPhaseRolledBack {
							t.Fatalf("terminal rollback not archived: %+v corrupt=%t err=%v", persisted, corrupt, err)
						}
					}
				})
			}
		})
	}
}

func TestActivateSlotAsync_ObservationErrorPreservesOperationAndAttemptIsolation(t *testing.T) {
	launcher := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		BaseVersion:    "v2.0.0-beta.5",
		RunningVersion: "v2.0.0-beta.7",
		ActiveSlot:     "v2.0.0-beta.7",
		StagedSlots:    []string{"v2.0.0-rc.1"},
	})
	svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))

	snapEntered := make(chan struct{})
	releaseSnap := make(chan struct{})
	svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		close(snapEntered)
		select {
		case <-releaseSnap:
			return "", 0, errors.New("done")
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	})

	attemptID := "attempt-7777666655554444"
	if _, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", attemptID, ActivationModeAsyncV1); err != nil {
		t.Fatalf("activate failed: %v", err)
	}
	<-snapEntered

	// Transient Launcher /status outage while Manager is snapshotting.
	launcher.mu.Lock()
	launcher.statusErr = true
	launcher.mu.Unlock()

	st, err := svc.StatusWithAttempt(context.Background(), attemptID)
	if err != nil {
		t.Fatalf("StatusWithAttempt failed: %v", err)
	}
	if st.SelfUpdate == nil {
		t.Fatalf("expected self_update")
	}
	if st.SelfUpdate.ObservationError != "launcher_unavailable" {
		t.Fatalf("expected observation_error=launcher_unavailable, got %q", st.SelfUpdate.ObservationError)
	}
	if st.SelfUpdate.ActivationOperation == nil || st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseSnapshotting {
		t.Fatalf("M3 VIOLATION: observation error must NOT wipe activation_operation, got %+v", st.SelfUpdate.ActivationOperation)
	}

	// Querying a different unknown attempt_id must NOT return the active attempt's record.
	otherSt, err := svc.StatusWithAttempt(context.Background(), "attempt-0000000000000001")
	if err != nil {
		t.Fatalf("StatusWithAttempt(other) failed: %v", err)
	}
	if otherSt.SelfUpdate.ActivationOperation != nil {
		t.Fatalf("expected nil activation_operation for unmatched queried attempt_id, got %+v", otherSt.SelfUpdate.ActivationOperation)
	}

	// Graceful shutdown cleanly stops pre-handoff background task.
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := svc.StopAndWait(stopCtx); err != nil {
		t.Fatalf("StopAndWait failed: %v", err)
	}
	close(releaseSnap)

	stAfter, err := svc.StatusWithAttempt(context.Background(), attemptID)
	if err != nil {
		t.Fatalf("StatusWithAttempt after stop failed: %v", err)
	}
	if stAfter.SelfUpdate.ActivationOperation == nil ||
		stAfter.SelfUpdate.ActivationOperation.Phase != ActivationPhaseFailed ||
		!strings.EqualFold(stAfter.SelfUpdate.ActivationOperation.ErrorCode, "manager_restarted_before_handoff") {
		t.Fatalf("expected manager_restarted_before_handoff after graceful pre-handoff stop, got %+v", stAfter.SelfUpdate.ActivationOperation)
	}
}

// TestActivateSlotAsync_ReviewRegressions covers all BackendDiffReview findings:
// H-1 (no deadlock when launcher unavailable on RecoverPendingActivation),
// H-2 (PreEngageActivationWriteHoldIfPending before DB/startup work),
// H-3 (concurrent StatusWithAttempt during Stage 3 activating does not race),
// H-4 (committed/rolled_back running_version verification),
// H-5 (persist failure after activating intent fails closed),
// M-1 (symlink rejection & corrupt history rejection),
// M-2 (pruneHistoryLocked never evicts non-terminal protected records),
// M-3 (sync ActivateSlot blocks PrepareSlot/DeleteStagedSlot via s.activating).
func TestActivateSlotAsync_ReviewRegressions(t *testing.T) {
	t.Run("H1_recover_pending_no_deadlock_when_launcher_unavailable", func(t *testing.T) {
		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:       "attempt-1111aaaa2222bbbb",
				TargetVersion:   "v2.0.0-rc.1",
				Phase:           ActivationPhaseActivating,
				Revision:        4,
				StartedAt:       now,
				PhaseStartedAt:  now,
				UpdatedAt:       now,
				WriteHoldActive: true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{Supported: true})
		launcher.statusErr = true
		svc := newAsyncTestService(t, launcher, statePath)
		svc.RecoverPendingActivation(context.Background())
		if !middleware.IsProcessTrialHoldActive() {
			t.Fatalf("expected fail-closed write hold when launcher unavailable on recovery")
		}
		st, err := svc.StatusWithAttempt(context.Background(), "attempt-1111aaaa2222bbbb")
		if err != nil || st.SelfUpdate == nil || st.SelfUpdate.ActivationOperation == nil {
			t.Fatalf("unexpected status: %v %+v", err, st.SelfUpdate)
		}
		if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseUnknown {
			t.Fatalf("expected unknown phase, got %s", st.SelfUpdate.ActivationOperation.Phase)
		}
	})

	t.Run("H2_pre_engage_write_hold_before_startup_mutations", func(t *testing.T) {
		t.Cleanup(func() { middleware.ReleaseProcessTrialHold() })
		tmpDir := t.TempDir()
		dbPath := filepath.Join(tmpDir, "cpamp.db")
		statePath := ActivationStatePathForDB(dbPath)
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:      "attempt-2222bbbb3333cccc",
				TargetVersion:  "v2.0.0-rc.1",
				Phase:          ActivationPhaseActivating,
				Revision:       4,
				StartedAt:      now,
				PhaseStartedAt: now,
				UpdatedAt:      now,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if !PreEngageActivationWriteHoldIfPending(dbPath) || !middleware.IsProcessTrialHoldActive() {
			t.Fatalf("expected PreEngageActivationWriteHoldIfPending to engage write hold")
		}
	})

	t.Run("H3_concurrent_poll_during_stage3_does_not_settle_or_release", func(t *testing.T) {
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			BaseVersion:    "v2.0.0-beta.5",
			RunningVersion: "v2.0.0-beta.7",
			ActiveSlot:     "v2.0.0-beta.7",
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		launcher.activateDelay = 120 * time.Millisecond
		svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))
		var fenceReleased atomic.Bool
		svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
			return func() { fenceReleased.Store(true) }, nil
		})
		svc.SetPreSlotSnapshotWithProgress(func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
			return filepath.Join(t.TempDir(), "snap"), 4, nil
		})
		attemptID := "attempt-3333cccc4444dddd"
		if _, err := svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.1", attemptID, ActivationModeAsyncV1); err != nil {
			t.Fatalf("activate failed: %v", err)
		}
		// Hammer concurrent StatusWithAttempt while Stage 3 launcher.Activate is in flight.
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 10 {
					_, _ = svc.StatusWithAttempt(context.Background(), attemptID)
					time.Sleep(10 * time.Millisecond)
				}
			}()
		}
		wg.Wait()
		waitForCondition(t, 2*time.Second, func() bool {
			st, err := svc.StatusWithAttempt(context.Background(), attemptID)
			return err == nil && st.SelfUpdate != nil && st.SelfUpdate.ActivationOperation != nil &&
				st.SelfUpdate.ActivationOperation.HandoffConfirmed
		}, "stage3 handoff confirmed cleanly")
		if fenceReleased.Load() {
			t.Fatalf("H3 VIOLATION: write fence released during Stage 3")
		}
	})

	t.Run("H4_committed_version_mismatch_stays_fail_closed", func(t *testing.T) {
		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		now := time.Now().UTC().Format(time.RFC3339Nano)
		attemptID := "attempt-4444dddd5555eeee"
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:       attemptID,
				TargetVersion:   "v2.0.0-rc.1",
				Phase:           ActivationPhaseActivating,
				Revision:        4,
				StartedAt:       now,
				PhaseStartedAt:  now,
				UpdatedAt:       now,
				WriteHoldActive: true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		// Launcher claims committed with matching attempt_id, but running_version is still beta.7!
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-beta.7",
			ActiveSlot:     "v2.0.0-beta.7",
			LastAttemptID:  attemptID,
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.RecoverPendingActivation(context.Background())
		if !middleware.IsProcessTrialHoldActive() {
			t.Fatalf("H4 VIOLATION: must NOT release write hold when committed running_version mismatches target")
		}
		st, err := svc.StatusWithAttempt(context.Background(), attemptID)
		if err != nil || st.SelfUpdate == nil || st.SelfUpdate.ActivationOperation == nil {
			t.Fatalf("unexpected status: %v", err)
		}
		if st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseUnknown {
			t.Fatalf("expected unknown on version mismatch, got %s", st.SelfUpdate.ActivationOperation.Phase)
		}
	})

	t.Run("M1_symlink_state_file_rejected_and_M2_protected_history_never_evicted", func(t *testing.T) {
		tmpDir := t.TempDir()
		stateDir := filepath.Join(tmpDir, "runtime-state")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		target := filepath.Join(tmpDir, "elsewhere.json")
		if err := os.WriteFile(target, []byte(`{"schema_version":1}`), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		symlinkPath := filepath.Join(stateDir, "slot-activation-state.json")
		if err := os.Symlink(target, symlinkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		_, corrupt, err := readPersistedActivationState(symlinkPath)
		if err == nil || !corrupt {
			t.Fatalf("M1 VIOLATION: symlink state file must be rejected as corrupt")
		}

		// M2: pruneHistoryLocked keeps non-terminal protected record even when >10 terminal entries exist.
		svc := &Service{}
		now := time.Now().UTC()
		nowStr := now.Format(time.RFC3339Nano)
		hist := []persistedActivationRecord{
			{AttemptID: "attempt-0000000000000000", TargetVersion: "v2.0.0-rc.1", Phase: ActivationPhaseRecoveryRequired, UpdatedAt: nowStr},
		}
		for i := 1; i <= DefaultAsyncHistoryLimit+5; i++ {
			hist = append(hist, persistedActivationRecord{
				AttemptID:     "attempt-11111111111111" + string(rune('a'+(i%20))) + string(rune('0'+(i%10))),
				TargetVersion: "v2.0.0-rc.1",
				Phase:         ActivationPhaseFailed,
				UpdatedAt:     nowStr,
				FinishedAt:    nowStr,
			})
		}
		svc.asyncState.History = hist
		svc.pruneHistoryLocked(now)
		foundProtected := false
		for _, r := range svc.asyncState.History {
			if r.AttemptID == "attempt-0000000000000000" {
				foundProtected = true
				break
			}
		}
		if !foundProtected {
			t.Fatalf("M2 VIOLATION: non-terminal recovery_required entry was evicted")
		}
	})

	t.Run("M3_sync_activation_blocks_delete_staged_slot", func(t *testing.T) {
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-beta.7",
			ActiveSlot:     "v2.0.0-beta.7",
			StagedSlots:    []string{"v2.0.0-rc.1"},
		})
		svc := newAsyncTestService(t, launcher, filepath.Join(t.TempDir(), "state.json"))
		entered := make(chan struct{})
		release := make(chan struct{})
		svc.WithPreSlotSnapshot(func(ctx context.Context, targetVersion string) (string, int, error) {
			close(entered)
			<-release
			return "", 0, errors.New("stop")
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = svc.ActivateSlot(context.Background(), "v2.0.0-rc.1", "")
		}()
		<-entered
		_, err := svc.DeleteStagedSlot(context.Background(), "v2.0.0-rc.1")
		var suErr *SelfUpdateError
		if !errors.As(err, &suErr) || suErr.Code != "slot_busy" {
			t.Fatalf("M3 VIOLATION: DeleteStagedSlot must be blocked during sync ActivateSlot, got %v", err)
		}
		close(release)
		<-done
	})

	t.Run("R2_synthesize_rollback_uses_last_rolled_back_slot_not_active_slot", func(t *testing.T) {
		attemptID := "attempt-abcdef1234567890"
		// Rolled back from failed v2.0.0-rc.1 to recovered previous slot v2.0.0-beta.7:
		// ActiveSlot == RunningVersion == v2.0.0-beta.7, LastRolledBackSlot == v2.0.0-rc.1.
		ls := LauncherSlotStatus{
			Supported:          true,
			State:              "rolled_back",
			RunningVersion:     "v2.0.0-beta.7",
			ActiveSlot:         "v2.0.0-beta.7",
			LastRolledBackSlot: "v2.0.0-rc.1",
			LastAttemptID:      attemptID,
			LastFailureCode:    "trial_health_timeout",
		}
		op := synthesizeOperationFromLauncher(ls, "v2.0.0-beta.7", attemptID)
		if op == nil {
			t.Fatal("expected synthesized rollback operation")
		}
		if op.Phase != ActivationPhaseRolledBack {
			t.Fatalf("Phase = %q, want %q (error_code=%q)", op.Phase, ActivationPhaseRolledBack, op.ErrorCode)
		}
		if op.TargetVersion != "v2.0.0-rc.1" {
			t.Fatalf("TargetVersion = %q, want v2.0.0-rc.1", op.TargetVersion)
		}
		if op.WriteHoldActive {
			t.Fatalf("expected WriteHoldActive=false on verified rollback")
		}

		// Conversely, if RunningVersion still equals LastRolledBackSlot, fail closed to unknown.
		bad := ls
		bad.RunningVersion = "v2.0.0-rc.1"
		badOp := synthesizeOperationFromLauncher(bad, "v2.0.0-rc.1", attemptID)
		if badOp == nil || badOp.Phase != ActivationPhaseUnknown || !badOp.WriteHoldActive || badOp.ErrorCode != "handoff_outcome_unverified" {
			t.Fatalf("expected fail-closed unknown when still running rolled-back slot, got %+v", badOp)
		}
	})

	t.Run("R4_H1_committed_slot_with_env_trial_hold_releases_local_hold_after_reconcile", func(t *testing.T) {
		t.Setenv("CPAMP_TRIAL_HOLD", "1")
		gate := middleware.NewTrialHoldGate(true, "")
		middleware.SetProcessTrialHoldGate(gate)
		t.Cleanup(func() {
			middleware.ReleaseProcessTrialHold()
			middleware.SetProcessTrialHoldGate(nil)
		})
		// Launcher committed the initial slot via /trial/release without restarting Manager,
		// leaving CPAMP_TRIAL_HOLD=1 in process env while clearing initialEnvPending.
		gate.Release()
		if middleware.IsInitialEnvTrialHoldPending() {
			t.Fatal("expected initialEnvPending=false after gate.Release()")
		}

		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		attemptID := "attempt-1111deadbeef0001"
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:        attemptID,
				TargetVersion:    "v2.0.0-rc.2",
				Phase:            ActivationPhaseUnknown,
				Revision:         4,
				StartedAt:        now,
				PhaseStartedAt:   now,
				UpdatedAt:        now,
				HandoffConfirmed: true,
				WriteHoldActive:  true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:          true,
			State:              "rolled_back",
			RunningVersion:     "v2.0.0-rc.1",
			ActiveSlot:         "v2.0.0-rc.1",
			LastAttemptID:      attemptID,
			LastRolledBackSlot: "v2.0.0-rc.2",
			LastFailureCode:    "trial_health_timeout",
		})
		svc := newAsyncTestService(t, launcher, statePath)
		middleware.EngageProcessTrialHold()
		svc.asyncMu.Lock()
		svc.asyncLocalHold = true
		svc.asyncMu.Unlock()

		st, err := svc.StatusWithAttempt(context.Background(), attemptID)
		if err != nil {
			t.Fatalf("StatusWithAttempt: %v", err)
		}
		if st.SelfUpdate.ActivationOperation == nil || st.SelfUpdate.ActivationOperation.Phase != ActivationPhaseRolledBack {
			t.Fatalf("expected reconciled rolled_back, got %+v", st.SelfUpdate.ActivationOperation)
		}
		if middleware.IsProcessTrialHoldActive() {
			t.Fatal("H-1 regression: process trial hold stayed deadlocked because CPAMP_TRIAL_HOLD=1 remained in env")
		}
	})

	t.Run("R4_H2_post_freeze_init_hook_runs_before_releasing_hold", func(t *testing.T) {
		t.Setenv("CPAMP_TRIAL_HOLD", "")
		t.Setenv("CPAMP_LAUNCHER_CONTROL_URL", "")
		t.Setenv("CPAMP_LAUNCHER_TOKEN_FILE", "")
		t.Cleanup(func() {
			middleware.ReleaseProcessTrialHold()
			middleware.SetProcessTrialHoldGate(nil)
		})
		tmpDir := t.TempDir()
		dbPath := filepath.Join(tmpDir, "usage.sqlite")
		statePath := ActivationStatePathForDB(dbPath)
		attemptID := "attempt-2222deadbeef0002"
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:        attemptID,
				TargetVersion:    "v2.0.0-rc.2",
				Phase:            ActivationPhaseTrial,
				Revision:         5,
				StartedAt:        now,
				PhaseStartedAt:   now,
				UpdatedAt:        now,
				HandoffConfirmed: true,
				WriteHoldActive:  true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}

		// Without reachable launcher at pre-open, freeze + hold both engage.
		if !PreEngageActivationWriteHoldIfPending(dbPath) {
			t.Fatal("expected pre-engage write hold + freeze")
		}
		if !middleware.IsProcessStartupWriteFreezeActive() || !middleware.IsProcessTrialHoldActive() {
			t.Fatal("expected both startup freeze and trial hold active")
		}

		// Later launcher recovers and confirms committed; post-freeze hook must run
		// with startup freeze cleared while TrialHold is still active, then release hold.
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-rc.2",
			ActiveSlot:     "v2.0.0-rc.2",
			LastAttemptID:  attemptID,
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.current = "v2.0.0-rc.2"
		svc.asyncMu.Lock()
		svc.asyncLocalHold = true
		svc.asyncMu.Unlock()
		var hookSawFreeze, hookSawHold, hookRan bool
		svc.WithPostFreezeInitHook(func(context.Context) error {
			hookRan = true
			hookSawFreeze = middleware.IsProcessStartupWriteFreezeActive()
			hookSawHold = middleware.IsProcessTrialHoldActive()
			return nil
		})
		settled := false
		svc.WithActivationSettledHook(func() {
			if !hookRan || middleware.IsProcessSelfUpdateHoldActive() || middleware.SelfUpdateOwnsWriteAuthority() {
				t.Error("settled callback ran before local reconciliation finished")
			}
			settled = true
		})

		if _, err := svc.StatusWithAttempt(context.Background(), attemptID); err != nil {
			t.Fatalf("StatusWithAttempt: %v", err)
		}
		if !hookRan {
			t.Fatal("expected post-freeze init hook to execute before releasing write hold")
		}
		if hookSawFreeze {
			t.Fatal("startup write freeze must be cleared while post-freeze init hook runs")
		}
		if !hookSawHold {
			t.Fatal("TrialHold must remain active while post-freeze init hook runs")
		}
		if middleware.IsProcessTrialHoldActive() || middleware.IsProcessStartupWriteFreezeActive() {
			t.Fatal("expected both hold and freeze cleared after post-freeze init hook succeeded")
		}
		if !settled {
			t.Fatal("expected settled callback after startup initialization")
		}
	})

	t.Run("R4_H3_stale_trial_reconciles_on_demand_before_slot_busy", func(t *testing.T) {
		tmpDir := t.TempDir()
		statePath := filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json")
		attemptID := "attempt-3333deadbeef0003"
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(statePath, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:        attemptID,
				TargetVersion:    "v2.0.0-rc.2",
				Phase:            ActivationPhaseTrial,
				Revision:         4,
				StartedAt:        now,
				PhaseStartedAt:   now,
				UpdatedAt:        now,
				HandoffConfirmed: true,
				WriteHoldActive:  true,
			},
		}); err != nil {
			t.Fatalf("write state: %v", err)
		}
		launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-rc.2",
			ActiveSlot:     "v2.0.0-rc.2",
			LastAttemptID:  attemptID,
		})
		svc := newAsyncTestService(t, launcher, statePath)
		svc.current = "v2.0.0-rc.2"
		if err := svc.hasConflictingActivationError(); err != nil {
			t.Fatalf("expected stale committed trial to reconcile cleanly, got %v", err)
		}
	})

	t.Run("R4_M1_M2_M3_M5_L1_hardening_guards", func(t *testing.T) {
		// M-1: Non-launcher symlinked DATA_DIR without state file must NOT engage write hold.
		t.Setenv("CPAMP_TRIAL_HOLD", "")
		t.Setenv("CPAMP_LAUNCHER_CONTROL_URL", "")
		t.Setenv("CPAMP_LAUNCHER_TOKEN_FILE", "")
		t.Cleanup(func() {
			middleware.ReleaseProcessTrialHold()
			middleware.SetProcessTrialHoldGate(nil)
		})
		realDataDir := filepath.Join(t.TempDir(), "real-data")
		if err := os.MkdirAll(realDataDir, 0o700); err != nil {
			t.Fatalf("mkdir realDataDir: %v", err)
		}
		symDataDir := filepath.Join(t.TempDir(), "data-link")
		if err := os.Symlink(realDataDir, symDataDir); err != nil {
			t.Fatalf("symlink data dir: %v", err)
		}
		if PreEngageActivationWriteHoldIfPending(filepath.Join(symDataDir, "usage.sqlite")) {
			t.Fatal("M-1 regression: non-launcher symlinked data dir must not engage write hold")
		}

		// M-2: cleanupOrphanSnapshotDir must refuse non-backups dir, empty dir, and non-pre-slot dir.
		base := t.TempDir()
		outsideDir := filepath.Join(base, "other", "pre-slot-1")
		if err := os.MkdirAll(outsideDir, 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(outsideDir, "usage.sqlite"), []byte("x"), 0o600)
		cleanupOrphanSnapshotDir(outsideDir, filepath.Join(base, "backups"))
		if _, err := os.Stat(outsideDir); err != nil {
			t.Fatalf("M-2 regression: dir outside backups/ was deleted: %v", err)
		}
		emptyBackup := filepath.Join(base, "backups", "pre-slot-empty")
		if err := os.MkdirAll(emptyBackup, 0o700); err != nil {
			t.Fatal(err)
		}
		cleanupOrphanSnapshotDir(emptyBackup, filepath.Join(base, "backups"))
		if _, err := os.Stat(emptyBackup); err != nil {
			t.Fatalf("M-2 regression: empty pre-slot dir was deleted: %v", err)
		}

		// M-3: Hard-linked state file (Nlink > 1) must be rejected as corrupt.
		if runtime.GOOS != "windows" {
			hlDir := filepath.Join(t.TempDir(), "runtime-state")
			hlState := filepath.Join(hlDir, "slot-activation-state.json")
			if err := writePersistedActivationStateAtomic(hlState, persistedActivationState{
				SchemaVersion: activationStateSchemaVersion,
			}); err != nil {
				t.Fatalf("write hlState: %v", err)
			}
			if err := os.Link(hlState, filepath.Join(hlDir, "hardlink-copy.json")); err != nil {
				t.Fatalf("os.Link: %v", err)
			}
			if _, corrupt, err := readPersistedActivationState(hlState); !corrupt || err == nil {
				t.Fatalf("M-3 regression: expected hard-linked state file rejected, corrupt=%v err=%v", corrupt, err)
			}
		}

		// L-1: Invalid phase (terminal phase in Active) or non-canonical target version rejected.
		if err := validatePersistedRecord(persistedActivationRecord{
			AttemptID:     "attempt-1234567890abcdef",
			TargetVersion: "v2.0.0-rc.1",
			Phase:         ActivationPhaseCommitted,
		}, true); err == nil {
			t.Fatal("L-1 regression: terminal phase in Active must be rejected")
		}
		if err := validatePersistedRecord(persistedActivationRecord{
			AttemptID:     "attempt-1234567890abcdef",
			TargetVersion: "../bad-tag",
			Phase:         ActivationPhaseActivating,
		}, true); err == nil {
			t.Fatal("L-1 regression: non-canonical target_version must be rejected")
		}

		// M-5: Same attempt_id on recovery_required or unknown returns 409 definite rejection, NOT 202.
		m5Dir := t.TempDir()
		m5State := filepath.Join(m5Dir, "runtime-state", "slot-activation-state.json")
		m5Attempt := "attempt-5555deadbeef0005"
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if err := writePersistedActivationStateAtomic(m5State, persistedActivationState{
			SchemaVersion: activationStateSchemaVersion,
			Active: &persistedActivationRecord{
				AttemptID:        m5Attempt,
				TargetVersion:    "v2.0.0-rc.2",
				Phase:            ActivationPhaseUnknown,
				Revision:         5,
				StartedAt:        now,
				PhaseStartedAt:   now,
				UpdatedAt:        now,
				HandoffConfirmed: true,
				WriteHoldActive:  true,
			},
		}); err != nil {
			t.Fatalf("write m5State: %v", err)
		}
		m5Launcher := newStubLauncherServer(t, LauncherSlotStatus{
			Supported:      true,
			State:          "committed",
			RunningVersion: "v2.0.0-rc.1",
			StagedSlots:    []string{"v2.0.0-rc.2"},
		})
		m5Svc := newAsyncTestService(t, m5Launcher, m5State)
		if _, err := m5Svc.ActivateSlotWithOptions(context.Background(), "v2.0.0-rc.2", m5Attempt, ActivationModeAsyncV1); err == nil {
			t.Fatal("M-5 regression: expected 409 definite rejection for unknown attempt_id, got 202")
		} else {
			var suErr *SelfUpdateError
			if !errors.As(err, &suErr) || suErr.HTTPStatus != http.StatusConflict || !suErr.DefiniteRejection {
				t.Fatalf("M-5 regression: expected 409 definite rejection, got %v", err)
			}
		}
	})
}

func TestRollbackSlotHoldsWriteAuthorityAfterAccepted202(t *testing.T) {
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	statePath := filepath.Join(t.TempDir(), "slot-activation-state.json")
	stub := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.3",
		ActiveSlot:     "v2.0.0-rc.3",
		PreviousSlot:   "v2.0.0-rc.2",
	})
	svc := newAsyncTestService(t, stub, statePath)
	t.Cleanup(func() { _ = svc.StopAndWait(context.Background()) })

	if _, err := svc.RollbackSlot(context.Background(), "v2.0.0-rc.3"); err != nil {
		t.Fatalf("RollbackSlot accepted 202 failed: %v", err)
	}
	if !middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected self-update hold to remain active after Launcher accepted rollback 202")
	}

	// Definite rejection must release the hold it engaged.
	middleware.ReleaseProcessTrialHold()
	svc.asyncMu.Lock()
	svc.asyncLocalHold = false
	svc.rollbackHoldAttemptID = ""
	svc.asyncMu.Unlock()
	stub.mu.Lock()
	stub.rollbackErrStatus = http.StatusConflict
	stub.mu.Unlock()
	if _, err := svc.RollbackSlot(context.Background(), "v2.0.0-rc.3"); err == nil {
		t.Fatal("expected rollback conflict error")
	}
	if middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected definite rejection to release newly engaged rollback hold")
	}
}

func TestTrialReleaseTransientLauncherStatusFailureRecoversAndSettles(t *testing.T) {
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	statePath := filepath.Join(t.TempDir(), "slot-activation-state.json")
	stub := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.4",
		ActiveSlot:     "v2.0.0-rc.4",
	})
	stub.statusErr = true
	svc := newAsyncTestService(t, stub, statePath)
	t.Cleanup(func() { _ = svc.StopAndWait(context.Background()) })

	settledCh := make(chan struct{}, 1)
	svc.WithActivationSettledHook(func() {
		select {
		case settledCh <- struct{}{}:
		default:
		}
	})

	// First recovery call with Active == nil hits transient 503 from Launcher.
	svc.RecoverPendingActivation(context.Background())
	select {
	case <-settledCh:
		t.Fatal("settled hook must not fire while launcher status failed")
	default:
	}

	// Launcher recovers: subsequent reconciliation (or background retry) must fire settled hook.
	stub.mu.Lock()
	stub.statusErr = false
	stub.mu.Unlock()
	_ = svc.attachSelfUpdateStatus(context.Background(), Status{})
	select {
	case <-settledCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected activation settled hook to fire after launcher recovered")
	}
}

func TestRollbackSlotAmbiguousErrorReconcilesViaAbortAttempt(t *testing.T) {
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	// Case 1: Genuine dropped connection (DefiniteRejection == false) -> sync AbortAttempt confirms aborted -> hold released.
	stub := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.3",
		ActiveSlot:     "v2.0.0-rc.3",
		PreviousSlot:   "v2.0.0-rc.2",
	})
	stub.rollbackDropConn = true
	stub.abortOutcome = LauncherAbortOutcomeAborted
	svc := newAsyncTestService(t, stub, filepath.Join(t.TempDir(), "slot-state-1.json"))
	t.Cleanup(func() { _ = svc.StopAndWait(context.Background()) })

	if _, err := svc.RollbackSlot(context.Background(), "v2.0.0-rc.3"); err == nil {
		t.Fatal("expected rollback transport error")
	}
	stub.mu.Lock()
	abortCount1 := len(stub.abortCalls)
	stub.mu.Unlock()
	if abortCount1 != 1 {
		t.Fatalf("expected sync AbortAttempt to be called once on dropped rollback response, got %d", abortCount1)
	}
	if middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected hold released after sync AbortAttempt confirmed aborted")
	}

	// Case 2: Dropped connection -> sync AbortAttempt confirms accepted -> returns 202 Accepted and keeps hold active + blocks concurrent slot ops.
	stub2 := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.3",
		ActiveSlot:     "v2.0.0-rc.3",
		PreviousSlot:   "v2.0.0-rc.2",
	})
	stub2.rollbackDropConn = true
	stub2.abortOutcome = LauncherAbortOutcomeAccepted
	svc2 := newAsyncTestService(t, stub2, filepath.Join(t.TempDir(), "slot-state-2.json"))
	t.Cleanup(func() { _ = svc2.StopAndWait(context.Background()) })
	res, err := svc2.RollbackSlot(context.Background(), "v2.0.0-rc.3")
	if err != nil || !res.Accepted || res.AttemptID == "" {
		t.Fatalf("expected accepted rollback after AbortAttempt=accepted, got %+v %v", res, err)
	}
	if !middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected hold to stay active after AbortAttempt=accepted")
	}
	// Concurrent second rollback must fail 409 slot_busy (DefiniteRejection=true) without clobbering or releasing the active rollback hold.
	_, err = svc2.RollbackSlot(context.Background(), "v2.0.0-rc.3")
	var busyErr *SelfUpdateError
	if !errors.As(err, &busyErr) || busyErr.HTTPStatus != http.StatusConflict || busyErr.Code != "slot_busy" || !busyErr.DefiniteRejection {
		t.Fatalf("expected 409 slot_busy DefiniteRejection=true for concurrent rollback, got %v", err)
	}
	if !middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("concurrent rejected rollback must not release existing rollback hold")
	}

	// Case 3: Dropped connection + first AbortAttempt fails -> background scheduleRollbackHoldReconcile
	// deterministically fails its first reserveSelfUpdateAuthority while another self-update lease is held,
	// preserves confirmedAborted=true without calling AbortAttempt a 3rd time, and releases hold after contention clears.
	middleware.ReleaseProcessTrialHold()
	stub3 := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.3",
		ActiveSlot:     "v2.0.0-rc.3",
		PreviousSlot:   "v2.0.0-rc.2",
	})
	stub3.rollbackDropConn = true
	stub3.abortFailCount = 1 // fail sync AbortAttempt, succeed on async reconcile poll
	stub3.abortOutcome = LauncherAbortOutcomeAborted
	svc3 := newAsyncTestService(t, stub3, filepath.Join(t.TempDir(), "slot-state-3.json"))
	t.Cleanup(func() { _ = svc3.StopAndWait(context.Background()) })

	if _, err := svc3.RollbackSlot(context.Background(), "v2.0.0-rc.3"); err == nil {
		t.Fatal("expected launcher_unavailable when sync AbortAttempt fails")
	}
	if !middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected hold to remain active while rollback outcome is unconfirmed")
	}
	contendLease, ok := middleware.AcquireSelfUpdateAuthority(context.Background())
	if !ok {
		t.Fatal("expected to acquire contending self-update authority lease")
	}
	// Wait until the background reconciler has definitely completed the 2nd AbortAttempt (receiving Aborted)
	// while contendLease is STILL held, so its first reserveSelfUpdateAuthority deterministically fails immediately.
	waitAbort := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitAbort) {
		stub3.mu.Lock()
		n := len(stub3.abortCalls)
		stub3.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if !middleware.IsProcessSelfUpdateHoldActive() {
		contendLease.Release()
		t.Fatal("hold must remain active while contending self-update authority lease is held")
	}
	contendLease.Release()

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if !middleware.IsProcessSelfUpdateHoldActive() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("expected scheduleRollbackHoldReconcile to retry after authority contention and release hold")
	}
	stub3.mu.Lock()
	abortCount3 := len(stub3.abortCalls)
	stub3.mu.Unlock()
	if abortCount3 != 2 {
		t.Fatalf("expected exactly 2 AbortAttempt calls (reusing confirmedAborted across retry), got %d", abortCount3)
	}
}

func TestColdStartTrialSettleRetryStopsCleanlyOnShutdownAndPreservesRollbackHold(t *testing.T) {
	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	statePath := filepath.Join(t.TempDir(), "slot-activation-state.json")
	stub := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.4",
		ActiveSlot:     "v2.0.0-rc.4",
		PreviousSlot:   "v2.0.0-rc.3",
	})
	stub.statusErr = true
	svc := newAsyncTestService(t, stub, statePath)
	svc.WithActivationSettledHook(func() {})

	// Cold-start recovery spawns scheduleTrialSettleRetry before any ActivateSlotAsync call.
	svc.RecoverPendingActivation(context.Background())

	// StopAndWait must cancel the cold-start retry goroutine promptly instead of hanging.
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := svc.StopAndWait(stopCtx); err != nil {
		t.Fatalf("StopAndWait hung on cold-start trial settle retry: %v", err)
	}

	// Fresh service: stale committed status must NOT release a newly engaged RollbackSlot hold.
	stub2 := newStubLauncherServer(t, LauncherSlotStatus{
		Supported:      true,
		State:          "committed",
		RunningVersion: "v2.0.0-rc.4",
		ActiveSlot:     "v2.0.0-rc.4",
		PreviousSlot:   "v2.0.0-rc.3",
	})
	svc2 := newAsyncTestService(t, stub2, filepath.Join(t.TempDir(), "slot-state-2.json"))
	t.Cleanup(func() { _ = svc2.StopAndWait(context.Background()) })
	svc2.WithActivationSettledHook(func() {})
	if _, err := svc2.RollbackSlot(context.Background(), "v2.0.0-rc.4"); err != nil {
		t.Fatalf("RollbackSlot: %v", err)
	}
	_ = svc2.attachSelfUpdateStatus(context.Background(), Status{})
	if !middleware.IsProcessSelfUpdateHoldActive() {
		t.Fatal("stale committed status must not release an active RollbackSlot hold")
	}
}
