package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInspectInitializedSourceColdAndInPlaceWALWitness(t *testing.T) {
	ctx := context.Background()
	requiredTables := []string{"settings", "usage_events", "gateway_source_binding_revision"}

	t.Run("cold-owned-source-skips-history-and-creates-no-shm", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		db, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		lock, err := processlock.Acquire(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		paths := InspectionPaths{
			Database: dbPath,
			DataKey:  filepath.Join(dir, "data.key"),
			Archives: filepath.Join(dir, "usage-archives"),
		}
		dbBefore := walInPlaceTestDigest(t, dbPath)
		verifyCalled := false
		result, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:    lock,
			RequiredTables: requiredTables,
		}, func(ctx context.Context, conn *sql.DB, inspected *LegacyInspection) error {
			verifyCalled = true
			if inspected.SQLite != "observed" || len(inspected.Tables) != len(requiredTables) {
				t.Fatalf("unexpected bounded schema inspection: sqlite=%q tables=%d", inspected.SQLite, len(inspected.Tables))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("InspectInitializedSource cold: %v", err)
		}
		if !verifyCalled {
			t.Fatal("verify callback did not run")
		}
		if result.Consistency != "manager-fenced-cold" || result.SQLite != "observed" {
			t.Fatalf("cold result consistency=%q sqlite=%q", result.Consistency, result.SQLite)
		}
		if result.History["migrations"] != "not-inspected" || result.History["archives"] != "not-inspected" {
			t.Fatalf("expected history not-inspected, got %v", result.History)
		}
		walInPlaceTestAssertNoSHM(t, dbPath)
		if after := walInPlaceTestDigest(t, dbPath); after != dbBefore {
			t.Fatal("cold initialized inspection changed database bytes")
		}
	})

	t.Run("inplace-wal-witness-skips-second-validation-and-revalidates-on-drift", func(t *testing.T) {
		dir, database, paths := walInPlaceTestCrashFixture(t)
		walInPlaceTestBlockTempStaging(t, dir)

		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		dbBefore := walInPlaceTestDigest(t, database)
		walBefore := walInPlaceTestDigest(t, database+"-wal")

		var validations int
		prevHook := beforeInitializedWALHeaderValidation
		beforeInitializedWALHeaderValidation = func() { validations++ }
		t.Cleanup(func() { beforeInitializedWALHeaderValidation = prevHook })

		walFixtureTables := []string{"settings", "usage_events"}
		// Without witness: validates WAL header once.
		result, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      walFixtureTables,
		}, nil)
		if err != nil {
			t.Fatalf("InspectInitializedSource without witness: %v", err)
		}
		if result.Consistency != "manager-fenced-wal-inplace" {
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", result.Consistency)
		}
		if !result.FreshOwnershipCheckpointPresent || !inspectionHasColumns(&result, "usage_events", "wal_only") {
			t.Fatalf("WAL-only schema/checkpoint not observed: checkpoint=%v tables=%+v", result.FreshOwnershipCheckpointPresent, result.Tables)
		}
		if validations != 1 {
			t.Fatalf("wal validations without witness = %d, want 1", validations)
		}
		// Prepare the WAL file before minting the witness so Windows pins
		// ChangeTime into the past and Unix normalizes stored mtime precision
		// before baseline metadata is captured.
		walOrigInfo, walOrigStamp := prepareInPlaceRewrite(t, database+"-wal")
		// With matching witness minted by ValidateWALHeaderWithWitness: skips
		// redundant WAL header scan.
		witness, err := ValidateWALHeaderWithWitness(database)
		if err != nil {
			t.Fatalf("ValidateWALHeaderWithWitness: %v", err)
		}
		validations = 0
		result, err = InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      walFixtureTables,
			ValidatedWALWitness: witness,
		}, nil)
		if err != nil {
			t.Fatalf("InspectInitializedSource with matching witness: %v", err)
		}
		if result.Consistency != "manager-fenced-wal-inplace" {
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", result.Consistency)
		}
		if validations != 0 {
			t.Fatalf("wal validations with matching witness = %d, want 0", validations)
		}

		// Verify DB and WAL bytes stayed untouched.
		if after := walInPlaceTestDigest(t, database); after != dbBefore {
			t.Fatal("database bytes changed during in-place initialized inspection")
		}
		if after := walInPlaceTestDigest(t, database+"-wal"); after != walBefore {
			t.Fatal("WAL bytes changed during in-place initialized inspection")
		}

		// Rewrite the WAL in place with the exact same byte length and restored
		// mtime, then remove -shm: change-stamp movement must invalidate the
		// witness and force re-validation before any SQLite open or -shm creation.
		if err := os.Remove(database + "-shm"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, database+"-wal", walOrigInfo, walOrigStamp, func(b []byte) {
			b[32+16] ^= 0xff
		}); err != nil {
			t.Fatal(err)
		}
		validations = 0
		_, err = InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      walFixtureTables,
			ValidatedWALWitness: witness,
		}, nil)
		if !errors.Is(err, ErrInitializedInspectionFallback) {
			t.Fatalf("corrupt WAL with same-size restored-mtime rewrite err = %v, want %v", err, ErrInitializedInspectionFallback)
		}
		if validations != 1 {
			t.Fatalf("wal validations after same-size rewrite = %d, want 1", validations)
		}
		walInPlaceTestAssertNoSHM(t, database)
	})

	t.Run("non-empty-wal-without-inplace-and-rollback-journal-fall-back-without-touching-sidecars", func(t *testing.T) {
		dir, database, paths := walInPlaceTestCrashFixture(t)
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		// Non-empty WAL with AllowInPlaceWALRead=false falls back without creating -shm.
		_, err = InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: false,
			RequiredTables:      requiredTables,
		}, nil)
		if !errors.Is(err, ErrInitializedInspectionFallback) {
			t.Fatalf("disallowed in-place WAL err = %v, want %v", err, ErrInitializedInspectionFallback)
		}
		walInPlaceTestAssertNoSHM(t, database)

		// Non-empty rollback journal falls back without deleting live -journal.
		journalPath := database + "-journal"
		if err := os.WriteFile(journalPath, []byte("live rollback journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		journalBefore := walInPlaceTestDigest(t, journalPath)
		_, err = InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      requiredTables,
		}, nil)
		if !errors.Is(err, ErrInitializedInspectionFallback) {
			t.Fatalf("rollback journal err = %v, want %v", err, ErrInitializedInspectionFallback)
		}
		if after := walInPlaceTestDigest(t, journalPath); after != journalBefore {
			t.Fatal("rollback journal was modified")
		}
		_ = dir
	})

	t.Run("missing-required-table-falls-back", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "legacy.sqlite")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`create table settings (key text primary key, value text)`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		lock, err := processlock.Acquire(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		paths := InspectionPaths{Database: dbPath, DataKey: filepath.Join(dir, "data.key"), Archives: filepath.Join(dir, "usage-archives")}
		_, err = InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:    lock,
			RequiredTables: requiredTables,
		}, nil)
		if !errors.Is(err, ErrInitializedInspectionFallback) {
			t.Fatalf("legacy schema err = %v, want %v", err, ErrInitializedInspectionFallback)
		}
	})

	t.Run("source-mutation-during-callback-fallback-returns-change-error", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		db, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		lock, err := processlock.Acquire(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		paths := InspectionPaths{Database: dbPath, DataKey: filepath.Join(dir, "data.key"), Archives: filepath.Join(dir, "usage-archives")}
		result, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:    lock,
			RequiredTables: requiredTables,
		}, func(ctx context.Context, conn *sql.DB, inspected *LegacyInspection) error {
			if writeErr := os.WriteFile(paths.DataKey, []byte("mutated-mid-read"), 0o600); writeErr != nil {
				t.Fatalf("mutate source mid-read: %v", writeErr)
			}
			return ErrInitializedInspectionFallback
		})
		if err == nil || errors.Is(err, ErrInitializedInspectionFallback) || !strings.Contains(err.Error(), "source changed during inspection") {
			t.Fatalf("expected source changed error instead of fallback, got err=%v consistency=%q", err, result.Consistency)
		}
		if result.Consistency != "changed" {
			t.Fatalf("consistency = %q, want changed", result.Consistency)
		}
	})
}

func TestVerifyInspectionSourceUnchanged(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	paths := InspectionPaths{
		Database: dbPath,
		DataKey:  filepath.Join(dir, "data.key"),
		Archives: filepath.Join(dir, "usage-archives"),
	}
	before, err := InspectLegacySource(ctx, paths, InspectionOptions{SourceStopped: true})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	afterFiles, unchanged, err := VerifyInspectionSourceUnchanged(ctx, paths, before, lock)
	if err != nil || !unchanged || len(afterFiles) != len(before.Files) {
		t.Fatalf("VerifyInspectionSourceUnchanged unchanged=%v len=%d err=%v", unchanged, len(afterFiles), err)
	}

	// Canceled context fails immediately.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := VerifyInspectionSourceUnchanged(canceled, paths, before, lock); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}

	// Nil lock fails closed.
	if _, _, err := VerifyInspectionSourceUnchanged(ctx, paths, before, nil); err == nil {
		t.Fatal("expected error with nil lock")
	}

	// Newly appearing WAL file is detected as changed.
	if err := os.WriteFile(dbPath+"-wal", []byte("concurrent wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, unchanged, err := VerifyInspectionSourceUnchanged(ctx, paths, before, lock); err != nil || unchanged {
		t.Fatalf("expected WAL creation to mark source changed: unchanged=%v err=%v", unchanged, err)
	}
	if err := os.Remove(dbPath + "-wal"); err != nil {
		t.Fatal(err)
	}

	// Newly appearing data.key is detected as changed.
	if err := os.WriteFile(paths.DataKey, []byte("concurrent key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, unchanged, err := VerifyInspectionSourceUnchanged(ctx, paths, before, lock); err != nil || unchanged {
		t.Fatalf("expected data.key creation to mark source changed: unchanged=%v err=%v", unchanged, err)
	}
}

func sqlitePathChangeStamp(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	stamp, ok := fileChangeStampForPath(path, info)
	if !ok || stamp == "" {
		return "", errors.New("file change stamp unavailable")
	}
	return stamp, nil
}

func prepareInPlaceRewrite(t *testing.T, path string) (os.FileInfo, string) {
	t.Helper()
	if err := prepareDetectableRewrite(t, path, sqlitePathChangeStamp); err != nil {
		t.Fatalf("prepare detectable rewrite for %s: %v", path, err)
	}
	origInfo, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	origStamp, err := sqlitePathChangeStamp(path)
	if err != nil {
		t.Fatalf("baseline change stamp for %s: %v", path, err)
	}
	return origInfo, origStamp
}

func applyInPlaceRewriteKeepingSizeAndMTime(t *testing.T, path string, origInfo os.FileInfo, origStamp string, mutate func([]byte)) error {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	origLen := len(data)
	mutate(data)
	if len(data) != origLen {
		return fmt.Errorf("in-place mutation changed length %d -> %d", origLen, len(data))
	}
	return applyDetectableRewrite(t, path, origStamp, func() error {
		fd, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("open %s for in-place write: %w", path, err)
		}
		if _, err := fd.WriteAt(data, 0); err != nil {
			_ = fd.Close()
			return fmt.Errorf("write %s in place: %w", path, err)
		}
		if err := fd.Close(); err != nil {
			return fmt.Errorf("close %s: %w", path, err)
		}
		if err := os.Chtimes(path, origInfo.ModTime(), origInfo.ModTime()); err != nil {
			return fmt.Errorf("restore mtime on %s: %w", path, err)
		}
		return nil
	}, sqlitePathChangeStamp)
}

func TestFileChangeStampAndFailClosedWitnesses(t *testing.T) {
	ctx := context.Background()
	requiredTables := []string{"settings", "usage_events"}

	t.Run("platform-change-stamp-detects-same-size-restored-mtime-rewrite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "sample.bin")
		if err := os.WriteFile(path, []byte("0123456789abcdef"), 0o600); err != nil {
			t.Fatal(err)
		}
		beforeInfo, beforePathStamp := prepareInPlaceRewrite(t, path)
		fd, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		fdInfo, err := fd.Stat()
		if err != nil {
			_ = fd.Close()
			t.Fatal(err)
		}
		beforeFileStamp, ok := fileChangeStampForFile(fd, fdInfo)
		_ = fd.Close()
		if !ok || beforeFileStamp != beforePathStamp {
			t.Fatalf("fileChangeStampForFile = (%q, %v), want (%q, true)", beforeFileStamp, ok, beforePathStamp)
		}

		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, path, beforeInfo, beforePathStamp, func(b []byte) {
			b[0] ^= 0xff
		}); err != nil {
			t.Fatal(err)
		}

		afterInfo, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if afterInfo.Size() != beforeInfo.Size() || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
			t.Fatalf("expected identical size/mtime after in-place rewrite")
		}
		afterStamp, ok := fileChangeStampForPath(path, afterInfo)
		if !ok || afterStamp == "" {
			t.Fatalf("after fileChangeStampForPath = (%q, %v), want non-empty true", afterStamp, ok)
		}
		if sameRequiredChangeStamp(beforePathStamp, true, afterStamp, ok) {
			t.Fatalf("expected change stamp to advance after in-place rewrite with restored mtime: before=%q after=%q", beforePathStamp, afterStamp)
		}
	})
	t.Run("same-required-change-stamp-fails-closed-when-unavailable", func(t *testing.T) {
		if sameRequiredChangeStamp("", false, "", false) {
			t.Fatal("two unavailable change stamps must never compare equal")
		}
		if sameRequiredChangeStamp("1", true, "", false) || sameRequiredChangeStamp("", false, "1", true) {
			t.Fatal("one unavailable change stamp must never compare equal")
		}
		if sameRequiredChangeStamp("", true, "", true) {
			t.Fatal("empty change stamps must never compare equal")
		}
		if sameRequiredChangeStamp("1", true, "2", true) {
			t.Fatal("distinct change stamps must not compare equal")
		}
		if !sameRequiredChangeStamp("1", true, "1", true) {
			t.Fatal("identical non-empty available change stamps should compare equal")
		}
	})

	t.Run("unavailable-change-stamp-fails-closed-across-witness-stability-and-version", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		// First mint a valid witness and provisional inspection while change stamps work.
		validWitness, err := ValidateWALHeaderWithWitness(database)
		if err != nil || validWitness == nil {
			t.Fatalf("ValidateWALHeaderWithWitness valid: witness=%v err=%v", validWitness, err)
		}
		coldDir := t.TempDir()
		coldDB := filepath.Join(coldDir, "cold.sqlite")
		db, err := Open(coldDB)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		coldPaths := InspectionPaths{Database: coldDB, DataKey: filepath.Join(coldDir, "data.key"), Archives: filepath.Join(coldDir, "usage-archives")}
		beforeCold, err := InspectLegacySource(ctx, coldPaths, InspectionOptions{SourceStopped: true})
		if err != nil {
			t.Fatal(err)
		}
		coldLock, err := processlock.Acquire(coldDB)
		if err != nil {
			t.Fatal(err)
		}
		defer coldLock.Close()

		prevPathFn := resolveFileChangeStampForPath
		prevFileFn := resolveFileChangeStampForFile
		resolveFileChangeStampForPath = func(string, os.FileInfo) (string, bool) { return "", false }
		resolveFileChangeStampForFile = func(*os.File, os.FileInfo) (string, bool) { return "", false }
		t.Cleanup(func() {
			resolveFileChangeStampForPath = prevPathFn
			resolveFileChangeStampForFile = prevFileFn
		})

		// ValidateWALHeaderWithWitness must still validate bytes (err == nil)
		// while refusing to mint a reusable witness (witness == nil).
		nilWitness, err := ValidateWALHeaderWithWitness(database)
		if err != nil {
			t.Fatalf("ValidateWALHeaderWithWitness without change stamp unexpected err: %v", err)
		}
		if nilWitness != nil {
			t.Fatal("ValidateWALHeaderWithWitness minted reusable witness without reliable change stamp")
		}

		// CaptureObservedSourceVersion must fail closed.
		if _, err := CaptureObservedSourceVersion(database, paths.DataKey); err == nil {
			t.Fatal("CaptureObservedSourceVersion succeeded without change stamp")
		}

		// VerifyInspectionSourceUnchanged must fail closed (unchanged == false).
		if _, unchanged, err := VerifyInspectionSourceUnchanged(ctx, coldPaths, beforeCold, coldLock); err != nil || unchanged {
			t.Fatalf("VerifyInspectionSourceUnchanged without change stamp: unchanged=%v err=%v, want false/nil", unchanged, err)
		}

		// InspectInitializedSource must decline fast path when change stamps are unavailable.
		if _, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      requiredTables,
			ValidatedWALWitness: validWitness,
		}, nil); !errors.Is(err, ErrInitializedInspectionFallback) {
			t.Fatalf("InspectInitializedSource without change stamp err = %v, want %v", err, ErrInitializedInspectionFallback)
		}
		walInPlaceTestAssertNoSHM(t, database)
	})

	t.Run("validate-wal-header-with-witness-rejects-mid-validation-db-and-wal-drift", func(t *testing.T) {
		t.Run("wal-mutated-before-post-stat", func(t *testing.T) {
			_, database, _ := walInPlaceTestCrashFixture(t)
			origInfo, origStamp := prepareInPlaceRewrite(t, database+"-wal")
			var hookErr error
			prevHook := beforeWALValidationPostStat
			beforeWALValidationPostStat = func(dbPath string) {
				hookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, dbPath+"-wal", origInfo, origStamp, func(b []byte) {
					b[len(b)-1] ^= 0xff
				})
			}
			t.Cleanup(func() { beforeWALValidationPostStat = prevHook })

			witness, err := ValidateWALHeaderWithWitness(database)
			if hookErr != nil {
				t.Fatalf("WAL rewrite precondition failed: %v", hookErr)
			}
			if err == nil || !strings.Contains(err.Error(), "WAL changed during validation") {
				t.Fatalf("expected WAL drift error, got witness=%v err=%v", witness, err)
			}
			if witness != nil {
				t.Fatal("mid-validation WAL drift returned non-nil witness")
			}
		})

		t.Run("database-mutated-before-post-stat", func(t *testing.T) {
			_, database, _ := walInPlaceTestCrashFixture(t)
			origInfo, origStamp := prepareInPlaceRewrite(t, database)
			var hookErr error
			prevHook := beforeWALValidationPostStat
			beforeWALValidationPostStat = func(dbPath string) {
				hookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, dbPath, origInfo, origStamp, func(b []byte) {
					b[len(b)-1] ^= 0x01
				})
			}
			t.Cleanup(func() { beforeWALValidationPostStat = prevHook })

			witness, err := ValidateWALHeaderWithWitness(database)
			if hookErr != nil {
				t.Fatalf("database rewrite precondition failed: %v", hookErr)
			}
			if err == nil || !strings.Contains(err.Error(), "database changed during WAL validation") {
				t.Fatalf("expected database drift error, got witness=%v err=%v", witness, err)
			}
			if witness != nil {
				t.Fatal("mid-validation database drift returned non-nil witness")
			}
		})
	})
	t.Run("inspect-initialized-source-detects-mid-read-same-size-restored-mtime-change", func(t *testing.T) {
		for _, withWAL := range []bool{false, true} {
			name := "cold"
			if withWAL {
				name = "inplace-wal"
			}
			t.Run(name, func(t *testing.T) {
				var (
					database string
					paths    InspectionPaths
					lock     *processlock.Lock
					err      error
				)
				if withWAL {
					_, database, paths = walInPlaceTestCrashFixture(t)
					lock, err = processlock.AcquireExisting(database)
					if err != nil {
						t.Fatal(err)
					}
				} else {
					dir := t.TempDir()
					database = filepath.Join(dir, "usage.sqlite")
					db, openErr := Open(database)
					if openErr != nil {
						t.Fatal(openErr)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					paths = InspectionPaths{
						Database: database,
						DataKey:  filepath.Join(dir, "data.key"),
						Archives: filepath.Join(dir, "usage-archives"),
					}
					lock, err = processlock.Acquire(database)
					if err != nil {
						t.Fatal(err)
					}
				}
				defer lock.Close()
				if err := os.WriteFile(paths.DataKey, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
					t.Fatal(err)
				}
				origInfo, origStamp := prepareInPlaceRewrite(t, paths.DataKey)
				var hookErr error

				result, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
					ManagerLock:         lock,
					AllowInPlaceWALRead: withWAL,
					RequiredTables:      requiredTables,
				}, func(ctx context.Context, conn *sql.DB, inspected *LegacyInspection) error {
					hookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, paths.DataKey, origInfo, origStamp, func(b []byte) {
						b[0] ^= 0x0f
					})
					return nil
				})
				if hookErr != nil {
					t.Fatalf("data.key rewrite precondition failed: %v", hookErr)
				}
				if err == nil || !strings.Contains(err.Error(), "source changed") {
					t.Fatalf("same-size restored-mtime mid-read mutation was not rejected: err=%v consistency=%q", err, result.Consistency)
				}
				if result.Consistency != "changed" {
					t.Fatalf("consistency = %q, want changed", result.Consistency)
				}
			})
		}
	})

	t.Run("inspect-initialized-source-expected-version-rejects-db-wal-journal-or-datakey-drift", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		db, err := Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		paths := InspectionPaths{
			Database: dbPath,
			DataKey:  filepath.Join(dir, "data.key"),
			Archives: filepath.Join(dir, "usage-archives"),
		}
		if err := os.WriteFile(paths.DataKey, []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), 0o600); err != nil {
			t.Fatal(err)
		}
		origInfo, origStamp := prepareInPlaceRewrite(t, paths.DataKey)
		lock, err := processlock.Acquire(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		expectedVersion, err := CaptureObservedSourceVersion(dbPath, paths.DataKey)
		if err != nil {
			t.Fatalf("CaptureObservedSourceVersion: %v", err)
		}
		// Unchanged source succeeds.
		if _, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:     lock,
			RequiredTables:  requiredTables,
			ExpectedVersion: expectedVersion,
		}, nil); err != nil {
			t.Fatalf("InspectInitializedSource matching version: %v", err)
		}

		// Same-size restored-mtime data.key mutation is rejected with ErrSourceVersionChanged.
		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, paths.DataKey, origInfo, origStamp, func(b []byte) {
			b[0] = 'b'
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:     lock,
			RequiredTables:  requiredTables,
			ExpectedVersion: expectedVersion,
		}, nil); !errors.Is(err, ErrSourceVersionChanged) {
			t.Fatalf("data.key drift err = %v, want %v", err, ErrSourceVersionChanged)
		}

		// Re-capture and test WAL appearance.
		expectedVersion, err = CaptureObservedSourceVersion(dbPath, paths.DataKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath+"-wal", []byte("new-wal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectInitializedSource(ctx, paths, InitializedInspectionOptions{
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			RequiredTables:      requiredTables,
			ExpectedVersion:     expectedVersion,
		}, nil); !errors.Is(err, ErrSourceVersionChanged) {
			t.Fatalf("WAL creation drift err = %v, want %v", err, ErrSourceVersionChanged)
		}
		walInPlaceTestAssertNoSHM(t, dbPath)
	})
}

func TestValidatedWALWitnessMatchesPathsAndLegacyInPlaceReuse(t *testing.T) {
	ctx := context.Background()

	t.Run("matches-paths-enforces-strict-identity-links-and-change-stamp", func(t *testing.T) {
		_, database, _ := walInPlaceTestCrashFixture(t)
		walPath := database + "-wal"

		var nilWitness *ValidatedWALWitness
		if nilWitness.MatchesPaths(database) {
			t.Fatal("nil witness matched live paths")
		}

		witness, err := ValidateWALHeaderWithWitness(database)
		if err != nil || witness == nil {
			t.Fatalf("ValidateWALHeaderWithWitness: witness=%v err=%v", witness, err)
		}
		if !witness.MatchesPaths(database) {
			t.Fatal("freshly minted witness failed MatchesPaths on unchanged database/WAL")
		}
		if witness.MatchesPaths(filepath.Join(t.TempDir(), "other.sqlite")) {
			t.Fatal("witness matched unrelated database path")
		}

		// Unavailable change stamp (file resolver) must fail closed.
		restore := SetFileChangeStampResolverForTest(
			func(string, os.FileInfo) (string, bool) { return "", false },
			func(*os.File, os.FileInfo) (string, bool) { return "", false },
		)
		if witness.MatchesPaths(database) {
			restore()
			t.Fatal("MatchesPaths succeeded when change stamps were unavailable")
		}
		restore()

		// Symlinked DB or WAL path must fail closed.
		symlinkDir := t.TempDir()
		symlinkDB := filepath.Join(symlinkDir, "link.sqlite")
		if err := os.Symlink(database, symlinkDB); err == nil {
			if witness.MatchesPaths(symlinkDB) {
				t.Fatal("MatchesPaths accepted symlinked DB path")
			}
		}

		// Isolated same-size mtime-restored WAL rewrite on a freshly minted witness
		// (no prior os.Link/os.Remove ctime perturbation).
		walOrigInfo, walOrigStamp := prepareInPlaceRewrite(t, walPath)
		walWitness, err := ValidateWALHeaderWithWitness(database)
		if err != nil || walWitness == nil {
			t.Fatalf("mint isolated WAL witness: %v", err)
		}
		if !walWitness.MatchesPaths(database) {
			t.Fatal("isolated WAL witness did not match immediately prior to rewrite")
		}
		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, walPath, walOrigInfo, walOrigStamp, func(b []byte) {
			b[32+16] ^= 0xff
		}); err != nil {
			t.Fatal(err)
		}
		if walWitness.MatchesPaths(database) {
			t.Fatal("MatchesPaths accepted same-size mtime-restored WAL mutation")
		}

		// Isolated same-size mtime-restored DB rewrite and mid-MatchesPaths WAL rewrite.
		_, db2, _ := walInPlaceTestCrashFixture(t)
		db2OrigInfo, db2OrigStamp := prepareInPlaceRewrite(t, db2)
		db2WalOrigInfo, db2WalOrigStamp := prepareInPlaceRewrite(t, db2+"-wal")
		w2, err := ValidateWALHeaderWithWitness(db2)
		if err != nil || w2 == nil {
			t.Fatalf("mint db2 witness: %v", err)
		}
		if !w2.MatchesPaths(db2) {
			t.Fatal("db2 witness failed MatchesPaths before mid-match WAL rewrite")
		}
		var midHookErr error
		midHook := func(targetDB string) {
			midHookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, targetDB+"-wal", db2WalOrigInfo, db2WalOrigStamp, func(b []byte) {
				b[32+16] ^= 0xff
			})
		}
		prevMid := beforeMatchesPathsWALSnapshot.Swap(&midHook)
		matchedMid := w2.MatchesPaths(db2)
		beforeMatchesPathsWALSnapshot.Store(prevMid)
		if midHookErr != nil {
			t.Fatalf("mid-match WAL rewrite: %v", midHookErr)
		}
		if matchedMid {
			t.Fatal("MatchesPaths accepted WAL mutated inside MatchesPaths window")
		}

		// Mid-MatchesPaths same-size mtime-restored DB rewrite while DB fd is held
		// open across the WAL snapshot must also fail closed.
		_, db2b, _ := walInPlaceTestCrashFixture(t)
		db2bOrigInfo, db2bOrigStamp := prepareInPlaceRewrite(t, db2b)
		w2b, err := ValidateWALHeaderWithWitness(db2b)
		if err != nil || w2b == nil || !w2b.MatchesPaths(db2b) {
			t.Fatalf("mint db2b witness: w=%v err=%v", w2b, err)
		}
		var midDBHookErr error
		midDBHook := func(targetDB string) {
			midDBHookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, targetDB, db2bOrigInfo, db2bOrigStamp, func(b []byte) {
				b[92] ^= 0x01
			})
		}
		prevMidDB := beforeMatchesPathsWALSnapshot.Swap(&midDBHook)
		matchedMidDB := w2b.MatchesPaths(db2b)
		beforeMatchesPathsWALSnapshot.Store(prevMidDB)
		if midDBHookErr != nil {
			t.Fatalf("mid-match DB rewrite: %v", midDBHookErr)
		}
		if matchedMidDB {
			t.Fatal("MatchesPaths accepted main DB mutated inside MatchesPaths window")
		}

		// Isolated same-size mtime-restored DB rewrite.
		_, db3, _ := walInPlaceTestCrashFixture(t)
		db3OrigInfo, db3OrigStamp := prepareInPlaceRewrite(t, db3)
		w3, err := ValidateWALHeaderWithWitness(db3)
		if err != nil || w3 == nil || !w3.MatchesPaths(db3) {
			t.Fatalf("mint db3 witness: w=%v err=%v", w3, err)
		}
		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, db3, db3OrigInfo, db3OrigStamp, func(b []byte) {
			// Flip a reserved header byte (byte 92: change counter) preserving SQLite magic/page size.
			b[92] ^= 0x01
		}); err != nil {
			t.Fatal(err)
		}
		if w3.MatchesPaths(db3) {
			t.Fatal("MatchesPaths accepted same-size mtime-restored DB mutation")
		}
		_ = db2OrigInfo
		_ = db2OrigStamp

		// Hardlinked WAL, canonical-path symlinked WAL, 0-byte WAL, and missing WAL
		// must all fail closed.
		_, db4, _ := walInPlaceTestCrashFixture(t)
		w4, err := ValidateWALHeaderWithWitness(db4)
		if err != nil || w4 == nil || !w4.MatchesPaths(db4) {
			t.Fatalf("mint db4 witness: w=%v err=%v", w4, err)
		}
		hardlink := db4 + "-wal.hardlink"
		if err := os.Link(db4+"-wal", hardlink); err == nil {
			if w4.MatchesPaths(db4) {
				_ = os.Remove(hardlink)
				t.Fatal("MatchesPaths accepted hardlinked WAL")
			}
			_ = os.Remove(hardlink)
		}
		walBackup := filepath.Join(t.TempDir(), "relocated.sqlite-wal")
		if err := os.Rename(db4+"-wal", walBackup); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(walBackup, db4+"-wal"); err == nil {
			if w4.MatchesPaths(db4) {
				t.Fatal("MatchesPaths accepted canonical WAL replaced by symlink")
			}
			if err := os.Remove(db4 + "-wal"); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Rename(walBackup, db4+"-wal"); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(db4+"-wal", 0); err != nil {
			t.Fatal(err)
		}
		if w4.MatchesPaths(db4) {
			t.Fatal("MatchesPaths accepted 0-byte WAL")
		}
		if err := os.Remove(db4 + "-wal"); err != nil {
			t.Fatal(err)
		}
		if w4.MatchesPaths(db4) {
			t.Fatal("MatchesPaths accepted missing WAL")
		}
	})

	t.Run("inspect-legacy-source-reuses-witness-only-on-owned-inplace-wal", func(t *testing.T) {
		dir, database, paths := walInPlaceTestCrashFixture(t)
		walInPlaceTestBlockTempStaging(t, dir)
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()

		walPath := database + "-wal"
		walOrigInfo, walOrigStamp := prepareInPlaceRewrite(t, walPath)

		var walScans atomic.Int64
		restoreObserver := SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restoreObserver()

		witness, err := ValidateWALHeaderWithWitness(database)
		if err != nil || witness == nil {
			t.Fatalf("ValidateWALHeaderWithWitness: witness=%v err=%v", witness, err)
		}
		if walScans.Load() != 1 {
			t.Fatalf("walScans after mint = %d, want 1", walScans.Load())
		}

		// Matching witness on locked in-place WAL skips redundant full WAL scan
		// and surfaces the witness on LegacyInspection.ValidatedWALWitness().
		walScans.Store(0)
		res, err := InspectLegacySource(ctx, paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			ValidatedWALWitness: witness,
		})
		if err != nil {
			t.Fatalf("InspectLegacySource with matching witness: %v", err)
		}
		if res.Consistency != "manager-fenced-wal-inplace" {
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", res.Consistency)
		}
		if walScans.Load() != 0 {
			t.Fatalf("walScans with matching witness = %d, want 0", walScans.Load())
		}
		if res.ValidatedWALWitness() == nil || !res.ValidatedWALWitness().MatchesPaths(database) {
			t.Fatal("InspectLegacySource did not retain matching ValidatedWALWitness")
		}

		// Without a passed witness, locked in-place WAL scans once and mints one.
		walScans.Store(0)
		resMinted, err := InspectLegacySource(ctx, paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err != nil {
			t.Fatalf("InspectLegacySource without witness: %v", err)
		}
		if walScans.Load() != 1 {
			t.Fatalf("walScans without witness = %d, want 1", walScans.Load())
		}
		if resMinted.ValidatedWALWitness() == nil || !resMinted.ValidatedWALWitness().MatchesPaths(database) {
			t.Fatal("InspectLegacySource did not mint ValidatedWALWitness on owned in-place WAL")
		}

		// Same-size mtime-restored corruption invalidates witness and triggers
		// full WAL re-validation, reporting wal-header-invalid with nil witness.
		if err := os.Remove(database + "-shm"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := applyInPlaceRewriteKeepingSizeAndMTime(t, walPath, walOrigInfo, walOrigStamp, func(b []byte) {
			b[32+16] ^= 0xff
		}); err != nil {
			t.Fatal(err)
		}
		walScans.Store(0)
		corruptRes, err := InspectLegacySource(ctx, paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
			ValidatedWALWitness: witness,
		})
		if err != nil {
			t.Fatalf("InspectLegacySource corrupt WAL unexpected err: %v", err)
		}
		if walScans.Load() != 1 {
			t.Fatalf("walScans on drifted corrupt WAL = %d, want 1", walScans.Load())
		}
		if corruptRes.ValidatedWALWitness() != nil {
			t.Fatal("InspectLegacySource retained witness after corrupt WAL")
		}
		hasInvalid := false
		for _, issue := range corruptRes.Issues {
			if issue == "wal-header-invalid" {
				hasInvalid = true
				break
			}
		}
		if !hasInvalid {
			t.Fatalf("expected wal-header-invalid issue, got %v", corruptRes.Issues)
		}
		walInPlaceTestAssertNoSHM(t, database)
	})

	t.Run("inspect-legacy-source-rejects-mid-read-same-size-restored-mtime-wal-mutation", func(t *testing.T) {
		for _, reuseWitness := range []bool{true, false} {
			name := "minted-witness"
			if reuseWitness {
				name = "reused-witness"
			}
			t.Run(name, func(t *testing.T) {
				dir, database, paths := walInPlaceTestCrashFixture(t)
				walInPlaceTestBlockTempStaging(t, dir)
				lock, err := processlock.AcquireExisting(database)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()

				walPath := database + "-wal"
				walOrigInfo, walOrigStamp := prepareInPlaceRewrite(t, walPath)
				var passedWitness *ValidatedWALWitness
				if reuseWitness {
					passedWitness, err = ValidateWALHeaderWithWitness(database)
					if err != nil || passedWitness == nil {
						t.Fatalf("mint witness: %v", err)
					}
				}
				var hookErr error
				hook := func(targetDB string) {
					hookErr = applyInPlaceRewriteKeepingSizeAndMTime(t, targetDB+"-wal", walOrigInfo, walOrigStamp, func(b []byte) {
						b[32+16] ^= 0xff
					})
				}
				prev := beforeLegacyInPlaceCloseCheck.Swap(&hook)
				res, inspectErr := InspectLegacySource(ctx, paths, InspectionOptions{
					SourceStopped:       true,
					ManagerLock:         lock,
					AllowInPlaceWALRead: true,
					ValidatedWALWitness: passedWitness,
				})
				beforeLegacyInPlaceCloseCheck.Store(prev)
				if hookErr != nil {
					t.Fatalf("inject mid-read WAL mutation: %v", hookErr)
				}
				if inspectErr == nil {
					t.Fatalf("InspectLegacySource (%s) failed to detect mid-read same-size restored-mtime WAL rewrite", name)
				}
				if res.ValidatedWALWitness() != nil {
					t.Fatalf("InspectLegacySource (%s) leaked ValidatedWALWitness after mid-read WAL mutation", name)
				}
			})
		}
	})
}
