//go:build unix

package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func writeFakeBackfillCheckManager(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cpamp-fake-manager")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write fake manager script: %v", err)
	}
	return path
}

func TestConfigureBackfillReaderNoopWhenSocketUnset(t *testing.T) {
	cfg := SupervisorConfig{
		ManagerSpec: ChildSpec{
			Name:       "manager",
			Executable: "/nonexistent/must-not-run",
			Dir:        "/data",
			Env:        []string{"PATH=/usr/bin"},
			UID:        ManagerUID,
			GID:        ManagerGID,
		},
	}
	if err := configureBackfillReader(context.Background(), &cfg); err != nil {
		t.Fatalf("configureBackfillReader returned unexpected error: %v", err)
	}
	if cfg.BackfillReaderSpec != nil || cfg.BackfillReaderSocket != "" {
		t.Fatalf("expected nil BackfillReaderSpec and empty socket, got %+v %q", cfg.BackfillReaderSpec, cfg.BackfillReaderSocket)
	}
}

func TestConfigureBackfillReaderSocketValidation(t *testing.T) {
	t.Run("docker mode requires canonical socket path", func(t *testing.T) {
		cfg := SupervisorConfig{
			ManagerSpec: ChildSpec{
				Name:       "manager",
				Executable: "/nonexistent",
				Dir:        "/data",
				Env:        []string{"CPAMP_BACKFILL_READER_SOCKET=/tmp/other.sock"},
			},
		}
		if err := configureBackfillReader(context.Background(), &cfg); err == nil {
			t.Fatal("expected error for non-canonical Docker backfill socket")
		}
	})

	t.Run("native mode allows NativeRunDir/cpamp-backfill/reader.sock and rejects others", func(t *testing.T) {
		runDir := t.TempDir()
		validSock := filepath.Join(runDir, "cpamp-backfill", "reader.sock")
		if err := validateBackfillReaderSocket(validSock, true, runDir); err != nil {
			t.Fatalf("expected valid native backfill socket %q, got error: %v", validSock, err)
		}
		if err := validateBackfillReaderSocket(backfillReaderSocket, true, runDir); err != nil {
			t.Fatalf("expected canonical backfill socket valid in native mode, got error: %v", err)
		}
		if err := validateBackfillReaderSocket("/tmp/outside.sock", true, runDir); err == nil {
			t.Fatal("expected invalid native backfill socket to be rejected")
		}
	})
}

func TestConfigureBackfillReaderSkipsWhileUpgradeActive(t *testing.T) {
	cfg := SupervisorConfig{
		UpgradeSpec: &ChildSpec{Name: "upgrade-worker"},
		ManagerSpec: ChildSpec{
			Name:       "manager",
			Executable: "/nonexistent/must-not-run",
			Dir:        "/data",
			Env: []string{
				"PATH=/usr/bin",
				"CPAMP_BACKFILL_READER_SOCKET=" + backfillReaderSocket,
				"CPAMP_BACKFILL_SOURCE_PATH=/upgrade/source/legacy.db",
			},
		},
	}
	if err := configureBackfillReader(context.Background(), &cfg); err != nil {
		t.Fatalf("configureBackfillReader with active upgrade: %v", err)
	}
	if cfg.BackfillReaderSpec != nil {
		t.Fatalf("BackfillReaderSpec = %+v, want nil while upgrade is active", cfg.BackfillReaderSpec)
	}
	envMap := parseEnvironMap(cfg.ManagerSpec.Env)
	for k := range envMap {
		if strings.HasPrefix(k, "CPAMP_BACKFILL_") {
			t.Fatalf("Manager env still contains %s while upgrade is active", k)
		}
	}
}

func TestConfigureBackfillReaderCheckFalseStripsEnv(t *testing.T) {
	exe := writeFakeBackfillCheckManager(t, `
if [ "$1" = "upgrade" ] && [ "$2" = "backfill-reader" ] && [ "$3" = "--check" ]; then
  printf '{"required":false}\n'
  exit 0
fi
exit 2
`)
	cfg := SupervisorConfig{
		ManagerSpec: ChildSpec{
			Name:       "manager",
			Executable: exe,
			Dir:        t.TempDir(),
			Env: []string{
				"PATH=" + os.Getenv("PATH"),
				"CPAMP_BACKFILL_READER_SOCKET=" + backfillReaderSocket,
				"CPAMP_BACKFILL_SOURCE_PATH=/upgrade/source/legacy.db",
			},
			UID: ManagerUID,
			GID: ManagerGID,
		},
	}
	if err := configureBackfillReader(context.Background(), &cfg); err != nil {
		t.Fatalf("configureBackfillReader check=false: %v", err)
	}
	if cfg.BackfillReaderSpec != nil || cfg.BackfillReaderSocket != "" {
		t.Fatalf("expected no BackfillReaderSpec when check=false, got %+v", cfg.BackfillReaderSpec)
	}
	envMap := parseEnvironMap(cfg.ManagerSpec.Env)
	for k := range envMap {
		if strings.HasPrefix(k, "CPAMP_BACKFILL_") {
			t.Fatalf("Manager env still contains %s after check=false", k)
		}
	}
}

func TestConfigureBackfillReaderCheckTrueBuildsSpecAndValidatesSourcePath(t *testing.T) {
	validSHA := strings.Repeat("a", 64)

	t.Run("docker mode accepts /upgrade/source/legacy.db and pins env", func(t *testing.T) {
		exe := writeFakeBackfillCheckManager(t, `
if [ "$1" = "upgrade" ] && [ "$2" = "backfill-reader" ] && [ "$3" = "--check" ]; then
  printf '{"required":true,"sourcePath":"/upgrade/source/legacy.db","sourceDbSha256":"`+validSHA+`"}\n'
  exit 0
fi
exit 2
`)
		dataDir := t.TempDir()
		cfg := SupervisorConfig{
			ManagerSpec: ChildSpec{
				Name:       "manager",
				Executable: exe,
				Dir:        dataDir,
				Env: []string{
					"PATH=" + os.Getenv("PATH"),
					"TZ=UTC",
					"CPAMP_RUNTIME_TOKEN_FILE=/data/runtime-secret/token",
					"CPAMP_LAUNCHER_TOKEN_FILE=/data/runtime-secret/launcher-token",
					"CUSTOM_SECRET_KEY=should-not-leak",
					"INHERITED_CUSTOM_VAR=should-not-leak",
					"CPAMP_BACKFILL_READER_SOCKET=" + backfillReaderSocket,
					"CPAMP_BACKFILL_SOURCE_PATH=/forged/path.sqlite",
					"CPAMP_BACKFILL_MANAGER_UID=0",
				},
				UID: ManagerUID,
				GID: ManagerGID,
			},
		}
		if err := configureBackfillReader(context.Background(), &cfg); err != nil {
			t.Fatalf("configureBackfillReader check=true: %v", err)
		}
		if cfg.BackfillReaderSpec == nil {
			t.Fatal("expected BackfillReaderSpec to be configured")
		}
		if cfg.BackfillReaderSocket != backfillReaderSocket {
			t.Fatalf("BackfillReaderSocket = %q, want %q", cfg.BackfillReaderSocket, backfillReaderSocket)
		}
		spec := cfg.BackfillReaderSpec
		if spec.Name != "backfill-reader" || spec.UID != RootUID || spec.GID != RootGID || !spec.ClearSupp || !spec.HasUmask || spec.Umask != 0o077 {
			t.Fatalf("unexpected BackfillReaderSpec identity/umask: %+v", spec)
		}
		if strings.Join(spec.Args, " ") != "upgrade backfill-reader" {
			t.Fatalf("BackfillReaderSpec.Args = %v, want [upgrade backfill-reader]", spec.Args)
		}
		readerEnv := parseEnvironMap(spec.Env)
		if readerEnv["CPAMP_BACKFILL_READER_SOCKET"] != backfillReaderSocket {
			t.Fatalf("reader socket env = %q", readerEnv["CPAMP_BACKFILL_READER_SOCKET"])
		}
		if readerEnv["CPAMP_BACKFILL_SOURCE_PATH"] != "/upgrade/source/legacy.db" {
			t.Fatalf("reader source path env = %q", readerEnv["CPAMP_BACKFILL_SOURCE_PATH"])
		}
		if readerEnv["CPAMP_BACKFILL_SOURCE_SHA256"] != validSHA {
			t.Fatalf("reader source sha env = %q", readerEnv["CPAMP_BACKFILL_SOURCE_SHA256"])
		}
		if readerEnv["CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR"] != dataDir {
			t.Fatalf("reader forbidden target dir = %q, want %q", readerEnv["CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR"], dataDir)
		}
		if readerEnv["CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"] != "/upgrade/source" {
			t.Fatalf("reader allowed source root = %q, want /upgrade/source", readerEnv["CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"])
		}
		if readerEnv["CPAMP_BACKFILL_MANAGER_UID"] != strconv.Itoa(ManagerUID) || readerEnv["CPAMP_BACKFILL_MANAGER_GID"] != strconv.Itoa(ManagerGID) {
			t.Fatalf("reader manager identity env = %s:%s", readerEnv["CPAMP_BACKFILL_MANAGER_UID"], readerEnv["CPAMP_BACKFILL_MANAGER_GID"])
		}
		if readerEnv["HOME"] != "/" || readerEnv["TZ"] != "UTC" || readerEnv["PATH"] != os.Getenv("PATH") {
			t.Fatalf("unexpected base scratch env in reader: %#v", readerEnv)
		}
		allowedReaderKeys := map[string]bool{
			"PATH":                                true,
			"HOME":                                true,
			"TZ":                                  true,
			"CPAMP_BACKFILL_READER_SOCKET":        true,
			"CPAMP_BACKFILL_SOURCE_PATH":          true,
			"CPAMP_BACKFILL_SOURCE_SHA256":        true,
			"CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR": true,
			"CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT":  true,
			"CPAMP_BACKFILL_MANAGER_UID":          true,
			"CPAMP_BACKFILL_MANAGER_GID":          true,
		}
		for k := range readerEnv {
			if !allowedReaderKeys[k] {
				t.Fatalf("root backfill-reader env unexpectedly inherited %s", k)
			}
		}
		mgrEnv := parseEnvironMap(cfg.ManagerSpec.Env)
		if mgrEnv["CPAMP_BACKFILL_READER_SOCKET"] != backfillReaderSocket {
			t.Fatalf("Manager missing CPAMP_BACKFILL_READER_SOCKET")
		}
		if _, leaked := mgrEnv["CPAMP_BACKFILL_SOURCE_PATH"]; leaked {
			t.Fatal("Manager env must not retain CPAMP_BACKFILL_SOURCE_PATH")
		}
		if _, leaked := mgrEnv["CPAMP_BACKFILL_MANAGER_UID"]; leaked {
			t.Fatal("Manager env must not retain CPAMP_BACKFILL_MANAGER_UID")
		}
	})

	t.Run("native mode omits CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT", func(t *testing.T) {
		runDir := t.TempDir()
		nativeSock := filepath.Join(runDir, "cpamp-backfill", "reader.sock")
		nativeSource := filepath.Join(t.TempDir(), "legacy.db")
		exe := writeFakeBackfillCheckManager(t, `
if [ "$1" = "upgrade" ] && [ "$2" = "backfill-reader" ] && [ "$3" = "--check" ]; then
  printf '{"required":true,"sourcePath":"`+nativeSource+`","sourceDbSha256":"`+validSHA+`"}\n'
  exit 0
fi
exit 2
`)
		cfg := SupervisorConfig{
			NativeMode:   true,
			NativeRunDir: runDir,
			ManagerSpec: ChildSpec{
				Name:       "manager",
				Executable: exe,
				Dir:        t.TempDir(),
				Env: []string{
					"PATH=" + os.Getenv("PATH"),
					"CPAMP_BACKFILL_READER_SOCKET=" + nativeSock,
				},
				UID: os.Geteuid(),
				GID: os.Getegid(),
			},
		}
		if err := configureBackfillReader(context.Background(), &cfg); err != nil {
			t.Fatalf("configureBackfillReader native: %v", err)
		}
		if cfg.BackfillReaderSpec == nil {
			t.Fatal("expected native BackfillReaderSpec")
		}
		readerEnv := parseEnvironMap(cfg.BackfillReaderSpec.Env)
		if _, set := readerEnv["CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"]; set {
			t.Fatalf("native mode should omit CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT, got %q", readerEnv["CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"])
		}
	})

	for _, badPath := range []string{
		"",
		"/data/legacy.db",
		"/upgrade/source",
		"/upgrade/source/",
		"/upgrade/source/../data/legacy.db",
		"/upgrade/source-extra/legacy.db",
		"upgrade/source/legacy.db",
	} {
		t.Run("docker mode rejects source path "+badPath, func(t *testing.T) {
			if _, err := validateBackfillSourcePath(badPath, false); err == nil {
				t.Fatalf("validateBackfillSourcePath(%q, false) succeeded, want error", badPath)
			}
		})
	}

	t.Run("docker mode rejects non-hex or uppercase sha256", func(t *testing.T) {
		exe := writeFakeBackfillCheckManager(t, `
printf '{"required":true,"sourcePath":"/upgrade/source/legacy.db","sourceDbSha256":"`+strings.Repeat("A", 64)+`"}\n'
`)
		cfg := SupervisorConfig{
			ManagerSpec: ChildSpec{
				Name:       "manager",
				Executable: exe,
				Dir:        t.TempDir(),
				Env:        []string{"CPAMP_BACKFILL_READER_SOCKET=" + backfillReaderSocket},
			},
		}
		if err := configureBackfillReader(context.Background(), &cfg); err == nil {
			t.Fatal("expected error for uppercase sourceDbSha256")
		}
	})
}

func TestBuildBackfillCheckSysProcAttrDropsCredentials(t *testing.T) {
	spec := ChildSpec{UID: ManagerUID, GID: ManagerGID}
	attr := buildBackfillCheckSysProcAttr(spec, true)
	if !attr.Setpgid {
		t.Fatal("expected Setpgid=true")
	}
	if attr.Credential == nil {
		t.Fatal("expected Credential to be populated when setCreds=true")
	}
	if attr.Credential.Uid != uint32(ManagerUID) || attr.Credential.Gid != uint32(ManagerGID) {
		t.Fatalf("Credential = %d:%d, want %d:%d", attr.Credential.Uid, attr.Credential.Gid, ManagerUID, ManagerGID)
	}
	if attr.Credential.Groups == nil || len(attr.Credential.Groups) != 0 {
		t.Fatalf("Credential.Groups = %#v, want empty non-nil slice to clear supplementary groups", attr.Credential.Groups)
	}

	noCredAttr := buildBackfillCheckSysProcAttr(spec, false)
	if noCredAttr.Credential != nil {
		t.Fatalf("expected nil Credential when setCreds=false, got %+v", noCredAttr.Credential)
	}
}

func TestSupervisorAndIngressEnvsStripBackfillVars(t *testing.T) {
	containerEnv := map[string]string{
		"PATH":                                "/usr/bin",
		"CPAMP_BACKFILL_READER_SOCKET":        backfillReaderSocket,
		"CPAMP_BACKFILL_SOURCE_PATH":          "/upgrade/source/legacy.db",
		"CPAMP_BACKFILL_SOURCE_SHA256":        strings.Repeat("a", 64),
		"CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR": "/data",
		"CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT":  "/upgrade/source",
		"CPAMP_BACKFILL_MANAGER_UID":          "10002",
		"CPAMP_BACKFILL_MANAGER_GID":          "10002",
	}
	prepared := &PreparedRuntime{
		GatewayDir:     "/tmp/gw",
		GatewayAuthDir: "/tmp/gw/auth",
		DataDir:        "/tmp/data",
		RuntimeToken:   "tok",
		TokenFile:      "/tmp/run/tok",
	}

	for name, envList := range map[string][]string{
		"supervisor": BuildSupervisorChildEnv(prepared, containerEnv),
		"ingress":    BuildIngressChildEnv(time.Second, containerEnv),
	} {
		for k := range parseEnvironMap(envList) {
			if strings.HasPrefix(k, "CPAMP_BACKFILL_") {
				t.Fatalf("%s child env leaked %s", name, k)
			}
		}
	}

	mgrMap := parseEnvironMap(BuildManagerChildEnv(prepared, containerEnv))
	if mgrMap["CPAMP_BACKFILL_READER_SOCKET"] != backfillReaderSocket {
		t.Fatalf("Manager child env did not preserve CPAMP_BACKFILL_READER_SOCKET")
	}
	for k := range mgrMap {
		if strings.HasPrefix(k, "CPAMP_BACKFILL_") && k != "CPAMP_BACKFILL_READER_SOCKET" {
			t.Fatalf("Manager child env leaked %s", k)
		}
	}

	stripped := map[string]string{
		"PATH":                               "/usr/bin",
		"CPAMP_BACKFILL_READER_SOCKET":       backfillReaderSocket,
		"cpamp_backfill_allowed_source_root": "/upgrade/source",
		"CPAMP_BACKFILL_SOURCE_PATH":         "/upgrade/source/legacy.db",
	}
	stripBackfillEnvMap(stripped)
	if stripped["PATH"] != "/usr/bin" || len(stripped) != 1 {
		t.Fatalf("stripBackfillEnvMap left unexpected entries: %#v", stripped)
	}
}
func makeTestLauncherBackfillSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cpamp-lbf-*")
	if err != nil {
		t.Fatalf("create short socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "reader.sock")
}

func TestBackfillReaderSelfRetiresOnCleanExitZeroWithoutRestartOrFailure(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	var readerStarts atomic.Int32
	allReady := make(chan struct{})
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               safeStderr,
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 3 * time.Second,
			InitialBackoff:             20 * time.Millisecond,
			MaxBackoff:                 50 * time.Millisecond,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnChildStart: func(name string, _ int) {
			if name == "backfill-reader" {
				readerStarts.Add(1)
			}
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case err := <-done:
		t.Fatalf("supervisor exited before ready: %v\nstderr:\n%s", err, safeStderr.String())
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for allReady\nstderr:\n%s", safeStderr.String())
	}

	// Trigger POST /v1/retire over the Unix socket so backfill-reader exits cleanly with status 0.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	resp, err := client.Post("http://backfill-reader/v1/retire", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /v1/retire failed: %v", err)
	}
	_ = resp.Body.Close()

	// Wait for retirement log and verify backfill-reader is NOT restarted and supervisor stays alive.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(safeStderr.String(), "retired without restart") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(safeStderr.String(), "retired without restart") {
		t.Fatalf("expected clean retirement log, got stderr:\n%s", safeStderr.String())
	}

	// Wait a few backoff cycles to prove it is neither restarted nor aborting the supervisor.
	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("supervisor exited unexpectedly after backfill-reader retired: %v", err)
	default:
	}
	if got := readerStarts.Load(); got != 1 {
		t.Fatalf("backfill-reader start count = %d, want 1 (must not restart after exit 0)", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("supervisor shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not shut down cleanly")
	}
}

func TestBackfillReaderStartupFailureProceedsDegradedWithoutBlockingManager(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	allReady := make(chan struct{})
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	// backfill-reader crashes non-zero immediately and never binds sockPath.
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_EXIT_AFTER_MS=10",
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               safeStderr,
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 1 * time.Second,
			InitialBackoff:             15 * time.Millisecond,
			MaxBackoff:                 30 * time.Millisecond,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case err := <-done:
		t.Fatalf("supervisor exited instead of starting degraded: %v\nstderr:\n%s", err, safeStderr.String())
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for degraded Manager/Ingress readiness\nstderr:\n%s", safeStderr.String())
	}

	if !strings.Contains(safeStderr.String(), "backfill reader not ready") {
		t.Fatalf("expected degraded backfill reader warning in stderr, got:\n%s", safeStderr.String())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("supervisor shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not shut down cleanly")
	}
}

func TestBackfillReaderStopsCleanlyOnLauncherShutdown(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	eventFile := filepath.Join(t.TempDir(), "events.log")
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	allReady := make(chan struct{})
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
		"CPAMP_TEST_EVENT_FILE="+eventFile,
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               &bytes.Buffer{},
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 3 * time.Second,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatal("timed out waiting for allReady")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}

	eventsBytes, err := os.ReadFile(eventFile)
	if err != nil {
		t.Fatalf("read backfill-reader event file: %v", err)
	}
	events := string(eventsBytes)
	if !strings.Contains(events, "sigterm:backfill-reader:") || !strings.Contains(events, "exit:backfill-reader:") {
		t.Fatalf("expected backfill-reader to receive SIGTERM and exit cleanly on shutdown; events=%q", events)
	}
}

func TestBackfillReaderNonZeroExitRestartsUntilCleanRetire(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	crashCountFile := filepath.Join(t.TempDir(), "crash-count")
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	var readerStarts atomic.Int32
	allReady := make(chan struct{})
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	// Attempt 1 serves /healthz for 80ms then crashes non-zero; attempt 2 stays running until /v1/retire.
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
		"CPAMP_TEST_CRASH_SEQUENCE_FILE="+crashCountFile,
		"CPAMP_TEST_CRASH_DURATIONS_MS=80,0",
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               safeStderr,
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 3 * time.Second,
			InitialBackoff:             20 * time.Millisecond,
			MaxBackoff:                 40 * time.Millisecond,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnChildStart: func(name string, _ int) {
			if name == "backfill-reader" {
				readerStarts.Add(1)
			}
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for allReady; stderr:\n%s", safeStderr.String())
	}

	// Wait for attempt 1 crash and attempt 2 restart.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if readerStarts.Load() >= 2 && backfillReaderHealthOK(context.Background(), sockPath, 200*time.Millisecond) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if readerStarts.Load() < 2 {
		cancel()
		t.Fatalf("expected non-zero backfill-reader crash to restart, starts=%d", readerStarts.Load())
	}

	// Cleanly retire attempt 2 and verify no third start occurs.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	resp, err := client.Post("http://backfill-reader/v1/retire", "application/json", strings.NewReader(`{}`))
	if err != nil {
		cancel()
		t.Fatalf("POST /v1/retire on attempt 2: %v", err)
	}
	_ = resp.Body.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(safeStderr.String(), "retired without restart") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(safeStderr.String(), "retired without restart") {
		cancel()
		t.Fatalf("expected retirement log after attempt 2 clean exit, stderr:\n%s", safeStderr.String())
	}
	time.Sleep(100 * time.Millisecond)
	if got := readerStarts.Load(); got != 2 {
		cancel()
		t.Fatalf("readerStarts = %d, want 2 (must not restart after clean exit 0)", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestBackfillReaderSelfRetiresDuringTrialWithoutAbortingTrial(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.1")
	store := newTestNativeSlotStore(fx)

	slotArchive, slotSHA := buildRealBinarySlotArchive(t, fx.TestSelfExe, "v2.0.0-beta.2", slotSubprocessBehavior{})
	if _, _, err := store.StageSlotArchive(bytes.NewReader(slotArchive), "v2.0.0-beta.2", slotSHA, int64(len(slotArchive)), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSlotState(SlotState{
		SchemaVersion:            1,
		State:                    SlotStateTrial,
		ActiveSlot:               "v2.0.0-beta.2",
		BaseVersionAtSwitch:      "v2.0.0-beta.1",
		SnapshotDir:              writeVerifiedSnapshotDir(t, fx.DataDir, "pre-backfill", []byte("db"), []byte("key")),
		TrialID:                  "attempt-0123456789abcdef",
		ActiveAttemptID:          "attempt-0123456789abcdef",
		SchemaGeneration:         1,
		PreviousSchemaGeneration: 1,
	}); err != nil {
		t.Fatal(err)
	}

	sockPath := makeTestLauncherBackfillSocket(t)
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	timings := TimingConfig{
		ReadinessPollInterval:          15 * time.Millisecond,
		BackfillReaderReadyTimeout:     3 * time.Second,
		TrialWatchdogTimeout:           8 * time.Second,
		TrialStabilizationWindow:       250 * time.Millisecond,
		TrialEmbeddedReadyTimeout:      2 * time.Second,
		TrialEmbeddedReadyPollInterval: 20 * time.Millisecond,
		DrainTimeout:                   100 * time.Millisecond,
		IngressDrainGraceExtra:         100 * time.Millisecond,
		ManagerShutdownTimeout:         100 * time.Millisecond,
		SupervisorShutdownTimeout:      100 * time.Millisecond,
		SIGKILLReapWait:                100 * time.Millisecond,
	}

	cfg := buildTrialSupervisorTestConfig(t, fx, store, "v2.0.0-beta.2", "trial-token", safeStderr)
	cfg.Timings = timings
	// Serve /healthz briefly and then exit cleanly with status 0 during the trial stabilization window.
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
		"CPAMP_TEST_EXIT_ZERO_AFTER_MS=120",
	)
	cfg.BackfillReaderSpec = &readerSpec
	cfg.BackfillReaderSocket = sockPath

	var readerStarts atomic.Int32
	cfg.OnChildStart = func(name string, _ int) {
		if name == "backfill-reader" {
			readerStarts.Add(1)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type runResult struct {
		tr  *ExecTransition
		err error
	}
	done := make(chan runResult, 1)
	go func() {
		tr, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- runResult{tr: tr, err: err}
	}()

	// Wait until trial commits cleanly to SlotStateCommitted despite backfill-reader retiring mid-trial.
	deadline := time.Now().Add(8 * time.Second)
	committed := false
	for time.Now().Before(deadline) {
		st, exists, err := store.ReadSlotStateIfExists()
		if err == nil && exists && st.State == SlotStateCommitted {
			committed = true
			break
		}
		select {
		case res := <-done:
			t.Fatalf("supervisor exited unexpectedly during trial: tr=%+v err=%v\nstderr:\n%s", res.tr, res.err, safeStderr.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !committed {
		cancel()
		t.Fatalf("trial did not commit to active after backfill-reader clean exit 0; stderr:\n%s", safeStderr.String())
	}
	if got := readerStarts.Load(); got != 1 {
		cancel()
		t.Fatalf("readerStarts = %d, want 1", got)
	}

	cancel()
	select {
	case res := <-done:
		if res.err != nil || res.tr != nil {
			t.Fatalf("expected clean shutdown without rollback transition, got tr=%+v err=%v", res.tr, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

type lockedTestWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedTestWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *lockedTestWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestBackfillReaderShutdownWaitsForIngressAndManagerExit(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	eventFile := filepath.Join(t.TempDir(), "events.log")
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	allReady := make(chan struct{})
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
		"CPAMP_TEST_EVENT_FILE="+eventFile,
		"CPAMP_TEST_SIGTERM_EXIT_CODE=2",
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
			"CPAMP_TEST_EVENT_FILE="+eventFile,
		),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SIGTERM_DELAY_MS=120",
		),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr,
			"CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr,
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SIGTERM_DELAY_MS=40",
		),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               &bytes.Buffer{},
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 3 * time.Second,
			DrainTimeout:               500 * time.Millisecond,
			IngressDrainGraceExtra:     200 * time.Millisecond,
			ManagerShutdownTimeout:     1 * time.Second,
			SupervisorShutdownTimeout:  500 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatal("timed out waiting for allReady")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}

	events := parseEvents(t, eventFile)
	idx := func(kind, role string) int {
		for i, ev := range events {
			if ev.Kind == kind && ev.Role == role {
				return i
			}
		}
		return -1
	}
	ingExit := idx("exit", "ingress")
	mgrSigterm := idx("sigterm", "manager")
	mgrExit := idx("exit", "manager")
	bfrSigterm := idx("sigterm", "backfill-reader")
	if ingExit < 0 || mgrSigterm < 0 || mgrExit < 0 || bfrSigterm < 0 {
		t.Fatalf("missing expected shutdown events: %+v", events)
	}
	if !(ingExit < mgrSigterm && mgrExit < bfrSigterm) {
		t.Fatalf("expected ingress exit (%d) < manager sigterm (%d) and manager exit (%d) < backfill-reader sigterm (%d); events=%+v",
			ingExit, mgrSigterm, mgrExit, bfrSigterm, events)
	}
}

func TestBackfillReaderFastFailOnPrematureExitAndCleansStaleSocket(t *testing.T) {
	cases := []struct {
		name            string
		extraEnv        string
		plantStaleSock  bool
		wantWarnSubstr  string
		forbidLogSubstr string
	}{
		{
			name:            "premature non-zero exit aborts immediately and cleans stale socket",
			extraEnv:        "CPAMP_TEST_EXIT_AFTER_MS=10",
			plantStaleSock:  true,
			wantWarnSubstr:  "backfill reader not ready",
			forbidLogSubstr: "retired without restart",
		},
		{
			name:            "premature exit 0 before healthz treated as startup failure not retirement",
			extraEnv:        "CPAMP_TEST_EXIT_ZERO_AFTER_MS=10",
			plantStaleSock:  true,
			wantWarnSubstr:  "backfill reader not ready",
			forbidLogSubstr: "retired without restart",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sockPath := makeTestLauncherBackfillSocket(t)
			if tc.plantStaleSock {
				ln, err := net.Listen("unix", sockPath)
				if err != nil {
					t.Fatalf("plant stale socket: %v", err)
				}
				ln.(*net.UnixListener).SetUnlinkOnClose(false)
				_ = ln.Close()
			}

			mgrAddr := reserveLoopbackAddr(t)
			supAddr := reserveLoopbackAddr(t)
			ingAddr := reserveLoopbackAddr(t)
			adminAddr := reserveLoopbackAddr(t)

			var readerStarts atomic.Int32
			var socketExistedAtManagerStart atomic.Bool
			allReady := make(chan struct{})
			var stderrBuf bytes.Buffer
			var mu sync.Mutex
			safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

			readerSpec := helperChildSpec(t, "backfill-reader", tc.extraEnv)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			cfg := SupervisorConfig{
				SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
				BackfillReaderSpec:   &readerSpec,
				BackfillReaderSocket: sockPath,
				ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
				IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
				SupervisorTCPAddr:    supAddr,
				ManagerHealthURL:     "http://" + mgrAddr + "/health",
				IngressPublicTCPAddr: ingAddr,
				IngressAdminTCPAddr:  adminAddr,
				Stdout:               &bytes.Buffer{},
				Stderr:               safeStderr,
				Timings: TimingConfig{
					ReadinessPollInterval:      15 * time.Millisecond,
					BackfillReaderReadyTimeout: 10 * time.Second,
					InitialBackoff:             20 * time.Millisecond,
					MaxBackoff:                 40 * time.Millisecond,
					DrainTimeout:               100 * time.Millisecond,
					IngressDrainGraceExtra:     100 * time.Millisecond,
					ManagerShutdownTimeout:     100 * time.Millisecond,
					SupervisorShutdownTimeout:  100 * time.Millisecond,
					SIGKILLReapWait:            100 * time.Millisecond,
				},
				OnChildStart: func(name string, _ int) {
					if name == "backfill-reader" {
						readerStarts.Add(1)
					}
					if name == "manager" {
						if _, err := os.Lstat(sockPath); err == nil {
							socketExistedAtManagerStart.Store(true)
						}
					}
				},
				OnAllReady: func() {
					close(allReady)
				},
			}

			start := time.Now()
			done := make(chan error, 1)
			go func() {
				_, err := RunSupervisorWithSlotTransition(ctx, cfg)
				done <- err
			}()

			select {
			case <-allReady:
			case err := <-done:
				t.Fatalf("supervisor exited instead of starting degraded: %v\nstderr:\n%s", err, safeStderr.String())
			case <-time.After(4 * time.Second):
				cancel()
				t.Fatalf("timed out waiting for fast-fail degraded readiness\nstderr:\n%s", safeStderr.String())
			}
			elapsed := time.Since(start)
			if elapsed > 3*time.Second {
				t.Fatalf("premature backfill-reader exit took %s (expected fast-fail well below 10s ReadyTimeout)", elapsed)
			}
			if socketExistedAtManagerStart.Load() {
				t.Fatal("stale backfill-reader socket still existed when Manager started")
			}
			if got := readerStarts.Load(); got != 1 {
				t.Fatalf("readerStarts = %d, want 1", got)
			}
			stderrText := safeStderr.String()
			if !strings.Contains(stderrText, tc.wantWarnSubstr) {
				t.Fatalf("expected %q in stderr, got:\n%s", tc.wantWarnSubstr, stderrText)
			}
			if strings.Contains(stderrText, tc.forbidLogSubstr) {
				t.Fatalf("stderr unexpectedly contained %q:\n%s", tc.forbidLogSubstr, stderrText)
			}

			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("shutdown returned error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown timed out")
			}
		})
	}
}

func TestBackfillReaderStartupCancelDoesNotLogDegradedFallback(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	supAddr := reserveLoopbackAddr(t)
	mgrAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	readerStarted := make(chan struct{})
	var startedOnce sync.Once
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	// Stays alive without binding the socket so startup waits on readiness.
	readerSpec := helperChildSpec(t, "backfill-reader")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               safeStderr,
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 10 * time.Second,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnChildStart: func(name string, _ int) {
			if name == "backfill-reader" {
				startedOnce.Do(func() { close(readerStarted) })
			}
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-readerStarted:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for backfill-reader start")
	}
	time.Sleep(40 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunSupervisorWithSlotTransition returned error on cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not exit after cancel during backfill-reader startup")
	}

	if strings.Contains(safeStderr.String(), "backfill reader not ready") {
		t.Fatalf("unexpected degraded fallback warning on cancellation:\n%s", safeStderr.String())
	}
}

func TestBackfillReaderExternalSIGTERMTriggersRestartNotRetirement(t *testing.T) {
	sockPath := makeTestLauncherBackfillSocket(t)
	mgrAddr := reserveLoopbackAddr(t)
	supAddr := reserveLoopbackAddr(t)
	ingAddr := reserveLoopbackAddr(t)
	adminAddr := reserveLoopbackAddr(t)

	var readerStarts atomic.Int32
	var readerPID atomic.Int32
	allReady := make(chan struct{})
	var stderrBuf bytes.Buffer
	var mu sync.Mutex
	safeStderr := &lockedTestWriter{mu: &mu, buf: &stderrBuf}

	// Matches real `cpamp upgrade backfill-reader`: SIGTERM without /v1/retire exits non-zero.
	readerSpec := helperChildSpec(t, "backfill-reader",
		"CPAMP_TEST_UNIX_HEALTH_SOCKET="+sockPath,
		"CPAMP_TEST_SIGTERM_EXIT_CODE=2",
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := SupervisorConfig{
		SupervisorSpec:       helperChildSpec(t, "supervisor", "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
		BackfillReaderSpec:   &readerSpec,
		BackfillReaderSocket: sockPath,
		ManagerSpec:          helperChildSpec(t, "manager", "CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr),
		IngressSpec:          helperChildSpec(t, "ingress", "CPAMP_TEST_TCP_LISTEN_ADDR="+ingAddr, "CPAMP_TEST_HTTP_LISTEN_ADDR="+adminAddr),
		SupervisorTCPAddr:    supAddr,
		ManagerHealthURL:     "http://" + mgrAddr + "/health",
		IngressPublicTCPAddr: ingAddr,
		IngressAdminTCPAddr:  adminAddr,
		Stdout:               &bytes.Buffer{},
		Stderr:               safeStderr,
		Timings: TimingConfig{
			ReadinessPollInterval:      15 * time.Millisecond,
			BackfillReaderReadyTimeout: 3 * time.Second,
			InitialBackoff:             20 * time.Millisecond,
			MaxBackoff:                 40 * time.Millisecond,
			DrainTimeout:               100 * time.Millisecond,
			IngressDrainGraceExtra:     100 * time.Millisecond,
			ManagerShutdownTimeout:     100 * time.Millisecond,
			SupervisorShutdownTimeout:  100 * time.Millisecond,
			SIGKILLReapWait:            100 * time.Millisecond,
		},
		OnChildStart: func(name string, pid int) {
			if name == "backfill-reader" {
				readerStarts.Add(1)
				readerPID.Store(int32(pid))
			}
		},
		OnAllReady: func() {
			close(allReady)
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := RunSupervisorWithSlotTransition(ctx, cfg)
		done <- err
	}()

	select {
	case <-allReady:
	case err := <-done:
		t.Fatalf("supervisor exited before ready: %v\nstderr:\n%s", err, safeStderr.String())
	case <-time.After(8 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for allReady\nstderr:\n%s", safeStderr.String())
	}

	pid1 := int(readerPID.Load())
	if pid1 <= 0 {
		cancel()
		t.Fatal("missing initial backfill-reader PID")
	}
	if err := syscall.Kill(pid1, syscall.SIGTERM); err != nil {
		cancel()
		t.Fatalf("send external SIGTERM to backfill-reader pid %d: %v", pid1, err)
	}

	// Wait for launcher to restart backfill-reader instead of retiring it.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if readerStarts.Load() >= 2 && int(readerPID.Load()) != pid1 && backfillReaderHealthOK(context.Background(), sockPath, 200*time.Millisecond) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if readerStarts.Load() < 2 {
		cancel()
		t.Fatalf("expected external SIGTERM to trigger restart, readerStarts=%d\nstderr:\n%s", readerStarts.Load(), safeStderr.String())
	}
	if strings.Contains(safeStderr.String(), "retired without restart") {
		cancel()
		t.Fatalf("external SIGTERM falsely retired backfill-reader:\n%s", safeStderr.String())
	}

	// Now retire cleanly via /v1/retire and confirm no 3rd start occurs.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	resp, err := client.Post("http://backfill-reader/v1/retire", "application/json", strings.NewReader(`{}`))
	if err != nil {
		cancel()
		t.Fatalf("POST /v1/retire: %v", err)
	}
	_ = resp.Body.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(safeStderr.String(), "retired without restart") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(safeStderr.String(), "retired without restart") {
		cancel()
		t.Fatalf("expected retirement log after /v1/retire, stderr:\n%s", safeStderr.String())
	}
	time.Sleep(100 * time.Millisecond)
	if got := readerStarts.Load(); got != 2 {
		cancel()
		t.Fatalf("readerStarts = %d, want 2 after clean /v1/retire", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestMarkReadyForRetireRequiresMatchingLiveGeneration(t *testing.T) {
	svc := newManagedService(ChildSpec{Name: "backfill-reader"})
	svc.retireOnCleanExit = true

	// No child started yet.
	if svc.markReadyForRetire(0) || svc.markReadyForRetire(1) {
		t.Fatal("markReadyForRetire succeeded before child start")
	}

	// Active generation 1 child.
	child := &runningChild{pid: 12345, exitCh: make(chan struct{})}
	svc.mu.Lock()
	svc.starts = 1
	svc.current = child
	svc.mu.Unlock()

	// Mismatched generation must fail.
	if svc.markReadyForRetire(2) {
		t.Fatal("markReadyForRetire succeeded for mismatched generation")
	}

	// Already-exited child (exitCh closed) must fail.
	close(child.exitCh)
	if svc.markReadyForRetire(1) {
		t.Fatal("markReadyForRetire succeeded after child exitCh closed")
	}

	// Live generation 2 child when stopped must fail.
	liveChild := &runningChild{pid: 12346, exitCh: make(chan struct{})}
	svc.mu.Lock()
	svc.starts = 2
	svc.reapedCount = 1
	svc.current = liveChild
	svc.stopped = true
	svc.mu.Unlock()
	if svc.markReadyForRetire(2) {
		t.Fatal("markReadyForRetire succeeded while service stopped")
	}

	// Live unstopped generation 2 child succeeds.
	svc.mu.Lock()
	svc.stopped = false
	svc.mu.Unlock()
	if !svc.markReadyForRetire(2) {
		t.Fatal("markReadyForRetire failed for matching live unstopped generation")
	}
	svc.mu.Lock()
	ready := svc.readyForRetire
	svc.mu.Unlock()
	if !ready {
		t.Fatal("expected readyForRetire=true after successful markReadyForRetire")
	}
}
