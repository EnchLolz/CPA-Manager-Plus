package codexinspection

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestRequestCodexUsageV8OnlyServerNeverTouchesV0(t *testing.T) {
	var v0Hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			v0Hits.Add(1)
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v8/management/requests/api-call" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer management-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"status_code":200,"body":"{\"rate_limit\":{\"primary_window\":{\"used_percent\":10}}}"}`))
	}))
	t.Cleanup(upstream.Close)

	svc := New(nil, nil, upstream.Client())
	result, err := svc.requestCodexUsage(
		context.Background(),
		store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"},
		model.ManagerCodexInspectionConfig{},
		account{AuthIndex: "auth-1"},
	)
	if err != nil {
		t.Fatalf("requestCodexUsage() error = %v", err)
	}
	if result.StatusCode != http.StatusOK {
		t.Fatalf("status code = %d, want 200", result.StatusCode)
	}
	bodyMap, ok := result.Body.(map[string]any)
	if !ok || bodyMap["rate_limit"] == nil {
		t.Fatalf("decoded result.Body = %#v, want parsed rate_limit object", result.Body)
	}
	if v0Hits.Load() != 0 {
		t.Fatalf("v0/management hits = %d, want 0", v0Hits.Load())
	}
}

func TestRequestCodexUsageFallsBackToV0OnlyOn404Or405(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			var mu sync.Mutex
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/v8/management/requests/api-call":
					w.WriteHeader(status)
				case "/v0/management/api-call":
					_, _ = w.Write([]byte(`{"status_code":200,"body":"{}"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			svc := New(nil, nil, upstream.Client())
			if _, err := svc.requestCodexUsage(
				context.Background(),
				store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"},
				model.ManagerCodexInspectionConfig{},
				account{AuthIndex: "auth-1"},
			); err != nil {
				t.Fatalf("requestCodexUsage() error = %v", err)
			}
			mu.Lock()
			got := strings.Join(paths, ",")
			mu.Unlock()
			want := "POST /v8/management/requests/api-call,POST /v0/management/api-call"
			if got != want {
				t.Fatalf("paths = %q, want %q", got, want)
			}
		})
	}
}

func TestRequestCodexUsageAuthRefusalDoesNotFallBackToV0(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)

	svc := New(nil, nil, upstream.Client())
	_, err := svc.requestCodexUsage(
		context.Background(),
		store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"},
		model.ManagerCodexInspectionConfig{},
		account{AuthIndex: "auth-1"},
	)
	if err == nil || !strings.Contains(err.Error(), "api-call failed") {
		t.Fatalf("requestCodexUsage() error = %v, want api-call failure", err)
	}
	mu.Lock()
	got := strings.Join(paths, ",")
	mu.Unlock()
	if got != "POST /v8/management/requests/api-call" {
		t.Fatalf("paths = %q, want only the v8 path", got)
	}
}

func TestRequestProviderAPICallV8OnlyServerNeverTouchesV0(t *testing.T) {
	var v0Hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			v0Hits.Add(1)
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v8/management/requests/api-call" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status_code":200,"body":"{\"ok\":true}"}`))
	}))
	t.Cleanup(upstream.Close)

	svc := New(nil, nil, upstream.Client())
	response, _, err := svc.requestProviderAPICallAt(
		context.Background(),
		store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"},
		model.ManagerCodexInspectionConfig{},
		account{AuthIndex: "xai-1"},
		http.MethodGet,
		"https://example.invalid/usage",
		map[string]string{"Authorization": "Bearer $TOKEN$"},
		"",
	)
	if err != nil {
		t.Fatalf("requestProviderAPICallAt() error = %v", err)
	}
	if response.StatusCode != http.StatusOK || !response.HasStatusCode {
		t.Fatalf("response = %#v", response)
	}
	bodyMap, ok := response.Body.(map[string]any)
	if !ok || bodyMap["ok"] != true {
		t.Fatalf("decoded response.Body = %#v, want map[ok:true]", response.Body)
	}
	if v0Hits.Load() != 0 {
		t.Fatalf("v0/management hits = %d, want 0", v0Hits.Load())
	}
}

func TestPostManagementAPICallPreservesExternalGateAcrossFallback(t *testing.T) {
	type observedStatus struct {
		status  int
		release bool
	}
	for _, tc := range []struct {
		name          string
		provider      string
		v8Status      int
		v0Status      int
		keepHold      bool
		wantObserved  []observedStatus
		wantErrTarget error
	}{
		{
			name:         "codex v8 404 then v0 200 releases only on final v0 response",
			provider:     "codex",
			v8Status:     http.StatusNotFound,
			v0Status:     http.StatusOK,
			wantObserved: []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusOK, release: true}},
		},
		{
			name:         "codex v8 405 then v0 200 preserves caller WithoutExternalHeaderRelease",
			provider:     "codex",
			v8Status:     http.StatusMethodNotAllowed,
			v0Status:     http.StatusOK,
			keepHold:     true,
			wantObserved: []observedStatus{{status: http.StatusMethodNotAllowed, release: false}, {status: http.StatusOK, release: false}},
		},
		{
			name:          "codex v8 404 then v0 401 records refusal and releases on final v0 response",
			provider:      "codex",
			v8Status:      http.StatusNotFound,
			v0Status:      http.StatusUnauthorized,
			wantObserved:  []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusUnauthorized, release: true}},
			wantErrTarget: cpa.ErrManagementRejected,
		},
		{
			name:          "codex v8 404 then v0 403 records forbidden and releases on final v0 response",
			provider:      "codex",
			v8Status:      http.StatusNotFound,
			v0Status:      http.StatusForbidden,
			wantObserved:  []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusForbidden, release: true}},
			wantErrTarget: cpa.ErrManagementClientForbidden,
		},
		{
			name:          "xai v8 404 then v0 401 records refusal and releases on final v0 response",
			provider:      "xai",
			v8Status:      http.StatusNotFound,
			v0Status:      http.StatusUnauthorized,
			wantObserved:  []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusUnauthorized, release: true}},
			wantErrTarget: cpa.ErrManagementRejected,
		},
		{
			name:          "xai v8 404 then v0 403 records forbidden and releases on final v0 response",
			provider:      "xai",
			v8Status:      http.StatusNotFound,
			v0Status:      http.StatusForbidden,
			wantObserved:  []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusForbidden, release: true}},
			wantErrTarget: cpa.ErrManagementClientForbidden,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gateCalls atomic.Int32
			var paths []string
			var observed []observedStatus
			var mu sync.Mutex
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/v8/management/requests/api-call":
					w.WriteHeader(tc.v8Status)
				case "/v0/management/api-call":
					if tc.v0Status != http.StatusOK {
						w.WriteHeader(tc.v0Status)
						_, _ = w.Write([]byte(`{"error":"rejected"}`))
						return
					}
					_, _ = w.Write([]byte(`{"status_code":200,"body":"{\"plan_type\":\"plus\"}"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			ctx := cpa.WithExternalHeaderObserver(context.Background(), func(statusCode int, releaseGate bool) {
				mu.Lock()
				observed = append(observed, observedStatus{status: statusCode, release: releaseGate})
				mu.Unlock()
			})
			if tc.keepHold {
				ctx = cpa.WithoutExternalHeaderRelease(ctx)
			}
			ctx = cpa.WithExternalSavedCredentialGate(ctx, func(
				ctx context.Context,
				call func(requestCtx context.Context, target cpa.ExternalSavedCredentialTarget) error,
			) error {
				gateCalls.Add(1)
				return call(ctx, cpa.ExternalSavedCredentialTarget{BaseURL: upstream.URL, ManagementKey: "gated-key"})
			})

			svc := New(nil, nil, upstream.Client())
			var err error
			if tc.provider == "xai" {
				_, _, err = svc.requestProviderAPICallAt(
					ctx,
					store.Setup{CPAUpstreamURL: "http://127.0.0.1:1", ManagementKey: "unused"},
					model.ManagerCodexInspectionConfig{},
					account{AuthIndex: "xai-1"},
					http.MethodGet,
					"https://example.invalid/usage",
					map[string]string{"Authorization": "Bearer $TOKEN$"},
					"",
				)
			} else {
				_, err = svc.requestCodexUsage(
					ctx,
					store.Setup{CPAUpstreamURL: "http://127.0.0.1:1", ManagementKey: "unused"},
					model.ManagerCodexInspectionConfig{},
					account{AuthIndex: "auth-1"},
				)
			}
			if tc.wantErrTarget != nil {
				if !errors.Is(err, tc.wantErrTarget) {
					t.Fatalf("error = %v, want errors.Is(_, %v)", err, tc.wantErrTarget)
				}
			} else if err != nil {
				t.Fatalf("unexpected error = %v", err)
			}
			if gateCalls.Load() != 1 {
				t.Fatalf("gate invocations = %d, want 1", gateCalls.Load())
			}
			mu.Lock()
			gotPaths := strings.Join(paths, ",")
			gotObserved := append([]observedStatus(nil), observed...)
			mu.Unlock()
			wantPaths := "POST /v8/management/requests/api-call,POST /v0/management/api-call"
			if gotPaths != wantPaths {
				t.Fatalf("paths = %q, want %q", gotPaths, wantPaths)
			}
			if !reflect.DeepEqual(gotObserved, tc.wantObserved) {
				t.Fatalf("observed = %+v, want %+v", gotObserved, tc.wantObserved)
			}
		})
	}
}

func TestCodexAndXAITimeoutContextSurvivesUntilResponseBodyRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider string
		fallback bool
	}{
		{name: "codex v8 direct", provider: "codex", fallback: false},
		{name: "codex v8 404 to v0 fallback", provider: "codex", fallback: true},
		{name: "xai v8 direct", provider: "xai", fallback: false},
		{name: "xai v8 404 to v0 fallback", provider: "xai", fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.fallback && r.URL.Path == "/v8/management/requests/api-call" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				time.Sleep(40 * time.Millisecond)
				_, _ = w.Write([]byte(`{"status_code":200,"body":"{\"plan_type\":\"pro\",\"streamed\":true}"}`))
			}))
			t.Cleanup(upstream.Close)

			svc := New(nil, nil, upstream.Client())
			settings := model.ManagerCodexInspectionConfig{Timeout: 500}
			setup := store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"}

			var res apiCallResponse
			var err error
			if tc.provider == "xai" {
				res, _, err = svc.requestProviderAPICallAt(
					context.Background(),
					setup,
					settings,
					account{AuthIndex: "xai-1"},
					http.MethodGet,
					"https://example.invalid/usage",
					map[string]string{"Authorization": "Bearer $TOKEN$"},
					"",
				)
			} else {
				res, err = svc.requestCodexUsage(
					context.Background(),
					setup,
					settings,
					account{AuthIndex: "auth-1"},
				)
			}
			if err != nil {
				t.Fatalf("error with non-zero timeout across flushed body = %v", err)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			bodyMap, ok := res.Body.(map[string]any)
			if !ok || bodyMap["streamed"] != true || bodyMap["plan_type"] != "pro" {
				t.Fatalf("decoded body = %#v, want full flushed JSON body", res.Body)
			}
		})
	}

	t.Run("expired timeout cancels slow flushed body read", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-release:
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		t.Cleanup(upstream.Close)

		svc := New(nil, nil, upstream.Client())
		_, err := svc.requestCodexUsage(
			context.Background(),
			store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"},
			model.ManagerCodexInspectionConfig{Timeout: 40},
			account{AuthIndex: "auth-1"},
		)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
	})
}
