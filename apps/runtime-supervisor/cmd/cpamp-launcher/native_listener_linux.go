//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func configureNativeListenerHandoff(cfg *SupervisorConfig, addr, token string) bool {
	cfg.SupervisorTCPAddr = addr
	cfg.nativeListener = &nativeRuntimeListenerConfig{
		bind: func(ctx context.Context) (*os.File, nativeListenerIdentity, error) {
			return bindNativeRuntimeListener(ctx, addr)
		},
		probe: func(ctx context.Context, svc *managedService) error {
			return probeNativeRuntimeListener(ctx, svc, addr, token, verifyNativeRuntimeListener)
		},
	}
	return true
}

func bindNativeRuntimeListener(ctx context.Context, addr string) (*os.File, nativeListenerIdentity, error) {
	var id nativeListenerIdentity
	target, err := netip.ParseAddrPort(addr)
	if err != nil || target.Port() == 0 || !target.Addr().IsLoopback() || target.Addr().Zone() != "" {
		return nil, id, errors.New("native runtime listener requires a literal loopback address and nonzero port")
	}
	target = netip.AddrPortFrom(target.Addr().Unmap(), target.Port())
	if err := ctx.Err(); err != nil {
		return nil, id, err
	}
	lc := net.ListenConfig{}
	// The child's FD contract is plain IPPROTO_TCP, not an MPTCP socket.
	lc.SetMultipathTCP(false)
	ln, err := lc.Listen(ctx, nativeListenerNetwork(target.Addr()), target.String())
	if err != nil {
		return nil, id, fmt.Errorf("bind native runtime listener: %w", err)
	}
	defer ln.Close()
	tcp := ln.(*net.TCPListener)
	bound := tcp.Addr().(*net.TCPAddr).AddrPort()
	if netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port()) != target {
		return nil, id, errors.New("native runtime listener bound an unexpected address")
	}
	file, err := tcp.File()
	if err != nil {
		return nil, id, fmt.Errorf("duplicate native runtime listener: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		_ = file.Close()
		return nil, id, fmt.Errorf("stat native runtime listener: %w", err)
	}
	if st.Ino == 0 || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		_ = file.Close()
		return nil, id, errors.New("native runtime listener has invalid socket metadata")
	}
	if err := ctx.Err(); err != nil {
		_ = file.Close()
		return nil, id, err
	}
	return file, nativeListenerIdentity{addr: target, inode: st.Ino, uid: st.Uid}, nil
}

func nativeListenerNetwork(addr netip.Addr) string {
	if addr.Is4() {
		return "tcp4"
	}
	return "tcp6"
}

func (s *managedService) nativeListenerGeneration(ctx context.Context) *runningChild {
	// Restart holds mu through bind and exec. The probe cannot outlive its
	// budget waiting for a new child to become visible.
	if !s.mu.TryLock() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for !s.mu.TryLock() {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
		}
	}
	defer s.mu.Unlock()
	child := s.current
	if s.stopped || child == nil || child.generation != s.starts || s.reapedCount >= s.starts || child.nativeListener.inode == 0 {
		return nil
	}
	select {
	case <-child.exitCh:
		return nil
	default:
	}
	if child.pid <= 0 || unix.Kill(child.pid, 0) != nil {
		return nil
	}
	return child
}

// Each sample dials once. Both checks are taken in the Launcher's network
// namespace. Together with the per-generation handoff (and no onward FD
// transfer) they identify the expected listener, not an atomic mapping from
// the accepted connection to a kernel PID/FD pair.
func probeNativeRuntimeListener(ctx context.Context, svc *managedService, addr, token string, verify func(context.Context, nativeListenerIdentity) error) error {
	const path = runtimeHandshakeProbePath
	if err := nativeProbeContextErr(ctx); err != nil {
		return err
	}
	target, err := netip.ParseAddrPort(addr)
	if err != nil || !target.Addr().IsLoopback() || target.Addr().Zone() != "" || target.Port() == 0 || strings.TrimSpace(token) == "" {
		return &probeError{Category: "http_transport", Path: path}
	}
	target = netip.AddrPortFrom(target.Addr().Unmap(), target.Port())
	child := svc.nativeListenerGeneration(ctx)
	generationErr := func() error {
		if err := nativeProbeContextErr(ctx); err != nil {
			return err
		}
		return &probeError{Category: "proc_generation_changed"}
	}
	if child == nil || child.nativeListener.addr != target {
		return generationErr()
	}
	dialer := net.Dialer{}
	dialer.SetMultipathTCP(false)
	conn, err := dialer.DialContext(ctx, nativeListenerNetwork(target.Addr()), target.String())
	if err != nil {
		if isProbeTimeout(nativeProbeContextErr(ctx)) {
			return &probeError{Category: "tcp_timeout"}
		}
		return tcpProbeDialError(err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return httpProbeRequestError(path, err)
		}
	}
	handshakeIOError := func(err error) error {
		// Cancellation can close conn before its poll deadline fires. Use the
		// attempt context to preserve local timeout classification in that race.
		if ctxErr := nativeProbeContextErr(ctx); ctxErr != nil {
			err = ctxErr
		}
		return httpProbeRequestError(path, err)
	}

	check := func() error {
		if err := nativeProbeContextErr(ctx); err != nil {
			return err
		}
		if svc.nativeListenerGeneration(ctx) != child {
			return generationErr()
		}
		if err := verify(ctx, child.nativeListener); err != nil {
			return err
		}
		if svc.nativeListenerGeneration(ctx) != child {
			return generationErr()
		}
		return nativeProbeContextErr(ctx)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target.String()+path, nil)
	if err != nil {
		return httpProbeRequestError(path, err)
	}
	req.Close = true
	if err := check(); err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if err := req.Write(conn); err != nil {
		return handshakeIOError(err)
	}
	// Read only the response headers; the body is not part of this check.
	// Limit the bytes that can be read even if the peer floods headers.
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 64<<10)), req)
	if err != nil {
		return handshakeIOError(err)
	}
	// Request.Close makes this a one-exchange connection. Close the socket
	// before disposing of the body so Body.Close cannot wait to drain it.
	defer func() {
		_ = conn.Close()
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return httpProbeStatusError(path, resp.StatusCode)
	}
	return check()
}

func nativeProbeContextErr(ctx context.Context) error {
	switch ctx.Err() {
	case context.Canceled:
		return &probeError{Category: "proc_canceled"}
	case context.DeadlineExceeded:
		return &probeError{Category: "proc_timeout"}
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return &probeError{Category: "proc_timeout"}
	}
	return nil
}

func verifyNativeRuntimeListener(ctx context.Context, id nativeListenerIdentity) error {
	return verifyNativeListenerTables(ctx, id, "/proc/net", func(path string) (io.ReadCloser, error) {
		return os.Open(path)
	}, nativeTCPFamilyUnavailable)
}

// ENOENT alone is not enough: a mounted or restricted procfs can also lack a
// table. Only kernel-level unavailability of the corresponding TCP family can
// explain a missing table. Permission errors and all other failures stay hard.
func nativeTCPFamilyUnavailable(family int) bool {
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
	if err == nil {
		_ = unix.Close(fd)
		return false
	}
	return errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT)
}

func verifyNativeListenerTables(ctx context.Context, id nativeListenerIdentity, dir string, openTable func(string) (io.ReadCloser, error), familyUnavailable func(int) bool) error {
	var found bool
	for _, table := range [...]struct {
		name   string
		family int
	}{
		{"tcp", unix.AF_INET}, {"tcp6", unix.AF_INET6},
	} {
		if err := nativeProbeContextErr(ctx); err != nil {
			return err
		}
		isIPv6 := table.family == unix.AF_INET6
		file, err := openTable(filepath.Join(dir, table.name))
		if err != nil {
			if err := nativeProbeContextErr(ctx); err != nil {
				return err
			}
			if isIPv6 != id.addr.Addr().Is6() && errors.Is(err, os.ErrNotExist) && familyUnavailable(table.family) {
				continue
			}
			return &probeError{Category: "proc_tables_unreadable"}
		}
		err = scanNativeListenerTable(ctx, file, isIPv6, id, &found)
		_ = file.Close()
		if err != nil {
			return err
		}
	}
	if err := nativeProbeContextErr(ctx); err != nil {
		return err
	}
	if !found {
		return &probeError{Category: "proc_listen_missing"}
	}
	return nil
}

// procfs seq-file reads are synchronous; check the shared attempt budget at
// both sides of table I/O and on each row rather than granting a fresh timeout.
func scanNativeListenerTable(ctx context.Context, file io.Reader, isIPv6 bool, id nativeListenerIdentity, found *bool) error {
	scan := bufio.NewScanner(file)
	if !scan.Scan() {
		if err := nativeProbeContextErr(ctx); err != nil {
			return err
		}
		if scan.Err() != nil {
			return &probeError{Category: "proc_tables_unreadable"}
		}
		return &probeError{Category: "proc_parse_error"}
	}
	header := strings.Fields(scan.Text())
	if len(header) < 12 || header[0] != "sl" || header[1] != "local_address" || header[3] != "st" || header[9] != "uid" || header[11] != "inode" {
		return &probeError{Category: "proc_parse_error"}
	}
	for scan.Scan() {
		if err := nativeProbeContextErr(ctx); err != nil {
			return err
		}
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 4 || len(fields[3]) != 2 {
			return &probeError{Category: "proc_parse_error"}
		}
		state, err := strconv.ParseUint(fields[3], 16, 8)
		if err != nil {
			return &probeError{Category: "proc_parse_error"}
		}
		if state != 0x0A { // TCP_LISTEN
			continue
		}
		if len(fields) < 10 {
			return &probeError{Category: "proc_parse_error"}
		}
		hexIP, hexPort, ok := strings.Cut(fields[1], ":")
		port, portErr := strconv.ParseUint(hexPort, 16, 16)
		ip, ipOK := parseProcNetHexIP(hexIP, isIPv6)
		if !ok || len(hexPort) != 4 || portErr != nil || !ipOK {
			return &probeError{Category: "proc_parse_error"}
		}
		if uint16(port) != id.addr.Port() || !procListenIPMatchesTarget(ip, id.addr.Addr()) {
			continue
		}
		uid, uidErr := strconv.ParseUint(fields[7], 10, 32)
		inode, inodeErr := strconv.ParseUint(fields[9], 10, 64)
		if uidErr != nil || inodeErr != nil {
			return &probeError{Category: "proc_parse_error"}
		}
		if *found || ip != id.addr.Addr() || inode == 0 || inode != id.inode || uint32(uid) != id.uid {
			return &probeError{Category: "proc_foreign_listener"}
		}
		*found = true
	}
	if err := nativeProbeContextErr(ctx); err != nil {
		return err
	}
	if scan.Err() != nil {
		return &probeError{Category: "proc_tables_unreadable"}
	}
	return nil
}

func parseProcNetHexIP(hexIP string, isIPv6 bool) (netip.Addr, bool) {
	if !isIPv6 {
		if len(hexIP) != 8 {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(hexIP, 16, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(v))
		return netip.AddrFrom4(b), true
	}
	if len(hexIP) != 32 {
		return netip.Addr{}, false
	}
	var b [16]byte
	for i := range 4 {
		v, err := strconv.ParseUint(hexIP[i*8:(i+1)*8], 16, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		binary.NativeEndian.PutUint32(b[i*4:(i+1)*4], uint32(v))
	}
	return netip.AddrFrom16(b), true
}

func procListenIPMatchesTarget(listenIP, targetIP netip.Addr) bool {
	targetIP = targetIP.Unmap()
	if listenIP.Is6() && listenIP.IsUnspecified() {
		return true // May be dual-stack; procfs does not expose IPV6_V6ONLY.
	}
	listenIP = listenIP.Unmap()
	return listenIP == targetIP || (listenIP.Is4() && listenIP.IsUnspecified() && targetIP.Is4())
}
