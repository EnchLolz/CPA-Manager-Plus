//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSlotControlResolveDownloadPoliciesFakeIPAndStrict(t *testing.T) {
	t.Run("fake-ip TUN mode allows DNS-resolved 198.18.0.0/15 while blocking literal Fake-IP, non-canonical literals, private, and RFC 6598 IPs", func(t *testing.T) {
		var lookupCalls atomic.Int32
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					lookupCalls.Add(1)
					switch host {
					case "api.github.com":
						return []netip.Addr{netip.MustParseAddr("198.18.0.10")}, nil
					case "github.com":
						return []netip.Addr{netip.MustParseAddr("198.18.0.17")}, nil
					case "release-assets.githubusercontent.com":
						return []netip.Addr{netip.MustParseAddr("198.18.3.157")}, nil
					case "private.example":
						return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
					case "cgnat.example":
						return []netip.Addr{netip.MustParseAddr("100.64.0.1")}, nil
					default:
						return nil, fmt.Errorf("unexpected host %s", host)
					}
				},
			},
		}

		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())

		// DNS-resolved RFC 2544 Fake-IP addresses are permitted in Fake-IP TUN mode.
		if !dialPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("dialPolicy must permit 198.18.0.17 in Fake-IP TUN mode")
		}
		if !dialPolicy(netip.MustParseAddr("198.18.3.157")) {
			t.Fatal("dialPolicy must permit 198.18.3.157 in Fake-IP TUN mode")
		}

		// Literal Fake-IP, trailing-dot localhost, and non-canonical IPv4 forms remain strictly rejected.
		if literalPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("literalPolicy must reject literal 198.18.0.17 even in Fake-IP TUN mode")
		}
		blockedURLs := []string{
			"https://198.18.0.17/slot.tar.gz",
			"https://198.18.0.17./slot.tar.gz",
			"https://0xc6.0x12.0x00.0x11/slot.tar.gz",
			"https://0xc6120011/slot.tar.gz",
			"https://3323068433/slot.tar.gz",
			"https://198.18.17/slot.tar.gz",
			"https://0306.022.0.021/slot.tar.gz",
			"https://localhost./slot.tar.gz",
			"https://sub.localhost./slot.tar.gz",
			"https://[::ffff:198.18.0.17]/slot.tar.gz",
			"https://[fc00::1]/slot.tar.gz",
			"https://[fc00:3fff::1]/slot.tar.gz",
		}
		client := srv.newSSRFProtectedHTTPClient(context.Background())
		for _, rawURL := range blockedURLs {
			if _, err := validateSlotArchiveHTTPSURL(rawURL, literalPolicy); err == nil {
				t.Fatalf("expected archive_url %q to be rejected", rawURL)
			}
			req, err := http.NewRequest(http.MethodGet, rawURL, nil)
			if err != nil {
				t.Fatalf("NewRequest(%q): %v", rawURL, err)
			}
			if err := client.CheckRedirect(req, []*http.Request{req}); err == nil {
				t.Fatalf("expected CheckRedirect to block %q", rawURL)
			}
		}

		// Private, loopback, link-local, and RFC 6598 addresses remain strictly blocked in Fake-IP TUN mode.
		for _, blocked := range []string{"127.0.0.1", "10.10.10.3", "100.64.0.1", "192.168.1.1", "172.16.0.1", "169.254.169.254", "::1", "fc00::1"} {
			if dialPolicy(netip.MustParseAddr(blocked)) {
				t.Fatalf("dialPolicy must reject %s even in Fake-IP TUN mode", blocked)
			}
		}

		// Redirects to domain targets (e.g. release-assets.githubusercontent.com) pass URL validation.
		domainReq, err := http.NewRequest(http.MethodGet, "https://release-assets.githubusercontent.com/slot.tar.gz", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.CheckRedirect(domainReq, []*http.Request{domainReq}); err != nil {
			t.Fatalf("expected CheckRedirect to allow HTTPS domain redirect target, got: %v", err)
		}

		// Direct DialContext enforcement: literal & non-canonical hosts must be rejected BEFORE DNS lookup.
		transport, ok := client.Transport.(*http.Transport)
		if !ok || transport.DialContext == nil {
			t.Fatal("expected *http.Transport with DialContext")
		}
		beforeLookups := lookupCalls.Load()
		for _, hostPort := range []string{
			"198.18.0.17:443",
			"198.18.0.17.:443",
			"0xc6.0x12.0x00.0x11:443",
			"0xc6120011:443",
			"3323068433:443",
			"198.18.17:443",
			"0306.022.0.021:443",
			"localhost.:443",
			"sub.localhost.:443",
			"[fc00::1]:443",
		} {
			conn, dialErr := transport.DialContext(context.Background(), "tcp", hostPort)
			if conn != nil {
				_ = conn.Close()
			}
			if dialErr == nil {
				t.Fatalf("DialContext must reject literal/non-canonical target %q", hostPort)
			}
		}
		if got := lookupCalls.Load(); got != beforeLookups {
			t.Fatalf("DialContext must reject literal/non-canonical targets before DNS lookup (lookups increased from %d to %d)", beforeLookups, got)
		}

		// Direct DialContext enforcement: DNS-resolved private & RFC 6598 targets are blocked by dialPolicy.
		for _, blockedHost := range []string{"private.example:443", "cgnat.example:443"} {
			conn, dialErr := transport.DialContext(context.Background(), "tcp", blockedHost)
			if conn != nil {
				_ = conn.Close()
			}
			if dialErr == nil || !strings.Contains(dialErr.Error(), "disallowed IP") {
				t.Fatalf("DialContext(%q) expected disallowed IP error, got: %v", blockedHost, dialErr)
			}
		}

		// Direct DialContext enforcement: DNS-resolved Fake-IP target passes dialPolicy and proceeds to net.Dialer.
		dialCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		conn, dialErr := transport.DialContext(dialCtx, "tcp", "release-assets.githubusercontent.com:443")
		if conn != nil {
			_ = conn.Close()
		}
		if dialErr != nil && (strings.Contains(dialErr.Error(), "disallowed") || strings.Contains(dialErr.Error(), "not permitted")) {
			t.Fatalf("DialContext must allow DNS-resolved Fake-IP in Fake-IP TUN mode instead of policy block, got: %v", dialErr)
		}
	})

	t.Run("standard public DNS mode rejects 198.18.0.0/15 for both literal and DNS-resolved hosts", func(t *testing.T) {
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					switch host {
					case "api.github.com":
						return []netip.Addr{netip.MustParseAddr("140.82.121.6")}, nil
					default:
						return []netip.Addr{netip.MustParseAddr("198.18.0.17")}, nil
					}
				},
			},
		}

		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		if literalPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("literalPolicy must reject 198.18.0.17 in standard public DNS mode")
		}
		if dialPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("dialPolicy must reject 198.18.0.17 in standard public DNS mode")
		}
		if !dialPolicy(netip.MustParseAddr("140.82.121.6")) {
			t.Fatal("dialPolicy must permit public IP 140.82.121.6")
		}

		client := srv.newSSRFProtectedHTTPClient(context.Background())
		transport := client.Transport.(*http.Transport)
		conn, err := transport.DialContext(context.Background(), "tcp", "github.com:443")
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "disallowed IP 198.18.0.17") {
			t.Fatalf("expected DialContext to block 198.18.0.17 in standard DNS mode, got: %v", err)
		}
	})

	t.Run("mixed Fake-IP and private api.github.com probe falls back to strict public-only policy", func(t *testing.T) {
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					switch host {
					case "api.github.com":
						return []netip.Addr{
							netip.MustParseAddr("198.18.0.10"),
							netip.MustParseAddr("10.0.0.1"),
						}, nil
					default:
						return []netip.Addr{netip.MustParseAddr("198.18.3.157")}, nil
					}
				},
			},
		}

		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		if literalPolicy(netip.MustParseAddr("198.18.3.157")) {
			t.Fatal("literalPolicy must reject 198.18.3.157 when api.github.com returns mixed private+Fake-IP")
		}
		if dialPolicy(netip.MustParseAddr("198.18.3.157")) {
			t.Fatal("dialPolicy must fall back to strict public-only when api.github.com returns mixed private+Fake-IP")
		}
	})

	t.Run("explicit custom ArchiveAddrPolicy overrides auto-detection for both literal and dial checks", func(t *testing.T) {
		custom := func(ip netip.Addr) bool { return ip.IsLoopback() }
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveAddrPolicy: custom,
			},
		}
		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		if !literalPolicy(netip.MustParseAddr("127.0.0.1")) || !dialPolicy(netip.MustParseAddr("127.0.0.1")) {
			t.Fatal("explicit custom ArchiveAddrPolicy must be preserved")
		}
		if dialPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("explicit custom ArchiveAddrPolicy must not be widened to Fake-IP")
		}
	})

	t.Run("StartSlotControlServer preserves nil ArchiveAddrPolicy and rejects literal Fake-IP and non-canonical hosts via HTTP prepare", func(t *testing.T) {
		dataDir := t.TempDir()
		store := NewSlotStoreWithOwner(
			filepath.Join(dataDir, "runtime", "cpamp"),
			filepath.Join(dataDir, "runtime", "cpamp", "slots"),
			filepath.Join(dataDir, "runtime", "cpamp", "slot-state.json"),
			1,
			os.Geteuid(),
			false,
		)
		tok := strings.Repeat("a", 32)
		srv, err := StartSlotControlServer(SlotControlConfig{
			ListenAddr:    "127.0.0.1:0",
			Mode:          LauncherModeDocker,
			LauncherToken: tok,
			Base: BaseInstallationInfo{
				BaseVersion: "v2.0.0-beta.2",
			},
			DataDir:    dataDir,
			ManagerUID: os.Geteuid(),
			Store:      store,
			ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
				if host == "api.github.com" {
					return []netip.Addr{netip.MustParseAddr("198.18.0.10")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("198.18.0.17")}, nil
			},
		})
		if err != nil {
			t.Fatalf("StartSlotControlServer failed: %v", err)
		}
		defer func() {
			_ = srv.Shutdown(context.Background())
		}()

		if srv.cfg.ArchiveAddrPolicy != nil {
			t.Fatal("StartSlotControlServer must keep nil ArchiveAddrPolicy for per-download Fake-IP detection")
		}
		_, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		if !dialPolicy(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("expected Fake-IP dialPolicy after StartSlotControlServer with nil ArchiveAddrPolicy")
		}
		if srv.literalArchiveAddrPolicy()(netip.MustParseAddr("198.18.0.17")) {
			t.Fatal("expected strict literalArchiveAddrPolicy to reject 198.18.0.17")
		}

		httpClient := &http.Client{Timeout: 5 * time.Second}
		for _, badURL := range []string{
			"https://198.18.0.17/slot.tar.gz",
			"https://198.18.0.17./slot.tar.gz",
			"https://0xc6.0x12.0x00.0x11/slot.tar.gz",
			"https://3323068433/slot.tar.gz",
			"https://localhost./slot.tar.gz",
			"https://sub.localhost./slot.tar.gz",
			"https://[fc00::1]/slot.tar.gz",
		} {
			body, err := json.Marshal(map[string]any{
				"target_version":  "v2.0.0-beta.3",
				"archive_url":     badURL,
				"expected_sha256": "sha256:" + strings.Repeat("b", 64),
				"expected_size":   1024,
			})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequest(http.MethodPost, "http://"+srv.BoundAddr()+"/v1/launcher/slot/prepare", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := httpClient.Do(req)
			if err != nil {
				t.Fatalf("POST /prepare(%q): %v", badURL, err)
			}
			respBytes, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				t.Fatalf("POST /prepare(%q) read body: %v", badURL, readErr)
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("POST /prepare(%q): expected HTTP 400, got %d (%s)", badURL, resp.StatusCode, string(respBytes))
			}
			var errResp slotErrorEnvelope
			if err := json.Unmarshal(respBytes, &errResp); err != nil {
				t.Fatalf("POST /prepare(%q): decode error JSON %q: %v", badURL, string(respBytes), err)
			}
			if errResp.Code != SlotCodeInvalidRequest {
				t.Fatalf("POST /prepare(%q): expected code=%q, got %q (body=%s)", badURL, SlotCodeInvalidRequest, errResp.Code, string(respBytes))
			}
			if !strings.Contains(errResp.Message, "archive_url") || strings.Contains(errResp.Message, "expected_sha256") {
				t.Fatalf("POST /prepare(%q): expected archive_url rejection message, got %q (body=%s)", badURL, errResp.Message, string(respBytes))
			}
		}
	})

	t.Run("IPv6-only Fake-IP TUN mode permits fc00::/18 while blocking 198.18.0.0/15, fd00::/8, fc00:4000::/18, and literal [fc00::x]", func(t *testing.T) {
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					switch host {
					case "api.github.com":
						return []netip.Addr{netip.MustParseAddr("fc00::10")}, nil
					case "release-assets.githubusercontent.com":
						return []netip.Addr{netip.MustParseAddr("fc00:1234::99")}, nil
					case "ipv4-fake.example":
						return []netip.Addr{netip.MustParseAddr("198.18.0.17")}, nil
					case "ula-fd.example":
						return []netip.Addr{netip.MustParseAddr("fd00::1")}, nil
					case "ula-outside18.example":
						return []netip.Addr{netip.MustParseAddr("fc00:4000::1")}, nil
					default:
						return nil, fmt.Errorf("unexpected host %s", host)
					}
				},
			},
		}

		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		for _, permitted := range []string{"fc00::17", "fc00:3fff:ffff:ffff:ffff:ffff:ffff:ffff", "2606:4700:4700::1111", "140.82.121.6"} {
			if !dialPolicy(netip.MustParseAddr(permitted)) {
				t.Fatalf("IPv6 Fake-IP dialPolicy must permit %s", permitted)
			}
		}
		for _, blocked := range []string{"198.18.0.17", "198.19.255.254", "fd00::1", "fc00:4000::1", "fc01::1", "fe80::1", "::1", "10.0.0.1", "127.0.0.1"} {
			if dialPolicy(netip.MustParseAddr(blocked)) {
				t.Fatalf("IPv6 Fake-IP dialPolicy must block %s", blocked)
			}
		}
		if literalPolicy(netip.MustParseAddr("fc00::17")) {
			t.Fatal("literalPolicy must always reject literal fc00::17")
		}
		if _, err := validateSlotArchiveHTTPSURL("https://[fc00::17]/slot.tar.gz", literalPolicy); err == nil {
			t.Fatal("expected literal https://[fc00::17]/slot.tar.gz to be rejected")
		}

		client := srv.newSSRFProtectedHTTPClient(context.Background())
		transport := client.Transport.(*http.Transport)
		for _, disallowedHost := range []string{"ipv4-fake.example:443", "ula-fd.example:443", "ula-outside18.example:443"} {
			conn, err := transport.DialContext(context.Background(), "tcp", disallowedHost)
			if conn != nil {
				_ = conn.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "disallowed IP") {
				t.Fatalf("DialContext(%q) expected disallowed IP error, got: %v", disallowedHost, err)
			}
		}
	})

	t.Run("dual-stack Fake-IP TUN mode permits 198.18.0.0/15 and fc00::/18 while blocking fd00::/8, fc00:4000::/18, and all literal Fake-IPs", func(t *testing.T) {
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					switch host {
					case "api.github.com":
						return []netip.Addr{
							netip.MustParseAddr("198.18.0.10"),
							netip.MustParseAddr("fc00::10"),
						}, nil
					default:
						return nil, fmt.Errorf("unexpected host %s", host)
					}
				},
			},
		}
		literalPolicy, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		for _, permitted := range []string{"198.18.0.17", "fc00::17", "fc00:3fff::1", "140.82.121.6", "2606:4700:4700::1111"} {
			if !dialPolicy(netip.MustParseAddr(permitted)) {
				t.Fatalf("dual-stack Fake-IP dialPolicy must permit %s", permitted)
			}
		}
		for _, blocked := range []string{"fd00::1", "fc00:4000::1", "fc01::1", "fe80::1", "::1", "10.0.0.1", "100.64.0.1", "127.0.0.1"} {
			if dialPolicy(netip.MustParseAddr(blocked)) {
				t.Fatalf("dual-stack Fake-IP dialPolicy must block %s", blocked)
			}
		}
		for _, literalFake := range []string{
			"https://198.18.0.17/slot.tar.gz",
			"https://[fc00::17]/slot.tar.gz",
			"https://[::ffff:198.18.0.17]/slot.tar.gz",
		} {
			if _, err := validateSlotArchiveHTTPSURL(literalFake, literalPolicy); err == nil {
				t.Fatalf("literal Fake-IP URL %q must remain blocked", literalFake)
			}
		}
	})

	t.Run("mixed fc00::/18 and fd00::/8 api.github.com probe falls back to strict public-only policy", func(t *testing.T) {
		srv := &SlotControlServer{
			cfg: SlotControlConfig{
				ArchiveLookupIP: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
					return []netip.Addr{
						netip.MustParseAddr("fc00::10"),
						netip.MustParseAddr("fd00::1"),
					}, nil
				},
			},
		}
		_, dialPolicy := srv.resolveDownloadPolicies(context.Background())
		if dialPolicy(netip.MustParseAddr("fc00::10")) || dialPolicy(netip.MustParseAddr("198.18.0.10")) {
			t.Fatal("expected mixed fc00::10 + fd00::1 probe to fall back to strict public-only policy")
		}
	})
}

func TestSanitizeSlotDownloadErrorStripsPresignedQueryTokens(t *testing.T) {
	t.Run("flat url.Error keeps inner cause without URL query", func(t *testing.T) {
		raw := &url.Error{
			Op:  "Get",
			URL: "https://release-assets.githubusercontent.com/slot.tar.gz?jwt=secret-token&sig=deadbeef",
			Err: errors.New(`archive host "release-assets.githubusercontent.com" resolved to disallowed IP 198.18.3.157`),
		}
		got := sanitizeSlotDownloadError(raw)
		if strings.Contains(got, "secret-token") || strings.Contains(got, "deadbeef") || strings.Contains(got, "jwt=") {
			t.Fatalf("sanitizeSlotDownloadError leaked query parameters: %q", got)
		}
		if !strings.Contains(got, "198.18.3.157") {
			t.Fatalf("sanitizeSlotDownloadError lost inner cause: %q", got)
		}
	})

	t.Run("malformed redirect Location header never leaks presigned query tokens", func(t *testing.T) {
		for _, location := range []string{
			"https://release-assets.githubusercontent.com/slot%ZZ.tar.gz?jwt=secret-token&sig=deadbeef",
			"/assets/slot%ZZ.tar.gz?jwt=secret-token&sig=deadbeef",
		} {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			}))
			_, err := ts.Client().Get(ts.URL + "/download")
			ts.Close()
			if err == nil {
				t.Fatalf("expected redirect Location parse error for %q", location)
			}
			got := sanitizeSlotDownloadError(err)
			if strings.Contains(got, "secret-token") || strings.Contains(got, "deadbeef") || strings.Contains(got, "jwt=") || strings.Contains(got, "sig=") {
				t.Fatalf("sanitizeSlotDownloadError leaked Location header tokens for %q: %q", location, got)
			}
			if !strings.Contains(got, "Location header") {
				t.Fatalf("expected sanitized Location diagnostic, got: %q", got)
			}
		}
	})

	t.Run("nested url.Error unwraps all layers", func(t *testing.T) {
		raw := &url.Error{
			Op:  "Get",
			URL: "https://github.com/download?jwt=outer-secret",
			Err: fmt.Errorf("redirect blocked: %w", fmt.Errorf("invalid archive_url: %w", &url.Error{
				Op:  "parse",
				URL: "https://release-assets.githubusercontent.com/slot.tar.gz?sig=inner-secret",
				Err: errors.New("invalid port"),
			})),
		}
		got := sanitizeSlotDownloadError(raw)
		if strings.Contains(got, "outer-secret") || strings.Contains(got, "inner-secret") || strings.Contains(got, "jwt=") || strings.Contains(got, "sig=") {
			t.Fatalf("sanitizeSlotDownloadError leaked nested URL tokens: %q", got)
		}
		if !strings.Contains(got, "invalid port") {
			t.Fatalf("sanitizeSlotDownloadError lost innermost cause: %q", got)
		}
	})

	t.Run("url.Error with nil inner Err never falls back to raw URL", func(t *testing.T) {
		raw := &url.Error{
			Op:  "Get",
			URL: "https://release-assets.githubusercontent.com/slot.tar.gz?jwt=secret-token&sig=deadbeef",
			Err: nil,
		}
		got := sanitizeSlotDownloadError(raw)
		if strings.Contains(got, "secret-token") || strings.Contains(got, "deadbeef") || strings.Contains(got, "release-assets") {
			t.Fatalf("sanitizeSlotDownloadError leaked URL when Err == nil: %q", got)
		}
		if got != "Get: request error" {
			t.Fatalf("unexpected nil-Err sanitized string: %q", got)
		}
	})

	t.Run("embedded URLs in plain error messages strip userinfo, query, and fragment", func(t *testing.T) {
		raw := errors.New("upstream rejected https://user:pass@release-assets.githubusercontent.com/slot.tar.gz?jwt=secret-token#frag.")
		got := sanitizeSlotDownloadError(raw)
		for _, forbidden := range []string{"user:pass", "secret-token", "jwt=", "#frag"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("sanitizeSlotDownloadError leaked %q in %q", forbidden, got)
			}
		}
		if !strings.Contains(got, "https://release-assets.githubusercontent.com/slot.tar.gz.") {
			t.Fatalf("expected sanitized host/path to remain, got: %q", got)
		}
	})

	t.Run("embedded socks5, socks5h, and http proxy credentials and query tokens are redacted", func(t *testing.T) {
		raw := errors.New("proxyconnect tcp: dial socks5://puser:ppass@127.0.0.1:1080: via http://huser:hpass@proxy.local:3128?auth=tok#frag; fallback socks5h://suser:spass@[::1]:1081.")
		got := sanitizeSlotDownloadError(raw)
		for _, forbidden := range []string{"puser", "ppass", "huser", "hpass", "suser", "spass", "auth=tok", "#frag"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("sanitizeSlotDownloadError leaked %q in %q", forbidden, got)
			}
		}
		for _, kept := range []string{"socks5://127.0.0.1:1080:", "http://proxy.local:3128;", "socks5h://[::1]:1081."} {
			if !strings.Contains(got, kept) {
				t.Fatalf("expected sanitized proxy endpoint %q in %q", kept, got)
			}
		}
	})

	t.Run("formatSlotDownloadErrorDetail strips control chars, collapses whitespace, redacts URLs, and caps at 240 runes", func(t *testing.T) {
		dirtyReason := "Get:\r\n\tdial\x00\x1b\x7f   socks5://proxyu:proxyp@127.0.0.1:1080:   upstream https://u:p@example.com/a.tar.gz?token=topsecret   " + strings.Repeat("诊断", 160)
		detail := formatSlotDownloadErrorDetail("github.com", dirtyReason)
		if strings.ContainsAny(detail, "\r\n\t\x00\x1b\x7f") {
			t.Fatalf("detail retained control characters: %q", detail)
		}
		if strings.Contains(detail, "  ") {
			t.Fatalf("detail retained repeated spaces: %q", detail)
		}
		for _, forbidden := range []string{"proxyu", "proxyp", "topsecret", "u:p"} {
			if strings.Contains(detail, forbidden) {
				t.Fatalf("detail leaked %q in %q", forbidden, detail)
			}
		}
		if !strings.HasPrefix(detail, "github.com: Get: dial socks5://127.0.0.1:1080: upstream https://example.com/a.tar.gz ") {
			t.Fatalf("unexpected detail prefix: %q", detail)
		}
		if runeLen := utf8.RuneCountInString(detail); runeLen != maxSlotErrorDetailRunes || !strings.HasSuffix(detail, "…") {
			t.Fatalf("detail rune count = %d (want %d ending with ellipsis): %q", runeLen, maxSlotErrorDetailRunes, detail)
		}
	})
}

func newSlotTestCustomHostTLSServer(t *testing.T, dnsNames []string, handler http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(10),
		Subject:               pkix.Name{CommonName: "cpamp-launcher-slot-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(11),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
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

func newSlotTestHTTPCONNECTProxy(t *testing.T, targetAddr string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var connects atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		connects.Add(1)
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
		var reader io.Reader = clientConn
		if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
			n := clientBuf.Reader.Buffered()
			reader = io.MultiReader(io.LimitReader(clientBuf.Reader, int64(n)), clientConn)
		}
		done := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(upstream, reader)
			if tc, ok := upstream.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
			done <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(clientConn, upstream)
			if tc, ok := clientConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
			done <- struct{}{}
		}()
		<-done
		<-done
		_ = clientConn.Close()
		_ = upstream.Close()
	}))
	t.Cleanup(proxySrv.Close)
	return proxySrv, &connects
}

func TestSlotPrepareErrorDetailLifecycleAndHTTPConnectProxyDownload(t *testing.T) {
	archiveBytes, archiveSHA := buildSignedSlotArchive(t, slotArchiveBuildOptions{
		Version:          "v2.0.0-beta.3",
		SchemaGeneration: 1,
	})

	tlsSrv, certPool := newSlotTestCustomHostTLSServer(
		t,
		[]string{"releases.example.com"},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/status-502.tar.gz":
				w.WriteHeader(http.StatusBadGateway)
			case "/short-size.tar.gz":
				short := archiveBytes[:len(archiveBytes)/2]
				w.Header().Set("Content-Length", strconv.Itoa(len(short)))
				_, _ = w.Write(short)
			case "/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz":
				w.Header().Set("Content-Type", "application/gzip")
				w.Header().Set("Content-Length", strconv.Itoa(len(archiveBytes)))
				_, _ = w.Write(archiveBytes)
			default:
				http.NotFound(w, r)
			}
		}),
	)
	proxySrv, connectCount := newSlotTestHTTPCONNECTProxy(t, tlsSrv.Listener.Addr().String())
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "")

	dataDir := t.TempDir()
	registerSlotTempCleanup(t, dataDir)
	store := NewSlotStoreWithOwner(
		filepath.Join(dataDir, "runtime", "cpamp"),
		filepath.Join(dataDir, "runtime", "cpamp", "slots"),
		filepath.Join(dataDir, "runtime", "cpamp", "slot-state.json"),
		1,
		os.Geteuid(),
		false,
	)
	tok := strings.Repeat("d", 32)
	var dnsLookupCount atomic.Int32
	srv, err := StartSlotControlServer(SlotControlConfig{
		ListenAddr:    "127.0.0.1:0",
		Mode:          LauncherModeDocker,
		LauncherToken: tok,
		Base: BaseInstallationInfo{
			BaseVersion: "v2.0.0-beta.2",
		},
		DataDir:           dataDir,
		ManagerUID:        os.Geteuid(),
		Store:             store,
		ArchiveTLSRootCAs: certPool,
		ArchiveLookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			dnsLookupCount.Add(1)
			return nil, fmt.Errorf("simulated air-gapped DNS failure for %s", host)
		},
	})
	if err != nil {
		t.Fatalf("StartSlotControlServer failed: %v", err)
	}
	defer func() {
		_ = srv.Shutdown(context.Background())
	}()

	controlClient := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	baseURL := "http://" + srv.BoundAddr()
	doPrepare := func(archiveURL string, expectedSize int64) {
		t.Helper()
		reqBody, err := json.Marshal(map[string]any{
			"target_version":  "v2.0.0-beta.3",
			"archive_url":     archiveURL,
			"expected_sha256": archiveSHA,
			"expected_size":   expectedSize,
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/launcher/slot/prepare", bytes.NewReader(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := controlClient.Do(req)
		if err != nil {
			t.Fatalf("POST /prepare: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /prepare status = %d (%s), want 202", resp.StatusCode, string(raw))
		}
		var op SlotPrepareOperation
		if err := json.Unmarshal(raw, &op); err != nil {
			t.Fatal(err)
		}
		if op.ErrorDetail != "" {
			t.Fatalf("new prepare operation must start with empty error_detail, got %q", op.ErrorDetail)
		}
	}
	awaitTerminalPrepOp := func() (SlotPrepareOperation, slotStatusResponse, []byte) {
		t.Helper()
		var latest slotStatusResponse
		var latestRaw []byte
		waitForCondition(t, 5*time.Second, func() bool {
			req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/launcher/slot/status", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := controlClient.Do(req)
			if err != nil {
				return false
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var st slotStatusResponse
			if err := json.Unmarshal(raw, &st); err != nil || st.PrepareOperation == nil {
				return false
			}
			latest = st
			latestRaw = raw
			return st.PrepareOperation.Phase == SlotPreparePhaseFailed || st.PrepareOperation.Phase == SlotPreparePhaseSucceeded
		})
		return *latest.PrepareOperation, latest, latestRaw
	}

	// 1. Upstream HTTP 502 via CONNECT proxy populates error_detail = "releases.example.com: HTTP 502" without query tokens or host paths.
	doPrepare("https://releases.example.com/status-502.tar.gz?jwt=presigned-secret-token", int64(len(archiveBytes)))
	op, _, _ := awaitTerminalPrepOp()
	if op.Phase != SlotPreparePhaseFailed || op.ErrorCode != SlotCodeDownloadFailed {
		t.Fatalf("expected failed/download_failed on HTTP 502, got %+v", op)
	}
	if op.ErrorDetail != "releases.example.com: HTTP 502" {
		t.Fatalf("error_detail = %q, want %q", op.ErrorDetail, "releases.example.com: HTTP 502")
	}

	// 2. Archive size mismatch populates archive_invalid error_detail with actual vs expected byte counts.
	doPrepare("https://releases.example.com/short-size.tar.gz?jwt=presigned-secret-token", int64(len(archiveBytes)))
	op, _, _ = awaitTerminalPrepOp()
	if op.Phase != SlotPreparePhaseFailed || op.ErrorCode != SlotCodeArchiveInvalid {
		t.Fatalf("expected failed/archive_invalid on short archive, got %+v", op)
	}
	wantSizeDetail := fmt.Sprintf("downloaded %d bytes, expected %d bytes", len(archiveBytes)/2, len(archiveBytes))
	if op.ErrorDetail != wantSizeDetail {
		t.Fatalf("size mismatch error_detail = %q, want %q", op.ErrorDetail, wantSizeDetail)
	}

	// 3. Invalid proxy configuration fails closed with sanitized error_detail and never leaks proxy credentials or filesystem paths.
	t.Setenv("HTTPS_PROXY", "ftp://proxy-admin:proxy-secret@127.0.0.1:21")
	doPrepare("https://releases.example.com/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz?jwt=presigned-secret-token", int64(len(archiveBytes)))
	op, _, _ = awaitTerminalPrepOp()
	if op.Phase != SlotPreparePhaseFailed || op.ErrorCode != SlotCodeDownloadFailed || op.ErrorDetail == "" {
		t.Fatalf("expected failed/download_failed with non-empty error_detail on invalid proxy, got %+v", op)
	}
	for _, forbidden := range []string{"proxy-admin", "proxy-secret", "presigned-secret-token", dataDir} {
		if strings.Contains(op.ErrorDetail, forbidden) {
			t.Fatalf("error_detail leaked %q in %q", forbidden, op.ErrorDetail)
		}
	}

	// 4. End-to-end signed slot download through HTTP CONNECT proxy succeeds, never touches local DNS, and clears error_detail.
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	beforeConnects := connectCount.Load()
	doPrepare("https://releases.example.com/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz", int64(len(archiveBytes)))
	op, st, rawStatus := awaitTerminalPrepOp()
	if op.Phase != SlotPreparePhaseSucceeded || op.ErrorCode != "" || op.ErrorDetail != "" {
		t.Fatalf("expected succeeded prepare with cleared error_code/error_detail, got %+v", op)
	}
	if strings.Contains(string(rawStatus), `"error_detail"`) {
		t.Fatalf("succeeded status JSON must omit empty error_detail, got %s", string(rawStatus))
	}
	if !slices.Contains(st.StagedSlots, "v2.0.0-beta.3") {
		t.Fatalf("expected v2.0.0-beta.3 in staged_slots, got %v", st.StagedSlots)
	}
	if connectCount.Load() <= beforeConnects {
		t.Fatalf("expected slot download to traverse HTTP CONNECT proxy (connects=%d)", connectCount.Load())
	}
	if dnsLookupCount.Load() != 0 {
		t.Fatalf("proxied slot download must not block on local Fake-IP or host DNS lookups (dnsLookupCount=%d)", dnsLookupCount.Load())
	}
}

func TestSanitizeSlotDownloadErrorStripsLocalPathErrorPaths(t *testing.T) {
	pathErr := &os.PathError{
		Op:   "write",
		Path: "/data/runtime/cpamp/slots/.slot-dl-secret-tmp.tar.gz",
		Err:  errors.New("no space left on device"),
	}
	got := sanitizeSlotDownloadError(pathErr)
	if strings.Contains(got, "/data/runtime") || strings.Contains(got, ".slot-dl-secret-tmp") {
		t.Fatalf("sanitizeSlotDownloadError leaked local filesystem path: %q", got)
	}
	if !strings.Contains(got, "no space left on device") {
		t.Fatalf("expected underlying write errno in sanitized error, got %q", got)
	}
}
