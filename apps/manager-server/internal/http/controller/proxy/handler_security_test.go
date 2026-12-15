package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestHandlerRejectsNonCanonicalPathsBeforeAuthClassificationAcrossAllAuthContexts(t *testing.T) {
	const (
		cpampAdminKey = "synth-cpamp-admin-secret"
		cpaMgmtKey    = "synth-cpa-mgmt-secret"
		cpaClientKey  = "sk-synth-cpa-client"
	)

	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "handler-canonical.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cred, err := security.NewAdminCredential(cpampAdminKey, "test")
	if err != nil {
		t.Fatalf("new admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  cpaMgmtKey,
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	mgrCfg := managerconfig.New(config.Config{}, st, nil)
	handler := &Handler{
		App: &app.Context{
			AdminAuthService: adminauth.New(config.Config{}, st),
			ProxyService:     proxysvc.New(mgrCfg, st),
		},
	}

	authContexts := []struct {
		name   string
		header string
	}{
		{name: "unauthenticated", header: ""},
		{name: "invalid_auth", header: "Bearer invalid-token"},
		{name: "caller_cpa_client_key", header: "Bearer " + cpaClientKey},
		{name: "caller_cpa_mgmt_key", header: "Bearer " + cpaMgmtKey},
		{name: "cpamp_admin_auth", header: "Bearer " + cpampAdminKey},
	}

	cases := []struct {
		name   string
		method string
		target string
		call   func(http.ResponseWriter, *http.Request)
	}{
		{
			name:   "management_plugin_pct_dot_escape",
			method: http.MethodGet,
			target: "/v0/management/codex-invite/%2e%2e/auth-files",
			call:   handler.Management,
		},
		{
			name:   "management_builtin_pct_char",
			method: http.MethodDelete,
			target: "/v0/management/%61uth-files?all=true",
			call:   handler.Management,
		},
		{
			name:   "cpa_resource_pct_dot_escape",
			method: http.MethodGet,
			target: "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files",
			call:   handler.CPAResource,
		},
		{
			name:   "cpa_resource_disallowed_method_still_404_before_405",
			method: "TRACE",
			target: "/v0/resource/plugins/demo/%2e%2e/index.html",
			call:   handler.CPAResource,
		},
		{
			name:   "model_list_pct_char_before_405",
			method: http.MethodPost,
			target: "/v1/%6dodels",
			call:   handler.ModelList,
		},
		{
			name:   "v8_apikeys_pct_dot_before_401",
			method: http.MethodGet,
			target: "/v8/management/config/api-keys/%2e%2e/credentials",
			call:   handler.V8APIKeysConfig,
		},
	}

	for _, ac := range authContexts {
		for _, tc := range cases {
			t.Run(ac.name+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.target, nil)
				if ac.header != "" {
					req.Header.Set("Authorization", ac.header)
				}
				rec := httptest.NewRecorder()
				tc.call(rec, req)
				if rec.Code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404 (body=%q)", rec.Code, rec.Body.String())
				}
				if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
					t.Fatalf("Cache-Control = %q, want no-store", cc)
				}
				if loc := rec.Header().Get("Location"); loc != "" {
					t.Fatalf("unexpected Location = %q", loc)
				}
				if upstreamHits.Load() != 0 {
					t.Fatalf("upstream hit %d times", upstreamHits.Load())
				}
			})
		}
	}
}

func TestHandlerRejectsUnauthenticatedBuiltinManagementPathsIncludingCaseVariants(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "handler-builtin-auth.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cred, err := security.NewAdminCredential("synth-cpamp-admin-secret", "test")
	if err != nil {
		t.Fatalf("new admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-cpa-mgmt-secret",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	mgrCfg := managerconfig.New(config.Config{}, st, nil)
	handler := &Handler{
		App: &app.Context{
			AdminAuthService: adminauth.New(config.Config{}, st),
			ProxyService:     proxysvc.New(mgrCfg, st),
		},
	}

	builtinTargets := []string{
		"/v0/management/oauth-callback",
		"/v0/management/api-keys",
		"/v0/management/config.yaml",
		"/v0/management/API-KEYS",
		"/v0/management/Config.YAML",
		"/v0/management/OAuth-Callback",
		"/v0/management/codex-auth-url",
		"/v0/management/cpa-connection/validate",
	}
	for _, target := range builtinTargets {
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"probe":true}`))
			rec := httptest.NewRecorder()
			handler.Management(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("POST %s status = %d, want 401 (body=%q)", target, rec.Code, rec.Body.String())
			}
			if conn := rec.Header().Get("Connection"); conn != "close" {
				t.Fatalf("POST %s Connection = %q, want close on early unread-body rejection", target, conn)
			}
		})
	}

	fencedTargets := []string{
		"/v0/management/auth-files/",
		"/v0/management/api-keys/",
		"/v0/management/auth-files/status/",
		"/v0/management/auth-files/fields/",
		"/v0/management/auth-files/download/",
		"/v0/management/auth-files/models/",
		"/v0/management/auth-files/refresh/",
	}
	for _, target := range fencedTargets {
		t.Run("fenced/"+target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("Authorization", "Bearer synth-cpamp-admin-secret")
			rec := httptest.NewRecorder()
			handler.Management(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404 (body=%q)", target, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", target, cc)
			}
		})
	}

	if upstreamHits.Load() != 0 {
		t.Fatalf("upstream hit %d times", upstreamHits.Load())
	}
}
