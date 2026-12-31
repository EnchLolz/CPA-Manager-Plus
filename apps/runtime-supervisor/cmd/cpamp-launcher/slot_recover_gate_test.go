//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestColdRecoveryGateConfirmationAndHook(t *testing.T) {
	state := SlotState{State: SlotStateAwaitingGroupExit, PendingSupervisorPGID: 42}
	in := ColdStartArbitrationInput{OfflineRecovery: true}
	if err := checkColdRecovery(in, state); err == nil || !strings.Contains(err.Error(), "--confirm-stopped") {
		t.Fatalf("missing confirmation: %v", err)
	}
	want := errors.New("hook result")
	calls := 0
	in.RecoveryCheck = func(got SlotState) error {
		calls++
		if got.State != state.State || got.PendingSupervisorPGID != state.PendingSupervisorPGID {
			t.Fatalf("hook state = %+v, want %+v", got, state)
		}
		return want
	}
	if err := checkColdRecovery(in, state); err != want || calls != 1 {
		t.Fatalf("hook result = %v, calls = %d", err, calls)
	}
}

func TestColdRecoveryGateRejectsLiveNativeChildRecord(t *testing.T) {
	home := t.TempDir()
	runDir := t.TempDir()
	childRecord := filepath.Join(runDir, "manager.pid")
	writeColdRecoveryFixture(t, childRecord, fmt.Sprintf("pid=%d\nstart=unused\n", os.Getpid()))
	in := ColdStartArbitrationInput{
		OfflineRecovery: true,
		ConfirmStopped:  true,
		Base:            BaseInstallationInfo{Mode: LauncherModeNative, InstallRoot: home},
		DataDir:         home,
		Environ:         []string{"CPAMP_NATIVE_RUN_DIR=" + runDir},
	}
	if err := checkColdRecovery(in, SlotState{State: SlotStateTrial}); err == nil || !strings.Contains(err.Error(), "live or unverifiable PID/process group") {
		t.Fatalf("confirmed recovery ignored a live child PID: %v", err)
	}
	writeColdRecoveryFixture(t, childRecord, "pid=-1\n")
	if err := checkRecoveryPIDRecord(childRecord, false); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("unsafe recovery PID accepted: %v", err)
	}
	paths := nativePathsAndAddrs{RunDir: t.TempDir(), PIDFile: filepath.Join(home, "cpamp.pid")}
	record := fmt.Sprintf("pid=%d\n", os.Getpid())
	writeColdRecoveryFixture(t, paths.PIDFile, record)
	if err := checkRecoveryNativePIDRecords(paths, true); err != nil {
		t.Fatal(err)
	}
	if err := checkRecoveryNativePIDRecords(paths, false); err == nil {
		t.Fatal("offline recovery ignored the live main PID")
	}
	writeColdRecoveryFixture(t, filepath.Join(paths.RunDir, "manager.pid"), record)
	if err := checkRecoveryNativePIDRecords(paths, true); err == nil {
		t.Fatal("ignored live child PID")
	}
}

func TestColdRecoveryGateRejectsBusyEndpoint(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := checkRecoveryEndpoints(context.Background(), []string{ln.Addr().String()}); err == nil || !strings.Contains(err.Error(), "is free") {
		t.Fatalf("busy recovery endpoint accepted: %v", err)
	}
}

func TestColdRecoveryGateProbesManagerMarkerWithoutRetainingIt(t *testing.T) {
	db := filepath.Join(t.TempDir(), "custom.sqlite")
	marker := db + ".manager.lock"
	if err := probeRecoveryManagerLock(db); err != nil {
		t.Fatalf("missing marker: %v", err)
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("probe created a marker: %v", err)
	}
	writeColdRecoveryFixture(t, marker, "")
	f, err := os.OpenFile(marker, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	in := ColdStartArbitrationInput{DataDir: t.TempDir()}
	if err := checkRecoveryDatabases(in, SlotState{State: SlotStateDecided}, map[string]string{recoveryDBEnv: db}); err == nil || !strings.Contains(err.Error(), "ownership lock") {
		t.Fatalf("busy configured Manager DB accepted: %v", err)
	}
	for _, unresolved := range []string{"", "relative.db"} {
		if err := checkRecoveryDatabases(in, SlotState{}, map[string]string{recoveryDBEnv: unresolved}); err == nil {
			t.Fatal("accepted unresolved database override")
		}
	}
	if err := unix.Flock(fd, unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := probeRecoveryManagerLock(db); err != nil {
		t.Fatalf("idle Manager DB: %v", err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("probe retained Manager lock across restore boundary: %v", err)
	}
	if err := os.Link(marker, marker+".alias"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(fd, unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := probeRecoveryManagerLock(db); err == nil || !strings.Contains(err.Error(), "hard-link") {
		t.Fatalf("hard-linked marker accepted: %v", err)
	}
}

func TestColdRecoveryGateProbesSnapshotTargetEvenWhenDatabaseOverrideDiffers(t *testing.T) {
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	snapshot := writeVerifiedSnapshotDir(t, data, "cold-recovery-gate", []byte("snapshot"), []byte("key"))
	marker := filepath.Join(data, "manager.db.manager.lock")
	writeColdRecoveryFixture(t, marker, "")
	f, err := os.OpenFile(marker, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	in := ColdStartArbitrationInput{DataDir: data, ManagerUID: os.Geteuid()}
	env := map[string]string{recoveryDBEnv: filepath.Join(data, "other.sqlite")}
	if err := checkRecoveryDatabases(in, SlotState{SnapshotDir: snapshot}, env); err == nil || !strings.Contains(err.Error(), "ownership lock") {
		t.Fatalf("busy snapshot target accepted: %v", err)
	}
	other := filepath.Join(t.TempDir(), "external.sqlite")
	if err := os.Rename(marker, other+".manager.lock"); err != nil {
		t.Fatal(err)
	}
	env[recoveryDBEnv] = other
	if err := checkRecoveryDatabases(in, SlotState{SnapshotDir: snapshot}, env); err == nil || !strings.Contains(err.Error(), "ownership lock") {
		t.Fatalf("busy secondary database accepted: %v", err)
	}
}

func writeColdRecoveryFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
