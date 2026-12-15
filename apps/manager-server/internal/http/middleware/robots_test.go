package middleware

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func assertSingleNoIndexHeader(t *testing.T, header http.Header) {
	t.Helper()
	got := header.Values(RobotsTagHeader)
	want := []string{NoIndexRobotsTag}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %q, want %q", RobotsTagHeader, got, want)
	}
}

type nonFlushableWriter struct {
	header http.Header
	status int
}

func (w *nonFlushableWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *nonFlushableWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(p), nil
}

func (w *nonFlushableWriter) WriteHeader(statusCode int) {
	w.status = statusCode
}

func TestSetNoIndexHeaderHandlesNilAndSingleValue(t *testing.T) {
	SetNoIndexHeader(nil)

	rr := httptest.NewRecorder()
	rr.Header().Add(RobotsTagHeader, "index")
	rr.Header().Add(RobotsTagHeader, "follow")
	SetNoIndexHeader(rr)
	SetNoIndexHeader(rr)

	assertSingleNoIndexHeader(t, rr.Header())
}

func TestNoIndexStampsExplicitImplicitEmptyAndNilHandlers(t *testing.T) {
	cases := []struct {
		name       string
		handler    http.Handler
		wantStatus int
	}{
		{
			name: "explicit write",
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Add(RobotsTagHeader, "index, follow")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("ok"))
			}),
			wantStatus: http.StatusCreated,
		},
		{
			name: "implicit 200 write",
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("ok"))
			}),
			wantStatus: http.StatusOK,
		},
		{
			name: "empty handler",
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Del(RobotsTagHeader)
			}),
			wantStatus: http.StatusOK,
		},
		{
			name:       "nil handler defaults to 404",
			handler:    nil,
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/management.html", nil)
			NoIndex(NoIndex(tc.handler)).ServeHTTP(rr, req)

			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rr.Code, tc.wantStatus)
			}
			res := rr.Result()
			t.Cleanup(func() { _ = res.Body.Close() })
			assertSingleNoIndexHeader(t, res.Header)
		})
	}

	t.Run("103 early hints followed by 200 on real server", func(t *testing.T) {
		srv := httptest.NewServer(NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add("Link", "</app.css>; rel=preload; as=style")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Add(RobotsTagHeader, "index")
			w.WriteHeader(http.StatusOK)
		})))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/hints")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertSingleNoIndexHeader(t, resp.Header)
	})
}

func TestNoIndexDeduplicatesReverseProxyAndWorksWithRequestLoggerAndRecovery(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add(RobotsTagHeader, "index, follow")
		w.Header().Add(RobotsTagHeader, "all")
		_, _ = io.WriteString(w, "upstream")
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	mux := http.NewServeMux()
	mux.Handle("/proxy", proxy)
	mux.HandleFunc("/panic", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Del(RobotsTagHeader)
		panic("boom")
	})

	srv := httptest.NewServer(NoIndex(Recovery(RequestLogger(mux))))
	defer srv.Close()

	t.Run("proxied response", func(t *testing.T) {
		resp, err := srv.Client().Get(srv.URL + "/proxy")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		assertSingleNoIndexHeader(t, resp.Header)
	})

	t.Run("recovered panic 500", func(t *testing.T) {
		resp, err := srv.Client().Get(srv.URL + "/panic")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		assertSingleNoIndexHeader(t, resp.Header)
	})
}

func TestNoIndexFlushErrorPropagatesUnsupported(t *testing.T) {
	raw := &nonFlushableWriter{}
	var flushErr error
	handler := NoIndex(RequestLogger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flushErr = http.NewResponseController(w).Flush()
		w.WriteHeader(http.StatusNoContent)
	})))

	handler.ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/noflush", nil))

	if !errors.Is(flushErr, http.ErrNotSupported) {
		t.Fatalf("Flush() error = %v, want %v", flushErr, http.ErrNotSupported)
	}
	if raw.status != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", raw.status)
	}
	assertSingleNoIndexHeader(t, raw.Header())
}

func TestNoIndexPreservesFlushAndHijackThroughRequestLoggerWithoutStamping101(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: ok\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush() error: %v", err)
		}
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("ResponseController.Hijack() error: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
	})

	srv := httptest.NewServer(NoIndex(Recovery(RequestLogger(mux))))
	defer srv.Close()

	streamResp, err := srv.Client().Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = streamResp.Body.Close()
	assertSingleNoIndexHeader(t, streamResp.Header)

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: "+addr+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("statusLine = %q, err = %v", statusLine, err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), strings.ToLower(RobotsTagHeader)+":") {
			t.Fatalf("unexpected X-Robots-Tag on 101 upgrade: %q", line)
		}
	}
}

type passthroughFlushErrorWriter struct {
	http.ResponseWriter
}

func (w *passthroughFlushErrorWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *passthroughFlushErrorWriter) Flush() {
	_ = w.FlushError()
}

func (w *passthroughFlushErrorWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

type customFlushErrorWriter struct {
	header   http.Header
	status   int
	flushErr error
}

func (w *customFlushErrorWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *customFlushErrorWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(p), nil
}

func (w *customFlushErrorWriter) WriteHeader(statusCode int) {
	if w.status == 0 {
		w.status = statusCode
	}
}

func (w *customFlushErrorWriter) FlushError() error {
	return w.flushErr
}

type cyclicUnwrapWriter struct {
	http.ResponseWriter
	next http.ResponseWriter
}

func (w *cyclicUnwrapWriter) Unwrap() http.ResponseWriter {
	return w.next
}

func countNoIndexWriters(w http.ResponseWriter) int {
	type unwrapper interface {
		Unwrap() http.ResponseWriter
	}
	count := 0
	for range maxResponseWriterUnwrapDepth {
		if w == nil {
			break
		}
		if _, ok := w.(*noIndexResponseWriter); ok {
			count++
		}
		u, ok := w.(unwrapper)
		if !ok {
			break
		}
		next := u.Unwrap()
		if next == nil || sameResponseWriter(next, w) {
			break
		}
		w = next
	}
	return count
}

func TestNoIndexDeduplicatesAcrossUnwrapChain(t *testing.T) {
	var seenCount int
	handler := NoIndex(RequestLogger(NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seenCount = countNoIndexWriters(w)
		w.WriteHeader(http.StatusAccepted)
	}))))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dedup", nil))

	if seenCount != 1 {
		t.Fatalf("noIndexResponseWriter count in Unwrap chain = %d, want 1", seenCount)
	}
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	assertSingleNoIndexHeader(t, rec.Header())
}

func TestNoIndexFlushBeforeWriteHeaderOnNonFlusherThroughWrapperPreservesErrorStatus(t *testing.T) {
	t.Run("passthrough FlushError wrapper over non-Flusher root", func(t *testing.T) {
		raw := &nonFlushableWriter{}
		wrapped := &passthroughFlushErrorWriter{ResponseWriter: raw}
		var flushErr error

		handler := NoIndex(RequestLogger(NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if got := countNoIndexWriters(w); got != 1 {
				t.Errorf("noIndexResponseWriter count = %d, want 1", got)
			}
			flushErr = http.NewResponseController(w).Flush()
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad request"))
		}))))

		handler.ServeHTTP(wrapped, httptest.NewRequest(http.MethodGet, "/err", nil))

		if !errors.Is(flushErr, http.ErrNotSupported) {
			t.Fatalf("Flush() error = %v, want %v", flushErr, http.ErrNotSupported)
		}
		if raw.status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (must not be swallowed into 200)", raw.status)
		}
		assertSingleNoIndexHeader(t, raw.Header())
	})

	t.Run("non-unwrapping root returning ErrNotSupported from FlushError", func(t *testing.T) {
		raw := &customFlushErrorWriter{flushErr: http.ErrNotSupported}
		var flushErr error

		handler := NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flushErr = http.NewResponseController(w).Flush()
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("unavailable"))
		}))

		handler.ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/unavail", nil))

		if !errors.Is(flushErr, http.ErrNotSupported) {
			t.Fatalf("Flush() error = %v, want %v", flushErr, http.ErrNotSupported)
		}
		if raw.status != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", raw.status)
		}
		assertSingleNoIndexHeader(t, raw.Header())
	})

	t.Run("real flush before Write stamps header and propagates real flush errors", func(t *testing.T) {
		rec := httptest.NewRecorder()
		var flushErr error
		NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(RobotsTagHeader, "index")
			flushErr = http.NewResponseController(w).Flush()
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/flush-first", nil))

		if flushErr != nil {
			t.Fatalf("Flush() error = %v, want nil", flushErr)
		}
		if !rec.Flushed {
			t.Fatal("expected underlying ResponseRecorder to be flushed")
		}
		assertSingleNoIndexHeader(t, rec.Header())

		errRoot := &customFlushErrorWriter{flushErr: io.ErrClosedPipe}
		NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flushErr = http.NewResponseController(w).Flush()
		})).ServeHTTP(errRoot, httptest.NewRequest(http.MethodGet, "/flush-err", nil))
		if !errors.Is(flushErr, io.ErrClosedPipe) {
			t.Fatalf("Flush() error = %v, want %v", flushErr, io.ErrClosedPipe)
		}
	})

	t.Run("cyclic Unwrap chain terminates safely", func(t *testing.T) {
		a := &cyclicUnwrapWriter{}
		b := &cyclicUnwrapWriter{}
		a.next = b
		b.next = a
		if hasNoIndexWriter(a) {
			t.Fatal("hasNoIndexWriter(cycle) = true, want false")
		}
		if supportsNoIndexFlush(a) {
			t.Fatal("supportsNoIndexFlush(cycle) = true, want false")
		}
	})
}

type nonComparableUnwrapWriter struct {
	tags  []string
	inner http.ResponseWriter
}

func (w nonComparableUnwrapWriter) Header() http.Header {
	if w.inner != nil {
		return w.inner.Header()
	}
	return make(http.Header)
}

func (w nonComparableUnwrapWriter) Write(p []byte) (int, error) {
	if w.inner != nil {
		return w.inner.Write(p)
	}
	return len(p), nil
}

func (w nonComparableUnwrapWriter) WriteHeader(statusCode int) {
	if w.inner != nil {
		w.inner.WriteHeader(statusCode)
	}
}

func (w nonComparableUnwrapWriter) Unwrap() http.ResponseWriter {
	return w.inner
}

type nonComparableSelfLoopWriter struct {
	tags []string
}

func (w nonComparableSelfLoopWriter) Header() http.Header         { return make(http.Header) }
func (w nonComparableSelfLoopWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w nonComparableSelfLoopWriter) WriteHeader(int)             {}
func (w nonComparableSelfLoopWriter) Unwrap() http.ResponseWriter { return w }

func TestNoIndexHandlesNonComparableUnwrapWritersAndErrNotSupportedBefore101(t *testing.T) {
	t.Run("stacked non-comparable writers do not panic", func(t *testing.T) {
		rec := httptest.NewRecorder()
		stacked := nonComparableUnwrapWriter{
			tags: []string{"outer"},
			inner: nonComparableUnwrapWriter{
				tags:  []string{"inner"},
				inner: rec,
			},
		}
		if hasNoIndexWriter(stacked) {
			t.Fatal("hasNoIndexWriter(stacked) = true, want false")
		}
		if !supportsNoIndexFlush(stacked) {
			t.Fatal("supportsNoIndexFlush(stacked) = false, want true")
		}

		var seenCount int
		NoIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			nested := nonComparableUnwrapWriter{
				tags: []string{"mid-a"},
				inner: nonComparableUnwrapWriter{
					tags:  []string{"mid-b"},
					inner: w,
				},
			}
			NoIndex(http.HandlerFunc(func(innerW http.ResponseWriter, _ *http.Request) {
				seenCount = countNoIndexWriters(innerW)
				innerW.WriteHeader(http.StatusOK)
			})).ServeHTTP(nested, r)
		})).ServeHTTP(stacked, httptest.NewRequest(http.MethodGet, "/non-comparable", nil))

		if seenCount != 1 {
			t.Fatalf("noIndexResponseWriter count = %d, want 1", seenCount)
		}
		assertSingleNoIndexHeader(t, rec.Header())
	})

	t.Run("non-comparable self-loop terminates without panic", func(t *testing.T) {
		loop := nonComparableSelfLoopWriter{tags: []string{"loop"}}
		if hasNoIndexWriter(loop) {
			t.Fatal("hasNoIndexWriter(loop) = true, want false")
		}
		if supportsNoIndexFlush(loop) {
			t.Fatal("supportsNoIndexFlush(loop) = true, want false")
		}
	})

	t.Run("ErrNotSupported FlushError restores header before 101 upgrade", func(t *testing.T) {
		raw := &customFlushErrorWriter{flushErr: http.ErrNotSupported}
		var flushErr error
		NoIndex(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flushErr = http.NewResponseController(w).Flush()
			w.WriteHeader(http.StatusSwitchingProtocols)
		})).ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/ws", nil))

		if !errors.Is(flushErr, http.ErrNotSupported) {
			t.Fatalf("Flush() error = %v, want %v", flushErr, http.ErrNotSupported)
		}
		if raw.status != http.StatusSwitchingProtocols {
			t.Fatalf("status = %d, want 101", raw.status)
		}
		if got := raw.Header().Values(RobotsTagHeader); len(got) != 0 {
			t.Fatalf("X-Robots-Tag on 101 = %q, want empty", got)
		}
	})
}

func TestNoIndexConcurrentFlushErrorAndWriteHeaderRaceFree(t *testing.T) {
	for range 50 {
		rec := httptest.NewRecorder()
		nw := &noIndexResponseWriter{ResponseWriter: rec}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_ = nw.FlushError()
		}()
		go func() {
			defer wg.Done()
			<-start
			nw.WriteHeader(http.StatusBadRequest)
		}()
		close(start)
		wg.Wait()

		if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 200 or 400", rec.Code)
		}
		assertSingleNoIndexHeader(t, rec.Header())
	}
}
