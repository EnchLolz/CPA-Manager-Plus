//go:build !windows

package cpaexport

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func exportedFileSecurityLabel() string {
	return "mode 0600"
}

func createPrivateDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("set permissions on output parent directory %s: %w", path, err)
	}
	return nil
}

func openNewPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
}

func enforcePrivateFileMode(file *os.File) error {
	return file.Chmod(0o600)
}

func hasMultipleLinksFileInfo(info os.FileInfo) (bool, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, nil
	}
	return stat.Nlink > 1, nil
}

func hasMultipleLinksTarget(_ string, info os.FileInfo) (bool, error) {
	return hasMultipleLinksFileInfo(info)
}

// publishPrivateFileNoOverwrite atomically publishes tmpPath to targetPath
// without overwriting any existing file or following symlinks.
func publishPrivateFileNoOverwrite(tmpPath string, targetPath string, _ []byte) error {
	return publishPrivateFileAtomicNoOverwrite(tmpPath, targetPath, os.Link, renameAtomicNoReplace)
}

// publishPrivateFileAtomicNoOverwrite tries atomic link(2) first; only when the
// filesystem does not support hard links (EOPNOTSUPP/ENOSYS/EPERM) does it try
// an atomic kernel no-replace rename (RENAME_NOREPLACE / RENAME_EXCL). If
// neither atomic no-overwrite primitive is supported, it fails closed so no
// partial or empty final file can ever appear.
func publishPrivateFileAtomicNoOverwrite(
	tmpPath string,
	targetPath string,
	linkFn func(oldname, newname string) error,
	renameNoReplaceFn func(oldpath, newpath string) error,
) error {
	err := linkFn(tmpPath, targetPath)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) || errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("output file %s already exists; refusing to overwrite", targetPath)
	}
	if !isAtomicPublishUnsupportedErr(err) {
		return fmt.Errorf("publish export file %s: %w", targetPath, err)
	}

	renameErr := renameNoReplaceFn(tmpPath, targetPath)
	if renameErr == nil {
		return nil
	}
	if errors.Is(renameErr, os.ErrExist) || errors.Is(renameErr, unix.EEXIST) {
		return fmt.Errorf("output file %s already exists; refusing to overwrite", targetPath)
	}
	if isAtomicPublishUnsupportedErr(renameErr) {
		return fmt.Errorf("filesystem at %s does not support atomic non-overwriting file publication; choose a local private directory or use --stdout: %w", targetPath, renameErr)
	}
	return fmt.Errorf("publish export file %s: %w", targetPath, renameErr)
}

func isAtomicPublishUnsupportedErr(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.EPERM) ||
		errors.Is(err, unix.EINVAL)
}

func verifyPublishedPrivateFile(targetPath string) error {
	info, err := os.Lstat(targetPath)
	if err != nil {
		return fmt.Errorf("verify exported file %s: %w", targetPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("exported file %s is not a regular file", targetPath)
	}
	if multiple, linkErr := hasMultipleLinksFileInfo(info); linkErr == nil && multiple {
		return fmt.Errorf("exported file %s unexpectedly has multiple hard links", targetPath)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("exported file %s has mode %04o, want 0600", targetPath, perm)
	}
	return nil
}

func syncParentDirBestEffort(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
