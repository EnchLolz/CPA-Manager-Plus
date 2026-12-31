package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/artifact"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/cpaprocess"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/filetrust"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/journal"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/readiness"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/selection"
	runtimeupdate "github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/update"
)

var (
	ErrUnsupportedActivation  = errors.New("update activation is unsupported")
	ErrTargetStageUnavailable = errors.New("target finalized stage is unavailable")
	ErrTargetStageCorrupt     = errors.New("target finalized stage is corrupt")
)

const (
	ActivationExecutionTimeout           = 2 * time.Minute
	ActivationCandidateReadinessTimeout  = 40 * time.Second
	ActivationRollbackReadinessTimeout   = 40 * time.Second
	ActivationRollbackReserve            = 50 * time.Second
	ActivationTerminalPersistenceTimeout = 15 * time.Second
)

var (
	activationExecutionTimeout          = ActivationExecutionTimeout
	activationCandidateReadinessTimeout = ActivationCandidateReadinessTimeout
	activationRollbackReadinessTimeout  = ActivationRollbackReadinessTimeout
	activationRollbackReserve           = ActivationRollbackReserve
	activationPollInterval              = 200 * time.Millisecond
)

type activeSelectionStore interface {
	ResolveFinalized(string) (selection.Descriptor, error)
	Revalidate(selection.Descriptor) (selection.Descriptor, error)
	Commit(selection.Descriptor) error
}

type activationIntentStore interface {
	LoadActivationIntent(runtimeIdentity, operationID string) (selection.ActivationIntent, error)
	WriteActivationIntent(selection.ActivationIntent) error
	LoadPersistedSelection() (selection.Descriptor, bool, error)
}

var (
	activateConfiguredExecutors sync.Map // map[*Executor]struct{}
	executorIntentStores        sync.Map // map[*Executor]activationIntentStore
)

func writeSelectionProvenance(store activeSelectionStore, artifactID artifact.ID, origin, baselineVersion, operationID string) {
	writer, ok := store.(interface {
		WriteProvenance(selection.Provenance) error
	})
	if !ok {
		return
	}
	if err := writer.WriteProvenance(selection.Provenance{
		SchemaVersion: selection.SchemaVersion, ArtifactID: artifactID,
		Origin: origin, BaselineVersionAtCommit: baselineVersion, OperationID: operationID,
	}); err != nil {
		// The selection is already authoritative. A failed advisory write must
		// not roll back a committed selection or the associated process.
		log.Printf("record CPA selection provenance for operation %s: %v", operationID, err)
	}
}

type activationReadiness interface {
	Observe(context.Context) readiness.State
}

// ActivateUpdateRequest carries only freshness fences and exact target policy.
// Executable, metadata and rollback paths remain Supervisor-private.
type ActivateUpdateRequest struct {
	OperationID               string
	ExpectedRuntimeIdentity   string
	ExpectedRuntimeGeneration uint64
	ExpectedActiveArtifactID  artifact.ID
	TargetVersion             string
}

func (r ActivateUpdateRequest) Validate() error {
	if err := validateRequest(r.OperationID, r.ExpectedRuntimeIdentity, r.ExpectedRuntimeGeneration); err != nil ||
		!r.ExpectedActiveArtifactID.IsValid() || runtimeupdate.ValidateVersion(r.TargetVersion) != nil {
		return ErrInvalidRequest
	}
	return nil
}

// EnableActivateUpdate installs the selected startup authority and the local
// stage/selection dependencies before protocol admission begins.
func (e *Executor) EnableActivateUpdate(
	selected selection.Descriptor,
	observer activeArtifactRefresher,
	selections activeSelectionStore,
	ready activationReadiness,
) error {
	if selected.ExecutablePath == "" || observer == nil || selections == nil || ready == nil {
		return errors.New("activate-update requires active selection, artifact observation, selection storage and readiness")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed.Load() {
		return ErrPersistenceUnavailable
	}
	if selected.IsFinalizedStage() {
		resolved, err := selections.Revalidate(selected)
		if err != nil {
			return fmt.Errorf("configure selected finalized stage: %w", err)
		}
		selected = resolved
	}
	if err := refreshSelectedDescriptor(observer, &selected); err != nil {
		if selected.IsFinalizedStage() || !errors.Is(err, ErrActiveArtifactUnavailable) {
			return fmt.Errorf("configure selected active artifact: %w", err)
		}
	}
	e.active = selected
	e.executable = selected.ExecutablePath
	e.artifact = observer
	e.selections = selections
	e.readiness = ready
	activateConfiguredExecutors.Store(e, struct{}{})
	if intentStore, ok := selections.(activationIntentStore); ok && !isNilActivationIntentStore(intentStore) {
		executorIntentStores.Store(e, intentStore)
	} else {
		executorIntentStores.Delete(e)
	}
	if _, ok := e.journal.(*activationDestinationJournal); !ok {
		e.journal = &activationDestinationJournal{inner: e.journal, executor: e}
	}
	if err := e.restoreOriginStageRequestLocked(); err != nil {
		return err
	}
	return nil
}

// BindBundledArtifact attaches a verified bundled descriptor and artifact
// observer without configuring selection storage, prepare_update, or
// activate_update.
func (e *Executor) BindBundledArtifact(active selection.Descriptor, observer activeArtifactRefresher) error {
	if e == nil {
		return errors.New("executor is required")
	}
	if isNilInterface(observer) || active.Source != selection.SourceBundled || active.ExecutablePath == "" || !active.ArtifactID.IsValid() {
		return errors.New("bundled artifact binding requires a bundled selection, executable path, valid artifact ID, and observer")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed.Load() {
		return ErrPersistenceUnavailable
	}
	if e.selections != nil || e.isActivateUpdateConfigured() {
		return errors.New("cannot bind bundled artifact after activate-update is configured")
	}
	if err := verifyBundledArtifactFiles(active); err != nil {
		return fmt.Errorf("bind bundled artifact: %w", err)
	}
	refreshErr, err := refreshSelectedDescriptorDetailed(observer, &active)
	if err != nil {
		return fmt.Errorf("bind bundled artifact: %w", err)
	}
	if active.MetadataPath != "" && refreshErr != nil {
		if errors.Is(refreshErr, artifact.ErrManifestMismatch) {
			return fmt.Errorf("bind bundled artifact: %w", ErrActiveArtifactMismatch)
		}
		return fmt.Errorf("bind bundled artifact: %w", ErrActiveArtifactUnavailable)
	}
	e.active = active
	e.executable = active.ExecutablePath
	e.artifact = observer
	return nil
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func verifyBundledArtifactFiles(active selection.Descriptor) error {
	info, err := os.Lstat(active.ExecutablePath)
	if err != nil {
		return ErrActiveArtifactUnavailable
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return ErrActiveArtifactUnavailable
	}
	if active.MetadataPath != "" {
		metaInfo, err := os.Lstat(active.MetadataPath)
		if err != nil || !metaInfo.Mode().IsRegular() {
			return ErrActiveArtifactUnavailable
		}
	}
	return nil
}

func refreshSelectedDescriptor(observer activeArtifactRefresher, selected *selection.Descriptor) error {
	_, err := refreshSelectedDescriptorDetailed(observer, selected)
	return err
}

func refreshSelectedDescriptorDetailed(observer activeArtifactRefresher, selected *selection.Descriptor) (error, error) {
	if observer == nil || selected == nil || selected.ExecutablePath == "" {
		return nil, ErrActiveArtifactUnavailable
	}
	var refreshErr error
	if dynamic, ok := observer.(selectedArtifactRefresher); ok {
		refreshErr = dynamic.RefreshFrom(selected.ExecutablePath, selected.MetadataPath)
	} else {
		refreshErr = observer.Refresh()
	}
	observed := observer.Observation()
	if errors.Is(refreshErr, artifact.ErrExecutableUnavailable) || observed == nil || !observed.ArtifactID.IsValid() {
		return refreshErr, ErrActiveArtifactUnavailable
	}
	if selected.ArtifactID.IsValid() && observed.ArtifactID != selected.ArtifactID {
		return refreshErr, ErrActiveArtifactMismatch
	}
	selected.ArtifactID = observed.ArtifactID
	return refreshErr, nil
}

// refreshExpectedActiveArtifactLocked verifies the active artifact before
// destination staging or start. For non-Linux bundled descriptors bound at
// startup (without Linux update selection storage), it additionally enforces
// regular-file, execute-bit, manifest, and startup-bound digest invariants.
func (e *Executor) isBoundNonLinuxBundledLocked() bool {
	selected := e.currentDescriptorLocked()
	return e.selections == nil && selected.Source == selection.SourceBundled && selected.ArtifactID.IsValid()
}

func (e *Executor) refreshExpectedActiveArtifactLocked(expected artifact.ID) error {
	selected := e.currentDescriptorLocked()
	if e.isBoundNonLinuxBundledLocked() {
		if err := verifyBundledArtifactFiles(selected); err != nil {
			invalidateArtifactObserver(e.artifact, err)
			return err
		}
		check := selected
		refreshErr, err := refreshSelectedDescriptorDetailed(e.artifact, &check)
		if err != nil {
			return err
		}
		if selected.MetadataPath != "" && refreshErr != nil {
			if errors.Is(refreshErr, artifact.ErrManifestMismatch) {
				return ErrActiveArtifactMismatch
			}
			return ErrActiveArtifactUnavailable
		}
		if check.ArtifactID != expected {
			return ErrActiveArtifactMismatch
		}
		return nil
	}
	return refreshExpectedActiveArtifact(e.artifact, selected, expected)
}

// ActivateUpdate performs one bounded A -> candidate B transaction while the
// shared lifecycle gate excludes Start/Stop/Restart/automatic recovery.
func (e *Executor) ActivateUpdate(ctx context.Context, request ActivateUpdateRequest) (journal.Operation, error) {
	if err := request.Validate(); err != nil {
		return journal.Operation{}, err
	}
	if e.closed.Load() {
		return journal.Operation{}, ErrPersistenceUnavailable
	}
	operationDeadline := time.Now().Add(activationExecutionTimeout)
	preconditionCtx, cancelPreconditions := context.WithDeadline(ctx, operationDeadline)
	defer cancelPreconditions()

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := preconditionCtx.Err(); err != nil {
		return journal.Operation{}, err
	}
	if e.closed.Load() {
		return journal.Operation{}, ErrPersistenceUnavailable
	}
	observer, selections, ready := e.artifact, e.selections, e.readiness
	if observer == nil || selections == nil || ready == nil {
		return journal.Operation{}, ErrUnsupportedActivation
	}
	intentStore, ok := selections.(activationIntentStore)
	if !ok {
		return journal.Operation{}, ErrUnsupportedActivation
	}
	intent := journal.Intent{
		OperationID:               request.OperationID,
		OperationType:             UpdateOperationActivate,
		ExpectedRuntimeIdentity:   request.ExpectedRuntimeIdentity,
		ExpectedRuntimeGeneration: request.ExpectedRuntimeGeneration,
		RequestFingerprint:        updateOperationFingerprint(UpdateOperationActivate, request.TargetVersion),
	}
	operation, found, err := e.journal.Resolve(preconditionCtx, e.authority, intent)
	if err != nil {
		return journal.Operation{}, submissionError(err)
	}
	if found {
		if operation.State == journal.StateSucceeded {
			if err := e.verifyAppliedActivation(request, intentStore, observer); err != nil {
				return journal.Operation{}, err
			}
		}
		return operation, nil
	}
	if e.activeSelectionAmbiguous {
		return journal.Operation{}, journal.ErrOperationStateConflict
	}

	prior := e.currentDescriptorLocked()
	if prior.IsFinalizedStage() {
		prior, err = selections.Revalidate(prior)
		if err != nil {
			return journal.Operation{}, ErrActiveArtifactUnavailable
		}
	}
	if err := refreshExpectedActiveArtifact(observer, prior, request.ExpectedActiveArtifactID); err != nil {
		return journal.Operation{}, err
	}
	prior.ArtifactID = request.ExpectedActiveArtifactID

	candidate, err := selections.ResolveFinalized(request.TargetVersion)
	if err != nil {
		return journal.Operation{}, mapTargetStageError(err)
	}
	if candidate.ArtifactID == prior.ArtifactID {
		return journal.Operation{}, journal.ErrOperationStateConflict
	}

	activationIntent := selection.ActivationIntent{
		SchemaVersion: selection.SchemaVersion, OperationID: request.OperationID,
		RuntimeIdentity: e.authority.RuntimeIdentity, TargetVersion: request.TargetVersion,
		TargetArtifactID: candidate.ArtifactID, PreviousArtifactID: prior.ArtifactID,
	}
	oldTarget, err := e.process.PrepareStop()
	if err != nil {
		if errors.Is(err, cpaprocess.ErrStateConflict) {
			return journal.Operation{}, journal.ErrOperationStateConflict
		}
		return journal.Operation{}, fmt.Errorf("%w: reserve active child: %v", ErrExecutionFailed, err)
	}
	defer oldTarget.Release()
	oldInstance := e.process.Observe().InstanceID

	if err := intentStore.WriteActivationIntent(activationIntent); err != nil {
		return journal.Operation{}, fmt.Errorf("%w: record activation target: %w", ErrPersistenceUnavailable, err)
	}
	operation, created, err := e.journal.Begin(preconditionCtx, e.authority, intent)
	if err != nil {
		e.failRecoveryForAmbiguousBegin(err)
		return journal.Operation{}, submissionError(err)
	}
	if !created {
		return operation, nil
	}
	executionCtx, cancelExecution := context.WithDeadline(context.Background(), operationDeadline)
	defer cancelExecution()
	operation, err = e.journal.MarkRunning(executionCtx, e.authority.RuntimeIdentity, intent.OperationID)
	if err != nil {
		e.disableRecovery(RecoveryStateManualIntervention)
		return journal.Operation{}, fmt.Errorf("%w: %w", ErrPersistenceUnavailable, err)
	}

	// Candidate ownership starts only after durable running evidence. Recovery
	// stays disabled until either terminal success for B or terminal rollback
	// evidence for A has committed. Mask GET /v1/runtime/status to keep reporting
	// "starting" and the committed prior artifact while switching processes.
	var priorSnapshot *artifact.Observation
	if obs := observer.Observation(); obs != nil {
		copied := *obs
		priorSnapshot = &copied
	}
	e.beginActivationStatusMask(priorSnapshot)
	defer e.endActivationStatusMask()

	e.disableRecovery(RecoveryStateInactive)
	if _, err := oldTarget.Terminate(executionCtx); err != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, 0,
			"activation_stop_failed", err, operationDeadline)
	}
	oldTarget.Release()

	candidate, err = selections.Revalidate(candidate)
	if err == nil && candidate.ArtifactID != activationIntent.TargetArtifactID {
		err = ErrActiveArtifactMismatch
	}
	if err != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, 0,
			"activation_target_changed", err, operationDeadline)
	}
	if err := e.syncDestinationExpectedArtifactLocked(candidate.ArtifactID); err != nil {
		_ = e.restoreOriginStageRequestLocked()
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, 0,
			"activation_start_failed", err, operationDeadline)
	}
	started, err := e.startProcess(executionCtx, candidate.ExecutablePath)
	restoreErr := e.restoreOriginStageRequestLocked()
	if err != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, 0,
			"activation_start_failed", err, operationDeadline)
	}
	if restoreErr != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, started.InstanceID,
			"activation_start_failed", restoreErr, operationDeadline)
	}
	if err := e.waitExactReady(executionCtx, started.InstanceID, candidateReadinessBudget(operationDeadline)); err != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, started.InstanceID,
			"activation_readiness_failed", err, operationDeadline)
	}
	if _, err := selections.Revalidate(candidate); err != nil {
		return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, started.InstanceID,
			"activation_target_changed", err, operationDeadline)
	}

	if err := selections.Commit(candidate); err != nil {
		if errors.Is(err, selection.ErrSelectionNotPublished) {
			return e.rollbackActivation(operation, intent.OperationID, prior, oldInstance, started.InstanceID,
				"active_selection_persistence_failed", err, operationDeadline)
		}
		return e.completeManualIntervention(operation, intent.OperationID,
			"active_selection_persistence_failed", err)
	}
	if version := e.activationBaselineVersion(prior); version != "" {
		writeSelectionProvenance(selections, candidate.ArtifactID, selection.OriginUserUpdate, version, intent.OperationID)
	}

	// The durable selection commit is the point of no return. Every later
	// ordinary lifecycle/recovery spawn consumes B, and no terminal evidence
	// failure is allowed to roll the process back to A.
	e.active = candidate
	e.executable = candidate.ExecutablePath
	e.endActivationStatusMask()
	result, err := e.completeActivation(operation, intent.OperationID, journal.StateSucceeded, "")
	if err != nil {
		e.disableRecovery(RecoveryStateManualIntervention)
		return operation, fmt.Errorf("%w: record committed activation result: %w", ErrExecutionFailed, err)
	}
	e.armFreshRecovery(started)
	return result, nil
}

func (e *Executor) beginActivationStatusMask(prior *artifact.Observation) {
	e.recoveryMu.Lock()
	defer e.recoveryMu.Unlock()
	e.activationGen++
	e.activationInFlight = true
	if prior != nil {
		copied := *prior
		e.activationPriorArtifact = &copied
	} else {
		e.activationPriorArtifact = nil
	}
}

func (e *Executor) endActivationStatusMask() {
	e.recoveryMu.Lock()
	defer e.recoveryMu.Unlock()
	if !e.activationInFlight {
		return
	}
	e.activationInFlight = false
	e.activationPriorArtifact = nil
	e.activationGen++
}

// ActivationStatusOverride reports the monotonic activation transition
// generation, whether an activation transition is currently in flight, and a
// defensive copy of the committed baseline artifact when active.
func (e *Executor) ActivationStatusOverride() (uint64, bool, *artifact.Observation) {
	e.recoveryMu.Lock()
	defer e.recoveryMu.Unlock()
	if !e.activationInFlight {
		return e.activationGen, false, nil
	}
	if e.activationPriorArtifact == nil {
		return e.activationGen, true, nil
	}
	copied := *e.activationPriorArtifact
	return e.activationGen, true, &copied
}

// A successful journal replay is not proof that the same digest is still
// active. Verify the exact target recorded before this operation could run.
func isNilActivationIntentStore(store activationIntentStore) bool {
	if store == nil {
		return true
	}
	v := reflect.ValueOf(store)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func (e *Executor) isActivateUpdateConfigured() bool {
	if e == nil {
		return false
	}
	_, ok := activateConfiguredExecutors.Load(e)
	return ok
}

func (e *Executor) resolveActivationIntentStore() (activationIntentStore, bool) {
	if e == nil {
		return nil, false
	}
	raw, ok := executorIntentStores.Load(e)
	if !ok || raw == nil {
		return nil, false
	}
	store, ok := raw.(activationIntentStore)
	if !ok || isNilActivationIntentStore(store) {
		return nil, false
	}
	return store, true
}

func (e *Executor) verifyAppliedActivation(request ActivateUpdateRequest, store activationIntentStore, observer activeArtifactRefresher) error {
	if e.activeSelectionAmbiguous {
		return journal.ErrOperationStateConflict
	}
	record, err := store.LoadActivationIntent(request.ExpectedRuntimeIdentity, request.OperationID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return journal.ErrOperationStateConflict
		}
		return fmt.Errorf("%w: %w", ErrPersistenceUnavailable, err)
	}
	if record.OperationID != request.OperationID ||
		record.RuntimeIdentity != e.authority.RuntimeIdentity || record.TargetVersion != request.TargetVersion ||
		!record.TargetArtifactID.IsValid() || !record.PreviousArtifactID.IsValid() ||
		record.TargetArtifactID == record.PreviousArtifactID ||
		record.PreviousArtifactID != request.ExpectedActiveArtifactID {
		return journal.ErrOperationStateConflict
	}
	persisted, hasPersisted, selErr := store.LoadPersistedSelection()
	if selErr != nil {
		return fmt.Errorf("%w: %w", ErrPersistenceUnavailable, selErr)
	}
	if !hasPersisted {
		return journal.ErrOperationStateConflict
	}
	if persisted.Version == record.TargetVersion && persisted.ArtifactID != record.TargetArtifactID {
		return journal.ErrOperationStateConflict
	}
	selected := e.currentDescriptorLocked()
	if !selected.IsFinalizedStage() || selected.Version != record.TargetVersion || selected.ArtifactID != record.TargetArtifactID {
		return ErrActiveArtifactMismatch
	}
	return refreshExpectedActiveArtifact(observer, selected, record.TargetArtifactID)
}

func (e *Executor) activationBaselineVersion(prior selection.Descriptor) string {
	manifest := prior.MetadataPath
	if state, err := e.acquisitionState(); err == nil {
		manifest = state.manifestPath // Immutable after acquisition configuration.
	} else if prior.IsFinalizedStage() {
		return ""
	}
	pinned, err := loadPinnedArtifactManifest(manifest)
	if err != nil {
		log.Printf("read CPA baseline version for selection provenance: %v", err)
		return ""
	}
	return pinned.Version
}

func mapTargetStageError(err error) error {
	switch {
	case errors.Is(err, runtimeupdate.ErrStageUnavailable):
		return fmt.Errorf("%w: %v", ErrTargetStageUnavailable, err)
	case errors.Is(err, runtimeupdate.ErrStageConflict), errors.Is(err, selection.ErrSelectionInvalid):
		return fmt.Errorf("%w: %v", ErrTargetStageCorrupt, err)
	default:
		return fmt.Errorf("%w: %v", ErrTargetStageCorrupt, err)
	}
}

func candidateReadinessBudget(operationDeadline time.Time) time.Duration {
	remainingForCandidate := time.Until(operationDeadline.Add(-activationRollbackReserve))
	if remainingForCandidate < 0 {
		return 0
	}
	if remainingForCandidate < activationCandidateReadinessTimeout {
		return remainingForCandidate
	}
	return activationCandidateReadinessTimeout
}

func (e *Executor) waitExactReady(ctx context.Context, instanceID uint64, budget time.Duration) error {
	if instanceID == 0 || budget <= 0 {
		return context.DeadlineExceeded
	}
	readyCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for {
		observed := e.process.Observe()
		if observed.InstanceID != instanceID {
			return errors.New("exact child ownership changed")
		}
		switch observed.State {
		case cpaprocess.StateExited:
			return errors.New("exact child exited before readiness")
		case cpaprocess.StateUnknown:
			return errors.New("exact child ownership is unknown")
		case cpaprocess.StateRunning:
		default:
			return errors.New("exact child is not running")
		}
		state := e.readiness.Observe(readyCtx)
		if state == readiness.Ready {
			after := e.process.Observe()
			if after.State == cpaprocess.StateRunning && after.InstanceID == instanceID {
				return nil
			}
			return errors.New("exact child changed after readiness")
		}
		if state == readiness.Unknown || state == readiness.Offline {
			return fmt.Errorf("exact child readiness became %s", state)
		}
		timer := time.NewTimer(activationPollInterval)
		select {
		case <-readyCtx.Done():
			timer.Stop()
			return readyCtx.Err()
		case <-timer.C:
		}
	}
}

func (e *Executor) rollbackActivation(
	operation journal.Operation,
	operationID string,
	prior selection.Descriptor,
	priorInstance uint64,
	candidateInstance uint64,
	failureCode string,
	executionErr error,
	operationDeadline time.Time,
) (journal.Operation, error) {
	rollbackCtx, cancel := context.WithDeadline(context.Background(), operationDeadline)
	defer cancel()
	observed := e.process.Observe()

	if candidateInstance != 0 {
		if observed.InstanceID != candidateInstance {
			return e.failRollback(operation, operationID, prior, errors.New("candidate ownership changed"))
		}
		switch observed.State {
		case cpaprocess.StateRunning:
			target, err := e.process.PrepareStop()
			if err != nil {
				return e.failRollback(operation, operationID, prior, err)
			}
			if _, err := target.Terminate(rollbackCtx); err != nil {
				target.Release()
				return e.failRollback(operation, operationID, prior, err)
			}
			target.Release()
		case cpaprocess.StateExited:
		case cpaprocess.StateUnknown:
			return e.failRollback(operation, operationID, prior, errors.New("candidate ownership is unknown"))
		default:
			return e.failRollback(operation, operationID, prior, errors.New("candidate ownership is not confirmed"))
		}
	}

	if prior.IsFinalizedStage() {
		resolved, err := e.selections.Revalidate(prior)
		if err != nil {
			return e.failRollback(operation, operationID, prior, err)
		}
		prior = resolved
	}
	if err := refreshSelectedDescriptor(e.artifact, &prior); err != nil {
		return e.failRollback(operation, operationID, prior, err)
	}

	observed = e.process.Observe()
	var restored cpaprocess.Observation
	if observed.State == cpaprocess.StateRunning && observed.InstanceID == priorInstance && candidateInstance == 0 {
		if err := e.restoreOriginStageRequestLocked(); err != nil {
			return e.failRollback(operation, operationID, prior, err)
		}
		restored = observed
	} else {
		if observed.State == cpaprocess.StateUnknown || observed.State == cpaprocess.StateRunning {
			return e.failRollback(operation, operationID, prior, errors.New("cannot safely spawn rollback child"))
		}
		if err := e.syncDestinationExpectedArtifactLocked(prior.ArtifactID); err != nil {
			_ = e.restoreOriginStageRequestLocked()
			return e.failRollback(operation, operationID, prior, err)
		}
		var err error
		restored, err = e.startProcess(rollbackCtx, prior.ExecutablePath)
		restoreErr := e.restoreOriginStageRequestLocked()
		if err != nil {
			return e.failRollback(operation, operationID, prior, err)
		}
		if restoreErr != nil {
			return e.failRollback(operation, operationID, prior, restoreErr)
		}
	}
	if err := e.waitExactReady(rollbackCtx, restored.InstanceID, activationRollbackReadinessTimeout); err != nil {
		return e.failRollback(operation, operationID, prior, err)
	}
	result, err := e.completeActivation(operation, operationID, journal.StateFailed, failureCode)
	if err != nil {
		e.disableRecovery(RecoveryStateManualIntervention)
		return operation, fmt.Errorf("%w: record rollback result: %w", ErrExecutionFailed, err)
	}
	e.armFreshRecovery(restored)
	_ = executionErr // failureCode is the stable journal/protocol contract.
	return result, nil
}

func invalidateArtifactObserver(observer activeArtifactRefresher, reason error) {
	if observer == nil {
		return
	}
	if invalidator, ok := observer.(artifactObservationInvalidator); ok {
		invalidator.Invalidate(reason)
	}
}

func (e *Executor) restoreOrClearPriorArtifact(prior selection.Descriptor, reason error) {
	if e.artifact == nil {
		return
	}
	restoredPrior := prior
	if restoredPrior.IsFinalizedStage() {
		resolved, err := e.selections.Revalidate(restoredPrior)
		if err != nil {
			invalidateArtifactObserver(e.artifact, err)
			return
		}
		restoredPrior = resolved
	}
	if err := refreshSelectedDescriptor(e.artifact, &restoredPrior); err != nil {
		invalidateArtifactObserver(e.artifact, errors.Join(reason, err))
	}
}

func (e *Executor) failRollback(operation journal.Operation, operationID string, prior selection.Descriptor, rollbackErr error) (journal.Operation, error) {
	e.restoreOrClearPriorArtifact(prior, rollbackErr)
	result, err := e.completeActivation(operation, operationID, journal.StateFailed, "activation_rollback_failed")
	e.disableRecovery(RecoveryStateManualIntervention)
	if err != nil {
		return operation, fmt.Errorf("%w: rollback and terminal persistence failed: %v; %w", ErrExecutionFailed, rollbackErr, err)
	}
	return result, nil
}

func (e *Executor) completeManualIntervention(
	operation journal.Operation,
	operationID string,
	failureCode string,
	executionErr error,
) (journal.Operation, error) {
	e.activeSelectionAmbiguous = true
	invalidateArtifactObserver(e.artifact, executionErr)
	result, err := e.completeActivation(operation, operationID, journal.StateFailed, failureCode)
	e.disableRecovery(RecoveryStateManualIntervention)
	if err != nil {
		return operation, fmt.Errorf("%w: ambiguous activation and terminal persistence: %v; %w", ErrExecutionFailed, executionErr, err)
	}
	return result, nil
}

func (e *Executor) completeActivation(
	operation journal.Operation,
	operationID string,
	state journal.State,
	failureCode string,
) (journal.Operation, error) {
	completeCtx, cancel := context.WithTimeout(context.Background(), ActivationTerminalPersistenceTimeout)
	defer cancel()
	result, err := e.journal.Complete(completeCtx, e.authority.RuntimeIdentity, operationID, state, failureCode)
	if err != nil {
		return operation, err
	}
	return result, nil
}

const originStageRequestFile = ".stage-request.json"

type activationDestinationJournal struct {
	inner                  operationJournal
	executor               *Executor
	activeSpawnOpID        string
	activeSpawnFailureCode string
	stageWriteHook         func(targetName, step string) error
}

func spawnFailureCodeForOperationType(opType string) string {
	switch opType {
	case "start":
		return "process_start_failed"
	case "restart":
		return "process_restart_start_failed"
	case "auto_recovery":
		return "process_recovery_start_failed"
	default:
		return ""
	}
}

func (j *activationDestinationJournal) Resolve(ctx context.Context, authority journal.Authority, intent journal.Intent) (journal.Operation, bool, error) {
	if intent.OperationType == "stage_destination" && !j.executor.activeSelectionAmbiguous {
		if err := j.executor.restoreOriginStageRequestLocked(); err != nil {
			return journal.Operation{}, false, err
		}
	}
	return j.inner.Resolve(ctx, authority, intent)
}

func (j *activationDestinationJournal) Get(ctx context.Context, runtimeIdentity, operationID string) (journal.Operation, error) {
	return j.inner.Get(ctx, runtimeIdentity, operationID)
}

func (j *activationDestinationJournal) Begin(ctx context.Context, authority journal.Authority, intent journal.Intent) (journal.Operation, bool, error) {
	op, created, err := j.inner.Begin(ctx, authority, intent)
	if err == nil && created {
		if failureCode := spawnFailureCodeForOperationType(intent.OperationType); failureCode != "" {
			j.activeSpawnOpID = intent.OperationID
			j.activeSpawnFailureCode = failureCode
		}
	}
	return op, created, err
}

func (j *activationDestinationJournal) MarkRunning(ctx context.Context, runtimeIdentity, operationID string) (journal.Operation, error) {
	op, err := j.inner.MarkRunning(ctx, runtimeIdentity, operationID)
	if err != nil {
		if operationID == j.activeSpawnOpID {
			j.activeSpawnOpID = ""
			j.activeSpawnFailureCode = ""
		}
		return op, err
	}
	if operationID == j.activeSpawnOpID {
		if syncErr := j.executor.reconcileDestinationStageForCurrentSelectionLocked(); syncErr != nil {
			failureCode := j.activeSpawnFailureCode
			j.activeSpawnOpID = ""
			j.activeSpawnFailureCode = ""
			restoreErr := j.executor.restoreOriginStageRequestLocked()
			completeCtx, cancel := context.WithTimeout(context.Background(), ActivationTerminalPersistenceTimeout)
			_, completeErr := j.inner.Complete(completeCtx, runtimeIdentity, operationID, journal.StateFailed, failureCode)
			cancel()
			return journal.Operation{}, errors.Join(syncErr, restoreErr, completeErr)
		}
	}
	return op, nil
}

func (j *activationDestinationJournal) Complete(ctx context.Context, runtimeIdentity, operationID string, state journal.State, failureCode string) (journal.Operation, error) {
	var restoreErr error
	if operationID == j.activeSpawnOpID {
		j.activeSpawnOpID = ""
		j.activeSpawnFailureCode = ""
		handled, err := j.executor.reconcileBundledBaselineDestinationLocked()
		if err != nil || handled {
			restoreErr = err
		} else {
			restoreErr = j.executor.restoreOriginStageRequestLocked()
		}
	}
	op, err := j.inner.Complete(ctx, runtimeIdentity, operationID, state, failureCode)
	if err != nil {
		return op, err
	}
	if restoreErr != nil {
		return op, restoreErr
	}
	return op, nil
}

func (j *activationDestinationJournal) Close() error {
	return j.inner.Close()
}

func (e *Executor) loadOriginStageRequestLocked() (*DestinationRequest, error) {
	if e.destination == nil {
		return nil, nil
	}
	name := filepath.Join(e.destination.root, originStageRequestFile)
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || filetrust.RequireCurrentProcessOwner(info) != nil || (os.Geteuid() >= 0 && info.Mode().Perm()&0o077 != 0) {
		return nil, ErrPersistenceUnavailable
	}
	data, err := os.ReadFile(name)
	var r DestinationRequest
	if err != nil || json.Unmarshal(data, &r) != nil || r.Validate() != nil {
		return nil, ErrPersistenceUnavailable
	}
	canonical, _ := json.Marshal(r)
	if !bytes.Equal(data, canonical) {
		return nil, ErrPersistenceUnavailable
	}
	return &r, nil
}

func (e *Executor) callStageWriteHookLocked(targetName, step string) error {
	if aj, ok := e.journal.(*activationDestinationJournal); ok && aj.stageWriteHook != nil {
		return aj.stageWriteHook(targetName, step)
	}
	return nil
}

func (e *Executor) writeAtomicDestinationJSONLocked(targetName string, r DestinationRequest) error {
	data, err := json.Marshal(r)
	if err != nil || r.Validate() != nil {
		return ErrPersistenceUnavailable
	}
	tmp := filepath.Join(e.destination.root, "."+targetName+".tmp")
	_ = os.Remove(tmp)
	if err := e.callStageWriteHookLocked(targetName, "write"); err != nil {
		return err
	}
	if err := writeDestinationFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := e.callStageWriteHookLocked(targetName, "rename"); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(e.destination.root, targetName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := e.callStageWriteHookLocked(targetName, "dirsync"); err != nil {
		return err
	}
	return syncDestinationDirectory(e.destination.root)
}
func (e *Executor) syncDestinationExpectedArtifactLocked(artifactID artifact.ID) error {
	if e.destination == nil {
		return nil
	}
	staged, err := e.destination.load()
	if err != nil || staged == nil {
		return err
	}
	if !artifactID.IsValid() {
		return ErrActiveArtifactMismatch
	}
	origin, err := e.loadOriginStageRequestLocked()
	if err != nil {
		return err
	}
	if origin == nil && staged.ExpectedActiveArtifactID != artifactID {
		if err := e.writeAtomicDestinationJSONLocked(originStageRequestFile, *staged); err != nil {
			return err
		}
	}
	if staged.ExpectedActiveArtifactID == artifactID {
		return nil
	}
	updated := *staged
	updated.ExpectedActiveArtifactID = artifactID
	return e.writeAtomicDestinationJSONLocked("stage.json", updated)
}

func (e *Executor) restoreOriginStageRequestLocked() error {
	if e.destination == nil {
		return nil
	}
	origin, err := e.loadOriginStageRequestLocked()
	if err != nil || origin == nil {
		return err
	}
	staged, err := e.destination.load()
	if err != nil || staged == nil {
		return err
	}
	if staged.OperationID != origin.OperationID || reflect.DeepEqual(*staged, *origin) {
		return nil
	}
	return e.writeAtomicDestinationJSONLocked("stage.json", *origin)
}

func (e *Executor) reconcileDestinationStageForCurrentSelectionLocked() error {
	if e.destination == nil {
		return nil
	}
	descriptor := e.currentDescriptorLocked()
	if descriptor.IsFinalizedStage() {
		if !descriptor.ArtifactID.IsValid() {
			return ErrActiveArtifactMismatch
		}
		return e.syncDestinationExpectedArtifactLocked(descriptor.ArtifactID)
	}
	if handled, err := e.reconcileBundledBaselineDestinationLocked(); err != nil || handled {
		return err
	}
	return e.restoreOriginStageRequestLocked()
}
