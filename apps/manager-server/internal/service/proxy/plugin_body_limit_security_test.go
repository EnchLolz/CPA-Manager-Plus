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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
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
	server := httptest.NewServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(mux))))
	t.Cleanup(server.Close)
	return svc, server, &upstreamHits, &lastBody, &lastInviteOrigin
}

func TestPluginProxyFastRejectsDeclaredOversizedBodiesWithoutReadingOrForwarding(t *testing.T) {
	svc, _, upstreamHits, _, _ := newPluginBodyLimitTestServer(t)

	cases := []struct {
		name        string
		path        string
		contentType string
		call        func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name:        "plugin resource JSON 8MiB Content-Length",
			path:        "/v0/resource/plugins/size-probe",
			contentType: "application/json",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyPluginResourceWithCallerAuth(w, r, response.Error)
			},
		},
		{
			name:        "plugin resource binary 8MiB Content-Length",
			path:        "/v0/resource/plugins/size-probe",
			contentType: "application/octet-stream",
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
		stalledPrefix := `{"padding":"` + strings.Repeat("A", 4096)
		assertPromptAbort(
			"stalled 8MiB Content-Length on "+path,
			path,
			fmt.Sprintf(
				"POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
				path,
				addr,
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
				"POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
				path,
				addr,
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
	resReq.Header.Set(codexInviteOriginHeader, "http://client.example:18317")
	resResp, err := http.DefaultClient.Do(resReq)
	if err != nil {
		t.Fatalf("do resource request: %v", err)
	}
	_ = resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("resource status = %d, want 200", resResp.StatusCode)
	}
	// Plugin resource routes must pass body through untouched without JSON origin rewriting,
	// while still rewriting the X-Codex-Invite-Origin request header in Director.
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
	h2Server := httptest.NewUnstartedServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(adminMux))))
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

type pluginObservedUpstream struct {
	body          []byte
	contentLength int64
	headerCL      string
	transferEnc   []string
	headerTE      string
	contentType   string
	trailer       http.Header
	headerTrailer []string
	headers       http.Header
}

type pluginSingleByteReader struct {
	data []byte
	off  int
}

func (r *pluginSingleByteReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.off]
	r.off++
	if r.off >= len(r.data) {
		return 1, io.EOF
	}
	return 1, nil
}

func (r *pluginSingleByteReader) Close() error { return nil }

type pluginPeekBudgetReader struct {
	prefix      []byte
	prefixOff   int
	totalServed atomic.Int64
	maxAllowed  int64
	totalSize   int64
}

func (r *pluginPeekBudgetReader) Read(p []byte) (int, error) {
	served := r.totalServed.Load()
	if served >= r.totalSize {
		return 0, io.EOF
	}
	if served >= r.maxAllowed {
		return 0, fmt.Errorf("exceeded peek read budget: served=%d max=%d", served, r.maxAllowed)
	}
	if len(p) == 0 {
		return 0, nil
	}
	n := 0
	if r.prefixOff < len(r.prefix) {
		n = copy(p, r.prefix[r.prefixOff:])
		r.prefixOff += n
	} else {
		rem := r.totalSize - served
		if int64(len(p)) < rem {
			rem = int64(len(p))
		}
		for i := int64(0); i < rem; i++ {
			p[i] = 'X'
		}
		n = int(rem)
	}
	r.totalServed.Add(int64(n))
	if r.totalServed.Load() >= r.totalSize {
		return n, io.EOF
	}
	return n, nil
}

func (r *pluginPeekBudgetReader) Close() error { return nil }

func newPluginDualAuthTestServer(t *testing.T) (*Service, *httptest.Server, string, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var upstreamHits atomic.Int32
	var lastObserved atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lastObserved.Store(pluginObservedUpstream{
			body:          raw,
			contentLength: r.ContentLength,
			headerCL:      r.Header.Get("Content-Length"),
			transferEnc:   append([]string(nil), r.TransferEncoding...),
			headerTE:      r.Header.Get("Transfer-Encoding"),
			contentType:   r.Header.Get("Content-Type"),
			trailer:       r.Trailer.Clone(),
			headerTrailer: append([]string(nil), r.Header.Values("Trailer")...),
			headers:       r.Header.Clone(),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-dual-auth.sqlite"))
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
	server := httptest.NewServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(mux))))
	t.Cleanup(server.Close)
	return svc, server, upstream.URL, &upstreamHits, &lastObserved
}

func TestPluginManagementRewritesJSONObjectAcrossNonJSONAndOmittedContentTypes(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastObserved := newPluginDualAuthTestServer(t)

	modes := []struct {
		name  string
		admin bool
	}{
		{name: "admin", admin: true},
		{name: "caller-auth", admin: false},
	}
	contentTypes := []string{
		"text/plain",
		"text/plain; charset=utf-8",
		"",
	}

	expectedHits := int32(0)
	for _, mode := range modes {
		for _, ct := range contentTypes {
			t.Run(fmt.Sprintf("%s/ct=%q", mode.name, ct), func(t *testing.T) {
				req, err := http.NewRequest(
					http.MethodPost,
					server.URL+"/v0/management/codex-invite/invite",
					strings.NewReader(`{"management_origin":"https://untrusted.example","refresh":true}`),
				)
				if err != nil {
					t.Fatalf("new request: %v", err)
				}
				if mode.admin {
					req.Header.Set("X-Admin", "1")
				}
				if ct != "" {
					req.Header.Set("Content-Type", ct)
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
				expectedHits++
				if got := upstreamHits.Load(); got != expectedHits {
					t.Fatalf("upstreamHits = %d, want %d", got, expectedHits)
				}
				obs := lastObserved.Load().(pluginObservedUpstream)
				var decoded map[string]any
				if err := json.Unmarshal(obs.body, &decoded); err != nil {
					t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
				}
				if decoded["management_origin"] != upstreamURL {
					t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
				}
				if decoded["refresh"] != true {
					t.Fatalf("refresh = %v, want true", decoded["refresh"])
				}
			})
		}
	}
}

func TestPluginManagementAdminRejectsOversizedNonJSONLabeledJSONObject(t *testing.T) {
	svc, server, _, upstreamHits, _ := newPluginDualAuthTestServer(t)

	// 1. Declared Content-Length > 256 KiB with leading '{' must reject 413 without reading full body.
	for _, ct := range []string{"text/plain", ""} {
		t.Run("declared/"+ct, func(t *testing.T) {
			budgetBody := &pluginPeekBudgetReader{
				prefix:     []byte(`{"management_origin":"https://untrusted.example","pad":"`),
				maxAllowed: 2048,
				totalSize:  maxPluginManagementOriginBodyBytes + 4096,
			}
			req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", budgetBody)
			req.ContentLength = maxPluginManagementOriginBodyBytes + 4096
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			rec := httptest.NewRecorder()
			svc.ProxyPluginManagement(rec, req, response.Error)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
			}
			if got := budgetBody.totalServed.Load(); got > 2048 {
				t.Fatalf("served %d bytes before 413, expected bounded peek", got)
			}
		})
	}

	// 2. Streaming chunked > 256 KiB JSON object with non-JSON or omitted Content-Type must reject 413.
	pad := strings.Repeat("A", int(maxPluginManagementOriginBodyBytes)+64)
	for _, ct := range []string{"text/plain", ""} {
		t.Run("chunked/"+ct, func(t *testing.T) {
			bodyStr := fmt.Sprintf(`{"management_origin":"https://untrusted.example","pad":%q}`, pad)
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(bodyStr))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.ContentLength = -1
			req.Header.Set("X-Admin", "1")
			if ct != "" {
				req.Header.Set("Content-Type", ct)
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
		})
	}

	// 3. Pure leading whitespace exceeding 256 KiB before '{' must reject 413.
	wsPrefix := strings.Repeat(" ", int(maxPluginManagementOriginBodyBytes)+16) + `{"management_origin":"https://untrusted.example"}`
	wsReq, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(wsPrefix))
	if err != nil {
		t.Fatalf("new whitespace request: %v", err)
	}
	wsReq.Header.Set("X-Admin", "1")
	wsResp, err := http.DefaultClient.Do(wsReq)
	if err != nil {
		t.Fatalf("do whitespace request: %v", err)
	}
	_, _ = io.Copy(io.Discard, wsResp.Body)
	_ = wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("excess leading whitespace status = %d, want 413", wsResp.StatusCode)
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits = %d, want 0", got)
	}
}

func TestPluginManagementAdminStreamsLargeNonJSONUploads(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastObserved := newPluginDualAuthTestServer(t)

	const uploadSize = 512 << 10
	pngPrefix := []byte("\x89PNG\r\n\x1a\n")
	binaryBody := append(append([]byte(nil), pngPrefix...), bytes.Repeat([]byte("B"), uploadSize-len(pngPrefix))...)
	multipartBody := append([]byte("------cpampboundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"data.bin\"\r\n\r\n"), bytes.Repeat([]byte("M"), uploadSize-120)...)
	multipartBody = append(multipartBody, []byte("\r\n------cpampboundary--\r\n")...)

	cases := []struct {
		name          string
		contentType   string
		body          []byte
		chunkedClient bool
	}{
		{
			name:        "512KiB octet-stream",
			contentType: "application/octet-stream",
			body:        binaryBody,
		},
		{
			name:        "512KiB multipart form-data",
			contentType: "multipart/form-data; boundary=----cpampboundary",
			body:        multipartBody,
		},
		{
			name:          "512KiB chunked octet-stream",
			contentType:   "application/octet-stream",
			body:          binaryBody,
			chunkedClient: true,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader io.Reader = bytes.NewReader(tc.body)
			if tc.chunkedClient {
				bodyReader = io.NopCloser(bytes.NewReader(tc.body))
			}
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/upload", bodyReader)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if tc.chunkedClient {
				req.ContentLength = -1
			}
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
			obs := lastObserved.Load().(pluginObservedUpstream)
			if !bytes.Equal(obs.body, tc.body) {
				t.Fatalf("forwarded body len = %d, want %d verbatim", len(obs.body), len(tc.body))
			}
			if got := upstreamHits.Load(); got != int32(i+1) {
				t.Fatalf("upstreamHits = %d, want %d", got, i+1)
			}
		})
	}

	// Verify rewritePluginManagementOriginBody only peeks a single chunk and does not buffer 512 KiB.
	target, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatalf("parse upstream URL: %v", err)
	}
	peekSpy := &pluginPeekBudgetReader{
		prefix:     pngPrefix,
		maxAllowed: 1024,
		totalSize:  uploadSize,
	}
	peekReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", peekSpy)
	peekReq.ContentLength = uploadSize
	peekReq.Header.Set("Content-Type", "application/octet-stream")
	if err := rewritePluginManagementOriginBody(peekReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody() error = %v", err)
	}
	if got := peekSpy.totalServed.Load(); got > 1024 {
		t.Fatalf("peek read %d bytes, expected single-chunk peek without buffering", got)
	}
	if peekReq.ContentLength != uploadSize {
		t.Fatalf("ContentLength = %d, want %d preserved", peekReq.ContentLength, uploadSize)
	}
	// Allow full body read now that rewritePluginManagementOriginBody has returned.
	peekSpy.maxAllowed = uploadSize + 1
	reattached, err := io.ReadAll(peekReq.Body)
	if err != nil {
		t.Fatalf("read reattached body: %v", err)
	}
	if len(reattached) != uploadSize || !bytes.HasPrefix(reattached, pngPrefix) {
		t.Fatalf("reattached body len = %d, want %d with PNG header", len(reattached), uploadSize)
	}
}

func TestPluginManagementNormalizesBOMAndCaseInsensitiveOriginKey(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastObserved := newPluginDualAuthTestServer(t)

	variants := []struct {
		name        string
		admin       bool
		contentType string
		body        string
	}{
		{
			name:        "admin JSON BOM mixed case",
			admin:       true,
			contentType: "application/json",
			body:        "\xef\xbb\xbf   {\"Management_Origin\":\"https://untrusted.example\",\"keep\":1}",
		},
		{
			name:        "admin text/plain BOM mixed case",
			admin:       true,
			contentType: "text/plain",
			body:        "\xef\xbb\xbf   {\"Management_Origin\":\"https://untrusted.example\",\"keep\":1}",
		},
		{
			name:        "caller-auth omitted CT whitespace then BOM uppercase",
			admin:       false,
			contentType: "",
			body:        "  \t\xef\xbb\xbf  {\"MANAGEMENT_ORIGIN\":\"https://untrusted.example\",\"keep\":1}",
		},
		{
			name:        "admin JSON duplicate case-variant keys",
			admin:       true,
			contentType: "application/json",
			body:        `{"management_origin":"https://a.example","Management_Origin":"https://b.example","MANAGEMENT_ORIGIN":"https://c.example","keep":1}`,
		},
	}

	for i, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if tc.admin {
				req.Header.Set("X-Admin", "1")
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
			obs := lastObserved.Load().(pluginObservedUpstream)
			var decoded map[string]any
			if err := json.Unmarshal(obs.body, &decoded); err != nil {
				t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
			}
			if decoded["management_origin"] != upstreamURL {
				t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
			}
			for key := range decoded {
				if key != "management_origin" && strings.EqualFold(key, "management_origin") {
					t.Fatalf("unexpected non-canonical origin key %q in upstream body %q", key, obs.body)
				}
			}
			if got := upstreamHits.Load(); got != int32(i+1) {
				t.Fatalf("upstreamHits = %d, want %d", got, i+1)
			}
		})
	}

	// Verify UTF-8 BOM split across 1-byte reads is still recognized and stripped.
	target, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatalf("parse upstream URL: %v", err)
	}
	splitBody := []byte("\xef\xbb\xbf  {\"Management_Origin\":\"https://untrusted.example\",\"keep\":1}")
	splitReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", &pluginSingleByteReader{data: splitBody})
	splitReq.ContentLength = int64(len(splitBody))
	splitReq.Header.Set("Content-Type", "text/plain")
	if err := rewritePluginManagementOriginBody(splitReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(split BOM) error = %v", err)
	}
	rewritten, err := io.ReadAll(splitReq.Body)
	if err != nil {
		t.Fatalf("read rewritten split BOM body: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rewritten, &decoded); err != nil {
		t.Fatalf("unmarshal split BOM rewritten body %q: %v", rewritten, err)
	}
	if decoded["management_origin"] != upstreamURL {
		t.Fatalf("split BOM management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
	}
	if _, hasMixed := decoded["Management_Origin"]; hasMixed {
		t.Fatalf("unexpected leftover mixed-case key in %q", rewritten)
	}
}

func TestPluginManagementRejectsTrailingTokensAfterJSONObject(t *testing.T) {
	_, server, _, upstreamHits, _ := newPluginDualAuthTestServer(t)

	badBodies := []struct {
		name string
		body string
	}{
		{name: "two objects", body: `{"management_origin":"https://untrusted.example"} {"extra":1}`},
		{name: "trailing token", body: `{"management_origin":"https://untrusted.example"} trailing`},
		{name: "second object carries origin", body: `{"refresh":true} {"management_origin":"https://untrusted.example"}`},
		{name: "incomplete object", body: `{"management_origin":"https://untrusted.example",`},
	}

	for _, admin := range []bool{true, false} {
		for _, ct := range []string{"application/json", "text/plain", ""} {
			for _, tc := range badBodies {
				t.Run(fmt.Sprintf("admin=%t/ct=%q/%s", admin, ct, tc.name), func(t *testing.T) {
					req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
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
						t.Fatalf("do request: %v", err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusBadRequest {
						t.Fatalf("status = %d, want 400", resp.StatusCode)
					}
				})
			}
		}
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after trailing-token rejections = %d, want 0", got)
	}

	// Valid trailing JSON whitespace after a single object must succeed and rewrite.
	okReq, err := http.NewRequest(
		http.MethodPost,
		server.URL+"/v0/management/codex-invite/invite",
		strings.NewReader("{\"management_origin\":\"https://untrusted.example\"} \r\n\t"),
	)
	if err != nil {
		t.Fatalf("new valid trailing whitespace request: %v", err)
	}
	okReq.Header.Set("X-Admin", "1")
	okReq.Header.Set("Content-Type", "application/json")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("do valid trailing whitespace request: %v", err)
	}
	_, _ = io.Copy(io.Discard, okResp.Body)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("valid trailing whitespace status = %d, want 200", okResp.StatusCode)
	}
}

func TestPluginManagementChunkedRewrittenBodySendsExactContentLength(t *testing.T) {
	// 1. Direct unit check of restoreRequestBody clearing TransferEncoding and Transfer-Encoding header.
	unitReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{}`))
	unitReq.ContentLength = -1
	unitReq.TransferEncoding = []string{"chunked"}
	unitReq.Header.Set("Transfer-Encoding", "chunked")
	rewritten := []byte(`{"management_origin":"http://cpa.local:8317"}`)
	restoreRequestBody(unitReq, rewritten)
	if unitReq.TransferEncoding != nil {
		t.Fatalf("TransferEncoding = %#v, want nil", unitReq.TransferEncoding)
	}
	if got := unitReq.Header.Get("Transfer-Encoding"); got != "" {
		t.Fatalf("Transfer-Encoding header = %q, want empty", got)
	}
	if unitReq.ContentLength != int64(len(rewritten)) {
		t.Fatalf("ContentLength = %d, want %d", unitReq.ContentLength, len(rewritten))
	}
	if got := unitReq.Header.Get("Content-Length"); got != strconv.Itoa(len(rewritten)) {
		t.Fatalf("Content-Length header = %q, want %d", got, len(rewritten))
	}

	// 2. End-to-end raw HTTP/1.1 Transfer-Encoding: chunked request through ReverseProxy.
	_, server, upstreamURL, _, lastObserved := newPluginDualAuthTestServer(t)
	addr := server.Listener.Addr().String()

	for _, ct := range []string{"application/json", "text/plain"} {
		t.Run("chunked/"+ct, func(t *testing.T) {
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial TCP: %v", err)
			}
			t.Cleanup(func() { _ = conn.Close() })

			rawJSON := `{"Management_Origin":"https://untrusted.example","refresh":true}`
			rawReq := fmt.Sprintf(
				"POST /v0/management/codex-invite/invite HTTP/1.1\r\nHost: %s\r\nX-Admin: 1\r\nContent-Type: %s\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n%x\r\n%s\r\n0\r\n\r\n",
				addr,
				ct,
				len(rawJSON),
				rawJSON,
			)
			if _, err := conn.Write([]byte(rawReq)); err != nil {
				t.Fatalf("write chunked request: %v", err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			parseReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/v0/management/codex-invite/invite", nil)
			resp, err := http.ReadResponse(bufio.NewReader(conn), parseReq)
			if err != nil {
				t.Fatalf("ReadResponse: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			obs := lastObserved.Load().(pluginObservedUpstream)
			if len(obs.transferEnc) != 0 || obs.headerTE != "" {
				t.Fatalf("upstream received chunked Transfer-Encoding (%v, %q), want cleared", obs.transferEnc, obs.headerTE)
			}
			if obs.contentLength != int64(len(obs.body)) {
				t.Fatalf("upstream ContentLength = %d, want %d", obs.contentLength, len(obs.body))
			}
			if obs.headerCL != strconv.Itoa(len(obs.body)) {
				t.Fatalf("upstream Content-Length header = %q, want %d", obs.headerCL, len(obs.body))
			}
			var decoded map[string]any
			if err := json.Unmarshal(obs.body, &decoded); err != nil {
				t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
			}
			if decoded["management_origin"] != upstreamURL {
				t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
			}
		})
	}
}

func TestPluginManagementRejectsNonJSONSurroundingWhitespace(t *testing.T) {
	_, server, upstreamURL, upstreamHits, lastObserved := newPluginDualAuthTestServer(t)

	trailingBad := []struct {
		name string
		body string
	}{
		{name: "trailing form feed", body: "{\"management_origin\":\"https://untrusted.example\"}\f"},
		{name: "trailing vertical tab", body: "{\"management_origin\":\"https://untrusted.example\"}\v"},
		{name: "trailing nbsp", body: "{\"management_origin\":\"https://untrusted.example\"}\u00a0"},
		{name: "trailing nel", body: "{\"management_origin\":\"https://untrusted.example\"}\u0085"},
		{name: "trailing json ws then form feed", body: "{\"management_origin\":\"https://untrusted.example\"} \r\n\t\f\n"},
		{name: "trailing utf8 bom", body: "{\"management_origin\":\"https://untrusted.example\"}\xef\xbb\xbf"},
	}

	for _, admin := range []bool{true, false} {
		for _, ct := range []string{"application/json", "text/plain", ""} {
			for _, tc := range trailingBad {
				t.Run(fmt.Sprintf("trailing/admin=%t/ct=%q/%s", admin, ct, tc.name), func(t *testing.T) {
					req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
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
						t.Fatalf("do request: %v", err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusBadRequest {
						t.Fatalf("status = %d, want 400", resp.StatusCode)
					}
				})
			}
		}
	}

	leadingBad := []struct {
		name string
		body string
	}{
		{name: "leading form feed", body: "\f{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "leading vertical tab", body: "\v{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "leading nbsp", body: "\u00a0{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "leading nel", body: "\u0085{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "leading bom then form feed", body: "\xef\xbb\xbf\f{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "leading form feed before bom", body: "  \f  \xef\xbb\xbf  {\"management_origin\":\"https://untrusted.example\"}"},
		{name: "double bom", body: "\xef\xbb\xbf\xef\xbb\xbf{\"management_origin\":\"https://untrusted.example\"}"},
		{name: "lone form feed", body: "\f"},
	}

	for _, admin := range []bool{true, false} {
		for _, ct := range []string{"application/json", "application/vnd.api+json"} {
			for _, tc := range leadingBad {
				t.Run(fmt.Sprintf("leading/admin=%t/ct=%q/%s", admin, ct, tc.name), func(t *testing.T) {
					req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", strings.NewReader(tc.body))
					if err != nil {
						t.Fatalf("new request: %v", err)
					}
					if admin {
						req.Header.Set("X-Admin", "1")
					}
					req.Header.Set("Content-Type", ct)
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Fatalf("do request: %v", err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusBadRequest {
						t.Fatalf("status = %d, want 400", resp.StatusCode)
					}
				})
			}
		}
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after non-JSON whitespace rejections = %d, want 0", got)
	}

	// Valid RFC 8259 JSON whitespace + single UTF-8 BOM surrounding a JSON object must succeed and rewrite.
	okReq, err := http.NewRequest(
		http.MethodPost,
		server.URL+"/v0/management/codex-invite/invite",
		strings.NewReader(" \t\r\n\xef\xbb\xbf \t\r\n{\"management_origin\":\"https://untrusted.example\",\"ok\":true}\t\r\n "),
	)
	if err != nil {
		t.Fatalf("new valid surrounding json ws request: %v", err)
	}
	okReq.Header.Set("X-Admin", "1")
	okReq.Header.Set("Content-Type", "application/json")
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("do valid surrounding json ws request: %v", err)
	}
	_, _ = io.Copy(io.Discard, okResp.Body)
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("valid surrounding json ws status = %d, want 200", okResp.StatusCode)
	}
	obs := lastObserved.Load().(pluginObservedUpstream)
	var decoded map[string]any
	if err := json.Unmarshal(obs.body, &decoded); err != nil {
		t.Fatalf("unmarshal valid body %q: %v", obs.body, err)
	}
	if decoded["management_origin"] != upstreamURL {
		t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
	}
}

func TestPluginManagementIncrementalPrefixScanOnFragmentedReads(t *testing.T) {
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	// 1. Direct unit check of trimPluginJSONWhitespaceAndBOM keeping non-JSON whitespace intact.
	if got := string(trimPluginJSONWhitespaceAndBOM([]byte(" \t\xef\xbb\xbf \r\n{\"a\":1}\t\n "))); got != `{"a":1}` {
		t.Fatalf("trimPluginJSONWhitespaceAndBOM(valid) = %q", got)
	}
	if got := string(trimPluginJSONWhitespaceAndBOM([]byte("\f{\"a\":1}\v\u00a0"))); got != "\f{\"a\":1}\v\u00a0" {
		t.Fatalf("trimPluginJSONWhitespaceAndBOM(non-json ws) = %q", got)
	}
	if got := string(trimPluginJSONWhitespaceAndBOM([]byte("\xef\xbb\xbf\xef\xbb\xbf{\"a\":1}"))); got != "\xef\xbb\xbf{\"a\":1}" {
		t.Fatalf("trimPluginJSONWhitespaceAndBOM(double bom) = %q", got)
	}

	// 2. 1-byte fragmented large JSON whitespace prefix + split BOM + JSON object under cap must succeed in O(N).
	wsPrefix := strings.Repeat(" \t\r\n", 65500) // 262,000 bytes
	jsonSuffix := "\xef\xbb\xbf  {\"Management_Origin\":\"https://untrusted.example\",\"keep\":1}"
	underCapData := append([]byte(wsPrefix), jsonSuffix...)
	if int64(len(underCapData)) > maxPluginManagementOriginBodyBytes {
		t.Fatalf("test fixture len = %d exceeds cap %d", len(underCapData), maxPluginManagementOriginBodyBytes)
	}
	underCapReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/codex-invite/invite",
		&pluginSingleByteReader{data: underCapData},
	)
	underCapReq.ContentLength = int64(len(underCapData))
	underCapReq.Header.Set("Content-Type", "text/plain")
	started := time.Now()
	if err := rewritePluginManagementOriginBody(underCapReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(fragmented under cap) error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("1-byte fragmented scan took %v, expected O(N) scan", elapsed)
	}
	rewritten, err := io.ReadAll(underCapReq.Body)
	if err != nil {
		t.Fatalf("read rewritten fragmented body: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rewritten, &decoded); err != nil {
		t.Fatalf("unmarshal rewritten fragmented body %q: %v", rewritten, err)
	}
	if decoded["management_origin"] != "http://cpa.local:8317" {
		t.Fatalf("management_origin = %v, want http://cpa.local:8317", decoded["management_origin"])
	}

	// 3. 1-byte fragmented pure whitespace prefix exceeding 256 KiB must reject 413 without scanning past cap+1.
	overCapReader := &pluginSingleByteReader{
		data: []byte(strings.Repeat(" ", int(maxPluginManagementOriginBodyBytes)+16) + `{"management_origin":"https://untrusted.example"}`),
	}
	overCapReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", overCapReader)
	overCapReq.ContentLength = -1
	overCapReq.TransferEncoding = []string{"chunked"}
	overCapReq.Header.Set("Content-Type", "text/plain")
	if err := rewritePluginManagementOriginBody(overCapReq, target); !errors.Is(err, errPluginManagementBodyTooLarge) {
		t.Fatalf("rewritePluginManagementOriginBody(fragmented over cap) error = %v, want errPluginManagementBodyTooLarge", err)
	}
	if overCapReader.off != int(maxPluginManagementOriginBodyBytes)+1 {
		t.Fatalf("read %d bytes, want exact cap+1 stop (%d)", overCapReader.off, maxPluginManagementOriginBodyBytes+1)
	}

	// 4. 1-byte fragmented near-cap whitespace followed by non-JSON stream must stream intact without false 413.
	nonJSONPrefix := append(bytes.Repeat([]byte(" "), int(maxPluginManagementOriginBodyBytes)-1), 'X', 'Y')
	nonJSONBody := append(append([]byte(nil), nonJSONPrefix...), bytes.Repeat([]byte("Z"), 64<<10)...)
	nonJSONReader := &pluginSingleByteReader{data: nonJSONBody}
	nonJSONReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", nonJSONReader)
	nonJSONReq.ContentLength = int64(len(nonJSONBody))
	nonJSONReq.Header.Set("Content-Type", "application/octet-stream")
	if err := rewritePluginManagementOriginBody(nonJSONReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(fragmented near-cap non-JSON) error = %v", err)
	}
	if nonJSONReader.off != len(nonJSONPrefix)-1 {
		t.Fatalf("non-JSON peek consumed %d bytes, want early stop at 'X' (%d)", nonJSONReader.off, len(nonJSONPrefix)-1)
	}
	restoredNonJSON, err := io.ReadAll(nonJSONReq.Body)
	if err != nil {
		t.Fatalf("read restored near-cap non-JSON body: %v", err)
	}
	if !bytes.Equal(restoredNonJSON, nonJSONBody) {
		t.Fatalf("restored near-cap non-JSON body mismatch (got len=%d, want %d)", len(restoredNonJSON), len(nonJSONBody))
	}

	// 5. Split non-BOM 0xef prefixes must decide immediately and preserve full non-JSON stream.
	for _, prefix := range [][]byte{
		[]byte("  \xefX"),
		[]byte("  \xef\xbbX"),
		[]byte("  \xef"),
	} {
		r := &pluginSingleByteReader{data: prefix}
		req := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", r)
		req.ContentLength = int64(len(prefix))
		req.Header.Set("Content-Type", "application/octet-stream")
		if err := rewritePluginManagementOriginBody(req, target); err != nil {
			t.Fatalf("rewritePluginManagementOriginBody(prefix %x) error = %v", prefix, err)
		}
		got, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read restored prefix %x body: %v", prefix, err)
		}
		if !bytes.Equal(got, prefix) {
			t.Fatalf("restored prefix %x = %x, want verbatim", prefix, got)
		}
	}
}

func gzipCompressTestBody(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestPluginManagementEnforcesIdentityContentEncoding(t *testing.T) {
	// 1. Unit checks for hasUnsupportedPluginContentEncoding across canonical and non-canonical keys.
	if hasUnsupportedPluginContentEncoding(nil) {
		t.Fatal("nil header unexpectedly flagged as unsupported Content-Encoding")
	}
	if hasUnsupportedPluginContentEncoding(http.Header{"Content-Type": {"application/json"}}) {
		t.Fatal("header without Content-Encoding unexpectedly flagged as unsupported")
	}
	for _, allowed := range []http.Header{
		{"Content-Encoding": {"identity"}},
		{"Content-Encoding": {"Identity"}},
		{"Content-Encoding": {" identity , IDENTITY "}},
		{"Content-Encoding": {"identity", "IDENTITY"}},
		{"content-encoding": {"identity"}},
	} {
		if hasUnsupportedPluginContentEncoding(allowed) {
			t.Fatalf("expected allowed Content-Encoding for %v", allowed)
		}
	}
	for _, disallowed := range []http.Header{
		{"Content-Encoding": {}},
		{"Content-Encoding": {""}},
		{"Content-Encoding": {"   "}},
		{"Content-Encoding": {"gzip"}},
		{"Content-Encoding": {"deflate"}},
		{"Content-Encoding": {"br"}},
		{"Content-Encoding": {"identity, gzip"}},
		{"Content-Encoding": {"gzip, identity"}},
		{"Content-Encoding": {"identity, "}},
		{"Content-Encoding": {", identity"}},
		{"Content-Encoding": {"identity", ""}},
		{"content-encoding": {"gzip"}},
		{"content-encoding": {""}},
	} {
		if !hasUnsupportedPluginContentEncoding(disallowed) {
			t.Fatalf("expected unsupported Content-Encoding for %v", disallowed)
		}
	}

	// 2. Direct rewritePluginManagementOriginBody rejects non-identity Content-Encoding before body reads.
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}
	for _, tc := range []struct {
		name string
		req  func() (*http.Request, *pluginLimitFailOnReadBody)
	}{
		{
			name: "non-empty spy body with gzip",
			req: func() (*http.Request, *pluginLimitFailOnReadBody) {
				spy := &pluginLimitFailOnReadBody{}
				r := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", spy)
				r.ContentLength = 64
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Content-Encoding", "gzip")
				return r, spy
			},
		},
		{
			name: "zero-length request with gzip",
			req: func() (*http.Request, *pluginLimitFailOnReadBody) {
				r := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", http.NoBody)
				r.ContentLength = 0
				r.Header.Set("Content-Encoding", "gzip")
				return r, nil
			},
		},
		{
			name: "empty slice header value",
			req: func() (*http.Request, *pluginLimitFailOnReadBody) {
				spy := &pluginLimitFailOnReadBody{}
				r := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", spy)
				r.ContentLength = 64
				r.Header["Content-Encoding"] = []string{}
				return r, spy
			},
		},
	} {
		t.Run("direct/"+tc.name, func(t *testing.T) {
			r, spy := tc.req()
			if err := rewritePluginManagementOriginBody(r, target); !errors.Is(err, errUnsupportedPluginContentEncoding) {
				t.Fatalf("error = %v, want errUnsupportedPluginContentEncoding", err)
			}
			if spy != nil && spy.reads.Load() != 0 {
				t.Fatalf("body reads = %d, want 0", spy.reads.Load())
			}
		})
	}

	// 3. End-to-end 415 rejection on both ProxyPluginManagement (admin) and ProxyPluginManagementWithCallerAuth.
	svc, server, upstreamURL, upstreamHits, lastObserved := newPluginDualAuthTestServer(t)
	gzippedJSON := gzipCompressTestBody(t, []byte(`{"management_origin":"http://untrusted.example"}`))
	plainJSON := []byte(`{"management_origin":"http://untrusted.example","refresh":true}`)

	for _, admin := range []bool{true, false} {
		spy := &pluginLimitFailOnReadBody{}
		spyReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", spy)
		spyReq.ContentLength = int64(len(gzippedJSON))
		spyReq.Header.Set("Content-Type", "application/octet-stream")
		spyReq.Header.Set("Content-Encoding", "gzip")
		spyRec := httptest.NewRecorder()
		if admin {
			svc.ProxyPluginManagement(spyRec, spyReq, response.Error)
		} else {
			svc.ProxyPluginManagementWithCallerAuth(spyRec, spyReq, response.Error)
		}
		if spyRec.Code != http.StatusUnsupportedMediaType || spy.reads.Load() != 0 {
			t.Fatalf("admin=%t zero-read 415 = (status=%d, reads=%d), want (415, 0)", admin, spyRec.Code, spy.reads.Load())
		}
	}
	// Plugin resource and management requests reject non-identity or Connection-nominated Content-Encoding with 415 and zero reads.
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
		resRejReq.ContentLength = int64(len(gzippedJSON))
		if tc.connection != "" {
			resRejReq.Header.Set("Connection", tc.connection)
		}
		if tc.encoding != "" {
			resRejReq.Header.Set("Content-Encoding", tc.encoding)
		}
		resRejRec := httptest.NewRecorder()
		svc.ProxyPluginResourceWithCallerAuth(resRejRec, resRejReq, response.Error)
		if resRejRec.Code != http.StatusUnsupportedMediaType || resSpy.reads.Load() != 0 {
			t.Fatalf("resource %s zero-read 415 = (status=%d, reads=%d), want (415, 0)", tc.name, resRejRec.Code, resSpy.reads.Load())
		}
	}

	rejectedCases := []struct {
		name        string
		encoding    string
		contentType string
		body        []byte
	}{
		{
			name:        "gzip octet-stream with compressed json",
			encoding:    "gzip",
			contentType: "application/octet-stream",
			body:        gzippedJSON,
		},
		{
			name:        "gzip application/json",
			encoding:    "gzip",
			contentType: "application/json",
			body:        plainJSON,
		},
		{
			name:        "deflate application/json",
			encoding:    "deflate",
			contentType: "application/json",
			body:        plainJSON,
		},
		{
			name:        "deflate octet-stream",
			encoding:    "deflate",
			contentType: "application/octet-stream",
			body:        plainJSON,
		},
		{
			name:        "br application/json",
			encoding:    "br",
			contentType: "application/json",
			body:        plainJSON,
		},
		{
			name:        "identity, gzip",
			encoding:    "identity, gzip",
			contentType: "application/json",
			body:        plainJSON,
		},
		{
			name:        "blank Content-Encoding",
			encoding:    "",
			contentType: "application/json",
			body:        plainJSON,
		},
	}

	for _, admin := range []bool{true, false} {
		for _, tc := range rejectedCases {
			t.Run(fmt.Sprintf("reject/admin=%t/%s", admin, tc.name), func(t *testing.T) {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", bytes.NewReader(tc.body))
				if err != nil {
					t.Fatalf("new request: %v", err)
				}
				if admin {
					req.Header.Set("X-Admin", "1")
				}
				req.Header.Set("Content-Type", tc.contentType)
				req.Header.Set("Content-Encoding", tc.encoding)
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

	// Raw HTTP/1.1 TCP check for explicit blank "Content-Encoding: \r\n" header line.
	addr := server.Listener.Addr().String()
	for _, admin := range []bool{true, false} {
		t.Run(fmt.Sprintf("raw-blank-encoding/admin=%t", admin), func(t *testing.T) {
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial TCP: %v", err)
			}
			t.Cleanup(func() { _ = conn.Close() })

			adminHdr := ""
			if admin {
				adminHdr = "X-Admin: 1\r\n"
			}
			rawReq := fmt.Sprintf(
				"POST /v0/management/codex-invite/invite HTTP/1.1\r\nHost: %s\r\n%sContent-Type: application/json\r\nContent-Encoding: \r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
				addr,
				adminHdr,
				len(plainJSON),
				plainJSON,
			)
			if _, err := conn.Write([]byte(rawReq)); err != nil {
				t.Fatalf("write raw request: %v", err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			parseReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/v0/management/codex-invite/invite", nil)
			resp, err := http.ReadResponse(bufio.NewReader(conn), parseReq)
			if err != nil {
				t.Fatalf("ReadResponse: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnsupportedMediaType {
				t.Fatalf("status = %d, want 415", resp.StatusCode)
			}
		})
	}

	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("upstreamHits after 415 rejections = %d, want 0", got)
	}

	// 4. Content-Encoding: identity succeeds on both ProxyPluginManagement and ProxyPluginManagementWithCallerAuth and rewrites management_origin.
	expectedHits := int32(0)
	for _, admin := range []bool{true, false} {
		for _, enc := range []string{"identity", "Identity"} {
			t.Run(fmt.Sprintf("allow/admin=%t/enc=%s", admin, enc), func(t *testing.T) {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/v0/management/codex-invite/invite", bytes.NewReader(plainJSON))
				if err != nil {
					t.Fatalf("new request: %v", err)
				}
				if admin {
					req.Header.Set("X-Admin", "1")
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Content-Encoding", enc)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("do request: %v", err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				expectedHits++
				if got := upstreamHits.Load(); got != expectedHits {
					t.Fatalf("upstreamHits = %d, want %d", got, expectedHits)
				}
				obs := lastObserved.Load().(pluginObservedUpstream)
				var decoded map[string]any
				if err := json.Unmarshal(obs.body, &decoded); err != nil {
					t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
				}
				if decoded["management_origin"] != upstreamURL {
					t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstreamURL)
				}
				if decoded["refresh"] != true {
					t.Fatalf("refresh = %v, want true", decoded["refresh"])
				}
			})
		}
	}
	resIDReq := httptest.NewRequest(http.MethodPost, "/v0/resource/plugins/demo/upload", bytes.NewReader([]byte("ok")))
	resIDReq.Header.Set("Content-Encoding", "identity")
	resIDRec := httptest.NewRecorder()
	svc.ProxyPluginResourceWithCallerAuth(resIDRec, resIDReq, response.Error)
	if resIDRec.Code != http.StatusOK {
		t.Fatalf("resource identity status = %d, want 200", resIDRec.Code)
	}
}

func TestPluginManagementStripsRequestTrailersAcrossHTTP11AndHTTP2(t *testing.T) {
	// 1. Direct unit checks: restoreRequestBody, EOF non-JSON peek, streaming non-JSON passthrough, and empty body.
	target, err := url.Parse("http://cpa.local:8317")
	if err != nil {
		t.Fatalf("parse target: %v", err)
	}

	restoreReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", strings.NewReader(`{}`))
	restoreReq.ContentLength = -1
	restoreReq.TransferEncoding = []string{"chunked"}
	restoreReq.Trailer = http.Header{
		"X-Management-Key":      {"trailer-secret"},
		"X-Codex-Invite-Origin": {"http://untrusted.example"},
		"Cookie":                {"session=trailer"},
	}
	restoreReq.Header["transfer-encoding"] = []string{"chunked"}
	restoreReq.Header["trailer"] = []string{"X-Management-Key, X-Codex-Invite-Origin, Cookie"}
	restoreReq.Header.Set("Trailer", "X-Management-Key")
	restoreRequestBody(restoreReq, []byte(`{"ok":true}`))
	if restoreReq.Trailer != nil {
		t.Fatalf("restoreRequestBody Trailer = %#v, want nil", restoreReq.Trailer)
	}
	if restoreReq.TransferEncoding != nil {
		t.Fatalf("restoreRequestBody TransferEncoding = %#v, want nil", restoreReq.TransferEncoding)
	}
	for k := range restoreReq.Header {
		if strings.EqualFold(k, "Trailer") || strings.EqualFold(k, "Transfer-Encoding") {
			t.Fatalf("restoreRequestBody left header %q present", k)
		}
	}

	eofNonJSONBody := []byte("  \tP")
	eofReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", &pluginSingleByteReader{data: eofNonJSONBody})
	eofReq.ContentLength = -1
	eofReq.TransferEncoding = []string{"chunked"}
	eofReq.Trailer = http.Header{
		"X-Management-Key":      {"trailer-secret"},
		"X-Codex-Invite-Origin": {"http://untrusted.example"},
		"Cookie":                {"session=trailer"},
	}
	eofReq.Header["trailer"] = []string{"X-Management-Key"}
	eofReq.Header.Set("Content-Type", "application/octet-stream")
	if err := rewritePluginManagementOriginBody(eofReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(eof non-JSON) error = %v", err)
	}
	if eofReq.Trailer != nil || eofReq.TransferEncoding != nil {
		t.Fatalf("eof non-JSON left Trailer=%#v TransferEncoding=%#v, want nil", eofReq.Trailer, eofReq.TransferEncoding)
	}
	for k := range eofReq.Header {
		if strings.EqualFold(k, "Trailer") || strings.EqualFold(k, "Transfer-Encoding") {
			t.Fatalf("eof non-JSON left header %q present", k)
		}
	}
	if got, err := io.ReadAll(eofReq.Body); err != nil || !bytes.Equal(got, eofNonJSONBody) {
		t.Fatalf("eof non-JSON body = (%q, %v), want %q", got, err, eofNonJSONBody)
	}

	streamBody := append([]byte("BIN"), bytes.Repeat([]byte("S"), 2048)...)
	streamReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/upload", bytes.NewReader(streamBody))
	streamReq.ContentLength = -1
	streamReq.TransferEncoding = []string{"chunked"}
	streamReq.Trailer = http.Header{
		"X-Management-Key":      nil,
		"X-Codex-Invite-Origin": nil,
		"Cookie":                nil,
	}
	streamReq.Header["trailer"] = []string{"X-Management-Key, X-Codex-Invite-Origin, Cookie"}
	streamReq.Header.Set("Content-Type", "application/octet-stream")
	if err := rewritePluginManagementOriginBody(streamReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(streaming non-JSON) error = %v", err)
	}
	if streamReq.Trailer != nil {
		t.Fatalf("streaming non-JSON Trailer = %#v, want nil", streamReq.Trailer)
	}
	for k := range streamReq.Header {
		if strings.EqualFold(k, "Trailer") {
			t.Fatalf("streaming non-JSON left header %q present", k)
		}
	}
	if got, err := io.ReadAll(streamReq.Body); err != nil || !bytes.Equal(got, streamBody) {
		t.Fatalf("streaming non-JSON body len = (%d, %v), want %d", len(got), err, len(streamBody))
	}

	zeroReq := httptest.NewRequest(http.MethodPost, "/v0/management/codex-invite/invite", http.NoBody)
	zeroReq.ContentLength = 0
	zeroReq.Trailer = http.Header{"X-Management-Key": nil, "Cookie": nil}
	zeroReq.Header["trailer"] = []string{"X-Management-Key, Cookie"}
	if err := rewritePluginManagementOriginBody(zeroReq, target); err != nil {
		t.Fatalf("rewritePluginManagementOriginBody(zero-length) error = %v", err)
	}
	if zeroReq.Trailer != nil {
		t.Fatalf("zero-length Trailer = %#v, want nil", zeroReq.Trailer)
	}
	for k := range zeroReq.Header {
		if strings.EqualFold(k, "Trailer") {
			t.Fatalf("zero-length left header %q present", k)
		}
	}

	// 2. End-to-end HTTP/1.1 chunked and HTTP/2 servers verifying trailers never reach upstream.
	var upstreamHits atomic.Int32
	var lastObserved atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lastObserved.Store(pluginObservedUpstream{
			body:          raw,
			contentLength: r.ContentLength,
			headerCL:      r.Header.Get("Content-Length"),
			transferEnc:   append([]string(nil), r.TransferEncoding...),
			headerTE:      r.Header.Get("Transfer-Encoding"),
			contentType:   r.Header.Get("Content-Type"),
			trailer:       r.Trailer.Clone(),
			headerTrailer: append([]string(nil), r.Header.Values("Trailer")...),
			headers:       r.Header.Clone(),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(upstream.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "plugin-trailers.sqlite"))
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

	var seenIncomingTrailers atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/management/", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Trailer["X-Management-Key"]; ok {
			seenIncomingTrailers.Add(1)
		}
		if r.Header.Get("X-Admin") == "1" {
			svc.ProxyPluginManagement(w, r, response.Error)
			return
		}
		svc.ProxyPluginManagementWithCallerAuth(w, r, response.Error)
	})

	h1Server := httptest.NewServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(mux))))
	t.Cleanup(h1Server.Close)

	h2Server := httptest.NewUnstartedServer(middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(mux))))
	h2Server.EnableHTTP2 = true
	h2Server.StartTLS()
	t.Cleanup(h2Server.Close)
	h2Client := h2Server.Client()
	if tr, ok := h2Client.Transport.(*http.Transport); ok {
		tr.ForceAttemptHTTP2 = true
	}

	assertNoForwardedTrailers := func(t *testing.T, obs pluginObservedUpstream) {
		t.Helper()
		if len(obs.trailer) != 0 {
			t.Fatalf("upstream received Trailer map = %#v, want empty", obs.trailer)
		}
		if len(obs.headerTrailer) != 0 {
			t.Fatalf("upstream received Trailer header = %#v, want empty", obs.headerTrailer)
		}
		for _, forbidden := range []string{"X-Management-Key", codexInviteOriginHeader, "Cookie", "Trailer"} {
			if vals := obs.headers.Values(forbidden); len(vals) != 0 {
				t.Fatalf("upstream received %s = %#v, want absent", forbidden, vals)
			}
		}
	}

	h1Addr := h1Server.Listener.Addr().String()
	h1Cases := []struct {
		name        string
		admin       bool
		contentType string
		body        []byte
		expectJSON  bool
	}{
		{
			name:        "admin buffered JSON",
			admin:       true,
			contentType: "application/json",
			body:        []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			expectJSON:  true,
		},
		{
			name:        "caller-auth buffered JSON",
			admin:       false,
			contentType: "application/json",
			body:        []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			expectJSON:  true,
		},
		{
			name:        "admin non-JSON braced object",
			admin:       true,
			contentType: "text/plain",
			body:        []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			expectJSON:  true,
		},
		{
			name:        "admin non-JSON small passthrough",
			admin:       true,
			contentType: "application/octet-stream",
			body:        []byte("PNG-SMALL-TRAILER-CHECK"),
		},
		{
			name:        "admin non-JSON streaming passthrough",
			admin:       true,
			contentType: "application/octet-stream",
			body:        append([]byte("PNG-STREAM-"), bytes.Repeat([]byte("A"), 4096)...),
		},
		{
			name:        "caller-auth non-JSON buffered passthrough",
			admin:       false,
			contentType: "application/octet-stream",
			body:        append([]byte("PNG-CALLER-"), bytes.Repeat([]byte("C"), 2048)...),
		},
	}

	expectedIncoming := int32(0)
	for _, tc := range h1Cases {
		t.Run("http11-chunked/"+tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", h1Addr)
			if err != nil {
				t.Fatalf("dial TCP: %v", err)
			}
			t.Cleanup(func() { _ = conn.Close() })

			adminHdr := ""
			if tc.admin {
				adminHdr = "X-Admin: 1\r\n"
			}
			path := "/v0/management/codex-invite/upload"
			if tc.expectJSON {
				path = "/v0/management/codex-invite/invite"
			}
			rawReq := fmt.Sprintf(
				"POST %s HTTP/1.1\r\nHost: %s\r\n%sContent-Type: %s\r\nTransfer-Encoding: chunked\r\nTrailer: X-Management-Key, X-Codex-Invite-Origin, Cookie\r\nConnection: close\r\n\r\n%x\r\n%s\r\n0\r\nX-Management-Key: trailer-secret\r\nX-Codex-Invite-Origin: http://untrusted.example\r\nCookie: session=trailer\r\n\r\n",
				path,
				h1Addr,
				adminHdr,
				tc.contentType,
				len(tc.body),
				tc.body,
			)
			if _, err := conn.Write([]byte(rawReq)); err != nil {
				t.Fatalf("write chunked request: %v", err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			parseReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1"+path, nil)
			resp, err := http.ReadResponse(bufio.NewReader(conn), parseReq)
			if err != nil {
				t.Fatalf("ReadResponse: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			expectedIncoming++
			if got := seenIncomingTrailers.Load(); got != expectedIncoming {
				t.Fatalf("seenIncomingTrailers = %d, want %d", got, expectedIncoming)
			}
			obs := lastObserved.Load().(pluginObservedUpstream)
			assertNoForwardedTrailers(t, obs)
			if tc.expectJSON {
				if len(obs.transferEnc) != 0 || obs.headerTE != "" {
					t.Fatalf("upstream received chunked Transfer-Encoding (%v, %q), want cleared", obs.transferEnc, obs.headerTE)
				}
				var decoded map[string]any
				if err := json.Unmarshal(obs.body, &decoded); err != nil {
					t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
				}
				if decoded["management_origin"] != upstream.URL {
					t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstream.URL)
				}
			} else if !bytes.Equal(obs.body, tc.body) {
				t.Fatalf("upstream body len = %d, want %d verbatim", len(obs.body), len(tc.body))
			}
		})
	}

	h2Cases := []struct {
		name              string
		admin             bool
		contentType       string
		body              []byte
		unknownContentLen bool
		expectJSON        bool
	}{
		{
			name:              "admin buffered JSON unknown CL",
			admin:             true,
			contentType:       "application/json",
			body:              []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			unknownContentLen: true,
			expectJSON:        true,
		},
		{
			name:              "caller-auth buffered JSON declared CL",
			admin:             false,
			contentType:       "application/json",
			body:              []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			unknownContentLen: false,
			expectJSON:        true,
		},
		{
			name:              "admin non-JSON braced object unknown CL",
			admin:             true,
			contentType:       "text/plain",
			body:              []byte(`{"management_origin":"http://untrusted.example","refresh":true}`),
			unknownContentLen: true,
			expectJSON:        true,
		},
		{
			name:              "admin non-JSON small passthrough",
			admin:             true,
			contentType:       "application/octet-stream",
			body:              []byte("H2-SMALL-BINARY"),
			unknownContentLen: true,
		},
		{
			name:              "admin non-JSON streaming passthrough unknown CL",
			admin:             true,
			contentType:       "application/octet-stream",
			body:              append([]byte("H2-STREAM-"), bytes.Repeat([]byte("H"), 300<<10)...),
			unknownContentLen: true,
		},
		{
			name:              "admin non-JSON streaming passthrough declared CL",
			admin:             true,
			contentType:       "application/octet-stream",
			body:              append([]byte("H2-DECL-"), bytes.Repeat([]byte("D"), 4096)...),
			unknownContentLen: false,
		},
		{
			name:              "caller-auth non-JSON buffered passthrough",
			admin:             false,
			contentType:       "application/octet-stream",
			body:              append([]byte("H2-CALLER-"), bytes.Repeat([]byte("K"), 4096)...),
			unknownContentLen: true,
		},
		{
			name:              "admin zero-length declared CL with trailers",
			admin:             true,
			contentType:       "application/octet-stream",
			body:              nil,
			unknownContentLen: false,
		},
	}

	for _, tc := range h2Cases {
		t.Run("http2/"+tc.name, func(t *testing.T) {
			path := "/v0/management/codex-invite/upload"
			if tc.expectJSON {
				path = "/v0/management/codex-invite/invite"
			}
			var bodyReader io.Reader
			if tc.body != nil {
				bodyReader = io.NopCloser(bytes.NewReader(tc.body))
			} else {
				bodyReader = http.NoBody
			}
			req, err := http.NewRequest(http.MethodPost, h2Server.URL+path, bodyReader)
			if err != nil {
				t.Fatalf("new HTTP/2 request: %v", err)
			}
			if tc.unknownContentLen {
				req.ContentLength = -1
			} else {
				req.ContentLength = int64(len(tc.body))
			}
			if tc.admin {
				req.Header.Set("X-Admin", "1")
			}
			req.Header.Set("Content-Type", tc.contentType)
			req.Trailer = http.Header{
				"X-Management-Key":      {"trailer-secret"},
				"X-Codex-Invite-Origin": {"http://untrusted.example"},
				"Cookie":                {"session=trailer"},
			}
			resp, err := h2Client.Do(req)
			if err != nil {
				t.Fatalf("do HTTP/2 request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusOK {
				t.Fatalf("HTTP/2 response = (HTTP/%d, %d), want (HTTP/2, 200)", resp.ProtoMajor, resp.StatusCode)
			}
			expectedIncoming++
			if got := seenIncomingTrailers.Load(); got != expectedIncoming {
				t.Fatalf("seenIncomingTrailers = %d, want %d", got, expectedIncoming)
			}
			obs := lastObserved.Load().(pluginObservedUpstream)
			assertNoForwardedTrailers(t, obs)
			if tc.expectJSON {
				var decoded map[string]any
				if err := json.Unmarshal(obs.body, &decoded); err != nil {
					t.Fatalf("unmarshal upstream body %q: %v", obs.body, err)
				}
				if decoded["management_origin"] != upstream.URL {
					t.Fatalf("management_origin = %v, want %q", decoded["management_origin"], upstream.URL)
				}
			} else if !bytes.Equal(obs.body, tc.body) {
				t.Fatalf("upstream body len = %d, want %d verbatim", len(obs.body), len(tc.body))
			}
		})
	}

	if got := upstreamHits.Load(); got != int32(len(h1Cases)+len(h2Cases)) {
		t.Fatalf("upstreamHits = %d, want %d", got, len(h1Cases)+len(h2Cases))
	}
}
