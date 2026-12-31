package legacypreflight

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
)

const (
	legacyPreflightWALDBEnv         = "CPAMP_LEGACY_PREFLIGHT_WAL_DB"
	legacyPreflightWALStatementsEnv = "CPAMP_LEGACY_PREFLIGHT_WAL_STATEMENTS"
)

type legacyPreflightWALStatement struct {
	Query string
	Args  []string
}

// TestLegacyPreflightWALAppendHelperProcess commits statements through WAL with
// autocheckpoint disabled and exits without closing the connection, leaving
// committed frames only in the -wal beside a checkpointed main database file.
func TestLegacyPreflightWALAppendHelperProcess(t *testing.T) {
	dbPath := os.Getenv(legacyPreflightWALDBEnv)
	if dbPath == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(os.Getenv(legacyPreflightWALStatementsEnv))
	if err != nil {
		t.Fatalf("decode WAL append statements: %v", err)
	}
	var statements []legacyPreflightWALStatement
	if err := json.Unmarshal(raw, &statements); err != nil {
		t.Fatalf("parse WAL append statements: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open helper database: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{`PRAGMA journal_mode = WAL`, `PRAGMA wal_autocheckpoint = 0`} {
		if _, err := db.Exec(pragma); err != nil {
			t.Fatalf("exec %q: %v", pragma, err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin WAL append transaction: %v", err)
	}
	for _, statement := range statements {
		args := make([]any, len(statement.Args))
		for i, arg := range statement.Args {
			args[i] = arg
		}
		if _, err := tx.Exec(statement.Query, args...); err != nil {
			_ = tx.Rollback()
			t.Fatalf("exec %q: %v", statement.Query, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit WAL append transaction: %v", err)
	}
	os.Exit(0)
}

func legacyPreflightAppendWAL(t *testing.T, dbPath string, statements ...legacyPreflightWALStatement) {
	t.Helper()
	payload, err := json.Marshal(statements)
	if err != nil {
		t.Fatalf("encode WAL append statements: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLegacyPreflightWALAppendHelperProcess$")
	cmd.Env = append(os.Environ(),
		legacyPreflightWALDBEnv+"="+dbPath,
		legacyPreflightWALStatementsEnv+"="+base64.StdEncoding.EncodeToString(payload),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("append WAL fixture: %v\n%s", err, out)
	}
	walPath := dbPath + "-wal"
	info, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat WAL after helper: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("WAL helper left no committed frames")
	}
	if err := os.Remove(dbPath + "-shm"); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove WAL index after helper: %v", err)
	}
}

func legacyPreflightCheckpointToMain(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open database for checkpoint: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	var busy, logFrames, checkpointed int
	if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		_ = db.Close()
		t.Fatalf("checkpoint database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close checkpoint database: %v", err)
	}
	if busy != 0 {
		t.Fatalf("checkpoint was busy = %d (log=%d checkpointed=%d)", busy, logFrames, checkpointed)
	}
	for _, suffix := range []string{"-shm", "-wal"} {
		path := dbPath + suffix
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("inspect %s after checkpoint: %v", path, err)
		}
		if suffix == "-wal" && info.Size() != 0 {
			t.Fatalf("WAL still holds %d bytes after TRUNCATE checkpoint", info.Size())
		}
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove leftover %s after checkpoint: %v", path, err)
		}
	}
}

func legacyPreflightCreateLock(t *testing.T, databasePath string) {
	t.Helper()
	if err := os.WriteFile(databasePath+".manager.lock", nil, 0o600); err != nil {
		t.Fatalf("create ownership marker: %v", err)
	}
}

// blockAdmissionTempStaging points every platform temp-root variable at a
// source directory so any attempt to stage a private database copy outside the
// source fails while an in-place read still succeeds.
func blockAdmissionTempStaging(t *testing.T, dir string) {
	t.Helper()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}

func legacyPreflightAssertNoTempStaging(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read temp staging root %s: %v", root, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "cpamp-") {
			t.Fatalf("temporary staging entry %q was created beside the source", entry.Name())
		}
	}
}

func legacyPreflightCompletedUpgradedStore(t *testing.T, managed bool) sqlite.InspectionPaths {
	t.Helper()
	fixture := newCompletedOperationFixture(t)
	if managed {
		fixture.binding = nil
		fixture.verification = managedCompletionVerification
		fixture.domainsDone = `["source_copy","cpa_config"]`
		fixture.managedTarget = &managedCompletion{}
	}
	fixture.record(t)
	legacyPreflightCheckpointToMain(t, fixture.paths.Database)
	return fixture.paths
}

func legacyPreflightVerifyUpgradedStore(t *testing.T) sqlite.InspectionPaths {
	t.Helper()
	paths := fixturePaths(t)
	store, err := sqlite.Open(paths.Database)
	if err != nil {
		t.Fatalf("create the migrated v2 store: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close the migrated v2 store: %v", err)
	}
	db, err := sql.Open("sqlite", paths.Database)
	if err != nil {
		t.Fatalf("open verify fixture store: %v", err)
	}
	if _, err := db.Exec(`insert into upgrade_operations (
		id, stage, last_forward_stage, domains_done, source_kind,
		source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
		created_at_ms, updated_at_ms
	) values (1, ?, ?, ?, ?, ?, ?, ?, 1, 1)`,
		string(model.UpgradeStageVerify), string(model.UpgradeStageVerify),
		`["source_copy","cpa_config","identity"]`, SourceKindUpgradedLegacy,
		"source-fingerprint", "source-fingerprint", "backup-manifest-sha256"); err != nil {
		_ = db.Close()
		t.Fatalf("record the verify-stage copy-in provenance: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close verify fixture store: %v", err)
	}
	legacyPreflightCheckpointToMain(t, paths.Database)
	return paths
}

func legacyPreflightMigratedV2Store(t *testing.T) sqlite.InspectionPaths {
	t.Helper()
	paths := fixturePaths(t)
	store, err := sqlite.Open(paths.Database)
	if err != nil {
		t.Fatalf("create the migrated v2 store: %v", err)
	}
	var operations int
	if err := store.QueryRow(`select count(*) from upgrade_operations`).Scan(&operations); err != nil {
		_ = store.Close()
		t.Fatalf("read empty upgrade_operations table: %v", err)
	}
	if operations != 0 {
		_ = store.Close()
		t.Fatalf("upgrade_operations table is not empty: %d rows", operations)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close the migrated v2 store: %v", err)
	}
	legacyPreflightCheckpointToMain(t, paths.Database)
	return paths
}

func legacyPreflightV1Store(t *testing.T) sqlite.InspectionPaths {
	t.Helper()
	var chosen legacyProfileFixture
	for _, fixture := range loadLegacyProfileFixtures(t) {
		if fixture.Ref == "v1.14.4" {
			chosen = fixture
			break
		}
	}
	if chosen.Ref == "" {
		t.Fatal("v1.14.4 profile fixture is missing")
	}
	return buildLegacyProfileFixture(t, chosen)
}

func legacyPreflightFileDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(data)
}

func legacyPreflightAssertFileDigests(t *testing.T, databasePath string, wantDB, wantWAL [32]byte) {
	t.Helper()
	if got := legacyPreflightFileDigest(t, databasePath); got != wantDB {
		t.Fatal("database file bytes changed")
	}
	if got := legacyPreflightFileDigest(t, databasePath+"-wal"); got != wantWAL {
		t.Fatal("WAL file bytes changed")
	}
}

func legacyPreflightOverwriteWrongDataKey(t *testing.T, dataKeyPath string) {
	t.Helper()
	original, err := os.ReadFile(dataKeyPath)
	if err != nil {
		t.Fatalf("read original data key: %v", err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = 0x5a
	}
	encoded := base64.RawStdEncoding.EncodeToString(key) + "\n"
	if strings.TrimSpace(string(original)) == strings.TrimSpace(encoded) {
		key[0] = 0x5b
		encoded = base64.RawStdEncoding.EncodeToString(key) + "\n"
	}
	if err := os.WriteFile(dataKeyPath, []byte(encoded), 0o600); err != nil {
		t.Fatalf("write wrong data key: %v", err)
	}
	if err := os.Chmod(dataKeyPath, 0o600); err != nil {
		t.Fatalf("chmod wrong data key: %v", err)
	}
}

type legacyPreflightTreeEntry struct {
	Mode   string
	Size   int64
	Digest [32]byte
}

func legacyPreflightDirectorySnapshot(t *testing.T, root string) map[string]legacyPreflightTreeEntry {
	t.Helper()
	snapshot := map[string]legacyPreflightTreeEntry{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		entry := legacyPreflightTreeEntry{Mode: info.Mode().String(), Size: info.Size()}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			entry.Digest = sha256.Sum256(data)
		}
		snapshot[relative] = entry
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func TestAdmitStartupUpgradedStoresReadWALInPlaceWithoutTempCopy(t *testing.T) {
	for _, test := range []struct {
		name    string
		managed bool
	}{
		{name: "upgrade-external-complete"},
		{name: "upgrade-managed-complete", managed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, test.managed)
			legacyPreflightAppendWAL(t, paths.Database,
				legacyPreflightWALStatement{
					Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
					Args:  []string{"wal_inplace_control_plane", "present"},
				},
				legacyPreflightWALStatement{
					Query: `insert into usage_events (event_hash, timestamp_ms, timestamp, model, created_at_ms)
						values (?, 1700000000000, '2023-11-14T22:13:20Z', 'test-model', 1700000000000)`,
					Args: []string{"wal-inplace-event-1"},
				},
			)
			legacyPreflightCreateLock(t, paths.Database)
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, dir)

			admission, err := AdmitStartup(context.Background(), paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err != nil {
				t.Fatalf("AdmitStartup: %v", err)
			}
			if admission == nil {
				t.Fatal("AdmitStartup returned no admission")
			}
			if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
			}
			if admission.UpgradeStage != UpgradeStageComplete {
				t.Fatalf("upgrade stage = %q, want %q", admission.UpgradeStage, UpgradeStageComplete)
			}
			if admission.Surface() != SurfaceFull {
				t.Fatalf("surface = %q, want %q", admission.Surface(), SurfaceFull)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close admission: %v", err)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		})
	}
}

func TestAdmitStartupWALStateOverridesHistoricalMainDBRecord(t *testing.T) {
	ctx := context.Background()

	for _, test := range []struct {
		name       string
		stage      string
		wantReason UpgradeReason
	}{
		{
			name:       "main-complete-wal-rolled-back",
			stage:      string(model.UpgradeStageRolledBack),
			wantReason: ReasonUpgradeRolledBack,
		},
		{
			name:  "main-complete-wal-reverted-to-verify",
			stage: string(model.UpgradeStageVerify),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, false)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `update upgrade_operations set stage = ? where id = 1`,
				Args:  []string{test.stage},
			})
			legacyPreflightCreateLock(t, paths.Database)
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, dir)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err != nil {
				t.Fatalf("AdmitStartup: %v", err)
			}
			if admission == nil {
				t.Fatal("AdmitStartup returned no admission")
			}
			if admission.UpgradeStage != UpgradeStageInProgress {
				t.Fatalf("upgrade stage = %q, want %q", admission.UpgradeStage, UpgradeStageInProgress)
			}
			if admission.UpgradeReason != test.wantReason {
				t.Fatalf("upgrade reason = %q, want %q", admission.UpgradeReason, test.wantReason)
			}
			if admission.Surface() != SurfaceUpgradeOnly {
				t.Fatalf("surface = %q, want %q", admission.Surface(), SurfaceUpgradeOnly)
			}
			if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close admission: %v", err)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		})
	}

	for _, test := range []struct {
		name  string
		query string
	}{
		{
			name:  "main-upgrade-provenance-wal-deletes-row",
			query: `delete from upgrade_operations where id = 1`,
		},
		{
			name:  "main-upgrade-provenance-wal-drops-table",
			query: `drop table upgrade_operations`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, false)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{Query: test.query})
			if err := os.Remove(paths.Database + "-shm"); err != nil && !os.IsNotExist(err) {
				t.Fatalf("remove WAL index after WAL fixture: %v", err)
			}
			if _, err := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(err) {
				t.Fatalf("-shm remained after removal: %v", err)
			}
			legacyPreflightCreateLock(t, paths.Database)
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, dir)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err == nil {
				if admission != nil {
					_ = admission.Close()
				}
				t.Fatal("a WAL that removed the recorded Upgrade operation was admitted")
			}
			if admission != nil {
				_ = admission.Close()
				t.Fatal("refused admission returned a handle")
			}
			if !strings.Contains(err.Error(), "recorded Upgrade operation missing from WAL-aware database state") {
				t.Fatalf("unexpected refusal: %v", err)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		})
	}

	t.Run("main-complete-wal-rolled-back-with-real-stale-shm", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		// First WAL commit creates a real 32 KiB+ -shm WAL-index indexing only
		// the pre-rollback WAL state; capture it before committing rollback.
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"pre_rollback_wal_marker", "v1"},
		})
		staleReader, err := sql.Open("sqlite", admissionDataSourceName(paths.Database, false))
		if err != nil {
			t.Fatalf("open reader to materialize real stale -shm: %v", err)
		}
		var settingCount int
		if err := staleReader.QueryRowContext(ctx, `select count(*) from settings`).Scan(&settingCount); err != nil {
			_ = staleReader.Close()
			t.Fatalf("query settings to materialize real stale -shm: %v", err)
		}
		staleSHM, readSHMErr := os.ReadFile(paths.Database + "-shm")
		if err := staleReader.Close(); err != nil {
			t.Fatalf("close stale -shm reader: %v", err)
		}
		if readSHMErr != nil || len(staleSHM) < 32768 {
			t.Fatalf("capture real non-empty stale -shm: len=%d err=%v", len(staleSHM), readSHMErr)
		}
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `update upgrade_operations set stage = ? where id = 1`,
			Args:  []string{string(model.UpgradeStageRolledBack)},
		})
		if err := os.WriteFile(paths.Database+"-shm", staleSHM, 0o600); err != nil {
			t.Fatalf("restore real non-empty stale -shm: %v", err)
		}
		if info, err := os.Lstat(paths.Database + "-shm"); err != nil || !info.Mode().IsRegular() || info.Size() < 32768 {
			t.Fatalf("stale -shm is not a non-empty regular WAL index: info=%v err=%v", info, err)
		}
		legacyPreflightCreateLock(t, paths.Database)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err != nil {
			t.Fatalf("AdmitStartup with a real stale -shm and pending WAL: %v", err)
		}
		if admission == nil {
			t.Fatal("AdmitStartup returned no admission")
		}
		if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
			_ = admission.Close()
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
		}
		if admission.UpgradeStage != UpgradeStageInProgress {
			_ = admission.Close()
			t.Fatalf("upgrade stage = %q, want %q", admission.UpgradeStage, UpgradeStageInProgress)
		}
		if admission.UpgradeReason != ReasonUpgradeRolledBack {
			_ = admission.Close()
			t.Fatalf("upgrade reason = %q, want %q", admission.UpgradeReason, ReasonUpgradeRolledBack)
		}
		if admission.Surface() != SurfaceUpgradeOnly {
			_ = admission.Close()
			t.Fatalf("surface = %q, want %q", admission.Surface(), SurfaceUpgradeOnly)
		}
		if err := admission.Close(); err != nil {
			t.Fatalf("close admission: %v", err)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("managed-complete-with-real-stale-shm-and-blocked-tmpdir", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, true)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"managed_stale_shm_tx1", "v1"},
		})
		staleReader, err := sql.Open("sqlite", admissionDataSourceName(paths.Database, false))
		if err != nil {
			t.Fatalf("open reader for managed stale -shm: %v", err)
		}
		var count int
		if err := staleReader.QueryRowContext(ctx, `select count(*) from settings`).Scan(&count); err != nil {
			_ = staleReader.Close()
			t.Fatalf("query settings for managed stale -shm: %v", err)
		}
		staleSHM, readErr := os.ReadFile(paths.Database + "-shm")
		if err := staleReader.Close(); err != nil {
			t.Fatalf("close managed stale -shm reader: %v", err)
		}
		if readErr != nil || len(staleSHM) < 32768 {
			t.Fatalf("capture real non-empty managed stale -shm: len=%d err=%v", len(staleSHM), readErr)
		}
		legacyPreflightAppendWAL(t, paths.Database,
			legacyPreflightWALStatement{
				Query: `insert into usage_data_migrations (name, status, updated_at_ms) values (?, 'completed', 2)`,
				Args:  []string{"managed_stale_shm_tx2"},
			},
			legacyPreflightWALStatement{
				Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 2)`,
				Args:  []string{"bootstrap_state_v1", `{"connectionStorageMigrationVersion":1,"projectInitialized":true,"hasHistoricalData":true}`},
			},
		)
		if err := os.WriteFile(paths.Database+"-shm", staleSHM, 0o600); err != nil {
			t.Fatalf("restore real non-empty managed stale -shm: %v", err)
		}
		legacyPreflightCreateLock(t, paths.Database)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err != nil {
			t.Fatalf("AdmitStartup on managed store with real stale -shm: %v", err)
		}
		defer admission.Close()
		if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
		}
		if admission.UpgradeStage != UpgradeStageComplete || admission.Surface() != SurfaceFull {
			t.Fatalf("managed stale -shm stage=%q surface=%q, want complete/full", admission.UpgradeStage, admission.Surface())
		}
		if !admission.Report.Observed.BootstrapState.Present || !admission.Report.Observed.BootstrapState.ProjectInitialized || !admission.Report.Observed.BootstrapState.HistoricalData || admission.ConnectionStorage.MigrationVersion != 1 {
			t.Fatalf("WAL-only managed bootstrap state not observed after stale -shm rebuild: bootstrap=%+v storage=%+v",
				admission.Report.Observed.BootstrapState, admission.ConnectionStorage)
		}
		if admission.Report.Observed.History["migrations"] != "not-inspected" {
			t.Fatalf("completed managed store should skip legacy history scan, got history=%v", admission.Report.Observed.History)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("main-verify-wal-promoted-to-complete", func(t *testing.T) {
		paths := legacyPreflightVerifyUpgradedStore(t)
		protector := fixtureProtector(t, paths.Database)
		sealedKey, err := protector.ProtectString(fixtureManagementKey)
		if err != nil {
			t.Fatalf("seal the completed binding: %v", err)
		}
		managerConfig, err := json.Marshal(model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    "https://cpa.example",
				ManagementKey: sealedKey,
			},
		})
		if err != nil {
			t.Fatalf("encode the Manager connection: %v", err)
		}
		legacyPreflightAppendWAL(t, paths.Database,
			legacyPreflightWALStatement{
				Query: `update upgrade_operations set
					stage = 'complete', last_forward_stage = 'complete',
					domains_done = ?, verification = ?, control_base_path = ?,
					inference_base_path = '', routing_committed = 1,
					inference_committed = 0, updated_at_ms = 2
					where id = 1`,
				Args: []string{
					`["source_copy","cpa_config","identity"]`,
					completedVerification,
					fixtureControlBasePath,
				},
			},
			legacyPreflightWALStatement{
				Query: `insert into upgrade_external_connect
					(id, base_url, identity, generation, observed_at_ms, management_key)
					values (1, 'https://cpa.example', 'https://cpa.example',
						'https://cpa.example', 1700000000000, ?)
					on conflict(id) do update set
						base_url = excluded.base_url,
						identity = excluded.identity,
						generation = excluded.generation,
						observed_at_ms = excluded.observed_at_ms,
						management_key = excluded.management_key`,
				Args: []string{sealedKey},
			},
			legacyPreflightWALStatement{
				Query: `insert into settings (key, value, updated_at_ms)
					values ('manager_config_v1', ?, 1)
					on conflict(key) do update set
						value = excluded.value,
						updated_at_ms = excluded.updated_at_ms`,
				Args: []string{string(managerConfig)},
			},
		)
		legacyPreflightCreateLock(t, paths.Database)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err != nil {
			t.Fatalf("AdmitStartup: %v", err)
		}
		if admission == nil {
			t.Fatal("AdmitStartup returned no admission")
		}
		if admission.UpgradeStage != UpgradeStageComplete {
			t.Fatalf("upgrade stage = %q, want %q", admission.UpgradeStage, UpgradeStageComplete)
		}
		if admission.Surface() != SurfaceFull {
			t.Fatalf("surface = %q, want %q", admission.Surface(), SurfaceFull)
		}
		if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
		}
		if err := admission.Close(); err != nil {
			t.Fatalf("close admission: %v", err)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("main-complete-wal-corrupts-sealed-binding", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		protector := fixtureProtector(t, paths.Database)
		wrongSealed, err := protector.ProtectString("another-management-key")
		if err != nil {
			t.Fatalf("seal the wrong management key: %v", err)
		}
		wrongConfig, err := json.Marshal(model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    "https://cpa.example",
				ManagementKey: wrongSealed,
			},
		})
		if err != nil {
			t.Fatalf("encode the wrong Manager connection: %v", err)
		}
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `update settings set value = ?, updated_at_ms = 2 where key = 'manager_config_v1'`,
			Args:  []string{string(wrongConfig)},
		})
		legacyPreflightCreateLock(t, paths.Database)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a completed record with a WAL-corrupted sealed binding was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if strings.Contains(err.Error(), "staging") {
			t.Fatalf("refused because staging was unavailable rather than the binding: %v", err)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})
}

func TestAdmitStartupInPlaceWALRefusesWrongDataKeyAndOwnershipConflicts(t *testing.T) {
	ctx := context.Background()

	for _, test := range []struct {
		name    string
		managed bool
	}{
		{name: "wrong-data-key-external"},
		{name: "wrong-data-key-managed", managed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, test.managed)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
				Args:  []string{"wal_wrong_key_marker", "present"},
			})
			legacyPreflightCreateLock(t, paths.Database)
			legacyPreflightOverwriteWrongDataKey(t, paths.DataKey)
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, dir)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err == nil {
				if admission != nil {
					_ = admission.Close()
				}
				t.Fatal("a completed store with the wrong data key was admitted")
			}
			if admission != nil {
				_ = admission.Close()
				t.Fatal("refused admission returned a handle")
			}
			if strings.Contains(err.Error(), "staging") {
				t.Fatalf("refused because staging was unavailable rather than the data key: %v", err)
			}
			if !strings.Contains(err.Error(), "data key") {
				t.Fatalf("refusal does not name the data key: %v", err)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		})
	}

	t.Run("active-lock-conflict", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"wal_lock_conflict_marker", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		holder, err := processlock.AcquireExisting(paths.Database)
		if err != nil {
			t.Fatalf("hold the ownership lock: %v", err)
		}
		defer func() { _ = holder.Close() }()
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if !errors.Is(err, processlock.ErrLocked) {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatalf("AdmitStartup error = %v, want %v", err, processlock.ErrLocked)
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("lock conflict returned an admission")
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("lock conflict created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("deleted-lock-with-non-empty-wal", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"wal_deleted_lock_marker", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		if err := os.Remove(paths.Database + ".manager.lock"); err != nil {
			t.Fatalf("remove ownership marker: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + ".manager.lock"); !os.IsNotExist(statErr) {
			t.Fatalf("ownership marker still exists: %v", statErr)
		}
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("an upgraded store with a non-empty WAL and no ownership marker was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if strings.Contains(err.Error(), "staging") {
			t.Fatalf("refused because staging was unavailable rather than the unlocked WAL state: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("unlocked WAL refusal created -shm: %v", statErr)
		}
		if _, statErr := os.Lstat(paths.Database + ".manager.lock"); !os.IsNotExist(statErr) {
			t.Fatalf("unlocked WAL refusal created an ownership marker: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("fresh-checkpoint-in-wal-blocks-historical-admission", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values ('fresh_operation_v1', '{}', 1)`,
		})
		legacyPreflightCreateLock(t, paths.Database)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a WAL-only Fresh checkpoint reached historical startup admission")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !strings.Contains(err.Error(), "Fresh store requires its product-owned admission path") {
			t.Fatalf("unexpected refusal: %v", err)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("corrupt-wal-on-owned-upgraded-store", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"wal_corrupt_marker", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		walPath := paths.Database + "-wal"
		walBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatalf("read WAL for corruption: %v", err)
		}
		if len(walBytes) < 32+24 {
			t.Fatalf("WAL fixture too short: %d", len(walBytes))
		}
		walBytes[32+16] ^= 0xff
		if err := os.WriteFile(walPath, walBytes, 0o600); err != nil {
			t.Fatalf("corrupt WAL frame checksum: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, walPath)
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a corrupt WAL frame was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !strings.Contains(err.Error(), "WAL") {
			t.Fatalf("refusal does not report the corrupt WAL: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("corrupt WAL refusal created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("last-wal-frame-salt1-corruption-on-rollback-fails-closed", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `update upgrade_operations set stage = ? where id = 1`,
			Args:  []string{string(model.UpgradeStageRolledBack)},
		})
		legacyPreflightCreateLock(t, paths.Database)
		walPath := paths.Database + "-wal"
		walBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatalf("read WAL for last-frame salt1 corruption: %v", err)
		}
		pageSize := int(binary.BigEndian.Uint32(walBytes[8:12]))
		frameSize := 24 + pageSize
		frames := (len(walBytes) - 32) / frameSize
		if frames < 1 {
			t.Fatalf("expected at least 1 active WAL frame, got %d", frames)
		}
		lastSalt1Offset := 32 + (frames-1)*frameSize + 8
		walBytes[lastSalt1Offset] ^= 0x01
		if err := os.WriteFile(walPath, walBytes, 0o600); err != nil {
			t.Fatalf("write last-frame salt1 corruption: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, walPath)
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("last-frame salt1 corruption on WAL-only rollback fell back to complete")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !strings.Contains(err.Error(), "corrupt WAL frame") {
			t.Fatalf("unexpected refusal for last-frame salt1 corruption: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("last-frame salt1 corruption refusal created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("symlink-shm-on-owned-upgraded-store", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"wal_symlink_marker", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		target := filepath.Join(filepath.Dir(paths.Database), "shm-symlink-target")
		if err := os.WriteFile(target, []byte("not-a-wal-index"), 0o600); err != nil {
			t.Fatalf("write symlink target: %v", err)
		}
		if err := os.Symlink(target, paths.Database+"-shm"); err != nil {
			t.Fatalf("create symlinked -shm: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a symlinked -shm was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !errors.Is(err, processlock.ErrSymlinkedDatabase) {
			t.Fatalf("refusal = %v, want %v", err, processlock.ErrSymlinkedDatabase)
		}
		info, statErr := os.Lstat(paths.Database + "-shm")
		if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("refusal changed the symlinked -shm: info=%v err=%v", info, statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})
}

func TestAdmitStartupPreservesLegacy1xAndRejectsUnprovenPlainLockForInPlaceWAL(t *testing.T) {
	ctx := context.Background()

	t.Run("legacy-1x-untouched-with-empty-lock-and-missing-shm", func(t *testing.T) {
		paths := legacyPreflightV1Store(t)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"legacy_wal_marker", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		root := filepath.Dir(paths.Database)
		before := legacyPreflightDirectorySnapshot(t, root)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a legacy 1.x source with a WAL was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("refused legacy admission created -shm: %v", statErr)
		}
		after := legacyPreflightDirectorySnapshot(t, root)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("refused legacy admission changed the source tree:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("legacy-1x-untouched-without-lock", func(t *testing.T) {
		paths := legacyPreflightV1Store(t)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"legacy_wal_marker", "present"},
		})
		root := filepath.Dir(paths.Database)
		before := legacyPreflightDirectorySnapshot(t, root)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("an unlocked legacy 1.x source with a WAL was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if _, statErr := os.Lstat(paths.Database + ".manager.lock"); !os.IsNotExist(statErr) {
			t.Fatalf("refused legacy admission created an ownership marker: %v", statErr)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("refused legacy admission created -shm: %v", statErr)
		}
		after := legacyPreflightDirectorySnapshot(t, root)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("refused legacy admission changed the source tree:\nbefore=%v\nafter=%v", before, after)
		}
	})

	// A plain empty ownership lock plus the bare v2 schema is not persisted v2
	// ownership proof: this asserts Tier-1 in-place WAL authority is NOT granted
	// from that state. The read falls back to a private recovery copy, leaves
	// -shm absent from the source tree, and fails when temp staging is blocked.
	// The baseline startupAllowed behavior for a historical SourceKindNativeV2
	// store is preserved untouched.
	t.Run("plain-empty-lock-native-v2-without-ownership-proof-does-not-get-inplace", func(t *testing.T) {
		t.Run("private-copy-without-inplace", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
				Args:  []string{"wal_plain_lock_marker", "present"},
			})
			legacyPreflightCreateLock(t, paths.Database)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err != nil {
				t.Fatalf("AdmitStartup with a private copy: %v", err)
			}
			if admission == nil {
				t.Fatal("AdmitStartup returned no admission")
			}
			if admission.Report.Observed.Consistency != "manager-fenced-recovery-copy" {
				_ = admission.Close()
				t.Fatalf("consistency = %q, want manager-fenced-recovery-copy", admission.Report.Observed.Consistency)
			}
			if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
				_ = admission.Close()
				t.Fatalf("private-copy admission created -shm in the source directory: %v", statErr)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close admission: %v", err)
			}
		})

		t.Run("source-tmpdir-fails-staging", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
				Args:  []string{"wal_plain_lock_marker", "present"},
			})
			legacyPreflightCreateLock(t, paths.Database)
			root := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, root)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err == nil {
				if admission != nil {
					_ = admission.Close()
				}
				t.Fatal("an empty plain lock plus v2 schema granted in-place WAL authority")
			}
			if admission != nil {
				_ = admission.Close()
				t.Fatal("refused admission returned a handle")
			}
			if !strings.Contains(err.Error(), "inspection staging must be outside source directories") {
				t.Fatalf("unexpected refusal: %v", err)
			}
			if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
				t.Fatalf("failed staging refusal created -shm: %v", statErr)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		})
	})
}

func TestAdmitStartupCopyInCommittingMarkerAndCrossPathDoNotAuthorizeInPlaceWAL(t *testing.T) {
	ctx := context.Background()

	copyInMarker := func(paths sqlite.InspectionPaths) copyinmarker.Marker {
		return copyinmarker.Marker{
			Version:                 copyinmarker.Version,
			Phase:                   copyinmarker.PhaseCommitting,
			TargetDatabase:          paths.Database,
			SourceKind:              SourceKindUpgradedLegacy,
			SourceFingerprintBefore: "source-fingerprint",
			SourceFingerprintAfter:  "source-fingerprint",
			BackupManifestSHA256:    "backup-manifest-sha256",
			WrittenAtMS:             1,
		}
	}

	prepare := func(t *testing.T) sqlite.InspectionPaths {
		t.Helper()
		paths := legacyPreflightMigratedV2Store(t)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into usage_data_migrations (name, status, updated_at_ms) values (?, 'completed', 1)`,
			Args:  []string{"wal_only_visibility_probe"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		return paths
	}

	t.Run("committing-marker-with-non-empty-wal-does-not-authorize-inplace", func(t *testing.T) {
		paths := prepare(t)
		if err := copyinmarker.Write(filepath.Dir(paths.Database), copyInMarker(paths)); err != nil {
			t.Fatalf("write committing copy-in marker: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("PhaseCommitting marker with unexpected non-empty WAL authorized in-place WAL read")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !strings.Contains(err.Error(), "inspection staging must be outside source directories") {
			t.Fatalf("unexpected refusal: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("PhaseCommitting marker with unexpected WAL created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("committing-marker-beside-legacy-1x-wal-preserves-source-losslessly", func(t *testing.T) {
		paths := legacyPreflightV1Store(t)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"legacy_wal_key", "legacy_wal_value"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		if err := copyinmarker.Write(filepath.Dir(paths.Database), copyInMarker(paths)); err != nil {
			t.Fatalf("write committing copy-in marker: %v", err)
		}
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("Legacy 1.x store with PhaseCommitting marker and WAL was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused Legacy 1.x admission returned a handle")
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("Legacy 1.x store with PhaseCommitting marker created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("cross-path-upgrade-admission-fails-closed-even-with-staging-allowed", func(t *testing.T) {
		// Target A is a rolled-back upgraded store; foreign reader B is a
		// migrated v2 store with no Upgrade record (or a completed store).
		// With normal temp staging allowed, AdmitStartup must refuse the path
		// mismatch outright and never apply B's stage/authority to A.
		for _, tc := range []struct {
			name        string
			foreignPath func(t *testing.T) sqlite.InspectionPaths
		}{
			{
				name: "foreign-none-cannot-clear-target-rolled-back",
				foreignPath: func(t *testing.T) sqlite.InspectionPaths {
					return legacyPreflightMigratedV2Store(t)
				},
			},
			{
				name: "foreign-complete-cannot-admit-target-rolled-back",
				foreignPath: func(t *testing.T) sqlite.InspectionPaths {
					return legacyPreflightCompletedUpgradedStore(t, false)
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				targetPaths := legacyPreflightCompletedUpgradedStore(t, false)
				legacyPreflightAppendWAL(t, targetPaths.Database, legacyPreflightWALStatement{
					Query: `update upgrade_operations set stage = ? where id = 1`,
					Args:  []string{string(model.UpgradeStageRolledBack)},
				})
				legacyPreflightCreateLock(t, targetPaths.Database)
				foreignPaths := tc.foreignPath(t)
				targetDBBefore := legacyPreflightFileDigest(t, targetPaths.Database)
				targetWALBefore := legacyPreflightFileDigest(t, targetPaths.Database+"-wal")
				foreignDBBefore := legacyPreflightFileDigest(t, foreignPaths.Database)

				admission, err := AdmitStartup(ctx, targetPaths, Options{
					UpgradeAdmission: DatabaseUpgradeAdmission{
						DatabasePath: foreignPaths.Database,
						DataKeyPath:  foreignPaths.DataKey,
					},
				})
				if err == nil {
					if admission != nil {
						_ = admission.Close()
					}
					t.Fatal("cross-path DatabaseUpgradeAdmission was admitted")
				}
				if admission != nil {
					_ = admission.Close()
					t.Fatal("refused cross-path admission returned a handle")
				}
				if !strings.Contains(err.Error(), "Upgrade admission targets another database") {
					t.Fatalf("unexpected cross-path refusal: %v", err)
				}
				if _, statErr := os.Lstat(targetPaths.Database + "-shm"); !os.IsNotExist(statErr) {
					t.Fatalf("cross-path refusal created -shm in target directory: %v", statErr)
				}
				if _, statErr := os.Lstat(foreignPaths.Database + "-shm"); !os.IsNotExist(statErr) {
					t.Fatalf("cross-path refusal created -shm in foreign directory: %v", statErr)
				}
				legacyPreflightAssertFileDigests(t, targetPaths.Database, targetDBBefore, targetWALBefore)
				if got := legacyPreflightFileDigest(t, foreignPaths.Database); got != foreignDBBefore {
					t.Fatal("cross-path refusal modified foreign database")
				}
			})
		}
	})

	t.Run("typed-nil-database-upgrade-admission-fails-closed-without-panic", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightCreateLock(t, paths.Database)
		var typedNil *DatabaseUpgradeAdmission

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: typedNil,
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("AdmitStartup accepted typed-nil *DatabaseUpgradeAdmission")
		}
		if !strings.Contains(err.Error(), "Upgrade admission reader is nil") {
			t.Fatalf("unexpected typed-nil AdmitStartup error: %v", err)
		}
		if _, _, err := upgradeAdmissionStageAndReason(ctx, typedNil); err == nil || !strings.Contains(err.Error(), "Upgrade admission reader is nil") {
			t.Fatalf("upgradeAdmissionStageAndReason(typedNil) = %v, want Upgrade admission reader is nil", err)
		}
	})

	t.Run("mismatched-target-database-fails-closed-before-sqlite-open", func(t *testing.T) {
		paths := prepare(t)
		marker := copyInMarker(paths)
		marker.TargetDatabase = filepath.Join(t.TempDir(), "other.sqlite")
		if err := copyinmarker.Write(filepath.Dir(paths.Database), marker); err != nil {
			t.Fatalf("write committing copy-in marker: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("a committing marker for another database was admitted")
		}
		if admission != nil {
			_ = admission.Close()
			t.Fatal("refused admission returned a handle")
		}
		if !strings.Contains(err.Error(), "describes another database") {
			t.Fatalf("unexpected refusal: %v", err)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("refused admission created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})
}

func TestAdmitStartupRelativeAndSymlinkedPathsReadWALInPlaceWithoutTempCopy(t *testing.T) {
	ctx := context.Background()

	prepare := func(t *testing.T) sqlite.InspectionPaths {
		t.Helper()
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"wal_path_canonicalization_probe", "present"},
		})
		legacyPreflightCreateLock(t, paths.Database)
		return paths
	}

	assertAdmission := func(t *testing.T, paths sqlite.InspectionPaths, dbBefore, walBefore [32]byte, admission *Admission, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("AdmitStartup: %v", err)
		}
		if admission == nil {
			t.Fatal("AdmitStartup returned no admission")
		}
		if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
			_ = admission.Close()
			t.Fatalf("consistency = %q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
		}
		if admission.UpgradeStage != UpgradeStageComplete {
			_ = admission.Close()
			t.Fatalf("upgrade stage = %q, want %q", admission.UpgradeStage, UpgradeStageComplete)
		}
		if admission.Surface() != SurfaceFull {
			_ = admission.Close()
			t.Fatalf("surface = %q, want %q", admission.Surface(), SurfaceFull)
		}
		if err := admission.Close(); err != nil {
			t.Fatalf("close admission: %v", err)
		}
		legacyPreflightAssertNoTempStaging(t, filepath.Dir(paths.Database))
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	}

	t.Run("relative-database-path-pointer-admission", func(t *testing.T) {
		paths := prepare(t)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)
		t.Chdir(filepath.Dir(dir))
		relativeDatabase := filepath.Join(filepath.Base(dir), "usage.sqlite")
		relativePaths := paths
		relativePaths.Database = relativeDatabase

		admission, err := AdmitStartup(ctx, relativePaths, Options{
			UpgradeAdmission: &DatabaseUpgradeAdmission{
				DatabasePath: relativeDatabase,
				DataKeyPath:  paths.DataKey,
			},
		})
		assertAdmission(t, paths, dbBefore, walBefore, admission, err)
	})

	t.Run("symlinked-parent-directory-pointer-admission", func(t *testing.T) {
		paths := prepare(t)
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)
		symlinkParent := filepath.Join(t.TempDir(), "symlinkParent")
		if err := os.Symlink(dir, symlinkParent); err != nil {
			t.Fatalf("create symlinked parent directory: %v", err)
		}
		symlinkedDatabase := filepath.Join(symlinkParent, "usage.sqlite")
		symlinkedPaths := paths
		symlinkedPaths.Database = symlinkedDatabase

		admission, err := AdmitStartup(ctx, symlinkedPaths, Options{
			UpgradeAdmission: &DatabaseUpgradeAdmission{
				DatabasePath: symlinkedDatabase,
				DataKeyPath:  paths.DataKey,
			},
		})
		assertAdmission(t, paths, dbBefore, walBefore, admission, err)
	})
}
