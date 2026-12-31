//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// windowsFileLock holds an exclusive non-blocking LockFileEx handle.
type windowsFileLock struct {
	handle windows.Handle
	path   string
}

// acquireWindowsExclusiveLock opens or creates lockPath and acquires a non-blocking
// exclusive lock via LockFileEx. Returns an error if another process holds the lock.
func acquireWindowsExclusiveLock(lockPath string) (*windowsFileLock, error) {
	cleanPath := filepath.Clean(lockPath)
	if err := rejectReparsePointAncestors(cleanPath); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o700); err != nil {
		return nil, err
	}
	if err := rejectReparsePointAncestors(cleanPath); err != nil {
		return nil, err
	}
	ptr, err := windows.UTF16PtrFromString(cleanPath)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", cleanPath, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("inspect lock file %s: %w", cleanPath, err)
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("refusing reparse point or directory at lock file %s", cleanPath)
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(
		handle,
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ol,
	); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("lock %s is held by another process: %w", cleanPath, err)
	}
	return &windowsFileLock{handle: handle, path: cleanPath}, nil
}

func (l *windowsFileLock) Close() error {
	if l == nil || l.handle == 0 || l.handle == windows.InvalidHandle {
		return nil
	}
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(l.handle, 0, 1, 0, &ol)
	err := windows.CloseHandle(l.handle)
	l.handle = windows.InvalidHandle
	return err
}

// checkNativeUpgradeSwapLockWindows verifies no offline upgrade swap lock is active.
func checkNativeUpgradeSwapLockWindows(homeDir string) error {
	lockPath := filepath.Join(homeDir, ".upgrade.lock")
	if _, err := os.Lstat(lockPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lk, err := acquireWindowsExclusiveLock(lockPath)
	if err != nil {
		return fmt.Errorf("upgrade swap in progress (%s): %w", lockPath, err)
	}
	_ = lk.Close()
	return nil
}

// rejectReparsePoint fails closed if path exists and is a Windows reparse point
// (symlink, junction, or mount point). Missing paths return nil.
func rejectReparsePoint(path string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("stat attributes %s: %w", path, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("refusing reparse point %s", path)
	}
	return nil
}
