package cpaexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	testManagedKeyA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testManagedKeyB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	testManagedURL  = "http://127.0.0.1:8317"
	testExternalURL = "http://127.0.0.1:18317"
)

type testFixture struct {
	dataDir     string
	dbPath      string
	dataKeyPath string
	dataKeyRaw  string
	protector   *security.Protector
}

func newTestFixture(t *testing.T, writeDataKeyFile bool) testFixture {
	t.Helper()
	clearExportEnv(t)

	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "usage.sqlite")
	dataKeyPath := filepath.Join(dataDir, "data.key")

	rawKeyBytes := bytes.Repeat([]byte{0x42}, 32)
	rawKeyText := base64.StdEncoding.EncodeToString(rawKeyBytes)
	if writeDataKeyFile {
		if err := os.WriteFile(dataKeyPath, []byte(rawKeyText+"\n"), 0o600); err != nil {
			t.Fatalf("write data.key: %v", err)
		}
	}

	protector, err := security.NewProtector(rawKeyBytes)
	if err != nil {
		t.Fatalf("new protector: %v", err)
	}

	// Create schema and close cleanly so WAL is checkpointed by default.
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := sqliterepo.Migrate(db); err != nil {
		_ = db.Close()
		t.Fatalf("migrate sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite: %v", err)
	}

	// Create normal Manager lock marker (as a real stopped v2 server leaves behind).
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		t.Fatalf("create lock marker: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("release lock marker: %v", err)
	}

	return testFixture{
		dataDir:     dataDir,
		dbPath:      dbPath,
		dataKeyPath: dataKeyPath,
		dataKeyRaw:  rawKeyText,
		protector:   protector,
	}
}

func clearExportEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"CPAMP_CONFIG",
		"CPAMP_DATA_KEY",
		"CPAMP_DATA_KEY_FILE",
		"CPAMP_DATA_KEY_PATH",
		"CPA_MANAGER_DATA_KEY",
		"CPA_MANAGER_DATA_KEY_FILE",
		"CPA_MANAGER_DATA_KEY_PATH",
		"USAGE_DATA_DIR",
		"USAGE_DB_PATH",
	} {
		t.Setenv(key, "")
	}
}

func seedFreshManagedDB(t *testing.T, f testFixture, strategy bootstrap.CPAStrategy, stage string, baseURL string, plainKey string, overrideEnvelope string, overrideDestIdentity string) string {
	t.Helper()
	ctx := context.Background()

	db, err := sqliterepo.Open(f.dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	envelope := overrideEnvelope
	if envelope == "" && plainKey != "" {
		envelope, err = f.protector.ProtectString(plainKey)
		if err != nil {
			t.Fatalf("protect key: %v", err)
		}
	}

	destIdentity := overrideDestIdentity
	if destIdentity == "" {
		switch strategy {
		case bootstrap.NewManaged:
			destIdentity = freshstrategy.ManagedDestinationIdentity(baseURL)
		case bootstrap.AdoptExisting:
			destIdentity = freshstrategy.AdoptedDestinationIdentity(baseURL)
		}
	}

	artifactDigest := "sha256:" + strings.Repeat("a", 64)
	opID := bootstrap.OperationID("fresh-op-1")
	op := bootstrap.FreshOperation{
		Version: bootstrap.FreshContractVersion,
		Identity: bootstrap.FreshIdentity{
			AdmissionID:    "adm-1",
			InstallationID: "inst-1",
			Generation:     "gen-1",
			DatabasePath:   f.dbPath,
			OperationID:    opID,
		},
		Revision:         2,
		AdminInitialized: true,
		ProductComplete:  true,
		GatewayPending:   true,
		Routing: bootstrap.FreshRoutingCheckpoint{
			OperationID:        opID,
			Revision:           1,
			Target:             "/cpamp-admin",
			InferenceTarget:    "/cpamp-api",
			Stage:              bootstrap.PrefixCommitted,
			Committed:          true,
			InferenceCommitted: true,
		},
		Strategy: bootstrap.FreshStrategyCheckpoint{
			Strategy:                      strategy,
			TargetIdentity:                "managed-runtime-1",
			TargetArtifactID:              artifactDigest,
			TargetGeneration:              1,
			Stage:                         stage,
			DestinationConnectionIdentity: destIdentity,
		},
	}
	if strategy == bootstrap.AdoptExisting {
		op.Strategy.SourceIdentity = "external:sha256:" + strings.Repeat("1", 64)
		op.Strategy.SourceClass = bootstrap.AdoptNetworkExisting
		op.Strategy.DestinationAttempt = 0
		decisions, decErr := freshstrategy.QualifiedUpgradeAdoptionDecisions()
		if decErr != nil {
			t.Fatalf("qualified adoption decisions: %v", decErr)
		}
		resources := make([]bootstrap.ResourceRef, 0, len(decisions))
		for _, d := range decisions {
			resources = append(resources, d.ResourceRef)
		}
		op.Strategy.AdoptionResources = resources
		op.Strategy.AdoptionDecisions = decisions
	}
	if strategy == bootstrap.ConnectExternal {
		op.Strategy.TargetIdentity = "external:sha256:" + strings.Repeat("4", 64)
		op.Strategy.TargetArtifactID = ""
		op.Strategy.TargetGeneration = 1
		op.Strategy.DestinationConnectionIdentity = ""
		op.Routing.InferenceTarget = ""
		op.Routing.InferenceCommitted = false
	}
	if stage != "committed" {
		op.ProductComplete = false
		op.Routing = bootstrap.FreshRoutingCheckpoint{}
	}

	adminCred, err := security.NewAdminCredential("cpamp_test_admin_key_0123456789abcdef", "fresh_setup")
	if err != nil {
		t.Fatalf("new admin credential: %v", err)
	}
	opJSON, err := json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal fresh op: %v", err)
	}
	authJSON, err := json.Marshal(freshstore.Authority{ClaimClosed: true})
	if err != nil {
		t.Fatalf("marshal fresh authority: %v", err)
	}
	adminJSON, err := json.Marshal(adminCred)
	if err != nil {
		t.Fatalf("marshal admin cred: %v", err)
	}

	nowMS := time.Now().UnixMilli()
	rows := [][2]string{
		{freshstore.OperationKey, string(opJSON)},
		{freshstore.AuthorityKey, string(authJSON)},
		{"admin_credential_v1", string(adminJSON)},
	}
	if strategy == bootstrap.AdoptExisting {
		adoptEnv, encErr := f.protector.ProtectString(`{"source":"adopted"}`)
		if encErr != nil {
			t.Fatalf("protect adoption ciphertext: %v", encErr)
		}
		adoptJSON, mErr := json.Marshal(adoptEnv)
		if mErr != nil {
			t.Fatalf("marshal adoption ciphertext: %v", mErr)
		}
		rows = append(rows, [2]string{"fresh_adoption_v1", string(adoptJSON)})
	}
	if stage == "committed" {
		mgrJSON, mErr := json.Marshal(model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    baseURL,
				ManagementKey: envelope,
			},
		})
		if mErr != nil {
			t.Fatalf("marshal manager_config_v1: %v", mErr)
		}
		rows = append(rows, [2]string{"manager_config_v1", string(mgrJSON)})
	}
	for _, row := range rows {
		if _, err := db.ExecContext(ctx, `insert or replace into settings (key, value, updated_at_ms) values (?, ?, ?)`, row[0], row[1], nowMS); err != nil {
			t.Fatalf("write setting %s: %v", row[0], err)
		}
	}
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint wal: %v", err)
	}
	return envelope
}

type upgradeSeedOpts struct {
	stage                model.UpgradeStage
	targetMode           string
	baseURL              string
	destKey              string
	mgrKey               string
	mgrURL               string
	alsoWriteLegacyDest  bool
	legacyDestKey        string
	legacyDestURL        string
	writeExternalBinding bool
	writeLeftoverSetup   bool
}
func seedUpgradeManagedDB(t *testing.T, f testFixture, opts upgradeSeedOpts) (string, string) {
	t.Helper()
	ctx := context.Background()

	if opts.stage == "" {
		opts.stage = model.UpgradeStageComplete
	}
	if opts.targetMode == "" {
		opts.targetMode = model.UpgradeTargetManaged
	}
	if opts.baseURL == "" {
		opts.baseURL = testManagedURL
	}
	if opts.destKey == "" {
		opts.destKey = testManagedKeyA
	}
	if opts.mgrKey == "" {
		opts.mgrKey = opts.destKey
	}
	if opts.mgrURL == "" {
		opts.mgrURL = opts.baseURL
	}

	db, err := sqliterepo.Open(f.dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()


	destEnvelope, err := f.protector.ProtectString(opts.destKey)
	if err != nil {
		t.Fatalf("protect dest key: %v", err)
	}
	mgrEnvelope, err := f.protector.ProtectString(opts.mgrKey)
	if err != nil {
		t.Fatalf("protect mgr key: %v", err)
	}

	sourceIdentity := "external:sha256:" + strings.Repeat("a", 64)
	serverFP := "external:sha256:" + strings.Repeat("b", 64)
	sourceFP := strings.Repeat("c", 64)
	backupSHA := strings.Repeat("d", 64)
	pluginsEnabled := true

	domains := []string{
		model.UpgradeDomainSourceCopy,
		model.UpgradeDomainCPAConfig,
	}
	if opts.targetMode == model.UpgradeTargetExternal {
		domains = []string{
			model.UpgradeDomainSourceCopy,
			model.UpgradeDomainIdentity,
		}
	}

	nowMS := time.Now().UnixMilli()
	ev := model.UpgradeVerification{
		TargetMode:        opts.targetMode,
		SourceFingerprint: sourceFP,
		Domains:           domains,
		ObservedAtMS:      nowMS,
	}
	if opts.targetMode == model.UpgradeTargetExternal {
		ev.BindingIdentity = "external:sha256:" + strings.Repeat("e", 64)
		ev.BindingGeneration = "external:sha256:" + strings.Repeat("e", 64)
		ev.BindingObservedAtMS = nowMS
	}
	evJSON, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal verification evidence: %v", err)
	}
	domainsJSON, err := json.Marshal(domains)
	if err != nil {
		t.Fatalf("marshal domains: %v", err)
	}
	_, err = db.ExecContext(ctx, `
		insert into upgrade_operations (
			id, source_kind, stage, last_forward_stage, source_fingerprint_before, source_fingerprint_after,
			backup_manifest_sha256, domains_done, verification, created_at_ms, updated_at_ms
		) values (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		legacypreflight.SourceKindUpgradedLegacy,
		string(opts.stage),
		string(opts.stage),
		sourceFP,
		sourceFP,
		backupSHA,
		string(domainsJSON),
		string(evJSON),
		nowMS,
		nowMS,
	)
	if err != nil {
		t.Fatalf("insert upgrade_operations: %v", err)
	}

	if opts.writeExternalBinding {
		_, err = db.ExecContext(ctx, `
			insert into upgrade_external_connect (
				id, base_url, identity, generation, server_fingerprint, cpa_version,
				support, client_keys, management_key, observed_at_ms
			) values (1, ?, ?, ?, ?, '8.1.29', 'supported', 1, ?, ?)`,
			testExternalURL,
			"external:sha256:"+strings.Repeat("e", 64),
			"external:sha256:"+strings.Repeat("e", 64),
			serverFP,
			mgrEnvelope,
			nowMS,
		)
		if err != nil {
			t.Fatalf("insert upgrade_external_connect: %v", err)
		}
	}

	artifactID, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
	if err != nil {
		t.Fatalf("qualified upgrade adoption artifact id: %v", err)
	}
	destRec := upgradeDestinationRecord{
		BaseURL:           opts.baseURL,
		URLProved:         true,
		ManagementKey:     destEnvelope,
		ServerFingerprint: serverFP,
		OperationID:       upgradeManagedDestinationOperationID(sourceIdentity, 1),
		Attempt:           1,
		Intent: upgradeDestinationIntent{
			ExpectedRuntimeIdentity:   model.RuntimeIdentity("runtime-id-1"),
			ExpectedRuntimeGeneration: model.RuntimeGeneration(1),
			ExpectedActiveArtifactID:  artifactID,
			SourceIdentity:            sourceIdentity,
			SourceClass:               upgradeManagedDestinationClass,
			APIKeys:                   []string{"sk-client-1"},
			PluginsEnabled:            &pluginsEnabled,
		},
	}
	destJSON, err := json.Marshal(destRec)
	if err != nil {
		t.Fatalf("marshal upgrade destination: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert or replace into settings (key, value, updated_at_ms) values (?, ?, ?)`, upgradeImportDestinationSettingKey, string(destJSON), nowMS); err != nil {
		t.Fatalf("write upgrade destination setting: %v", err)
	}
	if opts.alsoWriteLegacyDest {
		legRec := destRec
		if opts.legacyDestURL != "" {
			legRec.BaseURL = opts.legacyDestURL
		}
		if opts.legacyDestKey != "" {
			legEnv, encErr := f.protector.ProtectString(opts.legacyDestKey)
			if encErr != nil {
				t.Fatalf("protect legacy dest key: %v", encErr)
			}
			legRec.ManagementKey = legEnv
		}
		legJSON, marshalErr := json.Marshal(legRec)
		if marshalErr != nil {
			t.Fatalf("marshal legacy dest: %v", marshalErr)
		}
		if _, err := db.ExecContext(ctx, `insert or replace into settings (key, value, updated_at_ms) values (?, ?, ?)`, upgradeDestinationSettingKey, string(legJSON), nowMS); err != nil {
			t.Fatalf("write legacy dest setting: %v", err)
		}
	}

	mgrCfg := model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    opts.mgrURL,
			ManagementKey: mgrEnvelope,
		},
	}
	mgrJSON, err := json.Marshal(mgrCfg)
	if err != nil {
		t.Fatalf("marshal manager_config_v1: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert or replace into settings (key, value, updated_at_ms) values ('manager_config_v1', ?, ?)`, string(mgrJSON), nowMS); err != nil {
		t.Fatalf("write manager_config_v1: %v", err)
	}

	if opts.writeLeftoverSetup {
		oldEnv, encErr := f.protector.ProtectString("legacy-1x-key-value")
		if encErr != nil {
			t.Fatalf("protect setup key: %v", encErr)
		}
		setupCfg := model.Setup{
			CPAUpstreamURL: "http://127.0.0.1:9999",
			ManagementKey: oldEnv,
		}
		setupJSON, marshalErr := json.Marshal(setupCfg)
		if marshalErr != nil {
			t.Fatalf("marshal setup: %v", marshalErr)
		}
		if _, err := db.ExecContext(ctx, `insert or replace into settings (key, value, updated_at_ms) values ('setup', ?, ?)`, string(setupJSON), nowMS); err != nil {
			t.Fatalf("write setup: %v", err)
		}
	}

	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint wal: %v", err)
	}
	return destEnvelope, mgrEnvelope
}

type dirSnapshot map[string]fileDigest

type fileDigest struct {
	size   int64
	sha256 string
}

func captureDirSnapshot(t *testing.T, dir string) dirSnapshot {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	snap := make(dirSnapshot, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		data, readErr := os.ReadFile(full)
		if readErr != nil {
			t.Fatalf("read %s: %v", full, readErr)
		}
		sum := sha256.Sum256(data)
		snap[entry.Name()] = fileDigest{
			size:   int64(len(data)),
			sha256: hex.EncodeToString(sum[:]),
		}
	}
	return snap
}

func assertDirSnapshotUnchanged(t *testing.T, before, after dirSnapshot) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("data directory file count changed: before=%v after=%v", before, after)
	}
	for name, b := range before {
		a, ok := after[name]
		if !ok {
			t.Fatalf("file %q disappeared from data directory", name)
		}
		if a != b {
			t.Fatalf("file %q modified: before=%+v after=%+v", name, b, a)
		}
	}
}

func TestRunFreshNewManagedOutputAndStdoutReadOnly(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	before := captureDirSnapshot(t, f.dataDir)

	// 1. Export via --output into a brand-new nested private directory.
	exportDir := t.TempDir()
	outPath := filepath.Join(exportDir, "private", "nested", "cpa-management-key.txt")
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), []string{
		"--db-path", f.dbPath,
		"--output", outPath,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run --output failed: %v", err)
	}
	if strings.Contains(stdout.String(), testManagedKeyA) || strings.Contains(stderr.String(), testManagedKeyA) {
		t.Fatalf("plaintext key leaked to stdout/stderr during --output export")
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr for output outside data dir: %q", stderr.String())
	}

	gotBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if string(gotBytes) != testManagedKeyA+"\n" {
		t.Fatalf("exported file content = %q, want %q", string(gotBytes), testManagedKeyA+"\n")
	}
	if runtime.GOOS != "windows" {
		info, statErr := os.Lstat(outPath)
		if statErr != nil {
			t.Fatalf("lstat output: %v", statErr)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("output file mode = %04o, want 0600", info.Mode().Perm())
		}
		parentInfo, pErr := os.Stat(filepath.Dir(outPath))
		if pErr != nil {
			t.Fatalf("stat nested parent: %v", pErr)
		}
		if parentInfo.Mode().Perm() != 0o700 {
			t.Fatalf("created parent dir mode = %04o, want 0700", parentInfo.Mode().Perm())
		}
	}

	// 2. Export via --stdout (pure key only, empty stderr).
	stdout.Reset()
	stderr.Reset()
	err = Run(context.Background(), []string{
		"--db-path", f.dbPath,
		"--stdout",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run --stdout failed: %v", err)
	}
	if stdout.String() != testManagedKeyA+"\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), testManagedKeyA+"\n")
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr on --stdout: %q", stderr.String())
	}

	// Verify data directory files (DB, data.key, lock) are 100% byte-for-byte untouched.
	after := captureDirSnapshot(t, f.dataDir)
	assertDirSnapshotUnchanged(t, before, after)
}

func TestRunOutputInsideDataDirEmitsBackupWarning(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	outPath := filepath.Join(f.dataDir, "exported-key.txt")
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), []string{
		"--db-path", f.dbPath,
		"--output", outPath,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !strings.Contains(stderr.String(), "backup") {
		t.Fatalf("expected backup exposure warning on stderr, got %q", stderr.String())
	}
	if strings.Contains(stderr.String(), testManagedKeyA) || strings.Contains(stdout.String(), testManagedKeyA) {
		t.Fatalf("secret leaked in stdout/stderr")
	}
}

func TestRunFreshAdoptExistingAndRejectSourceIdentityCollision(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.AdoptExisting, "committed", testManagedURL, testManagedKeyB, "", "")

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr); err != nil {
		t.Fatalf("AdoptExisting export failed: %v", err)
	}
	if stdout.String() != testManagedKeyB+"\n" {
		t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyB+"\n")
	}

	// Corrupt DestinationConnectionIdentity so it collides with SourceIdentity.
	fBad := newTestFixture(t, true)
	sameID := "external:sha256:" + strings.Repeat("1", 64)
	seedFreshManagedDB(t, fBad, bootstrap.AdoptExisting, "committed", testManagedURL, testManagedKeyB, "", sameID)
	stdout.Reset()
	stderr.Reset()
	err := Run(context.Background(), []string{"--db-path", fBad.dbPath, "--stdout"}, &stdout, &stderr)
	if err == nil || (!errors.Is(err, freshstore.ErrNotFresh) && !strings.Contains(err.Error(), "equals source identity")) {
		t.Fatalf("expected source identity collision failure, got %v", err)
	}
}

func TestRunUpgradeManagedSuccessAndConsistencyChecks(t *testing.T) {
	t.Run("completed managed upgrade with leftover setup", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			alsoWriteLegacyDest: true,
			writeLeftoverSetup:  true,
		})
		before := captureDirSnapshot(t, f.dataDir)

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("Upgrade Managed export failed: %v", err)
		}
		if stdout.String() != testManagedKeyA+"\n" {
			t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
		}
		assertDirSnapshotUnchanged(t, before, captureDirSnapshot(t, f.dataDir))
	})

	t.Run("rejects upgraded external mode", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			targetMode:           model.UpgradeTargetExternal,
			writeExternalBinding: true,
		})
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "External CPA mode") {
			t.Fatalf("expected External CPA mode rejection, got %v", err)
		}
	})

	t.Run("rejects incomplete upgrade stage", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			stage: model.UpgradeStageCPAImport,
		})
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not complete") {
			t.Fatalf("expected incomplete upgrade rejection, got %v", err)
		}
	})

	t.Run("rejects destination vs manager_config key mismatch", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			destKey: testManagedKeyA,
			mgrKey:  testManagedKeyB,
		})
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "does not match upgrade destination") {
			t.Fatalf("expected key mismatch failure, got %v", err)
		}
		if strings.Contains(err.Error(), testManagedKeyA) || strings.Contains(err.Error(), testManagedKeyB) {
			t.Fatalf("secret leaked in error: %v", err)
		}
	})

	t.Run("rejects destination vs manager_config URL mismatch", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			baseURL: testManagedURL,
			mgrURL:  "http://127.0.0.1:9317",
		})
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "CPA base URL does not match") {
			t.Fatalf("expected URL mismatch failure, got %v", err)
		}
	})

	t.Run("rejects legacy destination mirror disagreement", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{
			alsoWriteLegacyDest: true,
			legacyDestKey:       testManagedKeyB,
		})
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "legacy upgrade destination management key disagrees") {
			t.Fatalf("expected legacy destination mismatch failure, got %v", err)
		}
	})
}

func TestRunReadsUncheckpointedWALWithoutModifyingSourceFiles(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	// Open DB in WAL mode, disable auto-checkpoint, update the key to testManagedKeyB,
	// and hold a read tx while closing writer? Even simpler: PRAGMA wal_autocheckpoint=0,
	// write the new encrypted key, and keep a reader open until after we verify -wal > 0,
	// or open with raw sqlite driver with wal_autocheckpoint=0 and close while a second
	// connection stays open until WAL is populated — wait: when the last connection closes
	// cleanly, SQLite checkpoints WAL! To simulate a real uncheckpointed WAL left on disk
	// (e.g. crash/SIGKILL), copy db+wal before closing the writer!
	writer, err := sql.Open("sqlite", "file:"+filepath.ToSlash(f.dbPath))
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	defer func() { _ = writer.Close() }()
	if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;`); err != nil {
		t.Fatalf("configure wal: %v", err)
	}
	newEnvelope, err := f.protector.ProtectString(testManagedKeyB)
	if err != nil {
		t.Fatalf("protect key B: %v", err)
	}
	cfgJSON, err := json.Marshal(model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    testManagedURL,
			ManagementKey: newEnvelope,
		},
	})
	if err != nil {
		t.Fatalf("marshal cfg: %v", err)
	}
	if _, err := writer.Exec(`update settings set value = ? where key = 'manager_config_v1'`, string(cfgJSON)); err != nil {
		t.Fatalf("update manager_config_v1 in wal: %v", err)
	}

	// Copy main DB + non-empty -wal (+ data.key) into a standalone offline directory
	// before closing writer, preserving the exact uncheckpointed WAL state on disk.
	walPath := f.dbPath + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil || walInfo.Size() == 0 {
		t.Fatalf("expected non-empty WAL file, stat err=%v", err)
	}

	offlineDir := t.TempDir()
	offlineDB := filepath.Join(offlineDir, "usage.sqlite")
	for _, suffix := range []string{"", "-wal"} {
		data, readErr := os.ReadFile(f.dbPath + suffix)
		if readErr != nil {
			t.Fatalf("read %s: %v", suffix, readErr)
		}
		if writeErr := os.WriteFile(offlineDB+suffix, data, 0o600); writeErr != nil {
			t.Fatalf("write offline %s: %v", suffix, writeErr)
		}
	}
	keyData, err := os.ReadFile(f.dataKeyPath)
	if err != nil {
		t.Fatalf("read data.key: %v", err)
	}
	if err := os.WriteFile(filepath.Join(offlineDir, "data.key"), keyData, 0o600); err != nil {
		t.Fatalf("write offline data.key: %v", err)
	}
	// Create .manager.lock marker in offlineDir so acquireExportLock uses read-only lock too.
	lock, err := processlock.Acquire(offlineDB)
	if err != nil {
		t.Fatalf("create offline lock marker: %v", err)
	}
	_ = lock.Close()

	before := captureDirSnapshot(t, offlineDir)

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"--db-path", offlineDB, "--stdout"}, &stdout, &stderr); err != nil {
		t.Fatalf("export from uncheckpointed WAL failed: %v", err)
	}
	if stdout.String() != testManagedKeyB+"\n" {
		t.Fatalf("expected updated key from WAL (%q), got %q", testManagedKeyB, stdout.String())
	}

	after := captureDirSnapshot(t, offlineDir)
	assertDirSnapshotUnchanged(t, before, after)
}

func TestRunDataKeyResolutionAndNoAutoCreate(t *testing.T) {
	t.Run("missing data.key fails closed and does not create file", func(t *testing.T) {
		f := newTestFixture(t, false)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "data key file not found") {
			t.Fatalf("expected missing data.key error, got %v", err)
		}
		if _, statErr := os.Lstat(f.dataKeyPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("offline export unexpectedly created data.key (stat err=%v)", statErr)
		}
	})

	t.Run("CPAMP_DATA_KEY env var decrypts without data.key file", func(t *testing.T) {
		f := newTestFixture(t, false)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")
		t.Setenv("CPAMP_DATA_KEY", f.dataKeyRaw)

		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr); err != nil {
			t.Fatalf("export via CPAMP_DATA_KEY failed: %v", err)
		}
		if stdout.String() != testManagedKeyA+"\n" {
			t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
		}
		if _, statErr := os.Lstat(f.dataKeyPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("export unexpectedly created data.key")
		}
	})

	t.Run("CPAMP_DATA_KEY_FILE env var works and missing file fails closed", func(t *testing.T) {
		f := newTestFixture(t, false)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		secretPath := filepath.Join(t.TempDir(), "secret.key")
		if err := os.WriteFile(secretPath, []byte(f.dataKeyRaw+"\n"), 0o600); err != nil {
			t.Fatalf("write secret file: %v", err)
		}
		t.Setenv("CPAMP_DATA_KEY_FILE", secretPath)

		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr); err != nil {
			t.Fatalf("export via CPAMP_DATA_KEY_FILE failed: %v", err)
		}
		if stdout.String() != testManagedKeyA+"\n" {
			t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
		}

		// Now point CPAMP_DATA_KEY_FILE at a non-existent file even when data.key exists.
		if err := os.WriteFile(f.dataKeyPath, []byte(f.dataKeyRaw+"\n"), 0o600); err != nil {
			t.Fatalf("write data.key: %v", err)
		}
		t.Setenv("CPAMP_DATA_KEY_FILE", filepath.Join(t.TempDir(), "missing.key"))
		stdout.Reset()
		stderr.Reset()
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "CPAMP_DATA_KEY_FILE") {
			t.Fatalf("expected fail-closed error for missing CPAMP_DATA_KEY_FILE, got %v", err)
		}
	})

	t.Run("explicit --data-key-path overrides CPAMP_DATA_KEY env var", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")
		t.Setenv("CPAMP_DATA_KEY", "wrong-env-passphrase")

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{
			"--db-path", f.dbPath,
			"--data-key-path", f.dataKeyPath,
			"--stdout",
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("explicit --data-key-path should override env: %v", err)
		}
		if stdout.String() != testManagedKeyA+"\n" {
			t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
		}
	})

	t.Run("wrong data.key fails decryption without leaking secrets", func(t *testing.T) {
		f := newTestFixture(t, true)
		envelope := seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

		wrongKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x99}, 32))
		if err := os.WriteFile(f.dataKeyPath, []byte(wrongKey+"\n"), 0o600); err != nil {
			t.Fatalf("overwrite data.key: %v", err)
		}

		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "decrypt Managed CPA management key") {
			t.Fatalf("expected decryption error, got %v", err)
		}
		for _, secret := range []string{testManagedKeyA, f.dataKeyRaw, wrongKey, envelope} {
			if strings.Contains(err.Error(), secret) || strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
				t.Fatalf("sensitive value leaked in error/output")
			}
		}
	})
}

func TestRunRejectsInvalidModesAndCorruptedState(t *testing.T) {
	t.Run("ConnectExternal mode refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.ConnectExternal, "committed", testExternalURL, testManagedKeyA, "", "")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "Connect External mode") {
			t.Fatalf("expected Connect External rejection, got %v", err)
		}
	})

	t.Run("uninitialized DB refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not an initialized v2 Managed installation") {
			t.Fatalf("expected uninitialized rejection, got %v", err)
		}
	})

	t.Run("uncommitted Managed strategy refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "staged", testManagedURL, testManagedKeyA, "", "")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not committed yet") {
			t.Fatalf("expected uncommitted rejection, got %v", err)
		}
	})

	t.Run("mismatched DestinationConnectionIdentity refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		wrongID := freshstrategy.ManagedDestinationIdentity("http://127.0.0.1:9999")
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", wrongID)
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || (!errors.Is(err, freshstore.ErrNotFresh) && !strings.Contains(err.Error(), "DestinationConnectionIdentity")) {
			t.Fatalf("expected identity mismatch rejection, got %v", err)
		}
		if strings.Contains(err.Error(), testManagedKeyA) || stdout.Len() != 0 {
			t.Fatalf("secret leaked or stdout non-empty on identity mismatch")
		}
	})

	t.Run("plaintext non-envelope management key refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, "", testManagedKeyA, "")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || (!errors.Is(err, freshstore.ErrNotFresh) && !strings.Contains(err.Error(), "not a valid encrypted envelope")) {
			t.Fatalf("expected envelope rejection, got %v", err)
		}
		if strings.Contains(err.Error(), testManagedKeyA) || stdout.Len() != 0 {
			t.Fatalf("plaintext key leaked or stdout non-empty on envelope rejection")
		}
	})

	t.Run("corrupted envelope ciphertext refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, "", "enc:v1:AAAAAAAAAAAAAAAA:BBBBBBBBBBBBBBBBBBBBBBBB", "")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "decrypt Managed CPA management key") {
			t.Fatalf("expected decrypt failure, got %v", err)
		}
	})

	t.Run("decrypted key with invalid length refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		shortEnv, err := f.protector.ProtectString("too-short-key")
		if err != nil {
			t.Fatalf("protect short key: %v", err)
		}
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, "", shortEnv, "")
		var stdout, stderr bytes.Buffer
		err = Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "failed format validation") {
			t.Fatalf("expected format validation failure, got %v", err)
		}
	})

	t.Run("both Fresh and Upgrade records present refused", func(t *testing.T) {
		f := newTestFixture(t, true)
		seedUpgradeManagedDB(t, f, upgradeSeedOpts{})
		seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "both Fresh and Upgrade") {
			t.Fatalf("expected dual-identity rejection, got %v", err)
		}
	})

	t.Run("missing DB fails closed without creating lock or parent dir", func(t *testing.T) {
		clearExportEnv(t)
		base := t.TempDir()
		missingDB := filepath.Join(base, "nonexistent-dir", "usage.sqlite")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", missingDB, "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "SQLite database not found") {
			t.Fatalf("expected missing DB error, got %v", err)
		}
		if _, statErr := os.Lstat(filepath.Dir(missingDB)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("missing DB path unexpectedly created directory")
		}
	})
}

func TestRunRejectsRunningServiceLock(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	activeLock, err := processlock.Acquire(f.dbPath)
	if err != nil {
		t.Fatalf("acquire active lock: %v", err)
	}
	defer func() { _ = activeLock.Close() }()

	var stdout, stderr bytes.Buffer
	err = Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected lock busy failure while Manager Server lock is held")
	}
	if !errors.Is(err, processlock.ErrLocked) || !strings.Contains(err.Error(), "stop Manager Server and retry") {
		t.Fatalf("expected ErrLocked with stop guidance, got %v", err)
	}
}

func TestRunArgumentValidationAndHelp(t *testing.T) {
	clearExportEnv(t)

	t.Run("missing both output and stdout fails", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "specify either --output PATH or --stdout") {
			t.Fatalf("expected missing output destination error, got %v", err)
		}
	})

	t.Run("both output and stdout fails", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--output", "/tmp/a.txt", "--stdout"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutual exclusivity error, got %v", err)
		}
	})

	t.Run("unexpected positional arg fails", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--stdout", "extra"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
			t.Fatalf("expected unexpected arg error, got %v", err)
		}
	})

	t.Run("help returns nil and writes usage to stderr", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), []string{"--help"}, &stdout, &stderr); err != nil {
			t.Fatalf("expected nil on --help, got %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on --help, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "export-cpa-management-key") {
			t.Fatalf("expected usage on stderr, got %q", stderr.String())
		}
	})
}

func TestRunOutputFileSafetyRefusals(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	t.Run("refuses existing regular file without modifying it", func(t *testing.T) {
		existing := filepath.Join(t.TempDir(), "existing.txt")
		if err := os.WriteFile(existing, []byte("keep-me\n"), 0o600); err != nil {
			t.Fatalf("write existing: %v", err)
		}
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", existing}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("expected existing file refusal, got %v", err)
		}
		got, _ := os.ReadFile(existing)
		if string(got) != "keep-me\n" {
			t.Fatalf("existing file was modified: %q", string(got))
		}
	})

	t.Run("refuses existing directory", func(t *testing.T) {
		dir := t.TempDir()
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", dir}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("expected directory refusal, got %v", err)
		}
	})

	t.Run("refuses trailing slash path", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), []string{"--db-path", f.dbPath, "--output", filepath.Join(t.TempDir(), "sub") + string(filepath.Separator)}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("expected trailing-slash refusal, got %v", err)
		}
	})
}

func TestRunWorksWithoutExistingLockMarkerInStandaloneBackupDir(t *testing.T) {
	f := newTestFixture(t, true)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	// Remove .manager.lock to simulate a standalone extracted backup snapshot.
	if err := os.Remove(f.dbPath + ".manager.lock"); err != nil {
		t.Fatalf("remove lock marker: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"--db-path", f.dbPath, "--stdout"}, &stdout, &stderr); err != nil {
		t.Fatalf("export from backup dir without lock marker failed: %v", err)
	}
	if stdout.String() != testManagedKeyA+"\n" {
		t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
	}
}

func TestRunConfigDataKeyFileProtectsScratchDir(t *testing.T) {
	f := newTestFixture(t, false)
	seedFreshManagedDB(t, f, bootstrap.NewManaged, "committed", testManagedURL, testManagedKeyA, "", "")

	secretDir := t.TempDir()
	secretFile := filepath.Join(secretDir, "custom-data.key")
	if err := os.WriteFile(secretFile, []byte(f.dataKeyRaw+"\n"), 0o600); err != nil {
		t.Fatalf("write custom data key file: %v", err)
	}

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfgJSON, err := json.Marshal(map[string]any{
		"dbPath":      f.dbPath,
		"dataKeyFile": secretFile,
	})
	if err != nil {
		t.Fatalf("marshal config.json: %v", err)
	}
	if err := os.WriteFile(cfgPath, cfgJSON, 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}

	t.Setenv("CPAMP_CONFIG", cfgPath)

	// 1. With a normal temp dir, config.json dataKeyFile works cleanly.
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"--stdout"}, &stdout, &stderr); err != nil {
		t.Fatalf("export with config.json dataKeyFile failed: %v", err)
	}
	if stdout.String() != testManagedKeyA+"\n" {
		t.Fatalf("got %q, want %q", stdout.String(), testManagedKeyA+"\n")
	}

	// 2. Pointing TMPDIR inside the config.json dataKeyFile directory must be rejected.
	t.Setenv("TMPDIR", secretDir)
	t.Setenv("TEMP", secretDir)
	t.Setenv("TMP", secretDir)
	stdout.Reset()
	stderr.Reset()
	err = Run(context.Background(), []string{"--stdout"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "validate read-only snapshot scratch directory") {
		t.Fatalf("expected scratch dir guard rejection for config.json dataKeyFile dir, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout on scratch guard refusal, got %q", stdout.String())
	}
}

func TestRunStoreReadOnlyNoWriteGuard(t *testing.T) {
	// Ensure store.New used by extractUpgradeManagedKey does not require writable handle.
	f := newTestFixture(t, true)
	seedUpgradeManagedDB(t, f, upgradeSeedOpts{})

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(f.dbPath)+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatalf("open ro db: %v", err)
	}
	defer func() { _ = db.Close() }()

	st := store.New(db, f.protector)
	cfg, ok, err := st.LoadManagerConfig(context.Background())
	if err != nil || !ok {
		t.Fatalf("LoadManagerConfig on ro db failed: ok=%v err=%v", ok, err)
	}
	canon, err := identity.CanonicalExternalURL(cfg.CPAConnection.CPABaseURL)
	if err != nil || canon == "" {
		t.Fatalf("canonical URL failed: %v", err)
	}
}
