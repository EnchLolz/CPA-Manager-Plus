//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoredSnapshotRequiresExactTargetSet(t *testing.T) {
	data := t.TempDir()
	db, key := []byte("restored"), []byte("secret")
	snap := writeVerifiedSnapshotDir(t, data, "restore", db, key)
	write := func(name string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := syncSlotSnapshot(snap, data, os.Geteuid(), false); err != nil {
		t.Fatal(err)
	}
	write("manager.db", db)
	write("secret.bin", []byte("broken"))
	if err := syncSlotSnapshot(snap, data, os.Geteuid(), true); err == nil {
		t.Fatal("accepted a key with the right size but different contents")
	}
	write("secret.bin", key)
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		write("manager.db"+suffix, nil)
		if err := syncSlotSnapshot(snap, data, os.Geteuid(), true); err == nil {
			t.Fatalf("accepted stale %s", suffix)
		}
		if err := os.Remove(filepath.Join(data, "manager.db"+suffix)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syncSlotSnapshot(snap, data, os.Geteuid(), true); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineRecoveryRequiresExclusiveInstanceAndConfirmation(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-rc.2")
	args := []string{"cpamp-launcher", "slot-recover", "--mode=native", "--home=" + fx.HomeDir}
	hooks := launcherRuntimeHooks{allowNonRoot: true, allowNonLinux: true}
	if err := runLauncherEntrypoint(args, nil, hooks); err == nil || !strings.Contains(err.Error(), "--confirm-stopped") {
		t.Fatalf("missing confirmation: %v", err)
	}
	if err := runSlotRecovery([]string{"--confirm-stopped"}, nil, hooks); err == nil || !strings.Contains(err.Error(), dockerRecoveryUsage) {
		t.Fatalf("implicit Docker recovery: %v", err)
	}
	if err := runSlotRecovery([]string{"--mode=docker", "--confirm-stopped"}, []string{"CPAMP_BASE_INSTALL_ROOT=/another"}, hooks); err == nil || !strings.Contains(err.Error(), "original image root") {
		t.Fatalf("substituted Docker image root: %v", err)
	}
	unlock, err := lockSlotInstance(fx.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := runLauncherEntrypoint(append(args, "--confirm-stopped"), nil, hooks); err == nil || !strings.Contains(err.Error(), "exclusively lock") {
		t.Fatalf("live instance: %v", err)
	}
}
