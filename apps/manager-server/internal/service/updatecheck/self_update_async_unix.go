//go:build unix

package updatecheck

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func openRegularStateFileNoFollow(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("activation state %s is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("activation state %s changed during open", path)
	}
	if err := verifyOwnedAndSingleLink(finfo, path); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if finfo.Mode().Perm()&0o077 != 0 {
		_ = f.Close()
		return nil, nil, fmt.Errorf("activation state %s permissions %o are too permissive", path, finfo.Mode().Perm())
	}
	return f, finfo, nil
}

func verifyOwnedByCurrentUser(info os.FileInfo, path string) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return nil
	}
	euid := os.Geteuid()
	if int(st.Uid) != euid {
		return fmt.Errorf("activation state path %s is owned by uid %d, expected %d", path, st.Uid, euid)
	}
	return nil
}

func verifyOwnedAndSingleLink(info os.FileInfo, path string) error {
	if err := verifyOwnedByCurrentUser(info, path); err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if ok && st != nil && st.Nlink != 1 {
		return fmt.Errorf("activation state %s has link count %d, want 1", path, st.Nlink)
	}
	return nil
}

func verifyExistingPrivateDir(dir string, linfo os.FileInfo, tightenMode bool) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(linfo, finfo) || !finfo.IsDir() {
		return fmt.Errorf("activation state parent %s changed during verification", dir)
	}
	if err := verifyOwnedByCurrentUser(finfo, dir); err != nil {
		return err
	}
	if finfo.Mode().Perm()&0o077 != 0 {
		if !tightenMode {
			return fmt.Errorf("activation state parent %s permissions %o are too permissive", dir, finfo.Mode().Perm())
		}
		if err := f.Chmod(0o700); err != nil {
			return fmt.Errorf("tighten activation state parent %s permissions: %w", dir, err)
		}
	}
	return nil
}

func syncActivationStateDir(dir string) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) {
		return syncErr
	}
	return closeErr
}
