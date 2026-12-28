//go:build windows

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateDirAndACL(t *testing.T) {
	base := t.TempDir()
	privDir := filepath.Join(base, "private")
	if err := ensureWindowsPrivateDir(privDir); err != nil {
		t.Fatalf("ensureWindowsPrivateDir: %v", err)
	}

	sd, err := windows.GetNamedSecurityInfo(
		privDir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo: %v", err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control: %v", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected protected DACL on %s, got control=0x%x", privDir, ctrl)
	}

	// Verify reparse point (junction) is rejected.
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	junction := filepath.Join(base, "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable in test environment: %v (%s)", err, string(out))
	}
	if err := ensureWindowsPrivateDir(junction); err == nil {
		t.Fatalf("expected ensureWindowsPrivateDir to reject junction %s", junction)
	}
	if err := ensureWindowsPrivateDir(filepath.Join(junction, "nested", "data")); err == nil {
		t.Fatalf("expected ensureWindowsPrivateDir to reject descendant of junction %s", junction)
	}
}

func TestWindowsExclusiveLockContention(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "run", "launcher.lock")
	first, err := acquireWindowsExclusiveLock(lockPath)
	if err != nil {
		t.Fatalf("first acquireWindowsExclusiveLock: %v", err)
	}
	defer func() { _ = first.Close() }()

	if second, err := acquireWindowsExclusiveLock(lockPath); err == nil {
		_ = second.Close()
		t.Fatalf("expected second acquireWindowsExclusiveLock to fail while first holds lock")
	}

	if err := first.Close(); err != nil {
		t.Fatalf("close first lock: %v", err)
	}

	third, err := acquireWindowsExclusiveLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	_ = third.Close()
}

func TestWindowsContendingInstanceDoesNotModifySharedPrivateDirACL(t *testing.T) {
	base := t.TempDir()
	runDir := filepath.Join(base, "run")
	sharedDataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(sharedDataDir, 0o700); err != nil {
		t.Fatalf("mkdir sharedDataDir: %v", err)
	}

	readDACL := func(p string) (string, windows.SECURITY_DESCRIPTOR_CONTROL) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatalf("GetNamedSecurityInfo(%s): %v", p, err)
		}
		ctrl, _, err := sd.Control()
		if err != nil {
			t.Fatalf("sd.Control(%s): %v", p, err)
		}
		return sd.String(), ctrl
	}

	sddlBefore, ctrlBefore := readDACL(sharedDataDir)

	if err := bootstrapWindowsLockDir(runDir); err != nil {
		t.Fatalf("bootstrapWindowsLockDir: %v", err)
	}
	firstLock, err := acquireWindowsExclusiveLock(filepath.Join(runDir, "launcher.lock"))
	if err != nil {
		t.Fatalf("acquire first launcher.lock: %v", err)
	}
	defer func() { _ = firstLock.Close() }()

	ops := windowsStartupLockOps{
		BootstrapLockDir: bootstrapWindowsLockDir,
		AcquireLock: func(lockPath string) (io.Closer, error) {
			return acquireWindowsExclusiveLock(lockPath)
		},
		EnsurePrivateDir: ensureWindowsPrivateDir,
	}
	privateDirs := []string{sharedDataDir, runDir}

	if contendingLock, err := prepareWindowsPrivateDirsUnderLock(runDir, sharedDataDir, nil, privateDirs, ops); err == nil {
		_ = contendingLock.Close()
		t.Fatalf("expected contending prepareWindowsPrivateDirsUnderLock to fail while launcher.lock is held")
	}

	sddlAfter, ctrlAfter := readDACL(sharedDataDir)
	if sddlAfter != sddlBefore || ctrlAfter != ctrlBefore {
		t.Fatalf("contending instance modified shared directory DACL:\nbefore: ctrl=0x%x sddl=%s\nafter:  ctrl=0x%x sddl=%s", ctrlBefore, sddlBefore, ctrlAfter, sddlAfter)
	}

	if err := firstLock.Close(); err != nil {
		t.Fatalf("close first lock: %v", err)
	}

	acquired, err := prepareWindowsPrivateDirsUnderLock(runDir, sharedDataDir, nil, privateDirs, ops)
	if err != nil {
		t.Fatalf("prepareWindowsPrivateDirsUnderLock after release: %v", err)
	}
	defer func() { _ = acquired.Close() }()

	for _, dir := range privateDirs {
		_, ctrl := readDACL(dir)
		if ctrl&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("expected protected DACL on %s after acquiring lock, got control=0x%x", dir, ctrl)
		}
	}
}

func TestWindowsDifferentRunDirSameDataDirDoesNotModifySharedACL(t *testing.T) {
	base := t.TempDir()
	runDirA := filepath.Join(base, "run-a")
	runDirB := filepath.Join(base, "run-b")
	sharedDataDir := filepath.Join(base, "shared-data")
	if err := os.MkdirAll(sharedDataDir, 0o700); err != nil {
		t.Fatalf("mkdir sharedDataDir: %v", err)
	}

	readDACL := func(p string) (string, windows.SECURITY_DESCRIPTOR_CONTROL) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatalf("GetNamedSecurityInfo(%s): %v", p, err)
		}
		ctrl, _, err := sd.Control()
		if err != nil {
			t.Fatalf("sd.Control(%s): %v", p, err)
		}
		return sd.String(), ctrl
	}

	ops := windowsStartupLockOps{
		BootstrapLockDir: bootstrapWindowsLockDir,
		AcquireLock: func(lockPath string) (io.Closer, error) {
			return acquireWindowsExclusiveLock(lockPath)
		},
		EnsurePrivateDir: ensureWindowsPrivateDir,
	}

	// Instance A holds both run-a/launcher.lock and shared-data/.cpamp-data.lock
	// via a raw lock without mutating sharedDataDir's DACL yet, simulating an active
	// owner whose custom DACL must not be rewritten by a contending launcher.
	sddlBefore, ctrlBefore := readDACL(sharedDataDir)
	dataLockA, err := acquireWindowsExclusiveLock(filepath.Join(sharedDataDir, ".cpamp-data.lock"))
	if err != nil {
		t.Fatalf("acquire instance A data lock: %v", err)
	}
	defer func() { _ = dataLockA.Close() }()

	// Instance B uses a different runDirB but the same sharedDataDir.
	if lockB, err := prepareWindowsPrivateDirsUnderLock(runDirB, sharedDataDir, nil, []string{sharedDataDir, runDirB}, ops); err == nil {
		_ = lockB.Close()
		t.Fatalf("expected instance B with different RunDir and same DataDir to fail on .cpamp-data.lock")
	}

	sddlAfter, ctrlAfter := readDACL(sharedDataDir)
	if sddlAfter != sddlBefore || ctrlAfter != ctrlBefore {
		t.Fatalf("contending instance B modified sharedDataDir DACL:\nbefore: ctrl=0x%x sddl=%s\nafter:  ctrl=0x%x sddl=%s", ctrlBefore, sddlBefore, ctrlAfter, sddlAfter)
	}

	// Also verify run-b/launcher.lock was cleanly released by instance B on failure.
	reacquireB, err := acquireWindowsExclusiveLock(filepath.Join(runDirB, "launcher.lock"))
	if err != nil {
		t.Fatalf("expected run-b/launcher.lock to be released after data-lock contention: %v", err)
	}
	_ = reacquireB.Close()

	// Once instance A releases .cpamp-data.lock, instance A/B can acquire cleanly.
	_ = dataLockA.Close()
	lockA, err := prepareWindowsPrivateDirsUnderLock(runDirA, sharedDataDir, nil, []string{sharedDataDir, runDirA}, ops)
	if err != nil {
		t.Fatalf("prepareWindowsPrivateDirsUnderLock for runDirA after release: %v", err)
	}
	defer func() { _ = lockA.Close() }()
}

func TestWindowsSameRunAndDataDirHoldsDataLockAndExternalSharedDirLock(t *testing.T) {
	base := t.TempDir()
	sharedDir := filepath.Join(base, "shared-run-data")
	runDirB := filepath.Join(base, "run-b")
	sharedLogDir := filepath.Join(base, "shared-logs")
	if err := os.MkdirAll(sharedDir, 0o700); err != nil {
		t.Fatalf("mkdir sharedDir: %v", err)
	}
	if err := os.MkdirAll(sharedLogDir, 0o700); err != nil {
		t.Fatalf("mkdir sharedLogDir: %v", err)
	}

	ops := windowsStartupLockOps{
		BootstrapLockDir: bootstrapWindowsLockDir,
		AcquireLock: func(lockPath string) (io.Closer, error) {
			return acquireWindowsExclusiveLock(lockPath)
		},
		EnsurePrivateDir: ensureWindowsPrivateDir,
	}

	// Instance A: RunDir == DataDir == sharedDir, plus external sharedLogDir.
	lockA, err := prepareWindowsPrivateDirsUnderLock(sharedDir, sharedDir, []string{sharedLogDir}, []string{sharedDir, sharedLogDir}, ops)
	if err != nil {
		t.Fatalf("instance A acquire: %v", err)
	}
	defer func() { _ = lockA.Close() }()

	// 1. Instance B with RunDir=runDirB and DataDir=sharedDir must contend on sharedDir/.cpamp-data.lock.
	if lockB, err := prepareWindowsPrivateDirsUnderLock(runDirB, sharedDir, nil, []string{sharedDir, runDirB}, ops); err == nil {
		_ = lockB.Close()
		t.Fatalf("expected instance B to fail on sharedDir/.cpamp-data.lock when instance A has RunDir == DataDir")
	}

	// 2. storage-check lock on sharedDir/.cpamp-data.lock must contend with Instance A.
	if scLock, err := acquireWindowsExclusiveLock(filepath.Join(sharedDir, ".cpamp-data.lock")); err == nil {
		_ = scLock.Close()
		t.Fatalf("expected storage-check to contend on sharedDir/.cpamp-data.lock when instance A has RunDir == DataDir")
	}

	// 3. Instance C with completely separate RunDir and DataDir sharing sharedLogDir must contend on sharedLogDir/.cpamp-dir.lock.
	runDirC := filepath.Join(base, "run-c")
	dataDirC := filepath.Join(base, "data-c")
	if lockC, err := prepareWindowsPrivateDirsUnderLock(runDirC, dataDirC, []string{sharedLogDir}, []string{dataDirC, runDirC, sharedLogDir}, ops); err == nil {
		_ = lockC.Close()
		t.Fatalf("expected instance C to fail on sharedLogDir/.cpamp-dir.lock")
	}
}

func TestWindowsAsymmetricRuntimeNestedAndSharedParentLockContention(t *testing.T) {
	base := t.TempDir()
	ops := windowsStartupLockOps{
		BootstrapLockDir: bootstrapWindowsLockDir,
		AcquireLock: func(lockPath string) (io.Closer, error) {
			return acquireWindowsExclusiveLock(lockPath)
		},
		EnsurePrivateDir: ensureWindowsPrivateDir,
	}

	// 1. Asymmetric default RuntimeRoot (A\data\runtime) vs external RuntimeRoot on B.
	runA := filepath.Join(base, "a", "run")
	dataA := filepath.Join(base, "a", "data")
	rtA := filepath.Join(dataA, "runtime")
	runB := filepath.Join(base, "b", "run")
	dataB := filepath.Join(base, "b", "data")
	lockA, err := prepareWindowsPrivateDirsUnderLock(runA, dataA, []string{rtA}, []string{dataA, runA, rtA}, ops)
	if err != nil {
		t.Fatalf("instance A asymmetric runtime acquire: %v", err)
	}
	if lockB, err := prepareWindowsPrivateDirsUnderLock(runB, dataB, []string{rtA}, []string{dataB, runB, rtA}, ops); err == nil {
		_ = lockB.Close()
		t.Fatalf("expected instance B to contend with instance A on %s/.cpamp-dir.lock", rtA)
	}
	// storage-check on rtA must also contend via dual lock (.cpamp-data.lock + .cpamp-dir.lock).
	if lockSC, err := prepareWindowsPrivateDirsUnderLock("", rtA, nil, []string{rtA}, ops); err == nil {
		_ = lockSC.Close()
		t.Fatalf("expected storage-check on %s to contend with active instance holding .cpamp-dir.lock", rtA)
	}
	_ = lockA.Close()

	// 2. Nested external roots (shared vs shared\sub) intersect on shared\sub\.cpamp-dir.lock.
	sharedExt := filepath.Join(base, "shared-ext")
	sharedSub := filepath.Join(sharedExt, "sub")
	lockExtA, err := prepareWindowsPrivateDirsUnderLock(runA, dataA, []string{sharedExt, sharedSub}, []string{dataA, runA, sharedExt, sharedSub}, ops)
	if err != nil {
		t.Fatalf("instance A nested external acquire: %v", err)
	}
	if lockExtB, err := prepareWindowsPrivateDirsUnderLock(runB, dataB, []string{sharedSub}, []string{dataB, runB, sharedSub}, ops); err == nil {
		_ = lockExtB.Close()
		t.Fatalf("expected nested instance B to contend on %s/.cpamp-dir.lock", sharedSub)
	}
	_ = lockExtA.Close()

	// 3. Shared custom PID/Log/ErrLog/Token parent directories contend on <parent>\.cpamp-dir.lock.
	for _, label := range []string{"pid-parent", "log-parent", "errlog-parent", "token-parent"} {
		sharedParent := filepath.Join(base, label)
		lock1, err := prepareWindowsPrivateDirsUnderLock(runA, dataA, []string{sharedParent}, []string{dataA, runA}, ops)
		if err != nil {
			t.Fatalf("instance 1 acquire (%s): %v", label, err)
		}
		if lock2, err := prepareWindowsPrivateDirsUnderLock(runB, dataB, []string{sharedParent}, []string{dataB, runB}, ops); err == nil {
			_ = lock2.Close()
			t.Fatalf("expected instance 2 to contend on %s/.cpamp-dir.lock", sharedParent)
		}
		_ = lock1.Close()
	}
}

func TestWindowsUpgradeSwapLockRejectsDirectoryAndReparsePoint(t *testing.T) {
	homeDir := t.TempDir()
	lockPath := filepath.Join(homeDir, ".upgrade.lock")
	if err := os.MkdirAll(lockPath, 0o700); err != nil {
		t.Fatalf("mkdir .upgrade.lock: %v", err)
	}
	if err := checkNativeUpgradeSwapLockWindows(homeDir); err == nil {
		t.Fatalf("expected checkNativeUpgradeSwapLockWindows to fail closed when .upgrade.lock is a directory")
	}

	homeDir2 := t.TempDir()
	target := filepath.Join(homeDir2, "real-lock-dir")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	junction := filepath.Join(homeDir2, ".upgrade.lock")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable in test environment: %v (%s)", err, string(out))
	}
	if err := checkNativeUpgradeSwapLockWindows(homeDir2); err == nil {
		t.Fatalf("expected checkNativeUpgradeSwapLockWindows to fail closed on reparse point .upgrade.lock")
	}
}

func TestWindowsJobObjectSuspendedAssignAndCloseKillsChild(t *testing.T) {
	job, err := newWindowsKillOnCloseJob()
	if err != nil {
		t.Fatalf("newWindowsKillOnCloseJob: %v", err)
	}
	defer func() { _ = job.Close() }()

	cmd := exec.Command("cmd.exe", "/c", "ping -n 30 127.0.0.1 >nul")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start suspended child: %v", err)
	}
	pid := cmd.Process.Pid
	if err := job.AssignPID(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("AssignPID(%d): %v", pid, err)
	}
	if err := resumeWindowsProcessThreads(pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("resumeWindowsProcessThreads(%d): %v", pid, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// Closing the job must terminate the assigned child cleanly.
	if err := job.Close(); err != nil {
		t.Fatalf("job.Close: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("child pid %d survived job.Close()", pid)
	}
}

func TestBuildWindowsEnvContracts(t *testing.T) {
	cfg := windowsSupervisorConfig{
		Paths: nativePathsAndAddrs{
			HomeDir:            `C:\cpamp`,
			DataDir:            `C:\cpamp\data`,
			TokenFile:          `C:\cpamp\run\runtime-token`,
			RuntimeAddr:        "127.0.0.1:18318",
			ManagerAddr:        "127.0.0.1:18319",
			IngressControlAddr: "127.0.0.1:18320",
			IngressPublicAddr:  "0.0.0.0:18317",
			RuntimeCPAAddr:     "127.0.0.1:8317",
		},
		RuntimeToken:        "secret-runtime-token-value",
		IngressControlToken: "secret-ingress-control-token",
		EnvMap: map[string]string{
			"SystemRoot":                   `C:\Windows`,
			"Path":                         `C:\Windows\System32`,
			"HTTP_PROXY":                   "http://proxy.internal:3128",
			"GOMEMLIMIT":                   "128MiB",
			"CPAMP_RUNTIME_CPA_GOMEMLIMIT": "256MiB",
			"CPAMP_RUNTIME_TOKEN":          "secret-runtime-token-value",
			"cpamp_runtime_token":          "lowercase-runtime-token",
			"CPAMP_LAUNCHER_TOKEN":         "secret-launcher-token-value",
			"cpamp_launcher_token":         "lowercase-launcher-token",
			"cpamp_trial_hold":             "1",
			"CPAMP_ADMIN_KEY":              "manager-admin-key-value",
			"CPA_MANAGER_ADMIN_KEY":        "legacy-admin-key-value",
			"CPAMP_DATA_KEY":               "manager-data-key-value",
			"CPA_MANAGEMENT_KEY":           "cpa-management-key-value",
			"MYSQL_DSN":                    "user:pass@tcp(127.0.0.1:3306)/cpamp",
			"REDIS_PASSWORD":               "redis-secret-value",
			"cpamp_ingress_control_token":  "inherited-ingress-token",
		},
		Timings: TimingConfig{
			DrainTimeout: 15 * time.Second,
		},
	}

	mgrEnv := envSliceToMapForTest(buildWindowsManagerEnv(cfg))
	if mgrEnv["CPAMP_DEPLOYMENT_VARIANT"] != "native" {
		t.Fatalf("expected CPAMP_DEPLOYMENT_VARIANT=native, got %q", mgrEnv["CPAMP_DEPLOYMENT_VARIANT"])
	}
	if mgrEnv["CPAMP_RUNTIME_TOKEN_FILE"] != cfg.Paths.TokenFile {
		t.Fatalf("expected CPAMP_RUNTIME_TOKEN_FILE=%q, got %q", cfg.Paths.TokenFile, mgrEnv["CPAMP_RUNTIME_TOKEN_FILE"])
	}
	if mgrEnv["CPAMP_GATEWAY_URL"] != "http://"+cfg.Paths.RuntimeCPAAddr {
		t.Fatalf("expected CPAMP_GATEWAY_URL=%q, got %q", "http://"+cfg.Paths.RuntimeCPAAddr, mgrEnv["CPAMP_GATEWAY_URL"])
	}
	emptyGatewayCfg := cfg
	emptyGatewayCfg.Paths.RuntimeCPAAddr = ""
	emptyGatewayEnv := envSliceToMapForTest(buildWindowsManagerEnv(emptyGatewayCfg))
	if emptyGatewayEnv["CPAMP_GATEWAY_URL"] != "http://"+DefaultRuntimeCPAAddr {
		t.Fatalf("expected empty RuntimeCPAAddr CPAMP_GATEWAY_URL=%q, got %q", "http://"+DefaultRuntimeCPAAddr, emptyGatewayEnv["CPAMP_GATEWAY_URL"])
	}
	for _, forbidden := range []string{"CPAMP_RUNTIME_TOKEN", "cpamp_runtime_token", "CPAMP_LAUNCHER_TOKEN", "cpamp_launcher_token", "cpamp_trial_hold", "cpamp_ingress_control_token"} {
		if _, present := mgrEnv[forbidden]; present {
			t.Fatalf("%s must not be exposed to manager", forbidden)
		}
	}

	supEnv := envSliceToMapForTest(buildWindowsSupervisorEnv(cfg))
	if supEnv["SystemRoot"] != `C:\Windows` || supEnv["HTTP_PROXY"] != "http://proxy.internal:3128" {
		t.Fatalf("supervisor env missing expected OS/proxy allowlist entries: %#v", supEnv)
	}
	if supEnv["CPAMP_RUNTIME_TOKEN"] != cfg.RuntimeToken || supEnv["CPAMP_RUNTIME_CPA_GOMEMLIMIT"] != "256MiB" {
		t.Fatalf("supervisor env missing expected runtime fields: %#v", supEnv)
	}
	for _, forbidden := range []string{
		"CPAMP_ADMIN_KEY",
		"CPA_MANAGER_ADMIN_KEY",
		"CPAMP_DATA_KEY",
		"CPA_MANAGEMENT_KEY",
		"MYSQL_DSN",
		"REDIS_PASSWORD",
		"CPAMP_LAUNCHER_TOKEN",
		"cpamp_launcher_token",
		"cpamp_trial_hold",
		"cpamp_ingress_control_token",
	} {
		if _, present := supEnv[forbidden]; present {
			t.Fatalf("%s must not be exposed to runtime-supervisor", forbidden)
		}
	}

	ingEnv := envSliceToMapForTest(buildWindowsIngressEnv(cfg))
	if ingEnv["SystemRoot"] != `C:\Windows` || ingEnv["GOMEMLIMIT"] != "128MiB" {
		t.Fatalf("ingress env missing expected OS/runtime allowlist entries: %#v", ingEnv)
	}
	if ingEnv["CPAMP_INGRESS_ADDR"] != cfg.Paths.IngressPublicAddr {
		t.Fatalf("expected CPAMP_INGRESS_ADDR=%q, got %q", cfg.Paths.IngressPublicAddr, ingEnv["CPAMP_INGRESS_ADDR"])
	}
	if ingEnv["CPAMP_INGRESS_SHUTDOWN_TIMEOUT"] != "8s" {
		t.Fatalf("expected bounded CPAMP_INGRESS_SHUTDOWN_TIMEOUT=8s, got %q", ingEnv["CPAMP_INGRESS_SHUTDOWN_TIMEOUT"])
	}
	if ingEnv["CPAMP_INGRESS_CONTROL_TOKEN"] != cfg.IngressControlToken {
		t.Fatalf("expected CPAMP_INGRESS_CONTROL_TOKEN=%q, got %q", cfg.IngressControlToken, ingEnv["CPAMP_INGRESS_CONTROL_TOKEN"])
	}
	for _, forbidden := range []string{
		"CPAMP_RUNTIME_TOKEN",
		"cpamp_runtime_token",
		"CPAMP_ADMIN_KEY",
		"CPA_MANAGER_ADMIN_KEY",
		"CPAMP_DATA_KEY",
		"CPA_MANAGEMENT_KEY",
		"MYSQL_DSN",
		"REDIS_PASSWORD",
		"cpamp_ingress_control_token",
		"CPAMP_RUNTIME_CPA_GOMEMLIMIT",
	} {
		if _, present := ingEnv[forbidden]; present {
			t.Fatalf("%s must not be exposed to ingress", forbidden)
		}
	}

	noTokCfg := cfg
	noTokCfg.IngressControlToken = ""
	noTokIngEnv := envSliceToMapForTest(buildWindowsIngressEnv(noTokCfg))
	if _, present := noTokIngEnv["CPAMP_INGRESS_CONTROL_TOKEN"]; present {
		t.Fatalf("CPAMP_INGRESS_CONTROL_TOKEN must not be inherited when config token is empty")
	}
}

func TestWindowsReadinessTrackerGenerationBound(t *testing.T) {
	lastReady := false
	tracker := newWindowsReadinessTracker(func(allReady bool) {
		lastReady = allReady
	})

	supGen1 := tracker.nextGeneration("supervisor")
	mgrGen1 := tracker.nextGeneration("manager")
	ingGen1 := tracker.nextGeneration("ingress")

	tracker.setReady("supervisor", supGen1, true)
	tracker.setReady("manager", mgrGen1, true)
	tracker.setReady("ingress", ingGen1, true)
	tracker.markInitialReady()
	if !lastReady {
		t.Fatalf("expected initial readiness to be true")
	}

	// Restart manager into generation 2 and mark it healthy.
	mgrGen2 := tracker.nextGeneration("manager")
	if lastReady {
		t.Fatalf("expected readiness to drop while manager generation 2 is starting")
	}
	if !tracker.setReady("manager", mgrGen2, true) {
		t.Fatalf("expected generation 2 readiness update to succeed")
	}
	if !lastReady {
		t.Fatalf("expected readiness to recover once manager generation 2 is ready")
	}

	// Stale exit callback from generation 1 must NOT revoke generation 2 readiness.
	if tracker.setReady("manager", mgrGen1, false) {
		t.Fatalf("expected stale generation 1 callback to be ignored")
	}
	if !lastReady {
		t.Fatalf("stale generation 1 callback must not revoke readiness of generation 2")
	}
}

func TestBoundedWindowsShutdownBudget(t *testing.T) {
	ing := boundedWindowsShutdownBudget(20*time.Second, windowsMaxIngressShutdownBudget)
	mgr := boundedWindowsShutdownBudget(15*time.Second, windowsMaxManagerShutdownBudget)
	sup := boundedWindowsShutdownBudget(15*time.Second, windowsMaxSupervisorShutdownBudget)
	if ing != 8*time.Second || mgr != 8*time.Second || sup != 8*time.Second {
		t.Fatalf("unexpected budgets: ing=%s mgr=%s sup=%s", ing, mgr, sup)
	}
	if ing+mgr+sup > 24*time.Second {
		t.Fatalf("total shutdown budget %s exceeds 24s", ing+mgr+sup)
	}
}

func TestRequestWindowsIngressDrainSendsBearerToken(t *testing.T) {
	const wantToken = "test-drain-token-1234"
	var gotAuth string
	var gotPath string
	var gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotMethod = r.Method
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	drainFn := requestWindowsIngressDrain(addr, wantToken)
	if !drainFn(context.Background()) {
		t.Fatalf("expected drainFn to succeed")
	}
	if gotMethod != http.MethodPost || gotPath != "/internal/drain" {
		t.Fatalf("got %s %s, want POST /internal/drain", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+wantToken {
		t.Fatalf("got Authorization=%q, want %q", gotAuth, "Bearer "+wantToken)
	}
}

func envSliceToMapForTest(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestBuildWindowsManagerEnvStripsBackfillVars(t *testing.T) {
	cfg := windowsSupervisorConfig{
		Paths: nativePathsAndAddrs{
			HomeDir:            `C:\cpamp`,
			DataDir:            `C:\cpamp\data`,
			ManagerAddr:        DefaultManagerAddr,
			RuntimeAddr:        DefaultRuntimeAddr,
			RuntimeCPAAddr:     DefaultRuntimeCPAAddr,
			IngressControlAddr: DefaultIngressAdminAddr,
			IngressPublicAddr:  DefaultIngressPublicAddr,
			TokenFile:          `C:\cpamp\run\runtime-token`,
		},
		EnvMap: map[string]string{
			"PATH":                                `C:\Windows\System32`,
			"CPAMP_BACKFILL_READER_SOCKET":        "/run/cpamp-backfill/reader.sock",
			"CPAMP_BACKFILL_SOURCE_PATH":          "/upgrade/source/legacy.db",
			"CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT":  "/upgrade/source",
			"cpamp_backfill_manager_uid":          "10002",
		},
	}
	envMap := envSliceToMapForTest(buildWindowsManagerEnv(cfg))
	for k := range envMap {
		if strings.HasPrefix(strings.ToUpper(k), "CPAMP_BACKFILL_") {
			t.Fatalf("Windows Manager env leaked backfill variable %s=%q", k, envMap[k])
		}
	}
}
