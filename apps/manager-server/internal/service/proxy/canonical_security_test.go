package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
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

	t.Run("sanitize_helper_preserves_explicit_upgrade_while_clearing_other_connection_tokens", func(t *testing.T) {
		h := http.Header{}
		h.Add("Connection", "Upgrade, Authorization")
		h.Set("Upgrade", "websocket")
		h.Set("Authorization", "Bearer old")
		h.Set("Cookie", "a=1")
		h.Set("X-Management-Key", "old-key")

		sanitizeUpstreamProxyHeaders(h, true)

		if got := h.Get("Connection"); got != "Upgrade" {
			t.Fatalf("Connection = %q, want Upgrade", got)
		}
		if got := h.Get("Upgrade"); got != "websocket" {
			t.Fatalf("Upgrade = %q, want websocket", got)
		}
		for _, removed := range []string{"Authorization", "Cookie", "X-Management-Key"} {
			if got := h.Get(removed); got != "" {
				t.Fatalf("%s = %q, want empty", removed, got)
			}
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

func TestRawUploadAuthFileStemAppendsJSONAndMultipartSkipsNamelessParts(t *testing.T) {
	rawReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared", strings.NewReader(`{"type":"codex"}`))
	rawReq.Header.Set("Content-Type", "application/json")
	rawMut, err := inspectAuthFileOwnershipMutation(rawReq)
	if err != nil {
		t.Fatalf("inspect raw stem upload: %v", err)
	}
	if len(rawMut.fileNames) != 1 || rawMut.fileNames[0] != "shared.json" {
		t.Fatalf("raw stem upload fileNames = %#v, want [\"shared.json\"]", rawMut.fileNames)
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
