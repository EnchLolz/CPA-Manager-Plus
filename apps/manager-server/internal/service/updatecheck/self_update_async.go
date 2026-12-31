package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	AsyncActivationCapabilityV1 = "async_activation_v1"
	ActivationModeAsyncV1       = "async_v1"

	ActivationPhaseAccepted          = "accepted"
	ActivationPhaseQuiescing         = "quiescing"
	ActivationPhaseSnapshotting      = "snapshotting"
	ActivationPhaseVerifyingSnapshot = "verifying_snapshot"
	ActivationPhaseActivating        = "activating"
	ActivationPhaseTrial             = "trial"
	ActivationPhaseCommitted         = "committed"
	ActivationPhaseRolledBack        = "rolled_back"
	ActivationPhaseFailed            = "failed"
	ActivationPhaseUnknown           = "unknown"
	ActivationPhaseRecoveryRequired  = "recovery_required"

	DefaultAsyncFenceTimeout     = 15 * time.Second
	DefaultAsyncSnapshotTimeout  = 10 * time.Minute
	DefaultAsyncTotalBudget      = 15 * time.Minute
	DefaultAsyncAbortTimeout     = 5 * time.Second
	DefaultAsyncHistoryLimit     = 10
	DefaultAsyncHistoryRetention = 7 * 24 * time.Hour

	activationStateSchemaVersion = 1
	maxActivationStateFileBytes  = 256 * 1024
)

// ActivationStatePathForDB returns the Manager-owned private state file path
// derived from an on-disk SQLite path, or "" for in-memory databases.
func ActivationStatePathForDB(dbPath string) string {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if trimmed == ":memory:" || strings.HasPrefix(lower, "file::memory:") || strings.Contains(lower, "mode=memory") {
		return ""
	}
	absDBPath, err := filepath.Abs(trimmed)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Clean(absDBPath)), "runtime-state", "slot-activation-state.json")
}

// PreEngageActivationWriteHoldIfPending inspects the Manager private activation
// state file BEFORE startup SQLite migrations, derived maintenance, or
// background workers run (H-2). When an unresolved post-intent record or
// corrupt state exists on disk and no Launcher-supervised CPAMP_TRIAL_HOLD=1
// trial is pending, it first attempts a bounded pre-open reconciliation against
// Launcher (which does not depend on SQLite). Only if the outcome remains
// unresolved or Launcher is unreachable/active does it engage the process-wide
// write hold and startup write freeze.
func PreEngageActivationWriteHoldIfPending(dbPath string) bool {
	statePath := ActivationStatePathForDB(dbPath)
	if statePath == "" {
		return false
	}
	launcher, _ := NewLauncherClientFromEnv()
	if launcher == nil {
		if _, err := os.Lstat(statePath); os.IsNotExist(err) {
			return false
		}
	}
	state, corrupt, err := readPersistedActivationState(statePath)
	if err == nil && !corrupt && (state.Active == nil || isPreHandoffPhase(state.Active.Phase)) {
		return false
	}

	// H-2: Before freezing SQLite migrations & bootstrap, try a bounded
	// pre-open reconciliation against Launcher when not in an initial
	// CPAMP_TRIAL_HOLD=1 trial. If Launcher already confirms a clean terminal
	// outcome (or idle state on corrupt file), archive/settle before open so
	// sqlite.Migrate (WAL + synchronous=FULL + DDL) and bootstrap.Run run
	// normally on startup.
	if launcher != nil && strings.TrimSpace(os.Getenv("CPAMP_TRIAL_HOLD")) != "1" {
		reconcileCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		ls, lsErr := launcher.Status(reconcileCtx)
		cancel()
		if lsErr == nil {
			if err != nil || corrupt {
				if launcherActivationSettled(ls) {
					return false
				}
			} else if state.Active != nil {
				if settled, ok := settleActiveBeforeOpen(state, ls); ok {
					if writeErr := writePersistedActivationStateAtomic(statePath, settled); writeErr == nil {
						return false
					}
				}
			}
		}
	}

	middleware.EngageProcessTrialHold()
	if strings.TrimSpace(os.Getenv("CPAMP_TRIAL_HOLD")) != "1" {
		middleware.EngageProcessStartupWriteFreeze()
	}
	return true
}

func settleActiveBeforeOpen(state persistedActivationState, ls LauncherSlotStatus) (persistedActivationState, bool) {
	if state.Active == nil || !launcherActivationSettled(ls) {
		return state, false
	}
	rec := *state.Active
	lastID := strings.TrimSpace(ls.LastAttemptID)
	runningVer := strings.TrimSpace(ls.RunningVersion)
	activeSlot := strings.TrimSpace(ls.ActiveSlot)
	if lastID != rec.AttemptID || runningVer == "" {
		return state, false
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	switch {
	case ls.State == "committed":
		if runningVer != rec.TargetVersion || (activeSlot != "" && activeSlot != rec.TargetVersion) {
			return state, false
		}
		rec.Phase = ActivationPhaseCommitted
		rec.ErrorCode = ""
		rec.ErrorMessage = ""
	case (ls.State == "rolled_back" || strings.TrimSpace(ls.LastRolledBackSlot) == rec.TargetVersion) && runningVer != rec.TargetVersion:
		rec.Phase = ActivationPhaseRolledBack
		rec.ErrorCode = strings.TrimSpace(ls.LastFailureCode)
	default:
		return state, false
	}
	rec.PhaseStartedAt = nowStr
	rec.Revision++
	rec.UpdatedAt = nowStr
	rec.FinishedAt = nowStr
	rec.HandoffConfirmed = true
	rec.WriteHoldActive = false
	rec.SnapshotDir = ""

	next := state
	next.Active = nil
	replaced := false
	next.History = append([]persistedActivationRecord(nil), state.History...)
	for i := range next.History {
		if next.History[i].AttemptID == rec.AttemptID {
			next.History[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		next.History = append(next.History, rec)
	}
	next.SchemaVersion = activationStateSchemaVersion
	return next, true
}

// PreSlotSnapshotWithProgressFunc creates an online SQLite snapshot and emits
// truthful phase transitions (`snapshotting`, `verifying_snapshot`).
type PreSlotSnapshotWithProgressFunc func(ctx context.Context, targetVersion string, onPhase func(phase string)) (snapshotDir string, currentSchemaGen int, err error)

// CollectorActivationInfo summarizes active collector posture for risk reporting
// during pre-slot write quiescing and snapshotting.
type CollectorActivationInfo struct {
	Mode           string
	RetentionMS    int64
	RetentionKnown bool
	Running        bool
}

// CollectorInfoFunc returns a read-only snapshot of collector mode and queue
// retention budget without mutating collector state.
type CollectorInfoFunc func() CollectorActivationInfo

// SlotActivationOperation projects the Manager-owned pre-handoff activation
// lifecycle and its Launcher-reconciled terminal state.
type SlotActivationOperation struct {
	AttemptID               string `json:"attempt_id"`
	SourceVersion           string `json:"source_version,omitempty"`
	TargetVersion           string `json:"target_version"`
	Phase                   string `json:"phase"`
	Revision                uint64 `json:"revision"`
	StartedAt               string `json:"started_at"`
	PhaseStartedAt          string `json:"phase_started_at"`
	UpdatedAt               string `json:"updated_at"`
	FinishedAt              string `json:"finished_at,omitempty"`
	ErrorCode               string `json:"error_code,omitempty"`
	ErrorMessage            string `json:"error_message,omitempty"`
	SnapshotDurationMS      int64  `json:"snapshot_duration_ms,omitempty"`
	FenceDurationMS         int64  `json:"fence_duration_ms,omitempty"`
	CollectorMode           string `json:"collector_mode,omitempty"`
	CollectorRetentionMS    int64  `json:"collector_retention_ms,omitempty"`
	CollectorRetentionKnown bool   `json:"collector_retention_known,omitempty"`
	CollectorRisk           string `json:"collector_risk,omitempty"`
	HandoffConfirmed        bool   `json:"handoff_confirmed,omitempty"`
	WriteHoldActive         bool   `json:"write_hold_active,omitempty"`
}

type persistedActivationState struct {
	SchemaVersion int                         `json:"schema_version"`
	Active        *persistedActivationRecord  `json:"active,omitempty"`
	History       []persistedActivationRecord `json:"history,omitempty"`
}

type persistedActivationRecord struct {
	AttemptID               string `json:"attempt_id"`
	SourceVersion           string `json:"source_version,omitempty"`
	TargetVersion           string `json:"target_version"`
	Phase                   string `json:"phase"`
	Revision                uint64 `json:"revision"`
	StartedAt               string `json:"started_at"`
	PhaseStartedAt          string `json:"phase_started_at"`
	UpdatedAt               string `json:"updated_at"`
	FinishedAt              string `json:"finished_at,omitempty"`
	ErrorCode               string `json:"error_code,omitempty"`
	ErrorMessage            string `json:"error_message,omitempty"`
	SnapshotDir             string `json:"snapshot_dir,omitempty"`
	SnapshotDurationMS      int64  `json:"snapshot_duration_ms,omitempty"`
	FenceDurationMS         int64  `json:"fence_duration_ms,omitempty"`
	CollectorMode           string `json:"collector_mode,omitempty"`
	CollectorRetentionMS    int64  `json:"collector_retention_ms,omitempty"`
	CollectorRetentionKnown bool   `json:"collector_retention_known,omitempty"`
	CollectorRisk           string `json:"collector_risk,omitempty"`
	HandoffConfirmed        bool   `json:"handoff_confirmed,omitempty"`
	WriteHoldActive         bool   `json:"write_hold_active,omitempty"`
}

func (r persistedActivationRecord) toOperation() *SlotActivationOperation {
	return &SlotActivationOperation{
		AttemptID:               r.AttemptID,
		SourceVersion:           r.SourceVersion,
		TargetVersion:           r.TargetVersion,
		Phase:                   r.Phase,
		Revision:                r.Revision,
		StartedAt:               r.StartedAt,
		PhaseStartedAt:          r.PhaseStartedAt,
		UpdatedAt:               r.UpdatedAt,
		FinishedAt:              r.FinishedAt,
		ErrorCode:               r.ErrorCode,
		ErrorMessage:            r.ErrorMessage,
		SnapshotDurationMS:      r.SnapshotDurationMS,
		FenceDurationMS:         r.FenceDurationMS,
		CollectorMode:           r.CollectorMode,
		CollectorRetentionMS:    r.CollectorRetentionMS,
		CollectorRetentionKnown: r.CollectorRetentionKnown,
		CollectorRisk:           r.CollectorRisk,
		HandoffConfirmed:        r.HandoffConfirmed,
		WriteHoldActive:         r.WriteHoldActive,
	}
}

func isPreHandoffPhase(phase string) bool {
	switch phase {
	case ActivationPhaseAccepted,
		ActivationPhaseQuiescing,
		ActivationPhaseSnapshotting,
		ActivationPhaseVerifyingSnapshot:
		return true
	default:
		return false
	}
}

func isUnresolvedHandoffOrRecoveryPhase(phase string) bool {
	switch phase {
	case ActivationPhaseActivating,
		ActivationPhaseTrial,
		ActivationPhaseUnknown,
		ActivationPhaseRecoveryRequired:
		return true
	default:
		return false
	}
}

func isTerminalActivationPhase(phase string) bool {
	switch phase {
	case ActivationPhaseCommitted,
		ActivationPhaseRolledBack,
		ActivationPhaseFailed:
		return true
	default:
		return false
	}
}

// SetPreSlotSnapshotWithProgress configures the progress-aware online SQLite
// snapshot callback used prior to slot activation.
func (s *Service) SetPreSlotSnapshotWithProgress(fn PreSlotSnapshotWithProgressFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.preSlotSnapshotWithProgress = fn
}

// SetCollectorInfo configures the read-only collector posture callback used to
// report retention risk on async activation operations.
func (s *Service) SetCollectorInfo(fn CollectorInfoFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.collectorInfo = fn
}

// SetActivationStatePath configures the private Manager-owned state file used
// to persist async activation attempt metadata outside SQLite and backups/.
func (s *Service) SetActivationStatePath(path string) {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	s.activationStatePath = strings.TrimSpace(path)
	s.asyncStateLoaded = false
	s.asyncStateCorrupt = false
}

// SetAsyncActivationBudgets overrides phase/total timeouts for async activation
// (primarily for deterministic tests and isolated slow-disk verification).
func (s *Service) SetAsyncActivationBudgets(fenceTimeout, snapshotTimeout, totalBudget time.Duration) {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if fenceTimeout > 0 {
		s.asyncFenceTimeout = fenceTimeout
	}
	if snapshotTimeout > 0 {
		s.asyncSnapshotTimeout = snapshotTimeout
	}
	if totalBudget > 0 {
		s.asyncTotalBudget = totalBudget
	}
}

// SetAsyncLogger overrides structured self-update lifecycle logging.
func (s *Service) SetAsyncLogger(fn func(format string, args ...any)) {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	s.asyncLogger = fn
}

func (s *Service) logAsync(format string, args ...any) {
	s.asyncMu.Lock()
	fn := s.asyncLogger
	s.asyncMu.Unlock()
	if fn != nil {
		fn(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (s *Service) asyncBudgets() (fenceTimeout, snapshotTimeout, totalBudget time.Duration) {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	fenceTimeout = s.asyncFenceTimeout
	if fenceTimeout <= 0 {
		fenceTimeout = DefaultAsyncFenceTimeout
	}
	snapshotTimeout = s.asyncSnapshotTimeout
	if snapshotTimeout <= 0 {
		snapshotTimeout = DefaultAsyncSnapshotTimeout
	}
	totalBudget = s.asyncTotalBudget
	if totalBudget <= 0 {
		totalBudget = DefaultAsyncTotalBudget
	}
	return fenceTimeout, snapshotTimeout, totalBudget
}

func (s *Service) ensureAsyncLifecycleLocked() context.Context {
	if s.asyncLifecycleCtx == nil {
		s.asyncLifecycleCtx, s.asyncLifecycleCancel = context.WithCancel(context.Background())
	}
	return s.asyncLifecycleCtx
}

// WithPostFreezeInitHook registers startup initialization work (SQLite
// migrations, bootstrap, and optional post-release derived maintenance) that
// must execute before unlocking writes if startup write freeze was engaged
// while Launcher was temporarily unreachable.
func (s *Service) WithPostFreezeInitHook(initFn func(context.Context) error, afterRelease ...func(context.Context)) *Service {
	if initFn == nil {
		s.postFreezeInitHook.Store(nil)
	} else {
		s.postFreezeInitHook.Store(&initFn)
	}
	if len(afterRelease) > 0 && afterRelease[0] != nil {
		fn := afterRelease[0]
		s.postFreezeAfterRelease.Store(&fn)
	} else {
		s.postFreezeAfterRelease.Store(nil)
	}
	return s
}

// WithActivationSettledHook observes terminal reconciliation, not the release request.
func (s *Service) WithActivationSettledHook(fn func()) {
	if fn != nil {
		s.activationSettled.Store(&fn)
	} else {
		s.activationSettled.Store(nil)
	}
}

func (s *Service) notifyActivationSettled() {
	if !middleware.IsProcessSelfUpdateHoldActive() {
		if fn := s.activationSettled.Swap(nil); fn != nil {
			(*fn)()
		}
	}
}

const defaultSelfUpdateAuthorityBudget = 15 * time.Second

func reserveSelfUpdateAuthority(ctx context.Context, budget time.Duration) (middleware.WriteAuthorityLease, error) {
	waitCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if lease, ok := middleware.AcquireSelfUpdateAuthority(waitCtx); ok {
		return lease, nil
	}
	return middleware.WriteAuthorityLease{}, &SelfUpdateError{
		Code: "slot_busy", Message: "database writes have not settled for the slot operation",
		HTTPStatus: http.StatusConflict, DefiniteRejection: true,
	}
}

func (s *Service) releaseLocalHoldWithPostFreeze(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if middleware.IsProcessStartupWriteFreezeActive() {
		// Clear only the startup write freeze first while keeping the process
		// TrialHold active so external HTTP/worker mutations stay fenced while
		// deferred migrations and bootstrap finish.
		middleware.ReleaseProcessStartupWriteFreeze()
		if hookPtr := s.postFreezeInitHook.Load(); hookPtr != nil && *hookPtr != nil {
			if err := (*hookPtr)(ctx); err != nil {
				middleware.EngageProcessStartupWriteFreeze()
				s.logAsync("[self-update] phase=recover result=post_freeze_init_failed err=%v", err)
				return false
			}
		}
	}
	middleware.ReleaseProcessTrialHold()
	if afterPtr := s.postFreezeAfterRelease.Load(); afterPtr != nil && *afterPtr != nil {
		(*afterPtr)(ctx)
	}
	return true
}

func (s *Service) expectedBackupsDir() string {
	s.asyncMu.Lock()
	statePath := strings.TrimSpace(s.activationStatePath)
	s.asyncMu.Unlock()
	if statePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(filepath.Clean(statePath))), "backups")
}

func (s *Service) nowUTC() time.Time {
	if fnPtr := s.nowFn.Load(); fnPtr != nil && *fnPtr != nil {
		return (*fnPtr)().UTC()
	}
	return time.Now().UTC()
}
func (s *Service) asyncCapabilities() []string {
	s.mu.Lock()
	hasLauncher := s.launcher != nil
	s.mu.Unlock()
	if !hasLauncher {
		return nil
	}
	return []string{AsyncActivationCapabilityV1}
}

func (s *Service) ensureAsyncStateLoadedLocked() (corruptJustDetected bool) {
	if s.asyncStateLoaded {
		return false
	}
	s.asyncStateLoaded = true
	path := strings.TrimSpace(s.activationStatePath)
	if path == "" {
		s.asyncState = persistedActivationState{SchemaVersion: activationStateSchemaVersion}
		return false
	}
	state, corrupt, err := readPersistedActivationState(path)
	if err != nil {
		s.asyncStateCorrupt = corrupt
		s.asyncState = persistedActivationState{SchemaVersion: activationStateSchemaVersion}
		return true
	}
	s.asyncStateCorrupt = false
	s.asyncState = state
	return false
}

func (s *Service) saveAsyncStateLocked() error {
	path := strings.TrimSpace(s.activationStatePath)
	if path == "" {
		return nil
	}
	if s.asyncStateCorrupt {
		return errors.New("refusing to overwrite corrupt activation state file")
	}
	s.pruneHistoryLocked(s.nowUTC())
	s.asyncState.SchemaVersion = activationStateSchemaVersion
	return writePersistedActivationStateAtomic(path, s.asyncState)
}

// pruneHistoryLocked enforces TTL and count bounds on terminal history records
// ONLY; active, unresolved handoff, and recovery_required records are NEVER
// evicted (M-2).
func (s *Service) pruneHistoryLocked(now time.Time) {
	if len(s.asyncState.History) == 0 {
		return
	}
	cutoff := now.Add(-DefaultAsyncHistoryRetention)
	var protected []persistedActivationRecord
	var terminal []persistedActivationRecord
	for _, rec := range s.asyncState.History {
		if !isTerminalActivationPhase(rec.Phase) {
			protected = append(protected, rec)
			continue
		}
		ts := rec.FinishedAt
		if ts == "" {
			ts = rec.UpdatedAt
		}
		if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil && parsed.Before(cutoff) {
			continue
		}
		terminal = append(terminal, rec)
	}
	if len(terminal) > DefaultAsyncHistoryLimit {
		terminal = terminal[len(terminal)-DefaultAsyncHistoryLimit:]
	}
	kept := make([]persistedActivationRecord, 0, len(protected)+len(terminal))
	kept = append(kept, protected...)
	kept = append(kept, terminal...)
	s.asyncState.History = kept
}

func (s *Service) moveActiveToHistoryLocked(rec persistedActivationRecord) {
	s.asyncState.Active = nil
	replaced := false
	for i := range s.asyncState.History {
		if s.asyncState.History[i].AttemptID == rec.AttemptID {
			s.asyncState.History[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		s.asyncState.History = append(s.asyncState.History, rec)
	}
	s.pruneHistoryLocked(s.nowUTC())
}

// reconcileStaleActiveIfIdle queries Launcher on demand when an active record
// exists on disk/memory but is NOT being driven by an in-process goroutine
// (for example after POST /internal/v1/trial/release committed a trial before
// any UI poll arrived).
func (s *Service) reconcileStaleActiveIfIdle(ctx context.Context) {
	s.asyncMu.Lock()
	_ = s.ensureAsyncStateLoadedLocked()
	shouldReconcile := !s.asyncStateCorrupt &&
		s.asyncState.Active != nil &&
		s.asyncRunningAttemptID == "" &&
		s.asyncFinalizingAttemptID == "" &&
		!isPreHandoffPhase(s.asyncState.Active.Phase)
	s.asyncMu.Unlock()
	if !shouldReconcile {
		return
	}
	launcher, currentVer, _, _, _, _, _, _, _ := s.slotSettings()
	if launcher == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reconcileCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	ls, err := launcher.Status(reconcileCtx)
	cancel()
	if err != nil {
		return
	}
	s.reconcileActiveWithLauncher(ls, currentVer, false)
}

// hasConflictingActivationError returns a conflict/corruption SelfUpdateError
// when another slot mutation (prepare, upload, delete, rollback, or sync
// activate) must not proceed concurrently with an active/unresolved async
// activation, an in-flight sync activation (M-3), or a corrupt state file.
func (s *Service) hasConflictingActivationError() error {
	s.reconcileStaleActiveIfIdle(context.Background())

	s.asyncMu.Lock()
	corruptDetected := s.ensureAsyncStateLoadedLocked()
	corrupt := s.asyncStateCorrupt
	rollbackAttempt := s.rollbackHoldAttemptID
	var active *persistedActivationRecord
	if s.asyncState.Active != nil {
		cp := *s.asyncState.Active
		active = &cp
	}
	s.asyncMu.Unlock()

	if corruptDetected {
		s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
	}
	if corrupt {
		return &SelfUpdateError{
			Code:              "activation_state_corrupt",
			Message:           "slot activation recovery state is unreadable; verify launcher status before modifying slots",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if active != nil {
		return &SelfUpdateError{
			Code:              "slot_busy",
			Message:           fmt.Sprintf("slot activation attempt %s (%s) is still active or awaiting confirmation", active.AttemptID, active.Phase),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if rollbackAttempt != "" {
		return &SelfUpdateError{
			Code:              "slot_busy",
			Message:           fmt.Sprintf("slot rollback attempt %s is still active or awaiting confirmation", rollbackAttempt),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if s.activating.Load() {
		return &SelfUpdateError{
			Code:              "slot_busy",
			Message:           "slot activation is already in progress",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	return nil
}

// RecoverPendingActivation loads the private Manager activation state file on
// startup BEFORE routes and background workers open writes, cleans up confirmed
// pre-handoff crashes, reconciles corrupt state against Launcher (M-5), and
// engages write protection while reconciling any post-intent handoff against
// Launcher.
func (s *Service) RecoverPendingActivation(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	s.asyncMu.Lock()
	if s.asyncClosing || ctx.Err() != nil {
		s.asyncMu.Unlock()
		return
	}
	s.asyncWG.Add(1)
	defer s.asyncWG.Done()
	corruptDetected := s.ensureAsyncStateLoadedLocked()
	corrupt := s.asyncStateCorrupt
	var activeCopy *persistedActivationRecord
	if s.asyncState.Active != nil {
		cp := *s.asyncState.Active
		activeCopy = &cp
	}
	runningID := s.asyncRunningAttemptID
	s.asyncMu.Unlock()

	if corruptDetected {
		s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
	}

	launcher, currentVer, _, _, _, _, _, _, _ := s.slotSettings()
	if runningID != "" {
		return
	}
	if activeCopy == nil && !corrupt && (s.activationSettled.Load() == nil || middleware.IsInitialEnvTrialHoldPending() || launcher == nil) {
		return
	}
	lease, err := reserveSelfUpdateAuthority(ctx, defaultSelfUpdateAuthorityBudget)
	if err != nil {
		return
	}
	settled := false
	defer func() {
		lease.Release()
		if settled {
			s.notifyActivationSettled()
		}
	}()

	// M-5: Corrupt/unreadable state file must still reconcile against Launcher
	// and fail closed unless Launcher reports an explicit terminal state.
	if corrupt {
		if launcher == nil {
			middleware.EngageProcessTrialHold()
			s.asyncMu.Lock()
			s.asyncLocalHold = true
			s.asyncMu.Unlock()
			return
		}
		reconcileCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ls, err := launcher.Status(reconcileCtx)
		cancel()
		if err != nil || !launcherActivationSettled(ls) {
			middleware.EngageProcessTrialHold()
			s.asyncMu.Lock()
			s.asyncLocalHold = true
			s.asyncMu.Unlock()
		} else if !middleware.IsInitialEnvTrialHoldPending() {
			// Launcher reports an explicit terminal state; run
			// any deferred post-freeze init and release any pre-engaged startup
			// hold while keeping asyncStateCorrupt=true so slot mutations remain
			// blocked until operator inspects the file.
			settled = s.releaseLocalHoldWithPostFreeze(ctx)
			if !settled {
				s.asyncMu.Lock()
				s.asyncLocalHold = true
				s.asyncMu.Unlock()
			}
		}
		return
	}

	if activeCopy == nil {
		s.asyncMu.Lock()
		holdOwned := s.asyncLocalHold || s.rollbackHoldAttemptID != "" || s.asyncClosing || s.asyncRunningAttemptID != ""
		s.asyncMu.Unlock()
		if holdOwned {
			return
		}
		reconcileCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ls, err := launcher.Status(reconcileCtx)
		cancel()
		if err == nil && launcherActivationSettled(ls) {
			s.asyncMu.Lock()
			stillClear := !s.asyncLocalHold && s.rollbackHoldAttemptID == "" && !s.asyncClosing && s.asyncRunningAttemptID == "" && s.asyncState.Active == nil
			s.asyncMu.Unlock()
			if stillClear && !middleware.IsInitialEnvTrialHoldPending() {
				settled = s.releaseLocalHoldWithPostFreeze(ctx)
			}
		} else {
			s.scheduleTrialSettleRetry()
		}
		return
	}
	active := *activeCopy

	// Case 1: Crash happened BEFORE Manager durably persisted `activating` intent.
	// Launcher was never called for this attempt, so it is provably safe to
	// clean up any unused snapshot directory and mark failed.
	if isPreHandoffPhase(active.Phase) {
		snapDir := active.SnapshotDir
		s.asyncMu.Lock()
		if s.asyncState.Active != nil && s.asyncState.Active.AttemptID == active.AttemptID {
			nowStr := s.nowUTC().Format(time.RFC3339Nano)
			rec := *s.asyncState.Active
			rec.Phase = ActivationPhaseFailed
			rec.Revision++
			rec.PhaseStartedAt = nowStr
			rec.UpdatedAt = nowStr
			rec.FinishedAt = nowStr
			rec.ErrorCode = "manager_restarted_before_handoff"
			rec.ErrorMessage = "manager restarted before handing off activation to launcher"
			rec.WriteHoldActive = false
			rec.SnapshotDir = ""
			s.moveActiveToHistoryLocked(rec)
			if saveErr := s.saveAsyncStateLocked(); saveErr != nil {
				// H-5: Do not silently swallow persistence failure.
				s.asyncStateCorrupt = true
			}
			active = rec
		}
		s.asyncMu.Unlock()
		cleanupOrphanSnapshotDir(snapDir, s.expectedBackupsDir())
		s.logAsync("[self-update] attempt=%s target=%s phase=%s result=recovered_pre_handoff code=%s", active.AttemptID, active.TargetVersion, active.Phase, active.ErrorCode)
		return
	}

	// Case 2: Post-intent (`activating`, `trial`, `unknown`, `recovery_required`).
	// Fail-closed: engage process write hold BEFORE opening routes/workers, then
	// reconcile against Launcher as sole switch authority.
	middleware.EngageProcessTrialHold()
	s.asyncMu.Lock()
	s.asyncLocalHold = true
	if s.asyncState.Active != nil && s.asyncState.Active.AttemptID == active.AttemptID {
		s.asyncState.Active.WriteHoldActive = true
	}
	s.asyncMu.Unlock()

	if launcher == nil {
		s.markRecoveredUnknown(active.AttemptID, "launcher_unavailable", "launcher control endpoint is unavailable during startup reconciliation")
		return
	}
	reconcileCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	ls, err := launcher.Status(reconcileCtx)
	cancel()
	if err != nil {
		s.markRecoveredUnknown(active.AttemptID, "launcher_unavailable", "launcher status could not be queried during startup reconciliation")
		return
	}
	settled = s.reconcileActiveWithLauncher(ls, currentVer, true)
}

// Protected or unrecognized states may have no active ID and may already
// carry outcome metadata. Only the explicit terminal states can open writes.
func launcherActivationSettled(ls LauncherSlotStatus) bool {
	return strings.TrimSpace(ls.ActiveAttemptID) == "" && (ls.State == "none" || ls.State == "committed" || ls.State == "rolled_back")
}

func (s *Service) markRecoveredUnknown(attemptID, errCode, errMsg string) {
	// H-1: Never invoke logAsync while holding s.asyncMu (non-reentrant lock).
	var logAttempt, logTarget, logPhase, logCode string
	s.asyncMu.Lock()
	if s.asyncState.Active != nil && s.asyncState.Active.AttemptID == attemptID {
		nowStr := s.nowUTC().Format(time.RFC3339Nano)
		rec := *s.asyncState.Active
		if rec.Phase != ActivationPhaseUnknown && rec.Phase != ActivationPhaseRecoveryRequired {
			rec.Phase = ActivationPhaseUnknown
			rec.PhaseStartedAt = nowStr
		}
		rec.Revision++
		rec.UpdatedAt = nowStr
		rec.ErrorCode = errCode
		rec.ErrorMessage = errMsg
		rec.WriteHoldActive = true
		s.asyncState.Active = &rec
		if saveErr := s.saveAsyncStateLocked(); saveErr != nil {
			s.asyncStateCorrupt = true
		}
		logAttempt = rec.AttemptID
		logTarget = rec.TargetVersion
		logPhase = rec.Phase
		logCode = rec.ErrorCode
	}
	s.asyncMu.Unlock()
	if logAttempt != "" {
		s.logAsync("[self-update] attempt=%s target=%s phase=%s result=unresolved code=%s", logAttempt, logTarget, logPhase, logCode)
	}
}

// StopAndWait stops accepting new async activations, cancels any pre-handoff
// background work, and waits boundedly for it to drain before Manager closes
// SQLite. Post-handoff work (`activating` sent to Launcher) is never canceled
// and never releases the write hold.
func (s *Service) StopAndWait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.asyncMu.Lock()
	s.asyncClosing = true
	cancel := s.asyncLifecycleCancel
	s.asyncMu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.asyncWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// StatusWithAttempt returns the current update status plus self-update status
// projected for an optional queried attempt_id.
func (s *Service) StatusWithAttempt(ctx context.Context, attemptID string) (Status, error) {
	trimmedAttempt, err := validateOptionalSlotAttemptID(attemptID)
	if err != nil {
		return Status{}, err
	}
	s.mu.Lock()
	if err := s.load(ctx); err != nil {
		s.mu.Unlock()
		return Status{}, err
	}
	out := s.snapshot()
	s.mu.Unlock()
	return s.attachSelfUpdateStatusWithAttempt(ctx, out, trimmedAttempt), nil
}

// ActivateSlotWithOptions handles both legacy synchronous activation
// (`activationMode == ""`) and explicit async activation (`activationMode == "async_v1"`).
func (s *Service) ActivateSlotWithOptions(ctx context.Context, version, attemptID, activationMode string) (SlotActionAccepted, error) {
	mode := strings.TrimSpace(activationMode)
	switch mode {
	case "":
		return s.ActivateSlot(ctx, version, attemptID)
	case ActivationModeAsyncV1:
		return s.activateSlotAsync(ctx, version, attemptID)
	default:
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "invalid_request",
			Message:           "activation_mode must be empty or async_v1",
			HTTPStatus:        http.StatusBadRequest,
			DefiniteRejection: true,
		}
	}
}

func (s *Service) activateSlotAsync(ctx context.Context, version, optionalAttemptID string) (SlotActionAccepted, error) {
	launcher, currentVer, _, _, schemaGen, fenceFn, preSnapFn, _, _ := s.slotSettings()
	if launcher == nil {
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "self_update_unsupported",
			Message:           "self-update launcher is not configured",
			HTTPStatus:        http.StatusServiceUnavailable,
			DefiniteRejection: true,
		}
	}
	targetVersion, err := validateCanonicalTag(version)
	if err != nil {
		return SlotActionAccepted{}, err
	}
	clientAttemptID, err := validateOptionalSlotAttemptID(optionalAttemptID)
	if err != nil {
		return SlotActionAccepted{}, err
	}

	s.reconcileStaleActiveIfIdle(ctx)

	s.asyncMu.Lock()
	corruptDetected := s.ensureAsyncStateLoadedLocked()
	if s.asyncClosing {
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "service_shutting_down",
			Message:           "manager is shutting down and cannot accept new slot activations",
			HTTPStatus:        http.StatusServiceUnavailable,
			DefiniteRejection: true,
		}
	}
	if s.asyncStateCorrupt {
		s.asyncMu.Unlock()
		if corruptDetected {
			s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
		}
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "activation_state_corrupt",
			Message:           "slot activation recovery state is unreadable; verify launcher status before activating",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if s.rollbackHoldAttemptID != "" {
		rollbackAttempt := s.rollbackHoldAttemptID
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_busy",
			Message:           fmt.Sprintf("slot rollback attempt %s is still active or awaiting confirmation", rollbackAttempt),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if s.asyncState.Active != nil {
		active := *s.asyncState.Active
		finalizing := s.asyncFinalizingAttemptID == active.AttemptID
		s.asyncMu.Unlock()
		if finalizing {
			return SlotActionAccepted{}, &SelfUpdateError{
				Code:              "slot_conflict",
				Message:           fmt.Sprintf("attempt_id %s is finalizing a terminal failure", active.AttemptID),
				HTTPStatus:        http.StatusConflict,
				DefiniteRejection: true,
			}
		}
		if clientAttemptID != "" && active.AttemptID == clientAttemptID {
			if active.TargetVersion != targetVersion {
				return SlotActionAccepted{}, &SelfUpdateError{
					Code:              "slot_conflict",
					Message:           fmt.Sprintf("attempt_id %s is already bound to target version %s", clientAttemptID, active.TargetVersion),
					HTTPStatus:        http.StatusConflict,
					DefiniteRejection: true,
				}
			}
			if active.Phase == ActivationPhaseRecoveryRequired {
				return SlotActionAccepted{}, &SelfUpdateError{
					Code:              "recovery_required",
					Message:           "slot activation requires operator recovery before retrying",
					HTTPStatus:        http.StatusConflict,
					DefiniteRejection: true,
				}
			}
			if active.Phase == ActivationPhaseUnknown {
				return SlotActionAccepted{}, &SelfUpdateError{
					Code:              "handoff_outcome_unverified",
					Message:           "slot activation handoff outcome is unverified; refresh launcher status before retrying",
					HTTPStatus:        http.StatusConflict,
					DefiniteRejection: true,
				}
			}
			op := active.toOperation()
			return SlotActionAccepted{
				Accepted:            true,
				TargetVersion:       active.TargetVersion,
				TrialTimeoutSeconds: 60,
				AttemptID:           active.AttemptID,
				ActivationMode:      ActivationModeAsyncV1,
				Phase:               active.Phase,
				Operation:           op,
			}, nil
		}
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_busy",
			Message:           "slot activation is already in progress",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if clientAttemptID != "" {
		for _, hist := range s.asyncState.History {
			if hist.AttemptID == clientAttemptID {
				s.asyncMu.Unlock()
				return SlotActionAccepted{}, &SelfUpdateError{
					Code:              "slot_conflict",
					Message:           fmt.Sprintf("attempt_id %s has already reached terminal state %s", clientAttemptID, hist.Phase),
					HTTPStatus:        http.StatusConflict,
					DefiniteRejection: true,
				}
			}
		}
	}
	if !s.activating.CompareAndSwap(false, true) {
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_busy",
			Message:           "slot activation is already in progress",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	s.asyncMu.Unlock()

	releaseActivatingOnErr := true
	defer func() {
		if releaseActivatingOnErr {
			s.activating.Store(false)
		}
	}()

	ls, err := launcher.Status(ctx)
	if err != nil {
		return SlotActionAccepted{}, err
	}
	if !ls.Supported {
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "self_update_unsupported",
			Message:           "self-update launcher reports unsupported mode",
			HTTPStatus:        http.StatusServiceUnavailable,
			DefiniteRejection: true,
		}
	}
	if ls.State == "trial" || ls.State == "recovery_required" || strings.TrimSpace(ls.ActiveAttemptID) != "" {
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_busy",
			Message:           fmt.Sprintf("launcher is currently in %s state", ls.State),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if !slices.Contains(ls.StagedSlots, targetVersion) {
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_not_staged",
			Message:           fmt.Sprintf("slot %s is not staged", targetVersion),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	runningVer := strings.TrimSpace(ls.RunningVersion)
	if runningVer == "" {
		runningVer = strings.TrimSpace(currentVer)
	}
	if CompareSemVer(targetVersion, runningVer) <= 0 {
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "version_conflict",
			Message:           fmt.Sprintf("target slot %s must be newer than running version %s", targetVersion, runningVer),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}

	attemptID := clientAttemptID
	if attemptID == "" {
		attemptID, err = generateSlotAttemptID()
		if err != nil {
			return SlotActionAccepted{}, &SelfUpdateError{
				Code:              "internal_error",
				Message:           "failed to generate slot activation attempt id",
				HTTPStatus:        http.StatusInternalServerError,
				DefiniteRejection: true,
			}
		}
	}

	colInfo := s.readCollectorInfo()
	collectorRisk := evaluateCollectorRisk(colInfo, 0)

	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	rec := persistedActivationRecord{
		AttemptID:               attemptID,
		SourceVersion:           runningVer,
		TargetVersion:           targetVersion,
		Phase:                   ActivationPhaseAccepted,
		Revision:                1,
		StartedAt:               nowStr,
		PhaseStartedAt:          nowStr,
		UpdatedAt:               nowStr,
		CollectorMode:           colInfo.Mode,
		CollectorRetentionMS:    colInfo.RetentionMS,
		CollectorRetentionKnown: colInfo.RetentionKnown,
		CollectorRisk:           collectorRisk,
		WriteHoldActive:         false,
	}

	s.asyncMu.Lock()
	if s.asyncClosing {
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "service_shutting_down",
			Message:           "manager is shutting down and cannot accept new slot activations",
			HTTPStatus:        http.StatusServiceUnavailable,
			DefiniteRejection: true,
		}
	}
	if s.asyncState.Active != nil {
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "slot_busy",
			Message:           "slot activation is already in progress",
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	s.asyncState.Active = &rec
	if persistErr := s.saveAsyncStateLocked(); persistErr != nil {
		s.asyncState.Active = nil
		s.asyncMu.Unlock()
		return SlotActionAccepted{}, &SelfUpdateError{
			Code:              "activation_state_persist_failed",
			Message:           "failed to durably register slot activation attempt",
			HTTPStatus:        http.StatusInternalServerError,
			DefiniteRejection: true,
		}
	}
	lifecycleCtx := s.ensureAsyncLifecycleLocked()
	s.asyncRunningAttemptID = attemptID
	s.asyncWG.Add(1)
	s.asyncMu.Unlock()

	releaseActivatingOnErr = false
	s.logAsync("[self-update] attempt=%s target=%s phase=%s result=accepted", attemptID, targetVersion, ActivationPhaseAccepted)

	s.mu.Lock()
	snapWithProgressFn := s.preSlotSnapshotWithProgress
	s.mu.Unlock()

	go func() {
		defer s.asyncWG.Done()
		s.runAsyncActivation(lifecycleCtx, attemptID, targetVersion, currentVer, schemaGen, launcher, fenceFn, preSnapFn, snapWithProgressFn)
	}()

	return SlotActionAccepted{
		Accepted:            true,
		TargetVersion:       targetVersion,
		TrialTimeoutSeconds: 60,
		AttemptID:           attemptID,
		ActivationMode:      ActivationModeAsyncV1,
		Phase:               ActivationPhaseAccepted,
		Operation:           rec.toOperation(),
	}, nil
}

func (s *Service) readCollectorInfo() CollectorActivationInfo {
	s.mu.Lock()
	fn := s.collectorInfo
	s.mu.Unlock()
	if fn == nil {
		return CollectorActivationInfo{}
	}
	return fn()
}

func evaluateCollectorRisk(info CollectorActivationInfo, elapsedMS int64) string {
	if !info.Running && info.Mode == "" && !info.RetentionKnown {
		return ""
	}
	if !info.RetentionKnown || info.RetentionMS <= 0 {
		return "unknown"
	}
	if elapsedMS > 0 && elapsedMS >= info.RetentionMS {
		return "may_exceed_retention"
	}
	return "low"
}

func stageContextWithCap(parent context.Context, stageLimit time.Duration, totalDeadline time.Time) (context.Context, context.CancelFunc) {
	now := time.Now()
	target := now.Add(stageLimit)
	if !totalDeadline.IsZero() && totalDeadline.Before(target) {
		target = totalDeadline
	}
	return context.WithDeadline(parent, target)
}

func (s *Service) updateActivePhase(attemptID, phase string, mutate func(*persistedActivationRecord)) error {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if s.asyncState.Active == nil || s.asyncState.Active.AttemptID != attemptID {
		return errors.New("active activation record missing")
	}
	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	prev := s.asyncState.Active
	rec := *prev
	if phase != "" && rec.Phase != phase {
		rec.Phase = phase
		rec.PhaseStartedAt = nowStr
	}
	rec.Revision++
	rec.UpdatedAt = nowStr
	if mutate != nil {
		mutate(&rec)
	}
	s.asyncState.Active = &rec
	if err := s.saveAsyncStateLocked(); err != nil {
		s.asyncState.Active = prev
		return err
	}
	return nil
}

// finishActiveFailed durably persists the terminal `failed` record to disk
// FIRST (H-5), then cleans up any orphan snapshot, releases the write fence,
// and clears `s.activating`, and ONLY THEN publishes the terminal `failed`
// transition to in-memory state so callers observing `failed` (`write_hold_active=false`)
// can immediately retry without racing against fence release or cleanup.
// If `activating` intent was already written to disk and persisting the failed
// state fails, it fails closed (keeping write hold, snapshot, and exclusivity).
func (s *Service) finishActiveFailed(attemptID, targetVersion, errCode, errMsg string, releaseFence func(), cleanupSnapshot string, postIntent bool) {
	var nextState persistedActivationState
	var hasNext bool
	var saveErr error

	s.asyncMu.Lock()
	if s.asyncState.Active != nil && s.asyncState.Active.AttemptID == attemptID {
		nowStr := s.nowUTC().Format(time.RFC3339Nano)
		rec := *s.asyncState.Active
		prevActive := rec
		rec.Phase = ActivationPhaseFailed
		rec.Revision++
		rec.PhaseStartedAt = nowStr
		rec.UpdatedAt = nowStr
		rec.FinishedAt = nowStr
		rec.ErrorCode = errCode
		rec.ErrorMessage = errMsg
		rec.WriteHoldActive = false
		rec.SnapshotDir = ""

		// Build and persist candidate next state BEFORE touching fence/memory.
		origState := s.asyncState
		origHist := append([]persistedActivationRecord(nil), s.asyncState.History...)
		s.moveActiveToHistoryLocked(rec)
		saveErr = s.saveAsyncStateLocked()
		if saveErr == nil {
			nextState = s.asyncState
			hasNext = true
			// Restore in-memory state briefly until cleanup & fence release complete,
			// while marking this attempt finalizing so concurrent retries cannot receive 202.
			s.asyncState = origState
			s.asyncState.History = origHist
			s.asyncFinalizingAttemptID = attemptID
		} else {
			s.asyncState = origState
			s.asyncState.History = origHist
			s.asyncStateCorrupt = true
			if postIntent {
				prevActive.Phase = ActivationPhaseUnknown
				prevActive.Revision = rec.Revision
				prevActive.UpdatedAt = nowStr
				prevActive.ErrorCode = "activation_state_persist_failed"
				prevActive.ErrorMessage = "failed to persist post-intent failure state; keeping write hold active"
				prevActive.WriteHoldActive = true
				s.asyncState.Active = &prevActive
				if s.asyncRunningAttemptID == attemptID {
					s.asyncRunningAttemptID = ""
				}
			} else {
				// Pre-handoff: disk never recorded `activating`, so release hold
				// while keeping asyncStateCorrupt=true so future slot mutations fail closed.
				s.asyncState.Active = nil
				s.asyncState.History = append(s.asyncState.History, rec)
				s.asyncLocalHold = false
				if s.asyncRunningAttemptID == attemptID {
					s.asyncRunningAttemptID = ""
				}
			}
		}
	} else {
		if s.asyncRunningAttemptID == attemptID {
			s.asyncRunningAttemptID = ""
		}
		s.asyncLocalHold = false
	}
	s.asyncMu.Unlock()

	if saveErr != nil && postIntent {
		s.logAsync("[self-update] attempt=%s target=%s phase=%s result=persist_failed_fail_closed code=activation_state_persist_failed", attemptID, targetVersion, ActivationPhaseUnknown)
		return
	}

	cleanupOrphanSnapshotDir(cleanupSnapshot, s.expectedBackupsDir())
	if releaseFence != nil {
		releaseFence()
	}
	s.activating.Store(false)

	if hasNext {
		s.asyncMu.Lock()
		s.asyncState = nextState
		s.asyncLocalHold = false
		if s.asyncRunningAttemptID == attemptID {
			s.asyncRunningAttemptID = ""
		}
		if s.asyncFinalizingAttemptID == attemptID {
			s.asyncFinalizingAttemptID = ""
		}
		s.asyncMu.Unlock()
	}
	s.logAsync("[self-update] attempt=%s target=%s phase=%s result=failed code=%s", attemptID, targetVersion, ActivationPhaseFailed, errCode)
}

func (s *Service) runAsyncActivation(
	lifecycleCtx context.Context,
	attemptID, targetVersion, currentVer string,
	schemaGen int,
	launcher *LauncherClient,
	fenceFn PreActivateFenceFunc,
	preSnapFn PreSlotSnapshotFunc,
	preSnapProgressFn PreSlotSnapshotWithProgressFunc,
) {
	fenceTimeout, snapshotTimeout, totalBudget := s.asyncBudgets()
	taskStart := time.Now()
	totalDeadline := taskStart.Add(totalBudget)

	// Task context is derived ONLY from Manager's lifecycle context (never from
	// the HTTP request context) so it carries NO trialHoldTrackedMutationKey
	// (H1: WaitOtherInflightMutations waits for ALL in-flight HTTP & background
	// mutations, including the POST /slot/activate handler if still returning).
	taskCtx, cancelTask := context.WithDeadline(lifecycleCtx, totalDeadline)
	defer cancelTask()

	var releaseFence func()
	var snapshotDir string
	lease, err := reserveSelfUpdateAuthority(taskCtx, fenceTimeout)
	if err != nil {
		s.finishActiveFailed(attemptID, targetVersion, "slot_busy", "database writes have not settled for the slot operation", nil, "", false)
		return
	}
	defer lease.Release()

	// Stage 1: Quiesce writes and collector.
	if err := s.updateActivePhase(attemptID, ActivationPhaseQuiescing, nil); err != nil {
		s.finishActiveFailed(attemptID, targetVersion, "activation_state_persist_failed", "failed to persist quiescing state", nil, "", false)
		return
	}
	fenceStart := time.Now()
	if fenceFn != nil {
		fenceCtx, cancelFence := stageContextWithCap(taskCtx, fenceTimeout, totalDeadline)
		var fenceErr error
		releaseFence, fenceErr = fenceFn(fenceCtx)
		cancelFence()
		if fenceErr != nil {
			code := "slot_busy"
			if lifecycleCtx.Err() != nil {
				code = "manager_restarted_before_handoff"
			} else if errors.Is(fenceErr, context.DeadlineExceeded) && time.Now().After(totalDeadline) {
				code = "activation_budget_exceeded"
			}
			s.finishActiveFailed(attemptID, targetVersion, code, fmt.Sprintf("failed to quiesce in-flight writes before slot snapshot: %v", fenceErr), nil, "", false)
			return
		}
		s.asyncMu.Lock()
		s.asyncLocalHold = true
		s.asyncMu.Unlock()
	}
	fenceDurMS := time.Since(fenceStart).Milliseconds()
	_ = s.updateActivePhase(attemptID, ActivationPhaseQuiescing, func(rec *persistedActivationRecord) {
		rec.FenceDurationMS = fenceDurMS
		rec.WriteHoldActive = releaseFence != nil
	})
	s.logAsync("[self-update] attempt=%s target=%s phase=%s result=ok duration_ms=%d", attemptID, targetVersion, ActivationPhaseQuiescing, fenceDurMS)

	// Re-verify target slot is still staged before investing in full DB snapshot.
	if err := s.reverifyTargetStaged(taskCtx, launcher, targetVersion, currentVer, totalDeadline); err != nil {
		code, msg := selfUpdateErrCodeAndMsg(err, "slot_conflict")
		if lifecycleCtx.Err() != nil {
			code = "manager_restarted_before_handoff"
			msg = "manager stopped before starting pre-slot snapshot"
		} else if errors.Is(taskCtx.Err(), context.DeadlineExceeded) || (!totalDeadline.IsZero() && s.nowUTC().After(totalDeadline)) {
			code = "activation_budget_exceeded"
			msg = "slot activation exceeded total execution budget"
		}
		s.finishActiveFailed(attemptID, targetVersion, code, msg, releaseFence, "", false)
		return
	}
	// Stage 2: Online SQLite snapshot + verification.
	if err := s.updateActivePhase(attemptID, ActivationPhaseSnapshotting, nil); err != nil {
		s.finishActiveFailed(attemptID, targetVersion, "activation_state_persist_failed", "failed to persist snapshotting state", releaseFence, "", false)
		return
	}
	snapStart := time.Now()
	if preSnapProgressFn != nil || preSnapFn != nil {
		snapCtx, cancelSnap := stageContextWithCap(taskCtx, snapshotTimeout, totalDeadline)
		var snapGen int
		var snapErr error
		if preSnapProgressFn != nil {
			snapshotDir, snapGen, snapErr = preSnapProgressFn(snapCtx, targetVersion, func(phase string) {
				if phase == ActivationPhaseVerifyingSnapshot {
					_ = s.updateActivePhase(attemptID, ActivationPhaseVerifyingSnapshot, nil)
					s.logAsync("[self-update] attempt=%s target=%s phase=%s result=started", attemptID, targetVersion, ActivationPhaseVerifyingSnapshot)
				}
			})
		} else {
			snapshotDir, snapGen, snapErr = preSnapFn(snapCtx, targetVersion)
		}
		cancelSnap()
		if snapErr != nil || strings.TrimSpace(snapshotDir) == "" {
			code := "snapshot_failed"
			msg := "failed to create pre-slot database snapshot"
			if snapErr != nil {
				msg = snapErr.Error()
			}
			if lifecycleCtx.Err() != nil {
				code = "manager_restarted_before_handoff"
				msg = "manager stopped before completing pre-slot snapshot"
			} else if errors.Is(snapErr, context.DeadlineExceeded) {
				code = "activation_budget_exceeded"
			}
			// L-2: Pass snapshotDir so any partially returned directory is cleaned.
			s.finishActiveFailed(attemptID, targetVersion, code, msg, releaseFence, snapshotDir, false)
			return
		}
		if snapGen >= 1 {
			schemaGen = snapGen
		}
	}
	snapDurMS := time.Since(snapStart).Milliseconds()
	colInfo := s.readCollectorInfo()
	colRisk := evaluateCollectorRisk(colInfo, fenceDurMS+snapDurMS)
	_ = s.updateActivePhase(attemptID, ActivationPhaseVerifyingSnapshot, func(rec *persistedActivationRecord) {
		rec.SnapshotDurationMS = snapDurMS
		rec.CollectorRisk = colRisk
	})
	s.logAsync("[self-update] attempt=%s target=%s phase=snapshot_ready result=ok duration_ms=%d collector_risk=%s", attemptID, targetVersion, snapDurMS, colRisk)

	// Final pre-handoff checks: if shutting down or staged slot changed, abort cleanly
	// BEFORE writing handoff intent or contacting Launcher.
	if lifecycleCtx.Err() != nil {
		s.finishActiveFailed(attemptID, targetVersion, "manager_restarted_before_handoff", "manager stopped before handing off activation to launcher", releaseFence, snapshotDir, false)
		return
	}
	if err := s.reverifyTargetStaged(taskCtx, launcher, targetVersion, currentVer, totalDeadline); err != nil {
		code, msg := selfUpdateErrCodeAndMsg(err, "slot_conflict")
		if lifecycleCtx.Err() != nil {
			code = "manager_restarted_before_handoff"
			msg = "manager stopped before handing off activation to launcher"
		} else if errors.Is(taskCtx.Err(), context.DeadlineExceeded) || (!totalDeadline.IsZero() && s.nowUTC().After(totalDeadline)) {
			code = "activation_budget_exceeded"
			msg = "slot activation exceeded total execution budget"
		}
		s.finishActiveFailed(attemptID, targetVersion, code, msg, releaseFence, snapshotDir, false)
		return
	}

	// Stage 3: Durably persist handoff intent (`activating`) BEFORE sending HTTP
	// request to Launcher (H2). If persistence fails, never send handoff.
	if err := s.updateActivePhase(attemptID, ActivationPhaseActivating, func(rec *persistedActivationRecord) {
		rec.SnapshotDir = strings.TrimSpace(snapshotDir)
		rec.HandoffConfirmed = false
		rec.WriteHoldActive = releaseFence != nil || middleware.IsProcessSelfUpdateHoldActive()
	}); err != nil {
		s.finishActiveFailed(attemptID, targetVersion, "activation_state_persist_failed", "failed to persist activation handoff intent", releaseFence, snapshotDir, false)
		return
	}
	s.logAsync("[self-update] attempt=%s target=%s phase=%s result=handoff_started", attemptID, targetVersion, ActivationPhaseActivating)

	// Once handoff starts, do NOT cancel on Manager shutdown — Launcher may already
	// have accepted and begun stopping Manager.
	actCtx, cancelAct := context.WithTimeout(context.Background(), s.slotActivateTimeout())
	accepted, actErr := launcher.Activate(actCtx, LauncherActivateRequest{
		TargetVersion:            targetVersion,
		SnapshotDir:              strings.TrimSpace(snapshotDir),
		PreviousSchemaGeneration: schemaGen,
		AttemptID:                attemptID,
	})
	cancelAct()

	if actErr == nil && accepted.Accepted {
		if persistErr := s.updateActivePhase(attemptID, ActivationPhaseActivating, func(rec *persistedActivationRecord) {
			rec.HandoffConfirmed = true
			rec.WriteHoldActive = true
		}); persistErr != nil {
			s.asyncMu.Lock()
			s.asyncStateCorrupt = true
			s.asyncMu.Unlock()
			s.logAsync("[self-update] attempt=%s target=%s phase=%s result=state_persist_failed err=%v", attemptID, targetVersion, ActivationPhaseActivating, persistErr)
		}
		s.asyncMu.Lock()
		if s.asyncRunningAttemptID == attemptID {
			s.asyncRunningAttemptID = ""
		}
		s.asyncMu.Unlock()
		s.logAsync("[self-update] attempt=%s target=%s phase=%s result=handoff_confirmed", attemptID, targetVersion, ActivationPhaseActivating)
		return
	}

	if actErr != nil {
		var suErr *SelfUpdateError
		if errors.As(actErr, &suErr) && suErr != nil && suErr.DefiniteRejection {
			s.finishActiveFailed(attemptID, targetVersion, suErr.Code, suErr.Message, releaseFence, snapshotDir, true)
			return
		}
	}

	// Uncertain handoff outcome: arbitrate with active Launcher via AbortAttempt.
	abortCtx, cancelAbort := context.WithTimeout(context.Background(), DefaultAsyncAbortTimeout)
	abortRes, abortErr := launcher.AbortAttempt(abortCtx, attemptID)
	cancelAbort()
	if abortErr == nil && strings.TrimSpace(abortRes.AttemptID) == attemptID {
		switch strings.TrimSpace(abortRes.Outcome) {
		case LauncherAbortOutcomeAccepted:
			if persistErr := s.updateActivePhase(attemptID, ActivationPhaseActivating, func(rec *persistedActivationRecord) {
				rec.HandoffConfirmed = true
				rec.WriteHoldActive = true
			}); persistErr != nil {
				s.asyncMu.Lock()
				s.asyncStateCorrupt = true
				s.asyncMu.Unlock()
				s.logAsync("[self-update] attempt=%s target=%s phase=%s result=state_persist_failed err=%v", attemptID, targetVersion, ActivationPhaseActivating, persistErr)
			}
			s.asyncMu.Lock()
			if s.asyncRunningAttemptID == attemptID {
				s.asyncRunningAttemptID = ""
			}
			s.asyncMu.Unlock()
			s.logAsync("[self-update] attempt=%s target=%s phase=%s result=handoff_confirmed_via_abort", attemptID, targetVersion, ActivationPhaseActivating)
			return
		case LauncherAbortOutcomeAborted:
			code, msg := selfUpdateErrCodeAndMsg(actErr, "launcher_unavailable")
			s.finishActiveFailed(attemptID, targetVersion, code, msg, releaseFence, snapshotDir, true)
			return
		}
	}

	// Still unknown: fail closed! Keep write hold engaged, NEVER delete snapshot,
	// keep s.activating set to block conflicting slot mutations.
	if persistErr := s.updateActivePhase(attemptID, ActivationPhaseUnknown, func(rec *persistedActivationRecord) {
		rec.ErrorCode = "launcher_unavailable"
		rec.ErrorMessage = "launcher activation outcome could not be confirmed after dropped response"
		rec.WriteHoldActive = true
	}); persistErr != nil {
		s.asyncMu.Lock()
		s.asyncStateCorrupt = true
		s.asyncMu.Unlock()
		s.logAsync("[self-update] attempt=%s target=%s phase=%s result=state_persist_failed err=%v", attemptID, targetVersion, ActivationPhaseUnknown, persistErr)
	}
	s.asyncMu.Lock()
	if s.asyncRunningAttemptID == attemptID {
		s.asyncRunningAttemptID = ""
	}
	s.asyncMu.Unlock()
	s.logAsync("[self-update] attempt=%s target=%s phase=%s result=unresolved code=launcher_unavailable", attemptID, targetVersion, ActivationPhaseUnknown)
}

func (s *Service) reverifyTargetStaged(ctx context.Context, launcher *LauncherClient, targetVersion, currentVer string, totalDeadline time.Time) error {
	checkCtx, cancel := stageContextWithCap(ctx, 10*time.Second, totalDeadline)
	defer cancel()
	ls, err := launcher.Status(checkCtx)
	if err != nil {
		return err
	}
	if !ls.Supported {
		return &SelfUpdateError{
			Code:              "self_update_unsupported",
			Message:           "self-update launcher reports unsupported mode before handoff",
			HTTPStatus:        http.StatusServiceUnavailable,
			DefiniteRejection: true,
		}
	}
	if ls.State == "trial" || ls.State == "recovery_required" || strings.TrimSpace(ls.ActiveAttemptID) != "" {
		return &SelfUpdateError{
			Code:              "slot_busy",
			Message:           fmt.Sprintf("launcher entered %s state before activation handoff", ls.State),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	if !slices.Contains(ls.StagedSlots, targetVersion) {
		return &SelfUpdateError{
			Code:              "slot_not_staged",
			Message:           fmt.Sprintf("slot %s is no longer staged before handoff", targetVersion),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	runningVer := strings.TrimSpace(ls.RunningVersion)
	if runningVer == "" {
		runningVer = strings.TrimSpace(currentVer)
	}
	if CompareSemVer(targetVersion, runningVer) <= 0 {
		return &SelfUpdateError{
			Code:              "version_conflict",
			Message:           fmt.Sprintf("target slot %s is no longer newer than running version %s", targetVersion, runningVer),
			HTTPStatus:        http.StatusConflict,
			DefiniteRejection: true,
		}
	}
	return nil
}

func selfUpdateErrCodeAndMsg(err error, fallbackCode string) (string, string) {
	if err == nil {
		return fallbackCode, fallbackCode
	}
	var suErr *SelfUpdateError
	if errors.As(err, &suErr) && suErr != nil {
		code := strings.TrimSpace(suErr.Code)
		if code == "" {
			code = fallbackCode
		}
		msg := strings.TrimSpace(suErr.Message)
		if msg == "" {
			msg = code
		}
		return code, msg
	}
	return fallbackCode, err.Error()
}

// reconcileActiveWithLauncher reconciles any Manager active/unresolved record
// against authoritative Launcher status. It never interferes with an in-process
// runAsyncActivation goroutine (H-3), verifies running_version matches target
// on committed and differs from target on rolled_back (H-4), and distinguishes
// Launcher's in-memory pendingSwitch (`state=="trial"` while still on old
// version) from actual new target trial (`running_version == target_version`).
func (s *Service) scheduleRollbackHoldReconcile(attemptID string) {
	if s == nil || strings.TrimSpace(attemptID) == "" {
		return
	}
	s.asyncMu.Lock()
	if s.asyncClosing || s.rollbackHoldAttemptID != attemptID {
		s.asyncMu.Unlock()
		return
	}
	lifecycleCtx := s.ensureAsyncLifecycleLocked()
	s.asyncWG.Add(1)
	s.asyncMu.Unlock()
	go func() {
		defer s.asyncWG.Done()
		backoff := time.Second
		confirmedAborted := false
		for {
			timer := time.NewTimer(backoff)
			select {
			case <-lifecycleCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			s.asyncMu.Lock()
			stillPending := !s.asyncClosing && s.rollbackHoldAttemptID == attemptID
			s.asyncMu.Unlock()
			if !stillPending {
				return
			}
			if !confirmedAborted {
				launcher, _, _, _, _, _, _, _, _ := s.slotSettings()
				if launcher == nil {
					return
				}
				probeCtx, cancel := context.WithTimeout(lifecycleCtx, 5*time.Second)
				abortRes, abortErr := launcher.AbortAttempt(probeCtx, attemptID)
				cancel()
				if abortErr == nil && strings.TrimSpace(abortRes.AttemptID) == attemptID {
					switch strings.TrimSpace(abortRes.Outcome) {
					case LauncherAbortOutcomeAborted:
						confirmedAborted = true
					case LauncherAbortOutcomeAccepted:
						return
					}
				}
			}
			if confirmedAborted {
				lease, err := reserveSelfUpdateAuthority(lifecycleCtx, defaultSelfUpdateAuthorityBudget)
				if err != nil {
					if lifecycleCtx.Err() != nil {
						return
					}
				} else {
					s.asyncMu.Lock()
					if s.rollbackHoldAttemptID == attemptID {
						s.rollbackHoldAttemptID = ""
						s.asyncLocalHold = false
					}
					stillHeld := s.asyncLocalHold || s.rollbackHoldAttemptID != ""
					s.asyncMu.Unlock()
					if !stillHeld && !middleware.IsInitialEnvTrialHoldPending() {
						middleware.ReleaseProcessTrialHold()
					}
					lease.Release()
					return
				}
			}
			if backoff < 5*time.Second {
				backoff = min(backoff*2, 5*time.Second)
			}
		}
	}()
}

func (s *Service) scheduleTrialSettleRetry() {
	if s == nil || s.activationSettled.Load() == nil || !s.trialSettleRetryActive.CompareAndSwap(false, true) {
		return
	}
	s.asyncMu.Lock()
	if s.asyncClosing {
		s.asyncMu.Unlock()
		s.trialSettleRetryActive.Store(false)
		return
	}
	lifecycleCtx := s.ensureAsyncLifecycleLocked()
	s.asyncWG.Add(1)
	s.asyncMu.Unlock()
	go func() {
		defer s.asyncWG.Done()
		defer s.trialSettleRetryActive.Store(false)
		backoff := time.Second
		for {
			timer := time.NewTimer(backoff)
			select {
			case <-lifecycleCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if s.activationSettled.Load() == nil {
				return
			}
			s.RecoverPendingActivation(lifecycleCtx)
			if s.activationSettled.Load() == nil {
				return
			}
			if backoff < 5*time.Second {
				backoff = min(backoff*2, 5*time.Second)
			}
		}
	}()
}

func (s *Service) reconcileActiveWithLauncher(ls LauncherSlotStatus, currentVer string, fromStartup bool) (settled bool) {
	lifecycleCtx := context.Background()
	if !fromStartup {
		s.asyncMu.Lock()
		corruptDetected := s.ensureAsyncStateLoadedLocked()
		hasActive := s.asyncState.Active != nil
		pending := !s.asyncClosing && !s.asyncStateCorrupt && hasActive && s.asyncRunningAttemptID == ""
		needTrialSettle := !s.asyncClosing && !s.asyncStateCorrupt && !hasActive && s.asyncRunningAttemptID == "" &&
			!s.asyncLocalHold && s.rollbackHoldAttemptID == "" &&
			s.activationSettled.Load() != nil && !middleware.IsInitialEnvTrialHoldPending() && launcherActivationSettled(ls)
		if pending || needTrialSettle {
			lifecycleCtx = s.ensureAsyncLifecycleLocked()
			s.asyncWG.Add(1)
		}
		s.asyncMu.Unlock()
		if corruptDetected {
			s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
		}
		if !pending && !needTrialSettle {
			return false
		}
		defer s.asyncWG.Done()
		if !s.recoveryMu.TryLock() {
			return false
		}
		defer s.recoveryMu.Unlock()
		lease, err := reserveSelfUpdateAuthority(lifecycleCtx, defaultSelfUpdateAuthorityBudget)
		if err != nil {
			return false
		}
		defer func() {
			lease.Release()
			if settled {
				s.notifyActivationSettled()
			}
		}()
		if needTrialSettle {
			s.asyncMu.Lock()
			stillEligible := !s.asyncClosing && !s.asyncStateCorrupt && s.asyncState.Active == nil &&
				s.asyncRunningAttemptID == "" && !s.asyncLocalHold && s.rollbackHoldAttemptID == "" &&
				s.activationSettled.Load() != nil && !middleware.IsInitialEnvTrialHoldPending()
			s.asyncMu.Unlock()
			if !stillEligible {
				return false
			}
			launcher, _, _, _, _, _, _, _, _ := s.slotSettings()
			if launcher == nil {
				return false
			}
			recheckCtx, cancel := context.WithTimeout(lifecycleCtx, 5*time.Second)
			freshLS, statusErr := launcher.Status(recheckCtx)
			cancel()
			if statusErr != nil || !launcherActivationSettled(freshLS) {
				return false
			}
			s.asyncMu.Lock()
			stillEligible = !s.asyncClosing && !s.asyncStateCorrupt && s.asyncState.Active == nil &&
				s.asyncRunningAttemptID == "" && !s.asyncLocalHold && s.rollbackHoldAttemptID == "" &&
				s.activationSettled.Load() != nil && !middleware.IsInitialEnvTrialHoldPending()
			s.asyncMu.Unlock()
			if !stillEligible {
				return false
			}
			return s.releaseLocalHoldWithPostFreeze(lifecycleCtx)
		}
	}
	runningVer := strings.TrimSpace(ls.RunningVersion)
	if runningVer == "" {
		runningVer = strings.TrimSpace(currentVer)
	}
	activeSlot := strings.TrimSpace(ls.ActiveSlot)
	failureCode := strings.TrimSpace(ls.LastFailureCode)
	var releaseLocalHold bool

	s.asyncMu.Lock()
	corruptDetected := s.ensureAsyncStateLoadedLocked()
	if s.asyncStateCorrupt || s.asyncState.Active == nil {
		s.asyncMu.Unlock()
		if corruptDetected {
			s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
		}
		return false
	}
	rec := *s.asyncState.Active
	// H-3: While runAsyncActivation owns this attempt (including Stage 3
	// launcher.Activate / AbortAttempt), concurrent polls MUST NOT settle Active
	// into History or release the write hold out from under it.
	if s.asyncRunningAttemptID == rec.AttemptID {
		s.asyncMu.Unlock()
		return false
	}

	nowStr := s.nowUTC().Format(time.RFC3339Nano)
	changed := false
	resolved := false

	switch {
	case ls.State == "recovery_required":
		// L-1: Compare normalized failureCode to avoid redundant Revision++ writes.
		if rec.Phase != ActivationPhaseRecoveryRequired || rec.ErrorCode != failureCode || !rec.WriteHoldActive {
			if rec.Phase != ActivationPhaseRecoveryRequired {
				rec.Phase = ActivationPhaseRecoveryRequired
				rec.PhaseStartedAt = nowStr
			}
			rec.Revision++
			rec.UpdatedAt = nowStr
			rec.ErrorCode = failureCode
			rec.WriteHoldActive = true
			changed = true
		}
	case ls.State == "committed" && launcherActivationSettled(ls) &&
		strings.TrimSpace(ls.LastAttemptID) == rec.AttemptID:
		// H-4: Verify running version (and non-empty active slot) actually matches
		// targetVersion before declaring committed and releasing local write hold.
		if runningVer == rec.TargetVersion && (activeSlot == "" || activeSlot == rec.TargetVersion) {
			rec.Phase = ActivationPhaseCommitted
			rec.PhaseStartedAt = nowStr
			rec.Revision++
			rec.UpdatedAt = nowStr
			rec.FinishedAt = nowStr
			rec.HandoffConfirmed = true
			rec.WriteHoldActive = false
			rec.ErrorCode = ""
			rec.ErrorMessage = ""
			rec.SnapshotDir = ""
			resolved = true
			changed = true
		} else if rec.Phase != ActivationPhaseUnknown || rec.ErrorCode != "handoff_outcome_unverified" {
			rec.Phase = ActivationPhaseUnknown
			rec.PhaseStartedAt = nowStr
			rec.Revision++
			rec.UpdatedAt = nowStr
			rec.ErrorCode = "handoff_outcome_unverified"
			rec.ErrorMessage = "launcher committed attempt does not match running version"
			rec.WriteHoldActive = true
			changed = true
		}
	case launcherActivationSettled(ls) &&
		strings.TrimSpace(ls.LastAttemptID) == rec.AttemptID &&
		(ls.State == "rolled_back" || strings.TrimSpace(ls.LastRolledBackSlot) == rec.TargetVersion):
		// H-4: Verify running version is NOT targetVersion before resolving rollback.
		if runningVer != rec.TargetVersion {
			rec.Phase = ActivationPhaseRolledBack
			rec.PhaseStartedAt = nowStr
			rec.Revision++
			rec.UpdatedAt = nowStr
			rec.FinishedAt = nowStr
			rec.HandoffConfirmed = true
			rec.WriteHoldActive = false
			rec.ErrorCode = failureCode
			rec.SnapshotDir = ""
			resolved = true
			changed = true
		} else if rec.Phase != ActivationPhaseUnknown || rec.ErrorCode != "handoff_outcome_unverified" {
			rec.Phase = ActivationPhaseUnknown
			rec.PhaseStartedAt = nowStr
			rec.Revision++
			rec.UpdatedAt = nowStr
			rec.ErrorCode = "handoff_outcome_unverified"
			rec.ErrorMessage = "launcher rollback state conflicts with running version"
			rec.WriteHoldActive = true
			changed = true
		}
	case ls.State == "trial" && strings.TrimSpace(ls.ActiveAttemptID) == rec.AttemptID:
		// H2: Only report `trial` when the new target version is actually running;
		// while Launcher projects in-memory pendingSwitch on the old version,
		// remain in `activating` with handoff_confirmed=true.
		desiredPhase := ActivationPhaseActivating
		if runningVer == rec.TargetVersion {
			desiredPhase = ActivationPhaseTrial
		}
		if rec.Phase != desiredPhase || !rec.HandoffConfirmed || !rec.WriteHoldActive {
			if rec.Phase != desiredPhase {
				rec.Phase = desiredPhase
				rec.PhaseStartedAt = nowStr
			}
			rec.HandoffConfirmed = true
			rec.WriteHoldActive = true
			rec.ErrorCode = ""
			rec.ErrorMessage = ""
			rec.Revision++
			rec.UpdatedAt = nowStr
			changed = true
		}
	case fromStartup && isUnresolvedHandoffOrRecoveryPhase(rec.Phase):
		// Cross-restart: Launcher did not report a matching attempt. Do NOT assume
		// unhanded-off or unlock writes — remain fail-closed in `unknown`.
		if rec.Phase != ActivationPhaseUnknown {
			rec.Phase = ActivationPhaseUnknown
			rec.PhaseStartedAt = nowStr
		}
		rec.Revision++
		rec.UpdatedAt = nowStr
		rec.ErrorCode = "handoff_outcome_unverified"
		rec.ErrorMessage = "activation handoff outcome could not be verified after restart"
		rec.WriteHoldActive = true
		changed = true
	}

	if changed {
		if resolved {
			s.moveActiveToHistoryLocked(rec)
			if saveErr := s.saveAsyncStateLocked(); saveErr != nil {
				s.asyncStateCorrupt = true
			} else {
				// Only a verified terminal Launcher state reaches this branch.
				// CPAMP_TRIAL_HOLD can remain set after settlement; rely on that
				// verified outcome rather than the process's original environment.
				if s.asyncLocalHold {
					s.asyncLocalHold = false
					releaseLocalHold = true
				}
				s.activating.Store(false)
			}
		} else {
			s.asyncState.Active = &rec
			if saveErr := s.saveAsyncStateLocked(); saveErr != nil {
				s.asyncStateCorrupt = true
			}
		}
	}
	s.asyncMu.Unlock()

	if releaseLocalHold {
		if !s.releaseLocalHoldWithPostFreeze(lifecycleCtx) {
			s.asyncMu.Lock()
			s.asyncLocalHold = true
			s.asyncMu.Unlock()
			return false
		}
	}
	return releaseLocalHold
}

func (s *Service) projectActivationOperation(ls *LauncherSlotStatus, currentVer, queryAttemptID string) *SlotActivationOperation {
	s.asyncMu.Lock()
	corruptDetected := s.ensureAsyncStateLoadedLocked()
	corrupt := s.asyncStateCorrupt
	var activeCopy *persistedActivationRecord
	if s.asyncState.Active != nil {
		cp := *s.asyncState.Active
		activeCopy = &cp
	}
	historyCopy := append([]persistedActivationRecord(nil), s.asyncState.History...)
	s.asyncMu.Unlock()

	if corruptDetected {
		s.logAsync("[self-update] phase=recover result=state_unreadable code=activation_state_corrupt")
	}

	if corrupt {
		nowStr := s.nowUTC().Format(time.RFC3339Nano)
		return &SlotActivationOperation{
			AttemptID:       queryAttemptID,
			Phase:           ActivationPhaseUnknown,
			Revision:        1,
			StartedAt:       nowStr,
			PhaseStartedAt:  nowStr,
			UpdatedAt:       nowStr,
			ErrorCode:       "activation_state_corrupt",
			ErrorMessage:    "slot activation recovery state is unreadable; verify launcher status manually",
			WriteHoldActive: middleware.IsProcessSelfUpdateHoldActive(),
		}
	}

	// When a specific attempt_id is queried, NEVER substitute another attempt.
	if queryAttemptID != "" {
		if activeCopy != nil && activeCopy.AttemptID == queryAttemptID {
			op := activeCopy.toOperation()
			if op.WriteHoldActive || (isUnresolvedHandoffOrRecoveryPhase(op.Phase) && middleware.IsProcessSelfUpdateHoldActive()) {
				op.WriteHoldActive = true
			}
			return op
		}
		for i := len(historyCopy) - 1; i >= 0; i-- {
			if historyCopy[i].AttemptID == queryAttemptID {
				return historyCopy[i].toOperation()
			}
		}
		if ls != nil {
			return synthesizeOperationFromLauncher(*ls, currentVer, queryAttemptID)
		}
		return nil
	}

	if activeCopy != nil {
		return activeCopy.toOperation()
	}
	if len(historyCopy) > 0 {
		return historyCopy[len(historyCopy)-1].toOperation()
	}
	return nil
}

func synthesizeOperationFromLauncher(ls LauncherSlotStatus, currentVer, attemptID string) *SlotActivationOperation {
	runningVer := strings.TrimSpace(ls.RunningVersion)
	if runningVer == "" {
		runningVer = strings.TrimSpace(currentVer)
	}
	activeID := strings.TrimSpace(ls.ActiveAttemptID)
	lastID := strings.TrimSpace(ls.LastAttemptID)
	if activeID != attemptID && lastID != attemptID {
		return nil
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	op := &SlotActivationOperation{
		AttemptID:      attemptID,
		TargetVersion:  strings.TrimSpace(ls.ActiveSlot),
		Revision:       1,
		StartedAt:      nowStr,
		PhaseStartedAt: nowStr,
		UpdatedAt:      nowStr,
	}
	switch {
	case ls.State == "recovery_required":
		op.Phase = ActivationPhaseRecoveryRequired
		op.ErrorCode = strings.TrimSpace(ls.LastFailureCode)
		op.WriteHoldActive = true
	case ls.State == "trial" && activeID == attemptID:
		if op.TargetVersion != "" && runningVer == op.TargetVersion {
			op.Phase = ActivationPhaseTrial
		} else {
			op.Phase = ActivationPhaseActivating
		}
		op.HandoffConfirmed = true
		op.WriteHoldActive = true
	case ls.State == "committed" && launcherActivationSettled(ls) && lastID == attemptID:
		if op.TargetVersion != "" && runningVer != op.TargetVersion {
			op.Phase = ActivationPhaseUnknown
			op.ErrorCode = "handoff_outcome_unverified"
			op.WriteHoldActive = true
			return op
		}
		op.Phase = ActivationPhaseCommitted
		op.HandoffConfirmed = true
		op.FinishedAt = nowStr
	case launcherActivationSettled(ls) && lastID == attemptID && (ls.State == "rolled_back" || strings.TrimSpace(ls.LastRolledBackSlot) != ""):
		if rolledBackTarget := strings.TrimSpace(ls.LastRolledBackSlot); rolledBackTarget != "" {
			op.TargetVersion = rolledBackTarget
		}
		if op.TargetVersion != "" && runningVer == op.TargetVersion {
			op.Phase = ActivationPhaseUnknown
			op.ErrorCode = "handoff_outcome_unverified"
			op.WriteHoldActive = true
			return op
		}
		op.Phase = ActivationPhaseRolledBack
		op.ErrorCode = strings.TrimSpace(ls.LastFailureCode)
		op.HandoffConfirmed = true
		op.FinishedAt = nowStr
	default:
		return nil
	}
	return op
}

func isValidActivationPhase(phase string, isActive bool) bool {
	switch phase {
	case ActivationPhaseAccepted,
		ActivationPhaseQuiescing,
		ActivationPhaseSnapshotting,
		ActivationPhaseVerifyingSnapshot,
		ActivationPhaseActivating,
		ActivationPhaseTrial,
		ActivationPhaseUnknown,
		ActivationPhaseRecoveryRequired:
		return true
	case ActivationPhaseCommitted,
		ActivationPhaseRolledBack,
		ActivationPhaseFailed:
		return !isActive
	default:
		return false
	}
}

func validatePersistedRecord(rec persistedActivationRecord, isActive bool) error {
	if !isValidSlotAttemptID(rec.AttemptID) {
		return errors.New("corrupt activation record: invalid attempt_id")
	}
	if _, err := validateCanonicalTag(rec.TargetVersion); err != nil {
		return errors.New("corrupt activation record: invalid target_version")
	}
	if !isValidActivationPhase(strings.TrimSpace(rec.Phase), isActive) {
		return errors.New("corrupt activation record: invalid phase")
	}
	return nil
}

func readPersistedActivationState(path string) (persistedActivationState, bool, error) {
	cleanPath := filepath.Clean(path)
	if _, err := os.Lstat(cleanPath); os.IsNotExist(err) {
		if dirInfo, dirErr := os.Lstat(filepath.Dir(cleanPath)); dirErr == nil {
			if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
				return persistedActivationState{}, true, fmt.Errorf("activation state parent %s is not a regular directory", filepath.Dir(cleanPath))
			}
		} else if !os.IsNotExist(dirErr) {
			return persistedActivationState{}, true, dirErr
		}
		return persistedActivationState{SchemaVersion: activationStateSchemaVersion}, false, nil
	}
	if err := ensureSafePrivateStateParent(filepath.Dir(cleanPath), false); err != nil {
		if os.IsNotExist(err) {
			return persistedActivationState{SchemaVersion: activationStateSchemaVersion}, false, nil
		}
		return persistedActivationState{}, true, err
	}
	f, info, err := openRegularStateFileNoFollow(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedActivationState{SchemaVersion: activationStateSchemaVersion}, false, nil
		}
		return persistedActivationState{}, true, err
	}
	defer f.Close()
	if info.Size() > maxActivationStateFileBytes {
		return persistedActivationState{}, true, fmt.Errorf("activation state %s exceeds maximum size", cleanPath)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxActivationStateFileBytes+1))
	if err != nil {
		return persistedActivationState{}, true, err
	}
	if len(raw) > maxActivationStateFileBytes {
		return persistedActivationState{}, true, fmt.Errorf("activation state %s exceeds maximum size", cleanPath)
	}
	var state persistedActivationState
	if err := json.Unmarshal(raw, &state); err != nil {
		return persistedActivationState{}, true, err
	}
	if state.SchemaVersion != activationStateSchemaVersion {
		return persistedActivationState{}, true, fmt.Errorf("unsupported activation state schema version %d", state.SchemaVersion)
	}
	if state.Active != nil {
		if err := validatePersistedRecord(*state.Active, true); err != nil {
			return persistedActivationState{}, true, err
		}
	}
	for _, h := range state.History {
		if err := validatePersistedRecord(h, false); err != nil {
			return persistedActivationState{}, true, err
		}
	}
	return state, false, nil
}

func writePersistedActivationStateAtomic(path string, state persistedActivationState) error {
	cleanPath := filepath.Clean(path)
	dir := filepath.Dir(cleanPath)
	if err := ensureSafePrivateStateParent(dir, true); err != nil {
		return err
	}
	if info, err := os.Lstat(cleanPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("activation state %s is not a regular file", cleanPath)
		}
		if err := verifyOwnedAndSingleLink(info, cleanPath); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".slot-activation-state.tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return err
	}
	cleanupTmp = false
	if err := syncActivationStateDir(dir); err != nil {
		return err
	}
	return nil
}

func ensureSafePrivateStateParent(dir string, create bool) error {
	cleanParent := filepath.Clean(dir)
	dataDir := filepath.Dir(cleanParent)
	// Allow operator-mounted data directories (including symlinked volumes on
	// Linux such as /opt/cpamp/data -> /mnt/vol1/cpamp), while strictly
	// forbidding symlinks on the Manager-owned `runtime-state` directory itself.
	dataDirInfo, err := os.Stat(dataDir)
	if err != nil {
		if !create && os.IsNotExist(err) {
			return os.ErrNotExist
		}
		if !create {
			return err
		}
		if os.IsNotExist(err) {
			if mkErr := os.MkdirAll(dataDir, 0o700); mkErr != nil {
				return mkErr
			}
			dataDirInfo, err = os.Stat(dataDir)
			if err != nil {
				return err
			}
		} else {
			return err
		}
	}
	if !dataDirInfo.IsDir() {
		return fmt.Errorf("activation state data dir %s is not a directory", dataDir)
	}

	info, err := os.Lstat(cleanParent)
	if os.IsNotExist(err) {
		if !create {
			return os.ErrNotExist
		}
		if mkErr := os.Mkdir(cleanParent, 0o700); mkErr != nil && !os.IsExist(mkErr) {
			return mkErr
		}
		info, err = os.Lstat(cleanParent)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("activation state parent %s is not a regular directory", cleanParent)
	}
	return verifyExistingPrivateDir(cleanParent, info, create)
}
