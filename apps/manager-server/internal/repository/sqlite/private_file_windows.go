//go:build windows

package sqlite

import (
	"os"

	"golang.org/x/sys/windows"
)

func openDatabaseFileNoFollow(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// databaseMemberPermissionsTight reports whether a database member is already
// writable, which is all Chmod(0o600) enforces on Windows: the POSIX mode bits
// do not exist there and Lstat reports a synthetic 0666 (or 0444 when the
// read-only attribute is set). An already writable member must skip the
// open/close, because a racing opener can transiently fail while SQLite deletes
// and recreates -wal/-shm sidecars it briefly opened. Symlinks and hard links
// are still refused unconditionally by InspectRegularSingleLink before this
// predicate is consulted.
func databaseMemberPermissionsTight(info os.FileInfo) bool {
	return info.Mode()&0o200 != 0
}
