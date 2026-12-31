package fresh

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade/copyinmarker"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func seedCompletedFreshStoreForAdmission(t *testing.T, strategy bootstrap.CPAStrategy, withWAL bool) (string, sqlite.InspectionPaths, freshWALInPlaceFixture) {
	t.Helper()
	dir := t.TempDir()
	paths := pathsFor(dir)
	opened, err := Open(t.Context(), paths, OpenOptions{AdminKey: freshWALInPlaceAdminKey})
	if err != nil {
		t.Fatalf("initialize Fresh store: %v", err)
	}
	fixture := freshWALInPlaceFixture{}
	const baseURL = "https://cpa.fresh-admission.example"
	baseDigest := sha256.Sum256([]byte(baseURL))
	externalID := "external:sha256:" + hex.EncodeToString(baseDigest[:])
	artifactID := "sha256:" + strings.Repeat("a", 64)

	var (
		checkpoint        bootstrap.FreshStrategyCheckpoint
		connection        *model.ManagerCPAConnectionConfig
		protectedAdoption string
		needInference     bool
	)
	fixture.connectionSecret = "completed-fresh-management-secret"
	sealedConn, err := opened.Protector.ProtectString(fixture.connectionSecret)
	if err != nil {
		_ = opened.Close()
		t.Fatalf("seal connection secret: %v", err)
	}
	connection = &model.ManagerCPAConnectionConfig{
		CPABaseURL:    baseURL,
		ManagementKey: sealedConn,
	}

	switch strategy {
	case bootstrap.ConnectExternal:
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			Stage:            "committed",
			TargetIdentity:   externalID,
			TargetGeneration: 1,
		}
	case bootstrap.NewManaged:
		needInference = true
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.NewManaged,
			Stage:            "committed",
			TargetIdentity:   "managed-cpa-completed",
			TargetGeneration: 1,
			TargetArtifactID: artifactID,
		}
	case bootstrap.AdoptExisting:
		needInference = true
		fixture.adoptionSecret = `{"source":"adopted-completed"}`
		sealedAdoption, sealErr := opened.Protector.ProtectString(fixture.adoptionSecret)
		if sealErr != nil {
			_ = opened.Close()
			t.Fatalf("seal adoption snapshot: %v", sealErr)
		}
		protectedAdoption = sealedAdoption
		checkpoint = bootstrap.FreshStrategyCheckpoint{
			Strategy:                      bootstrap.AdoptExisting,
			Stage:                         "committed",
			TargetIdentity:                "managed-adopt-completed",
			TargetGeneration:              1,
			TargetArtifactID:              artifactID,
			SourceIdentity:                "external:sha256:" + strings.Repeat("b", 64),
			SourceClass:                   bootstrap.AdoptNetworkExisting,
			DestinationConnectionIdentity: externalID,
			AdoptionResources:             []bootstrap.ResourceRef{bootstrap.AdoptionRefClientAPIKeys},
			AdoptionDecisions: []bootstrap.AdoptionResourceDecision{{
				ResourceRef:       bootstrap.AdoptionRefClientAPIKeys,
				Kind:              bootstrap.APIKeys,
				Scope:             bootstrap.ClientAPIKeys,
				ReadEvidenceRef:   "preflight:read",
				ReplayEvidenceRef: "preflight:replay",
				VerifyEvidenceRef: "preflight:verify",
				Qualification:     bootstrap.CapabilityQualified,
				Disposition:       bootstrap.Migrate,
			}},
		}
	default:
		_ = opened.Close()
		t.Fatalf("unsupported strategy %q", strategy)
	}

	_, err = freshstore.New(opened.DB).Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(record *freshstore.Record) error {
		record.Operation.AdminInitialized = true
		record.Operation.ProductComplete = true
		record.Operation.GatewayPending = true
		record.Operation.Routing.OperationID = record.Operation.Identity.OperationID
		record.Operation.Routing.Revision = 2
		record.Operation.Routing.Target = "/control-v2"
		record.Operation.Routing.Stage = bootstrap.PrefixCommitted
		record.Operation.Routing.Committed = true
		if needInference {
			record.Operation.Routing.InferenceTarget = "/inference-v2"
			record.Operation.Routing.InferenceCommitted = true
		}
		record.Operation.Strategy = checkpoint
		record.Authority.ClaimClosed = true
		record.Connection = connection
		if protectedAdoption != "" {
			record.AdoptionCiphertext = protectedAdoption
		}
		return nil
	})
	if err != nil {
		_ = opened.Close()
		t.Fatalf("persist completed %s Fresh checkpoint: %v", strategy, err)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("close completed Fresh store: %v", err)
	}
	checkpointFreshMain(t, paths.Database)
	if withWAL {
		runFreshWALFixture(t, nil, dir, freshWALFixtureModeRows, map[string]string{
			freshWALFixtureKeyEnv:   "fresh_completed_wal_marker",
			freshWALFixtureValueEnv: "wal-present",
			freshWALFixtureEventEnv: "fresh-completed-wal-event",
		})
		requirePendingWALWithoutSHM(t, paths.Database)
	}
	return dir, paths, fixture
}

func checkpointFreshMain(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db for checkpoint: %v", err)
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		_ = db.Close()
		t.Fatalf("checkpoint db: %v", err)
	}
	if _, err := db.Exec(`pragma journal_mode = delete`); err != nil {
		_ = db.Close()
		t.Fatalf("switch db to delete mode: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close checkpointed db: %v", err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
}

func TestFreshInitializedV2AdmissionAndOpenBoundaries(t *testing.T) {
	ctx := t.Context()

	t.Run("positive-completed-strategies-and-inline-key-take-fast-path-and-open", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			strategy bootstrap.CPAStrategy
			withWAL  bool
		}{
			{name: "external-cold", strategy: bootstrap.ConnectExternal, withWAL: false},
			{name: "external-wal", strategy: bootstrap.ConnectExternal, withWAL: true},
			{name: "managed-wal", strategy: bootstrap.NewManaged, withWAL: true},
			{name: "adopt-wal", strategy: bootstrap.AdoptExisting, withWAL: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir, paths, fixture := seedCompletedFreshStoreForAdmission(t, tc.strategy, tc.withWAL)
				if tc.withWAL {
					blockTempStaging(t, dir)
				}
				admission, err := legacypreflight.AdmitStartup(ctx, paths, legacypreflight.Options{FreshAdmission: true})
				if err != nil {
					t.Fatalf("AdmitStartup: %v", err)
				}
				if admission.Report.Observed.History["migrations"] != "not-inspected" {
					_ = admission.Close()
					t.Fatalf("expected fast path (migrations=not-inspected), got %v", admission.Report.Observed.History)
				}
				if err := admission.Close(); err != nil {
					t.Fatalf("close admission: %v", err)
				}

				opened, err := Open(ctx, paths, OpenOptions{})
				if err != nil {
					t.Fatalf("fresh.Open: %v", err)
				}
				defer opened.Close()
				if opened.Admission.Report.Observed.History["migrations"] != "not-inspected" {
					t.Fatalf("fresh.Open did not use initialized-v2 fast path: %v", opened.Admission.Report.Observed.History)
				}
				assertSealedFreshSecrets(t, opened, fixture)
				if tc.withWAL {
					assertFreshWALRowPresent(t, opened.DB, "fresh_completed_wal_marker", "wal-present", "fresh-completed-wal-event")
				}
			})
		}

		t.Run("valid-inline-key-with-wrong-disk-key-takes-fast-path-and-opens", func(t *testing.T) {
			dir, paths, fixture := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
			blockTempStaging(t, dir)
			validInlineBytes, err := os.ReadFile(paths.DataKey)
			if err != nil {
				t.Fatal(err)
			}
			validInlineKey := strings.TrimSpace(string(validInlineBytes))
			wrongDiskKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
			if err := os.WriteFile(paths.DataKey, []byte(wrongDiskKey+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			opened, err := Open(ctx, paths, OpenOptions{DataKey: validInlineKey})
			if err != nil {
				t.Fatalf("fresh.Open with valid inline key and wrong disk key: %v", err)
			}
			defer opened.Close()
			if opened.Admission.Report.Observed.History["migrations"] != "not-inspected" {
				t.Fatalf("expected fast path with valid inline key, got %v", opened.Admission.Report.Observed.History)
			}
			assertSealedFreshSecrets(t, opened, fixture)
		})
	})

	t.Run("negative-cases-decline-fast-path-and-fresh-open-refuses-writable-startup", func(t *testing.T) {
		cases := []struct {
			name       string
			strategy   bootstrap.CPAStrategy
			withWAL    bool
			inlineKey  string
			mutate     func(t *testing.T, paths sqlite.InspectionPaths)
			wantErrIs  error
			wantErrSub string
		}{
			{
				name:       "missing-data-key",
				strategy:   bootstrap.ConnectExternal,
				withWAL:    true,
				wantErrSub: "Fresh data key unavailable",
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					if err := os.Remove(paths.DataKey); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name:       "wrong-disk-data-key",
				strategy:   bootstrap.ConnectExternal,
				withWAL:    true,
				wantErrSub: "Fresh connection secret unavailable",
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					wrongDiskKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xee}, 32))
					if err := os.WriteFile(paths.DataKey, []byte(wrongDiskKey+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name:       "wrong-inline-key-overrides-valid-disk-key",
				strategy:   bootstrap.ConnectExternal,
				withWAL:    true,
				inlineKey:  strings.Repeat("d", 64),
				wantErrSub: "Fresh connection secret unavailable",
				mutate:     func(t *testing.T, _ sqlite.InspectionPaths) {},
			},
			{
				name:      "mismatched-operation-identity",
				strategy:  bootstrap.ConnectExternal,
				withWAL:   false,
				wantErrIs: freshstore.ErrConflict,
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					db, err := sql.Open("sqlite", paths.Database)
					if err != nil {
						t.Fatal(err)
					}
					var raw string
					if err := db.QueryRow(`select value from settings where key = 'fresh_operation_v1'`).Scan(&raw); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					var op bootstrap.FreshOperation
					if err := json.Unmarshal([]byte(raw), &op); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					op.Identity.OperationID = bootstrap.OperationID("fresh-op-mismatch-end2end")
					op.Routing.OperationID = op.Identity.OperationID
					updated, err := json.Marshal(op)
					if err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if _, err := db.Exec(`update settings set value = ? where key = 'fresh_operation_v1'`, string(updated)); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					checkpointFreshMain(t, paths.Database)
				},
			},
			{
				name:       "independent-corrupt-adoption-ciphertext",
				strategy:   bootstrap.AdoptExisting,
				withWAL:    false,
				wantErrSub: "Fresh adoption snapshot unavailable",
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					// Keep manager_config_v1 sealed with the real key while sealing
					// fresh_adoption_v1 under a different key.
					otherRawKey, err := security.LoadExistingDataKey(strings.Repeat("8", 64), "")
					if err != nil {
						t.Fatal(err)
					}
					otherProtector, err := security.NewProtector(otherRawKey)
					if err != nil {
						t.Fatal(err)
					}
					sealedOther, err := otherProtector.ProtectString(`{"source":"other-key"}`)
					if err != nil {
						t.Fatal(err)
					}
					encoded, err := json.Marshal(sealedOther)
					if err != nil {
						t.Fatal(err)
					}
					db, err := sql.Open("sqlite", paths.Database)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`update settings set value = ? where key = 'fresh_adoption_v1'`, string(encoded)); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					checkpointFreshMain(t, paths.Database)
				},
			},
			{
				name:      "malformed-authority-extra-field-type",
				strategy:  bootstrap.ConnectExternal,
				withWAL:   false,
				wantErrIs: freshstore.ErrNotFresh,
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					db, err := sql.Open("sqlite", paths.Database)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`update settings set value = ? where key = 'fresh_authority_v1'`, `{"claimClosed":true,"claimGeneration":"bad"}`); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					checkpointFreshMain(t, paths.Database)
				},
			},
			{
				name:      "connect-external-with-unexpected-adoption-ciphertext",
				strategy:  bootstrap.ConnectExternal,
				withWAL:   false,
				wantErrIs: freshstore.ErrNotFresh,
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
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
					db, err := sql.Open("sqlite", paths.Database)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_adoption_v1', ?, 2)`, string(encoded)); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					checkpointFreshMain(t, paths.Database)
				},
			},
			{
				name:      "adopt-existing-destination-identity-mismatch",
				strategy:  bootstrap.AdoptExisting,
				withWAL:   false,
				wantErrIs: freshstore.ErrNotFresh,
				mutate: func(t *testing.T, paths sqlite.InspectionPaths) {
					rawKey, err := security.LoadExistingDataKey("", paths.DataKey)
					if err != nil {
						t.Fatal(err)
					}
					protector, err := security.NewProtector(rawKey)
					if err != nil {
						t.Fatal(err)
					}
					sealed, err := protector.ProtectString("completed-fresh-management-secret")
					if err != nil {
						t.Fatal(err)
					}
					cfgRaw, err := json.Marshal(model.ManagerConfig{
						CPAConnection: model.ManagerCPAConnectionConfig{
							CPABaseURL:    "https://wrong-destination.example",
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
					if _, err := db.Exec(`update settings set value = ? where key = 'manager_config_v1'`, string(cfgRaw)); err != nil {
						_ = db.Close()
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
					checkpointFreshMain(t, paths.Database)
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, paths, _ := seedCompletedFreshStoreForAdmission(t, tc.strategy, tc.withWAL)
				tc.mutate(t, paths)

				dbBefore := fileSHA256(t, paths.Database)
				var walBefore string
				if tc.withWAL {
					walBefore = fileSHA256(t, paths.Database+"-wal")
				}

				// 1. Assert legacypreflight.AdmitStartup declined the initialized-v2 fast path.
				admission, admitErr := legacypreflight.AdmitStartup(ctx, paths, legacypreflight.Options{
					FreshAdmission: true,
					DataKey:        tc.inlineKey,
				})
				if admitErr == nil && admission != nil {
					if admission.Report.Observed.History["migrations"] == "not-inspected" {
						_ = admission.Close()
						t.Fatalf("%s unexpectedly took initialized-v2 fast path", tc.name)
					}
					if err := admission.Close(); err != nil {
						t.Fatalf("close declined admission: %v", err)
					}
				}

				// 2. Assert final fresh.Open refuses writable startup and preserves DB/WAL bytes.
				opened, openErr := Open(ctx, paths, OpenOptions{DataKey: tc.inlineKey})
				if openErr == nil {
					if opened != nil {
						_ = opened.Close()
					}
					t.Fatalf("%s: fresh.Open unexpectedly succeeded on invalid Fresh state", tc.name)
				}
				if tc.wantErrIs != nil && !errors.Is(openErr, tc.wantErrIs) {
					t.Fatalf("%s: fresh.Open err = %v, want %v", tc.name, openErr, tc.wantErrIs)
				}
				if tc.wantErrSub != "" && !strings.Contains(openErr.Error(), tc.wantErrSub) {
					t.Fatalf("%s: fresh.Open err = %v, want substring %q", tc.name, openErr, tc.wantErrSub)
				}
				if after := fileSHA256(t, paths.Database); after != dbBefore {
					t.Fatalf("%s: refused fresh.Open modified database file", tc.name)
				}
				if tc.withWAL {
					if after := fileSHA256(t, paths.Database+"-wal"); after != walBefore {
						t.Fatalf("%s: refused fresh.Open modified WAL file", tc.name)
					}
				}
			})
		}
	})

	t.Run("config-groups-invalid-declines-fast-path-and-surfaces-damage-in-fresh-open", func(t *testing.T) {
		_, paths, _ := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, false)
		db, err := sql.Open("sqlite", paths.Database)
		if err != nil {
			t.Fatal(err)
		}
		damaged := `{"fields":{},"groups":{"retry":{"latest":"not-hex","operations":{}}}}`
		if _, err := db.Exec(`insert or replace into settings (key, value, updated_at_ms) values ('fresh_config_fields_v1', ?, 2)`, damaged); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		checkpointFreshMain(t, paths.Database)

		opened, err := Open(ctx, paths, OpenOptions{})
		if err != nil {
			t.Fatalf("fresh.Open with ConfigGroupsInvalid: %v", err)
		}
		defer opened.Close()
		if opened.Admission.Report.Observed.History["migrations"] == "not-inspected" {
			t.Fatalf("ConfigGroupsInvalid unexpectedly took initialized-v2 fast path")
		}
		if !opened.Record.ConfigGroupsInvalid {
			t.Fatal("fresh.Open lost ConfigGroupsInvalid flag")
		}
	})
}

func TestFreshOpenSingleWALScanAndDriftFailClosed(t *testing.T) {
	ctx := t.Context()

	t.Run("completed-fresh-wal-open-runs-single-wal-validation", func(t *testing.T) {
		dir, paths, fixture := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
		blockTempStaging(t, dir)

		var walScans atomic.Int64
		restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restore()

		opened, err := Open(ctx, paths, OpenOptions{})
		if err != nil {
			t.Fatalf("fresh.Open completed WAL: %v", err)
		}
		defer opened.Close()
		if walScans.Load() != 1 {
			t.Fatalf("completed fresh.Open WAL scans = %d, want 1", walScans.Load())
		}
		if opened.Admission.Report.Observed.History["migrations"] != "not-inspected" {
			t.Fatalf("expected fast path, got history=%v", opened.Admission.Report.Observed.History)
		}
		assertSealedFreshSecrets(t, opened, fixture)
		assertFreshWALRowPresent(t, opened.DB, "fresh_completed_wal_marker", "wal-present", "fresh-completed-wal-event")
	})

	t.Run("unfinished-fresh-wal-open-runs-single-wal-validation", func(t *testing.T) {
		dir := t.TempDir()
		paths := pathsFor(dir)
		opened, err := Open(ctx, paths, OpenOptions{Initialize: true, AdminKey: freshWALInPlaceAdminKey})
		if err != nil {
			t.Fatalf("initialize Fresh store: %v", err)
		}
		if err := opened.Close(); err != nil {
			t.Fatalf("close initialized Fresh store: %v", err)
		}
		checkpointFreshMain(t, paths.Database)
		runFreshWALFixture(t, nil, dir, freshWALFixtureModeRows, map[string]string{
			freshWALFixtureKeyEnv:   "fresh_unfinished_wal_marker",
			freshWALFixtureValueEnv: "wal-present",
			freshWALFixtureEventEnv: "fresh-unfinished-wal-event",
		})
		requirePendingWALWithoutSHM(t, paths.Database)
		blockTempStaging(t, dir)

		var walScans atomic.Int64
		restore := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restore()

		reopened, err := Open(ctx, paths, OpenOptions{})
		if err != nil {
			t.Fatalf("fresh.Open unfinished WAL: %v", err)
		}
		defer reopened.Close()
		if walScans.Load() != 1 {
			t.Fatalf("unfinished fresh.Open WAL scans = %d, want 1", walScans.Load())
		}
		if reopened.Admission.Report.Observed.History["migrations"] == "not-inspected" {
			t.Fatalf("unfinished Fresh store unexpectedly took fast path: %v", reopened.Admission.Report.Observed.History)
		}
		assertFreshWALRowPresent(t, reopened.DB, "fresh_unfinished_wal_marker", "wal-present", "fresh-unfinished-wal-event")
	})

	t.Run("same-size-restored-mtime-wal-corruption-between-admit-and-checkpoint-refused", func(t *testing.T) {
		dir, paths, _ := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
		blockTempStaging(t, dir)
		walPath := paths.Database + "-wal"
		testutil.PrepareDetectableRewrite(t, walPath, copyinmarker.ChangeStamp)
		origInfo, err := os.Lstat(walPath)
		if err != nil {
			t.Fatal(err)
		}
		origStamp, err := copyinmarker.ChangeStamp(walPath)
		if err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatal(err)
		}
		corruptBytes := append([]byte(nil), origBytes...)
		corruptBytes[32+16] ^= 0xff

		var walScans atomic.Int64
		restoreObserver := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restoreObserver()

		var hookErr error
		hook := func(dbPath string) {
			target := dbPath + "-wal"
			hookErr = testutil.ApplyDetectableRewrite(t, target, origStamp, func() error {
				f, openErr := os.OpenFile(target, os.O_WRONLY, 0)
				if openErr != nil {
					return openErr
				}
				_, writeErr := f.WriteAt(corruptBytes, 0)
				closeErr := f.Close()
				if writeErr != nil {
					return writeErr
				}
				if closeErr != nil {
					return closeErr
				}
				return os.Chtimes(target, origInfo.ModTime(), origInfo.ModTime())
			}, copyinmarker.ChangeStamp)
		}
		prevHook := beforeInspectCheckpoint.Swap(&hook)
		t.Cleanup(func() { beforeInspectCheckpoint.Store(prevHook) })

		opened, err := Open(ctx, paths, OpenOptions{})
		if hookErr != nil {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatalf("inject WAL corruption: %v", hookErr)
		}
		if err == nil {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatal("fresh.Open admitted WAL corrupted between AdmitStartup and inspectCheckpoint")
		}
		if !strings.Contains(err.Error(), "corrupt WAL frame") {
			t.Fatalf("unexpected error = %v, want corrupt WAL frame", err)
		}
		if walScans.Load() != 2 {
			t.Fatalf("expected witness invalidation to force 2nd WAL scan, got walScans=%d", walScans.Load())
		}
	})

	t.Run("witnessed-wal-deleted-or-truncated-between-admit-and-checkpoint-refused", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			truncate bool
		}{
			{name: "deleted-wal", truncate: false},
			{name: "truncated-wal", truncate: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir, paths, _ := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
				blockTempStaging(t, dir)
				var hookErr error
				hook := func(dbPath string) {
					if tc.truncate {
						hookErr = os.Truncate(dbPath+"-wal", 0)
					} else {
						hookErr = os.Remove(dbPath + "-wal")
					}
				}
				prevHook := beforeInspectCheckpoint.Swap(&hook)
				t.Cleanup(func() { beforeInspectCheckpoint.Store(prevHook) })

				opened, err := Open(ctx, paths, OpenOptions{})
				if hookErr != nil {
					if opened != nil {
						_ = opened.Close()
					}
					t.Fatalf("mutate WAL (%s): %v", tc.name, hookErr)
				}
				if err == nil {
					if opened != nil {
						_ = opened.Close()
					}
					t.Fatalf("fresh.Open (%s) proceeded to writable startup after witnessed WAL disappeared", tc.name)
				}
				if !strings.Contains(err.Error(), "WAL disappeared after startup admission") {
					t.Fatalf("unexpected error (%s) = %v", tc.name, err)
				}
			})
		}
	})

	t.Run("same-size-restored-mtime-wal-corruption-during-checkpoint-open-refused", func(t *testing.T) {
		dir, paths, _ := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
		blockTempStaging(t, dir)
		walPath := paths.Database + "-wal"
		testutil.PrepareDetectableRewrite(t, walPath, copyinmarker.ChangeStamp)
		origInfo, err := os.Lstat(walPath)
		if err != nil {
			t.Fatal(err)
		}
		origStamp, err := copyinmarker.ChangeStamp(walPath)
		if err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatal(err)
		}
		corruptBytes := append([]byte(nil), origBytes...)
		corruptBytes[32+16] ^= 0xff

		var hookErr error
		hook := func(dbPath string) {
			target := dbPath + "-wal"
			hookErr = testutil.ApplyDetectableRewrite(t, target, origStamp, func() error {
				f, openErr := os.OpenFile(target, os.O_WRONLY, 0)
				if openErr != nil {
					return openErr
				}
				_, writeErr := f.WriteAt(corruptBytes, 0)
				closeErr := f.Close()
				if writeErr != nil {
					return writeErr
				}
				if closeErr != nil {
					return closeErr
				}
				return os.Chtimes(target, origInfo.ModTime(), origInfo.ModTime())
			}, copyinmarker.ChangeStamp)
		}
		prevHook := beforeCheckpointPostCloseCheck.Swap(&hook)
		t.Cleanup(func() { beforeCheckpointPostCloseCheck.Store(prevHook) })

		opened, err := Open(ctx, paths, OpenOptions{})
		if hookErr != nil {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatalf("inject mid-checkpoint WAL corruption: %v", hookErr)
		}
		if err == nil {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatal("fresh.Open admitted WAL corrupted during checkpoint inspection")
		}
		if !strings.Contains(err.Error(), "Fresh database changed during checkpoint inspection") {
			t.Fatalf("unexpected error = %v, want Fresh database changed during checkpoint inspection", err)
		}
	})

	t.Run("unavailable-change-stamp-never-skips-checkpoint-wal-validation", func(t *testing.T) {
		_, paths, _ := seedCompletedFreshStoreForAdmission(t, bootstrap.ConnectExternal, true)
		var walScans atomic.Int64
		restoreObserver := sqlite.SetWALHeaderValidationObserverForTest(func() { walScans.Add(1) })
		defer restoreObserver()
		restoreStamps := sqlite.SetFileChangeStampResolverForTest(
			func(string, os.FileInfo) (string, bool) { return "", false },
			func(*os.File, os.FileInfo) (string, bool) { return "", false },
		)
		defer restoreStamps()

		opened, err := Open(ctx, paths, OpenOptions{})
		if err != nil {
			t.Fatalf("fresh.Open without change stamps: %v", err)
		}
		defer opened.Close()
		if opened.Admission.Report.Observed.Consistency != "manager-fenced-recovery-copy" {
			t.Fatalf("expected fail-closed recovery-copy path without change stamps, got %q", opened.Admission.Report.Observed.Consistency)
		}
		if walScans.Load() < 2 {
			t.Fatalf("expected fail-closed WAL re-validation when change stamps unavailable, got walScans=%d", walScans.Load())
		}
	})
}
