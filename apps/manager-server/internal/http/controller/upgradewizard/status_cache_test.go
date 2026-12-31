package upgradewizard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgradeworker"
)

func newPreservedWALTargetStore(t *testing.T) (targetDir string, dbPath string, writerDB *sql.DB) {
	t.Helper()
	rawDir := t.TempDir()
	resolvedDir, err := filepath.EvalSymlinks(rawDir)
	if err != nil {
		t.Fatalf("resolve target dir: %v", err)
	}
	dbPath = filepath.Join(resolvedDir, "usage.sqlite")
	if err := os.WriteFile(filepath.Join(resolvedDir, "data.key"), []byte("target-data-key-material-0123456"), 0o600); err != nil {
		t.Fatalf("write data.key: %v", err)
	}
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open target wal db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cred, err := security.NewAdminCredential(testAdminKey, "legacy")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := setting.New(db).SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	fpBefore := strings.Repeat("a", 64)
	fpAfter := strings.Repeat("b", 64)
	manifest := strings.Repeat("c", 64)
	repo := upgradeoperation.New(db)
	op, err := repo.Advance(context.Background(), model.UpgradeDomainSourceCopy, model.UpgradeStageCopyIn)
	if err != nil {
		t.Fatalf("advance upgrade operation: %v", err)
	}
	op.SourceKind = "upgraded-legacy"
	op.SourceVersion = "v1.14.11"
	op.SourceFingerprintBefore = fpBefore
	op.SourceFingerprintAfter = fpAfter
	op.BackupManifestSHA256 = manifest
	op.Reconciliation = json.RawMessage(`{"mismatchDays":[]}`)
	op.ManualItems = []string{"item-alpha"}
	if err := repo.Put(context.Background(), op); err != nil {
		t.Fatalf("seed upgrade operation: %v", err)
	}
	// Ensure active WAL frames exist beside the base SQLite file.
	if _, err := db.Exec(`update upgrade_operations set updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("write active wal frame: %v", err)
	}
	if info, err := os.Stat(dbPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty WAL sidecar at %s-wal: info=%v err=%v", dbPath, info, err)
	}
	return resolvedDir, dbPath, db
}

func TestStatusTimeoutDefaultsToCredentialVerifyMaxBudget(t *testing.T) {
	h := &Handler{}
	if got := h.statusTimeout(); got != upgradeservice.CredentialVerifyMaxBudget {
		t.Fatalf("default statusTimeout() = %s, want %s", got, upgradeservice.CredentialVerifyMaxBudget)
	}
	if got := (&Handler{StatusTimeout: 350 * time.Millisecond}).statusTimeout(); got != 350*time.Millisecond {
		t.Fatalf("override statusTimeout() = %s, want 350ms", got)
	}
}

func TestPreservedStatusWALSnapshotCacheReuseSingleFlightAndInvalidation(t *testing.T) {
	sourceRoot := legacySourceDir(t)
	targetDir, dbPath, writerDB := newPreservedWALTargetStore(t)

	prevCache := defaultPreservedStatusCache
	defaultPreservedStatusCache = newPreservedStatusSnapshotCache()
	t.Cleanup(func() { defaultPreservedStatusCache = prevCache })

	var (
		snapshotOpens atomic.Int32
		gateMu        sync.Mutex
		gateEntered   chan struct{}
		gateRelease   chan struct{}
		failNextOpen  atomic.Bool
		openDelay     atomic.Int64
	)
	prevOpener := openPreservedStatusSnapshot
	openPreservedStatusSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
		snapshotOpens.Add(1)
		gateMu.Lock()
		entered := gateEntered
		release := gateRelease
		gateMu.Unlock()
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
		}
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if d := time.Duration(openDelay.Load()); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}
		if failNextOpen.CompareAndSwap(true, false) {
			return nil, errors.New("simulated transient snapshot failure")
		}
		return prevOpener(ctx, path, scratch)
	}
	t.Cleanup(func() { openPreservedStatusSnapshot = prevOpener })

	execRunning := atomic.Bool{}
	handler := &Handler{
		LegacyRoot:           func() string { return sourceRoot },
		Database:             func() string { return dbPath },
		DataKey:              func() string { return filepath.Join(targetDir, "data.key") },
		PreserveManagerStore: true,
		Authenticate: func(_ context.Context, authHeader string) error {
			if authHeader != bearer(testAdminKey) {
				return upgradeservice.ErrAdminUnauthorized
			}
			return nil
		},
		Execution: func() upgradeworker.Execution {
			return upgradeworker.Execution{
				Available: true,
				Running:   execRunning.Load(),
				Action:    "reconcile",
			}
		},
	}

	// 1. Concurrent cold polls against an active WAL database coalesce into one private snapshot.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	gateMu.Lock()
	gateEntered = entered
	gateRelease = release
	gateMu.Unlock()

	const concurrentPolls = 6
	var wg sync.WaitGroup
	codes := make([]int, concurrentPolls)
	bodies := make([]string, concurrentPolls)
	for i := range concurrentPolls {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodGet, testPrefix+StatusSuffix, nil)
			r.Host = "manager.test"
			r.Header.Set("Authorization", bearer(testAdminKey))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			codes[idx] = rec.Code
			bodies[idx] = rec.Body.String()
		}(i)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first snapshot flight to start")
	}
	// Give the remaining concurrent polls a brief window to join the in-flight snapshot.
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	gateMu.Lock()
	gateEntered = nil
	gateRelease = nil
	gateMu.Unlock()

	if got := snapshotOpens.Load(); got != 1 {
		t.Fatalf("concurrent cold status polls opened %d snapshots, want 1", got)
	}
	for i := range concurrentPolls {
		if codes[i] != http.StatusOK {
			t.Fatalf("poll %d status = %d, body = %s", i, codes[i], bodies[i])
		}
		var doc statusDocument
		if err := json.Unmarshal([]byte(bodies[i]), &doc); err != nil {
			t.Fatalf("decode status poll %d: %v", i, err)
		}
		if !doc.Recorded || doc.Stage != StageCopyIn {
			t.Fatalf("poll %d stage = %q (recorded=%v), want %q", i, doc.Stage, doc.Recorded, StageCopyIn)
		}
	}

	// 2. Subsequent polls on an unchanged DB+WAL+SHM reuse the cached overlay (zero extra copies),
	// while request-level execution enrichment stays isolated per request.
	execRunning.Store(true)
	_, bodyRunning := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
	execRunning.Store(false)
	_, bodyIdle := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
	if got := snapshotOpens.Load(); got != 1 {
		t.Fatalf("unchanged status polls opened %d snapshots, want 1", got)
	}
	if !strings.Contains(bodyRunning, `"running":true`) || !strings.Contains(bodyIdle, `"running":false`) {
		t.Fatalf("per-request execution state leaked across cached status responses:\nrunning=%s\nidle=%s", bodyRunning, bodyIdle)
	}

	// 3. Uncheckpointed WAL mutation (committed exclusively in -wal) invalidates the cache immediately.
	if _, err := writerDB.Exec(`update upgrade_operations set stage = 'cpa_import', domains_done = '["source_copy","cpa_config"]', updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("update stage in WAL: %v", err)
	}
	_, bodyAfterWAL := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
	if got := snapshotOpens.Load(); got != 2 {
		t.Fatalf("after WAL update snapshotOpens = %d, want 2", got)
	}
	var docAfterWAL statusDocument
	if err := json.Unmarshal([]byte(bodyAfterWAL), &docAfterWAL); err != nil {
		t.Fatalf("decode post-WAL status: %v", err)
	}
	if docAfterWAL.Stage != StageCPAImport {
		t.Fatalf("post-WAL stage = %q, want %q", docAfterWAL.Stage, StageCPAImport)
	}

	// 4. WAL checkpoint + main DB write invalidates again and reads fresh state.
	if _, err := writerDB.Exec(`update upgrade_operations set stage = 'verify', updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("update stage to verify: %v", err)
	}
	if _, err := writerDB.Exec(`pragma wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint WAL: %v", err)
	}
	_, bodyAfterCheckpoint := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
	if got := snapshotOpens.Load(); got != 3 {
		t.Fatalf("after WAL checkpoint snapshotOpens = %d, want 3", got)
	}
	var docAfterCheckpoint statusDocument
	if err := json.Unmarshal([]byte(bodyAfterCheckpoint), &docAfterCheckpoint); err != nil {
		t.Fatalf("decode post-checkpoint status: %v", err)
	}
	if docAfterCheckpoint.Stage != StageVerify {
		t.Fatalf("post-checkpoint stage = %q, want %q", docAfterCheckpoint.Stage, StageVerify)
	}

	// 5. Errors and timeouts fail closed and are never cached.
	if _, err := writerDB.Exec(`update upgrade_operations set updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("bump updated_at_ms for error test: %v", err)
	}
	failNextOpen.Store(true)
	request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusServiceUnavailable)
	if got := snapshotOpens.Load(); got != 4 {
		t.Fatalf("failed snapshotOpens = %d, want 4", got)
	}
	// Next poll without any DB change must perform a fresh snapshot and succeed.
	request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
	if got := snapshotOpens.Load(); got != 5 {
		t.Fatalf("recovery poll snapshotOpens = %d, want 5", got)
	}

	// 6. Slow cold snapshot exceeding StatusTimeout fails closed with 503 and does not poison subsequent reads.
	if _, err := writerDB.Exec(`update upgrade_operations set updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("bump updated_at_ms for timeout test: %v", err)
	}
	shortBudgetHandler := &Handler{
		LegacyRoot:           handler.LegacyRoot,
		Database:             handler.Database,
		DataKey:              handler.DataKey,
		PreserveManagerStore: true,
		StatusTimeout:        35 * time.Millisecond,
		Authenticate:         handler.Authenticate,
		Execution:            handler.Execution,
	}
	openDelay.Store(int64(150 * time.Millisecond))
	request(t, shortBudgetHandler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusServiceUnavailable)
	time.Sleep(20 * time.Millisecond)
	openDelay.Store(0)
	request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusOK)
}

func TestStatusSharesSingleBudgetAcrossAuthenticateAndSnapshotRead(t *testing.T) {
	sourceRoot := legacySourceDir(t)
	_, dbPath, writerDB := newPreservedWALTargetStore(t)

	prevCache := defaultPreservedStatusCache
	defaultPreservedStatusCache = newPreservedStatusSnapshotCache()
	t.Cleanup(func() { defaultPreservedStatusCache = prevCache })

	var snapshotDelay atomic.Int64
	prevOpener := openPreservedStatusSnapshot
	openPreservedStatusSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
		if d := time.Duration(snapshotDelay.Load()); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}
		return prevOpener(ctx, path, scratch)
	}
	t.Cleanup(func() { openPreservedStatusSnapshot = prevOpener })

	var authDelay atomic.Int64
	handler := &Handler{
		LegacyRoot:           func() string { return sourceRoot },
		Database:             func() string { return dbPath },
		DataKey:              func() string { return filepath.Join(sourceRoot, "data.key") },
		PreserveManagerStore: true,
		StatusTimeout:        120 * time.Millisecond,
		Authenticate: func(ctx context.Context, authHeader string) error {
			if authHeader != bearer(testAdminKey) {
				return upgradeservice.ErrAdminUnauthorized
			}
			if d := time.Duration(authDelay.Load()); d > 0 {
				timer := time.NewTimer(d)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				}
			}
			return nil
		},
	}

	// Individually each step (80ms) is below StatusTimeout (120ms), so without a
	// shared request deadline they would stack to ~160ms and succeed past budget.
	// With a shared StatusTimeout across Authenticate + serveStatus, the combined
	// 160ms work fails closed within ~120ms with 503.
	authDelay.Store(int64(80 * time.Millisecond))
	snapshotDelay.Store(int64(80 * time.Millisecond))
	start := time.Now()
	_, body := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusServiceUnavailable)
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("shared status budget took %s, expected bounded 503 near 120ms", elapsed)
	}
	if !strings.Contains(body, CodeOperationUnread) && !strings.Contains(body, CodeCredentialTimeout) {
		t.Fatalf("unexpected 503 body: %s", body)
	}

	// Also verify Authenticate exceeding the shared StatusTimeout surfaces 503 CodeCredentialTimeout.
	if _, err := writerDB.Exec(`update upgrade_operations set updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("bump updated_at_ms: %v", err)
	}
	authDelay.Store(int64(200 * time.Millisecond))
	snapshotDelay.Store(0)
	_, authTimeoutBody := request(t, handler, http.MethodGet, testPrefix+StatusSuffix, bearer(testAdminKey), http.StatusServiceUnavailable)
	if !strings.Contains(authTimeoutBody, CodeCredentialTimeout) {
		t.Fatalf("expected %s on Authenticate budget expiry, got: %s", CodeCredentialTimeout, authTimeoutBody)
	}
}
