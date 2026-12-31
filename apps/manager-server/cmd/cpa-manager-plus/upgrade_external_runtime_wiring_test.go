package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	identitystore "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	bootstrapservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrap"
	collectorservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	cpaupdateservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaupdate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshrouting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	runtimeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/runtime"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

const (
	upgradeWiringPrefix    = "/upgrade-console"
	upgradeWiringBridge    = upgradeWiringPrefix + "/api/v2/cpamp"
	upgradeWiringV8Files   = "/v8/management/credentials"
	upgradeWiringV0Files   = "/v0/management/auth-files"
	upgradeWiringRuntimeID = "wiring-embedded"
	upgradeWiringToken     = "wiring-runtime-token"
)

func TestUpgradeRuntimeWiringExternal(t *testing.T) {
	for _, state := range []model.RuntimeState{model.RuntimeStateOffline, model.RuntimeStateReady} {
		t.Run(string(state), func(t *testing.T) {
			upstream, takeCalls := newUpgradeWiringCPA(t, nil)
			st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, upgradeWiringPrefix, upstream.URL)
			supervisor := newUpgradeWiringSupervisor(t, state, upgradeWiringRuntimeID, "sha256:"+strings.Repeat("a", 64))
			configureUpgradeWiringRuntime(t, &cfg, supervisor.server.URL)

			// A committed External binding need not have manager_config or setup.
			// Give normal Bootstrap a state to migrate, not an external env hint.
			if err := st.SaveBootstrapState(t.Context(), store.BootstrapState{Version: 1}); err != nil {
				t.Fatal(err)
			}
			if _, err := bootstrapservice.Run(t.Context(), cfg, st, false); err != nil {
				t.Fatalf("bootstrap external: %v", err)
			}
			if _, found, err := st.LoadEmbeddedRuntimeDesiredState(t.Context()); err != nil || found {
				t.Fatalf("external bootstrap seeded Embedded desired state: found=%v err=%v", found, err)
			}
			if _, err := st.SetEmbeddedRuntimeDesiredLifecycle(t.Context(), model.EmbeddedRuntimeDesiredRunning); err != nil {
				t.Fatal(err)
			}
			intentID := seedUpgradeWiringPendingDelete(t, st)
			start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
			start.BeginWritableStartup()
			t.Cleanup(start.BeginShutdown)
			gate := middleware.NewTrialHoldGate(false, cfg.RuntimeTokenFile)
			gate.SetTrialReadinessFunc(start.TrialReadiness)
			managerHandler := gate.Wrap(start)
			firstPublication := make(chan *httptest.ResponseRecorder, 1)
			var firstAuthority sync.Once
			managerHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == freshrouting.AuthorityPath {
					firstAuthority.Do(func() {
						req := httptest.NewRequest(http.MethodGet, middleware.TrialReadinessPath, nil)
						req.RemoteAddr = "127.0.0.1:12345"
						req.Header.Set("Authorization", "Bearer "+upgradeWiringToken)
						res := httptest.NewRecorder()
						managerHandler.ServeHTTP(res, req)
						firstPublication <- res
					})
				}
				managerHandler.ServeHTTP(w, r)
			}))
			t.Cleanup(managerHTTP.Close)
			ingress := newUpgradeIngressCallbackHarness(t, func() string { return managerHTTP.URL })
			t.Setenv("CPAMP_INGRESS_CONTROL_URL", ingress.control.URL)

			wiring, _, err := wireUpgradeWiringFixture(t, st, cfg, start)
			if err != nil {
				t.Fatal(err)
			}
			if wiring.canonical == nil || wiring.canonical.runtime != nil || wiring.canonical.artifact != nil || wiring.canonical.workspace.runtime != nil ||
				wiring.runtimeReconciler != nil || wiring.identityWorker != nil {
				t.Fatal("completed External graph has missing canonical authority or unexpected Embedded resources")
			}
			select {
			case readiness := <-firstPublication:
				var got middleware.TrialReadinessStatus
				assertUpgradeWiringJSON(t, readiness, &got)
				if got != (middleware.TrialReadinessStatus{Required: false, Ready: true, Reason: "external_mode"}) {
					t.Fatalf("readiness at first Ingress publication: %+v", got)
				}
			default:
				t.Fatal("first synchronous Ingress publication did not reach Manager authority")
			}
			ingress.mu.Lock()
			published := ingress.state
			ingress.mu.Unlock()
			if !published.Committed || published.Target != upgradeWiringPrefix {
				t.Fatalf("initial Ingress publication did not converge: %+v", published)
			}
			var wg sync.WaitGroup
			wiring.startWorkers(t.Context(), &wg)
			wg.Wait() // External has no Runtime or identity reconciliation goroutine.

			for _, tc := range []struct {
				path, name, account string
				status              int
			}{
				{upgradeWiringV0Files, "shared.json", "wrong-account", http.StatusConflict},
				{upgradeWiringV8Files, "shared.json", "external-account", http.StatusOK},
				{upgradeWiringV0Files, "legacy.json", "external-account", http.StatusOK},
				{upgradeWiringV8Files, "missing.json", "external-account", http.StatusNotFound},
			} {
				res := serveUpgradeWiringRequest(t, start, upgradeWiringDelete(t, upgradeWiringBridge+tc.path, adminKey, tc.name, tc.account))
				if res.Code != tc.status {
					t.Fatalf("DELETE %s name=%s: %d %s, want %d", tc.path, tc.name, res.Code, res.Body.String(), tc.status)
				}
				calls := takeCalls()
				var gotDeletes []string
				preflight := false
				for _, call := range calls {
					if call == "GET "+upgradeWiringV8Files+"?name="+tc.name || call == "GET "+upgradeWiringV0Files+"?name="+tc.name {
						preflight = true
					}
					if strings.HasPrefix(call, http.MethodDelete+" ") {
						if !preflight {
							t.Fatalf("upstream DELETE before inventory preflight: %v", calls)
						}
						gotDeletes = append(gotDeletes, call)
					}
				}
				var wantDeletes []string
				if tc.status == http.StatusOK {
					wantDeletes = []string{"DELETE " + tc.path + "?name=" + tc.name}
				}
				if !preflight || !slices.Equal(gotDeletes, wantDeletes) {
					t.Fatalf("upstream calls for %s name=%s = %v, want preflight and deletes %v", tc.path, tc.name, calls, wantDeletes)
				}
			}

			var update cpaupdateservice.Status
			assertUpgradeWiringJSON(t, getUpgradeWiringResource(t, start, adminKey, "/usage-service/runtime/updates"), &update)
			if update.Mode != model.RuntimeModeExternal || update.State != cpaupdateservice.StateManagedExternally {
				t.Fatalf("external CPA update projection: %+v", update)
			}
			var configBody struct{ RuntimeMode string }
			assertUpgradeWiringJSON(t, getUpgradeWiringResource(t, start, adminKey, "/usage-service/config"), &configBody)
			if configBody.RuntimeMode != "external" {
				t.Fatalf("usage-service/config runtimeMode = %q", configBody.RuntimeMode)
			}
			var info struct{ Mode string }
			assertUpgradeWiringJSON(t, getUpgradeWiringResource(t, start, adminKey, "/usage-service/info"), &info)
			if info.Mode != "embedded" {
				t.Fatalf("usage-service/info compatibility mode = %q", info.Mode)
			}
			repo := st.Identities.(identitystore.CredentialDeleteRepository)
			sources, err := repo.PendingCredentialDeleteSources(t.Context(), upgradeWiringRuntimeID)
			if err != nil || len(sources) != 1 || sources[0].IntentID != intentID {
				t.Fatalf("External mutated the old Embedded journal: sources=%+v err=%v", sources, err)
			}
			if supervisor.calls.Load() != 0 {
				t.Fatalf("External made %d requests to the local Supervisor", supervisor.calls.Load())
			}
		})
	}
}

func TestUpgradeRuntimeWiringManaged(t *testing.T) {
	upstream, takeCalls := newUpgradeWiringCPA(t, nil)
	st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
	supervisor := configureUpgradeWiringManaged(t, st, &cfg, upstream.URL, model.RuntimeStateOffline, upgradeWiringRuntimeID)
	start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
	t.Cleanup(start.BeginShutdown)
	wiring, app, err := wireUpgradeWiringFixture(t, st, cfg, start)
	if err != nil {
		t.Fatal(err)
	}
	if wiring.canonical == nil || wiring.runtimeReconciler == nil || wiring.identityWorker == nil || wiring.canonical.artifact == nil {
		t.Fatal("Managed Embedded graph is incomplete")
	}
	if _, ok := wiring.canonical.runtime.(*runtimeservice.EmbeddedClient); !ok {
		t.Fatalf("Managed canonical runtime = %T, want raw Embedded client", wiring.canonical.runtime)
	}

	// Observe a real Start at the Supervisor while upgradeDesiredStateStore
	// holds the same lock used by canonical lifecycle operations. A reconciler
	// using the adapter cannot reach the Supervisor and times out instead.
	onStart := func() {
		if len(wiring.canonical.runtimeLifecycleMu.tokenCh()) != 0 {
			t.Error("Managed reconciler did not hold the canonical lifecycle lock")
		}
	}
	supervisor.onStart.Store(&onStart)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := wiring.runtimeReconciler.ReconcileOnce(ctx); err != nil || supervisor.starts.Load() != 1 {
		t.Fatalf("Managed offline reconciliation: starts=%d err=%v", supervisor.starts.Load(), err)
	}

	// A local evidence change is rejected both at the public route and at
	// the proxy boundary which runs independently of canonical HTTP routing.
	if _, err := st.SQLDB().Exec(`update upgrade_operations set source_fingerprint_after = ? where id = 1`, "sha256:"+strings.Repeat("f", 64)); err != nil {
		t.Fatal(err)
	}
	res := serveUpgradeWiringRequest(t, start, upgradeWiringDelete(t, upgradeWiringBridge+upgradeWiringV8Files, adminKey, "shared.json", "external-account"))
	if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "upgrade_authority_unavailable") {
		t.Fatalf("Managed DELETE with drifted upgrade evidence: %d %s", res.Code, res.Body.String())
	}
	_, release, code, err := app.AppContext().ProxyService.AcquireRequestAuthFileMutation(upgradeWiringDelete(t, upgradeWiringV8Files, adminKey, "shared.json", "external-account"))
	release()
	if code != http.StatusServiceUnavailable || err == nil || len(takeCalls()) != 0 {
		t.Fatalf("proxy did not fail closed on evidence drift: code=%d err=%v", code, err)
	}
}

func TestUpgradeRuntimeWiringManagedOfflineBridgeFailClosed(t *testing.T) {
	const identitiesHeader = "X-CPAMP-Auth-File-Delete-Identities"
	const physicalNameHeader = "X-CPAMP-Auth-File-Physical-Name"
	const authorityError = "upgrade_authority_unavailable"
	for _, tc := range []struct {
		name, runtimeID string
		change          func(*http.Request)
	}{
		{"all_omitted", upgradeWiringRuntimeID, nil},
		{"all_false", upgradeWiringRuntimeID, func(r *http.Request) {
			r.URL.RawQuery += "&all=false"
		}},
		{"all_true", upgradeWiringRuntimeID, func(r *http.Request) {
			r.URL.RawQuery = "all=true"
		}},
		{"blank_identities", upgradeWiringRuntimeID, func(r *http.Request) {
			r.Header.Set(identitiesHeader, "   ")
			r.Header.Del(physicalNameHeader)
		}},
		{"physical_name_only", upgradeWiringRuntimeID, func(r *http.Request) {
			r.Header.Del(identitiesHeader)
		}},
		{"json_body_delete", upgradeWiringRuntimeID, func(r *http.Request) {
			r.URL.RawQuery = ""
			r.Header.Del(identitiesHeader)
			r.Header.Del(physicalNameHeader)
			r.Header.Set("Content-Type", "application/json")
		}},
		{"identity_mismatch", "other-runtime", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream, takeCalls := newUpgradeWiringCPA(t, nil)
			st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
			supervisor := configureUpgradeWiringManaged(t, st, &cfg, upstream.URL, model.RuntimeStateOffline, tc.runtimeID)
			intentID := seedUpgradeWiringPendingDelete(t, st)
			start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
			t.Cleanup(start.BeginShutdown)
			_, app, err := wireUpgradeWiringFixture(t, st, cfg, start)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{upgradeWiringV8Files, upgradeWiringV0Files} {
				req := upgradeWiringDelete(t, upgradeWiringBridge+path, adminKey, "shared.json", "external-account")
				var bodyReads atomic.Int32
				if tc.change != nil {
					tc.change(req)
				}
				if tc.name == "json_body_delete" {
					req.Body = &upgradeWiringUnreadBody{reads: &bodyReads}
				}
				before := supervisor.calls.Load()
				res := serveUpgradeWiringRequest(t, start, req)
				if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), authorityError) {
					t.Errorf("DELETE %s: %d %s, want 503 %s", path, res.Code, res.Body.String(), authorityError)
				}
				if bodyReads.Load() != 0 {
					t.Errorf("DELETE %s read request body %d times before runtime check", path, bodyReads.Load())
				}
				if got := supervisor.calls.Load() - before; got != 1 {
					t.Errorf("DELETE %s contacted Supervisor %d times, want 1", path, got)
				}
				if calls := takeCalls(); len(calls) != 0 {
					t.Errorf("DELETE %s contacted CPA: %v", path, calls)
				}
			}
			// Direct proxy boundary still enforces the runtime fence (502) for a
			// verified delete against an offline Supervisor without forwarding DELETE.
			if tc.name == "all_omitted" {
				proxyReq := upgradeWiringDelete(t, upgradeWiringV8Files, adminKey, "legacy.json", "external-account")
				proxyReq = proxyReq.WithContext(proxysvc.WithSavedSetupOverride(proxyReq.Context(), upstream.URL, strings.Repeat("a", 64)))
				proxyRes := httptest.NewRecorder()
				app.AppContext().ProxyService.ProxyManagement(proxyRes, proxyReq, func(w http.ResponseWriter, status int, err error) {
					http.Error(w, err.Error(), status)
				})
				if proxyRes.Code != http.StatusBadGateway || !strings.Contains(proxyRes.Body.String(), "credential delete runtime fence unavailable") {
					t.Errorf("proxy offline DELETE: %d %s, want 502 runtime fence unavailable", proxyRes.Code, proxyRes.Body.String())
				}
				for _, call := range takeCalls() {
					if strings.HasPrefix(call, http.MethodDelete+" ") {
						t.Errorf("proxy offline DELETE forwarded upstream: %s", call)
					}
				}
			}
			repo := st.Identities.(identitystore.CredentialDeleteRepository)
			pending, err := repo.PendingCredentialDeleteSources(t.Context(), upgradeWiringRuntimeID)
			if err != nil || len(pending) != 1 || pending[0].IntentID != intentID {
				t.Errorf("offline bridge mutated pending journal: pending=%+v err=%v", pending, err)
			}
		})
	}
}

func TestUpgradeRuntimeWiringManagedReadyVerifiedDelete(t *testing.T) {
	st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
	if _, err := st.Identities.ApplyPassiveSnapshot(t.Context(), identitystore.ReconcileSnapshotParams{
		RuntimeIdentity: upgradeWiringRuntimeID, ObservedRuntimeGeneration: 1, NowMS: 1000,
		Credentials: []identitystore.CredentialSnapshotItem{
			{SourceAuthID: "source-shared.json", PhysicalName: "shared.json", Provider: "codex"},
			{SourceAuthID: "source-legacy.json", PhysicalName: "legacy.json", Provider: "codex"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	repo := st.Identities.(identitystore.CredentialDeleteRepository)
	upstream, takeCalls := newUpgradeWiringCPA(t, func(r *http.Request) {
		name := r.URL.Query().Get("name")
		pending, err := repo.PendingCredentialDeleteSources(r.Context(), upgradeWiringRuntimeID)
		if err != nil || len(pending) != 1 || pending[0].IntentID == "" || pending[0].PhysicalName != name {
			t.Errorf("at CPA DELETE %q, pending journal = %+v, err=%v", name, pending, err)
		}
	})
	configureUpgradeWiringManaged(t, st, &cfg, upstream.URL, model.RuntimeStateReady, upgradeWiringRuntimeID)
	start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
	t.Cleanup(start.BeginShutdown)
	if _, _, err := wireUpgradeWiringFixture(t, st, cfg, start); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, name string }{
		{upgradeWiringV8Files, "shared.json"},
		{upgradeWiringV0Files, "legacy.json"},
	} {
		// The request deadline also bounds a regression that acquires the same lock twice.
		res := serveUpgradeWiringRequest(t, start, upgradeWiringDelete(t, upgradeWiringBridge+tc.path, adminKey, tc.name, "external-account"))
		if res.Code != http.StatusOK {
			t.Fatalf("DELETE %s: %d %s, want 200", tc.path, res.Code, res.Body.String())
		}
		inventory := "GET " + upgradeWiringV8Files
		selector := "?name=" + tc.name
		wantCalls := []string{inventory + selector, inventory + selector, "DELETE " + tc.path + selector, inventory,
			"GET " + upgradeWiringV8Files + "/download?name=" + tc.name}
		// Managed initialization can also read CPA config; assert the credential traffic separately.
		var calls []string
		for _, call := range takeCalls() {
			if call != "GET /v8/management/config" {
				calls = append(calls, call)
			}
		}
		if !slices.Equal(calls, wantCalls) {
			t.Errorf("DELETE %s CPA calls = %v, want %v", tc.path, calls, wantCalls)
		}
		if pending, err := repo.PendingCredentialDeleteSources(t.Context(), upgradeWiringRuntimeID); err != nil || len(pending) != 0 {
			t.Errorf("after DELETE %s pending journal = %+v, err=%v", tc.path, pending, err)
		}
	}
}

func TestUpgradeRuntimeWiringManagedMissingMutationServices(t *testing.T) {
	upstream, takeCalls := newUpgradeWiringCPA(t, nil)
	st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
	configureUpgradeWiringManaged(t, st, &cfg, upstream.URL, model.RuntimeStateReady, upgradeWiringRuntimeID)
	start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
	t.Cleanup(start.BeginShutdown)
	_, app, err := wireUpgradeWiringFixture(t, st, cfg, start)
	if err != nil {
		t.Fatal(err)
	}
	proxy := app.AppContext().ProxyService
	// Fault injection only: no request is active and no worker has started.
	proxy.SetCredentialDeleteService(nil)
	proxy.SetAPIKeyMutationService(nil)
	for _, path := range []string{upgradeWiringV8Files, upgradeWiringV0Files} {
		for _, suffix := range []string{"", "&all=false"} {
			req := upgradeWiringDelete(t, upgradeWiringBridge+path, adminKey, "shared.json", "external-account")
			req.URL.RawQuery += suffix
			res := serveUpgradeWiringRequest(t, start, req)
			if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "embedded mutation fence is unavailable") {
				t.Errorf("Managed credential delete %s with missing journal: %d %s", req.URL.RequestURI(), res.Code, res.Body.String())
			}
		}
	}
	// The bridge reserves client-key writes for its native workspace. Exercise
	// the proxy's API-key fence independently, with the same installed policy.
	res := httptest.NewRecorder()
	req := upgradeWiringRequest(t, http.MethodPut, "/v0/management/api-keys", adminKey, `["sk-fixture"]`)
	proxy.ProxyManagement(res, req, func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	})
	if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "embedded mutation fence is unavailable") {
		t.Fatalf("Managed API-key proxy with missing journal: %d %s", res.Code, res.Body.String())
	}
	for _, call := range takeCalls() {
		if call != "GET /v8/management/config" {
			t.Fatalf("Managed without mutation wiring contacted CPA: %s", call)
		}
	}
}

func TestUpgradeRuntimeWiringLegacyAndInvalidAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, statement, wantCode string
	}{
		{"legacy", `delete from upgrade_operations`, ""},
		{"unfinished", `update upgrade_operations set stage = 'cpa_import', last_forward_stage = 'cpa_import', verification = '{}', routing_committed = 0, inference_committed = 0`, "upgrade_not_complete"},
		{"bad_evidence", `update upgrade_operations set verification = '{}'`, "upgrade_authority_unavailable"},
		{"bad_routing", `update upgrade_operations set control_base_path = '/usage-service'`, "upgrade_authority_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, cfg, adminKey := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
			if _, err := st.SQLDB().Exec(tc.statement); err != nil {
				t.Fatal(err)
			}
			supervisor := newUpgradeWiringSupervisor(t, model.RuntimeStateOffline, upgradeWiringRuntimeID, "sha256:"+strings.Repeat("a", 64))
			configureUpgradeWiringRuntime(t, &cfg, supervisor.server.URL)
			seedUpgradeWiringPendingDelete(t, st)
			start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
			start.BeginWritableStartup()
			t.Cleanup(start.BeginShutdown)
			wiring, app, err := wireUpgradeWiringFixture(t, st, cfg, start)
			if tc.wantCode == "" {
				if err != nil || wiring.canonical != nil || wiring.runtimeReconciler == nil || wiring.identityWorker == nil || !start.ready.Load() {
					t.Fatalf("legacy Embedded graph not preserved: err=%v graph=%+v ready=%v", err, wiring, start.ready.Load())
				}
				_, release, _, err := app.AppContext().ProxyService.AcquireRequestAuthFileMutation(upgradeWiringDelete(t, upgradeWiringV0Files, adminKey, "shared.json", "external-account"))
				release()
				if !errors.Is(err, identitystore.ErrPendingCredentialDelete) {
					t.Fatalf("legacy Embedded mutation service did not guard pending intent: %v", err)
				}
				return
			}
			if err == nil || wiring.canonical != nil || wiring.runtimeReconciler != nil || wiring.identityWorker != nil || start.ready.Load() {
				t.Fatalf("invalid upgrade mounted an Embedded graph: err=%v graph=%+v ready=%v", err, wiring, start.ready.Load())
			}
			health := serveUpgradeWiringRequest(t, start, upgradeWiringRequest(t, http.MethodGet, bootstrap.FixedLivenessPath, "", ""))
			if health.Code != http.StatusServiceUnavailable || strings.TrimSpace(health.Body.String()) != `{"ok":false}` {
				t.Errorf("startup health with invalid upgrade: %d %s", health.Code, health.Body.String())
			}
			public := getUpgradeWiringResource(t, start, adminKey, "/usage-service/info")
			if public.Code != http.StatusNotFound {
				t.Errorf("startup exposed product route with invalid upgrade: %d %s", public.Code, public.Body.String())
			}
			res := getUpgradeWiringResource(t, app.Handler(), adminKey, "/usage-service/info")
			if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), tc.wantCode) || supervisor.calls.Load() != 0 {
				t.Fatalf("invalid upgrade: HTTP=%d %s Supervisor calls=%d", res.Code, res.Body.String(), supervisor.calls.Load())
			}
		})
	}
}

func TestUpgradeRuntimeWiringLegacyExternal(t *testing.T) {
	st, cfg, _ := seedCompletedManagedUpgradeStore(t, upgradeWiringPrefix, "/upgrade-api")
	if _, err := st.SQLDB().Exec(`delete from upgrade_operations`); err != nil {
		t.Fatal(err)
	}
	upstream, _ := newUpgradeWiringCPA(t, nil)
	if err := st.SaveManagerConfig(t.Context(), model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL: upstream.URL, ManagementKey: strings.Repeat("a", 64),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if cfg.EmbeddedRuntimeConfigured() {
		t.Fatal("legacy External fixture configured an Embedded runtime")
	}
	start := newStartupHTTPHandler(bootstrap.PublicDiscovery{})
	start.BeginWritableStartup()
	t.Cleanup(start.BeginShutdown)
	wiring, app, err := wireUpgradeWiringFixture(t, st, cfg, start)
	if err != nil || wiring.canonical != nil || wiring.runtimeReconciler != nil || wiring.identityWorker != nil {
		t.Fatalf("legacy External graph: err=%v graph=%+v", err, wiring)
	}
	if status, err := app.AppContext().CPAUpdateService.Status(t.Context()); err != nil || status.Mode != model.RuntimeModeExternal || status.State != cpaupdateservice.StateManagedExternally {
		t.Errorf("legacy External CPA update status: %+v, err=%v", status, err)
	}
	if got, ok := start.TrialReadiness(t.Context()); !ok || got != (middleware.TrialReadinessStatus{Ready: true, Reason: "external_mode"}) {
		t.Errorf("legacy External trial readiness = %+v, available=%v", got, ok)
	}
	var health struct{ OK bool }
	assertUpgradeWiringJSON(t, serveUpgradeWiringRequest(t, start, upgradeWiringRequest(t, http.MethodGet, bootstrap.FixedLivenessPath, "", "")), &health)
	if !health.OK {
		t.Error("legacy External startup health is not ready")
	}
}

type upgradeWiringUnreadBody struct {
	reads *atomic.Int32
}

func (b *upgradeWiringUnreadBody) Read(_ []byte) (int, error) {
	b.reads.Add(1)
	return 0, io.EOF
}

func (b *upgradeWiringUnreadBody) Close() error { return nil }

func setUpgradeWiringTestWeb(t *testing.T) {
	t.Helper()
	prev := testUpgradeFullWebDist
	testUpgradeFullWebDist = fstest.MapFS{
		"index.html":               {Data: []byte(`<!doctype html><html><head><script type="module" src="./assets/index-AbCd1234.js"></script><script>__CPAMP_ROUTING_CONTEXT__</script></head><body><div id="root"></div></body></html>`)},
		"assets/index-AbCd1234.js": {Data: []byte(`console.log('upgrade-wiring');`)},
	}
	t.Cleanup(func() { testUpgradeFullWebDist = prev })
}

func wireUpgradeWiringFixture(t *testing.T, st *store.Store, cfg config.Config, start *startupHTTPHandler) (*legacyOrUpgradeRuntimeWiring, *httpapi.Server, error) {
	t.Helper()
	protector := upgradeWiringProtector(t, cfg)
	manager := collector.NewManager(cfg, st)
	collectorWorker := worker.NewCollectorWorker(cfg, st, collectorservice.New(manager))
	app := httpapi.New(cfg, st, manager)
	ctx, cancel := context.WithCancel(t.Context())
	wiring, err := wireLegacyOrUpgradeRuntime(ctx, cfg, st, app, manager, collectorWorker, protector, start, nil)
	t.Cleanup(func() {
		cancel()
		wiring.canonical.Wait()
		wiring.close()
	})
	return wiring, app, err
}

func upgradeWiringProtector(t *testing.T, cfg config.Config) *security.Protector {
	t.Helper()
	protector, err := resolveUpgradeProtector(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return protector
}

func configureUpgradeWiringRuntime(t *testing.T, cfg *config.Config, runtimeURL string) {
	t.Helper()
	tokenFile := filepath.Join(t.TempDir(), "runtime.token")
	if err := os.WriteFile(tokenFile, []byte(upgradeWiringToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPAMP_RUNTIME_URL", runtimeURL)
	t.Setenv("CPAMP_RUNTIME_TOKEN_FILE", tokenFile)
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	cfg.RuntimeURL, cfg.RuntimeTokenFile = os.Getenv("CPAMP_RUNTIME_URL"), os.Getenv("CPAMP_RUNTIME_TOKEN_FILE")
	if !cfg.EmbeddedRuntimeConfigured() {
		t.Fatal("fixture must have both Embedded runtime settings")
	}
}

func seedUpgradeWiringPendingDelete(t *testing.T, st *store.Store) string {
	t.Helper()
	if _, err := st.Identities.ApplyPassiveSnapshot(t.Context(), identitystore.ReconcileSnapshotParams{
		RuntimeIdentity: upgradeWiringRuntimeID, ObservedRuntimeGeneration: 1, NowMS: 1000,
		Credentials: []identitystore.CredentialSnapshotItem{{SourceAuthID: "old-embedded-source", PhysicalName: "shared.json", Provider: "codex"}},
	}); err != nil {
		t.Fatal(err)
	}
	repo := st.Identities.(identitystore.CredentialDeleteRepository)
	intent, err := repo.PrepareCredentialDelete(t.Context(), identitystore.PrepareCredentialDeleteParams{
		RuntimeIdentity: upgradeWiringRuntimeID, ObservedRuntimeGeneration: 1, NowMS: 2000,
		PhysicalName: "shared.json", SourceAuthIDs: []string{"old-embedded-source"}, OwnerInstance: "old-startup-instance",
	})
	if err != nil || intent == "" {
		t.Fatalf("seed pending delete: id=%q err=%v", intent, err)
	}
	return intent
}

func configureUpgradeWiringManaged(t *testing.T, st *store.Store, cfg *config.Config, upstreamURL string, state model.RuntimeState, runtimeID string) *upgradeWiringSupervisor {
	t.Helper()
	setUpgradeWiringTestWeb(t)
	artifact, err := freshstrategy.QualifiedUpgradeAdoptionArtifactID()
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newUpgradeWiringSupervisor(t, state, runtimeID, string(artifact))
	configureUpgradeWiringRuntime(t, cfg, supervisor.server.URL)
	seedUpgradeWiringManagedDestination(t, st, *cfg, upstreamURL, artifact)
	return supervisor
}

func seedUpgradeWiringManagedDestination(t *testing.T, st *store.Store, cfg config.Config, baseURL string, artifact model.RuntimeArtifactID) {
	t.Helper()
	key := strings.Repeat("a", 64)
	sealed, err := upgradeWiringProtector(t, cfg).ProtectString(key)
	if err != nil {
		t.Fatal(err)
	}
	sourceID := "external:sha256:" + strings.Repeat("c", 64)
	plugins := false
	record, err := json.Marshal(upgradeDestinationRecord{
		BaseURL: baseURL, URLProved: true, ManagementKey: sealed, Attempt: 1,
		ServerFingerprint: "external:sha256:" + strings.Repeat("b", 64),
		OperationID:       upgradeManagedDestinationOperationID(sourceID, 1),
		Intent: upgradeDestinationIntent{
			ExpectedRuntimeIdentity: upgradeWiringRuntimeID, ExpectedRuntimeGeneration: 1, ExpectedActiveArtifactID: artifact,
			SourceIdentity: sourceID, SourceClass: upgradeManagedDestinationClass, APIKeys: []string{"sk-existing"}, PluginsEnabled: &plugins,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQLDB().Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?)`, upgradeImportDestinationSettingKey, string(record), 1000); err != nil {
		t.Fatal(err)
	}
}

type upgradeWiringSupervisor struct {
	server  *httptest.Server
	calls   atomic.Int32
	starts  atomic.Int32
	onStart atomic.Pointer[func()]
}

func newUpgradeWiringSupervisor(t *testing.T, state model.RuntimeState, runtimeID, artifact string) *upgradeWiringSupervisor {
	t.Helper()
	s := &upgradeWiringSupervisor{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+upgradeWiringToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/runtime/status":
			fmt.Fprintf(w, `{"protocolVersion":"v1","runtimeIdentity":%q,"runtimeGeneration":1,"state":%q,"cpaObservedVersion":"8.0.55","activeGatewayArtifact":{"engine":"cpa","artifactId":%q,"version":"8.0.55"},"capabilities":["start","stop"],"recovery":{"state":"inactive","attemptsRemaining":0}}`, runtimeID, state, artifact)
		case "POST /v1/runtime/operations/start":
			s.starts.Add(1)
			if onStart := s.onStart.Load(); onStart != nil {
				(*onStart)()
			}
			var request struct{ OperationID string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"operationId":%q,"operationType":"start","runtimeIdentity":%q,"runtimeGeneration":1,"state":"succeeded"}`, request.OperationID, runtimeID)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

func newUpgradeWiringCPA(t *testing.T, onDelete func(*http.Request)) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	files := map[string]bool{"shared.json": true, "legacy.json": true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", 64) {
			t.Errorf("%s %s missing saved CPA credential", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-CPA-Version", "v8.0.55")
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case upgradeWiringV8Files, upgradeWiringV0Files:
			name := r.URL.Query().Get("name")
			switch r.Method {
			case http.MethodGet:
				inventory := make([]json.RawMessage, 0, len(files))
				for _, name := range []string{"shared.json", "legacy.json"} {
					if files[name] {
						inventory = append(inventory, json.RawMessage(fmt.Sprintf(`{"name":%q,"id":%q,"auth_index":%q,"provider":"codex","account_id":"external-account"}`, name, "source-"+name, "idx-"+name)))
					}
				}
				_ = json.NewEncoder(w).Encode(map[string][]json.RawMessage{"files": inventory})
			case http.MethodDelete:
				if r.Header.Get("X-CPAMP-Auth-File-Delete-Identities") != "" || r.Header.Get("X-CPAMP-Auth-File-Physical-Name") != "" {
					t.Error("Manager-only credential delete headers reached CPA")
				}
				if onDelete != nil {
					onDelete(r)
				}
				delete(files, name)
				fmt.Fprint(w, `{"status":"ok"}`)
			default:
				http.NotFound(w, r)
			}
		case upgradeWiringV8Files + "/download":
			if !files[r.URL.Query().Get("name")] {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":"file not found"}`)
				return
			}
			fmt.Fprint(w, `{}`)
		case "/v8/management/config", "/v0/management/config":
			fmt.Fprint(w, `{"port":8317}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		got := calls
		calls = nil
		return got
	}
}

func upgradeWiringRequest(t *testing.T, method, path, adminKey, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func upgradeWiringDelete(t *testing.T, path, adminKey, fileName, account string) *http.Request {
	t.Helper()
	req := upgradeWiringRequest(t, http.MethodDelete, path+"?name="+url.QueryEscape(fileName), adminKey, "")
	req.Header.Set("X-CPAMP-Auth-File-Physical-Name", fileName)
	req.Header.Set("X-CPAMP-Auth-File-Delete-Identities", url.QueryEscape(fmt.Sprintf(
		`[{"name":%q,"runtimeId":%q,"authIndex":%q,"provider":"codex","accountId":%q}]`, fileName, "source-"+fileName, "idx-"+fileName, account)))
	return req
}

func serveUpgradeWiringRequest(t *testing.T, handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(req.Context(), 3*time.Second)
	defer cancel()
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req.WithContext(ctx))
	return res
}

func getUpgradeWiringResource(t *testing.T, handler http.Handler, adminKey, resource string) *httptest.ResponseRecorder {
	t.Helper()
	return serveUpgradeWiringRequest(t, handler, upgradeWiringRequest(t, http.MethodGet, upgradeWiringBridge+resource, adminKey, ""))
}

func assertUpgradeWiringJSON(t *testing.T, res *httptest.ResponseRecorder, dest any) {
	t.Helper()
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), dest); err != nil {
		t.Fatalf("decode %q: %v", res.Body.String(), err)
	}
}
