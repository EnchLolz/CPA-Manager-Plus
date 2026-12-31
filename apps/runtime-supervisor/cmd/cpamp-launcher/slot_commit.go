//go:build unix

package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	slotOutcomeCommit   = "commit"
	slotOutcomeRollback = "rollback"
)

func isUnfinishedSlotState(state string) bool {
	switch state {
	case SlotStateTrial, SlotStateAwaitingGroupExit, SlotStateRecoveryRequired, SlotStateDecided:
		return true
	default:
		return false
	}
}

// slotDecisionError must not be routed to automatic recovery. Once decision
// persistence is attempted, this invocation stops on any persistence error.
type slotDecisionError struct {
	phase string
	cause error
}

func (e *slotDecisionError) Error() string { return fmt.Sprintf("%s: %v", e.phase, e.cause) }
func (e *slotDecisionError) Unwrap() error { return e.cause }

func slotDecision(terminal SlotState, outcome string) SlotState {
	terminal.SchemaVersion = 2
	terminal.State = SlotStateDecided
	terminal.Outcome = outcome
	return terminal
}

// publishSlotDecision is only called after a strict write of this exact
// decision has succeeded in the current invocation.
func publishSlotDecision(store *SlotStore, decision SlotState) (SlotState, error) {
	if decision.State != SlotStateDecided {
		return SlotState{}, errors.New("cannot publish an undecided slot transaction")
	}
	terminal := decision
	terminal.SchemaVersion = 1
	terminal.Outcome = ""
	switch decision.Outcome {
	case slotOutcomeCommit:
		terminal.State = SlotStateCommitted
	case slotOutcomeRollback:
		terminal.State = SlotStateRolledBack
	default:
		return SlotState{}, fmt.Errorf("unknown slot decision outcome %q", decision.Outcome)
	}
	if err := store.replaceSlotState(decision, terminal, nil); err != nil {
		return SlotState{}, &slotDecisionError{phase: "publish " + terminal.State + " slot-state", cause: err}
	}
	return terminal, nil
}

func persistCommittedTrialState(cfg TrialWatchdogConfig, preWriteCheck func() error) (SlotState, error) {
	if cfg.Store == nil {
		return SlotState{}, errors.New("slot store is required for trial commit")
	}
	if !cfg.Store.slotTxnMu.TryLock() {
		return SlotState{}, errors.New("another slot transaction is already in progress")
	}
	defer cfg.Store.slotTxnMu.Unlock()
	state, exists, err := cfg.Store.ReadSlotStateIfExists()
	if err != nil {
		return SlotState{}, fmt.Errorf("read slot-state before trial commit: %w", err)
	}
	if !exists || state.SchemaVersion != 2 || state.State != SlotStateTrial || state.ActiveSlot != cfg.ActiveSlot {
		return SlotState{}, errors.New("no matching protected trial to commit")
	}
	if cfg.trialAttemptID != "" && cfg.trialAttemptID != slotTrialAttemptID(state) {
		return SlotState{}, errors.New("slot trial attempt changed before commit")
	}
	decision := slotDecision(state, slotOutcomeCommit)
	decision.BaseVersionAtSwitch = firstNonEmptyString(state.BaseVersionAtSwitch, cfg.BaseVersion)
	decision.LastAttemptID = slotTrialAttemptID(state)
	decision.TrialID = ""
	decision.TrialBootCount = 0
	decision.ActiveAttemptID = ""
	decision.SnapshotDir = ""
	decision.LastFailureCode = ""
	decision.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	var checkErr error
	var check func() error
	if preWriteCheck != nil {
		check = func() error {
			checkErr = preWriteCheck()
			return checkErr
		}
	}
	if err := cfg.Store.replaceSlotState(state, decision, check); err != nil {
		if checkErr != nil {
			return SlotState{}, checkErr
		}
		return SlotState{}, &slotDecisionError{phase: "persist commit decision", cause: err}
	}
	return publishSlotDecision(cfg.Store, decision)
}

func slotTrialAttemptID(state SlotState) string {
	return firstNonEmptyString(state.ActiveAttemptID, state.TrialID, state.LastAttemptID)
}

func syncTrialSnapshot(cfg TrialWatchdogConfig, snapshotDir string, restored bool) error {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = DefaultDataDir
	}
	uid := cfg.ManagerUID
	if uid == 0 && cfg.Store != nil {
		uid = cfg.Store.ExpectedUID
	}
	return syncSlotSnapshot(strings.TrimSpace(snapshotDir), dataDir, uid, restored)
}

func finishColdSlotDecision(in ColdStartArbitrationInput, decision SlotState) (SlotState, *ExecTransition, error) {
	if !in.Store.slotTxnMu.TryLock() {
		return SlotState{}, nil, errors.New("another slot transaction is already in progress")
	}
	defer in.Store.slotTxnMu.Unlock()
	if err := checkColdRecovery(in, decision); err != nil {
		return SlotState{}, nil, err
	}
	// Visibility after rename is not proof of durability. Rewrite and sync
	// the same decision before taking another step, even after a clean read.
	if err := in.Store.replaceSlotState(decision, decision, nil); err != nil {
		return SlotState{}, nil, &slotDecisionError{phase: "re-persist " + decision.Outcome + " decision", cause: err}
	}
	cfg := TrialWatchdogConfig{
		Store:               in.Store,
		RollbackLauncherExe: in.Base.LauncherExecutable,
		RollbackManagerExe:  in.Base.ManagerExecutable,
		BaseVersion:         in.Base.BaseVersion,
	}
	if decision.ActiveSlot == "" {
		// Legacy trials may not record a base version; a new decision fills
		// it from the verified base. Never publish against a replacement base.
		compat := decision
		compat.ActiveSlot = decision.LastRolledBackSlot
		if err := verifyBaseRollbackTargetCompatibility(in.Base.BaseVersion, compat); err != nil {
			return SlotState{}, nil, &slotDecisionError{phase: "verify decided base target", cause: err}
		}
	}
	launcher, _, _, err := verifyRollbackTargetExecutables(cfg, decision.ActiveSlot)
	if err != nil {
		return SlotState{}, nil, &slotDecisionError{phase: "verify decided slot target", cause: err}
	}
	terminal, err := publishSlotDecision(in.Store, decision)
	if err != nil {
		return SlotState{}, nil, err
	}
	return terminal, &ExecTransition{
		Path: launcher,
		Args: cloneArgsOrDefault(in.Args, launcher),
		Env:  buildLauncherExecEnv(in.Environ, in.Base.InstallRoot, in.Base.BaseVersion, terminal.ActiveSlot),
	}, nil
}
