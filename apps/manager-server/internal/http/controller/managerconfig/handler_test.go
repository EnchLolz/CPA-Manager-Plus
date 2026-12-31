package managerconfig

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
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
	return middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(requestbody.DefaultReadIdleTimeout, middleware.WithCORS(cfg, h.Handle))))), st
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
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Add("Connection", "Content-Encoding")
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
	reqPostAuthOverCL.ContentLength = MaxPutBodyBytes + 1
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

	overCapChunk := `{"config":{"enabled":false},"padding":"` + strings.Repeat("b", int(MaxPutBodyBytes)+128)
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

	oversizedPatchPrefix := `{"collector":{"queue":"` + strings.Repeat("p", 5000)
	assertPromptSocketAbort(
		"authenticated stalled oversized PATCH",
		http.MethodPatch,
		fmt.Sprintf(
			"PATCH /usage-service/config HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 32768\r\n\r\n%s",
			addr,
			testutil.AdminKey,
			oversizedPatchPrefix,
		),
		http.StatusBadRequest,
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

	reqNilPatchBody := httptest.NewRequest(http.MethodPatch, "/usage-service/config", nil)
	reqNilPatchBody.Body = nil
	reqNilPatchBody.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	recNilPatchBody := httptest.NewRecorder()
	h.ServeHTTP(recNilPatchBody, reqNilPatchBody)
	if recNilPatchBody.Code != http.StatusBadRequest {
		t.Fatalf("nil-body PATCH status = %d, want 400 (body=%s)", recNilPatchBody.Code, recNilPatchBody.Body.String())
	}

	oversized := `{"config":{"enabled":false},"pad":"` + strings.Repeat("x", int(MaxPutBodyBytes)) + `"}`
	reqOver := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(oversized))
	reqOver.ContentLength = -1
	reqOver.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	reqOver.Header.Set("Content-Type", "application/json")
	recOver := httptest.NewRecorder()
	h.ServeHTTP(recOver, reqOver)
	if recOver.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("authenticated oversized PUT via MaxBytesError status = %d, want 413 (body=%s)", recOver.Code, recOver.Body.String())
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
	h, st := newControllerTestHandler(t)
	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: "http://127.0.0.1:8317",
		ManagementKey:  "cpa-mgmt-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	// Direct HTTP/2 request check: closeUnreadManagerConfigBody must not emit
	// Connection: close when r.ProtoAtLeast(2, 0) is true.
	h2DirectReq := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(`{"config":{"enabled":false}}`))
	h2DirectReq.Proto = "HTTP/2.0"
	h2DirectReq.ProtoMajor = 2
	h2DirectReq.ProtoMinor = 0
	h2DirectRec := httptest.NewRecorder()
	h.ServeHTTP(h2DirectRec, h2DirectReq)
	if h2DirectRec.Code != http.StatusUnauthorized {
		t.Fatalf("direct HTTP/2 unauthenticated PUT status = %d, want 401", h2DirectRec.Code)
	}
	if got := h2DirectRec.Header().Get("Connection"); got != "" {
		t.Fatalf("HTTP/2 rejection emitted illegal Connection header %q", got)
	}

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
	req2, err := http.NewRequest(http.MethodPut, ts.URL+"/usage-service/config", strings.NewReader(strings.Repeat("b", int(MaxPutBodyBytes)+64)))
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

	// 3. Authenticated unsupported Content-Encoding PUT over HTTP/2 -> 415 on the same connection.
	req3, err := http.NewRequest(http.MethodPut, ts.URL+"/usage-service/config", strings.NewReader(`{"config":{"enabled":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	req3.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	req3.Header.Set("Content-Encoding", "gzip")
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatalf("HTTP/2 unsupported Content-Encoding PUT: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp3.Body)
	_ = resp3.Body.Close()
	if resp3.ProtoMajor != 2 || resp3.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("resp3 = (HTTP/%d, %d), want (HTTP/2, 415)", resp3.ProtoMajor, resp3.StatusCode)
	}

	// 4. Unauthenticated GET with body over HTTP/2 -> 401 on the same connection.
	req4, err := http.NewRequest(http.MethodGet, ts.URL+"/usage-service/config", strings.NewReader("ignored"))
	if err != nil {
		t.Fatal(err)
	}
	resp4, err := client.Do(req4)
	if err != nil {
		t.Fatalf("HTTP/2 unauthenticated GET: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp4.Body)
	_ = resp4.Body.Close()
	if resp4.ProtoMajor != 2 || resp4.StatusCode != http.StatusUnauthorized {
		t.Fatalf("resp4 = (HTTP/%d, %d), want (HTTP/2, 401)", resp4.ProtoMajor, resp4.StatusCode)
	}

	// 5. Authenticated oversized PATCH over HTTP/2 -> 400 on the same connection.
	req5, err := http.NewRequest(http.MethodPatch, ts.URL+"/usage-service/config", strings.NewReader(`{"collector":{"queue":"`+strings.Repeat("p", int(MaxPatchBodyBytes)+64)+`"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req5.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	resp5, err := client.Do(req5)
	if err != nil {
		t.Fatalf("HTTP/2 authenticated oversized PATCH: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp5.Body)
	_ = resp5.Body.Close()
	if resp5.ProtoMajor != 2 || resp5.StatusCode != http.StatusBadRequest {
		t.Fatalf("resp5 = (HTTP/%d, %d), want (HTTP/2, 400)", resp5.ProtoMajor, resp5.StatusCode)
	}

	// 6. Authenticated unsupported Content-Encoding PATCH over HTTP/2 -> 415 on the same connection.
	req6, err := http.NewRequest(http.MethodPatch, ts.URL+"/usage-service/config", strings.NewReader(`{"enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	req6.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	req6.Header.Set("Content-Encoding", "gzip")
	resp6, err := client.Do(req6)
	if err != nil {
		t.Fatalf("HTTP/2 unsupported Content-Encoding PATCH: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp6.Body)
	_ = resp6.Body.Close()
	if resp6.ProtoMajor != 2 || resp6.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("resp6 = (HTTP/%d, %d), want (HTTP/2, 415)", resp6.ProtoMajor, resp6.StatusCode)
	}

	if got := newConns.Load(); got != 1 {
		t.Fatalf("HTTP/2 rejections opened %d TCP connections, want 1 reused connection", got)
	}
}

func TestHandlerGetAndValidateAbortStalledChunkedBodyWhenReadTimeoutZero(t *testing.T) {
	startRawServer := func(t *testing.T, withSetup bool, withAdmin bool) string {
		t.Helper()
		cfg := testutil.NewConfig(t)
		var st *store.Store
		if withAdmin {
			st = testutil.NewStore(t, cfg)
		} else {
			var err error
			st, err = store.Open(cfg.DBPath)
			if err != nil {
				t.Fatalf("open uninitialized store: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
		}
		if withSetup {
			cpaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(cpaStub.Close)
			if err := st.SaveSetup(context.Background(), store.Setup{
				CPAUpstreamURL: cpaStub.URL,
				ManagementKey:  "cpa-mgmt-key",
			}); err != nil {
				t.Fatalf("save setup: %v", err)
			}
		}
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
		return ts.Listener.Addr().String()
	}

	cases := []struct {
		name       string
		withSetup  bool
		withAdmin  bool
		rawHeaders func(addr string) string
		wantStatus int
	}{
		{
			name:      "pre_setup_unauthenticated_get_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "GET /usage-service/config HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusOK,
		},
		{
			name:      "post_setup_unauthenticated_get_with_stalled_chunked_body",
			withSetup: true,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "GET /usage-service/config HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:      "post_setup_authenticated_get_with_stalled_chunked_body",
			withSetup: true,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "GET /usage-service/config HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Authorization: Bearer " + testutil.AdminKey + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusOK,
		},
		{
			name:      "uninitialized_admin_get_authorize_read_error_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: false,
			rawHeaders: func(addr string) string {
				return "GET /usage-service/config HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			// Unauthenticated wrong-method requests get the same 401 as unknown
			// subpaths; the caller cannot probe supported methods before auth.
			name:      "unauthenticated_wrong_method_validate_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "GET /v0/management/cpa-connection/validate HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:      "authenticated_wrong_method_validate_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "GET /v0/management/cpa-connection/validate HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Authorization: Bearer " + testutil.AdminKey + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:      "unauthenticated_validate_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "POST /v0/management/cpa-connection/validate HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:      "authenticated_validate_with_stalled_chunked_body",
			withSetup: false,
			withAdmin: true,
			rawHeaders: func(addr string) string {
				return "POST /v0/management/cpa-connection/validate HTTP/1.1\r\n" +
					"Host: " + addr + "\r\n" +
					"Authorization: Bearer " + testutil.AdminKey + "\r\n" +
					"Transfer-Encoding: chunked\r\n\r\n" +
					"10\r\npartial"
			},
			wantStatus: http.StatusConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := startRawServer(t, tc.withSetup, tc.withAdmin)
			conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := io.WriteString(conn, tc.rawHeaders(addr)); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("read response timed out or failed: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if !resp.Close {
				t.Fatalf("expected Connection: close on HTTP/1.1 stalled-body response")
			}
		})
	}
}

func TestHandlerPutAndPatchRejectUnsupportedContentEncoding(t *testing.T) {
	h, _ := newControllerTestHandler(t)
	cpaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(cpaStub.Close)
	validPutBody := `{"config":{"cpaConnection":{"cpaBaseUrl":"` + cpaStub.URL + `","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"auto","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`
	validPatchBody := `{"enabled":false}`

	for _, tc := range []struct {
		name        string
		method      string
		connections []string
		encodings   []string
		want        int
	}{
		{name: "put_identity_allowed", method: http.MethodPut, encodings: []string{"identity"}, want: http.StatusOK},
		{name: "put_identity_uppercase_allowed", method: http.MethodPut, encodings: []string{"IDENTITY"}, want: http.StatusOK},
		{name: "put_gzip_rejected", method: http.MethodPut, encodings: []string{"gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "put_deflate_rejected", method: http.MethodPut, encodings: []string{"deflate"}, want: http.StatusUnsupportedMediaType},
		{name: "put_br_rejected", method: http.MethodPut, encodings: []string{"br"}, want: http.StatusUnsupportedMediaType},
		{name: "put_zstd_rejected", method: http.MethodPut, encodings: []string{"zstd"}, want: http.StatusUnsupportedMediaType},
		{name: "put_mixed_identity_gzip_rejected", method: http.MethodPut, encodings: []string{"identity, gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "put_multi_header_identity_gzip_rejected", method: http.MethodPut, encodings: []string{"identity", "gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "put_blank_content_encoding_rejected", method: http.MethodPut, encodings: []string{"   "}, want: http.StatusUnsupportedMediaType},
		{name: "put_connection_nominated_token_rejected", method: http.MethodPut, encodings: []string{"connection-nominated"}, want: http.StatusUnsupportedMediaType},
		{name: "put_connection_nominates_content_encoding_rejected", method: http.MethodPut, connections: []string{"Content-Encoding"}, want: http.StatusUnsupportedMediaType},
		{name: "put_connection_nominates_content_encoding_with_identity_rejected", method: http.MethodPut, connections: []string{"keep-alive, content-encoding"}, encodings: []string{"identity"}, want: http.StatusUnsupportedMediaType},
		{name: "patch_identity_allowed", method: http.MethodPatch, encodings: []string{"identity"}, want: http.StatusOK},
		{name: "patch_gzip_rejected", method: http.MethodPatch, encodings: []string{"gzip"}, want: http.StatusUnsupportedMediaType},
		{name: "patch_connection_nominated_rejected", method: http.MethodPatch, connections: []string{"Content-Encoding"}, encodings: []string{"identity"}, want: http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader = strings.NewReader(validPutBody)
			if tc.method == http.MethodPatch {
				body = strings.NewReader(validPatchBody)
			}
			var spy *failIfReadBody
			if tc.want != http.StatusOK {
				spy = &failIfReadBody{}
				body = spy
			}
			req := httptest.NewRequest(tc.method, "/usage-service/config", body)
			req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
			req.Header.Set("Content-Type", "application/json")
			for _, conn := range tc.connections {
				req.Header.Add("Connection", conn)
			}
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

func TestHandlerPatchRejectsKnownOversizedContentLengthWithoutReading(t *testing.T) {
	h, _ := newControllerTestHandler(t)

	for _, tc := range []struct {
		name           string
		protoMajor     int
		proto          string
		wantConnection string
	}{
		{
			name:           "http11_sets_connection_close",
			protoMajor:     1,
			proto:          "HTTP/1.1",
			wantConnection: "close",
		},
		{
			name:           "http2_omits_connection_close",
			protoMajor:     2,
			proto:          "HTTP/2.0",
			wantConnection: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &failIfReadBody{}
			req := httptest.NewRequest(http.MethodPatch, "/usage-service/config", spy)
			req.Proto = tc.proto
			req.ProtoMajor = tc.protoMajor
			req.ProtoMinor = 0
			if tc.protoMajor == 1 {
				req.ProtoMinor = 1
			}
			req.ContentLength = MaxPatchBodyBytes + 1
			req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%q)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), invalidManagerConfigPatchError) {
				t.Fatalf("unexpected error body: %q", rec.Body.String())
			}
			if got := spy.reads.Load(); got != 0 {
				t.Fatalf("read body %d times, want 0", got)
			}
			if got := rec.Header().Get("Connection"); got != tc.wantConnection {
				t.Fatalf("Connection = %q, want %q", got, tc.wantConnection)
			}
		})
	}
}

func TestHandlerEmbeddedRuntimeModeRejectsNonSubscribeAndExposesRuntimeMode(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	colSvc := collectorservice.New(collectorpkg.NewManager(cfg, st))
	t.Cleanup(func() { _ = colSvc.StopAndWait(context.Background()) })
	cpaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":60}`))
	}))
	t.Cleanup(cpaStub.Close)

	seed := store.ManagerConfig{
		CPAConnection: store.ManagerCPAConnectionConfig{
			CPABaseURL:    cpaStub.URL,
			ManagementKey: "test-key",
		},
		Collector: store.ManagerCollectorConfig{
			Enabled:        managerconfigservice.BoolPtr(false),
			CollectorMode:  "http",
			Queue:          "usage",
			PopSide:        "right",
			BatchSize:      100,
			PollIntervalMS: 500,
			QueryLimit:     50000,
		},
	}
	if err := st.SaveManagerConfigAndSetup(t.Context(), seed, managerconfigservice.SetupFromManagerConfig(seed)); err != nil {
		t.Fatalf("seed SaveManagerConfigAndSetup: %v", err)
	}

	mgrSvc := managerconfigservice.New(cfg, st, colSvc)
	mgrSvc.UseExternalCollectorLifecycle()
	mgrSvc.SetRuntimeModeResolver(func(context.Context) (model.RuntimeMode, error) {
		return model.RuntimeModeEmbedded, nil
	})
	h := &Handler{
		App: &app.Context{
			Config:               cfg,
			Store:                st,
			AdminAuthService:     adminauth.New(cfg, st),
			ManagerConfigService: mgrSvc,
		},
	}
	handler := middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(requestbody.DefaultReadIdleTimeout, middleware.WithCORS(cfg, h.Handle)))))

	getReq := httptest.NewRequest(http.MethodGet, "/usage-service/config", nil)
	getReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (body=%s)", getRec.Code, getRec.Body.String())
	}
	if !strings.Contains(getRec.Body.String(), `"runtimeMode":"embedded"`) || !strings.Contains(getRec.Body.String(), `"collectorMode":"subscribe"`) {
		t.Fatalf("unexpected GET body: %s", getRec.Body.String())
	}

	badPut := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(`{"config":{"cpaConnection":{"cpaBaseUrl":"`+cpaStub.URL+`","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"http","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`))
	badPut.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	badPut.Header.Set("Content-Type", "application/json")
	badPutRec := httptest.NewRecorder()
	handler.ServeHTTP(badPutRec, badPut)
	if badPutRec.Code != http.StatusBadRequest || !strings.Contains(badPutRec.Body.String(), `"embedded_collector_mode_locked"`) {
		t.Fatalf("PUT non-subscribe status=%d body=%s, want 400 embedded_collector_mode_locked", badPutRec.Code, badPutRec.Body.String())
	}

	badPatch := httptest.NewRequest(http.MethodPatch, "/usage-service/config", strings.NewReader(`{"collector":{"collectorMode":"auto"}}`))
	badPatch.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	badPatch.Header.Set("Content-Type", "application/json")
	badPatchRec := httptest.NewRecorder()
	handler.ServeHTTP(badPatchRec, badPatch)
	if badPatchRec.Code != http.StatusBadRequest || !strings.Contains(badPatchRec.Body.String(), `"embedded_collector_mode_locked"`) {
		t.Fatalf("PATCH non-subscribe status=%d body=%s, want 400 embedded_collector_mode_locked", badPatchRec.Code, badPatchRec.Body.String())
	}

	goodPut := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(`{"config":{"cpaConnection":{"cpaBaseUrl":"`+cpaStub.URL+`","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"subscribe","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`))
	goodPut.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	goodPut.Header.Set("Content-Type", "application/json")
	goodPutRec := httptest.NewRecorder()
	handler.ServeHTTP(goodPutRec, goodPut)
	if goodPutRec.Code != http.StatusOK || !strings.Contains(goodPutRec.Body.String(), `"runtimeMode":"embedded"`) {
		t.Fatalf("PUT subscribe status=%d body=%s, want 200", goodPutRec.Code, goodPutRec.Body.String())
	}
}

func TestHandlerRuntimeModeResolverErrorFailsClosed(t *testing.T) {
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	colSvc := collectorservice.New(collectorpkg.NewManager(cfg, st))
	t.Cleanup(func() { _ = colSvc.StopAndWait(context.Background()) })
	mgrSvc := managerconfigservice.New(cfg, st, colSvc)
	mgrSvc.UseExternalCollectorLifecycle()
	mgrSvc.SetRuntimeModeResolver(func(context.Context) (model.RuntimeMode, error) {
		return "", errors.New("authority store unavailable")
	})
	h := &Handler{
		App: &app.Context{
			Config:               cfg,
			Store:                st,
			AdminAuthService:     adminauth.New(cfg, st),
			ManagerConfigService: mgrSvc,
		},
	}
	handler := middleware.NoIndex(middleware.Recovery(middleware.RequestLogger(requestbody.Middleware(requestbody.DefaultReadIdleTimeout, middleware.WithCORS(cfg, h.Handle)))))

	getReq := httptest.NewRequest(http.MethodGet, "/usage-service/config", nil)
	getReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusInternalServerError {
		t.Fatalf("GET on resolver error status = %d, want 500 (body=%s)", getRec.Code, getRec.Body.String())
	}

	putReq := httptest.NewRequest(http.MethodPut, "/usage-service/config", strings.NewReader(`{"config":{"cpaConnection":{"cpaBaseUrl":"http://127.0.0.1:8317","managementKey":"test-key"},"collector":{"enabled":false,"collectorMode":"http","queue":"usage","popSide":"right","batchSize":100,"pollIntervalMs":500,"queryLimit":50000}}}`))
	putReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusInternalServerError {
		t.Fatalf("PUT on resolver error status = %d, want 500 (body=%s)", putRec.Code, putRec.Body.String())
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/usage-service/config", strings.NewReader(`{"collector":{"collectorMode":"http"}}`))
	patchReq.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
	patchReq.Header.Set("Content-Type", "application/json")
	patchRec := httptest.NewRecorder()
	handler.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusInternalServerError {
		t.Fatalf("PATCH on resolver error status = %d, want 500 (body=%s)", patchRec.Code, patchRec.Body.String())
	}
}

func TestHandlerPatchCodexInspectionValidationAndBehavior(t *testing.T) {
	h, st := newControllerTestHandler(t)

	enabled := true
	seed := store.ManagerConfig{
		CPAConnection: store.ManagerCPAConnectionConfig{
			CPABaseURL:    "http://127.0.0.1:18318",
			ManagementKey: "cpa-secret-key",
		},
		Collector: store.ManagerCollectorConfig{
			Enabled:        managerconfigservice.BoolPtr(false),
			CollectorMode:  "http",
			Queue:          "usage",
			PopSide:        "right",
			BatchSize:      100,
			PollIntervalMS: 500,
			QueryLimit:     50000,
		},
		CodexInspection: model.ManagerCodexInspectionConfig{
			Enabled: &enabled,
			Schedule: model.ManagerCodexInspectionScheduleConfig{
				Mode:            model.CodexInspectionScheduleModeInterval,
				IntervalMinutes: 60,
				TimeZone:        "Asia/Shanghai",
			},
			TargetTypes:         []string{model.CodexInspectionTargetCodex},
			TargetType:          model.CodexInspectionTargetCodex,
			Workers:             3,
			DeleteWorkers:       2,
			Retries:             1,
			SampleSize:          5,
			XAIInferenceEnabled: true,
			AutoRecoverEnabled:  true,
		},
		Retention: store.ManagerRetentionConfig{
			Enabled:       managerconfigservice.BoolPtr(true),
			RetentionDays: 14,
		},
	}
	if err := st.SaveManagerConfigAndSetup(t.Context(), seed, managerconfigservice.SetupFromManagerConfig(seed)); err != nil {
		t.Fatal(err)
	}

	sendPatch := func(body string, auth string, encoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/usage-service/config", strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if encoding != "" {
			req.Header.Set("Content-Encoding", encoding)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Seed unknown nested keys in codexInspection and schedule to verify partial PATCH preserves them.
	var rawDocStr string
	if err := st.SQLDB().QueryRow(`select value from settings where key = 'manager_config_v1'`).Scan(&rawDocStr); err != nil {
		t.Fatal(err)
	}
	var rawDoc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawDocStr), &rawDoc); err != nil {
		t.Fatal(err)
	}
	var rawInspection map[string]json.RawMessage
	if err := json.Unmarshal(rawDoc["codexInspection"], &rawInspection); err != nil {
		t.Fatal(err)
	}
	var rawSchedule map[string]json.RawMessage
	if err := json.Unmarshal(rawInspection["schedule"], &rawSchedule); err != nil {
		t.Fatal(err)
	}
	rawInspection["futureInspectionKey"] = json.RawMessage(`{"keep":"yes"}`)
	rawSchedule["futureScheduleKey"] = json.RawMessage(`42`)
	rawInspection["schedule"], _ = json.Marshal(rawSchedule)
	rawDoc["codexInspection"], _ = json.Marshal(rawInspection)
	seededBytes, _ := json.Marshal(rawDoc)
	if _, err := st.SQLDB().Exec(`update settings set value = ? where key = 'manager_config_v1'`, string(seededBytes)); err != nil {
		t.Fatal(err)
	}

	// 1. Partial PATCH {"codexInspection":{"enabled":false}} preserves existing fields and unknown nested keys.
	partialRec := sendPatch(`{"codexInspection":{"enabled":false}}`, "Bearer "+testutil.AdminKey, "")
	if partialRec.Code != http.StatusOK {
		t.Fatalf("partial enabled PATCH = %d %s, want 200", partialRec.Code, partialRec.Body.String())
	}
	var resp managerconfigservice.Response
	if err := json.Unmarshal(partialRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Config.CodexInspection.Enabled == nil || *resp.Config.CodexInspection.Enabled ||
		resp.Config.CodexInspection.Retries != 1 ||
		resp.Config.CodexInspection.SampleSize != 5 ||
		!resp.Config.CodexInspection.XAIInferenceEnabled ||
		!resp.Config.CodexInspection.AutoRecoverEnabled ||
		resp.Config.CodexInspection.Workers != 3 ||
		resp.Config.CodexInspection.DeleteWorkers != 2 ||
		resp.Config.CodexInspection.Schedule.TimeZone != "Asia/Shanghai" {
		t.Fatalf("partial enabled PATCH altered untouched fields: %#v", resp.Config.CodexInspection)
	}
	if err := st.SQLDB().QueryRow(`select value from settings where key = 'manager_config_v1'`).Scan(&rawDocStr); err != nil {
		t.Fatal(err)
	}
	var afterDoc map[string]json.RawMessage
	var afterInspection map[string]json.RawMessage
	var afterSchedule map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawDocStr), &afterDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(afterDoc["codexInspection"], &afterInspection); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(afterInspection["schedule"], &afterSchedule); err != nil {
		t.Fatal(err)
	}
	if string(afterInspection["futureInspectionKey"]) != `{"keep":"yes"}` || string(afterSchedule["futureScheduleKey"]) != `42` {
		t.Fatalf("unknown nested keys were dropped: inspection=%s schedule=%s", afterInspection["futureInspectionKey"], afterSchedule["futureScheduleKey"])
	}

	// 2. Partial PATCH {"codexInspection":{"workers":8}} preserves deleteWorkers=2.
	workersRec := sendPatch(`{"codexInspection":{"workers":8}}`, "Bearer "+testutil.AdminKey, "")
	if workersRec.Code != http.StatusOK {
		t.Fatalf("partial workers PATCH = %d %s, want 200", workersRec.Code, workersRec.Body.String())
	}
	var workersResp managerconfigservice.Response
	if err := json.Unmarshal(workersRec.Body.Bytes(), &workersResp); err != nil {
		t.Fatal(err)
	}
	if workersResp.Config.CodexInspection.Workers != 8 || workersResp.Config.CodexInspection.DeleteWorkers != 2 {
		t.Fatalf("workers/deleteWorkers = (%d, %d), want (8, 2)", workersResp.Config.CodexInspection.Workers, workersResp.Config.CodexInspection.DeleteWorkers)
	}

	// 3. Explicit zero/false values and quotaWindowMode "long" are honored.
	zeroRec := sendPatch(`{"codexInspection":{"retries":0,"sampleSize":0,"xaiInferenceEnabled":false,"autoRecoverEnabled":false,"quotaWindowMode":"long"}}`, "Bearer "+testutil.AdminKey, "")
	if zeroRec.Code != http.StatusOK {
		t.Fatalf("zero/false PATCH = %d %s, want 200", zeroRec.Code, zeroRec.Body.String())
	}
	var zeroResp managerconfigservice.Response
	if err := json.Unmarshal(zeroRec.Body.Bytes(), &zeroResp); err != nil {
		t.Fatal(err)
	}
	if zeroResp.Config.CodexInspection.Retries != 0 ||
		zeroResp.Config.CodexInspection.SampleSize != 0 ||
		zeroResp.Config.CodexInspection.XAIInferenceEnabled ||
		zeroResp.Config.CodexInspection.AutoRecoverEnabled ||
		zeroResp.Config.CodexInspection.QuotaWindowMode != model.CodexInspectionQuotaWindowModeLong {
		t.Fatalf("explicit zero/false values not honored: %#v", zeroResp.Config.CodexInspection)
	}

	// 4. Full payload and realistic 6 KiB prompt succeed with 200.
	fullPayload := `{"codexInspection":{"enabled":true,"schedule":{"mode":"time_points","intervalMinutes":120,"timePoints":["21:00","09:00"],"timeZone":"Asia/Shanghai"},"targetTypes":["codex","xai"],"targetType":"codex","workers":2,"deleteWorkers":2,"timeout":10000,"retries":1,"userAgent":"ua/1","xaiInferenceUserAgent":"xai/1","xaiInferenceEnabled":true,"xaiInferenceModel":"grok-4.5","xaiInferencePrompt":"` + strings.Repeat("p", 6<<10) + `","usedPercentThreshold":92.5,"quotaWindowMode":"five_hour","sampleSize":5,"autoActionMode":"disable","autoRecoverEnabled":true}}`
	rec := sendPatch(fullPayload, "Bearer "+testutil.AdminKey, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid 6 KiB codexInspection PATCH = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var fullResp managerconfigservice.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &fullResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if fullResp.Config.CodexInspection.Enabled == nil || !*fullResp.Config.CodexInspection.Enabled ||
		fullResp.Config.CodexInspection.Schedule.Mode != model.CodexInspectionScheduleModeTimePoints ||
		fullResp.Config.CodexInspection.Schedule.IntervalMinutes != 120 ||
		len(fullResp.Config.CodexInspection.Schedule.TimePoints) != 2 ||
		fullResp.Config.CodexInspection.Schedule.TimePoints[0] != "09:00" ||
		fullResp.Config.CodexInspection.Schedule.TimePoints[1] != "21:00" ||
		fullResp.Config.CodexInspection.Schedule.TimeZone != "Asia/Shanghai" ||
		len(fullResp.Config.CodexInspection.XAIInferencePrompt) != 6<<10 ||
		fullResp.Config.CodexInspection.UsedPercentThreshold != 92.5 ||
		fullResp.Config.CodexInspection.Retries != 1 ||
		!fullResp.Config.CodexInspection.AutoRecoverEnabled ||
		fullResp.Config.Collector.Queue != "usage" ||
		fullResp.Config.Retention.RetentionDays != 14 {
		t.Fatalf("unexpected response config: %#v", fullResp.Config)
	}

	// 5. Clearing timePoints under active mode=time_points returns 400.
	if clearBad := sendPatch(`{"codexInspection":{"schedule":{"timePoints":[]}}}`, "Bearer "+testutil.AdminKey, ""); clearBad.Code != http.StatusBadRequest {
		t.Fatalf("clear timePoints under time_points = %d %s, want 400", clearBad.Code, clearBad.Body.String())
	}

	// 6. Explicitly clearing timeZone to "" and timePoints to [] under mode=interval succeeds.
	clearRec := sendPatch(`{"codexInspection":{"schedule":{"mode":"interval","timePoints":[],"timeZone":""}}}`, "Bearer "+testutil.AdminKey, "")
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear schedule fields PATCH = %d %s, want 200", clearRec.Code, clearRec.Body.String())
	}
	var clearResp managerconfigservice.Response
	if err := json.Unmarshal(clearRec.Body.Bytes(), &clearResp); err != nil {
		t.Fatal(err)
	}
	if clearResp.Config.CodexInspection.Schedule.Mode != model.CodexInspectionScheduleModeInterval ||
		len(clearResp.Config.CodexInspection.Schedule.TimePoints) != 0 ||
		clearResp.Config.CodexInspection.Schedule.TimeZone != "" {
		t.Fatalf("unexpected cleared schedule: %#v", clearResp.Config.CodexInspection.Schedule)
	}

	// Switching mode to time_points when stored timePoints is empty returns 400.
	if modeBad := sendPatch(`{"codexInspection":{"schedule":{"mode":"time_points"}}}`, "Bearer "+testutil.AdminKey, ""); modeBad.Code != http.StatusBadRequest {
		t.Fatalf("mode=time_points with empty timePoints = %d %s, want 400", modeBad.Code, modeBad.Body.String())
	}

	// 7. Concurrent disjoint partial HTTP PATCHes preserve both updates.
	start := make(chan struct{})
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, body := range []string{
		`{"codexInspection":{"enabled":false}}`,
		`{"codexInspection":{"workers":8}}`,
	} {
		wg.Add(1)
		go func(payload string) {
			defer wg.Done()
			<-start
			r := sendPatch(payload, "Bearer "+testutil.AdminKey, "")
			codes <- r.Code
		}(body)
	}
	close(start)
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("concurrent PATCH status = %d, want 200", code)
		}
	}
	loaded, ok, err := st.LoadManagerConfig(t.Context())
	if err != nil || !ok {
		t.Fatalf("LoadManagerConfig: ok=%v err=%v", ok, err)
	}
	if loaded.CodexInspection.Enabled == nil || *loaded.CodexInspection.Enabled ||
		loaded.CodexInspection.Workers != 8 ||
		loaded.CodexInspection.DeleteWorkers != 2 {
		t.Fatalf("concurrent PATCH lost update: %#v", loaded.CodexInspection)
	}

	// 8. Fractional threshold 0.5 persists as 50 and resolves identically; values in [0, 0.01] return 400 without mutating SQLite.
	fracRec := sendPatch(`{"codexInspection":{"usedPercentThreshold":0.5}}`, "Bearer "+testutil.AdminKey, "")
	if fracRec.Code != http.StatusOK {
		t.Fatalf("fractional threshold 0.5 PATCH = %d %s, want 200", fracRec.Code, fracRec.Body.String())
	}
	var fracResp managerconfigservice.Response
	if err := json.Unmarshal(fracRec.Body.Bytes(), &fracResp); err != nil {
		t.Fatalf("unmarshal fractional threshold response: %v", err)
	}
	if fracResp.Config.CodexInspection.UsedPercentThreshold != 50 {
		t.Fatalf("fractional threshold response = %v, want 50", fracResp.Config.CodexInspection.UsedPercentThreshold)
	}
	var rawAfterFraction string
	if err := st.SQLDB().QueryRowContext(t.Context(), `select value from settings where key = 'manager_config_v1'`).Scan(&rawAfterFraction); err != nil {
		t.Fatalf("query raw manager_config_v1: %v", err)
	}
	var fracRawDoc struct {
		CodexInspection map[string]any `json:"codexInspection"`
	}
	if err := json.Unmarshal([]byte(rawAfterFraction), &fracRawDoc); err != nil {
		t.Fatalf("unmarshal raw manager_config_v1: %v", err)
	}
	if got := fracRawDoc.CodexInspection["usedPercentThreshold"]; got != float64(50) {
		t.Fatalf("stored raw usedPercentThreshold = %#v, want 50", got)
	}
	if got := model.NormalizeCodexInspectionConfig(fracResp.Config.CodexInspection, model.DefaultCodexInspectionConfig()).UsedPercentThreshold; got != 50 {
		t.Fatalf("NormalizeCodexInspectionConfig(response) usedPercentThreshold = %v, want 50", got)
	}
	storedAfterFraction, ok, err := st.LoadManagerConfig(t.Context())
	if err != nil || !ok {
		t.Fatalf("LoadManagerConfig after 0.5 patch: ok=%v err=%v", ok, err)
	}
	if got := model.NormalizeCodexInspectionConfig(storedAfterFraction.CodexInspection, model.DefaultCodexInspectionConfig()).UsedPercentThreshold; got != 50 {
		t.Fatalf("NormalizeCodexInspectionConfig(stored) usedPercentThreshold = %v, want 50", got)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "threshold_zero_no_mutate", body: `{"codexInspection":{"usedPercentThreshold":0}}`},
		{name: "threshold_0_01_no_mutate", body: `{"codexInspection":{"usedPercentThreshold":0.01}}`},
		{name: "threshold_0_005_no_mutate", body: `{"codexInspection":{"usedPercentThreshold":0.005}}`},
		{name: "threshold_0_00005_no_mutate", body: `{"codexInspection":{"usedPercentThreshold":0.00005}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badRec := sendPatch(tc.body, "Bearer "+testutil.AdminKey, "")
			if badRec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d %s, want 400", tc.name, badRec.Code, badRec.Body.String())
			}
			var rawAfterBad string
			if err := st.SQLDB().QueryRowContext(t.Context(), `select value from settings where key = 'manager_config_v1'`).Scan(&rawAfterBad); err != nil {
				t.Fatalf("query raw manager_config_v1 after %s: %v", tc.name, err)
			}
			if rawAfterBad != rawAfterFraction {
				t.Fatalf("%s mutated manager_config_v1: got %s want %s", tc.name, rawAfterBad, rawAfterFraction)
			}
		})
	}

	// Auth and encoding guards.
	if unauth := sendPatch(`{"codexInspection":{"enabled":false}}`, "", ""); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PATCH = %d, want 401", unauth.Code)
	}
	if enc := sendPatch(`{"codexInspection":{"enabled":false}}`, "Bearer "+testutil.AdminKey, "gzip"); enc.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("gzip PATCH = %d, want 415", enc.Code)
	}

	badCases := []struct {
		name string
		body string
	}{
		{name: "empty_root", body: `{}`},
		{name: "multi_key_enabled_and_codex", body: `{"enabled":false,"codexInspection":{"enabled":false}}`},
		{name: "multi_key_retention_and_codex", body: `{"retention":{"retentionDays":7},"codexInspection":{"enabled":false}}`},
		{name: "null_codex", body: `{"codexInspection":null}`},
		{name: "empty_codex", body: `{"codexInspection":{}}`},
		{name: "empty_schedule", body: `{"codexInspection":{"schedule":{}}}`},
		{name: "empty_schedule_with_enabled", body: `{"codexInspection":{"enabled":false,"schedule":{}}}`},
		{name: "unknown_root_field", body: `{"unknown":true}`},
		{name: "unknown_codex_field", body: `{"codexInspection":{"enabled":false,"extra":1}}`},
		{name: "unknown_schedule_field", body: `{"codexInspection":{"enabled":false,"schedule":{"cron":"* * * * *"}}}`},
		{name: "null_schedule", body: `{"codexInspection":{"enabled":false,"schedule":null}}`},
		{name: "null_enabled", body: `{"codexInspection":{"enabled":null}}`},
		{name: "non_string_timepoint", body: `{"codexInspection":{"schedule":{"timePoints":[123]}}}`},
		{name: "duplicate_codex_field", body: `{"codexInspection":{"enabled":false,"enabled":true}}`},
		{name: "empty_target_types", body: `{"codexInspection":{"targetTypes":[]}}`},
		{name: "empty_target_type", body: `{"codexInspection":{"targetType":""}}`},
		{name: "unsupported_target_type", body: `{"codexInspection":{"targetType":"anthropic"}}`},
		{name: "invalid_target_type_alongside_target_types", body: `{"codexInspection":{"targetTypes":["codex"],"targetType":"anthropic"}}`},
		{name: "workers_negative", body: `{"codexInspection":{"workers":-1}}`},
		{name: "delete_workers_zero", body: `{"codexInspection":{"deleteWorkers":0}}`},
		{name: "timeout_negative", body: `{"codexInspection":{"timeout":-10}}`},
		{name: "retries_negative", body: `{"codexInspection":{"retries":-1}}`},
		{name: "sample_size_negative", body: `{"codexInspection":{"sampleSize":-1}}`},
		{name: "threshold_over_100", body: `{"codexInspection":{"usedPercentThreshold":999}}`},
		{name: "threshold_zero", body: `{"codexInspection":{"usedPercentThreshold":0}}`},
		{name: "threshold_negative", body: `{"codexInspection":{"usedPercentThreshold":-1}}`},
		{name: "threshold_0_01", body: `{"codexInspection":{"usedPercentThreshold":0.01}}`},
		{name: "threshold_0_005", body: `{"codexInspection":{"usedPercentThreshold":0.005}}`},
		{name: "threshold_0_00005", body: `{"codexInspection":{"usedPercentThreshold":0.00005}}`},
		{name: "quota_window_mode_invalid", body: `{"codexInspection":{"quotaWindowMode":"bogus"}}`},
		{name: "auto_action_mode_invalid", body: `{"codexInspection":{"autoActionMode":"bogus"}}`},
		{name: "schedule_mode_invalid", body: `{"codexInspection":{"schedule":{"mode":"cron"}}}`},
		{name: "schedule_interval_negative", body: `{"codexInspection":{"schedule":{"intervalMinutes":-5}}}`},
		{name: "schedule_time_point_invalid", body: `{"codexInspection":{"schedule":{"timePoints":["99:99"]}}}`},
		{name: "invalid_time_zone", body: `{"codexInspection":{"schedule":{"timeZone":"Invalid/Zone"}}}`},
		{name: "oversized_payload", body: `{"codexInspection":{"xaiInferencePrompt":"` + strings.Repeat("p", int(MaxPatchBodyBytes)+32) + `"}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			badRec := sendPatch(tc.body, "Bearer "+testutil.AdminKey, "")
			if badRec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d %s, want 400", tc.name, badRec.Code, badRec.Body.String())
			}
		})
	}
}
