package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
)

func seedActiveWALDatabase(t *testing.T, withLock bool) (string, *sql.DB, *processlock.Lock) {
	t.Helper()
	dir := canonicalTempDir(t)
	dbPath := filepath.Join(dir, databaseFileName)

	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE live_probe (id INTEGER PRIMARY KEY, val TEXT); INSERT INTO live_probe (val) VALUES ('seed')`); err != nil {
		_ = writer.Close()
		t.Fatalf("seed WAL database: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + suffix); err != nil {
			_ = writer.Close()
			t.Fatalf("expected %s to exist: %v", suffix, err)
		}
	}

	var lock *processlock.Lock
	if withLock {
		lock, err = processlock.Acquire(dbPath)
		if err != nil {
			_ = writer.Close()
			t.Fatalf("acquire process lock: %v", err)
		}
	}
	t.Cleanup(func() {
		if lock != nil {
			_ = lock.Close()
		}
		_ = writer.Close()
	})
	return dbPath, writer, lock
}

const liveReadWriterReadyLine = "CPAMP_LIVE_READ_WAL_WRITER_READY"

func runLiveReadWriterChild() {
	dbPath := os.Getenv("CPAMP_TEST_LIVE_READ_WRITER_DB")
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open writer: %v\n", err)
		os.Exit(1)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE live_probe (id INTEGER PRIMARY KEY, val TEXT); INSERT INTO live_probe (val) VALUES ('seed')`); err != nil {
		_ = writer.Close()
		fmt.Fprintf(os.Stderr, "seed WAL database: %v\n", err)
		os.Exit(1)
	}
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		_ = writer.Close()
		fmt.Fprintf(os.Stderr, "acquire process lock: %v\n", err)
		os.Exit(1)
	}
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_, _ = writer.Exec(`INSERT INTO live_probe (val) VALUES ('tick')`)
			}
		}
	}()
	fmt.Println(liveReadWriterReadyLine)
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
	close(stop)
	<-stopped
	_ = lock.Close()
	_ = writer.Close()
}

func startCrossProcessWALWriter(t *testing.T, testName, dbPath string) func() {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^"+testName+"$")
	cmd.Env = append(
		os.Environ(),
		"CPAMP_TEST_LIVE_READ_WRITER_CHILD=1",
		"CPAMP_TEST_LIVE_READ_WRITER_DB="+dbPath,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		t.Fatalf("stdout pipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		t.Fatalf("start child WAL writer: %v", err)
	}
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()
	var stopped atomic.Bool
	halt := func() {
		if stopped.CompareAndSwap(false, true) {
			_ = stdin.Close()
			select {
			case <-waitDone:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-waitDone
			}
		}
	}
	t.Cleanup(halt)

	ready := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == liveReadWriterReadyLine {
				ready <- nil
				return
			}
		}
		if err := scanner.Err(); err != nil {
			ready <- err
			return
		}
		ready <- errors.New("child WAL writer exited before signaling ready")
	}()
	select {
	case err := <-ready:
		if err != nil {
			halt()
			t.Fatalf("child WAL writer failed to start: %v; stderr=%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		halt()
		t.Fatalf("timed out waiting for child WAL writer; stderr=%s", stderr.String())
	}
	return halt
}

func TestLiveReadSucceedsAgainstActiveLockedWALWriter(t *testing.T) {
	if os.Getenv("CPAMP_TEST_LIVE_READ_WRITER_CHILD") == "1" {
		runLiveReadWriterChild()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("live read-only direct open requires Unix ownership and O_RDWR shm checks")
	}
	dir := canonicalTempDir(t)
	dbPath := filepath.Join(dir, databaseFileName)
	halt := startCrossProcessWALWriter(t, "TestLiveReadSucceedsAgainstActiveLockedWALWriter", dbPath)
	defer halt()

	scratchDir := canonicalTempDir(t)
	var fallbackCalls atomic.Int32
	openFallback := func(context.Context, string, string) (*Snapshot, error) {
		fallbackCalls.Add(1)
		return nil, errors.New("snapshot fallback must not run for eligible live WAL database")
	}

	var count int
	err := WithLiveReadOrSnapshotRetry(context.Background(), openFallback, dbPath, scratchDir, func(snap *Snapshot) error {
		if snap.Dir() != "" || snap.Bytes() != 0 || snap.Immutable() {
			t.Fatalf("unexpected live snapshot metadata: dir=%q bytes=%d immutable=%t", snap.Dir(), snap.Bytes(), snap.Immutable())
		}
		if err := snap.DB().QueryRow(`SELECT COUNT(*) FROM live_probe`).Scan(&count); err != nil {
			return err
		}
		if _, writeErr := snap.DB().Exec(`INSERT INTO live_probe (val) VALUES ('forbidden')`); writeErr == nil {
			t.Fatal("expected write statement on live read-only handle to fail")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithLiveReadOrSnapshotRetry: %v", err)
	}
	if count < 1 {
		t.Fatalf("row count = %d, want >= 1", count)
	}
	if got := fallbackCalls.Load(); got != 0 {
		t.Fatalf("snapshot fallback calls = %d, want 0", got)
	}
	entries, err := os.ReadDir(scratchDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratch directory was not kept empty: entries=%v err=%v", entries, err)
	}

	// Parent-directory symlink must canonicalize cleanly to the same DB path.
	linkParent := filepath.Join(canonicalTempDir(t), "dir-link")
	if err := os.Symlink(dir, linkParent); err != nil {
		t.Fatalf("symlink parent dir: %v", err)
	}
	snap, err := OpenLiveReadOnly(context.Background(), filepath.Join(linkParent, databaseFileName))
	if err != nil {
		t.Fatalf("OpenLiveReadOnly via symlinked parent failed: %v", err)
	}
	if snap.path != dbPath {
		_ = snap.Close()
		t.Fatalf("canonical snapshot path = %q, want %q", snap.path, dbPath)
	}
	if err := snap.Close(); err != nil {
		t.Fatalf("close live snapshot: %v", err)
	}
}

func TestLiveReadRejectsIneligibleStatesAndFallsBackToSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix filesystem permission, symlink, and UID checks")
	}
	sentinelFallback := errors.New("fallback-invoked")

	cases := []struct {
		name     string
		withLock bool
		setup    func(t *testing.T, dbPath string)
		verify   func(t *testing.T, dbPath string)
	}{
		{
			name:     "stopped_db_without_lock",
			withLock: false,
		},
		{
			name:     "missing_shm",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if err := os.Remove(dbPath + "-shm"); err != nil {
					t.Fatalf("remove -shm: %v", err)
				}
			},
		},
		{
			name:     "symlinked_shm",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				target := filepath.Join(filepath.Dir(dbPath), "shm-target")
				raw, err := os.ReadFile(dbPath + "-shm")
				if err != nil {
					t.Fatalf("read -shm: %v", err)
				}
				if err := os.WriteFile(target, raw, 0o600); err != nil {
					t.Fatalf("write target: %v", err)
				}
				if err := os.Remove(dbPath + "-shm"); err != nil {
					t.Fatalf("remove -shm: %v", err)
				}
				if err := os.Symlink(target, dbPath+"-shm"); err != nil {
					t.Fatalf("symlink -shm: %v", err)
				}
			},
		},
		{
			name:     "non_empty_journal",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if err := os.WriteFile(dbPath+"-journal", []byte("pending"), 0o600); err != nil {
					t.Fatalf("write -journal: %v", err)
				}
			},
		},
		{
			name:     "read_only_dir_and_db",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				dir := filepath.Dir(dbPath)
				if err := os.Chmod(dbPath, 0o444); err != nil {
					t.Fatalf("chmod db: %v", err)
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatalf("chmod dir: %v", err)
				}
				t.Cleanup(func() {
					_ = os.Chmod(dir, 0o700)
					_ = os.Chmod(dbPath, 0o600)
				})
			},
		},
		{
			name:     "read_only_shm",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				shmPath := dbPath + "-shm"
				if err := os.Chmod(shmPath, 0o444); err != nil {
					t.Fatalf("chmod -shm: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(shmPath, 0o600) })
			},
		},
		{
			name:     "uid_mismatch",
			withLock: true,
			setup: func(t *testing.T, _ string) {
				orig := liveReadEUID
				liveReadEUID = func() int { return orig() + 1 }
				t.Cleanup(func() { liveReadEUID = orig })
			},
		},
		{
			name:     "read_only_dir_only",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				dir := filepath.Dir(dbPath)
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatalf("chmod dir: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			},
		},
		{
			name:     "missing_wal",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if err := os.Remove(dbPath + "-wal"); err != nil {
					t.Fatalf("remove -wal: %v", err)
				}
			},
		},
		{
			name:     "hardlinked_shm",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				peer := filepath.Join(filepath.Dir(dbPath), "shm-peer")
				if err := os.Link(dbPath+"-shm", peer); err != nil {
					t.Fatalf("link -shm: %v", err)
				}
				t.Cleanup(func() { _ = os.Remove(peer) })
			},
		},
		{
			name:     "symlinked_main_db",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				realDB := filepath.Join(filepath.Dir(dbPath), "real-usage.sqlite")
				if err := os.Rename(dbPath, realDB); err != nil {
					t.Fatalf("rename main db: %v", err)
				}
				if err := os.Symlink(realDB, dbPath); err != nil {
					t.Fatalf("symlink main db: %v", err)
				}
			},
		},
		{
			name:     "zero_byte_main_db",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if err := os.Truncate(dbPath, 0); err != nil {
					t.Fatalf("truncate main db: %v", err)
				}
			},
		},
		{
			name:     "owner_read_only_group_writable_dir",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if os.Geteuid() == 0 {
					t.Skip("owner permission bits do not restrict root UID 0")
				}
				dir := filepath.Dir(dbPath)
				if err := os.Chmod(dir, 0o570); err != nil {
					t.Fatalf("chmod dir: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			},
		},
		{
			name:     "zero_byte_shm",
			withLock: true,
			setup: func(t *testing.T, dbPath string) {
				if err := os.Remove(dbPath + "-shm"); err != nil {
					t.Fatalf("remove -shm: %v", err)
				}
				if err := os.WriteFile(dbPath+"-shm", nil, 0o600); err != nil {
					t.Fatalf("write zero-byte -shm: %v", err)
				}
			},
			verify: func(t *testing.T, dbPath string) {
				info, err := os.Lstat(dbPath + "-shm")
				if err != nil {
					t.Fatalf("lstat -shm after rejection: %v", err)
				}
				if info.Size() != 0 {
					t.Fatalf("-shm size changed from 0 to %d bytes", info.Size())
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath, _, _ := seedActiveWALDatabase(t, tc.withLock)
			if tc.setup != nil {
				tc.setup(t, dbPath)
			}
			dir := filepath.Dir(dbPath)
			beforeEntries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read dir before: %v", err)
			}

			if _, err := OpenLiveReadOnly(context.Background(), dbPath); !errors.Is(err, ErrLiveReadIneligible) {
				t.Fatalf("OpenLiveReadOnly err = %v, want ErrLiveReadIneligible", err)
			}

			var fallbackCalls int
			err = WithLiveReadOrSnapshotRetry(context.Background(), func(context.Context, string, string) (*Snapshot, error) {
				fallbackCalls++
				return nil, sentinelFallback
			}, dbPath, canonicalTempDir(t), func(*Snapshot) error {
				t.Fatal("callback must not run when fallback rejects")
				return nil
			})
			if !errors.Is(err, sentinelFallback) {
				t.Fatalf("WithLiveReadOrSnapshotRetry err = %v, want %v", err, sentinelFallback)
			}
			if fallbackCalls != 1 {
				t.Fatalf("fallback calls = %d, want 1", fallbackCalls)
			}

			afterEntries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read dir after: %v", err)
			}
			if len(afterEntries) != len(beforeEntries) {
				t.Fatalf("directory entry count changed: %d -> %d", len(beforeEntries), len(afterEntries))
			}
			if tc.verify != nil {
				tc.verify(t, dbPath)
			}
		})
	}
}

func TestWithLiveReadOrSnapshotRetryErrorHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live read-only direct open requires Unix ownership and O_RDWR shm checks")
	}

	t.Run("deterministic_schema_error_skips_fallback", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		schemaErr := newUpgradeError(UpgradeErrorStoreSchemaOutdated, "outdated schema", nil)
		var fallbackCalls int
		err := WithLiveReadOrSnapshotRetry(context.Background(), func(context.Context, string, string) (*Snapshot, error) {
			fallbackCalls++
			return nil, errors.New("unexpected fallback")
		}, dbPath, canonicalTempDir(t), func(*Snapshot) error {
			return schemaErr
		})
		if !errors.Is(err, schemaErr) {
			t.Fatalf("err = %v, want %v", err, schemaErr)
		}
		if fallbackCalls != 0 {
			t.Fatalf("fallback calls = %d, want 0", fallbackCalls)
		}
	})

	t.Run("cancelled_context_skips_fallback", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var fallbackCalls int
		err := WithLiveReadOrSnapshotRetry(ctx, func(context.Context, string, string) (*Snapshot, error) {
			fallbackCalls++
			return nil, errors.New("unexpected fallback")
		}, dbPath, canonicalTempDir(t), func(*Snapshot) error {
			t.Fatal("callback must not run on cancelled context")
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if fallbackCalls != 0 {
			t.Fatalf("fallback calls = %d, want 0", fallbackCalls)
		}
	})

	t.Run("transient_busy_error_falls_back_to_snapshot", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		scratchDir := canonicalTempDir(t)
		var fallbackCalls int
		var fnCalls int
		var count int
		err := WithLiveReadOrSnapshotRetry(context.Background(), func(ctx context.Context, path, scratch string) (*Snapshot, error) {
			fallbackCalls++
			return OpenSnapshot(ctx, path, scratch)
		}, dbPath, scratchDir, func(snap *Snapshot) error {
			fnCalls++
			if fnCalls == 1 {
				return errors.New("database is locked (SQLITE_BUSY)")
			}
			return snap.DB().QueryRow(`SELECT COUNT(*) FROM live_probe`).Scan(&count)
		})
		if err != nil {
			t.Fatalf("WithLiveReadOrSnapshotRetry: %v", err)
		}
		if fallbackCalls != 1 || fnCalls != 2 || count != 1 {
			t.Fatalf("fallbackCalls=%d fnCalls=%d count=%d, want 1, 2, 1", fallbackCalls, fnCalls, count)
		}
	})

	t.Run("transient_readonly_sqlite_error_falls_back_to_snapshot", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		scratchDir := canonicalTempDir(t)
		var fallbackCalls int
		var fnCalls int
		err := WithLiveReadOrSnapshotRetry(context.Background(), func(ctx context.Context, path, scratch string) (*Snapshot, error) {
			fallbackCalls++
			return OpenSnapshot(ctx, path, scratch)
		}, dbPath, scratchDir, func(snap *Snapshot) error {
			fnCalls++
			if fnCalls == 1 {
				_, writeErr := snap.DB().Exec(`INSERT INTO live_probe (val) VALUES ('ro')`)
				if !isTransientLiveReadError(writeErr) {
					t.Fatalf("expected SQLITE_READONLY to classify as transient live-read error, got %v", writeErr)
				}
				return writeErr
			}
			return nil
		})
		if err != nil {
			t.Fatalf("WithLiveReadOrSnapshotRetry: %v", err)
		}
		if fallbackCalls != 1 || fnCalls != 2 {
			t.Fatalf("fallbackCalls=%d fnCalls=%d, want 1, 2", fallbackCalls, fnCalls)
		}
	})
	t.Run("cancelled_context_overrides_transient_fn_error", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		ctx, cancel := context.WithCancel(context.Background())
		var fallbackCalls int
		err := WithLiveReadOrSnapshotRetry(ctx, func(context.Context, string, string) (*Snapshot, error) {
			fallbackCalls++
			return nil, errors.New("unexpected fallback")
		}, dbPath, canonicalTempDir(t), func(*Snapshot) error {
			cancel()
			return errors.New("database is locked (SQLITE_BUSY)")
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if fallbackCalls != 0 {
			t.Fatalf("fallback calls = %d, want 0", fallbackCalls)
		}
	})
	t.Run("panic_in_fn_releases_path_lock_and_snapshot", func(t *testing.T) {
		dbPath, _, _ := seedActiveWALDatabase(t, true)
		canonPath, err := canonicalizeLiveReadPath(dbPath)
		if err != nil {
			t.Fatalf("canonicalizeLiveReadPath: %v", err)
		}
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = WithLiveReadOrSnapshotRetry(context.Background(), func(context.Context, string, string) (*Snapshot, error) {
				t.Fatal("unexpected snapshot fallback")
				return nil, nil
			}, dbPath, canonicalTempDir(t), func(*Snapshot) error {
				panic("synthetic live-read panic")
			})
		}()
		if recovered != "synthetic live-read panic" {
			t.Fatalf("recovered panic = %v, want synthetic live-read panic", recovered)
		}
		liveReadPathMutexesMu.Lock()
		_, leaked := liveReadPathMutexes[canonPath]
		liveReadPathMutexesMu.Unlock()
		if leaked {
			t.Fatalf("liveReadPathMutexes retained entry for %s after panic", canonPath)
		}
		var count int
		if err := WithLiveReadOrSnapshotRetry(context.Background(), func(context.Context, string, string) (*Snapshot, error) {
			t.Fatal("unexpected snapshot fallback after panic recovery")
			return nil, nil
		}, dbPath, canonicalTempDir(t), func(snap *Snapshot) error {
			return snap.DB().QueryRow(`SELECT COUNT(*) FROM live_probe`).Scan(&count)
		}); err != nil {
			t.Fatalf("subsequent WithLiveReadOrSnapshotRetry after panic failed: %v", err)
		}
		if count != 1 {
			t.Fatalf("count = %d, want 1", count)
		}
	})
}

func TestLiveReadRootCrossUIDRequiresNoCreateFence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix UID policy")
	}
	if os.Geteuid() == 0 {
		t.Skip("requires non-root owner UID to verify cross-UID root rejection without fence")
	}
	dbPath, _, _ := seedActiveWALDatabase(t, true)
	mainInfo, err := inspectSnapshotSourceFile(dbPath)
	if err != nil {
		t.Fatalf("inspect main: %v", err)
	}
	walInfo, err := inspectSnapshotSourceFile(dbPath + "-wal")
	if err != nil {
		t.Fatalf("inspect wal: %v", err)
	}
	shmInfo, err := inspectSnapshotSourceFile(dbPath + "-shm")
	if err != nil {
		t.Fatalf("inspect shm: %v", err)
	}
	orig := liveReadEUID
	liveReadEUID = func() int { return 0 }
	t.Cleanup(func() { liveReadEUID = orig })

	if _, ok := liveReadEligiblePlatform(dbPath, mainInfo, walInfo, shmInfo, false); ok {
		t.Fatal("expected root cross-UID live read to be rejected when noCreateEnforced is false")
	}
}
