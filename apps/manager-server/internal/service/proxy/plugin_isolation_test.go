package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPluginResourceFetchMetadataIsFailClosed(t *testing.T) {
	cases := []struct {
		name   string
		method string
		header map[string]string
		want   bool
	}{
		// Same-origin plugin iframe + subresources are admitted (GET/HEAD and same-origin writes).
		{"same-origin iframe", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "iframe"}, true},
		{"same-origin document", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "document"}, true},
		{"same-origin image", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "image"}, true},
		{"same-origin script", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "script"}, true},
		{"same-origin worker", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "worker"}, true},
		{"same-origin style", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "style"}, true},
		{"same-origin font", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "font"}, true},
		{"same-origin fetch", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "empty"}, true},
		{"same-origin missing dest", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{"same-origin post", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{"same-origin trace rejected", http.MethodTrace, map[string]string{"Sec-Fetch-Site": "same-origin"}, false},
		// Same-site, direct none, and non-HTTPS absent Sec-Fetch-Site admit GET/HEAD only.
		{"same-site read", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-site", "Sec-Fetch-Dest": "image"}, true},
		{"same-site write rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-site"}, false},
		{"none navigation", http.MethodGet, map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Dest": "document"}, true},
		{"none write rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "none"}, false},
		{"no fetch metadata read admitted for non-https", http.MethodGet, nil, true},
		{"no fetch metadata write rejected", http.MethodPost, nil, false},
		// Cross-site admits ONLY top-level GET/HEAD document navigation; all subresources and writes fail closed.
		{"cross-site top-level document", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document"}, true},
		{"cross-site top-level head document", http.MethodHead, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document"}, true},
		{"cross-site document post rejected", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document"}, false},
		{"cross-site iframe rejected", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "iframe"}, false},
		{"cross-site script rejected", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "script"}, false},
		{"cross-site image rejected", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "image"}, false},
		{"cross-site fetch rejected", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "empty"}, false},
		{"cross-site missing dest rejected", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		// Unknown or multi-valued Fetch Metadata headers fail closed.
		{"unknown site", http.MethodGet, map[string]string{"Sec-Fetch-Site": "bogus", "Sec-Fetch-Dest": "iframe"}, false},
		{"multi-valued site", http.MethodGet, map[string]string{"Sec-Fetch-Site": "same-origin, cross-site", "Sec-Fetch-Dest": "iframe"}, false},
		{"multi-valued dest", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document, script"}, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			req := httptest.NewRequest(testCase.method, "/v0/resource/plugins/demo/index.html", nil)
			for k, v := range testCase.header {
				req.Header.Set(k, v)
			}
			if got := pluginResourceRequestAllowed(req); got != testCase.want {
				t.Fatalf("allowed = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestPluginResourceHardeningHeadersOverridePluginResponse(t *testing.T) {
	header := http.Header{}
	header.Set("Content-Security-Policy", "sandbox allow-scripts allow-same-origin allow-top-navigation")
	header.Set("Set-Cookie", "cpamp_admin=stolen; Path=/")
	header.Add("Set-Cookie", "second=also-stolen; Path=/")
	header.Set("X-Content-Type-Options", "sniff")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Access-Control-Allow-Credentials", "true")
	header.Set("Referrer-Policy", "unsafe-url")
	header.Set("X-Frame-Options", "ALLOW-FROM https://evil.example")

	applyPluginResourceResponseHeaders(header)
	if got := header.Get("Content-Security-Policy"); got != "" {
		t.Fatalf("unexpected Content-Security-Policy: %q", got)
	}
	if cookies := header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("Set-Cookie survived hardening: %v", cookies)
	}
	if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin survived hardening: %q", got)
	}
	if got := header.Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("Access-Control-Allow-Credentials survived hardening: %q", got)
	}
	if got := header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("referrer-policy = %q, want no-referrer", got)
	}
	if got := header.Values("X-Frame-Options"); len(got) != 1 || got[0] != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %v, want [SAMEORIGIN]", got)
	}
}

func TestPluginResourceRedirectConfinedToOwnPluginPrefix(t *testing.T) {
	const prefix = "/v0/resource/plugins/demo"
	cases := []struct {
		name     string
		location string
		want     bool
	}{
		{"own asset", "/v0/resource/plugins/demo/index.html", true},
		{"own nested asset", "/v0/resource/plugins/demo/assets/app.js", true},
		{"own prefix root", "/v0/resource/plugins/demo", true},
		{"relative escape to plugins root", "../../other/index.html", false},
		{"relative within plugin", "other.js", true},
		{"relative from nested asset", "sibling.js", true},
		// A redirect is the cheapest way out of the sandbox: into the Console, into
		// another plugin, or off-origin entirely.
		{"admin document", "/console/", false},
		{"other plugin", "/v0/resource/plugins/other/index.html", false},
		{"absolute same origin", "https://cpamp.example/v0/resource/plugins/demo/x.js", false},
		{"protocol relative", "//evil.example/x.js", false},
		{"dot segment escape", "/v0/resource/plugins/demo/../../console", false},
		// Go treats `\` as an ordinary path character and a browser treats it as
		// a separator, so every one of these passes a leading-slash or prefix
		// check here and still leaves the sandbox in the browser.
		{"backslash escape", `/v0/resource/plugins/demo\..\console`, false},
		{"backslash traversal to admin", `..\..\..\..\console`, false},
		{"backslash protocol relative", `\\evil.example/x`, false},
		{"backslash into another plugin", `.\..\other\x`, false},
		{"control character", "/v0/resource/plugins/demo/x\x00.js", false},
		{"carriage return", "/v0/resource/plugins/demo/x\r\nSet-Cookie: a=b", false},
		{"empty", "", false},
		{"scheme only", "javascript:alert(1)", false},
		{"data url", "data:text/html,<script>alert(1)</script>", false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := pluginResourceRedirectAllowed(testCase.location, "/v0/resource/plugins/demo/pages/view.html", prefix); got != testCase.want {
				t.Fatalf("allowed(%q) = %v, want %v", testCase.location, got, testCase.want)
			}
		})
	}
}

func TestPluginResourceRequestPrefixIsPerPlugin(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/v0/resource/plugins/demo/index.html", "/v0/resource/plugins/demo"},
		{"/v0/resource/plugins/demo", "/v0/resource/plugins/demo"},
		{"/v0/resource/plugins/demo/", "/v0/resource/plugins/demo"},
		{"/v0/resource/plugins/", ""},
		{"/v0/resource/plugins", ""},
		{"/v0/management/plugins", ""},
	}
	for _, testCase := range cases {
		if got := pluginResourceRequestPrefix(testCase.path); got != testCase.want {
			t.Fatalf("prefix(%q) = %q, want %q", testCase.path, got, testCase.want)
		}
	}
}

// A plugin response must not be able to set directives that act on the whole
// Control origin, nor grant the Control origin's credentials to another origin.
// The allowlist keeps the document's own representation and drops everything
// else, then non-sandbox hardening headers are applied.
func TestPluginResourceHardeningDropsOriginWideDirectives(t *testing.T) {
	header := http.Header{}
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Length", "128")
	header.Set("Content-Encoding", "gzip")
	header.Set("Content-Language", "en")
	header.Set("Content-Disposition", "inline")
	header.Set("ETag", `"v1"`)
	header.Set("Last-Modified", "Wed, 21 Oct 2026 07:28:00 GMT")
	header.Set("Cache-Control", "no-cache")
	header.Set("Expires", "0")
	header.Set("Vary", "Accept-Encoding")
	header.Set("Accept-Ranges", "bytes")
	header.Set("Content-Range", "bytes 0-127/128")

	dropped := []string{
		"Clear-Site-Data",
		"NEL",
		"Report-To",
		"Reporting-Endpoints",
		"Strict-Transport-Security",
		"Alt-Svc",
		"Access-Control-Allow-Credentials",
		"Access-Control-Allow-Origin",
		"Set-Cookie",
		"Set-Cookie2",
		"Permissions-Policy",
		"Public-Key-Pins",
		"Service-Worker-Allowed",
		"Link",
		"Refresh",
		"Content-Security-Policy",
	}
	for _, name := range dropped {
		header.Set(name, "default")
	}
	header.Set("X-Frame-Options", "DENY")

	applyPluginResourceResponseHeaders(header)

	for _, name := range dropped {
		if values := header.Values(name); len(values) != 0 {
			t.Fatalf("%s survived hardening: %v", name, values)
		}
	}
	if values := header.Values("X-Frame-Options"); len(values) != 1 || values[0] != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %v, want [SAMEORIGIN]", values)
	}
	for _, name := range []string{
		"Content-Type", "Content-Length", "Content-Encoding", "Content-Language",
		"Content-Disposition", "ETag", "Last-Modified", "Cache-Control", "Expires",
		"Vary", "Accept-Ranges", "Content-Range",
	} {
		if got := header.Get(name); got == "" {
			t.Fatalf("%s was dropped from the document representation", name)
		}
	}
	header.Set("Location", "/v0/resource/plugins/demo/next.js")
	applyPluginResourceResponseHeaders(header)
	if got := header.Get("Location"); got != "/v0/resource/plugins/demo/next.js" {
		t.Fatalf("validated Location was dropped: %q", got)
	}
	header.Add("Location", "/console/")
	applyPluginResourceResponseHeaders(header)
	if got := header.Values("Location"); len(got) != 0 {
		t.Fatalf("multi-valued Location survived defensive hardening: %v", got)
	}
	if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("referrer-policy = %q, want no-referrer", got)
	}
}

func TestPluginResourceRequestAllowedNilAndNonCanonicalGuards(t *testing.T) {
	if pluginResourceRequestAllowed(nil) {
		t.Fatal("nil request must fail closed")
	}
	if pluginResourceRequestAllowed(&http.Request{Method: http.MethodGet}) {
		t.Fatal("nil URL/header map must fail closed")
	}
	nonCanon := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/%2e%2e/index.html", nil)
	nonCanon.Header.Set("Sec-Fetch-Site", "same-origin")
	if pluginResourceRequestAllowed(nonCanon) {
		t.Fatal("non-canonical path must fail closed")
	}
}
