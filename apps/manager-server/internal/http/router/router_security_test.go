package router

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	managerconfigservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestRouterRefusesNonCanonicalProxyNamespaceWithoutRedirectOrLogInjection(t *testing.T) {
	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origWriter) })

	h := New(&app.Context{})

	targets := []string{
		"/v0/management/../status",
		"/v0/management//auth-files",
		"/v0/management/./auth-files",
		"/v0/management/%61uth-files",
		"/v0/management/codex-invite/%2e%2e/auth-files",
		"/v0/management/auth-files;param=1",
		"/v0/resource/plugins/demo/../../v0/management/auth-files",
		"/v0/resource/plugins/demo/%2e%2e/%2e%2e/%2e%2e/v0/management/auth-files",
		"/v0/resource/plugins/demo/%252e%252e/index.html",
		"/v0//resource/plugins/demo/index.html",
		"/v8/management/config/api-keys/",
		"/v8/management/config/api-keys/../../credentials",
		"/v8//management/config/api-keys",
		"/v1//models",
		"/v1/%6dodels",
		"/models/%2e%2e/v0/management/config",
		"/foo/../v0/management/auth-files",
		"/v0/management/config%0aFORGED_LOG_LINE",
		"/v0//management%3Ffoo=1",
		"/v0//management%23bar",
		"/v8//management%3Ffoo=1",
		"/v1//models%3Ffoo=1",
		"//%252525252525252525760/management/auth-files",
	}

	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("Authorization", "Bearer should-not-follow-redirect")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Fatalf("GET %s emitted redirect Location=%q", target, loc)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", target, cc)
			}
		})
	}

	if strings.Contains(logBuf.String(), "\nFORGED_LOG_LINE") {
		t.Fatalf("control character in request path forged a newline in request log: %q", logBuf.String())
	}
}

func TestRouterAbortsStalledHTTP11BodiesOnEarlyProxyRejections(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	mcSvc := managerconfigservice.New(cfg, st, nil)
	h := New(&app.Context{
		Config:               cfg,
		Store:                st,
		AdminAuthService:     adminauth.New(cfg, st),
		ManagerConfigService: mcSvc,
		ProxyService:         proxysvc.New(mcSvc, st),
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()

	assertPromptClose := func(name string, path string, rawRequest string, wantStatus int) {
		t.Helper()
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("%s: dial TCP: %v", name, err)
		}
		t.Cleanup(func() { _ = conn.Close() })

		started := time.Now()
		if _, err := conn.Write([]byte(rawRequest)); err != nil {
			t.Fatalf("%s: write raw request: %v", name, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		br := bufio.NewReader(conn)
		parseReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1"+path, nil)
		resp, err := http.ReadResponse(br, parseReq)
		if err != nil {
			t.Fatalf("%s: ReadResponse: %v", name, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var extra [1]byte
		n, closeErr := br.Read(extra[:])
		if elapsed := time.Since(started); elapsed >= 1500*time.Millisecond {
			t.Fatalf("%s: close took %v, want prompt close under 1500ms", name, elapsed)
		}
		if resp.StatusCode != wantStatus || !resp.Close {
			t.Fatalf("%s: got (%d, close=%v), want (%d, true)", name, resp.StatusCode, resp.Close, wantStatus)
		}
		if n != 0 || closeErr == nil || errors.Is(closeErr, os.ErrDeadlineExceeded) {
			t.Fatalf("%s: post-response TCP read = (%d, %v), want immediate socket close", name, n, closeErr)
		}
	}

	prefix := strings.Repeat("a", 512)
	assertPromptClose(
		"non-canonical proxy 404 with stalled 100KiB Content-Length",
		"/v0/management/usage;foo=1",
		fmt.Sprintf(
			"POST /v0/management/usage;foo=1 HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
			addr,
			100<<10,
			prefix,
		),
		http.StatusNotFound,
	)
	assertPromptClose(
		"non-canonical proxy 404 with stalled chunked body",
		"/v0/management/usage;foo=1",
		fmt.Sprintf(
			"POST /v0/management/usage;foo=1 HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
			addr,
			len(prefix),
			prefix,
		),
		http.StatusNotFound,
	)
	assertPromptClose(
		"canonical plugin proxy 428 setup-unconfigured with stalled 100KiB Content-Length",
		"/v0/management/codex-invite/invite",
		fmt.Sprintf(
			"POST /v0/management/codex-invite/invite HTTP/1.1\r\nHost: %s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n%s",
			addr,
			100<<10,
			prefix,
		),
		http.StatusPreconditionRequired,
	)
}

func TestRouterFencesTrailingSlashAuthFilesAndHandlesValidateTrailingSlashLocally(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	mcSvc := managerconfigservice.New(cfg, st, nil)
	h := New(&app.Context{
		Config:               cfg,
		Store:                st,
		AdminAuthService:     adminauth.New(cfg, st),
		ManagerConfigService: mcSvc,
		ProxyService:         proxysvc.New(mcSvc, st),
	})

	t.Run("unconfigured_cpa_connection_validate_trailing_slash_handled_locally", func(t *testing.T) {
		rrGet := testutil.Request(t, h, http.MethodGet, "/v0/management/cpa-connection/validate/", "", testutil.AdminKey)
		testutil.RequireStatus(t, rrGet, http.StatusMethodNotAllowed)

		rrUnauth := testutil.Request(t, h, http.MethodPost, "/v0/management/cpa-connection/validate/", "", "")
		testutil.RequireStatus(t, rrUnauth, http.StatusUnauthorized)

		rrUnconfigured := testutil.Request(t, h, http.MethodPost, "/v0/management/cpa-connection/validate/", "", testutil.AdminKey)
		testutil.RequireStatus(t, rrUnconfigured, http.StatusConflict)
	})

	cpaMock := testutil.NewCPAMock(t)
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: cpaMock.URL(),
		ManagementKey:  cpaMock.ManagementKey,
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	t.Run("fenced_trailing_slash_management_paths_return_404_no_store_without_upstream", func(t *testing.T) {
		fenced := []string{
			"/v0/management/api-keys/",
			"/v0/management/auth-files/",
			"/v0/management/auth-files/status/",
			"/v0/management/auth-files/fields/",
			"/v0/management/auth-files/download/",
			"/v0/management/auth-files/models/",
			"/v0/management/auth-files/refresh/",
		}
		for _, target := range fenced {
			rr := testutil.Request(t, h, http.MethodGet, target, "", testutil.AdminKey)
			if rr.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404 (body=%q)", target, rr.Code, rr.Body.String())
			}
			if loc := rr.Header().Get("Location"); loc != "" {
				t.Fatalf("GET %s emitted Location=%q", target, loc)
			}
			if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", target, cc)
			}
		}
		if reqs := cpaMock.Requests(); len(reqs) != 0 {
			t.Fatalf("upstream received %d requests on fenced trailing-slash paths: %#v", len(reqs), reqs)
		}
	})

	t.Run("configured_cpa_connection_validate_trailing_slash_handled_locally", func(t *testing.T) {
		rr := testutil.Request(t, h, http.MethodPost, "/v0/management/cpa-connection/validate/", "", testutil.AdminKey)
		testutil.RequireStatus(t, rr, http.StatusOK)
		for _, observed := range cpaMock.Requests() {
			if strings.HasPrefix(observed.Path, "/v0/management/cpa-connection") {
				t.Fatalf("cpa-connection validate request unexpectedly proxied upstream: %#v", observed)
			}
		}
	})

	t.Run("allowed_trailing_slash_proxy_paths_remain_reachable", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"path":"` + r.URL.Path + `"}`))
		}))
		t.Cleanup(upstream.Close)
		if err := st.SaveSetup(context.Background(), store.Setup{
			CPAUpstreamURL: upstream.URL,
			ManagementKey:  "synth-mgmt-key",
		}); err != nil {
			t.Fatalf("save setup: %v", err)
		}

		rrAPICall := testutil.Request(t, h, http.MethodPost, "/v0/management/api-call/", `{}`, testutil.AdminKey)
		testutil.RequireStatus(t, rrAPICall, http.StatusOK)

		rrModels := testutil.Request(t, h, http.MethodGet, "/v1/models/", "", "sk-caller")
		testutil.RequireStatus(t, rrModels, http.StatusOK)
	})
}
