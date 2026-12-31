//go:build !windows

package security

import (
	"os"
	"syscall"
)

// openDataKeyNoFollow opens the existing data key for reading without
// following a symlink at the final path component. O_NOFOLLOW makes the open
// itself fail closed if the path is swapped to a link after the caller's lstat.
func openDataKeyNoFollow(keyPath string) (*os.File, error) {
	return os.OpenFile(keyPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// createDataKeyExclusive creates a new data key file atomically, failing with
// an *PathError wrapping os.ErrExist when another process created it first.
// O_NOFOLLOW refuses a symlink placed at the final path component.
func createDataKeyExclusive(keyPath string) (*os.File, error) {
	return os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}

// finishNewDataKeyFile writes the freshly generated key content, tightens
// permissions on the open descriptor and flushes it to disk before close.
func finishNewDataKeyFile(f *os.File, content []byte) error {
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		return err
	}
	return f.Sync()
}
