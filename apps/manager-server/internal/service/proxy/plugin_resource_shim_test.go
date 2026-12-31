package proxy

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPluginRouteShimAssetContainsNoClosingScriptSequence(t *testing.T) {
	if strings.TrimSpace(pluginRouteShimJS) == "" {
		t.Fatal("embedded plugin_route_shim.js is empty")
	}
	if strings.Contains(strings.ToLower(pluginRouteShimJS), "</script") {
		t.Fatal("embedded plugin_route_shim.js must not contain literal </script sequence")
	}
	if !strings.Contains(string(pluginRouteShimScriptTag), `<script data-cpamp-plugin-route-shim="1">`) {
		t.Fatalf("unexpected script tag prefix: %q", string(pluginRouteShimScriptTag[:64]))
	}
}

func TestFindPluginShimInsertionOffsetMatrix(t *testing.T) {
	bom := "\xEF\xBB\xBF"
	markerTag := `<script data-cpamp-plugin-route-shim="1">/* existing */</script>`

	cases := []struct {
		name        string
		html        string
		wantPrefix  string
		wantSuffix  string
		wantAlready bool
	}{
		{
			name:       "standard head",
			html:       `<!doctype html><html><head><script src="app.js"></script></head><body>ok</body></html>`,
			wantPrefix: `<!doctype html><html><head>`,
			wantSuffix: `<script src="app.js"></script></head><body>ok</body></html>`,
		},
		{
			name:       "head with quoted greater-than attribute",
			html:       `<!doctype html><html><head data-x="a>b" title='c>d'><meta charset="utf-8"></head></html>`,
			wantPrefix: `<!doctype html><html><head data-x="a>b" title='c>d'><meta charset="utf-8">`,
			wantSuffix: `</head></html>`,
		},
		{
			name:       "uppercase HEAD",
			html:       `<HTML><HEAD><title>Demo</title></HEAD><BODY></BODY></HTML>`,
			wantPrefix: `<HTML><HEAD>`,
			wantSuffix: `<title>Demo</title></HEAD><BODY></BODY></HTML>`,
		},
		{
			name:       "head inside HTML comment ignored",
			html:       `<!-- <head>fake</head> --><html><head><meta name="v" content="1"></head></html>`,
			wantPrefix: `<!-- <head>fake</head> --><html><head>`,
			wantSuffix: `<meta name="v" content="1"></head></html>`,
		},
		{
			name:       "head inside script raw text ignored and inserted before first script",
			html:       `<html><script>const s = "<head></head>";</script><head></head></html>`,
			wantPrefix: `<html>`,
			wantSuffix: `<script>const s = "<head></head>";</script><head></head></html>`,
		},
		{
			name:       "head inside textarea ignored",
			html:       `<html><textarea><head>fake</head></textarea><head><title>Real</title></head></html>`,
			wantPrefix: `<html><textarea><head>fake</head></textarea><head>`,
			wantSuffix: `<title>Real</title></head></html>`,
		},
		{
			name:       "head inside title ignored",
			html:       `<html><title><head>fake</head></title><head><meta charset="utf-8"></head></html>`,
			wantPrefix: `<html><title><head>fake</head></title><head><meta charset="utf-8">`,
			wantSuffix: `</head></html>`,
		},
		{
			name:       "head inside style xmp iframe ignored",
			html:       `<html><style>/*<head>*/</style><xmp><head></xmp><iframe><head></iframe><head><meta></head></html>`,
			wantPrefix: `<html><style>/*<head>*/</style><xmp><head></xmp><iframe><head></iframe><head>`,
			wantSuffix: `<meta></head></html>`,
		},
		{
			name:       "malformed script before head inserts before script",
			html:       `<!doctype html><script>boot()</script><head><meta></head><body></body>`,
			wantPrefix: `<!doctype html>`,
			wantSuffix: `<script>boot()</script><head><meta></head><body></body>`,
		},
		{
			name:       "missing head with html inserts after html",
			html:       `<!doctype html><html lang="en"><body><p>hi</p></body></html>`,
			wantPrefix: `<!doctype html><html lang="en">`,
			wantSuffix: `<body><p>hi</p></body></html>`,
		},
		{
			name:       "missing head with script before html inserts before script",
			html:       `<script>early()</script><html><body>ok</body></html>`,
			wantPrefix: ``,
			wantSuffix: `<script>early()</script><html><body>ok</body></html>`,
		},
		{
			name:       "doctype only without html or head",
			html:       `<!DOCTYPE html><div>fragment</div>`,
			wantPrefix: `<!DOCTYPE html>`,
			wantSuffix: `<div>fragment</div>`,
		},
		{
			name:       "plain html fragment without doctype html or head",
			html:       `<div id="app">hello</div>`,
			wantPrefix: ``,
			wantSuffix: `<div id="app">hello</div>`,
		},
		{
			name:       "UTF-8 BOM preserved before fragment",
			html:       bom + `<div id="app">hello</div>`,
			wantPrefix: bom,
			wantSuffix: `<div id="app">hello</div>`,
		},
		{
			name:       "UTF-8 BOM preserved before head",
			html:       bom + `<!doctype html><html><head><title>x</title></head></html>`,
			wantPrefix: bom + `<!doctype html><html><head>`,
			wantSuffix: `<title>x</title></head></html>`,
		},
		{
			name:        "real marker script suppresses insertion",
			html:        `<!doctype html><html><head>` + markerTag + `<script src="app.js"></script></head></html>`,
			wantAlready: true,
		},
		{
			name:        "real marker script with single quotes and uppercase attribute suppresses insertion",
			html:        `<html><head><SCRIPT type="text/javascript" DATA-CPAMP-PLUGIN-ROUTE-SHIM='1'></SCRIPT></head></html>`,
			wantAlready: true,
		},
		{
			name:        "real marker script after earlier script still suppresses insertion",
			html:        `<html><script>a()</script><head>` + markerTag + `</head></html>`,
			wantAlready: true,
		},
		{
			name:       "marker text inside HTML comment does not suppress",
			html:       `<!-- ` + markerTag + ` --><html><head><title>ok</title></head></html>`,
			wantPrefix: `<!-- ` + markerTag + ` --><html><head>`,
			wantSuffix: `<title>ok</title></head></html>`,
		},
		{
			name:       "marker text inside script raw text does not suppress",
			html:       `<html><head><script>const tag = '<script data-cpamp-plugin-route-shim="1">';</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<script>const tag = '<script data-cpamp-plugin-route-shim="1">';</script></head></html>`,
		},
		{
			name:       "marker text inside textarea does not suppress",
			html:       `<html><head><textarea>` + markerTag + `</textarea></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<textarea>` + markerTag + `</textarea></head></html>`,
		},
		{
			name:       "non-1 marker attribute value does not suppress",
			html:       `<html><head><script data-cpamp-plugin-route-shim="0"></script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<script data-cpamp-plugin-route-shim="0"></script></head></html>`,
		},
		{
			name:       "meta charset preserved before injected shim",
			html:       `<!doctype html><html><head><meta charset="utf-8"><script src="app.js"></script></head></html>`,
			wantPrefix: `<!doctype html><html><head><meta charset="utf-8">`,
			wantSuffix: `<script src="app.js"></script></head></html>`,
		},
		{
			name:       "meta http-equiv content-type charset preserved before injected shim",
			html:       `<!doctype html><html><head><meta http-equiv="Content-Type" content="text/html; charset=utf-8"><script src="app.js"></script></head></html>`,
			wantPrefix: `<!doctype html><html><head><meta http-equiv="Content-Type" content="text/html; charset=utf-8">`,
			wantSuffix: `<script src="app.js"></script></head></html>`,
		},
		{
			name:       "base href preserved before injected shim",
			html:       `<!doctype html><html><head><base href="/v0/resource/plugins/demo/"><script src="app.js"></script></head></html>`,
			wantPrefix: `<!doctype html><html><head><base href="/v0/resource/plugins/demo/">`,
			wantSuffix: `<script src="app.js"></script></head></html>`,
		},
		{
			name:       "script before meta charset still inserts before script",
			html:       `<!doctype html><html><head><script src="app.js"></script><meta charset="utf-8"></head></html>`,
			wantPrefix: `<!doctype html><html><head>`,
			wantSuffix: `<script src="app.js"></script><meta charset="utf-8"></head></html>`,
		},
		{
			name:       "CSP meta before charset and base stays after head",
			html:       `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="script-src 'self'"><meta charset="utf-8"><base href="/"></head></html>`,
			wantPrefix: `<!doctype html><html><head>`,
			wantSuffix: `<meta http-equiv="Content-Security-Policy" content="script-src 'self'"><meta charset="utf-8"><base href="/"></head></html>`,
		},
		{
			name:       "meta charset before CSP stays after charset and before CSP",
			html:       `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="script-src 'self'"><base href="/"></head></html>`,
			wantPrefix: `<!doctype html><html><head><meta charset="utf-8">`,
			wantSuffix: `<meta http-equiv="Content-Security-Policy" content="script-src 'self'"><base href="/"></head></html>`,
		},
		{
			name:       "headless doctype meta charset then script inserts after meta charset",
			html:       `<!doctype html><meta charset="utf-8"><script>app()</script>`,
			wantPrefix: `<!doctype html><meta charset="utf-8">`,
			wantSuffix: `<script>app()</script>`,
		},
		{
			name:       "headless doctype executable script before meta charset inserts before script",
			html:       `<!doctype html><script>boot()</script><meta charset="utf-8">`,
			wantPrefix: `<!doctype html>`,
			wantSuffix: `<script>boot()</script><meta charset="utf-8">`,
		},
		{
			name:       "headless doctype non-executable data script before meta charset keeps meta charset before shim",
			html:       `<!doctype html><script type="application/ld+json">{"@type":"WebPage"}</script><meta charset="utf-8"><script>app()</script>`,
			wantPrefix: `<!doctype html><script type="application/ld+json">{"@type":"WebPage"}</script><meta charset="utf-8">`,
			wantSuffix: `<script>app()</script>`,
		},
		{
			name:       "non-executable JSON script before meta charset inserts after meta charset and before executable script",
			html:       `<html><head><script type="application/json">{"a":1}</script><meta charset="utf-8"><script>app()</script></head></html>`,
			wantPrefix: `<html><head><script type="application/json">{"a":1}</script><meta charset="utf-8">`,
			wantSuffix: `<script>app()</script></head></html>`,
		},
		{
			name:       "module script counts as executable",
			html:       `<head><script type="module" src="app.js"></script></head>`,
			wantPrefix: `<head>`,
			wantSuffix: `<script type="module" src="app.js"></script></head>`,
		},
		{
			name:       "uppercase JS MIME script with parameters counts as executable",
			html:       `<head><script type="TEXT/JAVASCRIPT; charset=utf-8" src="app.js"></script></head>`,
			wantPrefix: `<head>`,
			wantSuffix: `<script type="TEXT/JAVASCRIPT; charset=utf-8" src="app.js"></script></head>`,
		},
		{
			name:       "template script type is non-executable",
			html:       `<head><script type="text/template"><div></div></script><meta charset="utf-8"><script>app()</script></head>`,
			wantPrefix: `<head><script type="text/template"><div></div></script><meta charset="utf-8">`,
			wantSuffix: `<script>app()</script></head>`,
		},
		{
			name:       "importmap script is non-executable",
			html:       `<head><script type="importmap">{"imports":{}}</script><meta charset="utf-8"><script>app()</script></head>`,
			wantPrefix: `<head><script type="importmap">{"imports":{}}</script><meta charset="utf-8">`,
			wantSuffix: `<script>app()</script></head>`,
		},
		{
			name:       "meta charset inside template inert does not move insertion",
			html:       `<html><head><template><meta charset="gbk"></template><script>a()</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<template><meta charset="gbk"></template><script>a()</script></head></html>`,
		},
		{
			name:       "meta charset after body not treated as head charset",
			html:       `<html><head><script>a()</script></head><body><meta charset="utf-8"></body></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<script>a()</script></head><body><meta charset="utf-8"></body></html>`,
		},
		{
			name:       "HTML5 abrupt comment closer --!> ends the comment",
			html:       `<!-- comment --!><head><script>a()</script></head>`,
			wantPrefix: `<!-- comment --!><head>`,
			wantSuffix: `<script>a()</script></head>`,
		},
		{
			name:       "marker inside noscript does not suppress",
			html:       `<html><head><noscript>` + markerTag + `</noscript><script>a()</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<noscript>` + markerTag + `</noscript><script>a()</script></head></html>`,
		},
		{
			name:       "marker inside template does not suppress and template is not the first script",
			html:       `<html><head><template>` + markerTag + `</template><script>a()</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<template>` + markerTag + `</template><script>a()</script></head></html>`,
		},
		{
			name:       "nested templates with marker do not suppress",
			html:       `<html><head><template><template></template>` + markerTag + `</template><script>a()</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<template><template></template>` + markerTag + `</template><script>a()</script></head></html>`,
		},
		{
			name:       "marker inside plaintext does not suppress",
			html:       `<html><head><plaintext>` + markerTag + `</head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<plaintext>` + markerTag + `</head></html>`,
		},
		{
			name:       "marker inside noembed and noframes does not suppress",
			html:       `<html><head><noembed>` + markerTag + `</noembed><noframes>` + markerTag + `</noframes><script>a()</script></head></html>`,
			wantPrefix: `<html><head>`,
			wantSuffix: `<noembed>` + markerTag + `</noembed><noframes>` + markerTag + `</noframes><script>a()</script></head></html>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.html)
			offset, already := findPluginShimInsertionOffset(raw)
			if already != tc.wantAlready {
				t.Fatalf("alreadyInjected = %v, want %v (offset=%d)", already, tc.wantAlready, offset)
			}
			if tc.wantAlready {
				return
			}
			if offset < 0 || offset > len(raw) {
				t.Fatalf("offset %d out of bounds [0, %d]", offset, len(raw))
			}
			if gotPrefix := string(raw[:offset]); gotPrefix != tc.wantPrefix {
				t.Fatalf("prefix = %q, want %q", gotPrefix, tc.wantPrefix)
			}
			if gotSuffix := string(raw[offset:]); gotSuffix != tc.wantSuffix {
				t.Fatalf("suffix = %q, want %q", gotSuffix, tc.wantSuffix)
			}
		})
	}
}

func TestPluginResourceShimRequestPreparation(t *testing.T) {
	t.Run("HTML document request sets identity encoding and strips conditional validators", func(t *testing.T) {
		var (
			gotAcceptEncoding  string
			gotIfNoneMatch     string
			gotIfModifiedSince string
		)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEncoding = r.Header.Get("Accept-Encoding")
			gotIfNoneMatch = r.Header.Get("If-None-Match")
			gotIfModifiedSince = r.Header.Get("If-Modified-Since")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"etag-1"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<!doctype html><html><head></head><body>hi</body></html>`))
		})

		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		req.Header.Set("Connection", "Accept-Encoding")
		req.Header.Set("If-None-Match", `"etag-1"`)
		req.Header.Set("If-Modified-Since", "Wed, 21 Oct 2025 07:28:00 GMT")

		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if gotAcceptEncoding != "identity" {
			t.Fatalf("upstream Accept-Encoding = %q, want identity", gotAcceptEncoding)
		}
		if gotIfNoneMatch != "" || gotIfModifiedSince != "" {
			t.Fatalf(
				"expected conditional headers stripped, got If-None-Match=%q If-Modified-Since=%q",
				gotIfNoneMatch, gotIfModifiedSince,
			)
		}
		// Original request headers must not be mutated.
		if req.Header.Get("If-None-Match") != `"etag-1"` {
			t.Fatalf("caller request was mutated: If-None-Match=%q", req.Header.Get("If-None-Match"))
		}
	})

	t.Run("range request on a document iframe preserves Range If-Range and encoding headers", func(t *testing.T) {
		var (
			gotAcceptEncoding  string
			gotIfNoneMatch     string
			gotIfModifiedSince string
			gotRange           string
			gotIfRange         string
		)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEncoding = r.Header.Get("Accept-Encoding")
			gotIfNoneMatch = r.Header.Get("If-None-Match")
			gotIfModifiedSince = r.Header.Get("If-Modified-Since")
			gotRange = r.Header.Get("Range")
			gotIfRange = r.Header.Get("If-Range")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Range", "bytes 0-99/300")
			w.Header().Set("Content-Length", "100")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"pdf-etag"`)
			w.Header().Set("Cache-Control", "public, max-age=60")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte(strings.Repeat("a", 100)))
		})

		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/manual.html")
		req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Encoding", "gzip, br")
		req.Header.Set("If-None-Match", `"pdf-etag"`)
		req.Header.Set("If-Modified-Since", "Wed, 21 Oct 2025 07:28:00 GMT")
		req.Header.Set("Range", "bytes=0-99")
		req.Header.Set("If-Range", `"pdf-etag"`)

		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if gotAcceptEncoding != "gzip, br" {
			t.Fatalf("upstream Accept-Encoding = %q, want %q", gotAcceptEncoding, "gzip, br")
		}
		if gotRange != "bytes=0-99" || gotIfRange != `"pdf-etag"` {
			t.Fatalf("range headers should be preserved, got Range=%q If-Range=%q", gotRange, gotIfRange)
		}
		if gotIfNoneMatch != `"pdf-etag"` || gotIfModifiedSince != "Wed, 21 Oct 2025 07:28:00 GMT" {
			t.Fatalf(
				"conditional headers should be preserved, got If-None-Match=%q If-Modified-Since=%q",
				gotIfNoneMatch, gotIfModifiedSince,
			)
		}
		if rec.Header().Get("ETag") != `"pdf-etag"` || rec.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf(
				"range response caching headers altered: ETag=%q Cache-Control=%q",
				rec.Header().Get("ETag"), rec.Header().Get("Cache-Control"),
			)
		}
		if rec.Header().Get("Content-Range") != "bytes 0-99/300" {
			t.Fatalf("Content-Range = %q, want preserved", rec.Header().Get("Content-Range"))
		}
	})

	t.Run("non-HTML static JS request preserves conditional, range, and Accept-Encoding headers", func(t *testing.T) {
		var (
			gotAcceptEncoding  string
			gotIfNoneMatch     string
			gotIfModifiedSince string
			gotRange           string
			gotIfRange         string
		)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEncoding = r.Header.Get("Accept-Encoding")
			gotIfNoneMatch = r.Header.Get("If-None-Match")
			gotIfModifiedSince = r.Header.Get("If-Modified-Since")
			gotRange = r.Header.Get("Range")
			gotIfRange = r.Header.Get("If-Range")
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("ETag", `"js-v1"`)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`console.log("ok");`))
		})

		req := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/app.js", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "script")
		req.Header.Set("Accept", "*/*")
		req.Header.Set("Accept-Encoding", "gzip, br")
		req.Header.Set("If-None-Match", `"js-v1"`)
		req.Header.Set("If-Modified-Since", "Wed, 21 Oct 2025 07:28:00 GMT")
		req.Header.Set("Range", "bytes=0-15")
		req.Header.Set("If-Range", `"js-v1"`)

		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		if gotAcceptEncoding != "gzip, br" {
			t.Fatalf("upstream Accept-Encoding = %q, want %q", gotAcceptEncoding, "gzip, br")
		}
		if gotIfNoneMatch != `"js-v1"` || gotIfModifiedSince != "Wed, 21 Oct 2025 07:28:00 GMT" || gotRange != "bytes=0-15" || gotIfRange != `"js-v1"` {
			t.Fatalf(
				"non-HTML headers should be preserved, got If-None-Match=%q If-Modified-Since=%q Range=%q If-Range=%q",
				gotIfNoneMatch, gotIfModifiedSince, gotRange, gotIfRange,
			)
		}
		if rec.Header().Get("ETag") != `"js-v1"` {
			t.Fatalf("JS ETag = %q, want %q", rec.Header().Get("ETag"), `"js-v1"`)
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("JS Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), "public, max-age=3600")
		}
	})
}

func TestShouldPreparePluginResourceShimRequestMatrix(t *testing.T) {
	newRequest := func(method string, headers map[string]string) *http.Request {
		req := httptest.NewRequest(method, "/v0/resource/plugins/demo/index.html", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}

	cases := []struct {
		name    string
		method  string
		headers map[string]string
		want    bool
	}{
		{"document iframe", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "iframe"}, true},
		{"document navigation", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "document"}, true},
		{"absent dest and accept", http.MethodGet, nil, true},
		{"empty dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "empty", "Accept": "*/*"}, false},
		{"script dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "script", "Accept": "*/*"}, false},
		{"style dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "style"}, false},
		{"image dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "image"}, false},
		{"worker dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "worker"}, false},
		{"manifest dest", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "manifest"}, false},
		{"range on iframe", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "iframe", "Range": "bytes=0-99"}, false},
		{"range on document", http.MethodGet, map[string]string{"Sec-Fetch-Dest": "document", "Range": "bytes=0-"}, false},
		{"accept text/html", http.MethodGet, map[string]string{"Accept": "text/html"}, true},
		{"accept text wildcard", http.MethodGet, map[string]string{"Accept": "text/*"}, true},
		{"accept any wildcard", http.MethodGet, map[string]string{"Accept": "*/*"}, true},
		{"accept empty value", http.MethodGet, map[string]string{"Accept": ""}, true},
		{"accept html q=0 excluded", http.MethodGet, map[string]string{"Accept": "text/html;q=0, application/json"}, false},
		{"accept html q=0.0 excluded", http.MethodGet, map[string]string{"Accept": "text/html;q=0.0, application/json"}, false},
		{"accept text wildcard q=0.000 excluded", http.MethodGet, map[string]string{"Accept": "text/*;q=0.000"}, false},
		{"accept html q=0 excludes even with wildcard allowed", http.MethodGet, map[string]string{"Accept": "text/html;q=0, */*;q=0.8"}, false},
		{"accept text wildcard q=0 excludes even with any wildcard allowed", http.MethodGet, map[string]string{"Accept": "text/*;q=0, */*"}, false},
		{"accept html q=0 with later duplicate allowed q", http.MethodGet, map[string]string{"Accept": "text/html;q=0, text/html;q=0.5"}, true},
		{"accept html allowed overrides text wildcard q=0", http.MethodGet, map[string]string{"Accept": "text/*;q=0, text/html;q=0.5"}, true},
		{"accept json only", http.MethodGet, map[string]string{"Accept": "application/json"}, false},
		{"accept png only", http.MethodGet, map[string]string{"Accept": "image/png"}, false},
		{"post not eligible", http.MethodPost, map[string]string{"Sec-Fetch-Dest": "document"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldPreparePluginResourceShimRequest(newRequest(tc.method, tc.headers)); got != tc.want {
				t.Fatalf("shouldPreparePluginResourceShimRequest = %v, want %v", got, tc.want)
			}
		})
	}
	if shouldPreparePluginResourceShimRequest(nil) {
		t.Fatal("nil request must not be prepared")
	}
}

func TestPluginResourceShimHTMLTransformationAndHeaders(t *testing.T) {
	originalHTML := `<!doctype html><html><head><script src="main.js"></script></head><body>ok</body></html>`
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", `"html-v1"`)
		w.Header().Set("Last-Modified", "Wed, 21 Oct 2025 07:28:00 GMT")
		w.Header().Set("Expires", "Thu, 21 Oct 2027 07:28:00 GMT")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Set-Cookie", "plugin_sid=abc; Path=/")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(originalHTML))
	})

	req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
	}

	wantBody := `<!doctype html><html><head>` + string(pluginRouteShimScriptTag) + `<script src="main.js"></script></head><body>ok</body></html>`
	if gotBody := rec.Body.String(); gotBody != wantBody {
		t.Fatalf("body mismatch:\ngot len=%d\nwant len=%d", len(gotBody), len(wantBody))
	}

	hdr := rec.Header()
	if got := hdr.Get("Content-Length"); got != strconv.Itoa(len(wantBody)) {
		t.Fatalf("Content-Length = %q, want %q", got, strconv.Itoa(len(wantBody)))
	}
	if got := hdr.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	for _, removed := range []string{"ETag", "Last-Modified", "Expires", "Accept-Ranges", "Content-Range", "Transfer-Encoding", "Set-Cookie"} {
		if got := hdr.Get(removed); got != "" {
			t.Fatalf("expected %s stripped, got %q", removed, got)
		}
	}
	if got := hdr.Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if got := hdr.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := hdr.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

func TestPluginResourceShimPassthroughMatrix(t *testing.T) {
	t.Run("non-HTML JS CSS JSON PNG passthrough with caching headers preserved", func(t *testing.T) {
		assets := []struct {
			path        string
			contentType string
			dest        string
			accept      string
			body        []byte
		}{
			{"/v0/resource/plugins/demo/app.js", "application/javascript", "script", "*/*", []byte(`<head>not html</head>`)},
			{"/v0/resource/plugins/demo/app.css", "text/css", "style", "text/css,*/*;q=0.1", []byte(`/* <head> */ body{}`)},
			{"/v0/resource/plugins/demo/data.json", "application/json", "empty", "application/json", []byte(`{"html":"<head></head>"}`)},
			{"/v0/resource/plugins/demo/icon.png", "image/png", "image", "image/png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}},
		}

		for _, asset := range assets {
			t.Run(asset.contentType, func(t *testing.T) {
				fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", asset.contentType)
					w.Header().Set("ETag", `"asset-etag"`)
					w.Header().Set("Cache-Control", "public, max-age=600")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(asset.body)
				})
				req := httptest.NewRequest(http.MethodGet, asset.path, nil)
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				req.Header.Set("Sec-Fetch-Dest", asset.dest)
				req.Header.Set("Accept", asset.accept)
				rec := httptest.NewRecorder()
				fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d", rec.Code)
				}
				if !bytes.Equal(rec.Body.Bytes(), asset.body) {
					t.Fatalf("asset body altered: got %x, want %x", rec.Body.Bytes(), asset.body)
				}
				if rec.Header().Get("ETag") != `"asset-etag"` {
					t.Fatalf("ETag = %q, want %q", rec.Header().Get("ETag"), `"asset-etag"`)
				}
				if rec.Header().Get("Cache-Control") != "public, max-age=600" {
					t.Fatalf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), "public, max-age=600")
				}
			})
		}
	})

	t.Run("compressed gzip and br HTML responses pass through untouched", func(t *testing.T) {
		var gzBuf bytes.Buffer
		gz := gzip.NewWriter(&gzBuf)
		_, _ = gz.Write([]byte(`<html><head></head><body>gzipped</body></html>`))
		_ = gz.Close()

		encodings := []struct {
			encoding string
			payload  []byte
		}{
			{"gzip", gzBuf.Bytes()},
			{"br", []byte{0x1b, 0x05, 0x00, 0x00, 0x24, 0x01, 0x02}},
		}

		for _, enc := range encodings {
			t.Run(enc.encoding, func(t *testing.T) {
				fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.Header().Set("Content-Encoding", enc.encoding)
					w.Header().Set("ETag", `"enc-etag"`)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(enc.payload)
				})
				req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
				rec := httptest.NewRecorder()
				fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d", rec.Code)
				}
				if !bytes.Equal(rec.Body.Bytes(), enc.payload) {
					t.Fatalf("compressed payload altered")
				}
				if rec.Header().Get("Content-Encoding") != enc.encoding {
					t.Fatalf("Content-Encoding = %q, want %q", rec.Header().Get("Content-Encoding"), enc.encoding)
				}
				if rec.Header().Get("ETag") != `"enc-etag"` {
					t.Fatalf("ETag = %q, want %q", rec.Header().Get("ETag"), `"enc-etag"`)
				}
			})
		}
	})

	t.Run("Content-Disposition attachment passes through untouched", func(t *testing.T) {
		body := []byte(`<html><head></head><body>download</body></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="report.html"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/report.html")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("attachment body altered: got %q, want %q", rec.Body.String(), string(body))
		}
	})

	t.Run("non-UTF-8 charsets pass through untouched", func(t *testing.T) {
		for _, charset := range []string{"utf-16", "utf-16le", "gbk", "shift_jis"} {
			t.Run(charset, func(t *testing.T) {
				body := []byte{0xFF, 0xFE, '<', 0x00, 'h', 0x00, 'e', 0x00, 'a', 0x00, 'd', 0x00, '>', 0x00}
				fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html; charset="+charset)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(body)
				})
				req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
				rec := httptest.NewRecorder()
				fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d", rec.Code)
				}
				if !bytes.Equal(rec.Body.Bytes(), body) {
					t.Fatalf("charset=%s body altered", charset)
				}
			})
		}
	})

	t.Run("HEAD request passes through untouched", func(t *testing.T) {
		const htmlLen = 42
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Length", strconv.Itoa(htmlLen))
			w.Header().Set("ETag", `"head-etag"`)
			w.WriteHeader(http.StatusOK)
		})
		req := sandboxResourceRequest(http.MethodHead, "/v0/resource/plugins/demo/index.html")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD response body len = %d, want 0", rec.Body.Len())
		}
		if rec.Header().Get("Content-Length") != strconv.Itoa(htmlLen) {
			t.Fatalf("HEAD Content-Length = %q, want %d", rec.Header().Get("Content-Length"), htmlLen)
		}
		if rec.Header().Get("ETag") != `"head-etag"` {
			t.Fatalf("HEAD ETag = %q, want %q", rec.Header().Get("ETag"), `"head-etag"`)
		}
	})

	t.Run("Content-Range response passes through untouched", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":  []string{"text/html; charset=utf-8"},
				"Content-Range": []string{"bytes 0-19/100"},
			},
			Body:          io.NopCloser(strings.NewReader(`<html><head></head>`)),
			ContentLength: 19,
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(got) != `<html><head></head>` {
			t.Fatalf("Content-Range response was modified: %q", string(got))
		}
	})
}

type trackingReadCloser struct {
	reader io.Reader
	closed atomic.Int32
}

func (t *trackingReadCloser) Read(p []byte) (int, error) {
	return t.reader.Read(p)
}

func (t *trackingReadCloser) Close() error {
	t.closed.Add(1)
	return nil
}

func TestPluginResourceShimOversizedHTMLLosslessPassthrough(t *testing.T) {
	prefix := []byte(`<!doctype html><html><head></head><body>`)
	suffix := []byte(`</body></html>`)
	fillerLen := maxPluginResourceShimHTMLBytes + 1024 - len(prefix) - len(suffix)
	fullPayload := make([]byte, 0, maxPluginResourceShimHTMLBytes+1024)
	fullPayload = append(fullPayload, prefix...)
	fullPayload = append(fullPayload, bytes.Repeat([]byte("a"), fillerLen)...)
	fullPayload = append(fullPayload, suffix...)

	t.Run("unknown Content-Length stream exceeding 4 MiB preserves exact bytes and original Close", func(t *testing.T) {
		origBody := &trackingReadCloser{reader: bytes.NewReader(fullPayload)}
		respHeader := http.Header{}
		respHeader.Set("Content-Type", "text/html; charset=utf-8")
		respHeader.Set("ETag", `"big-html"`)
		respHeader.Set("Cache-Control", "public, max-age=60")
		resp := &http.Response{
			StatusCode:    http.StatusOK,
			Header:        respHeader,
			Body:          origBody,
			ContentLength: -1,
		}

		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("injectPluginResourceRouteShim error: %v", err)
		}
		if origBody.closed.Load() != 0 {
			t.Fatalf("original body closed prematurely before caller read")
		}

		gotBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read restored body: %v", err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("close restored body: %v", err)
		}
		if origBody.closed.Load() != 1 {
			t.Fatalf("original body Close count = %d, want 1", origBody.closed.Load())
		}
		if !bytes.Equal(gotBytes, fullPayload) {
			t.Fatalf("oversized HTML mismatch: got len=%d, want len=%d", len(gotBytes), len(fullPayload))
		}
		if resp.Header.Get("ETag") != `"big-html"` {
			t.Fatalf("ETag = %q, want %q", resp.Header.Get("ETag"), `"big-html"`)
		}
		if resp.Header.Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("Cache-Control = %q, want %q", resp.Header.Get("Cache-Control"), "public, max-age=60")
		}
	})

	t.Run("declared Content-Length exceeding 4 MiB skips read and preserves body", func(t *testing.T) {
		origBody := &trackingReadCloser{reader: bytes.NewReader(fullPayload)}
		respHeader := http.Header{}
		respHeader.Set("Content-Type", "text/html; charset=utf-8")
		resp := &http.Response{
			StatusCode:    http.StatusOK,
			Header:        respHeader,
			Body:          origBody,
			ContentLength: int64(len(fullPayload)),
		}

		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("injectPluginResourceRouteShim error: %v", err)
		}
		gotBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		_ = resp.Body.Close()
		if origBody.closed.Load() != 1 {
			t.Fatalf("Close count = %d, want 1", origBody.closed.Load())
		}
		if !bytes.Equal(gotBytes, fullPayload) {
			t.Fatalf("oversized declared-length HTML altered")
		}
	})
}

func TestPluginResourceShimPreservesMetaCharsetAndBaseBeforeShim(t *testing.T) {
	t.Run("meta charset stays before injected shim within the 1024-byte prescan window", func(t *testing.T) {
		body := `<!doctype html><html><head><meta charset="utf-8"><script src="app.js"></script></head><body>ok</body></html>`
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(body))
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
		}
		got := rec.Body.String()
		want := `<!doctype html><html><head><meta charset="utf-8">` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head><body>ok</body></html>`
		if got != want {
			t.Fatalf("body mismatch:\ngot  %q\nwant %q", got[:min(len(got), 160)], want[:min(len(want), 160)])
		}
		metaIdx := strings.Index(got, `<meta charset="utf-8">`)
		shimIdx := strings.Index(got, `<script data-cpamp-plugin-route-shim="1">`)
		scriptIdx := strings.Index(got, `<script src="app.js"></script>`)
		if metaIdx < 0 || shimIdx < 0 || scriptIdx < 0 {
			t.Fatalf("expected markers missing: meta=%d shim=%d script=%d", metaIdx, shimIdx, scriptIdx)
		}
		if !(metaIdx < shimIdx && shimIdx < scriptIdx) {
			t.Fatalf("ordering meta=%d shim=%d script=%d, want meta < shim < script", metaIdx, shimIdx, scriptIdx)
		}
		if shimIdx >= 1024 {
			t.Fatalf("shim offset %d is outside the HTML5 1024-byte prescan window", shimIdx)
		}
		if metaIdx >= 1024 {
			t.Fatalf("meta charset offset %d is outside the HTML5 1024-byte prescan window", metaIdx)
		}
	})

	t.Run("meta http-equiv content-type charset stays before injected shim", func(t *testing.T) {
		body := `<!doctype html><html><head><meta http-equiv="Content-Type" content="text/html; charset=utf-8"><script src="app.js"></script></head></html>`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head><meta http-equiv="Content-Type" content="text/html; charset=utf-8">` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if string(got) != want {
			t.Fatalf("body mismatch:\ngot  %q\nwant %q", string(got), want)
		}
	})

	t.Run("base href stays before injected shim", func(t *testing.T) {
		body := `<!doctype html><html><head><base href="/v0/resource/plugins/demo/"><script src="app.js"></script></head></html>`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head><base href="/v0/resource/plugins/demo/">` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if string(got) != want {
			t.Fatalf("body mismatch:\ngot  %q\nwant %q", string(got), want)
		}
	})

	t.Run("script before meta charset still gets shim inserted before the script", func(t *testing.T) {
		body := `<!doctype html><html><head><script src="app.js"></script><meta charset="utf-8"></head></html>`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head>` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script><meta charset="utf-8"></head></html>`
		if string(got) != want {
			t.Fatalf("body mismatch:\ngot  %q\nwant %q", string(got), want)
		}
	})
}

func TestPluginResourceShimPreservesSubresourceHTMLAndIncompatibleEncoding(t *testing.T) {
	t.Run("Sec-Fetch-Dest empty with text/html partial is not mutated", func(t *testing.T) {
		partial := []byte(`<div class="card"><script>renderFragment()</script></div>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"fragment-v1"`)
			w.Header().Set("Cache-Control", "public, max-age=600")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(partial)
		})
		req := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/partial.html", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Accept", "*/*")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), partial) {
			t.Fatalf("text/html partial mutated: got %q, want %q", rec.Body.String(), string(partial))
		}
		if rec.Header().Get("ETag") != `"fragment-v1"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=600" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("empty dest preserves headers on iframe-style HTML request", func(t *testing.T) {
		body := []byte(`<html><head><script>a()</script></head></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Accept", "*/*")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("HTML body mutated for empty dest: got %q", rec.Body.String())
		}
	})

	t.Run("Accept text/* prepares and injects", func(t *testing.T) {
		body := `<html><head><script src="app.js"></script></head></html>`
		var gotAcceptEnc string
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEnc = r.Header.Get("Accept-Encoding")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(body))
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/*")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if gotAcceptEnc != "identity" {
			t.Fatalf("Accept-Encoding = %q, want identity", gotAcceptEnc)
		}
		want := `<html><head>` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if rec.Body.String() != want {
			t.Fatalf("body mismatch for text/* accept")
		}
	})

	t.Run("Accept text/html;q=0 application/json does not prepare or inject", func(t *testing.T) {
		body := []byte(`<html><head><script>a()</script></head></html>`)
		var gotAcceptEnc string
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			gotAcceptEnc = r.Header.Get("Accept-Encoding")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"q0"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html;q=0, application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if gotAcceptEnc != "gzip" {
			t.Fatalf("Accept-Encoding = %q, want preserved gzip", gotAcceptEnc)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("body altered for q=0 accept: got %q", rec.Body.String())
		}
		if rec.Header().Get("ETag") != `"q0"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
	})

	t.Run("UTF-16 LE and UTF-16 BE BOM without HTTP charset pass through untouched", func(t *testing.T) {
		boms := []struct {
			name string
			body []byte
		}{
			{"utf-16-le", []byte{0xFF, 0xFE, '<', 0x00, 'h', 0x00, 'e', 0x00, 'a', 0x00, 'd', 0x00, '>', 0x00}},
			{"utf-16-be", []byte{0xFE, 0xFF, 0x00, '<', 0x00, 'h', 0x00, 'e', 0x00, 'a', 0x00, 'd', 0x00, '>'}},
			{"utf-32-be", []byte{0x00, 0x00, 0xFE, 0xFF, 0x00, 0x00, 0x00, '<'}},
		}
		for _, tc := range boms {
			t.Run(tc.name, func(t *testing.T) {
				fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html")
					w.Header().Set("ETag", `"bom-etag"`)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(tc.body)
				})
				req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
				rec := httptest.NewRecorder()
				fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d", rec.Code)
				}
				if !bytes.Equal(rec.Body.Bytes(), tc.body) {
					t.Fatalf("%s BOM body altered: got %x", tc.name, rec.Body.Bytes())
				}
				if rec.Header().Get("ETag") != `"bom-etag"` {
					t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
				}
			})
		}
	})

	t.Run("HTML without HTTP charset declaring meta charset gbk passes through untouched", func(t *testing.T) {
		body := []byte(`<!doctype html><html><head><meta charset="gbk"><script src="app.js"></script></head></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("ETag", `"gbk-etag"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("gbk meta body altered: got %q", rec.Body.String())
		}
		if rec.Header().Get("ETag") != `"gbk-etag"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
	})

	t.Run("HTML without HTTP charset declaring meta charset iso-8859-1 is accepted", func(t *testing.T) {
		body := []byte(`<!doctype html><html><head><meta charset="iso-8859-1"><script src="app.js"></script></head></html>`)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head><meta charset="iso-8859-1">` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if string(got) != want {
			t.Fatalf("latin1 meta body mismatch:\ngot  %q\nwant %q", string(got), want)
		}
	})

	t.Run("HTTP charset latin1 is accepted and injects", func(t *testing.T) {
		body := `<!doctype html><html><head><script src="app.js"></script></head></html>`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html; charset=latin1"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head>` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if string(got) != want {
			t.Fatalf("latin1 HTTP charset body mismatch")
		}
	})

	t.Run("empty HTTP charset is accepted and injects", func(t *testing.T) {
		body := `<!doctype html><html><head><script src="app.js"></script></head></html>`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		want := `<!doctype html><html><head>` + string(pluginRouteShimScriptTag) + `<script src="app.js"></script></head></html>`
		if string(got) != want {
			t.Fatalf("empty HTTP charset body mismatch")
		}
	})

	t.Run("non-200 HTML statuses 304 and 206 pass through untouched", func(t *testing.T) {
		for _, status := range []int{http.StatusNotModified, http.StatusPartialContent} {
			t.Run(strconv.Itoa(status), func(t *testing.T) {
				body := `<html><head><script>a()</script></head></html>`
				resp := &http.Response{
					StatusCode: status,
					Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}
				if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
					t.Fatalf("inject error: %v", err)
				}
				got, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatalf("read body: %v", err)
				}
				if string(got) != body {
					t.Fatalf("status %d HTML altered: got %q", status, string(got))
				}
			})
		}
	})

	t.Run("already-marked full-proxy response passes through untouched", func(t *testing.T) {
		body := []byte(`<!doctype html><html><head><script data-cpamp-plugin-route-shim="1">/* shim */</script><script src="app.js"></script></head><body>ok</body></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"marked-etag"`)
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("already-marked body altered: got %q", rec.Body.String())
		}
		if rec.Header().Get("ETag") != `"marked-etag"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=300" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})
}

func TestAppendVaryValues(t *testing.T) {
	cases := []struct {
		name    string
		initial []string
		values  []string
		want    string
	}{
		{"empty adds values", nil, []string{"Sec-Fetch-Dest", "Accept"}, "Sec-Fetch-Dest, Accept"},
		{"preserves existing and appends missing", []string{"Accept-Encoding"}, []string{"Sec-Fetch-Dest", "Accept"}, "Accept-Encoding, Sec-Fetch-Dest, Accept"},
		{"deduplicates case insensitively", []string{"accept-encoding, sec-fetch-dest"}, []string{"Sec-Fetch-Dest", "Accept"}, "accept-encoding, sec-fetch-dest, Accept"},
		{"wildcard already present stays wildcard", []string{"*"}, []string{"Sec-Fetch-Dest", "Accept"}, "*"},
		{"all values already present unchanged", []string{"Accept, Sec-Fetch-Dest"}, []string{"Sec-Fetch-Dest", "Accept"}, "Accept, Sec-Fetch-Dest"},
		{"empty values ignored", []string{"Origin"}, []string{" "}, "Origin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{}
			if tc.initial != nil {
				header["Vary"] = append([]string(nil), tc.initial...)
			}
			appendVaryValues(header, tc.values...)
			if got := strings.Join(header.Values("Vary"), ", "); got != tc.want {
				t.Fatalf("Vary = %q, want %q", got, tc.want)
			}
		})
	}
	var nilHeader http.Header
	appendVaryValues(nilHeader, "Sec-Fetch-Dest", "Accept")
}

func TestPluginResourceShimVaryOnSkippedHTML(t *testing.T) {
	t.Run("empty dest HTML appends Vary without duplicating existing tokens", func(t *testing.T) {
		body := []byte(`<div class="card"><script>renderFragment()</script></div>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Vary", "Origin, sec-fetch-dest")
			w.Header().Set("ETag", `"fragment-v1"`)
			w.Header().Set("Cache-Control", "public, max-age=600")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/partial.html", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Accept", "*/*")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("text/html partial mutated: got %q", rec.Body.String())
		}
		if got := strings.Join(rec.Header().Values("Vary"), ", "); got != "Origin, sec-fetch-dest, Accept" {
			t.Fatalf("Vary = %q, want %q", got, "Origin, sec-fetch-dest, Accept")
		}
		if rec.Header().Get("ETag") != `"fragment-v1"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=600" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("non-HTML JS response keeps Vary unchanged", func(t *testing.T) {
		body := []byte(`console.log("ok");`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Header().Set("ETag", `"js-v1"`)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/app.js", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "script")
		req.Header.Set("Accept", "*/*")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("JS body mutated: got %q", rec.Body.String())
		}
		if got := strings.Join(rec.Header().Values("Vary"), ", "); got != "Accept-Encoding" {
			t.Fatalf("Vary = %q, want %q", got, "Accept-Encoding")
		}
		if rec.Header().Get("ETag") != `"js-v1"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("Range on 200 text/html skips injection and appends Vary", func(t *testing.T) {
		body := []byte(`<html><head><script>a()</script></head></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Header().Set("ETag", `"range-html"`)
			w.Header().Set("Cache-Control", "public, max-age=60")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html")
		req.Header.Set("Range", "bytes=0-10")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("Range 200 text/html body mutated: got %q", rec.Body.String())
		}
		if got := strings.Join(rec.Header().Values("Vary"), ", "); got != "Accept-Encoding, Sec-Fetch-Dest, Accept" {
			t.Fatalf("Vary = %q, want %q", got, "Accept-Encoding, Sec-Fetch-Dest, Accept")
		}
		if rec.Header().Get("ETag") != `"range-html"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("Accept text/html q=0 with wildcard skips injection and appends Vary", func(t *testing.T) {
		if requestAcceptAllowsHTML("text/html;q=0, */*;q=0.8") {
			t.Fatal("requestAcceptAllowsHTML must reject text/html;q=0 despite */*")
		}
		body := []byte(`<html><head><script>a()</script></head></html>`)
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Header().Set("ETag", `"accept-q0"`)
			w.Header().Set("Cache-Control", "public, max-age=60")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		})
		req := sandboxResourceRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html")
		req.Header.Set("Accept", "text/html;q=0, */*;q=0.8")
		rec := httptest.NewRecorder()
		fixture.service.ProxyPluginResourceWithCallerAuth(rec, req, writeProxyError)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("q=0 Accept HTML body mutated: got %q", rec.Body.String())
		}
		if got := strings.Join(rec.Header().Values("Vary"), ", "); got != "Accept-Encoding, Sec-Fetch-Dest, Accept" {
			t.Fatalf("Vary = %q, want %q", got, "Accept-Encoding, Sec-Fetch-Dest, Accept")
		}
		if rec.Header().Get("ETag") != `"accept-q0"` {
			t.Fatalf("ETag = %q, want preserved", rec.Header().Get("ETag"))
		}
		if rec.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("Cache-Control = %q, want preserved", rec.Header().Get("Cache-Control"))
		}
	})
}

func TestPluginResourceShimPreservesCSPAndHeadlessOrDataScriptOrdering(t *testing.T) {
	inject := func(t *testing.T, body string) string {
		t.Helper()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := injectPluginResourceRouteShim(http.MethodGet, resp); err != nil {
			t.Fatalf("inject error: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return string(got)
	}

	t.Run("CSP meta before charset and base keeps shim strictly before CSP", func(t *testing.T) {
		body := `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="script-src 'self'"><meta charset="utf-8"><base href="/"></head></html>`
		got := inject(t, body)
		shimIdx := strings.Index(got, `<script data-cpamp-plugin-route-shim="1">`)
		cspIdx := strings.Index(got, `<meta http-equiv="Content-Security-Policy"`)
		if shimIdx < 0 || cspIdx < 0 {
			t.Fatalf("expected markers missing: shim=%d csp=%d body=%q", shimIdx, cspIdx, got)
		}
		if shimIdx >= cspIdx {
			t.Fatalf("shim offset %d must be strictly before CSP offset %d", shimIdx, cspIdx)
		}
	})

	t.Run("meta charset before CSP keeps shim after charset and strictly before CSP", func(t *testing.T) {
		body := `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="script-src 'self'"><base href="/"></head></html>`
		got := inject(t, body)
		metaIdx := strings.Index(got, `<meta charset="utf-8">`)
		shimIdx := strings.Index(got, `<script data-cpamp-plugin-route-shim="1">`)
		cspIdx := strings.Index(got, `<meta http-equiv="Content-Security-Policy"`)
		if metaIdx < 0 || shimIdx < 0 || cspIdx < 0 {
			t.Fatalf("expected markers missing: meta=%d shim=%d csp=%d body=%q", metaIdx, shimIdx, cspIdx, got)
		}
		if !(metaIdx < shimIdx && shimIdx < cspIdx) {
			t.Fatalf("ordering meta=%d shim=%d csp=%d, want meta < shim < csp", metaIdx, shimIdx, cspIdx)
		}
	})

	t.Run("headless gbk meta charset skips injection untouched", func(t *testing.T) {
		body := `<!doctype html><meta charset="gbk"><body>hi</body>`
		if got := inject(t, body); got != body {
			t.Fatalf("headless gbk body altered: got %q, want %q", got, body)
		}
	})

	t.Run("headless utf-8 meta charset inserts shim after meta and before script", func(t *testing.T) {
		body := `<!doctype html><meta charset="utf-8"><script>app()</script>`
		got := inject(t, body)
		want := `<!doctype html><meta charset="utf-8">` + string(pluginRouteShimScriptTag) + `<script>app()</script>`
		if got != want {
			t.Fatalf("headless utf-8 body mismatch:\ngot  %q\nwant %q", got, want)
		}
	})

	t.Run("data script before meta charset inserts shim after meta and before executable script", func(t *testing.T) {
		body := `<html><head><script type="application/json">{"a":1}</script><meta charset="utf-8"><script>app()</script></head></html>`
		got := inject(t, body)
		want := `<html><head><script type="application/json">{"a":1}</script><meta charset="utf-8">` + string(pluginRouteShimScriptTag) + `<script>app()</script></head></html>`
		if got != want {
			t.Fatalf("data script body mismatch:\ngot  %q\nwant %q", got, want)
		}
	})
}
