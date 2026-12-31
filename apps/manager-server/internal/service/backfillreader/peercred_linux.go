//go:build linux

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
		peer    *unix.Ucred
		credErr error
	)
	if err := raw.Control(func(fd uintptr) {
		peer, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || credErr != nil || peer == nil {
		return false
	}
	return peerMatchesPolicy(peer.Pid, peer.Uid, peer.Gid, identity)
}
