package processlock

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestIsExclusiveReportsAcquisitionMode(t *testing.T) {
	var nilLock *Lock
	if nilLock.IsExclusive() || (&Lock{}).IsExclusive() {
		t.Fatal("a missing lock must not report exclusive mode")
	}
	for _, tc := range []struct {
		name      string
		acquire   func(string) (*Lock, error)
		existing  bool
		exclusive bool
	}{
		{"Acquire creates", Acquire, false, true},
		{"Acquire opens", Acquire, true, true},
		{"AcquireNew", AcquireNew, false, true},
		{"AcquireExisting", AcquireExisting, true, true},
		{"AcquireExistingReadOnly", AcquireExistingReadOnly, true, true},
		{"AcquireExistingShared", AcquireExistingShared, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.sqlite")
			if tc.existing {
				if err := os.WriteFile(path+".manager.lock", nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lock, err := tc.acquire(path)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if got := lock.IsExclusive(); got != tc.exclusive {
				t.Fatalf("IsExclusive() = %t, want %t", got, tc.exclusive)
			}
		})
	}
}

func TestAcquireNewCreatesOnceAndPreservesExistingOwnershipMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "usage.sqlite")
	first, err := AcquireNew(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.Validate(); err != nil {
		t.Fatal(err)
	}
	if lock, err := AcquireNew(path); lock != nil || !errors.Is(err, os.ErrExist) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("existing held marker accepted as new: lock=%v err=%v", lock, err)
	}
	if lock, err := Acquire(path); lock != nil || !errors.Is(err, ErrLocked) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("new marker lost ownership fence: lock=%v err=%v", lock, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	if lock, err := AcquireNew(path); lock != nil || !errors.Is(err, os.ErrExist) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("existing released marker accepted as new: lock=%v err=%v", lock, err)
	}
	after, err := os.Lstat(first.Path())
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("exclusive creation changed existing marker")
	}
	// Existing native-v2 owners retain the normal reusable-lock behavior.
	reopened, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("lock acquisition created database")
	}
}

func TestDiscardNewMarkerRejectsStaleOpeners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	owner, err := AcquireNew(path)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	// A contender opened the old inode before cleanup, but has not locked it.
	stale, err := openLockFile(owner.Path(), os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	if err := owner.DiscardNew(); err != nil {
		t.Fatal(err)
	}
	if err := lockFile(stale); err == nil {
		staleLock := &Lock{file: stale, databasePath: path, lockPath: owner.Path()}
		if err := staleLock.Validate(); err == nil {
			t.Fatal("unlinked opener retained ownership authority")
		}
		_ = unlockFile(stale)
	}
	// Windows delete-pending ends when the final stale handle is closed.
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	retry, err := AcquireNew(path)
	if err != nil {
		t.Fatal(err)
	}
	defer retry.Close()
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := retry.Validate(); err != nil {
		t.Fatal("repeated old close removed the new owner's marker")
	}
}

func TestAcquireNewAndDiscardSupportLongPaths(t *testing.T) {
	path := t.TempDir()
	for len(path) < 280 {
		path = filepath.Join(path, "long-manager-directory")
	}
	path = filepath.Join(path, "usage.sqlite")
	lock, err := AcquireNew(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.DiscardNew(); err != nil {
		t.Fatal(err)
	}
	retry, err := AcquireNew(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := retry.DiscardNew(); err != nil {
		t.Fatal(err)
	}
}

func TestDiscardNewPreservesUnownedAndChangedMarkers(t *testing.T) {
	for _, kind := range []string{"existing", "closed", "database", "replacement"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.sqlite")
			acquire := AcquireNew
			if kind == "existing" {
				acquire = Acquire
			}
			owner, err := acquire(path)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			switch kind {
			case "closed":
				if err := owner.Close(); err != nil {
					t.Fatal(err)
				}
			case "database":
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "replacement":
				if err := os.Rename(owner.Path(), owner.Path()+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(owner.Path(), []byte("replacement"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.Lstat(owner.Path())
			if err != nil {
				t.Fatal(err)
			}
			_ = owner.DiscardNew()
			after, err := os.Lstat(owner.Path())
			if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() {
				t.Fatal("cleanup removed or changed unowned source evidence")
			}
		})
	}
}

func TestAcquireExistingNeverCreatesSourceAndRetainsNormalOwnership(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "missing", "usage.sqlite")
	lock, err := AcquireExisting(path)
	if lock != nil || !errors.Is(err, ErrNoExistingLock) {
		t.Fatalf("missing lock=%v err=%v", lock, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("inspection created directory")
	}
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	lock, err = AcquireExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.Validate(); err != nil {
		t.Fatal(err)
	}
	if second, err := Acquire(path); second != nil || !errors.Is(err, ErrLocked) {
		t.Fatalf("second=%v err=%v", second, err)
	}
	after, err := os.Stat(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(after.ModTime()) || info.Size() != after.Size() {
		t.Fatal("inspection changed persistent lock")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := lock.Validate(); err == nil {
		t.Fatal("closed lock retained authority")
	}
}

// TestAcquireExistingReadOnlyTakesAReadOnlyMarkerAndRefusesALiveHolder is the
// Medium finding: the 1.x source is preserved read-only, so a fence that opens the
// marker O_RDWR cannot prove exclusivity there. The read-only descriptor is the
// same exclusive fence — it still excludes a live holder — and it works on a
// marker the caller may read but not write.
func TestAcquireExistingReadOnlyTakesAReadOnlyMarkerAndRefusesALiveHolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a 0400 marker for writing, so the read-only case is not observable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.sqlite")
	if err := os.WriteFile(path, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := path + ".manager.lock"
	if err := os.WriteFile(marker, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(marker, 0o400); err != nil {
		t.Fatal(err)
	}
	// The fixture models the read-only source: the marker is readable and not
	// writable, so the accepted read-write fence cannot open it.
	if writable, err := os.OpenFile(marker, os.O_RDWR, 0); err == nil {
		_ = writable.Close()
		t.Fatal("the fixture marker is writable, so it does not model a read-only source")
	}
	if lock, err := AcquireExisting(path); lock != nil || err == nil {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("the read-write fence opened a 0400 marker: lock=%v err=%v", lock, err)
	}
	lock, err := AcquireExistingReadOnly(path)
	if err != nil {
		t.Fatalf("the read-only fence refused a readable read-only marker: %v", err)
	}
	if err := lock.Validate(); err != nil {
		t.Fatalf("the read-only fence does not validate: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close the read-only fence: %v", err)
	}
	// A live holder excludes the read-only fence exactly as it excludes the
	// writable one, so the fence is still exclusive.
	holder, err := os.OpenFile(marker, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	if err := lockFile(holder); err != nil {
		t.Fatalf("hold the marker: %v", err)
	}
	defer func() { _ = unlockFile(holder) }()
	if second, err := AcquireExistingReadOnly(path); second != nil || !errors.Is(err, ErrLocked) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("a live holder was not excluded: lock=%v err=%v", second, err)
	}
}

func TestAcquireExistingRejectsLockSymlinksWithoutFollowingThem(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.sqlite")
	target := filepath.Join(dir, "owned-lock")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+".manager.lock"); err != nil {
		t.Skip(err)
	}
	if lock, err := AcquireExisting(path); lock != nil || err == nil {
		t.Fatal("symbolic ownership accepted")
	}
}

func TestAcquireSerializesDatabaseOwnersAndReleasesOnClose(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "data", "usage.sqlite")
	first, err := Acquire(databasePath)
	if err != nil {
		t.Fatalf("acquire first process lock: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	absolutePath, err := resolveDatabasePath(databasePath)
	if err != nil {
		t.Fatalf("resolve expected database path: %v", err)
	}
	if first.DatabasePath() != absolutePath {
		t.Fatalf("database path = %q, want %q", first.DatabasePath(), absolutePath)
	}
	if first.Path() != first.DatabasePath()+".manager.lock" {
		t.Fatalf("lock path = %q", first.Path())
	}
	if _, err := os.Stat(first.Path()); err != nil {
		t.Fatalf("stat persistent lock file: %v", err)
	}

	second, err := Acquire(databasePath)
	if second != nil || !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock = %#v err=%v, want ErrLocked", second, err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("release first process lock: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first process lock twice: %v", err)
	}
	third, err := Acquire(databasePath)
	if err != nil {
		t.Fatalf("reacquire released process lock: %v", err)
	}
	if err := third.Close(); err != nil {
		t.Fatalf("release reacquired process lock: %v", err)
	}
}

func TestAcquireCanonicalizesSymlinkedDatabasePaths(t *testing.T) {
	root := t.TempDir()
	realDirectory := filepath.Join(root, "real")
	if err := os.MkdirAll(realDirectory, 0o755); err != nil {
		t.Fatalf("create real database directory: %v", err)
	}
	aliasDirectory := filepath.Join(root, "alias")
	if err := os.Symlink(realDirectory, aliasDirectory); err != nil {
		t.Skipf("create database directory symlink: %v", err)
	}
	realPath := filepath.Join(realDirectory, "usage.sqlite")
	aliasPath := filepath.Join(aliasDirectory, "usage.sqlite")
	first, err := Acquire(realPath)
	if err != nil {
		t.Fatalf("acquire canonical database path: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	canonicalPath, err := resolveDatabasePath(realPath)
	if err != nil {
		t.Fatalf("resolve expected canonical path: %v", err)
	}
	if first.DatabasePath() != canonicalPath {
		t.Fatalf("canonical database path = %q, want %q", first.DatabasePath(), canonicalPath)
	}
	second, err := Acquire(aliasPath)
	if second != nil || !errors.Is(err, ErrLocked) {
		t.Fatalf("symlink alias lock = %#v err=%v, want ErrLocked", second, err)
	}
}

func TestAcquireRejectsDanglingDatabaseSymlink(t *testing.T) {
	root := t.TempDir()
	targetDirectory := filepath.Join(root, "target")
	if err := os.MkdirAll(targetDirectory, 0o755); err != nil {
		t.Fatalf("create target directory: %v", err)
	}
	targetPath := filepath.Join(targetDirectory, "usage.sqlite")
	aliasPath := filepath.Join(root, "usage-alias.sqlite")
	if err := os.Symlink(targetPath, aliasPath); err != nil {
		t.Skipf("create dangling database symlink: %v", err)
	}

	lock, err := Acquire(aliasPath)
	if lock != nil || err == nil || !strings.Contains(err.Error(), "dangling symbolic link") {
		t.Fatalf("dangling symlink lock = %#v err=%v, want explicit rejection", lock, err)
	}
	if !errors.Is(err, ErrSymlinkedDatabase) {
		t.Fatalf("dangling symlink err = %v, want errors.Is(..., ErrSymlinkedDatabase)", err)
	}
	if got := ClassifyError(err); got != LockErrorInvalid {
		t.Fatalf("ClassifyError(dangling symlink) = %q, want %q", got, LockErrorInvalid)
	}
	if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink target was unexpectedly created: %v", err)
	}
}

func TestAcquireRejectsValidTargetDatabaseSymlinkWithInvalidClassification(t *testing.T) {
	root := t.TempDir()
	targetPath := filepath.Join(root, "real-usage.sqlite")
	if err := os.WriteFile(targetPath, []byte("sqlite-placeholder"), 0o600); err != nil {
		t.Fatalf("create target database file: %v", err)
	}
	aliasPath := filepath.Join(root, "usage-symlink.sqlite")
	if err := os.Symlink(targetPath, aliasPath); err != nil {
		t.Skipf("create valid-target database symlink: %v", err)
	}

	lock, err := Acquire(aliasPath)
	if lock != nil || err == nil {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("valid-target symlink lock = %#v err=%v, want explicit rejection", lock, err)
	}
	if !errors.Is(err, ErrSymlinkedDatabase) {
		t.Fatalf("valid-target symlink err = %v, want errors.Is(..., ErrSymlinkedDatabase)", err)
	}
	if got := ClassifyError(err); got != LockErrorInvalid {
		t.Fatalf("ClassifyError(valid-target symlink) = %q, want %q", got, LockErrorInvalid)
	}
	if strings.Contains(err.Error(), "dangling") {
		t.Fatalf("valid-target symlink error mislabeled as dangling: %v", err)
	}
}

func TestAcquireSerializesHardLinkedDatabasePaths(t *testing.T) {
	root := t.TempDir()
	realPath := filepath.Join(root, "usage.sqlite")
	if err := os.WriteFile(realPath, nil, 0o600); err != nil {
		t.Fatalf("create database file: %v", err)
	}
	aliasPath := filepath.Join(root, "usage-alias.sqlite")
	if err := os.Link(realPath, aliasPath); err != nil {
		t.Skipf("create database hard link: %v", err)
	}
	first, err := Acquire(realPath)
	if first != nil || !errors.Is(err, ErrHardLinked) {
		t.Fatalf("hard-linked database lock = %#v err=%v, want ErrHardLinked", first, err)
	}
	second, err := Acquire(aliasPath)
	if second != nil || !errors.Is(err, ErrHardLinked) {
		t.Fatalf("hard-link alias lock = %#v err=%v, want ErrHardLinked", second, err)
	}
}

func TestSourceFencesPreserveTheMarkerModeUntilTheOwnerTightensIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.sqlite")
	if err := os.WriteFile(path, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := path + ".manager.lock"
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(marker, 0o644); err != nil {
		t.Fatal(err)
	}
	modeOf := func() os.FileMode {
		t.Helper()
		info, err := os.Lstat(marker)
		if err != nil {
			t.Fatalf("stat marker: %v", err)
		}
		return info.Mode().Perm()
	}

	if err := ProbeExisting(path); err != nil {
		t.Fatalf("ProbeExisting: %v", err)
	}
	roLock, err := AcquireExistingReadOnly(path)
	if err != nil {
		t.Fatalf("AcquireExistingReadOnly: %v", err)
	}
	if err := roLock.Close(); err != nil {
		t.Fatalf("close roLock: %v", err)
	}
	shared, err := AcquireExistingShared(path)
	if err != nil {
		t.Fatalf("AcquireExistingShared: %v", err)
	}
	if err := shared.Close(); err != nil {
		t.Fatalf("close shared: %v", err)
	}
	// The read-only paths observe a source this process does not own, so none of
	// them may change the marker.
	if runtime.GOOS != "windows" && modeOf() != 0o644 {
		t.Fatalf("read-only paths modified marker mode to %#04o, want 0644", modeOf())
	}

	rwLock, err := AcquireExisting(path)
	if err != nil {
		t.Fatalf("AcquireExisting: %v", err)
	}
	// A fence that may then be refused must still leave the marker as it found it:
	// only an admitted owner asks for the owner-only mode.
	if runtime.GOOS != "windows" && modeOf() != 0o644 {
		_ = rwLock.Close()
		t.Fatalf("AcquireExisting modified marker mode to %#04o, want 0644", modeOf())
	}
	if err := rwLock.Tighten(); err != nil {
		_ = rwLock.Close()
		t.Fatalf("Tighten: %v", err)
	}
	if runtime.GOOS != "windows" && modeOf() != 0o600 {
		_ = rwLock.Close()
		t.Fatalf("Tighten marker mode = %#04o, want 0600", modeOf())
	}
	if err := rwLock.Close(); err != nil {
		t.Fatalf("close rwLock: %v", err)
	}
}

func TestAcquireExistingSharedAdmitsConcurrentObserversAndExcludesWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	if err := os.WriteFile(path, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".manager.lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}

	first, err := AcquireExistingShared(path)
	if err != nil {
		t.Fatalf("first shared hold: %v", err)
	}
	defer func() { _ = first.Close() }()
	second, err := AcquireExistingShared(path)
	if err != nil {
		t.Fatalf("two observers of one stopped source refused each other: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close the second hold: %v", err)
	}
	// The shared hold is a fence against a live writer, not a reader lock for it.
	if writer, err := AcquireExisting(path); writer != nil || !errors.Is(err, ErrLocked) {
		if writer != nil {
			_ = writer.Close()
		}
		t.Fatalf("an exclusive fence was taken while a shared hold was open: lock=%v err=%v", writer, err)
	}
}

func TestClassifyErrorSentinelsAndWrappedChains(t *testing.T) {
	if got := ClassifyError(nil); got != "" {
		t.Fatalf("ClassifyError(nil) = %q, want empty", got)
	}
	cases := []struct {
		name string
		err  error
		want LockErrorKind
	}{
		{name: "locked", err: fmt.Errorf("wrap: %w", ErrLocked), want: LockErrorLocked},
		{name: "permission", err: fmt.Errorf("wrap: %w", os.ErrPermission), want: LockErrorPermissionDenied},
		{name: "symlinked_db", err: fmt.Errorf("wrap: %w", ErrSymlinkedDatabase), want: LockErrorInvalid},
		{name: "hard_linked", err: fmt.Errorf("wrap: %w", ErrHardLinked), want: LockErrorInvalid},
		{name: "invalid_lock", err: fmt.Errorf("wrap: %w", ErrInvalidLockFile), want: LockErrorInvalid},
		{name: "not_exist", err: fmt.Errorf("wrap: %w", os.ErrNotExist), want: LockErrorNotFound},
		{name: "no_existing_lock", err: fmt.Errorf("wrap: %w", ErrNoExistingLock), want: LockErrorNotFound},
		{name: "other", err: errors.New("unexpected lock failure"), want: LockErrorOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyError(tc.err); got != tc.want {
				t.Fatalf("ClassifyError(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestAcquireAndExistingPathsRejectInvalidLockTargetsWithoutModifyingThem(t *testing.T) {
	t.Run("symlink_lock_path", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX O_NOFOLLOW symlink semantics are Unix-specific")
		}
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		target := filepath.Join(dir, "real-target")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		lockPath := dbPath + ".manager.lock"
		if err := os.Symlink(target, lockPath); err != nil {
			t.Skip(err)
		}

		if lock, err := Acquire(dbPath); lock != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			if lock != nil {
				_ = lock.Close()
			}
			t.Fatalf("Acquire on symlink lock = (%v, %v), want ErrInvalidLockFile/LockErrorInvalid", lock, err)
		}
		if lock, err := AcquireExisting(dbPath); lock != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			if lock != nil {
				_ = lock.Close()
			}
			t.Fatalf("AcquireExisting on symlink lock = (%v, %v), want ErrInvalidLockFile", lock, err)
		}
		if err := ProbeExisting(dbPath); !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			t.Fatalf("ProbeExisting on symlink lock = %v, want ErrInvalidLockFile", err)
		}
		if receipt, err := ObserveFreshReceipt(dbPath); receipt != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			t.Fatalf("ObserveFreshReceipt on symlink lock = (%v, %v), want ErrInvalidLockFile", receipt, err)
		}
		// Symlink and its target must remain intact.
		if info, err := os.Lstat(lockPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("lock symlink was modified or removed: info=%v err=%v", info, err)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
			t.Fatalf("symlink target was modified: data=%q err=%v", string(data), err)
		}
	})

	t.Run("directory_lock_path", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		lockPath := dbPath + ".manager.lock"
		if err := os.Mkdir(lockPath, 0o700); err != nil {
			t.Fatal(err)
		}

		lock, err := Acquire(dbPath)
		if lock != nil || err == nil {
			if lock != nil {
				_ = lock.Close()
			}
			t.Fatalf("Acquire accepted directory at lock path: lock=%v err=%v", lock, err)
		}
		if runtime.GOOS != "windows" && (!errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid) {
			t.Fatalf("Acquire on directory lock = %v (kind=%q), want ErrInvalidLockFile/LockErrorInvalid", err, ClassifyError(err))
		}
		if err := ProbeExisting(dbPath); !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			t.Fatalf("ProbeExisting on directory lock = %v, want ErrInvalidLockFile", err)
		}
		if info, statErr := os.Lstat(lockPath); statErr != nil || !info.IsDir() {
			t.Fatalf("directory at lock path was removed or altered: info=%v err=%v", info, statErr)
		}
	})

	t.Run("unix_socket_lock_path", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix domain socket lock path test is Unix-specific")
		}
		// Use /tmp directly so sun_path stays well under the 104-byte Unix socket limit.
		sockDir, err := os.MkdirTemp("/tmp", "cpamp-pl-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

		dbPath := filepath.Join(sockDir, "u.sqlite")
		lockPath := dbPath + ".manager.lock"
		ln, err := net.Listen("unix", lockPath)
		if err != nil {
			t.Skipf("listen unix socket: %v", err)
		}
		defer func() { _ = ln.Close() }()

		if lock, err := Acquire(dbPath); lock != nil || !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			if lock != nil {
				_ = lock.Close()
			}
			t.Fatalf("Acquire on unix socket lock = (%v, %v), want ErrInvalidLockFile/LockErrorInvalid", lock, err)
		}
		if err := ProbeExisting(dbPath); !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
			t.Fatalf("ProbeExisting on unix socket lock = %v, want ErrInvalidLockFile", err)
		}
	})
}

func TestAcquireFailsClosedOnUnwritableExistingLockWithoutReplacingIt(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires non-root Unix caller to observe EACCES on 0400 lock file")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lockPath := dbPath + ".manager.lock"
	if err := os.WriteFile(lockPath, []byte("sentinel"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath, 0o400); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	lock, err := Acquire(dbPath)
	if lock != nil || err == nil {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("Acquire succeeded on unwritable 0400 lock file: lock=%v err=%v", lock, err)
	}
	if !errors.Is(err, os.ErrPermission) || ClassifyError(err) != LockErrorPermissionDenied {
		t.Fatalf("Acquire on 0400 lock = %v (kind=%q), want os.ErrPermission/LockErrorPermissionDenied", err, ClassifyError(err))
	}
	after, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatalf("unwritable lock file was removed: %v", err)
	}
	if !os.SameFile(before, after) || after.Mode().Perm() != 0o400 || after.Size() != before.Size() {
		t.Fatalf("unwritable lock file was altered: before=%v after=%v", before.Mode(), after.Mode())
	}
}

func TestValidateReturnsErrInvalidLockFileWhenLockReplaced(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lock, err := Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	if err := os.Rename(lock.Path(), lock.Path()+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock.Path(), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}

	err = lock.Validate()
	if !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		t.Fatalf("Validate after replacement = %v (kind=%q), want ErrInvalidLockFile/LockErrorInvalid", err, ClassifyError(err))
	}
}

func TestAcquireNewCleansUpCreatedMarkerWhenValidationFails(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	aliasPath := filepath.Join(dir, "usage-alias.sqlite")
	if err := os.Link(dbPath, aliasPath); err != nil {
		t.Skipf("create hard link: %v", err)
	}

	lock, err := AcquireNew(dbPath)
	if lock != nil || !errors.Is(err, ErrHardLinked) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("AcquireNew on hard-linked db = (%v, %v), want ErrHardLinked", lock, err)
	}
	if _, statErr := os.Lstat(dbPath + ".manager.lock"); !os.IsNotExist(statErr) {
		t.Fatalf("failed AcquireNew left orphan lock marker: statErr=%v", statErr)
	}
}

func TestAcquireHandlesConcurrentFirstCreationWithoutSpuriousErrors(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")

	const contenders = 16
	start := make(chan struct{})
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		winners []*Lock
		errs    []error
	)
	for range contenders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			lock, err := Acquire(dbPath)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			} else {
				winners = append(winners, lock)
			}
		}()
	}
	close(start)
	wg.Wait()
	defer func() {
		for _, lock := range winners {
			_ = lock.Close()
		}
	}()

	if len(winners) != 1 {
		t.Fatalf("winners = %d, want 1 (errs=%v)", len(winners), errs)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrLocked) || ClassifyError(err) != LockErrorLocked {
			t.Fatalf("contender error = %v (kind=%q), want ErrLocked/LockErrorLocked", err, ClassifyError(err))
		}
	}
}

func TestAcquireTightensLooseModeAndKeepsTightMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are Unix-specific")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lockPath := dbPath + ".manager.lock"
	if err := os.WriteFile(lockPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath, 0o644); err != nil {
		t.Fatal(err)
	}

	first, err := Acquire(dbPath)
	if err != nil {
		t.Fatalf("Acquire loose marker: %v", err)
	}
	if info, err := os.Lstat(lockPath); err != nil || info.Mode().Perm() != 0o600 {
		_ = first.Close()
		t.Fatalf("mode after first Acquire = %v err=%v, want 0600", info, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-acquiring an already-0600 marker succeeds cleanly as a no-op in tightenLockFile.
	second, err := Acquire(dbPath)
	if err != nil {
		t.Fatalf("Acquire tight marker: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateDetectsInPlaceLockInodeReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("in-place truncation of a held lock file requires POSIX rename semantics")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	lock, err := Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	// Replacing the marker by rename gives it a new inode while the held
	// descriptor still points at the old one.
	if err := os.Rename(lock.Path(), lock.Path()+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock.Path(), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lock.Validate(); !errors.Is(err, ErrInvalidLockFile) || ClassifyError(err) != LockErrorInvalid {
		t.Fatalf("Validate after in-place replacement = %v, want ErrInvalidLockFile/LockErrorInvalid", err)
	}

	// Truncating the same inode in place keeps the identity and must still
	// validate: the fence is about the file, not its contents.
	dir2 := t.TempDir()
	dbPath2 := filepath.Join(dir2, "usage.sqlite")
	lock2, err := Acquire(dbPath2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock2.Close() }()
	if err := os.Truncate(lock2.Path(), 0); err != nil {
		t.Fatal(err)
	}
	if err := lock2.Validate(); err != nil {
		t.Fatalf("Validate after in-place truncation of the same inode: %v", err)
	}
}
