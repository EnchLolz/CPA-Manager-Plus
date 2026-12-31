package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/fresh"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshrouting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
)

func TestLinuxUserExternalProfileServerBoundaries(t *testing.T) {
	cfg := config.Config{
		DeploymentProfile: config.DeploymentProfileLinuxUserExternal,
		RuntimeURL:        "http://127.0.0.1:18318",
		RuntimeTokenFile:  "/tmp/should-be-ignored",
	}
	if cfg.EmbeddedRuntimeConfigured() {
		t.Fatal("EmbeddedRuntimeConfigured() must return false under linux-user-external even when RuntimeURL/TokenFile are set")
	}

	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "manager.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })

	app := newFreshApplication(opened, cfg, nil)
	app.strategy = freshstrategy.New(freshstrategy.Options{
		Protector:     opened.Protector,
		Qualification: bootstrap.CPAQualification{ManagementGeneration: "v8", ArtifactQualified: true, RequiredProfileQualified: true},
	})
	op := opened.Record.Operation
	if _, err := app.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = op.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/console"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	op, err = app.current(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// OperationDocument must expose allowedStrategies = ["connect_external"].
	doc, err := app.routing.OperationView(context.Background(), op)
	if err != nil {
		t.Fatalf("OperationView: %v", err)
	}
	if doc.DeploymentProfile != config.DeploymentProfileLinuxUserExternal {
		t.Fatalf("DeploymentProfile = %q, want %q", doc.DeploymentProfile, config.DeploymentProfileLinuxUserExternal)
	}
	if len(doc.AllowedStrategies) != 1 || doc.AllowedStrategies[0] != string(bootstrap.ConnectExternal) {
		t.Fatalf("AllowedStrategies = %v, want [connect_external]", doc.AllowedStrategies)
	}

	// Direct API strategy execution must reject new_managed and adopt_existing.
	for _, forbidden := range []bootstrap.CPAStrategy{bootstrap.NewManaged, bootstrap.AdoptExisting} {
		body, _ := json.Marshal(map[string]any{
			"identity":         op.Identity,
			"expectedRevision": op.Revision,
			"strategy":         forbidden,
			"adoptSourceClass": bootstrap.AdoptNetworkExisting,
		})
		req := httptest.NewRequest(http.MethodPost, "/console/api/v2/strategy", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		app.executeStrategy(rec, req, op)
		if rec.Code != http.StatusConflict {
			t.Fatalf("executeStrategy(%s) = %d, want 409 (body=%q)", forbidden, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "strategy_not_supported_in_deployment_profile") {
			t.Fatalf("executeStrategy(%s) body = %q, want strategy_not_supported_in_deployment_profile", forbidden, rec.Body.String())
		}
	}

	// Managed runtime observation, artifact, and update-channel endpoints must be rejected.
	rec := httptest.NewRecorder()
	app.installationRuntime(rec, httptest.NewRequest(http.MethodGet, "/console/api/v2/installation/runtime", nil), op)
	if rec.Code != http.StatusConflict {
		t.Fatalf("installationRuntime = %d, want 409", rec.Code)
	}

	rec = httptest.NewRecorder()
	app.runtimeArtifact(rec, httptest.NewRequest(http.MethodGet, "/console/api/v2/runtime/artifact", nil), op, "runtime/artifact")
	if rec.Code != http.StatusConflict {
		t.Fatalf("runtimeArtifact = %d, want 409", rec.Code)
	}

	rec = httptest.NewRecorder()
	app.updateChannel(rec, httptest.NewRequest(http.MethodGet, "/console/api/v2/settings/update-channel", nil), op)
	if rec.Code != http.StatusConflict {
		t.Fatalf("updateChannel = %d, want 409", rec.Code)
	}

	if got := app.runtimeModeFor(op); got != model.RuntimeModeExternal {
		t.Fatalf("runtimeModeFor = %q, want external", got)
	}
}

func TestAccessShowEnforcesTokenInUserMode(t *testing.T) {
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_INGRESS_CONTROL_ADDR", "")
	t.Setenv(freshrouting.IngressControlTokenEnv, "")
	t.Setenv(freshrouting.IngressControlTokenFileEnv, "")

	dbPath, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetExternal,
		"/console",
		"",
		true,
		false,
		"http://127.0.0.1:8317",
	)

	// Under CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN=1, missing URL fails closed without probing defaults.
	t.Setenv(freshrouting.IngressControlRequireTokenEnv, "1")
	if _, _, err := runAccessForTest(t, "show", "--db-path", dbPath); err == nil || !strings.Contains(err.Error(), "ingress control URL is required") {
		t.Fatalf("expected missing control URL error, got %v", err)
	}

	// Explicit URL without token fails closed.
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "http://127.0.0.1:18320")
	if _, _, err := runAccessForTest(t, "show", "--db-path", dbPath); err == nil || !strings.Contains(err.Error(), "ingress control token is required") {
		t.Fatalf("expected missing control token error, got %v", err)
	}

	// Token file with valid Bearer succeeds against token-enforced Ingress control endpoint.
	tokFile := filepath.Join(t.TempDir(), "ingress-control.token")
	if err := os.WriteFile(tokFile, []byte("user-mode-token-123\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	t.Setenv(freshrouting.IngressControlTokenFileEnv, tokFile)
	gotAuth := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer user-mode-token-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"installationId":"other"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", srv.URL)
	if _, _, err := runAccessForTest(t, "show", "--db-path", dbPath); err != nil {
		t.Fatalf("runAccessForTest with token file failed: %v", err)
	}
	if gotAuth != "Bearer user-mode-token-123" {
		t.Fatalf("Authorization header = %q, want Bearer user-mode-token-123", gotAuth)
	}
}

func TestVerifyLinuxUserExternalDatabaseReadOnlyRejectsManagedAndInference(t *testing.T) {
	// 1. Fresh DB with pre-strategy inference target must be rejected read-only.
	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "fresh-inf.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	op := opened.Record.Operation
	tmpApp := newFreshApplication(opened, config.Config{}, nil)
	if _, err := tmpApp.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = op.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/console"
		r.Operation.Routing.InferenceTarget = "/v1"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = opened.Close()

	if err := verifyLinuxUserExternalDatabaseReadOnly(t.Context(), paths.Database); err == nil {
		t.Fatal("expected read-only guard to reject Fresh DB with inference routing")
	}

	// 2. Managed Upgrade DB WITHOUT an inference prefix must still be rejected read-only purely by targetMode.
	managedDB, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetManaged,
		"/console",
		"",
		false,
		false,
		"",
	)
	if err := verifyLinuxUserExternalDatabaseReadOnly(t.Context(), managedDB); err == nil {
		t.Fatal("expected read-only guard to reject Managed Upgrade DB without inference prefix")
	}

	// 3. External Upgrade DB without inference routing must pass read-only check.
	extDB, _, _ := seedSyntheticUpgradeStore(
		t,
		model.UpgradeStageComplete,
		model.UpgradeTargetExternal,
		"/console",
		"",
		true,
		false,
		"http://127.0.0.1:8317",
	)
	if err := verifyLinuxUserExternalDatabaseReadOnly(t.Context(), extDB); err != nil {
		t.Fatalf("expected External Upgrade DB to pass read-only guard, got %v", err)
	}
}

func TestFreshAuthorityEnforcesBearerTokenInUserMode(t *testing.T) {
	tokFile := filepath.Join(t.TempDir(), "ingress-control.token")
	if err := os.WriteFile(tokFile, []byte("authority-secret-456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(freshrouting.IngressControlTokenEnv, "")
	t.Setenv(freshrouting.IngressControlTokenFileEnv, tokFile)
	t.Setenv(freshrouting.IngressControlRequireTokenEnv, "1")

	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "auth.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	app := newFreshApplication(opened, config.Config{DeploymentProfile: config.DeploymentProfileLinuxUserExternal}, nil)
	if _, err := app.store.Update(t.Context(), opened.Record.Operation.Identity, opened.Record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = opened.Record.Operation.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/console"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Missing Bearer header -> 401.
	rec := httptest.NewRecorder()
	app.freshAuthority(rec, httptest.NewRequest(http.MethodGet, freshrouting.AuthorityPath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("freshAuthority without Bearer = %d, want 401", rec.Code)
	}

	// Wrong Bearer -> 401.
	reqBad := httptest.NewRequest(http.MethodGet, freshrouting.AuthorityPath, nil)
	reqBad.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	app.freshAuthority(rec, reqBad)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("freshAuthority with wrong Bearer = %d, want 401", rec.Code)
	}

	// Valid Bearer -> 200.
	reqOK := httptest.NewRequest(http.MethodGet, freshrouting.AuthorityPath, nil)
	reqOK.Header.Set("Authorization", "Bearer authority-secret-456")
	rec = httptest.NewRecorder()
	app.freshAuthority(rec, reqOK)
	if rec.Code != http.StatusOK {
		t.Fatalf("freshAuthority with valid Bearer = %d, want 200", rec.Code)
	}
}
