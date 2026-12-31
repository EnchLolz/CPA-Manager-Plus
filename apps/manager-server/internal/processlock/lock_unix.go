//go:build !windows

package processlock

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openLockFile(path string, flags int) (*os.File, error) {
	return os.OpenFile(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
}

func tightenLockFile(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0o600 {
		return nil
	}
	return file.Chmod(0o600)
}

func isSymlinkLoopError(err error) bool {
	return errors.Is(err, unix.ELOOP)
}

func isNonRegularOpenError(err error) bool {
	return errors.Is(err, unix.EISDIR) || errors.Is(err, unix.ENXIO)
}

func isNonRegularPathOnOpenError(path string, err error) bool {
	if !errors.Is(err, unix.EOPNOTSUPP) {
		return false
	}
	info, statErr := os.Lstat(path)
	return statErr == nil && !info.Mode().IsRegular()
}

func isReadOnlyFSError(err error) bool {
	return errors.Is(err, unix.EROFS)
}

func isPermissionDeniedError(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM)
}

func isUnsupportedLockError(err error) bool {
	return errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOLCK)
}

func lockFile(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return ErrLocked
	}
	return err
}

// lockFileShared holds a shared, non-blocking lock for as long as the descriptor
// stays open. It excludes every exclusive holder and admits other readers, so
// concurrent read-only observations of one stopped source share the fence
// instead of refusing each other.
func lockFileShared(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return ErrLocked
	}
	return err
}

// probeLockFile takes a shared, non-blocking lock. It conflicts with a live
// exclusive holder without excluding another reader, so an observer can name a
// busy source and let it go immediately.
func probeLockFile(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return ErrLocked
	}
	return err
}

func unlockFile(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}

func hasMultipleLinks(file *os.File) (bool, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return false, err
	}
	return stat.Nlink > 1, nil
}

func hasMultipleLinksPath(path string) (bool, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return false, err
	}
	return stat.Nlink > 1, nil
}
