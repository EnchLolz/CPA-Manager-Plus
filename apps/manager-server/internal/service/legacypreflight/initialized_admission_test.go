package legacypreflight

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type admissionPathCounters struct {
	fullInspect    int
	fastPath       int
	fastKinds      []string
	unlockedVerify int
}

func installAdmissionCounters(t *testing.T) *admissionPathCounters {
	t.Helper()
	counters := &admissionPathCounters{}
	prevFull := beforeFullSourceInspection
	prevFast := afterInitializedV2FastAdmission
	prevUnlocked := afterUnlockedInventoryVerification
	beforeFullSourceInspection = func() { counters.fullInspect++ }
	afterInitializedV2FastAdmission = func(kind string) {
		counters.fastPath++
		counters.fastKinds = append(counters.fastKinds, kind)
	}
	afterUnlockedInventoryVerification = func() { counters.unlockedVerify++ }
	t.Cleanup(func() {
		beforeFullSourceInspection = prevFull
		afterInitializedV2FastAdmission = prevFast
		afterUnlockedInventoryVerification = prevUnlocked
	})
	return counters
}

type completedFreshFixtureOptions struct {
	strategy            bootstrap.CPAStrategy
	productComplete     bool
	inferenceCommitted  bool
	claimClosed         bool
	omitAdminCredential bool
	omitDataKey         bool
	wrongDataKey        bool
	corruptOperation    bool
	mismatchIdentity    bool
	withWAL             bool
}

func completedFreshFixture(t *testing.T, opts completedFreshFixtureOptions) (sqlite.InspectionPaths, bootstrap.FreshIdentity) {
	t.Helper()
	paths := fixturePaths(t)

	lock, err := processlock.AcquireNew(paths.Database)
	if err != nil {
		t.Fatalf("acquire new fresh lock: %v", err)
	}
	receipt, err := lock.BeginFreshAdmission()
	if err != nil {
		_ = lock.Close()
		t.Fatalf("begin fresh admission: %v", err)
	}
	canonicalDB := lock.DatabasePath()

	// Create valid file-backed data.key.
	rawKey, _, err := security.LoadOrCreateDataKey("", paths.DataKey)
	if err != nil {
		_ = lock.Close()
		t.Fatalf("create data.key: %v", err)
	}
	protector, err := security.NewProtector(rawKey)
	if err != nil {
		_ = lock.Close()
		t.Fatalf("create protector: %v", err)
	}

	store, err := sqlite.Open(canonicalDB)
	if err != nil {
		_ = lock.Close()
		t.Fatalf("create native v2 store: %v", err)
	}

	const adminPass = "cpamp_FreshCompletedAdmin0123456!"
	adminCred, err := security.NewAdminCredential(adminPass, "host")
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("create admin credential: %v", err)
	}
	adminRaw, err := json.Marshal(adminCred)
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("marshal admin credential: %v", err)
	}

	const cpaBaseURL = "https://cpa.fresh.example"
	cpaURLDigest := sha256.Sum256([]byte(cpaBaseURL))
	externalID := "external:sha256:" + hex.EncodeToString(cpaURLDigest[:])
	artifactDigest := "sha256:" + strings.Repeat("a", 64)
	sourceDigest := "external:sha256:" + strings.Repeat("b", 64)

	strategy := opts.strategy
	if strategy == "" {
		strategy = bootstrap.ConnectExternal
	}

	opIdentity := receipt.Identity
	if opts.mismatchIdentity {
		opIdentity.OperationID = bootstrap.OperationID("fresh-op-mismatch-1234")
	}

	op := bootstrap.FreshOperation{
		Version:          bootstrap.FreshContractVersion,
		Identity:         opIdentity,
		Revision:         3,
		AdminInitialized: true,
		ProductComplete:  opts.productComplete,
		GatewayPending:   true,
		Routing: bootstrap.FreshRoutingCheckpoint{
			OperationID: opIdentity.OperationID,
			Revision:    2,
			Target:      "/control-v2",
			Stage:       bootstrap.PrefixCommitted,
			Committed:   true,
		},
	}

	sealedMgmtKey, err := protector.ProtectString(fixtureManagementKey)
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("seal management key: %v", err)
	}
	cfg := model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    cpaBaseURL,
			ManagementKey: sealedMgmtKey,
		},
	}
	cfgRaw, err := json.Marshal(cfg)
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("marshal manager_config_v1: %v", err)
	}

	var adoptionSetting string
	switch strategy {
	case bootstrap.ConnectExternal:
		op.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			TargetIdentity:   externalID,
			TargetGeneration: 1,
			Stage:            "committed",
		}
	case bootstrap.NewManaged:
		op.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.NewManaged,
			TargetIdentity:   "managed-cpa-1",
			TargetArtifactID: artifactDigest,
			TargetGeneration: 1,
			Stage:            "committed",
		}
		if opts.inferenceCommitted {
			op.Routing.InferenceTarget = "/inference-v2"
			op.Routing.InferenceCommitted = true
		}
	case bootstrap.AdoptExisting:
		rule, ruleOK := bootstrap.FreshAdoptionRule(bootstrap.AdoptionRefClientAPIKeys)
		if !ruleOK {
			_ = store.Close()
			_ = lock.Close()
			t.Fatal("load fresh adoption rule")
		}
		keyDecision, ok := bootstrap.FreshAdoptionDecision(bootstrap.AdoptionRefClientAPIKeys, bootstrap.AdoptionResourceDecision{
			ResourceRef:       bootstrap.AdoptionRefClientAPIKeys,
			Kind:              rule.Kind,
			Scope:             rule.Scope,
			ReadEvidenceRef:   "preflight:read-keys",
			ReplayEvidenceRef: "preflight:replay-keys",
			VerifyEvidenceRef: "preflight:verify-keys",
			Qualification:     bootstrap.CapabilityQualified,
			Disposition:       bootstrap.Migrate,
		})
		if !ok {
			_ = store.Close()
			_ = lock.Close()
			t.Fatal("build fresh adoption decision")
		}
		op.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:                      bootstrap.AdoptExisting,
			TargetIdentity:                "managed-adopt-1",
			TargetArtifactID:              artifactDigest,
			TargetGeneration:              1,
			Stage:                         "committed",
			SourceIdentity:                sourceDigest,
			SourceClass:                   bootstrap.AdoptNetworkExisting,
			DestinationConnectionIdentity: externalID,
			AdoptionResources:             []bootstrap.ResourceRef{bootstrap.AdoptionRefClientAPIKeys},
			AdoptionDecisions:             []bootstrap.AdoptionResourceDecision{keyDecision},
		}
		if opts.inferenceCommitted {
			op.Routing.InferenceTarget = "/inference-v2"
			op.Routing.InferenceCommitted = true
		}
		sealedAdoption, err := protector.ProtectString(`{"source":"adopted"}`)
		if err != nil {
			_ = store.Close()
			_ = lock.Close()
			t.Fatalf("seal adoption snapshot: %v", err)
		}
		encodedAdoption, err := json.Marshal(sealedAdoption)
		if err != nil {
			_ = store.Close()
			_ = lock.Close()
			t.Fatalf("marshal adoption snapshot: %v", err)
		}
		adoptionSetting = string(encodedAdoption)
	default:
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("unsupported strategy %q", strategy)
	}

	if err := op.Validate(); err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("fixture FreshOperation invalid: %v", err)
	}
	opRaw, err := json.Marshal(op)
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("marshal fresh_operation_v1: %v", err)
	}
	if opts.corruptOperation {
		opRaw = []byte(`{malformed-json`)
	}
	authRaw, err := json.Marshal(freshstore.Authority{ClaimClosed: opts.claimClosed})
	if err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("marshal fresh_authority_v1: %v", err)
	}

	if _, err := store.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_operation_v1', ?, 1)`, string(opRaw)); err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("write fresh_operation_v1: %v", err)
	}
	if _, err := store.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_authority_v1', ?, 1)`, string(authRaw)); err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("write fresh_authority_v1: %v", err)
	}
	if !opts.omitAdminCredential {
		if _, err := store.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('admin_credential_v1', ?, 1)`, string(adminRaw)); err != nil {
			_ = store.Close()
			_ = lock.Close()
			t.Fatalf("write admin_credential_v1: %v", err)
		}
	}
	if _, err := store.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('manager_config_v1', ?, 1)`, string(cfgRaw)); err != nil {
		_ = store.Close()
		_ = lock.Close()
		t.Fatalf("write manager_config_v1: %v", err)
	}
	if adoptionSetting != "" {
		if _, err := store.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_adoption_v1', ?, 1)`, adoptionSetting); err != nil {
			_ = store.Close()
			_ = lock.Close()
			t.Fatalf("write fresh_adoption_v1: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		_ = lock.Close()
		t.Fatalf("close fresh store: %v", err)
	}
	legacyPreflightCheckpointToMain(t, canonicalDB)

	if err := lock.FinalizeFreshAdmission(receipt.Identity); err != nil {
		_ = lock.Close()
		t.Fatalf("finalize fresh admission: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close fresh lock: %v", err)
	}

	if opts.withWAL {
		legacyPreflightAppendWAL(t, canonicalDB, legacyPreflightWALStatement{
			Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
			Args:  []string{"bootstrap_state_v1", `{"connectionStorageMigrationVersion":1,"projectInitialized":true,"hasHistoricalData":true}`},
		})
	}
	if opts.omitDataKey {
		if err := os.Remove(paths.DataKey); err != nil {
			t.Fatalf("remove data.key: %v", err)
		}
	}
	if opts.wrongDataKey {
		legacyPreflightOverwriteWrongDataKey(t, paths.DataKey)
	}
	return paths, receipt.Identity
}

func TestAdmitStartupInitializedV2FastPath(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-completed-external-cold", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
		})
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err != nil {
			t.Fatalf("AdmitStartup cold completed Fresh: %v", err)
		}
		defer admission.Close()

		if counters.fullInspect != 0 || counters.fastPath != 1 || len(counters.fastKinds) != 1 || counters.fastKinds[0] != "fresh-completed" {
			t.Fatalf("unexpected path counters: %+v", counters)
		}
		if admission.Surface() != SurfaceFull || admission.Report.SourceKind != SourceKindNativeV2 {
			t.Fatalf("surface=%q sourceKind=%q", admission.Surface(), admission.Report.SourceKind)
		}
		if admission.Report.Observed.Consistency != "manager-fenced-cold" {
			t.Fatalf("consistency=%q, want manager-fenced-cold", admission.Report.Observed.Consistency)
		}
		if admission.Report.Observed.History["migrations"] != "not-inspected" {
			t.Fatalf("expected legacy history skipped, got %v", admission.Report.Observed.History)
		}
		if !admission.ConnectionStorage.HasEncryptedConnection {
			t.Fatalf("expected HasEncryptedConnection=true, got %+v", admission.ConnectionStorage)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("cold Fresh fast path created -shm: %v", statErr)
		}
		if after := legacyPreflightFileDigest(t, paths.Database); after != dbBefore {
			t.Fatal("cold Fresh fast path mutated database")
		}
	})

	for _, tc := range []struct {
		name               string
		strategy           bootstrap.CPAStrategy
		inferenceCommitted bool
	}{
		{name: "fresh-completed-external-with-wal-no-copy", strategy: bootstrap.ConnectExternal},
		{name: "fresh-completed-managed-with-wal-no-copy", strategy: bootstrap.NewManaged, inferenceCommitted: true},
		{name: "fresh-completed-adopt-with-wal-no-copy", strategy: bootstrap.AdoptExisting, inferenceCommitted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
				strategy:           tc.strategy,
				productComplete:    true,
				inferenceCommitted: tc.inferenceCommitted,
				claimClosed:        true,
				withWAL:            true,
			})
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
			blockAdmissionTempStaging(t, dir)
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
			if err != nil {
				t.Fatalf("AdmitStartup WAL completed Fresh (%s): %v", tc.strategy, err)
			}
			defer admission.Close()

			if counters.fullInspect != 0 || counters.fastPath != 1 || counters.fastKinds[0] != "fresh-completed" {
				t.Fatalf("unexpected path counters: %+v", counters)
			}
			if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("consistency=%q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
			}
			if !admission.Report.Observed.BootstrapState.Present || !admission.Report.Observed.BootstrapState.ProjectInitialized {
				t.Fatalf("WAL-only bootstrap state not observed on Fresh fast path: %+v", admission.Report.Observed.BootstrapState)
			}
			if admission.Report.Observed.History["migrations"] != "not-inspected" {
				t.Fatalf("expected legacy history skipped, got %v", admission.Report.Observed.History)
			}
			legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
			legacyPreflightAssertNoTempStaging(t, dir)
		})
	}

	t.Run("fresh-completed-inline-data-key-without-file-on-disk", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
			withWAL:         true,
		})
		inlineKeyBytes, err := os.ReadFile(paths.DataKey)
		if err != nil {
			t.Fatalf("read fixture data.key: %v", err)
		}
		inlineKey := strings.TrimSpace(string(inlineKeyBytes))
		if err := os.Remove(paths.DataKey); err != nil {
			t.Fatalf("remove data.key to test inline env key: %v", err)
		}
		dir := filepath.Dir(paths.Database)
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		blockAdmissionTempStaging(t, dir)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true, DataKey: inlineKey})
		if err != nil {
			t.Fatalf("AdmitStartup inline-key completed Fresh: %v", err)
		}
		defer admission.Close()

		if counters.fullInspect != 0 || counters.fastPath != 1 || counters.fastKinds[0] != "fresh-completed" {
			t.Fatalf("inline-key completed Fresh should take fast path: %+v", counters)
		}
		if admission.Report.BridgeReadiness == nil || len(admission.Report.BridgeReadiness.Items) == 0 {
			t.Fatalf("expected standard BridgeReadiness observations on fast path, got %+v", admission.Report.BridgeReadiness)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		legacyPreflightAssertNoTempStaging(t, dir)
	})

	for _, tc := range []struct {
		name    string
		managed bool
		withWAL bool
	}{
		{name: "upgrade-completed-external-cold", managed: false, withWAL: false},
		{name: "upgrade-completed-external-with-wal-no-copy", managed: false, withWAL: true},
		{name: "upgrade-completed-managed-with-wal-no-copy", managed: true, withWAL: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, tc.managed)
			if tc.withWAL {
				legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
					Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
					Args:  []string{"bootstrap_state_v1", `{"connectionStorageMigrationVersion":1,"projectInitialized":true,"hasHistoricalData":true}`},
				})
			}
			legacyPreflightCreateLock(t, paths.Database)
			dir := filepath.Dir(paths.Database)
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			var walBefore [32]byte
			if tc.withWAL {
				walBefore = legacyPreflightFileDigest(t, paths.Database+"-wal")
				blockAdmissionTempStaging(t, dir)
			}
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err != nil {
				t.Fatalf("AdmitStartup completed Upgrade: %v", err)
			}
			defer admission.Close()

			if counters.fullInspect != 0 || counters.fastPath != 1 || counters.fastKinds[0] != "upgrade-completed" {
				t.Fatalf("unexpected path counters: %+v", counters)
			}
			if admission.UpgradeStage != UpgradeStageComplete || admission.Surface() != SurfaceFull {
				t.Fatalf("stage=%q surface=%q", admission.UpgradeStage, admission.Surface())
			}
			if admission.Report.Observed.History["migrations"] != "not-inspected" {
				t.Fatalf("expected legacy history skipped, got %v", admission.Report.Observed.History)
			}
			if tc.withWAL {
				if admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
					t.Fatalf("consistency=%q, want manager-fenced-wal-inplace", admission.Report.Observed.Consistency)
				}
				legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
				legacyPreflightAssertNoTempStaging(t, dir)
			} else {
				if admission.Report.Observed.Consistency != "manager-fenced-cold" {
					t.Fatalf("consistency=%q, want manager-fenced-cold", admission.Report.Observed.Consistency)
				}
				if after := legacyPreflightFileDigest(t, paths.Database); after != dbBefore {
					t.Fatal("cold Upgrade fast path mutated database")
				}
			}
		})
	}
}

func TestAdmitStartupUnlockedSinglePassEliminatesDuplicateInspect(t *testing.T) {
	ctx := context.Background()

	t.Run("unlocked-cold-native-v2-runs-single-inspect", func(t *testing.T) {
		paths := legacyPreflightMigratedV2Store(t)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{})
		if err != nil {
			t.Fatalf("AdmitStartup unlocked cold native v2: %v", err)
		}
		defer admission.Close()

		if counters.fullInspect != 1 || counters.unlockedVerify != 1 || counters.fastPath != 0 {
			t.Fatalf("expected single full inspect + 1 bounded verify, got %+v", counters)
		}
		if admission.Report.SourceKind != SourceKindNativeV2 || admission.Report.Observed.Consistency != "manager-fenced-cold" {
			t.Fatalf("sourceKind=%q consistency=%q", admission.Report.SourceKind, admission.Report.Observed.Consistency)
		}
		if admission.Surface() != SurfaceFull {
			t.Fatalf("surface=%q, want full", admission.Surface())
		}
	})

	for _, freshAdmission := range []bool{false, true} {
		t.Run(fmt.Sprintf("unlocked-fresh-empty-dir-freshAdmission=%v", freshAdmission), func(t *testing.T) {
			paths := fixturePaths(t)
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: freshAdmission})
			if err != nil {
				t.Fatalf("AdmitStartup unlocked fresh dir: %v", err)
			}
			defer admission.Close()

			if counters.fullInspect != 1 || counters.unlockedVerify != 1 || counters.fastPath != 0 {
				t.Fatalf("expected single full inspect + 1 bounded verify, got %+v", counters)
			}
			if freshAdmission && admission.PendingFresh == nil {
				t.Fatal("expected PendingFresh receipt on freshAdmission=true")
			}
		})
	}

	t.Run("unlocked-source-mutated-before-lock-verification-refuses", func(t *testing.T) {
		paths := legacyPreflightMigratedV2Store(t)
		prevFull := beforeFullSourceInspection
		prevBeforeVerify := beforeUnlockedSourceVerify
		provisionalRan := false
		beforeFullSourceInspection = func() { provisionalRan = true }
		// Simulate a concurrent WAL appearing after the provisional inspect and
		// lock acquisition, immediately before bounded source verification.
		beforeUnlockedSourceVerify = func() {
			_ = os.WriteFile(paths.Database+"-wal", []byte("concurrent-wal-before-fence"), 0o600)
		}
		t.Cleanup(func() {
			beforeFullSourceInspection = prevFull
			beforeUnlockedSourceVerify = prevBeforeVerify
		})

		admission, err := AdmitStartup(ctx, paths, Options{})
		if !provisionalRan {
			t.Fatal("provisional inspect did not run")
		}
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("concurrent WAL mutation before fence verification was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed before startup admission") {
			t.Fatalf("unexpected error = %v", err)
		}
	})

	t.Run("unlocked-fresh-source-mutated-before-lock-verification-refuses-and-retains-marker", func(t *testing.T) {
		paths := fixturePaths(t)
		prevBeforeVerify := beforeUnlockedSourceVerify
		beforeUnlockedSourceVerify = func() {
			_ = os.WriteFile(paths.Database, []byte("concurrent-db-before-fence"), 0o600)
		}
		t.Cleanup(func() { beforeUnlockedSourceVerify = prevBeforeVerify })

		admission, err := AdmitStartup(ctx, paths, Options{})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("concurrent database appearance on fresh dir was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed before startup admission") {
			t.Fatalf("unexpected error = %v", err)
		}
		// Because a database appeared beside the new lock, Admission.Close() must
		// retain the marker instead of discarding it over a partial source.
		if _, statErr := os.Lstat(paths.Database + ".manager.lock"); statErr != nil {
			t.Fatalf("expected marker retained when partial source appeared: %v", statErr)
		}
	})

	t.Run("unlocked-same-size-restored-mtime-db-rewrite-refused", func(t *testing.T) {
		paths := legacyPreflightMigratedV2Store(t)
		db, err := sql.Open("sqlite", paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('in_place_marker', 'aaaa', 1)`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		legacyPreflightCheckpointToMain(t, paths.Database)

		// Prepare an idempotent same-size mutated SQLite payload on a scratch
		// copy so ApplyDetectableRewrite can write identical bytes across ticks
		// without altering file size.
		origBytes, err := os.ReadFile(paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		scratchDB := filepath.Join(t.TempDir(), "mutated.sqlite")
		if err := os.WriteFile(scratchDB, origBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		scratchConn, err := sql.Open("sqlite", scratchDB)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = scratchConn.Exec(`pragma journal_mode = delete`)
		if _, err := scratchConn.Exec(`update settings set value = 'bbbb' where key = 'in_place_marker'`); err != nil {
			_ = scratchConn.Close()
			t.Fatal(err)
		}
		if err := scratchConn.Close(); err != nil {
			t.Fatal(err)
		}
		legacyPreflightCheckpointToMain(t, scratchDB)
		mutatedBytes, err := os.ReadFile(scratchDB)
		if err != nil {
			t.Fatal(err)
		}
		if len(mutatedBytes) != len(origBytes) {
			t.Fatalf("mutated SQLite size = %d, want identical %d", len(mutatedBytes), len(origBytes))
		}

		testutil.PrepareDetectableRewrite(t, paths.Database, copyinmarker.ChangeStamp)
		origInfo, err := os.Lstat(paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		origStamp, err := copyinmarker.ChangeStamp(paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		var hookErr error
		prevBeforeVerify := beforeUnlockedSourceVerify
		beforeUnlockedSourceVerify = func() {
			hookErr = testutil.ApplyDetectableRewrite(t, paths.Database, origStamp, func() error {
				fd, openErr := os.OpenFile(paths.Database, os.O_WRONLY, 0)
				if openErr != nil {
					return openErr
				}
				if _, writeErr := fd.WriteAt(mutatedBytes, 0); writeErr != nil {
					_ = fd.Close()
					return writeErr
				}
				if closeErr := fd.Close(); closeErr != nil {
					return closeErr
				}
				return os.Chtimes(paths.Database, origInfo.ModTime(), origInfo.ModTime())
			}, copyinmarker.ChangeStamp)
		}
		t.Cleanup(func() { beforeUnlockedSourceVerify = prevBeforeVerify })

		admission, err := AdmitStartup(ctx, paths, Options{})
		if hookErr != nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatalf("in-place DB rewrite precondition failed: %v", hookErr)
		}
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("same-size restored-mtime in-place DB rewrite before fence verification was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed before startup admission") {
			t.Fatalf("unexpected error = %v", err)
		}
	})

	t.Run("unlocked-post-lock-content-verification-catches-fresh-checkpoint-storage-bootstrap-schema-and-upgrade-drift", func(t *testing.T) {
		t.Run("fresh-checkpoint-inserted", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_operation_v1', '{}', 2)`); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			lock, err := processlock.Acquire(paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()

			err = verifyUnlockedDatabaseContent(ctx, paths, Options{}, lock, &before, UpgradeStageNone, "", nil)
			if err == nil || !strings.Contains(err.Error(), "Fresh store requires its product-owned admission path") {
				t.Fatalf("expected Fresh admission path refusal, got %v", err)
			}
		})

		t.Run("connection-storage-changed", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			rawKey, _, err := security.LoadOrCreateDataKey("", paths.DataKey)
			if err != nil {
				t.Fatal(err)
			}
			protector, err := security.NewProtector(rawKey)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := protector.ProtectString(fixtureManagementKey)
			if err != nil {
				t.Fatal(err)
			}
			cfgRaw, err := json.Marshal(model.ManagerConfig{
				CPAConnection: model.ManagerCPAConnectionConfig{
					CPABaseURL:    "https://drifted.example",
					ManagementKey: sealed,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('manager_config_v1', ?, 2)`, string(cfgRaw)); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			lock, err := processlock.Acquire(paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()

			err = verifyUnlockedDatabaseContent(ctx, paths, Options{}, lock, &before, UpgradeStageNone, "", nil)
			if err == nil || !strings.Contains(err.Error(), "Manager source changed before startup admission") {
				t.Fatalf("expected connection storage drift refusal, got %v", err)
			}
		})

		t.Run("bootstrap-state-changed", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('bootstrap_state_v1', '{"connectionStorageMigrationVersion":1,"projectInitialized":true,"hasHistoricalData":true}', 2)`); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			lock, err := processlock.Acquire(paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()

			err = verifyUnlockedDatabaseContent(ctx, paths, Options{}, lock, &before, UpgradeStageNone, "", nil)
			if err == nil || !strings.Contains(err.Error(), "Manager source changed before startup admission") {
				t.Fatalf("expected bootstrap state drift refusal, got %v", err)
			}
		})

		t.Run("required-schema-altered", func(t *testing.T) {
			paths := legacyPreflightMigratedV2Store(t)
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`alter table gateway_source_binding_revision add column drifted_extra text`); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			lock, err := processlock.Acquire(paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()

			err = verifyUnlockedDatabaseContent(ctx, paths, Options{}, lock, &before, UpgradeStageNone, "", nil)
			if err == nil || !strings.Contains(err.Error(), "Manager source changed before startup admission") {
				t.Fatalf("expected schema drift refusal, got %v", err)
			}
		})

		t.Run("upgrade-stage-changed-under-db-reader", func(t *testing.T) {
			paths := legacyPreflightVerifyUpgradedStore(t)
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			lock, err := processlock.Acquire(paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()

			// Pre-lock stage was recorded as UpgradeStageNone while DB now holds verify.
			reader := DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey}
			err = verifyUnlockedDatabaseContent(ctx, paths, Options{UpgradeAdmission: reader}, lock, &before, UpgradeStageNone, "", reader)
			if err == nil || !strings.Contains(err.Error(), "Manager source changed before startup admission") {
				t.Fatalf("expected upgrade stage drift refusal, got %v", err)
			}
		})
	})
}

func TestAdmitStartupThreeLayerNegativeBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("unknown-schema-sqlite-refused-and-preserved", func(t *testing.T) {
		paths := fixturePaths(t)
		db, err := sql.Open("sqlite", paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`create table foreign_app_data (id integer primary key, body text)`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		root := filepath.Dir(paths.Database)
		before := legacyPreflightDirectorySnapshot(t, root)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("unknown schema SQLite database was admitted")
		}
		if counters.fastPath != 0 || counters.fullInspect != 1 {
			t.Fatalf("expected fallback full inspect only, got %+v", counters)
		}
		if after := legacyPreflightDirectorySnapshot(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("unknown source tree mutated:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("legacy-1x-cold-refused-and-preserved", func(t *testing.T) {
		paths := legacyPreflightV1Store(t)
		root := filepath.Dir(paths.Database)
		before := legacyPreflightDirectorySnapshot(t, root)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("legacy 1.x store was admitted")
		}
		if counters.fastPath != 0 || counters.fullInspect != 1 {
			t.Fatalf("expected legacy full inspect only, got %+v", counters)
		}
		if after := legacyPreflightDirectorySnapshot(t, root); !reflect.DeepEqual(before, after) {
			t.Fatalf("legacy 1.x source tree mutated:\nbefore=%v\nafter=%v", before, after)
		}
	})

	t.Run("corrupt-db-with-finalized-fresh-receipt-and-live-wal-refused-without-deleting-sidecars", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
			withWAL:         true,
		})
		if err := os.WriteFile(paths.Database, []byte("not-a-valid-sqlite-database-file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.Database+"-shm", []byte("existing-live-shm-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		shmBefore := legacyPreflightFileDigest(t, paths.Database+"-shm")
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("corrupt database with finalized Fresh receipt was admitted")
		}
		if counters.fastPath != 0 {
			t.Fatalf("corrupt database must not take fast path: %+v", counters)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		if after := legacyPreflightFileDigest(t, paths.Database+"-shm"); after != shmBefore {
			t.Fatal("refused corrupt DB modified or deleted live -shm")
		}
	})

	t.Run("corrupt-db-with-upgrade-lock-and-live-wal-refused-without-deleting-sidecars", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values ('k', 'v', 1)`,
		})
		legacyPreflightCreateLock(t, paths.Database)
		if err := os.WriteFile(paths.Database, []byte("corrupted-upgrade-db-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.Database+"-shm", []byte("existing-live-shm-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		shmBefore := legacyPreflightFileDigest(t, paths.Database+"-shm")
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("corrupt database with upgrade lock was admitted")
		}
		if counters.fastPath != 0 {
			t.Fatalf("corrupt database must not take fast path: %+v", counters)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
		if after := legacyPreflightFileDigest(t, paths.Database+"-shm"); after != shmBefore {
			t.Fatal("refused corrupt DB modified or deleted live -shm")
		}
	})

	t.Run("replaced-db-fresh-receipt-with-legacy-1x-db-refused", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
		})
		legacyPaths := legacyPreflightV1Store(t)
		legacyBytes, err := os.ReadFile(legacyPaths.Database)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.Database, legacyBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("legacy 1.x replacement behind Fresh receipt was admitted")
		}
		if counters.fastPath != 0 || counters.fullInspect != 1 {
			t.Fatalf("expected fast path decline + legacy refusal, got %+v", counters)
		}
	})

	for _, tc := range []struct {
		name string
		opts completedFreshFixtureOptions
	}{
		{
			name: "fresh-incomplete-product-complete-false",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: false, claimClosed: true},
		},
		{
			name: "fresh-incomplete-missing-inference-prefix",
			opts: completedFreshFixtureOptions{strategy: bootstrap.NewManaged, productComplete: true, inferenceCommitted: false, claimClosed: true},
		},
		{
			name: "fresh-unclosed-authority-claim",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: false},
		},
		{
			name: "fresh-missing-admin-credential",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true, omitAdminCredential: true},
		},
		{
			name: "fresh-missing-data-key",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true, omitDataKey: true},
		},
		{
			name: "fresh-wrong-data-key",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true, wrongDataKey: true},
		},
		{
			name: "fresh-corrupt-operation-checkpoint",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true, corruptOperation: true},
		},
		{
			name: "fresh-mismatched-operation-identity",
			opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true, mismatchIdentity: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths, _ := completedFreshFixture(t, tc.opts)
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
			if err == nil && admission != nil {
				defer admission.Close()
			}
			if counters.fastPath != 0 {
				t.Fatalf("%s must never take initialized-v2 fast path: %+v", tc.name, counters)
			}
			if counters.fullInspect != 1 {
				t.Fatalf("%s expected conservative full inspect fallback (1), got %+v", tc.name, counters)
			}
		})
	}

	t.Run("fresh-store-valid-divergences-decline-fast-path", func(t *testing.T) {
		cases := []struct {
			name   string
			opts   completedFreshFixtureOptions
			mutate func(t *testing.T, db *sql.DB, paths sqlite.InspectionPaths)
		}{
			{
				name: "malformed-authority-extra-field-type",
				opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true},
				mutate: func(t *testing.T, db *sql.DB, _ sqlite.InspectionPaths) {
					if _, err := db.Exec(`update settings set value = ? where key = 'fresh_authority_v1'`, `{"claimClosed":true,"claimGeneration":"bad"}`); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "connect-external-with-unexpected-adoption-ciphertext",
				opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true},
				mutate: func(t *testing.T, db *sql.DB, paths sqlite.InspectionPaths) {
					rawKey, err := security.LoadExistingDataKey("", paths.DataKey)
					if err != nil {
						t.Fatal(err)
					}
					protector, err := security.NewProtector(rawKey)
					if err != nil {
						t.Fatal(err)
					}
					sealed, err := protector.ProtectString(`{"unexpected":"adoption"}`)
					if err != nil {
						t.Fatal(err)
					}
					encoded, err := json.Marshal(sealed)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_adoption_v1', ?, 2)`, string(encoded)); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "adopt-existing-destination-identity-mismatch",
				opts: completedFreshFixtureOptions{strategy: bootstrap.AdoptExisting, productComplete: true, inferenceCommitted: true, claimClosed: true},
				mutate: func(t *testing.T, db *sql.DB, paths sqlite.InspectionPaths) {
					rawKey, err := security.LoadExistingDataKey("", paths.DataKey)
					if err != nil {
						t.Fatal(err)
					}
					protector, err := security.NewProtector(rawKey)
					if err != nil {
						t.Fatal(err)
					}
					sealed, err := protector.ProtectString(fixtureManagementKey)
					if err != nil {
						t.Fatal(err)
					}
					cfgRaw, err := json.Marshal(model.ManagerConfig{
						CPAConnection: model.ManagerCPAConnectionConfig{
							CPABaseURL:    "https://different-destination.example",
							ManagementKey: sealed,
						},
					})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`update settings set value = ? where key = 'manager_config_v1'`, string(cfgRaw)); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "config-groups-invalid",
				opts: completedFreshFixtureOptions{strategy: bootstrap.ConnectExternal, productComplete: true, claimClosed: true},
				mutate: func(t *testing.T, db *sql.DB, _ sqlite.InspectionPaths) {
					damaged := `{"fields":{},"groups":{"retry":{"latest":"not-hex","operations":{}}}}`
					if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_config_fields_v1', ?, 2)`, damaged); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name: "independent-corrupt-adoption-ciphertext",
				opts: completedFreshFixtureOptions{strategy: bootstrap.AdoptExisting, productComplete: true, inferenceCommitted: true, claimClosed: true},
				mutate: func(t *testing.T, db *sql.DB, _ sqlite.InspectionPaths) {
					// Keep manager_config_v1 valid under the real data.key while
					// replacing fresh_adoption_v1 with a syntactically valid sealed
					// envelope encrypted under a different key.
					otherRawKey, err := security.LoadExistingDataKey(strings.Repeat("9", 64), "")
					if err != nil {
						t.Fatal(err)
					}
					otherProtector, err := security.NewProtector(otherRawKey)
					if err != nil {
						t.Fatal(err)
					}
					sealedOther, err := otherProtector.ProtectString(`{"source":"wrong-key"}`)
					if err != nil {
						t.Fatal(err)
					}
					encoded, err := json.Marshal(sealedOther)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`update settings set value = ? where key = 'fresh_adoption_v1'`, string(encoded)); err != nil {
						t.Fatal(err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				paths, _ := completedFreshFixture(t, tc.opts)
				db, err := sql.Open("sqlite", paths.Database)
				if err != nil {
					t.Fatal(err)
				}
				tc.mutate(t, db, paths)
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				legacyPreflightCheckpointToMain(t, paths.Database)
				counters := installAdmissionCounters(t)

				admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
				if err == nil && admission != nil {
					defer admission.Close()
				}
				if counters.fastPath != 0 || counters.fullInspect != 1 {
					t.Fatalf("%s must decline fast path and fall back to full inspect: %+v", tc.name, counters)
				}
			})
		}
	})

	t.Run("fresh-inline-key-vs-disk-key-conflict", func(t *testing.T) {
		t.Run("valid-inline-key-overrides-wrong-disk-key-takes-fast-path", func(t *testing.T) {
			paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
				strategy:        bootstrap.ConnectExternal,
				productComplete: true,
				claimClosed:     true,
				withWAL:         true,
			})
			validInlineBytes, err := os.ReadFile(paths.DataKey)
			if err != nil {
				t.Fatal(err)
			}
			validInlineKey := strings.TrimSpace(string(validInlineBytes))
			legacyPreflightOverwriteWrongDataKey(t, paths.DataKey)
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true, DataKey: validInlineKey})
			if err != nil {
				t.Fatalf("valid inline key with wrong disk key should admit: %v", err)
			}
			defer admission.Close()
			if counters.fastPath != 1 || counters.fullInspect != 0 {
				t.Fatalf("expected fast path hit with valid inline key, got %+v", counters)
			}
		})

		t.Run("wrong-inline-key-overrides-valid-disk-key-declines-fast-path", func(t *testing.T) {
			paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
				strategy:        bootstrap.ConnectExternal,
				productComplete: true,
				claimClosed:     true,
				withWAL:         true,
			})
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{
				FreshAdmission: true,
				DataKey:        strings.Repeat("f", 64),
			})
			if err == nil && admission != nil {
				defer admission.Close()
			}
			if counters.fastPath != 0 || counters.fullInspect != 1 {
				t.Fatalf("wrong inline key must decline fast path even with valid disk key, got %+v", counters)
			}
		})
	})

	t.Run("upgrade-completed-store-with-fresh-checkpoint-and-non-fresh-admission-refused", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		db, err := sql.Open("sqlite", paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_operation_v1', '{}', 2)`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		legacyPreflightCheckpointToMain(t, paths.Database)
		legacyPreflightCreateLock(t, paths.Database)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("upgrade-completed store carrying fresh_operation_v1 was admitted without FreshAdmission")
		}
		if !strings.Contains(err.Error(), "Fresh store requires its product-owned admission path") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 {
			t.Fatalf("conflicting Fresh/Upgrade store must not succeed on fast path: %+v", counters)
		}
	})

	t.Run("fresh-pending-receipt-stays-on-pending-path", func(t *testing.T) {
		paths := fixturePaths(t)
		lock, err := processlock.AcquireNew(paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lock.BeginFreshAdmission(); err != nil {
			_ = lock.Close()
			t.Fatal(err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err != nil {
			t.Fatalf("pending fresh admission: %v", err)
		}
		defer admission.Close()
		if admission.PendingFresh == nil {
			t.Fatal("expected PendingFresh receipt")
		}
		if counters.fastPath != 0 || counters.fullInspect != 0 {
			t.Fatalf("pending fresh should exit before fast/full paths: %+v", counters)
		}
	})

	t.Run("fresh-wal-reverts-product-complete-never-skipped-via-immutable", func(t *testing.T) {
		paths, identity := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
		})
		// Revert ProductComplete to false ONLY in the WAL while main DB still
		// holds ProductComplete=true. Fast path MUST read real WAL and decline.
		revertedOp := bootstrap.FreshOperation{
			Version:          bootstrap.FreshContractVersion,
			Identity:         identity,
			Revision:         4,
			AdminInitialized: true,
			ProductComplete:  false,
			GatewayPending:   true,
			Routing: bootstrap.FreshRoutingCheckpoint{
				OperationID: identity.OperationID,
				Revision:    2,
				Target:      "/control-v2",
				Stage:       bootstrap.PrefixCommitted,
				Committed:   true,
			},
			Strategy: bootstrap.FreshStrategyCheckpoint{
				Strategy:         bootstrap.ConnectExternal,
				TargetIdentity:   "external:sha256:" + hex.EncodeToString(sha256Array("https://cpa.fresh.example")),
				TargetGeneration: 1,
				Stage:            "committed",
			},
		}
		raw, err := json.Marshal(revertedOp)
		if err != nil {
			t.Fatal(err)
		}
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `update settings set value = ? where key = 'fresh_operation_v1'`,
			Args:  []string{string(raw)},
		})
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, paths.Database+"-wal")
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err == nil && admission != nil {
			defer admission.Close()
		}
		if counters.fastPath != 0 {
			t.Fatalf("WAL-reverted incomplete Fresh store took fast path (WAL ignored?): %+v", counters)
		}
		if counters.fullInspect != 1 {
			t.Fatalf("expected fallback full inspect, got %+v", counters)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("fresh-non-empty-rollback-journal-refused-and-preserved", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
		})
		journalPath := paths.Database + "-journal"
		if err := os.WriteFile(journalPath, []byte("live-rollback-journal-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		journalBefore := legacyPreflightFileDigest(t, journalPath)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("non-empty rollback journal was admitted")
		}
		if counters.fastPath != 0 {
			t.Fatalf("rollback journal took fast path: %+v", counters)
		}
		if after := legacyPreflightFileDigest(t, journalPath); after != journalBefore {
			t.Fatal("refused startup modified or deleted live rollback journal")
		}
	})

	t.Run("fresh-corrupt-wal-refused-without-creating-shm", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
			withWAL:         true,
		})
		walPath := paths.Database + "-wal"
		walBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatal(err)
		}
		walBytes[32+16] ^= 0xff
		if err := os.WriteFile(walPath, walBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		dbBefore := legacyPreflightFileDigest(t, paths.Database)
		walBefore := legacyPreflightFileDigest(t, walPath)
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("corrupt WAL on Fresh store was admitted")
		}
		if counters.fastPath != 0 {
			t.Fatalf("corrupt WAL took fast path: %+v", counters)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("corrupt WAL created -shm: %v", statErr)
		}
		legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
	})

	t.Run("upgrade-unfinished-stages-never-take-fast-path", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			stage      model.UpgradeStage
			wantReason UpgradeReason
		}{
			{name: "verify", stage: model.UpgradeStageVerify},
			{name: "failed", stage: model.UpgradeStageFailed},
			{name: "rolled_back", stage: model.UpgradeStageRolledBack, wantReason: ReasonUpgradeRolledBack},
		} {
			t.Run(tc.name, func(t *testing.T) {
				paths := legacyPreflightVerifyUpgradedStore(t)
				if tc.stage != model.UpgradeStageVerify {
					db, err := sql.Open("sqlite", paths.Database)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`update upgrade_operations set stage = ? where id = 1`, string(tc.stage)); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					legacyPreflightCheckpointToMain(t, paths.Database)
				}
				legacyPreflightCreateLock(t, paths.Database)
				counters := installAdmissionCounters(t)

				admission, err := AdmitStartup(ctx, paths, Options{
					UpgradeAdmission: DatabaseUpgradeAdmission{
						DatabasePath: paths.Database,
						DataKeyPath:  paths.DataKey,
					},
				})
				if err != nil {
					t.Fatalf("unfinished upgrade stage %q unexpected error: %v", tc.stage, err)
				}
				defer admission.Close()
				if counters.fastPath != 0 || counters.fullInspect != 1 {
					t.Fatalf("unfinished upgrade stage %q unexpected path counters: %+v", tc.stage, counters)
				}
				if admission.Surface() != SurfaceUpgradeOnly || admission.UpgradeStage != UpgradeStageInProgress {
					t.Fatalf("stage=%q surface=%q upgradeStage=%q, want upgrade-only/in_progress", tc.stage, admission.Surface(), admission.UpgradeStage)
				}
				if admission.UpgradeReason != tc.wantReason {
					t.Fatalf("reason=%q, want %q", admission.UpgradeReason, tc.wantReason)
				}
			})
		}
	})

	t.Run("upgrade-awaiting-commit-marker-never-takes-fast-path", func(t *testing.T) {
		paths := legacyPreflightMigratedV2Store(t)
		legacyPreflightCreateLock(t, paths.Database)
		if err := copyinmarker.Write(filepath.Dir(paths.Database), copyinmarker.Marker{
			Version:                 copyinmarker.Version,
			Phase:                   copyinmarker.PhaseMaterializing,
			TargetDatabase:          paths.Database,
			SourceKind:              SourceKindUpgradedLegacy,
			SourceFingerprintBefore: "source-fingerprint",
			SourceFingerprintAfter:  "source-fingerprint",
			BackupManifestSHA256:    "backup-manifest-sha256",
			WrittenAtMS:             1,
		}); err != nil {
			t.Fatal(err)
		}
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err != nil {
			t.Fatalf("awaiting commit marker admission: %v", err)
		}
		defer admission.Close()
		if counters.fastPath != 0 || admission.Surface() != SurfaceUpgradeOnly {
			t.Fatalf("awaiting commit marker counters=%+v surface=%q", counters, admission.Surface())
		}
	})

	for _, tc := range []struct {
		name    string
		managed bool
		withWAL bool
	}{
		{name: "upgrade-completed-missing-data-key-external-cold", managed: false, withWAL: false},
		{name: "upgrade-completed-missing-data-key-external-wal", managed: false, withWAL: true},
		{name: "upgrade-completed-missing-data-key-managed-wal", managed: true, withWAL: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, tc.managed)
			if tc.withWAL {
				legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
					Query: `insert into settings (key, value, updated_at_ms) values ('k', 'v', 1)`,
				})
			}
			legacyPreflightCreateLock(t, paths.Database)
			if err := os.Remove(paths.DataKey); err != nil {
				t.Fatalf("remove data.key: %v", err)
			}
			dbBefore := legacyPreflightFileDigest(t, paths.Database)
			var walBefore [32]byte
			if tc.withWAL {
				walBefore = legacyPreflightFileDigest(t, paths.Database+"-wal")
				blockAdmissionTempStaging(t, filepath.Dir(paths.Database))
			}
			counters := installAdmissionCounters(t)

			admission, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{
					DatabasePath: paths.Database,
					DataKeyPath:  paths.DataKey,
				},
			})
			if err == nil {
				if admission != nil {
					_ = admission.Close()
				}
				t.Fatal("completed Upgrade with missing data.key was admitted")
			}
			if counters.fastPath != 0 {
				t.Fatalf("missing data.key took fast path: %+v", counters)
			}
			if !strings.Contains(err.Error(), "data key") {
				t.Fatalf("refusal does not mention data key: %v", err)
			}
			if tc.withWAL {
				legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
			} else if after := legacyPreflightFileDigest(t, paths.Database); after != dbBefore {
				t.Fatal("missing data.key refusal mutated database")
			}
		})
	}
}

func TestAdmitStartupUpgradeEvidenceVersionBinding(t *testing.T) {
	ctx := context.Background()

	t.Run("cold-upgrade-complete-replaced-with-other-native-v2-db-between-phases-refused", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightCreateLock(t, paths.Database)
		otherPaths := legacyPreflightVerifyUpgradedStore(t)
		otherBytes, err := os.ReadFile(otherPaths.Database)
		if err != nil {
			t.Fatal(err)
		}

		prevHook := beforeInitializedV2Admission
		beforeInitializedV2Admission = func() {
			// Atomically swap DB A (complete) with DB B (verify) after
			// readRecordedUpgradeWithOptions already read DB A.
			tmp := paths.Database + ".swap"
			if writeErr := os.WriteFile(tmp, otherBytes, 0o600); writeErr != nil {
				t.Fatalf("write replacement DB: %v", writeErr)
			}
			if renameErr := os.Rename(tmp, paths.Database); renameErr != nil {
				t.Fatalf("swap replacement DB: %v", renameErr)
			}
		}
		t.Cleanup(func() { beforeInitializedV2Admission = prevHook })
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("DB replacement between Upgrade read and fast path was admitted with stale evidence")
		}
		if !strings.Contains(err.Error(), "Manager source changed after Upgrade operation verification") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 || counters.fullInspect != 0 {
			t.Fatalf("drifted Upgrade source must fail closed before full/fast admission: %+v", counters)
		}
	})

	t.Run("cold-upgrade-complete-wal-appended-reverting-stage-to-verify-between-phases-refused", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightCreateLock(t, paths.Database)

		prevHook := beforeInitializedV2Admission
		beforeInitializedV2Admission = func() {
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `update upgrade_operations set stage = 'verify' where id = 1`,
			})
		}
		t.Cleanup(func() { beforeInitializedV2Admission = prevHook })
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("WAL append reverting stage to verify between phases was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed after Upgrade operation verification") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 || counters.fullInspect != 0 {
			t.Fatalf("drifted cold->WAL Upgrade source must fail closed: %+v", counters)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("drifted Upgrade source created -shm: %v", statErr)
		}
	})

	t.Run("wal-upgrade-complete-wal-appended-reverting-stage-to-failed-between-phases-refused", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
			Query: `insert or replace into settings (key, value, updated_at_ms) values ('wal_seed', 'ok', 2)`,
		})
		legacyPreflightCreateLock(t, paths.Database)

		prevHook := beforeInitializedV2Admission
		beforeInitializedV2Admission = func() {
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `update upgrade_operations set stage = 'failed' where id = 1`,
			})
		}
		t.Cleanup(func() { beforeInitializedV2Admission = prevHook })
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("WAL append reverting stage to failed on live WAL store was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed after Upgrade operation verification") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 || counters.fullInspect != 0 {
			t.Fatalf("drifted WAL Upgrade source must fail closed: %+v", counters)
		}
	})

	t.Run("upgrade-complete-data-key-swapped-between-phases-refused", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		legacyPreflightCreateLock(t, paths.Database)

		prevHook := beforeInitializedV2Admission
		beforeInitializedV2Admission = func() {
			legacyPreflightOverwriteWrongDataKey(t, paths.DataKey)
		}
		t.Cleanup(func() { beforeInitializedV2Admission = prevHook })
		counters := installAdmissionCounters(t)

		admission, err := AdmitStartup(ctx, paths, Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		})
		if err == nil {
			if admission != nil {
				_ = admission.Close()
			}
			t.Fatal("data.key replacement between Upgrade read and fast path was admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed after Upgrade operation verification") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 || counters.fullInspect != 0 {
			t.Fatalf("drifted data.key Upgrade source must fail closed: %+v", counters)
		}
	})

	t.Run("upgrade-complete-unavailable-change-stamp-fails-closed-and-never-admits-surface-full", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			withWAL    bool
			createLock bool
		}{
			{name: "locked-cold", withWAL: false, createLock: true},
			{name: "locked-wal", withWAL: true, createLock: true},
			{name: "unlocked-cold", withWAL: false, createLock: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				paths := legacyPreflightCompletedUpgradedStore(t, false)
				if tc.withWAL {
					legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
						Query: `insert or replace into settings (key, value, updated_at_ms) values ('wal_stamp_test', 'ok', 2)`,
					})
				}
				if tc.createLock {
					legacyPreflightCreateLock(t, paths.Database)
				}
				restore := sqlite.SetFileChangeStampResolverForTest(
					func(string, os.FileInfo) (string, bool) { return "", false },
					func(*os.File, os.FileInfo) (string, bool) { return "", false },
				)
				t.Cleanup(restore)
				counters := installAdmissionCounters(t)

				admission, err := AdmitStartup(ctx, paths, Options{
					UpgradeAdmission: DatabaseUpgradeAdmission{
						DatabasePath: paths.Database,
						DataKeyPath:  paths.DataKey,
					},
				})
				if err == nil {
					if admission != nil {
						_ = admission.Close()
					}
					t.Fatalf("%s: UpgradeStageComplete with unavailable change stamp unexpectedly admitted", tc.name)
				}
				if !strings.Contains(err.Error(), "source version witness unavailable") {
					t.Fatalf("%s: unexpected error = %v", tc.name, err)
				}
				if counters.fastPath != 0 || counters.fullInspect != 0 {
					t.Fatalf("%s: unavailable change stamp must fail closed before fast/full admission: %+v", tc.name, counters)
				}
			})
		}
	})
}

func sha256Array(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func seedLargeHistoryAndWAL(t *testing.T, dbPath string, walBlobCount int) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open store for seeding: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin seed tx: %v", err)
	}
	for i := range 1005 {
		if _, err := tx.Exec(`insert or replace into usage_data_migrations (name, status, updated_at_ms) values (?, 'completed', ?)`,
			fmt.Sprintf("bench_mig_%04d", i), i+1); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("seed migration %d: %v", i, err)
		}
		if _, err := tx.Exec(`insert into usage_archive_runs (id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms) values (?, 'manual', 1, 'jsonl.gz', 'completed', ?, ?, 0, ?, ?)`,
			fmt.Sprintf("bench_run_%04d", i), i+1, i+1, i+1, i+1); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("seed archive run %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("commit history seed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded store: %v", err)
	}
	legacyPreflightCheckpointToMain(t, dbPath)

	if walBlobCount > 0 {
		// Append real committed WAL frames (~4 KiB per row -> ~4 MiB for 1024 rows)
		// using a single compact SQL CTE so env-var size stays small.
		legacyPreflightAppendWAL(t, dbPath, legacyPreflightWALStatement{
			Query: fmt.Sprintf(`with recursive cnt(x) as (select 1 union all select x+1 from cnt where x < %d)
insert or replace into settings (key, value, updated_at_ms)
select printf('wal_bench_%%04d', x), hex(randomblob(1900)), x from cnt`, walBlobCount),
		})
	}
}

func medianDuration(values []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

// TestAdmitStartupInitializedV2PerformanceComparison verifies deterministic
// call-count reductions and logs observed startup latency between the AD-02
// fast path / single-pass unlocked admission and the previous full legacy
// classification baseline on identical stores with populated history tables
// and non-empty WALs.
func TestAdmitStartupInitializedV2PerformanceComparison(t *testing.T) {
	ctx := context.Background()
	const iterations = 5

	t.Run("upgrade-completed-wal-fast-path-vs-legacy-full-classification", func(t *testing.T) {
		paths := legacyPreflightCompletedUpgradedStore(t, false)
		seedLargeHistoryAndWAL(t, paths.Database, 1024) // ~4 MiB live WAL + 2010 history rows
		legacyPreflightCreateLock(t, paths.Database)
		walInfo, err := os.Stat(paths.Database + "-wal")
		if err != nil {
			t.Fatal(err)
		}

		opts := Options{
			UpgradeAdmission: DatabaseUpgradeAdmission{
				DatabasePath: paths.Database,
				DataKeyPath:  paths.DataKey,
			},
		}

		// Warmup once before timed measurement.
		if warm, err := AdmitStartup(ctx, paths, opts); err != nil {
			t.Fatalf("warmup fast AdmitStartup: %v", err)
		} else if err := warm.Close(); err != nil {
			t.Fatalf("close warmup admission: %v", err)
		}

		fastDurations := make([]time.Duration, 0, iterations)
		baselineDurations := make([]time.Duration, 0, iterations)
		counters := installAdmissionCounters(t)

		// Measure AD-02 fast path via AdmitStartup.
		for i := range iterations {
			start := time.Now()
			admission, err := AdmitStartup(ctx, paths, opts)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("fast AdmitStartup iter %d: %v", i, err)
			}
			if admission.Report.Observed.History["migrations"] != "not-inspected" {
				_ = admission.Close()
				t.Fatalf("fast path scanned legacy history: %v", admission.Report.Observed.History)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close fast admission iter %d: %v", i, err)
			}
			fastDurations = append(fastDurations, elapsed)
		}
		fastFullCalls := counters.fullInspect
		fastHitCalls := counters.fastPath

		// Measure previous baseline on the exact same store: lock + upgrade read + full InspectLegacySource.
		counters.fullInspect = 0
		counters.fastPath = 0
		for i := range iterations {
			start := time.Now()
			lock, err := processlock.AcquireExisting(paths.Database)
			if err != nil {
				t.Fatalf("baseline acquire lock iter %d: %v", i, err)
			}
			stage, _, evidence, err := upgradeAdmissionStageAndReasonWithLock(ctx, opts.UpgradeAdmission, lock)
			if err != nil || stage != UpgradeStageComplete {
				_ = lock.Close()
				t.Fatalf("baseline upgrade read iter %d: stage=%q err=%v", i, stage, err)
			}
			report, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, lock, false, evidence.inPlaceOwned)
			elapsed := time.Since(start)
			_ = lock.Close()
			if err != nil || report.SourceKind != SourceKindNativeV2 {
				t.Fatalf("baseline full inspect iter %d: kind=%q err=%v", i, report.SourceKind, err)
			}
			baselineDurations = append(baselineDurations, elapsed)
		}
		baselineFullCalls := counters.fullInspect
		baselineFastHits := counters.fastPath

		fastMedian := medianDuration(fastDurations)
		baselineMedian := medianDuration(baselineDurations)
		t.Logf("upgrade-completed WAL (%d bytes): fast_median=%v (full_inspect=%d, fast_hits=%d) vs baseline_median=%v (full_inspect=%d)",
			walInfo.Size(), fastMedian, fastFullCalls, fastHitCalls, baselineMedian, baselineFullCalls)

		if fastFullCalls != 0 || fastHitCalls != iterations || baselineFullCalls != iterations || baselineFastHits != 0 {
			t.Fatalf("unexpected call counts: fast_full=%d fast_hits=%d baseline_full=%d baseline_fast=%d", fastFullCalls, fastHitCalls, baselineFullCalls, baselineFastHits)
		}
	})

	t.Run("fresh-completed-wal-fast-path-vs-legacy-full-classification", func(t *testing.T) {
		paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
		})
		seedLargeHistoryAndWAL(t, paths.Database, 64) // modest WAL + 2010 history rows

		if warm, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true}); err != nil {
			t.Fatalf("warmup Fresh AdmitStartup: %v", err)
		} else if err := warm.Close(); err != nil {
			t.Fatalf("close warmup Fresh admission: %v", err)
		}

		fastDurations := make([]time.Duration, 0, iterations)
		baselineDurations := make([]time.Duration, 0, iterations)
		counters := installAdmissionCounters(t)

		for i := range iterations {
			start := time.Now()
			admission, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("fast Fresh AdmitStartup iter %d: %v", i, err)
			}
			if admission.Report.Observed.History["migrations"] != "not-inspected" {
				_ = admission.Close()
				t.Fatalf("Fresh fast path scanned legacy history: %v", admission.Report.Observed.History)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close fast Fresh admission iter %d: %v", i, err)
			}
			fastDurations = append(fastDurations, elapsed)
		}
		fastFullCalls := counters.fullInspect
		fastHitCalls := counters.fastPath

		// Apples-to-apples baseline: lock + full InspectLegacySource + Fresh record
		// load + sealed connection check.
		counters.fullInspect = 0
		counters.fastPath = 0
		for i := range iterations {
			start := time.Now()
			lock, err := processlock.AcquireExisting(paths.Database)
			if err != nil {
				t.Fatalf("baseline Fresh lock iter %d: %v", i, err)
			}
			report, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true, FreshAdmission: true}, lock, false, true)
			if err != nil || report.SourceKind != SourceKindNativeV2 {
				_ = lock.Close()
				t.Fatalf("baseline Fresh inspect iter %d: kind=%q err=%v", i, report.SourceKind, err)
			}
			rawKey, keyErr := security.LoadExistingDataKey("", paths.DataKey)
			if keyErr != nil {
				_ = lock.Close()
				t.Fatalf("baseline Fresh data.key iter %d: %v", i, keyErr)
			}
			protector, protErr := security.NewProtector(rawKey)
			if protErr != nil {
				_ = lock.Close()
				t.Fatalf("baseline Fresh protector iter %d: %v", i, protErr)
			}
			db, openErr := sql.Open("sqlite", admissionDataSourceName(paths.Database, false))
			if openErr != nil {
				_ = lock.Close()
				t.Fatalf("baseline Fresh open iter %d: %v", i, openErr)
			}
			record, loadErr := freshstore.New(db).Load(ctx)
			_ = db.Close()
			if loadErr != nil || record.Connection == nil {
				_ = lock.Close()
				t.Fatalf("baseline Fresh load iter %d: err=%v", i, loadErr)
			}
			if _, err := protector.UnprotectString(record.Connection.ManagementKey); err != nil {
				_ = lock.Close()
				t.Fatalf("baseline Fresh unseal iter %d: %v", i, err)
			}
			elapsed := time.Since(start)
			_ = lock.Close()
			baselineDurations = append(baselineDurations, elapsed)
		}
		baselineFullCalls := counters.fullInspect
		baselineFastHits := counters.fastPath

		fastMedian := medianDuration(fastDurations)
		baselineMedian := medianDuration(baselineDurations)
		t.Logf("fresh-completed WAL: fast_median=%v (full_inspect=%d, fast_hits=%d) vs baseline_median=%v (full_inspect=%d)",
			fastMedian, fastFullCalls, fastHitCalls, baselineMedian, baselineFullCalls)

		if fastFullCalls != 0 || fastHitCalls != iterations || baselineFullCalls != iterations || baselineFastHits != 0 {
			t.Fatalf("unexpected Fresh call counts: fast_full=%d fast_hits=%d baseline_full=%d baseline_fast=%d", fastFullCalls, fastHitCalls, baselineFullCalls, baselineFastHits)
		}
	})

	t.Run("unlocked-cold-native-v2-single-pass-vs-two-pass-inspect", func(t *testing.T) {
		paths := legacyPreflightMigratedV2Store(t)
		seedLargeHistoryAndWAL(t, paths.Database, 0) // cold, 2010 history rows

		// Warmup once.
		if warm, err := AdmitStartup(ctx, paths, Options{}); err != nil {
			t.Fatalf("warmup unlocked AdmitStartup: %v", err)
		} else if err := warm.Close(); err != nil {
			t.Fatalf("close warmup unlocked admission: %v", err)
		}

		singleDurations := make([]time.Duration, 0, iterations)
		twoPassDurations := make([]time.Duration, 0, iterations)
		counters := installAdmissionCounters(t)

		for i := range iterations {
			_ = os.Remove(paths.Database + ".manager.lock")
			start := time.Now()
			admission, err := AdmitStartup(ctx, paths, Options{})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("single-pass unlocked AdmitStartup iter %d: %v", i, err)
			}
			if err := admission.Close(); err != nil {
				t.Fatalf("close single-pass admission iter %d: %v", i, err)
			}
			singleDurations = append(singleDurations, elapsed)
		}
		singleFullCalls := counters.fullInspect
		singleVerifyCalls := counters.unlockedVerify

		counters.fullInspect = 0
		counters.fastPath = 0
		for i := range iterations {
			_ = os.Remove(paths.Database + ".manager.lock")
			start := time.Now()
			before, err := inspectWithInPlaceWAL(ctx, paths, Options{SourceStopped: true}, nil, false, false)
			if err != nil {
				t.Fatalf("two-pass before iter %d: %v", i, err)
			}
			lock, err := acquireStartupLock(paths.Database, false)
			if err != nil {
				t.Fatalf("two-pass lock iter %d: %v", i, err)
			}
			after, err := inspect(ctx, paths, Options{SourceStopped: true}, lock, false)
			elapsed := time.Since(start)
			_ = lock.Close()
			if err != nil || !sqlite.SameInspectionSource(before.Observed, after.Observed) {
				t.Fatalf("two-pass after iter %d: err=%v", i, err)
			}
			twoPassDurations = append(twoPassDurations, elapsed)
		}
		twoPassFullCalls := counters.fullInspect
		twoPassFastHits := counters.fastPath

		singleMedian := medianDuration(singleDurations)
		twoPassMedian := medianDuration(twoPassDurations)
		t.Logf("unlocked cold native-v2: single_pass_median=%v (full_inspect=%d, verify=%d) vs two_pass_median=%v (full_inspect=%d)",
			singleMedian, singleFullCalls, singleVerifyCalls, twoPassMedian, twoPassFullCalls)

		if singleFullCalls != iterations || singleVerifyCalls != iterations || twoPassFullCalls != iterations*2 || twoPassFastHits != 0 {
			t.Fatalf("unexpected call counts: single_full=%d single_verify=%d two_pass_full=%d two_pass_fast=%d", singleFullCalls, singleVerifyCalls, twoPassFullCalls, twoPassFastHits)
		}
	})
}

func TestAdmitStartupWALWitnessSingleScanAndDeferredBackfill(t *testing.T) {
	ctx := context.Background()

	t.Run("single-wal-scan-across-completed-and-unfinished-owned-stores", func(t *testing.T) {
		t.Run("upgrade-completed-wal", func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, false)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
				Args:  []string{"wal_witness_probe", "upgrade-complete"},
			})
			legacyPreflightCreateLock(t, paths.Database)
			blockAdmissionTempStaging(t, filepath.Dir(paths.Database))
			counters := installAdmissionCounters(t)
			var walScans atomic.Int64
			restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
			defer restore()

			adm, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey},
			})
			if err != nil {
				t.Fatalf("AdmitStartup upgrade-completed WAL: %v", err)
			}
			if walScans.Load() != 1 || counters.fullInspect != 0 || counters.fastPath != 1 {
				_ = adm.Close()
				t.Fatalf("walScans=%d counters=%+v, want walScans=1 full=0 fast=1", walScans.Load(), counters)
			}
			if adm.ValidatedWALWitness() == nil || !adm.ValidatedWALWitness().MatchesPaths(paths.Database) {
				_ = adm.Close()
				t.Fatal("completed Upgrade WAL admission did not expose matching ValidatedWALWitness")
			}
			if adm.Report.Observed.ValidatedWALWitness() != nil {
				_ = adm.Close()
				t.Fatal("Admission.Report.Observed leaked ValidatedWALWitness outside Admission lifecycle")
			}
			if err := adm.Close(); err != nil {
				t.Fatalf("close admission: %v", err)
			}
			if adm.ValidatedWALWitness() != nil || adm.Report.Observed.ValidatedWALWitness() != nil {
				t.Fatal("Admission retained ValidatedWALWitness after Close()")
			}
		})

		t.Run("upgrade-unfinished-wal-avoids-second-wal-scan", func(t *testing.T) {
			paths := legacyPreflightCompletedUpgradedStore(t, false)
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`update upgrade_operations set stage = ? where id = 1`, string(model.UpgradeStageReconcile)); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
				Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
				Args:  []string{"wal_witness_probe", "upgrade-unfinished"},
			})
			legacyPreflightCreateLock(t, paths.Database)
			blockAdmissionTempStaging(t, filepath.Dir(paths.Database))
			counters := installAdmissionCounters(t)
			var walScans atomic.Int64
			restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
			defer restore()

			adm, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey},
			})
			if err != nil {
				t.Fatalf("AdmitStartup upgrade-unfinished WAL: %v", err)
			}
			defer adm.Close()
			if adm.Surface() != SurfaceUpgradeOnly || adm.UpgradeStage != UpgradeStageInProgress {
				t.Fatalf("stage=%q surface=%q, want in_progress/upgrade-only", adm.UpgradeStage, adm.Surface())
			}
			if walScans.Load() != 1 || counters.fullInspect != 1 || counters.fastPath != 0 {
				t.Fatalf("walScans=%d counters=%+v, want walScans=1 full=1 fast=0", walScans.Load(), counters)
			}
		})

		t.Run("fresh-completed-wal-exposes-reusable-witness", func(t *testing.T) {
			paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
				strategy:        bootstrap.ConnectExternal,
				productComplete: true,
				claimClosed:     true,
				withWAL:         true,
			})
			blockAdmissionTempStaging(t, filepath.Dir(paths.Database))
			counters := installAdmissionCounters(t)
			var walScans atomic.Int64
			restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
			defer restore()

			adm, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
			if err != nil {
				t.Fatalf("AdmitStartup fresh-completed WAL: %v", err)
			}
			defer adm.Close()
			if walScans.Load() != 1 || counters.fullInspect != 0 || counters.fastPath != 1 {
				t.Fatalf("walScans=%d counters=%+v, want walScans=1 full=0 fast=1", walScans.Load(), counters)
			}
			if adm.ValidatedWALWitness() == nil || !adm.ValidatedWALWitness().MatchesPaths(paths.Database) {
				t.Fatal("completed Fresh WAL admission did not expose matching ValidatedWALWitness")
			}
		})

		t.Run("fresh-unfinished-wal-fallback-reuses-witness", func(t *testing.T) {
			paths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
				strategy:        bootstrap.ConnectExternal,
				productComplete: false,
				claimClosed:     true,
				withWAL:         true,
			})
			blockAdmissionTempStaging(t, filepath.Dir(paths.Database))
			counters := installAdmissionCounters(t)
			var walScans atomic.Int64
			restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
			defer restore()

			adm, err := AdmitStartup(ctx, paths, Options{FreshAdmission: true})
			if err != nil {
				t.Fatalf("AdmitStartup fresh-unfinished WAL: %v", err)
			}
			defer adm.Close()
			if walScans.Load() != 1 || counters.fullInspect != 1 || counters.fastPath != 0 {
				t.Fatalf("walScans=%d counters=%+v, want walScans=1 full=1 fast=0", walScans.Load(), counters)
			}
			if adm.ValidatedWALWitness() == nil || !adm.ValidatedWALWitness().MatchesPaths(paths.Database) {
				t.Fatal("unfinished Fresh WAL admission did not expose matching ValidatedWALWitness")
			}
		})
	})

	t.Run("deferred-historical-backfill-fast-path-and-negative-boundaries", func(t *testing.T) {
		const validCutoff int64 = 1773360000000
		const deferredRec = `{"historyMode":"deferred","deferredHistoryBeforeMs":1773360000000,"domains":[{"domain":"retained","applicable":true},{"domain":"pricing","applicable":false,"reason":"deferred_backfill"},{"domain":"coverage","applicable":true},{"domain":"history","applicable":false,"reason":"deferred_backfill"}]}`
		const fullRec = `{"historyMode":"full","domains":[{"domain":"retained","applicable":true},{"domain":"pricing","applicable":true}]}`

		configureDeferredStore := func(t *testing.T, managed bool, reconciliation string, seedBackfill bool, status model.UpgradeBackfillStatus, cutoff int64) sqlite.InspectionPaths {
			t.Helper()
			paths := legacyPreflightCompletedUpgradedStore(t, managed)
			db, err := sql.Open("sqlite", paths.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`update upgrade_operations set reconciliation = ? where id = 1`, reconciliation); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if seedBackfill {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					_ = db.Close()
					t.Fatal(err)
				}
				err = upgradebackfill.New(db).InitTx(ctx, tx, model.UpgradeHistoricalBackfill{
					Status:               model.UpgradeBackfillStatusPending,
					SourcePath:           "/legacy/usage.sqlite",
					SourceDBSHA256:       strings.Repeat("a", 64),
					SourceFingerprint:    strings.Repeat("b", 64),
					HotWindowMS:          7 * admissionUTCDayMilliseconds,
					HotCutoffTimestampMS: cutoff,
					SourceMinEventID:     1,
					SourceMaxEventID:     10,
					TotalSourceEvents:    10,
					HotCopiedEvents:      5,
					UpdatedAtMS:          1_000,
				})
				if err != nil {
					_ = tx.Rollback()
					_ = db.Close()
					t.Fatal(err)
				}
				if status != model.UpgradeBackfillStatusPending {
					if _, err := tx.Exec(`update upgrade_historical_backfill set status = ? where id = 1`, string(status)); err != nil {
						_ = tx.Rollback()
						_ = db.Close()
						t.Fatal(err)
					}
				}
				if err := tx.Commit(); err != nil {
					_ = db.Close()
					t.Fatal(err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			legacyPreflightCheckpointToMain(t, paths.Database)
			return paths
		}

		for _, tc := range []struct {
			name    string
			managed bool
			withWAL bool
			status  model.UpgradeBackfillStatus
		}{
			{name: "external-cold-pending", managed: false, withWAL: false, status: model.UpgradeBackfillStatusPending},
			{name: "external-wal-running", managed: false, withWAL: true, status: model.UpgradeBackfillStatusRunning},
			{name: "managed-wal-paused", managed: true, withWAL: true, status: model.UpgradeBackfillStatusPaused},
			{name: "managed-wal-completed", managed: true, withWAL: true, status: model.UpgradeBackfillStatusCompleted},
			{name: "external-wal-failed", managed: false, withWAL: true, status: model.UpgradeBackfillStatusFailed},
		} {
			t.Run("positive/"+tc.name, func(t *testing.T) {
				paths := configureDeferredStore(t, tc.managed, deferredRec, true, tc.status, validCutoff)
				if tc.withWAL {
					legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
						Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
						Args:  []string{"deferred_wal_probe", string(tc.status)},
					})
				}
				legacyPreflightCreateLock(t, paths.Database)
				dir := filepath.Dir(paths.Database)
				dbBefore := legacyPreflightFileDigest(t, paths.Database)
				var walBefore [32]byte
				if tc.withWAL {
					walBefore = legacyPreflightFileDigest(t, paths.Database+"-wal")
					blockAdmissionTempStaging(t, dir)
				}
				counters := installAdmissionCounters(t)
				var walScans atomic.Int64
				restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
				defer restore()
				adm, err := AdmitStartup(ctx, paths, Options{
					UpgradeAdmission: DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey},
				})
				if err != nil {
					t.Fatalf("AdmitStartup deferred %s: %v", tc.name, err)
				}
				defer adm.Close()
				if counters.fullInspect != 0 || counters.fastPath != 1 || counters.fastKinds[0] != "upgrade-completed" {
					t.Fatalf("deferred %s unexpected counters: %+v", tc.name, counters)
				}
				if adm.UpgradeStage != UpgradeStageComplete || adm.Surface() != SurfaceFull {
					t.Fatalf("stage=%q surface=%q", adm.UpgradeStage, adm.Surface())
				}
				if adm.Report.Observed.History["migrations"] != "not-inspected" {
					t.Fatalf("deferred fast path scanned legacy history: %v", adm.Report.Observed.History)
				}
				if tc.withWAL {
					if walScans.Load() != 1 {
						t.Fatalf("walScans = %d, want 1", walScans.Load())
					}
					legacyPreflightAssertFileDigests(t, paths.Database, dbBefore, walBefore)
					legacyPreflightAssertNoTempStaging(t, dir)
				} else if walScans.Load() != 0 {
					t.Fatalf("cold walScans = %d, want 0", walScans.Load())
				}
			})
		}

		for _, tc := range []struct {
			name           string
			reconciliation string
			seedBackfill   bool
			status         model.UpgradeBackfillStatus
			cutoff         int64
		}{
			{name: "deferred-missing-backfill-row", reconciliation: deferredRec, seedBackfill: false},
			{name: "deferred-cutoff-mismatch", reconciliation: deferredRec, seedBackfill: true, status: model.UpgradeBackfillStatusPending, cutoff: validCutoff - admissionUTCDayMilliseconds},
			{name: "deferred-cutoff-non-midnight", reconciliation: `{"historyMode":"deferred","deferredHistoryBeforeMs":1773360000001,"domains":[{"domain":"retained","applicable":true},{"domain":"pricing","applicable":false,"reason":"deferred_backfill"},{"domain":"coverage","applicable":true},{"domain":"history","applicable":false,"reason":"deferred_backfill"}]}`, seedBackfill: true, status: model.UpgradeBackfillStatusPending, cutoff: validCutoff + 1},
			{name: "full-with-stray-backfill-row", reconciliation: fullRec, seedBackfill: true, status: model.UpgradeBackfillStatusPending, cutoff: validCutoff},
		} {
			t.Run("negative/"+tc.name, func(t *testing.T) {
				paths := configureDeferredStore(t, false, tc.reconciliation, tc.seedBackfill, tc.status, tc.cutoff)
				legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
					Query: `insert or replace into settings (key, value, updated_at_ms) values (?, ?, 2)`,
					Args:  []string{"deferred_neg_probe", tc.name},
				})
				legacyPreflightCreateLock(t, paths.Database)
				counters := installAdmissionCounters(t)

				adm, err := AdmitStartup(ctx, paths, Options{
					UpgradeAdmission: DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey},
				})
				if err == nil {
					if adm != nil {
						_ = adm.Close()
					}
					t.Fatalf("%s was unexpectedly admitted", tc.name)
				}
				if counters.fastPath != 0 {
					t.Fatalf("%s unexpectedly entered fast path: %+v", tc.name, counters)
				}
			})
		}

		t.Run("negative/backfill-row-mutated-in-wal-between-phases-refused", func(t *testing.T) {
			paths := configureDeferredStore(t, false, deferredRec, true, model.UpgradeBackfillStatusRunning, validCutoff)
			legacyPreflightCreateLock(t, paths.Database)
			counters := installAdmissionCounters(t)
			prevBeforeFast := beforeInitializedV2Admission
			beforeInitializedV2Admission = func() {
				legacyPreflightAppendWAL(t, paths.Database, legacyPreflightWALStatement{
					Query: `delete from upgrade_historical_backfill where id = 1`,
				})
			}
			t.Cleanup(func() { beforeInitializedV2Admission = prevBeforeFast })

			adm, err := AdmitStartup(ctx, paths, Options{
				UpgradeAdmission: DatabaseUpgradeAdmission{DatabasePath: paths.Database, DataKeyPath: paths.DataKey},
			})
			if err == nil {
				if adm != nil {
					_ = adm.Close()
				}
				t.Fatal("backfill row deletion between upgrade verification and initialized inspection was admitted")
			}
			if !strings.Contains(err.Error(), "Manager source changed after Upgrade operation verification") {
				t.Fatalf("unexpected error = %v", err)
			}
			if counters.fastPath != 0 {
				t.Fatalf("expected 0 fast-path admissions on version drift, got %+v", counters)
			}
		})
	})

	t.Run("retained-finalized-fresh-receipt-beside-1x-legacy-wal-never-mints-witness-or-creates-shm", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			freshMode     bool
			withUpgradeDB bool
		}{
			{name: "fresh-mode", freshMode: true, withUpgradeDB: false},
			{name: "non-fresh-mode", freshMode: false, withUpgradeDB: false},
			{name: "non-fresh-with-upgrade-admission", freshMode: false, withUpgradeDB: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// Create a directory holding a valid finalized Fresh receipt on .manager.lock.
				freshPaths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
					strategy:        bootstrap.ConnectExternal,
					productComplete: true,
					claimClosed:     true,
					withWAL:         false,
				})
				// Replace usage.sqlite + usage.sqlite-wal with a stopped-host 1.x Legacy DB + non-empty WAL.
				legacyPaths := legacyPreflightV1Store(t)
				legacyPreflightAppendWAL(t, legacyPaths.Database, legacyPreflightWALStatement{
					Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
					Args:  []string{"legacy_wal_marker", "present"},
				})
				legacyDBBytes, err := os.ReadFile(legacyPaths.Database)
				if err != nil {
					t.Fatal(err)
				}
				legacyWALBytes, err := os.ReadFile(legacyPaths.Database + "-wal")
				if err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(freshPaths.Database + "-shm")
				_ = os.Remove(freshPaths.Database + "-wal")
				if err := os.WriteFile(freshPaths.Database, legacyDBBytes, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(freshPaths.Database+"-wal", legacyWALBytes, 0o600); err != nil {
					t.Fatal(err)
				}
				root := filepath.Dir(freshPaths.Database)
				treeBefore := legacyPreflightDirectorySnapshot(t, root)
				counters := installAdmissionCounters(t)

				opts := Options{FreshAdmission: tc.freshMode}
				if tc.withUpgradeDB {
					opts.UpgradeAdmission = DatabaseUpgradeAdmission{
						DatabasePath: freshPaths.Database,
						DataKeyPath:  freshPaths.DataKey,
					}
				}
				adm, err := AdmitStartup(ctx, freshPaths, opts)
				if err == nil {
					if adm != nil {
						_ = adm.Close()
					}
					t.Fatalf("1.x Legacy DB+WAL beside retained finalized Fresh receipt (%s) was unexpectedly admitted", tc.name)
				}
				if counters.fastPath != 0 {
					t.Fatalf("1.x Legacy DB+WAL beside retained Fresh receipt entered fast path: %+v", counters)
				}
				if _, shmErr := os.Lstat(freshPaths.Database + "-shm"); !os.IsNotExist(shmErr) {
					t.Fatalf("1.x Legacy DB+WAL beside retained Fresh receipt created/touched -shm: err=%v", shmErr)
				}
				treeAfter := legacyPreflightDirectorySnapshot(t, root)
				if !reflect.DeepEqual(treeBefore, treeAfter) {
					t.Fatalf("1.x Legacy DB+WAL beside retained Fresh receipt mutated source tree:\nbefore=%v\nafter=%v", treeBefore, treeAfter)
				}
			})
		}
	})

	snapshotSwappedTreeWhileLockHeld := func(t *testing.T, root, lockPath string, beforeTree map[string]legacyPreflightTreeEntry) (map[string]legacyPreflightTreeEntry, error) {
		t.Helper()
		cleanLock := filepath.Clean(lockPath)
		snapshot := map[string]legacyPreflightTreeEntry{}
		err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			entry := legacyPreflightTreeEntry{Mode: info.Mode().String(), Size: info.Size()}
			if info.Mode().IsRegular() {
				if filepath.Clean(path) == cleanLock {
					prev, ok := beforeTree[relative]
					if !ok {
						return fmt.Errorf("held lock file %s missing from pre-admission snapshot", relative)
					}
					if entry.Mode != prev.Mode || entry.Size != prev.Size {
						return fmt.Errorf("held lock file %s metadata changed during swap: before=%+v after=%+v", relative, prev, entry)
					}
					entry.Digest = prev.Digest
				} else {
					data, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					entry.Digest = sha256.Sum256(data)
				}
			}
			snapshot[relative] = entry
			return nil
		})
		return snapshot, err
	}

	t.Run("fresh-provenance-db-wal-swapped-to-1x-before-inspect-refused-without-shm", func(t *testing.T) {
		freshPaths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
			withWAL:         true,
		})
		legacyPaths := legacyPreflightV1Store(t)
		legacyPreflightAppendWAL(t, legacyPaths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"legacy_mid_swap_marker", "present"},
		})
		legacyDBBytes, err := os.ReadFile(legacyPaths.Database)
		if err != nil {
			t.Fatal(err)
		}
		legacyWALBytes, err := os.ReadFile(legacyPaths.Database + "-wal")
		if err != nil {
			t.Fatal(err)
		}

		root := filepath.Dir(freshPaths.Database)
		beforeTree := legacyPreflightDirectorySnapshot(t, root)
		var swappedTree map[string]legacyPreflightTreeEntry
		var swapErr error
		var walScans atomic.Int64
		restoreObserver := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restoreObserver()
		counters := installAdmissionCounters(t)
		prevBefore := beforeInitializedV2Admission
		beforeInitializedV2Admission = func() {
			_ = os.Remove(freshPaths.Database + "-shm")
			if err := os.WriteFile(freshPaths.Database, legacyDBBytes, 0o600); err != nil {
				swapErr = err
				return
			}
			if err := os.WriteFile(freshPaths.Database+"-wal", legacyWALBytes, 0o600); err != nil {
				swapErr = err
				return
			}
			swappedTree, swapErr = snapshotSwappedTreeWhileLockHeld(t, root, freshPaths.Database+".manager.lock", beforeTree)
		}
		t.Cleanup(func() { beforeInitializedV2Admission = prevBefore })

		adm, err := AdmitStartup(ctx, freshPaths, Options{FreshAdmission: true})
		if swapErr != nil {
			if adm != nil {
				_ = adm.Close()
			}
			t.Fatalf("inject mid-admission 1.x swap: %v", swapErr)
		}
		if err == nil {
			if adm != nil {
				_ = adm.Close()
			}
			t.Fatal("mid-admission 1.x swap after Fresh provenance probe was unexpectedly admitted")
		}
		if !strings.Contains(err.Error(), "Manager source changed after Fresh ownership verification") {
			t.Fatalf("unexpected error = %v", err)
		}
		if counters.fastPath != 0 || walScans.Load() != 0 {
			t.Fatalf("mid-admission 1.x swap ran fastPath=%d walScans=%d, want 0/0", counters.fastPath, walScans.Load())
		}
		if _, shmErr := os.Lstat(freshPaths.Database + "-shm"); !os.IsNotExist(shmErr) {
			t.Fatalf("mid-admission 1.x swap created -shm on replacement 1.x volume: err=%v", shmErr)
		}
		afterTree := legacyPreflightDirectorySnapshot(t, root)
		if !reflect.DeepEqual(swappedTree, afterTree) {
			t.Fatalf("mid-admission 1.x swap mutated replacement 1.x tree:\nbefore=%v\nafter=%v", swappedTree, afterTree)
		}
	})

	t.Run("fresh-provenance-db-wal-swapped-to-1x-inside-probe-falls-back-without-shm", func(t *testing.T) {
		freshPaths, _ := completedFreshFixture(t, completedFreshFixtureOptions{
			strategy:        bootstrap.ConnectExternal,
			productComplete: true,
			claimClosed:     true,
			withWAL:         true,
		})
		legacyPaths := legacyPreflightV1Store(t)
		legacyPreflightAppendWAL(t, legacyPaths.Database, legacyPreflightWALStatement{
			Query: `insert into settings (key, value, updated_at_ms) values (?, ?, 1)`,
			Args:  []string{"legacy_in_probe_swap_marker", "present"},
		})
		legacyDBBytes, err := os.ReadFile(legacyPaths.Database)
		if err != nil {
			t.Fatal(err)
		}
		legacyWALBytes, err := os.ReadFile(legacyPaths.Database + "-wal")
		if err != nil {
			t.Fatal(err)
		}

		root := filepath.Dir(freshPaths.Database)
		beforeTree := legacyPreflightDirectorySnapshot(t, root)
		var swappedTree map[string]legacyPreflightTreeEntry
		var swapErr error
		counters := installAdmissionCounters(t)
		prevProbe := afterFreshProvenanceProbe
		afterFreshProvenanceProbe = func() {
			_ = os.Remove(freshPaths.Database + "-shm")
			if err := os.WriteFile(freshPaths.Database, legacyDBBytes, 0o600); err != nil {
				swapErr = err
				return
			}
			if err := os.WriteFile(freshPaths.Database+"-wal", legacyWALBytes, 0o600); err != nil {
				swapErr = err
				return
			}
			swappedTree, swapErr = snapshotSwappedTreeWhileLockHeld(t, root, freshPaths.Database+".manager.lock", beforeTree)
		}
		t.Cleanup(func() { afterFreshProvenanceProbe = prevProbe })

		adm, err := AdmitStartup(ctx, freshPaths, Options{FreshAdmission: true})
		if swapErr != nil {
			if adm != nil {
				_ = adm.Close()
			}
			t.Fatalf("inject mid-probe 1.x swap: %v", swapErr)
		}
		if err == nil {
			if adm != nil {
				_ = adm.Close()
			}
			t.Fatal("mid-probe 1.x swap inside hasDurableFreshOwnershipProvenance was unexpectedly admitted")
		}
		if counters.fastPath != 0 {
			t.Fatalf("mid-probe 1.x swap entered fast path: %+v", counters)
		}
		if _, shmErr := os.Lstat(freshPaths.Database + "-shm"); !os.IsNotExist(shmErr) {
			t.Fatalf("mid-probe 1.x swap created -shm on replacement 1.x volume: err=%v", shmErr)
		}
		afterTree := legacyPreflightDirectorySnapshot(t, root)
		if !reflect.DeepEqual(swappedTree, afterTree) {
			t.Fatalf("mid-probe 1.x swap mutated replacement 1.x tree:\nbefore=%v\nafter=%v", swappedTree, afterTree)
		}
	})
}
