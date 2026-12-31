//go:build !unix

package worker

import (
	"fmt"
	"os"
)

type sourceFileIdentity struct {
	info      os.FileInfo
	size      int64
	mtimeNano int64
}

func openVerifiedRegularReadOnly(path string) (*os.File, sourceFileIdentity, error) {
	lstatInfo, err := os.Lstat(path)
	if err != nil {
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: stat source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 || !lstatInfo.Mode().IsRegular() {
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: source path is not a regular file", ErrBackfillSourceUnavailable)
	}

	file, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: open source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	fstatInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: stat open source database: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	if !fstatInfo.Mode().IsRegular() || !os.SameFile(lstatInfo, fstatInfo) {
		_ = file.Close()
		return nil, sourceFileIdentity{}, fmt.Errorf("%w: source path is not a regular file", ErrBackfillSourceChanged)
	}
	return file, sourceFileIdentity{
		info:      fstatInfo,
		size:      fstatInfo.Size(),
		mtimeNano: fstatInfo.ModTime().UnixNano(),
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
	current := sourceFileIdentity{
		info:      info,
		size:      info.Size(),
		mtimeNano: info.ModTime().UnixNano(),
	}
	if !sourceIdentitiesEqual(current, expected) {
		return fmt.Errorf("%w: source file metadata changed during read", ErrBackfillSourceChanged)
	}
	return nil
}

func sourceIdentitiesEqual(a, b sourceFileIdentity) bool {
	if a.info == nil || b.info == nil {
		return false
	}
	return os.SameFile(a.info, b.info) &&
		a.size == b.size &&
		a.mtimeNano == b.mtimeNano
}
