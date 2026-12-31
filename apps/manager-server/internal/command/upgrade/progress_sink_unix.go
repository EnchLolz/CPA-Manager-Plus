//go:build unix

package upgrade

import (
	"errors"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

var ignoreSIGPIPEOnce sync.Once

// prepareProgressSink ensures writing observational progress to a broken
// stderr pipe (for example when an SSH session disconnects mid-migration)
// returns EPIPE instead of triggering Go's default SIGPIPE process termination
// on fd 2.
func prepareProgressSink(w io.Writer) {
	if _, ok := w.(*os.File); ok {
		ignoreSIGPIPEOnce.Do(func() {
			signal.Ignore(syscall.SIGPIPE)
		})
	}
}

// progressSinkWritable performs a non-mutating poll(POLLOUT, timeout=0) check
// on *os.File sinks via SyscallConn (preserving Go's netpoller state, blocking
// flags, and deadlines on the shared stderr descriptor). When a pipe buffer is
// full or its reader is gone (POLLHUP/POLLERR), returning false lets
// best-effort observational progress skip the write instead of blocking while
// database fences are held.
func progressSinkWritable(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return true
	}
	rawConn, err := f.SyscallConn()
	if err != nil {
		return false
	}
	writable := false
	controlErr := rawConn.Control(func(fd uintptr) {
		fds := []unix.PollFd{{
			Fd:     int32(fd),
			Events: unix.POLLOUT,
		}}
		for {
			n, pollErr := unix.Poll(fds, 0)
			if errors.Is(pollErr, syscall.EINTR) {
				continue
			}
			if pollErr != nil || n <= 0 {
				writable = false
				return
			}
			revents := fds[0].Revents
			writable = (revents&unix.POLLOUT) != 0 && (revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL)) == 0
			return
		}
	})
	return controlErr == nil && writable
}
