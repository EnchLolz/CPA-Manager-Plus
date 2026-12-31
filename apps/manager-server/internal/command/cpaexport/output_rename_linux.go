//go:build linux

package cpaexport

import "golang.org/x/sys/unix"

func renameAtomicNoReplace(oldpath, newpath string) error {
	return unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
}
