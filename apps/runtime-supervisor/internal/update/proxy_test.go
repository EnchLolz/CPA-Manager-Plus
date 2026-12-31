package update

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newCustomDNSTLSServer(t *testing.T, dnsNames []string, handler http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cpamp-update-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}

	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{leafDER, caDER},
			PrivateKey:  leafKey,
		}},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return srv, pool
}

type connectProxyObserver struct {
	connectCount atomic.Int32
	mu           sync.Mutex
	hosts        []string
	proxyAuths   []string
}

func (o *connectProxyObserver) record(host, auth string) {
	o.connectCount.Add(1)
	o.mu.Lock()
	o.hosts = append(o.hosts, host)
	o.proxyAuths = append(o.proxyAuths, auth)
	o.mu.Unlock()
}

func (o *connectProxyObserver) recordedHosts() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]string, len(o.hosts))
	copy(out, o.hosts)
	return out
}

func newLocalCONNECTProxyServer(t *testing.T, resolveUpstream func(authority string) (string, error)) (*httptest.Server, *connectProxyObserver) {
	t.Helper()
	obs := &connectProxyObserver{}
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		obs.record(r.Host, r.Header.Get("Proxy-Authorization"))
		targetAddr, err := resolveUpstream(r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		upstream, err := net.DialTimeout("tcp", targetAddr, 5*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = upstream.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		clientConn, clientBuf, err := hj.Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			_ = clientConn.Close()
			_ = upstream.Close()
			return
		}
		var clientReader io.Reader = clientConn
		if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
			buffered := clientBuf.Reader.Buffered()
			clientReader = io.MultiReader(io.LimitReader(clientBuf.Reader, int64(buffered)), clientConn)
		}
		done := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(upstream, clientReader)
			if tcpConn, ok := upstream.(*net.TCPConn); ok {
				_ = tcpConn.CloseWrite()
			}
			done <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(clientConn, upstream)
			if tcpConn, ok := clientConn.(*net.TCPConn); ok {
				_ = tcpConn.CloseWrite()
			}
			done <- struct{}{}
		}()
		<-done
		<-done
		_ = clientConn.Close()
		_ = upstream.Close()
	}))
	t.Cleanup(proxySrv.Close)
	return proxySrv, obs
}

func TestProxyFuncFromEnvPrecedenceSchemesAndNoProxy(t *testing.T) {
	t.Run("unset and dynamic t.Setenv updates without global sync.Once caching", func(t *testing.T) {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
			t.Setenv(k, "")
		}
		if HasProxyEnv(func(string) string { return "" }) {
			t.Fatal("HasProxyEnv must return false when proxy env is empty")
		}
		req, err := http.NewRequest(http.MethodGet, "https://github.com/release.tar.gz", nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ProxyFromEnvironment(req)
		if err != nil || got != nil {
			t.Fatalf("ProxyFromEnvironment(unset) = (%v, %v), want (nil, nil)", got, err)
		}

		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
		got, err = ProxyFromEnvironment(req)
		if err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("ProxyFromEnvironment(after t.Setenv) = (%v, %v), want http://127.0.0.1:7890", got, err)
		}

		t.Setenv("HTTPS_PROXY", "socks5h://127.0.0.1:1080")
		got, err = ProxyFromEnvironment(req)
		if err != nil || got == nil || got.String() != "socks5h://127.0.0.1:1080" {
			t.Fatalf("ProxyFromEnvironment(updated t.Setenv) = (%v, %v), want socks5h://127.0.0.1:1080", got, err)
		}
	})

	t.Run("uppercase precedes lowercase and scheme selection stays isolated", func(t *testing.T) {
		env := map[string]string{
			"HTTPS_PROXY": "http://127.0.0.1:8001",
			"https_proxy": "http://127.0.0.1:8002",
			"HTTP_PROXY":  "http://127.0.0.1:9001",
			"http_proxy":  "http://127.0.0.1:9002",
			"NO_PROXY":    "direct-upper.example.com",
			"no_proxy":    "direct-lower.example.com",
		}
		proxyFn := ProxyFuncFromEnv(func(k string) string { return env[k] })

		httpsReq, _ := http.NewRequest(http.MethodGet, "https://github.com/a", nil)
		gotHTTPS, err := proxyFn(httpsReq)
		if err != nil || gotHTTPS == nil || gotHTTPS.Host != "127.0.0.1:8001" {
			t.Fatalf("HTTPS request resolved (%v, %v), want 127.0.0.1:8001", gotHTTPS, err)
		}

		httpReq, _ := http.NewRequest(http.MethodGet, "http://example.com/a", nil)
		gotHTTP, err := proxyFn(httpReq)
		if err != nil || gotHTTP == nil || gotHTTP.Host != "127.0.0.1:9001" {
			t.Fatalf("HTTP request resolved (%v, %v), want 127.0.0.1:9001", gotHTTP, err)
		}

		upperExemptReq, _ := http.NewRequest(http.MethodGet, "https://direct-upper.example.com/a", nil)
		if u, err := proxyFn(upperExemptReq); err != nil || u != nil {
			t.Fatalf("uppercase NO_PROXY match = (%v, %v), want (nil, nil)", u, err)
		}
		lowerIgnoredReq, _ := http.NewRequest(http.MethodGet, "https://direct-lower.example.com/a", nil)
		if u, err := proxyFn(lowerIgnoredReq); err != nil || u == nil {
			t.Fatalf("lowercase no_proxy should not apply when NO_PROXY is set, got (%v, %v)", u, err)
		}

		// Clearing uppercase falls back to lowercase; HTTP_PROXY never proxies https requests.
		env["HTTPS_PROXY"] = "   "
		env["NO_PROXY"] = ""
		gotFallback, err := proxyFn(httpsReq)
		if err != nil || gotFallback == nil || gotFallback.Host != "127.0.0.1:8002" {
			t.Fatalf("lowercase https_proxy fallback = (%v, %v), want 127.0.0.1:8002", gotFallback, err)
		}
		if u, err := proxyFn(lowerIgnoredReq); err != nil || u != nil {
			t.Fatalf("lowercase no_proxy fallback = (%v, %v), want (nil, nil)", u, err)
		}
		delete(env, "https_proxy")
		if u, err := proxyFn(httpsReq); err != nil || u != nil {
			t.Fatalf("https request with only HTTP_PROXY set = (%v, %v), want (nil, nil)", u, err)
		}
	})

	t.Run("supported schemes and bare host:port normalization", func(t *testing.T) {
		cases := []struct {
			raw  string
			want string
		}{
			{raw: "127.0.0.1:7890", want: "http://127.0.0.1:7890"},
			{raw: "proxy.corp.example", want: "http://proxy.corp.example:80"},
			{raw: "[::1]:7890", want: "http://[::1]:7890"},
			{raw: "[::1]", want: "http://[::1]:80"},
			{raw: "http://127.0.0.1:7890/", want: "http://127.0.0.1:7890"},
			{raw: "HTTP://user:pass@10.0.0.2:3128", want: "http://user:pass@10.0.0.2:3128"},
			{raw: "https://proxy.corp.example", want: "https://proxy.corp.example:443"},
			{raw: "socks5://127.0.0.1", want: "socks5://127.0.0.1:1080"},
			{raw: "socks5h://user:pass@[::1]:1081", want: "socks5h://user:pass@[::1]:1081"},
		}
		req, _ := http.NewRequest(http.MethodGet, "https://github.com/a", nil)
		for _, tc := range cases {
			proxyFn := ProxyFuncFromEnv(func(k string) string {
				if k == "HTTPS_PROXY" {
					return tc.raw
				}
				return ""
			})
			got, err := proxyFn(req)
			if err != nil || got == nil || got.String() != tc.want {
				t.Fatalf("ProxyFuncFromEnv(%q) = (%v, %v), want %q", tc.raw, got, err, tc.want)
			}
		}
	})

	t.Run("invalid schemes and malformed proxy values fail closed without leaking credentials", func(t *testing.T) {
		invalid := []string{
			"ftp://127.0.0.1:21",
			"file:///etc/passwd",
			"file:/etc/passwd",
			"socks4://127.0.0.1:1080",
			"ws://127.0.0.1:8080",
			"http://",
			"https://",
			"socks5://",
			"://127.0.0.1:7890",
			":7890",
			"127.0.0.1:",
			"[::1]:",
			"http://127.0.0.1:0",
			"http://127.0.0.1:70000",
			"http://127.0.0.1:abc",
			"http:/127.0.0.1:7890",
			"mailto:proxy-user@example.com",
			"http://proxy-user:ultra-secret-cred@:7890",
			"ftp://proxy-user:ultra-secret-cred@127.0.0.1:21",
			"http://127.0.0.1:7890/subpath",
			"http://127.0.0.1:7890?token=ultra-secret-cred",
			"http://127.0.0.1:7890#frag",
		}
		req, _ := http.NewRequest(http.MethodGet, "https://github.com/a", nil)
		for _, raw := range invalid {
			proxyFn := ProxyFuncFromEnv(func(k string) string {
				if k == "HTTPS_PROXY" {
					return raw
				}
				return ""
			})
			got, err := proxyFn(req)
			if err == nil || got != nil {
				t.Fatalf("ProxyFuncFromEnv(%q) = (%v, %v), want fail-closed error", raw, got, err)
			}
			if strings.Contains(err.Error(), "ultra-secret-cred") || strings.Contains(err.Error(), "proxy-user") {
				t.Fatalf("ProxyFuncFromEnv(%q) error leaked credentials: %q", raw, err.Error())
			}
		}
	})

	t.Run("NO_PROXY matches wildcard, loopback, CIDR, exact IP, domain suffix, and optional port", func(t *testing.T) {
		type check struct {
			noProxy   string
			targetURL string
			wantNil   bool
		}
		checks := []check{
			// Loopback always skips proxy even with empty NO_PROXY.
			{noProxy: "", targetURL: "https://localhost/a", wantNil: true},
			{noProxy: "", targetURL: "https://api.localhost:8443/a", wantNil: true},
			{noProxy: "", targetURL: "https://127.0.0.1/a", wantNil: true},
			{noProxy: "", targetURL: "https://127.0.0.53:8443/a", wantNil: true},
			{noProxy: "", targetURL: "https://[::1]:8443/a", wantNil: true},
			// Wildcard.
			{noProxy: " * ", targetURL: "https://github.com/a", wantNil: true},
			// CIDR v4 & v6.
			{noProxy: "10.0.0.0/8, fc00::/7", targetURL: "https://10.24.1.9/a", wantNil: true},
			{noProxy: "10.0.0.0/8, fc00::/7", targetURL: "https://[fd12:3456::1]/a", wantNil: true},
			{noProxy: "10.0.0.0/8, fc00::/7", targetURL: "https://93.184.216.34/a", wantNil: false},
			{noProxy: "10.0.0.0/8, fc00::/7", targetURL: "https://[2606:4700::1]/a", wantNil: false},
			// Exact IP with and without port.
			{noProxy: "93.184.216.34", targetURL: "https://93.184.216.34:8443/a", wantNil: true},
			{noProxy: "93.184.216.34:8443", targetURL: "https://93.184.216.34:8443/a", wantNil: true},
			{noProxy: "93.184.216.34:8443", targetURL: "https://93.184.216.34/a", wantNil: false},
			{noProxy: "[2606:4700::1]:443", targetURL: "https://[2606:4700::1]/a", wantNil: true},
			{noProxy: "[2606:4700::1]:8443", targetURL: "https://[2606:4700::1]/a", wantNil: false},
			// Bare domain matches apex and subdomains; leading dot matches subdomains only (Go httpproxy semantics).
			{noProxy: " Example.COM ", targetURL: "https://example.com/a", wantNil: true},
			{noProxy: " Example.COM ", targetURL: "https://Sub.Example.com/a", wantNil: true},
			{noProxy: " Example.COM ", targetURL: "https://notexample.com/a", wantNil: false},
			{noProxy: " .example.com ", targetURL: "https://example.com/a", wantNil: false},
			{noProxy: " .example.com ", targetURL: "https://a.b.example.com/a", wantNil: true},
			{noProxy: " .example.com ", targetURL: "https://badexample.com/a", wantNil: false},
			// *.example.com matches subdomains only.
			{noProxy: "*.example.com", targetURL: "https://sub.example.com/a", wantNil: true},
			{noProxy: "*.example.com", targetURL: "https://example.com/a", wantNil: false},
			// Domain + port.
			{noProxy: ".example.com:8443", targetURL: "https://example.com:8443/a", wantNil: false},
			{noProxy: ".example.com:8443", targetURL: "https://sub.example.com:8443/a", wantNil: true},
			{noProxy: ".example.com:8443", targetURL: "https://sub.example.com/a", wantNil: false},
			{noProxy: "example.com:443", targetURL: "https://example.com/a", wantNil: true},
		}
		for _, tc := range checks {
			proxyFn := ProxyFuncFromEnv(func(k string) string {
				switch k {
				case "HTTPS_PROXY":
					return "http://127.0.0.1:7890"
				case "NO_PROXY":
					return tc.noProxy
				default:
					return ""
				}
			})
			req, err := http.NewRequest(http.MethodGet, tc.targetURL, nil)
			if err != nil {
				t.Fatalf("NewRequest(%q): %v", tc.targetURL, err)
			}
			got, err := proxyFn(req)
			if err != nil {
				t.Fatalf("ProxyFunc(noProxy=%q, target=%q) unexpected error: %v", tc.noProxy, tc.targetURL, err)
			}
			if tc.wantNil && got != nil {
				t.Fatalf("ProxyFunc(noProxy=%q, target=%q) = %v, want nil", tc.noProxy, tc.targetURL, got)
			}
			if !tc.wantNil && got == nil {
				t.Fatalf("ProxyFunc(noProxy=%q, target=%q) = nil, want proxy URL", tc.noProxy, tc.targetURL)
			}
		}
	})
}

func TestRedactEmbeddedURLs(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		want      string
		forbidden []string
	}{
		{
			name:      "https URL with userinfo query fragment and trailing period",
			in:        "download failed from https://alice:s3cr3t@release-assets.githubusercontent.com/slot.tar.gz?jwt=tok123&sig=abcd#part.",
			want:      "download failed from https://release-assets.githubusercontent.com/slot.tar.gz.",
			forbidden: []string{"alice", "s3cr3t", "tok123", "abcd", "jwt=", "#part"},
		},
		{
			name:      "socks5 and socks5h proxy URLs with credentials and IPv6 host",
			in:        "proxy dial failed: socks5://puser:ppass@127.0.0.1:1080: fallback SOCKS5H://u2:p2@[::1]:1081?k=v;",
			want:      "proxy dial failed: socks5://127.0.0.1:1080: fallback socks5h://[::1]:1081;",
			forbidden: []string{"puser", "ppass", "u2", "p2", "k=v"},
		},
		{
			name:      "http proxy URL inside brackets preserves closing bracket",
			in:        "connect failed [http://corpuser:corppass@proxy.example.com:3128/?auth=secret]",
			want:      "connect failed [http://proxy.example.com:3128/]",
			forbidden: []string{"corpuser", "corppass", "secret"},
		},
		{
			name:      "malformed escape in URL replaces entire URL token",
			in:        "error fetching https://user:pass@example.com/bad%ZZpath?sig=secret,",
			want:      "error fetching <redacted-url>,",
			forbidden: []string{"user", "pass", "secret", "bad%ZZ"},
		},
		{
			name:      "legal apostrophe and parenthesis punctuation inside userinfo and query tokens",
			in:        "proxy connect refused via http://o'connor:sec)ret@10.0.0.1:7890 for https://example.com/slot.tar.gz?tok=foo')bar&sig=xyz",
			want:      "proxy connect refused via http://10.0.0.1:7890 for https://example.com/slot.tar.gz",
			forbidden: []string{"o'connor", "connor", "sec)ret", "secret", "foo", "bar", "xyz", "tok="},
		},
		{
			name:      "wrapped parens and single quotes with punctuation inside credentials",
			in:        "failed (http://u:(p@10.0.0.1:7890) and 'socks5://a'b:c)d@10.0.0.2:1080','https://u2:p2@mirror.example/https://u3:p3@github.com/a?k=v')",
			want:      "failed (http://10.0.0.1:7890) and 'socks5://10.0.0.2:1080','https://mirror.example/https://github.com/a')",
			forbidden: []string{"u:(p", "a'b", "c)d", "u2", "p2", "u3", "p3", "k=v"},
		},
		{
			name:      "url-valued query parameter is stripped whole without leaking nested path",
			in:        "Get https://cdn.example/archive?token=https://token.example/secret-value failed",
			want:      "Get https://cdn.example/archive failed",
			forbidden: []string{"token.example", "secret-value", "token="},
		},
		{
			name:      "url-valued fragment is stripped whole without leaking nested path",
			in:        "redirect https://cdn.example/archive#https://token.example/secret-frag failed",
			want:      "redirect https://cdn.example/archive failed",
			forbidden: []string{"token.example", "secret-frag"},
		},
		{
			name:      "cdn mirror path keeps nested upstream path while stripping query containing another url",
			in:        "fetch https://u1:p1@ghfast.top/https://u2:p2@github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/slot.tar.gz?next=https://leak.example/secret-token",
			want:      "fetch https://ghfast.top/https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/slot.tar.gz",
			forbidden: []string{"u1", "p1", "u2", "p2", "leak.example", "secret-token", "next="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactEmbeddedURLs(tc.in)
			if got != tc.want {
				t.Fatalf("RedactEmbeddedURLs() = %q, want %q", got, tc.want)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(got, bad) {
					t.Fatalf("RedactEmbeddedURLs() leaked %q in %q", bad, got)
				}
			}
		})
	}
}

func TestNewProxyAwareRoundTripperConnectTunnelNoProxyRedirectsAndDialPinning(t *testing.T) {
	tlsSrv, certPool := newCustomDNSTLSServer(
		t,
		[]string{"example.com", "proxied.example.com", "direct.example.com", "private-redirect.example.com"},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive":
				_, _ = io.WriteString(w, "ok-from-"+r.Host)
			case "/to-direct":
				http.Redirect(w, r, "https://direct.example.com/archive", http.StatusFound)
			case "/to-proxied":
				http.Redirect(w, r, "https://proxied.example.com/archive", http.StatusFound)
			case "/to-private":
				http.Redirect(w, r, "https://private-redirect.example.com/archive", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}),
	)

	tlsUpstreamAddr := tlsSrv.Listener.Addr().String()
	proxySrv, proxyObs := newLocalCONNECTProxyServer(t, func(authority string) (string, error) {
		host, _, err := net.SplitHostPort(authority)
		if err != nil {
			return "", err
		}
		if host != "proxied.example.com" && host != "example.com" {
			return "", fmt.Errorf("unexpected CONNECT target %s", authority)
		}
		return tlsUpstreamAddr, nil
	})

	var directDials atomic.Int32
	directBase := &http.Transport{
		Proxy: nil,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    certPool,
		},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			directDials.Add(1)
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if host == "private-redirect.example.com" {
				return nil, errors.New("refusing CDN connection to non-public resolved address")
			}
			if host != "direct.example.com" {
				return nil, fmt.Errorf("unexpected direct dial host %s", host)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, tlsUpstreamAddr)
		},
		DisableKeepAlives: true,
	}

	env := map[string]string{
		"HTTPS_PROXY": proxySrv.URL,
		"NO_PROXY":    "direct.example.com, private-redirect.example.com",
	}
	rt := NewProxyAwareRoundTripper(ProxyTransportConfig{
		ProxyFunc:             ProxyFuncFromEnv(func(k string) string { return env[k] }),
		DirectTransport:       directBase,
		BaseTransportTemplate: directBase,
		ValidateHopURL: func(req *http.Request) error {
			if !validCDNRequestURL(req, IsPublicCDNAddr) {
				return errors.New("disallowed hop URL")
			}
			return nil
		},
	})
	defer func() {
		if closer, ok := rt.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}()

	client := &http.Client{
		Transport:     rt,
		Timeout:       10 * time.Second,
		CheckRedirect: makeCDNRedirectChecker(IsPublicCDNAddr),
	}

	// 1. Proxied request tunnels via HTTP CONNECT and verifies TLS end-to-end without touching DirectTransport.
	resp, err := client.Get("https://proxied.example.com/archive")
	if err != nil {
		t.Fatalf("proxied GET error = %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-proxied.example.com" {
		t.Fatalf("proxied GET body = %q", string(body))
	}
	if proxyObs.connectCount.Load() != 1 || directDials.Load() != 0 {
		t.Fatalf("expected 1 CONNECT and 0 direct dials, got connect=%d direct=%d", proxyObs.connectCount.Load(), directDials.Load())
	}

	// 2. NO_PROXY destination skips proxy and uses DirectTransport.
	resp, err = client.Get("https://direct.example.com/archive")
	if err != nil {
		t.Fatalf("NO_PROXY direct GET error = %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-direct.example.com" {
		t.Fatalf("direct GET body = %q", string(body))
	}
	if proxyObs.connectCount.Load() != 1 || directDials.Load() != 1 {
		t.Fatalf("expected CONNECT count unchanged (1) and direct=1, got connect=%d direct=%d", proxyObs.connectCount.Load(), directDials.Load())
	}

	// 3. Redirect crossing from proxied host -> NO_PROXY direct host.
	resp, err = client.Get("https://proxied.example.com/to-direct")
	if err != nil {
		t.Fatalf("proxied->direct redirect error = %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-direct.example.com" {
		t.Fatalf("proxied->direct redirect body = %q", string(body))
	}
	if proxyObs.connectCount.Load() != 2 || directDials.Load() != 2 {
		t.Fatalf("expected connect=2 direct=2 after proxied->direct redirect, got connect=%d direct=%d", proxyObs.connectCount.Load(), directDials.Load())
	}

	// 4. Redirect crossing from NO_PROXY direct host -> proxied host.
	resp, err = client.Get("https://direct.example.com/to-proxied")
	if err != nil {
		t.Fatalf("direct->proxied redirect error = %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-proxied.example.com" {
		t.Fatalf("direct->proxied redirect body = %q", string(body))
	}
	if proxyObs.connectCount.Load() != 3 || directDials.Load() != 3 {
		t.Fatalf("expected connect=3 direct=3 after direct->proxied redirect, got connect=%d direct=%d", proxyObs.connectCount.Load(), directDials.Load())
	}

	// 5. Redirect from proxied host to NO_PROXY host resolving to non-public address is refused by DirectTransport.
	if _, err := client.Get("https://proxied.example.com/to-private"); err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("expected DirectTransport SSRF refusal on private NO_PROXY redirect, got: %v", err)
	}

	// 6. ValidateHopURL rejects non-HTTPS and literal Fake-IP before contacting the proxy.
	beforeConnects := proxyObs.connectCount.Load()
	for _, disallowed := range []string{
		"http://proxied.example.com/archive",
		"https://198.18.0.1/archive",
		"https://[fc00::1]/archive",
		"https://127.0.0.1/archive",
	} {
		if _, err := client.Get(disallowed); err == nil {
			t.Fatalf("expected %q to be rejected before dialing proxy", disallowed)
		}
	}
	if proxyObs.connectCount.Load() != beforeConnects {
		t.Fatalf("disallowed hop URL triggered CONNECT request (%d -> %d)", beforeConnects, proxyObs.connectCount.Load())
	}

	// 7. Dial pinning on proxied transport refuses any address other than canonical proxy host:port.
	var baseDialCalls atomic.Int32
	pinnedWrapper := NewProxyAwareRoundTripper(ProxyTransportConfig{
		ProxyFunc: func(*http.Request) (*url.URL, error) {
			return url.Parse("http://127.0.0.1:7890")
		},
		ProxyDialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			baseDialCalls.Add(1)
			return nil, fmt.Errorf("simulated proxy dial to %s", addr)
		},
	}).(*proxyAwareRoundTripper)

	cleanProxyURL, expectedAddr, err := parseProxyEnvValue("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	proxiedTr := pinnedWrapper.proxiedTransportFor(cleanProxyURL, expectedAddr)
	for _, unexpectedAddr := range []string{"169.254.169.254:80", "example.com:443", "127.0.0.1:7891"} {
		if _, err := proxiedTr.DialContext(t.Context(), "tcp", unexpectedAddr); err == nil || !strings.Contains(err.Error(), "unexpected address") {
			t.Fatalf("expected dial pinning refusal for %q, got: %v", unexpectedAddr, err)
		}
	}
	if _, err := proxiedTr.DialContext(t.Context(), "udp", "127.0.0.1:7890"); err == nil || !strings.Contains(err.Error(), "unsupported network") {
		t.Fatalf("expected network refusal for udp, got: %v", err)
	}
	if baseDialCalls.Load() != 0 {
		t.Fatalf("pinned proxy dialer invoked baseDial on mismatched target (%d calls)", baseDialCalls.Load())
	}
	if _, err := proxiedTr.DialContext(t.Context(), "tcp", "127.0.0.1:7890"); err == nil || !strings.Contains(err.Error(), "simulated proxy dial to 127.0.0.1:7890") {
		t.Fatalf("expected exact proxy address dial to reach baseDial, got: %v", err)
	}
	if baseDialCalls.Load() != 1 {
		t.Fatalf("expected 1 baseDial call for exact proxy address, got %d", baseDialCalls.Load())
	}
	pinnedWrapper.CloseIdleConnections()

	// 8. Leading-dot NO_PROXY (.example.com) keeps apex example.com proxied while redirected subdomain bypasses to direct.
	leadingDotEnv := map[string]string{
		"HTTPS_PROXY": proxySrv.URL,
		"NO_PROXY":    ".example.com",
	}
	leadingDotRT := NewProxyAwareRoundTripper(ProxyTransportConfig{
		ProxyFunc:             ProxyFuncFromEnv(func(k string) string { return leadingDotEnv[k] }),
		DirectTransport:       directBase,
		BaseTransportTemplate: directBase,
		ValidateHopURL: func(req *http.Request) error {
			if !validCDNRequestURL(req, IsPublicCDNAddr) {
				return errors.New("disallowed hop URL")
			}
			return nil
		},
	})
	defer func() {
		if closer, ok := leadingDotRT.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}()
	leadingDotClient := &http.Client{
		Transport:     leadingDotRT,
		Timeout:       10 * time.Second,
		CheckRedirect: makeCDNRedirectChecker(IsPublicCDNAddr),
	}
	beforeApexConnects := proxyObs.connectCount.Load()
	beforeApexDirect := directDials.Load()
	resp, err = leadingDotClient.Get("https://example.com/to-direct")
	if err != nil {
		t.Fatalf("leading-dot NO_PROXY apex->subdomain redirect error = %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-direct.example.com" {
		t.Fatalf("leading-dot redirect body = %q", string(body))
	}
	if proxyObs.connectCount.Load() != beforeApexConnects+1 || directDials.Load() != beforeApexDirect+1 {
		t.Fatalf("expected apex proxied (+1 connect) and subdomain direct (+1 direct), got connect %d->%d direct %d->%d",
			beforeApexConnects, proxyObs.connectCount.Load(), beforeApexDirect, directDials.Load())
	}
}
