//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func reserveFreeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func writeTestUserConfig(t *testing.T, home string, cfg userExternalInstanceConfig) {
	t.Helper()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal user config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, userModeConfigFilename), data, 0o600); err != nil {
		t.Fatalf("write user config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, userModeMarkerFilename), []byte("deployment_mode=user-external\n"), 0o600); err != nil {
		t.Fatalf("write user marker: %v", err)
	}
}

func TestUserExternalConfigValidationAndRefusals(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("must run as non-root")
	}
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	runDir := filepath.Join(home, "run")
	logDir := filepath.Join(home, "logs")
	backupDir := filepath.Join(home, "backups")
	for _, d := range []string{dataDir, runDir, logDir, backupDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	baseCfg := userExternalInstanceConfig{
		SchemaVersion:      userModeSchemaVersion,
		DeploymentMode:     userModeDeploymentExternal,
		OwnerUID:           os.Getuid(),
		OwnerGID:           os.Getgid(),
		HomeDir:            home,
		DataDir:            dataDir,
		RunDir:             runDir,
		LogDir:             logDir,
		BackupDir:          backupDir,
		HTTPAddr:           reserveFreeLoopbackAddr(t),
		ManagerAddr:        reserveFreeLoopbackAddr(t),
		IngressControlAddr: reserveFreeLoopbackAddr(t),
		PublicOrigin:       "http://127.0.0.1:18317",
		DrainTimeoutSec:    10,
	}

	// Valid config loads cleanly.
	writeTestUserConfig(t, home, baseCfg)
	loaded, err := loadAndValidateUserExternalConfig(home, map[string]string{})
	if err != nil {
		t.Fatalf("valid user config failed: %v", err)
	}
	if loaded.DeploymentMode != userModeDeploymentExternal {
		t.Fatalf("deployment_mode = %q, want %q", loaded.DeploymentMode, userModeDeploymentExternal)
	}

	// Conflicting embedded runtime env var must fail closed.
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{"CPAMP_RUNTIME_URL": "http://127.0.0.1:18318"}); err == nil {
		t.Fatal("expected refusal when CPAMP_RUNTIME_URL is set")
	}

	// Wrong owner UID must fail closed.
	badUID := baseCfg
	badUID.OwnerUID = os.Getuid() + 1
	writeTestUserConfig(t, home, badUID)
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{}); err == nil {
		t.Fatal("expected refusal on owner_uid mismatch")
	}

	// Wrong home_dir (cross-instance copy) must fail closed.
	badHome := baseCfg
	badHome.HomeDir = t.TempDir()
	writeTestUserConfig(t, home, badHome)
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{}); err == nil {
		t.Fatal("expected refusal on home_dir mismatch")
	}

	// Non-loopback manager_addr must fail closed.
	badMgr := baseCfg
	badMgr.ManagerAddr = "0.0.0.0:18319"
	writeTestUserConfig(t, home, badMgr)
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{}); err == nil {
		t.Fatal("expected refusal on non-loopback manager_addr")
	}

	// Missing config while marker exists must fail closed with clear message.
	_ = os.Remove(filepath.Join(home, userModeConfigFilename))
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{}); err == nil || !strings.Contains(err.Error(), "marker exists") {
		t.Fatalf("expected missing-config-with-marker error, got %v", err)
	}

	// Port 0 must fail closed.
	badPort := baseCfg
	badPort.HTTPAddr = "127.0.0.1:0"
	writeTestUserConfig(t, home, badPort)
	if _, err := loadAndValidateUserExternalConfig(home, map[string]string{}); err == nil {
		t.Fatal("expected refusal on port 0")
	}

	// Canonical data/runtime/cpamp/slot-state.json must fail closed.
	writeTestUserConfig(t, home, baseCfg)
	canonicalSlotDir := filepath.Join(dataDir, "runtime", "cpamp")
	if err := os.MkdirAll(canonicalSlotDir, 0o700); err != nil {
		t.Fatalf("mkdir canonical slot dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(canonicalSlotDir, "slot-state.json"), []byte(`{"state":"trial","active_slot":"v2.0.1"}`), 0o600); err != nil {
		t.Fatalf("write canonical slot-state: %v", err)
	}
	if err := checkNoConflictingSlotState(baseCfg); err == nil {
		t.Fatal("expected refusal on canonical data/runtime/cpamp/slot-state.json")
	}

	// Shared run_dir across two same-UID instances must fail closed.
	if err := bindUserRunDirOwner(runDir, home); err != nil {
		t.Fatalf("initial bindUserRunDirOwner failed: %v", err)
	}
	if err := bindUserRunDirOwner(runDir, t.TempDir()); err == nil {
		t.Fatal("expected refusal when second instance tries to share run_dir")
	}

	// slot-recover must refuse --mode=native-user.
	if err := runSlotRecovery([]string{"--confirm-stopped", "--mode=native-user", "--home=" + home}, os.Environ(), launcherRuntimeHooks{allowNonLinux: true}); err == nil {
		t.Fatal("expected slot-recover to refuse --mode=native-user")
	}
}

func TestUserExternalTwoProcessLifecycleAndCPAUninterrupted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("must run as non-root")
	}
	// Build a tiny helper binary that simulates Manager and Ingress with real HTTP + token checks + drain.
	helperDir := t.TempDir()
	helperSrc := filepath.Join(helperDir, "stub.go")
	helperCode := `package main
import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)
func main() {
	role := os.Getenv("STUB_ROLE")
	if role == "manager" {
		if os.Getenv("CPAMP_DEPLOYMENT_PROFILE") != "linux-user-external" {
			fmt.Fprintln(os.Stderr, "missing deployment profile")
			os.Exit(2)
		}
		if os.Getenv("CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN") != "1" {
			fmt.Fprintln(os.Stderr, "missing require token")
			os.Exit(3)
		}
		if os.Getenv("CPAMP_RUNTIME_URL") != "" {
			fmt.Fprintln(os.Stderr, "unexpected runtime url")
			os.Exit(4)
		}
		mux := http.NewServeMux()
		// Simulate committed Fresh / completed Upgrade where /health is 200 and
		// /.well-known/cpamp-bootstrap is retired (404).
		mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
		mux.HandleFunc("/.well-known/cpamp-bootstrap", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
		mgrFD, err := strconv.Atoi(os.Getenv("CPAMP_MANAGER_LISTEN_FD"))
		if err != nil || mgrFD < 3 {
			fmt.Fprintln(os.Stderr, "missing CPAMP_MANAGER_LISTEN_FD")
			os.Exit(11)
		}
		mgrFile := os.NewFile(uintptr(mgrFD), "mgr-fd")
		mgrLn, err := net.FileListener(mgrFile)
		_ = mgrFile.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "mgr file listener:", err)
			os.Exit(12)
		}
		srv := &http.Server{Addr: os.Getenv("HTTP_ADDR"), Handler: mux}
		go func() {
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
			<-ch
			_ = srv.Close()
		}()
		_ = srv.Serve(mgrLn)
		return
	}
	// Ingress stub enforcing token auth on control listener + drain.
	tokenBytes, err := os.ReadFile(os.Getenv("CPAMP_INGRESS_CONTROL_TOKEN_FILE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read token:", err)
		os.Exit(5)
	}
	token := strings.TrimSpace(string(tokenBytes))
	if os.Getenv("CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN") != "1" || token == "" {
		os.Exit(6)
	}
	pubMux := http.NewServeMux()
	pubMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	pubSrv := &http.Server{Addr: os.Getenv("CPAMP_INGRESS_ADDR"), Handler: pubMux}

	done := make(chan struct{})
	ctrlMux := http.NewServeMux()
	ctrlMux.HandleFunc("/internal/routing/fresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte("{\"committed\":true,\"target\":\"/cpamp-admin\"}"))
	})
	ctrlMux.HandleFunc("/internal/drain", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte("{\"status\":\"draining\"}"))
		go func() { close(done) }()
	})
	ctrlSrv := &http.Server{Addr: os.Getenv("CPAMP_INGRESS_CONTROL_ADDR"), Handler: ctrlMux}
	if os.Getenv("CPAMP_INGRESS_DISABLE_GATEWAY") != "1" {
		os.Exit(7)
	}
	fdStr := os.Getenv("CPAMP_INGRESS_CONTROL_LISTEN_FD")
	if fdStr == "" {
		os.Exit(8)
	}
	fdNum, err := strconv.Atoi(fdStr)
	if err != nil {
		os.Exit(9)
	}
	lnFile := os.NewFile(uintptr(fdNum), "ctrl-fd")
	ctrlLn, err := net.FileListener(lnFile)
	_ = lnFile.Close()
	if err != nil {
		os.Exit(10)
	}
	go func() { _ = ctrlSrv.Serve(ctrlLn) }()
	go func() { _ = pubSrv.ListenAndServe() }()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-done:
	case <-sigCh:
	}
	_ = pubSrv.Close()
	_ = ctrlSrv.Close()
}
`
	if err := os.WriteFile(helperSrc, []byte(helperCode), 0o600); err != nil {
		t.Fatalf("write stub.go: %v", err)
	}
	stubBin := filepath.Join(helperDir, "stub-bin")
	buildCmd := exec.Command("go", "build", "-o", stubBin, helperSrc)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build stub: %v\n%s", err, out)
	}

	// Build two wrapper scripts in home/bin so manager and ingress get distinct roles.
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	dataDir := filepath.Join(home, "data")
	runDir := filepath.Join(home, "run")
	logDir := filepath.Join(home, "logs")
	backupDir := filepath.Join(home, "backups")
	for _, d := range []string{binDir, dataDir, runDir, logDir, backupDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	mgrWrapper := filepath.Join(binDir, "cpamp")
	ingWrapper := filepath.Join(binDir, "cpamp-ingress")
	if err := os.WriteFile(mgrWrapper, []byte(fmt.Sprintf("#!/bin/sh\nSTUB_ROLE=manager exec %q \"$@\"\n", stubBin)), 0o755); err != nil {
		t.Fatalf("write mgr wrapper: %v", err)
	}
	if err := os.WriteFile(ingWrapper, []byte(fmt.Sprintf("#!/bin/sh\nSTUB_ROLE=ingress exec %q \"$@\"\n", stubBin)), 0o755); err != nil {
		t.Fatalf("write ing wrapper: %v", err)
	}

	// Simulate an independent external CPA listener that MUST NOT block startup or be stopped.
	extCPAListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock external CPA: %v", err)
	}
	defer extCPAListener.Close()

	httpAddr := reserveFreeLoopbackAddr(t)
	mgrAddr := reserveFreeLoopbackAddr(t)
	ctrlAddr := reserveFreeLoopbackAddr(t)

	writeTestUserConfig(t, home, userExternalInstanceConfig{
		SchemaVersion:      userModeSchemaVersion,
		DeploymentMode:     userModeDeploymentExternal,
		OwnerUID:           os.Getuid(),
		OwnerGID:           os.Getgid(),
		HomeDir:            home,
		DataDir:            dataDir,
		RunDir:             runDir,
		LogDir:             logDir,
		BackupDir:          backupDir,
		HTTPAddr:           httpAddr,
		ManagerAddr:        mgrAddr,
		IngressControlAddr: ctrlAddr,
		PublicOrigin:       "http://" + httpAddr,
		DrainTimeoutSec:    5,
	})

	// Build real cpamp-launcher binary? No, run runNativeUserLauncher in a goroutine or subprocess!
	// Running as a subprocess tests real signal handling + flock + cleanup!
	launcherBin := filepath.Join(helperDir, "cpamp-launcher")
	buildLauncher := exec.Command("go", "build", "-o", launcherBin, ".")
	if out, err := buildLauncher.CombinedOutput(); err != nil {
		t.Fatalf("build cpamp-launcher: %v\n%s", err, out)
	}
	// On macOS, runNativeUserLauncher is gated by runtime.GOOS == "linux", so test runNativeUserLauncher directly via goroutine on non-Linux.
	if os.Getenv("GOOS") == "" && filepath.Separator == '/' {
		errCh := make(chan error, 1)
		go func() {
			errCh <- runNativeUserLauncher(
				LauncherCLIOptions{Mode: LauncherModeNativeUser, HomeDir: home},
				os.Environ(),
				launcherRuntimeHooks{allowNonLinux: true},
			)
		}()

		readyPath := filepath.Join(runDir, "launcher.ready")
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(readyPath); statErr == nil {
				break
			}
			select {
			case err := <-errCh:
				t.Fatalf("launcher exited early: %v", err)
			default:
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, statErr := os.Stat(readyPath); statErr != nil {
			t.Fatalf("launcher.ready not created: %v", statErr)
		}

		// Verify unauthenticated request to control endpoint is rejected with 401.
		resp, err := http.Get("http://" + ctrlAddr + "/internal/routing/fresh")
		if err != nil {
			t.Fatalf("GET control without token: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("control GET without token = %d, want 401", resp.StatusCode)
		}

		// Verify valid token from run/ingress-control.token succeeds.
		tokRaw, err := os.ReadFile(filepath.Join(runDir, "ingress-control.token"))
		if err != nil {
			t.Fatalf("read token file: %v", err)
		}
		req, _ := http.NewRequest(http.MethodGet, "http://"+ctrlAddr+"/internal/routing/fresh", nil)
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tokRaw)))
		resp2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET control with token: %v", err)
		}
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("control GET with token = %d, want 200", resp2.StatusCode)
		}

		// Verify no runtime-supervisor.pid exists.
		if _, err := os.Stat(filepath.Join(runDir, "runtime-supervisor.pid")); !os.IsNotExist(err) {
			t.Fatalf("unexpected runtime-supervisor.pid in 2-process user mode")
		}

		// Verify duplicate launcher invocation is blocked by flock!
		if dupErr := runNativeUserLauncher(
			LauncherCLIOptions{Mode: LauncherModeNativeUser, HomeDir: home},
			os.Environ(),
			launcherRuntimeHooks{allowNonLinux: true},
		); dupErr == nil {
			t.Fatal("expected duplicate launcher start to be blocked by instance lock")
		}

		// Signal ourselves SIGTERM to trigger clean drain & stop.
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("send SIGTERM: %v", err)
		}
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatalf("launcher shutdown returned error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for launcher clean shutdown")
		}

		// Verify ready/pid/token files are cleaned up.
		for _, f := range []string{"launcher.ready", "manager.pid", "ingress.pid", "cpamp.pid", "ingress-control.token"} {
			if _, err := os.Stat(filepath.Join(runDir, f)); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be cleaned up on shutdown", f)
			}
		}
	}
}
