package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type v8RouteMatrixCase struct {
	name             string
	path             string
	allowedMethods   []string
	disallowedMethod string
}

func fullV8ManagementRouteMatrix() []v8RouteMatrixCase {
	return []v8RouteMatrixCase{
		{name: "config_api_keys_root", path: "/v8/management/config/api-keys", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPut},
		{name: "config_api_keys_family", path: "/v8/management/config/api-keys/claude", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "models_refresh", path: "/v8/management/models/refresh", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "credentials", path: "/v8/management/credentials", allowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodDelete}, disallowedMethod: http.MethodPut},
		{name: "credentials_status", path: "/v8/management/credentials/status", allowedMethods: []string{http.MethodPatch}, disallowedMethod: http.MethodGet},
		{name: "credentials_fields", path: "/v8/management/credentials/fields", allowedMethods: []string{http.MethodPatch}, disallowedMethod: http.MethodPost},
		{name: "credentials_download", path: "/v8/management/credentials/download", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodDelete},
		{name: "credentials_models", path: "/v8/management/credentials/models", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "credentials_refresh", path: "/v8/management/credentials/refresh", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "oauth_siwc_bind", path: "/v8/management/oauth/siwc/bind", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "oauth_callback", path: "/v8/management/oauth/callback", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "oauth_status", path: "/v8/management/oauth/status", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "oauth_session", path: "/v8/management/oauth/session", allowedMethods: []string{http.MethodDelete}, disallowedMethod: http.MethodGet},
		{name: "oauth_auth_url", path: "/v8/management/oauth/auth-url", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "oauth_import", path: "/v8/management/oauth/import", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "plugins_root", path: "/v8/management/plugins", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "plugins_item_delete", path: "/v8/management/plugins/workbuddy", allowedMethods: []string{http.MethodDelete}, disallowedMethod: http.MethodGet},
		{name: "plugins_store", path: "/v8/management/plugins/store", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodDelete},
		{name: "plugins_store_install", path: "/v8/management/plugins/store/workbuddy/install", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "plugins_quota", path: "/v8/management/plugins/workbuddy/quota", allowedMethods: []string{http.MethodGet, http.MethodPost}, disallowedMethod: http.MethodDelete},
		{name: "plugin_routes", path: "/v8/management/plugin-routes/workbuddy/status", allowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead}, disallowedMethod: http.MethodTrace},
		{name: "config_root", path: "/v8/management/config", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPut},
		{name: "config_yaml", path: "/v8/management/config.yaml", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_access_api_keys", path: "/v8/management/config/access/api-keys", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_obs_logs_debug", path: "/v8/management/config/observability/logs/debug", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "config_obs_logs_to_file", path: "/v8/management/config/observability/logs/logging-to-file", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_obs_logs_req_log", path: "/v8/management/config/observability/logs/request-log", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPost},
		{name: "config_obs_logs_max_size", path: "/v8/management/config/observability/logs/logs-max-total-size-mb", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "config_obs_logs_err_files", path: "/v8/management/config/observability/logs/error-logs-max-files", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_obs_usage_enabled", path: "/v8/management/config/observability/usage/usage-statistics-enabled", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_routing_retry", path: "/v8/management/config/routing/retry/request-retry", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "config_routing_prefix", path: "/v8/management/config/routing/force-model-prefix", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "config_routing_strategy", path: "/v8/management/config/routing/strategy", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodPatch},
		{name: "config_oauth_ws_auth", path: "/v8/management/config/oauth/providers/aistudio/ws-auth", allowedMethods: []string{http.MethodGet, http.MethodPut}, disallowedMethod: http.MethodDelete},
		{name: "config_requests_proxy_url", path: "/v8/management/config/requests/proxy-url", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodDelete}, disallowedMethod: http.MethodPatch},
		{name: "config_oauth_excluded", path: "/v8/management/config/oauth/excluded-models", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "config_oauth_excluded_provider", path: "/v8/management/config/oauth/excluded-models/codex", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "config_oauth_alias", path: "/v8/management/config/oauth/model-alias", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "config_oauth_alias_channel", path: "/v8/management/config/oauth/model-alias/claude", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "config_plugins_configs", path: "/v8/management/config/plugins/configs/workbuddy", allowedMethods: []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "routing_cooldown_reset", path: "/v8/management/routing/cooldown/reset", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "routing_model_defs", path: "/v8/management/routing/model-definitions/openai", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "observability_logs", path: "/v8/management/observability/logs", allowedMethods: []string{http.MethodGet, http.MethodDelete}, disallowedMethod: http.MethodPost},
		{name: "observability_logs_errors", path: "/v8/management/observability/logs/errors", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodDelete},
		{name: "observability_logs_error_file", path: "/v8/management/observability/logs/errors/err-2026.log", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodDelete},
		{name: "observability_logs_request", path: "/v8/management/observability/logs/requests/req-123", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "observability_usage_api_keys", path: "/v8/management/observability/usage/api-keys", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
		{name: "requests_api_call", path: "/v8/management/requests/api-call", allowedMethods: []string{http.MethodPost}, disallowedMethod: http.MethodGet},
		{name: "server_latest_version", path: "/v8/management/server/latest-version", allowedMethods: []string{http.MethodGet}, disallowedMethod: http.MethodPost},
	}
}

func TestCPAV8ManagementAllowlistAndMethods(t *testing.T) {
	for _, tc := range fullV8ManagementRouteMatrix() {
		t.Run(tc.name, func(t *testing.T) {
			if !IsCPAV8ManagementPath(tc.path) {
				t.Fatalf("IsCPAV8ManagementPath(%q) = false, want true", tc.path)
			}
			if IsUnexposedCPAV8ManagementSubtreePath(tc.path) {
				t.Fatalf("IsUnexposedCPAV8ManagementSubtreePath(%q) = true, want false", tc.path)
			}
			for _, method := range tc.allowedMethods {
				if !CPAV8ManagementMethodAllowed(tc.path, method) {
					t.Fatalf("CPAV8ManagementMethodAllowed(%q, %s) = false, want true", tc.path, method)
				}
				req := httptest.NewRequest(method, "http://example.test"+tc.path, nil)
				if !IsCanonicalV8ManagementRequest(req) {
					t.Fatalf("IsCanonicalV8ManagementRequest(%s %q) = false, want true", method, tc.path)
				}
				if IsNonCanonicalV8ManagementRequest(req) {
					t.Fatalf("IsNonCanonicalV8ManagementRequest(%s %q) = true, want false", method, tc.path)
				}
			}
			if CPAV8ManagementMethodAllowed(tc.path, tc.disallowedMethod) {
				t.Fatalf("CPAV8ManagementMethodAllowed(%q, %s) = true, want false", tc.path, tc.disallowedMethod)
			}
			if CPAV8ManagementMethodAllowed(tc.path, http.MethodOptions) {
				t.Fatalf("CPAV8ManagementMethodAllowed(%q, OPTIONS) = true, want false", tc.path)
			}
		})
	}
	for _, disallowedMethod := range []string{http.MethodPatch, http.MethodDelete} {
		if CPAV8ManagementMethodAllowed("/v8/management/config/access/api-keys", disallowedMethod) {
			t.Fatalf("CPAV8ManagementMethodAllowed(/v8/management/config/access/api-keys, %s) = true, want false", disallowedMethod)
		}
	}
}

func TestCPAV8ManagementRejectsUnexposedAndNonCanonicalPaths(t *testing.T) {
	unexposedPaths := []string{
		"/v8/management",
		"/v8/management/unknown",
		"/v8/management/config/management",
		"/v8/management/config/management/secret",
		"/v8/management/config/remote-management",
		"/v8/management/config/server",
		"/v8/management/config/server/port",
		"/v8/management/config/plugins",
		"/v8/management/config/plugins/configs",
		"/v8/management/config/oauth/excluded-models/codex/extra",
		"/v8/management/config/oauth/model-alias/claude/extra",
		"/v8/management/config/plugins/configs/..bad",
		"/v8/management/config/plugins/configs/work:buddy",
		"/v8/management/config/plugins/configs/work*buddy",
		"/v8/management/config/",
		"/v8/management/config.yaml/",
		"/v8/management/config/access/api-keys/",
		"/v8/management/credentials/",
		"/v8/management/credentials/verify",
		"/v8/management/observability/usage/queue",
		"/v8/management/observability/logs/errors/a/b",
		"/v8/management/observability/logs/requests",
		"/v8/management/observability/logs/requests/a/b",
		"/v8/management/routing/model-definitions",
		"/v8/management/routing/model-definitions/a/b",
		"/v8/management/plugins/store/install",
		"/v8/management/plugins/store/workbuddy",
		"/v8/management/plugins/store/bad:id/install",
		"/v8/management/plugins/workbuddy/config",
		"/v8/management/reload",
		"/v8/management/observability/logs/errors/.hidden",
		"/v8/management/observability/logs/requests/.hidden",
		"/v8/management/config/oauth/excluded-models/.hidden",
		"/v8/management/config/oauth/model-alias/.hidden",
		"/v8/management/routing/model-definitions/.hidden",
		"/v8/management/config/plugins/configs/.hidden",
		"/v8/management/plugins/.hidden",
		"/v8/management/observability/logs/requests/" + strings.Repeat("a", 257),
		"/v8/management/config/oauth/excluded-models/" + strings.Repeat("a", 257),
	}
	for _, path := range unexposedPaths {
		if IsCPAV8ManagementPath(path) {
			t.Fatalf("IsCPAV8ManagementPath(%q) = true, want false", path)
		}
		if !IsUnexposedCPAV8ManagementSubtreePath(path) {
			t.Fatalf("IsUnexposedCPAV8ManagementSubtreePath(%q) = false, want true", path)
		}
	}

	nonCanonicalTargets := []string{
		"/v8/management/config/",
		"/v8/management/config.yaml/",
		"/v8/management//config",
		"//v8/management/config",
		"/v8/management/./config",
		"/v8/management/../v0/management/config",
		"/v8/management/%2e%2e/config",
		"/v8/management/config%2Faccess%2Fapi-keys",
		"/v8/management/plugins/store/%2e%2e/install",
		"/v8/management/config/oauth/excluded-models/%2f",
		"/v8/management/observability/logs/errors/%5c",
		"/v8/management/observability/logs/requests/%252e",
	}
	for _, target := range nonCanonicalTargets {
		req := httptest.NewRequest(http.MethodGet, "http://example.test"+target, nil)
		if IsCanonicalV8ManagementRequest(req) {
			t.Fatalf("IsCanonicalV8ManagementRequest(%q) = true, want false", target)
		}
		if !IsNonCanonicalV8ManagementRequest(req) {
			t.Fatalf("IsNonCanonicalV8ManagementRequest(%q) = false, want true", target)
		}
		if !IsNonCanonicalProxyNamespaceRequest(req) {
			t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = false, want true", target)
		}
	}
	// Control character in raw URL path segment fails canonicalization cleanly.
	ctrlReq := httptest.NewRequest(http.MethodGet, "http://example.test/v8/management/routing/model-definitions/openai%00", nil)
	if IsCanonicalV8ManagementRequest(ctrlReq) {
		t.Fatalf("control-char escaped target should not be canonical")
	}
	// Dynamic segment length boundary (256 bytes allowed, 257 rejected) and non-encoded canonical policy (log%201 rejected).
	maxLenPath := "/v8/management/observability/logs/requests/" + strings.Repeat("a", 256)
	if !IsCPAV8ManagementPath(maxLenPath) || !IsCanonicalV8ManagementRequest(httptest.NewRequest(http.MethodGet, "http://example.test"+maxLenPath, nil)) {
		t.Fatalf("expected 256-byte dynamic segment to be allowed and canonical")
	}
	encodedSpaceReq := httptest.NewRequest(http.MethodGet, "http://example.test/v8/management/observability/logs/requests/log%201", nil)
	if IsCanonicalV8ManagementRequest(encodedSpaceReq) || !IsNonCanonicalV8ManagementRequest(encodedSpaceReq) {
		t.Fatalf("expected percent-encoded log%%201 to be rejected by canonical_path.go policy")
	}
}

func TestProxyV8ManagementForwardingAndSanitization(t *testing.T) {
	const savedKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	type observedUpstream struct {
		method         string
		path           string
		query          string
		acceptEncoding string
		body           string
	}
	var seen []observedUpstream
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		seen = append(seen, observedUpstream{
			method:         r.Method,
			path:           r.URL.Path,
			query:          r.URL.RawQuery,
			acceptEncoding: r.Header.Get("Accept-Encoding"),
			body:           string(bodyBytes),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	svc := fixture.service
	for _, tc := range []struct {
		method             string
		target             string
		body               string
		wantPath           string
		wantQuery          string
		wantAcceptEncoding string
	}{
		{method: http.MethodGet, target: "/v8/management/config", wantPath: "/v8/management/config", wantAcceptEncoding: "identity"},
		{method: http.MethodGet, target: "/v8/management/config.yaml", wantPath: "/v8/management/config.yaml", wantAcceptEncoding: "identity"},
		{method: http.MethodPut, target: "/v8/management/config.yaml", body: "port: 8317\n", wantPath: "/v8/management/config.yaml", wantAcceptEncoding: "identity"},
		{method: http.MethodGet, target: "/v8/management/config/access/api-keys", wantPath: "/v8/management/config/access/api-keys", wantAcceptEncoding: "identity"},
		{method: http.MethodPut, target: "/v8/management/config/access/api-keys", body: `["sk-1","sk-2"]`, wantPath: "/v8/management/config/access/api-keys", wantAcceptEncoding: "identity"},
		{method: http.MethodGet, target: "/v8/management/config/observability/logs/debug", wantPath: "/v8/management/config/observability/logs/debug"},
		{method: http.MethodPut, target: "/v8/management/config/observability/logs/debug", body: `{"value":true}`, wantPath: "/v8/management/config/observability/logs/debug"},
		{method: http.MethodGet, target: "/v8/management/config/oauth/model-alias/codex", wantPath: "/v8/management/config/oauth/model-alias/codex"},
		{method: http.MethodPatch, target: "/v8/management/config/plugins/configs/workbuddy", body: `{"enabled":true}`, wantPath: "/v8/management/config/plugins/configs/workbuddy"},
		{method: http.MethodGet, target: "/v8/management/credentials/download?name=a.json", wantPath: "/v8/management/credentials/download", wantQuery: "name=a.json"},
		{method: http.MethodGet, target: "/v8/management/credentials/models?name=a.json", wantPath: "/v8/management/credentials/models", wantQuery: "name=a.json"},
		{method: http.MethodPost, target: "/v8/management/credentials/refresh", wantPath: "/v8/management/credentials/refresh"},
		{method: http.MethodPost, target: "/v8/management/routing/cooldown/reset", body: `{}`, wantPath: "/v8/management/routing/cooldown/reset"},
		{method: http.MethodGet, target: "/v8/management/routing/model-definitions/claude", wantPath: "/v8/management/routing/model-definitions/claude"},
		{method: http.MethodGet, target: "/v8/management/oauth/auth-url?provider=codex", wantPath: "/v8/management/oauth/auth-url", wantQuery: "provider=codex"},
		{method: http.MethodPost, target: "/v8/management/oauth/import", body: `{"provider":"vertex"}`, wantPath: "/v8/management/oauth/import"},
		{method: http.MethodGet, target: "/v8/management/observability/logs?after=1", wantPath: "/v8/management/observability/logs", wantQuery: "after=1"},
		{method: http.MethodDelete, target: "/v8/management/observability/logs", wantPath: "/v8/management/observability/logs"},
		{method: http.MethodGet, target: "/v8/management/observability/logs/errors/error-1.log", wantPath: "/v8/management/observability/logs/errors/error-1.log"},
		{method: http.MethodGet, target: "/v8/management/observability/logs/requests/req-42", wantPath: "/v8/management/observability/logs/requests/req-42"},
		{method: http.MethodGet, target: "/v8/management/observability/usage/api-keys", wantPath: "/v8/management/observability/usage/api-keys"},
		{method: http.MethodPost, target: "/v8/management/requests/api-call", body: `{"url":"https://api.example.com"}`, wantPath: "/v8/management/requests/api-call"},
		{method: http.MethodGet, target: "/v8/management/plugins", wantPath: "/v8/management/plugins"},
		{method: http.MethodDelete, target: "/v8/management/plugins/workbuddy", wantPath: "/v8/management/plugins/workbuddy"},
		{method: http.MethodGet, target: "/v8/management/plugins/store", wantPath: "/v8/management/plugins/store"},
		{method: http.MethodPost, target: "/v8/management/plugins/store/workbuddy/install", body: `{}`, wantPath: "/v8/management/plugins/store/workbuddy/install"},
		{method: http.MethodGet, target: "/v8/management/server/latest-version", wantPath: "/v8/management/server/latest-version"},
	} {
		seen = nil
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		req := httptest.NewRequest(tc.method, tc.target, bodyReader)
		req.Header.Set("Authorization", "Bearer admin-token-should-not-leak")
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		beforeAuth := len(*fixture.upstreamAuthorizations)
		svc.ProxyV8Management(rr, req, func(w http.ResponseWriter, status int, err error) {
			http.Error(w, err.Error(), status)
		}, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d body=%s", tc.method, tc.target, rr.Code, rr.Body.String())
		}
		if len(seen) != 1 || len(*fixture.upstreamAuthorizations) != beforeAuth+1 {
			t.Fatalf("%s %s upstream hits = %d, want 1", tc.method, tc.target, len(seen))
		}
		got := seen[0]
		if got.method != tc.method || got.path != tc.wantPath || got.query != tc.wantQuery {
			t.Fatalf("%s %s upstream = %+v", tc.method, tc.target, got)
		}
		if auth := (*fixture.upstreamAuthorizations)[beforeAuth]; auth != "Bearer "+savedKey {
			t.Fatalf("%s %s authorization = %q, want saved management key", tc.method, tc.target, auth)
		}
		if tc.wantAcceptEncoding != "" && got.acceptEncoding != tc.wantAcceptEncoding {
			t.Fatalf("%s %s Accept-Encoding = %q, want %q", tc.method, tc.target, got.acceptEncoding, tc.wantAcceptEncoding)
		}
		if got.body != tc.body {
			t.Fatalf("%s %s body = %q, want %q", tc.method, tc.target, got.body, tc.body)
		}
	}

	// Disallowed method on allowed path fails with 405 before upstream.
	seen = nil
	disallowedReq := httptest.NewRequest(http.MethodPut, "/v8/management/config", strings.NewReader(`{}`))
	disallowedRR := httptest.NewRecorder()
	svc.ProxyV8Management(disallowedRR, disallowedReq, func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	if disallowedRR.Code != http.StatusMethodNotAllowed || len(seen) != 0 {
		t.Fatalf("PUT /v8/management/config status=%d hits=%d, want 405 and 0 hits", disallowedRR.Code, len(seen))
	}
	for _, disallowed := range []struct {
		method string
		target string
	}{
		{http.MethodPatch, "/v8/management/config/access/api-keys"},
		{http.MethodDelete, "/v8/management/config/access/api-keys"},
		{http.MethodDelete, "/v8/management/plugins/store"},
	} {
		seen = nil
		rr := httptest.NewRecorder()
		svc.ProxyV8Management(rr, httptest.NewRequest(disallowed.method, disallowed.target, nil), func(w http.ResponseWriter, status int, err error) {
			http.Error(w, err.Error(), status)
		}, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		})
		if rr.Code != http.StatusMethodNotAllowed || len(seen) != 0 {
			t.Fatalf("%s %s status=%d hits=%d, want 405 and 0 hits", disallowed.method, disallowed.target, rr.Code, len(seen))
		}
	}

	// Direct PUT /v8/management/config/access/api-keys validates strict JSON string arrays
	// even when no Embedded apiKeyMutation service is attached (non-Embedded mode).
	for _, badBody := range []struct {
		name string
		body string
	}{
		{name: "object", body: `{"api-keys":["k1"]}`},
		{name: "non-string-element", body: `[123]`},
		{name: "trailing-data", body: `["k1"] extra`},
		{name: "empty", body: ``},
		{name: "oversized", body: `["` + strings.Repeat("a", maxAPIKeyMutationInspectionBytes+16) + `"]`},
	} {
		seen = nil
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(badBody.body))
		svc.ProxyV8Management(rr, req, func(w http.ResponseWriter, status int, err error) {
			http.Error(w, err.Error(), status)
		}, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		})
		if rr.Code != http.StatusConflict || len(seen) != 0 {
			t.Fatalf("non-Embedded PUT access/api-keys (%s) status=%d hits=%d, want 409 and 0 hits", badBody.name, rr.Code, len(seen))
		}
	}

	// Unexposed path fails closed with 404 before upstream even via ProxyManagement.
	unexposedReq := httptest.NewRequest(http.MethodGet, "/v8/management/config/remote-management", nil)
	unexposedRR := httptest.NewRecorder()
	svc.ProxyManagement(unexposedRR, unexposedReq, func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	})
	if unexposedRR.Code != http.StatusNotFound || len(seen) != 0 {
		t.Fatalf("ProxyManagement unexposed v8 status=%d hits=%d, want 404 and 0 hits", unexposedRR.Code, len(seen))
	}
}

func TestProxyV8PluginConfigETagAndConditionalPatch(t *testing.T) {
	const (
		savedKey     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		configPath   = "/v8/management/config/plugins/configs/model-router"
		strongETagV1 = "\"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\""
		strongETagV2 = "\"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210\""
		strongETagV3 = "\"111122223333444455556666777788889999aaaabbbbccccddddeeeeffff0000\""
	)

	type upstreamState struct {
		mu           sync.Mutex
		currentETag  string
		currentBody  string
		nextETag     string
		deleteStatus int
		lastMethod   string
		lastPath     string
		lastIfMatch  string
		lastBody     string
	}
	state := &upstreamState{
		currentETag:  strongETagV1,
		currentBody:  `{"enabled":true,"version":1}`,
		nextETag:     strongETagV2,
		deleteStatus: http.StatusOK,
	}
	resetState := func(etag, body, next string, deleteStatus int) {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.currentETag = etag
		state.currentBody = body
		state.nextETag = next
		state.deleteStatus = deleteStatus
		state.lastMethod = ""
		state.lastPath = ""
		state.lastIfMatch = ""
		state.lastBody = ""
	}

	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != configPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("upstream read body: %v", err)
		}
		state.mu.Lock()
		defer state.mu.Unlock()
		state.lastMethod = r.Method
		state.lastPath = r.URL.Path
		state.lastIfMatch = r.Header.Get("If-Match")
		state.lastBody = string(bodyBytes)

		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("ETag", state.currentETag)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(state.currentBody))
		case http.MethodPut:
			ifMatch := r.Header.Get("If-Match")
			if ifMatch != "" && ifMatch != state.currentETag {
				w.Header().Set("ETag", state.currentETag)
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"error":"etag_mismatch","if_match":` + strconv.Quote(ifMatch) + `}`))
				return
			}
			state.currentBody = string(bodyBytes)
			state.currentETag = state.nextETag
			w.Header().Set("ETag", state.currentETag)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(state.currentBody))
		case http.MethodPatch:
			ifMatch := r.Header.Get("If-Match")
			if ifMatch != state.currentETag {
				w.Header().Set("ETag", state.currentETag)
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"error":"etag_mismatch","if_match":` + strconv.Quote(ifMatch) + `}`))
				return
			}
			state.currentBody = string(bodyBytes)
			state.currentETag = state.nextETag
			w.Header().Set("ETag", state.currentETag)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(state.currentBody))
		case http.MethodDelete:
			ifMatch := r.Header.Get("If-Match")
			if ifMatch != "" && ifMatch != state.currentETag {
				w.Header().Set("ETag", state.currentETag)
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"error":"etag_mismatch","if_match":` + strconv.Quote(ifMatch) + `}`))
				return
			}
			state.currentBody = ""
			state.currentETag = ""
			if state.deleteStatus == http.StatusNoContent {
				w.Header().Del("Content-Type")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"deleted":true}`))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	svc := fixture.service
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("get_returns_200_with_strong_quoted_etag", func(t *testing.T) {
		resetState(strongETagV1, `{"enabled":true,"version":1}`, strongETagV2, http.StatusOK)
		before := len(*fixture.upstreamAuthorizations)
		getRec := httptest.NewRecorder()
		svc.ProxyV8Management(getRec, httptest.NewRequest(http.MethodGet, configPath, nil), writeProxyError, methodNotAllowed)
		if getRec.Code != http.StatusOK || getRec.Header().Get("ETag") != strongETagV1 || getRec.Body.String() != `{"enabled":true,"version":1}` {
			t.Fatalf("GET config = (status=%d, etag=%q, body=%q)", getRec.Code, getRec.Header().Get("ETag"), getRec.Body.String())
		}
		if len(*fixture.upstreamAuthorizations) != before+1 || (*fixture.upstreamAuthorizations)[before] != "Bearer "+savedKey {
			t.Fatalf("GET authorization = %v, want saved management key", (*fixture.upstreamAuthorizations)[before:])
		}
	})

	t.Run("put_unconditional_updates_config_and_returns_strong_quoted_etag", func(t *testing.T) {
		resetState(strongETagV1, `{"enabled":true,"version":1}`, strongETagV2, http.StatusOK)
		putReq := httptest.NewRequest(http.MethodPut, configPath, strings.NewReader(`{"enabled":true,"version":2}`))
		putReq.Header.Set("Content-Type", "application/json")
		putRec := httptest.NewRecorder()
		svc.ProxyV8Management(putRec, putReq, writeProxyError, methodNotAllowed)
		if putRec.Code != http.StatusOK || putRec.Header().Get("ETag") != strongETagV2 || putRec.Body.String() != `{"enabled":true,"version":2}` {
			t.Fatalf("PUT config = (status=%d, etag=%q, body=%q)", putRec.Code, putRec.Header().Get("ETag"), putRec.Body.String())
		}
	})

	t.Run("put_with_matching_if_match_returns_200_and_updated_etag", func(t *testing.T) {
		resetState(strongETagV1, `{"enabled":true,"version":1}`, strongETagV2, http.StatusOK)
		before := len(*fixture.upstreamAuthorizations)
		putReq := httptest.NewRequest(http.MethodPut, configPath, strings.NewReader(`{"enabled":true,"version":2}`))
		putReq.Header.Set("Content-Type", "application/json")
		putReq.Header.Set("Authorization", "Bearer caller-token-must-not-forward")
		putReq.Header.Set("If-Match", strongETagV1)
		putRec := httptest.NewRecorder()
		svc.ProxyV8Management(putRec, putReq, writeProxyError, methodNotAllowed)
		if putRec.Code != http.StatusOK || putRec.Header().Get("ETag") != strongETagV2 || putRec.Body.String() != `{"enabled":true,"version":2}` {
			t.Fatalf("conditional PUT config = (status=%d, etag=%q, body=%q), want (200, %q, updated body)", putRec.Code, putRec.Header().Get("ETag"), putRec.Body.String(), strongETagV2)
		}
		state.mu.Lock()
		gotIfMatch := state.lastIfMatch
		state.mu.Unlock()
		if gotIfMatch != strongETagV1 {
			t.Fatalf("upstream PUT If-Match = %q, want %q", gotIfMatch, strongETagV1)
		}
		if len(*fixture.upstreamAuthorizations) != before+1 || (*fixture.upstreamAuthorizations)[before] != "Bearer "+savedKey {
			t.Fatalf("conditional PUT authorization = %v, want saved management key", (*fixture.upstreamAuthorizations)[before:])
		}
	})

	t.Run("put_with_stale_if_match_returns_412", func(t *testing.T) {
		resetState(strongETagV2, `{"enabled":true,"version":2}`, strongETagV3, http.StatusOK)
		putReq := httptest.NewRequest(http.MethodPut, configPath, strings.NewReader(`{"enabled":false,"version":99}`))
		putReq.Header.Set("Content-Type", "application/json")
		putReq.Header.Set("If-Match", strongETagV1)
		putRec := httptest.NewRecorder()
		svc.ProxyV8Management(putRec, putReq, writeProxyError, methodNotAllowed)
		if putRec.Code != http.StatusPreconditionFailed || putRec.Header().Get("ETag") != strongETagV2 {
			t.Fatalf("stale PUT config = (status=%d, etag=%q, body=%q), want (412, %q)", putRec.Code, putRec.Header().Get("ETag"), putRec.Body.String(), strongETagV2)
		}
		if got, want := putRec.Body.String(), `{"error":"etag_mismatch","if_match":`+strconv.Quote(strongETagV1)+`}`; got != want {
			t.Fatalf("stale PUT upstream body = %q, want %q", got, want)
		}
		// Confirm the failed precondition left the stored config untouched.
		getRec := httptest.NewRecorder()
		svc.ProxyV8Management(getRec, httptest.NewRequest(http.MethodGet, configPath, nil), writeProxyError, methodNotAllowed)
		if getRec.Code != http.StatusOK || getRec.Header().Get("ETag") != strongETagV2 || getRec.Body.String() != `{"enabled":true,"version":2}` {
			t.Fatalf("post-412 GET config = (status=%d, etag=%q, body=%q)", getRec.Code, getRec.Header().Get("ETag"), getRec.Body.String())
		}
	})

	t.Run("patch_with_matching_if_match_returns_200_and_advances_etag", func(t *testing.T) {
		resetState(strongETagV2, `{"enabled":true,"version":2}`, strongETagV3, http.StatusOK)
		matchPatchReq := httptest.NewRequest(http.MethodPatch, configPath, strings.NewReader(`{"enabled":false,"version":3}`))
		matchPatchReq.Header.Set("Content-Type", "application/json")
		matchPatchReq.Header.Set("If-Match", strongETagV2)
		matchPatchRec := httptest.NewRecorder()
		svc.ProxyV8Management(matchPatchRec, matchPatchReq, writeProxyError, methodNotAllowed)
		if matchPatchRec.Code != http.StatusOK || matchPatchRec.Header().Get("ETag") != strongETagV3 || matchPatchRec.Body.String() != `{"enabled":false,"version":3}` {
			t.Fatalf("matching PATCH config = (status=%d, etag=%q, body=%q)", matchPatchRec.Code, matchPatchRec.Header().Get("ETag"), matchPatchRec.Body.String())
		}
	})

	t.Run("patch_with_stale_if_match_returns_412", func(t *testing.T) {
		resetState(strongETagV3, `{"enabled":false,"version":3}`, "", http.StatusOK)
		stalePatchReq := httptest.NewRequest(http.MethodPatch, configPath, strings.NewReader(`{"enabled":true}`))
		stalePatchReq.Header.Set("Content-Type", "application/json")
		stalePatchReq.Header.Set("If-Match", strongETagV1)
		stalePatchRec := httptest.NewRecorder()
		svc.ProxyV8Management(stalePatchRec, stalePatchReq, writeProxyError, methodNotAllowed)
		if stalePatchRec.Code != http.StatusPreconditionFailed || stalePatchRec.Header().Get("ETag") != strongETagV3 {
			t.Fatalf("stale PATCH config = (status=%d, etag=%q, body=%q), want 412 and %q", stalePatchRec.Code, stalePatchRec.Header().Get("ETag"), stalePatchRec.Body.String(), strongETagV3)
		}
		if got, want := stalePatchRec.Body.String(), `{"error":"etag_mismatch","if_match":`+strconv.Quote(strongETagV1)+`}`; got != want {
			t.Fatalf("stale PATCH upstream body = %q, expected forwarded stale If-Match", got)
		}
	})

	t.Run("delete_forwards_cleanly_for_200_and_204", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			status   int
			ifMatch  string
			wantBody string
		}{
			{name: "200_ok", status: http.StatusOK, wantBody: `{"deleted":true}`},
			{name: "204_no_content", status: http.StatusNoContent, ifMatch: strongETagV3, wantBody: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resetState(strongETagV3, `{"enabled":false,"version":3}`, "", tc.status)
				before := len(*fixture.upstreamAuthorizations)
				delReq := httptest.NewRequest(http.MethodDelete, configPath, nil)
				delReq.Header.Set("Authorization", "Bearer caller-token-must-not-forward")
				if tc.ifMatch != "" {
					delReq.Header.Set("If-Match", tc.ifMatch)
				}
				delRec := httptest.NewRecorder()
				svc.ProxyV8Management(delRec, delReq, writeProxyError, methodNotAllowed)
				if delRec.Code != tc.status || delRec.Body.String() != tc.wantBody {
					t.Fatalf("DELETE %s = (status=%d, body=%q), want (%d, %q)", tc.name, delRec.Code, delRec.Body.String(), tc.status, tc.wantBody)
				}
				if tc.status == http.StatusNoContent {
					if got := delRec.Header().Get("Content-Length"); got != "" {
						t.Fatalf("DELETE 204 Content-Length = %q, want empty", got)
					}
				}
				state.mu.Lock()
				gotMethod := state.lastMethod
				gotPath := state.lastPath
				gotIfMatch := state.lastIfMatch
				gotBody := state.lastBody
				state.mu.Unlock()
				if gotMethod != http.MethodDelete || gotPath != configPath || gotIfMatch != tc.ifMatch || gotBody != "" {
					t.Fatalf("upstream DELETE = (method=%q, path=%q, if_match=%q, body=%q), want (DELETE, %q, %q, \"\")", gotMethod, gotPath, gotIfMatch, gotBody, configPath, tc.ifMatch)
				}
				if len(*fixture.upstreamAuthorizations) != before+1 || (*fixture.upstreamAuthorizations)[before] != "Bearer "+savedKey {
					t.Fatalf("DELETE authorization = %v, want saved management key", (*fixture.upstreamAuthorizations)[before:])
				}
			})
		}
	})

	t.Run("delete_with_stale_if_match_returns_412", func(t *testing.T) {
		resetState(strongETagV3, `{"enabled":false,"version":3}`, "", http.StatusOK)
		delReq := httptest.NewRequest(http.MethodDelete, configPath, nil)
		delReq.Header.Set("If-Match", strongETagV1)
		delRec := httptest.NewRecorder()
		svc.ProxyV8Management(delRec, delReq, writeProxyError, methodNotAllowed)
		if delRec.Code != http.StatusPreconditionFailed || delRec.Header().Get("ETag") != strongETagV3 {
			t.Fatalf("stale DELETE = (status=%d, etag=%q), want (412, %q)", delRec.Code, delRec.Header().Get("ETag"), strongETagV3)
		}
		if got, want := delRec.Body.String(), `{"error":"etag_mismatch","if_match":`+strconv.Quote(strongETagV1)+`}`; got != want {
			t.Fatalf("stale DELETE upstream body = %q, want %q", got, want)
		}
		state.mu.Lock()
		unchangedBody := state.currentBody
		unchangedETag := state.currentETag
		state.mu.Unlock()
		if unchangedBody != `{"enabled":false,"version":3}` || unchangedETag != strongETagV3 {
			t.Fatalf("stale DELETE mutated upstream state: body=%q etag=%q", unchangedBody, unchangedETag)
		}
	})
}
