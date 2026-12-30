//go:build unix

package backfillreader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

func currentTestIdentity() ManagerIdentity {
	return ManagerIdentity{
		UID: os.Geteuid(),
		GID: os.Getegid(),
	}
}

func makeShortSocketPath(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "cpamp-bfr-*")
	if err != nil {
		t.Fatalf("create short socket base dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	return filepath.Join(base, "cpamp-backfill", "reader.sock")
}

func waitSocketHealthz(t *testing.T, sockPath string, timeout time.Duration) {
	t.Helper()
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		},
		Timeout: 500 * time.Millisecond,
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://backfill-reader/healthz")
		if err == nil {
			var body worker.BackfillReaderHealthResponse
			decErr := json.NewDecoder(resp.Body).Decode(&body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && decErr == nil && body.OK {
				return
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("backfill reader socket %s did not report healthy within %s", sockPath, timeout)
}

func TestServeRejectsSymlinkParentAndOccupiedFile(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	t.Run("symlink parent dir rejected", func(t *testing.T) {
		base, err := os.MkdirTemp("/tmp", "cpamp-bfr-sym-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
		realParent := filepath.Join(base, "real")
		if err := os.MkdirAll(realParent, 0o700); err != nil {
			t.Fatal(err)
		}
		symParent := filepath.Join(base, "link")
		if err := os.Symlink(realParent, symParent); err != nil {
			t.Fatal(err)
		}
		sockPath := filepath.Join(symParent, "sub", "reader.sock")
		err = Serve(context.Background(), sockPath, svc, currentTestIdentity())
		if err == nil || !strings.Contains(err.Error(), "socket_parent_invalid") {
			t.Fatalf("Serve with symlink parent = %v, want socket_parent_invalid", err)
		}
	})

	t.Run("non-socket file at socket path rejected", func(t *testing.T) {
		sockPath := makeShortSocketPath(t)
		if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sockPath, []byte("not-a-socket"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := Serve(context.Background(), sockPath, svc, currentTestIdentity())
		if err == nil || !strings.Contains(err.Error(), "socket_occupied") {
			t.Fatalf("Serve with regular file at socket path = %v, want socket_occupied", err)
		}
	})
}

func TestEndToEndWorkerBackfillOverRealUnixSocketAndRetire(t *testing.T) {
	t.Run("healthy", func(t *testing.T) { runSocketBackfill(t, false) })
	t.Run("pause and repair", func(t *testing.T) { runSocketBackfill(t, true) })
}

func runSocketBackfill(t *testing.T, exerciseRetry bool) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	// Create frozen legacy source with 12 cold events spanning two UTC days + 3 hot events.
	hotCutoff := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	day1Base := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 12, day1Base)

	// Open target v2 store and seed the pending backfill record.
	targetDBPath := filepath.Join(targetDir, "usage.sqlite")
	st, err := store.Open(targetDBPath)
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	tx, err := st.SQLDB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sha,
		SourceFingerprint:    sha,
		HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     12,
		CursorSourceEventID:  0,
		TotalSourceEvents:    12,
		HotCopiedEvents:      0,
		UpdatedAtMS:          time.Now().UnixMilli(),
	}); err != nil {
		_ = tx.Rollback()
		t.Fatalf("InitTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit backfill init: %v", err)
	}

	// Start real backfillreader UDS server over a real Unix socket.
	sockPath := makeShortSocketPath(t)
	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New backfillreader service: %v", err)
	}
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
	}()
	waitSocketHealthz(t, sockPath, 5*time.Second)

	// Run real UpgradeHistoricalBackfillWorker backed by SocketReadOnlyBackfillSource.
	var completedCalled atomic.Bool
	w := worker.NewUpgradeHistoricalBackfillWorker(st, worker.UpgradeHistoricalBackfillOptions{
		BatchSize:          4,
		BatchInterval:      -1,
		PauseRetryInterval: 20 * time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		SourceFactory: func(string) worker.HistoricalBackfillSource {
			return worker.NewSocketReadOnlyBackfillSource(sockPath)
		},
		OnCompleted: func() {
			completedCalled.Store(true)
		},
	})
	workerCtx, cancelWorker := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelWorker()
	if exerciseRetry {
		if err := os.Rename(sourcePath, sourcePath+".good"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB().Exec(`create trigger pause_batch before insert on usage_events
			when new.timestamp_ms = ` + strconv.FormatInt(day1Base+7000, 10) + `
			begin select raise(abort, 'batch interrupted'); end`); err != nil {
			t.Fatal(err)
		}
	}
	w.Start(workerCtx)
	if exerciseRetry {
		defer func() { cancelWorker(); w.Wait() }()
		repo := upgradebackfill.New(st.SQLDB())
		// FailedAttempts spans faults until a batch commits. Require a further
		// failure after the first matching pause for each fault, not just a total.
		waitPaused := func(cursor int64, message string) {
			t.Helper()
			firstAttempts := -1
			for {
				rec, found, err := repo.Get(workerCtx)
				if err != nil || !found || rec.Status == model.UpgradeBackfillStatusFailed || svc.Retired() {
					t.Fatalf("waiting for %q: status=%s err=%v", message, rec.Status, err)
				}
				if rec.Status == model.UpgradeBackfillStatusPaused && strings.Contains(rec.LastError, message) {
					if rec.CursorSourceEventID != cursor || rec.VerifiedAtMS != nil || completedCalled.Load() {
						t.Fatalf("unexpected progress during %q: cursor=%d", message, rec.CursorSourceEventID)
					}
					if firstAttempts < 0 {
						firstAttempts = rec.FailedAttempts
					} else if rec.FailedAttempts > firstAttempts {
						return
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		waitPaused(0, worker.ErrBackfillSourceUnavailable.Error())
		if err := os.WriteFile(sourcePath+"-wal", []byte("nonempty"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sourcePath, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitPaused(0, worker.ErrBackfillSourceSidecarPresent.Error())
		if err := os.Remove(sourcePath + "-wal"); err != nil {
			t.Fatal(err)
		}
		waitPaused(0, worker.ErrBackfillSourceChanged.Error())
		if err := os.Rename(sourcePath+".good", sourcePath); err != nil {
			t.Fatal(err)
		}
		waitPaused(4, "batch interrupted")
		var rows, ledger int
		if err := st.SQLDB().QueryRow(`select (select count(*) from usage_events),
			(select count(*) from usage_event_identity_ledger)`).Scan(&rows, &ledger); err != nil || rows != 4 || ledger != 4 {
			t.Fatalf("partial batch: rows=%d ledger=%d err=%v", rows, ledger, err)
		}
		if _, err := st.SQLDB().Exec(`drop trigger pause_batch`); err != nil {
			t.Fatal(err)
		}
	}
	w.Wait()

	if !completedCalled.Load() {
		t.Fatal("OnCompleted was not invoked after socket-backed backfill")
	}

	rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("read backfill state: found=%t err=%v", found, err)
	}
	if rec.Status != model.UpgradeBackfillStatusCompleted {
		t.Fatalf("backfill status = %q, want completed (lastErr=%q)", rec.Status, rec.LastError)
	}
	if rec.BackfilledEvents != 12 {
		t.Fatalf("BackfilledEvents = %d, want 12", rec.BackfilledEvents)
	}
	view := rec.ToStatusView()
	if !view.CanRemoveSourceMount {
		t.Fatalf("CanRemoveSourceMount = false, want true")
	}

	var targetCount int
	if err := st.SQLDB().QueryRow(`select count(*) from usage_events`).Scan(&targetCount); err != nil {
		t.Fatalf("count target usage_events: %v", err)
	}
	if targetCount != 12 {
		t.Fatalf("target usage_events count = %d, want 12", targetCount)
	}

	// Verify worker triggered /v1/retire so the UDS server exited cleanly (err == nil) and removed socket.
	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve returned error after /v1/retire: %v", serveErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backfillreader server did not retire cleanly after worker completion")
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file %s still exists after clean retirement: %v", sockPath, err)
	}
}

func TestEndToEndErrorCodeFidelityAndPathRedaction(t *testing.T) {
	t.Run("source_sidecar_present and source_unavailable and source_changed preserve sentinels and redact paths", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()
		baseTS := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
		sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 3, baseTS)

		sockPath := makeShortSocketPath(t)
		svc, err := New(Options{
			SourcePath:         sourcePath,
			SourceSHA256:       sha,
			ForbiddenTargetDir: targetDir,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		serveCtx, cancelServe := context.WithCancel(context.Background())
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
		}()
		t.Cleanup(func() {
			cancelServe()
			<-serveDone
		})
		waitSocketHealthz(t, sockPath, 5*time.Second)

		client := worker.NewSocketReadOnlyBackfillSource(sockPath)
		ctx := context.Background()

		// 1. Non-empty -wal sidecar -> ErrBackfillSourceSidecarPresent, paths redacted.
		walPath := sourcePath + "-wal"
		if err := os.WriteFile(walPath, []byte("non-empty-wal"), 0o600); err != nil {
			t.Fatalf("write wal sidecar: %v", err)
		}
		err = client.Open(ctx, sha)
		if !errors.Is(err, worker.ErrBackfillSourceSidecarPresent) {
			t.Fatalf("Open with non-empty -wal = %v, want ErrBackfillSourceSidecarPresent", err)
		}
		if strings.Contains(err.Error(), sourceDir) || strings.Contains(err.Error(), sockPath) {
			t.Fatalf("sidecar error leaked path: %v", err)
		}
		if err := os.Remove(walPath); err != nil {
			t.Fatalf("remove wal sidecar: %v", err)
		}

		// 2. Valid open, then modify source file -> VerifyFinalIntegrity yields ErrBackfillSourceChanged, paths redacted.
		if err := client.Open(ctx, sha); err != nil {
			t.Fatalf("Open after removing wal: %v", err)
		}
		f, err := os.OpenFile(sourcePath, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatalf("open source for modification: %v", err)
		}
		_, _ = f.WriteString("modified")
		_ = f.Close()

		err = client.VerifyFinalIntegrity(ctx, sha)
		if !errors.Is(err, worker.ErrBackfillSourceChanged) {
			t.Fatalf("VerifyFinalIntegrity after modification = %v, want ErrBackfillSourceChanged", err)
		}
		if strings.Contains(err.Error(), sourceDir) || strings.Contains(err.Error(), sockPath) {
			t.Fatalf("source_changed error leaked path: %v", err)
		}

		// 3. Remove source file -> ErrBackfillSourceUnavailable, paths redacted.
		if err := os.Remove(sourcePath); err != nil {
			t.Fatalf("remove source: %v", err)
		}
		err = client.Open(ctx, sha)
		if !errors.Is(err, worker.ErrBackfillSourceUnavailable) {
			t.Fatalf("Open after source removal = %v, want ErrBackfillSourceUnavailable", err)
		}
		if strings.Contains(err.Error(), sourceDir) || strings.Contains(err.Error(), sockPath) {
			t.Fatalf("source_unavailable error leaked path: %v", err)
		}
		_ = client.Close()
	})
}

func TestPeerCredentialRejectionReturnsForbidden(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	sockPath := makeShortSocketPath(t)
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	// Use a different non-root identity so the current non-root process fails peer credential check.
	if os.Geteuid() == 0 {
		_ = ln.Close()
		t.Skip("peer credential refusal test expects non-root test UID")
	}
	deniedIdentity := ManagerIdentity{
		UID: os.Geteuid() + 1,
		GID: os.Getegid() + 1,
	}
	serveCtx, cancelServe := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if state, ok := r.Context().Value(peerContextKey{}).(peerState); !ok || !state.enforced || !state.allowed {
				svc.writeError(w, http.StatusForbidden, worker.BackfillReaderCodeSourceUnavailable, "peer credentials not permitted")
				return
			}
			svc.ServeHTTP(w, r)
		}),
		ConnContext: connectionContextFor(deniedIdentity),
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- serveHTTPOnListener(serveCtx, ln, srv)
	}()
	t.Cleanup(func() {
		cancelServe()
		<-serveDone
	})

	src := worker.NewSocketReadOnlyBackfillSource(sockPath)
	err = src.Open(context.Background(), sha)
	if !errors.Is(err, worker.ErrBackfillSourceUnavailable) {
		t.Fatalf("Open from non-matching peer = %v, want ErrBackfillSourceUnavailable", err)
	}
	if !strings.Contains(err.Error(), "peer credentials not permitted") {
		t.Fatalf("unexpected peer rejection message: %v", err)
	}
}

func TestEndToEndTerminalVerificationFailureRetiresServer(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	hotCutoff := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	day1Base := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 4, day1Base)

	targetDBPath := filepath.Join(targetDir, "usage.sqlite")
	st, err := store.Open(targetDBPath)
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Seed backfill with cursor already at SourceMaxEventID so worker goes straight to verification
	// where a cold-window count mismatch (0 copied vs 4 in source) fails verification terminally.
	tx, err := st.SQLDB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusRunning,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sha,
		SourceFingerprint:    sha,
		HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     4,
		CursorSourceEventID:  4,
		TotalSourceEvents:    4,
		UpdatedAtMS:          time.Now().UnixMilli(),
	}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	sockPath := makeShortSocketPath(t)
	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
	}()
	waitSocketHealthz(t, sockPath, 5*time.Second)

	w := worker.NewUpgradeHistoricalBackfillWorker(st, worker.UpgradeHistoricalBackfillOptions{
		BatchSize:          4,
		BatchInterval:      -1,
		PauseRetryInterval: 20 * time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		SourceFactory: func(string) worker.HistoricalBackfillSource {
			return worker.NewSocketReadOnlyBackfillSource(sockPath)
		},
	})
	workerCtx, cancelWorker := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelWorker()
	w.Start(workerCtx)
	w.Wait()

	rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("get backfill state: found=%t err=%v", found, err)
	}
	if rec.Status != model.UpgradeBackfillStatusFailed {
		t.Fatalf("backfill status = %q, want failed", rec.Status)
	}

	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve returned error after terminal-failure retire: %v", serveErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backfillreader server did not retire cleanly after terminal worker failure")
	}
}

func TestBackfillReaderHTTPServerTimeoutsAlignedForLargeDB(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	srv := newBackfillReaderHTTPServer(svc, currentTestIdentity())
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("ReadHeaderTimeout = %s, want 10s", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout != 30*time.Second {
		t.Fatalf("ReadTimeout = %s, want 30s", srv.ReadTimeout)
	}
	if srv.WriteTimeout != 15*time.Minute {
		t.Fatalf("WriteTimeout = %s, want 15m", srv.WriteTimeout)
	}
	if srv.IdleTimeout != 2*time.Minute {
		t.Fatalf("IdleTimeout = %s, want 2m", srv.IdleTimeout)
	}
}

func TestServeRejectsSymlinkAndFileSocketDirAndAppliesPrivatePermissions(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	t.Run("symlink socket dir rejected", func(t *testing.T) {
		base, err := os.MkdirTemp("/tmp", "cpamp-bfr-sdir-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
		realDir := filepath.Join(base, "real")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(base, "cpamp-backfill")
		if err := os.Symlink(realDir, symDir); err != nil {
			t.Fatal(err)
		}
		err = Serve(context.Background(), filepath.Join(symDir, "reader.sock"), svc, currentTestIdentity())
		if err == nil || !strings.Contains(err.Error(), "socket_dir_invalid") {
			t.Fatalf("Serve with symlink socket dir = %v, want socket_dir_invalid", err)
		}
	})

	t.Run("regular file socket dir rejected", func(t *testing.T) {
		base, err := os.MkdirTemp("/tmp", "cpamp-bfr-fdir-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
		fileDir := filepath.Join(base, "cpamp-backfill")
		if err := os.WriteFile(fileDir, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		err = Serve(context.Background(), filepath.Join(fileDir, "reader.sock"), svc, currentTestIdentity())
		if err == nil || !strings.Contains(err.Error(), "socket_dir_invalid") {
			t.Fatalf("Serve with file socket dir = %v, want socket_dir_invalid", err)
		}
	})

	t.Run("socket dir and socket receive private modes via descriptor without umask mutation", func(t *testing.T) {
		sockPath := makeShortSocketPath(t)
		serveCtx, cancelServe := context.WithCancel(context.Background())
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
		}()
		t.Cleanup(func() {
			cancelServe()
			<-serveDone
		})
		waitSocketHealthz(t, sockPath, 5*time.Second)

		dirInfo, err := os.Lstat(filepath.Dir(sockPath))
		if err != nil {
			t.Fatalf("lstat socket dir: %v", err)
		}
		sockInfo, err := os.Lstat(sockPath)
		if err != nil {
			t.Fatalf("lstat socket: %v", err)
		}
		wantDirMode, wantSockMode := os.FileMode(0o700), os.FileMode(0o600)
		if os.Geteuid() == 0 {
			wantDirMode, wantSockMode = socketPermissionsForGID(currentTestIdentity().GID)
		}
		if dirInfo.Mode().Perm() != wantDirMode {
			t.Fatalf("socket dir perm = %#o, want %#o", dirInfo.Mode().Perm(), wantDirMode)
		}
		if sockInfo.Mode().Perm() != wantSockMode {
			t.Fatalf("socket perm = %#o, want %#o", sockInfo.Mode().Perm(), wantSockMode)
		}
	})
}

func TestServeRefusesActiveSocketAndGuardsOwnedUnlink(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc1, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New svc1: %v", err)
	}
	svc2, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New svc2: %v", err)
	}
	t.Cleanup(func() {
		_ = svc1.Close()
		_ = svc2.Close()
	})

	sockPath := makeShortSocketPath(t)
	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(serveCtx, sockPath, svc1, currentTestIdentity())
	}()
	t.Cleanup(func() {
		cancelServe()
		<-serveDone
	})
	waitSocketHealthz(t, sockPath, 5*time.Second)

	// Second Serve at the active socket path must fail closed without disrupting the first listener.
	err = Serve(context.Background(), sockPath, svc2, currentTestIdentity())
	if err == nil || !strings.Contains(err.Error(), "socket_active") {
		t.Fatalf("second Serve on active socket = %v, want socket_active", err)
	}
	waitSocketHealthz(t, sockPath, 2*time.Second)

	// Replacing the socket file with another inode must prevent removeOwnedSocket from unlinking it.
	otherSock := makeShortSocketPath(t)
	if err := os.MkdirAll(filepath.Dir(otherSock), 0o700); err != nil {
		t.Fatal(err)
	}
	lnA, err := net.Listen("unix", otherSock)
	if err != nil {
		t.Fatal(err)
	}
	lnA.(*net.UnixListener).SetUnlinkOnClose(false)
	defer func() { _ = lnA.Close() }()
	idA := statSocketIdentity(otherSock)
	// Remove the path while lnA remains open so the kernel keeps idA's inode allocated
	// and cannot recycle the same inode number for lnB on ext4/tmpfs.
	if err := os.Remove(otherSock); err != nil {
		t.Fatal(err)
	}
	lnB, err := net.Listen("unix", otherSock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lnB.Close() }()
	if idB := statSocketIdentity(otherSock); idB == idA {
		t.Fatalf("expected distinct inode for replacement socket, both were %+v", idA)
	}
	removeOwnedSocket(otherSock, idA)
	if _, err := os.Lstat(otherSock); err != nil {
		t.Fatalf("removeOwnedSocket unlinked replacement socket with different inode: %v", err)
	}
}

func TestEndToEndWorkerBackfillByteBoundedBatchesAndOversizedRow(t *testing.T) {
	createLargeRowSourceDB := func(t *testing.T, dir string, count, payloadBytes int, baseTS int64) (string, string) {
		t.Helper()
		sourcePath := filepath.Join(dir, "usage.sqlite")
		db, err := sqliterepo.Open(sourcePath)
		if err != nil {
			t.Fatalf("open source db: %v", err)
		}
		blob := strings.Repeat("z", payloadBytes)
		for i := 1; i <= count; i++ {
			ts := baseTS + int64(i)*1000
			if _, err := db.Exec(`insert into usage_events (
				id, event_hash, timestamp_ms, timestamp, model, raw_json,
				input_tokens, output_tokens, total_tokens, created_at_ms
			) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				i, "large-hash-"+strconv.Itoa(i), ts, time.UnixMilli(ts).UTC().Format(time.RFC3339Nano),
				"gpt-5", `{"data":"`+blob+`"}`, 10, 5, 15, ts,
			); err != nil {
				_ = db.Close()
				t.Fatalf("insert row %d: %v", i, err)
			}
		}
		if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
			_ = db.Close()
			t.Fatalf("checkpoint: %v", err)
		}
		_ = db.Close()
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			_ = os.Remove(sourcePath + suffix)
		}
		raw, err := os.ReadFile(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		return sourcePath, hex.EncodeToString(sum[:])
	}

	t.Run("multi-row batch exceeding 4KiB budget advances smoothly and copies 100% of rows", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()
		hotCutoff := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
		day1Base := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
		// 9 rows x ~1.4 KiB each: exceeds 4 KiB budget when requested in a single batch of 50.
		sourcePath, sha := createLargeRowSourceDB(t, sourceDir, 9, 1200, day1Base)

		targetDBPath := filepath.Join(targetDir, "usage.sqlite")
		st, err := store.Open(targetDBPath)
		if err != nil {
			t.Fatalf("open target store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		tx, err := st.SQLDB().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           sourcePath,
			SourceDBSHA256:       sha,
			SourceFingerprint:    sha,
			HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     9,
			CursorSourceEventID:  0,
			TotalSourceEvents:    9,
			UpdatedAtMS:          time.Now().UnixMilli(),
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		sockPath := makeShortSocketPath(t)
		svc, err := New(Options{
			SourcePath:            sourcePath,
			SourceSHA256:          sha,
			ForbiddenTargetDir:    targetDir,
			AllowedSourceRoot:     sourceDir,
			MaxBatchResponseBytes: 4096,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		serveCtx, cancelServe := context.WithCancel(context.Background())
		defer cancelServe()
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
		}()
		waitSocketHealthz(t, sockPath, 5*time.Second)

		w := worker.NewUpgradeHistoricalBackfillWorker(st, worker.UpgradeHistoricalBackfillOptions{
			BatchSize:          50,
			BatchInterval:      -1,
			PauseRetryInterval: 20 * time.Millisecond,
			InitialDelay:       -1,
			ForbiddenTargetDir: targetDir,
			SourceFactory: func(string) worker.HistoricalBackfillSource {
				return worker.NewSocketReadOnlyBackfillSource(sockPath)
			},
		})
		workerCtx, cancelWorker := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelWorker()
		w.Start(workerCtx)
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read backfill state: found=%t err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusCompleted || rec.BackfilledEvents != 9 {
			t.Fatalf("backfill status=%q backfilled=%d lastErr=%q, want completed/9", rec.Status, rec.BackfilledEvents, rec.LastError)
		}
		select {
		case serveErr := <-serveDone:
			if serveErr != nil {
				t.Fatalf("Serve error on retire: %v", serveErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("server did not retire after completion")
		}
	})

	t.Run("single over-limit row fails worker explicitly without looping forever", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()
		hotCutoff := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
		day1Base := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
		sourcePath, sha := createLargeRowSourceDB(t, sourceDir, 2, 4000, day1Base)

		targetDBPath := filepath.Join(targetDir, "usage.sqlite")
		st, err := store.Open(targetDBPath)
		if err != nil {
			t.Fatalf("open target store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		tx, err := st.SQLDB().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           sourcePath,
			SourceDBSHA256:       sha,
			SourceFingerprint:    sha,
			HotWindowMS:          7 * 24 * int64(time.Hour/time.Millisecond),
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     2,
			CursorSourceEventID:  0,
			TotalSourceEvents:    2,
			UpdatedAtMS:          time.Now().UnixMilli(),
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		sockPath := makeShortSocketPath(t)
		svc, err := New(Options{
			SourcePath:            sourcePath,
			SourceSHA256:          sha,
			ForbiddenTargetDir:    targetDir,
			AllowedSourceRoot:     sourceDir,
			MaxBatchResponseBytes: 1024,
			MaxRowResponseBytes:   2048,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		serveCtx, cancelServe := context.WithCancel(context.Background())
		defer cancelServe()
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- Serve(serveCtx, sockPath, svc, currentTestIdentity())
		}()
		waitSocketHealthz(t, sockPath, 5*time.Second)

		w := worker.NewUpgradeHistoricalBackfillWorker(st, worker.UpgradeHistoricalBackfillOptions{
			BatchSize:          10,
			BatchInterval:      -1,
			PauseRetryInterval: 20 * time.Millisecond,
			InitialDelay:       -1,
			ForbiddenTargetDir: targetDir,
			SourceFactory: func(string) worker.HistoricalBackfillSource {
				return worker.NewSocketReadOnlyBackfillSource(sockPath)
			},
		})
		workerCtx, cancelWorker := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelWorker()
		w.Start(workerCtx)
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read backfill state: found=%t err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusFailed {
			t.Fatalf("backfill status = %q, want failed (lastErr=%q)", rec.Status, rec.LastError)
		}
		if !strings.Contains(rec.LastError, "exceeds") {
			t.Fatalf("expected row-size failure reason in LastError, got %q", rec.LastError)
		}
		select {
		case serveErr := <-serveDone:
			if serveErr != nil {
				t.Fatalf("Serve error on retire after terminal row_too_large failure: %v", serveErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("server did not retire after terminal row_too_large failure")
		}
	})
}
