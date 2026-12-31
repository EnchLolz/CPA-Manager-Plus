package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestColdRecoveryGateDockerNeedsAnEmptyPrivatePIDNamespace(t *testing.T) {
	sys := newFakeSystem(t)
	if err := checkDockerRecoveryProc(sys); err != nil {
		t.Fatalf("empty Docker process domain: %v", err)
	}
	sys.mustSeedDir(t, DefaultProcPath+"/23", RootUID, RootGID, 0o555)
	if err := checkDockerRecoveryProc(sys); err == nil || !strings.Contains(err.Error(), "PID 23") {
		t.Fatalf("residual process: %v", err)
	}
	sys.selfPID = 2
	if err := checkDockerRecoveryProc(sys); err == nil || !strings.Contains(err.Error(), "PID 1") {
		t.Fatalf("non-PID1 launcher accepted: %v", err)
	}
	sys.selfPID = 1
	sys.mustSeedFile(t, DefaultMountInfoPath, []byte("612 600 0:65 / /proc rw - proc proc rw,hidepid=2\n"), RootUID, RootGID, 0o444)
	if err := checkDockerRecoveryProc(sys); err == nil || !strings.Contains(err.Error(), "hidepid") {
		t.Fatalf("filtered procfs accepted: %v", err)
	}
}

func TestColdRecoveryGateSystemdUnitIdentityAndStopPolicy(t *testing.T) {
	const group = "/system.slice/cpamp-custom.service"
	const unit = "cpamp-custom.service"
	gotGroup, gotUnit, err := recoverySystemdCgroup("0::" + group + "\n")
	if err != nil || gotGroup != group || gotUnit != unit {
		t.Fatalf("cgroup lookup = %q %q %v", gotGroup, gotUnit, err)
	}
	if _, _, err := recoverySystemdCgroup("0::/user.slice/session-4.scope\n"); err == nil {
		t.Fatal("scope accepted as a systemd service")
	}
	const props = "Id=" + unit + "\nLoadState=loaded\nMainPID=123\nControlGroup=" + group + "\nKillMode=mixed\nSendSIGKILL=yes\nFinalKillSignal=9\nDelegate=no\n"
	for _, killMode := range []string{"mixed", "control-group"} {
		if err := verifyRecoverySystemdUnit(strings.Replace(props, "mixed", killMode, 1), 123, group, unit); err != nil {
			t.Fatalf("verified unit in %s mode: %v", killMode, err)
		}
	}
	for _, tc := range [][2]string{
		{"MainPID=123", "MainPID=321"},
		{"ControlGroup=" + group, "ControlGroup=/other.slice/cpamp.service"},
		{"Id=" + unit, "Id=other.service"},
		{"KillMode=mixed", "KillMode=process"},
		{"SendSIGKILL=yes", "SendSIGKILL=no"},
		{"FinalKillSignal=9", "FinalKillSignal=15"},
		{"Delegate=no", "Delegate=yes"},
	} {
		if err := verifyRecoverySystemdUnit(strings.Replace(props, tc[0], tc[1], 1), 123, group, unit); err == nil {
			t.Fatalf("accepted %q", tc[1])
		}
	}
}

func TestColdRecoveryGateSystemdCgroupInspectsSubgroups(t *testing.T) {
	root := t.TempDir()
	writeColdRecoveryFixture(t, filepath.Join(root, "cgroup.procs"), "123\n")
	if err := checkRecoveryCgroupMembers(root, 123); err != nil {
		t.Fatalf("self-only domain: %v", err)
	}
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	writeColdRecoveryFixture(t, filepath.Join(child, "cgroup.procs"), "456\n")
	if err := checkRecoveryCgroupMembers(root, 123); err == nil || !strings.Contains(err.Error(), "another process") {
		t.Fatalf("residual subgroup accepted: %v", err)
	}
	writeColdRecoveryFixture(t, filepath.Join(child, "cgroup.procs"), "")
	writeColdRecoveryFixture(t, filepath.Join(root, "cgroup.procs"), "")
	if err := checkRecoveryCgroupMembers(root, 123); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing self accepted: %v", err)
	}
}
