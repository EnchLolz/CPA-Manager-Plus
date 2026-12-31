package fullweb

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
)

func testNoncedIndexHTML() []byte {
	return []byte(`<!doctype html><html><head>` +
		`<script id="cpamp-routing-context" type="application/json" nonce="` + cspNoncePlaceholder + `">__CPAMP_ROUTING_CONTEXT__</script>` +
		`</head><body><div id="root"></div>` +
		`<script type="module" src="./assets/index-AbCd1234.js" nonce="` + cspNoncePlaceholder + `"></script>` +
		`</body></html>`)
}

func assertValidAdminDocumentCSP(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	policy := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "script-src 'nonce-") || !strings.Contains(policy, "'strict-dynamic'") {
		t.Fatalf("unexpected Content-Security-Policy: %q", policy)
	}
	nonce := policy[strings.Index(policy, "'nonce-")+len("'nonce-"):]
	nonce = nonce[:strings.IndexByte(nonce, '\'')]
	if nonce == "" {
		t.Fatalf("missing nonce in Content-Security-Policy: %q", policy)
	}
	body := rec.Body.String()
	if strings.Contains(body, cspNoncePlaceholder) {
		t.Fatalf("nonce placeholder survived response: %s", body)
	}
	if strings.Count(body, `nonce="`+nonce+`"`) != 2 {
		t.Fatalf("expected 2 nonced scripts matching %q, got body: %s", nonce, body)
	}
}

func TestEdgeAuthSameOriginCookiesMetaOptInPreservesCSPAndDefaultOff(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":               {Data: testNoncedIndexHTML()},
		"assets/index-AbCd1234.js": {Data: []byte("console.log('ok');")},
	}
	snap := routing.RoutingSnapshot{
		State:                            routing.SnapshotVerifiedEffective,
		VerifiedEffectiveControlBasePath: "/console",
		Revision:                         1,
	}

	const wantMeta = `<meta name="cpamp-edge-auth-same-origin-cookies" content="true">`

	t.Run("bootstrap default omits meta and keeps nonce CSP", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, bootstrap.FixedBootstrapUIPath, nil)
		w := httptest.NewRecorder()
		BootstrapHandler{Dist: dist}.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if strings.Contains(w.Body.String(), EdgeAuthSameOriginCookiesMetaName) {
			t.Fatalf("unexpected edge-auth meta tag by default: %s", w.Body.String())
		}
		assertValidAdminDocumentCSP(t, w)
	})

	t.Run("bootstrap opt-in injects meta and keeps nonce CSP", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, bootstrap.FixedBootstrapUIPath, nil)
		w := httptest.NewRecorder()
		BootstrapHandler{Dist: dist, EdgeAuthSameOriginCookies: true}.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if strings.Count(w.Body.String(), wantMeta) != 1 {
			t.Fatalf("expected single edge-auth meta tag in bootstrap HTML: %s", w.Body.String())
		}
		assertValidAdminDocumentCSP(t, w)
	})

	t.Run("canonical handler default omits meta and opt-in injects meta", func(t *testing.T) {
		for _, enabled := range []bool{false, true} {
			r := httptest.NewRequest(http.MethodGet, "/console/dashboard", nil)
			r.Header.Set("Accept", "text/html")
			w := httptest.NewRecorder()
			Handler{Snapshot: snap, Dist: dist, EdgeAuthSameOriginCookies: enabled}.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("enabled=%t status = %d, want 200", enabled, w.Code)
			}
			gotMeta := strings.Contains(w.Body.String(), wantMeta)
			if gotMeta != enabled {
				t.Fatalf("enabled=%t gotMeta=%t body=%s", enabled, gotMeta, w.Body.String())
			}
			assertValidAdminDocumentCSP(t, w)
		}
	})

	t.Run("initial handler default omits meta and opt-in injects meta", func(t *testing.T) {
		for _, enabled := range []bool{false, true} {
			r := httptest.NewRequest(http.MethodGet, "/initial", nil)
			r.Header.Set("Accept", "text/html")
			w := httptest.NewRecorder()
			InitialHandler{Target: "/initial", Dist: dist, EdgeAuthSameOriginCookies: enabled}.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("enabled=%t status = %d, want 200", enabled, w.Code)
			}
			gotMeta := strings.Contains(w.Body.String(), wantMeta)
			if gotMeta != enabled {
				t.Fatalf("enabled=%t gotMeta=%t body=%s", enabled, gotMeta, w.Body.String())
			}
			assertValidAdminDocumentCSP(t, w)
		}
	})
}

func TestApplyEdgeAuthSameOriginCookiesMetaFallbackAndDeduplication(t *testing.T) {
	noHead := []byte(`<html><body><div id="root"></div></body></html>`)
	injected := string(applyEdgeAuthSameOriginCookiesMeta(noHead, true))
	if !strings.Contains(injected, `<html><meta name="cpamp-edge-auth-same-origin-cookies" content="true"><body>`) {
		t.Fatalf("unexpected fallback injection: %s", injected)
	}

	duplicate := []byte(`<html><head><meta name="cpamp-edge-auth-same-origin-cookies" content="false"></head></html>`)
	if got := string(applyEdgeAuthSameOriginCookiesMeta(duplicate, false)); got != `<html><head></head></html>` {
		t.Fatalf("disabled did not strip stale meta: %s", got)
	}
	if got := string(applyEdgeAuthSameOriginCookiesMeta(duplicate, true)); strings.Count(got, EdgeAuthSameOriginCookiesMetaName) != 1 || !strings.Contains(got, `content="true"`) {
		t.Fatalf("enabled did not normalize duplicate meta: %s", got)
	}
}
