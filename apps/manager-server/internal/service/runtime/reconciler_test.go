package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

func TestStableReconcileOperationID(t *testing.T) {
	artifactA := model.RuntimeArtifactID("sha256:" + strings.Repeat("a", 64))
	artifactB := model.RuntimeArtifactID("sha256:" + strings.Repeat("b", 64))
	base := StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStart, artifactA, 1)
	if base != StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStart, artifactA, 1) {
		t.Fatal("same reconcile tuple produced different operation IDs")
	}
	if len([]byte(base)) > 128 || !strings.HasPrefix(base, "runtime-reconcile/v2:") {
		t.Fatalf("operation ID = %q length=%d", base, len([]byte(base)))
	}
	for name, candidate := range map[string]string{
		"revision":   StableReconcileOperationID(4, "runtime-01", 7, model.RuntimeOperationStart, artifactA, 1),
		"identity":   StableReconcileOperationID(3, "runtime-02", 7, model.RuntimeOperationStart, artifactA, 1),
		"generation": StableReconcileOperationID(3, "runtime-01", 8, model.RuntimeOperationStart, artifactA, 1),
		"action":     StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStop, artifactA, 1),
		// The Supervisor folds the artifact into its Start request fingerprint, so
		// one operation ID must never describe two of them.
		"artifact":       StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStart, artifactB, 1),
		"empty artifact": StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStart, "", 1),
		"attempt":        StableReconcileOperationID(3, "runtime-01", 7, model.RuntimeOperationStart, artifactA, 2),
	} {
		if candidate == base {
			t.Fatalf("%s change did not change operation ID", name)
		}
	}
	if strings.Contains(base, "runtime-01") || strings.Contains(base, "secret-value") {
		t.Fatalf("operation ID exposes input material: %q", base)
	}
}

func TestDecideReconcileActionMatrix(t *testing.T) {
	tests := []struct {
		name     string
		desired  model.EmbeddedRuntimeDesiredLifecycle
		state    model.RuntimeState
		recovery *model.RuntimeRecoveryObservation
		want     ReconcileAction
		wantErr  bool
	}{
		{name: "running ready", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateReady, recovery: recovery(model.RuntimeRecoveryStateArmed), want: ReconcileActionNone},
		{name: "running starting", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateStarting, recovery: recovery(model.RuntimeRecoveryStateArmed), want: ReconcileActionNone},
		{name: "running offline inactive", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateInactive), want: ReconcileActionStart},
		{name: "running offline armed", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateArmed), want: ReconcileActionNone},
		{name: "running offline recovering", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateRecovering), want: ReconcileActionNone},
		{name: "running manual intervention", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateManualIntervention), want: ReconcileActionNone},
		{name: "stopped ready", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateReady, recovery: recovery(model.RuntimeRecoveryStateArmed), want: ReconcileActionStop},
		{name: "stopped starting", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateStarting, recovery: recovery(model.RuntimeRecoveryStateRecovering), want: ReconcileActionStop},
		{name: "stopped offline inactive", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateInactive), want: ReconcileActionNone},
		{name: "stopped offline armed", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateArmed), want: ReconcileActionNone},
		{name: "stopped offline recovering", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateRecovering), want: ReconcileActionNone},
		{name: "stopped manual intervention", desired: model.EmbeddedRuntimeDesiredStopped, state: model.RuntimeStateOffline, recovery: recovery(model.RuntimeRecoveryStateManualIntervention), want: ReconcileActionNone},
		{name: "unknown fails closed", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateUnknown, recovery: nil, want: ReconcileActionNone},
		{name: "missing recovery fails closed", desired: model.EmbeddedRuntimeDesiredRunning, state: model.RuntimeStateOffline, recovery: nil, want: ReconcileActionNone, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status := embeddedReconcileStatus(test.state, test.recovery)
			got, err := DecideReconcileAction(test.desired, status)
			if (err != nil) != test.wantErr {
				t.Fatalf("DecideReconcileAction() error = %v wantErr=%v", err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("DecideReconcileAction() = %q want %q", got, test.want)
			}
		})
	}
}

func TestReconcileRetriesSameOperationIdentityForFailedAndAmbiguousSubmissions(t *testing.T) {
	for _, test := range []struct {
		name       string
		startState model.RuntimeOperationState
		startErr   error
	}{
		{name: "terminal failed replay", startState: model.RuntimeOperationFailed},
		{name: "retained accepted replay", startState: model.RuntimeOperationAccepted},
		{name: "transport ambiguity", startErr: context.DeadlineExceeded},
		{name: "persistence unavailable", startErr: &ProtocolError{Code: ProtocolErrorOperationPersistenceUnavailable, HTTPStatus: 503}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &recordingRuntimeClient{status: embeddedReconcileStatus(
				model.RuntimeStateOffline,
				recovery(model.RuntimeRecoveryStateInactive),
			)}
			client.start = func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
				if test.startErr != nil {
					return model.RuntimeOperationResult{}, test.startErr
				}
				result := runtimeOperationResult(request, model.RuntimeOperationStart, test.startState)
				if test.startState == model.RuntimeOperationFailed {
					result.Failure = &model.RuntimeOperationFailure{Code: "process_start_failed"}
				}
				return result, nil
			}
			for range 2 {
				// Reconstruct the reconciler to model a Manager process restart.
				reconciler := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 9), time.Second, nil)
				err := reconciler.ReconcileOnce(t.Context())
				if err == nil {
					t.Fatal("ReconcileOnce() error = nil")
				}
				if (test.startState == model.RuntimeOperationAccepted || test.startState == model.RuntimeOperationRunning) &&
					!strings.Contains(err.Error(), "retained in state") {
					t.Fatalf("ReconcileOnce() error = %v, want retained in state", err)
				}
			}
			requests := client.startRequests()
			if len(requests) != 2 || requests[0].OperationID != requests[1].OperationID {
				t.Fatalf("Start requests = %#v", requests)
			}
		})
	}
}

func TestReconcileFencingErrorsDoNotRetryWithinCycle(t *testing.T) {
	tests := []struct {
		code      ProtocolErrorCode
		wantError error
	}{
		{code: ProtocolErrorRuntimeIdentityMismatch, wantError: ErrReconcileReobserve},
		{code: ProtocolErrorStaleRuntimeGeneration, wantError: ErrReconcileReobserve},
		{code: ProtocolErrorOperationStateConflict, wantError: ErrReconcileReobserve},
		{code: ProtocolErrorOperationPersistenceUnavailable, wantError: ErrReconcileReobserve},
		{code: ProtocolErrorActiveArtifactMismatch, wantError: ErrReconcileReobserve},
		{code: ProtocolErrorOperationIDConflict, wantError: ErrReconcileOperationConflict},
	}
	for _, test := range tests {
		t.Run(string(test.code), func(t *testing.T) {
			client := &recordingRuntimeClient{
				status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)),
				start: func(model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
					return model.RuntimeOperationResult{}, &ProtocolError{Code: test.code, HTTPStatus: 409}
				},
			}
			err := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 1), time.Second, nil).
				ReconcileOnce(t.Context())
			if !errors.Is(err, test.wantError) {
				t.Fatalf("ReconcileOnce() error = %v want %v", err, test.wantError)
			}
			if got := len(client.startRequests()); got != 1 {
				t.Fatalf("Start calls = %d", got)
			}
		})
	}
}

func TestReconcileStatusFailureUnknownAndRecoveryOwnershipNeverMutate(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    model.RuntimeObservedStatus
		statusErr error
	}{
		{name: "status error", statusErr: errors.New("Runtime unavailable")},
		{name: "unknown", status: embeddedReconcileStatus(model.RuntimeStateUnknown, nil)},
		{name: "recovery armed", status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateArmed))},
		{name: "manual intervention", status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateManualIntervention))},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &recordingRuntimeClient{status: test.status, statusErr: test.statusErr}
			_ = NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 1), time.Second, nil).
				ReconcileOnce(t.Context())
			if len(client.startRequests()) != 0 || len(client.stopRequests()) != 0 {
				t.Fatalf("unexpected mutations: start=%#v stop=%#v", client.startRequests(), client.stopRequests())
			}
		})
	}
}

func TestStoppedReconcileWaitsForRecoveryReplacementThenStops(t *testing.T) {
	client := &recordingRuntimeClient{status: embeddedReconcileStatus(
		model.RuntimeStateOffline,
		recovery(model.RuntimeRecoveryStateRecovering),
	)}
	client.stop = func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
		return runtimeOperationResult(request, model.RuntimeOperationStop, model.RuntimeOperationSucceeded), nil
	}
	reconciler := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredStopped, 2), time.Second, nil)
	if err := reconciler.ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("offline recovering reconcile: %v", err)
	}
	if len(client.stopRequests()) != 0 {
		t.Fatal("offline recovery attempt was raced with Stop")
	}
	client.setStatus(embeddedReconcileStatus(model.RuntimeStateStarting, recovery(model.RuntimeRecoveryStateArmed)))
	if err := reconciler.ReconcileOnce(t.Context()); err != nil {
		t.Fatalf("replacement child reconcile: %v", err)
	}
	if len(client.stopRequests()) != 1 {
		t.Fatalf("Stop calls = %#v", client.stopRequests())
	}
}

func TestCanceledReconcileWorkerNeverSubmitsStop(t *testing.T) {
	client := &recordingRuntimeClient{status: embeddedReconcileStatus(
		model.RuntimeStateReady,
		recovery(model.RuntimeRecoveryStateArmed),
	)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredStopped, 1), time.Millisecond, nil).Run(ctx)
	if len(client.stopRequests()) != 0 {
		t.Fatalf("canceled worker submitted Stop: %#v", client.stopRequests())
	}
}

type transientDesiredStore struct {
	mu    sync.Mutex
	calls int
	state model.EmbeddedRuntimeDesiredState
}

func (s *transientDesiredStore) LoadEmbeddedRuntimeDesiredState(context.Context) (model.EmbeddedRuntimeDesiredState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		return model.EmbeddedRuntimeDesiredState{}, false, errors.New("transient store read failure")
	}
	return s.state, true, nil
}

func TestReconcileRunRetriesTransientDesiredStateErrorBeforeFullInterval(t *testing.T) {
	client := &recordingRuntimeClient{status: embeddedReconcileStatus(
		model.RuntimeStateOffline,
		recovery(model.RuntimeRecoveryStateInactive),
	)}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	started := make(chan struct{})
	client.start = func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
		close(started)
		cancel()
		return runtimeOperationResult(request, model.RuntimeOperationStart, model.RuntimeOperationSucceeded), nil
	}
	store := &transientDesiredStore{
		state: model.EmbeddedRuntimeDesiredState{
			DesiredLifecycle: model.EmbeddedRuntimeDesiredRunning,
			Revision:         1,
			UpdatedAtMS:      1,
		},
	}
	NewReconciler(client, store, 10*time.Second, nil).Run(ctx)
	select {
	case <-started:
	default:
		t.Fatal("Reconciler.Run did not retry transient desired-state error within short backoff window")
	}
	if got := len(client.startRequests()); got != 1 {
		t.Fatalf("Start calls after short retry = %d, want 1", got)
	}
}

type lockingDesiredStore struct {
	initOnce sync.Once
	ch       chan struct{}
	stateMu  sync.Mutex
	state    model.EmbeddedRuntimeDesiredState
	found    bool
	onRead   func(call int, state model.EmbeddedRuntimeDesiredState)
	readCall int
}

func (s *lockingDesiredStore) LockEmbeddedRuntimeLifecycle(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.initOnce.Do(func() {
		s.ch = make(chan struct{}, 1)
		s.ch <- struct{}{}
	})
	select {
	case <-s.ch:
		if err := ctx.Err(); err != nil {
			s.ch <- struct{}{}
			return nil, err
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				s.ch <- struct{}{}
			})
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *lockingDesiredStore) LoadEmbeddedRuntimeDesiredState(context.Context) (model.EmbeddedRuntimeDesiredState, bool, error) {
	s.stateMu.Lock()
	s.readCall++
	call := s.readCall
	state, found := s.state, s.found
	onRead := s.onRead
	s.stateMu.Unlock()
	if onRead != nil {
		onRead(call, state)
	}
	return state, found, nil
}

func (s *lockingDesiredStore) setDesired(lifecycle model.EmbeddedRuntimeDesiredLifecycle, revision uint64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.state = model.EmbeddedRuntimeDesiredState{
		DesiredLifecycle: lifecycle,
		Revision:         revision,
		UpdatedAtMS:      int64(revision),
	}
	s.found = true
}
func (s *lockingDesiredStore) clearDesired() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.state = model.EmbeddedRuntimeDesiredState{}
	s.found = false
}


func TestReconcileSerializesWithConcurrentLifecycleStopAcrossBothWindows(t *testing.T) {
	t.Run("window 1: reconciler pre-reads running before operator Stop completes", func(t *testing.T) {
		client := &recordingRuntimeClient{status: embeddedReconcileStatus(
			model.RuntimeStateReady,
			recovery(model.RuntimeRecoveryStateArmed),
		)}
		store := &lockingDesiredStore{}
		store.setDesired(model.EmbeddedRuntimeDesiredRunning, 1)
		reconciler := NewReconciler(client, store, time.Second, nil)

		store.onRead = func(call int, state model.EmbeddedRuntimeDesiredState) {
			if call != 1 {
				return
			}
			unlock, err := store.LockEmbeddedRuntimeLifecycle(t.Context())
			if err != nil {
				t.Errorf("LockEmbeddedRuntimeLifecycle error = %v", err)
				return
			}
			defer unlock()
			_, err = client.Stop(t.Context(), model.RuntimeMutationRequest{
				OperationID:               "runtime-ui/v1:stop-window-1",
				ExpectedRuntimeIdentity:   "runtime-01",
				ExpectedRuntimeGeneration: 7,
			})
			if err != nil {
				t.Errorf("operator Stop error = %v", err)
			}
			offline := embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive))
			client.setStatus(offline)
			store.setDesired(model.EmbeddedRuntimeDesiredStopped, 2)
		}

		if err := reconciler.ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		if got := len(client.startRequests()); got != 0 {
			t.Fatalf("Reconciler submitted Start after operator Stop in window 1: %#v", client.startRequests())
		}
	})

	t.Run("window 2: operator Stop succeeds at Supervisor before desired row is updated", func(t *testing.T) {
		client := &recordingRuntimeClient{status: embeddedReconcileStatus(
			model.RuntimeStateReady,
			recovery(model.RuntimeRecoveryStateArmed),
		)}
		store := &lockingDesiredStore{}
		store.setDesired(model.EmbeddedRuntimeDesiredRunning, 1)
		reconciler := NewReconciler(client, store, time.Second, nil)

		stopReachedSupervisor := make(chan struct{})
		reconcilePreReadOldRow := make(chan struct{})
		store.onRead = func(call int, state model.EmbeddedRuntimeDesiredState) {
			if call == 1 && state.DesiredLifecycle == model.EmbeddedRuntimeDesiredRunning {
				close(reconcilePreReadOldRow)
			}
		}
		client.stop = func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
			offline := embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive))
			client.setStatus(offline)
			close(stopReachedSupervisor)
			<-reconcilePreReadOldRow
			return runtimeOperationResult(request, model.RuntimeOperationStop, model.RuntimeOperationSucceeded), nil
		}

		reconcileErrCh := make(chan error, 1)
		go func() {
			<-stopReachedSupervisor
			reconcileErrCh <- reconciler.ReconcileOnce(t.Context())
		}()

		func() {
			unlock, err := store.LockEmbeddedRuntimeLifecycle(t.Context())
			if err != nil {
				t.Fatalf("LockEmbeddedRuntimeLifecycle error = %v", err)
			}
			defer unlock()
			if _, err := client.Stop(t.Context(), model.RuntimeMutationRequest{
				OperationID:               "runtime-ui/v1:stop-window-2",
				ExpectedRuntimeIdentity:   "runtime-01",
				ExpectedRuntimeGeneration: 7,
			}); err != nil {
				t.Fatalf("operator Stop error = %v", err)
			}
			store.setDesired(model.EmbeddedRuntimeDesiredStopped, 2)
		}()

		if err := <-reconcileErrCh; err != nil {
			t.Fatalf("concurrent ReconcileOnce() error = %v", err)
		}
		if got := len(client.startRequests()); got != 0 {
			t.Fatalf("Reconciler submitted Start after operator Stop in window 2: %#v", client.startRequests())
		}
	})
}

func TestReconcileOnceExitsPromptlyWhenContextCancelsWaitingForLifecycleLock(t *testing.T) {
	client := &recordingRuntimeClient{status: embeddedReconcileStatus(
		model.RuntimeStateOffline,
		recovery(model.RuntimeRecoveryStateInactive),
	)}
	store := &lockingDesiredStore{}
	store.setDesired(model.EmbeddedRuntimeDesiredRunning, 1)
	reconciler := NewReconciler(client, store, time.Second, nil)

	unlock, err := store.LockEmbeddedRuntimeLifecycle(t.Context())
	if err != nil {
		t.Fatalf("LockEmbeddedRuntimeLifecycle error = %v", err)
	}
	defer unlock()

	preReadDone := make(chan struct{})
	store.onRead = func(call int, _ model.EmbeddedRuntimeDesiredState) {
		if call == 1 {
			close(preReadDone)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() {
		errCh <- reconciler.ReconcileOnce(ctx)
	}()

	<-preReadDone
	cancel()
	select {
	case gotErr := <-errCh:
		if !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("ReconcileOnce error = %v, want context.Canceled", gotErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReconcileOnce stayed blocked on lifecycle lock after context cancellation")
	}
	if got := len(client.startRequests()); got != 0 {
		t.Fatalf("Start submitted after context cancellation: %#v", got)
	}
}

func TestReconcileStartFencesTheActiveArtifact(t *testing.T) {
	observed := model.RuntimeArtifactID("sha256:" + strings.Repeat("d", 64))
	committed := model.RuntimeArtifactID("sha256:" + strings.Repeat("c", 64))
	offlineStatus := func() model.RuntimeObservedStatus {
		status := embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive))
		status.ActiveGatewayArtifact = &model.ActiveGatewayArtifact{Engine: "cpa", ArtifactID: observed}
		return status
	}

	t.Run("completed installation fences the observed active artifact", func(t *testing.T) {
		// An in-place engine update replaces the Supervisor's selection while the
		// Fresh checkpoint keeps the install-time artifact, so a store that reports
		// no pin (a completed installation) must fall back to the observation.
		for name, store := range map[string]DesiredStateStore{
			"does not publish an installation authority": desiredStore(model.EmbeddedRuntimeDesiredRunning, 5),
			"completed installation": &committedDesiredStore{
				staticDesiredStore: desiredStore(model.EmbeddedRuntimeDesiredRunning, 5),
			},
		} {
			client := &recordingRuntimeClient{status: offlineStatus()}
			if err := NewReconciler(client, store, time.Second, nil).ReconcileOnce(t.Context()); err != nil {
				t.Fatalf("%s: ReconcileOnce() error = %v", name, err)
			}
			requests := client.startRequests()
			if len(requests) != 1 || requests[0].ExpectedActiveArtifactID != observed {
				t.Fatalf("%s: Start requests = %#v", name, requests)
			}
		}
	})

	t.Run("incomplete installation overrides the observation with the pin", func(t *testing.T) {
		client := &recordingRuntimeClient{status: offlineStatus()}
		store := &committedDesiredStore{
			staticDesiredStore: desiredStore(model.EmbeddedRuntimeDesiredRunning, 5),
			artifact:           committed,
			artifactFound:      true,
		}
		if err := NewReconciler(client, store, time.Second, nil).ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		requests := client.startRequests()
		if len(requests) != 1 || requests[0].ExpectedActiveArtifactID != committed {
			t.Fatalf("Start requests = %#v", requests)
		}
	})

	t.Run("no observed artifact leaves Start unfenced", func(t *testing.T) {
		client := &recordingRuntimeClient{
			status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)),
		}
		if err := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 5), time.Second, nil).
			ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		requests := client.startRequests()
		if len(requests) != 1 || requests[0].ExpectedActiveArtifactID != "" {
			t.Fatalf("Start requests = %#v", requests)
		}
	})

	// A Manager that cannot name the engine its installation pinned must not
	// restart one: an unreadable or non-canonical authority is a refusal, not a
	// silent fallback to the observation.
	for name, store := range map[string]*committedDesiredStore{
		"unreadable": {
			staticDesiredStore: desiredStore(model.EmbeddedRuntimeDesiredRunning, 5),
			artifactFound:      true,
			artifactErr:        errors.New("Fresh store unavailable"),
		},
		"non-canonical": {
			staticDesiredStore: desiredStore(model.EmbeddedRuntimeDesiredRunning, 5),
			artifact:           "sha256:not-a-digest",
			artifactFound:      true,
		},
	} {
		client := &recordingRuntimeClient{status: offlineStatus()}
		if err := NewReconciler(client, store, time.Second, nil).ReconcileOnce(t.Context()); err == nil {
			t.Fatalf("%s: ReconcileOnce() error = nil", name)
		}
		if len(client.startRequests()) != 0 || len(client.stopRequests()) != 0 {
			t.Fatalf("%s: unexpected mutations start=%#v stop=%#v", name, client.startRequests(), client.stopRequests())
		}
	}

	// Stop is unchanged: the Supervisor's StopRequest carries no artifact, so no
	// artifact authority may leak into it - not the pin, and not the observation.
	t.Run("Stop stays artifact-free", func(t *testing.T) {
		status := embeddedReconcileStatus(model.RuntimeStateReady, recovery(model.RuntimeRecoveryStateArmed))
		status.ActiveGatewayArtifact = &model.ActiveGatewayArtifact{Engine: "cpa", ArtifactID: observed}
		client := &recordingRuntimeClient{status: status}
		store := &committedDesiredStore{
			staticDesiredStore: desiredStore(model.EmbeddedRuntimeDesiredStopped, 5),
			artifact:           committed,
			artifactFound:      true,
		}
		if err := NewReconciler(client, store, time.Second, nil).ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("ReconcileOnce() error = %v", err)
		}
		requests := client.stopRequests()
		if len(requests) != 1 || requests[0].ExpectedActiveArtifactID != "" ||
			requests[0].ExpectedRuntimeIdentity != "runtime-01" || requests[0].ExpectedRuntimeGeneration != 7 {
			t.Fatalf("Stop requests = %#v", requests)
		}
	})
}

// One automatic Start failure must not end the Manager's obligation to converge
// until the Supervisor generation changes. The bound is what keeps a permanently
// broken destination from spawning in a loop, and the rotation is only allowed
// after the Supervisor durably recorded the previous attempt as failed.
func TestReconcileBoundsAutomaticStartRetries(t *testing.T) {
	client := &recordingRuntimeClient{
		status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)),
	}
	client.start = func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
		result := runtimeOperationResult(request, model.RuntimeOperationStart, model.RuntimeOperationFailed)
		result.Failure = &model.RuntimeOperationFailure{Code: "process_start_failed"}
		return result, nil
	}
	now := time.Unix(1_700_000_000, 0)
	reconciler := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 4), time.Second, nil)
	reconciler.now = func() time.Time { return now }

	if err := reconciler.ReconcileOnce(t.Context()); !errors.Is(err, ErrReconcileOperationIncomplete) {
		t.Fatalf("first attempt error = %v", err)
	}
	if got := len(client.startRequests()); got != 1 {
		t.Fatalf("Start calls after the first failure = %d", got)
	}

	// The retry window is closed until the delay elapses; a new operation ID
	// before then would let an unreachable Runtime accumulate spawn attempts.
	now = now.Add(time.Second)
	if err := reconciler.ReconcileOnce(t.Context()); !errors.Is(err, ErrReconcileStartDeferred) {
		t.Fatalf("deferred attempt error = %v", err)
	}
	if got := len(client.startRequests()); got != 1 {
		t.Fatalf("Start calls inside the retry window = %d", got)
	}

	for attempt := 2; attempt <= DefaultReconcileStartAttempts; attempt++ {
		now = now.Add(reconcileStartRetryDelay(attempt - 1))
		if err := reconciler.ReconcileOnce(t.Context()); !errors.Is(err, ErrReconcileOperationIncomplete) {
			t.Fatalf("attempt %d error = %v", attempt, err)
		}
		if got := len(client.startRequests()); got != attempt {
			t.Fatalf("Start calls after attempt %d = %d", attempt, got)
		}
	}
	now = now.Add(reconcileStartRetryDelay(DefaultReconcileStartAttempts))
	if err := reconciler.ReconcileOnce(t.Context()); !errors.Is(err, ErrReconcileStartExhausted) {
		t.Fatalf("exhausted attempt error = %v", err)
	}
	requests := client.startRequests()
	if len(requests) != DefaultReconcileStartAttempts {
		t.Fatalf("Start calls = %d want %d", len(requests), DefaultReconcileStartAttempts)
	}
	for index := 1; index < len(requests); index++ {
		if requests[index].OperationID == requests[index-1].OperationID {
			t.Fatalf("attempt %d replayed the failed operation ID %q", index+1, requests[index].OperationID)
		}
	}

	// A new Supervisor generation reopens the bounded budget: the failure was
	// bound to the old generation's child.
	next := embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive))
	next.Generation = 8
	client.setStatus(next)
	if err := reconciler.ReconcileOnce(t.Context()); !errors.Is(err, ErrReconcileOperationIncomplete) {
		t.Fatalf("next generation error = %v", err)
	}
	if got := len(client.startRequests()); got != DefaultReconcileStartAttempts+1 {
		t.Fatalf("Start calls after the generation change = %d", got)
	}
}

func recovery(state model.RuntimeRecoveryState) *model.RuntimeRecoveryObservation {
	return &model.RuntimeRecoveryObservation{State: state, AttemptsRemaining: 2}
}

func embeddedReconcileStatus(
	state model.RuntimeState,
	recoveryObservation *model.RuntimeRecoveryObservation,
) model.RuntimeObservedStatus {
	return model.RuntimeObservedStatus{
		Identity:        "runtime-01",
		Generation:      7,
		ProtocolVersion: "v1",
		State:           state,
		Capabilities: model.RuntimeCapabilities{
			model.RuntimeCapabilityStart,
			model.RuntimeCapabilityStop,
			model.RuntimeCapabilityRestart,
		},
		Recovery: recoveryObservation,
	}
}

type staticDesiredStore struct {
	state model.EmbeddedRuntimeDesiredState
	found bool
	err   error
}

func desiredStore(lifecycle model.EmbeddedRuntimeDesiredLifecycle, revision uint64) *staticDesiredStore {
	return &staticDesiredStore{
		state: model.EmbeddedRuntimeDesiredState{
			DesiredLifecycle: lifecycle,
			Revision:         revision,
			UpdatedAtMS:      1,
		},
		found: true,
	}
}

func (s *staticDesiredStore) LoadEmbeddedRuntimeDesiredState(context.Context) (model.EmbeddedRuntimeDesiredState, bool, error) {
	return s.state, s.found, s.err
}

// committedDesiredStore adds the optional Manager-committed artifact authority to
// the plain desired-state store, so the tests can distinguish a store that owns
// an installation from one that does not.
type committedDesiredStore struct {
	*staticDesiredStore
	artifact      model.RuntimeArtifactID
	artifactFound bool
	artifactErr   error
}

func (s *committedDesiredStore) LoadEmbeddedRuntimeCommittedArtifact(context.Context) (model.RuntimeArtifactID, bool, error) {
	return s.artifact, s.artifactFound, s.artifactErr
}

type recordingRuntimeClient struct {
	mu        sync.Mutex
	status    model.RuntimeObservedStatus
	statusErr error
	start     func(model.RuntimeMutationRequest) (model.RuntimeOperationResult, error)
	stop      func(model.RuntimeMutationRequest) (model.RuntimeOperationResult, error)
	starts    []model.RuntimeMutationRequest
	stops     []model.RuntimeMutationRequest
	restarts  []model.RuntimeMutationRequest
}

func (c *recordingRuntimeClient) Status(context.Context) (model.RuntimeObservedStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.statusErr
}

func (c *recordingRuntimeClient) Start(_ context.Context, request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
	c.mu.Lock()
	c.starts = append(c.starts, request)
	callback := c.start
	c.mu.Unlock()
	if callback != nil {
		return callback(request)
	}
	return runtimeOperationResult(request, model.RuntimeOperationStart, model.RuntimeOperationSucceeded), nil
}

func (c *recordingRuntimeClient) Stop(_ context.Context, request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
	c.mu.Lock()
	c.stops = append(c.stops, request)
	callback := c.stop
	c.mu.Unlock()
	if callback != nil {
		return callback(request)
	}
	return runtimeOperationResult(request, model.RuntimeOperationStop, model.RuntimeOperationSucceeded), nil
}

func (c *recordingRuntimeClient) Restart(_ context.Context, request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.restarts = append(c.restarts, request)
	return runtimeOperationResult(request, model.RuntimeOperationRestart, model.RuntimeOperationSucceeded), nil
}

func (c *recordingRuntimeClient) PrepareUpdate(_ context.Context, request model.RuntimePrepareUpdateRequest) (model.RuntimeOperationResult, error) {
	return runtimeOperationResult(request.RuntimeMutationRequest, model.RuntimeOperationPrepareUpdate, model.RuntimeOperationSucceeded), nil
}

func (c *recordingRuntimeClient) ActivateUpdate(_ context.Context, request model.RuntimeActivateUpdateRequest) (model.RuntimeOperationResult, error) {
	return runtimeOperationResult(request.RuntimeMutationRequest, model.RuntimeOperationActivateUpdate, model.RuntimeOperationSucceeded), nil
}

func (*recordingRuntimeClient) ObserveUpdateOperation(context.Context, model.RuntimeObserveUpdateOperationRequest) (model.RuntimeUpdateOperationObservation, error) {
	panic("reconciler must not observe update operations")
}

func (c *recordingRuntimeClient) setStatus(status model.RuntimeObservedStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = status
}

func (c *recordingRuntimeClient) startRequests() []model.RuntimeMutationRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.RuntimeMutationRequest(nil), c.starts...)
}

func (c *recordingRuntimeClient) stopRequests() []model.RuntimeMutationRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.RuntimeMutationRequest(nil), c.stops...)
}

func runtimeOperationResult(
	request model.RuntimeMutationRequest,
	operationType model.RuntimeOperationType,
	state model.RuntimeOperationState,
) model.RuntimeOperationResult {
	return model.RuntimeOperationResult{
		OperationID:       request.OperationID,
		OperationType:     operationType,
		RuntimeIdentity:   request.ExpectedRuntimeIdentity,
		RuntimeGeneration: request.ExpectedRuntimeGeneration,
		State:             state,
	}
}

var _ RuntimeClient = (*recordingRuntimeClient)(nil)

func TestReconcileRunLoggingConvergenceAndPausedIntervals(t *testing.T) {
	t.Run("manual_intervention_logs_paused_once_without_200ms_spin_and_recovers_only_at_ready", func(t *testing.T) {
		client := &recordingRuntimeClient{
			status: embeddedReconcileStatus(model.RuntimeStateOffline, &model.RuntimeRecoveryObservation{
				State:             model.RuntimeRecoveryStateManualIntervention,
				AttemptsRemaining: 0,
			}),
		}
		var logsMu sync.Mutex
		var logs []string
		reconciler := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 1), 60*time.Millisecond, func(format string, args ...any) {
			logsMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logsMu.Unlock()
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			reconciler.Run(ctx)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			logsMu.Lock()
			n := len(logs)
			logsMu.Unlock()
			if n >= 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(150 * time.Millisecond) // multiple 60ms ticks still in manual_intervention

		logsMu.Lock()
		if len(logs) != 1 || !strings.Contains(logs[0], "embedded Runtime reconcile paused: manual intervention required") {
			logsMu.Unlock()
			cancel()
			<-done
			t.Fatalf("logs while manual_intervention = %q", logs)
		}
		logsMu.Unlock()

		// Transition to Starting: must NOT log recovered prematurely.
		client.setStatus(embeddedReconcileStatus(model.RuntimeStateStarting, recovery(model.RuntimeRecoveryStateArmed)))
		time.Sleep(100 * time.Millisecond)
		logsMu.Lock()
		if len(logs) != 1 {
			logsMu.Unlock()
			cancel()
			<-done
			t.Fatalf("logs while starting = %q, must not emit recovered before ready", logs)
		}
		logsMu.Unlock()

		// Transition to Ready: must emit recovered once.
		client.setStatus(embeddedReconcileStatus(model.RuntimeStateReady, recovery(model.RuntimeRecoveryStateArmed)))
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			logsMu.Lock()
			n := len(logs)
			logsMu.Unlock()
			if n >= 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done
		logsMu.Lock()
		defer logsMu.Unlock()
		if len(logs) != 2 || logs[1] != "embedded Runtime reconcile recovered" {
			t.Fatalf("final logs = %q, want [paused, recovered]", logs)
		}
	})

	t.Run("exhausted_start_attempts_logs_paused_and_sets_atomic_flag", func(t *testing.T) {
		client := &recordingRuntimeClient{
			status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)),
			start: func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
				res := runtimeOperationResult(request, model.RuntimeOperationStart, model.RuntimeOperationFailed)
				res.Failure = &model.RuntimeOperationFailure{Code: "start_failed", Message: "boom"}
				return res, nil
			},
		}
		origDelays := reconcileStartRetryDelays
		reconcileStartRetryDelays = []time.Duration{0, 0}
		defer func() { reconcileStartRetryDelays = origDelays }()

		now := time.Unix(1_700_000_000, 0)
		var logsMu sync.Mutex
		var logs []string
		reconciler := NewReconciler(client, desiredStore(model.EmbeddedRuntimeDesiredRunning, 1), 15*time.Millisecond, func(format string, args ...any) {
			logsMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logsMu.Unlock()
		})
		reconciler.now = func() time.Time {
			now = now.Add(time.Second)
			return now
		}

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			reconciler.Run(ctx)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if reconciler.StartAttemptsExhausted() {
				logsMu.Lock()
				hasPaused := false
				for _, line := range logs {
					if strings.HasPrefix(line, "embedded Runtime reconcile paused:") {
						hasPaused = true
					}
				}
				logsMu.Unlock()
				if hasPaused {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
		<-done

		if !reconciler.StartAttemptsExhausted() {
			t.Fatal("expected StartAttemptsExhausted() == true")
		}
		logsMu.Lock()
		defer logsMu.Unlock()
		pausedCount := 0
		for _, line := range logs {
			if strings.HasPrefix(line, "embedded Runtime reconcile paused:") {
				pausedCount++
			}
			if line == "embedded Runtime reconcile recovered" {
				t.Fatalf("unexpected recovered log while exhausted: %q", logs)
			}
		}
		if pausedCount != 1 {
			t.Fatalf("paused log count = %d, logs = %q", pausedCount, logs)
		}
	})

	t.Run("stop_succeeded_waits_for_offline_before_logging_recovered", func(t *testing.T) {
		client := &recordingRuntimeClient{
			status: embeddedReconcileStatus(model.RuntimeStateReady, recovery(model.RuntimeRecoveryStateArmed)),
		}
		store := &lockingDesiredStore{}
		store.setDesired(model.EmbeddedRuntimeDesiredStopped, 1)

		var logsMu sync.Mutex
		var logs []string
		reconciler := NewReconciler(client, store, 30*time.Millisecond, func(format string, args ...any) {
			logsMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logsMu.Unlock()
		})

		// Seed a prior degraded outcome before desired transitions to Stopped.
		client.statusErr = errors.New("temporary unreachable")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			reconciler.Run(ctx)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			logsMu.Lock()
			n := len(logs)
			logsMu.Unlock()
			if n >= 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Now Status recovers to Ready while Stop returns retained Succeeded, yet
		// subsequent Status observation remains Ready. "recovered" MUST NOT log.
		client.mu.Lock()
		client.statusErr = nil
		client.status = embeddedReconcileStatus(model.RuntimeStateReady, recovery(model.RuntimeRecoveryStateArmed))
		client.mu.Unlock()
		time.Sleep(120 * time.Millisecond)

		logsMu.Lock()
		for _, line := range logs {
			if line == "embedded Runtime reconcile recovered" {
				logsMu.Unlock()
				cancel()
				<-done
				t.Fatalf("logged recovered while runtime status remained Ready after Stop: %q", logs)
			}
		}
		stopCount := len(client.stopRequests())
		logsMu.Unlock()
		if stopCount == 0 {
			cancel()
			<-done
			t.Fatal("expected at least one Stop request while runtime stayed Ready")
		}

		// Once Status confirms Offline, "recovered" logs exactly once.
		client.setStatus(embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)))
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			logsMu.Lock()
			hasRecovered := false
			for _, line := range logs {
				if line == "embedded Runtime reconcile recovered" {
					hasRecovered = true
				}
			}
			logsMu.Unlock()
			if hasRecovered {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done

		logsMu.Lock()
		defer logsMu.Unlock()
		recoveredCount := 0
		for _, line := range logs {
			if line == "embedded Runtime reconcile recovered" {
				recoveredCount++
			}
		}
		if recoveredCount != 1 {
			t.Fatalf("recoveredCount = %d, logs = %q", recoveredCount, logs)
		}
	})

	t.Run("exhaustion_is_scoped_to_identity_generation_and_revision_and_clears_on_stopped_or_missing", func(t *testing.T) {
		client := &recordingRuntimeClient{
			status: embeddedReconcileStatus(model.RuntimeStateOffline, recovery(model.RuntimeRecoveryStateInactive)),
			start: func(request model.RuntimeMutationRequest) (model.RuntimeOperationResult, error) {
				res := runtimeOperationResult(request, model.RuntimeOperationStart, model.RuntimeOperationFailed)
				res.Failure = &model.RuntimeOperationFailure{Code: "start_failed", Message: "boom"}
				return res, nil
			},
		}
		origDelays := reconcileStartRetryDelays
		reconcileStartRetryDelays = []time.Duration{0, 0}
		defer func() { reconcileStartRetryDelays = origDelays }()

		now := time.Unix(1_700_000_000, 0)
		store := &lockingDesiredStore{}
		store.setDesired(model.EmbeddedRuntimeDesiredRunning, 5)
		reconciler := NewReconciler(client, store, time.Second, nil)
		reconciler.now = func() time.Time {
			now = now.Add(time.Second)
			return now
		}

		for i := range DefaultReconcileStartAttempts {
			err := reconciler.ReconcileOnce(t.Context())
			if !errors.Is(err, ErrReconcileOperationIncomplete) {
				t.Fatalf("attempt %d err = %v", i+1, err)
			}
		}
		if !reconciler.StartAttemptsExhausted() {
			t.Fatal("expected StartAttemptsExhausted() == true")
		}
		if !reconciler.StartAttemptsExhaustedFor("runtime-01", 7, 5) {
			t.Fatal("expected StartAttemptsExhaustedFor(runtime-01, 7, 5) == true")
		}
		if reconciler.StartAttemptsExhaustedFor("runtime-01", 8, 5) {
			t.Fatal("stale exhaustion matched newer generation 8")
		}
		if reconciler.StartAttemptsExhaustedFor("runtime-01", 7, 6) {
			t.Fatal("stale exhaustion matched newer desired revision 6")
		}
		if reconciler.StartAttemptsExhaustedFor("runtime-other", 7, 5) {
			t.Fatal("stale exhaustion matched different identity")
		}

		// Switching desired to Stopped while already Offline must clear exhaustion.
		store.setDesired(model.EmbeddedRuntimeDesiredStopped, 6)
		if err := reconciler.ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("stopped+offline ReconcileOnce err = %v", err)
		}
		if reconciler.StartAttemptsExhausted() {
			t.Fatal("expected StartAttemptsExhausted() cleared on desired stopped + offline")
		}

		// Re-exhaust then clear when desired row disappears.
		store.setDesired(model.EmbeddedRuntimeDesiredRunning, 7)
		for i := range DefaultReconcileStartAttempts {
			err := reconciler.ReconcileOnce(t.Context())
			if !errors.Is(err, ErrReconcileOperationIncomplete) {
				t.Fatalf("re-exhaust attempt %d err = %v", i+1, err)
			}
		}
		if !reconciler.StartAttemptsExhaustedFor("runtime-01", 7, 7) {
			t.Fatal("expected exhaustion for rev 7")
		}
		store.clearDesired()
		if err := reconciler.ReconcileOnce(t.Context()); err != nil {
			t.Fatalf("missing desired ReconcileOnce err = %v", err)
		}
		if reconciler.StartAttemptsExhausted() {
			t.Fatal("expected StartAttemptsExhausted() cleared when desired row disappears")
		}
	})
}
