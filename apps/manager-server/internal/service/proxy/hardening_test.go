package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxyV8PluginQuotaStripsUpstreamSetCookie(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=evil; Path=/")
		w.Header().Set("Set-Cookie2", "legacy=evil; Path=/")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"quota":{}}`))
	})
	methodNotAllowed := func(w http.ResponseWriter) { http.Error(w, "method not allowed", http.StatusMethodNotAllowed) }
	req := httptest.NewRequest(http.MethodGet, "/v8/management/plugins/demo/quota", nil)
	rr := httptest.NewRecorder()
	fixture.service.ProxyV8PluginQuota(rr, req, writeProxyError, methodNotAllowed)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("Set-Cookie leaked: %v", got)
	}
	if got := rr.Header().Values("Set-Cookie2"); len(got) != 0 {
		t.Fatalf("Set-Cookie2 leaked: %v", got)
	}
}

func TestProxyPluginManagementStripsUpstreamSetCookie(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=evil; Path=/")
		w.Header().Set("Set-Cookie2", "legacy=evil; Path=/")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v8/management/plugins" {
			_, _ = w.Write([]byte(`{"plugins":[{"id":"thirdparty-demo","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/thirdparty-demo/status"}]}],"plugins_enabled":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	req := httptest.NewRequest(http.MethodGet, "/v0/management/thirdparty-demo/status", nil)
	rr := httptest.NewRecorder()
	fixture.service.ProxyPluginManagement(rr, req, writeProxyError)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("Set-Cookie leaked: %v", got)
	}
	if got := rr.Header().Values("Set-Cookie2"); len(got) != 0 {
		t.Fatalf("Set-Cookie2 leaked: %v", got)
	}
}

func TestProxyModelListStripsUpstreamSetCookie(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Set-Cookie", "session=evil; Path=/")
		w.Header().Set("Set-Cookie2", "legacy=evil; Path=/")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-test"}]}`))
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rr := httptest.NewRecorder()
	fixture.service.ProxyModelList(rr, req, writeProxyError, func(w http.ResponseWriter) {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("Set-Cookie leaked: %v", got)
	}
	if got := rr.Header().Values("Set-Cookie2"); len(got) != 0 {
		t.Fatalf("Set-Cookie2 leaked: %v", got)
	}
}

func TestProxyV8ConfigReadReassertsIdentityEncodingAfterSanitize(t *testing.T) {
	var gotEncoding string
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		gotEncoding = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	methodNotAllowed := func(w http.ResponseWriter) { http.Error(w, "method not allowed", http.StatusMethodNotAllowed) }
	for _, path := range []string{cpaV8ConfigPath, cpaV8ConfigYAMLPath, cpaV8ConfigAccessAPIKeysPath} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		// A caller smuggling Connection: Accept-Encoding must not be able to make
		// sanitizeUpstreamProxyHeaders strip the identity encoding.
		req.Header.Set("Connection", "Accept-Encoding")
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		fixture.service.ProxyV8Management(rr, req, writeProxyError, methodNotAllowed)
		if gotEncoding != "identity" {
			t.Fatalf("%s upstream Accept-Encoding = %q, want identity", path, gotEncoding)
		}
	}
}

func TestProxyPluginManagementWithCallerAuthRejectsDisallowedMethod(t *testing.T) {
	var upstreamHits int
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("TRACE", "/v0/management/thirdparty-demo/status", nil)
	rr := httptest.NewRecorder()
	fixture.service.ProxyPluginManagementWithCallerAuth(rr, req, writeProxyError)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rr.Code)
	}
	if upstreamHits != 0 {
		t.Fatalf("disallowed verb reached upstream %d times", upstreamHits)
	}
}

func TestIsNonCanonicalProxyNamespaceRequestIsCaseInsensitiveForMixedCasePaths(t *testing.T) {
	for _, target := range []string{"/V8/management//config", "/V0/Management//auth-files", "/V8/Management//config"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if !IsNonCanonicalProxyNamespaceRequest(req) {
			t.Fatalf("IsNonCanonicalProxyNamespaceRequest(%q) = false, want true", target)
		}
	}
	_ = strings.TrimSpace
}
