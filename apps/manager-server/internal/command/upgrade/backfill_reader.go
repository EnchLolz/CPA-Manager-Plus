package upgrade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/backfillreader"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

type backfillReaderCheckOutput struct {
	Required       bool   `json:"required"`
	SourcePath     string `json:"sourcePath,omitempty"`
	SourceDBSHA256 string `json:"sourceDbSha256,omitempty"`
}

func runBackfillReader(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("upgrade backfill-reader", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "inspect the target Manager database read-only and print whether deferred historical backfill requires the reader")
	dbPath := flags.String("db-path", "", "Manager SQLite path for --check; defaults to USAGE_DB_PATH or Manager configuration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("%w: backfill-reader does not accept positional arguments", ErrUsage)
	}
	if *check {
		return runBackfillReaderCheck(ctx, *dbPath, stdout)
	}
	if strings.TrimSpace(*dbPath) != "" {
		return fmt.Errorf("%w: --db-path is only valid with --check", ErrUsage)
	}
	return runBackfillReaderServer(ctx)
}

func runBackfillReaderCheck(ctx context.Context, dbPathFlag string, stdout io.Writer) error {
	dbPath, err := resolveManagerDatabasePath(dbPathFlag)
	if err != nil {
		return err
	}
	info, err := os.Lstat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			if !targetDBSidecarsAbsentOrEmpty(dbPath) {
				return errors.New("backfill-reader check: orphaned database sidecar present without main database file")
			}
			return json.NewEncoder(stdout).Encode(backfillReaderCheckOutput{Required: false})
		}
		return fmt.Errorf("inspect target database: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("backfill-reader check: target database path must be a regular file")
	}
	if info.Size() == 0 && targetDBSidecarsAbsentOrEmpty(dbPath) {
		return json.NewEncoder(stdout).Encode(backfillReaderCheckOutput{Required: false})
	}

	var (
		stageAllowsBackfill bool
		rec                 model.UpgradeHistoricalBackfill
		found               bool
	)
	if err := openTargetDBReadOnlyForBackfillCheck(ctx, dbPath, func(db *sql.DB) error {
		stageAllowsBackfill = false
		rec = model.UpgradeHistoricalBackfill{}
		found = false
		var queryErr error
		stageAllowsBackfill, queryErr = upgradeStageAllowsBackfill(ctx, db)
		if queryErr != nil {
			return fmt.Errorf("inspect upgrade_operations stage: %w", queryErr)
		}
		if !stageAllowsBackfill {
			return nil
		}
		rec, found, queryErr = upgradebackfill.New(db).Get(ctx)
		if queryErr != nil {
			return fmt.Errorf("read upgrade_historical_backfill: %w", queryErr)
		}
		return nil
	}); err != nil {
		return err
	}
	if !stageAllowsBackfill || !found {
		return json.NewEncoder(stdout).Encode(backfillReaderCheckOutput{Required: false})
	}

	switch rec.Status {
	case model.UpgradeBackfillStatusPending,
		model.UpgradeBackfillStatusRunning,
		model.UpgradeBackfillStatusPaused,
		model.UpgradeBackfillStatusVerifying:
		sourcePath := strings.TrimSpace(rec.SourcePath)
		sha := strings.ToLower(strings.TrimSpace(rec.SourceDBSHA256))
		if sourcePath == "" || !backfillreader.IsLowerHex64(sha) {
			return errors.New("backfill-reader check: persisted backfill row has invalid sourcePath or sourceDbSha256")
		}
		return json.NewEncoder(stdout).Encode(backfillReaderCheckOutput{
			Required:       true,
			SourcePath:     sourcePath,
			SourceDBSHA256: sha,
		})
	case model.UpgradeBackfillStatusCompleted,
		model.UpgradeBackfillStatusFailed:
		return json.NewEncoder(stdout).Encode(backfillReaderCheckOutput{Required: false})
	default:
		return fmt.Errorf("backfill-reader check: unsupported backfill status %q", rec.Status)
	}
}

func runBackfillReaderServer(ctx context.Context) error {
	socket := strings.TrimSpace(os.Getenv(backfillreader.SocketEnvironment))
	sourcePath := strings.TrimSpace(os.Getenv(backfillreader.SourcePathEnvironment))
	sourceSHA256 := strings.ToLower(strings.TrimSpace(os.Getenv(backfillreader.SourceSHA256Environment)))
	if socket == "" || !filepath.IsAbs(socket) {
		return fmt.Errorf("%w: %s must be an absolute Unix socket path", ErrUsage, backfillreader.SocketEnvironment)
	}
	if sourcePath == "" || !filepath.IsAbs(sourcePath) {
		return fmt.Errorf("%w: %s must be an absolute path", ErrUsage, backfillreader.SourcePathEnvironment)
	}
	if !backfillreader.IsLowerHex64(sourceSHA256) {
		return fmt.Errorf("%w: %s must be a 64-character hex SHA-256 digest", ErrUsage, backfillreader.SourceSHA256Environment)
	}
	identity, err := backfillreader.ResolveManagerIdentityFromEnv()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	forbiddenTargetDir := resolveBackfillForbiddenTargetDir()
	allowedSourceRoot := strings.TrimSpace(os.Getenv(backfillreader.AllowedSourceRootEnvironment))
	if allowedSourceRoot != "" && !filepath.IsAbs(allowedSourceRoot) {
		return fmt.Errorf("%w: %s must be an absolute path when set", ErrUsage, backfillreader.AllowedSourceRootEnvironment)
	}

	svc, err := backfillreader.New(backfillreader.Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sourceSHA256,
		ForbiddenTargetDir: forbiddenTargetDir,
		AllowedSourceRoot:  allowedSourceRoot,
		SocketPath:         socket,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUsage, err)
	}
	defer func() { _ = svc.Close() }()

	sigCtx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := backfillreader.Serve(sigCtx, socket, svc, identity); err != nil {
		return err
	}
	if !svc.Retired() {
		return errors.New("backfill-reader terminated before retirement")
	}
	return nil
}

func resolveBackfillForbiddenTargetDir() string {
	if explicit := strings.TrimSpace(os.Getenv(backfillreader.ForbiddenTargetDirEnvironment)); explicit != "" {
		return filepath.Clean(explicit)
	}
	if dbPath := strings.TrimSpace(os.Getenv("USAGE_DB_PATH")); dbPath != "" {
		return filepath.Dir(filepath.Clean(dbPath))
	}
	if dataDir := strings.TrimSpace(os.Getenv("USAGE_DATA_DIR")); dataDir != "" {
		return filepath.Clean(dataDir)
	}
	if dataDir := strings.TrimSpace(os.Getenv("CPAMP_DATA_DIR")); dataDir != "" {
		return filepath.Clean(dataDir)
	}
	return "/data"
}

func openTargetDBReadOnlyForBackfillCheck(ctx context.Context, dbPath string, fn func(*sql.DB) error) error {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return fmt.Errorf("open target database read-only: %w", err)
	}
	absPath = filepath.Clean(absPath)

	runSnapshot := func() (callbackErr error, snapErr error) {
		scratchDir, scratchErr := resolveBackfillCheckScratchDir(absPath)
		if scratchErr != nil {
			return nil, scratchErr
		}
		err := upgradeservice.WithSnapshotRetry(ctx, openSnapshot, absPath, scratchDir, func(snapshot *upgradeservice.Snapshot) error {
			callbackErr = fn(snapshot.DB())
			return callbackErr
		})
		if err == nil {
			return nil, nil
		}
		if callbackErr != nil && err == callbackErr {
			return callbackErr, nil
		}
		return nil, err
	}

	var immErr error
	if targetDBSidecarsAbsentOrEmpty(absPath) {
		preInfo, preErr := statRegularNoSymlink(absPath)
		if preErr == nil {
			var db *sql.DB
			db, immErr = openSQLiteImmutableReadOnly(ctx, absPath)
			if immErr == nil {
				fnErr := fn(db)
				_ = db.Close()
				postInfo, postErr := statRegularNoSymlink(absPath)
				unchanged := postErr == nil &&
					os.SameFile(preInfo, postInfo) &&
					postInfo.Size() == preInfo.Size() &&
					postInfo.ModTime().Equal(preInfo.ModTime()) &&
					targetDBSidecarsAbsentOrEmpty(absPath)
				if unchanged {
					return fnErr
				}
				// Database or sidecars changed during the immutable read; fall
				// through to the WAL/snapshot path for a consistent read.
			}
		}
	}

	if canDirectOpenTargetWAL(absPath) {
		db, walErr := openSQLiteDirectWALReadOnly(ctx, absPath)
		if walErr == nil {
			fnErr := fn(db)
			_ = db.Close()
			return fnErr
		}
		cbErr, snapErr := runSnapshot()
		if cbErr != nil {
			return cbErr
		}
		if snapErr != nil {
			if immErr != nil {
				return fmt.Errorf("open target database read-only: immutable open (%w); direct wal open (%w); snapshot fallback (%w)", immErr, walErr, snapErr)
			}
			return fmt.Errorf("open target database read-only: direct wal open (%w); snapshot fallback (%w)", walErr, snapErr)
		}
		return nil
	}

	cbErr, snapErr := runSnapshot()
	if cbErr != nil {
		return cbErr
	}
	if snapErr != nil {
		if immErr != nil {
			return fmt.Errorf("open target database read-only: immutable open (%w); snapshot fallback (%w)", immErr, snapErr)
		}
		return fmt.Errorf("open target database read-only: %w", snapErr)
	}
	return nil
}

func statRegularNoSymlink(absPath string) (os.FileInfo, error) {
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("target database path is not a regular file")
	}
	return info, nil
}

func resolveBackfillCheckScratchDir(absDBPath string) (string, error) {
	targetRoot := upgradeservice.ScratchRoot{
		Label: "the target database directory",
		Dir:   filepath.Dir(absDBPath),
	}
	if err := upgradeservice.ValidateScratchRoots("", targetRoot); err == nil {
		return os.TempDir(), nil
	}
	if runtime.GOOS != "windows" {
		if err := upgradeservice.ValidateScratchRoots("/tmp", targetRoot); err == nil {
			return "/tmp", nil
		}
	}
	return "", errors.New("backfill-reader check: no scratch directory available outside target database directory")
}

func openSQLiteImmutableReadOnly(ctx context.Context, absPath string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := &url.URL{Scheme: "file", Path: uriPath}
	q := dsn.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	q.Add("_pragma", "query_only(1)")
	dsn.RawQuery = q.Encode()

	return openAndProbeReadOnlySQLite(ctx, dsn.String())
}

func openSQLiteDirectWALReadOnly(ctx context.Context, absPath string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := &url.URL{Scheme: "file", Path: uriPath}
	q := dsn.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(2000)")
	q.Add("_pragma", "query_only(1)")
	dsn.RawQuery = q.Encode()

	return openAndProbeReadOnlySQLite(ctx, dsn.String())
}

func openAndProbeReadOnlySQLite(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	var probe int
	if err := db.QueryRowContext(ctx, `select 1 from sqlite_master limit 1`).Scan(&probe); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func targetDBSidecarsAbsentOrEmpty(absPath string) bool {
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Lstat(absPath + suffix)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != 0 {
			return false
		}
	}
	return true
}

func upgradeStageAllowsBackfill(ctx context.Context, db *sql.DB) (bool, error) {
	var tableCount int
	if err := db.QueryRowContext(ctx, `select count(*) from sqlite_master where type = 'table' and name = 'upgrade_operations'`).Scan(&tableCount); err != nil {
		return false, err
	}
	if tableCount == 0 {
		return true, nil
	}
	var stage string
	err := db.QueryRowContext(ctx, `select stage from upgrade_operations where id = 1`).Scan(&stage)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return model.UpgradeStage(strings.TrimSpace(stage)) == model.UpgradeStageComplete, nil
}
