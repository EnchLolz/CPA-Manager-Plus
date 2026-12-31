//go:build linux

package upgrade

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"golang.org/x/sys/unix"
)

func setOwnershipGuardUID(t *testing.T, uid func() int) {
	t.Helper()
	prev := currentEffectiveUID
	currentEffectiveUID = uid
	t.Cleanup(func() { currentEffectiveUID = prev })
}

func setManagerIdentityEnv(t *testing.T, uid, gid string) {
	t.Helper()
	t.Setenv("CPAMP_UPGRADE_MANAGER_UID", uid)
	t.Setenv("CPAMP_UPGRADE_MANAGER_GID", gid)
}

func statOwnership(t *testing.T, path string) (uint32, uint32, uint64) {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	return stat.Uid, stat.Gid, stat.Dev
}

// TestOwnershipGuardArmsOnlyForAManagerRootedTarget pins the arming rule that
// P1-3 requires: a non-root process, a missing target, or a target whose
// database is root-owned never walks or repairs anything, so help output, usage
// errors and refusals on a root-owned store cannot chown a file.
func TestOwnershipGuardArmsOnlyForAManagerRootedTarget(t *testing.T) {
	setOwnershipGuardUID(t, func() int { return 10002 })
	setManagerIdentityEnv(t, "", "")
	if guard, err := preserveTargetOwnershipOnExit(t.TempDir()); err != nil {
		t.Fatalf("non-root guard returned setup error: %v", err)
	} else if guard == nil {
		t.Fatalf("non-root guard must still return a callable no-op")
	} else if err := guard(); err != nil {
		t.Fatalf("non-root guard ran a repair: %v", err)
	}

	setOwnershipGuardUID(t, func() int { return 0 })
	t.Setenv("CPAMP_UPGRADE_MANAGER_UID", "")
	t.Setenv("CPAMP_UPGRADE_MANAGER_GID", "")
	missing := filepath.Join(t.TempDir(), "absent")
	if guard, err := preserveTargetOwnershipOnExit(missing); err != nil {
		t.Fatalf("missing target guard setup error: %v", err)
	} else if err := guard(); err != nil {
		t.Fatalf("guard on a missing target ran a repair: %v", err)
	}

	if os.Geteuid() == 0 {
		rootOwned := t.TempDir()
		rootDB := filepath.Join(rootOwned, upgradeservice.SourceDatabaseName)
		if err := os.WriteFile(rootDB, []byte("db"), 0o600); err != nil {
			t.Fatalf("write root DB: %v", err)
		}
		if guard, err := preserveTargetOwnershipOnExit(rootOwned); err != nil {
			t.Fatalf("root-owned target guard setup error: %v", err)
		} else if err := guard(); err != nil {
			t.Fatalf("guard on a root-owned database ran a repair: %v", err)
		}
	}
}

// TestOwnershipGuardRefusesAnInconsistentManagerIdentity covers the P1-2 hazard:
// a setgid 0:10002 root can hold a database owned by 0:10002 next to 0600 files
// owned by 10002:10002. Deriving a repair target from that database would chown
// the Manager's 0600 files to UID 0, so the guard must refuse instead of guess.
func TestOwnershipGuardRefusesAnInconsistentManagerIdentity(t *testing.T) {
	root := t.TempDir()
	// Simulate the incoherent layout with distinguishable ownership we can create
	// as the current user: the database is uid X, the manager lock is uid Y.
	selfUID := os.Getuid()
	selfGID := os.Getgid()
	if selfUID == 0 {
		t.Skip("requires a non-root process to create distinguishable owners")
	}
	if err := os.WriteFile(filepath.Join(root, upgradeservice.SourceDatabaseName), []byte("db"), 0o600); err != nil {
		t.Fatalf("write database: %v", err)
	}
	lock := filepath.Join(root, upgradeservice.SourceDatabaseName+".manager.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatalf("write manager lock: %v", err)
	}
	// Move the lock to a different, still-readable owner when the process may.
	if err := os.Chown(lock, selfUID+1, selfGID); err != nil {
		t.Skipf("cannot create a second owner: %v", err)
	}
	uid, gid, ok, err := resolveTargetManagerOwner(root)
	if err == nil {
		t.Fatalf("resolveTargetManagerOwner = (%d, %d, %t), want an inconsistency refusal", uid, gid, ok)
	}
	if ok {
		t.Fatalf("resolveTargetManagerOwner reported a usable owner for an inconsistent layout")
	}
}

// TestOwnershipGuardEnvOverridesMustBeNonRootAndComplete pins the env contract:
// a half-set or root identity is an error the caller surfaces, never a silent
// fallback that could chown files to root or to nobody.
func TestOwnershipGuardEnvOverridesMustBeNonRootAndComplete(t *testing.T) {
	cases := []struct {
		name string
		uid  string
		gid  string
		want bool // ok
	}{
		{name: "complete nonroot pair", uid: "10002", gid: "10002", want: true},
		{name: "uid without gid", uid: "10002", gid: "", want: false},
		{name: "root uid", uid: "0", gid: "10002", want: false},
		{name: "root gid", uid: "10002", gid: "0", want: false},
		{name: "nobody uid", uid: "65534", gid: "10002", want: false},
		{name: "non numeric", uid: "10x", gid: "10002", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setManagerIdentityEnv(t, tc.uid, tc.gid)
			identity, ok, err := managerIdentityFromEnv()
			if tc.want {
				if err != nil || !ok {
					t.Fatalf("managerIdentityFromEnv(%q, %q) = (%+v, %t, %v), want a usable identity", tc.uid, tc.gid, identity, ok, err)
				}
				if identity.uid != 10002 || identity.gid != 10002 {
					t.Fatalf("identity = %+v, want 10002:10002", identity)
				}
				return
			}
			if err == nil {
				t.Fatalf("managerIdentityFromEnv(%q, %q) accepted an unusable identity (%+v, %t)", tc.uid, tc.gid, identity, ok)
			}
		})
	}
}

// TestOwnershipGuardRefusesSymlinkedAndHardlinkedMembers covers the hard walk
// rules reused from the worker: a symlinked or multiply-linked member, or a
// member whose type does not match its allowlisted shape, is refused instead of
// chowned. Only root can change ownership, so the repair half is exercised by the
// root-only owner test below; the validation half runs everywhere.
func TestOwnershipGuardRefusesSymlinkedAndHardlinkedMembers(t *testing.T) {
	setManagerIdentityEnv(t, "10002", "10002")
	if os.Geteuid() == 0 {
		t.Skip("validation of a foreign-owned root needs a non-root process")
	}
	root := canonicalTestRoot(t)
	writeMember := func(name string, content string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return path
	}
	writeMember(upgradeservice.SourceDatabaseName, "db")

	t.Run("symlinked member is refused", func(t *testing.T) {
		decoy := filepath.Join(t.TempDir(), "decoy")
		if err := os.WriteFile(decoy, []byte("x"), 0o600); err != nil {
			t.Fatalf("write decoy: %v", err)
		}
		wal := filepath.Join(root, upgradeservice.SourceDatabaseName+"-wal")
		if err := os.Symlink(decoy, wal); err != nil {
			t.Fatalf("symlink wal: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(wal) })
		err := validateCLITargetOwnership(root, 10002, 10002)
		if err == nil {
			t.Fatalf("validateCLITargetOwnership accepted a symlinked member")
		}
		if errors.Is(err, errOwnershipRepairNeeded) {
			t.Fatalf("a symlinked member was reported as repairable: %v", err)
		}
	})

	t.Run("hardlinked member is refused", func(t *testing.T) {
		shm := filepath.Join(root, upgradeservice.SourceDatabaseName+"-shm")
		if err := os.WriteFile(shm, nil, 0o600); err != nil {
			t.Fatalf("write shm: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(shm) })
		link := filepath.Join(t.TempDir(), "second-link")
		t.Cleanup(func() { _ = os.Remove(link) })
		if err := os.Link(shm, link); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		err := validateCLITargetOwnership(root, 10002, 10002)
		if err == nil {
			t.Fatalf("validateCLITargetOwnership accepted a hard-linked member")
		}
		if errors.Is(err, errOwnershipRepairNeeded) {
			t.Fatalf("a hard-linked member was reported as repairable: %v", err)
		}
	})

	t.Run("work directory with a file shape is refused", func(t *testing.T) {
		copyIn := filepath.Join(root, ".upgrade-copy-in")
		if err := os.WriteFile(copyIn, []byte("not-a-dir"), 0o600); err != nil {
			t.Fatalf("write copy-in: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(copyIn) })
		err := validateCLITargetOwnership(root, 10002, 10002)
		if err == nil {
			t.Fatalf("validateCLITargetOwnership accepted a work directory replaced by a file")
		}
		if errors.Is(err, errOwnershipRepairNeeded) {
			t.Fatalf("an unexpected member type was reported as repairable: %v", err)
		}
	})
}

// TestOwnershipGuardArmingLeavesTheOwnerAloneUntilExit proves the guard never
// mutates on construction: it only reports what the exit step would fix.
func TestOwnershipGuardArmingLeavesTheOwnerAloneUntilExit(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only a root process can be asked to repair ownership")
	}
	root := canonicalTestRoot(t)
	databasePath := filepath.Join(root, upgradeservice.SourceDatabaseName)
	if err := os.WriteFile(databasePath, []byte("db"), 0o600); err != nil {
		t.Fatalf("write database: %v", err)
	}
	if err := os.Chown(databasePath, 0, 0); err != nil {
		t.Fatalf("own database as root: %v", err)
	}
	uid, gid := uint32(10002), uint32(10002)
	if err := os.Chown(filepath.Join(root, upgradeservice.SourceDatabaseName+".manager.lock"), int(uid), int(gid)); err != nil {
		if os.IsNotExist(err) {
			if writeErr := os.WriteFile(filepath.Join(root, upgradeservice.SourceDatabaseName+".manager.lock"), nil, 0o600); writeErr != nil {
				t.Fatalf("write manager lock: %v", writeErr)
			}
			if chownErr := os.Chown(filepath.Join(root, upgradeservice.SourceDatabaseName+".manager.lock"), int(uid), int(gid)); chownErr != nil {
				t.Fatalf("chown manager lock: %v", chownErr)
			}
		} else {
			t.Fatalf("chown manager lock: %v", err)
		}
	}
	setManagerIdentityEnv(t, "10002", "10002")
	setOwnershipGuardUID(t, func() int { return 0 })
	guard, err := ownershipGuardAcquired(root)
	if err != nil {
		t.Fatalf("ownershipGuardAcquired: %v", err)
	}
	if gotUID, _, _ := statOwnership(t, databasePath); gotUID != 0 {
		t.Fatalf("database uid after arming = %d, want the root owner untouched until exit", gotUID)
	}
	if err := guard(); err != nil {
		t.Fatalf("guard exit: %v", err)
	}
	if gotUID, gotGID, _ := statOwnership(t, databasePath); gotUID != uid || gotGID != gid {
		t.Fatalf("database uid:gid after exit = %d:%d, want %d:%d", gotUID, gotGID, uid, gid)
	}
}

// TestOwnershipGuardRetainsRepairClosureWhenInitiallyConsistentAndRepairsNestedWorkDirs
// verifies that arming on a completely consistent non-root target still retains
// the exit repair closure so files and nested work directories (such as
// usage.sqlite.manager.lock and .upgrade-copy-in/restored/file) created during
// the command are handed back to the intended Manager UID/GID on exit.
func TestOwnershipGuardRetainsRepairClosureWhenInitiallyConsistentAndRepairsNestedWorkDirs(t *testing.T) {
	root := canonicalTestRoot(t)
	dbPath := filepath.Join(root, upgradeservice.SourceDatabaseName)
	if err := os.WriteFile(dbPath, []byte("db"), 0o600); err != nil {
		t.Fatalf("write database: %v", err)
	}

	if os.Geteuid() == 0 {
		const wantUID, wantGID = 10002, 10002
		if err := os.Chown(dbPath, wantUID, wantGID); err != nil {
			t.Fatalf("chown initial database to 10002:10002: %v", err)
		}
		if err := validateCLITargetOwnership(root, wantUID, wantGID); err != nil {
			t.Fatalf("expected initially consistent target before arming, got: %v", err)
		}
		setManagerIdentityEnv(t, "", "")
		setOwnershipGuardUID(t, func() int { return 0 })

		guard, err := ownershipGuardAcquired(root)
		if err != nil {
			t.Fatalf("ownershipGuardAcquired on consistent target: %v", err)
		}

		lockPath := filepath.Join(root, upgradeservice.SourceDatabaseName+".manager.lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatalf("create root-owned lock file after arming: %v", err)
		}
		restoredDir := filepath.Join(root, ".upgrade-copy-in", "restored")
		if err := os.MkdirAll(restoredDir, 0o700); err != nil {
			t.Fatalf("create nested .upgrade-copy-in/restored dir: %v", err)
		}
		restoredFile := filepath.Join(restoredDir, "file")
		if err := os.WriteFile(restoredFile, []byte("restored"), 0o600); err != nil {
			t.Fatalf("create nested restored file: %v", err)
		}

		if err := guard(); err != nil {
			t.Fatalf("guard exit cleanup: %v", err)
		}

		for _, p := range []string{
			dbPath,
			lockPath,
			filepath.Join(root, ".upgrade-copy-in"),
			restoredDir,
			restoredFile,
		} {
			gotUID, gotGID, _ := statOwnership(t, p)
			if gotUID != wantUID || gotGID != wantGID {
				t.Fatalf("%s ownership after exit = %d:%d, want %d:%d", p, gotUID, gotGID, wantUID, wantGID)
			}
		}
		return
	}

	// Non-root Linux test path: dbPath is owned by selfUID:selfGID, so the
	// initial walk finds zero mismatches (validateCLITargetOwnership == nil).
	// Arm as effective UID 0, then create new entries and verify the exit
	// closure still executes and repairs new entries when their ownership
	// differs from the target identity.
	selfUID := os.Getuid()
	selfGID := os.Getgid()
	if err := validateCLITargetOwnership(root, selfUID, selfGID); err != nil {
		t.Fatalf("expected initially consistent non-root target, got: %v", err)
	}

	setManagerIdentityEnv(t, "", "")
	setOwnershipGuardUID(t, func() int { return 0 })

	guard, err := ownershipGuardAcquired(root)
	if err != nil {
		t.Fatalf("ownershipGuardAcquired on consistent non-root target: %v", err)
	}

	// Also verify a consistent target under an explicit env identity (different
	// from selfUID so newly created selfUID files require repair on exit) invokes
	// cliOwnershipChown for newly created lock and .upgrade-copy-in/restored/file.
	root2 := canonicalTestRoot(t)
	targetUID := 10002
	if selfUID == targetUID {
		targetUID = 10003
	}
	targetGID := targetUID
	setManagerIdentityEnv(t, strconv.Itoa(targetUID), strconv.Itoa(targetGID))
	if err := validateCLITargetOwnership(root2, targetUID, targetGID); err != nil {
		t.Fatalf("expected empty canonical target to have zero mismatches at arm time, got: %v", err)
	}
	guard2, err := ownershipGuardAcquired(root2)
	if err != nil {
		t.Fatalf("ownershipGuardAcquired on empty env-configured target: %v", err)
	}

	lockPath := filepath.Join(root2, upgradeservice.SourceDatabaseName+".manager.lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	restoredDir := filepath.Join(root2, ".upgrade-copy-in", "restored")
	if err := os.MkdirAll(restoredDir, 0o700); err != nil {
		t.Fatalf("mkdir nested restored dir: %v", err)
	}
	restoredFile := filepath.Join(restoredDir, "file")
	if err := os.WriteFile(restoredFile, []byte("restored"), 0o600); err != nil {
		t.Fatalf("write nested restored file: %v", err)
	}

	repairedInodes := make(map[uint64]bool)
	prevChown := cliOwnershipChown
	cliOwnershipChown = func(fd int, uid, gid int) error {
		if uid != targetUID || gid != targetGID {
			t.Fatalf("cliOwnershipChown uid:gid = %d:%d, want %d:%d", uid, gid, targetUID, targetGID)
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		repairedInodes[st.Ino] = true
		return nil
	}
	t.Cleanup(func() { cliOwnershipChown = prevChown })

	if err := guard(); err != nil {
		t.Fatalf("guard on unchanged selfUID target: %v", err)
	}
	if err := guard2(); err != nil {
		t.Fatalf("guard2 exit cleanup: %v", err)
	}

	for _, p := range []string{
		lockPath,
		filepath.Join(root2, ".upgrade-copy-in"),
		restoredDir,
		restoredFile,
	} {
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			t.Fatalf("lstat %s: %v", p, err)
		}
		if !repairedInodes[st.Ino] {
			t.Fatalf("expected exit repair to chown %s (ino=%d)", p, st.Ino)
		}
	}
}

func TestOwnershipGuardPermitsNestedWorkDirsAndFailsClosedOnInvalidSetup(t *testing.T) {
	setOwnershipGuardUID(t, func() int { return 0 })

	t.Run("nested_directories_inside_work_roots_are_validated_while_symlinks_inside_are_refused", func(t *testing.T) {
		root := canonicalTestRoot(t)
		restoredDir := filepath.Join(root, ".upgrade-copy-in", "restored", "sub")
		if err := os.MkdirAll(restoredDir, 0o700); err != nil {
			t.Fatalf("mkdir nested work tree: %v", err)
		}
		restoredFile := filepath.Join(restoredDir, "artifact.bin")
		if err := os.WriteFile(restoredFile, []byte("ok"), 0o600); err != nil {
			t.Fatalf("write nested artifact: %v", err)
		}
		if err := validateCLITargetOwnership(root, os.Getuid(), os.Getgid()); err != nil && !errors.Is(err, errOwnershipRepairNeeded) {
			t.Fatalf("validateCLITargetOwnership rejected valid nested work directory: %v", err)
		}

		// A symlink nested inside .upgrade-copy-in/restored must still fail closed.
		nestedSymlink := filepath.Join(restoredDir, "bad-link")
		if err := os.Symlink(restoredFile, nestedSymlink); err != nil {
			t.Fatalf("create nested symlink: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(nestedSymlink) })

		setManagerIdentityEnv(t, "10002", "10002")
		if guard, err := ownershipGuardAcquired(root); err == nil || guard != nil {
			t.Fatalf("expected ownershipGuardAcquired to fail closed on nested symlink, got guardNil=%t err=%v", guard == nil, err)
		}
	})

	t.Run("invalid_env_configuration_fails_closed", func(t *testing.T) {
		root := canonicalTestRoot(t)
		setManagerIdentityEnv(t, "10002", "")
		if guard, err := ownershipGuardAcquired(root); err == nil || guard != nil {
			t.Fatalf("expected half-set env identity to fail closed, got guardNil=%t err=%v", guard == nil, err)
		}
	})

	t.Run("symlinked_target_root_fails_closed", func(t *testing.T) {
		realRoot := canonicalTestRoot(t)
		linkRoot := filepath.Join(canonicalTestRoot(t), "target-link")
		if err := os.Symlink(realRoot, linkRoot); err != nil {
			t.Fatalf("symlink target root: %v", err)
		}
		setManagerIdentityEnv(t, "10002", "10002")
		if guard, err := ownershipGuardAcquired(linkRoot); err == nil || guard != nil {
			t.Fatalf("expected symlinked target root to fail closed, got guardNil=%t err=%v", guard == nil, err)
		}
	})
}

func canonicalTestRoot(t *testing.T) string {
	t.Helper()
	raw := t.TempDir()
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	return resolved
}

func TestCPAImportOwnershipGuardIgnoresOptionalInventory(t *testing.T) {
	setOwnershipGuardUID(t, func() int { return 0 })
	setManagerIdentityEnv(t, "10002", "10002")
	for _, kind := range []string{"symlink", "directory", "hard link"} {
		t.Run(kind, func(t *testing.T) {
			root := canonicalTestRoot(t)
			db := filepath.Join(root, upgradeservice.SourceDatabaseName)
			if err := os.WriteFile(db, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			// Root's guard has to arm for these stores, rather than returning early.
			if os.Geteuid() == 0 {
				if err := os.Chown(db, 10002, 10002); err != nil {
					t.Fatal(err)
				}
				if err := os.Chown(root, 10002, 10002); err != nil {
					t.Fatal(err)
				}
			}
			decoy := filepath.Join(t.TempDir(), "decoy.json")
			if err := os.WriteFile(decoy, []byte("untouched"), 0o600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "upgrade-source-inventory.json")
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(decoy, path)
			case "directory":
				err = os.Mkdir(path, 0o700)
			case "hard link":
				err = os.Link(decoy, path)
			}
			if err != nil {
				t.Fatal(err)
			}
			guard, err := preserveTargetOwnershipOnExit(root)
			if err != nil {
				t.Fatalf("optional capture prevented arming cpa-import ownership repair: %v", err)
			}
			if os.Geteuid() == 0 {
				beforeUID, beforeGID, _ := statOwnership(t, path)
				if err := guard(); err != nil {
					t.Fatal(err)
				}
				afterUID, afterGID, _ := statOwnership(t, path)
				if beforeUID != afterUID || beforeGID != afterGID {
					t.Fatal("repair changed optional inventory ownership")
				}
			}
		})
	}
}
