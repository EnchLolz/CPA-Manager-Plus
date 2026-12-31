package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"

	"golang.org/x/sys/unix"
)

const inheritedRuntimeListenerFD = 3

func adoptRuntimeListener(addr string, privateConfiguration bool) (listener net.Listener, err error) {
	const fd = inheritedRuntimeListenerFD
	flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
	if err != nil {
		return nil, fmt.Errorf("inspect inherited runtime listener FD %d: %w", fd, err)
	}
	if flags&unix.FD_CLOEXEC != 0 {
		// ExtraFiles clears CLOEXEC for the exec into this process. If the
		// descriptor is already marked, it may belong to the Go runtime.
		return nil, fmt.Errorf("runtime listener FD %d was not inherited", fd)
	}
	if _, err := unix.FcntlInt(fd, unix.F_SETFD, flags|unix.FD_CLOEXEC); err != nil {
		return nil, errors.Join(fmt.Errorf("set CLOEXEC on runtime listener FD %d: %w", fd, err), unix.Close(fd))
	}
	file := os.NewFile(fd, "inherited runtime listener")
	defer func() {
		// FileListener owns a separate descriptor. Close the ExtraFiles
		// descriptor even if validation or duplication fails.
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close inherited runtime listener: %w", closeErr))
			if listener != nil {
				err = errors.Join(err, listener.Close())
				listener = nil
			}
		}
	}()

	if privateConfiguration {
		return nil, errors.New(runtimeListenFDEnv + " cannot be used with CPAMP_PRIVATE_CONFIG_AUTHORITY")
	}
	want, err := netip.ParseAddrPort(addr)
	if err != nil || !want.Addr().IsLoopback() || want.Addr().Zone() != "" || want.Port() == 0 {
		return nil, errors.New("CPAMP_RUNTIME_ADDR must be an explicit loopback IP and non-zero port with " + runtimeListenFDEnv)
	}
	protocol, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil {
		return nil, fmt.Errorf("inspect inherited runtime listener socket protocol: %w", err)
	}
	if protocol != unix.IPPROTO_TCP {
		return nil, errors.New("inherited runtime listener is not a TCP socket")
	}
	accepting, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil {
		return nil, fmt.Errorf("inspect inherited runtime listener socket state: %w", err)
	}
	if accepting != 1 {
		return nil, errors.New("inherited runtime listener is not listening")
	}

	ln, err := net.FileListener(file)
	if err != nil {
		return nil, fmt.Errorf("adopt inherited runtime listener: %w", err)
	}
	tcp, ok := ln.(*net.TCPListener)
	if !ok {
		return nil, errors.Join(errors.New("inherited runtime listener is not a TCP listener"), ln.Close())
	}
	got := tcp.Addr().(*net.TCPAddr).AddrPort()
	if got.Addr().Zone() != "" || got.Addr().Unmap() != want.Addr().Unmap() || got.Port() != want.Port() {
		return nil, errors.Join(fmt.Errorf("inherited runtime listener address %s does not match CPAMP_RUNTIME_ADDR %s", got, want), ln.Close())
	}
	return tcp, nil
}
