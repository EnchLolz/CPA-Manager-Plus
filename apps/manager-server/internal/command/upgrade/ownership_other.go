//go:build !linux

package upgrade

// preserveTargetOwnershipOnExit is a no-op outside Linux, where cross-UID
// container root/non-root target sidecar ownership drift does not apply.
func preserveTargetOwnershipOnExit(string) (func() error, error) {
	return func() error { return nil }, nil
}

// ownershipGuardAcquired is the platform-independent entry point the
// subcommands call after they resolved their target and took its lock.
func ownershipGuardAcquired(targetRoot string) (func() error, error) {
	return preserveTargetOwnershipOnExit(targetRoot)
}
