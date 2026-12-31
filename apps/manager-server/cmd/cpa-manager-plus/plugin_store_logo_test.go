package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
)

type logoTestRoundTripper func(*http.Request) (*http.Response, error)

func (f logoTestRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestFreshPluginStoreLogoEndpoint(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'}

	cache := pluginstore.NewLogoCacheWithOptions(pluginstore.LogoCacheOptions{
		Client: &http.Client{
			Transport: logoTestRoundTripper(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/bad.png") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/html"}},
						Body:       io.NopCloser(strings.NewReader("<html>not an image</html>")),
					}, nil
				}
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        http.Header{"Content-Type": []string{"image/png"}},
					Body:          io.NopCloser(bytes.NewReader(pngBytes)),
					ContentLength: int64(len(pngBytes)),
				}, nil
			}),
		},
	})

	goodToken, ok := cache.Register("https://cdn.example.com/good.png")
	if !ok {
		t.Fatal("failed to register good logo URL")
	}
	badToken, ok := cache.Register("https://cdn.example.com/bad.png")
	if !ok {
		t.Fatal("failed to register bad logo URL")
	}

	app := newInstallationTestApplication(t)
	markFreshProductComplete(t, app)
	app.legacyApp.ProxyService.SetLogoCache(cache)

	prefix := currentInstallManagementAPIV2Prefix + "plugins/store-logo/"

	// Unauthenticated request -> 401.
	unauthReq := httptest.NewRequest(http.MethodGet, prefix+goodToken, nil)
	unauthRR := httptest.NewRecorder()
	app.canonicalAPI(unauthRR, unauthReq)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthRR.Code)
	}

	// Wrong methods -> 405 with Allow: GET.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead} {
		req := httptest.NewRequest(method, prefix+goodToken, nil)
		req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
		rr := httptest.NewRecorder()
		app.canonicalAPI(rr, req)
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("method %s status = %d, want 405", method, rr.Code)
		}
		if got := rr.Header().Get("Allow"); got != http.MethodGet {
			t.Fatalf("method %s Allow = %q, want GET", method, got)
		}
	}

	// Query string and trailing '?' -> 400.
	for _, target := range []string{prefix + goodToken + "?v=1", prefix + goodToken + "?"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
		rr := httptest.NewRecorder()
		app.canonicalAPI(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("target %q status = %d, want 400", target, rr.Code)
		}
	}

	// Non-canonical encoded path -> 400.
	encodedToken := fmt.Sprintf("%%%02x%s", goodToken[0], goodToken[1:])
	encReq := httptest.NewRequest(http.MethodGet, prefix+encodedToken, nil)
	encReq.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
	encRR := httptest.NewRecorder()
	app.canonicalAPI(encRR, encReq)
	if encRR.Code != http.StatusBadRequest {
		t.Fatalf("encoded path status = %d, want 400", encRR.Code)
	}

	// Invalid, unregistered, and rejected upstream tokens -> 404 with Cache-Control: no-store.
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"uppercase", strings.ToUpper(goodToken)},
		{"short", "deadbeef"},
		{"nested path", goodToken + "/extra"},
		{"unregistered", strings.Repeat("0", 32)},
		{"upstream rejected", badToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, prefix+tc.token, nil)
			req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
			rr := httptest.NewRecorder()
			app.canonicalAPI(rr, req)
			if rr.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rr.Code)
			}
			if got := rr.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		})
	}

	// Authenticated valid token -> 200 with exact headers and bytes.
	okReq := httptest.NewRequest(http.MethodGet, prefix+goodToken, nil)
	okReq.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
	okRR := httptest.NewRecorder()
	app.canonicalAPI(okRR, okReq)
	if okRR.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", okRR.Code, okRR.Body.String())
	}
	if !bytes.Equal(okRR.Body.Bytes(), pngBytes) {
		t.Fatalf("body mismatch: got %d bytes, want %d bytes", okRR.Body.Len(), len(pngBytes))
	}
	wantHeaders := map[string]string{
		"Content-Type":                 "image/png",
		"X-Content-Type-Options":       "nosniff",
		"Content-Security-Policy":      "default-src 'none'; sandbox",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Vary":                         "Authorization",
		"Cache-Control":                "private, max-age=1800",
		"Content-Length":               strconv.Itoa(len(pngBytes)),
	}
	for k, want := range wantHeaders {
		if got := okRR.Header().Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}
}

func TestServePluginStoreLogoNilCache(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/console/api/v2/plugins/store-logo/"+strings.Repeat("a", 32), nil)
	rr := httptest.NewRecorder()
	servePluginStoreLogo(rr, req, strings.Repeat("a", 32), nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestUpgradePluginStoreLogoCacheWiring(t *testing.T) {
	var nilSrv *upgradeCanonicalServer
	if nilSrv.pluginStoreLogoCache() != nil {
		t.Fatal("expected nil cache for nil upgradeCanonicalServer")
	}

	srvNoApp := &upgradeCanonicalServer{}
	if srvNoApp.pluginStoreLogoCache() != nil {
		t.Fatal("expected nil cache when appCtx is nil")
	}

	proxyService := proxysvc.New(nil)
	customCache := pluginstore.NewLogoCache()
	proxyService.SetLogoCache(customCache)

	srv := &upgradeCanonicalServer{
		appCtx: &app.Context{ProxyService: proxyService},
	}
	if got := srv.pluginStoreLogoCache(); got != customCache {
		t.Fatal("expected upgradeCanonicalServer.pluginStoreLogoCache() to return ProxyService.LogoCache()")
	}
}
