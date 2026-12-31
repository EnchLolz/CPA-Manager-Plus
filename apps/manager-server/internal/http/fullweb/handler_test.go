package fullweb

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

func TestNonRootPathnameStaticAPIAndFailureOwnership(t *testing.T) {
	snapshot := routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: "/phase4-test", Revision: 1}
	apiPath, _ := snapshot.CanonicalPublicAPIPath("technical-probe")
	h := Handler{Snapshot: snapshot, Dist: fstest.MapFS{
		"index.html":                {Data: []byte(`<html><script src="./assets/index-AbCd1234.js"></script><script type="application/json">__CPAMP_ROUTING_CONTEXT__</script></html>`)},
		"assets/index-AbCd1234.js":  {Data: []byte(`console.log('technical carrier')`)},
		"assets/index-AbCd1234.css": {Data: []byte(`body{color:black}`)},
	}, API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != apiPath {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"technical":true}`))
	})}
	for _, item := range []struct {
		path, mime, cache string
		status            int
	}{
		{"/phase4-test/technical-route", "text/html", "no-cache", 200},
		{"/phase4-test/technical-route", "text/html", "no-cache", 200}, // direct refresh
		{"/phase4-test", "text/html", "no-cache", 200},
		{"/phase4-test/", "text/plain", "no-cache", 404},
		{"/phase4-test/assets/index-AbCd1234.js", "javascript", "immutable", 200},
		{"/phase4-test/assets/index-AbCd1234.css", "text/css", "immutable", 200},
		{apiPath, "application/json", "no-cache", 200},
		{"/phase4-test/api/v2/missing", "application/json", "no-cache", 404},
		{"/phase4-test/api/v1/missing", "text/plain", "no-cache", 404},
		{"/phase4-test/api", "text/plain", "no-cache", 404},
		{"/phase4-test/api//v2/test", "text/plain", "no-cache", 404},
		{"/phase4-test/api%2fv2/test", "text/plain", "no-cache", 404},
		{"/phase4-test/assets/missing-AbCd1234.js", "text/plain", "no-cache", 404},
		{"/phase4-test/assets/missing.png", "text/plain", "no-cache", 404},
		{"/phase4-test/assets", "text/plain", "no-cache", 404},
		{"/phase4-test/missing.svg", "text/plain", "no-cache", 404},
		{"/phase4-test//technical-route", "text/plain", "no-cache", 404},
		{"/phase4-test/technical-route/", "text/plain", "no-cache", 404},
		{"/phase4-test/../v1/models", "text/plain", "no-cache", 404},
		{"/phase4-test-lookalike/technical-route", "text/plain", "no-cache", 404},
	} {
		t.Run(item.path, func(t *testing.T) {
			r := httptest.NewRequest("GET", item.path, nil)
			r.Header.Set("Accept", "text/html") // API/asset failure must survive HTML Accept
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != item.status || !strings.Contains(w.Header().Get("Content-Type"), item.mime) || !strings.Contains(w.Header().Get("Cache-Control"), item.cache) {
				t.Fatalf("response %d %v %s", w.Code, w.Header(), w.Body.String())
			}
			if w.Header().Get("Location") != "" {
				t.Fatal("unexpected redirect")
			}
			if item.status == 404 && strings.Contains(w.Body.String(), "<html>") {
				t.Fatal("SPA swallowed failure")
			}
			if item.mime == "text/html" {
				if !strings.Contains(w.Body.String(), `src="/phase4-test/assets/index-AbCd1234.js"`) || !strings.Contains(w.Body.String(), `"verifiedEffectiveControlBasePath":"/phase4-test"`) {
					t.Fatal(w.Body.String())
				}
				if got := w.Header().Get("Referrer-Policy"); got != "same-origin" {
					t.Fatalf("Referrer-Policy = %q, want same-origin", got)
				}
			}
		})
	}
	r := httptest.NewRequest("GET", "/phase4-test/technical-route", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("non-navigation received HTML")
	}
}

func TestStaticMountRequiresVerifiedAuthority(t *testing.T) {
	for _, state := range []routing.SnapshotState{routing.SnapshotUnknown, routing.SnapshotUnavailable, routing.SnapshotDesiredOnly, routing.SnapshotStale, routing.SnapshotVerifiedEffective} {
		h := Handler{Snapshot: routing.RoutingSnapshot{State: state, DesiredControlBasePath: "/phase4-test"}}
		r := httptest.NewRequest("GET", "/phase4-test/technical-route", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("state %s activated static", state)
		}
	}
}

func TestStaticAndAPIRejectUnserializableAuthority(t *testing.T) {
	h := Handler{
		Snapshot: routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: "/控制", Revision: 1},
		Dist:     fstest.MapFS{"index.html": {Data: []byte("<html>must not serve</html>")}},
		API:      http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("invalid authority reached API") }),
	}
	for _, target := range []string{"/控制/technical-route", "/%E6%8E%A7%E5%88%B6/technical-route", "/%E6%8E%A7%E5%88%B6/api/v2/technical-probe"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 || strings.Contains(w.Body.String(), "<html>") || w.Header().Get("Location") != "" {
			t.Fatalf("invalid authority activated or redirected: %s: %d %v", target, w.Code, w.Header())
		}
	}
}

func TestStablePrefixAcrossHTMLAssetsAndAPI(t *testing.T) {
	const prefix = "/AZaz09-._~$&+,/:;=@"
	h := Handler{
		Snapshot: routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: prefix, Revision: 1},
		Dist: fstest.MapFS{
			"index.html":               {Data: []byte(`<html><script src="./assets/index-AbCd1234.js"></script></html>`)},
			"assets/index-AbCd1234.js": {Data: []byte("// carrier")},
		},
		API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }),
	}
	for _, item := range []struct {
		suffix string
		status int
	}{
		{"", 200}, {"/technical-route", 200}, {"/technical-route", 200},
		{"/assets/index-AbCd1234.js", 200}, {"/api/v2/probe", 204},
		{"/", 404}, {"/api/v2/probe/", 404},
	} {
		r := httptest.NewRequest(http.MethodGet, prefix+item.suffix, nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != item.status || w.Header().Get("Location") != "" {
			t.Fatalf("stable prefix %s: %d %v", item.suffix, w.Code, w.Header())
		}
	}
}

func TestConsoleHTMLResponsesCarrySameOriginReferrerPolicy(t *testing.T) {
	dist := fstest.MapFS{
		"index.html": {Data: []byte(`<html><head></head><body><script>__CPAMP_ROUTING_CONTEXT__</script></body></html>`)},
	}
	h := Handler{
		Snapshot: routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: "/console", Revision: 1},
		Dist:     dist,
		API:      http.NotFoundHandler(),
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/console/plugins", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", method, rec.Code)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
			t.Fatalf("%s Referrer-Policy = %q, want same-origin", method, got)
		}
	}

	initial := InitialHandler{Target: "/console", Dist: dist, API: http.NotFoundHandler()}
	initReq := httptest.NewRequest(http.MethodGet, "/console", nil)
	initReq.Header.Set("Accept", "text/html")
	initRec := httptest.NewRecorder()
	initial.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("InitialHandler status = %d, want 200", initRec.Code)
	}
	if got := initRec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("InitialHandler Referrer-Policy = %q, want same-origin", got)
	}
}

func TestConsoleHTMLAssetsAPIAndFailuresCarrySingleNoIndexRobotsTag(t *testing.T) {
	want := []string{middleware.NoIndexRobotsTag}
	snapshot := routing.RoutingSnapshot{
		State:                            routing.SnapshotVerifiedEffective,
		VerifiedEffectiveControlBasePath: "/console",
		Revision:                         1,
	}
	apiPath, _ := snapshot.CanonicalPublicAPIPath("probe")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add(middleware.RobotsTagHeader, "index, follow")
		w.Header().Add(middleware.RobotsTagHeader, middleware.NoIndexRobotsTag)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != apiPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	dist := fstest.MapFS{
		"index.html":               {Data: []byte(`<html><head></head><body><script>__CPAMP_ROUTING_CONTEXT__</script></body></html>`)},
		"assets/index-AbCd1234.js": {Data: []byte(`console.log("ok")`)},
	}
	h := Handler{
		Snapshot: snapshot,
		Dist:     dist,
		API:      httputil.NewSingleHostReverseProxy(upstreamURL),
	}

	for _, tc := range []struct {
		method string
		path   string
		accept string
		status int
	}{
		{http.MethodGet, "/console", "text/html", http.StatusOK},
		{http.MethodHead, "/console", "text/html", http.StatusOK},
		{http.MethodGet, "/console/assets/index-AbCd1234.js", "*/*", http.StatusOK},
		{http.MethodGet, apiPath, "application/json", http.StatusOK},
		{http.MethodGet, "/console/api/v2/missing", "application/json", http.StatusNotFound},
		{http.MethodGet, "/console/missing.js", "text/html", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.accept != "" {
			req.Header.Set("Accept", tc.accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
		if got := rec.Header().Values(middleware.RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s %s X-Robots-Tag = %v, want %v", tc.method, tc.path, got, want)
		}
	}

	invalidInitial := InitialHandler{Target: "/invalid/nested", Dist: dist}
	initRec := httptest.NewRecorder()
	invalidInitial.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/invalid/nested", nil))
	if initRec.Code != http.StatusNotFound {
		t.Fatalf("invalid InitialHandler status = %d, want 404", initRec.Code)
	}
	if got := initRec.Header().Values(middleware.RobotsTagHeader); !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid InitialHandler X-Robots-Tag = %v, want %v", got, want)
	}
}
