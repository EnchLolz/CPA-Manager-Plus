// Package adoptlegacy turns a copy of a 1.x Manager database into one that 2.x
// opens in place, at the same addresses. Upstream's `upgrade` command instead
// builds a new store behind new URL prefixes and refuses databases with tables of
// its own, such as this fork's shared keys. Personal fork addition.
package adoptlegacy

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	_ "modernc.org/sqlite"
)

// Run migrates the database at --db-path. The caller works on a copy: 1.x cannot
// open the result.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("adopt-v1-data", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("db-path", "", "copy of a stopped 1.x usage.sqlite")
	create := fs.Bool("create-empty", false, "create a new empty 2.x database instead, for smoke tests")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *path == "" {
		return errors.New("--db-path is required")
	}
	if *create {
		return createEmpty(ctx, *path)
	}
	kind, err := classify(ctx, *path)
	if err != nil {
		return err
	}
	switch kind {
	case legacypreflight.SourceKindNativeV2:
		_, _ = fmt.Fprintln(stdout, "Already a 2.x database.")
		return nil
	case legacypreflight.SourceKindLegacyManager:
	default:
		return fmt.Errorf("not a 1.x Manager database (%s)", kind)
	}

	lock, err := processlock.Acquire(*path)
	if err != nil {
		return fmt.Errorf("stop Manager Server first: %w", err)
	}
	defer func() { _ = lock.Close() }()
	started := time.Now()
	before, err := tableCounts(ctx, *path)
	if err != nil {
		return err
	}
	st, err := store.Open(*path)
	if err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	err = st.EnsureSharedKeys(ctx)
	if closeErr := st.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Schema migrated in %s\n", time.Since(started).Round(time.Second))

	db, err := sql.Open("sqlite", *path)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	result, err := sqliterepo.CleanupDerivedOffline(ctx, db)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("prepare indexes: %w", err)
	}
	_, _ = fmt.Fprintf(stdout, "Prepared %d indexes, %s in total\n", result.PreparedIndexes, time.Since(started).Round(time.Second))

	after, err := tableCounts(ctx, *path)
	if err != nil {
		return err
	}
	for table, count := range before {
		if after[table] != count {
			return fmt.Errorf("%s changed from %d to %d rows", table, count, after[table])
		}
	}
	_, _ = fmt.Fprintf(stdout, "Kept %d requests, %d prices, %d quota snapshots, %d shared keys\n",
		after["usage_events"], after["model_prices"], after["account_quota_snapshots"], after["shared_keys"])
	return nil
}

// createEmpty prepares what 2.x otherwise only creates through its setup wizard.
func createEmpty(ctx context.Context, path string) error {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the database already exists")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	err = st.EnsureSharedKeys(ctx)
	if err == nil {
		// 2.x refuses a database nobody has set up.
		err = st.SaveBootstrapState(ctx, store.BootstrapState{Version: 1})
	}
	if closeErr := st.Close(); err == nil {
		err = closeErr
	}
	return err
}

func classify(ctx context.Context, path string) (string, error) {
	dir := filepath.Dir(path)
	report, err := legacypreflight.Inspect(ctx, sqliterepo.InspectionPaths{
		Database: path, DataKey: filepath.Join(dir, "data.key"),
		Config: filepath.Join(dir, "config.json"), Archives: filepath.Join(dir, "usage-archives"),
	}, legacypreflight.Options{SourceStopped: true})
	if err != nil {
		return "", fmt.Errorf("inspect database: %w", err)
	}
	return report.SourceKind, nil
}

// Tables that hold what cannot be rebuilt.
func tableCounts(ctx context.Context, path string) (map[string]int64, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	counts := map[string]int64{}
	for _, table := range []string{"usage_events", "model_prices", "api_key_aliases", "settings", "shared_keys", "account_quota_snapshots", "account_quota_observations", "account_quota_cycles"} {
		var exists bool
		if err := db.QueryRowContext(ctx, `select exists(select 1 from sqlite_master where type='table' and name=?)`, table).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		var count int64
		if err := db.QueryRowContext(ctx, `select count(*) from `+table).Scan(&count); err != nil {
			return nil, err
		}
		counts[table] = count
	}
	return counts, nil
}
