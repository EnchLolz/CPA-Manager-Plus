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

func TestSetNoIndexHeaderAndNoIndexMiddleware(t *testing.T) {
	t.Run("SetNoIndexHeader overwrites duplicate or conflicting values", func(t *testing.T) {
		SetNoIndexHeader(nil)

		rec := httptest.NewRecorder()
		rec.Header().Add(RobotsTagHeader, "index, follow")
		rec.Header().Add(RobotsTagHeader, "archive")
		SetNoIndexHeader(rec)

		want := []string{NoIndexRobotsTag}
		if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
	})

	t.Run("NoIndex stamps explicit, implicit, and empty responses", func(t *testing.T) {
		cases := []struct {
			name    string
			handler http.Handler
			want    int
		}{
			{
				name: "explicit WriteHeader",
				handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Add(RobotsTagHeader, "all")
					w.WriteHeader(http.StatusNotFound)
				}),
				want: http.StatusNotFound,
			},
			{
				name: "implicit Write",
				handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte("<html><body>ok</body></html>"))
				}),
				want: http.StatusOK,
			},
			{
				name:    "empty handler",
				handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
				want:    http.StatusOK,
			},
			{
				name:    "nil inner defaults to 404",
				handler: nil,
				want:    http.StatusNotFound,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				NoIndex(tc.handler).ServeHTTP(rec, req)

				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d", rec.Code, tc.want)
				}
				want := []string{NoIndexRobotsTag}
				if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
					t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
				}
			})
		}
	})

	t.Run("NoIndex deduplicates upstream ReverseProxy X-Robots-Tag", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add(RobotsTagHeader, "index, follow")
			w.Header().Add(RobotsTagHeader, NoIndexRobotsTag)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer upstream.Close()

		target, err := url.Parse(upstream.URL)
		if err != nil {
			t.Fatal(err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		srv := httptest.NewServer(NoIndex(NoIndex(proxy)))
		defer srv.Close()

		resp, err := srv.Client().Get(srv.URL + "/test")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		want := []string{NoIndexRobotsTag}
		if got := resp.Header.Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
	})

	t.Run("NoIndex preserves Flush and Hijack without stamping 101", func(t *testing.T) {
		handler := NoIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/stream" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: ok\n\n")
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("Flush error: %v", err)
				}
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("wrapped ResponseWriter lost http.Hijacker")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack failed: %v", err)
				return
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = rw.Flush()
		}))

		srv := httptest.NewServer(handler)
		defer srv.Close()

		streamResp, err := srv.Client().Get(srv.URL + "/stream")
		if err != nil {
			t.Fatal(err)
		}
		_ = streamResp.Body.Close()
		want := []string{NoIndexRobotsTag}
		if got := streamResp.Header.Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("stream X-Robots-Tag values = %v, want %v", got, want)
		}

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
	})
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
	if w.status == 0 {
		w.status = statusCode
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
	want := []string{NoIndexRobotsTag}
	if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
		t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
	}
}

func TestNoIndexFlushBeforeWriteHeaderOnNonFlusherThroughWrapperPreservesErrorStatus(t *testing.T) {
	want := []string{NoIndexRobotsTag}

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
		if got := raw.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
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
		if got := raw.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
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
		if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}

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
	want := []string{NoIndexRobotsTag}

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
		if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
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
	want := []string{NoIndexRobotsTag}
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
		if got := rec.Header().Values(RobotsTagHeader); !reflect.DeepEqual(got, want) {
			t.Fatalf("X-Robots-Tag values = %v, want %v", got, want)
		}
	}
}
