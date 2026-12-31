//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	DefaultSnapshotRestoreTimeout = 2 * time.Minute
	DefaultTrialReleaseTimeout    = 5 * time.Second
	TrialReleaseRetryInterval     = 100 * time.Millisecond

	FailureCodeSupervisorStartupFailed = "supervisor_startup_failed"
	FailureCodeManagerStartupFailed    = "manager_startup_failed"
	FailureCodeIngressStartupFailed    = "ingress_startup_failed"
	FailureCodeEmbeddedRuntimeFailed   = "embedded_runtime_failed"
	FailureCodeTrialTimeout            = "trial_timeout"
	FailureCodeTrialBootLoop           = "trial_boot_loop"
	FailureCodeSnapshotRestoreFailed   = "snapshot_restore_failed"
	FailureCodeRollbackTargetInvalid   = "rollback_target_invalid"
)

// TrialWatchdogConfig configures the 60s Trial readiness watchdog and rollback path.
type TrialWatchdogConfig struct {
	Store                  *SlotStore
	ActiveSlot             string
	LauncherToken          string
	ManagerAddr            string
	DataDir                string
	ManagerUID             int
	ManagerGID             int
	RollbackLauncherExe    string
	RollbackManagerExe     string
	BaseInstallRoot        string
	BaseVersion            string
	LauncherArgs           []string
	BaseEnviron            []string
	SnapshotRestoreTimeout time.Duration
	TrialReleaseTimeout    time.Duration
	baseInstallation       BaseInstallationInfo
	trialAttemptID         string
}

func finalizeCommittedTrialRelease(ctx context.Context, cfg TrialWatchdogConfig, state SlotState, logOut io.Writer) bool {
	if logOut == nil {
		logOut = os.Stderr
	}
	if cfg.Store != nil {
		_ = cfg.Store.PruneSlotsWhere(func(ver string) bool {
			return ver != state.ActiveSlot && ver != state.PreviousSlot
		})
	}
	released := releaseManagerTrialHold(ctx, cfg.ManagerAddr, cfg.LauncherToken, cfg.TrialReleaseTimeout)
	if !released {
		_, _ = fmt.Fprintf(logOut, "[launcher] warning: POST /internal/v1/trial/release did not acknowledge within window; restarting manager cleanly without CPAMP_TRIAL_HOLD\n")
	} else {
		_, _ = fmt.Fprintf(logOut, "[launcher] trial %s committed and write-hold released\n", state.ActiveSlot)
	}
	return released
}

func releaseManagerTrialHold(parentCtx context.Context, managerAddr, launcherToken string, timeout time.Duration) bool {
	if strings.TrimSpace(managerAddr) == "" || launcherToken == "" {
		return false
	}
	if timeout <= 0 {
		timeout = DefaultTrialReleaseTimeout
	}
	releaseURL := "http://" + strings.TrimSpace(managerAddr) + "/internal/v1/trial/release"
	client := &http.Client{
		Timeout: 1 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, releaseURL, bytes.NewReader([]byte("{}")))
		if err != nil {
			return false
		}
		req.Header.Set("Authorization", "Bearer "+launcherToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return true
			}
		}

		timer := time.NewTimer(TrialReleaseRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

var rollbackLogWriteBudget = 250 * time.Millisecond

// boundedRollbackLogWriter bounds every rollback log write so a stalled stderr
// consumer can never block snapshot restoration or durable rollback state
// persistence. Once a write exceeds its budget (or the caller marks the writer
// stalled because an earlier log sink could not relinquish ownership), all
// subsequent writes are dropped without touching the underlying writer again.
type boundedRollbackLogWriter struct {
	mu      sync.Mutex
	w       io.Writer
	budget  time.Duration
	stalled bool
}

func newBoundedRollbackLogWriter(w io.Writer, budget time.Duration) *boundedRollbackLogWriter {
	if existing, ok := w.(*boundedRollbackLogWriter); ok {
		if existing != nil {
			return existing
		}
		w = nil
	}
	if w == nil {
		w = os.Stderr
	}
	if budget <= 0 {
		budget = rollbackLogWriteBudget
	}
	return &boundedRollbackLogWriter{w: w, budget: budget}
}

func (b *boundedRollbackLogWriter) markStalled() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.stalled = true
	b.mu.Unlock()
}

func (b *boundedRollbackLogWriter) Write(p []byte) (int, error) {
	if b == nil || len(p) == 0 {
		return len(p), nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.w == nil || b.stalled {
		return len(p), nil
	}
	buf := append([]byte(nil), p...)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.w.Write(buf)
	}()
	timer := time.NewTimer(b.budget)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		b.stalled = true
	}
	return len(p), nil
}

// ExecuteTrialRollback re-verifies the rollback target (previous slot or base binaries),
// restores the required pre-slot database snapshot via manager-data-snapshot restore,
// updates slot-state.json to rolled_back, and returns the ExecTransition back to the rollback target.
// If rollback target verification fails, snapshot_dir is missing, or snapshot restore fails,
// it writes state="recovery_required" (preserving snapshot_dir and last_attempt_id) and fails closed.
func ExecuteTrialRollback(
	cfg TrialWatchdogConfig,
	fallbackState SlotState,
	failureCode string,
	logOut io.Writer,
) (*ExecTransition, SlotState, error) {
	return rollbackAfterShutdown(cfg, fallbackState, failureCode, logOut, nil)
}

type pendingSupervisorGroup struct{ pgid int }

func (g *pendingSupervisorGroup) Error() string {
	return fmt.Sprintf("cannot confirm Supervisor process group %d exited", g.pgid)
}

func confirmSupervisorGroupExit(state SlotState) error {
	// Never signal a persisted ID. Reuse, access denial or any uncertainty
	// must block recovery; only ESRCH proves the group is absent.
	pgid := state.PendingSupervisorPGID
	if pgid <= 1 || pgid > 1<<31-1 || !errors.Is(unix.Kill(-pgid, 0), unix.ESRCH) {
		return &pendingSupervisorGroup{pgid: pgid}
	}
	return nil
}

func rollbackAfterShutdown(cfg TrialWatchdogConfig, fallbackState SlotState, failureCode string, logOut io.Writer, shutdownErr error) (*ExecTransition, SlotState, error) {
	logOut = newBoundedRollbackLogWriter(logOut, rollbackLogWriteBudget)
	if cfg.Store == nil {
		return nil, SlotState{}, errors.New("slot store is required for trial rollback")
	}
	if !cfg.Store.slotTxnMu.TryLock() {
		return nil, SlotState{}, errors.New("another slot transaction is already in progress")
	}
	defer cfg.Store.slotTxnMu.Unlock()
	state, exists, err := cfg.Store.ReadSlotStateIfExists()
	if err != nil {
		return nil, SlotState{}, fmt.Errorf("read slot-state before trial rollback: %w", err)
	}
	if !exists || (state.State != SlotStateTrial && state.State != SlotStateRecoveryRequired && state.State != SlotStateAwaitingGroupExit) {
		return nil, state, fmt.Errorf("refusing trial rollback from slot-state %q", state.State)
	}
	failedSlot := state.ActiveSlot
	lastAttempt := slotTrialAttemptID(state)
	if expected := firstNonEmptyString(fallbackState.ActiveSlot, cfg.ActiveSlot); expected != "" && expected != failedSlot {
		return nil, state, errors.New("active trial slot changed before rollback")
	}
	if expected := slotTrialAttemptID(fallbackState); expected != "" && expected != lastAttempt {
		return nil, state, errors.New("slot trial attempt changed before rollback")
	}
	diskState := state
	if failureCode == "" {
		failureCode = FailureCodeTrialTimeout
	}

	enterRecoveryRequired := func(recFailCode string, cause error) (*ExecTransition, SlotState, error) {
		if recFailCode == "" {
			recFailCode = FailureCodeSnapshotRestoreFailed
		}
		curSchema := state.SchemaGeneration
		if curSchema <= 0 {
			curSchema = 1
		}
		prevSchema := state.PreviousSchemaGeneration
		if prevSchema <= 0 {
			prevSchema = 1
		}
		recState := SlotState{
			SchemaVersion:            2,
			State:                    SlotStateRecoveryRequired,
			ActiveSlot:               failedSlot,
			PreviousSlot:             state.PreviousSlot,
			BaseVersionAtSwitch:      state.BaseVersionAtSwitch,
			TrialID:                  state.TrialID,
			TrialBootCount:           state.TrialBootCount,
			ActiveAttemptID:          state.ActiveAttemptID,
			LastAttemptID:            lastAttempt,
			SnapshotDir:              state.SnapshotDir,
			SchemaGeneration:         curSchema,
			PreviousSchemaGeneration: prevSchema,
			LastFailureCode:          recFailCode,
			LastRolledBackSlot:       state.LastRolledBackSlot,
			UpdatedAt:                time.Now().UTC().Format(time.RFC3339),
		}
		var pending *pendingSupervisorGroup
		if errors.As(cause, &pending) {
			// Older base Launchers must reject this state rather than
			// automatically restoring an ordinary recovery_required snapshot.
			recState.State = SlotStateAwaitingGroupExit
			recState.PendingSupervisorPGID = pending.pgid
			if err := cfg.Store.replaceSlotState(diskState, recState, nil); err != nil {
				return nil, SlotState{}, fmt.Errorf("%v; failed persisting awaiting_group_exit (snapshot %q): %w", cause, state.SnapshotDir, err)
			}
			return nil, recState, fmt.Errorf("trial rollback paused: %w; restart with a compatible Launcher after group exit", cause)
		}
		restoreCmd := slotRecoveryUsage
		if writeErr := cfg.Store.replaceSlotState(diskState, recState, nil); writeErr != nil {
			return nil, SlotState{}, fmt.Errorf(
				"trial rollback for %s failed (%s: %v) and failed writing recovery_required slot-state: %w; run `%s`",
				failedSlot,
				recFailCode,
				cause,
				writeErr,
				restoreCmd,
			)
		}
		_, _ = fmt.Fprintf(
			logOut,
			"[launcher] ERROR: trial rollback for %s failed (%s: %v); persisted state=recovery_required. For Native, stop the service before running `%s`.\n",
			failedSlot,
			recFailCode,
			cause,
			restoreCmd,
		)
		return nil, recState, fmt.Errorf(
			"trial rollback for %s entered recovery_required (%s): %w; run `%s`",
			failedSlot,
			recFailCode,
			cause,
			restoreCmd,
		)
	}

	// Keep the original snapshot and attempt, but do not restore while the
	// outgoing Supervisor process group could still access the data directory.
	if shutdownErr != nil {
		return enterRecoveryRequired(failureCode, shutdownErr)
	}
	if state.State == SlotStateAwaitingGroupExit {
		if err := confirmSupervisorGroupExit(state); err != nil {
			return nil, state, err
		}
	}

	if compatErr := verifyBaseRollbackTargetCompatibility(cfg.BaseVersion, state); compatErr != nil {
		return nil, state, compatErr
	}

	_, _ = fmt.Fprintf(
		logOut,
		"[launcher] trial %s failed (%s); rolling back before opening writes\n",
		failedSlot,
		failureCode,
	)
	targetLauncherExe, targetManagerExe, verFailCode, verErr := verifyRollbackTargetExecutables(cfg, state.PreviousSlot)
	if verErr != nil {
		return enterRecoveryRequired(verFailCode, verErr)
	}

	snapDir := strings.TrimSpace(state.SnapshotDir)
	if snapDir == "" {
		return enterRecoveryRequired(FailureCodeSnapshotRestoreFailed, errors.New("trial state is missing required snapshot_dir"))
	}
	// Strictly protect even a legacy first trial before invoking the restore
	// driver. An older launcher must not run against data being restored.
	state.SchemaVersion = 2
	state.State = SlotStateRecoveryRequired
	state.PendingSupervisorPGID = 0
	state.LastFailureCode = failureCode
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := cfg.Store.replaceSlotState(diskState, state, nil); err != nil {
		return nil, SlotState{}, fmt.Errorf("persist protected state before restore: %w", err)
	}
	diskState = state
	if err := syncTrialSnapshot(cfg, snapDir, false); err != nil {
		return enterRecoveryRequired(FailureCodeSnapshotRestoreFailed, fmt.Errorf("sync snapshot before restore: %w", err))
	}

	restoreCfg := cfg
	restoreCfg.RollbackLauncherExe = targetLauncherExe
	restoreCfg.RollbackManagerExe = targetManagerExe
	if restoreErr := runManagerSnapshotRestore(restoreCfg, snapDir, logOut); restoreErr != nil {
		return enterRecoveryRequired(FailureCodeSnapshotRestoreFailed, restoreErr)
	}
	if err := syncTrialSnapshot(restoreCfg, snapDir, true); err != nil {
		return enterRecoveryRequired(FailureCodeSnapshotRestoreFailed, fmt.Errorf("sync restored data: %w", err))
	}

	prevGen := state.PreviousSchemaGeneration
	if prevGen <= 0 {
		prevGen = 1
	}
	rolledBackState := SlotState{
		SchemaVersion:            1,
		State:                    SlotStateRolledBack,
		ActiveSlot:               state.PreviousSlot,
		PreviousSlot:             "",
		BaseVersionAtSwitch:      firstNonEmptyString(state.BaseVersionAtSwitch, cfg.BaseVersion),
		TrialID:                  "",
		TrialBootCount:           0,
		ActiveAttemptID:          "",
		LastAttemptID:            lastAttempt,
		SnapshotDir:              "",
		SchemaGeneration:         prevGen,
		PreviousSchemaGeneration: 1,
		LastFailureCode:          failureCode,
		LastRolledBackSlot:       failedSlot,
		UpdatedAt:                time.Now().UTC().Format(time.RFC3339),
	}
	decision := slotDecision(rolledBackState, slotOutcomeRollback)
	if err := cfg.Store.replaceSlotState(diskState, decision, nil); err != nil {
		return nil, SlotState{}, &slotDecisionError{phase: "persist rollback decision", cause: err}
	}
	rolledBackState, err = publishSlotDecision(cfg.Store, decision)
	if err != nil {
		return nil, SlotState{}, err
	}

	tr := &ExecTransition{
		Path: targetLauncherExe,
		Args: cloneArgsOrDefault(cfg.LauncherArgs, targetLauncherExe),
		Env:  buildLauncherExecEnv(cfg.BaseEnviron, cfg.BaseInstallRoot, cfg.BaseVersion, state.PreviousSlot),
	}
	return tr, rolledBackState, nil
}

func verifyRollbackTargetExecutables(cfg TrialWatchdogConfig, previousSlot string) (string, string, string, error) {
	if previousSlot != "" {
		if _, err := cfg.Store.VerifyInstalledSlot(previousSlot); err != nil {
			code := slotErrorCode(err, FailureCodeRollbackTargetInvalid)
			return "", "", code, fmt.Errorf("previous slot %s failed verification: %w", previousSlot, err)
		}
		prevRoot := filepath.Join(cfg.Store.SlotsDir, previousSlot)
		return filepath.Join(prevRoot, "bin", "cpamp-launcher"), filepath.Join(prevRoot, "bin", "cpamp"), "", nil
	}

	launcherExe := strings.TrimSpace(cfg.RollbackLauncherExe)
	managerExe := strings.TrimSpace(cfg.RollbackManagerExe)
	if err := verifyTrustedRegularExecutable(cfg.Store, launcherExe, "base launcher executable"); err != nil {
		return "", "", FailureCodeRollbackTargetInvalid, err
	}
	if err := verifyTrustedRegularExecutable(cfg.Store, managerExe, "base manager executable"); err != nil {
		return "", "", FailureCodeRollbackTargetInvalid, err
	}
	return launcherExe, managerExe, "", nil
}

func verifyTrustedRegularExecutable(store *SlotStore, exePath, desc string) error {
	clean := filepath.Clean(strings.TrimSpace(exePath))
	if exePath == "" || !filepath.IsAbs(clean) {
		return fmt.Errorf("%s path %q is empty or relative", desc, exePath)
	}
	fd, err := unix.Open(clean, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("failed opening %s %s: %w", desc, clean, err)
	}
	defer func() { _ = unix.Close(fd) }()

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("failed stating %s %s: %w", desc, clean, err)
	}
	if (uint32(st.Mode) & unix.S_IFMT) != unix.S_IFREG {
		return fmt.Errorf("%s %s is not a regular file", desc, clean)
	}
	if store != nil {
		if err := store.checkStatOwner(st, clean); err != nil {
			return fmt.Errorf("%s failed owner check: %w", desc, err)
		}
	}
	if uint32(st.Mode)&0o022 != 0 {
		return fmt.Errorf("%s %s is group/world writable (%#o)", desc, clean, uint32(st.Mode)&0o7777)
	}
	if uint32(st.Mode)&0o111 == 0 || st.Size <= 0 {
		return fmt.Errorf("%s %s is not a non-empty executable file", desc, clean)
	}
	return nil
}

func runManagerSnapshotRestore(cfg TrialWatchdogConfig, snapshotDir string, logOut io.Writer) error {
	if strings.TrimSpace(cfg.RollbackManagerExe) == "" {
		return fmt.Errorf("rollback manager executable path is empty")
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = DefaultDataDir
	}
	expectedUID := cfg.ManagerUID
	if expectedUID == 0 && cfg.Store != nil {
		expectedUID = cfg.Store.ExpectedUID
	}

	cleanSnapDir := filepath.Clean(strings.TrimSpace(snapshotDir))
	manifest, err := readValidatedManagerSnapshotManifest(cleanSnapDir, dataDir, expectedUID)
	if err != nil {
		return fmt.Errorf("validate snapshot before restore: %w", err)
	}

	timeout := cfg.SnapshotRestoreTimeout
	if timeout <= 0 {
		timeout = DefaultSnapshotRestoreTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	envMap := environSliceToMap(cfg.BaseEnviron)
	stripLauncherOnlyEnvVars(envMap)
	delete(envMap, "CPAMP_RUNTIME_TOKEN")
	delete(envMap, "CPAMP_RUNTIME_TOKEN_FILE")
	if strings.TrimSpace(envMap["PATH"]) == "" {
		envMap["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}

	cmd := exec.CommandContext(
		ctx,
		cfg.RollbackManagerExe,
		"manager-data-snapshot",
		"restore",
		"--db-path", manifest.TargetDBPath,
		"--data-key-path", manifest.TargetDataKeyPath,
		"--snapshot-dir", cleanSnapDir,
	)
	cmd.Dir = dataDir
	cmd.Env = formatEnvMap(envMap)
	sysAttr := &syscall.SysProcAttr{Setpgid: true}
	if os.Geteuid() == 0 && cfg.ManagerUID > 0 {
		sysAttr.Credential = &syscall.Credential{
			Uid:    uint32(cfg.ManagerUID),
			Gid:    uint32(cfg.ManagerGID),
			Groups: []uint32{uint32(cfg.ManagerGID)},
		}
	}
	cmd.SysProcAttr = sysAttr

	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("manager-data-snapshot restore failed (%w): %s", err, strings.TrimSpace(outBuf.String()))
	}
	if trimmed := strings.TrimSpace(outBuf.String()); trimmed != "" {
		_, _ = fmt.Fprintf(logOut, "[launcher] snapshot restored: %s\n", trimmed)
	}
	return nil
}

// WriteSwitchSlotState writes slot-state.json immediately prior to unix.Exec for an online activate or rollback.
func WriteSwitchSlotState(store *SlotStore, baseVersion, currentActiveSlot string, action SlotSwitchAction) error {
	if store == nil {
		return errors.New("slot store is required for slot switch")
	}
	if !store.slotTxnMu.TryLock() {
		return errors.New("another slot transaction is already in progress")
	}
	defer store.slotTxnMu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339)
	current, _, err := store.ReadSlotStateIfExists()
	if err != nil {
		return err
	}
	if isUnfinishedSlotState(current.State) || current.ActiveSlot != currentActiveSlot {
		return fmt.Errorf("slot switch is no longer valid for state %q on %q", current.State, current.ActiveSlot)
	}
	prevLastAttempt := firstNonEmptyString(current.LastAttemptID, current.ActiveAttemptID, current.TrialID)

	switch action.Kind {
	case SlotSwitchActivate:
		if err := store.RecordGatewayPluginDirSupport(SlotCapabilityTargetKey(baseVersion, currentActiveSlot)); err != nil {
			return fmt.Errorf("record gateway plugin dir support for outgoing slot: %w", err)
		}
		attemptID := strings.TrimSpace(action.AttemptID)
		if attemptID == "" {
			suffix, err := randomHexToken(8)
			if err != nil {
				return err
			}
			attemptID = "attempt-" + suffix
		}
		return store.replaceSlotState(current, SlotState{
			SchemaVersion:            2,
			State:                    SlotStateTrial,
			ActiveSlot:               action.TargetVersion,
			PreviousSlot:             currentActiveSlot,
			BaseVersionAtSwitch:      baseVersion,
			TrialID:                  attemptID,
			TrialBootCount:           0,
			ActiveAttemptID:          attemptID,
			LastAttemptID:            attemptID,
			SnapshotDir:              action.SnapshotDir,
			SchemaGeneration:         action.TargetSchemaGeneration,
			PreviousSchemaGeneration: action.PreviousSchemaGeneration,
			LastFailureCode:          "",
			LastRolledBackSlot:       "",
			UpdatedAt:                now,
		}, nil)

	case SlotSwitchRollback:
		lastAttempt := firstNonEmptyString(strings.TrimSpace(action.AttemptID), prevLastAttempt)
		if action.RollbackTargetSlot != "" {
			return store.replaceSlotState(current, SlotState{
				SchemaVersion:            1,
				State:                    SlotStateCommitted,
				ActiveSlot:               action.RollbackTargetSlot,
				PreviousSlot:             "",
				BaseVersionAtSwitch:      baseVersion,
				TrialID:                  "",
				TrialBootCount:           0,
				ActiveAttemptID:          "",
				LastAttemptID:            lastAttempt,
				SnapshotDir:              "",
				SchemaGeneration:         action.RollbackSchemaGeneration,
				PreviousSchemaGeneration: 1,
				LastFailureCode:          "",
				LastRolledBackSlot:       "",
				UpdatedAt:                now,
			}, nil)
		}
		return store.replaceSlotState(current, SlotState{
			SchemaVersion:            1,
			State:                    SlotStateNone,
			ActiveSlot:               "",
			PreviousSlot:             "",
			BaseVersionAtSwitch:      baseVersion,
			TrialID:                  "",
			TrialBootCount:           0,
			ActiveAttemptID:          "",
			LastAttemptID:            lastAttempt,
			SnapshotDir:              "",
			SchemaGeneration:         action.RollbackSchemaGeneration,
			PreviousSchemaGeneration: action.RollbackSchemaGeneration,
			LastFailureCode:          "",
			LastRolledBackSlot:       "",
			UpdatedAt:                now,
		}, nil)
	default:
		return fmt.Errorf("unknown slot switch action %d", action.Kind)
	}
}

func formatRestorePreMigrateCommand(snapshotDir string) string {
	trimmed := strings.TrimSpace(snapshotDir)
	if trimmed != "" {
		return fmt.Sprintf("cpamp restore-pre-migrate --snapshot-dir %s --confirm", shellQuotePOSIXArg(trimmed))
	}
	return "cpamp restore-pre-migrate --latest --confirm"
}

func shellQuotePOSIXArg(arg string) string {
	if arg == "" {
		return "''"
	}
	safe := true
	for i := range len(arg) {
		c := arg[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '/' || c == ':' || c == '@' || c == '=' || c == '-' {
			continue
		}
		safe = false
		break
	}
	if safe {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}
