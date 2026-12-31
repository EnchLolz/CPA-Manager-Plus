package router

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestV2RouterRefusesNonCanonicalProxyNamespaceWithoutRedirectOrLogInjection(t *testing.T) {
	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origWriter) })

	h := New(&app.Context{})

	targets := []string{
		"/v0/management/../status",
		"/v0/management//auth-files",
		"/v0/management/./auth-files",
		"/v0/management/%61uth-files",
		"/v0/management/codex-invite/%2e%2e/auth-files",
		"/v0/management/auth-files;param=1",
		"/v0/resource/plugins",
		"/v0/resource/plugins/",
		"/v0/resource/plugins/demo/",
		"/v0/resource/plugins/demo/assets/",
		"/v0/resource/plugins/.hidden/index.html",
		"/v0/resource/plugins/-bad/index.html",
		"/v0/resource/plugins/demo/../../v0/management/auth-files",
		"/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files",
		"/v0/resource/plugins/demo/%252e%252e/index.html",
		"/v0//resource/plugins/demo/index.html",
		"/v0/management/config/",
		"/v0/management/config.yaml/",
		"/v0/management/vertex/import/",
		"/v0/management/oauth-callback/",
		"/v8/management/config/api-keys/",
		"/v8/management/config/api-keys/../../credentials",
		"/v8//management/config/api-keys",
		"/v8/management/credentials/",
		"/v8/management/models/refresh/",
		"/v1//models",
		"/v1/%6dodels",
		"/models/%2e%2e/v0/management/config",
		"/foo/../v0/management/auth-files",
		"/v0/management/config%0aFORGED_LOG_LINE",
		"/v0//management%3Ffoo=1",
		"/v0//management%23bar",
		"/v8//management%3Ffoo=1",
		"/v1//models%3Ffoo=1",
		"//%252525252525252525760/management/auth-files",
	}

	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("Authorization", "Bearer should-not-follow-redirect")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Fatalf("GET %s emitted redirect Location=%q", target, loc)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", target, cc)
			}
		})
	}

	if strings.Contains(logBuf.String(), "\nFORGED_LOG_LINE") {
		t.Fatalf("control character in request path forged a newline in request log: %q", logBuf.String())
	}
}

// TestManagerLocalManagementFamiliesNeverFallThroughToCPAProxy proves the four
// Manager-local families are answered locally for every shape (bare slug,
// unknown subpath, trailing slash) and never reach the CPA proxy catch-all, so
// no request to them can be forwarded upstream with the saved management key.
// A zero-value app.Context leaves the panel authorizer nil, so the local
// controller answers 500 before any proxy dispatch; the assertion is that the
// response is local (not the proxy's 412 "usage service is not configured") and
// carries no redirect.
func TestManagerLocalManagementFamiliesNeverFallThroughToCPAProxy(t *testing.T) {
	h := New(&app.Context{})

	for _, path := range []string{
		"/v0/management/dashboard",
		"/v0/management/dashboard/unknown",
		"/v0/management/monitoring",
		"/v0/management/monitoring/unknown",
		"/v0/management/quota-snapshots",
		"/v0/management/quota-snapshots/unknown",
		"/v0/management/cpa-connection",
		"/v0/management/cpa-connection/unknown",
		"/v0/management/cpa-connection/validate",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Header().Get("Location") != "" {
				t.Fatalf("GET %s redirected to %q", path, rec.Header().Get("Location"))
			}
			if strings.Contains(rec.Body.String(), "usage service is not configured") {
				t.Fatalf("GET %s fell through to the CPA proxy", path)
			}
		})
	}
}

func TestV2RouterRejectsNonCanonicalPluginAndTrailingSlashRoutesBeforeAdminAuth(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "router-preauth.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cred, err := security.NewAdminCredential("test-admin-secret", "test")
	if err != nil {
		t.Fatalf("new admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	mgrCfg := managerconfig.New(config.Config{}, st, nil)
	h := New(&app.Context{
		AdminAuthService: adminauth.New(config.Config{}, st),
		ProxyService:     proxysvc.New(mgrCfg, st),
	})

	for _, tc := range []struct {
		method string
		target string
	}{
		{http.MethodGet, "/v0/resource/plugins"},
		{http.MethodGet, "/v0/resource/plugins/"},
		{http.MethodGet, "/v0/resource/plugins/demo/"},
		{http.MethodGet, "/v0/resource/plugins/demo/assets/"},
		{http.MethodGet, "/v0/management/config/"},
		{http.MethodGet, "/v0/management/config.yaml/"},
		{http.MethodPost, "/v0/management/vertex/import/"},
		{http.MethodPost, "/v0/management/oauth-callback/"},
	} {
		for _, authHeader := range []string{"", "Bearer wrong-token", "Bearer test-admin-secret"} {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s auth=%q status = %d, want 404", tc.method, tc.target, authHeader, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("%s %s auth=%q Cache-Control = %q, want no-store", tc.method, tc.target, authHeader, cc)
			}
		}
	}
}
