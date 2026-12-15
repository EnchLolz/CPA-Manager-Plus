package middleware

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"reflect"
	"sync"
)

const maxResponseWriterUnwrapDepth = 64

const (
	RobotsTagHeader  = "X-Robots-Tag"
	NoIndexRobotsTag = "noindex, nofollow, noarchive, nosnippet"
)

func SetNoIndexHeader(w http.ResponseWriter) {
	if w == nil {
		return
	}
	w.Header().Set(RobotsTagHeader, NoIndexRobotsTag)
}

// NoIndex ensures every non-101 HTTP response carries a single exact
// X-Robots-Tag header without duplicating values copied by reverse proxies.
func NoIndex(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if w == nil {
			next.ServeHTTP(nil, r)
			return
		}
		if hasNoIndexWriter(w) {
			next.ServeHTTP(w, r)
			return
		}
		nw := &noIndexResponseWriter{ResponseWriter: w}
		next.ServeHTTP(nw, r)
		nw.commitIfUnwritten()
	})
}

type noIndexResponseWriter struct {
	http.ResponseWriter
	mu        sync.Mutex
	committed bool
}

func (w *noIndexResponseWriter) WriteHeader(statusCode int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if statusCode >= 100 && statusCode < http.StatusOK && statusCode != http.StatusSwitchingProtocols {
		if !w.committed {
			w.ResponseWriter.WriteHeader(statusCode)
		}
		return
	}
	if w.committed {
		return
	}
	w.committed = true
	if statusCode != http.StatusSwitchingProtocols {
		SetNoIndexHeader(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *noIndexResponseWriter) Write(body []byte) (int, error) {
	w.mu.Lock()
	if !w.committed {
		defer w.mu.Unlock()
		w.committed = true
		SetNoIndexHeader(w.ResponseWriter)
		return w.ResponseWriter.Write(body)
	}
	w.mu.Unlock()
	return w.ResponseWriter.Write(body)
}

func (w *noIndexResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *noIndexResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *noIndexResponseWriter) FlushError() error {
	w.mu.Lock()
	if w.committed || !supportsNoIndexFlush(w.ResponseWriter) {
		w.mu.Unlock()
		return http.NewResponseController(w.ResponseWriter).Flush()
	}
	defer w.mu.Unlock()
	header := w.ResponseWriter.Header()
	prev, hadPrev := cloneRobotsTagHeader(header)
	SetNoIndexHeader(w.ResponseWriter)
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		restoreRobotsTagHeader(header, prev, hadPrev)
		return err
	}
	w.committed = true
	return err
}

func (w *noIndexResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.committed = true
	}
	return conn, rw, err
}

func (w *noIndexResponseWriter) commitIfUnwritten() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.committed {
		return
	}
	w.committed = true
	SetNoIndexHeader(w.ResponseWriter)
}

func cloneRobotsTagHeader(header http.Header) ([]string, bool) {
	if header == nil {
		return nil, false
	}
	vals, ok := header[RobotsTagHeader]
	if !ok {
		return nil, false
	}
	return append([]string(nil), vals...), true
}

func restoreRobotsTagHeader(header http.Header, prev []string, hadPrev bool) {
	if header == nil {
		return
	}
	if hadPrev {
		header[RobotsTagHeader] = prev
		return
	}
	header.Del(RobotsTagHeader)
}

func sameResponseWriter(a, b http.ResponseWriter) bool {
	if a == nil || b == nil {
		return a == b
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() || !va.Comparable() || !vb.Comparable() {
		return false
	}
	return a == b
}

func hasNoIndexWriter(w http.ResponseWriter) bool {
	type unwrapper interface {
		Unwrap() http.ResponseWriter
	}
	for range maxResponseWriterUnwrapDepth {
		if w == nil {
			return false
		}
		if _, ok := w.(*noIndexResponseWriter); ok {
			return true
		}
		u, ok := w.(unwrapper)
		if !ok {
			return false
		}
		next := u.Unwrap()
		if next == nil || sameResponseWriter(next, w) {
			return false
		}
		w = next
	}
	return false
}

func supportsNoIndexFlush(w http.ResponseWriter) bool {
	type flushErrorer interface {
		FlushError() error
	}
	type unwrapper interface {
		Unwrap() http.ResponseWriter
	}
	if w == nil {
		return false
	}
	cur := w
	for range maxResponseWriterUnwrapDepth {
		u, ok := cur.(unwrapper)
		if !ok {
			if _, ok := cur.(flushErrorer); ok {
				return true
			}
			_, ok := cur.(http.Flusher)
			return ok
		}
		next := u.Unwrap()
		if next == nil || sameResponseWriter(next, cur) {
			if _, ok := cur.(flushErrorer); ok {
				return true
			}
			_, ok := cur.(http.Flusher)
			return ok
		}
		cur = next
	}
	return false
}
