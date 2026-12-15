package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type failOnReadBody struct {
	reads atomic.Int64
}

func (b *failOnReadBody) Read(_ []byte) (int, error) {
	b.reads.Add(1)
	return 0, io.EOF
}

func (b *failOnReadBody) Close() error {
	return nil
}

func newNormalizingUpstreamProxy(t *testing.T, cpaTarget string, proxyHits *atomic.Int64, seenMgmtKey *atomic.Int64, savedMgmtKey string) *httptest.Server {
	t.Helper()
	parsed, err := url.Parse(cpaTarget)
	if err != nil {
		t.Fatalf("parse cpa target: %v", err)
	}
	rp := httputil.NewSingleHostReverseProxy(parsed)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = path.Clean("/" + strings.ReplaceAll(req.URL.Path, "\\", "/"))
		req.URL.RawPath = ""
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+savedMgmtKey {
			seenMgmtKey.Add(1)
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProxyEntrypointsRejectNonCanonicalPathsWithoutSideEffects(t *testing.T) {
	const savedMgmtKey = "synth-saved-cpa-mgmt-key"
	var cpaHits atomic.Int64
	var proxyHits atomic.Int64
	var injectedKeys atomic.Int64

	cpaUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cpaHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+savedMgmtKey {
			injectedKeys.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(cpaUpstream.Close)

	normProxy := newNormalizingUpstreamProxy(t, cpaUpstream.URL, &proxyHits, &injectedKeys, savedMgmtKey)

	dbPath := filepath.Join(t.TempDir(), "proxy-canonical.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: normProxy.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
		FileName:        "codex-seed.json",
		Provider:        "codex",
		AuthIndex:       "auth-seed",
		AccountID:       "acct-seed",
		AccountSnapshot: "seed@example.com",
	}); err != nil {
		t.Fatalf("seed ownership: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	entrypoints := []struct {
		name   string
		invoke func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name:   "ProxyManagement",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.ProxyManagement(w, r, writeErr) },
		},
		{
			name:   "ProxyPluginManagement",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginManagement(w, r, writeErr) },
		},
		{
			name: "ProxyPluginManagementWithCallerAuth",
			invoke: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginManagementWithCallerAuth(w, r, writeErr)
			},
		},
		{
			name:   "ProxyPluginResource",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginResource(w, r, writeErr) },
		},
		{
			name: "ProxyPluginResourceWithCallerAuth",
			invoke: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginResourceWithCallerAuth(w, r, writeErr)
			},
		},
		{
			name:   "proxyWithSavedManagementKey",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.proxyWithSavedManagementKey(w, r, writeErr) },
		},
		{
			name:   "proxyToSavedSetup",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.proxyToSavedSetup(w, r, writeErr, true, true) },
		},
		{
			name:   "ProxyModelList",
			invoke: func(w http.ResponseWriter, r *http.Request) { svc.ProxyModelList(w, r, writeErr, methodNotAllowed) },
		},
		{
			name: "ProxyV8APIKeysConfig",
			invoke: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyV8APIKeysConfig(w, r, writeErr, methodNotAllowed)
			},
		},
	}

	nonCanonicalTargets := []struct {
		name   string
		method string
		target string
	}{
		{name: "plugin_resource_pct_dot_to_auth_files", method: http.MethodDelete, target: "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files?all=true"},
		{name: "plugin_resource_double_pct_dot", method: http.MethodGet, target: "/v0/resource/plugins/demo/%252e%252e/%252e%252e/config"},
		{name: "plugin_resource_pct_slash", method: http.MethodGet, target: "/v0/resource/plugins/demo%2f..%2f..%2fmanagement%2fconfig"},
		{name: "plugin_mgmt_pct_dot_to_auth_files", method: http.MethodDelete, target: "/v0/management/codex-invite/%2e%2e/auth-files?all=true"},
		{name: "plugin_mgmt_pct_dot_to_v8_apikeys", method: http.MethodPut, target: "/v0/management/codex-invite/%2e%2e/%2e%2e/%2e%2e/v8/management/config/api-keys"},
		{name: "mgmt_head_pct_dot", method: http.MethodGet, target: "/v0/management/%2e%2e/%2e%2e/v1/models"},
		{name: "mgmt_single_pct_dot_auth_files", method: http.MethodDelete, target: "/v0/management/%2e/auth-files?all=true"},
		{name: "mgmt_pct_char_auth_files", method: http.MethodDelete, target: "/v0/management/%61uth-files?all=true"},
		{name: "mgmt_pct_slash_subpath", method: http.MethodPatch, target: "/v0/management/auth-files%2fstatus"},
		{name: "mgmt_double_slash_auth_files", method: http.MethodDelete, target: "/v0/management//auth-files?all=true"},
		{name: "mgmt_matrix_param_auth_files", method: http.MethodDelete, target: "/v0/management/auth-files;bypass=1?all=true"},
		{name: "mgmt_backslash_escape", method: http.MethodGet, target: "/v0/management/codex-invite/%5c..%5cauth-files"},
		{name: "mgmt_control_newline", method: http.MethodGet, target: "/v0/management/config%0afake"},
		{name: "models_pct_char", method: http.MethodPost, target: "/v1/%6dodels"},
		{name: "v8_apikeys_trailing_slash", method: http.MethodGet, target: "/v8/management/config/api-keys/"},
	}

	for _, ep := range entrypoints {
		for _, tc := range nonCanonicalTargets {
			if tc.name == "v8_apikeys_trailing_slash" && ep.name != "ProxyV8APIKeysConfig" {
				// Canonical /v8/management/.../ is rejected as out-of-prefix by v0/models
				// entrypoints too, except raw proxyToSavedSetup which validates canonicality,
				// not per-route prefix ownership.
				if ep.name == "proxyToSavedSetup" {
					continue
				}
			}
			t.Run(ep.name+"/"+tc.name, func(t *testing.T) {
				body := &failOnReadBody{}
				req := httptest.NewRequest(tc.method, tc.target, body)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", "http://manager.local:8317")
				rec := httptest.NewRecorder()

				ep.invoke(rec, req)

				if rec.Code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404 (body=%q)", rec.Code, rec.Body.String())
				}
				if loc := rec.Header().Get("Location"); loc != "" {
					t.Fatalf("unexpected redirect Location=%q", loc)
				}
				if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
					t.Fatalf("Cache-Control = %q, want no-store", cc)
				}
				if body.reads.Load() != 0 {
					t.Fatalf("request body was read %d times before canonical rejection", body.reads.Load())
				}
				if proxyHits.Load() != 0 || cpaHits.Load() != 0 {
					t.Fatalf("upstream reached on rejected request: proxyHits=%d cpaHits=%d", proxyHits.Load(), cpaHits.Load())
				}
				if injectedKeys.Load() != 0 {
					t.Fatalf("saved management key injected %d times", injectedKeys.Load())
				}
			})
		}
	}

	// Also test synthetic URL with mismatching RequestURI or literal dot/double-slash without RawPath.
	for _, synthetic := range []*http.Request{
		{Method: http.MethodDelete, URL: &url.URL{Path: "/v0/management//auth-files", RawQuery: "all=true"}, Header: http.Header{}},
		{Method: http.MethodDelete, URL: &url.URL{Path: "/v0/management/./auth-files", RawQuery: "all=true"}, Header: http.Header{}},
		{Method: http.MethodGet, URL: &url.URL{Path: "/v0/resource/plugins/demo/../other/index.html"}, Header: http.Header{}},
		{Method: http.MethodGet, RequestURI: "/v0/management/%63onfig", URL: &url.URL{Path: "/v0/management/config"}, Header: http.Header{}},
		{Method: http.MethodGet, URL: &url.URL{Path: "/v0/management/config", Opaque: "//evil/v0/management/config"}, Header: http.Header{}},
	} {
		for _, ep := range entrypoints {
			rec := httptest.NewRecorder()
			ep.invoke(rec, synthetic)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s synthetic %q (reqURI=%q) status=%d, want 404", ep.name, synthetic.URL.Path, synthetic.RequestURI, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("%s synthetic Cache-Control = %q, want no-store", ep.name, cc)
			}
		}
	}

	items, err := st.ListCodexInspectionDisableOwnership(ctx)
	if err != nil {
		t.Fatalf("list ownership: %v", err)
	}
	if len(items) != 1 || items[0].FileName != "codex-seed.json" {
		t.Fatalf("seeded ownership row changed: items=%#v", items)
	}
}

func TestBuiltinManagementHeadClassificationCaseInsensitiveAndComplete(t *testing.T) {
	builtinHeads := []string{
		"account-action-candidates",
		"accounts",
		"api-call",
		"api-key-aliases",
		"api-key-usage",
		"api-keys",
		"auth-files",
		"claude-api-key",
		"codex-api-key",
		"codex-inspection",
		"config",
		"config.yaml",
		"cpa-connection",
		"dashboard",
		"debug",
		"error-logs-max-files",
		"force-model-prefix",
		"gemini-api-key",
		"get-auth-status",
		"interactions-api-key",
		"latest-version",
		"logging-to-file",
		"logs",
		"logs-max-total-size-mb",
		"max-retry-credentials",
		"max-retry-interval",
		"meta-api-key",
		"model-definitions",
		"model-prices",
		"monitoring",
		"oauth-callback",
		"oauth-excluded-models",
		"oauth-model-alias",
		"oauth-request-scoped-errors",
		"oauth-session",
		"openai-compatibility",
		"plugin-store",
		"plugins",
		"proxy-url",
		"quota",
		"quota-exceeded",
		"quota-snapshots",
		"reload",
		"request-error-logs",
		"request-log",
		"request-log-by-id",
		"request-retry",
		"reset-quota",
		"routing",
		"usage",
		"usage-queue",
		"usage-statistics-enabled",
		"vertex",
		"vertex-api-key",
		"ws-auth",
		"xai-api-key",
	}

	for _, head := range builtinHeads {
		for _, candidate := range []string{
			"/v0/management/" + head,
			"/v0/management/" + strings.ToUpper(head),
			"/v0/management/" + head + "/nested",
		} {
			if IsCPAPluginManagementPath(candidate) {
				t.Fatalf("IsCPAPluginManagementPath(%q) = true, want false", candidate)
			}
		}
	}

	for _, authURLPath := range []string{
		"/v0/management/codex-auth-url",
		"/v0/management/ANTIGRAVITY-AUTH-URL",
		"/v0/management/gemini-cli-auth-url",
	} {
		if IsCPAPluginManagementPath(authURLPath) {
			t.Fatalf("IsCPAPluginManagementPath(%q) = true, want false", authURLPath)
		}
	}

	for _, pluginPath := range []string{
		"/v0/management/codex-invite/accounts",
		"/v0/management/sample-plugin/custom/action",
		"/v0/management/custom-auth-url/callback",
	} {
		if !IsCPAPluginManagementPath(pluginPath) {
			t.Fatalf("IsCPAPluginManagementPath(%q) = false, want true", pluginPath)
		}
	}
}

func TestAuthFileMutationEnforcesQueryArrayJSONArrayAndStrictValidation(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "auth-file-mutation.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	seedOwnership := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName:        name,
				Provider:        "codex",
				AuthIndex:       "auth-" + name,
				AccountID:       "acct-" + name,
				AccountSnapshot: name + "@example.com",
			}); err != nil {
				t.Fatalf("seed ownership %s: %v", name, err)
			}
		}
	}
	listNames := func() []string {
		t.Helper()
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.FileName)
		}
		return out
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("delete_repeated_empty_and_target_query_name_revokes_and_locks_all", func(t *testing.T) {
		seedOwnership("target.json", "other.json")
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=&name=target.json", nil)
		mutation, err := inspectAuthFileOwnershipMutation(req)
		if err != nil {
			t.Fatalf("inspect mutation: %v", err)
		}
		if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "target.json" || !mutation.lockAll {
			t.Fatalf("mutation = %#v, want fileNames=[target.json] lockAll=true", mutation)
		}
		if keys, all := authFileMutationLockTargets(mutation); !all || len(keys) != 0 {
			t.Fatalf("lock targets = (%v, %v), want global lock", keys, all)
		}

		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		got := listNames()
		if len(got) != 1 || got[0] != "other.json" {
			t.Fatalf("remaining ownership = %v, want [other.json]", got)
		}
	})

	t.Run("delete_json_array_body_revokes_and_locks_all", func(t *testing.T) {
		seedOwnership("target.json", "other.json")
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`["target.json"]`))
		req.Header.Set("Content-Type", "application/json")
		mutation, err := inspectAuthFileOwnershipMutation(req)
		if err != nil {
			t.Fatalf("inspect mutation: %v", err)
		}
		if len(mutation.fileNames) != 1 || mutation.fileNames[0] != "target.json" || !mutation.lockAll {
			t.Fatalf("mutation = %#v, want fileNames=[target.json] lockAll=true", mutation)
		}
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		got := listNames()
		if len(got) != 1 || got[0] != "other.json" {
			t.Fatalf("remaining ownership = %v, want [other.json]", got)
		}
	})

	t.Run("delete_all_variants_clear_all_ownership", func(t *testing.T) {
		for _, rawQuery := range []string{"all=true", "all=1", "all=*"} {
			seedOwnership("target.json", "other.json")
			req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?"+rawQuery, nil)
			mutation, err := inspectAuthFileOwnershipMutation(req)
			if err != nil {
				t.Fatalf("%s: inspect mutation: %v", rawQuery, err)
			}
			if !mutation.clearAll {
				t.Fatalf("%s: mutation = %#v, want clearAll=true", rawQuery, mutation)
			}
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d, want 200", rawQuery, rec.Code)
			}
			if got := listNames(); len(got) != 0 {
				t.Fatalf("%s: remaining ownership = %v, want empty", rawQuery, got)
			}
		}
	})

	t.Run("post_raw_json_query_name_revokes_ownership", func(t *testing.T) {
		seedOwnership("target.json", "other.json")
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=target.json", strings.NewReader(`{"type":"codex"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		got := listNames()
		if len(got) != 1 || got[0] != "other.json" {
			t.Fatalf("remaining ownership = %v, want [other.json]", got)
		}
	})

	t.Run("post_multipart_upload_normalizes_basename_and_revokes_ownership", func(t *testing.T) {
		seedOwnership("target.json", "other.json")
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", "nested/target.json")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := part.Write([]byte(`{"type":"codex"}`)); err != nil {
			t.Fatalf("write form file: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close multipart writer: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
		req.Header.Set("Content-Type", writer.FormDataContentType())
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		got := listNames()
		if len(got) != 1 || got[0] != "other.json" {
			t.Fatalf("remaining ownership = %v, want [other.json]", got)
		}
	})

	t.Run("malformed_bodies_and_queries_return_400_without_upstream_or_state_change", func(t *testing.T) {
		seedOwnership("target.json", "victim.json")
		beforeNames := listNames()
		hitsBefore := upstreamHits.Load()
		identityJSON, err := json.Marshal([]map[string]any{{
			"name":      "target.json",
			"runtimeId": "runtime-1",
			"authIndex": "auth-1",
			"provider":  "codex",
			"accountId": "acct-1",
		}})
		if err != nil {
			t.Fatalf("marshal identities: %v", err)
		}
		encodedIdentities := url.QueryEscape(string(identityJSON))

		invalidRequests := []struct {
			name    string
			method  string
			target  string
			body    string
			headers map[string][]string
		}{
			{
				name:   "delete_malformed_json_object",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `{"name":`,
			},
			{
				name:   "delete_truncated_json_array",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `["target.json"`,
			},
			{
				name:   "delete_trailing_json_after_array",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `["target.json"] {"extra":true}`,
			},
			{
				name:   "delete_trailing_json_after_object",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `{"name":"target.json"} {"extra":true}`,
			},
			{
				name:   "delete_json_null_body",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `null`,
			},
			{
				name:   "status_patch_malformed_json",
				method: http.MethodPatch,
				target: "/v0/management/auth-files/status",
				body:   `{invalid`,
			},
			{
				name:   "status_patch_json_array",
				method: http.MethodPatch,
				target: "/v0/management/auth-files/status",
				body:   `["target.json"]`,
			},
			{
				name:   "delete_invalid_query_encoding",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?name=%ZZ",
			},
			{
				name:   "post_invalid_query_encoding",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=%ZZ",
			},
			{
				name:   "delete_multiple_physical_name_headers",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?name=target.json",
				headers: map[string][]string{
					authFilePhysicalNameHeader: {"target.json", "other.json"},
				},
			},
			{
				name:   "delete_physical_name_header_with_multiple_query_selectors",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?name=target.json&name=other.json",
				headers: map[string][]string{
					authFilePhysicalNameHeader: {"target.json"},
				},
			},
			{
				name:   "delete_physical_name_header_with_non_empty_body",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				body:   `["other.json"]`,
				headers: map[string][]string{
					authFilePhysicalNameHeader: {"target.json"},
				},
			},
			{
				name:   "delete_identities_with_multiple_query_selectors",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?name=target.json&name=other.json",
				headers: map[string][]string{
					authFileDeleteIdentitiesHeader: {encodedIdentities},
				},
			},
			{
				name:   "delete_identities_with_non_empty_body",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?name=target.json",
				body:   `["other.json"]`,
				headers: map[string][]string{
					authFileDeleteIdentitiesHeader: {encodedIdentities},
				},
			},
			{
				name:   "delete_duplicate_all_false_then_1",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?all=false&all=1",
			},
			{
				name:   "delete_duplicate_all_empty_then_true",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?all=&all=true",
			},
			{
				name:   "delete_all_uppercase_true",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?all=TRUE",
			},
			{
				name:   "delete_all_leading_space_true",
				method: http.MethodDelete,
				target: "/v0/management/auth-files?all=%20true",
			},
			{
				name:   "delete_physical_name_header_without_query_selector",
				method: http.MethodDelete,
				target: "/v0/management/auth-files",
				headers: map[string][]string{
					authFilePhysicalNameHeader: {"target.json"},
				},
			},
			{
				name:   "post_raw_duplicate_empty_and_target_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=&name=target.json",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"application/json"},
				},
			},
			{
				name:   "post_raw_unsafe_slash_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=dir/target.json",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"application/json"},
				},
			},
			{
				name:   "post_raw_unsafe_backslash_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=dir%5Ctarget.json",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"application/json"},
				},
			},
			{
				name:   "post_raw_unsafe_dotdot_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=..",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"application/json"},
				},
			},
			{
				name:   "post_mixed_case_multipart_content_type_with_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=victim.json",
				body:   "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"other.json\"\r\n\r\n{}\r\n--x--\r\n",
				headers: map[string][]string{
					"Content-Type": {"Multipart/Form-Data; boundary=x"},
				},
			},
			{
				name:   "post_json_content_type_with_boundary_and_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=victim.json",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"application/json; boundary=x"},
				},
			},
			{
				name:   "post_duplicate_content_type_headers",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=victim.json",
				body:   `{"type":"codex"}`,
				headers: map[string][]string{
					"Content-Type": {"multipart/form-data; boundary=x", "application/json"},
				},
			},
			{
				name:   "post_zero_file_multipart_with_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=victim.json",
				body:   "--x\r\nContent-Disposition: form-data; name=\"note\"\r\n\r\nhello\r\n--x--\r\n",
				headers: map[string][]string{
					"Content-Type": {"multipart/form-data; boundary=x"},
				},
			},
			{
				name:   "post_zero_file_multipart_without_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files",
				body:   "--x\r\nContent-Disposition: form-data; name=\"note\"\r\n\r\nhello\r\n--x--\r\n",
				headers: map[string][]string{
					"Content-Type": {"multipart/form-data; boundary=x"},
				},
			},
			{
				name:   "post_multipart_file_with_ambiguous_query_name",
				method: http.MethodPost,
				target: "/v0/management/auth-files?name=victim.json",
				body:   "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"other.json\"\r\n\r\n{}\r\n--x--\r\n",
				headers: map[string][]string{
					"Content-Type": {"multipart/form-data; boundary=x"},
				},
			},
		}

		for _, tc := range invalidRequests {
			t.Run(tc.name, func(t *testing.T) {
				var bodyReader io.Reader
				if tc.body != "" {
					bodyReader = strings.NewReader(tc.body)
				}
				req := httptest.NewRequest(tc.method, tc.target, bodyReader)
				for k, vals := range tc.headers {
					for _, v := range vals {
						req.Header.Add(k, v)
					}
				}
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, req, writeErr)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400 (body=%q)", rec.Code, rec.Body.String())
				}
			})
		}

		if upstreamHits.Load() != hitsBefore {
			t.Fatalf("upstream hit %d unexpected times on invalid auth-file requests", upstreamHits.Load()-hitsBefore)
		}
		if got := listNames(); strings.Join(got, ",") != strings.Join(beforeNames, ",") {
			t.Fatalf("ownership changed after invalid requests: got=%v want=%v", got, beforeNames)
		}
	})
}

func TestUnverifiedPhysicalNameDeleteVerifiesAgainstCPAInventoryAndTakesGlobalLock(t *testing.T) {
	var deleteHits atomic.Int64
	var mu sync.Mutex
	var lastDeleteHeaders http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         "victim.json",
					"name":       "victim.json",
					"auth_index": "auth-victim",
					"provider":   "codex",
					"account_id": "acct-victim",
				},
				{
					"id":         "runtime-1",
					"name":       "shared.json",
					"auth_index": "auth-shared",
					"provider":   "codex",
					"account_id": "acct-shared",
				},
				{
					"id":         "other.json",
					"name":       "other.json",
					"auth_index": "auth-other",
					"provider":   "codex",
					"account_id": "acct-other",
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v0/management/auth-files":
			deleteHits.Add(1)
			mu.Lock()
			lastDeleteHeaders = r.Header.Clone()
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "physical-name-delete.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	seedOwnership := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName:        name,
				Provider:        "codex",
				AuthIndex:       "auth-" + name,
				AccountID:       "acct-" + name,
				AccountSnapshot: name + "@example.com",
			}); err != nil {
				t.Fatalf("seed ownership %s: %v", name, err)
			}
		}
	}
	listNames := func() []string {
		t.Helper()
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.FileName)
		}
		return out
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("mismatch_physical_name_header_fails_closed_with_409_and_global_lock", func(t *testing.T) {
		seedOwnership("victim.json", "decoy.json")
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=victim.json", nil)
		req.Header.Set(authFilePhysicalNameHeader, "decoy.json")

		mutation, err := inspectAuthFileOwnershipMutation(req)
		if err != nil {
			t.Fatalf("inspect mutation: %v", err)
		}
		if !mutation.lockAll {
			t.Fatalf("mutation.lockAll = false, want true for unverified physical name header")
		}
		if keys, all := authFileMutationLockTargets(mutation); !all || len(keys) != 0 {
			t.Fatalf("lock targets = (%v, %v), want global lock", keys, all)
		}

		hitsBefore := deleteHits.Load()
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409 (body=%q)", rec.Code, rec.Body.String())
		}
		if deleteHits.Load() != hitsBefore {
			t.Fatalf("unexpected upstream DELETE count = %d, want 0", deleteHits.Load()-hitsBefore)
		}
		got := listNames()
		hasVictim := false
		for _, name := range got {
			if name == "victim.json" {
				hasVictim = true
			}
		}
		if !hasVictim {
			t.Fatalf("victim.json ownership was not preserved: remaining=%v", got)
		}
	})

	t.Run("matching_unverified_physical_name_for_runtime_selector_revokes_ownership", func(t *testing.T) {
		seedOwnership("shared.json", "other.json")
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=runtime-1", nil)
		req.Header.Set(authFilePhysicalNameHeader, "shared.json")

		mutation, err := inspectAuthFileOwnershipMutation(req)
		if err != nil {
			t.Fatalf("inspect mutation: %v", err)
		}
		if !mutation.lockAll || len(mutation.fileNames) != 1 || mutation.fileNames[0] != "shared.json" {
			t.Fatalf("mutation = %#v, want lockAll=true fileNames=[shared.json]", mutation)
		}

		hitsBefore := deleteHits.Load()
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if deleteHits.Load() != hitsBefore+1 {
			t.Fatalf("upstream DELETE count = %d, want 1", deleteHits.Load()-hitsBefore)
		}
		mu.Lock()
		forwardedHeader := lastDeleteHeaders.Get(authFilePhysicalNameHeader)
		mu.Unlock()
		if forwardedHeader != "" {
			t.Fatalf("upstream unexpectedly received %s=%q", authFilePhysicalNameHeader, forwardedHeader)
		}
		for _, name := range listNames() {
			if name == "shared.json" {
				t.Fatalf("shared.json ownership was not revoked: remaining=%v", listNames())
			}
		}
	})

	t.Run("matching_unverified_physical_name_for_source_selector_revokes_ownership", func(t *testing.T) {
		seedOwnership("shared.json", "other.json")
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=shared.json", nil)
		req.Header.Set(authFilePhysicalNameHeader, "shared.json")

		hitsBefore := deleteHits.Load()
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if deleteHits.Load() != hitsBefore+1 {
			t.Fatalf("upstream DELETE count = %d, want 1", deleteHits.Load()-hitsBefore)
		}
		for _, name := range listNames() {
			if name == "shared.json" {
				t.Fatalf("shared.json ownership was not revoked: remaining=%v", listNames())
			}
		}
	})

	t.Run("missing_unverified_physical_name_fails_closed_with_404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=missing.json", nil)
		req.Header.Set(authFilePhysicalNameHeader, "missing.json")

		hitsBefore := deleteHits.Load()
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%q)", rec.Code, rec.Body.String())
		}
		if deleteHits.Load() != hitsBefore {
			t.Fatalf("unexpected upstream DELETE count = %d, want 0", deleteHits.Load()-hitsBefore)
		}
	})
}

func TestProxySanitizesHopByHopAndSensitiveUpstreamHeaders(t *testing.T) {
	const savedMgmtKey = "synth-saved-mgmt-key"
	var mu sync.Mutex
	var lastHeaders http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastHeaders = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "proxy-headers.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("plugin_management_preserves_managed_headers_and_strips_sensitive_caller_headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		req.Header.Set("Connection", "Authorization, X-Codex-Invite-Origin, X-Hop-Secret")
		req.Header.Set("Proxy-Connection", "keep-alive")
		req.Header.Set("X-Hop-Secret", "remove-me")
		req.Header.Set("X-Codex-Invite-Origin", "http://manager.local:18317")
		req.Header.Set("X-Management-Key", "caller-supplied-key")
		req.Header.Set("Cookie", "session=browser-cookie")
		req.Header.Set("Cookie2", "legacy=1")
		rec := httptest.NewRecorder()

		svc.ProxyPluginManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		if auth := got.Get("Authorization"); auth != "Bearer "+savedMgmtKey {
			t.Fatalf("upstream Authorization = %q, want %q", auth, "Bearer "+savedMgmtKey)
		}
		if origin := got.Get(codexInviteOriginHeader); origin != upstream.URL {
			t.Fatalf("upstream %s = %q, want %q", codexInviteOriginHeader, origin, upstream.URL)
		}
		for _, forbidden := range []string{"X-Management-Key", "Cookie", "Cookie2", "X-Hop-Secret", "Proxy-Connection", "Connection"} {
			if val := got.Get(forbidden); val != "" {
				t.Fatalf("upstream unexpectedly received %s=%q", forbidden, val)
			}
		}
	})

	t.Run("management_mutation_preserves_authorization_and_accept_encoding_identity", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=target.json", nil)
		req.Header.Set("Connection", "Authorization, Accept-Encoding")
		req.Header.Set("X-Management-Key", "caller-supplied-key")
		req.Header.Set("Cookie", "session=browser-cookie")
		rec := httptest.NewRecorder()

		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		if auth := got.Get("Authorization"); auth != "Bearer "+savedMgmtKey {
			t.Fatalf("upstream Authorization = %q, want %q", auth, "Bearer "+savedMgmtKey)
		}
		if enc := got.Get("Accept-Encoding"); enc != "identity" {
			t.Fatalf("upstream Accept-Encoding = %q, want identity", enc)
		}
		if val := got.Get("X-Management-Key"); val != "" {
			t.Fatalf("upstream unexpectedly received X-Management-Key=%q", val)
		}
		if val := got.Get("Cookie"); val != "" {
			t.Fatalf("upstream unexpectedly received Cookie=%q", val)
		}
	})

	t.Run("plugin_management_caller_auth_preserves_caller_key_and_rewrites_origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		req.Header.Set("Connection", "X-Codex-Invite-Origin, X-Hop-Secret")
		req.Header.Set("X-Hop-Secret", "remove-me")
		req.Header.Set("X-Codex-Invite-Origin", "http://manager.local:18317")
		req.Header.Set("X-Management-Key", "caller-plugin-key")
		req.Header.Set("Cookie", "session=browser-cookie")
		rec := httptest.NewRecorder()

		svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		if origin := got.Get(codexInviteOriginHeader); origin != upstream.URL {
			t.Fatalf("upstream %s = %q, want %q", codexInviteOriginHeader, origin, upstream.URL)
		}
		if key := got.Get("X-Management-Key"); key != "caller-plugin-key" {
			t.Fatalf("upstream X-Management-Key = %q, want caller-plugin-key", key)
		}
		for _, forbidden := range []string{"Cookie", "X-Hop-Secret", "Connection"} {
			if val := got.Get(forbidden); val != "" {
				t.Fatalf("upstream unexpectedly received %s=%q", forbidden, val)
			}
		}
	})

	t.Run("model_list_preserves_caller_authorization_and_strips_cookies_and_hop_headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer sk-caller-models")
		req.Header.Set("Connection", "X-Hop-Extra")
		req.Header.Set("X-Hop-Extra", "drop")
		req.Header.Set("Proxy-Connection", "keep-alive")
		req.Header.Set("Cookie", "session=browser-cookie")
		rec := httptest.NewRecorder()

		svc.ProxyModelList(rec, req, writeErr, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		if auth := got.Get("Authorization"); auth != "Bearer sk-caller-models" {
			t.Fatalf("upstream Authorization = %q, want caller bearer token", auth)
		}
		for _, forbidden := range []string{"Cookie", "X-Hop-Extra", "Proxy-Connection", "Connection"} {
			if val := got.Get(forbidden); val != "" {
				t.Fatalf("upstream unexpectedly received %s=%q", forbidden, val)
			}
		}
	})

	t.Run("sanitize_helper_strips_upgrade_hop_by_hop_and_forwarding_headers", func(t *testing.T) {
		h := http.Header{}
		h.Add("Connection", "Upgrade, Authorization")
		h.Set("Upgrade", "websocket")
		h.Set("Keep-Alive", "timeout=5")
		h.Set("Te", "trailers")
		h.Set("Trailer", "X-Checksum")
		h.Set("Transfer-Encoding", "chunked")
		h.Set("Expect", "100-continue")
		h.Set("Authorization", "Bearer old")
		h.Set("Cookie", "a=1")
		h.Set("Cookie2", "b=2")
		h.Set("Forwarded", "for=192.0.2.1")
		h.Set("X-Real-IP", "192.0.2.1")
		h.Set("X-Url-Scheme", "https")
		h.Set("Front-End-Https", "on")
		h.Set("X-Forwarded-For", "192.0.2.1")
		h.Set("X-Forwarded-Proto", "https")
		h["x-forwarded-host"] = []string{"spoofed.example"}
		h.Set("X-Management-Key", "old-key")

		sanitizeUpstreamProxyHeaders(h, true)

		for _, removed := range []string{
			"Connection",
			"Upgrade",
			"Keep-Alive",
			"Te",
			"Trailer",
			"Transfer-Encoding",
			"Expect",
			"Authorization",
			"Cookie",
			"Cookie2",
			"Forwarded",
			"X-Real-IP",
			"X-Url-Scheme",
			"Front-End-Https",
			"X-Forwarded-For",
			"X-Forwarded-Proto",
			"X-Forwarded-Host",
			"X-Management-Key",
		} {
			if got := h.Get(removed); got != "" {
				t.Fatalf("%s = %q, want empty", removed, got)
			}
		}
		xff, ok := h["X-Forwarded-For"]
		if !ok || xff != nil {
			t.Fatalf("X-Forwarded-For map entry = (%#v, %v), want (nil, true)", xff, ok)
		}
	})

	t.Run("plugin_management_preserves_multivalue_codex_invite_origin_across_connection_sanitization", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		req.Header.Add(codexInviteOriginHeader, "")
		req.Header.Add(codexInviteOriginHeader, "https://untrusted.example")
		req.Header.Set("Connection", codexInviteOriginHeader)
		rec := httptest.NewRecorder()

		svc.ProxyPluginManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		vals := got.Values(codexInviteOriginHeader)
		if len(vals) != 1 || vals[0] != upstream.URL {
			t.Fatalf("upstream %s = %#v, want [%q]", codexInviteOriginHeader, vals, upstream.URL)
		}
		if conn := got.Get("Connection"); conn != "" {
			t.Fatalf("upstream unexpectedly received Connection=%q", conn)
		}
	})

	t.Run("plugin_management_rewrites_multivalue_codex_invite_origin_without_connection_header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		req.Header.Add(codexInviteOriginHeader, "")
		req.Header.Add(codexInviteOriginHeader, "https://untrusted.example")
		rec := httptest.NewRecorder()

		svc.ProxyPluginManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}

		mu.Lock()
		got := lastHeaders.Clone()
		mu.Unlock()
		vals := got.Values(codexInviteOriginHeader)
		if len(vals) != 1 || vals[0] != upstream.URL {
			t.Fatalf("upstream %s = %#v, want [%q]", codexInviteOriginHeader, vals, upstream.URL)
		}
	})
}

func TestTrailingSlashFencedManagementPathsFailClosedWhileAllowedRoutesStayCanonical(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "trailing-slash.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	fencedPaths := []string{
		"/v0/management/api-keys/",
		"/v0/management/auth-files/",
		"/v0/management/auth-files/status/",
		"/v0/management/auth-files/fields/",
		"/v0/management/auth-files/download/",
		"/v0/management/auth-files/models/",
		"/v0/management/auth-files/refresh/",
	}
	for _, p := range fencedPaths {
		t.Run("fenced/"+p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			if IsCanonicalProxyRequest(req) {
				t.Fatalf("IsCanonicalProxyRequest(%q) = true, want false", p)
			}
			if !IsNonCanonicalProxyNamespaceRequest(req) {
				t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = false, want true", p)
			}
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
		})
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("upstream hit %d times on fenced trailing-slash paths", upstreamHits.Load())
	}

	allowedTrailingSlashPaths := []string{
		"/v0/management/api-call/",
		"/v1/models/",
		"/models/",
		"/v0/management/cpa-connection/validate/",
	}
	for _, p := range allowedTrailingSlashPaths {
		t.Run("allowed/"+p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			if !IsCanonicalProxyRequest(req) {
				t.Fatalf("IsCanonicalProxyRequest(%q) = false, want true", p)
			}
			if IsNonCanonicalProxyNamespaceRequest(req) {
				t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = true, want false", p)
			}
		})
	}
}

func TestRawUploadAuthFileRequiresJSONSuffixAndMultipartSkipsNamelessParts(t *testing.T) {
	rawReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared", strings.NewReader(`{"type":"codex"}`))
	rawReq.Header.Set("Content-Type", "application/json")
	if _, err := inspectAuthFileOwnershipMutation(rawReq); err == nil || !strings.Contains(err.Error(), ".json") {
		t.Fatalf("inspect raw upload without .json suffix err = %v, want .json suffix error", err)
	}

	rawUpperReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=SHARED.JSON", strings.NewReader(`{"type":"codex"}`))
	rawUpperReq.Header.Set("Content-Type", "application/json")
	rawUpperMut, err := inspectAuthFileOwnershipMutation(rawUpperReq)
	if err != nil {
		t.Fatalf("inspect raw upload with .JSON suffix: %v", err)
	}
	if len(rawUpperMut.fileNames) != 1 || rawUpperMut.fileNames[0] != "SHARED.JSON" {
		t.Fatalf("raw .JSON upload fileNames = %#v, want [\"SHARED.JSON\"]", rawUpperMut.fileNames)
	}

	body := strings.Join([]string{
		"--b",
		`Content-Disposition: form-data; name="file"; filename="real.json"`,
		"Content-Type: application/json",
		"",
		`{"type":"codex"}`,
		"--b",
		`Content-Disposition: attachment; filename="nameless.json"`,
		"Content-Type: application/json",
		"",
		`{"type":"codex"}`,
		"--b--",
		"",
	}, "\r\n")
	mpReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", strings.NewReader(body))
	mpReq.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	mpMut, err := inspectAuthFileOwnershipMutation(mpReq)
	if err != nil {
		t.Fatalf("inspect multipart upload: %v", err)
	}
	if len(mpMut.fileNames) != 1 || mpMut.fileNames[0] != "real.json" {
		t.Fatalf("multipart fileNames = %#v, want [\"real.json\"]", mpMut.fileNames)
	}
}

func startRawTCPUpstream(t *testing.T, handler func(conn net.Conn, req *http.Request)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen raw tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				br := bufio.NewReader(c)
				req, readErr := http.ReadRequest(br)
				if readErr != nil {
					return
				}
				handler(c, req)
			}(conn)
		}
	}()
	return "http://" + ln.Addr().String()
}

func TestProxyRejects101SwitchingProtocolsWithoutHijacking(t *testing.T) {
	var seenUpgrade atomic.Int64
	var seenConnUpgrade atomic.Int64
	upstreamURL := startRawTCPUpstream(t, func(conn net.Conn, req *http.Request) {
		if req.Header.Get("Upgrade") != "" {
			seenUpgrade.Add(1)
		}
		if strings.Contains(strings.ToLower(req.Header.Get("Connection")), "upgrade") {
			seenConnUpgrade.Add(1)
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nraw-stream")
	})

	st, err := store.Open(filepath.Join(t.TempDir(), "proxy-101.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstreamURL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
		FileName:        "shared.json",
		Provider:        "codex",
		AuthIndex:       "auth-1",
		AccountID:       "acct-1",
		AccountSnapshot: "owner@example.com",
	}); err != nil {
		t.Fatalf("seed ownership: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("wrapper_does_not_expose_hijack_or_unwrap", func(t *testing.T) {
		wrapped := newNoInformationalResponseWriter(httptest.NewRecorder())
		if _, ok := any(wrapped).(http.Hijacker); ok {
			t.Fatal("noInformationalResponseWriter unexpectedly implements http.Hijacker")
		}
		if _, _, err := http.NewResponseController(wrapped).Hijack(); err == nil {
			t.Fatal("ResponseController.Hijack() succeeded, want error")
		}
	})

	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			svc.ProxyModelList(w, r, writeErr, methodNotAllowed)
			return
		}
		svc.ProxyManagement(w, r, writeErr)
	}))
	t.Cleanup(frontend.Close)

	t.Run("upgrade_request_headers_stripped_and_101_rejected_with_502", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, frontend.URL+"/v0/management/config", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do upgrade request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", resp.StatusCode)
		}
		if seenUpgrade.Load() != 0 || seenConnUpgrade.Load() != 0 {
			t.Fatalf("upstream observed Upgrade=%d ConnectionUpgrade=%d, want 0", seenUpgrade.Load(), seenConnUpgrade.Load())
		}
	})

	t.Run("unsolicited_101_on_auth_file_mutation_returns_502_and_restores_ownership", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodDelete, frontend.URL+"/v0/management/auth-files?name=shared.json", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do delete request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", resp.StatusCode)
		}
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		if len(items) != 1 || items[0].FileName != "shared.json" {
			t.Fatalf("ownership after 101 rejection = %#v, want shared.json restored", items)
		}
	})

	t.Run("unsolicited_101_on_model_list_returns_502", func(t *testing.T) {
		resp, err := http.Get(frontend.URL + "/v1/models")
		if err != nil {
			t.Fatalf("get models: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", resp.StatusCode)
		}
	})
}

func TestProxyDrops1xxInformationalResponsesPreservingOuterHeaders(t *testing.T) {
	upstreamURL := startRawTCPUpstream(t, func(conn net.Conn, _ *http.Request) {
		_, _ = io.WriteString(conn,
			"HTTP/1.1 103 Early Hints\r\n"+
				"Link: </hint.js>; rel=preload\r\n"+
				"X-Early-Hint: drop-me\r\n"+
				"X-Robots-Tag: index, follow\r\n"+
				"Vary: User-Agent\r\n"+
				"\r\n"+
				"HTTP/1.1 102 Processing\r\n"+
				"X-Processing: drop-me\r\n"+
				"\r\n"+
				"HTTP/1.1 200 OK\r\n"+
				"Content-Type: application/json\r\n"+
				"X-Robots-Tag: index, follow\r\n"+
				"Vary: Accept-Encoding\r\n"+
				"Content-Length: 11\r\n"+
				"\r\n"+
				`{"ok":true}`,
		)
	})

	st, err := store.Open(filepath.Join(t.TempDir(), "proxy-103.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstreamURL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	frontend := httptest.NewServer(middleware.NoIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "https://manager.local")
		w.Header().Add("Vary", "Origin")
		if r.URL.Path == "/v1/models" {
			svc.ProxyModelList(w, r, writeErr, methodNotAllowed)
			return
		}
		svc.ProxyManagement(w, r, writeErr)
	})))
	t.Cleanup(frontend.Close)

	for _, targetPath := range []string{"/v0/management/config", "/v1/models"} {
		t.Run(targetPath, func(t *testing.T) {
			var client1xxCount atomic.Int64
			trace := &httptrace.ClientTrace{
				Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
					client1xxCount.Add(1)
					return nil
				},
			}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), http.MethodGet, frontend.URL+targetPath, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
				t.Fatalf("response = (%d, %q), want (200, {\"ok\":true})", resp.StatusCode, string(body))
			}
			if client1xxCount.Load() != 0 {
				t.Fatalf("client observed %d informational 1xx responses, want 0", client1xxCount.Load())
			}
			for _, leaked := range []string{"Link", "X-Early-Hint", "X-Processing"} {
				if val := resp.Header.Get(leaked); val != "" {
					t.Fatalf("informational header %s leaked: %q", leaked, val)
				}
			}
			if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://manager.local" {
				t.Fatalf("outer Access-Control-Allow-Origin = %q, want https://manager.local", got)
			}
			if got := resp.Header.Values(middleware.RobotsTagHeader); len(got) != 1 || got[0] != middleware.NoIndexRobotsTag {
				t.Fatalf("X-Robots-Tag = %#v, want [%q]", got, middleware.NoIndexRobotsTag)
			}
			varyJoined := strings.Join(resp.Header.Values("Vary"), ",")
			if !strings.Contains(varyJoined, "Origin") || !strings.Contains(varyJoined, "Accept-Encoding") || strings.Contains(varyJoined, "User-Agent") {
				t.Fatalf("Vary = %#v, want Origin + Accept-Encoding without User-Agent", resp.Header.Values("Vary"))
			}
		})
	}
}

func TestProxyStripsTrailersRefererForwardingAndUpstreamCORSHeaders(t *testing.T) {
	var mu sync.Mutex
	var lastReqHeaders http.Header
	var lastReqTrailers http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		lastReqHeaders = r.Header.Clone()
		lastReqTrailers = r.Trailer.Clone()
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Trailer", "X-Upstream-Trailer")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Allow-Methods", "*")
		w.Header().Set("Access-Control-Expose-Headers", "X-Secret")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		w.Header().Set("X-Upstream-Trailer", "should-not-forward")
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "proxy-headers-hardening.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models":
			svc.ProxyModelList(w, r, writeErr, methodNotAllowed)
		case strings.HasPrefix(r.URL.Path, "/v0/resource/plugins/"):
			svc.ProxyPluginResourceWithCallerAuth(w, r, writeErr)
		case strings.HasPrefix(r.URL.Path, "/v0/management/codex-invite/"):
			svc.ProxyPluginManagement(w, r, writeErr)
		default:
			svc.ProxyManagement(w, r, writeErr)
		}
	}))
	t.Cleanup(frontend.Close)

	cases := []struct {
		name        string
		path        string
		expectNoRef bool
	}{
		{name: "plugin_management", path: "/v0/management/codex-invite/accounts", expectNoRef: true},
		{name: "plugin_resource", path: "/v0/resource/plugins/codex-invite/app.js", expectNoRef: true},
		{name: "management", path: "/v0/management/config", expectNoRef: false},
		{name: "model_list", path: "/v1/models", expectNoRef: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, frontend.URL+tc.path, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Referer", "https://manager.local/secret?token=abc")
			req.Header.Set("Forwarded", "for=198.51.100.10")
			req.Header.Set("X-Real-IP", "198.51.100.10")
			req.Header.Set("X-Url-Scheme", "https")
			req.Header.Set("Front-End-Https", "on")
			req.Header.Set("X-Forwarded-For", "198.51.100.10")
			req.Header.Set("X-Forwarded-Host", "untrusted.example")
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("Te", "trailers")

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer resp.Body.Close()
			_, _ = io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			mu.Lock()
			gotReqHeaders := lastReqHeaders.Clone()
			gotReqTrailers := lastReqTrailers.Clone()
			mu.Unlock()

			for _, stripped := range []string{
				"Forwarded",
				"X-Real-IP",
				"X-Url-Scheme",
				"Front-End-Https",
				"X-Forwarded-For",
				"X-Forwarded-Host",
				"X-Forwarded-Proto",
				"Te",
				"Trailer",
			} {
				if vals := gotReqHeaders.Values(stripped); len(vals) > 0 {
					t.Fatalf("upstream received %s=%#v, want omitted", stripped, vals)
				}
			}
			if tc.expectNoRef {
				if ref := gotReqHeaders.Get("Referer"); ref != "" {
					t.Fatalf("upstream received Referer=%q on plugin route, want stripped", ref)
				}
			}
			if len(gotReqTrailers) > 0 {
				t.Fatalf("upstream received trailers %#v, want none", gotReqTrailers)
			}

			for _, corsHeader := range []string{
				"Access-Control-Allow-Origin",
				"Access-Control-Allow-Credentials",
				"Access-Control-Allow-Headers",
				"Access-Control-Allow-Methods",
				"Access-Control-Expose-Headers",
				"Access-Control-Max-Age",
				"Trailer",
				"X-Upstream-Trailer",
			} {
				if val := resp.Header.Get(corsHeader); val != "" {
					t.Fatalf("downstream received %s=%q, want stripped", corsHeader, val)
				}
			}
			if len(resp.Trailer) > 0 {
				t.Fatalf("downstream received response trailers %#v, want empty", resp.Trailer)
			}
		})
	}
}

func TestProxyPluginManagementCallerAuthRejectsEmptyAndThrottlesFailures(t *testing.T) {
	const savedMgmtKey = "synth-saved-mgmt-key"
	const validPluginKey = "synth-valid-plugin-key"
	var upstreamHits atomic.Int64

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		auth := r.Header.Get("Authorization")
		if auth == "Bearer "+savedMgmtKey || auth == "Bearer "+validPluginKey || r.Header.Get("X-Management-Key") == validPluginKey {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "caller-auth-guard.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	nowMu := sync.Mutex{}
	currentNow := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	svc.callerAuthGuard.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("missing_or_empty_credentials_also_capped_at_three_upstream_failures", func(t *testing.T) {
		hitsBefore := upstreamHits.Load()
		var got401, got429 int
		for _, tc := range []struct {
			name    string
			headers map[string]string
		}{
			{name: "no_headers"},
			{name: "blank_bearer", headers: map[string]string{"Authorization": "Bearer   "}},
			{name: "bare_bearer", headers: map[string]string{"Authorization": "Bearer"}},
			{name: "connection_stripped_auth", headers: map[string]string{"Authorization": "Bearer wrong", "Connection": "Authorization"}},
			{name: "fifth_anonymous_probe"},
		} {
			req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
			switch rec.Code {
			case http.StatusUnauthorized:
				got401++
			case http.StatusTooManyRequests:
				got429++
			default:
				t.Fatalf("%s: unexpected status = %d (body=%q)", tc.name, rec.Code, rec.Body.String())
			}
		}
		if got401 != 3 || got429 != 2 {
			t.Fatalf("empty-credential status counts = (401=%d, 429=%d), want (3, 2)", got401, got429)
		}
		if delta := upstreamHits.Load() - hitsBefore; delta != 3 {
			t.Fatalf("empty caller credentials reached upstream %d times, want 3 (< 5 ban threshold)", delta)
		}
		svc.callerAuthGuard.reset()
	})

	t.Run("ten_invalid_caller_auth_requests_capped_at_three_upstream_failures", func(t *testing.T) {
		hitsBefore := upstreamHits.Load()
		var wg sync.WaitGroup
		var got401 atomic.Int64
		var got429 atomic.Int64
		for i := range 10 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
				req.Header.Set("Authorization", "Bearer invalid-key-"+strings.Repeat("x", idx+1))
				rec := httptest.NewRecorder()
				svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
				switch rec.Code {
				case http.StatusUnauthorized:
					got401.Add(1)
				case http.StatusTooManyRequests:
					got429.Add(1)
				default:
					t.Errorf("request %d unexpected status = %d (body=%q)", idx, rec.Code, rec.Body.String())
				}
			}(i)
		}
		wg.Wait()
		if got401.Load() != 3 || got429.Load() != 7 {
			t.Fatalf("status counts = (401=%d, 429=%d), want (3, 7)", got401.Load(), got429.Load())
		}
		if delta := upstreamHits.Load() - hitsBefore; delta != 3 {
			t.Fatalf("upstream received %d failed auth attempts, want 3 (strictly below CPA 5-failure ban)", delta)
		}
	})

	t.Run("saved_key_skips_throttle_and_admin_2xx_resets_counter", func(t *testing.T) {
		reqSaved := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		reqSaved.Header.Set("Authorization", "Bearer "+savedMgmtKey)
		recSaved := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(recSaved, reqSaved, writeErr)
		if recSaved.Code != http.StatusOK {
			t.Fatalf("caller matching saved management key status = %d, want 200", recSaved.Code)
		}

		// Still throttled for distinct caller key until admin 2xx or window expiry.
		reqStillBlocked := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		reqStillBlocked.Header.Set("Authorization", "Bearer "+validPluginKey)
		recStillBlocked := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(recStillBlocked, reqStillBlocked, writeErr)
		if recStillBlocked.Code != http.StatusTooManyRequests {
			t.Fatalf("distinct caller key before reset status = %d, want 429", recStillBlocked.Code)
		}

		// Successful ProxyManagement (useSavedManagementKey=true) resets failure counter.
		reqAdmin := httptest.NewRequest(http.MethodGet, "/v0/management/config", nil)
		recAdmin := httptest.NewRecorder()
		svc.ProxyManagement(recAdmin, reqAdmin, writeErr)
		if recAdmin.Code != http.StatusOK {
			t.Fatalf("admin ProxyManagement status = %d, want 200", recAdmin.Code)
		}

		reqValidPlugin := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		reqValidPlugin.Header.Set("X-Management-Key", validPluginKey)
		recValidPlugin := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(recValidPlugin, reqValidPlugin, writeErr)
		if recValidPlugin.Code != http.StatusOK {
			t.Fatalf("distinct valid plugin key after reset status = %d, want 200", recValidPlugin.Code)
		}
	})

	t.Run("plugin_resource_2xx_and_31m_do_not_reset_while_3h16m_clears_throttle", func(t *testing.T) {
		for range 3 {
			req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
			req.Header.Set("Authorization", "Bearer wrong-key")
			rec := httptest.NewRecorder()
			svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 before throttle saturation, got %d", rec.Code)
			}
		}

		// Plugin resource 200 OK never runs CPA management auth reset(), so it must not reset local guard.
		resReq := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/codex-invite/app.js", nil)
		resRec := httptest.NewRecorder()
		svc.ProxyPluginResource(resRec, resReq, writeErr)
		if resRec.Code != http.StatusOK {
			t.Fatalf("plugin resource status = %d, want 200", resRec.Code)
		}

		// 31 minutes is shorter than CPA's 2h-3h unbanned attempt retention, so throttle must remain active.
		nowMu.Lock()
		currentNow = currentNow.Add(31 * time.Minute)
		nowMu.Unlock()

		reqStillThrottled := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		reqStillThrottled.Header.Set("Authorization", "Bearer wrong-key")
		recStillThrottled := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(recStillThrottled, reqStillThrottled, writeErr)
		if recStillThrottled.Code != http.StatusTooManyRequests {
			t.Fatalf("status after plugin resource 200 + 31m = %d, want 429", recStillThrottled.Code)
		}

		nowMu.Lock()
		currentNow = currentNow.Add(3 * time.Hour)
		nowMu.Unlock()

		reqAfterExpiry := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/accounts", nil)
		reqAfterExpiry.Header.Set("Authorization", "Bearer "+validPluginKey)
		recAfterExpiry := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(recAfterExpiry, reqAfterExpiry, writeErr)
		if recAfterExpiry.Code != http.StatusOK {
			t.Fatalf("status after 3h16m window expiry = %d, want 200", recAfterExpiry.Code)
		}
	})
}

func TestAuthFileFieldsMutationEnforcesBodyBoundsStrictNameAndDisabledOwnership(t *testing.T) {
	var patchHits atomic.Int64
	var failNextPatch atomic.Bool
	var mu sync.Mutex
	var lastPatchBody map[string]any

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":         "runtime-1",
					"name":       "shared.json",
					"auth_index": "auth-1",
					"provider":   "codex",
					"account_id": "acct-1",
					"account":    "alice@example.com",
				},
				{
					"id":         "runtime-2",
					"name":       "other.json",
					"auth_index": "auth-2",
					"provider":   "codex",
					"account_id": "acct-2",
					"account":    "bob@example.com",
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v0/management/auth-files/fields":
			patchHits.Add(1)
			var decoded map[string]any
			_ = json.NewDecoder(r.Body).Decode(&decoded)
			mu.Lock()
			lastPatchBody = decoded
			mu.Unlock()
			if failNextPatch.Swap(false) {
				http.Error(w, `{"error":"upstream failure"}`, http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "fields-hardening.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	seedOwnership := func() {
		t.Helper()
		for _, row := range []store.CodexInspectionDisableOwnership{
			{FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "acct-1", AccountSnapshot: "alice@example.com"},
			{FileName: "other.json", Provider: "codex", AuthIndex: "auth-2", AccountID: "acct-2", AccountSnapshot: "bob@example.com"},
		} {
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, row); err != nil {
				t.Fatalf("seed ownership: %v", err)
			}
		}
	}
	hasSharedOwnership := func() bool {
		t.Helper()
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		for _, item := range items {
			if item.FileName == "shared.json" {
				return true
			}
		}
		return false
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	verifiedIdentityHeader, err := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "acct-1",
	}})
	if err != nil {
		t.Fatalf("marshal identity: %v", err)
	}

	t.Run("legacy_fields_disabled_false_revokes_ownership_and_rolls_back_on_error", func(t *testing.T) {
		seedOwnership()
		failNextPatch.Store(true)
		reqFail := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(`{"name":"shared.json","disabled":false}`))
		recFail := httptest.NewRecorder()
		svc.ProxyManagement(recFail, reqFail, writeErr)
		if recFail.Code != http.StatusInternalServerError {
			t.Fatalf("failed patch status = %d, want 500", recFail.Code)
		}
		if !hasSharedOwnership() {
			t.Fatal("ownership was not restored on failed legacy fields patch")
		}

		reqOK := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(`{"name":"shared.json","disabled":false}`))
		recOK := httptest.NewRecorder()
		svc.ProxyManagement(recOK, reqOK, writeErr)
		if recOK.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", recOK.Code, recOK.Body.String())
		}
		if hasSharedOwnership() {
			t.Fatal("shared.json ownership was not revoked by legacy fields disabled=false")
		}
		mu.Lock()
		forwardedName := lastPatchBody["name"]
		mu.Unlock()
		if forwardedName != "runtime-1" {
			t.Fatalf("forwarded fields name = %v, want runtime-1", forwardedName)
		}
	})

	t.Run("verified_fields_disabled_false_revokes_ownership_while_priority_only_preserves_it", func(t *testing.T) {
		seedOwnership()
		reqMeta := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(`{"name":"shared.json","priority":10}`))
		reqMeta.Header.Set(authFileMutationIdentityHeader, url.QueryEscape(string(verifiedIdentityHeader)))
		recMeta := httptest.NewRecorder()
		svc.ProxyManagement(recMeta, reqMeta, writeErr)
		if recMeta.Code != http.StatusOK {
			t.Fatalf("metadata-only status = %d, want 200", recMeta.Code)
		}
		if !hasSharedOwnership() {
			t.Fatal("metadata-only fields patch unexpectedly revoked ownership")
		}

		reqDis := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(`{"name":"shared.json","DISABLED":"false"}`))
		reqDis.Header.Set(authFileMutationIdentityHeader, url.QueryEscape(string(verifiedIdentityHeader)))
		recDis := httptest.NewRecorder()
		svc.ProxyManagement(recDis, reqDis, writeErr)
		if recDis.Code != http.StatusOK {
			t.Fatalf("verified disabled fields status = %d, want 200", recDis.Code)
		}
		if hasSharedOwnership() {
			t.Fatal("verified fields disabled patch did not revoke ownership")
		}
	})

	t.Run("oversized_legacy_fields_rejected_413_and_ambiguous_name_keys_rejected_400", func(t *testing.T) {
		hitsBefore := patchHits.Load()
		const prefix = `{"name":"shared.json","note":"`
		const suffix = `"}`
		exactLimitBody := prefix + strings.Repeat("x", int(maxAuthFileFieldsRequestBytes)-len(prefix)-len(suffix)) + suffix
		if int64(len(exactLimitBody)) != maxAuthFileFieldsRequestBytes {
			t.Fatalf("exactLimitBody len = %d, want %d", len(exactLimitBody), maxAuthFileFieldsRequestBytes)
		}
		oversized := prefix + strings.Repeat("x", int(maxAuthFileFieldsRequestBytes)+1-len(prefix)-len(suffix)) + suffix
		if int64(len(oversized)) != maxAuthFileFieldsRequestBytes+1 {
			t.Fatalf("oversized len = %d, want %d", len(oversized), maxAuthFileFieldsRequestBytes+1)
		}
		reqLarge := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(oversized))
		recLarge := httptest.NewRecorder()
		svc.ProxyManagement(recLarge, reqLarge, writeErr)
		if recLarge.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized legacy fields status = %d, want 413", recLarge.Code)
		}

		// Real HTTP/1.1 streaming oversize fields body with stalled unread tail must return 413 + Connection: close immediately without blocking on body drain.
		h1Srv := httptest.NewServer(middleware.NoIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			svc.ProxyManagement(w, r, writeErr)
		})))
		defer h1Srv.Close()
		pr, pw := io.Pipe()
		defer pw.Close()
		go func() {
			_, _ = io.WriteString(pw, oversized)
			// Keep pipe open without EOF to simulate a stalled slow-tail client.
		}()
		h1Client := &http.Client{Timeout: 3 * time.Second}
		h1Req, err := http.NewRequest(http.MethodPatch, h1Srv.URL+"/v0/management/auth-files/fields", pr)
		if err != nil {
			t.Fatalf("new HTTP/1.1 oversize fields request: %v", err)
		}
		h1Req.ContentLength = -1
		h1Resp, err := h1Client.Do(h1Req)
		if err != nil {
			t.Fatalf("HTTP/1.1 stalled oversize fields request failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, h1Resp.Body)
		_ = h1Resp.Body.Close()
		if h1Resp.StatusCode != http.StatusRequestEntityTooLarge || !h1Resp.Close {
			t.Fatalf("HTTP/1.1 oversize fields = (%d, close=%v), want (413, close=true)", h1Resp.StatusCode, h1Resp.Close)
		}
		if got := h1Resp.Header.Values(middleware.RobotsTagHeader); len(got) != 1 || got[0] != middleware.NoIndexRobotsTag {
			t.Fatalf("X-Robots-Tag = %v, want [%q]", got, middleware.NoIndexRobotsTag)
		}
		for _, badBody := range []string{
			`{"name":"other.json","Name":"shared.json","disabled":false}`,
			`{"Name":"shared.json","disabled":false}`,
			`{"name":"other.json","name":"shared.json","disabled":false}`,
			`{"name":"shared.json","disabled":false} {"extra":1}`,
			`["shared.json"]`,
		} {
			reqBad := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", strings.NewReader(badBody))
			recBad := httptest.NewRecorder()
			svc.ProxyManagement(recBad, reqBad, writeErr)
			if recBad.Code != http.StatusBadRequest {
				t.Fatalf("body %q status = %d, want 400", badBody, recBad.Code)
			}
		}
		if patchHits.Load() != hitsBefore {
			t.Fatalf("rejected fields requests hit upstream %d times", patchHits.Load()-hitsBefore)
		}
	})

	t.Run("non_identity_content_encoding_rejected_with_415", func(t *testing.T) {
		hitsBefore := patchHits.Load()
		for _, tc := range []struct {
			method string
			target string
			body   string
		}{
			{http.MethodPatch, "/v0/management/auth-files/fields", `{"name":"shared.json","disabled":false}`},
			{http.MethodPatch, "/v0/management/auth-files/status", `{"name":"shared.json","disabled":false}`},
			{http.MethodPost, "/v0/management/auth-files?name=shared.json", `{"type":"codex"}`},
			{http.MethodDelete, "/v0/management/auth-files", `["shared.json"]`},
			{http.MethodPost, "/v0/management/auth-files/refresh", `{}`},
		} {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			req.Header.Set("Content-Encoding", "gzip")
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("%s %s with Content-Encoding: gzip status = %d, want 415", tc.method, tc.target, rec.Code)
			}
		}
		if patchHits.Load() != hitsBefore {
			t.Fatalf("encoded mutation requests hit upstream %d times", patchHits.Load()-hitsBefore)
		}
	})
}

func TestVerifiedAuthFileWriteRevokesOwnershipOnlyWhenDisabledStateChanges(t *testing.T) {
	var currentContent []byte
	var contentMu sync.Mutex
	var postHits atomic.Int64

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":         "runtime-1",
				"name":       "shared.json",
				"auth_index": "auth-1",
				"provider":   "codex",
				"account_id": "acct-1",
				"account":    "alice@example.com",
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files/download":
			contentMu.Lock()
			data := append([]byte(nil), currentContent...)
			contentMu.Unlock()
			_, _ = w.Write(data)
		case r.Method == http.MethodPost && r.URL.Path == "/v0/management/auth-files":
			postHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "verified-write-disabled.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	seedOwnership := func() {
		t.Helper()
		if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
			FileName:        "shared.json",
			Provider:        "codex",
			AuthIndex:       "auth-1",
			AccountID:       "acct-1",
			AccountSnapshot: "alice@example.com",
		}); err != nil {
			t.Fatalf("seed ownership: %v", err)
		}
	}
	hasOwnership := func() bool {
		t.Helper()
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		return len(items) > 0
	}
	sha256Hex := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	identitiesJSON, _ := json.Marshal([]map[string]any{{
		"name":      "shared.json",
		"runtimeId": "runtime-1",
		"authIndex": "auth-1",
		"provider":  "codex",
		"accountId": "acct-1",
	}})
	makeMultipartReq := func(baseContent, uploadContent []byte) *http.Request {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "shared.json")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = part.Write(uploadContent)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(body.Bytes()))
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identitiesJSON)))
		req.Header.Set(authFileWriteContentSHA256Header, sha256Hex(baseContent))
		return req
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("multipart_preserves_ownership_when_disabled_unchanged", func(t *testing.T) {
		seedOwnership()
		base := []byte(`{"type":"codex","disabled":true,"note":"before"}`)
		uploaded := []byte(`{"type":"codex","disabled":"1","note":"after"}`)
		contentMu.Lock()
		currentContent = base
		contentMu.Unlock()

		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, makeMultipartReq(base, uploaded), writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if !hasOwnership() {
			t.Fatal("ownership unexpectedly revoked when disabled stayed true")
		}
	})

	t.Run("multipart_revokes_ownership_when_disabled_changes_to_false", func(t *testing.T) {
		seedOwnership()
		base := []byte(`{"type":"codex","disabled":true,"note":"before"}`)
		uploaded := []byte(`{"type":"codex","disabled":false,"note":"before"}`)
		contentMu.Lock()
		currentContent = base
		contentMu.Unlock()

		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, makeMultipartReq(base, uploaded), writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if hasOwnership() {
			t.Fatal("ownership was not revoked when verified write changed disabled to false")
		}
	})

	t.Run("raw_verified_write_revokes_ownership_when_array_disabled_changes", func(t *testing.T) {
		seedOwnership()
		base := []byte(`[{"auth_index":"auth-1","disabled":true}]`)
		uploaded := []byte(`[{"auth_index":"auth-1","disabled":"0"}]`)
		contentMu.Lock()
		currentContent = base
		contentMu.Unlock()

		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", bytes.NewReader(uploaded))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identitiesJSON)))
		req.Header.Set(authFileWriteContentSHA256Header, sha256Hex(base))
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if hasOwnership() {
			t.Fatal("ownership was not revoked when raw verified write changed array disabled state")
		}
	})

	t.Run("oversized_raw_upload_rejected_with_413", func(t *testing.T) {
		hitsBefore := postHits.Load()
		oversized := strings.Repeat("a", int(maxAuthFileMutationRequestBytes)+64)
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", strings.NewReader(oversized))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized raw upload status = %d, want 413", rec.Code)
		}
		if postHits.Load() != hitsBefore {
			t.Fatalf("oversized raw upload hit upstream %d times", postHits.Load()-hitsBefore)
		}
	})
}

func TestAuthFileOwnershipRevocationMatchesFileNameCaseInsensitively(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"status":"ok","files":["shared.json"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "case-insensitive-ownership.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	seed := func() {
		t.Helper()
		if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
			FileName:        "shared.json",
			Provider:        "codex",
			AuthIndex:       "auth-1",
			AccountID:       "acct-1",
			AccountSnapshot: "alice@example.com",
		}); err != nil {
			t.Fatalf("seed ownership: %v", err)
		}
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("raw_upload_uppercase_name_revokes_lowercase_ownership", func(t *testing.T) {
		seed()
		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=SHARED.JSON", strings.NewReader(`{"type":"codex"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		if len(items) != 0 {
			t.Fatalf("remaining ownership = %#v, want empty", items)
		}
	})

	t.Run("delete_uppercase_name_with_lowercase_response_files_revokes_ownership", func(t *testing.T) {
		seed()
		req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=SHARED.JSON", nil)
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		items, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatalf("list ownership: %v", err)
		}
		if len(items) != 0 {
			t.Fatalf("remaining ownership = %#v, want empty", items)
		}
	})
}

func TestAuxiliaryAuthFileRoutesAcquireGlobalLockAndEnforceBodyLimit(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "aux-auth-routes.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "synth-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	coord := cpaauthfiles.NewMutationCoordinator()
	svc := NewWithMutationCoordinator(managerconfig.New(config.Config{}, st, nil), coord, st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	auxPaths := []string{
		"/v0/management/auth-files/refresh",
		"/v0/management/vertex/import",
		"/v0/management/oauth-callback",
	}
	for _, target := range auxPaths {
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"ok":true}`))
			mut, err := inspectAuthFileOwnershipMutation(req)
			if err != nil {
				t.Fatalf("inspect mutation: %v", err)
			}
			if keys, all := authFileMutationLockTargets(mut); !all || len(keys) != 0 {
				t.Fatalf("lock targets = (%v, %v), want global lock", keys, all)
			}

			// Hold a file lock and confirm the auxiliary route waits for it.
			releaseFileLock, err := coord.Acquire(context.Background(), "shared.json")
			if err != nil {
				t.Fatalf("acquire file lock: %v", err)
			}
			hitsBefore := upstreamHits.Load()
			done := make(chan int, 1)
			go func() {
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, req, writeErr)
				done <- rec.Code
			}()
			select {
			case code := <-done:
				t.Fatalf("route %s completed (%d) while auth-file lock was held", target, code)
			case <-time.After(80 * time.Millisecond):
			}
			if upstreamHits.Load() != hitsBefore {
				t.Fatalf("route %s reached upstream while auth-file lock was held", target)
			}
			releaseFileLock()
			if code := <-done; code != http.StatusOK {
				t.Fatalf("route %s status = %d, want 200", target, code)
			}

			// Oversized body must fail closed with 413 without hitting upstream.
			hitsBefore = upstreamHits.Load()
			oversized := strings.Repeat("b", int(maxAuthFileMutationRequestBytes)+32)
			reqLarge := httptest.NewRequest(http.MethodPost, target, strings.NewReader(oversized))
			recLarge := httptest.NewRecorder()
			svc.ProxyManagement(recLarge, reqLarge, writeErr)
			if recLarge.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("oversized %s status = %d, want 413", target, recLarge.Code)
			}
			if upstreamHits.Load() != hitsBefore {
				t.Fatalf("oversized %s hit upstream", target)
			}
		})
	}
}

func TestIsCPAV8APIKeysConfigPathAllowsOnlyRootAndEightFamilies(t *testing.T) {
	allowed := []string{
		"/v8/management/config/api-keys",
		"/v8/management/config/api-keys/gemini",
		"/v8/management/config/api-keys/interactions",
		"/v8/management/config/api-keys/vertex",
		"/v8/management/config/api-keys/codex",
		"/v8/management/config/api-keys/claude",
		"/v8/management/config/api-keys/xai",
		"/v8/management/config/api-keys/meta",
		"/v8/management/config/api-keys/openai-compatibility",
	}
	for _, p := range allowed {
		if !IsCPAV8APIKeysConfigPath(p) {
			t.Fatalf("IsCPAV8APIKeysConfigPath(%q) = false, want true", p)
		}
	}

	rejected := []string{
		"/v8/management/config/api-keys/",
		"/v8/management/config/api-keys/unknown",
		"/v8/management/config/api-keys/CLAUDE",
		"/v8/management/config/api-keys/claude/extra",
		"/v8/management/config/api-keys-x",
		"/v8/management/credentials",
	}
	for _, p := range rejected {
		if IsCPAV8APIKeysConfigPath(p) {
			t.Fatalf("IsCPAV8APIKeysConfigPath(%q) = true, want false", p)
		}
	}
}
