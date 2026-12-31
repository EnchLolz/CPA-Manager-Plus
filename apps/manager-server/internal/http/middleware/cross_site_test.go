package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
)

func TestRejectCrossSiteAdmin(t *testing.T) {
	exempt := func(r *http.Request) bool {
		return r != nil && r.URL != nil && r.URL.Path == "/v0/resource/plugins/demo/page.html"
	}
	reached := false
	handler := RejectCrossSiteAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}), exempt)

	cases := []struct {
		name    string
		path    string
		site    string
		dest    string
		want    int
		reached bool
	}{
		// A sandboxed plugin document is an opaque origin: the browser labels its
		// admin API calls cross-site. This is the case the middleware exists for.
		{"plugin fetch to admin api", "/v0/management/config", "cross-site", "empty", http.StatusForbidden, false},
		{"plugin fetch without dest", "/v0/management/plugins", "cross-site", "", http.StatusForbidden, false},
		{"plugin xhr to canonical api", "/console/api/v2/cpamp/config", "cross-site", "empty", http.StatusForbidden, false},
		// The admin UI's own calls must keep working.
		{"admin same-origin fetch", "/v0/management/config", "same-origin", "empty", http.StatusOK, true},
		{"admin same-site fetch", "/v0/management/config", "same-site", "empty", http.StatusOK, true},
		{"user typed url", "/v0/management/config", "none", "empty", http.StatusOK, true},
		// A non-browser client sends no Fetch Metadata at all; the transport's
		// existing contract keeps it working.
		{"cli client", "/v0/management/config", "", "", http.StatusOK, true},
		// A cross-site navigation, image or script is not an admin data call and
		// must not become a hard failure.
		{"cross-site navigation", "/console/", "cross-site", "document", http.StatusOK, true},
		{"cross-site image", "/favicon.ico", "cross-site", "image", http.StatusOK, true},
		// Plugin resources carry their own fail-closed policy, which admits a
		// cross-site request from the sandbox.
		{"plugin resource exempt", "/v0/resource/plugins/demo/page.html", "cross-site", "empty", http.StatusOK, true},
		{"exempt path same-origin", "/v0/resource/plugins/demo/page.html", "same-origin", "script", http.StatusOK, true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			reached = false
			request := httptest.NewRequest(http.MethodGet, testCase.path, nil)
			if testCase.site != "" {
				request.Header.Set("Sec-Fetch-Site", testCase.site)
			}
			if testCase.dest != "" {
				request.Header.Set("Sec-Fetch-Dest", testCase.dest)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != testCase.want {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.want)
			}
			if reached != testCase.reached {
				t.Fatalf("inner handler reached = %v, want %v", reached, testCase.reached)
			}
			if recorder.Code == http.StatusForbidden {
				if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
					t.Fatalf("rejection cacheable: %q", got)
				}
			}
		})
	}
}

func TestRejectCrossSiteAdminWithoutExemption(t *testing.T) {
	handler := RejectCrossSiteAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), nil)
	request := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/page.html", nil)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
}

func TestRejectCrossSiteAdminBlocksOpaqueOriginBeforeCORSAndAuth(t *testing.T) {
	exempt := func(r *http.Request) bool {
		return r != nil && r.URL != nil && r.URL.Path == "/v0/resource/plugins/demo/data.json"
	}
	corsCfg := config.Config{CORSOrigins: []string{"*"}}
	reached := false
	inner := WithCORS(corsCfg, func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	handler := RejectCrossSiteAdmin(inner, exempt)

	cases := []struct {
		name    string
		method  string
		path    string
		origins []string
		dest    string
		want    int
		reached bool
	}{
		{
			name:    "opaque origin fetch to management api without sec-fetch-site",
			method:  http.MethodGet,
			path:    "/v0/management/config",
			origins: []string{"null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "opaque origin uppercase and whitespace to canonical v2 api",
			method:  http.MethodPost,
			path:    "/console/api/v2/cpamp/config",
			origins: []string{"  NULL  "},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "opaque origin cors preflight blocked before WithCORS",
			method:  http.MethodOptions,
			path:    "/api/manager/status",
			origins: []string{"null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "opaque origin skips document navigation exemption",
			method:  http.MethodPost,
			path:    "/console/",
			origins: []string{"null"},
			dest:    "document",
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "multiple origin headers containing null rejected",
			method:  http.MethodGet,
			path:    "/v8/management/credentials",
			origins: []string{"http://192.168.1.50:18317", "null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "opaque origin on v8 plugin quota rejected",
			method:  http.MethodPost,
			path:    "/v8/management/plugins/workbuddy/quota",
			origins: []string{"null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "comma-folded origin header containing null rejected",
			method:  http.MethodGet,
			path:    "/v0/management/plugins",
			origins: []string{"http://192.168.1.50:18317, null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "non-canonical plugin path with opaque origin rejected",
			method:  http.MethodGet,
			path:    "/v0/resource/plugins/../management/config",
			origins: []string{"null"},
			want:    http.StatusForbidden,
			reached: false,
		},
		{
			name:    "canonical plugin resource with opaque origin allowed through to proxy policy",
			method:  http.MethodGet,
			path:    "/v0/resource/plugins/demo/data.json",
			origins: []string{"null"},
			want:    http.StatusOK,
			reached: true,
		},
		{
			name:    "same-origin lan http admin request with concrete origin allowed",
			method:  http.MethodGet,
			path:    "/v0/management/config",
			origins: []string{"http://192.168.1.50:18317"},
			want:    http.StatusOK,
			reached: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached = false
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(""))
			req.Header.Set("Authorization", "Bearer cpamp_admin_test_token")
			for _, origin := range tc.origins {
				req.Header.Add("Origin", origin)
			}
			if tc.dest != "" {
				req.Header.Set("Sec-Fetch-Dest", tc.dest)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if reached != tc.reached {
				t.Fatalf("inner handler reached = %v, want %v", reached, tc.reached)
			}
			if rec.Code == http.StatusForbidden {
				if got := rec.Header().Get("Cache-Control"); got != "no-store" {
					t.Fatalf("Cache-Control = %q, want no-store", got)
				}
				if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
					t.Fatalf("rejected opaque-origin response emitted Access-Control-Allow-Origin = %q", got)
				}
			}
		})
	}
}
