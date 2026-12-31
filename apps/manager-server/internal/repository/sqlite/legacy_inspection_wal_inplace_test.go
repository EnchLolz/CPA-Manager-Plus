package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

const walInPlaceCrashEnv = "CPAMP_INPLACE_WAL_CRASH_PATH"

func walInPlaceTestDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(data)
}

func walInPlaceTestContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func walInPlaceTestExpectIssue(t *testing.T, result LegacyInspection, want string) {
	t.Helper()
	if !walInPlaceTestContains(result.Issues, want) {
		t.Fatalf("issues=%v, want %q", result.Issues, want)
	}
}

func walInPlaceTestBlockTempStaging(t *testing.T, dir string) {
	t.Helper()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}

func walInPlaceTestAssertNoSHM(t *testing.T, database string) {
	t.Helper()
	if info, err := os.Lstat(database + "-shm"); err == nil {
		t.Fatalf("inspection left -shm in source directory: mode=%s size=%d", info.Mode(), info.Size())
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat -shm: %v", err)
	}
}

func walInPlaceTestCrashFixture(t *testing.T) (string, string, InspectionPaths) {
	t.Helper()
	dir := t.TempDir()
	database := filepath.Join(dir, "usage.sqlite")
	cmd := exec.Command(os.Args[0], "-test.run=^TestInspectLegacySourceInPlaceWALCrashFixtureProcess$")
	cmd.Env = append(os.Environ(), walInPlaceCrashEnv+"="+database)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create in-place WAL crash fixture: %v: %s", err, output)
	}
	if err := os.Remove(database + "-shm"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(database + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("fixture still has -shm: %v", err)
	}
	if _, err := os.Lstat(database + ".manager.lock"); err != nil {
		t.Fatalf("fixture is missing existing .manager.lock: %v", err)
	}
	if info, err := os.Stat(database + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture has no committed WAL content: info=%v err=%v", info, err)
	}
	paths := InspectionPaths{
		Database: database,
		DataKey:  filepath.Join(dir, "data.key"),
		Archives: filepath.Join(dir, "usage-archives"),
	}
	return dir, database, paths
}

func TestInspectLegacySourceInPlaceWALCrashFixtureProcess(t *testing.T) {
	path := os.Getenv(walInPlaceCrashEnv)
	if path == "" {
		t.Skip("helper process")
	}
	lock, err := processlock.Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = lock
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, query := range []string{
		`pragma journal_mode=WAL`,
		`pragma wal_autocheckpoint=0`,
		`create table settings(key text primary key,value text)`,
		`create table usage_events(id integer primary key)`,
		`create table usage_data_migrations(name text primary key,status text)`,
		`insert into settings values('base_setting','base')`,
		`insert into usage_events values(1)`,
		`insert into usage_data_migrations values('base-migration','completed')`,
		`pragma wal_checkpoint(truncate)`,
		// LegacyInspection exposes schema columns but not raw usage_events rows,
		// so the WAL-only usage_events write includes a schema witness.
		`alter table usage_events add column wal_only text`,
		`insert into settings values('fresh_operation_v1','{"version":1}')`,
		`insert into usage_data_migrations values('committed-only-in-WAL','pending')`,
		`insert into usage_events(id,wal_only) values(2,'wal-only')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	os.Exit(0) // Deliberate owned crash: no Close/checkpoint, kernel releases lock.
}

func TestInspectLegacySourceInPlaceWALReadsCommittedStateWithoutCopying(t *testing.T) {
	dir, database, paths := walInPlaceTestCrashFixture(t)
	beforeDB := walInPlaceTestDigest(t, database)
	beforeWAL := walInPlaceTestDigest(t, database+"-wal")
	walInPlaceTestBlockTempStaging(t, dir)
	lock, err := processlock.AcquireExisting(database)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
		SourceStopped:       true,
		ManagerLock:         lock,
		AllowInPlaceWALRead: true,
	})
	if err != nil {
		t.Fatalf("in-place WAL inspection failed: %v", err)
	}
	if len(result.Issues) != 0 {
		t.Fatalf("unexpected in-place WAL issues: %v", result.Issues)
	}
	if result.Consistency != "manager-fenced-wal-inplace" {
		t.Fatalf("consistency=%q, want manager-fenced-wal-inplace", result.Consistency)
	}
	if result.SQLite != "observed" {
		t.Fatalf("sqlite=%q, want observed", result.SQLite)
	}
	if !result.FreshOwnershipCheckpointPresent {
		t.Fatal("WAL-only fresh_operation_v1 ownership checkpoint was not observed")
	}
	if result.History["migrations"] != "pending-observed" || result.HistoryRowsObserved["migrations"] != 2 {
		t.Fatalf("WAL-only migrations state not observed: history=%v rows=%v", result.History, result.HistoryRowsObserved)
	}
	if !inspectionHasColumns(&result, "usage_events", "id", "wal_only") {
		t.Fatalf("WAL-only usage_events state not observed: tables=%+v", result.Tables)
	}
	afterDB := walInPlaceTestDigest(t, database)
	afterWAL := walInPlaceTestDigest(t, database+"-wal")
	if beforeDB != afterDB {
		t.Fatal("in-place WAL inspection modified usage.sqlite bytes")
	}
	if beforeWAL != afterWAL {
		t.Fatal("in-place WAL inspection modified usage.sqlite-wal bytes")
	}
	shmInfo, err := os.Lstat(database + "-shm")
	if err != nil {
		t.Fatalf("in-place WAL inspection did not create -shm: %v", err)
	}
	if !shmInfo.Mode().IsRegular() || shmInfo.Size() == 0 {
		t.Fatalf("-shm is not a valid regular WAL index: mode=%s size=%d", shmInfo.Mode(), shmInfo.Size())
	}
}

func TestInspectLegacySourceInPlaceWALReadsCommittedStateWithStaleSHMAndBlockedTempDir(t *testing.T) {
	dir, database, paths := walInPlaceTestCrashFixture(t)
	// Plant a non-empty 32 KiB stale WAL-index header (out-of-date mxFrame /
	// mismatched salts) so SQLite must genuinely detect staleness and rebuild
	// -shm from -wal rather than trusting stale index contents.
	staleSHM := make([]byte, 32768)
	binary.LittleEndian.PutUint32(staleSHM[0:4], 3007000)
	binary.LittleEndian.PutUint32(staleSHM[8:12], 1)
	binary.LittleEndian.PutUint32(staleSHM[16:20], 1)
	binary.LittleEndian.PutUint32(staleSHM[24:28], 0xdeadbeef)
	binary.LittleEndian.PutUint32(staleSHM[28:32], 0xfeedface)
	copy(staleSHM[48:96], staleSHM[0:48])
	if err := os.WriteFile(database+"-shm", staleSHM, 0o600); err != nil {
		t.Fatalf("plant stale 32 KiB -shm: %v", err)
	}
	beforeDB := walInPlaceTestDigest(t, database)
	beforeWAL := walInPlaceTestDigest(t, database+"-wal")
	walInPlaceTestBlockTempStaging(t, dir)
	lock, err := processlock.AcquireExisting(database)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
		SourceStopped:       true,
		ManagerLock:         lock,
		AllowInPlaceWALRead: true,
	})
	if err != nil {
		t.Fatalf("in-place WAL inspection with stale -shm failed: %v", err)
	}
	if len(result.Issues) != 0 {
		t.Fatalf("unexpected in-place WAL issues with stale -shm: %v", result.Issues)
	}
	if result.Consistency != "manager-fenced-wal-inplace" {
		t.Fatalf("consistency=%q, want manager-fenced-wal-inplace", result.Consistency)
	}
	if result.SQLite != "observed" {
		t.Fatalf("sqlite=%q, want observed", result.SQLite)
	}
	if !result.FreshOwnershipCheckpointPresent {
		t.Fatal("WAL-only fresh_operation_v1 ownership checkpoint was not observed with stale -shm")
	}
	if result.History["migrations"] != "pending-observed" || result.HistoryRowsObserved["migrations"] != 2 {
		t.Fatalf("WAL-only migrations state not observed with stale -shm: history=%v rows=%v", result.History, result.HistoryRowsObserved)
	}
	if !inspectionHasColumns(&result, "usage_events", "id", "wal_only") {
		t.Fatalf("WAL-only usage_events state not observed with stale -shm: tables=%+v", result.Tables)
	}
	if walInPlaceTestDigest(t, database) != beforeDB {
		t.Fatal("in-place WAL inspection with stale -shm modified usage.sqlite bytes")
	}
	if walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
		t.Fatal("in-place WAL inspection with stale -shm modified usage.sqlite-wal bytes")
	}
	shmInfo, err := os.Lstat(database + "-shm")
	if err != nil {
		t.Fatalf("in-place WAL inspection with stale -shm did not maintain -shm: %v", err)
	}
	if !shmInfo.Mode().IsRegular() || shmInfo.Size() == 0 {
		t.Fatalf("-shm is not a valid regular WAL index after stale -shm read: mode=%s size=%d", shmInfo.Mode(), shmInfo.Size())
	}
}

func TestInspectLegacySourceInPlaceWALStillFailsClosedOnSafetyViolations(t *testing.T) {
	t.Run("unlocked-ignores-allow-in-place", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         nil,
			AllowInPlaceWALRead: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		walInPlaceTestExpectIssue(t, result, "wal-consistency-unproven")
		if result.SQLite != "not-inspected" {
			t.Fatalf("unlocked WAL source was opened: %+v", result)
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("refused unlocked WAL inspection changed source bytes")
		}
	})

	t.Run("readonly-snapshot-ignores-allow-in-place", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			ReadOnlySnapshot:    true,
			SourceStopped:       false,
			ManagerLock:         nil,
			AllowInPlaceWALRead: true,
		})
		if err == nil {
			t.Fatalf("readonly snapshot with WAL source unexpectedly succeeded: %+v", result)
		}
		walInPlaceTestExpectIssue(t, result, "sqlite-snapshot-mode-unavailable")
		if result.SQLite != "not-inspected" {
			t.Fatalf("readonly snapshot WAL source was opened: %+v", result)
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("refused readonly snapshot changed source bytes")
		}
	})

	t.Run("readonly-snapshot-with-held-lock-ignores-allow-in-place", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			ReadOnlySnapshot:    true,
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err != nil {
			t.Fatalf("readonly snapshot with held lock failed: %v", err)
		}
		if len(result.Issues) != 0 {
			t.Fatalf("unexpected readonly snapshot with held lock issues: %v", result.Issues)
		}
		if result.Consistency != "manager-fenced-recovery-copy" {
			t.Fatalf("consistency=%q, want manager-fenced-recovery-copy", result.Consistency)
		}
		if result.SQLite != "observed" {
			t.Fatalf("sqlite=%q, want observed", result.SQLite)
		}
		if !result.FreshOwnershipCheckpointPresent {
			t.Fatal("recovery copy did not observe WAL-only fresh_operation_v1 checkpoint")
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("readonly snapshot with held lock changed source bytes")
		}
	})

	t.Run("corrupt-wal-fails-closed", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		walBytes, err := os.ReadFile(database + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		if len(walBytes) < 32+24 {
			t.Fatalf("WAL fixture too short: %d", len(walBytes))
		}
		walBytes[32+16] ^= 0xff // Corrupt the first active frame's checksum field.
		if err := os.WriteFile(database+"-wal", walBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		walInPlaceTestExpectIssue(t, result, "wal-header-invalid")
		if result.SQLite != "not-inspected" {
			t.Fatalf("corrupt WAL source was opened: %+v", result)
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("refused corrupt WAL inspection changed source bytes")
		}
	})

	t.Run("symlinked-shm-fails-closed", func(t *testing.T) {
		dir, database, paths := walInPlaceTestCrashFixture(t)
		target := filepath.Join(dir, "linked-index")
		targetBytes := []byte("owned link target")
		if err := os.WriteFile(target, targetBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, database+"-shm"); err != nil {
			t.Skip(err)
		}
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err == nil {
			walInPlaceTestExpectIssue(t, result, "unsupported-source-file")
		}
		if result.SQLite != "not-inspected" {
			t.Fatalf("symlinked SHM source was opened: %+v", result)
		}
		info, lstatErr := os.Lstat(database + "-shm")
		if lstatErr != nil {
			t.Fatalf("symlink was removed or replaced: %v", lstatErr)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("-shm symlink was replaced by %s", info.Mode())
		}
		data, readErr := os.ReadFile(target)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(data) != string(targetBytes) {
			t.Fatal("symlink target was followed or modified")
		}
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("refused symlinked SHM inspection changed source bytes")
		}
	})

	t.Run("non-empty-rollback-journal-fails-closed", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		if err := os.WriteFile(database+"-journal", []byte("unproven hot journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		beforeJournal := walInPlaceTestDigest(t, database+"-journal")
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		walInPlaceTestExpectIssue(t, result, "journal-recovery-required")
		if result.SQLite != "not-inspected" {
			t.Fatalf("pending rollback journal source was opened: %+v", result)
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL || walInPlaceTestDigest(t, database+"-journal") != beforeJournal {
			t.Fatal("refused rollback journal inspection changed source bytes")
		}
	})

	t.Run("allow-in-place-false-keeps-private-copy-and-untouched-shm", func(t *testing.T) {
		_, database, paths := walInPlaceTestCrashFixture(t)
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: false,
		})
		if err != nil {
			t.Fatalf("recovery copy inspection failed: %v", err)
		}
		if result.Consistency != "manager-fenced-recovery-copy" {
			t.Fatalf("consistency=%q, want manager-fenced-recovery-copy", result.Consistency)
		}
		if result.SQLite != "observed" {
			t.Fatalf("sqlite=%q, want observed", result.SQLite)
		}
		if !result.FreshOwnershipCheckpointPresent {
			t.Fatal("recovery copy did not observe WAL-only fresh_operation_v1 checkpoint")
		}
		if result.History["migrations"] != "pending-observed" || result.HistoryRowsObserved["migrations"] != 2 {
			t.Fatalf("recovery copy did not observe WAL-only migrations state: history=%v rows=%v", result.History, result.HistoryRowsObserved)
		}
		if !inspectionHasColumns(&result, "usage_events", "id", "wal_only") {
			t.Fatalf("recovery copy did not observe WAL-only usage_events state: tables=%+v", result.Tables)
		}
		walInPlaceTestAssertNoSHM(t, database)
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL {
			t.Fatal("recovery copy inspection changed source bytes")
		}
	})

	t.Run("hardlinked-shm-fails-closed", func(t *testing.T) {
		dir, database, paths := walInPlaceTestCrashFixture(t)
		decoy := filepath.Join(dir, "shm-hardlink-decoy")
		if err := os.WriteFile(decoy, make([]byte, 32768), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(decoy, database+"-shm"); err != nil {
			t.Skipf("hardlinks unavailable: %v", err)
		}
		beforeDB := walInPlaceTestDigest(t, database)
		beforeWAL := walInPlaceTestDigest(t, database+"-wal")
		beforeDecoy := walInPlaceTestDigest(t, decoy)
		lock, err := processlock.AcquireExisting(database)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		result, err := InspectLegacySource(context.Background(), paths, InspectionOptions{
			SourceStopped:       true,
			ManagerLock:         lock,
			AllowInPlaceWALRead: true,
		})
		if err == nil && result.SQLite == "observed" {
			t.Fatalf("hardlinked -shm was opened in place: %+v", result)
		}
		if result.SQLite != "not-inspected" {
			t.Fatalf("hardlinked -shm source was opened: %+v", result)
		}
		if walInPlaceTestDigest(t, database) != beforeDB || walInPlaceTestDigest(t, database+"-wal") != beforeWAL || walInPlaceTestDigest(t, decoy) != beforeDecoy {
			t.Fatal("refused hardlinked -shm inspection modified source or decoy bytes")
		}
	})

	t.Run("validate-wal-header-rejects-symlink-and-hardlink", func(t *testing.T) {
		dir, database, _ := walInPlaceTestCrashFixture(t)
		walCopy := filepath.Join(dir, "external-wal")
		walBytes, err := os.ReadFile(database + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(walCopy, walBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(database + "-wal"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(walCopy, database+"-wal"); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := ValidateWALHeader(database); err == nil {
			t.Fatal("ValidateWALHeader accepted a symlinked -wal")
		}
		if err := os.Remove(database + "-wal"); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(walCopy, database+"-wal"); err != nil {
			t.Skipf("hardlinks unavailable: %v", err)
		}
		if err := ValidateWALHeader(database); err == nil {
			t.Fatal("ValidateWALHeader accepted a hardlinked -wal")
		}
	})

	t.Run("last-active-wal-frame-corrupt-salt1-fails-closed", func(t *testing.T) {
		_, database, _ := walInPlaceTestCrashFixture(t)
		walPath := database + "-wal"
		walBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatal(err)
		}
		pageSize := int(binary.BigEndian.Uint32(walBytes[8:12]))
		frameSize := 24 + pageSize
		frames := (len(walBytes) - 32) / frameSize
		if frames < 1 {
			t.Fatalf("expected at least 1 active WAL frame, got %d", frames)
		}
		corrupt := append([]byte(nil), walBytes...)
		lastSalt1Offset := 32 + (frames-1)*frameSize + 8
		corrupt[lastSalt1Offset] ^= 0x01
		if err := os.WriteFile(walPath, corrupt, 0o600); err != nil {
			t.Fatal(err)
		}
		err = ValidateWALHeader(database)
		if err == nil || !strings.Contains(err.Error(), "corrupt WAL frame") {
			t.Fatalf("ValidateWALHeader on last-frame salt1 corruption = %v, want corrupt WAL frame", err)
		}
	})
}
