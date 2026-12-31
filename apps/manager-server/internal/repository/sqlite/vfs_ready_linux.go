//go:build linux

package sqlite

import "fmt"

// Refuse startup if the existing-file O_CREAT fix could not be installed. The
// official unix VFS and its locking/sidecar behavior otherwise stay unchanged.
func platformVFSReady() error {
	installProtectedRegularSafeOpen()
	if vfsOpenHookErr != nil {
		return fmt.Errorf("SQLite protected-regular open safety is unavailable: %w", vfsOpenHookErr)
	}
	return nil
}
