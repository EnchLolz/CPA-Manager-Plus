//go:build unix && !linux && !darwin

package backfillreader

import "net"

// evaluateUnixPeer fails closed on Unix targets without a verified kernel
// peer-credential lookup implementation.
func evaluateUnixPeer(_ *net.UnixConn, _ ManagerIdentity) bool {
	return false
}
