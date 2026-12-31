//go:build windows

package security

import "os"

// openDataKeyNoFollow opens the existing data key for reading. Windows has no
// O_NOFOLLOW; the lstat + SameFile identity check in readStoredDataKeyOnce is
// the symlink guard on this platform.
func openDataKeyNoFollow(keyPath string) (*os.File, error) {
	return os.OpenFile(keyPath, os.O_RDONLY, 0)
}

// createDataKeyExclusive creates a new data key file atomically, failing with
// an *PathError wrapping os.ErrExist when another process created it first.
func createDataKeyExclusive(keyPath string) (*os.File, error) {
	return os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// finishNewDataKeyFile writes the freshly generated key content, tightens
// permissions on the open descriptor and flushes it to disk before close.
func finishNewDataKeyFile(f *os.File, content []byte) error {
	if _, err := f.Write(content); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Chmod(0o600)
}
