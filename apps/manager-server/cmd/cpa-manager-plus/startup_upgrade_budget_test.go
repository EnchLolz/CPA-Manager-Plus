package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrapdiscovery"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgradeworker"
)

func seedPreparedUpgradeDatabaseForBudgetTest(t *testing.T) (dir string, dbPath string) {
	t.Helper()
	rawDir := t.TempDir()
	var err error
	dir, err = filepath.EvalSymlinks(rawDir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	dbPath = filepath.Join(dir, "usage.sqlite")
	if err := os.WriteFile(filepath.Join(dir, "data.key"), []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("write data.key: %v", err)
	}
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open prepared db: %v", err)
	}
	defer func() { _ = db.Close() }()

	cred, err := security.NewAdminCredential("cpamp_StartupProbeAdmin0123456789", "legacy")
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
	op.SourceFingerprintBefore = strings.Repeat("a", 64)
	op.SourceFingerprintAfter = strings.Repeat("b", 64)
	op.BackupManifestSHA256 = strings.Repeat("c", 64)
	op.Reconciliation = json.RawMessage(`{"mismatchDays":[]}`)
	if err := repo.Put(context.Background(), op); err != nil {
		t.Fatalf("seed upgrade operation: %v", err)
	}
	return dir, dbPath
}

func TestWorkerUpgradeStoreProbesUseCredentialVerifyMaxBudget(t *testing.T) {
	if workerUpgradeProbeBudget != upgradeservice.CredentialVerifyMaxBudget {
		t.Fatalf("workerUpgradeProbeBudget = %s, want %s", workerUpgradeProbeBudget, upgradeservice.CredentialVerifyMaxBudget)
	}

	dir, dbPath := seedPreparedUpgradeDatabaseForBudgetTest(t)

	prevOpener := workerProbeOpenSnapshot
	var observedRemainingNs atomic.Int64
	var failWithPerm atomic.Bool
	workerProbeOpenSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
		if deadline, ok := ctx.Deadline(); ok {
			observedRemainingNs.Store(int64(time.Until(deadline)))
		} else {
			observedRemainingNs.Store(-1)
		}
		if failWithPerm.Load() {
			return nil, os.ErrPermission
		}
		return prevOpener(ctx, path, scratch)
	}
	t.Cleanup(func() { workerProbeOpenSnapshot = prevOpener })

	minExpectedBudget := 15 * time.Second

	// 1. Startup preload probe via enableReadOnlyDiscovery.
	t.Setenv(upgradeworker.SocketEnvironment, filepath.Join(dir, "worker.sock"))
	startup := newStartupHTTPHandler(bootstrapdiscovery.Unavailable())
	startup.enableReadOnlyDiscovery(sqliterepo.InspectionPaths{
		Database: dbPath,
		DataKey:  filepath.Join(dir, "data.key"),
	}, legacypreflight.Options{}, 2*time.Second, nil)

	if rem := time.Duration(observedRemainingNs.Load()); rem < minExpectedBudget {
		t.Fatalf("enableReadOnlyDiscovery preload probe remaining deadline = %s, want >= %s (CredentialVerifyMaxBudget=%s)",
			rem, minExpectedBudget, upgradeservice.CredentialVerifyMaxBudget)
	}

	// 2. Lazy admission probe via workerLazyAdmission.resolve.
	observedRemainingNs.Store(0)
	gate := &workerLazyAdmission{
		databasePath: dbPath,
		verifier:     upgradeworker.NewPreparedCredentialVerifier(dbPath),
	}
	gate.state.Store(uint32(workerUpgradeStateIndeterminate))
	if got := gate.resolve(context.Background()); got != workerUpgradeStateAdmitted {
		t.Fatalf("workerLazyAdmission.resolve() = %v, want %v", got, workerUpgradeStateAdmitted)
	}
	if rem := time.Duration(observedRemainingNs.Load()); rem < minExpectedBudget {
		t.Fatalf("workerLazyAdmission.resolve probe remaining deadline = %s, want >= %s", rem, minExpectedBudget)
	}

	// 3. Fallback HasPreparedIdentity probe inside probeWorkerUpgradeStore when primary WAL snapshot hits EACCES/EPERM.
	failWithPerm.Store(true)
	shortParentCtx, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	verifier := upgradeworker.NewPreparedCredentialVerifier(dbPath)
	if got := probeWorkerUpgradeStore(shortParentCtx, dbPath, verifier, nil); got != workerUpgradeStateAdmitted {
		t.Fatalf("probeWorkerUpgradeStore fallback identity = %v, want %v", got, workerUpgradeStateAdmitted)
	}

	// 4. An already timed-out primary probe (context.DeadlineExceeded) skips the
	// fallback HasPreparedIdentity probe instead of stacking a second 20s probe.
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancelExpired()
	if got := probeWorkerUpgradeStore(expiredCtx, dbPath, verifier, nil); got != workerUpgradeStateIndeterminate {
		t.Fatalf("probeWorkerUpgradeStore on DeadlineExceeded = %v, want %v", got, workerUpgradeStateIndeterminate)
	}
}
