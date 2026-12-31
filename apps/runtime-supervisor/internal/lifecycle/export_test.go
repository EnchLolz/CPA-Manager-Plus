package lifecycle

import (
	"context"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/artifact"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/cpaprocess"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/journal"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/readiness"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/selection"
)

// ActivationProtocolTestHarness exposes the activationFixture dependencies to
// package lifecycle_test so protocol GET /v1/runtime/status tests can exercise
// real ActivateUpdate transitions without an import cycle.
type ActivationProtocolTestHarness struct {
	Executor        *Executor
	Observer        *artifact.Observer
	FakeObserver    activeArtifactRefresher
	Readiness       readiness.State
	SetCandidateErr func(commitErr error)
	SetUnknownB     func()
	DeletePrior     func()
	RunActivate     func(ctx context.Context) (journal.Operation, error)
}

func NewActivationProtocolTestHarness(t *testing.T) *ActivationProtocolTestHarness {
	t.Helper()
	f := newActivationFixture(t)
	h := &ActivationProtocolTestHarness{
		Executor:     f.starter,
		FakeObserver: f.observer,
	}
	h.SetCandidateErr = func(commitErr error) {
		f.selections.commitErr = commitErr
	}
	h.SetUnknownB = func() {
		f.ready.hook = func(path string) {
			if path == activationPathB {
				f.child.observation.State = cpaprocess.StateUnknown
			}
		}
		f.ready.states[activationPathB] = readiness.Unknown
	}
	h.DeletePrior = func() {
		prev := f.ready.hook
		f.ready.hook = func(path string) {
			if prev != nil {
				prev(path)
			}
			if path == activationPathB {
				delete(f.observer.byPath, activationPathA)
			}
		}
	}
	h.RunActivate = func(ctx context.Context) (journal.Operation, error) {
		return f.starter.ActivateUpdate(ctx, activateRequest("activate-proto-1", "7.3.4"))
	}
	_ = selection.ErrSelectionPublicationAmbiguous
	return h
}
