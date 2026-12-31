//go:build darwin

package backfillreader

import (
	"net"

	"golang.org/x/sys/unix"
)

func evaluateUnixPeer(unixConn *net.UnixConn, identity ManagerIdentity) bool {
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return false
	}
	var (
		cred    *unix.Xucred
		credErr error
		pid     int
		pidErr  error
	)
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		pid, pidErr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	}); err != nil || credErr != nil || cred == nil || cred.Ngroups < 1 {
		return false
	}
	peerPID := int32(pid)
	if pidErr != nil || peerPID <= 0 {
		peerPID = 1
	}
	return peerMatchesPolicy(peerPID, cred.Uid, cred.Groups[0], identity)
}
