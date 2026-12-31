package upgrade

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bootstrap "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/controller/upgradewizard"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgradeworker"
)

const (
	workerCompositionAdminKey = "cpamp_LegacyStandardAdmin0123456789abcdef"
	workerCompositionOrigin   = "http://manager.test:8380"
)

// TestWorkerWizardWiringServesScrubbedExecutionDetail is the composition proof
// for the production worker entry point.
//
// The unit tests that exercise /status build their own upgradewizard.Handler and
// hand-wire ExecutionDetail, so they stay green while a production composition
// that never binds the field drops every structured failure detail in deployed
// containers (POST /execute still answers 202; GET /status just has no detail).
// This test drives the exact handler runWorker installs — newWorkerWizardHandler
// — through the real worker and the real public wizard, then reads the status an
// operator sees.
func TestWorkerWizardWiringServesScrubbedExecutionDetail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sourceRoot, targetRoot, bundleDir := newWorkerCompositionFixture(t)
	cfg := config.Config{
		DBPath:      upgradeservice.TargetDatabasePath(targetRoot),
		DataKeyPath: filepath.Join(targetRoot, "data.key"),
	}
	options := upgradeworker.Options{
		Config:          cfg,
		TargetRoot:      targetRoot,
		SourceRoot:      sourceRoot,
		BundleDir:       bundleDir,
		PublicOrigin:    workerCompositionOrigin,
		RepairOwnership: func(string) error { return nil },
	}
	worker, err := upgradeworker.New(ctx, options)
	if err != nil {
		t.Fatalf("upgradeworker.New: %v", err)
	}

	// The production wiring under test: exactly what runWorker installs.
	worker.SetHandler(newWorkerWizardHandler(worker, cfg, sourceRoot, options, nil, nil))

	socketPath := newWorkerCompositionSocket(t)
	serveWorkerCompositionSocket(t, ctx, socketPath, worker)

	// The public process only reaches the root worker through the wizard handler,
	// so the status document below is what the operator's browser receives.
	publicWizard := &upgradewizard.Handler{
		Worker:               upgradeworker.NewClient(socketPath, workerCompositionOrigin),
		PublicOrigin:         workerCompositionOrigin,
		Database:             func() string { return cfg.DBPath },
		DataKey:              func() string { return cfg.DataKeyPath },
		PreserveManagerStore: true,
	}

	// Provoke a typed failure that never touches upgrade_operations: a second
	// holder of the target's process fence makes the worker's own
	// reconcile acquireTargetFence classify real contention as
	// upgrade_store_locked. The run records nothing in the row, which is exactly
	// the case where only the worker's ExecutionDetail can explain the failure.
	held, err := processlock.Acquire(cfg.DBPath)
	if err != nil {
		t.Fatalf("hold the target fence: %v", err)
	}

	execute := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/installation/upgrade/execute", strings.NewReader(`{"action":"reconcile"}`))
	execute.Header.Set("Authorization", "Bearer "+workerCompositionAdminKey)
	execute.Header.Set("Origin", workerCompositionOrigin)
	execute.Header.Set("Content-Type", "application/json")
	executeRecorder := httptest.NewRecorder()
	publicWizard.ServeHTTP(executeRecorder, execute)
	if executeRecorder.Code != http.StatusAccepted {
		t.Fatalf("execute reconcile status = %d, want 202; body=%s", executeRecorder.Code, executeRecorder.Body.String())
	}
	state := waitWorkerCompositionIdle(t, worker)
	if state.Code != string(upgradeservice.UpgradeErrorStoreLocked) {
		t.Fatalf("worker execution.code = %q, want %q", state.Code, upgradeservice.UpgradeErrorStoreLocked)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("release the target fence: %v", err)
	}

	status := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap/installation/upgrade/status", nil)
	status.Header.Set("Authorization", "Bearer "+workerCompositionAdminKey)
	status.Header.Set("Origin", workerCompositionOrigin)
	statusRecorder := httptest.NewRecorder()
	publicWizard.ServeHTTP(statusRecorder, status)
	if statusRecorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", statusRecorder.Code, statusRecorder.Body.String())
	}
	var document struct {
		Execution struct {
			Running bool   `json:"running"`
			Code    string `json:"code"`
		} `json:"execution"`
		ErrorDetail string `json:"errorDetail"`
	}
	if err := json.Unmarshal(statusRecorder.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode status: %v; body=%s", err, statusRecorder.Body.String())
	}
	if document.Execution.Running {
		t.Fatalf("status reports the action still running: %s", statusRecorder.Body.String())
	}
	if document.Execution.Code != string(upgradeservice.UpgradeErrorStoreLocked) {
		t.Fatalf("execution.code = %q, want %q", document.Execution.Code, upgradeservice.UpgradeErrorStoreLocked)
	}
	// The composition proof: the production handler exposes the worker's detail.
	// A handler wired without ExecutionDetail leaves this empty while every
	// hand-wired unit test passes.
	if strings.TrimSpace(document.ErrorDetail) == "" {
		t.Fatalf("status errorDetail is empty; the production wizard composition does not bind ExecutionDetail: %s", statusRecorder.Body.String())
	}
	if !strings.Contains(document.ErrorDetail, "stop Manager Server") {
		t.Fatalf("errorDetail = %q, want the store-locked operator guidance", document.ErrorDetail)
	}
	if strings.Contains(document.ErrorDetail, targetRoot) || strings.Contains(document.ErrorDetail, cfg.DBPath) {
		t.Fatalf("errorDetail leaked a host path: %q", document.ErrorDetail)
	}
}

// TestWorkerWizardCompositionBindsExecutionDetail is the guards-the-guard half:
// it asserts the production handler binds the worker's ExecutionDetail accessor
// at all, so a future refactor that drops the field fails here instead of
// silently emptying ErrorDetail in every deployed container. The behavior above
// then proves the binding actually reaches the status document.
func TestWorkerWizardCompositionBindsExecutionDetail(t *testing.T) {
	sourceRoot := resolveSymlinkedTempDir(t)
	targetRoot := resolveSymlinkedTempDir(t)
	cfg := config.Config{DBPath: upgradeservice.TargetDatabasePath(targetRoot)}
	handler, ok := newWorkerWizardHandler(nil, cfg, sourceRoot, upgradeworker.Options{}, nil, nil).(*upgradewizard.Handler)
	if !ok {
		t.Fatalf("newWorkerWizardHandler did not return an *upgradewizard.Handler")
	}
	if handler.ExecutionDetail == nil {
		t.Fatalf("production wizard composition does not bind ExecutionDetail")
	}
	if handler.Execution == nil {
		t.Fatalf("production wizard composition does not bind Execution")
	}
	if handler.ReconciliationState == nil {
		t.Fatalf("production wizard composition does not bind ReconciliationState")
	}
	if !handler.PreserveManagerStore {
		t.Fatalf("production wizard composition must preserve the Manager store")
	}
	if handler.PublicOrigin != "" {
		t.Fatalf("PublicOrigin = %q, want the empty origin the options carried", handler.PublicOrigin)
	}
}

func waitWorkerCompositionIdle(t *testing.T, worker *upgradeworker.Service) upgradeworker.Execution {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if state := worker.Execution(); !state.Running {
			return state
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("worker did not finish the job before the deadline; last execution = %+v", worker.Execution())
	return upgradeworker.Execution{}
}

func newWorkerCompositionSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wc-*")
	if err != nil {
		t.Fatalf("mkdir short socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "w.sock")
}

func serveWorkerCompositionSocket(t *testing.T, ctx context.Context, socketPath string, worker *upgradeworker.Service) {
	t.Helper()
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	server := &http.Server{Handler: worker}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
		<-done
	})
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
}

// newWorkerCompositionFixture produces the minimum worker startup accepts: a
// copied-in target that holds a valid prepared upgrade_operations row and an admin
// credential, plus a stopped source. It reuses the command package's own
// copy-ready source and its run path, so the row is exactly what production
// records.
func newWorkerCompositionFixture(t *testing.T) (sourceRoot, targetRoot, bundleDir string) {
	t.Helper()
	sourceRoot = copyReadyRunSource(t)
	targetRoot = resolveSymlinkedTempDir(t)
	bundleDir = filepath.Join(resolveSymlinkedTempDir(t), "backup")

	code, stdout, stderr := run(t, "run", "--json", "--legacy", sourceRoot,
		"--source-version", bootstrap.PlannedDirectRelease, "--target", targetRoot, "--bundle", bundleDir)
	if code != 0 {
		t.Fatalf("copy-ready run exit code = %d; stdout=%s stderr=%s", code, stdout, stderr)
	}

	// The worker startup proves an admin credential from the target store; the
	// copied-in source carries none, so one is written as the reset command does.
	targetDB := upgradeservice.TargetDatabasePath(targetRoot)
	db, err := sqliterepo.Open(targetDB)
	if err != nil {
		t.Fatalf("open target database: %v", err)
	}
	cred, err := security.NewAdminCredential(workerCompositionAdminKey, "legacy")
	if err != nil {
		_ = db.Close()
		t.Fatalf("create admin credential: %v", err)
	}
	if err := setting.New(db).SaveAdminCredential(context.Background(), cred); err != nil {
		_ = db.Close()
		t.Fatalf("save admin credential: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close target database: %v", err)
	}
	return sourceRoot, targetRoot, bundleDir
}

func resolveSymlinkedTempDir(t *testing.T) string {
	t.Helper()
	raw := t.TempDir()
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		t.Fatalf("resolve temp dir %q: %v", raw, err)
	}
	return resolved
}
