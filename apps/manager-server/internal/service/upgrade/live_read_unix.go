//go:build unix

package upgrade

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

type liveReadFileIdentity struct {
	dev uint64
	ino uint64
}

type liveReadIdentity struct {
	main liveReadFileIdentity
	wal  liveReadFileIdentity
	shm  liveReadFileIdentity
}

func liveReadEligiblePlatform(
	databasePath string,
	mainInfo, walInfo, shmInfo os.FileInfo,
	noCreateEnforced bool,
) (liveReadIdentity, bool) {
	rawEUID := liveReadEUID()
	if rawEUID < 0 {
		return liveReadIdentity{}, false
	}
	euid := uint32(rawEUID)

	mainStat, ok := mainInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return liveReadIdentity{}, false
	}
	walStat, ok := walInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return liveReadIdentity{}, false
	}
	shmStat, ok := shmInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return liveReadIdentity{}, false
	}
	if mainStat.Uid != walStat.Uid || walStat.Uid != shmStat.Uid {
		return liveReadIdentity{}, false
	}
	if mainStat.Uid != euid && !(euid == 0 && noCreateEnforced) {
		return liveReadIdentity{}, false
	}
	if mainInfo.Mode().Perm()&0o200 == 0 || shmInfo.Mode().Perm()&0o200 == 0 {
		return liveReadIdentity{}, false
	}
	dirInfo, err := os.Stat(filepath.Dir(databasePath))
	if err != nil || !dirInfo.IsDir() {
		return liveReadIdentity{}, false
	}
	dirPerm := dirInfo.Mode().Perm()
	if dirPerm&0o222 == 0 {
		return liveReadIdentity{}, false
	}
	dirStat, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return liveReadIdentity{}, false
	}
	if euid != 0 {
		if dirStat.Uid == euid {
			if dirPerm&0o200 == 0 {
				return liveReadIdentity{}, false
			}
		} else if processHasGID(dirStat.Gid) {
			if dirPerm&0o020 == 0 {
				return liveReadIdentity{}, false
			}
		} else if dirPerm&0o002 == 0 {
			return liveReadIdentity{}, false
		}
	}

	shmPath := databasePath + "-shm"
	// Never pass O_CREAT: verify the existing WAL index can be opened read-write
	// without following symlinks and without creating files in the source directory.
	fd, err := unix.Open(shmPath, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return liveReadIdentity{}, false
	}
	defer func() { _ = unix.Close(fd) }()

	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		return liveReadIdentity{}, false
	}
	if opened.Mode&unix.S_IFMT != unix.S_IFREG || uint64(opened.Nlink) != 1 {
		return liveReadIdentity{}, false
	}
	if uint64(opened.Dev) != uint64(shmStat.Dev) || uint64(opened.Ino) != uint64(shmStat.Ino) {
		return liveReadIdentity{}, false
	}
	if opened.Uid != mainStat.Uid || opened.Mode&0o200 == 0 {
		return liveReadIdentity{}, false
	}
	return liveReadIdentity{
		main: liveReadFileIdentity{dev: uint64(mainStat.Dev), ino: uint64(mainStat.Ino)},
		wal:  liveReadFileIdentity{dev: uint64(walStat.Dev), ino: uint64(walStat.Ino)},
		shm:  liveReadFileIdentity{dev: uint64(shmStat.Dev), ino: uint64(shmStat.Ino)},
	}, true
}

func liveReadIdentityMatches(databasePath string, expected liveReadIdentity) bool {
	check := func(path string, want liveReadFileIdentity) bool {
		info, err := inspectSnapshotSourceFile(path)
		if err != nil {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return false
		}
		return uint64(st.Dev) == want.dev && uint64(st.Ino) == want.ino
	}
	return check(databasePath, expected.main) &&
		check(databasePath+"-wal", expected.wal) &&
		check(databasePath+"-shm", expected.shm)
}

func processHasGID(gid uint32) bool {
	if egid := os.Getegid(); egid >= 0 && uint32(egid) == gid {
		return true
	}
	groups, err := os.Getgroups()
	if err != nil {
		return false
	}
	for _, g := range groups {
		if g >= 0 && uint32(g) == gid {
			return true
		}
	}
	return false
}
