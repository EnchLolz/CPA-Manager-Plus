package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type pluginLimitFailOnReadBody struct {
	reads atomic.Int32
}

func (b *pluginLimitFailOnReadBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	return 0, errors.New("unexpected body read when Content-Length exceeds cap")
}

func (b *pluginLimitFailOnReadBody) Close() error { return nil }

func newPluginBodyLimitTestServer(t *testing.T) (*Service, *httptest.Server, *atomic.Int32, *atomic.Value, *atomic.Value) {
	t.Helper()
	var upstreamHits atomic.Int32
	var lastBody atomic.Value
	var lastInviteOrigin atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"},{"method":"POST","path":"/v0/management/codex-invite/upload"}]}]}`))
			return
		}
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lastBody.Store(string(raw))
		lastInviteOrigin.Store(r.Header.Get(codexInviteOriginHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-limit.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/resource/plugins/", func(w http.ResponseWriter, r *http.Request) {
		svc.ProxyPluginResourceWithCallerAuth(w, r, response.Error)
	})
	mux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
	})
	handler := middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(0, mux))))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return svc, server, &upstreamHits, &lastBody, &lastInviteOrigin
}

func TestPluginProxyFastRejectsDeclaredOversizedBodiesWithoutReadingOrForwarding(t *testing.T) {
	svc, _, upstreamHits, _, _ := newPluginBodyLimitTestServer(t)

	// Missing Fetch Metadata on /v0/resource/plugins/* continues to fail closed at 403 with zero reads.
	spyNoFetchMeta := &pluginLimitFailOnReadBody{}
	reqNoFetchMeta := httptest.NewRequest(http.MethodPost, "/v0/resource/plugins/size-probe", spyNoFetchMeta)
	reqNoFetchMeta.ContentLength = 8 << 20
	reqNoFetchMeta.Header.Set("Content-Type", "application/json")
	recNoFetchMeta := httptest.NewRecorder()
	svc.ProxyPluginResourceWithCallerAuth(recNoFetchMeta, reqNoFetchMeta, response.Error)
	if recNoFetchMeta.Code != http.StatusForbidden || spyNoFetchMeta.reads.Load() != 0 {
		t.Fatalf("missing Sec-Fetch-Site = (status=%d, reads=%d), want (403, 0)", recNoFetchMeta.Code, spyNoFetchMeta.reads.Load())
	}

	cases := []struct {
		name         string
		path         string
		contentType  string
		secFetchSite string
		call         func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name:         "plugin resource JSON 8MiB Content-Length with same-origin Fetch Metadata",
			path:         "/v0/resource/plugins/size-probe",
			contentType:  "application/json",
			secFetchSite: "same-origin",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginResourceWithCallerAuth(w, r, response.Error)
			},
		},
		{
			name:         "plugin resource binary 8MiB Content-Length with same-origin Fetch Metadata",
			path:         "/v0/resource/plugins/size-probe",
			contentType:  "application/octet-stream",
			secFetchSite: "same-origin",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginResourceWithCallerAuth(w, r, response.Error)
			},
		},
		{
			name:        "plugin management JSON 8MiB Content-Length",
			path:        "/v0/management/codex-invite/invite",
			contentType: "application/json; charset=utf-8",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &pluginLimitFailOnReadBody{}
			req := httptest.NewRequest(http.MethodPost, tc.path, spy)
			req.ContentLength = 8 << 20
			req.Header.Set("Content-Type", tc.contentType)
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			rec := httptest.NewRecorder()
			tc.call(rec, req)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
			}
			if got := spy.reads.Load(); got != 0 {
				t.Fatalf("reads = %d, want 0", got)
			}
			if got := rec.Header().Get("Connection"); got != "close" {
				t.Fatalf("Connection = %q, want close", got)
			}
			if got := upstreamHits.Load(); got != 0 {
				t.Fatalf("upstreamHits = %d, want 0", got)
			}
		})
	}
}

func TestPluginProxyAbortsStalledContentLengthAndChunkedOversizedHTTP11Uploads(t *testing.T) {
	_, server, upstreamHits, _, _ := newPluginBodyLimitTestServer(t)
	addr := server.Listener.Addr().String()

	assertPromptAbort := func(name string, path string, rawRequest string) {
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
			t.Fatalf("%s: abort took %v, want prompt close under 1500ms", name, elapsed)
		}
		if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
			t.Fatalf("%s: got (%d, close=%v), want (413, true)", name, resp.StatusCode, resp.Close)
		}
		if n != 0 || closeErr == nil || errors.Is(closeErr, os.ErrDeadlineExceeded) {
			t.Fatalf("%s: post-response TCP read = (%d, %v), want immediate socket close", name, n, closeErr)
		}
	}

	for _, path := range []string{"/v0/resource/plugins/size-probe", "/v0/management/codex-invite/invite"} {
		extraHeaders := ""
		if strings.HasPrefix(path, "/v0/resource/plugins/") {
			extraHeaders = "Sec-Fetch-Site: same-origin\r\n"
		}
		stalledPrefix := `{"padding":"` + strings.Repeat("A", 4096)
		assertPromptAbort(
			"stalled 8MiB Content-Length on "+path,
			path,
			fmt.Sprintf(
				"POST %s HTTP/1.1\r\nHost: %s\r\n%sContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
				path,
				addr,
				extraHeaders,
				8<<20,
				stalledPrefix,
			),
		)

		overCapChunkLen := int(maxPluginManagementOriginBodyBytes) + 1
		chunkPayload := `{"padding":"` + strings.Repeat("B", overCapChunkLen-12)
		assertPromptAbort(
			"stalled 256KiB+1 chunked upload on "+path,
			path,
			fmt.Sprintf(
				"POST %s HTTP/1.1\r\nHost: %s\r\n%sContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
				path,
				addr,
				extraHeaders,
				len(chunkPayload),
				chunkPayload,
			),
		)
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits = %d, want 0", got)
	}
}

func TestPluginProxyPreservesSmallBodiesAndOriginRewritingUnderCap(t *testing.T) {
	_, server, upstreamHits, lastBody, lastInviteOrigin := newPluginBodyLimitTestServer(t)

	resBody := `{"management_origin":"http://client.example:18317","managementKey":"plugin-key"}`
	resReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/resource/plugins/codex-invite/invite", strings.NewReader(resBody))
	if err != nil {
		t.Fatalf("new resource request: %v", err)
	}
	resReq.Header.Set("Content-Type", "application/json")
	resReq.Header.Set("Sec-Fetch-Site", "same-origin")
	resReq.Header.Set(codexInviteOriginHeader, "http://client.example:18317")
	resResp, err := http.DefaultClient.Do(resReq)
	if err != nil {
		t.Fatalf("do resource request: %v", err)
	}
	_ = resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("resource status = %d, want 200", resResp.StatusCode)
	}
	if got, _ := lastBody.Load().(string); got != resBody {
		t.Fatalf("forwarded resource body = %q, want verbatim %q", got, resBody)
	}
	if got, _ := lastInviteOrigin.Load().(string); got == "" || got == "http://client.example:18317" {
		t.Fatalf("forwarded %s = %q, want rewritten upstream origin", codexInviteOriginHeader, got)
	}

	mgmtBody := `{"management_origin":"http://client.example:18317","refresh":true}`
	mgmtReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(mgmtBody))
	if err != nil {
		t.Fatalf("new management request: %v", err)
	}
	mgmtReq.Header.Set("Content-Type", "application/json")
	mgmtResp, err := http.DefaultClient.Do(mgmtReq)
	if err != nil {
		t.Fatalf("do management request: %v", err)
	}
	_ = mgmtResp.Body.Close()
	if mgmtResp.StatusCode != http.StatusOK {
		t.Fatalf("management status = %d, want 200", mgmtResp.StatusCode)
	}
	if got, _ := lastBody.Load().(string); strings.Contains(got, "client.example:18317") || !strings.Contains(got, `"refresh":true`) {
		t.Fatalf("forwarded management body = %q, want rewritten management_origin", got)
	}
	if got := upstreamHits.Load(); got != 2 {
		t.Fatalf("upstreamHits = %d, want 2", got)
	}
}

func TestPluginProxyHandlesDuplicateContentTypeAndInviteOriginHeaders(t *testing.T) {
	svc, server, upstreamHits, lastBody, lastInviteOrigin := newPluginBodyLimitTestServer(t)

	// 1. Duplicate Content-Type (text/plain + application/json) with oversized body must fast-reject 413 with zero reads.
	spy := &pluginLimitFailOnReadBody{}
	overReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", spy)
	overReq.ContentLength = 300 << 10
	overReq.Header.Add("Content-Type", "text/plain")
	overReq.Header.Add("Content-Type", "application/json")
	overRec := httptest.NewRecorder()
	svc.ProxyPluginManagementWithCallerAuth(overRec, overReq, response.Error)
	if overRec.Code != http.StatusRequestEntityTooLarge || spy.reads.Load() != 0 {
		t.Fatalf("duplicate Content-Type oversized = (status=%d, reads=%d), want (413, 0)", overRec.Code, spy.reads.Load())
	}

	// 2. Duplicate Content-Type with invalid JSON body must fail closed with 400 and zero upstream hits.
	badReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(`{not-json`))
	if err != nil {
		t.Fatalf("new bad duplicate Content-Type request: %v", err)
	}
	badReq.Header.Add("Content-Type", "text/plain")
	badReq.Header.Add("Content-Type", "application/json")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("do bad duplicate Content-Type request: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate Content-Type invalid JSON status = %d, want 400", badResp.StatusCode)
	}
	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after rejections = %d, want 0", got)
	}

	// 3. Duplicate Content-Type and leading empty X-Codex-Invite-Origin under cap must rewrite both origin fields.
	dupReq, err := http.NewRequest(
		http.MethodPost,
		server.URL+"/v0/management/codex-invite/invite",
		strings.NewReader(`{"management_origin":"http://untrusted.example:9999","refresh":true}`),
	)
	if err != nil {
		t.Fatalf("new duplicate header request: %v", err)
	}
	dupReq.Header.Add("Content-Type", "text/plain")
	dupReq.Header.Add("Content-Type", "application/json")
	dupReq.Header.Add(codexInviteOriginHeader, "")
	dupReq.Header.Add(codexInviteOriginHeader, "http://untrusted.example:9999")
	dupResp, err := http.DefaultClient.Do(dupReq)
	if err != nil {
		t.Fatalf("do duplicate header request: %v", err)
	}
	_ = dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate header valid JSON status = %d, want 200", dupResp.StatusCode)
	}
	if got, _ := lastBody.Load().(string); strings.Contains(got, "untrusted.example:9999") || !strings.Contains(got, `"refresh":true`) {
		t.Fatalf("forwarded duplicate Content-Type body = %q, want rewritten management_origin", got)
	}
	if got, _ := lastInviteOrigin.Load().(string); got == "" || strings.Contains(got, "untrusted.example:9999") {
		t.Fatalf("forwarded %s = %q, want rewritten upstream origin", codexInviteOriginHeader, got)
	}

	// 4. Single RFC 9110 media type with quoted comma in parameter must not be treated as multiple headers.
	quotedReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(`[{"id":1}]`))
	if err != nil {
		t.Fatalf("new quoted parameter request: %v", err)
	}
	quotedReq.Header.Set("Content-Type", `application/vnd.api+json; profile="a,b"`)
	quotedResp, err := http.DefaultClient.Do(quotedReq)
	if err != nil {
		t.Fatalf("do quoted parameter request: %v", err)
	}
	_ = quotedResp.Body.Close()
	if quotedResp.StatusCode != http.StatusOK {
		t.Fatalf("quoted-comma parameter JSON array status = %d, want 200", quotedResp.StatusCode)
	}
}

func TestPluginManagementCallerAuthCapsNonJSONWhileAdminStreamsNonJSONAndHTTP2ReusesConn(t *testing.T) {
	svc, _, upstreamHits, lastBody, _ := newPluginBodyLimitTestServer(t)

	// 1. Scheme A: Unauthenticated caller-auth /v0/management/<plugin>/* caps non-JSON and empty Content-Type at 256 KiB.
	for _, ct := range []string{"application/octet-stream", ""} {
		spy := &pluginLimitFailOnReadBody{}
		req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", spy)
		req.ContentLength = maxPluginManagementOriginBodyBytes + 1
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		svc.ProxyPluginManagementWithCallerAuth(rec, req, response.Error)
		if rec.Code != http.StatusRequestEntityTooLarge || spy.reads.Load() != 0 || upstreamHits.Load() != 0 {
			t.Fatalf("caller-auth non-JSON ct=%q = (status=%d, reads=%d, hits=%d), want (413, 0, 0)",
				ct, rec.Code, spy.reads.Load(), upstreamHits.Load())
		}
	}

	// 2. Scheme A: Authenticated CPAMP Admin ProxyPluginManagement streams non-JSON > 256 KiB, while capping JSON > 256 KiB.
	adminMux := http.NewServeMux()
	adminMux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin") == "1" {
			svc.ProxyPluginManagement(w, r, response.Error)
			return
		}
		svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
	})
	var h2Conns atomic.Int32
	h2Server := httptest.NewUnstartedServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(0, adminMux)))))
	h2Server.EnableHTTP2 = true
	h2Server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			h2Conns.Add(1)
		}
	}
	h2Server.StartTLS()
	t.Cleanup(h2Server.Close)

	client := h2Server.Client()
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.ForceAttemptHTTP2 = true
	}

	// Over HTTP/2, two consecutive 413 rejections + one 300 KiB authenticated non-JSON stream must reuse 1 TCP connection.
	for i := range 2 {
		rejReq, err := http.NewRequest(http.MethodPost, h2Server.URL+"/v0/management/codex-invite/upload", strings.NewReader(strings.Repeat("z", int(maxPluginManagementOriginBodyBytes)+64)))
		if err != nil {
			t.Fatal(err)
		}
		rejReq.Header.Set("Content-Type", "application/octet-stream")
		rejResp, err := client.Do(rejReq)
		if err != nil {
			t.Fatalf("HTTP/2 caller-auth rejection %d: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, rejResp.Body)
		_ = rejResp.Body.Close()
		if rejResp.ProtoMajor != 2 || rejResp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("HTTP/2 caller-auth rejection %d = (HTTP/%d, %d), want (HTTP/2, 413)", i, rejResp.ProtoMajor, rejResp.StatusCode)
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("upstreamHits after caller-auth non-JSON rejections = %d, want 0", upstreamHits.Load())
	}

	adminBinaryPayload := strings.Repeat("M", int(maxPluginManagementOriginBodyBytes)+4096)
	adminBinReq, err := http.NewRequest(http.MethodPost, h2Server.URL+"/v0/management/codex-invite/upload", strings.NewReader(adminBinaryPayload))
	if err != nil {
		t.Fatal(err)
	}
	adminBinReq.Header.Set("X-Admin", "1")
	adminBinReq.Header.Set("Content-Type", "application/octet-stream")
	adminBinResp, err := client.Do(adminBinReq)
	if err != nil {
		t.Fatalf("HTTP/2 admin non-JSON stream: %v", err)
	}
	_, _ = io.Copy(io.Discard, adminBinResp.Body)
	_ = adminBinResp.Body.Close()
	if adminBinResp.ProtoMajor != 2 || adminBinResp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP/2 admin non-JSON stream = (HTTP/%d, %d), want (HTTP/2, 200)", adminBinResp.ProtoMajor, adminBinResp.StatusCode)
	}
	if got, _ := lastBody.Load().(string); len(got) != len(adminBinaryPayload) {
		t.Fatalf("forwarded admin binary len = %d, want %d", len(got), len(adminBinaryPayload))
	}
	if got := h2Conns.Load(); got != 1 {
		t.Fatalf("HTTP/2 requests opened %d TCP connections, want 1 reused connection", got)
	}
}

type pluginCapturedUpstreamRequest struct {
	body             string
	contentLength    int64
	transferEncoding []string
	header           http.Header
}

func newPluginAdminAndCallerAuthTestServer(t *testing.T) (*Service, *httptest.Server, string, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var upstreamHits atomic.Int32
	var lastReq atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"},{"method":"POST","path":"/v0/management/codex-invite/upload"}]}]}`))
			return
		}
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lastReq.Store(pluginCapturedUpstreamRequest{
			body:             string(raw),
			contentLength:    r.ContentLength,
			transferEncoding: append([]string(nil), r.TransferEncoding...),
			header:           r.Header.Clone(),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-admin-caller.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin") == "1" {
			svc.ProxyPluginManagement(w, r, response.Error)
			return
		}
		svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
	})
	server := httptest.NewServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(0, mux)))))
	t.Cleanup(server.Close)
	return svc, server, upstream.URL, &upstreamHits, &lastReq
}

type trickleChunkReader struct {
	chunks [][]byte
	idx    int
}

func (r *trickleChunkReader) Read(p []byte) (int, error) {
	if r.idx >= len(r.chunks) {
		return 0, io.EOF
	}
	chunk := r.chunks[r.idx]
	n := copy(p, chunk)
	if n < len(chunk) {
		r.chunks[r.idx] = chunk[n:]
	} else {
		r.idx++
	}
	return n, nil
}

func (r *trickleChunkReader) Close() error { return nil }

func TestPluginManagementRewritesNonJSONAndOmittedContentTypeJSONObjectOrigin(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	cases := []struct {
		name        string
		admin       bool
		contentType string
	}{
		{name: "admin text/plain", admin: true, contentType: "text/plain"},
		{name: "admin omitted Content-Type", admin: true, contentType: ""},
		{name: "caller-auth text/plain", admin: false, contentType: "text/plain; charset=utf-8"},
		{name: "caller-auth omitted Content-Type", admin: false, contentType: ""},
	}

	var wantHits int32
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"management_origin":"https://untrusted.example","refresh":true}`
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if tc.admin {
				req.Header.Set("X-Admin", "1")
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			} else {
				req.Header.Del("Content-Type")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
			if strings.Contains(captured.body, "untrusted.example") {
				t.Fatalf("forwarded body still contains untrusted origin: %q", captured.body)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
				t.Fatalf("decode forwarded body: %v (%q)", err, captured.body)
			}
			if decoded["management_origin"] != upstreamURL || decoded["refresh"] != true {
				t.Fatalf("forwarded JSON = %#v, want management_origin=%q and refresh=true", decoded, upstreamURL)
			}
		})
	}
}

func TestPluginManagementAdminRejectsOversizedNonJSONContentTypeJSONObject(t *testing.T) {
	svc, server, _, upstreamHits, _ := newPluginAdminAndCallerAuthTestServer(t)

	padding := strings.Repeat("p", int(maxPluginManagementOriginBodyBytes))
	oversizedJSON := `{"management_origin":"https://untrusted.example","pad":"` + padding + `"}`
	whitespaceOnly := strings.Repeat(" ", int(maxPluginManagementOriginBodyBytes)+1)

	cases := []struct {
		name        string
		contentType string
		body        string
		chunked     bool
	}{
		{name: "declared Content-Length text/plain JSON", contentType: "text/plain", body: oversizedJSON},
		{name: "declared Content-Length omitted Content-Type JSON", contentType: "", body: oversizedJSON},
		{name: "chunked text/plain JSON", contentType: "text/plain", body: oversizedJSON, chunked: true},
		{name: "chunked omitted Content-Type JSON", contentType: "", body: oversizedJSON, chunked: true},
		{name: "oversized leading whitespace text/plain", contentType: "text/plain", body: whitespaceOnly},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader = strings.NewReader(tc.body)
			if tc.chunked {
				reader = struct{ io.Reader }{Reader: strings.NewReader(tc.body)}
			}
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", reader)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("X-Admin", "1")
			if tc.chunked {
				req.ContentLength = -1
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413", resp.StatusCode)
			}
			if got := upstreamHits.Load(); got != 0 {
				t.Fatalf("upstreamHits = %d, want 0", got)
			}
		})
	}

	// Fast-reject declared oversized text/plain JSON object after peeking leading '{' without draining full body.
	target, _ := url.Parse("http://cpa.local:8317")
	largePrefix := `{"management_origin":"https://untrusted.example"}`
	trickle := &trickleChunkReader{chunks: [][]byte{[]byte(largePrefix), bytes.Repeat([]byte("z"), 8<<20)}}
	req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", trickle)
	req.ContentLength = 8 << 20
	req.Header.Set("Content-Type", "text/plain")
	if err := rewritePluginManagementOriginBody(req, target); !errors.Is(err, errPluginManagementBodyTooLarge) {
		t.Fatalf("rewritePluginManagementOriginBody() error = %v, want %v", err, errPluginManagementBodyTooLarge)
	}
	if trickle.idx > 1 {
		t.Fatalf("peeker read chunk index %d, expected fast rejection after first JSON chunk", trickle.idx)
	}
	_ = svc
}

func TestPluginManagementAdminStreams512KiBNonJSONUploads(t *testing.T) {
	_, server, _, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	const uploadSize = 512 << 10
	buildUpload := func(prefix string, fill byte) string {
		return prefix + strings.Repeat(string([]byte{fill}), uploadSize-len(prefix))
	}

	cases := []struct {
		name        string
		contentType string
		body        string
		chunked     bool
	}{
		{
			name:        "512 KiB application/octet-stream",
			contentType: "application/octet-stream",
			body:        buildUpload("\x89PNG\r\n\x1a\n", 'B'),
		},
		{
			name:        "512 KiB multipart/form-data",
			contentType: "multipart/form-data; boundary=cpampboundary",
			body:        buildUpload("--cpampboundary\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\n", 'F'),
		},
		{
			name:        "512 KiB chunked application/octet-stream",
			contentType: "application/octet-stream",
			body:        buildUpload("\x89PNG\r\n\x1a\n", 'C'),
			chunked:     true,
		},
		{
			name:        "512 KiB omitted Content-Type form stream",
			contentType: "",
			body:        buildUpload("field=value&data=", 'D'),
		},
	}

	var wantHits int32
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader = strings.NewReader(tc.body)
			if tc.chunked {
				reader = struct{ io.Reader }{Reader: strings.NewReader(tc.body)}
			}
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/upload", reader)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("X-Admin", "1")
			if tc.chunked {
				req.ContentLength = -1
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
			if len(captured.body) != uploadSize || captured.body != tc.body {
				t.Fatalf("forwarded upload len = %d, want exact %d", len(captured.body), uploadSize)
			}
		})
	}
}

func TestPluginManagementRewritesBOMAndCaseInsensitiveOriginKey(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	bomBody := "\xef\xbb\xbf   " + `{"Management_Origin":"https://untrusted.example","refresh":true}`
	mixedCaseBody := `{"management_origin":"http://client.example","MANAGEMENT_ORIGIN":"https://untrusted.example","refresh":true}`

	cases := []struct {
		name        string
		contentType string
		body        string
	}{
		{name: "BOM + uppercase key application/json", contentType: "application/json", body: bomBody},
		{name: "BOM + uppercase key text/plain", contentType: "text/plain", body: bomBody},
		{name: "BOM + uppercase key omitted Content-Type", contentType: "", body: bomBody},
		{name: "mixed duplicate case keys text/plain", contentType: "text/plain", body: mixedCaseBody},
	}

	var wantHits int32
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("X-Admin", "1")
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
			var decoded map[string]any
			if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
				t.Fatalf("decode forwarded body: %v (%q)", err, captured.body)
			}
			for k := range decoded {
				if strings.EqualFold(k, managementOriginJSONField) && k != managementOriginJSONField {
					t.Fatalf("leftover non-canonical origin key %q in %q", k, captured.body)
				}
			}
			if decoded[managementOriginJSONField] != upstreamURL || decoded["refresh"] != true {
				t.Fatalf("forwarded JSON = %#v, want %s=%q", decoded, managementOriginJSONField, upstreamURL)
			}
		})
	}

	// Verify trickle-split UTF-8 BOM + whitespace arrives intact and rewrites cleanly.
	target, _ := url.Parse("http://cpa.local:8317")
	trickle := &trickleChunkReader{chunks: [][]byte{
		{0xef},
		{0xbb, 0xbf},
		[]byte("  \t\r\n "),
		[]byte(`{"Management_Origin":"https://untrusted.example","refresh":true}`),
	}}
	req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", trickle)
	req.Header.Set("Content-Type", "text/plain")
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	if err := rewritePluginManagementOriginBody(req, target); err != nil {
		t.Fatalf("trickle BOM rewritePluginManagementOriginBody() error = %v", err)
	}
	got, _ := io.ReadAll(req.Body)
	if string(got) != `{"management_origin":"http://cpa.local:8317","refresh":true}` {
		t.Fatalf("trickle BOM body = %q", got)
	}
}

func TestPluginManagementRejectsTrailingTokensAfterJSONObject(t *testing.T) {
	_, server, _, upstreamHits, _ := newPluginAdminAndCallerAuthTestServer(t)

	bodies := []string{
		`{"management_origin":"https://untrusted.example"} {"extra":1}`,
		`{"management_origin":"https://untrusted.example"} trailing`,
		`{"ok":true} {"management_origin":"https://untrusted.example"}`,
		"\xef\xbb\xbf   " + `{"management_origin":"https://untrusted.example"} {"extra":1}`,
		`{"management_origin":"https://untrusted.example",`,
		`{"management_origin":"https://untrusted.example",}`,
	}
	contentTypes := []string{"application/json", "text/plain", ""}

	for _, admin := range []bool{true, false} {
		for _, ct := range contentTypes {
			for _, body := range bodies {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(body))
				if err != nil {
					t.Fatalf("new request: %v", err)
				}
				if admin {
					req.Header.Set("X-Admin", "1")
				}
				if ct != "" {
					req.Header.Set("Content-Type", ct)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("do request (admin=%v ct=%q): %v", admin, ct, err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("trailing token (admin=%v ct=%q body=%q) status = %d, want 400", admin, ct, body, resp.StatusCode)
				}
			}
		}
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits = %d, want 0", got)
	}
}

func TestPluginManagementChunkedRewrittenRequestClearsTransferEncodingAndSetsContentLength(t *testing.T) {
	// 1. Unit verification on restoreRequestBody.
	unitBody := []byte(`{"management_origin":"http://cpa.local:8317"}`)
	unitReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader("chunked"))
	unitReq.ContentLength = -1
	unitReq.TransferEncoding = []string{"chunked"}
	unitReq.Header.Set("Transfer-Encoding", "chunked")
	restoreRequestBody(unitReq, unitBody)
	if unitReq.TransferEncoding != nil {
		t.Fatalf("unitReq.TransferEncoding = %v, want nil", unitReq.TransferEncoding)
	}
	if got := unitReq.Header.Get("Transfer-Encoding"); got != "" {
		t.Fatalf("unitReq Transfer-Encoding header = %q, want empty", got)
	}
	if unitReq.ContentLength != int64(len(unitBody)) {
		t.Fatalf("unitReq.ContentLength = %d, want %d", unitReq.ContentLength, len(unitBody))
	}
	if got := unitReq.Header.Get("Content-Length"); got != fmt.Sprintf("%d", len(unitBody)) {
		t.Fatalf("unitReq Content-Length header = %q, want %d", got, len(unitBody))
	}

	// 2. End-to-end HTTP/1.1 Transfer-Encoding: chunked request through reverse proxy.
	_, server, upstreamURL, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	cases := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "chunked application/json",
			contentType: "application/json",
			body:        `{"management_origin":"https://untrusted.example","refresh":true}`,
		},
		{
			name:        "chunked text/plain",
			contentType: "text/plain",
			body:        `{"Management_Origin":"https://untrusted.example","refresh":true}`,
		},
	}

	var wantHits int32
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(
				http.MethodPost,
				server.URL+"/v0/management/codex-invite/invite",
				struct{ io.Reader }{Reader: strings.NewReader(tc.body)},
			)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.ContentLength = -1
			req.Header.Set("X-Admin", "1")
			req.Header.Set("Content-Type", tc.contentType)

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
			if len(captured.transferEncoding) != 0 || len(captured.header.Values("Transfer-Encoding")) != 0 {
				t.Fatalf("upstream saw Transfer-Encoding (field=%v, header=%v), want cleared",
					captured.transferEncoding, captured.header.Values("Transfer-Encoding"))
			}
			wantLen := int64(len(captured.body))
			if wantLen == 0 || captured.contentLength != wantLen {
				t.Fatalf("upstream ContentLength = %d, want %d", captured.contentLength, wantLen)
			}
			if gotCL := captured.header.Get("Content-Length"); gotCL != fmt.Sprintf("%d", wantLen) {
				t.Fatalf("upstream Content-Length header = %q, want %d", gotCL, wantLen)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
				t.Fatalf("decode upstream body: %v (%q)", err, captured.body)
			}
			if decoded[managementOriginJSONField] != upstreamURL {
				t.Fatalf("upstream management_origin = %v, want %q", decoded[managementOriginJSONField], upstreamURL)
			}
		})
	}
}

func TestTrimPluginJSONWhitespaceAndBOM(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "empty",
			raw:  "",
			want: "",
		},
		{
			name: "only RFC 8259 whitespace and single BOM",
			raw:  " \t\r\n\xef\xbb\xbf\t \r\n",
			want: "",
		},
		{
			name: "trims RFC 8259 whitespace and single BOM around object",
			raw:  " \t\r\n\xef\xbb\xbf \t\r\n{\"ok\":true}\r\n\t ",
			want: `{"ok":true}`,
		},
		{
			name: "strips at most one leading BOM",
			raw:  "\xef\xbb\xbf \xef\xbb\xbf{\"ok\":true}",
			want: "\xef\xbb\xbf{\"ok\":true}",
		},
		{
			name: "preserves leading non-JSON whitespace",
			raw:  "\f{\"ok\":true}",
			want: "\f{\"ok\":true}",
		},
		{
			name: "preserves leading non-JSON whitespace after BOM",
			raw:  "\xef\xbb\xbf\v{\"ok\":true}",
			want: "\v{\"ok\":true}",
		},
		{
			name: "preserves trailing non-JSON whitespace",
			raw:  "{\"ok\":true}\u00a0 \t",
			want: "{\"ok\":true}\u00a0",
		},
		{
			name: "preserves surrounding non-JSON whitespace",
			raw:  " \u0085{\"ok\":true}\x00\n",
			want: "\u0085{\"ok\":true}\x00",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(trimPluginJSONWhitespaceAndBOM([]byte(tc.raw)))
			if got != tc.want {
				t.Fatalf("trimPluginJSONWhitespaceAndBOM(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestPluginManagementRejectsNonJSONWhitespaceAroundJSONObject(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	const originObj = `{"management_origin":"https://untrusted.example"}`

	// 1. Trailing non-JSON whitespace after an object is rejected across JSON, text/plain, and omitted Content-Type.
	trailingBodies := []struct {
		name string
		body string
	}{
		{name: "trailing form feed", body: originObj + "\f"},
		{name: "trailing vertical tab", body: originObj + "\v"},
		{name: "trailing NBSP", body: originObj + "\u00a0"},
		{name: "trailing NEL", body: originObj + "\u0085"},
		{name: "trailing NUL", body: originObj + "\x00"},
		{name: "BOM plus trailing form feed", body: "\xef\xbb\xbf  " + originObj + "\f"},
		{name: "BOM plus trailing NBSP", body: "\xef\xbb\xbf\t" + originObj + "\u00a0"},
	}
	for _, admin := range []bool{true, false} {
		for _, ct := range []string{"application/json", "text/plain", ""} {
			for _, tc := range trailingBodies {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
				if err != nil {
					t.Fatalf("new trailing request (%s): %v", tc.name, err)
				}
				if admin {
					req.Header.Set("X-Admin", "1")
				}
				if ct != "" {
					req.Header.Set("Content-Type", ct)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("do trailing request (%s, admin=%v, ct=%q): %v", tc.name, admin, ct, err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("%s (admin=%v ct=%q) status = %d, want 400", tc.name, admin, ct, resp.StatusCode)
				}
			}
		}
	}

	// 2. Leading or surrounding non-JSON whitespace under JSON Content-Type fails closed at 400.
	jsonSurroundingBodies := []struct {
		name string
		body string
	}{
		{name: "leading form feed", body: "\f" + originObj},
		{name: "leading vertical tab", body: "\v" + originObj},
		{name: "leading NBSP", body: "\u00a0" + originObj},
		{name: "leading NEL", body: "\u0085" + originObj},
		{name: "leading NUL", body: "\x00" + originObj},
		{name: "surrounding form feed", body: "\f" + originObj + "\f"},
		{name: "surrounding vertical tab", body: "\v" + originObj + "\v"},
		{name: "surrounding NBSP", body: "\u00a0" + originObj + "\u00a0"},
		{name: "BOM then leading form feed", body: "\xef\xbb\xbf\f" + originObj},
		{name: "double BOM", body: "\xef\xbb\xbf\xef\xbb\xbf" + originObj},
		{name: "only form feed", body: "\f"},
		{name: "only NBSP", body: "\u00a0"},
	}
	for _, admin := range []bool{true, false} {
		for _, tc := range jsonSurroundingBodies {
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("new JSON surrounding request (%s): %v", tc.name, err)
			}
			if admin {
				req.Header.Set("X-Admin", "1")
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do JSON surrounding request (%s, admin=%v): %v", tc.name, admin, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s (admin=%v) status = %d, want 400", tc.name, admin, resp.StatusCode)
			}
		}
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after invalid whitespace rejections = %d, want 0", got)
	}

	// 3. Valid RFC 8259 JSON whitespace and single leading BOM continue to rewrite and forward cleanly.
	validObject := " \t\r\n\xef\xbb\xbf \t\r\n" + `{"management_origin":"https://untrusted.example","refresh":true}` + "\r\n\t "
	var wantHits int32
	for _, ct := range []string{"application/json", "text/plain", ""} {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(validObject))
		if err != nil {
			t.Fatalf("new valid RFC 8259 request (ct=%q): %v", ct, err)
		}
		req.Header.Set("X-Admin", "1")
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("do valid RFC 8259 request (ct=%q): %v", ct, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("valid RFC 8259 request (ct=%q) status = %d, want 200", ct, resp.StatusCode)
		}
		wantHits++
		captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
		var decoded map[string]any
		if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
			t.Fatalf("decode forwarded body (ct=%q): %v (%q)", ct, err, captured.body)
		}
		if decoded[managementOriginJSONField] != upstreamURL || decoded["refresh"] != true {
			t.Fatalf("forwarded JSON (ct=%q) = %#v, want %s=%q", ct, decoded, managementOriginJSONField, upstreamURL)
		}
	}

	// 4. Valid non-object JSON with BOM and RFC 8259 whitespace under application/json continues to pass through.
	validArrayReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader("\xef\xbb\xbf\t [1,2]\r\n "))
	if err != nil {
		t.Fatalf("new valid array request: %v", err)
	}
	validArrayReq.Header.Set("X-Admin", "1")
	validArrayReq.Header.Set("Content-Type", "application/json")
	validArrayResp, err := http.DefaultClient.Do(validArrayReq)
	if err != nil {
		t.Fatalf("do valid array request: %v", err)
	}
	_, _ = io.Copy(io.Discard, validArrayResp.Body)
	_ = validArrayResp.Body.Close()
	if validArrayResp.StatusCode != http.StatusOK {
		t.Fatalf("valid array with BOM status = %d, want 200", validArrayResp.StatusCode)
	}
	wantHits++
	if got := upstreamHits.Load(); got != wantHits {
		t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
	}
}

func gzipCompressForTest(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestPluginManagementRejectsUnsupportedContentEncodingAndAllowsIdentity(t *testing.T) {
	svc, server, upstreamURL, upstreamHits, lastReq := newPluginAdminAndCallerAuthTestServer(t)

	rawOriginJSON := []byte(`{"management_origin":"http://untrusted.example","refresh":true}`)
	gzippedOriginJSON := gzipCompressForTest(t, rawOriginJSON)

	rejectCases := []struct {
		name            string
		contentType     string
		contentEncoding string
		body            []byte
	}{
		{
			name:            "gzip octet-stream compressed json",
			contentType:     "application/octet-stream",
			contentEncoding: "gzip",
			body:            gzippedOriginJSON,
		},
		{
			name:            "gzip application/json compressed json",
			contentType:     "application/json",
			contentEncoding: "gzip",
			body:            gzippedOriginJSON,
		},
		{
			name:            "deflate application/json",
			contentType:     "application/json",
			contentEncoding: "deflate",
			body:            rawOriginJSON,
		},
		{
			name:            "br application/json",
			contentType:     "application/json",
			contentEncoding: "br",
			body:            rawOriginJSON,
		},
		{
			name:            "identity, gzip application/json",
			contentType:     "application/json",
			contentEncoding: "identity, gzip",
			body:            rawOriginJSON,
		},
		{
			name:            "blank Content-Encoding",
			contentType:     "application/json",
			contentEncoding: "",
			body:            rawOriginJSON,
		},
	}

	for _, admin := range []bool{true, false} {
		for _, tc := range rejectCases {
			t.Run(fmt.Sprintf("admin=%v/%s", admin, tc.name), func(t *testing.T) {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", bytes.NewReader(tc.body))
				if err != nil {
					t.Fatalf("new request: %v", err)
				}
				if admin {
					req.Header.Set("X-Admin", "1")
				}
				req.Header.Set("Content-Type", tc.contentType)
				req.Header.Set("Content-Encoding", tc.contentEncoding)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("do request: %v", err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusUnsupportedMediaType {
					t.Fatalf("status = %d, want 415", resp.StatusCode)
				}
			})
		}
	}

	// Direct fast-rejection check for non-canonical header key, empty slice, and unread oversized body.
	for _, admin := range []bool{true, false} {
		for _, headerKey := range []string{"Content-Encoding", "content-encoding"} {
			for _, values := range [][]string{{}, {"   "}, {"identity, "}, {"gzip"}} {
				spy := &pluginLimitFailOnReadBody{}
				req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", spy)
				req.ContentLength = 8 << 20
				req.Header.Set("Content-Type", "application/json")
				req.Header[headerKey] = values
				rec := httptest.NewRecorder()
				if admin {
					svc.ProxyPluginManagement(rec, req, response.Error)
				} else {
					svc.ProxyPluginManagementWithCallerAuth(rec, req, response.Error)
				}
				if rec.Code != http.StatusUnsupportedMediaType || spy.reads.Load() != 0 {
					t.Fatalf("direct fast-reject (admin=%v key=%q vals=%v) = (status=%d, reads=%d), want (415, 0)",
						admin, headerKey, values, rec.Code, spy.reads.Load())
				}
			}
		}
	}
	// Plugin resource requests reject non-identity or Connection-nominated Content-Encoding with 415 and zero reads (after Fetch Metadata admission).
	for _, tc := range []struct {
		name       string
		connection string
		encoding   string
	}{
		{"gzip", "", "gzip"},
		{"connection_nominated_alone", "keep-alive, Content-Encoding", ""},
		{"connection_nominated_with_identity", "Content-Encoding", "identity"},
	} {
		resSpy := &pluginLimitFailOnReadBody{}
		resRejReq := httptest.NewRequest(http.MethodPost, "/v0/resource/plugins/demo/upload", resSpy)
		resRejReq.ContentLength = 8 << 20
		resRejReq.Header.Set("Sec-Fetch-Site", "same-origin")
		if tc.connection != "" {
			resRejReq.Header.Set("Connection", tc.connection)
		}
		if tc.encoding != "" {
			resRejReq.Header.Set("Content-Encoding", tc.encoding)
		}
		resRejRec := httptest.NewRecorder()
		svc.ProxyPluginResourceWithCallerAuth(resRejRec, resRejReq, response.Error)
		if resRejRec.Code != http.StatusUnsupportedMediaType || resSpy.reads.Load() != 0 {
			t.Fatalf("resource %s fast-reject = (status=%d, reads=%d), want (415, 0)", tc.name, resRejRec.Code, resSpy.reads.Load())
		}
	}


	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after unsupported Content-Encoding rejections = %d, want 0", got)
	}

	// Content-Encoding: identity (case-insensitive) succeeds and still rewrites management_origin.
	var wantHits int32
	for _, admin := range []bool{true, false} {
		for _, ce := range []string{"identity", "IDENTITY", "identity, identity"} {
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", bytes.NewReader(rawOriginJSON))
			if err != nil {
				t.Fatalf("new identity request: %v", err)
			}
			if admin {
				req.Header.Set("X-Admin", "1")
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", ce)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do identity request (admin=%v ce=%q): %v", admin, ce, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("identity request (admin=%v ce=%q) status = %d, want 200", admin, ce, resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginCapturedUpstreamRequest)
			var decoded map[string]any
			if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
				t.Fatalf("decode forwarded body: %v (%q)", err, captured.body)
			}
			if decoded[managementOriginJSONField] != upstreamURL || decoded["refresh"] != true {
				t.Fatalf("forwarded JSON = %#v, want %s=%q", decoded, managementOriginJSONField, upstreamURL)
			}
		}
	}
	resIDReq := httptest.NewRequest(http.MethodPost, "/v0/resource/plugins/demo/upload", bytes.NewReader([]byte("ok")))
	resIDReq.Header.Set("Sec-Fetch-Site", "same-origin")
	resIDReq.Header.Set("Content-Encoding", "identity")
	resIDRec := httptest.NewRecorder()
	svc.ProxyPluginResourceWithCallerAuth(resIDRec, resIDReq, response.Error)
	if resIDRec.Code != http.StatusOK {
		t.Fatalf("resource identity status = %d, want 200", resIDRec.Code)
	}
}

type pluginTrailerCapturedRequest struct {
	body             string
	contentLength    int64
	transferEncoding []string
	header           http.Header
	trailer          http.Header
}

type pluginTrailerBodyReader struct {
	data    []byte
	offset  int
	chunk   int
	trailer http.Header
	setOnce sync.Once
}

func (r *pluginTrailerBodyReader) Read(p []byte) (int, error) {
	if r.offset >= len(r.data) {
		r.setOnce.Do(func() {
			r.trailer.Set("X-Management-Key", "trailer-key-secret")
			r.trailer.Set("X-Codex-Invite-Origin", "https://untrusted.example")
			r.trailer.Set("Cookie", "session=trailer-cookie")
		})
		return 0, io.EOF
	}
	end := r.offset + r.chunk
	if end > len(r.data) {
		end = len(r.data)
	}
	n := copy(p, r.data[r.offset:end])
	r.offset += n
	return n, nil
}

func (r *pluginTrailerBodyReader) Close() error { return nil }

type eofSingleReadBody struct {
	data   []byte
	done   bool
	closed atomic.Bool
}

func (b *eofSingleReadBody) Read(p []byte) (int, error) {
	if b.done {
		return 0, io.EOF
	}
	b.done = true
	n := copy(p, b.data)
	return n, io.EOF
}

func (b *eofSingleReadBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestPluginManagementStripsRequestTrailersAcrossBufferedAndStreamingPaths(t *testing.T) {
	// 1. Unit verification on restoreRequestBody and streaming !eof passthrough.
	unitBody := []byte("restored-body")
	unitReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", strings.NewReader("ignored"))
	unitReq.ContentLength = -1
	unitReq.TransferEncoding = []string{"chunked"}
	unitReq.Header["transfer-encoding"] = []string{"chunked"}
	unitReq.Header["trailer"] = []string{"X-Management-Key"}
	unitReq.Header["TRAILER"] = []string{"Cookie"}
	unitReq.Trailer = http.Header{
		"X-Management-Key":      {"trailer-key-secret"},
		"X-Codex-Invite-Origin": {"https://untrusted.example"},
		"Cookie":                {"session=trailer-cookie"},
	}
	restoreRequestBody(unitReq, unitBody)
	if unitReq.Trailer != nil {
		t.Fatalf("restoreRequestBody Trailer = %v, want nil", unitReq.Trailer)
	}
	if unitReq.TransferEncoding != nil {
		t.Fatalf("restoreRequestBody TransferEncoding = %v, want nil", unitReq.TransferEncoding)
	}
	for k := range unitReq.Header {
		if strings.EqualFold(k, "Trailer") || strings.EqualFold(k, "Transfer-Encoding") {
			t.Fatalf("restoreRequestBody left header %q", k)
		}
	}

	target, _ := url.Parse("http://cpa.local:8317")
	streamReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", &trickleChunkReader{
		chunks: [][]byte{[]byte("stream-head "), []byte("stream-tail")},
	})
	streamReq.ContentLength = -1
	streamReq.TransferEncoding = []string{"chunked"}
	streamReq.Header.Set("Content-Type", "application/octet-stream")
	streamReq.Header["trailer"] = []string{"X-Management-Key, X-Codex-Invite-Origin, Cookie"}
	streamReq.Trailer = http.Header{
		"X-Management-Key":      nil,
		"X-Codex-Invite-Origin": nil,
		"Cookie":                nil,
	}
	if err := rewritePluginManagementOriginBody(streamReq, target); err != nil {
		t.Fatalf("streaming rewritePluginManagementOriginBody() error = %v", err)
	}
	if streamReq.Trailer != nil {
		t.Fatalf("streaming Trailer = %v, want nil", streamReq.Trailer)
	}
	for k := range streamReq.Header {
		if strings.EqualFold(k, "Trailer") {
			t.Fatalf("streaming left header %q", k)
		}
	}
	streamBytes, err := io.ReadAll(streamReq.Body)
	if err != nil || string(streamBytes) != "stream-head stream-tail" {
		t.Fatalf("streaming body = (%q, %v), want (%q, nil)", streamBytes, err, "stream-head stream-tail")
	}

	eofBodyReader := &eofSingleReadBody{data: []byte("   plain-eof")}
	eofReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", eofBodyReader)
	eofReq.ContentLength = -1
	eofReq.TransferEncoding = []string{"chunked"}
	eofReq.Header.Set("Content-Type", "application/octet-stream")
	eofReq.Header.Set("Transfer-Encoding", "chunked")
	eofReq.Header["trailer"] = []string{"X-Management-Key, X-Codex-Invite-Origin, Cookie"}
	eofReq.Trailer = http.Header{
		"X-Management-Key":      {"trailer-key-secret"},
		"X-Codex-Invite-Origin": {"https://untrusted.example"},
		"Cookie":                {"session=trailer-cookie"},
	}
	if err := rewritePluginManagementOriginBody(eofReq, target); err != nil {
		t.Fatalf("eof non-JSON rewritePluginManagementOriginBody() error = %v", err)
	}
	if !eofBodyReader.closed.Load() {
		t.Fatal("eof non-JSON did not close original body")
	}
	if eofReq.Trailer != nil || eofReq.TransferEncoding != nil {
		t.Fatalf("eof non-JSON (Trailer=%v TransferEncoding=%v), want (nil, nil)", eofReq.Trailer, eofReq.TransferEncoding)
	}
	for k := range eofReq.Header {
		if strings.EqualFold(k, "Trailer") || strings.EqualFold(k, "Transfer-Encoding") {
			t.Fatalf("eof non-JSON left header %q", k)
		}
	}
	if eofReq.ContentLength != int64(len("   plain-eof")) {
		t.Fatalf("eof non-JSON ContentLength = %d, want %d", eofReq.ContentLength, len("   plain-eof"))
	}
	restoredEOFBytes, err := io.ReadAll(eofReq.Body)
	if err != nil || string(restoredEOFBytes) != "   plain-eof" {
		t.Fatalf("eof non-JSON restored body = (%q, %v), want (%q, nil)", restoredEOFBytes, err, "   plain-eof")
	}

	// 2. End-to-end HTTP/1.1 chunked and HTTP/2 upstream verification.
	var upstreamHits atomic.Int32
	var lastReq atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/invite"},{"method":"POST","path":"/v0/management/codex-invite/upload"}]}]}`))
			return
		}
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lastReq.Store(pluginTrailerCapturedRequest{
			body:             string(raw),
			contentLength:    r.ContentLength,
			transferEncoding: append([]string(nil), r.TransferEncoding...),
			header:           r.Header.Clone(),
			trailer:          r.Trailer.Clone(),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-trailer.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin") == "1" {
			svc.ProxyPluginManagement(w, r, response.Error)
			return
		}
		svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
	})
	handler := middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(0, mux))))

	h1Server := httptest.NewServer(handler)
	t.Cleanup(h1Server.Close)

	h2Server := httptest.NewUnstartedServer(handler)
	h2Server.EnableHTTP2 = true
	h2Server.StartTLS()
	t.Cleanup(h2Server.Close)

	h2Client := h2Server.Client()
	if tr, ok := h2Client.Transport.(*http.Transport); ok {
		tr.ForceAttemptHTTP2 = true
	}

	assertNoTrailersUpstream := func(t *testing.T, captured pluginTrailerCapturedRequest, expectBuffered bool) {
		t.Helper()
		if len(captured.trailer) != 0 {
			t.Fatalf("upstream received trailers %#v, want empty", captured.trailer)
		}
		for k := range captured.header {
			if strings.EqualFold(k, "Trailer") {
				t.Fatalf("upstream received Trailer header %q: %v", k, captured.header[k])
			}
		}
		for _, forbidden := range []string{"X-Management-Key", "X-Codex-Invite-Origin", "Cookie"} {
			if vals := captured.header.Values(forbidden); len(vals) != 0 {
				t.Fatalf("upstream received header %s=%v", forbidden, vals)
			}
		}
		if expectBuffered {
			if len(captured.transferEncoding) != 0 || len(captured.header.Values("Transfer-Encoding")) != 0 {
				t.Fatalf("buffered upstream saw Transfer-Encoding (field=%v header=%v), want cleared",
					captured.transferEncoding, captured.header.Values("Transfer-Encoding"))
			}
			if captured.contentLength != int64(len(captured.body)) {
				t.Fatalf("buffered upstream ContentLength = %d, want %d", captured.contentLength, len(captured.body))
			}
		}
	}

	jsonReqBody := `{"management_origin":"https://untrusted.example","refresh":true}`
	eofNonJSONBody := "plain-eof-non-json-body"
	streamingNonJSONBody := strings.Repeat("S", 2048)

	// HTTP/1.1 chunked wire requests with Trailer block.
	h1Addr := h1Server.Listener.Addr().String()
	sendH1ChunkedWithTrailers := func(t *testing.T, admin bool, contentType string, body string) {
		t.Helper()
		conn, err := net.Dial("tcp", h1Addr)
		if err != nil {
			t.Fatalf("dial h1 server: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })

		adminHeader := ""
		if admin {
			adminHeader = "X-Admin: 1\r\n"
		}
		rawWire := fmt.Sprintf(
			"POST /v0/management/codex-invite/upload HTTP/1.1\r\nHost: %s\r\n%sContent-Type: %s\r\nTransfer-Encoding: chunked\r\nTrailer: X-Management-Key, X-Codex-Invite-Origin, Cookie\r\nConnection: close\r\n\r\n%x\r\n%s\r\n0\r\nX-Management-Key: trailer-key-secret\r\nX-Codex-Invite-Origin: https://untrusted.example\r\nCookie: session=trailer-cookie\r\n\r\n",
			h1Addr, adminHeader, contentType, len(body), body,
		)
		if _, err := conn.Write([]byte(rawWire)); err != nil {
			t.Fatalf("write h1 wire request: %v", err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		dummyReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/v0/management/codex-invite/upload", nil)
		resp, err := http.ReadResponse(bufio.NewReader(conn), dummyReq)
		if err != nil {
			t.Fatalf("read h1 response: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("h1 status = %d, want 200", resp.StatusCode)
		}
	}

	h1Cases := []struct {
		name           string
		admin          bool
		contentType    string
		body           string
		expectJSON     bool
		expectBuffered bool
	}{
		{name: "h1 buffered json admin", admin: true, contentType: "application/json", body: jsonReqBody, expectJSON: true, expectBuffered: true},
		{name: "h1 buffered json caller-auth", admin: false, contentType: "application/json", body: jsonReqBody, expectJSON: true, expectBuffered: true},
		{name: "h1 eof non-json admin", admin: true, contentType: "application/octet-stream", body: eofNonJSONBody, expectBuffered: true},
		{name: "h1 eof non-json caller-auth", admin: false, contentType: "application/octet-stream", body: eofNonJSONBody, expectBuffered: true},
		{name: "h1 streaming non-json admin", admin: true, contentType: "application/octet-stream", body: streamingNonJSONBody, expectBuffered: false},
	}
	var wantHits int32
	for _, tc := range h1Cases {
		t.Run(tc.name, func(t *testing.T) {
			sendH1ChunkedWithTrailers(t, tc.admin, tc.contentType, tc.body)
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginTrailerCapturedRequest)
			assertNoTrailersUpstream(t, captured, tc.expectBuffered)
			if tc.expectJSON {
				var decoded map[string]any
				if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
					t.Fatalf("decode upstream JSON: %v (%q)", err, captured.body)
				}
				if decoded[managementOriginJSONField] != upstream.URL {
					t.Fatalf("upstream %s = %v, want %q", managementOriginJSONField, decoded[managementOriginJSONField], upstream.URL)
				}
			} else if captured.body != tc.body {
				t.Fatalf("upstream body len=%d, want len=%d", len(captured.body), len(tc.body))
			}
		})
	}

	// HTTP/2 requests with trailers across buffered JSON, eof non-JSON, and streaming non-JSON.
	h2Cases := []struct {
		name           string
		admin          bool
		contentType    string
		body           string
		chunkSize      int
		expectJSON     bool
		expectBuffered bool
	}{
		{name: "h2 buffered json admin", admin: true, contentType: "application/json", body: jsonReqBody, chunkSize: len(jsonReqBody), expectJSON: true, expectBuffered: true},
		{name: "h2 buffered json caller-auth", admin: false, contentType: "application/json", body: jsonReqBody, chunkSize: len(jsonReqBody), expectJSON: true, expectBuffered: true},
		{name: "h2 eof whitespace non-json admin", admin: true, contentType: "application/octet-stream", body: "  \t\r\n", chunkSize: 5, expectBuffered: true},
		{name: "h2 eof non-json caller-auth", admin: false, contentType: "application/octet-stream", body: eofNonJSONBody, chunkSize: len(eofNonJSONBody), expectBuffered: true},
		{name: "h2 small non-json streaming passthrough admin", admin: true, contentType: "application/octet-stream", body: eofNonJSONBody, chunkSize: len(eofNonJSONBody), expectBuffered: false},
		{name: "h2 streaming non-json admin", admin: true, contentType: "application/octet-stream", body: streamingNonJSONBody, chunkSize: 1024, expectBuffered: false},
	}
	for _, tc := range h2Cases {
		t.Run(tc.name, func(t *testing.T) {
			trailer := http.Header{
				"X-Management-Key":      nil,
				"X-Codex-Invite-Origin": nil,
				"Cookie":                nil,
			}
			reader := &pluginTrailerBodyReader{
				data:    []byte(tc.body),
				chunk:   tc.chunkSize,
				trailer: trailer,
			}
			req, err := http.NewRequest(http.MethodPost, h2Server.URL+"/v0/management/codex-invite/upload", reader)
			if err != nil {
				t.Fatalf("new h2 request: %v", err)
			}
			req.ContentLength = -1
			req.Trailer = trailer
			if tc.admin {
				req.Header.Set("X-Admin", "1")
			}
			req.Header.Set("Content-Type", tc.contentType)

			resp, err := h2Client.Do(req)
			if err != nil {
				t.Fatalf("do h2 request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusOK {
				t.Fatalf("h2 response = (HTTP/%d, %d), want (HTTP/2, 200)", resp.ProtoMajor, resp.StatusCode)
			}
			wantHits++
			if got := upstreamHits.Load(); got != wantHits {
				t.Fatalf("upstreamHits = %d, want %d", got, wantHits)
			}
			captured, _ := lastReq.Load().(pluginTrailerCapturedRequest)
			assertNoTrailersUpstream(t, captured, tc.expectBuffered)
			if tc.expectJSON {
				var decoded map[string]any
				if err := json.Unmarshal([]byte(captured.body), &decoded); err != nil {
					t.Fatalf("decode h2 upstream JSON: %v (%q)", err, captured.body)
				}
				if decoded[managementOriginJSONField] != upstream.URL {
					t.Fatalf("h2 upstream %s = %v, want %q", managementOriginJSONField, decoded[managementOriginJSONField], upstream.URL)
				}
			} else if captured.body != tc.body {
				t.Fatalf("h2 upstream body len=%d, want len=%d", len(captured.body), len(tc.body))
			}
		})
	}
}

type stalledSecondReadReader struct {
	firstChunk        []byte
	secondChunk       []byte
	reads             atomic.Int32
	secondReadEntered chan struct{}
	releaseSecondRead chan struct{}
}

func (r *stalledSecondReadReader) Read(p []byte) (int, error) {
	switch r.reads.Add(1) {
	case 1:
		return copy(p, r.firstChunk), nil
	case 2:
		close(r.secondReadEntered)
		<-r.releaseSecondRead
		return copy(p, r.secondChunk), nil
	default:
		return 0, io.EOF
	}
}

func (r *stalledSecondReadReader) Close() error { return nil }

func TestPluginManagementNonBOMTwoBytePrefixEntersStreamingPassthroughWithoutBlocking(t *testing.T) {
	target, _ := url.Parse("http://cpa.local:8317")

	// 1. Unit check: 0xef 0x00 (and whitespace + 0xef 0x00) enters passthrough after Read 1 without calling Read 2.
	for _, prefix := range [][]byte{{0xef, 0x00}, []byte("  \t\xef\x00")} {
		reader := &stalledSecondReadReader{
			firstChunk:        prefix,
			secondChunk:       []byte("rest-of-stream"),
			secondReadEntered: make(chan struct{}),
			releaseSecondRead: make(chan struct{}),
		}
		req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", reader)
		req.ContentLength = -1
		req.TransferEncoding = []string{"chunked"}
		req.Header.Set("Content-Type", "application/octet-stream")

		done := make(chan error, 1)
		go func() {
			done <- rewritePluginManagementOriginBody(req, target)
		}()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("prefix %x rewritePluginManagementOriginBody() error = %v", prefix, err)
			}
		case <-time.After(2 * time.Second):
			close(reader.releaseSecondRead)
			t.Fatalf("prefix %x blocked waiting for 3rd byte instead of entering passthrough", prefix)
		}

		if got := reader.reads.Load(); got != 1 {
			close(reader.releaseSecondRead)
			t.Fatalf("prefix %x read count = %d, want 1", prefix, got)
		}
		select {
		case <-reader.secondReadEntered:
			close(reader.releaseSecondRead)
			t.Fatalf("prefix %x entered second read before passthrough", prefix)
		default:
		}

		close(reader.releaseSecondRead)
		fullBody, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read restored stream: %v", err)
		}
		want := append(append([]byte(nil), prefix...), []byte("rest-of-stream")...)
		if !bytes.Equal(fullBody, want) {
			t.Fatalf("streamed body = %x, want %x", fullBody, want)
		}
	}

	// 2. End-to-end HTTP streaming check: upstream receives the 2-byte 0xef 0x00 prefix before the client writes the tail.
	gotPrefix := make(chan struct{})
	var prefixOnce sync.Once
	var capturedBody atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"POST","path":"/v0/management/codex-invite/upload"}]}]}`))
			return
		}
		var out bytes.Buffer
		buf := make([]byte, 64)
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				out.Write(buf[:n])
				if out.Len() >= 2 {
					prefixOnce.Do(func() { close(gotPrefix) })
				}
			}
			if err != nil {
				break
			}
		}
		capturedBody.Store(out.Bytes())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-two-byte-stream.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "cpa-secret-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		svc.ProxyPluginManagement(w, r, response.Error)
	})
	server := httptest.NewServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(0, mux)))))
	t.Cleanup(server.Close)

	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/upload", pr)
	if err != nil {
		t.Fatalf("new streaming request: %v", err)
	}
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/octet-stream")

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			errCh <- doErr
			return
		}
		respCh <- resp
	}()

	if _, err := pw.Write([]byte{0xef, 0x00}); err != nil {
		t.Fatalf("write 2-byte non-BOM prefix: %v", err)
	}

	select {
	case <-gotPrefix:
	case doErr := <-errCh:
		t.Fatalf("client Do failed before upstream received prefix: %v", doErr)
	case <-time.After(3 * time.Second):
		_ = pw.CloseWithError(errors.New("timeout waiting for streaming passthrough"))
		t.Fatal("upstream did not receive 0xef 0x00 prefix before 3rd byte was sent")
	}

	if _, err := pw.Write([]byte("streaming-tail")); err != nil {
		t.Fatalf("write streaming tail: %v", err)
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}

	select {
	case doErr := <-errCh:
		t.Fatalf("client Do failed: %v", doErr)
	case resp := <-respCh:
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for streaming response")
	}

	gotBytes, _ := capturedBody.Load().([]byte)
	wantBytes := append([]byte{0xef, 0x00}, []byte("streaming-tail")...)
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("upstream streamed bytes = %x, want %x", gotBytes, wantBytes)
	}
}
