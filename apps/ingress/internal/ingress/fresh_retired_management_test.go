package ingress

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// The transitional `/v0/management` namespace is retired at the transport edge
// whenever a Fresh routing projection is active: it must never reach Manager
// or the model Gateway, while the fixed Bootstrap namespace, the projection's
// own Control base path, and plugin resources keep their existing ownership.
func TestFreshRetiredTransitionalManagementNamespaceDeniedWhileFreshActive(t *testing.T) {
	var managerHits, gatewayHits atomic.Int32
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managerHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "manager:"+r.URL.Path)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "gateway:"+r.URL.Path)
	}))
	defer gateway.Close()

	managerURL, err := url.Parse(manager.URL)
	if err != nil {
		t.Fatal(err)
	}
	gatewayURL, err := url.Parse(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}

	bootstrapUI := FixedBootstrapUIPath
	const customControl = "/custom-control"
	const customInference = "/custom-inference"

	routes := &FreshRoutes{}
	handler := NewFreshHandler(routes, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
	handler.EnableFreshGatewayAdmission(func(context.Context) bool { return true })
	handler.EnablePreFreshPosture(func(context.Context) PreFreshPosture { return PreFreshBootstrap })

	do := func(method, target string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	browserAccept := "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	// Pre-commit: a browser navigation to a legacy entry keeps the Bootstrap
	// redirect, but `/v0/management` itself is already retired and denied at
	// the edge before the uncommitted Fresh projection can answer 503 or 303.
	routes.state = FreshRouteState{
		InstallationID: "install-retired-1",
		Generation:     "generation-retired-1",
		OperationID:    "op-retired-1",
		Revision:       1,
		Target:         customControl,
		Committed:      false,
	}
	for _, target := range []string{"/", "/management.html"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
			rec := do(method, target, map[string]string{"Accept": browserAccept, "Sec-Fetch-Mode": "navigate"})
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != bootstrapUI {
				t.Fatalf("pre-commit %s %s = %d Location=%q, want 303 %q", method, target, rec.Code, rec.Header().Get("Location"), bootstrapUI)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("pre-commit %s %s Cache-Control=%q, want no-store", method, target, got)
			}
			if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway {
				t.Fatalf("pre-commit %s %s reached upstream: manager %d->%d gateway %d->%d",
					method, target, beforeManager, managerHits.Load(), beforeGateway, gatewayHits.Load())
			}
		}
	}
	for _, target := range []string{
		"/v0/management",
		"/v0/management/config",
		"/v0/management/sub2api-balance/state",
		"/v0%2fmanagement/config",
		"/V0/Management/sub2api-balance/state",
		"/v0/management;x=1/state",
		"/v0/management/config?x=1",
		"/v8/management/config",
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run("uncommitted/"+method+target, func(t *testing.T) {
				beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
				rec := do(method, target, map[string]string{"Accept": browserAccept, "Sec-Fetch-Mode": "navigate"})
				assertRetiredManagementDeny(t, rec)
				if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway {
					t.Fatalf("%s %s reached upstream: manager %d->%d gateway %d->%d",
						method, target, beforeManager, managerHits.Load(), beforeGateway, gatewayHits.Load())
				}
			})
		}
	}

	// Non-retired lookalikes keep their pre-existing uncommitted behavior: they
	// are not part of the retired namespace.
	for _, tc := range []struct {
		target      string
		wantCode    int
		wantOwner   string
		wantManager int32
		wantGateway int32
	}{
		{"/", http.StatusSeeOther, "gateway", 0, 0},
		{"/management.html", http.StatusSeeOther, "gateway", 0, 0},
		{"/usage-service/config", http.StatusSeeOther, "gateway", 0, 0},
		{"/v0/management-other", http.StatusServiceUnavailable, "gateway", 0, 0},
		{"/v0/management.html", http.StatusServiceUnavailable, "gateway", 0, 0},
		{"/v0/managementx", http.StatusServiceUnavailable, "gateway", 0, 0},
		{"/v0/resource/plugins/other", http.StatusOK, "manager", 1, 0},
		{"/v0/resource/plugins/other/asset.js", http.StatusOK, "manager", 1, 0},
		{"/v0%2fresource%2fplugins%2fother", http.StatusNotFound, "", 0, 0},
		{"/v0/resource/plugins/other%2fasset.js", http.StatusNotFound, "", 0, 0},
		{"/control", http.StatusSeeOther, "gateway", 0, 0},
		{"/control/api/v2/operation", http.StatusSeeOther, "gateway", 0, 0},
		{"/control/v0/management/config", http.StatusSeeOther, "gateway", 0, 0},
		{"/control/v0%2fmanagement/config", http.StatusSeeOther, "gateway", 0, 0},
		{"/control/api/v2/cpamp/v0/management/config", http.StatusSeeOther, "gateway", 0, 0},
		{"/inference/v1/models", http.StatusSeeOther, "gateway", 0, 0},
		{"/cpamp-api/v1/models", http.StatusSeeOther, "gateway", 0, 0},
	} {
		t.Run("uncommitted-pass-through/"+tc.target, func(t *testing.T) {
			beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
			rec := do(http.MethodGet, tc.target, map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate"})
			if rec.Code != tc.wantCode || rec.Header().Get("X-CPAMP-Route-Owner") != tc.wantOwner {
				t.Fatalf("uncommitted %s = %d owner=%q, want %d owner=%q", tc.target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"), tc.wantCode, tc.wantOwner)
			}
			if managerHits.Load()-beforeManager != tc.wantManager || gatewayHits.Load()-beforeGateway != tc.wantGateway {
				t.Fatalf("uncommitted %s routing: manager +%d gateway +%d, want manager +%d gateway +%d",
					tc.target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway, tc.wantManager, tc.wantGateway)
			}
		})
	}

	// Committed External / Managed / SharedEntry projections: the retired
	// `/v0/management` namespace is denied at the edge while the active Control
	// and inference paths keep their normal route handling.
	for _, tc := range []struct {
		name    string
		state   FreshRouteState
		control []string
		infer   []string
	}{
		{
			name: "external",
			state: FreshRouteState{
				InstallationID: "install-retired-2",
				Generation:     "generation-retired-2",
				OperationID:    "op-retired-2",
				Revision:       2,
				Target:         customControl,
				Committed:      true,
			},
			control: []string{"/custom-control", "/custom-control/", "/custom-control/assets/index-AbCd1234.js", "/custom-control/api/v2/operation"},
		},
		{
			name: "managed",
			state: FreshRouteState{
				InstallationID:     "install-retired-3",
				Generation:         "generation-retired-3",
				OperationID:        "op-retired-3",
				Revision:           3,
				Target:             customControl,
				InferenceTarget:    customInference,
				Committed:          true,
				InferenceCommitted: true,
			},
			control: []string{"/custom-control", "/custom-control/", "/custom-control/assets/index-AbCd1234.js", "/custom-control/api/v2/operation"},
			infer:   []string{"/custom-inference/v1/models", "/custom-inference/v1/chat/completions", "/custom-inference/v1beta/models/gemini-2.5-pro:generateContent", "/custom-inference/openai/v1/videos", "/custom-inference/backend-api/codex/responses", "/custom-inference/api/provider/openai/v1/chat/completions"},
		},
		{
			name: "shared-entry",
			state: FreshRouteState{
				InstallationID:     "install-retired-4",
				Generation:         "generation-retired-4",
				OperationID:        "op-retired-4",
				Revision:           4,
				Target:             "/shared-entry",
				InferenceTarget:    "/shared-entry",
				SharedEntry:        true,
				Committed:          true,
				InferenceCommitted: true,
			},
			control: []string{"/shared-entry", "/shared-entry/", "/shared-entry/assets/index-AbCd1234.js", "/shared-entry/api/v2/operation"},
			infer:   []string{"/shared-entry/v1/models", "/shared-entry/v1/chat/completions", "/shared-entry/v1beta/models/gemini-2.5-pro:generateContent"},
		},
	} {
		t.Run("committed/"+tc.name, func(t *testing.T) {
			routes.state = tc.state
			for _, target := range tc.control {
				beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
				rec := do(http.MethodGet, target, map[string]string{"Accept": "application/json"})
				if rec.Code != http.StatusOK || rec.Header().Get("X-CPAMP-Route-Owner") != "manager" {
					t.Fatalf("control path %s = %d owner=%q, want 200 manager", target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
				}
				if managerHits.Load() != beforeManager+1 || gatewayHits.Load() != beforeGateway {
					t.Fatalf("control path %s routing: manager +%d gateway +%d", target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
				}
			}
			for _, target := range tc.infer {
				beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
				rec := do(http.MethodGet, target, map[string]string{"Accept": "application/json"})
				if rec.Code != http.StatusOK || rec.Header().Get("X-CPAMP-Route-Owner") != "gateway" {
					t.Fatalf("inference path %s = %d owner=%q, want 200 gateway", target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
				}
				if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway+1 {
					t.Fatalf("inference path %s routing: manager +%d gateway +%d", target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
				}
			}
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodHead, http.MethodPut, http.MethodDelete} {
				for _, target := range []string{
					"/v0/management",
					"/v0/management/",
					"/v0/management/config",
					"/v0/management/sub2api-balance/state",
					"/v0/management/auth-files",
					"/v0/management/config.yaml",
					"/v0%2fmanagement/config",
					"/v0%2Fmanagement%2Fconfig",
					"/v0%252fmanagement%2fconfig",
					"/V0/Management/sub2api-balance/state",
					"/v0/Management/config",
					"/V0/management/config",
					"/v0/management;x=1/state",
					"/v0/management;matrix/config",
					"/v0/management/config?x=1",
					"/v8/management/config",
				} {
					beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
					rec := do(method, target, map[string]string{"Accept": browserAccept, "Sec-Fetch-Mode": "navigate"})
					assertRetiredManagementDeny(t, rec)
					if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway {
						t.Fatalf("%s %s reached upstream: manager %d->%d gateway %d->%d",
							method, target, beforeManager, managerHits.Load(), beforeGateway, gatewayHits.Load())
					}
				}
			}
			if tc.name == "shared-entry" {
				// Blocked paths nested under the shared entry keep failing closed
				// at the edge with the same 404 boundary as before.
				for _, target := range []string{
					"/shared-entry/v0/management/config",
					"/shared-entry/v0%2fmanagement/config",
					"/shared-entry/v8/management/config",
					"/shared-entry/management.html",
					"/shared-entry/codex/callback",
				} {
					beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
					rec := do(http.MethodGet, target, map[string]string{"Accept": browserAccept})
					assertRetiredManagementDeny(t, rec)
					if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway {
						t.Fatalf("shared blocked %s reached upstream: manager %d->%d gateway %d->%d",
							target, beforeManager, managerHits.Load(), beforeGateway, gatewayHits.Load())
					}
				}
			}
		})
	}

	// Canonical plugin resources (handled before the retired matcher) and the
	// active Control prefix keep their existing ownership even though they share
	// the `/v0` or `/control` namespace with the retired paths.
	routes.state = FreshRouteState{
		InstallationID:     "install-retired-5",
		Generation:         "generation-retired-5",
		OperationID:        "op-retired-5",
		Revision:           5,
		Target:             customControl,
		InferenceTarget:    customInference,
		Committed:          true,
		InferenceCommitted: true,
	}
	for _, target := range []string{
		"/v0/resource/plugins/demo/index.html",
		"/v0/resource/plugins/demo/asset.js",
		"/v0/resource/plugins/demo/nested/module.mjs",
		"/v0/resource/plugins/demo",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run("plugin-resource/"+method+target, func(t *testing.T) {
				beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
				rec := do(method, target, nil)
				if rec.Code != http.StatusOK || rec.Header().Get("X-CPAMP-Route-Owner") != "manager" {
					t.Fatalf("plugin resource %s %s = %d owner=%q, want 200 manager", method, target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
				}
				if managerHits.Load() != beforeManager+1 || gatewayHits.Load() != beforeGateway {
					t.Fatalf("plugin resource %s %s routing: manager +%d gateway +%d", method, target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
				}
			})
		}
	}
	// A retired namespace path nested under the active Control prefix is part
	// of the active Control namespace, not the retired root namespace.
	for _, target := range []string{
		"/custom-control/v0/management/config",
		"/custom-control/v0%2fmanagement/config",
		"/custom-control/api/v2/cpamp/v0/management/config",
		"/custom-control/v0/resource/plugins/demo/index.html",
	} {
		t.Run("prefixed-control/"+target, func(t *testing.T) {
			beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
			rec := do(http.MethodGet, target, map[string]string{"Accept": browserAccept})
			if rec.Code != http.StatusOK || rec.Header().Get("X-CPAMP-Route-Owner") != "manager" {
				t.Fatalf("prefixed control %s = %d owner=%q, want 200 manager", target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
			}
			if managerHits.Load() != beforeManager+1 || gatewayHits.Load() != beforeGateway {
				t.Fatalf("prefixed control %s routing: manager +%d gateway +%d", target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
			}
		})
	}

	// While Fresh is inactive (`fresh == nil` or no OperationID), the
	// transitional namespace keeps its legacy Manager ownership.
	for _, tc := range []struct {
		name      string
		withFresh bool
	}{
		{name: "nil-fresh", withFresh: false},
		{name: "empty-fresh", withFresh: true},
	} {
		t.Run("inactive/"+tc.name, func(t *testing.T) {
			var inactiveRoutes *FreshRoutes
			if tc.withFresh {
				inactiveRoutes = &FreshRoutes{}
			}
			inactiveHandler := NewFreshHandler(inactiveRoutes, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
			for _, target := range []string{
				"/v0/management",
				"/v0/management/",
				"/v0/management/config",
				"/v0/management/sub2api-balance/state",
				"/v0/management/config.yaml",
				"/v0%2fmanagement/config",
				"/v0%252fmanagement%2fconfig",
				"/v0/management;x=1/state",
				"/v0/management/config?x=1",
			} {
				for _, method := range []string{http.MethodGet, http.MethodPost} {
					t.Run(method+target, func(t *testing.T) {
						beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
						req := httptest.NewRequest(method, target, nil)
						req.Header.Set("Accept", browserAccept)
						rec := httptest.NewRecorder()
						inactiveHandler.ServeHTTP(rec, req)
						if rec.Code != http.StatusOK || rec.Header().Get("X-CPAMP-Route-Owner") != "manager" {
							t.Fatalf("%s %s with inactive Fresh = %d owner=%q, want 200 manager", method, target, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
						}
						if managerHits.Load() != beforeManager+1 || gatewayHits.Load() != beforeGateway {
							t.Fatalf("%s %s routing: manager +%d gateway +%d", method, target, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
						}
					})
				}
			}
			// Root /v8/management/* stays denied regardless of Fresh activity.
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				t.Run(method+"/v8/management/config", func(t *testing.T) {
					beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
					req := httptest.NewRequest(method, "/v8/management/config", nil)
					req.Header.Set("Accept", browserAccept)
					rec := httptest.NewRecorder()
					inactiveHandler.ServeHTTP(rec, req)
					if rec.Code != http.StatusNotFound || rec.Header().Get("X-CPAMP-Route-Owner") != "" {
						t.Fatalf("%s /v8/management/config with inactive Fresh = %d owner=%q, want 404 without route owner", method, rec.Code, rec.Header().Get("X-CPAMP-Route-Owner"))
					}
					if managerHits.Load() != beforeManager || gatewayHits.Load() != beforeGateway {
						t.Fatalf("%s /v8/management/config must not hit backends: manager +%d gateway +%d", method, managerHits.Load()-beforeManager, gatewayHits.Load()-beforeGateway)
					}
				})
			}
			// The case-insensitive retired predicate is scoped to active Fresh
			// routing; inactive Fresh keeps the historical case-sensitive
			// transitional matcher, so a mixed-case lookalike is not
			// Manager-owned and never reaches Manager.
			beforeManager, beforeGateway := managerHits.Load(), gatewayHits.Load()
			mixedCase := httptest.NewRequest(http.MethodGet, "/V0/Management/sub2api-balance/state", nil)
			mixedCase.Header.Set("Accept", browserAccept)
			mixedRec := httptest.NewRecorder()
			inactiveHandler.ServeHTTP(mixedRec, mixedCase)
			if mixedRec.Header().Get("X-CPAMP-Route-Owner") != "gateway" {
				t.Fatalf("inactive mixed-case management owner=%q, want gateway", mixedRec.Header().Get("X-CPAMP-Route-Owner"))
			}
			if inactiveRoutes != nil {
				if mixedRec.Code != http.StatusServiceUnavailable {
					t.Fatalf("inactive empty Fresh mixed-case management = %d, want 503", mixedRec.Code)
				}
			} else if mixedRec.Code != http.StatusOK {
				t.Fatalf("nil Fresh mixed-case management = %d, want 200", mixedRec.Code)
			}
			if managerHits.Load() != beforeManager {
				t.Fatalf("inactive mixed-case management reached manager: +%d", managerHits.Load()-beforeManager)
			}
			// A handler without Fresh routing keeps plain classifier-to-Gateway
			// behavior for ordinary model traffic; an inactive Fresh handler
			// without a positive admission answer stays 503.
			beforeManager, beforeGateway = managerHits.Load(), gatewayHits.Load()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			rec := httptest.NewRecorder()
			inactiveHandler.ServeHTTP(rec, req)
			if rec.Header().Get("X-CPAMP-Route-Owner") != "gateway" {
				t.Fatalf("inactive model traffic owner=%q, want gateway", rec.Header().Get("X-CPAMP-Route-Owner"))
			}
			if inactiveRoutes != nil {
				if rec.Code != http.StatusServiceUnavailable || gatewayHits.Load() != beforeGateway || managerHits.Load() != beforeManager {
					t.Fatalf("inactive empty Fresh model traffic = %d gateway +%d manager +%d, want 503 without forwarding",
						rec.Code, gatewayHits.Load()-beforeGateway, managerHits.Load()-beforeManager)
				}
			} else if rec.Code != http.StatusOK || gatewayHits.Load() != beforeGateway+1 || managerHits.Load() != beforeManager {
				t.Fatalf("nil Fresh model traffic = %d gateway +%d manager +%d, want 200 gateway-only",
					rec.Code, gatewayHits.Load()-beforeGateway, managerHits.Load()-beforeManager)
			}
		})
	}
}

func assertRetiredManagementDeny(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if got := rec.Header().Get("X-CPAMP-Route-Owner"); got != "" {
		t.Fatalf("X-CPAMP-Route-Owner = %q, want absent for edge denial", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Values(robotsTagHeader); len(got) != 1 || got[0] != noIndexRobotsTag {
		t.Fatalf("X-Robots-Tag = %v, want [%q]", got, noIndexRobotsTag)
	}
	if got := rec.Header().Get("Location"); got != "" {
		t.Fatalf("Location = %q, want empty", got)
	}
	if body := rec.Body.String(); strings.Contains(body, "gateway pending configuration") {
		t.Fatalf("body = %q, want edge denial without gateway pending text", body)
	}
}
