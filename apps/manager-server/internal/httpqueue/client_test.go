package httpqueue

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientPopReadsUsageQueue(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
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
