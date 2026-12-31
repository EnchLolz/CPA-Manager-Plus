package httpapi

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

func TestBrandResourcesUsePinnedBlobsWithoutAuthorityOrAuthentication(t *testing.T) {
	ledger, err := os.ReadFile("../../../../tests/fixtures/phase4-routing/route-owners.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Resources []struct{ Path, Blob, MIME, CacheControl string } `json:"fixedBrandResources"`
	}
	if err := json.Unmarshal(ledger, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Resources) != 2 {
		t.Fatal("exactly two resources required")
	}
	for _, asset := range fixture.Resources {
		data, err := fs.ReadFile(embeddedPanel, "web"+asset.Path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(data))), data...))
		if hex.EncodeToString(sum[:]) != asset.Blob {
			t.Fatalf("blob mismatch %s", asset.Path)
		}
		targets := []string{asset.Path}
		if asset.Path == "/favicon.ico" {
			targets = append(targets, "/favicon.ico?v=2")
		}
		for _, target := range targets {
			for _, method := range []string{"GET", "HEAD"} {
				r := httptest.NewRequest(method, target, nil)
				w := httptest.NewRecorder()
				ProtectBrandResources(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("fell through") })).ServeHTTP(w, r)
				if w.Code != 200 || w.Header().Get("Content-Type") != asset.MIME || w.Header().Get("Cache-Control") != asset.CacheControl || w.Header().Get("Location") != "" {
					t.Fatal(w.Code, w.Header())
				}
				if got, want := w.Header().Values(middleware.RobotsTagHeader), []string{middleware.NoIndexRobotsTag}; !reflect.DeepEqual(got, want) {
					t.Fatalf("brand %s %s X-Robots-Tag = %v, want %v", method, target, got, want)
				}
				if method == "HEAD" && w.Body.Len() != 0 {
					t.Fatal("HEAD has body")
				}
				if method == "GET" && !strings.EqualFold(hex.EncodeToString(w.Body.Bytes()), hex.EncodeToString(data)) {
					t.Fatal("asset body changed")
				}
			}
		}
	}
}

func TestBrandMissingDisabledAndNegativeRequests(t *testing.T) {
	for _, assets := range []fs.FS{nil, fstest.MapFS{}} {
		for _, p := range []string{"/favicon.ico", "/apple-touch-icon.png"} {
			r := httptest.NewRequest("GET", p, nil)
			w := httptest.NewRecorder()
			brandHandler(assets).ServeHTTP(w, r)
			if w.Code != 404 || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "<html") {
				t.Fatal(w.Code, w.Body.String())
			}
			if got, want := w.Header().Values(middleware.RobotsTagHeader), []string{middleware.NoIndexRobotsTag}; !reflect.DeepEqual(got, want) {
				t.Fatalf("missing brand %s X-Robots-Tag = %v, want %v", p, got, want)
			}
		}
	}
	for _, method := range []string{"GET", "HEAD", "POST", "PUT"} {
		for _, p := range []string{"/favicon.ico", "/apple-touch-icon.png", "/favicon.ico/x", "/favicon.ico-lookalike", "/%66avicon.ico", "/favicon%2eico", "/favicon.ico/../favicon.ico", "/apple-touch-icon.png/", "/apple-touch-icon.png%2fchild"} {
			r := httptest.NewRequest(method, p, nil)
			if routing.ExactBrandResource(r) {
				continue
			}
			called := false
			h := ProtectBrandResources(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(418) }))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if !called || w.Code != 418 {
				t.Fatalf("exception leaked to %s %s", method, p)
			}
		}
	}
	for _, p := range []string{"/favicon.ico", "/favicon.ico/control", "/apple-touch-icon.png", "/apple-touch-icon.png/control"} {
		s := routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, Revision: 1, VerifiedEffectiveControlBasePath: p}
		if s.Validate() == nil {
			t.Fatalf("brand collision accepted: %s", p)
		}
	}
}

// Required after the real build/staging path; ordinary source-only Go runs do
// not pretend an absent generated dist is a packaged artifact.
func TestPackagedFullWebDist(t *testing.T) {
	if os.Getenv("CPAMP_FULLWEB_PACKAGED_TEST") != "1" {
		t.Skip("run after npm run build with CPAMP_FULLWEB_PACKAGED_TEST=1")
	}
	h := FullWebHandler(routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: "/phase4-test", Revision: 1}, nil)
	r := httptest.NewRequest("GET", "/phase4-test/technical-route", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("packaged HTML %d", w.Code)
	}
	refs := regexp.MustCompile(`(?:src|href)="(/phase4-test/assets/[^"]+)"`).FindAllStringSubmatch(w.Body.String(), -1)
	if len(refs) == 0 {
		t.Fatal("packaged HTML has no hashed assets")
	}
	for _, ref := range refs {
		asset := httptest.NewRecorder()
		h.ServeHTTP(asset, httptest.NewRequest("GET", ref[1], nil))
		if asset.Code != 200 || asset.Body.Len() == 0 || strings.Contains(asset.Header().Get("Content-Type"), "text/html") || !strings.Contains(asset.Header().Get("Cache-Control"), "immutable") {
			t.Fatal(ref[1], asset.Code, asset.Header())
		}
	}

	bh := BootstrapWebHandler()
	br := httptest.NewRequest("GET", "/.well-known/cpamp-bootstrap/ui", nil)
	br.Header.Set("Accept", "text/html")
	bw := httptest.NewRecorder()
	bh.ServeHTTP(bw, br)
	if bw.Code != 200 {
		t.Fatalf("packaged Bootstrap HTML %d", bw.Code)
	}
	bRefs := regexp.MustCompile(`(?:src|href)="(/\.well-known/cpamp-bootstrap/assets/[^"]+)"`).FindAllStringSubmatch(bw.Body.String(), -1)
	if len(bRefs) == 0 {
		t.Fatal("packaged Bootstrap HTML has no hashed assets")
	}
	for _, ref := range bRefs {
		asset := httptest.NewRecorder()
		bh.ServeHTTP(asset, httptest.NewRequest("GET", ref[1], nil))
		if asset.Code != 200 || asset.Body.Len() == 0 || strings.Contains(asset.Header().Get("Content-Type"), "text/html") || !strings.Contains(asset.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(ref[1], asset.Code, asset.Header())
		}
	}

	// BootstrapHandler.loadingGraph() admits the lazy offline license dialog by
	// its exact Vite manifest key. The real packaged manifest must still carry
	// that key and the Bootstrap asset route must serve its emitted JS and CSS.
	packagedDist, err := fs.Sub(embeddedPanel, "web/fullweb")
	if err != nil {
		t.Fatalf("packaged Bootstrap dist: %v", err)
	}
	rawManifest, err := fs.ReadFile(packagedDist, ".vite/manifest.json")
	if err != nil {
		t.Fatalf("packaged Bootstrap manifest: %v", err)
	}
	var packagedManifest map[string]struct {
		File string   `json:"file"`
		CSS  []string `json:"css"`
	}
	if err := json.Unmarshal(rawManifest, &packagedManifest); err != nil {
		t.Fatalf("packaged Bootstrap manifest: %v", err)
	}
	licenseDialog, ok := packagedManifest["../src/components/common/LicenseNoticesDialog.tsx"]
	if !ok || licenseDialog.File == "" || len(licenseDialog.CSS) == 0 || !strings.HasPrefix(licenseDialog.File, "assets/") {
		t.Fatalf("packaged Bootstrap manifest missing LicenseNoticesDialog entry: %+v", licenseDialog)
	}
	licenseAssets := append([]string{licenseDialog.File}, licenseDialog.CSS...)
	for _, asset := range licenseAssets {
		if !strings.HasPrefix(asset, "assets/") {
			t.Fatalf("packaged LicenseNoticesDialog asset must live under assets/: %s", asset)
		}
		path := bootstrap.FixedBootstrapAssetsPath + strings.TrimPrefix(asset, "assets/")
		rec := httptest.NewRecorder()
		bh.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Body.Len() == 0 || strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("packaged Bootstrap LicenseNoticesDialog asset %s: %d %v", path, rec.Code, rec.Header())
		}
	}
}

// Optional local-only browser carrier using the same compiled embed. No
// production flag, configuration source, database or Bootstrap flow exists.
func TestFullWebBrowserCarrier(t *testing.T) {
	addr := os.Getenv("CPAMP_BROWSER_CARRIER_ADDR")
	if addr == "" {
		t.Skip("explicit non-production browser carrier only")
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	full := FullWebHandler(routing.RoutingSnapshot{State: routing.SnapshotVerifiedEffective, VerifiedEffectiveControlBasePath: "/phase4-test", Revision: 1}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/phase4-test/api/v2/technical-probe" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"technical":true}`))
	}))
	h := ProtectBrandResources(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panel/management.html" {
			data, err := os.ReadFile("../../../web/dist/panel/management.html")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			w.Write(data)
			return
		}
		full.ServeHTTP(w, r)
	}))
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Logf("NON-PRODUCTION carrier http://%s/phase4-test/technical-route", listener.Addr())
	<-time.After(3 * time.Minute)
}

func TestFullWebHandlersPropagateEdgeAuthSameOriginCookiesEnv(t *testing.T) {
	snap := routing.RoutingSnapshot{
		State:                            routing.SnapshotVerifiedEffective,
		VerifiedEffectiveControlBasePath: "/edge-check",
		Revision:                         1,
	}

	checkMeta := func(want bool) {
		t.Helper()
		bw := httptest.NewRecorder()
		br := httptest.NewRequest(http.MethodGet, "/.well-known/cpamp-bootstrap/ui", nil)
		BootstrapWebHandler().ServeHTTP(bw, br)
		if bw.Code == http.StatusOK {
			if got := strings.Contains(bw.Body.String(), `name="cpamp-edge-auth-same-origin-cookies" content="true"`); got != want {
				t.Fatalf("BootstrapWebHandler meta=%t, want %t", got, want)
			}
		}

		fw := httptest.NewRecorder()
		fr := httptest.NewRequest(http.MethodGet, "/edge-check", nil)
		fr.Header.Set("Accept", "text/html")
		FullWebHandler(snap, nil).ServeHTTP(fw, fr)
		if fw.Code == http.StatusOK {
			if got := strings.Contains(fw.Body.String(), `name="cpamp-edge-auth-same-origin-cookies" content="true"`); got != want {
				t.Fatalf("FullWebHandler meta=%t, want %t", got, want)
			}
		}

		iw := httptest.NewRecorder()
		ir := httptest.NewRequest(http.MethodGet, "/edge-initial", nil)
		ir.Header.Set("Accept", "text/html")
		InitialFullWebHandler("/edge-initial", nil).ServeHTTP(iw, ir)
		if iw.Code == http.StatusOK {
			if got := strings.Contains(iw.Body.String(), `name="cpamp-edge-auth-same-origin-cookies" content="true"`); got != want {
				t.Fatalf("InitialFullWebHandler meta=%t, want %t", got, want)
			}
		}
	}

	t.Setenv(config.EdgeAuthSameOriginCookiesEnvKey, "")
	checkMeta(false)

	t.Setenv(config.EdgeAuthSameOriginCookiesEnvKey, "1")
	checkMeta(true)
}
