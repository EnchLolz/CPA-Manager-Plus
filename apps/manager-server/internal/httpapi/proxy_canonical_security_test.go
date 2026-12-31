package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestV2ProxyCanonicalizationSecurityBoundaryAndCompatibility(t *testing.T) {
	const (
		savedMgmtKey = "cpa-v2-saved-mgmt-key"
		callerCPAKey = "sk-v2-caller-cpa-client"
	)

	var normProxyHits atomic.Int64
	var cpaHits atomic.Int64
	var savedKeyInjected atomic.Int64

	type seenReq struct {
		method string
		path   string
		query  string
		auth   string
	}
	var lastSeen atomic.Value

	cpaUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"}]}]}`))
			return
		}
		cpaHits.Add(1)
		auth := r.Header.Get("Authorization")
		if auth == "Bearer "+savedMgmtKey {
			savedKeyInjected.Add(1)
		}
		lastSeen.Store(seenReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			auth:   auth,
		})
		if strings.HasPrefix(r.URL.Path, "/v0/resource/plugins/") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Set-Cookie", "plugin_leak=1; Path=/")
			w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin")
			_, _ = w.Write([]byte(`<!doctype html><title>plugin</title>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(cpaUpstream.Close)

	cpaURL, err := url.Parse(cpaUpstream.URL)
	if err != nil {
		t.Fatalf("parse cpa url: %v", err)
	}
	rp := httputil.NewSingleHostReverseProxy(cpaURL)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = path.Clean("/" + strings.ReplaceAll(req.URL.Path, "\\", "/"))
		req.URL.RawPath = ""
	}
	normProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		normProxyHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+savedMgmtKey {
			savedKeyInjected.Add(1)
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(normProxy.Close)

	setup := &store.Setup{
		CPAUpstreamURL: normProxy.URL,
		ManagementKey:  savedMgmtKey,
		Queue:          "usage",
		PopSide:        "right",
	}
	handler, st := newCompatHandler(t, testutil.NewConfig(t), setup)
	if err := st.UpsertCodexInspectionDisableOwnership(context.Background(), store.CodexInspectionDisableOwnership{
		FileName:        "protected-v2-codex.json",
		Provider:        "codex",
		AuthIndex:       "auth-v2-protected",
		AccountID:       "acct-v2-protected",
		AccountSnapshot: "protected@v2.example.com",
	}); err != nil {
		t.Fatalf("seed ownership: %v", err)
	}

	authModes := []struct {
		name string
		key  string
	}{
		{"unauthenticated", ""},
		{"invalid_auth", "wrong-admin-key"},
		{"caller_cpa_client_auth", callerCPAKey},
		{"caller_cpa_mgmt_auth", savedMgmtKey},
		{"cpamp_admin_auth", testutil.AdminKey},
	}

	rejected := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files"},
		{http.MethodDelete, "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files?all=true"},
		{http.MethodPut, "/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v8/management/config/api-keys"},
		{http.MethodGet, "/v0/resource/plugins/demo/%252e%252e/index.html"},
		{http.MethodGet, "/v0/resource/plugins/demo;x=1/index.html"},
		{http.MethodGet, "/v0/management/codex-invite/%2e%2e/auth-files"},
		{http.MethodPut, "/v0/management/codex-invite/%2e%2e/%2e%2e/%2e%2e/v8/management/config/api-keys"},
		{http.MethodDelete, "/v0/management/%2e/auth-files?all=true"},
		{http.MethodDelete, "/v0/management/%61uth-files?all=true"},
		{http.MethodPut, "/v0/management/%61pi-keys"},
		{http.MethodPatch, "/v0/management/auth-files%2fstatus"},
		{http.MethodDelete, "/v0/management//auth-files?all=true"},
		{http.MethodDelete, "/v0/management/auth-files;x=1?all=true"},
		{http.MethodGet, "/v8/management/config/api-keys/%2e%2e/credentials"},
		{http.MethodGet, "/v8/management/config/api-keys/"},
		{http.MethodGet, "/v8/management/credentials/"},
		{http.MethodPost, "/v8/management/plugins/%77orkbuddy/quota"},
		{http.MethodGet, "/v1/%6dodels"},
	}

	for _, am := range authModes {
		for _, tc := range rejected {
			t.Run(am.name+"_"+tc.method+"_"+tc.target, func(t *testing.T) {
				rr := testutil.Request(t, handler, tc.method, tc.target, "", am.key)
				testutil.RequireStatus(t, rr, http.StatusNotFound)
				if loc := rr.Header().Get("Location"); loc != "" {
					t.Fatalf("unexpected redirect Location=%q", loc)
				}
				if normProxyHits.Load() != 0 || cpaHits.Load() != 0 || savedKeyInjected.Load() != 0 {
					t.Fatalf("side effects on rejected request: normProxy=%d cpa=%d keyInjected=%d",
						normProxyHits.Load(), cpaHits.Load(), savedKeyInjected.Load())
				}
			})
		}
	}

	items, err := st.ListCodexInspectionDisableOwnership(context.Background())
	if err != nil {
		t.Fatalf("list ownership: %v", err)
	}
	if len(items) != 1 || items[0].FileName != "protected-v2-codex.json" {
		t.Fatalf("ownership rows mutated during rejected requests: items=%#v", items)
	}

	// Positive compatibility + non-sandbox plugin resource response hardening verification.
	t.Run("compat_public_plugin_resource_preserves_non_sandbox_hardening", func(t *testing.T) {
		before := cpaHits.Load()
		pluginReq := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/codex-invite/app.js?v=2", nil)
		pluginReq.Header.Set("Sec-Fetch-Site", "same-origin")
		pluginReq.Header.Set("Sec-Fetch-Dest", "script")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, pluginReq)
		testutil.RequireStatus(t, rr, http.StatusOK)
		if cpaHits.Load() != before+1 {
			t.Fatalf("expected 1 upstream hit")
		}
		if got := rr.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("plugin resource leaked Set-Cookie: %q", got)
		}
		if csp := rr.Header().Get("Content-Security-Policy"); csp != "" {
			t.Fatalf("plugin resource retained CSP header: %q", csp)
		}
		if got := rr.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("plugin resource Referrer-Policy = %q, want no-referrer", got)
		}
		if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("plugin resource X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("plugin resource emitted ACAO = %q, want empty", got)
		}
	})

	for _, tc := range []struct {
		name     string
		method   string
		target   string
		key      string
		wantPath string
		wantQry  string
		wantAuth string
	}{
		{
			name:     "admin_management_download_encoded_query",
			method:   http.MethodGet,
			target:   "/v0/management/auth-files/download?name=acct%2B1%40example.com.json",
			key:      testutil.AdminKey,
			wantPath: "/v0/management/auth-files/download",
			wantQry:  "name=acct%2B1%40example.com.json",
			wantAuth: "Bearer " + savedMgmtKey,
		},
		{
			name:     "admin_plugin_management",
			method:   http.MethodPost,
			target:   "/v0/management/codex-invite/invite",
			key:      testutil.AdminKey,
			wantPath: "/v0/management/codex-invite/invite",
			wantAuth: "Bearer " + savedMgmtKey,
		},
		{
			name:     "caller_auth_plugin_management",
			method:   http.MethodPost,
			target:   "/v0/management/codex-invite/invite",
			key:      callerCPAKey,
			wantPath: "/v0/management/codex-invite/invite",
			wantAuth: "Bearer " + callerCPAKey,
		},
		{
			name:     "admin_v8_api_keys_family_put",
			method:   http.MethodPut,
			target:   "/v8/management/config/api-keys/openai-compatibility",
			key:      testutil.AdminKey,
			wantPath: "/v8/management/config/api-keys/openai-compatibility",
			wantAuth: "Bearer " + savedMgmtKey,
		},
		{
			name:     "admin_v8_credentials_get",
			method:   http.MethodGet,
			target:   "/v8/management/credentials",
			key:      testutil.AdminKey,
			wantPath: "/v8/management/credentials",
			wantAuth: "Bearer " + savedMgmtKey,
		},
		{
			name:     "admin_v8_plugin_quota_post",
			method:   http.MethodPost,
			target:   "/v8/management/plugins/workbuddy/quota",
			key:      testutil.AdminKey,
			wantPath: "/v8/management/plugins/workbuddy/quota",
			wantAuth: "Bearer " + savedMgmtKey,
		},
	} {
		t.Run("compat_"+tc.name, func(t *testing.T) {
			before := cpaHits.Load()
			rr := testutil.Request(t, handler, tc.method, tc.target, "", tc.key)
			testutil.RequireStatus(t, rr, http.StatusOK)
			if cpaHits.Load() != before+1 {
				t.Fatalf("expected 1 upstream hit")
			}
			got, _ := lastSeen.Load().(seenReq)
			if got.path != tc.wantPath || got.query != tc.wantQry || got.auth != tc.wantAuth {
				t.Fatalf("upstream received %#v, want path=%q query=%q auth=%q", got, tc.wantPath, tc.wantQry, tc.wantAuth)
			}
		})
	}
}

func TestV2ProxyCanonicalizationAgainstRealCPARuntime(t *testing.T) {
	cpaBin := strings.TrimSpace(os.Getenv("CPAMP_TEST_CPA_V8_BINARY"))
	if cpaBin == "" {
		t.Skip("CPAMP_TEST_CPA_V8_BINARY not set")
	}

	tmpDir := t.TempDir()
	authDir := filepath.Join(tmpDir, "auth")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		t.Fatalf("mkdir auth: %v", err)
	}
	seedAuthFile := filepath.Join(authDir, "seed.json")
	if err := os.WriteFile(seedAuthFile, []byte(`{"type":"codex","email":"seed@v2.example.test"}`), 0o600); err != nil {
		t.Fatalf("write seed auth file: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	cpaPort := ln.Addr().(*net.TCPAddr).Port
	cpaAddr := fmt.Sprintf("127.0.0.1:%d", cpaPort)
	_ = ln.Close()

	const cpaMgmtKey = "synth-real-cpa-mgmt-v2"
	const cpaClientKey = "sk-synth-real-cpa-client-v2"
	cfgBytes, err := json.Marshal(map[string]any{
		"host":     "127.0.0.1",
		"port":     cpaPort,
		"auth-dir": authDir,
		"remote-management": map[string]any{
			"secret-key":                cpaMgmtKey,
			"disable-control-panel":     true,
			"disable-auto-update-panel": true,
		},
		"api-keys": []string{cpaClientKey},
	})
	if err != nil {
		t.Fatalf("marshal cpa config: %v", err)
	}
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatalf("write cpa config: %v", err)
	}

	cmd := exec.Command(cpaBin, "-config", cfgPath)
	cmd.Dir = tmpDir
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatalf("start real CPA: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", cpaAddr, 200*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(80 * time.Millisecond)
	}

	var normHits atomic.Int64
	cpaURL, _ := url.Parse("http://" + cpaAddr)
	rp := httputil.NewSingleHostReverseProxy(cpaURL)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = path.Clean("/" + req.URL.Path)
		req.URL.RawPath = ""
	}
	normProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		normHits.Add(1)
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(normProxy.Close)

	setup := &store.Setup{
		CPAUpstreamURL: normProxy.URL,
		ManagementKey:  cpaMgmtKey,
		Queue:          "usage",
		PopSide:        "right",
	}
	handler, _ := newCompatHandler(t, testutil.NewConfig(t), setup)
	cpampSrv := httptest.NewServer(handler)
	t.Cleanup(cpampSrv.Close)
	cpampAddr := strings.TrimPrefix(cpampSrv.URL, "http://")

	sendRaw := func(method, rawTarget, bearer string) int {
		conn, err := net.DialTimeout("tcp", cpampAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial cpamp: %v", err)
		}
		defer conn.Close()
		var req strings.Builder
		fmt.Fprintf(&req, "%s %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n", method, rawTarget, cpampAddr)
		if bearer != "" {
			fmt.Fprintf(&req, "Authorization: Bearer %s\r\n", bearer)
		}
		req.WriteString("\r\n")
		if _, err := io.WriteString(conn, req.String()); err != nil {
			t.Fatalf("write raw request: %v", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("read raw response: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}

	for _, rawTarget := range []string{
		"/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files?all=true",
		"/v0/management/codex-invite/%2e%2e/auth-files?all=true",
		"/v0/management/%2e/auth-files?all=true",
		"/v0/management/%61uth-files?all=true",
		"/v0/management//auth-files?all=true",
		"/v0/management/auth-files;x=1?all=true",
	} {
		for _, key := range []string{"", "wrong", cpaClientKey, cpaMgmtKey, testutil.AdminKey} {
			if got := sendRaw(http.MethodDelete, rawTarget, key); got != http.StatusNotFound {
				t.Fatalf("DELETE %s key=%q status=%d, want 404", rawTarget, key, got)
			}
			if normHits.Load() != 0 {
				t.Fatalf("normalizing proxy + real CPA reached %d times on rejected request", normHits.Load())
			}
		}
	}

	if _, err := os.Stat(seedAuthFile); err != nil {
		t.Fatalf("seed auth file in real CPA was deleted or altered: %v", err)
	}

	if got := sendRaw(http.MethodGet, "/v0/management/auth-files", testutil.AdminKey); got != http.StatusOK {
		t.Fatalf("canonical GET /v0/management/auth-files against real CPA status=%d, want 200", got)
	}
	if got := sendRaw(http.MethodGet, "/v1/models", cpaClientKey); got != http.StatusOK {
		t.Fatalf("canonical GET /v1/models against real CPA status=%d, want 200", got)
	}
	if normHits.Load() != 2 {
		t.Fatalf("expected 2 hits on real CPA after 2 canonical requests, got %d", normHits.Load())
	}
}
