//go:build unix

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestColdRollbackDecisionNeverReplays(t *testing.T) {
	for _, mode := range []string{LauncherModeNative, LauncherModeDocker} {
		t.Run(mode, func(t *testing.T) { checkColdRollbackDecision(t, mode) })
	}
}

func checkColdRollbackDecision(t *testing.T, mode string) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.1")
	store := newTestNativeSlotStore(fx)
	base, err := ResolveBaseInstallation(LauncherCLIOptions{Mode: mode, HomeDir: fx.HomeDir}, os.Geteuid(), func(key string) string {
		if key == "CPAMP_BASE_INSTALL_ROOT" {
			return fx.HomeDir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	const candidate = "v2.0.0-beta.2"
	const attempt = "attempt-0123456789abcdef"
	snapshot := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-offline-recovery", []byte("restored-db"), []byte("restored-key"))
	seed := SlotState{
		SchemaVersion: 2, State: SlotStateTrial, ActiveSlot: candidate, SnapshotDir: snapshot,
		ActiveAttemptID: attempt, LastAttemptID: attempt, BaseVersionAtSwitch: base.BaseVersion,
		SchemaGeneration: 2, PreviousSchemaGeneration: 1,
	}
	if err := store.WriteSlotState(seed); err != nil {
		t.Fatal(err)
	}
	in := ColdStartArbitrationInput{
		Base: base, Store: store, DataDir: fx.DataDir, ManagerUID: os.Geteuid(), ManagerGID: os.Getegid(),
		SelfExePath: base.LauncherExecutable, LogOut: io.Discard, OfflineRecovery: true, ConfirmStopped: true,
	}
	denied := errors.New("interrupted attempt still has a live process")
	in.RecoveryCheck = func(state SlotState) error {
		if state.State != SlotStateTrial || state.TrialBootCount != 0 || state.SnapshotDir != snapshot {
			t.Errorf("gate did not see the original trial: %+v", state)
		}
		return denied
	}
	if plan, err := ArbitrateColdStart(in); plan != nil || !errors.Is(err, denied) {
		t.Fatalf("offline recovery ignored stop gate before boot count: plan=%+v err=%v", plan, err)
	}
	in.RecoveryCheck = func(SlotState) error { return nil }

	// A failed strict v2 barrier must stop before the restore driver runs.
	dbPath := filepath.Join(fx.DataDir, "manager.db")
	if err := os.WriteFile(dbPath, []byte("candidate-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	store.afterRenameSyncHook = func() error { return syscall.ENOTSUP }
	if plan, err := ArbitrateColdStart(in); plan != nil || !errors.Is(err, syscall.ENOTSUP) {
		t.Fatalf("unconfirmed recovery barrier did not stop startup: plan=%+v err=%v", plan, err)
	}
	if got, err := os.ReadFile(dbPath); err != nil || string(got) != "candidate-db" {
		t.Fatalf("restore ran before strict v2 persistence: database=%q err=%v", got, err)
	}

	var sawDecision bool
	store.afterRenameSyncHook = func() error {
		state, _, err := store.ReadSlotStateIfExists()
		if err != nil || state.State != SlotStateDecided {
			return err
		}
		sawDecision = true
		return syscall.EIO
	}
	if plan, err := ArbitrateColdStart(in); plan != nil || !errors.Is(err, syscall.EIO) || !sawDecision {
		t.Fatalf("expected uncertain rollback decision: plan=%+v err=%v", plan, err)
	}
	decision, _, err := store.ReadSlotStateIfExists()
	if err != nil || decision.SchemaVersion != 2 || decision.State != SlotStateDecided || decision.Outcome != slotOutcomeRollback ||
		decision.LastAttemptID != attempt || decision.BaseVersionAtSwitch != base.BaseVersion || decision.LastRolledBackSlot != candidate ||
		decision.ActiveSlot != "" || decision.TrialID != "" || decision.SnapshotDir != "" || decision.TrialBootCount != 0 {
		t.Fatalf("invalid rollback decision projection: %+v err=%v", decision, err)
	}
	if got, err := os.ReadFile(dbPath); err != nil || string(got) != "restored-db" {
		t.Fatalf("decision preceded actual data restore: database=%q err=%v", got, err)
	}
	if tr, _, err := ExecuteTrialRollback(TrialWatchdogConfig{Store: store, ActiveSlot: candidate}, seed, FailureCodeTrialTimeout, io.Discard); tr != nil || err == nil {
		t.Fatalf("a late rollback request was accepted after deciding: transition=%+v err=%v", tr, err)
	}
	if err := WriteSwitchSlotState(store, base.BaseVersion, "", SlotSwitchAction{Kind: SlotSwitchActivate, TargetVersion: candidate}); err == nil {
		t.Fatal("an activation was accepted over a pending decision")
	}
	if err := os.RemoveAll(snapshot); err != nil {
		t.Fatal(err)
	}
	in.RecoveryCheck = func(state SlotState) error {
		if state != decision {
			t.Errorf("gate saw unexpected decision: %+v", state)
		}
		return nil
	}
	// Reading the visible decision is not a substitute for re-syncing it.
	if plan, err := ArbitrateColdStart(in); plan != nil || !errors.Is(err, syscall.EIO) {
		t.Fatalf("published despite failure to re-persist decided state: plan=%+v err=%v", plan, err)
	}
	if state, _, err := store.ReadSlotStateIfExists(); err != nil || state != decision {
		t.Fatalf("lost decision on failed re-sync: state=%+v err=%v", state, err)
	}
	store.afterRenameSyncHook = nil
	if err := os.WriteFile(dbPath, []byte("new-data"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := ArbitrateColdStart(in)
	if err != nil || plan == nil || plan.TrialHold || plan.State.SchemaVersion != 1 || plan.State.State != SlotStateRolledBack || plan.State.Outcome != "" || plan.State.LastAttemptID != attempt {
		t.Fatalf("failed forward-only rollback publication with no snapshot: plan=%+v err=%v", plan, err)
	}
	if b, err := os.ReadFile(dbPath); err != nil || string(b) != "new-data" {
		t.Fatalf("decided recovery rewrote existing data: %q, %v", b, err)
	}
}
