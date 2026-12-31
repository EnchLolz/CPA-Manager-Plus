//go:build unix

package worker

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

type sourceFileIdentity struct {
	dev       uint64
	ino       uint64
	size      int64
	mtimeNano int64
}

func openVerifiedRegularReadOnly(path string) (*os.File, sourceFileIdentity, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, sourceFileIdentity{}, fmt.Errorf("%w: source path must not be a symlink", ErrBackfillSourceUnavailable)
		}
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: open source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = unix.Close(fd)
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: wrap source file descriptor", ErrBackfillSourceUnavailable)
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: stat source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: source path is not a regular file", ErrBackfillSourceUnavailable)
	}
	_ = unix.SetNonblock(fd, false)
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		_ = file.Close()
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: inspect source file metadata", ErrBackfillSourceUnavailable)
	}
	return file, sourceFileIdentity{
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		size:      info.Size(),
		mtimeNano: info.ModTime().UnixNano(),
	}, nil
}

func recheckVerifiedRegularFile(path string, expected sourceFileIdentity) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: stat source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: source path is no longer a regular file", ErrBackfillSourceChanged)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: inspect source file metadata", ErrBackfillSourceUnavailable)
	}
	current := sourceFileIdentity{
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		size:      info.Size(),
		mtimeNano: info.ModTime().UnixNano(),
	}
	if !sourceIdentitiesEqual(current, expected) {
		return fmt.Errorf("%w: source file metadata changed during read", ErrBackfillSourceChanged)
	}
	return nil
}

func sourceIdentitiesEqual(a, b sourceFileIdentity) bool {
	return a.dev == b.dev &&
		a.ino == b.ino &&
		a.size == b.size &&
		a.mtimeNano == b.mtimeNano
}
