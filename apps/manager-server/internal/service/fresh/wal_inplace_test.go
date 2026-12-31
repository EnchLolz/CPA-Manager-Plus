package fresh

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

const (
	freshWALFixtureDirEnv     = "CPAMP_FRESH_WAL_FIXTURE_DIR"
	freshWALFixtureModeEnv    = "CPAMP_FRESH_WAL_FIXTURE_MODE"
	freshWALFixtureKeyEnv     = "CPAMP_FRESH_WAL_FIXTURE_SETTING_KEY"
	freshWALFixtureValueEnv   = "CPAMP_FRESH_WAL_FIXTURE_SETTING_VALUE"
	freshWALFixtureEventEnv   = "CPAMP_FRESH_WAL_FIXTURE_EVENT_HASH"
	freshWALInPlaceAdminKey   = "cpamp_AbcDef0123456789ManualKey!"
	freshWALFixtureModeRows   = "commit-wal-rows"
	freshWALFixtureModeMutate = "mutate-operation-identity"
	freshWALFixtureModePend   = "pending-fresh-exit"
)

type freshWALInPlaceFixture struct {
	connectionSecret string
	adoptionSecret   string
}

// TestFreshWALInPlaceFixtureProcess is the crashing-writer half of the WAL
// fixtures: it commits rows with autocheckpoint disabled or exits at the Fresh
// checkpoint window without closing its SQLite connection, so the committed
// state stays exclusively in the -wal file.
func TestFreshWALInPlaceFixtureProcess(t *testing.T) {
	dir := os.Getenv(freshWALFixtureDirEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	mode := os.Getenv(freshWALFixtureModeEnv)
	database := pathsFor(dir).Database
	switch mode {
	case freshWALFixtureModeRows:
		db, err := sql.Open("sqlite", database)
		if err != nil {
			t.Fatalf("open WAL fixture database: %v", err)
		}
		db.SetMaxOpenConns(1)
		for _, stmt := range []string{
			`pragma journal_mode = wal`,
			`pragma wal_autocheckpoint = 0`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("exec %q: %v", stmt, err)
			}
		}
		settingKey := os.Getenv(freshWALFixtureKeyEnv)
		settingValue := os.Getenv(freshWALFixtureValueEnv)
		eventHash := os.Getenv(freshWALFixtureEventEnv)
		if settingKey == "" || settingValue == "" || eventHash == "" {
			t.Fatal("WAL fixture requires setting key, setting value and event hash")
		}
		if _, err := db.Exec(
			`insert into settings(key, value, updated_at_ms) values(?, ?, ?)
			 on conflict(key) do update set value=excluded.value, updated_at_ms=excluded.updated_at_ms`,
			settingKey, settingValue, int64(1_700_000_000_000),
		); err != nil {
			t.Fatalf("insert WAL-only setting: %v", err)
		}
		if _, err := db.Exec(
			`insert into usage_events(
				request_id, event_hash, timestamp_ms, timestamp, model, requested_model,
				input_tokens, output_tokens, total_tokens, created_at_ms
			) values(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"request-"+eventHash, eventHash, int64(1_700_000_000_000), "2023-11-14T22:13:20Z",
			"gpt-test", "gpt-test", 11, 7, 18, int64(1_700_000_000_000),
		); err != nil {
			t.Fatalf("insert WAL-only usage event: %v", err)
		}
		os.Exit(0)
	case freshWALFixtureModeMutate:
		db, err := sql.Open("sqlite", database)
		if err != nil {
			t.Fatalf("open WAL fixture database: %v", err)
		}
		db.SetMaxOpenConns(1)
		for _, stmt := range []string{
			`pragma journal_mode = wal`,
			`pragma wal_autocheckpoint = 0`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("exec %q: %v", stmt, err)
			}
		}
		var raw string
		if err := db.QueryRow(`select value from settings where key = ?`, freshstore.OperationKey).Scan(&raw); err != nil {
			t.Fatalf("read Fresh operation checkpoint: %v", err)
		}
		var operation bootstrap.FreshOperation
		if err := json.Unmarshal([]byte(raw), &operation); err != nil {
			t.Fatalf("decode Fresh operation checkpoint: %v", err)
		}
		mutated := bootstrap.OperationID("fresh-" + strings.Repeat("b", 32))
		if operation.Identity.OperationID == mutated {
			mutated = bootstrap.OperationID("fresh-" + strings.Repeat("c", 32))
		}
		operation.Identity.OperationID = mutated
		encoded, err := json.Marshal(operation)
		if err != nil {
			t.Fatalf("encode mutated Fresh operation checkpoint: %v", err)
		}
		result, err := db.Exec(`update settings set value = ? where key = ?`, string(encoded), freshstore.OperationKey)
		if err != nil {
			t.Fatalf("commit WAL-only operation identity mutation: %v", err)
		}
		if changed, err := result.RowsAffected(); err != nil || changed != 1 {
			t.Fatalf("WAL-only operation identity mutation changed %d rows (err=%v)", changed, err)
		}
		os.Exit(0)
	case freshWALFixtureModePend:
		opened, err := Open(context.Background(), pathsFor(dir), OpenOptions{
			AdminKey: freshWALInPlaceAdminKey,
			Hook: func(stage string) error {
				if stage == "checkpoint" {
					os.Exit(0)
				}
				return nil
			},
		})
		if err != nil {
			t.Fatalf("pending Fresh fixture open: %v", err)
		}
		_ = opened.Close()
		t.Fatal("pending Fresh fixture did not reach the checkpoint window")
	default:
		t.Fatalf("unknown Fresh WAL fixture mode %q", mode)
	}
}

func runFreshWALFixture(t *testing.T, baseEnv []string, dir, mode string, extra map[string]string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFreshWALInPlaceFixtureProcess$", "-test.timeout=60s")
	cmd.Env = append(append([]string{}, baseEnv...),
		freshWALFixtureDirEnv+"="+dir,
		freshWALFixtureModeEnv+"="+mode,
	)
	for key, value := range extra {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Fresh WAL fixture %s: %v\n%s", mode, err, output)
	}
}

func blockTempStaging(t *testing.T, dir string) {
	t.Helper()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}

func requirePendingWALWithoutSHM(t *testing.T, database string) {
	t.Helper()
	info, err := os.Lstat(database + "-wal")
	if err != nil || info.Size() == 0 {
		t.Fatalf("fixture did not leave a non-empty WAL (size=%v err=%v)", info, err)
	}
	if err := os.Remove(database + "-shm"); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove fixture -shm: %v", err)
	}
}

func corruptActiveWALFrame(t *testing.T, database string) {
	t.Helper()
	walPath := database + "-wal"
	walBytes, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read fixture WAL: %v", err)
	}
	if len(walBytes) < 32+24+64 {
		t.Fatalf("fixture WAL too short for a frame: %d bytes", len(walBytes))
	}
	corrupt := append([]byte(nil), walBytes...)
	corrupt[32+24+40] ^= 0x80
	if err := os.WriteFile(walPath, corrupt, 0o600); err != nil {
		t.Fatalf("write corrupt WAL frame: %v", err)
	}
	if err := sqlite.ValidateWALHeader(database); err == nil || !strings.Contains(err.Error(), "corrupt WAL frame") {
		t.Fatalf("corrupt WAL fixture validation = %v, want corrupt WAL frame", err)
	}
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func seedFinalizedFreshStore(t *testing.T, strategy bootstrap.CPAStrategy) (string, sqlite.InspectionPaths, freshWALInPlaceFixture) {
	t.Helper()
	dir := t.TempDir()
	paths := pathsFor(dir)
	opened, err := Open(t.Context(), paths, OpenOptions{AdminKey: freshWALInPlaceAdminKey})
	if err != nil {
		t.Fatalf("initialize Fresh store: %v", err)
	}
	fixture := freshWALInPlaceFixture{}
	var (
		checkpoint        bootstrap.FreshStrategyCheckpoint
		connection        *model.ManagerCPAConnectionConfig
		protectedAdoption string
	)
	switch strategy {
	case bootstrap.NewManaged:
		fixture.connectionSecret = "managed-management-secret"
		sealed, err := opened.Protector.ProtectString(fixture.connectionSecret)
		if err != nil {
			_ = opened.Close()
			t.Fatalf("seal managed connection secret: %v", err)
		}
		connection = &model.ManagerCPAConnectionConfig{
			CPABaseURL:    "https://managed.example",
			ManagementKey: sealed,
		}
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.NewManaged,
			Stage:            "committed",
			TargetIdentity:   "managed-runtime",
			TargetGeneration: 1,
			TargetArtifactID: "sha256:" + strings.Repeat("a", 64),
		}
	case bootstrap.ConnectExternal:
		const baseURL = "http://cpa:8317"
		fixture.connectionSecret = "external-management-secret"
		sealed, err := opened.Protector.ProtectString(fixture.connectionSecret)
		if err != nil {
			_ = opened.Close()
			t.Fatalf("seal external connection secret: %v", err)
		}
		connection = &model.ManagerCPAConnectionConfig{
			CPABaseURL:    baseURL,
			ManagementKey: sealed,
		}
		digest := sha256.Sum256([]byte(baseURL))
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			Stage:            "committed",
			TargetIdentity:   "external:sha256:" + hex.EncodeToString(digest[:]),
			TargetGeneration: 1,
		}
	case bootstrap.AdoptExisting:
		fixture.adoptionSecret = "adoption-snapshot-secret"
		sealed, err := opened.Protector.ProtectString(fixture.adoptionSecret)
		if err != nil {
			_ = opened.Close()
			t.Fatalf("seal adoption snapshot: %v", err)
		}
		protectedAdoption = sealed
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:                      bootstrap.AdoptExisting,
			Stage:                         "staged",
			TargetIdentity:                "runtime-adopt",
			TargetGeneration:              2,
			TargetArtifactID:              "sha256:" + strings.Repeat("c", 64),
			SourceIdentity:                "external:sha256:" + strings.Repeat("d", 64),
			SourceClass:                   bootstrap.AdoptNetworkExisting,
			DestinationConnectionIdentity: "external:sha256:" + strings.Repeat("e", 64),
			AdoptionResources:             []bootstrap.ResourceRef{bootstrap.AdoptionRefClientAPIKeys},
			AdoptionDecisions: []bootstrap.AdoptionResourceDecision{{
				ResourceRef:       bootstrap.AdoptionRefClientAPIKeys,
				Kind:              bootstrap.APIKeys,
				Scope:             bootstrap.ClientAPIKeys,
				ReadEvidenceRef:   "preflight:keys-read",
				ReplayEvidenceRef: "preflight:keys-replay",
				VerifyEvidenceRef: "preflight:keys-verify",
				Qualification:     bootstrap.CapabilityQualified,
				Disposition:       bootstrap.Migrate,
			}},
		}
	default:
		_ = opened.Close()
		t.Fatalf("unsupported Fresh strategy %q", strategy)
	}
	_, err = freshstore.New(opened.DB).Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(record *freshstore.Record) error {
		record.Operation.Strategy = checkpoint
		if connection != nil {
			record.Connection = connection
		}
		if protectedAdoption != "" {
			record.AdoptionCiphertext = protectedAdoption
		}
		return nil
	})
	if err != nil {
		_ = opened.Close()
		t.Fatalf("persist %s Fresh checkpoint: %v", strategy, err)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("close seeded Fresh store: %v", err)
	}
	return dir, paths, fixture
}

func assertSealedFreshSecrets(t *testing.T, opened *Opened, fixture freshWALInPlaceFixture) {
	t.Helper()
	if fixture.connectionSecret != "" {
		if opened.Record.Connection == nil {
			t.Fatal("opened Fresh record lost its sealed connection")
		}
		got, err := opened.Protector.UnprotectString(opened.Record.Connection.ManagementKey)
		if err != nil || got != fixture.connectionSecret {
			t.Fatalf("decrypt sealed connection secret = %q/%v, want %q", got, err, fixture.connectionSecret)
		}
	}
	if fixture.adoptionSecret != "" {
		if opened.Record.AdoptionCiphertext == "" {
			t.Fatal("opened Fresh record lost its sealed adoption snapshot")
		}
		got, err := opened.Protector.UnprotectString(opened.Record.AdoptionCiphertext)
		if err != nil || got != fixture.adoptionSecret {
			t.Fatalf("decrypt sealed adoption snapshot = %q/%v, want %q", got, err, fixture.adoptionSecret)
		}
	}
}

func assertFreshWALRowPresent(t *testing.T, db *sql.DB, settingKey, settingValue, eventHash string) {
	t.Helper()
	var gotSetting string
	if err := db.QueryRowContext(t.Context(), `select value from settings where key = ?`, settingKey).Scan(&gotSetting); err != nil {
		t.Fatalf("read WAL-only setting %q: %v", settingKey, err)
	}
	if gotSetting != settingValue {
		t.Fatalf("WAL-only setting %q = %q, want %q", settingKey, gotSetting, settingValue)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `select count(*) from usage_events where event_hash = ?`, eventHash).Scan(&count); err != nil {
		t.Fatalf("read WAL-only usage event %q: %v", eventHash, err)
	}
	if count != 1 {
		t.Fatalf("WAL-only usage event %q count = %d, want 1", eventHash, count)
	}
}

func TestFreshOpenAllThreeStrategiesWithNonEmptyWALMissingSHMAndBlockedTempDir(t *testing.T) {
	for _, strategy := range []bootstrap.CPAStrategy{bootstrap.NewManaged, bootstrap.AdoptExisting, bootstrap.ConnectExternal} {
		t.Run(string(strategy), func(t *testing.T) {
			baseEnv := os.Environ()
			dir, paths, fixture := seedFinalizedFreshStore(t, strategy)

			firstKey := "wal_inplace_round1_setting"
			firstValue := "round-one-value"
			firstEvent := "wal-inplace-round1-event"
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   firstKey,
				freshWALFixtureValueEnv: firstValue,
				freshWALFixtureEventEnv: firstEvent,
			})
			requirePendingWALWithoutSHM(t, paths.Database)

			blockTempStaging(t, dir)

			opened, err := Open(t.Context(), paths, OpenOptions{})
			if err != nil {
				t.Fatalf("fresh.Open with non-empty WAL and blocked TMPDIR: %v", err)
			}
			if opened.Admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				_ = opened.Close()
				t.Fatalf("inspection consistency = %q, want manager-fenced-wal-inplace", opened.Admission.Report.Observed.Consistency)
			}
			if opened.Record.Operation.Strategy.Strategy != strategy {
				_ = opened.Close()
				t.Fatalf("opened strategy = %q, want %q", opened.Record.Operation.Strategy.Strategy, strategy)
			}
			assertFreshWALRowPresent(t, opened.DB, firstKey, firstValue, firstEvent)
			assertSealedFreshSecrets(t, opened, fixture)
			if err := opened.Close(); err != nil {
				t.Fatalf("close first reopened Fresh store: %v", err)
			}

			secondKey := "wal_inplace_round2_setting"
			secondValue := "round-two-value"
			secondEvent := "wal-inplace-round2-event"
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   secondKey,
				freshWALFixtureValueEnv: secondValue,
				freshWALFixtureEventEnv: secondEvent,
			})
			requirePendingWALWithoutSHM(t, paths.Database)

			reopened, err := Open(t.Context(), paths, OpenOptions{})
			if err != nil {
				t.Fatalf("consecutive fresh.Open with non-empty WAL and blocked TMPDIR: %v", err)
			}
			defer reopened.Close()
			if reopened.Admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("consecutive inspection consistency = %q, want manager-fenced-wal-inplace", reopened.Admission.Report.Observed.Consistency)
			}
			if reopened.Record.Operation.Strategy.Strategy != strategy {
				t.Fatalf("consecutive opened strategy = %q, want %q", reopened.Record.Operation.Strategy.Strategy, strategy)
			}
			assertFreshWALRowPresent(t, reopened.DB, firstKey, firstValue, firstEvent)
			assertFreshWALRowPresent(t, reopened.DB, secondKey, secondValue, secondEvent)
			assertSealedFreshSecrets(t, reopened, fixture)
		})
	}
}

func TestFreshOpenWithNonEmptyWALStaleSHMAndBlockedTempDir(t *testing.T) {
	for _, strategy := range []bootstrap.CPAStrategy{bootstrap.NewManaged, bootstrap.AdoptExisting, bootstrap.ConnectExternal} {
		t.Run(string(strategy), func(t *testing.T) {
			baseEnv := os.Environ()
			dir, paths, fixture := seedFinalizedFreshStore(t, strategy)
			// Commit an initial WAL transaction and capture its real non-empty
			// 32 KiB+ -shm WAL-index file before appending a second WAL commit.
			const firstKey = "wal_inplace_stale_shm_first_setting"
			const firstValue = "stale-shm-first-value"
			const firstEvent = "wal-inplace-stale-shm-first-event"
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   firstKey,
				freshWALFixtureValueEnv: firstValue,
				freshWALFixtureEventEnv: firstEvent,
			})
			staleSHM, err := os.ReadFile(paths.Database + "-shm")
			if err != nil || len(staleSHM) < 32768 {
				t.Fatalf("capture real non-empty stale -shm: len=%d err=%v", len(staleSHM), err)
			}
			const settingKey = "wal_inplace_stale_shm_setting"
			const settingValue = "stale-shm-value"
			const eventHash = "wal-inplace-stale-shm-event"
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   settingKey,
				freshWALFixtureValueEnv: settingValue,
				freshWALFixtureEventEnv: eventHash,
			})
			if err := os.WriteFile(paths.Database+"-shm", staleSHM, 0o600); err != nil {
				t.Fatalf("restore real non-empty stale -shm: %v", err)
			}
			blockTempStaging(t, dir)

			opened, err := Open(t.Context(), paths, OpenOptions{})
			if err != nil {
				t.Fatalf("fresh.Open with real non-empty stale -shm and blocked TMPDIR: %v", err)
			}
			defer opened.Close()
			if opened.Admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("inspection consistency = %q, want manager-fenced-wal-inplace", opened.Admission.Report.Observed.Consistency)
			}
			if opened.Record.Operation.Strategy.Strategy != strategy {
				t.Fatalf("opened strategy = %q, want %q", opened.Record.Operation.Strategy.Strategy, strategy)
			}
			assertFreshWALRowPresent(t, opened.DB, firstKey, firstValue, firstEvent)
			assertFreshWALRowPresent(t, opened.DB, settingKey, settingValue, eventHash)
			assertSealedFreshSecrets(t, opened, fixture)
		})
	}
}

func TestFreshOpenWrongDataKeyWithNonEmptyWALFailsClosedWithoutMutatingDBOrWAL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		strategy  bootstrap.CPAStrategy
		secretErr string
	}{
		{name: "new-managed", strategy: bootstrap.NewManaged, secretErr: "Fresh connection secret unavailable"},
		{name: "connect-external", strategy: bootstrap.ConnectExternal, secretErr: "Fresh connection secret unavailable"},
		{name: "adopt-existing", strategy: bootstrap.AdoptExisting, secretErr: "Fresh adoption snapshot unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseEnv := os.Environ()
			dir, paths, fixture := seedFinalizedFreshStore(t, tc.strategy)
			const settingKey = "wal_inplace_wrong_key_setting"
			const settingValue = "must-survive-wrong-key"
			const eventHash = "wal-inplace-wrong-key-event"
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   settingKey,
				freshWALFixtureValueEnv: settingValue,
				freshWALFixtureEventEnv: eventHash,
			})
			requirePendingWALWithoutSHM(t, paths.Database)

			databaseBefore := fileSHA256(t, paths.Database)
			walBefore := fileSHA256(t, paths.Database+"-wal")
			originalKey, err := os.ReadFile(paths.DataKey)
			if err != nil {
				t.Fatalf("read original data key: %v", err)
			}
			if err := os.WriteFile(paths.DataKey, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
				t.Fatalf("write wrong data key: %v", err)
			}
			blockTempStaging(t, dir)

			opened, err := Open(t.Context(), paths, OpenOptions{})
			if err == nil {
				_ = opened.Close()
				t.Fatal("fresh.Open accepted a wrong data key with non-empty WAL")
			}
			if !strings.Contains(err.Error(), tc.secretErr) {
				t.Fatalf("fresh.Open wrong data key error = %v, want %q", err, tc.secretErr)
			}
			if after := fileSHA256(t, paths.Database); after != databaseBefore {
				t.Fatalf("failed wrong-key open mutated database: %s -> %s", databaseBefore, after)
			}
			if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
				t.Fatalf("failed wrong-key open mutated WAL: %s -> %s", walBefore, after)
			}

			if err := os.Remove(paths.Database + "-shm"); err != nil && !os.IsNotExist(err) {
				t.Fatalf("remove -shm after refused open: %v", err)
			}
			if err := os.WriteFile(paths.DataKey, originalKey, 0o600); err != nil {
				t.Fatalf("restore original data key: %v", err)
			}
			reopened, err := Open(t.Context(), paths, OpenOptions{})
			if err != nil {
				t.Fatalf("fresh.Open after restoring data key: %v", err)
			}
			defer reopened.Close()
			if reopened.Admission.Report.Observed.Consistency != "manager-fenced-wal-inplace" {
				t.Fatalf("restored inspection consistency = %q, want manager-fenced-wal-inplace", reopened.Admission.Report.Observed.Consistency)
			}
			assertFreshWALRowPresent(t, reopened.DB, settingKey, settingValue, eventHash)
			assertSealedFreshSecrets(t, reopened, fixture)
		})
	}
}

func TestFreshOpenCorruptWALAndMismatchedIdentityInWALFailClosed(t *testing.T) {
	t.Run("pending-fresh-corrupt-wal", func(t *testing.T) {
		baseEnv := os.Environ()
		dir := t.TempDir()
		paths := pathsFor(dir)
		runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModePend, nil)

		receipt, err := processlock.ObserveFreshReceipt(paths.Database)
		if err != nil || receipt == nil || !receipt.IsPending() {
			t.Fatalf("pending Fresh receipt = %+v/%v, want pending reservation", receipt, err)
		}
		requirePendingWALWithoutSHM(t, paths.Database)
		corruptActiveWALFrame(t, paths.Database)
		databaseBefore := fileSHA256(t, paths.Database)
		walBefore := fileSHA256(t, paths.Database+"-wal")
		blockTempStaging(t, dir)

		opened, err := Open(t.Context(), paths, OpenOptions{})
		if err == nil {
			_ = opened.Close()
			t.Fatal("fresh.Open accepted a pending Fresh store with a corrupt WAL")
		}
		if !strings.Contains(err.Error(), "corrupt WAL frame") {
			t.Fatalf("pending Fresh corrupt WAL error = %v, want corrupt WAL frame", err)
		}
		if after := fileSHA256(t, paths.Database); after != databaseBefore {
			t.Fatalf("refused pending corrupt-WAL open mutated database: %s -> %s", databaseBefore, after)
		}
		if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
			t.Fatalf("refused pending corrupt-WAL open mutated WAL: %s -> %s", walBefore, after)
		}
	})

	t.Run("finalized-fresh-corrupt-wal", func(t *testing.T) {
		baseEnv := os.Environ()
		dir, paths, _ := seedFinalizedFreshStore(t, bootstrap.NewManaged)
		runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
			freshWALFixtureKeyEnv:   "wal_inplace_corrupt_setting",
			freshWALFixtureValueEnv: "will-be-corrupt",
			freshWALFixtureEventEnv: "wal-inplace-corrupt-event",
		})
		requirePendingWALWithoutSHM(t, paths.Database)
		corruptActiveWALFrame(t, paths.Database)
		databaseBefore := fileSHA256(t, paths.Database)
		walBefore := fileSHA256(t, paths.Database+"-wal")
		blockTempStaging(t, dir)

		opened, err := Open(t.Context(), paths, OpenOptions{})
		if err == nil {
			_ = opened.Close()
			t.Fatal("fresh.Open accepted a finalized Fresh store with a corrupt WAL")
		}
		if !strings.Contains(err.Error(), "corrupt WAL frame") && !strings.Contains(err.Error(), "not proven fresh") {
			t.Fatalf("finalized Fresh corrupt WAL error = %v, want WAL-refused admission failure", err)
		}
		if after := fileSHA256(t, paths.Database); after != databaseBefore {
			t.Fatalf("refused finalized corrupt-WAL open mutated database: %s -> %s", databaseBefore, after)
		}
		if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
			t.Fatalf("refused finalized corrupt-WAL open mutated WAL: %s -> %s", walBefore, after)
		}
	})

	t.Run("finalized-fresh-mismatched-identity-in-wal", func(t *testing.T) {
		baseEnv := os.Environ()
		dir, paths, _ := seedFinalizedFreshStore(t, bootstrap.ConnectExternal)
		receipt, err := processlock.ObserveFreshReceipt(paths.Database)
		if err != nil || receipt == nil || receipt.IsPending() {
			t.Fatalf("finalized Fresh receipt = %+v/%v, want finalized reservation", receipt, err)
		}
		runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeMutate, nil)
		requirePendingWALWithoutSHM(t, paths.Database)
		databaseBefore := fileSHA256(t, paths.Database)
		walBefore := fileSHA256(t, paths.Database+"-wal")
		blockTempStaging(t, dir)

		opened, err := Open(t.Context(), paths, OpenOptions{})
		if err == nil {
			_ = opened.Close()
			t.Fatal("fresh.Open accepted a WAL-only mutated Fresh operation identity")
		}
		if !errors.Is(err, freshstore.ErrConflict) {
			t.Fatalf("WAL-only identity mismatch error = %v, want %v", err, freshstore.ErrConflict)
		}
		if after := fileSHA256(t, paths.Database); after != databaseBefore {
			t.Fatalf("refused mismatched-identity open mutated database: %s -> %s", databaseBefore, after)
		}
		if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
			t.Fatalf("refused mismatched-identity open mutated WAL: %s -> %s", walBefore, after)
		}
	})

	t.Run("pending-fresh-missing-db-with-orphan-wal-or-shm", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			suffix string
		}{
			{name: "orphan-wal", suffix: "-wal"},
			{name: "orphan-shm", suffix: "-shm"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				baseEnv := os.Environ()
				dir := t.TempDir()
				paths := pathsFor(dir)
				runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModePend, nil)

				receipt, err := processlock.ObserveFreshReceipt(paths.Database)
				if err != nil || receipt == nil || !receipt.IsPending() {
					t.Fatalf("pending Fresh receipt = %+v/%v, want pending reservation", receipt, err)
				}
				if err := os.Remove(paths.Database); err != nil {
					t.Fatalf("remove initialized database: %v", err)
				}
				for _, suffix := range []string{"-wal", "-shm", "-journal"} {
					if err := os.Remove(paths.Database + suffix); err != nil && !os.IsNotExist(err) {
						t.Fatalf("remove fixture sidecar %s: %v", suffix, err)
					}
				}
				orphan := paths.Database + tc.suffix
				if err := os.WriteFile(orphan, []byte("orphan fresh sidecar "+tc.suffix), 0o600); err != nil {
					t.Fatalf("plant orphan %s: %v", tc.suffix, err)
				}
				orphanBefore := fileSHA256(t, orphan)
				blockTempStaging(t, dir)

				opened, err := Open(t.Context(), paths, OpenOptions{})
				if err == nil {
					_ = opened.Close()
					t.Fatalf("fresh.Open accepted a pending Fresh store with missing database and orphan %s", tc.suffix)
				}
				if !strings.Contains(err.Error(), "Fresh recovery source evidence conflict") {
					t.Fatalf("pending Fresh missing database with orphan %s error = %v, want Fresh recovery source evidence conflict", tc.suffix, err)
				}
				if _, err := os.Lstat(paths.Database); !os.IsNotExist(err) {
					t.Fatalf("refused pending Fresh open created manager.sqlite: %v", err)
				}
				if after := fileSHA256(t, orphan); after != orphanBefore {
					t.Fatalf("refused pending Fresh open modified orphan %s: %s -> %s", tc.suffix, orphanBefore, after)
				}
			})
		}
	})

	t.Run("finalized-fresh-symlinked-shm-and-pending-journal-fail-closed", func(t *testing.T) {
		t.Run("symlinked-shm", func(t *testing.T) {
			baseEnv := os.Environ()
			dir, paths, _ := seedFinalizedFreshStore(t, bootstrap.NewManaged)
			runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
				freshWALFixtureKeyEnv:   "fresh_wal_symlink_shm_key",
				freshWALFixtureValueEnv: "fresh_wal_symlink_shm_val",
				freshWALFixtureEventEnv: "fresh-wal-symlink-shm-event",
			})
			requirePendingWALWithoutSHM(t, paths.Database)
			decoy := dir + "/shm-decoy"
			if err := os.WriteFile(decoy, []byte("decoy-shm"), 0o600); err != nil {
				t.Fatalf("write decoy: %v", err)
			}
			if err := os.Symlink(decoy, paths.Database+"-shm"); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			dbBefore := fileSHA256(t, paths.Database)
			walBefore := fileSHA256(t, paths.Database+"-wal")
			decoyBefore := fileSHA256(t, decoy)
			blockTempStaging(t, dir)

			opened, err := Open(t.Context(), paths, OpenOptions{})
			if err == nil {
				_ = opened.Close()
				t.Fatal("fresh.Open accepted a symlinked -shm")
			}
			if after := fileSHA256(t, paths.Database); after != dbBefore {
				t.Fatalf("refused symlinked -shm open mutated database: %s -> %s", dbBefore, after)
			}
			if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
				t.Fatalf("refused symlinked -shm open mutated WAL: %s -> %s", walBefore, after)
			}
			if after := fileSHA256(t, decoy); after != decoyBefore {
				t.Fatalf("refused symlinked -shm open mutated decoy target: %s -> %s", decoyBefore, after)
			}
		})

		t.Run("non-empty-rollback-journal", func(t *testing.T) {
			dir, paths, _ := seedFinalizedFreshStore(t, bootstrap.NewManaged)
			journalPath := paths.Database + "-journal"
			if err := os.WriteFile(journalPath, []byte("pending-rollback-journal"), 0o600); err != nil {
				t.Fatalf("write rollback journal: %v", err)
			}
			dbBefore := fileSHA256(t, paths.Database)
			journalBefore := fileSHA256(t, journalPath)
			blockTempStaging(t, dir)

			opened, err := Open(t.Context(), paths, OpenOptions{})
			if err == nil {
				_ = opened.Close()
				t.Fatal("fresh.Open accepted a non-empty rollback journal")
			}
			if after := fileSHA256(t, paths.Database); after != dbBefore {
				t.Fatalf("refused rollback journal open mutated database: %s -> %s", dbBefore, after)
			}
			if after := fileSHA256(t, journalPath); after != journalBefore {
				t.Fatalf("refused rollback journal open mutated journal: %s -> %s", journalBefore, after)
			}
		})
	})

	t.Run("plain-empty-lock-unproven-native-v2-with-wal-does-not-create-shm", func(t *testing.T) {
		baseEnv := os.Environ()
		dir := t.TempDir()
		paths := pathsFor(dir)
		store, err := sqlite.Open(paths.Database)
		if err != nil {
			t.Fatalf("create unproven native-v2 store: %v", err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("close unproven native-v2 store: %v", err)
		}
		runFreshWALFixture(t, baseEnv, dir, freshWALFixtureModeRows, map[string]string{
			freshWALFixtureKeyEnv:   "unproven_native_key",
			freshWALFixtureValueEnv: "unproven_native_val",
			freshWALFixtureEventEnv: "unproven-native-event",
		})
		requirePendingWALWithoutSHM(t, paths.Database)
		if err := os.WriteFile(paths.Database+".manager.lock", nil, 0o600); err != nil {
			t.Fatalf("plant plain empty .manager.lock: %v", err)
		}
		dbBefore := fileSHA256(t, paths.Database)
		walBefore := fileSHA256(t, paths.Database+"-wal")

		// Normal temp staging is intentionally allowed here: AdmitStartup uses
		// its private copy without touching the source tree, and fresh.Open
		// must refuse before calling inspectCheckpoint so -shm is never created.
		opened, err := Open(t.Context(), paths, OpenOptions{})
		if err == nil {
			_ = opened.Close()
			t.Fatal("fresh.Open accepted an unproven native-v2 store with a plain empty lock")
		}
		if !errors.Is(err, freshstore.ErrNotFresh) {
			t.Fatalf("fresh.Open unproven native-v2 error = %v, want %v", err, freshstore.ErrNotFresh)
		}
		if _, statErr := os.Lstat(paths.Database + "-shm"); !os.IsNotExist(statErr) {
			t.Fatalf("fresh.Open created -shm for unproven plain-lock native-v2 store: %v", statErr)
		}
		if after := fileSHA256(t, paths.Database); after != dbBefore {
			t.Fatalf("refused unproven native-v2 open mutated database: %s -> %s", dbBefore, after)
		}
		if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
			t.Fatalf("refused unproven native-v2 open mutated WAL: %s -> %s", walBefore, after)
		}
	})
}
