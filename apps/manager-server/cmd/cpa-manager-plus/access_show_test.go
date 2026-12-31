package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	settingrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/fresh"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshrouting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
)

func runAccessForTest(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runAccess(t.Context(), args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func newSyntheticIngressControlServer(t *testing.T, current *atomic.Value) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != freshrouting.InternalPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		val := current.Load()
		state, ok := val.(freshrouting.State)
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	}))
	t.Cleanup(server.Close)
	return server
}

func seedSyntheticUpgradeStore(
	t *testing.T,
	stage model.UpgradeStage,
	targetMode string,
	controlBasePath string,
	inferenceBasePath string,
	routingCommitted bool,
	inferenceCommitted bool,
	rawExternalURL string,
) (string, *sql.DB, *security.Protector) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	keyBytes, _, err := security.LoadOrCreateDataKey("", filepath.Join(dir, ".data.key"))
	if err != nil {
		t.Fatal(err)
	}
	protector, err := security.NewProtector(keyBytes)
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	cred, err := security.NewAdminCredential("cpamp_SyntheticAdmin0123456789!", "upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if err := settingrepo.New(db).SaveAdminCredential(ctx, cred); err != nil {
		t.Fatal(err)
	}

	fpr := "sha256:" + strings.Repeat("b", 64)
	manifest := "sha256:" + strings.Repeat("c", 64)
	domains := []string{model.UpgradeDomainSourceCopy, model.UpgradeDomainCPAConfig}
	initialStage := model.UpgradeStageCPAImport
	if targetMode == model.UpgradeTargetExternal {
		domains = []string{model.UpgradeDomainSourceCopy, model.UpgradeDomainIdentity, model.UpgradeDomainCPAConfig}
		initialStage = model.UpgradeStageExternalConnect
	}
	if stage != model.UpgradeStageComplete {
		initialStage = stage
	}

	repo := upgradeoperation.New(db)
	if err := repo.Put(ctx, model.UpgradeOperation{
		Stage:                      initialStage,
		LastForwardStage:           initialStage,
		DomainsDone:                domains,
		SourceKind:                 legacypreflight.SourceKindUpgradedLegacy,
		SourceVersion:              "v1.14.4",
		SourceRoot:                 filepath.Join(dir, "legacy"),
		SourceFingerprintBefore:    fpr,
		SourceFingerprintAfter:     fpr,
		BackupManifestSHA256:       manifest,
		Reconciliation:             json.RawMessage(`{"ok":true}`),
		ControlBasePath:            controlBasePath,
		InferenceBasePath:          inferenceBasePath,
		SharedEntry:                controlBasePath != "" && controlBasePath == inferenceBasePath,
		SuggestedControlBasePath:   "/suggestedcontrol",
		SuggestedInferenceBasePath: "/suggestedinference",
		CreatedAtMS:                1000,
		UpdatedAtMS:                1000,
	}); err != nil {
		t.Fatal(err)
	}

	var extIdentity string
	if targetMode == model.UpgradeTargetExternal && rawExternalURL != "" {
		normURL, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(rawExternalURL))
		if err != nil {
			t.Fatal(err)
		}
		canonURL, err := identity.CanonicalExternalURL(normURL)
		if err != nil {
			t.Fatal(err)
		}
		extIdentity = freshkeyapply.ExternalIdentity(canonURL)
		sealedKey, err := protector.ProtectString(strings.Repeat("a", 64))
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := upgradeoperation.RecordExternalBindingTx(ctx, tx, upgradeoperation.ExternalBinding{
			BaseURL:       rawExternalURL,
			Identity:      extIdentity,
			Generation:    extIdentity,
			ManagementKey: sealedKey,
			ObservedAtMS:  2000,
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	if stage == model.UpgradeStageComplete {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		verif := model.UpgradeVerification{
			TargetMode:        targetMode,
			SourceFingerprint: fpr,
			Domains:           domains,
			ObservedAtMS:      2001,
		}
		if targetMode == model.UpgradeTargetExternal {
			verif.BindingIdentity = extIdentity
			verif.BindingGeneration = extIdentity
			verif.BindingObservedAtMS = 2000
		}
		if _, err := upgradeoperation.RecordCompletionTx(ctx, tx, verif); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if !routingCommitted || !inferenceCommitted {
			if _, err := db.ExecContext(
				ctx,
				`update upgrade_operations set routing_committed = ?, inference_committed = ? where id = 1`,
				routingCommitted,
				inferenceCommitted,
			); err != nil {
				t.Fatal(err)
			}
		}
	}

	return dbPath, db, protector
}

func seedSettingsConnectionRows(
	t *testing.T,
	db *sql.DB,
	managerCfg *model.ManagerConfig,
	setupCfg *model.Setup,
) {
	t.Helper()
	if _, err := db.Exec(`delete from settings where key in ('manager_config_v1', 'setup')`); err != nil {
		t.Fatal(err)
	}
	if managerCfg != nil {
		raw, err := json.Marshal(*managerCfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into settings (key, value, updated_at_ms) values ('manager_config_v1', ?, 1)`, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if setupCfg != nil {
		raw, err := json.Marshal(*setupCfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into settings (key, value, updated_at_ms) values ('setup', ?, 1)`, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAccessShowSavedVsActiveAndFullIngressEquality(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	var ingressState atomic.Value
	ingress := newSyntheticIngressControlServer(t, &ingressState)
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", ingress.URL)

	// 1. Fresh store without any saved prefix reports the unconfigured guidance.
	unroutedDir := t.TempDir()
	unroutedDB := filepath.Join(unroutedDir, "manager.sqlite")
	unroutedPaths := legacypreflight.DefaultPaths(unroutedDB)
	unroutedPaths.Config = filepath.Join(unroutedDir, "config.json")
	openedUnrouted, err := fresh.Open(t.Context(), unroutedPaths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = openedUnrouted.Close() })
	stdout, _, err := runAccessForTest(t, "show", "--db-path", unroutedDB)
	if err != nil {
		t.Fatalf("unrouted access show failed: %v", err)
	}
	if strings.TrimSpace(stdout) != "Routing: no saved management prefix; finish installation or upgrade first." {
		t.Fatalf("unexpected unrouted output: %q", stdout)
	}

	// 2. Fresh store with draft prefixes only is reported as saved, never active.
	draftStore := freshstore.New(openedUnrouted.DB)
	if _, err := draftStore.Update(t.Context(), openedUnrouted.Record.Operation.Identity, openedUnrouted.Record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.DraftControlBasePath = "/draft-admin"
		r.Operation.Routing.DraftInferenceBasePath = "/draft-api"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runAccessForTest(t, "show", "--db-path", unroutedDB)
	if err != nil {
		t.Fatalf("draft access show failed: %v", err)
	}
	if !strings.Contains(stdout, "Management routing: saved; not confirmed active\nManagement console: /draft-admin\nManagement API base: /draft-admin/api/v2\n") ||
		!strings.Contains(stdout, "Inference routing: saved; not confirmed active\nInference base: /draft-api\n") {
		t.Fatalf("unexpected draft output:\n%s", stdout)
	}

	// 3. Committed Managed Upgrade store: test saved vs active and full Ingress State equality.
	upgDBPath, upgDB, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/upg-console",
		"/upg-inference",
		true,
		true,
		"",
	)
	expectedSaved, err := readSavedAccessRoutes(t.Context(), upgDB)
	if err != nil || expectedSaved.committed == nil {
		t.Fatalf("readSavedAccessRoutes(Managed complete): saved=%+v err=%v", expectedSaved, err)
	}
	committedState := *expectedSaved.committed

	// Before Ingress has any state (503), both routes are saved; not confirmed active.
	stdout, _, err = runAccessForTest(t, "show", "--db-path", upgDBPath)
	if err != nil {
		t.Fatalf("saved-only access show failed: %v", err)
	}
	if !strings.Contains(stdout, "Management routing: saved; not confirmed active\n") ||
		!strings.Contains(stdout, "Inference routing: saved; not confirmed active\n") {
		t.Fatalf("expected saved; not confirmed active when Ingress is 503:\n%s", stdout)
	}

	// Exact match across all State fields reports active in Ingress for both routes.
	ingressState.Store(committedState)
	stdout, _, err = runAccessForTest(t, "show", "--db-path", upgDBPath)
	if err != nil {
		t.Fatalf("active access show failed: %v", err)
	}
	if !strings.Contains(stdout, "Management routing: active in Ingress\nManagement console: /upg-console\nManagement API base: /upg-console/api/v2\n") ||
		!strings.Contains(stdout, "Inference routing: active in Ingress\nInference base: /upg-inference\n") {
		t.Fatalf("expected active in Ingress on exact State match:\n%s", stdout)
	}

	// Any single field difference in freshrouting.State must fail full equality and report saved; not confirmed active.
	for _, tc := range []struct {
		name   string
		mutate func(*freshrouting.State)
	}{
		{"installation-id-mismatch", func(s *freshrouting.State) { s.InstallationID = "upgrade:other-installation" }},
		{"generation-mismatch", func(s *freshrouting.State) { s.Generation = "other-generation" }},
		{"operation-id-mismatch", func(s *freshrouting.State) { s.OperationID = "upgrade-operation:other" }},
		{"revision-mismatch", func(s *freshrouting.State) { s.Revision = committedState.Revision + 1 }},
		{"target-mismatch", func(s *freshrouting.State) { s.Target = "/other-console" }},
		{"inference-target-mismatch", func(s *freshrouting.State) { s.InferenceTarget = "/other-inference" }},
		{"shared-entry-mismatch", func(s *freshrouting.State) { s.SharedEntry = !committedState.SharedEntry }},
		{"committed-false-mismatch", func(s *freshrouting.State) { s.Committed = false }},
		{"inference-committed-mismatch", func(s *freshrouting.State) { s.InferenceCommitted = !committedState.InferenceCommitted }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mismatched := committedState
			tc.mutate(&mismatched)
			ingressState.Store(mismatched)
			out, _, err := runAccessForTest(t, "show", "--db-path", upgDBPath)
			if err != nil {
				t.Fatalf("access show on %s failed: %v", tc.name, err)
			}
			if strings.Contains(out, "active in Ingress") ||
				!strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
				!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
				t.Fatalf("%s unexpectedly confirmed active routing:\n%s", tc.name, out)
			}
		})
	}

	// 4. Staged uncommitted inference on a completed Managed upgrade keeps Management active
	// when Ingress matches the control-only committed state, while Inference stays saved; not confirmed active.
	stagedDBPath, stagedDB, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/staged-console",
		"/staged-inference",
		true,
		false,
		"",
	)
	stagedSaved, err := readSavedAccessRoutes(t.Context(), stagedDB)
	if err != nil || stagedSaved.committed == nil {
		t.Fatalf("readSavedAccessRoutes(staged inference): saved=%+v err=%v", stagedSaved, err)
	}
	ingressState.Store(*stagedSaved.committed)
	stdout, _, err = runAccessForTest(t, "show", "--db-path", stagedDBPath)
	if err != nil {
		t.Fatalf("staged inference access show failed: %v", err)
	}
	if !strings.Contains(stdout, "Management routing: active in Ingress\n") ||
		!strings.Contains(stdout, "Inference routing: saved; not confirmed active\nInference base: /staged-inference\n") {
		t.Fatalf("staged uncommitted inference should not report active in Ingress:\n%s", stdout)
	}
}

func TestAccessShowOriginValidationAndRedaction(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/cpamp-console",
		"/cpamp-inference",
		true,
		true,
		"",
	)

	// Valid origin normalizes trailing slash and prepends to console, API, and inference paths.
	stdout, stderr, err := runAccessForTest(t, "show", "--db-path", dbPath, "--origin", "https://cpamp.example.com:8443/")
	if err != nil || stderr != "" {
		t.Fatalf("valid --origin failed: err=%v stderr=%q", err, stderr)
	}
	for _, want := range []string{
		"Management console: https://cpamp.example.com:8443/cpamp-console\n",
		"Management API base: https://cpamp.example.com:8443/cpamp-console/api/v2\n",
		"Inference base: https://cpamp.example.com:8443/cpamp-inference\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "These are paths.") {
		t.Fatalf("output with explicit --origin should not print raw-path hint:\n%s", stdout)
	}

	// Untrusted origins carrying credentials, query parameters, fragments, paths, or non-HTTP(S) schemes
	// must fail closed without echoing the untrusted input or secret.
	const secretMarker = "sensitive-origin-credential-value"
	for _, invalidOrigin := range []string{
		"https://operator:" + secretMarker + "@cpamp.example.com",
		"https://" + secretMarker + "@cpamp.example.com",
		"https://cpamp.example.com?token=" + secretMarker,
		"https://cpamp.example.com#" + secretMarker,
		"https://cpamp.example.com/" + secretMarker,
		"ftp://cpamp.example.com/" + secretMarker,
		"https://cpamp.example.com:0",
		"https://cpamp.example.com:65536",
		"https://cpamp.example.com:99999",
		"https://cpamp.example.com:-1",
		"https://cpamp.example.com:+80",
		"https://cpamp.example.com:",
		"http://[::1]:0",
		"http://[::1]:65536",
		"http://[::1]:-1",
	} {
		t.Run(invalidOrigin, func(t *testing.T) {
			out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath, "--origin", invalidOrigin)
			if err == nil {
				t.Fatalf("invalid origin %q unexpectedly succeeded", invalidOrigin)
			}
			combined := out + "\n" + errOut + "\n" + err.Error()
			if strings.Contains(combined, secretMarker) || strings.Contains(combined, "cpamp.example.com") || strings.Contains(combined, "[::1]") || strings.Contains(combined, "65536") || strings.Contains(combined, "99999") {
				t.Fatalf("invalid origin leaked untrusted value in output/error: %q", combined)
			}

			t.Setenv("CPAMP_PUBLIC_ORIGIN", invalidOrigin)
			outEnv, errOutEnv, errEnv := runAccessForTest(t, "show", "--db-path", dbPath)
			if errEnv == nil {
				t.Fatalf("invalid CPAMP_PUBLIC_ORIGIN %q unexpectedly succeeded", invalidOrigin)
			}
			combinedEnv := outEnv + "\n" + errOutEnv + "\n" + errEnv.Error()
			if strings.Contains(combinedEnv, secretMarker) || strings.Contains(combinedEnv, "cpamp.example.com") || strings.Contains(combinedEnv, "[::1]") || strings.Contains(combinedEnv, "65536") || strings.Contains(combinedEnv, "99999") {
				t.Fatalf("invalid CPAMP_PUBLIC_ORIGIN leaked untrusted value in output/error: %q", combinedEnv)
			}
		})
	}

	for _, validPortOrigin := range []string{
		"http://cpamp.example.com:1",
		"https://cpamp.example.com:65535",
		"http://[::1]:18317",
	} {
		t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath, "--origin", validPortOrigin)
		if err != nil || errOut != "" {
			t.Fatalf("valid port origin %q failed: err=%v stderr=%q", validPortOrigin, err, errOut)
		}
		if !strings.Contains(out, "Management console: "+validPortOrigin+"/cpamp-console\n") {
			t.Fatalf("missing expected console URL for %q in:\n%s", validPortOrigin, out)
		}
	}
}

func TestAccessShowFencesExternalURLAgainstCurrentPersistedAuthority(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	const historicRawURL = "https://EXTERNAL-HISTORIC.example:8443/custom/"
	const historicCanonicalURL = "https://external-historic.example:8443/custom"
	const driftedURL = "https://external-current-drifted.example:8443/custom"
	const fallbackLine = "External CPA: use the directly reachable CPA address; no local inference prefix."

	t.Run("upgrade-external-authority-and-drift-matrix", func(t *testing.T) {
		dbPath, db, protector := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetExternal,
			"/ext-console",
			"",
			true,
			false,
			historicRawURL,
		)
		sealedKey, err := protector.ProtectString(strings.Repeat("k", 64))
		if err != nil {
			t.Fatal(err)
		}
		otherSealedKey, err := protector.ProtectString(strings.Repeat("m", 64))
		if err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name       string
			managerCfg *model.ManagerConfig
			setupCfg   *model.Setup
			wantURL    string
		}{
			{
				name:    "no-persisted-connection-authority-does-not-present-historic-address",
				wantURL: "",
			},
			{
				name: "empty-persisted-connection-rows-do-not-present-historic-address",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{},
				},
				setupCfg: &model.Setup{},
				wantURL:  "",
			},
			{
				name: "complete-manager-authority-matches-and-ignores-leftover-setup",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL:    "https://external-historic.example:8443/custom/",
						ManagementKey: sealedKey,
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: driftedURL,
					ManagementKey:  otherSealedKey,
				},
				wantURL: historicCanonicalURL,
			},
			{
				name: "complete-setup-authority-matches-when-manager-absent",
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicRawURL,
					ManagementKey:  sealedKey,
				},
				wantURL: historicCanonicalURL,
			},
			{
				name: "partial-manager-matching-url-repaired-by-complete-setup",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL: historicCanonicalURL,
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  sealedKey,
				},
				wantURL: historicCanonicalURL,
			},
			{
				name: "complete-manager-authority-drifted-hides-historic-and-drifted-addresses",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL:    driftedURL,
						ManagementKey: sealedKey,
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  sealedKey,
				},
				wantURL: "",
			},
			{
				name: "setup-authority-drifted-hides-historic-and-drifted-addresses",
				setupCfg: &model.Setup{
					CPAUpstreamURL: driftedURL,
					ManagementKey:  sealedKey,
				},
				wantURL: "",
			},
			{
				name: "partial-manager-url-conflict-with-setup-fails-closed",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL: driftedURL,
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  sealedKey,
				},
				wantURL: "",
			},
			{
				name: "partial-manager-key-conflict-with-setup-fails-closed",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						ManagementKey: otherSealedKey,
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  sealedKey,
				},
				wantURL: "",
			},
			{
				name: "partial-manager-url-without-any-credential-fails-closed",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL: historicCanonicalURL,
					},
				},
				wantURL: "",
			},
			{
				name: "unsealed-manager-credential-envelope-fails-closed",
				managerCfg: &model.ManagerConfig{
					CPAConnection: model.ManagerCPAConnectionConfig{
						CPABaseURL:    historicCanonicalURL,
						ManagementKey: "plaintext-unsealed-secret",
					},
				},
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  sealedKey,
				},
				wantURL: "",
			},
			{
				name: "unsealed-setup-credential-envelope-fails-closed",
				setupCfg: &model.Setup{
					CPAUpstreamURL: historicCanonicalURL,
					ManagementKey:  "enc:v1:corrupted-envelope",
				},
				wantURL: "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				seedSettingsConnectionRows(t, db, tc.managerCfg, tc.setupCfg)
				out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
				if err != nil {
					t.Fatalf("access show failed: %v", err)
				}
				if tc.wantURL != "" {
					wantLine := "Configured External CPA base (direct): " + tc.wantURL + "\n"
					if !strings.Contains(out, wantLine) || strings.Contains(out, driftedURL) {
						t.Fatalf("expected %q in output, got:\n%s", wantLine, out)
					}
					return
				}
				if strings.Contains(out, historicCanonicalURL) ||
					strings.Contains(out, "external-historic.example") ||
					strings.Contains(out, driftedURL) ||
					strings.Contains(out, "Configured External CPA base") ||
					!strings.Contains(out, fallbackLine) {
					t.Fatalf("expected fenced fallback without historic or drifted External URL, got:\n%s", out)
				}
			})
		}

		t.Run("binding-row-drift-fails-closed-even-with-complete-settings-authority", func(t *testing.T) {
			seedSettingsConnectionRows(t, db, &model.ManagerConfig{
				CPAConnection: model.ManagerCPAConnectionConfig{
					CPABaseURL:    historicCanonicalURL,
					ManagementKey: sealedKey,
				},
			}, nil)
			if _, err := db.Exec(`update upgrade_external_connect set base_url = ? where id = 1`, driftedURL); err != nil {
				t.Fatal(err)
			}
			out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
			if err != nil {
				t.Fatalf("access show failed: %v", err)
			}
			if strings.Contains(out, historicCanonicalURL) ||
				strings.Contains(out, driftedURL) ||
				strings.Contains(out, "Configured External CPA base") ||
				!strings.Contains(out, fallbackLine) {
				t.Fatalf("expected fenced fallback on binding base_url drift, got:\n%s", out)
			}
		})
	})

	t.Run("fresh-connect-external-authority-and-drift", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "manager.sqlite")
		paths := legacypreflight.DefaultPaths(dbPath)
		paths.Config = filepath.Join(dir, "config.json")
		opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = opened.Close() })

		const freshExternalURL = "https://fresh-external.example:8443/v8"
		sealedKey, err := opened.Protector.ProtectString(strings.Repeat("f", 64))
		if err != nil {
			t.Fatal(err)
		}
		fStore := freshstore.New(opened.DB)
		if _, err := fStore.Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(r *freshstore.Record) error {
			r.Operation.Routing.OperationID = r.Operation.Identity.OperationID
			r.Operation.Routing.Revision = 1
			r.Operation.Routing.Target = "/fresh-ext-admin"
			r.Operation.Routing.Stage = bootstrap.PrefixCommitted
			r.Operation.Routing.Committed = true
			r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
				Strategy:         bootstrap.ConnectExternal,
				Stage:            "committed",
				TargetIdentity:   freshkeyapply.ExternalIdentity(freshExternalURL),
				TargetGeneration: 1,
			}
			r.Operation.ProductComplete = true
			r.Connection = &model.ManagerCPAConnectionConfig{
				CPABaseURL:    freshExternalURL,
				ManagementKey: sealedKey,
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err != nil {
			t.Fatalf("fresh external access show failed: %v", err)
		}
		if !strings.Contains(out, "Configured External CPA base (direct): "+freshExternalURL+"\n") {
			t.Fatalf("expected configured Fresh External URL, got:\n%s", out)
		}

		// Drift persisted manager_config_v1 connection after completion: neither historic nor drifted URL may be presented.
		enabled := true
		driftedRaw, err := json.Marshal(model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    driftedURL,
				ManagementKey: sealedKey,
			},
			Collector: model.ManagerCollectorConfig{Enabled: &enabled},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := opened.DB.Exec(`update settings set value = ? where key = 'manager_config_v1'`, string(driftedRaw)); err != nil {
			t.Fatal(err)
		}
		outDrifted, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err != nil {
			t.Fatalf("fresh external drifted access show failed: %v", err)
		}
		if strings.Contains(outDrifted, freshExternalURL) ||
			strings.Contains(outDrifted, driftedURL) ||
			strings.Contains(outDrifted, "Configured External CPA base") ||
			!strings.Contains(outDrifted, fallbackLine) {
			t.Fatalf("expected fenced fallback on Fresh External connection drift, got:\n%s", outDrifted)
		}
	})
}

func TestAccessShowSignalCancellationCleansUpSnapshot(t *testing.T) {
	if os.Getenv("CPAMP_TEST_ACCESS_SHOW_SIGNAL_CHILD") == "1" {
		dbPath := os.Getenv("CPAMP_TEST_ACCESS_SHOW_DB")
		if notifyURL := os.Getenv("CPAMP_TEST_ACCESS_SHOW_OPEN_NOTIFY_URL"); notifyURL != "" {
			orig := accessShowOpenSnapshot
			accessShowOpenSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
				snap, err := orig(ctx, path, scratch)
				if err != nil {
					return nil, err
				}
				req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, notifyURL, nil)
				if reqErr == nil {
					if resp, doErr := http.DefaultClient.Do(req); doErr == nil {
						_ = resp.Body.Close()
					}
				}
				<-ctx.Done()
				return snap, nil
			}
			defer func() { accessShowOpenSnapshot = orig }()
		}
		var stdout, stderr bytes.Buffer
		_ = runAccess(context.Background(), []string{"show", "--db-path", dbPath}, &stdout, &stderr)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/sig-console",
		"/sig-inference",
		true,
		true,
		"",
	)

	for _, tc := range []struct {
		name string
		sig  os.Signal
	}{
		{name: "SIGTERM", sig: syscall.SIGTERM},
		{name: "SIGINT", sig: os.Interrupt},
	} {
		t.Run(tc.name+"/during_active_snapshot", func(t *testing.T) {
			scratchDir := t.TempDir()
			snapshotOpened := make(chan struct{})
			var openedOnce sync.Once
			notifySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				openedOnce.Do(func() { close(snapshotOpened) })
				w.WriteHeader(http.StatusOK)
			}))
			defer notifySrv.Close()

			cmd := exec.Command(exe, "-test.run=^TestAccessShowSignalCancellationCleansUpSnapshot$")
			cmd.Env = append(
				os.Environ(),
				"CPAMP_TEST_ACCESS_SHOW_SIGNAL_CHILD=1",
				"CPAMP_TEST_ACCESS_SHOW_DB="+dbPath,
				"CPAMP_TEST_ACCESS_SHOW_OPEN_NOTIFY_URL="+notifySrv.URL,
				"CPAMP_INGRESS_CONTROL_URL=http://127.0.0.1:1",
				"CPAMP_PUBLIC_ORIGIN=",
				"TMPDIR="+scratchDir,
			)
			var childOut bytes.Buffer
			cmd.Stdout = &childOut
			cmd.Stderr = &childOut
			if startErr := cmd.Start(); startErr != nil {
				t.Fatalf("start child: %v", startErr)
			}

			select {
			case <-snapshotOpened:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
				t.Fatalf("child did not open snapshot in time; output:\n%s", childOut.String())
			}

			countSnapshotDirs := func() int {
				t.Helper()
				entries, readErr := os.ReadDir(scratchDir)
				if readErr != nil {
					t.Fatalf("read scratch dir: %v", readErr)
				}
				n := 0
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), "cpamp-") {
						n++
					}
				}
				return n
			}
			if countSnapshotDirs() == 0 {
				t.Fatalf("expected active temporary snapshot directory inside TMPDIR %s", scratchDir)
			}
			signaledAt := time.Now()
			if sigErr := cmd.Process.Signal(tc.sig); sigErr != nil {
				t.Fatalf("signal child (%s): %v", tc.name, sigErr)
			}
			waitDone := make(chan error, 1)
			go func() { waitDone <- cmd.Wait() }()
			select {
			case waitErr := <-waitDone:
				if waitErr != nil {
					t.Fatalf("child exited with error on %s (expected clean signal-canceled return): %v\noutput:\n%s", tc.name, waitErr, childOut.String())
				}
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("child did not exit promptly after %s", tc.name)
			}
			if elapsed := time.Since(signaledAt); elapsed >= 1500*time.Millisecond {
				t.Fatalf("signal cancellation took %s, expected prompt cancellation well below 2s timeout", elapsed)
			}

			if leaked := countSnapshotDirs(); leaked != 0 {
				t.Fatalf("temporary snapshot directories leaked (%d) in %s after %s", leaked, scratchDir, tc.name)
			}
		})

		t.Run(tc.name+"/during_ingress_inspect", func(t *testing.T) {
			scratchDir := t.TempDir()
			inspectEntered := make(chan struct{})
			unblockServer := make(chan struct{})
			var enteredOnce sync.Once
			blockingIngress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				enteredOnce.Do(func() { close(inspectEntered) })
				select {
				case <-r.Context().Done():
				case <-unblockServer:
				}
			}))
			defer func() {
				close(unblockServer)
				blockingIngress.Close()
			}()

			cmd := exec.Command(exe, "-test.run=^TestAccessShowSignalCancellationCleansUpSnapshot$")
			cmd.Env = append(
				os.Environ(),
				"CPAMP_TEST_ACCESS_SHOW_SIGNAL_CHILD=1",
				"CPAMP_TEST_ACCESS_SHOW_DB="+dbPath,
				"CPAMP_INGRESS_CONTROL_URL="+blockingIngress.URL,
				"CPAMP_PUBLIC_ORIGIN=",
				"TMPDIR="+scratchDir,
			)
			var childOut bytes.Buffer
			cmd.Stdout = &childOut
			cmd.Stderr = &childOut
			if startErr := cmd.Start(); startErr != nil {
				t.Fatalf("start child: %v", startErr)
			}

			select {
			case <-inspectEntered:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
				t.Fatalf("child did not reach Ingress inspect; output:\n%s", childOut.String())
			}

			countSnapshotDirs := func() int {
				t.Helper()
				entries, readErr := os.ReadDir(scratchDir)
				if readErr != nil {
					t.Fatalf("read scratch dir: %v", readErr)
				}
				n := 0
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), "cpamp-") {
						n++
					}
				}
				return n
			}
			// WithSnapshotRetry verifies and closes the snapshot before contacting Ingress.
			if active := countSnapshotDirs(); active != 0 {
				t.Fatalf("expected snapshot directory to be closed before Ingress inspect, found %d in %s", active, scratchDir)
			}
			signaledAt := time.Now()
			if sigErr := cmd.Process.Signal(tc.sig); sigErr != nil {
				t.Fatalf("signal child (%s): %v", tc.name, sigErr)
			}
			waitDone := make(chan error, 1)
			go func() { waitDone <- cmd.Wait() }()
			select {
			case waitErr := <-waitDone:
				if waitErr != nil {
					t.Fatalf("child exited with error on %s (expected clean signal-canceled return): %v\noutput:\n%s", tc.name, waitErr, childOut.String())
				}
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("child did not exit promptly after %s", tc.name)
			}
			if elapsed := time.Since(signaledAt); elapsed >= 1500*time.Millisecond {
				t.Fatalf("signal cancellation took %s, expected prompt cancellation well below 2s inspect timeout", elapsed)
			}

			if leaked := countSnapshotDirs(); leaked != 0 {
				t.Fatalf("temporary snapshot directories leaked (%d) in %s after %s", leaked, scratchDir, tc.name)
			}
		})
	}
}

func TestAccessShowMissingDatabaseReportsInitializationGuidance(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	missing := filepath.Join(t.TempDir(), "not-initialized", "usage.sqlite")

	out, _, err := runAccessForTest(t, "show", "--db-path", missing)
	if err == nil {
		t.Fatalf("expected runAccess to reject a missing database; stdout:\n%s", out)
	}
	want := "no Manager database found at " + missing +
		`; run "cpamp initialize" to start a new installation or specify --db-path`
	if err.Error() != want {
		t.Fatalf("unexpected error = %q, want %q", err.Error(), want)
	}
	if out != "" {
		t.Fatalf("expected empty stdout for missing database, got:\n%s", out)
	}
	if _, statErr := os.Lstat(missing); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("access show must not create the missing database, stat err = %v", statErr)
	}
}

func TestRunAccessRetriesAndRejectsOnSnapshotCloseDrift(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	buildWALFreeDBBytes := func(t *testing.T, controlPath, inferencePath string) []byte {
		t.Helper()
		srcPath, db, _ := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetManaged,
			controlPath,
			inferencePath,
			true,
			true,
			"",
		)
		if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode=DELETE`); err != nil {
			t.Fatalf("checkpoint and switch journal mode: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close seeded db: %v", err)
		}
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("read seeded db bytes: %v", err)
		}
		return raw
	}

	replaceAtomically := func(t *testing.T, dstPath string, content []byte, seq int32) {
		t.Helper()
		tmpPath := filepath.Join(filepath.Dir(dstPath), "swap-"+strings.Repeat("x", int(seq))+".tmp")
		if err := os.WriteFile(tmpPath, content, 0o600); err != nil {
			t.Fatalf("write replacement db: %v", err)
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			t.Fatalf("rename replacement db: %v", err)
		}
	}

	staleBytes := buildWALFreeDBBytes(t, "/stale-console", "/stale-inference")
	updatedBytes := buildWALFreeDBBytes(t, "/updated-console", "/updated-inference")

	t.Run("transient_drift_after_open_retries_and_prints_updated_routes", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		if err := os.WriteFile(dbPath, staleBytes, 0o600); err != nil {
			t.Fatalf("seed target db: %v", err)
		}
		if err := os.WriteFile(dbPath+".manager.lock", nil, 0o600); err != nil {
			t.Fatalf("seed manager lock: %v", err)
		}

		origOpener := accessShowOpenSnapshot
		var attempts atomic.Int32
		accessShowOpenSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			attempt := attempts.Add(1)
			snap, err := origOpener(ctx, path, scratch)
			if err != nil {
				return nil, err
			}
			if !snap.Immutable() {
				_ = snap.Close()
				t.Fatalf("attempt %d: expected immutable direct snapshot", attempt)
			}
			if attempt == 1 {
				// Replace the database file after OpenSnapshot succeeded and before
				// snapshot.Close() verifies file stability. The open handle still reads
				// /stale-console, so only Close() drift verification triggers the retry.
				replaceAtomically(t, path, updatedBytes, attempt)
			}
			return snap, nil
		}
		t.Cleanup(func() { accessShowOpenSnapshot = origOpener })

		out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err != nil {
			t.Fatalf("runAccess failed on transient drift: %v", err)
		}
		if got := attempts.Load(); got != 2 {
			t.Fatalf("snapshot attempts = %d, want 2", got)
		}
		if !strings.Contains(out, "/updated-console") || !strings.Contains(out, "/updated-inference") {
			t.Fatalf("expected updated routes in output, got:\n%s", out)
		}
		if strings.Contains(out, "/stale-console") || strings.Contains(out, "/stale-inference") {
			t.Fatalf("output leaked stale pre-drift routes:\n%s", out)
		}
	})

	t.Run("persistent_drift_after_open_rejects_without_printing_stale_routes", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		if err := os.WriteFile(dbPath, staleBytes, 0o600); err != nil {
			t.Fatalf("seed target db: %v", err)
		}
		if err := os.WriteFile(dbPath+".manager.lock", nil, 0o600); err != nil {
			t.Fatalf("seed manager lock: %v", err)
		}

		origOpener := accessShowOpenSnapshot
		var attempts atomic.Int32
		accessShowOpenSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			attempt := attempts.Add(1)
			snap, err := origOpener(ctx, path, scratch)
			if err != nil {
				return nil, err
			}
			if !snap.Immutable() {
				_ = snap.Close()
				t.Fatalf("attempt %d: expected immutable direct snapshot", attempt)
			}
			replaceAtomically(t, path, staleBytes, attempt)
			return snap, nil
		}
		t.Cleanup(func() { accessShowOpenSnapshot = origOpener })

		out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err == nil {
			t.Fatalf("expected runAccess to fail on persistent Close() drift; stdout:\n%s", out)
		}
		if !strings.Contains(err.Error(), "cannot read a consistent Manager database snapshot") {
			t.Fatalf("unexpected error = %v", err)
		}
		if out != "" {
			t.Fatalf("expected empty stdout on persistent drift, got:\n%s", out)
		}
		if got := attempts.Load(); got != int32(upgradeservice.SnapshotAttempts) {
			t.Fatalf("snapshot attempts = %d, want %d", got, upgradeservice.SnapshotAttempts)
		}
	})
}

const accessIngressQueryFailureHint = "Ingress control endpoint could not be queried; check that the service is running or pass --ingress-control-url (or CPAMP_INGRESS_CONTROL_URL)."

func unusedLoopbackIngressURL(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close loopback listener: %v", err)
	}
	return "http://" + addr
}

func setDefaultAccessIngressControlURLs(t *testing.T, urls ...string) {
	t.Helper()
	orig := defaultAccessIngressControlURLs
	defaultAccessIngressControlURLs = urls
	t.Cleanup(func() { defaultAccessIngressControlURLs = orig })
}

func committedAccessStateForTest(t *testing.T, db *sql.DB) freshrouting.State {
	t.Helper()
	saved, err := readSavedAccessRoutes(t.Context(), db)
	if err != nil || saved.committed == nil {
		t.Fatalf("readSavedAccessRoutes: saved=%+v err=%v", saved, err)
	}
	return *saved.committed
}

func TestAccessShowIngressControlCandidateAndExplicitResolution(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")

	dbPath, db, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/candidate-console",
		"/candidate-inference",
		true,
		true,
		"",
	)
	committedState := committedAccessStateForTest(t, db)
	unreachable := unusedLoopbackIngressURL(t)

	var ingressState atomic.Value
	ingressState.Store(committedState)
	ingress := newSyntheticIngressControlServer(t, &ingressState)

	assertActive := func(t *testing.T, out, errOut string, err error) {
		t.Helper()
		if err != nil || errOut != "" {
			t.Fatalf("access show failed: err=%v stderr=%q", err, errOut)
		}
		if !strings.Contains(out, "Management routing: active in Ingress\n") ||
			!strings.Contains(out, "Inference routing: active in Ingress\n") {
			t.Fatalf("expected active in Ingress:\n%s", out)
		}
		if strings.Contains(out, accessIngressQueryFailureHint) {
			t.Fatalf("active routing must not print the unreachable hint:\n%s", out)
		}
	}
	assertSavedNotConfirmed := func(t *testing.T, out, errOut string, err error) {
		t.Helper()
		if err != nil || errOut != "" {
			t.Fatalf("access show failed: err=%v stderr=%q", err, errOut)
		}
		if strings.Contains(out, "active in Ingress") ||
			!strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
			!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
			t.Fatalf("expected saved; not confirmed active:\n%s", out)
		}
		if !strings.Contains(out, accessIngressQueryFailureHint+"\n") {
			t.Fatalf("expected unreachable hint:\n%s", out)
		}
	}

	t.Run("default candidates fall back to native listener", func(t *testing.T) {
		setDefaultAccessIngressControlURLs(t, unreachable, ingress.URL)
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
	})

	t.Run("explicit CPAMP_INGRESS_CONTROL_URL does not fall back", func(t *testing.T) {
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", unreachable)
		setDefaultAccessIngressControlURLs(t, ingress.URL)
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertSavedNotConfirmed(t, out, errOut, err)
	})

	t.Run("explicit --ingress-control-url does not fall back", func(t *testing.T) {
		setDefaultAccessIngressControlURLs(t, ingress.URL)
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath, "--ingress-control-url", unreachable)
		assertSavedNotConfirmed(t, out, errOut, err)
	})

	t.Run("CPAMP_INGRESS_CONTROL_ADDR normalizes bare loopback address", func(t *testing.T) {
		setDefaultAccessIngressControlURLs(t, unreachable)
		t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", strings.TrimPrefix(ingress.URL, "http://"))
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
	})

	t.Run("CPAMP_INGRESS_CONTROL_ADDR normalizes uppercase HTTP scheme", func(t *testing.T) {
		setDefaultAccessIngressControlURLs(t, unreachable)
		t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "HTTP://"+strings.TrimPrefix(ingress.URL, "http://"))
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
	})

	t.Run("CPAMP_INGRESS_CONTROL_ADDR normalizes bracketed IPv6 address", func(t *testing.T) {
		listener, listenErr := net.Listen("tcp6", "[::1]:0")
		if listenErr != nil {
			t.Logf("IPv6 loopback unavailable (%v); verifying normalization only", listenErr)
			for _, addr := range []string{"HTTP://[::1]:18320", "[::1]:18320"} {
				t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", addr)
				got, err := resolveAccessIngressControlURL("", false)
				if err != nil || got != "http://[::1]:18320" {
					t.Fatalf("resolveAccessIngressControlURL(%q) = %q, %v; want http://[::1]:18320", addr, got, err)
				}
			}
			return
		}
		ipv6Server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != freshrouting.InternalPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(committedState)
		}))
		ipv6Server.Listener = listener
		ipv6Server.Start()
		t.Cleanup(ipv6Server.Close)
		setDefaultAccessIngressControlURLs(t, unreachable)
		t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", strings.TrimPrefix(ipv6Server.URL, "http://"))
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
	})

	t.Run("invalid CPAMP_INGRESS_CONTROL_URL keeps silent no-probe behavior", func(t *testing.T) {
		setDefaultAccessIngressControlURLs(t, ingress.URL)
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", "127.0.0.1:9082")
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err != nil || errOut != "" {
			t.Fatalf("access show failed: err=%v stderr=%q", err, errOut)
		}
		if strings.Contains(out, "active in Ingress") ||
			!strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
			!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
			t.Fatalf("expected saved; not confirmed active for invalid env override:\n%s", out)
		}
		if strings.Contains(out, accessIngressQueryFailureHint) {
			t.Fatalf("invalid env override must keep silent no-probe behavior:\n%s", out)
		}
	})

	t.Run("default candidates do not send CPAMP_INGRESS_CONTROL_TOKEN", func(t *testing.T) {
		var mu sync.Mutex
		var authorization string
		tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			authorization = r.Header.Get("Authorization")
			mu.Unlock()
			if r.Method != http.MethodGet || r.URL.Path != freshrouting.InternalPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(committedState)
		}))
		t.Cleanup(tokenServer.Close)
		t.Setenv(freshrouting.IngressControlTokenEnv, "default-candidate-token")
		setDefaultAccessIngressControlURLs(t, tokenServer.URL)
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
		mu.Lock()
		got := authorization
		mu.Unlock()
		if got != "" {
			t.Fatalf("default candidate probe sent Authorization %q, want empty", got)
		}
	})

	t.Run("explicit target sends CPAMP_INGRESS_CONTROL_TOKEN", func(t *testing.T) {
		var mu sync.Mutex
		var authorization string
		tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			authorization = r.Header.Get("Authorization")
			mu.Unlock()
			if r.Method != http.MethodGet || r.URL.Path != freshrouting.InternalPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(committedState)
		}))
		t.Cleanup(tokenServer.Close)
		t.Setenv(freshrouting.IngressControlTokenEnv, "explicit-target-token")
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", tokenServer.URL)
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
		assertActive(t, out, errOut, err)
		mu.Lock()
		got := authorization
		mu.Unlock()
		if got != "Bearer explicit-target-token" {
			t.Fatalf("explicit target probe sent Authorization %q, want %q", got, "Bearer explicit-target-token")
		}
	})
}

func TestAccessShowInvalidIngressControlURLFailsClosedWithoutLeaking(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")

	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/invalid-control-console",
		"/invalid-control-inference",
		true,
		true,
		"",
	)
	const secretMarker = "sensitive-ingress-control-credential-value"
	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "credentials", value: "http://operator:" + secretMarker + "@127.0.0.1:9082"},
		{name: "userinfo", value: "http://" + secretMarker + "@127.0.0.1:9082"},
		{name: "query", value: "http://127.0.0.1:9082?token=" + secretMarker},
		{name: "fragment", value: "http://127.0.0.1:9082#" + secretMarker},
		{name: "path", value: "http://127.0.0.1:9082/" + secretMarker},
		{name: "non-http-scheme", value: "ftp://127.0.0.1:9082/" + secretMarker},
		{name: "https-scheme", value: "https://" + secretMarker + ".example.com"},
		{name: "missing-scheme", value: "127.0.0.1:9082"},
		{name: "whitespace-only", value: "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath, "--ingress-control-url", tc.value)
			if err == nil {
				t.Fatalf("invalid --ingress-control-url unexpectedly succeeded; stdout:\n%s", out)
			}
			if err.Error() != errInvalidAccessIngressControlURLMessage {
				t.Fatalf("unexpected error = %q, want %q", err.Error(), errInvalidAccessIngressControlURLMessage)
			}
			combined := out + "\n" + errOut + "\n" + err.Error()
			if strings.Contains(combined, secretMarker) || strings.Contains(combined, "127.0.0.1") || strings.Contains(combined, "example.com") {
				t.Fatalf("invalid ingress control URL leaked untrusted value: %q", combined)
			}
		})
	}

	t.Run("whitespace-only flag fails closed without falling through", func(t *testing.T) {
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
		setDefaultAccessIngressControlURLs(t, "http://127.0.0.1:1")
		out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath, "--ingress-control-url", "   ")
		if err == nil {
			t.Fatalf("whitespace-only --ingress-control-url unexpectedly succeeded; stdout:\n%s", out)
		}
		if err.Error() != errInvalidAccessIngressControlURLMessage {
			t.Fatalf("unexpected error = %q, want %q", err.Error(), errInvalidAccessIngressControlURLMessage)
		}
		if out != "" || errOut != "" {
			t.Fatalf("expected silent failure, stdout=%q stderr=%q", out, errOut)
		}
	})
}

func TestAccessShowMismatchedLiveIngressStateDoesNotReportUnreachable(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")

	dbPath, db, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/mismatch-console",
		"/mismatch-inference",
		true,
		true,
		"",
	)
	mismatched := committedAccessStateForTest(t, db)
	mismatched.Target = "/other-console"

	var ingressState atomic.Value
	ingressState.Store(mismatched)
	ingress := newSyntheticIngressControlServer(t, &ingressState)
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", ingress.URL)

	out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
	if err != nil || errOut != "" {
		t.Fatalf("access show failed: err=%v stderr=%q", err, errOut)
	}
	if strings.Contains(out, "active in Ingress") ||
		!strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
		!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
		t.Fatalf("expected saved; not confirmed active on state mismatch:\n%s", out)
	}
	if strings.Contains(out, accessIngressQueryFailureHint) {
		t.Fatalf("responded but mismatched Ingress must not print the unreachable hint:\n%s", out)
	}
}

func TestAccessShowDraftRoutesDoNotReportUnreachableIngress(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")
	setDefaultAccessIngressControlURLs(t, unusedLoopbackIngressURL(t))

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "manager.sqlite")
	paths := legacypreflight.DefaultPaths(dbPath)
	paths.Config = filepath.Join(dir, "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	if _, err := freshstore.New(opened.DB).Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.DraftControlBasePath = "/draft-unreachable-admin"
		r.Operation.Routing.DraftInferenceBasePath = "/draft-unreachable-api"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
	if err != nil || errOut != "" {
		t.Fatalf("draft access show failed: err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
		!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
		t.Fatalf("expected saved; not confirmed active for draft routes:\n%s", out)
	}
	if strings.Contains(out, accessIngressQueryFailureHint) {
		t.Fatalf("draft-only routes must not print the unreachable hint:\n%s", out)
	}
}

func TestAccessShowIngressControlHTTPFailureReportsCouldNotQuery(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")

	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/http-failure-console",
		"/http-failure-inference",
		true,
		true,
		"",
	)
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(control.Close)
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", control.URL)

	out, errOut, err := runAccessForTest(t, "show", "--db-path", dbPath)
	if err != nil || errOut != "" {
		t.Fatalf("access show failed: err=%v stderr=%q", err, errOut)
	}
	if strings.Contains(out, "active in Ingress") ||
		!strings.Contains(out, "Management routing: saved; not confirmed active\n") ||
		!strings.Contains(out, "Inference routing: saved; not confirmed active\n") {
		t.Fatalf("expected saved; not confirmed active on HTTP 503:\n%s", out)
	}
	if !strings.Contains(out, accessIngressQueryFailureHint+"\n") {
		t.Fatalf("expected could-not-query hint on HTTP 503:\n%s", out)
	}
	if strings.Contains(strings.ToLower(out), "mismatch") {
		t.Fatalf("HTTP 503 must not claim a state mismatch:\n%s", out)
	}
}

func TestAccessShowCancelledContextReturnsCanceledWithoutHint(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")

	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/cancelled-console",
		"/cancelled-inference",
		true,
		true,
		"",
	)

	t.Run("parent context already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var stdout, stderr bytes.Buffer
		err := runAccess(ctx, []string{"show", "--db-path", dbPath}, &stdout, &stderr)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runAccess error = %v, want context.Canceled", err)
		}
		if stdout.Len() != 0 || strings.Contains(stdout.String(), accessIngressQueryFailureHint) {
			t.Fatalf("cancelled parent context must not print output or the query-failure hint:\n%s", stdout.String())
		}
	})

	t.Run("cancelled during ingress probe", func(t *testing.T) {
		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		var enteredOnce sync.Once
		blockingIngress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			enteredOnce.Do(func() { close(probeEntered) })
			select {
			case <-r.Context().Done():
			case <-releaseProbe:
			}
		}))
		t.Cleanup(func() {
			close(releaseProbe)
			blockingIngress.Close()
		})
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", blockingIngress.URL)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var stdout, stderr bytes.Buffer
		done := make(chan error, 1)
		go func() {
			done <- runAccess(ctx, []string{"show", "--db-path", dbPath}, &stdout, &stderr)
		}()

		select {
		case <-probeEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("access show did not probe the Ingress control endpoint")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("runAccess error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("access show did not return after context cancellation")
		}
		if stdout.Len() != 0 || strings.Contains(stdout.String(), accessIngressQueryFailureHint) {
			t.Fatalf("cancelled probe must not print output or the query-failure hint:\n%s", stdout.String())
		}
	})
}

const accessShowLiveWriterReadyLine = "CPAMP_ACCESS_SHOW_LIVE_WRITER_READY"

func runAccessShowLiveWriterChild() {
	dbPath := os.Getenv("CPAMP_TEST_ACCESS_SHOW_LIVE_WRITER_DB")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open writer: %v\n", err)
		os.Exit(1)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE access_live_probe (id INTEGER PRIMARY KEY, val TEXT); INSERT INTO access_live_probe (val) VALUES ('seed')`); err != nil {
		_ = db.Close()
		fmt.Fprintf(os.Stderr, "seed WAL writer: %v\n", err)
		os.Exit(1)
	}
	lock, err := processlock.Acquire(dbPath)
	if err != nil {
		_ = db.Close()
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
				_, _ = db.Exec(`INSERT INTO access_live_probe (val) VALUES ('tick')`)
			}
		}
	}()
	fmt.Println(accessShowLiveWriterReadyLine)
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
	close(stop)
	<-stopped
	_ = lock.Close()
	_ = db.Close()
}

func TestAccessShowUsesLiveReadOnlyAgainstLockedWALWriter(t *testing.T) {
	if os.Getenv("CPAMP_TEST_ACCESS_SHOW_LIVE_WRITER_CHILD") == "1" {
		runAccessShowLiveWriterChild()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("live read-only direct open requires Unix ownership and O_RDWR shm checks")
	}
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	scratchDir := t.TempDir()
	t.Setenv("TMPDIR", scratchDir)

	dbPath, db, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/live-console",
		"/live-inference",
		true,
		true,
		"",
	)
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded DB before launching child writer: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestAccessShowUsesLiveReadOnlyAgainstLockedWALWriter$")
	cmd.Env = append(
		os.Environ(),
		"CPAMP_TEST_ACCESS_SHOW_LIVE_WRITER_CHILD=1",
		"CPAMP_TEST_ACCESS_SHOW_LIVE_WRITER_DB="+dbPath,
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
	var childStderr bytes.Buffer
	cmd.Stderr = &childStderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		t.Fatalf("start child WAL writer: %v", err)
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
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
			if strings.TrimSpace(scanner.Text()) == accessShowLiveWriterReadyLine {
				ready <- nil
				return
			}
		}
		if err := scanner.Err(); err != nil {
			ready <- err
			return
		}
		ready <- errors.New("child access show writer exited before signaling ready")
	}()
	select {
	case err := <-ready:
		if err != nil {
			halt()
			t.Fatalf("child access show writer failed: %v; stderr=%s", err, childStderr.String())
		}
	case <-time.After(10 * time.Second):
		halt()
		t.Fatalf("timed out waiting for child access show writer; stderr=%s", childStderr.String())
	}

	var fallbackCalls atomic.Int32
	origOpener := accessShowOpenSnapshot
	accessShowOpenSnapshot = func(context.Context, string, string) (*upgradeservice.Snapshot, error) {
		fallbackCalls.Add(1)
		return nil, errors.New("snapshot fallback must not be called for locked WAL database")
	}
	t.Cleanup(func() { accessShowOpenSnapshot = origOpener })

	out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
	if err != nil {
		t.Fatalf("runAccess failed against locked live WAL writer: %v", err)
	}
	if !strings.Contains(out, "/live-console") || !strings.Contains(out, "/live-inference") {
		t.Fatalf("expected live routes in output, got:\n%s", out)
	}
	if got := fallbackCalls.Load(); got != 0 {
		t.Fatalf("snapshot fallback calls = %d, want 0", got)
	}
	entries, err := os.ReadDir(scratchDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratchDir retained entries: %v err=%v", entries, err)
	}
}

func TestAccessShowDistinguishesSnapshotFailureCauses(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/cause-console",
		"/cause-inference",
		true,
		true,
		"",
	)
	const prefix = "cannot read a consistent Manager database snapshot"

	cases := []struct {
		name     string
		openErr  error
		wantPart string
	}{
		{
			name:     "source_changed",
			openErr:  fmt.Errorf("%w: writer active", upgradeservice.ErrSourceChanged),
			wantPart: prefix + ": database changed during snapshot retries; retry when the Manager writer is quieter",
		},
		{
			name:     "snapshot_failed",
			openErr:  fmt.Errorf("%w: permission denied", upgradeservice.ErrSnapshotFailed),
			wantPart: prefix + ": temporary snapshot setup failed (",
		},
		{
			name:     "other_error",
			openErr:  errors.New("disk offline"),
			wantPart: prefix + "; check the database path, permissions and temporary space",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := accessShowOpenSnapshot
			accessShowOpenSnapshot = func(context.Context, string, string) (*upgradeservice.Snapshot, error) {
				return nil, tc.openErr
			}
			t.Cleanup(func() { accessShowOpenSnapshot = orig })

			_, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
			if err == nil {
				t.Fatalf("expected runAccess to fail for %s", tc.name)
			}
			if !strings.HasPrefix(err.Error(), prefix) {
				t.Fatalf("error %q missing required prefix %q", err.Error(), prefix)
			}
			if !strings.Contains(err.Error(), tc.wantPart) {
				t.Fatalf("error %q missing %q", err.Error(), tc.wantPart)
			}
			if tc.name == "snapshot_failed" {
				if !strings.Contains(err.Error(), "permission denied") {
					t.Fatalf("snapshot_failed error %q missing root cause", err.Error())
				}
				if strings.Contains(err.Error(), upgradeservice.ErrSnapshotFailed.Error()) {
					t.Fatalf("snapshot_failed error %q retained duplicate ErrSnapshotFailed prefix", err.Error())
				}
			}
		})
	}
}

func TestAccessShowExternalURLPropagatesDBError(t *testing.T) {
	const extURL = "https://external-prop.example:8443/custom"
	dbPath, db, protector := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetExternal,
		"/ext-prop-console",
		"",
		true,
		false,
		extURL,
	)
	sealedKey, err := protector.ProtectString(strings.Repeat("k", 64))
	if err != nil {
		t.Fatal(err)
	}
	seedSettingsConnectionRows(t, db, &model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    extURL,
			ManagementKey: sealedKey,
		},
	}, nil)
	if _, err := db.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatalf("switch to rollback journal: %v", err)
	}
	op, found, err := upgradeservice.ReadRecordFrom(t.Context(), db)
	if err != nil || !found {
		t.Fatalf("ReadRecordFrom = (%v, %t, %v)", op, found, err)
	}
	binding, bound, err := upgradeoperation.New(db).ExternalBinding(t.Context())
	if err != nil || !bound {
		t.Fatalf("ExternalBinding = (%v, %t, %v)", binding, bound, err)
	}

	writerConn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("acquire writer conn: %v", err)
	}
	if _, err := writerConn.ExecContext(t.Context(), `BEGIN EXCLUSIVE`); err != nil {
		_ = writerConn.Close()
		t.Fatalf("acquire exclusive lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = writerConn.ExecContext(context.Background(), `ROLLBACK`)
		_ = writerConn.Close()
	})
	busyRO, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("open busy ro handle: %v", err)
	}
	busyRO.SetMaxOpenConns(1)
	defer func() { _ = busyRO.Close() }()

	if _, err := fencedUpgradeExternalBaseURL(t.Context(), busyRO, op, binding, bound); !sqliteutil.IsBusyError(err) {
		t.Fatalf("fencedUpgradeExternalBaseURL busy err = %v, want SQLITE_BUSY", err)
	}
	if _, err := readSavedAccessRoutes(t.Context(), busyRO); !sqliteutil.IsBusyError(err) {
		t.Fatalf("readSavedAccessRoutes busy err = %v, want SQLITE_BUSY", err)
	}
	if err := busyRO.Close(); err != nil {
		t.Fatalf("close busyRO: %v", err)
	}
	if _, err := fencedUpgradeExternalBaseURL(t.Context(), busyRO, op, binding, bound); err == nil || !strings.Contains(err.Error(), "database is closed") {
		t.Fatalf("fencedUpgradeExternalBaseURL closed err = %v, want database is closed", err)
	}
}

func TestAccessShowTransientReadRoutesBusyFallsBackAndDeterministicReturnsErrVerify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("live read-only direct open requires Unix ownership and O_RDWR shm checks")
	}
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	scratchDir := t.TempDir()
	t.Setenv("TMPDIR", scratchDir)

	t.Run("transient_sqlite_busy_falls_back_to_snapshot", func(t *testing.T) {
		dbPath, db, _ := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetManaged,
			"/busy-fallback-console",
			"/busy-fallback-inference",
			true,
			true,
			"",
		)
		if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE busy_probe (id INTEGER PRIMARY KEY); INSERT INTO busy_probe VALUES (1)`); err != nil {
			t.Fatalf("seed WAL: %v", err)
		}
		lock, err := processlock.Acquire(dbPath)
		if err != nil {
			t.Fatalf("acquire lock: %v", err)
		}
		t.Cleanup(func() { _ = lock.Close() })

		var fallbackCalls int
		origOpen := accessShowOpenSnapshot
		accessShowOpenSnapshot = func(ctx context.Context, path, scratch string) (*upgradeservice.Snapshot, error) {
			fallbackCalls++
			return origOpen(ctx, path, scratch)
		}
		t.Cleanup(func() { accessShowOpenSnapshot = origOpen })

		var readCalls int
		origRead := accessShowReadSavedRoutes
		accessShowReadSavedRoutes = func(ctx context.Context, roDB *sql.DB) (savedAccessRoutes, error) {
			readCalls++
			if readCalls == 1 {
				return savedAccessRoutes{}, errors.New("database is locked (SQLITE_BUSY)")
			}
			return origRead(ctx, roDB)
		}
		t.Cleanup(func() { accessShowReadSavedRoutes = origRead })

		out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err != nil {
			t.Fatalf("runAccess failed: %v", err)
		}
		if !strings.Contains(out, "/busy-fallback-console") || !strings.Contains(out, "/busy-fallback-inference") {
			t.Fatalf("expected fallback routes in output, got:\n%s", out)
		}
		if fallbackCalls != 1 || readCalls != 2 {
			t.Fatalf("fallbackCalls=%d readCalls=%d, want 1, 2", fallbackCalls, readCalls)
		}
	})

	t.Run("deterministic_failure_returns_clean_err_verify", func(t *testing.T) {
		dbPath, _, _ := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetManaged,
			"/det-console",
			"/det-inference",
			true,
			true,
			"",
		)
		origRead := accessShowReadSavedRoutes
		accessShowReadSavedRoutes = func(context.Context, *sql.DB) (savedAccessRoutes, error) {
			return savedAccessRoutes{}, errors.New("invalid completed upgrade routing")
		}
		t.Cleanup(func() { accessShowReadSavedRoutes = origRead })

		_, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
		if err == nil || err.Error() != "cannot verify the saved routing record" {
			t.Fatalf("err = %v, want exact 'cannot verify the saved routing record'", err)
		}
	})
}

func TestAccessShowDroppedSettingsTableHidesExternalURLWithoutVerifyError(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:1")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	const extURL = "https://external-dropped-settings.example:8443/custom"
	dbPath, db, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetExternal,
		"/dropped-settings-console",
		"",
		true,
		false,
		extURL,
	)
	if _, err := db.Exec(`drop table settings`); err != nil {
		t.Fatalf("drop settings table: %v", err)
	}

	op, found, err := upgradeservice.ReadRecordFrom(t.Context(), db)
	if err != nil || !found {
		t.Fatalf("ReadRecordFrom = (%v, %t, %v)", op, found, err)
	}
	binding, bound, err := upgradeoperation.New(db).ExternalBinding(t.Context())
	if err != nil || !bound {
		t.Fatalf("ExternalBinding = (%v, %t, %v)", binding, bound, err)
	}
	gotURL, err := fencedUpgradeExternalBaseURL(t.Context(), db, op, binding, bound)
	if err != nil || gotURL != "" {
		t.Fatalf("fencedUpgradeExternalBaseURL(dropped settings) = (%q, %v), want (\"\", nil)", gotURL, err)
	}

	out, _, err := runAccessForTest(t, "show", "--db-path", dbPath)
	if err != nil {
		t.Fatalf("runAccess failed on dropped settings table: %v", err)
	}
	if !strings.Contains(out, "Management console: /dropped-settings-console\n") {
		t.Fatalf("expected saved console route in output, got:\n%s", out)
	}
	if !strings.Contains(out, "External CPA: use the directly reachable CPA address; no local inference prefix.\n") {
		t.Fatalf("expected External CPA fallback line in output, got:\n%s", out)
	}
	if strings.Contains(out, "external-dropped-settings.example") || strings.Contains(out, "Configured External CPA base") {
		t.Fatalf("expected external URL to be hidden when settings table is absent, got:\n%s", out)
	}
}

func TestReadSavedAccessRoutesSingleConnNoDeadlock(t *testing.T) {
	openSingleConnRO := func(t *testing.T, dbPath string) *sql.DB {
		t.Helper()
		roDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)")
		if err != nil {
			t.Fatalf("open single-conn ro handle: %v", err)
		}
		roDB.SetMaxOpenConns(1)
		roDB.SetMaxIdleConns(1)
		t.Cleanup(func() { _ = roDB.Close() })
		return roDB
	}

	t.Run("completed_external_upgrade_store", func(t *testing.T) {
		const extURL = "https://external-single-conn.example:8443/custom"
		dbPath, db, protector := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetExternal,
			"/single-conn-ext",
			"",
			true,
			false,
			extURL,
		)
		sealedKey, err := protector.ProtectString(strings.Repeat("k", 64))
		if err != nil {
			t.Fatal(err)
		}
		seedSettingsConnectionRows(t, db, &model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    extURL,
				ManagementKey: sealedKey,
			},
		}, nil)

		roDB := openSingleConnRO(t, dbPath)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		saved, err := readSavedAccessRoutes(ctx, roDB)
		if err != nil {
			t.Fatalf("readSavedAccessRoutes(external, maxOpenConns=1): %v", err)
		}
		if saved.control != "/single-conn-ext" || !saved.external || saved.externalURL != extURL || saved.committed == nil {
			t.Fatalf("unexpected external saved routes: %+v", saved)
		}
	})

	t.Run("completed_managed_upgrade_store", func(t *testing.T) {
		dbPath, _, _ := seedSyntheticUpgradeStore(
			t,
			model.UpgradeStageComplete,
			model.UpgradeTargetManaged,
			"/single-conn-managed",
			"/single-conn-infer",
			true,
			true,
			"",
		)

		roDB := openSingleConnRO(t, dbPath)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		saved, err := readSavedAccessRoutes(ctx, roDB)
		if err != nil {
			t.Fatalf("readSavedAccessRoutes(managed, maxOpenConns=1): %v", err)
		}
		if saved.control != "/single-conn-managed" || saved.inference != "/single-conn-infer" || saved.external || saved.committed == nil {
			t.Fatalf("unexpected managed saved routes: %+v", saved)
		}
	})

	t.Run("fresh_store", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "manager.sqlite")
		paths := legacypreflight.DefaultPaths(dbPath)
		paths.Config = filepath.Join(dir, "config.json")
		opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = opened.Close() })

		if _, err := freshstore.New(opened.DB).Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(r *freshstore.Record) error {
			r.Operation.Routing.DraftControlBasePath = "/fresh-single-conn-admin"
			r.Operation.Routing.DraftInferenceBasePath = "/fresh-single-conn-api"
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		roDB := openSingleConnRO(t, dbPath)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		saved, err := readSavedAccessRoutes(ctx, roDB)
		if err != nil {
			t.Fatalf("readSavedAccessRoutes(fresh, maxOpenConns=1): %v", err)
		}
		if saved.control != "/fresh-single-conn-admin" || saved.inference != "/fresh-single-conn-api" || saved.external {
			t.Fatalf("unexpected fresh saved routes: %+v", saved)
		}
	})
}
