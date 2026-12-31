package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenRetriesTransientSQLiteBusyDuringMigration(t *testing.T) {
	t.Run("real write lock released before retry budget", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "locked.sqlite")
		blocker, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = blocker.Close() }()

		ctx := context.Background()
		conn, err := blocker.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
			_ = conn.Close()
			t.Fatal(err)
		}

		go func() {
			time.Sleep(150 * time.Millisecond)
			_, _ = conn.ExecContext(ctx, `COMMIT`)
			_ = conn.Close()
		}()

		db, err := Open(path)
		if err != nil {
			t.Fatalf("Open failed while transient write lock was released: %v", err)
		}
		defer func() { _ = db.Close() }()
	})

	t.Run("migrator retries transient SQLITE_BUSY and succeeds", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "retry-busy.sqlite")
		busyErr := triggerRealSQLiteBusyError(t)
		if !isSQLiteBusyOrLocked(busyErr) {
			t.Fatalf("expected isSQLiteBusyOrLocked to classify %v as busy", busyErr)
		}

		var attempts atomic.Int32
		db, waitClosed, err := openTrackedWithMigrator(Options{Path: path}, func(db *sql.DB) error {
			if attempts.Add(1) <= 2 {
				return fmt.Errorf("create derived cleanup job schema: %w", busyErr)
			}
			return Migrate(db)
		})
		if err != nil {
			t.Fatalf("expected openTrackedWithMigrator to succeed after retries, got: %v", err)
		}
		defer func() {
			_ = db.Close()
			waitClosed()
		}()
		if got := attempts.Load(); got != 3 {
			t.Fatalf("expected 3 migration attempts, got %d", got)
		}
	})

	t.Run("non-busy error fails immediately without retry", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "non-busy.sqlite")
		sentinel := errors.New("foreign key constraint failed")

		var attempts atomic.Int32
		start := time.Now()
		_, _, err := openTrackedWithMigrator(Options{Path: path}, func(_ *sql.DB) error {
			attempts.Add(1)
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel error, got: %v", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("expected exactly 1 attempt for non-busy error, got %d", got)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("non-busy error should fail immediately, took %v", elapsed)
		}
	})
}
func TestOpenConcurrentPreAdoptionSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent-pre-adoption.sqlite")
	seedPreAdoptionKeySchema(t, path)
	const workers = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			db, waitClosed, err := OpenTracked(path)
			if err != nil {
				errs <- err
				return
			}
			var definition string
			if err := db.QueryRow(`select sql from sqlite_master where type='table' and name='fresh_client_api_keys'`).Scan(&definition); err != nil {
				_ = db.Close()
				waitClosed()
				errs <- err
				return
			}
			_ = db.Close()
			waitClosed()
			if !strings.Contains(definition, "'adopted'") {
				errs <- fmt.Errorf("origin vocabulary was not widened: %s", definition)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Open failed: %v", err)
	}
}

func triggerRealSQLiteBusyError(t *testing.T) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "busy-trigger.sqlite")
	db1, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db1.Close() }()
	db2, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()

	ctx := context.Background()
	c1, err := db1.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = c1.ExecContext(ctx, `ROLLBACK`)
		_ = c1.Close()
	}()
	if _, err := c1.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.Exec(`pragma busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	_, err = db2.Exec(`create table t(id integer)`)
	if err == nil {
		t.Fatal("expected SQLITE_BUSY error")
	}
	return err
}
