//go:build unix

package plugindir

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// DestinationUsesGatewayPluginDir safely inspects <destinationRoot>/config.yaml
// (refusing symlinks, group/world-writable directories/files, and unexpected
// owners) and reports whether its effective plugins.dir already equals
// <gatewayDir>/plugins (derived from filepath.Dir(gatewayAuth)). Missing
// destination or config.yaml returns (false, nil).
func DestinationUsesGatewayPluginDir(destinationRoot, gatewayAuth string) (bool, error) {
	cleanDest := filepath.Clean(destinationRoot)
	cleanAuth := filepath.Clean(gatewayAuth)
	if cleanDest == "" || cleanDest == "." || cleanAuth == "" || cleanAuth == "." {
		return false, nil
	}
	targetDir := filepath.Join(filepath.Dir(cleanAuth), "plugins")
	if targetDir == "" {
		return false, nil
	}

	rootFD, err := unix.Open(cleanDest, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return false, ErrUnavailable
	}
	defer unix.Close(rootFD)

	var rootSt unix.Stat_t
	if err := unix.Fstat(rootFD, &rootSt); err != nil {
		return false, ErrUnavailable
	}
	if rootSt.Mode&unix.S_IFMT != unix.S_IFDIR || rootSt.Uid != uint32(os.Geteuid()) || rootSt.Mode&0o022 != 0 {
		return false, ErrUnavailable
	}

	rawConfig, _, err := readTrustedDestinationConfigAnyChildOwner(rootFD, uint64(rootSt.Dev))
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return false, err
	}

	dir, found, err := EffectiveConfigPluginDir(rawConfig)
	if err != nil {
		return false, err
	}
	return found && dir == targetDir, nil
}

func readTrustedDestinationConfigAnyChildOwner(rootFD int, rootDev uint64) ([]byte, unix.Stat_t, error) {
	// Launcher runs as root (Docker) or the current user (Native); destination/config.yaml
	// is owned by CPA child UID (e.g. 10001) or current euid, inside a root-owned 0710/0700
	// destination directory.
	euid := uint32(os.Geteuid())
	return ReadDestinationConfigFD(rootFD, rootDev, func(uid uint32) bool {
		return euid == 0 || uid == euid
	})
}

// ReadDestinationConfigFD opens and reads config.yaml inside an already-verified
// directory FD, enforcing single-link regular file, device match, size cap,
// permission bits, and caller-supplied owner predicate.
func ReadDestinationConfigFD(rootFD int, rootDev uint64, allowOwner func(uint32) bool) ([]byte, unix.Stat_t, error) {
	fd, err := unix.Openat(rootFD, "config.yaml", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, unix.Stat_t{}, unix.ENOENT
		}
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "config.yaml")
	defer file.Close()

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || uint64(st.Dev) != rootDev || st.Nlink != 1 {
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	if st.Size < 0 || st.Size > MaxDestinationConfigBytes {
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	if !allowOwner(st.Uid) || st.Mode&0o022 != 0 {
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxDestinationConfigBytes+1))
	if err != nil || len(data) > MaxDestinationConfigBytes {
		return nil, unix.Stat_t{}, ErrUnavailable
	}
	return data, st, nil
}
