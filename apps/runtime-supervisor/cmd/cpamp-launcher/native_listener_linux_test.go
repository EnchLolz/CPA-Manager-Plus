//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func init() {
	restrictSimulatedSupervisorFDs = func() error {
		return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
	}
	assertSimulatedSupervisorFDsRestricted = func(t *testing.T, runDir string) {
		t.Helper()
		pidFile, err := os.ReadFile(filepath.Join(runDir, "runtime-supervisor.pid"))
		if err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(string(pidFile), "\n")
		pid, err := strconv.Atoi(strings.TrimPrefix(line, "pid="))
		if err != nil || pid <= 0 {
			t.Fatalf("invalid runtime supervisor PID record: %q", line)
		}
		_, err = os.Readlink(fmt.Sprintf("/proc/%d/fd/0", pid))
		if errors.Is(err, os.ErrPermission) {
			return
		}
		if err == nil {
			status, statusErr := os.ReadFile("/proc/self/status")
			if statusErr != nil {
				t.Fatal(statusErr)
			}
			for _, line := range strings.Split(string(status), "\n") {
				if value, ok := strings.CutPrefix(line, "CapEff:"); ok {
					caps, parseErr := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
					if parseErr == nil && caps&(uint64(1)<<unix.CAP_SYS_PTRACE) != 0 {
						t.Skip("test runner has CAP_SYS_PTRACE; run without it to assert proc fd denial")
					}
				}
			}
		}
		t.Fatalf("committed Supervisor's proc fd was not denied: %v", err)
	}
}

func TestNativePreboundListenerUsesPlainTCP(t *testing.T) {
	t.Setenv("GODEBUG", "multipathtcp=3")
	file, _, err := bindNativeRuntimeListener(t.Context(), reserveLoopbackAddr(t))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	protocol, err := unix.GetsockoptInt(int(file.Fd()), unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil || protocol != unix.IPPROTO_TCP {
		t.Fatalf("prebound socket protocol=%d, err=%v; want IPPROTO_TCP", protocol, err)
	}
}

const nativeProcTableHeader = "sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"

func nativeProcSocketRow(addr string, uid uint32, inode uint64) string {
	ap := netip.MustParseAddrPort(addr)
	ip := ap.Addr().AsSlice()
	var local strings.Builder
	for i := 0; i < len(ip); i += 4 {
		fmt.Fprintf(&local, "%08X", binary.NativeEndian.Uint32(ip[i:i+4]))
	}
	return fmt.Sprintf("0: %s:%04X 00000000:0000 0A 0:0 00:0 0 %d 0 %d\n", local.String(), ap.Port(), uid, inode)
}

func TestNativeListenerTables(t *testing.T) {
	id := nativeListenerIdentity{addr: netip.MustParseAddrPort("127.0.0.1:18318"), inode: 55001, uid: 285}
	good := nativeProcSocketRow(id.addr.String(), id.uid, id.inode)
	other := nativeProcSocketRow("127.0.0.2:18318", id.uid, 55002)
	tests := []struct {
		name, v4, v6, want string
		v4Err, v6Err       error
		noV6               bool
	}{
		{name: "unique_listener_no_pid_fd_table_needed", v4: good + other},
		{name: "same_inode_wrong_uid", v4: nativeProcSocketRow(id.addr.String(), id.uid+1, id.inode), want: "proc_foreign_listener"},
		{name: "same_uid_wrong_inode", v4: nativeProcSocketRow(id.addr.String(), id.uid, id.inode+1), want: "proc_foreign_listener"},
		{name: "duplicate", v4: good + good, want: "proc_foreign_listener"},
		{name: "v4_wildcard", v4: good + nativeProcSocketRow("0.0.0.0:18318", id.uid, id.inode+1), want: "proc_foreign_listener"},
		{name: "v6_wildcard", v4: good, v6: nativeProcSocketRow("[::]:18318", id.uid, id.inode+1), want: "proc_foreign_listener"},
		{name: "v4_mapped_v6", v4: good, v6: nativeProcSocketRow("[::ffff:127.0.0.1]:18318", id.uid, id.inode+1), want: "proc_foreign_listener"},
		{name: "v4_mapped_v6_wildcard", v4: good, v6: nativeProcSocketRow("[::ffff:0.0.0.0]:18318", id.uid, id.inode+1), want: "proc_foreign_listener"},
		{name: "listen_without_inode", v4: good + nativeProcSocketRow(id.addr.String(), id.uid, 0), want: "proc_foreign_listener"},
		{name: "missing", v4: other, want: "proc_listen_missing"},
		{name: "v6_unavailable", v4: good, v6Err: os.ErrNotExist, noV6: true},
		{name: "v6_missing_but_available", v4: good, v6Err: os.ErrNotExist, want: "proc_tables_unreadable"},
		{name: "v6_denied_even_if_unavailable", v4: good, v6Err: os.ErrPermission, noV6: true, want: "proc_tables_unreadable"},
		{name: "v4_missing", v4Err: os.ErrNotExist, want: "proc_tables_unreadable"},
		{name: "both_tables_unreadable", v4Err: os.ErrPermission, v6Err: os.ErrPermission, want: "proc_tables_unreadable"},
		{name: "corrupt_second_table", v4: good, v6: "0: INCOMPLETE\n", want: "proc_parse_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyNativeListenerTables(t.Context(), id, "/proc/net", func(path string) (io.ReadCloser, error) {
				switch path {
				case "/proc/net/tcp":
					return io.NopCloser(strings.NewReader(nativeProcTableHeader + tc.v4)), tc.v4Err
				case "/proc/net/tcp6":
					return io.NopCloser(strings.NewReader(nativeProcTableHeader + tc.v6)), tc.v6Err
				default:
					t.Fatalf("unexpected read: %s", path)
					return nil, os.ErrNotExist
				}
			}, func(family int) bool { return family == unix.AF_INET6 && tc.noV6 })
			assertNativeProbeCategory(t, err, tc.want)
		})
	}

	t.Run("IPv6_target", func(t *testing.T) {
		ipv6 := nativeListenerIdentity{addr: netip.MustParseAddrPort("[::1]:18320"), inode: 53, uid: 1}
		err := verifyNativeListenerTables(t.Context(), ipv6, "/proc/net", func(path string) (io.ReadCloser, error) {
			table := nativeProcTableHeader
			if filepath.Base(path) == "tcp6" {
				table += nativeProcSocketRow(ipv6.addr.String(), ipv6.uid, ipv6.inode)
			}
			return io.NopCloser(strings.NewReader(table)), nil
		}, func(int) bool { return false })
		assertNativeProbeCategory(t, err, "")
	})

	t.Run("deadline_during_second_table_read", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		var reads int
		err := verifyNativeListenerTables(ctx, id, "/proc/net", func(path string) (io.ReadCloser, error) {
			reads++
			if filepath.Base(path) == "tcp6" {
				<-ctx.Done()
				return nil, os.ErrPermission
			}
			return io.NopCloser(strings.NewReader(nativeProcTableHeader + good)), nil
		}, func(int) bool { return false })
		assertNativeProbeCategory(t, err, "proc_timeout")
		if reads != 2 || !isProbeTimeout(err) {
			t.Fatalf("second table expiry not surfaced as local timeout: reads=%d err=%v", reads, err)
		}
	})
}

func assertNativeProbeCategory(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatalf("unexpected probe failure: %v", err)
		}
		return
	}
	var detail *probeError
	if !errors.As(err, &detail) || detail.Category != want {
		t.Fatalf("probe error = %v, want %s", err, want)
	}
}

func testNativeBoundListener(t *testing.T) (net.Listener, nativeListenerIdentity) {
	t.Helper()
	file, id, err := bindNativeRuntimeListener(t.Context(), reserveLoopbackAddr(t))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.FileListener(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln, id
}

func testNativeGeneration(t *testing.T, id nativeListenerIdentity) *managedService {
	t.Helper()
	svc := newFakeRunningServiceForTrialTest(t)
	svc.current.nativeListener = id
	svc.current.generation = svc.starts
	svc.current.pid = os.Getpid()
	return svc
}

func TestNativeProbeUsesFreshVerifiedConnection(t *testing.T) {
	const token = "test-token"
	ln, id := testNativeBoundListener(t)
	svc := testNativeGeneration(t, id)
	var requests, connections atomic.Int32
	startServer := func(ln net.Listener, handler http.HandlerFunc, count *atomic.Int32) *httptest.Server {
		srv := httptest.NewUnstartedServer(handler)
		_ = srv.Listener.Close()
		srv.Listener = ln
		srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				count.Add(1)
			}
		}
		srv.Start()
		t.Cleanup(srv.Close)
		return srv
	}
	srv := startServer(ln, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != runtimeHandshakeProbePath || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect request on the verified connection")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}, &connections)
	cfg := SupervisorConfig{NativeMode: true, Timings: TimingConfig{TrialStabilizationWindow: 20 * time.Millisecond, ReadinessPollInterval: time.Second}}
	configureNativeListenerHandoff(&cfg, id.addr.String(), token)
	children := trialCoreChildren(svc, newFakeRunningServiceForTrialTest(t), newFakeRunningServiceForTrialTest(t))
	deadline := time.Now().Add(6 * time.Second)
	if rec := runTrialTestSoak(t.Context(), t.Context(), cfg, deadline, children, noTrialFailure, nil); rec.Code != "" {
		t.Fatalf("soak failed: %+v", rec)
	}
	if requests.Load() != 2 || connections.Load() != 2 {
		t.Fatalf("want exactly one new connection per initial/closing handshake; got requests=%d connections=%d", requests.Load(), connections.Load())
	}

	// Pre-commit must not reuse earlier authenticated connections or transmit
	// headers to a new listener on the same address, even under the same UID.
	srv.Close()
	foreign, err := net.Listen("tcp4", id.addr.String())
	if err != nil {
		t.Fatal(err)
	}
	var foreignRequests, foreignConnections atomic.Int32
	foreignSrv := startServer(foreign, func(w http.ResponseWriter, _ *http.Request) {
		foreignRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}, &foreignConnections)
	checkProcesses := func() trialFailureRecord { return trialChildFailure(children[:], false) }
	rec := checkTrialChildrenReadyForCommit(t.Context(), t.Context(), cfg, deadline, children, checkProcesses, noTrialFailure, &atomic.Bool{})
	foreignSrv.Close()
	if rec.Stage != "pre_commit" || rec.Code != FailureCodeSupervisorStartupFailed || rec.Category != "proc_foreign_listener" || foreignRequests.Load() != 0 || foreignConnections.Load() > 1 {
		t.Fatalf("replacement failed closed incorrectly: %+v, foreign requests=%d connections=%d", rec, foreignRequests.Load(), foreignConnections.Load())
	}
	assertNativeProbeCategory(t, checkTrialSupervisorReadyErr(t.Context(), cfg, svc, time.Second), "tcp_refused")
}

func TestNativeProbeHandshakeIsStrictAndRechecks(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		status                    int
		changeBefore, changeAfter bool
		checks, requests          int
		want                      string
	}{
		{name: "not_found_no_fallback", status: 404, checks: 1, requests: 1, want: "http_status"},
		{name: "redirect_not_followed", status: 307, checks: 1, requests: 1, want: "http_status"},
		{name: "auth_rejected", status: 401, checks: 1, requests: 1, want: "auth_rejected"},
		{name: "generation_changes_before_bearer", status: 200, changeBefore: true, checks: 1, want: "proc_generation_changed"},
		{name: "generation_changes_after_handshake", status: 200, changeAfter: true, checks: 2, requests: 1, want: "proc_generation_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, id := testNativeBoundListener(t)
			svc := testNativeGeneration(t, id)
			var requests atomic.Int32
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != runtimeHandshakeProbePath || r.Header.Get("Authorization") != "Bearer private-token" {
					t.Error("unexpected path or authentication")
				}
				w.Header().Set("Location", "/health")
				w.WriteHeader(tc.status)
			})}
			go func() { _ = srv.Serve(ln) }()
			defer srv.Close()
			var checks int
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			err := probeNativeRuntimeListener(ctx, svc, id.addr.String(), "private-token", func(ctx context.Context, got nativeListenerIdentity) error {
				checks++
				if got != id {
					t.Fatalf("wrong identity in sample: %+v", got)
				}
				if (checks == 1 && tc.changeBefore) || (checks == 2 && tc.changeAfter) {
					svc.mu.Lock()
					close(svc.current.exitCh)
					svc.starts++
					svc.current = &runningChild{pid: os.Getpid(), generation: svc.starts, nativeListener: id, exitCh: make(chan struct{})}
					svc.mu.Unlock()
				}
				return verifyNativeRuntimeListener(ctx, got)
			})
			assertNativeProbeCategory(t, err, tc.want)
			if checks != tc.checks || requests.Load() != int32(tc.requests) {
				t.Fatalf("checks=%d requests=%d, want %d/%d", checks, requests.Load(), tc.checks, tc.requests)
			}
		})
	}
}

func TestNativeProbeBudgetDuringRestart(t *testing.T) {
	_, id := testNativeBoundListener(t)
	svc := testNativeGeneration(t, id)
	svc.mu.Lock() // A restart is still inside cmd.Start.
	defer svc.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		done <- probeNativeRuntimeListener(ctx, svc, id.addr.String(), "token", verifyNativeRuntimeListener)
	}()
	select {
	case err := <-done:
		assertNativeProbeCategory(t, err, "proc_timeout")
	case <-time.After(time.Second):
		t.Fatal("probe blocked behind restart past its deadline")
	}
}

func TestNativeProbeSharedBudgetAndShutdownCancellation(t *testing.T) {
	ln, id := testNativeBoundListener(t)
	svc := testNativeGeneration(t, id)
	entered := make(chan struct{}, 2)
	server := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-r.Context().Done()
	})}
	go func() { _ = server.Serve(ln) }()
	defer server.Close()

	t.Run("shared_deadline", func(t *testing.T) {
		const budget = 200 * time.Millisecond
		var firstDeadline time.Time
		err := runTrialProbeAttempt(t.Context(), budget, func(ctx context.Context) error {
			firstDeadline, _ = ctx.Deadline()
			return probeNativeRuntimeListener(ctx, svc, id.addr.String(), "private-token", func(ctx context.Context, _ nativeListenerIdentity) error {
				if got, ok := ctx.Deadline(); !ok || !got.Equal(firstDeadline) {
					t.Fatalf("validation refreshed the attempt deadline: got %v, want %v", got, firstDeadline)
				}
				return nil
			})
		})
		var local trialAttemptTimeout
		if !errors.As(err, &local) {
			t.Fatalf("handshake should time out within the shared attempt: %v", err)
		}
		select {
		case <-entered:
		default:
			t.Fatal("handshake did not reach the server before the deadline")
		}
	})

	t.Run("shutdown_interrupts_inflight_handshake", func(t *testing.T) {
		shutdown, stop := context.WithCancel(t.Context())
		defer stop()
		phase, cancel := newTrialPhaseContext(t.Context(), shutdown, time.Time{})
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- runTrialProbeAttempt(phase, 5*time.Second, func(ctx context.Context) error {
				return probeNativeRuntimeListener(ctx, svc, id.addr.String(), "private-token", verifyNativeRuntimeListener)
			})
		}()
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("probe stopped before handshake: %v", err)
		case <-time.After(2 * time.Second):
			t.Fatal("probe did not reach the handshake")
		}
		stop()
		select {
		case err := <-done:
			if err == nil || isProbeTimeout(err) {
				t.Fatalf("shutdown cancellation mapped to healthy or local timeout: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown did not interrupt the handshake")
		}
	})
}

func TestNativeInitialBindConflictPreservesTrial(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-beta.1")
	store := newTestNativeSlotStore(fx)
	const slot = "v2.0.0-beta.2"
	snap := writeVerifiedSnapshotDir(t, fx.DataDir, "pre-bind", []byte("base"), []byte("key"))
	state := SlotState{SchemaVersion: 2, State: SlotStateTrial, TrialBootCount: 1, ActiveSlot: slot, SnapshotDir: snap,
		BaseVersionAtSwitch: "v2.0.0-beta.1", TrialID: "attempt-0123456789abcdef", SchemaGeneration: 1, PreviousSchemaGeneration: 1}
	if err := store.WriteSlotState(state); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(fx.DataDir, "manager.db")
	if err := os.WriteFile(db, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	busy, err := net.Listen("tcp", fx.RuntimeAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	cfg := buildTrialSupervisorTestConfig(t, fx, store, slot, "", io.Discard)
	cfg.NativeMode = true
	cfg.Trial.baseInstallation = BaseInstallationInfo{Mode: LauncherModeNative, InstallRoot: fx.HomeDir}
	cfg.Timings.TrialWatchdogTimeout = time.Second
	if !configureNativeListenerHandoff(&cfg, fx.RuntimeAddr, strings.Repeat("a", 64)) {
		t.Fatal("missing handoff")
	}
	tr, err := RunSupervisorWithSlotTransition(t.Context(), cfg)
	if tr != nil || err == nil || !strings.Contains(err.Error(), "supervisor never started") {
		t.Fatalf("transition=%v err=%v", tr, err)
	}
	got, _, err := store.ReadSlotStateIfExists()
	if err != nil || got.State != SlotStateTrial || got.SchemaVersion != 2 || got.SnapshotDir != snap {
		t.Fatalf("trial lost: %+v %v", got, err)
	}
	if b, err := os.ReadFile(db); err != nil || string(b) != "keep" {
		t.Fatalf("data replayed: %q %v", b, err)
	}
}

func TestNativeListenerClosesOnStartFailureAndCancellation(t *testing.T) {
	reaper := newCentralReaper()
	defer reaper.stop()
	for _, tc := range []struct {
		name   string
		cancel bool
	}{{"exec_failure", false}, {"canceled_after_bind", true}} {
		t.Run(tc.name, func(t *testing.T) {
			addr := reserveLoopbackAddr(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cfg := nativeRuntimeListenerConfig{bind: func(ctx context.Context) (*os.File, nativeListenerIdentity, error) {
				f, id, err := bindNativeRuntimeListener(ctx, addr)
				if tc.cancel {
					cancel()
				}
				return f, id, err
			}}
			child, err := reaper.startChild(ctx, ChildSpec{Executable: filepath.Join(t.TempDir(), "nonexistent")}, false, nil, nil, nil, &cfg)
			if child != nil || err == nil || errors.Is(err, context.Canceled) != tc.cancel {
				t.Fatalf("child=%v err=%v", child, err)
			}
			ln, err := net.Listen("tcp4", addr)
			if err != nil {
				t.Fatalf("launcher leaked a listener: %v", err)
			}
			_ = ln.Close()
		})
	}
}

func TestNativeStartupWaitsForHandshakeAndRebindsOnRestart(t *testing.T) {
	addr := reserveLoopbackAddr(t)
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "serve")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	supExe := filepath.Join(dir, "cpamp-runtime-supervisor")
	if err := os.Symlink(exe, supExe); err != nil {
		t.Fatal(err)
	}
	const token = "native-test-runtime-token"
	supStarts := make(chan int, 4)
	mgrStarts := make(chan int, 1)
	cfg := SupervisorConfig{
		NativeMode: true,
		SupervisorSpec: ChildSpec{Name: "supervisor", Executable: supExe, Env: []string{
			"CPAMP_RUNTIME_ADDR=" + addr, "CPAMP_RUNTIME_TOKEN=" + token,
			"CPAMP_TEST_NATIVE_SUPERVISOR_READY_FILE=" + readyFile,
		}},
		ManagerSpec: helperChildSpec(t, "manager"),
		IngressSpec: helperChildSpec(t, "ingress"),
		Timings:     TimingConfig{ReadinessPollInterval: 10 * time.Millisecond, InitialBackoff: 20 * time.Millisecond},
		Stdout:      io.Discard,
		Stderr:      io.Discard,
		OnChildStart: func(name string, pid int) {
			switch name {
			case "supervisor":
				supStarts <- pid
			case "manager":
				mgrStarts <- pid
			}
		},
	}
	configureNativeListenerHandoff(&cfg, addr, token)
	bound := make(chan nativeListenerIdentity, 4)
	bind := cfg.nativeListener.bind
	cfg.nativeListener.bind = func(ctx context.Context) (*os.File, nativeListenerIdentity, error) {
		f, id, err := bind(ctx)
		if err == nil {
			bound <- id
		}
		return f, id, err
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var runErr error
	go func() {
		_, runErr = RunSupervisorWithSlotTransition(ctx, cfg)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("launcher failed to shut down")
		}
	}()
	waitStart := func(starts <-chan int) int {
		t.Helper()
		select {
		case pid := <-starts:
			return pid
		case <-done:
			t.Fatalf("launcher exited early: %v", runErr)
		case <-time.After(5 * time.Second):
			t.Fatal("child did not start")
		}
		return 0
	}
	firstPID := waitStart(supStarts)
	first := <-bound
	conn, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatalf("prebound listener not reachable: %v", err)
	}
	_ = conn.Close()
	select {
	case <-mgrStarts:
		t.Fatal("Manager started before the authenticated handshake")
	case <-time.After(75 * time.Millisecond):
	}
	if err := syscall.Kill(firstPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	secondPID := waitStart(supStarts)
	second := <-bound
	if firstPID == secondPID || first.inode == second.inode {
		t.Fatalf("restart reused old process/listener: pid=%d/%d inode=%d/%d", firstPID, secondPID, first.inode, second.inode)
	}
	if err := os.WriteFile(readyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitStart(mgrStarts)
	cancel()
	select {
	case <-done:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("launcher did not finish shutdown")
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatalf("listener surviving launcher shutdown: %v", err)
	}
	_ = ln.Close()
}
