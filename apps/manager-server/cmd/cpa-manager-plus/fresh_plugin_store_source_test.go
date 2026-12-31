package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

func TestFreshPluginStoreSourceAuthAndValidation(t *testing.T) {
	app := newInstallationTestApplication(t)
	markFreshProductComplete(t, app)
	app.gatewayConfig = nil

	// Unauthenticated request is rejected with 401.
	unauthReq := httptest.NewRequest(http.MethodGet, currentInstallManagementAPIV2Prefix+"plugins/store-source", nil)
	unauthRR := httptest.NewRecorder()
	app.canonicalAPI(unauthRR, unauthReq)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthRR.Code)
	}

	cases := []struct {
		name        string
		method      string
		body        string
		contentType string
		status      int
		code        string
		allow       string
	}{
		{"no authority on GET", http.MethodGet, "", "", http.StatusConflict, "config_authority_unavailable", ""},
		{"wrong method POST", http.MethodPost, `{"enabled":true}`, "application/json", http.StatusMethodNotAllowed, "", http.MethodGet + ", " + http.MethodPut},
		{"wrong method DELETE", http.MethodDelete, "", "", http.StatusMethodNotAllowed, "", http.MethodGet + ", " + http.MethodPut},
		{"wrong content type", http.MethodPut, `{"enabled":true}`, "text/plain", http.StatusUnsupportedMediaType, "", ""},
		{"missing enabled key", http.MethodPut, `{}`, "application/json", http.StatusBadRequest, "invalid_config_request", ""},
		{"unknown extra key", http.MethodPut, `{"enabled":true,"extra":1}`, "application/json", http.StatusBadRequest, "invalid_config_request", ""},
		{"null enabled value", http.MethodPut, `{"enabled":null}`, "application/json", http.StatusBadRequest, "invalid_config_request", ""},
		{"string enabled value", http.MethodPut, `{"enabled":"true"}`, "application/json", http.StatusBadRequest, "invalid_config_request", ""},
		{"trailing garbage", http.MethodPut, `{"enabled":true}{}`, "application/json", http.StatusBadRequest, "invalid_config_request", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := gatewayRequest(t, app, tc.method, "plugins/store-source", tc.body, tc.contentType)
			if rr.Code != tc.status {
				t.Fatalf("status=%d body=%s, want %d", rr.Code, rr.Body.String(), tc.status)
			}
			if tc.code != "" && errorCode(t, rr) != tc.code {
				t.Fatalf("code=%q body=%s, want %q", errorCode(t, rr), rr.Body.String(), tc.code)
			}
			if tc.allow != "" && rr.Header().Get("Allow") != tc.allow {
				t.Fatalf("Allow=%q, want %q", rr.Header().Get("Allow"), tc.allow)
			}
		})
	}

	// Query string is refused with 400.
	qReq := httptest.NewRequest(http.MethodGet, currentInstallManagementAPIV2Prefix+"plugins/store-source?foo=1", nil)
	qReq.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
	qRR := httptest.NewRecorder()
	app.canonicalAPI(qRR, qReq)
	if qRR.Code != http.StatusBadRequest {
		t.Fatalf("query string status=%d, want 400", qRR.Code)
	}
}

func TestFreshPluginStoreSourceManagedTogglePersistenceAndReconcile(t *testing.T) {
	var mu sync.Mutex
	storeSources := []string{"https://custom.example/store.json"}
	var patchCount, deleteCount int

	cpaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
			plugins := map[string]any{"enabled": true, "dir": "/srv/cpamp/plugins"}
			if len(storeSources) > 0 {
				plugins["store-sources"] = append([]string(nil), storeSources...)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"plugins": plugins})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
			var body struct {
				StoreSources []string `json:"store-sources"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			patchCount++
			storeSources = append([]string(nil), body.StoreSources...)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v8/management/config/plugins/store-sources":
			deleteCount++
			storeSources = nil
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaSrv.Close()

	app := newInstallationTestApplication(t)
	markFreshProductComplete(t, app)
	record, err := app.store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.Update(t.Context(), record.Operation.Identity, record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:                      bootstrap.NewManaged,
			Stage:                         "committed",
			TargetIdentity:                "managed-target",
			TargetGeneration:              7,
			TargetArtifactID:              "sha256:" + strings.Repeat("b", 64),
			DestinationConnectionIdentity: "managed:sha256:" + strings.Repeat("c", 64),
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app.gatewayConfig = freshconfig.New(app.store, func(context.Context, uint64) (string, error) {
		return "management-key", nil
	}, func(op bootstrap.FreshOperation) bool {
		return op.Strategy.Strategy == bootstrap.NewManaged && op.Strategy.Stage == "committed" &&
			strings.HasPrefix(op.Strategy.DestinationConnectionIdentity, "managed:sha256:")
	})
	app.gatewayConfig.EnableManaged(cpaSrv.URL)

	// 1. Initial GET defaults preference to true and reconciles CPA config.
	rr := gatewayRequest(t, app, http.MethodGet, "plugins/store-source", "", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET plugins/store-source status=%d body=%s", rr.Code, rr.Body.String())
	}
	var st freshconfig.PluginStoreSourceStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != freshconfig.ModeManaged || !st.Managed || !st.Editable || !st.Preference || !st.Configured {
		t.Fatalf("unexpected initial managed status: %+v", st)
	}
	mu.Lock()
	if patchCount != 1 || len(storeSources) != 2 || storeSources[0] != "https://custom.example/store.json" || storeSources[1] != pluginstore.CPAMPStoreSourceURL {
		t.Fatalf("unexpected CPA store-sources after initial GET: patchCount=%d sources=%v", patchCount, storeSources)
	}
	mu.Unlock()

	// 2. PUT {"enabled": false} removes CPAMP URL while preserving custom source and persists preference.
	rr = gatewayRequest(t, app, http.MethodPut, "plugins/store-source", `{"enabled":false}`, "application/json")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT disable status=%d body=%s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Preference || st.Configured {
		t.Fatalf("expected disabled status, got %+v", st)
	}
	persisted, found, err := app.legacyApp.Store.LoadCPAMPPluginSourceEnabled(t.Context())
	if err != nil || !found || persisted {
		t.Fatalf("persisted preference = (%v, %v, %v), want (false, true, nil)", persisted, found, err)
	}

	// 3. Remove custom source too, then PUT {"enabled": true} and PUT {"enabled": false} -> triggers DELETE when empty.
	mu.Lock()
	storeSources = nil
	mu.Unlock()
	rr = gatewayRequest(t, app, http.MethodPut, "plugins/store-source", `{"enabled":true}`, "application/json")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT enable status=%d body=%s", rr.Code, rr.Body.String())
	}
	rr = gatewayRequest(t, app, http.MethodPut, "plugins/store-source", `{"enabled":false}`, "application/json")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT second disable status=%d body=%s", rr.Code, rr.Body.String())
	}
	mu.Lock()
	if deleteCount != 1 {
		t.Fatalf("expected DELETE plugins.store-sources once, got %d", deleteCount)
	}
	mu.Unlock()

	// 4. Pre-read reconcile hook respects persisted preference (false -> removes re-injected URL).
	mu.Lock()
	storeSources = []string{pluginstore.CPAMPStoreSourceURL}
	mu.Unlock()
	app.reconcileManagedCPAMPStoreSource(t.Context())
	mu.Lock()
	if len(storeSources) != 0 {
		t.Fatalf("expected pre-read reconcile to honor persisted false preference, got %v", storeSources)
	}
	mu.Unlock()
}

func TestFreshPluginStoreSourceExternalReadOnlyAndExplicitToggle(t *testing.T) {
	var mu sync.Mutex
	storeSources := []string{"https://custom.example/ext.json"}
	var patchCount int

	extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-CPA-Version", "v8.1.29")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/config":
			_, _ = w.Write([]byte(`{"port":8317}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config-version": 8,
				"plugins": map[string]any{
					"enabled":       true,
					"store-sources": append([]string(nil), storeSources...),
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
			var body struct {
				StoreSources []string `json:"store-sources"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			patchCount++
			storeSources = append([]string(nil), body.StoreSources...)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer extCPA.Close()

	app, closeApp := newA3TestApp(t)
	defer closeApp()
	record, err := app.store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	protectedKey, err := app.protector.ProtectString(externalAuthorityManagement)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.Update(t.Context(), record.Operation.Identity, record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.ProductComplete = true
		r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			Stage:            "committed",
			TargetIdentity:   freshkeyapply.ExternalIdentity(extCPA.URL),
			TargetGeneration: 1,
		}
		r.Connection = &model.ManagerCPAConnectionConfig{
			CPABaseURL:    extCPA.URL,
			ManagementKey: protectedKey,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app.gatewayConfig = freshconfig.New(app.store, nil, func(op bootstrap.FreshOperation) bool {
		return op.Strategy.Strategy == bootstrap.ConnectExternal && op.Strategy.Stage == "committed"
	})
	app.gatewayConfig.EnableExternal(func(context.Context, uint64) (string, string, error) {
		return extCPA.URL, externalAuthorityManagement, nil
	})

	// 1. GET never mutates External CPA config.
	rr := gatewayRequest(t, app, http.MethodGet, "plugins/store-source", "", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("external GET status=%d body=%s", rr.Code, rr.Body.String())
	}
	var st freshconfig.PluginStoreSourceStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != freshconfig.ModeExternal || st.Managed || !st.Editable || st.Preference || st.Configured {
		t.Fatalf("unexpected external GET status: %+v", st)
	}
	mu.Lock()
	if patchCount != 0 {
		t.Fatalf("external GET silently patched CPA %d times", patchCount)
	}
	mu.Unlock()

	// 2. Explicit PUT {"enabled": true} patches External CPA without persisting managed preference.
	rr = gatewayRequest(t, app, http.MethodPut, "plugins/store-source", `{"enabled":true}`, "application/json")
	if rr.Code != http.StatusOK {
		t.Fatalf("external PUT enable status=%d body=%s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != freshconfig.ModeExternal || st.Managed || !st.Preference || !st.Configured {
		t.Fatalf("unexpected external PUT enable status: %+v", st)
	}
	if _, found, err := app.legacyApp.Store.LoadCPAMPPluginSourceEnabled(t.Context()); err != nil || found {
		t.Fatalf("external PUT must not persist managed preference: found=%v err=%v", found, err)
	}
	mu.Lock()
	if patchCount != 1 || len(storeSources) != 2 || storeSources[0] != "https://custom.example/ext.json" || storeSources[1] != pluginstore.CPAMPStoreSourceURL {
		t.Fatalf("unexpected external store-sources after enable: patchCount=%d sources=%v", patchCount, storeSources)
	}
	mu.Unlock()

	// 3. Explicit PUT {"enabled": false} removes CPAMP source and keeps custom source.
	rr = gatewayRequest(t, app, http.MethodPut, "plugins/store-source", `{"enabled":false}`, "application/json")
	if rr.Code != http.StatusOK {
		t.Fatalf("external PUT disable status=%d body=%s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Configured || st.Preference {
		t.Fatalf("unexpected external PUT disable status: %+v", st)
	}
	mu.Lock()
	if len(storeSources) != 1 || storeSources[0] != "https://custom.example/ext.json" {
		t.Fatalf("unexpected external store-sources after disable: %v", storeSources)
	}
	mu.Unlock()
}

func TestUpgradeCanonicalPluginStoreSourceManagedAndExternal(t *testing.T) {
	t.Run("upgraded managed reconciles and toggles with persistence", func(t *testing.T) {
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
		t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

		mgmtKey := strings.Repeat("b", 64)
		clientKey := "cpamp-upg-client-key"
		var docMu sync.Mutex
		storeSources := []string{"https://custom.example/upg-managed.json"}

		cpaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			docMu.Lock()
			defer docMu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				plugins := map[string]any{"dir": "/data/runtime/supervisor/plugins", "enabled": true}
				if len(storeSources) > 0 {
					plugins["store-sources"] = append([]string(nil), storeSources...)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"config-version": 8,
					"access":         map[string]any{"api-keys": []string{clientKey}},
					"plugins":        plugins,
				})
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
				var body struct {
					StoreSources []string `json:"store-sources"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				storeSources = append([]string(nil), body.StoreSources...)
				_, _ = w.Write([]byte(`{"ok":true}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/v8/management/config/plugins/store-sources":
				storeSources = nil
				_, _ = w.Write([]byte(`{"ok":true}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer cpaSrv.Close()

		st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, "/upg-console", "/upg-gw")
		keyBytes, _, err := security.LoadOrCreateDataKey("", cfg.DataKeyPath)
		if err != nil {
			t.Fatal(err)
		}
		protector, err := security.NewProtector(keyBytes)
		if err != nil {
			t.Fatal(err)
		}
		sealedDestKey, err := protector.ProtectString(mgmtKey)
		if err != nil {
			t.Fatal(err)
		}
		qualifiedArtifact, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
		if err != nil {
			t.Fatal(err)
		}
		sourceIdentity := "external:sha256:" + strings.Repeat("c", 64)
		pluginsInit := false
		destPayload, _ := json.Marshal(upgradeDestinationRecord{
			BaseURL:           cpaSrv.URL,
			URLProved:         true,
			ManagementKey:     sealedDestKey,
			ServerFingerprint: "external:sha256:" + strings.Repeat("b", 64),
			Attempt:           1,
			OperationID:       upgradeManagedDestinationOperationID(sourceIdentity, 1),
			Intent: upgradeDestinationIntent{
				ExpectedRuntimeIdentity:   "rt-managed-1",
				ExpectedRuntimeGeneration: 7,
				ExpectedActiveArtifactID:  qualifiedArtifact,
				SourceIdentity:            sourceIdentity,
				SourceClass:               upgradeManagedDestinationClass,
				APIKeys:                   []string{clientKey},
				PluginsEnabled:            &pluginsInit,
			},
		})
		if _, err := st.SQLDB().Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?)`, upgradeImportDestinationSettingKey, string(destPayload), time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetEmbeddedRuntimeDesiredLifecycle(context.Background(), model.EmbeddedRuntimeDesiredRunning); err != nil {
			t.Fatal(err)
		}
		rt := &upgradeCanonicalTestRuntime{
			status: model.RuntimeObservedStatus{
				Identity:           "rt-managed-1",
				Generation:         19,
				ProtocolVersion:    "v1",
				State:              model.RuntimeStateReady,
				CPAObservedVersion: "v8.1.29",
				Capabilities:       model.RuntimeCapabilities{model.RuntimeCapabilityStart, model.RuntimeCapabilityStop, model.RuntimeCapabilityRestart},
				ActiveGatewayArtifact: &model.ActiveGatewayArtifact{
					Engine:     "cpa",
					ArtifactID: qualifiedArtifact,
					Version:    "v8.1.29",
				},
			},
		}
		serverApp := httpapi.New(cfg, st, nil)
		if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, func(context.Context) bool { return true }, upgradeCanonicalDependencies{
			Protector: protector,
			Runtime:   rt,
		}); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(Managed): %v", err)
		}
		ts := httptest.NewServer(serverApp.Handler())
		defer ts.Close()

		doReq := func(method, body string) *http.Response {
			var reader io.Reader
			if body != "" {
				reader = strings.NewReader(body)
			}
			req, err := http.NewRequest(method, ts.URL+"/upg-console/api/v2/plugins/store-source", reader)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}

		res := doReq(http.MethodGet, "")
		var stResp freshconfig.PluginStoreSourceStatus
		_ = json.NewDecoder(res.Body).Decode(&stResp)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || stResp.Mode != freshconfig.ModeManaged || !stResp.Managed || !stResp.Configured || !stResp.Preference {
			t.Fatalf("upgrade managed GET status=%d body=%+v", res.StatusCode, stResp)
		}

		res = doReq(http.MethodPut, `{"enabled":false}`)
		_ = json.NewDecoder(res.Body).Decode(&stResp)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || stResp.Configured || stResp.Preference {
			t.Fatalf("upgrade managed PUT disable status=%d body=%+v", res.StatusCode, stResp)
		}
		persisted, found, err := st.LoadCPAMPPluginSourceEnabled(t.Context())
		if err != nil || !found || persisted {
			t.Fatalf("upgrade managed persisted pref = (%v, %v, %v), want (false, true, nil)", persisted, found, err)
		}
	})

	t.Run("upgraded external is read-only on GET and explicit on PUT", func(t *testing.T) {
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
		t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

		extKey := strings.Repeat("a", 64)
		var docMu sync.Mutex
		storeSources := []string{"https://custom.example/upg-ext.json"}
		var patchHits atomic.Int32

		extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+extKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			docMu.Lock()
			defer docMu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"config-version": 8,
					"plugins": map[string]any{
						"enabled":       true,
						"store-sources": append([]string(nil), storeSources...),
					},
				})
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
				patchHits.Add(1)
				var body struct {
					StoreSources []string `json:"store-sources"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				storeSources = append([]string(nil), body.StoreSources...)
				_, _ = w.Write([]byte(`{"ok":true}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer extCPA.Close()

		st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
		if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    extCPA.URL,
				ManagementKey: extKey,
			},
		}); err != nil {
			t.Fatal(err)
		}
		serverApp := httpapi.New(cfg, st, nil)
		if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, func(context.Context) bool { return true }, upgradeCanonicalDependencies{}); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
		}
		ts := httptest.NewServer(serverApp.Handler())
		defer ts.Close()

		doReq := func(method, body string) *http.Response {
			var reader io.Reader
			if body != "" {
				reader = strings.NewReader(body)
			}
			req, err := http.NewRequest(method, ts.URL+"/ext-console/api/v2/plugins/store-source", reader)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}

		res := doReq(http.MethodGet, "")
		var stResp freshconfig.PluginStoreSourceStatus
		_ = json.NewDecoder(res.Body).Decode(&stResp)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || stResp.Mode != freshconfig.ModeExternal || stResp.Managed || !stResp.Editable || stResp.Configured {
			t.Fatalf("upgrade external GET status=%d body=%+v", res.StatusCode, stResp)
		}
		if patchHits.Load() != 0 {
			t.Fatalf("upgrade external GET must not mutate CPA, patchHits=%d", patchHits.Load())
		}

		res = doReq(http.MethodPut, `{"enabled":true}`)
		_ = json.NewDecoder(res.Body).Decode(&stResp)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || !stResp.Configured || !stResp.Preference || patchHits.Load() != 1 {
			t.Fatalf("upgrade external PUT enable status=%d body=%+v patchHits=%d", res.StatusCode, stResp, patchHits.Load())
		}
		if _, found, err := st.LoadCPAMPPluginSourceEnabled(t.Context()); err != nil || found {
			t.Fatalf("upgrade external PUT must not persist managed pref: found=%v err=%v", found, err)
		}
	})
}

func TestUpgradeCanonicalPluginStoreSourceExternalHoldAndAuthFailureRecording(t *testing.T) {
	t.Run("GET and PUT honor external credential hold cancellation and hold gate across upstream calls", func(t *testing.T) {
		t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
		t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

		extKey := strings.Repeat("a", 64)
		var docMu sync.Mutex
		storeSources := []string{"https://custom.example/hold.json"}
		var cpaHits atomic.Int32

		var blockMu sync.Mutex
		var blockMethod string
		var enteredCh chan struct{}
		var releaseCh chan struct{}

		extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cpaHits.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+extKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			blockMu.Lock()
			shouldBlock := blockMethod != "" && r.Method == blockMethod
			ent, rel := enteredCh, releaseCh
			blockMu.Unlock()
			if shouldBlock {
				select {
				case ent <- struct{}{}:
				default:
				}
				<-rel
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			docMu.Lock()
			defer docMu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"config-version": 8,
					"plugins": map[string]any{
						"enabled":       true,
						"store-sources": append([]string(nil), storeSources...),
					},
				})
			case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
				var body struct {
					StoreSources []string `json:"store-sources"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				storeSources = append([]string(nil), body.StoreSources...)
				_, _ = w.Write([]byte(`{"ok":true}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer extCPA.Close()

		ctx := context.Background()
		st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
		if err := st.SaveManagerConfig(ctx, model.ManagerConfig{
			CPAConnection: model.ManagerCPAConnectionConfig{
				CPABaseURL:    extCPA.URL,
				ManagementKey: extKey,
			},
		}); err != nil {
			t.Fatal(err)
		}
		keyBytes, _, err := security.LoadOrCreateDataKey("", cfg.DataKeyPath)
		if err != nil {
			t.Fatal(err)
		}
		protector, err := security.NewProtector(keyBytes)
		if err != nil {
			t.Fatal(err)
		}
		ws, closeWS, err := newUpgradeAPIKeysHandler(upgradeAPIKeysConfig{
			DB:        st.SQLDB(),
			Protector: protector,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(closeWS)

		serverApp := httpapi.New(cfg, st, nil)
		if err := attachCompletedUpgradeRouting(ctx, cfg, st, serverApp, ws.gatewayAdmitted, upgradeCanonicalDependencies{
			Protector: protector,
			Workspace: ws,
		}); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
		}

		doLocal := func(reqCtx context.Context, method, body string) *httptest.ResponseRecorder {
			var reader io.Reader
			if body != "" {
				reader = strings.NewReader(body)
			}
			req := httptest.NewRequest(method, "/ext-console/api/v2/plugins/store-source", reader).WithContext(reqCtx)
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			serverApp.Handler().ServeHTTP(rec, req)
			return rec
		}

		// 1. While credentialGate is held, canceled GET and PUT return 499 external_credential_wait_cancelled without contacting CPA.
		if !ws.credentialGate.acquire(ctx) {
			t.Fatal("failed to acquire credentialGate")
		}
		for _, tc := range []struct {
			method string
			body   string
		}{
			{http.MethodGet, ""},
			{http.MethodPut, `{"enabled":true}`},
		} {
			shortCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
			rec := doLocal(shortCtx, tc.method, tc.body)
			cancel()
			if rec.Code != statusClientClosedRequest || errorCode(t, rec) != externalCredentialWaitCancelled {
				t.Fatalf("%s while gate held = (%d, %s), want (%d, %q)",
					tc.method, rec.Code, rec.Body.String(), statusClientClosedRequest, externalCredentialWaitCancelled)
			}
		}
		if hits := cpaHits.Load(); hits != 0 {
			t.Fatalf("expected 0 CPA hits while credentialGate was held, got %d", hits)
		}
		ws.credentialGate.release()

		// 2. Active GET and PUT hold credentialGate across upstream CPA calls and release it upon completion.
		for _, tc := range []struct {
			name        string
			method      string
			body        string
			blockMethod string
		}{
			{"GET holds gate", http.MethodGet, "", http.MethodGet},
			{"PUT holds gate", http.MethodPut, `{"enabled":true}`, http.MethodPatch},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ent := make(chan struct{}, 1)
				rel := make(chan struct{})
				blockMu.Lock()
				blockMethod = tc.blockMethod
				enteredCh = ent
				releaseCh = rel
				blockMu.Unlock()

				doneCh := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					doneCh <- doLocal(ctx, tc.method, tc.body)
				}()

				select {
				case <-ent:
				case <-time.After(2 * time.Second):
					close(rel)
					t.Fatalf("%s did not reach upstream %s", tc.method, tc.blockMethod)
				}

				probeCtx, cancelProbe := context.WithTimeout(ctx, 30*time.Millisecond)
				acquired := ws.credentialGate.acquire(probeCtx)
				cancelProbe()
				if acquired {
					ws.credentialGate.release()
					close(rel)
					t.Fatalf("%s did not hold credentialGate during upstream %s", tc.method, tc.blockMethod)
				}

				close(rel)
				rec := <-doneCh
				if rec.Code != http.StatusOK {
					t.Fatalf("%s status=%d body=%s, want 200", tc.method, rec.Code, rec.Body.String())
				}

				blockMu.Lock()
				blockMethod = ""
				blockMu.Unlock()

				// Gate must be released once handler returns.
				verifyCtx, cancelVerify := context.WithTimeout(ctx, time.Second)
				if !ws.credentialGate.acquire(verifyCtx) {
					cancelVerify()
					t.Fatalf("%s leaked credentialGate after completion", tc.method)
				}
				ws.credentialGate.release()
				cancelVerify()
			})
		}
	})

	for _, tc := range []struct {
		name       string
		failStatus int
	}{
		{"401 unauthorized on write", http.StatusUnauthorized},
		{"403 forbidden on write", http.StatusForbidden},
	} {
		t.Run("PUT write-path "+tc.name+" records external auth failure", func(t *testing.T) {
			t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
			t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

			extKey := strings.Repeat("a", 64)
			var cpaHits atomic.Int32
			extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cpaHits.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+extKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("X-CPA-Version", "v8.1.29")
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"config-version": 8,
						"plugins": map[string]any{
							"enabled":       true,
							"store-sources": []string{"https://custom.example/auth-fail.json"},
						},
					})
				case r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins":
					w.WriteHeader(tc.failStatus)
				default:
					http.NotFound(w, r)
				}
			}))
			defer extCPA.Close()

			ctx := context.Background()
			st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
			if err := st.SaveManagerConfig(ctx, model.ManagerConfig{
				CPAConnection: model.ManagerCPAConnectionConfig{
					CPABaseURL:    extCPA.URL,
					ManagementKey: extKey,
				},
			}); err != nil {
				t.Fatal(err)
			}
			keyBytes, _, err := security.LoadOrCreateDataKey("", cfg.DataKeyPath)
			if err != nil {
				t.Fatal(err)
			}
			protector, err := security.NewProtector(keyBytes)
			if err != nil {
				t.Fatal(err)
			}
			ws, closeWS, err := newUpgradeAPIKeysHandler(upgradeAPIKeysConfig{
				DB:        st.SQLDB(),
				Protector: protector,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(closeWS)

			serverApp := httpapi.New(cfg, st, nil)
			if err := attachCompletedUpgradeRouting(ctx, cfg, st, serverApp, ws.gatewayAdmitted, upgradeCanonicalDependencies{
				Protector: protector,
				Workspace: ws,
			}); err != nil {
				t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
			}

			doLocal := func(method, body string) *httptest.ResponseRecorder {
				var reader io.Reader
				if body != "" {
					reader = strings.NewReader(body)
				}
				req := httptest.NewRequest(method, "/ext-console/api/v2/plugins/store-source", reader)
				req.Header.Set("Authorization", "Bearer "+adminKey)
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				rec := httptest.NewRecorder()
				serverApp.Handler().ServeHTTP(rec, req)
				return rec
			}

			rec := doLocal(http.MethodPut, `{"enabled":true}`)
			if rec.Code != http.StatusConflict || errorCode(t, rec) != freshconfig.ReasonManagementRejected {
				t.Fatalf("PUT write %d = (%d, %s), want (409, %q)", tc.failStatus, rec.Code, rec.Body.String(), freshconfig.ReasonManagementRejected)
			}

			hitsAfterWrite := cpaHits.Load()
			// Subsequent GET and PUT must be rejected locally via recorded rejection without contacting CPA.
			for _, follow := range []struct {
				method string
				body   string
			}{
				{http.MethodGet, ""},
				{http.MethodPut, `{"enabled":true}`},
			} {
				followRec := doLocal(follow.method, follow.body)
				if followRec.Code != http.StatusConflict || errorCode(t, followRec) != freshconfig.ReasonManagementRejected {
					t.Fatalf("follow-up %s = (%d, %s), want (409, %q)", follow.method, followRec.Code, followRec.Body.String(), freshconfig.ReasonManagementRejected)
				}
			}
			if got := cpaHits.Load(); got != hitsAfterWrite {
				t.Fatalf("expected recorded rejection to stop further CPA calls: hits=%d, want %d", got, hitsAfterWrite)
			}
		})
	}
}

func TestFreshAndUpgradeExternalPluginStoreSourceVersionUnsupportedParity(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")

	for _, tc := range []struct {
		name           string
		serveV8Config  bool
		wantConfigured bool
	}{
		{
			name:           "pre-v8 CPA returns 404 on v8 config and v7 header on v0 config",
			serveV8Config:  false,
			wantConfigured: false,
		},
		{
			name:           "unproven CPA serves v8 config without version header",
			serveV8Config:  true,
			wantConfigured: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extKey := strings.Repeat("a", 64)
			extCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+extKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
					if !tc.serveV8Config {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"config-version": 8,
						"plugins": map[string]any{
							"enabled":       true,
							"store-sources": []string{pluginstore.CPAMPStoreSourceURL},
						},
					})
				case r.Method == http.MethodGet && r.URL.Path == "/v0/management/config":
					w.Header().Set("X-CPA-Version", "v7.2.130")
					_, _ = w.Write([]byte(`{"port":8317}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer extCPA.Close()

			// 1. Fresh External status
			freshApp, closeFresh := newA3TestApp(t)
			defer closeFresh()
			record, err := freshApp.store.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			protectedKey, err := freshApp.protector.ProtectString(extKey)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := freshApp.store.Update(t.Context(), record.Operation.Identity, record.Operation.Revision, func(r *freshstore.Record) error {
				r.Operation.ProductComplete = true
				r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
					Strategy:         bootstrap.ConnectExternal,
					Stage:            "committed",
					TargetIdentity:   freshkeyapply.ExternalIdentity(extCPA.URL),
					TargetGeneration: 1,
				}
				r.Connection = &model.ManagerCPAConnectionConfig{
					CPABaseURL:    extCPA.URL,
					ManagementKey: protectedKey,
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			freshApp.gatewayConfig = freshconfig.New(freshApp.store, nil, func(op bootstrap.FreshOperation) bool {
				return op.Strategy.Strategy == bootstrap.ConnectExternal && op.Strategy.Stage == "committed"
			})
			freshApp.gatewayConfig.EnableExternal(func(context.Context, uint64) (string, string, error) {
				return extCPA.URL, extKey, nil
			})

			freshRR := gatewayRequest(t, freshApp, http.MethodGet, "plugins/store-source", "", "")
			if freshRR.Code != http.StatusOK {
				t.Fatalf("Fresh GET status=%d body=%s", freshRR.Code, freshRR.Body.String())
			}
			var freshStatus freshconfig.PluginStoreSourceStatus
			if err := json.Unmarshal(freshRR.Body.Bytes(), &freshStatus); err != nil {
				t.Fatal(err)
			}

			// 2. Upgrade External status
			st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.URL)
			if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
				CPAConnection: model.ManagerCPAConnectionConfig{
					CPABaseURL:    extCPA.URL,
					ManagementKey: extKey,
				},
			}); err != nil {
				t.Fatal(err)
			}
			serverApp := httpapi.New(cfg, st, nil)
			if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, func(context.Context) bool { return true }, upgradeCanonicalDependencies{}); err != nil {
				t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
			}
			upgReq := httptest.NewRequest(http.MethodGet, "/ext-console/api/v2/plugins/store-source", nil)
			upgReq.Header.Set("Authorization", "Bearer "+adminKey)
			upgRR := httptest.NewRecorder()
			serverApp.Handler().ServeHTTP(upgRR, upgReq)
			if upgRR.Code != http.StatusOK {
				t.Fatalf("Upgrade GET status=%d body=%s", upgRR.Code, upgRR.Body.String())
			}
			var upgradeStatus freshconfig.PluginStoreSourceStatus
			if err := json.Unmarshal(upgRR.Body.Bytes(), &upgradeStatus); err != nil {
				t.Fatal(err)
			}

			for label, got := range map[string]freshconfig.PluginStoreSourceStatus{
				"Fresh":   freshStatus,
				"Upgrade": upgradeStatus,
			} {
				if got.Mode != freshconfig.ModeExternal || got.Managed || got.Editable ||
					got.Reason != freshconfig.ReasonVersionUnsupported ||
					got.Configured != tc.wantConfigured || got.Preference != tc.wantConfigured {
					t.Fatalf("%s status = %+v, want mode=external managed=false editable=false configured=%v reason=%q",
						label, got, tc.wantConfigured, freshconfig.ReasonVersionUnsupported)
				}
			}
			if freshStatus != upgradeStatus {
				t.Fatalf("Fresh/Upgrade status mismatch:\nFresh:   %+v\nUpgrade: %+v", freshStatus, upgradeStatus)
			}
		})
	}
}

func TestFreshAndUpgradeManagedPluginStoreSourceGETSkipsReconcileWriteUnderWriteHold(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	t.Cleanup(func() {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
	})

	t.Run("fresh managed GET skips CPA config write while write hold is active", func(t *testing.T) {
		var mu sync.Mutex
		storeSources := []string{"https://custom.example/store.json"}
		var writeCount atomic.Int32

		cpaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"plugins": map[string]any{
						"enabled":       true,
						"dir":           "/srv/cpamp/plugins",
						"store-sources": append([]string(nil), storeSources...),
					},
				})
			case (r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins") ||
				(r.Method == http.MethodDelete && r.URL.Path == "/v8/management/config/plugins/store-sources"):
				writeCount.Add(1)
				_, _ = w.Write([]byte(`{"ok":true}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer cpaSrv.Close()

		app := newInstallationTestApplication(t)
		markFreshProductComplete(t, app)
		record, err := app.store.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.store.Update(t.Context(), record.Operation.Identity, record.Operation.Revision, func(r *freshstore.Record) error {
			r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
				Strategy:                      bootstrap.NewManaged,
				Stage:                         "committed",
				TargetIdentity:                "managed-target",
				TargetGeneration:              7,
				TargetArtifactID:              "sha256:" + strings.Repeat("b", 64),
				DestinationConnectionIdentity: "managed:sha256:" + strings.Repeat("c", 64),
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		app.gatewayConfig = freshconfig.New(app.store, func(context.Context, uint64) (string, error) {
			return "management-key", nil
		}, func(op bootstrap.FreshOperation) bool {
			return op.Strategy.Strategy == bootstrap.NewManaged && op.Strategy.Stage == "committed" &&
				strings.HasPrefix(op.Strategy.DestinationConnectionIdentity, "managed:sha256:")
		})
		app.gatewayConfig.EnableManaged(cpaSrv.URL)

		middleware.EngageProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		rr := gatewayRequest(t, app, http.MethodGet, "plugins/store-source", "", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("Fresh GET under write hold status=%d body=%s", rr.Code, rr.Body.String())
		}
		var st freshconfig.PluginStoreSourceStatus
		if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode != freshconfig.ModeManaged || !st.Managed || !st.Preference || st.Configured {
			t.Fatalf("unexpected Fresh GET status under write hold: %+v", st)
		}
		if writeCount.Load() != 0 {
			t.Fatalf("Fresh GET wrote CPA config %d times under write hold", writeCount.Load())
		}
	})

	t.Run("upgrade managed GET skips CPA config write while write hold is active", func(t *testing.T) {
		mgmtKey := strings.Repeat("b", 64)
		clientKey := "cpamp-upg-client-key"
		var writeCount atomic.Int32

		cpaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+mgmtKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"config-version": 8,
					"access":         map[string]any{"api-keys": []string{clientKey}},
					"plugins": map[string]any{
						"dir":           "/data/runtime/supervisor/plugins",
						"enabled":       true,
						"store-sources": []string{"https://custom.example/upg-managed.json"},
					},
				})
			case (r.Method == http.MethodPatch && r.URL.Path == "/v8/management/config/plugins") ||
				(r.Method == http.MethodDelete && r.URL.Path == "/v8/management/config/plugins/store-sources"):
				writeCount.Add(1)
				_, _ = w.Write([]byte(`{"ok":true}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer cpaSrv.Close()

		st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, "/upg-console", "/upg-gw")
		keyBytes, _, err := security.LoadOrCreateDataKey("", cfg.DataKeyPath)
		if err != nil {
			t.Fatal(err)
		}
		protector, err := security.NewProtector(keyBytes)
		if err != nil {
			t.Fatal(err)
		}
		sealedDestKey, err := protector.ProtectString(mgmtKey)
		if err != nil {
			t.Fatal(err)
		}
		qualifiedArtifact, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
		if err != nil {
			t.Fatal(err)
		}
		sourceIdentity := "external:sha256:" + strings.Repeat("c", 64)
		pluginsInit := false
		destPayload, _ := json.Marshal(upgradeDestinationRecord{
			BaseURL:           cpaSrv.URL,
			URLProved:         true,
			ManagementKey:     sealedDestKey,
			ServerFingerprint: "external:sha256:" + strings.Repeat("b", 64),
			Attempt:           1,
			OperationID:       upgradeManagedDestinationOperationID(sourceIdentity, 1),
			Intent: upgradeDestinationIntent{
				ExpectedRuntimeIdentity:   "rt-managed-1",
				ExpectedRuntimeGeneration: 7,
				ExpectedActiveArtifactID:  qualifiedArtifact,
				SourceIdentity:            sourceIdentity,
				SourceClass:               upgradeManagedDestinationClass,
				APIKeys:                   []string{clientKey},
				PluginsEnabled:            &pluginsInit,
			},
		})
		if _, err := st.SQLDB().Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?)`, upgradeImportDestinationSettingKey, string(destPayload), time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetEmbeddedRuntimeDesiredLifecycle(context.Background(), model.EmbeddedRuntimeDesiredRunning); err != nil {
			t.Fatal(err)
		}
		rt := &upgradeCanonicalTestRuntime{
			status: model.RuntimeObservedStatus{
				Identity:           "rt-managed-1",
				Generation:         19,
				ProtocolVersion:    "v1",
				State:              model.RuntimeStateReady,
				CPAObservedVersion: "v8.1.29",
				Capabilities:       model.RuntimeCapabilities{model.RuntimeCapabilityStart, model.RuntimeCapabilityStop, model.RuntimeCapabilityRestart},
				ActiveGatewayArtifact: &model.ActiveGatewayArtifact{
					Engine:     "cpa",
					ArtifactID: qualifiedArtifact,
					Version:    "v8.1.29",
				},
			},
		}
		serverApp := httpapi.New(cfg, st, nil)
		if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, func(context.Context) bool { return true }, upgradeCanonicalDependencies{
			Protector: protector,
			Runtime:   rt,
		}); err != nil {
			t.Fatalf("attachCompletedUpgradeRouting(Managed): %v", err)
		}

		middleware.EngageProcessTrialHold()
		defer middleware.ReleaseProcessTrialHold()

		req := httptest.NewRequest(http.MethodGet, "/upg-console/api/v2/plugins/store-source", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rr := httptest.NewRecorder()
		serverApp.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("Upgrade GET under write hold status=%d body=%s", rr.Code, rr.Body.String())
		}
		var stResp freshconfig.PluginStoreSourceStatus
		if err := json.Unmarshal(rr.Body.Bytes(), &stResp); err != nil {
			t.Fatal(err)
		}
		if stResp.Mode != freshconfig.ModeManaged || !stResp.Managed || !stResp.Preference || stResp.Configured {
			t.Fatalf("unexpected Upgrade GET status under write hold: %+v", stResp)
		}
		if writeCount.Load() != 0 {
			t.Fatalf("Upgrade GET wrote CPA config %d times under write hold", writeCount.Load())
		}
	})
}
