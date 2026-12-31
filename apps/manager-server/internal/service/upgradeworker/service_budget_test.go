package upgradeworker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

func seedWorkerBudgetTargetStore(t *testing.T, adminKey string) (sourceRoot string, targetRoot string, dbPath string, writerDB *sql.DB) {
	t.Helper()
	rawSource := t.TempDir()
	var err error
	sourceRoot, err = filepath.EvalSymlinks(rawSource)
	if err != nil {
		t.Fatalf("resolve source root: %v", err)
	}
	rawTarget := t.TempDir()
	targetRoot, err = filepath.EvalSymlinks(rawTarget)
	if err != nil {
		t.Fatalf("resolve target root: %v", err)
	}
	dbPath = upgrade.TargetDatabasePath(targetRoot)
	dataKeyPath := filepath.Join(targetRoot, "data.key")
	if err := os.WriteFile(dataKeyPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("write data.key: %v", err)
	}
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open target wal db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cred, err := security.NewAdminCredential(adminKey, "legacy")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := setting.New(db).SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	repo := upgradeoperation.New(db)
	op, err := repo.Advance(context.Background(), model.UpgradeDomainSourceCopy, model.UpgradeStageCopyIn)
	if err != nil {
		t.Fatalf("advance upgrade operation: %v", err)
	}
	op.SourceKind = "upgraded-legacy"
	op.SourceVersion = "v1.14.11"
	op.SourceFingerprintBefore = strings.Repeat("1", 64)
	op.SourceFingerprintAfter = strings.Repeat("2", 64)
	op.BackupManifestSHA256 = strings.Repeat("3", 64)
	op.Reconciliation = json.RawMessage(`{"mismatchDays":[]}`)
	if err := repo.Put(context.Background(), op); err != nil {
		t.Fatalf("seed upgrade operation: %v", err)
	}
	return sourceRoot, targetRoot, dbPath, db
}

func TestAuthenticateUsesMaxBudgetCachesUnchangedTargetAndInvalidatesOnWALWrite(t *testing.T) {
	if got := (Options{}).authBudget(); got != upgrade.CredentialVerifyMaxBudget {
		t.Fatalf("default Options.authBudget() = %s, want %s", got, upgrade.CredentialVerifyMaxBudget)
	}

	const (
		initialKey = "cpamp_InitialAdminKey0123456789abcdef"
		rotatedKey = "cpamp_RotatedAdminKey0123456789abcdef"
	)
	sourceRoot, targetRoot, dbPath, writerDB := seedWorkerBudgetTargetStore(t, initialKey)

	svc := &Service{
		options: Options{
			SourceRoot: sourceRoot,
			TargetRoot: targetRoot,
			Config: config.Config{
				DBPath:      dbPath,
				DataKeyPath: filepath.Join(targetRoot, "data.key"),
			},
		},
	}

	var (
		snapshotOpens atomic.Int32
		gateMu        sync.Mutex
		gateEntered   chan struct{}
		gateRelease   chan struct{}
		openDelay     atomic.Int64
	)
	prevOpener := openWorkerSnapshot
	openWorkerSnapshot = func(ctx context.Context, path, scratch string) (*upgrade.Snapshot, error) {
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
		return prevOpener(ctx, path, scratch)
	}
	t.Cleanup(func() { openWorkerSnapshot = prevOpener })

	// 1. Concurrent Authenticate calls with the same key coalesce into one private snapshot.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	gateMu.Lock()
	gateEntered = entered
	gateRelease = release
	gateMu.Unlock()

	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = svc.Authenticate(context.Background(), "Bearer "+initialKey)
		}(i)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Authenticate snapshot flight")
	}
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	gateMu.Lock()
	gateEntered = nil
	gateRelease = nil
	gateMu.Unlock()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d Authenticate failed: %v", i, err)
		}
	}
	if got := snapshotOpens.Load(); got != 1 {
		t.Fatalf("concurrent Authenticate opened %d snapshots, want 1", got)
	}

	// 2. Repeated Authenticate calls on unchanged DB+WAL+SHM reuse the cached verdict.
	for range 3 {
		if err := svc.Authenticate(context.Background(), "Bearer "+initialKey); err != nil {
			t.Fatalf("cached Authenticate failed: %v", err)
		}
	}
	if got := snapshotOpens.Load(); got != 1 {
		t.Fatalf("cached Authenticate opened %d snapshots, want 1", got)
	}

	// 3. Invalid key is rejected with ErrAdminUnauthorized and never cached as authorized.
	if err := svc.Authenticate(context.Background(), "Bearer wrong-key-value"); !errors.Is(err, upgrade.ErrAdminUnauthorized) {
		t.Fatalf("wrong key err = %v, want ErrAdminUnauthorized", err)
	}

	// 4. Uncheckpointed WAL credential rotation invalidates the cached old key immediately.
	newCred, err := security.NewAdminCredential(rotatedKey, "legacy")
	if err != nil {
		t.Fatalf("create rotated credential: %v", err)
	}
	if err := setting.New(writerDB).SaveAdminCredential(context.Background(), newCred); err != nil {
		t.Fatalf("save rotated credential in WAL: %v", err)
	}
	if err := svc.Authenticate(context.Background(), "Bearer "+initialKey); !errors.Is(err, upgrade.ErrAdminUnauthorized) {
		t.Fatalf("stale key after WAL rotation err = %v, want ErrAdminUnauthorized", err)
	}
	if err := svc.Authenticate(context.Background(), "Bearer "+rotatedKey); err != nil {
		t.Fatalf("rotated key Authenticate failed: %v", err)
	}

	// 5. Exceeding CredentialVerifyTimeout fails closed as store unavailable (503) and does not cache failure.
	if _, err := writerDB.Exec(`update upgrade_operations set updated_at_ms = updated_at_ms + 1000 where id = 1`); err != nil {
		t.Fatalf("bump updated_at_ms: %v", err)
	}
	shortBudgetSvc := &Service{
		options: Options{
			SourceRoot:              sourceRoot,
			TargetRoot:              targetRoot,
			CredentialVerifyTimeout: 35 * time.Millisecond,
			Config: config.Config{
				DBPath:      dbPath,
				DataKeyPath: filepath.Join(targetRoot, "data.key"),
			},
		},
	}
	openDelay.Store(int64(150 * time.Millisecond))
	err = shortBudgetSvc.Authenticate(context.Background(), "Bearer "+rotatedKey)
	if !errors.Is(err, errAdminStoreUnavailable) {
		t.Fatalf("timed-out Authenticate err = %v, want errAdminStoreUnavailable", err)
	}
	time.Sleep(20 * time.Millisecond)
	openDelay.Store(0)
	if err := svc.Authenticate(context.Background(), "Bearer "+rotatedKey); err != nil {
		t.Fatalf("recovery Authenticate with default budget failed: %v", err)
	}
}
