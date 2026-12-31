package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func TestV2HandlerRejectsNonCanonicalPathsBeforeAuthClassificationAcrossAllAuthContexts(t *testing.T) {
	const (
		cpampAdminKey = "synth-v2-cpamp-admin-secret"
		cpaMgmtKey    = "synth-v2-cpa-mgmt-secret"
		cpaClientKey  = "sk-synth-v2-cpa-client"
	)

	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "v2-handler-canonical.sqlite"))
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
		{"unauthenticated", ""},
		{"invalid_auth", "Bearer invalid-token"},
		{"caller_cpa_client_key", "Bearer " + cpaClientKey},
		{"caller_cpa_mgmt_key", "Bearer " + cpaMgmtKey},
		{"cpamp_admin_auth", "Bearer " + cpampAdminKey},
	}

	cases := []struct {
		name   string
		method string
		target string
		call   func(http.ResponseWriter, *http.Request)
	}{
		{"management_plugin_pct_dot_escape", http.MethodGet, "/v0/management/codex-invite/%2e%2e/auth-files", handler.Management},
		{"management_builtin_pct_char", http.MethodDelete, "/v0/management/%61uth-files?all=true", handler.Management},
		{"management_rejects_plugin_resource_bypass", http.MethodGet, "/v0/resource/plugins/demo/index.html", handler.Management},
		{"cpa_resource_bare_prefix", http.MethodGet, "/v0/resource/plugins", handler.CPAResource},
		{"cpa_resource_bare_slash", http.MethodGet, "/v0/resource/plugins/", handler.CPAResource},
		{"cpa_resource_trailing_slash_id", http.MethodGet, "/v0/resource/plugins/demo/", handler.CPAResource},
		{"cpa_resource_invalid_id_dot", http.MethodGet, "/v0/resource/plugins/.hidden/index.html", handler.CPAResource},
		{"cpa_resource_trailing_slash_trace_404_before_405", "TRACE", "/v0/resource/plugins/demo/", handler.CPAResource},
		{"management_config_trailing_slash", http.MethodGet, "/v0/management/config/", handler.Management},
		{"management_config_yaml_trailing_slash", http.MethodGet, "/v0/management/config.yaml/", handler.Management},
		{"management_vertex_import_trailing_slash", http.MethodPost, "/v0/management/vertex/import/", handler.Management},
		{"management_oauth_callback_trailing_slash", http.MethodPost, "/v0/management/oauth-callback/", handler.Management},
		{"cpa_resource_pct_dot_escape", http.MethodGet, "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files", handler.CPAResource},
		{"cpa_resource_trace_still_404_before_405", "TRACE", "/v0/resource/plugins/demo/%2e%2e/index.html", handler.CPAResource},
		{"model_list_pct_char_before_405", http.MethodPost, "/v1/%6dodels", handler.ModelList},
		{"v8_apikeys_pct_dot_before_401", http.MethodGet, "/v8/management/config/api-keys/%2e%2e/credentials", handler.V8APIKeysConfig},
		{"v8_models_refresh_pct_char_before_401", http.MethodPost, "/v8/management/models/%72efresh", handler.V8ModelsRefresh},
		{"v8_oauth_pct_char_before_401", http.MethodGet, "/v8/management/oauth/%73tatus", handler.V8OAuth},
		{"v8_plugin_quota_pct_dot_before_401", http.MethodGet, "/v8/management/plugins/%2e%2e/quota", handler.V8PluginQuota},
	}

	for _, ac := range authContexts {
		for _, tc := range cases {
			t.Run(ac.name+"/"+tc.name, func(t *testing.T) {
				baseReq := httptest.NewRequest(tc.method, tc.target, nil)
				markedCtx, mark := proxysvc.WithSavedKeyMark(baseReq.Context())
				req := baseReq.WithContext(markedCtx)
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
				if mark.Attached() || upstreamHits.Load() != 0 {
					t.Fatalf("side effect: attached=%v upstreamHits=%d", mark.Attached(), upstreamHits.Load())
				}
			})
		}
	}
}

func TestCPAResourcePreservesMethodAndFetchMetadataResponsesOnCanonicalPath(t *testing.T) {
	handler := &Handler{
		App: &app.Context{},
	}

	traceReq := httptest.NewRequest("TRACE", "/v0/resource/plugins/demo/index.html", nil)
	traceRec := httptest.NewRecorder()
	handler.CPAResource(traceRec, traceReq)
	if traceRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("TRACE canonical plugin resource status = %d, want 405", traceRec.Code)
	}
}
