package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	routingdomain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestRouterCapturesFixedDiscoveryBeforeMuxNormalization(t *testing.T) {
	handler := New(&app.Context{})
	for _, target := range []string{
		routingdomain.BootstrapDiscoveryPath,
		routingdomain.BootstrapDiscoveryPath + "/",
		"/.well-known//cpamp-bootstrap",
		"/.well-known%2Fcpamp-bootstrap",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://example.test"+target, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want generic 404", target, res.Code)
		}
		if res.Header().Get("Location") != "" {
			t.Fatalf("%s redirected", target)
		}
	}
}

func TestLegacyRouterExplicitModeAcknowledgement(t *testing.T) {
	h := New(&app.Context{})
	for _, tc := range []struct {
		method, target string
		code           int
	}{
		{"GET", "/internal/routing/fresh-authority", 204},
		{"PUT", "/internal/routing/fresh-authority", 405},
		{"GET", "/internal/routing/fresh-authority?legacy=true", 404},
		{"GET", "/internal/routing/fresh%2dauthority", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
		if w.Code != tc.code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
}

// A plugin resource answers its own CORS contract: the proxy sets exactly one
// Access-Control-Allow-Origin on the rewritten sandbox response. Wrapping the
// same route in WithCORS as well put a second value on the response, and a
// browser refuses any response carrying two, so the sandboxed plugin document
// could not read its own resource. The route must not write CORS itself.
func TestPluginResourceRouteLeavesCORSHeadersToTheProxy(t *testing.T) {
	appCtx := &app.Context{}
	appCtx.Config.CORSOrigins = []string{"*"}
	handler := New(appCtx)

	// No deployment or admin session exists here, so the handler refuses well
	// before any upstream call. That is the point: whatever CORS header is
	// present came from the router, not from a proxied CPA response.
	req := httptest.NewRequest(http.MethodGet, "http://example.test/v0/resource/plugins/isolation-probe/probe", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if got := recorder.Header().Values("Access-Control-Allow-Origin"); len(got) != 0 {
		t.Fatalf("router wrote Access-Control-Allow-Origin for a plugin resource: %v", got)
	}

	// A normal admin route keeps the deployment's CORS answer.
	adminReq := httptest.NewRequest(http.MethodGet, "http://example.test/status", nil)
	adminRecorder := httptest.NewRecorder()
	handler.ServeHTTP(adminRecorder, adminReq)
	if got := adminRecorder.Header().Values("Access-Control-Allow-Origin"); len(got) != 1 || got[0] != "*" {
		t.Fatalf("admin route CORS = %v, want [\"*\"]", got)
	}
}

func TestRouterV8PluginQuotaGuardsCanonicalPathsMethodsAndCrossSite(t *testing.T) {
	appCtx := &app.Context{}
	appCtx.Config.CORSOrigins = []string{"http://localhost:5173"}
	handler := New(appCtx)

	for _, tc := range []struct {
		name       string
		method     string
		target     string
		headers    map[string]string
		wantStatus int
	}{
		{
			name:       "trusted GET preflight admitted",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/workbuddy/quota",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "trusted POST preflight admitted",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/workbuddy/quota",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPost},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "DELETE preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/workbuddy/quota",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodDelete},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "bare OPTIONS rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/workbuddy/quota",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "cross-site fetch rejected with 403",
			method:     http.MethodPost,
			target:     "/v8/management/plugins/workbuddy/quota",
			headers:    map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "empty"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "opaque origin rejected with 403",
			method:     http.MethodPost,
			target:     "/v8/management/plugins/workbuddy/quota",
			headers:    map[string]string{"Origin": "null"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "trailing slash refused with 404 before ServeMux",
			method:     http.MethodPost,
			target:     "/v8/management/plugins/workbuddy/quota/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "duplicate slash refused with 404 before ServeMux",
			method:     http.MethodPost,
			target:     "/v8//management/plugins/workbuddy/quota",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "encoded plugin id refused with 404 before ServeMux",
			method:     http.MethodPost,
			target:     "/v8/management/plugins/%77orkbuddy/quota",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "encoded dot segment refused with 404 before ServeMux",
			method:     http.MethodGet,
			target:     "/v8/management/plugins/%2e%2e/config",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "remote-management config unexposed returns 404",
			method:     http.MethodGet,
			target:     "/v8/management/config/remote-management",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "plugin store item without install unexposed returns 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugins/store/workbuddy",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "plugin config unexposed returns 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugins/workbuddy/config",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "plugin quota reset unexposed returns 404",
			method:     http.MethodPost,
			target:     "/v8/management/plugins/workbuddy/quota/reset",
			wantStatus: http.StatusNotFound,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://example.test"+tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.wantStatus {
				t.Fatalf("%s %s status = %d, want %d", tc.method, tc.target, res.Code, tc.wantStatus)
			}
			if loc := res.Header().Get("Location"); loc != "" {
				t.Fatalf("%s %s redirected to %q", tc.method, tc.target, loc)
			}
		})
	}
}

func TestRouterV8PluginRouteGuardsCanonicalPathsMethodsAndCrossSite(t *testing.T) {
	appCtx := &app.Context{}
	appCtx.Config.CORSOrigins = []string{"http://localhost:5173"}
	handler := New(appCtx)

	for _, tc := range []struct {
		name       string
		method     string
		target     string
		headers    map[string]string
		wantStatus int
	}{
		{
			name:       "trusted GET preflight admitted",
			method:     http.MethodOptions,
			target:     "/v8/management/plugin-routes/workbuddy/status",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "trusted DELETE preflight admitted",
			method:     http.MethodOptions,
			target:     "/v8/management/plugin-routes/workbuddy/item",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodDelete},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "TRACE preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/plugin-routes/workbuddy/status",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodTrace},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "bare OPTIONS rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/plugin-routes/workbuddy/status",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "cross-site fetch rejected with 403",
			method:     http.MethodPost,
			target:     "/v8/management/plugin-routes/workbuddy/status",
			headers:    map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "empty"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "opaque origin rejected with 403",
			method:     http.MethodPost,
			target:     "/v8/management/plugin-routes/workbuddy/status",
			headers:    map[string]string{"Origin": "null"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "trailing slash refused with 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugin-routes/workbuddy/status/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "duplicate slash refused with 404",
			method:     http.MethodGet,
			target:     "/v8//management/plugin-routes/workbuddy/status",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "encoded plugin id refused with 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugin-routes/%77orkbuddy/status",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "plugin-routes root unexposed returns 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugin-routes",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "plugin-routes missing subpath returns 404",
			method:     http.MethodGet,
			target:     "/v8/management/plugin-routes/workbuddy",
			wantStatus: http.StatusNotFound,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://example.test"+tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.wantStatus {
				t.Fatalf("%s %s status = %d, want %d", tc.method, tc.target, res.Code, tc.wantStatus)
			}
			if loc := res.Header().Get("Location"); loc != "" {
				t.Fatalf("%s %s redirected to %q", tc.method, tc.target, loc)
			}
			if tc.wantStatus == http.StatusNoContent && tc.target == "/v8/management/plugin-routes/workbuddy/status" {
				allowHeaders := res.Header().Get("Access-Control-Allow-Headers")
				for _, headerName := range []string{"X-CPA-Plugin-Generation", "X-CPA-Plugin-SHA256"} {
					if !strings.Contains(allowHeaders, headerName) {
						t.Fatalf("Access-Control-Allow-Headers = %q, want %s", allowHeaders, headerName)
					}
				}
			}
		})
	}
}

func TestRouterPluginResourceOptionsReturns405WithoutCORS(t *testing.T) {
	appCtx := &app.Context{}
	appCtx.Config.CORSOrigins = []string{"*"}
	handler := New(appCtx)

	req := httptest.NewRequest(http.MethodOptions, "http://example.test/v0/resource/plugins/demo/index.html", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("OPTIONS /v0/resource/plugins/... status = %d, want 405", res.Code)
	}
	for _, headerName := range []string{
		"Access-Control-Allow-Origin",
		"Access-Control-Allow-Methods",
		"Access-Control-Allow-Headers",
		"Access-Control-Allow-Credentials",
	} {
		if got := res.Header().Values(headerName); len(got) != 0 {
			t.Fatalf("OPTIONS plugin resource leaked CORS header %s: %v", headerName, got)
		}
	}
}

func TestRouterV8ManagementExpandedRoutesAndAuthAndPreflight(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "router.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cred, err := security.NewAdminCredential("Router_Test_Admin_123!", "example.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatal(err)
	}
	appCtx := &app.Context{
		AdminAuthService: adminauth.New(config.Config{}, st),
	}
	appCtx.Config.CORSOrigins = []string{"http://localhost:5173"}
	handler := New(appCtx)

	for _, tc := range []struct {
		name       string
		method     string
		target     string
		headers    map[string]string
		wantStatus int
	}{
		{name: "plugins root requires admin auth", method: http.MethodGet, target: "/v8/management/plugins", wantStatus: http.StatusUnauthorized},
		{name: "plugins delete requires admin auth", method: http.MethodDelete, target: "/v8/management/plugins/workbuddy", wantStatus: http.StatusUnauthorized},
		{name: "plugins store install requires admin auth", method: http.MethodPost, target: "/v8/management/plugins/store/workbuddy/install", wantStatus: http.StatusUnauthorized},
		{name: "config plugins configs requires admin auth", method: http.MethodPut, target: "/v8/management/config/plugins/configs/workbuddy", wantStatus: http.StatusUnauthorized},
		{name: "config access api-keys requires admin auth", method: http.MethodGet, target: "/v8/management/config/access/api-keys", wantStatus: http.StatusUnauthorized},
		{name: "observability logs errors requires admin auth", method: http.MethodGet, target: "/v8/management/observability/logs/errors/err.log", wantStatus: http.StatusUnauthorized},
		{name: "observability logs requests requires admin auth", method: http.MethodGet, target: "/v8/management/observability/logs/requests/req-1", wantStatus: http.StatusUnauthorized},
		{name: "routing model definitions requires admin auth", method: http.MethodGet, target: "/v8/management/routing/model-definitions/codex", wantStatus: http.StatusUnauthorized},
		{name: "unexposed config management returns 404", method: http.MethodGet, target: "/v8/management/config/management", wantStatus: http.StatusNotFound},
		{name: "unexposed config server returns 404", method: http.MethodGet, target: "/v8/management/config/server", wantStatus: http.StatusNotFound},
		{name: "unexposed config plugins configs parent returns 404", method: http.MethodGet, target: "/v8/management/config/plugins/configs", wantStatus: http.StatusNotFound},
		{name: "unexposed observability usage queue returns 404", method: http.MethodGet, target: "/v8/management/observability/usage/queue", wantStatus: http.StatusNotFound},
		{name: "unexposed reload returns 404", method: http.MethodPost, target: "/v8/management/reload", wantStatus: http.StatusNotFound},
		{name: "invalid plugin config id returns 404", method: http.MethodGet, target: "/v8/management/config/plugins/configs/..bad", wantStatus: http.StatusNotFound},
		{name: "trailing slash config.yaml returns 404", method: http.MethodGet, target: "/v8/management/config.yaml/", wantStatus: http.StatusNotFound},
		{
			name:       "credentials trusted POST preflight allowed",
			method:     http.MethodOptions,
			target:     "/v8/management/credentials",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPost},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "credentials trusted DELETE preflight allowed",
			method:     http.MethodOptions,
			target:     "/v8/management/credentials",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodDelete},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "credentials trusted PUT preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/credentials",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPut},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "config access api-keys PUT preflight allowed",
			method:     http.MethodOptions,
			target:     "/v8/management/config/access/api-keys",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPut},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "config access api-keys PATCH preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/config/access/api-keys",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPatch},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "config access api-keys DELETE preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/config/access/api-keys",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodDelete},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "config root GET preflight allowed",
			method:     http.MethodOptions,
			target:     "/v8/management/config",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "config root PUT preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/config",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPut},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "credentials fields PATCH preflight allowed with credential headers",
			method:     http.MethodOptions,
			target:     "/v8/management/credentials/fields",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodPatch},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "credentials fields GET preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/credentials/fields",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "plugins store GET preflight allowed",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/store",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "plugins store DELETE preflight rejected with 405",
			method:     http.MethodOptions,
			target:     "/v8/management/plugins/store",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodDelete},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "unexposed v8 unknown preflight returns 404 before generic OPTIONS",
			method:     http.MethodOptions,
			target:     "/v8/management/unknown",
			headers:    map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": http.MethodGet},
			wantStatus: http.StatusNotFound,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://example.test"+tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.wantStatus {
				t.Fatalf("%s %s status = %d, want %d", tc.method, tc.target, res.Code, tc.wantStatus)
			}
			if res.Header().Get("Location") != "" {
				t.Fatalf("%s %s redirected to %q", tc.method, tc.target, res.Header().Get("Location"))
			}
			if tc.wantStatus == http.StatusNoContent && tc.target == "/v8/management/credentials/fields" {
				allowHeaders := strings.ToLower(res.Header().Get("Access-Control-Allow-Headers"))
				for _, hdr := range []string{
					"x-cpamp-auth-file-physical-name",
					"x-cpamp-auth-file-delete-identities",
					"x-cpamp-auth-file-mutation-identity",
					"x-cpamp-auth-file-write-identities",
					"x-cpamp-auth-file-write-content-sha256",
				} {
					if !strings.Contains(allowHeaders, hdr) {
						t.Fatalf("Access-Control-Allow-Headers = %q, want %s", res.Header().Get("Access-Control-Allow-Headers"), hdr)
					}
				}
			}
		})
	}
}

func TestRouterMonitoringAnalyticsCubeAndClientsAuthAndMethods(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "router-monitoring.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const adminKey = "cpamp_router_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	h := New(&app.Context{
		AdminAuthService:  adminauth.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	})

	fromMS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	toMS := fromMS + time.Hour.Milliseconds()

	for _, path := range []string{
		"/v0/management/monitoring/analytics/cube",
		"/v0/management/monitoring/analytics/clients",
		"/v0/management/monitoring/analytics/telemetry",
	} {
		t.Run(path, func(t *testing.T) {
			unauth := httptest.NewRequest(http.MethodPost, "http://example.test"+path, bytes.NewBufferString(`{}`))
			unauthRes := httptest.NewRecorder()
			h.ServeHTTP(unauthRes, unauth)
			if unauthRes.Code != http.StatusUnauthorized {
				t.Fatalf("POST %s without auth status = %d, want 401", path, unauthRes.Code)
			}

			getReq := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
			getReq.Header.Set("Authorization", "Bearer "+adminKey)
			getRes := httptest.NewRecorder()
			h.ServeHTTP(getRes, getReq)
			if getRes.Code != http.StatusMethodNotAllowed {
				t.Fatalf("GET %s status = %d, want 405", path, getRes.Code)
			}

			badReq := httptest.NewRequest(http.MethodPost, "http://example.test"+path, bytes.NewBufferString(fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, toMS, fromMS)))
			badReq.Header.Set("Authorization", "Bearer "+adminKey)
			badRes := httptest.NewRecorder()
			h.ServeHTTP(badRes, badReq)
			if badRes.Code != http.StatusBadRequest {
				t.Fatalf("POST %s invalid range status = %d, want 400", path, badRes.Code)
			}

			okReq := httptest.NewRequest(http.MethodPost, "http://example.test"+path, bytes.NewBufferString(fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, fromMS, toMS)))
			okReq.Header.Set("Authorization", "Bearer "+adminKey)
			okRes := httptest.NewRecorder()
			h.ServeHTTP(okRes, okReq)
			if okRes.Code != http.StatusOK {
				t.Fatalf("POST %s status = %d body = %s", path, okRes.Code, okRes.Body.String())
			}
			if strings.Contains(okRes.Body.String(), "usage service is not configured") {
				t.Fatalf("POST %s fell through to proxy", path)
			}
			var body map[string]any
			if err := json.Unmarshal(okRes.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal %s response: %v", path, err)
			}
		})
	}
}

func TestRouterCredentialHistoryRoutesAuthMethodsAndCrossSite(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "router-credential-history.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const adminKey = "cpamp_router_history_admin_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	h := New(&app.Context{
		AdminAuthService: adminauth.New(config.Config{}, st),
	})

	for _, tc := range []struct {
		path      string
		method    string
		wrongMeth string
		body      string
	}{
		{path: "/usage-service/credential-history", method: http.MethodGet, wrongMeth: http.MethodPost},
		{path: "/usage-service/credential-history/confirm", method: http.MethodPost, wrongMeth: http.MethodGet, body: `{"id":"x","revision":1}`},
		{path: "/usage-service/credential-history/revoke", method: http.MethodPost, wrongMeth: http.MethodGet, body: `{"id":"x","revision":1}`},
		{path: "/usage-service/credential-history/rescan", method: http.MethodPost, wrongMeth: http.MethodGet, body: `{}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			unauthReq := httptest.NewRequest(tc.method, "http://example.test"+tc.path, strings.NewReader(tc.body))
			unauthRes := httptest.NewRecorder()
			h.ServeHTTP(unauthRes, unauthReq)
			if unauthRes.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s without auth = %d, want 401", tc.method, tc.path, unauthRes.Code)
			}

			wrongReq := httptest.NewRequest(tc.wrongMeth, "http://example.test"+tc.path, nil)
			wrongReq.Header.Set("Authorization", "Bearer "+adminKey)
			wrongRes := httptest.NewRecorder()
			h.ServeHTTP(wrongRes, wrongReq)
			if wrongRes.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s = %d, want 405", tc.wrongMeth, tc.path, wrongRes.Code)
			}

			crossSiteReq := httptest.NewRequest(tc.method, "http://example.test"+tc.path, strings.NewReader(tc.body))
			crossSiteReq.Header.Set("Authorization", "Bearer "+adminKey)
			crossSiteReq.Header.Set("Sec-Fetch-Site", "cross-site")
			crossSiteReq.Header.Set("Sec-Fetch-Dest", "empty")
			crossSiteRes := httptest.NewRecorder()
			h.ServeHTTP(crossSiteRes, crossSiteReq)
			if crossSiteRes.Code != http.StatusForbidden {
				t.Fatalf("cross-site %s %s = %d, want 403", tc.method, tc.path, crossSiteRes.Code)
			}

			slashReq := httptest.NewRequest(tc.method, "http://example.test"+tc.path+"/", strings.NewReader(tc.body))
			slashReq.Header.Set("Authorization", "Bearer "+adminKey)
			slashRes := httptest.NewRecorder()
			h.ServeHTTP(slashRes, slashReq)
			if slashRes.Code != http.StatusNotFound || slashRes.Header().Get("Location") != "" {
				t.Fatalf("trailing slash %s %s/ = %d loc=%q, want 404 without redirect", tc.method, tc.path, slashRes.Code, slashRes.Header().Get("Location"))
			}
		})
	}
}
