package managerconfig

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	collectorservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	managerconfigservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

type failIfReadBody struct {
	reads atomic.Int32
}

func (b *failIfReadBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	return 0, errors.New("unexpected body read")
}

func (b *failIfReadBody) Close() error { return nil }

func newControllerTestHandler(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	colSvc := collectorservice.New(collectorpkg.NewManager(cfg, st))
	h := &Handler{
		App: &app.Context{
			Config:               cfg,
			Store:                st,
			AdminAuthService:     adminauth.New(cfg, st),
			ManagerConfigService: managerconfigservice.New(cfg, st, colSvc),
		},
	}
	return middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(middleware.WithCORS(cfg, h.Handle)))), st
}

func TestHandlerPutAuthenticatesBeforeBodyDecodeAndAbortsStalledOversizedHTTP11(t *testing.T) {
	h, st := newControllerTestHandler(t)
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: "http://127.0.0.1:8317",
		ManagementKey:  "cpa-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	spy := &failIfReadBody{}
	req := httptest.NewRequest(http.MethodPut, "/usage-service/config", spy)
	req.ContentLength = 8 << 20
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated oversized PUT status = %d, want 401", rec.Code)
	}
	if got := spy.reads.Load(); got != 0 {
		t.Fatalf("unauthenticated oversized PUT read body %d times, want 0", got)
	}
	if got := rec.Header().Get("Connection"); got != "close" {
		t.Fatalf("Connection = %q, want close", got)
	}

	spyBadBearer := &failIfReadBody{}
	reqBadBearer := httptest.NewRequest(http.MethodPut, "/usage-service/config", spyBadBearer)
	reqBadBearer.Header.Set("Authorization", "Bearer wrong-admin-key")
	reqBadBearer.ContentLength = 8 << 20
	recBadBearer := httptest.NewRecorder()
	h.ServeHTTP(recBadBearer, reqBadBearer)
	if recBadBearer.Code != http.StatusUnauthorized {
		t.Fatalf("invalid-key oversized PUT status = %d, want 401", recBadBearer.Code)
	}
	if got := spyBadBearer.reads.Load(); got != 0 {
		t.Fatalf("invalid-key oversized PUT read body %d times, want 0", got)
	}

	spyPostAuthOverCL := &failIfReadBody{}
	reqPostAuthOverCL := httptest.NewRequest(http.MethodPut, "/usage-service/config", spyPostAuthOverCL)
	reqPostAuthOverCL.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqPostAuthOverCL.ContentLength = maxManagerConfigPutBodyBytes + 1
	recPostAuthOverCL := httptest.NewRecorder()
	h.ServeHTTP(recPostAuthOverCL, reqPostAuthOverCL)
	if recPostAuthOverCL.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("authenticated Content-Length>64KiB PUT status = %d, want 413", recPostAuthOverCL.Code)
	}
	if got := spyPostAuthOverCL.reads.Load(); got != 0 {
		t.Fatalf("authenticated Content-Length>64KiB PUT read body %d times, want 0", got)
	}
	if got := recPostAuthOverCL.Header().Get("Connection"); got != "close" {
		t.Fatalf("Connection = %q, want close", got)
	}

	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()

	assertPromptSocketAbort := func(name string, method string, rawRequest string, wantStatus int) {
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
		parseReq, _ := http.NewRequest(method, "http://127.0.0.1/usage-service/config", nil)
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

	unauthPrefix := `{"config":{"enabled":false},"padding":"` + strings.Repeat("a", 4096)
	assertPromptSocketAbort(
		"unauthenticated stalled 8MiB (>256KiB) PUT",
		http.MethodPut,
		fmt.Sprintf(
			"PUT /usage-service/config HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
			addr,
			8<<20,
			unauthPrefix,
		),
		http.StatusUnauthorized,
	)

	assertPromptSocketAbort(
		"unauthenticated stalled 100KiB (<=256KiB drain regime) PUT",
		http.MethodPut,
		fmt.Sprintf(
			"PUT /usage-service/config HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
			addr,
			100<<10,
			unauthPrefix,
		),
		http.StatusUnauthorized,
	)

	assertPromptSocketAbort(
		"unauthenticated stalled chunked PUT",
		http.MethodPut,
		fmt.Sprintf(
			"PUT /usage-service/config HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
			addr,
			len(unauthPrefix),
			unauthPrefix,
		),
		http.StatusUnauthorized,
	)

	assertPromptSocketAbort(
		"unauthenticated stalled chunked GET",
		http.MethodGet,
		fmt.Sprintf(
			"GET /usage-service/config HTTP/1.1\r\nHost: %s\r\nTransfer-Encoding: chunked\r\n\r\n4\r\ntest\r\n",
			addr,
		),
		http.StatusUnauthorized,
	)

	assertPromptSocketAbort(
		"authenticated stalled 128KiB PUT with only 100 bytes sent before stall",
		http.MethodPut,
		fmt.Sprintf(
			"PUT /usage-service/config HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
			addr,
			testutil.AdminKey,
			128<<10,
			strings.Repeat("x", 100),
		),
		http.StatusRequestEntityTooLarge,
	)

	overCapChunk := `{"config":{"enabled":false},"padding":"` + strings.Repeat("b", int(maxManagerConfigPutBodyBytes)+128)
	assertPromptSocketAbort(
		"authenticated stalled chunked PUT exceeding 64KiB cap",
		http.MethodPut,
		fmt.Sprintf(
			"PUT /usage-service/config HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n",
			addr,
			testutil.AdminKey,
			len(overCapChunk),
			overCapChunk,
		),
		http.StatusRequestEntityTooLarge,
	)
}

func TestHandlerPutBodyCapAndJSONValidation(t *testing.T) {
	h, _ := newControllerTestHandler(t)

	reqNilBody := httptest.NewRequest(http.MethodPut, "/usage-service/config", nil)
	reqNilBody.Body = nil
	reqNilBody.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	recNilBody := httptest.NewRecorder()
	h.ServeHTTP(recNilBody, reqNilBody)
	if recNilBody.Code != http.StatusBadRequest {
		t.Fatalf("nil-body PUT status = %d, want 400 (body=%s)", recNilBody.Code, recNilBody.Body.String())
	}

	oversized := `{"config":{"enabled":false},"pad":"` + strings.Repeat("x", int(maxManagerConfigPutBodyBytes)) + `"}`
	reqOver := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(oversized))
	reqOver.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqOver.Header.Set("Content-Type", "application/json")
	recOver := httptest.NewRecorder()
	h.ServeHTTP(recOver, reqOver)
	if recOver.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("authenticated oversized PUT status = %d, want 413 (body=%s)", recOver.Code, recOver.Body.String())
	}

	reqTrailing := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(`{"config":{"enabled":false}}{"extra":true}`))
	reqTrailing.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqTrailing.Header.Set("Content-Type", "application/json")
	recTrailing := httptest.NewRecorder()
	h.ServeHTTP(recTrailing, reqTrailing)
	if recTrailing.Code != http.StatusBadRequest {
		t.Fatalf("trailing-token PUT status = %d, want 400", recTrailing.Code)
	}

	reqInvalidUTF8 := httptest.NewRequest(http.MethodPut, "/usage-service/config", bytes.NewReader([]byte("{\"config\":\xff}")))
	reqInvalidUTF8.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqInvalidUTF8.Header.Set("Content-Type", "application/json")
	recInvalidUTF8 := httptest.NewRecorder()
	h.ServeHTTP(recInvalidUTF8, reqInvalidUTF8)
	if recInvalidUTF8.Code != http.StatusBadRequest {
		t.Fatalf("invalid-utf8 PUT status = %d, want 400", recInvalidUTF8.Code)
	}

	cpaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(cpaStub.Close)
	validBody := `{"config":{"cpaConnection":{"cpaBaseUrl":"` + cpaStub.URL + `","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"auto","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`
	reqValid := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(validBody))
	reqValid.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqValid.Header.Set("Content-Type", "application/json")
	recValid := httptest.NewRecorder()
	h.ServeHTTP(recValid, reqValid)
	if recValid.Code != http.StatusOK {
		t.Fatalf("valid PUT status = %d, want 200 (body=%s)", recValid.Code, recValid.Body.String())
	}
}

func TestHandlerHTTP2RejectionsReuseSingleMultiplexedConnection(t *testing.T) {
	h, _ := newControllerTestHandler(t)
	var newConns atomic.Int32
	ts := httptest.NewUnstartedServer(h)
	ts.EnableHTTP2 = true
	ts.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)

	client := ts.Client()
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.ForceAttemptHTTP2 = true
	}

	// 1. Unauthenticated oversized PUT over HTTP/2 -> 401 without Connection: close GOAWAY.
	req1, err := http.NewRequest(http.MethodPut, ts.URL+"/usage-service/config", strings.NewReader(strings.Repeat("a", 8192)))
	if err != nil {
		t.Fatal(err)
	}
	resp1, err := client.Do(req1)
	if err != nil {
		t.Fatalf("HTTP/2 unauthenticated PUT: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp1.Body)
	_ = resp1.Body.Close()
	if resp1.ProtoMajor != 2 || resp1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("resp1 = (HTTP/%d, %d), want (HTTP/2, 401)", resp1.ProtoMajor, resp1.StatusCode)
	}

	// 2. Authenticated oversized PUT over HTTP/2 -> 413 on the exact same TCP/TLS connection.
	req2, err := http.NewRequest(http.MethodPut, ts.URL+"/usage-service/config", strings.NewReader(strings.Repeat("b", int(maxManagerConfigPutBodyBytes)+64)))
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("HTTP/2 authenticated oversized PUT: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()
	if resp2.ProtoMajor != 2 || resp2.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("resp2 = (HTTP/%d, %d), want (HTTP/2, 413)", resp2.ProtoMajor, resp2.StatusCode)
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("HTTP/2 rejections opened %d TCP connections, want 1 reused connection", got)
	}
}

func TestHandlerGetAndValidateAbortStalledChunkedBodyWhenReadTimeoutZero(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	colSvc := collectorservice.New(collectorpkg.NewManager(cfg, st))
	h := &Handler{
		App: &app.Context{
			Config:               cfg,
			Store:                st,
			AdminAuthService:     adminauth.New(cfg, st),
			ManagerConfigService: managerconfigservice.New(cfg, st, colSvc),
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/usage-service/config", middleware.WithCORS(cfg, h.Handle))
	mux.HandleFunc("/v0/management/cpa-connection/validate", middleware.WithCORS(cfg, h.ValidateCPAConnection))
	wrapped := middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(mux)))

	ts := httptest.NewUnstartedServer(wrapped)
	ts.Config.ReadTimeout = 0
	ts.Start()
	t.Cleanup(ts.Close)

	addr := ts.Listener.Addr().String()
	cases := []struct {
		name       string
		rawHeaders string
		wantStatus string
	}{
		{
			name: "pre_setup_unauthenticated_get_with_stalled_chunked_body",
			rawHeaders: "GET /usage-service/config HTTP/1.1\r\n" +
				"Host: " + addr + "\r\n" +
				"Transfer-Encoding: chunked\r\n\r\n" +
				"10\r\npartial",
			wantStatus: "200",
		},
		{
			name: "authenticated_validate_with_stalled_chunked_body",
			rawHeaders: "POST /v0/management/cpa-connection/validate HTTP/1.1\r\n" +
				"Host: " + addr + "\r\n" +
				"Authorization: Bearer " + testutil.AdminKey + "\r\n" +
				"Transfer-Encoding: chunked\r\n\r\n" +
				"10\r\npartial",
			wantStatus: "409",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := io.WriteString(conn, tc.rawHeaders); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("read response timed out or failed: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if fmt.Sprintf("%d", resp.StatusCode) != tc.wantStatus {
				t.Fatalf("status = %d, want %s", resp.StatusCode, tc.wantStatus)
			}
			if !resp.Close {
				t.Fatalf("expected Connection: close on HTTP/1.1 stalled-body response")
			}
		})
	}
}

func TestHandlerPutRejectsUnsupportedContentEncoding(t *testing.T) {
	h, _ := newControllerTestHandler(t)
	cpaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(cpaStub.Close)
	validBody := `{"config":{"cpaConnection":{"cpaBaseUrl":"` + cpaStub.URL + `","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"auto","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`

	for _, tc := range []struct {
		name      string
		encodings []string
		want      int
	}{
		{name: "identity_allowed", encodings: []string{"identity"}, want: http.StatusOK},
		{name: "identity_uppercase_allowed", encodings: []string{"IDENTITY"}, want: http.StatusOK},
		{name: "gzip_rejected", encodings: []string{"gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "deflate_rejected", encodings: []string{"deflate"}, want: http.StatusUnsupportedMediaType},
		{name: "br_rejected", encodings: []string{"br"}, want: http.StatusUnsupportedMediaType},
		{name: "zstd_rejected", encodings: []string{"zstd"}, want: http.StatusUnsupportedMediaType},
		{name: "mixed_identity_gzip_rejected", encodings: []string{"identity, gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "multi_header_identity_gzip_rejected", encodings: []string{"identity", "gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "blank_content_encoding_rejected", encodings: []string{"   "}, want: http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader = strings.NewReader(validBody)
			var spy *failIfReadBody
			if tc.want != http.StatusOK {
				spy = &failIfReadBody{}
				body = spy
			}
			req := httptest.NewRequest(http.MethodPut, "/usage-service/config", body)
			req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
			req.Header.Set("Content-Type", "application/json")
			for _, enc := range tc.encodings {
				req.Header.Add("Content-Encoding", enc)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d (body=%q)", rr.Code, tc.want, rr.Body.String())
			}
			if got := rr.Header().Values(middleware.RobotsTagHeader); len(got) != 1 || got[0] != middleware.NoIndexRobotsTag {
				t.Fatalf("X-Robots-Tag = %v, want [%q]", got, middleware.NoIndexRobotsTag)
			}
			if spy != nil && spy.reads.Load() != 0 {
				t.Fatalf("rejected Content-Encoding read body %d times, want 0", spy.reads.Load())
			}
		})
	}
}
