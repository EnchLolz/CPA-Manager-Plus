//go:build !windows

package sqlite

import (
	"os"

	"golang.org/x/sys/unix"
)

func openDatabaseFileNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}

// databaseMemberPermissionsTight reports whether a database member already
// carries the private mode tightenPrivateDatabaseMember enforces. On Unix that
// is exactly 0600 (with no special bits). Closing a redundant descriptor would
// drop POSIX fcntl locks held by active SQLite connections, so an already
// private file must skip the open/close entirely.
func databaseMemberPermissionsTight(info os.FileInfo) bool {
	return info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0o600
}
