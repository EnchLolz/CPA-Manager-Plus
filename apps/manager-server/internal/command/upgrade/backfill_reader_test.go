package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/backfillreader"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

func runCheckCommand(t *testing.T, args ...string) (backfillReaderCheckOutput, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), append([]string{"backfill-reader", "--check"}, args...), &stdout, &stderr)
	var out backfillReaderCheckOutput
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
		dec.DisallowUnknownFields()
		if decErr := dec.Decode(&out); decErr != nil {
			t.Fatalf("decode check output %q: %v", stdout.String(), decErr)
		}
	}
	return out, stdout.String(), err
}

func seedBackfillStatusDB(t *testing.T, dbPath string, status model.UpgradeBackfillStatus, opStage *model.UpgradeStage, sourcePath, sha string) {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	if opStage != nil {
		now := time.Now().UnixMilli()
		if _, err := st.SQLDB().Exec(`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version, source_root,
			source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail,
			created_at_ms, updated_at_ms
		) values (1, ?, ?, 1, '[]', 'legacy_v1', 'v1.14.0', '/upgrade/source', ?, ?, ?, '{}', '{}', '[]', '', '', ?, ?)`,
			string(*opStage), string(*opStage), sha, sha, sha, now, now); err != nil {
			t.Fatalf("insert upgrade_operations: %v", err)
		}
	}

	now := time.Now().UnixMilli()
	rec := model.UpgradeHistoricalBackfill{
		Status:               status,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sha,
		SourceFingerprint:    sha,
		HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
		HotCutoffTimestampMS: now,
		SourceMinEventID:     1,
		SourceMaxEventID:     10,
		CursorSourceEventID:  0,
		TotalSourceEvents:    10,
		UpdatedAtMS:          now,
	}
	if status == model.UpgradeBackfillStatusCompleted {
		rec.CompletedAtMS = &now
		rec.VerifiedAtMS = &now
	}
	tx, err := st.SQLDB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if err := upgradebackfill.InitTx(context.Background(), tx, rec); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit backfill init: %v", err)
	}
}

func TestBackfillReaderCheck(t *testing.T) {
	validSHA := strings.Repeat("a", 64)
	sourcePath := "/upgrade/source/usage.sqlite"

	t.Run("missing DB returns required=false", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "usage.sqlite")
		out, raw, err := runCheckCommand(t, "--db-path", missingPath)
		if err != nil {
			t.Fatalf("check missing DB error: %v", err)
		}
		if out.Required || strings.TrimSpace(raw) != `{"required":false}` {
			t.Fatalf("check missing DB = %+v (%q), want {\"required\":false}", out, strings.TrimSpace(raw))
		}
	})

	t.Run("empty DB file returns required=false", func(t *testing.T) {
		emptyPath := filepath.Join(t.TempDir(), "usage.sqlite")
		if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, err := runCheckCommand(t, "--db-path", emptyPath)
		if err != nil || out.Required {
			t.Fatalf("check empty DB = (%+v, %v), want required=false", out, err)
		}
	})

	t.Run("DB without backfill row returns required=false", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil || out.Required {
			t.Fatalf("check without row = (%+v, %v), want required=false", out, err)
		}
	})

	for _, status := range []model.UpgradeBackfillStatus{
		model.UpgradeBackfillStatusPending,
		model.UpgradeBackfillStatusRunning,
		model.UpgradeBackfillStatusPaused,
		model.UpgradeBackfillStatusVerifying,
	} {
		t.Run("active status "+string(status)+" with complete upgrade returns required=true", func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
			complete := model.UpgradeStageComplete
			seedBackfillStatusDB(t, dbPath, status, &complete, sourcePath, validSHA)
			out, _, err := runCheckCommand(t, "--db-path", dbPath)
			if err != nil {
				t.Fatalf("check %s error: %v", status, err)
			}
			if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
				t.Fatalf("check %s = %+v, want required=true source=%q sha=%q", status, out, sourcePath, validSHA)
			}
		})
	}

	for _, status := range []model.UpgradeBackfillStatus{
		model.UpgradeBackfillStatusCompleted,
		model.UpgradeBackfillStatusFailed,
	} {
		t.Run("terminal status "+string(status)+" returns required=false", func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
			complete := model.UpgradeStageComplete
			seedBackfillStatusDB(t, dbPath, status, &complete, sourcePath, validSHA)
			out, raw, err := runCheckCommand(t, "--db-path", dbPath)
			if err != nil {
				t.Fatalf("check %s error: %v", status, err)
			}
			if out.Required || strings.TrimSpace(raw) != `{"required":false}` {
				t.Fatalf("check %s = %+v (%q), want {\"required\":false}", status, out, strings.TrimSpace(raw))
			}
		})
	}

	t.Run("non-complete upgrade_operations stage suppresses backfill", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
		stageVerify := model.UpgradeStageVerify
		seedBackfillStatusDB(t, dbPath, model.UpgradeBackfillStatusPending, &stageVerify, sourcePath, validSHA)
		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check non-complete stage error: %v", err)
		}
		if out.Required {
			t.Fatalf("check with upgrade stage=verify returned required=true, want false")
		}
	})

	t.Run("standalone DB without upgrade_operations row honors active backfill row", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
		seedBackfillStatusDB(t, dbPath, model.UpgradeBackfillStatusPending, nil, sourcePath, validSHA)
		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check standalone error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check standalone = %+v, want required=true", out)
		}
	})

	t.Run("reads USAGE_DB_PATH when --db-path omitted", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
		complete := model.UpgradeStageComplete
		seedBackfillStatusDB(t, dbPath, model.UpgradeBackfillStatusRunning, &complete, sourcePath, validSHA)
		t.Setenv("USAGE_DB_PATH", dbPath)
		out, _, err := runCheckCommand(t)
		if err != nil || !out.Required {
			t.Fatalf("check via USAGE_DB_PATH = (%+v, %v), want required=true", out, err)
		}
	})

	t.Run("db-path rejected without --check", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"backfill-reader", "--db-path", "/tmp/usage.sqlite"}, &stdout, &stderr)
		if !errors.Is(err, ErrUsage) {
			t.Fatalf("expected ErrUsage when --db-path passed without --check, got: %v", err)
		}
	})
}

func TestBackfillReaderServerSubcommandRetiresCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket server test requires unix")
	}

	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "usage.sqlite")
	db, err := sqliterepo.Open(sourcePath)
	if err != nil {
		t.Fatalf("open source db: %v", err)
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		t.Fatalf("checkpoint source: %v", err)
	}
	_ = db.Close()
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(sourcePath + s)
	}
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])

	sockBase, err := os.MkdirTemp("/tmp", "cpamp-cmd-bfr-*")
	if err != nil {
		t.Fatalf("create short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockBase) })
	sockPath := filepath.Join(sockBase, "cpamp-backfill", "reader.sock")

	t.Setenv(backfillreader.SocketEnvironment, sockPath)
	t.Setenv(backfillreader.SourcePathEnvironment, sourcePath)
	t.Setenv(backfillreader.SourceSHA256Environment, sha)
	t.Setenv(backfillreader.ForbiddenTargetDirEnvironment, targetDir)
	t.Setenv(backfillreader.ManagerUIDEnvironment, strconv.Itoa(os.Geteuid()))
	t.Setenv(backfillreader.ManagerGIDEnvironment, strconv.Itoa(os.Getegid()))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		done <- Run(ctx, []string{"backfill-reader"}, &stdout, &stderr)
	}()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://backfill-reader/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !ready {
		t.Fatal("backfill-reader subcommand did not become healthy")
	}

	src := worker.NewSocketReadOnlyBackfillSource(sockPath)
	if err := src.Open(context.Background(), sha); err != nil {
		t.Fatalf("Open via subcommand server: %v", err)
	}
	if err := src.Retire(context.Background()); err != nil {
		t.Fatalf("Retire via subcommand server: %v", err)
	}

	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("backfill-reader subcommand returned error on retire: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backfill-reader subcommand did not exit after /v1/retire")
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file remained after retire: %v", err)
	}
}

func TestBackfillReaderCheckDoesNotCreateSidecarsOrMutateTargetDir(t *testing.T) {
	validSHA := strings.Repeat("b", 64)
	sourcePath := "/upgrade/source/usage.sqlite"

	assertNoSidecars := func(t *testing.T, dbPath string, suffixes ...string) {
		t.Helper()
		for _, suffix := range suffixes {
			if info, err := os.Lstat(dbPath + suffix); err == nil {
				t.Fatalf("unexpected sidecar %s created (size=%d)", dbPath+suffix, info.Size())
			} else if !os.IsNotExist(err) {
				t.Fatalf("lstat %s: %v", dbPath+suffix, err)
			}
		}
	}

	prepareCleanWALDB := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		complete := model.UpgradeStageComplete
		seedBackfillStatusDB(t, dbPath, model.UpgradeBackfillStatusPending, &complete, sourcePath, validSHA)
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			_ = os.Remove(dbPath + suffix)
		}
		assertNoSidecars(t, dbPath, "-wal", "-shm", "-journal")
		return dbPath
	}

	prepareUncheckpointedWALWithoutSHM := func(t *testing.T) string {
		t.Helper()
		donorDir := t.TempDir()
		donorPath := filepath.Join(donorDir, "usage.sqlite")
		st, err := store.Open(donorPath)
		if err != nil {
			t.Fatalf("open donor store: %v", err)
		}
		defer func() { _ = st.Close() }()

		// Checkpoint schema into main file, then prevent auto-checkpoint so the
		// upgrade_operations and upgrade_historical_backfill rows live ONLY in -wal.
		if _, err := st.SQLDB().Exec(`pragma wal_checkpoint(truncate)`); err != nil {
			t.Fatalf("checkpoint donor schema: %v", err)
		}
		if _, err := st.SQLDB().Exec(`pragma wal_autocheckpoint = 0`); err != nil {
			t.Fatalf("disable wal_autocheckpoint: %v", err)
		}

		now := time.Now().UnixMilli()
		if _, err := st.SQLDB().Exec(`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version, source_root,
			source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail,
			created_at_ms, updated_at_ms
		) values (1, 'complete', 'complete', 1, '[]', 'legacy_v1', 'v1.14.0', '/upgrade/source', ?, ?, ?, '{}', '{}', '[]', '', '', ?, ?)`,
			validSHA, validSHA, validSHA, now, now); err != nil {
			t.Fatalf("insert donor upgrade_operations: %v", err)
		}
		tx, err := st.SQLDB().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatalf("begin donor tx: %v", err)
		}
		if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           sourcePath,
			SourceDBSHA256:       validSHA,
			SourceFingerprint:    validSHA,
			HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
			HotCutoffTimestampMS: now,
			SourceMinEventID:     1,
			SourceMaxEventID:     10,
			CursorSourceEventID:  0,
			TotalSourceEvents:    10,
			UpdatedAtMS:          now,
		}); err != nil {
			_ = tx.Rollback()
			t.Fatalf("InitTx donor: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit donor tx: %v", err)
		}

		walBytes, err := os.ReadFile(donorPath + "-wal")
		if err != nil || len(walBytes) == 0 {
			t.Fatalf("expected non-empty donor -wal, size=%d err=%v", len(walBytes), err)
		}
		mainBytes, err := os.ReadFile(donorPath)
		if err != nil {
			t.Fatalf("read donor main db: %v", err)
		}

		targetDir := t.TempDir()
		targetPath := filepath.Join(targetDir, "usage.sqlite")
		if err := os.WriteFile(targetPath, mainBytes, 0o644); err != nil {
			t.Fatalf("write target main db: %v", err)
		}
		if err := os.WriteFile(targetPath+"-wal", walBytes, 0o644); err != nil {
			t.Fatalf("write target -wal: %v", err)
		}
		assertNoSidecars(t, targetPath, "-shm", "-journal")
		return targetPath
	}

	t.Run("orphaned non-empty wal with missing main DB fails closed", func(t *testing.T) {
		dir := t.TempDir()
		missingPath := filepath.Join(dir, "usage.sqlite")
		if err := os.WriteFile(missingPath+"-wal", []byte("orphaned-wal-bytes"), 0o600); err != nil {
			t.Fatalf("write orphaned -wal: %v", err)
		}
		_, _, err := runCheckCommand(t, "--db-path", missingPath)
		if err == nil {
			t.Fatal("expected error for orphaned -wal with missing main DB")
		}
	})

	t.Run("orphaned non-empty journal with missing main DB fails closed", func(t *testing.T) {
		dir := t.TempDir()
		missingPath := filepath.Join(dir, "usage.sqlite")
		if err := os.WriteFile(missingPath+"-journal", []byte("orphaned-journal-bytes"), 0o600); err != nil {
			t.Fatalf("write orphaned -journal: %v", err)
		}
		_, _, err := runCheckCommand(t, "--db-path", missingPath)
		if err == nil {
			t.Fatal("expected error for orphaned -journal with missing main DB")
		}
	})

	t.Run("cleanly closed WAL DB in writable dir leaves zero wal or shm files without snapshot copy", func(t *testing.T) {
		dbPath := prepareCleanWALDB(t)
		origOpenSnapshot := openSnapshot
		snapshotCalls := 0
		openSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			snapshotCalls++
			return origOpenSnapshot(ctx, path, scratch)
		}
		t.Cleanup(func() { openSnapshot = origOpenSnapshot })

		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check clean WAL DB error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check clean WAL DB = %+v, want required=true", out)
		}
		if snapshotCalls != 0 {
			t.Fatalf("expected 0 snapshot calls for clean WAL DB, got %d", snapshotCalls)
		}
		assertNoSidecars(t, dbPath, "-wal", "-shm", "-journal")
	})

	t.Run("cleanly closed WAL DB in 0555 read-only dir succeeds", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX 0555 directory permissions require unix")
		}
		dbPath := prepareCleanWALDB(t)
		dir := filepath.Dir(dbPath)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatalf("chmod 0555: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check 0555 clean WAL DB error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check 0555 clean WAL DB = %+v, want required=true", out)
		}
		assertNoSidecars(t, dbPath, "-wal", "-shm", "-journal")
	})

	t.Run("non-empty WAL in owner-writable dir reads directly without snapshot copy", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix owner-matched direct WAL read test requires unix")
		}
		dbPath := prepareUncheckpointedWALWithoutSHM(t)
		origOpenSnapshot := openSnapshot
		snapshotCalls := 0
		openSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			snapshotCalls++
			return origOpenSnapshot(ctx, path, scratch)
		}
		t.Cleanup(func() { openSnapshot = origOpenSnapshot })

		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check uncheckpointed WAL DB error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check uncheckpointed WAL DB = %+v, want required=true", out)
		}
		if snapshotCalls != 0 {
			t.Fatalf("expected direct owner WAL open with 0 snapshot calls, got %d", snapshotCalls)
		}
	})

	t.Run("non-empty WAL without shm in 0555 read-only dir reads WAL row via private snapshot", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX 0555 directory permissions require unix")
		}
		dbPath := prepareUncheckpointedWALWithoutSHM(t)
		dir := filepath.Dir(dbPath)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatalf("chmod 0555: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check 0555 uncheckpointed WAL DB error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check 0555 uncheckpointed WAL DB = %+v, want required=true", out)
		}
		assertNoSidecars(t, dbPath, "-shm", "-journal")
	})

	t.Run("TMPDIR inside target dir does not write scratch into target dir", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX 0555 + /tmp fallback test requires unix")
		}
		dbPath := prepareUncheckpointedWALWithoutSHM(t)
		targetDir := filepath.Dir(dbPath)
		nestedTmp := filepath.Join(targetDir, "nested-tmp")
		if err := os.MkdirAll(nestedTmp, 0o700); err != nil {
			t.Fatalf("mkdir nested tmp: %v", err)
		}
		t.Setenv("TMPDIR", nestedTmp)
		// Force snapshot path via read-only target dir (keeping nestedTmp writable so
		// an unguarded snapshot would have written into targetDir/nested-tmp!).
		if err := os.Chmod(targetDir, 0o555); err != nil {
			t.Fatalf("chmod 0555: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(targetDir, 0o700) })

		var observedScratch string
		origOpenSnapshot := openSnapshot
		openSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			observedScratch = scratch
			return origOpenSnapshot(ctx, path, scratch)
		}
		t.Cleanup(func() { openSnapshot = origOpenSnapshot })

		out, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err != nil {
			t.Fatalf("check with TMPDIR inside target dir error: %v", err)
		}
		if !out.Required || out.SourcePath != sourcePath || out.SourceDBSHA256 != validSHA {
			t.Fatalf("check with TMPDIR inside target dir = %+v, want required=true", out)
		}
		if observedScratch == "" || strings.HasPrefix(observedScratch, targetDir) {
			t.Fatalf("snapshot scratch dir %q landed inside target dir %q", observedScratch, targetDir)
		}
		entries, err := os.ReadDir(nestedTmp)
		if err != nil {
			t.Fatalf("readdir nested tmp: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected nestedTmp inside targetDir to stay empty, got %d entries", len(entries))
		}
		assertNoSidecars(t, dbPath, "-shm", "-journal")
	})

	t.Run("corrupt DB without sidecars preserves immutable open error context", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
		if err := os.WriteFile(dbPath, []byte("not-a-valid-sqlite-database"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := runCheckCommand(t, "--db-path", dbPath)
		if err == nil {
			t.Fatal("expected error for corrupt DB")
		}
		if !strings.Contains(err.Error(), "immutable open") {
			t.Fatalf("expected error to preserve immutable open context, got: %v", err)
		}
	})
}

func TestBackfillReaderServerSubcommandNonRetireCancelReturnsError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket server test requires unix")
	}

	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "usage.sqlite")
	db, err := sqliterepo.Open(sourcePath)
	if err != nil {
		t.Fatalf("open source db: %v", err)
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		t.Fatalf("checkpoint source: %v", err)
	}
	_ = db.Close()
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(sourcePath + s)
	}
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])

	sockBase, err := os.MkdirTemp("/tmp", "cpamp-cmd-bfr-nr-*")
	if err != nil {
		t.Fatalf("create short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockBase) })
	sockPath := filepath.Join(sockBase, "cpamp-backfill", "reader.sock")

	t.Setenv(backfillreader.SocketEnvironment, sockPath)
	t.Setenv(backfillreader.SourcePathEnvironment, sourcePath)
	t.Setenv(backfillreader.SourceSHA256Environment, sha)
	t.Setenv(backfillreader.ForbiddenTargetDirEnvironment, targetDir)
	t.Setenv(backfillreader.ManagerUIDEnvironment, strconv.Itoa(os.Geteuid()))
	t.Setenv(backfillreader.ManagerGIDEnvironment, strconv.Itoa(os.Getegid()))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		done <- Run(ctx, []string{"backfill-reader"}, &stdout, &stderr)
	}()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dCtx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://backfill-reader/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !ready {
		t.Fatal("backfill-reader subcommand did not become healthy")
	}

	// Terminate without /v1/retire (same cancellation path as SIGTERM/SIGINT).
	cancel()

	select {
	case runErr := <-done:
		if runErr == nil {
			t.Fatal("expected non-nil error when terminated without /v1/retire")
		}
		if ExitCode(runErr) == 0 {
			t.Fatalf("expected non-zero ExitCode for non-retire termination, got 0 (%v)", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backfill-reader subcommand did not exit on cancellation")
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file remained after non-retire termination: %v", err)
	}
}
