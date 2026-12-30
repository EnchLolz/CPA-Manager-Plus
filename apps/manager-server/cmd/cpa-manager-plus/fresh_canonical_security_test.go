package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/fresh"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestFreshExternalLegacyGateRejectsNonCanonicalServiceAndWritePathsBeforeClassification(t *testing.T) {
	upstream := newGateUpstream(t, externalAuthorityManagement)
	app := newExternalApp(t, upstream.server.URL, externalAuthorityManagement)

	// Even if the credential gate is held or the Fresh store is broken, non-canonical
	// legacy proxy/service/write targets must fail closed immediately with 404 (no-store)
	// before externalLegacyDecision loads the store, acquires the gate, probes CPA,
	// or classifies replaced writes as 409.
	origStore := app.store
	app.store = failingStore{Store: origStore}
	t.Cleanup(func() { app.store = origStore })

	cases := []struct {
		method string
		target string
	}{
		{http.MethodPost, "/v0/management/codex-inspection/%72un"},
		{http.MethodPost, "/v0/management/model-prices/%73ync"},
		{http.MethodPut, "/v0/management/%61pi-keys"},
		{http.MethodPut, "/v0/management/%63onfig.yaml"},
		{http.MethodGet, "/v0/resource/plugins/demo/%2e%2e/index.html"},
		{http.MethodPatch, "/v0/management/api-keys/"},
		{http.MethodDelete, "/v0/management/auth-files/"},
	}

	for _, tc := range cases {
		rec := gateRequest(t, app, tc.method, tc.target, gateAdmin)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d body=%q, want 404", tc.method, tc.target, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s %s Cache-Control=%q, want no-store", tc.method, tc.target, cc)
		}
	}
	if upstream.requests.Load() != 0 {
		t.Fatalf("upstream received %d requests on rejected non-canonical paths", upstream.requests.Load())
	}
}

func TestFreshExternalLegacyGatePreservesSavedAuthAgainstConnectionHeader(t *testing.T) {
	var seenAuth atomic.Value
	var seenMgmtKey atomic.Value
	upstream := newGateUpstream(t, externalAuthorityManagement)
	upstream.handle.Store(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		seenMgmtKey.Store(r.Header.Get("X-Management-Key"))
		if r.Header.Get("Authorization") != "Bearer "+externalAuthorityManagement {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"api-keys":[]}`))
	})
	app := newExternalApp(t, upstream.server.URL, externalAuthorityManagement)

	req := gateHTTPRequest(http.MethodGet, "/v0/management/api-keys", gateAdmin)
	req.Header.Set("Connection", "Authorization, X-Codex-Invite-Origin")
	req.Header.Set("X-Management-Key", "spoofed")
	rec := httptest.NewRecorder()
	app.legacy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
	}
	if app.externalReadGrant(t.Context()).Refused {
		t.Fatal("External credential refusal was falsely marked when Connection nominated Authorization")
	}
	if got, _ := seenAuth.Load().(string); got != "Bearer "+externalAuthorityManagement {
		t.Fatalf("upstream Authorization=%q, want saved management key", got)
	}
	if got, _ := seenMgmtKey.Load().(string); got != "" {
		t.Fatalf("upstream X-Management-Key=%q, want stripped", got)
	}
}

func TestFreshApplicationSemicolonControlBasePathBridgesCanonicalAndRejectsSemicolonSubpath(t *testing.T) {
	var apiKeyHits atomic.Int32
	upstream := newGateUpstream(t, externalAuthorityManagement)
	upstream.handle.Store(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/api-keys") {
			apiKeyHits.Add(1)
		}
		if r.Header.Get("Authorization") != "Bearer "+externalAuthorityManagement {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	const semicolonPrefix = "/AZaz09-._~$&+,/:;=@"
	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "manager.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	app := newFreshApplication(opened, config.Config{}, nil)
	baseURL, err := cpa.NormalizeV8BaseURL(upstream.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	protected, err := app.protector.ProtectString(externalAuthorityManagement)
	if err != nil {
		t.Fatal(err)
	}
	op := opened.Record.Operation
	if _, err := app.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = op.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = semicolonPrefix
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			Stage:            "committed",
			TargetIdentity:   freshkeyapply.ExternalIdentity(baseURL),
			TargetGeneration: 1,
		}
		r.Operation.ProductComplete = true
		r.Connection = &model.ManagerCPAConnectionConfig{CPABaseURL: baseURL, ManagementKey: protected}
		return nil
	}); err != nil {
		t.Fatalf("commit semicolon prefix: %v", err)
	}
	app.externalSource = externalInstallSource(app.store, app.protector)
	app.keyApply = freshkeyapply.NewExternal(app.keyRepo, app.keys, app.externalSource)

	// 1. Non-canonical ';' inside the post-prefix bridged subpath fails closed (404 no-store) with 0 api-keys upstream calls.
	badReq := httptest.NewRequest(http.MethodGet, semicolonPrefix+"/api/v2/cpamp/v0/management/api-keys;x=1", nil)
	badReq.Header.Set("Authorization", gateAdmin)
	badRes := httptest.NewRecorder()
	app.ServeHTTP(badRes, badReq)
	if badRes.Code != http.StatusNotFound || badRes.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("non-canonical ';' in bridged subpath = %d cc=%q, want 404 no-store",
			badRes.Code, badRes.Header().Get("Cache-Control"))
	}
	if apiKeyHits.Load() != 0 {
		t.Fatalf("non-canonical ';' bridged subpath reached upstream api-keys: %d", apiKeyHits.Load())
	}

	// 2. Direct non-canonical /v0/resource/plugins/... request to freshApplication returns 404 with Cache-Control: no-store.
	nonCanonPluginReq := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/%2e%2e/index.html", nil)
	nonCanonPluginRes := httptest.NewRecorder()
	app.ServeHTTP(nonCanonPluginRes, nonCanonPluginReq)
	if nonCanonPluginRes.Code != http.StatusNotFound || nonCanonPluginRes.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("non-canonical plugin resource via freshApplication = %d cc=%q, want 404 no-store",
			nonCanonPluginRes.Code, nonCanonPluginRes.Header().Get("Cache-Control"))
	}

	// 3. Valid ';'-containing controlBasePath with canonical bridged subpath succeeds (200) and reaches upstream once.
	okReq := httptest.NewRequest(http.MethodGet, semicolonPrefix+"/api/v2/cpamp/v0/management/api-keys", nil)
	okReq.Header.Set("Authorization", gateAdmin)
	okRes := httptest.NewRecorder()
	app.ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || apiKeyHits.Load() != 1 {
		t.Fatalf("canonical bridged read under ';' controlBasePath = %d hits=%d body=%s, want 200 hits=1",
			okRes.Code, apiKeyHits.Load(), okRes.Body.String())
	}
}

func TestFreshApplicationSemicolonLegacyRouterTrailingSlashAndCaseInsensitiveHeads(t *testing.T) {
	const (
		adminKey = "cpamp-admin-trailing-case-test"
		mgmtKey  = "cpa-mgmt-trailing-case-test"
	)
	var rawValidatePathHits atomic.Int32
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if strings.HasPrefix(r.URL.Path, "/v0/management/cpa-connection/validate") {
			rawValidatePathHits.Add(1)
		}
		if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	dbPath := filepath.Join(t.TempDir(), "legacy-router-contract.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cred, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminCredential(t.Context(), cred); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSetup(t.Context(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  mgmtKey,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DBPath: dbPath}
	col := collector.NewManager(cfg, st)
	t.Cleanup(func() { col.Stop() })
	handler := httpapi.New(cfg, st, col).Handler()

	// 1. Trailing-slash fenced management endpoints return 404 (no-store) with zero upstream hits.
	for _, tc := range []struct {
		method string
		target string
	}{
		{http.MethodGet, "/v0/management/api-keys/"},
		{http.MethodPatch, "/v0/management/api-keys/"},
		{http.MethodDelete, "/v0/management/auth-files/?name=shared.json"},
		{http.MethodPatch, "/v0/management/auth-files/status/"},
	} {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = (%d, cc=%q), want (404, no-store)", tc.method, tc.target, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("fenced trailing-slash paths reached upstream: %d", upstreamHits.Load())
	}

	// 2. Case-variant builtin heads are not classified as plugin management paths: unauthenticated requests get 401.
	for _, target := range []string{
		"/v0/management/API-KEYS",
		"/v0/management/OAUTH-CALLBACK",
		"/v0/management/CODEX-AUTH-URL",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", target, rec.Code)
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("unauthenticated case-variant builtin heads reached upstream: %d", upstreamHits.Load())
	}

	// 3. /v0/management/cpa-connection/validate/ is handled locally (never proxied directly to CPA).
	unauthValidate := httptest.NewRecorder()
	handler.ServeHTTP(unauthValidate, httptest.NewRequest(http.MethodPost, "/v0/management/cpa-connection/validate/", nil))
	if unauthValidate.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /v0/management/cpa-connection/validate/ = %d, want 401", unauthValidate.Code)
	}
	unauthGetValidate := httptest.NewRecorder()
	handler.ServeHTTP(unauthGetValidate, httptest.NewRequest(http.MethodGet, "/v0/management/cpa-connection/validate/", nil))
	if unauthGetValidate.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v0/management/cpa-connection/validate/ = %d, want 401", unauthGetValidate.Code)
	}
	authGetValidateReq := httptest.NewRequest(http.MethodGet, "/v0/management/cpa-connection/validate/", nil)
	authGetValidateReq.Header.Set("Authorization", "Bearer "+adminKey)
	getValidate := httptest.NewRecorder()
	handler.ServeHTTP(getValidate, authGetValidateReq)
	if getValidate.Code != http.StatusMethodNotAllowed {
		t.Fatalf("authenticated GET /v0/management/cpa-connection/validate/ = %d, want 405", getValidate.Code)
	}
	authValidateReq := httptest.NewRequest(http.MethodPost, "/v0/management/cpa-connection/validate/", nil)
	authValidateReq.Header.Set("Authorization", "Bearer "+adminKey)
	authValidate := httptest.NewRecorder()
	handler.ServeHTTP(authValidate, authValidateReq)
	if authValidate.Code != http.StatusOK {
		t.Fatalf("POST /v0/management/cpa-connection/validate/ = %d body=%q, want 200", authValidate.Code, authValidate.Body.String())
	}
	if rawValidatePathHits.Load() != 0 {
		t.Fatalf("/v0/management/cpa-connection/validate/ was forwarded to upstream %d times", rawValidatePathHits.Load())
	}
}

func TestFreshAndUpgradeReservedAdjacentSemicolonPrefixAndBridgeContract(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	prevDist := testUpgradeFullWebDist
	testUpgradeFullWebDist = fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html><body><div id="root"></div><script>window.__CPAMP__=__CPAMP_ROUTING_CONTEXT__;</script></body></html>`)},
	}
	t.Cleanup(func() { testUpgradeFullWebDist = prevDist })

	for _, reservedAdjacentPrefix := range []string{"/models;blue", "/v0;blue/resource/plugins"} {
		t.Run(strings.TrimPrefix(reservedAdjacentPrefix, "/"), func(t *testing.T) {
			// 1. Build Fresh application committed on reservedAdjacentPrefix.
			var freshUpstreamHits atomic.Int32
			freshUpstream := newGateUpstream(t, externalAuthorityManagement)
			freshUpstream.handle.Store(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v0/management/api-keys" {
					freshUpstreamHits.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"api-keys":[]}`))
			})
			freshPaths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "fresh-reserved-semi.sqlite"))
			freshPaths.Config = filepath.Join(filepath.Dir(freshPaths.Database), "config.json")
			opened, err := fresh.Open(t.Context(), freshPaths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = opened.Close() })
			freshApp := newFreshApplication(opened, config.Config{}, nil)
			baseURL, err := cpa.NormalizeV8BaseURL(freshUpstream.server.URL)
			if err != nil {
				t.Fatal(err)
			}
			protected, err := freshApp.protector.ProtectString(externalAuthorityManagement)
			if err != nil {
				t.Fatal(err)
			}
			op := opened.Record.Operation
			if _, err := freshApp.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
				r.Operation.Routing.OperationID = op.Identity.OperationID
				r.Operation.Routing.Revision = 1
				r.Operation.Routing.Target = reservedAdjacentPrefix
				r.Operation.Routing.Stage = bootstrap.PrefixCommitted
				r.Operation.Routing.Committed = true
				r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
					Strategy:         bootstrap.ConnectExternal,
					Stage:            "committed",
					TargetIdentity:   freshkeyapply.ExternalIdentity(baseURL),
					TargetGeneration: 1,
				}
				r.Operation.ProductComplete = true
				r.Connection = &model.ManagerCPAConnectionConfig{CPABaseURL: baseURL, ManagementKey: protected}
				return nil
			}); err != nil {
				t.Fatalf("commit %s fresh prefix: %v", reservedAdjacentPrefix, err)
			}
			freshApp.externalSource = externalInstallSource(freshApp.store, freshApp.protector)
			freshApp.keyApply = freshkeyapply.NewExternal(freshApp.keyRepo, freshApp.keys, freshApp.externalSource)

			// 2. Build Upgrade Canonical application committed on reservedAdjacentPrefix.
			const upgMgmtKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			const upgClientKey = "sk-upg-models-semi-client-0001"
			var upgradeUpstreamHits atomic.Int32
			upgCPAServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+upgMgmtKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				upgradeUpstreamHits.Add(1)
				w.Header().Set("X-CPA-Version", "v8.0.55")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v8/management/config/access/api-keys":
					_, _ = w.Write([]byte(`["` + upgClientKey + `"]`))
				default:
					_, _ = w.Write([]byte(`{"api-keys":[]}`))
				}
			}))
			t.Cleanup(upgCPAServer.Close)

			upgStore, upgCfg, upgAdminKey := seedCompletedManagedUpgradeStore(t, reservedAdjacentPrefix, "/upg-gw")
			keyBytes, _, err := security.LoadOrCreateDataKey("", upgCfg.DataKeyPath)
			if err != nil {
				t.Fatal(err)
			}
			upgProtector, err := security.NewProtector(keyBytes)
			if err != nil {
				t.Fatal(err)
			}
			sealedDestKey, err := upgProtector.ProtectString(upgMgmtKey)
			if err != nil {
				t.Fatal(err)
			}
			qualifiedArtifact, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
			if err != nil {
				t.Fatal(err)
			}
			sourceIdentity := "external:sha256:" + strings.Repeat("d", 64)
			pluginsInit := false
			destPayload, _ := json.Marshal(upgradeDestinationRecord{
				BaseURL:           upgCPAServer.URL,
				URLProved:         true,
				ManagementKey:     sealedDestKey,
				ServerFingerprint: "external:sha256:" + strings.Repeat("e", 64),
				Attempt:           1,
				OperationID:       upgradeManagedDestinationOperationID(sourceIdentity, 1),
				Intent: upgradeDestinationIntent{
					ExpectedRuntimeIdentity:   "rt-managed-upg-semi",
					ExpectedRuntimeGeneration: 7,
					ExpectedActiveArtifactID:  qualifiedArtifact,
					SourceIdentity:            sourceIdentity,
					SourceClass:               upgradeManagedDestinationClass,
					APIKeys:                   []string{upgClientKey},
					PluginsEnabled:            &pluginsInit,
				},
			})
			if _, err := upgStore.SQLDB().Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?)`, upgradeImportDestinationSettingKey, string(destPayload), time.Now().UnixMilli()); err != nil {
				t.Fatal(err)
			}
			if _, err := upgStore.SetEmbeddedRuntimeDesiredLifecycle(t.Context(), model.EmbeddedRuntimeDesiredRunning); err != nil {
				t.Fatal(err)
			}
			upgRT := &upgradeCanonicalTestRuntime{
				status: model.RuntimeObservedStatus{
					Identity:           "rt-managed-upg-semi",
					Generation:         19,
					ProtocolVersion:    "v1",
					State:              model.RuntimeStateReady,
					CPAObservedVersion: "v8.0.55",
					Capabilities:       model.RuntimeCapabilities{model.RuntimeCapabilityStart, model.RuntimeCapabilityStop, model.RuntimeCapabilityRestart},
					ActiveGatewayArtifact: &model.ActiveGatewayArtifact{
						Engine:     "cpa",
						ArtifactID: qualifiedArtifact,
						Version:    "v8.0.55",
					},
				},
			}
			upgCol := collector.NewManager(upgCfg, upgStore)
			t.Cleanup(func() { upgCol.Stop() })
			upgInner := httpapi.New(upgCfg, upgStore, upgCol)
			var upgradeApp *upgradeCanonicalServer
			if err := attachCompletedUpgradeRouting(t.Context(), upgCfg, upgStore, upgInner, func(context.Context) bool { return true }, upgradeCanonicalDependencies{
				Protector:    upgProtector,
				Runtime:      upgRT,
				CanonicalOut: &upgradeApp,
			}); err != nil {
				t.Fatalf("attachCompletedUpgradeRouting(%s): %v", reservedAdjacentPrefix, err)
			}
			upgradeUpstreamHits.Store(0)

			surfaces := []struct {
				name     string
				handler  http.Handler
				adminHdr string
				hits     *atomic.Int32
			}{
				{name: "Fresh", handler: freshApp, adminHdr: gateAdmin, hits: &freshUpstreamHits},
				{name: "Upgrade", handler: upgradeApp, adminHdr: "Bearer " + upgAdminKey, hits: &upgradeUpstreamHits},
			}

			for _, surface := range surfaces {
				t.Run(surface.name, func(t *testing.T) {
					// F1a: Authenticated operation read on reservedAdjacentPrefix must return 200 OK.
					opReq := httptest.NewRequest(http.MethodGet, reservedAdjacentPrefix+"/api/v2/operation", nil)
					opReq.Header.Set("Authorization", surface.adminHdr)
					opRec := httptest.NewRecorder()
					surface.handler.ServeHTTP(opRec, opReq)
					if opRec.Code != http.StatusOK {
						t.Fatalf("operation read on %s = %d (body=%s), want 200", reservedAdjacentPrefix, opRec.Code, opRec.Body.String())
					}

					// F1b: Browser console HTML navigation on reservedAdjacentPrefix must return 200 OK in clean checkouts.
					navReq := httptest.NewRequest(http.MethodGet, reservedAdjacentPrefix, nil)
					navReq.Header.Set("Accept", "text/html")
					navRec := httptest.NewRecorder()
					surface.handler.ServeHTTP(navRec, navReq)
					if navRec.Code != http.StatusOK || !strings.Contains(navRec.Header().Get("Content-Type"), "text/html") {
						t.Fatalf("console navigation on %s = (%d, %q), want (200, text/html)",
							reservedAdjacentPrefix, navRec.Code, navRec.Header().Get("Content-Type"))
					}

					// F1c: Canonical bridged read on "<prefix>/api/v2/cpamp/v0/management/api-keys" must return 200 OK.
					beforeHits := surface.hits.Load()
					bridgeReq := httptest.NewRequest(http.MethodGet, reservedAdjacentPrefix+"/api/v2/cpamp/v0/management/api-keys", nil)
					bridgeReq.Header.Set("Authorization", surface.adminHdr)
					bridgeRec := httptest.NewRecorder()
					surface.handler.ServeHTTP(bridgeRec, bridgeReq)
					if bridgeRec.Code != http.StatusOK || surface.hits.Load() <= beforeHits {
						t.Fatalf("canonical bridged read on %s = (%d, hits %d->%d, body=%s), want 200",
							reservedAdjacentPrefix, bridgeRec.Code, beforeHits, surface.hits.Load(), bridgeRec.Body.String())
					}

					// F2: Non-canonical bridged subpaths must fail closed BEFORE auth with 404 + Cache-Control: no-store + no Location.
					rejectedTargets := []string{
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/usage;foo=1",
						reservedAdjacentPrefix + "/api/v2/cpamp;foo=1/v0/management/usage",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/%75sage",
						reservedAdjacentPrefix + "/api/v2/%63pamp/v0/management/usage",
						reservedAdjacentPrefix + "/api/v2/operation/%2e%2e/cpamp/v0/management/usage",
						"/other/.." + reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/usage",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/api-keys/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/auth-files/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/config/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/config.yaml/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/vertex/import/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/management/oauth-callback/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/resource/plugins",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/resource/plugins/",
						reservedAdjacentPrefix + "/api/v2/cpamp/v0/resource/plugins/demo/",
					}
					for _, cred := range []string{"", surface.adminHdr} {
						for _, target := range rejectedTargets {
							hitsBefore := surface.hits.Load()
							req := httptest.NewRequest(http.MethodGet, target, nil)
							if cred != "" {
								req.Header.Set("Authorization", cred)
							}
							rec := httptest.NewRecorder()
							surface.handler.ServeHTTP(rec, req)
							if rec.Code != http.StatusNotFound {
								t.Fatalf("target=%s authPresent=%v status=%d, want 404", target, cred != "", rec.Code)
							}
							if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
								t.Fatalf("target=%s authPresent=%v Cache-Control=%q, want no-store", target, cred != "", cc)
							}
							if loc := rec.Header().Get("Location"); loc != "" {
								t.Fatalf("target=%s authPresent=%v unexpected Location=%q", target, cred != "", loc)
							}
							if surface.hits.Load() != hitsBefore {
								t.Fatalf("target=%s authPresent=%v leaked upstream hit", target, cred != "")
							}
						}
					}
				})
			}
		})
	}
}
