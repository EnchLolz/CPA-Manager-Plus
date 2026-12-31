package fullweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
)

func TestWebAppManifestEndpointAndHTMLInjection(t *testing.T) {
	dist := fstest.MapFS{
		"index.html": {Data: testNoncedIndexHTML()},
	}
	for _, tc := range []struct {
		name     string
		prefix   string
		wantHref string
	}{
		{
			name:     "default console prefix",
			prefix:   "/console",
			wantHref: "/console/manifest.webmanifest",
		},
		{
			name:     "special character prefix",
			prefix:   "/AZaz09-._~$&+,/:;=@",
			wantHref: "/AZaz09-._~$&amp;+,/:;=@/manifest.webmanifest",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Handler{
				Snapshot: routing.RoutingSnapshot{
					State:                            routing.SnapshotVerifiedEffective,
					VerifiedEffectiveControlBasePath: tc.prefix,
					Revision:                         1,
				},
				Dist: dist,
				API:  http.NotFoundHandler(),
			}

			// HTML response carries the prefix-scoped manifest link and nonce CSP.
			htmlReq := httptest.NewRequest(http.MethodGet, tc.prefix+"/monitoring", nil)
			htmlReq.Header.Set("Accept", "text/html")
			htmlRec := httptest.NewRecorder()
			h.ServeHTTP(htmlRec, htmlReq)
			if htmlRec.Code != http.StatusOK {
				t.Fatalf("HTML status = %d, want 200", htmlRec.Code)
			}
			assertValidAdminDocumentCSP(t, htmlRec)
			if !strings.Contains(htmlRec.Header().Get("Content-Security-Policy"), "manifest-src 'self'") {
				t.Fatalf("CSP missing manifest-src 'self': %q", htmlRec.Header().Get("Content-Security-Policy"))
			}
			wantTag := `<link rel="manifest" href="` + tc.wantHref + `">`
			if !strings.Contains(htmlRec.Body.String(), wantTag) {
				t.Fatalf("HTML missing manifest link %q: %s", wantTag, htmlRec.Body.String())
			}

			// GET and HEAD on <prefix>/manifest.webmanifest succeed without Accept: text/html.
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req := httptest.NewRequest(method, tc.prefix+"/manifest.webmanifest", nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s manifest status = %d, want 200", method, rec.Code)
				}
				if got := rec.Header().Get("Content-Type"); got != "application/manifest+json; charset=utf-8" {
					t.Fatalf("%s Content-Type = %q", method, got)
				}
				if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
					t.Fatalf("%s Cache-Control = %q, want no-cache", method, got)
				}
				if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
					t.Fatalf("%s X-Content-Type-Options = %q, want nosniff", method, got)
				}
				if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
					t.Fatalf("%s Referrer-Policy = %q, want same-origin", method, got)
				}
				if got := rec.Header().Values(middleware.RobotsTagHeader); !reflect.DeepEqual(got, []string{middleware.NoIndexRobotsTag}) {
					t.Fatalf("%s X-Robots-Tag = %v", method, got)
				}
				if method == http.MethodHead {
					if rec.Body.Len() != 0 {
						t.Fatalf("HEAD manifest returned non-empty body: %q", rec.Body.String())
					}
					continue
				}
				var got webAppManifest
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("unmarshal manifest: %v (%s)", err, rec.Body.String())
				}
				want := webAppManifest{
					ID:        tc.prefix,
					Name:      "CPAMP",
					ShortName: "CPAMP",
					Display:   "standalone",
					Scope:     tc.prefix,
					StartURL:  tc.prefix,
					Icons: []webAppManifestIcon{
						{
							Src:   "/apple-touch-icon.png",
							Sizes: "180x180",
							Type:  "image/png",
						},
					},
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("manifest = %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestWebAppManifestLinkUsesCredentialsWhenEdgeAuthEnabled(t *testing.T) {
	h := Handler{
		Snapshot: routing.RoutingSnapshot{
			State:                            routing.SnapshotVerifiedEffective,
			VerifiedEffectiveControlBasePath: "/console",
			Revision:                         1,
		},
		Dist:                      fstest.MapFS{"index.html": {Data: testNoncedIndexHTML()}},
		API:                       http.NotFoundHandler(),
		EdgeAuthSameOriginCookies: true,
	}
	req := httptest.NewRequest(http.MethodGet, "/console/accounts", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	assertValidAdminDocumentCSP(t, rec)
	const wantTag = `<link rel="manifest" href="/console/manifest.webmanifest" crossorigin="use-credentials">`
	if !strings.Contains(rec.Body.String(), wantTag) {
		t.Fatalf("HTML missing credentialed manifest link %q: %s", wantTag, rec.Body.String())
	}
}

func TestWebAppManifestRejectsInvalidMethodsPathsUnverifiedAndNilDist(t *testing.T) {
	dist := fstest.MapFS{"index.html": {Data: testNoncedIndexHTML()}}
	snap := routing.RoutingSnapshot{
		State:                            routing.SnapshotVerifiedEffective,
		VerifiedEffectiveControlBasePath: "/console",
		Revision:                         1,
	}
	h := Handler{Snapshot: snap, Dist: dist, API: http.NotFoundHandler()}

	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPost, "/console/manifest.webmanifest", http.StatusMethodNotAllowed},
		{http.MethodGet, "/console/manifest.webmanifest/", http.StatusNotFound},
		{http.MethodGet, "/console/manifest.webmanifest/extra", http.StatusNotFound},
		{http.MethodGet, "/console/sub/manifest.webmanifest", http.StatusNotFound},
		{http.MethodGet, "/console/manifest%2ewebmanifest", http.StatusNotFound},
		{http.MethodGet, "/manifest.webmanifest", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
	}

	nilDist := Handler{Snapshot: snap, Dist: nil, API: http.NotFoundHandler()}
	rec := httptest.NewRecorder()
	nilDist.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/manifest.webmanifest", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil Dist manifest status = %d, want 404", rec.Code)
	}

	unverified := Handler{
		Snapshot: routing.RoutingSnapshot{State: routing.SnapshotDesiredOnly, DesiredControlBasePath: "/console"},
		Dist:     dist,
	}
	rec = httptest.NewRecorder()
	unverified.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/manifest.webmanifest", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unverified snapshot manifest status = %d, want 404", rec.Code)
	}
}

func TestBootstrapAndInitialHandlersOmitWebAppManifest(t *testing.T) {
	// Include a stray manifest link in the fixture to prove both handlers strip it.
	strayIndex := []byte(strings.Replace(
		string(testNoncedIndexHTML()),
		"</head>",
		`<link rel="apple-touch-icon" href="/apple-touch-icon.png"><link rel="manifest" href="/stale.webmanifest"></head>`,
		1,
	))
	dist := fstest.MapFS{"index.html": {Data: strayIndex}}

	t.Run("bootstrap omits manifest link and rejects manifest path", func(t *testing.T) {
		h := BootstrapHandler{Dist: dist}
		uiReq := httptest.NewRequest(http.MethodGet, bootstrap.FixedBootstrapUIPath, nil)
		uiRec := httptest.NewRecorder()
		h.ServeHTTP(uiRec, uiReq)
		if uiRec.Code != http.StatusOK {
			t.Fatalf("bootstrap UI status = %d, want 200", uiRec.Code)
		}
		assertValidAdminDocumentCSP(t, uiRec)
		if strings.Contains(uiRec.Body.String(), `rel="manifest"`) {
			t.Fatalf("bootstrap HTML unexpectedly contains manifest link: %s", uiRec.Body.String())
		}
		if !strings.Contains(uiRec.Body.String(), `rel="apple-touch-icon"`) {
			t.Fatalf("bootstrap HTML stripped unrelated link: %s", uiRec.Body.String())
		}

		manifestRec := httptest.NewRecorder()
		h.ServeHTTP(manifestRec, httptest.NewRequest(http.MethodGet, "/.well-known/cpamp-bootstrap/manifest.webmanifest", nil))
		if manifestRec.Code != http.StatusNotFound {
			t.Fatalf("bootstrap manifest path status = %d, want 404", manifestRec.Code)
		}
	})

	t.Run("initial handler omits manifest link and rejects manifest path", func(t *testing.T) {
		h := InitialHandler{Target: "/console", Dist: dist, API: http.NotFoundHandler()}
		htmlReq := httptest.NewRequest(http.MethodGet, "/console", nil)
		htmlReq.Header.Set("Accept", "text/html")
		htmlRec := httptest.NewRecorder()
		h.ServeHTTP(htmlRec, htmlReq)
		if htmlRec.Code != http.StatusOK {
			t.Fatalf("initial HTML status = %d, want 200", htmlRec.Code)
		}
		assertValidAdminDocumentCSP(t, htmlRec)
		if strings.Contains(htmlRec.Body.String(), `rel="manifest"`) {
			t.Fatalf("initial HTML unexpectedly contains manifest link: %s", htmlRec.Body.String())
		}
		if !strings.Contains(htmlRec.Body.String(), `rel="apple-touch-icon"`) {
			t.Fatalf("initial HTML stripped unrelated link: %s", htmlRec.Body.String())
		}

		manifestRec := httptest.NewRecorder()
		h.ServeHTTP(manifestRec, httptest.NewRequest(http.MethodGet, "/console/manifest.webmanifest", nil))
		if manifestRec.Code != http.StatusNotFound {
			t.Fatalf("initial manifest path status = %d, want 404", manifestRec.Code)
		}
	})
}

func TestApplyWebAppManifestLinkDeduplicatesAndPreservesOtherLinks(t *testing.T) {
	raw := []byte(`<!doctype html><html><head><link rel="apple-touch-icon" href="/apple-touch-icon.png"><link href="/a" rel='manifest'><link rel=manifest href="/b"><link rel="manifest-extra" href="/keep"></head><body></body></html>`)
	got := string(applyWebAppManifestLink(raw, "/console", false))
	if strings.Count(got, `rel="manifest"`) != 1 {
		t.Fatalf("expected single manifest link, got: %s", got)
	}
	if strings.Contains(got, `href="/a"`) || strings.Contains(got, `href="/b"`) {
		t.Fatalf("stale manifest link survived: %s", got)
	}
	if !strings.Contains(got, `rel="apple-touch-icon"`) || !strings.Contains(got, `rel="manifest-extra"`) {
		t.Fatalf("unrelated link tags were modified: %s", got)
	}
}
