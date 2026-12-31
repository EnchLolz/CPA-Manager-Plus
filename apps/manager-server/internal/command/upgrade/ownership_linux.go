//go:build linux

package upgrade

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"golang.org/x/sys/unix"
)

// maxTargetOwnershipRepairDepth bounds the walk of the two upgrade work
// directories. It matches the worker's own bound so a deep tree is refused
// rather than walked without limit.
const maxTargetOwnershipRepairDepth = 16

// currentEffectiveUID is a package-private test seam for verifying root-only
// ownership preservation gating.
var currentEffectiveUID = os.Geteuid

// cliOwnershipChown is a package-private test seam so exit-time descriptor
// repair can also be verified deterministically under non-root go test runs.
var cliOwnershipChown = func(fd int, uid, gid int) error {
	return unix.Fchownat(fd, "", uid, gid, unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW)
}

// cliTargetOwnershipMembers lists the exact Manager-owned entries inside a v2
// data root that a root-run CLI step may create or update. It deliberately
// omits data.key: a command reads it, and a key this process did not create is
// never handed to another UID.
var cliTargetOwnershipMembers = [...]string{
	upgradeservice.SourceDatabaseName,
	upgradeservice.SourceDatabaseName + "-wal",
	upgradeservice.SourceDatabaseName + "-shm",
	upgradeservice.SourceDatabaseName + "-journal",
	upgradeservice.SourceDatabaseName + ".manager.lock",
	".upgrade-copy-in",
	".upgrade-rollback",
}

// cliTargetOwnershipDirs lists the members that must be directories. Every other
// member must be a regular file or absent: a directory where a SQLite sidecar
// belongs, or a file where a work directory belongs, is a replacement this
// repair refuses instead of chowning.
var cliTargetOwnershipDirs = map[string]bool{
	".upgrade-copy-in":  true,
	".upgrade-rollback": true,
}

// errOwnershipRepairNeeded reports that the target currently holds entries
// whose UID/GID differ from the resolved Manager identity.
var errOwnershipRepairNeeded = errors.New("upgrade target holds entries that must be handed back to the Manager UID")

// preserveTargetOwnershipOnExit guards an offline CLI subcommand run as root on
// Linux against leaving root-owned SQLite sidecars, lock files, or upgrade work
// directories in a data root belonging to a non-root Manager UID/GID (for
// example 10002:10002).
//
// Once root execution and a valid non-root target identity are resolved, the
// exit repair closure is always armed — even when the pre-mutation target walk
// finds zero existing mismatches — so files or nested work directories created
// during the command itself are handed back to the Manager UID/GID on exit.
// Any ownership configuration or pre-mutation target validation failure fails
// closed with an error rather than downgrading to a warning and no-op.
func preserveTargetOwnershipOnExit(targetRoot string) (func() error, error) {
	noop := func() error { return nil }
	if currentEffectiveUID() != 0 {
		return noop, nil
	}
	envID, envOK, envErr := managerIdentityFromEnv()
	if envErr != nil {
		return nil, fmt.Errorf("validate target ownership configuration: %w", envErr)
	}
	absRoot, exists, canonical, rootErr := inspectTargetRootDirectory(targetRoot)
	if rootErr != nil {
		return nil, fmt.Errorf("validate target ownership for %s: %w", strings.TrimSpace(targetRoot), rootErr)
	}
	if !exists {
		if !envOK {
			return noop, nil
		}
		if !canonical {
			return nil, fmt.Errorf("validate target ownership for %s: target parent path contains a symbolic link", absRoot)
		}
		return func() error {
			createdRoot, createdExists, createdCanonical, err := inspectTargetRootDirectory(absRoot)
			if err != nil {
				return fmt.Errorf("restore target ownership for %s: %w", absRoot, err)
			}
			if !createdExists {
				return nil
			}
			if !createdCanonical {
				return fmt.Errorf("restore target ownership for %s: target path is not canonical", createdRoot)
			}
			if err := repairCLITargetOwnership(createdRoot, envID.uid, envID.gid); err != nil {
				return fmt.Errorf("restore target ownership for %s: %w", createdRoot, err)
			}
			return nil
		}, nil
	}
	uid, gid, ownerOK, ownerErr := resolveTargetManagerOwner(absRoot)
	if ownerErr != nil {
		return nil, fmt.Errorf("validate target ownership for %s: %w", absRoot, ownerErr)
	}
	if !ownerOK {
		return noop, nil
	}
	if !canonical {
		return nil, fmt.Errorf("validate target ownership for %s: target path contains a symbolic link", absRoot)
	}
	if err := validateCLITargetOwnership(absRoot, uid, gid); err != nil && !errors.Is(err, errOwnershipRepairNeeded) {
		return nil, fmt.Errorf("validate target ownership for %s: %w", absRoot, err)
	}
	return func() error {
		if err := repairCLITargetOwnership(absRoot, uid, gid); err != nil {
			return fmt.Errorf("restore target ownership for %s: %w", absRoot, err)
		}
		return nil
	}, nil
}

// inspectTargetRootDirectory resolves a --target value and checks whether it
// exists, is a regular non-symlink directory outside / and /runtime, and has a
// symlink-free canonical ancestor chain.
func inspectTargetRootDirectory(dir string) (abs string, exists bool, canonical bool, err error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", false, false, errors.New("target root is empty")
	}
	abs, err = filepath.Abs(trimmed)
	if err != nil {
		return "", false, false, err
	}
	abs = filepath.Clean(abs)
	if isForbiddenTargetRootPath(abs) {
		return "", false, false, fmt.Errorf("refused target root %s", abs)
	}
	info, statErr := os.Lstat(abs)
	if errors.Is(statErr, os.ErrNotExist) {
		ancCanonical, ancErr := inspectNearestExistingAncestor(abs)
		if ancErr != nil {
			return "", false, false, ancErr
		}
		return abs, false, ancCanonical, nil
	}
	if statErr != nil {
		return "", false, false, statErr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", true, false, fmt.Errorf("target root %s must not be a symbolic link", abs)
	}
	if !info.IsDir() {
		return "", true, false, fmt.Errorf("target root %s is not a directory", abs)
	}
	resolved, evalErr := filepath.EvalSymlinks(abs)
	if evalErr != nil {
		return "", true, false, evalErr
	}
	resolved = filepath.Clean(resolved)
	if isForbiddenTargetRootPath(resolved) {
		return "", true, false, fmt.Errorf("refused target root %s", resolved)
	}
	return abs, true, resolved == abs, nil
}

func inspectNearestExistingAncestor(abs string) (bool, error) {
	cur := filepath.Dir(abs)
	for {
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			next := filepath.Dir(cur)
			if next == cur {
				return false, errors.New("target root has no existing ancestor directory")
			}
			cur = next
			continue
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
		if !info.IsDir() {
			return false, fmt.Errorf("target ancestor %s is not a directory", cur)
		}
		resolved, evalErr := filepath.EvalSymlinks(cur)
		if evalErr != nil {
			return false, evalErr
		}
		resolved = filepath.Clean(resolved)
		if isForbiddenTargetRootPath(resolved) && cur != "/" {
			return false, fmt.Errorf("refused target ancestor %s", resolved)
		}
		return resolved == cur, nil
	}
}

func isForbiddenTargetRootPath(cleanPath string) bool {
	return cleanPath == "/" || cleanPath == "/runtime" || strings.HasPrefix(cleanPath, "/runtime/")
}

// resolveTargetManagerOwner picks the UID/GID root-owned entries are handed back
// to. CPAMP_UPGRADE_MANAGER_UID / CPAMP_UPGRADE_MANAGER_GID are validated as a
// pair; when they are unset the existing usage.sqlite owner is used.
//
// The probed owner must be non-root on both ids, and every probed candidate that
// is readable must agree with it. In a setgid 0:10002 root the database can be
// owned by 0:10002 while the 0600 data.key and lock marker are 10002:10002;
// picking the first filesystem match would then chown the Manager's 0600 files to
// UID 0. A disagreement means the root is not the coherent cross-UID layout this
// guard exists for, so it is refused and the caller warns instead of guessing.
func resolveTargetManagerOwner(absRoot string) (uid, gid int, ok bool, err error) {
	if id, envOK, envErr := managerIdentityFromEnv(); envErr != nil {
		return 0, 0, false, envErr
	} else if envOK {
		return id.uid, id.gid, true, nil
	}
	for _, candidate := range []string{
		upgradeservice.SourceDatabaseName,
		"data.key",
		upgradeservice.SourceDatabaseName + ".manager.lock",
	} {
		info, statErr := os.Lstat(filepath.Join(absRoot, candidate))
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return 0, 0, false, statErr
		}
		stat, valid := info.Sys().(*syscall.Stat_t)
		if !valid || stat == nil {
			continue
		}
		candidateUID, candidateGID := int(stat.Uid), int(stat.Gid)
		if candidateUID == 0 {
			// A root-owned database says nothing about the Manager it belongs to
			// and must never be used to derive a non-root repair target.
			continue
		}
		if candidateGID == 0 {
			return 0, 0, false, errOwnershipRepairNeeded
		}
		if !ok {
			uid, gid, ok = candidateUID, candidateGID, true
			continue
		}
		if candidateUID != uid || candidateGID != gid {
			return 0, 0, false, errOwnershipRepairNeeded
		}
	}
	return uid, gid, ok, nil
}

type managerIdentity struct{ uid, gid int }

// managerIdentityFromEnv parses CPAMP_UPGRADE_MANAGER_UID and
// CPAMP_UPGRADE_MANAGER_GID. Both empty means "unset"; one set without the other,
// or any non-numeric native-id, is a configuration error rather than a silent
// default. The repair target must be non-root, so uid or gid 0 is refused: a
// root-managed target has nothing to hand back. The nobody id (65534) is refused
// because no Manager server runs as nobody.
func managerIdentityFromEnv() (managerIdentity, bool, error) {
	uidRaw := strings.TrimSpace(os.Getenv("CPAMP_UPGRADE_MANAGER_UID"))
	gidRaw := strings.TrimSpace(os.Getenv("CPAMP_UPGRADE_MANAGER_GID"))
	if uidRaw == "" && gidRaw == "" {
		return managerIdentity{}, false, nil
	}
	if uidRaw == "" || gidRaw == "" {
		return managerIdentity{}, false, errors.New("CPAMP_UPGRADE_MANAGER_UID and CPAMP_UPGRADE_MANAGER_GID must be set together")
	}
	uid, uidErr := parseOwnershipID(uidRaw)
	gid, gidErr := parseOwnershipID(gidRaw)
	if uidErr != nil || gidErr != nil {
		return managerIdentity{}, false, fmt.Errorf("invalid CPAMP_UPGRADE_MANAGER_UID/GID %q/%q", uidRaw, gidRaw)
	}
	if uid == 0 || gid == 0 {
		return managerIdentity{}, false, errors.New("CPAMP_UPGRADE_MANAGER_UID/GID must be non-root")
	}
	if uid == nobodyOwnershipID || gid == nobodyOwnershipID {
		return managerIdentity{}, false, errors.New("CPAMP_UPGRADE_MANAGER_UID/GID must not be nobody")
	}
	return managerIdentity{uid: uid, gid: gid}, true, nil
}

const nobodyOwnershipID = 65534

func parseOwnershipID(raw string) (int, error) {
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("not a numeric id: %q", raw)
		}
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 || value >= 1<<31-1 {
		return 0, fmt.Errorf("not a valid POSIX id: %q", raw)
	}
	return int(value), nil
}

// openTargetRootFD walks absRoot from / with O_PATH|O_DIRECTORY|O_NOFOLLOW, so
// no intermediate component can be swapped to a symlink between the check and the
// repair, and returns the validated descriptor. The caller closes it.
func openTargetRootFD(absRoot string) (int, unix.Stat_t, error) {
	const dirFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	rootFD, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return -1, unix.Stat_t{}, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(absRoot, "/"), "/") {
		if part == "" || part == "." {
			continue
		}
		next, openErr := unix.Openat(rootFD, part, dirFlags, 0)
		_ = unix.Close(rootFD)
		if openErr != nil {
			return -1, unix.Stat_t{}, openErr
		}
		rootFD = next
	}
	var stat unix.Stat_t
	if err := unix.Fstat(rootFD, &stat); err != nil {
		_ = unix.Close(rootFD)
		return -1, unix.Stat_t{}, err
	}
	return rootFD, stat, nil
}

// validateCLITargetOwnership walks the allowlisted members and reports whether
// any of them would be left owned by root (errOwnershipRepairNeeded) or violates
// one of the walk's hard rules. It chowns nothing.
func validateCLITargetOwnership(absRoot string, uid, gid int) error {
	return walkCLITargetOwnership(absRoot, uid, gid, nil)
}

// repairCLITargetOwnership walks the same members and hands each one to uid:gid
// through the O_PATH descriptor with AT_EMPTY_PATH, so the rename or replacement
// that would redirect a path-based chown is impossible.
func repairCLITargetOwnership(absRoot string, uid, gid int) error {
	return walkCLITargetOwnership(absRoot, uid, gid, func(fd int) error {
		return cliOwnershipChown(fd, uid, gid)
	})
}

func walkCLITargetOwnership(absRoot string, uid, gid int, chown func(fd int) error) error {
	rootFD, rootStat, err := openTargetRootFD(absRoot)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(rootFD) }()
	expectedDev := uint64(rootStat.Dev)
	needsRepair := false
	for _, name := range cliTargetOwnershipMembers {
		var memberErr error
		needsRepair, memberErr = walkCLITargetMember(rootFD, name, expectedDev, uid, gid, 0, chown, needsRepair)
		if memberErr != nil {
			return memberErr
		}
	}
	if chown == nil && needsRepair {
		return errOwnershipRepairNeeded
	}
	return nil
}

func walkCLITargetMember(parentFD int, name string, expectedDev uint64, uid, gid, depth int, chown func(fd int) error, needsRepair bool) (bool, error) {
	if depth > maxTargetOwnershipRepairDepth {
		return needsRepair, fmt.Errorf("upgrade target member %s exceeds the ownership walk depth", name)
	}
	fd, err := unix.Openat(parentFD, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return needsRepair, nil
	}
	if err != nil {
		return needsRepair, err
	}
	defer func() { _ = unix.Close(fd) }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return needsRepair, err
	}
	mode := stat.Mode & unix.S_IFMT
	if mode == unix.S_IFLNK {
		return needsRepair, fmt.Errorf("upgrade target member is a symbolic link")
	}
	if uint64(stat.Dev) != expectedDev {
		return needsRepair, fmt.Errorf("upgrade target member crosses a mount boundary")
	}
	if mode != unix.S_IFREG && mode != unix.S_IFDIR {
		return needsRepair, fmt.Errorf("upgrade target member is not a regular file or directory")
	}
	if depth == 0 {
		if wantDir := cliTargetOwnershipDirs[name]; wantDir != (mode == unix.S_IFDIR) {
			return needsRepair, fmt.Errorf("upgrade target member %s has an unexpected file type", name)
		}
	}
	if mode == unix.S_IFREG && uint64(stat.Nlink) != 1 {
		return needsRepair, fmt.Errorf("upgrade target member %s has multiple hard links", name)
	}
	if uid == nobodyOwnershipID || gid == nobodyOwnershipID {
		return needsRepair, errors.New("upgrade ownership repair target must not be nobody")
	}
	if int(stat.Uid) != uid || int(stat.Gid) != gid {
		if chown == nil {
			needsRepair = true
		} else if err := chown(fd); err != nil {
			return needsRepair, err
		}
	}
	if mode != unix.S_IFDIR {
		return needsRepair, nil
	}
	listing, err := unix.Openat(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return needsRepair, err
	}
	file := os.NewFile(uintptr(listing), name)
	entries, readErr := file.Readdirnames(-1)
	_ = file.Close()
	if readErr != nil {
		return needsRepair, readErr
	}
	for _, child := range entries {
		if child == "" || child == "." || child == ".." {
			continue
		}
		var childErr error
		needsRepair, childErr = walkCLITargetMember(fd, child, expectedDev, uid, gid, depth+1, chown, needsRepair)
		if childErr != nil {
			return needsRepair, childErr
		}
	}
	return needsRepair, nil
}

// ownershipGuardAcquired builds the exit guard for a subcommand that resolved its
// target and is about to take the target lock. It is called only after flag
// parsing succeeded and after the target lock was acquired, so --help, a usage
// error, and a refusal that never reached the target leave ownership alone.
//
// The caller must invoke (and join) the returned function on every exit path.
func ownershipGuardAcquired(targetRoot string) (func() error, error) {
	return preserveTargetOwnershipOnExit(targetRoot)
}
