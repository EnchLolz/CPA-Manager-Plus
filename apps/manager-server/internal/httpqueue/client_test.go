package httpqueue

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClientPopReadsUsageQueue(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/observability/usage/queue" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("count") != "25" {
			t.Fatalf("count = %q", r.URL.Query().Get("count"))
		}
		if r.Header.Get("Authorization") != "Bearer management-key" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"timestamp":"2026-05-06T00:00:00Z","model":"gpt-test"},
			"{\"timestamp\":\"2026-05-06T00:00:01Z\",\"model\":\"gpt-string\"}",
			null
		]`))
	}))
	t.Cleanup(upstream.Close)

	items, err := New(upstream.URL, "management-key").Pop(context.Background(), 25)
	if err != nil {
		t.Fatalf("pop: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items len = %d, want 2: %#v", len(items), items)
	}
	if !strings.Contains(items[0], `"model":"gpt-test"`) {
		t.Fatalf("object item = %s", items[0])
	}
	if !strings.Contains(items[1], `"model":"gpt-string"`) {
		t.Fatalf("string item = %s", items[1])
	}
}

func TestClientPopV8OnlyServerNeverTouchesV0(t *testing.T) {
	// A CPA that serves the v8 queue route and refuses every /v0/management path
	// must succeed through v8 without a single legacy request.
	var v0Hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			v0Hits.Add(1)
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v8/management/observability/usage/queue" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("count") != "7" {
			t.Errorf("count = %q", r.URL.Query().Get("count"))
		}
		if r.Header.Get("Authorization") != "Bearer management-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"model":"gpt-v8"}]`))
	}))
	t.Cleanup(upstream.Close)

	items, err := New(upstream.URL, "management-key").Pop(context.Background(), 7)
	if err != nil {
		t.Fatalf("pop: %v", err)
	}
	if len(items) != 1 || !strings.Contains(items[0], `"model":"gpt-v8"`) {
		t.Fatalf("items = %#v", items)
	}
	if v0Hits.Load() != 0 {
		t.Fatalf("v0/management hits = %d, want 0", v0Hits.Load())
	}
}

func TestClientPopFallsBackToV0OnlyOn404Or405(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/v8/management/observability/usage/queue":
					w.WriteHeader(status)
				case "/v0/management/usage-queue":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`[{"model":"gpt-legacy"}]`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			items, err := New(upstream.URL, "management-key").Pop(context.Background(), 3)
			if err != nil {
				t.Fatalf("pop: %v", err)
			}
			if len(items) != 1 || !strings.Contains(items[0], `"model":"gpt-legacy"`) {
				t.Fatalf("items = %#v", items)
			}
			want := []string{"/v8/management/observability/usage/queue", "/v0/management/usage-queue"}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}
		})
	}
}

func TestClientPopDoesNotFallBackOnAuthRefusalOrTransportError(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var mu sync.Mutex
			var paths []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				http.Error(w, "refused", status)
			}))
			t.Cleanup(upstream.Close)

			_, err := New(upstream.URL, "management-key").Pop(context.Background(), 3)
			if !errors.Is(err, ErrRejected) {
				t.Fatalf("err = %v, want ErrRejected", err)
			}
			want := []string{"/v8/management/observability/usage/queue"}
			mu.Lock()
			got := strings.Join(paths, ",")
			mu.Unlock()
			if got != strings.Join(want, ",") {
				t.Fatalf("paths = %s, want %v", got, want)
			}
		})
	}

	t.Run("real transport error broken connection", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatalf("ResponseWriter does not implement http.Hijacker")
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Fatalf("Hijack() error = %v", err)
			}
			_ = conn.Close()
		}))
		t.Cleanup(upstream.Close)

		_, err := New(upstream.URL, "management-key").Pop(context.Background(), 3)
		if err == nil || !IsUncertainPop(err) {
			t.Fatalf("err = %v (uncertain=%v), want uncertain transport error", err, IsUncertainPop(err))
		}
		mu.Lock()
		got := append([]string(nil), paths...)
		mu.Unlock()
		if len(got) != 1 || got[0] != "/v8/management/observability/usage/queue" {
			t.Fatalf("paths on transport error = %v, want exactly [/v8/management/observability/usage/queue]", got)
		}
	})
}

func TestClientPopClassifiesUnsupportedEndpoint(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(upstream.Close)

	_, err := New(upstream.URL, "management-key").Pop(context.Background(), 10)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestClientPopKeepsAuthErrorsDistinct(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key", http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)

	_, err := New(upstream.URL, "management-key").Pop(context.Background(), 10)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("err = %T %v, want StatusError", err, err)
	}
	if statusErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", statusErr.StatusCode)
	}
	if errors.Is(err, ErrUnsupported) {
		t.Fatalf("auth error must not be classified as unsupported")
	}
}

func TestClientPopClassifiesPrePopVsUncertainRemovalErrors(t *testing.T) {
	// Closed local port -> TCP dial failure (pre-pop, not uncertain).
	closedSrv := httptest.NewServer(http.NewServeMux())
	closedURL := closedSrv.URL
	closedSrv.Close()
	_, dialErr := New(closedURL, "management-key").Pop(context.Background(), 10)
	if dialErr == nil || IsUncertainPop(dialErr) {
		t.Fatalf("dial error = %v (uncertain=%v), want non-uncertain dial error", dialErr, IsUncertainPop(dialErr))
	}

	// Truncated 200 JSON body -> uncertain removal.
	truncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[{"id":1`))
	}))
	defer truncSrv.Close()
	_, truncErr := New(truncSrv.URL, "management-key").Pop(context.Background(), 10)
	if !IsUncertainPop(truncErr) {
		t.Fatalf("truncated body err = %v, want IsUncertainPop=true", truncErr)
	}

	// Dropped connection after receiving request -> uncertain removal.
	dropSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("missing hijacker")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}))
	defer dropSrv.Close()
	_, dropErr := New(dropSrv.URL, "management-key").Pop(context.Background(), 10)
	if !IsUncertainPop(dropErr) {
		t.Fatalf("dropped reply err = %v, want IsUncertainPop=true", dropErr)
	}

	// 500 response -> uncertain removal.
	err500Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "oops", http.StatusInternalServerError)
	}))
	defer err500Srv.Close()
	_, err500 := New(err500Srv.URL, "management-key").Pop(context.Background(), 10)
	if !IsUncertainPop(err500) {
		t.Fatalf("500 err = %v, want IsUncertainPop=true", err500)
	}
}

func TestClientPopPreservesCompletePrefixOnUncertainResponse(t *testing.T) {
	for _, body := range []string{
		`[{"model":"first"},{"model":`,
		`[{"model":"first"},42]`,
		`[{"model":"first"}`,
		`[{"model":"first"}] trailing`,
	} {
		t.Run(body, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer upstream.Close()
			items, err := New(upstream.URL, "management-key").Pop(context.Background(), 10)
			if !IsUncertainPop(err) {
				t.Fatalf("error = %v, want uncertain POP", err)
			}
			if len(items) != 1 || items[0] != `{"model":"first"}` {
				t.Fatalf("items = %#v, want exactly the verified prefix", items)
			}
		})
	}
}

func TestClientPopEnforcesRequestedWireEntryCount(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		uncertain bool
	}{
		{"exact", `[{"model":"first"},null]`, false},
		{"excess", `[{"model":"first"},null,{"model":"excess"}]`, true},
		{"empty_placeholder", `[{"model":"first"},"",{"model":"excess"}]`, true},
		{"malformed_excess", `[{"model":"first"},null,{"model":`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			items, err := New(upstream.URL, "management-key").Pop(context.Background(), 2)
			if (tc.uncertain && !IsUncertainPop(err)) || (!tc.uncertain && err != nil) {
				t.Fatalf("error = %v, uncertain want %v", err, tc.uncertain)
			}
			if len(items) != 1 || items[0] != `{"model":"first"}` {
				t.Fatalf("items = %#v, want verified prefix only", items)
			}
		})
	}
}

func TestClientPopNeverAutoRetriesDestructiveGetOnReusedKeepAlive(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := hits.Add(1)
		if hit == 2 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				return
			}
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
	}))
	upstream.Start()
	t.Cleanup(upstream.Close)

	client := New(upstream.URL, "management-key")
	client.HTTPClient = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 1}}

	if _, err := client.Pop(context.Background(), 1); err != nil {
		t.Fatalf("first pop: %v", err)
	}
	var reused atomic.Bool
	traceCtx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			reused.Store(info.Reused)
		},
	})
	_, err := client.Pop(traceCtx, 1)
	if !IsUncertainPop(err) {
		t.Fatalf("second pop err = %v, want ErrUncertainPop", err)
	}
	if !reused.Load() {
		t.Fatal("second pop did not reuse keep-alive HTTP/1.1 connection")
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hits = %d, want 2 (destructive GET must not be auto-retried)", got)
	}
}

func TestClientPopOverHTTP2SucceedsAndNeverReplaysOnStreamReset(t *testing.T) {
	var hits atomic.Int32
	var protoMajor atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protoMajor.Store(int32(r.ProtoMajor))
		hit := hits.Add(1)
		if hit == 2 {
			// Trigger an HTTP/2 RST_STREAM without writing response headers.
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"timestamp":"2026-05-06T00:00:00Z","model":"gpt-h2"}]`))
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	client := New(upstream.URL, "management-key")
	client.HTTPClient = upstream.Client()

	items, err := client.Pop(context.Background(), 10)
	if err != nil {
		t.Fatalf("first HTTP/2 pop failed: %v", err)
	}
	if got := protoMajor.Load(); got != 2 {
		t.Fatalf("protocol major = %d, want 2 (HTTP/2)", got)
	}
	if len(items) != 1 || !strings.Contains(items[0], `"model":"gpt-h2"`) {
		t.Fatalf("HTTP/2 items = %#v, want 1 item", items)
	}

	var reused atomic.Bool
	traceCtx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			reused.Store(info.Reused)
		},
	})
	_, err = client.Pop(traceCtx, 10)
	if !IsUncertainPop(err) {
		t.Fatalf("HTTP/2 stream reset err = %v, want ErrUncertainPop", err)
	}
	if !reused.Load() {
		t.Fatal("second HTTP/2 pop did not reuse the HTTP/2 connection")
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("HTTP/2 server hits = %d, want 2 (destructive GET must not replay on stream reset)", got)
	}
}

func TestClientPopEnforcesEntryAndResponseByteBudgets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		body        string
		maxEntry    int64
		maxResponse int64
		wantPrefix  []string
	}{
		{
			name:        "single_entry_over_budget_preserves_prefix",
			body:        `[{"model":"ok"},{"model":"this-entry-is-far-too-large"}]`,
			maxEntry:    20,
			maxResponse: 1024,
			wantPrefix:  []string{`{"model":"ok"}`},
		},
		{
			name:        "cumulative_response_over_budget_preserves_prefix",
			body:        `[{"model":"a"},{"model":"b"},{"model":"c"}]`,
			maxEntry:    64,
			maxResponse: 32,
			wantPrefix:  []string{`{"model":"a"}`, `{"model":"b"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			client := New(upstream.URL, "management-key")
			client.MaxEntryBytes = tc.maxEntry
			client.MaxResponseBytes = tc.maxResponse
			items, err := client.Pop(context.Background(), 10)
			if !IsUncertainPop(err) {
				t.Fatalf("error = %v, want ErrUncertainPop", err)
			}
			if len(items) != len(tc.wantPrefix) || items[0] != tc.wantPrefix[0] {
				t.Fatalf("items = %#v, want %#v", items, tc.wantPrefix)
			}
		})
	}
}

func TestClientRefusesRedirectsAndNeverForwardsAuthorization(t *testing.T) {
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var targetHits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				if r.Header.Get("Authorization") != "" {
					t.Errorf("Authorization reached redirect target: %q", r.Header.Get("Authorization"))
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(target.Close)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/redirected", code)
			}))
			t.Cleanup(upstream.Close)

			_, err := New(upstream.URL, "management-key").Pop(context.Background(), 1)
			if err == nil {
				t.Fatal("redirect was followed instead of refused")
			}
			if targetHits.Load() != 0 {
				t.Fatalf("redirect target received %d requests, want 0", targetHits.Load())
			}
		})
	}
}

func TestClientWithoutHTTPClientUsesRedirectRefusingDefault(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
	}))
	t.Cleanup(target.Close)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(upstream.Close)

	client := New(upstream.URL, "management-key")
	client.HTTPClient = nil
	if _, err := client.Pop(context.Background(), 1); err == nil {
		t.Fatal("redirect with nil HTTPClient was followed")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target received %d requests, want 0", targetHits.Load())
	}
}

func TestStatusErrorNeverExposesRawUpstreamBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret upstream detail", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	_, err := New(srv.URL, "management-key").Pop(context.Background(), 1)
	if err == nil {
		t.Fatal("expected error")
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("err = %T %v, want StatusError", err, err)
	}
	if strings.Contains(err.Error(), "secret upstream detail") {
		t.Fatalf("StatusError.Error() leaked upstream body: %q", err.Error())
	}
	if statusErr.Body == "" {
		t.Fatal("Body should still be captured for local diagnostics")
	}
}

func TestEndpointAtRejectsStructurallyUnsafeBaseURL(t *testing.T) {
	for _, base := range []string{
		"http://user:pass@127.0.0.1:8317",
		"http://127.0.0.1:8317/a?x=1",
		"http://127.0.0.1:8317/a#frag",
		"ftp://127.0.0.1:8317",
	} {
		c := &Client{BaseURL: base, ManagementKey: "k"}
		if _, err := c.endpoint(1); err == nil {
			t.Fatalf("endpoint(%q) accepted unsafe base URL", base)
		}
		if _, err := c.endpointAt(usageQueueV8Path, 1); err == nil {
			t.Fatalf("endpointAt accepted unsafe base URL %q", base)
		}
	}
	ok := &Client{BaseURL: "http://127.0.0.1:8317", ManagementKey: "k"}
	if got, err := ok.endpoint(1); err != nil || !strings.HasPrefix(got, "http://127.0.0.1:8317/v8/management/observability/usage/queue?count=1") {
		t.Fatalf("endpoint() = %q, %v", got, err)
	}
}

func TestClientPopNeverReplaysOnRetiredV0(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-CPA-Version", "v8.2.0")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer upstream.Close()
	_, err := New(upstream.URL, "test-key").Pop(context.Background(), 1)
	if !errors.Is(err, ErrUnsupported) || calls.Load() != 1 {
		t.Fatalf("calls = %d, error = %v", calls.Load(), err)
	}
}
