package pluginstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func testHTTPResponse(status int, contentType string, body []byte) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode:    status,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

var (
	testPNGBytes  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'}
	testJPEGBytes = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	testGIF87a    = []byte("GIF87a\x01\x00\x01\x00")
	testGIF89a    = []byte("GIF89a\x01\x00\x01\x00")
	testWebPBytes = []byte("RIFF\x18\x00\x00\x00WEBPVP8 ")
	testICOBytes  = []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10}
)

func TestValidateLogoURL(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{
			raw:  "https://raw.githubusercontent.com/cpamp-hq/demo/main/logo.svg",
			want: "https://raw.githubusercontent.com/cpamp-hq/demo/main/logo.svg",
		},
		{
			raw:  "  HTTPS://CDN.Example.COM/assets/icon.png?v=2#frag  ",
			want: "https://cdn.example.com/assets/icon.png?v=2",
		},
	}
	for _, tc := range valid {
		got, ok := ValidateLogoURL(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("ValidateLogoURL(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	rejected := []string{
		"",
		"   ",
		"https://example.com/" + strings.Repeat("a", maxLogoURLBytes),
		"https://example.com/logo\n.png",
		"https://example.com/logo\t.png",
		"https://example.com/logo .png",
		"https://example.com/logo\x00.png",
		"https://example.com\\logo.png",
		"http://cdn.example.com/logo.png",
		"ftp://cdn.example.com/logo.png",
		"data:image/png;base64,iVBOR",
		"https://user@cdn.example.com/logo.png",
		"https://user:pass@cdn.example.com/logo.png",
		"https://@cdn.example.com/logo.png",
		"https://cdn.example.com:443/logo.png",
		"https://cdn.example.com:8443/logo.png",
		"https://cdn.example.com:/logo.png",
		"https://127.0.0.1/logo.png",
		"https://93.184.216.34/logo.png",
		"https://[::1]/logo.png",
		"https://[::ffff:127.0.0.1]/logo.png",
		"https://127.1/logo.png",
		"https://0x7f000001/logo.png",
		"https://2130706433/logo.png",
		"https://localhost/logo.png",
		"https://localhost./logo.png",
		"https://api.localhost/logo.png",
		"https://service.local/logo.png",
		"https://service.local./logo.png",
		"https://service.internal/logo.png",
		"https://service.localdomain/logo.png",
		"https://intranet/logo.png",
		"https://.example.com/logo.png",
		"https://example..com/logo.png",
	}
	for _, raw := range rejected {
		if got, ok := ValidateLogoURL(raw); ok {
			t.Fatalf("ValidateLogoURL(%q) = (%q, true), want rejected", raw, got)
		}
	}
}

func TestIsPublicLogoIP(t *testing.T) {
	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"185.199.108.133",
		"2606:2800:220:1:248:1893:25c8:1946",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if !isPublicLogoIP(ip) {
			t.Fatalf("isPublicLogoIP(%q) = false, want true", raw)
		}
	}

	blocked := []string{
		"0.0.0.0",
		"0.1.2.3",
		"127.0.0.1",
		"127.255.255.254",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.1",
		"100.64.0.1",
		"100.127.255.254",
		"169.254.169.254",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::",
		"::1",
		"fc00::1",
		"fd12:3456::1",
		"fe80::1",
		"ff02::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.1",
		"::ffff:100.64.0.1",
		"::ffff:169.254.169.254",
		"64:ff9b::7f00:1",
		"192.0.2.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"2001:db8::1",
		"2001::1",
		"2002:7f00:1::",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if isPublicLogoIP(ip) {
			t.Fatalf("isPublicLogoIP(%q) = true, want false", raw)
		}
	}
	if isPublicLogoIP(nil) {
		t.Fatal("isPublicLogoIP(nil) = true, want false")
	}
}

func TestLogoCheckRedirect(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://cdn.example.com/final.png", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "sid=abc")
	via := make([]*http.Request, maxLogoRedirects)
	if err := logoCheckRedirect(req, via); err != nil {
		t.Fatalf("expected 3rd redirect to succeed, got %v", err)
	}
	if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		t.Fatalf("expected redirect auth headers cleared, got auth=%q cookie=%q", req.Header.Get("Authorization"), req.Header.Get("Cookie"))
	}

	if err := logoCheckRedirect(req, make([]*http.Request, maxLogoRedirects+1)); err == nil {
		t.Fatal("expected 4th redirect to be rejected")
	}
	for _, target := range []string{
		"http://cdn.example.com/logo.png",
		"https://127.0.0.1/logo.png",
		"https://localhost/logo.png",
		"https://cdn.example.com:8443/logo.png",
	} {
		r, _ := http.NewRequest(http.MethodGet, target, nil)
		if err := logoCheckRedirect(r, via[:1]); err == nil {
			t.Fatalf("expected redirect to %q to be rejected", target)
		}
	}
}

func TestValidateLogoPayloadRasterAndRejections(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		body        []byte
		wantMIME    string
		wantOK      bool
	}{
		{"png", "image/png", testPNGBytes, logoMimePNG, true},
		{"png octet stream", "application/octet-stream", testPNGBytes, logoMimePNG, true},
		{"jpeg", "", testJPEGBytes, logoMimeJPEG, true},
		{"gif87a", "image/gif", testGIF87a, logoMimeGIF, true},
		{"gif89a", "image/gif", testGIF89a, logoMimeGIF, true},
		{"webp", "image/webp", testWebPBytes, logoMimeWebP, true},
		{"ico", "image/x-icon", testICOBytes, logoMimeICO, true},
		{"png declared as html", "text/html", testPNGBytes, "", false},
		{"html", "text/html", []byte("<html><body>hi</body></html>"), "", false},
		{"javascript", "application/javascript", []byte("alert(1)"), "", false},
		{"json", "application/json", []byte(`{"ok":true}`), "", false},
		{"empty", "image/png", nil, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMIME, gotOK := validateLogoPayload(tc.contentType, tc.body)
			if gotOK != tc.wantOK || gotMIME != tc.wantMIME {
				t.Fatalf("validateLogoPayload(%q) = (%q, %v), want (%q, %v)", tc.contentType, gotMIME, gotOK, tc.wantMIME, tc.wantOK)
			}
		})
	}
}

func TestValidateLogoPayloadSVG(t *testing.T) {
	workbuddyStyleSVG := `<?xml version="1.0" encoding="UTF-8"?>
<svg width="64" height="64" viewBox="0 0 64 64" fill="none" xmlns="http://www.w3.org/2000/svg">
  <defs>
    <filter id="filter0_f" x="0" y="0" width="64" height="64" filterUnits="userSpaceOnUse">
      <feFlood flood-opacity="0" result="BackgroundImageFix"/>
      <feBlend mode="normal" in="SourceGraphic" in2="BackgroundImageFix" result="shape"/>
      <feGaussianBlur stdDeviation="2" result="blur"/>
    </filter>
    <linearGradient id="paint0_linear" x1="0" y1="0" x2="64" y2="64" gradientUnits="userSpaceOnUse">
      <stop stop-color="#38BDF8"/>
      <stop offset="1" stop-color="#6366F1"/>
    </linearGradient>
    <style>.ring { fill: url(#paint0_linear); }</style>
  </defs>
  <g filter="url(#filter0_f)">
    <rect width="64" height="64" rx="16" fill="url(#paint0_linear)"/>
    <path d="M20 32L32 20L44 32L32 44Z" style="fill:white"/>
  </g>
</svg>`

	for _, ct := range []string{"image/svg+xml", "image/svg+xml; charset=utf-8", "text/plain; charset=utf-8", "application/xml", "text/xml"} {
		gotMIME, ok := validateLogoPayload(ct, []byte(workbuddyStyleSVG))
		if !ok || gotMIME != logoMimeSVG {
			t.Fatalf("expected WorkBuddy-style SVG with %q to pass, got (%q, %v)", ct, gotMIME, ok)
		}
	}

	if _, ok := validateLogoPayload("text/html", []byte(workbuddyStyleSVG)); ok {
		t.Fatal("expected SVG served as text/html to be rejected")
	}
	if _, ok := validateLogoPayload("", []byte(workbuddyStyleSVG)); ok {
		t.Fatal("expected SVG without allowed Content-Type to be rejected")
	}
	if _, ok := validateLogoPayload("image/svg+xml", []byte("<svg>\xff</svg>")); ok {
		t.Fatal("expected invalid UTF-8 SVG to be rejected")
	}

	rejectedSVGs := []struct {
		name string
		svg  string
	}{
		{"non-svg root", `<html><svg/></html>`},
		{"doctype", `<!DOCTYPE svg><svg xmlns="http://www.w3.org/2000/svg"/>`},
		{"entity", `<!DOCTYPE svg [<!ENTITY x "1">]><svg/>`},
		{"xml-stylesheet", `<?xml-stylesheet type="text/xsl" href="https://example.com/a.xsl"?><svg/>`},
		{"script element", `<svg><script>console.log(1)</script></svg>`},
		{"foreignObject", `<svg><foreignObject><div/></foreignObject></svg>`},
		{"iframe", `<svg><iframe src="#a"/></svg>`},
		{"object", `<svg><object/></svg>`},
		{"embed", `<svg><embed/></svg>`},
		{"audio", `<svg><audio/></svg>`},
		{"video", `<svg><video/></svg>`},
		{"animate", `<svg><animate attributeName="x"/></svg>`},
		{"animateMotion", `<svg><animateMotion/></svg>`},
		{"animateTransform", `<svg><animateTransform/></svg>`},
		{"set", `<svg><set attributeName="x"/></svg>`},
		{"handler", `<svg><handler/></svg>`},
		{"listener", `<svg><listener/></svg>`},
		{"onload attr", `<svg onload="noop()"/>`},
		{"uppercase ONCLICK attr", `<svg><rect ONCLICK="noop()"/></svg>`},
		{"external href", `<svg><use href="https://cdn.example.com/sprite.svg#a"/></svg>`},
		{"external xlink href", `<svg xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="https://cdn.example.com/a.png"/></svg>`},
		{"external src", `<svg><image src="https://cdn.example.com/a.png"/></svg>`},
		{"style external url", `<svg><path style="fill:url(https://cdn.example.com/p.svg#g)"/></svg>`},
		{"style data url", `<svg><path style="background:url(data:image/svg+xml,<svg/>)"/></svg>`},
		{"style import", `<svg><style>@import url(#a);</style></svg>`},
		{"style javascript", `<svg><path style="color:javascript:void(0)"/></svg>`},
		{"style expression", `<svg><path style="width:expression(1)"/></svg>`},
		{"style split comment url", `<svg><style>.a{fill:u<!-- -->rl(https://cdn.example.com/a.svg);}</style></svg>`},
		{"style css comment url", `<svg><style>.a{fill:u/*x*/rl(https://cdn.example.com/a.svg);}</style></svg>`},
		{"style css escape", `<svg><style>.a{fill:\75rl(https://cdn.example.com/a.svg);}</style></svg>`},
		{"filter external url", `<svg><rect filter="url(https://cdn.example.com/f.svg#x)"/></svg>`},
		{"trailing element", `<svg/><svg/>`},
	}
	for _, tc := range rejectedSVGs {
		t.Run(tc.name, func(t *testing.T) {
			if gotMIME, ok := validateLogoPayload("image/svg+xml", []byte(tc.svg)); ok {
				t.Fatalf("expected SVG %q to be rejected, got MIME %q", tc.name, gotMIME)
			}
		})
	}
}

func TestLogoCacheCachingBackoffOversizeAndBounds(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	currentNow := now
	getNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentNow
	}
	advance := func(d time.Duration) {
		mu.Lock()
		currentNow = currentNow.Add(d)
		mu.Unlock()
	}

	var hits atomic.Int32
	var mode atomic.Int32 // 0=ok png, 1=error, 2=oversize
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			switch mode.Load() {
			case 1:
				return nil, errors.New("upstream unavailable")
			case 2:
				return testHTTPResponse(http.StatusOK, "image/png", append(append([]byte(nil), testPNGBytes...), make([]byte, maxLogoBytes)...)), nil
			default:
				return testHTTPResponse(http.StatusOK, "image/png", testPNGBytes), nil
			}
		}),
	}

	cache := NewLogoCacheWithOptions(LogoCacheOptions{
		Client:        client,
		Now:           getNow,
		MaxAllowlist:  2,
		MaxEntries:    2,
		MaxTotalBytes: int64(len(testPNGBytes) * 2),
	})

	tok1, ok := cache.Register("https://cdn.example.com/1.png")
	if !ok || !IsValidLogoToken(tok1) {
		t.Fatalf("unexpected token %q ok=%v", tok1, ok)
	}
	if IsValidLogoToken(strings.ToUpper(tok1)) || IsValidLogoToken("abcd") {
		t.Fatal("expected IsValidLogoToken to reject uppercase and short tokens")
	}

	// Positive cache hit avoids second fetch within TTL.
	asset, ok := cache.Get(context.Background(), tok1)
	if !ok || asset.ContentType != logoMimePNG || !bytes.Equal(asset.Data, testPNGBytes) {
		t.Fatalf("unexpected asset: ok=%v mime=%q", ok, asset.ContentType)
	}
	if _, ok := cache.Get(context.Background(), tok1); !ok {
		t.Fatal("expected cached asset hit")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream fetch, got %d", hits.Load())
	}

	// Negative backoff avoids hammering upstream for 2m.
	mode.Store(1)
	tok2, ok := cache.Register("https://cdn.example.com/2.png")
	if !ok {
		t.Fatal("register tok2 failed")
	}
	if _, ok := cache.Get(context.Background(), tok2); ok {
		t.Fatal("expected upstream failure to return false")
	}
	if _, ok := cache.Get(context.Background(), tok2); ok {
		t.Fatal("expected negative backoff hit to return false")
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream fetches (1 positive + 1 negative), got %d", hits.Load())
	}

	// After error backoff expires, oversize response is still rejected.
	advance(defaultLogoNegativeTTL + time.Second)
	mode.Store(2)
	if _, ok := cache.Get(context.Background(), tok2); ok {
		t.Fatal("expected oversize body to be rejected")
	}
	if hits.Load() != 3 {
		t.Fatalf("expected 3rd fetch after negative backoff expiry, got %d", hits.Load())
	}

	// Allowlist capacity (2) evicts oldest token (tok1) on registering tok3.
	tok3, ok := cache.Register("https://cdn.example.com/3.png")
	if !ok || tok3 == tok1 {
		t.Fatalf("register tok3 failed: %q %v", tok3, ok)
	}
	if _, ok := cache.Get(context.Background(), tok1); ok {
		t.Fatal("expected evicted token tok1 to return false")
	}
}

func TestLogoCacheSingleflightDetachesLeaderCancellation(t *testing.T) {
	var hits atomic.Int32
	fetchStarted := make(chan struct{}, 1)
	releaseServer := make(chan struct{})

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			select {
			case fetchStarted <- struct{}{}:
			default:
			}
			<-releaseServer
			return testHTTPResponse(http.StatusOK, "image/png", testPNGBytes), nil
		}),
	}

	cache := NewLogoCacheWithOptions(LogoCacheOptions{Client: client})
	tok, ok := cache.Register("https://cdn.example.com/shared.png")
	if !ok {
		t.Fatal("register failed")
	}

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	leaderDone := make(chan bool, 1)
	go func() {
		_, ok := cache.Get(leaderCtx, tok)
		leaderDone <- ok
	}()

	<-fetchStarted

	waiterDone := make(chan LogoAsset, 1)
	waiterOK := make(chan bool, 1)
	go func() {
		asset, ok := cache.Get(context.Background(), tok)
		waiterDone <- asset
		waiterOK <- ok
	}()

	// Wait briefly until sibling waiter joins the in-flight request.
	time.Sleep(20 * time.Millisecond)
	leaderCancel()
	if got := <-leaderDone; got {
		t.Fatal("expected cancelled leader to return false")
	}

	close(releaseServer)
	if !<-waiterOK {
		t.Fatal("expected sibling waiter to succeed after leader cancellation")
	}
	asset := <-waiterDone
	if asset.ContentType != logoMimePNG || !bytes.Equal(asset.Data, testPNGBytes) {
		t.Fatalf("unexpected waiter asset: %+v", asset)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream fetch, got %d", hits.Load())
	}
}

func TestProjectStoreResponseBodyWithLogos(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return testHTTPResponse(http.StatusOK, "image/png", testPNGBytes), nil
		}),
	}
	logos := NewLogoCacheWithOptions(LogoCacheOptions{Client: client})

	input := `{
		"plugins": [
			{
				"id": "valid-logo",
				"logo": "https://cdn.example.com/logo.png",
				"logo_token": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				"logoToken": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			},
			{
				"id": "invalid-logo",
				"logo": "http://127.0.0.1/logo.png",
				"logo_token": "cccccccccccccccccccccccccccccccc",
				"logoToken": "dddddddddddddddddddddddddddddddd"
			}
		]
	}`

	out, ok := ProjectStoreResponseBodyWithLogos([]byte(input), nil, logos)
	if !ok {
		t.Fatal("ProjectStoreResponseBodyWithLogos returned ok=false")
	}

	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	plugins := doc["plugins"].([]any)
	p0 := plugins[0].(map[string]any)
	p1 := plugins[1].(map[string]any)

	if p0["logo"] != "https://cdn.example.com/logo.png" {
		t.Fatalf("expected original logo preserved, got %+v", p0["logo"])
	}
	if _, exists := p0["logoToken"]; exists {
		t.Fatalf("expected upstream logoToken stripped, got %+v", p0["logoToken"])
	}
	token, _ := p0["logo_token"].(string)
	if !IsValidLogoToken(token) || token == "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("expected newly registered logo_token, got %q", token)
	}
	if asset, ok := logos.Get(context.Background(), token); !ok || asset.ContentType != logoMimePNG {
		t.Fatalf("expected registered token to resolve via LogoCache, got ok=%v mime=%q", ok, asset.ContentType)
	}

	if _, exists := p1["logo_token"]; exists {
		t.Fatalf("expected upstream logo_token stripped for invalid logo URL, got %+v", p1["logo_token"])
	}
	if _, exists := p1["logoToken"]; exists {
		t.Fatalf("expected upstream logoToken stripped for invalid logo URL, got %+v", p1["logoToken"])
	}

	// Nil LogoCache still strips upstream logo_token keys.
	outNoCache, ok := ProjectStoreResponseBody([]byte(input), nil)
	if !ok {
		t.Fatal("ProjectStoreResponseBody returned ok=false")
	}
	if strings.Contains(string(outNoCache), "logo_token") || strings.Contains(string(outNoCache), "logoToken") {
		t.Fatalf("expected upstream logo_token/logoToken stripped with nil LogoCache: %s", string(outNoCache))
	}
}
