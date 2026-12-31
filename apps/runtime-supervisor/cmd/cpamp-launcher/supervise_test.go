//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestMain(m *testing.M) {
	if maybeRunSlotSubprocessFromTestMain() {
		return
	}
	if role := os.Getenv("CPAMP_TEST_HELPER_ROLE"); role != "" {
		runTestHelperProcess(role)
		return
	}
	os.Exit(m.Run())
}

func runTestHelperProcess(role string) {
	if role == "detached-stdout-holder" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	eventFile := os.Getenv("CPAMP_TEST_EVENT_FILE")
	recordEvent := func(kind string) {
		if eventFile == "" {
			return
		}
		f, err := os.OpenFile(eventFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(f, "%s:%s:%d:%d\n", kind, role, os.Getpid(), time.Now().UnixMilli())
		_ = f.Close()
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	if subPIDFile := os.Getenv("CPAMP_TEST_SPAWN_SUBCHILD_PID_FILE"); subPIDFile != "" {
		subCmd := exec.Command(os.Args[0])
		subCmd.Env = append(os.Environ(),
			"CPAMP_TEST_HELPER_ROLE=cpa-subchild",
			"CPAMP_TEST_SPAWN_SUBCHILD_PID_FILE=",
			"CPAMP_TEST_EXIT_AFTER_MS=",
			"CPAMP_TEST_IGNORE_SIGTERM=1",
		)
		if err := subCmd.Start(); err == nil && subCmd.Process != nil {
			_ = os.WriteFile(subPIDFile, []byte(strconv.Itoa(subCmd.Process.Pid)), 0o600)
		}
	}

	if holderPIDFile := os.Getenv("CPAMP_TEST_SPAWN_DETACHED_STDOUT_HOLDER_PID_FILE"); holderPIDFile != "" {
		holderCmd := exec.Command(os.Args[0])
		holderCmd.Env = append(os.Environ(),
			"CPAMP_TEST_HELPER_ROLE=detached-stdout-holder",
			"CPAMP_TEST_SPAWN_DETACHED_STDOUT_HOLDER_PID_FILE=",
			"CPAMP_TEST_EVENT_FILE=",
		)
		holderCmd.Stdout = os.Stdout
		holderCmd.Stderr = os.Stderr
		holderCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := holderCmd.Start(); err == nil && holderCmd.Process != nil {
			_ = os.WriteFile(holderPIDFile, []byte(strconv.Itoa(holderCmd.Process.Pid)), 0o600)
		}
	}

	recordEvent("start")
	fmt.Printf("started %s pid=%d\n", role, os.Getpid())

	if readyFile := os.Getenv("CPAMP_TEST_READY_FILE"); readyFile != "" {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(readyFile); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	if delayMS, _ := strconv.Atoi(os.Getenv("CPAMP_TEST_READY_DELAY_MS")); delayMS > 0 {
		time.Sleep(time.Duration(delayMS) * time.Millisecond)
	}

	if tcpAddr := os.Getenv("CPAMP_TEST_TCP_LISTEN_ADDR"); tcpAddr != "" {
		ln, err := net.Listen("tcp", tcpAddr)
		if err == nil {
			defer ln.Close()
			go func() {
				for {
					conn, acceptErr := ln.Accept()
					if acceptErr != nil {
						return
					}
					_ = conn.Close()
				}
			}()
		}
	}

	if httpAddr := os.Getenv("CPAMP_TEST_HTTP_LISTEN_ADDR"); httpAddr != "" {
		ln, err := net.Listen("tcp", httpAddr)
		if err == nil {
			defer ln.Close()
			bootstrapOnly := os.Getenv("CPAMP_TEST_HTTP_BOOTSTRAP_ONLY") == "1"
			readOnlyUnavailable := os.Getenv("CPAMP_TEST_HTTP_READONLY_UNAVAILABLE") == "1"
			slowBootstrap := os.Getenv("CPAMP_TEST_HTTP_SLOW_BOOTSTRAP") == "1"
			unsettledGateFile := os.Getenv("CPAMP_TEST_HTTP_SETTLED_FILE")
			isSettled := func() bool {
				if unsettledGateFile == "" {
					return true
				}
				_, statErr := os.Stat(unsettledGateFile)
				return statErr == nil
			}
			mux := http.NewServeMux()
			mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
				if !isSettled() || bootstrapOnly || readOnlyUnavailable {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"ok":false}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			})
			mux.HandleFunc("/.well-known/cpamp-bootstrap", func(w http.ResponseWriter, r *http.Request) {
				if slowBootstrap {
					select {
					case <-time.After(600 * time.Millisecond):
					case <-r.Context().Done():
						return
					}
				}
				if !isSettled() || readOnlyUnavailable {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"status":"unavailable"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"mode":"fresh"}`))
			})
			mux.HandleFunc("/.well-known/cpamp-bootstrap/ui", func(w http.ResponseWriter, _ *http.Request) {
				if !isSettled() {
					http.NotFound(w, nil)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("<!doctype html>"))
			})
			srv := &http.Server{Handler: mux}
			go func() { _ = srv.Serve(ln) }()
		}
	}

	if unixSock := os.Getenv("CPAMP_TEST_UNIX_HEALTH_SOCKET"); unixSock != "" {
		_ = os.Remove(unixSock)
		ln, err := net.Listen("unix", unixSock)
		if err == nil {
			defer func() {
				_ = ln.Close()
				_ = os.Remove(unixSock)
			}()
			mux := http.NewServeMux()
			mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			})
			mux.HandleFunc("/v1/retire", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"retired":true}`))
				_ = http.NewResponseController(w).Flush()
				go func() {
					time.Sleep(10 * time.Millisecond)
					recordEvent("retire")
					os.Exit(0)
				}()
			})
			srv := &http.Server{Handler: mux}
			go func() { _ = srv.Serve(ln) }()
		}
	}

	if countFile := os.Getenv("CPAMP_TEST_CRASH_SEQUENCE_FILE"); countFile != "" {
		raw, _ := os.ReadFile(countFile)
		attempt, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		attempt++
		_ = os.WriteFile(countFile, []byte(strconv.Itoa(attempt)), 0o600)

		// Format of CPAMP_TEST_CRASH_DURATIONS_MS: comma-separated lifetimes per attempt (e.g. "15,15,220,0")
		// where 0 means stay running.
		durations := strings.Split(os.Getenv("CPAMP_TEST_CRASH_DURATIONS_MS"), ",")
		if attempt-1 < len(durations) {
			if lifeMS, err := strconv.Atoi(strings.TrimSpace(durations[attempt-1])); err == nil && lifeMS > 0 {
				time.Sleep(time.Duration(lifeMS) * time.Millisecond)
				recordEvent("crash")
				os.Exit(1)
			}
		}
	}

	if exitMS, _ := strconv.Atoi(os.Getenv("CPAMP_TEST_EXIT_AFTER_MS")); exitMS > 0 {
		time.Sleep(time.Duration(exitMS) * time.Millisecond)
		recordEvent("crash")
		os.Exit(1)
	}
	if exitZeroMS, _ := strconv.Atoi(os.Getenv("CPAMP_TEST_EXIT_ZERO_AFTER_MS")); exitZeroMS > 0 {
		time.Sleep(time.Duration(exitZeroMS) * time.Millisecond)
		recordEvent("retire")
		os.Exit(0)
	}

	// sigCh already registered before recording "start".
	for range sigCh {
		recordEvent("sigterm")
		if os.Getenv("CPAMP_TEST_IGNORE_SIGTERM") == "1" {
			continue
		}
		if termDelayMS, _ := strconv.Atoi(os.Getenv("CPAMP_TEST_SIGTERM_DELAY_MS")); termDelayMS > 0 {
			time.Sleep(time.Duration(termDelayMS) * time.Millisecond)
		}
		recordEvent("exit")
		if code, err := strconv.Atoi(os.Getenv("CPAMP_TEST_SIGTERM_EXIT_CODE")); err == nil && code != 0 {
			os.Exit(code)
		}
		os.Exit(0)
	}
}

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func helperChildSpec(t *testing.T, name string, extraEnv ...string) ChildSpec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=/",
		"CPAMP_TEST_HELPER_ROLE=" + name,
	}
	env = append(env, extraEnv...)
	return ChildSpec{
		Name:       name,
		Prefix:     "[" + name + "] ",
		Executable: exe,
		Dir:        t.TempDir(),
		Env:        env,
	}
}

func fastTimings() TimingConfig {
	return TimingConfig{
		InitialBackoff:                        30 * time.Millisecond,
		MaxBackoff:                            200 * time.Millisecond,
		HealthyUptimeReset:                    150 * time.Millisecond,
		SupervisorShortRunWindow:              120 * time.Millisecond,
		SupervisorMaxConsecutiveShortFailures: 5,
		DrainTimeout:                          80 * time.Millisecond,
		IngressDrainGraceExtra:                30 * time.Millisecond,
		ManagerShutdownTimeout:                100 * time.Millisecond,
		SupervisorShutdownTimeout:             100 * time.Millisecond,
		ProcessGroupKillGrace:                 60 * time.Millisecond,
		SIGKILLReapWait:                       50 * time.Millisecond,
		ChildIODrainTimeout:                   80 * time.Millisecond,
		ReadinessPollInterval:                 15 * time.Millisecond,
		UpgradeWorkerReadyTimeout:             250 * time.Millisecond,
		UpgradeWorkerMaxInitialFailures:       3,
	}
}

type recordedEvent struct {
	Kind   string
	Role   string
	PID    int
	TimeMS int64
}

func parseEvents(t *testing.T, eventFile string) []recordedEvent {
	t.Helper()
	data, err := os.ReadFile(eventFile)
	if err != nil {
		t.Fatalf("read event file: %v", err)
	}
	var out []recordedEvent
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) != 4 {
			continue
		}
		pid, _ := strconv.Atoi(parts[2])
		ts, _ := strconv.ParseInt(parts[3], 10, 64)
		out = append(out, recordedEvent{
			Kind:   parts[0],
			Role:   parts[1],
			PID:    pid,
			TimeMS: ts,
		})
	}
	return out
}

func waitForEvents(t *testing.T, eventFile string, minCount int, match func([]recordedEvent) bool) []recordedEvent {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(eventFile); err == nil {
			evs := parseEvents(t, eventFile)
			if len(evs) >= minCount && (match == nil || match(evs)) {
				return evs
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	evs, _ := os.ReadFile(eventFile)
	t.Fatalf("timed out waiting for events in %s; got:\n%s", eventFile, string(evs))
	return nil
}

func TestChildEnvironmentBuilders(t *testing.T) {
	prepared := &PreparedRuntime{
		DataDir:                 "/data",
		RuntimeRoot:             "/data/runtime",
		JournalPath:             "/data/runtime/supervisor/operations.sqlite",
		GatewayDir:              "/data/runtime/gateway",
		TokenFile:               "/data/runtime-secret/token",
		RuntimeToken:            strings.Repeat("a", 64),
		CPAUID:                  10001,
		CPAGID:                  10001,
		ManagerUID:              10002,
		ManagerGID:              10002,
		IngressUID:              10003,
		IngressGID:              10003,
		RuntimeAddr:             "127.0.0.1:9081",
		RuntimeIdentity:         "embedded-default",
		CPAExecutablePath:       "/usr/local/bin/cli-proxy-api",
		CPAArtifactManifestPath: "/usr/local/share/cpamp/runtime/cpa-artifact.json",
		RuntimeCPAAddr:          "127.0.0.1:8317",
	}
	containerEnv := map[string]string{
		"PATH":                      "/usr/local/bin:/usr/bin:/bin",
		"TZ":                        "UTC",
		"CPAMP_RUNTIME_TOKEN":       strings.Repeat("a", 64),
		runtimeListenFDEnv:          "3",
		"CPAMP_STORAGE_ID":          "cpamp-storage-0123456789abcdef0123456789abcdef",
		"CPAMP_PUBLIC_ORIGIN":       "https://cpamp.example.com",
		"EXAMPLE_PASSTHROUGH":       "1",
		"HTTP_ADDR":                 "0.0.0.0:9999",
		"CPAMP_RUNTIME_URL":         "http://127.0.0.1:19999",
		"CPAMP_RUNTIME_TOKEN_FILE":  "/tmp/wrong-token",
		"CPAMP_INGRESS_CONTROL_URL": "http://127.0.0.1:29999",
		"CPAMP_INGRESS_PUBLIC_URL":  "http://127.0.0.1:39999",
	}
	supEnv := parseEnvironMap(BuildSupervisorChildEnv(prepared, containerEnv))
	if supEnv["CPAMP_RUNTIME_TOKEN"] != prepared.RuntimeToken {
		t.Fatalf("supervisor missing CPAMP_RUNTIME_TOKEN")
	}
	if _, leaked := supEnv["EXAMPLE_PASSTHROUGH"]; leaked {
		t.Fatalf("supervisor leaked EXAMPLE_PASSTHROUGH")
	}
	if _, leaked := supEnv["CPAMP_INGRESS_PUBLIC_URL"]; leaked {
		t.Fatalf("supervisor leaked CPAMP_INGRESS_PUBLIC_URL")
	}
	if _, leaked := supEnv["CPAMP_STORAGE_ID"]; leaked {
		t.Fatalf("supervisor leaked CPAMP_STORAGE_ID")
	}

	mgrEnv := parseEnvironMap(BuildManagerChildEnv(prepared, containerEnv))
	if _, leaked := mgrEnv["CPAMP_RUNTIME_TOKEN"]; leaked {
		t.Fatalf("manager must never receive CPAMP_RUNTIME_TOKEN")
	}
	if _, leaked := mgrEnv["CPAMP_STORAGE_ID"]; leaked {
		t.Fatalf("manager must never receive CPAMP_STORAGE_ID")
	}
	if mgrEnv["HTTP_ADDR"] != "127.0.0.1:18319" ||
		mgrEnv["CPAMP_RUNTIME_URL"] != "http://127.0.0.1:9081" ||
		mgrEnv["CPAMP_RUNTIME_TOKEN_FILE"] != "/data/runtime-secret/token" ||
		mgrEnv["CPAMP_GATEWAY_URL"] != "http://127.0.0.1:8317" ||
		mgrEnv["CPAMP_INGRESS_CONTROL_URL"] != "http://127.0.0.1:9082" ||
		mgrEnv["CPAMP_INGRESS_PUBLIC_URL"] != "http://127.0.0.1:18317" ||
		mgrEnv["EXAMPLE_PASSTHROUGH"] != "1" ||
		mgrEnv["CPAMP_PUBLIC_ORIGIN"] != "https://cpamp.example.com" ||
		mgrEnv["TZ"] != "UTC" {
		t.Fatalf("unexpected manager env: %#v", mgrEnv)
	}
	noPublicOriginEnv := parseEnvironMap(BuildManagerChildEnv(prepared, map[string]string{"PATH": "/usr/bin"}))
	if noPublicOriginEnv["CPAMP_PUBLIC_ORIGIN"] != "" || noPublicOriginEnv["CPAMP_INGRESS_PUBLIC_URL"] != "http://127.0.0.1:18317" {
		t.Fatalf("expected unset CPAMP_PUBLIC_ORIGIN with loopback CPAMP_INGRESS_PUBLIC_URL fallback, got %#v", noPublicOriginEnv)
	}

	ingEnv := parseEnvironMap(BuildIngressChildEnv(90*time.Second, containerEnv))
	for name, env := range map[string]map[string]string{"supervisor": supEnv, "manager": mgrEnv, "ingress": ingEnv} {
		if _, ok := env[runtimeListenFDEnv]; ok {
			t.Errorf("%s env forwarded the inherited-listener marker", name)
		}
	}
	if _, leaked := ingEnv["CPAMP_RUNTIME_TOKEN"]; leaked {
		t.Fatalf("ingress must never receive CPAMP_RUNTIME_TOKEN")
	}
	if _, leaked := ingEnv["EXAMPLE_PASSTHROUGH"]; leaked {
		t.Fatalf("ingress leaked EXAMPLE_PASSTHROUGH")
	}
	if _, leaked := ingEnv["CPAMP_INGRESS_PUBLIC_URL"]; leaked {
		t.Fatalf("ingress leaked CPAMP_INGRESS_PUBLIC_URL")
	}
	if _, leaked := ingEnv["CPAMP_STORAGE_ID"]; leaked {
		t.Fatalf("ingress leaked CPAMP_STORAGE_ID")
	}
	if ingEnv["CPAMP_INGRESS_ADDR"] != "0.0.0.0:18317" ||
		ingEnv["CPAMP_MANAGER_URL"] != "http://127.0.0.1:18319" ||
		ingEnv["CPAMP_GATEWAY_URL"] != "http://127.0.0.1:8317" ||
		ingEnv["CPAMP_INGRESS_CONTROL_ADDR"] != "127.0.0.1:9082" ||
		ingEnv["CPAMP_INGRESS_SHUTDOWN_TIMEOUT"] != "1m30s" {
		t.Fatalf("unexpected ingress env: %#v", ingEnv)
	}
}

func TestBuildSupervisorChildEnvForwardsOnlyStandardProxyVars(t *testing.T) {
	prepared := &PreparedRuntime{
		DataDir:                 "/data",
		RuntimeRoot:             "/data/runtime",
		JournalPath:             "/data/runtime/supervisor/operations.sqlite",
		GatewayDir:              "/data/runtime/gateway",
		TokenFile:               "/data/runtime-secret/token",
		RuntimeToken:            strings.Repeat("b", 64),
		CPAUID:                  10001,
		CPAGID:                  10001,
		ManagerUID:              10002,
		ManagerGID:              10002,
		IngressUID:              10003,
		IngressGID:              10003,
		RuntimeAddr:             "127.0.0.1:9081",
		RuntimeIdentity:         "embedded-default",
		CPAExecutablePath:       "/usr/local/bin/cli-proxy-api",
		CPAArtifactManifestPath: "/usr/local/share/cpamp/runtime/cpa-artifact.json",
		RuntimeCPAAddr:          "127.0.0.1:8317",
	}
	containerEnv := map[string]string{
		"PATH":                       "/usr/local/bin:/usr/bin:/bin",
		"HTTP_PROXY":                 "http://10.0.0.2:3128",
		"HTTPS_PROXY":                "http://10.0.0.2:3129",
		"NO_PROXY":                   "localhost,127.0.0.1,.internal.example",
		"http_proxy":                 "http://10.0.0.3:3128",
		"https_proxy":                "socks5h://127.0.0.1:1080",
		"no_proxy":                   ".corp.example",
		"ALL_PROXY":                  "socks5://127.0.0.1:1080",
		"EXAMPLE_AMBIENT_SECRET":     "must-not-forward",
		"CPAMP_LAUNCHER_TOKEN":       "launcher-secret-token",
		"CPAMP_LAUNCHER_CONTROL_URL": "http://127.0.0.1:9083",
		"CPAMP_LAUNCHER_TOKEN_FILE":  "/data/runtime-secret/launcher-token",
		"CPAMP_STORAGE_ID":           "cpamp-storage-0123456789abcdef0123456789abcdef",
		"CPAMP_TRIAL_HOLD":           "1",
	}

	supEnv := parseEnvironMap(BuildSupervisorChildEnv(prepared, containerEnv))
	wantProxyVars := map[string]string{
		"HTTP_PROXY":  "http://10.0.0.2:3128",
		"HTTPS_PROXY": "http://10.0.0.2:3129",
		"NO_PROXY":    "localhost,127.0.0.1,.internal.example",
		"http_proxy":  "http://10.0.0.3:3128",
		"https_proxy": "socks5h://127.0.0.1:1080",
		"no_proxy":    ".corp.example",
	}
	for k, want := range wantProxyVars {
		if got := supEnv[k]; got != want {
			t.Fatalf("supervisor env %s = %q, want %q", k, got, want)
		}
	}
	for _, forbidden := range []string{
		"ALL_PROXY",
		"EXAMPLE_AMBIENT_SECRET",
		"CPAMP_LAUNCHER_TOKEN",
		"CPAMP_LAUNCHER_CONTROL_URL",
		"CPAMP_LAUNCHER_TOKEN_FILE",
		"CPAMP_STORAGE_ID",
		"CPAMP_TRIAL_HOLD",
	} {
		if val, exists := supEnv[forbidden]; exists {
			t.Fatalf("supervisor env must not forward %s (got %q)", forbidden, val)
		}
	}

	// Empty or whitespace-only proxy variables are omitted rather than forwarded.
	emptyProxySupEnv := parseEnvironMap(BuildSupervisorChildEnv(prepared, map[string]string{
		"HTTPS_PROXY": "   ",
		"HTTP_PROXY":  "",
		"NO_PROXY":    "",
	}))
	for k := range wantProxyVars {
		if _, exists := emptyProxySupEnv[k]; exists {
			t.Fatalf("whitespace/empty %s must not be forwarded", k)
		}
	}

	// Ingress loopback reverse proxy never receives proxy environment variables.
	ingEnv := parseEnvironMap(BuildIngressChildEnv(90*time.Second, containerEnv))
	for k := range wantProxyVars {
		if _, exists := ingEnv[k]; exists {
			t.Fatalf("ingress env must not receive %s", k)
		}
	}
}

func TestStartOrderAndReadinessGating(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	supAddr := reserveLoopbackAddr(t)
	mgrAddr := reserveLoopbackAddr(t)

	var outBuf bytes.Buffer
	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_READY_DELAY_MS=70",
			"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
		),
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_READY_DELAY_MS=70",
			"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
		),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
		),
		SupervisorTCPAddr: supAddr,
		ManagerHealthURL:  "http://" + mgrAddr + "/health",
		Timings:           fastTimings(),
		Stdout:            &outBuf,
		Stderr:            &outBuf,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	evs := waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		starts := 0
		for _, e := range events {
			if e.Kind == "start" {
				starts++
			}
		}
		return starts >= 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor returned error: %v", err)
	}

	var starts []recordedEvent
	for _, e := range evs {
		if e.Kind == "start" {
			starts = append(starts, e)
		}
	}
	if len(starts) < 3 || starts[0].Role != "supervisor" || starts[1].Role != "manager" || starts[2].Role != "ingress" {
		t.Fatalf("unexpected start order: %+v", starts)
	}
	if starts[1].TimeMS-starts[0].TimeMS < 50 {
		t.Fatalf("manager started before supervisor readiness delay (%dms)", starts[1].TimeMS-starts[0].TimeMS)
	}
	if starts[2].TimeMS-starts[1].TimeMS < 50 {
		t.Fatalf("ingress started before manager readiness delay (%dms)", starts[2].TimeMS-starts[1].TimeMS)
	}

	output := outBuf.String()
	for _, prefix := range []string{"[supervisor] started supervisor", "[manager] started manager", "[ingress] started ingress"} {
		if !strings.Contains(output, prefix) {
			t.Fatalf("missing prefixed line %q in output:\n%s", prefix, output)
		}
	}
}

func TestCrashRestartBackoffAndReset(t *testing.T) {
	// 1. Deterministic unit test of the pure backoff + healthy-uptime reset policy.
	policyTimings := (TimingConfig{}).withDefaults(nil)
	backoff := policyTimings.InitialBackoff

	var gotWaits []time.Duration
	for _, uptime := range []time.Duration{
		500 * time.Millisecond, // crash 1 -> wait 1s
		2 * time.Second,        // crash 2 -> wait 2s
		5 * time.Second,        // crash 3 -> wait 4s
		1 * time.Second,        // crash 4 -> wait 8s
		1 * time.Second,        // crash 5 -> wait 16s
		1 * time.Second,        // crash 6 -> wait 30s (capped at MaxRestartBackoff)
		1 * time.Second,        // crash 7 -> wait 30s (remains capped)
		60 * time.Second,       // healthy uptime >= 60s -> resets to 1s!
		1 * time.Second,        // crash after reset -> wait 2s
	} {
		var waitDur time.Duration
		waitDur, backoff = nextRestartBackoff(backoff, uptime, policyTimings)
		gotWaits = append(gotWaits, waitDur)
	}

	wantWaits := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
		1 * time.Second,
		2 * time.Second,
	}
	if len(gotWaits) != len(wantWaits) {
		t.Fatalf("got %d waits, want %d", len(gotWaits), len(wantWaits))
	}
	for i := range len(wantWaits) {
		if gotWaits[i] != wantWaits[i] {
			t.Fatalf("step %d: wait=%v, want %v (all=%v)", i, gotWaits[i], wantWaits[i], gotWaits)
		}
	}

	// 2. Real-process restart check asserting that a crashed child is restarted.
	eventFile := filepath.Join(t.TempDir(), "events.log")
	seqFile := filepath.Join(t.TempDir(), "seq.txt")

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec:    helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_CRASH_SEQUENCE_FILE="+seqFile,
			"CPAMP_TEST_CRASH_DURATIONS_MS=15,15,0",
		),
		Timings: fastTimings(),
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	evs := waitForEvents(t, eventFile, 7, func(events []recordedEvent) bool {
		ingStarts := 0
		for _, e := range events {
			if e.Role == "ingress" && e.Kind == "start" {
				ingStarts++
			}
		}
		return ingStarts >= 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}

	ingStarts := 0
	ingCrashes := 0
	for _, e := range evs {
		if e.Role == "ingress" {
			switch e.Kind {
			case "start":
				ingStarts++
			case "crash":
				ingCrashes++
			}
		}
	}
	if ingStarts < 3 || ingCrashes < 2 {
		t.Fatalf("expected >=3 starts and >=2 crashes, got starts=%d crashes=%d", ingStarts, ingCrashes)
	}
}

func TestManagerCrashDoesNotStopOthers(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	seqFile := filepath.Join(t.TempDir(), "mgr-seq.txt")

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_CRASH_SEQUENCE_FILE="+seqFile,
			"CPAMP_TEST_CRASH_DURATIONS_MS=25,0",
		),
		IngressSpec: helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		Timings:     fastTimings(),
		Stdout:      &bytes.Buffer{},
		Stderr:      &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	evs := waitForEvents(t, eventFile, 5, func(events []recordedEvent) bool {
		mgrStarts := 0
		for _, e := range events {
			if e.Role == "manager" && e.Kind == "start" {
				mgrStarts++
			}
		}
		return mgrStarts >= 2
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}

	supStarts := 0
	ingStarts := 0
	mgrStarts := 0
	for _, e := range evs {
		if e.Kind == "start" {
			switch e.Role {
			case "supervisor":
				supStarts++
			case "ingress":
				ingStarts++
			case "manager":
				mgrStarts++
			}
		}
	}
	if supStarts != 1 || ingStarts != 1 || mgrStarts < 2 {
		t.Fatalf("expected supervisor=1 ingress=1 manager>=2 starts, got sup=%d ing=%d mgr=%d", supStarts, ingStarts, mgrStarts)
	}
}

func TestSIGTERMDrainOrderIngressManagerSupervisor(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SIGTERM_DELAY_MS=25",
		),
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SIGTERM_DELAY_MS=25",
		),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SIGTERM_DELAY_MS=25",
		),
		Timings: fastTimings(),
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		return len(events) >= 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}

	evs := parseEvents(t, eventFile)
	var stopSeq []string
	for _, e := range evs {
		if e.Kind == "sigterm" || e.Kind == "exit" {
			stopSeq = append(stopSeq, e.Kind+":"+e.Role)
		}
	}
	wantSeq := []string{
		"sigterm:ingress",
		"exit:ingress",
		"sigterm:manager",
		"exit:manager",
		"sigterm:supervisor",
		"exit:supervisor",
	}
	if strings.Join(stopSeq, ",") != strings.Join(wantSeq, ",") {
		t.Fatalf("drain sequence = %v, want %v", stopSeq, wantSeq)
	}
}

func TestDrainTimeoutEscalatesToSIGKILL(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	timings := fastTimings()
	timings.DrainTimeout = 50 * time.Millisecond
	timings.IngressDrainGraceExtra = 30 * time.Millisecond

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec:    helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_IGNORE_SIGTERM=1",
		),
		Timings: timings,
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	evs := waitForEvents(t, eventFile, 3, nil)
	var ingressPID int
	for _, e := range evs {
		if e.Role == "ingress" && e.Kind == "start" {
			ingressPID = e.PID
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}
	if err := syscall.Kill(ingressPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("expected stubborn ingress pid %d to be killed and reaped, got err=%v", ingressPID, err)
	}
}

func TestSupervisorExitKillsProcessGroup(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	subPIDFile := filepath.Join(t.TempDir(), "subchild.pid")
	seqFile := filepath.Join(t.TempDir(), "sup-seq.txt")

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SPAWN_SUBCHILD_PID_FILE="+subPIDFile,
			"CPAMP_TEST_CRASH_SEQUENCE_FILE="+seqFile,
			"CPAMP_TEST_CRASH_DURATIONS_MS=60,0",
		),
		ManagerSpec: helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec: helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		Timings:     fastTimings(),
		Stdout:      &bytes.Buffer{},
		Stderr:      &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	var firstSubPID int
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(subPIDFile); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
				firstSubPID = pid
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if firstSubPID == 0 {
		cancel()
		t.Fatalf("subchild PID file was not written")
	}

	// Wait for supervisor to crash once and restart (attempt 2).
	waitForEvents(t, eventFile, 4, func(events []recordedEvent) bool {
		supStarts := 0
		for _, e := range events {
			if e.Role == "supervisor" && e.Kind == "start" {
				supStarts++
			}
		}
		return supStarts >= 2
	})

	if err := syscall.Kill(firstSubPID, 0); !errors.Is(err, syscall.ESRCH) {
		cancel()
		t.Fatalf("expected residual subchild pid %d in supervisor process group to be killed/reaped, got %v", firstSubPID, err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}
}

func TestUnrecoverableSupervisorCrashLoopExitsNonZero(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	timings := fastTimings()
	timings.InitialBackoff = 10 * time.Millisecond
	timings.MaxBackoff = 20 * time.Millisecond
	timings.SupervisorShortRunWindow = 500 * time.Millisecond
	timings.SupervisorMaxConsecutiveShortFailures = 5

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_EXIT_AFTER_MS=10",
		),
		ManagerSpec: helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec: helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		Timings:     timings,
		Stdout:      &bytes.Buffer{},
		Stderr:      &bytes.Buffer{},
	}

	err := RunSupervisor(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "supervisor failed 5 consecutive starts") {
		t.Fatalf("expected fatal supervisor crash-loop error, got: %v", err)
	}
}

func TestManagerBootstrapDiscoveryModeReadinessGating(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	mgrAddr := reserveLoopbackAddr(t)

	timings := fastTimings()

	var errBuf bytes.Buffer
	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
			"CPAMP_TEST_HTTP_BOOTSTRAP_ONLY=1",
		),
		IngressSpec:      helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerHealthURL: "http://" + mgrAddr + "/health",
		Timings:          timings,
		Stdout:           &bytes.Buffer{},
		Stderr:           &errBuf,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		starts := 0
		for _, e := range events {
			if e.Kind == "start" {
				starts++
			}
		}
		return starts >= 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}
	if strings.Contains(errBuf.String(), "manager readiness wait timed out") {
		t.Fatalf("expected bootstrap discovery mode to satisfy readiness immediately, got stderr:\n%s", errBuf.String())
	}
}

func TestManagerReadOnlyDiscoveryUnavailableStartsIngressOnlyAfterShellMounted(t *testing.T) {
	t.Run("httpEndpointStatusOK matrix", func(t *testing.T) {
		cases := []struct {
			name            string
			healthStatus    int
			bootstrapStatus int
			uiStatus        int
			want            bool
		}{
			{name: "ready health 200", healthStatus: http.StatusOK, bootstrapStatus: http.StatusNotFound, uiStatus: http.StatusNotFound, want: true},
			{name: "classified discovery 200", healthStatus: http.StatusServiceUnavailable, bootstrapStatus: http.StatusOK, uiStatus: http.StatusNotFound, want: true},
			{name: "settled readonly discovery 503 with ui 200", healthStatus: http.StatusServiceUnavailable, bootstrapStatus: http.StatusServiceUnavailable, uiStatus: http.StatusOK, want: true},
			{name: "unsettled startup 503 with ui 404", healthStatus: http.StatusServiceUnavailable, bootstrapStatus: http.StatusServiceUnavailable, uiStatus: http.StatusNotFound, want: false},
			{name: "unexpected health 500", healthStatus: http.StatusInternalServerError, bootstrapStatus: http.StatusOK, uiStatus: http.StatusOK, want: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mux := http.NewServeMux()
				mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.healthStatus)
				})
				mux.HandleFunc("/.well-known/cpamp-bootstrap", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.bootstrapStatus)
				})
				mux.HandleFunc("/.well-known/cpamp-bootstrap/ui", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.uiStatus)
				})
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatalf("listen: %v", err)
				}
				defer ln.Close()
				srv := &http.Server{Handler: mux}
				defer srv.Close()
				go func() { _ = srv.Serve(ln) }()

				healthURL := "http://" + ln.Addr().String() + "/health"
				bootstrapURL := managerBootstrapURL(healthURL)
				got := httpEndpointStatusOK(context.Background(), readinessHTTPClient(50*time.Millisecond), healthURL, bootstrapURL)
				if got != tc.want {
					t.Fatalf("httpEndpointStatusOK() = %v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("supervisor waits while ui is 404 then starts ingress once readonly ui is 200", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		settledFile := filepath.Join(t.TempDir(), "manager.settled")
		mgrAddr := reserveLoopbackAddr(t)

		var errBuf bytes.Buffer
		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
			ManagerSpec: helperChildSpec(t, "manager",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
				"CPAMP_TEST_HTTP_READONLY_UNAVAILABLE=1",
				"CPAMP_TEST_HTTP_SETTLED_FILE="+settledFile,
			),
			IngressSpec:      helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			ManagerHealthURL: "http://" + mgrAddr + "/health",
			Timings:          fastTimings(),
			Stdout:           &bytes.Buffer{},
			Stderr:           &errBuf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
		}()

		waitForEvents(t, eventFile, 2, func(events []recordedEvent) bool {
			for _, e := range events {
				if e.Kind == "start" && e.Role == "manager" {
					return true
				}
			}
			return false
		})
		time.Sleep(250 * time.Millisecond)
		assertNoRoleStarted(t, eventFile, "ingress")

		if err := os.WriteFile(settledFile, nil, 0o600); err != nil {
			cancel()
			t.Fatalf("write settled marker: %v", err)
		}
		waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
			for _, e := range events {
				if e.Kind == "start" && e.Role == "ingress" {
					return true
				}
			}
			return false
		})
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("RunSupervisor failed: %v", err)
		}
	})

	t.Run("slow discovery snapshot exceeding poll timeout still admits ingress once ui is 200", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		mgrAddr := reserveLoopbackAddr(t)

		var errBuf bytes.Buffer
		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
			ManagerSpec: helperChildSpec(t, "manager",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
				"CPAMP_TEST_HTTP_BOOTSTRAP_ONLY=1",
				"CPAMP_TEST_HTTP_SLOW_BOOTSTRAP=1",
			),
			IngressSpec:      helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			ManagerHealthURL: "http://" + mgrAddr + "/health",
			Timings:          fastTimings(),
			Stdout:           &bytes.Buffer{},
			Stderr:           &errBuf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
		}()

		waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
			for _, e := range events {
				if e.Kind == "start" && e.Role == "ingress" {
					return true
				}
			}
			return false
		})
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("RunSupervisor failed: %v", err)
		}
	})
}

func assertNoRoleStarted(t *testing.T, eventFile, role string) {
	t.Helper()
	for _, e := range parseEvents(t, eventFile) {
		if e.Kind == "start" && e.Role == role {
			t.Fatalf("%s started before its upstream was ready", role)
		}
	}
}

func TestManagerDoesNotStartUntilSupervisorReady(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	readyFile := filepath.Join(t.TempDir(), "supervisor.ready")
	supAddr := reserveLoopbackAddr(t)

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_READY_FILE="+readyFile,
			"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
		),
		ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		SupervisorTCPAddr: supAddr,
		Timings:           fastTimings(),
		Stdout:            &bytes.Buffer{},
		Stderr:            &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 1, nil)
	time.Sleep(400 * time.Millisecond)
	assertNoRoleStarted(t, eventFile, "manager")
	assertNoRoleStarted(t, eventFile, "ingress")

	if err := os.WriteFile(readyFile, nil, 0o600); err != nil {
		cancel()
		t.Fatalf("publish supervisor readiness: %v", err)
	}
	waitForEvents(t, eventFile, 2, func(events []recordedEvent) bool {
		for _, e := range events {
			if e.Kind == "start" && e.Role == "manager" {
				return true
			}
		}
		return false
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}
}

func TestIngressDoesNotStartUntilManagerReady(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	readyFile := filepath.Join(t.TempDir(), "manager.ready")
	supAddr := reserveLoopbackAddr(t)
	mgrAddr := reserveLoopbackAddr(t)

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
		),
		ManagerSpec: helperChildSpec(t, "manager",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_READY_FILE="+readyFile,
			"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
		),
		IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		SupervisorTCPAddr: supAddr,
		ManagerHealthURL:  "http://" + mgrAddr + "/health",
		Timings:           fastTimings(),
		Stdout:            &bytes.Buffer{},
		Stderr:            &bytes.Buffer{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 2, func(events []recordedEvent) bool {
		for _, e := range events {
			if e.Kind == "start" && e.Role == "manager" {
				return true
			}
		}
		return false
	})
	time.Sleep(400 * time.Millisecond)
	assertNoRoleStarted(t, eventFile, "ingress")

	if err := os.WriteFile(readyFile, nil, 0o600); err != nil {
		cancel()
		t.Fatalf("publish manager readiness: %v", err)
	}
	waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		for _, e := range events {
			if e.Kind == "start" && e.Role == "ingress" {
				return true
			}
		}
		return false
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSupervisor failed: %v", err)
	}
}

func TestUnreadySupervisorCrashLoopReturnsNonNilError(t *testing.T) {
	t.Run("supervisor crashes 5 times while supervisor readiness gate waits", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		supAddr := reserveLoopbackAddr(t)

		timings := fastTimings()
		timings.InitialBackoff = 10 * time.Millisecond
		timings.MaxBackoff = 20 * time.Millisecond
		timings.SupervisorShortRunWindow = 500 * time.Millisecond
		timings.SupervisorMaxConsecutiveShortFailures = 5

		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_EXIT_AFTER_MS=10",
			),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			SupervisorTCPAddr: supAddr,
			Timings:           timings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &bytes.Buffer{},
		}

		err := RunSupervisor(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "supervisor failed 5 consecutive starts") {
			t.Fatalf("expected fatal supervisor crash-loop error from readiness gate, got: %v", err)
		}
		assertNoRoleStarted(t, eventFile, "manager")
		assertNoRoleStarted(t, eventFile, "ingress")
	})

	t.Run("supervisor crashes 5 times while manager readiness gate waits", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		mgrReadyFile := filepath.Join(t.TempDir(), "manager.ready")
		supAddr := reserveLoopbackAddr(t)
		mgrAddr := reserveLoopbackAddr(t)

		timings := fastTimings()
		timings.InitialBackoff = 10 * time.Millisecond
		timings.MaxBackoff = 20 * time.Millisecond
		timings.SupervisorShortRunWindow = 500 * time.Millisecond
		timings.SupervisorMaxConsecutiveShortFailures = 5

		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
				"CPAMP_TEST_EXIT_AFTER_MS=40",
			),
			ManagerSpec: helperChildSpec(t, "manager",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_READY_FILE="+mgrReadyFile,
				"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
			),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + mgrAddr + "/health",
			Timings:           timings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &bytes.Buffer{},
		}

		err := RunSupervisor(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "supervisor failed 5 consecutive starts") {
			t.Fatalf("expected fatal supervisor crash-loop error during manager readiness wait, got: %v", err)
		}
		assertNoRoleStarted(t, eventFile, "ingress")
	})
}

func TestSignalDuringReadinessWaitReturnsNil(t *testing.T) {
	t.Run("signal during supervisor readiness wait returns nil", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		readyFile := filepath.Join(t.TempDir(), "supervisor.ready")
		supAddr := reserveLoopbackAddr(t)

		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_READY_FILE="+readyFile,
				"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
			),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			SupervisorTCPAddr: supAddr,
			Timings:           fastTimings(),
			Stdout:            &bytes.Buffer{},
			Stderr:            &bytes.Buffer{},
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
		}()

		waitForEvents(t, eventFile, 1, nil)
		time.Sleep(100 * time.Millisecond)
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("expected nil on external shutdown during supervisor readiness wait, got: %v", err)
		}
		assertNoRoleStarted(t, eventFile, "manager")
		assertNoRoleStarted(t, eventFile, "ingress")
	})

	t.Run("signal during manager readiness wait returns nil", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		readyFile := filepath.Join(t.TempDir(), "manager.ready")
		supAddr := reserveLoopbackAddr(t)
		mgrAddr := reserveLoopbackAddr(t)

		cfg := SupervisorConfig{
			SupervisorSpec: helperChildSpec(t, "supervisor",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr,
			),
			ManagerSpec: helperChildSpec(t, "manager",
				"CPAMP_TEST_EVENT_FILE="+eventFile,
				"CPAMP_TEST_READY_FILE="+readyFile,
				"CPAMP_TEST_HTTP_LISTEN_ADDR="+mgrAddr,
			),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + mgrAddr + "/health",
			Timings:           fastTimings(),
			Stdout:            &bytes.Buffer{},
			Stderr:            &bytes.Buffer{},
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
		}()

		waitForEvents(t, eventFile, 2, func(events []recordedEvent) bool {
			for _, e := range events {
				if e.Kind == "start" && e.Role == "manager" {
					return true
				}
			}
			return false
		})
		time.Sleep(100 * time.Millisecond)
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("expected nil on external shutdown during manager readiness wait, got: %v", err)
		}
		assertNoRoleStarted(t, eventFile, "ingress")
	})
}

func TestShutdownBoundedWithDetachedGrandchildHoldingStdout(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	holderPIDFile := filepath.Join(t.TempDir(), "holder.pid")
	t.Cleanup(func() {
		if raw, err := os.ReadFile(holderPIDFile); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})

	var errBuf bytes.Buffer
	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec:    helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec: helperChildSpec(t, "ingress",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_SPAWN_DETACHED_STDOUT_HOLDER_PID_FILE="+holderPIDFile,
		),
		Timings: fastTimings(),
		Stdout:  &bytes.Buffer{},
		Stderr:  &errBuf,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		starts := 0
		for _, e := range events {
			if e.Kind == "start" {
				starts++
			}
		}
		return starts >= 3
	})

	shutdownStart := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunSupervisor failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("shutdown stalled on detached grandchild holding stdout")
	}
	if elapsed := time.Since(shutdownStart); elapsed > 1500*time.Millisecond {
		t.Fatalf("shutdown took %s; expected bounded completion within budget", elapsed)
	}

	events := parseEvents(t, eventFile)
	var sigtermOrder []string
	for _, e := range events {
		if e.Kind == "sigterm" {
			sigtermOrder = append(sigtermOrder, e.Role)
		}
	}
	if strings.Join(sigtermOrder, ",") != "ingress,manager,supervisor" {
		t.Fatalf("sigterm order=%v, want [ingress manager supervisor]", sigtermOrder)
	}
	if !strings.Contains(errBuf.String(), "stdio did not close within") {
		t.Fatalf("expected stderr log noting stdio drain timeout, got:\n%s", errBuf.String())
	}
}

type blockingOutputWriter struct {
	unblockCh chan struct{}
}

func (w *blockingOutputWriter) Write(p []byte) (int, error) {
	<-w.unblockCh
	return len(p), nil
}

func TestShutdownBoundedWithBlockedOutputWriter(t *testing.T) {
	eventFile := filepath.Join(t.TempDir(), "events.log")
	bw := &blockingOutputWriter{unblockCh: make(chan struct{})}
	defer close(bw.unblockCh)

	cfg := SupervisorConfig{
		SupervisorSpec: helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile),
		ManagerSpec:    helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile),
		IngressSpec:    helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
		Timings:        fastTimings(),
		Stdout:         bw,
		Stderr:         bw,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunSupervisor(ctx, cfg)
	}()

	waitForEvents(t, eventFile, 3, func(events []recordedEvent) bool {
		starts := 0
		for _, e := range events {
			if e.Kind == "start" {
				starts++
			}
		}
		return starts >= 3
	})

	shutdownStart := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunSupervisor failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("shutdown stalled on blocked output writer")
	}
	if elapsed := time.Since(shutdownStart); elapsed > 1500*time.Millisecond {
		t.Fatalf("shutdown with blocked writer took %s; expected bounded completion", elapsed)
	}

	events := parseEvents(t, eventFile)
	var sigtermOrder []string
	for _, e := range events {
		if e.Kind == "sigterm" {
			sigtermOrder = append(sigtermOrder, e.Role)
		}
	}
	if strings.Join(sigtermOrder, ",") != "ingress,manager,supervisor" {
		t.Fatalf("sigterm order=%v, want [ingress manager supervisor]", sigtermOrder)
	}
}

func TestUpgradeWorkerDegradedFallbackStopsWorkerBeforeStartingManagerAndIngress(t *testing.T) {
	t.Run("repeated_failures_stop_respawn_loop_before_manager_starts", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		sockDir, err := os.MkdirTemp("/tmp", "cpamp-uw-stop-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		socketPath := filepath.Join(sockDir, "worker.sock")

		supAddr := reserveLoopbackAddr(t)
		managerAddr := reserveLoopbackAddr(t)
		worker := helperChildSpec(
			t,
			"upgrade-worker",
			"CPAMP_TEST_EVENT_FILE="+eventFile,
			"CPAMP_TEST_EXIT_AFTER_MS=10",
		)
		timings := fastTimings()
		timings.InitialBackoff = 15 * time.Millisecond
		timings.MaxBackoff = 30 * time.Millisecond
		timings.UpgradeWorkerReadyTimeout = 2 * time.Second
		timings.UpgradeWorkerMaxInitialFailures = 3

		var stderrBuf lockedBuffer
		cfg := SupervisorConfig{
			SupervisorSpec:    helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_HTTP_LISTEN_ADDR="+managerAddr),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			UpgradeSpec:       &worker,
			UpgradeSocket:     socketPath,
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + managerAddr + "/health",
			Timings:           timings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &stderrBuf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
			close(done)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("launcher cleanup did not finish")
			}
		})

		waitForEvents(t, eventFile, 5, func(events []recordedEvent) bool {
			roles := map[string]bool{}
			for _, e := range events {
				if e.Kind == "start" {
					roles[e.Role] = true
				}
			}
			return roles["supervisor"] && roles["manager"] && roles["ingress"]
		})

		// Allow several restart backoff windows to elapse so any lingering
		// upgrade-worker supervision loop would visibly respawn while Manager runs.
		time.Sleep(160 * time.Millisecond)

		cancel()
		select {
		case runErr := <-done:
			if runErr != nil {
				t.Fatalf("RunSupervisor failed: %v", runErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("launcher shutdown did not finish")
		}

		events := parseEvents(t, eventFile)
		managerStartIdx := -1
		for i, e := range events {
			if e.Role == "manager" && e.Kind == "start" {
				managerStartIdx = i
				break
			}
		}
		if managerStartIdx < 0 {
			t.Fatalf("manager never started; events=%v", events)
		}
		for _, e := range events[managerStartIdx+1:] {
			if e.Role == "upgrade-worker" {
				t.Fatalf("upgrade-worker emitted %s after manager started (events=%v)", e.Kind, events)
			}
		}
		if !strings.Contains(stderrBuf.String(), "stopped upgrade worker") {
			t.Fatalf("expected degraded-mode stop log in stderr, got:\n%s", stderrBuf.String())
		}
	})

	t.Run("unresponsive_worker_is_terminated_before_manager_starts", func(t *testing.T) {
		eventFile := filepath.Join(t.TempDir(), "events.log")
		sockDir, err := os.MkdirTemp("/tmp", "cpamp-uw-stop-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		socketPath := filepath.Join(sockDir, "worker.sock")

		supAddr := reserveLoopbackAddr(t)
		managerAddr := reserveLoopbackAddr(t)
		worker := helperChildSpec(t, "upgrade-worker", "CPAMP_TEST_EVENT_FILE="+eventFile)
		timings := fastTimings()
		timings.UpgradeWorkerReadyTimeout = 100 * time.Millisecond

		var stderrBuf lockedBuffer
		cfg := SupervisorConfig{
			SupervisorSpec:    helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_HTTP_LISTEN_ADDR="+managerAddr),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			UpgradeSpec:       &worker,
			UpgradeSocket:     socketPath,
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + managerAddr + "/health",
			Timings:           timings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &stderrBuf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
			close(done)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("launcher cleanup did not finish")
			}
		})

		events := waitForEvents(t, eventFile, 5, func(events []recordedEvent) bool {
			roles := map[string]bool{}
			for _, e := range events {
				if e.Kind == "start" {
					roles[e.Role] = true
				}
			}
			return roles["supervisor"] && roles["upgrade-worker"] && roles["manager"] && roles["ingress"]
		})

		workerPID := 0
		for _, e := range events {
			if e.Role == "upgrade-worker" && e.Kind == "start" {
				workerPID = e.PID
			}
		}
		if workerPID == 0 {
			t.Fatalf("upgrade-worker PID not recorded; events=%v", events)
		}
		// Before launcher shutdown begins, the timed-out upgrade worker must already be exited.
		if err := syscall.Kill(workerPID, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("timed-out upgrade-worker pid %d is still alive after manager/ingress started: kill(0)=%v", workerPID, err)
		}

		cancel()
		select {
		case runErr := <-done:
			if runErr != nil {
				t.Fatalf("RunSupervisor failed: %v", runErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("launcher shutdown did not finish")
		}

		finalEvents := parseEvents(t, eventFile)
		workerExitIdx := -1
		managerStartIdx := -1
		for i, e := range finalEvents {
			if e.Role == "upgrade-worker" && e.Kind == "exit" {
				workerExitIdx = i
			}
			if e.Role == "manager" && e.Kind == "start" && managerStartIdx < 0 {
				managerStartIdx = i
			}
		}
		if workerExitIdx < 0 || managerStartIdx < 0 || workerExitIdx > managerStartIdx {
			t.Fatalf("expected upgrade-worker exit before manager start; workerExitIdx=%d managerStartIdx=%d events=%v",
				workerExitIdx, managerStartIdx, finalEvents)
		}
	})
}

// TestDegradedUpgradeFallbackWaitsForWorkerExitBoundedByShutdown covers the two
// failure shapes of the degraded-mode hand-off: a worker that exits promptly and
// must be observed as gone before Manager starts, and a worker that ignores
// SIGTERM and therefore outlives the stop call. In both cases startup must not
// be released for a worker process that is still alive, and a shutdown request
// that arrives while the worker is being stopped must still finish.
func TestDegradedUpgradeFallbackWaitsForWorkerExitBoundedByShutdown(t *testing.T) {
	run := func(t *testing.T, workerEnv []string, expectRecordedWorkerExit bool) []recordedEvent {
		t.Helper()
		dir := t.TempDir()
		eventFile := filepath.Join(dir, "events.log")
		sockDir, err := os.MkdirTemp("/tmp", "cpamp-uw-bounded-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		socketPath := filepath.Join(sockDir, "worker.sock")

		supAddr := reserveLoopbackAddr(t)
		managerAddr := reserveLoopbackAddr(t)
		worker := helperChildSpec(t, "upgrade-worker", append([]string{
			"CPAMP_TEST_EVENT_FILE=" + eventFile,
		}, workerEnv...)...)
		timings := fastTimings()
		timings.UpgradeWorkerReadyTimeout = 100 * time.Millisecond
		timings.UpgradeWorkerMaxInitialFailures = 2
		var stderrBuf lockedBuffer
		cfg := SupervisorConfig{
			SupervisorSpec:    helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_HTTP_LISTEN_ADDR="+managerAddr),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			UpgradeSpec:       &worker,
			UpgradeSocket:     socketPath,
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + managerAddr + "/health",
			Timings:           timings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &stderrBuf,
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
			close(done)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("launcher cleanup did not finish")
			}
		})

		events := waitForEvents(t, eventFile, 5, func(events []recordedEvent) bool {
			roles := map[string]bool{}
			for _, e := range events {
				if e.Kind == "start" {
					roles[e.Role] = true
				}
			}
			return roles["supervisor"] && roles["upgrade-worker"] && roles["manager"] && roles["ingress"]
		})
		if !strings.Contains(stderrBuf.String(), "stopped upgrade worker") {
			t.Fatalf("expected degraded-mode hand-off log, got:\n%s", stderrBuf.String())
		}

		managerStart := -1
		workerExit := -1
		for i, e := range events {
			switch {
			case e.Role == "manager" && e.Kind == "start" && managerStart < 0:
				managerStart = i
			case e.Role == "upgrade-worker" && (e.Kind == "exit" || e.Kind == "crash"):
				workerExit = i
			}
		}
		if managerStart < 0 {
			t.Fatalf("manager never started; events=%v", events)
		}
		if expectRecordedWorkerExit && (workerExit < 0 || workerExit > managerStart) {
			t.Fatalf("worker exit (idx %d) was not observed before manager start (idx %d); events=%v", workerExit, managerStart, events)
		}

		// The worker process the launcher spawned must not still be alive once
		// Manager is released to take the upgrade socket over.
		if pid, ok := lastWorkerPID(events); ok {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("upgrade-worker pid %d is still alive after manager started: kill(0)=%v", pid, err)
			}
		}

		cancel()
		select {
		case runErr := <-done:
			if runErr != nil {
				t.Fatalf("RunSupervisor failed: %v", runErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("launcher shutdown did not finish")
		}
		return parseEvents(t, eventFile)
	}

	t.Run("worker_that_exits_on_sigterm_is_gone_before_manager", func(t *testing.T) {
		run(t, nil, true)
	})

	t.Run("worker_ignoring_sigterm_does_not_block_shutdown", func(t *testing.T) {
		// The worker ignores SIGTERM, so the stop path has to escalate and the
		// hand-off wait has to stay bounded; startup still must not be released
		// while the worker process is alive.
		final := run(t, []string{"CPAMP_TEST_IGNORE_SIGTERM=1"}, false)
		managerStart := -1
		for i, e := range final {
			if e.Role == "manager" && e.Kind == "start" && managerStart < 0 {
				managerStart = i
			}
		}
		if managerStart < 0 {
			t.Fatalf("manager never started; events=%v", final)
		}
	})
}

// lastWorkerPID returns the most recently started upgrade-worker process id.
func lastWorkerPID(events []recordedEvent) (int, bool) {
	pid := 0
	for _, e := range events {
		if e.Role == "upgrade-worker" && e.Kind == "start" {
			pid = e.PID
		}
	}
	return pid, pid != 0
}

func TestStopUpgradeWorkerFailsClosedWithinBoundedReapDeadlineWhenChildUnreaped(t *testing.T) {
	timings := fastTimings()
	timings.ManagerShutdownTimeout = 20 * time.Millisecond
	timings.SIGKILLReapWait = 20 * time.Millisecond
	timings.ChildIODrainTimeout = 20 * time.Millisecond

	t.Run("direct_stopUpgradeWorkerService_returns_error_on_blocked_exitCh", func(t *testing.T) {
		upgradeSvc := newManagedService(ChildSpec{Name: "upgrade-worker"})
		ioDone := make(chan struct{})
		close(ioDone)
		upgradeSvc.current = &runningChild{
			spec:   ChildSpec{Name: "upgrade-worker"},
			pid:    -1,
			pgid:   -1,
			exitCh: make(chan struct{}), // permanently blocked to simulate unreaped child
			ioDone: ioDone,
		}
		loopDone := make(chan struct{}) // never closed because child.exitCh never closes
		var stderrBuf bytes.Buffer
		stderrW := &syncLineWriter{dst: &stderrBuf}

		start := time.Now()
		err := stopUpgradeWorkerService(context.Background(), upgradeSvc, nil, loopDone, nil, timings, stderrW)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected stopUpgradeWorkerService to fail closed when child remains unreaped")
		}
		if !strings.Contains(err.Error(), "not reaped") {
			t.Fatalf("unexpected error: %v", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("stopUpgradeWorkerService took %s, expected bounded return well under 2s", elapsed)
		}
	})

	t.Run("RunSupervisor_refuses_manager_startup_when_upgrade_worker_remains_unreaped", func(t *testing.T) {
		dir := t.TempDir()
		eventFile := filepath.Join(dir, "events.log")
		supAddr := reserveLoopbackAddr(t)
		managerAddr := reserveLoopbackAddr(t)
		sockDir, err := os.MkdirTemp("/tmp", "cpamp-uw-unreaped-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		socketPath := filepath.Join(sockDir, "worker.sock")

		var (
			releaseMu sync.Mutex
			releases  []func()
		)
		prevHook := shouldHoldReapForTest
		shouldHoldReapForTest = func(spec ChildSpec, _ int, release func()) bool {
			if spec.Name != "upgrade-worker" {
				return false
			}
			releaseMu.Lock()
			releases = append(releases, release)
			releaseMu.Unlock()
			return true
		}
		t.Cleanup(func() {
			shouldHoldReapForTest = prevHook
			releaseMu.Lock()
			pending := releases
			releases = nil
			releaseMu.Unlock()
			for _, fn := range pending {
				fn()
			}
		})

		runTimings := timings
		runTimings.UpgradeWorkerReadyTimeout = 35 * time.Millisecond
		worker := helperChildSpec(t, "upgrade-worker", "CPAMP_TEST_EVENT_FILE="+eventFile)

		var stderrBuf lockedBuffer
		cfg := SupervisorConfig{
			SupervisorSpec:    helperChildSpec(t, "supervisor", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_TCP_LISTEN_ADDR="+supAddr),
			ManagerSpec:       helperChildSpec(t, "manager", "CPAMP_TEST_EVENT_FILE="+eventFile, "CPAMP_TEST_HTTP_LISTEN_ADDR="+managerAddr),
			IngressSpec:       helperChildSpec(t, "ingress", "CPAMP_TEST_EVENT_FILE="+eventFile),
			UpgradeSpec:       &worker,
			UpgradeSocket:     socketPath,
			SupervisorTCPAddr: supAddr,
			ManagerHealthURL:  "http://" + managerAddr + "/health",
			Timings:           runTimings,
			Stdout:            &bytes.Buffer{},
			Stderr:            &stderrBuf,
		}

		// Pass an uncancelled context to prove RunSupervisor returns on the
		// bounded reap deadline rather than waiting indefinitely on opCtx.Done().
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan error, 1)
		go func() {
			done <- RunSupervisor(ctx, cfg)
		}()

		select {
		case runErr := <-done:
			if runErr == nil {
				t.Fatal("expected RunSupervisor to fail closed when upgrade worker remains unreaped")
			}
			if !strings.Contains(runErr.Error(), "not reaped") && !strings.Contains(runErr.Error(), "survived") {
				t.Fatalf("unexpected RunSupervisor error: %v", runErr)
			}
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatal("RunSupervisor hung waiting on unreaped upgrade worker")
		}

		for _, ev := range parseEvents(t, eventFile) {
			if (ev.Role == "manager" || ev.Role == "ingress") && ev.Kind == "start" {
				t.Fatalf("expected Manager/Ingress startup to be refused, saw event: %+v", ev)
			}
		}
	})
}

// TestCentralReaperFallbackIntervalAndImmediateChildWakeUp guards the low-spec
// reaping design: the fallback ticker must stay at 500ms (not 15ms), while a
// supervised child that exits immediately must still be reaped promptly through
// SIGCHLD wake-up rather than waiting for the fallback tick.
func TestCentralReaperFallbackIntervalAndImmediateChildWakeUp(t *testing.T) {
	if centralReaperFallbackInterval != 500*time.Millisecond {
		t.Fatalf("centralReaperFallbackInterval = %s, want 500ms", centralReaperFallbackInterval)
	}

	reaper := newCentralReaper()
	defer reaper.stop()

	// /bin/sh exits immediately and is not instrumented, so the child exits in
	// a few milliseconds even under -race. The 250ms budget is well below the
	// 500ms fallback tick, so only a SIGCHLD wake-up can satisfy it.
	spec := ChildSpec{
		Name:       "reaper-fast-exit",
		Prefix:     "[reaper-fast-exit] ",
		Executable: "/bin/sh",
		Args:       []string{"-c", "exit 0"},
		Dir:        t.TempDir(),
		Env:        []string{"PATH=/bin:/usr/bin"},
	}
	reapedCh := make(chan syscall.WaitStatus, 1)
	started := time.Now()
	child, err := reaper.startChild(t.Context(), spec, false, nil, nil, func(status syscall.WaitStatus) {
		reapedCh <- status
	}, nil)
	if err != nil {
		t.Fatalf("startChild: %v", err)
	}

	const promptReapBudget = 250 * time.Millisecond
	select {
	case status := <-reapedCh:
		if elapsed := time.Since(started); elapsed >= promptReapBudget {
			t.Fatalf("immediate child exit was reaped after %s, want well under %s (fallback tick is %s)", elapsed, promptReapBudget, centralReaperFallbackInterval)
		}
		if !status.Exited() && !status.Signaled() {
			t.Fatalf("unexpected wait status for immediate child exit: %#v", status)
		}
	case <-time.After(promptReapBudget):
		t.Fatalf("immediate child exit was not reaped via SIGCHLD within %s (fallback tick is %s)", promptReapBudget, centralReaperFallbackInterval)
	}

	select {
	case <-child.exitCh:
	default:
		t.Fatal("expected child.exitCh to be closed after reaping")
	}
}

func newFakeRunningServiceForTrialTest(t *testing.T) *managedService {
	t.Helper()
	return &managedService{
		spec:       ChildSpec{Name: "test"},
		starts:     1,
		current:    &runningChild{exitCh: make(chan struct{})},
		exitNotify: make(chan struct{}, 1),
	}
}

func TestWaitForTrialEmbeddedReadiness(t *testing.T) {
	const launcherTok = "launcher-trial-token-123"
	runCheck := func(t *testing.T, timeout time.Duration, trialDeadline time.Time, handler http.HandlerFunc) string {
		t.Helper()
		srv := httptest.NewServer(handler)
		defer srv.Close()

		addr := strings.TrimPrefix(srv.URL, "http://")
		supSvc := newFakeRunningServiceForTrialTest(t)
		mgrSvc := newFakeRunningServiceForTrialTest(t)
		ingSvc := newFakeRunningServiceForTrialTest(t)
		cfg := SupervisorConfig{
			ManagerHealthURL: srv.URL + "/health",
			Timings: TimingConfig{
				ReadinessPollInterval:          10 * time.Millisecond,
				TrialEmbeddedReadyTimeout:      timeout,
				TrialEmbeddedReadyPollInterval: 10 * time.Millisecond,
			},
			Trial: &TrialWatchdogConfig{
				LauncherToken: launcherTok,
				ManagerAddr:   addr,
			},
		}
		var stderr lockedBuffer
		return waitForTrialEmbeddedReadiness(
			t.Context(),
			t.Context(),
			cfg,
			trialDeadline,
			nil,
			supSvc,
			mgrSvc,
			ingSvc,
			make(chan error),
			func() string { return "" },
			&stderr,
		)
	}

	t.Run("waits_until_runtime_ready_with_bearer_token", func(t *testing.T) {
		var polls int
		var mu sync.Mutex
		code := runCheck(t, time.Second, time.Now().UTC().Add(5*time.Second), func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/internal/v1/trial/readiness" || r.Method != http.MethodGet {
				http.NotFound(w, r)
				return
			}
			if got := r.Header.Get("Authorization"); got != "Bearer "+launcherTok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			polls++
			n := polls
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if n < 3 {
				_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":false,"reason":"runtime_starting"}`))
				return
			}
			_, _ = w.Write([]byte(`{"required":true,"ready":true,"failed":false,"reason":"runtime_ready"}`))
		})
		if code != "" {
			t.Fatalf("code = %q, want empty", code)
		}
		mu.Lock()
		defer mu.Unlock()
		if polls < 3 {
			t.Fatalf("polls = %d, want >= 3", polls)
		}
	})

	t.Run("allows_404_backward_compatibility_and_not_required_modes", func(t *testing.T) {
		code404 := runCheck(t, time.Second, time.Time{}, func(w http.ResponseWriter, _ *http.Request) {
			http.NotFound(w, nil)
		})
		if code404 != "" {
			t.Fatalf("404 code = %q, want empty", code404)
		}
		for _, reason := range []string{"external_mode", "setup_incomplete", "desired_stopped"} {
			reason := reason
			code := runCheck(t, time.Second, time.Time{}, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"required":false,"ready":true,"failed":false,"reason":%q}`, reason)
			})
			if code != "" {
				t.Fatalf("reason=%s code = %q, want empty", reason, code)
			}
		}
	})

	t.Run("fails_fast_on_terminal_failure_and_bounds_by_trial_budget", func(t *testing.T) {
		failCode := runCheck(t, time.Second, time.Time{}, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":true,"reason":"manual_intervention"}`))
		})
		if failCode != FailureCodeEmbeddedRuntimeFailed {
			t.Fatalf("failed code = %q, want %q", failCode, FailureCodeEmbeddedRuntimeFailed)
		}

		timeoutCode := runCheck(t, 10*time.Second, time.Now().UTC().Add(45*time.Millisecond), func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":false,"reason":"runtime_starting"}`))
		})
		if timeoutCode != FailureCodeTrialTimeout {
			t.Fatalf("timeout code = %q, want %q", timeoutCode, FailureCodeTrialTimeout)
		}
	})

	t.Run("soak_fails_when_embedded_runtime_loses_readiness", func(t *testing.T) {
		var calls int
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			if r.URL.Path == "/internal/v1/trial/readiness" {
				mu.Lock()
				calls++
				n := calls
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					_, _ = w.Write([]byte(`{"required":true,"ready":true,"failed":false,"reason":"runtime_ready"}`))
					return
				}
				_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":false,"reason":"runtime_starting"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := SupervisorConfig{
			ManagerHealthURL: srv.URL + "/health",
			Timings: TimingConfig{
				ReadinessPollInterval:    10 * time.Millisecond,
				TrialStabilizationWindow: 200 * time.Millisecond,
			},
			Trial: &TrialWatchdogConfig{
				LauncherToken: launcherTok,
				ManagerAddr:   addr,
			},
		}
		supSvc := newFakeRunningServiceForTrialTest(t)
		mgrSvc := newFakeRunningServiceForTrialTest(t)
		ingSvc := newFakeRunningServiceForTrialTest(t)
		code := runTrialStabilizationSoak(
			t.Context(),
			t.Context(),
			cfg,
			nil,
			supSvc,
			mgrSvc,
			ingSvc,
			make(chan error),
			func() string { return "" },
		)
		if code != FailureCodeEmbeddedRuntimeFailed {
			t.Fatalf("soak fail code = %q, want %q", code, FailureCodeEmbeddedRuntimeFailed)
		}
	})

	t.Run("rejects_missing_fields_and_failed_precedence_and_404_downgrade", func(t *testing.T) {
		malformedPayloads := []struct {
			name string
			body string
		}{
			{name: "empty_json", body: `{}`},
			{name: "missing_failed_field", body: `{"required":false,"ready":false}`},
			{name: "not_required_but_not_ready", body: `{"required":false,"ready":false,"failed":false}`},
		}
		for _, tc := range malformedPayloads {
			t.Run("pre_soak_rejects_"+tc.name, func(t *testing.T) {
				code := runCheck(t, 60*time.Millisecond, time.Time{}, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/internal/v1/trial/readiness" {
						http.NotFound(w, r)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.body))
				})
				if code != FailureCodeTrialTimeout {
					t.Fatalf("pre-soak %s code = %q, want %q", tc.name, code, FailureCodeTrialTimeout)
				}
			})
			t.Run("soak_rejects_"+tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/health" {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"ok":true}`))
						return
					}
					if r.URL.Path == "/internal/v1/trial/readiness" {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(tc.body))
						return
					}
					http.NotFound(w, r)
				}))
				defer srv.Close()
				cfg := SupervisorConfig{
					ManagerHealthURL: srv.URL + "/health",
					Timings: TimingConfig{
						ReadinessPollInterval:    10 * time.Millisecond,
						TrialStabilizationWindow: 80 * time.Millisecond,
					},
					Trial: &TrialWatchdogConfig{
						LauncherToken: launcherTok,
						ManagerAddr:   strings.TrimPrefix(srv.URL, "http://"),
					},
				}
				code := runTrialStabilizationSoak(
					t.Context(),
					t.Context(),
					cfg,
					nil,
					newFakeRunningServiceForTrialTest(t),
					newFakeRunningServiceForTrialTest(t),
					newFakeRunningServiceForTrialTest(t),
					make(chan error),
					func() string { return "" },
				)
				if code != FailureCodeEmbeddedRuntimeFailed {
					t.Fatalf("soak %s code = %q, want %q", tc.name, code, FailureCodeEmbeddedRuntimeFailed)
				}
			})
		}

		failedPrecedence := []struct {
			name string
			body string
		}{
			{name: "required_ready_and_failed", body: `{"required":true,"ready":true,"failed":true}`},
			{name: "not_required_not_ready_and_failed", body: `{"required":false,"ready":false,"failed":true}`},
		}
		for _, tc := range failedPrecedence {
			t.Run("pre_soak_fails_first_on_"+tc.name, func(t *testing.T) {
				code := runCheck(t, time.Second, time.Time{}, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/internal/v1/trial/readiness" {
						http.NotFound(w, r)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.body))
				})
				if code != FailureCodeEmbeddedRuntimeFailed {
					t.Fatalf("pre-soak %s code = %q, want %q", tc.name, code, FailureCodeEmbeddedRuntimeFailed)
				}
			})
			t.Run("soak_fails_first_on_"+tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/health" {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"ok":true}`))
						return
					}
					if r.URL.Path == "/internal/v1/trial/readiness" {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(tc.body))
						return
					}
					http.NotFound(w, r)
				}))
				defer srv.Close()
				cfg := SupervisorConfig{
					ManagerHealthURL: srv.URL + "/health",
					Timings: TimingConfig{
						ReadinessPollInterval:    10 * time.Millisecond,
						TrialStabilizationWindow: 80 * time.Millisecond,
					},
					Trial: &TrialWatchdogConfig{
						LauncherToken: launcherTok,
						ManagerAddr:   strings.TrimPrefix(srv.URL, "http://"),
					},
				}
				code := runTrialStabilizationSoak(
					t.Context(),
					t.Context(),
					cfg,
					nil,
					newFakeRunningServiceForTrialTest(t),
					newFakeRunningServiceForTrialTest(t),
					newFakeRunningServiceForTrialTest(t),
					make(chan error),
					func() string { return "" },
				)
				if code != FailureCodeEmbeddedRuntimeFailed {
					t.Fatalf("soak %s code = %q, want %q", tc.name, code, FailureCodeEmbeddedRuntimeFailed)
				}
			})
		}

		t.Run("404_after_supported_required_gate_fails_in_pre_soak_and_soak", func(t *testing.T) {
			var prePolls atomic.Int32
			code := runCheck(t, time.Second, time.Time{}, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/internal/v1/trial/readiness" {
					http.NotFound(w, r)
					return
				}
				if prePolls.Add(1) == 1 {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":false,"reason":"runtime_starting"}`))
					return
				}
				http.NotFound(w, r)
			})
			if code != FailureCodeEmbeddedRuntimeFailed {
				t.Fatalf("pre-soak 404-after-supported code = %q, want %q", code, FailureCodeEmbeddedRuntimeFailed)
			}

			var phaseCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				}
				if r.URL.Path == "/internal/v1/trial/readiness" {
					if phaseCalls.Add(1) == 1 {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"required":true,"ready":true,"failed":false,"reason":"runtime_ready"}`))
						return
					}
					http.NotFound(w, r)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()
			cfg := SupervisorConfig{
				ManagerHealthURL: srv.URL + "/health",
				Timings: TimingConfig{
					ReadinessPollInterval:          10 * time.Millisecond,
					TrialEmbeddedReadyTimeout:      time.Second,
					TrialEmbeddedReadyPollInterval: 10 * time.Millisecond,
					TrialStabilizationWindow:       120 * time.Millisecond,
				},
				Trial: &TrialWatchdogConfig{
					LauncherToken: launcherTok,
					ManagerAddr:   strings.TrimPrefix(srv.URL, "http://"),
				},
			}
			var gateObserved atomic.Bool
			var stderr lockedBuffer
			supSvc := newFakeRunningServiceForTrialTest(t)
			mgrSvc := newFakeRunningServiceForTrialTest(t)
			ingSvc := newFakeRunningServiceForTrialTest(t)
			preCode := waitForTrialEmbeddedReadinessWithGate(t.Context(), t.Context(), cfg, time.Time{}, nil, supSvc, mgrSvc, ingSvc, make(chan error), func() string { return "" }, &stderr, &gateObserved).Code
			if preCode != "" {
				t.Fatalf("preCode = %q, want empty", preCode)
			}
			soakCode := runTrialStabilizationSoakWithGate(t.Context(), t.Context(), cfg, time.Time{}, nil, supSvc, mgrSvc, ingSvc, make(chan error), func() string { return "" }, &gateObserved, nil).Code
			if soakCode != FailureCodeEmbeddedRuntimeFailed {
				t.Fatalf("soak 404-after-supported code = %q, want %q", soakCode, FailureCodeEmbeddedRuntimeFailed)
			}
		})
	})

	t.Run("bounds_slow_in_flight_requests_on_initial_and_subsequent_polls", func(t *testing.T) {
		t.Run("slow_initial_poll", func(t *testing.T) {
			start := time.Now()
			code := runCheck(t, 50*time.Millisecond, time.Time{}, func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(400 * time.Millisecond):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"required":true,"ready":true,"failed":false,"reason":"runtime_ready"}`))
				}
			})
			elapsed := time.Since(start)
			if code != FailureCodeTrialTimeout {
				t.Fatalf("slow initial poll code = %q, want %q", code, FailureCodeTrialTimeout)
			}
			if elapsed >= 250*time.Millisecond {
				t.Fatalf("slow initial poll was not bounded by waitCtx deadline: elapsed=%s", elapsed)
			}
		})

		t.Run("slow_subsequent_poll", func(t *testing.T) {
			var polls atomic.Int32
			start := time.Now()
			code := runCheck(t, 60*time.Millisecond, time.Time{}, func(w http.ResponseWriter, r *http.Request) {
				if polls.Add(1) == 1 {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"required":true,"ready":false,"failed":false,"reason":"runtime_starting"}`))
					return
				}
				select {
				case <-r.Context().Done():
				case <-time.After(400 * time.Millisecond):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"required":true,"ready":true,"failed":false,"reason":"runtime_ready"}`))
				}
			})
			elapsed := time.Since(start)
			if code != FailureCodeTrialTimeout {
				t.Fatalf("slow subsequent poll code = %q, want %q", code, FailureCodeTrialTimeout)
			}
			if elapsed >= 250*time.Millisecond {
				t.Fatalf("slow subsequent poll was not bounded by waitCtx deadline: elapsed=%s", elapsed)
			}
		})
	})
}

func TestLegacyNativeSupervisorProbeConfigAndSoakListenerFailure(t *testing.T) {
	var handshakeCalls, mgrHealthCalls atomic.Int32
	var closeListenerOnce sync.Once
	var supSrv *httptest.Server
	supSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/runtime/handshake" {
			n := handshakeCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer runtime-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			// The first handshake passes during soak_initial and the manager
			// health check finishes before soakTimer starts. On the second
			// handshake (inside soak_poll), close the listener so the next
			// periodic poll observes a real mid-soak listener loss.
			if n == 2 {
				if mgrHealthCalls.Load() < 1 {
					t.Error("second handshake arrived before initial sample completed")
				}
				closeListenerOnce.Do(func() { _ = supSrv.Listener.Close() })
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"protocolVersion":"v1"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer supSrv.Close()

	mgrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if handshakeCalls.Load() == 0 {
				t.Error("manager was probed before the supervisor handshake")
			}
			mgrHealthCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mgrSrv.Close()

	runtimeAddr := strings.TrimPrefix(supSrv.URL, "http://")
	var pidsMu sync.Mutex
	childPIDs := map[string]int{"supervisor": os.Getpid()}
	var cfg SupervisorConfig
	cfg.ManagerHealthURL = mgrSrv.URL + "/health"
	cfg.Timings = TimingConfig{
		ReadinessPollInterval:    10 * time.Millisecond,
		TrialStabilizationWindow: 500 * time.Millisecond,
	}
	configureNativeSupervisorReadiness(
		&cfg,
		runtimeAddr,
		"runtime-tok",
		newLoopbackNoProxyHTTPClient(250*time.Millisecond),
		&pidsMu,
		childPIDs,
	)
	if cfg.SupervisorTCPAddr != runtimeAddr {
		t.Fatalf("SupervisorTCPAddr = %q, want %q", cfg.SupervisorTCPAddr, runtimeAddr)
	}
	if cfg.SupervisorReadyFunc == nil || cfg.SupervisorReadyCheckFunc == nil {
		t.Fatal("expected both supervisor readiness callbacks")
	}

	supSvc := newFakeRunningServiceForTrialTest(t)
	mgrSvc := newFakeRunningServiceForTrialTest(t)
	ingSvc := newFakeRunningServiceForTrialTest(t)
	rec := runTrialStabilizationSoakWithGate(
		t.Context(),
		t.Context(),
		cfg,
		time.Time{},
		nil,
		supSvc,
		mgrSvc,
		ingSvc,
		make(chan error),
		func() string { return "" },
		&atomic.Bool{}, nil,
	)
	if rec.Code != FailureCodeSupervisorStartupFailed || rec.Stage != "soak_poll" || rec.Category != "tcp_refused" || handshakeCalls.Load() != 2 || mgrHealthCalls.Load() < 2 {
		t.Fatalf("expected healthy soak_initial then mid-soak listener loss in soak_poll, got %+v, handshakes=%d mgrHealth=%d", rec, handshakeCalls.Load(), mgrHealthCalls.Load())
	}
}

func trialTestChildren(t *testing.T) [3]trialChild {
	t.Helper()
	return trialCoreChildren(newFakeRunningServiceForTrialTest(t), newFakeRunningServiceForTrialTest(t), newFakeRunningServiceForTrialTest(t))
}

func noTrialFailure() string { return "" }

func runTrialTestSoak(op, shutdown context.Context, cfg SupervisorConfig, deadline time.Time, children [3]trialChild, getFailure func() string, logs io.Writer) trialFailureRecord {
	return runTrialStabilizationSoakWithGate(op, shutdown, cfg, deadline, nil, children[0].svc, children[1].svc, children[2].svc, nil, getFailure, &atomic.Bool{}, logs)
}

func TestTrialProbeFastHandshakeSkipsSlowStatus(t *testing.T) {
	const runtimeToken = "test-runtime-token"
	var handshakes, status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case runtimeHandshakeProbePath:
			handshakes.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+runtimeToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
		case runtimeStatusProbePath:
			status.Add(1)
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	children := trialTestChildren(t)
	cfg := SupervisorConfig{Timings: TimingConfig{
		TrialProbeTimeout: 300 * time.Millisecond, TrialStabilizationWindow: 30 * time.Millisecond, ReadinessPollInterval: time.Second,
	}}
	configureNativeSupervisorReadiness(&cfg, strings.TrimPrefix(srv.URL, "http://"), runtimeToken,
		newLoopbackNoProxyHTTPClient(cfg.Timings.TrialProbeTimeout), &sync.Mutex{}, map[string]int{"supervisor": os.Getpid()})
	deadline := time.Now().Add(3 * time.Second)
	if rec := runTrialTestSoak(ctx, ctx, cfg, deadline, children, noTrialFailure, nil); rec.Code != "" {
		t.Fatalf("soak failed: %+v", rec)
	}
	checkProcesses := func() trialFailureRecord { return trialChildFailure(children[:], false) }
	if rec := checkTrialChildrenReadyForCommit(ctx, ctx, cfg, deadline, children, checkProcesses, noTrialFailure, &atomic.Bool{}); rec.Code != "" {
		t.Fatalf("pre-commit failed: %+v", rec)
	}
	if handshakes.Load() != 3 || status.Load() != 0 {
		t.Fatalf("want initial, closing and pre-commit handshakes, no status: handshake=%d status=%d", handshakes.Load(), status.Load())
	}
}

func TestTrialSoakTimeoutStages(t *testing.T) {
	for _, tc := range []struct {
		name, wantStage string
		attempts        string // T times out; H is a healthy sample
		poll, window    time.Duration
		warnings        string // sequence of tolerated timeout counts, per sample
	}{
		{name: "initial_recovers_after_one", attempts: "THH", poll: time.Second, window: 20 * time.Millisecond, warnings: "1"},
		{name: "initial_recovers_after_two", attempts: "TTHH", poll: time.Second, window: 20 * time.Millisecond, warnings: "12"},
		{name: "initial_third_timeout_aborts", attempts: "TTT", poll: time.Second, window: 20 * time.Millisecond, warnings: "12", wantStage: "soak_initial"},
		{name: "polling_third_timeout_aborts", attempts: "HTTT", poll: 20 * time.Millisecond, window: time.Second, warnings: "12", wantStage: "soak_poll"},
		{name: "polling_healthy_sample_resets_count", attempts: "HTTHTTHHT", poll: 20 * time.Millisecond, window: 150 * time.Millisecond, warnings: "1212", wantStage: "soak_closing"},
		{name: "closing_timeout_is_strict", attempts: "HT", poll: time.Second, window: 20 * time.Millisecond, wantStage: "soak_closing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls int
				var logs bytes.Buffer
				cfg := SupervisorConfig{ActiveSlot: "v2.0.0-rc.1", Timings: TimingConfig{
					TrialProbeTimeout: 12 * time.Millisecond, ReadinessPollInterval: tc.poll, TrialStabilizationWindow: tc.window,
				}}
				cfg.SupervisorReadyCheckFunc = func(ctx context.Context) error {
					if calls >= len(tc.attempts) {
						t.Fatalf("unexpected sample %d", calls+1)
					}
					result := tc.attempts[calls]
					calls++
					if result == 'T' {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}
				rec := runTrialTestSoak(t.Context(), t.Context(), cfg, time.Time{}, trialTestChildren(t), noTrialFailure, &logs)
				if tc.wantStage == "" && rec.Code != "" || tc.wantStage != "" && (rec.Code != FailureCodeSupervisorStartupFailed || rec.Stage != tc.wantStage || rec.Category != "http_timeout") {
					t.Fatalf("unexpected sample result: %+v", rec)
				}
				if calls != len(tc.attempts) {
					t.Fatalf("observed %d attempts, want %d", calls, len(tc.attempts))
				}
				lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
				if strings.Count(logs.String(), "soak probe transient timeout") != len(tc.warnings) {
					t.Fatalf("unexpected transient warnings: %s", &logs)
				}
				for i, warning := range tc.warnings {
					if !strings.Contains(lines[i], fmt.Sprintf("consecutive=%c/2", warning)) {
						t.Fatalf("warning %d: %s", i, lines[i])
					}
				}
			})
		})
	}
}

func TestTrialProbePhaseInterruptionPrecedence(t *testing.T) {
	for _, phase := range []string{"soak_initial", "soak_poll", "soak_closing", "pre_commit"} {
		for _, tc := range []struct{ name, want string }{
			{"op_canceled", "canceled"}, {"op_deadline", "canceled"}, {"shutdown_canceled", "canceled"},
			{"trial_deadline", FailureCodeTrialTimeout}, {"recorded_failure_wins", FailureCodeIngressStartupFailed},
		} {
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					op, cancelOp := context.WithCancel(t.Context())
					defer cancelOp()
					if tc.name == "op_deadline" {
						var cancelTimeout context.CancelFunc
						op, cancelTimeout = context.WithTimeout(op, 120*time.Millisecond)
						defer cancelTimeout()
					}
					shutdown, cancelShutdown := context.WithCancel(t.Context())
					defer cancelShutdown()
					var deadline time.Time
					if tc.name == "trial_deadline" {
						deadline = time.Now().Add(120 * time.Millisecond)
					} else if tc.name == "op_deadline" {
						deadline = time.Now().Add(5 * time.Second)
					}
					var recorded string
					getFailure := func() string { return recorded }
					var calls int
					cfg := SupervisorConfig{Timings: TimingConfig{
						ReadinessPollInterval:    20 * time.Millisecond,
						TrialStabilizationWindow: 50 * time.Millisecond,
						TrialProbeTimeout:        time.Second,
					}}
					cfg.SupervisorReadyCheckFunc = func(attempt context.Context) error {
						calls++
						switch phase {
						case "soak_poll":
							if calls == 1 {
								return nil
							}
						case "soak_closing":
							if calls <= 3 {
								return nil
							}
						}
						switch tc.name {
						case "recorded_failure_wins":
							recorded = tc.want
							cancelOp()
							cancelShutdown()
						case "op_canceled":
							cancelOp()
						case "shutdown_canceled":
							cancelShutdown()
						}
						<-attempt.Done()
						return &probeError{Category: "http_timeout"}
					}
					var rec trialFailureRecord
					var logs bytes.Buffer
					children := trialTestChildren(t)
					if phase == "pre_commit" {
						rec = checkTrialChildrenReadyForCommit(op, shutdown, cfg, deadline, children, func() trialFailureRecord { return trialChildFailure(children[:], false) }, getFailure, &atomic.Bool{})
					} else {
						rec = runTrialTestSoak(op, shutdown, cfg, deadline, children, getFailure, &logs)
					}
					if rec.Code != tc.want || logs.Len() != 0 {
						t.Fatalf("got %+v logs=%s; want %s and no warnings", rec, &logs, tc.want)
					}
					if rec.Stage != phase {
						t.Fatalf("stage = %q, want %q (%+v)", rec.Stage, phase, rec)
					}
					if (tc.name == "trial_deadline" || tc.name == "op_deadline") && rec.Elapsed != 120*time.Millisecond {
						t.Fatalf("deadline did not clamp the phase: elapsed=%s (%+v)", rec.Elapsed, rec)
					}
				})
			})
		}
	}
	// The five-second recheck ceiling also applies without a trial deadline.
	synctest.Test(t, func(t *testing.T) {
		children := trialTestChildren(t)
		cfg := SupervisorConfig{
			Timings: TimingConfig{TrialProbeTimeout: 20 * time.Second},
			SupervisorReadyCheckFunc: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		rec := checkTrialChildrenReadyForCommit(t.Context(), t.Context(), cfg, time.Time{}, children, func() trialFailureRecord { return trialChildFailure(children[:], false) }, noTrialFailure, &atomic.Bool{})
		if rec.Code != FailureCodeTrialTimeout || rec.Category != "pre_commit_budget" || rec.Elapsed != 5*time.Second {
			t.Fatalf("pre-commit ceiling not enforced: %+v", rec)
		}
	})
}

func TestTrialProbePreCommitChecksBothIngressListeners(t *testing.T) {
	pub, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	admin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	cfg := SupervisorConfig{IngressPublicTCPAddr: pub.Addr().String(), IngressAdminTCPAddr: admin.Addr().String()}
	children := trialTestChildren(t)
	checkProcesses := func() trialFailureRecord { return trialChildFailure(children[:], false) }
	check := func() trialFailureRecord {
		return checkTrialChildrenReadyForCommit(t.Context(), t.Context(), cfg, time.Time{}, children, checkProcesses, noTrialFailure, &atomic.Bool{})
	}
	if rec := check(); rec.Code != "" {
		t.Fatalf("both listeners alive: %+v", rec)
	}
	for _, svc := range []struct {
		ln        net.Listener
		component string
	}{{admin, "ingress_admin"}, {pub, "ingress_public"}} {
		_ = svc.ln.Close()
		if rec := check(); rec.Code != FailureCodeIngressStartupFailed || rec.Component != svc.component || rec.Category != "tcp_refused" || rec.Addr != svc.ln.Addr().String() {
			t.Fatalf("%s failure not identified: %+v", svc.component, rec)
		}
	}
}

func TestTrialSoakHardFailuresAreNeverRetried(t *testing.T) {
	for _, tc := range []struct{ name, category, code string }{
		{"tcp_refused", "tcp_refused", FailureCodeSupervisorStartupFailed},
		{"foreign_listener", "proc_foreign_listener", FailureCodeSupervisorStartupFailed},
		{"unauthorized", "auth_rejected", FailureCodeSupervisorStartupFailed},
		{"unavailable", "http_status", FailureCodeSupervisorStartupFailed},
		{"ready_false", "ready_false", FailureCodeEmbeddedRuntimeFailed},
		{"ready_failed", "ready_failed", FailureCodeEmbeddedRuntimeFailed},
		{"bool_check_false", "ready_check_false", FailureCodeSupervisorStartupFailed},
		{"child_exit", "child_exit", FailureCodeManagerStartupFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var wantCalls int32 = 1
			cfg := SupervisorConfig{Timings: TimingConfig{TrialProbeTimeout: 300 * time.Millisecond, TrialStabilizationWindow: time.Second}}
			children := trialTestChildren(t)
			switch tc.name {
			case "tcp_refused":
				cfg.SupervisorTCPAddr = reserveLoopbackAddr(t)
				cfg.SupervisorReadyCheckFunc = func(context.Context) error { calls.Add(1); return nil }
				wantCalls = 0
			case "foreign_listener":
				cfg.SupervisorReadyCheckFunc = func(context.Context) error {
					calls.Add(1)
					return &probeError{Category: "proc_foreign_listener"}
				}
			case "unauthorized", "unavailable":
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if tc.name == "unauthorized" {
						w.WriteHeader(http.StatusUnauthorized)
					} else {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
				}))
				defer srv.Close()
				client := newLoopbackNoProxyHTTPClient(time.Second)
				cfg.SupervisorReadyCheckFunc = func(ctx context.Context) error {
					return probeRuntimeSupervisorHTTPReadyErr(ctx, client, srv.Listener.Addr().String(), "runtime-token")
				}
			case "ready_false", "ready_failed":
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					_, _ = fmt.Fprintf(w, `{"required":true,"ready":false,"failed":%t}`, tc.name == "ready_failed")
				}))
				defer srv.Close()
				cfg.Trial = &TrialWatchdogConfig{ManagerAddr: srv.Listener.Addr().String()}
			case "bool_check_false":
				cfg.SupervisorReadyFunc = func(context.Context) bool { calls.Add(1); return false }
			case "child_exit":
				mgr := children[1].svc
				mgr.current.waitStatus = 7 << 8
				mgr.current.reaped = true
				close(mgr.current.exitCh)
				cfg.SupervisorReadyCheckFunc = func(context.Context) error { calls.Add(1); return nil }
				wantCalls = 0
			}
			var logs bytes.Buffer
			rec := runTrialTestSoak(t.Context(), t.Context(), cfg, time.Time{}, children, noTrialFailure, &logs)
			if rec.Code != tc.code || rec.Category != tc.category || rec.Stage != "soak_initial" || calls.Load() != wantCalls || logs.Len() != 0 {
				t.Fatalf("got %+v, attempts=%d logs=%s; want %s/%s and no retries", rec, calls.Load(), &logs, tc.code, tc.category)
			}
			if tc.name == "child_exit" && (!rec.HasExit || rec.Running || rec.ExitCode != 7 || rec.NonZeroExits != 1) {
				t.Fatalf("child exit snapshot lost: %+v", rec)
			}
		})
	}
}

type blockingRollbackWriter struct {
	trigger         string
	started         chan struct{}
	unblock         <-chan struct{}
	blockOnce       sync.Once
	mu              sync.Mutex
	inFlight        bool
	concurrentWrite bool
	afterBlockLines []string
	blocked         bool
	buf             bytes.Buffer
}

func (w *blockingRollbackWriter) Write(p []byte) (int, error) {
	s := string(p)
	w.mu.Lock()
	if w.inFlight {
		w.concurrentWrite = true
	}
	if w.blocked {
		w.afterBlockLines = append(w.afterBlockLines, s)
	}
	shouldBlock := false
	if w.trigger != "" && strings.Contains(s, w.trigger) {
		w.blockOnce.Do(func() {
			shouldBlock = true
			w.blocked = true
			w.inFlight = true
		})
	}
	w.mu.Unlock()
	if shouldBlock {
		close(w.started)
		<-w.unblock
		w.mu.Lock()
		w.inFlight = false
		_, _ = w.buf.Write(p)
		w.mu.Unlock()
		return len(p), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *blockingRollbackWriter) stats() (concurrent bool, afterBlock []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.concurrentWrite, append([]string(nil), w.afterBlockLines...)
}

func TestTrialProbeRollbackDiagnosticsAndCancellation(t *testing.T) {
	for _, name := range []string{
		"timeout_threshold",
		"redacts_body_and_reason",
		"pre_commit_caller_canceled",
		"soak_publish_caller_canceled",
		"blocked_stderr_does_not_block_rollback",
		"stalled_sink_skips_rollback_writes",
	} {
		t.Run(name, func(t *testing.T) {
			const slot = "v2.0.0-beta.2"
			const runtimeToken = "runtime-secret-not-for-logs"
			const reason = "untrusted-readiness-reason"
			const body = "untrusted-http-body"
			fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.1")
			store := newTestNativeSlotStore(fx)
			archive, digest := buildRealBinarySlotArchive(t, fx.TestSelfExe, slot, slotSubprocessBehavior{})
			if _, _, err := store.StageSlotArchive(bytes.NewReader(archive), slot, digest, int64(len(archive)), nil); err != nil {
				t.Fatal(err)
			}
			snapshot := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-trial-probe-test", []byte("pre-trial-db"), []byte("pre-trial-key"))
			if err := store.WriteSlotState(SlotState{
				SchemaVersion: 2, State: SlotStateTrial, ActiveSlot: slot, BaseVersionAtSwitch: "v2.0.0-beta.1", TrialBootCount: 1,
				SnapshotDir: snapshot, SchemaGeneration: 2, PreviousSchemaGeneration: 1,
			}); err != nil {
				t.Fatal(err)
			}
			var logs lockedBuffer
			var blockWriter *blockingRollbackWriter
			var unblock chan struct{}
			var unblockOnce sync.Once
			releaseUnblock := func() {
				if unblock != nil {
					unblockOnce.Do(func() { close(unblock) })
				}
			}
			var stderrOut io.Writer = &logs
			if name == "blocked_stderr_does_not_block_rollback" || name == "stalled_sink_skips_rollback_writes" {
				origBudget := rollbackLogWriteBudget
				rollbackLogWriteBudget = 30 * time.Millisecond
				t.Cleanup(func() { rollbackLogWriteBudget = origBudget })
				unblock = make(chan struct{})
				defer releaseUnblock()
				trigger := "failure detail"
				if name == "stalled_sink_skips_rollback_writes" {
					trigger = "soak probe transient timeout"
				}
				blockWriter = &blockingRollbackWriter{
					trigger: trigger,
					started: make(chan struct{}),
					unblock: unblock,
				}
				stderrOut = blockWriter
			}
			var handshakes, readiness atomic.Int32
			var launcherToken atomic.Value
			// Bind the mock probe server before allocating simulated child ports
			// so the OS cannot hand the child's recently closed ephemeral port to
			// httptest.NewServer.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tok, _ := launcherToken.Load().(string)
				switch r.URL.Path {
				case runtimeHandshakeProbePath:
					if r.Header.Get("Authorization") != "Bearer "+runtimeToken {
						t.Error("missing runtime authorization")
					}
					attempt := handshakes.Add(1)
					if name == "timeout_threshold" || name == "soak_publish_caller_canceled" || name == "blocked_stderr_does_not_block_rollback" || name == "stalled_sink_skips_rollback_writes" || (name == "redacts_body_and_reason" && attempt == 1) {
						<-r.Context().Done()
						return
					}
					_, _ = fmt.Fprint(w, body)
				case trialReadinessProbePath:
					if r.Header.Get("Authorization") != "Bearer "+tok {
						t.Error("missing launcher authorization")
					}
					reqNum := readiness.Add(1)
					if name == "redacts_body_and_reason" {
						switch reqNum {
						case 1:
							// Exercise embedded_wait log path with untrusted reason.
							_, _ = fmt.Fprintf(w, `{"required":true,"ready":false,"failed":false,"reason":%q}`, reason+body+runtimeToken+tok)
							return
						case 2:
							_, _ = fmt.Fprintf(w, `{"required":true,"ready":true,"failed":false,"reason":%q}`, reason)
							return
						default:
							_, _ = fmt.Fprintf(w, `{"required":true,"ready":false,"failed":true,"reason":%q}`, reason+body+runtimeToken+tok)
							return
						}
					}
					_, _ = fmt.Fprintf(w, `{"required":true,"ready":true,"failed":false,"reason":%q}`, reason+body+runtimeToken+tok)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			cfg := buildTrialSupervisorTestConfig(t, fx, store, slot, filepath.Join(t.TempDir(), "hold.log"), stderrOut)
			cfg.Timings.TrialProbeTimeout = 250 * time.Millisecond
			cfg.Timings.TrialWatchdogTimeout = 8 * time.Second
			if name == "stalled_sink_skips_rollback_writes" {
				cfg.Timings.SIGKILLReapWait = 40 * time.Millisecond
			}
			launcherToken.Store(cfg.Trial.LauncherToken)
			cfg.Trial.ManagerAddr = server.Listener.Addr().String()
			client := newLoopbackNoProxyHTTPClient(time.Second)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			preCommitStarted := false
			cfg.beforeTrialCommit = func() { preCommitStarted = true }
			publishHookCalled := false
			if name == "soak_publish_caller_canceled" {
				cfg.beforeTrialFailurePublish = func() {
					publishHookCalled = true
					cancel()
				}
			}
			cfg.SupervisorReadyCheckFunc = func(attempt context.Context) error {
				if preCommitStarted && name == "pre_commit_caller_canceled" {
					cancel()
					<-attempt.Done()
					return attempt.Err()
				}
				return probeRuntimeSupervisorHTTPReadyErr(attempt, client, server.Listener.Addr().String(), runtimeToken)
			}
			var tr *ExecTransition
			var err error
			if name == "blocked_stderr_does_not_block_rollback" || name == "stalled_sink_skips_rollback_writes" {
				type runRes struct {
					tr  *ExecTransition
					err error
				}
				done := make(chan runRes, 1)
				go func() {
					rTr, rErr := RunSupervisorWithSlotTransition(ctx, cfg)
					done <- runRes{tr: rTr, err: rErr}
				}()
				select {
				case res := <-done:
					tr, err = res.tr, res.err
				case <-time.After(12 * time.Second):
					releaseUnblock()
					cancel()
					<-done
					t.Fatalf("rollback hung on blocked stderr writer for %s", name)
				}
			} else {
				tr, err = RunSupervisorWithSlotTransition(ctx, cfg)
			}
			if err != nil {
				t.Fatalf("supervision: %v\n%s", err, logs.String())
			}
			state, exists, err := store.ReadSlotStateIfExists()
			if err != nil || !exists {
				t.Fatalf("read slot state: exists=%t err=%v", exists, err)
			}
			if name == "blocked_stderr_does_not_block_rollback" || name == "stalled_sink_skips_rollback_writes" {
				select {
				case <-blockWriter.started:
				default:
					t.Fatalf("expected blocked writer to be triggered for %s", name)
				}
				concurrent, afterBlock := blockWriter.stats()
				if concurrent {
					t.Fatalf("detected concurrent Write on blocked stderr writer for %s", name)
				}
				if len(afterBlock) != 0 {
					t.Fatalf("expected subsequent rollback writes to be suppressed after stall for %s, got %q", name, afterBlock)
				}
				if tr == nil || state.State != SlotStateRolledBack || state.LastFailureCode != FailureCodeSupervisorStartupFailed {
					t.Fatalf("blocked stderr prevented durable rollback (%s): state=%+v transition=%+v", name, state, tr)
				}
				return
			}
			output := logs.String()
			for _, secret := range []string{runtimeToken, cfg.Trial.LauncherToken, reason, body} {
				if strings.Contains(output, secret) {
					t.Fatal("trial output contains untrusted probe material")
				}
			}
			if name == "pre_commit_caller_canceled" || name == "soak_publish_caller_canceled" {
				if (name == "pre_commit_caller_canceled" && !preCommitStarted) || (name == "soak_publish_caller_canceled" && !publishHookCalled) {
					t.Fatalf("expected cancellation hook to fire for %s", name)
				}
				if tr != nil || state.State != SlotStateTrial || state.LastFailureCode != "" || strings.Contains(output, "failure detail") {
					t.Fatalf("caller cancellation changed trial state: state=%+v transition=%+v\n%s", state, tr, output)
				}
				return
			}
			wantCode, component, category, probePath, warnings, wantHandshakes := FailureCodeSupervisorStartupFailed, "supervisor", "http_timeout", runtimeHandshakeProbePath, 2, int32(3)
			if name == "redacts_body_and_reason" {
				wantCode, component, category, probePath, warnings, wantHandshakes = FailureCodeEmbeddedRuntimeFailed, "embedded", "ready_failed", trialReadinessProbePath, 1, 2
				if !strings.Contains(output, "waiting up to ") || !strings.Contains(output, "(category=ready_false)") {
					t.Fatalf("expected redacted embedded_wait log line:\n%s", output)
				}
			}
			if tr == nil || state.State != SlotStateRolledBack || state.LastFailureCode != wantCode || handshakes.Load() != wantHandshakes {
				t.Fatalf("unexpected rollback: state=%+v transition=%+v handshakes=%d\n%s", state, tr, handshakes.Load(), output)
			}
			if strings.Count(output, "soak probe transient timeout") != warnings {
				t.Fatalf("wrong transient warning count:\n%s", output)
			}
			detail := fmt.Sprintf("[launcher] trial %s failure detail (stage=soak_initial, code=%s, component=%s, category=%s, elapsed=", slot, wantCode, component, category)
			failureLine := fmt.Sprintf("[launcher] trial %s failed (%s)", slot, wantCode)
			lines := strings.Split(output, "\n")
			for i, line := range lines[:len(lines)-1] {
				if strings.HasPrefix(line, detail) && strings.Contains(line, "path="+probePath) && strings.HasPrefix(lines[i+1], failureLine) {
					return
				}
			}
			t.Fatalf("missing structured detail adjacent to rollback:\n%s", output)
		})
	}
}

func TestTrialProbeMidSampleChildCrashAttribution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		children := trialTestChildren(t)
		var probeCalls int
		cfg := SupervisorConfig{
			Timings: TimingConfig{TrialProbeTimeout: 50 * time.Millisecond},
			SupervisorReadyCheckFunc: func(ctx context.Context) error {
				probeCalls++
				// Simulate supervisor crashing mid-probe and causing the probe
				// to hit its attempt-local timeout.
				children[0].svc.mu.Lock()
				children[0].svc.current.waitStatus = syscall.WaitStatus(9)
				children[0].svc.current.reaped = true
				close(children[0].svc.current.exitCh)
				children[0].svc.mu.Unlock()
				<-ctx.Done()
				return ctx.Err()
			},
		}
		var logs bytes.Buffer
		rec := runTrialTestSoak(t.Context(), t.Context(), cfg, time.Time{}, children, noTrialFailure, &logs)
		if rec.Code != FailureCodeSupervisorStartupFailed || rec.Category != "child_exit" || rec.Signal != syscall.SIGKILL || probeCalls != 1 || logs.Len() != 0 {
			t.Fatalf("mid-sample child crash misattributed or retried: rec=%+v calls=%d logs=%s", rec, probeCalls, &logs)
		}
	})
}

func TestManagedServiceDiagnosticSnapshotTwoGenerations(t *testing.T) {
	svc := &managedService{
		starts:         2,
		reapedCount:    1,
		nonZeroExits:   1,
		lastExitPID:    101,
		lastExitStatus: syscall.WaitStatus(7 << 8),
		lastExitReaped: true,
		current:        &runningChild{pid: 202, exitCh: make(chan struct{})},
	}
	snap := svc.diagnosticSnapshot()
	if snap.PID != 202 || snap.ExitPID != 101 || !snap.Running || !snap.HasExit || snap.ExitCode != 7 || snap.Starts != 2 || snap.NonZeroExits != 1 {
		t.Fatalf("unexpected two-generation snapshot: %+v", snap)
	}
	child := trialChild{svc: svc, component: "supervisor", code: FailureCodeSupervisorStartupFailed}
	rec := child.failure(snap)
	rec.Stage = "soak_poll"
	var out bytes.Buffer
	rec.log(&out, "v2.0.0-rc.3", 0, 0)
	line := out.String()
	if !strings.Contains(line, "category=child_restarted") || !strings.Contains(line, "pid=202") || !strings.Contains(line, "exit_pid=101, exit_code=7") {
		t.Fatalf("expected distinct pid and exit_pid in restart diagnostic log:\n%s", line)
	}
}

func TestTrialHelperStartupFailureAttribution(t *testing.T) {
	runningHelper := newFakeRunningServiceForTrialTest(t)
	rec := trialHelperStartupFailure(trialChild{svc: runningHelper, component: "upgrade_worker", code: FailureCodeManagerStartupFailed, optional: true}, 250*time.Millisecond)
	if rec.Code != FailureCodeManagerStartupFailed || rec.Component != "upgrade_worker" || rec.Category != "startup_failed" || rec.Stage != "startup" || !rec.Running {
		t.Fatalf("unexpected running helper startup failure: %+v", rec)
	}

	exitedHelper := &managedService{
		starts:         1,
		reapedCount:    1,
		lastExitPID:    303,
		lastExitStatus: syscall.WaitStatus(0),
		lastExitReaped: true,
	}
	rec = trialHelperStartupFailure(trialChild{svc: exitedHelper, component: "backfill_reader", code: FailureCodeManagerStartupFailed, optional: true}, 100*time.Millisecond)
	if rec.Code != FailureCodeManagerStartupFailed || rec.Component != "backfill_reader" || rec.Category != "child_exit" || rec.PID != 303 || !rec.HasExit || rec.ExitCode != 0 {
		t.Fatalf("unexpected exited helper startup failure: %+v", rec)
	}
}

func TestTypedNilBoundedRollbackWriterFallsBack(t *testing.T) {
	var typedNil *boundedRollbackLogWriter
	got := newBoundedRollbackLogWriter(typedNil, 10*time.Millisecond)
	if got == nil || got.w != os.Stderr {
		t.Fatalf("expected typed-nil writer to fall back to os.Stderr, got %+v", got)
	}
}

func TestNewSupervisorConfigHandlesNilPreparedRuntime(t *testing.T) {
	cfg := NewSupervisorConfig(nil, nil)
	if cfg.SupervisorTCPAddr != "" {
		t.Fatalf("SupervisorTCPAddr = %q, want empty for nil prepared runtime", cfg.SupervisorTCPAddr)
	}
}
