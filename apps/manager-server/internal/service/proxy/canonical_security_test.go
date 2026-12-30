package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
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
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/cpaidentityinventory"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identitymutation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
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
		if proxyHits != nil {
			proxyHits.Add(1)
		}
		if seenMgmtKey != nil && r.Header.Get("Authorization") == "Bearer "+savedMgmtKey {
			seenMgmtKey.Add(1)
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestV2ProxyEntrypointsRejectNonCanonicalPathsWithoutKeyInjectionOrSideEffects(t *testing.T) {
	const savedMgmtKey = "synth-v2-saved-cpa-mgmt-key"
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

	dbPath := filepath.Join(t.TempDir(), "v2-proxy-canonical.sqlite")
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
		{"ProxyManagement", func(w http.ResponseWriter, r *http.Request) { svc.ProxyManagement(w, r, writeErr) }},
		{"ProxyPluginManagement", func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginManagement(w, r, writeErr) }},
		{"ProxyPluginManagementWithCallerAuth", func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginManagementWithCallerAuth(w, r, writeErr) }},
		{"ProxyPluginResource", func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginResource(w, r, writeErr) }},
		{"ProxyPluginResourceWithCallerAuth", func(w http.ResponseWriter, r *http.Request) { svc.ProxyPluginResourceWithCallerAuth(w, r, writeErr) }},
		{"proxyWithSavedManagementKey", func(w http.ResponseWriter, r *http.Request) { svc.proxyWithSavedManagementKey(w, r, writeErr) }},
		{"proxyToSavedSetup", func(w http.ResponseWriter, r *http.Request) { svc.proxyToSavedSetup(w, r, writeErr, true, true) }},
		{"proxyWithResponseHook", func(w http.ResponseWriter, r *http.Request) {
			svc.proxyWithResponseHook(w, r, writeErr, true, true, false, nil)
		}},
		{"ProxyModelList", func(w http.ResponseWriter, r *http.Request) { svc.ProxyModelList(w, r, writeErr, methodNotAllowed) }},
		{"ProxyV8APIKeysConfig", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8APIKeysConfig(w, r, writeErr, methodNotAllowed) }},
		{"ProxyV8ModelsRefresh", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8ModelsRefresh(w, r, writeErr, methodNotAllowed) }},
		{"ProxyV8OAuth", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8OAuth(w, r, writeErr, methodNotAllowed) }},
		{"ProxyV8PluginQuota", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8PluginQuota(w, r, writeErr, methodNotAllowed) }},
	}

	nonCanonicalTargets := []struct {
		name   string
		method string
		target string
	}{
		{"plugin_resource_bare_prefix", http.MethodGet, "/v0/resource/plugins"},
		{"plugin_resource_bare_slash", http.MethodGet, "/v0/resource/plugins/"},
		{"plugin_resource_trailing_slash_id", http.MethodGet, "/v0/resource/plugins/demo/"},
		{"plugin_resource_trailing_slash_subpath", http.MethodGet, "/v0/resource/plugins/demo/assets/"},
		{"plugin_resource_invalid_id_leading_dot", http.MethodGet, "/v0/resource/plugins/.hidden/index.html"},
		{"plugin_resource_invalid_id_leading_dash", http.MethodGet, "/v0/resource/plugins/-bad/index.html"},
		{"plugin_resource_pct_dot_to_auth_files", http.MethodDelete, "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files?all=true"},
		{"plugin_resource_double_pct_dot", http.MethodGet, "/v0/resource/plugins/demo/%252e%252e/index.html"},
		{"plugin_resource_pct_slash", http.MethodGet, "/v0/resource/plugins/demo%2f..%2f..%2fmanagement%2fconfig"},
		{"plugin_resource_matrix_param", http.MethodGet, "/v0/resource/plugins/demo;x=1/index.html"},
		{"mgmt_config_trailing_slash", http.MethodGet, "/v0/management/config/"},
		{"mgmt_config_yaml_trailing_slash", http.MethodGet, "/v0/management/config.yaml/"},
		{"mgmt_vertex_import_trailing_slash", http.MethodPost, "/v0/management/vertex/import/"},
		{"mgmt_oauth_callback_trailing_slash", http.MethodPost, "/v0/management/oauth-callback/"},
		{"plugin_mgmt_pct_dot_to_auth_files", http.MethodDelete, "/v0/management/codex-invite/%2e%2e/auth-files?all=true"},
		{"plugin_mgmt_pct_dot_to_v8_apikeys", http.MethodPut, "/v0/management/codex-invite/%2e%2e/%2e%2e/%2e%2e/v8/management/config/api-keys"},
		{"mgmt_head_pct_dot", http.MethodGet, "/v0/management/%2e%2e/%2e%2e/v1/models"},
		{"mgmt_single_pct_dot_auth_files", http.MethodDelete, "/v0/management/%2e/auth-files?all=true"},
		{"mgmt_pct_char_api_keys", http.MethodPut, "/v0/management/%61pi-keys"},
		{"mgmt_pct_slash_subpath", http.MethodPatch, "/v0/management/auth-files%2fstatus"},
		{"mgmt_double_slash_auth_files", http.MethodDelete, "/v0/management//auth-files?all=true"},
		{"mgmt_matrix_param_auth_files", http.MethodDelete, "/v0/management/auth-files;bypass=1?all=true"},
		{"mgmt_backslash_escape", http.MethodGet, "/v0/management/codex-invite/%5c..%5cauth-files"},
		{"mgmt_control_newline", http.MethodGet, "/v0/management/config%0afake"},
		{"models_pct_char", http.MethodPost, "/v1/%6dodels"},
		{"opaque_synthetic_url", http.MethodGet, "/v0/management/%63onfig"},
	}

	for _, ep := range entrypoints {
		for _, tc := range nonCanonicalTargets {
			t.Run(ep.name+"/"+tc.name, func(t *testing.T) {
				body := &failOnReadBody{}
				baseReq := httptest.NewRequest(tc.method, tc.target, body)
				markedCtx, mark := WithSavedKeyMark(baseReq.Context())
				req := baseReq.WithContext(markedCtx)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", "http://manager.local:8317")
				rec := httptest.NewRecorder()

				ep.invoke(rec, req)

				if rec.Code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404 (body=%q)", rec.Code, rec.Body.String())
				}
				if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
					t.Fatalf("Cache-Control = %q, want no-store", cc)
				}
				if loc := rec.Header().Get("Location"); loc != "" {
					t.Fatalf("unexpected Location = %q", loc)
				}
				if mark.Attached() {
					t.Fatalf("SavedKeyMark reported saved management key attached on rejected non-canonical request")
				}
				if body.reads.Load() != 0 {
					t.Fatalf("request body read %d times before canonical rejection", body.reads.Load())
				}
				if proxyHits.Load() != 0 || cpaHits.Load() != 0 || injectedKeys.Load() != 0 {
					t.Fatalf("upstream/key side effect: proxy=%d cpa=%d keys=%d", proxyHits.Load(), cpaHits.Load(), injectedKeys.Load())
				}
			})
		}
	}

	// AcquireRequestAuthFileMutation must also fail closed on non-canonical targets before reading body.
	nonCanonAuthReq := httptest.NewRequest(http.MethodDelete, "/v0/management/%2e/auth-files?all=true", &failOnReadBody{})
	_, release, status, mutErr := svc.AcquireRequestAuthFileMutation(nonCanonAuthReq)
	defer release()
	if status != http.StatusNotFound || mutErr == nil {
		t.Fatalf("AcquireRequestAuthFileMutation status=%d err=%v, want 404 non-nil error", status, mutErr)
	}

	// Direct ProxyManagement call with canonical /v0/resource/plugins/... must fail closed
	// with 404 (never bypassing plugin sandbox isolation) and zero upstream calls.
	directPluginReq := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html", nil)
	directPluginRec := httptest.NewRecorder()
	svc.ProxyManagement(directPluginRec, directPluginReq, writeErr)
	if directPluginRec.Code != http.StatusNotFound || directPluginRec.Header().Get("Cache-Control") != "no-store" || cpaHits.Load() != 0 {
		t.Fatalf("direct ProxyManagement(/v0/resource/plugins/...) = %d cc=%q cpaHits=%d, want 404 no-store 0",
			directPluginRec.Code, directPluginRec.Header().Get("Cache-Control"), cpaHits.Load())
	}

	// Synthetic URL with Opaque set must be rejected across all entrypoints.
	opaqueReq := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{Path: "/v0/management/config", Opaque: "//evil/v0/management/config"},
		Header: http.Header{},
	}
	for _, ep := range entrypoints {
		rec := httptest.NewRecorder()
		ep.invoke(rec, opaqueReq)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s opaque URL status=%d cc=%q, want 404 no-store", ep.name, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}

	// RFC 7230 absolute-form RequestURI on canonical plugin resource must satisfy IsCanonicalPluginResourceRequest.
	absPluginReq := &http.Request{
		Method:     http.MethodGet,
		RequestURI: "http://example.com/v0/resource/plugins/demo/index.html",
		URL:        &url.URL{Scheme: "http", Host: "example.com", Path: "/v0/resource/plugins/demo/index.html"},
	}
	if !IsCanonicalPluginResourceRequest(absPluginReq) {
		t.Fatal("IsCanonicalPluginResourceRequest rejected valid RFC 7230 absolute-form plugin resource request")
	}

	// Outer controlBasePath containing ';' must pass IsCanonicalBridgedOuterRequest when bridged resource is canonical,
	// while any ';' or non-canonical token inside the bridged resource must be rejected.
	validBridgedOuter := httptest.NewRequest(http.MethodGet, "/AZaz09-._~$&+,/:;=@/api/v2/cpamp/v0/management/config", nil)
	if !IsCanonicalBridgedOuterRequest(validBridgedOuter, "cpamp/v0/management/config") {
		t.Fatal("IsCanonicalBridgedOuterRequest rejected valid ';'-containing controlBasePath")
	}
	invalidBridgedOuter := httptest.NewRequest(http.MethodGet, "/AZaz09-._~$&+,/:;=@/api/v2/cpamp/v0/management/config;x=1", nil)
	if IsCanonicalBridgedOuterRequest(invalidBridgedOuter, "cpamp/v0/management/config;x=1") {
		t.Fatal("IsCanonicalBridgedOuterRequest accepted ';' inside post-prefix bridged resource")
	}

	items, err := st.ListCodexInspectionDisableOwnership(ctx)
	if err != nil {
		t.Fatalf("list ownership: %v", err)
	}
	if len(items) != 1 || items[0].FileName != "codex-seed.json" {
		t.Fatalf("seeded ownership row changed: items=%#v", items)
	}
}

func TestV2MutationFencesHoldAgainstNonCanonicalAndTrailingSlashPaths(t *testing.T) {
	t.Run("api_key_identity_mutation_guard_rejects_noncanonical_and_trailing_slash_without_intents", func(t *testing.T) {
		var upstreamWrites atomic.Int64
		cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				upstreamWrites.Add(1)
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		t.Cleanup(cpa.Close)
		normProxy := newNormalizingUpstreamProxy(t, cpa.URL, nil, nil, "management-key")

		svc, db, st := newAPIKeyProxyFixture(t, normProxy.URL, "sk-existing")
		strictMut, err := identitymutation.NewService(identitymutation.Config{
			RuntimeObserver:   unavailableAPIKeyRuntime{},
			InventoryClient:   cpaidentityinventory.New(nil, nil),
			Repository:        st.Identities.(ports.MutationRepository),
			ProcessInstanceID: "process-fence-test",
		})
		if err != nil {
			t.Fatal(err)
		}
		svc.SetAPIKeyMutationService(strictMut)

		writeErr := func(w http.ResponseWriter, status int, err error) {
			http.Error(w, err.Error(), status)
		}

		for _, target := range []string{
			"/v0/management/%2e/api-keys",
			"/v0/management/codex-invite/%2e%2e/api-keys",
			"/v0/management/%61pi-keys",
			"/v0/management//api-keys",
			"/v0/management/api-keys;param=1",
			"/v0/management/api-keys/",
		} {
			baseReq := httptest.NewRequest(http.MethodPatch, target, bytes.NewBufferString(`{"old":"sk-existing","new":"sk-next"}`))
			markedCtx, mark := WithSavedKeyMark(baseReq.Context())
			req := baseReq.WithContext(markedCtx)
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("PATCH %s status=%d, want 404", target, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("PATCH %s Cache-Control=%q, want no-store", target, cc)
			}
			if mark.Attached() || upstreamWrites.Load() != 0 {
				t.Fatalf("PATCH %s attached=%v upstreamWrites=%d", target, mark.Attached(), upstreamWrites.Load())
			}
		}

		trailingDelete := httptest.NewRequest(http.MethodDelete, "/v0/management/api-keys/?value=sk-existing", nil)
		markedCtx, mark := WithSavedKeyMark(trailingDelete.Context())
		trailingDeleteRec := httptest.NewRecorder()
		svc.ProxyManagement(trailingDeleteRec, trailingDelete.WithContext(markedCtx), writeErr)
		if trailingDeleteRec.Code != http.StatusNotFound || trailingDeleteRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("DELETE /v0/management/api-keys/?value=... status=%d cc=%q, want 404 no-store",
				trailingDeleteRec.Code, trailingDeleteRec.Header().Get("Cache-Control"))
		}
		if mark.Attached() || upstreamWrites.Load() != 0 {
			t.Fatalf("DELETE /v0/management/api-keys/ side effect: attached=%v upstreamWrites=%d", mark.Attached(), upstreamWrites.Load())
		}

		var intentCount int
		if err := db.QueryRow(`select count(*) from gateway_api_key_mutation_intents`).Scan(&intentCount); err != nil {
			t.Fatalf("count api-key intents: %v", err)
		}
		if intentCount != 0 {
			t.Fatalf("unexpected api-key mutation intents: %d", intentCount)
		}
	})

	t.Run("credential_delete_mutation_fence_blocks_noncanonical_and_trailing_slash_deletes_without_db_or_upstream_mutation", func(t *testing.T) {
		var deleteHits atomic.Int64
		cpaHandler := &credentialDeleteCPA{
			members:      credentialDeleteMembers("src-1"),
			deleteStatus: http.StatusOK,
			beforeDelete: func() { deleteHits.Add(1) },
		}
		cpa := httptest.NewServer(cpaHandler)
		t.Cleanup(cpa.Close)
		normProxy := newNormalizingUpstreamProxy(t, cpa.URL, nil, nil, "management-key")

		svc, db, _ := newCredentialDeleteProxyFixture(t, normProxy.URL, "src-1")
		writeErr := func(w http.ResponseWriter, status int, err error) {
			http.Error(w, err.Error(), status)
		}

		for _, target := range []string{
			"/v0/management/%2e/auth-files?name=shared.json",
			"/v0/management/codex-invite/%2e%2e/auth-files?name=shared.json",
			"/v0/management/%61uth-files?name=shared.json",
			"/v0/management//auth-files?name=shared.json",
			"/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files?name=shared.json",
			"/v0/management/auth-files/?name=shared.json",
			"/v0/management/auth-files/status/",
			"/v0/management/auth-files/fields/",
			"/v0/management/auth-files/download/?name=shared.json",
			"/v0/management/auth-files/models/?name=shared.json",
			"/v0/management/auth-files/refresh/",
		} {
			baseReq := httptest.NewRequest(http.MethodDelete, target, nil)
			markedCtx, mark := WithSavedKeyMark(baseReq.Context())
			req := baseReq.WithContext(markedCtx)
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("DELETE %s status=%d, want 404", target, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("DELETE %s Cache-Control=%q, want no-store", target, cc)
			}
			if mark.Attached() || deleteHits.Load() != 0 {
				t.Fatalf("DELETE %s attached=%v deleteHits=%d", target, mark.Attached(), deleteHits.Load())
			}
		}

		if pending := pendingCredentialDeleteCount(t, db); pending != 0 {
			t.Fatalf("unexpected pending credential delete intents after rejected deletes: %d", pending)
		}
		rev, lifecycle, retired := credentialDeleteRecord(t, db, "src-1")
		if rev != 1 || lifecycle != "active" || retired.Valid {
			t.Fatalf("credential record mutated after rejected deletes: rev=%d lifecycle=%s retired=%v", rev, lifecycle, retired)
		}
	})

	t.Run("trailing_slash_fenced_predicate_preserves_allowed_trailing_slash_routes", func(t *testing.T) {
		for _, fenced := range []string{
			"/v0/management/api-keys/",
			"/v0/management/auth-files/",
			"/v0/management/auth-files/status/",
			"/v0/management/auth-files/fields/",
			"/v0/management/auth-files/download/",
			"/v0/management/auth-files/models/",
			"/v0/management/auth-files/refresh/",
			"/v0/management/config/",
			"/v0/management/config.yaml/",
			"/v0/management/vertex/import/",
			"/v0/management/oauth-callback/",
		} {
			req := httptest.NewRequest(http.MethodGet, fenced, nil)
			if IsCanonicalProxyRequest(req) {
				t.Fatalf("IsCanonicalProxyRequest(%q) = true, want false", fenced)
			}
			if !IsNonCanonicalProxyNamespaceRequest(req) {
				t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = false, want true", fenced)
			}
		}
		for _, allowed := range []string{
			"/v0/management/api-call/",
			"/v1/models/",
			"/models/",
		} {
			req := httptest.NewRequest(http.MethodGet, allowed, nil)
			if !IsCanonicalProxyRequest(req) {
				t.Fatalf("IsCanonicalProxyRequest(%q) = false, want true", allowed)
			}
			if IsNonCanonicalProxyNamespaceRequest(req) {
				t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = true, want false", allowed)
			}
		}
	})
}

func TestV2AuthFileMutationQueryArrayAndJSONArrayEnforceFences(t *testing.T) {
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("pending_credential_delete_blocks_repeated_query_and_json_array_mutations", func(t *testing.T) {
		var upstreamHits atomic.Int64
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		t.Cleanup(upstream.Close)

		svc, _, st := newCredentialDeleteProxyFixture(t, upstream.URL, "src-1")
		repo := st.Identities.(ports.CredentialDeleteRepository)
		if _, err := repo.PrepareCredentialDelete(context.Background(), ports.PrepareCredentialDeleteParams{
			RuntimeIdentity:           "runtime-1",
			ObservedRuntimeGeneration: 1,
			PhysicalName:              "shared.json",
			SourceAuthIDs:             []string{"src-1"},
			OwnerInstance:             "process-pending",
			NowMS:                     2000,
		}); err != nil {
			t.Fatalf("prepare pending delete: %v", err)
		}

		for _, tc := range []struct {
			name        string
			method      string
			target      string
			contentType string
			body        string
		}{
			{"delete_repeated_empty_then_name", http.MethodDelete, "/v0/management/auth-files?name=&name=shared.json", "", ""},
			{"delete_json_array_body", http.MethodDelete, "/v0/management/auth-files", "application/json", `["shared.json"]`},
			{"delete_all_one", http.MethodDelete, "/v0/management/auth-files?all=1", "", ""},
			{"delete_all_star", http.MethodDelete, "/v0/management/auth-files?all=*", "", ""},
			{"post_single_name_raw_upload", http.MethodPost, "/v0/management/auth-files?name=shared.json", "application/json", `{}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
				if tc.contentType != "" {
					req.Header.Set("Content-Type", tc.contentType)
				}
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, req, writeErr)
				if rec.Code != http.StatusConflict {
					t.Fatalf("status=%d body=%q, want 409", rec.Code, rec.Body.String())
				}
				if upstreamHits.Load() != 0 {
					t.Fatalf("upstream received %d requests while pending delete conflicted", upstreamHits.Load())
				}
			})
		}
	})

	t.Run("embedded_mutation_fence_unavailable_fails_closed_for_query_array_and_json_array", func(t *testing.T) {
		var upstreamHits atomic.Int64
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		t.Cleanup(upstream.Close)

		st, err := store.Open(filepath.Join(t.TempDir(), "fence-unavailable.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		if err := st.SaveSetup(context.Background(), store.Setup{
			CPAUpstreamURL: upstream.URL,
			ManagementKey:  "management-key",
		}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)
		svc.SetEmbeddedMutationsEnabled(func(context.Context) (bool, error) { return true, nil })

		for _, tc := range []struct {
			name   string
			method string
			target string
			body   string
		}{
			{"delete_query_array", http.MethodDelete, "/v0/management/auth-files?name=&name=shared.json", ""},
			{"delete_json_array", http.MethodDelete, "/v0/management/auth-files", `["shared.json"]`},
			{"delete_all_one", http.MethodDelete, "/v0/management/auth-files?all=1", ""},
			{"delete_all_star", http.MethodDelete, "/v0/management/auth-files?all=*", ""},
			{"post_single_name_raw_upload", http.MethodPost, "/v0/management/auth-files?name=shared.json", `{}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, req, writeErr)
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status=%d body=%q, want 503", rec.Code, rec.Body.String())
				}
				if upstreamHits.Load() != 0 {
					t.Fatalf("upstream received %d requests when embedded fence unavailable", upstreamHits.Load())
				}
			})
		}
	})

	t.Run("query_array_and_json_array_deletes_revoke_inspection_ownership_and_preserve_body", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			target   string
			body     string
			wantBody string
		}{
			{"query_array", "/v0/management/auth-files?name=&name=shared.json", "", ""},
			{"json_array", "/v0/management/auth-files", `["shared.json"]`, `["shared.json"]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var seenBody string
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					seenBody = string(raw)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				}))
				t.Cleanup(upstream.Close)

				st, err := store.Open(filepath.Join(t.TempDir(), "revoke-ownership.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = st.Close() })
				ctx := context.Background()
				if err := st.SaveSetup(ctx, store.Setup{
					CPAUpstreamURL: upstream.URL,
					ManagementKey:  "management-key",
				}); err != nil {
					t.Fatal(err)
				}
				if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
					FileName:        "shared.json",
					Provider:        "codex",
					AuthIndex:       "auth-1",
					AccountID:       "acct-1",
					AccountSnapshot: "owner@example.com",
				}); err != nil {
					t.Fatal(err)
				}

				svc := New(managerconfig.New(config.Config{}, st, nil), st)
				req := httptest.NewRequest(http.MethodDelete, tc.target, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, req, writeErr)
				if rec.Code != http.StatusOK {
					t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
				}
				if seenBody != tc.wantBody {
					t.Fatalf("upstream body=%q, want %q", seenBody, tc.wantBody)
				}
				owners, err := st.ListCodexInspectionDisableOwnership(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if len(owners) != 0 {
					t.Fatalf("expected shared.json ownership to be revoked, remaining=%#v", owners)
				}
			})
		}
	})

	t.Run("malformed_json_and_ambiguous_delete_inputs_return_400_without_upstream_calls", func(t *testing.T) {
		var upstreamHits atomic.Int64
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(upstream.Close)

		st, err := store.Open(filepath.Join(t.TempDir(), "bad-requests.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		if err := st.SaveSetup(context.Background(), store.Setup{
			CPAUpstreamURL: upstream.URL,
			ManagementKey:  "management-key",
		}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)

		badRequests := []struct {
			name    string
			build   func() *http.Request
		}{
			{
				name: "delete_malformed_json",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`{invalid`))
				},
			},
			{
				name: "delete_non_string_json_array",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`[123]`))
				},
			},
			{
				name: "delete_trailing_json_token",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`["shared.json"] {"extra":1}`))
				},
			},
			{
				name: "delete_json_null_body",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`null`))
				},
			},
			{
				name: "patch_status_json_array",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/status", strings.NewReader(`["shared.json"]`))
				},
			},
			{
				name: "patch_status_trailing_json_object",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/status", strings.NewReader(`{"name":"a.json"}{"name":"b.json"}`))
				},
			},
			{
				name: "delete_invalid_query_escape",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=%ZZ", nil)
				},
			},
			{
				name: "post_invalid_query_escape",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=%ZZ", strings.NewReader(`{}`))
				},
			},
			{
				name: "delete_physical_header_with_multiple_query_names",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=first.json&name=second.json", nil)
					req.Header.Set(authFilePhysicalNameHeader, "first.json")
					return req
				},
			},
			{
				name: "delete_multiple_physical_name_headers",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=first.json", nil)
					req.Header.Add(authFilePhysicalNameHeader, "first.json")
					req.Header.Add(authFilePhysicalNameHeader, "second.json")
					return req
				},
			},
			{
				name: "delete_physical_header_without_query_with_json_body",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", strings.NewReader(`["shared.json"]`))
					req.Header.Set(authFilePhysicalNameHeader, "decoy.json")
					return req
				},
			},
			{
				name: "delete_verified_identities_with_non_empty_body",
				build: func() *http.Request {
					req := credentialDeleteRequest(t, "src-1")
					req.Body = io.NopCloser(strings.NewReader(`["other.json"]`))
					return req
				},
			},
			{
				name: "delete_repeated_all_empty_then_true",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?all=&all=true", nil)
				},
			},
			{
				name: "delete_repeated_all_zero_then_one",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?all=0&all=1", nil)
				},
			},
			{
				name: "delete_uppercase_all_true",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?all=TRUE", nil)
				},
			},
			{
				name: "delete_padded_all_true",
				build: func() *http.Request {
					return httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?all=%20true", nil)
				},
			},
			{
				name: "delete_physical_header_without_query_selector",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files", nil)
					req.Header.Set(authFilePhysicalNameHeader, "decoy.json")
					return req
				},
			},
			{
				name: "delete_unverified_physical_header_with_non_empty_body",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=shared.json", strings.NewReader(`["other.json"]`))
					req.Header.Set(authFilePhysicalNameHeader, "shared.json")
					return req
				},
			},
			{
				name: "post_repeated_empty_then_name",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=&name=shared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json")
					return req
				},
			},
			{
				name: "post_unsafe_name_path_separator",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=../shared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json")
					return req
				},
			},
			{
				name: "post_unsafe_name_backslash",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=dir%5cshared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json")
					return req
				},
			},
			{
				name: "post_unsafe_name_dotdot",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=..", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json")
					return req
				},
			},
			{
				name: "post_mixed_case_multipart_content_type_with_query_name",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "Multipart/Form-Data; boundary=x")
					return req
				},
			},
			{
				name: "post_leading_space_multipart_content_type_with_query_name",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", " multipart/form-data; boundary=x")
					return req
				},
			},
			{
				name: "post_json_content_type_with_boundary_param",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json; boundary=x")
					return req
				},
			},
			{
				name: "post_duplicate_content_type_headers",
				build: func() *http.Request {
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", strings.NewReader(`{}`))
					req.Header.Add("Content-Type", "application/json")
					req.Header.Add("Content-Type", "multipart/form-data; boundary=x")
					return req
				},
			},
			{
				name: "post_multipart_zero_files_with_query_name",
				build: func() *http.Request {
					var body bytes.Buffer
					writer := multipart.NewWriter(&body)
					if err := writer.WriteField("note", "no-file-part"); err != nil {
						t.Fatalf("write multipart field: %v", err)
					}
					if err := writer.Close(); err != nil {
						t.Fatalf("close multipart writer: %v", err)
					}
					req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", bytes.NewReader(body.Bytes()))
					req.Header.Set("Content-Type", writer.FormDataContentType())
					return req
				},
			},
		}

		for _, tc := range badRequests {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				svc.ProxyManagement(rec, tc.build(), writeErr)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status=%d body=%q, want 400", rec.Code, rec.Body.String())
				}
				if upstreamHits.Load() != 0 {
					t.Fatalf("upstream received %d requests for invalid input", upstreamHits.Load())
				}
			})
		}
	})

	t.Run("unverified_physical_name_header_uses_global_lock_and_verifies_cpa_inventory", func(t *testing.T) {
		t.Run("pending_credential_delete_blocks_mismatched_physical_header", func(t *testing.T) {
			var upstreamHits atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(upstream.Close)

			svc, _, st := newCredentialDeleteProxyFixture(t, upstream.URL, "src-1")
			repo := st.Identities.(ports.CredentialDeleteRepository)
			if _, err := repo.PrepareCredentialDelete(context.Background(), ports.PrepareCredentialDeleteParams{
				RuntimeIdentity:           "runtime-1",
				ObservedRuntimeGeneration: 1,
				PhysicalName:              "shared.json",
				SourceAuthIDs:             []string{"src-1"},
				OwnerInstance:             "process-pending",
				NowMS:                     2000,
			}); err != nil {
				t.Fatalf("prepare pending delete: %v", err)
			}

			req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=shared.json", nil)
			req.Header.Set(authFilePhysicalNameHeader, "decoy.json")
			mutation, err := inspectAuthFileOwnershipMutation(req)
			if err != nil {
				t.Fatalf("inspect mutation: %v", err)
			}
			if keys, all := authFileMutationLockTargets(mutation); !all || len(keys) != 0 {
				t.Fatalf("unverified physical header lock targets = %v all=%t, want global lock", keys, all)
			}

			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status=%d body=%q, want 409", rec.Code, rec.Body.String())
			}
			if upstreamHits.Load() != 0 {
				t.Fatalf("upstream received %d requests while pending delete conflicted", upstreamHits.Load())
			}
		})

		t.Run("mismatched_physical_header_rejected_against_cpa_inventory_preserving_ownership", func(t *testing.T) {
			var getHits atomic.Int64
			var deleteHits atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v0/management/auth-files" {
					http.NotFound(w, r)
					return
				}
				switch r.Method {
				case http.MethodGet:
					getHits.Add(1)
					_ = json.NewEncoder(w).Encode([]map[string]any{{
						"id":         "runtime-1",
						"name":       "shared.json",
						"auth_index": "auth-1",
						"provider":   "codex",
						"account_id": "acct-1",
					}})
				case http.MethodDelete:
					deleteHits.Add(1)
					w.WriteHeader(http.StatusOK)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			svc, _, st := newCredentialDeleteProxyFixture(t, upstream.URL, "runtime-1")
			ctx := context.Background()
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName:        "shared.json",
				Provider:        "codex",
				AuthIndex:       "auth-1",
				AccountID:       "acct-1",
				AccountSnapshot: "owner@example.com",
			}); err != nil {
				t.Fatalf("seed ownership: %v", err)
			}

			req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=shared.json", nil)
			req.Header.Set(authFilePhysicalNameHeader, "decoy.json")
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status=%d body=%q, want 409", rec.Code, rec.Body.String())
			}
			if getHits.Load() == 0 {
				t.Fatal("expected CPA inventory GET before rejecting mismatched physical header")
			}
			if deleteHits.Load() != 0 {
				t.Fatalf("upstream received %d DELETE calls for mismatched physical header, want 0", deleteHits.Load())
			}
			owners, err := st.ListCodexInspectionDisableOwnership(ctx)
			if err != nil {
				t.Fatalf("list ownership: %v", err)
			}
			if len(owners) != 1 || owners[0].FileName != "shared.json" {
				t.Fatalf("expected shared.json ownership preserved, got %#v", owners)
			}
		})

		t.Run("matching_unverified_physical_header_for_runtime_selector_resolves_and_revokes_ownership", func(t *testing.T) {
			var getHits atomic.Int64
			var deleteHits atomic.Int64
			var seenDeleteQuery string
			var seenPhysicalHeader string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v0/management/auth-files" {
					http.NotFound(w, r)
					return
				}
				switch r.Method {
				case http.MethodGet:
					getHits.Add(1)
					_ = json.NewEncoder(w).Encode([]map[string]any{{
						"id":         "runtime-1",
						"name":       "shared.json",
						"auth_index": "auth-1",
						"provider":   "codex",
						"account_id": "acct-1",
					}})
				case http.MethodDelete:
					deleteHits.Add(1)
					seenDeleteQuery = r.URL.Query().Get("name")
					seenPhysicalHeader = r.Header.Get(authFilePhysicalNameHeader)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			svc, _, st := newCredentialDeleteProxyFixture(t, upstream.URL, "runtime-1")
			ctx := context.Background()
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName:        "shared.json",
				Provider:        "codex",
				AuthIndex:       "auth-1",
				AccountID:       "acct-1",
				AccountSnapshot: "owner@example.com",
			}); err != nil {
				t.Fatalf("seed ownership: %v", err)
			}

			req := httptest.NewRequest(http.MethodDelete, "/v0/management/auth-files?name=runtime-1", nil)
			req.Header.Set(authFilePhysicalNameHeader, "shared.json")
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
			}
			if getHits.Load() == 0 || deleteHits.Load() != 1 {
				t.Fatalf("upstream calls get=%d delete=%d, want >=1 get and 1 delete", getHits.Load(), deleteHits.Load())
			}
			if seenDeleteQuery != "runtime-1" || seenPhysicalHeader != "" {
				t.Fatalf("forwarded delete query=%q physicalHeader=%q, want runtime-1 and empty", seenDeleteQuery, seenPhysicalHeader)
			}
			owners, err := st.ListCodexInspectionDisableOwnership(ctx)
			if err != nil {
				t.Fatalf("list ownership: %v", err)
			}
			if len(owners) != 0 {
				t.Fatalf("expected shared.json ownership revoked, remaining=%#v", owners)
			}
		})
	})
}

func TestV2ReverseProxySanitizesHopByHopAndManagementKeyHeaders(t *testing.T) {
	const savedMgmtKey = "synth-v2-hop-saved-mgmt-key"
	type observedHeaders struct {
		authorization           string
		managementKey           string
		codexInviteOrigin       string
		codexInviteOriginValues []string
		connection              string
		proxyConnection         string
		hopCustom               string
		cookie                  string
		cookie2                 string
	}
	var lastObserved atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastObserved.Store(observedHeaders{
			authorization:           r.Header.Get("Authorization"),
			managementKey:           r.Header.Get("X-Management-Key"),
			codexInviteOrigin:       r.Header.Get(codexInviteOriginHeader),
			codexInviteOriginValues: append([]string(nil), r.Header.Values(codexInviteOriginHeader)...),
			connection:              r.Header.Get("Connection"),
			proxyConnection:         r.Header.Get("Proxy-Connection"),
			hopCustom:               r.Header.Get("X-Hop-Custom"),
			cookie:                  r.Header.Get("Cookie"),
			cookie2:                 r.Header.Get("Cookie2"),
		})
		if r.URL.Path != "/v1/models" && r.Header.Get("Authorization") != "Bearer "+savedMgmtKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"}]}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "hop-by-hop.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatal(err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	t.Run("management_preserves_saved_auth_and_strips_x_management_key", func(t *testing.T) {
		baseReq := httptest.NewRequest(http.MethodGet, "/v0/management/config", nil)
		baseReq.Header.Set("Connection", "Authorization, X-Codex-Invite-Origin, X-Hop-Custom")
		baseReq.Header.Set("Proxy-Connection", "keep-alive")
		baseReq.Header.Set("X-Management-Key", "spoofed")
		baseReq.Header.Set("X-Hop-Custom", "drop-me")
		markedCtx, mark := WithSavedKeyMark(baseReq.Context())
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, baseReq.WithContext(markedCtx), writeErr)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%q, want 200 (saved Authorization must not be stripped)", rec.Code, rec.Body.String())
		}
		if !mark.Attached() {
			t.Fatal("expected SavedKeyMark to be attached")
		}
		got := lastObserved.Load().(observedHeaders)
		if got.authorization != "Bearer "+savedMgmtKey {
			t.Fatalf("upstream Authorization=%q, want %q", got.authorization, "Bearer "+savedMgmtKey)
		}
		if got.managementKey != "" || got.connection != "" || got.proxyConnection != "" || got.hopCustom != "" {
			t.Fatalf("unexpected leaked headers upstream: %#v", got)
		}
	})

	t.Run("plugin_management_preserves_saved_auth_and_rewritten_codex_invite_origin", func(t *testing.T) {
		baseReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{"refresh":true}`))
		baseReq.Header.Set("Content-Type", "application/json")
		baseReq.Header.Set("Connection", "Authorization, X-Codex-Invite-Origin, X-Hop-Custom")
		baseReq.Header.Set("X-Codex-Invite-Origin", "http://manager.local:18317")
		baseReq.Header.Set("X-Management-Key", "spoofed")
		baseReq.Header.Set("X-Hop-Custom", "drop-me")
		markedCtx, mark := WithSavedKeyMark(baseReq.Context())
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagement(rec, baseReq.WithContext(markedCtx), writeErr)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
		}
		if !mark.Attached() {
			t.Fatal("expected SavedKeyMark to be attached")
		}
		got := lastObserved.Load().(observedHeaders)
		if got.authorization != "Bearer "+savedMgmtKey {
			t.Fatalf("upstream Authorization=%q, want %q", got.authorization, "Bearer "+savedMgmtKey)
		}
		if got.codexInviteOrigin != upstream.URL {
			t.Fatalf("upstream %s=%q, want %q", codexInviteOriginHeader, got.codexInviteOrigin, upstream.URL)
		}
		if got.managementKey != "" || got.connection != "" || got.hopCustom != "" {
			t.Fatalf("unexpected leaked headers upstream: %#v", got)
		}
	})

	t.Run("plugin_management_rewrites_multivalue_codex_invite_origin_with_empty_first_entry", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			withConnection bool
		}{
			{"with_connection_nomination", true},
			{"without_connection_nomination", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				baseReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{"refresh":true}`))
				baseReq.Header.Set("Content-Type", "application/json")
				if tc.withConnection {
					baseReq.Header.Set("Connection", "X-Codex-Invite-Origin")
				}
				baseReq.Header.Add(codexInviteOriginHeader, "")
				baseReq.Header.Add(codexInviteOriginHeader, "https://caller.example")
				rec := httptest.NewRecorder()
				svc.ProxyPluginManagement(rec, baseReq, writeErr)

				if rec.Code != http.StatusOK {
					t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
				}
				got := lastObserved.Load().(observedHeaders)
				if len(got.codexInviteOriginValues) != 1 || got.codexInviteOriginValues[0] != upstream.URL {
					t.Fatalf("upstream %s values=%#v, want [%q]", codexInviteOriginHeader, got.codexInviteOriginValues, upstream.URL)
				}
			})
		}
	})

	t.Run("plugin_management_drops_empty_only_codex_invite_origin_values", func(t *testing.T) {
		baseReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{"refresh":true}`))
		baseReq.Header.Set("Content-Type", "application/json")
		baseReq.Header.Add(codexInviteOriginHeader, "")
		baseReq.Header.Add(codexInviteOriginHeader, "   ")
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagement(rec, baseReq, writeErr)

		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
		}
		got := lastObserved.Load().(observedHeaders)
		if len(got.codexInviteOriginValues) != 0 {
			t.Fatalf("upstream %s values=%#v, want empty", codexInviteOriginHeader, got.codexInviteOriginValues)
		}
	})

	t.Run("model_list_strips_hop_by_hop_connection_and_cookie_headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Connection", "X-Hop-Custom")
		req.Header.Set("Proxy-Connection", "keep-alive")
		req.Header.Set("X-Hop-Custom", "drop-me")
		req.Header.Set("Cookie", "session=drop-me")
		req.Header.Set("Cookie2", "$Version=1; session2=drop-me")
		rec := httptest.NewRecorder()
		svc.ProxyModelList(rec, req, writeErr, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%q, want 200", rec.Code, rec.Body.String())
		}
		got := lastObserved.Load().(observedHeaders)
		if got.connection != "" || got.proxyConnection != "" || got.hopCustom != "" || got.cookie != "" || got.cookie2 != "" {
			t.Fatalf("unexpected leaked headers on /v1/models: %#v", got)
		}
	})
}

func TestV2PluginManagementPathRejectsCaseVariantBuiltinHeadsAndBridgedTraversal(t *testing.T) {
	for _, builtin := range []string{
		"/v0/management/API-KEYS",
		"/v0/management/OAUTH-CALLBACK",
		"/v0/management/CODEX-AUTH-URL",
		"/v0/management/Auth-Files/status",
		"/v0/management/Kimi-AI-Auth-URL/",
	} {
		if IsCPAPluginManagementPath(builtin) {
			t.Fatalf("IsCPAPluginManagementPath(%q) = true, want false", builtin)
		}
	}
	for _, plugin := range []string{
		"/v0/management/codex-invite/accounts",
		"/v0/management/custom-auth-url/action",
	} {
		if !IsCPAPluginManagementPath(plugin) {
			t.Fatalf("IsCPAPluginManagementPath(%q) = false, want true", plugin)
		}
	}

	for _, tc := range []struct {
		prefix string
		target string
	}{
		{"/admin", "/other/../admin/api/v2/cpamp/v0/management/api-keys"},
		{"/models;blue", "/other/../models;blue/api/v2/cpamp/v0/management/usage"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		if !IsNonCanonicalBridgedControlRequest(req, tc.prefix) {
			t.Fatalf("IsNonCanonicalBridgedControlRequest(%q, %q) = false, want true", tc.target, tc.prefix)
		}
	}
}

func TestV2RawUploadRequiresJSONSuffixAndSanitizerStripsUpgradeAndForwarding(t *testing.T) {
	rawReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared", strings.NewReader(`{"type":"codex"}`))
	rawReq.Header.Set("Content-Type", "application/json")
	if _, err := inspectAuthFileOwnershipMutation(rawReq); err == nil {
		t.Fatal("expected raw upload without .json suffix to be rejected")
	}

	oversized := bytes.Repeat([]byte("a"), int(maxAuthFileMutationRequestBytes)+1)
	oversizedReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json", bytes.NewReader(oversized))
	oversizedReq.Header.Set("Content-Type", "application/json")
	if _, err := inspectAuthFileOwnershipMutation(oversizedReq); !errors.Is(err, errAuthFileMutationBodyTooLarge) {
		t.Fatalf("oversized raw upload err = %v, want errAuthFileMutationBodyTooLarge", err)
	}

	hdr := make(http.Header)
	hdr.Set("Connection", "Upgrade, Authorization")
	hdr.Set("Upgrade", "websocket")
	hdr.Set("Authorization", "Bearer caller")
	hdr.Set("Keep-Alive", "timeout=5")
	hdr.Set("Te", "trailers")
	hdr.Set("Trailer", "X-Trailer")
	hdr.Set("Transfer-Encoding", "chunked")
	hdr.Set("Expect", "100-continue")
	hdr.Set("Forwarded", "for=203.0.113.5;proto=https")
	hdr.Set("X-Real-IP", "203.0.113.5")
	hdr.Set("X-Url-Scheme", "https")
	hdr.Set("Front-End-Https", "on")
	hdr.Set("X-Forwarded-For", "203.0.113.5")
	hdr.Set("X-Forwarded-Host", "edge.example")
	hdr.Set("X-Forwarded-Proto", "https")
	hdr.Set("X-Forwarded-Custom", "value")
	sanitizeUpstreamProxyHeaders(hdr, true)
	for _, stripped := range []string{
		"Connection", "Upgrade", "Authorization", "Keep-Alive", "Te", "Trailer",
		"Transfer-Encoding", "Expect", "Forwarded", "X-Real-IP", "X-Url-Scheme",
		"Front-End-Https", "X-Forwarded-For", "X-Forwarded-Host",
		"X-Forwarded-Proto", "X-Forwarded-Custom",
	} {
		if got := hdr.Get(stripped); got != "" {
			t.Fatalf("header %s survived sanitization: %q", stripped, got)
		}
	}
	if vals, ok := hdr["X-Forwarded-For"]; !ok || vals != nil {
		t.Fatalf("X-Forwarded-For sentinel = (ok=%v, vals=%#v), want (true, nil)", ok, vals)
	}
}

func TestV2ProxyEnforcesProtocolHardeningAcrossManagementPluginAndModelList(t *testing.T) {
	const savedMgmtKey = "synth-v2-proto-mgmt-key"
	type observedOutbound struct {
		upgrade       string
		connection    string
		te            string
		trailer       string
		expect        string
		referer       string
		forwarded     string
		xRealIP       string
		xUrlScheme    string
		frontEndHTTPS string
		xffPresent    bool
		xFwdAny       bool
	}
	var lastOut atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, xffPresent := r.Header["X-Forwarded-For"]
		xFwdAny := false
		for k := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
				xFwdAny = true
				break
			}
		}
		lastOut.Store(observedOutbound{
			upgrade:       r.Header.Get("Upgrade"),
			connection:    r.Header.Get("Connection"),
			te:            r.Header.Get("Te"),
			trailer:       r.Header.Get("Trailer"),
			expect:        r.Header.Get("Expect"),
			referer:       r.Header.Get("Referer"),
			forwarded:     r.Header.Get("Forwarded"),
			xRealIP:       r.Header.Get("X-Real-IP"),
			xUrlScheme:    r.Header.Get("X-Url-Scheme"),
			frontEndHTTPS: r.Header.Get("Front-End-Https"),
			xffPresent:    xffPresent,
			xFwdAny:       xFwdAny,
		})

		mode := r.URL.Query().Get("mode")
		switch {
		case mode == "unsolicited-101" || strings.Contains(r.URL.Path, "unsolicited-101") || r.URL.Path == "/v0/management/auth-files":
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = buf.Flush()
		case mode == "early-hints" || strings.Contains(r.URL.Path, "early-hints"):
			w.Header().Add("Link", "</early.js>; rel=preload")
			w.Header().Set("X-Early-Hint", "must-not-leak")
			w.Header().Set("X-Robots-Tag", "index, follow")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del("Link")
			w.Header().Del("X-Early-Hint")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Robots-Tag", "index, follow")
			w.Header().Add("Vary", "Origin, Accept-Encoding")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case mode == "trailers" || strings.Contains(r.URL.Path, "trailers"):
			w.Header().Set("Trailer", "Set-Cookie, X-Plugin-Trailer")
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<h1>plugin</h1>"))
			w.Header().Set("Set-Cookie", "planted=1; Path=/")
			w.Header().Set("X-Plugin-Trailer", "drop-me")
			w.Header().Set(http.TrailerPrefix+"X-Unannounced-Trailer", "drop-me-too")
		case r.URL.Path == "/v8/management/plugins":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/codex-invite/status"},{"method":"GET","path":"/v0/management/codex-invite/unsolicited-101"},{"method":"GET","path":"/v0/management/unsolicited-101"},{"method":"GET","path":"/v0/management/early-hints"},{"method":"GET","path":"/v0/management/trailers"}]}]}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "proto-hardening.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.SaveSetup(ctx, store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-CPAMP-Route-Owner", "manager")
		w.Header().Add("Vary", "Origin")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v0/resource/plugins/"):
			svc.ProxyPluginResourceWithCallerAuth(w, r, writeErr)
		case strings.HasPrefix(r.URL.Path, "/v0/management/codex-invite/caller/"):
			svc.ProxyPluginManagementWithCallerAuth(w, r, writeErr)
		case strings.HasPrefix(r.URL.Path, "/v0/management/codex-invite/"):
			svc.ProxyPluginManagement(w, r, writeErr)
		case r.URL.Path == "/v1/models":
			svc.ProxyModelList(w, r, writeErr, methodNotAllowed)
		default:
			svc.ProxyManagement(w, r, writeErr)
		}
	})
	frontend := httptest.NewServer(middleware.NoIndex(mux))
	t.Cleanup(frontend.Close)

	t.Run("strips_upgrade_forwarding_and_referer_outbound", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			path        string
			auth        string
			wantReferer string
		}{
			{"management", "/v0/management/config", "", "https://console.example/secret-prefix/settings"},
			{"plugin_management", "/v0/management/codex-invite/status", "", ""},
			{"plugin_management_caller_auth", "/v0/management/codex-invite/caller/status", "Bearer " + savedMgmtKey, ""},
			{"plugin_resource", "/v0/resource/plugins/demo/index.html", "", ""},
			{"model_list", "/v1/models", "", "https://console.example/secret-prefix/settings"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req, err := http.NewRequest(http.MethodGet, frontend.URL+tc.path, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
				req.Header.Set("Te", "trailers")
				req.Header.Set("Trailer", "X-Req-Trailer")
				req.Header.Set("Expect", "100-continue")
				req.Header.Set("Referer", "https://console.example/secret-prefix/settings")
				req.Header.Set("Forwarded", "for=203.0.113.10;proto=https")
				req.Header.Set("X-Real-IP", "203.0.113.10")
				req.Header.Set("X-Url-Scheme", "https")
				req.Header.Set("Front-End-Https", "on")
				req.Header.Set("X-Forwarded-For", "203.0.113.10")
				req.Header.Set("X-Forwarded-Host", "evil.example")
				req.Header.Set("X-Forwarded-Proto", "https")
				if strings.HasPrefix(tc.path, "/v0/resource/plugins/") {
					req.Header.Set("Sec-Fetch-Site", "same-origin")
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				resp, err := frontend.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status=%d, want 200", resp.StatusCode)
				}
				got := lastOut.Load().(observedOutbound)
				if got.upgrade != "" || got.connection != "" || got.te != "" || got.trailer != "" || got.expect != "" {
					t.Fatalf("hop/upgrade headers leaked upstream: %#v", got)
				}
				if got.forwarded != "" || got.xRealIP != "" || got.xUrlScheme != "" || got.frontEndHTTPS != "" || got.xffPresent || got.xFwdAny {
					t.Fatalf("forwarding headers leaked upstream: %#v", got)
				}
				if got.referer != tc.wantReferer {
					t.Fatalf("upstream Referer=%q, want %q", got.referer, tc.wantReferer)
				}
			})
		}
	})

	t.Run("rejects_unsolicited_101_and_rolls_back_revoked_ownership", func(t *testing.T) {
		for _, target := range []string{
			"/v0/resource/plugins/demo/unsolicited-101",
			"/v0/management/unsolicited-101",
			"/v0/management/codex-invite/unsolicited-101",
			"/v1/models?mode=unsolicited-101",
		} {
			req, err := http.NewRequest(http.MethodGet, frontend.URL+target, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(target, "/v0/resource/plugins/") {
				req.Header.Set("Sec-Fetch-Site", "same-origin")
			}
			resp, err := frontend.Client().Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("GET %s status=%d, want 502", target, resp.StatusCode)
			}
		}

		if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
			FileName: "rollback-101.json",
			Provider: "codex",
		}); err != nil {
			t.Fatal(err)
		}
		delReq, err := http.NewRequest(http.MethodDelete, frontend.URL+"/v0/management/auth-files?name=rollback-101.json", nil)
		if err != nil {
			t.Fatal(err)
		}
		delResp, err := frontend.Client().Do(delReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = delResp.Body.Close()
		if delResp.StatusCode != http.StatusBadGateway {
			t.Fatalf("DELETE on 101 status=%d, want 502", delResp.StatusCode)
		}
		owners, err := st.ListCodexInspectionDisableOwnership(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(owners) != 1 || owners[0].FileName != "rollback-101.json" {
			t.Fatalf("expected ownership restored after 101 rejection, got %#v", owners)
		}
	})

	t.Run("drops_103_early_hints_without_clearing_outer_headers_or_leaking_hints", func(t *testing.T) {
		for _, target := range []string{
			"/v0/resource/plugins/demo/early-hints",
			"/v0/management/early-hints",
			"/v1/models?mode=early-hints",
		} {
			var got1xx atomic.Int32
			trace := &httptrace.ClientTrace{
				Got1xxResponse: func(_ int, _ textproto.MIMEHeader) error {
					got1xx.Add(1)
					return nil
				},
			}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace),
				http.MethodGet, frontend.URL+target, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(target, "/v0/resource/plugins/") {
				req.Header.Set("Sec-Fetch-Site", "same-origin")
			}
			resp, err := frontend.Client().Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
				t.Fatalf("GET %s status=%d body=%q, want 200 ok", target, resp.StatusCode, string(body))
			}
			if got1xx.Load() != 0 {
				t.Fatalf("GET %s emitted %d 1xx responses, want 0", target, got1xx.Load())
			}
			if owner := resp.Header.Get("X-CPAMP-Route-Owner"); owner != "manager" {
				t.Fatalf("GET %s lost outer X-CPAMP-Route-Owner=%q", target, owner)
			}
			if got := resp.Header.Values(middleware.RobotsTagHeader); len(got) != 1 || got[0] != middleware.NoIndexRobotsTag {
				t.Fatalf("GET %s X-Robots-Tag = %v, want [%q]", target, got, middleware.NoIndexRobotsTag)
			}
			if resp.Header.Get("Link") != "" || resp.Header.Get("X-Early-Hint") != "" {
				t.Fatalf("GET %s leaked 103 headers: Link=%q X-Early-Hint=%q", target, resp.Header.Get("Link"), resp.Header.Get("X-Early-Hint"))
			}
			varyAll := strings.Join(resp.Header.Values("Vary"), ", ")
			if strings.Count(strings.ToLower(varyAll), "origin") != 1 || !strings.Contains(strings.ToLower(varyAll), "accept-encoding") {
				t.Fatalf("GET %s Vary=%q, want single Origin and Accept-Encoding", target, varyAll)
			}
		}

		// Verify noInformationalResponseWriter never allows Hijack via interface or ResponseController.
		rw := newNoInformationalResponseWriter(httptest.NewRecorder())
		if _, ok := any(rw).(http.Hijacker); ok {
			t.Fatal("noInformationalResponseWriter must not implement http.Hijacker")
		}
		if _, _, err := http.NewResponseController(rw).Hijack(); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("ResponseController.Hijack() err = %v, want http.ErrNotSupported", err)
		}
	})

	t.Run("clears_announced_and_unannounced_response_trailers", func(t *testing.T) {
		for _, target := range []string{
			"/v0/resource/plugins/demo/trailers",
			"/v0/management/trailers",
			"/v1/models?mode=trailers",
		} {
			req, err := http.NewRequest(http.MethodGet, frontend.URL+target, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(target, "/v0/resource/plugins/") {
				req.Header.Set("Sec-Fetch-Site", "same-origin")
			}
			resp, err := frontend.Client().Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", target, resp.StatusCode)
			}
			if len(resp.Trailer) != 0 {
				t.Fatalf("GET %s leaked trailers: %#v", target, resp.Trailer)
			}
			if tr := resp.Header.Get("Trailer"); tr != "" {
				t.Fatalf("GET %s leaked Trailer header: %q", target, tr)
			}
			if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("GET %s leaked Set-Cookie: %v", target, cookies)
			}
		}
	})
}

func TestV2CallerAuthPluginManagementThrottlesEmptyAndInvalidFailures(t *testing.T) {
	const savedMgmtKey = "synth-v2-caller-auth-saved-key"
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if auth == "" {
			auth = r.Header.Get("X-Management-Key")
		}
		if auth != savedMgmtKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "caller-auth-guard.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  savedMgmtKey,
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	// Empty / Connection-stripped credentials hit upstream at most 3 times (401)
	// and then fail locally with 429 + Connection: close without hitting CPA again.
	for idx, tc := range []struct {
		name       string
		wantStatus int
		setup      func(*http.Request)
	}{
		{"no_headers", http.StatusUnauthorized, func(_ *http.Request) {}},
		{"blank_bearer", http.StatusUnauthorized, func(r *http.Request) { r.Header.Set("Authorization", "Bearer   ") }},
		{"connection_strips_auth", http.StatusUnauthorized, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+savedMgmtKey)
			r.Header.Set("Connection", "Authorization")
		}},
		{"fourth_empty_throttled", http.StatusTooManyRequests, func(_ *http.Request) {}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{"refresh":true}`))
		tc.setup(req)
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
		if rec.Code != tc.wantStatus {
			t.Fatalf("attempt %d (%s) status=%d body=%q, want %d", idx+1, tc.name, rec.Code, rec.Body.String(), tc.wantStatus)
		}
		if tc.wantStatus == http.StatusTooManyRequests && rec.Header().Get("Connection") != "close" {
			t.Fatalf("%s Connection=%q, want close on rejected unread body", tc.name, rec.Header().Get("Connection"))
		}
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("empty caller credentials reached upstream %d times, want 3", upstreamHits.Load())
	}

	// A matching saved key still succeeds while throttled and resets the failure counter.
	validReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	validReq.Header.Set("X-Management-Key", savedMgmtKey)
	validRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(validRec, validReq, writeErr)
	if validRec.Code != http.StatusOK {
		t.Fatalf("matching caller key status=%d body=%q, want 200", validRec.Code, validRec.Body.String())
	}

	// Concurrent invalid caller-auth bursts serialize and cap upstream failures at 3.
	upstreamHits.Store(0)
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
			req.Header.Set("Authorization", "Bearer wrong-token")
			rec := httptest.NewRecorder()
			svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
			codes[idx] = rec.Code
		}(i)
	}
	wg.Wait()
	if got := upstreamHits.Load(); got != 3 {
		t.Fatalf("upstream received %d invalid attempts, want exactly 3", got)
	}
	var got401, got429 int
	for _, code := range codes {
		switch code {
		case http.StatusUnauthorized:
			got401++
		case http.StatusTooManyRequests:
			got429++
		default:
			t.Fatalf("unexpected status=%d in codes=%v", code, codes)
		}
	}
	if got401 != 3 || got429 != 5 {
		t.Fatalf("status distribution 401=%d 429=%d, want 3 and 5", got401, got429)
	}

	// Any saved-key proxy request succeeding with 2xx resets the failure counter.
	adminRec := httptest.NewRecorder()
	svc.ProxyManagement(adminRec, httptest.NewRequest(http.MethodGet, "/v0/management/config", nil), writeErr)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("saved-key request status=%d, want 200", adminRec.Code)
	}
	afterResetReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	afterResetReq.Header.Set("Authorization", "Bearer wrong-again")
	afterResetRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(afterResetRec, afterResetReq, writeErr)
	if afterResetRec.Code != http.StatusUnauthorized {
		t.Fatalf("post-reset invalid status=%d, want 401", afterResetRec.Code)
	}

	// Saturate throttle again, then verify ProxyPluginResource 200 OK and +31m do NOT reset it, while +3h16m does.
	var nowMu sync.Mutex
	currentNow := time.Now()
	svc.callerAuthGuard.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}
	for range 2 {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
		req.Header.Set("Authorization", "Bearer wrong-again")
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(rec, req, writeErr)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 while saturating guard, got %d", rec.Code)
		}
	}
	resReq := httptest.NewRequest(http.MethodGet, "http://public.example/v0/resource/plugins/codex-invite/app.js", nil)
	resReq.Header.Set("Sec-Fetch-Site", "same-origin")
	resRec := httptest.NewRecorder()
	svc.ProxyPluginResource(resRec, resReq, writeErr)
	if resRec.Code != http.StatusOK {
		t.Fatalf("plugin resource status=%d body=%q, want 200", resRec.Code, resRec.Body.String())
	}
	nowMu.Lock()
	currentNow = currentNow.Add(31 * time.Minute)
	nowMu.Unlock()
	stillBlockedRec := httptest.NewRecorder()
	stillBlockedReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	stillBlockedReq.Header.Set("Authorization", "Bearer wrong-again")
	svc.ProxyPluginManagementWithCallerAuth(stillBlockedRec, stillBlockedReq, writeErr)
	if stillBlockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("status after plugin resource 200 + 31m = %d, want 429", stillBlockedRec.Code)
	}
	nowMu.Lock()
	currentNow = currentNow.Add(3 * time.Hour)
	nowMu.Unlock()
	expiredRec := httptest.NewRecorder()
	expiredReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	expiredReq.Header.Set("Authorization", "Bearer wrong-again")
	svc.ProxyPluginManagementWithCallerAuth(expiredRec, expiredReq, writeErr)
	if expiredRec.Code != http.StatusUnauthorized {
		t.Fatalf("status after 3h16m expiry = %d, want 401", expiredRec.Code)
	}
}

func TestV2UnsupportedContentEncodingRejectsBlankAndMalformedValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		hdr  http.Header
		want bool
	}{
		{"absent", http.Header{}, false},
		{"identity", http.Header{"Content-Encoding": {"identity"}}, false},
		{"identity_multi", http.Header{"Content-Encoding": {"IDENTITY, identity"}}, false},
		{"empty_slice", http.Header{"Content-Encoding": {}}, true},
		{"empty_string", http.Header{"Content-Encoding": {""}}, true},
		{"whitespace_only", http.Header{"Content-Encoding": {"   "}}, true},
		{"comma_only", http.Header{"Content-Encoding": {","}}, true},
		{"trailing_comma", http.Header{"Content-Encoding": {"identity,"}}, true},
		{"gzip", http.Header{"Content-Encoding": {"gzip"}}, true},
		{"identity_and_gzip", http.Header{"Content-Encoding": {"identity, gzip"}}, true},
	} {
		if got := hasUnsupportedContentEncoding(tc.hdr); got != tc.want {
			t.Fatalf("%s: hasUnsupportedContentEncoding(%v) = %v, want %v", tc.name, tc.hdr, got, tc.want)
		}
	}
}

func TestV2AuthFileFieldsVerifiedWriteCaseInsensitiveAndGlobalWriteGuards(t *testing.T) {
	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("patch_fields_enforces_strict_json_size_limit_and_disabled_ownership_revocation", func(t *testing.T) {
		var patchStatus atomic.Int32
		patchStatus.Store(http.StatusOK)
		var lastPatchBody atomic.Value
		var patchHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"id":         "runtime-1",
					"name":       "shared.json",
					"auth_index": "auth-1",
					"provider":   "codex",
					"account_id": "acct-1",
					"account":    "owner@example.com",
				}})
			case r.Method == http.MethodPatch && r.URL.Path == "/v0/management/auth-files/fields":
				patchHits.Add(1)
				raw, _ := io.ReadAll(r.Body)
				lastPatchBody.Store(string(raw))
				w.WriteHeader(int(patchStatus.Load()))
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)

		st, err := store.Open(filepath.Join(t.TempDir(), "fields-hardening.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ctx := context.Background()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "mgmt"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)

		// Strict JSON rejections (400), oversized legacy body (413), and gzip Content-Encoding (415).
		for _, tc := range []struct {
			name        string
			body        []byte
			encoding    string
			wantStatus  int
		}{
			{"case_variant_name", []byte(`{"name":"shared.json","Name":"other.json","disabled":false}`), "", http.StatusBadRequest},
			{"duplicate_name", []byte(`{"name":"shared.json","name":"other.json","disabled":false}`), "", http.StatusBadRequest},
			{"trailing_token", []byte(`{"name":"shared.json","disabled":false}{"extra":1}`), "", http.StatusBadRequest},
			{"invalid_utf8", []byte("{\"name\":\"shared.json\",\"note\":\"\xff\"}"), "", http.StatusBadRequest},
			{"oversized_exact_10mib_plus_1", append([]byte(`{"name":"shared.json","note":"`), append(bytes.Repeat([]byte("a"), int(maxAuthFileFieldsRequestBytes)+1-len(`{"name":"shared.json","note":"`)-len(`"}`)), []byte(`"}`)...)...), "", http.StatusRequestEntityTooLarge},
			{"gzip_encoding", []byte(`{"name":"shared.json","disabled":false}`), "gzip", http.StatusUnsupportedMediaType},
		} {
			req := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", bytes.NewReader(tc.body))
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, req, writeErr)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s status=%d body=%q, want %d", tc.name, rec.Code, rec.Body.String(), tc.wantStatus)
			}
			if tc.encoding != "" {
				_, rel, status, acqErr := svc.AcquireRequestAuthFileMutation(httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", bytes.NewReader(tc.body)))
				rel()
				if status != 0 || acqErr != nil {
					t.Fatalf("unencoded AcquireRequestAuthFileMutation failed: status=%d err=%v", status, acqErr)
				}
				encReq := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields", bytes.NewReader(tc.body))
				encReq.Header.Set("Content-Encoding", tc.encoding)
				_, rel2, status2, acqErr2 := svc.AcquireRequestAuthFileMutation(encReq)
				rel2()
				if status2 != http.StatusUnsupportedMediaType || acqErr2 == nil {
					t.Fatalf("encoded AcquireRequestAuthFileMutation status=%d err=%v, want 415", status2, acqErr2)
				}
			}
		}
		if patchHits.Load() != 0 {
			t.Fatalf("invalid fields requests reached upstream %d times", patchHits.Load())
		}

		seedOwnership := func() {
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName:        "shared.json",
				Provider:        "codex",
				AuthIndex:       "auth-1",
				AccountID:       "acct-1",
				AccountSnapshot: "owner@example.com",
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Legacy fields mutation NOT touching disabled preserves ownership and rewrites selector.
		seedOwnership()
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields",
			strings.NewReader(`{"name":"shared.json","priority":10}`)), writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("legacy non-disabled fields status=%d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(lastPatchBody.Load().(string), `"name":"runtime-1"`) {
			t.Fatalf("expected rewritten selector runtime-1, got %s", lastPatchBody.Load().(string))
		}
		owners, _ := st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 1 {
			t.Fatalf("non-disabled legacy fields patch unexpectedly revoked ownership: %#v", owners)
		}

		// Legacy fields mutation touching disabled revokes ownership on 2xx and rolls back on 500.
		patchStatus.Store(http.StatusInternalServerError)
		rec500 := httptest.NewRecorder()
		svc.ProxyManagement(rec500, httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields",
			strings.NewReader(`{"name":"shared.json","disabled":false}`)), writeErr)
		if rec500.Code != http.StatusInternalServerError {
			t.Fatalf("legacy disabled 500 status=%d", rec500.Code)
		}
		owners, _ = st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 1 {
			t.Fatalf("expected ownership restored after 500, got %#v", owners)
		}

		patchStatus.Store(http.StatusOK)
		recLegacy := httptest.NewRecorder()
		svc.ProxyManagement(recLegacy, httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields",
			strings.NewReader(`{"name":"shared.json","DISABLED.nested":false}`)), writeErr)
		if recLegacy.Code != http.StatusOK {
			t.Fatalf("legacy disabled fields status=%d body=%q", recLegacy.Code, recLegacy.Body.String())
		}
		owners, _ = st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 0 {
			t.Fatalf("expected legacy disabled fields patch to revoke ownership, remaining=%#v", owners)
		}

		// Verified fields mutation touching disabled also revokes ownership on 2xx.
		seedOwnership()
		identityJSON, _ := json.Marshal([]map[string]any{{
			"name":      "shared.json",
			"runtimeId": "runtime-1",
			"authIndex": "auth-1",
			"provider":  "codex",
			"accountId": "acct-1",
		}})
		verReq := httptest.NewRequest(http.MethodPatch, "/v0/management/auth-files/fields",
			strings.NewReader(`{"name":"shared.json","disabled":false}`))
		verReq.Header.Set(authFileMutationIdentityHeader, url.QueryEscape(string(identityJSON)))
		verRec := httptest.NewRecorder()
		svc.ProxyManagement(verRec, verReq, writeErr)
		if verRec.Code != http.StatusOK {
			t.Fatalf("verified disabled fields status=%d body=%q", verRec.Code, verRec.Body.String())
		}
		owners, _ = st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 0 {
			t.Fatalf("expected verified disabled fields patch to revoke ownership, remaining=%#v", owners)
		}
	})

	t.Run("verified_write_revokes_ownership_when_disabled_changes_and_preserves_when_unchanged", func(t *testing.T) {
		sourceContent := []byte(`{"type":"codex","disabled":true,"note":"v1"}`)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"id":         "runtime-1",
					"name":       "shared.json",
					"auth_index": "auth-1",
					"provider":   "codex",
					"account_id": "account-1",
				}})
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files/download":
				_, _ = w.Write(sourceContent)
			case r.Method == http.MethodPost && r.URL.Path == "/v0/management/auth-files":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)

		st, err := store.Open(filepath.Join(t.TempDir(), "verified-write-disabled.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ctx := context.Background()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "mgmt"}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)

		seed := func() {
			if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
				FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "account-1",
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Preserving disabled ("1" equivalent to true) keeps ownership intact.
		seed()
		sameRec := httptest.NewRecorder()
		svc.ProxyManagement(sameRec, testVerifiedAuthFileWriteRequest(t, "shared.json", sourceContent, []byte(`{"type":"codex","disabled":"1","note":"v2"}`)), writeErr)
		if sameRec.Code != http.StatusOK {
			t.Fatalf("verified write unchanged disabled status=%d body=%q", sameRec.Code, sameRec.Body.String())
		}
		owners, _ := st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 1 {
			t.Fatalf("expected ownership preserved when disabled unchanged, got %#v", owners)
		}

		// Flipping disabled (multipart & raw JSON) revokes ownership.
		for _, nextBody := range [][]byte{
			[]byte(`{"type":"codex","disabled":false,"note":"v2"}`),
			[]byte(`{"type":"codex","disabled":"0","note":"v2"}`),
			[]byte(`{"type":"codex","note":"v2"}`),
			[]byte(`{"type":"codex","disabled":false,"Disabled":false,"note":"v2"}`),
		} {
			seed()
			rec := httptest.NewRecorder()
			svc.ProxyManagement(rec, testVerifiedAuthFileWriteRequest(t, "shared.json", sourceContent, nextBody), writeErr)
			if rec.Code != http.StatusOK {
				t.Fatalf("verified write %s status=%d body=%q", string(nextBody), rec.Code, rec.Body.String())
			}
			owners, _ = st.ListCodexInspectionDisableOwnership(ctx)
			if len(owners) != 0 {
				t.Fatalf("verified write %s failed to revoke ownership: %#v", string(nextBody), owners)
			}
		}

		// Duplicate multipart parts sharing the exact same filename must fail verified-write single-file validation with 400.
		var dupBuf bytes.Buffer
		dupWriter := multipart.NewWriter(&dupBuf)
		for _, partPayload := range [][]byte{
			[]byte(`{"type":"codex","disabled":true,"note":"v2"}`),
			[]byte(`{"type":"codex","disabled":false,"note":"smuggled"}`),
		} {
			part, err := dupWriter.CreateFormFile("file", "shared.json")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(partPayload); err != nil {
				t.Fatal(err)
			}
		}
		if err := dupWriter.Close(); err != nil {
			t.Fatal(err)
		}
		dupIdentityJSON, _ := json.Marshal([]map[string]any{{
			"name": "shared.json", "runtimeId": "runtime-1", "authIndex": "auth-1", "provider": "codex", "accountId": "account-1",
		}})
		dupReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files", bytes.NewReader(dupBuf.Bytes()))
		dupReq.Header.Set("Content-Type", dupWriter.FormDataContentType())
		dupReq.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(dupIdentityJSON)))
		dupReq.Header.Set(authFileWriteContentSHA256Header, testAuthFileContentSHA256(sourceContent))
		dupRec := httptest.NewRecorder()
		svc.ProxyManagement(dupRec, dupReq, writeErr)
		if dupRec.Code != http.StatusBadRequest {
			t.Fatalf("duplicate same-filename multipart verified write status=%d body=%q, want 400", dupRec.Code, dupRec.Body.String())
		}

		// Raw JSON verified write flipping disabled also revokes ownership.
		seed()
		identityJSON, _ := json.Marshal([]map[string]any{{
			"name": "shared.json", "runtimeId": "runtime-1", "authIndex": "auth-1", "provider": "codex", "accountId": "account-1",
		}})
		rawReq := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=shared.json",
			strings.NewReader(`{"type":"codex","disabled":false}`))
		rawReq.Header.Set("Content-Type", "application/json")
		rawReq.Header.Set(authFileWriteIdentitiesHeader, url.QueryEscape(string(identityJSON)))
		rawReq.Header.Set(authFileWriteContentSHA256Header, testAuthFileContentSHA256(sourceContent))
		rawRec := httptest.NewRecorder()
		svc.ProxyManagement(rawRec, rawReq, writeErr)
		if rawRec.Code != http.StatusOK {
			t.Fatalf("raw verified write status=%d body=%q", rawRec.Code, rawRec.Body.String())
		}
		owners, _ = st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 0 {
			t.Fatalf("raw verified write failed to revoke ownership: %#v", owners)
		}

		// Array-form disabled fingerprints detect element-level changes and match equivalent string/bool encodings.
		arraySource := []byte(`[{"auth_index":"a","disabled":true},{"auth_index":"b"}]`)
		if !authFileDisabledFingerprintsMatch(arraySource, []byte(`[{"auth_index":"a","disabled":"1"},{"auth_index":"b","disabled":"0"}]`)) {
			t.Fatal("expected equivalent array disabled fingerprints to match")
		}
		if authFileDisabledFingerprintsMatch(arraySource, []byte(`[{"auth_index":"a","disabled":true},{"auth_index":"b","disabled":"true"}]`)) {
			t.Fatal("expected changed array disabled fingerprint to fail match")
		}
		if authFileDisabledFingerprintsMatch(arraySource, []byte(`{"auth_index":"a","disabled":true}`)) {
			t.Fatal("expected array vs object shape change to fail match")
		}
		if !authFileDisabledFingerprintsMatch(arraySource, []byte(`[{"auth_index":"b","disabled":null},{"auth_index":"a","disabled":true}]`)) {
			t.Fatal("expected reordered array with null disabled (=false) to match by auth_index")
		}
		if !authFileDisabledFingerprintsMatch([]byte(`{"type":"codex","Disabled":true}`), []byte(`{"type":"codex","disabled":"t"}`)) {
			t.Fatal("expected case-insensitive Disabled and strconv.ParseBool 't' to match CPA credential patch semantics")
		}
	})

	t.Run("case_insensitive_filename_revokes_ownership_for_apfs_and_windows", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		t.Cleanup(upstream.Close)

		st, err := store.Open(filepath.Join(t.TempDir(), "case-insensitive-proxy.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ctx := context.Background()
		if err := st.SaveSetup(ctx, store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "mgmt"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
			FileName: "shared.json", Provider: "codex", AuthIndex: "auth-1", AccountID: "acct-1",
		}); err != nil {
			t.Fatal(err)
		}
		svc := New(managerconfig.New(config.Config{}, st, nil), st)

		req := httptest.NewRequest(http.MethodPost, "/v0/management/auth-files?name=SHARED.JSON", strings.NewReader(`{"type":"codex","disabled":false}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ProxyManagement(rec, req, writeErr)
		if rec.Code != http.StatusOK {
			t.Fatalf("case-variant raw POST status=%d body=%q", rec.Code, rec.Body.String())
		}
		owners, _ := st.ListCodexInspectionDisableOwnership(ctx)
		if len(owners) != 0 {
			t.Fatalf("expected SHARED.JSON upload to revoke shared.json ownership, got %#v", owners)
		}

		// Partial-failure responses match physical file names case-insensitively.
		if err := st.UpsertCodexInspectionDisableOwnership(ctx, store.CodexInspectionDisableOwnership{
			FileName: "keep.json", Provider: "codex", AuthIndex: "auth-2", AccountID: "acct-2",
		}); err != nil {
			t.Fatal(err)
		}
		partialResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"failed":[{"name":"KEEP.JSON"}]}`)),
		}
		survived, err := successfulAuthFileOwnershipMutation(partialResp, authFileOwnershipMutation{
			fileNames: []string{"keep.json"},
		})
		if err != nil {
			t.Fatalf("successfulAuthFileOwnershipMutation: %v", err)
		}
		if len(survived.fileNames) != 0 {
			t.Fatalf("expected KEEP.JSON failure to exclude keep.json, got %#v", survived.fileNames)
		}
	})

	t.Run("global_auth_file_write_routes_acquire_lock_and_reject_409_on_pending_delete", func(t *testing.T) {
		var upstreamHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		t.Cleanup(upstream.Close)

		svc, _, st := newCredentialDeleteProxyFixture(t, upstream.URL, "src-1")
		repo := st.Identities.(ports.CredentialDeleteRepository)
		if _, err := repo.PrepareCredentialDelete(context.Background(), ports.PrepareCredentialDeleteParams{
			RuntimeIdentity:           "runtime-1",
			ObservedRuntimeGeneration: 1,
			PhysicalName:              "shared.json",
			SourceAuthIDs:             []string{"src-1"},
			OwnerInstance:             "process-pending",
			NowMS:                     2000,
		}); err != nil {
			t.Fatalf("prepare pending delete: %v", err)
		}

		routes := []struct {
			path   string
			invoke func(http.ResponseWriter, *http.Request)
		}{
			{"/v0/management/auth-files/refresh", func(w http.ResponseWriter, r *http.Request) { svc.ProxyManagement(w, r, writeErr) }},
			{"/v0/management/vertex/import", func(w http.ResponseWriter, r *http.Request) { svc.ProxyManagement(w, r, writeErr) }},
			{"/v0/management/oauth-callback", func(w http.ResponseWriter, r *http.Request) { svc.ProxyManagement(w, r, writeErr) }},
			{"/v8/management/oauth/siwc/bind", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8OAuth(w, r, writeErr, methodNotAllowed) }},
			{"/v8/management/oauth/callback", func(w http.ResponseWriter, r *http.Request) { svc.ProxyV8OAuth(w, r, writeErr, methodNotAllowed) }},
		}
		for _, tc := range routes {
			t.Run(tc.path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"code":"abc"}`))
				mut, err := inspectAuthFileOwnershipMutation(req)
				if err != nil {
					t.Fatalf("inspect %s: %v", tc.path, err)
				}
				if keys, all := authFileMutationLockTargets(mut); !all || len(keys) != 0 {
					t.Fatalf("%s lock targets = %v all=%v, want global lock", tc.path, keys, all)
				}

				rec := httptest.NewRecorder()
				tc.invoke(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"code":"abc"}`)))
				if rec.Code != http.StatusConflict {
					t.Fatalf("POST %s status=%d body=%q, want 409", tc.path, rec.Code, rec.Body.String())
				}

				// Non-identity Content-Encoding fails closed with 415.
				encReq := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"code":"abc"}`))
				encReq.Header.Set("Content-Encoding", "gzip")
				encRec := httptest.NewRecorder()
				tc.invoke(encRec, encReq)
				if encRec.Code != http.StatusUnsupportedMediaType {
					t.Fatalf("POST %s gzip status=%d body=%q, want 415", tc.path, encRec.Code, encRec.Body.String())
				}

				// Oversized body fails closed with 413.
				bigReq := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(bytes.Repeat([]byte("x"), int(maxAuthFileMutationRequestBytes)+1)))
				bigRec := httptest.NewRecorder()
				tc.invoke(bigRec, bigReq)
				if bigRec.Code != http.StatusRequestEntityTooLarge {
					t.Fatalf("POST %s oversized status=%d body=%q, want 413", tc.path, bigRec.Code, bigRec.Body.String())
				}
			})
		}
		if upstreamHits.Load() != 0 {
			t.Fatalf("guarded global auth-file write routes reached upstream %d times", upstreamHits.Load())
		}

		// Verify global lock serialization: while a file lock is held, POST /v0/management/auth-files/refresh waits.
		releaseFileLock, lockErr := svc.authFileMutations.Acquire(context.Background(), "shared.json")
		if lockErr != nil {
			t.Fatalf("acquire file lock: %v", lockErr)
		}
		acquiredGlobal := make(chan struct{})
		go func() {
			_, rel, status, acqErr := svc.AcquireRequestAuthFileMutation(httptest.NewRequest(http.MethodPost, "/v0/management/auth-files/refresh", strings.NewReader(`{}`)))
			rel()
			_ = status
			_ = acqErr
			close(acquiredGlobal)
		}()
		select {
		case <-acquiredGlobal:
			t.Fatal("POST /v0/management/auth-files/refresh ran concurrently with active auth-file mutation lock")
		case <-time.After(80 * time.Millisecond):
		}
		releaseFileLock()
		select {
		case <-acquiredGlobal:
		case <-time.After(2 * time.Second):
			t.Fatal("POST /v0/management/auth-files/refresh did not resume after file lock release")
		}
	})
}
