package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRuntimeListenerAdoptsWithoutLeakingAcrossExec(t *testing.T) {
	for _, tc := range []struct{ network, addr string }{
		{"tcp4", "127.0.0.1:0"}, {"tcp6", "[::1]:0"},
	} {
		t.Run(tc.network, func(t *testing.T) {
			listener, file := handoffTCPFile(t, tc.network, tc.addr)
			cmd := handoffTestCommand(t, "adopt", listener.Addr().String(), file)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("adoption subprocess: %v\n%s", err, output)
			}
		})
	}
}

func TestRuntimeListenerServesOnThePreboundSocketAndReleasesItOnShutdown(t *testing.T) {
	listener, file := handoffTCPFile(t, "tcp4", "127.0.0.1:0")
	addr := listener.Addr().String()
	// This connection was queued before Supervisor started. A new bind
	// cannot serve it, even if that bind somehow reuses the same address.
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}

	cmd := handoffTestCommand(t, "serve", addr, file)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Logf("Supervisor output:\n%s", output.String())
		}
	})
	if err := errors.Join(listener.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/v1/runtime/handshake", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	req.Header.Set("Authorization", "Bearer runtime-token")
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var handshake runtimeResponse
	if err := json.NewDecoder(resp.Body).Decode(&handshake); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || handshake.RuntimeIdentity != "handoff-test" || handshake.RuntimeGeneration == 0 {
		t.Fatalf("handshake: status %d, response %+v", resp.StatusCode, handshake)
	}
	if err := cmd.Process.Signal(unix.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Supervisor shutdown: %v\n%s", err, output.String())
	}
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("prebound socket still accepts connections after Supervisor shutdown")
	}
}

func TestRuntimeListenerRejectsAndReleasesInvalidHandoffs(t *testing.T) {
	listener, file := handoffTCPFile(t, "tcp4", "127.0.0.1:0")
	addr := listener.Addr().String()
	ap := netip.MustParseAddrPort(addr)
	wrongPort := ap.Port() + 1
	if wrongPort == 0 {
		wrongPort = ap.Port() - 1
	}
	wildcardListener, wildcard := handoffTCPFile(t, "tcp4", "0.0.0.0:0")
	wildcardPort := wildcardListener.Addr().(*net.TCPAddr).AddrPort().Port()

	regular, err := os.CreateTemp(t.TempDir(), "not-a-socket")
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	udpFile, err := udp.File()
	if err != nil {
		t.Fatal(err)
	}
	defer udpFile.Close()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	bound := os.NewFile(uintptr(fd), "bound non-listening TCP socket")
	defer bound.Close()
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, addr, wantErr string
		file                *os.File
		env                 []string
	}{
		{name: "missing descriptor", addr: addr, wantErr: "FD 3"},
		{name: "regular file", addr: addr, file: regular, wantErr: "socket protocol"},
		{name: "UDP", addr: addr, file: udpFile, wantErr: "not a TCP socket"},
		{name: "not listening", addr: addr, file: bound, wantErr: "not listening"},
		{name: "missing explicit address", file: file, wantErr: "explicit loopback IP"},
		{name: "zero port", addr: "127.0.0.1:0", file: file, wantErr: "non-zero port"},
		{name: "hostname", addr: strings.Replace(addr, "127.0.0.1", "localhost", 1), file: file, wantErr: "explicit loopback IP"},
		{name: "different port", addr: netip.AddrPortFrom(ap.Addr(), wrongPort).String(), file: file, wantErr: "does not match"},
		{name: "different address", addr: strings.Replace(addr, "127.0.0.1", "127.0.0.2", 1), file: file, wantErr: "does not match"},
		{name: "wildcard socket", addr: netip.AddrPortFrom(ap.Addr(), wildcardPort).String(), file: wildcard, wantErr: "does not match"},
		{name: "private configuration", addr: addr, file: file, wantErr: "cannot be used with CPAMP_PRIVATE_CONFIG_AUTHORITY", env: []string{"CPAMP_PRIVATE_CONFIG_AUTHORITY=1"}},
		{name: "configuration error", addr: addr, file: file, wantErr: "CPAMP_RUNTIME_IDENTITY is required", env: []string{"CPAMP_RUNTIME_IDENTITY="}},
		{name: "handler setup error", addr: addr, file: file, wantErr: "must be 127.0.0.1, ::1, or localhost", env: []string{"CPAMP_RUNTIME_CPA_ADDR=127.0.0.2:8317", "CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK=1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := handoffTestCommand(t, "reject", tc.addr, tc.file, tc.env...)
			cmd.Env = append(cmd.Env, "CPAMP_TEST_HANDOFF_ERROR="+tc.wantErr)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("rejection subprocess: %v\n%s", err, output)
			}
		})
	}
}

const handoffTestMode = "CPAMP_TEST_HANDOFF_MODE"
const handoffTestFDPath = "/proc/self/fd/3"

func TestRuntimeListenerSubprocess(t *testing.T) {
	switch os.Getenv(handoffTestMode) {
	case "serve":
		if err := runSupervisor(); err != nil {
			t.Fatal(err)
		}
	case "adopt":
		target, err := os.Readlink(handoffTestFDPath)
		if err != nil {
			t.Fatal(err)
		}
		listener, err := runtimeListenerFromEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if got, _ := os.Readlink(handoffTestFDPath); got == target {
			t.Fatal("original inherited descriptor is still open")
		}
		if _, found := os.LookupEnv(runtimeListenFDEnv); found {
			t.Fatal("listener marker was not consumed")
		}
		cmd := handoffTestCommand(t, "check-exec", "", nil, "CPAMP_TEST_HANDOFF_TARGET="+target)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("exec inheritance subprocess: %v\n%s", err, output)
		}
	case "reject":
		var target string
		if os.Getenv("CPAMP_TEST_HANDOFF_HAS_FILE") == "1" {
			var err error
			target, err = os.Readlink(handoffTestFDPath)
			if err != nil {
				t.Fatal(err)
			}
		}
		want := os.Getenv("CPAMP_TEST_HANDOFF_ERROR")
		if err := runSupervisor(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("runSupervisor() error = %v, want %q", err, want)
		}
		if target != "" {
			assertNoHandoffFD(t, target)
		}
	case "check-exec":
		if _, found := os.LookupEnv(runtimeListenFDEnv); found {
			t.Fatal("listener marker leaked across exec")
		}
		assertNoHandoffFD(t, os.Getenv("CPAMP_TEST_HANDOFF_TARGET"))
	}
}

func assertNoHandoffFD(t *testing.T, target string) {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		path := filepath.Join("/proc/self/fd", entry.Name())
		got, err := os.Readlink(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if got == target {
			t.Fatalf("%s still points to handed-off object %s", path, target)
		}
	}
}

func handoffTCPFile(t *testing.T, network, addr string) (*net.TCPListener, *os.File) {
	t.Helper()
	// Match the launcher's IPPROTO_TCP handoff even on MPTCP-capable kernels.
	var lc net.ListenConfig
	lc.SetMultipathTCP(false)
	ln, err := lc.Listen(t.Context(), network, addr)
	if network == "tcp6" && (errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EADDRNOTAVAIL) || errors.Is(err, unix.EPROTONOSUPPORT)) {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	listener := ln.(*net.TCPListener)
	t.Cleanup(func() { _ = listener.Close() })
	file, err := listener.File()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return listener, file
}

func handoffTestCommand(t *testing.T, mode, addr string, file *os.File, env ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRuntimeListenerSubprocess$")
	cmd.Env = append(os.Environ(), handoffTestMode+"="+mode)
	if mode != "check-exec" {
		cmd.Env = []string{
			handoffTestMode + "=" + mode,
			runtimeListenFDEnv + "=3",
			"CPAMP_RUNTIME_ADDR=" + addr,
			"CPAMP_RUNTIME_IDENTITY=handoff-test",
			"CPAMP_RUNTIME_TOKEN=runtime-token",
		}
	}
	if file != nil {
		cmd.ExtraFiles = []*os.File{file}
		cmd.Env = append(cmd.Env, "CPAMP_TEST_HANDOFF_HAS_FILE=1")
	}
	cmd.Env = append(cmd.Env, env...)
	return cmd
}
