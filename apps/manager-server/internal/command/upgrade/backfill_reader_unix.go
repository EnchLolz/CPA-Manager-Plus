//go:build unix

package upgrade

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// canDirectOpenTargetWAL reports whether the current process matches the
// database file owner and has write permission on the parent directory, so an
// in-place read-only WAL open cannot create sidecars owned by another UID and
// avoids copying a multi-GiB WAL database during boot.
func canDirectOpenTargetWAL(absPath string) bool {
	dbInfo, err := os.Lstat(absPath)
	if err != nil || dbInfo.Mode()&os.ModeSymlink != 0 || !dbInfo.Mode().IsRegular() || dbInfo.Size() == 0 {
		return false
	}
	euid := uint32(os.Geteuid())
	dbStat, ok := dbInfo.Sys().(*syscall.Stat_t)
	if !ok || dbStat.Uid != euid {
		return false
	}

	// Rollback journals cannot be recovered under mode=ro; let the private
	// snapshot path handle them.
	if journalInfo, err := os.Lstat(absPath + "-journal"); err == nil {
		if journalInfo.Mode()&os.ModeSymlink != 0 || !journalInfo.Mode().IsRegular() || journalInfo.Size() > 0 {
			return false
		}
	} else if !os.IsNotExist(err) {
		return false
	}

	if walInfo, err := os.Lstat(absPath + "-wal"); err == nil {
		if walInfo.Mode()&os.ModeSymlink != 0 || !walInfo.Mode().IsRegular() {
			return false
		}
		walStat, ok := walInfo.Sys().(*syscall.Stat_t)
		if !ok || walStat.Uid != euid {
			return false
		}
	} else if !os.IsNotExist(err) {
		return false
	}

	parentDir := filepath.Dir(absPath)
	dirInfo, err := os.Stat(parentDir)
	if err != nil || !dirInfo.IsDir() {
		return false
	}
	if euid == 0 {
		// Root bypasses unix.Access(W_OK) on 0555 directories; require explicit
		// owner-write permission so read-only directories still use a private snapshot.
		return dirInfo.Mode().Perm()&0o200 != 0
	}
	return unix.Access(parentDir, unix.W_OK) == nil
}
