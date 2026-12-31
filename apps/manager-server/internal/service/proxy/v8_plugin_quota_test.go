package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestV8PluginQuotaPathAndPredicates(t *testing.T) {
	maxLenID := strings.Repeat("a", 128)
	tooLongID := strings.Repeat("a", 129)

	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "/v8/management/plugins/workbuddy/quota", want: true},
		{path: "/v8/management/plugins/github-copilot/quota", want: true},
		{path: "/v8/management/plugins/a/quota", want: true},
		{path: "/v8/management/plugins/A1.b_2-c/quota", want: true},
		{path: "/v8/management/plugins/" + maxLenID + "/quota", want: true},
		{path: "/v8/management/plugins/" + tooLongID + "/quota", want: false},
		{path: "/v8/management/plugins", want: false},
		{path: "/v8/management/plugins/", want: false},
		{path: "/v8/management/plugins/quota", want: false},
		{path: "/v8/management/plugins//quota", want: false},
		{path: "/v8/management/plugins/workbuddy", want: false},
		{path: "/v8/management/plugins/workbuddy/", want: false},
		{path: "/v8/management/plugins/workbuddy/config", want: false},
		{path: "/v8/management/plugins/workbuddy/enabled", want: false},
		{path: "/v8/management/plugins/workbuddy/quota/", want: false},
		{path: "/v8/management/plugins/workbuddy/quota/reset", want: false},
		{path: "/v8/management/plugins/workbuddy/quota/extra", want: false},
		{path: "/v8/management/plugins/./quota", want: false},
		{path: "/v8/management/plugins/../quota", want: false},
		{path: "/v8/management/plugins/a..b/quota", want: false},
		{path: "/v8/management/plugins/.hidden/quota", want: false},
		{path: "/v8/management/plugins/-dash/quota", want: false},
		{path: "/v8/management/plugins/_under/quota", want: false},
		{path: "/v8/management/plugins/a/b/quota", want: false},
		{path: "/v8/management/plugins/a%2Fb/quota", want: false},
		{path: "/v8/management/plugins/a b/quota", want: false},
		{path: "/v8/management/plugins-x/workbuddy/quota", want: false},
		{path: "", want: false},
	} {
		if got := IsCPAV8PluginQuotaPath(tc.path); got != tc.want {
			t.Fatalf("IsCPAV8PluginQuotaPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	for _, tc := range []struct {
		method string
		want   bool
	}{
		{method: http.MethodGet, want: true},
		{method: http.MethodPost, want: true},
		{method: http.MethodDelete, want: false},
		{method: http.MethodPut, want: false},
		{method: http.MethodPatch, want: false},
		{method: http.MethodHead, want: false},
		{method: http.MethodOptions, want: false},
	} {
		if got := CPAV8PluginQuotaMethodAllowed(tc.method); got != tc.want {
			t.Fatalf("CPAV8PluginQuotaMethodAllowed(%q) = %v, want %v", tc.method, got, tc.want)
		}
	}

	for _, tc := range []struct {
		target    string
		canonical bool
		refused   bool
	}{
		{target: "/v8/management/plugins/workbuddy/quota", canonical: true},
		{target: "/v8/management/plugins/workbuddy/quota?auth_index=idx-1", canonical: true},
		{target: "/v8/management/plugins/github-copilot/quota", canonical: true},
		{target: "/v8/management/plugins/workbuddy/quota/", refused: true},
		{target: "/v8/management/plugins/workbuddy/quota//", refused: true},
		{target: "/v8/management/plugins/workbuddy//quota", refused: true},
		{target: "/v8//management/plugins/workbuddy/quota", refused: true},
		{target: "//v8/management/plugins/workbuddy/quota", refused: true},
		{target: "/v8/management/plugins/./workbuddy/quota", refused: true},
		{target: "/v8/management/plugins/workbuddy/quota/../../../credentials", refused: true},
		{target: "/v8/management/plugins/%2e%2e/config", refused: true},
		{target: "/v8/management/plugins/%2E%2E/config", refused: true},
		{target: "/v8/management/plugins/%77orkbuddy/quota", refused: true},
		{target: "/v8/management/plugins/workbuddy/%71uota", refused: true},
		{target: "/v8/management/%70lugins/workbuddy/quota", refused: true},
		{target: "/v8/management/plugins/foo%2Fbar/quota", refused: true},
		{target: "/v8/management/plugins/foo%20bar/quota", refused: true},
		{target: "/v8/management/plugins"},
		{target: "/v8/management/plugins/workbuddy"},
		{target: "/v8/management/plugins/workbuddy/config"},
		{target: "/v8/management/plugins/workbuddy/quota/reset"},
		{target: "/v8/management/credentials"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.target, nil)
		if got := IsCanonicalV8PluginQuotaRequest(req); got != tc.canonical {
			t.Fatalf("IsCanonicalV8PluginQuotaRequest(%q) = %v, want %v", tc.target, got, tc.canonical)
		}
		if got := IsNonCanonicalV8PluginQuotaRequest(req); got != tc.refused {
			t.Fatalf("IsNonCanonicalV8PluginQuotaRequest(%q) = %v, want %v", tc.target, got, tc.refused)
		}
	}
	if IsCanonicalV8PluginQuotaRequest(nil) || IsNonCanonicalV8PluginQuotaRequest(nil) {
		t.Fatal("nil request must not match V8 plugin quota predicates")
	}
}

func TestProxyV8PluginQuotaForwardsOnlyCanonicalAdminGetAndPost(t *testing.T) {
	const savedKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	type observed struct {
		method      string
		path        string
		query       string
		contentType string
		body        string
	}
	var seen []observed
	nextStatus := http.StatusOK
	nextBody := `{"subscription":{"plan":"pro"},"groups":[]}`
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		seen = append(seen, observed{
			method:      r.Method,
			path:        r.URL.Path,
			query:       r.URL.RawQuery,
			contentType: r.Header.Get("Content-Type"),
			body:        string(rawBody),
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nextStatus)
		_, _ = w.Write([]byte(nextBody))
	})
	methodNotAllowed := func(w http.ResponseWriter) {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}

	for idx, tc := range []struct {
		method    string
		target    string
		body      string
		status    int
		respBody  string
		wantPath  string
		wantQuery string
	}{
		{
			method:    http.MethodGet,
			target:    "/v8/management/plugins/workbuddy/quota?auth_index=idx-1",
			status:    http.StatusOK,
			respBody:  `{"subscription":{"plan":"pro"},"groups":[{"displayName":"Chat","buckets":[{"window":"5h","remainingFraction":0.75}]}]}`,
			wantPath:  "/v8/management/plugins/workbuddy/quota",
			wantQuery: "auth_index=idx-1",
		},
		{
			method:   http.MethodPost,
			target:   "/v8/management/plugins/github-copilot/quota",
			body:     `{"auth_index":"idx-2"}`,
			status:   http.StatusOK,
			respBody: `{"summary":[{"key":"balance","label":"Balance","value":12.5,"unit":"USD","format":"currency","currency":"USD"}]}`,
			wantPath: "/v8/management/plugins/github-copilot/quota",
		},
		{
			method:   http.MethodPost,
			target:   "/v8/management/plugins/github-copilot/quota",
			body:     `{"auth_index":"missing-auth"}`,
			status:   http.StatusNotFound,
			respBody: `{"error":"auth not found"}`,
			wantPath: "/v8/management/plugins/github-copilot/quota",
		},
		{
			method:   http.MethodPost,
			target:   "/v8/management/plugins/github-copilot/quota",
			body:     `{"auth_index":"idx-err"}`,
			status:   http.StatusBadGateway,
			respBody: `{"error":"failed to fetch quota: upstream 503"}`,
			wantPath: "/v8/management/plugins/github-copilot/quota",
		},
	} {
		nextStatus = tc.status
		nextBody = tc.respBody
		req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer caller-admin-token")
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		fixture.service.ProxyV8PluginQuota(rr, req, writeProxyError, methodNotAllowed)
		if rr.Code != tc.status || rr.Body.String() != tc.respBody {
			t.Fatalf("%s %s = %d %q, want %d %q", tc.method, tc.target, rr.Code, rr.Body.String(), tc.status, tc.respBody)
		}
		if len(seen) != idx+1 {
			t.Fatalf("seen count = %d, want %d", len(seen), idx+1)
		}
		got := seen[idx]
		if got.method != tc.method || got.path != tc.wantPath || got.query != tc.wantQuery || got.body != tc.body {
			t.Fatalf("upstream call %d = %#v", idx, got)
		}
		if (*fixture.upstreamAuthorizations)[idx] != "Bearer "+savedKey {
			t.Fatalf("upstream auth %d = %q, want saved management key", idx, (*fixture.upstreamAuthorizations)[idx])
		}
	}

	nextStatus = http.StatusOK
	nextBody = `{"ok":true}`
	for _, tc := range []struct {
		name   string
		method string
		target string
		want   int
	}{
		{name: "delete disallowed", method: http.MethodDelete, target: "/v8/management/plugins/workbuddy/quota?auth_index=idx-1", want: http.StatusMethodNotAllowed},
		{name: "put disallowed", method: http.MethodPut, target: "/v8/management/plugins/workbuddy/quota", want: http.StatusMethodNotAllowed},
		{name: "patch disallowed", method: http.MethodPatch, target: "/v8/management/plugins/workbuddy/quota", want: http.StatusMethodNotAllowed},
		{name: "head disallowed", method: http.MethodHead, target: "/v8/management/plugins/workbuddy/quota", want: http.StatusMethodNotAllowed},
		{name: "options disallowed", method: http.MethodOptions, target: "/v8/management/plugins/workbuddy/quota", want: http.StatusMethodNotAllowed},
		{name: "plugins root", method: http.MethodGet, target: "/v8/management/plugins", want: http.StatusNotFound},
		{name: "plugin root", method: http.MethodGet, target: "/v8/management/plugins/workbuddy", want: http.StatusNotFound},
		{name: "plugin config", method: http.MethodGet, target: "/v8/management/plugins/workbuddy/config", want: http.StatusNotFound},
		{name: "plugin quota reset", method: http.MethodPost, target: "/v8/management/plugins/workbuddy/quota/reset", want: http.StatusNotFound},
		{name: "trailing slash", method: http.MethodPost, target: "/v8/management/plugins/workbuddy/quota/", want: http.StatusNotFound},
		{name: "duplicate slash", method: http.MethodPost, target: "/v8/management/plugins/workbuddy//quota", want: http.StatusNotFound},
		{name: "encoded plugin id", method: http.MethodPost, target: "/v8/management/plugins/%77orkbuddy/quota", want: http.StatusNotFound},
		{name: "encoded dot segment", method: http.MethodGet, target: "/v8/management/plugins/%2e%2e/config", want: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(*fixture.upstreamPaths)
			rr := httptest.NewRecorder()
			fixture.service.ProxyV8PluginQuota(
				rr,
				httptest.NewRequest(tc.method, tc.target, nil),
				writeProxyError,
				methodNotAllowed,
			)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d (body=%q)", rr.Code, tc.want, rr.Body.String())
			}
			if len(*fixture.upstreamPaths) != before {
				t.Fatalf("%s %s reached upstream unexpectedly", tc.method, tc.target)
			}
		})
	}

	ctx, mark := WithSavedKeyMark(t.Context())
	markedReq := httptest.NewRequest(http.MethodPost, "/v8/management/plugins/workbuddy/quota", strings.NewReader(`{"auth_index":"idx-1"}`)).WithContext(ctx)
	fixture.service.ProxyV8PluginQuota(httptest.NewRecorder(), markedReq, writeProxyError, methodNotAllowed)
	if !mark.Attached() {
		t.Fatal("expected saved management key mark attached on forwarded V8 plugin quota request")
	}

	unconfiguredStore, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = unconfiguredStore.Close() })
	unconfiguredSvc := New(managerconfig.New(config.Config{}, unconfiguredStore, nil), unconfiguredStore)
	unconfiguredRR := httptest.NewRecorder()
	unconfiguredSvc.ProxyV8PluginQuota(
		unconfiguredRR,
		httptest.NewRequest(http.MethodPost, "/v8/management/plugins/workbuddy/quota", strings.NewReader(`{"auth_index":"idx-1"}`)),
		writeProxyError,
		methodNotAllowed,
	)
	if unconfiguredRR.Code != http.StatusPreconditionRequired {
		t.Fatalf("unconfigured status = %d, want %d", unconfiguredRR.Code, http.StatusPreconditionRequired)
	}
}
