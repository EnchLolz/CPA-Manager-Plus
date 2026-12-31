package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshstrategy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// pluginProxyFixture wires a completed managed installation whose saved CPA
// management key is known to the test, so every assertion can prove whether the
// saved key did or did not reach the upstream.
type pluginProxyFixture struct {
	service *Service
	// upstreamAuthorizations records the Authorization header of every upstream
	// request in order.
	upstreamAuthorizations *[]string
	upstreamPaths          *[]string
}

func newPluginProxyFixture(t *testing.T, handler http.HandlerFunc) pluginProxyFixture {
	t.Helper()
	const managementKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	authorizations := &[]string{}
	paths := &[]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*authorizations = append(*authorizations, r.Header.Get("Authorization"))
		*paths = append(*paths, r.URL.Path)
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	baseURL := strings.TrimRight(upstream.URL, "/")

	path := filepath.Join(t.TempDir(), "manager.sqlite")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	fresh := freshstore.New(db)
	id := bootstrap.FreshIdentity{AdmissionID: "admission", InstallationID: "installation", Generation: "generation", OperationID: "operation", DatabasePath: path}
	admin, err := security.NewAdminCredential("Cpamp_Plugin_Isolation_Admin_518204", "host")
	if err != nil {
		t.Fatal(err)
	}
	record, err := fresh.Create(context.Background(), id, &admin)
	if err != nil {
		t.Fatal(err)
	}
	protector, err := security.NewProtector([]byte("plugin isolation data key"))
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := protector.ProtectString(managementKey)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := bootstrap.FreshStrategyCheckpoint{Strategy: bootstrap.NewManaged, Stage: "committed", TargetIdentity: "runtime", TargetGeneration: 7, TargetArtifactID: "sha256:" + strings.Repeat("b", 64), DestinationConnectionIdentity: freshstrategy.ManagedDestinationIdentity(baseURL)}
	pending, err := fresh.Update(context.Background(), id, record.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Strategy = checkpoint
		r.Connection = &model.ManagerCPAConnectionConfig{CPABaseURL: baseURL, ManagementKey: ciphertext}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fresh.Update(context.Background(), id, pending.Operation.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = id.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/console"
		r.Operation.Routing.InferenceTarget = "/access-api"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		r.Operation.Routing.InferenceCommitted = true
		r.Operation.ProductComplete = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	st := store.New(db, protector)
	return pluginProxyFixture{
		service:                New(managerconfig.New(config.Config{}, st, nil), st),
		upstreamAuthorizations: authorizations,
		upstreamPaths:          paths,
	}
}

func sandboxResourceRequest(method, target string) *http.Request {
	request := httptest.NewRequest(method, target, nil)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Sec-Fetch-Dest", "iframe")
	return request
}

func writeProxyError(w http.ResponseWriter, status int, err error) {
	http.Error(w, err.Error(), status)
}

// The v1.11.11 invariant: an unauthenticated caller never receives the saved CPA
// management key. The caller-auth branch must forward the caller's own (absent)
// authorization rather than substituting the stored credential.
func TestPluginResourceCallerAuthNeverUsesSavedKey(t *testing.T) {
	const savedKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
	}
	if len(*fixture.upstreamAuthorizations) != 1 {
		t.Fatalf("upstream calls = %d, want 1", len(*fixture.upstreamAuthorizations))
	}
	forwarded := (*fixture.upstreamAuthorizations)[0]
	if strings.Contains(forwarded, savedKey) {
		t.Fatal("caller-auth resource forwarded the SAVED CPA management key")
	}
	if forwarded != "" {
		t.Fatalf("caller-auth resource invented an authorization: %q", forwarded)
	}
}

// The authenticated admin branch must still use the saved key: that is the whole
// point of the Manager holding it, and the contrast proves the test above
// distinguishes the two branches rather than observing an absent header twice.
func TestPluginResourceAdminAuthUsesSavedKey(t *testing.T) {
	const savedKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResource(recorder, request, writeProxyError)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := (*fixture.upstreamAuthorizations)[0]; got != "Bearer "+savedKey {
		t.Fatalf("admin resource authorization = %q, want saved key", got)
	}
}

func TestPluginResourceAdmissionRejects(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	cases := []struct {
		name   string
		method string
		target string
		header map[string]string
		want   int
	}{
		{"absent fetch metadata write", http.MethodPost, "/v0/resource/plugins/demo/index.html", nil, http.StatusForbidden},
		{"cross-site script load", http.MethodGet, "/v0/resource/plugins/demo/index.html", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "script"}, http.StatusForbidden},
		{"cross-site iframe load", http.MethodGet, "/v0/resource/plugins/demo/index.html", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "iframe"}, http.StatusForbidden},
		{"cross-site fetch load", http.MethodGet, "/v0/resource/plugins/demo/page.js", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "empty"}, http.StatusForbidden},
		{"cross-site document write", http.MethodPost, "/v0/resource/plugins/demo/index.html", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document"}, http.StatusForbidden},
		{"outside namespace", http.MethodGet, "/v0/management/config", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "iframe"}, http.StatusNotFound},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.target, nil)
			for name, value := range testCase.header {
				request.Header.Set(name, value)
			}
			recorder := httptest.NewRecorder()
			fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
			if recorder.Code != testCase.want {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.want)
			}
			if len(*fixture.upstreamAuthorizations) != 0 {
				t.Fatalf("rejected request reached upstream %d times", len(*fixture.upstreamAuthorizations))
			}
		})
	}
}

func TestPluginResourcePreservesQueryAndHardeningHeaders(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "v=7" {
			t.Errorf("upstream query = %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Set-Cookie", "planted=1; Path=/")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("body"))
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html?v=7")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
	}
	header := recorder.Header()
	if got := header.Get("Content-Security-Policy"); got != "" {
		t.Fatalf("policy = %q, want empty", got)
	}
	if cookies := header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("plugin Set-Cookie survived: %v", cookies)
	}
	if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("referrer-policy = %q, want no-referrer", got)
	}
	if got := header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("allow-origin = %q, want empty", got)
	}
}

// A redirect that leaves the plugin's own prefix must fail the request instead
// of handing the sandbox a Location pointing at the Console or another plugin.
func TestPluginResourceRejectsRedirectOutsidePrefix(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/console/")
		w.WriteHeader(http.StatusFound)
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
	if recorder.Code == http.StatusFound {
		t.Fatalf("redirect escaped the plugin prefix: %d", recorder.Code)
	}
	if got := recorder.Header().Get("Location"); got != "" {
		t.Fatalf("escaped Location leaked: %q", got)
	}
}

func TestPluginResourceAllowsRedirectWithinPlugin(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/v0/resource/plugins/demo/next.html")
		w.WriteHeader(http.StatusFound)
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != "/v0/resource/plugins/demo/next.html" {
		t.Fatalf("location = %q", got)
	}
}

func TestPluginManagementAndModelListStripUpstreamCORSHeaders(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/codex-invite/status"}]}]}`))
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.Header().Set("Access-Control-Expose-Headers", "ETag")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	for _, tc := range []struct {
		name string
		run  func(*httptest.ResponseRecorder)
	}{
		{
			name: "plugin management admin auth",
			run: func(rr *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
				fixture.service.ProxyPluginManagement(rr, req, writeProxyError)
			},
		},
		{
			name: "plugin management caller auth",
			run: func(rr *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
				req.Header.Set("Authorization", "Bearer caller-plugin-token")
				fixture.service.ProxyPluginManagementWithCallerAuth(rr, req, writeProxyError)
			},
		},
		{
			name: "model list",
			run: func(rr *httptest.ResponseRecorder) {
				req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				fixture.service.ProxyModelList(rr, req, writeProxyError, func(w http.ResponseWriter) {
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			tc.run(recorder)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d body=%q", recorder.Code, recorder.Body.String())
			}
			for _, headerName := range []string{
				"Access-Control-Allow-Origin",
				"Access-Control-Allow-Methods",
				"Access-Control-Allow-Headers",
				"Access-Control-Allow-Credentials",
				"Access-Control-Max-Age",
				"Access-Control-Expose-Headers",
			} {
				if got := recorder.Header().Values(headerName); len(got) != 0 {
					t.Fatalf("upstream %s survived: %#v", headerName, got)
				}
			}
		})
	}
}

func TestPluginResourceNonSecureHTTPProxyStripsRefererAndCookies(t *testing.T) {
	type observedUpstream struct {
		referer       string
		cookie        string
		cookie2       string
		authorization string
	}
	var observed []observedUpstream
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		observed = append(observed, observedUpstream{
			referer:       r.Header.Get("Referer"),
			cookie:        r.Header.Get("Cookie"),
			cookie2:       r.Header.Get("Cookie2"),
			authorization: r.Header.Get("Authorization"),
		})
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<svg/>"))
	})

	imgReq := httptest.NewRequest(http.MethodGet, "http://nas.local:18317/v0/resource/plugins/demo/logo.svg", nil)
	imgReq.Header.Set("Referer", "http://nas.local:18317/secret-control-prefix/plugins")
	imgReq.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	imgReq.Header.Set("Cookie", "edge_session=secret")
	imgReq.Header.Set("Cookie2", `$Version="1"`)
	imgRec := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(imgRec, imgReq, writeProxyError)
	if imgRec.Code != http.StatusOK {
		t.Fatalf("LAN HTTP image status = %d, body = %q", imgRec.Code, imgRec.Body.String())
	}
	if got := imgRec.Header().Get("Content-Security-Policy"); got != "" {
		t.Fatalf("CSP = %q, want empty", got)
	}
	if got := imgRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("ACAO = %q, want empty", got)
	}
	if got := imgRec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := imgRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if len(observed) != 1 {
		t.Fatalf("upstream calls = %d, want 1", len(observed))
	}
	if observed[0].referer != "" {
		t.Fatalf("upstream received Referer %q, want stripped", observed[0].referer)
	}
	if observed[0].cookie != "" || observed[0].cookie2 != "" {
		t.Fatalf("upstream received cookies: Cookie=%q Cookie2=%q", observed[0].cookie, observed[0].cookie2)
	}
	if observed[0].authorization != "" {
		t.Fatalf("upstream received Authorization %q on caller-auth path", observed[0].authorization)
	}

	scriptReq := httptest.NewRequest(http.MethodGet, "https://cpamp.example.com/v0/resource/plugins/demo/app.js", nil)
	scriptReq.Header.Set("Sec-Fetch-Site", "same-origin")
	scriptReq.Header.Set("Sec-Fetch-Dest", "script")
	scriptRec := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(scriptRec, scriptReq, writeProxyError)
	if scriptRec.Code != http.StatusOK {
		t.Fatalf("same-origin script status = %d, want 200", scriptRec.Code)
	}

	crossSiteReq := httptest.NewRequest(http.MethodGet, "https://cpamp.example.com/v0/resource/plugins/demo/app.js", nil)
	crossSiteReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSiteReq.Header.Set("Sec-Fetch-Dest", "script")
	crossSiteRec := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(crossSiteRec, crossSiteReq, writeProxyError)
	if crossSiteRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site script status = %d, want 403", crossSiteRec.Code)
	}
	if len(observed) != 2 {
		t.Fatalf("rejected cross-site request reached upstream: %d", len(observed))
	}
}

func TestPluginResourceRejectsMultiValuedLocationHeaders(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Location", "/v0/resource/plugins/demo/next.html")
		w.Header().Add("Location", "/console/")
		w.WriteHeader(http.StatusFound)
	})
	request := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	recorder := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(recorder, request, writeProxyError)
	if recorder.Code == http.StatusFound || recorder.Code == http.StatusMovedPermanently || recorder.Code == http.StatusTemporaryRedirect || recorder.Code == http.StatusPermanentRedirect {
		t.Fatalf("multi-valued Location redirect escaped plugin prefix with status %d", recorder.Code)
	}
	if got := recorder.Header().Values("Location"); len(got) != 0 {
		t.Fatalf("multi-valued Location leaked: %v", got)
	}
}

func TestV8PluginMutationInvalidatesPluginRouteCache(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodDelete, "/v8/management/plugins/workbuddy", true},
		{http.MethodPost, "/v8/management/plugins/store/workbuddy/install", true},
		{http.MethodPut, "/v8/management/config/plugins/configs/workbuddy", true},
		{http.MethodPatch, "/v8/management/config/plugins/configs/workbuddy", true},
		{http.MethodDelete, "/v8/management/config/plugins/configs/workbuddy", true},
		{http.MethodPut, "/v8/management/config.yaml", true},
		{http.MethodPut, "/v8/management/config", true},
		{http.MethodGet, "/v8/management/plugins", false},
		{http.MethodGet, "/v8/management/plugins/store", false},
		{http.MethodGet, "/v8/management/config/plugins/configs/workbuddy", false},
	} {
		if got := isPluginRouteMutationRequest(tc.method, tc.path); got != tc.want {
			t.Fatalf("isPluginRouteMutationRequest(%s, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}

	var routeListFetches int
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v8/management/plugins" {
			routeListFetches++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"workbuddy","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/workbuddy/status"}]}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Prime plugin management route cache.
	primeRec := httptest.NewRecorder()
	fixture.service.ProxyPluginManagement(primeRec, httptest.NewRequest(http.MethodGet, "/v0/management/workbuddy/status", nil), writeProxyError)
	if primeRec.Code != http.StatusOK || routeListFetches != 1 {
		t.Fatalf("prime route status=%d fetches=%d", primeRec.Code, routeListFetches)
	}

	// Install via v8 store must invalidate the cached plugin routes immediately.
	installRec := httptest.NewRecorder()
	fixture.service.ProxyV8Management(installRec, httptest.NewRequest(http.MethodPost, "/v8/management/plugins/store/workbuddy/install", strings.NewReader(`{}`)), writeProxyError, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	if installRec.Code != http.StatusOK {
		t.Fatalf("POST /v8/management/plugins/store/workbuddy/install status=%d body=%s", installRec.Code, installRec.Body.String())
	}

	afterRec := httptest.NewRecorder()
	fixture.service.ProxyPluginManagement(afterRec, httptest.NewRequest(http.MethodGet, "/v0/management/workbuddy/status", nil), writeProxyError)
	if afterRec.Code != http.StatusOK || routeListFetches != 2 {
		t.Fatalf("expected cache refresh after v8 plugin install: status=%d fetches=%d", afterRec.Code, routeListFetches)
	}
}

func TestIsCPAV8PluginExtensionManifestPath(t *testing.T) {
	maxLenID := strings.Repeat("a", 128)
	tooLongID := strings.Repeat("a", 129)

	for _, tc := range []struct {
		name string
		path string
		want bool
	}{
		{name: "valid_simple", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest", want: true},
		{name: "valid_mixed_id", path: "/v8/management/plugin-routes/A1.b_2-c/cpamp-ext/A1.b_2-c/manifest", want: true},
		{name: "valid_max_len_id", path: "/v8/management/plugin-routes/" + maxLenID + "/cpamp-ext/" + maxLenID + "/manifest", want: true},
		{name: "mismatched_ids", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/other/manifest", want: false},
		{name: "case_mismatched_ids_left", path: "/v8/management/plugin-routes/WorkBuddy/cpamp-ext/workbuddy/manifest", want: false},
		{name: "case_mismatched_ids_right", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/WorkBuddy/manifest", want: false},
		{name: "uppercase_cpamp_ext", path: "/v8/management/plugin-routes/workbuddy/CPAMP-EXT/workbuddy/manifest", want: false},
		{name: "uppercase_manifest", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/MANIFEST", want: false},
		{name: "extra_subpath", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest/extra", want: false},
		{name: "trailing_slash", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest/", want: false},
		{name: "traversal_dotdot", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/../workbuddy/manifest", want: false},
		{name: "traversal_prefix", path: "/v8/management/plugin-routes/../cpamp-ext/../manifest", want: false},
		{name: "encoded_id", path: "/v8/management/plugin-routes/%77orkbuddy/cpamp-ext/%77orkbuddy/manifest", want: false},
		{name: "leading_dot_id", path: "/v8/management/plugin-routes/.hidden/cpamp-ext/.hidden/manifest", want: false},
		{name: "leading_underscore_id", path: "/v8/management/plugin-routes/_under/cpamp-ext/_under/manifest", want: false},
		{name: "leading_dash_id", path: "/v8/management/plugin-routes/-dash/cpamp-ext/-dash/manifest", want: false},
		{name: "double_dot_id", path: "/v8/management/plugin-routes/a..b/cpamp-ext/a..b/manifest", want: false},
		{name: "colon_id", path: "/v8/management/plugin-routes/bad:id/cpamp-ext/bad:id/manifest", want: false},
		{name: "star_id", path: "/v8/management/plugin-routes/bad*id/cpamp-ext/bad*id/manifest", want: false},
		{name: "too_long_id", path: "/v8/management/plugin-routes/" + tooLongID + "/cpamp-ext/" + tooLongID + "/manifest", want: false},
		{name: "non_manifest_plugin_route", path: "/v8/management/plugin-routes/workbuddy/status", want: false},
		{name: "other_ext_leaf", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/config", want: false},
		{name: "query_in_path", path: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest?v=1", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsCPAV8PluginExtensionManifestPath(tc.path); got != tc.want {
				t.Fatalf("IsCPAV8PluginExtensionManifestPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

func TestProxyV8PluginRouteStripsSetCookieAndDoesNotResetCallerAuthGuard(t *testing.T) {
	var upstreamStatus atomic.Int32
	upstreamStatus.Store(http.StatusOK)
	var chunkedTrailer atomic.Bool

	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/codex-invite/status" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Add("Set-Cookie", "cpamp_session=planted; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "second=planted2; Path=/")
		w.Header().Set("Set-Cookie2", "legacy=planted3; Version=1")
		w.Header().Set("Content-Type", "application/json")
		if chunkedTrailer.Load() {
			// Announce and then emit Set-Cookie / Set-Cookie2 as HTTP trailers;
			// the proxy must not forward either the announcement or the values.
			w.Header().Set("Trailer", "Set-Cookie, Set-Cookie2")
			w.WriteHeader(int(upstreamStatus.Load()))
			_, _ = w.Write([]byte(`{"ok":true}`))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			w.Header().Set("Set-Cookie", "trailer_sid=should_not_reach; Path=/")
			w.Header().Set("Set-Cookie2", "trailer_legacy=should_not_reach; Version=1")
			return
		}
		w.WriteHeader(int(upstreamStatus.Load()))
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	svc := fixture.service
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	for _, tc := range []struct {
		name   string
		method string
		target string
		status int
	}{
		{name: "non_manifest_get_200", method: http.MethodGet, target: "/v8/management/plugin-routes/workbuddy/v1/status", status: http.StatusOK},
		{name: "non_manifest_post_401", method: http.MethodPost, target: "/v8/management/plugin-routes/workbuddy/v1/action", status: http.StatusUnauthorized},
		{name: "manifest_get_200", method: http.MethodGet, target: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest", status: http.StatusOK},
		{name: "manifest_post_403", method: http.MethodPost, target: "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamStatus.Store(int32(tc.status))
			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.status, rec.Body.String())
			}
			if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("Set-Cookie survived on %s %s: %v", tc.method, tc.target, cookies)
			}
			if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
				t.Fatalf("Set-Cookie2 survived on %s %s: %v", tc.method, tc.target, cookies2)
			}
		})
	}

	upstreamStatus.Store(http.StatusOK)

	t.Run("chunked_trailer_set_cookie_is_stripped", func(t *testing.T) {
		chunkedTrailer.Store(true)
		defer chunkedTrailer.Store(false)

		req := httptest.NewRequest(http.MethodGet, "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest", nil)
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if rec.Body.String() != `{"ok":true}` {
			t.Fatalf("body = %q, want %q", rec.Body.String(), `{"ok":true}`)
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie trailer survived: %v", cookies)
		}
		if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 trailer survived: %v", cookies2)
		}
		for k, vals := range rec.Header() {
			if strings.EqualFold(k, "Trailer") || strings.HasPrefix(k, http.TrailerPrefix) {
				t.Fatalf("trailer metadata %q survived: %v", k, vals)
			}
		}
	})

	// Saturate callerAuthGuard with 3 failed caller-auth attempts.
	for range callerAuthMaxFailures {
		req := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
		req.Header.Set("Authorization", "Bearer invalid-caller-token")
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 while saturating callerAuthGuard, got %d", rec.Code)
		}
	}

	// Confirm guard is blocked.
	blockedReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	blockedReq.Header.Set("Authorization", "Bearer invalid-caller-token")
	blockedRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(blockedRec, blockedReq, writeProxyError)
	if blockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 from saturated callerAuthGuard, got %d", blockedRec.Code)
	}

	// 2xx responses on /v8/management/plugin-routes/* (both direct and via ProxyManagement) must NOT reset callerAuthGuard.
	for _, target := range []string{
		"/v8/management/plugin-routes/workbuddy/v1/status",
		"/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest",
	} {
		pluginRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(pluginRec, httptest.NewRequest(http.MethodGet, target, nil), writeProxyError, methodNotAllowed)
		if pluginRec.Code != http.StatusOK {
			t.Fatalf("ProxyV8PluginRoute(%s) = %d, want 200", target, pluginRec.Code)
		}
		mgmtRec := httptest.NewRecorder()
		svc.ProxyManagement(mgmtRec, httptest.NewRequest(http.MethodGet, target, nil), writeProxyError)
		if mgmtRec.Code != http.StatusOK {
			t.Fatalf("ProxyManagement(%s) = %d, want 200", target, mgmtRec.Code)
		}
	}

	stillBlockedReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	stillBlockedReq.Header.Set("Authorization", "Bearer invalid-caller-token")
	stillBlockedRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(stillBlockedRec, stillBlockedReq, writeProxyError)
	if stillBlockedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("callerAuthGuard was unexpectedly reset by /v8/management/plugin-routes/* 2xx: got %d, want 429", stillBlockedRec.Code)
	}

	// Contrast: a core /v0/management/config 200 response still resets callerAuthGuard.
	coreRec := httptest.NewRecorder()
	svc.ProxyManagement(coreRec, httptest.NewRequest(http.MethodGet, "/v0/management/config", nil), writeProxyError)
	if coreRec.Code != http.StatusOK {
		t.Fatalf("ProxyManagement(/v0/management/config) = %d, want 200", coreRec.Code)
	}
	afterCoreResetReq := httptest.NewRequest(http.MethodGet, "/v0/management/codex-invite/status", nil)
	afterCoreResetReq.Header.Set("Authorization", "Bearer invalid-caller-token")
	afterCoreResetRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(afterCoreResetRec, afterCoreResetReq, writeProxyError)
	if afterCoreResetRec.Code != http.StatusUnauthorized {
		t.Fatalf("after core 200 reset, status = %d, want 401", afterCoreResetRec.Code)
	}
}

func TestProxyV8PluginExtensionManifestBodyCapEncodingAndTimeout(t *testing.T) {
	const manifestPath = "/v8/management/plugin-routes/workbuddy/cpamp-ext/workbuddy/manifest"
	const nonManifestPath = "/v8/management/plugin-routes/workbuddy/v1/export"
	const leakSentinel = "OVERSIZED_MANIFEST_SENTINEL_DO_NOT_LEAK"

	type observedReq struct {
		acceptEncoding string
	}
	var lastObserved atomic.Value
	var mode atomic.Value
	mode.Store("exact_limit")
	// releaseStall gates every stalling upstream mode: the test closes it once
	// the assertion has observed the fail-closed or bounded-timeout behavior,
	// so the 3s service timeout is never part of the test's wall-clock budget.
	var releaseStall atomic.Pointer[chan struct{}]
	var entered atomic.Pointer[chan struct{}]

	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		lastObserved.Store(observedReq{acceptEncoding: r.Header.Get("Accept-Encoding")})
		w.Header().Set("Set-Cookie", "plugin_cookie=drop; Path=/")
		w.Header().Set("Set-Cookie2", "plugin_cookie2=drop; Version=1")
		w.Header().Set("Content-Type", "application/json")

		curMode, _ := mode.Load().(string)
		switch curMode {
		case "exact_limit":
			body := bytes.Repeat([]byte("a"), int(maxPluginExtensionManifestResponseBytes))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		case "chunked_within_limit":
			body := bytes.Repeat([]byte("b"), 4096)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body[:1024])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			_, _ = w.Write(body[1024:])
		case "oversized_content_length":
			body := append([]byte(leakSentinel), bytes.Repeat([]byte("x"), int(maxPluginExtensionManifestResponseBytes)+1-len(leakSentinel))...)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		case "oversized_chunked":
			body := append([]byte(leakSentinel), bytes.Repeat([]byte("y"), int(maxPluginExtensionManifestResponseBytes)+1-len(leakSentinel))...)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body[:16384])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			_, _ = w.Write(body[16384:])
		case "manifest_content_encoding":
			if encoding := r.Header.Get("X-Test-Encode"); encoding != "" {
				w.Header().Set("Content-Encoding", encoding)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"encoding":"` + r.Header.Get("X-Test-Encode") + `"}`))
		case "non_manifest_gzip":
			// A real gzip body: the manifest guard must not apply to this
			// non-manifest plugin route, and the upstream's gzip Content-Encoding
			// must be preserved verbatim. The request carries
			// Accept-Encoding: identity so the client transport does not
			// transparently decode the gzip body before the test sees it.
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = zw.Write([]byte(`{"gzipped":true}`))
			_ = zw.Close()
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(gz.Len()))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gz.Bytes())
		case "manifest_no_content":
			w.WriteHeader(http.StatusNoContent)
		case "manifest_not_modified":
			w.WriteHeader(http.StatusNotModified)
		case "slow_before_headers", "slow_mid_body":
			if curMode == "slow_mid_body" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"partial":`))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
			}
			if ch := entered.Load(); ch != nil {
				select {
				case *ch <- struct{}{}:
				default:
				}
			}
			if ch := releaseStall.Load(); ch != nil {
				<-*ch
			}
			if curMode == "slow_mid_body" {
				_, _ = w.Write([]byte(`true}`))
			} else {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}
		case "large_non_manifest_or_post":
			body := bytes.Repeat([]byte("z"), 128*1024)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		}
	})
	svc := fixture.service
	svc.pluginExtensionManifestTimeout = 60 * time.Millisecond
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("exact_64KiB_succeeds_and_forces_identity_encoding", func(t *testing.T) {
		mode.Store("exact_limit")
		req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() != int(maxPluginExtensionManifestResponseBytes) {
			t.Fatalf("body len = %d, want %d", rec.Body.Len(), maxPluginExtensionManifestResponseBytes)
		}
		if got := rec.Header().Get("Content-Length"); got != strconv.FormatInt(maxPluginExtensionManifestResponseBytes, 10) {
			t.Fatalf("Content-Length = %q, want %d", got, maxPluginExtensionManifestResponseBytes)
		}
		if got := rec.Header().Values("Transfer-Encoding"); len(got) != 0 {
			t.Fatalf("Transfer-Encoding survived: %v", got)
		}
		if got := lastObserved.Load().(observedReq).acceptEncoding; got != "identity" {
			t.Fatalf("upstream Accept-Encoding = %q, want identity", got)
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie survived: %v", cookies)
		}
		if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 survived: %v", cookies2)
		}
	})

	t.Run("chunked_within_limit_sets_exact_content_length_and_strips_transfer_encoding", func(t *testing.T) {
		mode.Store("chunked_within_limit")
		req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK || rec.Body.Len() != 4096 {
			t.Fatalf("status=%d len=%d, want 200 and 4096", rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Length"); got != "4096" {
			t.Fatalf("Content-Length = %q, want 4096", got)
		}
		if got := rec.Header().Values("Transfer-Encoding"); len(got) != 0 {
			t.Fatalf("Transfer-Encoding survived: %v", got)
		}
	})

	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "oversized_content_length_fails_closed_502", mode: "oversized_content_length"},
		{name: "oversized_chunked_fails_closed_502", mode: "oversized_chunked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.mode)
			req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
			rec := httptest.NewRecorder()
			svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502 (body=%q)", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), leakSentinel) {
				t.Fatalf("oversized body leaked into 502 error response: %q", rec.Body.String())
			}
			if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("Set-Cookie leaked on 502: %v", cookies)
			}
		})
	}

	// runStalledProxy calls ProxyV8PluginRoute while the upstream handler blocks
	// on the release channel. The upstream signals when it has entered the stall;
	// the channel is closed by defer even if a later assertion fails, so the
	// upstream handler never leaks and the service timeout never gates cleanup.
	runStalledProxy := func(t *testing.T, req *http.Request) (*httptest.ResponseRecorder, time.Duration) {
		t.Helper()
		release := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		releaseStall.Store(&release)
		entered.Store(&enteredCh)
		defer func() {
			releaseStall.Store(nil)
			entered.Store(nil)
			close(release)
		}()

		rec := httptest.NewRecorder()
		started := time.Now()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		elapsed := time.Since(started)

		select {
		case <-enteredCh:
		default:
			t.Fatal("stalling upstream handler never ran; the proxy returned before reaching it")
		}
		return rec, elapsed
	}

	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "slow_before_headers_times_out_502", mode: "slow_before_headers"},
		{name: "slow_mid_body_times_out_502", mode: "slow_mid_body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.mode)
			req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
			rec, _ := runStalledProxy(t, req)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502 (body=%q)", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "partial") {
				t.Fatalf("partial manifest body leaked into 502 response: %q", rec.Body.String())
			}
			if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("Set-Cookie leaked on 502: %v", cookies)
			}
			if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
				t.Fatalf("Set-Cookie2 leaked on 502: %v", cookies2)
			}
		})
	}

	t.Run("shorter_parent_deadline_is_honored", func(t *testing.T) {
		const serviceTimeout = 2 * time.Second
		const parentTimeout = 40 * time.Millisecond
		oldTimeout := svc.pluginExtensionManifestTimeout
		svc.pluginExtensionManifestTimeout = serviceTimeout
		defer func() { svc.pluginExtensionManifestTimeout = oldTimeout }()

		mode.Store("slow_before_headers")
		ctx, cancel := context.WithTimeout(context.Background(), parentTimeout)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, manifestPath, nil).WithContext(ctx)
		rec, elapsed := runStalledProxy(t, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
		// The service timeout is 2s while the parent deadline is 40ms: returning
		// before the service timeout proves the shorter parent deadline won. The
		// generous upper bound leaves room for CI scheduling without being a
		// wall-clock race.
		if elapsed >= serviceTimeout {
			t.Fatalf("manifest took %v, did not honor shorter %v parent deadline ahead of %v service timeout", elapsed, parentTimeout, serviceTimeout)
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("parent context error = %v, want context.DeadlineExceeded", ctx.Err())
		}
	})

	t.Run("non_manifest_plugin_route_exceeding_64KiB_and_manifest_timeout_streams_normally", func(t *testing.T) {
		mode.Store("large_non_manifest_or_post")
		req := httptest.NewRequest(http.MethodGet, nonManifestPath, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("non-manifest status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() != 128*1024 {
			t.Fatalf("non-manifest body len = %d, want %d", rec.Body.Len(), 128*1024)
		}
		if got := lastObserved.Load().(observedReq).acceptEncoding; got != "gzip" {
			t.Fatalf("non-manifest Accept-Encoding = %q, want gzip preserved", got)
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie survived on non-manifest route: %v", cookies)
		}
		if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 survived on non-manifest route: %v", cookies2)
		}
	})

	t.Run("manifest_content_encoding_gzip_and_br_fail_closed_502_without_leaking", func(t *testing.T) {
		for _, encoding := range []string{"gzip", "br"} {
			t.Run(encoding, func(t *testing.T) {
				mode.Store("manifest_content_encoding")
				req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
				req.Header.Set("X-Test-Encode", encoding)
				rec := httptest.NewRecorder()
				svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
				if rec.Code != http.StatusBadGateway {
					t.Fatalf("Content-Encoding %q status = %d, want 502 (body=%q)", encoding, rec.Code, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), encoding) {
					t.Fatalf("encoded manifest body leaked into 502 response: %q", rec.Body.String())
				}
				if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
					t.Fatalf("Set-Cookie leaked on 502: %v", cookies)
				}
				if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
					t.Fatalf("Set-Cookie2 leaked on 502: %v", cookies2)
				}
			})
		}
	})

	t.Run("manifest_identity_and_absent_content_encoding_succeed", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			encoding string
		}{
			{name: "identity", encoding: "identity"},
			{name: "absent", encoding: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mode.Store("manifest_content_encoding")
				req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
				if tc.encoding != "" {
					req.Header.Set("X-Test-Encode", tc.encoding)
				}
				rec := httptest.NewRecorder()
				svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
				}
				if tc.encoding != "" && rec.Header().Get("Content-Encoding") != tc.encoding {
					t.Fatalf("Content-Encoding = %q, want %q", rec.Header().Get("Content-Encoding"), tc.encoding)
				}
				if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
					t.Fatalf("Set-Cookie survived: %v", cookies)
				}
			})
		}
	})

	t.Run("non_manifest_plugin_route_preserves_gzip_content_encoding", func(t *testing.T) {
		mode.Store("non_manifest_gzip")
		req := httptest.NewRequest(http.MethodGet, "/v8/management/plugin-routes/workbuddy/other", nil)
		// Ask the upstream transport not to decode the gzip body on the way
		// back: the test is pinning that the proxy forwards upstream's
		// Content-Encoding verbatim on a non-manifest plugin route.
		req.Header.Set("Accept-Encoding", "identity")
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK {
			t.Fatalf("non-manifest status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("non-manifest Content-Encoding = %q, want gzip preserved", got)
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie survived on non-manifest route: %v", cookies)
		}
		if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 survived on non-manifest route: %v", cookies2)
		}
	})

	for _, tc := range []struct {
		name   string
		mode   string
		status int
	}{
		{name: "manifest_204_omits_content_length_and_strips_cookies", mode: "manifest_no_content", status: http.StatusNoContent},
		{name: "manifest_304_omits_content_length_and_strips_cookies", mode: "manifest_not_modified", status: http.StatusNotModified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.mode)
			req := httptest.NewRequest(http.MethodGet, manifestPath, nil)
			rec := httptest.NewRecorder()
			svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.status, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Length"); got != "" {
				t.Fatalf("Content-Length = %q on %d, want omitted", got, tc.status)
			}
			if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("Set-Cookie survived on %d: %v", tc.status, cookies)
			}
			if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
				t.Fatalf("Set-Cookie2 survived on %d: %v", tc.status, cookies2)
			}
		})
	}

	t.Run("post_on_manifest_path_is_not_capped_at_64KiB_but_strips_cookies", func(t *testing.T) {
		mode.Store("large_non_manifest_or_post")
		req := httptest.NewRequest(http.MethodPost, manifestPath, strings.NewReader(`{"action":"sync"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
		if rec.Code != http.StatusOK || rec.Body.Len() != 128*1024 {
			t.Fatalf("POST manifest status=%d len=%d, want 200 and %d", rec.Code, rec.Body.Len(), 128*1024)
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("Set-Cookie survived on POST manifest: %v", cookies)
		}
		if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
			t.Fatalf("Set-Cookie2 survived on POST manifest: %v", cookies2)
		}
	})
}

func makeExactSizeJSONObject(t *testing.T, totalBytes int, extraFields string) []byte {
	t.Helper()
	prefix := `{"pad":"`
	if extraFields != "" {
		prefix = `{` + extraFields + `,"pad":"`
	}
	const suffix = `"}`
	padLen := totalBytes - len(prefix) - len(suffix)
	if padLen < 0 {
		t.Fatalf("totalBytes=%d too small for prefix+suffix (%d)", totalBytes, len(prefix)+len(suffix))
	}
	out := make([]byte, 0, totalBytes)
	out = append(out, prefix...)
	out = append(out, bytes.Repeat([]byte("x"), padLen)...)
	out = append(out, suffix...)
	if len(out) != totalBytes {
		t.Fatalf("constructed JSON len = %d, want %d", len(out), totalBytes)
	}
	return out
}

func TestProxyV8PluginRouteBodyLimitAndForwarding(t *testing.T) {
	const (
		savedKey   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		genHeader  = "X-CPA-Plugin-Generation"
		shaHeader  = "X-CPA-Plugin-SHA256"
		genValue   = "gen-42"
		shaValue   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		v8Route    = "/v8/management/plugin-routes/model-router/api/v1/price-book/sync"
		v8Query    = "scope=global&dry_run=1"
		v0Route    = "/v0/management/codex-invite/invite"
		v8FullPath = v8Route + "?" + v8Query

		// Independent test-local contract constants so any accidental lowering
		// of production body limits breaks this contract test.
		contractV8PluginRouteMaxBytes = 2 * 1024 * 1024
		contractLegacyV0MaxBytes      = 256 * 1024
	)

	type observedRequest struct {
		method string
		path   string
		query  string
		gen    string
		sha    string
		auth   string
		body   []byte
	}
	var upstreamHits atomic.Int32
	var lastObserved atomic.Value

	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"}]}]}`))
			return
		}
		upstreamHits.Add(1)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("upstream read body: %v", err)
		}
		lastObserved.Store(observedRequest{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			gen:    r.Header.Get(genHeader),
			sha:    r.Header.Get(shaHeader),
			auth:   r.Header.Get("Authorization"),
			body:   raw,
		})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "plugin_sid=strip_me; Path=/")
		w.Header().Set("Set-Cookie2", "plugin_legacy=strip_me; Version=1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	svc := fixture.service
	methodNotAllowed := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}

	t.Run("accepts_512KiB_and_exact_2MiB_POST_and_PUT_with_query_and_plugin_headers", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			method string
			size   int
		}{
			{name: "POST_512KiB", method: http.MethodPost, size: 512 << 10},
			{name: "PUT_exact_2MiB", method: http.MethodPut, size: contractV8PluginRouteMaxBytes},
		} {
			t.Run(tc.name, func(t *testing.T) {
				upstreamHits.Store(0)
				payload := makeExactSizeJSONObject(t, tc.size, "")
				req := httptest.NewRequest(tc.method, v8FullPath, bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(genHeader, genValue)
				req.Header.Set(shaHeader, shaValue)
				req.Header.Set("Authorization", "Bearer caller-token-must-not-forward")

				rec := httptest.NewRecorder()
				svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
				}
				if upstreamHits.Load() != 1 {
					t.Fatalf("upstream hits = %d, want 1", upstreamHits.Load())
				}
				got := lastObserved.Load().(observedRequest)
				if got.method != tc.method || got.path != v8Route || got.query != v8Query {
					t.Fatalf("upstream request = (%s %s?%s), want (%s %s?%s)", got.method, got.path, got.query, tc.method, v8Route, v8Query)
				}
				if got.gen != genValue || got.sha != shaValue {
					t.Fatalf("plugin headers = (%q, %q), want (%q, %q)", got.gen, got.sha, genValue, shaValue)
				}
				if got.auth != "Bearer "+savedKey {
					t.Fatalf("upstream Authorization = %q, want saved management key", got.auth)
				}
				if !bytes.Equal(got.body, payload) {
					t.Fatalf("upstream body mismatch: got len=%d, want len=%d", len(got.body), len(payload))
				}
				if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 0 {
					t.Fatalf("Set-Cookie survived: %v", cookies)
				}
				if cookies2 := rec.Header().Values("Set-Cookie2"); len(cookies2) != 0 {
					t.Fatalf("Set-Cookie2 survived: %v", cookies2)
				}
			})
		}
	})

	t.Run("accepts_chunked_2MiB_and_rewrites_management_origin_at_512KiB", func(t *testing.T) {
		upstreamHits.Store(0)
		exact2MiB := makeExactSizeJSONObject(t, contractV8PluginRouteMaxBytes, "")
		chunkedReq := httptest.NewRequest(http.MethodPost, v8FullPath, io.NopCloser(bytes.NewReader(exact2MiB)))
		chunkedReq.Header.Set("Content-Type", "application/json")
		chunkedReq.Header.Set(genHeader, genValue)
		chunkedReq.Header.Set(shaHeader, shaValue)
		chunkedRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(chunkedRec, chunkedReq, writeProxyError, methodNotAllowed)
		if chunkedRec.Code != http.StatusOK || upstreamHits.Load() != 1 {
			t.Fatalf("chunked 2MiB status=%d hits=%d, want 200 and 1 (body=%q)", chunkedRec.Code, upstreamHits.Load(), chunkedRec.Body.String())
		}
		if got := lastObserved.Load().(observedRequest); !bytes.Equal(got.body, exact2MiB) {
			t.Fatalf("chunked 2MiB body mismatch: got len=%d, want len=%d", len(got.body), len(exact2MiB))
		}

		upstreamHits.Store(0)
		withOrigin := makeExactSizeJSONObject(t, 512<<10, `"management_origin":"https://untrusted.example:9443"`)
		originReq := httptest.NewRequest(http.MethodPut, v8FullPath, bytes.NewReader(withOrigin))
		originReq.Header.Set("Content-Type", "application/json")
		originRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(originRec, originReq, writeProxyError, methodNotAllowed)
		if originRec.Code != http.StatusOK || upstreamHits.Load() != 1 {
			t.Fatalf("512KiB management_origin rewrite status=%d hits=%d, want 200 and 1 (body=%q)", originRec.Code, upstreamHits.Load(), originRec.Body.String())
		}
		setup, ok, err := svc.resolveSetup(t.Context())
		if err != nil || !ok {
			t.Fatalf("resolveSetup: ok=%v err=%v", ok, err)
		}
		var forwarded map[string]any
		if err := json.Unmarshal(lastObserved.Load().(observedRequest).body, &forwarded); err != nil {
			t.Fatalf("unmarshal rewritten body: %v", err)
		}
		if gotOrigin, _ := forwarded["management_origin"].(string); gotOrigin != setup.CPAUpstreamURL {
			t.Fatalf("forwarded management_origin = %q, want %q", gotOrigin, setup.CPAUpstreamURL)
		}
	})

	t.Run("rejects_2MiB_plus_1_declared_and_chunked_with_413_and_rejects_gzip_with_415", func(t *testing.T) {
		for _, method := range []string{http.MethodPost, http.MethodPut} {
			upstreamHits.Store(0)
			spy := &pluginLimitFailOnReadBody{}
			req := httptest.NewRequest(method, v8FullPath, spy)
			req.ContentLength = contractV8PluginRouteMaxBytes + 1
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			svc.ProxyV8PluginRoute(rec, req, writeProxyError, methodNotAllowed)
			if rec.Code != http.StatusRequestEntityTooLarge || upstreamHits.Load() != 0 || spy.reads.Load() != 0 {
				t.Fatalf("%s declared 2MiB+1 = (status=%d, hits=%d, reads=%d), want (413, 0, 0)", method, rec.Code, upstreamHits.Load(), spy.reads.Load())
			}
		}

		upstreamHits.Store(0)
		oversized := makeExactSizeJSONObject(t, contractV8PluginRouteMaxBytes+1, "")
		chunkedReq := httptest.NewRequest(http.MethodPost, v8FullPath, io.NopCloser(bytes.NewReader(oversized)))
		chunkedReq.Header.Set("Content-Type", "application/json")
		chunkedRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(chunkedRec, chunkedReq, writeProxyError, methodNotAllowed)
		if chunkedRec.Code != http.StatusRequestEntityTooLarge || upstreamHits.Load() != 0 {
			t.Fatalf("chunked 2MiB+1 = (status=%d, hits=%d), want (413, 0)", chunkedRec.Code, upstreamHits.Load())
		}

		upstreamHits.Store(0)
		gzipReq := httptest.NewRequest(http.MethodPost, v8FullPath, strings.NewReader(`{"compressed":true}`))
		gzipReq.Header.Set("Content-Type", "application/json")
		gzipReq.Header.Set("Content-Encoding", "gzip")
		gzipRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(gzipRec, gzipReq, writeProxyError, methodNotAllowed)
		if gzipRec.Code != http.StatusUnsupportedMediaType || upstreamHits.Load() != 0 {
			t.Fatalf("gzip request = (status=%d, hits=%d), want (415, 0)", gzipRec.Code, upstreamHits.Load())
		}

		upstreamHits.Store(0)
		textJSON512 := makeExactSizeJSONObject(t, 512<<10, "")
		textOKReq := httptest.NewRequest(http.MethodPost, v8FullPath, io.NopCloser(bytes.NewReader(textJSON512)))
		textOKReq.Header.Set("Content-Type", "text/plain")
		textOKRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(textOKRec, textOKReq, writeProxyError, methodNotAllowed)
		if textOKRec.Code != http.StatusOK || upstreamHits.Load() != 1 {
			t.Fatalf("text/plain JSON 512KiB = (status=%d, hits=%d), want (200, 1)", textOKRec.Code, upstreamHits.Load())
		}

		upstreamHits.Store(0)
		textJSONOversized := makeExactSizeJSONObject(t, contractV8PluginRouteMaxBytes+1, "")
		textRejectReq := httptest.NewRequest(http.MethodPost, v8FullPath, io.NopCloser(bytes.NewReader(textJSONOversized)))
		textRejectReq.Header.Set("Content-Type", "text/plain")
		textRejectRec := httptest.NewRecorder()
		svc.ProxyV8PluginRoute(textRejectRec, textRejectReq, writeProxyError, methodNotAllowed)
		if textRejectRec.Code != http.StatusRequestEntityTooLarge || upstreamHits.Load() != 0 {
			t.Fatalf("text/plain JSON 2MiB+1 = (status=%d, hits=%d), want (413, 0)", textRejectRec.Code, upstreamHits.Load())
		}
	})

	t.Run("legacy_v0_plugin_management_route_enforces_256KiB_ceiling", func(t *testing.T) {
		upstreamHits.Store(0)
		exact256KiB := makeExactSizeJSONObject(t, contractLegacyV0MaxBytes, "")
		okReq := httptest.NewRequest(http.MethodPost, v0Route, bytes.NewReader(exact256KiB))
		okReq.Header.Set("Content-Type", "application/json")
		okRec := httptest.NewRecorder()
		svc.ProxyPluginManagement(okRec, okReq, writeProxyError)
		if okRec.Code != http.StatusOK || upstreamHits.Load() != 1 {
			t.Fatalf("v0 exact 256KiB = (status=%d, hits=%d), want (200, 1)", okRec.Code, upstreamHits.Load())
		}

		for _, tc := range []struct {
			name          string
			size          int
			contentLength int64
		}{
			{name: "256KiB_plus_1_declared", size: contractLegacyV0MaxBytes + 1, contentLength: contractLegacyV0MaxBytes + 1},
			{name: "256KiB_plus_1_chunked", size: contractLegacyV0MaxBytes + 1, contentLength: -1},
			{name: "512KiB_declared", size: 512 << 10, contentLength: 512 << 10},
		} {
			t.Run(tc.name, func(t *testing.T) {
				upstreamHits.Store(0)
				body := makeExactSizeJSONObject(t, tc.size, "")
				var bodyReader io.Reader = bytes.NewReader(body)
				if tc.contentLength < 0 {
					bodyReader = io.NopCloser(bytes.NewReader(body))
				}
				req := httptest.NewRequest(http.MethodPost, v0Route, bodyReader)
				if tc.contentLength >= 0 {
					req.ContentLength = tc.contentLength
				}
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				svc.ProxyPluginManagement(rec, req, writeProxyError)
				if rec.Code != http.StatusRequestEntityTooLarge || upstreamHits.Load() != 0 {
					t.Fatalf("v0 %s = (status=%d, hits=%d), want (413, 0)", tc.name, rec.Code, upstreamHits.Load())
				}
			})
		}
	})

	t.Run("proxy_management_delegates_v8_plugin_route_2MiB_ceiling", func(t *testing.T) {
		upstreamHits.Store(0)
		body512KiB := makeExactSizeJSONObject(t, 512<<10, "")
		okReq := httptest.NewRequest(http.MethodPost, v8FullPath, bytes.NewReader(body512KiB))
		okReq.Header.Set("Content-Type", "application/json")
		okReq.Header.Set(genHeader, genValue)
		okReq.Header.Set(shaHeader, shaValue)
		okRec := httptest.NewRecorder()
		svc.ProxyManagement(okRec, okReq, writeProxyError)
		if okRec.Code != http.StatusOK || upstreamHits.Load() != 1 {
			t.Fatalf("ProxyManagement v8 512KiB = (status=%d, hits=%d), want (200, 1)", okRec.Code, upstreamHits.Load())
		}

		upstreamHits.Store(0)
		spy := &pluginLimitFailOnReadBody{}
		rejectReq := httptest.NewRequest(http.MethodPut, v8FullPath, spy)
		rejectReq.ContentLength = contractV8PluginRouteMaxBytes + 1
		rejectReq.Header.Set("Content-Type", "application/json")
		rejectRec := httptest.NewRecorder()
		svc.ProxyManagement(rejectRec, rejectReq, writeProxyError)
		if rejectRec.Code != http.StatusRequestEntityTooLarge || upstreamHits.Load() != 0 || spy.reads.Load() != 0 {
			t.Fatalf("ProxyManagement v8 2MiB+1 = (status=%d, hits=%d, reads=%d), want (413, 0, 0)", rejectRec.Code, upstreamHits.Load(), spy.reads.Load())
		}
	})
}
