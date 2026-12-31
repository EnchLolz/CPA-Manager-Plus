package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

// TestPathWithinTreatsTheFilesystemRootAsAParent pins the containment rule the
// snapshot exclusion rests on. The root's canonical spelling is the separator
// alone, so a prefix built by appending a separator there becomes "//", which no
// cleaned path starts with: every descendant of "/" was reported as outside it,
// and a source root configured as "/" let the whole database copy land inside
// the tree it was meant to preserve. Equal paths, a parent already ending in a
// separator, and a sibling whose name merely starts with the parent's are the
// other boundaries of the same comparison.
func TestPathWithinTreatsTheFilesystemRootAsAParent(t *testing.T) {
	separator := string(filepath.Separator)
	root := separator
	nested := filepath.Join(root, "a", "b", "c")
	sibling := filepath.Join(root, "ab")

	for _, testCase := range []struct {
		name   string
		child  string
		parent string
		want   bool
	}{
		{name: "equal paths", child: nested, parent: nested, want: true},
		{name: "filesystem root itself", child: root, parent: root, want: true},
		{name: "descendant of the filesystem root", child: nested, parent: root, want: true},
		{name: "deep descendant", child: nested, parent: filepath.Join(root, "a", "b"), want: true},
		{name: "sibling with the parent as a name prefix", child: sibling, parent: filepath.Join(root, "a"), want: false},
		{name: "parent with a trailing separator", child: nested, parent: filepath.Join(root, "a") + separator, want: true},
		{name: "child with a trailing separator", child: nested + separator, parent: root, want: true},
		{name: "root is not under a child", child: filepath.Join(root, "a"), parent: nested, want: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := pathWithin(testCase.child, testCase.parent); got != testCase.want {
				t.Fatalf("pathWithin(%q, %q) = %t, want %t", testCase.child, testCase.parent, got, testCase.want)
			}
		})
	}
}

func TestOpenSnapshotImmutableDirectOpenWALFreeAndReadOnlyDir(t *testing.T) {
	fixture := newSourceFixture(t, nil)
	dbPath := filepath.Join(fixture.root, databaseFileName)
	scratchDir := canonicalTempDir(t)

	// 0-byte WAL is safe for immutable=1 direct open.
	zeroWAL := dbPath + "-wal"
	if err := os.WriteFile(zeroWAL, nil, 0o600); err != nil {
		t.Fatalf("seed zero-byte wal: %v", err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(fixture.root, 0o555); err != nil {
			t.Fatalf("chmod read-only source dir: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(fixture.root, 0o700) })
	}

	snap, err := OpenSnapshot(context.Background(), dbPath, scratchDir)
	if err != nil {
		t.Fatalf("OpenSnapshot on WAL-free read-only dir: %v", err)
	}
	if !snap.Immutable() {
		_ = snap.Close()
		t.Fatal("expected OpenSnapshot to use mode=ro&immutable=1 direct open")
	}
	if snap.Dir() != "" || snap.Bytes() != 0 {
		_ = snap.Close()
		t.Fatalf("immutable snapshot allocated scratch: Dir=%q Bytes=%d", snap.Dir(), snap.Bytes())
	}
	var one int
	if err := snap.DB().QueryRow(`SELECT 1`).Scan(&one); err != nil || one != 1 {
		_ = snap.Close()
		t.Fatalf("query immutable snapshot: one=%d err=%v", one, err)
	}
	if _, statErr := os.Lstat(dbPath + "-shm"); !os.IsNotExist(statErr) {
		_ = snap.Close()
		t.Fatalf("immutable open created -shm beside read-only source: err=%v", statErr)
	}
	if err := snap.Close(); err != nil {
		t.Fatalf("snap.Close: %v", err)
	}
	entries, err := os.ReadDir(scratchDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratchDir retained entries after immutable open: %v/%v", entries, err)
	}
}

func TestOpenSnapshotNonEmptyWALAlwaysUsesScratchCopy(t *testing.T) {
	root := canonicalTempDir(t)
	dbPath := filepath.Join(root, databaseFileName)
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('from-wal')`); err != nil {
		_ = writer.Close()
		t.Fatalf("seed WAL row: %v", err)
	}
	// Copy the live -wal before closing so a non-empty uncheckpointed WAL remains on disk.
	walBytes, err := os.ReadFile(dbPath + "-wal")
	if err != nil || len(walBytes) == 0 {
		_ = writer.Close()
		t.Fatalf("expected non-empty -wal, len=%d err=%v", len(walBytes), err)
	}
	mainBytes, err := os.ReadFile(dbPath)
	if err != nil {
		_ = writer.Close()
		t.Fatalf("read main db: %v", err)
	}
	_ = writer.Close()

	walRoot := canonicalTempDir(t)
	walDB := filepath.Join(walRoot, databaseFileName)
	if err := os.WriteFile(walDB, mainBytes, 0o600); err != nil {
		t.Fatalf("write main db: %v", err)
	}
	if err := os.WriteFile(walDB+"-wal", walBytes, 0o600); err != nil {
		t.Fatalf("write wal: %v", err)
	}

	scratchDir := canonicalTempDir(t)
	snap, err := OpenSnapshot(context.Background(), walDB, scratchDir)
	if err != nil {
		t.Fatalf("OpenSnapshot with non-empty WAL: %v", err)
	}
	defer func() { _ = snap.Close() }()
	if snap.Immutable() {
		t.Fatal("OpenSnapshot used immutable=1 despite non-empty -wal")
	}
	if snap.Dir() == "" || snap.Bytes() <= 0 {
		t.Fatalf("non-empty WAL snapshot Dir=%q Bytes=%d, want private scratch copy", snap.Dir(), snap.Bytes())
	}
	var got string
	if err := snap.DB().QueryRow(`SELECT v FROM t`).Scan(&got); err != nil || got != "from-wal" {
		t.Fatalf("read WAL row from scratch snapshot: got=%q err=%v", got, err)
	}
}

func TestOpenSnapshotActiveWriterLockFallsBackToScratchCopy(t *testing.T) {
	fixture := newSourceFixture(t, nil)
	dbPath := filepath.Join(fixture.root, databaseFileName)
	lock, err := processlock.AcquireExisting(dbPath)
	if err != nil {
		t.Fatalf("AcquireExisting: %v", err)
	}
	defer func() { _ = lock.Close() }()

	scratchDir := canonicalTempDir(t)
	snap, err := OpenSnapshot(context.Background(), dbPath, scratchDir)
	if err != nil {
		t.Fatalf("OpenSnapshot with active writer lock: %v", err)
	}
	defer func() { _ = snap.Close() }()
	if snap.Immutable() {
		t.Fatal("OpenSnapshot must fall back to scratch copy when an active writer holds the lock")
	}
	if snap.Dir() == "" || snap.Bytes() <= 0 {
		t.Fatalf("fallback snapshot Dir=%q Bytes=%d, want private scratch copy", snap.Dir(), snap.Bytes())
	}
}

func TestOpenSnapshotImmutableDetectsChangeBeforeClose(t *testing.T) {
	fixture := newSourceFixture(t, nil)
	dbPath := filepath.Join(fixture.root, databaseFileName)
	snap, err := OpenSnapshot(context.Background(), dbPath, canonicalTempDir(t))
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	if !snap.Immutable() {
		_ = snap.Close()
		t.Fatal("expected immutable direct open")
	}
	// Mutate source while snapshot handle is open.
	if err := os.WriteFile(dbPath+"-wal", []byte("late-wal-bytes"), 0o600); err != nil {
		_ = snap.Close()
		t.Fatalf("write late wal: %v", err)
	}
	closeErr := snap.Close()
	if !errors.Is(closeErr, ErrSourceChanged) {
		t.Fatalf("snap.Close error = %v, want ErrSourceChanged", closeErr)
	}
}

func TestOpenSnapshotImmutableHoldsSharedLockBlockingConcurrentAcquire(t *testing.T) {
	fixture := newSourceFixture(t, nil)
	dbPath := filepath.Join(fixture.root, databaseFileName)
	scratchDir := canonicalTempDir(t)

	snap1, err := OpenSnapshot(context.Background(), dbPath, scratchDir)
	if err != nil {
		t.Fatalf("OpenSnapshot 1: %v", err)
	}
	if !snap1.Immutable() {
		_ = snap1.Close()
		t.Fatal("expected unfenced OpenSnapshot with existing marker to use immutable=1 with shared lock")
	}

	// Concurrent exclusive Acquire must fail with ErrLocked while immutable snapshot is open.
	if lock, lockErr := processlock.Acquire(dbPath); !errors.Is(lockErr, processlock.ErrLocked) {
		if lock != nil {
			_ = lock.Close()
		}
		_ = snap1.Close()
		t.Fatalf("processlock.Acquire while immutable snapshot open = (%v, %v), want ErrLocked", lock, lockErr)
	}

	// A second concurrent unfenced OpenSnapshot may share the read-only fence.
	snap2, err := OpenSnapshot(context.Background(), dbPath, scratchDir)
	if err != nil {
		_ = snap1.Close()
		t.Fatalf("concurrent OpenSnapshot 2: %v", err)
	}
	if !snap2.Immutable() {
		_ = snap2.Close()
		_ = snap1.Close()
		t.Fatal("expected concurrent OpenSnapshot 2 to share immutable=1 fence")
	}
	if err := snap2.Close(); err != nil {
		_ = snap1.Close()
		t.Fatalf("snap2.Close: %v", err)
	}
	if err := snap1.Close(); err != nil {
		t.Fatalf("snap1.Close: %v", err)
	}

	// After both snapshots close, exclusive Acquire succeeds again.
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatalf("processlock.Acquire after snapshots closed: %v", err)
	}
	_ = lock.Close()
}

func TestOpenSnapshotFallbackWhenNoLockOrChangeStampUnavailable(t *testing.T) {
	t.Run("missing lock marker falls back to private scratch copy", func(t *testing.T) {
		root := canonicalTempDir(t)
		dbPath := filepath.Join(root, databaseFileName)
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE t (v INT); INSERT INTO t VALUES (1)`); err != nil {
			_ = db.Close()
			t.Fatalf("seed db: %v", err)
		}
		_ = db.Close()

		snap, err := OpenSnapshot(context.Background(), dbPath, canonicalTempDir(t))
		if err != nil {
			t.Fatalf("OpenSnapshot without lock marker: %v", err)
		}
		defer func() { _ = snap.Close() }()
		if snap.Immutable() {
			t.Fatal("unfenced OpenSnapshot without .cpamp.lock must fall back to scratch copy")
		}
		if snap.Dir() == "" || snap.Bytes() <= 0 {
			t.Fatalf("fallback snapshot Dir=%q Bytes=%d, want non-empty scratch copy", snap.Dir(), snap.Bytes())
		}
	})

	t.Run("unavailable changeStamp falls back to private scratch copy", func(t *testing.T) {
		fixture := newSourceFixture(t, nil)
		dbPath := filepath.Join(fixture.root, databaseFileName)
		prev := snapshotChangeStamp
		snapshotChangeStamp = func(string) (string, error) {
			return "", copyinmarker.ErrChangeStampUnavailable
		}
		t.Cleanup(func() { snapshotChangeStamp = prev })

		snap, err := OpenSnapshot(context.Background(), dbPath, canonicalTempDir(t))
		if err != nil {
			t.Fatalf("OpenSnapshot with unavailable changeStamp: %v", err)
		}
		defer func() { _ = snap.Close() }()
		if snap.Immutable() {
			t.Fatal("OpenSnapshot with ErrChangeStampUnavailable must fall back to scratch copy")
		}
		if snap.Dir() == "" || snap.Bytes() <= 0 {
			t.Fatalf("fallback snapshot Dir=%q Bytes=%d, want non-empty scratch copy", snap.Dir(), snap.Bytes())
		}
	})
}

func TestReadRecordFromSnapshotAndPreflightRejectMutationBeforeClose(t *testing.T) {
	t.Run("ReadRecordFromSnapshot retries when immutable file mutates before Close", func(t *testing.T) {
		fixture := newSourceFixture(t, nil)
		dbPath := filepath.Join(fixture.root, databaseFileName)
		prev := snapshotChangeStamp
		calls := 0
		snapshotChangeStamp = func(path string) (string, error) {
			stamp, err := prev(path)
			if err != nil {
				return "", err
			}
			if path == dbPath {
				calls++
				// Open captures calls==1 (before) and calls==2 (after open), then Close sees calls==3 (drift -> ErrSourceChanged).
				// Retry attempt 2 sees stable stamps (calls==4, 5, 6) and succeeds.
				if calls == 3 {
					return stamp + ":mutated-before-close", nil
				}
			}
			return stamp, nil
		}
		t.Cleanup(func() { snapshotChangeStamp = prev })

		_, _, err := ReadRecordFromSnapshot(context.Background(), dbPath, canonicalTempDir(t))
		if err != nil {
			t.Fatalf("ReadRecordFromSnapshot should retry and succeed on transient close drift: %v", err)
		}
		if calls < 6 {
			t.Fatalf("expected retry after Close ErrSourceChanged (at least 6 changeStamp calls), got %d", calls)
		}
	})

	t.Run("ReadRecordFromSnapshot returns ErrSourceChanged when mutation persists across retries", func(t *testing.T) {
		fixture := newSourceFixture(t, nil)
		dbPath := filepath.Join(fixture.root, databaseFileName)
		prev := snapshotChangeStamp
		calls := 0
		snapshotChangeStamp = func(path string) (string, error) {
			stamp, err := prev(path)
			if err != nil {
				return "", err
			}
			if path == dbPath {
				calls++
				// Every 3rd call is Snapshot.Close(), simulating persistent concurrent mutation.
				if calls%3 == 0 {
					return stamp + ":drifted", nil
				}
			}
			return stamp, nil
		}
		t.Cleanup(func() { snapshotChangeStamp = prev })

		_, _, err := ReadRecordFromSnapshot(context.Background(), dbPath, canonicalTempDir(t))
		if !errors.Is(err, ErrSourceChanged) {
			t.Fatalf("ReadRecordFromSnapshot error = %v, want ErrSourceChanged", err)
		}
	})

	t.Run("Preflight rejects source mutation occurring during parity query before Close", func(t *testing.T) {
		fixture := newSourceFixture(t, nil)
		dbPath := filepath.Join(fixture.root, databaseFileName)
		report, err := Preflight(context.Background(), Options{
			LegacyRoot: fixture.root,
			ScratchDir: canonicalTempDir(t),
			observe: func(step string) {
				if step == observationParity {
					_ = os.WriteFile(dbPath+"-wal", []byte("late-wal-during-parity"), 0o600)
				}
			},
		})
		if err != nil {
			t.Fatalf("Preflight returned unexpected error: %v", err)
		}
		if report.Ready {
			t.Fatalf("Preflight report.Ready = true despite mutation before Close, want false (checks=%+v)", report.Checks)
		}
		foundCode := false
		for _, code := range report.Blocked {
			if code == CodeSourceChanged {
				foundCode = true
				break
			}
		}
		if !foundCode {
			t.Fatalf("Preflight blocked codes = %v, want %s", report.Blocked, CodeSourceChanged)
		}
	})
}

func TestSnapshotBytesMatchesCompactedZeroByteWALDirectory(t *testing.T) {
	// Build a 0-byte main DB + multi-overwrite WAL where WAL bytes greatly exceed
	// the compacted post-checkpoint DB size.
	srcDir := canonicalTempDir(t)
	srcDB := filepath.Join(srcDir, databaseFileName)
	writer, err := sql.Open("sqlite", srcDB)
	if err != nil {
		t.Fatalf("open sqlite writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE kv (k INT PRIMARY KEY, v TEXT)`); err != nil {
		_ = writer.Close()
		t.Fatalf("create table: %v", err)
	}
	// Overwrite the same single row 80 times so the uncheckpointed WAL accumulates
	// many redundant frames while the compacted DB remains only a couple of pages.
	payload := make([]byte, 3000)
	for i := range payload {
		payload[i] = 'a'
	}
	for i := 0; i < 80; i++ {
		payload[0] = byte('a' + (i % 26))
		if _, err := writer.Exec(`INSERT OR REPLACE INTO kv (k, v) VALUES (1, ?)`, string(payload)); err != nil {
			_ = writer.Close()
			t.Fatalf("overwrite row %d: %v", i, err)
		}
	}
	walBytes, err := os.ReadFile(srcDB + "-wal")
	if err != nil || len(walBytes) == 0 {
		_ = writer.Close()
		t.Fatalf("read uncheckpointed wal: len=%d err=%v", len(walBytes), err)
	}
	_ = writer.Close()

	zeroRoot := canonicalTempDir(t)
	zeroDB := filepath.Join(zeroRoot, databaseFileName)
	if err := os.WriteFile(zeroDB, nil, 0o600); err != nil {
		t.Fatalf("write 0-byte main db: %v", err)
	}
	if err := os.WriteFile(zeroDB+"-wal", walBytes, 0o600); err != nil {
		t.Fatalf("write wal: %v", err)
	}

	snap, err := OpenSnapshot(context.Background(), zeroDB, canonicalTempDir(t))
	if err != nil {
		t.Fatalf("OpenSnapshot zero-byte WAL: %v", err)
	}
	defer func() { _ = snap.Close() }()
	if snap.Immutable() {
		t.Fatal("zero-byte DB + WAL must use scratch copy")
	}

	entries, err := os.ReadDir(snap.Dir())
	if err != nil {
		t.Fatalf("ReadDir snapshot dir: %v", err)
	}
	var measured int64
	for _, entry := range entries {
		info, statErr := entry.Info()
		if statErr == nil && info.Mode().IsRegular() {
			measured += info.Size()
		}
	}
	if measured >= int64(len(walBytes)) {
		t.Fatalf("expected compacted directory (%d bytes) to be smaller than pre-compaction WAL (%d bytes)", measured, len(walBytes))
	}
	if got := snap.Bytes(); got != measured {
		t.Fatalf("snap.Bytes() = %d, want exact post-checkpoint directory byte total %d (raw WAL was %d)", got, measured, len(walBytes))
	}
}
