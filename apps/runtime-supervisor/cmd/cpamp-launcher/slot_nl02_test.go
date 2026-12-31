//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type nl02ArbitrationFixture struct {
	Base         string
	InstallRoot  string
	BaseLauncher string
	DataDir      string
	SnapshotDir  string
	Store        *SlotStore
	BaseInfo     BaseInstallationInfo
}

func newNL02ArbitrationFixture(t *testing.T, baseVersion string, stagedSlots []string) nl02ArbitrationFixture {
	t.Helper()
	base := t.TempDir()
	registerSlotTempCleanup(t, base)

	installRoot := filepath.Join(base, "install")
	if err := os.MkdirAll(filepath.Join(installRoot, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(installRoot, "share", "cpamp", "release"), 0o755); err != nil {
		t.Fatal(err)
	}
	baseLauncher := filepath.Join(installRoot, "bin", "cpamp-launcher")
	if err := os.WriteFile(baseLauncher, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(installRoot, "share", "cpamp", "provenance.json"),
		[]byte(fmt.Sprintf(`{"version":%q}`, baseVersion)),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(installRoot, "share", "cpamp", "release", "base-abi.json"),
		[]byte(fmt.Sprintf(`{"schema_version":1,"base_epoch":1,"platform":%q}`, ExpectedSlotPlatform())),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(base, "data")
	snapDir := filepath.Join(dataDir, "pre-migrate-snap-1")
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snapDir, "manifest.json"), []byte(`{"snapshot":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cpampRoot := filepath.Join(base, "runtime", "cpamp")
	slotsDir := filepath.Join(cpampRoot, "slots")
	statePath := filepath.Join(cpampRoot, "slot-state.json")
	store := NewSlotStoreWithOwner(cpampRoot, slotsDir, statePath, 1, os.Geteuid(), false)

	for _, ver := range stagedSlots {
		arch, sha := buildSignedSlotArchive(t, slotArchiveBuildOptions{Version: ver})
		if _, _, err := store.StageSlotArchive(bytes.NewReader(arch), ver, sha, int64(len(arch)), nil); err != nil {
			t.Fatalf("stage %s: %v", ver, err)
		}
	}

	baseInfo, err := ResolveBaseInstallation(
		LauncherCLIOptions{Mode: LauncherModeNative, HomeDir: installRoot},
		os.Geteuid(),
		func(string) string { return "" },
	)
	if err != nil {
		t.Fatalf("ResolveBaseInstallation: %v", err)
	}

	return nl02ArbitrationFixture{
		Base:         base,
		InstallRoot:  installRoot,
		BaseLauncher: baseLauncher,
		DataDir:      dataDir,
		SnapshotDir:  snapDir,
		Store:        store,
		BaseInfo:     baseInfo,
	}
}

func TestArbitrateColdStartProtectsUnfinishedTrialUnderBaseGteSlot(t *testing.T) {
	staged := []string{"v2.0.0-beta.1", "v2.0.0-beta.2", "v2.0.0-beta.3"}

	cases := []struct {
		name        string
		baseVersion string
		activeSlot  string
		trialID     string
		withSnap    bool
	}{
		{
			name:        "base_eq_slot_with_snapshot",
			baseVersion: "v2.0.0-beta.2",
			activeSlot:  "v2.0.0-beta.2",
			trialID:     "trial-eq-123",
			withSnap:    true,
		},
		{
			name:        "base_gt_slot_with_snapshot",
			baseVersion: "v2.0.0-beta.3",
			activeSlot:  "v2.0.0-beta.2",
			trialID:     "trial-gt-456",
			withSnap:    true,
		},
		{
			name:        "base_gt_slot_without_snapshot",
			baseVersion: "v2.0.0-beta.3",
			activeSlot:  "v2.0.0-beta.2",
			trialID:     "",
			withSnap:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newNL02ArbitrationFixture(t, tc.baseVersion, staged)
			snapDir := ""
			if tc.withSnap {
				snapDir = fx.SnapshotDir
			}
			initialState := SlotState{
				SchemaVersion:       1,
				State:               SlotStateTrial,
				ActiveSlot:          tc.activeSlot,
				BaseVersionAtSwitch: "v2.0.0-beta.1",
				TrialID:             tc.trialID,
				SnapshotDir:         snapDir,
				SchemaGeneration:    2,
			}
			if err := fx.Store.WriteSlotState(initialState); err != nil {
				t.Fatal(err)
			}

			var logBuf bytes.Buffer
			plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
				Base:        fx.BaseInfo,
				Store:       fx.Store,
				DataDir:     fx.DataDir,
				SelfExePath: fx.BaseLauncher,
				Args:        []string{fx.BaseLauncher, "--mode=native", "--home=" + fx.InstallRoot},
				LogOut:      &logBuf,
			})
			if err == nil || plan != nil {
				t.Fatalf("expected fail-closed error for unfinished trial under Base>=Slot, got plan=%+v err=%v", plan, err)
			}
			errMsg := err.Error()
			if !strings.Contains(errMsg, tc.activeSlot) || !strings.Contains(errMsg, tc.baseVersion) {
				t.Fatalf("expected error to name active slot %s and base version %s, got: %s", tc.activeSlot, tc.baseVersion, errMsg)
			}
			if tc.trialID != "" && !strings.Contains(errMsg, tc.trialID) {
				t.Fatalf("expected error to name trial_id %s, got: %s", tc.trialID, errMsg)
			}
			if tc.withSnap {
				wantCmd := slotRecoveryUsage
				if !strings.Contains(errMsg, wantCmd) {
					t.Fatalf("expected error to include restore guidance %q, got: %s", wantCmd, errMsg)
				}
			} else if !strings.Contains(errMsg, "slot-state.json") {
				t.Fatalf("expected operator inspection guidance when snapshot_dir is empty, got: %s", errMsg)
			}

			// Verify slot-state.json remains trial untouched.
			gotState, exists, readErr := fx.Store.ReadSlotStateIfExists()
			if readErr != nil || !exists {
				t.Fatalf("read slot-state after failed arbitration: exists=%v err=%v", exists, readErr)
			}
			if gotState.State != SlotStateTrial || gotState.ActiveSlot != tc.activeSlot || gotState.TrialID != tc.trialID || gotState.SnapshotDir != snapDir {
				t.Fatalf("slot-state.json must remain untouched as trial, got %+v", gotState)
			}

			// Verify no slot directories were pruned.
			remainingSlots, listErr := fx.Store.ListStagedSlots()
			if listErr != nil {
				t.Fatal(listErr)
			}
			slices.Sort(remainingSlots)
			if !slices.Equal(remainingSlots, staged) {
				t.Fatalf("expected all staged slots %v preserved, got %v", staged, remainingSlots)
			}

			// Verify snapshot directory remains untouched.
			snapBytes, snapErr := os.ReadFile(filepath.Join(fx.SnapshotDir, "manifest.json"))
			if snapErr != nil || string(snapBytes) != `{"snapshot":"keep"}` {
				t.Fatalf("expected snapshot untouched, got %q err=%v", string(snapBytes), snapErr)
			}
		})
	}
}

func TestArbitrateColdStartProtectsRecoveryRequiredWhenBaseReplaced(t *testing.T) {
	staged := []string{"v2.0.0-beta.1", "v2.0.0-beta.2", "v2.0.0-beta.3"}

	cases := []struct {
		name                string
		baseVersion         string
		activeSlot          string
		baseVersionAtSwitch string
		wantErrSubstrings   []string
	}{
		{
			name:                "replaced_semver_base_below_active_slot",
			baseVersion:         "v2.0.0-beta.2",
			activeSlot:          "v2.0.0-beta.3",
			baseVersionAtSwitch: "v2.0.0-beta.1",
			wantErrSubstrings:   []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "v2.0.0-beta.1"},
		},
		{
			name:                "replaced_semver_base_above_active_slot",
			baseVersion:         "v2.0.0-beta.3",
			activeSlot:          "v2.0.0-beta.2",
			baseVersionAtSwitch: "v2.0.0-beta.1",
			wantErrSubstrings:   []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "v2.0.0-beta.1"},
		},
		{
			name:                "replaced_non_semver_base",
			baseVersion:         "dev",
			activeSlot:          "v2.0.0-beta.2",
			baseVersionAtSwitch: "v2.0.0-beta.1",
			wantErrSubstrings:   []string{"v2.0.0-beta.2", "dev", "v2.0.0-beta.1"},
		},
		{
			name:                "empty_base_version_at_switch_with_base_gte_slot",
			baseVersion:         "v2.0.0-beta.3",
			activeSlot:          "v2.0.0-beta.2",
			baseVersionAtSwitch: "",
			wantErrSubstrings:   []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "base_version_at_switch"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newNL02ArbitrationFixture(t, tc.baseVersion, staged)

			initialState := SlotState{
				SchemaVersion:       1,
				State:               SlotStateRecoveryRequired,
				ActiveSlot:          tc.activeSlot,
				PreviousSlot:        "",
				BaseVersionAtSwitch: tc.baseVersionAtSwitch,
				SnapshotDir:         fx.SnapshotDir,
				LastFailureCode:     FailureCodeSnapshotRestoreFailed,
			}
			if err := fx.Store.WriteSlotState(initialState); err != nil {
				t.Fatal(err)
			}

			var logBuf bytes.Buffer
			plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
				Base:          fx.BaseInfo,
				Store:         fx.Store,
				DataDir:       fx.DataDir,
				SelfExePath:   fx.BaseLauncher,
				Args:          []string{fx.BaseLauncher, "--mode=native", "--home=" + fx.InstallRoot},
				LogOut:        &logBuf,
				RecoveryCheck: func(SlotState) error { return nil },
			})
			if err == nil || plan != nil {
				t.Fatalf("expected fail-closed error for recovery_required with replaced base, got plan=%+v err=%v", plan, err)
			}
			errMsg := err.Error()
			wantRestoreCmd := slotRecoveryUsage
			for _, want := range append(tc.wantErrSubstrings, wantRestoreCmd) {
				if !strings.Contains(errMsg, want) {
					t.Fatalf("expected error to contain %q, got: %s", want, errMsg)
				}
			}

			// Verify slot-state.json remains recovery_required untouched.
			gotState, exists, readErr := fx.Store.ReadSlotStateIfExists()
			if readErr != nil || !exists {
				t.Fatalf("read slot-state: exists=%v err=%v", exists, readErr)
			}
			if gotState.State != SlotStateRecoveryRequired || gotState.ActiveSlot != tc.activeSlot ||
				gotState.BaseVersionAtSwitch != tc.baseVersionAtSwitch || gotState.SnapshotDir != fx.SnapshotDir {
				t.Fatalf("expected recovery_required untouched, got %+v", gotState)
			}

			// Verify slots and snapshot remain untouched.
			remainingSlots, listErr := fx.Store.ListStagedSlots()
			if listErr != nil {
				t.Fatal(listErr)
			}
			slices.Sort(remainingSlots)
			if !slices.Equal(remainingSlots, staged) {
				t.Fatalf("expected all staged slots %v preserved, got %v", staged, remainingSlots)
			}
			snapBytes, snapErr := os.ReadFile(filepath.Join(fx.SnapshotDir, "manifest.json"))
			if snapErr != nil || string(snapBytes) != `{"snapshot":"keep"}` {
				t.Fatalf("expected snapshot untouched, got %q err=%v", string(snapBytes), snapErr)
			}
		})
	}
}

func TestArbitrateColdStartRecoveryRequiredWithPreviousSlotSucceedsThenAdoptsBase(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.3")
	store := NewSlotStoreWithOwner(fx.CPAMPRoot, fx.SlotsDir, fx.SlotStatePath, 1, os.Geteuid(), false)
	if err := os.MkdirAll(fx.SlotsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, ver := range []string{"v2.0.0-beta.2", "v2.0.0-beta.3"} {
		arch, sha := buildRealBinarySlotArchive(t, fx.TestSelfExe, ver, slotSubprocessBehavior{})
		if _, _, err := store.StageSlotArchive(bytes.NewReader(arch), ver, sha, int64(len(arch)), nil); err != nil {
			t.Fatalf("stage %s: %v", ver, err)
		}
	}

	baseInfo, err := ResolveBaseInstallation(
		LauncherCLIOptions{Mode: LauncherModeNative, HomeDir: fx.HomeDir},
		os.Geteuid(),
		func(string) string { return "" },
	)
	if err != nil {
		t.Fatalf("ResolveBaseInstallation: %v", err)
	}

	snapDir := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-rec-prev", []byte("restored-db-beta2"), []byte("restored-key-beta2"))
	dbPath := filepath.Join(fx.DataDir, "manager.db")
	keyPath := filepath.Join(fx.DataDir, "secret.bin")
	if err := os.WriteFile(dbPath, []byte("corrupted-beta3-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("corrupted-beta3-key"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.WriteSlotState(SlotState{
		SchemaVersion:       1,
		State:               SlotStateRecoveryRequired,
		ActiveSlot:          "v2.0.0-beta.3",
		PreviousSlot:        "v2.0.0-beta.2",
		BaseVersionAtSwitch: "v2.0.0-beta.1",
		SnapshotDir:         snapDir,
		LastFailureCode:     FailureCodeSnapshotRestoreFailed,
	}); err != nil {
		t.Fatal(err)
	}

	// Pass 1: recovery_required with verified PreviousSlot restores the snapshot,
	// writes rolled_back (ActiveSlot = v2.0.0-beta.2), and transitions to prevLauncher.
	var logBuf1 bytes.Buffer
	plan1, err := ArbitrateColdStart(ColdStartArbitrationInput{
		Base:          baseInfo,
		Store:         store,
		DataDir:       fx.DataDir,
		ManagerUID:    os.Geteuid(),
		SelfExePath:   baseInfo.LauncherExecutable,
		Args:          []string{baseInfo.LauncherExecutable, "--mode=native", "--home=" + fx.HomeDir},
		LogOut:        &logBuf1,
		RecoveryCheck: func(SlotState) error { return nil },
	})
	if err != nil {
		t.Fatalf("pass 1 ArbitrateColdStart failed: %v (log=%s)", err, logBuf1.String())
	}
	if plan1 == nil || plan1.ExecTarget == nil {
		t.Fatalf("expected ExecTarget to previous slot launcher on pass 1, got %+v", plan1)
	}
	prevLauncher := filepath.Join(fx.SlotsDir, "v2.0.0-beta.2", "bin", "cpamp-launcher")
	if plan1.ExecTarget.Path != prevLauncher {
		t.Fatalf("expected ExecTarget.Path=%s, got %s", prevLauncher, plan1.ExecTarget.Path)
	}
	gotState1, exists, readErr := store.ReadSlotStateIfExists()
	if readErr != nil || !exists {
		t.Fatalf("read slot-state after pass 1: exists=%v err=%v", exists, readErr)
	}
	if gotState1.State != SlotStateRolledBack || gotState1.ActiveSlot != "v2.0.0-beta.2" {
		t.Fatalf("expected rolled_back with ActiveSlot=v2.0.0-beta.2 after pass 1, got %+v", gotState1)
	}
	gotDB, _ := os.ReadFile(dbPath)
	gotKey, _ := os.ReadFile(keyPath)
	if string(gotDB) != "restored-db-beta2" || string(gotKey) != "restored-key-beta2" {
		t.Fatalf("expected snapshot contents restored after pass 1, got db=%q key=%q", string(gotDB), string(gotKey))
	}
	// Pass 1 must not prune slots yet.
	slotsAfterPass1, listErr := store.ListStagedSlots()
	if listErr != nil {
		t.Fatal(listErr)
	}
	slices.Sort(slotsAfterPass1)
	if !slices.Equal(slotsAfterPass1, []string{"v2.0.0-beta.2", "v2.0.0-beta.3"}) {
		t.Fatalf("expected both slots preserved after pass 1, got %v", slotsAfterPass1)
	}

	// Pass 2: after rollback settled into rolled_back (ActiveSlot=v2.0.0-beta.2),
	// Base (v2.0.0-beta.3) >= ActiveSlot resets slot-state.json to none, prunes
	// superseded slots (<= v2.0.0-beta.3), and adopts Base!
	var logBuf2 bytes.Buffer
	plan2, err := ArbitrateColdStart(ColdStartArbitrationInput{
		Base:        baseInfo,
		Store:       store,
		DataDir:     fx.DataDir,
		ManagerUID:  os.Geteuid(),
		SelfExePath: prevLauncher,
		Args:        []string{prevLauncher, "--mode=native", "--home=" + fx.HomeDir},
		Environ:     []string{"CPAMP_ACTIVE_SLOT=v2.0.0-beta.2"},
		LogOut:      &logBuf2,
	})
	if err != nil {
		t.Fatalf("pass 2 ArbitrateColdStart failed: %v (log=%s)", err, logBuf2.String())
	}
	if plan2 == nil || plan2.ActiveSlot != "" || plan2.RunningVersion != "v2.0.0-beta.3" {
		t.Fatalf("expected pass 2 to adopt Base v2.0.0-beta.3, got %+v", plan2)
	}
	if plan2.ExecTarget == nil || plan2.ExecTarget.Path != baseInfo.LauncherExecutable {
		t.Fatalf("expected pass 2 launched from prevLauncher to re-exec into Base launcher %s, got %+v", baseInfo.LauncherExecutable, plan2.ExecTarget)
	}
	gotState2, exists2, readErr2 := store.ReadSlotStateIfExists()
	if readErr2 != nil || !exists2 || gotState2.State != SlotStateNone || gotState2.ActiveSlot != "" {
		t.Fatalf("expected slot-state reset to none after pass 2, got exists=%v state=%+v err=%v", exists2, gotState2, readErr2)
	}
	slotsAfterPass2, listErr2 := store.ListStagedSlots()
	if listErr2 != nil {
		t.Fatal(listErr2)
	}
	if len(slotsAfterPass2) != 0 {
		t.Fatalf("expected all superseded slots <= v2.0.0-beta.3 pruned after pass 2, got %v", slotsAfterPass2)
	}
}

func TestArbitrateColdStartRecoveryRequiredWithPreviousSlotInvalidSnapshotFailsClosed(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.3")
	store := NewSlotStoreWithOwner(fx.CPAMPRoot, fx.SlotsDir, fx.SlotStatePath, 1, os.Geteuid(), false)
	if err := os.MkdirAll(fx.SlotsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, ver := range []string{"v2.0.0-beta.2", "v2.0.0-beta.3"} {
		arch, sha := buildRealBinarySlotArchive(t, fx.TestSelfExe, ver, slotSubprocessBehavior{})
		if _, _, err := store.StageSlotArchive(bytes.NewReader(arch), ver, sha, int64(len(arch)), nil); err != nil {
			t.Fatalf("stage %s: %v", ver, err)
		}
	}

	baseInfo, err := ResolveBaseInstallation(
		LauncherCLIOptions{Mode: LauncherModeNative, HomeDir: fx.HomeDir},
		os.Geteuid(),
		func(string) string { return "" },
	)
	if err != nil {
		t.Fatalf("ResolveBaseInstallation: %v", err)
	}

	badSnapDir := filepath.Join(fx.DataDir, "bad-snap")
	if err := os.MkdirAll(badSnapDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badSnapDir, "manifest.json"), []byte(`{"invalid":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.WriteSlotState(SlotState{
		SchemaVersion:       1,
		State:               SlotStateRecoveryRequired,
		ActiveSlot:          "v2.0.0-beta.3",
		PreviousSlot:        "v2.0.0-beta.2",
		BaseVersionAtSwitch: "v2.0.0-beta.1",
		SnapshotDir:         badSnapDir,
		LastFailureCode:     FailureCodeSnapshotRestoreFailed,
	}); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
		Base:          baseInfo,
		Store:         store,
		DataDir:       fx.DataDir,
		ManagerUID:    os.Geteuid(),
		SelfExePath:   baseInfo.LauncherExecutable,
		Args:          []string{baseInfo.LauncherExecutable, "--mode=native", "--home=" + fx.HomeDir},
		LogOut:        &logBuf,
		RecoveryCheck: func(SlotState) error { return nil },
	})
	if err == nil || plan != nil {
		t.Fatalf("expected fail-closed error for invalid snapshot under recovery_required, got plan=%+v err=%v", plan, err)
	}
	gotState, exists, readErr := store.ReadSlotStateIfExists()
	if readErr != nil || !exists {
		t.Fatalf("read slot-state: exists=%v err=%v", exists, readErr)
	}
	if gotState.State != SlotStateRecoveryRequired || gotState.ActiveSlot != "v2.0.0-beta.3" || gotState.PreviousSlot != "v2.0.0-beta.2" || gotState.SnapshotDir != badSnapDir {
		t.Fatalf("expected recovery_required and snapshot_dir preserved, got %+v", gotState)
	}
	snapBytes, snapErr := os.ReadFile(filepath.Join(badSnapDir, "manifest.json"))
	if snapErr != nil || string(snapBytes) != `{"invalid":true}` {
		t.Fatalf("expected invalid snapshot directory left untouched, got %q err=%v", string(snapBytes), snapErr)
	}
}

func TestArbitrateColdStartProtectsTrialRollbackWhenBaseReplaced(t *testing.T) {
	cases := []struct {
		name              string
		baseVersion       string
		activeSlot        string
		baseAtSwitch      string
		trialBootCount    int
		corruptActiveSlot bool
		wantSubstrings    []string
	}{
		{
			name:           "boot_loop_replaced_lower_semver_base",
			baseVersion:    "v2.0.0-beta.2",
			activeSlot:     "v2.0.0-beta.3",
			baseAtSwitch:   "v2.0.0-beta.1",
			trialBootCount: 1,
			wantSubstrings: []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "v2.0.0-beta.1"},
		},
		{
			name:           "boot_loop_replaced_non_semver_base",
			baseVersion:    "dev",
			activeSlot:     "v2.0.0-beta.3",
			baseAtSwitch:   "v2.0.0-beta.1",
			trialBootCount: 1,
			wantSubstrings: []string{"v2.0.0-beta.3", "dev", "v2.0.0-beta.1"},
		},
		{
			name:              "verify_failure_replaced_lower_semver_base",
			baseVersion:       "v2.0.0-beta.2",
			activeSlot:        "v2.0.0-beta.3",
			baseAtSwitch:      "v2.0.0-beta.1",
			trialBootCount:    0,
			corruptActiveSlot: true,
			wantSubstrings:    []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "v2.0.0-beta.1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupSubprocessNativeFixture(t, tc.baseVersion)
			store := NewSlotStoreWithOwner(fx.CPAMPRoot, fx.SlotsDir, fx.SlotStatePath, 1, os.Geteuid(), false)
			if err := os.MkdirAll(fx.SlotsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if !tc.corruptActiveSlot {
				arch, sha := buildRealBinarySlotArchive(t, fx.TestSelfExe, tc.activeSlot, slotSubprocessBehavior{})
				if _, _, err := store.StageSlotArchive(bytes.NewReader(arch), tc.activeSlot, sha, int64(len(arch)), nil); err != nil {
					t.Fatalf("stage %s: %v", tc.activeSlot, err)
				}
			}
			baseInfo, err := ResolveBaseInstallation(
				LauncherCLIOptions{Mode: LauncherModeNative, HomeDir: fx.HomeDir},
				os.Geteuid(),
				func(string) string { return "" },
			)
			if err != nil {
				t.Fatalf("ResolveBaseInstallation: %v", err)
			}

			snapDir := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-trial-snap", []byte("orig-v1-db"), []byte("orig-v1-key"))
			dbPath := filepath.Join(fx.DataDir, "manager.db")
			if err := os.WriteFile(dbPath, []byte("current-trial-db"), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := store.WriteSlotState(SlotState{
				SchemaVersion:       1,
				State:               SlotStateTrial,
				ActiveSlot:          tc.activeSlot,
				PreviousSlot:        "",
				BaseVersionAtSwitch: tc.baseAtSwitch,
				TrialID:             "trial-m1",
				TrialBootCount:      tc.trialBootCount,
				SnapshotDir:         snapDir,
			}); err != nil {
				t.Fatal(err)
			}

			var logBuf bytes.Buffer
			plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
				Base:          baseInfo,
				Store:         store,
				DataDir:       fx.DataDir,
				ManagerUID:    os.Geteuid(),
				SelfExePath:   baseInfo.LauncherExecutable,
				Args:          []string{baseInfo.LauncherExecutable, "--mode=native", "--home=" + fx.HomeDir},
				LogOut:        &logBuf,
				RecoveryCheck: func(SlotState) error { return nil },
			})
			if err == nil || plan != nil {
				t.Fatalf("expected fail-closed error when trial rollback targets replaced base, got plan=%+v err=%v", plan, err)
			}
			wantRestore := slotRecoveryUsage
			for _, want := range append(tc.wantSubstrings, wantRestore) {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("expected error to contain %q, got: %v", want, err)
				}
			}
			// Must not mutate slot-state.json or overwrite current DB with snapshot.
			gotState, exists, readErr := store.ReadSlotStateIfExists()
			if readErr != nil || !exists || gotState.State != SlotStateTrial || gotState.ActiveSlot != tc.activeSlot || gotState.TrialBootCount != tc.trialBootCount {
				t.Fatalf("expected slot-state.json untouched as trial, got exists=%v state=%+v err=%v", exists, gotState, readErr)
			}
			gotDB, _ := os.ReadFile(dbPath)
			if string(gotDB) != "current-trial-db" {
				t.Fatalf("expected snapshot NOT restored when base rollback target mismatch refused, got db=%q", string(gotDB))
			}
		})
	}
}

func TestArbitrateColdStartRolledBackEmptyVsNonEmptyActiveSlot(t *testing.T) {
	t.Run("rolled_back_with_empty_active_slot_adopts_base_without_error", func(t *testing.T) {
		staged := []string{"v2.0.0-beta.2"}
		fx := newNL02ArbitrationFixture(t, "v2.0.0-beta.3", staged)
		if err := fx.Store.WriteSlotState(SlotState{
			SchemaVersion:       1,
			State:               SlotStateRolledBack,
			ActiveSlot:          "",
			BaseVersionAtSwitch: "v2.0.0-beta.1",
			LastRolledBackSlot:  "v2.0.0-beta.2",
		}); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
			Base:        fx.BaseInfo,
			Store:       fx.Store,
			DataDir:     fx.DataDir,
			SelfExePath: fx.BaseLauncher,
			Args:        []string{fx.BaseLauncher, "--mode=native", "--home=" + fx.InstallRoot},
			LogOut:      &logBuf,
		})
		if err != nil {
			t.Fatalf("expected rolled_back with empty ActiveSlot to adopt base cleanly, got err=%v", err)
		}
		if plan.ActiveSlot != "" || plan.RunningVersion != "v2.0.0-beta.3" || plan.ExecTarget != nil {
			t.Fatalf("expected base plan for rolled_back with empty ActiveSlot, got %+v", plan)
		}
	})

	t.Run("rolled_back_with_non_empty_active_slot_under_base_gte_slot_resets_and_prunes", func(t *testing.T) {
		staged := []string{"v2.0.0-beta.2", "v2.0.0-beta.3", "v2.0.0-beta.4"}
		fx := newNL02ArbitrationFixture(t, "v2.0.0-beta.3", staged)
		if err := fx.Store.WriteSlotState(SlotState{
			SchemaVersion:       1,
			State:               SlotStateRolledBack,
			ActiveSlot:          "v2.0.0-beta.2",
			BaseVersionAtSwitch: "v2.0.0-beta.1",
			LastRolledBackSlot:  "v2.0.0-beta.3",
		}); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
			Base:        fx.BaseInfo,
			Store:       fx.Store,
			DataDir:     fx.DataDir,
			SelfExePath: fx.BaseLauncher,
			Args:        []string{fx.BaseLauncher, "--mode=native", "--home=" + fx.InstallRoot},
			LogOut:      &logBuf,
		})
		if err != nil {
			t.Fatalf("expected rolled_back with non-empty ActiveSlot under Base>=Slot to adopt base, got err=%v", err)
		}
		if plan.ActiveSlot != "" || plan.RunningVersion != "v2.0.0-beta.3" {
			t.Fatalf("expected base plan, got %+v", plan)
		}
		gotState, exists, readErr := fx.Store.ReadSlotStateIfExists()
		if readErr != nil || !exists || gotState.State != SlotStateNone || gotState.ActiveSlot != "" {
			t.Fatalf("expected slot-state reset to none, got exists=%v state=%+v err=%v", exists, gotState, readErr)
		}
		remaining, listErr := fx.Store.ListStagedSlots()
		if listErr != nil {
			t.Fatal(listErr)
		}
		if !slices.Equal(remaining, []string{"v2.0.0-beta.4"}) {
			t.Fatalf("expected slots <= v2.0.0-beta.3 pruned and v2.0.0-beta.4 kept, got %v", remaining)
		}
	})
}

func TestArbitrateColdStartCommittedBaseGteSlotStillAdoptsAndPrunes(t *testing.T) {
	staged := []string{"v2.0.0-beta.1", "v2.0.0-beta.2", "v2.0.0-beta.3"}
	fx := newNL02ArbitrationFixture(t, "v2.0.0-beta.2", staged)

	if err := fx.Store.WriteSlotState(SlotState{
		SchemaVersion:       1,
		State:               SlotStateCommitted,
		ActiveSlot:          "v2.0.0-beta.2",
		BaseVersionAtSwitch: "v2.0.0-beta.1",
	}); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	plan, err := ArbitrateColdStart(ColdStartArbitrationInput{
		Base:        fx.BaseInfo,
		Store:       fx.Store,
		DataDir:     fx.DataDir,
		SelfExePath: fx.BaseLauncher,
		Args:        []string{fx.BaseLauncher, "--mode=native", "--home=" + fx.InstallRoot},
		LogOut:      &logBuf,
	})
	if err != nil {
		t.Fatalf("expected committed Base>=Slot to adopt base cleanly, got err=%v", err)
	}
	if plan.ActiveSlot != "" || plan.ExecTarget != nil {
		t.Fatalf("expected base adoption without re-exec, got active=%q exec=%+v", plan.ActiveSlot, plan.ExecTarget)
	}

	gotState, exists, readErr := fx.Store.ReadSlotStateIfExists()
	if readErr != nil || !exists || gotState.State != SlotStateNone || gotState.ActiveSlot != "" {
		t.Fatalf("expected slot-state reset to none, got exists=%v state=%+v err=%v", exists, gotState, readErr)
	}
	remainingSlots, listErr := fx.Store.ListStagedSlots()
	if listErr != nil {
		t.Fatal(listErr)
	}
	if !slices.Equal(remainingSlots, []string{"v2.0.0-beta.3"}) {
		t.Fatalf("expected slots <= v2.0.0-beta.2 pruned and v2.0.0-beta.3 kept, got %v", remainingSlots)
	}
}

func allocateDeadPIDForTest(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start ephemeral child for dead PID: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait ephemeral child: %v", err)
	}
	return pid
}

func TestCheckNativeUpgradeSwapLock(t *testing.T) {
	t.Run("no_upgrade_lock_allows_launch", func(t *testing.T) {
		home := t.TempDir()
		if err := checkNativeUpgradeSwapLock(home); err != nil {
			t.Fatalf("expected nil when .upgrade.lock is absent, got %v", err)
		}
	})

	t.Run("lock_dir_without_swapping_marker_allows_launch", func(t *testing.T) {
		home := t.TempDir()
		lockDir := filepath.Join(home, ".upgrade.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkNativeUpgradeSwapLock(home); err != nil {
			t.Fatalf("expected nil when swapping marker is absent, got %v", err)
		}
	})

	t.Run("swapping_with_live_pid_fails_closed_as_active", func(t *testing.T) {
		home := t.TempDir()
		lockDir := filepath.Join(home, ".upgrade.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "swapping"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := checkNativeUpgradeSwapLock(home)
		if err == nil {
			t.Fatalf("expected error for active swap with live PID")
		}
		want := fmt.Sprintf("upgrade directory swap is active (pid %d)", os.Getpid())
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected error containing %q, got %v", want, err)
		}
	})

	t.Run("swapping_with_dead_pid_and_backup_fails_closed_naming_artifact", func(t *testing.T) {
		home := t.TempDir()
		lockDir := filepath.Join(home, ".upgrade.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatal(err)
		}
		backupDir := filepath.Join(home, ".upgrade-backup.12345")
		if err := os.MkdirAll(backupDir, 0o755); err != nil {
			t.Fatal(err)
		}
		deadPID := allocateDeadPIDForTest(t)
		if err := os.WriteFile(filepath.Join(lockDir, "swapping"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "pid"), []byte(strconv.Itoa(deadPID)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := checkNativeUpgradeSwapLock(home)
		if err == nil {
			t.Fatalf("expected fail-closed error when swapping marker exists with dead PID")
		}
		for _, want := range []string{strconv.Itoa(deadPID), ".upgrade-backup.12345", "slot-state.json", lockDir} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected error to contain %q, got %v", want, err)
			}
		}
	})

	t.Run("swapping_with_dead_pid_without_backup_still_fails_closed", func(t *testing.T) {
		home := t.TempDir()
		lockDir := filepath.Join(home, ".upgrade.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatal(err)
		}
		deadPID := allocateDeadPIDForTest(t)
		if err := os.WriteFile(filepath.Join(lockDir, "swapping"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir, "pid"), []byte(strconv.Itoa(deadPID)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := checkNativeUpgradeSwapLock(home)
		if err == nil {
			t.Fatalf("expected fail-closed error when swapping marker exists with dead PID and no backup dir")
		}
		for _, want := range []string{strconv.Itoa(deadPID), "interrupted or failed-rollback", "slot-state.json", lockDir} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected error to contain %q, got %v", want, err)
			}
		}
	})

	t.Run("symlinked_upgrade_lock_dir_without_swapping_fails_closed", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "real-upgrade-lock")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(home, ".upgrade.lock")); err != nil {
			t.Fatal(err)
		}
		err := checkNativeUpgradeSwapLock(home)
		if err == nil {
			t.Fatalf("expected fail-closed error for symlinked .upgrade.lock even without swapping marker")
		}
		if !strings.Contains(err.Error(), ".upgrade.lock") {
			t.Fatalf("expected error to name .upgrade.lock, got %v", err)
		}
	})

	t.Run("regular_file_upgrade_lock_path_fails_closed", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, ".upgrade.lock"), []byte("not-a-dir\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkNativeUpgradeSwapLock(home); err == nil {
			t.Fatalf("expected fail-closed error for non-directory .upgrade.lock path")
		}
	})

	t.Run("symlinked_or_malformed_swapping_or_pid_fails_closed", func(t *testing.T) {
		// Symlinked swapping marker
		home1 := t.TempDir()
		lockDir1 := filepath.Join(home1, ".upgrade.lock")
		if err := os.MkdirAll(lockDir1, 0o700); err != nil {
			t.Fatal(err)
		}
		realMarker := filepath.Join(home1, "real-marker")
		if err := os.WriteFile(realMarker, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realMarker, filepath.Join(lockDir1, "swapping")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir1, "pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkNativeUpgradeSwapLock(home1); err == nil {
			t.Fatalf("expected fail-closed error for symlinked swapping marker")
		}

		// Malformed pid file
		home2 := t.TempDir()
		lockDir2 := filepath.Join(home2, ".upgrade.lock")
		if err := os.MkdirAll(lockDir2, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir2, "swapping"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir2, "pid"), []byte("not-a-pid\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkNativeUpgradeSwapLock(home2); err == nil {
			t.Fatalf("expected fail-closed error for malformed pid file")
		}

		// Symlinked pid file
		home3 := t.TempDir()
		lockDir3 := filepath.Join(home3, ".upgrade.lock")
		if err := os.MkdirAll(lockDir3, 0o700); err != nil {
			t.Fatal(err)
		}
		realPID := filepath.Join(home3, "real-pid")
		if err := os.WriteFile(realPID, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockDir3, "swapping"), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realPID, filepath.Join(lockDir3, "pid")); err != nil {
			t.Fatal(err)
		}
		if err := checkNativeUpgradeSwapLock(home3); err == nil {
			t.Fatalf("expected fail-closed error for symlinked pid file")
		}
	})
}

func TestExecuteTrialRollbackEnforcesBaseCompatibilityOnFirstBoot(t *testing.T) {
	cases := []struct {
		name                string
		baseVersion         string
		activeSlot          string
		baseVersionAtSwitch string
		wantSubstrings      []string
	}{
		{
			name:                "replaced_lower_semver_base_on_first_boot",
			baseVersion:         "v2.0.0-beta.2",
			activeSlot:          "v2.0.0-beta.3",
			baseVersionAtSwitch: "v2.0.0-beta.1",
			wantSubstrings:      []string{"v2.0.0-beta.3", "v2.0.0-beta.2", "v2.0.0-beta.1"},
		},
		{
			name:                "replaced_dev_base_on_first_boot",
			baseVersion:         "dev",
			activeSlot:          "v2.0.0-beta.3",
			baseVersionAtSwitch: "v2.0.0-beta.1",
			wantSubstrings:      []string{"v2.0.0-beta.3", "dev", "v2.0.0-beta.1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newNL02ArbitrationFixture(t, tc.baseVersion, []string{tc.activeSlot})
			dbPath := filepath.Join(fx.DataDir, "manager.db")
			keyPath := filepath.Join(fx.DataDir, "manager.key")
			if err := os.WriteFile(dbPath, []byte("current-trial-db"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(keyPath, []byte("current-trial-key"), 0o600); err != nil {
				t.Fatal(err)
			}

			initialState := SlotState{
				SchemaVersion:            1,
				State:                    SlotStateTrial,
				ActiveSlot:               tc.activeSlot,
				PreviousSlot:             "",
				BaseVersionAtSwitch:      tc.baseVersionAtSwitch,
				TrialID:                  "trial-first-boot-1",
				TrialBootCount:           0,
				SnapshotDir:              fx.SnapshotDir,
				SchemaGeneration:         2,
				PreviousSchemaGeneration: 1,
			}
			if err := fx.Store.WriteSlotState(initialState); err != nil {
				t.Fatal(err)
			}

			// Direct call to ExecuteTrialRollback (matching pre-supervision / watchdog failure on first boot
			// when TrialBootCount == 0 and slot verification passed).
			var logBuf bytes.Buffer
			tr, st, err := ExecuteTrialRollback(TrialWatchdogConfig{
				Store:               fx.Store,
				ActiveSlot:          tc.activeSlot,
				DataDir:             fx.DataDir,
				ManagerUID:          os.Geteuid(),
				ManagerGID:          os.Getegid(),
				RollbackLauncherExe: fx.BaseLauncher,
				RollbackManagerExe:  filepath.Join(fx.InstallRoot, "bin", "cpamp"),
				BaseInstallRoot:     fx.InstallRoot,
				BaseVersion:         tc.baseVersion,
			}, initialState, FailureCodeTrialTimeout, &logBuf)
			if err == nil || tr != nil {
				t.Fatalf("expected fail-closed base compatibility error, got tr=%+v st=%+v err=%v", tr, st, err)
			}
			for _, sub := range tc.wantSubstrings {
				if !strings.Contains(err.Error(), sub) {
					t.Fatalf("expected error to contain %q, got: %s", sub, err.Error())
				}
			}
			wantCmd := slotRecoveryUsage
			if !strings.Contains(err.Error(), wantCmd) {
				t.Fatalf("expected error to contain recovery command %q, got: %s", wantCmd, err.Error())
			}

			// Verify slot-state.json remains completely untouched (NOT mutated to recovery_required or rolled_back).
			gotState, exists, readErr := fx.Store.ReadSlotStateIfExists()
			if readErr != nil || !exists {
				t.Fatalf("read slot-state after refused rollback: exists=%v err=%v", exists, readErr)
			}
			if gotState.State != SlotStateTrial || gotState.ActiveSlot != tc.activeSlot || gotState.TrialBootCount != 0 || gotState.SnapshotDir != fx.SnapshotDir {
				t.Fatalf("expected slot-state.json untouched as trial (TrialBootCount=0), got %+v", gotState)
			}

			// Verify DB, key, and snapshot remain completely untouched.
			if dbRaw, err := os.ReadFile(dbPath); err != nil || string(dbRaw) != "current-trial-db" {
				t.Fatalf("expected DB file untouched, got %q err=%v", string(dbRaw), err)
			}
			if keyRaw, err := os.ReadFile(keyPath); err != nil || string(keyRaw) != "current-trial-key" {
				t.Fatalf("expected key file untouched, got %q err=%v", string(keyRaw), err)
			}
			if snapRaw, err := os.ReadFile(filepath.Join(fx.SnapshotDir, "manifest.json")); err != nil || string(snapRaw) != `{"snapshot":"keep"}` {
				t.Fatalf("expected snapshot untouched, got %q err=%v", string(snapRaw), err)
			}
		})
	}
}

func replaceEnvVarForTest(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func TestSupervisorCommitDecisionSurvivesSyncFailureWithReplacedBase(t *testing.T) {
	cases := []struct {
		name                string
		baseVersion         string
		activeSlot          string
		baseVersionAtSwitch string
	}{
		{
			name:                "replaced_lower_semver_base",
			baseVersion:         "v2.0.0-beta.2",
			activeSlot:          "v2.0.0-beta.3",
			baseVersionAtSwitch: "v2.0.0-beta.1",
		},
		{
			name:                "replaced_dev_base",
			baseVersion:         "dev",
			activeSlot:          "v2.0.0-beta.3",
			baseVersionAtSwitch: "v2.0.0-beta.1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupSubprocessNativeFixture(t, tc.baseVersion)
			store := newTestNativeSlotStore(fx)

			slotArchive, slotSHA := buildRealBinarySlotArchive(t, fx.TestSelfExe, tc.activeSlot, slotSubprocessBehavior{})
			if _, _, err := store.StageSlotArchive(bytes.NewReader(slotArchive), tc.activeSlot, slotSHA, int64(len(slotArchive)), nil); err != nil {
				t.Fatal(err)
			}
			snapDir := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-post-rename-replaced-base", []byte("clean-pre-trial-db"), []byte("clean-pre-trial-key"))
			dbPath := filepath.Join(fx.DataDir, "manager.db")
			keyPath := filepath.Join(fx.DataDir, "secret.bin")
			if err := os.WriteFile(dbPath, []byte("mutated-during-trial-db"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(keyPath, []byte("mutated-during-trial-key"), 0o600); err != nil {
				t.Fatal(err)
			}

			const wantAttempt = "attempt-post-rename-replaced-base"
			if err := store.WriteSlotState(SlotState{
				SchemaVersion:            2,
				State:                    SlotStateTrial,
				ActiveSlot:               tc.activeSlot,
				PreviousSlot:             "",
				BaseVersionAtSwitch:      tc.baseVersionAtSwitch,
				TrialID:                  "trial-post-rename-replaced",
				TrialBootCount:           1,
				ActiveAttemptID:          wantAttempt,
				LastAttemptID:            wantAttempt,
				SnapshotDir:              snapDir,
				SchemaGeneration:         2,
				PreviousSchemaGeneration: 1,
			}); err != nil {
				t.Fatal(err)
			}

			var failedOnce atomic.Bool
			var sawRenamedEmptySnapshot atomic.Bool
			store.afterRenameSyncHook = func() error {
				if failedOnce.CompareAndSwap(false, true) {
					onDisk, exists, rErr := store.ReadSlotStateIfExists()
					if rErr == nil && exists && onDisk.State == SlotStateDecided && onDisk.Outcome == slotOutcomeCommit && onDisk.SnapshotDir == "" {
						sawRenamedEmptySnapshot.Store(true)
					}
					return errors.New("simulated cpamp directory fsync EIO after rename")
				}
				return nil
			}

			holdLogFile := filepath.Join(t.TempDir(), "mgr-hold.log")
			logs := &lockedBufferWriter{buf: &bytes.Buffer{}}
			cfg := buildTrialSupervisorTestConfig(t, fx, store, tc.activeSlot, holdLogFile, logs)
			cfg.BaseVersion = tc.baseVersion
			cfg.Trial.BaseVersion = tc.baseVersion
			cfg.SupervisorSpec.Env = replaceEnvVarForTest(cfg.SupervisorSpec.Env, "CPAMP_BASE_VERSION", tc.baseVersion)
			cfg.ManagerSpec.Env = replaceEnvVarForTest(cfg.ManagerSpec.Env, "CPAMP_BASE_VERSION", tc.baseVersion)
			cfg.IngressSpec.Env = replaceEnvVarForTest(cfg.IngressSpec.Env, "CPAMP_BASE_VERSION", tc.baseVersion)
			cfg.BaseEnviron = replaceEnvVarForTest(cfg.BaseEnviron, "CPAMP_BASE_VERSION", tc.baseVersion)
			cfg.Trial.BaseEnviron = replaceEnvVarForTest(cfg.Trial.BaseEnviron, "CPAMP_BASE_VERSION", tc.baseVersion)

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tr, err := RunSupervisorWithSlotTransition(ctx, cfg)
			if err == nil || tr != nil {
				t.Fatalf("expected fail-closed error on decision sync failure with replaced base, got tr=%+v err=%v\nlogs:\n%s", tr, err, logs.String())
			}
			if !sawRenamedEmptySnapshot.Load() {
				t.Fatal("expected sync hook to observe renamed decision with no replay data")
			}

			// The decision preserves the commit projection and contains no replay data.
			finalSt, exists, readErr := store.ReadSlotStateIfExists()
			if readErr != nil || !exists {
				t.Fatalf("read final slot-state: exists=%v err=%v", exists, readErr)
			}
			if finalSt.SchemaVersion != 2 || finalSt.State != SlotStateDecided || finalSt.Outcome != slotOutcomeCommit ||
				finalSt.ActiveSlot != tc.activeSlot ||
				finalSt.SnapshotDir != "" ||
				finalSt.BaseVersionAtSwitch != tc.baseVersionAtSwitch ||
				finalSt.LastFailureCode != "" ||
				finalSt.LastAttemptID != wantAttempt {
				t.Fatalf("expected commit decision preserving original base version and attempt, got %+v", finalSt)
			}

			// 2. Verify Manager DB and key were NOT restored against the wrong Base.
			if gotDB, err := os.ReadFile(dbPath); err != nil || string(gotDB) != "mutated-during-trial-db" {
				t.Fatalf("expected manager.db untouched (not restored onto replaced base), got %q err=%v", string(gotDB), err)
			}
			if gotKey, err := os.ReadFile(keyPath); err != nil || string(gotKey) != "mutated-during-trial-key" {
				t.Fatalf("expected secret.bin untouched (not restored onto replaced base), got %q err=%v", string(gotKey), err)
			}

			// Restart must re-persist the same decision before publishing the terminal.
			baseInfo, err := ResolveBaseInstallation(
				LauncherCLIOptions{Mode: LauncherModeNative, HomeDir: fx.HomeDir},
				os.Geteuid(),
				func(string) string { return "" },
			)
			if err != nil {
				t.Fatalf("ResolveBaseInstallation: %v", err)
			}
			var arbLog bytes.Buffer
			plan, arbErr := ArbitrateColdStart(ColdStartArbitrationInput{
				Base:          baseInfo,
				Store:         store,
				DataDir:       fx.DataDir,
				ManagerUID:    os.Geteuid(),
				SelfExePath:   baseInfo.LauncherExecutable,
				Args:          []string{baseInfo.LauncherExecutable, "--mode=native", "--home=" + fx.HomeDir},
				LogOut:        &arbLog,
				RecoveryCheck: func(SlotState) error { return nil },
			})
			if arbErr != nil || plan == nil || plan.ExecTarget == nil || plan.ActiveSlot != tc.activeSlot || plan.TrialHold {
				t.Fatalf("expected cold start to finish commit and exec the verified slot, got plan=%+v err=%v", plan, arbErr)
			}
			afterSt, exists, readErr := store.ReadSlotStateIfExists()
			if readErr != nil || !exists || afterSt.SchemaVersion != 1 || afterSt.State != SlotStateCommitted || afterSt.Outcome != "" || afterSt.LastAttemptID != wantAttempt {
				t.Fatalf("expected published commit, got exists=%v state=%+v err=%v", exists, afterSt, readErr)
			}
			remainingSlots, listErr := store.ListStagedSlots()
			if listErr != nil {
				t.Fatal(listErr)
			}
			if !slices.Contains(remainingSlots, tc.activeSlot) {
				t.Fatalf("expected active slot %s not pruned after second cold-start refusal, got %v", tc.activeSlot, remainingSlots)
			}
		})
	}
}

func TestSupervisorPreReleaseChildFailureWithReplacedBasePreservesTrial(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.2")
	store := newTestNativeSlotStore(fx)

	const activeSlot = "v2.0.0-beta.3"
	slotArchive, slotSHA := buildRealBinarySlotArchive(t, fx.TestSelfExe, activeSlot, slotSubprocessBehavior{
		CrashManagerDuringSoakAfterMS: 20,
	})
	if _, _, err := store.StageSlotArchive(bytes.NewReader(slotArchive), activeSlot, slotSHA, int64(len(slotArchive)), nil); err != nil {
		t.Fatal(err)
	}
	snapDir := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-child-fail-replaced-base", []byte("clean-pre-trial-db"), []byte("clean-pre-trial-key"))
	dbPath := filepath.Join(fx.DataDir, "manager.db")
	keyPath := filepath.Join(fx.DataDir, "secret.bin")
	if err := os.WriteFile(dbPath, []byte("mutated-during-trial-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("mutated-during-trial-key"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.WriteSlotState(SlotState{
		SchemaVersion:            2,
		State:                    SlotStateTrial,
		ActiveSlot:               activeSlot,
		PreviousSlot:             "",
		BaseVersionAtSwitch:      "v2.0.0-beta.1",
		TrialID:                  "trial-child-fail-replaced",
		TrialBootCount:           1,
		ActiveAttemptID:          "attempt-child-fail-replaced",
		LastAttemptID:            "attempt-child-fail-replaced",
		SnapshotDir:              snapDir,
		SchemaGeneration:         2,
		PreviousSchemaGeneration: 1,
	}); err != nil {
		t.Fatal(err)
	}
	beforeRaw, err := os.ReadFile(fx.SlotStatePath)
	if err != nil {
		t.Fatal(err)
	}

	holdLogFile := filepath.Join(t.TempDir(), "mgr-hold.log")
	logs := &lockedBufferWriter{buf: &bytes.Buffer{}}
	cfg := buildTrialSupervisorTestConfig(t, fx, store, activeSlot, holdLogFile, logs)
	cfg.BaseVersion = "v2.0.0-beta.2"
	cfg.Trial.BaseVersion = "v2.0.0-beta.2"
	cfg.Timings.TrialStabilizationWindow = 400 * time.Millisecond
	cfg.SupervisorSpec.Env = replaceEnvVarForTest(cfg.SupervisorSpec.Env, "CPAMP_BASE_VERSION", "v2.0.0-beta.2")
	cfg.ManagerSpec.Env = replaceEnvVarForTest(cfg.ManagerSpec.Env, "CPAMP_BASE_VERSION", "v2.0.0-beta.2")
	cfg.IngressSpec.Env = replaceEnvVarForTest(cfg.IngressSpec.Env, "CPAMP_BASE_VERSION", "v2.0.0-beta.2")
	cfg.BaseEnviron = replaceEnvVarForTest(cfg.BaseEnviron, "CPAMP_BASE_VERSION", "v2.0.0-beta.2")
	cfg.Trial.BaseEnviron = replaceEnvVarForTest(cfg.Trial.BaseEnviron, "CPAMP_BASE_VERSION", "v2.0.0-beta.2")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tr, err := RunSupervisorWithSlotTransition(ctx, cfg)
	if err == nil || tr != nil {
		t.Fatalf("expected fail-closed base compatibility error on child failure during soak, got tr=%+v err=%v\nlogs:\n%s", tr, err, logs.String())
	}
	if !strings.Contains(err.Error(), "v2.0.0-beta.1") || !strings.Contains(err.Error(), "v2.0.0-beta.2") {
		t.Fatalf("expected error naming base_version_at_switch and current base version, got: %v", err)
	}

	// On-disk trial state, DB, key, and snapshot must remain completely untouched byte-for-byte.
	afterRaw, err := os.ReadFile(fx.SlotStatePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterRaw, beforeRaw) {
		t.Fatalf("expected slot-state.json preserved byte-for-byte as trial:\nbefore:\n%s\nafter:\n%s", string(beforeRaw), string(afterRaw))
	}
	if gotDB, err := os.ReadFile(dbPath); err != nil || string(gotDB) != "mutated-during-trial-db" {
		t.Fatalf("expected manager.db untouched, got %q err=%v", string(gotDB), err)
	}
	if gotKey, err := os.ReadFile(keyPath); err != nil || string(gotKey) != "mutated-during-trial-key" {
		t.Fatalf("expected secret.bin untouched, got %q err=%v", string(gotKey), err)
	}
	if gotSnapDB, err := os.ReadFile(filepath.Join(snapDir, "database")); err != nil || string(gotSnapDB) != "clean-pre-trial-db" {
		t.Fatalf("expected snapshot database untouched, got %q err=%v", string(gotSnapDB), err)
	}
	if gotSnapKey, err := os.ReadFile(filepath.Join(snapDir, "data-key")); err != nil || string(gotSnapKey) != "clean-pre-trial-key" {
		t.Fatalf("expected snapshot data-key untouched, got %q err=%v", string(gotSnapKey), err)
	}
}
